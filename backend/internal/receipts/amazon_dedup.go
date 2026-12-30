package receipts

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/receipts/matcher"
	"github.com/ckchessmaster/budget-app/backend/internal/receipts/parser"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// Amazon sends a separate email for each lifecycle stage of one order (order
// confirmation, shipped, out for delivery, delivered). Every one of those used to
// become its own receipt row, and because transaction_receipt_links keeps
// UNIQUE(transaction_id) only one of them could ever claim the bank charge: the
// rest sat UNMATCHED for seven days and were then marked ORPHANED with a
// RECEIPT_ORPHANED push alert.
//
// This file parks those surplus emails as HANDLED_SYSTEM instead and links each to
// the order's canonical receipt, so the Original Email modal can still show every
// message while the review queue stays quiet.
//
// Only Amazon order emails carrying a strictly-formatted order number take part.
// The 3-7-7 shape is Amazon-specific; shorter or reused receipt numbers from other
// retailers must never be merged.

// amazonOrderIDStrictRe matches Amazon's 3-7-7 order number and nothing else.
var amazonOrderIDStrictRe = regexp.MustCompile(`^[0-9]{3}-[0-9]{7}-[0-9]{7}$`)

// Machine-readable reasons reported back to the webhook caller.
const (
	AmazonDedupReasonStatusEmail    = "amazon_status_email"
	AmazonDedupReasonDuplicateOrder = "duplicate_amazon_order"
)

// amazonReceiptRankOrder is the deterministic canonical-winner ordering. It mirrors
// the one-time backfill in migration 000053 so the row a live webhook picks and
// the row the migration picks are chosen the same way. Keep the two in sync.
const amazonReceiptRankOrder = `ORDER BY r.splits_applied DESC,
	(r.status = 'MANUAL') DESC,
	(EXISTS (SELECT 1 FROM transaction_receipt_links trl WHERE trl.receipt_id = r.id)) DESC,
	((SELECT COUNT(*) FROM receipt_line_items rli WHERE rli.receipt_id = r.id)) DESC,
	(r.tax_amount IS NOT NULL) DESC,
	r.created_at ASC,
	r.id ASC`

// amazonDedupOutcome reports what reconcileInboundAmazonOrderTx decided.
type amazonDedupOutcome struct {
	// HandledSystem is true when the inbound email was parked instead of queued for
	// reconciliation, so the caller must not start ReceiptReconcileWorkflow.
	HandledSystem bool
	// Reason is one of AmazonDedupReason*.
	Reason string
	// CanonicalID is the receipt the parked email was attached to, when one exists.
	CanonicalID *uuid.UUID
	// Enriched reports whether the canonical receipt gained metadata or line items.
	Enriched bool
}

// amazonReceiptSnapshot is the slice of a receipts row the dedup decision reads.
type amazonReceiptSnapshot struct {
	ID             uuid.UUID
	MerchantName   string
	OrderID        *string
	TotalAmount    *decimal.Decimal
	TaxAmount      *decimal.Decimal
	ShippingAmount *decimal.Decimal
	DiscountAmount *decimal.Decimal
	ReceiptDate    *time.Time
	ParseMethod    *string
	ParseWarnings  []string
	Status         string
	SplitsApplied  bool
}

// amazonLineItem is a receipt_line_items row carried over during enrichment.
type amazonLineItem struct {
	Description         string
	Amount              decimal.Decimal
	Quantity            int
	SortOrder           int
	SuggestedCategoryID *uuid.UUID
}

// isCanonicalAmazonOrder reports whether a receipt is an Amazon order email with a
// strictly-formatted Amazon order number. Only these rows take part in dedup.
func isCanonicalAmazonOrder(merchantName, orderID string) bool {
	if matcher.CanonicalMerchantFamily(merchantName) != "amazon" {
		return false
	}
	return amazonOrderIDStrictRe.MatchString(strings.TrimSpace(orderID))
}

// reconcileInboundAmazonOrderTx decides whether an inbound email is a surplus copy
// of an Amazon order that already has a receipt. It runs inside the webhook's
// transaction, after the row is inserted and inline-parsed, so the fresh parse is
// visible to the lookups below.
//
// Three outcomes:
//
//   - Status-only email (no positive total and no line items): parked as
//     HANDLED_SYSTEM. It can never match a charge, so queueing it only guaranteed
//     a false orphan seven days later.
//   - Priced email whose rounded total matches an existing canonical receipt for
//     the same order: the canonical receipt is enriched with anything it is
//     missing, the email is parked, and no workflow starts. The UNIQUE
//     (transaction_id) constraint means the second email could never win the
//     charge anyway.
//   - Everything else, including a priced email with a different total: unchanged,
//     and any status-only companions already parked for the order are adopted under
//     it so they stay inspectable.
func reconcileInboundAmazonOrderTx(
	ctx context.Context,
	tx pgx.Tx,
	wsID, receiptID uuid.UUID,
) (amazonDedupOutcome, error) {
	var none amazonDedupOutcome

	incoming, err := loadAmazonReceiptTx(ctx, tx, receiptID)
	if err != nil {
		return none, err
	}
	if incoming.OrderID == nil || !isCanonicalAmazonOrder(incoming.MerchantName, *incoming.OrderID) {
		return none, nil
	}

	// Serialize concurrent webhook deliveries for the same workspace so two emails
	// for one order cannot each decide they are the canonical receipt.
	if err := acquireReceiptMatchLockTx(ctx, tx, wsID); err != nil {
		return none, err
	}

	items, err := loadAmazonLineItemsTx(ctx, tx, receiptID)
	if err != nil {
		return none, err
	}
	orderID := strings.TrimSpace(*incoming.OrderID)
	hasPrice := incoming.TotalAmount != nil && incoming.TotalAmount.IsPositive()

	if !hasPrice && len(items) == 0 {
		canonical, cErr := findAmazonCanonicalTx(ctx, tx, wsID, orderID, receiptID, nil)
		if cErr != nil {
			return none, cErr
		}
		if canonical == nil {
			// No priced receipt for this order yet. A shipped notice regularly
			// arrives before any confirmation, and the next status notice must still
			// chain onto the first one rather than park unlinked.
			canonical, cErr = findAmazonParkedStatusCompanionTx(ctx, tx, wsID, orderID, receiptID)
			if cErr != nil {
				return none, cErr
			}
		}
		if mErr := markReceiptHandledAsDuplicateTx(ctx, tx, receiptID, canonical); mErr != nil {
			return none, mErr
		}
		return amazonDedupOutcome{
			HandledSystem: true,
			Reason:        AmazonDedupReasonStatusEmail,
			CanonicalID:   canonical,
		}, nil
	}

	if hasPrice {
		canonical, cErr := findAmazonCanonicalTx(ctx, tx, wsID, orderID, receiptID, incoming.TotalAmount)
		if cErr != nil {
			return none, cErr
		}
		if canonical != nil {
			enriched, eErr := enrichCanonicalAmazonReceiptTx(ctx, tx, wsID, *canonical, incoming, items)
			if eErr != nil {
				return none, eErr
			}
			if mErr := markReceiptHandledAsDuplicateTx(ctx, tx, receiptID, canonical); mErr != nil {
				return none, mErr
			}
			return amazonDedupOutcome{
				HandledSystem: true,
				Reason:        AmazonDedupReasonDuplicateOrder,
				CanonicalID:   canonical,
				Enriched:      enriched,
			}, nil
		}
	}

	// Not a duplicate: this receipt is the canonical one (or a legitimate split
	// shipment with its own total). Adopt any status-only companions already
	// parked for the order so they surface under it in the email modal.
	if aErr := adoptAmazonStatusCompanionsTx(ctx, tx, wsID, orderID, receiptID); aErr != nil {
		return none, aErr
	}
	return none, nil
}

func loadAmazonReceiptTx(ctx context.Context, tx pgx.Tx, receiptID uuid.UUID) (amazonReceiptSnapshot, error) {
	var row amazonReceiptSnapshot
	err := tx.QueryRow(ctx, `
		SELECT id, merchant_name, order_id, total_amount, tax_amount,
		       shipping_amount, discount_amount, receipt_date, parse_method, parse_warnings,
		       status::text, splits_applied
		FROM receipts
		WHERE id = $1
	`, receiptID).Scan(
		&row.ID, &row.MerchantName, &row.OrderID, &row.TotalAmount, &row.TaxAmount,
		&row.ShippingAmount, &row.DiscountAmount, &row.ReceiptDate, &row.ParseMethod, &row.ParseWarnings,
		&row.Status, &row.SplitsApplied,
	)
	return row, err
}

func loadAmazonLineItemsTx(ctx context.Context, tx pgx.Tx, receiptID uuid.UUID) ([]amazonLineItem, error) {
	rows, err := tx.Query(ctx, `
		SELECT description, amount, quantity, sort_order, suggested_category_id
		FROM receipt_line_items
		WHERE receipt_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, receiptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []amazonLineItem
	for rows.Next() {
		var it amazonLineItem
		if sErr := rows.Scan(
			&it.Description, &it.Amount, &it.Quantity, &it.SortOrder, &it.SuggestedCategoryID,
		); sErr != nil {
			return nil, sErr
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// findAmazonCanonicalTx returns the receipt that should own this order, excluding
// the row being reconciled. When total is non-nil only receipts whose rounded
// total_amount matches are considered, which is what separates a surplus copy of
// the same charge from a legitimate split shipment billed separately.
func findAmazonCanonicalTx(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	orderID string,
	excludeID uuid.UUID,
	total *decimal.Decimal,
) (*uuid.UUID, error) {
	query := `
		SELECT r.id
		FROM receipts r
		WHERE r.workspace_id = $1
		  AND r.order_id = $2
		  AND r.id <> $3
		  AND LOWER(r.merchant_name) LIKE 'amazon%'
		  AND r.status NOT IN ('HANDLED_SYSTEM'::receipt_status, 'DISMISSED'::receipt_status)
	`
	args := []any{wsID, orderID, excludeID}
	if total != nil {
		args = append(args, total)
		query += ` AND r.total_amount IS NOT NULL AND ROUND(r.total_amount, 2) = ROUND($4, 2)`
	}
	query += ` ` + amazonReceiptRankOrder + ` LIMIT 1`

	var id uuid.UUID
	err := tx.QueryRow(ctx, query, args...).Scan(&id)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// findAmazonParkedStatusCompanionTx finds the earliest status-only email already
// parked for this order. It is the fallback for an order that has no priced receipt
// yet: "shipped" and "out for delivery" notices both arrive before the charge does,
// and without this the second one would park with nothing to link to.
func findAmazonParkedStatusCompanionTx(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	orderID string,
	excludeID uuid.UUID,
) (*uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT r.id
		FROM receipts r
		WHERE r.workspace_id = $1
		  AND r.order_id = $2
		  AND r.id <> $3
		  AND r.status = 'HANDLED_SYSTEM'::receipt_status
		  AND (r.total_amount IS NULL OR r.total_amount <= 0)
		  AND LOWER(r.merchant_name) LIKE 'amazon%'
		  AND NOT EXISTS (
		      SELECT 1 FROM receipt_line_items rli WHERE rli.receipt_id = r.id
		  )
		ORDER BY r.created_at ASC, r.id ASC
		LIMIT 1
	`, wsID, orderID, excludeID).Scan(&id)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// enrichCanonicalAmazonReceiptTx fills gaps on the canonical receipt from a
// surplus email that carries the same total. It never changes total_amount,
// status, splits_applied, or any transaction link — those are already settled.
//
// A receipt the user has acted on (MANUAL) or already split is left completely
// untouched, metadata included: enrichment is for filling in machine-parse gaps
// on receipts the system still owns, not for rewriting reviewed facts.
func enrichCanonicalAmazonReceiptTx(
	ctx context.Context,
	tx pgx.Tx,
	wsID, canonicalID uuid.UUID,
	incoming amazonReceiptSnapshot,
	incomingItems []amazonLineItem,
) (bool, error) {
	var curTax, curShip, curDisc *decimal.Decimal
	var curDate *time.Time
	var status string
	var splitsApplied bool
	var itemCount, matchedItemCount int
	err := tx.QueryRow(ctx, `
		SELECT tax_amount, shipping_amount, discount_amount, receipt_date,
		       status::text, splits_applied,
		       (SELECT COUNT(*) FROM receipt_line_items WHERE receipt_id = $1),
		       (SELECT COUNT(*) FROM receipt_line_items
		         WHERE receipt_id = $1 AND matched_transaction_id IS NOT NULL)
		FROM receipts
		WHERE id = $1
	`, canonicalID).Scan(
		&curTax, &curShip, &curDisc, &curDate,
		&status, &splitsApplied, &itemCount, &matchedItemCount,
	)
	if err != nil {
		return false, err
	}

	if status == "MANUAL" || splitsApplied {
		return false, nil
	}

	fillsMeta := (curTax == nil && positiveAmount(incoming.TaxAmount)) ||
		(curShip == nil && positiveAmount(incoming.ShippingAmount)) ||
		(curDisc == nil && positiveAmount(incoming.DiscountAmount)) ||
		(curDate == nil && incoming.ReceiptDate != nil)

	if fillsMeta {
		if _, uErr := tx.Exec(ctx, `
			UPDATE receipts
			SET tax_amount = COALESCE(tax_amount, $2),
			    shipping_amount = COALESCE(shipping_amount, $3),
			    discount_amount = COALESCE(discount_amount, $4),
			    receipt_date = COALESCE(receipt_date, $5),
			    updated_at = NOW()
			WHERE id = $1
		`, canonicalID, incoming.TaxAmount, incoming.ShippingAmount,
			incoming.DiscountAmount, incoming.ReceiptDate); uErr != nil {
			return false, uErr
		}
	}

	// Line items are only swapped in when the canonical receipt has none that a
	// transaction is bound to: matched_transaction_id is how split matching records
	// which charge each item paid for, and replacing those rows would lose it.
	canReplaceItems := matchedItemCount == 0 && !splitsApplied && status != "MANUAL" &&
		len(incomingItems) > 0 && len(incomingItems) > itemCount
	if !canReplaceItems {
		return fillsMeta, nil
	}

	items := make([]parser.LineItem, 0, len(incomingItems))
	for _, it := range incomingItems {
		qty := it.Quantity
		if qty <= 0 {
			qty = 1
		}
		items = append(items, parser.LineItem{
			Description:         it.Description,
			Amount:              it.Amount.Round(2),
			Quantity:            qty,
			SuggestedCategoryID: it.SuggestedCategoryID,
		})
	}
	if rErr := replaceLineItemsTx(ctx, tx, wsID, canonicalID, items); rErr != nil {
		return fillsMeta, rErr
	}

	if _, uErr := tx.Exec(ctx, `
		UPDATE receipts
		SET parse_method = COALESCE($2, parse_method),
		    parse_warnings = COALESCE($3, parse_warnings),
		    updated_at = NOW()
		WHERE id = $1
	`, canonicalID, incoming.ParseMethod, incoming.ParseWarnings); uErr != nil {
		return fillsMeta, uErr
	}
	return true, nil
}

// markReceiptHandledAsDuplicateTx parks a surplus email, attaching it to the
// canonical receipt for the order when one exists. parse_error is cleared so a
// receipt that was only ever a shipment notice does not keep showing a parse
// failure it never caused.
func markReceiptHandledAsDuplicateTx(
	ctx context.Context,
	tx pgx.Tx,
	receiptID uuid.UUID,
	canonical *uuid.UUID,
) error {
	_, err := tx.Exec(ctx, `
		UPDATE receipts
		SET status = 'HANDLED_SYSTEM'::receipt_status,
		    duplicate_of_receipt_id = $2,
		    parse_error = NULL,
		    updated_at = NOW()
		WHERE id = $1
	`, receiptID, canonical)
	return err
}

// adoptAmazonStatusCompanionsTx points status-only emails already parked for this
// order at the receipt that just arrived, so they appear in its email switcher.
// It only touches rows this package parked itself: a HANDLED_SYSTEM row with no
// total and no line items.
//
// A companion is re-hung only when it is unlinked or currently hangs off another
// parked status-only row. Status notices that arrive before the priced
// confirmation chain onto each other (each parked row links to the earliest
// one), and the Original Email modal query is single-hop, so a whole chain must
// move onto the new canonical at once — a chained companion still pointing at
// the old head would vanish from the new switcher.
//
// But a companion that already hangs off a real receipt stays put. A later split
// shipment bills a different total, so it arrives as its own canonical via the
// not-a-duplicate path; re-hanging unconditionally would steal the status
// notices away from the priced confirmation that already established them
// (including MATCHED_SINGLE, MANUAL, or split receipts). The subquery below is
// evaluated against the statement snapshot, so a multi-row chain moves in one
// pass even though every member still points at the old head.
func adoptAmazonStatusCompanionsTx(
	ctx context.Context,
	tx pgx.Tx,
	wsID uuid.UUID,
	orderID string,
	canonicalID uuid.UUID,
) error {
	_, err := tx.Exec(ctx, `
		UPDATE receipts
		SET duplicate_of_receipt_id = $1,
		    updated_at = NOW()
		WHERE workspace_id = $2
		  AND order_id = $3
		  AND id <> $1
		  AND status = 'HANDLED_SYSTEM'::receipt_status
		  AND (total_amount IS NULL OR total_amount <= 0)
		  AND LOWER(merchant_name) LIKE 'amazon%'
		  AND NOT EXISTS (
		      SELECT 1 FROM receipt_line_items rli WHERE rli.receipt_id = receipts.id
		  )
		  AND (
		      duplicate_of_receipt_id IS NULL
		      OR duplicate_of_receipt_id IN (
		          SELECT p.id
		          FROM receipts p
		          WHERE p.status = 'HANDLED_SYSTEM'::receipt_status
		            AND (p.total_amount IS NULL OR p.total_amount <= 0)
		            AND LOWER(p.merchant_name) LIKE 'amazon%'
		            AND NOT EXISTS (
		                SELECT 1 FROM receipt_line_items rli2 WHERE rli2.receipt_id = p.id
		            )
		      )
		  )
	`, canonicalID, wsID, orderID)
	return err
}

func positiveAmount(d *decimal.Decimal) bool {
	return d != nil && d.IsPositive()
}

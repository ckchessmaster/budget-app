package receipts

import (
	"context"
	"strings"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/migrations"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// amazonBackfillStatement extracts one 000053 backfill statement verbatim so
// the tests below replay the exact SQL the migration runs instead of a copy
// that can drift from it. Every pass is a single WITH ... UPDATE ... ; with no
// inner semicolons, and each statement's WITH sits at column 0, so the scan
// from the anchor back to the opening WITH and forward to the first semicolon
// is unambiguous.
func amazonBackfillStatement(t *testing.T, anchor string) string {
	t.Helper()
	data, err := migrations.FS.ReadFile("000053_amazon_order_email_dedup.up.sql")
	if err != nil {
		t.Fatalf("read migration 000053: %v", err)
	}
	sql := string(data)
	idx := strings.Index(sql, anchor)
	if idx < 0 {
		t.Fatalf("anchor %q not found in 000053 (did the statement move?)", anchor)
	}
	start := strings.LastIndex(sql[:idx], "\nWITH ")
	if start < 0 {
		t.Fatalf("no WITH opening the statement containing %q", anchor)
	}
	end := strings.Index(sql[idx:], ";")
	if end < 0 {
		t.Fatalf("no statement terminator after %q", anchor)
	}
	return sql[start+1 : idx+end+1]
}

// insertBackfillReceipt inserts a receipts row with explicit control over the
// columns the backfill passes read and rank on.
func insertBackfillReceipt(
	t *testing.T,
	f *amazonDedupFixture,
	email, merchant, orderID string,
	total *decimal.Decimal,
	status, source string,
	splitsApplied bool,
	minutesAgo int,
) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := f.adminPool.QueryRow(context.Background(), `
		INSERT INTO receipts (workspace_id, sender_email, merchant_name, order_id,
		                      total_amount, status, source, splits_applied, created_at)
		VALUES ($1, $2, $3, $4, $5, $6::receipt_status, $7, $8,
		        NOW() - ($9 * INTERVAL '1 minute'))
		RETURNING id
	`, f.wsID, email, merchant, orderID, total, status, source, splitsApplied, minutesAgo).Scan(&id)
	if err != nil {
		t.Fatalf("insert %s: %v", email, err)
	}
	return id
}

// TestAmazonBackfill2PrefersPricedCanonOverStatusOnly runs the real Backfill 2
// statement against the out-of-order flow: a shipped and a delivered notice
// arrive before the priced confirmation, all three UNMATCHED. The priced
// confirmation must become the head both status emails hang from.
//
// This is the DB-backed counterpart of TestAmazonDedupBackfill2PrefersPricedCanon
// in the migrations package. It fails if has_price reverts to a bare
// (total_amount > 0): status-only rows then evaluate it to NULL, PostgreSQL
// sorts NULLs FIRST under ORDER BY ... DESC, the oldest status email wins the
// canon ranking, and the status emails chain onto it instead of the priced
// receipt.
func TestAmazonBackfill2PrefersPricedCanonOverStatusOnly(t *testing.T) {
	f := newAmazonDedupFixture(t, "backfill2")
	ctx := context.Background()

	orderID := "113-4242424-8484848"

	// Oldest first: the two status-only notices, then the priced confirmation.
	shippedID := insertBackfillReceipt(t, f, "auto-shipped@amazon.com", "Amazon.com", orderID,
		nil, "UNMATCHED", "EMAIL", false, 120)
	deliveredID := insertBackfillReceipt(t, f, "auto-delivered@amazon.com", "Amazon.com", orderID,
		nil, "UNMATCHED", "EMAIL", false, 60)
	confirmedID := insertBackfillReceipt(t, f, "auto-confirm@amazon.com", "Amazon.com", orderID,
		ptrDec(decimal.RequireFromString("42.50")), "UNMATCHED", "EMAIL", false, 10)

	// The statement runs as the superuser, matching cmd/migrate and bypassing
	// RLS the same way the one-time migration does.
	tag, err := f.adminPool.Exec(ctx, amazonBackfillStatement(t, "duplicate_of_receipt_id = rc.id"))
	if err != nil {
		t.Fatalf("run Backfill 2: %v", err)
	}
	if got := tag.String(); got != "UPDATE 2" {
		t.Fatalf("expected Backfill 2 to park exactly the two status-only rows, got %q", got)
	}

	for _, tc := range []struct {
		name string
		id   uuid.UUID
	}{
		{"shipped notice", shippedID},
		{"delivered notice", deliveredID},
	} {
		row := f.receipt(t, tc.id)
		if row.Status != "HANDLED_SYSTEM" {
			t.Errorf("%s: expected HANDLED_SYSTEM, got %s", tc.name, row.Status)
		}
		if row.DuplicateOf == nil {
			t.Errorf("%s: expected a link to the priced confirmation, got NULL", tc.name)
			continue
		}
		if *row.DuplicateOf != confirmedID {
			t.Errorf("%s: linked to %s, expected the priced confirmation %s",
				tc.name, row.DuplicateOf, confirmedID)
		}
	}

	// The priced confirmation is the canon, not a target: untouched and unlinked.
	confirmed := f.receipt(t, confirmedID)
	if confirmed.Status != "UNMATCHED" {
		t.Errorf("priced confirmation: expected UNMATCHED, got %s", confirmed.Status)
	}
	if confirmed.DuplicateOf != nil {
		t.Errorf("priced confirmation: expected no companion link, got %s", confirmed.DuplicateOf)
	}
}

// TestAmazonBackfill1aDoesNotEnrichManualOrSplitWinners replays Backfill 1a
// (the metadata fill) against partitions whose top-ranked winner is a MANUAL or
// split receipt. The ranking deliberately prefers exactly those rows, so
// without the status/splits guard on the UPDATE the fill lands on receipts the
// live enrichment path (enrichCanonicalAmazonReceiptTx) and Backfill 1b both
// refuse to touch. The third partition has an ordinary winner and proves the
// fill still happens where it should.
func TestAmazonBackfill1aDoesNotEnrichManualOrSplitWinners(t *testing.T) {
	f := newAmazonDedupFixture(t, "backfill1a")
	ctx := context.Background()

	const orderManual = "113-1111111-1111111"
	const orderSplit = "113-2222222-2222222"
	const orderPlain = "113-3333333-3333333"

	// MANUAL winner: (status = 'MANUAL') DESC ranks it first over an otherwise
	// identical loser that carries the tax value.
	manualWinner := insertBackfillReceipt(t, f, "auto-manual@amazon.com", "Amazon.com", orderManual,
		ptrDec(decimal.RequireFromString("50.00")), "MANUAL", "EMAIL", false, 120)
	manualLoser := insertBackfillReceipt(t, f, "auto-loser-m@amazon.com", "Amazon.com", orderManual,
		ptrDec(decimal.RequireFromString("50.00")), "UNMATCHED", "EMAIL", false, 60)
	if _, err := f.adminPool.Exec(ctx,
		`UPDATE receipts SET tax_amount = $2 WHERE id = $1`,
		manualLoser, ptrDec(decimal.RequireFromString("7.00"))); err != nil {
		t.Fatal(err)
	}

	// Split winner: splits_applied DESC ranks it first for the same reason.
	splitWinner := insertBackfillReceipt(t, f, "auto-split@amazon.com", "Amazon.com", orderSplit,
		ptrDec(decimal.RequireFromString("60.00")), "UNMATCHED", "EMAIL", true, 120)
	splitLoser := insertBackfillReceipt(t, f, "auto-loser-s@amazon.com", "Amazon.com", orderSplit,
		ptrDec(decimal.RequireFromString("60.00")), "UNMATCHED", "EMAIL", false, 60)
	if _, err := f.adminPool.Exec(ctx,
		`UPDATE receipts SET tax_amount = $2 WHERE id = $1`,
		splitLoser, ptrDec(decimal.RequireFromString("3.50"))); err != nil {
		t.Fatal(err)
	}

	// Ordinary winner: the fill must still happen here.
	plainWinner := insertBackfillReceipt(t, f, "auto-plain@amazon.com", "Amazon.com", orderPlain,
		ptrDec(decimal.RequireFromString("70.00")), "UNMATCHED", "EMAIL", false, 120)
	plainLoser := insertBackfillReceipt(t, f, "auto-loser-p@amazon.com", "Amazon.com", orderPlain,
		ptrDec(decimal.RequireFromString("70.00")), "UNMATCHED", "EMAIL", false, 60)
	if _, err := f.adminPool.Exec(ctx,
		`UPDATE receipts SET receipt_date = '2026-12-01' WHERE id = $1`, plainLoser); err != nil {
		t.Fatal(err)
	}

	tag, err := f.adminPool.Exec(ctx,
		amazonBackfillStatement(t, "tax_amount = COALESCE(w.tax_amount, m.tax_amount)"))
	if err != nil {
		t.Fatalf("run Backfill 1a: %v", err)
	}
	if got := tag.String(); got != "UPDATE 1" {
		t.Fatalf("expected Backfill 1a to fill only the ordinary winner, got %q", got)
	}

	for _, tc := range []struct {
		name string
		id   uuid.UUID
	}{
		{"MANUAL winner", manualWinner},
		{"split winner", splitWinner},
	} {
		row := f.receipt(t, tc.id)
		if row.TaxAmount != nil {
			t.Errorf("%s: expected tax untouched (NULL), got %s", tc.name, *row.TaxAmount)
		}
	}

	plain := f.receipt(t, plainWinner)
	if plain.ReceiptDate == nil || *plain.ReceiptDate != "2026-12-01" {
		t.Errorf("ordinary winner: expected receipt_date filled from the loser, got %v",
			plain.ReceiptDate)
	}
}

// TestAmazonBackfill1cOnlyParksEmailAmazonReceipts replays Backfill 1c (park
// surplus same-order/same-total emails) against a partition whose winner is an
// ordinary Amazon email receipt, plus an UPLOAD receipt and a different
// retailer's receipt sharing the same order ID and rounded total. The candidate
// CTE only ranks EMAIL Amazon rows, but the UPDATE targets any receipt joining
// on order and total — without the same filters on the target it would
// irreversibly park the user's upload or the other retailer's receipt.
func TestAmazonBackfill1cOnlyParksEmailAmazonReceipts(t *testing.T) {
	f := newAmazonDedupFixture(t, "backfill1c")
	ctx := context.Background()

	const orderID = "113-4444444-4444444"
	fifty := ptrDec(decimal.RequireFromString("50.00"))

	winner := insertBackfillReceipt(t, f, "auto-conf@amazon.com", "Amazon.com", orderID,
		fifty, "UNMATCHED", "EMAIL", false, 120)
	upload := insertBackfillReceipt(t, f, "receipt-upload@home.example", "Amazon.com", orderID,
		fifty, "UNMATCHED", "UPLOAD", false, 60)
	otherRetailer := insertBackfillReceipt(t, f, "orders@acme.example", "Acme Retail", orderID,
		fifty, "UNMATCHED", "EMAIL", false, 60)
	surplus := insertBackfillReceipt(t, f, "auto-conf-2@amazon.com", "Amazon.com", orderID,
		fifty, "UNMATCHED", "EMAIL", false, 30)

	tag, err := f.adminPool.Exec(ctx,
		amazonBackfillStatement(t, "duplicate_of_receipt_id = w.id"))
	if err != nil {
		t.Fatalf("run Backfill 1c: %v", err)
	}
	if got := tag.String(); got != "UPDATE 1" {
		t.Fatalf("expected Backfill 1c to park exactly the surplus Amazon email, got %q", got)
	}

	for _, tc := range []struct {
		name string
		id   uuid.UUID
	}{
		{"winner", winner},
		{"upload receipt", upload},
		{"other retailer", otherRetailer},
	} {
		row := f.receipt(t, tc.id)
		if row.Status != "UNMATCHED" {
			t.Errorf("%s: expected UNMATCHED, got %s", tc.name, row.Status)
		}
		if row.DuplicateOf != nil {
			t.Errorf("%s: expected no companion link, got %s", tc.name, row.DuplicateOf)
		}
	}

	surplusRow := f.receipt(t, surplus)
	if surplusRow.Status != "HANDLED_SYSTEM" {
		t.Errorf("surplus email: expected HANDLED_SYSTEM, got %s", surplusRow.Status)
	}
	if surplusRow.DuplicateOf == nil || *surplusRow.DuplicateOf != winner {
		t.Errorf("surplus email: expected a link to the winner %s, got %v",
			winner, surplusRow.DuplicateOf)
	}
}

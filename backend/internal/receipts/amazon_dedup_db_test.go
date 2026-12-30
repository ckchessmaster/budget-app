package receipts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/internal/workspace"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// amazonDedupFixture wires a provisioned workspace to the inbound webhook handler
// so Amazon order emails can be posted and their receipts asserted on.
type amazonDedupFixture struct {
	adminPool *pgxpool.Pool
	appPool   *pgxpool.Pool
	handler   *Handler
	wf        *recordingReconcileWF
	wsID      uuid.UUID
	userID    uuid.UUID
	target    string
}

func newAmazonDedupFixture(t *testing.T, domainSuffix string) *amazonDedupFixture {
	t.Helper()
	adminPool, appPool := openReceiptsTestPools(t)
	ctx := context.Background()

	userID := uuid.New()
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Amazon Dedup Owner', TRUE)
	`, userID, "amz-dedup-"+userID.String()[:8]+"-"+domainSuffix+"@example.com"); err != nil {
		t.Fatal(err)
	}

	prov := workspace.NewProvisioner()
	wsRes, err := prov.EnsureWorkspaceProvisioned(ctx, appPool, userID)
	if err != nil {
		t.Fatal(err)
	}

	local := ExtractAliasLocalPart(wsRes.InboundReceiptMail)
	if local == "" {
		t.Fatalf("expected valid local part from %q", wsRes.InboundReceiptMail)
	}

	wf := &recordingReconcileWF{}
	f := &amazonDedupFixture{
		adminPool: adminPool,
		appPool:   appPool,
		handler: NewHandler(appPool, Config{
			Enabled:       true,
			WebhookSecret: "testsecret123",
			Domain:        "receipts." + domainSuffix + ".test",
		}).WithReconcileWorkflow(wf),
		wf:     wf,
		wsID:   wsRes.WorkspaceID,
		userID: userID,
		target: local + "@receipts." + domainSuffix + ".test",
	}

	t.Cleanup(func() {
		bg := context.Background()
		_, _ = adminPool.Exec(bg, "DELETE FROM workspaces WHERE id = $1", wsRes.WorkspaceID)
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id = $1", userID)
	})
	return f
}

// postEmail delivers a JSON webhook payload and decodes the response.
func (f *amazonDedupFixture) postEmail(t *testing.T, msgID, subject, rawText string) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(InboundEmailWebhookPayload{
		From:      "auto-confirm@amazon.com",
		To:        f.target,
		Subject:   subject,
		MessageID: msgID,
		RawText:   rawText,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/receipts", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Webhook-Secret", "testsecret123")
	rec := httptest.NewRecorder()
	f.handler.HandleInboundWebhook(rec, req)

	var resp map[string]any
	if rec.Code == http.StatusAccepted || rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v (body %s)", err, rec.Body.String())
		}
	}
	return rec.Code, resp
}

// receiptRow is the slice of receipt state these tests assert on.
type receiptRow struct {
	ID             uuid.UUID
	Status         string
	DuplicateOf    *uuid.UUID
	TotalAmount    *string
	TaxAmount      *string
	ShippingAmount *string
	DiscountAmount *string
	ReceiptDate    *string
	MerchantName   string
	OrderID        *string
	LineItemCount  int
	LinkCount      int
}

func (f *amazonDedupFixture) receipt(t *testing.T, id uuid.UUID) receiptRow {
	t.Helper()
	ctx := context.Background()
	tx, err := f.adminPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var row receiptRow
	var total, tax, ship, disc *string
	var rDate *string
	// receipt_date is cast to text on purpose: pgx requests DATE in binary
	// format and the date codec does not accept a *string destination.
	err = tx.QueryRow(ctx, `
		SELECT id, status::text, duplicate_of_receipt_id, total_amount, tax_amount,
		       shipping_amount, discount_amount, receipt_date::text, merchant_name, order_id,
		       (SELECT COUNT(*) FROM receipt_line_items WHERE receipt_id = receipts.id),
		       (SELECT COUNT(*) FROM transaction_receipt_links WHERE receipt_id = receipts.id)
		FROM receipts
		WHERE id = $1
	`, id).Scan(
		&row.ID, &row.Status, &row.DuplicateOf, &total, &tax, &ship, &disc, &rDate,
		&row.MerchantName, &row.OrderID, &row.LineItemCount, &row.LinkCount,
	)
	if err != nil {
		t.Fatalf("load receipt %s: %v", id, err)
	}
	row.TotalAmount, row.TaxAmount, row.ShippingAmount = total, tax, ship
	row.DiscountAmount, row.ReceiptDate = disc, rDate
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return row
}

// detail loads the receipt through the RLS-enforced app role, which is the path
// the API actually serves.
func (f *amazonDedupFixture) detail(t *testing.T, id uuid.UUID) *ReceiptDetailDTO {
	t.Helper()
	ctx := context.Background()
	var dto *ReceiptDetailDTO
	err := db.WithWorkspaceTx(ctx, f.appPool, f.userID, func(tx pgx.Tx) error {
		var err error
		dto, err = GetReceiptDetailTx(ctx, tx, id)
		return err
	})
	if err != nil {
		t.Fatalf("detail %s: %v", id, err)
	}
	return dto
}

func (f *amazonDedupFixture) startedCount() int { return len(f.wf.started) }

// confirmEmail builds an order-confirmation body the Amazon text parser accepts.
func confirmEmail(orderID, total string) string {
	return "Thanks, Amazon. Your order " + orderID + " is confirmed.\n" +
		"Item(s) subtotal: " + total + "\n" +
		"Order Total: " + total + "\n"
}

// statusEmail builds a shipped/out-for-delivery notice: an order number, item
// names, and no money at all — the shape that used to become a false orphan.
func statusEmail(orderID string) string {
	return "Shipped 3 items: Kitchen Utensils, Musical Instruments, and more\n" +
		"Order #" + orderID + "\n"
}

const amazonOrderA = "113-7851625-6697840"

func TestAmazonDedup_StatusEmailIsParkedNotQueued(t *testing.T) {
	f := newAmazonDedupFixture(t, "status")

	code, resp := f.postEmail(t, "<amz-status-1@amazon.com>",
		"Shipped 3 items: Kitchen Utensils, Musical Instruments, and more", statusEmail(amazonOrderA))
	if code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", code)
	}
	if resp["status"] != "handled_system" {
		t.Fatalf("expected handled_system, got %v", resp["status"])
	}
	if resp["reason"] != AmazonDedupReasonStatusEmail {
		t.Fatalf("expected %q, got %v", AmazonDedupReasonStatusEmail, resp["reason"])
	}
	if f.startedCount() != 0 {
		t.Fatalf("status-only email must not start ReceiptReconcileWorkflow, started %v", f.wf.started)
	}

	receiptID, _ := resp["receipt_id"].(string)
	id, err := uuid.Parse(receiptID)
	if err != nil {
		t.Fatal(err)
	}
	row := f.receipt(t, id)
	if row.Status != "HANDLED_SYSTEM" {
		t.Fatalf("expected HANDLED_SYSTEM, got %s", row.Status)
	}
	if row.LineItemCount != 0 {
		t.Fatalf("expected no line items, got %d", row.LineItemCount)
	}

	// The default list excludes HANDLED_SYSTEM, so the row never shows up as a card.
	ctx := context.Background()
	tx, err := f.adminPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	list, err := ListReceiptsTx(ctx, tx, nil, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list.Items {
		if item.ID == id {
			t.Fatal("parked status email must not appear in the default receipt list")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestAmazonDedup_ConfirmationThenStatusLinksCompanion(t *testing.T) {
	f := newAmazonDedupFixture(t, "confirm-first")

	_, confResp := f.postEmail(t, "<amz-conf-1@amazon.com>",
		"Your Amazon.com order "+amazonOrderA, confirmEmail(amazonOrderA, "$77.21"))
	confID, err := uuid.Parse(confResp["receipt_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if f.startedCount() != 1 {
		t.Fatalf("expected the priced confirmation to queue one workflow, got %v", f.wf.started)
	}

	_, statusResp := f.postEmail(t, "<amz-status-1@amazon.com>",
		"Shipped 3 items: Kitchen Utensils, Musical Instruments, and more", statusEmail(amazonOrderA))
	if statusResp["reason"] != AmazonDedupReasonStatusEmail {
		t.Fatalf("expected %q, got %v", AmazonDedupReasonStatusEmail, statusResp["reason"])
	}
	statusID, err := uuid.Parse(statusResp["receipt_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if f.startedCount() != 1 {
		t.Fatalf("status email must not start a workflow, started %v", f.wf.started)
	}

	row := f.receipt(t, statusID)
	if row.Status != "HANDLED_SYSTEM" {
		t.Fatalf("expected HANDLED_SYSTEM, got %s", row.Status)
	}
	if row.DuplicateOf == nil || *row.DuplicateOf != confID {
		t.Fatalf("expected companion to link to %s, got %v", confID, row.DuplicateOf)
	}

	// The canonical receipt surfaces the companion, and its body is still reachable.
	detail := f.detail(t, confID)
	if len(detail.CompanionEmails) != 1 {
		t.Fatalf("expected 1 companion email on the canonical receipt, got %d", len(detail.CompanionEmails))
	}
	if detail.CompanionEmails[0].ID != statusID {
		t.Fatalf("expected companion %s, got %s", statusID, detail.CompanionEmails[0].ID)
	}

	ctx := context.Background()
	// receipts is FORCE ROW LEVEL SECURITY, so the app-role read must run inside a
	// workspace transaction; a bare pool connection matches zero rows.
	var raw *ReceiptRawContentDTO
	if err := db.WithWorkspaceTx(ctx, f.appPool, f.userID, func(tx pgx.Tx) error {
		var rErr error
		raw, rErr = GetReceiptRawContentTx(ctx, tx, statusID)
		return rErr
	}); err != nil {
		t.Fatalf("companion raw content must stay readable: %v", err)
	}
	if raw.RawText == nil || *raw.RawText == "" {
		t.Fatal("expected the companion email body to be retained")
	}
}

func TestAmazonDedup_StatusThenConfirmationAdoptsCompanion(t *testing.T) {
	f := newAmazonDedupFixture(t, "status-first")

	_, statusResp := f.postEmail(t, "<amz-status-1@amazon.com>",
		"Shipped 3 items: Kitchen Utensils, Musical Instruments, and more", statusEmail(amazonOrderA))
	statusID, err := uuid.Parse(statusResp["receipt_id"].(string))
	if err != nil {
		t.Fatal(err)
	}

	_, confResp := f.postEmail(t, "<amz-conf-1@amazon.com>",
		"Your Amazon.com order "+amazonOrderA, confirmEmail(amazonOrderA, "$77.21"))
	confID, err := uuid.Parse(confResp["receipt_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if confResp["status"] != "accepted" {
		t.Fatalf("the priced confirmation must stay queueable, got %v", confResp["status"])
	}
	if f.startedCount() != 1 || f.wf.started[0] != confID {
		t.Fatalf("expected one workflow for the confirmation, got %v", f.wf.started)
	}

	// The already-parked status email is adopted under the receipt that just arrived.
	row := f.receipt(t, statusID)
	if row.Status != "HANDLED_SYSTEM" {
		t.Fatalf("expected HANDLED_SYSTEM, got %s", row.Status)
	}
	if row.DuplicateOf == nil || *row.DuplicateOf != confID {
		t.Fatalf("expected adoption onto %s, got %v", confID, row.DuplicateOf)
	}
}

func TestAmazonDedup_ChainedStatusEmailsLinkToEachOther(t *testing.T) {
	f := newAmazonDedupFixture(t, "status-chain")

	// "Shipped" then "out for delivery", with no priced confirmation in between.
	_, first := f.postEmail(t, "<amz-shipped@amazon.com>", "Shipped 3 items",
		statusEmail(amazonOrderA))
	firstID := mustUUID(t, first["receipt_id"])

	_, second := f.postEmail(t, "<amz-delivered@amazon.com>", "Delivered, leave at door",
		"Your package was delivered\nOrder #"+amazonOrderA+"\n")
	secondID := mustUUID(t, second["receipt_id"])

	if f.startedCount() != 0 {
		t.Fatalf("no status email should queue a workflow, started %v", f.wf.started)
	}
	row := f.receipt(t, secondID)
	if row.Status != "HANDLED_SYSTEM" {
		t.Fatalf("expected HANDLED_SYSTEM, got %s", row.Status)
	}
	if row.DuplicateOf == nil || *row.DuplicateOf != firstID {
		t.Fatalf("expected the second status email to chain onto %s, got %v", firstID, row.DuplicateOf)
	}

	// The first one is now the head of the chain and surfaces the second.
	detail := f.detail(t, firstID)
	if len(detail.CompanionEmails) != 1 || detail.CompanionEmails[0].ID != secondID {
		t.Fatalf("expected the head email to carry the second as a companion, got %+v", detail.CompanionEmails)
	}
}

func TestAmazonDedup_ChainedStatusEmailsAdoptedOntoConfirmation(t *testing.T) {
	f := newAmazonDedupFixture(t, "status-chain-adopt")

	// Two status notices chain together before any priced confirmation arrives.
	_, first := f.postEmail(t, "<amz-shipped@amazon.com>", "Shipped 3 items",
		statusEmail(amazonOrderA))
	firstID := mustUUID(t, first["receipt_id"])
	_, second := f.postEmail(t, "<amz-delivered@amazon.com>", "Delivered, leave at door",
		"Your package was delivered\nOrder #"+amazonOrderA+"\n")
	secondID := mustUUID(t, second["receipt_id"])
	if f.startedCount() != 0 {
		t.Fatalf("no status email should queue a workflow, started %v", f.wf.started)
	}

	// The confirmation arrives last. Both parked status emails — the chain head
	// and the chained one — must be re-parented onto it, because the email
	// modal query is single-hop and a chained row would otherwise vanish.
	_, conf := f.postEmail(t, "<amz-conf@amazon.com>",
		"Your Amazon.com order "+amazonOrderA, confirmEmail(amazonOrderA, "$77.21"))
	confID := mustUUID(t, conf["receipt_id"])
	if conf["status"] != "accepted" {
		t.Fatalf("the priced confirmation must stay queueable, got %v", conf["status"])
	}
	if f.startedCount() != 1 || f.wf.started[0] != confID {
		t.Fatalf("expected one workflow for the confirmation, got %v", f.wf.started)
	}

	firstRow := f.receipt(t, firstID)
	if firstRow.DuplicateOf == nil || *firstRow.DuplicateOf != confID {
		t.Fatalf("expected the head status email adopted onto %s, got %v", confID, firstRow.DuplicateOf)
	}
	secondRow := f.receipt(t, secondID)
	if secondRow.DuplicateOf == nil || *secondRow.DuplicateOf != confID {
		t.Fatalf("expected the chained status email re-parented onto %s, got %v (head was %s)",
			confID, secondRow.DuplicateOf, firstID)
	}

	detail := f.detail(t, confID)
	if len(detail.CompanionEmails) != 2 {
		t.Fatalf("expected both status emails as companions of the confirmation, got %+v",
			detail.CompanionEmails)
	}
}

// TestAmazonDedup_SplitShipmentDoesNotStealCompanions covers the guard in
// adoptAmazonStatusCompanionsTx: a status notice already linked to an
// established priced canonical must stay there when a split shipment for the
// same order — a different total, so a legitimate separate receipt — arrives.
// Re-parenting unconditionally would silently move the companion onto the split
// row and drop it from the canonical's email switcher.
func TestAmazonDedup_SplitShipmentDoesNotStealCompanions(t *testing.T) {
	f := newAmazonDedupFixture(t, "split-protect")

	// The full confirmation establishes the canonical receipt for the order.
	_, confResp := f.postEmail(t, "<amz-conf@amazon.com>",
		"Your Amazon.com order "+amazonOrderA, confirmEmail(amazonOrderA, "$77.21"))
	confID := mustUUID(t, confResp["receipt_id"])

	// A status notice parks under it.
	_, statusResp := f.postEmail(t, "<amz-status@amazon.com>", "Shipped 3 items",
		statusEmail(amazonOrderA))
	statusID := mustUUID(t, statusResp["receipt_id"])
	if statusResp["reason"] != AmazonDedupReasonStatusEmail {
		t.Fatalf("expected %q, got %v", AmazonDedupReasonStatusEmail, statusResp["reason"])
	}

	// The split shipment bills a different total, so it is not a duplicate and
	// stays queueable — but it must not pull the linked companion away.
	_, splitResp := f.postEmail(t, "<amz-split@amazon.com>",
		"Your Amazon.com order "+amazonOrderA+" (2 of 3)", confirmEmail(amazonOrderA, "$30.00"))
	splitID := mustUUID(t, splitResp["receipt_id"])
	if splitResp["status"] != "accepted" {
		t.Fatalf("a different-total shipment must stay queueable, got %v", splitResp["status"])
	}

	row := f.receipt(t, statusID)
	if row.Status != "HANDLED_SYSTEM" {
		t.Fatalf("expected HANDLED_SYSTEM, got %s", row.Status)
	}
	if row.DuplicateOf == nil || *row.DuplicateOf != confID {
		t.Fatalf("expected the status notice to stay under the canonical %s, got %v (split was %s)",
			confID, row.DuplicateOf, splitID)
	}

	splitRow := f.receipt(t, splitID)
	if splitRow.Status != "UNMATCHED" {
		t.Fatalf("expected the split shipment UNMATCHED, got %s", splitRow.Status)
	}
	if splitRow.DuplicateOf != nil {
		t.Fatalf("expected the split shipment unlinked, got %v", splitRow.DuplicateOf)
	}

	// The canonical still surfaces the companion in its modal.
	detail := f.detail(t, confID)
	if len(detail.CompanionEmails) != 1 || detail.CompanionEmails[0].ID != statusID {
		t.Fatalf("expected the status notice still under the canonical, got %+v",
			detail.CompanionEmails)
	}
}

func TestAmazonDedup_SameOrderSameTotalParksDuplicate(t *testing.T) {
	f := newAmazonDedupFixture(t, "same-total")

	_, first := f.postEmail(t, "<amz-1@amazon.com>",
		"Your Amazon.com order "+amazonOrderA, confirmEmail(amazonOrderA, "$77.21"))
	firstID, err := uuid.Parse(first["receipt_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	before := f.receipt(t, firstID)

	_, second := f.postEmail(t, "<amz-2@amazon.com>",
		"Your Amazon.com order "+amazonOrderA+" shipment update", confirmEmail(amazonOrderA, "$77.21"))
	if second["status"] != "handled_system" {
		t.Fatalf("expected handled_system, got %v", second["status"])
	}
	if second["reason"] != AmazonDedupReasonDuplicateOrder {
		t.Fatalf("expected %q, got %v", AmazonDedupReasonDuplicateOrder, second["reason"])
	}
	secondID, err := uuid.Parse(second["receipt_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if f.startedCount() != 1 {
		t.Fatalf("the duplicate must not start a second workflow, started %v", f.wf.started)
	}

	dup := f.receipt(t, secondID)
	if dup.Status != "HANDLED_SYSTEM" {
		t.Fatalf("expected HANDLED_SYSTEM, got %s", dup.Status)
	}
	if dup.DuplicateOf == nil || *dup.DuplicateOf != firstID {
		t.Fatalf("expected duplicate to link to %s, got %v", firstID, dup.DuplicateOf)
	}

	// The canonical receipt keeps its status, total, and its single transaction link.
	after := f.receipt(t, firstID)
	if after.Status != before.Status || after.TotalAmount == nil || *after.TotalAmount != *before.TotalAmount {
		t.Fatalf("canonical receipt changed: %+v -> %+v", before, after)
	}
	if after.LinkCount != before.LinkCount {
		t.Fatalf("canonical link count changed: %d -> %d", before.LinkCount, after.LinkCount)
	}
}

func TestAmazonDedup_ItemizedEmailEnrichesSparseCanonical(t *testing.T) {
	f := newAmazonDedupFixture(t, "enrich")

	// A shipment notice with the right total but no item breakdown arrives first.
	sparse := "Order " + amazonOrderA + "\nOrder Total: $77.21\n"
	_, first := f.postEmail(t, "<amz-sparse@amazon.com>", "Shipment update", sparse)
	firstID, err := uuid.Parse(first["receipt_id"].(string))
	if err != nil {
		t.Fatal(err)
	}

	// The itemized confirmation for the same total carries tax and line items.
	itemized := "Your order " + amazonOrderA + "\n" +
		"Kitchen Utensils $40.00\n" +
		"Musical Instruments $30.00\n" +
		"Estimated tax to be collected: $5.21\n" +
		"Order Total: $77.21\n"
	_, second := f.postEmail(t, "<amz-itemized@amazon.com>", "Your Amazon.com order", itemized)
	if second["status"] != "handled_system" {
		t.Fatalf("expected handled_system, got %v", second["status"])
	}
	if second["enriched"] != true {
		t.Fatalf("expected the canonical receipt to be enriched, got %v", second["enriched"])
	}

	row := f.receipt(t, firstID)
	if row.TaxAmount == nil || *row.TaxAmount != "5.21" {
		t.Fatalf("expected tax 5.21 on the canonical receipt, got %v", row.TaxAmount)
	}
	if row.LineItemCount < 2 {
		t.Fatalf("expected the itemized line items copied onto the canonical receipt, got %d", row.LineItemCount)
	}
	// Total and status are settled facts and must not move.
	if row.TotalAmount == nil || *row.TotalAmount != "77.21" {
		t.Fatalf("expected the canonical total untouched, got %v", row.TotalAmount)
	}
	if f.startedCount() != 1 {
		t.Fatalf("only the sparse first email should have queued a workflow, got %v", f.wf.started)
	}
}

func TestAmazonDedup_DoesNotTouchSplitsOrManualReceipts(t *testing.T) {
	f := newAmazonDedupFixture(t, "protect")

	ctx := context.Background()
	tx, err := f.adminPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var canonicalID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO receipts (
			workspace_id, sender_email, subject, merchant_name, order_id,
			total_amount, tax_amount, receipt_date, status, source
		)
		VALUES ($1, 'auto-confirm@amazon.com', 'Your Amazon.com order', 'Amazon', $2,
		        77.21, NULL, NULL, 'MANUAL', 'EMAIL')
		RETURNING id
	`, f.wsID, amazonOrderA).Scan(&canonicalID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	_, resp := f.postEmail(t, "<amz-itemized@amazon.com>", "Your Amazon.com order",
		"Your order "+amazonOrderA+"\n"+
			"Kitchen Utensils $40.00\n"+
			"Musical Instruments $30.00\n"+
			"Estimated tax to be collected: $5.21\n"+
			"Order Total: $77.21\n")
	if resp["status"] != "handled_system" {
		t.Fatalf("expected handled_system, got %v", resp["status"])
	}
	if resp["enriched"] != false {
		t.Fatalf("a MANUAL receipt must not be enriched, got enriched=%v", resp["enriched"])
	}

	row := f.receipt(t, canonicalID)
	if row.Status != "MANUAL" {
		t.Fatalf("MANUAL receipt status must not change, got %s", row.Status)
	}
	if row.TaxAmount != nil {
		t.Fatalf("MANUAL receipt must not gain a tax amount, got %v", row.TaxAmount)
	}
	if row.LineItemCount != 0 {
		t.Fatalf("MANUAL receipt must not gain line items, got %d", row.LineItemCount)
	}
}

func TestAmazonDedup_DifferentTotalsStaySeparate(t *testing.T) {
	f := newAmazonDedupFixture(t, "split-shipment")

	_, first := f.postEmail(t, "<amz-a@amazon.com>", "Your Amazon.com order "+amazonOrderA,
		confirmEmail(amazonOrderA, "$40.00"))
	_, second := f.postEmail(t, "<amz-b@amazon.com>", "Your Amazon.com order "+amazonOrderA,
		confirmEmail(amazonOrderA, "$60.00"))

	if first["status"] != "accepted" || second["status"] != "accepted" {
		t.Fatalf("split shipments must stay separate: %v / %v", first["status"], second["status"])
	}
	if f.startedCount() != 2 {
		t.Fatalf("both split shipments should queue a workflow, got %v", f.wf.started)
	}
	firstRow := f.receipt(t, mustUUID(t, first["receipt_id"]))
	secondRow := f.receipt(t, mustUUID(t, second["receipt_id"]))
	if firstRow.DuplicateOf != nil || secondRow.DuplicateOf != nil {
		t.Fatal("different totals must not be linked as duplicates")
	}
	if firstRow.Status != "UNMATCHED" || secondRow.Status != "UNMATCHED" {
		t.Fatalf("expected both UNMATCHED, got %s / %s", firstRow.Status, secondRow.Status)
	}
}

func TestAmazonDedup_NonAmazonRetailerUntouched(t *testing.T) {
	f := newAmazonDedupFixture(t, "non-amazon")

	// Same order-number shape, but a different retailer: dedup must not fire.
	body, err := json.Marshal(InboundEmailWebhookPayload{
		From:      "orders@walmart.com",
		To:        f.target,
		Subject:   "Your Walmart order",
		MessageID: "<wm-1@walmart.com>",
		RawText:   "Order " + amazonOrderA + "\nOrder Total: $40.00\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/receipts", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Webhook-Secret", "testsecret123")
	rec := httptest.NewRecorder()
	f.handler.HandleInboundWebhook(rec, req)

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["status"] != "accepted" {
		t.Fatalf("non-Amazon receipt must stay on the normal path, got %v", resp["status"])
	}
	if f.startedCount() != 1 {
		t.Fatalf("expected one workflow, got %v", f.wf.started)
	}
}

func TestAmazonDedup_CompoundOrderIDNotMerged(t *testing.T) {
	f := newAmazonDedupFixture(t, "short-id")

	// A shorter, reused receipt number is not an Amazon order number, so nothing is
	// merged even when two emails share it.
	for i, msgID := range []string{"<short-1@x.com>", "<short-2@x.com>"} {
		subject := "Receipt 1234567"
		if i == 1 {
			subject = "Receipt 1234567 again"
		}
		code, resp := f.postEmail(t, msgID, subject, "Store receipt 1234567\nOrder Total: $40.00\n")
		if code != http.StatusAccepted {
			t.Fatalf("attempt %d: expected 202, got %d", i, code)
		}
		if resp["status"] != "accepted" {
			t.Fatalf("attempt %d: non-Amazon order id must stay accepted, got %v", i, resp["status"])
		}
	}
	if f.startedCount() != 2 {
		t.Fatalf("expected two workflows, got %v", f.wf.started)
	}
}

func TestAmazonDedup_RLSIsolatesCompanionsAcrossWorkspaces(t *testing.T) {
	f := newAmazonDedupFixture(t, "ws-a")

	_, conf := f.postEmail(t, "<amz-conf@amazon.com>", "Your Amazon.com order "+amazonOrderA,
		confirmEmail(amazonOrderA, "$77.21"))
	confID := mustUUID(t, conf["receipt_id"])
	_, _ = f.postEmail(t, "<amz-status@amazon.com>", "Shipped 3 items", statusEmail(amazonOrderA))

	// A second workspace sees none of the first one's receipts or companions.
	other := newAmazonDedupFixture(t, "ws-b")
	ctx := context.Background()
	err := db.WithWorkspaceTx(ctx, other.appPool, other.userID, func(tx pgx.Tx) error {
		_, gErr := GetReceiptDetailTx(ctx, tx, confID)
		return gErr
	})
	if !errors.Is(err, ErrReceiptNotFound) {
		t.Fatalf("expected the other workspace to not see receipt %s, got %v", confID, err)
	}
}

func mustUUID(t *testing.T, v any) uuid.UUID {
	t.Helper()
	s, ok := v.(string)
	if !ok {
		t.Fatalf("expected a receipt_id string, got %#v", v)
	}
	id, err := uuid.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

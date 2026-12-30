package receipts

import (
	"context"
	"strings"
	"testing"

	"github.com/ckchessmaster/budget-app/backend/migrations"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// amazonBackfill2Statement extracts the Backfill 2 UPDATE (the no-amount
// status-email pass) verbatim from migration 000053 so the test exercises the
// exact SQL the migration runs instead of a copy that can drift from it.
func amazonBackfill2Statement(t *testing.T) string {
	t.Helper()
	data, err := migrations.FS.ReadFile("000053_amazon_order_email_dedup.up.sql")
	if err != nil {
		t.Fatalf("read migration 000053: %v", err)
	}
	sql := string(data)
	start := strings.Index(sql, "WITH targets AS (")
	const endMarker = "WHERE r.id = t.id;"
	end := strings.Index(sql, endMarker)
	if start < 0 || end < 0 || end < start {
		t.Fatal("could not locate the Backfill 2 statement in 000053 (did its CTE markers move?)")
	}
	return sql[start : end+len(endMarker)]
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

	insertReceipt := func(email string, total *decimal.Decimal, minutesAgo int) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		err := f.adminPool.QueryRow(ctx, `
			INSERT INTO receipts (workspace_id, sender_email, merchant_name, order_id,
			                      total_amount, status, source, created_at)
			VALUES ($1, $2, 'Amazon.com', $3, $4, 'UNMATCHED'::receipt_status, 'EMAIL',
			        NOW() - ($5 * INTERVAL '1 minute'))
			RETURNING id
		`, f.wsID, email, orderID, total, minutesAgo).Scan(&id)
		if err != nil {
			t.Fatalf("insert %s: %v", email, err)
		}
		return id
	}

	// Oldest first: the two status-only notices, then the priced confirmation.
	shippedID := insertReceipt("auto-shipped@amazon.com", nil, 120)
	deliveredID := insertReceipt("auto-delivered@amazon.com", nil, 60)
	confirmedID := insertReceipt("auto-confirm@amazon.com",
		ptrDec(decimal.RequireFromString("42.50")), 10)

	// The statement runs as the superuser, matching cmd/migrate and bypassing
	// RLS the same way the one-time migration does.
	tag, err := f.adminPool.Exec(ctx, amazonBackfill2Statement(t))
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

package migrations

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const amazonDedupUp = "000053_amazon_order_email_dedup.up.sql"
const amazonDedupDown = "000053_amazon_order_email_dedup.down.sql"

// amazonSharedRankOrder is the canonical-winner ordering shared by the three
// same-order/same-total backfill passes in 000053. It mirrors
// amazonReceiptRankOrder in internal/receipts/amazon_dedup.go, so a live webhook
// and the one-time backfill pick the same receipt as canonical. If you edit the
// ordering in one pass, update the others and the Go constant together.
const amazonSharedRankOrder = `        ORDER BY
            c.splits_applied DESC,
            (c.status = 'MANUAL') DESC,
            (c.link_count > 0) DESC,
            c.item_count DESC,
            (c.tax_amount IS NOT NULL) DESC,
            c.created_at ASC,
            c.id ASC`

func readMigration(t *testing.T, name string) string {
	t.Helper()
	data, err := FS.ReadFile(name)
	if err != nil {
		t.Fatalf("read migration %s: %v", name, err)
	}
	return string(data)
}

// TestMigrationVersionsAreUnique guards the deployment trap that duplicate
// golang-migrate version numbers break CI at the "Run database migrations" step:
// when a branch falls behind main and two migrations claim the same number, the
// iofs source refuses to initialise. Catch it here rather than in CI.
func TestMigrationVersionsAreUnique(t *testing.T) {
	entries, err := FS.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	byVersion := map[string][]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		base := filepath.Base(e.Name())
		if !strings.HasSuffix(base, ".sql") {
			continue
		}
		parts := strings.SplitN(base, "_", 2)
		if len(parts) != 2 {
			continue
		}
		byVersion[parts[0]] = append(byVersion[parts[0]], base)
	}

	var collisions []string
	for version, files := range byVersion {
		ups, downs := 0, 0
		for _, f := range files {
			switch {
			case strings.HasSuffix(f, ".up.sql"):
				ups++
			case strings.HasSuffix(f, ".down.sql"):
				downs++
			}
		}
		if ups > 1 {
			collisions = append(collisions, fmt.Sprintf("version %s has %d up migrations: %v", version, ups, files))
		}
		if downs > 1 {
			collisions = append(collisions, fmt.Sprintf("version %s has %d down migrations: %v", version, downs, files))
		}
	}
	sort.Strings(collisions)
	if len(collisions) > 0 {
		t.Fatalf("duplicate migration versions:\n%s", strings.Join(collisions, "\n"))
	}
}

// TestAmazonDedupMigrationRestoresForceRLS guards the tenant-isolation invariant:
// the backfill has to release FORCE ROW LEVEL SECURITY to see every workspace's
// rows, and forgetting to put it back would silently let a future migration read
// across tenants. Every NO FORCE must have a matching FORCE later in the file.
func TestAmazonDedupMigrationRestoresForceRLS(t *testing.T) {
	sql := readMigration(t, amazonDedupUp)

	reNoForce := regexp.MustCompile(`(?i)ALTER TABLE (\w+) NO FORCE ROW LEVEL SECURITY`)
	reForce := regexp.MustCompile(`(?i)ALTER TABLE (\w+) FORCE ROW LEVEL SECURITY`)

	disabled := map[string]bool{}
	for _, m := range reNoForce.FindAllStringSubmatch(sql, -1) {
		disabled[m[1]] = true
	}
	if len(disabled) == 0 {
		t.Fatal("expected the backfill to release FORCE ROW LEVEL SECURITY")
	}

	// Re-scan only the tail after the last NO FORCE, which is where restores belong.
	lastNoForce := strings.LastIndex(sql, "NO FORCE ROW LEVEL SECURITY")
	tail := sql[lastNoForce:]
	restored := map[string]bool{}
	for _, m := range reForce.FindAllStringSubmatch(tail, -1) {
		restored[m[1]] = true
	}

	for table := range disabled {
		if !restored[table] {
			t.Errorf("migration disables FORCE ROW LEVEL SECURITY on %s but never restores it", table)
		}
	}
}

// TestAmazonDedupMigrationUpDownAreSymmetric guards that a rollback leaves no
// residue behind: everything 000053 adds must be dropped by its down migration.
func TestAmazonDedupMigrationUpDownAreSymmetric(t *testing.T) {
	up := readMigration(t, amazonDedupUp)
	down := readMigration(t, amazonDedupDown)

	wantInDown := []string{
		"duplicate_of_receipt_id",
		"receipts_duplicate_of_not_self",
		"idx_receipts_duplicate_of",
		"idx_receipts_ws_order_id",
	}
	for _, fragment := range wantInDown {
		if !strings.Contains(up, fragment) {
			t.Errorf("up migration never creates %q", fragment)
		}
		if !strings.Contains(down, fragment) {
			t.Errorf("down migration never drops %q", fragment)
		}
	}

	// The companion link must never point a receipt at itself.
	if !strings.Contains(up, "duplicate_of_receipt_id <> id") {
		t.Error("up migration is missing the self-reference CHECK on duplicate_of_receipt_id")
	}
	// Deleting the canonical receipt must clear the link rather than orphan the FK.
	if !strings.Contains(up, "ON DELETE SET NULL") {
		t.Error("duplicate_of_receipt_id must use ON DELETE SET NULL")
	}
}

// TestAmazonDedupBackfillSharesOneRanking guards the invariant that the three
// same-order/same-total passes pick the same canonical winner. If one pass drifts,
// it can park a row that another pass just promoted, or copy line items onto a
// different receipt than the one the surplus email was linked to.
func TestAmazonDedupBackfillSharesOneRanking(t *testing.T) {
	sql := readMigration(t, amazonDedupUp)

	if got := strings.Count(sql, amazonSharedRankOrder); got != 3 {
		t.Fatalf("expected the shared canonical ranking in all 3 same-total backfill passes, found %d\n"+
			"(if you changed the ordering, update every pass and amazonReceiptRankOrder "+
			"in internal/receipts/amazon_dedup.go)", got)
	}
}

// amazonBackfillStatement extracts one 000053 backfill statement verbatim: it
// starts at the WITH that opens the statement containing anchor and ends at the
// first semicolon after it. Every pass is a single WITH ... UPDATE ... ; with no
// inner semicolons, and each statement's WITH sits at column 0, so the scan is
// unambiguous.
func amazonBackfillStatement(t *testing.T, anchor string) string {
	t.Helper()
	sql := readMigration(t, amazonDedupUp)
	idx := strings.Index(sql, anchor)
	if idx < 0 {
		t.Fatalf("anchor %q not found in %s", anchor, amazonDedupUp)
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

// TestAmazonDedupBackfill1GuardsScopeAndReviewedRows guards the two scopes the
// same-order/same-total passes must not exceed:
//
//   - 1a fills metadata onto the partition winner, and the ranking deliberately
//     prefers MANUAL and split receipts. The live enrichment path
//     (enrichCanonicalAmazonReceiptTx) and Backfill 1b both refuse to touch
//     user-reviewed or split rows, so 1a's UPDATE must carry the same guards.
//   - 1c parks surplus emails. Its candidate CTE only ranks EMAIL Amazon rows,
//     but the UPDATE targets any receipt joining on order and rounded total —
//     without the same filters on the target it would irreversibly park a
//     user's UPLOAD receipt or a different retailer's receipt sharing the order
//     number.
func TestAmazonDedupBackfill1GuardsScopeAndReviewedRows(t *testing.T) {
	stmt1a := amazonBackfillStatement(t, "tax_amount = COALESCE(w.tax_amount, m.tax_amount)")
	for _, guard := range []string{
		"w.status <> 'MANUAL'::receipt_status",
		"w.splits_applied = FALSE",
	} {
		if !strings.Contains(stmt1a, guard) {
			t.Errorf("Backfill 1a must not enrich MANUAL or split winners; missing %q", guard)
		}
	}

	stmt1c := amazonBackfillStatement(t, "duplicate_of_receipt_id = w.id")
	for _, guard := range []string{
		"r.source = 'EMAIL'",
		"LOWER(r.merchant_name) LIKE 'amazon%'",
	} {
		if !strings.Contains(stmt1c, guard) {
			t.Errorf("Backfill 1c must only park EMAIL Amazon receipts; missing %q", guard)
		}
	}
}

// TestAmazonDedupBackfill2PrefersPricedCanon guards the parent choice in Backfill 2:
// an older status-only email must never outrank a priced confirmation for the same
// order. A shipped notice routinely arrives before the confirmation, so without the
// has_price preference the oldest status email wins on created_at, the status emails
// chain onto it, and the priced receipt never becomes the head the modal shows.
//
// The has_price expression must also stay NULL-safe. Status-only rows carry
// total_amount NULL, and (NULL > 0) is NULL; PostgreSQL sorts NULLs FIRST under
// ORDER BY ... DESC, so a bare (r.total_amount > 0) would rank the status-only
// emails ahead of the priced receipt and invert the whole preference.
func TestAmazonDedupBackfill2PrefersPricedCanon(t *testing.T) {
	sql := readMigration(t, amazonDedupUp)

	const safeHasPrice = "COALESCE(r.total_amount > 0, FALSE) AS has_price"
	if got := strings.Count(sql, safeHasPrice); got != 1 {
		t.Fatalf("expected the canon CTE to expose a NULL-safe has_price exactly once, found %d", got)
	}
	if got := strings.Count(sql, "(r.total_amount > 0) AS has_price"); got != 0 {
		t.Fatal("has_price must not revert to the bare (r.total_amount > 0) expression: " +
			"NULL sorts FIRST under DESC and would outrank priced receipts")
	}
	if got := strings.Count(sql, "(c.has_price) DESC"); got != 1 {
		t.Fatalf("expected the canon ranking to prefer priced receipts exactly once, found %d", got)
	}

	rankedStart := strings.Index(sql, "ranked_canon AS (")
	if rankedStart < 0 {
		t.Fatal("ranked_canon CTE not found in the migration")
	}
	ranked := sql[rankedStart:]
	priceIdx := strings.Index(ranked, "(c.has_price) DESC")
	ageIdx := strings.Index(ranked, "c.created_at ASC")
	if priceIdx < 0 || ageIdx < 0 || priceIdx > ageIdx {
		t.Error("has_price must be ordered before the created_at tiebreak in ranked_canon")
	}
}

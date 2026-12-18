package migrations

import (
	"strings"
	"testing"
)

// TestReceiptVisionMigrationGrantsAppRole guards the deployment-order trap:
// existing installs provisioned budget_app_user before receipt_vision_settings
// existed and have no default privileges covering new tables, so the migration
// itself must grant the role access — CI only passes because ci.yml re-grants
// everything after `migrate up`, masking a missing grant. The grant must stay
// guarded by a pg_roles existence check so fresh installs (role created after
// migrations run) do not fail.
func TestReceiptVisionMigrationGrantsAppRole(t *testing.T) {
	data, err := FS.ReadFile("000045_receipt_vision_settings_and_warnings.up.sql")
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	sql := string(data)

	const grant = "GRANT ALL PRIVILEGES ON receipt_vision_settings TO budget_app_user"
	grantIdx := strings.Index(sql, grant)
	if grantIdx < 0 {
		t.Fatalf("migration is missing %q", grant)
	}
	guardIdx := strings.Index(sql, "pg_roles")
	if guardIdx < 0 || guardIdx > grantIdx {
		t.Fatal("grant must be guarded by an IF EXISTS (pg_roles ...) check so fresh installs succeed")
	}
}

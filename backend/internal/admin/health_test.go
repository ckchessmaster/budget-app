package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/admin"
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/google/uuid"
	"go.temporal.io/api/serviceerror"
)

type stubTemporalHealth struct {
	err error
}

func (s stubTemporalHealth) CheckHealth(_ context.Context) error {
	return s.err
}

type stubVisibilityClient struct {
	counts       admin.FailedWorkflowCounts
	err          error
	recentFailed []admin.FailedWorkflowDetail
	taskQueue    admin.TaskQueueHealth
	schedules    []admin.TemporalScheduleInfo
	deletedIDs   []string
	deleteErr    error
}

func (s *stubVisibilityClient) ListFailedWorkflowsSince(_ context.Context, _ time.Time) (admin.FailedWorkflowCounts, error) {
	return s.counts, s.err
}

func (s *stubVisibilityClient) ListRecentFailedWorkflows(_ context.Context, _ time.Time, _ int) ([]admin.FailedWorkflowDetail, error) {
	return s.recentFailed, nil
}

func (s *stubVisibilityClient) DescribeTaskQueueHealth(_ context.Context, _ string) (admin.TaskQueueHealth, error) {
	if s.taskQueue.TaskQueue == "" {
		return admin.TaskQueueHealth{TaskQueue: "budget-sync-queue", WorkflowPollers: 1, ActivityPollers: 1}, nil
	}
	return s.taskQueue, nil
}

func (s *stubVisibilityClient) ListWorkspaceSchedules(_ context.Context) ([]admin.TemporalScheduleInfo, error) {
	return s.schedules, nil
}

func (s *stubVisibilityClient) DeleteSchedule(_ context.Context, scheduleID string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.deletedIDs = append(s.deletedIDs, scheduleID)
	return nil
}

func TestAdminHealth(t *testing.T) {
	adminPool, appPool := openAdminTestPools(t)
	ctx := context.Background()

	adminID := uuid.New()
	wsID := uuid.New()
	adminEmail := "health-admin-" + adminID.String()[:8] + "@example.com"

	_, err := adminPool.Exec(ctx, `
		INSERT INTO platform_users (user_id, email, display_name, is_active)
		VALUES ($1, $2, 'Health Admin', TRUE)
	`, adminID, adminEmail)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	_, err = adminPool.Exec(ctx, `
		INSERT INTO workspaces (id, name, is_demo, owner_user_id)
		VALUES ($1, 'Health Test Budget', FALSE, $2)
	`, wsID, adminID)
	if err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	_, err = adminPool.Exec(ctx, `
		INSERT INTO workspace_members (workspace_id, user_id, role)
		VALUES ($1, $2, 'owner')
	`, wsID, adminID)
	if err != nil {
		t.Fatalf("seed member: %v", err)
	}
	_, err = adminPool.Exec(ctx, `
		INSERT INTO simplefin_connections (workspace_id, encrypted_claim_token, last_synced_at, last_sync_status)
		VALUES ($1, 'enc', NOW() - INTERVAL '1 hour', 'OK')
	`, wsID)
	if err != nil {
		t.Fatalf("seed simplefin_connections: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = adminPool.Exec(bg, "DELETE FROM outbound_email_logs WHERE template = 'health_test'")
		_, _ = adminPool.Exec(bg, "DELETE FROM workspaces WHERE id = $1", wsID)
		_, _ = adminPool.Exec(bg, "DELETE FROM platform_users WHERE user_id = $1", adminID)
	})

	orphanedWSID := uuid.New()
	visStub := &stubVisibilityClient{
		schedules: []admin.TemporalScheduleInfo{
			{
				ScheduleID:   "bank-sync-" + wsID.String(),
				WorkflowType: "BankSyncWorkflow",
				WorkspaceID:  &wsID,
			},
			{
				ScheduleID:   "bank-sync-" + orphanedWSID.String(),
				WorkflowType: "BankSyncWorkflow",
				WorkspaceID:  &orphanedWSID,
			},
		},
	}
	metricsRec := middleware.NewAPIMetricsRecorder()
	metricsRec.Record(http.MethodGet, "/api/v1/insights/balance-sheet", http.StatusOK, 42*time.Millisecond)

	h := admin.NewHandler(appPool, newTestVault(t), nil, nil, visStub, stubTemporalHealth{}, "https://budget.example.com").
		WithMetrics(metricsRec).
		WithIntegrations(admin.IntegrationReadiness{Plaid: true, Stripe: true})
	router := setupAdminRouter(h, adminID, adminEmail)

	// 1. Healthy baseline (unless another test left stale rows; verify our workspace is not in stale_or_errored)
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/v1/admin/health", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("GetHealth = %d: %s", rec1.Code, rec1.Body.String())
	}
	var resp1 admin.HealthResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if resp1.Dependencies["postgres"].Status != "ok" || resp1.Dependencies["temporal"].Status != "ok" {
		t.Fatalf("unexpected dependencies: %+v", resp1.Dependencies)
	}
	if resp1.SimpleFIN.ConfiguredWorkspaces < 1 {
		t.Fatalf("expected >= 1 configured workspace, got %d", resp1.SimpleFIN.ConfiguredWorkspaces)
	}

	// 2. Stale (> 12h) SimpleFIN sync triggers degraded and lists workspace
	if _, err := adminPool.Exec(ctx, `
		UPDATE simplefin_connections
		SET last_synced_at = NOW() - INTERVAL '14 hours',
		    last_sync_status = 'ERROR',
		    last_sync_error = 'HTTP 403: Access token revoked'
		WHERE workspace_id = $1
	`, wsID); err != nil {
		t.Fatalf("update simplefin_connections: %v", err)
	}

	visStub.counts = admin.FailedWorkflowCounts{
		FailedBankSyncs: 2,
	}
	if _, err := adminPool.Exec(ctx, `
		INSERT INTO outbound_email_logs (template, status, error_message)
		VALUES ('health_test', 'SENT', NULL), ('health_test', 'FAILED', 'rate limited')
	`); err != nil {
		t.Fatalf("seed outbound_email_logs: %v", err)
	}

	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v1/admin/health", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("GetHealth degraded = %d: %s", rec2.Code, rec2.Body.String())
	}
	var resp2 admin.HealthResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if resp2.Status != "degraded" {
		t.Fatalf("Status = %q, want degraded", resp2.Status)
	}
	if resp2.TemporalWorkflows24h.FailedBankSyncs != 2 {
		t.Fatalf("FailedBankSyncs = %d, want 2", resp2.TemporalWorkflows24h.FailedBankSyncs)
	}
	if resp2.OutboundEmail24h.Sent < 1 || resp2.OutboundEmail24h.Failed < 1 {
		t.Fatalf("unexpected OutboundEmail24h: %+v", resp2.OutboundEmail24h)
	}
	foundStale := false
	for _, s := range resp2.SimpleFIN.StaleOrErrored {
		if s.WorkspaceID == wsID && s.Status == "ERROR" {
			foundStale = true
		}
	}
	if !foundStale {
		t.Fatalf("expected workspace %s in stale_or_errored: %+v", wsID, resp2.SimpleFIN.StaleOrErrored)
	}
	if resp2.APIMetrics.TotalRequests != 1 || len(resp2.APIMetrics.SlowestRoutes) != 1 {
		t.Fatalf("unexpected APIMetrics: %+v", resp2.APIMetrics)
	}
	if resp2.Postgres.Pool.MaxConns <= 0 {
		t.Fatalf("expected positive Postgres MaxConns, got %+v", resp2.Postgres.Pool)
	}
	if len(resp2.Postgres.Tables) == 0 {
		t.Fatal("expected PostgreSQL table stats, got none")
	}
	if resp2.Postgres.DatabaseSizeMB <= 0 {
		t.Fatalf("expected positive DatabaseSizeMB, got %v", resp2.Postgres.DatabaseSizeMB)
	}
	for i, tbl := range resp2.Postgres.Tables {
		if tbl.DeadTupleRatio < 0 || tbl.DeadTupleRatio > 1 {
			t.Fatalf("table %s DeadTupleRatio out of [0,1]: %v", tbl.TableName, tbl.DeadTupleRatio)
		}
		if tbl.SeqScanRatio < 0 || tbl.SeqScanRatio > 1 {
			t.Fatalf("table %s SeqScanRatio out of [0,1]: %v", tbl.TableName, tbl.SeqScanRatio)
		}
		if i > 0 {
			prev := resp2.Postgres.Tables[i-1]
			if tbl.LiveTuples > prev.LiveTuples ||
				(tbl.LiveTuples == prev.LiveTuples && tbl.SeqScan > prev.SeqScan) {
				t.Fatalf("tables not ordered descending by (LiveTuples, SeqScan): %s(%d,%d) after %s(%d,%d)",
					tbl.TableName, tbl.LiveTuples, tbl.SeqScan, prev.TableName, prev.LiveTuples, prev.SeqScan)
			}
		}
	}
	if len(resp2.Schedules) != 2 || resp2.Schedules[0].Orphaned || !resp2.Schedules[1].Orphaned {
		t.Fatalf("unexpected schedule orphan detection: %+v", resp2.Schedules)
	}

	// 3. Delete schedule validation and execution
	badDel := httptest.NewRecorder()
	router.ServeHTTP(badDel, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/health/schedules/invalid-id", nil))
	if badDel.Code != http.StatusBadRequest {
		t.Fatalf("invalid schedule delete = %d, want 400", badDel.Code)
	}

	okDel := httptest.NewRecorder()
	router.ServeHTTP(okDel, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/health/schedules/bank-sync-"+orphanedWSID.String(), nil))
	if okDel.Code != http.StatusNoContent {
		t.Fatalf("valid schedule delete = %d, want 204", okDel.Code)
	}
	if len(visStub.deletedIDs) != 1 || visStub.deletedIDs[0] != "bank-sync-"+orphanedWSID.String() {
		t.Fatalf("deletedIDs = %+v", visStub.deletedIDs)
	}

	visStub.deleteErr = serviceerror.NewNotFound("not found")
	nfDel := httptest.NewRecorder()
	router.ServeHTTP(nfDel, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/health/schedules/bank-sync-"+orphanedWSID.String(), nil))
	if nfDel.Code != http.StatusNotFound {
		t.Fatalf("not-found schedule delete = %d, want 404", nfDel.Code)
	}
}

package admin

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	enumspb "go.temporal.io/api/enums/v1"
	failurepb "go.temporal.io/api/failure/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
)

type APIMetricsProvider interface {
	Snapshot() middleware.APIMetricsSnapshot
}

type IntegrationReadiness struct {
	SimpleFIN bool `json:"simplefin"`
	Plaid     bool `json:"plaid"`
	Stripe    bool `json:"stripe"`
	Resend    bool `json:"resend"`
	WebPush   bool `json:"web_push"`
	Receipts  bool `json:"receipts"`
}

type FailedWorkflowCounts struct {
	FailedBankSyncs        int `json:"failed_bank_syncs"`
	FailedPlaidSyncs       int `json:"failed_plaid_syncs"`
	FailedStripeSyncs      int `json:"failed_stripe_syncs"`
	FailedReceiptWorkflows int `json:"failed_receipt_workflows"`
	FailedInviteEmails     int `json:"failed_invite_emails"`
	Other                  int `json:"other"`
}

type FailedWorkflowDetail struct {
	WorkflowID    string     `json:"workflow_id"`
	RunID         string     `json:"run_id"`
	WorkflowType  string     `json:"workflow_type"`
	WorkspaceID   *uuid.UUID `json:"workspace_id,omitempty"`
	WorkspaceName *string    `json:"workspace_name,omitempty"`
	CloseTime     time.Time  `json:"close_time"`
	ErrorMessage  string     `json:"error_message"`
}

type TaskQueueHealth struct {
	TaskQueue       string `json:"task_queue"`
	WorkflowPollers int    `json:"workflow_pollers"`
	ActivityPollers int    `json:"activity_pollers"`
}

type TemporalScheduleInfo struct {
	ScheduleID    string     `json:"schedule_id"`
	WorkflowType  string     `json:"workflow_type"`
	WorkspaceID   *uuid.UUID `json:"workspace_id,omitempty"`
	WorkspaceName *string    `json:"workspace_name,omitempty"`
	NextRunAt     *time.Time `json:"next_run_at,omitempty"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	Paused        bool       `json:"paused"`
	Orphaned      bool       `json:"orphaned"`
}

type WorkflowVisibilityClient interface {
	ListFailedWorkflowsSince(ctx context.Context, since time.Time) (FailedWorkflowCounts, error)
}

type TemporalOpsProvider interface {
	ListRecentFailedWorkflows(ctx context.Context, since time.Time, limit int) ([]FailedWorkflowDetail, error)
	DescribeTaskQueueHealth(ctx context.Context, taskQueue string) (TaskQueueHealth, error)
	ListWorkspaceSchedules(ctx context.Context) ([]TemporalScheduleInfo, error)
	DeleteSchedule(ctx context.Context, scheduleID string) error
}

type TemporalVisibilityClient struct {
	Client    client.Client
	Namespace string
}

func NewTemporalVisibilityClient(c client.Client, namespace string) *TemporalVisibilityClient {
	if c == nil {
		return nil
	}
	return &TemporalVisibilityClient{
		Client:    c,
		Namespace: namespace,
	}
}

func (v *TemporalVisibilityClient) ListFailedWorkflowsSince(ctx context.Context, since time.Time) (FailedWorkflowCounts, error) {
	var counts FailedWorkflowCounts
	if v == nil || v.Client == nil {
		return counts, fmt.Errorf("temporal client is not configured")
	}

	query := fmt.Sprintf("ExecutionStatus = 'Failed' AND CloseTime >= '%s'", since.UTC().Format(time.RFC3339))
	var nextToken []byte
	for page := 0; page < 5; page++ {
		resp, err := v.Client.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{
			Namespace:     v.Namespace,
			PageSize:      200,
			NextPageToken: nextToken,
			Query:         query,
		})
		if err != nil {
			return counts, err
		}
		for _, exec := range resp.GetExecutions() {
			switch exec.GetType().GetName() {
			case "BankSyncWorkflow":
				counts.FailedBankSyncs++
			case "PlaidSyncWorkflow":
				counts.FailedPlaidSyncs++
			case "StripeSyncWorkflow":
				counts.FailedStripeSyncs++
			case "ReceiptReconcileWorkflow", "ReceiptReparseWorkflow":
				counts.FailedReceiptWorkflows++
			case "SendWorkspaceInviteWorkflow", "SendPlatformInviteWorkflow":
				counts.FailedInviteEmails++
			default:
				counts.Other++
			}
		}
		if len(resp.GetNextPageToken()) == 0 {
			break
		}
		nextToken = resp.GetNextPageToken()
	}
	return counts, nil
}

var uuidSubstringRegex = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

func extractWorkspaceUUID(id string) *uuid.UUID {
	match := uuidSubstringRegex.FindString(id)
	if match == "" {
		return nil
	}
	parsed, err := uuid.Parse(match)
	if err != nil {
		return nil
	}
	return &parsed
}

func extractFailureMessage(f *failurepb.Failure) string {
	var parts []string
	cur := f
	for depth := 0; cur != nil && depth < 4; depth++ {
		msg := strings.TrimSpace(cur.GetMessage())
		if msg != "" && (len(parts) == 0 || parts[len(parts)-1] != msg) {
			parts = append(parts, msg)
		}
		cur = cur.GetCause()
	}
	combined := strings.Join(parts, ": ")
	if combined == "" {
		return "Workflow execution failed"
	}
	if len(combined) > 240 {
		return combined[:237] + "..."
	}
	return combined
}

func (v *TemporalVisibilityClient) ListRecentFailedWorkflows(ctx context.Context, since time.Time, limit int) ([]FailedWorkflowDetail, error) {
	if v == nil || v.Client == nil {
		return nil, fmt.Errorf("temporal client is not configured")
	}
	if limit <= 0 {
		limit = 25
	}

	query := fmt.Sprintf("ExecutionStatus = 'Failed' AND CloseTime >= '%s'", since.UTC().Format(time.RFC3339))
	resp, err := v.Client.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{
		Namespace: v.Namespace,
		PageSize:  int32(limit),
		Query:     query,
	})
	if err != nil {
		return nil, err
	}

	execs := resp.GetExecutions()
	details := make([]FailedWorkflowDetail, len(execs))
	sem := make(chan struct{}, 5)
	var wg sync.WaitGroup

	for i, exec := range execs {
		wfID := exec.GetExecution().GetWorkflowId()
		runID := exec.GetExecution().GetRunId()
		wfType := exec.GetType().GetName()
		var closeTime time.Time
		if exec.GetCloseTime() != nil {
			closeTime = exec.GetCloseTime().AsTime().UTC()
		}
		details[i] = FailedWorkflowDetail{
			WorkflowID:   wfID,
			RunID:        runID,
			WorkflowType: wfType,
			WorkspaceID:  extractWorkspaceUUID(wfID),
			CloseTime:    closeTime,
			ErrorMessage: "Workflow execution failed",
		}

		wg.Add(1)
		go func(idx int, id, rID string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			hCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
			defer cancel()

			iter := v.Client.GetWorkflowHistory(hCtx, id, rID, false, enumspb.HISTORY_EVENT_FILTER_TYPE_CLOSE_EVENT)
			for iter.HasNext() {
				ev, evErr := iter.Next()
				if evErr != nil {
					break
				}
				if attrs := ev.GetWorkflowExecutionFailedEventAttributes(); attrs != nil {
					details[idx].ErrorMessage = extractFailureMessage(attrs.GetFailure())
					break
				}
			}
		}(i, wfID, runID)
	}
	wg.Wait()

	return details, nil
}

func (v *TemporalVisibilityClient) DescribeTaskQueueHealth(ctx context.Context, taskQueue string) (TaskQueueHealth, error) {
	health := TaskQueueHealth{TaskQueue: taskQueue}
	if v == nil || v.Client == nil {
		return health, fmt.Errorf("temporal client is not configured")
	}

	wfResp, err := v.Client.DescribeTaskQueue(ctx, taskQueue, enumspb.TASK_QUEUE_TYPE_WORKFLOW)
	if err != nil {
		return health, err
	}
	actResp, err := v.Client.DescribeTaskQueue(ctx, taskQueue, enumspb.TASK_QUEUE_TYPE_ACTIVITY)
	if err != nil {
		return health, err
	}

	health.WorkflowPollers = len(wfResp.GetPollers())
	health.ActivityPollers = len(actResp.GetPollers())
	return health, nil
}

func (v *TemporalVisibilityClient) ListWorkspaceSchedules(ctx context.Context) ([]TemporalScheduleInfo, error) {
	if v == nil || v.Client == nil {
		return nil, fmt.Errorf("temporal client is not configured")
	}

	iter, err := v.Client.ScheduleClient().List(ctx, client.ScheduleListOptions{PageSize: 100})
	if err != nil {
		return nil, err
	}

	schedules := []TemporalScheduleInfo{}
	for iter.HasNext() {
		entry, err := iter.Next()
		if err != nil {
			return schedules, err
		}
		info := TemporalScheduleInfo{
			ScheduleID:   entry.ID,
			WorkflowType: entry.WorkflowType.Name,
			WorkspaceID:  extractWorkspaceUUID(entry.ID),
			Paused:       entry.Paused,
		}
		if len(entry.NextActionTimes) > 0 {
			t := entry.NextActionTimes[0].UTC()
			info.NextRunAt = &t
		}
		if len(entry.RecentActions) > 0 {
			last := entry.RecentActions[len(entry.RecentActions)-1]
			t := last.ActualTime.UTC()
			if t.IsZero() {
				t = last.ScheduleTime.UTC()
			}
			if !t.IsZero() {
				info.LastRunAt = &t
			}
		}
		schedules = append(schedules, info)
	}
	return schedules, nil
}

func (v *TemporalVisibilityClient) DeleteSchedule(ctx context.Context, scheduleID string) error {
	if v == nil || v.Client == nil {
		return fmt.Errorf("temporal client is not configured")
	}
	return v.Client.ScheduleClient().GetHandle(ctx, scheduleID).Delete(ctx)
}

type TemporalSDKHealthChecker struct {
	Client client.Client
}

func (t TemporalSDKHealthChecker) CheckHealth(ctx context.Context) error {
	return temporalinternal.HealthCheck(ctx, t.Client)
}

type DependencyHealth struct {
	Status    string `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
}

type StaleOrErroredSimpleFIN struct {
	WorkspaceID   uuid.UUID  `json:"workspace_id"`
	WorkspaceName string     `json:"workspace_name"`
	Status        string     `json:"status"`
	LastSyncedAt  *time.Time `json:"last_synced_at,omitempty"`
	ErrorSummary  *string    `json:"error_summary,omitempty"`
}

type SimpleFINHealth struct {
	ConfiguredWorkspaces int                       `json:"configured_workspaces"`
	StaleOrErrored       []StaleOrErroredSimpleFIN `json:"stale_or_errored"`
}

type BankProviderSummary struct {
	Provider     string `json:"provider"`
	Configured   bool   `json:"configured"`
	TotalItems   int    `json:"total_items"`
	ActiveItems  int    `json:"active_items"`
	ErroredItems int    `json:"errored_items"`
	StaleItems   int    `json:"stale_items"`
}

type BankProviderIssue struct {
	Provider      string     `json:"provider"`
	WorkspaceID   uuid.UUID  `json:"workspace_id"`
	WorkspaceName string     `json:"workspace_name"`
	ItemName      string     `json:"item_name"`
	Status        string     `json:"status"`
	LastSyncedAt  *time.Time `json:"last_synced_at,omitempty"`
	ErrorSummary  *string    `json:"error_summary,omitempty"`
}

type BankProvidersHealth struct {
	Summaries []BankProviderSummary `json:"summaries"`
	Issues    []BankProviderIssue   `json:"issues"`
}

type PostgresPoolStats struct {
	AcquiredConns     int32 `json:"acquired_conns"`
	IdleConns         int32 `json:"idle_conns"`
	TotalConns        int32 `json:"total_conns"`
	MaxConns          int32 `json:"max_conns"`
	EmptyAcquireCount int64 `json:"empty_acquire_count"`
}

type PostgresTableStat struct {
	TableName      string     `json:"table_name"`
	LiveTuples     int64      `json:"live_tuples"`
	DeadTuples     int64      `json:"dead_tuples"`
	DeadTupleRatio float64    `json:"dead_tuple_ratio"`
	SeqScan        int64      `json:"seq_scan"`
	IdxScan        int64      `json:"idx_scan"`
	SeqScanRatio   float64    `json:"seq_scan_ratio"`
	LastAnalyzeAt  *time.Time `json:"last_analyze_at,omitempty"`
	StatsStale     bool       `json:"stats_stale,omitempty"`
	Warning        string     `json:"warning,omitempty"`
}

type PostgresHealth struct {
	Pool           PostgresPoolStats   `json:"pool"`
	DatabaseSizeMB float64             `json:"database_size_mb"`
	CacheHitRatio  float64             `json:"cache_hit_ratio"`
	StatsResetAt   *time.Time          `json:"stats_reset_at,omitempty"`
	Tables         []PostgresTableStat `json:"tables"`
}

// finalizePostgresTableStat computes the dead-tuple and sequential-scan ratios and
// applies the health warning thresholds. LiveTuples carries the effective row count
// (live cumulative stats or the pg_class.reltuples fallback after a stats reset).
// StatsStale is intentionally independent so stale stats never suppress warnings.
func finalizePostgresTableStat(ts PostgresTableStat) PostgresTableStat {
	if totalTup := ts.LiveTuples + ts.DeadTuples; totalTup > 0 {
		ts.DeadTupleRatio = math.Round(float64(ts.DeadTuples)/float64(totalTup)*10000) / 10000
	}
	if totalScan := ts.SeqScan + ts.IdxScan; totalScan > 0 {
		ts.SeqScanRatio = math.Round(float64(ts.SeqScan)/float64(totalScan)*10000) / 10000
	}
	if ts.LiveTuples >= 1000 {
		if ts.SeqScanRatio > 0.5 && ts.SeqScan > ts.IdxScan {
			ts.Warning = "high_seq_scan"
		} else if ts.DeadTupleRatio > 0.2 {
			ts.Warning = "high_dead_tuples"
		}
	}
	return ts
}

type RuntimeHealth struct {
	UptimeSeconds int64   `json:"uptime_seconds"`
	GoVersion     string  `json:"go_version"`
	Goroutines    int     `json:"goroutines"`
	HeapAllocMB   float64 `json:"heap_alloc_mb"`
}

type OutboundEmailHealth24h struct {
	Sent   int `json:"sent"`
	Failed int `json:"failed"`
}

type HealthResponse struct {
	Status                string                        `json:"status"`
	CheckedAt             time.Time                     `json:"checked_at"`
	Dependencies          map[string]DependencyHealth   `json:"dependencies"`
	SimpleFIN             SimpleFINHealth               `json:"simplefin"`
	BankProviders         BankProvidersHealth           `json:"bank_providers"`
	TemporalWorkflows24h  FailedWorkflowCounts          `json:"temporal_workflows_24h"`
	RecentFailedWorkflows []FailedWorkflowDetail        `json:"recent_failed_workflows"`
	TaskQueue             *TaskQueueHealth              `json:"task_queue,omitempty"`
	Schedules             []TemporalScheduleInfo        `json:"schedules"`
	OutboundEmail24h      OutboundEmailHealth24h        `json:"outbound_email_24h"`
	APIMetrics            middleware.APIMetricsSnapshot `json:"api_metrics"`
	Postgres              PostgresHealth                `json:"postgres"`
	Runtime               RuntimeHealth                 `json:"runtime"`
	Integrations          IntegrationReadiness          `json:"integrations"`
}

func (h *Handler) GetHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now().UTC()
	overallStatus := "ok"

	deps := make(map[string]DependencyHealth, 2)

	// 1. PostgreSQL ping + latency
	pgStart := time.Now()
	if h.pool == nil {
		deps["postgres"] = DependencyHealth{Status: "unconfigured", LatencyMS: 0}
		overallStatus = "degraded"
	} else if err := h.pool.Ping(ctx); err != nil {
		deps["postgres"] = DependencyHealth{Status: "error", LatencyMS: time.Since(pgStart).Milliseconds()}
		overallStatus = "degraded"
	} else {
		deps["postgres"] = DependencyHealth{Status: "ok", LatencyMS: time.Since(pgStart).Milliseconds()}
	}

	// 2. Temporal ping + latency
	tStart := time.Now()
	if h.temporalHealth == nil {
		deps["temporal"] = DependencyHealth{Status: "unconfigured", LatencyMS: 0}
		overallStatus = "degraded"
	} else {
		tCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		tErr := h.temporalHealth.CheckHealth(tCtx)
		cancel()
		if tErr != nil {
			deps["temporal"] = DependencyHealth{Status: "error", LatencyMS: time.Since(tStart).Milliseconds()}
			overallStatus = "degraded"
		} else {
			deps["temporal"] = DependencyHealth{Status: "ok", LatencyMS: time.Since(tStart).Milliseconds()}
		}
	}

	// 3. Metadata, bank providers, outbound email & Postgres health
	sfHealth := SimpleFINHealth{
		StaleOrErrored: []StaleOrErroredSimpleFIN{},
	}
	sfSummary := BankProviderSummary{Provider: "simplefin", Configured: true}
	plaidSummary := BankProviderSummary{Provider: "plaid", Configured: h.integrations.Plaid}
	stripeSummary := BankProviderSummary{Provider: "stripe", Configured: h.integrations.Stripe}
	bankIssues := []BankProviderIssue{}

	var emailHealth OutboundEmailHealth24h
	pgHealth := PostgresHealth{
		Tables: []PostgresTableStat{},
	}
	if h.pool != nil {
		stat := h.pool.Stat()
		pgHealth.Pool = PostgresPoolStats{
			AcquiredConns:     stat.AcquiredConns(),
			IdleConns:         stat.IdleConns(),
			TotalConns:        stat.TotalConns(),
			MaxConns:          stat.MaxConns(),
			EmptyAcquireCount: stat.EmptyAcquireCount(),
		}
	}

	workspaceNames := make(map[uuid.UUID]string)
	hasWorkspaceNames := false
	staleCutoff := now.Add(-12 * time.Hour)

	if h.pool != nil {
		err := db.WithPlatformAdminTx(ctx, h.pool, func(tx pgx.Tx) error {
			// Workspace names (includes demo workspaces) for orphan detection
			wsRows, err := tx.Query(ctx, `
				SELECT workspace_id, workspace_name
				FROM platform_workspace_metadata
			`)
			if err != nil {
				return err
			}
			for wsRows.Next() {
				var id uuid.UUID
				var name string
				if err := wsRows.Scan(&id, &name); err != nil {
					wsRows.Close()
					return err
				}
				workspaceNames[id] = name
			}
			wsRows.Close()
			if err := wsRows.Err(); err != nil {
				return err
			}
			hasWorkspaceNames = true

			// SimpleFIN overview
			rows, err := tx.Query(ctx, `
				SELECT workspace_id, workspace_name, simplefin_last_synced_at, simplefin_status, simplefin_error
				FROM admin_workspace_overview
				WHERE simplefin_status <> 'NOT_CONFIGURED'
				ORDER BY workspace_name ASC
			`)
			if err != nil {
				return err
			}
			for rows.Next() {
				var wsID uuid.UUID
				var wsName string
				var lastSynced *time.Time
				var sfStatus string
				var sfErr *string
				if err := rows.Scan(&wsID, &wsName, &lastSynced, &sfStatus, &sfErr); err != nil {
					rows.Close()
					return err
				}
				sfHealth.ConfiguredWorkspaces++
				sfSummary.TotalItems++
				isStale := lastSynced == nil || lastSynced.Before(staleCutoff)
				if sfStatus == "ERROR" || isStale {
					reportStatus := sfStatus
					if reportStatus == "OK" && isStale {
						reportStatus = "STALE"
					}
					if sfStatus == "ERROR" {
						sfSummary.ErroredItems++
					} else {
						sfSummary.StaleItems++
					}
					sfHealth.StaleOrErrored = append(sfHealth.StaleOrErrored, StaleOrErroredSimpleFIN{
						WorkspaceID:   wsID,
						WorkspaceName: wsName,
						Status:        reportStatus,
						LastSyncedAt:  lastSynced,
						ErrorSummary:  sfErr,
					})
					bankIssues = append(bankIssues, BankProviderIssue{
						Provider:      "simplefin",
						WorkspaceID:   wsID,
						WorkspaceName: wsName,
						ItemName:      "SimpleFIN Bridge",
						Status:        reportStatus,
						LastSyncedAt:  lastSynced,
						ErrorSummary:  sfErr,
					})
				} else {
					sfSummary.ActiveItems++
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}

			// Plaid items
			plaidRows, err := tx.Query(ctx, `
				SELECT workspace_id, plaid_item_id, institution_name, status,
				       last_synced_at, last_sync_status, last_sync_error
				FROM admin_plaid_list_items()
			`)
			if err != nil {
				return err
			}
			for plaidRows.Next() {
				var wsID *uuid.UUID
				var plaidItemID, instName, status, syncStatus string
				var lastSynced *time.Time
				var syncErr *string
				if err := plaidRows.Scan(&wsID, &plaidItemID, &instName, &status, &lastSynced, &syncStatus, &syncErr); err != nil {
					plaidRows.Close()
					return err
				}
				if strings.HasPrefix(plaidItemID, "pending:") || status == "removed" {
					continue
				}
				plaidSummary.TotalItems++
				isStale := lastSynced == nil || lastSynced.Before(staleCutoff)
				isErr := status == "login_required" || status == "revoked" || syncStatus == "ERROR"
				if isErr || isStale {
					reportStatus := status
					if isErr && syncStatus == "ERROR" && status == "active" {
						reportStatus = "ERROR"
					} else if !isErr && isStale {
						reportStatus = "STALE"
					}
					if isErr {
						plaidSummary.ErroredItems++
					} else {
						plaidSummary.StaleItems++
					}
					var resolvedWSID uuid.UUID
					wsName := "Unknown"
					if wsID != nil {
						resolvedWSID = *wsID
						if n, ok := workspaceNames[*wsID]; ok {
							wsName = n
						}
					}
					bankIssues = append(bankIssues, BankProviderIssue{
						Provider:      "plaid",
						WorkspaceID:   resolvedWSID,
						WorkspaceName: wsName,
						ItemName:      instName,
						Status:        reportStatus,
						LastSyncedAt:  lastSynced,
						ErrorSummary:  syncErr,
					})
				} else {
					plaidSummary.ActiveItems++
				}
			}
			plaidRows.Close()
			if err := plaidRows.Err(); err != nil {
				return err
			}

			// Stripe FC accounts
			stripeRows, err := tx.Query(ctx, `
				SELECT workspace_id, institution_name, display_name, status,
				       subscribed_transactions, last_synced_at, last_sync_status, last_sync_error, removed_at
				FROM admin_stripe_list_accounts()
			`)
			if err != nil {
				return err
			}
			for stripeRows.Next() {
				var wsID uuid.UUID
				var instName, displayName, status, syncStatus string
				var subscribedTx bool
				var lastSynced, removedAt *time.Time
				var syncErr *string
				if err := stripeRows.Scan(&wsID, &instName, &displayName, &status, &subscribedTx, &lastSynced, &syncStatus, &syncErr, &removedAt); err != nil {
					stripeRows.Close()
					return err
				}
				if removedAt != nil || status == "disconnected" {
					continue
				}
				stripeSummary.TotalItems++
				isStale := subscribedTx && (lastSynced == nil || lastSynced.Before(staleCutoff))
				isErr := status != "active" || syncStatus == "ERROR"
				if isErr || isStale {
					reportStatus := status
					if isErr && syncStatus == "ERROR" && status == "active" {
						reportStatus = "ERROR"
					} else if !isErr && isStale {
						reportStatus = "STALE"
					}
					if isErr {
						stripeSummary.ErroredItems++
					} else {
						stripeSummary.StaleItems++
					}
					wsName := "Unknown"
					if n, ok := workspaceNames[wsID]; ok {
						wsName = n
					}
					itemName := instName
					if displayName != "" {
						itemName = instName + " (" + displayName + ")"
					}
					bankIssues = append(bankIssues, BankProviderIssue{
						Provider:      "stripe",
						WorkspaceID:   wsID,
						WorkspaceName: wsName,
						ItemName:      itemName,
						Status:        reportStatus,
						LastSyncedAt:  lastSynced,
						ErrorSummary:  syncErr,
					})
				} else {
					stripeSummary.ActiveItems++
				}
			}
			stripeRows.Close()
			if err := stripeRows.Err(); err != nil {
				return err
			}

			// Outbound email 24h
			if err := tx.QueryRow(ctx, `
				SELECT
					COALESCE(COUNT(*) FILTER (WHERE status = 'SENT'), 0)::INT,
					COALESCE(COUNT(*) FILTER (WHERE status = 'FAILED'), 0)::INT
				FROM outbound_email_logs
				WHERE created_at >= $1
			`, now.Add(-24*time.Hour)).Scan(&emailHealth.Sent, &emailHealth.Failed); err != nil {
				return err
			}

			// Postgres database size, cache hit ratio, and stats reset timestamp
			if err := tx.QueryRow(ctx, `
				SELECT
					ROUND((pg_database_size(current_database()) / 1048576.0)::numeric, 2)::float8,
					COALESCE(
						ROUND((blks_hit::numeric / NULLIF(blks_hit + blks_read, 0))::numeric, 4)::float8,
						1.0
					),
					stats_reset
				FROM pg_stat_database
				WHERE datname = current_database()
			`).Scan(&pgHealth.DatabaseSizeMB, &pgHealth.CacheHitRatio, &pgHealth.StatsResetAt); err != nil {
				return err
			}

			// Postgres table scan & dead-tuple health (metadata-only).
			// pg_stat_user_tables.n_live_tup is an ephemeral cumulative counter that resets
			// to 0 after crash recovery, unclean restarts, or pg_stat_reset(). When the
			// cumulative stats have been reset (no analyze timestamps) the catalog-persisted
			// pg_class.reltuples estimate is used instead so the health page does not report
			// 0 rows for populated tables.
			tblRows, err := tx.Query(ctx, `
				SELECT
					s.relname,
					CASE
						WHEN (s.last_analyze IS NULL AND s.last_autoanalyze IS NULL) AND c.reltuples > 0
							THEN c.reltuples::bigint
						ELSE COALESCE(s.n_live_tup, 0)::bigint
					END AS effective_live_tup,
					COALESCE(s.n_dead_tup, 0)::bigint,
					COALESCE(s.seq_scan, 0)::bigint,
					COALESCE(s.idx_scan, 0)::bigint,
					GREATEST(s.last_analyze, s.last_autoanalyze),
					(s.last_analyze IS NULL AND s.last_autoanalyze IS NULL AND c.reltuples > 0)
				FROM pg_stat_user_tables s
				JOIN pg_class c ON c.oid = s.relid
				WHERE s.schemaname = 'public'
				ORDER BY effective_live_tup DESC, s.seq_scan DESC
				LIMIT 15
			`)
			if err != nil {
				return err
			}
			for tblRows.Next() {
				var ts PostgresTableStat
				var lastAnalyze *time.Time
				if err := tblRows.Scan(&ts.TableName, &ts.LiveTuples, &ts.DeadTuples, &ts.SeqScan, &ts.IdxScan, &lastAnalyze, &ts.StatsStale); err != nil {
					tblRows.Close()
					return err
				}
				ts.LastAnalyzeAt = lastAnalyze
				pgHealth.Tables = append(pgHealth.Tables, finalizePostgresTableStat(ts))
			}
			tblRows.Close()
			return tblRows.Err()
		})
		if err != nil {
			overallStatus = "degraded"
		}
	}

	if len(bankIssues) > 0 || emailHealth.Failed > 0 {
		overallStatus = "degraded"
	}

	// 4. Temporal failed workflows, recent failures, task queue & schedules
	var wfCounts FailedWorkflowCounts
	recentFailed := []FailedWorkflowDetail{}
	var taskQueue *TaskQueueHealth
	schedulesList := []TemporalScheduleInfo{}

	if h.visibility != nil {
		vCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		counts, vErr := h.visibility.ListFailedWorkflowsSince(vCtx, now.Add(-24*time.Hour))
		cancel()
		if vErr != nil {
			overallStatus = "degraded"
		} else {
			wfCounts = counts
			if wfCounts.FailedBankSyncs > 0 || wfCounts.FailedPlaidSyncs > 0 || wfCounts.FailedStripeSyncs > 0 ||
				wfCounts.FailedReceiptWorkflows > 0 || wfCounts.FailedInviteEmails > 0 || wfCounts.Other > 0 {
				overallStatus = "degraded"
			}
		}

		if ops, ok := h.visibility.(TemporalOpsProvider); ok && ops != nil {
			opsCtx, opsCancel := context.WithTimeout(ctx, 3*time.Second)
			var wg sync.WaitGroup
			var rf []FailedWorkflowDetail
			var tq TaskQueueHealth
			var tqErr error
			var scheds []TemporalScheduleInfo
			var schedErr error

			wg.Add(3)
			go func() {
				defer wg.Done()
				rf, _ = ops.ListRecentFailedWorkflows(opsCtx, now.Add(-24*time.Hour), 25)
			}()
			go func() {
				defer wg.Done()
				tq, tqErr = ops.DescribeTaskQueueHealth(opsCtx, temporalinternal.TaskQueue)
			}()
			go func() {
				defer wg.Done()
				scheds, schedErr = ops.ListWorkspaceSchedules(opsCtx)
			}()
			wg.Wait()
			opsCancel()

			for i := range rf {
				if rf[i].WorkspaceID != nil {
					if name, exists := workspaceNames[*rf[i].WorkspaceID]; exists {
						rf[i].WorkspaceName = &name
					}
				}
			}
			if rf != nil {
				recentFailed = rf
			}
			if tqErr == nil {
				taskQueue = &tq
				if tq.WorkflowPollers == 0 || tq.ActivityPollers == 0 {
					overallStatus = "degraded"
				}
			}
			if schedErr == nil && scheds != nil {
				for i := range scheds {
					if scheds[i].WorkspaceID != nil && hasWorkspaceNames {
						if name, exists := workspaceNames[*scheds[i].WorkspaceID]; exists {
							scheds[i].WorkspaceName = &name
						} else {
							scheds[i].Orphaned = true
						}
					}
				}
				schedulesList = scheds
			}
		}
	}

	var apiMetrics middleware.APIMetricsSnapshot
	if h.metrics != nil {
		apiMetrics = h.metrics.Snapshot()
	} else {
		apiMetrics = middleware.APIMetricsSnapshot{
			WindowMinutes: 15,
			SlowestRoutes: []middleware.RouteLatencyStat{},
		}
	}

	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)
	uptimeSeconds := int64(time.Since(h.startedAt).Seconds())
	if uptimeSeconds < 0 {
		uptimeSeconds = 0
	}
	runtimeHealth := RuntimeHealth{
		UptimeSeconds: uptimeSeconds,
		GoVersion:     runtime.Version(),
		Goroutines:    runtime.NumGoroutine(),
		HeapAllocMB:   math.Round(float64(memStats.HeapAlloc)/1048576.0*10) / 10,
	}

	integrations := h.integrations
	integrations.SimpleFIN = true

	writeJSON(w, http.StatusOK, HealthResponse{
		Status:       overallStatus,
		CheckedAt:    now,
		Dependencies: deps,
		SimpleFIN:    sfHealth,
		BankProviders: BankProvidersHealth{
			Summaries: []BankProviderSummary{sfSummary, plaidSummary, stripeSummary},
			Issues:    bankIssues,
		},
		TemporalWorkflows24h:  wfCounts,
		RecentFailedWorkflows: recentFailed,
		TaskQueue:             taskQueue,
		Schedules:             schedulesList,
		OutboundEmail24h:      emailHealth,
		APIMetrics:            apiMetrics,
		Postgres:              pgHealth,
		Runtime:               runtimeHealth,
		Integrations:          integrations,
	})
}

func isValidWorkspaceScheduleID(scheduleID string) bool {
	prefixes := []string{
		"bank-sync-",
		"month-end-rollover-",
		"net-worth-snapshot-",
		"privacy-guardrail-monthly-",
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(scheduleID, prefix) {
			rawUUID := strings.TrimPrefix(scheduleID, prefix)
			_, err := uuid.Parse(rawUUID)
			return err == nil
		}
	}
	return false
}

func (h *Handler) DeleteTemporalSchedule(w http.ResponseWriter, r *http.Request) {
	scheduleID := strings.TrimSpace(chi.URLParam(r, "scheduleId"))
	if !isValidWorkspaceScheduleID(scheduleID) {
		writeErr(w, http.StatusBadRequest, "invalid_schedule_id")
		return
	}

	ops, ok := h.visibility.(TemporalOpsProvider)
	if !ok || ops == nil {
		writeErr(w, http.StatusServiceUnavailable, "temporal_unavailable")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	if err := ops.DeleteSchedule(ctx, scheduleID); err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) {
			writeErr(w, http.StatusNotFound, "schedule_not_found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_delete_schedule")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

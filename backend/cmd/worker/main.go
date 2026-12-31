package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/ckchessmaster/budget-app/backend/internal/demo"
	"github.com/ckchessmaster/budget-app/backend/internal/email"
	"github.com/ckchessmaster/budget-app/backend/internal/notifications"
	"github.com/ckchessmaster/budget-app/backend/internal/plaid"
	"github.com/ckchessmaster/budget-app/backend/internal/privacy"
	"github.com/ckchessmaster/budget-app/backend/internal/receipts/parser"
	"github.com/ckchessmaster/budget-app/backend/internal/simplefin"
	"github.com/ckchessmaster/budget-app/backend/internal/stripefc"
	temporalinternal "github.com/ckchessmaster/budget-app/backend/internal/temporal"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/activities"
	"github.com/ckchessmaster/budget-app/backend/internal/temporal/workflows"
	"github.com/ckchessmaster/budget-app/backend/internal/transaction"
	"github.com/ckchessmaster/budget-app/backend/pkg/crypto"
	"github.com/ckchessmaster/budget-app/backend/pkg/logging"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
)

func dialTemporalWithRetry(ctx context.Context, logger *slog.Logger) (client.Client, error) {
	for {
		c, err := temporalinternal.Prepare(ctx, logger)
		if err == nil {
			return c, nil
		}
		logger.Warn("failed to connect to Temporal, retrying in 5s", "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func main() {
	logger := logging.NewJSON(os.Getenv("LOG_LEVEL"))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	vault, err := crypto.LoadVaultFromEnv()
	if err != nil {
		logger.Error("temporal worker requires a vault master key; refusing to start with a derived key",
			"error", err)
		os.Exit(1)
	}

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://postgres:postgres@localhost:5432/budgetdb?sslmode=disable"
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		logger.Error("failed to connect to postgres", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	c, err := dialTemporalWithRetry(ctx, logger)
	if err != nil {
		logger.Error("worker shutting down before Temporal connection", "error", err)
		os.Exit(1)
	}
	defer c.Close()

	vapidCfg, err := notifications.LoadVAPIDConfigFromEnv()
	if err != nil {
		logger.Error("invalid or partial VAPID configuration; web push notifications disabled", "error", err)
	}
	pushSvc := notifications.NewWebPushService(pool, vapidCfg, nil)
	notifEval := notifications.NewEvaluator(pool, pushSvc)

	// Both the demo activities and the sync activities need the bridge address the API
	// serves. The chart sets this in the shared ConfigMap; the fallback only matters for a
	// local run where the worker and the API share a host.
	mockBaseURL := os.Getenv("MOCK_SIMPLEFIN_BASE_URL")
	if mockBaseURL == "" {
		mockBaseURL = demo.DefaultMockBridgeBaseURL
	}

	appPublicURL := os.Getenv("APP_PUBLIC_URL")
	if appPublicURL == "" {
		appPublicURL = "http://localhost:5173"
	}
	plaidCfg, plaidErr := plaid.LoadConfigFromEnv(appPublicURL)
	if plaidErr != nil {
		logger.Error("invalid or partial Plaid configuration; Plaid sync disabled", "error", plaidErr)
	}
	var plaidClient plaid.Client
	if plaidCfg.Enabled {
		plaidClient = plaid.NewClient(plaidCfg, nil)
	}
	stripeCfg, stripeErr := stripefc.LoadConfigFromEnv()
	if stripeErr != nil {
		logger.Error("invalid or partial Stripe configuration; Stripe sync disabled", "error", stripeErr)
	}
	var stripeClient stripefc.Client
	if stripeCfg.Enabled {
		stripeClient = stripefc.NewClient(stripeCfg)
	}

	w := worker.New(c, temporalinternal.TaskQueue, worker.Options{})
	w.RegisterWorkflow(workflows.BankSyncWorkflow)
	w.RegisterWorkflow(workflows.PlaidSyncWorkflow)
	w.RegisterWorkflow(workflows.StripeSyncWorkflow)
	w.RegisterWorkflow(workflows.PrivacySyncWorkflow)
	w.RegisterWorkflow(workflows.PrivacyWebhookWorkflow)
	w.RegisterWorkflow(workflows.PrivacyGuardrailSyncWorkflow)
	w.RegisterWorkflow(workflows.PrivacyMonthlyGuardrailWorkflow)
	w.RegisterWorkflow(workflows.MonthEndRolloverWorkflow)
	w.RegisterWorkflow(workflows.SimpleFINClaimWorkflow)
	w.RegisterWorkflow(workflows.SimpleFINDiscoverWorkflow)
	w.RegisterWorkflow(workflows.SimpleFINProbeWorkflow)
	w.RegisterWorkflow(workflows.FeedMigrationPreviewWorkflow)
	w.RegisterWorkflow(workflows.DemoResetWorkflow)
	w.RegisterWorkflow(workflows.OfflineReplayWorkflow)
	w.RegisterWorkflow(workflows.SendWorkspaceInviteWorkflow)
	w.RegisterWorkflow(workflows.SendPlatformInviteWorkflow)
	w.RegisterWorkflow(workflows.ReceiptReconcileWorkflow)
	w.RegisterWorkflow(workflows.ReceiptReparseWorkflow)
	w.RegisterWorkflow(workflows.NetWorthSnapshotWorkflow)
	w.RegisterActivity(&activities.BankActivities{
		Pool:                  pool,
		Client:                simplefin.NewClient(nil),
		Vault:                 vault,
		NotificationEvaluator: notifEval,
		// A demo sandbox stores the bridge address it was seeded with, so a sync has to
		// rebase it onto this worker's own view of the bridge before dialing.
		MockBaseURL: mockBaseURL,
	})
	w.RegisterActivity(&activities.PlaidActivities{
		Pool:   pool,
		Client: plaidClient,
		Vault:  vault,
	})
	w.RegisterActivity(&activities.StripeActivities{
		Pool:   pool,
		Client: stripeClient,
	})
	w.RegisterActivity(&activities.PrivacyActivities{
		Pool:   pool,
		Vault:  vault,
		Client: privacy.NewClient("", nil),
	})
	w.RegisterActivity(&activities.FeedMigrationActivities{
		Pool:            pool,
		Vault:           vault,
		SimpleFINClient: simplefin.NewClient(nil),
		PlaidClient:     plaidClient,
		MockBaseURL:     mockBaseURL,
	})
	w.RegisterActivity(&activities.RolloverActivities{
		Pool: pool,
	})
	w.RegisterActivity(&activities.ClaimActivities{
		Pool:   pool,
		Client: simplefin.NewClient(nil),
		Vault:  vault,
	})
	w.RegisterActivity(&activities.DemoActivities{
		Pool:        pool,
		Vault:       vault,
		MockBaseURL: mockBaseURL,
		Temporal:    c,
		SeedSandbox: demo.SeedDemoWorkspaceTxWithID,
	})
	// Offline replay reuses the API's own transaction service, so a queued item goes
	// through the same validation and balance rules as a synchronous POST. Two code paths
	// for creating a transaction is how the queue and the UI start disagreeing about the
	// ledger.
	w.RegisterActivity(&activities.ReplayActivities{
		Pool:         pool,
		Transactions: transaction.NewService(transaction.NewRepo(), account.NewRepo()),
	})
	loggedSender := email.NewLoggingSender(email.NewSenderFromEnv(), pool)
	w.RegisterActivity(&activities.InviteActivities{
		Pool:         pool,
		Vault:        vault,
		Sender:       loggedSender,
		AppPublicURL: appPublicURL,
	})
	w.RegisterActivity(&activities.PlatformInviteActivities{
		Pool:         pool,
		Vault:        vault,
		Sender:       loggedSender,
		AppPublicURL: appPublicURL,
	})
	w.RegisterActivity(&activities.ReceiptActivities{
		Pool:                  pool,
		Temporal:              c,
		Extractor:             parser.NewCLIExtractor(),
		Vault:                 vault,
		NotificationEvaluator: notifEval,
	})
	w.RegisterActivity(&activities.NetWorthSnapshotActivities{
		Pool: pool,
	})

	logger.Info("starting Temporal worker", "task_queue", temporalinternal.TaskQueue)
	if err := w.Run(worker.InterruptCh()); err != nil {
		logger.Error("Temporal worker stopped with error", "error", err)
		os.Exit(1)
	}
}

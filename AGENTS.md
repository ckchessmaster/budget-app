# AGENTS.md

Working notes for automated agents and new contributors. Repository conventions — branch
naming, commit format, the 5-part task contract, PR rules — live in
[`docs/DEVELOPMENT_WORKFLOW.md`](docs/DEVELOPMENT_WORKFLOW.md) and are not repeated here.
What follows is the material that is expensive to rediscover: the commands that actually work
and the invariants that fail silently when broken.

## Commands

Go (always from `backend/`, always `GOWORK=off`, matching CI):

```bash
cd backend
GOWORK=off go build ./... && GOWORK=off go vet ./...
GOWORK=off go run ./cmd/migrate up
GOWORK=off go test -race -count=1 ./...
```

The Go tests are not hermetic: they exercise real row level security against Postgres and need
two URLs — `DATABASE_URL` as a superuser (bypasses RLS) and `TEST_DATABASE_URL` as
`budget_app_user` (subject to it). A suite that passes only with the superuser URL has proven
nothing about scoping. `.github/workflows/ci.yml` shows the role provisioning SQL.

Frontend:

```bash
cd frontend
npm run test     # vitest
npm run check    # svelte-check (typechecking; catches what the build will not)
npm run build
```

There is **no** `npm run lint` script, despite the mention in the onboarding doc.

Helm:

```bash
helm lint --strict charts/budget-app
helm template charts/budget-app --set temporal.address=x:7233 --set vault.existingSecret=s
helm template charts/budget-app        # fails on purpose: no temporal.address
```

Backup:

```bash
bash -n scripts/backup/backup.sh scripts/backup/backup_test.sh
DATABASE_URL=postgres://postgres:postgres@127.0.0.1:5432/budgetdb?sslmode=disable bash scripts/backup/backup_test.sh
```

Local stack: `npm run dev:aspire` from the repository root brings up Postgres (5432), Dex OIDC
(5556), Temporal gRPC (7233), Temporal UI (8233), the API, the worker, and Vite (5173), with
the Aspire dashboard on 18888. The AppHost supplies dev values for `TEMPORAL_ADDRESS`,
`TEMPORAL_NAMESPACE`, and `VAULT_MASTER_KEY`; those are development-only and must never reach a
cluster.

## Temporal

### What is orchestrated today

Nine workflows are registered on task queue `budget-sync-queue` in namespace `budget-app`:

- `BankSyncWorkflow` in
  [`backend/internal/temporal/workflows/bank_sync.go`](backend/internal/temporal/workflows/bank_sync.go):
  fetches SimpleFIN, persists/reconciles SimpleFIN transactions, syncs any active Plaid items
  when `workspace_plaid_quotas.plaid_enabled` is true, detects and links transfers (including
  Venmo pass-through transfers), normalizes merchants, applies categorization rules, evaluates
  notifications (`EvaluateNotificationsActivity`, non-fatal warning on failure, 24h RLS-scoped
  cooldowns), and signals pending `ReceiptReconcileWorkflow` instances (`SignalPendingReceiptsActivity`).
- `PlaidSyncWorkflow` in
  [`backend/internal/temporal/workflows/plaid_sync.go`](backend/internal/temporal/workflows/plaid_sync.go):
  syncs a single Plaid Item via `/transactions/sync` (`SyncPlaidItemActivity`, persisting cursor
  atomically per page), runs transfer detection, merchant normalization, categorization rules,
  notification evaluation, and signals pending `ReceiptReconcileWorkflow` instances. Triggered by
  Plaid webhooks (`POST /api/v1/plaid/webhook`), item linking/reconnection, and manual item sync.
- `MonthEndRolloverWorkflow` in
  [`backend/internal/temporal/workflows/month_end.go`](backend/internal/temporal/workflows/month_end.go):
  per-workspace month-end rollover (`month-end-rollover-<workspaceID>`, `0 0 1 * *` UTC) running
  inside `SyncScope` for `FORCE RLS`.
- `SimpleFINClaimWorkflow` and `SimpleFINDiscoverWorkflow` in
  [`backend/internal/temporal/workflows/simplefin_claim.go`](backend/internal/temporal/workflows/simplefin_claim.go):
  exchanges a staged setup token for an access URL, then lists the accounts behind it.
  `POST /api/v1/bank/simplefin/claim` returns 202 with a workflow id and the browser polls
  `GET /api/v1/bank/workflow-status/{workflow_id}`, which serves every workflow and passes the
  result through as raw JSON.
- `SimpleFINProbeWorkflow` in
  [`backend/internal/temporal/workflows/simplefin_probe.go`](backend/internal/temporal/workflows/simplefin_probe.go):
  Owner-only, read-only live diagnostic probe (`POST /api/v1/bank/simplefin/diagnostics/probe`,
  workflow ID `simplefin-probe-<workspaceID>-<unixNano>`, `MaximumAttempts: 1`) that queries
  SimpleFIN Bridge (`/accounts?balances-only=1` or full lookback with `pending=1`), compares
  live balances/transactions against persisted workspace accounts, and returns sanitized raw
  JSON without modifying the database or putting credentials into Temporal history.
- `DemoResetWorkflow` in
  [`backend/internal/temporal/workflows/demo_reset.go`](backend/internal/temporal/workflows/demo_reset.go):
  tears the demo sandbox down and rebuilds it. `POST /api/v1/demo/reset` answers 202 and the
  browser polls. Its ID is `demo-reset-<workspaceID>` with no timestamp, so Temporal itself
  refuses a second concurrent reset and the endpoint returns 409.
- `OfflineReplayWorkflow` in
  [`backend/internal/temporal/workflows/offline_replay.go`](backend/internal/temporal/workflows/offline_replay.go):
  applies a batch of queued offline transactions, one `ReplayTransactionItemActivity` per item,
  bounded to 8 in flight. `POST /api/v1/transactions/sync` answers 202 with a workflow id and the
  browser polls. Unlike the reset, its ID carries a timestamp: two queued batches are different
  work, and duplicates are prevented per item by `transactions.client_id`, not by the ID.
  The workflow never fails because one item did — it returns `applied` client ids and `rejected`
  ones carrying a reason and a `retryable` flag the client acts on.
- `SendWorkspaceInviteWorkflow` and `SendPlatformInviteWorkflow` in
  [`backend/internal/temporal/workflows/invite_email.go`](backend/internal/temporal/workflows/invite_email.go) and
  [`backend/internal/temporal/workflows/platform_invite_email.go`](backend/internal/temporal/workflows/platform_invite_email.go):
  send household workspace invitations and optional platform signup invitations via Resend. Raw
  invite tokens are sealed into `encrypted_pending_token` with `crypto.Vault`, never passed in
  workflow arguments, and cleared once delivered.
- `ReceiptReconcileWorkflow` and `ReceiptReparseWorkflow` in
  [`backend/internal/temporal/workflows/receipt_reconcile.go`](backend/internal/temporal/workflows/receipt_reconcile.go):
  per-receipt reconciliation (`receipt-reconcile-<workspaceID>-<receiptID>`) and on-demand
  re-parsing (`receipt-reparse-<workspaceID>-<receiptID>-<unixNano>`), running under
  `SyncScope` for `FORCE RLS`. `ReceiptReconcileWorkflow` parses newly ingested or uploaded
  receipts via `ParseReceiptActivity` (preserving user-supplied upload overrides), runs 1–3
  transaction subset-sum matching via `TryMatchReceiptActivity`, and waits up to 7 days on a
  durable selector for `transactions_synced` or `receipt_resolved` signals before marking an
  unmatched receipt `ORPHANED` and sending a `RECEIPT_ORPHANED` Web Push alert. `ReceiptReparseWorkflow`
  runs `ParseReceiptActivity` with `ForceReparse: true` followed by `TryMatchReceiptActivity`.
  Never pass raw email bodies, HTML, or attachment bytes in Temporal workflow inputs or signals —
  persist them in PostgreSQL and pass only `{WorkspaceID, UserID}` and `ReceiptID`.
- `NetWorthSnapshotWorkflow` in
  [`backend/internal/temporal/workflows/net_worth_snapshot.go`](backend/internal/temporal/workflows/net_worth_snapshot.go):
  per-workspace monthly net worth snapshot (`net-worth-snapshot-<workspaceID>`, cron `0 0 1 * *`
  UTC with 15m jitter) running `CaptureNetWorthSnapshotActivity` under `db.WithWorkspaceID` +
  `db.WithWorkspaceTx` for `FORCE RLS`. Deterministically snapshots the just-ended previous
  calendar month via `workflow.Now(ctx)` (or an explicit `SnapshotMonth`) and idempotently
  upserts `net_worth_snapshots` (shared with `MonthEndRolloverWorkflow`'s `ExecuteWorkspaceRolloverActivity`).
- `PrivacySyncWorkflow`, `PrivacyWebhookWorkflow`, `PrivacyGuardrailSyncWorkflow`, and
  `PrivacyMonthlyGuardrailWorkflow` in
  [`backend/internal/temporal/workflows/privacy_sync.go`](backend/internal/temporal/workflows/privacy_sync.go):
  reconcile Privacy.com virtual cards and transactions into the `Privacy Clearing` virtual account
  with hybrid categorization and bidirectional `PRIVACY.COM*` / `PWP*` transfer matching, process
  queued `privacy_webhook_events` idempotently, and enforce whole-dollar round-up (ceiling) spend
  limits and `paused_by_app`-safe auto-pause/auto-resume against current-month `Remaining` balance;
  `spend_limit` is never sent when `Remaining <= $0.00` (auto-pause blocks spend instead, and a
  single failing card is logged, classified, and isolated so the rest of the batch still syncs).
  `PrivacyGuardrailSyncWorkflow` runs under the deterministic ID `privacy-guardrail-<workspaceID>`
  via `SignalWithStartWorkflow`: `guardrail_dirty` signals are coalesced by a 3-second debounce
  timer plus a re-run-if-dirty loop, so bursts of `GuardrailSyncMiddleware` triggers collapse into
  one run. `PrivacyMonthlyGuardrailWorkflow` is driven by a per-workspace schedule
  (`privacy-guardrail-monthly-<workspaceID>`, cron `0 0 1 * *` UTC with 15m jitter) created when
  Privacy is connected or enabled and deleted on disconnect/disable, lazily backfilled on the next
  provision or sync for workspaces that predate it; it re-discovers guardrail-enabled categories at
  execution time via `ListGuardrailCategoryIDsActivity`, so cards linked or unlinked after the
  schedule was created are still handled. `MonthEndRolloverWorkflow` also runs a version-gated,
  non-fatal guardrail sync after committing the new month's `monthly_category_budgets` baselines,
  and `GuardrailSyncMiddleware` also fires on `POST /api/v1/budget/copy-month`, so app-paused cards
  resume at month boundaries whichever path funded the new month. API keys and webhook secrets are
  sealed in `privacy_connections` and never passed in workflow payloads. `BankSyncWorkflow` also
  runs a non-fatal Privacy reconciliation step when connected.

Claim and fetch are separate activities because a claim token is single-use at the bank: one
activity doing both would re-claim on every fetch retry.

Two rules the reset workflow encodes that are easy to break by reordering:

- `demo_mode_enabled` must be true before anything is deleted or seeded. The workspace
  policies hide a demo workspace until it is set, so a delete issued first cannot see the
  rows it removes, and seeding first fails on `workspace_settings`.
- The sandbox workspace ID is derived with `uuid.NewSHA1(namespace, workflowID)`, not
  generated. Workflow code must stay deterministic, and a retry has to rebuild the sandbox
  under the same key rather than stack a second one. Anything that generates an ID inside a
  retried activity has the same problem.

Triggers for bank sync are `POST /api/v1/bank/sync-now`, the demo simulator's `syncNow` flag, and
a per-workspace Temporal Schedule (`bank-sync-<workspaceID>`, every 6h with 15m jitter) created
lazily on first sync. Both schedules are created at runtime rather than by a migration, so a
workspace that predates them only starts running on its next provision or sync. Progress comes
from `DescribeWorkflowExecution` behind `GET /api/v1/bank/workflow-status/{workflow_id}`, also
routed as `/bank/sync-status/{workflow_id}` for cached bundles and
`/api/v1/transactions/workflow-status/{workflow_id}` for the offline queue. `ReceiptReconcileWorkflow`
uses signals (`transactions_synced`, `receipt_resolved`) and `PrivacyGuardrailSyncWorkflow` uses
`guardrail_dirty` (delivered with `SignalWithStartWorkflow`); the other workflows do not use signals,
queries, child workflows, or continue-as-new.
### Required configuration, with no fallbacks

| Variable | Rule |
| --- | --- |
| `TEMPORAL_ADDRESS` | Required. The API exits at boot without it; it does not dial `localhost`. |
| `TEMPORAL_NAMESPACE` | Required, and must never be `default`. The chart refuses `default` at render time. |
| `TEMPORAL_RETENTION` | Optional, defaults to `72h`. |
| `VAULT_MASTER_KEY` | Required: base64 of exactly 32 random bytes. There is no derived key. |

Both binaries call `temporalinternal.Prepare` at startup and treat failure as fatal. Do not
add a fallback, a default, or a "warn and continue" path to make a local run easier — every
one of those has already caused an incident here. A missing key that degrades to a derived key
seals bank credentials with something readable in the repository; a missing address that
degrades to `localhost` accepts sync requests into a queue nobody polls.

Opt-in W3C Web Push (`VAPID_PUBLIC_KEY`, `VAPID_PRIVATE_KEY`, `VAPID_SUBJECT`) is all-or-nothing:
leaving all three unset disables push cleanly, while a partial configuration or an invalid subject
(must start with `mailto:` or `https://`) logs an error and disables push. When `vapid.enabled=true`
in Helm, both `backend` and `sync-worker` receive identical credentials via `budget-app.syncEnv`,
and `VAPID_PRIVATE_KEY` is never placed in ConfigMaps or workflow payloads.

Opt-in Plaid integration (`PLAID_CLIENT_ID`, `PLAID_SECRET`, optional `PLAID_ENV` defaulting to
`sandbox`, and optional `PLAID_WEBHOOK_URL`) is likewise all-or-nothing: leaving both
`PLAID_CLIENT_ID` and `PLAID_SECRET` unset disables Plaid cleanly. When `plaid.enabled=true` in
Helm, both `backend` and `sync-worker` receive identical credentials via `budget-app.syncEnv`,
and `PLAID_SECRET` is never placed in ConfigMaps or workflow payloads.

Opt-in inbound email receipt forwarding (`RECEIPT_DOMAIN`, `RECEIPT_WEBHOOK_SECRET`, optional
`RECEIPT_RETENTION_DAYS`) is likewise all-or-nothing when `receipts.enabled=true` in Helm: both
`receipts.domain` and `receipts.webhookSecret` (or `receipts.existingSecret`) are required at
chart render time, and `RECEIPT_WEBHOOK_SECRET` is never placed in ConfigMaps or workflow
payloads.

### Platform Admin Privacy & RLS Invariant

Platform admin endpoints (`/api/v1/admin/*`, guarded by `RequirePlatformAdmin` checking
`PLATFORM_ADMIN_GROUP`, default `"budget-admins"`, or optional `PLATFORM_ADMIN_EMAILS` for local
Dex dev) must **never** weaken tenant RLS on `workspaces` or ledger tables (`accounts`,
`transactions`, `categories`, `receipts`). Cross-tenant oversight and user deletion run only inside
`db.WithPlatformAdminTx` (which sets transaction-local `app.platform_admin_mode = 'true'`) against
the metadata-only `admin_workspace_overview` view and `SECURITY DEFINER` SQL functions
(`admin_list_users`, `admin_delete_user`).

### Rules for adding or changing a workflow

1. **Activities must carry the scope.** Pass `temporalinternal.SyncScope{WorkspaceID, UserID}`
   as input and open `db.BeginWorkspaceTx` / `db.WithWorkspaceTx`. Banking tables are
   `FORCE ROW LEVEL SECURITY` keyed on the session GUC `app.current_user_id`, so a bare pooled
   connection matches zero rows, the activity reports success, and nothing is synced. This is
   the single most expensive bug in the codebase's history.
2. **Workflow code stays deterministic.** No `time.Now()`, no `rand`, no HTTP, no DB in
   workflow functions — use `workflow.Now(ctx)`, side effects, and activities. Replay
   re-executes the function from scratch.
   For fan-out, `workflow.WaitGroup` is an interface bound to the scheduler: build it with
   `workflow.NewWaitGroup(ctx)`. A zero value is a nil reference that panics on `Add`, and
   inside a workflow that panic surfaces only as an opaque
   `runtime error: invalid memory address or nil pointer dereference`.
3. **Set `ActivityOptions` explicitly.** See `bank_sync.go`: a start-to-close timeout plus a
   `RetryPolicy` with bounded attempts. Classify errors — validation failures are terminal via
   `temporal.NewNonRetryableApplicationError`, transport and rate-limit failures retry. When an
   upstream sends `Retry-After`, honour it instead of using generic backoff.
   Give the terminal error a short machine-readable type (`unknown_account`,
   `invalid_transaction_date`): it is what the client shows the user, and the reason strings in
   `internal/transaction/repo.go` are the shared vocabulary.
4. **Assume at-least-once.** Every activity needs an idempotent effect: an upsert, a unique
   constraint, or a natural key. Retries are not exceptional.
   `offline_replay.go` is the worked example of a fan-out: one activity per item, a
   `workflow.Channel` semaphore to bound concurrency, and a result that reports per-item
   outcomes instead of failing the batch. Idempotency there is `transactions.client_id`,
   unique per workspace — and note that a duplicate must also skip the balance adjustment,
   which is why `CreateTransactionIdempotent` returns whether it applied the row rather than
   just an error.
5. **Register the workflow and activities** in
   [`backend/cmd/worker/main.go`](backend/cmd/worker/main.go). The worker binary is built into
   the backend image at `/usr/local/bin/worker`.
6. **Remember where the worker runs.** It is its own Deployment (`<release>-sync-worker`,
   scaled by `temporal.worker.replicaCount`), not a sidecar in the API pod. It reaches the demo
   SimpleFIN bridge over the cluster-internal `<release>-backend-bridge` Service, and the chart
   refuses to render a loopback `MOCK_SIMPLEFIN_BASE_URL` while the worker is separate, because
   that fails inside the workflow rather than at install time. The bridge is deliberately kept
   off the ingress; narrowing it further is #129.
   Note the render guard only checks the worker's environment. The bridge address is also
   baked into `simplefin_connections.encrypted_access_url` when a demo sandbox is seeded, so
   that row is a snapshot of a deployment: a renamed release, a moved namespace, or a sandbox
   seeded before the worker split leaves every sync dialing the worker's own loopback, which
   looks like a broken bridge and retries forever. `FetchSimpleFINDataActivity` rebases any
   stored `/mock-simplefin/` URL onto the worker's `MOCK_SIMPLEFIN_BASE_URL`
   (`rebaseMockBridgeURL`), keeping the path and credential pair. Never rewrite a real bank URL.
7. **Workflow IDs embed the workspace ID.** `handleWorkflowStatus` authorizes a status read by
   checking that the ID contains the caller's workspace. Preserve that invariant for any new
   workflow, or fix the authorization deliberately rather than by accident.
   `DemoResetWorkflow` is the case the substring rule cannot cover: it deletes the sandbox
   named in its own ID and seeds the replacement under a derived one
   (`temporalinternal.DemoSandboxID`, SHA-1 of the workflow ID), so the caller's workspace
   stops appearing in the ID the moment the reset lands and its own completion poll answers
   404 — a reset that worked reported as a failure. `mayReadWorkflowStatus` in
   [`backend/internal/server/server.go`](backend/internal/server/server.go) accepts exactly
   that derivation, and the demo UI polls through the shorter window where the user has no
   demo workspace at all. Any workflow that replaces the workspace its ID names needs the
   same deliberate treatment.
8. **Do not orchestrate single-transaction CRUD.** Categories, accounts, budget rows, and
   settings are one ACID transaction with no outbound I/O and a result the UI renders
   immediately. A workflow there buys a durable record of something that either committed or
   did not, and costs a poll round-trip, history volume, and idempotency keys. Route work in
   when it makes an outbound call, spans more than one transaction boundary, must survive a
   restart, needs backoff, fans out per item, or has history that is itself the audit trail.
9. **Retention is 72h in this namespace.** Anything meant to be auditable for longer needs the
   retention raised on purpose, not a workflow that assumes history persists.
10. **Never put credentials in workflow inputs, results, or error strings.** SimpleFIN access
    URLs are bearer credentials and Temporal history is readable by operators and retained for
    the retention window.

    This includes the setup token, which is why it is not a workflow argument anywhere. The API
    seals it into `simplefin_connections.pending_claim_token`, starts the workflow with a scope
    alone, and the worker reads it back from there and clears it in the same statement that
    writes the access URL. That also makes the claim idempotent — a late retry finds nothing
    pending instead of spending a token twice — and leaves a working connection intact when a
    new claim fails. If you need to pass a secret to a workflow, stage it and pass the scope;
    do not add a token field to an input struct. `TestSimpleFINClaimWorkflowInputCarriesNoCredential`
    fails if one appears.

    The same seam applies to packages that need to start a workflow but are already imported
    by something in the Temporal chain. `internal/demo` and `internal/simplefin` each declare
    a one-method interface (`ResetWorkflow`, `ClaimWorkflow`) implemented by a starter in
    `internal/temporal/schedules` and wired in by the server. Importing the workflow packages
    from those API packages closes an import cycle.

### Verifying a Temporal change

```bash
cd backend && GOWORK=off go test -race -count=1 ./...
helm lint --strict charts/budget-app
```

The chart render guards are part of the contract: a missing `temporal.address`, a missing
namespace, `temporal.namespace=default`, and an absent vault key must all fail the render, and
`.github/workflows/ci.yml` asserts that they do. Milestone 7 guards also require a valid
`age1...` `backup.agePublicKey` (refusing `AGE-SECRET-KEY-*`) and `backup.rclone.existingSecret`
when `backup.enabled=true`, and public key, private key (or `vapid.existingSecret`), and a
`mailto:` or `https://` subject when `vapid.enabled=true`. Add assertions in `.github/workflows/ci.yml`
when you add a guard.

Against a live cluster, from the node (`ssh` then `kubectl`; `rg` is not installed there):

```bash
kubectl -n temporal exec <admintools-pod> -- temporal operator namespace describe \
  --namespace budget-app --address temporal-frontend.temporal.svc.cluster.local:7233
kubectl -n temporal exec <admintools-pod> -- temporal task-queue describe \
  --namespace budget-app --task-queue budget-sync-queue   # expect workflow + activity pollers
kubectl -n budget-app exec <backend-pod> -c backend -- wget -qO- http://127.0.0.1:8080/healthz
```

`/healthz` reports `temporal` alongside `postgres` and returns 503 when Temporal is unhealthy.
That is intentional: Temporal is a hard dependency, so an outage takes the API out of rotation
rather than accepting work nobody will ever run.

## Onboarding Coach-Mark Tips (`data-tip-anchor`)

- **Catalog**: `frontend/src/lib/tips/tips.ts` defines the ordered `TIPS` list across `/budget`,
  `/accounts`, `/rules`, `/receipts`, and `/settings`. Existing `id` strings are immutable once
  shipped because they are persisted per-user in `user_preferences.dismissed_tips` and
  `localStorage`.
- **Anchors**: Attach `data-tip-anchor="<anchor>"` to visible target elements. `Coachmark.svelte`
  (mounted once in `frontend/src/routes/+layout.svelte`) renders the first un-dismissed tip whose
  anchor is mounted and visible, pauses while any modal (`dialog[open]`, `[aria-modal="true"]`,
  `PushPromptModal`, `DemoSimulatorDrawer`) is open, and skips unmounted anchors cleanly.
- **Persistence**: `GET` / `PATCH /api/v1/preferences/tips` in `backend/internal/demo/tips.go`
  runs inside `db.WithWorkspaceTx` under `user_preferences` `FORCE ROW LEVEL SECURITY`.


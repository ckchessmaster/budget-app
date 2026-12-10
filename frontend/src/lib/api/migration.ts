import { getAppConfig } from '$lib/config';
import { buildAuthHeaders } from './headers';
import { fetchWorkflowStatus, WorkflowStatusError, type WorkflowStatus } from './simplefin';

export type MigrationTargetProvider = 'plaid' | 'simplefin';

export interface FeedMigrationAccountMapping {
	source_account_id: string;
	budget_account_id?: string | null;
	account_name?: string;
	account_type?: string;
}

export interface FeedMigrationPreviewRequest {
	target_provider: MigrationTargetProvider;
	plaid_item_id?: string;
	cutover_date?: string | null;
	mappings: FeedMigrationAccountMapping[];
}

export interface PreviewTxItem {
	action: 'adopt_posted' | 'settle_pending' | 'insert_new' | 'skip_closed_month';
	transaction_date: string;
	merchant: string;
	amount: string;
	status: 'POSTED' | 'PENDING';
	matched_merchant?: string;
	matched_date?: string;
	matched_tx_id?: string;
	preserves_work?: boolean;
}

export interface PreviewUnmatchedPendingItem {
	id: string;
	transaction_date: string;
	merchant: string;
	amount: string;
	provider: string;
	pending_dropped: boolean;
}

export interface FeedMigrationAccountPreview {
	source_account_id: string;
	source_name: string;
	budget_account_id?: string | null;
	budget_account_name?: string;
	current_provider: 'simplefin' | 'plaid' | 'manual' | 'new';
	app_balance?: string | null;
	provider_balance?: string | null;
	balance_delta?: string | null;
	balance_differs: boolean;
	latest_posted_date?: string | null;
	effective_cutover_date?: string | null;
	skipped_historical_count: number;
	adopted_in_place_count: number;
	settled_pending_count: number;
	new_insert_count: number;
	skipped_closed_month_count: number;
	fetched_tx_count: number;
	unmatched_old_pending: PreviewUnmatchedPendingItem[];
	samples: PreviewTxItem[];
	warnings?: string[];
}

export interface FeedMigrationPreviewResult {
	target_provider: MigrationTargetProvider;
	plaid_item_id?: string | null;
	previewed_at: string;
	accounts: FeedMigrationAccountPreview[];
	warnings?: string[];
}

const PREVIEW_POLL_INTERVAL_MS = 1000;
const PREVIEW_POLL_TIMEOUT_MS = 120_000;
const MAX_CONSECUTIVE_POLL_ERRORS = 4;
const TRANSIENT_GATEWAY_STATUSES = new Set([502, 503, 504, 520, 522, 524]);

function sleep(ms: number): Promise<void> {
	return new Promise((resolve) => setTimeout(resolve, ms));
}

export async function startFeedMigrationPreview(
	payload: FeedMigrationPreviewRequest
): Promise<{ workflow_id: string; status: string }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/bank/migration/preview`, {
		method: 'POST',
		headers: await buildAuthHeaders(),
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		const body = (await res.json().catch(() => ({}))) as { error?: string };
		throw new Error(body.error || `Failed to start migration preview (${res.status})`);
	}
	return res.json();
}

export async function runFeedMigrationPreview(
	payload: FeedMigrationPreviewRequest,
	onProgress?: (status: WorkflowStatus<FeedMigrationPreviewResult>) => void
): Promise<FeedMigrationPreviewResult> {
	const started = await startFeedMigrationPreview(payload);
	const deadline = Date.now() + PREVIEW_POLL_TIMEOUT_MS;
	let consecutiveTransientErrors = 0;

	while (Date.now() < deadline) {
		let status: WorkflowStatus<FeedMigrationPreviewResult>;
		try {
			status = await fetchWorkflowStatus<FeedMigrationPreviewResult>(started.workflow_id);
			consecutiveTransientErrors = 0;
		} catch (err) {
			const transient =
				(err instanceof WorkflowStatusError && TRANSIENT_GATEWAY_STATUSES.has(err.status)) ||
				err instanceof TypeError;
			if (!transient) {
				throw err;
			}
			consecutiveTransientErrors += 1;
			if (consecutiveTransientErrors > MAX_CONSECUTIVE_POLL_ERRORS || Date.now() >= deadline) {
				throw err;
			}
			await sleep(PREVIEW_POLL_INTERVAL_MS);
			continue;
		}

		onProgress?.(status);

		if (status.status === 'COMPLETED') {
			if (!status.result) {
				throw new Error('Migration preview completed without a result');
			}
			return status.result;
		}
		if (status.status === 'FAILED') {
			throw new Error(status.last_error || 'Migration preview failed');
		}
		await sleep(PREVIEW_POLL_INTERVAL_MS);
	}

	throw new Error('Timed out waiting for migration preview to finish');
}

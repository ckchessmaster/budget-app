import type { SimpleFINConnectionStatus } from '$lib/api/settings';

export type SyncHealthAlertKind = 'error' | 'warning' | 'stale';

export interface SyncHealthAlert {
	kind: SyncHealthAlertKind;
	key: string;
	title: string;
	detail: string;
	showSyncNow: boolean;
}

const STALE_THRESHOLD_MS = 24 * 60 * 60 * 1000;

export function deriveSimpleFINSyncAlert(
	simplefin: SimpleFINConnectionStatus | null | undefined,
	nowMs: number = Date.now()
): SyncHealthAlert | null {
	if (!simplefin || !simplefin.connected || simplefin.is_demo_bridge) {
		return null;
	}

	if (simplefin.last_sync_status === 'ERROR') {
		const detail = simplefin.last_sync_error?.trim() || 'Your last background bank sync failed.';
		return {
			kind: 'error',
			key: `error:${detail}`,
			title: 'Bank sync failed',
			detail,
			showSyncNow: true
		};
	}

	const warnings = simplefin.last_sync_warnings ?? [];
	if (warnings.length > 0) {
		const first = warnings[0];
		const detail =
			warnings.length === 1
				? first
				: `${first} (+${warnings.length - 1} more warning${warnings.length - 1 === 1 ? '' : 's'})`;
		return {
			kind: 'warning',
			key: `warning:${warnings.join('|')}`,
			title: 'Bank sync warning',
			detail,
			showSyncNow: false
		};
	}

	if (simplefin.last_synced_at) {
		const syncedMs = Date.parse(simplefin.last_synced_at);
		if (!Number.isNaN(syncedMs) && nowMs - syncedMs > STALE_THRESHOLD_MS) {
			const hoursAgo = Math.floor((nowMs - syncedMs) / (60 * 60 * 1000));
			return {
				kind: 'stale',
				key: `stale:${simplefin.last_synced_at}`,
				title: 'Bank sync is stale',
				detail: `SimpleFIN last synced ${hoursAgo}h ago.`,
				showSyncNow: true
			};
		}
	}

	return null;
}

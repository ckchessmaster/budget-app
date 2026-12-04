import { describe, expect, it } from 'vitest';
import { deriveSimpleFINSyncAlert } from './syncHealth';

describe('deriveSimpleFINSyncAlert', () => {
	const now = Date.parse('2026-12-04T18:00:00Z');

	it('returns null when disconnected or using demo bridge', () => {
		expect(
			deriveSimpleFINSyncAlert(
				{
					connected: false,
					is_demo_bridge: false,
					last_synced_at: null,
					last_sync_status: 'ERROR',
					last_sync_error: 'boom',
					last_sync_warnings: ['warn']
				},
				now
			)
		).toBeNull();

		expect(
			deriveSimpleFINSyncAlert(
				{
					connected: true,
					is_demo_bridge: true,
					last_synced_at: '2026-12-01T00:00:00Z',
					last_sync_status: 'ERROR',
					last_sync_error: 'demo fault',
					last_sync_warnings: ['demo warn']
				},
				now
			)
		).toBeNull();
	});

	it('prioritizes ERROR status over warnings and staleness', () => {
		const alert = deriveSimpleFINSyncAlert(
			{
				connected: true,
				is_demo_bridge: false,
				last_synced_at: '2026-12-01T00:00:00Z',
				last_sync_status: 'ERROR',
				last_sync_error: 'simplefin auth error (403)',
				last_sync_warnings: ['Citi needs re-auth']
			},
			now
		);

		expect(alert).toMatchObject({
			kind: 'error',
			title: 'Bank sync failed',
			detail: 'simplefin auth error (403)',
			showSyncNow: true
		});
	});

	it('returns warning alert when last_sync_warnings is non-empty', () => {
		const alert = deriveSimpleFINSyncAlert(
			{
				connected: true,
				is_demo_bridge: false,
				last_synced_at: '2026-12-04T17:00:00Z',
				last_sync_status: 'OK',
				last_sync_error: null,
				last_sync_warnings: ['Connection to Citi needs attention', 'Rate limited']
			},
			now
		);

		expect(alert).toMatchObject({
			kind: 'warning',
			title: 'Bank sync warning',
			detail: 'Connection to Citi needs attention (+1 more warning)',
			showSyncNow: false
		});
	});

	it('returns stale alert when last_synced_at is older than 24 hours', () => {
		const alert = deriveSimpleFINSyncAlert(
			{
				connected: true,
				is_demo_bridge: false,
				last_synced_at: '2026-12-03T10:00:00Z',
				last_sync_status: 'OK',
				last_sync_error: null,
				last_sync_warnings: []
			},
			now
		);

		expect(alert).toMatchObject({
			kind: 'stale',
			title: 'Bank sync is stale',
			detail: 'SimpleFIN last synced 32h ago.',
			showSyncNow: true
		});
	});

	it('returns null when healthy and recently synced', () => {
		const alert = deriveSimpleFINSyncAlert(
			{
				connected: true,
				is_demo_bridge: false,
				last_synced_at: '2026-12-04T16:00:00Z',
				last_sync_status: 'OK',
				last_sync_error: null,
				last_sync_warnings: []
			},
			now
		);

		expect(alert).toBeNull();
	});
});

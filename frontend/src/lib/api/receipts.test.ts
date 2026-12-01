import { describe, it, expect, vi, beforeEach } from 'vitest';
import { dismissReceiptVerification, fetchReceiptSettings } from './receipts';

vi.mock('$lib/config', () => ({
	getAppConfig: () => ({ apiBaseUrl: 'http://localhost:8080' })
}));

vi.mock('$lib/api/headers', () => ({
	buildAuthHeaders: vi.fn(async () => ({
		Authorization: 'Bearer test-token',
		'X-Workspace-ID': 'ws-123'
	}))
}));

describe('receipts API client', () => {
	beforeEach(() => {
		vi.restoreAllMocks();
	});

	it('fetches workspace receipt settings with auth and workspace headers', async () => {
		const dto = {
			enabled: true,
			inbound_email_alias: 'w_1234abcd@receipts.example.com',
			latest_verification_code: '48291038',
			verification_received_at: '2026-12-01T10:00:00Z'
		};
		const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
			new Response(JSON.stringify(dto), { status: 200 })
		);

		const res = await fetchReceiptSettings();
		expect(res).toEqual(dto);
		expect(fetchSpy).toHaveBeenCalledWith(
			'http://localhost:8080/api/v1/workspace/receipt-settings',
			expect.objectContaining({
				headers: expect.objectContaining({
					Authorization: 'Bearer test-token',
					'X-Workspace-ID': 'ws-123'
				})
			})
		);
	});

	it('posts to dismiss-verification', async () => {
		const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
			new Response(null, { status: 204 })
		);

		await dismissReceiptVerification();
		expect(fetchSpy).toHaveBeenCalledWith(
			'http://localhost:8080/api/v1/workspace/receipt-settings/dismiss-verification',
			expect.objectContaining({
				method: 'POST',
				headers: expect.objectContaining({
					Authorization: 'Bearer test-token',
					'X-Workspace-ID': 'ws-123'
				})
			})
		);
	});
});

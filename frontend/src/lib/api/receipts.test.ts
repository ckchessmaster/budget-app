import { describe, it, expect, vi, beforeEach } from 'vitest';
import {
	applyReceiptSplits,
	convertReceiptToManual,
	createReceipt,
	deleteReceiptAttachment,
	dismissReceipt,
	dismissReceiptVerification,
	fetchReceiptRawContent,
	fetchReceipts,
	fetchReceiptSettings,
	linkReceipt,
	reparseReceipt,
	tryMatchReceipt,
	updateReceipt,
	uploadReceiptFile
} from './receipts';

vi.mock('$lib/config', () => ({
	getAppConfig: () => ({ apiBaseUrl: 'http://localhost:8080' })
}));

vi.mock('$lib/api/headers', () => {
	const buildAuthHeaders = vi.fn(async (opts?: { includeJson?: boolean }) => {
		const headers: Record<string, string> = {
			Authorization: 'Bearer test-token',
			'X-Workspace-ID': 'ws-123'
		};
		if (opts?.includeJson !== false) {
			headers['Content-Type'] = 'application/json';
		}
		return headers;
	});
	return {
		buildAuthHeaders,
		authFetch: vi.fn(
			async (
				input: RequestInfo | URL,
				init: RequestInit & { auth?: { includeJson?: boolean; includeWorkspace?: boolean } } = {}
			) => {
				const { auth: authOpts, ...rest } = init;
				return fetch(input, { ...rest, headers: await buildAuthHeaders(authOpts) });
			}
		)
	};
});

describe('receipts API client', () => {
	beforeEach(() => {
		vi.restoreAllMocks();
	});

	it('fetches workspace receipt settings with auth and workspace headers', async () => {
		const dto = {
			enabled: true,
			inbound_email_alias: 'w_1234abcd@receipts.example.com',
			latest_verification_code: '48291038',
			latest_verification_link: 'https://mail-settings.google.com/mail/vf-abc123',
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

	it('lists receipts with status filters and pagination query params', async () => {
		const payload = { items: [], total: 0, counts: { UNMATCHED: 2 } };
		const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
			new Response(JSON.stringify(payload), { status: 200 })
		);

		const res = await fetchReceipts({ status: ['UNMATCHED', 'ORPHANED'], limit: 25, offset: 50 });
		expect(res).toEqual(payload);
		expect(fetchSpy).toHaveBeenCalledWith(
			'http://localhost:8080/api/v1/receipts?status=UNMATCHED%2CORPHANED&limit=25&offset=50',
			expect.any(Object)
		);
	});

	it('uploads multipart FormData without hardcoded Content-Type', async () => {
		const mockReceipt = { id: 'r-1', merchant_name: 'Target', status: 'UNMATCHED' };
		const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
			new Response(JSON.stringify(mockReceipt), { status: 201 })
		);

		const file = new File(['%PDF-1.4'], 'receipt.pdf', { type: 'application/pdf' });
		const res = await uploadReceiptFile(file, { merchant_name: 'Target' });
		expect(res.id).toBe('r-1');

		const [, init] = fetchSpy.mock.calls[0];
		expect(init?.method).toBe('POST');
		expect(init?.body).toBeInstanceOf(FormData);
		expect((init?.headers as Record<string, string>)['Content-Type']).toBeUndefined();
		expect((init?.headers as Record<string, string>)['Authorization']).toBe('Bearer test-token');
	});

	it('supports create, update, reparse, and attachment deletion', async () => {
		const fetchSpy = vi
			.spyOn(globalThis, 'fetch')
			.mockResolvedValueOnce(new Response(JSON.stringify({ id: 'r-1' }), { status: 201 }))
			.mockResolvedValueOnce(new Response(JSON.stringify({ id: 'r-1', merchant_name: 'Amazon' }), { status: 200 }))
			.mockResolvedValueOnce(new Response(JSON.stringify({ id: 'r-1' }), { status: 200 }))
			.mockResolvedValueOnce(new Response(null, { status: 204 }));

		await createReceipt({ raw_html: '<p>Total $10.00</p>' });
		await updateReceipt('r-1', { merchant_name: 'Amazon' });
		await reparseReceipt('r-1');
		await deleteReceiptAttachment('r-1', 'att-1');

		expect(fetchSpy).toHaveBeenNthCalledWith(
			1,
			'http://localhost:8080/api/v1/receipts',
			expect.objectContaining({ method: 'POST' })
		);
		expect(fetchSpy).toHaveBeenNthCalledWith(
			2,
			'http://localhost:8080/api/v1/receipts/r-1',
			expect.objectContaining({ method: 'PATCH' })
		);
		expect(fetchSpy).toHaveBeenNthCalledWith(
			3,
			'http://localhost:8080/api/v1/receipts/r-1/reparse',
			expect.objectContaining({ method: 'POST' })
		);
		expect(fetchSpy).toHaveBeenNthCalledWith(
			4,
			'http://localhost:8080/api/v1/receipts/r-1/attachments/att-1',
			expect.objectContaining({ method: 'DELETE' })
		);
	});

	it('supports match, link, apply-splits, convert, and dismiss actions', async () => {
		const fetchSpy = vi
			.spyOn(globalThis, 'fetch')
			.mockResolvedValueOnce(new Response(JSON.stringify({ id: 'r-1', status: 'MATCHED_SINGLE' }), { status: 200 }))
			.mockResolvedValueOnce(new Response(JSON.stringify({ id: 'r-1', status: 'MATCHED_MULTI' }), { status: 200 }))
			.mockResolvedValueOnce(new Response(JSON.stringify({ id: 'r-1', splits_applied: true }), { status: 200 }))
			.mockResolvedValueOnce(
				new Response(
					JSON.stringify({ receipt: { id: 'r-1', status: 'MANUAL' }, transaction: { id: 'tx-1' } }),
					{ status: 201 }
				)
			)
			.mockResolvedValueOnce(new Response(JSON.stringify({ id: 'r-1', status: 'DISMISSED' }), { status: 200 }));

		await tryMatchReceipt('r-1');
		await linkReceipt('r-1', ['tx-1', 'tx-2']);
		await applyReceiptSplits('r-1', [
			{
				transaction_id: 'tx-1',
				splits: [
					{ amount: '-20.00', category_id: 'cat-1' },
					{ amount: '-10.00', category_id: 'cat-2' }
				]
			}
		]);
		const conv = await convertReceiptToManual('r-1', {
			account_id: 'acct-1',
			category_id: 'cat-1'
		});
		expect(conv.receipt.status).toBe('MANUAL');
		await dismissReceipt('r-1');

		expect(fetchSpy).toHaveBeenNthCalledWith(
			1,
			'http://localhost:8080/api/v1/receipts/r-1/match',
			expect.objectContaining({ method: 'POST' })
		);
		expect(fetchSpy).toHaveBeenNthCalledWith(
			2,
			'http://localhost:8080/api/v1/receipts/r-1/link',
			expect.objectContaining({
				method: 'POST',
				body: JSON.stringify({ transaction_ids: ['tx-1', 'tx-2'] })
			})
		);
		expect(fetchSpy).toHaveBeenNthCalledWith(
			3,
			'http://localhost:8080/api/v1/receipts/r-1/apply-splits',
			expect.objectContaining({ method: 'POST' })
		);
		expect(fetchSpy).toHaveBeenNthCalledWith(
			4,
			'http://localhost:8080/api/v1/receipts/r-1/convert',
			expect.objectContaining({ method: 'POST' })
		);
		expect(fetchSpy).toHaveBeenNthCalledWith(
			5,
			'http://localhost:8080/api/v1/receipts/r-1/dismiss',
			expect.objectContaining({ method: 'POST' })
		);
	});

	it('fetches raw receipt content by id', async () => {
		const rawDto = {
			id: 'r-1',
			subject: 'Shipped 3 items',
			sender_email: 'shipment-tracking@amazon.com',
			raw_html: '<p>Order total $77.21</p>',
			raw_text: 'Order total $77.21',
			created_at: '2026-12-01T12:00:00Z'
		};
		const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
			new Response(JSON.stringify(rawDto), { status: 200 })
		);

		const res = await fetchReceiptRawContent('r-1');
		expect(res).toEqual(rawDto);
		expect(fetchSpy).toHaveBeenCalledWith(
			'http://localhost:8080/api/v1/receipts/r-1/raw',
			expect.objectContaining({
				headers: expect.objectContaining({
					Authorization: 'Bearer test-token',
					'X-Workspace-ID': 'ws-123'
				})
			})
		);
	});

	it('maps 413 JSON file_too_large and HTML 413 responses to a friendly 5 MB error', async () => {
		vi.spyOn(globalThis, 'fetch')
			.mockResolvedValueOnce(
				new Response(JSON.stringify({ error: 'file_too_large' }), {
					status: 413,
					headers: { 'Content-Type': 'application/json' }
				})
			)
			.mockResolvedValueOnce(
				new Response('<html><body>413 Request Entity Too Large</body></html>', {
					status: 413,
					headers: { 'Content-Type': 'text/html' }
				})
			);

		const file = new File(['abc'], 'receipt.jpg', { type: 'image/jpeg' });
		await expect(uploadReceiptFile(file)).rejects.toThrow(
			'Receipt file exceeds the 5 MB upload limit.'
		);
		await expect(uploadReceiptFile(file)).rejects.toThrow(
			'Receipt file exceeds the 5 MB upload limit.'
		);
	});
});

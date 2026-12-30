import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ReceiptDTO, ReceiptRawContentDTO } from '$lib/api/receipts';

const {
	gotoMock,
	authState,
	workspaceState,
	demoState,
	navBadgesState,
	fetchReceiptsMock,
	fetchReceiptMock,
	updateReceiptMock,
	reparseReceiptMock,
	uploadReceiptFileMock,
	fetchReceiptRawContentMock
} = vi.hoisted(() => ({
	gotoMock: vi.fn(),
	authState: {
		isAuthenticated: true,
		canAccessOffline: false,
		ready: vi.fn().mockResolvedValue(undefined)
	},
	workspaceState: {
		activeWorkspaceId: 'ws-1',
		canEdit: true
	},
	demoState: {
		dataVersion: 1
	},
	navBadgesState: {
		unreviewedReceiptsCount: 0
	},
	fetchReceiptsMock: vi.fn(),
	fetchReceiptMock: vi.fn(),
	updateReceiptMock: vi.fn(),
	reparseReceiptMock: vi.fn(),
	uploadReceiptFileMock: vi.fn(),
	fetchReceiptRawContentMock: vi.fn()
}));

vi.mock('$app/navigation', () => ({ goto: gotoMock }));
vi.mock('$app/state', () => ({
	page: {
		url: new URL('http://localhost/receipts')
	}
}));
vi.mock('$lib/stores/auth.svelte', () => ({ auth: authState }));
vi.mock('$lib/stores/workspace.svelte', () => ({ workspace: workspaceState }));
vi.mock('$lib/stores/demo.svelte', () => ({ demo: demoState }));
vi.mock('$lib/stores/navBadges.svelte', () => ({ navBadges: navBadgesState }));
vi.mock('$lib/api/budget', () => ({
	fetchMonthBudget: vi.fn().mockResolvedValue({ categories: [] })
}));
vi.mock('$lib/api/transactions', () => ({
	fetchAccounts: vi.fn().mockResolvedValue([]),
	fetchAllTransactions: vi.fn().mockResolvedValue({ items: [], total: 0 })
}));
vi.mock('$lib/api/receipts', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/receipts')>('$lib/api/receipts');
	return {
		...actual,
		fetchReceipts: (...args: unknown[]) => fetchReceiptsMock(...args),
		fetchReceipt: (...args: unknown[]) => fetchReceiptMock(...args),
		updateReceipt: (...args: unknown[]) => updateReceiptMock(...args),
		reparseReceipt: (...args: unknown[]) => reparseReceiptMock(...args),
		uploadReceiptFile: (...args: unknown[]) => uploadReceiptFileMock(...args),
		fetchReceiptRawContent: (...args: unknown[]) => fetchReceiptRawContentMock(...args)
	};
});

import ReceiptsPage from './+page.svelte';

function makeReceipt(overrides: Partial<ReceiptDTO> = {}): ReceiptDTO {
	return {
		id: 'rcpt-edit-1',
		workspace_id: 'ws-1',
		sender_email: '',
		order_id: 'ORD-100',
		merchant_name: 'Target',
		total_amount: '50.00',
		tax_amount: '4.00',
		shipping_amount: '0.00',
		discount_amount: '0.00',
		receipt_date: '2026-12-17',
		status: 'ORPHANED',
		source: 'UPLOAD',
		splits_applied: false,
		line_items: [
			{
				id: 'li-1',
				description: 'Coffee',
				amount: '12.50',
				quantity: 1,
				sort_order: 0,
				suggested_category_id: null
			}
		],
		attachments: [],
		linked_transaction_ids: [],
		created_at: '2026-12-18T00:00:00Z',
		updated_at: '2026-12-18T00:00:00Z',
		...overrides
	};
}

describe('ReceiptsPage Edit Receipt modal', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
			this.setAttribute('open', '');
		};
		HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
			this.removeAttribute('open');
		};
	});

	it('updates receipt with numeric total, tax, shipping, discount, and line item amounts as strings', async () => {
		const initial = makeReceipt();
		const updated = makeReceipt({
			total_amount: '95.7',
			tax_amount: '7.5',
			shipping_amount: '5',
			discount_amount: '2.5'
		});
		fetchReceiptsMock.mockResolvedValueOnce({ items: [initial], total: 1, counts: {} });
		updateReceiptMock.mockResolvedValueOnce(updated);

		const { container, getByLabelText, getByRole } = render(ReceiptsPage);

		await waitFor(() => expect(getByRole('button', { name: 'Edit' })).toBeTruthy());
		await fireEvent.click(getByRole('button', { name: 'Edit' }));

		await fireEvent.input(getByLabelText('Total ($)'), { target: { value: '95.70' } });
		await fireEvent.input(getByLabelText('Tax ($)'), { target: { value: '7.50' } });
		await fireEvent.input(getByLabelText('Shipping ($)'), { target: { value: '5' } });
		await fireEvent.input(getByLabelText('Discount ($)'), { target: { value: '2.50' } });

		const editDialog = container.querySelector('dialog[aria-labelledby="edit-receipt-modal-title"]')!;
		const lineItemAmount = editDialog.querySelector(
			'input[type="number"][placeholder="0.00"]'
		) as HTMLInputElement;
		await fireEvent.input(lineItemAmount, { target: { value: '15.25' } });

		await fireEvent.click(getByRole('button', { name: 'Save Changes' }));

		await waitFor(() => expect(updateReceiptMock).toHaveBeenCalledTimes(1));
		expect(updateReceiptMock).toHaveBeenCalledWith('rcpt-edit-1', {
			merchant_name: 'Target',
			order_id: 'ORD-100',
			receipt_date: '2026-12-17',
			total_amount: '95.7',
			tax_amount: '7.5',
			shipping_amount: '5',
			discount_amount: '2.5',
			line_items: [
				{
					description: 'Coffee',
					amount: '15.25',
					quantity: 1,
					suggested_category_id: null
				}
			]
		});
	});
});

describe('ReceiptsPage background OCR scanning and polling', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
			this.setAttribute('open', '');
		};
		HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
			this.removeAttribute('open');
		};
	});

	afterEach(() => {
		vi.useRealTimers();
	});

	it('switches to Pending Match on upload and polls fetchReceipt until parse_method populates', async () => {
		vi.useFakeTimers();
		fetchReceiptsMock.mockResolvedValue({ items: [], total: 0, counts: {} });
		const pendingUpload = makeReceipt({
			id: 'rcpt-upload-1',
			merchant_name: '',
			total_amount: null,
			receipt_date: null,
			status: 'UNMATCHED',
			source: 'UPLOAD',
			parse_method: null,
			parse_error: null,
			line_items: [],
			attachments: [
				{
					id: 'att-1',
					filename: 'receipt.pdf',
					content_type: 'application/pdf',
					size_bytes: 1024,
					created_at: new Date().toISOString()
				}
			]
		});
		const parsedUpload = makeReceipt({
			...pendingUpload,
			merchant_name: 'Trader Joes',
			total_amount: '42.10',
			parse_method: 'ocr_pdf'
		});
		uploadReceiptFileMock.mockResolvedValueOnce(pendingUpload);
		fetchReceiptMock.mockResolvedValueOnce(parsedUpload);

		const { container, getByTestId, queryByTestId, getByText } = render(ReceiptsPage);

		await waitFor(() => expect(getByTestId('open-upload-receipt-btn')).toBeTruthy());
		await fireEvent.click(getByTestId('open-upload-receipt-btn'));

		const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
		const file = new File(['%PDF-1.4'], 'receipt.pdf', { type: 'application/pdf' });
		await fireEvent.change(fileInput, { target: { files: [file] } });

		const uploadDialog = getByTestId('receipt-upload-modal');
		const submitBtn = uploadDialog.querySelector('button[type="submit"]') as HTMLButtonElement;
		await fireEvent.click(submitBtn);

		await waitFor(() => expect(uploadReceiptFileMock).toHaveBeenCalledTimes(1));
		expect(getByTestId('receipts-tab-pending').getAttribute('aria-selected')).toBe('true');
		expect(getByTestId('receipt-parsing-banner')).toBeTruthy();

		await vi.advanceTimersByTimeAsync(2000);
		await waitFor(() => expect(fetchReceiptMock).toHaveBeenCalledWith('rcpt-upload-1'));
		await waitFor(() => expect(queryByTestId('receipt-parsing-banner')).toBeNull());
		expect(getByText('Trader Joes')).toBeTruthy();
	});

	it('closes Edit modal on Re-run Parser and polls until reparse completes', async () => {
		vi.useFakeTimers();
		const initial = makeReceipt({
			id: 'rcpt-reparse-1',
			status: 'ORPHANED',
			parse_method: 'ocr_image',
			parse_error: null
		});
		const reparsing = makeReceipt({
			...initial,
			parse_method: null,
			parse_error: null
		});
		const reparsed = makeReceipt({
			...initial,
			merchant_name: 'Whole Foods',
			parse_method: 'ocr_image'
		});
		fetchReceiptsMock.mockResolvedValue({ items: [initial], total: 1, counts: {} });
		reparseReceiptMock.mockResolvedValueOnce(reparsing);
		fetchReceiptMock.mockResolvedValueOnce(reparsed);

		const { container, getByRole, getByTestId, queryByTestId, getByText } = render(ReceiptsPage);

		await waitFor(() => expect(getByRole('button', { name: 'Edit' })).toBeTruthy());
		await fireEvent.click(getByRole('button', { name: 'Edit' }));

		const editDialog = container.querySelector(
			'dialog[aria-labelledby="edit-receipt-modal-title"]'
		) as HTMLDialogElement;
		expect(editDialog.hasAttribute('open')).toBe(true);

		await fireEvent.click(getByRole('button', { name: 'Re-run Parser' }));
		await waitFor(() => expect(reparseReceiptMock).toHaveBeenCalledWith('rcpt-reparse-1'));
		expect(editDialog.hasAttribute('open')).toBe(false);
		expect(getByTestId('receipt-parsing-banner')).toBeTruthy();

		await vi.advanceTimersByTimeAsync(2000);
		await waitFor(() => expect(fetchReceiptMock).toHaveBeenCalledWith('rcpt-reparse-1'));
		await waitFor(() => expect(queryByTestId('receipt-parsing-banner')).toBeNull());
		expect(getByText('Whole Foods')).toBeTruthy();
	});

	it('does not show scanning state or poll for legacy receipts older than 3 minutes', async () => {
		vi.useFakeTimers();
		const oldTimestamp = new Date(Date.now() - 10 * 60 * 1000).toISOString();
		const legacyReceipt = makeReceipt({
			id: 'rcpt-legacy-1',
			status: 'ORPHANED',
			parse_method: null,
			parse_error: null,
			updated_at: oldTimestamp,
			attachments: [
				{
					id: 'att-legacy',
					filename: 'old.jpg',
					content_type: 'image/jpeg',
					size_bytes: 512,
					created_at: oldTimestamp
				}
			]
		});
		fetchReceiptsMock.mockResolvedValueOnce({ items: [legacyReceipt], total: 1, counts: {} });

		const { queryByTestId, getByText } = render(ReceiptsPage);

		await waitFor(() => expect(getByText('Target')).toBeTruthy());
		expect(queryByTestId('receipt-parsing-banner')).toBeNull();

		await vi.advanceTimersByTimeAsync(5000);
		expect(fetchReceiptMock).not.toHaveBeenCalled();
	});
});

describe('ReceiptsPage Original Email modal', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
			this.setAttribute('open', '');
		};
		HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
			this.removeAttribute('open');
		};
	});

	it('renders email HTML in a popup-permitting sandbox with links rewritten to open in a new tab', async () => {
		const receipt = makeReceipt({
			id: 'rcpt-email-1',
			merchant_name: 'Amazon',
			source: 'EMAIL',
			has_raw_html: true,
			has_raw_text: true
		});
		fetchReceiptsMock.mockResolvedValue({ items: [receipt], total: 1, counts: {} });
		const rawContent: ReceiptRawContentDTO = {
			id: 'rcpt-email-raw',
			subject: 'Your Amazon.com order has shipped',
			sender_email: 'auto-confirm@amazon.com',
			raw_text: 'Your order has shipped.\nTrack it at https://www.amazon.com/gp/your-orders',
			raw_html:
				'<!DOCTYPE html><html><body>' +
				'<a href="https://www.amazon.com/gp/order">View order</a>' +
				'<a href="https://www.amazon.com/your-orders" target="_self">Order options</a>' +
				'<a href="mailto:cs-reply@amazon.com">Email customer service</a>' +
				'<a href="javascript:alert(1)">Rewards</a>' +
				'</body></html>',
			created_at: '2026-12-20T10:00:00Z'
		};
		fetchReceiptRawContentMock.mockResolvedValue(rawContent);

		const { getByTestId, getByRole } = render(ReceiptsPage);

		await waitFor(() => expect(getByTestId('view-email-btn')).toBeTruthy());
		await fireEvent.click(getByTestId('view-email-btn'));

		const dialog = getByTestId('original-email-modal');
		await waitFor(() =>
			expect(dialog.querySelector('iframe[title="Original email HTML"]')).toBeTruthy()
		);
		const iframe = dialog.querySelector(
			'iframe[title="Original email HTML"]'
		) as HTMLIFrameElement;

		expect(iframe.getAttribute('sandbox')).toBe('allow-popups allow-popups-to-escape-sandbox');
		expect(iframe.getAttribute('referrerpolicy')).toBe('no-referrer');

		const srcdoc = iframe.getAttribute('srcdoc') ?? '';
		const doc = new DOMParser().parseFromString(srcdoc, 'text/html');
		const anchors = Array.from(doc.querySelectorAll('a'));

		const orderLink = anchors.find((a) => a.getAttribute('href') === 'https://www.amazon.com/gp/order');
		expect(orderLink?.getAttribute('target')).toBe('_blank');
		expect(orderLink?.getAttribute('rel')).toContain('noopener');
		expect(orderLink?.getAttribute('rel')).toContain('noreferrer');

		const selfLink = anchors.find((a) =>
			(a.getAttribute('href') ?? '').includes('your-orders')
		);
		expect(selfLink?.getAttribute('target')).toBe('_blank');

		const mailtoLink = anchors.find((a) => (a.getAttribute('href') ?? '').startsWith('mailto:'));
		expect(mailtoLink?.getAttribute('href')).toBe('mailto:cs-reply@amazon.com');
		expect(mailtoLink?.hasAttribute('target')).toBe(false);

		expect(doc.querySelector('a[href^="javascript:"]')).toBeNull();
		expect(srcdoc).not.toContain('javascript:');

		// Plain Text tab still renders the unmodified body.
		await fireEvent.click(getByRole('tab', { name: 'Plain Text' }));
		const pre = dialog.querySelector('pre');
		expect(pre?.textContent).toBe(
			'Your order has shipped.\nTrack it at https://www.amazon.com/gp/your-orders'
		);
	});

	it('switches between the canonical Amazon order email and its companion', async () => {
		const canonical = makeReceipt({
			id: 'rcpt-canonical',
			subject: 'Your Amazon.com order',
			merchant_name: 'Amazon',
			order_id: '113-7851625-6697840',
			source: 'EMAIL',
			has_raw_html: true,
			has_raw_text: true,
			companion_emails: [
				{
					id: 'rcpt-companion',
					subject: 'Your package is out for delivery',
					sender_email: 'ship-update@amazon.com',
					has_raw_html: false,
					has_raw_text: true,
					created_at: '2026-12-21T10:00:00Z'
				}
			]
		});
		fetchReceiptsMock.mockResolvedValue({ items: [canonical], total: 1, counts: {} });
		fetchReceiptRawContentMock.mockImplementation(async (id: string) => {
			if (id === 'rcpt-companion') {
				return {
					id: 'rcpt-companion',
					subject: 'Your package is out for delivery',
					sender_email: 'ship-update@amazon.com',
					raw_text: 'Your package is out for delivery.',
					raw_html: null,
					created_at: '2026-12-21T10:00:00Z'
				};
			}
			return {
				id: 'rcpt-canonical',
				subject: 'Your Amazon.com order',
				sender_email: 'auto-confirm@amazon.com',
				raw_text: 'Order total: $77.21',
				raw_html: '<p>Order total: $77.21</p>',
				created_at: '2026-12-20T10:00:00Z'
			};
		});

		const { getByTestId } = render(ReceiptsPage);
		await waitFor(() => expect(getByTestId('view-email-btn')).toBeTruthy());
		await fireEvent.click(getByTestId('view-email-btn'));

		const dialog = getByTestId('original-email-modal');
		const tabs = getByTestId('companion-email-tabs');
		await waitFor(() =>
			expect(tabs.querySelectorAll('[data-testid="companion-email-tab"]')).toHaveLength(2)
		);
		await waitFor(() =>
			expect(dialog.querySelector('iframe[title="Original email HTML"]')).toBeTruthy()
		);
		expect(fetchReceiptRawContentMock).toHaveBeenCalledTimes(1);
		expect(fetchReceiptRawContentMock).toHaveBeenCalledWith('rcpt-canonical');
		expect(dialog.textContent).not.toContain('ship-update@amazon.com');

		// Switching to the companion fetches its body and moves the header with it.
		const companionTab = tabs.querySelectorAll('[data-testid="companion-email-tab"]')[1]!;
		await fireEvent.click(companionTab);
		await waitFor(() =>
			expect(fetchReceiptRawContentMock).toHaveBeenCalledWith('rcpt-companion')
		);
		expect(companionTab.getAttribute('aria-selected')).toBe('true');
		await waitFor(() =>
			expect(dialog.querySelector('pre')?.textContent).toBe(
				'Your package is out for delivery.'
			)
		);
		expect(dialog.textContent).toContain('ship-update@amazon.com');

		// Switching back reuses the cached body instead of re-requesting it.
		const canonicalTab = tabs.querySelectorAll('[data-testid="companion-email-tab"]')[0]!;
		await fireEvent.click(canonicalTab);
		await waitFor(() =>
			expect(dialog.querySelector('iframe[title="Original email HTML"]')).toBeTruthy()
		);
		expect(canonicalTab.getAttribute('aria-selected')).toBe('true');
		expect(fetchReceiptRawContentMock).toHaveBeenCalledTimes(2);
	});

	it('renders no order-email switcher for a receipt with a single email', async () => {
		const single = makeReceipt({
			id: 'rcpt-single',
			merchant_name: 'Amazon',
			source: 'EMAIL',
			has_raw_html: true,
			has_raw_text: true
		});
		fetchReceiptsMock.mockResolvedValue({ items: [single], total: 1, counts: {} });
		fetchReceiptRawContentMock.mockResolvedValue({
			id: 'rcpt-single',
			subject: 'Your Amazon.com order',
			sender_email: 'auto-confirm@amazon.com',
			raw_text: 'Order total: $12.00',
			raw_html: '<p>Order total: $12.00</p>',
			created_at: '2026-12-20T10:00:00Z'
		});

		const { getByTestId, queryByTestId } = render(ReceiptsPage);
		await waitFor(() => expect(getByTestId('view-email-btn')).toBeTruthy());
		expect(getByTestId('view-email-btn').textContent).toBe('View Email');

		await fireEvent.click(getByTestId('view-email-btn'));
		await waitFor(() =>
			expect(
				getByTestId('original-email-modal').querySelector(
					'iframe[title="Original email HTML"]'
				)
			).toBeTruthy()
		);
		expect(queryByTestId('companion-email-tabs')).toBeNull();
	});
});

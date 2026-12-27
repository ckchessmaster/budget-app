import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ReceiptDTO, ReceiptRawContentDTO } from '$lib/api/receipts';
import type { TransactionItemModel } from '$lib/types/transaction';

const mockApplyReceiptSplits = vi.fn();
const mockFetchReceiptRawContent = vi.fn();
const mockFetchReceiptAttachmentBlob = vi.fn();

vi.mock('$lib/api/receipts', () => ({
	applyReceiptSplits: (...args: unknown[]) => mockApplyReceiptSplits(...args),
	fetchReceiptRawContent: (...args: unknown[]) => mockFetchReceiptRawContent(...args),
	fetchReceiptAttachmentBlob: (...args: unknown[]) => mockFetchReceiptAttachmentBlob(...args)
}));

import ReceiptSplitModal from './ReceiptSplitModal.svelte';

const sampleCategories = [
	{ id: 'cat-elec', name: 'Electronics', groupName: 'Shopping' },
	{ id: 'cat-home', name: 'Household', groupName: 'Everyday' },
	{ id: 'cat-uncat', name: 'General', groupName: 'Misc' }
];

function makeReceipt(overrides: Partial<ReceiptDTO> = {}): ReceiptDTO {
	return {
		id: 'rcpt-1',
		workspace_id: 'ws-1',
		sender_email: 'auto-confirm@amazon.com',
		subject: 'Your Amazon.com order #112-1234567-8901234 has shipped with multiple items',
		order_id: '112-1234567-8901234',
		merchant_name: 'Amazon',
		total_amount: '108.00',
		tax_amount: '8.00',
		shipping_amount: '5.00',
		discount_amount: '5.00',
		receipt_date: '2026-12-01',
		status: 'MATCHED_SINGLE',
		source: 'EMAIL',
		parse_method: 'html_amazon',
		parse_error: null,
		splits_applied: false,
		has_raw_html: false,
		has_raw_text: false,
		line_items: [
			{
				id: 'li-1',
				description: 'USB-C Dock',
				amount: '75.00',
				quantity: 1,
				sort_order: 0,
				suggested_category_id: 'cat-elec'
			},
			{
				id: 'li-2',
				description: 'Paper Towels',
				amount: '25.00',
				quantity: 2,
				sort_order: 1,
				suggested_category_id: 'cat-home'
			}
		],
		attachments: [],
		linked_transaction_ids: ['tx-1'],
		created_at: '2026-12-01T14:30:00Z',
		updated_at: '2026-12-01T14:30:00Z',
		...overrides
	};
}

function makeTx(overrides: Partial<TransactionItemModel> = {}): TransactionItemModel {
	return {
		id: 'tx-1',
		accountId: 'acct-visa',
		origin: 'BANK_FEED',
		status: 'POSTED',
		amount: -108.0,
		merchantRaw: 'AMZN MKTP US*123ABC',
		merchantClean: 'Amazon',
		categoryId: 'cat-uncat',
		transactionDate: '2026-12-01',
		isCleared: true,
		...overrides
	};
}

describe('ReceiptSplitModal', () => {
	beforeAll(() => {
		HTMLDialogElement.prototype.showModal = function () {
			this.setAttribute('open', '');
		};
		HTMLDialogElement.prototype.close = function () {
			this.removeAttribute('open');
			this.dispatchEvent(new Event('close'));
		};
	});

	beforeEach(() => {
		mockApplyReceiptSplits.mockReset();
		mockFetchReceiptRawContent.mockReset();
		mockFetchReceiptAttachmentBlob.mockReset();
	});

	it('renders receipt metadata, financial breakdown, original line items, and linked bank charge details', async () => {
		const receipt = makeReceipt();
		const tx = makeTx();
		const writeTextMock = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', {
			value: { writeText: writeTextMock },
			configurable: true
		});

		const { getByTestId, getByText, getAllByText } = render(ReceiptSplitModal, {
			props: {
				open: true,
				receipt,
				transactions: [tx],
				categories: sampleCategories,
				accountsById: { 'acct-visa': 'Chase Sapphire' },
				onClose: vi.fn(),
				onApplied: vi.fn()
			}
		});

		const modal = getByTestId('receipt-split-modal');
		expect(modal.className).toContain('max-w-5xl');

		// Left reference pane metadata
		expect(getByTestId('receipt-subject').textContent).toContain(
			'Your Amazon.com order #112-1234567-8901234 has shipped with multiple items'
		);
		expect(getByText('auto-confirm@amazon.com')).toBeTruthy();
		expect(getByTestId('receipt-order-id').textContent).toBe('112-1234567-8901234');

		// Copy order ID
		await fireEvent.click(getByTestId('copy-order-id-btn'));
		expect(writeTextMock).toHaveBeenCalledWith('112-1234567-8901234');

		// Amazon order details link
		const amazonLink = getByTestId('amazon-order-link') as HTMLAnchorElement;
		expect(amazonLink.href).toBe(
			'https://www.amazon.com/gp/your-account/order-details?orderID=112-1234567-8901234'
		);
		expect(amazonLink.target).toBe('_blank');
		expect(amazonLink.rel).toContain('noopener');

		// Financial breakdown (Total $108.00, Subtotal $100.00, Tax $8.00, Shipping $5.00, Discount -$5.00)
		const refPane = getByTestId('receipt-reference-pane');
		expect(refPane.textContent).toContain('$108.00');
		expect(getByText('$100.00')).toBeTruthy();
		expect(getByText('$8.00')).toBeTruthy();
		expect(getByText('$5.00')).toBeTruthy();
		expect(getByText('-$5.00')).toBeTruthy();

		// Original parsed line items reference list (pre-tax amounts)
		const lineItemsList = getByTestId('original-line-items');
		expect(lineItemsList.textContent).toContain('USB-C Dock');
		expect(lineItemsList.textContent).toContain('$75.00');
		expect(lineItemsList.textContent).toContain('Paper Towels');
		expect(lineItemsList.textContent).toContain('×2');
		expect(lineItemsList.textContent).toContain('$25.00');
		expect(lineItemsList.textContent).toContain('Electronics');
		expect(lineItemsList.textContent).toContain('Household');

		// Linked bank charge card details
		const chargeCard = getByTestId('linked-charge-card');
		expect(getByTestId('charge-account-badge').textContent?.trim()).toBe('Chase Sapphire');
		expect(chargeCard.textContent).toContain('Raw: AMZN MKTP US*123ABC');
		expect(chargeCard.textContent).toContain('2026-12-01');
		expect(getAllByText('General').length).toBeGreaterThan(0);
	});

	it('lazily fetches raw email text and renders HTML strictly in a sandboxed iframe, plus attachment preview cleanup', async () => {
		const rawDto: ReceiptRawContentDTO = {
			id: 'rcpt-raw',
			subject: 'Order confirmation',
			sender_email: 'orders@store.example',
			raw_text: 'Item A $30.00\nTax $2.40\nTotal $32.40',
			raw_html:
				'<html><body><p>HTML Receipt Body</p>' +
				'<a href="https://store.example/order/123">View order</a>' +
				'<a href="https://store.example/ship" target="_self">Shipping details</a>' +
				'<a href="javascript:alert(1)">Track package</a>' +
				'<script>alert(1)</script></body></html>',
			created_at: '2026-12-01T10:00:00Z'
		};
		mockFetchReceiptRawContent.mockResolvedValue(rawDto);
		const imgBlob = new Blob(['fake-png'], { type: 'image/png' });
		mockFetchReceiptAttachmentBlob.mockResolvedValue(imgBlob);

		const createUrlSpy = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:mock-receipt-img');
		const revokeUrlSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});

		const receipt = makeReceipt({
			id: 'rcpt-raw',
			has_raw_text: true,
			has_raw_html: true,
			attachments: [
				{
					id: 'att-img',
					filename: 'receipt-scan.png',
					content_type: 'image/png',
					size_bytes: 4096,
					created_at: '2026-12-01T10:00:00Z'
				}
			]
		});

		const { getByTestId, rerender } = render(ReceiptSplitModal, {
			props: {
				open: true,
				receipt,
				transactions: [makeTx({ amount: -108.0 })],
				categories: sampleCategories,
				onClose: vi.fn(),
				onApplied: vi.fn()
			}
		});

		await waitFor(() => expect(mockFetchReceiptRawContent).toHaveBeenCalledWith('rcpt-raw'));
		expect(getByTestId('receipt-raw-text').textContent).toContain('Item A $30.00');

		// Switch to Email HTML tab -> rendered inside a sandbox that permits popups,
		// with links rewritten to open in a new tab and unsafe schemes stripped.
		await fireEvent.click(getByTestId('source-tab-html'));
		const iframe = getByTestId('receipt-raw-html-iframe') as HTMLIFrameElement;
		expect(iframe.getAttribute('sandbox')).toBe('allow-popups allow-popups-to-escape-sandbox');
		expect(iframe.getAttribute('referrerpolicy')).toBe('no-referrer');
		const srcdoc = iframe.getAttribute('srcdoc') ?? '';
		expect(srcdoc).toContain('HTML Receipt Body');
		expect(srcdoc).toContain('target="_blank"');
		expect(srcdoc).toContain('rel="noopener noreferrer"');
		expect(srcdoc).not.toContain('javascript:');
		expect(srcdoc).not.toContain('target="_self"');

		// Switch to Attachments tab & preview image
		await fireEvent.click(getByTestId('source-tab-attachments'));
		await fireEvent.click(getByTestId('preview-attachment-att-img'));
		await waitFor(() =>
			expect(mockFetchReceiptAttachmentBlob).toHaveBeenCalledWith('rcpt-raw', 'att-img')
		);
		expect(createUrlSpy).toHaveBeenCalledWith(imgBlob);
		const previewBox = getByTestId('attachment-inline-preview');
		const img = previewBox.querySelector('img') as HTMLImageElement;
		expect(img).toBeTruthy();
		expect(img.src).toBe('blob:mock-receipt-img');

		// Closing modal revokes created object URLs
		await rerender({
			open: false,
			receipt: null,
			transactions: [],
			categories: sampleCategories,
			onClose: vi.fn(),
			onApplied: vi.fn()
		});
		expect(revokeUrlSpy).toHaveBeenCalledWith('blob:mock-receipt-img');

		createUrlSpy.mockRestore();
		revokeUrlSpy.mockRestore();
	});

	it('shows empty-line-items notice, supports multi-charge account labels, auto-balance, and submits exact splits', async () => {
		const receiptNoItems = makeReceipt({
			id: 'rcpt-empty',
			merchant_name: 'Target',
			order_id: null,
			total_amount: '100.00',
			tax_amount: '7.50',
			shipping_amount: null,
			discount_amount: null,
			line_items: [],
			linked_transaction_ids: ['tx-1', 'tx-2']
		});
		const tx1 = makeTx({
			id: 'tx-1',
			accountId: 'acct-1',
			amount: -33.0,
			transactionDate: '2026-12-01',
			merchantClean: 'Target'
		});
		const tx2 = makeTx({
			id: 'tx-2',
			accountId: 'acct-2',
			amount: -67.0,
			transactionDate: '2026-12-02',
			merchantClean: 'Target'
		});

		const { getByTestId, getByLabelText, unmount } = render(ReceiptSplitModal, {
			props: {
				open: true,
				receipt: receiptNoItems,
				transactions: [tx1, tx2],
				categories: sampleCategories,
				accountsById: {
					'acct-1': 'Checking',
					'acct-2': 'Sapphire'
				},
				onClose: vi.fn(),
				onApplied: vi.fn()
			}
		});

		expect(getByTestId('empty-line-items-notice').textContent).toContain(
			'No itemized prices were parsed from this receipt'
		);

		// Bank Charge select option should clearly include amount, date, and account name
		const bankSelect = getByLabelText('Bank Charge', { selector: '#split-tx-0' }) as HTMLSelectElement;
		const optionTexts = Array.from(bankSelect.options).map((o) => o.textContent?.trim());
		expect(optionTexts).toEqual([
			'$33.00 · 2026-12-01 · Checking',
			'$67.00 · 2026-12-02 · Sapphire'
		]);

		unmount();

		// Now test proportional allocation + edit + auto-balance + submit payload
		const receiptItems = makeReceipt({
			id: 'rcpt-prop',
			total_amount: '108.00',
			tax_amount: '8.00',
			shipping_amount: null,
			discount_amount: null,
			linked_transaction_ids: ['tx-prop']
		});
		const updatedReceipt = { ...receiptItems, splits_applied: true };
		mockApplyReceiptSplits.mockResolvedValue(updatedReceipt);
		const onApplied = vi.fn();

		const view = render(ReceiptSplitModal, {
			props: {
				open: true,
				receipt: receiptItems,
				transactions: [makeTx({ id: 'tx-prop', amount: -108.0 })],
				categories: sampleCategories,
				accountsById: { 'acct-visa': 'Chase Sapphire' },
				onClose: vi.fn(),
				onApplied
			}
		});

		// Proportional allocation: $75/$100 of $108 = $81.00; $25/$100 of $108 = $27.00
		const amt0 = view.getByLabelText('Amount ($)', { selector: '#split-amt-0' }) as HTMLInputElement;
		const amt1 = view.getByLabelText('Amount ($)', { selector: '#split-amt-1' }) as HTMLInputElement;
		expect(amt0.value).toBe('81.00');
		expect(amt1.value).toBe('27.00');

		// Change first row amount -> triggers mismatch and Auto-balance button
		await fireEvent.input(amt0, { target: { value: '80.00' } });
		const submitBtn = view.getByTestId('submit-apply-splits-btn') as HTMLButtonElement;
		expect(submitBtn.disabled).toBe(true);

		await fireEvent.click(view.getByText('Auto-balance'));
		expect(amt1.value).toBe('28.00');
		expect(submitBtn.disabled).toBe(false);

		await fireEvent.click(submitBtn);
		await waitFor(() => expect(mockApplyReceiptSplits).toHaveBeenCalledTimes(1));
		expect(mockApplyReceiptSplits).toHaveBeenCalledWith('rcpt-prop', [
			{
				transaction_id: 'tx-prop',
				splits: [
					{ amount: '-80.00', category_id: 'cat-elec', user_notes: 'USB-C Dock' },
					{ amount: '-28.00', category_id: 'cat-home', user_notes: 'Paper Towels' }
				]
			}
		]);
		expect(onApplied).toHaveBeenCalledWith(updatedReceipt);
	});

	it('prefills split rows from linked transaction category without falling back to categories[0], and supports Keep Existing + CategorySearchPicker', async () => {
		const onKeepExisting = vi.fn();
		const receiptNoItems = makeReceipt({
			id: 'rcpt-prefill',
			line_items: []
		});
		const categorizedTx = makeTx({
			id: 'tx-prefill',
			categoryId: 'cat-home'
		});

		const { getByTestId, getByText, getByLabelText } = render(ReceiptSplitModal, {
			props: {
				open: true,
				receipt: receiptNoItems,
				transactions: [categorizedTx],
				categories: sampleCategories,
				onClose: vi.fn(),
				onApplied: vi.fn(),
				onKeepExisting
			}
		});

		// Should prefill from tx.categoryId ('Household'), not categories[0] ('Electronics')
		const pickerTrigger = getByTestId('split-cat-0-trigger');
		expect(pickerTrigger.textContent).toContain('Household');

		// Can open searchable CategorySearchPicker and switch category
		await fireEvent.click(pickerTrigger);
		await fireEvent.input(getByLabelText('Search categories...'), { target: { value: 'Elec' } });
		await fireEvent.click(getByText('Electronics'));
		expect(getByTestId('split-cat-0-trigger').textContent).toContain('Electronics');

		// Keep Existing button is shown in footer and calls onKeepExisting
		await fireEvent.click(getByTestId('modal-keep-existing-btn'));
		expect(onKeepExisting).toHaveBeenCalledWith(receiptNoItems);
	});
});

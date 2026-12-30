import { fireEvent, render } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import type { ReceiptDTO } from '$lib/api/receipts';
import type { TransactionItemModel } from '$lib/types/transaction';
import OrphanedReceiptCard from './OrphanedReceiptCard.svelte';

function makeReceipt(overrides: Partial<ReceiptDTO> = {}): ReceiptDTO {
	return {
		id: 'rcpt-1',
		workspace_id: 'ws-1',
		sender_email: 'auto-confirm@amazon.com',
		subject: 'Your Amazon.com order #112-1234567',
		order_id: '112-1234567',
		merchant_name: 'Amazon',
		total_amount: '100.00',
		tax_amount: '7.41',
		shipping_amount: null,
		discount_amount: null,
		receipt_date: '2026-11-28',
		status: 'ORPHANED',
		source: 'EMAIL',
		parse_method: 'html_amazon',
		parse_error: null,
		splits_applied: false,
		line_items: [
			{
				id: 'li-1',
				description: 'USB-C Hub',
				amount: '30.00',
				quantity: 1,
				sort_order: 0,
				suggested_category_id: 'cat-1'
			}
		],
		attachments: [
			{
				id: 'att-1',
				filename: 'receipt.pdf',
				content_type: 'application/pdf',
				size_bytes: 2048,
				created_at: '2026-11-28T10:00:00Z'
			}
		],
		linked_transaction_ids: [],
		created_at: '2026-11-28T10:00:00Z',
		updated_at: '2026-11-28T10:00:00Z',
		...overrides
	};
}

function makeTx(overrides: Partial<TransactionItemModel> = {}): TransactionItemModel {
	return {
		id: 'tx-1',
		accountId: 'acc-1',
		origin: 'BANK_FEED',
		status: 'POSTED',
		amount: -33.0,
		merchantRaw: 'AMAZON MKTPL*12345',
		merchantClean: 'Amazon Marketplace',
		categoryId: 'cat-1',
		transactionDate: '2026-11-29',
		isCleared: true,
		...overrides
	};
}

describe('OrphanedReceiptCard', () => {
	it('renders orphaned receipt metadata, line items, and invokes resolution callbacks', async () => {
		const onTryMatch = vi.fn();
		const onLink = vi.fn();
		const onConvert = vi.fn();
		const onEdit = vi.fn();
		const onDismiss = vi.fn();
		const onViewAttachment = vi.fn();
		const onDeleteAttachment = vi.fn();

		const receipt = makeReceipt();
		const { getByText, getByTestId } = render(OrphanedReceiptCard, {
			props: {
				receipt,
				canEdit: true,
				categoriesById: { 'cat-1': 'Electronics' },
				onTryMatch,
				onLink,
				onConvert,
				onEdit,
				onDismiss,
				onViewAttachment,
				onDeleteAttachment
			}
		});

		expect(getByText('Amazon')).toBeTruthy();
		expect(getByTestId('receipt-status-badge').textContent).toContain('Orphaned');
		expect(getByTestId('receipt-sender-email').textContent).toContain('auto-confirm@amazon.com');
		expect(getByTestId('receipt-received-at').textContent).toContain('Received');
		expect(getByTestId('receipt-subtotal').textContent).toContain('Sub $92.59');
		expect(getByText('USB-C Hub')).toBeTruthy();
		expect(getByText('Electronics')).toBeTruthy();
		expect(getByText('receipt.pdf')).toBeTruthy();

		await fireEvent.click(getByTestId('try-match-btn'));
		expect(onTryMatch).toHaveBeenCalledWith(receipt);

		await fireEvent.click(getByTestId('link-charge-btn'));
		expect(onLink).toHaveBeenCalledWith(receipt);

		await fireEvent.click(getByTestId('convert-manual-btn'));
		expect(onConvert).toHaveBeenCalledWith(receipt);

		await fireEvent.click(getByTestId('edit-receipt-btn'));
		expect(onEdit).toHaveBeenCalledWith(receipt);

		await fireEvent.click(getByTestId('discard-receipt-btn'));
		expect(onDismiss).toHaveBeenCalledWith(receipt);

		await fireEvent.click(getByText('View Original'));
		expect(onViewAttachment).toHaveBeenCalledWith(receipt, receipt.attachments[0]);

		await fireEvent.click(getByText('Delete'));
		expect(onDeleteAttachment).toHaveBeenCalledWith(receipt, receipt.attachments[0]);
	});

	it('renders linked bank charge details with account name, date, amount, merchant, and category', () => {
		const receipt = makeReceipt({
			status: 'MATCHED_SINGLE',
			linked_transaction_ids: ['tx-1']
		});
		const tx = makeTx();

		const { getByTestId } = render(OrphanedReceiptCard, {
			props: {
				receipt,
				canEdit: true,
				categoriesById: { 'cat-1': 'Shopping' },
				accountsById: { 'acc-1': 'Chase Sapphire' },
				linkedTransactions: [tx]
			}
		});

		const section = getByTestId('linked-transactions-section');
		expect(section.textContent).toContain('2026-11-29');
		expect(section.textContent).toContain('Chase Sapphire');
		expect(section.textContent).toContain('Amazon Marketplace');
		expect(section.textContent).toContain('AMAZON MKTPL*12345');
		expect(section.textContent).toContain('Shopping');
		expect(section.textContent).toContain('$33.00');
	});

	it('shows View Email button when raw content exists and invokes callback for read_only users', async () => {
		const onViewEmail = vi.fn();
		const receiptWithEmail = makeReceipt({
			attachments: [],
			has_raw_html: true,
			has_raw_text: true
		});

		const { getByTestId, queryByTestId, rerender } = render(OrphanedReceiptCard, {
			props: {
				receipt: receiptWithEmail,
				canEdit: false,
				onViewEmail
			}
		});

		const btn = getByTestId('view-email-btn');
		expect(btn.textContent).toContain('View Email');
		await fireEvent.click(btn);
		expect(onViewEmail).toHaveBeenCalledWith(receiptWithEmail);

		await rerender({
			receipt: makeReceipt({ attachments: [], has_raw_html: false, has_raw_text: false }),
			canEdit: false,
			onViewEmail
		});
		expect(queryByTestId('view-email-btn')).toBeNull();
	});

	it('supports copying order ID and renders Amazon order details link only for 3-7-7 Amazon order IDs', async () => {
		const writeText = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', {
			value: { writeText },
			configurable: true
		});

		const amazonReceipt = makeReceipt({
			merchant_name: 'Amazon.com',
			order_id: '112-1234567-7654321'
		});

		const { getByTestId, queryByTestId, rerender } = render(OrphanedReceiptCard, {
			props: { receipt: amazonReceipt, canEdit: true }
		});

		const copyBtn = getByTestId('copy-order-id-btn');
		await fireEvent.click(copyBtn);
		expect(writeText).toHaveBeenCalledWith('112-1234567-7654321');
		expect(copyBtn.textContent).toContain('Copied');

		const amazonLink = getByTestId('amazon-order-link') as HTMLAnchorElement;
		expect(amazonLink.href).toBe(
			'https://www.amazon.com/gp/your-account/order-details?orderID=112-1234567-7654321'
		);
		expect(amazonLink.target).toBe('_blank');
		expect(amazonLink.rel).toContain('noopener');

		await rerender({
			receipt: makeReceipt({ merchant_name: 'Target', order_id: '112-1234567-7654321' }),
			canEdit: true
		});
		expect(queryByTestId('amazon-order-link')).toBeNull();

		await rerender({
			receipt: makeReceipt({ merchant_name: 'Amazon', order_id: '112-1234567' }),
			canEdit: true
		});
		expect(queryByTestId('amazon-order-link')).toBeNull();
	});

	it('shows Review & Apply Splits for matched receipt before splits are applied', async () => {
		const onReviewSplits = vi.fn();
		const receipt = makeReceipt({
			status: 'MATCHED_MULTI',
			linked_transaction_ids: ['tx-1', 'tx-2']
		});

		const { getByTestId, queryByTestId, rerender } = render(OrphanedReceiptCard, {
			props: { receipt, canEdit: true, onReviewSplits }
		});

		await fireEvent.click(getByTestId('review-splits-btn'));
		expect(onReviewSplits).toHaveBeenCalledWith(receipt);

		await rerender({
			receipt: makeReceipt({ ...receipt, splits_applied: true }),
			canEdit: true,
			onReviewSplits
		});
		expect(queryByTestId('review-splits-btn')).toBeNull();
		expect(getByTestId('receipt-splits-applied-badge').textContent).toContain('Splits Applied');
	});

	it('hides mutation actions for read_only users while preserving View Original', () => {
		const receipt = makeReceipt();
		const { queryByTestId, queryByText, getByText } = render(OrphanedReceiptCard, {
			props: { receipt, canEdit: false }
		});

		expect(getByText('View Original')).toBeTruthy();
		expect(queryByText('Delete')).toBeNull();
		expect(queryByTestId('try-match-btn')).toBeNull();
		expect(queryByTestId('link-charge-btn')).toBeNull();
		expect(queryByTestId('convert-manual-btn')).toBeNull();
		expect(queryByTestId('edit-receipt-btn')).toBeNull();
		expect(queryByTestId('discard-receipt-btn')).toBeNull();
	});

	it('shows Keep Existing button only when all linked transactions are categorized and invokes onKeepExisting', async () => {
		const onKeepExisting = vi.fn();
		const receipt = makeReceipt({
			status: 'MATCHED_SINGLE',
			linked_transaction_ids: ['tx-1'],
			splits_applied: false
		});

		const { getByTestId, queryByTestId, rerender } = render(OrphanedReceiptCard, {
			props: {
				receipt,
				canEdit: true,
				linkedTransactions: [makeTx({ categoryId: 'cat-1' })],
				onKeepExisting
			}
		});

		const keepBtn = getByTestId('keep-existing-btn');
		await fireEvent.click(keepBtn);
		expect(onKeepExisting).toHaveBeenCalledWith(receipt);

		await rerender({
			receipt,
			canEdit: true,
			linkedTransactions: [makeTx({ categoryId: null, plannedIncomeId: null, splits: [] })],
			onKeepExisting
		});
		expect(queryByTestId('keep-existing-btn')).toBeNull();
	});

	it('shows a parse-method badge mapping vision, OCR, and email parser methods', async () => {
		const { getByTestId, queryByTestId, rerender } = render(OrphanedReceiptCard, {
			props: { receipt: makeReceipt({ parse_method: 'vision_llm' }), canEdit: false }
		});
		expect(getByTestId('receipt-parse-method-badge').textContent).toContain('Vision AI');

		await rerender({
			receipt: makeReceipt({ parse_method: 'ocr_image' }),
			canEdit: false
		});
		expect(getByTestId('receipt-parse-method-badge').textContent).toContain('OCR');

		await rerender({
			receipt: makeReceipt({ parse_method: 'html_amazon' }),
			canEdit: false
		});
		expect(getByTestId('receipt-parse-method-badge').textContent).toContain('Email Parser');

		await rerender({ receipt: makeReceipt({ parse_method: null }), canEdit: false });
		expect(queryByTestId('receipt-parse-method-badge')).toBeNull();
	});

	it('renders persisted parser warnings when present', () => {
		const receipt = makeReceipt({
			parse_warnings: ['split tender detected: $10.00 gift card applied', 'vision extraction unavailable']
		});
		const { getByTestId, queryByTestId, rerender } = render(OrphanedReceiptCard, {
			props: { receipt, canEdit: false }
		});

		const warnings = getByTestId('receipt-parse-warnings');
		expect(warnings.textContent).toContain('split tender detected');
		expect(warnings.textContent).toContain('vision extraction unavailable');

		rerender({ receipt: makeReceipt({ parse_warnings: [] }), canEdit: false });
		expect(queryByTestId('receipt-parse-warnings')).toBeNull();
	});

	it('labels the raw-content button View OCR Text for uploads and View Email for emails', () => {
		const upload = makeReceipt({
			source: 'UPLOAD',
			sender_email: 'upload@local',
			attachments: [],
			has_raw_text: true
		});
		const { getByTestId, rerender } = render(OrphanedReceiptCard, {
			props: { receipt: upload, canEdit: false }
		});
		expect(getByTestId('view-email-btn').textContent).toContain('View OCR Text');

		rerender({
			receipt: makeReceipt({ attachments: [], has_raw_html: true, has_raw_text: true }),
			canEdit: false
		});
		expect(getByTestId('view-email-btn').textContent).toContain('View Email');
	});

	it('counts companion emails on the View Email button', () => {
		const withCompanion = makeReceipt({
			attachments: [],
			has_raw_html: true,
			has_raw_text: true,
			companion_emails: [
				{
					id: 'rcpt-companion-1',
					subject: 'Shipped 3 items',
					sender_email: 'auto-confirm@amazon.com',
					parse_method: 'text_amazon',
					has_raw_html: true,
					has_raw_text: true,
					created_at: '2026-11-29T10:00:00Z'
				}
			]
		});
		const { getByTestId, rerender } = render(OrphanedReceiptCard, {
			props: { receipt: withCompanion, canEdit: false }
		});
		expect(getByTestId('view-email-btn').textContent).toContain('View Email (2)');

		// A single email stays unlabelled so unchanged receipts look exactly as before.
		rerender({
			receipt: makeReceipt({ attachments: [], has_raw_html: true, has_raw_text: true }),
			canEdit: false
		});
		expect(getByTestId('view-email-btn').textContent).toBe('View Email');

		// Companions alone still expose the button when the canonical row has no body.
		rerender({
			receipt: makeReceipt({
				attachments: [],
				has_raw_html: false,
				has_raw_text: false,
				companion_emails: [
					{
						id: 'rcpt-companion-1',
						subject: 'Shipped 3 items',
						sender_email: 'auto-confirm@amazon.com',
						has_raw_html: false,
						has_raw_text: true,
						created_at: '2026-11-29T10:00:00Z'
					}
				]
			}),
			canEdit: false
		});
		expect(getByTestId('view-email-btn').textContent).toContain('View Email (1)');
	});

	it('shows Re-run Parser on editable upload cards and invokes onReparse', async () => {
		const onReparse = vi.fn();
		const upload = makeReceipt({
			source: 'UPLOAD',
			sender_email: 'upload@local',
			parse_method: null,
			status: 'UNMATCHED'
		});

		const { getByTestId, queryByTestId, rerender } = render(OrphanedReceiptCard, {
			props: { receipt: upload, canEdit: true, onReparse }
		});

		const btn = getByTestId('reparse-receipt-btn');
		expect(btn.textContent).toContain('Re-run Parser');
		await fireEvent.click(btn);
		expect(onReparse).toHaveBeenCalledWith(upload);

		// Parsing in flight hides it.
		await rerender({ receipt: upload, canEdit: true, parsing: true, onReparse });
		expect(queryByTestId('reparse-receipt-btn')).toBeNull();

		// Email receipts and read-only users never see it.
		await rerender({
			receipt: makeReceipt({ has_raw_text: true }),
			canEdit: true,
			onReparse
		});
		expect(queryByTestId('reparse-receipt-btn')).toBeNull();

		await rerender({ receipt: upload, canEdit: false, onReparse });
		expect(queryByTestId('reparse-receipt-btn')).toBeNull();
	});

	it('renders scanning banner when parsing=true and hides it when parse_error is present or parsing=false', async () => {
		const receipt = makeReceipt({ status: 'UNMATCHED', parse_method: null, parse_error: null });
		const { getByTestId, queryByTestId, rerender } = render(OrphanedReceiptCard, {
			props: { receipt, canEdit: true, parsing: true }
		});

		expect(getByTestId('receipt-scanning-badge').textContent).toContain('Scanning');
		expect(getByTestId('receipt-parsing-banner').textContent).toContain(
			'Extracting receipt details in the background'
		);

		await rerender({
			receipt: makeReceipt({ status: 'UNMATCHED', parse_method: null, parse_error: 'ocr_unavailable' }),
			canEdit: true,
			parsing: true
		});
		expect(queryByTestId('receipt-scanning-badge')).toBeNull();
		expect(queryByTestId('receipt-parsing-banner')).toBeNull();

		await rerender({ receipt, canEdit: true, parsing: false });
		expect(queryByTestId('receipt-scanning-badge')).toBeNull();
		expect(queryByTestId('receipt-parsing-banner')).toBeNull();
	});
});

import { fireEvent, render } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import type { ReceiptDTO } from '$lib/api/receipts';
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
});

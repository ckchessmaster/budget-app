import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ReceiptDTO } from '$lib/api/receipts';

const { uploadReceiptFileMock, createReceiptMock, prepareReceiptFileForUploadMock } = vi.hoisted(
	() => ({
		uploadReceiptFileMock: vi.fn(),
		createReceiptMock: vi.fn(),
		prepareReceiptFileForUploadMock: vi.fn()
	})
);

vi.mock('$lib/api/receipts', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/receipts')>('$lib/api/receipts');
	return {
		...actual,
		uploadReceiptFile: (...args: unknown[]) => uploadReceiptFileMock(...args),
		createReceipt: (...args: unknown[]) => createReceiptMock(...args)
	};
});

vi.mock('$lib/utils/receiptUpload', async () => {
	const actual = await vi.importActual<typeof import('$lib/utils/receiptUpload')>(
		'$lib/utils/receiptUpload'
	);
	return {
		...actual,
		prepareReceiptFileForUpload: (...args: unknown[]) => prepareReceiptFileForUploadMock(...args)
	};
});

import ReceiptUploadModal from './ReceiptUploadModal.svelte';

function makeReceipt(overrides: Partial<ReceiptDTO> = {}): ReceiptDTO {
	return {
		id: 'rcpt-1',
		workspace_id: 'ws-1',
		sender_email: '',
		merchant_name: 'Walmart',
		total_amount: '95.7',
		receipt_date: '2026-12-17',
		status: 'UNMATCHED',
		source: 'UPLOAD',
		splits_applied: false,
		line_items: [],
		attachments: [],
		linked_transaction_ids: [],
		created_at: '2026-12-18T00:00:00Z',
		updated_at: '2026-12-18T00:00:00Z',
		...overrides
	};
}

describe('ReceiptUploadModal', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
			this.setAttribute('open', '');
		};
		HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
			this.removeAttribute('open');
		};
		prepareReceiptFileForUploadMock.mockImplementation(async (file: File) => ({
			file,
			compressed: false,
			originalBytes: file.size
		}));
	});

	it('submits Upload tab with numeric Total $ without throwing trim error', async () => {
		const created = makeReceipt();
		uploadReceiptFileMock.mockResolvedValueOnce(created);
		const onCreated = vi.fn();

		const { getByLabelText, getByRole } = render(ReceiptUploadModal, {
			props: {
				open: true,
				categories: [],
				onClose: vi.fn(),
				onCreated
			}
		});

		const file = new File([new Uint8Array(1024)], 'PXL_20261218_025338530.MP.jpg', {
			type: 'image/jpeg'
		});
		const fileInput = getByLabelText(/Receipt PDF or Image/i) as HTMLInputElement;
		await fireEvent.change(fileInput, { target: { files: [file] } });

		await fireEvent.input(getByLabelText(/Merchant \(optional\)/i), {
			target: { value: 'Walmart' }
		});
		await fireEvent.input(getByLabelText(/Date \(optional\)/i), {
			target: { value: '2026-12-17' }
		});
		await fireEvent.input(getByLabelText(/Total \$ \(optional\)/i), {
			target: { value: '95.70' }
		});

		await fireEvent.click(getByRole('button', { name: 'Upload Receipt' }));

		await waitFor(() => expect(uploadReceiptFileMock).toHaveBeenCalledTimes(1));
		expect(uploadReceiptFileMock).toHaveBeenCalledWith(file, {
			merchant_name: 'Walmart',
			receipt_date: '2026-12-17',
			total_amount: '95.7'
		});
		expect(onCreated).toHaveBeenCalledWith(created);
	});

	it('handles cleared Total $ (null coercion in Svelte 5) as undefined', async () => {
		const created = makeReceipt({ total_amount: null });
		uploadReceiptFileMock.mockResolvedValueOnce(created);

		const { getByLabelText, getByRole } = render(ReceiptUploadModal, {
			props: {
				open: true,
				categories: [],
				onClose: vi.fn(),
				onCreated: vi.fn()
			}
		});

		const file = new File([new Uint8Array(512)], 'receipt.jpg', { type: 'image/jpeg' });
		await fireEvent.change(getByLabelText(/Receipt PDF or Image/i), {
			target: { files: [file] }
		});

		const totalInput = getByLabelText(/Total \$ \(optional\)/i);
		await fireEvent.input(totalInput, { target: { value: '42.5' } });
		await fireEvent.input(totalInput, { target: { value: '' } });

		await fireEvent.click(getByRole('button', { name: 'Upload Receipt' }));

		await waitFor(() => expect(uploadReceiptFileMock).toHaveBeenCalledTimes(1));
		expect(uploadReceiptFileMock).toHaveBeenCalledWith(file, {
			merchant_name: undefined,
			receipt_date: undefined,
			total_amount: undefined
		});
	});

	it('submits Manual tab with numeric total, tax, shipping, and line-item amounts as strings', async () => {
		const created = makeReceipt({ source: 'MANUAL', merchant_name: 'Costco' });
		createReceiptMock.mockResolvedValueOnce(created);
		const onCreated = vi.fn();

		const { container, getByLabelText, getByPlaceholderText, getByRole } = render(
			ReceiptUploadModal,
			{
				props: {
					open: true,
					categories: [],
					onClose: vi.fn(),
					onCreated
				}
			}
		);

		await fireEvent.click(getByRole('button', { name: 'Paste Email / Manual Entry' }));

		await fireEvent.input(getByLabelText('Merchant'), { target: { value: 'Costco' } });
		await fireEvent.input(getByLabelText('Total ($)'), { target: { value: '125.40' } });
		await fireEvent.input(getByLabelText('Tax ($)'), { target: { value: '9.20' } });
		await fireEvent.input(getByLabelText('Shipping ($)'), { target: { value: '0' } });

		await fireEvent.click(getByRole('button', { name: '+ Add Item' }));
		await fireEvent.input(getByPlaceholderText('Description'), {
			target: { value: 'Paper Towels' }
		});
		const lineItemAmount = container.querySelector(
			'input[type="number"][placeholder="0.00"]:not(#manual-total):not(#manual-tax):not(#manual-ship)'
		) as HTMLInputElement;
		await fireEvent.input(lineItemAmount, { target: { value: '24.99' } });

		await fireEvent.click(getByRole('button', { name: 'Save Receipt' }));

		await waitFor(() => expect(createReceiptMock).toHaveBeenCalledTimes(1));
		expect(createReceiptMock).toHaveBeenCalledWith(
			expect.objectContaining({
				merchant_name: 'Costco',
				total_amount: '125.4',
				tax_amount: '9.2',
				shipping_amount: '0',
				line_items: [
					{
						description: 'Paper Towels',
						amount: '24.99',
						quantity: 1,
						suggested_category_id: null
					}
				]
			})
		);
		expect(onCreated).toHaveBeenCalledWith(created);
	});

	it('rejects > 5 MB PDF immediately and blocks submission', async () => {
		const { getByLabelText, getByRole } = render(ReceiptUploadModal, {
			props: {
				open: true,
				categories: [],
				onClose: vi.fn(),
				onCreated: vi.fn()
			}
		});

		const bigPdf = new File([new Uint8Array(6 * 1024 * 1024)], 'big.pdf', {
			type: 'application/pdf'
		});
		await fireEvent.change(getByLabelText(/Receipt PDF or Image/i), {
			target: { files: [bigPdf] }
		});

		expect(getByRole('alert').textContent).toMatch(/exceeds the 5 MB upload limit/i);
		const submitBtn = getByRole('button', { name: 'Upload Receipt' }) as HTMLButtonElement;
		expect(submitBtn.disabled).toBe(true);
		expect(uploadReceiptFileMock).not.toHaveBeenCalled();
	});

	it('shows auto-optimize notice for > 5 MB JPEG and uploads compressed file', async () => {
		const bigJpg = new File([new Uint8Array(7 * 1024 * 1024)], 'PXL_20261218.MP.jpg', {
			type: 'image/jpeg'
		});
		const compressedJpg = new File([new Uint8Array(800_000)], 'PXL_20261218.MP.jpg', {
			type: 'image/jpeg'
		});
		prepareReceiptFileForUploadMock.mockResolvedValueOnce({
			file: compressedJpg,
			compressed: true,
			originalBytes: bigJpg.size
		});
		uploadReceiptFileMock.mockResolvedValueOnce(makeReceipt());

		const { getByLabelText, getByRole } = render(ReceiptUploadModal, {
			props: {
				open: true,
				categories: [],
				onClose: vi.fn(),
				onCreated: vi.fn()
			}
		});

		await fireEvent.change(getByLabelText(/Receipt PDF or Image/i), {
			target: { files: [bigJpg] }
		});

		expect(getByRole('status').textContent).toMatch(/automatically optimized to under 5 MB/i);

		await fireEvent.click(getByRole('button', { name: 'Upload Receipt' }));

		await waitFor(() => expect(uploadReceiptFileMock).toHaveBeenCalledTimes(1));
		expect(prepareReceiptFileForUploadMock).toHaveBeenCalledWith(bigJpg);
		expect(uploadReceiptFileMock).toHaveBeenCalledWith(compressedJpg, {
			merchant_name: undefined,
			receipt_date: undefined,
			total_amount: undefined
		});
	});
});

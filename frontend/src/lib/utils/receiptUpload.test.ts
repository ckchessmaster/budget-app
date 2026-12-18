import { describe, expect, it, vi } from 'vitest';
import {
	MAX_RECEIPT_ATTACHMENT_BYTES,
	buildValidLineItemInputs,
	isCompressibleReceiptImage,
	normalizeDecimalInput,
	normalizeOptionalDecimalInput,
	prepareReceiptFileForUpload
} from './receiptUpload';

describe('receiptUpload utilities', () => {
	describe('normalizeDecimalInput & normalizeOptionalDecimalInput', () => {
		it('handles numbers, strings, zero, null, undefined, and non-finite numbers', () => {
			expect(normalizeDecimalInput(95.7)).toBe('95.7');
			expect(normalizeDecimalInput(0)).toBe('0');
			expect(normalizeDecimalInput(NaN)).toBe('');
			expect(normalizeDecimalInput(Infinity)).toBe('');
			expect(normalizeDecimalInput('95.70')).toBe('95.70');
			expect(normalizeDecimalInput('  12.50  ')).toBe('12.50');
			expect(normalizeDecimalInput('')).toBe('');
			expect(normalizeDecimalInput('   ')).toBe('');
			expect(normalizeDecimalInput(null)).toBe('');
			expect(normalizeDecimalInput(undefined)).toBe('');

			expect(normalizeOptionalDecimalInput(95.7)).toBe('95.7');
			expect(normalizeOptionalDecimalInput(0)).toBe('0');
			expect(normalizeOptionalDecimalInput('')).toBeUndefined();
			expect(normalizeOptionalDecimalInput(null)).toBeUndefined();
			expect(normalizeOptionalDecimalInput(undefined)).toBeUndefined();
		});
	});

	describe('buildValidLineItemInputs', () => {
		it('normalizes numeric amounts to strings, keeps 0, drops incomplete rows, and preserves metadata', () => {
			const result = buildValidLineItemInputs([
				{ description: '  Milk  ', amount: 4.5, quantity: 2, suggested_category_id: 'cat-1' },
				{ description: 'Free sample', amount: 0, quantity: 1, suggested_category_id: null },
				{ description: 'Missing amount', amount: null, quantity: 1 },
				{ description: '   ', amount: 10 },
				{ description: 'Bread', amount: ' 3.25 ' }
			]);

			expect(result).toEqual([
				{ description: 'Milk', amount: '4.5', quantity: 2, suggested_category_id: 'cat-1' },
				{ description: 'Free sample', amount: '0', quantity: 1, suggested_category_id: null },
				{ description: 'Bread', amount: '3.25' }
			]);
		});
	});

	describe('isCompressibleReceiptImage', () => {
		it('detects JPEG/PNG/WebP by MIME type or extension when MIME is empty', () => {
			expect(
				isCompressibleReceiptImage(new File(['x'], 'photo.MP.jpg', { type: 'image/jpeg' }))
			).toBe(true);
			expect(isCompressibleReceiptImage(new File(['x'], 'scan.png', { type: 'image/png' }))).toBe(
				true
			);
			expect(
				isCompressibleReceiptImage(new File(['x'], 'receipt.webp', { type: 'image/webp' }))
			).toBe(true);
			expect(isCompressibleReceiptImage(new File(['x'], 'receipt.JPG', { type: '' }))).toBe(true);
			expect(
				isCompressibleReceiptImage(new File(['x'], 'receipt.pdf', { type: 'application/pdf' }))
			).toBe(false);
		});
	});

	describe('prepareReceiptFileForUpload', () => {
		it('passes files <= 5 MiB through untouched', async () => {
			const smallJpg = new File([new Uint8Array(1024)], 'small.jpg', { type: 'image/jpeg' });
			const smallPdf = new File([new Uint8Array(1024)], 'small.pdf', {
				type: 'application/pdf'
			});

			const jpgRes = await prepareReceiptFileForUpload(smallJpg);
			expect(jpgRes.compressed).toBe(false);
			expect(jpgRes.file).toBe(smallJpg);
			expect(jpgRes.originalBytes).toBe(1024);

			const pdfRes = await prepareReceiptFileForUpload(smallPdf);
			expect(pdfRes.compressed).toBe(false);
			expect(pdfRes.file).toBe(smallPdf);
		});

		it('rejects oversized PDFs immediately with a 5 MB limit error', async () => {
			const bigPdf = new File([new Uint8Array(MAX_RECEIPT_ATTACHMENT_BYTES + 200_000)], 'doc.pdf', {
				type: 'application/pdf'
			});

			await expect(prepareReceiptFileForUpload(bigPdf)).rejects.toThrow(
				/PDF is 5\.\d MB, which exceeds the 5 MB upload limit/
			);
		});

		it('compresses oversized Pixel .MP.jpg and .png photos into <= 5 MiB JPEG and closes decoded image', async () => {
			const closeMock = vi.fn();
			const decodeImage = vi.fn(async () => ({
				width: 4000,
				height: 3000,
				source: {} as CanvasImageSource,
				close: closeMock
			}));

			let attempt = 0;
			const encodeToJpegBlob = vi.fn(async (_img, w, h, q) => {
				attempt += 1;
				// First 3 attempts (2400px) stay > 5 MiB; 4th attempt (1800px, q=0.78) succeeds
				if (attempt < 4) {
					return new Blob([new Uint8Array(MAX_RECEIPT_ATTACHMENT_BYTES + 100)]);
				}
				expect(w).toBe(1800);
				expect(h).toBe(1350);
				expect(q).toBe(0.78);
				return new Blob([new Uint8Array(900_000)], { type: 'image/jpeg' });
			});

			const bigMotionPhoto = new File(
				[new Uint8Array(MAX_RECEIPT_ATTACHMENT_BYTES + 2_000_000)],
				'PXL_20261218_025338530.MP.jpg',
				{ type: 'image/jpeg' }
			);

			const res = await prepareReceiptFileForUpload(bigMotionPhoto, {
				decodeImage,
				encodeToJpegBlob
			});

			expect(res.compressed).toBe(true);
			expect(res.originalBytes).toBe(bigMotionPhoto.size);
			expect(res.file.name).toBe('PXL_20261218_025338530.MP.jpg');
			expect(res.file.type).toBe('image/jpeg');
			expect(res.file.size).toBe(900_000);
			expect(closeMock).toHaveBeenCalledTimes(1);

			// Also verify .png converts to .jpg
			attempt = 0;
			const bigPng = new File(
				[new Uint8Array(MAX_RECEIPT_ATTACHMENT_BYTES + 500_000)],
				'receipt.png',
				{ type: 'image/png' }
			);
			const pngRes = await prepareReceiptFileForUpload(bigPng, {
				decodeImage,
				encodeToJpegBlob
			});
			expect(pngRes.file.name).toBe('receipt.jpg');
			expect(pngRes.file.type).toBe('image/jpeg');
		});

		it('throws a clear error if all compression passes still exceed 5 MiB', async () => {
			const closeMock = vi.fn();
			const decodeImage = vi.fn(async () => ({
				width: 3000,
				height: 2000,
				source: {} as CanvasImageSource,
				close: closeMock
			}));
			const encodeToJpegBlob = vi.fn(
				async () => new Blob([new Uint8Array(MAX_RECEIPT_ATTACHMENT_BYTES + 50_000)])
			);

			const bigPhoto = new File(
				[new Uint8Array(MAX_RECEIPT_ATTACHMENT_BYTES + 1_000_000)],
				'huge.jpg',
				{ type: 'image/jpeg' }
			);

			await expect(
				prepareReceiptFileForUpload(bigPhoto, { decodeImage, encodeToJpegBlob })
			).rejects.toThrow(/could not be compressed under 5 MB/);
			expect(closeMock).toHaveBeenCalledTimes(1);
			expect(encodeToJpegBlob).toHaveBeenCalledTimes(7);
		});
	});
});

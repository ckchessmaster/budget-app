import type { ReceiptLineItemInput } from '$lib/api/receipts';

export const MAX_RECEIPT_ATTACHMENT_BYTES = 5 * 1024 * 1024;

export type NumericInputValue = string | number | null | undefined;

export interface ReceiptLineItemDraft {
	description: string;
	amount: NumericInputValue;
	quantity?: number;
	suggested_category_id?: string | null;
}

export interface PreparedReceiptFile {
	file: File;
	compressed: boolean;
	originalBytes: number;
}

export interface DecodedImage {
	width: number;
	height: number;
	source: CanvasImageSource;
	close?: () => void;
}

export interface ImageCompressionDeps {
	decodeImage?: (file: File) => Promise<DecodedImage>;
	encodeToJpegBlob?: (
		image: DecodedImage,
		targetWidth: number,
		targetHeight: number,
		quality: number
	) => Promise<Blob | null>;
	maxBytes?: number;
}

const COMPRESSIBLE_IMAGE_MIME_TYPES = new Set([
	'image/jpeg',
	'image/jpg',
	'image/png',
	'image/webp'
]);

const COMPRESSIBLE_IMAGE_EXTENSION_RE = /\.(jpe?g|png|webp)$/i;

const COMPRESSION_PASSES: ReadonlyArray<{ maxEdge: number; qualities: ReadonlyArray<number> }> = [
	{ maxEdge: 2400, qualities: [0.88, 0.78, 0.65] },
	{ maxEdge: 1800, qualities: [0.78, 0.65] },
	{ maxEdge: 1400, qualities: [0.65, 0.55] }
];

/**
 * Normalizes a Svelte 5 `<input type="number">` bound value (`string | number | null | undefined`)
 * into a trimmed decimal string, preserving `0` and treating `null`/`undefined`/non-finite as `''`.
 */
export function normalizeDecimalInput(val: NumericInputValue): string {
	if (val === null || val === undefined) return '';
	if (typeof val === 'number') {
		return Number.isFinite(val) ? String(val) : '';
	}
	return String(val).trim();
}

export function normalizeOptionalDecimalInput(val: NumericInputValue): string | undefined {
	const normalized = normalizeDecimalInput(val);
	return normalized === '' ? undefined : normalized;
}

export function buildValidLineItemInputs(items: ReceiptLineItemDraft[]): ReceiptLineItemInput[] {
	const valid: ReceiptLineItemInput[] = [];
	for (const item of items) {
		const description = String(item.description ?? '').trim();
		const amount = normalizeDecimalInput(item.amount);
		if (!description || !amount) continue;
		valid.push({
			description,
			amount,
			...(item.quantity !== undefined ? { quantity: item.quantity } : {}),
			...(item.suggested_category_id !== undefined
				? { suggested_category_id: item.suggested_category_id }
				: {})
		});
	}
	return valid;
}

export function isCompressibleReceiptImage(file: File): boolean {
	const mime = file.type.toLowerCase().trim();
	if (COMPRESSIBLE_IMAGE_MIME_TYPES.has(mime)) {
		return true;
	}
	return mime === '' && COMPRESSIBLE_IMAGE_EXTENSION_RE.test(file.name);
}

export function formatFileSizeMB(bytes: number): string {
	return (bytes / (1024 * 1024)).toFixed(1);
}

export function buildOversizedFileErrorMessage(file: File): string {
	const sizeLabel = formatFileSizeMB(file.size);
	const isPdf =
		file.type.toLowerCase().trim() === 'application/pdf' || /\.pdf$/i.test(file.name);
	if (isPdf) {
		return `PDF is ${sizeLabel} MB, which exceeds the 5 MB upload limit. Please compress or split the PDF and try again.`;
	}
	return `File is ${sizeLabel} MB, which exceeds the 5 MB upload limit.`;
}

function toJpegFilename(originalName: string): string {
	if (COMPRESSIBLE_IMAGE_EXTENSION_RE.test(originalName)) {
		return originalName.replace(COMPRESSIBLE_IMAGE_EXTENSION_RE, '.jpg');
	}
	return originalName ? `${originalName}.jpg` : 'receipt.jpg';
}

async function defaultDecodeImage(file: File): Promise<DecodedImage> {
	if (typeof createImageBitmap === 'function') {
		const bitmap = await createImageBitmap(file);
		return {
			width: bitmap.width,
			height: bitmap.height,
			source: bitmap,
			close: () => bitmap.close()
		};
	}

	const url = URL.createObjectURL(file);
	try {
		const img = await new Promise<HTMLImageElement>((resolve, reject) => {
			const el = new Image();
			el.onload = () => resolve(el);
			el.onerror = () => reject(new Error('Failed to decode receipt image.'));
			el.src = url;
		});
		return {
			width: img.naturalWidth || img.width,
			height: img.naturalHeight || img.height,
			source: img,
			close: () => URL.revokeObjectURL(url)
		};
	} catch (err) {
		URL.revokeObjectURL(url);
		throw err;
	}
}

async function defaultEncodeToJpegBlob(
	image: DecodedImage,
	targetWidth: number,
	targetHeight: number,
	quality: number
): Promise<Blob | null> {
	const canvas = document.createElement('canvas');
	canvas.width = targetWidth;
	canvas.height = targetHeight;
	const ctx = canvas.getContext('2d');
	if (!ctx) return null;

	// Fill with white before drawing so transparent PNG/WebP receipts do not turn black for OCR.
	ctx.fillStyle = '#ffffff';
	ctx.fillRect(0, 0, targetWidth, targetHeight);
	ctx.drawImage(image.source, 0, 0, targetWidth, targetHeight);

	return new Promise<Blob | null>((resolve) => {
		canvas.toBlob((blob) => resolve(blob), 'image/jpeg', quality);
	});
}

export async function prepareReceiptFileForUpload(
	file: File,
	deps?: ImageCompressionDeps
): Promise<PreparedReceiptFile> {
	const maxBytes = deps?.maxBytes ?? MAX_RECEIPT_ATTACHMENT_BYTES;
	if (file.size <= maxBytes) {
		return { file, compressed: false, originalBytes: file.size };
	}

	if (!isCompressibleReceiptImage(file)) {
		throw new Error(buildOversizedFileErrorMessage(file));
	}

	const decodeImage = deps?.decodeImage ?? defaultDecodeImage;
	const encodeToJpegBlob = deps?.encodeToJpegBlob ?? defaultEncodeToJpegBlob;

	const decoded = await decodeImage(file);
	try {
		if (!decoded.width || !decoded.height) {
			throw new Error('Could not read image dimensions. Please choose a smaller image.');
		}
		const longestEdge = Math.max(decoded.width, decoded.height);

		for (const pass of COMPRESSION_PASSES) {
			const scale = longestEdge > pass.maxEdge ? pass.maxEdge / longestEdge : 1;
			const targetWidth = Math.max(1, Math.round(decoded.width * scale));
			const targetHeight = Math.max(1, Math.round(decoded.height * scale));

			for (const quality of pass.qualities) {
				const blob = await encodeToJpegBlob(decoded, targetWidth, targetHeight, quality);
				if (blob && blob.size <= maxBytes) {
					const optimizedFile = new File([blob], toJpegFilename(file.name), {
						type: 'image/jpeg',
						lastModified: file.lastModified
					});
					return {
						file: optimizedFile,
						compressed: true,
						originalBytes: file.size
					};
				}
			}
		}

		throw new Error(
			`Photo is ${formatFileSizeMB(file.size)} MB and could not be compressed under 5 MB. Please crop or resize it and try again.`
		);
	} finally {
		decoded.close?.();
	}
}

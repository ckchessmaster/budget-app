import { getAppConfig } from '$lib/config';
import { authFetch } from '$lib/api/headers';

export interface ReceiptSettingsDTO {
	enabled: boolean;
	inbound_email_alias: string;
	latest_verification_code: string | null;
	latest_verification_link?: string | null;
	verification_received_at?: string | null;
}

export interface ReceiptLineItemDTO {
	id: string;
	description: string;
	amount: string;
	quantity: number;
	sort_order: number;
	suggested_category_id?: string | null;
	matched_transaction_id?: string | null;
}

export interface ReceiptAttachmentMetaDTO {
	id: string;
	filename: string;
	content_type: string;
	size_bytes: number;
	created_at: string;
}

// A surplus email for the same order (Amazon ships several per order) that is
// reachable from this receipt's Original Email modal. Metadata only: the body is
// fetched separately via fetchReceiptRawContent.
export interface ReceiptCompanionEmailDTO {
	id: string;
	subject?: string | null;
	sender_email: string;
	parse_method?: string | null;
	has_raw_html: boolean;
	has_raw_text: boolean;
	created_at: string;
}

export interface ReceiptDTO {
	id: string;
	workspace_id: string;
	sender_email: string;
	subject?: string | null;
	order_id?: string | null;
	merchant_name: string;
	total_amount: string | null;
	tax_amount?: string | null;
	shipping_amount?: string | null;
	discount_amount?: string | null;
	receipt_date: string | null;
	status:
		| 'UNMATCHED'
		| 'MATCHED_SINGLE'
		| 'MATCHED_MULTI'
		| 'ORPHANED'
		| 'MANUAL'
		| 'HANDLED_SYSTEM'
		| 'DISMISSED';
	source: 'EMAIL' | 'UPLOAD' | 'MANUAL';
	parse_method?: string | null;
	parse_error?: string | null;
	parse_warnings?: string[] | null;
	splits_applied: boolean;
	has_raw_html?: boolean;
	has_raw_text?: boolean;
	line_items: ReceiptLineItemDTO[];
	attachments: ReceiptAttachmentMetaDTO[];
	linked_transaction_ids: string[];
	companion_emails?: ReceiptCompanionEmailDTO[];
	created_at: string;
	updated_at: string;
}

export interface ReceiptRawContentDTO {
	id: string;
	subject: string | null;
	sender_email: string;
	raw_html: string | null;
	raw_text: string | null;
	created_at: string;
}

export interface ReceiptListResponse {
	items: ReceiptDTO[];
	total: number;
	counts: Record<string, number>;
}

export interface ReceiptLineItemInput {
	description: string;
	amount: string;
	quantity?: number;
	suggested_category_id?: string | null;
}

export interface CreateReceiptRequest {
	merchant_name?: string;
	order_id?: string;
	receipt_date?: string;
	total_amount?: string;
	tax_amount?: string;
	shipping_amount?: string;
	discount_amount?: string;
	subject?: string;
	sender_email?: string;
	raw_html?: string;
	raw_text?: string;
	line_items?: ReceiptLineItemInput[];
}

export interface UpdateReceiptRequest {
	merchant_name?: string;
	order_id?: string;
	receipt_date?: string;
	total_amount?: string;
	tax_amount?: string;
	shipping_amount?: string;
	discount_amount?: string;
	line_items?: ReceiptLineItemInput[];
}

export interface SplitAssignmentItem {
	amount: string;
	category_id?: string | null;
	planned_income_id?: string | null;
	user_notes?: string;
}

export interface TransactionSplitAssignment {
	transaction_id: string;
	category_id?: string | null;
	splits?: SplitAssignmentItem[];
}

export interface ConvertReceiptRequest {
	account_id: string;
	merchant_name?: string;
	transaction_date?: string;
	category_id?: string | null;
	user_notes?: string;
	splits?: SplitAssignmentItem[];
}

export interface ConvertReceiptResponse {
	receipt: ReceiptDTO;
	transaction: {
		id: string;
		account_id: string;
		amount: string;
		merchant_raw: string;
		transaction_date: string;
	};
}

async function parseError(res: Response, fallback: string): Promise<string> {
	const body = await res.json().catch(() => ({}));
	if (res.status === 413 || body.error === 'file_too_large') {
		return 'Receipt file exceeds the 5 MB upload limit.';
	}
	return body.error || `${fallback} (${res.status})`;
}

export async function fetchReceiptSettings(): Promise<ReceiptSettingsDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/workspace/receipt-settings`);
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to load receipt settings'));
	}
	return res.json();
}

export async function dismissReceiptVerification(): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/workspace/receipt-settings/dismiss-verification`, {
		method: 'POST',
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to dismiss verification code'));
	}
}

export async function fetchReceipts(params?: {
	status?: string[];
	limit?: number;
	offset?: number;
}): Promise<ReceiptListResponse> {
	const { apiBaseUrl } = getAppConfig();
	const qs = new URLSearchParams();
	if (params?.status?.length) {
		qs.set('status', params.status.join(','));
	}
	if (params?.limit) {
		qs.set('limit', String(params.limit));
	}
	if (params?.offset) {
		qs.set('offset', String(params.offset));
	}
	const query = qs.toString();
	const url = `${apiBaseUrl}/api/v1/receipts${query ? `?${query}` : ''}`;
	const res = await authFetch(url);
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to load receipts'));
	}
	return res.json();
}

export async function fetchReceipt(id: string): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}`);
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to load receipt'));
	}
	return res.json();
}

export async function fetchReceiptRawContent(id: string): Promise<ReceiptRawContentDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}/raw`);
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to load raw receipt content'));
	}
	return res.json();
}

export async function uploadReceiptFile(
	file: File,
	overrides?: { merchant_name?: string; receipt_date?: string; total_amount?: string }
): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const formData = new FormData();
	formData.append('file', file);
	if (overrides?.merchant_name) formData.append('merchant_name', overrides.merchant_name);
	if (overrides?.receipt_date) formData.append('receipt_date', overrides.receipt_date);
	if (overrides?.total_amount) formData.append('total_amount', overrides.total_amount);

	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/upload`, {
		method: 'POST',
		auth: { includeJson: false },
		body: formData
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to upload receipt'));
	}
	return res.json();
}

export async function createReceipt(req: CreateReceiptRequest): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts`, {
		method: 'POST',
		body: JSON.stringify(req)
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to create receipt'));
	}
	return res.json();
}

export async function updateReceipt(id: string, req: UpdateReceiptRequest): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}`, {
		method: 'PATCH',
		body: JSON.stringify(req)
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to update receipt'));
	}
	return res.json();
}

export async function reparseReceipt(id: string): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}/reparse`, {
		method: 'POST',
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to reparse receipt'));
	}
	return res.json();
}

export async function deleteReceiptAttachment(
	receiptId: string,
	attachmentId: string
): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(receiptId)}/attachments/${encodeURIComponent(attachmentId)}`, {
			method: 'DELETE',
		}
	);
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to delete receipt attachment'));
	}
}

export async function fetchReceiptAttachmentBlob(
	receiptId: string,
	attachmentId: string
): Promise<Blob> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(receiptId)}/attachments/${encodeURIComponent(attachmentId)}`,
		{
			auth: { includeJson: false }
		}
	);
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to load receipt attachment'));
	}
	return res.blob();
}

export async function tryMatchReceipt(id: string): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}/match`, {
		method: 'POST',
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to match receipt'));
	}
	return res.json();
}

export async function linkReceipt(id: string, transactionIds: string[]): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}/link`, {
		method: 'POST',
		body: JSON.stringify({ transaction_ids: transactionIds })
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to link receipt'));
	}
	return res.json();
}

export async function unlinkReceipt(id: string): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}/unlink`, {
		method: 'POST'
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to unlink receipt'));
	}
	return res.json();
}

export async function applyReceiptSplits(
	id: string,
	assignments: TransactionSplitAssignment[]
): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}/apply-splits`, {
		method: 'POST',
		body: JSON.stringify({ assignments })
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to apply receipt splits'));
	}
	return res.json();
}

export async function keepReceiptExistingCategories(id: string): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}/keep-existing`, {
			method: 'POST',
		}
	);
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to keep existing categories'));
	}
	return res.json();
}

export async function convertReceiptToManual(
	id: string,
	req: ConvertReceiptRequest
): Promise<ConvertReceiptResponse> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}/convert`, {
		method: 'POST',
		body: JSON.stringify(req)
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to convert receipt to manual transaction'));
	}
	return res.json();
}

export async function dismissReceipt(id: string): Promise<ReceiptDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/receipts/${encodeURIComponent(id)}/dismiss`, {
		method: 'POST',
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to dismiss receipt'));
	}
	return res.json();
}

import { getAppConfig } from '$lib/config';
import { buildAuthHeaders } from '$lib/api/headers';

export interface ReceiptSettingsDTO {
	enabled: boolean;
	inbound_email_alias: string;
	latest_verification_code: string | null;
	verification_received_at?: string | null;
}

async function parseError(res: Response, fallback: string): Promise<string> {
	const body = await res.json().catch(() => ({}));
	return body.error || `${fallback} (${res.status})`;
}

export async function fetchReceiptSettings(): Promise<ReceiptSettingsDTO> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/workspace/receipt-settings`, {
		headers: await buildAuthHeaders()
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to load receipt settings'));
	}
	return res.json();
}

export async function dismissReceiptVerification(): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/workspace/receipt-settings/dismiss-verification`, {
		method: 'POST',
		headers: await buildAuthHeaders()
	});
	if (!res.ok) {
		throw new Error(await parseError(res, 'Failed to dismiss verification code'));
	}
}

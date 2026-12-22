export type PrivacyCardType =
	| 'SINGLE_USE'
	| 'MERCHANT_LOCKED'
	| 'CATEGORY_LOCKED'
	| 'UNLOCKED'
	| 'DIGITAL_WALLET';

export type PrivacyCardState = 'OPEN' | 'PAUSED' | 'CLOSED';
export type PrivacySpendLimitDuration = 'TRANSACTION' | 'FOREVER' | 'MONTHLY' | 'ANNUALLY';

export interface PrivacyStatusResponse {
	connected: boolean;
	is_enabled: boolean;
	show_declined_in_catchup: boolean;
	has_webhook_secret: boolean;
	webhook_url: string;
	clearing_account_id?: string | null;
	last_synced_at?: string | null;
	last_sync_status?: string;
	last_sync_error?: string | null;
}

export interface PrivacyCard {
	id: string;
	workspace_id: string;
	card_token: string;
	last_four: string;
	memo: string;
	hostname: string;
	card_type: PrivacyCardType;
	state: PrivacyCardState;
	spend_limit_cents: number;
	spend_limit_duration: PrivacySpendLimitDuration;
	category_id: string | null;
	category_name?: string | null;
	sync_envelope_limit: boolean;
	auto_pause_when_depleted: boolean;
	paused_by_app: boolean;
	is_spent_single_use?: boolean;
	created_at: string;
	updated_at: string;
}

export interface PrivacyDeclinedNotice {
	id: string;
	privacy_tx_token: string;
	card_token: string;
	card_memo: string;
	card_last_four: string;
	amount_cents: number;
	result: string;
	merchant_descriptor: string;
	merchant_mcc?: string | null;
	transacted_at: string;
}

export interface CreatePrivacyCardPayload {
	type: PrivacyCardType;
	memo: string;
	spend_limit_cents: number;
	spend_limit_duration: PrivacySpendLimitDuration;
	category_id?: string | null;
	sync_envelope_limit: boolean;
	auto_pause_when_depleted: boolean;
}

export interface UpdatePrivacyCardPayload {
	category_id?: string | null;
	clear_category?: boolean;
	sync_envelope_limit?: boolean;
	auto_pause_when_depleted?: boolean;
	state?: PrivacyCardState;
	memo?: string;
	spend_limit_cents?: number;
}

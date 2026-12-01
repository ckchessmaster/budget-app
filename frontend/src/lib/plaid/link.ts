export interface PlaidLinkInstitution {
	institution_id: string;
	name: string;
}

export interface PlaidLinkOnSuccessMetadata {
	institution?: PlaidLinkInstitution | null;
	accounts?: Array<{
		id: string;
		name: string;
		mask?: string | null;
		type: string;
		subtype: string;
	}>;
	link_session_id?: string;
}

export interface PlaidLinkOnExitError {
	error_type?: string;
	error_code?: string;
	error_message?: string;
	display_message?: string | null;
}

export interface PlaidLinkOnExitMetadata {
	institution?: PlaidLinkInstitution | null;
	status?: string;
	link_session_id?: string;
	request_id?: string;
}

export interface PlaidLinkOnEventMetadata {
	link_session_id?: string;
	institution_id?: string;
	institution_name?: string;
	mfa_type?: string;
	error_type?: string;
	error_code?: string;
	error_message?: string;
	exit_status?: string;
	request_id?: string;
	view_name?: string;
}

export interface PlaidLinkOptions {
	token: string;
	onSuccess: (publicToken: string, metadata: PlaidLinkOnSuccessMetadata) => void;
	onExit?: (err: PlaidLinkOnExitError | null, metadata?: PlaidLinkOnExitMetadata) => void;
	onEvent?: (eventName: string, metadata: PlaidLinkOnEventMetadata) => void;
}

export class PlaidLinkExitError extends Error {
	errorType?: string;
	errorCode?: string;
	errorMessage?: string;
	displayMessage?: string | null;
	status?: string;
	linkSessionId?: string;
	requestId?: string;
	institutionId?: string;
	institutionName?: string;

	constructor(err: PlaidLinkOnExitError, metadata?: PlaidLinkOnExitMetadata) {
		super(err.display_message || err.error_message || err.error_code || 'Plaid Link exited with error');
		this.name = 'PlaidLinkExitError';
		this.errorType = err.error_type;
		this.errorCode = err.error_code;
		this.errorMessage = err.error_message;
		this.displayMessage = err.display_message;
		this.status = metadata?.status;
		this.linkSessionId = metadata?.link_session_id;
		this.requestId = metadata?.request_id;
		this.institutionId = metadata?.institution?.institution_id;
		this.institutionName = metadata?.institution?.name;
	}
}

export interface PlaidHandlerInstance {
	open: () => void;
	destroy?: () => void;
}

export interface PlaidFactory {
	create: (opts: PlaidLinkOptions) => PlaidHandlerInstance;
}

declare global {
	interface Window {
		Plaid?: PlaidFactory;
	}
}

const PLAID_LINK_SCRIPT_URL = 'https://cdn.plaid.com/link/v2/stable/link-initialize.js';

let testFactoryOverride: PlaidFactory | null = null;
let loadPromise: Promise<PlaidFactory> | null = null;

export function setPlaidFactoryForTests(factory: PlaidFactory | null): void {
	testFactoryOverride = factory;
}

export async function loadPlaidLink(): Promise<PlaidFactory> {
	if (testFactoryOverride) {
		return testFactoryOverride;
	}
	if (typeof window === 'undefined') {
		throw new Error('Plaid Link is only available in the browser.');
	}
	if (window.Plaid) {
		return window.Plaid;
	}
	if (!loadPromise) {
		loadPromise = new Promise<PlaidFactory>((resolve, reject) => {
			const existing = document.querySelector<HTMLScriptElement>(
				`script[src="${PLAID_LINK_SCRIPT_URL}"]`
			);
			if (existing) {
				existing.addEventListener('load', () => {
					if (window.Plaid) resolve(window.Plaid);
					else reject(new Error('Plaid Link failed to initialize.'));
				});
				existing.addEventListener('error', () =>
					reject(new Error('Failed to load Plaid Link script.'))
				);
				return;
			}
			const script = document.createElement('script');
			script.src = PLAID_LINK_SCRIPT_URL;
			script.async = true;
			script.onload = () => {
				if (window.Plaid) {
					resolve(window.Plaid);
				} else {
					loadPromise = null;
					reject(new Error('Plaid Link failed to initialize.'));
				}
			};
			script.onerror = () => {
				loadPromise = null;
				reject(new Error('Failed to load Plaid Link script.'));
			};
			document.head.appendChild(script);
		});
	}
	return loadPromise;
}

const LOGGED_PLAID_EVENTS = new Set([
	'SELECT_INSTITUTION',
	'SUBMIT_CREDENTIALS',
	'SUBMIT_MFA',
	'HANDOFF',
	'ERROR',
	'EXIT'
]);

export async function openPlaidLinkSession(
	linkToken: string,
	callbacks?: {
		onEvent?: (eventName: string, metadata: PlaidLinkOnEventMetadata) => void;
		onExit?: (err: PlaidLinkOnExitError | null, metadata?: PlaidLinkOnExitMetadata) => void;
	}
): Promise<{
	publicToken: string;
	metadata: PlaidLinkOnSuccessMetadata;
} | null> {
	const plaid = await loadPlaidLink();
	return new Promise((resolve, reject) => {
		let settled = false;
		const handler = plaid.create({
			token: linkToken,
			onEvent: (eventName, metadata) => {
				if (LOGGED_PLAID_EVENTS.has(eventName)) {
					if (metadata?.error_code) {
						console.warn('[Plaid Link event]', eventName, metadata);
					} else {
						console.info('[Plaid Link event]', eventName, metadata);
					}
					callbacks?.onEvent?.(eventName, metadata ?? {});
				}
			},
			onSuccess: (publicToken, metadata) => {
				if (settled) return;
				settled = true;
				handler.destroy?.();
				resolve({ publicToken, metadata });
			},
			onExit: (err, metadata) => {
				if (settled) return;
				settled = true;
				handler.destroy?.();
				if (err) {
					console.error('[Plaid Link onExit error]', { err, metadata });
				} else {
					console.info('[Plaid Link onExit]', { metadata });
				}
				callbacks?.onExit?.(err, metadata);
				if (err) {
					reject(new PlaidLinkExitError(err, metadata));
					return;
				}
				resolve(null);
			}
		});
		handler.open();
	});
}

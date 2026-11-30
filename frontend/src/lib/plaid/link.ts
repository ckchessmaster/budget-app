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

export interface PlaidLinkOptions {
	token: string;
	onSuccess: (publicToken: string, metadata: PlaidLinkOnSuccessMetadata) => void;
	onExit?: (err: PlaidLinkOnExitError | null) => void;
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

export async function openPlaidLinkSession(linkToken: string): Promise<{
	publicToken: string;
	metadata: PlaidLinkOnSuccessMetadata;
} | null> {
	const plaid = await loadPlaidLink();
	return new Promise((resolve, reject) => {
		let settled = false;
		const handler = plaid.create({
			token: linkToken,
			onSuccess: (publicToken, metadata) => {
				if (settled) return;
				settled = true;
				handler.destroy?.();
				resolve({ publicToken, metadata });
			},
			onExit: (err) => {
				if (settled) return;
				settled = true;
				handler.destroy?.();
				if (err) {
					reject(new Error(err.display_message || err.error_message || err.error_code || 'Plaid Link exited with error'));
					return;
				}
				resolve(null);
			}
		});
		handler.open();
	});
}

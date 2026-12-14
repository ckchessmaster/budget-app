import { browser } from '$app/environment';
import { fetchTipsPreferences, updateTipsPreferences } from '$lib/api/tips';
import { getTipsForRoute, type TipDefinition } from '$lib/tips/tips';

export const TIPS_STORAGE_KEY = 'budget_tips_preferences_v1';

interface CachedTipsState {
	disabled: boolean;
	dismissed: string[];
	pendingDismissals?: string[];
}

function uniqueStrings(items: string[]): string[] {
	return Array.from(new Set(items.filter((item) => typeof item === 'string' && item.length > 0)));
}

export class TipsStore {
	disabled = $state(false);
	dismissed = $state<string[]>([]);
	loaded = $state(false);
	loading = $state(false);
	private pendingDismissals: string[] = [];

	constructor() {
		this.hydrateFromStorage();
	}

	private hydrateFromStorage() {
		if (!browser || typeof window === 'undefined' || !window.localStorage) return;
		try {
			const raw = window.localStorage.getItem(TIPS_STORAGE_KEY);
			if (!raw) return;
			const parsed = JSON.parse(raw) as Partial<CachedTipsState>;
			this.disabled = Boolean(parsed.disabled);
			this.dismissed = Array.isArray(parsed.dismissed) ? uniqueStrings(parsed.dismissed) : [];
			this.pendingDismissals = Array.isArray(parsed.pendingDismissals)
				? uniqueStrings(parsed.pendingDismissals)
				: [];
		} catch {
			// Ignore malformed cache
		}
	}

	private persistToStorage() {
		if (!browser || typeof window === 'undefined' || !window.localStorage) return;
		try {
			const payload: CachedTipsState = {
				disabled: this.disabled,
				dismissed: this.dismissed,
				pendingDismissals: this.pendingDismissals
			};
			window.localStorage.setItem(TIPS_STORAGE_KEY, JSON.stringify(payload));
		} catch {
			// Ignore storage quota errors
		}
	}

	private clearStorage() {
		if (!browser || typeof window === 'undefined' || !window.localStorage) return;
		try {
			window.localStorage.removeItem(TIPS_STORAGE_KEY);
		} catch {
			// Ignore storage errors
		}
	}

	async load(): Promise<void> {
		if (this.loading) return;
		this.loading = true;
		try {
			const remote = await fetchTipsPreferences();
			const serverDismissed = uniqueStrings(remote.dismissed);
			const unsynced = this.pendingDismissals.filter((id) => !serverDismissed.includes(id));

			let finalDisabled = remote.disabled;
			let finalDismissed = serverDismissed;

			if (unsynced.length > 0) {
				for (const id of unsynced) {
					try {
						const updated = await updateTipsPreferences({ dismiss_id: id });
						finalDisabled = updated.disabled;
						finalDismissed = uniqueStrings(updated.dismissed);
					} catch {
						// Keep unsynced in pendingDismissals for next sync
					}
				}
			}

			this.pendingDismissals = this.pendingDismissals.filter((id) => !finalDismissed.includes(id));
			this.disabled = finalDisabled;
			this.dismissed = uniqueStrings([...finalDismissed, ...this.pendingDismissals]);
			this.loaded = true;
			this.persistToStorage();
		} catch {
			// Offline or transient error: keep localStorage state
		} finally {
			this.loading = false;
		}
	}

	async dismiss(id: string): Promise<void> {
		const trimmed = id.trim();
		if (!trimmed) return;

		if (!this.dismissed.includes(trimmed)) {
			this.dismissed = [...this.dismissed, trimmed];
		}
		if (!this.pendingDismissals.includes(trimmed)) {
			this.pendingDismissals = [...this.pendingDismissals, trimmed];
		}
		this.persistToStorage();

		try {
			const updated = await updateTipsPreferences({ dismiss_id: trimmed });
			this.disabled = updated.disabled;
			const serverDismissed = uniqueStrings(updated.dismissed);
			this.pendingDismissals = this.pendingDismissals.filter((item) => !serverDismissed.includes(item));
			this.dismissed = uniqueStrings([...serverDismissed, ...this.pendingDismissals]);
			this.loaded = true;
			this.persistToStorage();
		} catch {
			// Offline-safe: kept in dismissed + pendingDismissals
		}
	}

	async setDisabled(disabled: boolean): Promise<void> {
		this.disabled = disabled;
		this.persistToStorage();

		try {
			const updated = await updateTipsPreferences({ disabled });
			this.disabled = updated.disabled;
			this.dismissed = uniqueStrings([...updated.dismissed, ...this.pendingDismissals]);
			this.loaded = true;
			this.persistToStorage();
		} catch {
			// Keep optimistic state
		}
	}

	async reset(): Promise<void> {
		this.disabled = false;
		this.dismissed = [];
		this.pendingDismissals = [];
		this.persistToStorage();

		try {
			const updated = await updateTipsPreferences({ reset: true });
			this.disabled = updated.disabled;
			this.dismissed = uniqueStrings(updated.dismissed);
			this.loaded = true;
			this.persistToStorage();
		} catch {
			// Keep optimistic reset
		}
	}

	resetOnLogout(): void {
		this.disabled = false;
		this.dismissed = [];
		this.pendingDismissals = [];
		this.loaded = false;
		this.loading = false;
		this.clearStorage();
	}

	isDismissed(id: string): boolean {
		return this.dismissed.includes(id);
	}

	activeTipsForRoute(pathname: string, isDemo: boolean): TipDefinition[] {
		if (this.disabled) return [];
		return getTipsForRoute(pathname, isDemo).filter((tip) => !this.dismissed.includes(tip.id));
	}
}

export const tips = new TipsStore();

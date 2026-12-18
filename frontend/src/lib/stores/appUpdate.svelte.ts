import { version as kitVersion } from '$app/environment';
import { SvelteSet } from 'svelte/reactivity';
import { formatAppVersion, getAppVersion } from '$lib/config';
import { SKIP_WAITING_MESSAGE_TYPE } from '$lib/pwa/sw-update';

export const UPDATE_POLL_INTERVAL_MS = 5 * 60 * 1000;
export const MIN_AUTO_CHECK_INTERVAL_MS = 15_000;
export const SKIP_WAITING_FALLBACK_MS = 2_500;
export const VERSION_MANIFEST_PATH = '/version.json';

export interface VersionManifest {
	version: string;
	appVersion: string;
}

type FetchFn = (url: string, init?: RequestInit) => Promise<Response>;
type ReloadFn = () => void;

export interface AppUpdateInitOptions {
	/** Kit build hash of the running bundle; defaults to `$app/environment`'s `version`. */
	currentBuildVersion?: string;
	/** Formatted version of the running app (e.g. `v1.9.1`); defaults to `getAppVersion()`. */
	currentAppVersion?: string;
	pollIntervalMs?: number;
	minCheckIntervalMs?: number;
	fallbackTimeoutMs?: number;
	fetchFn?: FetchFn;
	reloadFn?: ReloadFn;
}

interface UpdateCandidate {
	key: string | null;
	version: string | null;
}

/**
 * Detects new deployments and drives the "New version available" toast.
 *
 * Two channels feed one state machine:
 *  - the Service Worker lifecycle (an updated worker reaching `waiting` while a
 *    controller is active — i.e. a real update, never the first install), and
 *  - a `no-store` fetch of `/version.json`, which also covers environments with
 *    no active Service Worker.
 *
 * Both channels resolve to a single fingerprint key (`build:<hash>` preferred,
 * `app:<version>` otherwise) so dismissing one channel's toast also suppresses
 * the other for the same deployment. The page never reloads on its own: the
 * waiting worker is only told to `skipWaiting()` after the user clicks Reload,
 * and a bounded fallback timer reloads once if `controllerchange` never fires.
 */
class AppUpdateStore {
	private _updateAvailable = $state(false);
	private _availableVersion = $state<string | null>(null);
	private _reloading = $state(false);

	// Reactive so `shouldShow` recomputes when the detected deployment changes…
	private currentUpdateKey = $state<string | null>(null);
	// …and when a key is dismissed or observed.
	private dismissedKeys = new SvelteSet<string>();

	private initialBuildVersion = '';
	private initialAppVersion = 'dev';
	private pollIntervalMs = UPDATE_POLL_INTERVAL_MS;
	private minCheckIntervalMs = MIN_AUTO_CHECK_INTERVAL_MS;
	private fallbackTimeoutMs = SKIP_WAITING_FALLBACK_MS;
	private fetchFn: FetchFn = (url, init) => fetch(url, init);
	private reloadFn: ReloadFn = () => window.location.reload();

	private registration: ServiceWorkerRegistration | null = null;
	private waitingWorker: ServiceWorker | null = null;
	private installingWorker: ServiceWorker | null = null;
	private hasController = false;
	private reloaded = false;
	private userInitiatedReload = false;
	private lastCheckAt = 0;
	private inFlight: Promise<boolean> | null = null;
	private pollTimer: ReturnType<typeof setInterval> | null = null;
	private fallbackTimer: ReturnType<typeof setTimeout> | null = null;

	get updateAvailable(): boolean {
		return this._updateAvailable;
	}

	get availableVersion(): string | null {
		return this._availableVersion;
	}

	get shouldShow(): boolean {
		if (!this._updateAvailable) return false;
		if (this.currentUpdateKey !== null && this.dismissedKeys.has(this.currentUpdateKey)) {
			return false;
		}
		return true;
	}

	get reloading(): boolean {
		return this._reloading;
	}

	init(options: AppUpdateInitOptions = {}): () => void {
		if (typeof window === 'undefined') return () => {};

		this.initialBuildVersion = (
			options.currentBuildVersion ??
			(typeof kitVersion === 'string' ? kitVersion : '')
		).trim();
		this.initialAppVersion = options.currentAppVersion ?? getAppVersion();
		this.pollIntervalMs = options.pollIntervalMs ?? UPDATE_POLL_INTERVAL_MS;
		this.minCheckIntervalMs = options.minCheckIntervalMs ?? MIN_AUTO_CHECK_INTERVAL_MS;
		this.fallbackTimeoutMs = options.fallbackTimeoutMs ?? SKIP_WAITING_FALLBACK_MS;
		if (options.fetchFn) this.fetchFn = options.fetchFn;
		if (options.reloadFn) this.reloadFn = options.reloadFn;

		if (typeof navigator !== 'undefined' && navigator.serviceWorker) {
			this.hasController = Boolean(navigator.serviceWorker.controller);
		}

		const onControllerChange = () => {
			// A controller appearing without a user-initiated reload is the first
			// claim on a first visit: record it and stay put. Only an activation the
			// user asked for (SKIP_WAITING) reloads the page.
			if (!this.hasController) {
				this.hasController = true;
				return;
			}
			if (this.userInitiatedReload && !this.reloaded && navigator.onLine !== false) {
				this.reloaded = true;
				this.reloadFn();
			}
		};

		const onVisibilityChange = () => {
			if (document.visibilityState === 'visible') {
				void this.checkForUpdate({ force: true });
			}
		};
		const onOnline = () => {
			void this.checkForUpdate({ force: true });
		};

		const serviceWorker = typeof navigator !== 'undefined' ? navigator.serviceWorker : undefined;
		serviceWorker?.addEventListener('controllerchange', onControllerChange);
		document.addEventListener('visibilitychange', onVisibilityChange);
		window.addEventListener('online', onOnline);

		this.pollTimer = setInterval(() => {
			void this.checkForUpdate();
		}, this.pollIntervalMs);

		void this.adoptRegistration();

		if (navigator.onLine !== false) {
			void this.checkForUpdate({ force: true });
		}

		return () => {
			serviceWorker?.removeEventListener('controllerchange', onControllerChange);
			document.removeEventListener('visibilitychange', onVisibilityChange);
			window.removeEventListener('online', onOnline);
			if (this.pollTimer !== null) {
				clearInterval(this.pollTimer);
				this.pollTimer = null;
			}
			this.clearFallbackTimer();
			this.inFlight = null;
		};
	}

	/**
	 * Polls both channels. Returns whether an update is currently flagged.
	 * Concurrent calls coalesce; non-forced calls respect `minCheckIntervalMs`.
	 */
	async checkForUpdate(opts: { force?: boolean } = {}): Promise<boolean> {
		if (typeof window === 'undefined') return false;
		if (this._reloading) return false;
		if (typeof navigator !== 'undefined' && navigator.onLine === false) return false;
		if (this.inFlight) return this.inFlight;

		const now = Date.now();
		if (!opts.force && now - this.lastCheckAt < this.minCheckIntervalMs) {
			return this._updateAvailable;
		}
		this.lastCheckAt = now;

		const run = (async () => {
			try {
				this.refreshWorkers();
				if (
					this.registration &&
					!this.registration.waiting &&
					!this.registration.installing &&
					typeof this.registration.update === 'function'
				) {
					void this.registration.update().catch(() => {});
				}
				const manifest = await this.fetchManifest();
				this.noteCandidate(this.detectCandidate(manifest));
				if (this.waitingWorker !== null && this.currentUpdateKey === null) {
					this.currentUpdateKey = this.fallbackKey();
					this._updateAvailable = true;
				}
				return this._updateAvailable;
			} finally {
				this.inFlight = null;
			}
		})();
		this.inFlight = run;
		return run;
	}

	/**
	 * Hides the toast for the currently detected deployment. A later deploy with a
	 * different fingerprint re-triggers it; the same deployment never resurrects.
	 */
	dismiss(): void {
		if (this.currentUpdateKey !== null) {
			this.dismissedKeys.add(this.currentUpdateKey);
		}
	}

	/**
	 * User clicked Reload. Activates a waiting (or freshly installed) Service
	 * Worker via SKIP_WAITING and reloads once `controllerchange` fires; falls
	 * back to a plain reload if activation does not complete in time, or when no
	 * Service Worker is active at all.
	 */
	async applyUpdate(): Promise<void> {
		if (this._reloading) return;
		this.userInitiatedReload = true;
		this.refreshWorkers();
		this._reloading = true;

		const waiting = this.waitingWorker ?? this.registration?.waiting ?? null;
		const installing = this.installingWorker ?? this.registration?.installing ?? null;

		if (waiting !== null) {
			this.armFallbackTimer();
			this.postMessageSkipWaiting(waiting);
			return;
		}
		if (installing !== null) {
			this.armFallbackTimer();
			this.watchInstallingWorker(installing);
			return;
		}
		// No Service Worker (private mode, first visit, or manifest-only deploy).
		this.reloadFn();
	}

	resetForTest(): void {
		this._updateAvailable = false;
		this._availableVersion = null;
		this._reloading = false;
		this.currentUpdateKey = null;
		this.dismissedKeys.clear();
		this.registration = null;
		this.waitingWorker = null;
		this.installingWorker = null;
		this.hasController = false;
		this.reloaded = false;
		this.userInitiatedReload = false;
		this.lastCheckAt = 0;
		this.inFlight = null;
		if (this.pollTimer !== null) {
			clearInterval(this.pollTimer);
			this.pollTimer = null;
		}
		this.clearFallbackTimer();
	}

	// --- internals -----------------------------------------------------------

	private async adoptRegistration(): Promise<void> {
		const serviceWorker = typeof navigator !== 'undefined' ? navigator.serviceWorker : undefined;
		if (!serviceWorker) return;
		let reg: ServiceWorkerRegistration | undefined;
		try {
			reg = await serviceWorker.getRegistration();
		} catch {
			return;
		}
		if (!reg) return;
		this.registration = reg;
		reg.addEventListener('updatefound', this.onUpdateFound);
		this.refreshWorkers();
		// A `waiting` worker with an active controller is a completed update that
		// predates this page load; announce it without waiting for the next poll.
		if (reg.waiting && serviceWorker.controller) {
			this.waitingWorker = reg.waiting;
			await this.announceUpdateFromSw();
		}
	}

	private onUpdateFound = (): void => {
		const reg = this.registration;
		if (!reg) return;
		this.refreshWorkers();
		const newWorker = reg.installing;
		if (!newWorker) return;
		newWorker.addEventListener('statechange', () => {
			this.refreshWorkers();
			// `installed` without a controller is the first install, not an update.
			if (newWorker.state === 'installed' && navigator.serviceWorker?.controller && reg.waiting) {
				this.waitingWorker = reg.waiting;
				void this.announceUpdateFromSw();
			}
		});
	};

	private refreshWorkers(): void {
		if (!this.registration) return;
		// Sync both slots in both directions: a worker that activated (or was
		// replaced) must not linger as a stale `waiting`/`installing` reference.
		this.waitingWorker = this.registration.waiting ?? null;
		this.installingWorker = this.registration.installing ?? null;
	}

	private async announceUpdateFromSw(): Promise<void> {
		const manifest = await this.fetchManifest();
		this.noteCandidate(this.detectCandidate(manifest));
		if (this.waitingWorker !== null && this.currentUpdateKey === null) {
			this.currentUpdateKey = this.fallbackKey();
			this._updateAvailable = true;
		}
	}

	private async fetchManifest(): Promise<VersionManifest | null> {
		try {
			const res = await this.fetchFn(VERSION_MANIFEST_PATH, { cache: 'no-store' });
			if (!res || res.ok !== true) return null;
			const data: unknown = await res.json();
			if (!data || typeof data !== 'object') return null;
			const record = data as Record<string, unknown>;
			return {
				version: typeof record.version === 'string' ? record.version : '',
				appVersion: typeof record.appVersion === 'string' ? record.appVersion : ''
			};
		} catch {
			// 404s, HTML fallbacks, offline, and malformed payloads all mean
			// "no manifest information" — never an error the user sees.
			return null;
		}
	}

	private detectCandidate(manifest: VersionManifest | null): UpdateCandidate {
		const remoteBuild = (manifest?.version ?? '').trim();
		const remoteAppRaw = (manifest?.appVersion ?? '').trim();
		const remoteApp =
			remoteAppRaw !== '' && remoteAppRaw !== 'dev' ? formatAppVersion(remoteAppRaw) : null;

		const buildChanged = remoteBuild !== '' && remoteBuild !== this.initialBuildVersion;
		const appChanged = remoteApp !== null && remoteApp !== this.initialAppVersion;

		if (buildChanged) {
			return { key: `build:${remoteBuild}`, version: appChanged ? remoteApp : null };
		}
		if (appChanged) {
			return { key: `app:${remoteApp}`, version: remoteApp };
		}
		return { key: null, version: null };
	}

	private noteCandidate(candidate: UpdateCandidate): void {
		if (candidate.key === null) return;
		if (this.dismissedKeys.has(candidate.key)) return;
		this.currentUpdateKey = candidate.key;
		this._availableVersion = candidate.version;
		this._updateAvailable = true;
	}

	private fallbackKey(): string {
		return `build:${this.initialBuildVersion || this.initialAppVersion}`;
	}

	private postMessageSkipWaiting(worker: ServiceWorker): void {
		try {
			worker.postMessage({ type: SKIP_WAITING_MESSAGE_TYPE });
		} catch {
			// postMessage failed (worker died mid-flight); the fallback timer
			// reloads the page anyway.
		}
	}

	private watchInstallingWorker(worker: ServiceWorker): void {
		const onStateChange = () => {
			if (worker.state !== 'installed') return;
			worker.removeEventListener('statechange', onStateChange);
			this.postMessageSkipWaiting(worker);
		};
		worker.addEventListener('statechange', onStateChange);
	}

	private armFallbackTimer(): void {
		this.clearFallbackTimer();
		this.fallbackTimer = setTimeout(() => {
			this.fallbackTimer = null;
			if (!this.reloaded && navigator.onLine !== false) {
				this.reloaded = true;
				this.reloadFn();
			}
		}, this.fallbackTimeoutMs);
	}

	private clearFallbackTimer(): void {
		if (this.fallbackTimer !== null) {
			clearTimeout(this.fallbackTimer);
			this.fallbackTimer = null;
		}
	}
}

export const appUpdate = new AppUpdateStore();
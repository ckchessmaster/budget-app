import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { appUpdate, VERSION_MANIFEST_PATH, type AppUpdateInitOptions } from './appUpdate.svelte';
import { SKIP_WAITING_MESSAGE_TYPE } from '$lib/pwa/sw-update';

const RUNNING_BUILD = 'running-build-1';
const RUNNING_APP = 'v1.9.1';

class MockServiceWorker extends EventTarget {
	state = 'activated';
	posted: Array<unknown> = [];

	postMessage(data: unknown): void {
		this.posted.push(data);
	}

	setMockState(state: string): void {
		this.state = state;
		this.dispatchEvent(new Event('statechange'));
	}
}

class MockRegistration extends EventTarget {
	waiting: MockServiceWorker | null = null;
	installing: MockServiceWorker | null = null;
	update = vi.fn().mockResolvedValue(undefined);
}

interface SwHarness {
	reg: MockRegistration;
	sw: EventTarget & { controller: MockServiceWorker | null };
}

function installSwHarness(controller: MockServiceWorker | null): SwHarness {
	const reg = new MockRegistration();
	const sw = new EventTarget() as EventTarget & {
		controller: MockServiceWorker | null;
		getRegistration: () => Promise<MockRegistration>;
	};
	sw.controller = controller;
	sw.getRegistration = async () => reg;
	Object.defineProperty(navigator, 'serviceWorker', {
		configurable: true,
		value: sw
	});
	return { reg, sw };
}

function manifestResponse(body: unknown, ok = true): Response {
	return {
		ok,
		json: async () => body
	} as Response;
}

function makeFetch(manifest: unknown | null, ok = true) {
	return vi.fn().mockImplementation(async () => {
		if (manifest === null) throw new Error('network down');
		if (!ok) return manifestResponse(null, false);
		return manifestResponse(manifest);
	});
}

function baseInit(overrides: Partial<AppUpdateInitOptions> = {}): AppUpdateInitOptions {
	return {
		currentBuildVersion: RUNNING_BUILD,
		currentAppVersion: RUNNING_APP,
		pollIntervalMs: 60_000,
		minCheckIntervalMs: 15_000,
		fallbackTimeoutMs: 2_500,
		fetchFn: makeFetch({ version: RUNNING_BUILD, appVersion: '1.9.1' }),
		reloadFn: vi.fn(),
		...overrides
	};
}

async function flush(): Promise<void> {
	await vi.advanceTimersByTimeAsync(0);
	await Promise.resolve();
}

let cleanup: (() => void) | null = null;

beforeEach(() => {
	vi.useFakeTimers();
	appUpdate.resetForTest();
	cleanup = null;
	Object.defineProperty(document, 'visibilityState', {
		configurable: true,
		value: 'visible'
	});
	Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

afterEach(() => {
	cleanup?.();
	cleanup = null;
	appUpdate.resetForTest();
	vi.useRealTimers();
	vi.restoreAllMocks();
	// jsdom has no serviceWorker; drop the mock so later files are unaffected.
	delete (navigator as unknown as Record<string, unknown>).serviceWorker;
});

describe('appUpdate store — Service Worker channel', () => {
	it('announces an update when a waiting worker already exists with an active controller', async () => {
		const { reg } = installSwHarness(new MockServiceWorker());
		const waiting = new MockServiceWorker();
		reg.waiting = waiting;

		cleanup = appUpdate.init(baseInit({ fetchFn: makeFetch({ version: 'new-build', appVersion: '1.10.0' }) }));
		await flush();

		expect(appUpdate.updateAvailable).toBe(true);
		expect(appUpdate.shouldShow).toBe(true);
		expect(appUpdate.availableVersion).toBe('v1.10.0');

		await appUpdate.applyUpdate();
		expect(waiting.posted).toEqual([{ type: SKIP_WAITING_MESSAGE_TYPE }]);
		expect(appUpdate.reloading).toBe(true);
	});

	it('announces when updatefound transitions to installed while a controller is active', async () => {
		const { reg } = installSwHarness(new MockServiceWorker());
		const installing = new MockServiceWorker();
		installing.state = 'installing';
		reg.installing = installing;

		cleanup = appUpdate.init(baseInit());
		await flush();
		expect(appUpdate.shouldShow).toBe(false);

		reg.dispatchEvent(new Event('updatefound'));
		await flush();
		const waiting = new MockServiceWorker();
		reg.installing = null;
		reg.waiting = waiting;
		installing.setMockState('installed');
		await flush();

		expect(appUpdate.updateAvailable).toBe(true);
		expect(appUpdate.shouldShow).toBe(true);
	});

	it('does not announce or reload on a first visit (no controller), but does for a later deploy', async () => {
		const { reg, sw } = installSwHarness(null);
		const reloadFn = vi.fn();

		cleanup = appUpdate.init(baseInit({ reloadFn }));
		await flush();

		// First install: updatefound -> installed with no controller at all.
		const installing = new MockServiceWorker();
		installing.state = 'installing';
		reg.installing = installing;
		reg.dispatchEvent(new Event('updatefound'));
		await flush();
		const fresh = new MockServiceWorker();
		reg.installing = null;
		reg.waiting = fresh;
		installing.setMockState('installed');
		await flush();
		expect(appUpdate.shouldShow).toBe(false);

		// The browser claims the first worker: record it, do not reload.
		sw.controller = fresh;
		reg.waiting = null;
		sw.dispatchEvent(new Event('controllerchange'));
		await flush();
		expect(reloadFn).not.toHaveBeenCalled();

		// A later deploy in the same long-lived tab prompts and reloads cleanly.
		const installing2 = new MockServiceWorker();
		installing2.state = 'installing';
		reg.installing = installing2;
		reg.dispatchEvent(new Event('updatefound'));
		await flush();
		const waiting = new MockServiceWorker();
		reg.installing = null;
		reg.waiting = waiting;
		installing2.setMockState('installed');
		await flush();

		expect(appUpdate.shouldShow).toBe(true);
		await appUpdate.applyUpdate();
		expect(waiting.posted).toEqual([{ type: SKIP_WAITING_MESSAGE_TYPE }]);
		sw.dispatchEvent(new Event('controllerchange'));
		expect(reloadFn).toHaveBeenCalledTimes(1);
	});

	it('reloads exactly once via SKIP_WAITING + controllerchange', async () => {
		const { reg, sw } = installSwHarness(new MockServiceWorker());
		const waiting = new MockServiceWorker();
		reg.waiting = waiting;
		const reloadFn = vi.fn();

		cleanup = appUpdate.init(baseInit({ reloadFn }));
		await flush();
		await appUpdate.applyUpdate();
		expect(waiting.posted).toEqual([{ type: SKIP_WAITING_MESSAGE_TYPE }]);
		expect(reloadFn).not.toHaveBeenCalled();

		sw.dispatchEvent(new Event('controllerchange'));
		sw.dispatchEvent(new Event('controllerchange'));
		expect(reloadFn).toHaveBeenCalledTimes(1);
	});

	it('falls back to a plain reload when controllerchange never fires', async () => {
		const { reg } = installSwHarness(new MockServiceWorker());
		const waiting = new MockServiceWorker();
		reg.waiting = waiting;
		const reloadFn = vi.fn();

		cleanup = appUpdate.init(baseInit({ reloadFn, fallbackTimeoutMs: 2_500 }));
		await flush();
		await appUpdate.applyUpdate();
		expect(waiting.posted).toHaveLength(1);
		expect(reloadFn).not.toHaveBeenCalled();

		await vi.advanceTimersByTimeAsync(2_500);
		expect(reloadFn).toHaveBeenCalledTimes(1);

		// The fallback must not double-fire.
		await vi.advanceTimersByTimeAsync(5_000);
		expect(reloadFn).toHaveBeenCalledTimes(1);
	});

	it('waits for an installing worker to reach installed before sending SKIP_WAITING', async () => {
		const { reg, sw } = installSwHarness(new MockServiceWorker());
		const installing = new MockServiceWorker();
		installing.state = 'installing';
		reg.installing = installing;
		const reloadFn = vi.fn();

		cleanup = appUpdate.init(baseInit({ reloadFn }));
		await flush();
		await appUpdate.applyUpdate();
		expect(installing.posted).toHaveLength(0);
		expect(reloadFn).not.toHaveBeenCalled();

		const waiting = new MockServiceWorker();
		reg.installing = null;
		reg.waiting = waiting;
		installing.setMockState('installed');
		await flush();
		expect(installing.posted).toEqual([{ type: SKIP_WAITING_MESSAGE_TYPE }]);

		sw.dispatchEvent(new Event('controllerchange'));
		expect(reloadFn).toHaveBeenCalledTimes(1);
	});

	it('reloads directly when no Service Worker is active (manifest-only deploy)', async () => {
		const reloadFn = vi.fn();
		cleanup = appUpdate.init(baseInit({ reloadFn, fetchFn: makeFetch({ version: 'new-build', appVersion: '1.10.0' }) }));
		await flush();

		expect(appUpdate.shouldShow).toBe(true);
		await appUpdate.applyUpdate();
		expect(reloadFn).toHaveBeenCalledTimes(1);
	});
});

describe('appUpdate store — version manifest channel', () => {
	it('flags an update when the remote build id differs', async () => {
		cleanup = appUpdate.init(
			baseInit({ fetchFn: makeFetch({ version: 'brand-new-build', appVersion: '1.9.1' }) })
		);
		await flush();

		expect(appUpdate.shouldShow).toBe(true);
		expect(appUpdate.availableVersion).toBeNull();
	});

	it('flags an update when only the app version differs and formats the label', async () => {
		cleanup = appUpdate.init(
			baseInit({ fetchFn: makeFetch({ version: RUNNING_BUILD, appVersion: '1.10.0' }) })
		);
		await flush();

		expect(appUpdate.shouldShow).toBe(true);
		expect(appUpdate.availableVersion).toBe('v1.10.0');
	});

	it('stays quiet when the manifest matches the running version', async () => {
		cleanup = appUpdate.init(
			baseInit({ fetchFn: makeFetch({ version: RUNNING_BUILD, appVersion: '1.9.1' }) })
		);
		await flush();
		expect(appUpdate.shouldShow).toBe(false);
		expect(appUpdate.updateAvailable).toBe(false);
	});

	it('suppresses dev manifests and tolerates 404, malformed, and offline responses', async () => {
		cleanup = appUpdate.init(baseInit({ fetchFn: makeFetch({ version: '', appVersion: 'dev' }) }));
		await flush();
		expect(appUpdate.shouldShow).toBe(false);
		appUpdate.resetForTest();
		cleanup?.();

		cleanup = appUpdate.init(baseInit({ fetchFn: makeFetch(null, false) }));
		await flush();
		expect(appUpdate.shouldShow).toBe(false);
		cleanup?.();

		cleanup = appUpdate.init(baseInit({ fetchFn: makeFetch(null) }));
		await flush();
		expect(appUpdate.shouldShow).toBe(false);
		cleanup?.();

		cleanup = appUpdate.init(baseInit({ fetchFn: makeFetch('<html>404</html>') }));
		await flush();
		expect(appUpdate.shouldShow).toBe(false);
	});

	it('requests the manifest with no-store from the canonical path', async () => {
		const fetchFn = makeFetch({ version: RUNNING_BUILD, appVersion: '1.9.1' });
		cleanup = appUpdate.init(baseInit({ fetchFn }));
		await flush();

		expect(fetchFn).toHaveBeenCalled();
		const [url, init] = fetchFn.mock.calls[0] as [string, RequestInit | undefined];
		expect(url).toBe(VERSION_MANIFEST_PATH);
		expect(init?.cache).toBe('no-store');
	});
});

describe('appUpdate store — polling and triggers', () => {
	it('polls on the interval while visible and online', async () => {
		const fetchFn = makeFetch({ version: RUNNING_BUILD, appVersion: '1.9.1' });
		cleanup = appUpdate.init(baseInit({ fetchFn, pollIntervalMs: 60_000 }));
		await flush();
		const callsAfterInit = fetchFn.mock.calls.length;
		expect(callsAfterInit).toBeGreaterThan(0);

		await vi.advanceTimersByTimeAsync(60_000);
		expect(fetchFn.mock.calls.length).toBeGreaterThan(callsAfterInit);
	});

	it('skips polling while offline', async () => {
		Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
		const fetchFn = makeFetch({ version: 'new-build', appVersion: '1.10.0' });
		cleanup = appUpdate.init(baseInit({ fetchFn, pollIntervalMs: 60_000 }));
		await flush();
		expect(fetchFn).not.toHaveBeenCalled();
		expect(appUpdate.shouldShow).toBe(false);
	});

	it('rechecks on visibilitychange and online, and dedupes non-forced calls within the cooldown', async () => {
		const fetchFn = makeFetch({ version: RUNNING_BUILD, appVersion: '1.9.1' });
		cleanup = appUpdate.init(baseInit({ fetchFn, minCheckIntervalMs: 15_000 }));
		await flush();
		const callsAfterInit = fetchFn.mock.calls.length;

		Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' });
		document.dispatchEvent(new Event('visibilitychange'));
		await flush();
		expect(fetchFn.mock.calls.length).toBe(callsAfterInit); // hidden: no check

		Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
		document.dispatchEvent(new Event('visibilitychange'));
		await flush();
		expect(fetchFn.mock.calls.length).toBe(callsAfterInit + 1); // visible: forced check

		Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
		window.dispatchEvent(new Event('offline'));
		Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
		window.dispatchEvent(new Event('online'));
		await flush();
		expect(fetchFn.mock.calls.length).toBe(callsAfterInit + 2);

		// A non-forced check inside the cooldown window does not refetch.
		const before = fetchFn.mock.calls.length;
		await appUpdate.checkForUpdate();
		expect(fetchFn.mock.calls.length).toBe(before);
	});

	it('coalesces concurrent checks into a single fetch', async () => {
		const fetchFn = makeFetch({ version: RUNNING_BUILD, appVersion: '1.9.1' });
		cleanup = appUpdate.init(baseInit({ fetchFn }));
		await flush();
		const before = fetchFn.mock.calls.length;

		const [a, b] = await Promise.all([
			appUpdate.checkForUpdate({ force: true }),
			appUpdate.checkForUpdate({ force: true })
		]);
		expect(a).toBe(false);
		expect(b).toBe(false);
		expect(fetchFn.mock.calls.length).toBe(before + 1);
	});

	it('detaches every listener and timer on cleanup', async () => {
		const fetchFn = makeFetch({ version: RUNNING_BUILD, appVersion: '1.9.1' });
		const stop = appUpdate.init(baseInit({ fetchFn, pollIntervalMs: 60_000 }));
		await flush();
		stop();

		const before = fetchFn.mock.calls.length;
		document.dispatchEvent(new Event('visibilitychange'));
		window.dispatchEvent(new Event('online'));
		await vi.advanceTimersByTimeAsync(120_000);
		expect(fetchFn.mock.calls.length).toBe(before);
	});
});

describe('appUpdate store — dismissal', () => {
	it('hides the dismissed deployment, stays hidden on rechecks, and returns for a newer one', async () => {
		let manifest: { version: string; appVersion: string } = {
			version: 'build-2',
			appVersion: '1.10.0'
		};
		const fetchFn = vi.fn().mockImplementation(async () => manifestResponse(manifest));
		cleanup = appUpdate.init(baseInit({ fetchFn }));
		await flush();

		expect(appUpdate.shouldShow).toBe(true);
		appUpdate.dismiss();
		expect(appUpdate.shouldShow).toBe(false);

		// Rechecks of the same deployment (rolling-update flapping) stay hidden.
		await appUpdate.checkForUpdate({ force: true });
		expect(appUpdate.shouldShow).toBe(false);

		// A newer deployment re-triggers the toast.
		manifest = { version: 'build-3', appVersion: '1.10.1' };
		await appUpdate.checkForUpdate({ force: true });
		expect(appUpdate.shouldShow).toBe(true);
		expect(appUpdate.availableVersion).toBe('v1.10.1');
	});

	it('keeps a late-arriving waiting worker hidden when its build was already dismissed', async () => {
		const { reg } = installSwHarness(new MockServiceWorker());
		const fetchFn = makeFetch({ version: 'build-2', appVersion: '1.10.0' });
		cleanup = appUpdate.init(baseInit({ fetchFn }));
		await flush();
		expect(appUpdate.shouldShow).toBe(true);
		appUpdate.dismiss();
		expect(appUpdate.shouldShow).toBe(false);

		// The SW channel catches up later for the same build: must not resurrect.
		await swUpdateCycle(reg, 'build-2');
		expect(appUpdate.shouldShow).toBe(false);

		// A genuinely newer waiting worker still announces.
		fetchFn.mockImplementation(async () =>
			manifestResponse({ version: 'build-4', appVersion: '1.11.0' })
		);
		await swUpdateCycle(reg, 'build-4');
		expect(appUpdate.shouldShow).toBe(true);
		expect(appUpdate.availableVersion).toBe('v1.11.0');
	});
});

/** Drives one full updatefound -> installed transition on the mock registration. */
async function swUpdateCycle(reg: MockRegistration, _build: string): Promise<void> {
	const installing = new MockServiceWorker();
	installing.state = 'installing';
	reg.installing = installing;
	reg.dispatchEvent(new Event('updatefound'));
	await flush();
	const waiting = new MockServiceWorker();
	reg.installing = null;
	reg.waiting = waiting;
	installing.setMockState('installed');
	await flush();
}
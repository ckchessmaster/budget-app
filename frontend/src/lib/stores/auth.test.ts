import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('$app/environment', () => ({ browser: true }));

// Importing the store constructs the `auth` singleton, whose constructor reaches
// getUserManager() to wire events. vi.mock factories are hoisted above the imports, so the
// fakes have to be created in a hoisted block as well or that first call reads them from
// their temporal dead zone.
const {
	mockGetUser,
	mockSigninSilent,
	mockSigninCallback,
	mockSigninSilentCallback,
	mockRemoveUser,
	mockSigninRedirect,
	mockEvents
} = vi.hoisted(() => ({
	mockGetUser: vi.fn(),
	mockSigninSilent: vi.fn(),
	mockSigninCallback: vi.fn(),
	mockSigninSilentCallback: vi.fn(),
	mockRemoveUser: vi.fn(),
	mockSigninRedirect: vi.fn(),
	mockEvents: {
		addUserLoaded: vi.fn(),
		addAccessTokenExpired: vi.fn(),
		addAccessTokenExpiring: vi.fn(),
		addSilentRenewError: vi.fn()
	}
}));

vi.mock('$lib/auth/oidc', () => ({
	getUserManager: () => ({
		getUser: mockGetUser,
		signinSilent: mockSigninSilent,
		signinCallback: mockSigninCallback,
		signinSilentCallback: mockSigninSilentCallback,
		removeUser: mockRemoveUser,
		signinRedirect: mockSigninRedirect,
		events: mockEvents
	})
}));

import { AuthStore, RENEW_SKEW_MS } from './auth.svelte';

const LIVE_TOKEN = 'header.live.sig';
const RENEWED_TOKEN = 'header.renewed.sig';

function session(token: string, secondsUntilExpiry: number) {
	return {
		access_token: token,
		id_token: '',
		token_type: 'Bearer',
		scope: 'openid profile email',
		expires_at: Math.floor(Date.now() / 1000) + secondsUntilExpiry,
		expired: secondsUntilExpiry <= 0,
		profile: { sub: 'user-1', email: 'dev@example.com' }
	};
}

const createdStores: AuthStore[] = [];

async function readyStore() {
	const store = new AuthStore();
	createdStores.push(store);
	await store.ready();
	return store;
}

beforeEach(() => {
	vi.clearAllMocks();
});

afterEach(() => {
	while (createdStores.length > 0) {
		createdStores.pop()?.dispose();
	}
});

describe('AuthStore.getValidToken', () => {
	it('returns a live bearer without renewing', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 3600));

		const store = await readyStore();
		await expect(store.getValidToken()).resolves.toBe(LIVE_TOKEN);

		expect(mockSigninSilent).not.toHaveBeenCalled();
		expect(store.isAuthenticated).toBe(true);
		expect(store.sessionExpired).toBe(false);
	});

	it('renews instead of replaying an expired bearer', async () => {
		// This is the reported regression, and it needs the clock to move: the store has to
		// be holding a bearer that is still valid when adopted and dead by the time it is
		// read back. Returning it is what produced the wall of invalid_token responses
		// after a tab sat idle, because this client gets no refresh token.
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 3600));
		mockSigninSilent.mockResolvedValue(session(RENEWED_TOKEN, 3600));

		const store = await readyStore();
		await expect(store.getValidToken()).resolves.toBe(LIVE_TOKEN);

		// Fake only the clock: the renewal path awaits real promise resolutions.
		vi.useFakeTimers({ toFake: ['Date'] });
		try {
			vi.advanceTimersByTime(3600 * 1000 + RENEW_SKEW_MS);
			// The store still holds the dead bearer, and so does the session manager.
			mockGetUser.mockResolvedValue(session(LIVE_TOKEN, -1));

			await expect(store.getValidToken()).resolves.toBe(RENEWED_TOKEN);
			expect(store.token).toBe(RENEWED_TOKEN);
			expect(store.sessionExpired).toBe(false);
		} finally {
			vi.useRealTimers();
		}

		expect(mockSigninSilent).toHaveBeenCalledWith({ prompt: 'none' });
	});

	it('drops the session when silent renewal fails', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, -1));
		mockSigninSilent.mockRejectedValue(new Error('state mismatch'));

		const store = await readyStore();

		await expect(store.getValidToken()).resolves.toBeNull();
		expect(store.isAuthenticated).toBe(false);
		expect(store.token).toBeNull();
		expect(store.sessionExpired).toBe(true);
	});

	it('never reports a signed-out visitor as having an expired session', async () => {
		mockGetUser.mockResolvedValue(null);

		const store = await readyStore();

		await expect(store.getValidToken()).resolves.toBeNull();
		expect(store.sessionExpired).toBe(false);
		expect(mockSigninSilent).not.toHaveBeenCalled();
	});

	it('renews ahead of a token that is about to lapse', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 20));
		mockSigninSilent.mockResolvedValue(session(RENEWED_TOKEN, 3600));

		const store = await readyStore();

		await expect(store.getValidToken()).resolves.toBe(RENEWED_TOKEN);
		expect(mockSigninSilent).toHaveBeenCalledTimes(1);
	});

	it('falls back to the id token when the access token is not a JWT', async () => {
		mockGetUser.mockResolvedValue({
			...session('opaque-access-token', 3600),
			id_token: 'header.idtoken.sig'
		});

		const store = await readyStore();
		await expect(store.getValidToken()).resolves.toBe('header.idtoken.sig');
	});
});

describe('AuthStore session lifecycle', () => {
	it('clears state on logout', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 3600));

		const store = await readyStore();
		await store.logout();

		expect(mockRemoveUser).toHaveBeenCalled();
		expect(store.isAuthenticated).toBe(false);
		expect(store.token).toBeNull();
		expect(store.sessionExpired).toBe(false);
	});

	it('attempts silent renewal when accessTokenExpired fires and stays signed in if renewal succeeds', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 3600));
		mockSigninSilent.mockResolvedValue(session(RENEWED_TOKEN, 3600));
		const store = await readyStore();

		const expiredHandler = mockEvents.addAccessTokenExpired.mock.calls[0]?.[0];
		expect(expiredHandler).toBeTypeOf('function');
		expiredHandler();

		await vi.waitFor(() => {
			expect(store.token).toBe(RENEWED_TOKEN);
		});
		expect(store.isAuthenticated).toBe(true);
		expect(store.sessionExpired).toBe(false);
		expect(mockSigninSilent).toHaveBeenCalledWith({ prompt: 'none' });
	});

	it('flags an expired session when accessTokenExpired fires and silent renewal fails', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 3600));
		mockSigninSilent.mockRejectedValue(new Error('login_required'));
		const store = await readyStore();

		const expiredHandler = mockEvents.addAccessTokenExpired.mock.calls[0]?.[0];
		expect(expiredHandler).toBeTypeOf('function');
		expiredHandler();

		await vi.waitFor(() => {
			expect(store.sessionExpired).toBe(true);
		});
		expect(store.isAuthenticated).toBe(false);
		expect(store.token).toBeNull();
	});

	it('does not wire the same listeners twice for one store', async () => {
		mockGetUser.mockResolvedValue(null);
		await readyStore();

		expect(mockEvents.addUserLoaded).toHaveBeenCalledTimes(1);
		expect(mockEvents.addAccessTokenExpired).toHaveBeenCalledTimes(1);
		expect(mockEvents.addSilentRenewError).toHaveBeenCalledTimes(1);
	});

	it('finishes a silent callback through the silent path only', async () => {
		mockGetUser.mockResolvedValue(null);
		mockSigninSilentCallback.mockResolvedValue(undefined);

		const store = await readyStore();
		await store.handleSilentCallback();

		expect(mockSigninSilentCallback).toHaveBeenCalled();
		expect(mockSigninCallback).not.toHaveBeenCalled();
	});

	it('adopts an interactive callback that lands on the silent route', async () => {
		mockGetUser.mockResolvedValue(null);
		mockSigninSilentCallback.mockRejectedValue(new Error('not a silent response'));
		mockSigninCallback.mockResolvedValue(session(RENEWED_TOKEN, 3600));

		const store = await readyStore();
		await store.handleSilentCallback();

		expect(store.isAuthenticated).toBe(true);
		expect(store.token).toBe(RENEWED_TOKEN);
	});

	it('coalesces concurrent getValidToken renewals into a single signinSilent call', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 20));
		let resolveRenew!: (value: ReturnType<typeof session>) => void;
		mockSigninSilent.mockImplementation(
			() =>
				new Promise((resolve) => {
					resolveRenew = resolve;
				})
		);

		const store = await readyStore();
		const first = store.getValidToken();
		const second = store.getValidToken();

		await vi.waitFor(() => {
			expect(mockSigninSilent).toHaveBeenCalledTimes(1);
		});
		resolveRenew(session(RENEWED_TOKEN, 3600));

		await expect(Promise.all([first, second])).resolves.toEqual([RENEWED_TOKEN, RENEWED_TOKEN]);
		expect(store.token).toBe(RENEWED_TOKEN);
	});

	it('updates store state when the token manager emits userLoaded', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, -1));
		mockSigninSilent.mockRejectedValue(new Error('failed'));

		const store = await readyStore();
		await expect(store.getValidToken()).resolves.toBeNull();
		expect(store.sessionExpired).toBe(true);

		const loadedHandler = mockEvents.addUserLoaded.mock.calls[0]?.[0];
		expect(loadedHandler).toBeTypeOf('function');
		loadedHandler(session(RENEWED_TOKEN, 3600));

		expect(store.isAuthenticated).toBe(true);
		expect(store.token).toBe(RENEWED_TOKEN);
		expect(store.sessionExpired).toBe(false);
	});

	it('skips loading session and wiring events on the silent-callback route', async () => {
		window.history.pushState({}, '', '/auth/silent-callback');
		try {
			const store = new AuthStore();
			await store.ready();

			expect(mockGetUser).not.toHaveBeenCalled();
			expect(mockEvents.addUserLoaded).not.toHaveBeenCalled();
			expect(mockEvents.addAccessTokenExpired).not.toHaveBeenCalled();
			expect(mockEvents.addSilentRenewError).not.toHaveBeenCalled();
		} finally {
			window.history.pushState({}, '', '/');
		}
	});

	it('renews an expired stored session on boot when online', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, -1));
		mockSigninSilent.mockResolvedValue(session(RENEWED_TOKEN, 3600));

		const store = await readyStore();

		expect(mockSigninSilent).toHaveBeenCalledWith({ prompt: 'none' });
		expect(store.isAuthenticated).toBe(true);
		expect(store.token).toBe(RENEWED_TOKEN);
		expect(store.hasCachedSession).toBe(true);
		expect(store.sessionExpired).toBe(false);
	});

	it('allows offline access with a cached session without calling signinSilent and restores when back online', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, -1));
		mockSigninSilent.mockResolvedValue(session(RENEWED_TOKEN, 3600));

		const onLineSpy = vi.spyOn(window.navigator, 'onLine', 'get').mockReturnValue(false);
		try {
			const store = await readyStore();

			expect(mockSigninSilent).not.toHaveBeenCalled();
			expect(store.isAuthenticated).toBe(false);
			expect(store.hasCachedSession).toBe(true);
			expect(store.cachedUser?.email).toBe('dev@example.com');
			expect(store.canAccessOffline).toBe(true);
			expect(store.sessionExpired).toBe(true);

			onLineSpy.mockReturnValue(true);
			const restored = await store.tryRestoreSession();
			expect(restored).toBe(true);
			expect(store.isAuthenticated).toBe(true);
			expect(store.token).toBe(RENEWED_TOKEN);
			expect(store.sessionExpired).toBe(false);
		} finally {
			onLineSpy.mockRestore();
		}
	});

	it('clears cached session metadata on explicit logout', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 3600));

		const store = await readyStore();
		expect(store.hasCachedSession).toBe(true);

		await store.logout();
		expect(store.hasCachedSession).toBe(false);
		expect(store.cachedUser).toBeNull();
		expect(store.canAccessOffline).toBe(false);
	});

	it('derives isPlatformAdmin from groups and updates from /api/v1/auth/me', async () => {
		const fetchMock = vi.fn().mockResolvedValue({
			ok: true,
			status: 200,
			json: async () => ({ is_platform_admin: true, is_active: true })
		});
		vi.stubGlobal('fetch', fetchMock);
		try {
			const adminSession = {
				...session(LIVE_TOKEN, 3600),
				profile: { sub: 'admin-1', email: 'admin@dev.local', groups: ['budget-admins'] }
			};
			mockGetUser.mockResolvedValue(adminSession);

			const store = await readyStore();
			await store.ensureServerIdentity();
			expect(store.isPlatformAdmin).toBe(true);
			expect(store.accountDisabled).toBe(false);

			fetchMock.mockResolvedValueOnce({
				ok: false,
				status: 403,
				json: async () => ({ error: 'account_disabled' })
			});
			await store.refreshServerIdentity();
			expect(store.accountDisabled).toBe(true);
			expect(store.isPlatformAdmin).toBe(false);
		} finally {
			vi.unstubAllGlobals();
		}
	});

	it('does not re-fetch /api/v1/auth/me when a background renewal adopts the same user', async () => {
		const fetchMock = vi.fn().mockResolvedValue({
			ok: true,
			status: 200,
			json: async () => ({ is_platform_admin: false, is_active: true })
		});
		vi.stubGlobal('fetch', fetchMock);
		try {
			mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 3600));
			const store = await readyStore();
			await vi.waitFor(() => {
				expect(fetchMock).toHaveBeenCalledTimes(1);
			});

			const loadedHandler = mockEvents.addUserLoaded.mock.calls[0]?.[0];
			expect(loadedHandler).toBeTypeOf('function');
			loadedHandler(session(RENEWED_TOKEN, 3600));

			await Promise.resolve();
			expect(fetchMock).toHaveBeenCalledTimes(1);
			expect(store.token).toBe(RENEWED_TOKEN);
		} finally {
			vi.unstubAllGlobals();
		}
	});

	it('renews a near-expiry or expired session when the tab becomes visible', async () => {
		mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 3600));
		mockSigninSilent.mockResolvedValue(session(RENEWED_TOKEN, 3600));

		const store = await readyStore();
		expect(store.token).toBe(LIVE_TOKEN);

		vi.useFakeTimers({ toFake: ['Date'] });
		try {
			vi.advanceTimersByTime(3600 * 1000 - 10_000);
			mockGetUser.mockResolvedValue(session(LIVE_TOKEN, 10));

			Object.defineProperty(document, 'visibilityState', {
				configurable: true,
				get: () => 'visible'
			});
			document.dispatchEvent(new Event('visibilitychange'));

			await vi.waitFor(() => {
				expect(store.token).toBe(RENEWED_TOKEN);
			});
			expect(mockSigninSilent).toHaveBeenCalledTimes(1);
		} finally {
			vi.useRealTimers();
		}
	});

	it('skips signinSilent when another tab already renewed under the cross-tab lock', async () => {
		const lockRequestMock = vi.fn(async (_name: string, fn: () => Promise<unknown>) => fn());
		Object.defineProperty(navigator, 'locks', {
			configurable: true,
			value: { request: lockRequestMock }
		});
		try {
			mockGetUser
				.mockResolvedValueOnce(session(LIVE_TOKEN, 20))
				.mockResolvedValueOnce(session(LIVE_TOKEN, 20))
				.mockResolvedValueOnce(session(RENEWED_TOKEN, 3600));

			const store = await readyStore();
			await expect(store.getValidToken()).resolves.toBe(RENEWED_TOKEN);
			expect(lockRequestMock).toHaveBeenCalledWith('budget-app-oidc-renew', expect.any(Function));
			expect(mockSigninSilent).not.toHaveBeenCalled();
		} finally {
			Object.defineProperty(navigator, 'locks', {
				configurable: true,
				value: undefined
			});
		}
	});
});

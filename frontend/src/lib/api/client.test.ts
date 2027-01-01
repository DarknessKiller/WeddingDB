import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

const gotoMock = vi.hoisted(() => vi.fn());
vi.mock('$app/navigation', () => ({ goto: gotoMock }));

function memoryStorage() {
	const map = new Map<string, string>();
	return {
		getItem: (k: string) => map.get(k) ?? null,
		setItem: (k: string, v: string) => void map.set(k, String(v)),
		removeItem: (k: string) => void map.delete(k),
		clear: () => map.clear(),
		get length() { return map.size; },
		key: (i: number) => [...map.keys()][i] ?? null,
	};
}

function res(body: unknown, status = 200): Response {
	return { ok: status >= 200 && status < 300, status, json: async () => body } as Response;
}

const REFRESH_OK = { accessToken: 'new-access', refreshToken: 'refresh-2', role: 'admin', name: 'A' };

let fetchMock: ReturnType<typeof vi.fn>;
let location: { href: string; pathname?: string };

beforeEach(async () => {
	vi.resetModules();
	gotoMock.mockClear();
	Object.defineProperty(globalThis, 'localStorage', { value: memoryStorage(), configurable: true });
	localStorage.setItem('weddingdb_access_token', 'old-access');
	localStorage.setItem('weddingdb_refresh_token', 'refresh-1');
	location = { href: '' };
	Object.defineProperty(globalThis, 'window', { value: { location, addEventListener: () => {} }, configurable: true });
	fetchMock = vi.fn();
	Object.defineProperty(globalThis, 'fetch', { value: fetchMock, configurable: true });
	const { setAuth } = await import('#lib/stores/index.ts');
	setAuth('old-access', 'refresh-1', 'admin', 'A');
});

afterEach(() => {
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	delete (globalThis as any).window;
	delete (globalThis as any).localStorage;
});

describe('apiFetch refresh recovery', () => {
	it('retries the request with the rotated token after a successful refresh', async () => {
		fetchMock
			.mockResolvedValueOnce(res({}, 401))
			.mockResolvedValueOnce(res(REFRESH_OK))
			.mockResolvedValueOnce(res({ data: [] }));

		const { apiFetch } = await import('./client');
		const result = await apiFetch('/api/guests');

		expect(result.status).toBe(200);
		expect(fetchMock).toHaveBeenCalledTimes(3);
		expect(fetchMock.mock.calls[1][0]).toContain('/api/auth/refresh');
		expect((fetchMock.mock.calls[2][1].headers as Record<string, string>).Authorization).toBe('Bearer new-access');
		expect(location.href).toBe('');
	});

	it('sends the replaced access token on the refresh so the server can blacklist it', async () => {
		fetchMock
			.mockResolvedValueOnce(res({}, 401))
			.mockResolvedValueOnce(res(REFRESH_OK))
			.mockResolvedValueOnce(res({ data: [] }));

		const { apiFetch } = await import('./client');
		await apiFetch('/api/guests');

		expect(fetchMock.mock.calls[1][0]).toContain('/api/auth/refresh');
		expect((fetchMock.mock.calls[1][1].headers as Record<string, string>).Authorization).toBe('Bearer old-access');
	});

	it('retries after a forced-change refresh when already on the change-password page', async () => {
		location.pathname = '/change-password';
		fetchMock
			.mockResolvedValueOnce(res({}, 401))
			.mockResolvedValueOnce(res({ ...REFRESH_OK, forcePasswordChange: true }))
			.mockResolvedValueOnce(res({}, 200));

		const { apiFetch } = await import('./client');
		const result = await apiFetch('/api/auth/change-password', { method: 'POST', body: '{}' });

		expect(result.status).toBe(200);
		expect((fetchMock.mock.calls[2][1].headers as Record<string, string>).Authorization).toBe('Bearer new-access');
		expect(gotoMock).not.toHaveBeenCalled();
	});

	it('refreshes nothing when the access token already rotated while the request was in flight', async () => {
		const { setAuth, getAuth } = await import('#lib/stores/index.ts');
		const { apiFetch } = await import('./client');
		fetchMock.mockImplementationOnce(async () => {
			// Another request finished its refresh after ours was sent with old-access.
			setAuth('new-access', 'refresh-2', 'admin', 'A');
			return res({}, 401);
		}).mockResolvedValueOnce(res({ data: [] }));

		const result = await apiFetch('/api/guests');

		expect(result.status).toBe(200);
		expect(fetchMock).toHaveBeenCalledTimes(2);
		// A second refresh would present refresh-2 too early and get it revoked.
		expect(fetchMock.mock.calls.some((c) => String(c[0]).includes('/api/auth/refresh'))).toBe(false);
		expect((fetchMock.mock.calls[1][1].headers as Record<string, string>).Authorization).toBe('Bearer new-access');
		expect(getAuth().refreshToken).toBe('refresh-2');
	});

	it('refreshes when the retry with the current token is rejected as well', async () => {
		const { setAuth } = await import('#lib/stores/index.ts');
		const { apiFetch } = await import('./client');
		fetchMock
			.mockImplementationOnce(async () => {
				// Another request refreshed while ours was in flight, then its token died too.
				setAuth('new-access', 'refresh-2', 'admin', 'A');
				return res({}, 401);
			})
			.mockResolvedValueOnce(res({}, 401))
			.mockResolvedValueOnce(res(REFRESH_OK))
			.mockResolvedValueOnce(res({ data: [] }));

		const result = await apiFetch('/api/guests');

		expect(result.status).toBe(200);
		expect(fetchMock).toHaveBeenCalledTimes(4);
		expect(fetchMock.mock.calls[2][0]).toContain('/api/auth/refresh');
		expect((fetchMock.mock.calls[3][1].headers as Record<string, string>).Authorization).toBe('Bearer new-access');
	});

	it('uploadFile retries with the current token instead of refreshing a stale 401', async () => {
		const { setAuth } = await import('#lib/stores/index.ts');
		const { uploadFile } = await import('./client');
		fetchMock.mockImplementationOnce(async () => {
			setAuth('new-access', 'refresh-2', 'admin', 'A');
			return res({}, 401);
		}).mockResolvedValueOnce(res({ url: '/uploads/a.jpg', filename: 'a.jpg' }));

		await uploadFile(new File(['x'], 'a.jpg'));

		expect(fetchMock).toHaveBeenCalledTimes(2);
		expect(fetchMock.mock.calls.some((c) => String(c[0]).includes('/api/auth/refresh'))).toBe(false);
		expect((fetchMock.mock.calls[1][1].headers as Record<string, string>).Authorization).toBe('Bearer new-access');
	});

	it('sends a forced-change refresh elsewhere to the change-password page without retrying', async () => {
		location.pathname = '/1/guests';
		fetchMock.mockResolvedValueOnce(res({}, 401)).mockResolvedValueOnce(res({ ...REFRESH_OK, forcePasswordChange: true }));

		const { apiFetch } = await import('./client');
		const result = await apiFetch('/api/guests');

		expect(result.status).toBe(401);
		expect(gotoMock).toHaveBeenCalledWith('/change-password?forced=1');
	});

	it('retries a DELETE without a JSON content type', async () => {
		fetchMock
			.mockResolvedValueOnce(res({}, 401))
			.mockResolvedValueOnce(res(REFRESH_OK))
			.mockResolvedValueOnce(res({}, 204));

		const { apiFetch } = await import('./client');
		await apiFetch('/api/guests/1', { method: 'DELETE' });

		expect(fetchMock.mock.calls[2][1].headers).not.toHaveProperty('Content-Type');
	});

	it('keeps the session and throws a network error when the refresh cannot reach the server', async () => {
		fetchMock.mockResolvedValueOnce(res({}, 401)).mockRejectedValueOnce(new TypeError('Failed to fetch'));

		const { apiFetch, isNetworkError } = await import('./client');
		const { getAuth } = await import('#lib/stores/index.ts');
		// A network error, not the stale 401, so guest callers queue the edit.
		const err = await apiFetch('/api/guests').catch((e) => e);

		expect(isNetworkError(err)).toBe(true);
		expect(location.href).toBe('');
		expect(getAuth()).toMatchObject({ accessToken: 'old-access', refreshToken: 'refresh-1' });
		expect(localStorage.getItem('weddingdb_refresh_token')).toBeNull();
	});

	it('keeps the session and reports a network error when refresh is temporarily unavailable', async () => {
		fetchMock.mockResolvedValueOnce(res({}, 401)).mockResolvedValueOnce(res({ title: 'unavailable' }, 503));

		const { apiFetch, isNetworkError } = await import('./client');
		const { getAuth } = await import('#lib/stores/index.ts');
		// A network error, not the stale 401: the edit is queued and the session kept for a retry.
		const err = await apiFetch('/api/guests').catch((e) => e);

		expect(isNetworkError(err)).toBe(true);
		expect(location.href).toBe('');
		expect(getAuth()).toMatchObject({ accessToken: 'old-access', refreshToken: 'refresh-1' });
	});

	it('classifies fetch failures as network errors and 4xx as real errors', async () => {
		const { isNetworkError } = await import('./client');
		expect(isNetworkError(new TypeError('Failed to fetch'))).toBe(true);
		expect(isNetworkError(new TypeError('Load failed'))).toBe(true);
		expect(isNetworkError(new Error('Failed to list guests: 403'))).toBe(false);
		expect(isNetworkError(new Error('Failed to list guests: 500'))).toBe(false);
		// A stalled request cut by the timeout must queue like a dropped one.
		expect(isNetworkError(new DOMException('timed out', 'TimeoutError'))).toBe(true);
	});

	it('does not call a rejection from a received response a network error while offline', async () => {
		vi.stubGlobal('navigator', { onLine: false });
		const { isNetworkError } = await import('./client');
		// guests.ts builds these from a real 4xx body: the server answered, so the edit
		// must fail visibly instead of being queued as offline.
		expect(isNetworkError(new Error('Seat 3 is taken'))).toBe(false);
		expect(isNetworkError(new Error('Failed to list guests: 403'))).toBe(false);
		// A failed request still queues.
		expect(isNetworkError(new TypeError('Failed to fetch'))).toBe(true);
		expect(isNetworkError(new DOMException('timed out', 'TimeoutError'))).toBe(true);
	});

	it('seeds the guest cache only on a network failure the caller allowed', async () => {
		const { useCachedFallback } = await import('./client');
		const timeout = new DOMException('timed out', 'TimeoutError');
		expect(useCachedFallback(true, timeout)).toBe(true);
		expect(useCachedFallback(false, timeout)).toBe(false);
		// A 4xx is not offline: another session's cached guests must not show.
		expect(useCachedFallback(true, new Error('Failed to list guests: 403'))).toBe(false);
	});

	it('passes a timeout signal so a stalled request rejects', async () => {
		fetchMock.mockResolvedValueOnce(res({ data: [] }));

		const { apiFetch } = await import('./client');
		await apiFetch('/api/guests');

		expect(fetchMock.mock.calls[0][1].signal).toBeInstanceOf(AbortSignal);
	});

	it('refreshIfNeeded still resolves false on a network failure', async () => {
		fetchMock.mockRejectedValueOnce(new TypeError('Failed to fetch'));

		const { refreshIfNeeded } = await import('./client');
		await expect(refreshIfNeeded()).resolves.toBe(false);
	});

	it('clears the session when the server rejects the refresh token', async () => {
		fetchMock
			.mockResolvedValueOnce(res({}, 401))
			.mockResolvedValueOnce(res({ title: 'invalid refresh token' }, 401));

		localStorage.setItem('offline_cache_w1', '[{"email":"a@b.c","angbaoAmount":88}]');
		localStorage.setItem('kiosk_cache_w1', '[{"name":"Alice"}]');
		localStorage.setItem('kiosk_layout_w1', '{"tables":[]}');

		const { apiFetch, isNetworkError } = await import('./client');
		const { getAuth } = await import('#lib/stores/index.ts');
		// A dead refresh token is not a network failure: the stale 401 comes back as-is.
		const settled = await apiFetch('/api/guests').then((r) => r, (e) => e);

		expect(settled.status).toBe(401);
		expect(isNetworkError(settled)).toBe(false);
		expect(location.href).toBe('/login');
		expect(localStorage.getItem('offline_cache_w1')).toBeNull();
		expect(localStorage.getItem('kiosk_cache_w1')).toBeNull();
		expect(localStorage.getItem('kiosk_layout_w1')).toBeNull();
		expect(getAuth().accessToken).toBeNull();
		expect(localStorage.getItem('weddingdb_refresh_token')).toBeNull();
	});
});

// The login picker's tokens are in-memory: it hands its own token accessors and
// handlers to the same refresh implementation the session uses.
describe('createRefresher (shared refresh path)', () => {
	it('folds overlapping refreshes into one request and refreshes with the stored tokens next time', async () => {
		fetchMock
			.mockResolvedValueOnce(res(REFRESH_OK))
			.mockResolvedValueOnce(res({ ...REFRESH_OK, accessToken: 'third-access', refreshToken: 'refresh-3' }));
		const { createRefresher } = await import('./client');
		let tokens = { accessToken: 'old-access', refreshToken: 'refresh-1' };
		const refreshed = vi.fn((d: { accessToken: string; refreshToken: string }) => {
			tokens = { accessToken: d.accessToken, refreshToken: d.refreshToken };
			return true;
		});
		const refresh = createRefresher({ tokens: () => tokens, refreshed, rejected: vi.fn() });

		const [a, b] = await Promise.all([refresh(), refresh()]);

		expect([a, b]).toEqual([true, true]);
		expect(fetchMock).toHaveBeenCalledTimes(1);
		expect(fetchMock.mock.calls[0][0]).toBe('/api/auth/refresh');
		expect((fetchMock.mock.calls[0][1].headers as Record<string, string>).Authorization).toBe('Bearer old-access');
		expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({ refreshToken: 'refresh-1' });
		expect(refreshed).toHaveBeenCalledOnce();

		// The replaced pair is what the next refresh presents, whichever store holds it.
		await refresh();
		expect((fetchMock.mock.calls[1][1].headers as Record<string, string>).Authorization).toBe('Bearer new-access');
		expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toEqual({ refreshToken: 'refresh-2' });
	});

	it('calls rejected and resolves false on a dead refresh token', async () => {
		fetchMock.mockResolvedValueOnce(res({ title: 'invalid refresh token' }, 401));
		const { createRefresher } = await import('./client');
		const rejected = vi.fn();
		const refresh = createRefresher({
			tokens: () => ({ accessToken: 'old-access', refreshToken: 'refresh-1' }),
			refreshed: vi.fn(() => true),
			rejected
		});

		await expect(refresh()).resolves.toBe(false);
		expect(rejected).toHaveBeenCalledOnce();
	});

	it('keeps the session by throwing a network error on 503 and on fetch failure', async () => {
		const { createRefresher, isNetworkError } = await import('./client');
		const rejected = vi.fn();
		const refresh = createRefresher({
			tokens: () => ({ accessToken: 'old-access', refreshToken: 'refresh-1' }),
			refreshed: vi.fn(() => true),
			rejected
		});

		fetchMock.mockResolvedValueOnce(res({ title: 'unavailable' }, 503));
		expect(isNetworkError(await refresh().catch((e) => e))).toBe(true);
		fetchMock.mockRejectedValueOnce(new TypeError('Load failed'));
		expect(isNetworkError(await refresh().catch((e) => e))).toBe(true);
		expect(rejected).not.toHaveBeenCalled();
	});

	it('lets the refreshed handler stop the retry, as the forced-password redirect does', async () => {
		fetchMock.mockResolvedValueOnce(res({ ...REFRESH_OK, forcePasswordChange: true }));
		const { createRefresher } = await import('./client');
		const refresh = createRefresher({
			tokens: () => ({ accessToken: 'old-access', refreshToken: 'refresh-1' }),
			refreshed: (d) => !d.forcePasswordChange,
			rejected: vi.fn()
		});

		await expect(refresh()).resolves.toBe(false);
	});

	it('resolves false without a refresh token and does not call the server', async () => {
		const { createRefresher } = await import('./client');
		const refreshed = vi.fn(() => true);
		const refresh = createRefresher({
			tokens: () => ({ accessToken: 'old-access', refreshToken: null }),
			refreshed,
			rejected: vi.fn()
		});

		await expect(refresh()).resolves.toBe(false);
		expect(fetchMock).not.toHaveBeenCalled();
		expect(refreshed).not.toHaveBeenCalled();
	});
});

// Safari < 17.4 has no AbortSignal.any: the cap must still fire there.
describe('withTimeout without AbortSignal.any', () => {
	it('aborts after ms with a TimeoutError the cache fallback accepts', async () => {
		vi.useFakeTimers();
		const any = AbortSignal.any;
		(AbortSignal as any).any = undefined;
		try {
			const { withTimeout, isNetworkError } = await import('./client');
			const caller = new AbortController();
			const signal = withTimeout(50, caller.signal);

			await vi.advanceTimersByTimeAsync(60);
			expect(signal.aborted).toBe(true);
			expect((signal.reason as DOMException).name).toBe('TimeoutError');
			expect(isNetworkError(signal.reason)).toBe(true);
		} finally {
			(AbortSignal as any).any = any;
			vi.useRealTimers();
		}
	});

	it('forwards the caller abort soon, and an already-aborted signal at once', async () => {
		const any = AbortSignal.any;
		(AbortSignal as any).any = undefined;
		try {
			const { withTimeout } = await import('./client');
			const caller = new AbortController();
			const signal = withTimeout(60_000, caller.signal);
			caller.abort();
			expect(signal.aborted).toBe(true);

			const done = new AbortController();
			done.abort();
			expect(withTimeout(60_000, done.signal).aborted).toBe(true);
		} finally {
			(AbortSignal as any).any = any;
		}
	});
});

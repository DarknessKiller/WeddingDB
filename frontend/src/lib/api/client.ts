import { goto } from '$app/navigation';
import { getAuth, setAuth, clearAuth } from '#lib/stores/index.ts';
import { setWeddingId } from '#lib/stores/weddingId.ts';
import { clearGuestStores, clearGuestCaches } from '#lib/stores/guestEvents.ts';

const BASE = '';

// A stalled connection (wifi up, no upstream) never rejects on its own; cap it so
// the edit falls back to the offline queue instead of spinning for minutes.
const REQUEST_TIMEOUT_MS = 10_000;

// withTimeout caps a request at ms, still honouring the caller's abort signal.
export function withTimeout(ms: number, signal?: AbortSignal): AbortSignal {
	if (!signal) return AbortSignal.timeout(ms);
	if (typeof AbortSignal.any === 'function') return AbortSignal.any([signal, AbortSignal.timeout(ms)]);
	// No AbortSignal.any (Safari < 17.4): combine both by hand. Dropping the cap
	// instead would let one stalled fetch hang a poll forever.
	const ctrl = new AbortController();
	let timer: ReturnType<typeof setTimeout>;
	const onAbort = () => {
		clearTimeout(timer);
		signal.removeEventListener('abort', onAbort);
		ctrl.abort(signal.reason);
	};
	timer = setTimeout(() => {
		signal.removeEventListener('abort', onAbort);
		ctrl.abort(new DOMException('timeout', 'TimeoutError'));
	}, ms);
	if (signal.aborted) onAbort();
	else signal.addEventListener('abort', onAbort, { once: true });
	return ctrl.signal;
}

// Chrome/Firefox say "Failed to fetch"/"NetworkError"; Safari says "Load failed".
// A failed request is a fallback-to-cache case; a 4xx is not.
export function isNetworkError(e: unknown): boolean {
	const name = (e as { name?: string } | null)?.name;
	// Only fetch itself throws these; nothing builds one from a response.
	if (name === 'TimeoutError' || name === 'AbortError') return true;
	if (e instanceof TypeError && /failed to fetch|networkerror|load failed/i.test((e as Error).message || '')) return true;
	// `navigator.onLine` is a hint, not proof. A plain Error carries the server's own
	// text because guests.ts built it from a received Response, so a stale offline
	// flag must not turn that rejection into a queued edit.
	if (e instanceof Error && name === 'Error') return false;
	return typeof navigator !== 'undefined' && navigator.onLine === false;
}

// The guest cache may seed the list only on a network failure, and only on the first load:
// a resync that fell back to it would replace the live list with the last seed and undo later check-ins.
export function useCachedFallback(allowCache: boolean, error: unknown): boolean {
	return allowCache && isNetworkError(error);
}

export interface RefreshData {
	accessToken: string;
	refreshToken: string;
	role?: string;
	name?: string;
	forcePasswordChange?: boolean;
}

export interface RefresherHooks {
	/** The tokens the refresh replaces. The login picker passes its in-memory ones. */
	tokens(): { accessToken: string | null; refreshToken: string | null };
	/** Store the rotated tokens; false stops the caller (a forced-change redirect). */
	refreshed(data: RefreshData): boolean;
	/** The server rejected the refresh token (401): the session is over. */
	rejected(): void;
}

/**
 * One refresh implementation, shared by the session and the pre-auth login picker
 * (CODING_STANDARDS.md, "Auth and token revocation"): one in-flight refresh per
 * refresher, and the replaced access token rides along so the server blacklists
 * the jti it replaces. Only 401 means the refresh token is dead; 503, other
 * errors and network failures throw a network error so the session stays.
 */
export function createRefresher(hooks: RefresherHooks): () => Promise<boolean> {
	let inFlight: Promise<boolean> | null = null;
	const run = async (): Promise<boolean> => {
		const { refreshToken, accessToken } = hooks.tokens();
		if (!refreshToken) return false;
		const refreshRes = await fetch(`${BASE}/api/auth/refresh`, {
			method: 'POST',
			headers: {
				'Content-Type': 'application/json',
				...(accessToken ? { Authorization: `Bearer ${accessToken}` } : {})
			},
			body: JSON.stringify({ refreshToken }),
			signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS)
		});
		if (refreshRes.ok) return hooks.refreshed(await refreshRes.json() as RefreshData);
		if (refreshRes.status !== 401) throw new TypeError('Failed to fetch: refresh temporarily unavailable');
		hooks.rejected();
		return false;
	};
	return () => {
		if (!inFlight) inFlight = run().finally(() => { inFlight = null; });
		return inFlight;
	};
}

/** Shared refresh. Rejects with the network error when the server is unreachable. */
const refreshShared = createRefresher({
	tokens: () => {
		const { accessToken, refreshToken } = getAuth();
		return { accessToken, refreshToken };
	},
	refreshed: (data) => {
		setAuth(data.accessToken, data.refreshToken, data.role ?? getAuth().role ?? '', data.name ?? getAuth().name ?? '');
		if (data.forcePasswordChange) {
			// The change-password page is where the forced user must be: let its request resend.
			if (typeof window !== 'undefined' && window.location.pathname === '/change-password') return true;
			// goto, not location.href: keep the SvelteKit router in charge of the redirect.
			void goto('/change-password?forced=1');
			return false;
		}
		return true;
	},
	rejected: () => {
		clearAuth();
		setWeddingId('');
		// A revoked session must not leave the guest cache (emails, notes, angbao)
		// on the device for the next account.
		clearGuestStores();
		clearGuestCaches();
		if (typeof window !== 'undefined') window.location.href = '/login';
	}
});

/** The one refresh path. True when a new access token is in place. */
export async function refreshIfNeeded(): Promise<boolean> {
	return refreshShared().catch((e) => {
		if (isNetworkError(e)) return false;
		throw e;
	});
}

export async function apiFetch(path: string, opts: RequestInit = {}): Promise<Response> {
	const { accessToken } = getAuth();
	const isDelete = opts.method === 'DELETE';
	const send = (token: string | null | undefined) => fetch(`${BASE}${path}`, {
		...opts,
		signal: opts.signal ?? AbortSignal.timeout(REQUEST_TIMEOUT_MS),
		headers: {
			...(!isDelete ? { 'Content-Type': 'application/json' } : {}),
			...opts.headers,
			...(token ? { Authorization: `Bearer ${token}` } : {})
		}
	});
	let res = await send(accessToken);
	if (res.status !== 401) return res;
	// Another request already refreshed while this one was in flight: the 401 is for
	// the token it replaced. Retry with the current one instead of rotating again,
	// which blacklists the access token every other request is using now.
	const { accessToken: now } = getAuth();
	if (now && now !== accessToken) {
		res = await send(now);
		if (res.status !== 401) return res;
	}
	// Unreachable refresh throws the network error, so callers queue the edit.
	const refreshed = await refreshShared();
	if (refreshed) res = await send(getAuth().accessToken);
	return res;
}

// A 5 MiB file on slow venue Wi-Fi needs longer than a JSON call.
const UPLOAD_TIMEOUT_MS = 60_000;

export async function uploadFile(file: File): Promise<{ url: string; filename: string }> {
	const { accessToken } = getAuth();
	const formData = new FormData();
	formData.append('file', file);
	const send = (token: string | null | undefined) => fetch('/api/upload', {
		method: 'POST',
		signal: AbortSignal.timeout(UPLOAD_TIMEOUT_MS),
		headers: {
			...(token ? { Authorization: `Bearer ${token}` } : {})
		},
		body: formData
	});
	let res = await send(accessToken);

	if (res.status === 401) {
		// Same stale-401 rule as apiFetch: someone else already rotated the token.
		const { accessToken: now } = getAuth();
		if (now && now !== accessToken) res = await send(now);
		// That token was rejected too: refresh and resend once, as usual.
		if (res.status === 401 && (await refreshIfNeeded())) res = await send(getAuth().accessToken);
	}

	if (!res.ok) {
		const err = await res.json().catch(() => null);
		throw new Error(err?.title || 'Upload failed');
	}
	return res.json();
}

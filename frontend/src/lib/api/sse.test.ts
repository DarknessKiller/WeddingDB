import { describe, it, expect, vi, beforeEach } from 'vitest';

const tokens = vi.hoisted(() => ({ access: 'test-token-123' }));
vi.mock('#lib/stores/index.ts', () => ({
	getAuth: () => ({ accessToken: tokens.access })
}));

const refreshIfNeeded = vi.fn(async () => true);
vi.mock('#lib/api/client.ts', () => ({ refreshIfNeeded: () => refreshIfNeeded() }));

const fetchMock = vi.fn();

beforeEach(() => {
	vi.resetModules();
	tokens.access = 'test-token-123';
	fetchMock.mockReset();
	fetchMock.mockResolvedValue({
		ok: true,
		status: 200,
		body: new ReadableStream({ start() {} })
	});
	vi.stubGlobal('fetch', fetchMock);
});

describe('SSEClient', () => {
	it('streams with bearer header and no token in URL', async () => {
		const { getSSIClient } = await import('./sse');
		const client = getSSIClient();
		client.connect('wedding-123');
		await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledOnce());

		expect(fetchMock.mock.calls[0][0]).toBe('/api/weddings/wedding-123/events');
		expect(fetchMock.mock.calls[0][1].headers.Authorization).toBe('Bearer test-token-123');
		expect(fetchMock.mock.calls[0][0]).not.toContain('token=');
		client.disconnect();
	});

	it('parses and dispatches SSE data events', async () => {
		const event = { type: 'checkin', guestId: 'g1', weddingId: 'wedding-123', timestamp: 1234567890 };
		fetchMock.mockResolvedValueOnce({
			ok: true,
			status: 200,
			body: new ReadableStream({
				start(controller) {
					controller.enqueue(new TextEncoder().encode(`data: ${JSON.stringify(event)}\n\n`));
				}
			})
		});
		const { getSSIClient } = await import('./sse');
		const client = getSSIClient();
		const handler = vi.fn();
		client.onEvent(handler);
		client.connect('wedding-123');

		await vi.waitFor(() => expect(handler).toHaveBeenCalledWith(event));
		client.disconnect();
	});

	it('refreshes the token on 401 before reconnecting', async () => {
		fetchMock.mockResolvedValueOnce({ ok: false, status: 401, body: null });
		const { getSSIClient } = await import('./sse');
		const client = getSSIClient();
		client.connect('wedding-123');
		await vi.waitFor(() => expect(refreshIfNeeded).toHaveBeenCalledOnce());
		client.disconnect();
	});

	it('reconnects with the current token when its own token was already replaced', async () => {
		const before = refreshIfNeeded.mock.calls.length;
		fetchMock
			.mockImplementationOnce(async () => {
				// Another request finished a refresh while this handshake was in flight.
				tokens.access = 'new-token';
				return { ok: false, status: 401, body: null };
			})
			.mockResolvedValue({ ok: true, status: 200, body: new ReadableStream({ start() {} }) });
		const { getSSIClient } = await import('./sse');
		const client = getSSIClient();
		client.connect('wedding-123');

		await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
		// Rotating again would blacklist the token other requests are using now.
		expect(refreshIfNeeded.mock.calls.length).toBe(before);
		expect(fetchMock.mock.calls[1][1].headers.Authorization).toBe('Bearer new-token');
		client.disconnect();
	});

	it('flags the post-refresh connect as a reconnect so the caller resyncs', async () => {
		fetchMock
			.mockResolvedValueOnce({ ok: false, status: 401, body: null })
			.mockResolvedValue({ ok: true, status: 200, body: new ReadableStream({ start() {} }) });
		const { getSSIClient } = await import('./sse');
		const client = getSSIClient();
		const status = vi.fn();
		client.onStatus(status);
		client.connect('wedding-123');

		await vi.waitFor(() => expect(status).toHaveBeenCalledWith('connected', true));
		client.disconnect();
	});

	it('reconnects right after a successful refresh instead of waiting out the backoff', async () => {
		fetchMock
			.mockResolvedValueOnce({ ok: false, status: 401, body: null })
			.mockResolvedValue({ ok: true, status: 200, body: new ReadableStream({ start() {} }) });
		const { getSSIClient } = await import('./sse');
		const client = getSSIClient();
		client.connect('wedding-123');

		await vi.waitFor(() => expect(fetchMock.mock.calls.length).toBeGreaterThanOrEqual(2), { timeout: 500 });
		client.disconnect();
	});

	it('drops a hung handshake after the stall window and reconnects', async () => {
		vi.useFakeTimers();
		try {
			// Proxy accepted the connection but never sent headers: fetch settles only on abort.
			fetchMock.mockImplementation((_url: string, init: RequestInit) => new Promise((_resolve, reject) => {
				init.signal?.addEventListener('abort', () => reject(new Error('aborted')));
			}));
			const { getSSIClient } = await import('./sse');
			const client = getSSIClient();
			const status = vi.fn();
			client.onStatus(status);
			client.connect('wedding-123');
			await vi.advanceTimersByTimeAsync(0);
			expect(fetchMock).toHaveBeenCalledOnce();

			await vi.advanceTimersByTimeAsync(45_000);
			expect(status).toHaveBeenCalledWith('reconnecting', false);

			await vi.advanceTimersByTimeAsync(1_500); // 1s backoff with up to +50% jitter
			expect(fetchMock).toHaveBeenCalledTimes(2);
			client.disconnect();
		} finally {
			vi.useRealTimers();
		}
	});

	it('drops a silent stream after the stall window and reconnects with resync', async () => {
		vi.useFakeTimers();
		try {
			// Like real fetch: aborting the signal errors the body stream.
			fetchMock.mockImplementation(async (_url: string, init: RequestInit) => ({
				ok: true,
				status: 200,
				body: new ReadableStream({
					start(c) { init.signal?.addEventListener('abort', () => c.error(new Error('aborted'))); }
				})
			}));
			const { getSSIClient } = await import('./sse');
			const client = getSSIClient();
			const status = vi.fn();
			client.onStatus(status);
			client.connect('wedding-123');
			await vi.advanceTimersByTimeAsync(0);
			expect(status).toHaveBeenCalledWith('connected', false);

			await vi.advanceTimersByTimeAsync(45_000);
			expect(status).toHaveBeenCalledWith('reconnecting', false);

			await vi.advanceTimersByTimeAsync(1_500); // 1s backoff with up to +50% jitter
			expect(fetchMock).toHaveBeenCalledTimes(2);
			expect(status).toHaveBeenLastCalledWith('connected', true);
			client.disconnect();
		} finally {
			vi.useRealTimers();
		}
	});
});

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

const apiFetch = vi.fn();
const clearGuestCaches = vi.hoisted(() => vi.fn());
vi.mock('#lib/api/client.ts', () => ({ apiFetch: (...a: unknown[]) => apiFetch(...a) }));
vi.mock('#lib/stores/index.ts', () => ({ addToast: vi.fn() }));
vi.mock('#lib/stores/guestEvents.ts', async () => {
	const { writable } = await import('svelte/store');
	// The row carries an optimistic local-clock stamp; serverStamp is what the server last sent.
	return {
		applyGuestResponse: vi.fn(),
		clearGuestCaches,
		guestMap: writable(new Map([['g1', { updatedAt: new Date('2027-01-01T00:00:00Z') }]])),
		serverStamp: (id: string) => (id === 'g1' ? Date.parse('2025-12-31T00:00:00Z') : undefined)
	};
});

function memoryStorage() {
	const map = new Map<string, string>();
	return {
		get length() { return map.size; },
		key: (i: number) => [...map.keys()][i] ?? null,
		getItem: (k: string) => map.get(k) ?? null,
		setItem: (k: string, v: string) => void map.set(k, String(v)),
		removeItem: (k: string) => void map.delete(k)
	};
}

function mutation(i: number) {
	return { mutationId: `m${i}`, op: 'update' as const, guestId: 'g1', clientUpdatedAt: '2026-01-01T00:00:00Z' };
}

function ok(results: unknown[]) {
	return { ok: true, status: 200, json: async () => ({ results }) } as Response;
}

beforeEach(() => {
	vi.resetModules();
	apiFetch.mockReset();
	clearGuestCaches.mockReset();
	vi.stubGlobal('localStorage', memoryStorage());
	vi.stubGlobal('window', { dispatchEvent: () => true });
});

afterEach(() => vi.unstubAllGlobals());

describe('offline queue storage', () => {
	it('folds an update into the guest\'s queued create so the create can be corrected', async () => {
		const { enqueue, getQueue } = await import('./queue');
		const create = { mutationId: 'c1', op: 'create' as const, guestId: 'g1', clientUpdatedAt: '2026-01-01T00:00:00Z', payload: { name: 'A', tableId: 'T', seatNum: 5 } };
		enqueue('w1', create);
		enqueue('w1', { ...mutation(2), payload: { tableId: 'T6', seatNum: 1 } });
		enqueue('w1', { ...mutation(3), guestId: 'other', payload: { seatNum: 9 } });

		const q = getQueue('w1');
		expect(q[0].payload).toEqual({ name: 'A', tableId: 'T6', seatNum: 1 });
		// The update stays queued too: a drain already sending the create must not lose it.
		expect(q.map((m) => m.mutationId)).toEqual(['c1', 'm2', 'm3']);
		expect(q[2].payload).toEqual({ seatNum: 9 });
	});

	it('appends a whole batch in order with one write', async () => {
		const base = memoryStorage();
		let writes = 0;
		vi.stubGlobal('localStorage', {
			...base,
			setItem: (k: string, v: string) => {
				if (k === 'offline_queue_w1') writes++;
				base.setItem(k, v);
			}
		});
		vi.stubGlobal('navigator', {}); // no Web Locks: one unlocked write is the whole batch
		const { enqueueBatch, getQueue } = await import('./queue');

		await enqueueBatch('w1', [mutation(1), mutation(2), mutation(3)]);

		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1', 'm2', 'm3']);
		expect(writes).toBe(1);
	});

	it('does not rewrite the queue when the locked merge finds nothing left to add', async () => {
		const base = memoryStorage();
		let writes = 0;
		vi.stubGlobal('localStorage', {
			...base,
			setItem: (k: string, v: string) => {
				if (k === 'offline_queue_w1') writes++;
				base.setItem(k, v);
			}
		});
		// Web Locks present: the merge pass runs in the same tab and has nothing to add.
		vi.stubGlobal('navigator', { locks: { request: (_k: string, cb: () => void) => Promise.resolve(cb()) } });
		const { enqueueBatch, getQueue } = await import('./queue');

		await enqueueBatch('w1', [mutation(1), mutation(2), mutation(3)]);

		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1', 'm2', 'm3']);
		expect(writes).toBe(1);
	});

	it('folds a batch update into the guest create and still queues the update', async () => {
		const { enqueueBatch, getQueue } = await import('./queue');
		const create = { mutationId: 'c1', op: 'create' as const, guestId: 'g1', clientUpdatedAt: '2026-01-01T00:00:00Z', payload: { name: 'A', tableId: 'T', seatNum: 5 } };

		await enqueueBatch('w1', [create, { ...mutation(2), payload: { tableId: 'T6', seatNum: 1 } }]);

		const q = getQueue('w1');
		expect(q[0].payload).toEqual({ name: 'A', tableId: 'T6', seatNum: 1 });
		expect(q.map((m) => m.mutationId)).toEqual(['c1', 'm2']);
	});

	it('refuses a batch that would overflow the cap without writing any of it', async () => {
		const seeded = Array.from({ length: 500 }, (_, i) => mutation(i));
		localStorage.setItem('offline_queue_w1', JSON.stringify(seeded));
		const { enqueueBatch, getQueue } = await import('./queue');

		await expect(enqueueBatch('w1', [mutation(900)])).rejects.toThrow(/Offline queue full/);

		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(seeded.map((m) => m.mutationId));
	});

	it('rejects instead of silently dropping a batch the locked merge cannot fit', async () => {
		const map = new Map<string, string>();
		let injected = false;
		vi.stubGlobal('localStorage', {
			get length() { return map.size; },
			key: (i: number) => [...map.keys()][i] ?? null,
			getItem: (k: string) => map.get(k) ?? null,
			removeItem: (k: string) => void map.delete(k),
			setItem: (k: string, v: string) => {
				map.set(k, String(v));
				if (k === 'offline_queue_w1' && !injected) {
					injected = true;
					// Another tab kept one of our two edits and filled the rest of the queue
					// to the cap before the locked merge.
					map.set(k, JSON.stringify([mutation(1), ...Array.from({ length: 499 }, (_, i) => mutation(1000 + i))]));
				}
			}
		});
		vi.stubGlobal('navigator', { locks: { request: (_k: string, cb: () => void) => Promise.resolve(cb()) } });
		const { enqueueBatch, getQueue } = await import('./queue');

		await expect(enqueueBatch('w1', [mutation(1), mutation(2)])).rejects.toThrow(/Offline queue full/);

		// All-or-nothing: the caller keeps its own state, so nothing of the batch may sync later.
		const left = getQueue('w1').map((m) => m.mutationId);
		expect(left).not.toContain('m1');
		expect(left).not.toContain('m2');
		expect(left).toHaveLength(499);
	});

	it('sends the queue in chunks of 100', async () => {
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		for (let i = 0; i < 250; i++) enqueue('w1', mutation(i));
		apiFetch.mockImplementation(async (_p: string, init: RequestInit) =>
			ok(JSON.parse(init.body as string).mutations.map(() => ({ status: 'applied' }))));

		const r = await syncQueue('w1');

		expect(apiFetch.mock.calls.map((c) => JSON.parse(c[1].body).mutations.length)).toEqual([100, 100, 50]);
		expect(r.applied).toBe(250);
		expect(getQueue('w1')).toEqual([]);
	});

	it('serializes the read-modify-write through the Web Lock so concurrent writes do not lose a mutation', async () => {
		let chain: Promise<unknown> = Promise.resolve();
		// Real browser locks resolve the callback asynchronously, never inline.
		const request = vi.fn((_name: string, cb: () => void | Promise<void>) => (chain = chain.then(() => Promise.resolve().then(cb))));
		vi.stubGlobal('navigator', { locks: { request } });
		const { enqueue, getQueue } = await import('./queue');

		await Promise.all([enqueue('w1', mutation(1)), enqueue('w1', mutation(2))]);
		await chain;

		expect(request).toHaveBeenCalledTimes(2);
		expect(request.mock.calls[0][0]).toBe('offline_queue_w1');
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1', 'm2']);
	});

	it('persists a mutation synchronously, before the async lock callback runs', async () => {
		let release!: () => void;
		const gate = new Promise<void>((r) => (release = r));
		const request = vi.fn((_name: string, cb: () => void) => gate.then(() => cb()));
		vi.stubGlobal('navigator', { locks: { request } });
		const { enqueue, getQueue } = await import('./queue');

		const pending = enqueue('w1', mutation(1));
		// A reload right after the edit must find it already in localStorage.
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1']);

		release();
		await pending;
	});

	it('folds a cross-tab update into a create that landed after it', async () => {
		let release!: () => void;
		const gate = new Promise<void>((r) => (release = r));
		const request = vi.fn((_name: string, cb: () => void) => gate.then(() => cb()));
		vi.stubGlobal('navigator', { locks: { request } });
		const { enqueue, getQueue } = await import('./queue');

		// Tab B queues an update while the queue is empty, so its unlocked write
		// has no create to fold into yet.
		const pending = enqueue('w1', { ...mutation(1), payload: { tableId: 'T6', seatNum: 1 } });
		// Tab A queues the create for that guest before B's lock callback runs
		// (its write is synchronous, its lock callback waits behind the gate).
		const create = { mutationId: 'c1', op: 'create' as const, guestId: 'g1', clientUpdatedAt: '2026-01-01T00:00:00Z', payload: { name: 'A' } };
		void enqueue('w1', create);

		release();
		await pending;

		// Already queued by mutationId, so the locked callback must still fold:
		// an unfolded edit stays behind a create that keeps failing.
		const q = getQueue('w1');
		expect(q).toHaveLength(2);
		expect(q.find((x) => x.mutationId === 'c1')?.payload).toEqual({ name: 'A', tableId: 'T6', seatNum: 1 });
	});

	it('handles a Web Lock rejection without losing the persisted mutation', async () => {
		const request = vi.fn(() => Promise.reject(new Error('lock denied')));
		vi.stubGlobal('navigator', { locks: { request } });
		const { enqueue, getQueue } = await import('./queue');

		await expect(enqueue('w1', mutation(1))).resolves.toBeUndefined();
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1']);
	});

	it('dequeues under the enqueue lock instead of clobbering a pending write', async () => {
		let chain: Promise<unknown> = Promise.resolve();
		let release!: () => void;
		const gate = new Promise<void>((r) => (release = r));
		const request = vi.fn((_name: string, cb: () => void) => (chain = chain.then(() => cb())));
		vi.stubGlobal('navigator', { locks: { request } });
		const { dequeueByIds, getQueue } = await import('./queue');
		localStorage.setItem('offline_queue_w1', JSON.stringify([mutation(1)]));

		chain = chain.then(() => gate);
		const pending = dequeueByIds('w1', ['m1']);
		await Promise.resolve();
		// Still queued until the lock is free; an unlocked dequeue would have
		// read and rewritten already.
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1']);
		expect(request).toHaveBeenCalledWith('offline_queue_w1', expect.any(Function));

		release();
		await pending;
		expect(getQueue('w1')).toEqual([]);
	});

	it('removes only the deleted wedding\'s queue and keeps the others', async () => {
		const { enqueue, getQueue, removeQueue } = await import('./queue');
		const dispatchEvent = vi.fn(() => true);
		vi.stubGlobal('window', { dispatchEvent });
		enqueue('w1', mutation(1));
		enqueue('w2', mutation(2));

		removeQueue('w1');

		expect(getQueue('w1')).toEqual([]);
		expect(getQueue('w2').map((m) => m.mutationId)).toEqual(['m2']);
		// The [wid] layout listens for this to refresh its banner.
		expect(dispatchEvent).toHaveBeenCalled();
	});

	it('stamps baseUpdatedAt from the server stamp, not the optimistic row', async () => {
		const { enqueue, getQueue } = await import('./queue');
		enqueue('w1', mutation(1));
		enqueue('w1', { ...mutation(2), op: 'create', guestId: 'new' });
		expect(getQueue('w1').map((m) => m.baseUpdatedAt)).toEqual(['2025-12-31T00:00:00.000Z', null]);
	});

	it('keeps a base the caller stamped, even null', async () => {
		const { enqueue, getQueue } = await import('./queue');
		enqueue('w1', { ...mutation(1), baseUpdatedAt: null });
		enqueue('w1', { ...mutation(2), baseUpdatedAt: '2025-01-01T00:00:00.000Z' });
		expect(getQueue('w1').map((m) => m.baseUpdatedAt)).toEqual([null, '2025-01-01T00:00:00.000Z']);
	});

	it('a different user logging in drops the previous user edits', async () => {
		const { enqueue, getQueue, claimQueues } = await import('./queue');
		await claimQueues('id-a', 'alice@x.io', () => true);
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue(ok([{ status: 'failed', reason: 'forbidden' }]));

		const ask = vi.fn(() => true);
		await claimQueues('id-b', 'bob@x.io', ask);

		expect(apiFetch).toHaveBeenCalledOnce(); // replayed first
		expect(ask).toHaveBeenCalledWith(1, 'a***@x.io');
		expect(getQueue('w1')).toEqual([]);
		expect(localStorage.getItem('offline_owner')).toBe('id-b');
		for (let i = 0; i < localStorage.length; i++) expect(localStorage.getItem(localStorage.key(i)!)).not.toContain('bob@x.io');
	});

	it('keeps an edit queued while the discard confirm is open', async () => {
		const { enqueue, getQueue, claimQueues } = await import('./queue');
		await claimQueues('id-a', 'alice@x.io', () => true);
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue(ok([{ status: 'failed', reason: 'forbidden' }]));

		// Another tab queues m2 while the dialog is up, then the user confirms.
		const ask = vi.fn(() => { enqueue('w1', mutation(2)); return true; });
		await claimQueues('id-b', 'bob@x.io', ask);

		expect(ask).toHaveBeenCalledWith(1, 'a***@x.io');
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m2']);
	});

	it('clears the previous account cached guest lists when the owner changes', async () => {
		const { claimQueues } = await import('./queue');
		await claimQueues('id-a', 'alice@x.io', () => true);
		localStorage.setItem('offline_cache_w1', '[{"email":"a@b.c"}]');

		await claimQueues('id-b', 'bob@x.io', () => true);
		expect(clearGuestCaches).toHaveBeenCalledOnce();

		clearGuestCaches.mockClear();
		await claimQueues('id-b', 'bob@x.io', () => true);
		expect(clearGuestCaches).not.toHaveBeenCalled();
	});

	it('keeps the edits when the new user declines the discard', async () => {
		const { enqueue, getQueue, claimQueues } = await import('./queue');
		await claimQueues('id-a', 'alice@x.io', () => true);
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue(ok([{ status: 'failed' }]));

		await claimQueues('id-b', 'bob@x.io', () => false);

		expect(getQueue('w1')).toHaveLength(1);
		// The device changed hands: a later login by the old owner must clear and ask again.
		expect(localStorage.getItem('offline_owner')).toBe('id-b');
		// Caches are not edits: the previous account's lists go even when the edits stay.
		expect(clearGuestCaches).toHaveBeenCalledOnce();

		// The old owner returning after the new user cached data must not skip the clear.
		clearGuestCaches.mockClear();
		const ask = vi.fn(() => false);
		await claimQueues('id-a', 'alice@x.io', ask);
		expect(clearGuestCaches).toHaveBeenCalledOnce();
		expect(ask).toHaveBeenCalledWith(1, 'b***@x.io');
	});

	it('a second drain joins the one in flight instead of replaying the queue', async () => {
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		enqueue('w1', mutation(1));
		let release!: (r: Response) => void;
		apiFetch.mockImplementation(() => new Promise<Response>((r) => { release = r; }));

		const first = syncQueue('w1');
		const second = syncQueue('w1');

		expect(second).toBe(first);
		await vi.waitFor(() => expect(apiFetch).toHaveBeenCalledOnce());

		release(ok([{ status: 'applied' }]));
		expect(await first).toEqual({ applied: 1, skipped: 0, dropped: 0 });
		expect(await second).toEqual({ applied: 1, skipped: 0, dropped: 0 });
		expect(getQueue('w1')).toEqual([]);
	});

	it('drains under a cross-tab lock and reads the queue inside it', async () => {
		let release!: () => void;
		const gate = new Promise<void>((r) => (release = r));
		const names: string[] = [];
		vi.stubGlobal('navigator', { locks: { request: (name: string, cb: () => unknown) => {
			names.push(name);
			// Another tab holds the drain lock; the queue lock is free.
			return name.startsWith('offline_sync_') ? gate.then(cb) : Promise.resolve().then(cb);
		} } });
		const { syncQueue } = await import('./queue');
		localStorage.setItem('offline_queue_w1', JSON.stringify([mutation(1)]));

		const run = syncQueue('w1');
		// The other tab finishes its drain and empties the queue first.
		localStorage.setItem('offline_queue_w1', '[]');
		release();

		expect(await run).toEqual({ applied: 0, skipped: 0, dropped: 0 });
		expect(apiFetch).not.toHaveBeenCalled();
		expect(names).toContain('offline_sync_w1');
	});

	it('drops a failed mutation only when the server marks it not retryable', async () => {
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		enqueue('w1', mutation(1));
		enqueue('w1', mutation(2));
		apiFetch.mockResolvedValue(ok([
			{ status: 'failed', reason: 'angbao must not be negative', retryable: false },
			{ status: 'failed', reason: 'database is down' }
		]));

		expect(await syncQueue('w1')).toEqual({ applied: 0, skipped: 0, dropped: 1 });
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m2']);
	});

	it('drops a guest\'s later edits when the server refuses its create for good', async () => {
		const { addToast } = await import('#lib/stores/index.ts');
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		enqueue('w1', { ...mutation(1), op: 'create', payload: { name: 'A' } });
		enqueue('w1', { ...mutation(2), op: 'checkin' });
		enqueue('w1', { ...mutation(3), payload: { name: 'B' } });
		enqueue('w1', { ...mutation(4), guestId: 'g2', payload: { name: 'C' } });
		apiFetch.mockResolvedValue(ok([
			{ status: 'failed', reason: 'seat 3 is taken', retryable: false },
			// The server reports these as retryable "not found": kept, they retry forever.
			{ status: 'failed', reason: 'guest not found' },
			{ status: 'failed', reason: 'guest not found' },
			{ status: 'applied' }
		]));

		// Without the create there is no such guest: its later edits could never apply,
		// so they leave in the same write instead of failing on every drain.
		const before = vi.mocked(addToast).mock.calls.length;
		const summary = await syncQueue('w1');
		const said = vi.mocked(addToast).mock.calls.slice(before).map(([msg]) => String(msg));

		expect(summary).toEqual({ applied: 1, skipped: 0, dropped: 3 });
		expect(getQueue('w1')).toEqual([]);
		expect(said).toEqual(['3 offline edits discarded: seat 3 is taken']);
		// Nothing is queued any more, so no "still queued" warning for the siblings.
		expect(said.some((msg) => msg.startsWith('Offline edits still queued'))).toBe(false);
	});

	it('counts a create\'s sibling once when the server already applied it in the same chunk', async () => {
		const { addToast } = await import('#lib/stores/index.ts');
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		// Offline create then delete of the same guest: the create is refused for good and
		// the delete lands on the server's tombstone.
		enqueue('w1', { ...mutation(1), op: 'create', payload: { name: 'A' } });
		enqueue('w1', { ...mutation(2), op: 'delete' });
		apiFetch.mockResolvedValue(ok([
			{ status: 'failed', reason: 'guest not found', retryable: false },
			{ status: 'applied' }
		]));

		const before = vi.mocked(addToast).mock.calls.length;
		const summary = await syncQueue('w1');
		const said = vi.mocked(addToast).mock.calls.slice(before).map(([msg]) => String(msg));

		expect(summary).toEqual({ applied: 1, skipped: 0, dropped: 1 });
		expect(getQueue('w1')).toEqual([]);
		expect(said).toEqual(['1 offline edit discarded: guest not found']);
	});

	it('drops a create\'s later edits when the chunk holding the create is rejected', async () => {
		const { addToast } = await import('#lib/stores/index.ts');
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		enqueue('w1', { ...mutation(0), op: 'create', payload: { name: 'A' } });
		for (let i = 1; i <= 99; i++) enqueue('w1', { ...mutation(i), guestId: `g${i}` });
		// Same guest as the create, pushed past the chunk boundary.
		enqueue('w1', { ...mutation(100), op: 'checkin' });
		apiFetch.mockResolvedValue({ ok: false, status: 400, text: async () => 'malformed' } as Response);

		await syncQueue('w1');

		expect(getQueue('w1')).toEqual([]);
		expect(apiFetch).toHaveBeenCalledTimes(1);
		expect(addToast).toHaveBeenCalledWith('101 offline edits discarded: malformed', 'error');
	});

	it('a losing delete restores the guest from serverRecord and leaves the queue', async () => {
		const { applyGuestResponse } = await import('#lib/stores/guestEvents.ts');
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		(await import('#lib/stores/weddingId.ts')).setWeddingId('w1');
		enqueue('w1', { ...mutation(1), op: 'delete' });
		const row = { id: 'g1', name: 'Tan' };
		apiFetch.mockResolvedValue(ok([{ status: 'skipped', reason: 'edited after the delete', serverRecord: row }]));

		expect(await syncQueue('w1')).toEqual({ applied: 0, skipped: 1, dropped: 0 });
		expect(applyGuestResponse).toHaveBeenCalledWith(row);
		expect(getQueue('w1')).toEqual([]);
	});

	it('does not apply a serverRecord once the user has switched to another wedding', async () => {
		const { applyGuestResponse } = await import('#lib/stores/guestEvents.ts');
		vi.mocked(applyGuestResponse).mockClear();
		const { enqueue, syncQueue } = await import('./queue');
		(await import('#lib/stores/weddingId.ts')).setWeddingId('w2');
		enqueue('w1', { ...mutation(1), op: 'delete' });
		apiFetch.mockResolvedValue(ok([{ status: 'skipped', serverRecord: { id: 'g1', name: 'Tan' } }]));

		await syncQueue('w1');
		expect(applyGuestResponse).not.toHaveBeenCalled();
	});

	it('tells the user why a retryable edit stayed queued', async () => {
		const { addToast } = await import('#lib/stores/index.ts');
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue(ok([{ status: 'failed', reason: 'seat 3 is taken', retryable: true }]));

		await syncQueue('w1');
		expect(getQueue('w1')).toHaveLength(1);
		expect(addToast).toHaveBeenCalledWith('Offline edits still queued: seat 3 is taken', 'error');
	});

	it('a drain that dequeues nothing fires no queue-changed event', async () => {
		// The [wid] layout schedules a drain on this event; firing it here would retry forever.
		const { enqueue, syncQueue } = await import('./queue');
		enqueue('w1', mutation(1));
		const dispatchEvent = vi.fn(() => true);
		vi.stubGlobal('window', { dispatchEvent });
		apiFetch.mockResolvedValue(ok([{ status: 'failed', reason: 'seat 3 is taken', retryable: true }]));

		await syncQueue('w1');
		expect(dispatchEvent).not.toHaveBeenCalled();
	});

	it('splits chunks by byte size so large edits stay under the body cap', async () => {
		const { nextChunk } = await import('./queue');
		const big = Array.from({ length: 100 }, (_, i) => ({ ...mutation(i), payload: { notes: '\u5bb4'.repeat(4000) } }));
		const first = nextChunk(big, 0);
		expect(first.length).toBeGreaterThan(0);
		expect(first.length).toBeLessThan(100);
		expect(new TextEncoder().encode(JSON.stringify({ mutations: first })).length).toBeLessThan(1024 * 1024);
	});

	it('nextByteChunk splits import rows by bytes and always returns one row', async () => {
		const { nextByteChunk } = await import('./queue');
		const rows = Array.from({ length: 50 }, (_, i) => ({ id: `i${i}`, name: 'A', notes: '\u5bb4'.repeat(20000) }));
		const first = nextByteChunk(rows, 0);
		expect(first.length).toBeGreaterThan(0);
		expect(first.length).toBeLessThan(rows.length);
		expect(new TextEncoder().encode(JSON.stringify(first)).length).toBeLessThan(900_000);
		// A row over the cap alone still goes out, so the loop cannot spin.
		const huge = [{ notes: 'x'.repeat(901_000) }];
		expect(nextByteChunk(huge, 0)).toHaveLength(1);
	});

	it('413 keeps the chunk instead of discarding it', async () => {
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue({ ok: false, status: 413, text: async () => 'too large' } as Response);

		await expect(syncQueue('w1')).rejects.toThrow(/413/);
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1']);
	});

	it('408 keeps the chunk instead of discarding it', async () => {
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue({ ok: false, status: 408, text: async () => 'timeout' } as Response);

		await expect(syncQueue('w1')).rejects.toThrow(/408/);
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1']);
	});

	it('425 keeps the chunk instead of discarding it', async () => {
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue({ ok: false, status: 425, text: async () => 'too early' } as Response);

		await expect(syncQueue('w1')).rejects.toThrow(/425/);
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1']);
	});

	it('refuses the edit with a readable error when storage is full', async () => {
		vi.stubGlobal('localStorage', {
			get length() { return 0; },
			key: () => null,
			getItem: () => null,
			removeItem: () => {},
			setItem: () => { throw new DOMException('full', 'QuotaExceededError'); }
		});
		const { enqueue } = await import('./queue');

		// Synchronous, so the caller refuses before its optimistic patch.
		expect(() => enqueue('w1', mutation(1))).toThrow(/Offline storage is full/);
	});

	it('a failed dequeue write does not throw out of the drain and still notifies', async () => {
		const map = new Map<string, string>();
		let full = false;
		vi.stubGlobal('localStorage', {
			get length() { return map.size; },
			key: (i: number) => [...map.keys()][i] ?? null,
			getItem: (k: string) => map.get(k) ?? null,
			removeItem: (k: string) => void map.delete(k),
			setItem: (k: string, v: string) => {
				if (full) throw new DOMException('full', 'QuotaExceededError');
				map.set(k, String(v));
			}
		});
		const dispatchEvent = vi.fn(() => true);
		vi.stubGlobal('window', { dispatchEvent });
		const { dequeueByIds, getQueue } = await import('./queue');
		const { addToast } = await import('#lib/stores/index.ts');
		localStorage.setItem('offline_queue_w1', JSON.stringify([mutation(1)]));
		full = true;

		await dequeueByIds('w1', ['m1']);

		// The applied mutation stays and replays as a no-op next drain.
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1']);
		expect(dispatchEvent).toHaveBeenCalled();
		// Silent until now: the queue never shrinks, so the operator is told once.
		expect(vi.mocked(addToast)).toHaveBeenCalledWith('Offline storage is full; queued edits will retry', 'error');
	});

	it('does not rewrite an unchanged kiosk cache', async () => {
		const { cacheGuests } = await import('./queue');
		const setItem = vi.spyOn(localStorage, 'setItem');

		cacheGuests('w1', [{ id: 'g1' }]);
		cacheGuests('w1', [{ id: 'g1' }]);

		expect(setItem).toHaveBeenCalledTimes(1);
		expect(JSON.parse(localStorage.getItem('kiosk_cache_w1') as string)).toEqual([{ id: 'g1' }]);
	});

	it('removeKioskCache drops only the deleted wedding kiosk cache', async () => {
		const { removeKioskCache } = await import('./queue');
		localStorage.setItem('kiosk_cache_w1', '[]');
		localStorage.setItem('kiosk_cache_w2', '[]');
		localStorage.setItem('offline_queue_w1', JSON.stringify([mutation(1)]));

		removeKioskCache('w1');

		expect(localStorage.getItem('kiosk_cache_w1')).toBeNull();
		expect(localStorage.getItem('kiosk_cache_w2')).toBe('[]');
		expect(localStorage.getItem('offline_queue_w1')).not.toBeNull();
	});

	it('403 keeps the queue for the owner-change prompt instead of discarding it', async () => {
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue({ ok: false, status: 403, text: async () => 'forbidden' } as Response);

		await expect(syncQueue('w1')).rejects.toThrow(/403/);
		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m1']);
	});

	it('a rejected chunk is dequeued before the drain reports completion', async () => {
		let release!: () => void;
		const gate = new Promise<void>((r) => (release = r));
		vi.stubGlobal('navigator', { locks: { request: (_name: string, cb: () => void) => gate.then(() => cb()) } });
		const { getQueue, syncQueue } = await import('./queue');
		localStorage.setItem('offline_queue_w1', JSON.stringify([mutation(1)]));
		apiFetch.mockResolvedValue({ ok: false, status: 400, text: async () => 'bad' } as Response);

		const pending = syncQueue('w1');
		let settled = false;
		void pending.then(() => { settled = true; });
		await new Promise((r) => setTimeout(r, 10));
		// The chunk is dropped under the queue lock; until it is released the
		// drain is not finished, so a retry cannot re-POST the same chunk.
		expect(settled).toBe(false);

		release();
		expect((await pending).dropped).toBe(0);
		expect(getQueue('w1')).toEqual([]);
	});

	it('a dropped chunk shows the server reason from its JSON body', async () => {
		const { enqueue, syncQueue } = await import('./queue');
		const { addToast } = await import('#lib/stores/index.ts');
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue({ ok: false, status: 400, text: async () => '{"title":"Guest is already seated"}' } as Response);

		await syncQueue('w1');

		expect(vi.mocked(addToast)).toHaveBeenCalledWith('1 offline edit discarded: Guest is already seated', 'error');
	});

	it('a dropped chunk with no JSON body shows its trimmed plain-text reason', async () => {
		const { enqueue, syncQueue } = await import('./queue');
		const { addToast } = await import('#lib/stores/index.ts');
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue({ ok: false, status: 422, text: async () => '  table full  ' } as Response);

		await syncQueue('w1');

		expect(vi.mocked(addToast)).toHaveBeenCalledWith('1 offline edit discarded: table full', 'error');
	});

	it('merges a mutation another tab writes while enqueue is saving', async () => {
		const map = new Map<string, string>();
		let injected = false;
		vi.stubGlobal('localStorage', {
			get length() { return map.size; },
			key: (i: number) => [...map.keys()][i] ?? null,
			getItem: (k: string) => map.get(k) ?? null,
			removeItem: (k: string) => void map.delete(k),
			setItem: (k: string, v: string) => {
				map.set(k, String(v));
				if (k === 'offline_queue_w1' && !injected) {
					injected = true;
					// Another tab's write lands between our read and our next read.
					map.set(k, JSON.stringify([mutation(99)]));
				}
			}
		});
		const { enqueue, getQueue } = await import('./queue');

		enqueue('w1', mutation(1));

		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m99', 'm1']);
	});

	it('drops nothing when the cross-tab merge overflows the cap', async () => {
		const map = new Map<string, string>();
		let injected = false;
		vi.stubGlobal('localStorage', {
			get length() { return map.size; },
			key: (i: number) => [...map.keys()][i] ?? null,
			getItem: (k: string) => map.get(k) ?? null,
			removeItem: (k: string) => void map.delete(k),
			setItem: (k: string, v: string) => {
				map.set(k, String(v));
				if (k === 'offline_queue_w1' && !injected) {
					injected = true;
					// Another tab fills the queue to the cap between our write and re-read.
					map.set(k, JSON.stringify(Array.from({ length: 500 }, (_, i) => mutation(1000 + i))));
				}
			}
		});
		vi.stubGlobal('navigator', {}); // no Web Locks: the fallback merge is the only rescue
		const { enqueue, getQueue } = await import('./queue');

		enqueue('w1', mutation(1));

		const ids = getQueue('w1').map((m) => m.mutationId);
		// The race can pass the cap by one; losing either tab's edit would be worse.
		expect(ids).toHaveLength(501);
		expect(ids[0]).toBe('m1000');
		expect(ids.at(-1)).toBe('m1');
	});

	it('drops a stale write of an edit a cross-tab discard already removed', async () => {
		// The discard held the lock and wrote [], but this tab's enqueue had
		// already read [m1], so its write puts m1 back. The discard id must win.
		localStorage.setItem('offline_queue_w1', JSON.stringify([mutation(1)]));
		localStorage.setItem('offline_discarded_w1', JSON.stringify(['m1']));
		vi.stubGlobal('navigator', { locks: { request: (_k: string, cb: () => void) => Promise.resolve(cb()) } });
		const { enqueue, getQueue } = await import('./queue');

		await enqueue('w1', mutation(2));

		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m2']);
	});

	it('re-drops mutations another tab writes back while dequeuing', async () => {
		const map = new Map<string, string>();
		let armed = false;
		let injected = false;
		vi.stubGlobal('localStorage', {
			get length() { return map.size; },
			key: (i: number) => [...map.keys()][i] ?? null,
			getItem: (k: string) => map.get(k) ?? null,
			removeItem: (k: string) => void map.delete(k),
			setItem: (k: string, v: string) => {
				map.set(k, String(v));
				if (armed && !injected && k === 'offline_queue_w1') {
					injected = true;
					map.set(k, JSON.stringify([mutation(1), mutation(2)]));
				}
			}
		});
		const { dequeueByIds, getQueue } = await import('./queue');
		localStorage.setItem('offline_queue_w1', JSON.stringify([mutation(1)]));
		armed = true;

		dequeueByIds('w1', ['m1']);

		expect(getQueue('w1').map((m) => m.mutationId)).toEqual(['m2']);
	});

	it('drops a chunk the server rejects outright instead of blocking the queue', async () => {
		const { enqueue, getQueue, syncQueue } = await import('./queue');
		enqueue('w1', mutation(1));
		apiFetch.mockResolvedValue({ ok: false, status: 400, text: async () => 'malformed' } as Response);

		expect(await syncQueue('w1')).toEqual({ applied: 0, skipped: 0, dropped: 0 });
		expect(getQueue('w1')).toEqual([]);
	});
});

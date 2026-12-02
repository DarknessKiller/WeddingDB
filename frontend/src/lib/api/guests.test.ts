import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { get } from 'svelte/store';

vi.mock('#lib/stores/index.ts', () => ({
	selectedGuest: { set: vi.fn(), update: vi.fn(), subscribe: (fn: (v: null) => void) => { fn(null); return () => {}; } },
	addToast: vi.fn()
}));
vi.mock('#lib/api/sse.ts', () => ({ connectSSE: vi.fn(), disconnectSSE: vi.fn() }));
vi.mock('#lib/api/client.ts', () => ({ apiFetch: vi.fn(), isNetworkError: (e: unknown) => e instanceof TypeError }));

const store = new Map<string, string>();

beforeEach(() => {
	store.clear();
	vi.stubGlobal('localStorage', { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v), removeItem: (k: string) => void store.delete(k) });
	vi.stubGlobal('window', { dispatchEvent: () => true });
	vi.stubGlobal('navigator', { onLine: false });
});
afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

describe('offline optimistic patch', () => {
	it('updates guestMap and occupancy, not only guestList', async () => {
		const { seedGuests, guestMap, tableOccupancy } = await import('#lib/stores/guestEvents.ts');
		const { assignSeat, checkInGuest } = await import('./guests');
		const { toGuest } = await import('#lib/utils/guestTransform.ts');
		seedGuests([toGuest({ id: 'g1', name: 'A', email: '', pax: 2, rsvp: 'pending', isVip: false, notes: '', dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null })]);

		await assignSeat('w1', 'g1', 't1', 4);
		await checkInGuest('w1', 'g1', 'late');

		expect(get(guestMap).get('g1')).toMatchObject({ tableId: 't1', seatNumber: 4, checkedIn: true, notes: 'late' });
		expect(get(tableOccupancy).get('t1')).toBe(2);
		expect(JSON.parse(store.get('offline_queue_w1')!)).toHaveLength(2);
	});

	it('refuses an edit when the queue is full and keeps every queued one', async () => {
		const { seedGuests, guestMap } = await import('#lib/stores/guestEvents.ts');
		const { updateGuest } = await import('./guests');
		const { toGuest } = await import('#lib/utils/guestTransform.ts');
		seedGuests([toGuest({ id: 'g1', name: 'A', email: '', pax: 1, rsvp: 'pending', isVip: false, notes: '', dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null })]);
		const full = Array.from({ length: 500 }, (_, i) => ({ mutationId: `m${i}`, op: 'update', guestId: 'g0', clientUpdatedAt: '2030-01-01T00:00:00Z' }));
		store.set('offline_queue_w1', JSON.stringify(full));

		await expect(updateGuest('w1', 'g1', { name: 'B' })).rejects.toThrow(/queue full/);

		expect(JSON.parse(store.get('offline_queue_w1')!)).toEqual(full);
		expect(get(guestMap).get('g1')?.name).toBe('A');
	});

	it('does not seed the staleness watermark from an offline-create local clock', async () => {
		const { createGuest } = await import('./guests');
		const { applyGuestResponse, guestMap } = await import('#lib/stores/guestEvents.ts');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockRejectedValue(new TypeError('Failed to fetch'));
		vi.useFakeTimers({ now: new Date('2030-01-01T00:00:00Z') });

		const { guest: created } = await createGuest('w1', { name: 'A', pax: 2, rsvp: 'pending', isVip: false, notes: '', dietary: [] });
		// A server row stamped with real time must still apply after that fast clock.
		applyGuestResponse({ ...created, name: 'Server', updatedAt: '2026-01-01T00:00:00Z' });

		expect(get(guestMap).get(created.id)?.name).toBe('Server');
	});
});

describe('edit of a guest whose create is still queued', () => {
	it('queues behind the create instead of sending a request the server answers with 404', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		store.set('offline_queue_w1', JSON.stringify([{ mutationId: 'c1', op: 'create', guestId: 'g1', clientUpdatedAt: '2030-01-01T00:00:00Z' }]));
		const { checkInGuest, updateGuest, deleteGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockClear();

		await checkInGuest('w1', 'g1');
		await updateGuest('w1', 'g1', { name: 'B' });
		await deleteGuest('w1', 'g1');

		expect(apiFetch).not.toHaveBeenCalled();
		expect(JSON.parse(store.get('offline_queue_w1')!).map((m: { op: string }) => m.op)).toEqual(['create', 'checkin', 'update', 'delete']);
	});
});

describe('server rejection reason', () => {
	it('keeps the API title on a create failure', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { createGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockResolvedValue({
			ok: false, status: 400,
			json: async () => ({ title: 'seat overlaps with another guest: "Bob" (seats 3-4)' })
		} as Response);

		await expect(createGuest('w1', { name: 'A', pax: 1, rsvp: 'pending', isVip: false, notes: '', dietary: [] }))
			.rejects.toThrow('seat overlaps with another guest');
	});

	it('keeps the API title on a delete failure', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { deleteGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockResolvedValue({
			ok: false, status: 400,
			json: async () => ({ title: 'guest has a queued edit' })
		} as Response);

		await expect(deleteGuest('w1', 'g1')).rejects.toThrow('guest has a queued edit');
	});
});

describe('lost response retry', () => {
	it('sends one client UUID with the create and reuses it for the queued fallback', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		// No randomUUID (plain-HTTP origin): still a v4 UUID, in the server's base64url form.
		const real = globalThis.crypto;
		vi.stubGlobal('crypto', { getRandomValues: (a: Uint8Array<ArrayBuffer>) => real.getRandomValues(a) });
		const { createGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockRejectedValue(new TypeError('Failed to fetch'));

		const { guest: created } = await createGuest('w1', { name: 'A', pax: 1, rsvp: 'pending', isVip: false, notes: '', dietary: [] });

		const sent = JSON.parse(vi.mocked(apiFetch).mock.calls.at(-1)![1]!.body as string);
		expect(sent.id).toMatch(/^[A-Za-z0-9_-]{22}$/);
		const bytes = Uint8Array.from(atob(sent.id.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0));
		expect(bytes[6] >> 4).toBe(4);
		expect(bytes[8] >> 6).toBe(2);
		expect(created.id).toBe(sent.id);
		expect(JSON.parse(store.get('offline_queue_w1')!)[0].guestId).toBe(sent.id);
	});

	it.each([
		['create', (m: typeof import('./guests')) => m.createGuest('w1', { name: 'A', pax: 1, rsvp: 'pending', isVip: false, notes: '', dietary: [] })],
		['update', (m: typeof import('./guests')) => m.updateGuest('w1', 'g1', { name: 'B' })],
		['delete', (m: typeof import('./guests')) => m.deleteGuest('w1', 'g1')],
		['checkin', (m: typeof import('./guests')) => m.checkInGuest('w1', 'g1')],
		['checkout', (m: typeof import('./guests')) => m.checkOutGuest('w1', 'g1')],
		// Seat writes replay as an 'update' mutation.
		['update', (m: typeof import('./guests')) => m.assignSeat('w1', 'g1', 't1', 1)],
		['update', (m: typeof import('./guests')) => m.unassignSeat('w1', 'g1')]
	])('%s carries the queued replay id on the online write', async (op, call) => {
		vi.stubGlobal('navigator', { onLine: true });
		const mod = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockRejectedValue(new TypeError('Failed to fetch'));

		await call(mod);

		// The server records this id with the write, so the queued replay is a no-op.
		const headers = vi.mocked(apiFetch).mock.calls.at(-1)![1]!.headers as Record<string, string>;
		const queued = JSON.parse(store.get('offline_queue_w1')!)[0];
		expect(queued.op).toBe(op);
		expect(headers['X-Mutation-Id']).toMatch(/^[A-Za-z0-9_-]{22}$/);
		expect(headers['X-Mutation-Id']).toBe(queued.mutationId);
	});

	it('queues a failed online check-in with the time stamped before the attempt', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		vi.useFakeTimers({ now: new Date('2030-01-01T00:00:00Z') });
		const { checkInGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockImplementation(async () => {
			// The server stamped its check-in, then the response was lost.
			vi.setSystemTime(new Date('2030-01-01T00:00:05Z'));
			throw new TypeError('Failed to fetch');
		});

		await checkInGuest('w1', 'g1', 'late');

		expect(JSON.parse(store.get('offline_queue_w1')!)[0].clientUpdatedAt).toBe('2030-01-01T00:00:00.000Z');
	});

	it.each([
		['createGuest', (m: typeof import('./guests')) => m.createGuest('w1', { name: 'A', pax: 1, rsvp: 'pending', isVip: false, notes: '', dietary: [] })],
		['updateGuest', (m: typeof import('./guests')) => m.updateGuest('w1', 'g1', { name: 'B' })],
		['deleteGuest', (m: typeof import('./guests')) => m.deleteGuest('w1', 'g1')],
		['checkOutGuest', (m: typeof import('./guests')) => m.checkOutGuest('w1', 'g1')],
		['assignSeat', (m: typeof import('./guests')) => m.assignSeat('w1', 'g1', 't1', 1)],
		['unassignSeat', (m: typeof import('./guests')) => m.unassignSeat('w1', 'g1')],
	])('%s queues a timed-out attempt with the time stamped before it', async (_name, call) => {
		vi.stubGlobal('navigator', { onLine: true });
		vi.useFakeTimers({ now: new Date('2030-01-01T00:00:00Z') });
		const mod = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockImplementation(async () => {
			// The request landed, then the 10s client timeout fired.
			vi.setSystemTime(new Date('2030-01-01T00:00:10Z'));
			throw new TypeError('Failed to fetch');
		});

		await call(mod);

		expect(JSON.parse(store.get('offline_queue_w1')!)[0].clientUpdatedAt).toBe('2030-01-01T00:00:00.000Z');
	});
});

describe('check-in note length', () => {
	it('refuses a note that would push the notes past the cap, without queueing', async () => {
		const { seedGuests, guestMap } = await import('#lib/stores/guestEvents.ts');
		const { checkInGuest } = await import('./guests');
		const { toGuest } = await import('#lib/utils/guestTransform.ts');
		seedGuests([toGuest({ id: 'g1', name: 'A', email: '', pax: 1, rsvp: 'pending', isVip: false, notes: 'x'.repeat(1800), dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null })]);

		await expect(checkInGuest('w1', 'g1', 'y'.repeat(300))).rejects.toThrow(/Note too long/);
		expect(store.get('offline_queue_w1')).toBeUndefined();
		expect(get(guestMap).get('g1')?.checkedIn).toBe(false);

		// 1800 + newline + 199 = 2000 fits exactly.
		await checkInGuest('w1', 'g1', 'y'.repeat(199));
		expect(JSON.parse(store.get('offline_queue_w1')!)).toHaveLength(1);
	});

	it('lets a guest stored past the cap check in, dropping nothing locally', async () => {
		const { seedGuests, guestMap } = await import('#lib/stores/guestEvents.ts');
		const { checkInGuest } = await import('./guests');
		const { toGuest } = await import('#lib/utils/guestTransform.ts');
		seedGuests([toGuest({ id: 'g1', name: 'A', email: '', pax: 1, rsvp: 'pending', isVip: false, notes: 'x'.repeat(2500), dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null })]);

		await expect(checkInGuest('w1', 'g1', 'late')).resolves.toBe('queued');
		expect(JSON.parse(store.get('offline_queue_w1')!)).toHaveLength(1);
		expect(get(guestMap).get('g1')?.checkedIn).toBe(true);
	});
});

describe('wedding switch', () => {
	it('drops an update response for a wedding that is no longer current', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { setWeddingId } = await import('#lib/stores/weddingId.ts');
		const { seedGuests, guestMap } = await import('#lib/stores/guestEvents.ts');
		const { updateGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		setWeddingId('wB');
		seedGuests([], 'wB');
		const row = { id: 'gA', weddingId: 'wA', name: 'From A', email: '', pax: 1, rsvp: 'pending', isVip: false, notes: '', dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null, createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z' };
		vi.mocked(apiFetch).mockResolvedValue({ ok: true, status: 200, json: async () => row } as Response);

		await updateGuest('wA', 'gA', { name: 'From A' });
		expect(get(guestMap).has('gA')).toBe(false);
	});

	it('queues a timed-out create for its own wedding but inserts no guest into the new one', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { setWeddingId } = await import('#lib/stores/weddingId.ts');
		const { seedGuests, guestMap } = await import('#lib/stores/guestEvents.ts');
		const { createGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		setWeddingId('wA');
		seedGuests([], 'wA');
		let failRequest: (e: unknown) => void = () => {};
		vi.mocked(apiFetch).mockReturnValue(new Promise((_, reject) => { failRequest = reject; }) as Promise<Response>);

		const pending = createGuest('wA', { name: 'From A', pax: 1, rsvp: 'pending', isVip: false, notes: '', dietary: [] });
		// The user switches wedding while the POST is still out.
		setWeddingId('wB');
		seedGuests([], 'wB');
		failRequest(new TypeError('Failed to fetch'));
		const { guest } = await pending;

		expect(JSON.parse(store.get('offline_queue_wA')!)[0].guestId).toBe(guest.id);
		expect(get(guestMap).has(guest.id)).toBe(false);
	});
});

describe('online success after the SSE echo', () => {
	const row = (over: Record<string, unknown> = {}) => ({ id: 'g1', weddingId: 'w1', name: 'A', email: '', pax: 1, rsvp: 'pending', isVip: false, notes: 'old', dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null, createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z', ...over });

	it('check-in applies the server row instead of appending the note again', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { setWeddingId } = await import('#lib/stores/weddingId.ts');
		const { seedGuests, applyGuestResponse, guestMap } = await import('#lib/stores/guestEvents.ts');
		const { checkInGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		const { toGuest } = await import('#lib/utils/guestTransform.ts');
		setWeddingId('w1');
		seedGuests([toGuest(row())], 'w1');
		const checkedIn = row({ notes: 'old\nlate', rsvp: 'confirmed', checkedInAt: '2026-01-01T10:00:00Z', updatedAt: '2026-01-01T10:00:00Z' });
		vi.mocked(apiFetch).mockImplementation(async () => {
			// The server publishes before it answers: the echo lands first.
			applyGuestResponse(checkedIn);
			return { ok: true, status: 200, json: async () => checkedIn } as Response;
		});

		await checkInGuest('w1', 'g1', 'late');
		expect(get(guestMap).get('g1')).toMatchObject({ notes: 'old\nlate', checkedIn: true });
	});

	it('check-out keeps a newer server row that landed mid-request', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { setWeddingId } = await import('#lib/stores/weddingId.ts');
		const { seedGuests, applyGuestResponse, guestMap } = await import('#lib/stores/guestEvents.ts');
		const { checkOutGuest, assignSeat } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		const { toGuest } = await import('#lib/utils/guestTransform.ts');
		setWeddingId('w1');
		seedGuests([toGuest(row({ checkedInAt: '2026-01-01T09:00:00Z' }))], 'w1');
		const newer = row({ name: 'Renamed', checkedInAt: null, updatedAt: '2026-01-01T10:00:00Z' });
		vi.mocked(apiFetch).mockImplementation(async () => {
			applyGuestResponse(newer);
			return { ok: true, status: 204 } as Response;
		});

		await checkOutGuest('w1', 'g1');
		// No optimistic re-stamp with the local clock over the server row.
		expect(get(guestMap).get('g1')?.updatedAt?.toISOString()).toBe('2026-01-01T10:00:00.000Z');

		// Nothing landed during this one: the optimistic patch still applies.
		vi.mocked(apiFetch).mockResolvedValue({ ok: true, status: 204 } as Response);
		await assignSeat('w1', 'g1', 't1', 2);
		expect(get(guestMap).get('g1')).toMatchObject({ tableId: 't1', seatNumber: 2 });
	});

	it('queues a timed-out edit with the server stamp read before the attempt', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { setWeddingId } = await import('#lib/stores/weddingId.ts');
		const { seedGuests, applyGuestResponse } = await import('#lib/stores/guestEvents.ts');
		const { updateGuest, deleteGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		const { toGuest } = await import('#lib/utils/guestTransform.ts');
		setWeddingId('w1');
		seedGuests([toGuest(row())], 'w1');
		// Another device writes while the request hangs, then it times out.
		vi.mocked(apiFetch).mockImplementation(async () => {
			applyGuestResponse(row({ name: 'Other', updatedAt: '2026-01-01T10:00:00Z' }));
			throw new TypeError('timeout');
		});

		await updateGuest('w1', 'g1', { name: 'Mine' });
		await deleteGuest('w1', 'g1');

		expect(JSON.parse(store.get('offline_queue_w1')!).map((m: { baseUpdatedAt: string }) => m.baseUpdatedAt))
			.toEqual(['2026-01-01T00:00:00.000Z', '2026-01-01T10:00:00.000Z']);
	});
});

describe('shared list fetch', () => {
	const page = { ok: true, status: 200, json: async () => ({ guests: [], total: 0, nextCursor: null }) } as Response;

	it('serves two concurrent fetchAllGuests calls from one request chain', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { fetchAllGuests } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockClear();
		vi.mocked(apiFetch).mockResolvedValue(page);

		await Promise.all([fetchAllGuests('w1'), fetchAllGuests('w1')]);

		expect(apiFetch).toHaveBeenCalledTimes(1);
	});

	it('starts its own chain when shared is false', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { fetchAllGuests } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockClear();
		vi.mocked(apiFetch).mockResolvedValue(page);

		await Promise.all([fetchAllGuests('w3', { shared: false }), fetchAllGuests('w3', { shared: false })]);

		expect(apiFetch).toHaveBeenCalledTimes(2);
	});

	it('rejects both callers on failure and refetches on the next call', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { fetchAllGuests } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockClear();
		vi.mocked(apiFetch).mockResolvedValue({ ok: false, status: 500, json: async () => ({ title: 'list exploded' }) } as Response);

		await expect(Promise.all([fetchAllGuests('w2'), fetchAllGuests('w2')])).rejects.toThrow('list exploded');
		expect(apiFetch).toHaveBeenCalledTimes(1);

		vi.mocked(apiFetch).mockResolvedValue(page);
		await expect(fetchAllGuests('w2')).resolves.toEqual([]);
		expect(apiFetch).toHaveBeenCalledTimes(2);
	});
});

describe('write status', () => {
	const row = (over: Record<string, unknown> = {}) => ({ id: 'g1', weddingId: 'w1', name: 'A', email: '', pax: 1, rsvp: 'pending', isVip: false, notes: '', dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null, createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z', ...over });
	const seed = async () => {
		const { setWeddingId } = await import('#lib/stores/weddingId.ts');
		const { seedGuests } = await import('#lib/stores/guestEvents.ts');
		const { toGuest } = await import('#lib/utils/guestTransform.ts');
		setWeddingId('w1');
		seedGuests([toGuest(row())], 'w1');
	};

	it('reports an online create as applied, with the server row', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { createGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockResolvedValue({ ok: true, status: 201, json: async () => row({ id: 'g9' }) } as Response);

		await expect(createGuest('w1', { name: 'A', pax: 1, rsvp: 'pending', isVip: false, notes: '', dietary: [] }))
			.resolves.toMatchObject({ status: 'applied', guest: { id: 'g9' } });
	});

	it('reports a create that never reached the server as queued', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { createGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockRejectedValue(new TypeError('Failed to fetch'));

		const { guest, status } = await createGuest('w1', { name: 'A', pax: 1, rsvp: 'pending', isVip: false, notes: '', dietary: [] });

		expect(status).toBe('queued');
		expect(guest.name).toBe('A');
	});

	it('reports an online update as applied, with the server row', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		await seed();
		const { updateGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockResolvedValue({ ok: true, status: 200, json: async () => row({ name: 'B' }) } as Response);

		await expect(updateGuest('w1', 'g1', { name: 'B' })).resolves.toMatchObject({ status: 'applied', guest: { name: 'B' } });
	});

	it('reports a queued update with the offline echo', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		await seed();
		const { updateGuest } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockRejectedValue(new TypeError('Failed to fetch'));

		const { guest, status } = await updateGuest('w1', 'g1', { name: 'B' });

		expect(status).toBe('queued');
		expect(guest?.name).toBe('B');
	});

	it.each([
		['checkInGuest', (m: typeof import('./guests')) => m.checkInGuest('w1', 'g1')],
		['checkOutGuest', (m: typeof import('./guests')) => m.checkOutGuest('w1', 'g1')],
		['unassignSeat', (m: typeof import('./guests')) => m.unassignSeat('w1', 'g1')],
	])('%s reports applied when the server took it', async (_name, call) => {
		vi.stubGlobal('navigator', { onLine: true });
		await seed();
		const mod = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockResolvedValue({ ok: true, status: 200, json: async () => row() } as Response);

		await expect(call(mod)).resolves.toBe('applied');
	});

	it.each([
		['checkInGuest', (m: typeof import('./guests')) => m.checkInGuest('w1', 'g1')],
		['checkOutGuest', (m: typeof import('./guests')) => m.checkOutGuest('w1', 'g1')],
		['unassignSeat', (m: typeof import('./guests')) => m.unassignSeat('w1', 'g1')],
	])('%s reports queued when the request never landed', async (_name, call) => {
		vi.stubGlobal('navigator', { onLine: true });
		await seed();
		const mod = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockRejectedValue(new TypeError('Failed to fetch'));

		await expect(call(mod)).resolves.toBe('queued');
		expect(JSON.parse(store.get('offline_queue_w1')!)).toHaveLength(1);
	});

	it('imports into the wedding it is given, not the current one', async () => {
		vi.stubGlobal('navigator', { onLine: true });
		const { setWeddingId } = await import('#lib/stores/weddingId.ts');
		const { bulkImportGuests } = await import('./guests');
		const { apiFetch } = await import('#lib/api/client.ts');
		setWeddingId('wA');
		vi.mocked(apiFetch).mockResolvedValue({ ok: true, status: 200, json: async () => ({ imported: 0 }) } as Response);

		await bulkImportGuests('wB', [{ name: 'A', pax: 1 }]);

		expect(vi.mocked(apiFetch).mock.calls.at(-1)![0]).toBe('/api/weddings/wB/guests/import');
	});
});

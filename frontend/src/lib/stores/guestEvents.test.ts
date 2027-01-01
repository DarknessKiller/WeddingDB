import { describe, it, expect, vi, beforeEach } from 'vitest';
import { get } from 'svelte/store';
import type { Guest } from '#lib/types/index.ts';

// Real wedding ids are 22-char base64url (an encoded UUID), not 'w1'.
const { WID } = vi.hoisted(() => ({ WID: 'AQIDBAUGBwgJCgsMDQ4PEA' }));

vi.mock('#lib/stores/index.ts', async () => {
	const { writable } = await import('svelte/store');
	return {
		selectedGuest: writable(null),
		isDrawerOpen: writable(false),
		drawerStartEditing: writable(false),
		drawerCreateMode: writable(false),
		addToast: vi.fn(),
		getAuth: () => ({ accessToken: 'test-token' })
	};
});

vi.mock('#lib/stores/weddingId.ts', () => ({
	// subscribe must invoke the callback so svelte's get() returns WID
	weddingId: { get: () => WID, subscribe: vi.fn((run: (v: string) => void) => { run(WID); return () => {}; }), set: vi.fn(), update: vi.fn() }
}));

// Captures the SSE event handler so tests can drive handleGuestEvent.
const sseState = vi.hoisted(() => ({
	eventHandler: undefined as ((e: unknown) => void) | undefined,
	statusHandler: undefined as ((s: string, reconnect: boolean) => void) | undefined
}));

vi.mock('#lib/api/sse.ts', () => ({
	connectSSE: vi.fn(() => ({
		onEvent: vi.fn((cb: (e: unknown) => void) => { sseState.eventHandler = cb; return () => {}; }),
		onStatus: vi.fn((cb: (s: string, reconnect: boolean) => void) => { sseState.statusHandler = cb; return () => {}; }),
		disconnect: vi.fn()
	})),
	disconnectSSE: vi.fn()
}));

function makeGuest(overrides: Partial<Guest> = {}): Guest {
	return {
		id: overrides.id ?? 'g1',
		name: overrides.name ?? 'Alice',
		email: overrides.email ?? '',
		rsvp: overrides.rsvp ?? 'confirmed',
		pax: overrides.pax ?? 2,
		tableId: 'tableId' in overrides ? overrides.tableId! : 't1',
		seatNumber: overrides.seatNumber ?? 1,
		checkedIn: overrides.checkedIn ?? false,
		checkedInAt: overrides.checkedInAt,
		notes: overrides.notes ?? '',
		dietaryRequirements: overrides.dietaryRequirements ?? [],
		isVip: overrides.isVip ?? false,
		angbaoAmount: overrides.angbaoAmount,
		giftItem: overrides.giftItem,
		createdAt: overrides.createdAt ?? new Date(),
		updatedAt: overrides.updatedAt
	};
}

function makeEvent(overrides: Record<string, unknown> = {}) {
	return {
		type: 'update',
		guestId: 'g1',
		weddingId: WID,
		timestamp: Date.now(),
		guest: {
			id: 'g1', name: 'Alice', email: '', pax: 2, rsvp: 'confirmed',
			isVip: false, notes: '', dietary: [], tableId: 't1', seatNum: 1,
			checkedInAt: null, angbaoAmt: null, giftItem: null,
		},
		...overrides,
	};
}

/** Import the module fresh and reset all stores to empty. */
async function freshModule() {
	vi.resetModules();
	const mod = await import('./guestEvents');
	mod.guestList.set([]);
	mod.guestMap.set(new Map());
	mod.tableOccupancy.set(new Map());
	return mod;
}

describe('guestEvents store', () => {
	it('seedGuests populates guestList and guestMap', async () => {
		const { seedGuests, guestList, guestMap } = await freshModule();
		const guests = [
			makeGuest({ id: 'g1', name: 'Alice' }),
			makeGuest({ id: 'g2', name: 'Bob', tableId: 't2' })
		];

		seedGuests(guests);

		const list = get(guestList);
		expect(list).toHaveLength(2);
		expect(list[0].name).toBe('Alice');

		const map = get(guestMap);
		expect(map.size).toBe(2);
		expect(map.get('g1')?.name).toBe('Alice');
		expect(map.get('g2')?.name).toBe('Bob');
	});

	it('seedGuests calculates occupancy', async () => {
		const { seedGuests, tableOccupancy } = await freshModule();
		const guests = [
			makeGuest({ id: 'g1', tableId: 't1', pax: 3 }),
			makeGuest({ id: 'g2', tableId: 't1', pax: 2 }),
			makeGuest({ id: 'g3', tableId: 't2', pax: 4 })
		];

		seedGuests(guests);

		const occ = get(tableOccupancy);
		expect(occ.get('t1')).toBe(5);
		expect(occ.get('t2')).toBe(4);
	});

	it('seedGuests handles guests without tables', async () => {
		const { seedGuests, guestList, tableOccupancy } = await freshModule();
		expect(get(guestList)).toHaveLength(0);

		const guests = [
			makeGuest({ id: 'g1', tableId: null }),
			makeGuest({ id: 'g2', tableId: 't1', pax: 2 })
		];

		seedGuests(guests);

		const list = get(guestList);
		expect(list).toHaveLength(2);
		expect(list.find(g => g.id === 'g1')?.tableId).toBeNull();

		const occ = get(tableOccupancy);
		expect(occ.size).toBe(1);
		expect(occ.get('t1')).toBe(2);
	});

	it('seedGuests replaces previous data', async () => {
		const { seedGuests, guestList } = await freshModule();

		seedGuests([makeGuest({ id: 'g1', name: 'First' })]);
		expect(get(guestList)).toHaveLength(1);

		seedGuests([makeGuest({ id: 'g2', name: 'Second' }), makeGuest({ id: 'g3', name: 'Third' })]);
		const list = get(guestList);
		expect(list).toHaveLength(2);
		expect(list[0].name).toBe('Second');
	});

	it('update events recalculate occupancy (unassign clears table)', async () => {
		const { initializeSSE, seedGuests, tableOccupancy, guestList } = await freshModule();
		initializeSSE(() => Promise.resolve([]));
		seedGuests([makeGuest({ id: 'g1', tableId: 't1', pax: 3 })]);
		expect(get(tableOccupancy).get('t1')).toBe(3);

		sseState.eventHandler!(makeEvent({ guest: { id: 'g1', name: 'Alice', email: '', pax: 2, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null } }));

		expect(get(guestList)[0].tableId).toBeNull();
		expect(get(tableOccupancy).has('t1')).toBe(false);
	});

	it('patchGuest keeps guestList and guestMap on one object so a later remove works', async () => {
		const { seedGuests, patchGuest, removeGuest, guestList, guestMap } = await freshModule();
		seedGuests([makeGuest({ id: 'g1' })]);

		patchGuest('g1', { checkedIn: true });

		expect(get(guestMap).get('g1')).toBe(get(guestList)[0]);
		removeGuest('g1');
		expect(get(guestList)).toHaveLength(0);
	});

	it('accepts a server event even after a fast local clock stamped a newer optimistic row', async () => {
		const { initializeSSE, seedGuests, upsertGuest, guestList } = await freshModule();
		initializeSSE(() => Promise.resolve([]));
		seedGuests([makeGuest({ id: 'g1', name: 'Server', updatedAt: new Date('2026-01-01T10:00:00Z') })]);
		// Device clock runs years ahead; the optimistic patch is not server time.
		upsertGuest({ ...get(guestList)[0], name: 'Local', updatedAt: new Date('2030-01-01T00:00:00Z') });

		sseState.eventHandler!(makeEvent({ guest: { id: 'g1', name: 'Server newer', email: '', pax: 2, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: 't1', seatNum: 1, checkedInAt: null, angbaoAmt: null, giftItem: null, updatedAt: '2026-01-01T10:00:05Z' } }));

		expect(get(guestList)[0].name).toBe('Server newer');
	});

	it('create events recalculate occupancy', async () => {
		const { initializeSSE, seedGuests, tableOccupancy } = await freshModule();
		initializeSSE(() => Promise.resolve([]));
		seedGuests([]);

		sseState.eventHandler!(makeEvent({ type: 'create', guest: { id: 'g9', name: 'Zoe', email: '', pax: 4, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: 't2', seatNum: 1, checkedInAt: null, angbaoAmt: null, giftItem: null } }));

		expect(get(tableOccupancy).get('t2')).toBe(4);
	});
});

describe('stale wedding data', () => {
	function stubStorage() {
		const store = new Map<string, string>();
		const ls = {
			get length() { return store.size; },
			key: (i: number) => [...store.keys()][i] ?? null,
			getItem: (k: string) => store.get(k) ?? null,
			setItem: (k: string, v: string) => void store.set(k, v),
			removeItem: (k: string) => void store.delete(k)
		};
		vi.stubGlobal('localStorage', ls);
		return store;
	}

	it('drops a list fetched for a previous wedding', async () => {
		const store = stubStorage();
		try {
			const { seedGuests, guestList } = await freshModule();
			// Current wedding is WID; these rows belong to the one opened before.
			seedGuests([makeGuest({ id: 'old' })], 'w0');

			expect(get(guestList)).toHaveLength(0);
			expect(store.has('offline_cache_w0')).toBe(false);
		} finally { vi.unstubAllGlobals(); }
	});

	it('a stale fetch for another wedding does not close the current seed window', async () => {
		const { initializeSSE, refreshGuests, seedGuests, guestList } = await freshModule();
		initializeSSE(() => Promise.resolve([]));
		void refreshGuests(() => new Promise(() => {}), WID);
		// Late rows for the wedding we already left: only w0's window may close.
		seedGuests([makeGuest({ id: 'late' })], 'w0');

		// The event for the current wedding stays queued until its own seed.
		sseState.eventHandler!(makeEvent({ type: 'create', guest: { id: 'g9', name: 'Zoe', email: '', pax: 1, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null } }));
		expect(get(guestList)).toHaveLength(0);

		seedGuests([], WID);
		expect(get(guestList).map(g => g.id)).toEqual(['g9']);
	});

	it('replays events queued during a reconnect when the resync fails', async () => {
		const { initializeSSE, seedGuests, guestList } = await freshModule();
		initializeSSE(() => Promise.reject(new Error('offline')));
		seedGuests([]);

		sseState.statusHandler!('connected', true);
		sseState.eventHandler!(makeEvent({ type: 'create', guest: { id: 'g9', name: 'Zoe', email: '', pax: 1, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null } }));

		await vi.waitFor(() => expect(get(guestList).map(g => g.id)).toEqual(['g9']));
	});

	it('a delete event wins even when its row predates the newest update seen', async () => {
		const { initializeSSE, seedGuests, guestList } = await freshModule();
		initializeSSE(() => Promise.resolve([]));
		seedGuests([makeGuest({ id: 'g1', updatedAt: new Date('2026-01-01T10:00:00Z') })]);

		// Backend publishes the row fetched before the delete, so its timestamp trails.
		sseState.eventHandler!(makeEvent({ type: 'delete', guest: { id: 'g1', name: 'Alice', email: '', pax: 2, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: 't1', seatNum: 1, checkedInAt: null, angbaoAmt: null, giftItem: null, updatedAt: '2026-01-01T09:00:00Z' } }));

		expect(get(guestList)).toHaveLength(0);
	});

	it('an update event arriving after a delete does not bring the guest back', async () => {
		const { initializeSSE, seedGuests, guestList } = await freshModule();
		initializeSSE(() => Promise.resolve([]));
		seedGuests([makeGuest({ id: 'g1' })]);

		sseState.eventHandler!(makeEvent({ type: 'delete' }));
		sseState.eventHandler!(makeEvent({ type: 'update' }));

		expect(get(guestList)).toHaveLength(0);
	});

	it('clearGuestStores empties the stores and the selected guest', async () => {
		const { seedGuests, clearGuestStores, guestList, guestMap, tableOccupancy } = await freshModule();
		seedGuests([makeGuest({ id: 'g1', tableId: 't1', pax: 2 })]);

		clearGuestStores();

		expect(get(guestList)).toHaveLength(0);
		expect(get(guestMap).size).toBe(0);
		expect(get(tableOccupancy).size).toBe(0);
	});

	it('clearGuestCaches drops cached guest lists, kiosk caches and seat-number flags but keeps queued offline edits', async () => {
		const store = stubStorage();
		try {
			const { seedGuests, clearGuestCaches } = await freshModule();
			seedGuests([makeGuest({ email: 'a@b.c' })], WID);
			store.set('offline_queue_w1', '[{"mutationId":"m1"}]');
			store.set('kiosk_cache_w1', '[{"id":"g1"}]');
			store.set('kiosk_layout_w1', '{"tables":[]}');
			store.set('weddingdb_show_seat_numbers_w1', 'true');

			clearGuestCaches();

			expect(store.has('offline_cache_w1')).toBe(false);
			expect(store.has('kiosk_cache_w1')).toBe(false);
			expect(store.has('kiosk_layout_w1')).toBe(false);
			expect(store.has('weddingdb_show_seat_numbers_w1')).toBe(false);
			expect(store.has('offline_queue_w1')).toBe(true);
		} finally { vi.unstubAllGlobals(); }
	});

	it('ignores an event older than the row on screen', async () => {
		const { initializeSSE, seedGuests, guestList } = await freshModule();
		initializeSSE(() => Promise.resolve([]));
		seedGuests([makeGuest({ id: 'g1', name: 'Newer', updatedAt: new Date('2026-01-01T10:00:00Z') })]);

		// A late/replayed event from before the write that is already shown.
		sseState.eventHandler!(makeEvent({ guest: { id: 'g1', name: 'Older', email: '', pax: 2, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: 't1', seatNum: 1, checkedInAt: null, angbaoAmt: null, giftItem: null, updatedAt: '2026-01-01T09:00:00Z' } }));
		expect(get(guestList)[0].name).toBe('Newer');

		sseState.eventHandler!(makeEvent({ guest: { id: 'g1', name: 'Newest', email: '', pax: 2, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: 't1', seatNum: 1, checkedInAt: null, angbaoAmt: null, giftItem: null, updatedAt: '2026-01-01T11:00:00Z' } }));
		expect(get(guestList)[0].name).toBe('Newest');
	});

	it('ignores an event published for another wedding', async () => {
		const { initializeSSE, seedGuests, guestList } = await freshModule();
		initializeSSE(() => Promise.resolve([]));
		seedGuests([makeGuest({ id: 'g1', name: 'Alice' })]);

		// A stream opened for another wedding must not touch this list.
		sseState.eventHandler!(makeEvent({ weddingId: '00000000-0000-0000-0000-000000000001', guest: { id: 'g1', name: 'Other', email: '', pax: 2, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: 't1', seatNum: 1, checkedInAt: null, angbaoAmt: null, giftItem: null } }));
		expect(get(guestList)[0].name).toBe('Alice');

		sseState.eventHandler!(makeEvent({ weddingId: WID, guest: { id: 'g1', name: 'Live', email: '', pax: 2, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: 't1', seatNum: 1, checkedInAt: null, angbaoAmt: null, giftItem: null } }));
		expect(get(guestList)[0].name).toBe('Live');
	});
});

describe('offline guest cache', () => {
	it('reads back what seedGuests cached without losing seat, dietary or angbao', async () => {
		const store = new Map<string, string>();
		vi.stubGlobal('localStorage', { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v), removeItem: (k: string) => void store.delete(k) });
		try {
			const { seedGuests, readCachedGuests } = await freshModule();
			seedGuests([makeGuest({ tableId: 't1', seatNumber: 3, dietaryRequirements: ['vegan'], angbaoAmount: 88, checkedIn: true, checkedInAt: new Date('2026-01-01T10:00:00Z') })]);

			const [cached] = readCachedGuests(WID) ?? [];
			expect(cached).toMatchObject({ tableId: 't1', seatNumber: 3, dietaryRequirements: ['vegan'], angbaoAmount: 88, checkedIn: true });
			expect(cached.checkedInAt).toBeInstanceOf(Date);
			expect(readCachedGuests('other')).toBeNull();
		} finally {
			vi.unstubAllGlobals();
		}
	});
});

describe('cache and queue replay', () => {
	it('caches the server rows, so a remount replays a queued check-in note once', async () => {
		const store = new Map<string, string>();
		vi.stubGlobal('localStorage', { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v), removeItem: (k: string) => void store.delete(k) });
		try {
			const { seedGuests, readCachedGuests, keepQueuedRows } = await freshModule();
			const queue = [{ op: 'checkin' as const, guestId: 'g1', payload: { notes: 'gift' } }, { op: 'checkout' as const, guestId: 'g1' }];
			seedGuests(keepQueuedRows([makeGuest({ notes: 'orig' })], queue));
			expect(readCachedGuests(WID)?.[0].notes).toBe('orig');

			// Remount while offline: initial load falls back to the cache.
			seedGuests(keepQueuedRows(readCachedGuests(WID)!, queue));
			expect(readCachedGuests(WID)?.[0].notes).toBe('orig');
			expect(get((await import('./guestEvents')).guestMap).get('g1')?.notes).toBe('orig\ngift');
		} finally {
			vi.unstubAllGlobals();
		}
	});

	it('warns about a full disk once when every offline copy write fails', async () => {
		vi.stubGlobal('localStorage', {
			getItem: () => null,
			setItem: (k: string) => { if (k.startsWith('offline_cache_')) throw new DOMException('full', 'QuotaExceededError'); },
			removeItem: () => {}
		});
		try {
			const { seedGuests } = await freshModule();
			const { addToast } = await import('#lib/stores/index.ts');
			seedGuests([makeGuest({ id: 'g1' })]);
			seedGuests([makeGuest({ id: 'g1' })]);
			expect(addToast).toHaveBeenCalledTimes(1);
			expect(addToast).toHaveBeenCalledWith('Offline copy not saved (device storage full)', 'error');
		} finally {
			vi.unstubAllGlobals();
		}
	});
});

describe('reload window', () => {
	const row = (name: string, at: string) => ({ id: 'g1', name, email: '', pax: 2, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: 't1', seatNum: 1, checkedInAt: null, angbaoAmt: null, giftItem: null, updatedAt: at });
	function deferred() {
		let resolve!: (v: Guest[]) => void;
		const promise = new Promise<Guest[]>((r) => (resolve = r));
		return { promise, resolve };
	}

	it('keeps events queued until the last of two concurrent reloads lands', async () => {
		const { initializeSSE, refreshGuests, guestList } = await freshModule();
		initializeSSE();
		const first = deferred(), second = deferred();
		const a = refreshGuests(() => first.promise, WID);
		const b = refreshGuests(() => second.promise, WID);

		first.resolve([makeGuest({ name: 'Snap A', updatedAt: new Date('2026-01-01T10:00:00Z') })]);
		await a;
		// The second reload is still in flight: this event must wait for it.
		sseState.eventHandler!(makeEvent({ guest: row('Live', '2026-01-01T11:00:00Z') }));
		expect(get(guestList)[0].name).toBe('Snap A');

		second.resolve([makeGuest({ name: 'Snap B', updatedAt: new Date('2026-01-01T10:30:00Z') })]);
		await b;
		expect(get(guestList)[0].name).toBe('Live');
	});

	it('an older reload landing after a newer one does not overwrite it', async () => {
		const { refreshGuests, guestList } = await freshModule();
		const first = deferred(), second = deferred();
		const a = refreshGuests(() => first.promise, WID);
		const b = refreshGuests(() => second.promise, WID);

		second.resolve([makeGuest({ name: 'Newer' })]);
		await b;
		first.resolve([makeGuest({ name: 'Older' })]);
		await a;
		expect(get(guestList)[0].name).toBe('Newer');
	});

	it('resyncs on the first connect too, not only on reconnects', async () => {
		const { initializeSSE, guestList } = await freshModule();
		initializeSSE(() => Promise.resolve([makeGuest({ name: 'Fresh' })]));

		sseState.statusHandler!('connected', false);
		await vi.waitFor(() => expect(get(guestList)[0]?.name).toBe('Fresh'));
	});
});

describe('drawer state on removal', () => {
	async function withDrawerOpen() {
		const mod = await freshModule();
		const stores = await import('#lib/stores/index.ts');
		mod.seedGuests([makeGuest({ id: 'g1' }), makeGuest({ id: 'g2' })]);
		stores.selectedGuest.set(get(mod.guestList)[0]);
		stores.isDrawerOpen.set(true);
		stores.drawerStartEditing.set(true);
		stores.drawerCreateMode.set(true);
		return { mod, stores };
	}

	it('clears the drawer when the selected guest is removed', async () => {
		const { mod, stores } = await withDrawerOpen();

		mod.removeGuest('g1', true);

		expect(get(stores.selectedGuest)).toBeNull();
		expect(get(stores.isDrawerOpen)).toBe(false);
		expect(get(stores.drawerStartEditing)).toBe(false);
		expect(get(stores.drawerCreateMode)).toBe(false);
	});

	it('leaves the drawer alone when a different guest is removed', async () => {
		const { mod, stores } = await withDrawerOpen();
		const selected = get(stores.selectedGuest);

		mod.removeGuest('g2');

		expect(get(stores.selectedGuest)).toBe(selected);
		expect(get(stores.isDrawerOpen)).toBe(true);
		expect(get(stores.drawerStartEditing)).toBe(true);
		expect(get(stores.drawerCreateMode)).toBe(true);
	});
});

describe('deleted guests', () => {
	const resp = (name: string, at: string) => ({ id: 'g1', weddingId: WID, name, email: '', pax: 2, rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: null, seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null, createdAt: '2026-01-01T00:00:00Z', updatedAt: at });

	it('a late response cannot bring back a guest the server deleted', async () => {
		const { seedGuests, removeGuest, applyGuestResponse, guestList } = await freshModule();
		seedGuests([makeGuest({ id: 'g1', updatedAt: new Date('2026-01-01T10:00:00Z') })]);

		removeGuest('g1', true);
		applyGuestResponse(resp('Late PUT', '2026-01-01T10:05:00Z'));
		expect(get(guestList)).toHaveLength(0);

		// A reseed keeps the tombstone: ids are final, so a slow PUT for the deleted
		// guest cannot re-insert it (only clearGuestStores drops the set).
		seedGuests([]);
		applyGuestResponse(resp('Back', '2026-01-01T10:06:00Z'));
		expect(get(guestList)).toHaveLength(0);
	});

	it('an offline delete can still be restored from a skipped sync', async () => {
		const { seedGuests, removeGuest, applyGuestResponse, guestList } = await freshModule();
		seedGuests([makeGuest({ id: 'g1' })]);

		removeGuest('g1');
		applyGuestResponse(resp('Restored', '2026-01-01T10:05:00Z'));
		expect(get(guestList).map((g) => g.name)).toEqual(['Restored']);
	});
});

describe('keepQueuedRows', () => {
	it('keeps optimistic rows for queued guests with the server updatedAt, reseeds the rest', async () => {
		const { seedGuests, patchGuest, removeGuest, keepQueuedRows } = await freshModule();
		seedGuests([makeGuest({ id: 'g1', name: 'A' }), makeGuest({ id: 'g2', name: 'B' }), makeGuest({ id: 'g3', name: 'C' })]);
		patchGuest('g1', { name: 'A local', updatedAt: new Date('2030-01-01T00:00:00Z') });
		removeGuest('g3');

		const serverAt = new Date('2026-01-01T10:00:00Z');
		const rows = keepQueuedRows(
			[makeGuest({ id: 'g1', name: 'A server', updatedAt: serverAt }), makeGuest({ id: 'g2', name: 'B server' }), makeGuest({ id: 'g3', name: 'C server' })],
			[{ op: 'update', guestId: 'g1', payload: { name: 'A local' } }, { op: 'delete', guestId: 'g3' }]
		);

		expect(rows.map((g) => g.name).sort()).toEqual(['A local', 'B server']);
		expect(rows.find((g) => g.id === 'g1')?.updatedAt).toEqual(serverAt);
	});

	it('replays a later queued edit when the store row was reverted by a skipped serverRecord', async () => {
		const { seedGuests, keepQueuedRows } = await freshModule();
		seedGuests([makeGuest({ id: 'g1', name: 'Other device', tableId: 't1' })]);
		const rows = keepQueuedRows(
			[makeGuest({ id: 'g1', name: 'Other device', tableId: 't1' })],
			[{ op: 'update', guestId: 'g1', payload: { tableId: 't2' } }]
		);
		expect(rows[0]).toMatchObject({ name: 'Other device', tableId: 't2' });
	});

	it('replays queued edits onto fetched rows when the store is empty (after a reload)', async () => {
		const { keepQueuedRows } = await freshModule();
		const serverAt = new Date('2026-01-01T10:00:00Z');
		const rows = keepQueuedRows(
			[
				makeGuest({ id: 'g1', name: 'A', updatedAt: serverAt }),
				makeGuest({ id: 'g2', name: 'B', notes: 'old' }),
				makeGuest({ id: 'g3', name: 'C' }),
				makeGuest({ id: 'g4', name: 'D', checkedIn: true, checkedInAt: serverAt }),
				// The offline cache already holds this queued check-in.
				makeGuest({ id: 'g6', name: 'F', checkedIn: true, checkedInAt: serverAt, notes: 'old\narrived' })
			],
			[
				{ op: 'update', guestId: 'g1', payload: { name: 'A local', tableId: null } },
				{ op: 'checkin', guestId: 'g2', payload: { notes: 'arrived' } },
				{ op: 'delete', guestId: 'g3' },
				{ op: 'checkout', guestId: 'g4' },
				{ op: 'create', guestId: 'g5', payload: { name: 'E new', pax: 3, rsvp: 'pending', isVip: false, notes: '', dietary: [] } },
				{ op: 'update', guestId: 'g5', payload: { pax: 4 } },
				{ op: 'checkin', guestId: 'g6', payload: { notes: 'arrived' } }
			]
		);

		const byId = new Map(rows.map((g) => [g.id, g]));
		expect([...byId.keys()].sort()).toEqual(['g1', 'g2', 'g4', 'g5', 'g6']);
		expect(byId.get('g6')?.notes).toBe('old\narrived');
		expect(byId.get('g1')).toMatchObject({ name: 'A local', tableId: null, updatedAt: serverAt });
		expect(byId.get('g2')).toMatchObject({ checkedIn: true, rsvp: 'confirmed', notes: 'old\narrived' });
		expect(byId.get('g4')).toMatchObject({ checkedIn: false, checkedInAt: undefined });
		// A create the server has not seen has no server stamp to compare against.
		expect(byId.get('g5')).toMatchObject({ name: 'E new', pax: 4, rsvp: 'pending', updatedAt: undefined });
	});
});

describe('guest load state', () => {
	it('starts loading, turns ready on a seed and error on a failed load', async () => {
		const { guestLoadState, seedGuests, refreshGuests } = await freshModule();
		expect(get(guestLoadState)).toBe('loading');

		seedGuests([makeGuest({ id: 'g1' })]);
		expect(get(guestLoadState)).toBe('ready');

		await expect(refreshGuests(() => Promise.reject(new Error('offline')), WID)).rejects.toThrow('offline');
		expect(get(guestLoadState)).toBe('error');
	});

	it('a successful reload clears an earlier error', async () => {
		const { guestLoadState, refreshGuests } = await freshModule();
		await expect(refreshGuests(() => Promise.reject(new Error('offline')), WID)).rejects.toThrow('offline');
		expect(get(guestLoadState)).toBe('error');

		await refreshGuests(() => Promise.resolve([makeGuest({ id: 'g1' })]), WID);
		expect(get(guestLoadState)).toBe('ready');
	});

	it('a failed resync after a seeded load keeps ready and the list', async () => {
		const { guestLoadState, refreshGuests, guestList } = await freshModule();
		await refreshGuests(() => Promise.resolve([makeGuest({ id: 'g1', name: 'Alice' })]), WID);
		expect(get(guestLoadState)).toBe('ready');

		await expect(refreshGuests(() => Promise.reject(new Error('offline')), WID)).rejects.toThrow('offline');
		expect(get(guestLoadState)).toBe('ready');
		expect(get(guestList).map(g => g.name)).toEqual(['Alice']);
	});

	it('retry after a failed seed shows loading, then ready', async () => {
		const { guestLoadState, refreshGuests } = await freshModule();
		await expect(refreshGuests(() => Promise.reject(new Error('offline')), WID)).rejects.toThrow('offline');
		expect(get(guestLoadState)).toBe('error');

		let land: (guests: Guest[]) => void = () => {};
		const pending = refreshGuests(() => new Promise<Guest[]>((resolve) => { land = resolve; }), WID);
		expect(get(guestLoadState)).toBe('loading');

		land([makeGuest({ id: 'g1' })]);
		await pending;
		expect(get(guestLoadState)).toBe('ready');
	});

	describe('SSE connect resync', () => {
		it('skips the first connect once seeded but always resyncs a reconnect', async () => {
			const { initializeSSE, refreshGuests } = await freshModule();
			const resync = vi.fn(() => Promise.resolve([makeGuest({ id: 'g1' })]));
			initializeSSE(resync);

			sseState.statusHandler!('connected', false);
			await vi.waitFor(() => expect(resync).toHaveBeenCalledTimes(1));

			// Seed landed, so a plain first-connect status must not start a second chain.
			await refreshGuests(resync, WID);
			sseState.statusHandler!('connected', false);
			await Promise.resolve();
			expect(resync).toHaveBeenCalledTimes(2);

			sseState.statusHandler!('connected', true);
			await vi.waitFor(() => expect(resync).toHaveBeenCalledTimes(3));
		});
	});

	it('clearGuestStores goes back to loading', async () => {
		const { guestLoadState, seedGuests, clearGuestStores } = await freshModule();
		seedGuests([makeGuest({ id: 'g1' })]);
		clearGuestStores();
		expect(get(guestLoadState)).toBe('loading');
	});
});

describe('tables event', () => {
	it('bumps tablesRevision and calls the tables callback without adding a guest', async () => {
		const { initializeSSE, seedGuests, tablesRevision, guestList } = await freshModule();
		const onTablesChanged = vi.fn();
		initializeSSE(() => Promise.resolve([]), onTablesChanged);
		seedGuests([makeGuest({ id: 'g1' })]);
		const before = get(tablesRevision);

		sseState.eventHandler!({ type: 'tables', weddingId: WID });

		expect(get(tablesRevision)).toBe(before + 1);
		expect(onTablesChanged).toHaveBeenCalledTimes(1);
		expect(get(guestList)).toHaveLength(1);
	});

	it('lands while a guest seed is in flight instead of queueing as a guest event', async () => {
		const { initializeSSE, refreshGuests, tablesRevision } = await freshModule();
		const onTablesChanged = vi.fn();
		initializeSSE(() => Promise.resolve([]), onTablesChanged);
		let land: (guests: Guest[]) => void = () => {};
		const pending = refreshGuests(() => new Promise<Guest[]>((resolve) => { land = resolve; }), WID);

		const before = get(tablesRevision);
		sseState.eventHandler!({ type: 'tables', weddingId: WID });
		expect(get(tablesRevision)).toBe(before + 1);
		expect(onTablesChanged).toHaveBeenCalledTimes(1);

		land([]);
		await pending;
	});
});

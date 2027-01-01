import { writable, get } from 'svelte/store';
import { selectedGuest, isDrawerOpen, drawerStartEditing, drawerCreateMode, addToast } from '#lib/stores/index.ts';
import { connectSSE, disconnectSSE, type GuestEvent } from '#lib/api/sse.ts';
import { weddingId } from '#lib/stores/weddingId.ts';
import type { Guest } from '#lib/types/index.ts';
import { applyGuestPatch, reviveGuest, toGuest, type GuestFields, type GuestRow } from '#lib/utils/guestTransform.ts';
import type { GuestResponse } from '#lib/api/guests.ts';
import type { QueuedMutation } from '#lib/offline/queue.ts';

// All guests for the current wedding, kept in sync via SSE.
export const guestList = writable<Guest[]>([]);

// Quick lookup by guest ID.
export const guestMap = writable<Map<string, Guest>>(new Map());

// Table occupancy: tableId -> total pax seated.
export const tableOccupancy = writable<Map<string, number>>(new Map());

// Whether the current wedding's guest list has been seeded: pages show a loading
// row instead of the empty state while the layout's async seed is still running.
export const guestLoadState = writable<'loading' | 'ready' | 'error'>('loading');

// Bumped when this wedding's tables or layout change on another device.
// Layout data is not guest data: pages reload it themselves on this counter.
export const tablesRevision = writable(0);

export function bumpTablesRevision() {
	tablesRevision.update((n) => n + 1);
}

// The newest server timestamp seen per guest. Comparisons use this, not the
// guest row: an offline optimistic patch stamps the local clock, and a fast
// clock there must not make every later server event look stale.
const serverUpdatedAt = new Map<string, Date>();
// Guests the server confirmed deleted. A PUT answered after the delete must not
// bring the row back. An offline delete is not listed: a losing one is restored.
const deleted = new Set<string>();

const CACHE_PREFIX = 'offline_cache_';
// Also cleared on sign-out / account switch: the kiosk's public guest list, its
// cached hall layout, and the per-wedding seat-number flag.
const CLEARED_PREFIXES = [CACHE_PREFIX, 'kiosk_cache_', 'kiosk_layout_', 'weddingdb_show_seat_numbers_'];

let initialized = false;
// One toast per session: a full disk rejects every seed the same way.
let warnedQuota = false;
// Keyed by wedding: a slow fetch for wedding A must not open or close the
// seeding window of the wedding the user switched to.
// Counts reloads in flight: the window closes when the last one lands, so an
// older fetch landing second cannot overwrite events applied after the first.
const syncing = new Map<string, number>();
const queuedEvents = new Map<string, GuestEvent[]>();
let resync: (() => Promise<Guest[]>) | undefined;
// Bumped by clearGuestStores: a reload begun before it must not close a window
// opened after it.
let epoch = 0;
// Order of reload starts, and the newest start seeded per wedding.
let fetchSeq = 0;
const seededSeq = new Map<string, number>();

function beginSync(wid: string) {
	syncing.set(wid, (syncing.get(wid) ?? 0) + 1);
	queuedEvents.set(wid, queuedEvents.get(wid) ?? []);
}

/** Close one reload; true when it was the last one in flight. */
function leaveSync(wid: string): boolean {
	const left = (syncing.get(wid) ?? 1) - 1;
	if (left > 0) {
		syncing.set(wid, left);
		return false;
	}
	syncing.delete(wid);
	return true;
}

function endSync(wid: string) {
	if (!leaveSync(wid)) return;
	const pending = queuedEvents.get(wid) ?? [];
	queuedEvents.delete(wid);
	pending.forEach(handleGuestEvent);
}

function dropSync(wid: string) {
	if (leaveSync(wid)) queuedEvents.delete(wid);
}

/**
 * Initialize the SSE connection and start handling events.
 * Call once from the wedding layout. Returns a cleanup function.
 */
export function initializeSSE(onResync?: () => Promise<Guest[]>, onTablesChanged?: () => void): (() => void) | undefined {
	if (initialized) return undefined;
	initialized = true;
	resync = onResync;

	const wid = get(weddingId);
	if (!wid) {
		initialized = false;
		return undefined;
	}

	const client = connectSSE(wid);
	const unsubscribeStatus = client.onStatus((status, reconnect) => {
		if (status !== 'connected' || !resync) return;
		// The first connect resyncs only while no seed has landed: events published
		// between the list fetch and this subscription never reach the stream. Once
		// seeded, that fetch would be a duplicate chain able to overwrite a good
		// list with an error.
		if (reconnect || !seededSeq.has(wid)) refreshGuests(resync, wid).catch(() => {});
	});
	const unsubscribe = client.onEvent((event: GuestEvent) => {
		// Another wedding's stream (kiosk tab, slow switch): its layout must not
		// reload this one's pages.
		if (event.weddingId && event.weddingId !== get(weddingId)) return;
		// Tables and layout: no guest row to apply, and it must land even while a
		// guest seed is in flight, so it never enters the guest queue.
		if (event.type === 'tables') {
			bumpTablesRevision();
			onTablesChanged?.();
			return;
		}
		if (syncing.has(wid)) {
			const queue = queuedEvents.get(wid) ?? [];
			queue.push(event);
			queuedEvents.set(wid, queue);
		} else handleGuestEvent(event);
	});

	return () => {
		unsubscribe();
		unsubscribeStatus();
		disconnectSSE();
		initialized = false;
		// Leaving a wedding must not leave its guests on screen for the next one.
		clearGuestStores();
		resync = undefined;
	};
}

/**
 * Run a full fetch+seed inside the syncing window: SSE events that arrive
 * mid-fetch are queued and replayed after the seed lands instead of being
 * clobbered by it. Use for manual refreshes outside of initializeSSE
 * (e.g. the wedding layout's online/visibility sync).
 */
export async function refreshGuests(fetchFn: () => Promise<Guest[]>, wid = get(weddingId)): Promise<Guest[]> {
	// Retrying after a failed seed: show the spinner, not the stale error panel.
	if (!seededSeq.has(wid)) guestLoadState.set('loading');
	beginSync(wid);
	const started = ++fetchSeq;
	const startEpoch = epoch;
	try {
		const guests = await fetchFn();
		// The stores were cleared meanwhile, and this reload's window with them.
		if (startEpoch !== epoch) return guests;
		// A reload that started before the last seeded one holds an older snapshot.
		if (started < (seededSeq.get(wid) ?? 0)) endSync(wid);
		else {
			seededSeq.set(wid, started);
			seedGuests(guests, wid);
		}
		return guests;
	} catch (e) {
		// Abandon the window; replay anything that queued up meanwhile.
		if (startEpoch === epoch) {
			// A seeded list stays usable: a failed resync after a stream drop must
			// not put an error banner over guests that are already on screen.
			if (!seededSeq.has(wid)) guestLoadState.set('error');
			endSync(wid);
		}
		throw e;
	}
}

/**
 * Seed the stores with the initial guest list (called after first fetch).
 * Rows fetched for another wedding are dropped, and the cache is written under
 * the wedding the fetch was for, not the one selected when it finished.
 */
export function seedGuests(guests: Guest[], wid = get(weddingId)) {
	if (wid !== get(weddingId)) {
		// A load that started for another wedding: drop the rows and only close
		// that wedding's window. Closing the current one would leave its later
		// events queued forever.
		dropSync(wid);
		return;
	}
	guestList.set(guests);
	guestLoadState.set('ready');
	const map = new Map<string, Guest>();
	serverUpdatedAt.clear();
	// The delete tombstone survives a reseed: ids are final, and a slow PUT for a
	// guest deleted meanwhile must not re-insert it (clearGuestStores drops it).
	for (const g of guests) {
		map.set(g.id, g);
		if (g.updatedAt) serverUpdatedAt.set(g.id, g.updatedAt);
	}
	guestMap.set(map);
	recalculateOccupancy();
	// cache for offline reads: server rows, so the next load replays the queue once
	try {
		if (wid) localStorage.setItem(CACHE_PREFIX + wid, JSON.stringify(serverRows.get(guests) ?? guests));
	} catch {
		// No storage at all (SSR) is not a full disk; a full disk costs the offline copy only.
		if (typeof localStorage !== 'undefined' && !warnedQuota) {
			warnedQuota = true;
			addToast('Offline copy not saved (device storage full)', 'error');
		}
	}
	if (syncing.has(wid)) endSync(wid);
}

function cacheKey(wid: string) { return CACHE_PREFIX + wid; }

/** The last seeded guest list for `wid`, or null. Rows are app-shaped `Guest`s: only dates need reviving. */
export function readCachedGuests(wid: string): Guest[] | null {
	try {
		const cached = JSON.parse(localStorage.getItem(cacheKey(wid)) || 'null');
		return cached ? (cached as Guest[]).map(reviveGuest) : null;
	} catch {
		return null;
	}
}

/** Empty the guest stores without touching the offline cache. Used when leaving a wedding. */
export function clearGuestStores() {
	epoch++;
	syncing.clear();
	queuedEvents.clear();
	seededSeq.clear();
	serverUpdatedAt.clear();
	deleted.clear();
	guestList.set([]);
	guestMap.set(new Map());
	tableOccupancy.set(new Map());
	guestLoadState.set('loading');
	selectedGuest.set(null);
}

/**
 * Drop every cached guest list (they hold emails, notes and angbao amounts),
 * along with the kiosk's cached guest list/layout and seat-number flags.
 * Queued edits are kept: they belong to the offline queue, not the cache.
 */
export function clearGuestCaches() {
	try {
		// Collect first: removing while walking the keys would skip entries.
		const keys: string[] = [];
		for (let i = 0; i < localStorage.length; i++) {
			const k = localStorage.key(i);
			if (k && CLEARED_PREFIXES.some((p) => k.startsWith(p))) keys.push(k);
		}
		keys.forEach((k) => localStorage.removeItem(k));
	} catch {}
}

/** One wedding's cached guest list. Deleting a wedding must not cost the others theirs. */
export function clearGuestCache(wid: string) {
	try { localStorage.removeItem(cacheKey(wid)); } catch {}
}

function handleGuestEvent(event: GuestEvent) {
	// Another wedding's stream (kiosk tab, slow switch): its rows must not land here.
	if (event.weddingId && event.weddingId !== get(weddingId)) return;
	const { type, guest: guestData } = event;
	if (!guestData) return;
	const incoming = toGuest(guestData);
	// A delete is published with the row fetched before deletion, so its
	// timestamp can trail an update already applied here. Deletes win anyway:
	// comparing first would drop the delete and leave a ghost row.
	if (type === 'delete') return removeGuest(incoming.id, true);
	// Ids are final: an update published before the delete but delivered after it must not revive the row.
	if (deleted.has(incoming.id)) return;
	// The server's per-column rule already picked the winner; an event older
	// than the newest server row this device has seen is a late or replayed one
	// and must not undo it. Compare server time, never the local optimistic stamp.
	const seen = serverUpdatedAt.get(incoming.id);
	if (seen && incoming.updatedAt && incoming.updatedAt < seen) return;
	if (incoming.updatedAt) serverUpdatedAt.set(incoming.id, incoming.updatedAt);
	upsertGuest(incoming);
}

function recalculateOccupancy() {
	const occ = new Map<string, number>();
	for (const g of get(guestList)) {
		if (g.tableId) occ.set(g.tableId, (occ.get(g.tableId) || 0) + g.pax);
	}
	tableOccupancy.set(occ);
}

/** Move one guest's pax between tables in place, so a live update costs O(1). */
function adjustOccupancy(previous: Guest | undefined, next: Guest | undefined) {
	if (previous?.tableId === next?.tableId && previous?.pax === next?.pax) return;
	tableOccupancy.update((occ) => {
		if (previous?.tableId) {
			const left = (occ.get(previous.tableId) ?? 0) - previous.pax;
			if (left > 0) occ.set(previous.tableId, left);
			else occ.delete(previous.tableId);
		}
		if (next?.tableId) occ.set(next.tableId, (occ.get(next.tableId) ?? 0) + next.pax);
		return occ;
	});
}

/**
 * Cheap belt-and-brace: after a mutation API call succeeds, merge the server
 * response into the stores. SSE normally delivers the event first, so this is
 * usually a same-state replace; it only heals gaps when an event was dropped
 * (SSE hiccup, reconnect race) instead of waiting for a manual refresh.
 */
export function applyGuestResponse(resp: GuestResponse) {
	const guest = toGuest(resp);
	if (deleted.has(guest.id)) return;
	// A slow PUT response can land after a newer SSE event or response. Skip it
	// so it cannot regress the row or the watermark.
	const seen = serverUpdatedAt.get(guest.id);
	if (seen && guest.updatedAt && guest.updatedAt < seen) return;
	if (guest.updatedAt) serverUpdatedAt.set(guest.id, guest.updatedAt);
	upsertGuest(guest);
}

/** The newest server updatedAt seen for a guest, in ms. Lets a 204 mutation tell
 * whether an SSE echo already landed while it was in flight. */
export function serverStamp(id: string): number | undefined {
	return serverUpdatedAt.get(id)?.getTime();
}

/**
 * A reseed list with the remaining queue replayed onto the fetched rows, so a
 * reseed does not hide edits that have not synced and the queued badge never
 * counts edits nobody can see. Replaying onto the server row, not the store
 * row, also keeps a later queued edit when an earlier one came back skipped
 * with the server's row. The server updatedAt is kept for the staleness check.
 */
export function keepQueuedRows(list: Guest[], queue: Pick<QueuedMutation, 'op' | 'guestId' | 'payload'>[]): Guest[] {
	if (!queue.length) return list;
	const rows = new Map(list.map((g) => [g.id, g]));
	for (const m of queue) {
		const row = replayMutation(rows.get(m.guestId), m);
		if (row) rows.set(m.guestId, row);
		else rows.delete(m.guestId);
	}
	const replayed = [...rows.values()];
	serverRows.set(replayed, list);
	return replayed;
}

// A replayed list to the server rows it came from. seedGuests caches those: a
// cache holding the replay would get a check-in note appended again on each load.
const serverRows = new WeakMap<Guest[], Guest[]>();

// Mirrors optimisticPatch in api/guests.ts. Keeps the row's server updatedAt.
function replayMutation(g: Guest | undefined, m: Pick<QueuedMutation, 'op' | 'guestId' | 'payload'>): Guest | undefined {
	const p = (m.payload ?? {}) as GuestFields;
	if (m.op === 'delete') return undefined;
	if (m.op === 'create') return g ? applyGuestPatch(g, p) : { ...toGuest({ ...p, id: m.guestId } as GuestRow), updatedAt: undefined };
	if (!g) return undefined;
	if (m.op === 'update') return applyGuestPatch(g, p);
	if (m.op === 'checkout') return { ...g, checkedIn: false, checkedInAt: undefined };
	// Already in: the server skips this check-in too, and the cache may hold its note.
	if (g.checkedIn) return g;
	const added = p.notes?.trim();
	const notes = added ? (g.notes ? `${g.notes}\n${added}` : added) : undefined;
	return { ...applyGuestPatch(g, { ...p, notes }), checkedIn: true, checkedInAt: new Date(), rsvp: 'confirmed' };
}

/** Patch a guest through the store so guestList and guestMap keep the same
 * object. Writing guestList alone leaves guestMap stale and `removeGuest`
 * cannot find the row. */
export function patchGuest(id: string, patch: Partial<Guest>) {
	const current = get(guestMap).get(id);
	if (current) upsertGuest({ ...current, ...patch });
}

/** Inserts or replaces a guest in every store. Keeps createdAt, and pinyin when the new row lacks it. */
export function upsertGuest(guest: Guest) {
	const previous = get(guestMap).get(guest.id);
	if (previous) {
		guest.createdAt = previous.createdAt;
		guest.pinyin ??= previous.pinyin;
	}
	// Mutate the arrays and maps in place: a bulk import delivers one event per
	// guest, and a copy per event makes the whole import quadratic.
	guestList.update((list) => {
		const idx = previous ? list.indexOf(previous) : -1;
		if (idx < 0) list.push(guest);
		else list[idx] = guest;
		return list;
	});
	guestMap.update((map) => {
		map.set(guest.id, guest);
		return map;
	});
	adjustOccupancy(previous, guest);

	// If the drawer is showing this guest, update it live.
	const current = get(selectedGuest);
	if (current?.id === guest.id) selectedGuest.set(guest);
}

/** `confirmed`: the server deleted it, so a late response must not restore it. */
export function removeGuest(id: string, confirmed = false) {
	if (confirmed) deleted.add(id);
	// A guest deleted on another device must not stay in the open drawer: Save,
	// Check In and Unassign on it would answer 404.
	if (get(selectedGuest)?.id === id) {
		selectedGuest.set(null);
		isDrawerOpen.set(false);
		drawerStartEditing.set(false);
		drawerCreateMode.set(false);
	}
	const previous = get(guestMap).get(id);
	if (!previous) return;
	guestList.update((list) => {
		const idx = list.indexOf(previous);
		if (idx >= 0) list.splice(idx, 1);
		return list;
	});
	guestMap.update((map) => {
		map.delete(id);
		return map;
	});
	serverUpdatedAt.delete(id);
	adjustOccupancy(previous, undefined);
}

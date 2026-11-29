import { apiFetch, isNetworkError } from './client';
import { get } from 'svelte/store';
import { weddingId as currentWeddingId } from '#lib/stores/weddingId.ts';
import { applyGuestResponse, guestMap, removeGuest, serverStamp, upsertGuest } from '#lib/stores/guestEvents.ts';
import { enqueue, enqueueBatch, getQueue, type SyncOp } from '#lib/offline/queue.ts';
import { applyGuestPatch, toGuest, type GuestFields } from '#lib/utils/guestTransform.ts';
import { LIMITS } from '#lib/utils/limits.ts';

function isOffline() {
	return typeof navigator !== 'undefined' && !navigator.onLine;
}
// A guest whose create is still queued is not on the server: an online request
// for it would answer 404, so its edits join the queue behind the create.
function mustQueue(weddingId: string, guestId: string) {
	return isOffline() || getQueue(weddingId).some((m) => m.op === 'create' && m.guestId === guestId);
}
export function genId(): string {
	// Built by hand: randomUUID needs a secure context (plain-HTTP LAN). RFC 4122 v4 bits.
	const b = crypto.getRandomValues(new Uint8Array(16));
	b[6] = (b[6] & 0x0f) | 0x40;
	b[8] = (b[8] & 0x3f) | 0x80;
	// Unpadded base64url, the form the server echoes ids in: a hyphenated id would
	// key the local row apart from the server's copy of the same guest.
	return btoa(String.fromCharCode(...b)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}
function nowIso() { return new Date().toISOString(); }
// The queued replay's id, sent with the online write so the server records it in
// the same transaction. If that write landed and only its response was lost, the
// replay is a no-op instead of landing later at the pre-attempt client time.
function mutationHeaders(mutationId: string) { return { 'X-Mutation-Id': mutationId }; }
// The server stamp read before the online attempt: a write from another device
// that lands while the request hangs must not become the queued edit's base.
function baseStamp(guestId: string) { const t = serverStamp(guestId); return t != null ? new Date(t).toISOString() : null; }
// A slow response for a wedding the user has left must not land in the current one.
function applyIfCurrent(wid: string, resp: GuestResponse) {
	if (wid === get(currentWeddingId)) applyGuestResponse(resp);
}
function optimisticPatch(op: SyncOp, guestId: string, data: GuestFields = {}) {
	if (op === 'delete') return removeGuest(guestId);
	const g = get(guestMap).get(guestId);
	if (!g) return;
	const now = new Date();
	if (op === 'update') upsertGuest({ ...applyGuestPatch(g, data), updatedAt: now });
	else if (op === 'checkout') upsertGuest({ ...g, checkedIn: false, checkedInAt: undefined, updatedAt: now });
	else if (op === 'checkin') {
		// Check-in notes are appended server-side, so mirror the append here.
		const added = data.notes?.trim();
		const notes = added ? (g.notes ? `${g.notes}\n${added}` : added) : undefined;
		upsertGuest({ ...applyGuestPatch(g, { ...data, notes }), checkedIn: true, checkedInAt: now, rsvp: 'confirmed', updatedAt: now });
	}
}

// How a write landed: 'applied' when the server took it, 'queued' when it went
// to the offline queue, so a caller can stop claiming success for queued work.
export type WriteStatus = 'applied' | 'queued';

export class ConflictError extends Error {
	constructor(message: string) {
		super(message);
		this.name = 'ConflictError';
	}
}

export interface GuestImportData {
  // Client-minted so a retried import skips rows the first attempt wrote.
  id?: string;
  name: string;
  email?: string;
  pax?: number;
  rsvp?: string;
  isVip?: boolean;
  notes?: string;
  dietary?: string[];
  table?: string;
  seat?: number;
  tableId?: string;
  seatNum?: number;
}

export interface GuestResponse {
	id: string;
	weddingId: string;
	name: string;
	pinyin?: string;
	email: string;
	pax: number;
	rsvp: string;
	isVip: boolean;
	notes: string;
	dietary: string[];
	tableId: string | null;
	seatNum: number | null;
	checkedInAt: string | null;
	angbaoAmt: number | null;
	giftItem: string | null;
	createdAt: string;
	updatedAt: string;
}

export interface GuestCreateData {
	/** Client-minted UUID: a retried POST returns the existing guest instead of a duplicate. */
	id?: string;
	name: string;
	email?: string;
	pax: number;
	rsvp: string;
	isVip: boolean;
	notes: string;
	dietary: string[];
	tableId?: string | null;
	seatNum?: number | null;
	angbaoAmt?: number | null;
	giftItem?: string | null;
}

export async function listGuests(weddingId: string, opts?: { limit?: number; cursor?: string }): Promise<{ guests: GuestResponse[]; total: number; nextCursor: string | null }> {
	const params = new URLSearchParams();
	if (opts?.limit) params.set('limit', String(opts.limit));
	if (opts?.cursor) params.set('cursor', opts.cursor);
	const qs = params.toString();
	const res = await apiFetch(`/api/weddings/${weddingId}/guests${qs ? '?' + qs : ''}`);
	if (!res.ok) throw new Error(await errorMessage(res, 'Failed to list guests'));
	return res.json();
}

async function fetchAllGuestsUnshared(weddingId: string): Promise<GuestResponse[]> {
	const all: GuestResponse[] = [];
	let cursor: string | undefined;
	do {
		const page = await listGuests(weddingId, { limit: 100, cursor });
		all.push(...page.guests);
		cursor = page.nextCursor ?? undefined;
	} while (cursor);
	return all;
}

// The layout's seed and the SSE first-connect resync both run on mount: one
// request chain per wedding serves both, so 1,000 guests cost 10 pages, not 20.
const inflightFetches = new Map<string, Promise<GuestResponse[]>>();

export function fetchAllGuests(weddingId: string, opts: { shared?: boolean } = {}): Promise<GuestResponse[]> {
	// Import headcount needs the server's truth, not a chain that started earlier.
	if (opts.shared === false) return fetchAllGuestsUnshared(weddingId);
	const shared = inflightFetches.get(weddingId) ?? fetchAllGuestsUnshared(weddingId);
	inflightFetches.set(weddingId, shared);
	const clear = () => { if (inflightFetches.get(weddingId) === shared) inflightFetches.delete(weddingId); };
	// Both outcomes clear the slot; a rejection stays a rejection for every caller.
	void shared.then(clear, clear);
	return shared;
}

// errorMessage keeps the server's title (seat overlap, cap) so a rejected save
// says why, not just the status.
async function errorMessage(res: Response, fallback: string): Promise<string> {
	const err = await res.json().catch(() => null);
	return err?.title || `${fallback}: ${res.status}`;
}

export async function getGuest(weddingId: string, guestId: string): Promise<GuestResponse> {
	const res = await apiFetch(`/api/weddings/${weddingId}/guests/${guestId}`);
	if (!res.ok) throw new Error(await errorMessage(res, 'Failed to get guest'));
	return res.json();
}

export async function createGuest(weddingId: string, data: GuestCreateData): Promise<{ guest: GuestResponse; status: WriteStatus }> {
	// One id for the POST and its queued fallback: if the POST landed but the
	// response was lost, the replay merges into that guest instead of duplicating it.
	const id = genId();
	// One mutation id for the POST and its queued fallback, recorded server-side:
	// the replay of a landed POST is then a no-op.
	const mutationId = genId();
	// Stamped before the attempt: a timed-out POST that landed must not replay as newer.
	const clientUpdatedAt = nowIso();
	try {
		const res = await apiFetch(`/api/weddings/${weddingId}/guests`, { method: 'POST', headers: mutationHeaders(mutationId), body: JSON.stringify({ ...data, id }) });
		if (!res.ok) throw new Error(await errorMessage(res, 'Failed to create guest'));
		const resp: GuestResponse = await res.json();
		applyIfCurrent(weddingId, resp);
		return { guest: resp, status: 'applied' };
	} catch (e) {
		if (isNetworkError(e)) {
			enqueue(weddingId, { mutationId, op: 'create', guestId: id, clientUpdatedAt, payload: data as unknown as Record<string, unknown> });
			const now = nowIso();
			const resp: GuestResponse = { id, weddingId, name: data.name, email: data.email || '', pax: data.pax, rsvp: data.rsvp, isVip: data.isVip, notes: data.notes, dietary: data.dietary, tableId: data.tableId ?? null, seatNum: data.seatNum ?? null, checkedInAt: null, angbaoAmt: data.angbaoAmt ?? null, giftItem: data.giftItem ?? null, createdAt: now, updatedAt: now };
			// Local clock, not a server timestamp: insert without seeding the
			// staleness watermark, or a fast clock would discard real server rows.
			// Only into its own wedding's store: a create that timed out while the
			// user switched weddings must not show up as a phantom guest elsewhere.
			if (weddingId === get(currentWeddingId)) upsertGuest(toGuest(resp));
			return { guest: resp, status: 'queued' };
		}
		throw e;
	}
}

/** Offline echo of an update, merged from the optimistic store entry so fields
 * the patch did not carry keep their current values. */
function offlineGuestResponse(weddingId: string, guestId: string): GuestResponse | null {
	const g = get(guestMap).get(guestId);
	if (!g) return null;
	return {
		id: g.id, weddingId, name: g.name, pinyin: g.pinyin, email: g.email ?? '',
		pax: g.pax, rsvp: g.rsvp, isVip: g.isVip, notes: g.notes,
		dietary: g.dietaryRequirements, tableId: g.tableId, seatNum: g.seatNumber,
		checkedInAt: g.checkedInAt ? g.checkedInAt.toISOString() : null,
		angbaoAmt: g.angbaoAmount ?? null, giftItem: g.giftItem ?? null,
		createdAt: g.createdAt.toISOString(), updatedAt: g.updatedAt?.toISOString() ?? nowIso(),
	};
}

export async function updateGuest(weddingId: string, guestId: string, data: Partial<GuestCreateData>): Promise<{ guest: GuestResponse | null; status: WriteStatus }> {
	const clientUpdatedAt = nowIso();
	const baseUpdatedAt = baseStamp(guestId);
	// One id for the PUT and its queued fallback: the server records it with the
	// write, so a PUT that landed with a lost response is not re-applied on replay.
	const mutationId = genId();
	const doQueue = () => { enqueue(weddingId, { mutationId, op: 'update', guestId, clientUpdatedAt, baseUpdatedAt, payload: data as unknown as Record<string, unknown> }); optimisticPatch('update', guestId, data); };
	if (mustQueue(weddingId, guestId)) { doQueue(); return { guest: offlineGuestResponse(weddingId, guestId), status: 'queued' }; }
	try {
		const res = await apiFetch(`/api/weddings/${weddingId}/guests/${guestId}`, { method: 'PUT', headers: mutationHeaders(mutationId), body: JSON.stringify(data) });
		if (!res.ok) throw new Error(await errorMessage(res, 'Failed to update guest'));
		const resp: GuestResponse = await res.json();
		applyIfCurrent(weddingId, resp);
		return { guest: resp, status: 'applied' };
	} catch (e) {
		if (isNetworkError(e)) { doQueue(); return { guest: offlineGuestResponse(weddingId, guestId), status: 'queued' }; }
		throw e;
	}
}

// deleteGuest reports how the delete landed: 'deleted' when the server took it,
// 'queued' when it went to the offline queue. Anything else throws. Callers
// that do not care can ignore the value.
export async function deleteGuest(weddingId: string, guestId: string): Promise<'deleted' | 'queued'> {
	const clientUpdatedAt = nowIso();
	const baseUpdatedAt = baseStamp(guestId);
	// One id for the DELETE and its queued fallback, recorded server-side: a
	// delete that landed with a lost response is not replayed.
	const mutationId = genId();
	const doQueue = (): 'queued' => { enqueue(weddingId, { mutationId, op: 'delete', guestId, clientUpdatedAt, baseUpdatedAt }); optimisticPatch('delete', guestId); return 'queued'; };
	if (mustQueue(weddingId, guestId)) return doQueue();
	try {
		const res = await apiFetch(`/api/weddings/${weddingId}/guests/${guestId}`, { method: 'DELETE', headers: mutationHeaders(mutationId) });
		if (!res.ok) throw new Error(await errorMessage(res, 'Failed to delete guest'));
		// Don't wait for the SSE echo: the row is gone from every store now.
		removeGuest(guestId, true);
		return 'deleted';
	} catch (e) {
		if (isNetworkError(e)) return doQueue();
		throw e;
	}
}

/** Offline bulk delete: one queue write for the whole selection instead of a full
 * queue rewrite per guest. Returns how many were queued. */
export async function queueDeleteGuests(weddingId: string, guestIds: string[]): Promise<number> {
	if (!guestIds.length) return 0;
	const clientUpdatedAt = nowIso();
	await enqueueBatch(
		weddingId,
		guestIds.map((guestId) => ({ mutationId: genId(), op: 'delete' as const, guestId, clientUpdatedAt, baseUpdatedAt: baseStamp(guestId) }))
	);
	for (const guestId of guestIds) optimisticPatch('delete', guestId);
	return guestIds.length;
}

// checkInGuest checks a guest in. Optional notes are appended to the guest's
// notes server-side, atomically with the check-in.
export async function checkInGuest(weddingId: string, guestId: string, notes?: string): Promise<WriteStatus> {
	const trimmed = (notes ?? '').trim();
	// The server appends the note with a newline and rejects the guest if the
	// result passes the notes cap; a queued check-in would then be dropped.
	// Notes already past the cap (stored before it) are the server's to trim:
	// it accepts the check-in and drops the overflowing note.
	const existing = get(guestMap).get(guestId)?.notes ?? '';
	const existingLen = [...existing].length;
	if (trimmed && existing && existingLen < LIMITS.guestNotes && existingLen + 1 + [...trimmed].length > LIMITS.guestNotes) {
		throw new Error(`Note too long: this guest's notes can take ${Math.max(0, LIMITS.guestNotes - existingLen - 1)} more characters`);
	}
	const payload = trimmed ? { notes: trimmed } : undefined;
	// Stamped before the online attempt: if that POST landed and only the response
	// was lost, the replay is not newer than the server's check-in, so the server
	// skips it instead of appending the notes twice.
	const clientUpdatedAt = nowIso();
	const baseUpdatedAt = baseStamp(guestId);
	// One id for the POST and its queued fallback, recorded server-side: a check-in
	// that landed with a lost response is not replayed, so its note is not doubled.
	const mutationId = genId();
	const doQueue = () => { enqueue(weddingId, { mutationId, op: 'checkin', guestId, clientUpdatedAt, baseUpdatedAt, payload: payload ?? null }); optimisticPatch('checkin', guestId, payload); };
	if (mustQueue(weddingId, guestId)) { doQueue(); return 'queued'; }
	try {
		const res = await apiFetch(`/api/weddings/${weddingId}/guests/${guestId}/checkin`, { method: 'POST', headers: mutationHeaders(mutationId), body: JSON.stringify({ notes: trimmed }) });
		if (res.status === 409) { const err = await res.json().catch(() => null); throw new ConflictError(err?.title || 'Guest already checked in'); }
		if (!res.ok) throw new Error(await errorMessage(res, 'Failed to check in guest'));
		// Apply the server row: the SSE echo often lands first, and appending the
		// note again here would show it twice.
		applyIfCurrent(weddingId, await res.json());
		return 'applied';
	} catch (e) {
		if (e instanceof ConflictError) throw e;
		if (isNetworkError(e)) { doQueue(); return 'queued'; }
		throw e;
	}
}

export async function checkOutGuest(weddingId: string, guestId: string): Promise<WriteStatus> {
	const clientUpdatedAt = nowIso();
	const baseUpdatedAt = baseStamp(guestId);
	// One id for the POST and its queued fallback, recorded server-side: a
	// check-out that landed with a lost response is not re-applied on replay.
	const mutationId = genId();
	const doQueue = () => { enqueue(weddingId, { mutationId, op: 'checkout', guestId, clientUpdatedAt, baseUpdatedAt }); optimisticPatch('checkout', guestId); };
	if (mustQueue(weddingId, guestId)) { doQueue(); return 'queued'; }
	const seen = serverStamp(guestId);
	try {
		const res = await apiFetch(`/api/weddings/${weddingId}/guests/${guestId}/checkout`, { method: 'POST', headers: mutationHeaders(mutationId) });
		if (!res.ok) throw new Error(await errorMessage(res, 'Failed to check out guest'));
		// A newer server row (the echo, or another device) already landed: keep it.
		if (serverStamp(guestId) === seen) optimisticPatch('checkout', guestId);
		return 'applied';
	} catch (e) {
		if (isNetworkError(e)) { doQueue(); return 'queued'; }
		throw e;
	}
}

// Reports how the seat assignment landed: 'applied' when the server took it,
// 'queued' when it went to the offline queue, so callers stop claiming success.
export async function assignSeat(weddingId: string, guestId: string, tableId: string, seatNum: number): Promise<'applied' | 'queued'> {
	const payload = { tableId, seatNum };
	const clientUpdatedAt = nowIso();
	const baseUpdatedAt = baseStamp(guestId);
	// One id for the POST and its queued fallback, recorded server-side: a seat
	// move that landed with a lost response is not re-applied on replay.
	const mutationId = genId();
	const doQueue = (): 'queued' => { enqueue(weddingId, { mutationId, op: 'update', guestId, clientUpdatedAt, baseUpdatedAt, payload: payload as unknown as Record<string, unknown> }); optimisticPatch('update', guestId, payload); return 'queued'; };
	if (mustQueue(weddingId, guestId)) return doQueue();
	const seen = serverStamp(guestId);
	try {
		const res = await apiFetch(`/api/weddings/${weddingId}/guests/${guestId}/seat`, { method: 'POST', headers: mutationHeaders(mutationId), body: JSON.stringify(payload) });
		if (!res.ok) throw new Error(await errorMessage(res, 'Failed to assign seat'));
		// Seating maps read the shared guest store; patch it instead of relying on
		// the SSE echo, so a save shows its new occupancy immediately. Skip it when
		// a newer server row already landed mid-request.
		if (serverStamp(guestId) === seen) optimisticPatch('update', guestId, payload);
		return 'applied';
	} catch (e) {
		if (isNetworkError(e)) return doQueue();
		throw e;
	}
}

export async function unassignSeat(weddingId: string, guestId: string): Promise<WriteStatus> {
	const clientUpdatedAt = nowIso();
	const baseUpdatedAt = baseStamp(guestId);
	// Same id for the DELETE and its queued fallback, recorded server-side.
	const mutationId = genId();
	const doQueue = (): WriteStatus => { enqueue(weddingId, { mutationId, op: 'update', guestId, clientUpdatedAt, baseUpdatedAt, payload: { tableId: null, seatNum: null } }); optimisticPatch('update', guestId, { tableId: null, seatNum: null }); return 'queued'; };
	if (mustQueue(weddingId, guestId)) return doQueue();
	const seen = serverStamp(guestId);
	try {
		const res = await apiFetch(`/api/weddings/${weddingId}/guests/${guestId}/seat`, { method: 'DELETE', headers: mutationHeaders(mutationId) });
		if (!res.ok) throw new Error(await errorMessage(res, 'Failed to unassign seat'));
		if (serverStamp(guestId) === seen) optimisticPatch('update', guestId, { tableId: null, seatNum: null });
		return 'applied';
	} catch (e) {
		if (isNetworkError(e)) return doQueue();
		throw e;
	}
}
export async function bulkImportGuests(weddingId: string, guests: GuestImportData[]): Promise<{ imported: number }> {
  if (isOffline()) throw new Error('Bulk import needs connection');
  const res = await apiFetch(`/api/weddings/${weddingId}/guests/import`, {
    method: 'POST',
    body: JSON.stringify({ guests }),
    // A 1,000-row import can outlast the default 10s timeout; rows carry ids, so a retry is safe.
    signal: AbortSignal.timeout(60_000),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => null);
    throw new Error(err?.title || 'Import failed');
  }
  return res.json();
}

import { apiFetch } from '#lib/api/client.ts';
import { addToast } from '#lib/stores/index.ts';
import { get } from 'svelte/store';
import { applyGuestResponse, clearGuestCaches, serverStamp } from '#lib/stores/guestEvents.ts';
import type { GuestResponse } from '#lib/api/guests.ts';
import { weddingId as currentWeddingId } from '#lib/stores/weddingId.ts';

export type SyncOp = 'create' | 'update' | 'delete' | 'checkin' | 'checkout';

export interface QueuedMutation {
	mutationId: string;
	op: SyncOp;
	guestId: string;
	clientUpdatedAt: string;
	baseUpdatedAt?: string | null;
	payload?: Record<string, unknown> | null;
}

function qkey(wid: string) { return `offline_queue_${wid}`; }
// Kiosk only: public rows must not overwrite the staff cache (offline_cache_{wid}).
function ckey(wid: string) { return `kiosk_cache_${wid}`; }

export function getQueue(wid: string): QueuedMutation[] {
	if (typeof window === 'undefined' || !wid) return [];
	try { return JSON.parse(localStorage.getItem(qkey(wid)) || '[]'); } catch { return []; }
}
// A full disk rejects with a raw DOMException the UI cannot show: name it.
function setQueue(wid: string, q: QueuedMutation[]) {
	try {
		localStorage.setItem(qkey(wid), JSON.stringify(q));
	} catch {
		throw new Error('Offline storage is full: reconnect to sync before making more changes');
	}
}

export const QUEUE_CAP = 500;

// A create that keeps failing (seat taken, table full) is fixed by a later edit
// only if the edit reaches the create itself: folded in, the next drain sends the
// corrected row. The update stays queued as well, for a drain already in flight.
function foldIntoCreate(q: QueuedMutation[], m: QueuedMutation) {
	if (m.op !== 'update') return;
	const c = q.find((x) => x.op === 'create' && x.guestId === m.guestId);
	if (c) c.payload = { ...c.payload, ...m.payload };
}

// A confirmed discard removes ids under the lock. Enqueue reads the queue
// before taking it, so it can write a discarded id back after that. Record the
// ids here and filter them in the locked pass, so the stale write loses.
function dkey(wid: string) { return `offline_discarded_${wid}`; }
function discardedIds(wid: string): Set<string> {
	try { return new Set(JSON.parse(localStorage.getItem(dkey(wid)) || '[]')); } catch { return new Set(); }
}
// discardRemoved filters the ids a confirmed discard took. The set is forgotten
// once the queue is empty, so it never outlives the discard it guards.
function discardRemoved(wid: string, q: QueuedMutation[]): QueuedMutation[] {
	const gone = discardedIds(wid);
	const kept = q.filter((m) => !gone.has(m.mutationId));
	if (!kept.length) localStorage.removeItem(dkey(wid));
	return kept;
}

// A full queue refuses the edit: dropping the oldest could lose a create and,
// with it, every later edit to that guest. Throws before any optimistic patch.
export function enqueue(wid: string, m: QueuedMutation): Promise<void> {
	if (getQueue(wid).length >= QUEUE_CAP) {
		throw new Error(`Offline queue full (${QUEUE_CAP} edits): reconnect to sync before making more changes`);
	}
	// Callers stamp the base before their online attempt. Absent only for a create
	// and direct callers: fall back to the server stamp (not the row stamp, which an
	// optimistic patch sets from the local clock).
	if (!('baseUpdatedAt' in m)) {
		const seen = serverStamp(m.guestId);
		m.baseUpdatedAt = seen != null ? new Date(seen).toISOString() : null;
	}
	const write = () => {
		const q = getQueue(wid);
		foldIntoCreate(q, m);
		q.push(m);
		setQueue(wid, q);
		// Without Web Locks another tab can write between the read above and this
		// write. Re-read and merge by mutationId so its edit survives ours.
		const persisted = getQueue(wid);
		if (!persisted.some((x) => x.mutationId === m.mutationId)) {
			foldIntoCreate(persisted, m);
			persisted.push(m);
			setQueue(wid, persisted);
		}
		notifyChanged();
		addToast(`Queued offline (${Math.max(q.length, persisted.length)})`, 'info');
	};
	// Persist synchronously first: a reload right after the edit must keep it.
	write();
	// Then merge again under the lock, serialized across tabs; the fallback merge
	// above only rescues writes that land after ours.
	if (typeof navigator !== 'undefined' && navigator.locks) {
		return navigator.locks.request(qkey(wid), () => {
			const gone = discardedIds(wid);
			const q = discardRemoved(wid, getQueue(wid));
			// Fold before the idempotency return: another tab's create may have landed
			// after our unlocked write, and an unfolded edit stays behind it.
			if (!gone.has(m.mutationId)) {
				foldIntoCreate(q, m);
				if (!q.some((x) => x.mutationId === m.mutationId)) q.push(m);
			}
			if (q.length) setQueue(wid, q); else localStorage.removeItem(qkey(wid));
			notifyChanged();
		}).catch(() => {});
	}
	return Promise.resolve();
}

// The batch form of enqueue: one read, one write, one notify. A bulk offline
// delete of 300 guests would otherwise rewrite the whole queue 300 times.
// Refuses the whole batch before writing when it would overflow the cap, so the
// caller keeps its own state and can retry; the toast is the caller's, because a
// queued write must not be announced as done. Throws before any call-site patch.
export async function enqueueBatch(wid: string, ms: QueuedMutation[]): Promise<void> {
	if (!ms.length) return;
	for (const m of ms) {
		// Same fallback as enqueue: callers stamp the base before their online attempt.
		if (!('baseUpdatedAt' in m)) {
			const seen = serverStamp(m.guestId);
			m.baseUpdatedAt = seen != null ? new Date(seen).toISOString() : null;
		}
	}
	const full = () => new Error(`Offline queue full (${QUEUE_CAP} edits): reconnect to sync before making more changes`);
	const write = (base: QueuedMutation[], batch: QueuedMutation[]) => {
		if (base.length + batch.length > QUEUE_CAP) throw full();
		for (const m of batch) {
			foldIntoCreate(base, m);
			base.push(m);
		}
		setQueue(wid, base);
		notifyChanged();
	};
	// Persist synchronously first, as enqueue does: a reload right after keeps them.
	write(getQueue(wid), ms);
	// Then merge again under the lock, serialized across tabs.
	if (typeof navigator !== 'undefined' && navigator.locks) {
		// A locked overflow must reach the caller like the unlocked one: returning
		// silently would lose edits the caller already counted as queued.
		let overflow: Error | null = null;
		return navigator.locks.request(qkey(wid), () => {
			const stored = getQueue(wid);
			const q = discardRemoved(wid, stored);
			// The unlocked write above is already in storage for this tab; only a
			// mutation another tab wrote meanwhile is missing. Rewriting an
			// unchanged queue would fire a second notifyChanged for nothing.
			const rest = ms.filter((m) => !q.some((x) => x.mutationId === m.mutationId));
			if (!rest.length) {
				if (q.length !== stored.length) {
					if (q.length) setQueue(wid, q); else localStorage.removeItem(qkey(wid));
				}
				return;
			}
			try { write(q, rest); } catch (e) {
				overflow = e as Error;
				// All-or-nothing: the caller treats the batch as refused and skips its
				// optimistic patch, so the part only this tab queued must not sync later.
				try {
					const ids = new Set(ms.map((m) => m.mutationId));
					setQueue(wid, getQueue(wid).filter((x) => !ids.has(x.mutationId)));
					notifyChanged();
				} catch { /* storage full: the overflow still reaches the caller */ }
			}
		}).catch(() => {})
			.then(() => { if (overflow) throw overflow; });
	}
}

export function dequeueByIds(wid: string, ids: string[]): void | Promise<void> {
	// No event for a no-op: the [wid] layout re-drains on it, so a drain that
	// kept every edit (retryable failures) would loop.
	if (!ids.length) return;
	const s = new Set(ids);
	const write = () => {
		// Best-effort: a failed write must not abort a drain that already applied
		// the batch. The kept mutations replay as idempotent on the next drain.
		try {
			setQueue(wid, getQueue(wid).filter(x => !s.has(x.mutationId)));
			// A concurrent tab may have written the removed mutations back; drop them again.
			const after = getQueue(wid);
			const left = after.filter((x) => !s.has(x.mutationId));
			if (left.length !== after.length) setQueue(wid, left);
			if (!left.length) localStorage.removeItem(dkey(wid));
		} catch {
			// The applied batch is gone from the server but still queued: say so once.
			addToast('Offline storage is full; queued edits will retry', 'error');
		}
		notifyChanged();
	};
	// Same lock as enqueue: an unlocked read-modify-write could land after
	// another tab's locked enqueue and delete its fresh mutation.
	if (typeof navigator !== 'undefined' && navigator.locks) {
		return navigator.locks.request(qkey(wid), write);
	}
	write();
}

/** Drop one wedding's queued edits. The wedding is gone, so nothing will ever drain them. */
export function removeQueue(wid: string): void | Promise<void> {
	const write = () => {
		try { localStorage.removeItem(qkey(wid)); } catch {}
		notifyChanged();
	};
	// Same lock as enqueue: an unlocked remove could delete a mutation another tab
	// is writing right now.
	if (typeof navigator !== 'undefined' && navigator.locks) {
		return navigator.locks.request(qkey(wid), write).catch(() => {});
	}
	write();
}

/** Drop one wedding's kiosk cache. The wedding is gone, so its public list must go too. */
export function removeKioskCache(wid: string) {
	try { localStorage.removeItem(ckey(wid)); } catch {}
}

export function cacheGuests(wid: string, guests: unknown[]) {
	try {
		const v = JSON.stringify(guests);
		// The kiosk re-caches on every poll: an unchanged list must not rewrite storage.
		if (v === localStorage.getItem(ckey(wid))) return;
		localStorage.setItem(ckey(wid), v);
	} catch {}
}
export function loadCachedGuests<T>(wid: string): T[] | null {
	try {
		const v = localStorage.getItem(ckey(wid));
		return v ? JSON.parse(v) as T[] : null;
	} catch { return null; }
}

// The backend caps request bodies at 1 MiB, so the queue goes up in chunks.
const SYNC_CHUNK = 100;
// UTF-8 bytes per chunk, below 1 MiB to leave room for the JSON wrapper.
const SYNC_CHUNK_BYTES = 900_000;
const utf8 = new TextEncoder();

/** Items from `start` under the body cap, at most `max` of them; always at least one. */
export function nextByteChunk<T>(items: T[], start: number, max = Infinity): T[] {
	let end = start;
	let bytes = 0;
	while (end < items.length && end - start < max) {
		bytes += utf8.encode(JSON.stringify(items[end])).length + 1;
		if (bytes > SYNC_CHUNK_BYTES && end > start) break;
		end++;
	}
	return items.slice(start, end);
}

/** Mutations from `start`, up to SYNC_CHUNK of them and SYNC_CHUNK_BYTES; always at least one. */
export function nextChunk(q: QueuedMutation[], start: number): QueuedMutation[] {
	return nextByteChunk(q, start, SYNC_CHUNK);
}

export type SyncSummary = { applied: number; skipped: number; dropped: number };

// The server's own reason, so the operator knows what the edit lost to. A body
// is only trusted as JSON when it parses; plain text is used trimmed and capped.
function rejectionReason(raw: string): string {
	const text = raw.trim();
	let msg = text;
	try {
		const j = JSON.parse(text) as { title?: unknown; error?: unknown };
		const v = typeof j.title === 'string' ? j.title : typeof j.error === 'string' ? j.error : '';
		if (v.trim()) msg = v.trim();
	} catch {}
	if (!msg) return 'rejected by the server';
	return msg.length > 200 ? `${msg.slice(0, 200)}...` : msg;
}

// One drain per wedding at a time. The mount, the SSE reconnect, `online` and a
// manual retry can all fire together, and two overlapping drains replay the same
// mutations twice.
const inFlight = new Map<string, Promise<SyncSummary>>();

export function syncQueue(wid: string): Promise<SyncSummary> {
	const running = inFlight.get(wid);
	if (running) return running;
	// inFlight is per tab. The Web Lock serializes drains across tabs, and the
	// queue is read inside it, so a second tab never re-sends what the first
	// already applied. Not the qkey lock: dequeueByIds takes that one mid-drain.
	const drain = () => drainQueue(wid);
	const locked = typeof navigator !== 'undefined' && navigator.locks
		? navigator.locks.request(`offline_sync_${wid}`, drain)
		: drain();
	const run = locked.finally(() => { inFlight.delete(wid); });
	inFlight.set(wid, run);
	return run;
}

// A dropped create takes every later edit to that guest with it: the server has no
// such row, so each one answers "not found" without a retryable flag (so it counts
// as retryable) on every drain, pinning the queue at a count that never reaches 0.
function guestSiblings(wid: string, droppedIds: string[]): string[] {
	const s = new Set(droppedIds);
	const q = getQueue(wid);
	const gone = new Set(q.filter((m) => m.op === 'create' && s.has(m.mutationId)).map((m) => m.guestId));
	return gone.size ? q.filter((m) => gone.has(m.guestId)).map((m) => m.mutationId) : [];
}

async function drainQueue(wid: string): Promise<SyncSummary> {
	const q = getQueue(wid);
	let applied = 0, skipped = 0, dropped = 0;
	let retryReason = '';
	// Mutations this drain already dropped: the queue snapshot above still holds them.
	const gone = new Set<string>();
	// The ids to dequeue for this batch, plus the guest siblings of any dropped create;
	// `extra` is how many siblings that added, so the summary and toast count them.
	// A sibling the server already reported on (`done`) is dequeued, not counted twice.
	const withDropped = (ids: string[], done: string[] = []) => {
		const lost = guestSiblings(wid, ids).filter((id) => !gone.has(id) && !ids.includes(id) && !done.includes(id));
		for (const id of lost) gone.add(id);
		dropped += lost.length;
		return { ids: [...ids, ...lost], extra: lost.length };
	};
	for (let start = 0; start < q.length; ) {
		const raw = nextChunk(q, start);
		start += raw.length;
		const chunk = raw.filter((m) => !gone.has(m.mutationId));
		if (!chunk.length) continue;
		const res = await apiFetch(`/api/weddings/${wid}/guests/sync`, {
			method: 'POST',
			body: JSON.stringify({ mutations: chunk })
		});
		if (!res.ok) {
			const t = await res.text().catch(() => '');
			// A rejected body is rejected every time: keeping it would block the
			// queue for good. Drop the chunk and say so.
			// 403 means the queue belongs to another account (or lacks rights):
			// never drop it silently; it must reach the owner-change prompt.
			// 413 is our chunking, not the edits: keep them for the next drain.
			// 408 and 425 are transient: the same edits can succeed on a retry.
			if (res.status >= 400 && res.status < 500 && ![401, 403, 408, 413, 425, 429].includes(res.status)) {
				const d = withDropped(chunk.map((m) => m.mutationId));
				await dequeueByIds(wid, d.ids);
				const n = chunk.length + d.extra;
				addToast(`${n} offline edit${n === 1 ? '' : 's'} discarded: ${rejectionReason(t)}`, 'error');
				continue;
			}
			throw new Error(`sync failed ${res.status} ${t}`);
		}
		const data = await res.json() as { results: { guestId: string; status: string; serverRecord?: GuestResponse; reason?: string; retryable?: boolean }[] };
		const doneIds: string[] = [];
		const droppedIds: string[] = [];
		const droppedReasons: string[] = [];
		const retryIds: string[] = [];
		let chunkRetry = '';
		for (let i = 0; i < chunk.length && i < data.results.length; i++) {
			const r = data.results[i];
			if (r.status === 'applied') { applied++; doneIds.push(chunk[i].mutationId); }
			else if (r.status === 'skipped') {
				// No column won: show the server's row instead of the optimistic one.
				skipped++; doneIds.push(chunk[i].mutationId);
				// The user may have switched wedding mid-drain; its rows must not land in the new one.
				if (r.serverRecord && wid === get(currentWeddingId)) applyGuestResponse(r.serverRecord);
			} else if (r.status === 'failed' && r.retryable === false) {
				// Validation or business rejection: re-sending it can never succeed,
				// so it must leave the queue for the rest to drain.
				dropped++; doneIds.push(chunk[i].mutationId); droppedIds.push(chunk[i].mutationId);
				if (r.reason) droppedReasons.push(r.reason);
			} else if (r.status === 'failed') {
				retryIds.push(chunk[i].mutationId);
				chunkRetry ||= r.reason || 'the server refused it for now';
			}
		}
		// Fewer results than edits means the server never reported on the rest:
		// say so instead of leaving the queue quietly stalled.
		if (data.results.length < chunk.length) retryReason ||= 'server returned fewer results than edits';
		const d = withDropped(droppedIds, doneIds);
		await dequeueByIds(wid, [...doneIds, ...d.ids]);
		// A sibling that left with its dropped create is not still queued: no warning for it.
		const queuedNow = new Set(d.ids);
		if (retryIds.some((id) => !queuedNow.has(id))) retryReason ||= chunkRetry;
		// A create with no reason still takes its siblings: count them, or they vanish silently.
		const discarded = droppedIds.length + d.extra;
		if (discarded) {
			addToast(`${discarded} offline edit${discarded === 1 ? '' : 's'} discarded: ${droppedReasons[0] ?? 'rejected by the server'}`, 'error');
		}
	}
	if (skipped) addToast(`${skipped} offline edit${skipped === 1 ? '' : 's'} reverted: newer changes won`, 'info');
	// A retryable failure stays queued; say why, or the edit looks lost.
	if (retryReason) addToast(`Offline edits still queued: ${retryReason}`, 'error');
	return { applied, skipped, dropped };
}

// Owner is the user id (JWT `sub`), never the email: localStorage on a shared
// device must not hold another user's address. The label is the masked email.
const OWNER_KEY = 'offline_owner';
const OWNER_LABEL_KEY = 'offline_owner_label';

/** `jane@x.io` → `j***@x.io`. Shown when asking to discard another user's edits. */
export function maskEmail(email: string): string {
	const at = email.lastIndexOf('@');
	return at > 0 ? `${email[0]}***${email.slice(at)}` : '***';
}

/**
 * Queued edits follow their owner (Offline sync invariant 9). When a different
 * account logs in, replay every queue with the new session first, then ask
 * before discarding what is left. Call after login, once a token is set.
 */
export async function claimQueues(
	ownerId: string,
	email: string,
	confirmDiscard: (left: number, prevOwner: string) => boolean
): Promise<void> {
	if (typeof window === 'undefined' || !ownerId) return;
	const prev = localStorage.getItem(OWNER_KEY);
	if (prev && prev !== ownerId) {
		for (const wid of queuedWeddings()) {
			try { await syncQueue(wid); } catch {}
		}
		const left = queuedWeddings();
		// The exact mutations offered for discard: an edit another tab queues while the
		// dialog is open must survive it, so only these ids may go.
		const counted = new Map(left.map((wid) => [wid, new Set(getQueue(wid).map((m) => m.mutationId))]));
		const count = [...counted.values()].reduce((n, s) => n + s.size, 0);
		const prevLabel = localStorage.getItem(OWNER_LABEL_KEY) || 'the previous account';
		// The previous account's cached guest lists hold emails and angbao amounts.
		// Caches are not edits: they go even when the discard is declined.
		clearGuestCaches();
		// Declined: keep the edits. The owner still moves to this user, so the old
		// owner returning later clears this user's caches and is asked again.
		if (!count || confirmDiscard(count, prevLabel)) {
			for (const wid of left) await discardQueued(wid, counted.get(wid)!);
			notifyChanged();
		}
	}
	localStorage.setItem(OWNER_KEY, ownerId);
	localStorage.setItem(OWNER_LABEL_KEY, maskEmail(email));
}

/** Drop the mutations counted before the confirm, keeping any queued since. */
function discardQueued(wid: string, ids: Set<string>): void | Promise<void> {
	const write = () => {
		try {
			const dropped = discardedIds(wid);
			for (const id of ids) dropped.add(id);
			localStorage.setItem(dkey(wid), JSON.stringify([...dropped]));
			const q = getQueue(wid).filter((m) => !ids.has(m.mutationId));
			if (q.length) setQueue(wid, q); else localStorage.removeItem(qkey(wid));
		} catch {}
	};
	// Same lock as enqueue: an unlocked remove could delete an edit another tab is
	// writing right now.
	if (typeof navigator !== 'undefined' && navigator.locks) {
		return navigator.locks.request(qkey(wid), write).catch(() => {});
	}
	write();
}

function queuedWeddings(): string[] {
	const wids: string[] = [];
	for (let i = 0; i < localStorage.length; i++) {
		const k = localStorage.key(i);
		if (k?.startsWith('offline_queue_')) wids.push(k.slice('offline_queue_'.length));
	}
	return wids.filter((wid) => getQueue(wid).length);
}

// Same-tab notification that the queue changed (storage events only fire in
// other tabs). The [wid] layout listens for this to update its banner.
function notifyChanged() {
	if (typeof window === 'undefined') return;
	window.dispatchEvent(new Event('offline-queue-changed'));
}

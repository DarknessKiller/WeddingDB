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
// The hall layout cached alongside the kiosk guest list: public rows carry only
// a table id, so offline they cannot be mapped to table names without it.
function lkey(wid: string) { return `kiosk_layout_${wid}`; }

// Synchronous durability without a cross-tab lost update: an edit is first
// appended to this tab's own pending buffer (a key only this tab writes, so the
// append can never clobber another tab's edit). The cross-tab Web Lock later
// folds the buffer into the main queue key. `::` separates the tab id from the
// wid because base64url wids may contain `_`.
const TAB_ID = typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
	? crypto.randomUUID()
	: String(Math.random()).slice(2);
const PENDING_PREFIX = 'offline_pending_';
function ownPendingKey(wid: string) { return `${PENDING_PREFIX}${TAB_ID}::${wid}`; }
function pendingKeys(wid: string): string[] {
	const suffix = `::${wid}`;
	const keys = new Set<string>();
	try {
		for (let i = 0; i < localStorage.length; i++) {
			const k = localStorage.key(i);
			if (k && k.startsWith(PENDING_PREFIX) && k.endsWith(suffix)) keys.add(k);
		}
	} catch {}
	// This tab's own buffer has a known name, so it is found even when the
	// enumerating view of storage is unavailable.
	keys.add(ownPendingKey(wid));
	return [...keys].filter((k) => k.endsWith(suffix) && localStorage.getItem(k) != null).sort();
}
function appliedKey(wid: string) { return `offline_applied_${wid}`; }
function readApplied(wid: string): Set<string> {
	try { return new Set(JSON.parse(localStorage.getItem(appliedKey(wid)) || '[]') as string[]); } catch { return new Set(); }
}
// Ids dequeued while another tab's pending copy may still hold them: remember
// them until no pending buffer names them, so a stale copy cannot resurrect.
function recordApplied(wid: string, ids: string[]) {
	const keys = pendingKeys(wid);
	if (!keys.length) {
		try { localStorage.removeItem(appliedKey(wid)); } catch {}
		return;
	}
	const union = new Set<string>();
	for (const k of keys) {
		try {
			for (const m of JSON.parse(localStorage.getItem(k) || '[]') as QueuedMutation[]) union.add(m.mutationId);
		} catch {}
	}
	const applied = readApplied(wid);
	for (const id of ids) if (union.has(id)) applied.add(id);
	for (const id of [...applied]) if (!union.has(id)) applied.delete(id);
	try {
		if (applied.size) localStorage.setItem(appliedKey(wid), JSON.stringify([...applied]));
		else localStorage.removeItem(appliedKey(wid));
	} catch {}
}

// The queue as this tab sees it: the main key plus every tab's pending buffer,
// minus ids already dequeued. Deduped by mutationId; buffers merge after main.
export function getQueue(wid: string): QueuedMutation[] {
	if (typeof window === 'undefined' || !wid) return [];
	let q: QueuedMutation[] = [];
	try { q = JSON.parse(localStorage.getItem(qkey(wid)) || '[]'); } catch { return []; }
	const seen = new Set(q.map((x) => x.mutationId));
	const applied = readApplied(wid);
	for (const k of pendingKeys(wid)) {
		let list: QueuedMutation[] = [];
		try { list = JSON.parse(localStorage.getItem(k) || '[]'); } catch {}
		for (const m of list) {
			if (!m || typeof m.mutationId !== 'string' || seen.has(m.mutationId) || applied.has(m.mutationId)) continue;
			seen.add(m.mutationId);
			foldIntoCreate(q, m);
			q.push(m);
		}
	}
	return q;
}
// A full disk rejects with a raw DOMException the UI cannot show: name it.
function setQueue(wid: string, q: QueuedMutation[]) {
	try {
		localStorage.setItem(qkey(wid), JSON.stringify(q));
	} catch {
		throw new Error('Offline storage is full: reconnect to sync before making more changes');
	}
}
// Append this tab's edits to its own pending buffer. Synchronous, so a reload
// right after the edit keeps it; throws on a full disk before any patch.
function appendPending(wid: string, ms: QueuedMutation[]) {
	const k = ownPendingKey(wid);
	let list: QueuedMutation[] = [];
	try { list = JSON.parse(localStorage.getItem(k) || '[]'); } catch { list = []; }
	list.push(...ms);
	try {
		localStorage.setItem(k, JSON.stringify(list));
	} catch {
		throw new Error('Offline storage is full: reconnect to sync before making more changes');
	}
}
// The buffer is now in the main queue: drop this tab's copy. Only ever called
// after a successful setQueue, so a failed write cannot lose pending edits.
function clearOwnPending(wid: string) {
	try { localStorage.removeItem(ownPendingKey(wid)); } catch {}
}

export const QUEUE_CAP = 500;

// A create that keeps failing (seat taken, table full) is fixed by a later edit
// only if the edit reaches the create itself: folded in, the next drain sends the
// corrected row. The update stays queued as well, for a drain already in flight.
// Symmetric on a create that lands after its updates (two tabs at once), so the
// fold does not depend on which tab won the lock first.
function foldIntoCreate(q: QueuedMutation[], m: QueuedMutation) {
	if (m.op === 'update') {
		const c = q.find((x) => x.op === 'create' && x.guestId === m.guestId);
		if (c) c.payload = { ...c.payload, ...m.payload };
		return;
	}
	if (m.op === 'create') {
		for (const x of q) {
			if (x.op === 'update' && x.guestId === m.guestId) m.payload = { ...m.payload, ...x.payload };
		}
	}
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
	// Legacy fallback without Web Locks: nothing to serialize on, direct write.
	const writeDirect = () => {
		const q = getQueue(wid);
		foldIntoCreate(q, m);
		if (q.some((x) => x.mutationId === m.mutationId)) {
			setQueue(wid, q);
			return;
		}
		// Two tabs both under the cap can race to fill it; say so instead of
		// writing past the cap.
		if (q.length >= QUEUE_CAP) {
			addToast(`Offline queue full (${QUEUE_CAP} edits): reconnect to sync before making more changes`, 'error');
			return;
		}
		q.push(m);
		setQueue(wid, q);
		notifyChanged();
		addToast(`Queued offline (${q.length})`, 'info');
	};
	if (typeof navigator !== 'undefined' && navigator.locks) {
		// The buffer append is synchronous: the edit is durable immediately, and a
		// full disk or full queue still throws before the caller's optimistic patch.
		appendPending(wid, [m]);
		notifyChanged();
		addToast(`Queued offline (${getQueue(wid).length})`, 'info');
		// Fold the buffers into the main key under the cross-tab lock; no unlocked
		// read-modify-write of the shared key exists to drop another tab's edit.
		return navigator.locks.request(qkey(wid), () => {
			const q = getQueue(wid);
			if (!q.some((x) => x.mutationId === m.mutationId)) {
				foldIntoCreate(q, m);
				q.push(m);
			}
			setQueue(wid, q);
			clearOwnPending(wid);
		}).catch(() => {
			// Lock API failure: the buffer still shows through getQueue; persist it
			// to the main key directly so a reload cannot lose it.
			try {
				setQueue(wid, getQueue(wid));
				clearOwnPending(wid);
			} catch { /* storage full: the pending buffer stays and retries later */ }
		});
	}
	writeDirect();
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
	const writeDirect = () => {
		const q = getQueue(wid);
		// Only the mutations another tab has not already queued are new.
		const rest = ms.filter((m) => !q.some((x) => x.mutationId === m.mutationId));
		if (!rest.length) return;
		if (q.length + rest.length > QUEUE_CAP) throw full();
		for (const m of rest) {
			foldIntoCreate(q, m);
			q.push(m);
		}
		setQueue(wid, q);
		notifyChanged();
	};
	if (typeof navigator !== 'undefined' && navigator.locks) {
		// Cap and full-disk refuse before anything is buffered, so the caller's
		// promise rejects and it skips its optimistic patch.
		const before = getQueue(wid);
		const fresh = ms.filter((m) => !before.some((x) => x.mutationId === m.mutationId));
		if (before.length + fresh.length > QUEUE_CAP) throw full();
		appendPending(wid, ms);
		notifyChanged();
		let overflow: Error | null = null;
		return navigator.locks.request(qkey(wid), () => {
			const q = getQueue(wid);
			if (q.length > QUEUE_CAP) {
				// Another tab's buffers filled the queue past the cap while we waited:
				// all-or-nothing, drop only our ids and tell the caller.
				const ids = new Set(ms.map((m) => m.mutationId));
				try {
					setQueue(wid, q.filter((x) => !ids.has(x.mutationId)));
					clearOwnPending(wid);
				} catch { /* storage full: the overflow still reaches the caller */ }
				overflow = full();
				return;
			}
			setQueue(wid, q);
			clearOwnPending(wid);
		}).catch(() => {
			if (overflow) throw overflow;
			// Lock API failure: persist this tab's buffer directly.
			writeDirect();
			clearOwnPending(wid);
		});
	}
	writeDirect();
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
			clearOwnPending(wid);
			// Another tab's pending buffer may still hold an applied id: tombstone it
			// so it cannot resurface through getQueue.
			recordApplied(wid, ids);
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
		try { for (const k of pendingKeys(wid)) localStorage.removeItem(k); } catch {}
		try { localStorage.removeItem(appliedKey(wid)); } catch {}
		notifyChanged();
	};
	// Same lock as enqueue: an unlocked remove could delete a mutation another tab
	// is writing right now.
	if (typeof navigator !== 'undefined' && navigator.locks) {
		return navigator.locks.request(qkey(wid), write).catch(() => {});
	}
	write();
}

/** Drop one wedding's kiosk caches. The wedding is gone, so its public data must go too. */
export function removeKioskCache(wid: string) {
	try { localStorage.removeItem(ckey(wid)); } catch {}
	try { localStorage.removeItem(lkey(wid)); } catch {}
}

function cacheJson(key: string, value: unknown) {
	try {
		const v = JSON.stringify(value);
		// The kiosk re-caches on every poll: an unchanged payload must not rewrite storage.
		if (v === localStorage.getItem(key)) return;
		localStorage.setItem(key, v);
	} catch {}
}
function loadJson<T>(key: string): T | null {
	try {
		const v = localStorage.getItem(key);
		return v ? JSON.parse(v) as T : null;
	} catch { return null; }
}

export function cacheGuests(wid: string, guests: unknown[]) {
	cacheJson(ckey(wid), guests);
}
export function loadCachedGuests<T>(wid: string): T[] | null {
	return loadJson<T[]>(ckey(wid));
}
/** Cache the public hall layout so cached guests still resolve to table names offline. */
export function cacheLayout(wid: string, layout: unknown) {
	cacheJson(lkey(wid), layout);
}
export function loadCachedLayout<T>(wid: string): T | null {
	return loadJson<T>(lkey(wid));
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
	// Storage failures (full disk, blocked storage) must not reject: login awaits
	// this before navigating, and the owner bookkeeping is not worth stranding on.
	let prev: string | null = null;
	try { prev = localStorage.getItem(OWNER_KEY); } catch {}
	if (prev && prev !== ownerId) {
		for (const wid of queuedWeddings()) {
			try { await syncQueue(wid); } catch {}
		}
		const left = queuedWeddings();
		// The exact mutations offered for discard: an edit another tab queues while the
		// dialog is open must survive it, so only these ids may go.
		const counted = new Map(left.map((wid) => [wid, new Set(getQueue(wid).map((m) => m.mutationId))]));
		const count = [...counted.values()].reduce((n, s) => n + s.size, 0);
		let prevLabel = 'the previous account';
		try { prevLabel = localStorage.getItem(OWNER_LABEL_KEY) || prevLabel; } catch {}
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
	try {
		localStorage.setItem(OWNER_KEY, ownerId);
		localStorage.setItem(OWNER_LABEL_KEY, maskEmail(email));
	} catch {}
}

/** Drop the mutations counted before the confirm, keeping any queued since. */
// shortcut: another tab's unlocked enqueue write that read the queue before this discard can bring discarded ids back; add a discarded-id filter if that is seen.
function discardQueued(wid: string, ids: Set<string>): void | Promise<void> {
	const write = () => {
		try {
			const q = getQueue(wid).filter((m) => !ids.has(m.mutationId));
			if (q.length) setQueue(wid, q); else localStorage.removeItem(qkey(wid));
			clearOwnPending(wid);
			recordApplied(wid, [...ids]);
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
	const wids = new Set<string>();
	try {
		for (let i = 0; i < localStorage.length; i++) {
			const k = localStorage.key(i);
			if (k?.startsWith('offline_queue_')) wids.add(k.slice('offline_queue_'.length));
			else if (k?.startsWith(PENDING_PREFIX)) {
				const at = k.indexOf('::');
				if (at >= 0) wids.add(k.slice(at + 2));
			}
		}
	} catch {}
	return [...wids].filter((wid) => getQueue(wid).length);
}

// Same-tab notification that the queue changed (storage events only fire in
// other tabs). The [wid] layout listens for this to update its banner.
function notifyChanged() {
	if (typeof window === 'undefined') return;
	window.dispatchEvent(new Event('offline-queue-changed'));
}

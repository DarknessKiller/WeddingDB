import type { BanquetTable, HallElement } from '#lib/types/index.ts';

// The one navigation decision the hall editor's beforeNavigate makes: block only a real
// in-app departure with unsaved edits. A shallow goto keeps the component mounted, so it never blocks.
export function shouldBlockHallNavigation(
	nav: { shallow?: boolean; type?: string; to?: { url?: { href?: string } } | null } | null,
	dirty: boolean,
	skipGuard: boolean,
): boolean {
	if (!nav || (nav.shallow && nav.type === 'goto')) return false;
	if (!dirty || skipGuard) return false;
	return !!nav.to?.url?.href;
}

// Hall size bounds the layout editor enforces before saving: the API only
// rejects non-positive values, so a typo must not reach it.
export const HALL_MIN = 200;
export const HALL_MAX = 3000;

export function clampHallSize(value: number): number {
	const v = Math.floor(Number(value));
	return Math.min(HALL_MAX, Math.max(HALL_MIN, Number.isFinite(v) ? v : HALL_MIN));
}

export const ELEMENT_MIN = 1;
export const ELEMENT_MAX = 100;

export function clampElementSize(value: number): number {
	const v = Math.floor(Number(value));
	return Math.min(ELEMENT_MAX, Math.max(ELEMENT_MIN, Number.isFinite(v) ? v : ELEMENT_MIN));
}

// ponytail: fixed 5-col default grid; drag exists for everything else
export function defaultSlot(tables: BanquetTable[]): { x: number; y: number } {
	const taken = new Set(tables.map((t) => `${Math.round(t.x)},${Math.round(t.y)}`));
	for (let row = 1; row <= 20; row++) {
		for (let col = 1; col <= 5; col++) {
			const x = (100 / 6) * col;
			// Spread the 20 rows inside the 0–100 the API accepts.
			const y = 5 + (90 / 20) * row;
			if (!taken.has(`${Math.round(x)},${Math.round(y)}`)) {
				return { x, y };
			}
		}
	}
	return { x: 50, y: 50 };
}

export function reorderElements(elements: HallElement[], id: string, direction: 'front' | 'back'): HallElement[] {
	const selected = elements.find((element) => element.id === id);
	if (!selected) return elements;
	const others = elements.filter((element) => element.id !== id);
	const ordered = direction === 'front' ? [...others, selected] : [selected, ...others];
	return ordered.map((element, zIndex) => ({ ...element, zIndex: zIndex * 10 }));
}

// Layout save sends only tables the editor touched: untouched rows would overwrite
// capacity/isVip edits made on other devices since the editor opened.
export function changedTables(edited: BanquetTable[], base: BanquetTable[]): BanquetTable[] {
	const byId = new Map(base.map((t) => [t.id, t]));
	return edited.filter((t) => {
		const b = byId.get(t.id);
		return !b || b.x !== t.x || b.y !== t.y || b.degree !== t.degree || b.capacity !== t.capacity || b.isVip !== t.isVip;
	});
}

// A table the editor touched still carries its other fields from the editor snapshot.
// Take each position and capacity/isVip field from the current server row unless the
// editor changed it, so a capacity edit never reverts another device's move and a move
// never reverts its capacity or trips the server capacity check.
export function rebaseTables(changed: BanquetTable[], base: BanquetTable[], remote: BanquetTable[]): BanquetTable[] {
	const baseById = new Map(base.map((t) => [t.id, t]));
	const remoteById = new Map(remote.map((t) => [t.id, t]));
	// A table another device deleted would 404 the whole save: drop it.
	return changed.filter((t) => !baseById.has(t.id) || remoteById.has(t.id)).map((t) => {
		const b = baseById.get(t.id), r = remoteById.get(t.id);
		if (!b || !r) return t;
		// One gesture moves both axes: a table nudged on y only keeps its base x, so a
		// per-axis pick would mix the editor's y with another device's x.
		const moved = t.x !== b.x || t.y !== b.y;
		return {
			...t,
			x: moved ? t.x : r.x,
			y: moved ? t.y : r.y,
			degree: t.degree === b.degree ? r.degree : t.degree,
			capacity: t.capacity === b.capacity ? r.capacity : t.capacity,
			isVip: t.isVip === b.isVip ? r.isVip : t.isVip,
		};
	});
}

// The element fields a save sends, normalized the way the server stores them: saveLayout
// sends them as they are here, so a body comparison matches the row read back. An undefined
// colour is stored as '', and an opacity outside 0–1 (or absent) as 1.
export function elementFields(e: HallElement) {
	return {
		type: e.type,
		x: e.x,
		y: e.y,
		degree: e.degree,
		width: e.width,
		height: e.height,
		name: e.name,
		color: e.color || '',
		textColor: e.textColor || '',
		strokeColor: e.strokeColor || '',
		opacity: Number.isFinite(e.opacity) && e.opacity >= 0 && e.opacity <= 1 ? e.opacity : 1,
		zIndex: e.zIndex,
	};
}

// The fields a stored element row and an editor element share: the server fills the rest
// (id, weddingId, timestamps), so this is what identifies one body.
export function elementBody(e: HallElement): string {
	return JSON.stringify(elementFields(e));
}

// Every body sent this edit session for a new-* element, keyed by its client id. An element
// can be sent several times with different bodies across failed attempts. Null means nothing
// was sent yet, so the session's first save creates every new element.
export type SentElements = Record<string, string[]>;

// Record before the save request, so a thrown or unanswered save still counts. Call it with
// the editor's elements, not the payload: an element adopted on this save already carries a
// server id in the payload, but its new-* id is what a later retry matches.
export function recordSentElements(sent: SentElements | null, elements: HallElement[]): SentElements {
	const next: SentElements = { ...sent };
	for (const e of elements) {
		if (!e.id.startsWith('new-')) continue;
		const bodies = next[e.id] ?? [];
		const body = elementBody(e);
		if (!bodies.includes(body)) next[e.id] = [...bodies, body];
	}
	return next;
}

// The layout save replaces every stored element missing from its payload. Rebase the
// editor's snapshot onto the current server rows first: keep elements other devices
// added since the editor opened, drop ones they deleted (their update would 404).
export function rebaseElements(
	edited: HallElement[],
	base: HallElement[],
	remote: HallElement[],
	sent: SentElements | null,
): HallElement[] {
	const remoteById = new Map(remote.map((e) => [e.id, e]));
	const baseById = new Map(base.map((e) => [e.id, e]));
	const known = new Set([...base, ...edited].map((e) => e.id));
	// Take the remote row and overlay only the fields the editor changed, so another
	// device's edit survives, even when a reorder renumbered every zIndex.
	const rebase = (e: HallElement) => {
		const b = baseById.get(e.id), r = remoteById.get(e.id);
		if (!b || !r) return e;
		const overrides = Object.fromEntries(Object.entries(e).filter(([k, v]) => b[k as keyof HallElement] !== v)) as Partial<HallElement>;
		// A move or resize touches both axes of its pair: take the editor's pair whole, or the
		// save would combine its x with another device's y (or its width with their height).
		if ('x' in overrides || 'y' in overrides) Object.assign(overrides, { x: e.x, y: e.y });
		if ('width' in overrides || 'height' in overrides) Object.assign(overrides, { width: e.width, height: e.height });
		return { ...r, ...overrides } as HallElement;
	};
	// A save whose response was lost may have created our new elements already. Such a remote
	// row has a body this session sent for a new-* element (the server adds id and timestamps).
	// A retry within one edit session matches those bodies: the element takes the row's id and
	// sends its current fields, so the server updates the row instead of creating a duplicate.
	// Every body sent is recorded, so an element edited between two lost saves still matches on
	// the body of an earlier attempt. The match is a maximum bipartite matching (Kuhn's
	// augmenting paths seeded by a greedy pass), not a greedy pick per element: a greedy pick can
	// take the only row a sibling element can use and leave that sibling created again, which
	// stores one element too many. Edges are tried newest recorded body first, so a tie still
	// prefers an element's latest version. One row per element, one element per row. Every
	// unknown row no live element adopts is kept: it may be another device's element.
	// Accepted limits: an element the user deleted or undid after a lost save comes back on the
	// retry, and a retry after a save that created nothing can adopt another device's identical
	// new element.
	const unclaimed = remote.filter((e) => !known.has(e.id));
	// Newest first.
	const bodiesOf = (e: HallElement) => [...(sent?.[e.id] ?? [])].reverse();
	const items = edited.filter((e) => e.id.startsWith('new-') || remoteById.has(e.id)).map(rebase);
	const pending = items.filter((e) => bodiesOf(e).length > 0);
	// row id -> index in pending, plus the reverse: an augmenting path moves a row from one
	// element to another. The greedy pass first keeps the obvious pairing (row order, newest body
	// first), then each still-unmatched element looks for an augmenting path, which never lowers
	// the count and ends at a maximum matching.
	const rowOwner = new Map<string, number>();
	const ownedRow = new Map<number, string>();
	// Serialized once: a stored row is compared against every recorded body, so re-serializing it
	// per comparison dominated the save on a big layout.
	const rowBodies = new Map(unclaimed.map((row) => [row.id, elementBody(row)]));
	const take = (i: number, rowId: string) => {
		rowOwner.set(rowId, i);
		ownedRow.set(i, rowId);
	};
	for (const [i, e] of pending.entries()) {
		for (const b of bodiesOf(e)) {
			const row = unclaimed.find((r) => !rowOwner.has(r.id) && rowBodies.get(r.id) === b);
			if (row) {
				take(i, row.id);
				break;
			}
		}
	}
	const augment = (i: number, seen: Set<string>): boolean => {
		for (const b of bodiesOf(pending[i])) {
			for (const row of unclaimed) {
				if (rowBodies.get(row.id) !== b || seen.has(row.id)) continue;
				seen.add(row.id);
				const owner = rowOwner.get(row.id);
				if (owner === undefined || augment(owner, seen)) {
					take(i, row.id);
					return true;
				}
			}
		}
		return false;
	};
	pending.forEach((_, i) => {
		if (!ownedRow.has(i)) augment(i, new Set());
	});
	const adopted = new Map<string, string>();
	for (const [i, rowId] of ownedRow) adopted.set(pending[i].id, rowId);
	const taken = new Set(rowOwner.keys());
	return [
		...items.map((e) => (adopted.has(e.id) ? { ...e, id: adopted.get(e.id)! } : e)),
		...unclaimed.filter((row) => !taken.has(row.id)),
	];
}

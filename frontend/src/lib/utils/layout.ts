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

// The layout save replaces every stored element missing from its payload. Rebase the
// editor's snapshot onto the current server rows first: keep elements other devices
// added since the editor opened, drop ones they deleted (their update would 404).
export function rebaseElements(edited: HallElement[], base: HallElement[], remote: HallElement[], adoptOwnNew = false): HallElement[] {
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
	// row has the same fields as a new-* element (the server adds weddingId and timestamps).
	// Only a retry within one edit session (adoptOwnNew: an earlier save was sent, so its rows
	// may exist) adopts: the new-* element takes that row's id so the retry updates it instead
	// of creating a duplicate. Each remote row is claimed once, so identical new elements map
	// one-to-one. On the first save of a session every own new-* element stays a create and
	// every unknown remote row is kept, even one with the same body: that row may be another
	// device's identical new element.
	// shortcut: a new element edited after the failed save differs, so it still duplicates; a
	// failed save that created nothing still adopts another device's identical new element.
	const body = (e: HallElement) =>
		JSON.stringify([e.type, e.x, e.y, e.degree, e.width, e.height, e.name, e.color, e.textColor, e.strokeColor, e.opacity, e.zIndex]);
	const unclaimed = remote.filter((e) => !known.has(e.id));
	const claimed = new Set<string>();
	const adopt = (e: HallElement): HallElement => {
		if (!adoptOwnNew || !e.id.startsWith('new-')) return e;
		const r = unclaimed.find((row) => !claimed.has(row.id) && body(row) === body(e));
		if (!r) return e;
		claimed.add(r.id);
		return { ...e, id: r.id };
	};
	return [
		...edited.filter((e) => e.id.startsWith('new-') || remoteById.has(e.id)).map(rebase).map(adopt),
		...unclaimed.filter((e) => !claimed.has(e.id)),
	];
}

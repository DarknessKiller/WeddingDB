import { describe, it, expect } from 'vitest';
import { changedTables, rebaseTables, rebaseElements, defaultSlot, reorderElements, clampHallSize, clampElementSize, shouldBlockHallNavigation, HALL_MIN, HALL_MAX, ELEMENT_MIN, ELEMENT_MAX } from './layout';
import type { BanquetTable, HallElement } from '#lib/types/index.ts';

const t = (x: number, y: number): BanquetTable => ({
	id: crypto.randomUUID(), name: '', capacity: 10, x, y, degree: 0, isVip: false
});

const el = (id: string, zIndex: number): HallElement => ({
	id, type: 'box', x: 50, y: 50, degree: 0, width: 10, height: 10,
	name: '', color: '', textColor: '', strokeColor: '', opacity: 1, zIndex
});

describe('shouldBlockHallNavigation', () => {
	const nav = { shallow: false, type: 'goto', to: { url: { href: '/w1/tables' } } };

	it('lets a clean editor leave', () => {
		expect(shouldBlockHallNavigation(nav, false, false)).toBe(false);
	});
	it('blocks a dirty editor', () => {
		expect(shouldBlockHallNavigation(nav, true, false)).toBe(true);
	});
	it('lets the confirmed action through', () => {
		expect(shouldBlockHallNavigation(nav, true, true)).toBe(false);
	});
	it('never blocks a shallow goto that keeps the editor mounted', () => {
		expect(shouldBlockHallNavigation({ ...nav, shallow: true }, true, false)).toBe(false);
	});
	it('does not block without a target', () => {
		expect(shouldBlockHallNavigation(null, true, false)).toBe(false);
		expect(shouldBlockHallNavigation({ shallow: false, type: 'goto', to: { url: {} } }, true, false)).toBe(false);
	});
});

describe('defaultSlot', () => {
	const firstY = 5 + 90 / 20;
	it('returns first slot when empty', () => {
		const slot = defaultSlot([]);
		expect(slot.x).toBeCloseTo(100 / 6, 5);
		expect(slot.y).toBeCloseTo(firstY, 5);
	});
	it('advances along the row', () => {
		const slot = defaultSlot([t(100 / 6, firstY)]);
		expect(slot.x).toBeCloseTo((100 / 6) * 2, 5);
		expect(slot.y).toBeCloseTo(firstY, 5);
	});
	it('wraps to next row after 5 columns', () => {
		const tables = [
			t(100 / 6, firstY), t((100 / 6) * 2, firstY), t((100 / 6) * 3, firstY),
			t((100 / 6) * 4, firstY), t((100 / 6) * 5, firstY)
		];
		const slot = defaultSlot(tables);
		expect(slot.x).toBeCloseTo(100 / 6, 5);
		expect(slot.y).toBeCloseTo(5 + (90 / 20) * 2, 5);
	});
	it('keeps all 100 default slots inside 0–100 and distinct', () => {
		const tables: BanquetTable[] = [];
		for (let i = 0; i < 100; i++) {
			const slot = defaultSlot(tables);
			expect(slot.x).toBeGreaterThanOrEqual(0);
			expect(slot.x).toBeLessThanOrEqual(100);
			expect(slot.y).toBeGreaterThanOrEqual(0);
			expect(slot.y).toBeLessThanOrEqual(100);
			expect(tables.some((p) => Math.round(p.x) === Math.round(slot.x) && Math.round(p.y) === Math.round(slot.y))).toBe(false);
			tables.push(t(slot.x, slot.y));
		}
	});
	it('stays inside 0–100 past 30 tables, where the old grid left the allowed range', () => {
		const tables: BanquetTable[] = [];
		for (let i = 0; i < 30; i++) {
			const slot = defaultSlot(tables);
			tables.push(t(slot.x, slot.y));
		}
		const slot = defaultSlot(tables);
		expect(slot.x).toBeGreaterThanOrEqual(0);
		expect(slot.x).toBeLessThanOrEqual(100);
		expect(slot.y).toBeGreaterThanOrEqual(0);
		expect(slot.y).toBeLessThanOrEqual(100);
	});
});

describe('reorderElements', () => {
	const elements = [el('a', 0), el('b', 10), el('c', 20)];
	it('moves the selected element to either edge and renumbers z-indexes', () => {
		expect(reorderElements(elements, 'b', 'front').map(({ id, zIndex }) => ({ id, zIndex })))
			.toEqual([{ id: 'a', zIndex: 0 }, { id: 'c', zIndex: 10 }, { id: 'b', zIndex: 20 }]);
		expect(reorderElements(elements, 'b', 'back').map(({ id, zIndex }) => ({ id, zIndex })))
			.toEqual([{ id: 'b', zIndex: 0 }, { id: 'a', zIndex: 10 }, { id: 'c', zIndex: 20 }]);
	});
});

describe('clampHallSize', () => {
	it('keeps a hall size inside the editor bounds', () => {
		expect(clampHallSize(30)).toBe(HALL_MIN);
		expect(clampHallSize(9999)).toBe(HALL_MAX);
		expect(clampHallSize(Number.NaN)).toBe(HALL_MIN);
		expect(clampHallSize(860.7)).toBe(860);
	});
});

describe('clampElementSize', () => {
	it('keeps an element size inside the editor bounds', () => {
		expect(clampElementSize(0)).toBe(ELEMENT_MIN);
		expect(clampElementSize(-5)).toBe(ELEMENT_MIN);
		expect(clampElementSize(999)).toBe(ELEMENT_MAX);
		expect(clampElementSize(Number.NaN)).toBe(ELEMENT_MIN);
	});
});

describe('changedTables', () => {
	it('keeps only tables the editor changed, so untouched rows never overwrite other devices', () => {
		const a = t(10, 10), b = t(20, 20), c = t(30, 30);
		const edited = [{ ...a, x: 11 }, b, { ...c, isVip: true }];
		expect(changedTables(edited, [a, b, c]).map((x) => x.id)).toEqual([a.id, c.id]);
	});
	it('sends nothing when nothing moved', () => {
		const a = t(10, 10);
		expect(changedTables([{ ...a }], [a])).toEqual([]);
	});
	it('treats a table missing from the baseline as changed', () => {
		const a = t(10, 10);
		expect(changedTables([a], [])).toEqual([a]);
	});
});

describe('rebaseTables', () => {
	it('takes capacity, isVip and degree from the server for a moved table the editor left otherwise alone', () => {
		const a = { ...t(10, 10), capacity: 10, isVip: false };
		const moved = { ...a, x: 11 };
		expect(rebaseTables([moved], [a], [{ ...a, x: 40, degree: 90, capacity: 12, isVip: true }])).toEqual([{ ...moved, degree: 90, capacity: 12, isVip: true }]);
	});
	it('keeps the remote x, y and degree when the editor only changed capacity or isVip', () => {
		const a = t(10, 10);
		const edited = { ...a, capacity: 8 };
		expect(rebaseTables([edited], [a], [{ ...a, x: 30, y: 40, degree: 90 }])).toEqual([{ ...edited, x: 30, y: 40, degree: 90 }]);
	});
	it('keeps a capacity, isVip or degree value the editor changed', () => {
		const a = { ...t(10, 10), capacity: 10, isVip: false };
		const edited = { ...a, capacity: 8, isVip: true, degree: 45 };
		expect(rebaseTables([edited], [a], [{ ...a, capacity: 12, isVip: false, degree: 90 }])).toEqual([edited]);
	});
	it('keeps a table missing from the baseline', () => {
		const a = t(10, 10);
		expect(rebaseTables([a], [], [a])).toEqual([a]);
	});
	it('keeps the editor x when it only nudged y, never mixing axes with the remote move', () => {
		const a = t(10, 20);
		const edited = { ...a, y: 10 };
		expect(rebaseTables([edited], [a], [{ ...a, x: 70, y: 80, degree: 45 }])).toEqual([{ ...edited, degree: 45 }]);
	});
	it('drops a moved table another device deleted, so the save does not 404', () => {
		const a = t(10, 10);
		expect(rebaseTables([{ ...a, x: 11 }], [a], [])).toEqual([]);
	});
});

describe('rebaseElements', () => {
	it('keeps elements other devices added, so a full-replace save does not delete them', () => {
		const a = el('a', 0), bar = el('bar', 10);
		expect(rebaseElements([{ ...a, x: 1 }], [a], [a, bar]).map((e) => e.id)).toEqual(['a', 'bar']);
	});
	it('drops elements other devices deleted, so the save does not 404', () => {
		const a = el('a', 0), b = el('b', 10);
		expect(rebaseElements([a, b], [a, b], [a]).map((e) => e.id)).toEqual(['a']);
	});
	it('keeps unsaved new elements and the editor values', () => {
		const a = el('a', 0), fresh = el('new-1', 10);
		expect(rebaseElements([{ ...a, x: 9 }, fresh], [a], [a])).toEqual([{ ...a, x: 9 }, fresh]);
	});
	it('takes the remote row for an element the editor did not touch', () => {
		const a = el('a', 0), s = el('s', 10);
		expect(rebaseElements([{ ...a, x: 1 }, s], [a, s], [a, { ...s, x: 99 }])).toEqual([{ ...a, x: 1 }, { ...s, x: 99 }]);
	});
	it('keeps another device edit to fields the editor left alone, even after a reorder renumbers zIndex', () => {
		const a = el('a', 0), s = el('s', 10);
		const [rs, ra] = reorderElements([a, s], 'a', 'front');
		expect(rebaseElements([rs, ra], [a, s], [a, { ...s, x: 99 }])).toEqual([{ ...rs, x: 99 }, ra]);
	});
	it('does not duplicate a new element whose earlier save committed but lost its response', () => {
		const a = el('a', 0), fresh = el('new-1', 10);
		const committed = { ...fresh, id: 'server-uuid', weddingId: 'w', createdAt: 't' };
		expect(rebaseElements([a, fresh], [a], [a, committed], true).map((e) => e.id)).toEqual(['a', 'server-uuid']);
	});
	it('creates a new element and keeps another device identical row on the first save of a session', () => {
		const fresh = el('new-1', 10);
		const theirs = { ...fresh, id: 'server-uuid', weddingId: 'w' };
		expect(rebaseElements([fresh], [], [theirs], false).map((e) => e.id)).toEqual(['new-1', 'server-uuid']);
	});
	it('maps two identical new elements to two distinct committed rows', () => {
		const one = el('new-1', 10), two = el('new-2', 10);
		const r1 = { ...one, id: 'server-1', weddingId: 'w' }, r2 = { ...one, id: 'server-2', weddingId: 'w' };
		expect(rebaseElements([one, two], [], [r1, r2], true).map((e) => e.id)).toEqual(['server-1', 'server-2']);
	});
	it('leaves the extra new element a create when only one committed row matches', () => {
		const one = el('new-1', 10), two = el('new-2', 10);
		const r1 = { ...one, id: 'server-1', weddingId: 'w' };
		expect(rebaseElements([one, two], [], [r1], true).map((e) => e.id)).toEqual(['server-1', 'new-2']);
	});
	it('takes both editor x and y when it only nudged x, never mixing axes with the remote move', () => {
		const a = el('a', 0);
		const edited = { ...a, x: 60 };
		expect(rebaseElements([edited], [a], [{ ...a, x: 70, y: 80 }])).toEqual([edited]);
	});
	it('takes both editor width and height when it only resized width', () => {
		const a = el('a', 0);
		const edited = { ...a, width: 20 };
		expect(rebaseElements([edited], [a], [{ ...a, width: 30, height: 40 }])).toEqual([edited]);
	});
	it('does not resurrect an element the editor deleted', () => {
		const a = el('a', 0), b = el('b', 10);
		expect(rebaseElements([a], [a, b], [a, b]).map((e) => e.id)).toEqual(['a']);
	});
});

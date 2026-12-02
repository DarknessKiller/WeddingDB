import { describe, it, expect } from 'vitest';
import { changedTables, rebaseTables, rebaseElements, recordSentElements, elementBody, type SentElements, defaultSlot, reorderElements, clampHallSize, clampElementSize, shouldBlockHallNavigation, HALL_MIN, HALL_MAX, ELEMENT_MIN, ELEMENT_MAX } from './layout';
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
	// What HallMap's saveNow does: rebase against the current server rows, then record the send
	// from the editor's elements. Every save of one edit session passes the same baseline.
	const save = (editor: HallElement[], base: HallElement[], remote: HallElement[], sent: SentElements | null) => ({
		payload: rebaseElements(editor, base, remote, sent),
		sent: recordSentElements(sent, editor),
	});
	const stored = (e: HallElement, id: string) => ({ ...e, id, weddingId: 'w', createdAt: 't' });

	it('keeps elements other devices added, so a full-replace save does not delete them', () => {
		const a = el('a', 0), bar = el('bar', 10);
		expect(rebaseElements([{ ...a, x: 1 }], [a], [a, bar], null).map((e) => e.id)).toEqual(['a', 'bar']);
	});
	it('drops elements other devices deleted, so the save does not 404', () => {
		const a = el('a', 0), b = el('b', 10);
		expect(rebaseElements([a, b], [a, b], [a], null).map((e) => e.id)).toEqual(['a']);
	});
	it('keeps unsaved new elements and the editor values', () => {
		const a = el('a', 0), fresh = el('new-1', 10);
		expect(rebaseElements([{ ...a, x: 9 }, fresh], [a], [a], null)).toEqual([{ ...a, x: 9 }, fresh]);
	});
	it('takes the remote row for an element the editor did not touch', () => {
		const a = el('a', 0), s = el('s', 10);
		expect(rebaseElements([{ ...a, x: 1 }, s], [a, s], [a, { ...s, x: 99 }], null)).toEqual([{ ...a, x: 1 }, { ...s, x: 99 }]);
	});
	it('keeps another device edit to fields the editor left alone, even after a reorder renumbers zIndex', () => {
		const a = el('a', 0), s = el('s', 10);
		const [rs, ra] = reorderElements([a, s], 'a', 'front');
		expect(rebaseElements([rs, ra], [a, s], [a, { ...s, x: 99 }], null)).toEqual([{ ...rs, x: 99 }, ra]);
	});
	it('does not duplicate a new element whose earlier save committed but lost its response', () => {
		const a = el('a', 0), fresh = el('new-1', 10);
		const first = save([a, fresh], [a], [a], null);
		expect(save([a, fresh], [a], [a, stored(fresh, 'server-uuid')], first.sent).payload).toEqual([a, { ...fresh, id: 'server-uuid' }]);
	});
	it('keeps every save of a session adopting the same row after lost responses and edits', () => {
		const fresh = el('new-1', 10);
		// Save 1 commits as R1 at x=50, response lost.
		const first = save([fresh], [], [], null);
		expect(first.payload.map((e) => e.id)).toEqual(['new-1']);
		// Edit to x=70, retry: adopts R1 and sends x=70 under it. That commits too, response lost.
		const second = save([{ ...fresh, x: 70 }], [], [stored(fresh, 'R1')], first.sent);
		expect(second.payload).toEqual([{ ...fresh, x: 70, id: 'R1' }]);
		// Edit to x=90, retry: still one element, still R1.
		const third = save([{ ...fresh, x: 90 }], [], [stored({ ...fresh, x: 70 }, 'R1')], second.sent);
		expect(third.payload).toEqual([{ ...fresh, x: 90, id: 'R1' }]);
	});
	it('adopts the row a sibling needs too, instead of creating an extra element', () => {
		const a = el('new-1', 10), b = el('new-2', 10), moved = { ...a, x: 70 };
		// Save 1 (lost) commits R_A at the moved body and R_B at the shared default body.
		const rows = [stored(moved, 'R_A'), stored(a, 'R_B')];
		for (const editor of [[a, b], [b, a]]) {
			for (const remote of [rows, [...rows].reverse()]) {
				const first = save([moved, b], [], [], null);
				// Save 2 is rejected: nothing is stored, but A's undone body is now recorded.
				const rejected = save(editor, [], remote, first.sent);
				expect(rejected.payload.map((e) => e.id).every((id) => !id.startsWith('new-'))).toBe(true);
				const third = save(editor, [], remote, rejected.sent);
				expect(third.payload).toHaveLength(2);
				expect(new Set(third.payload.map((e) => e.id))).toEqual(new Set(['R_A', 'R_B']));
			}
		}
	});
	it('matches three identical elements through lost and rejected saves without creating any', () => {
		const a = el('new-1', 10), b = el('new-2', 10), c = el('new-3', 10);
		const p = { ...a, x: 70 }, q = { ...b, x: 30 };
		// Save 1 (lost) creates R1, R2, R3 with the default body.
		const first = save([a, b, c], [], [], null);
		// Saves 2 and 3 (lost) move R1 to p and R2 to q.
		const second = save([p, b, c], [], [stored(a, 'R1'), stored(b, 'R2'), stored(c, 'R3')], first.sent);
		const third = save([p, q, c], [], [stored(p, 'R1'), stored(b, 'R2'), stored(c, 'R3')], second.sent);
		const rows = [stored(p, 'R1'), stored(q, 'R2'), stored(c, 'R3')];
		// Both moves are undone; the rejected save records the default body again.
		for (const editor of [[a, b, c], [c, a, b], [b, c, a]]) {
			for (const remote of [rows, [...rows].reverse()]) {
				const rejected = save(editor, [], remote, third.sent);
				const retried = save(editor, [], remote, rejected.sent);
				expect(retried.payload).toHaveLength(3);
				expect(new Set(retried.payload.map((e) => e.id))).toEqual(new Set(['R1', 'R2', 'R3']));
			}
		}
	});
	it('keeps identical new elements on their own rows when the server returns them in another order', () => {
		const one = el('new-1', 10), two = el('new-2', 10), moved = { ...one, x: 70 };
		// Save 1 creates both rows with the same body, response lost.
		const first = save([one, two], [], [], null);
		// Save 2 adopts R1 for new-1 and R2 for new-2, then sends R1 with the moved body.
		const second = save([moved, two], [], [stored(one, 'R1'), stored(two, 'R2')], first.sent);
		expect(second.payload).toEqual([{ ...moved, id: 'R1' }, { ...two, id: 'R2' }]);
		// Save 3 sees R1 at the moved body; rows may come back in either order.
		for (const rows of [[stored(two, 'R2'), stored(moved, 'R1')], [stored(moved, 'R1'), stored(two, 'R2')]]) {
			expect(save([moved, two], [], rows, second.sent).payload).toEqual([{ ...moved, id: 'R1' }, { ...two, id: 'R2' }]);
		}
	});
	it('gives two identical new elements one row each, in any editor order', () => {
		const one = el('new-1', 10), two = el('new-2', 10), moved = { ...one, x: 70 };
		for (const editor of [[moved, two], [two, moved]]) {
			const first = save(editor, [], [], null);
			const second = save(editor, [], [stored(one, 'R1'), stored(two, 'R2')], first.sent);
			const third = save(editor, [], [stored(two, 'R2'), stored(moved, 'R1')], second.sent);
			expect(third.payload).toHaveLength(2);
			expect(new Set(third.payload.map((e) => e.id))).toEqual(new Set(['R1', 'R2']));
		}
	});
	it('falls back to an older body only when no row matches the newest one', () => {
		const fresh = el('new-1', 10);
		// The second save was lost without storing x=70: only the x=50 row exists.
		const sent = recordSentElements(recordSentElements(null, [fresh]), [{ ...fresh, x: 70 }]);
		expect(rebaseElements([{ ...fresh, x: 90 }], [], [stored(fresh, 'R1')], sent).map((e) => e.id)).toEqual(['R1']);
	});
	it('keeps adopting one row over four saves with a lost response and an edit between each', () => {
		const fresh = el('new-1', 10);
		let sent: SentElements | null = null;
		let row = stored(fresh, 'R1');
		for (const [i, x] of [50, 70, 80, 90].entries()) {
			// Save 1 has no row yet; every later save finds the row the previous one stored.
			const result = save([{ ...fresh, x }], [], i === 0 ? [] : [row], sent);
			sent = result.sent;
			expect(result.payload).toEqual([i === 0 ? { ...fresh, x } : { ...fresh, x, id: 'R1' }]);
			row = stored({ ...fresh, x }, 'R1');
		}
	});
	it('adopts a stored row for an element whose colour is undefined', () => {
		const blank = { ...el('new-1', 10), color: undefined } as unknown as HallElement;
		const sent = recordSentElements(null, [blank]);
		expect(sent['new-1']).toHaveLength(1);
		expect(rebaseElements([blank], [], [stored(el('x', 10), 'R1')], sent).map((e) => e.id)).toEqual(['R1']);
	});
	it('keeps the row of an element deleted after a lost save, under its own id', () => {
		const fresh = el('new-1', 10);
		const sent = recordSentElements(null, [fresh]);
		// The row is kept, so it stays in the payload with its server id and is never a known id
		// to delete: HallMap sends the baseline ids only.
		expect(rebaseElements([], [], [stored(fresh, 'R1')], sent).map((e) => e.id)).toEqual(['R1']);
	});
	it('creates a new element and keeps another device identical row on the first save of a session', () => {
		const fresh = el('new-1', 10);
		expect(save([fresh], [], [stored(fresh, 'server-uuid')], null).payload.map((e) => e.id)).toEqual(['new-1', 'server-uuid']);
	});
	it('maps two identical new elements to two distinct committed rows', () => {
		const one = el('new-1', 10), two = el('new-2', 10);
		const sent = recordSentElements(null, [one, two]);
		expect(rebaseElements([one, two], [], [stored(one, 'server-1'), stored(one, 'server-2')], sent).map((e) => e.id)).toEqual(['server-1', 'server-2']);
	});
	it('matches 200 new elements against 100 rows without reserializing a row per comparison', () => {
		const elements = Array.from({ length: 200 }, (_, i) => el(`new-${i}`, 10));
		let sent: SentElements | null = null;
		// Five recorded bodies each, the earliest matching every stored row.
		for (const x of [50, 55, 60, 65, 70]) sent = recordSentElements(sent, elements.map((e) => ({ ...e, x })));
		const rows = Array.from({ length: 100 }, (_, i) => stored({ ...el(`r${i}`, 10) }, `R${i}`));
		const started = performance.now();
		const payload = rebaseElements(elements, [], rows, sent);
		const elapsed = performance.now() - started;
		expect(payload.filter((e) => !e.id.startsWith('new-'))).toHaveLength(100);
		expect(payload.filter((e) => e.id.startsWith('new-'))).toHaveLength(100);
		expect(elapsed).toBeLessThan(500);
	});
	it('leaves the extra new element a create when only one committed row matches', () => {
		const one = el('new-1', 10), two = el('new-2', 10);
		const sent = recordSentElements(null, [one, two]);
		expect(rebaseElements([one, two], [], [stored(one, 'server-1')], sent).map((e) => e.id)).toEqual(['server-1', 'new-2']);
	});
	it('takes both editor x and y when it only nudged x, never mixing axes with the remote move', () => {
		const a = el('a', 0);
		const edited = { ...a, x: 60 };
		expect(rebaseElements([edited], [a], [{ ...a, x: 70, y: 80 }], null)).toEqual([edited]);
	});
	it('takes both editor width and height when it only resized width', () => {
		const a = el('a', 0);
		const edited = { ...a, width: 20 };
		expect(rebaseElements([edited], [a], [{ ...a, width: 30, height: 40 }], null)).toEqual([edited]);
	});
	it('does not resurrect an element the editor deleted', () => {
		const a = el('a', 0), b = el('b', 10);
		expect(rebaseElements([a], [a, b], [a, b], null).map((e) => e.id)).toEqual(['a']);
	});
});

// The session record HallMap keeps: what a save sent, so a retry knows which rows it may
// have created. Reset is null, assigned where HallMap leaves edit mode or reopens a baseline.
describe('recordSentElements', () => {
	it('records only new-* elements, keeping every body sent for one id', () => {
		const a = el('a', 0), fresh = el('new-1', 10);
		const once = recordSentElements(null, [a, fresh]);
		expect(once).toEqual({ 'new-1': [elementBody(fresh)] });
		const twice = recordSentElements(once, [{ ...fresh, x: 70 }]);
		expect(twice['new-1']).toHaveLength(2);
		expect(recordSentElements(twice, [fresh])['new-1']).toHaveLength(2);
	});
	it('records the body the server stores, so a colourless element matches its row', () => {
		const blank = { ...el('new-1', 10), color: undefined, opacity: 4 } as unknown as HallElement;
		expect(elementBody(blank)).toBe(elementBody({ ...el('new-1', 10), color: '', opacity: 1 }));
	});
});

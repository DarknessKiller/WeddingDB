import { describe, expect, it } from 'vitest';
import { csvToGuests, dropImportedRows, parseCsv, pickImportAttempt, pushImportAttempt, recordImportWritten, resolveImportTables, reuseImportIds, unquoteField, writtenImportIds, type ImportAttempt } from './csv';

describe('parseCsv', () => {
	it('throws on an unterminated quote instead of swallowing the rest of the file', () => {
		expect(() => parseCsv('name\n"Bob,1\nAlice,2\n')).toThrow(/Unterminated quote/);
	});

	it('treats spaces before an opening quote as padding', () => {
		expect(parseCsv('a, "Smith, Jr"')).toEqual([['a', 'Smith, Jr']]);
	});

	it('keeps commas and quotes inside quoted fields', () => {
		const rows = parseCsv('Name,Notes\n"Doe, Jane","No beef, extra rice"\n"He said ""hi""",ok');
		expect(rows[1][0]).toBe('Doe, Jane');
		expect(rows[1][1]).toBe('No beef, extra rice');
		expect(rows[2][0]).toBe('He said "hi"');
	});

	it('accepts CRLF and drops blank trailing rows', () => {
		expect(parseCsv('a,b\r\n1,2\r\n')).toEqual([
			['a', 'b'],
			['1', '2']
		]);
	});

	it('strips an Excel BOM so a quoted first header still parses', () => {
		expect(parseCsv('\uFEFF"Name","Pax"\n"Tan",2')[0]).toEqual(['Name', 'Pax']);
	});

	it('ends a row on a bare CR (old Mac line endings)', () => {
		expect(parseCsv('a,b\r1,2\r')).toEqual([
			['a', 'b'],
			['1', '2']
		]);
	});

	it('reads a newline inside a quoted field', () => {
		expect(parseCsv('a\n"line1\nline2"')[1][0]).toBe('line1\nline2');
	});
});

describe('unquoteField', () => {
	it('removes only the export formula guard', () => {
		expect(unquoteField("'=HYPERLINK(1)")).toBe('=HYPERLINK(1)');
		expect(unquoteField("'Quoted Name")).toBe("'Quoted Name");
	});
});

describe('csvToGuests', () => {
	const header = 'name,email,pax,rsvp,vip,notes,table,seat';

	it('clamps pax and normalizes known RSVP spellings', () => {
		const { guests } = csvToGuests(parseCsv(header + '\nAlice,a@example.com,51,Yes,true,ok,Table 1,3'));
		expect(guests[0].pax).toBe(50);
		expect(guests[0].rsvp).toBe('confirmed');
		expect(guests[0].isVip).toBe(true);
	});

	it('drops rows the API would reject for length', () => {
		const long = 'x'.repeat(256);
		const { guests, dropped } = csvToGuests(parseCsv(header + '\n' + long + ',,,,,,'));
		expect(guests).toHaveLength(0);
		expect(dropped).toBe(1);
	});
});

describe('csvToGuests dietary and table resolution', () => {
	it('drops a non-positive seat', () => {
		expect(csvToGuests(parseCsv('name,table,seat\nAlice,Table 1,-1')).guests[0].seat).toBeUndefined();
	});

	it('drops a row with a dietary item over the limit', () => {
		const { guests, dropped } = csvToGuests(parseCsv('name,dietary\nAlice,' + 'x'.repeat(101)));
		expect(guests).toHaveLength(0);
		expect(dropped).toBe(1);
	});

	it('drops a row with an email the API would reject', () => {
		const { guests, dropped } = csvToGuests(parseCsv('name,email\nAlice,not-an-email\nBob,bob@x.io\nCara,'));
		expect(guests.map((g) => g.name)).toEqual(['Bob', 'Cara']);
		expect(dropped).toBe(1);
	});

	it('counts caps in code points, not UTF-16 units', () => {
		const { guests, dropped } = csvToGuests(parseCsv('name,dietary\n' + '😀'.repeat(60) + ',' + '😀'.repeat(60)));
		expect(guests).toHaveLength(1);
		expect(dropped).toBe(0);
		expect(guests[0].dietary[0]).toHaveLength(120);
	});

	it('drops the seat when the table name does not resolve', () => {
		const { rows, unresolved } = resolveImportTables(
			[
				{ table: 'Table 1', seat: 3 },
				{ table: 'Gone', seat: 4 },
				{ seat: 5 }
			],
			[{ id: 't1', name: 'table 1', capacity: 10 }]
		);
		expect(rows[0]).toMatchObject({ tableId: 't1', seat: 3 });
		expect(rows[1]).toMatchObject({ tableId: undefined, seat: undefined });
		expect(rows[2].seat).toBeUndefined();
		expect(unresolved).toBe(2);
	});

	it('drops a seat range the table cannot hold, keeping the table', () => {
		const { rows, unresolved } = resolveImportTables(
			[
				{ table: 'T1', seat: 9, pax: 2 },
				{ table: 'T1', seat: 9, pax: 3 },
				{ table: 'T1', seat: 11 }
			],
			[{ id: 't1', name: 't1', capacity: 10 }]
		);
		expect(rows[0]).toMatchObject({ tableId: 't1', seat: 9 });
		expect(rows[1]).toMatchObject({ tableId: 't1', seat: undefined });
		expect(rows[2]).toMatchObject({ tableId: 't1', seat: undefined });
		expect(unresolved).toBe(2);
	});

	it('drops a seat an earlier row of the same file already holds', () => {
		const { rows, unresolved } = resolveImportTables(
			[
				{ table: 'T1', seat: 1 },
				{ table: 'T1', seat: 1 }
			],
			[{ id: 't1', name: 't1', capacity: 10 }]
		);
		expect(rows[0]).toMatchObject({ tableId: 't1', seat: 1 });
		expect(rows[1]).toMatchObject({ tableId: 't1', seat: undefined });
		expect(unresolved).toBe(1);
	});

	it('drops a party range that crosses a seat an earlier row holds', () => {
		const { rows, unresolved } = resolveImportTables(
			[
				{ table: 'T1', seat: 3, pax: 2 },
				{ table: 'T1', seat: 4, pax: 2 }
			],
			[{ id: 't1', name: 't1', capacity: 10 }]
		);
		expect(rows[0]).toMatchObject({ tableId: 't1', seat: 3 });
		expect(rows[1]).toMatchObject({ tableId: 't1', seat: undefined });
		expect(unresolved).toBe(1);
	});

	it('leaves a later row unassigned once the table pax cap is reached', () => {
		const { rows, unresolved } = resolveImportTables(
			[
				{ table: 'T1', seat: 1, pax: 3 },
				{ table: 'T1', seat: 4, pax: 3 },
				{ table: 'T1', pax: 5 }
			],
			[{ id: 't1', name: 't1', capacity: 6 }]
		);
		expect(rows[0]).toMatchObject({ tableId: 't1', seat: 1 });
		expect(rows[1]).toMatchObject({ tableId: 't1', seat: 4 });
		expect(rows[2]).toMatchObject({ tableId: undefined, seat: undefined });
		expect(unresolved).toBe(1);
	});

	it('drops a seat a guest already on the table holds', () => {
		const { rows, unresolved } = resolveImportTables(
			[
				{ table: 'T1', seat: 2 },
				{ table: 'T1', seat: 4 }
			],
			[{ id: 't1', name: 't1', capacity: 10 }],
			{},
			{ t1: [2, 3] }
		);
		expect(rows[0]).toMatchObject({ tableId: 't1', seat: undefined });
		expect(rows[1]).toMatchObject({ tableId: 't1', seat: 4 });
		expect(unresolved).toBe(1);
	});

	it('leaves a row unassigned when two tables share the name', () => {
		const { rows, unresolved } = resolveImportTables(
			[{ table: 'Table 5', seat: 1 }],
			[
				{ id: 't1', name: 'Table 5', capacity: 10 },
				{ id: 't2', name: ' table 5 ', capacity: 10 }
			]
		);
		expect(rows[0]).toMatchObject({ tableId: undefined, seat: undefined });
		expect(unresolved).toBe(1);
	});

	it('counts guests already on the table before the CSV rows', () => {
		const { rows, unresolved } = resolveImportTables(
			[
				{ table: 'T1', seat: 9, pax: 3 },
				{ table: 'T1', seat: 9, pax: 2 }
			],
			[{ id: 't1', name: 't1', capacity: 10 }],
			{ t1: 8 }
		);
		expect(rows[0]).toMatchObject({ tableId: undefined, seat: undefined });
		expect(rows[1]).toMatchObject({ tableId: 't1', seat: 9 });
		expect(unresolved).toBe(1);
	});
});

// A retry after a partly failed chunked import: the server already holds the rows an
// earlier chunk wrote, under the same client ids the preview carries again.
describe('dropImportedRows', () => {
	const tables = [{ id: 't1', name: 't1', capacity: 10 }];
	// Chunk 1 landed: two 3-pax parties fill seats 1-6 of t1.
	type Row = { id?: string; table: string; seat?: number; pax?: number };
	const retry: Row[] = [
		{ id: 'g1', table: 'T1', seat: 1, pax: 3 },
		{ id: 'g2', table: 'T1', seat: 4, pax: 3 },
		{ id: 'g3', table: 'T1', seat: 7, pax: 2 }
	];

	it('drops the rows the server already holds, keeping one without an id', () => {
		expect(dropImportedRows([...retry, { table: 'T1' }], ['g1', 'g2']).map((r) => r.id)).toEqual(['g3', undefined]);
	});

	it('keeps the remaining rows seated when a retry re-sends rows an earlier chunk wrote', () => {
		// What the retry resolved to before the fix: the written rows count twice.
		const before = resolveImportTables(retry, tables, { t1: 6 }, { t1: [1, 2, 3, 4, 5, 6] });
		expect(before.rows.at(-1)?.seat).toBeUndefined();
		const { rows, unresolved } = resolveImportTables(dropImportedRows(retry, ['g1', 'g2']), tables, { t1: 6 }, { t1: [1, 2, 3, 4, 5, 6] });
		expect(unresolved).toBe(0);
		expect(rows).toEqual([{ id: 'g3', table: 'T1', seat: 7, pax: 2, tableId: 't1' }]);
	});

	it('drops a row an earlier chunk wrote that the user then deleted', () => {
		// Chunk 1 wrote g1 and g2; the user deleted both, so the guest list is empty.
		const attempts = recordImportWritten([{ wid: 'w', rows: retry }], 'w', retry, retry.slice(0, 2));
		const pending = dropImportedRows(retry, writtenImportIds(attempts, 'w'));
		expect(pending.map((r) => r.id)).toEqual(['g3']);
		// The deleted rows no longer hold its seats: g3 keeps seat 7.
		const { rows, unresolved } = resolveImportTables(pending, tables, { t1: 6 }, { t1: [1, 2, 3, 4, 5, 6] });
		expect(unresolved).toBe(0);
		expect(rows).toEqual([{ id: 'g3', table: 'T1', seat: 7, pax: 2, tableId: 't1' }]);
	});

	it('records written ids on this wedding\'s attempt only', () => {
		// Both weddings hold the same rows array, so only the wid check tells them apart.
		const attempts = recordImportWritten([{ wid: 'other', rows: retry, written: ['x1'] }, { wid: 'w', rows: retry }], 'w', retry, retry.slice(0, 1));
		expect(writtenImportIds(attempts, 'w')).toEqual(['g1']);
		expect(writtenImportIds(attempts, 'other')).toEqual(['x1']);
	});
});

// Picking the same file again after a failed import: the client ids must survive, or the rows
// an earlier chunk wrote are imported twice.
describe('reuseImportIds', () => {
	const rows = [{ name: 'Ada', pax: 2 }, { name: 'Bo', email: 'bo@x.com' }];

	it('reuses the ids minted for the same file picked again', () => {
		let n = 0;
		const first = reuseImportIds(rows, [], () => `g${++n}`);
		expect(first.map((r) => r.id)).toEqual(['g1', 'g2']);
		const again = reuseImportIds(rows.map((r) => ({ ...r })), first, () => `g${++n}`);
		expect(again.map((r) => r.id)).toEqual(['g1', 'g2']);
		expect(n).toBe(2);
	});

	it('keeps every other id when one bad row is fixed', () => {
		let n = 0;
		const file = [{ name: 'Ada', pax: 2 }, { name: 'Bo' }, { name: 'Cy' }];
		const first = reuseImportIds(file, [], () => `g${++n}`);
		expect(first.map((r) => r.id)).toEqual(['g1', 'g2', 'g3']);
		const fixed = reuseImportIds([file[0], file[1], { name: 'Cy', pax: 4 }], first, () => `g${++n}`);
		expect(fixed.map((r) => r.id)).toEqual(['g1', 'g2', 'g4']);
	});

	it('maps identical rows one-to-one in order', () => {
		let n = 0;
		const twins = [{ name: 'Ada' }, { name: 'Ada' }];
		const first = reuseImportIds(twins, [], () => `g${++n}`);
		expect(first.map((r) => r.id)).toEqual(['g1', 'g2']);
		expect(reuseImportIds(twins, first, () => `g${++n}`).map((r) => r.id)).toEqual(['g1', 'g2']);
		const oneMore = reuseImportIds([...twins, { name: 'Ada' }], first, () => `g${++n}`);
		expect(oneMore.map((r) => r.id)).toEqual(['g1', 'g2', 'g3']);
	});

	it('keeps the id of a row moved to a new position', () => {
		let n = 0;
		const first = reuseImportIds(rows, [], () => `g${++n}`);
		expect(reuseImportIds([rows[1], rows[0]], first, () => `g${++n}`).map((r) => r.id)).toEqual(['g2', 'g1']);
	});

	it('mints ids for rows the file adds', () => {
		let n = 0;
		const first = reuseImportIds(rows, [], () => `g${++n}`);
		expect(reuseImportIds([...rows, { name: 'Cy' }], first, () => `g${++n}`).map((r) => r.id)).toEqual(['g1', 'g2', 'g3']);
	});

	it('mints ids when nothing was read before, so a wedding switch cannot reuse them', () => {
		let n = 0;
		expect(reuseImportIds(rows, [], () => `n${++n}`).map((r) => r.id)).toEqual(['n1', 'n2']);
	});
});

// Which unfinished attempt a freshly picked file retries: importing another file in between must
// not cost the earlier file its client ids.
describe('pickImportAttempt', () => {
	const fileA = [{ name: 'Ada' }, { name: 'Bo' }, { name: 'Cy' }];
	const fileB = [{ name: 'Zed' }, { name: 'Yan' }];

	it('reuses the ids of the same file after another file was imported in between', () => {
		let n = 0;
		const a = reuseImportIds(fileA, [], () => `a${++n}`);
		const b = reuseImportIds(fileB, pickImportAttempt(fileB, [a]) ?? [], () => `b${++n}`);
		expect(b.map((r) => r.id)).toEqual(['b4', 'b5']);
		const again = reuseImportIds(fileA, pickImportAttempt(fileA, [a, b]) ?? [], () => `n${++n}`);
		expect(again.map((r) => r.id)).toEqual(['a1', 'a2', 'a3']);
	});

	it('reuses nothing from an unrelated file that shares one identical row', () => {
		let n = 0;
		const a = reuseImportIds(fileA, [], () => `a${++n}`);
		const other = [{ name: 'Ada' }, { name: 'Zed' }, { name: 'Yan' }, { name: 'Xan' }];
		expect(pickImportAttempt(other, [a])).toBeNull();
		expect(reuseImportIds(other, [], () => `n${++n}`).map((r) => r.id)).toEqual(['n4', 'n5', 'n6', 'n7']);
	});

	it('picks the attempt a retry with one edited row came from', () => {
		let n = 0;
		const a = reuseImportIds(fileA, [], () => `a${++n}`);
		const edited = [fileA[0], fileA[1], { name: 'Cy', pax: 4 }];
		const chosen = pickImportAttempt(edited, [a]);
		expect(chosen).toBe(a);
		expect(reuseImportIds(edited, chosen ?? [], () => `n${++n}`).map((r) => r.id)).toEqual(['a1', 'a2', 'n4']);
	});

	it('picks the better-matching attempt of two unfinished ones', () => {
		let n = 0;
		const a = reuseImportIds(fileA, [], () => `a${++n}`);
		const b = reuseImportIds(fileB, [], () => `b${++n}`);
		expect(pickImportAttempt(fileA, [a, b])).toBe(a);
		expect(pickImportAttempt(fileB, [a, b])).toBe(b);
	});

	it('prefers the newest attempt when two match equally', () => {
		const older = [{ name: 'Ada', id: 'o1' }];
		const newer = [{ name: 'Ada', id: 'o2' }];
		expect(pickImportAttempt([{ name: 'Ada' }], [older, newer])).toBe(newer);
	});
});

// The attempts list must survive retries of another file: a re-pick rebuilds the preview array
// with the same ids, so an array-identity rule would add a copy each time and evict it.
describe('pushImportAttempt', () => {
	type Row = { id: string; name: string };

	it('keeps another file after a failed import is re-picked five times', () => {
		const x: Row[] = [{ id: 'x1', name: 'Ada' }];
		let list = pushImportAttempt([], 'w', x, 5);
		for (let i = 0; i < 5; i++) {
			list = pushImportAttempt(list, 'w', [{ id: 'y1', name: 'Bo' }], 5);
			expect(list.some((a) => a.rows === x)).toBe(true);
		}
		expect(list).toHaveLength(2);
	});

	it('replaces the entry of a re-picked file instead of adding a copy', () => {
		const list = pushImportAttempt(pushImportAttempt([], 'w', [{ id: 'a1', name: 'Ada' }], 5), 'w', [{ id: 'a1', name: 'Ada' }], 5);
		expect(list).toHaveLength(1);
	});

	it('keeps an older attempt whose rows the new preview lacks', () => {
		const older: Row[] = [{ id: 'a1', name: 'Ada' }, { id: 'a2', name: 'Bo' }];
		const retry: Row[] = [{ id: 'a1', name: 'Ada' }];
		expect(pushImportAttempt(pushImportAttempt([], 'w', older, 5), 'w', retry, 5).map((a) => a.rows)).toEqual([older, retry]);
	});

	it('never drops another wedding entry that shares ids', () => {
		const list = pushImportAttempt(pushImportAttempt([], 'other', [{ id: 'a1', name: 'Ada' }], 5), 'w', [{ id: 'a1', name: 'Ada' }], 5);
		expect(list).toHaveLength(2);
	});

	it('still drops the oldest entry past the cap', () => {
		let list: ImportAttempt<Row>[] = [];
		for (let i = 0; i < 6; i++) list = pushImportAttempt(list, 'w', [{ id: `g${i}`, name: 'Ada' }], 5);
		expect(list.map((a) => a.rows[0].id)).toEqual(['g1', 'g2', 'g3', 'g4', 'g5']);
	});

	it('carries the written ids of the entry it replaces', () => {
		const first: Row[] = [{ id: 'g1', name: 'Ada' }, { id: 'g2', name: 'Bo' }];
		const reimported = first.map((r) => ({ ...r }));
		const seeded = recordImportWritten(pushImportAttempt<Row>([], 'w', first, 5), 'w', first, first);
		const list = pushImportAttempt(seeded, 'w', reimported, 5);
		expect(list).toHaveLength(1);
		expect(writtenImportIds(list, 'w')).toEqual(['g1', 'g2']);
	});
});

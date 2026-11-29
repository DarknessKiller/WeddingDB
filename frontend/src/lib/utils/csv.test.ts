import { describe, expect, it } from 'vitest';
import { csvToGuests, parseCsv, resolveImportTables, unquoteField } from './csv';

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

import { describe, expect, it } from 'vitest';
import { nextTableName, tableName } from './tableName.ts';

const tables = [
	{ id: 't1', name: 'Rose' },
	{ id: 't2', name: '  ' },
];

describe('tableName', () => {
	it('returns the name of a known table', () => {
		expect(tableName('t1', tables)).toBe('Rose');
	});

	it('falls back when the id is unknown or the name is blank', () => {
		expect(tableName('gone', tables)).toBe('Unknown table');
		expect(tableName('t2', tables)).toBe('Unknown table');
		expect(tableName('gone', tables, 'Table')).toBe('Table');
	});

	it('returns a dash when there is no id', () => {
		expect(tableName(null, tables)).toBe('—');
		expect(tableName(undefined, tables)).toBe('—');
		expect(tableName('', tables)).toBe('—');
	});
});

describe('nextTableName', () => {
	it('starts at Table 1 when nothing is taken', () => {
		expect(nextTableName([])).toBe('Table 1');
		expect(nextTableName([{ name: 'Rose' }])).toBe('Table 1');
	});

	it('fills the gap left by a deleted middle table', () => {
		expect(nextTableName([{ name: 'Table 1' }, { name: 'Table 3' }])).toBe('Table 2');
	});

	it('compares trimmed and case-insensitively', () => {
		expect(nextTableName([{ name: ' table 1 ' }, { name: 'TABLE 2' }])).toBe('Table 3');
	});

	it('goes past the highest name when the run is unbroken', () => {
		expect(
			nextTableName([{ name: 'Table 1' }, { name: 'Table 2' }, { name: 'Table 3' }]),
		).toBe('Table 4');
	});
});

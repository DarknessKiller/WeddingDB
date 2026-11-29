import { describe, expect, it } from 'vitest';
import { tableName } from './tableName.ts';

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

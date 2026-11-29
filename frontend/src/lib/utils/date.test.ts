import { describe, it, expect } from 'vitest';
import { parseWeddingDate } from '#lib/utils/date.ts';

describe('parseWeddingDate', () => {
	it('parses a plain date as a local calendar date', () => {
		const d = parseWeddingDate('2026-11-29');
		expect(d?.getFullYear()).toBe(2026);
		expect(d?.getMonth()).toBe(10);
		expect(d?.getDate()).toBe(29);
	});

	it('uses the date prefix of an ISO timestamp', () => {
		const d = parseWeddingDate('2026-11-29T00:00:00Z');
		expect(d?.getFullYear()).toBe(2026);
		expect(d?.getMonth()).toBe(10);
		expect(d?.getDate()).toBe(29);
	});

	it('rejects a day that does not exist', () => {
		expect(parseWeddingDate('2026-02-31')).toBeNull();
	});

	it('rejects malformed input', () => {
		expect(parseWeddingDate('')).toBeNull();
		expect(parseWeddingDate('not a date')).toBeNull();
	});
});

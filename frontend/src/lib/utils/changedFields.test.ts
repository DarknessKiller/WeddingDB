import { describe, it, expect } from 'vitest';
import { changedFields } from './changedFields';

describe('changedFields', () => {
	it('keeps only fields that differ from the loaded values', () => {
		const loaded = { desc: 'a', logo: 'x.png', blur: 0 };
		expect(changedFields({ desc: 'b', logo: 'x.png', blur: 0 }, loaded)).toEqual({ desc: 'b' });
	});
	it('is empty when nothing changed', () => {
		const loaded = { desc: 'a' };
		expect(changedFields({ ...loaded }, loaded)).toEqual({});
	});
});

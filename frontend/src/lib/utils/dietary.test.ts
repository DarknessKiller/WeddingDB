import { describe, it, expect } from 'vitest';
import { DIETARY_OPTIONS, dietaryId, dietaryLabel } from '#lib/utils/dietary.ts';

describe('dietary', () => {
	it('reads a stored label as its id', () => {
		expect(dietaryId('Gluten-Free')).toBe('gluten_free');
		expect(dietaryId('gluten_free')).toBe('gluten_free');
		expect(dietaryId(' No Seafood ')).toBe('seafood_free');
	});

	it('leaves a free-text requirement alone', () => {
		expect(dietaryId('No pork')).toBe('No pork');
		expect(dietaryLabel('No pork')).toBe('No pork');
	});

	it('renders every id as its label', () => {
		for (const opt of DIETARY_OPTIONS) expect(dietaryLabel(opt.id)).toBe(opt.label);
	});
});

import { describe, expect, it } from 'vitest';
import source from './Header.svelte?raw';

describe('Header page titles', () => {
	const titles = /const TITLES[^=]*=\s*\{([\s\S]*?)\};/.exec(source)?.[1] ?? '';

	it('labels the Reports page', () => {
		expect(titles).toMatch(/'\/reports':\s*'Reports'/);
	});

	it('labels the Weddings page', () => {
		expect(titles).toMatch(/'\/weddings':\s*'Weddings'/);
	});
});

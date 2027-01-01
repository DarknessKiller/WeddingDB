import { describe, expect, it } from 'vitest';
import source from './+page.svelte?raw';

describe('users role editor accessible names', () => {
	it('labels both role selects with the user being edited', () => {
		expect(source.match(/<select bind:value=\{editingRoleValue\} aria-label="Role for \{user\.name\}"/g)?.length).toBe(2);
	});

	it('labels all four role edit icon buttons', () => {
		expect(source.match(/aria-label="Save role"/g)?.length).toBe(2);
		expect(source.match(/aria-label="Cancel role edit"/g)?.length).toBe(2);
	});
});

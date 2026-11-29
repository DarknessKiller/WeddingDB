import { describe, expect, it } from 'vitest';
import { render } from 'svelte/server';
import HallMap from './HallMap.svelte';

describe('HallMap keyboard path', () => {
	it('gives the map a focusable, labelled container and a selection announcement', () => {
		const { body } = render(HallMap, { props: { mode: 'edit' } });
		const map = /<div[^>]*role="application"[^>]*>/.exec(body)?.[0] ?? '';
		expect(map).toContain('tabindex="0"');
		expect(map).toContain('aria-label="Banquet hall seating map"');
		expect(body).toContain('role="status"');
		expect(body).toContain('Nothing selected');
	});

});

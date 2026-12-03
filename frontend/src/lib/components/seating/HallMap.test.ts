import { describe, expect, it } from 'vitest';
import { render } from 'svelte/server';
import HallMap from './HallMap.svelte';

const tables = [
	{ id: 't1', name: 'Table 1', capacity: 8, x: 20, y: 20, degree: 0, isVip: false },
	{ id: 't2', name: 'Table 2', capacity: 8, x: 60, y: 20, degree: 0, isVip: false }
];

describe('HallMap keyboard path', () => {
	it('gives the map a focusable, labelled container and a selection announcement', () => {
		const { body } = render(HallMap, { props: { mode: 'edit' } });
		const map = /<div[^>]*role="application"[^>]*>/.exec(body)?.[0] ?? '';
		expect(map).toContain('tabindex="0"');
		expect(map).toContain('aria-label="Banquet hall seating map"');
		expect(body).toContain('role="status"');
		expect(body).toContain('Nothing selected');
	});

	it('announces the table a view-mode page has selected', () => {
		// View mode owns no selection of its own: the page's selectedTableId prop
		// is what the map reports, so it must also be what a screen reader hears.
		const { body } = render(HallMap, { props: { tables, selectedTableId: 't2' } });
		expect(body).toContain('Selected Table 2');
		expect(body).not.toContain('Nothing selected');
	});

	it('documents that the map takes [ and ] for table selection', () => {
		const { body } = render(HallMap, { props: { tables, onTableClick: () => {} } });
		expect(body).toContain('aria-keyshortcuts="[ ]"');
	});
});

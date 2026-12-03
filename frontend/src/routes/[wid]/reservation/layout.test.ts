import { describe, expect, it } from 'vitest';
import page from './+page.svelte?raw';
import layout from '../+layout.svelte?raw';

// vitest has no layout engine, so these lock the contract the page relies on
// instead of a measurement: the height the page fills and the flex items that
// may shrink. A percentage height (h-full) needs a definite parent height and
// collapsed to auto where it was missing, which left the map and the form
// hanging below the viewport instead of scrolling inside it.
function rootWrapper(source: string): string {
	return /<div class="([^"]*flex flex-col sm:flex-row[^"]*)">/.exec(source)?.[1] ?? '';
}

describe('reservation layout', () => {
	it('fills the height it is given and may shrink to it', () => {
		const wrapper = rootWrapper(page);
		expect(wrapper).toContain('flex-1');
		expect(wrapper).toContain('min-h-0');
		expect(wrapper).toContain('min-w-0');
		expect(wrapper).not.toContain('h-full');
	});

	it('lets the map and the form shrink instead of overflowing the row', () => {
		// A flex item's min-width/min-height default to auto: without these the
		// map canvas and the form's widest field push the page sideways.
		const mapColumn = /<div class="hidden sm:flex ([^"]*)">/.exec(page)?.[1] ?? '';
		const formColumn = /<div class="flex-1 ([^"]*sm:max-w-lg[^"]*)">/.exec(page)?.[1] ?? '';
		expect(mapColumn).toContain('min-w-0');
		expect(mapColumn).toContain('min-h-0');
		expect(formColumn).toContain('min-w-0');
		expect(formColumn).toContain('min-h-0');
		expect(formColumn).toContain('overflow-y-auto');
	});

	it('gives pages a flex column that scrolls and cannot be dragged sideways', () => {
		const main = /\.main-content \{([^}]*)\}/.exec(layout)?.[1] ?? '';
		expect(main).toContain('display: flex');
		expect(main).toContain('flex-direction: column');
		expect(main).toContain('min-height: 0');
		expect(main).toContain('overflow-y: auto');
		expect(main).toContain('overflow-x: hidden');
	});
});

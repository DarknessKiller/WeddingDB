import { describe, expect, it } from 'vitest';
import page from './+page.svelte?raw';

// The route is reused when only [wid] changes: a late response from the old
// wedding must not write into the new one's page.
function fnBody(src: string, name: string): string {
	const start = src.indexOf(`function ${name}(`);
	const end = src.indexOf('\n  }', start);
	return start < 0 ? '' : src.slice(start, end < 0 ? src.length : end);
}

describe('tables wedding-switch guards', () => {
	it('retry drops a stale rejection instead of showing the error panel', () => {
		const retry = fnBody(page, 'retry');
		expect(retry).toMatch(/const forWid = wid;/);
		expect(retry).toMatch(/catch \(e: any\) \{\s*if \(forWid !== wid\) return;\s*tablesError = /);
		expect(retry).toMatch(/finally \{\s*if \(forWid === wid\) loading = false;/);
	});

	it('handleSaveLayout saves and updates for the opening wedding only', () => {
		const save = fnBody(page, 'handleSaveLayout');
		expect(save).toMatch(/const forWid = wid;/);
		expect(save).toMatch(/await saveLayout\(forWid,/);
		expect(save).toMatch(/catch \(e: any\) \{\s*if \(forWid !== wid\) return;\s*addToast/);
		expect(save).toMatch(/if \(forWid !== wid\) return;\s*(?:\/\/[^\n]*\n\s*)?editMode = false;/);
	});
});

describe('tables card accessibility', () => {
	it('renders the card as a real button with the options trigger as a sibling', () => {
		// role="button" on a div flattens its nested options button in the a11y tree.
		expect(page).not.toMatch(/role="button"/);
		expect(page).toMatch(/<button\s+type="button"\s+onclick=\{\(\) => goto\(`\/\$\{wid\}\/seating\?table=\$\{table\.id\}`\)\}/);
		// The options button must not sit inside the navigation button.
		const navBtn = /<button\s+type="button"\s+onclick=\{\(\) => goto\([\s\S]*?<\/button>/.exec(page)?.[0] ?? '';
		expect(navBtn).not.toContain('aria-label="Table options"');
		expect(page).toContain('aria-label="Table options"');
		// A real button handles Space itself: no custom keydown that lets Space scroll.
		expect(page).not.toMatch(/onkeydown=\{\(e\) => \{ if \(e\.target !== e\.currentTarget\) return;/);
	});

	it('restores focus to the trigger before opening the edit drawer or delete confirm', () => {
		const openEdit = fnBody(page, 'openEdit');
		expect(openEdit).toMatch(/menuReturnFocus\?\.focus\(\);\s*contextMenu = null;/);
		const requestDelete = fnBody(page, 'requestDelete');
		expect(requestDelete).toMatch(/menuReturnFocus\?\.focus\(\);\s*contextMenu = null;/);
	});
});

import { describe, expect, it } from 'vitest';
import page from './+page.svelte?raw';

function fnBody(src: string, name: string): string {
	const start = src.indexOf(`function ${name}(`);
	const end = src.indexOf('\n  }', start);
	return start < 0 ? '' : src.slice(start, end < 0 ? src.length : end);
}

describe('guests wedding-switch dialog reset', () => {
	const subscribe = /weddingId\.subscribe\(v => \{([\s\S]*?)\n  \}\);/.exec(page)?.[1] ?? '';

	it('clears the previous wedding menus and dialogs on a wedding switch', () => {
		expect(subscribe).toMatch(/contextMenu = null/);
		expect(subscribe).toMatch(/showUnassignConfirm = false/);
		expect(subscribe).toMatch(/unassignTarget = null/);
		expect(subscribe).toMatch(/unassignWid = ''/);
		expect(subscribe).toMatch(/showBulkDeleteConfirm = false/);
		expect(subscribe).toMatch(/showBulkMoveModal = false/);
		expect(subscribe).toMatch(/bulkMoveTableId = ''/);
	});

	it('declares every reset state before the subscription, which runs at once', () => {
		const subAt = page.indexOf('weddingId.subscribe');
		expect(subAt).toBeGreaterThan(-1);
		for (const name of ['contextMenu', 'showUnassignConfirm', 'unassignTarget', 'unassignWid', 'showBulkDeleteConfirm', 'showBulkMoveModal', 'bulkMoveTableId']) {
			const at = page.indexOf(`let ${name}`);
			expect(at, name).toBeGreaterThan(-1);
			expect(at, name).toBeLessThan(subAt);
		}
	});

	it('confirmUnassign targets the wedding the dialog opened in', () => {
		const open = fnBody(page, 'unassignGuest');
		expect(open).toMatch(/unassignWid = wid;/);
		const confirm = fnBody(page, 'confirmUnassign');
		expect(confirm).toMatch(/const forWid = unassignWid;/);
	});
});

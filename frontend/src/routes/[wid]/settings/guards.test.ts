import { describe, expect, it } from 'vitest';
import page from './+page.svelte?raw';

// The route is reused when only [wid] changes: a late response from the old
// wedding must not write into the new one's page, store or toast.
function fnBody(src: string, name: string): string {
	const start = src.indexOf(`function ${name}(`);
	const end = src.indexOf('\n  }', start);
	return start < 0 ? '' : src.slice(start, end < 0 ? src.length : end);
}

describe('settings wedding-switch guards', () => {
	it('handleSave sends to the opening wedding and drops a late response', () => {
		const save = fnBody(page, 'handleSave');
		expect(save).toMatch(/const forWid = wid;\s*const targetWid = wedding\.id;/);
		expect(save).toMatch(/await updateKioskSettings\(targetWid,/);
		expect(save).toMatch(/await updateKioskSettings\(targetWid,[\s\S]*?if \(forWid !== wid\) return;[\s\S]*?loadedKiosk = sent;/);
		expect(save).toMatch(/catch \(e: any\) \{\s*if \(forWid !== wid\) return;\s*addToast/);
	});

	it('toggleSeatNumbers reverts only the wedding that started the toggle', () => {
		const toggle = fnBody(page, 'toggleSeatNumbers');
		expect(toggle).toMatch(/const forWid = wid;\s*const targetWid = wedding\.id;/);
		expect(toggle).toMatch(/setShowSeatNumbers\(targetWid, next\)/);
		expect(toggle).toMatch(/await updateKioskSettings\(targetWid,/);
		expect(toggle).toMatch(/catch \(e: any\) \{\s*if \(forWid !== wid\) return;\s*setShowSeatNumbers\(targetWid, !next\);/);
	});
});

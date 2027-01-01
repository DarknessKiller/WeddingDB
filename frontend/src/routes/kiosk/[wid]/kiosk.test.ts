import { describe, expect, it } from 'vitest';
import page from './+page.svelte?raw';

// vitest has no DOM here, so these lock the contracts the kiosk page relies on.
const script = /<script[\s\S]*?<\/script>/.exec(page)?.[0] ?? '';

function block(re: RegExp, source: string): string {
	return re.exec(source)?.[1] ?? '';
}

describe('kiosk reduced-motion listener lifecycle', () => {
	const mount = block(/onMount\(\(\) => \{([\s\S]*?)\n  \}\);/, script);
	const destroy = block(/onDestroy\(\(\) => \{([\s\S]*?)\n  \}\);/, script);

	it('retains the MediaQueryList created in onMount', () => {
		expect(script).toMatch(/let reducedMotionMq: MediaQueryList \| null = null;/);
		expect(mount).toContain("reducedMotionMq = window.matchMedia('(prefers-reduced-motion: reduce)')");
		expect(mount).toContain("reducedMotionMq.addEventListener('change', mqHandler)");
	});

	it('removes the change listener from the same retained instance', () => {
		// matchMedia returns a new MediaQueryList per call: calling it again in
		// onDestroy removes nothing and leaks the handler on every visit.
		expect(destroy).toContain("reducedMotionMq.removeEventListener('change', mqHandler)");
		expect(destroy).not.toContain('matchMedia');
	});
});

describe('kiosk bottom-sheet pointer events do not reach the map swipe', () => {
	it('stops pointerup propagation before any early return', () => {
		expect(script).toContain('function onSheetPointerUp(e: PointerEvent) {');
		const body = block(/function onSheetPointerUp\(e: PointerEvent\) \{([\s\S]*?)\n  \}/, script);
		const stop = body.indexOf('e.stopPropagation()');
		const bail = body.indexOf('if (!sheetDragging) return;');
		expect(stop).toBeGreaterThan(-1);
		expect(bail).toBeGreaterThan(-1);
		expect(stop).toBeLessThan(bail);
	});

	it('stops pointercancel propagation on every sheet handle', () => {
		const cancels = page.split('\n').filter((line) => line.includes('onpointercancel='));
		expect(cancels.length).toBe(2);
		for (const line of cancels) {
			expect(line).toContain('e.stopPropagation()');
		}
	});
});

describe('kiosk guest-facing copy is bilingual', () => {
	const template = page.replace(/<style[\s\S]*<\/style>/, '');

	it('shows Chinese instructions and search prompts alongside English', () => {
		expect(script).toContain('请输入姓名查找桌号与座位 / Enter your name to find your table and seat');
		expect(template).toContain('aria-label="搜索姓名 / Search your name"');
		expect(template).toContain('placeholder="输入姓名… / Type your name..."');
		expect(template).toContain('请输入姓名查找您的桌号。');
		expect(template).toContain('Type your name to find your table');
	});

	it('shows a Chinese no-match hint alongside English', () => {
		expect(template).toContain('<span lang="zh">未找到宾客</span> / No guests found');
		expect(template).toContain('请尝试输入更少的字母，或姓名的拼音。');
		expect(template).toContain('Try fewer letters, or the pinyin of the name.');
	});

	it('shows Chinese seated and unseated messages alongside English', () => {
		expect(template).toContain('<span lang="zh">未安排座位</span> / No Seat Assigned');
		expect(template).toContain('请前往接待台查询座位。');
		expect(template).toContain('Please see the reception desk for seating.');
		expect(template).toContain('请在图上查找高亮的餐桌。');
		expect(template).toContain('Look for the highlighted table on the map');
	});

	it('marks Chinese guest name text with lang="zh"', () => {
		expect(template).toContain('<span class="guest-name" lang="zh">{selectedGuest.name}</span>');
		expect(template).toContain('<span class="result-name" lang="zh">{guest.name}</span>');
	});
});

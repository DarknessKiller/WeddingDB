// @ts-expect-error node types are not installed in this frontend's tsconfig
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import source from './Drawer.svelte?raw';

// `?raw` on a .css file comes back empty through Vite's CSS pipeline in vitest.
const css = readFileSync(new URL('./drawer.css', import.meta.url), 'utf8');

describe('Drawer dietary chips announce selection', () => {
	it('exposes aria-pressed on each chip', () => {
		expect(source).toContain('aria-pressed={form.dietary.includes(opt.id)}');
	});
});

describe('Drawer validation errors are announced and focused', () => {
	it('renders every field error as an alert', () => {
		expect(source.match(/<p id="guest-[A-Za-z]+-error" role="alert"/g)?.length).toBe(4);
	});

	it('focuses the first invalid field when save fails validation', () => {
		const save = /async function save\(\) \{([\s\S]*?)\n  \}/.exec(source)?.[1] ?? '';
		const focus = save.indexOf(`?.focus()`);
		expect(save).toContain(`.drawer-body [aria-invalid="true"]`);
		expect(save).toContain('await tick();');
		expect(save.indexOf('await tick();')).toBeLessThan(focus);
		expect(focus).toBeLessThan(save.indexOf('saving = true'));
	});
});

describe('drawer inputs do not trigger iOS zoom on focus', () => {
	it('keeps .form-input at 16px or larger', () => {
		const block = /\.form-input \{([\s\S]*?)\}/.exec(css)?.[1] ?? '';
		const size = /font-size:\s*([\d.]+)(rem|px)/.exec(block);
		expect(size).not.toBeNull();
		const px = size![2] === 'rem' ? parseFloat(size![1]) * 16 : parseFloat(size![1]);
		expect(px).toBeGreaterThanOrEqual(16);
	});
});

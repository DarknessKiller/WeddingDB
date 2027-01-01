import { afterEach, describe, expect, it } from 'vitest';
import { render } from 'svelte/server';
import ToastContainer from './ToastContainer.svelte';
import source from './ToastContainer.svelte?raw';
import { toasts } from '#lib/stores/index.ts';

afterEach(() => {
	toasts.set([]);
});

describe('ToastContainer dismissal and placement', () => {
	it('renders a named dismiss button for each toast', () => {
		toasts.set([{ id: 'a1', message: 'Save failed', type: 'error' }]);
		const { body } = render(ToastContainer, { props: {} });
		expect(body).toContain('aria-label="Dismiss"');
		expect(body).toContain('Save failed');
	});

	it('clears the fixed header and lets taps pass through empty space', () => {
		const css = /<style>([\s\S]*?)<\/style>/.exec(source)?.[1] ?? '';
		expect(css).toMatch(/\.toast-container\s*\{[^}]*top:\s*calc\(3\.5rem \+ env\(safe-area-inset-top\)/);
		expect(css).toMatch(/\.toast-container\s*\{[^}]*pointer-events:\s*none/);
		expect(css).toMatch(/\.toast-item\s*\{[^}]*pointer-events:\s*auto/);
	});

	it('pauses auto-dismiss while hovered or focused', () => {
		expect(source).toContain('onmouseenter={() => pauseToast(toast.id)}');
		expect(source).toContain('onfocusin={() => pauseToast(toast.id)}');
	});
});

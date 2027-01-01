import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import { toasts, addToast, removeToast, pauseToast, resumeToast } from './index.ts';

describe('toast store', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		toasts.set([]);
	});

	afterEach(() => {
		toasts.set([]);
		vi.useRealTimers();
	});

	it('removes a toast on dismiss and cancels its timer', () => {
		addToast('No changes');
		const id = get(toasts)[0].id;
		removeToast(id);
		expect(get(toasts)).toEqual([]);
		expect(vi.getTimerCount()).toBe(0);
	});

	it('holds an error toast while hovered or focused, then dismisses after the remainder', () => {
		addToast('Save failed', 'error');
		const id = get(toasts)[0].id;
		vi.advanceTimersByTime(4000);
		pauseToast(id);
		vi.advanceTimersByTime(60_000);
		expect(get(toasts)).toHaveLength(1);
		resumeToast(id);
		vi.advanceTimersByTime(3999);
		expect(get(toasts)).toHaveLength(1);
		vi.advanceTimersByTime(1);
		expect(get(toasts)).toEqual([]);
	});

	it('ignores a repeated pause (hover then focus)', () => {
		addToast('Save failed', 'error');
		const id = get(toasts)[0].id;
		vi.advanceTimersByTime(2000);
		pauseToast(id);
		vi.advanceTimersByTime(6000);
		pauseToast(id);
		resumeToast(id);
		vi.advanceTimersByTime(5999);
		expect(get(toasts)).toHaveLength(1);
		vi.advanceTimersByTime(1);
		expect(get(toasts)).toEqual([]);
	});
});

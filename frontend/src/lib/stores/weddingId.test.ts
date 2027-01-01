import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';

beforeEach(() => vi.resetModules());
afterEach(() => vi.unstubAllGlobals());

describe('weddingId store storage guard', () => {
	it('loads and sets without throwing when localStorage is blocked', async () => {
		vi.stubGlobal('window', {});
		vi.stubGlobal('localStorage', {
			getItem: () => { throw new DOMException('denied', 'SecurityError'); },
			setItem: () => { throw new DOMException('denied', 'SecurityError'); },
			removeItem: () => { throw new DOMException('denied', 'SecurityError'); }
		});

		const mod = await import('./weddingId.ts');
		expect(get(mod.weddingId)).toBe('');

		expect(() => mod.setWeddingId('Kz5Vx9yQx0eAY0fF4mN2dQ')).not.toThrow();
		expect(get(mod.weddingId)).toBe('Kz5Vx9yQx0eAY0fF4mN2dQ');
	});
});

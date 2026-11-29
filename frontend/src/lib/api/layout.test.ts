import { describe, it, expect, vi } from 'vitest';

vi.mock('#lib/api/client.ts', () => ({ apiFetch: vi.fn(), withTimeout: vi.fn() }));

describe('saveLayout', () => {
	it('throws the server title, not a generic message', async () => {
		const { apiFetch } = await import('#lib/api/client.ts');
		vi.mocked(apiFetch).mockResolvedValue({ ok: false, status: 400, json: async () => ({ title: 'Table has seated guests above capacity' }) } as Response);
		const { saveLayout } = await import('./layout');

		await expect(saveLayout('w1', { hallWidth: 1, hallHeight: 1, tables: [], elements: [] }))
			.rejects.toThrow('Table has seated guests above capacity');
	});
});

import { describe, it, expect, vi } from 'vitest';

vi.mock('#lib/api/client.ts', () => ({ apiFetch: vi.fn() }));

import { apiFetch } from '#lib/api/client.ts';
import { createWedding, updateKioskSettings, updateWedding } from './weddings';

describe('updateKioskSettings payload contract', () => {
	it('sends percentage positions verbatim and allows partial payloads', async () => {
		vi.mocked(apiFetch).mockResolvedValue({
			ok: true,
			json: async () => ({})
		} as Response);

		await updateKioskSettings('wid', {
			kioskBackgroundPosX: '37%',
			kioskBackgroundPosY: '80%'
		});

		expect(apiFetch).toHaveBeenCalledTimes(1);
		const [path, init] = vi.mocked(apiFetch).mock.calls[0];
		expect(path).toBe('/api/weddings/wid/kiosk');
		expect(init?.method).toBe('PUT');
		expect(JSON.parse(init?.body as string)).toEqual({
			kioskBackgroundPosX: '37%',
			kioskBackgroundPosY: '80%'
		});
	});
});

describe('updateKioskSettings error surface', () => {
	it('throws the server validation reason from a 400 body', async () => {
		const title = 'kioskLogoUrl must be an http(s) or relative URL without quotes, parentheses, braces or semicolons';
		vi.mocked(apiFetch).mockResolvedValue({
			ok: false,
			json: async () => ({ title })
		} as Response);

		await expect(updateKioskSettings('wid', { kioskLogoUrl: 'javascript:alert(1)' })).rejects.toThrow(title);
	});

	it('falls back to the generic message when the body is not JSON', async () => {
		vi.mocked(apiFetch).mockResolvedValue({
			ok: false,
			json: async () => {
				throw new SyntaxError('Unexpected token <');
			}
		} as unknown as Response);

		await expect(updateKioskSettings('wid', {})).rejects.toThrow('Failed to update kiosk settings');
	});

	it('falls back to the generic message when the body is JSON null', async () => {
		vi.mocked(apiFetch).mockResolvedValue({
			ok: false,
			json: async () => null
		} as unknown as Response);

		await expect(updateWedding('wid', { name: 'A', date: '2026-01-01' })).rejects.toThrow(
			'Failed to update wedding'
		);
	});

	it('createWedding also falls back on a JSON null or title-less body', async () => {
		vi.mocked(apiFetch).mockResolvedValue({
			ok: false,
			json: async () => null
		} as unknown as Response);

		await expect(createWedding({ name: 'A', date: '2026-01-01' })).rejects.toThrow(
			'Failed to create wedding'
		);
	});
});

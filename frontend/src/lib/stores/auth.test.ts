import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

function memoryStorage() {
	const map = new Map<string, string>();
	return {
		getItem: (k: string) => map.get(k) ?? null,
		setItem: (k: string, v: string) => void map.set(k, String(v)),
		removeItem: (k: string) => void map.delete(k),
		clear: () => map.clear()
	};
}

let session: ReturnType<typeof memoryStorage>;

beforeEach(() => {
	vi.resetModules();
	session = memoryStorage();
	vi.stubGlobal('sessionStorage', session);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

// A page reload is a fresh module with an empty JS heap; the tab's sessionStorage is
// all that is left. Without rehydration from it, every refresh logs staff out.
describe('auth storage', () => {
	it('rehydrates a session after a reload', async () => {
		const first = await import('#lib/stores/index.ts');
		first.setAuth('access-1', 'refresh-1', 'admin', 'A');

		vi.resetModules();
		const reloaded = await import('#lib/stores/index.ts');
		expect(reloaded.getAuth()).toMatchObject({
			accessToken: 'access-1',
			refreshToken: 'refresh-1',
			role: 'admin',
			name: 'A'
		});
	});

	it('clears the stored session on logout', async () => {
		const { setAuth, clearAuth, getAuth } = await import('#lib/stores/index.ts');
		setAuth('access-1', 'refresh-1', 'admin', 'A');
		clearAuth();
		expect(getAuth()).toMatchObject({ accessToken: null, refreshToken: null, role: null, name: null });

		vi.resetModules();
		const reloaded = await import('#lib/stores/index.ts');
		expect(reloaded.getAuth().refreshToken).toBeNull();
	});

	it('drops tokens older builds left in localStorage', async () => {
		const local = memoryStorage();
		local.setItem('weddingdb_access_token', 'old-access');
		local.setItem('weddingdb_refresh_token', 'old-refresh');
		vi.stubGlobal('localStorage', local);

		const { getAuth, setAuth } = await import('#lib/stores/index.ts');
		expect(getAuth().accessToken).toBeNull();
		expect(local.getItem('weddingdb_access_token')).toBeNull();
		expect(local.getItem('weddingdb_refresh_token')).toBeNull();

		setAuth('access-1', 'refresh-1', 'admin', 'A');
		expect(local.getItem('weddingdb_access_token')).toBeNull();
	});

	it('ignores a corrupt stored session', async () => {
		session.setItem('weddingdb_session', '{not json');
		const { getAuth } = await import('#lib/stores/index.ts');
		expect(getAuth()).toMatchObject({ accessToken: null, refreshToken: null });
	});
});

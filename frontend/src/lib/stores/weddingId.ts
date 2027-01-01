import { writable } from 'svelte/store';

function getInitialWeddingId(): string {
	if (typeof window === 'undefined') return '';
	try {
		return localStorage.getItem('weddingdb_wedding_id') ?? '';
	} catch {
		return '';
	}
}

export const weddingId = writable<string>(getInitialWeddingId());

export function setWeddingId(id: string) {
	weddingId.set(id);
	if (typeof window === 'undefined') return;
	// Storage can be blocked or full; the in-memory store stays the source of
	// truth and the layout effect must not abort over a failed preference write.
	try {
		if (id) {
			localStorage.setItem('weddingdb_wedding_id', id);
		} else {
			localStorage.removeItem('weddingdb_wedding_id');
		}
	} catch { /* keep the in-memory value */ }
}

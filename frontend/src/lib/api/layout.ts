import { apiFetch, withTimeout } from './client';
import type { HallLayoutData, HallElement } from '#lib/types/index.ts';

export async function getLayout(wid: string): Promise<HallLayoutData> {
	const res = await apiFetch(`/api/weddings/${wid}/layout`);
	if (!res.ok) throw new Error('Failed to load layout');
	return res.json();
}

export async function getPublicLayout(wid: string, opts: { signal?: AbortSignal } = {}): Promise<HallLayoutData> {
	// A hung request would pile up a new one every kiosk poll; cap it.
	const res = await fetch(`/api/public/weddings/${wid}/layout`, { signal: withTimeout(15_000, opts.signal) });
	if (!res.ok) throw new Error('Failed to load layout');
	return res.json();
}

export interface SaveLayoutPayload {
	hallWidth: number;
	hallHeight: number;
	tables: { id: string; x: number; y: number; degree: number; capacity: number; isVip: boolean }[];
	elements: Omit<HallElement, 'weddingId'>[];
	// The element ids the editor had when it opened. Absent keeps the legacy
	// full replace; the server deletes only stored elements listed here.
	knownElementIds?: string[];
}

export async function saveLayout(wid: string, data: SaveLayoutPayload): Promise<void> {
	// Strip extra fields AND temp IDs (new-* → "") that Fuego rejects
	const clean = {
		...data,
		// Temp ids never reach the server; a nil baseline stays absent.
		knownElementIds: data.knownElementIds?.filter((id) => !id.startsWith('new-')),
		elements: data.elements.map(({ id, type, x, y, degree, width, height, name, color, textColor, strokeColor, opacity, zIndex }) => ({
			id: id.startsWith('new-') ? '' : id,
			type, x, y, degree, width, height, name,
			color: color || '', textColor: textColor || '', strokeColor: strokeColor || '',
			opacity: Number.isFinite(opacity) && opacity >= 0 && opacity <= 1 ? opacity : 1, zIndex
		}))
	};
	const res = await apiFetch(`/api/weddings/${wid}/layout`, {
		method: 'PATCH',
		body: JSON.stringify(clean)
	});
	if (!res.ok) {
		// Keep the server's reason (a table capacity below its seated guests, a bad id).
		const err = await res.json().catch(() => null);
		throw new Error(err?.title || 'Failed to save layout');
	}
}

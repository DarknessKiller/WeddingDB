import type { Guest } from '#lib/types/index.ts';
import { weddingId } from '#lib/stores/weddingId.ts';
import { get } from 'svelte/store';
import { withTimeout } from './client';
import { toPublicGuest, type PublicGuestRow } from '#lib/utils/guestTransform.ts';

// A refusal (403/404/410) is not offline: callers must drop cached names, not fall back to them.
export class PublicError extends Error {
	constructor(message: string, readonly status: number) {
		super(message);
		this.name = 'PublicError';
	}
}

/** True for a server refusal (403/404/410), which is never an offline fallback. */
export function isKioskRefusal(e: unknown): boolean {
	return e instanceof PublicError && [403, 404, 410].includes(e.status);
}

export async function publicListGuests(opts: { signal?: AbortSignal; wid?: string } = {}): Promise<Guest[]> {
	// Callers on a reused component pass the route param: the store can still
	// hold the previous wedding when the page loads.
	const wid = opts.wid || get(weddingId);
	const all: Guest[] = [];
	let cursor: string | undefined;
	do {
		const res = await fetch(`/api/public/weddings/${wid}/guests?limit=1000${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`, {
			// A hung request would block every later kiosk poll; cap it.
			signal: withTimeout(15_000, opts.signal)
		});
		if (!res.ok) throw new PublicError('Failed to list guests', res.status);
		const data = await res.json();
		all.push(...(data.guests ?? []).map((raw: PublicGuestRow) => toPublicGuest(raw)));
		cursor = data.nextCursor ?? undefined;
	} while (cursor);
	return all;
}

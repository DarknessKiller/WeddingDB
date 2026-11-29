import { describe, it, expect, vi, beforeEach } from 'vitest';
import { get } from 'svelte/store';
import { seedGuests, applyGuestResponse, guestList, removeGuest } from './guestEvents';
import type { GuestResponse } from '#lib/api/guests.ts';
import { toGuest } from '#lib/utils/guestTransform.ts';

vi.mock('#lib/stores/index.ts', () => ({
	selectedGuest: { get: () => null, set: vi.fn(), update: vi.fn(), subscribe: vi.fn(() => vi.fn()) },
	isDrawerOpen: { set: vi.fn() },
	drawerStartEditing: { set: vi.fn() },
	drawerCreateMode: { set: vi.fn() }
}));
vi.mock('#lib/api/sse.ts', () => ({
	connectSSE: () => ({ onEvent: () => () => {}, onStatus: () => () => {} }),
	disconnectSSE: () => {}
}));
vi.mock('#lib/stores/weddingId.ts', () => ({
	weddingId: { get: () => 'w1', subscribe: vi.fn(() => vi.fn()), set: vi.fn(), update: vi.fn() }
}));

function resp(id: string, name = 'Alice'): GuestResponse {
	return {
		id, weddingId: 'w1', name, email: '', pax: 2,
		rsvp: 'confirmed', isVip: false, notes: '', dietary: [], tableId: null,
		seatNum: null, checkedInAt: null, angbaoAmt: null, giftItem: null,
		createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z'
	};
}

beforeEach(() => {
	seedGuests([]);
});

describe('applyGuestResponse', () => {
	it('appends a guest missing from the list (heals dropped SSE event)', () => {
		applyGuestResponse(resp('g1'));
		expect(get(guestList).map((g) => g.id)).toEqual(['g1']);
		expect(get(guestList)[0].updatedAt?.toISOString()).toBe('2026-01-01T00:00:00.000Z');
	});

	it('ignores a slow response older than the row already seen', () => {
		seedGuests([toGuest(resp('g1', 'Newest'))]);
		// A PUT answered after a newer SSE event must not regress row or watermark.
		applyGuestResponse({ ...resp('g1', 'Older'), updatedAt: '2025-12-31T00:00:00Z' });
		expect(get(guestList)[0].name).toBe('Newest');
	});

	it('replaces in place without duplicating on repeated responses', () => {
		applyGuestResponse(resp('g1', 'Alice'));
		applyGuestResponse(resp('g1', 'Alicia'));
		const list = get(guestList);
		expect(list).toHaveLength(1);
		expect(list[0].name).toBe('Alicia');
	});

	it('a reseed does not drop the delete tombstone, so a late PUT cannot revive the guest', () => {
		const deleted = resp('g1', 'Deleted');
		seedGuests([toGuest(deleted)]);
		removeGuest('g1', true);
		// The server list no longer holds the guest; the tombstone must survive the reseed.
		seedGuests([]);
		applyGuestResponse(deleted);
		expect(get(guestList)).toHaveLength(0);
	});
});

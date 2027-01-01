import { describe, it, expect } from 'vitest';
import { reservationSchema } from './reservation';
import { LIMITS } from './limits';
import { seatSelectionError, closestEmptySeats, seatOccupant, tableHeadcount, reservationDirty } from './reservation.ts';

const base = { name: 'Alice', pax: 1, rsvp: 'pending' as const };

describe('reservationSchema pax', () => {
	it('accepts the API party-size cap', () => {
		expect(reservationSchema.safeParse({ ...base, pax: LIMITS.guestPax }).success).toBe(true);
	});

	it('rejects one more guest than the API accepts', () => {
		const result = reservationSchema.safeParse({ ...base, pax: LIMITS.guestPax + 1 });
		expect(result.success).toBe(false);
	});
});

describe('reservationSchema name', () => {
	it('rejects a whitespace-only name the API refuses', () => {
		expect(reservationSchema.safeParse({ ...base, name: '   ' }).success).toBe(false);
	});

	it('trims surrounding spaces so the API stores the bare name', () => {
		const result = reservationSchema.safeParse({ ...base, name: '  Alice  ' });
		expect(result.success).toBe(true);
		if (result.success) expect(result.data.name).toBe('Alice');
	});
});

describe('seatSelectionError', () => {
	it('requires seats when a table is chosen', () => {
		expect(seatSelectionError({ tableId: 't1', pax: 2 })).toBe('Select at least one seat');
		expect(seatSelectionError({ tableId: 't1', seatNumbers: [], pax: 2 })).toBe('Select at least one seat');
	});

	it('requires one seat per guest', () => {
		expect(seatSelectionError({ tableId: 't1', seatNumbers: [3], pax: 2 })).toContain('Select 2 seat(s)');
	});

	it('rejects seats that are not next to each other', () => {
		expect(seatSelectionError({ tableId: 't1', seatNumbers: [5, 7, 8], pax: 3 })).toBe('Select seats next to each other');
	});

	it('allows an unseated reservation or a full selection', () => {
		expect(seatSelectionError({ pax: 2 })).toBeUndefined();
		expect(seatSelectionError({ tableId: 't1', seatNumbers: [3, 4], pax: 2 })).toBeUndefined();
	});
});

describe('closestEmptySeats', () => {
	it('returns a contiguous run so the server assignment matches the shown seats', () => {
		expect(closestEmptySeats(10, new Set([2]), 2)).toEqual([3, 4]);
	});

	it('uses the first free seat for one guest', () => {
		expect(closestEmptySeats(10, new Set([1]), 1)).toEqual([2]);
	});

	it('returns nothing when the party does not fit', () => {
		expect(closestEmptySeats(3, new Set([1, 3]), 2)).toEqual([]);
	});

	it('returns nothing when the unseated headcount leaves no room for the party', () => {
		// Capacity 10, 6 pax on the table with no seat: seats look free but the server says full.
		expect(closestEmptySeats(10, new Set(), 5, 6)).toEqual([]);
		expect(closestEmptySeats(10, new Set(), 4, 6)).toEqual([1, 2, 3, 4]);
	});
	it('treats a headcount that exactly fills the table as full', () => {
		expect(closestEmptySeats(4, new Set([1]), 3, 2)).toEqual([]);
		expect(closestEmptySeats(4, new Set([1]), 3, 1)).toEqual([2, 3, 4]);
	});
});

describe('tableHeadcount', () => {
	const guests = [
		{ tableId: 't1', seatNumber: 1, pax: 2 },
		{ tableId: 't1', seatNumber: null, pax: 4 },
		{ tableId: null, seatNumber: null, pax: 3 },
		{ tableId: 't2', seatNumber: 1, pax: 1 },
	];

	it('counts seated and unseated pax on the table only', () => {
		expect(tableHeadcount(guests, 't1')).toBe(6);
		expect(tableHeadcount(guests, 't2')).toBe(1);
		expect(tableHeadcount(guests, 'missing')).toBe(0);
	});

	it('lets the caller drop the guest being moved', () => {
		expect(tableHeadcount(guests.filter(g => g.pax !== 2), 't1')).toBe(4);
	});
});

describe('seatOccupant', () => {
	const guests = [
		{ tableId: 't1', seatNumber: 4, pax: 3 },
		{ tableId: 't2', seatNumber: 1, pax: 1 },
	];

	it('finds the occupant of any seat in the booked range', () => {
		expect(seatOccupant(guests, 't1', 4)).toBe(guests[0]);
		expect(seatOccupant(guests, 't1', 6)).toBe(guests[0]);
	});

	it('reports nothing outside the range or on another table', () => {
		expect(seatOccupant(guests, 't1', 3)).toBeUndefined();
		expect(seatOccupant(guests, 't1', 7)).toBeUndefined();
		expect(seatOccupant(guests, 't2', 5)).toBeUndefined();
	});
});

describe('guestFormSchema angbao', () => {
	it('accepts the numeric string the drawer loads a saved angbao into', async () => {
		const { guestFormSchema } = await import('./reservation.ts');
		const ok = guestFormSchema.safeParse({ name: 'A', pax: 1, angbaoAmt: '50' });
		expect(ok.success).toBe(true);
		expect(ok.data?.angbaoAmt).toBe(50);
	});

	it('keeps the integer and range checks on that string', async () => {
		const { guestFormSchema } = await import('./reservation.ts');
		for (const angbaoAmt of ['1.5', '-1', 'abc', String(LIMITS.angbaoAmt + 1)]) {
			expect(guestFormSchema.safeParse({ name: 'A', pax: 1, angbaoAmt }).success, angbaoAmt).toBe(false);
		}
	});

	it('leaves an empty field empty rather than coercing it to 0', async () => {
		const { guestFormSchema } = await import('./reservation.ts');
		const ok = guestFormSchema.safeParse({ name: 'A', pax: 1, angbaoAmt: '' });
		expect(ok.success).toBe(true);
		expect(ok.data?.angbaoAmt).toBeUndefined();
	});

	it('treats a whitespace-only field as no angbao, not RM0', async () => {
		const { guestFormSchema } = await import('./reservation.ts');
		const ok = guestFormSchema.safeParse({ name: 'A', pax: 1, angbaoAmt: '  ' });
		expect(ok.success).toBe(true);
		expect(ok.data?.angbaoAmt).toBeUndefined();
	});

	it('keeps a literal zero, a null and a missing field valid', async () => {
		const { guestFormSchema } = await import('./reservation.ts');
		const zero = guestFormSchema.safeParse({ name: 'A', pax: 1, angbaoAmt: '0' });
		expect(zero.success).toBe(true);
		expect(zero.data?.angbaoAmt).toBe(0);
		expect(guestFormSchema.safeParse({ name: 'A', pax: 1, angbaoAmt: null }).success).toBe(true);
		expect(guestFormSchema.safeParse({ name: 'A', pax: 1 }).success).toBe(true);
		expect(guestFormSchema.safeParse({ name: 'A', pax: 1, angbaoAmt: 'abc' }).success).toBe(false);
	});
});

describe('reservationDirty', () => {
	const initial = { name: '', email: '', pax: 1, rsvp: 'pending' as const, tableId: null, seatNumbers: [], dietary: [], notes: '', isVip: false };

	it('is clean when nothing changed', () => {
		expect(reservationDirty({ ...initial }, initial)).toBe(false);
	});

	it('is dirty after one field changes', () => {
		expect(reservationDirty({ ...initial, name: 'Alice' }, initial)).toBe(true);
		expect(reservationDirty({ ...initial, tableId: 't1', seatNumbers: [2] }, initial)).toBe(true);
	});

	it('is clean again when a value is reverted', () => {
		const form = { ...initial, name: 'Alice' };
		form.name = '';
		expect(reservationDirty(form, initial)).toBe(false);
	});
});

describe('guestFormErrors', () => {
	it('blocks the values the guest API rejects, with a message per field', async () => {
		const { guestFormErrors } = await import('./reservation.ts');
		expect(guestFormErrors({ name: 'Alice', pax: 2, angbaoAmt: '' })).toEqual({});
		expect(guestFormErrors({ name: 'Alice', pax: 1, angbaoAmt: null })).toEqual({});
		expect(guestFormErrors({ name: 'Alice', pax: LIMITS.guestPax, angbaoAmt: 0 })).toEqual({});
		const bad = guestFormErrors({ name: '   ', pax: 1.5, angbaoAmt: -1 });
		expect(bad.name?.[0]).toBe('Name is required');
		expect(bad.pax?.[0]).toBe('Pax must be a whole number');
		expect(bad.angbaoAmt?.[0]).toBe('Angbao must be a whole number from 0 to 10,000,000');
		expect(guestFormErrors({ name: 'A', pax: null, angbaoAmt: 1.5 })).toMatchObject({ pax: ['Pax must be a whole number'], angbaoAmt: ['Angbao must be a whole number from 0 to 10,000,000'] });
		expect(guestFormErrors({ name: 'A', pax: 1, angbaoAmt: 10_000_001 }).angbaoAmt?.[0]).toBe('Angbao must be a whole number from 0 to 10,000,000');
		expect(guestFormErrors({ name: 'A', pax: LIMITS.guestPax + 1, angbaoAmt: '' }).pax?.[0]).toBe(`Max ${LIMITS.guestPax} guests`);
	});

	it('accepts an empty or bare email and rejects what services.ValidGuestEmail refuses', async () => {
		const { guestFormErrors } = await import('./reservation.ts');
		for (const email of ['', 'tan.ah-kow+rsvp@mail.example.sg']) {
			expect(guestFormErrors({ name: 'A', pax: 1, angbaoAmt: '', email })).toEqual({});
		}
		for (const email of ['not-an-email', 'Tan <tan@x.io>', ' tan@x.io']) {
			expect(guestFormErrors({ name: 'A', pax: 1, angbaoAmt: '', email }).email?.[0]).toBe('Invalid email');
		}
	});
});

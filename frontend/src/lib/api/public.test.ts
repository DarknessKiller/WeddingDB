import { describe, it, expect } from 'vitest';
import { PublicError, isKioskRefusal } from './public.ts';

describe('isKioskRefusal', () => {
	const cases: [string, unknown, boolean][] = [
		['403', new PublicError('forbidden', 403), true],
		['404', new PublicError('gone', 404), true],
		['410', new PublicError('deleted', 410), true],
		['401', new PublicError('unauthorized', 401), false],
		['500', new PublicError('server', 500), false],
		['network Error', new Error('offline'), false],
		['non-Error', { status: 403 }, false],
		['undefined', undefined, false]
	];

	it.each(cases)('%s', (_name, value, expected) => {
		expect(isKioskRefusal(value)).toBe(expected);
	});
});

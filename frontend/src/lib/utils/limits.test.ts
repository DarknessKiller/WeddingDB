import { describe, it, expect } from 'vitest';
import { LIMITS, isValidPassword } from './limits';

describe('isValidPassword', () => {
	it('accepts 8 ASCII-printable characters and the 72 character maximum', () => {
		expect(isValidPassword('Abcdef1!')).toBe(true);
		expect(isValidPassword('a'.repeat(8))).toBe(true);
		expect(isValidPassword('a'.repeat(LIMITS.password))).toBe(true);
	});
	it('rejects 7 characters and 73', () => {
		expect(isValidPassword('a'.repeat(7))).toBe(false);
		expect(isValidPassword('a'.repeat(LIMITS.password + 1))).toBe(false);
	});
	it('rejects a space anywhere', () => {
		expect(isValidPassword('Abcdef1 ')).toBe(false);
		expect(isValidPassword('Abc def1!')).toBe(false);
	});
	it('rejects non-ASCII characters', () => {
		expect(isValidPassword('Abcdef1é')).toBe(false);
		expect(isValidPassword('Abcdef1€')).toBe(false);
		expect(isValidPassword('Abcdef1ï¼')).toBe(false);
	});
	it('rejects a trailing newline', () => {
		expect(isValidPassword('Abcdef1!\n')).toBe(false);
	});
});

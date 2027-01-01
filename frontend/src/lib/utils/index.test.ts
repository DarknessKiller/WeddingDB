import { describe, expect, it } from 'vitest';
import { isValidWeddingId } from './index.ts';

describe('isValidWeddingId', () => {
  it('accepts UUIDs and base64url wedding ids', () => {
    expect(isValidWeddingId('123e4567-e89b-12d3-a456-426614174000')).toBe(true);
    expect(isValidWeddingId('Kz5Vx9yQx0eAY0fF4mN2dQ')).toBe(true);
    expect(isValidWeddingId('Kz5Vx9yQx0eAY0fF4mN2dQ==')).toBe(true);
  });

  it('rejects values that would escape a href or API path', () => {
    expect(isValidWeddingId('//evil.com')).toBe(false);
    expect(isValidWeddingId('%2F%2Fevil.com')).toBe(false);
    expect(isValidWeddingId('..')).toBe(false);
    expect(isValidWeddingId('a/b')).toBe(false);
    expect(isValidWeddingId('')).toBe(false);
    expect(isValidWeddingId('short')).toBe(false);
  });
});

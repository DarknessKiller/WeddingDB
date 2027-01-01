import { describe, expect, it, vi } from 'vitest';
import { render } from 'svelte/server';
import ImageEditor, { uploadError, sanitizeImageUrl } from './ImageEditor.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

const FIVE_MIB = 5 * 1024 * 1024;
const NOT_ALLOWED = 'File type not allowed. Use JPG, PNG, GIF, WebP, or SVG';

describe('ImageEditor upload pre-check', () => {
	// Mirrors backend/internal/handlers/upload.go: refused before the bytes are sent.
	const cases: [string, { name: string; size: number }, string | null][] = [
		['jpeg at the cap', { name: 'logo.JPG', size: FIVE_MIB }, null],
		['svg allowed', { name: 'mark.svg', size: 1024 }, null],
		['webp allowed', { name: 'a.webp', size: 1 }, null],
		['gif allowed', { name: 'a.gif', size: 1 }, null],
		['over 5 MiB', { name: 'big.png', size: FIVE_MIB + 1 }, 'File too large (max 5 MiB)'],
		['HEIC not allowed', { name: 'photo.heic', size: 1024 }, NOT_ALLOWED],
		['AVIF not allowed', { name: 'photo.avif', size: 10 }, NOT_ALLOWED],
		['no extension', { name: 'photo', size: 10 }, NOT_ALLOWED],
		['trailing dot', { name: 'photo.', size: 10 }, NOT_ALLOWED]
	];
	it.each(cases)('%s', (_name, file, expected) => {
		expect(uploadError(file)).toBe(expected);
	});
});

describe('sanitizeImageUrl', () => {
	// Mirrors sanitizeURL in backend/internal/handlers/wedding.go.
	const cases: [string, string, string][] = [
		['https url', 'https://cdn.example.com/a.png', 'https://cdn.example.com/a.png'],
		['http url', 'http://x.test/a.png', 'http://x.test/a.png'],
		['site-relative path', '/uploads/a.png', '/uploads/a.png'],
		['dot-relative path', './a.png', './a.png'],
		['trims padding', '  /uploads/a.png  ', '/uploads/a.png'],
		['blocks protocol-relative url', '//evil.example/a.png', ''],
		['blocks javascript scheme', 'javascript:alert(1)', ''],
		['blocks data scheme', 'data:image/png;base64,AAAA', ''],
		['blocks parenthesis', 'https://x.test/a)b;c', ''],
		['blocks quote', 'https://x.test/a"b', ''],
		['blocks single quote', "https://x.test/a'b", ''],
		['blocks backslash', 'https://x.test/\\evil.example/a', ''],
		['blocks whitespace', 'https://x.test/a b', ''],
		['blocks braces', '/uploads/a}b{c', ''],
		['empty', '   ', '']
	];
	it.each(cases)('%s', (_name, input, expected) => {
		expect(sanitizeImageUrl(input)).toBe(expected);
	});
});

describe('ImageEditor preview', () => {
	const base = { size: 'cover', posX: '50%', posY: '50%', label: 'Logo' };

	it('quotes a valid URL inside the CSS url()', () => {
		const { body } = render(ImageEditor, { props: { ...base, value: '/uploads/logo.png' } });

		expect(body).toContain('background-image: url(&quot;/uploads/logo.png&quot;)');
	});

	it('never interpolates a CSS-breaking value into the background preview', () => {
		const { body } = render(ImageEditor, {
			props: { ...base, value: 'https://x.test/a);background:red;x((' }
		});

		expect(body).not.toContain('background-image');
		expect(body).not.toContain('background:red');
	});

	it('drops a non-http(s) url from the square image preview', () => {
		const { body } = render(ImageEditor, {
			props: { ...base, value: 'javascript:alert(1)', aspect: 'square' }
		});

		expect(body).not.toContain('javascript:');
		expect(body).toContain('src=""');
	});
});

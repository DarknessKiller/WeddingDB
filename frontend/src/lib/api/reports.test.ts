import { describe, it, expect } from 'vitest';
import { filenameFromDisposition, exportErrorMessage } from './reports.ts';

const fallback = 'angpao-report.csv';

describe('filenameFromDisposition', () => {
	it('reads an unquoted ASCII filename', () => {
		expect(filenameFromDisposition('attachment; filename=guest-report.csv', fallback)).toBe('guest-report.csv');
	});

	it('reads a quoted ASCII filename', () => {
		expect(filenameFromDisposition('attachment; filename="wedding report.csv"', fallback)).toBe('wedding report.csv');
	});

	it('reads an RFC 5987 UTF-8 filename', () => {
		expect(filenameFromDisposition("attachment; filename*=utf-8''angpao-report-%E9%99%88%E5%AE%B6.csv", fallback)).toBe('angpao-report-陈家.csv');
	});

	it('falls back when the header is missing', () => {
		expect(filenameFromDisposition(null, fallback)).toBe(fallback);
		expect(filenameFromDisposition('attachment', fallback)).toBe(fallback);
	});

	it('falls back when the RFC 5987 value is malformed', () => {
		expect(filenameFromDisposition("attachment; filename*=utf-8''%E9%99", fallback)).toBe(fallback);
	});
});

describe('exportErrorMessage', () => {
	const response = (body: string) => new Response(body, { status: 403 });

	it('reads the title of a JSON error body', async () => {
		expect(await exportErrorMessage(response('{"title":"Forbidden"}'))).toBe('Forbidden');
	});

	it('keeps a plain-text error body', async () => {
		expect(await exportErrorMessage(response('  upstream timeout  '))).toBe('upstream timeout');
	});

	it('falls back when the body is empty', async () => {
		expect(await exportErrorMessage(response(''))).toBe('Export failed');
	});
});
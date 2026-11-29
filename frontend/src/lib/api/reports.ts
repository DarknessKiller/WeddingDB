import { apiFetch } from './client';
import { downloadBlob } from '../utils/download.ts';

// Go's mime.FormatMediaType writes filename*=UTF-8''... for any non-ASCII name
// and an unquoted filename=... for plain ASCII; neither is filename="...".
export function filenameFromDisposition(disposition: string | null, fallback: string): string {
	if (!disposition) return fallback;
	const extended = disposition.match(/filename\*\s*=\s*([^;]+)/i);
	if (extended) {
		// RFC 5987: charset'language'percent-encoded-value
		const value = extended[1].trim().replace(/^"|"$/g, '');
		const encoded = value.slice(value.lastIndexOf("'") + 1);
		try {
			const decoded = decodeURIComponent(encoded);
			if (decoded) return decoded;
		} catch {
			// Malformed percent encoding: fall through to the plain forms.
		}
	}
	const quoted = disposition.match(/filename\s*=\s*"((?:[^"\\]|\\.)*)"/i);
	if (quoted) return quoted[1].replace(/\\(.)/g, '$1');
	const bare = disposition.match(/filename\s*=\s*([^;]+)/i);
	if (bare) return bare[1].trim();
	return fallback;
}

/** A JSON error body keeps the server's title; a plain body is shown as text. */
export async function exportErrorMessage(res: Response): Promise<string> {
	const body = await res.text().catch(() => '');
	try {
		const title = JSON.parse(body)?.title;
		if (typeof title === 'string' && title.trim()) return title.trim();
	} catch {
		// Not JSON: fall through to the body text.
	}
	return body.trim().slice(0, 200) || 'Export failed';
}

export async function exportAngpaoReport(weddingId: string, format: 'csv' | 'xlsx'): Promise<void> {
	const res = await apiFetch(`/api/weddings/${weddingId}/reports/angpao?format=${format}`, { signal: AbortSignal.timeout(60_000) });
	if (!res.ok) throw new Error(await exportErrorMessage(res));
	const blob = await res.blob();
	const filename = filenameFromDisposition(res.headers.get('Content-Disposition'), `angpao-report.${format}`);
	downloadBlob(blob, filename);
}

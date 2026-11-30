import { LIMITS } from './limits.ts';
import { guestEmailSchema } from './reservation.ts';

// parseCsv reads RFC 4180 text: quotes protect commas, newlines and "" escapes.
// Rows are returned verbatim so callers keep their own column mapping.
export function parseCsv(text: string): string[][] {
	// Excel's UTF-8 BOM would otherwise make a quoted first header a literal string.
	text = text.replace(/^\uFEFF/, '');
	const rows: string[][] = [];
	let row: string[] = [];
	let field = '';
	let quoted = false;
	for (let i = 0; i < text.length; i++) {
		const ch = text[i];
		if (quoted) {
			if (ch === '"') {
				if (text[i + 1] === '"') {
					field += '"';
					i++;
				} else {
					quoted = false;
				}
			} else {
				field += ch;
			}
			continue;
		}
		// Spaces before an opening quote (`a, "b, c"`) are padding, not content.
		if (ch === '"' && field.trim() === '') {
			quoted = true;
			field = '';
		} else if (ch === ',') {
			row.push(field);
			field = '';
		} else if (ch === '\n' || ch === '\r') {
			// A bare \r (old Mac) ends a row too; the \n of a \r\n pair is skipped.
			if (ch === '\r' && text[i + 1] === '\n') i++;
			row.push(field);
			rows.push(row);
			row = [];
			field = '';
		} else {
			field += ch;
		}
	}
	// Otherwise the rest of the file silently becomes one field.
	if (quoted) throw new Error('Unterminated quote in CSV');
	if (field !== '' || row.length > 0) {
		row.push(field);
		rows.push(row);
	}
	return rows.filter((r) => r.some((c) => c !== ''));
}

// unquoteField undoes the apostrophe guard exportCsv puts before a formula.
export function unquoteField(value: string): string {
	return value.replace(/^'([=+\-@\t\r])/, '$1');
}

const RSVP_VALUES = new Set(['confirmed', 'pending', 'declined', 'no_response']);
const RSVP_ALIASES: Record<string, string> = {
	yes: 'confirmed',
	attending: 'confirmed',
	true: 'confirmed',
	no: 'declined',
	maybe: 'pending'
};

// charLen counts code points, matching the backend's rune caps.
function charLen(value: string): number {
	return [...value].length;
}

export function normalizeRsvp(value: string | undefined): string {
	const v = (value ?? '').trim().toLowerCase();
	if (!v) return 'no_response';
	const mapped = RSVP_ALIASES[v] ?? v;
	return RSVP_VALUES.has(mapped) ? mapped : 'no_response';
}

export interface CsvGuestRow {
	id?: string;
	name: string;
	email?: string;
	pax: number;
	rsvp: string;
	isVip: boolean;
	notes?: string;
	dietary: string[];
	table?: string;
	seat?: number;
}

// Ids are minted per file read, so pressing Import again after a lost response skips the rows
// the server already wrote. Picking the same file again after a failed import must reuse
// those ids: new ids would import the rows an earlier chunk wrote twice. Reuse is per row, on
// the parsed fields (the id ignored), so fixing one bad row keeps every other row's id and a
// row that moved keeps it too. Identical rows pair up one-to-one in order.
// shortcut: the attempts this reuses ids from live in page memory only, so a reload loses them,
// and the half-match threshold in pickImportAttempt is a heuristic: a heavily edited retry of
// the same file mints new ids for its changed rows.
const rowFields = (row: object) => JSON.stringify(Object.entries(row).filter(([key]) => key !== 'id'));

export function reuseImportIds<R extends object, T extends { id?: string }>(rows: R[], previous: T[], mint: () => string): (R & { id: string })[] {
	const spare = new Map<string, string[]>();
	for (const row of previous) {
		if (!row.id) continue;
		const key = rowFields(row);
		spare.set(key, [...(spare.get(key) ?? []), row.id]);
	}
	// Accepted limit: a row edited after an earlier chunk already wrote it gets a new id, so the
	// old version stays and the edited one is added.
	return rows.map((row) => ({ ...row, id: spare.get(rowFields(row))?.shift() ?? mint() }));
}

// Which unfinished import a freshly picked file is a retry of: the attempt with the most rows
// whose fields match it, ties going to the newest. Null unless at least half of the new rows
// match, so an unrelated file does not take another attempt's ids (a guest with identical CSV
// fields would be dropped as already imported).
export function pickImportAttempt<T extends { id?: string }>(rows: object[], attempts: T[][]): T[] | null {
	let best: T[] | null = null;
	let bestMatches = 0;
	for (const attempt of [...attempts].reverse()) {
		const spare = new Map<string, number>();
		for (const row of attempt) spare.set(rowFields(row), (spare.get(rowFields(row)) ?? 0) + 1);
		let matches = 0;
		for (const row of rows) {
			const key = rowFields(row);
			const left = spare.get(key) ?? 0;
			if (left > 0) {
				spare.set(key, left - 1);
				matches++;
			}
		}
		// Newest wins a tie: attempts are visited newest first, so only a strict win replaces.
		if (matches > bestMatches) {
			best = attempt;
			bestMatches = matches;
		}
	}
	return bestMatches * 2 >= rows.length ? best : null;
}

// An import that was sent but did not finish: the rows with their client ids, per wedding.
// written holds the ids a chunk of it confirmed, so a retry drops them even after the user
// deleted those guests: the server will not create them again.
export interface ImportAttempt<T extends { id?: string }> {
	wid: string;
	rows: T[];
	written?: string[];
}

// Add one attempt to the list. A re-picked retry of the same file builds a new array with the
// same ids, and each retry must not add a copy that evicts another file's attempt: an entry is
// replaced when it is the same array or, for the same wedding, when every id it wrote is in the
// new rows. An older attempt with rows these lack stays, so its ids are not lost, and another
// wedding's entry never matches.
export function pushImportAttempt<T extends { id?: string }>(list: ImportAttempt<T>[], wid: string, rows: T[], cap: number): ImportAttempt<T>[] {
	const ids = new Set(rows.map((r) => r.id));
	const replaced = list.filter((a) => a.rows === rows || (a.wid === wid && a.rows.every((r) => ids.has(r.id))));
	// Ids the replaced entry already wrote stay written: a later retry must not count them.
	const written = replaced.flatMap((a) => a.written ?? []);
	return [...list.filter((a) => !replaced.includes(a)), { wid, rows, written }].slice(-cap);
}

// A retried import re-sends the whole preview, but the server already holds the rows an
// earlier chunk wrote: they carry their client ids. Drop them before resolving, or their pax
// and seats count twice and the remaining rows on a shared table lose their seat.
export function dropImportedRows<T extends { id?: string }>(rows: T[], existing: Iterable<string>): T[] {
	const ids = new Set(existing);
	return rows.filter((r) => !r.id || !ids.has(r.id));
}

// The ids this wedding's unfinished imports confirmed written. The server skips an id it
// already wrote, deleted or not, so a retry must not count those rows again.
export function writtenImportIds(attempts: ImportAttempt<{ id?: string }>[], wid: string): string[] {
	return attempts.filter((a) => a.wid === wid).flatMap((a) => a.written ?? []);
}

// Record the ids of a chunk the server confirmed written on this wedding's attempt. The
// attempt is matched by the preview array it was pushed with.
export function recordImportWritten<T extends { id?: string }>(attempts: ImportAttempt<T>[], wid: string, rows: T[], chunk: T[]): ImportAttempt<T>[] {
	const ids = chunk.map((r) => r.id).filter((id) => id !== undefined);
	return attempts.map((a) => (a.wid === wid && a.rows === rows ? { ...a, written: [...(a.written ?? []), ...ids] } : a));
}

// resolveImportTables matches a CSV table name to a known table and drops the
// seat when the table did not resolve: the API rejects a seat without a table.
// A seat range past the table's capacity is dropped too: the API rejects the
// whole import for one such row, so a duplicate seat (already taken, held by an
// earlier row, or occupied by a guest already on the table) or a table past its
// pax cap leaves only the bad row unassigned instead of failing the file.
// A name shared by several tables is ambiguous, so it resolves to no table.
export function resolveImportTables<T extends { table?: string; seat?: number; pax?: number }>(
	rows: T[],
	tables: { id: string; name: string; capacity: number }[],
	existingPax: Record<string, number> = {},
	existingSeats: Record<string, Iterable<number>> = {}
): { rows: (T & { tableId?: string; seat?: number })[]; unresolved: number } {
	let unresolved = 0;
	// Seats claimed by earlier rows of the same file or by guests already on the
	// table, and pax per table (seated or not): the server caps a table by total
	// headcount, including guests already on it, so the cap starts from the
	// current headcount.
	const used = new Map<string, Set<number>>(Object.entries(existingSeats).map(([id, seats]) => [id, new Set(seats)]));
	const paxIn = new Map(Object.entries(existingPax));
	const resolved = rows.map((g) => {
		if (!g.table) {
			if (g.seat !== undefined) unresolved++;
			return { ...g, seat: undefined };
		}
		const name = g.table.trim().toLowerCase();
		const matches = tables.filter((t) => t.name.trim().toLowerCase() === name);
		if (matches.length !== 1) {
			unresolved++;
			return { ...g, tableId: undefined, seat: undefined };
		}
		const match = matches[0];
		const pax = g.pax ?? 1;
		if ((paxIn.get(match.id) ?? 0) + pax > match.capacity) {
			unresolved++;
			return { ...g, tableId: undefined, seat: undefined };
		}
		paxIn.set(match.id, (paxIn.get(match.id) ?? 0) + pax);
		let seat = g.seat;
		if (seat !== undefined) {
			const taken = used.get(match.id) ?? new Set<number>();
			const seats = Array.from({ length: pax }, (_, i) => seat! + i);
			if (seat < 1 || seats.some((s) => s > match.capacity || taken.has(s))) {
				unresolved++;
				seat = undefined;
			} else {
				for (const s of seats) taken.add(s);
				used.set(match.id, taken);
			}
		}
		return { ...g, tableId: match.id, seat };
	});
	return { rows: resolved, unresolved };
}

// csvToGuests maps parsed rows to the import shape, dropping rows the API would
// reject (length caps) and clamping pax to the server's party limit.
export function csvToGuests(rows: string[][]): { guests: CsvGuestRow[]; dropped: number } {
	if (rows.length < 2) return { guests: [], dropped: 0 };
	const headers = rows[0].map((h) => h.trim().toLowerCase());
	const idx = (names: string[]) => headers.findIndex((h) => names.includes(h));
	const nameIdx = idx(['name']);
	if (nameIdx === -1) return { guests: [], dropped: 0 };
	const emailIdx = idx(['email']);
	const paxIdx = idx(['pax']);
	const rsvpIdx = idx(['rsvp']);
	const vipIdx = idx(['vip', 'isvip']);
	const notesIdx = idx(['notes']);
	const dietaryIdx = idx(['dietary']);
	const tableIdx = idx(['table', 'tablename']);
	const seatIdx = idx(['seat', 'seatnum', 'seat_number']);

	const guests: CsvGuestRow[] = [];
	let dropped = 0;
	for (const cells of rows.slice(1)) {
		const cols = cells.map((c) => unquoteField(c.trim()));
		const pick = (i: number) => (i >= 0 ? cols[i] : undefined) ?? '';
		const name = pick(nameIdx);
		const email = pick(emailIdx);
		const notes = pick(notesIdx);
		const dietary = pick(dietaryIdx)
			.split(';')
			.map((d) => d.trim())
			.filter(Boolean);
		if (
			!name ||
			charLen(name) > LIMITS.name ||
			charLen(email) > LIMITS.email ||
			!guestEmailSchema.safeParse(email).success ||
			charLen(notes) > LIMITS.guestNotes ||
			dietary.length > LIMITS.dietaryItems ||
			dietary.some((d) => charLen(d) > LIMITS.dietaryItem)
		) {
			dropped++;
			continue;
		}
		const pax = Math.min(LIMITS.guestPax, Math.max(1, parseInt(pick(paxIdx)) || 1));
		const vip = pick(vipIdx).toLowerCase();
		guests.push({
			name,
			email: email || undefined,
			pax,
			rsvp: normalizeRsvp(pick(rsvpIdx)),
			isVip: vip === 'yes' || vip === '1' || vip === 'true',
			notes: notes || undefined,
			dietary,
			table: pick(tableIdx) || undefined,
			seat: parseInt(pick(seatIdx)) > 0 ? parseInt(pick(seatIdx)) : undefined
		});
	}
	return { guests, dropped };
}

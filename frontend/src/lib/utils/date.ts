const ISO_DATE = /^(\d{4})-(\d{2})-(\d{2})/;

// A stored YYYY-MM-DD (or ISO timestamp) is a calendar date, not an instant:
// parse its components as local time so UTC-5 browsers do not show the day before.
export function parseWeddingDate(value: string): Date | null {
	const m = ISO_DATE.exec(value ?? '');
	if (m) {
		const year = Number(m[1]);
		const month = Number(m[2]) - 1;
		const day = Number(m[3]);
		const date = new Date(year, month, day);
		if (date.getFullYear() !== year || date.getMonth() !== month || date.getDate() !== day) return null;
		return date;
	}
	const fallback = new Date(value);
	return isNaN(fallback.getTime()) ? null : fallback;
}

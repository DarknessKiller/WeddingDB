// tableName is the visible label for a table id: the name when the table is
// known, the fallback when its id is unknown or its name is blank. Never the
// raw id, which is a UUID the user cannot read.
export function tableName(
	id: string | null | undefined,
	tables: readonly { id: string; name: string }[],
	fallback = 'Unknown table',
): string {
	if (!id) return '—';
	return tables.find(t => t.id === id)?.name.trim() || fallback;
}

// nextTableName is the default name for a new table: the smallest positive N
// with no existing "Table N", so a name never repeats after a middle table is
// deleted. Comparison ignores case and surrounding spaces.
export function nextTableName(tables: readonly { name: string }[]): string {
	const taken = new Set(tables.map(t => t.name.trim().toLowerCase()));
	let n = 1;
	while (taken.has(`table ${n}`)) n++;
	return `Table ${n}`;
}

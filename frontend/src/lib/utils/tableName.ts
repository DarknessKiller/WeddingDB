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

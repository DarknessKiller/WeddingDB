// Only the fields the user edited since load: a full-form PUT would overwrite
// another admin's changes to fields this form never touched.
export function changedFields<T extends object>(current: T, loaded: T): Partial<T> {
	return Object.fromEntries(
		Object.entries(current).filter(([k, v]) => v !== (loaded as Record<string, unknown>)[k])
	) as Partial<T>;
}

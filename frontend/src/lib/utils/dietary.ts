// One dietary list for every form: the reservation page and the guest drawer
// both store these ids, so a guest saved in either place matches the other.
export const DIETARY_OPTIONS = [
	{ id: 'halal', label: 'Halal' },
	{ id: 'vegetarian', label: 'Vegetarian' },
	{ id: 'vegan', label: 'Vegan' },
	{ id: 'gluten_free', label: 'Gluten-Free' },
	{ id: 'nut_free', label: 'Nut-Free' },
	{ id: 'seafood_free', label: 'No Seafood' },
];

// Rows saved before the ids were shared hold the label instead: read either as
// its id. Anything else is a free-text dietary note and passes through.
export function dietaryId(value: string): string {
	const key = value.trim().toLowerCase();
	return DIETARY_OPTIONS.find((o) => o.id === key || o.label.toLowerCase() === key)?.id ?? value;
}

export function dietaryLabel(value: string): string {
	const id = dietaryId(value);
	return DIETARY_OPTIONS.find((o) => o.id === id)?.label ?? value;
}

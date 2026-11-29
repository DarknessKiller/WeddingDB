import { describe, expect, it } from 'vitest';
import { render } from 'svelte/server';
import EditToolbar from './EditToolbar.svelte';

const base = {
	hallWidth: 860,
	hallHeight: 1000,
	onSave: () => {},
	onCancel: () => {},
	onDelete: () => {},
	onAddElement: () => {},
	onUpdateSelected: () => {},
	onWidthChange: () => {},
	onHeightChange: () => {}
};
const selected = { kind: 'element', id: 'e1', type: 'stage' } as const;

// SSR interleaves hydration markers with the button text, so match by label
// position and take the opening tag that precedes it.
function buttonFor(body: string, label: string): string {
	const at = body.indexOf(label);
	return at < 0 ? '' : body.slice(body.lastIndexOf('<button', at), at);
}

function inputFor(body: string, id: string): string {
	return new RegExp(`<input[^>]*id="${id}"[^>]*>`).exec(body)?.[0] ?? '';
}

describe('EditToolbar while saving', () => {
	it('refuses add, delete, reorder and align from the toolbar', () => {
		const { body } = render(EditToolbar, {
			props: { ...base, saving: true, selectedId: 'e1', selectedItem: selected, selectedCount: 2, elementCount: 2 }
		});
		expect(buttonFor(body, 'Stage')).toContain('disabled=""');
		expect(buttonFor(body, 'Delete')).toContain('disabled=""');
		expect(buttonFor(body, 'Front')).toContain('disabled=""');
		expect(buttonFor(body, 'Back')).toContain('disabled=""');
		const alignLeft = /<button[^>]*aria-label="Align left"[^>]*>/.exec(body)?.[0] ?? '';
		expect(alignLeft).toContain('disabled=""');
	});

	it('leaves the same controls enabled when no save is running', () => {
		const { body } = render(EditToolbar, {
			props: { ...base, saving: false, selectedId: 'e1', selectedItem: selected, selectedCount: 2, elementCount: 2 }
		});
		expect(buttonFor(body, 'Stage')).not.toContain('disabled=""');
		expect(buttonFor(body, 'Delete')).not.toContain('disabled=""');
		const alignLeft = /<button[^>]*aria-label="Align left"[^>]*>/.exec(body)?.[0] ?? '';
		expect(alignLeft).not.toContain('disabled=""');
	});

	it('locks the hall size and property inputs and the save button', () => {
		const { body } = render(EditToolbar, {
			props: {
				...base,
				saving: true,
				dirty: true,
				selectedId: 'e1',
				selectedItem: selected,
				seatedPax: 1
			}
		});
		expect(body).toContain('Saving...');
		const widthInput = inputFor(body, 'hall-w');
		const degreeInput = inputFor(body, 'sel-degree');
		expect(widthInput).toContain('disabled=""');
		expect(degreeInput).toContain('disabled=""');
	});
});

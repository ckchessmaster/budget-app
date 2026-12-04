import { fireEvent, render } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import CategoryFocusPills, { FOCUS_ALL, FOCUS_INCOME } from './CategoryFocusPills.svelte';

describe('CategoryFocusPills', () => {
	it('renders a dropdown with All Categories, Income, and deduplicated group options in order', () => {
		const { getByTestId } = render(CategoryFocusPills, {
			props: {
				groups: ['Essentials', 'Lifestyle', 'Essentials', 'Sinking Funds', 'Debt Paydown'],
				selected: FOCUS_ALL,
				onSelect: vi.fn()
			}
		});

		const select = getByTestId('category-focus-select') as HTMLSelectElement;
		const options = Array.from(select.options).map((o) => ({
			value: o.value,
			label: o.textContent?.trim()
		}));
		expect(options).toEqual([
			{ value: FOCUS_ALL, label: 'All Categories' },
			{ value: FOCUS_INCOME, label: 'Income' },
			{ value: 'Essentials', label: 'Essentials' },
			{ value: 'Lifestyle', label: 'Lifestyle' },
			{ value: 'Sinking Funds', label: 'Sinking Funds' },
			{ value: 'Debt Paydown', label: 'Debt Paydown' }
		]);
		expect(select.value).toBe(FOCUS_ALL);
	});

	it('reflects selected option and fires onSelect when changed', async () => {
		const onSelect = vi.fn();
		const { getByTestId } = render(CategoryFocusPills, {
			props: {
				groups: ['Essentials', 'Lifestyle'],
				selected: 'Essentials',
				onSelect
			}
		});

		const select = getByTestId('category-focus-select') as HTMLSelectElement;
		expect(select.value).toBe('Essentials');

		await fireEvent.change(select, { target: { value: FOCUS_INCOME } });
		expect(onSelect).toHaveBeenCalledWith(FOCUS_INCOME);

		await fireEvent.change(select, { target: { value: 'Lifestyle' } });
		expect(onSelect).toHaveBeenCalledWith('Lifestyle');

		await fireEvent.change(select, { target: { value: FOCUS_ALL } });
		expect(onSelect).toHaveBeenCalledWith(FOCUS_ALL);
	});
});

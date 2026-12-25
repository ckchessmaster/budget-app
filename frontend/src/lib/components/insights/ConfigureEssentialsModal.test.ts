import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const { updateEssentialCategoriesMock } = vi.hoisted(() => ({
	updateEssentialCategoriesMock: vi.fn()
}));

vi.mock('$lib/api/insights', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/insights')>('$lib/api/insights');
	return {
		...actual,
		updateEssentialCategories: (...args: unknown[]) => updateEssentialCategoriesMock(...args)
	};
});

import ConfigureEssentialsModal from './ConfigureEssentialsModal.svelte';

describe('ConfigureEssentialsModal', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		updateEssentialCategoriesMock.mockResolvedValue([]);
	});

	it('updates live Bare-Bones Monthly Burn total and saves selected essential IDs', async () => {
		const onClose = vi.fn();
		const onSaved = vi.fn();

		const { getByTestId, getByLabelText } = render(ConfigureEssentialsModal, {
			props: {
				isOpen: true,
				categories: [
					{ id: 'c1', name: 'Rent', groupName: 'Essentials', monthlyBudget: 1500, isEssential: true, rolloverMode: 'SWEEP' },
					{ id: 'c2', name: 'Groceries', groupName: 'Essentials', monthlyBudget: 500, isEssential: false, rolloverMode: 'SWEEP' },
					{ id: 'c3', name: 'Dining', groupName: 'Lifestyle', monthlyBudget: 250, isEssential: false, rolloverMode: 'SWEEP' }
				],
				onClose,
				onSaved
			}
		});

		expect(getByTestId('modal-bare-bones-total').textContent?.trim()).toBe('$1,500.00');

		await fireEvent.click(getByLabelText(/Groceries/));
		expect(getByTestId('modal-bare-bones-total').textContent?.trim()).toBe('$2,000.00');

		await fireEvent.click(getByTestId('save-essentials-btn'));
		await waitFor(() => {
			expect(updateEssentialCategoriesMock).toHaveBeenCalledWith(['c1', 'c2'], []);
			expect(onSaved).toHaveBeenCalledTimes(1);
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('saves unchecked non-SWEEP savings categories as runway exclusions', async () => {
		const onClose = vi.fn();
		const onSaved = vi.fn();

		const { getByTestId, queryByTestId } = render(ConfigureEssentialsModal, {
			props: {
				isOpen: true,
				categories: [
					{ id: 'c1', name: 'Rent', groupName: 'Essentials', monthlyBudget: 1500, isEssential: true, rolloverMode: 'SWEEP' },
					{ id: 's1', name: 'Vacation Fund', groupName: 'Sinking Funds', monthlyBudget: 200, isEssential: false, rolloverMode: 'TARGET_CAP' },
					{ id: 's2', name: 'Taxes', groupName: 'Sinking Funds', monthlyBudget: 300, isEssential: false, rolloverMode: 'ROLLOVER_BALANCE', excludeFromRunway: true }
				],
				onClose,
				onSaved
			}
		});

		// Savings section only lists non-SWEEP categories; Taxes starts unchecked.
		const vacationCheckbox = getByTestId('runway-include-s1') as HTMLInputElement;
		const taxesCheckbox = getByTestId('runway-include-s2') as HTMLInputElement;
		expect(vacationCheckbox.checked).toBe(true);
		expect(taxesCheckbox.checked).toBe(false);
		// Rent is SWEEP so it never appears in the savings section.
		expect(queryByTestId('runway-include-c1')).toBeNull();

		// Exclude Vacation Fund too.
		await fireEvent.click(vacationCheckbox);
		await fireEvent.click(getByTestId('save-essentials-btn'));
		await waitFor(() => {
			expect(updateEssentialCategoriesMock).toHaveBeenCalledWith(['c1'], ['s1', 's2']);
			expect(onSaved).toHaveBeenCalledTimes(1);
		});
	});

	it('re-includes a previously excluded savings category', async () => {
		const onClose = vi.fn();
		const onSaved = vi.fn();

		const { getByTestId } = render(ConfigureEssentialsModal, {
			props: {
				isOpen: true,
				categories: [
					{ id: 's2', name: 'Taxes', groupName: 'Sinking Funds', monthlyBudget: 300, isEssential: false, rolloverMode: 'ROLLOVER_BALANCE', excludeFromRunway: true }
				],
				onClose,
				onSaved
			}
		});

		const taxesCheckbox = getByTestId('runway-include-s2') as HTMLInputElement;
		expect(taxesCheckbox.checked).toBe(false);
		await fireEvent.click(taxesCheckbox);
		await fireEvent.click(getByTestId('save-essentials-btn'));
		await waitFor(() => {
			expect(updateEssentialCategoriesMock).toHaveBeenCalledWith([], []);
		});
	});
});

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
					{ id: 'c1', name: 'Rent', groupName: 'Essentials', monthlyBudget: 1500, isEssential: true },
					{ id: 'c2', name: 'Groceries', groupName: 'Essentials', monthlyBudget: 500, isEssential: false },
					{ id: 'c3', name: 'Dining', groupName: 'Lifestyle', monthlyBudget: 250, isEssential: false }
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
			expect(updateEssentialCategoriesMock).toHaveBeenCalledWith(['c1', 'c2']);
			expect(onSaved).toHaveBeenCalledTimes(1);
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});
});

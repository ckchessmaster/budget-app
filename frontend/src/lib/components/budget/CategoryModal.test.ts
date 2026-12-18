import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import CategoryModal from './CategoryModal.svelte';

describe('CategoryModal', () => {
	it('renders Monthly Due Day only once for Monthly Expense and closes on Escape without saving', async () => {
		const fetchMock = vi.fn();
		vi.stubGlobal('fetch', fetchMock);
		const onClose = vi.fn();
		const onSuccess = vi.fn();

		const { getAllByLabelText, getByLabelText } = render(CategoryModal, {
			props: {
				isOpen: true,
				editingCategory: null,
				allCategories: [
					{
						id: 'cat-1',
						name: 'Groceries',
						groupName: 'Essentials',
						rolloverMode: 'SWEEP',
						sweepTargetCategoryId: null,
						targetAmount: null,
						targetDate: null,
						targetCadence: 'NONE',
						sortOrder: 0,
						originalPlanned: 400,
						effectiveTarget: 400,
						spentCleared: 0,
						spentPending: 0,
						remaining: 400
					}
				],
				availableGroups: ['Essentials'],
				defaultGroupName: 'Essentials',
				onClose,
				onSuccess
			}
		});

		expect(getAllByLabelText('Monthly Due Day (optional)')).toHaveLength(1);

		await fireEvent.input(getByLabelText('Item Name'), { target: { value: 'Water' } });
		await fireEvent.keyDown(window, { key: 'Escape' });

		expect(onClose).toHaveBeenCalledTimes(1);
		expect(onSuccess).not.toHaveBeenCalled();
		expect(fetchMock).not.toHaveBeenCalled();
	});

	it('clears Monthly Due Day to null without triggering a validation error on save', async () => {
		const fetchMock = vi.fn().mockResolvedValue(
			new Response(JSON.stringify({ id: 'cat-1' }), {
				status: 200,
				headers: { 'Content-Type': 'application/json' }
			})
		);
		vi.stubGlobal('fetch', fetchMock);
		const onSuccess = vi.fn();

		const { getByLabelText, getByRole, queryByRole } = render(CategoryModal, {
			props: {
				isOpen: true,
				editingCategory: {
					id: 'cat-1',
					name: 'Rent',
					groupName: 'Essentials',
					rolloverMode: 'SWEEP',
					sweepTargetCategoryId: null,
					targetAmount: null,
					targetDate: '2000-01-15',
					targetCadence: 'MONTHLY',
					sortOrder: 0,
					originalPlanned: 1500,
					effectiveTarget: 1500,
					spentCleared: 0,
					spentPending: 0,
					remaining: 1500
				},
				allCategories: [],
				availableGroups: ['Essentials'],
				defaultGroupName: 'Essentials',
				onClose: vi.fn(),
				onSuccess
			}
		});

		const dueDayInput = getByLabelText('Monthly Due Day (optional)');
		await fireEvent.input(dueDayInput, { target: { value: '' } });
		await fireEvent.click(getByRole('button', { name: 'Save Item' }));

		await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
		expect(queryByRole('alert')).toBeNull();
		const [, init] = fetchMock.mock.calls[0];
		expect(init?.method).toBe('PUT');
		expect(JSON.parse(init?.body as string)).toMatchObject({
			target_date: null,
			target_cadence: 'NONE'
		});
		expect(onSuccess).toHaveBeenCalledTimes(1);
	});
});

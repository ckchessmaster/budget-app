import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import BudgetMovesModal from './BudgetMovesModal.svelte';
import type { BudgetReallocation } from '$lib/types/budget';

beforeEach(() => {
	HTMLDialogElement.prototype.showModal = function () {
		this.setAttribute('open', '');
	};
	HTMLDialogElement.prototype.close = function () {
		this.removeAttribute('open');
		this.dispatchEvent(new Event('close'));
	};
});

const sampleMoves: BudgetReallocation[] = [
	{
		id: 'leg-1',
		batchId: 'batch-1',
		yearMonth: '2026-11-01',
		sourceType: 'CATEGORY',
		fromCategoryId: 'cat-gas',
		fromCategoryName: 'Gas/Tolls',
		toCategoryId: 'cat-groc',
		toCategoryName: 'Groceries',
		amount: 89.71,
		reason: 'Split cover',
		createdAt: '2026-11-23T12:00:00Z'
	},
	{
		id: 'leg-2',
		batchId: 'batch-1',
		yearMonth: '2026-11-01',
		sourceType: 'LEFT_TO_BUDGET',
		toCategoryId: 'cat-groc',
		toCategoryName: 'Groceries',
		amount: 50,
		reason: 'Split cover',
		createdAt: '2026-11-23T12:00:00Z'
	},
	{
		id: 'single-1',
		batchId: null,
		yearMonth: '2026-11-01',
		sourceType: 'SAVINGS_DRAW',
		toCategoryId: 'cat-car',
		toCategoryName: 'Car Repair',
		amount: 120,
		reason: 'Cushion draw',
		createdAt: '2026-11-20T12:00:00Z'
	}
];

describe('BudgetMovesModal', () => {
	it('groups multi-leg batches with Undo All and supports single-leg Undo', async () => {
		const onUndo = vi.fn().mockResolvedValue(undefined);
		const onUndoBatch = vi.fn().mockResolvedValue(undefined);

		const { getByTestId, getAllByTestId } = render(BudgetMovesModal, {
			props: {
				isOpen: true,
				yearMonth: '2026-11',
				reallocations: sampleMoves,
				onUndo,
				onUndoBatch,
				onClose: vi.fn()
			}
		});

		const batchCard = getByTestId('moves-batch-card');
		expect(batchCard.textContent).toContain('Groceries');
		expect(batchCard.textContent).toContain('+$139.71');
		expect(batchCard.textContent).toContain('Gas/Tolls');
		expect(batchCard.textContent).toContain('Left to Budget');

		expect(getByTestId('moves-single-row').textContent).toContain('Savings / Unreserved Cash');

		await fireEvent.click(getByTestId('undo-batch-btn'));
		await waitFor(() => {
			expect(onUndoBatch).toHaveBeenCalledWith('batch-1');
		});

		const legUndoBtns = getAllByTestId('undo-leg-btn');
		await fireEvent.click(legUndoBtns[legUndoBtns.length - 1]);
		await waitFor(() => {
			expect(onUndo).toHaveBeenCalledWith('single-1');
		});
	});

	it('hides Undo controls when readOnly is true', () => {
		const { queryByTestId } = render(BudgetMovesModal, {
			props: {
				isOpen: true,
				yearMonth: '2026-11',
				reallocations: sampleMoves,
				readOnly: true,
				onUndo: vi.fn(),
				onUndoBatch: vi.fn(),
				onClose: vi.fn()
			}
		});

		expect(queryByTestId('undo-batch-btn')).toBeNull();
		expect(queryByTestId('undo-leg-btn')).toBeNull();
	});
});

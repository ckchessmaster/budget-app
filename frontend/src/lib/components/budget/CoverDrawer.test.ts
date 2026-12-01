import { render, fireEvent, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import CoverDrawer from './CoverDrawer.svelte';

describe('CoverDrawer', () => {
	beforeEach(() => {
		vi.restoreAllMocks();
	});

	it('submits POST /api/v1/budget/reallocate with batch payload and caps default amount to donor available', async () => {
		const fetchMock = vi.fn().mockResolvedValue({
			ok: true,
			json: async () => ({ status: 'reallocated' })
		});
		vi.stubGlobal('fetch', fetchMock);

		const onClose = vi.fn();
		const onSuccess = vi.fn();

		const { getByRole, getByLabelText, getByTestId } = render(CoverDrawer, {
			props: {
				isOpen: true,
				yearMonth: '2026-11-01',
				targetCategory: {
					id: 'cat-overspent',
					name: 'Groceries',
					remaining: -150
				},
				availableDonors: [
					{ id: 'cat-empty', name: 'Rent', available: 0 },
					{ id: 'cat-donor', name: 'Gas/Tolls', available: 89.71 }
				],
				onClose,
				onSuccess
			}
		});

		const donorTrigger = getByLabelText('Move Money From');
		await fireEvent.click(donorTrigger);
		const donorOptions = document.querySelectorAll('[data-testid="cover-donor-0-option"]');
		// Only donor with available > 0 should be selectable
		expect(donorOptions.length).toBe(1);
		expect(donorOptions[0].textContent).toContain('Gas/Tolls');
		await fireEvent.click(donorTrigger);

		// Default amount must be capped at donor's $89.71 available, NOT the full $150 deficit
		const amountInput = getByLabelText('Amount ($)') as HTMLInputElement;
		expect(amountInput.value).toBe('89.71');

		// Attempting to exceed donor cap shows row error and disables submit
		await fireEvent.input(amountInput, { target: { value: '120.00' } });
		expect(getByTestId('row-cap-error').textContent).toContain('$89.71');
		const submitBtn = getByRole('button', { name: /^Cover \$/i }) as HTMLButtonElement;
		expect(submitBtn.disabled).toBe(true);

		// Click Fill to snap back to $89.71
		await fireEvent.click(getByTestId('fill-source-btn'));
		expect(amountInput.value).toBe('89.71');
		expect(submitBtn.disabled).toBe(false);
		expect(submitBtn.textContent).toContain('Partial');

		await fireEvent.click(submitBtn);

		await waitFor(() => {
			expect(fetchMock).toHaveBeenCalledTimes(1);
		});

		const [url, init] = fetchMock.mock.calls[0];
		expect(url).toContain('/api/v1/budget/reallocate');
		expect(init.method).toBe('POST');
		const body = JSON.parse(init.body);
		expect(body).toMatchObject({
			year_month: '2026-11-01',
			to_category_id: 'cat-overspent',
			transfers: [
				{
					source_type: 'CATEGORY',
					from_category_id: 'cat-donor',
					amount: 89.71
				}
			]
		});
		expect(onSuccess).toHaveBeenCalledTimes(1);
	});

	it('supports multi-source split covering across Left to Budget, Sinking Fund (with account warning), and Savings Draw', async () => {
		const fetchMock = vi.fn().mockResolvedValue({
			ok: true,
			json: async () => ({ status: 'reallocated' })
		});
		vi.stubGlobal('fetch', fetchMock);

		const onSuccess = vi.fn();

		const { getByRole, getByTestId, getAllByTestId } = render(CoverDrawer, {
			props: {
				isOpen: true,
				yearMonth: '2026-11-01',
				targetCategory: {
					id: 'cat-overspent',
					name: 'Groceries',
					remaining: -100,
					originalPlanned: 500
				},
				availableDonors: [
					{
						id: 'cat-fund',
						name: 'Emergency Fund',
						available: 40,
						rolloverMode: 'ROLLOVER_BALANCE',
						heldInAccountName: 'Ally HYSA'
					}
				],
				readyToAssign: 30,
				unreservedCash: 50,
				onClose: vi.fn(),
				onSuccess
			}
		});

		// Row 1 auto-picks Left to Budget ($30.00)
		expect(getByTestId('cover-donor-0-trigger').textContent).toContain('Left to Budget');

		// Add Row 2 -> auto-picks Emergency Fund ($40.00) and displays Ally HYSA warning
		await fireEvent.click(getByTestId('add-source-row-btn'));
		expect(getByTestId('cover-donor-1-trigger').textContent).toContain('Emergency Fund');
		expect(getByTestId('fund-account-warning').textContent).toContain('Ally HYSA');

		// Add Row 3 -> auto-picks Savings / Unreserved Cash ($30.00 remaining of $100 deficit)
		await fireEvent.click(getByTestId('add-source-row-btn'));
		expect(getByTestId('cover-donor-2-trigger').textContent).toContain('Savings / Unreserved Cash');

		const rows = getAllByTestId('cover-source-row');
		expect(rows.length).toBe(3);

		await fireEvent.click(getByRole('button', { name: 'Cover Overspend' }));

		await waitFor(() => {
			expect(fetchMock).toHaveBeenCalledTimes(1);
		});

		const [url, init] = fetchMock.mock.calls[0];
		expect(url).toContain('/api/v1/budget/reallocate');
		expect(JSON.parse(init.body)).toMatchObject({
			year_month: '2026-11-01',
			to_category_id: 'cat-overspent',
			transfers: [
				{ source_type: 'LEFT_TO_BUDGET', amount: 30 },
				{ source_type: 'CATEGORY', from_category_id: 'cat-fund', amount: 40 },
				{ source_type: 'SAVINGS_DRAW', amount: 30 }
			]
		});
		expect(onSuccess).toHaveBeenCalledTimes(1);
	});

	it('renders true shortfall actions (+ Add Income and Defer Shortfall to Month-End) when out of funds', async () => {
		const onAddIncome = vi.fn();
		const onDeferDeficit = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();

		const { getByTestId } = render(CoverDrawer, {
			props: {
				isOpen: true,
				yearMonth: '2026-11-01',
				targetCategory: {
					id: 'cat-overspent',
					name: 'Groceries',
					remaining: -200
				},
				availableDonors: [{ id: 'cat-donor', name: 'Dining', available: 50 }],
				deficitPreview: {
					totalDeficit: 200,
					totalCashDeficit: 120,
					totalCCDeficit: 80,
					totalAvailableToCover: 50,
					trueShortfall: 150
				},
				onAddIncome,
				onDeferDeficit,
				onClose,
				onSuccess: vi.fn()
			}
		});

		const panel = getByTestId('true-shortfall-panel');
		expect(panel.textContent).toContain('$150.00');
		expect(panel.textContent).toContain('$120.00 cash deduction');
		expect(panel.textContent).toContain('$80.00 credit card debt interlock');

		await fireEvent.click(getByTestId('cover-defer-deficit-btn'));
		await waitFor(() => {
			expect(onDeferDeficit).toHaveBeenCalledTimes(1);
		});

		await fireEvent.click(getByTestId('cover-add-income-btn'));
		expect(onAddIncome).toHaveBeenCalledTimes(1);
	});

	it('supports proactive Move Money mode on non-overspent categories', () => {
		const { getByText, getByRole } = render(CoverDrawer, {
			props: {
				isOpen: true,
				yearMonth: '2026-11-01',
				targetCategory: {
					id: 'cat-healthy',
					name: 'Vacation',
					remaining: 150
				},
				availableDonors: [{ id: 'cat-donor', name: 'Dining', available: 80 }],
				onClose: vi.fn(),
				onSuccess: vi.fn()
			}
		});

		expect(getByText('Move Money')).toBeTruthy();
		expect(getByRole('button', { name: 'Move Funds' })).toBeTruthy();
	});

	it('closes on Escape key press without submitting', async () => {
		const fetchMock = vi.fn();
		vi.stubGlobal('fetch', fetchMock);
		const onClose = vi.fn();

		render(CoverDrawer, {
			props: {
				isOpen: true,
				yearMonth: '2026-11-01',
				targetCategory: {
					id: 'cat-overspent',
					name: 'Groceries',
					remaining: -20
				},
				availableDonors: [{ id: 'cat-donor', name: 'Dining', available: 100 }],
				onClose,
				onSuccess: vi.fn()
			}
		});

		await fireEvent.keyDown(window, { key: 'Escape' });
		expect(onClose).toHaveBeenCalledTimes(1);
		expect(fetchMock).not.toHaveBeenCalled();
	});
});

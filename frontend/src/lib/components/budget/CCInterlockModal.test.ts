import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { CCDebtInterlock } from '$lib/types/budget';
import type { AccountItem } from '$lib/types/transaction';
import type { CategoryBudget } from '$lib/types/budget';

const { createCategoryMock, resolveMock, updateAccountMock } = vi.hoisted(() => ({
	createCategoryMock: vi.fn(),
	resolveMock: vi.fn(),
	updateAccountMock: vi.fn()
}));

vi.mock('$lib/api/budget', () => ({
	createCategory: createCategoryMock,
	resolveCCDebtInterlock: resolveMock
}));

vi.mock('$lib/api/transactions', () => ({
	updateAccount: updateAccountMock
}));

import CCInterlockModal from './CCInterlockModal.svelte';

type ModalProps = ComponentProps<typeof CCInterlockModal>;
import type { ComponentProps } from 'svelte';

beforeEach(() => {
	createCategoryMock.mockReset();
	resolveMock.mockReset();
	updateAccountMock.mockReset();
	HTMLDialogElement.prototype.showModal = function () {
		this.setAttribute('open', '');
	};
	HTMLDialogElement.prototype.close = function () {
		this.removeAttribute('open');
	};
});

function interlock(over: Partial<CCDebtInterlock> = {}): CCDebtInterlock {
	return {
		id: 'il-1',
		workspaceId: 'ws-1',
		accountId: 'acct-visa',
		accountName: 'Visa',
		sourceMonth: '2026-11-01',
		targetMonth: '2026-12-01',
		deficitAmount: 120.5,
		status: 'PENDING',
		resolvedAt: null,
		createdAt: '2026-12-01T00:00:00Z',
		...over
	};
}

function account(over: Partial<AccountItem> = {}): AccountItem {
	return {
		id: 'acct-visa',
		name: 'Visa',
		type: 'credit_card',
		currentBalance: -120.5,
		isOnBudget: true,
		cardMode: 'PAY_IN_FULL',
		initialDebtBaseline: 0,
		statementDueDay: null,
		debtPayoffCategoryId: null,
		...over
	} as AccountItem;
}

const RESOLVED = interlock({ id: 'il-9', status: 'RESOLVED_KEEP_DEDUCTION' });

function baseProps(over: Partial<ModalProps> = {}): ModalProps {
	return {
		isOpen: true,
		yearMonth: '2026-12',
		pendingInterlocks: [interlock()],
		allMonthInterlocks: [interlock()],
		accounts: [account()],
		categories: [],
		isOwner: true,
		onClose: vi.fn(),
		onResolved: vi.fn().mockResolvedValue(undefined),
		...over
	};
}

function buttonWithText(root: ParentNode, text: string): HTMLButtonElement {
	const btn = [...root.querySelectorAll('button')].find((b) => b.textContent?.includes(text));
	if (!btn) throw new Error(`no button containing ${JSON.stringify(text)}`);
	return btn as HTMLButtonElement;
}

/** Expand the convert panel for the single pending interlock. */
async function expandConvert(getByTestId: (id: string) => HTMLElement) {
	await fireEvent.click(buttonWithText(getByTestId('cc-interlock-item-il-1'), 'Convert to Debt'));
	return getByTestId('cc-interlock-convert-panel');
}

describe('CCInterlockModal state reset', () => {
	it('opens on the pending tab when there are pending interlocks', () => {
		const { getByTestId } = render(CCInterlockModal, { props: baseProps() });
		expect(getByTestId('cc-interlock-tab-pending').getAttribute('aria-selected')).toBe('true');
		expect(getByTestId('cc-interlock-tab-resolved').getAttribute('aria-selected')).toBe('false');
	});

	it('opens on the resolved tab when nothing is pending', () => {
		const { getByTestId } = render(
			CCInterlockModal,
			{ props: baseProps({ pendingInterlocks: [], allMonthInterlocks: [RESOLVED] }) }
		);
		expect(getByTestId('cc-interlock-tab-resolved').getAttribute('aria-selected')).toBe('true');
	});

	// Regression: resolving an interlock calls onResolved(), which reloads budget data, so
	// pendingInterlocks changes while the modal is still open. The reset must not run again.
	it('keeps the pending tab when pendingInterlocks empties while open', () => {
		const { getByTestId, rerender } = render(CCInterlockModal, { props: baseProps() });
		expect(getByTestId('cc-interlock-tab-pending').getAttribute('aria-selected')).toBe('true');

		rerender(baseProps({ pendingInterlocks: [], allMonthInterlocks: [RESOLVED] }));

		expect(getByTestId('cc-interlock-tab-pending').getAttribute('aria-selected')).toBe('true');
	});

	// Two pending interlocks: the user expands one, then a sibling gets resolved elsewhere and
	// the parent reloads. The list length changes, so the effect re-runs — but the still-open
	// convert panel must survive.
	it('preserves an open convert panel across a pendingInterlocks update', async () => {
		const two = [interlock(), interlock({ id: 'il-2', accountId: 'acct-amex', accountName: 'Amex' })];
		const { getByTestId, queryByTestId, rerender } = render(
			CCInterlockModal,
			{ props: baseProps({ pendingInterlocks: two, allMonthInterlocks: two }) }
		);

		await fireEvent.click(buttonWithText(getByTestId('cc-interlock-item-il-1'), 'Convert to Debt'));
		expect(getByTestId('cc-interlock-convert-panel')).toBeTruthy();

		rerender(
			baseProps({ pendingInterlocks: [two[0]], allMonthInterlocks: [two[0], RESOLVED] })
		);

		expect(getByTestId('cc-interlock-convert-panel')).toBeTruthy();
		// The resolved sibling is gone, proving the list actually changed.
		expect(queryByTestId('cc-interlock-item-il-2')).toBeNull();
	});

	it('preserves a visible error message across a pendingInterlocks update', async () => {
		resolveMock.mockRejectedValue(new Error('interlock already resolved'));
		const { getByTestId, rerender } = render(CCInterlockModal, { props: baseProps() });

		await fireEvent.click(buttonWithText(getByTestId('cc-interlock-item-il-1'), 'Keep Deduction'));
		expect(getByTestId('cc-interlock-error').textContent).toContain('interlock already resolved');

		rerender(baseProps({ pendingInterlocks: [interlock()], allMonthInterlocks: [interlock()] }));

		expect(getByTestId('cc-interlock-error').textContent).toContain('interlock already resolved');
	});

	it('re-initializes state when the modal is closed and reopened', async () => {
		const { getByTestId, rerender } = render(CCInterlockModal, { props: baseProps() });

		rerender(baseProps({ isOpen: false }));
		expect(getByTestId('cc-interlock-tab-pending').getAttribute('aria-selected')).toBe('true');

		// While closed the pending list empties; reopening must follow the new data.
		rerender(baseProps({ isOpen: true, pendingInterlocks: [], allMonthInterlocks: [RESOLVED] }));

		expect(getByTestId('cc-interlock-tab-resolved').getAttribute('aria-selected')).toBe('true');
	});
});

describe('CCInterlockModal payoff category linking', () => {
	async function convertWithNewCategory(categories: CategoryBudget[] = []) {
		const { getByTestId } = render(CCInterlockModal, { props: baseProps({ categories }) });
		const panel = await expandConvert(getByTestId);

		// The payoff-category select only renders once the owner opts into the mode switch.
		const checkbox = panel.querySelector('input[type="checkbox"]') as HTMLInputElement;
		await fireEvent.click(checkbox);
		return { getByTestId, panel };
	}

	it('links the card to the id createCategory returned, not a name match', async () => {
		createCategoryMock.mockResolvedValue('cat-returned');
		updateAccountMock.mockResolvedValue(undefined);

		const { getByTestId, panel } = await convertWithNewCategory();
		const select = panel.querySelector('select') as HTMLSelectElement;
		select.value = '__new__';
		await fireEvent.change(select);

		await fireEvent.click(buttonWithText(panel, 'Confirm Convert to Debt'));

		expect(createCategoryMock).toHaveBeenCalledTimes(1);
		expect(updateAccountMock).toHaveBeenCalledWith('acct-visa', {
			cardMode: 'DEBT_PAYDOWN',
			debtPayoffCategoryId: 'cat-returned'
		});
	});

	it('sends camelCase account payload fields the API client actually maps', async () => {
		createCategoryMock.mockResolvedValue('cat-returned');
		updateAccountMock.mockResolvedValue(undefined);

		const { panel } = await convertWithNewCategory();
		const select = panel.querySelector('select') as HTMLSelectElement;
		select.value = '__new__';
		await fireEvent.change(select);
		await fireEvent.click(buttonWithText(panel, 'Confirm Convert to Debt'));

		const payload = updateAccountMock.mock.calls[0][1] as Record<string, unknown>;
		// updateAccount() is an allowlist mapper: unknown keys are silently dropped from the
		// request body, so snake_case here would leave the card in PAY_IN_FULL with no error.
		expect(payload).not.toHaveProperty('card_mode');
		expect(payload).not.toHaveProperty('debt_payoff_category_id');
		expect(payload.cardMode).toBe('DEBT_PAYDOWN');
	});

	it('does not re-create the category when the account switch is retried', async () => {
		createCategoryMock.mockResolvedValue('cat-returned');
		updateAccountMock.mockRejectedValue(new Error('accounts unavailable'));

		const { getByTestId, panel } = await convertWithNewCategory();
		const select = panel.querySelector('select') as HTMLSelectElement;
		select.value = '__new__';
		await fireEvent.change(select);
		await fireEvent.click(buttonWithText(panel, 'Confirm Convert to Debt'));

		await waitFor(() => expect(getByTestId('cc-interlock-partial-error')).toBeTruthy());
		expect(createCategoryMock).toHaveBeenCalledTimes(1);

		const banner = getByTestId('cc-interlock-partial-error');
		await fireEvent.click(buttonWithText(banner, 'Retry Switch'));

		// The category id survived the failure, so a retry must not create a second one.
		expect(createCategoryMock).toHaveBeenCalledTimes(1);
		await waitFor(() => expect(updateAccountMock).toHaveBeenCalledTimes(2));
		expect(updateAccountMock.mock.calls[1][1]).toMatchObject({
			debtPayoffCategoryId: 'cat-returned'
		});
	});

	it('links an existing category without creating one', async () => {
		updateAccountMock.mockResolvedValue(undefined);
		const categories = [{ id: 'cat-existing', name: 'Debt Payoff' }] as CategoryBudget[];

		const { panel } = await convertWithNewCategory(categories);
		await fireEvent.click(buttonWithText(panel, 'Confirm Convert to Debt'));

		expect(createCategoryMock).not.toHaveBeenCalled();
		expect(updateAccountMock).toHaveBeenCalledWith('acct-visa', {
			cardMode: 'DEBT_PAYDOWN',
			debtPayoffCategoryId: 'cat-existing'
		});
	});

	it('surfaces a createCategory failure without linking a wrong category', async () => {
		createCategoryMock.mockRejectedValue(new Error('month_is_closed'));
		updateAccountMock.mockResolvedValue(undefined);

		const { getByTestId, panel } = await convertWithNewCategory();
		const select = panel.querySelector('select') as HTMLSelectElement;
		select.value = '__new__';
		await fireEvent.change(select);
		await fireEvent.click(buttonWithText(panel, 'Confirm Convert to Debt'));

		// No category was created, so nothing may be linked to the card.
		expect(updateAccountMock).not.toHaveBeenCalled();
		expect(getByTestId('cc-interlock-partial-error').textContent).toContain('month_is_closed');
	});
});
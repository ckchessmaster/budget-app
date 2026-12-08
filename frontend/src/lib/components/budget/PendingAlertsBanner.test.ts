import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import PendingAlertsBanner from './PendingAlertsBanner.svelte';
import type { PendingAlertItem } from '$lib/types/transaction';

const { fetchPendingAlertsMock, dismissPendingAlertsMock } = vi.hoisted(() => ({
	fetchPendingAlertsMock: vi.fn(),
	dismissPendingAlertsMock: vi.fn()
}));

vi.mock('$lib/api/transactions', () => ({
	fetchPendingAlerts: fetchPendingAlertsMock,
	dismissPendingAlerts: dismissPendingAlertsMock
}));

function makeAlert(overrides: Partial<PendingAlertItem> = {}): PendingAlertItem {
	return {
		id: 'alert-1',
		accountId: 'acct-1',
		accountName: 'Main Checking',
		transactionId: 'tx-1',
		provider: 'SIMPLEFIN',
		kind: 'DROPPED',
		merchantName: 'Carters, Inc.',
		amount: -19.98,
		transactionDate: '2026-12-05',
		createdAt: '2026-12-07T00:00:00Z',
		notifiedAt: null,
		...overrides
	};
}

describe('PendingAlertsBanner', () => {
	beforeEach(() => {
		fetchPendingAlertsMock.mockReset();
		dismissPendingAlertsMock.mockReset();
	});

	it('renders nothing when there are no active alerts', async () => {
		fetchPendingAlertsMock.mockResolvedValue([]);
		const { queryByTestId } = render(PendingAlertsBanner);
		await waitFor(() => expect(fetchPendingAlertsMock).toHaveBeenCalled());
		expect(queryByTestId('pending-alerts-banner')).toBeNull();
	});

	it('summarizes dropped alerts and fires onReviewDropped from the CTA', async () => {
		fetchPendingAlertsMock.mockResolvedValue([makeAlert({})]);
		const onReviewDropped = vi.fn();
		const { getByTestId } = render(PendingAlertsBanner, { props: { onReviewDropped } });

		await waitFor(() => expect(getByTestId('pending-alerts-banner')).toBeTruthy());
		expect(getByTestId('pending-alerts-dropped-summary').textContent).toContain(
			'1 dropped pending transaction is no longer reported'
		);
		// A dropped-only banner offers no pruned detail list.
		expect(getByTestId('pending-alerts-review-btn')).toBeTruthy();

		await fireEvent.click(getByTestId('pending-alerts-review-btn'));
		expect(onReviewDropped).toHaveBeenCalledTimes(1);
	});

	it('lists pruned alerts behind a details toggle and dismisses a single alert', async () => {
		fetchPendingAlertsMock.mockResolvedValue([
			makeAlert({ id: 'pruned-1', kind: 'PRUNED', merchantName: 'Corner Cafe', amount: -12.5 })
		]);
		dismissPendingAlertsMock.mockResolvedValue(1);
		const { getByTestId, getByText, queryByTestId } = render(PendingAlertsBanner);

		await waitFor(() => expect(getByTestId('pending-alerts-banner')).toBeTruthy());
		expect(getByTestId('pending-alerts-pruned-summary').textContent).toContain(
			'1 unmerged pending transaction was automatically removed'
		);

		// Details are collapsed until the toggle is used.
		expect(queryByTestId('pending-alerts-pruned-list')).toBeNull();
		await fireEvent.click(getByTestId('pending-alerts-pruned-toggle'));
		expect(getByTestId('pending-alerts-pruned-list')).toBeTruthy();
		expect(getByText('Corner Cafe')).toBeTruthy();

		await fireEvent.click(getByTestId('pending-alerts-dismiss-pruned-1'));
		await waitFor(() => expect(dismissPendingAlertsMock).toHaveBeenCalledWith({ id: 'pruned-1' }));
		// The dismissed alert was the only one, so the banner leaves entirely.
		await waitFor(() => expect(queryByTestId('pending-alerts-banner')).toBeNull());
	});

	it('dismisses every active alert via Dismiss all', async () => {
		fetchPendingAlertsMock.mockResolvedValue([
			makeAlert({ id: 'dropped-1' }),
			makeAlert({ id: 'pruned-1', kind: 'PRUNED' })
		]);
		dismissPendingAlertsMock.mockResolvedValue(2);
		const { getByTestId, queryByTestId } = render(PendingAlertsBanner);

		await waitFor(() => expect(getByTestId('pending-alerts-banner')).toBeTruthy());
		await fireEvent.click(getByTestId('pending-alerts-dismiss-all'));
		await waitFor(() =>
			expect(dismissPendingAlertsMock).toHaveBeenCalledWith({ dismissAll: true })
		);
		await waitFor(() => expect(queryByTestId('pending-alerts-banner')).toBeNull());
	});

	it('keeps the banner visible when a dismiss call fails', async () => {
		fetchPendingAlertsMock.mockResolvedValue([makeAlert({ kind: 'PRUNED', id: 'pruned-1' })]);
		dismissPendingAlertsMock.mockRejectedValue(new Error('network down'));
		const { getByTestId, getByText } = render(PendingAlertsBanner);

		await waitFor(() => expect(getByTestId('pending-alerts-banner')).toBeTruthy());
		await fireEvent.click(getByTestId('pending-alerts-pruned-toggle'));
		await fireEvent.click(getByTestId('pending-alerts-dismiss-pruned-1'));

		await waitFor(() => expect(getByTestId('pending-alerts-error')).toBeTruthy());
		expect(getByText('network down')).toBeTruthy();
		expect(getByTestId('pending-alerts-banner')).toBeTruthy();
	});
});
import { fireEvent, render } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import NetWorthTrajectoryChart from './NetWorthTrajectoryChart.svelte';
import type { NetWorthTrajectoryPoint } from '$lib/types/insights';

const multiPoints: NetWorthTrajectoryPoint[] = [
	{
		month: '2026-10-01',
		label: "Oct '26",
		cashTotal: 10000,
		investmentTotal: 60000,
		manualAssetsTotal: 444500,
		totalAssets: 514500,
		totalDebt: 290000,
		netWorth: 224500,
		isLive: false
	},
	{
		month: '2026-11-01',
		label: "Nov '26",
		cashTotal: 11500,
		investmentTotal: 65000,
		manualAssetsTotal: 444500,
		totalAssets: 521000,
		totalDebt: 287000,
		netWorth: 234000,
		isLive: false
	},
	{
		month: '2026-12-01',
		label: 'Current',
		cashTotal: 12750,
		investmentTotal: 68500,
		manualAssetsTotal: 444500,
		totalAssets: 525750,
		totalDebt: 285745.2,
		netWorth: 240004.8,
		isLive: true
	}
];

describe('NetWorthTrajectoryChart', () => {
	it('renders multi-month trajectory, defaults readout to live Current point, and updates on point focus', async () => {
		const { getByTestId, queryByTestId } = render(NetWorthTrajectoryChart, {
			props: {
				points: multiPoints,
				presetLabel: '3M'
			}
		});

		expect(queryByTestId('trajectory-single-point-note')).toBeNull();
		expect(getByTestId('trajectory-active-label').textContent?.trim()).toBe('Current');
		expect(getByTestId('trajectory-active-net-worth').textContent?.trim()).toBe('$240,004.80');
		expect(getByTestId('trajectory-active-assets').textContent?.trim()).toBe('$525,750.00');
		expect(getByTestId('trajectory-active-debt').textContent?.trim()).toBe('$285,745.20');

		await fireEvent.focus(getByTestId('trajectory-point-0'));
		expect(getByTestId('trajectory-active-label').textContent?.trim()).toBe("Oct '26");
		expect(getByTestId('trajectory-active-net-worth').textContent?.trim()).toBe('$224,500.00');
	});

	it('renders single-point note when only live current snapshot exists', () => {
		const { getByTestId } = render(NetWorthTrajectoryChart, {
			props: {
				points: [multiPoints[2]],
				presetLabel: 'YTD'
			}
		});

		expect(getByTestId('trajectory-single-point-note').textContent).toContain(
			'Automated monthly snapshots'
		);
	});
});

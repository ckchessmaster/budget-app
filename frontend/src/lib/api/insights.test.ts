import { afterEach, describe, expect, it, vi } from 'vitest';
import { fetchInsightsPulse, updateEssentialCategories } from './insights';
import { registerActiveWorkspaceProvider } from './headers';

const { getValidTokenMock, getAppConfigMock } = vi.hoisted(() => ({
	getValidTokenMock: vi.fn().mockResolvedValue('test-jwt-token'),
	getAppConfigMock: vi.fn().mockReturnValue({ apiBaseUrl: 'http://localhost:8080' })
}));

vi.mock('$lib/stores/auth.svelte', () => ({ auth: { getValidToken: getValidTokenMock } }));
vi.mock('$lib/config', () => ({ getAppConfig: getAppConfigMock }));

function json(status: number, body: unknown): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

describe('insights API client', () => {
	const originalFetch = globalThis.fetch;

	afterEach(() => {
		globalThis.fetch = originalFetch;
		registerActiveWorkspaceProvider(() => '');
	});

	it('fetchInsightsPulse maps snake_case response and sends auth + workspace headers', async () => {
		registerActiveWorkspaceProvider(() => 'ws-42');
		const fetchMock = vi.fn<typeof fetch>(async () =>
			json(200, {
				timeframe: { preset: '3M', start_date: '2026-10-01', end_date: '2026-12-15' },
				as_of_date: '2026-12-15',
				account_count: 5,
				net_worth: {
					total_net_worth: '11000.00',
					total_assets: '17000.00',
					total_debt: '6000.00',
					mom_available: true,
					mom_change_amount: '3400.00',
					mom_change_pct: '44.7',
					prior_month_net_worth: '7600.00',
					prior_snapshot_month: '2026-11-01'
				},
				liquid_assets: {
					total: '17000.00',
					liquid_cash: '7000.00',
					investments: '10000.00',
					account_count: 3
				},
				total_debt: {
					total: '6000.00',
					credit_card_debt: '1000.00',
					loan_debt: '5000.00',
					debt_account_count: 2
				},
				savings_rate: {
					available: true,
					rate_pct: '28.0',
					total_saved: '1400.00',
					net_sinking_fund_additions: '500.00',
					investment_contributions: '400.00',
					debt_principal_paid: '500.00',
					total_net_income: '5000.00'
				},
				emergency_runway: {
					status: 'READY',
					runway_months: '3.5',
					emergency_fund_balance: '500.00',
					unallocated_liquid_cash: '6500.00',
					total_runway_cash: '7000.00',
					bare_bones_monthly_burn: '2000.00',
					essential_category_count: 2
				},
				essential_categories: [
					{
						id: 'cat-1',
						name: 'Rent',
						group_name: 'Essentials',
						monthly_budget: '1500.00',
						is_essential: true
					}
				]
			})
		);
		globalThis.fetch = fetchMock;

		const pulse = await fetchInsightsPulse({ preset: '3M' });
		expect(pulse.timeframe).toEqual({ preset: '3M', startDate: '2026-10-01', endDate: '2026-12-15' });
		expect(pulse.netWorth.totalNetWorth).toBe(11000);
		expect(pulse.netWorth.momChangePct).toBe(44.7);
		expect(pulse.savingsRate.ratePct).toBe(28);
		expect(pulse.emergencyRunway.runwayMonths).toBe(3.5);
		expect(pulse.essentialCategories[0]).toEqual({
			id: 'cat-1',
			name: 'Rent',
			groupName: 'Essentials',
			monthlyBudget: 1500,
			isEssential: true
		});

		const [url, init] = fetchMock.mock.calls[0];
		expect(url).toBe('http://localhost:8080/api/v1/insights/pulse?preset=3M');
		expect(init?.headers).toMatchObject({
			Authorization: 'Bearer test-jwt-token',
			'X-Workspace-ID': 'ws-42'
		});
	});

	it('fetchInsightsPulse passes start_date and end_date for CUSTOM preset', async () => {
		const fetchMock = vi.fn<typeof fetch>(async () => json(200, {}));
		globalThis.fetch = fetchMock;

		await fetchInsightsPulse({ preset: 'CUSTOM', startDate: '2026-01-10', endDate: '2026-06-30' });
		const [url] = fetchMock.mock.calls[0];
		expect(url).toBe(
			'http://localhost:8080/api/v1/insights/pulse?preset=CUSTOM&start_date=2026-01-10&end_date=2026-06-30'
		);
	});

	it('updateEssentialCategories sends PUT and maps returned categories', async () => {
		registerActiveWorkspaceProvider(() => 'ws-42');
		const fetchMock = vi.fn<typeof fetch>(async () =>
			json(200, {
				essential_categories: [
					{
						id: 'cat-1',
						name: 'Rent',
						group_name: 'Essentials',
						monthly_budget: '1600.00',
						is_essential: true
					}
				]
			})
		);
		globalThis.fetch = fetchMock;

		const updated = await updateEssentialCategories(['cat-1']);
		expect(updated).toHaveLength(1);
		expect(updated[0].monthlyBudget).toBe(1600);

		const [url, init] = fetchMock.mock.calls[0];
		expect(url).toBe('http://localhost:8080/api/v1/insights/essentials');
		expect(init?.method).toBe('PUT');
		expect(init?.body).toBe(JSON.stringify({ essential_category_ids: ['cat-1'] }));
	});
});

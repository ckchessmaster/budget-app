import { afterEach, describe, expect, it, vi } from 'vitest';
import {
	createManualBalanceItem,
	deleteManualBalanceItem,
	fetchBalanceSheet,
	fetchDriftAndMerchants,
	fetchInsightsPulse,
	updateEssentialCategories,
	updateManualBalanceItem
} from './insights';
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
						is_essential: true,
						rollover_mode: 'SWEEP',
						exclude_from_runway: false
					},
					{
						id: 'cat-2',
						name: 'Taxes',
						group_name: 'Sinking Funds',
						monthly_budget: '300.00',
						is_essential: false,
						rollover_mode: 'ROLLOVER_BALANCE',
						exclude_from_runway: true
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
			isEssential: true,
			rolloverMode: 'SWEEP',
			excludeFromRunway: false
		});
		expect(pulse.essentialCategories[1]).toEqual({
			id: 'cat-2',
			name: 'Taxes',
			groupName: 'Sinking Funds',
			monthlyBudget: 300,
			isEssential: false,
			rolloverMode: 'ROLLOVER_BALANCE',
			excludeFromRunway: true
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

	it('updateEssentialCategories sends excluded_runway_category_ids when supplied', async () => {
		registerActiveWorkspaceProvider(() => 'ws-42');
		const fetchMock = vi.fn<typeof fetch>(async () => json(200, { essential_categories: [] }));
		globalThis.fetch = fetchMock;

		await updateEssentialCategories(['cat-1'], ['cat-2']);
		const [, init] = fetchMock.mock.calls[0];
		expect(init?.body).toBe(
			JSON.stringify({ essential_category_ids: ['cat-1'], excluded_runway_category_ids: ['cat-2'] })
		);

		await updateEssentialCategories(['cat-1'], []);
		const [, clearInit] = fetchMock.mock.calls[1];
		expect(clearInit?.body).toBe(
			JSON.stringify({ essential_category_ids: ['cat-1'], excluded_runway_category_ids: [] })
		);
	});

	it('fetchBalanceSheet maps summary, paired manual assets, unified debt, and trajectory', async () => {
		registerActiveWorkspaceProvider(() => 'ws-42');
		const fetchMock = vi.fn<typeof fetch>(async () =>
			json(200, {
				as_of_date: '2026-12-15',
				timeframe: { preset: '6M', start_date: '2026-07-01', end_date: '2026-12-15' },
				summary: {
					cash_total: '12750.00',
					investment_total: '68500.00',
					manual_assets_total: '444500.00',
					illiquid_assets_total: '444500.00',
					credit_card_debt_total: '3045.20',
					loan_debt_total: '279200.00',
					linked_loan_debt_total: '279200.00',
					manual_liabilities_total: '3500.00',
					total_assets: '525750.00',
					total_debt: '285745.20',
					total_net_worth: '240004.80'
				},
				cash_accounts: [],
				investment_accounts: [
					{
						id: 'inv-1',
						name: 'Demo 401(k)',
						type: 'investment',
						current_balance: '68500.00',
						sync_provider: 'simplefin',
						is_on_budget: false
					}
				],
				manual_assets: [
					{
						id: 'ma-1',
						name: 'Primary Home',
						category: 'REAL_ESTATE',
						current_value: '420000.00',
						linked_loan: {
							account_id: 'loan-1',
							account_name: 'Demo Mortgage',
							sync_provider: 'simplefin',
							loan_balance: '265000.00'
						},
						net_equity: '155000.00',
						last_valued_at: '2026-11-27T00:00:00Z',
						days_since_valued: 18,
						is_stale: false,
						updated_at: '2026-11-27T00:00:00Z'
					}
				],
				credit_cards: [],
				loans: [
					{
						id: 'loan-1',
						name: 'Demo Mortgage',
						type: 'loan',
						balance: '-265000.00',
						debt_amount: '265000.00',
						sync_provider: 'simplefin',
						is_on_budget: false,
						apr_percentage: '5.85',
						linked_asset_id: 'ma-1',
						linked_asset_name: 'Primary Home'
					}
				],
				manual_liabilities: [],
				available_loans: [
					{
						account_id: 'loan-1',
						name: 'Demo Mortgage',
						debt_amount: '265000.00',
						sync_provider: 'simplefin',
						linked_item_id: 'ma-1',
						linked_item_name: 'Primary Home'
					}
				],
				trajectory: [
					{
						month: '2026-12-01',
						label: 'Current',
						cash_total: '12750.00',
						investment_total: '68500.00',
						manual_assets_total: '444500.00',
						total_assets: '525750.00',
						total_debt: '285745.20',
						net_worth: '240004.80',
						is_live: true
					}
				]
			})
		);
		globalThis.fetch = fetchMock;

		const bs = await fetchBalanceSheet({ preset: '6M' });
		expect(bs.summary.totalNetWorth).toBe(240004.8);
		expect(bs.manualAssets[0].netEquity).toBe(155000);
		expect(bs.manualAssets[0].linkedLoan?.accountName).toBe('Demo Mortgage');
		expect(bs.loans[0].linkedAssetName).toBe('Primary Home');
		expect(bs.trajectory[0].isLive).toBe(true);
		expect(fetchMock.mock.calls[0][0]).toBe(
			'http://localhost:8080/api/v1/insights/balance-sheet?preset=6M'
		);
	});

	it('manual item CRUD helpers send POST, PATCH, and DELETE payloads cleanly', async () => {
		registerActiveWorkspaceProvider(() => 'ws-42');
		const fetchMock = vi.fn<typeof fetch>(async (_url, init) => {
			if (init?.method === 'DELETE') {
				return new Response(null, { status: 204 });
			}
			return json(200, {
				id: 'item-1',
				workspace_id: 'ws-42',
				name: 'Primary Home',
				category: 'REAL_ESTATE',
				current_value: '425000.00',
				linked_loan_account_id: 'loan-1',
				last_valued_at: '2026-12-15T00:00:00Z',
				created_at: '2026-12-15T00:00:00Z',
				updated_at: '2026-12-15T00:00:00Z'
			});
		});
		globalThis.fetch = fetchMock;

		const created = await createManualBalanceItem({
			name: 'Primary Home',
			category: 'REAL_ESTATE',
			currentValue: 425000,
			linkedLoanAccountId: 'loan-1'
		});
		expect(created.currentValue).toBe(425000);
		expect(fetchMock.mock.calls[0][1]?.method).toBe('POST');

		await updateManualBalanceItem('item-1', {
			currentValue: 430000,
			confirmValuation: true,
			clearLinkedLoan: true
		});
		expect(fetchMock.mock.calls[1][1]?.method).toBe('PATCH');
		expect(JSON.parse(String(fetchMock.mock.calls[1][1]?.body))).toEqual({
			current_value: '430000.00',
			clear_linked_loan: true,
			confirm_valuation: true
		});

		await deleteManualBalanceItem('item-1');
		expect(fetchMock.mock.calls[2][1]?.method).toBe('DELETE');
	});

	it('fetchDriftAndMerchants maps snake_case response and passes preset + merchant_limit', async () => {
		registerActiveWorkspaceProvider(() => 'ws-42');
		const fetchMock = vi.fn<typeof fetch>(async () =>
			json(200, {
				as_of_date: '2026-12-15',
				timeframe: { preset: '6M', start_date: '2026-07-01', end_date: '2026-12-15' },
				plan_drift: {
					month_count: 6,
					chronic_count: 1,
					donor_count: 1,
					total_reallocated: '600.00',
					callouts: [
						{
							category_id: 'cat-1',
							category_name: 'Groceries',
							group_name: 'Everyday',
							exceeded_months: 5,
							budgeted_months: 6,
							exceeded_pct: '83.3',
							avg_monthly_overage: '240.00',
							net_drift_delta: '600.00'
						}
					],
					categories: [
						{
							category_id: 'cat-1',
							category_name: 'Groceries',
							group_name: 'Everyday',
							original_planned: '3000.00',
							reallocations_in: '600.00',
							reallocations_out: '0.00',
							net_drift_delta: '600.00',
							effective_target: '3600.00',
							actual_spent: '3550.00',
							budgeted_months: 6,
							exceeded_months: 5,
							exceeded_pct: '83.3',
							avg_monthly_overage: '240.00',
							is_chronic_drift: true,
							is_donor: false
						}
					]
				},
				merchant_spend: {
					total_merchant_count: 1,
					total_spend: '120.00',
					split_purchase_count: 1,
					merchants: [
						{
							merchant_key: 'target',
							merchant_name: 'Target',
							total_spend: '120.00',
							transaction_count: 1,
							avg_transaction_amount: '120.00',
							split_transaction_count: 1,
							receipt_split_count: 1,
							is_expandable: true,
							category_breakdown: [
								{
									category_id: 'cat-1',
									category_name: 'Groceries',
									group_name: 'Everyday',
									amount: '80.00',
									share_pct: '66.7'
								}
							]
						}
					]
				}
			})
		);
		globalThis.fetch = fetchMock;

		const dm = await fetchDriftAndMerchants({ preset: '6M', merchantLimit: 25 });
		expect(dm.planDrift.monthCount).toBe(6);
		expect(dm.planDrift.callouts[0].avgMonthlyOverage).toBe(240);
		expect(dm.planDrift.categories[0].originalPlanned).toBe(3000);
		expect(dm.merchantSpend.merchants[0].isExpandable).toBe(true);
		expect(dm.merchantSpend.merchants[0].categoryBreakdown[0].sharePct).toBe(66.7);
		expect(fetchMock.mock.calls[0][0]).toBe(
			'http://localhost:8080/api/v1/insights/drift-and-merchants?preset=6M&merchant_limit=25'
		);
	});
});

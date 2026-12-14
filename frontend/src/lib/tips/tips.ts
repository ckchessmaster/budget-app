export type TipPlacement = 'top' | 'bottom' | 'left' | 'right';

export type TipRoute = '/budget' | '/accounts' | '/rules' | '/receipts' | '/settings';

export interface TipDefinition {
	id: string;
	route: TipRoute;
	anchor: string;
	placement: TipPlacement;
	title: string;
	body: string;
	demoOnly?: boolean;
}

/**
 * Ordered catalog of onboarding coach-mark tips.
 * Existing `id` values are immutable once shipped because they are persisted
 * per-user in `user_preferences.dismissed_tips` and `localStorage`.
 */
export const TIPS: readonly TipDefinition[] = [
	// /budget
	{
		id: 'budget.summary',
		route: '/budget',
		anchor: 'budget-summary',
		placement: 'bottom',
		title: 'Ready to Assign',
		body: 'Your zero-based budget starts here. Assign incoming cash to categories until Ready to Assign reaches $0.00.'
	},
	{
		id: 'budget.income',
		route: '/budget',
		anchor: 'budget-income',
		placement: 'bottom',
		title: 'Monthly Income',
		body: 'Track expected and received income for the month. Logging income increases your Ready to Assign pool.'
	},
	{
		id: 'budget.categories',
		route: '/budget',
		anchor: 'budget-categories',
		placement: 'right',
		title: 'Category Groups & Budgets',
		body: 'Plan spending per category, monitor progress bars, and move funds between categories whenever priorities shift.'
	},
	{
		id: 'budget.transactions',
		route: '/budget',
		anchor: 'budget-transactions',
		placement: 'left',
		title: 'Transactions & To-Review',
		body: 'Review imported bank activity, categorize transactions, or log manual entries in real time.'
	},
	{
		id: 'budget.sync',
		route: '/budget',
		anchor: 'budget-sync',
		placement: 'bottom',
		title: 'Bank Sync',
		body: 'Pull fresh balances and transactions from your connected bank feeds at any time.'
	},
	{
		id: 'budget.demo-simulator',
		route: '/budget',
		anchor: 'budget-demo-simulator',
		placement: 'bottom',
		title: 'Demo Simulator',
		body: 'You are in Demo Mode! Open the Simulator to stage bank transactions, settle pending charges, or test sync faults.',
		demoOnly: true
	},

	// /accounts
	{
		id: 'accounts.connect',
		route: '/accounts',
		anchor: 'accounts-connect',
		placement: 'bottom',
		title: 'Connect a Bank',
		body: 'Link checking, savings, or credit accounts via SimpleFIN, Plaid, or Stripe to sync balances and transactions automatically.'
	},
	{
		id: 'accounts.add-manual',
		route: '/accounts',
		anchor: 'accounts-add-manual',
		placement: 'bottom',
		title: 'Add Manual Account',
		body: 'Prefer manual tracking or cash envelopes? Add an account without linking a bank feed.'
	},
	{
		id: 'accounts.list',
		route: '/accounts',
		anchor: 'accounts-list',
		placement: 'top',
		title: 'Cash, Credit & Tracking',
		body: 'On-budget accounts feed your Ready to Assign pool, while tracking accounts monitor investments or loans separately.'
	},

	// /rules
	{
		id: 'rules.create',
		route: '/rules',
		anchor: 'rules-create',
		placement: 'bottom',
		title: 'Create Categorization Rules',
		body: 'Automatically assign categories to matching merchants or descriptions whenever bank transactions sync.'
	},
	{
		id: 'rules.list',
		route: '/rules',
		anchor: 'rules-list',
		placement: 'top',
		title: 'Rule Priority & Matching',
		body: 'Rules evaluate in priority order. Reorder, toggle, or clean up rules with missing categories here.'
	},
	{
		id: 'rules.apply',
		route: '/rules',
		anchor: 'rules-apply',
		placement: 'bottom',
		title: 'Apply Rules Now',
		body: 'Run your active rules across uncategorized transactions in one click.'
	},

	// /receipts
	{
		id: 'receipts.upload',
		route: '/receipts',
		anchor: 'receipts-upload',
		placement: 'bottom',
		title: 'Upload Receipts',
		body: 'Drop in a PDF or image receipt, or forward emails to your workspace alias to auto-match against transactions.'
	},
	{
		id: 'receipts.tabs',
		route: '/receipts',
		anchor: 'receipts-tabs',
		placement: 'bottom',
		title: 'Receipt Queue',
		body: 'Switch between Needs Review, Pending, Orphaned, and All receipts to stay on top of itemized splits.'
	},
	{
		id: 'receipts.list',
		route: '/receipts',
		anchor: 'receipts-list',
		placement: 'top',
		title: 'Match & Review',
		body: 'Inspect parsed line items, confirm suggested transaction matches, or split a receipt across multiple categories.'
	},

	// /settings
	{
		id: 'settings.workspace',
		route: '/settings',
		anchor: 'settings-workspace',
		placement: 'bottom',
		title: 'Workspace & Household',
		body: 'Rename your budget workspace, invite household members, and manage access permissions.'
	},
	{
		id: 'settings.demo',
		route: '/settings',
		anchor: 'settings-demo',
		placement: 'bottom',
		title: 'Demo Sandbox',
		body: 'Toggle Demo Mode on anytime to explore with sample accounts and simulated bank feeds without touching real data.'
	},
	{
		id: 'settings.receipts',
		route: '/settings',
		anchor: 'settings-receipts',
		placement: 'top',
		title: 'Inbound Receipt Email',
		body: 'Copy your workspace receipt alias to forward digital receipts directly into your review queue.'
	},
	{
		id: 'settings.tips',
		route: '/settings',
		anchor: 'settings-tips-reset',
		placement: 'top',
		title: 'Onboarding Tips',
		body: 'Re-enable or reset your walkthrough tips here whenever you want a guided refresher.'
	}
];

export function normalizeTipRoute(pathname: string): TipRoute | null {
	if (pathname === '/' || pathname === '/budget' || pathname.startsWith('/budget/')) {
		return '/budget';
	}
	if (pathname === '/accounts' || pathname.startsWith('/accounts/')) {
		return '/accounts';
	}
	if (pathname === '/rules' || pathname.startsWith('/rules/')) {
		return '/rules';
	}
	if (pathname === '/receipts' || pathname.startsWith('/receipts/')) {
		return '/receipts';
	}
	if (pathname === '/settings' || pathname.startsWith('/settings/')) {
		return '/settings';
	}
	return null;
}

export function getTipsForRoute(pathname: string, isDemo: boolean): TipDefinition[] {
	const route = normalizeTipRoute(pathname);
	if (!route) return [];
	return TIPS.filter((tip) => tip.route === route && (!tip.demoOnly || isDemo));
}

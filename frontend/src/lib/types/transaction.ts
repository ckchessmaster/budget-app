export type TransactionOrigin = 'BANK_FEED' | 'MANUAL_OFFLINE' | 'RECURRING';
export type TransactionStatus = 'PENDING' | 'POSTED';

// Status filter pills in the transactions panel. 'dropped' surfaces pending transactions the
// bank no longer reports (pending_dropped = TRUE) rather than a settlement state.
export type TransactionStatusFilter = 'all' | 'pending' | 'posted' | 'dropped';

export type PendingAlertKind = 'DROPPED' | 'PRUNED';
export type PendingAlertProvider = 'SIMPLEFIN' | 'PLAID';

// An undismissed pending_unmerged_alerts row: a pending transaction that was dropped by the
// bank (DROPPED, kept for review) or automatically removed without merging (PRUNED).
export interface PendingAlertItem {
	id: string;
	accountId: string | null;
	accountName: string | null;
	transactionId: string | null;
	provider: PendingAlertProvider;
	kind: PendingAlertKind;
	merchantName: string;
	amount: number;
	transactionDate: string;
	createdAt: string;
	notifiedAt?: string | null;
}

export interface TransactionSplit {
	id: string;
	amount: number;
	categoryId: string | null;
	plannedIncomeId?: string | null;
	userNotes: string | null;
}

export interface ReplaceSplitsPayload {
	splits: Array<{
		amount: number;
		categoryId?: string | null;
		plannedIncomeId?: string | null;
		userNotes?: string;
	}>;
	categoryId?: string | null;
	plannedIncomeId?: string | null;
}

export interface TransactionItemModel {
	id: string;
	accountId: string;
	accountName?: string;
	origin: TransactionOrigin;
	status: TransactionStatus;
	amount: number;
	merchantRaw: string;
	merchantClean?: string | null;
	categoryId: string | null;
	categoryName?: string | null;
	plannedIncomeId?: string | null;
	transactionDate: string;
	budgetMonth?: string | null;
	userNotes?: string | null;
	isCleared: boolean;
	isTransfer?: boolean;
	transferLinkedTransactionId?: string | null;
	isSyntheticTransfer?: boolean;
	categorizedBy?: 'MANUAL' | 'RULE';
	appliedRuleId?: string | null;
	needsReview?: boolean;
	reviewIgnored?: boolean;
	// isDebtCreditExcluded marks a positive credit on a DEBT_PAYDOWN credit card as a
	// balance-only debt reduction (statement credit, points redemption, or the card-side leg
	// of a bank payment). It is excluded from budget math and To Review.
	isDebtCreditExcluded?: boolean;
	pendingDropped?: boolean;
	pendingMissingSince?: string | null;
	syncStatus?: 'QUEUED' | 'SYNCING' | 'FAILED';
	lastError?: string | null;
	settledDelta?: number | null;
	linkedReceiptIds?: string[];
	splits?: TransactionSplit[];
}

export interface UpdateTransactionPayload {
	categoryId?: string | null;
	clearCategory?: boolean;
	plannedIncomeId?: string | null;
	clearPlannedIncome?: boolean;
	merchantClean?: string;
	userNotes?: string;
	status?: TransactionStatus;
	isCleared?: boolean;
	amount?: number;
	approveReview?: boolean;
	budgetMonth?: string | null;
	clearBudgetMonth?: boolean;
	reviewIgnored?: boolean;
	isDebtCreditExcluded?: boolean;
}

export type AccountType =
	| 'checking'
	| 'savings'
	| 'cash'
	| 'credit_card'
	| 'investment'
	| 'crypto'
	| 'loan';

export interface AccountItem {
	id: string;
	name: string;
	type: AccountType;
	currentBalance: number;
	isOnBudget: boolean;
	cardMode: 'PAY_IN_FULL' | 'DEBT_PAYDOWN';
	aprPercentage: number;
	externalAccountId: string | null;
	simplefinLinkedCount?: number;
	simplefinExternalIds?: string[];
	simplefinOrgKey?: string | null;
	simplefinBalanceOnly?: boolean;
	syncProvider?: 'plaid' | 'stripe' | 'simplefin' | 'manual';
	plaidAccountId?: string | null;
	plaidInstitutionName?: string | null;
	plaidItemStatus?: string | null;
	stripeAccountId?: string | null;
	stripeInstitutionName?: string | null;
	stripeAccountStatus?: string | null;
	initialDebtBaseline: number;
	statementDueDay: number | null;
	debtPayoffCategoryId: string | null;
}

export interface CreateAccountPayload {
	name: string;
	type: AccountType;
	currentBalance: number;
	isOnBudget?: boolean;
	cardMode?: 'PAY_IN_FULL' | 'DEBT_PAYDOWN';
	initialDebtBaseline?: number;
	aprPercentage?: number;
	statementDueDay?: number | null;
	debtPayoffCategoryId?: string | null;
}

export interface UpdateAccountPayload {
	name?: string;
	type?: AccountType;
	currentBalance?: number;
	isOnBudget?: boolean;
	cardMode?: 'PAY_IN_FULL' | 'DEBT_PAYDOWN';
	initialDebtBaseline?: number;
	aprPercentage?: number;
	statementDueDay?: number | null;
	clearStatementDueDay?: boolean;
	debtPayoffCategoryId?: string | null;
	clearDebtPayoffCategory?: boolean;
	unlinkExternal?: boolean;
	simplefinBalanceOnly?: boolean;
	simplefinOrgKey?: string | null;
	clearSimplefinOrgKey?: boolean;
	recordBalanceAdjustment?: boolean;
}

export interface ReservedFundItem {
	categoryId: string;
	name: string;
	balance: number;
}

export interface AccountFundReservation {
	accountId: string;
	reservedTotal: number;
	funds: ReservedFundItem[];
}

export interface SolvencyReport {
	totalLiquidCash: number;
	totalCreditCardDebt: number;
	solvencyBuffer: number;
	isFloatingDebt: boolean;
	floatingDebtAmount: number;
	totalReservedInFunds?: number;
	unreservedCash?: number;
	accountReservations?: AccountFundReservation[];
}

export interface CreateTransactionPayload {
	accountId: string;
	totalAmount: number;
	merchantRaw: string;
	categoryId?: string | null;
	transactionDate: string;
	userNotes?: string;
	splits?: Array<{
		amount: number;
		categoryId: string | null;
		userNotes?: string;
	}>;
}

export type BulkTransactionAction = 'categorize' | 'set_note' | 'approve_review' | 'delete';

export interface BulkTransactionPayload {
	transactionIds: string[];
	action: BulkTransactionAction;
	categoryId?: string | null;
	clearCategory?: boolean;
	userNotes?: string;
}

export interface BulkTransactionResult {
	processed: number;
	skipped: number;
}

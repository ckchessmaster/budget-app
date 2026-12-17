<script lang="ts">
	import type { PlaidItemView } from '$lib/api/plaid';
	import { fetchTransferCandidates } from '$lib/api/transactions';
	import type { OfflineTransaction } from '$lib/offline/db';
	import type { CategoryBudget, PlannedIncome } from '$lib/types/budget';
	import CategorySearchPicker from './CategorySearchPicker.svelte';
	import type {
		ApplySimilarPayload,
		CategorizationSuggestion
	} from '$lib/types/categorization';
	import type {
		AccountItem,
		BulkTransactionPayload,
		BulkTransactionResult,
		TransactionItemModel,
		TransactionStatusFilter,
		UpdateTransactionPayload
	} from '$lib/types/transaction';
	import {
		canApproveReview,
		effectiveBudgetMonth,
		getReviewBadgeKind,
		hasBudgetMonthOverride,
		hasUncategorizedSplit,
		isPendingTransaction,
		isToReviewTransaction,
		mapOfflineQueuedToTransactions
	} from '$lib/utils/transactionReview';

	type TxSubTab = 'to_review' | 'all';

	interface Props {
		currentMonth: string;
		transactions: TransactionItemModel[];
		toReviewTransactions?: TransactionItemModel[];
		queuedTransactions: OfflineTransaction[];
		accounts: AccountItem[];
		categories: CategoryBudget[];
		incomes?: PlannedIncome[];
		suggestionsByTxId?: Record<string, CategorizationSuggestion[]>;
		isOffline: boolean;
		syncing: boolean;
		readOnly?: boolean;
		activeCategoryFilterId: string | null;
		onClearCategoryFilter: () => void;
		// External request to activate a status filter (e.g. the "dropped" deep link from the
		// pending-alerts banner or a Web Push notification). When set, the panel switches to it.
		externalStatusFilter?: TransactionStatusFilter;
		onSelectTransaction?: (txId: string, opts?: { openSplit?: boolean }) => void;
		onCreateTransaction: (payload: {
			accountId: string;
			amount: number;
			merchantRaw: string;
			categoryId: string | null;
			transactionDate: string;
		}) => Promise<void>;
		onCategorizeTransaction: (txId: string, categoryId: string | null) => Promise<void>;
		onAssignTransactionToIncome?: (txId: string, incomeId: string | null) => Promise<void>;
		onApproveReview?: (txId: string) => Promise<void>;
		onCreateRule?: (
			tx: TransactionItemModel,
			opts?: { categoryId?: string | null; plannedIncomeName?: string | null }
		) => void;
		onApplySimilar?: (payload: ApplySimilarPayload) => Promise<number>;
		onUpdateTransaction?: (txId: string, payload: UpdateTransactionPayload) => Promise<void>;
		onIgnoreReviewBefore?: (beforeMonth: string) => Promise<number | void>;
		onDeleteTransaction: (txId: string) => Promise<void>;
		onBulkAction?: (payload: BulkTransactionPayload) => Promise<BulkTransactionResult>;
		onLinkTransfer?: (
			txId: string,
			payload: { counterpartTransactionId?: string; targetAccountId?: string }
		) => Promise<void>;
		onUnlinkTransfer?: (txId: string) => Promise<void>;
		plaidLoginRequiredItems?: PlaidItemView[];
		canManagePlaid?: boolean;
		onReconnectPlaidItem?: (item: PlaidItemView) => void;
		onSyncNow: () => Promise<void>;
		onTransactionDragStart?: (txId: string) => void;
		onTransactionDragEnd?: () => void;
	}

	let {
		currentMonth,
		transactions,
		toReviewTransactions,
		queuedTransactions,
		accounts,
		categories,
		incomes = [],
		suggestionsByTxId = {},
		isOffline,
		syncing,
		readOnly = false,
		activeCategoryFilterId,
		onClearCategoryFilter,
		externalStatusFilter,
		onSelectTransaction,
		onCreateTransaction,
		onCategorizeTransaction,
		onAssignTransactionToIncome,
		onApproveReview,
		onCreateRule,
		onApplySimilar,
		onUpdateTransaction,
		onIgnoreReviewBefore,
		onDeleteTransaction,
		onBulkAction,
		onLinkTransfer,
		onUnlinkTransfer,
		plaidLoginRequiredItems = [],
		canManagePlaid = false,
		onReconnectPlaidItem,
		onSyncNow,
		onTransactionDragStart,
		onTransactionDragEnd
	}: Props = $props();

	let activeSubTab = $state<TxSubTab>('to_review');
	let searchQuery = $state('');
	let selectedAccountId = $state('');
	let selectedType = $state<'all' | 'income' | 'spend' | 'transfers'>('all');
	let selectedStatus = $state<TransactionStatusFilter>('all');
	let showQuickAdd = $state(false);
	let savingIds = $state<Record<string, boolean>>({});
	let actionError = $state<string | null>(null);

	// Quick Category Picker & Overflow Menu State
	let openPickerTxId = $state<string | null>(null);
	let pickerFilter = $state('');
	let showIncomeInPicker = $state(false);
	let openMenuTxId = $state<string | null>(null);
	let confirmDeleteId = $state<string | null>(null);
	let confirmIgnoreOlder = $state(false);
	let ignoringOlder = $state(false);
	let selectMode = $state(false);
	let selectedIds = $state<Set<string>>(new Set());
	let lastClickedIndex = $state<number | null>(null);
	let bulkPopover = $state<'categorize' | 'note' | 'delete' | null>(null);
	let bulkCatFilter = $state('');
	let bulkNoteInput = $state('');
	let bulkBusy = $state(false);
	let bulkFeedback = $state<string | null>(null);
	let transferLinkerTxId = $state<string | null>(null);
	let transferCandidates = $state<TransactionItemModel[]>([]);
	let loadingTransferCandidates = $state(false);
	let transferTargetAccountId = $state('');
	let postCatAction = $state<{
		tx: TransactionItemModel;
		merchantPattern: string;
		targetLabel: string;
		categoryId: string | null;
		plannedIncomeId: string | null;
		plannedIncomeName: string | null;
		otherCount: number;
		applying: boolean;
		appliedCount: number | null;
	} | null>(null);

	// Quick-Add Form State
	let formAccountId = $state('');
	let formDirection = $state<'expense' | 'inflow'>('expense');
	let formCategoryId = $state('');
	let formMerchant = $state('');
	let formAmount = $state('');
	let formDate = $state('');
	let formDateDirty = $state(false);
	let submitting = $state(false);

	function defaultDateForMonth(ym: string): string {
		const today = new Date().toISOString().slice(0, 10);
		return today.startsWith(ym) ? today : `${ym}-01`;
	}

	$effect(() => {
		if (!formAccountId && accounts.length > 0) {
			formAccountId = accounts[0].id;
		}
	});

	$effect(() => {
		if (!formDateDirty) {
			formDate = defaultDateForMonth(currentMonth);
		}
	});

	$effect(() => {
		// When user filters by a specific category from the left budget list, ensure All can show it
		if (activeCategoryFilterId && activeSubTab === 'to_review') {
			activeSubTab = 'all';
		}
	});

	$effect(() => {
		// Transfers never appear in To Review, so switch to All when Transfers filter is selected
		if (selectedType === 'transfers' && activeSubTab === 'to_review') {
			activeSubTab = 'all';
		}
	});

	$effect(() => {
		// Honor an externally requested status filter (dropped deep link / banner CTA). The
		// effect only re-runs when the request changes, so a later manual filter change sticks.
		if (externalStatusFilter) {
			selectedStatus = externalStatusFilter;
			if (activeSubTab === 'to_review') {
				activeSubTab = 'all';
			}
		}
	});

	$effect(() => {
		if (!openMenuTxId && !openPickerTxId && !confirmDeleteId && !selectMode && !bulkPopover) return;

		function handleKeyDown(e: KeyboardEvent) {
			if (e.key === 'Escape') {
				openMenuTxId = null;
				confirmDeleteId = null;
				openPickerTxId = null;
				if (bulkPopover) {
					bulkPopover = null;
				} else if (selectMode) {
					exitSelectMode();
				}
			}
		}

		function handleDocumentClick(e: MouseEvent) {
			if (!openMenuTxId && !confirmDeleteId) return;
			const target = e.target as Element | null;
			if (!target?.closest('[data-tx-menu-container]')) {
				openMenuTxId = null;
				confirmDeleteId = null;
			}
		}

		window.addEventListener('keydown', handleKeyDown);
		document.addEventListener('click', handleDocumentClick);
		return () => {
			window.removeEventListener('keydown', handleKeyDown);
			document.removeEventListener('click', handleDocumentClick);
		};
	});

	let selectedFormAccount = $derived(accounts.find((a) => a.id === formAccountId) ?? null);
	let isOffBudgetFormAccount = $derived(
		selectedFormAccount !== null && !selectedFormAccount.isOnBudget
	);

	$effect(() => {
		if (isOffBudgetFormAccount && formCategoryId !== '') {
			formCategoryId = '';
		}
	});

	let accountById = $derived(new Map(accounts.map((a) => [a.id, a])));
	let categoryById = $derived(new Map(categories.map((c) => [c.id, c])));
	let incomeById = $derived(new Map(incomes.map((i) => [i.id, i])));

	let groupedCategories = $derived.by(() => {
		const groups = new Map<string, CategoryBudget[]>();
		for (const cat of categories) {
			const list = groups.get(cat.groupName) ?? [];
			list.push(cat);
			groups.set(cat.groupName, list);
		}
		return Array.from(groups.entries());
	});

	let filteredPickerGroups = $derived.by(() => {
		const q = pickerFilter.trim().toLowerCase();
		if (!q) return groupedCategories;
		return groupedCategories
			.map(
				([groupName, cats]) =>
					[
						groupName,
						cats.filter(
							(c) =>
								c.name.toLowerCase().includes(q) || groupName.toLowerCase().includes(q)
						)
					] as [string, CategoryBudget[]]
			)
			.filter(([, cats]) => cats.length > 0);
	});

	let filteredPickerIncomes = $derived.by(() => {
		const q = pickerFilter.trim().toLowerCase();
		if (!q) return incomes;
		return incomes.filter(
			(inc) => inc.name.toLowerCase().includes(q) || 'income'.includes(q)
		);
	});

	let combinedItems = $derived.by(() => {
		const offlineMapped = mapOfflineQueuedToTransactions(queuedTransactions, currentMonth);
		return [...offlineMapped, ...transactions];
	});

	// The "Dropped" pill only earns its place when there is something dropped to look at (or the
	// filter is already active, so the user can see what they filtered by and back out).
	let hasDroppedItems = $derived(combinedItems.some((tx) => tx.pendingDropped === true));
	let statusFilterOptions = $derived.by(() => {
		const opts: Array<{ id: TransactionStatusFilter; label: string }> = [
			{ id: 'all', label: 'All' },
			{ id: 'pending', label: 'Pending' },
			{ id: 'posted', label: 'Posted' }
		];
		if (hasDroppedItems || selectedStatus === 'dropped') {
			opts.push({ id: 'dropped', label: 'Dropped' });
		}
		return opts;
	});

	let toReviewItems = $derived.by(() => {
		const offlineMapped = mapOfflineQueuedToTransactions(queuedTransactions, currentMonth);
		const pool = [...offlineMapped, ...(toReviewTransactions ?? transactions)];
		const seen = new Set<string>();
		const out: TransactionItemModel[] = [];
		for (const tx of pool) {
			if (!seen.has(tx.id)) {
				seen.add(tx.id);
				if (isToReviewTransaction(tx, accountById)) {
					out.push(tx);
				}
			}
		}
		return out;
	});

	let olderToReviewCount = $derived(
		toReviewItems.filter((tx) => effectiveBudgetMonth(tx) < currentMonth).length
	);

	let visibleItemById = $derived.by(() => {
		const map = new Map<string, TransactionItemModel>();
		for (const tx of combinedItems) map.set(tx.id, tx);
		for (const tx of toReviewItems) {
			if (!map.has(tx.id)) map.set(tx.id, tx);
		}
		return map;
	});

	let selectedItems = $derived.by(() => {
		const out: TransactionItemModel[] = [];
		for (const id of selectedIds) {
			const tx = visibleItemById.get(id);
			if (tx) out.push(tx);
		}
		return out;
	});

	let selectedSumCents = $derived(
		selectedItems.reduce((acc, tx) => acc + Math.round(tx.amount * 100), 0)
	);
	let selectedSumFormatted = $derived(formatCurrency(selectedSumCents / 100));
	let selectedHasNeedsReview = $derived(selectedItems.some((tx) => canApproveReview(tx)));

	let bulkFilteredPickerGroups = $derived.by(() => {
		const q = bulkCatFilter.trim().toLowerCase();
		if (!q) return groupedCategories;
		return groupedCategories
			.map(
				([groupName, cats]) =>
					[
						groupName,
						cats.filter(
							(c) =>
								c.name.toLowerCase().includes(q) || groupName.toLowerCase().includes(q)
						)
					] as [string, CategoryBudget[]]
			)
			.filter(([, cats]) => cats.length > 0);
	});

	let filteredItems = $derived.by(() => {
		let base = activeSubTab === 'to_review' ? toReviewItems : combinedItems;

		if (selectedAccountId) {
			base = base.filter((tx) => tx.accountId === selectedAccountId);
		}

		if (selectedType === 'transfers') {
			base = base.filter((tx) => tx.isTransfer === true);
		} else if (selectedType === 'income') {
			base = base.filter((tx) => !tx.isTransfer && tx.amount > 0);
		} else if (selectedType === 'spend') {
			base = base.filter((tx) => !tx.isTransfer && tx.amount < 0);
		}

		if (selectedStatus === 'pending') {
			base = base.filter((tx) => isPendingTransaction(tx));
		} else if (selectedStatus === 'posted') {
			base = base.filter((tx) => !isPendingTransaction(tx));
		} else if (selectedStatus === 'dropped') {
			base = base.filter((tx) => tx.pendingDropped === true);
		}

		if (activeCategoryFilterId) {
			base = base.filter(
				(tx) =>
					tx.categoryId === activeCategoryFilterId ||
					tx.splits?.some((s) => s.categoryId === activeCategoryFilterId)
			);
		}

		const q = searchQuery.trim().toLowerCase();
		if (q) {
			base = base.filter((tx) => {
				const merchant = (tx.merchantClean || tx.merchantRaw).toLowerCase();
				const acct = (accountById.get(tx.accountId)?.name || '').toLowerCase();
				const cat = tx.categoryId ? (categoryById.get(tx.categoryId)?.name || '').toLowerCase() : '';
				const notes = (tx.userNotes || '').toLowerCase();
				const amt = Math.abs(tx.amount).toFixed(2);
				return (
					merchant.includes(q) ||
					acct.includes(q) ||
					cat.includes(q) ||
					notes.includes(q) ||
					amt.includes(q)
				);
			});
		}

		return base;
	});

	let selectableItems = $derived(
		filteredItems.filter((tx) => !(tx.origin === 'MANUAL_OFFLINE' && Boolean(tx.syncStatus)))
	);
	let allSelectableSelected = $derived(
		selectableItems.length > 0 && selectableItems.every((tx) => selectedIds.has(tx.id))
	);

	const SUB_TABS: Array<{ id: TxSubTab; label: (reviewCount: number, allCount: number) => string }> = [
		{ id: 'to_review', label: (r) => `To Review (${r})` },
		{ id: 'all', label: (_r, a) => `All (${a})` }
	];

	function parseDateBadge(isoDate: string): { month: string; day: string } {
		const [y, m, d] = isoDate.slice(0, 10).split('-').map(Number);
		if (!y || !m || !d) return { month: '', day: isoDate.slice(0, 2) };
		const month = new Date(Date.UTC(y, m - 1, d)).toLocaleDateString('en-US', {
			month: 'short',
			timeZone: 'UTC'
		});
		return { month, day: String(d) };
	}

	function formatCurrency(val: number): string {
		const abs = Math.abs(val).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return val < 0 ? `-$${abs}` : `+$${abs}`;
	}

	function toggleQuickPicker(txId: string) {
		openMenuTxId = null;
		confirmDeleteId = null;
		showIncomeInPicker = false;
		if (openPickerTxId === txId) {
			openPickerTxId = null;
		} else {
			openPickerTxId = txId;
			pickerFilter = '';
		}
	}

	function normalizedMerchantKey(tx: TransactionItemModel): string {
		return (tx.merchantClean?.trim() || tx.merchantRaw).trim();
	}

	function countMatchingUncategorizedOthers(source: TransactionItemModel): number {
		const pattern = normalizedMerchantKey(source).toLowerCase();
		if (!pattern) return 0;
		const sourceSign = source.amount < 0 ? -1 : source.amount > 0 ? 1 : 0;
		let count = 0;
		for (const other of transactions) {
			if (other.id === source.id || other.isTransfer) continue;
			if (other.splits && other.splits.length > 0) continue;
			if (other.categoryId !== null || other.plannedIncomeId) continue;
			const acct = accountById.get(other.accountId);
			if (acct && !acct.isOnBudget) continue;
			if (sourceSign !== 0 && other.amount !== 0 && (other.amount < 0 ? -1 : 1) !== sourceSign) {
				continue;
			}
			const clean = (other.merchantClean ?? '').trim().toLowerCase();
			const raw = other.merchantRaw.trim().toLowerCase();
			if ((clean && clean.includes(pattern)) || raw.includes(pattern)) {
				count++;
			}
		}
		return count;
	}

	function recordPostCategorizeAction(
		tx: TransactionItemModel,
		targetLabel: string,
		categoryId: string | null,
		plannedIncomeId: string | null,
		plannedIncomeName: string | null
	) {
		const pattern = normalizedMerchantKey(tx);
		const otherCount = countMatchingUncategorizedOthers(tx);
		if (!onCreateRule && otherCount === 0) return;
		postCatAction = {
			tx,
			merchantPattern: pattern,
			targetLabel,
			categoryId,
			plannedIncomeId,
			plannedIncomeName,
			otherCount,
			applying: false,
			appliedCount: null
		};
	}

	async function handleApplySimilarAction() {
		if (!postCatAction || !onApplySimilar || postCatAction.applying) return;
		const current = postCatAction;
		postCatAction = { ...current, applying: true };
		try {
			const updated = await onApplySimilar({
				merchantPattern: current.merchantPattern,
				matchType: 'CONTAINS',
				direction: current.tx.amount < 0 ? 'EXPENSE' : current.tx.amount > 0 ? 'INFLOW' : 'ANY',
				categoryId: current.categoryId,
				plannedIncomeId: current.plannedIncomeId,
				onlyUncategorized: true
			});
			postCatAction = {
				...current,
				applying: false,
				otherCount: 0,
				appliedCount: updated
			};
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Failed to apply to similar transactions.';
			postCatAction = { ...current, applying: false };
		}
	}

	function setSaving(txId: string, active: boolean) {
		if (active) {
			savingIds = { ...savingIds, [txId]: true };
		} else {
			const next = { ...savingIds };
			delete next[txId];
			savingIds = next;
		}
	}

	async function handleIgnoreOlder() {
		if (!onIgnoreReviewBefore) return;
		ignoringOlder = true;
		actionError = null;
		try {
			await onIgnoreReviewBefore(currentMonth);
			confirmIgnoreOlder = false;
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Could not ignore older transactions.';
		} finally {
			ignoringOlder = false;
		}
	}

	async function handleToggleIgnoreReview(tx: TransactionItemModel) {
		if (!onUpdateTransaction) return;
		setSaving(tx.id, true);
		actionError = null;
		try {
			await onUpdateTransaction(tx.id, { reviewIgnored: !tx.reviewIgnored });
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Could not update review status.';
		} finally {
			setSaving(tx.id, false);
		}
	}

	async function handleMoveToCurrentMonth(tx: TransactionItemModel) {
		if (!onUpdateTransaction) return;
		setSaving(tx.id, true);
		actionError = null;
		try {
			const txMonth = tx.transactionDate.slice(0, 7);
			await onUpdateTransaction(
				tx.id,
				currentMonth === txMonth ? { clearBudgetMonth: true } : { budgetMonth: currentMonth }
			);
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Could not move transaction budget month.';
		} finally {
			setSaving(tx.id, false);
		}
	}

	async function handleApproveReview(txId: string) {
		const handler = onApproveReview
			? onApproveReview
			: onUpdateTransaction
				? (id: string) => onUpdateTransaction(id, { approveReview: true })
				: null;
		if (!handler) return;
		savingIds = { ...savingIds, [txId]: true };
		actionError = null;
		try {
			await handler(txId);
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Failed to approve transaction.';
		} finally {
			const next = { ...savingIds };
			delete next[txId];
			savingIds = next;
		}
	}

	function openRowMenu(txId: string, e: MouseEvent) {
		e.stopPropagation();
		if (openMenuTxId === txId) {
			openMenuTxId = null;
			confirmDeleteId = null;
		} else {
			openMenuTxId = txId;
			confirmDeleteId = null;
		}
	}

	async function handleCategorySelect(txId: string, rawVal: string) {
		const nextCatId = rawVal === '' ? null : rawVal;
		const tx = transactions.find((t) => t.id === txId) ?? null;
		savingIds = { ...savingIds, [txId]: true };
		actionError = null;
		try {
			await onCategorizeTransaction(txId, nextCatId);
			openPickerTxId = null;
			pickerFilter = '';
			showIncomeInPicker = false;
			if (tx && nextCatId) {
				const catName = categoryById.get(nextCatId)?.name ?? 'Category';
				recordPostCategorizeAction(tx, catName, nextCatId, null, null);
			}
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Failed to categorize transaction.';
		} finally {
			const next = { ...savingIds };
			delete next[txId];
			savingIds = next;
		}
	}

	async function handleIncomeSelect(txId: string, incomeId: string | null) {
		if (!onAssignTransactionToIncome) return;
		const tx = transactions.find((t) => t.id === txId) ?? null;
		savingIds = { ...savingIds, [txId]: true };
		actionError = null;
		try {
			await onAssignTransactionToIncome(txId, incomeId);
			openPickerTxId = null;
			pickerFilter = '';
			showIncomeInPicker = false;
			if (tx && incomeId) {
				const incName = incomeById.get(incomeId)?.name ?? 'Income';
				recordPostCategorizeAction(tx, `Income: ${incName}`, null, incomeId, incName);
			}
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Failed to assign transaction to income.';
		} finally {
			const next = { ...savingIds };
			delete next[txId];
			savingIds = next;
		}
	}

	async function handleQuickAddSubmit(e: SubmitEvent) {
		e.preventDefault();
		const parsedAmount = Number(formAmount);
		if (!formAccountId || !formMerchant.trim() || !Number.isFinite(parsedAmount) || parsedAmount === 0) {
			return;
		}
		submitting = true;
		actionError = null;
		const absAmount = Math.abs(parsedAmount);
		const normalizedAmount = formDirection === 'inflow' ? absAmount : -absAmount;
		const effectiveCategoryId = isOffBudgetFormAccount ? null : formCategoryId || null;

		try {
			await onCreateTransaction({
				accountId: formAccountId,
				amount: normalizedAmount,
				merchantRaw: formMerchant.trim(),
				categoryId: effectiveCategoryId,
				transactionDate: formDate || defaultDateForMonth(currentMonth)
			});
			formMerchant = '';
			formAmount = '';
			formCategoryId = '';
			showQuickAdd = false;
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Failed to record transaction.';
		} finally {
			submitting = false;
		}
	}

	async function handleDelete(txId: string) {
		savingIds = { ...savingIds, [txId]: true };
		actionError = null;
		try {
			await onDeleteTransaction(txId);
			confirmDeleteId = null;
			openMenuTxId = null;
			if (openPickerTxId === txId) openPickerTxId = null;
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Failed to delete transaction.';
		} finally {
			const next = { ...savingIds };
			delete next[txId];
			savingIds = next;
		}
	}

	async function openTransferLinker(tx: TransactionItemModel) {
		openMenuTxId = null;
		openPickerTxId = null;
		if (transferLinkerTxId === tx.id) {
			transferLinkerTxId = null;
			return;
		}
		transferLinkerTxId = tx.id;
		const otherOnBudget = accounts.filter((a) => a.isOnBudget && a.id !== tx.accountId);
		const venmoAcct = otherOnBudget.find((a) => a.name.toLowerCase().includes('venmo'));
		transferTargetAccountId = venmoAcct?.id ?? otherOnBudget[0]?.id ?? '';
		loadingTransferCandidates = true;
		transferCandidates = [];
		try {
			transferCandidates = await fetchTransferCandidates(tx.id);
		} catch {
			transferCandidates = [];
		} finally {
			loadingTransferCandidates = false;
		}
	}

	async function handleLinkTransferSubmit(
		txId: string,
		payload: { counterpartTransactionId?: string; targetAccountId?: string }
	) {
		if (!onLinkTransfer) return;
		savingIds = { ...savingIds, [txId]: true };
		actionError = null;
		try {
			await onLinkTransfer(txId, payload);
			transferLinkerTxId = null;
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Failed to link transfer.';
		} finally {
			const next = { ...savingIds };
			delete next[txId];
			savingIds = next;
		}
	}

	async function handleUnlinkTransferClick(txId: string) {
		if (!onUnlinkTransfer) return;
		openMenuTxId = null;
		savingIds = { ...savingIds, [txId]: true };
		actionError = null;
		try {
			await onUnlinkTransfer(txId);
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Failed to unlink transfer.';
		} finally {
			const next = { ...savingIds };
			delete next[txId];
			savingIds = next;
		}
	}

	function exitSelectMode() {
		selectMode = false;
		selectedIds = new Set();
		lastClickedIndex = null;
		bulkPopover = null;
		bulkCatFilter = '';
		bulkNoteInput = '';
		bulkFeedback = null;
	}

	function toggleSelectMode() {
		if (selectMode) {
			exitSelectMode();
		} else {
			selectMode = true;
			openPickerTxId = null;
			openMenuTxId = null;
			confirmDeleteId = null;
			bulkFeedback = null;
		}
	}

	function toggleRowSelection(txId: string, rowIdx: number, shiftKey: boolean) {
		const next = new Set(selectedIds);
		if (shiftKey && lastClickedIndex !== null) {
			const start = Math.min(lastClickedIndex, rowIdx);
			const end = Math.max(lastClickedIndex, rowIdx);
			for (const item of filteredItems.slice(start, end + 1)) {
				const queued = item.origin === 'MANUAL_OFFLINE' && Boolean(item.syncStatus);
				if (!queued) next.add(item.id);
			}
		} else if (next.has(txId)) {
			next.delete(txId);
		} else {
			next.add(txId);
		}
		selectedIds = next;
		lastClickedIndex = rowIdx;
		bulkFeedback = null;
	}

	function toggleSelectAll() {
		if (allSelectableSelected) {
			selectedIds = new Set();
		} else {
			selectedIds = new Set(selectableItems.map((tx) => tx.id));
		}
		bulkFeedback = null;
	}

	async function runBulkCategorize(categoryId: string | null) {
		if (!onBulkAction || selectedItems.length === 0 || bulkBusy) return;
		bulkBusy = true;
		actionError = null;
		bulkFeedback = null;
		try {
			const res = await onBulkAction({
				transactionIds: selectedItems.map((tx) => tx.id),
				action: 'categorize',
				...(categoryId === null ? { clearCategory: true } : { categoryId })
			});
			bulkPopover = null;
			bulkCatFilter = '';
			bulkFeedback =
				res.skipped > 0
					? `Categorized ${res.processed}, skipped ${res.skipped}.`
					: `Categorized ${res.processed} transaction${res.processed === 1 ? '' : 's'}.`;
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Bulk categorize failed.';
		} finally {
			bulkBusy = false;
		}
	}

	async function runBulkSetNote(e: SubmitEvent) {
		e.preventDefault();
		if (!onBulkAction || selectedItems.length === 0 || bulkBusy) return;
		bulkBusy = true;
		actionError = null;
		bulkFeedback = null;
		try {
			const res = await onBulkAction({
				transactionIds: selectedItems.map((tx) => tx.id),
				action: 'set_note',
				userNotes: bulkNoteInput
			});
			bulkPopover = null;
			bulkFeedback = `Updated note on ${res.processed} transaction${res.processed === 1 ? '' : 's'}.`;
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Bulk set note failed.';
		} finally {
			bulkBusy = false;
		}
	}

	async function runBulkApproveReview() {
		if (!onBulkAction || selectedItems.length === 0 || bulkBusy) return;
		bulkBusy = true;
		actionError = null;
		bulkFeedback = null;
		try {
			const res = await onBulkAction({
				transactionIds: selectedItems.map((tx) => tx.id),
				action: 'approve_review'
			});
			bulkPopover = null;
			bulkFeedback =
				res.skipped > 0
					? `Approved ${res.processed}, skipped ${res.skipped}.`
					: `Approved ${res.processed} transaction${res.processed === 1 ? '' : 's'}.`;
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Bulk approve failed.';
		} finally {
			bulkBusy = false;
		}
	}

	async function runBulkDelete() {
		if (!onBulkAction || selectedItems.length === 0 || bulkBusy) return;
		bulkBusy = true;
		actionError = null;
		bulkFeedback = null;
		try {
			const res = await onBulkAction({
				transactionIds: selectedItems.map((tx) => tx.id),
				action: 'delete'
			});
			selectedIds = new Set();
			lastClickedIndex = null;
			bulkPopover = null;
			bulkFeedback = `Deleted ${res.processed} transaction${res.processed === 1 ? '' : 's'}.`;
		} catch (err) {
			actionError = err instanceof Error ? err.message : 'Bulk delete failed.';
		} finally {
			bulkBusy = false;
		}
	}

	function handleSubTabKeydown(e: KeyboardEvent, idx: number) {
		if (e.key === 'ArrowRight') {
			e.preventDefault();
			activeSubTab = SUB_TABS[(idx + 1) % SUB_TABS.length].id;
		} else if (e.key === 'ArrowLeft') {
			e.preventDefault();
			activeSubTab = SUB_TABS[(idx - 1 + SUB_TABS.length) % SUB_TABS.length].id;
		}
	}
</script>

<div class="flex flex-col h-full min-h-0 bg-surface text-ink-primary" data-testid="transactions-panel">
	{#if plaidLoginRequiredItems.length > 0}
		<div
			data-testid="plaid-reconnect-banner"
			role="alert"
			class="mx-3 mt-2.5 rounded-lg border border-status-warn/40 bg-status-warn-bg px-3 py-2 text-xs text-status-warn flex flex-wrap items-center justify-between gap-2 shrink-0"
		>
			<span>
				Reconnect required for
				<strong>{plaidLoginRequiredItems.map((i) => i.institution_name).join(', ')}</strong>
				to resume Plaid syncing.
			</span>
			{#if canManagePlaid && onReconnectPlaidItem}
				<button
					type="button"
					data-testid="plaid-banner-reconnect-btn"
					onclick={() => onReconnectPlaidItem(plaidLoginRequiredItems[0])}
					class="rounded-md bg-surface border border-status-warn/50 px-2.5 py-1 text-[11px] font-semibold text-status-warn hover:bg-surface-hover"
				>
					Reconnect
				</button>
			{/if}
		</div>
	{/if}

	<!-- Sub-Tabs: To Review + All -->
	<div
		role="tablist"
		aria-label="Transaction status filter"
		class="grid grid-cols-2 border-b border-border px-2 shrink-0 bg-surface"
	>
		{#each SUB_TABS as tab, idx}
			{@const isSelected = activeSubTab === tab.id}
			<button
				type="button"
				role="tab"
				aria-selected={isSelected}
				tabindex={isSelected ? 0 : -1}
				onclick={() => (activeSubTab = tab.id)}
				onkeydown={(e) => handleSubTabKeydown(e, idx)}
				class="relative py-2.5 text-xs font-semibold transition-colors {isSelected
					? 'text-accent-pop after:content-[""] after:absolute after:inset-x-3 after:bottom-0 after:h-0.5 after:bg-accent-pop'
					: 'text-ink-secondary hover:text-ink-primary'}"
			>
				{tab.label(toReviewItems.length, combinedItems.length)}
			</button>
		{/each}
	</div>

	<!-- Search + Filter + Quick-Add Trigger -->
	<div class="p-3 space-y-2 border-b border-border shrink-0 bg-surface">
		<div class="flex items-center gap-2">
			<div class="relative flex-1">
				<svg
					class="w-3.5 h-3.5 text-ink-muted absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none"
					viewBox="0 0 24 24"
					fill="none"
					stroke="currentColor"
					stroke-width="2"
					aria-hidden="true"
				>
					<circle cx="11" cy="11" r="8" />
					<path d="m21 21-4.3-4.3" />
				</svg>
				<input
					type="search"
					placeholder="Search merchant, account, amount..."
					aria-label="Search transactions"
					bind:value={searchQuery}
					class="w-full rounded-lg border border-border bg-subtle pl-8 pr-3 py-1.5 text-xs text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
				/>
			</div>

			{#if !readOnly && onBulkAction}
				<button
					type="button"
					data-testid="tx-select-mode-btn"
					aria-pressed={selectMode}
					onclick={toggleSelectMode}
					class="shrink-0 rounded-lg border px-2.5 py-1.5 text-xs font-semibold transition-colors {selectMode
						? 'border-accent-pop bg-accent-tint text-accent-pop'
						: 'border-border bg-subtle text-ink-secondary hover:text-ink-primary hover:bg-surface-hover'}"
				>
					{selectMode ? 'Done' : 'Select'}
				</button>
			{/if}

			{#if !readOnly}
				<button
					type="button"
					onclick={() => (showQuickAdd = !showQuickAdd)}
					aria-expanded={showQuickAdd}
					class="shrink-0 rounded-lg px-2.5 py-1.5 text-xs font-semibold transition-opacity {showQuickAdd
						? 'bg-subtle border border-border text-ink-primary hover:bg-surface-hover'
						: 'bg-accent-primary text-accent-primary-text hover:opacity-90'}"
				>
					{showQuickAdd ? 'Close' : '+ Add'}
				</button>
			{/if}
		</div>

		<div class="flex flex-wrap items-center gap-2">
			<div
				role="group"
				aria-label="Filter by settlement status"
				class="inline-flex items-center rounded-md border border-border bg-subtle p-0.5 text-[11px]"
			>
				{#each statusFilterOptions as opt (opt.id)}
					{@const active = selectedStatus === opt.id}
					<button
						type="button"
						aria-pressed={active}
						data-testid={`tx-status-filter-${opt.id}`}
						onclick={() => (selectedStatus = opt.id)}
						class="rounded px-2 py-0.5 font-medium transition-colors {active
							? 'bg-surface text-ink-primary shadow-sm'
							: 'text-ink-secondary hover:text-ink-primary'}"
					>
						{opt.label}
					</button>
				{/each}
			</div>

			<select
				aria-label="Filter by account"
				bind:value={selectedAccountId}
				class="rounded-md border border-border bg-surface px-2 py-1 text-[11px] text-ink-secondary focus:border-accent-pop focus:outline-none"
			>
				<option value="">All Accounts</option>
				{#each accounts as acct}
					<option value={acct.id}>{acct.name}</option>
				{/each}
			</select>

			<select
				aria-label="Filter by type"
				bind:value={selectedType}
				class="rounded-md border border-border bg-surface px-2 py-1 text-[11px] text-ink-secondary focus:border-accent-pop focus:outline-none"
			>
				<option value="all">All Types</option>
				<option value="income">Income</option>
				<option value="spend">Spend</option>
				<option value="transfers">Transfers</option>
			</select>

			{#if activeCategoryFilterId}
				{@const filteredCat = categoryById.get(activeCategoryFilterId)}
				<button
					type="button"
					onclick={onClearCategoryFilter}
					class="inline-flex items-center gap-1 rounded-full bg-accent-tint border border-accent-pop/30 px-2 py-0.5 text-[11px] font-medium text-accent-pop"
				>
					<span>Category: {filteredCat?.name ?? 'Selected'}</span>
					<span aria-hidden="true">✕</span>
				</button>
			{/if}

			{#if queuedTransactions.length > 0}
				<button
					type="button"
					onclick={() => void onSyncNow()}
					disabled={syncing || isOffline}
					class="ml-auto rounded-md bg-accent-pop text-accent-primary-text disabled:opacity-50 px-2 py-0.5 text-[11px] font-medium hover:opacity-90 transition-opacity"
				>
					{syncing ? 'Syncing...' : `Sync (${queuedTransactions.length})`}
				</button>
			{/if}
		</div>

		{#if showQuickAdd && !readOnly}
			<form
				onsubmit={handleQuickAddSubmit}
				data-testid="quick-add-tx-form"
				class="rounded-xl border border-border bg-subtle p-3 space-y-2.5"
			>
				<div class="grid grid-cols-2 gap-2">
					<div>
						<label class="block text-[11px] text-ink-secondary mb-0.5" for="qa-account">
							Account
						</label>
						<select
							id="qa-account"
							bind:value={formAccountId}
							required
							class="w-full rounded-md border border-border bg-surface px-2 py-1 text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
						>
							{#each accounts as acct}
								<option value={acct.id}>{acct.name}</option>
							{/each}
						</select>
					</div>

					<div>
						<span class="block text-[11px] text-ink-secondary mb-0.5">Type</span>
						<div class="grid grid-cols-2 rounded-md border border-border bg-surface p-0.5 text-[11px]">
							<button
								type="button"
								onclick={() => (formDirection = 'expense')}
								class="rounded py-0.5 font-medium transition-colors {formDirection === 'expense'
									? 'bg-status-danger-bg text-status-danger'
									: 'text-ink-secondary hover:text-ink-primary'}"
							>
								Expense
							</button>
							<button
								type="button"
								onclick={() => (formDirection = 'inflow')}
								class="rounded py-0.5 font-medium transition-colors {formDirection === 'inflow'
									? 'bg-status-good-bg text-status-good'
									: 'text-ink-secondary hover:text-ink-primary'}"
							>
								Inflow
							</button>
						</div>
					</div>
				</div>

				<div class="grid grid-cols-3 gap-2">
					<div class="col-span-2">
						<label class="block text-[11px] text-ink-secondary mb-0.5" for="qa-merchant">
							Merchant / Payee
						</label>
						<input
							id="qa-merchant"
							type="text"
							bind:value={formMerchant}
							placeholder={formDirection === 'inflow' ? 'Paycheck / Deposit' : 'Trader Joe\'s'}
							required
							class="w-full rounded-md border border-border bg-surface px-2 py-1 text-xs text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
						/>
					</div>

					<div>
						<label class="block text-[11px] text-ink-secondary mb-0.5" for="qa-amount">
							Amount ($)
						</label>
						<input
							id="qa-amount"
							type="number"
							step="0.01"
							min="0.01"
							bind:value={formAmount}
							placeholder="25.00"
							required
							class="w-full rounded-md border border-border bg-surface px-2 py-1 text-xs font-mono text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
						/>
					</div>
				</div>

				<div class="grid grid-cols-2 gap-2">
					<div>
						<label class="block text-[11px] text-ink-secondary mb-0.5" for="qa-date">
							Date
						</label>
						<input
							id="qa-date"
							type="date"
							bind:value={formDate}
							oninput={() => (formDateDirty = true)}
							required
							class="w-full rounded-md border border-border bg-surface px-2 py-1 text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
						/>
					</div>

					<div>
						<label class="block text-[11px] text-ink-secondary mb-0.5" for="qa-category">
							Category
						</label>
						<CategorySearchPicker
							id="qa-category"
							{categories}
							bind:value={formCategoryId}
							ariaLabel="Category"
							emptyOptionLabel={isOffBudgetFormAccount ? 'Tracked account (not in budget)' : 'Uncategorized'}
							collapsible={true}
							disabled={isOffBudgetFormAccount}
							testIdPrefix="qa-cat"
						/>
					</div>
				</div>

				<div class="flex justify-end gap-2 pt-1">
					<button
						type="submit"
						disabled={submitting || !formAccountId}
						class="w-full rounded-lg bg-accent-primary text-accent-primary-text hover:opacity-90 disabled:opacity-50 py-1.5 text-xs font-semibold transition-opacity"
					>
						{submitting
							? 'Saving...'
							: isOffline
								? 'Queue Offline Transaction'
								: formDirection === 'inflow'
									? 'Save Inflow'
									: 'Save Expense'}
					</button>
				</div>
			</form>
		{/if}

		{#if actionError}
			<p class="text-[11px] text-status-danger bg-status-danger-bg border border-status-danger/30 rounded-md px-2.5 py-1.5">
				{actionError}
			</p>
		{/if}

		{#if postCatAction}
			<div
				data-testid="post-categorize-action-bar"
				class="rounded-xl border border-accent-pop/35 bg-accent-tint px-2.5 py-2 text-[11px] flex flex-wrap items-center justify-between gap-2"
			>
				<div class="min-w-0">
					{#if postCatAction.appliedCount !== null}
						<span class="font-medium text-ink-primary">
							Applied "{postCatAction.targetLabel}" to {postCatAction.appliedCount} other transaction{postCatAction.appliedCount === 1 ? '' : 's'}.
						</span>
					{:else}
						<span class="font-medium text-ink-primary truncate">
							Saved "{postCatAction.merchantPattern}" &rarr; <strong>{postCatAction.targetLabel}</strong>
						</span>
					{/if}
				</div>

				<div class="flex items-center gap-1.5 shrink-0">
					{#if onCreateRule}
						<button
							type="button"
							data-testid="post-cat-always-rule-btn"
							onclick={() => {
								const action = postCatAction;
								postCatAction = null;
								if (action) {
									onCreateRule(action.tx, {
										categoryId: action.categoryId,
										plannedIncomeName: action.plannedIncomeName
									});
								}
							}}
							class="rounded-md bg-surface border border-border px-2 py-0.5 font-semibold text-accent-pop hover:bg-surface-hover"
						>
							Always apply rule
						</button>
					{/if}

					{#if postCatAction.otherCount > 0 && onApplySimilar}
						<button
							type="button"
							data-testid="post-cat-apply-similar-btn"
							disabled={postCatAction.applying}
							onclick={() => void handleApplySimilarAction()}
							class="rounded-md bg-accent-primary text-accent-primary-text px-2 py-0.5 font-semibold hover:opacity-90 disabled:opacity-50"
						>
							{postCatAction.applying
								? 'Applying...'
								: `Apply to ${postCatAction.otherCount} other${postCatAction.otherCount === 1 ? '' : 's'}`}
						</button>
					{/if}

					<button
						type="button"
						aria-label="Dismiss action bar"
						onclick={() => (postCatAction = null)}
						class="px-1 text-ink-muted hover:text-ink-primary"
					>
						✕
					</button>
				</div>
			</div>
		{/if}

		{#if selectMode && onBulkAction && !readOnly}
			<div
				data-testid="tx-bulk-action-bar"
				class="rounded-xl border border-accent-pop/35 bg-subtle px-2.5 py-2 space-y-2 text-[11px]"
			>
				<div class="flex flex-wrap items-center justify-between gap-2">
					<div class="flex items-center gap-2 min-w-0">
						<button
							type="button"
							data-testid="tx-bulk-select-all"
							disabled={selectableItems.length === 0 || bulkBusy}
							onclick={toggleSelectAll}
							class="rounded-md border border-border bg-surface px-2 py-0.5 font-medium text-ink-secondary hover:text-ink-primary disabled:opacity-50"
						>
							{allSelectableSelected ? 'Deselect all' : 'Select all'}
						</button>
						<span
							data-testid="tx-bulk-summary"
							class="font-semibold font-mono text-ink-primary truncate"
						>
							{selectedItems.length === 0
								? '0 selected'
								: `${selectedItems.length} selected · ${selectedSumFormatted}`}
						</span>
					</div>

					<button
						type="button"
						onclick={exitSelectMode}
						class="text-ink-muted hover:text-ink-primary font-medium"
					>
						Done
					</button>
				</div>

				<div class="flex flex-wrap items-center gap-1.5">
					<button
						type="button"
						data-testid="tx-bulk-categorize-btn"
						disabled={selectedItems.length === 0 || bulkBusy}
						onclick={() => {
							bulkPopover = bulkPopover === 'categorize' ? null : 'categorize';
							bulkCatFilter = '';
						}}
						class="rounded-md border border-border bg-surface px-2 py-1 font-semibold text-ink-primary hover:bg-surface-hover disabled:opacity-45"
					>
						Categorize
					</button>
					<button
						type="button"
						data-testid="tx-bulk-note-btn"
						disabled={selectedItems.length === 0 || bulkBusy}
						onclick={() => {
							bulkPopover = bulkPopover === 'note' ? null : 'note';
						}}
						class="rounded-md border border-border bg-surface px-2 py-1 font-semibold text-ink-primary hover:bg-surface-hover disabled:opacity-45"
					>
						Set Note
					</button>
					<button
						type="button"
						data-testid="tx-bulk-approve-btn"
						disabled={selectedItems.length === 0 || !selectedHasNeedsReview || bulkBusy}
						onclick={() => void runBulkApproveReview()}
						class="rounded-md border border-status-good/40 bg-status-good-bg px-2 py-1 font-semibold text-status-good hover:opacity-90 disabled:opacity-45"
					>
						Approve
					</button>
					<button
						type="button"
						data-testid="tx-bulk-delete-btn"
						disabled={selectedItems.length === 0 || bulkBusy}
						onclick={() => {
							bulkPopover = bulkPopover === 'delete' ? null : 'delete';
						}}
						class="rounded-md border border-status-danger/40 bg-status-danger-bg px-2 py-1 font-semibold text-status-danger hover:opacity-90 disabled:opacity-45"
					>
						Delete
					</button>
				</div>

				{#if bulkFeedback}
					<p data-testid="tx-bulk-feedback" class="text-[11px] font-medium text-status-good">
						{bulkFeedback}
					</p>
				{/if}

				{#if bulkPopover === 'categorize'}
					<div
						data-testid="tx-bulk-categorize-popover"
						class="rounded-lg border border-border bg-surface p-2 space-y-1.5"
					>
						<input
							type="search"
							placeholder="Filter categories..."
							aria-label="Filter bulk categories"
							bind:value={bulkCatFilter}
							class="w-full rounded-md border border-border bg-subtle px-2 py-1 text-[11px] text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
						/>
						<div class="max-h-40 overflow-y-auto space-y-0.5">
							<button
								type="button"
								disabled={bulkBusy}
								onclick={() => void runBulkCategorize(null)}
								class="w-full text-left px-2 py-1 rounded text-[11px] text-ink-secondary hover:bg-surface-hover"
							>
								Uncategorized
							</button>
							{#each bulkFilteredPickerGroups as [groupName, cats]}
								<div class="px-2 pt-1 pb-0.5 text-[10px] font-bold uppercase tracking-wider text-ink-muted">
									{groupName}
								</div>
								{#each cats as cat (cat.id)}
									<button
										type="button"
										disabled={bulkBusy}
										onclick={() => void runBulkCategorize(cat.id)}
										class="w-full text-left px-2 py-1 rounded text-[11px] text-ink-primary hover:bg-surface-hover"
									>
										{cat.name}
									</button>
								{/each}
							{/each}
						</div>
					</div>
				{:else if bulkPopover === 'note'}
					<form
						data-testid="tx-bulk-note-form"
						onsubmit={(e) => void runBulkSetNote(e)}
						class="flex items-center gap-1.5"
					>
						<input
							type="text"
							data-testid="tx-bulk-note-input"
							placeholder="Add note (e.g. Order #...)"
							bind:value={bulkNoteInput}
							class="flex-1 rounded-md border border-border bg-surface px-2 py-1 text-[11px] text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
						/>
						<button
							type="submit"
							data-testid="tx-bulk-note-save-btn"
							disabled={bulkBusy}
							class="rounded-md bg-accent-primary text-accent-primary-text px-2.5 py-1 text-[11px] font-semibold hover:opacity-90 disabled:opacity-50"
						>
							{bulkBusy ? 'Saving...' : 'Save'}
						</button>
					</form>
				{:else if bulkPopover === 'delete'}
					<div
						data-testid="tx-bulk-delete-confirm"
						class="flex items-center justify-between gap-2 rounded-lg border border-status-danger/30 bg-status-danger-bg/50 px-2.5 py-1.5"
					>
						<span class="text-status-danger font-medium">
							Delete {selectedItems.length} selected transaction{selectedItems.length === 1 ? '' : 's'}?
						</span>
						<div class="flex items-center gap-1.5 shrink-0">
							<button
								type="button"
								data-testid="tx-bulk-delete-confirm-btn"
								disabled={bulkBusy}
								onclick={() => void runBulkDelete()}
								class="rounded-md bg-status-danger text-white px-2 py-0.5 font-semibold hover:opacity-90 disabled:opacity-50"
							>
								{bulkBusy ? 'Deleting...' : `Confirm delete (${selectedItems.length})`}
							</button>
							<button
								type="button"
								disabled={bulkBusy}
								onclick={() => (bulkPopover = null)}
								class="rounded-md border border-border bg-surface px-2 py-0.5 text-ink-secondary hover:text-ink-primary"
							>
								Cancel
							</button>
						</div>
					</div>
				{/if}
			</div>
		{/if}
	</div>

	<!-- Transaction Feed -->
	<div class="flex-1 overflow-y-auto overscroll-contain-scroll divide-y divide-border">
		{#if activeSubTab === 'to_review' && olderToReviewCount > 0 && onIgnoreReviewBefore}
			<div
				data-testid="tx-ignore-older-banner"
				class="px-3.5 py-2.5 bg-subtle/60 border-b border-border flex items-center justify-between gap-2 text-[11px]"
			>
				<span class="text-ink-secondary">
					{olderToReviewCount} older unreviewed {olderToReviewCount === 1 ? 'item' : 'items'} from before {currentMonth}
				</span>
				{#if confirmIgnoreOlder}
					<div class="flex items-center gap-1.5 shrink-0">
						<button
							type="button"
							data-testid="tx-confirm-ignore-older-btn"
							disabled={ignoringOlder}
							onclick={() => void handleIgnoreOlder()}
							class="px-2 py-1 rounded-md bg-status-warn-bg text-status-warn font-semibold hover:opacity-90 disabled:opacity-50"
						>
							{ignoringOlder ? 'Ignoring...' : 'Confirm ignore'}
						</button>
						<button
							type="button"
							disabled={ignoringOlder}
							onclick={() => (confirmIgnoreOlder = false)}
							class="px-2 py-1 rounded-md border border-border bg-surface text-ink-secondary hover:text-ink-primary"
						>
							Cancel
						</button>
					</div>
				{:else}
					<button
						type="button"
						data-testid="tx-ignore-older-btn"
						onclick={() => (confirmIgnoreOlder = true)}
						class="shrink-0 px-2.5 py-1 rounded-md border border-border bg-surface font-medium text-ink-primary hover:bg-surface-hover transition-colors"
					>
						Ignore older from review
					</button>
				{/if}
			</div>
		{/if}

		{#if filteredItems.length === 0}
			<div class="px-4 py-10 text-center space-y-1">
				<p class="text-xs font-medium text-ink-secondary">
					{#if activeSubTab === 'to_review'}
						{toReviewItems.length === 0
							? 'All caught up — no transactions to review!'
							: 'No matching transactions to review.'}
					{:else}
						No matching transactions for {currentMonth}.
					{/if}
				</p>
				<p class="text-[11px] text-ink-muted">
					Click "+ Add" above to record one manually.
				</p>
			</div>
		{:else}
			{#each filteredItems as tx, idx (tx.id)}
				{@const badge = parseDateBadge(tx.transactionDate)}
				{@const acct = accountById.get(tx.accountId)}
				{@const isPending = isPendingTransaction(tx)}
				{@const isQueued = tx.origin === 'MANUAL_OFFLINE' && Boolean(tx.syncStatus)}
				{@const isSelected = selectedIds.has(tx.id)}
				{@const isOfflineFailed = tx.origin === 'MANUAL_OFFLINE' && tx.syncStatus === 'FAILED'}
				{@const hasSplits = Boolean(tx.splits && tx.splits.length > 0)}
				{@const splitNeedsReview = hasUncategorizedSplit(tx)}
				{@const isOffBudget = acct ? !acct.isOnBudget : false}
				{@const canCategorize = !isQueued && !tx.isTransfer && !isOffBudget && !hasSplits}
				{@const canSplit = !isQueued && !tx.isTransfer && !isOffBudget && tx.amount !== 0}
				{@const badgeKind = getReviewBadgeKind(tx, accountById)}
				{@const displayMerchant = tx.merchantClean || tx.merchantRaw}
				{@const isSaving = Boolean(savingIds[tx.id])}
				{@const assignedCategory = tx.categoryId ? categoryById.get(tx.categoryId) : null}
				{@const assignedIncome = tx.plannedIncomeId ? incomeById.get(tx.plannedIncomeId) : null}
				{@const isUnassigned = tx.categoryId === null && !tx.plannedIncomeId}
				{@const isPickerOpen = openPickerTxId === tx.id}
				{@const isMenuOpen = openMenuTxId === tx.id}

				<!-- svelte-ignore a11y_no_static_element_interactions -->
				<div
					data-testid="tx-panel-row"
					draggable={canCategorize}
					ondragstart={(e) => {
						if (!canCategorize) return;
						e.dataTransfer?.setData('application/x-budget-tx-id', tx.id);
						e.dataTransfer?.setData('text/plain', tx.id);
						if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move';
						onTransactionDragStart?.(tx.id);
					}}
					ondragend={() => {
						onTransactionDragEnd?.();
					}}
					class="transition-colors {canCategorize ? 'cursor-grab active:cursor-grabbing' : ''}"
				>
					<div
						role="button"
						tabindex="0"
						onclick={(e) => {
							if (e.shiftKey && !isQueued && !readOnly && onBulkAction) {
								e.preventDefault();
								if (!selectMode) selectMode = true;
								toggleRowSelection(tx.id, idx, true);
								return;
							}
							if (selectMode) {
								if (!isQueued) {
									toggleRowSelection(tx.id, idx, e.shiftKey);
								}
								return;
							}
							onSelectTransaction?.(tx.id);
						}}
						onkeydown={(e) => {
							if (e.target !== e.currentTarget) return;
							if (e.key === 'Enter' || e.key === ' ') {
								e.preventDefault();
								if (selectMode && !isQueued) {
									toggleRowSelection(tx.id, idx, e.shiftKey);
								} else {
									onSelectTransaction?.(tx.id);
								}
							}
						}}
						class="group px-3.5 py-3 flex items-start justify-between gap-2.5 cursor-pointer hover:bg-surface-hover/40 transition-colors {isSelected
							? 'bg-accent-tint/50'
							: ''}"
					>
						<!-- Circular Date Badge + Merchant + Account -->
						<div class="flex items-start gap-2.5 min-w-0 flex-1">
							{#if selectMode && !isQueued}
								<input
									type="checkbox"
									data-testid="tx-select-checkbox"
									checked={isSelected}
									aria-label={`Select ${displayMerchant}`}
									onclick={(e) => {
										e.stopPropagation();
										toggleRowSelection(tx.id, idx, e.shiftKey);
									}}
									class="mt-2.5 h-4 w-4 rounded border-border text-accent-pop focus:ring-accent-pop shrink-0 cursor-pointer"
								/>
							{/if}
							<div
								class="w-9 h-9 rounded-full border border-border bg-subtle flex flex-col items-center justify-center shrink-0 leading-none"
								aria-label={tx.transactionDate}
							>
								<span class="text-[9px] uppercase font-semibold text-accent-pop">
									{badge.month}
								</span>
								<span class="text-xs font-bold text-ink-primary mt-0.5">
									{badge.day}
								</span>
							</div>

							<div class="min-w-0 flex-1">
								<div class="flex items-center gap-1.5 flex-wrap">
									<span
										class="text-xs font-semibold truncate {isPending
											? 'italic text-ink-secondary'
											: 'text-ink-primary'}"
									>
										{displayMerchant}
									</span>

									{#if hasBudgetMonthOverride(tx)}
										<span
											data-testid="tx-badge-budget-month"
											class="inline-flex items-center text-[10px] font-medium bg-status-warn-bg text-status-warn px-1.5 py-0.5 rounded"
											title={`Counted in ${tx.budgetMonth} budget (transaction date: ${tx.transactionDate})`}
										>
											Budget: {tx.budgetMonth}
										</span>
									{/if}

									{#if badgeKind === 'pending'}
										<span
											data-testid="tx-badge-pending"
											class="inline-flex items-center text-[10px] font-semibold bg-status-warn-bg text-status-warn border border-status-warn/45 dark:bg-amber-400/20 dark:text-amber-200 dark:border-amber-300/60 px-1.5 py-0.5 rounded"
											title="Pending transaction"
										>
											Pending
										</span>
										{#if tx.pendingDropped}
											<span
												data-testid="tx-badge-pending-dropped"
												class="inline-flex items-center text-[10px] font-semibold bg-status-danger-bg text-status-danger border border-status-danger/30 px-1.5 py-0.5 rounded"
												title="No longer reported as pending by your bank"
											>
												Dropped
											</span>
										{/if}
									{:else if badgeKind === 'review'}
										<span
											data-testid="tx-badge-review"
											class="inline-flex items-center text-[10px] font-medium bg-status-warn-bg text-status-warn px-1.5 py-0.5 rounded"
											title="Auto-categorized by rule — approve or change"
										>
											Review
										</span>
									{:else if badgeKind === 'new'}
										<span
											data-testid="tx-badge-new"
											class="inline-flex items-center text-[10px] font-medium bg-accent-tint text-accent-pop px-1.5 py-0.5 rounded"
											title="Uncategorized transaction"
										>
											New
										</span>
									{/if}

									{#if tx.categorizedBy === 'RULE' && badgeKind !== 'review'}
										<span
											data-testid="tx-badge-auto"
											class="inline-flex items-center text-[10px] font-medium bg-subtle border border-border text-ink-secondary px-1.5 py-0.5 rounded"
											title="Auto-categorized by rule"
										>
											Auto
										</span>
									{/if}

									{#if isOfflineFailed}
										<span
											data-testid="tx-badge-offline-failed"
											title={tx.lastError || 'Offline sync failed — open details to edit or delete'}
											class="inline-flex items-center text-[10px] font-medium bg-status-danger-bg text-status-danger border border-status-danger/30 px-1.5 py-0.5 rounded"
										>
											Sync Failed
										</span>
									{:else if isQueued}
										<span
											class="inline-flex items-center text-[10px] font-medium bg-accent-tint text-accent-pop border border-accent-pop/30 px-1.5 py-0.5 rounded"
										>
											Queued
										</span>
									{/if}

									{#if tx.settledDelta != null && tx.settledDelta !== 0}
										<span
											class="inline-flex items-center text-[10px] font-medium bg-status-warn-bg text-status-warn border border-status-warn/30 px-1 py-0.5 rounded"
										>
											Δ {tx.settledDelta > 0 ? '+' : '-'}${Math.abs(tx.settledDelta).toFixed(2)}
										</span>
									{/if}

									{#if tx.linkedReceiptIds && tx.linkedReceiptIds.length > 0}
										<a
											href={`/receipts?highlight=${tx.linkedReceiptIds[0]}`}
											data-testid="tx-badge-receipt"
											onclick={(e) => e.stopPropagation()}
											title="View linked receipt"
											class="inline-flex items-center gap-0.5 text-[10px] font-medium bg-accent-tint text-accent-pop border border-accent-pop/30 px-1.5 py-0.5 rounded hover:underline"
										>
											{tx.linkedReceiptIds.length === 1
												? 'Receipt'
												: `Receipts (${tx.linkedReceiptIds.length})`}
										</a>
									{/if}
								</div>

								<div class="flex items-center gap-2 mt-0.5 text-[11px] text-ink-secondary">
									<span class="truncate">{acct?.name ?? 'Account'}</span>
									{#if tx.userNotes}
										<span class="truncate text-ink-muted">· {tx.userNotes}</span>
									{/if}
								</div>
							</div>
						</div>

						<!-- Amount + Category/Split Pill + Overflow Menu -->
						<div class="shrink-0 flex items-start gap-1.5">
							<div class="flex flex-col items-end gap-1">
								<span
									class="text-xs font-mono font-bold {isPending
										? 'italic text-ink-secondary'
										: tx.amount > 0
											? 'text-status-good'
											: 'text-ink-primary'}"
								>
									{formatCurrency(tx.amount)}
								</span>

								{#if canCategorize}
									<div class="flex items-center gap-1">
										{#if canApproveReview(tx) && (onApproveReview || onUpdateTransaction)}
											<button
												type="button"
												data-testid="tx-approve-review-btn"
												disabled={isSaving}
												onclick={(e) => {
													e.stopPropagation();
													void handleApproveReview(tx.id);
												}}
												class="rounded-full border border-status-good/40 bg-status-good-bg px-2 py-0.5 text-[10px] font-semibold text-status-good hover:opacity-90 disabled:opacity-50"
											>
												Approve
											</button>
										{/if}
										<button
											type="button"
											data-testid="tx-category-pill"
											aria-label={`Category for ${displayMerchant}`}
											aria-expanded={isPickerOpen}
											disabled={isSaving}
											onclick={(e) => {
												e.stopPropagation();
												toggleQuickPicker(tx.id);
											}}
											class="max-w-[110px] sm:max-w-[140px] truncate rounded-full border px-2 py-0.5 text-[11px] font-medium cursor-pointer transition-colors focus:outline-none {isUnassigned
												? 'border-accent-pop/40 bg-accent-tint text-accent-pop hover:opacity-90'
												: 'border-border bg-subtle text-ink-secondary hover:text-ink-primary hover:bg-surface-hover'}"
										>
											{assignedCategory?.name ??
												tx.categoryName ??
												(tx.plannedIncomeId
													? assignedIncome
														? `Income: ${assignedIncome.name}`
														: 'Income'
													: '+ Categorize')}
										</button>
									</div>
								{:else if hasSplits}
									<button
										type="button"
										data-testid="tx-split-pill"
										onclick={(e) => {
											e.stopPropagation();
											onSelectTransaction?.(tx.id, { openSplit: true });
										}}
										class="text-[10px] rounded-full border px-2 py-0.5 font-medium cursor-pointer transition-colors {splitNeedsReview
											? 'border-status-warn/40 bg-status-warn-bg text-status-warn'
											: 'border-border bg-subtle text-ink-secondary hover:text-ink-primary hover:bg-surface-hover'}"
									>
										Split ({tx.splits?.length}){splitNeedsReview ? ' · Review' : ''}
									</button>
								{:else if isQueued}
									<span class="text-[10px] rounded-full border border-border bg-subtle px-2 py-0.5 text-ink-secondary">
										{tx.categoryId ? categoryById.get(tx.categoryId)?.name ?? 'Categorized' : 'Queued'}
									</span>
								{:else if tx.isTransfer}
									<span class="text-[10px] rounded-full border border-border bg-subtle px-2 py-0.5 text-ink-secondary">
										Transfer
									</span>
								{:else if isOffBudget}
									<span class="text-[10px] rounded-full border border-border bg-subtle px-2 py-0.5 text-ink-secondary">
										Tracked
									</span>
								{/if}
							</div>

								<div class="relative" data-tx-menu-container>
									<button
										type="button"
										data-testid="tx-row-menu-btn"
										aria-label={`More actions for ${displayMerchant}`}
										aria-haspopup="menu"
										aria-expanded={isMenuOpen}
										onclick={(e) => openRowMenu(tx.id, e)}
										class="p-1 rounded-md text-ink-muted hover:text-ink-primary hover:bg-surface-hover transition-colors"
									>
										<svg class="w-4 h-4" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
											<circle cx="12" cy="5" r="1.75" />
											<circle cx="12" cy="12" r="1.75" />
											<circle cx="12" cy="19" r="1.75" />
										</svg>
									</button>

									{#if isMenuOpen}
										<div
											role="menu"
											tabindex="-1"
											data-testid="tx-row-menu"
											onclick={(e) => e.stopPropagation()}
											onkeydown={(e) => e.stopPropagation()}
											class="absolute right-0 top-full mt-1 z-30 w-44 rounded-xl border border-border bg-surface shadow-lg py-1 text-xs"
										>
											<button
												type="button"
												role="menuitem"
												data-testid="tx-menu-details"
												onclick={() => {
													openMenuTxId = null;
													onSelectTransaction?.(tx.id);
												}}
												class="w-full text-left px-3 py-1.5 text-ink-primary hover:bg-surface-hover transition-colors"
											>
												View details
											</button>
											{#if canCategorize}
												<button
													type="button"
													role="menuitem"
													data-testid="tx-menu-categorize"
													onclick={() => {
														openMenuTxId = null;
														openPickerTxId = tx.id;
														pickerFilter = '';
													}}
													class="w-full text-left px-3 py-1.5 text-ink-primary hover:bg-surface-hover transition-colors"
												>
													Categorize
												</button>
											{/if}
											{#if canSplit}
												<button
													type="button"
													role="menuitem"
													data-testid="tx-menu-split"
													onclick={() => {
														openMenuTxId = null;
														onSelectTransaction?.(tx.id, { openSplit: true });
													}}
													class="w-full text-left px-3 py-1.5 text-ink-primary hover:bg-surface-hover transition-colors"
												>
													{hasSplits ? 'Edit splits' : 'Split transaction'}
												</button>
											{/if}
											{#if !isQueued && onUpdateTransaction && effectiveBudgetMonth(tx) !== currentMonth}
												<button
													type="button"
													role="menuitem"
													data-testid="tx-menu-move-month"
													onclick={() => {
														openMenuTxId = null;
														void handleMoveToCurrentMonth(tx);
													}}
													class="w-full text-left px-3 py-1.5 text-ink-primary hover:bg-surface-hover transition-colors"
												>
													Move to {currentMonth} budget
												</button>
											{/if}
											{#if !isQueued && !isOffBudget && !tx.isTransfer && onLinkTransfer}
												<button
													type="button"
													role="menuitem"
													data-testid="tx-menu-link-transfer"
													onclick={() => void openTransferLinker(tx)}
													class="w-full text-left px-3 py-1.5 text-ink-primary hover:bg-surface-hover transition-colors"
												>
													Link as transfer
												</button>
											{/if}
											{#if !isQueued && tx.isTransfer && onUnlinkTransfer}
												<button
													type="button"
													role="menuitem"
													data-testid="tx-menu-unlink-transfer"
													onclick={() => void handleUnlinkTransferClick(tx.id)}
													class="w-full text-left px-3 py-1.5 text-ink-primary hover:bg-surface-hover transition-colors"
												>
													Unlink transfer
												</button>
											{/if}
											{#if !isQueued && onUpdateTransaction && (tx.reviewIgnored || isToReviewTransaction(tx, accountById))}
												<button
													type="button"
													role="menuitem"
													data-testid="tx-menu-ignore-review"
													onclick={() => {
														openMenuTxId = null;
														void handleToggleIgnoreReview(tx);
													}}
													class="w-full text-left px-3 py-1.5 text-ink-primary hover:bg-surface-hover transition-colors"
												>
													{tx.reviewIgnored ? 'Include in review' : 'Ignore from review'}
												</button>
											{/if}
											<div class="my-1 border-t border-border"></div>
											{#if confirmDeleteId === tx.id}
												<div class="px-3 py-1.5 space-y-1.5">
													<p class="text-[11px] font-medium text-status-danger">
														Delete this transaction?
													</p>
													<div class="flex items-center gap-1.5">
														<button
															type="button"
															data-testid="tx-menu-confirm-delete"
															disabled={isSaving}
															onclick={() => void handleDelete(tx.id)}
															class="flex-1 rounded-md bg-status-danger-bg text-status-danger px-2 py-1 text-[11px] font-semibold hover:opacity-90"
														>
															Confirm Delete
														</button>
														<button
															type="button"
															data-testid="tx-menu-cancel-delete"
															onclick={() => (confirmDeleteId = null)}
															class="rounded-md border border-border bg-subtle px-2 py-1 text-[11px] text-ink-secondary hover:text-ink-primary"
														>
															Cancel
														</button>
													</div>
												</div>
											{:else}
												<button
													type="button"
													role="menuitem"
													data-testid="tx-menu-delete"
													onclick={() => (confirmDeleteId = tx.id)}
													class="w-full text-left px-3 py-1.5 text-status-danger hover:bg-status-danger-bg transition-colors"
												>
													Delete transaction
												</button>
											{/if}
										</div>
									{/if}
								</div>
						</div>
					</div>

					<!-- Inline Quick Category Picker -->
					{#if isPickerOpen && canCategorize}
						{@const txSuggestions = suggestionsByTxId[tx.id] ?? []}
						{@const qPicker = pickerFilter.trim().toLowerCase()}
						{@const visibleSuggestions = qPicker
							? txSuggestions.filter(
									(s) =>
										s.name.toLowerCase().includes(qPicker) ||
										(s.groupName ?? '').toLowerCase().includes(qPicker)
								)
							: txSuggestions}
						{@const isExpenseTx = tx.amount < 0}
						{@const showIncomeSection =
							Boolean(onAssignTransactionToIncome) &&
							filteredPickerIncomes.length > 0 &&
							(!isExpenseTx || qPicker.length > 0 || showIncomeInPicker)}
						<div
							role="region"
							aria-label={`Quick category picker for ${displayMerchant}`}
							data-testid="quick-category-picker"
							class="mx-3.5 mb-3 rounded-xl border border-border bg-subtle p-2.5 space-y-2"
						>
							<div class="flex items-center justify-between gap-2">
								<span class="text-[11px] font-semibold text-ink-primary">
									Sort into category
								</span>
								<div class="flex items-center gap-1.5">
									{#if canSplit}
										<button
											type="button"
											data-testid="quick-picker-split-btn"
											onclick={() => {
												openPickerTxId = null;
												onSelectTransaction?.(tx.id, { openSplit: true });
											}}
											class="rounded-md border border-border bg-surface px-2 py-0.5 text-[11px] font-medium text-accent-pop hover:bg-surface-hover"
										>
											Split
										</button>
									{/if}
									<button
										type="button"
										aria-label="Close category picker"
										onclick={() => (openPickerTxId = null)}
										class="text-[11px] text-ink-muted hover:text-ink-primary px-1"
									>
										✕
									</button>
								</div>
							</div>

							<input
								type="search"
								aria-label="Filter categories"
								placeholder="Filter categories..."
								bind:value={pickerFilter}
								class="w-full rounded-md border border-border bg-surface px-2 py-1 text-xs text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
							/>

							<div class="max-h-56 overflow-y-auto space-y-2">
								{#if !isUnassigned}
									<div class="pb-1.5 border-b border-border">
										<button
											type="button"
											data-testid="quick-category-clear"
											disabled={isSaving}
											onclick={() =>
												void (tx.plannedIncomeId && onAssignTransactionToIncome
													? handleIncomeSelect(tx.id, null)
													: handleCategorySelect(tx.id, ''))}
											class="rounded-full border border-border bg-surface px-2.5 py-0.5 text-[11px] font-medium text-ink-secondary hover:text-ink-primary hover:bg-surface-hover"
										>
											Uncategorized
										</button>
									</div>
								{/if}

								{#if visibleSuggestions.length > 0}
									<div class="space-y-1" data-testid="quick-picker-suggestions">
										<p class="text-[10px] font-semibold uppercase tracking-wider text-accent-pop">
											Suggested
										</p>
										<div class="flex flex-wrap gap-1.5">
											{#each visibleSuggestions as sug (sug.categoryId ?? sug.plannedIncomeId ?? sug.name)}
												<button
													type="button"
													data-testid="quick-suggestion-option"
													disabled={isSaving}
													onclick={() => {
														if (sug.targetType === 'PLANNED_INCOME' && sug.plannedIncomeId) {
															void handleIncomeSelect(tx.id, sug.plannedIncomeId);
														} else if (sug.categoryId) {
															void handleCategorySelect(tx.id, sug.categoryId);
														}
													}}
													class="inline-flex items-center gap-1 rounded-full border border-accent-pop/40 bg-accent-tint/70 px-2.5 py-0.5 text-[11px] font-semibold text-ink-primary hover:bg-accent-tint transition-colors"
												>
													<span>{sug.name}</span>
													{#if sug.reason}
														<span class="text-[10px] font-normal text-ink-secondary">
															· {sug.reason}
														</span>
													{/if}
												</button>
											{/each}
										</div>
									</div>
								{/if}

								{#if filteredPickerGroups.length === 0 && !showIncomeSection && visibleSuggestions.length === 0}
									<p class="text-[11px] text-ink-muted py-1 text-center">
										No matching categories
									</p>
								{:else}
									{#if showIncomeSection}
										<div class="space-y-1" data-testid="quick-picker-income-section">
											<p class="text-[10px] font-semibold uppercase tracking-wider text-ink-muted">
												Income
											</p>
											<div class="flex flex-wrap gap-1.5">
												{#each filteredPickerIncomes as inc (inc.id)}
													{@const isAssignedIncome = tx.plannedIncomeId === inc.id}
													<button
														type="button"
														data-testid="quick-income-option"
														disabled={isSaving}
														onclick={() => void handleIncomeSelect(tx.id, inc.id)}
														class="rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors {isAssignedIncome
															? 'border-status-good bg-status-good-bg text-status-good font-semibold'
															: 'border-border bg-surface text-ink-primary hover:bg-surface-hover'}"
													>
														{inc.name}
													</button>
												{/each}
											</div>
										</div>
									{/if}
									{#each filteredPickerGroups as [grp, cats]}
										<div class="space-y-1">
											<p class="text-[10px] font-semibold uppercase tracking-wider text-ink-muted">
												{grp}
											</p>
											<div class="flex flex-wrap gap-1.5">
												{#each cats as cat}
													{@const isAssigned = tx.categoryId === cat.id}
													<button
														type="button"
														data-testid="quick-category-option"
														disabled={isSaving}
														onclick={() => void handleCategorySelect(tx.id, cat.id)}
														class="rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors {isAssigned
															? 'border-accent-pop bg-accent-tint text-accent-pop font-semibold'
															: 'border-border bg-surface text-ink-primary hover:bg-surface-hover'}"
													>
														{cat.name}
													</button>
												{/each}
											</div>
										</div>
									{/each}
									{#if isExpenseTx && !qPicker && !showIncomeInPicker && onAssignTransactionToIncome && incomes.length > 0}
										<div class="pt-0.5">
											<button
												type="button"
												data-testid="quick-picker-show-income-btn"
												onclick={() => (showIncomeInPicker = true)}
												class="text-[10px] font-medium text-ink-muted hover:text-accent-pop"
											>
												Show income options
											</button>
										</div>
									{/if}
								{/if}
							</div>
						</div>
					{/if}

					{#if transferLinkerTxId === tx.id && onLinkTransfer}
						{@const otherAccounts = accounts.filter((a) => a.isOnBudget && a.id !== tx.accountId)}
						<div
							data-testid="tx-transfer-linker"
							role="region"
							aria-label={`Link ${displayMerchant} as transfer`}
							class="mx-3 mb-2.5 rounded-xl border border-border bg-subtle p-3 space-y-2.5 text-xs"
						>
							<div class="flex items-center justify-between gap-2">
								<p class="font-semibold text-ink-primary">Link as Internal Transfer</p>
								<button
									type="button"
									onclick={() => (transferLinkerTxId = null)}
									class="text-[11px] text-ink-secondary hover:text-ink-primary"
								>
									Close
								</button>
							</div>
							{#if loadingTransferCandidates}
								<p class="text-[11px] text-ink-secondary">Looking for matching opposite-sign entries...</p>
							{:else if transferCandidates.length > 0}
								<div class="space-y-1">
									<p class="text-[11px] text-ink-secondary">Matching transactions on other accounts:</p>
									{#each transferCandidates as cand (cand.id)}
										<button
											type="button"
											disabled={isSaving}
											onclick={() => void handleLinkTransferSubmit(tx.id, { counterpartTransactionId: cand.id })}
											class="w-full flex items-center justify-between rounded-lg border border-border bg-surface px-2.5 py-1.5 text-left hover:bg-surface-hover"
										>
											<span class="truncate">
												{cand.merchantClean || cand.merchantRaw} · {accountById.get(cand.accountId)?.name ?? 'Account'} ({cand.transactionDate})
											</span>
											<span class="font-mono font-semibold text-ink-primary ml-2">
												{cand.amount >= 0 ? `+$${cand.amount.toFixed(2)}` : `-$${Math.abs(cand.amount).toFixed(2)}`}
											</span>
										</button>
									{/each}
								</div>
							{/if}
							{#if otherAccounts.length > 0}
								<div class="pt-1 border-t border-border/60 space-y-1.5">
									<p class="text-[11px] text-ink-secondary">
										Or create a pass-through transfer leg to an on-budget account (e.g., Venmo):
									</p>
									<div class="flex items-center gap-2">
										<select
											bind:value={transferTargetAccountId}
											class="flex-1 rounded-lg border border-border bg-surface px-2 py-1 text-xs text-ink-primary"
										>
											{#each otherAccounts as acct (acct.id)}
												<option value={acct.id}>{acct.name}</option>
											{/each}
										</select>
										<button
											type="button"
											disabled={isSaving || !transferTargetAccountId}
											onclick={() => void handleLinkTransferSubmit(tx.id, { targetAccountId: transferTargetAccountId })}
											data-testid="tx-link-passthrough-btn"
											class="rounded-lg bg-accent-primary text-accent-primary-text px-2.5 py-1 text-[11px] font-semibold hover:opacity-90 disabled:opacity-40"
										>
											Link Pass-Through
										</button>
									</div>
								</div>
							{/if}
						</div>
					{/if}
				</div>
			{/each}
		{/if}
	</div>
</div>

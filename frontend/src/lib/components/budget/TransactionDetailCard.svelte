<script lang="ts">
	import type { CategoryBudget, PlannedIncome } from '$lib/types/budget';
	import type { CategorizationSuggestion } from '$lib/types/categorization';
	import type {
		AccountItem,
		ReplaceSplitsPayload,
		TransactionItemModel,
		UpdateTransactionPayload
	} from '$lib/types/transaction';
	import CategorySearchPicker from './CategorySearchPicker.svelte';
	import { fetchMergeCandidates, fetchTransferCandidates } from '$lib/api/transactions';
	import { fetchReceipt, type ReceiptDTO } from '$lib/api/receipts';
	import { canApproveReview, isToReviewTransaction } from '$lib/utils/transactionReview';

	interface Props {
		transaction: TransactionItemModel;
		account: AccountItem | null;
		accounts?: AccountItem[];
		categories: CategoryBudget[];
		incomes?: PlannedIncome[];
		suggestions?: CategorizationSuggestion[];
		variant?: 'panel' | 'modal';
		initialSplitMode?: boolean;
		readOnly?: boolean;
		canResolveDroppedInClosedMonth?: boolean;
		onClose: () => void;
		onUpdateTransaction?: (txId: string, payload: UpdateTransactionPayload) => Promise<void>;
		onReplaceSplits?: (txId: string, payload: ReplaceSplitsPayload) => Promise<void>;
		onApproveReview?: (txId: string) => Promise<void>;
		onCreateRule?: (tx: TransactionItemModel) => void;
		onDeleteTransaction?: (txId: string) => Promise<void>;
		onMergePending?: (pendingId: string, targetId: string) => Promise<void>;
		onLinkTransfer?: (
			txId: string,
			payload: { counterpartTransactionId?: string; targetAccountId?: string }
		) => Promise<void>;
		onUnlinkTransfer?: (txId: string) => Promise<void>;
		loadMergeCandidates?: (pendingId: string) => Promise<TransactionItemModel[]>;
		loadReceipt?: (receiptId: string) => Promise<ReceiptDTO>;
	}

	let {
		transaction,
		account,
		accounts = [],
		categories,
		incomes = [],
		suggestions = [],
		variant = 'panel',
		initialSplitMode = false,
		readOnly = false,
		canResolveDroppedInClosedMonth = false,
		onClose,
		onUpdateTransaction,
		onReplaceSplits,
		onApproveReview,
		onCreateRule,
		onDeleteTransaction,
		onMergePending,
		onLinkTransfer,
		onUnlinkTransfer,
		loadMergeCandidates = fetchMergeCandidates,
		loadReceipt = fetchReceipt
	}: Props = $props();

	interface DraftSplitRow {
		amount: string;
		target: string;
		notes: string;
	}

	let editMerchant = $state('');
	let editNotes = $state('');
	let editCategoryId = $state('');
	let editBudgetMonth = $state('');
	let categoryFilter = $state('');
	let showIncomeInPicker = $state(false);
	let saving = $state(false);
	let deleting = $state(false);
	let confirmDelete = $state(false);
	let errorMsg = $state<string | null>(null);
	let lastHydratedKey = $state('');

	let isEditingSplits = $state(false);
	let splitRows = $state<DraftSplitRow[]>([]);
	let savingSplits = $state(false);
	let splitError = $state<string | null>(null);

	let mergeOpen = $state(false);
	let loadingCandidates = $state(false);
	let candidates = $state<TransactionItemModel[]>([]);
	let candidatesError = $state<string | null>(null);
	let mergingTargetId = $state<string | null>(null);
	let transferPanelOpen = $state(false);
	let loadingTransferCandidates = $state(false);
	let transferCandidates = $state<TransactionItemModel[]>([]);
	let transferTargetAccountId = $state('');

	let linkedReceipts = $state<ReceiptDTO[]>([]);
	let loadingReceipts = $state(false);
	let receiptLoadError = $state<string | null>(null);

	$effect(() => {
		const txId = transaction.id;
		const ids = transaction.linkedReceiptIds ?? [];
		if (ids.length === 0) {
			linkedReceipts = [];
			loadingReceipts = false;
			receiptLoadError = null;
			return;
		}
		let cancelled = false;
		loadingReceipts = true;
		receiptLoadError = null;
		Promise.all(ids.map((id) => loadReceipt(id)))
			.then((results) => {
				if (cancelled || transaction.id !== txId) return;
				linkedReceipts = results;
			})
			.catch((err: unknown) => {
				if (cancelled || transaction.id !== txId) return;
				linkedReceipts = [];
				receiptLoadError = err instanceof Error ? err.message : 'Could not load receipt details.';
			})
			.finally(() => {
				if (cancelled || transaction.id !== txId) return;
				loadingReceipts = false;
			});
		return () => {
			cancelled = true;
		};
	});

	function formatReceiptAmount(raw: string | null | undefined): string {
		if (!raw) return '';
		const n = Number(raw);
		if (!Number.isFinite(n)) return raw;
		return `$${n.toFixed(2)}`;
	}

	async function toggleTransferPanel() {
		transferPanelOpen = !transferPanelOpen;
		if (!transferPanelOpen) return;
		const otherOnBudget = accounts.filter((a) => a.isOnBudget && a.id !== transaction.accountId);
		const venmoAcct = otherOnBudget.find((a) => a.name.toLowerCase().includes('venmo'));
		transferTargetAccountId = venmoAcct?.id ?? otherOnBudget[0]?.id ?? '';
		loadingTransferCandidates = true;
		transferCandidates = [];
		try {
			transferCandidates = await fetchTransferCandidates(transaction.id);
		} catch {
			transferCandidates = [];
		} finally {
			loadingTransferCandidates = false;
		}
	}

	async function handleDetailLinkTransfer(payload: {
		counterpartTransactionId?: string;
		targetAccountId?: string;
	}) {
		if (!onLinkTransfer) return;
		saving = true;
		errorMsg = null;
		try {
			await onLinkTransfer(transaction.id, payload);
			transferPanelOpen = false;
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to link transfer.';
		} finally {
			saving = false;
		}
	}

	async function handleDetailUnlinkTransfer() {
		if (!onUnlinkTransfer) return;
		saving = true;
		errorMsg = null;
		try {
			await onUnlinkTransfer(transaction.id);
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to unlink transfer.';
		} finally {
			saving = false;
		}
	}

	let isQueued = $derived(
		transaction.origin === 'MANUAL_OFFLINE' && Boolean(transaction.syncStatus)
	);
	let canResolvePendingMerge = $derived(
		!isQueued &&
			transaction.status === 'PENDING' &&
			(!readOnly || (canResolveDroppedInClosedMonth && Boolean(transaction.pendingDropped)))
	);
	let canDeleteDroppedClosed = $derived(
		readOnly && canResolveDroppedInClosedMonth && transaction.status === 'PENDING' && Boolean(transaction.pendingDropped) && Boolean(onDeleteTransaction)
	);
	let hasSplits = $derived(Boolean(transaction.splits && transaction.splits.length > 0));
	let isOffBudget = $derived(account ? !account.isOnBudget : false);
	let canCategorize = $derived(!transaction.isTransfer && !isOffBudget && !hasSplits);
	let canSplit = $derived(
		!isQueued && !transaction.isTransfer && !isOffBudget && transaction.amount !== 0
	);

	// Debt-paydown credits: a positive credit on a DEBT_PAYDOWN card can be applied as a
	// balance-only debt reduction (statement credit / points redemption) that lowers the card
	// balance without counting toward the monthly cash payment target.
	let isDebtPaydownCard = $derived(
		account ? account.type === 'credit_card' && account.cardMode === 'DEBT_PAYDOWN' : false
	);
	let canApplyDebtReduction = $derived(
		isDebtPaydownCard &&
			transaction.amount > 0 &&
			!transaction.isTransfer &&
			!hasSplits &&
			!transaction.isDebtCreditExcluded &&
			!isOffBudget &&
			!readOnly &&
			Boolean(onUpdateTransaction)
	);
	let canUndoDebtReduction = $derived(
		isDebtPaydownCard &&
			transaction.isDebtCreditExcluded &&
			!readOnly &&
			Boolean(onUpdateTransaction)
	);
	// True when `target` is the card's own debt-payoff category on a positive credit — the
	// exact mistake that makes category math behave oddly.
	function isDebtPayoffWarningTarget(target: string): boolean {
		return Boolean(
			isDebtPaydownCard &&
				transaction.amount > 0 &&
				target !== '' &&
				account?.debtPayoffCategoryId != null &&
				target === account.debtPayoffCategoryId
		);
	}
	// Drives the tx-detail-debt-category-hint warning for the currently selected target.
	let selectedDebtPayoffCategory = $derived(isDebtPayoffWarningTarget(editCategoryId));

	let displayMerchant = $derived(transaction.merchantClean?.trim() || transaction.merchantRaw);
	let showOriginalMerchant = $derived(
		Boolean(
			transaction.merchantClean?.trim() &&
				transaction.merchantClean.trim() !== transaction.merchantRaw
		)
	);

	let parentAbsAmount = $derived(Math.round(Math.abs(transaction.amount) * 100) / 100);
	let parentSign = $derived(transaction.amount < 0 ? -1 : 1);

	let splitAllocated = $derived.by(() => {
		let sum = 0;
		for (const row of splitRows) {
			const v = Number(row.amount);
			if (Number.isFinite(v) && v > 0) sum += v;
		}
		return Math.round(sum * 100) / 100;
	});
	let splitRemaining = $derived(Math.round((parentAbsAmount - splitAllocated) * 100) / 100);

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

	let filteredGroups = $derived.by(() => {
		const q = categoryFilter.trim().toLowerCase();
		if (!q) return groupedCategories;
		return groupedCategories
			.map(
				([groupName, cats]) =>
					[
						groupName,
						cats.filter(
							(c) => c.name.toLowerCase().includes(q) || groupName.toLowerCase().includes(q)
						)
					] as [string, CategoryBudget[]]
			)
			.filter(([, cats]) => cats.length > 0);
	});

	let filteredIncomes = $derived.by(() => {
		const q = categoryFilter.trim().toLowerCase();
		if (!q) return incomes;
		return incomes.filter((inc) => inc.name.toLowerCase().includes(q) || 'income'.includes(q));
	});

	let filteredSuggestions = $derived.by(() => {
		const q = categoryFilter.trim().toLowerCase();
		if (!q) return suggestions;
		return suggestions.filter(
			(s) =>
				s.name.toLowerCase().includes(q) ||
				(s.groupName ?? '').toLowerCase().includes(q)
		);
	});

	let selectedTargetLabel = $derived.by(() => {
		if (!editCategoryId) return 'Uncategorized';
		if (editCategoryId.startsWith('income:')) {
			const inc = incomeById.get(editCategoryId.slice('income:'.length));
			return inc ? `Income: ${inc.name}` : 'Income';
		}
		const cat = categoryById.get(editCategoryId);
		return cat ? cat.name : 'Selected';
	});

	function buildInitialSplitRows(tx: TransactionItemModel): DraftSplitRow[] {
		if (tx.splits && tx.splits.length > 0) {
			return tx.splits.map((s) => ({
				amount: Math.abs(s.amount).toFixed(2),
				target: s.plannedIncomeId ? `income:${s.plannedIncomeId}` : (s.categoryId ?? ''),
				notes: s.userNotes ?? ''
			}));
		}
		const initialTarget = tx.plannedIncomeId
			? `income:${tx.plannedIncomeId}`
			: (tx.categoryId ?? '');
		return [
			{ amount: '', target: initialTarget, notes: '' },
			{ amount: '', target: '', notes: '' }
		];
	}

	function openSplitEditor() {
		splitRows = buildInitialSplitRows(transaction);
		splitError = null;
		isEditingSplits = true;
	}

	$effect(() => {
		const splitSig = (transaction.splits ?? [])
			.map((s) => `${s.id}:${s.amount}:${s.categoryId ?? ''}:${s.plannedIncomeId ?? ''}`)
			.join(',');
		const key = `${transaction.id}|${transaction.merchantClean ?? ''}|${transaction.userNotes ?? ''}|${transaction.categoryId ?? ''}|${transaction.plannedIncomeId ?? ''}|${transaction.budgetMonth ?? ''}|${transaction.reviewIgnored ? '1' : '0'}|${splitSig}|${initialSplitMode ? 'split' : 'view'}`;
		if (key !== lastHydratedKey) {
			lastHydratedKey = key;
			editMerchant = transaction.merchantClean?.trim() || transaction.merchantRaw;
			editNotes = transaction.userNotes ?? '';
			editCategoryId = transaction.plannedIncomeId
				? `income:${transaction.plannedIncomeId}`
				: transaction.categoryId ?? '';
			editBudgetMonth = transaction.budgetMonth ?? transaction.transactionDate.slice(0, 7);
			categoryFilter = '';
			showIncomeInPicker = false;
			confirmDelete = false;
			errorMsg = null;
			splitError = null;
			mergeOpen = false;
			loadingCandidates = false;
			candidates = [];
			candidatesError = null;
			mergingTargetId = null;
			if (initialSplitMode && canSplit && onReplaceSplits) {
				splitRows = buildInitialSplitRows(transaction);
				isEditingSplits = true;
			} else {
				isEditingSplits = false;
			}
		}
	});

	function formatCurrency(val: number): string {
		const abs = Math.abs(val).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		if (val > 0) return `+$${abs}`;
		if (val < 0) return `-$${abs}`;
		return `$${abs}`;
	}

	function formatDate(isoDate: string): string {
		const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(isoDate);
		if (!m) return isoDate;
		const d = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])));
		if (Number.isNaN(d.getTime())) return isoDate;
		return d.toLocaleDateString('en-US', {
			month: 'short',
			day: 'numeric',
			year: 'numeric',
			timeZone: 'UTC'
		});
	}

	function originLabel(origin: TransactionItemModel['origin']): string {
		if (origin === 'BANK_FEED') return 'Bank Sync';
		if (origin === 'RECURRING') return 'Recurring';
		return 'Manual';
	}

	// Maps a picker target (`categoryId`, `income:<id>`, or '' for uncategorized) onto the
	// PATCH payload fields that express it.
	function applyTargetToPayload(payload: UpdateTransactionPayload, target: string) {
		if (target.startsWith('income:')) {
			payload.plannedIncomeId = target.slice('income:'.length);
			payload.clearCategory = true;
		} else if (target) {
			payload.categoryId = target;
			payload.clearPlannedIncome = true;
		} else {
			payload.clearCategory = true;
			payload.clearPlannedIncome = true;
		}
	}

	// Category selection saves immediately and closes the panel/dialog. Dirty Merchant,
	// Budget Month, and Notes edits ride along in the same PATCH so nothing is lost on close,
	// while unchanged fields stay out of the payload.
	async function handleSelectCategoryAndClose(nextTarget: string) {
		if (!onUpdateTransaction || !canCategorize || saving || deleting) return;
		editCategoryId = nextTarget;

		// Selecting the card's own debt-payoff category on a positive credit only selects
		// locally, so the warning stays visible and the user chooses how to proceed.
		if (isDebtPayoffWarningTarget(nextTarget)) {
			errorMsg = null;
			return;
		}

		const initialMerchant = transaction.merchantClean?.trim() || transaction.merchantRaw;
		const trimmedMerchant = editMerchant.trim();
		if (!trimmedMerchant) {
			errorMsg = 'Merchant name is required.';
			return;
		}

		const payload: UpdateTransactionPayload = {};
		if (trimmedMerchant !== initialMerchant) {
			payload.merchantClean = trimmedMerchant;
		}
		const initialNotes = transaction.userNotes ?? '';
		const trimmedNotes = editNotes.trim();
		if (trimmedNotes !== initialNotes) {
			payload.userNotes = trimmedNotes;
		}
		const txMonth = transaction.transactionDate.slice(0, 7);
		const initialBudgetMonth = transaction.budgetMonth ?? txMonth;
		if (editBudgetMonth !== initialBudgetMonth) {
			if (editBudgetMonth && editBudgetMonth !== txMonth) {
				payload.budgetMonth = editBudgetMonth;
			} else if (transaction.budgetMonth) {
				payload.clearBudgetMonth = true;
			}
		}
		applyTargetToPayload(payload, nextTarget);

		saving = true;
		errorMsg = null;
		try {
			await onUpdateTransaction(transaction.id, payload);
			onClose();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to update transaction.';
		} finally {
			saving = false;
		}
	}

	async function handleSave(e: SubmitEvent) {
		e.preventDefault();
		const trimmed = editMerchant.trim();
		if (!trimmed || !onUpdateTransaction) return;

		saving = true;
		errorMsg = null;
		try {
			const txMonth = transaction.transactionDate.slice(0, 7);
			const payload: UpdateTransactionPayload = {
				merchantClean: trimmed,
				userNotes: editNotes.trim()
			};
			if (editBudgetMonth && editBudgetMonth !== txMonth) {
				payload.budgetMonth = editBudgetMonth;
			} else if (transaction.budgetMonth) {
				payload.clearBudgetMonth = true;
			}
			if (canCategorize) {
				applyTargetToPayload(payload, editCategoryId);
			}
			await onUpdateTransaction(transaction.id, payload);
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to update transaction.';
		} finally {
			saving = false;
		}
	}

	async function handleApprove() {
		saving = true;
		errorMsg = null;
		try {
			if (onApproveReview) {
				await onApproveReview(transaction.id);
			} else if (onUpdateTransaction) {
				await onUpdateTransaction(transaction.id, { approveReview: true });
			}
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to approve transaction.';
		} finally {
			saving = false;
		}
	}

	async function handleToggleIgnoreReview() {
		if (!onUpdateTransaction) return;
		saving = true;
		errorMsg = null;
		try {
			await onUpdateTransaction(transaction.id, {
				reviewIgnored: !transaction.reviewIgnored
			});
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to update review status.';
		} finally {
			saving = false;
		}
	}

	async function handleApplyDebtReduction() {
		if (!onUpdateTransaction) return;
		saving = true;
		errorMsg = null;
		try {
			await onUpdateTransaction(transaction.id, { isDebtCreditExcluded: true });
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to apply debt reduction.';
		} finally {
			saving = false;
		}
	}

	async function handleUndoDebtReduction() {
		if (!onUpdateTransaction) return;
		saving = true;
		errorMsg = null;
		try {
			await onUpdateTransaction(transaction.id, { isDebtCreditExcluded: false });
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to undo debt reduction.';
		} finally {
			saving = false;
		}
	}

	async function handleApplySuggestion(sug: CategorizationSuggestion) {
		if (sug.targetType === 'PLANNED_INCOME' && sug.plannedIncomeId) {
			await handleSelectCategoryAndClose(`income:${sug.plannedIncomeId}`);
		} else if (sug.categoryId) {
			await handleSelectCategoryAndClose(sug.categoryId);
		}
	}

	async function handleDeleteConfirmed() {
		if (!onDeleteTransaction) return;
		deleting = true;
		errorMsg = null;
		try {
			await onDeleteTransaction(transaction.id);
			onClose();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to delete transaction.';
		} finally {
			deleting = false;
		}
	}

	async function toggleMergePicker() {
		if (mergeOpen) {
			mergeOpen = false;
			return;
		}
		mergeOpen = true;
		loadingCandidates = true;
		candidatesError = null;
		try {
			candidates = await loadMergeCandidates(transaction.id);
		} catch (err) {
			candidatesError = err instanceof Error ? err.message : 'Failed to load posted transactions.';
			candidates = [];
		} finally {
			loadingCandidates = false;
		}
	}

	async function handleMergeInto(targetId: string) {
		if (!onMergePending) return;
		mergingTargetId = targetId;
		errorMsg = null;
		try {
			await onMergePending(transaction.id, targetId);
			mergeOpen = false;
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to merge pending transaction.';
		} finally {
			mergingTargetId = null;
		}
	}

	function fillSplitRemaining(idx: number) {
		const currentVal = Number(splitRows[idx]?.amount) || 0;
		const nextVal = Math.max(0, Math.round((currentVal + splitRemaining) * 100) / 100);
		splitRows = splitRows.map((r, i) => (i === idx ? { ...r, amount: nextVal.toFixed(2) } : r));
	}

	function addSplitRow() {
		const prefill = splitRemaining > 0.005 ? splitRemaining.toFixed(2) : '';
		splitRows = [...splitRows, { amount: prefill, target: '', notes: '' }];
	}

	function removeSplitRow(idx: number) {
		if (splitRows.length <= 2) return;
		splitRows = splitRows.filter((_, i) => i !== idx);
	}

	async function handleSaveSplits(e: SubmitEvent) {
		e.preventDefault();
		if (!onReplaceSplits) return;
		splitError = null;

		if (splitRows.length < 2) {
			splitError = 'At least 2 splits are required.';
			return;
		}
		const payloadSplits: ReplaceSplitsPayload['splits'] = [];
		for (let i = 0; i < splitRows.length; i++) {
			const row = splitRows[i];
			const amt = Math.round((Number(row.amount) || 0) * 100) / 100;
			if (!Number.isFinite(amt) || amt <= 0) {
				splitError = `Split #${i + 1} amount must be greater than $0.00.`;
				return;
			}
			if (!row.target) {
				splitError = `Please select a category for split #${i + 1}.`;
				return;
			}
			const signedAmt = Math.round(parentSign * amt * 100) / 100;
			if (row.target.startsWith('income:')) {
				payloadSplits.push({
					amount: signedAmt,
					plannedIncomeId: row.target.slice('income:'.length),
					userNotes: row.notes.trim()
				});
			} else {
				payloadSplits.push({
					amount: signedAmt,
					categoryId: row.target,
					userNotes: row.notes.trim()
				});
			}
		}

		if (Math.abs(splitRemaining) >= 0.005) {
			splitError = `Splits must equal ${formatCurrency(transaction.amount)} (remaining: $${Math.abs(splitRemaining).toFixed(2)}).`;
			return;
		}

		savingSplits = true;
		try {
			await onReplaceSplits(transaction.id, { splits: payloadSplits });
			isEditingSplits = false;
		} catch (err) {
			splitError = err instanceof Error ? err.message : 'Failed to save splits.';
		} finally {
			savingSplits = false;
		}
	}

	async function handleUnsplit() {
		if (!onReplaceSplits) return;
		savingSplits = true;
		splitError = null;
		try {
			const first = transaction.splits?.[0];
			await onReplaceSplits(transaction.id, {
				splits: [],
				categoryId: first?.categoryId ?? null,
				plannedIncomeId: first?.plannedIncomeId ?? null
			});
			isEditingSplits = false;
		} catch (err) {
			splitError = err instanceof Error ? err.message : 'Failed to unsplit transaction.';
		} finally {
			savingSplits = false;
		}
	}
</script>

<div class="flex flex-col h-full min-h-0 bg-surface text-ink-primary" data-testid="transaction-detail-card">
	<!-- Header -->
	<div class="px-4 py-3 border-b border-border bg-subtle flex items-center justify-between gap-2 shrink-0">
		{#if variant === 'panel'}
			<button
				type="button"
				data-testid="tx-detail-close"
				onclick={onClose}
				class="px-2 py-1 -ml-2 rounded-lg text-xs font-semibold text-accent-pop hover:bg-surface-hover transition-colors"
			>
				← All Transactions
			</button>
			<span class="text-xs font-bold uppercase tracking-wider text-ink-secondary">
				Transaction Details
			</span>
		{:else}
			<h2 class="text-sm font-bold text-ink-primary">Transaction Details</h2>
			<button
				type="button"
				data-testid="tx-detail-close"
				aria-label="Close transaction details"
				onclick={onClose}
				class="p-1.5 rounded-lg text-ink-secondary hover:text-ink-primary hover:bg-surface-hover transition-colors"
			>
				✕
			</button>
		{/if}
	</div>

	<!-- Body -->
	<div class="flex-1 overflow-y-auto overscroll-contain-scroll p-4 space-y-4">
		<!-- Summary Hero -->
		<div class="rounded-xl border border-border bg-subtle/60 p-3.5 space-y-2">
			<div class="flex items-start justify-between gap-3">
				<div class="min-w-0">
					<h3 class="text-base font-bold text-ink-primary break-words">{displayMerchant}</h3>
					{#if showOriginalMerchant}
						<p class="text-[11px] text-ink-muted mt-0.5 break-words">
							Original: {transaction.merchantRaw}
						</p>
					{/if}
				</div>
				<span
					class="text-lg font-mono font-bold shrink-0 {transaction.amount > 0
						? 'text-status-good'
						: 'text-ink-primary'}"
				>
					{formatCurrency(transaction.amount)}
				</span>
			</div>

			<div class="flex flex-wrap items-center gap-1.5">
				{#if isQueued}
					<span class="inline-flex items-center rounded-full bg-accent-tint text-accent-pop border border-accent-pop/30 px-2 py-0.5 text-[11px] font-medium">
						Queued offline
					</span>
				{:else if transaction.status === 'PENDING'}
					<span class="inline-flex items-center rounded-full bg-status-warn-bg text-status-warn px-2 py-0.5 text-[11px] font-medium">
						Pending
					</span>
					{#if transaction.pendingDropped}
						<span
							data-testid="tx-detail-dropped-badge"
							class="inline-flex items-center rounded-full bg-status-danger-bg text-status-danger border border-status-danger/30 px-2 py-0.5 text-[11px] font-medium"
						>
							Dropped by bank
						</span>
					{/if}
				{:else}
					<span class="inline-flex items-center rounded-full bg-status-good-bg text-status-good px-2 py-0.5 text-[11px] font-medium">
						Posted
					</span>
				{/if}

				{#if transaction.isTransfer}
					<span class="inline-flex items-center rounded-full border border-border bg-surface px-2 py-0.5 text-[11px] text-ink-secondary">
						Transfer
					</span>
				{/if}

				{#if transaction.isDebtCreditExcluded}
					<span
						data-testid="tx-detail-debt-credit-badge"
						class="inline-flex items-center rounded-full border border-accent-pop/30 bg-accent-tint px-2 py-0.5 text-[11px] font-medium text-accent-pop"
					>
						Debt credit (balance only)
					</span>
				{/if}

				{#if isOffBudget}
					<span class="inline-flex items-center rounded-full border border-border bg-surface px-2 py-0.5 text-[11px] text-ink-secondary">
						Tracked Account
					</span>
				{/if}

				{#if transaction.settledDelta != null && transaction.settledDelta !== 0}
					<span class="inline-flex items-center rounded-full bg-status-warn-bg text-status-warn border border-status-warn/30 px-2 py-0.5 text-[11px] font-medium">
						Settled Δ {transaction.settledDelta > 0 ? '+' : '-'}${Math.abs(transaction.settledDelta).toFixed(2)}
					</span>
				{/if}

				{#if transaction.categorizedBy === 'RULE'}
					<span
						data-testid="tx-detail-auto-badge"
						class="inline-flex items-center rounded-full border border-border bg-surface px-2 py-0.5 text-[11px] text-ink-secondary"
					>
						Auto-categorized by rule
					</span>
				{/if}

				{#if canApproveReview(transaction) && !isQueued}
					<span class="inline-flex items-center rounded-full bg-status-warn-bg text-status-warn px-2 py-0.5 text-[11px] font-medium">
						Needs review
					</span>
					{#if onApproveReview || onUpdateTransaction}
						<button
							type="button"
							data-testid="tx-detail-approve-btn"
							disabled={saving}
							onclick={() => void handleApprove()}
							class="inline-flex items-center rounded-full border border-status-good/40 bg-status-good-bg px-2.5 py-0.5 text-[11px] font-semibold text-status-good hover:opacity-90 disabled:opacity-50"
						>
							Approve
						</button>
					{/if}
				{/if}
			</div>
			{#if isQueued && transaction.syncStatus === 'FAILED'}
				<p
					data-testid="tx-detail-sync-error"
					class="text-xs text-status-danger bg-status-danger-bg border border-status-danger/30 rounded-lg px-3 py-2"
				>
					Sync failed{transaction.lastError ? `: ${transaction.lastError}` : ''}. Edit or delete this queued item, then retry sync.
				</p>
			{/if}
		</div>

		<!-- Metadata -->
		<dl class="grid grid-cols-2 gap-3 text-xs rounded-xl border border-border bg-surface p-3.5">
			<div>
				<dt class="text-[11px] text-ink-muted">Date</dt>
				<dd class="font-medium text-ink-primary mt-0.5">{formatDate(transaction.transactionDate)}</dd>
			</div>
			<div>
				<dt class="text-[11px] text-ink-muted">Source</dt>
				<dd class="font-medium text-ink-primary mt-0.5">{originLabel(transaction.origin)}</dd>
			</div>
			<div class="col-span-2">
				<dt class="text-[11px] text-ink-muted">Account</dt>
				<dd class="font-medium text-ink-primary mt-0.5 flex items-center gap-1.5 flex-wrap">
					<span>{account?.name || transaction.accountName || 'Account'}</span>
					{#if account && !account.isOnBudget}
						<span class="text-[10px] px-1.5 py-0.5 rounded bg-subtle border border-border text-ink-secondary">
							Tracked
						</span>
					{/if}
				</dd>
			</div>
			<div class="col-span-2">
				<div class="flex items-center justify-between gap-2">
					<dt class="text-[11px] text-ink-muted">Category</dt>
					{#if canSplit && onReplaceSplits && !isEditingSplits}
						<button
							type="button"
							data-testid="tx-detail-split-btn"
							onclick={openSplitEditor}
							class="text-[11px] font-semibold text-accent-pop hover:underline"
						>
							{hasSplits ? 'Edit Splits' : 'Split Transaction'}
						</button>
					{/if}
				</div>
				<dd class="font-medium text-ink-primary mt-0.5">
					{#if hasSplits && transaction.splits}
						<ul class="space-y-1 mt-1">
							{#each transaction.splits as split (split.id)}
								{@const splitCat = split.categoryId ? categoryById.get(split.categoryId) : null}
								{@const splitInc = split.plannedIncomeId ? incomeById.get(split.plannedIncomeId) : null}
								<li class="flex items-center justify-between gap-2 text-xs bg-subtle rounded px-2 py-1">
									<div class="min-w-0">
										<span class="block truncate {!splitCat && !splitInc ? 'text-status-warn font-semibold' : ''}">
											{splitInc
												? `Income — ${splitInc.name}`
												: splitCat
													? `${splitCat.groupName} — ${splitCat.name}`
													: 'Uncategorized (Needs review)'}
										</span>
										{#if split.userNotes}
											<span class="block text-[10px] text-ink-muted truncate">{split.userNotes}</span>
										{/if}
									</div>
									<span class="font-mono shrink-0">{formatCurrency(split.amount)}</span>
								</li>
							{/each}
						</ul>
					{:else if transaction.plannedIncomeId}
						{@const inc = incomeById.get(transaction.plannedIncomeId)}
						<span>Income — {inc ? inc.name : 'Assigned Income'}</span>
					{:else if transaction.categoryId}
						{@const cat = categoryById.get(transaction.categoryId)}
						<span>{cat ? `${cat.groupName} — ${cat.name}` : transaction.categoryName ?? 'Categorized'}</span>
					{:else}
						<span class="text-ink-muted">Uncategorized</span>
					{/if}
				</dd>
			</div>
		</dl>

		{#if isEditingSplits && canSplit && onReplaceSplits}
			<form
				onsubmit={handleSaveSplits}
				data-testid="tx-split-editor"
				class="rounded-xl border border-accent-pop/35 bg-subtle/60 p-3.5 space-y-3"
			>
				<div class="flex items-center justify-between gap-2">
					<div>
						<p class="text-xs font-bold text-ink-primary">Split Transaction</p>
						<p class="text-[11px] text-ink-secondary">
							Total: <span class="font-mono font-semibold text-ink-primary">{formatCurrency(transaction.amount)}</span>
							· Remaining:
							<span
								data-testid="split-remaining-amount"
								class="font-mono font-semibold {Math.abs(splitRemaining) < 0.005
									? 'text-status-good'
									: 'text-status-warn'}"
							>
								${splitRemaining.toFixed(2)}
							</span>
						</p>
					</div>
					<button
						type="button"
						onclick={() => (isEditingSplits = false)}
						class="text-xs text-ink-muted hover:text-ink-primary px-1.5 py-0.5 rounded"
					>
						Cancel
					</button>
				</div>

				<div class="space-y-2">
					{#each splitRows as row, idx (idx)}
						<div
							data-testid="split-editor-row"
							class="rounded-lg border border-border bg-surface p-2.5 space-y-2"
						>
							<div class="flex items-center gap-2">
								<div class="flex-1 min-w-0">
									<CategorySearchPicker
										{categories}
										incomes={transaction.amount > 0 ? incomes : []}
										bind:value={row.target}
										ariaLabel={`Split ${idx + 1} category`}
										collapsible={true}
										testIdPrefix={`split-${idx}-cat`}
									/>
								</div>

								<div class="w-28 shrink-0 flex items-center gap-1">
									<span class="text-xs font-mono text-ink-muted">{parentSign < 0 ? '-$' : '+$'}</span>
									<input
										type="number"
										step="0.01"
										min="0.01"
										aria-label={`Split ${idx + 1} amount`}
										bind:value={row.amount}
										placeholder="0.00"
										class="w-full rounded-md border border-border bg-canvas px-2 py-1.5 text-xs font-mono text-ink-primary focus:border-accent-pop focus:outline-none"
									/>
								</div>

								{#if splitRows.length > 2}
									<button
										type="button"
										aria-label={`Remove split ${idx + 1}`}
										onclick={() => removeSplitRow(idx)}
										class="p-1 text-xs text-ink-muted hover:text-status-danger rounded"
									>
										✕
									</button>
								{/if}
							</div>

							<div class="flex items-center justify-between gap-2">
								<input
									type="text"
									aria-label={`Split ${idx + 1} note`}
									placeholder="Optional note..."
									bind:value={row.notes}
									class="flex-1 rounded-md border border-border bg-canvas px-2 py-1 text-[11px] text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
								/>
								{#if Math.abs(splitRemaining) >= 0.005}
									<button
										type="button"
										data-testid={`split-fill-remaining-${idx}`}
										onclick={() => fillSplitRemaining(idx)}
										class="shrink-0 text-[11px] font-medium text-accent-pop hover:underline"
									>
										Fill remaining
									</button>
								{/if}
							</div>
						</div>
					{/each}
				</div>

				{#if splitError}
					<p role="alert" class="text-xs text-status-danger bg-status-danger-bg border border-status-danger/30 rounded-lg px-2.5 py-1.5">
						{splitError}
					</p>
				{/if}

				<div class="flex flex-wrap items-center justify-between gap-2 pt-1">
					<div class="flex items-center gap-2">
						<button
							type="button"
							data-testid="split-add-row-btn"
							onclick={addSplitRow}
							class="rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs font-medium text-ink-primary hover:bg-surface-hover"
						>
							+ Add split
						</button>
						{#if hasSplits}
							<button
								type="button"
								data-testid="split-unsplit-btn"
								disabled={savingSplits}
								onclick={() => void handleUnsplit()}
								class="rounded-lg border border-status-warn/40 px-2.5 py-1.5 text-xs font-medium text-status-warn hover:bg-status-warn-bg disabled:opacity-50"
							>
								Unsplit
							</button>
						{/if}
					</div>

					<button
						type="submit"
						data-testid="split-save-btn"
						disabled={savingSplits}
						class="rounded-lg bg-accent-primary text-accent-primary-text px-3.5 py-1.5 text-xs font-semibold hover:opacity-90 disabled:opacity-50"
					>
						{savingSplits ? 'Saving...' : 'Save Splits'}
					</button>
				</div>
			</form>
		{/if}

		{#if errorMsg}
			<p
				role="alert"
				class="text-xs text-status-danger bg-status-danger-bg border border-status-danger/30 rounded-lg px-3 py-2"
			>
				{errorMsg}
			</p>
		{/if}

		{#if transaction.linkedReceiptIds && transaction.linkedReceiptIds.length > 0}
			<section
				data-testid="tx-detail-linked-receipts"
				class="rounded-xl border border-border bg-subtle/40 p-3.5 space-y-2.5"
			>
				<div class="flex items-center justify-between gap-2">
					<h4 class="text-xs font-semibold text-ink-primary">
						{transaction.linkedReceiptIds.length === 1
							? 'Linked Receipt'
							: `Linked Receipts (${transaction.linkedReceiptIds.length})`}
					</h4>
					{#if loadingReceipts}
						<span class="text-[11px] text-ink-muted">Loading...</span>
					{/if}
				</div>

				{#if loadingReceipts && linkedReceipts.length === 0}
					<p class="text-[11px] text-ink-secondary">Loading receipt details...</p>
				{:else if receiptLoadError}
					<div class="space-y-1.5">
						<p class="text-[11px] text-ink-secondary">{receiptLoadError}</p>
						<a
							href={`/receipts?highlight=${transaction.linkedReceiptIds[0]}`}
							data-testid="tx-detail-receipt-link"
							class="inline-flex items-center text-[11px] font-medium text-accent-pop hover:underline"
						>
							Review / Split in Receipts →
						</a>
					</div>
				{:else}
					<div class="space-y-3">
						{#each linkedReceipts as receipt (receipt.id)}
							<div class="rounded-lg border border-border bg-surface p-2.5 space-y-2">
								<div class="flex items-start justify-between gap-2">
									<div class="min-w-0">
										<p class="text-xs font-semibold text-ink-primary truncate">
											{receipt.merchant_name || 'Receipt'}
										</p>
										{#if receipt.subject}
											<p class="text-[11px] text-ink-secondary truncate" title={receipt.subject}>
												{receipt.subject}
											</p>
										{/if}
									</div>
									{#if receipt.total_amount}
										<span class="shrink-0 text-xs font-mono font-semibold text-ink-primary">
											{formatReceiptAmount(receipt.total_amount)}
										</span>
									{/if}
								</div>

								{#if receipt.order_id || receipt.receipt_date}
									<div class="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-ink-muted">
										{#if receipt.order_id}
											<span>Order #{receipt.order_id}</span>
										{/if}
										{#if receipt.receipt_date}
											<span>{formatDate(receipt.receipt_date)}</span>
										{/if}
									</div>
								{/if}

								{#if receipt.line_items && receipt.line_items.length > 0}
									<ul class="divide-y divide-border/60 border-t border-border/60 pt-1.5 space-y-1">
										{#each receipt.line_items as item (item.id)}
											<li class="flex items-baseline justify-between gap-2 pt-1 first:pt-0 text-[11px]">
												<span class="text-ink-primary min-w-0 break-words">
													{item.description}{#if item.quantity > 1}{' '}<span class="text-ink-muted">×{item.quantity}</span>{/if}
												</span>
												<span class="shrink-0 font-mono text-ink-secondary">
													{formatReceiptAmount(item.amount)}
												</span>
											</li>
										{/each}
									</ul>
								{/if}

								<div class="pt-0.5">
									<a
										href={`/receipts?highlight=${receipt.id}`}
										data-testid="tx-detail-receipt-link"
										class="inline-flex items-center text-[11px] font-medium text-accent-pop hover:underline"
									>
										Review / Split in Receipts →
									</a>
								</div>
							</div>
						{/each}
					</div>
				{/if}
			</section>
		{/if}

		{#if canResolvePendingMerge && (transaction.pendingDropped || onMergePending)}
			<div
				data-testid="tx-detail-pending-merge-section"
				class="rounded-xl border p-3.5 space-y-2.5 {transaction.pendingDropped
					? 'border-status-danger/40 bg-status-danger-bg/40'
					: 'border-border bg-subtle/40'}"
			>
				{#if transaction.pendingDropped}
					<div class="space-y-1">
						<p class="text-xs font-semibold text-status-danger">
							Dropped by bank
						</p>
						<p class="text-[11px] text-ink-secondary">
							Your bank no longer reports this pending authorization. It may have been voided or already posted under a different description.
						</p>
						{#if readOnly && canResolveDroppedInClosedMonth}
							<p class="text-[11px] text-amber-800 dark:text-amber-200 font-medium">
								This month is closed, but you can still merge or delete this dropped pending entry without re-running rollover.
							</p>
						{/if}
					</div>
				{:else}
					<p class="text-[11px] text-ink-secondary">
						Already see the settled version of this transaction? Merge it to transfer your category, notes, or splits.
					</p>
				{/if}

				{#if onMergePending}
					<div class="space-y-2">
						<button
							type="button"
							data-testid="tx-detail-open-merge-btn"
							disabled={saving || deleting || mergingTargetId !== null}
							onclick={() => void toggleMergePicker()}
							class="px-3 py-1.5 rounded-lg border border-border bg-surface text-xs font-medium text-ink-primary hover:bg-surface-hover transition-colors disabled:opacity-50"
						>
							{mergeOpen ? 'Hide posted matches' : 'Merge into posted transaction'}
						</button>

						{#if mergeOpen}
							<div class="rounded-lg border border-border bg-surface p-2.5 space-y-2">
								{#if loadingCandidates}
									<p class="text-[11px] text-ink-muted py-1">Loading posted transactions...</p>
								{:else if candidatesError}
									<p class="text-[11px] text-status-danger">{candidatesError}</p>
								{:else if candidates.length === 0}
									<p class="text-[11px] text-ink-muted py-1">
										No nearby posted transactions found on this account within ±14 days.
									</p>
								{:else}
									<ul class="space-y-1.5 max-h-52 overflow-y-auto">
										{#each candidates as cand (cand.id)}
											{@const exactAmount = Math.abs(cand.amount - transaction.amount) < 0.005}
											<li
												data-testid="tx-detail-merge-candidate"
												class="flex items-center justify-between gap-2 rounded-lg border border-border bg-subtle/40 px-2.5 py-2"
											>
												<div class="min-w-0">
													<p class="text-xs font-medium text-ink-primary truncate">
														{cand.merchantClean?.trim() || cand.merchantRaw}
													</p>
													<div class="flex items-center gap-1.5 text-[11px] text-ink-muted flex-wrap">
														<span>{formatDate(cand.transactionDate)}</span>
														<span>•</span>
														<span class="font-mono font-semibold text-ink-primary">
															{formatCurrency(cand.amount)}
														</span>
														{#if exactAmount}
															<span class="rounded-full bg-status-good-bg text-status-good px-1.5 py-0.5 text-[10px] font-medium">
																Exact amount
															</span>
														{/if}
													</div>
												</div>
												<button
													type="button"
													data-testid="tx-detail-merge-candidate-btn"
													disabled={mergingTargetId !== null || deleting}
													onclick={() => void handleMergeInto(cand.id)}
													class="shrink-0 px-2.5 py-1 rounded-md bg-accent-primary text-accent-primary-text text-[11px] font-semibold hover:opacity-90 disabled:opacity-50"
												>
													{mergingTargetId === cand.id ? 'Merging...' : 'Merge'}
												</button>
											</li>
										{/each}
									</ul>
								{/if}
							</div>
						{/if}
					</div>
				{/if}
			</div>
		{/if}

		<!-- Edit / Delete Controls -->
		{#if readOnly}
			<div class="rounded-xl border border-amber-300 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-500/10 p-3 text-xs text-amber-800 dark:text-amber-200 space-y-2">
				<p class="font-medium">
					This month is closed and locked. Transactions in closed months cannot be edited or deleted.
				</p>
				{#if onUpdateTransaction && !isQueued && !transaction.categoryId && !transaction.plannedIncomeId && !hasSplits}
					<div class="flex items-end gap-2 pt-1">
						<div class="flex-1">
							<label for="tx-closed-move-month" class="block text-[11px] font-medium mb-1">
								Move uncategorized transaction to open month
							</label>
							<input
								id="tx-closed-move-month"
								type="month"
								bind:value={editBudgetMonth}
								class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
							/>
						</div>
						<button
							type="button"
							disabled={saving || !editBudgetMonth || editBudgetMonth === (transaction.budgetMonth ?? transaction.transactionDate.slice(0, 7))}
							onclick={async () => {
								if (!onUpdateTransaction) return;
								saving = true;
								errorMsg = null;
								try {
									await onUpdateTransaction(transaction.id, { budgetMonth: editBudgetMonth });
								} catch (err: any) {
									errorMsg = err?.message || 'Could not move transaction.';
								} finally {
									saving = false;
								}
							}}
							class="rounded-lg bg-accent-primary text-accent-primary-text px-3 py-1.5 text-xs font-semibold disabled:opacity-50"
						>
							{saving ? 'Moving...' : 'Move'}
						</button>
					</div>
				{/if}
			</div>

			{#if canDeleteDroppedClosed}
				<div class="pt-1">
					{#if confirmDelete}
						<div class="rounded-xl border border-status-danger/40 bg-status-danger-bg p-3 space-y-2">
							<p class="text-xs text-status-danger font-medium">
								Delete this dropped pending transaction? This cannot be undone and will not re-run month-end rollover.
							</p>
							<div class="flex items-center justify-end gap-2">
								<button
									type="button"
									disabled={deleting}
									onclick={() => (confirmDelete = false)}
									class="px-3 py-1.5 rounded-lg border border-border bg-surface text-xs text-ink-secondary hover:text-ink-primary"
								>
									Cancel
								</button>
								<button
									type="button"
									data-testid="tx-detail-confirm-delete"
									disabled={deleting}
									onclick={() => void handleDeleteConfirmed()}
									class="px-3 py-1.5 rounded-lg bg-status-danger text-accent-primary-text text-xs font-semibold hover:opacity-90 disabled:opacity-50"
								>
									{deleting ? 'Deleting...' : 'Confirm Delete'}
								</button>
							</div>
						</div>
					{:else}
						<button
							type="button"
							data-testid="tx-detail-delete-btn"
							onclick={() => (confirmDelete = true)}
							class="w-full px-3 py-2 rounded-lg border border-status-danger/40 text-xs font-medium text-status-danger hover:bg-status-danger-bg transition-colors"
						>
							Delete Dropped Pending Transaction
						</button>
					{/if}
				</div>
			{/if}
		{:else if onUpdateTransaction || onDeleteTransaction}
			{#if onUpdateTransaction}
				<form onsubmit={handleSave} data-testid="tx-detail-edit-form" class="space-y-3 rounded-xl border border-border bg-subtle/40 p-3.5">
					<p class="text-xs font-semibold text-ink-primary">Edit Details</p>

					<div>
						<label for="tx-detail-merchant" class="block text-[11px] font-medium text-ink-secondary mb-1">
							Merchant
						</label>
						<input
							id="tx-detail-merchant"
							type="text"
							required
							bind:value={editMerchant}
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
						/>
					</div>

					{#if canCategorize}
						{@const isExpenseTx = transaction.amount < 0}
						{@const qCat = categoryFilter.trim()}
						{@const showIncomeSection =
							filteredIncomes.length > 0 &&
							(!isExpenseTx || Boolean(transaction.plannedIncomeId) || qCat.length > 0 || showIncomeInPicker)}
						<div class="space-y-1.5">
							<div class="flex items-center justify-between gap-2">
								<label for="tx-detail-category-search" class="block text-[11px] font-medium text-ink-secondary">
									Category
								</label>
								<div class="flex items-center gap-2 min-w-0">
									<span class="text-[11px] font-semibold text-ink-primary truncate max-w-[180px]">
										{selectedTargetLabel}
									</span>
									{#if editCategoryId !== ''}
										<button
											type="button"
											data-testid="tx-detail-category-header-clear"
											disabled={saving || deleting}
											onclick={() => void handleSelectCategoryAndClose('')}
											class="shrink-0 rounded-md border border-border bg-surface px-1.5 py-0.5 text-[10px] font-medium text-ink-secondary hover:text-ink-primary hover:bg-surface-hover disabled:opacity-50 transition-colors"
										>
											Clear
										</button>
									{/if}
								</div>
							</div>

							<input
								id="tx-detail-category-search"
								type="search"
								aria-label="Search categories"
								placeholder="Search categories..."
								bind:value={categoryFilter}
								class="w-full rounded-lg border border-border bg-canvas px-3 py-1.5 text-xs text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
							/>

							<div
								data-testid="tx-detail-category-picker"
								class="max-h-52 overflow-y-auto overscroll-contain-scroll rounded-lg border border-border bg-canvas p-2.5 space-y-2"
							>
								{#if editCategoryId !== ''}
									<div class="pb-1.5 border-b border-border">
										<button
											type="button"
											data-testid="tx-detail-category-clear"
											disabled={saving || deleting}
											onclick={() => void handleSelectCategoryAndClose('')}
											class="rounded-full border border-border bg-surface px-2.5 py-0.5 text-[11px] font-medium text-ink-secondary hover:text-ink-primary hover:bg-surface-hover disabled:opacity-50"
										>
											Uncategorized
										</button>
									</div>
								{/if}

								{#if filteredSuggestions.length > 0}
									<div class="space-y-1">
										<span class="block text-[10px] font-semibold uppercase tracking-wider text-accent-pop">
											Suggested
										</span>
										<div class="flex flex-wrap gap-1.5">
											{#each filteredSuggestions as sug (sug.categoryId ?? sug.plannedIncomeId ?? sug.name)}
												<button
													type="button"
													data-testid="tx-detail-suggestion-chip"
													disabled={saving || deleting}
													onclick={() => void handleApplySuggestion(sug)}
													class="inline-flex items-center gap-1 rounded-full border border-accent-pop/40 bg-accent-tint/70 px-2.5 py-0.5 text-[11px] font-semibold text-ink-primary hover:bg-accent-tint disabled:opacity-50"
												>
													<span>{sug.name}</span>
													{#if sug.reason}
														<span class="text-[10px] font-normal text-ink-secondary">· {sug.reason}</span>
													{/if}
												</button>
											{/each}
										</div>
									</div>
								{/if}

								{#if filteredGroups.length === 0 && !showIncomeSection && filteredSuggestions.length === 0}
									<p class="text-[11px] text-ink-muted py-1 text-center">No matching categories</p>
								{:else}
									{#if showIncomeSection}
										<div class="space-y-1">
											<p class="text-[10px] font-semibold uppercase tracking-wider text-ink-muted">
												Income
											</p>
											<div class="flex flex-wrap gap-1.5">
												{#each filteredIncomes as inc (inc.id)}
													{@const val = `income:${inc.id}`}
													<button
														type="button"
														data-testid="tx-detail-income-option"
														disabled={saving || deleting}
														onclick={() => void handleSelectCategoryAndClose(val)}
														class="rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors disabled:opacity-50 {editCategoryId === val
															? 'border-status-good bg-status-good-bg text-status-good font-semibold'
															: 'border-border bg-surface text-ink-primary hover:bg-surface-hover'}"
													>
														{inc.name}
													</button>
												{/each}
											</div>
										</div>
									{/if}

									{#each filteredGroups as [grp, cats] (grp)}
										<div class="space-y-1">
											<p class="text-[10px] font-semibold uppercase tracking-wider text-ink-muted">
												{grp}
											</p>
											<div class="flex flex-wrap gap-1.5">
												{#each cats as cat (cat.id)}
													<button
														type="button"
														data-testid="tx-detail-category-option"
														disabled={saving || deleting}
														onclick={() => void handleSelectCategoryAndClose(cat.id)}
														class="rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors disabled:opacity-50 {editCategoryId === cat.id
															? 'border-accent-pop bg-accent-tint text-accent-pop font-semibold'
															: 'border-border bg-surface text-ink-primary hover:bg-surface-hover'}"
													>
														{cat.name}
													</button>
												{/each}
											</div>
										</div>
									{/each}

									{#if isExpenseTx && !qCat && !showIncomeInPicker && incomes.length > 0 && !transaction.plannedIncomeId}
										<div class="pt-0.5">
											<button
												type="button"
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
						{#if selectedDebtPayoffCategory}
							<p
								data-testid="tx-detail-debt-category-hint"
								class="text-[11px] text-status-warn bg-status-warn-bg border border-status-warn/30 rounded-lg px-2.5 py-1.5"
							>
								Assigning a card credit to its own debt-payoff category makes category math behave
								oddly. Use <strong>Apply as debt reduction</strong> for statement credits or rewards,
								or the original spending category for merchant refunds.
							</p>
						{/if}
					{/if}

					{#if !isQueued}
						<div>
							<div class="flex items-center justify-between mb-1">
								<label for="tx-detail-budget-month" class="block text-[11px] font-medium text-ink-secondary">
									Budget Month
								</label>
								{#if editBudgetMonth && editBudgetMonth !== transaction.transactionDate.slice(0, 7)}
									<button
										type="button"
										data-testid="tx-detail-reset-budget-month"
										onclick={() => (editBudgetMonth = transaction.transactionDate.slice(0, 7))}
										class="text-[10px] font-medium text-accent-pop hover:underline"
									>
										Reset to tx date ({transaction.transactionDate.slice(0, 7)})
									</button>
								{/if}
							</div>
							<input
								id="tx-detail-budget-month"
								data-testid="tx-detail-budget-month"
								type="month"
								bind:value={editBudgetMonth}
								class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
							/>
							{#if editBudgetMonth && editBudgetMonth !== transaction.transactionDate.slice(0, 7)}
								<div
									data-testid="tx-detail-budget-month-warning"
									class="mt-1.5 rounded-lg border border-status-warn/40 bg-status-warn-bg px-2.5 py-1.5 text-[11px] text-status-warn"
								>
									Date mismatch: transaction date is {formatDate(transaction.transactionDate)}, but it will count toward the <strong>{editBudgetMonth}</strong> budget.
								</div>
							{/if}
						</div>
					{/if}

					<div>
						<label for="tx-detail-notes" class="block text-[11px] font-medium text-ink-secondary mb-1">
							Notes
						</label>
						<input
							id="tx-detail-notes"
							type="text"
							placeholder="Optional note..."
							bind:value={editNotes}
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-xs text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
						/>
					</div>

					<div class="flex items-center justify-between gap-2 pt-1">
						{#if !isQueued && !transaction.isTransfer && !isOffBudget && onCreateRule}
							<button
								type="button"
								data-testid="tx-detail-create-rule-btn"
								onclick={() => onCreateRule(transaction)}
								class="px-3 py-2 rounded-lg border border-border bg-surface text-xs font-medium text-accent-pop hover:bg-surface-hover transition-colors"
							>
								Create Rule
							</button>
						{:else}
							<span></span>
						{/if}
						<button
							type="submit"
							disabled={saving || deleting || !editMerchant.trim()}
							class="px-4 py-2 rounded-lg bg-accent-primary text-accent-primary-text text-xs font-semibold hover:opacity-90 disabled:opacity-50 transition-opacity"
						>
							{saving ? 'Saving...' : 'Save Changes'}
						</button>
					</div>
				</form>
			{/if}

			{#if canApplyDebtReduction}
				<div
					data-testid="tx-detail-debt-reduction-section"
					class="rounded-xl border border-accent-pop/30 bg-accent-tint/30 p-3 space-y-2"
				>
					<p class="text-[11px] text-ink-secondary">
						This is a credit on your debt-paydown card. If it is a statement credit or points
						redemption, apply it as a <strong>debt reduction</strong>: it lowers the card balance but
						does not count toward your monthly cash payment target. (Merchant refunds should stay in
						their original spending category.)
					</p>
					<button
						type="button"
						data-testid="tx-detail-apply-debt-reduction-btn"
						disabled={saving || deleting}
						onclick={() => void handleApplyDebtReduction()}
						class="px-2.5 py-1.5 rounded-lg bg-accent-primary text-accent-primary-text text-[11px] font-semibold hover:opacity-90 disabled:opacity-50"
					>
						Apply as debt reduction
					</button>
				</div>
			{/if}

			{#if canUndoDebtReduction}
				<div
					data-testid="tx-detail-debt-credit-section"
					class="rounded-xl border border-border bg-subtle/40 p-3 flex items-center justify-between gap-2"
				>
					<p class="text-[11px] text-ink-secondary">
						Applied as a balance-only debt reduction. It reduces the card balance but does not count
						toward your monthly cash payment target.
					</p>
					<button
						type="button"
						data-testid="tx-detail-undo-debt-reduction-btn"
						disabled={saving || deleting}
						onclick={() => void handleUndoDebtReduction()}
						class="shrink-0 px-2.5 py-1.5 rounded-lg border border-border bg-surface text-[11px] font-medium text-ink-primary hover:bg-surface-hover disabled:opacity-50"
					>
						Undo
					</button>
				</div>
			{/if}

			{#if !isQueued && !readOnly && !isOffBudget}
				{#if transaction.isTransfer && onUnlinkTransfer}
					<div class="rounded-xl border border-border bg-subtle/40 p-3 flex items-center justify-between gap-2">
						<p class="text-[11px] text-ink-secondary">
							{transaction.isSyntheticTransfer
								? 'Auto-created Venmo pass-through transfer leg ($0 budget impact).'
								: 'Paired as an internal transfer ($0 budget impact).'}
						</p>
						<button
							type="button"
							data-testid="tx-detail-unlink-transfer-btn"
							disabled={saving || deleting}
							onclick={() => void handleDetailUnlinkTransfer()}
							class="shrink-0 px-2.5 py-1.5 rounded-lg border border-border bg-surface text-[11px] font-medium text-ink-primary hover:bg-surface-hover disabled:opacity-50"
						>
							Unlink Transfer
						</button>
					</div>
				{:else if !transaction.isTransfer && onLinkTransfer}
					<div class="rounded-xl border border-border bg-subtle/40 p-3 space-y-2">
						<div class="flex items-center justify-between gap-2">
							<p class="text-[11px] text-ink-secondary">
								Pair this transaction as an internal transfer (e.g., Checking ↔ Venmo).
							</p>
							<button
								type="button"
								data-testid="tx-detail-link-transfer-btn"
								disabled={saving || deleting}
								onclick={() => void toggleTransferPanel()}
								class="shrink-0 px-2.5 py-1.5 rounded-lg border border-border bg-surface text-[11px] font-medium text-ink-primary hover:bg-surface-hover disabled:opacity-50"
							>
								{transferPanelOpen ? 'Close' : 'Link as Transfer'}
							</button>
						</div>
						{#if transferPanelOpen}
							{@const otherAccounts = accounts.filter((a) => a.isOnBudget && a.id !== transaction.accountId)}
							{#if loadingTransferCandidates}
								<p class="text-[11px] text-ink-secondary">Finding transfer candidates...</p>
							{:else if transferCandidates.length > 0}
								<div class="space-y-1">
									{#each transferCandidates as cand (cand.id)}
										<button
											type="button"
											disabled={saving}
											onclick={() => void handleDetailLinkTransfer({ counterpartTransactionId: cand.id })}
											class="w-full flex items-center justify-between rounded-lg border border-border bg-surface px-2.5 py-1.5 text-left text-xs hover:bg-surface-hover"
										>
											<span class="truncate">{cand.merchantClean || cand.merchantRaw} ({cand.transactionDate})</span>
											<span class="font-mono font-semibold ml-2">
												{cand.amount >= 0 ? `+$${cand.amount.toFixed(2)}` : `-$${Math.abs(cand.amount).toFixed(2)}`}
											</span>
										</button>
									{/each}
								</div>
							{/if}
							{#if otherAccounts.length > 0}
								<div class="flex items-center gap-2 pt-1">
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
										disabled={saving || !transferTargetAccountId}
										onclick={() => void handleDetailLinkTransfer({ targetAccountId: transferTargetAccountId })}
										class="rounded-lg bg-accent-primary text-accent-primary-text px-2.5 py-1 text-[11px] font-semibold hover:opacity-90 disabled:opacity-40"
									>
										Link Pass-Through
									</button>
								</div>
							{/if}
						{/if}
					</div>
				{/if}
			{/if}

			{#if !isQueued && onUpdateTransaction && (transaction.reviewIgnored || isToReviewTransaction(transaction, new Map(account ? [[account.id, account]] : [])))}
				<div class="rounded-xl border border-border bg-subtle/40 p-3 flex items-center justify-between gap-2">
					<p class="text-[11px] text-ink-secondary">
						{#if transaction.reviewIgnored}
							This transaction is ignored from <strong>To Review</strong>.
						{:else}
							Ignore this transaction to remove it from <strong>To Review</strong> without categorizing it.
						{/if}
					</p>
					<button
						type="button"
						data-testid="tx-detail-ignore-review-btn"
						disabled={saving || deleting}
						onclick={() => void handleToggleIgnoreReview()}
						class="shrink-0 px-2.5 py-1.5 rounded-lg border border-border bg-surface text-[11px] font-medium text-ink-primary hover:bg-surface-hover transition-colors disabled:opacity-50"
					>
						{transaction.reviewIgnored ? 'Include in review' : 'Ignore from review'}
					</button>
				</div>
			{/if}

			{#if onDeleteTransaction}
				<div class="pt-1">
					{#if confirmDelete}
						<div class="rounded-xl border border-status-danger/40 bg-status-danger-bg p-3 space-y-2">
							<p class="text-xs text-status-danger font-medium">
								Delete this transaction? This cannot be undone.
							</p>
							<div class="flex items-center justify-end gap-2">
								<button
									type="button"
									disabled={deleting}
									onclick={() => (confirmDelete = false)}
									class="px-3 py-1.5 rounded-lg border border-border bg-surface text-xs text-ink-secondary hover:text-ink-primary"
								>
									Cancel
								</button>
								<button
									type="button"
									data-testid="tx-detail-confirm-delete"
									disabled={deleting}
									onclick={() => void handleDeleteConfirmed()}
									class="px-3 py-1.5 rounded-lg bg-status-danger text-accent-primary-text text-xs font-semibold hover:opacity-90 disabled:opacity-50"
								>
									{deleting ? 'Deleting...' : 'Confirm Delete'}
								</button>
							</div>
						</div>
					{:else}
						<button
							type="button"
							data-testid="tx-detail-delete-btn"
							onclick={() => (confirmDelete = true)}
							class="w-full px-3 py-2 rounded-lg border border-status-danger/40 text-xs font-medium text-status-danger hover:bg-status-danger-bg transition-colors"
						>
							Delete Transaction
						</button>
					{/if}
				</div>
			{/if}
		{/if}
	</div>
</div>

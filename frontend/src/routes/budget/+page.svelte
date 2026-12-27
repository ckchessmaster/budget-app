<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import {
		closeMonthBudget,
		copyMonthBudget,
		deleteCategory,
		fetchCCDebtInterlocks,
		fetchMonthBudget,
		fetchSpendRecommendations,
		reopenMonthBudget,
		setDeficitDeferral,
		undoReallocation,
		undoReallocationBatch,
		updateCategory,
		updateGroupMetadata,
		updateMonthlyPlanned
	} from '$lib/api/budget';
	import {
		applySimilarCategorization,
		fetchCategorizationRulesStatus,
		fetchCategorizationSuggestions
	} from '$lib/api/categorization';
	import { fetchPlaidStatus, type PlaidItemView } from '$lib/api/plaid';
	import {
		dismissPrivacyDeclined,
		fetchPrivacyDeclined,
		fetchPrivacyStatus
	} from '$lib/api/privacy';
	import { fetchReceipts } from '$lib/api/receipts';
	import type { PrivacyDeclinedNotice } from '$lib/types/privacy';
	import { fetchBankSyncStatus } from '$lib/api/simplefin';
	import {
		bulkUpdateTransactions,
		createTransaction,
		deleteTransaction,
		fetchAccounts,
		fetchAllTransactions,
		fetchSolvencyReport,
		ignoreReviewBefore,
		linkTransactionAsTransfer,
		mergePendingTransaction,
		replaceTransactionSplits,
		unlinkTransactionTransfer,
		updateTransaction
	} from '$lib/api/transactions';
	import PlaidSetupModal from '$lib/components/accounts/PlaidSetupModal.svelte';
	import PrivacyCardDrawer from '$lib/components/settings/PrivacyCardDrawer.svelte';
	import RuleModal from '$lib/components/settings/RuleModal.svelte';
	import BudgetHeader from '$lib/components/budget/BudgetHeader.svelte';
	import BudgetMovesModal from '$lib/components/budget/BudgetMovesModal.svelte';
	import { fetchDebtPaydown } from '$lib/api/insights';
	import type { LinkedDebtPaydownItem } from '$lib/types/insights';
	import CategorizationUndoToast from '$lib/components/budget/CategorizationUndoToast.svelte';
	import CategoryFocusPills, {
		FOCUS_ALL,
		FOCUS_INCOME
	} from '$lib/components/budget/CategoryFocusPills.svelte';
	import CategoryGroupCard from '$lib/components/budget/CategoryGroupCard.svelte';
	import CategoryGroupModal from '$lib/components/budget/CategoryGroupModal.svelte';
	import CategoryModal from '$lib/components/budget/CategoryModal.svelte';
	import CCInterlockBanner from '$lib/components/budget/CCInterlockBanner.svelte';
	import CCInterlockModal from '$lib/components/budget/CCInterlockModal.svelte';
	import CatchUpModal, { type CatchUpMode } from '$lib/components/budget/CatchUpModal.svelte';
	import CloseMonthModal from '$lib/components/budget/CloseMonthModal.svelte';
	import CoverDrawer from '$lib/components/budget/CoverDrawer.svelte';
	import IncomeCard from '$lib/components/budget/IncomeCard.svelte';
	import IncomeModal from '$lib/components/budget/IncomeModal.svelte';
	import MoveMonthConfirmModal from '$lib/components/budget/MoveMonthConfirmModal.svelte';
	import PendingAlertsBanner from '$lib/components/budget/PendingAlertsBanner.svelte';
	import RecommendationBanner from '$lib/components/budget/RecommendationBanner.svelte';
	import TransactionDetailCard from '$lib/components/budget/TransactionDetailCard.svelte';
	import TransactionsDrawer from '$lib/components/budget/TransactionsDrawer.svelte';
	import TransactionsPanel from '$lib/components/budget/TransactionsPanel.svelte';
	import { BudgetLocalDB, type OfflineTransaction } from '$lib/offline/db';
	import {
		flushOfflineQueue,
		registerOnlineSyncListener,
		requestBackgroundSync
	} from '$lib/offline/sync';
	import { auth } from '$lib/stores/auth.svelte';
	import { demo } from '$lib/stores/demo.svelte';
	import { navBadges } from '$lib/stores/navBadges.svelte';
	import { workspace } from '$lib/stores/workspace.svelte';
	import type {
		BudgetReallocation,
		CategoryBudget,
		CCDebtInterlock,
		CreateCategoryPayload,
		InlineActivityItem,
		MonthBudgetDetails,
		SpendRecommendation
	} from '$lib/types/budget';
	import type {
		ApplySimilarPayload,
		CategorizationSuggestion,
		CreateRulePayload
	} from '$lib/types/categorization';
	import type {
		AccountItem,
		BulkTransactionPayload,
		BulkTransactionResult,
		ReplaceSplitsPayload,
		SolvencyReport,
		TransactionItemModel,
		TransactionStatusFilter,
		UpdateTransactionPayload
	} from '$lib/types/transaction';
	import { GROUP_COLOR_PALETTE, getGroupColor } from '$lib/utils/budgetColors';
	import { deriveAssignedInflows, sumAssignedInflows } from '$lib/utils/budgetInflows';
	import { ensureSuggestionsForSelected } from '$lib/utils/lazySuggestions';
	import {
		buildUndoLabel,
		buildUndoPatch,
		hasCategoryAssignmentChanged,
		type CategorizationUndoEntry,
		type TransactionCategorySnapshot
	} from '$lib/utils/categorizationUndo';
	import {
		buildMoveToMonthPatch,
		effectiveBudgetMonth,
		isCatchUpTransaction,
		isCategorizableTransaction,
		isMoveMonthPromptSkippedToday,
		isToReviewTransaction,
		mapOfflineQueuedToTransactions,
		skipMoveMonthPromptToday
	} from '$lib/utils/transactionReview';

	function defaultMonth(): string {
		const now = new Date();
		return `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}`;
	}

	let currentMonth = $derived.by(() => {
		const q = page.url.searchParams.get('month');
		if (q && /^\d{4}-\d{2}$/.test(q)) return q;
		return defaultMonth();
	});

	let localDB = new BudgetLocalDB();
	let loadSeq = 0;
	let hasAutoFlushedOnBoot = false;

	let budgetData = $state<MonthBudgetDetails | null>(null);
	let transactions = $state<TransactionItemModel[]>([]);
	let toReviewTransactions = $state<TransactionItemModel[]>([]);
	let queuedTransactions = $state<OfflineTransaction[]>([]);
	let accounts = $state<AccountItem[]>([]);
	let linkedDebtItems = $state<LinkedDebtPaydownItem[]>([]);
	let solvency = $state<SolvencyReport | null>(null);
	let recommendations = $state<SpendRecommendation[]>([]);
	let suggestionsByTxId = $state<Record<string, CategorizationSuggestion[]>>({});
	// Ledger of transactions already lazy-fetched by id this session; cleared whenever
	// the bulk cache is replaced so a month change can refetch the selected transaction.
	const lazySuggestionRequested = new Set<string>();
	let orphanedRulesCount = $state(0);
	let unreviewedReceiptsCount = $state(0);
	let pendingCloseMonth = $state<string | null>(null);
	let closingMonthTarget = $state<string | null>(null);
	let reopeningMonth = $state(false);
	let confirmReopen = $state(false);
	let selectedCopyMonth = $state('');
	let copyingMonth = $state(false);

	// Undo toast for the most recent categorization action (latest action replaces it).
	let undoEntry = $state<CategorizationUndoEntry | null>(null);
	let undoingCategorization = $state(false);
	let undoError = $state<string | null>(null);

	let isMonthReadOnly = $derived(workspace.isReadOnly || Boolean(budgetData?.isClosed));

	let isRuleModalOpen = $state(false);
	let ruleModalPrefill = $state<Partial<CreateRulePayload> | null>(null);
	let plaidLoginRequiredItems = $state<PlaidItemView[]>([]);
	let plaidReconnectModalOpen = $state(false);
	let plaidReconnectItem = $state<PlaidItemView | null>(null);

	let isLoading = $state(false);
	let syncing = $state(false);
	let errorMsg = $state('');
	let isOffline = $state(typeof navigator !== 'undefined' ? !navigator.onLine : false);

	// Layout & panel state
	let isMobileDrawerOpen = $state(false);
	let mobileMoreOpen = $state(false);
	let mobileMoreEl = $state<HTMLDivElement | null>(null);
	let lastUrlPanel = $state<string | null>(null);
	// Status filter requested via the pending-alerts banner CTA or a /budget?filter=dropped deep
	// link (e.g. from a Web Push notification). Forwarded to the transactions panels.
	let requestedStatusFilter = $state<TransactionStatusFilter | undefined>(undefined);

	let displayMode = $state<'remaining' | 'spent'>('remaining');
	let activeCategoryFilterId = $state<string | null>(null);
	let activeFocusGroup = $state<string>(FOCUS_ALL);

	// Modals & Drawers
	let coverCategoryId = $state<string | null>(null);
	let isMovesModalOpen = $state(false);
	let isInterlockModalOpen = $state(false);
	let monthInterlocks = $state<CCDebtInterlock[]>([]);
	let isQuickIncomeModalOpen = $state(false);
	let updatingDeferral = $state(false);
	let isCategoryModalOpen = $state(false);
	let editingCategory = $state<CategoryBudget | null>(null);
	let modalDefaultGroup = $state('Essentials');
	let isGroupModalOpen = $state(false);
	let editingGroupName = $state<string | null>(null);
	let editingGroupColorIndex = $state(0);
	let draggingCategoryId = $state<string | null>(null);
	let draggingGroupName = $state<string | null>(null);
	let draggingTxId = $state<string | null>(null);
	let organizeMode = $state(false);
	let collapsedGroups = $state<Record<string, boolean>>({});
	let reorderAnnouncement = $state('');
	let announceTimer: ReturnType<typeof setTimeout> | null = null;
	let selectedTransactionId = $state<string | null>(null);
	let detailOpenSplitMode = $state(false);
	let isDesktop = $state(
		typeof window !== 'undefined' ? window.matchMedia('(min-width: 1024px)').matches : true
	);
	let mobileDetailDialogEl = $state<HTMLDialogElement | null>(null);
	let isCatchUpModalOpen = $state(false);
	let privacyConnected = $state(false);
	let privacyDeclinedNotices = $state<PrivacyDeclinedNotice[]>([]);
	let privacyCardDrawerOpen = $state(false);
	let privacyCardPrefill = $state<{
		memo: string;
		categoryId: string | null;
		spendLimitDollars: number | null;
	}>({ memo: '', categoryId: null, spendLimitDollars: null });

	async function loadPrivacyInfo() {
		try {
			const st = await fetchPrivacyStatus();
			privacyConnected = Boolean(st.connected && st.is_enabled);
			if (privacyConnected && st.show_declined_in_catchup) {
				privacyDeclinedNotices = await fetchPrivacyDeclined();
			} else {
				privacyDeclinedNotices = [];
			}
		} catch {
			privacyConnected = false;
			privacyDeclinedNotices = [];
		}
	}

	async function handleDismissDeclined(id: string) {
		try {
			await dismissPrivacyDeclined(id);
			privacyDeclinedNotices = privacyDeclinedNotices.filter((n) => n.id !== id);
		} catch {
			// non-fatal
		}
	}
	let catchUpModalMode = $state<CatchUpMode>('intro');
	let hasAutoPromptedCatchUp = $state(false);
	let pendingMoveDrop = $state<{
		tx: TransactionItemModel;
		fromMonth: string;
		targetType: 'category' | 'income';
		targetId: string;
		targetLabel: string;
	} | null>(null);
	let isSubmittingMoveDrop = $state(false);

	$effect(() => {
		const panelParam = page.url.searchParams.get('panel');
		if (panelParam !== lastUrlPanel) {
			lastUrlPanel = panelParam;
			if (panelParam === 'transactions') {
				isMobileDrawerOpen = true;
			}
		}
		// Deep link from the pending-alerts banner or a Web Push notification:
		// /budget?panel=transactions&filter=dropped opens the panel on the dropped filter.
		const filterParam = page.url.searchParams.get('filter');
		if (filterParam === 'dropped') {
			requestedStatusFilter = 'dropped';
			isMobileDrawerOpen = true;
		}
	});

	function isNetworkError(err: unknown): boolean {
		return (typeof navigator !== 'undefined' && !navigator.onLine) || err instanceof TypeError;
	}

	async function loadFromOfflineCache(month: string, seq: number) {
		isOffline = true;
		recommendations = [];
		suggestionsByTxId = {};
		lazySuggestionRequested.clear();
		const [cachedAccts, cachedCats, cachedSnapshot] = await Promise.all([
			localDB.getCachedAccounts(),
			localDB.getCachedCategories(month),
			localDB.getCachedBudgetSnapshot(month).catch(() => undefined)
		]);
		if (seq !== loadSeq) return;

		accounts = cachedAccts.map((a) => ({
			id: a.id,
			name: a.name,
			type: a.type as AccountItem['type'],
			currentBalance: a.currentBalance,
			isOnBudget: a.isOnBudget,
			cardMode: (a.cardMode as AccountItem['cardMode']) ?? 'PAY_IN_FULL',
			aprPercentage: 0,
			externalAccountId: null,
			initialDebtBaseline: (a as Partial<AccountItem>).initialDebtBaseline ?? 0,
			statementDueDay: (a as Partial<AccountItem>).statementDueDay ?? null,
			debtPayoffCategoryId: (a as Partial<AccountItem>).debtPayoffCategoryId ?? null
		}));

		if (!budgetData && (cachedCats.length > 0 || cachedSnapshot)) {
			const sortedCats = [...cachedCats].sort((a, b) => (a.sortOrder ?? 0) - (b.sortOrder ?? 0));
			budgetData = {
				summary: cachedSnapshot?.summary ?? {
					yearMonth: `${month}-01`,
					totalIncomeExpected: 0,
					rolloverAdjustment: 0,
					totalAllocated: 0,
					readyToAssign: 0,
					totalSpentCleared: 0,
					totalSpentPending: 0,
					isUnbalanced: false
				},
				categories: sortedCats.map((c, idx) => ({
					id: c.id,
					name: c.name,
					groupName: c.groupName,
					rolloverMode: 'SWEEP',
					sweepTargetCategoryId: null,
					targetAmount: null,
					targetDate: null,
					targetCadence: 'NONE',
					sortOrder: c.sortOrder ?? idx,
					originalPlanned: c.originalPlanned ?? 0,
					effectiveTarget: c.effectiveTarget ?? 0,
					spentCleared: c.spentCleared ?? 0,
					spentPending: c.spentPending ?? 0,
					remaining: c.remaining
				})),
				incomes: cachedSnapshot?.incomes ?? []
			};
		}
	}

	async function loadWorkspace(month: string, silent = false, scope: 'full' | 'transactions' = 'full') {
		const seq = ++loadSeq;
		await auth.ready();
		if (!auth.isAuthenticated && !auth.canAccessOffline) {
			void goto('/login');
			return;
		}
		if (!silent) {
			isLoading = true;
		}
		errorMsg = '';

		try {
			const workspaceId = demo.workspaceId || undefined;
			let pending = await localDB.getPendingQueue(workspaceId);
			if (seq !== loadSeq) return;
			queuedTransactions = pending;

			if ((typeof navigator !== 'undefined' && !navigator.onLine) || !auth.isAuthenticated) {
				await loadFromOfflineCache(month, seq);
				return;
			}

			isOffline = false;
			if (!hasAutoFlushedOnBoot && pending.length > 0) {
				hasAutoFlushedOnBoot = true;
				await flushOfflineQueue(localDB, undefined, undefined, { workspaceId }).catch(() => null);
				pending = await localDB.getPendingQueue(workspaceId);
				if (seq !== loadSeq) return;
				queuedTransactions = pending;
			}

			const [budgetRes, txRes, toReviewRes, acctsRes, solvRes, sugRes] = await Promise.all([
				fetchMonthBudget(month),
				fetchAllTransactions({ month }).catch(() => ({ items: [], total: 0 })),
				fetchAllTransactions({ toReview: true }).catch(() => ({ items: [], total: 0 })),
				fetchAccounts().catch(() => []),
				fetchSolvencyReport().catch(() => null),
				fetchCategorizationSuggestions(month).catch(() => ({}))
			]);
			if (seq !== loadSeq) return;

			if (scope === 'full') {
				const [recsRes, rulesStatus, plaidRes, receiptsRes, debtPaydownRes, interlocksRes] = await Promise.all([
					fetchSpendRecommendations(month).catch(() => []),
					fetchCategorizationRulesStatus().catch(() => ({ orphanedCount: 0 })),
					fetchPlaidStatus().catch(() => null),
					fetchReceipts({ status: ['ORPHANED', 'MATCHED_SINGLE', 'MATCHED_MULTI'], limit: 100 }).catch(() => null),
					fetchDebtPaydown({ preset: '6M' }).catch(() => null),
					fetchCCDebtInterlocks(month).catch(() => [])
				]);
				if (seq !== loadSeq) return;

				linkedDebtItems = debtPaydownRes?.items ?? [];
				monthInterlocks = interlocksRes;
				plaidLoginRequiredItems = plaidRes && !plaidRes.is_demo
					? plaidRes.items.filter((it) => it.status === 'login_required')
					: [];
				recommendations = recsRes;
				orphanedRulesCount = rulesStatus.orphanedCount;
				unreviewedReceiptsCount = receiptsRes
					? receiptsRes.items.filter((r) => r.status === 'ORPHANED' || !r.splits_applied).length
					: 0;
				navBadges.setCounts(orphanedRulesCount, unreviewedReceiptsCount);
			}

			budgetData = budgetRes;
			transactions = txRes.items;
			toReviewTransactions = toReviewRes.items;
			accounts = acctsRes;
			solvency = solvRes;
			suggestionsByTxId = sugRes;
			// The bulk map only holds uncategorized / needs_review rows, so any lazy
			// per-transaction entries were just dropped; allow the selected transaction
			// to be refetched once below.
			lazySuggestionRequested.clear();
			confirmReopen = false;
			customGroupColors = budgetRes.groupMetadata?.groupColors ?? {};
			emptyGroups = budgetRes.groupMetadata?.emptyGroups ?? [];
			groupOrder = budgetRes.groupMetadata?.groupOrder ?? [];
			const copyChoices = (budgetRes.availableCopyMonths ?? []).filter((m) => m !== month);
			if (!selectedCopyMonth || !copyChoices.includes(selectedCopyMonth)) {
				selectedCopyMonth = copyChoices[0] ?? '';
			}

			if (!hasAutoPromptedCatchUp && !silent) {
				hasAutoPromptedCatchUp = true;
				const loadedAccountById = new Map(acctsRes.map((a) => [a.id, a]));
				if (txRes.items.some((tx) => isCatchUpTransaction(tx, loadedAccountById))) {
					catchUpModalMode = 'intro';
					isCatchUpModalOpen = true;
				}
			}

			await Promise.all([
				localDB.cacheAccounts(
					acctsRes.map((a) => ({
						id: a.id,
						name: a.name,
						type: a.type,
						currentBalance: a.currentBalance,
						isOnBudget: a.isOnBudget,
						cardMode: a.cardMode
					}))
				),
				localDB.cacheCategories(
					budgetRes.categories.map((c) => ({
						id: c.id,
						name: c.name,
						groupName: c.groupName,
						remaining: c.remaining,
						originalPlanned: c.originalPlanned,
						effectiveTarget: c.effectiveTarget,
						spentCleared: c.spentCleared,
						spentPending: c.spentPending,
						sortOrder: c.sortOrder
					})),
					month
				),
				localDB.cacheBudgetSnapshot({
					yearMonth: month,
					summary: budgetRes.summary,
					incomes: budgetRes.incomes,
					updatedAt: Date.now()
				})
			]);
		} catch (err: any) {
			if (seq !== loadSeq) return;
			if (isNetworkError(err)) {
				await loadFromOfflineCache(month, seq);
				return;
			}
			errorMsg = err?.message || 'Could not load budget workspace.';
		} finally {
			if (seq === loadSeq) {
				isLoading = false;
			}
		}
	}

	$effect(() => {
		const version = demo.dataVersion;
		const activeWS = workspace.activeWorkspaceId;
		const authed = auth.isAuthenticated;
		if (authed || auth.canAccessOffline) {
			void activeWS;
			void loadWorkspace(currentMonth, version > 0);
		}
	});

	onMount(() => {
		void loadPrivacyInfo();
		const stopListening = registerOnlineSyncListener(() => {
			void loadWorkspace(currentMonth, true);
		});
		const onOnline = () => {
			isOffline = false;
			void (async () => {
				if (!auth.isAuthenticated && auth.hasCachedSession) {
					await auth.tryRestoreSession();
				}
				if (auth.isAuthenticated) {
					await flushOfflineQueue(localDB, undefined, undefined, {
						workspaceId: demo.workspaceId || undefined
					}).catch(() => null);
					await loadWorkspace(currentMonth, true);
				}
			})();
		};
		const onOffline = () => {
			isOffline = true;
		};
		window.addEventListener('online', onOnline);
		window.addEventListener('offline', onOffline);

		const mql = window.matchMedia('(min-width: 1024px)');
		isDesktop = mql.matches;
		const onMediaChange = (e: MediaQueryListEvent) => {
			isDesktop = e.matches;
		};
		mql.addEventListener('change', onMediaChange);

		let removeDialogLightDismiss: (() => void) | null = null;
		if (mobileDetailDialogEl && !('closedBy' in HTMLDialogElement.prototype)) {
			const el = mobileDetailDialogEl;
			let pressedOutside = false;
			const isOutside = (e: PointerEvent) => {
				const r = el.getBoundingClientRect();
				return (
					e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom
				);
			};
			const onDown = (e: PointerEvent) => {
				pressedOutside = el.open && isOutside(e);
			};
			const onUp = (e: PointerEvent) => {
				if (pressedOutside && el.open && isOutside(e)) {
					el.close();
				}
				pressedOutside = false;
			};
			el.addEventListener('pointerdown', onDown);
			el.addEventListener('pointerup', onUp);
			removeDialogLightDismiss = () => {
				el.removeEventListener('pointerdown', onDown);
				el.removeEventListener('pointerup', onUp);
			};
		}

		return () => {
			stopListening();
			window.removeEventListener('online', onOnline);
			window.removeEventListener('offline', onOffline);
			mql.removeEventListener('change', onMediaChange);
			removeDialogLightDismiss?.();
			if (announceTimer) {
				clearTimeout(announceTimer);
			}
		};
	});

	let accountById = $derived(new Map(accounts.map((a) => [a.id, a])));
	let linkedDebtsByCategory = $derived.by(() => {
		const map = new Map<string, LinkedDebtPaydownItem[]>();
		for (const item of linkedDebtItems) {
			const list = map.get(item.categoryId);
			if (list) {
				list.push(item);
			} else {
				map.set(item.categoryId, [item]);
			}
		}
		return map;
	});

	let customGroupColors = $state<Record<string, number>>({});
	let emptyGroups = $state<string[]>([]);
	let groupOrder = $state<string[]>([]);

	function syncGroupMetadataToServer(next: {
		groupOrder: string[];
		groupColors: Record<string, number>;
		emptyGroups: string[];
	}) {
		if (isMonthReadOnly || isOffline || !auth.isAuthenticated) return;
		void updateGroupMetadata(currentMonth, next).catch(() => {});
	}

	function persistGroupColors(next: Record<string, number>) {
		customGroupColors = next;
		syncGroupMetadataToServer({
			groupOrder,
			groupColors: next,
			emptyGroups
		});
	}

	function persistEmptyGroups(next: string[]) {
		emptyGroups = next;
		syncGroupMetadataToServer({
			groupOrder,
			groupColors: customGroupColors,
			emptyGroups: next
		});
	}

	function persistGroupOrder(next: string[]) {
		groupOrder = next;
		syncGroupMetadataToServer({
			groupOrder: next,
			groupColors: customGroupColors,
			emptyGroups
		});
	}

	function announceReorder(message: string) {
		reorderAnnouncement = '';
		if (announceTimer) {
			clearTimeout(announceTimer);
		}
		announceTimer = setTimeout(() => {
			reorderAnnouncement = message;
			announceTimer = null;
		}, 100);
	}

	function handleChangeGroupColor(groupName: string, colorIndex: number) {
		persistGroupColors({ ...customGroupColors, [groupName]: colorIndex });
	}

	function categoryToUpdatePayload(
		cat: CategoryBudget,
		overrides: Partial<CreateCategoryPayload> = {}
	): CreateCategoryPayload {
		return {
			name: cat.name,
			group_name: cat.groupName,
			monthly_budget: cat.originalPlanned,
			rollover_mode: cat.rolloverMode,
			sweep_target_category_id: cat.sweepTargetCategoryId,
			held_in_account_id: cat.heldInAccountId ?? null,
			target_amount: cat.targetAmount,
			target_date: cat.targetDate,
			target_cadence: cat.targetCadence,
			sort_order: cat.sortOrder,
			is_essential: cat.isEssential,
			budget_alert_enabled: cat.budgetAlertEnabled,
			budget_alert_threshold_pct: cat.budgetAlertThresholdPct,
			year_month: currentMonth,
			...overrides
		};
	}

	async function handleSaveGroup(payload: {
		oldName: string | null;
		name: string;
		colorIndex: number;
	}) {
		const { oldName, name, colorIndex } = payload;

		if (oldName === null) {
			handleChangeGroupColor(name, colorIndex);
			const existsInDb = (budgetData?.categories ?? []).some((c) => c.groupName === name);
			if (!existsInDb && !emptyGroups.includes(name)) {
				persistEmptyGroups([...emptyGroups, name]);
			}
			const baseOrder = groupOrder.length > 0 ? groupOrder : allGroupNames;
			if (!baseOrder.includes(name)) {
				persistGroupOrder([...baseOrder, name]);
			}
			return;
		}

		const nextColors = { ...customGroupColors };
		if (oldName !== name) {
			delete nextColors[oldName];
		}
		nextColors[name] = colorIndex;
		persistGroupColors(nextColors);

		if (oldName !== name) {
			if (emptyGroups.includes(oldName)) {
				persistEmptyGroups(emptyGroups.map((g) => (g === oldName ? name : g)));
			}
			if (groupOrder.includes(oldName)) {
				persistGroupOrder(groupOrder.map((g) => (g === oldName ? name : g)));
			}
			if (oldName in collapsedGroups) {
				const nextCollapsed = { ...collapsedGroups };
				nextCollapsed[name] = nextCollapsed[oldName];
				delete nextCollapsed[oldName];
				collapsedGroups = nextCollapsed;
			}
			if (activeFocusGroup === oldName) {
				activeFocusGroup = name;
			}
			const targets = (budgetData?.categories ?? []).filter((c) => c.groupName === oldName);
			if (targets.length > 0) {
				await Promise.all(
					targets.map((cat) =>
						updateCategory(cat.id, categoryToUpdatePayload(cat, { group_name: name }))
					)
				);
				await loadWorkspace(currentMonth, true);
			}
		}
	}

	async function handleDeleteGroup(groupName: string) {
		const targets = (budgetData?.categories ?? []).filter((c) => c.groupName === groupName);
		if (targets.length > 0) {
			await Promise.all(targets.map((cat) => deleteCategory(cat.id, currentMonth)));
		}
		const nextEmpty = emptyGroups.filter((g) => g !== groupName);
		const nextOrder = groupOrder.filter((g) => g !== groupName);
		const nextColors = { ...customGroupColors };
		delete nextColors[groupName];

		emptyGroups = nextEmpty;
		groupOrder = nextOrder;
		customGroupColors = nextColors;

		if (groupName in collapsedGroups) {
			const nextCollapsed = { ...collapsedGroups };
			delete nextCollapsed[groupName];
			collapsedGroups = nextCollapsed;
		}
		if (activeFocusGroup === groupName) {
			activeFocusGroup = FOCUS_ALL;
		}
		if (!isMonthReadOnly && !isOffline && auth.isAuthenticated) {
			await updateGroupMetadata(currentMonth, {
				groupOrder: nextOrder,
				groupColors: nextColors,
				emptyGroups: nextEmpty
			}).catch(() => {});
		}
		await loadWorkspace(currentMonth, true);
	}

	let groupedCategories = $derived.by(() => {
		const groups = new Map<string, CategoryBudget[]>();
		const dbSorted = [...(budgetData?.categories ?? [])].sort((a, b) => a.sortOrder - b.sortOrder);
		for (const cat of dbSorted) {
			const list = groups.get(cat.groupName) ?? [];
			list.push(cat);
			groups.set(cat.groupName, list);
		}
		for (const list of groups.values()) {
			list.sort((a, b) => a.sortOrder - b.sortOrder);
		}

		const orderedNames = Array.from(groups.keys());
		for (const emptyName of emptyGroups) {
			if (groups.has(emptyName)) continue;
			groups.set(emptyName, []);
			const targetOrderIdx = groupOrder.indexOf(emptyName);
			if (targetOrderIdx === -1) {
				orderedNames.push(emptyName);
				continue;
			}
			const insertAt = orderedNames.findIndex((existing) => {
				const existingIdx = groupOrder.indexOf(existing);
				return existingIdx !== -1 && existingIdx > targetOrderIdx;
			});
			if (insertAt === -1) {
				orderedNames.push(emptyName);
			} else {
				orderedNames.splice(insertAt, 0, emptyName);
			}
		}

		return orderedNames.map((groupName, idx) => ({
			groupName,
			cats: groups.get(groupName) ?? [],
			color: getGroupColor(groupName, customGroupColors[groupName] ?? idx)
		}));
	});

	let allGroupNames = $derived(groupedCategories.map((g) => g.groupName));

	$effect(() => {
		if (isMonthReadOnly) return;
		const dbGroups = new Set((budgetData?.categories ?? []).map((c) => c.groupName));
		if (emptyGroups.some((g) => dbGroups.has(g))) {
			persistEmptyGroups(emptyGroups.filter((g) => !dbGroups.has(g)));
		}
	});

	async function persistOrderedCategories(orderedCats: CategoryBudget[]) {
		if (!budgetData) return;
		const prevById = new Map(budgetData.categories.map((c) => [c.id, c]));
		const normalized = orderedCats.map((c, idx) => ({ ...c, sortOrder: idx }));
		const changed = normalized.filter((c) => {
			const prev = prevById.get(c.id);
			return !prev || prev.sortOrder !== c.sortOrder || prev.groupName !== c.groupName;
		});
		if (changed.length === 0) return;

		budgetData = { ...budgetData, categories: normalized };
		try {
			await Promise.all(
				changed.map((cat) => updateCategory(cat.id, categoryToUpdatePayload(cat)))
			);
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to save category order.';
			await loadWorkspace(currentMonth, true);
		}
	}

	function preserveEmptiedSourceGroupOptimistically(draggedId: string, sourceGroup: string, targetGroup: string) {
		if (!budgetData || sourceGroup === targetGroup) return;
		const sourceStillHasItems = budgetData.categories.some(
			(c) => c.id !== draggedId && c.groupName === sourceGroup
		);
		if (!sourceStillHasItems) {
			if (groupOrder.length === 0) {
				groupOrder = groupedCategories.map((g) => g.groupName);
			}
			if (!emptyGroups.includes(sourceGroup)) {
				emptyGroups = [...emptyGroups, sourceGroup];
			}
		}
	}

	async function handleReorderCategory(
		draggedId: string,
		targetId: string,
		position: 'before' | 'after'
	) {
		if (!budgetData || draggedId === targetId) return;
		const dragged = budgetData.categories.find((c) => c.id === draggedId);
		const target = budgetData.categories.find((c) => c.id === targetId);
		if (!dragged || !target) return;

		preserveEmptiedSourceGroupOptimistically(draggedId, dragged.groupName, target.groupName);

		const updatedDragged: CategoryBudget = { ...dragged, groupName: target.groupName };
		const nextGroups = groupedCategories.map((g) => {
			const withoutDragged = g.cats.filter((c) => c.id !== draggedId);
			if (g.groupName !== target.groupName) {
				return withoutDragged;
			}
			const targetIdx = withoutDragged.findIndex((c) => c.id === targetId);
			if (targetIdx === -1) {
				return [...withoutDragged, updatedDragged];
			}
			const insertAt = position === 'after' ? targetIdx + 1 : targetIdx;
			const next = [...withoutDragged];
			next.splice(insertAt, 0, updatedDragged);
			return next;
		});

		await persistOrderedCategories(nextGroups.flat());
		announceReorder(`Moved ${dragged.name} ${position} ${target.name}`);
	}

	async function handleMoveCategoryToGroup(draggedId: string, targetGroupName: string) {
		if (!budgetData) return;
		const dragged = budgetData.categories.find((c) => c.id === draggedId);
		if (!dragged || dragged.groupName === targetGroupName) return;

		preserveEmptiedSourceGroupOptimistically(draggedId, dragged.groupName, targetGroupName);

		const updatedDragged: CategoryBudget = { ...dragged, groupName: targetGroupName };
		const nextGroups = groupedCategories.map((g) => {
			const withoutDragged = g.cats.filter((c) => c.id !== draggedId);
			if (g.groupName === targetGroupName) {
				return [...withoutDragged, updatedDragged];
			}
			return withoutDragged;
		});

		await persistOrderedCategories(nextGroups.flat());
		announceReorder(`Moved ${dragged.name} to ${targetGroupName}`);
	}

	async function handleMoveCategoryStep(categoryId: string, direction: 'up' | 'down') {
		if (!budgetData) return;
		const group = groupedCategories.find((g) => g.cats.some((c) => c.id === categoryId));
		if (!group) return;
		const idx = group.cats.findIndex((c) => c.id === categoryId);
		const swapIdx = direction === 'up' ? idx - 1 : idx + 1;
		if (swapIdx < 0 || swapIdx >= group.cats.length) return;
		const movedItem = group.cats[idx];

		const nextGroups = groupedCategories.map((g) => {
			if (g.groupName !== group.groupName) return g.cats;
			const next = [...g.cats];
			const [moved] = next.splice(idx, 1);
			next.splice(swapIdx, 0, moved);
			return next;
		});

		await persistOrderedCategories(nextGroups.flat());
		announceReorder(
			`Moved ${movedItem.name} ${direction} to position ${swapIdx + 1} of ${group.cats.length} in ${group.groupName}`
		);
	}

	async function handleReorderGroup(
		draggedGroupName: string,
		targetGroupName: string,
		position: 'before' | 'after'
	) {
		if (!budgetData || draggedGroupName === targetGroupName) return;
		const draggedGroup = groupedCategories.find((g) => g.groupName === draggedGroupName);
		if (!draggedGroup) return;

		const withoutDragged = groupedCategories.filter((g) => g.groupName !== draggedGroupName);
		const targetIdx = withoutDragged.findIndex((g) => g.groupName === targetGroupName);
		if (targetIdx === -1) return;

		const insertAt = position === 'after' ? targetIdx + 1 : targetIdx;
		const nextGroups = [...withoutDragged];
		nextGroups.splice(insertAt, 0, draggedGroup);

		persistGroupOrder(nextGroups.map((g) => g.groupName));
		await persistOrderedCategories(nextGroups.flatMap((g) => g.cats));
		announceReorder(`Moved category ${draggedGroupName} ${position} ${targetGroupName}`);
	}

	async function handleMoveGroupStep(groupName: string, direction: 'up' | 'down') {
		if (!budgetData) return;
		const idx = groupedCategories.findIndex((g) => g.groupName === groupName);
		if (idx === -1) return;
		const swapIdx = direction === 'up' ? idx - 1 : idx + 1;
		if (swapIdx < 0 || swapIdx >= groupedCategories.length) return;

		const nextGroups = [...groupedCategories];
		const [moved] = nextGroups.splice(idx, 1);
		nextGroups.splice(swapIdx, 0, moved);

		persistGroupOrder(nextGroups.map((g) => g.groupName));
		await persistOrderedCategories(nextGroups.flatMap((g) => g.cats));
		announceReorder(
			`Moved category ${groupName} ${direction} to position ${swapIdx + 1} of ${nextGroups.length}`
		);
	}

	function toggleGroupCollapsed(groupName: string) {
		collapsedGroups = { ...collapsedGroups, [groupName]: !collapsedGroups[groupName] };
	}

	let allGroupsCollapsed = $derived(
		groupedCategories.length > 0 && groupedCategories.every((g) => Boolean(collapsedGroups[g.groupName]))
	);

	function toggleAllGroupsCollapsed() {
		const nextVal = !allGroupsCollapsed;
		const next: Record<string, boolean> = {};
		for (const g of groupedCategories) {
			next[g.groupName] = nextVal;
		}
		collapsedGroups = next;
	}

	function toggleOrganizeMode() {
		const next = !organizeMode;
		organizeMode = next;
		if (next) {
			activeFocusGroup = FOCUS_ALL;
		} else {
			collapsedGroups = {};
		}
	}

	let focusGroupNames = $derived(groupedCategories.map((g) => g.groupName));

	let effectiveFocusGroup = $derived(
		activeFocusGroup === FOCUS_ALL ||
			activeFocusGroup === FOCUS_INCOME ||
			focusGroupNames.includes(activeFocusGroup)
			? activeFocusGroup
			: FOCUS_ALL
	);

	let visibleGroupedCategories = $derived.by(() => {
		if (effectiveFocusGroup === FOCUS_ALL) return groupedCategories;
		if (effectiveFocusGroup === FOCUS_INCOME) return [];
		return groupedCategories.filter((g) => g.groupName === effectiveFocusGroup);
	});

	let visibleRecommendations = $derived.by(() => {
		if (isOffline || effectiveFocusGroup === FOCUS_INCOME) return [];
		if (effectiveFocusGroup === FOCUS_ALL) return recommendations;
		const visibleCategoryIds = new Set(
			visibleGroupedCategories.flatMap((g) => g.cats.map((c) => c.id))
		);
		return recommendations.filter((r) => visibleCategoryIds.has(r.categoryId));
	});

	let transactionsByCategory = $derived.by(() => {
		const map = new Map<string, InlineActivityItem[]>();
		const pushItem = (catId: string, item: InlineActivityItem) => {
			const list = map.get(catId) ?? [];
			list.push(item);
			map.set(catId, list);
		};

		for (const tx of transactions) {
			if (tx.isTransfer) continue;
			const acct = accountById.get(tx.accountId);
			if (acct && !acct.isOnBudget) continue;
			const merchant = tx.merchantClean?.trim() || tx.merchantRaw;
			const accountName = tx.accountName || acct?.name || 'Account';

			if (tx.splits && tx.splits.length > 0) {
				for (const split of tx.splits) {
					if (!split.categoryId) continue;
					pushItem(split.categoryId, {
						id: `${tx.id}:${split.id}`,
						transactionId: tx.id,
						date: tx.transactionDate,
						merchant,
						accountName,
						amount: split.amount,
						status: tx.status,
						pendingDropped: tx.pendingDropped
					});
				}
			} else if (tx.categoryId) {
				pushItem(tx.categoryId, {
					id: tx.id,
					transactionId: tx.id,
					date: tx.transactionDate,
					merchant,
					accountName,
					amount: tx.amount,
					status: tx.status,
					pendingDropped: tx.pendingDropped
				});
			}
		}

		for (const q of queuedTransactions) {
			if (!q.transactionDate.startsWith(currentMonth) || !q.categoryId) continue;
			const acct = accountById.get(q.accountId);
			if (acct && !acct.isOnBudget) continue;
			pushItem(q.categoryId, {
				id: q.localId,
				transactionId: q.localId,
				date: q.transactionDate,
				merchant: q.merchantRaw,
				accountName: acct?.name || 'Offline',
				amount: q.amount,
				status: 'PENDING'
			});
		}

		return map;
	});

	let inflowTransactions = $derived(deriveAssignedInflows(transactions, accountById));

	let selectedTransaction = $derived.by(() => {
		if (!selectedTransactionId) return null;
		const offlineMapped = mapOfflineQueuedToTransactions(queuedTransactions, currentMonth);
		return (
			[...offlineMapped, ...transactions, ...toReviewTransactions].find(
				(tx) => tx.id === selectedTransactionId
			) ?? null
		);
	});

	// The bulk suggestions endpoint only covers uncategorized / needs_review rows, so
	// opening an already-categorized transaction's drawer lazily fetches its suggestions
	// by id (once per transaction, best-effort).
	$effect(() => {
		ensureSuggestionsForSelected(
			currentMonth,
			selectedTransaction,
			() => suggestionsByTxId,
			(next) => {
				suggestionsByTxId = next;
			},
			lazySuggestionRequested
		);
	});

	$effect(() => {
		if (!mobileDetailDialogEl) return;
		if (!isDesktop && selectedTransaction !== null) {
			if (!mobileDetailDialogEl.open) {
				mobileDetailDialogEl.showModal();
			}
		} else if (mobileDetailDialogEl.open) {
			mobileDetailDialogEl.close();
		}
	});

	let targetCategory = $derived.by(() => {
		if (!coverCategoryId || !budgetData) return null;
		const found = budgetData.categories.find((c) => c.id === coverCategoryId);
		if (!found) return null;
		return {
			id: found.id,
			name: found.name,
			remaining: found.remaining,
			originalPlanned: found.originalPlanned,
			rolloverMode: found.rolloverMode
		};
	});

	let availableDonors = $derived.by(() => {
		if (!budgetData) return [];
		return budgetData.categories
			.filter((c) => c.id !== coverCategoryId && c.remaining > 0)
			.map((c) => ({
				id: c.id,
				name: c.name,
				available: c.remaining,
				rolloverMode: c.rolloverMode,
				heldInAccountName: c.heldInAccountId ? (accountById.get(c.heldInAccountId)?.name ?? null) : null
			}));
	});

	let reallocationsByCategory = $derived.by(() => {
		const map = new Map<string, BudgetReallocation[]>();
		for (const r of budgetData?.reallocations ?? []) {
			const toList = map.get(r.toCategoryId) ?? [];
			toList.push(r);
			map.set(r.toCategoryId, toList);
			if (r.fromCategoryId) {
				const fromList = map.get(r.fromCategoryId) ?? [];
				fromList.push(r);
				map.set(r.fromCategoryId, fromList);
			}
		}
		return map;
	});

	let deficitGrewSinceDeferral = $derived(
		Boolean(
			budgetData?.deficitDeferredAt &&
				budgetData?.deficitPreview &&
				budgetData.deficitDeferredAmount != null &&
				budgetData.deficitPreview.totalDeficit > budgetData.deficitDeferredAmount + 0.005
		)
	);
	let effectiveDeficitDeferred = $derived(
		Boolean(budgetData?.deficitDeferredAt) && !deficitGrewSinceDeferral
	);

	let receivedInflows = $derived(sumAssignedInflows(inflowTransactions));

	let allToReviewPool = $derived.by(() => {
		const seen = new Set<string>();
		const out: TransactionItemModel[] = [];
		for (const tx of [...toReviewTransactions, ...transactions]) {
			if (!seen.has(tx.id)) {
				seen.add(tx.id);
				out.push(tx);
			}
		}
		return out;
	});

	let toReviewCount = $derived.by(() => {
		const offlineMapped = mapOfflineQueuedToTransactions(queuedTransactions, currentMonth);
		let count = 0;
		for (const tx of [...offlineMapped, ...allToReviewPool]) {
			if (isToReviewTransaction(tx, accountById)) {
				count++;
			}
		}
		return count;
	});

	let catchUpItems = $derived(
		allToReviewPool.filter((tx) => isCatchUpTransaction(tx, accountById))
	);

	let modalCatchUpItems = $derived.by(() =>
		catchUpItems.length > 0
			? catchUpItems
			: allToReviewPool.filter(
					(tx) =>
						isToReviewTransaction(tx, accountById) &&
						isCategorizableTransaction(tx, accountById)
				)
	);

	function fmtMoney(n: number): string {
		return Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
	}

	function handleMonthChange(nextMonth: string) {
		void goto(`/budget?month=${nextMonth}`, {
			replaceState: false,
			keepFocus: true,
			noScroll: true
		});
	}

	function openEditCategory(catId: string) {
		const found = budgetData?.categories.find((c) => c.id === catId) ?? null;
		editingCategory = found;
		modalDefaultGroup = found?.groupName ?? 'Essentials';
		isCategoryModalOpen = true;
	}

	function openNewCategoryInGroup(groupName: string) {
		editingCategory = null;
		modalDefaultGroup = groupName;
		isCategoryModalOpen = true;
	}

	function openNewGroup() {
		editingGroupName = null;
		editingGroupColorIndex = groupedCategories.length % GROUP_COLOR_PALETTE.length;
		isGroupModalOpen = true;
	}

	function openEditGroup(groupName: string) {
		const idx = groupedCategories.findIndex((g) => g.groupName === groupName);
		editingGroupName = groupName;
		editingGroupColorIndex = customGroupColors[groupName] ?? (idx >= 0 ? idx : 0);
		isGroupModalOpen = true;
	}

	function handleSelectTransaction(txId: string, opts?: { openSplit?: boolean }) {
		selectedTransactionId = txId;
		detailOpenSplitMode = Boolean(opts?.openSplit);
		if (!isDesktop) {
			isMobileDrawerOpen = false;
		}
	}

	async function handleUpdatePlanned(catId: string, newPlanned: number) {
		await updateMonthlyPlanned(catId, currentMonth, newPlanned);
		await loadWorkspace(currentMonth, true);
	}

	function categoryLabelById(catId: string | null | undefined): string | null {
		if (!catId) return null;
		return budgetData?.categories.find((c) => c.id === catId)?.name ?? null;
	}

	function incomeLabelById(incomeId: string | null | undefined): string | null {
		if (!incomeId) return null;
		return budgetData?.incomes.find((i) => i.id === incomeId)?.name ?? null;
	}

	/**
	 * Captures the pre-mutation categorization state of a transaction for the undo
	 * toast. Must be called BEFORE the mutation: categorizing usually moves the row
	 * out of the To Review list, so the prior state is gone from the stores after.
	 */
	function captureCategorySnapshot(txId: string): TransactionCategorySnapshot | null {
		const queuedItem = queuedTransactions.find((q) => q.localId === txId);
		if (queuedItem) {
			return {
				txId,
				isQueued: true,
				prevCategoryId: queuedItem.categoryId,
				prevPlannedIncomeId: null,
				prevBudgetMonth: null,
				budgetMonthChanged: false,
				merchantLabel: queuedItem.merchantRaw
			};
		}
		const tx = [...transactions, ...toReviewTransactions].find((t) => t.id === txId) ?? null;
		if (!tx) return null;
		return {
			txId,
			isQueued: false,
			prevCategoryId: tx.categoryId,
			prevPlannedIncomeId: tx.plannedIncomeId ?? null,
			prevBudgetMonth: tx.budgetMonth ?? null,
			budgetMonthChanged: false,
			merchantLabel: tx.merchantClean?.trim() || tx.merchantRaw
		};
	}

	/** Records the latest categorization action as the active undo entry. */
	function recordCategorizationUndo(
		snapshots: TransactionCategorySnapshot[],
		opts: { verb: 'categorize' | 'assign'; targetLabel: string | null }
	) {
		if (snapshots.length === 0) return;
		undoEntry = {
			id: crypto.randomUUID(),
			label: buildUndoLabel({
				verb: opts.verb,
				count: snapshots.length,
				merchantLabel: snapshots.length === 1 ? snapshots[0].merchantLabel : null,
				targetLabel: opts.targetLabel
			}),
			snapshots
		};
		undoError = null;
	}

	async function handleUndoCategorization() {
		const entry = undoEntry;
		if (!entry || undoingCategorization) return;
		undoingCategorization = true;
		undoError = null;
		let failed = false;
		for (const snap of entry.snapshots) {
			const patch = buildUndoPatch(snap);
			try {
				if (snap.isQueued) {
					await localDB.updateQueuedTransaction(snap.txId, {
						categoryId: patch.categoryId ?? null,
						syncStatus: 'QUEUED'
					});
				} else {
					await updateTransaction(snap.txId, patch);
				}
			} catch {
				// Keep going: a bulk undo that fails partway still needs the reload so
				// the UI matches the server, and the toast surfaces the error.
				failed = true;
			}
		}
		queuedTransactions = await localDB.getPendingQueue(demo.workspaceId || undefined);
		await loadWorkspace(currentMonth, true, 'transactions');
		undoingCategorization = false;
		if (failed) {
			undoError = 'Could not undo. Please try again.';
		} else if (undoEntry?.id === entry.id) {
			undoEntry = null;
		}
	}

	// A pending undo must never cross a workspace switch.
	$effect(() => {
		const activeWS = workspace.activeWorkspaceId;
		void activeWS;
		undoEntry = null;
		undoError = null;
		undoingCategorization = false;
	});

	async function handleCategorizeTransaction(txId: string, categoryId: string | null) {
		const snapshot = captureCategorySnapshot(txId);
		const changed =
			Boolean(snapshot) && (snapshot?.prevCategoryId ?? null) !== (categoryId ?? null);
		const queuedItem = queuedTransactions.find((q) => q.localId === txId);
		if (queuedItem) {
			await localDB.updateQueuedTransaction(txId, {
				categoryId,
				syncStatus: 'QUEUED'
			});
			queuedTransactions = await localDB.getPendingQueue(demo.workspaceId || undefined);
		} else {
			await updateTransaction(
				txId,
				categoryId ? { categoryId } : { clearCategory: true }
			);
			await loadWorkspace(currentMonth, true, 'transactions');
		}
		if (changed && snapshot) {
			recordCategorizationUndo([snapshot], {
				verb: 'categorize',
				targetLabel: categoryLabelById(categoryId)
			});
		}
	}

	async function handleAssignTransactionToIncome(txId: string, incomeId: string | null) {
		const snapshot = captureCategorySnapshot(txId);
		const changed =
			Boolean(snapshot) &&
			(snapshot?.prevPlannedIncomeId ?? null) !== (incomeId ?? null);
		await updateTransaction(
			txId,
			incomeId ? { plannedIncomeId: incomeId, clearCategory: true } : { clearPlannedIncome: true }
		);
		await loadWorkspace(currentMonth, true, 'transactions');
		if (changed && snapshot) {
			recordCategorizationUndo([snapshot], {
				verb: 'assign',
				targetLabel: incomeLabelById(incomeId)
			});
		}
	}

	async function executeDropToTarget(
		tx: TransactionItemModel,
		targetType: 'category' | 'income',
		targetId: string,
		moveToCurrentMonth: boolean
	) {
		const monthPatch = moveToCurrentMonth ? buildMoveToMonthPatch(tx, currentMonth) : {};
		const targetPatch =
			targetType === 'category'
				? { categoryId: targetId }
				: { plannedIncomeId: targetId, clearCategory: true };
		const snapshot = captureCategorySnapshot(tx.id);
		if (snapshot) {
			snapshot.budgetMonthChanged =
				monthPatch.budgetMonth !== undefined
					? monthPatch.budgetMonth !== snapshot.prevBudgetMonth
					: Boolean(monthPatch.clearBudgetMonth) && snapshot.prevBudgetMonth !== null;
		}
		await updateTransaction(tx.id, { ...targetPatch, ...monthPatch });
		await loadWorkspace(currentMonth, true, 'transactions');
		if (!snapshot) return;
		const assignmentChanged =
			targetType === 'category'
				? snapshot.prevCategoryId !== targetId
				: (snapshot.prevPlannedIncomeId ?? null) !== targetId ||
				  snapshot.prevCategoryId !== null;
		if (!assignmentChanged && !snapshot.budgetMonthChanged) return;
		recordCategorizationUndo([snapshot], {
			verb: targetType === 'category' ? 'categorize' : 'assign',
			targetLabel:
				targetType === 'category' ? categoryLabelById(targetId) : incomeLabelById(targetId)
		});
	}

	async function handleDropTransactionToCategory(txId: string, categoryId: string) {
		const tx = allToReviewPool.find((t) => t.id === txId) ?? null;
		if (tx && effectiveBudgetMonth(tx) < currentMonth) {
			if (isMoveMonthPromptSkippedToday()) {
				await executeDropToTarget(tx, 'category', categoryId, true);
				return;
			}
			const catName = budgetData?.categories.find((c) => c.id === categoryId)?.name ?? 'this category';
			pendingMoveDrop = {
				tx,
				fromMonth: effectiveBudgetMonth(tx),
				targetType: 'category',
				targetId: categoryId,
				targetLabel: catName
			};
			return;
		}
		await handleCategorizeTransaction(txId, categoryId);
	}

	async function handleDropTransactionToIncome(txId: string, incomeId: string) {
		const tx = allToReviewPool.find((t) => t.id === txId) ?? null;
		if (tx && effectiveBudgetMonth(tx) < currentMonth) {
			if (isMoveMonthPromptSkippedToday()) {
				await executeDropToTarget(tx, 'income', incomeId, true);
				return;
			}
			const incName = budgetData?.incomes.find((i) => i.id === incomeId)?.name ?? 'Income';
			pendingMoveDrop = {
				tx,
				fromMonth: effectiveBudgetMonth(tx),
				targetType: 'income',
				targetId: incomeId,
				targetLabel: incName
			};
			return;
		}
		await handleAssignTransactionToIncome(txId, incomeId);
	}

	async function handleConfirmMoveDrop(dontRemindToday: boolean) {
		if (!pendingMoveDrop || isSubmittingMoveDrop) return;
		isSubmittingMoveDrop = true;
		try {
			if (dontRemindToday) {
				skipMoveMonthPromptToday();
			}
			const drop = pendingMoveDrop;
			pendingMoveDrop = null;
			await executeDropToTarget(drop.tx, drop.targetType, drop.targetId, true);
		} finally {
			isSubmittingMoveDrop = false;
		}
	}

	async function handleUpdateTransaction(txId: string, payload: UpdateTransactionPayload) {
		const queuedItem = queuedTransactions.find((q) => q.localId === txId);
		if (queuedItem) {
			const snapshot = captureCategorySnapshot(txId);
			const patch: Parameters<BudgetLocalDB['updateQueuedTransaction']>[1] = {
				syncStatus: 'QUEUED'
			};
			if (payload.merchantClean !== undefined) patch.merchantRaw = payload.merchantClean;
			if (payload.userNotes !== undefined) patch.userNotes = payload.userNotes;
			if (payload.amount !== undefined) patch.amount = payload.amount;
			if (payload.clearCategory) {
				patch.categoryId = null;
			} else if (payload.categoryId !== undefined) {
				patch.categoryId = payload.categoryId;
			}
			await localDB.updateQueuedTransaction(txId, patch);
			queuedTransactions = await localDB.getPendingQueue(demo.workspaceId || undefined);
			if (snapshot && (snapshot.prevCategoryId ?? null) !== (patch.categoryId ?? null)) {
				recordCategorizationUndo([snapshot], {
					verb: 'categorize',
					targetLabel: categoryLabelById(patch.categoryId ?? null)
				});
			}
			return;
		}
		const snapshot = captureCategorySnapshot(txId);
		const changed = Boolean(
			snapshot &&
				hasCategoryAssignmentChanged(
					{
						categoryId: snapshot.prevCategoryId,
						plannedIncomeId: snapshot.prevPlannedIncomeId
					},
					payload
				)
		);
		await updateTransaction(txId, payload);
		await loadWorkspace(currentMonth, true, 'transactions');
		if (changed && snapshot) {
			const nextCategoryId = payload.clearCategory
				? null
				: payload.categoryId !== undefined
					? payload.categoryId
					: snapshot.prevCategoryId;
			const nextIncomeId = payload.clearPlannedIncome
				? null
				: payload.plannedIncomeId !== undefined
					? payload.plannedIncomeId
					: snapshot.prevPlannedIncomeId;
			recordCategorizationUndo([snapshot], {
				verb: nextIncomeId ? 'assign' : 'categorize',
				targetLabel: nextIncomeId
					? incomeLabelById(nextIncomeId)
					: categoryLabelById(nextCategoryId)
			});
		}
	}

	async function handleReplaceSplits(txId: string, payload: ReplaceSplitsPayload) {
		await replaceTransactionSplits(txId, payload);
		detailOpenSplitMode = false;
		await loadWorkspace(currentMonth, true, 'transactions');
	}

	async function handleApproveReview(txId: string) {
		await updateTransaction(txId, { approveReview: true });
		await loadWorkspace(currentMonth, true, 'transactions');
	}

	async function handleIgnoreReviewBefore(beforeMonth: string): Promise<number> {
		const res = await ignoreReviewBefore(beforeMonth);
		await loadWorkspace(currentMonth, true, 'transactions');
		return res.updated;
	}

	async function handleApplySimilar(payload: ApplySimilarPayload): Promise<number> {
		const count = await applySimilarCategorization(payload);
		await loadWorkspace(currentMonth, true, 'transactions');
		return count;
	}

	function handleCreateRuleFromTx(
		tx: TransactionItemModel,
		opts?: { categoryId?: string | null; plannedIncomeName?: string | null }
	) {
		const incomeName =
			opts?.plannedIncomeName ??
			(tx.plannedIncomeId
				? budgetData?.incomes.find((i) => i.id === tx.plannedIncomeId)?.name ?? null
				: null);
		ruleModalPrefill = {
			matchType: 'CONTAINS',
			merchantPattern: tx.merchantClean?.trim() || tx.merchantRaw,
			accountId: null,
			direction: 'ANY',
			categoryId: incomeName ? null : opts?.categoryId ?? tx.categoryId ?? null,
			plannedIncomeName: incomeName,
			applyNow: true
		};
		isRuleModalOpen = true;
	}

	async function queueTransactionLocally(payload: {
		accountId: string;
		amount: number;
		merchantRaw: string;
		categoryId: string | null;
		transactionDate: string;
	}) {
		const offlineTx: OfflineTransaction = {
			localId: `offline-${crypto.randomUUID()}`,
			workspaceId: demo.workspaceId || undefined,
			accountId: payload.accountId,
			amount: payload.amount,
			merchantRaw: payload.merchantRaw,
			categoryId: payload.categoryId,
			transactionDate: payload.transactionDate,
			syncStatus: 'QUEUED',
			createdAt: Date.now()
		};
		await localDB.queueTransaction(offlineTx);
		if (payload.categoryId && budgetData) {
			budgetData = {
				...budgetData,
				categories: budgetData.categories.map((c) =>
					c.id === payload.categoryId
						? { ...c, remaining: c.remaining + payload.amount }
						: c
				)
			};
			await localDB.cacheCategories(
				budgetData.categories.map((c) => ({
					id: c.id,
					name: c.name,
					groupName: c.groupName,
					remaining: c.remaining,
					originalPlanned: c.originalPlanned,
					effectiveTarget: c.effectiveTarget,
					spentCleared: c.spentCleared,
					spentPending: c.spentPending,
					sortOrder: c.sortOrder
				})),
				currentMonth
			);
		}
		await requestBackgroundSync();
		queuedTransactions = await localDB.getPendingQueue(demo.workspaceId || undefined);
	}

	async function handleCreateTransaction(payload: {
		accountId: string;
		amount: number;
		merchantRaw: string;
		categoryId: string | null;
		transactionDate: string;
	}) {
		if ((typeof navigator !== 'undefined' && !navigator.onLine) || !auth.isAuthenticated) {
			await queueTransactionLocally(payload);
			return;
		}

		try {
			await createTransaction({
				accountId: payload.accountId,
				totalAmount: payload.amount,
				merchantRaw: payload.merchantRaw,
				categoryId: payload.categoryId,
				transactionDate: payload.transactionDate
			});
		} catch (err) {
			if (isNetworkError(err)) {
				isOffline = true;
				await queueTransactionLocally(payload);
				return;
			}
			throw err;
		}
		await loadWorkspace(currentMonth, true, 'transactions');
	}

	async function handleDeleteTransaction(txId: string) {
		const queuedItem = queuedTransactions.find((q) => q.localId === txId);
		if (queuedItem) {
			await localDB.deleteQueuedTransaction(txId);
			queuedTransactions = await localDB.getPendingQueue(demo.workspaceId || undefined);
			if (selectedTransactionId === txId) {
				selectedTransactionId = null;
			}
			return;
		}
		await deleteTransaction(txId);
		await loadWorkspace(currentMonth, true, 'transactions');
	}

	async function handleBulkTransactionAction(
		payload: BulkTransactionPayload
	): Promise<BulkTransactionResult> {
		// Snapshot before the bulk write: categorizing removes rows from the review list.
		const snapshots =
			payload.action === 'categorize'
				? payload.transactionIds
						.map((id) => captureCategorySnapshot(id))
						.filter((s): s is TransactionCategorySnapshot => s !== null)
				: [];
		const res = await bulkUpdateTransactions(payload);
		if (
			payload.action === 'delete' &&
			selectedTransactionId &&
			payload.transactionIds.includes(selectedTransactionId)
		) {
			selectedTransactionId = null;
		}
		await loadWorkspace(currentMonth, true, 'transactions');
		if (payload.action === 'categorize' && res.processed > 0) {
			recordCategorizationUndo(snapshots, {
				verb: 'categorize',
				targetLabel: payload.clearCategory ? null : categoryLabelById(payload.categoryId ?? null)
			});
		}
		return res;
	}

	async function handleMergePendingTransaction(pendingId: string, targetId: string) {
		const merged = await mergePendingTransaction(pendingId, targetId);
		selectedTransactionId = merged.id;
		await loadWorkspace(currentMonth, true, 'transactions');
		const stillVisible = [...transactions, ...toReviewTransactions].some((t) => t.id === merged.id);
		if (!stillVisible) {
			selectedTransactionId = null;
		}
	}

	async function handleLinkTransfer(
		txId: string,
		payload: { counterpartTransactionId?: string; targetAccountId?: string }
	) {
		await linkTransactionAsTransfer(txId, payload);
		await loadWorkspace(currentMonth, true, 'transactions');
	}

	async function handleUnlinkTransfer(txId: string) {
		await unlinkTransactionTransfer(txId);
		await loadWorkspace(currentMonth, true, 'transactions');
	}

	function handleOpenPlaidReconnect(item: PlaidItemView) {
		plaidReconnectItem = item;
		plaidReconnectModalOpen = true;
	}

	async function handleSyncNow() {
		syncing = true;
		try {
			const flushed = await flushOfflineQueue(localDB, undefined, undefined, {
				workspaceId: demo.workspaceId || undefined
			});
			if (typeof navigator === 'undefined' || navigator.onLine) {
				await demo.triggerSyncAndPoll();
			}
			await loadWorkspace(currentMonth, true);
			// The replay is durable now, so an item can be refused for a reason only the
			// user can fix — a deleted account, a date that never parsed. Say which, rather
			// than leaving it sitting in the queue looking like it is still on its way.
			if (flushed.failedCount > 0) {
				const first = flushed.rejections.find((r) => !r.retryable);
				errorMsg = `${flushed.failedCount} queued transaction${flushed.failedCount === 1 ? '' : 's'} could not be saved${
					first ? ` (${first.reason})` : ''
				} and stayed in the queue for editing.`;
			}
		} catch (err: any) {
			errorMsg = err?.message || 'Sync failed.';
		} finally {
			syncing = false;
		}
	}

	function openCatchUpStack() {
		if (modalCatchUpItems.length > 0) {
			catchUpModalMode = 'stack';
			isCatchUpModalOpen = true;
		} else {
			isMobileDrawerOpen = true;
		}
	}

	async function handleCloseMonth(targetMonth: string, skipRollover = false) {
		if (closingMonthTarget) return;
		closingMonthTarget = targetMonth;
		errorMsg = '';
		try {
			const { workflowId } = await closeMonthBudget(targetMonth, { skipRollover });
			if (workflowId) {
				const deadline = Date.now() + 60_000;
				while (Date.now() < deadline) {
					const st = await fetchBankSyncStatus(workflowId);
					if (st.status === 'COMPLETED') break;
					if (st.status === 'FAILED') {
						throw new Error(st.last_error || 'Month-end rollover failed.');
					}
					await new Promise((resolve) => setTimeout(resolve, 600));
				}
			}
			pendingCloseMonth = null;
			await loadWorkspace(currentMonth, true);
		} catch (err: any) {
			pendingCloseMonth = null;
			errorMsg = err?.message || 'Failed to close month.';
		} finally {
			closingMonthTarget = null;
		}
	}

	async function handleReopenMonth() {
		if (reopeningMonth) return;
		reopeningMonth = true;
		errorMsg = '';
		try {
			await reopenMonthBudget(currentMonth);
			confirmReopen = false;
			await loadWorkspace(currentMonth, true);
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to reopen month.';
		} finally {
			reopeningMonth = false;
		}
	}

	async function handleCopyFromMonth() {
		if (!selectedCopyMonth || copyingMonth) return;
		copyingMonth = true;
		errorMsg = '';
		try {
			await copyMonthBudget(selectedCopyMonth, currentMonth);
			await loadWorkspace(currentMonth, true);
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to copy month budget.';
		} finally {
			copyingMonth = false;
		}
	}

	async function handleUndoReallocation(id: string) {
		errorMsg = '';
		try {
			await undoReallocation(id);
			await loadWorkspace(currentMonth, true);
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to undo budget move.';
		}
	}

	async function handleUndoReallocationBatch(batchId: string) {
		errorMsg = '';
		try {
			await undoReallocationBatch(batchId);
			await loadWorkspace(currentMonth, true);
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to undo budget moves.';
		}
	}

	async function handleSetDeficitDeferral(deferred: boolean) {
		if (updatingDeferral) return;
		updatingDeferral = true;
		errorMsg = '';
		try {
			await setDeficitDeferral(`${currentMonth}-01`, deferred);
			await loadWorkspace(currentMonth, true);
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to update deficit deferral.';
		} finally {
			updatingDeferral = false;
		}
	}
</script>

<svelte:window
	onclick={(e) => {
		if (mobileMoreOpen && mobileMoreEl && e.target instanceof Node && !mobileMoreEl.contains(e.target)) {
			mobileMoreOpen = false;
		}
	}}
/>

<BudgetHeader
	{currentMonth}
	summary={budgetData?.summary ?? null}
	{solvency}
	accountCount={accounts.length}
	{toReviewCount}
	{orphanedRulesCount}
	{unreviewedReceiptsCount}
	{isOffline}
	queuedCount={queuedTransactions.length}
	syncing={syncing || demo.syncStatus === 'running' || demo.syncStatus === 'retrying'}
	isDrawerOpen={isMobileDrawerOpen}
	movesCount={budgetData?.reallocations?.length ?? 0}
	onSyncNow={handleSyncNow}
	onMonthChange={handleMonthChange}
	onOpenCatchUp={openCatchUpStack}
	onOpenMoves={() => (isMovesModalOpen = true)}
	onToggleTransactionsDrawer={() => (isMobileDrawerOpen = !isMobileDrawerOpen)}
	onSignOut={() => {
		demo.resetOnLogout();
		void auth.logout();
	}}
/>

<div class="max-w-[1440px] mx-auto px-3 sm:px-6 py-4 sm:py-5">
	<!-- Hybrid 12-Column Split Grid: 8 cols Budget | 4 cols Sticky Transactions (lg+) -->
	<div class="grid grid-cols-1 lg:grid-cols-12 gap-6 items-start">
		<!-- Left/Main Column: Budget Canvas -->
		<div class="lg:col-span-8 space-y-4 sm:space-y-5 min-w-0">
			<div class="flex flex-wrap items-center justify-between gap-2.5 sm:gap-3">
				<div class="flex flex-wrap items-center gap-3 text-[13px] sm:text-sm text-ink-secondary">
					{#if budgetData?.summary}
						<span>
							Planned:
							<strong class="tabular-nums text-ink-primary">
								${fmtMoney(budgetData.summary.totalAllocated)}
							</strong>
						</span>
						<span>
							Spent:
							<strong class="tabular-nums text-ink-primary">
								${fmtMoney(budgetData.summary.totalSpentCleared + budgetData.summary.totalSpentPending)}
							</strong>
						</span>
						{#if budgetData.summary.isUnbalanced}
							<span class="rounded-full bg-status-danger-bg text-status-danger px-2.5 py-0.5 text-xs font-semibold">
								Overspent Categories
							</span>
						{/if}
					{/if}
				</div>

				{#if workspace.isReadOnly}
					<span
						data-testid="budget-readonly-badge"
						class="rounded-full bg-amber-100 text-amber-800 dark:bg-amber-500/20 dark:text-amber-300 px-2.5 py-1 text-xs font-semibold"
					>
						View-Only Workspace
					</span>
				{:else if budgetData?.isClosed}
					<span
						data-testid="budget-closed-badge"
						class="rounded-full bg-slate-200 text-slate-800 dark:bg-slate-700 dark:text-slate-200 px-2.5 py-1 text-xs font-semibold"
					>
						Closed &amp; Locked
					</span>
				{:else}
					{@const hasSecondaryActions =
						(budgetData?.reallocations?.length ?? 0) > 0 ||
						monthInterlocks.length > 0 ||
						(budgetData?.pendingInterlocks?.length ?? 0) > 0 ||
						(Boolean(budgetData?.isInitialized) && !isOffline) ||
						groupedCategories.length > 0}
					<div class="flex items-center gap-2">
						<!-- Desktop inline secondary actions -->
						<div class="hidden sm:flex flex-wrap items-center gap-2">
							{#if monthInterlocks.length > 0 || (budgetData?.pendingInterlocks?.length ?? 0) > 0}
								<button
									type="button"
									data-testid="budget-interlocks-btn"
									onclick={() => (isInterlockModalOpen = true)}
									class="rounded-xl border border-border bg-surface px-3 py-2 text-[13px] font-semibold text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
								>
									Card Debt{(budgetData?.pendingInterlocks?.length ?? 0) > 0
										? ` (${budgetData?.pendingInterlocks?.length})`
										: ''}
								</button>
							{/if}
							{#if (budgetData?.reallocations?.length ?? 0) > 0}
								<button
									type="button"
									data-testid="budget-moves-btn"
									onclick={() => (isMovesModalOpen = true)}
									class="rounded-xl border border-border bg-surface px-3 py-2 text-[13px] font-semibold text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
								>
									Moves ({budgetData?.reallocations?.length ?? 0})
								</button>
							{/if}
							{#if budgetData?.isInitialized && !isOffline}
								<button
									type="button"
									data-testid="close-month-btn"
									disabled={closingMonthTarget !== null}
									onclick={() => (pendingCloseMonth = currentMonth)}
									class="rounded-xl border border-border bg-surface px-3 py-2 text-[13px] font-semibold text-ink-secondary hover:bg-surface-hover hover:text-ink-primary disabled:opacity-50 transition-colors"
								>
									{closingMonthTarget === currentMonth ? 'Closing...' : 'Close & Roll Over'}
								</button>
							{/if}
							{#if groupedCategories.length > 0}
								<button
									type="button"
									data-testid="toggle-organize-btn"
									aria-pressed={organizeMode}
									onclick={toggleOrganizeMode}
									class="rounded-xl border px-3 py-2 text-[13px] font-semibold transition-colors {organizeMode
										? 'border-accent-pop bg-accent-tint text-accent-pop'
										: 'border-border bg-surface text-ink-secondary hover:bg-surface-hover hover:text-ink-primary'}"
								>
									{organizeMode ? 'Done' : 'Organize'}
								</button>
							{/if}
						</div>

						<!-- Mobile More menu for secondary actions -->
						{#if hasSecondaryActions}
							{#if organizeMode}
								<button
									type="button"
									onclick={toggleOrganizeMode}
									class="sm:hidden rounded-xl border border-accent-pop bg-accent-tint text-accent-pop px-3 py-2 text-[13px] font-semibold"
								>
									Done
								</button>
							{:else}
								<div bind:this={mobileMoreEl} class="relative sm:hidden">
									<button
										type="button"
										data-testid="budget-more-actions-btn"
										aria-haspopup="menu"
										aria-expanded={mobileMoreOpen}
										onclick={() => (mobileMoreOpen = !mobileMoreOpen)}
										class="inline-flex items-center gap-1 rounded-xl border border-border bg-surface px-3 py-2 text-[13px] font-semibold text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
									>
										<span>More</span>
										<svg class="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
											<path d="m6 9 6 6 6-6" />
										</svg>
									</button>
									{#if mobileMoreOpen}
										<div
											role="menu"
											class="absolute right-0 mt-1.5 w-48 rounded-xl border border-border bg-surface shadow-xl z-40 p-1.5 space-y-1"
										>
											{#if monthInterlocks.length > 0 || (budgetData?.pendingInterlocks?.length ?? 0) > 0}
												<button
													type="button"
													role="menuitem"
													onclick={() => {
														mobileMoreOpen = false;
														isInterlockModalOpen = true;
													}}
													class="w-full text-left rounded-lg px-3 py-2.5 text-sm font-medium text-ink-primary hover:bg-surface-hover"
												>
													Card Debt{(budgetData?.pendingInterlocks?.length ?? 0) > 0
														? ` (${budgetData?.pendingInterlocks?.length})`
														: ''}
												</button>
											{/if}
											{#if (budgetData?.reallocations?.length ?? 0) > 0}
												<button
													type="button"
													role="menuitem"
													onclick={() => {
														mobileMoreOpen = false;
														isMovesModalOpen = true;
													}}
													class="w-full text-left rounded-lg px-3 py-2.5 text-sm font-medium text-ink-primary hover:bg-surface-hover"
												>
													Moves ({budgetData?.reallocations?.length ?? 0})
												</button>
											{/if}
											{#if budgetData?.isInitialized && !isOffline}
												<button
													type="button"
													role="menuitem"
													disabled={closingMonthTarget !== null}
													onclick={() => {
														mobileMoreOpen = false;
														pendingCloseMonth = currentMonth;
													}}
													class="w-full text-left rounded-lg px-3 py-2.5 text-sm font-medium text-ink-primary hover:bg-surface-hover disabled:opacity-50"
												>
													{closingMonthTarget === currentMonth ? 'Closing...' : 'Close & Roll Over'}
												</button>
											{/if}
											{#if groupedCategories.length > 0}
												<button
													type="button"
													role="menuitem"
													onclick={() => {
														mobileMoreOpen = false;
														toggleOrganizeMode();
													}}
													class="w-full text-left rounded-lg px-3 py-2.5 text-sm font-medium text-ink-primary hover:bg-surface-hover"
												>
													Organize
												</button>
											{/if}
										</div>
									{/if}
								</div>
							{/if}
						{/if}

						<button
							type="button"
							data-testid="add-category-btn"
							onclick={openNewGroup}
							class="rounded-xl bg-accent-primary text-accent-primary-text px-3.5 py-2 text-[13px] font-semibold hover:opacity-90 transition-opacity"
						>
							+ Add Category
						</button>
					</div>
				{/if}
			</div>

			{#if budgetData?.isClosed}
				<div
					data-testid="closed-month-banner"
					class="rounded-xl border border-amber-300 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-500/10 px-4 py-3 flex flex-wrap items-center justify-between gap-3 text-xs text-amber-900 dark:text-amber-200"
				>
					<div>
						<p class="font-semibold">
							{currentMonth} is closed and locked.
						</p>
						<p class="text-[11px] opacity-90">
							Categories, planned amounts, and transactions in this month are read-only. You can still move uncategorized late transactions to an open month.
						</p>
					</div>
					{#if budgetData.canReopen && !workspace.isReadOnly && !isOffline}
						<div class="flex items-center gap-2 shrink-0">
							{#if confirmReopen}
								<button
									type="button"
									disabled={reopeningMonth}
									onclick={() => (confirmReopen = false)}
									class="rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs font-medium text-ink-secondary hover:text-ink-primary"
								>
									Cancel
								</button>
								<button
									type="button"
									data-testid="confirm-reopen-month-btn"
									disabled={reopeningMonth}
									onclick={() => void handleReopenMonth()}
									class="rounded-lg bg-amber-600 text-white px-3 py-1.5 text-xs font-semibold hover:bg-amber-500 disabled:opacity-50"
								>
									{reopeningMonth ? 'Reopening...' : 'Confirm Reopen'}
								</button>
							{:else}
								<button
									type="button"
									data-testid="reopen-month-btn"
									onclick={() => (confirmReopen = true)}
									class="rounded-lg border border-amber-400/60 bg-surface px-3 py-1.5 text-xs font-semibold text-amber-800 dark:text-amber-200 hover:bg-amber-100 dark:hover:bg-amber-500/20"
								>
									Reopen Month
								</button>
							{/if}
						</div>
					{/if}
				</div>
			{:else if budgetData?.closeablePriorMonth && !workspace.isReadOnly && !isOffline}
				<div
					data-testid="closeable-prior-month-banner"
					class="rounded-xl border border-accent-pop/30 bg-accent-tint px-4 py-3 flex flex-wrap items-center justify-between gap-3 text-xs"
				>
					<div>
						<p class="font-semibold text-ink-primary">
							{budgetData.closeablePriorMonth} hasn't been closed yet
						</p>
						<p class="text-[11px] text-ink-secondary">
							Close {budgetData.closeablePriorMonth} when you're ready to lock it and roll balances forward.
						</p>
					</div>
					<div class="flex items-center gap-2 shrink-0">
						<button
							type="button"
							onclick={() => handleMonthChange(budgetData!.closeablePriorMonth!)}
							class="rounded-lg border border-border bg-surface px-3 py-1.5 text-xs font-medium text-ink-secondary hover:text-ink-primary"
						>
							View {budgetData.closeablePriorMonth}
						</button>
						<button
							type="button"
							data-testid="close-prior-month-btn"
							disabled={closingMonthTarget !== null}
							onclick={() => (pendingCloseMonth = budgetData!.closeablePriorMonth!)}
							class="rounded-lg bg-accent-primary text-accent-primary-text px-3 py-1.5 text-xs font-semibold hover:opacity-90 disabled:opacity-50"
						>
							{closingMonthTarget === budgetData.closeablePriorMonth
								? 'Closing...'
								: `Close ${budgetData.closeablePriorMonth}`}
						</button>
					</div>
				</div>
			{/if}

			<div class="sr-only" aria-live="polite" role="status">{reorderAnnouncement}</div>

			{#if organizeMode && groupedCategories.length > 0}
				<div
					data-testid="organize-mode-banner"
					class="rounded-xl border border-accent-pop/30 bg-accent-tint px-3.5 py-2.5 flex flex-wrap items-center justify-between gap-2 text-xs"
				>
					<span class="text-ink-primary font-medium">
						Use the arrows to reorder categories and items, or pick a new category for an item.
					</span>
					<div class="flex items-center gap-2 shrink-0">
						<button
							type="button"
							data-testid="organize-collapse-all-btn"
							onclick={toggleAllGroupsCollapsed}
							class="rounded-lg border border-border bg-surface px-2.5 py-1 text-xs font-medium text-ink-primary hover:bg-surface-hover transition-colors"
						>
							{allGroupsCollapsed ? 'Expand All' : 'Collapse All'}
						</button>
						<button
							type="button"
							onclick={toggleOrganizeMode}
							class="rounded-lg bg-accent-primary text-accent-primary-text px-3 py-1 text-xs font-semibold hover:opacity-90 transition-opacity"
						>
							Done
						</button>
					</div>
				</div>
			{/if}

			{#if errorMsg}
				<div class="rounded-xl border border-status-danger bg-status-danger-bg p-4 text-xs text-status-danger">
					{errorMsg}
				</div>
			{/if}

			{#if !isMonthReadOnly && budgetData?.deficitPreview && (budgetData.deficitPreview.trueShortfall > 0.005 || budgetData.deficitPreview.totalCCDeficit > 0.005 || budgetData.deficitDeferredAt)}
				{@const preview = budgetData.deficitPreview}
				{@const isTrueShortfall = preview.trueShortfall > 0.005}
				<div
					data-testid="month-deficit-banner"
					class="rounded-xl border {effectiveDeficitDeferred
						? 'border-border bg-subtle/70'
						: isTrueShortfall
							? 'border-status-danger/35 bg-status-danger-bg/60'
							: 'border-status-warn/40 bg-status-warn-bg'} px-4 py-3 flex flex-wrap items-center justify-between gap-3 text-xs"
				>
					<div class="space-y-1">
						<p class="font-semibold {effectiveDeficitDeferred ? 'text-ink-primary' : isTrueShortfall ? 'text-status-danger' : 'text-status-warn'}">
							{#if deficitGrewSinceDeferral}
								Uncovered deficit increased to ${fmtMoney(preview.totalDeficit)} (was ${fmtMoney(budgetData.deficitDeferredAmount ?? 0)} when deferred)
							{:else if effectiveDeficitDeferred}
								Month-end deferral active for ${fmtMoney(preview.totalDeficit)} uncovered overspending
							{:else if isTrueShortfall}
								Over total budget by ${fmtMoney(preview.trueShortfall)} (${fmtMoney(preview.totalDeficit)} overspent across categories)
							{:else}
								${fmtMoney(preview.totalDeficit)} uncovered credit card overspending (${fmtMoney(preview.totalCashDeficit)} cash / ${fmtMoney(preview.totalCCDeficit)} card)
							{/if}
						</p>
						<p class="text-[11px] text-ink-secondary">
							{#if !isTrueShortfall && !effectiveDeficitDeferred && !deficitGrewSinceDeferral}
								Deferring avoids pulling from sinking funds until month-end rollover, when uncovered card spend becomes a Credit Card Debt Interlock.
							{:else}
								If closed as-is: -${fmtMoney(preview.totalCashDeficit)} deducted from next month's Left to Budget · ${fmtMoney(preview.totalCCDeficit)} Credit Card Debt Interlock.
							{/if}
						</p>
					</div>
					<div class="flex flex-wrap items-center gap-2 shrink-0">
						<button
							type="button"
							data-testid="banner-add-income-btn"
							onclick={() => (isQuickIncomeModalOpen = true)}
							class="rounded-lg border border-border bg-surface px-3 py-1.5 text-xs font-semibold text-ink-primary hover:bg-surface-hover transition-colors"
						>
							+ Add Income
						</button>
						{#if effectiveDeficitDeferred}
							<button
								type="button"
								data-testid="clear-deferral-btn"
								disabled={updatingDeferral}
								onclick={() => void handleSetDeficitDeferral(false)}
								class="rounded-lg border border-border bg-surface px-3 py-1.5 text-xs font-medium text-ink-secondary hover:text-ink-primary disabled:opacity-50 transition-colors"
							>
								Clear Deferral
							</button>
						{:else}
							<button
								type="button"
								data-testid="defer-month-btn"
								disabled={updatingDeferral}
								onclick={() => void handleSetDeficitDeferral(true)}
								class="rounded-lg border border-status-danger/40 bg-surface px-3 py-1.5 text-xs font-semibold text-status-danger hover:bg-surface-hover disabled:opacity-50 transition-colors"
							>
								{deficitGrewSinceDeferral ? 'Re-acknowledge' : 'Defer to Month-End'}
							</button>
						{/if}
					</div>
				</div>
			{/if}

			{#if isLoading && !budgetData}
				<div class="rounded-2xl border border-border bg-surface p-8 text-center text-sm text-ink-secondary">
					Loading {currentMonth} budget...
				</div>
			{:else}
				<CCInterlockBanner
					pendingInterlocks={budgetData?.pendingInterlocks ?? []}
					readOnly={isMonthReadOnly}
					onReview={() => (isInterlockModalOpen = true)}
				/>
				<PendingAlertsBanner
					onReviewDropped={() => {
						requestedStatusFilter = 'dropped';
						isMobileDrawerOpen = true;
					}}
				/>

				<CategoryFocusPills
					groups={focusGroupNames}
					selected={effectiveFocusGroup}
					onSelect={(value) => (activeFocusGroup = value)}
				/>

				<RecommendationBanner
					recommendations={visibleRecommendations}
					yearMonth={currentMonth}
					onApplied={() => void loadWorkspace(currentMonth, true)}
					onDismissed={(categoryId) => {
						recommendations = recommendations.map((r) =>
							r.categoryId === categoryId ? { ...r, shouldPrompt: false } : r
						);
					}}
				/>

				{#if effectiveFocusGroup === FOCUS_ALL || effectiveFocusGroup === FOCUS_INCOME}
					<div data-tip-anchor="budget-income">
						<IncomeCard
							yearMonth={`${currentMonth}-01`}
							incomes={budgetData?.incomes ?? []}
							receivedAmount={receivedInflows}
							{inflowTransactions}
							{selectedTransactionId}
							{draggingGroupName}
							{draggingTxId}
							readOnly={isMonthReadOnly}
							onSelectTransaction={handleSelectTransaction}
							onDropTransaction={isMonthReadOnly ? undefined : handleDropTransactionToIncome}
							onChanged={() => void loadWorkspace(currentMonth, true)}
						/>
					</div>
				{/if}

				{#if effectiveFocusGroup !== FOCUS_INCOME}
					{#if groupedCategories.length === 0}
						<div
							data-testid="empty-month-state"
							data-tip-anchor="budget-categories"
							class="rounded-2xl border border-border bg-surface p-8 text-center space-y-3"
						>
							{#if budgetData && budgetData.isInitialized === false}
								<p class="text-sm font-medium text-ink-primary">No budget set up for {currentMonth}</p>
								<p class="text-xs text-ink-secondary max-w-md mx-auto">
									This month has no budget set up yet. Copy an existing month's setup or add categories manually.
								</p>
								{#if !isMonthReadOnly && (budgetData.availableCopyMonths?.filter((m) => m !== currentMonth).length ?? 0) > 0}
									<div class="flex flex-wrap items-center justify-center gap-2 pt-2">
										<select
											aria-label="Source month to copy"
											bind:value={selectedCopyMonth}
											class="rounded-lg border border-border bg-canvas px-3 py-2 text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
										>
											{#each (budgetData.availableCopyMonths ?? []).filter((m) => m !== currentMonth) as srcM (srcM)}
												<option value={srcM}>Copy from {srcM}</option>
											{/each}
										</select>
										<button
											type="button"
											data-testid="copy-month-btn"
											disabled={copyingMonth || !selectedCopyMonth}
											onclick={() => void handleCopyFromMonth()}
											class="rounded-lg bg-accent-primary text-accent-primary-text px-3.5 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-50"
										>
											{copyingMonth ? 'Copying...' : 'Copy Budget'}
										</button>
									</div>
								{/if}
							{:else}
								<p class="text-sm font-medium text-ink-primary">No categories yet</p>
								<p class="text-xs text-ink-secondary">
									Click "+ Add Category" above to create a category, then add budget items inside it.
								</p>
							{/if}
						</div>
					{:else}
						<div data-tip-anchor="budget-categories" class="space-y-5">
							{#each visibleGroupedCategories as group, groupIdx (group.groupName)}
								<CategoryGroupCard
									groupName={group.groupName}
									yearMonth={currentMonth}
									color={group.color}
									categories={group.cats}
									{accountById}
									{linkedDebtsByCategory}
									{displayMode}
									{transactionsByCategory}
									{reallocationsByCategory}
									deficitDeferred={effectiveDeficitDeferred}
									{draggingCategoryId}
									{draggingGroupName}
									{draggingTxId}
									organizeMode={organizeMode && !isMonthReadOnly}
									readOnly={isMonthReadOnly}
									isCollapsed={Boolean(collapsedGroups[group.groupName])}
									isFirstGroup={groupIdx === 0}
									isLastGroup={groupIdx === visibleGroupedCategories.length - 1}
									availableGroups={allGroupNames}
									{selectedTransactionId}
									onToggleDisplayMode={() =>
										(displayMode = displayMode === 'remaining' ? 'spent' : 'remaining')}
									onCoverClick={(id) => (coverCategoryId = id)}
									onMoveClick={(id) => (coverCategoryId = id)}
									onEditClick={openEditCategory}
									onEditGroup={openEditGroup}
									onUpdatePlanned={handleUpdatePlanned}
									onUndoReallocation={handleUndoReallocation}
									onAddCategoryInGroup={openNewCategoryInGroup}
									onDropTransaction={handleDropTransactionToCategory}
									onChangeGroupColor={handleChangeGroupColor}
									onCategoryDragStart={(id) => (draggingCategoryId = id)}
									onCategoryDragEnd={() => (draggingCategoryId = null)}
									onReorderCategory={handleReorderCategory}
									onMoveCategoryToGroup={handleMoveCategoryToGroup}
									onMoveCategoryStep={handleMoveCategoryStep}
									onGroupDragStart={(name) => (draggingGroupName = name)}
									onGroupDragEnd={() => (draggingGroupName = null)}
									onReorderGroup={handleReorderGroup}
									onMoveGroupStep={handleMoveGroupStep}
									onToggleCollapse={toggleGroupCollapsed}
									onSelectTransaction={handleSelectTransaction}
								/>
							{/each}
						</div>
					{/if}
				{/if}
			{/if}
		</div>

		<!-- Right Column (Desktop lg+): Dedicated Sticky Transactions / Detail Panel -->
		<aside
			aria-label="Transactions"
			data-testid="desktop-transactions-panel"
			data-tip-anchor="budget-transactions"
			class="hidden lg:flex lg:col-span-4 lg:sticky lg:top-[6.75rem] xl:top-[4.75rem] flex-col rounded-2xl border border-border bg-surface shadow-sm overflow-hidden lg:h-[calc(100dvh-8rem)] xl:h-[calc(100dvh-6rem)]"
		>
			{#if selectedTransaction}
				<TransactionDetailCard
					variant="panel"
					transaction={selectedTransaction}
					account={accountById.get(selectedTransaction.accountId) ?? null}
					{accounts}
					categories={budgetData?.categories ?? []}
					incomes={budgetData?.incomes ?? []}
					suggestions={suggestionsByTxId[selectedTransaction.id] ?? []}
					initialSplitMode={detailOpenSplitMode}
					readOnly={isMonthReadOnly}
					canResolveDroppedInClosedMonth={!workspace.isReadOnly && Boolean(budgetData?.isClosed)}
					onClose={() => {
						selectedTransactionId = null;
						detailOpenSplitMode = false;
					}}
					onUpdateTransaction={handleUpdateTransaction}
					onReplaceSplits={handleReplaceSplits}
					onApproveReview={handleApproveReview}
					onCreateRule={handleCreateRuleFromTx}
					onDeleteTransaction={handleDeleteTransaction}
					onMergePending={handleMergePendingTransaction}
					onLinkTransfer={handleLinkTransfer}
					onUnlinkTransfer={handleUnlinkTransfer}
				/>
			{/if}

			<div class="flex-1 min-h-0 flex flex-col {selectedTransaction ? 'hidden' : ''}">
				<div class="px-4 py-3 border-b border-border bg-subtle flex items-center justify-between shrink-0">
					<h2 class="text-xs font-bold uppercase tracking-wider text-ink-primary">Transactions</h2>
					{#if toReviewCount > 0}
						<span class="inline-flex items-center justify-center min-w-[20px] h-5 px-1.5 rounded-full text-[11px] font-bold bg-accent-pop text-accent-primary-text">
							{toReviewCount}
						</span>
					{/if}
				</div>

				<div class="flex-1 min-h-0 flex flex-col">
					<TransactionsPanel
						{currentMonth}
						{transactions}
						{toReviewTransactions}
						{queuedTransactions}
						{accounts}
						categories={budgetData?.categories ?? []}
						incomes={budgetData?.incomes ?? []}
						{suggestionsByTxId}
						{isOffline}
						syncing={syncing || demo.syncStatus === 'running' || demo.syncStatus === 'retrying'}
						readOnly={isMonthReadOnly}
						{activeCategoryFilterId}
						onClearCategoryFilter={() => (activeCategoryFilterId = null)}
						externalStatusFilter={requestedStatusFilter}
						onSelectTransaction={handleSelectTransaction}
						onCreateTransaction={handleCreateTransaction}
						onCategorizeTransaction={handleCategorizeTransaction}
						onAssignTransactionToIncome={handleAssignTransactionToIncome}
						onApproveReview={handleApproveReview}
						onCreateRule={handleCreateRuleFromTx}
						onApplySimilar={handleApplySimilar}
						onUpdateTransaction={handleUpdateTransaction}
						onIgnoreReviewBefore={handleIgnoreReviewBefore}
						onDeleteTransaction={handleDeleteTransaction}
						onBulkAction={handleBulkTransactionAction}
						onLinkTransfer={handleLinkTransfer}
						onUnlinkTransfer={handleUnlinkTransfer}
						{plaidLoginRequiredItems}
						canManagePlaid={workspace.isOwner}
						onReconnectPlaidItem={handleOpenPlaidReconnect}
						onSyncNow={handleSyncNow}
						onTransactionDragStart={(id) => (draggingTxId = id)}
						onTransactionDragEnd={() => (draggingTxId = null)}
					/>
				</div>
			</div>
		</aside>
	</div>
</div>

<TransactionsDrawer
	isOpen={isMobileDrawerOpen}
	title="Transactions"
	badgeCount={toReviewCount}
	onClose={() => (isMobileDrawerOpen = false)}
>
	<TransactionsPanel
		{currentMonth}
		{transactions}
		{toReviewTransactions}
		{queuedTransactions}
		{accounts}
		categories={budgetData?.categories ?? []}
		incomes={budgetData?.incomes ?? []}
		{suggestionsByTxId}
		{isOffline}
		syncing={syncing || demo.syncStatus === 'running' || demo.syncStatus === 'retrying'}
		readOnly={isMonthReadOnly}
		{activeCategoryFilterId}
		onClearCategoryFilter={() => (activeCategoryFilterId = null)}
		externalStatusFilter={requestedStatusFilter}
		onSelectTransaction={handleSelectTransaction}
		onCreateTransaction={handleCreateTransaction}
		onCategorizeTransaction={handleCategorizeTransaction}
		onAssignTransactionToIncome={handleAssignTransactionToIncome}
		onApproveReview={handleApproveReview}
		onCreateRule={handleCreateRuleFromTx}
		onApplySimilar={handleApplySimilar}
		onUpdateTransaction={handleUpdateTransaction}
		onIgnoreReviewBefore={handleIgnoreReviewBefore}
		onDeleteTransaction={handleDeleteTransaction}
		onBulkAction={handleBulkTransactionAction}
		onLinkTransfer={handleLinkTransfer}
		onUnlinkTransfer={handleUnlinkTransfer}
		{plaidLoginRequiredItems}
		canManagePlaid={workspace.isOwner}
		onReconnectPlaidItem={handleOpenPlaidReconnect}
		onSyncNow={handleSyncNow}
		onTransactionDragStart={(id) => (draggingTxId = id)}
		onTransactionDragEnd={() => (draggingTxId = null)}
	/>
</TransactionsDrawer>

<CoverDrawer
	isOpen={coverCategoryId !== null}
	yearMonth={`${currentMonth}-01`}
	{targetCategory}
	{availableDonors}
	readyToAssign={budgetData?.summary.readyToAssign ?? 0}
	unreservedCash={solvency?.unreservedCash ?? 0}
	deficitPreview={budgetData?.deficitPreview ?? null}
	isDeficitDeferred={effectiveDeficitDeferred}
	onAddIncome={() => (isQuickIncomeModalOpen = true)}
	onDeferDeficit={() => handleSetDeficitDeferral(true)}
	onClose={() => (coverCategoryId = null)}
	onSuccess={() => {
		coverCategoryId = null;
		void loadWorkspace(currentMonth, true);
	}}
/>

<BudgetMovesModal
	isOpen={isMovesModalOpen}
	yearMonth={currentMonth}
	reallocations={budgetData?.reallocations ?? []}
	readOnly={isMonthReadOnly}
	onUndo={handleUndoReallocation}
	onUndoBatch={handleUndoReallocationBatch}
	onClose={() => (isMovesModalOpen = false)}
/>

<IncomeModal
	isOpen={isQuickIncomeModalOpen}
	yearMonth={`${currentMonth}-01`}
	editingIncome={null}
	onClose={() => (isQuickIncomeModalOpen = false)}
	onSuccess={() => {
		isQuickIncomeModalOpen = false;
		void loadWorkspace(currentMonth, true);
	}}
/>

<CategoryModal
	isOpen={isCategoryModalOpen}
	{editingCategory}
	allCategories={budgetData?.categories ?? []}
	{accounts}
	availableGroups={allGroupNames}
	defaultGroupName={modalDefaultGroup}
	yearMonth={currentMonth}
	{privacyConnected}
	onCreatePrivacyCard={(cat) => {
		privacyCardPrefill = {
			memo: cat.name,
			categoryId: cat.id,
			spendLimitDollars: Math.max(0, Math.ceil(cat.remaining))
		};
		privacyCardDrawerOpen = true;
	}}
	onClose={() => (isCategoryModalOpen = false)}
	onSuccess={async () => {
		isCategoryModalOpen = false;
		await loadWorkspace(currentMonth, true);
		if (groupOrder.length > 0 && budgetData) {
			const byGroup = new Map<string, CategoryBudget[]>();
			for (const cat of [...budgetData.categories].sort((a, b) => a.sortOrder - b.sortOrder)) {
				const list = byGroup.get(cat.groupName) ?? [];
				list.push(cat);
				byGroup.set(cat.groupName, list);
			}
			const ordered: CategoryBudget[] = [];
			for (const grp of groupOrder) {
				const items = byGroup.get(grp);
				if (items) {
					ordered.push(...items);
					byGroup.delete(grp);
				}
			}
			for (const items of byGroup.values()) {
				ordered.push(...items);
			}
			await persistOrderedCategories(ordered);
		}
	}}
/>

<CategoryGroupModal
	isOpen={isGroupModalOpen}
	editingGroupName={editingGroupName}
	initialColorIndex={editingGroupColorIndex}
	existingGroupNames={allGroupNames}
	itemCount={editingGroupName
		? (groupedCategories.find((g) => g.groupName === editingGroupName)?.cats.length ?? 0)
		: 0}
	onClose={() => (isGroupModalOpen = false)}
	onSave={handleSaveGroup}
	onDelete={handleDeleteGroup}
/>

<!-- Mobile Transaction Detail Pop-Up -->
<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<dialog
	bind:this={mobileDetailDialogEl}
	aria-label="Transaction details"
	closedby="any"
	onclose={() => {
		if (!isDesktop) {
			selectedTransactionId = null;
		}
	}}
	class="lg:hidden m-auto w-[calc(100%-1.5rem)] max-w-md rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[85dvh] overflow-hidden"
>
	{#if selectedTransaction}
		<div class="flex flex-col max-h-[85dvh]">
			<TransactionDetailCard
				variant="modal"
				transaction={selectedTransaction}
				account={accountById.get(selectedTransaction.accountId) ?? null}
				{accounts}
				categories={budgetData?.categories ?? []}
				incomes={budgetData?.incomes ?? []}
				suggestions={suggestionsByTxId[selectedTransaction.id] ?? []}
				initialSplitMode={detailOpenSplitMode}
				readOnly={isMonthReadOnly}
				canResolveDroppedInClosedMonth={!workspace.isReadOnly && Boolean(budgetData?.isClosed)}
				onClose={() => {
					selectedTransactionId = null;
					detailOpenSplitMode = false;
				}}
				onUpdateTransaction={handleUpdateTransaction}
				onReplaceSplits={handleReplaceSplits}
				onApproveReview={handleApproveReview}
				onCreateRule={handleCreateRuleFromTx}
				onDeleteTransaction={handleDeleteTransaction}
				onMergePending={handleMergePendingTransaction}
				onLinkTransfer={handleLinkTransfer}
				onUnlinkTransfer={handleUnlinkTransfer}
			/>
		</div>
	{/if}
</dialog>

<CatchUpModal
	isOpen={isCatchUpModalOpen}
	initialMode={catchUpModalMode}
	items={modalCatchUpItems}
	allTransactions={transactions}
	{accounts}
	categories={budgetData?.categories ?? []}
	{suggestionsByTxId}
	declinedNotices={privacyDeclinedNotices}
	onDismissDeclined={handleDismissDeclined}
	onCategorizeTransaction={handleCategorizeTransaction}
	onAssignTransactionToIncome={(txId, incId) => handleAssignTransactionToIncome(txId, incId)}
	onSplitTransaction={(txId) => handleSelectTransaction(txId, { openSplit: true })}
	onClose={() => (isCatchUpModalOpen = false)}
/>

<PrivacyCardDrawer
	isOpen={privacyCardDrawerOpen}
	categories={budgetData?.categories ?? []}
	prefillMemo={privacyCardPrefill.memo}
	prefillCategoryId={privacyCardPrefill.categoryId}
	prefillSpendLimitDollars={privacyCardPrefill.spendLimitDollars}
	onClose={() => (privacyCardDrawerOpen = false)}
/>

<RuleModal
	isOpen={isRuleModalOpen}
	prefill={ruleModalPrefill}
	categories={budgetData?.categories ?? []}
	incomes={budgetData?.incomes ?? []}
	{accounts}
	onClose={() => (isRuleModalOpen = false)}
	onSaved={() => void loadWorkspace(currentMonth, true)}
/>

<MoveMonthConfirmModal
	isOpen={pendingMoveDrop !== null}
	merchantName={pendingMoveDrop ? (pendingMoveDrop.tx.merchantClean?.trim() || pendingMoveDrop.tx.merchantRaw) : ''}
	fromMonth={pendingMoveDrop?.fromMonth ?? ''}
	toMonth={currentMonth}
	targetLabel={pendingMoveDrop?.targetLabel ?? ''}
	isSubmitting={isSubmittingMoveDrop}
	onCancel={() => (pendingMoveDrop = null)}
	onConfirm={handleConfirmMoveDrop}
/>

<CloseMonthModal
	yearMonth={pendingCloseMonth}
	isSubmitting={closingMonthTarget !== null}
	deficitPreview={pendingCloseMonth === currentMonth ? (budgetData?.deficitPreview ?? null) : null}
	readyToAssign={budgetData?.summary.readyToAssign ?? 0}
	onCancel={() => {
		if (!closingMonthTarget) pendingCloseMonth = null;
	}}
	onConfirm={(skipRollover) => {
		if (pendingCloseMonth) {
			void handleCloseMonth(pendingCloseMonth, skipRollover);
		}
	}}
/>

<CCInterlockModal
	isOpen={isInterlockModalOpen}
	yearMonth={currentMonth}
	pendingInterlocks={budgetData?.pendingInterlocks ?? []}
	allMonthInterlocks={monthInterlocks}
	{accounts}
	categories={budgetData?.categories ?? []}
	isOwner={workspace.isOwner}
	readOnly={isMonthReadOnly}
	onClose={() => (isInterlockModalOpen = false)}
	onResolved={async () => {
		await loadWorkspace(currentMonth, true);
		const [acctsRes, solvRes] = await Promise.all([
			fetchAccounts().catch(() => accounts),
			fetchSolvencyReport().catch(() => solvency)
		]);
		accounts = acctsRes;
		solvency = solvRes;
	}}
/>

<PlaidSetupModal
	open={plaidReconnectModalOpen}
	existingAccounts={accounts}
	reconnectItem={plaidReconnectItem}
	onClose={() => {
		plaidReconnectModalOpen = false;
		plaidReconnectItem = null;
	}}
	onLinked={() => void loadWorkspace(currentMonth, true)}
	onReconnected={(workflowId) => {
		if (workflowId) {
			void demo.triggerSyncAndPoll(workflowId).then(() => loadWorkspace(currentMonth, true));
		} else {
			void loadWorkspace(currentMonth, true);
		}
	}}
/>

{#if undoEntry}
	<CategorizationUndoToast
		entryId={undoEntry.id}
		label={undoEntry.label}
		undoing={undoingCategorization}
		error={undoError}
		onUndo={() => void handleUndoCategorization()}
		onDismiss={() => {
			undoEntry = null;
			undoError = null;
		}}
	/>
{/if}

<style>
	dialog:modal {
		overscroll-behavior: contain;
	}
	dialog::backdrop {
		overflow: hidden;
		overscroll-behavior: contain;
		background: rgb(0 0 0 / 0.65);
		backdrop-filter: blur(4px);
	}
</style>

<script lang="ts">
	import { onDestroy, onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { fetchMonthBudget } from '$lib/api/budget';
	import {
		deleteReceiptAttachment,
		dismissReceipt,
		fetchReceipt,
		fetchReceiptAttachmentBlob,
		fetchReceiptRawContent,
		fetchReceipts,
		keepReceiptExistingCategories,
		reparseReceipt,
		tryMatchReceipt,
		unlinkReceipt,
		updateReceipt,
		type ConvertReceiptResponse,
		type ReceiptAttachmentMetaDTO,
		type ReceiptDTO,
		type ReceiptRawContentDTO
	} from '$lib/api/receipts';
	import {
		buildValidLineItemInputs,
		normalizeOptionalDecimalInput,
		type NumericInputValue,
		type ReceiptLineItemDraft
	} from '$lib/utils/receiptUpload';
	import { prepareEmailHtmlForIframe } from '$lib/utils/emailHtml';
	import { fetchAccounts, fetchAllTransactions } from '$lib/api/transactions';
	import CategorySearchPicker from '$lib/components/budget/CategorySearchPicker.svelte';
	import OrphanedReceiptCard from '$lib/components/receipts/OrphanedReceiptCard.svelte';
	import ReceiptConvertModal from '$lib/components/receipts/ReceiptConvertModal.svelte';
	import ReceiptLinkModal from '$lib/components/receipts/ReceiptLinkModal.svelte';
	import ReceiptSplitModal from '$lib/components/receipts/ReceiptSplitModal.svelte';
	import ReceiptUploadModal from '$lib/components/receipts/ReceiptUploadModal.svelte';
	import { auth } from '$lib/stores/auth.svelte';
	import { demo } from '$lib/stores/demo.svelte';
	import { navBadges } from '$lib/stores/navBadges.svelte';
	import { workspace } from '$lib/stores/workspace.svelte';
	import type { CategoryBudget } from '$lib/types/budget';
	import type { AccountItem, TransactionItemModel } from '$lib/types/transaction';

	type QueueTab = 'needs_review' | 'pending' | 'orphaned' | 'all';

	let receipts = $state<ReceiptDTO[]>([]);
	let categories = $state<CategoryBudget[]>([]);
	let accounts = $state<AccountItem[]>([]);
	let transactions = $state<TransactionItemModel[]>([]);
	let loading = $state(true);
	let busyId = $state<string | null>(null);
	let errorMsg = $state('');
	let feedbackMsg = $state('');
	let activeTab = $state<QueueTab>('needs_review');

	const POLL_INTERVAL_MS = 2000;
	const POLL_MAX_AGE_MS = 90_000;
	const RECENT_PARSE_WINDOW_MS = 3 * 60 * 1000;

	let parsingStartedAt = $state<Record<string, number>>({});
	let pollTimer: ReturnType<typeof setTimeout> | null = null;
	let pollInFlight = false;
	let destroyed = false;

	// Modals state
	let uploadModalOpen = $state(false);
	let splitReceipt = $state<ReceiptDTO | null>(null);
	let linkReceipt = $state<ReceiptDTO | null>(null);
	let convertReceipt = $state<ReceiptDTO | null>(null);

	// Edit modal state
	let editDialogEl = $state<HTMLDialogElement | null>(null);
	let editingReceipt = $state<ReceiptDTO | null>(null);
	let editMerchant = $state('');
	let editOrderId = $state('');
	let editDate = $state('');
	let editTotal = $state<NumericInputValue>('');
	let editTax = $state<NumericInputValue>('');
	let editShipping = $state<NumericInputValue>('');
	let editDiscount = $state<NumericInputValue>('');
	let editLineItems = $state<ReceiptLineItemDraft[]>([]);
	let editSaving = $state(false);
	let editError = $state('');

	// Attachment preview modal state
	let previewDialogEl = $state<HTMLDialogElement | null>(null);
	let previewMeta = $state<ReceiptAttachmentMetaDTO | null>(null);
	let previewUrl = $state<string | null>(null);

	// Original email modal state. Amazon sends one email per order lifecycle stage,
	// so the modal can hold several messages for the same order: the canonical one
	// plus any parked companions. Bodies are cached per receipt id so switching back
	// to an email already fetched does not re-request it.
	let emailDialogEl = $state<HTMLDialogElement | null>(null);
	let emailReceipt = $state<ReceiptDTO | null>(null);
	let emailLoading = $state(false);
	let emailError = $state('');
	let selectedEmailId = $state<string | null>(null);
	let emailRawCache = $state<Record<string, ReceiptRawContentDTO>>({});
	let emailRawContent = $derived(selectedEmailId ? (emailRawCache[selectedEmailId] ?? null) : null);
	let emailViewTab = $state<'html' | 'text'>('html');
	let preparedEmailHtml = $derived(
		emailRawContent?.raw_html ? prepareEmailHtmlForIframe(emailRawContent.raw_html) : ''
	);

	type EmailEntry = {
		id: string;
		label: string;
		subject: string | null;
		sender_email: string;
		created_at: string;
		hasRawHTML: boolean;
		hasRawText: boolean;
		isPrimary: boolean;
	};

	// The canonical email first (when it has a body of its own), then companions in
	// arrival order. Receipts with a single email produce a one-entry list and render
	// no switcher at all.
	let emailEntries = $derived.by((): EmailEntry[] => {
		const r = emailReceipt;
		if (!r) return [];
		const entries: EmailEntry[] = [];
		if (r.has_raw_html || r.has_raw_text) {
			entries.push({
				id: r.id,
				label: r.subject || r.sender_email || 'Order email',
				subject: r.subject ?? null,
				sender_email: r.sender_email,
				created_at: r.created_at,
				hasRawHTML: Boolean(r.has_raw_html),
				hasRawText: Boolean(r.has_raw_text),
				isPrimary: true
			});
		}
		for (const c of r.companion_emails ?? []) {
			entries.push({
				id: c.id,
				label: c.subject || c.sender_email || 'Order email',
				subject: c.subject ?? null,
				sender_email: c.sender_email,
				created_at: c.created_at,
				hasRawHTML: Boolean(c.has_raw_html),
				hasRawText: Boolean(c.has_raw_text),
				isPrimary: false
			});
		}
		return entries;
	});

	let selectedEmailEntry = $derived(
		emailEntries.find((e) => e.id === selectedEmailId) ?? emailEntries[0] ?? null
	);

	let highlightId = $derived(page.url.searchParams.get('highlight') || '');

	let categoryOptions = $derived(
		categories.map((c) => ({ id: c.id, name: c.name, groupName: c.groupName }))
	);
	let categoriesById = $derived.by(() => {
		const map: Record<string, string> = {};
		for (const c of categories) {
			map[c.id] = c.name;
		}
		return map;
	});
	let accountsById = $derived.by(() => {
		const map: Record<string, string> = {};
		for (const a of accounts) {
			map[a.id] = a.name;
		}
		return map;
	});
	let transactionsById = $derived(new Map(transactions.map((t) => [t.id, t])));

	function getLinkedTransactions(r: ReceiptDTO): TransactionItemModel[] {
		return r.linked_transaction_ids
			.map((id) => transactionsById.get(id))
			.filter((t): t is TransactionItemModel => Boolean(t));
	}

	function isNeedsReview(r: ReceiptDTO): boolean {
		return (
			r.status === 'ORPHANED' ||
			((r.status === 'MATCHED_SINGLE' || r.status === 'MATCHED_MULTI') && !r.splits_applied)
		);
	}

	let needsReviewReceipts = $derived(receipts.filter(isNeedsReview));
	let pendingReceipts = $derived(receipts.filter((r) => r.status === 'UNMATCHED'));
	let orphanedReceipts = $derived(receipts.filter((r) => r.status === 'ORPHANED'));

	let visibleReceipts = $derived.by(() => {
		switch (activeTab) {
			case 'needs_review':
				return needsReviewReceipts;
			case 'pending':
				return pendingReceipts;
			case 'orphaned':
				return orphanedReceipts;
			case 'all':
			default:
				return receipts;
		}
	});

	let splitTransactions = $derived.by(() => {
		if (!splitReceipt) return [];
		return splitReceipt.linked_transaction_ids
			.map((id) => transactionsById.get(id))
			.filter((t): t is TransactionItemModel => Boolean(t));
	});

	async function loadAll() {
		loading = true;
		errorMsg = '';
		const now = new Date();
		const ym = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}`;
		try {
			const [rcptRes, budgetRes, acctsRes, txRes] = await Promise.all([
				fetchReceipts({ limit: 100 }),
				fetchMonthBudget(ym).catch(() => null),
				fetchAccounts().catch(() => []),
				fetchAllTransactions().catch(() => ({ items: [], total: 0 }))
			]);
			receipts = rcptRes.items;
			if (budgetRes) {
				categories = budgetRes.categories;
			}
			accounts = acctsRes;
			transactions = txRes.items;

			syncParsingFromReceipts(receipts);

			if (highlightId) {
				const target = receipts.find((r) => r.id === highlightId);
				if (target && !visibleReceipts.some((r) => r.id === highlightId)) {
					activeTab = 'all';
				}
			}
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to load receipts';
		} finally {
			loading = false;
		}
	}

	function replaceReceiptInList(updated: ReceiptDTO) {
		const exists = receipts.some((r) => r.id === updated.id);
		if (exists) {
			receipts = receipts.map((r) => (r.id === updated.id ? updated : r));
		} else {
			receipts = [updated, ...receipts];
		}
		navBadges.unreviewedReceiptsCount = receipts.filter(isNeedsReview).length;
	}

	function isTerminalForParsing(r: ReceiptDTO): boolean {
		return (
			Boolean(r.parse_method) ||
			Boolean(r.parse_error) ||
			r.status === 'DISMISSED' ||
			r.status === 'MANUAL' ||
			r.status === 'HANDLED_SYSTEM'
		);
	}

	function isRecentlyPendingParse(r: ReceiptDTO): boolean {
		if (r.attachments.length === 0 || isTerminalForParsing(r)) {
			return false;
		}
		const ts = Date.parse(r.updated_at);
		return Number.isFinite(ts) && Date.now() - ts < RECENT_PARSE_WINDOW_MS;
	}

	function clearParsePolling() {
		if (pollTimer !== null) {
			clearTimeout(pollTimer);
			pollTimer = null;
		}
		if (Object.keys(parsingStartedAt).length > 0) {
			parsingStartedAt = {};
		}
	}

	function startTrackingParse(id: string) {
		if (!parsingStartedAt[id]) {
			parsingStartedAt = { ...parsingStartedAt, [id]: Date.now() };
		}
		schedulePoll();
	}

	function stopTrackingParse(id: string) {
		if (!parsingStartedAt[id]) return;
		const next = { ...parsingStartedAt };
		delete next[id];
		parsingStartedAt = next;
	}

	function syncParsingFromReceipts(items: ReceiptDTO[]) {
		const next = { ...parsingStartedAt };
		let changed = false;
		for (const r of items) {
			if (isTerminalForParsing(r)) {
				if (next[r.id]) {
					delete next[r.id];
					changed = true;
				}
			} else if (isRecentlyPendingParse(r) && !next[r.id]) {
				next[r.id] = Date.now();
				changed = true;
			}
		}
		if (changed) {
			parsingStartedAt = next;
		}
		if (Object.keys(next).length > 0) {
			schedulePoll();
		}
	}

	function schedulePoll() {
		if (destroyed || pollTimer !== null || pollInFlight) return;
		if (Object.keys(parsingStartedAt).length === 0) return;
		pollTimer = setTimeout(() => {
			void runPollTick();
		}, POLL_INTERVAL_MS);
	}

	async function runPollTick() {
		pollTimer = null;
		if (destroyed || pollInFlight) return;

		const now = Date.now();
		const activeIds: string[] = [];
		let pruned = false;
		const next = { ...parsingStartedAt };
		for (const [id, startedAt] of Object.entries(next)) {
			if (now - startedAt >= POLL_MAX_AGE_MS) {
				delete next[id];
				pruned = true;
			} else {
				activeIds.push(id);
			}
		}
		if (pruned) {
			parsingStartedAt = next;
		}
		if (activeIds.length === 0) return;

		pollInFlight = true;
		let matchedReceipt: ReceiptDTO | null = null;
		try {
			for (const id of activeIds) {
				if (destroyed) return;
				try {
					const fresh = await fetchReceipt(id);
					if (destroyed) return;
					replaceReceiptInList(fresh);
					if (isTerminalForParsing(fresh)) {
						stopTrackingParse(id);
					}
					if (fresh.status === 'MATCHED_SINGLE' || fresh.status === 'MATCHED_MULTI') {
						matchedReceipt = fresh;
					}
				} catch {
					// Transient poll error; next tick will retry until POLL_MAX_AGE_MS.
				}
			}
			if (matchedReceipt && !destroyed) {
				feedbackMsg = `Matched ${matchedReceipt.merchant_name || 'receipt'} to ${matchedReceipt.linked_transaction_ids.length} bank charge(s).`;
				await loadAll();
			}
		} finally {
			pollInFlight = false;
			if (!destroyed && Object.keys(parsingStartedAt).length > 0) {
				schedulePoll();
			}
		}
	}

	async function handleKeepExisting(r: ReceiptDTO) {
		busyId = r.id;
		errorMsg = '';
		feedbackMsg = '';
		try {
			const updated = await keepReceiptExistingCategories(r.id);
			replaceReceiptInList(updated);
			if (splitReceipt?.id === r.id) {
				splitReceipt = null;
			}
			feedbackMsg = `Kept existing bank categories for ${updated.merchant_name || 'receipt'}.`;
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to keep existing categories';
		} finally {
			busyId = null;
		}
	}

	async function handleTryMatch(r: ReceiptDTO) {
		busyId = r.id;
		errorMsg = '';
		feedbackMsg = '';
		try {
			const updated = await tryMatchReceipt(r.id);
			replaceReceiptInList(updated);
			if (updated.status === 'MATCHED_SINGLE' || updated.status === 'MATCHED_MULTI') {
				feedbackMsg = `Matched ${updated.merchant_name} to ${updated.linked_transaction_ids.length} bank charge(s).`;
				await loadAll();
			} else {
				feedbackMsg = `No matching unlinked bank charge found yet for ${updated.merchant_name}.`;
			}
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to match receipt';
		} finally {
			busyId = null;
		}
	}

	async function handleUnlink(r: ReceiptDTO) {
		busyId = r.id;
		errorMsg = '';
		feedbackMsg = '';
		try {
			const updated = await unlinkReceipt(r.id);
			replaceReceiptInList(updated);
			await loadAll();
			feedbackMsg = r.splits_applied
				? `Unlinked ${updated.merchant_name || 'receipt'}. The old bank charge won't be auto-matched again; review its existing category or splits if needed.`
				: `Unlinked ${updated.merchant_name || 'receipt'}. The old bank charge won't be auto-matched again.`;
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to unlink receipt';
		} finally {
			busyId = null;
		}
	}

	async function handleDismiss(r: ReceiptDTO) {
		busyId = r.id;
		errorMsg = '';
		feedbackMsg = '';
		try {
			const updated = await dismissReceipt(r.id);
			replaceReceiptInList(updated);
			feedbackMsg = `Dismissed receipt from ${updated.merchant_name || 'receipt'}.`;
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to dismiss receipt';
		} finally {
			busyId = null;
		}
	}

	async function handleReparseFromCard(r: ReceiptDTO) {
		busyId = r.id;
		errorMsg = '';
		feedbackMsg = '';
		try {
			const updated = await reparseReceipt(r.id);
			replaceReceiptInList(updated);
			startTrackingParse(updated.id);
			feedbackMsg = 'Re-parsing receipt in the background…';
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to reparse receipt';
		} finally {
			busyId = null;
		}
	}

	async function handleViewAttachment(r: ReceiptDTO, att: ReceiptAttachmentMetaDTO) {
		errorMsg = '';
		try {
			const blob = await fetchReceiptAttachmentBlob(r.id, att.id);
			if (previewUrl) {
				URL.revokeObjectURL(previewUrl);
			}
			previewUrl = URL.createObjectURL(blob);
			previewMeta = att;
			if (previewDialogEl && !previewDialogEl.open) {
				previewDialogEl.showModal();
			}
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to load attachment';
		}
	}

	function closePreview() {
		if (previewDialogEl?.open) {
			previewDialogEl.close();
		}
		if (previewUrl) {
			URL.revokeObjectURL(previewUrl);
			previewUrl = null;
		}
		previewMeta = null;
	}

	function emailTabFor(entry: EmailEntry | null): 'html' | 'text' {
		if (!entry) return 'html';
		return entry.hasRawHTML ? 'html' : 'text';
	}

	async function loadEmailEntry(id: string) {
		if (emailRawCache[id]) {
			emailLoading = false;
			emailError = '';
			return;
		}
		emailLoading = true;
		emailError = '';
		try {
			const content = await fetchReceiptRawContent(id);
			// A newer selection may have landed while this was in flight.
			if (selectedEmailId !== id) return;
			emailRawCache = { ...emailRawCache, [id]: content };
		} catch (err) {
			if (selectedEmailId !== id) return;
			emailError = err instanceof Error ? err.message : 'Failed to load original email';
		} finally {
			if (selectedEmailId === id) {
				emailLoading = false;
			}
		}
	}

	function handleViewEmail(r: ReceiptDTO) {
		emailReceipt = r;
		emailError = '';
		emailRawCache = {};
		// Prefer the canonical email; fall back to the first companion when this
		// receipt only exists as a parsed stub with no body of its own.
		selectedEmailId =
			r.has_raw_html || r.has_raw_text ? r.id : (r.companion_emails?.[0]?.id ?? null);
		emailViewTab = emailTabFor(emailEntries.find((e) => e.id === selectedEmailId) ?? null);
		if (emailDialogEl && !emailDialogEl.open) {
			emailDialogEl.showModal();
		}
		if (selectedEmailId) {
			void loadEmailEntry(selectedEmailId);
		}
	}

	function selectEmailEntry(id: string) {
		if (selectedEmailId === id) return;
		selectedEmailId = id;
		emailViewTab = emailTabFor(emailEntries.find((e) => e.id === id) ?? null);
		void loadEmailEntry(id);
	}

	function closeEmailModal() {
		if (emailDialogEl?.open) {
			emailDialogEl.close();
		}
		emailReceipt = null;
		emailRawCache = {};
		selectedEmailId = null;
		emailError = '';
		emailLoading = false;
	}

	function formatEmailDate(iso: string | null | undefined): string {
		if (!iso) return 'Unknown';
		const d = new Date(iso);
		if (Number.isNaN(d.getTime())) return iso;
		return d.toLocaleString('en-US', {
			month: 'short',
			day: 'numeric',
			year: 'numeric',
			hour: 'numeric',
			minute: '2-digit'
		});
	}

	async function handleDeleteAttachment(r: ReceiptDTO, att: ReceiptAttachmentMetaDTO) {
		busyId = r.id;
		errorMsg = '';
		try {
			await deleteReceiptAttachment(r.id, att.id);
			replaceReceiptInList({
				...r,
				attachments: r.attachments.filter((a) => a.id !== att.id)
			});
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to delete attachment';
		} finally {
			busyId = null;
		}
	}

	function openEditModal(r: ReceiptDTO) {
		editingReceipt = r;
		editMerchant = r.merchant_name;
		editOrderId = r.order_id || '';
		editDate = r.receipt_date || '';
		editTotal = r.total_amount || '';
		editTax = r.tax_amount || '';
		editShipping = r.shipping_amount || '';
		editDiscount = r.discount_amount || '';
		editLineItems = r.line_items.map((it) => ({
			description: it.description,
			amount: it.amount,
			quantity: it.quantity,
			suggested_category_id: it.suggested_category_id ?? null
		}));
		editError = '';
		if (editDialogEl && !editDialogEl.open) {
			editDialogEl.showModal();
		}
	}

	function closeEditModal() {
		if (editDialogEl?.open) {
			editDialogEl.close();
		}
		editingReceipt = null;
	}

	async function handleEditSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (!editingReceipt) return;
		editSaving = true;
		editError = '';
		try {
			const updated = await updateReceipt(editingReceipt.id, {
				merchant_name: editMerchant.trim(),
				order_id: editOrderId.trim(),
				receipt_date: editDate,
				total_amount: normalizeOptionalDecimalInput(editTotal),
				tax_amount: normalizeOptionalDecimalInput(editTax),
				shipping_amount: normalizeOptionalDecimalInput(editShipping),
				discount_amount: normalizeOptionalDecimalInput(editDiscount),
				line_items: buildValidLineItemInputs(editLineItems)
			});
			replaceReceiptInList(updated);
			feedbackMsg = `Updated ${updated.merchant_name}.`;
			closeEditModal();
		} catch (err) {
			editError = err instanceof Error ? err.message : 'Failed to update receipt';
		} finally {
			editSaving = false;
		}
	}

	async function handleReparseInEdit() {
		if (!editingReceipt) return;
		editSaving = true;
		editError = '';
		try {
			const updated = await reparseReceipt(editingReceipt.id);
			replaceReceiptInList(updated);
			startTrackingParse(updated.id);
			closeEditModal();
			feedbackMsg = 'Re-parsing receipt in the background…';
		} catch (err) {
			editError = err instanceof Error ? err.message : 'Failed to reparse receipt';
		} finally {
			editSaving = false;
		}
	}

	let lastKey = $state('');
	$effect(() => {
		const key = `${demo.dataVersion}:${workspace.activeWorkspaceId}`;
		if (key !== lastKey && auth.isAuthenticated) {
			const hadPrior = lastKey !== '';
			lastKey = key;
			if (hadPrior) {
				clearParsePolling();
				void loadAll();
			}
		}
	});

	onMount(async () => {
		await auth.ready();
		if (!auth.isAuthenticated && !auth.canAccessOffline) {
			void goto('/login');
			return;
		}
		await loadAll();
	});

	onDestroy(() => {
		destroyed = true;
		clearParsePolling();
		if (previewUrl) {
			URL.revokeObjectURL(previewUrl);
		}
	});
</script>

<div class="max-w-4xl mx-auto p-4 sm:p-6 space-y-5">
	<div class="flex flex-wrap items-center justify-between gap-3">
		<div>
			<h1 class="text-xl font-bold text-ink-primary tracking-tight">Receipts</h1>
			<p class="text-xs text-ink-secondary mt-0.5">
				Itemize forwarded emails, PDFs, and photos onto your bank charges with exact tax allocation.
			</p>
		</div>

		<div class="flex items-center gap-2">
			<a
				href="/settings#receipts"
				class="px-3 py-1.5 rounded-lg border border-border bg-subtle hover:bg-surface-hover text-xs font-medium text-ink-secondary hover:text-ink-primary transition-colors"
			>
				Forwarding Settings
			</a>
			{#if workspace.canEdit}
				<button
					type="button"
					data-testid="open-upload-receipt-btn"
					data-tip-anchor="receipts-upload"
					onclick={() => (uploadModalOpen = true)}
					class="px-3.5 py-1.5 rounded-lg bg-accent-primary text-accent-primary-text text-xs font-semibold hover:opacity-90 transition-opacity"
				>
					+ Upload / Add Receipt
				</button>
			{/if}
		</div>
	</div>

	{#if errorMsg}
		<div role="alert" class="rounded-xl border border-status-danger/40 bg-status-danger-bg px-4 py-3 text-xs text-status-danger">
			{errorMsg}
		</div>
	{/if}

	{#if feedbackMsg}
		<div class="rounded-xl border border-status-good/40 bg-status-good-bg/70 px-4 py-2.5 text-xs text-status-good flex items-center justify-between gap-2">
			<span>{feedbackMsg}</span>
			<button type="button" onclick={() => (feedbackMsg = '')} class="font-bold">✕</button>
		</div>
	{/if}

	<!-- Queue Tabs -->
	<div role="tablist" aria-label="Receipt queue filters" data-tip-anchor="receipts-tabs" class="flex flex-wrap gap-1.5 border-b border-border pb-2.5">
		{#each [
			{ id: 'needs_review', label: 'Needs Review', count: needsReviewReceipts.length },
			{ id: 'pending', label: 'Pending Match', count: pendingReceipts.length },
			{ id: 'orphaned', label: 'Orphaned', count: orphanedReceipts.length },
			{ id: 'all', label: 'All', count: receipts.length }
		] as tab (tab.id)}
			<button
				type="button"
				role="tab"
				aria-selected={activeTab === tab.id}
				data-testid={`receipts-tab-${tab.id}`}
				onclick={() => (activeTab = tab.id as QueueTab)}
				class="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-semibold transition-colors {activeTab ===
				tab.id
					? 'bg-accent-primary text-accent-primary-text'
					: 'bg-subtle text-ink-secondary hover:text-ink-primary hover:bg-surface-hover'}"
			>
				<span>{tab.label}</span>
				<span
					class="px-1.5 py-0.2 rounded-full text-[10px] font-mono {activeTab === tab.id
						? 'bg-black/20 text-white'
						: 'bg-surface border border-border text-ink-secondary'}"
				>
					{tab.count}
				</span>
			</button>
		{/each}
	</div>

	{#if loading}
		<div class="rounded-2xl border border-border bg-surface p-8 text-center text-xs text-ink-secondary">
			Loading receipts...
		</div>
	{:else if visibleReceipts.length === 0}
		<div data-tip-anchor="receipts-list" class="rounded-2xl border border-border bg-surface p-8 text-center space-y-2">
			<p class="text-sm font-semibold text-ink-primary">No receipts in this view</p>
			<p class="text-xs text-ink-secondary">
				Forward order confirmations to your workspace alias or upload a receipt PDF/photo to get started.
			</p>
		</div>
	{:else}
		<div data-tip-anchor="receipts-list" class="space-y-3">
			{#each visibleReceipts as r (r.id)}
				<OrphanedReceiptCard
					receipt={r}
					canEdit={workspace.canEdit}
					{categoriesById}
					{accountsById}
					linkedTransactions={getLinkedTransactions(r)}
					highlighted={highlightId === r.id}
					busy={busyId === r.id}
					parsing={Boolean(parsingStartedAt[r.id])}
					onReviewSplits={(rcpt) => (splitReceipt = rcpt)}
					onKeepExisting={handleKeepExisting}
					onTryMatch={handleTryMatch}
					onLink={(rcpt) => (linkReceipt = rcpt)}
					onUnlink={handleUnlink}
					onConvert={(rcpt) => (convertReceipt = rcpt)}
					onEdit={openEditModal}
					onDismiss={handleDismiss}
					onViewAttachment={handleViewAttachment}
					onDeleteAttachment={handleDeleteAttachment}
					onViewEmail={handleViewEmail}
					onReparse={handleReparseFromCard}
				/>
			{/each}
		</div>
	{/if}
</div>

<ReceiptUploadModal
	open={uploadModalOpen}
	categories={categoryOptions}
	onClose={() => (uploadModalOpen = false)}
	onCreated={(created) => {
		uploadModalOpen = false;
		replaceReceiptInList(created);
		if (created.status === 'UNMATCHED' && activeTab !== 'pending' && activeTab !== 'all') {
			activeTab = 'pending';
		}
		if (created.source === 'UPLOAD' && !created.parse_method && !created.parse_error) {
			startTrackingParse(created.id);
			feedbackMsg = 'Uploaded receipt — extracting details in the background…';
		} else {
			feedbackMsg = `Added receipt from ${created.merchant_name || 'upload'}.`;
		}
	}}
/>

<ReceiptSplitModal
	open={Boolean(splitReceipt)}
	receipt={splitReceipt}
	transactions={splitTransactions}
	categories={categoryOptions}
	{accountsById}
	onClose={() => (splitReceipt = null)}
	onKeepExisting={handleKeepExisting}
	onApplied={(updated) => {
		splitReceipt = null;
		replaceReceiptInList(updated);
		feedbackMsg = `Applied splits for ${updated.merchant_name}.`;
	}}
/>

<ReceiptLinkModal
	open={Boolean(linkReceipt)}
	receipt={linkReceipt}
	{accountsById}
	onClose={() => (linkReceipt = null)}
	onLinked={async (updated) => {
		const hadPreviousMatch = Boolean(linkReceipt && linkReceipt.linked_transaction_ids.length > 0);
		linkReceipt = null;
		replaceReceiptInList(updated);
		await loadAll();
		feedbackMsg = hadPreviousMatch
			? `Updated match for ${updated.merchant_name}. Removed charges keep their existing category/splits and won't be auto-matched again.`
			: `Linked ${updated.merchant_name} to bank charge(s). Ready to apply splits.`;
	}}
/>

<ReceiptConvertModal
	open={Boolean(convertReceipt)}
	receipt={convertReceipt}
	{accounts}
	categories={categoryOptions}
	onClose={() => (convertReceipt = null)}
	onConverted={async (res: ConvertReceiptResponse) => {
		convertReceipt = null;
		replaceReceiptInList(res.receipt);
		await loadAll();
		feedbackMsg = `Created manual transaction for ${res.receipt.merchant_name}.`;
	}}
/>

<!-- Edit Receipt Modal -->
<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<dialog
	bind:this={editDialogEl}
	aria-labelledby="edit-receipt-modal-title"
	onclose={() => {
		if (editDialogEl) editDialogEl.returnValue = '';
		editingReceipt = null;
	}}
	class="m-auto w-[calc(100%-1.5rem)] max-w-xl rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	{#if editingReceipt}
		<form onsubmit={handleEditSubmit} class="p-5 sm:p-6 space-y-4">
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<h1 id="edit-receipt-modal-title" class="text-base font-semibold text-ink-primary">
					Edit Receipt
				</h1>
				<button type="button" aria-label="Close modal" onclick={closeEditModal} class="rounded-lg p-1 text-ink-muted hover:bg-surface-hover">
					✕
				</button>
			</div>

			{#if editError}
				<div role="alert" class="rounded-xl border border-status-danger/40 bg-status-danger-bg px-3 py-2 text-xs text-status-danger">
					{editError}
				</div>
			{/if}

			<div class="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
				<div>
					<label for="edit-merchant" class="block text-[11px] text-ink-secondary mb-1">Merchant</label>
					<input id="edit-merchant" type="text" bind:value={editMerchant} class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs" />
				</div>
				<div>
					<label for="edit-date" class="block text-[11px] text-ink-secondary mb-1">Date</label>
					<input id="edit-date" type="date" bind:value={editDate} class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs" />
				</div>
				<div>
					<label for="edit-order" class="block text-[11px] text-ink-secondary mb-1">Order ID</label>
					<input id="edit-order" type="text" bind:value={editOrderId} class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono" />
				</div>
			</div>

			<div class="grid grid-cols-2 sm:grid-cols-4 gap-2.5">
				<div>
					<label for="edit-total" class="block text-[11px] text-ink-secondary mb-1">Total ($)</label>
					<input id="edit-total" type="number" step="0.01" bind:value={editTotal} class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono" />
				</div>
				<div>
					<label for="edit-tax" class="block text-[11px] text-ink-secondary mb-1">Tax ($)</label>
					<input id="edit-tax" type="number" step="0.01" bind:value={editTax} class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono" />
				</div>
				<div>
					<label for="edit-ship" class="block text-[11px] text-ink-secondary mb-1">Shipping ($)</label>
					<input id="edit-ship" type="number" step="0.01" bind:value={editShipping} class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono" />
				</div>
				<div>
					<label for="edit-disc" class="block text-[11px] text-ink-secondary mb-1">Discount ($)</label>
					<input id="edit-disc" type="number" step="0.01" bind:value={editDiscount} class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono" />
				</div>
			</div>

			<div class="space-y-2">
				<div class="flex items-center justify-between">
					<span class="text-xs font-semibold text-ink-secondary">Line Items</span>
					<button
						type="button"
						onclick={() => (editLineItems = [...editLineItems, { description: '', amount: '', quantity: 1, suggested_category_id: null }])}
						class="px-2 py-1 rounded-md border border-border bg-subtle hover:bg-surface-hover text-[11px]"
					>
						+ Add Item
					</button>
				</div>
				{#each editLineItems as it, idx (idx)}
					<div class="grid grid-cols-12 gap-1.5 items-start">
						<input type="text" bind:value={it.description} placeholder="Description" class="col-span-5 rounded-md border border-border bg-canvas px-2 py-1 text-xs" />
						<input type="number" step="0.01" bind:value={it.amount} placeholder="0.00" class="col-span-3 rounded-md border border-border bg-canvas px-2 py-1 text-xs font-mono" />
						<div class="col-span-3">
							<CategorySearchPicker
								ariaLabel={`Edit item ${idx + 1} category`}
								categories={categoryOptions}
								value={it.suggested_category_id ?? ''}
								onchange={(val) => {
									it.suggested_category_id = val || null;
								}}
								collapsible
								emptyOptionLabel="Category..."
								testIdPrefix={`edit-item-cat-${idx}`}
							/>
						</div>
						<button type="button" onclick={() => (editLineItems = editLineItems.filter((_, i) => i !== idx))} class="col-span-1 text-xs text-status-danger pt-1">✕</button>
					</div>
				{/each}
			</div>

			<div class="flex items-center justify-between gap-2 border-t border-border pt-3">
				<button
					type="button"
					disabled={editSaving}
					onclick={handleReparseInEdit}
					class="px-3 py-1.5 rounded-lg border border-border bg-subtle hover:bg-surface-hover text-xs font-medium"
				>
					Re-run Parser
				</button>
				<div class="flex items-center gap-2">
					<button type="button" disabled={editSaving} onclick={closeEditModal} class="px-3.5 py-2 rounded-lg border border-border bg-subtle text-xs font-medium">
						Cancel
					</button>
					<button type="submit" disabled={editSaving} class="px-4 py-2 rounded-lg bg-accent-primary text-accent-primary-text text-xs font-semibold">
						{editSaving ? 'Saving...' : 'Save Changes'}
					</button>
				</div>
			</div>
		</form>
	{/if}
</dialog>

<!-- Attachment Preview Modal -->
<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<dialog
	bind:this={previewDialogEl}
	aria-labelledby="attachment-preview-title"
	closedby="any"
	onclose={closePreview}
	class="m-auto w-[calc(100%-1.5rem)] max-w-3xl rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	{#if previewMeta && previewUrl}
		<div class="p-4 sm:p-5 space-y-3">
			<div class="flex items-center justify-between gap-3 border-b border-border pb-2.5">
				<h1 id="attachment-preview-title" class="text-sm font-semibold truncate">
					{previewMeta.filename}
				</h1>
				<div class="flex items-center gap-2">
					<a
						href={previewUrl}
						download={previewMeta.filename}
						class="px-2.5 py-1 rounded-lg border border-border bg-subtle text-xs font-medium hover:bg-surface-hover"
					>
						Download
					</a>
					<button type="button" aria-label="Close preview" onclick={closePreview} class="rounded-lg p-1 text-ink-muted hover:bg-surface-hover">
						✕
					</button>
				</div>
			</div>

			{#if previewMeta.content_type.startsWith('image/')}
				<img src={previewUrl} alt={previewMeta.filename} class="max-h-[70dvh] mx-auto rounded-lg object-contain" />
			{:else if previewMeta.content_type === 'application/pdf'}
				<iframe src={previewUrl} title={previewMeta.filename} class="w-full h-[70dvh] rounded-lg border border-border"></iframe>
			{:else}
				<div class="p-6 text-center text-xs text-ink-secondary">
					Preview not available for {previewMeta.content_type}. Use Download above to inspect the original file.
				</div>
			{/if}
		</div>
	{/if}
</dialog>

<!-- Original Email Modal -->
<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<dialog
	bind:this={emailDialogEl}
	aria-labelledby="original-email-modal-title"
	closedby="any"
	data-testid="original-email-modal"
	onclose={() => {
		if (emailDialogEl) emailDialogEl.returnValue = '';
		closeEmailModal();
	}}
	class="m-auto w-[calc(100%-1.5rem)] max-w-3xl rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	{#if emailReceipt}
		{@const displaySubject = emailRawContent?.subject || selectedEmailEntry?.subject || emailReceipt.subject || '(No subject)'}
		{@const displaySender = emailRawContent?.sender_email || selectedEmailEntry?.sender_email || emailReceipt.sender_email || 'Unknown'}
		{@const displayDate = formatEmailDate(emailRawContent?.created_at || selectedEmailEntry?.created_at || emailReceipt.created_at)}
		<div class="p-4 sm:p-5 space-y-3">
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<div class="min-w-0 space-y-1">
					<h1 id="original-email-modal-title" class="text-base font-semibold text-ink-primary">
						{emailReceipt.source === 'UPLOAD' ? 'Extracted Receipt Text' : 'Original Email'}
					</h1>
					<p class="text-xs font-medium text-ink-primary break-words">{displaySubject}</p>
					<div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-ink-secondary">
						<span>From: <strong class="text-ink-primary">{displaySender}</strong></span>
						<span>Received: <strong class="text-ink-primary">{displayDate}</strong></span>
						{#if emailReceipt.order_id}
							<span class="font-mono">Order #{emailReceipt.order_id}</span>
						{/if}
					</div>
				</div>
				<button
					type="button"
					aria-label="Close modal"
					onclick={closeEmailModal}
					class="rounded-lg p-1 text-ink-muted hover:bg-surface-hover shrink-0"
				>
					✕
				</button>
			</div>

			{#if emailEntries.length > 1}
				<div
					role="tablist"
					aria-label="Order emails"
					data-testid="companion-email-tabs"
					class="flex flex-wrap items-center gap-1.5"
				>
					{#each emailEntries as entry (entry.id)}
						<button
							type="button"
							role="tab"
							aria-selected={selectedEmailId === entry.id}
							data-testid="companion-email-tab"
							title={entry.label}
							onclick={() => selectEmailEntry(entry.id)}
							class="max-w-[220px] truncate px-3 py-1 rounded-lg text-xs font-semibold transition-colors {selectedEmailId === entry.id
								? 'bg-accent-primary text-accent-primary-text'
								: 'bg-subtle text-ink-secondary hover:text-ink-primary hover:bg-surface-hover'}"
						>
							{entry.label}
						</button>
					{/each}
				</div>
			{/if}

			{#if emailLoading}
				<div class="py-10 text-center text-xs text-ink-secondary">
					Loading original email...
				</div>
			{:else if emailError}
				<div role="alert" class="rounded-xl border border-status-danger/40 bg-status-danger-bg px-3 py-2.5 text-xs text-status-danger">
					{emailError}
				</div>
			{:else if emailRawContent}
				<div role="tablist" aria-label="Email format" class="flex items-center gap-1.5 border-b border-border pb-2">
					<button
						type="button"
						role="tab"
						aria-selected={emailViewTab === 'html'}
						disabled={!emailRawContent.raw_html}
						onclick={() => (emailViewTab = 'html')}
						class="px-3 py-1 rounded-lg text-xs font-semibold transition-colors disabled:opacity-40 {emailViewTab === 'html'
							? 'bg-accent-primary text-accent-primary-text'
							: 'bg-subtle text-ink-secondary hover:text-ink-primary hover:bg-surface-hover'}"
					>
						Email HTML
					</button>
					<button
						type="button"
						role="tab"
						aria-selected={emailViewTab === 'text'}
						disabled={!emailRawContent.raw_text}
						onclick={() => (emailViewTab = 'text')}
						class="px-3 py-1 rounded-lg text-xs font-semibold transition-colors disabled:opacity-40 {emailViewTab === 'text'
							? 'bg-accent-primary text-accent-primary-text'
							: 'bg-subtle text-ink-secondary hover:text-ink-primary hover:bg-surface-hover'}"
					>
						Plain Text
					</button>
				</div>

				{#if emailViewTab === 'html'}
					{#if emailRawContent.raw_html}
						<iframe
							title="Original email HTML"
							sandbox="allow-popups allow-popups-to-escape-sandbox"
							referrerpolicy="no-referrer"
							srcdoc={preparedEmailHtml}
							class="w-full h-[65dvh] rounded-lg border border-border bg-white"
						></iframe>
					{:else}
						<div class="py-8 text-center text-xs text-ink-secondary">
							No HTML email body available.
						</div>
					{/if}
				{:else if emailRawContent.raw_text}
					<pre class="whitespace-pre-wrap break-words rounded-lg border border-border bg-canvas p-3 text-xs font-mono text-ink-primary max-h-[65dvh] overflow-y-auto">{emailRawContent.raw_text}</pre>
				{:else}
					<div class="py-8 text-center text-xs text-ink-secondary">
						No plain text email body available.
					</div>
				{/if}
			{/if}
		</div>
	{/if}
</dialog>

<style>
	dialog:modal {
		overscroll-behavior: contain;
	}
	dialog::backdrop {
		background: rgba(0, 0, 0, 0.5);
		backdrop-filter: blur(2px);
		overflow: hidden;
		overscroll-behavior: contain;
	}
</style>

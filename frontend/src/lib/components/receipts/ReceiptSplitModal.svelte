<script lang="ts">
	import { onDestroy, onMount, untrack } from 'svelte';
	import {
		applyReceiptSplits,
		fetchReceiptAttachmentBlob,
		fetchReceiptRawContent,
		type ReceiptAttachmentMetaDTO,
		type ReceiptDTO,
		type ReceiptRawContentDTO,
		type TransactionSplitAssignment
	} from '$lib/api/receipts';
	import CategorySearchPicker from '$lib/components/budget/CategorySearchPicker.svelte';
	import { prepareEmailHtmlForIframe } from '$lib/utils/emailHtml';
	import type { TransactionItemModel } from '$lib/types/transaction';

	interface CategoryOption {
		id: string;
		name: string;
		groupName: string;
	}

	interface SplitDraftRow {
		key: string;
		transactionId: string;
		description: string;
		amountStr: string; // positive decimal string in UI; converted to match tx.amount sign on submit
		categoryId: string;
	}

	type SourceTab = 'text' | 'html' | 'attachments';

	interface Props {
		open: boolean;
		receipt: ReceiptDTO | null;
		transactions: TransactionItemModel[];
		categories: CategoryOption[];
		accountsById?: Record<string, string>;
		onClose: () => void;
		onApplied: (updated: ReceiptDTO) => void;
		onKeepExisting?: (receipt: ReceiptDTO) => void | Promise<void>;
	}

	let {
		open,
		receipt,
		transactions,
		categories,
		accountsById = {},
		onClose,
		onApplied,
		onKeepExisting
	}: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let rows = $state<SplitDraftRow[]>([]);
	let isSubmitting = $state(false);
	let errorMsg = $state('');
	let isClosedMonthError = $state(false);

	// Copy Order ID feedback
	let copiedOrderId = $state(false);
	let copyTimer: ReturnType<typeof setTimeout> | null = null;

	// Left-pane source viewer state (lazily loaded & cleaned up on close/destroy)
	let activeSourceTab = $state<SourceTab>('text');
	let rawCache = $state<Record<string, ReceiptRawContentDTO>>({});
	let rawLoading = $state(false);
	let rawError = $state('');
	let attachmentUrls = $state<Record<string, string>>({});
	let selectedAttachmentId = $state<string | null>(null);
	let attachmentLoadingId = $state<string | null>(null);
	let attachmentError = $state('');

	function toCents(val: string | number | null | undefined): number {
		if (val == null || val === '') return 0;
		const n = typeof val === 'number' ? val : Number(val);
		if (!Number.isFinite(n)) return 0;
		return Math.round(n * 100);
	}

	function centsToDollars(cents: number): string {
		return (cents / 100).toFixed(2);
	}

	function formatCurrency(val: string | number | null | undefined): string {
		if (val == null || val === '') return '—';
		const n = typeof val === 'number' ? val : Number(val);
		if (!Number.isFinite(n)) return String(val);
		return `$${n.toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		})}`;
	}

	function formatTimestamp(iso: string | null | undefined): string {
		if (!iso) return '—';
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

	function formatBytes(bytes: number): string {
		if (!Number.isFinite(bytes) || bytes < 1024) return `${bytes} B`;
		if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
		return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
	}

	function accountLabelForTx(tx: TransactionItemModel): string {
		return accountsById[tx.accountId] || tx.accountName || '';
	}

	// Allocates totalTargetCents proportionally across baseCents using integer math and assigns
	// any rounding remainder to the largest item so the sum matches totalTargetCents to the cent.
	function allocateProportionalCents(baseCents: number[], totalTargetCents: number): number[] {
		if (baseCents.length === 0) return [];
		const baseSum = baseCents.reduce((acc, c) => acc + c, 0);
		if (baseSum <= 0 || totalTargetCents <= 0) {
			return baseCents.map((c) => Math.max(0, c));
		}

		const allocated = baseCents.map((c) => Math.floor((c * totalTargetCents) / baseSum));
		let remainder = totalTargetCents - allocated.reduce((acc, c) => acc + c, 0);

		let largestIdx = 0;
		for (let i = 1; i < baseCents.length; i++) {
			if (baseCents[i] > baseCents[largestIdx]) {
				largestIdx = i;
			}
		}
		if (remainder !== 0) {
			allocated[largestIdx] = Math.max(0, allocated[largestIdx] + remainder);
		}
		return allocated;
	}

	function initializeDrafts(r: ReceiptDTO, txs: TransactionItemModel[]) {
		errorMsg = '';
		isClosedMonthError = false;
		if (txs.length === 0) {
			rows = [];
			return;
		}

		const txTargets = txs.map((tx) => Math.abs(toCents(tx.amount)));
		const totalTargetCents = txTargets.reduce((acc, c) => acc + c, 0);

		if (r.line_items.length === 0) {
			const seeded: SplitDraftRow[] = [];
			txs.forEach((tx, idx) => {
				if (tx.splits && tx.splits.length > 0) {
					tx.splits.forEach((sp, spIdx) => {
						seeded.push({
							key: `row-${idx}-${spIdx}`,
							transactionId: tx.id,
							description:
								sp.userNotes ||
								r.merchant_name ||
								tx.merchantClean ||
								tx.merchantRaw ||
								'Receipt item',
							amountStr: centsToDollars(Math.abs(toCents(sp.amount))),
							categoryId: sp.categoryId || ''
						});
					});
				} else {
					seeded.push({
						key: `row-${idx}`,
						transactionId: tx.id,
						description: r.merchant_name || tx.merchantClean || tx.merchantRaw || 'Receipt item',
						amountStr: centsToDollars(Math.abs(toCents(tx.amount))),
						categoryId: tx.categoryId || ''
					});
				}
			});
			rows = seeded;
			return;
		}

		const baseCents = r.line_items.map((it) => Math.max(0, toCents(it.amount)));
		const allocated = allocateProportionalCents(baseCents, totalTargetCents);

		// For multi-package orders, assign items to the first charge until its target is approached,
		// matching single-item charges cleanly when exact (e.g. $30 item + $70 charge).
		const txIds = txs.map((t) => t.id);
		const txById = new Map(txs.map((t) => [t.id, t]));
		const remainingPerTx = [...txTargets];
		const assignedTxIds: string[] = [];

		for (let i = 0; i < r.line_items.length; i++) {
			const itemCents = allocated[i];
			let chosenIdx = txIds.findIndex((_, idx) => remainingPerTx[idx] === itemCents);
			if (chosenIdx === -1) {
				chosenIdx = remainingPerTx.findIndex((rem) => rem >= itemCents);
			}
			if (chosenIdx === -1) {
				chosenIdx = 0;
			}
			remainingPerTx[chosenIdx] -= itemCents;
			assignedTxIds.push(txIds[chosenIdx]);
		}

		rows = r.line_items.map((it, idx) => {
			const txId = assignedTxIds[idx] ?? txIds[0];
			const chosenTx = txById.get(txId);
			return {
				key: it.id || `li-${idx}`,
				transactionId: txId,
				description: it.description,
				amountStr: centsToDollars(allocated[idx]),
				categoryId: it.suggested_category_id || chosenTx?.categoryId || ''
			};
		});
	}

	function revokeAllAttachmentUrls() {
		for (const url of Object.values(attachmentUrls)) {
			URL.revokeObjectURL(url);
		}
		attachmentUrls = {};
	}

	function resetSourceViewerState() {
		revokeAllAttachmentUrls();
		rawCache = {};
		rawLoading = false;
		rawError = '';
		selectedAttachmentId = null;
		attachmentLoadingId = null;
		attachmentError = '';
		copiedOrderId = false;
		if (copyTimer) {
			clearTimeout(copyTimer);
			copyTimer = null;
		}
	}

	function chooseDefaultSourceTab(r: ReceiptDTO): SourceTab {
		if (r.has_raw_text) return 'text';
		if (r.has_raw_html) return 'html';
		if (r.attachments.length > 0) return 'attachments';
		return 'text';
	}

	async function loadRawContent(r: ReceiptDTO) {
		if (!r.has_raw_html && !r.has_raw_text) return;
		if (rawCache[r.id]) return;

		const targetId = r.id;
		rawLoading = true;
		rawError = '';
		try {
			const content = await fetchReceiptRawContent(targetId);
			if (!open || receipt?.id !== targetId) return;
			rawCache = { ...rawCache, [targetId]: content };

			if (activeSourceTab === 'text' && !content.raw_text) {
				if (content.raw_html) {
					activeSourceTab = 'html';
				} else if (r.attachments.length > 0) {
					activeSourceTab = 'attachments';
				}
			} else if (activeSourceTab === 'html' && !content.raw_html) {
				if (content.raw_text) {
					activeSourceTab = 'text';
				} else if (r.attachments.length > 0) {
					activeSourceTab = 'attachments';
				}
			}
		} catch (err) {
			if (!open || receipt?.id !== targetId) return;
			rawError = err instanceof Error ? err.message : 'Failed to load original email content';
		} finally {
			if (receipt?.id === targetId || !open) {
				rawLoading = false;
			}
		}
	}

	let lastInitKey = '';
	let lastSourceReceiptId = '';

	$effect(() => {
		if (!dialogEl) return;
		if (open && receipt) {
			const currentReceipt = receipt;
			const currentTxs = transactions;
			const key = `${currentReceipt.id}:${currentTxs.map((t) => t.id).join(',')}`;
			untrack(() => {
				if (key !== lastInitKey) {
					lastInitKey = key;
					initializeDrafts(currentReceipt, currentTxs);
				}
				if (currentReceipt.id !== lastSourceReceiptId) {
					lastSourceReceiptId = currentReceipt.id;
					activeSourceTab = chooseDefaultSourceTab(currentReceipt);
					selectedAttachmentId = currentReceipt.attachments[0]?.id ?? null;
					attachmentError = '';
					rawError = '';
					if (currentReceipt.has_raw_html || currentReceipt.has_raw_text) {
						void loadRawContent(currentReceipt);
					}
				}
			});
			if (!dialogEl.open && typeof dialogEl.showModal === 'function') {
				dialogEl.showModal();
			} else if (!dialogEl.open) {
				dialogEl.setAttribute('open', '');
			}
		} else {
			untrack(() => {
				if (lastInitKey !== '' || lastSourceReceiptId !== '') {
					lastInitKey = '';
					lastSourceReceiptId = '';
					resetSourceViewerState();
				}
			});
			if (dialogEl.open) {
				if (typeof dialogEl.close === 'function') {
					dialogEl.close();
				} else {
					dialogEl.removeAttribute('open');
				}
			}
		}
	});

	onMount(() => {
		if (!dialogEl || 'closedBy' in HTMLDialogElement.prototype) return;
		const el = dialogEl;
		let pressedOutside = false;
		const isOutside = (e: PointerEvent) => {
			const r = el.getBoundingClientRect();
			return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
		};
		const onDown = (e: PointerEvent) => {
			pressedOutside = el.open && !isSubmitting && isOutside(e);
		};
		const onUp = (e: PointerEvent) => {
			if (pressedOutside && el.open && !isSubmitting && isOutside(e)) {
				el.close();
			}
			pressedOutside = false;
		};
		el.addEventListener('pointerdown', onDown);
		el.addEventListener('pointerup', onUp);
		return () => {
			el.removeEventListener('pointerdown', onDown);
			el.removeEventListener('pointerup', onUp);
		};
	});

	onDestroy(() => {
		revokeAllAttachmentUrls();
		if (copyTimer) {
			clearTimeout(copyTimer);
		}
	});

	let categoriesById = $derived.by(() => {
		const map: Record<string, string> = {};
		for (const c of categories) {
			map[c.id] = c.name;
		}
		return map;
	});

	let rawContent = $derived(receipt ? rawCache[receipt.id] ?? null : null);
	let preparedRawHtml = $derived(
		rawContent?.raw_html ? prepareEmailHtmlForIframe(rawContent.raw_html) : ''
	);

	let hasTextTab = $derived(
		Boolean(receipt?.has_raw_text || rawContent?.raw_text)
	);
	let hasHtmlTab = $derived(
		Boolean(receipt?.has_raw_html || rawContent?.raw_html)
	);
	let hasAttachmentsTab = $derived((receipt?.attachments.length ?? 0) > 0);

	let amazonOrderUrl = $derived.by(() => {
		if (!receipt?.order_id) return null;
		const orderId = receipt.order_id.trim();
		const isAmazon = /amazon/i.test(receipt.merchant_name || '');
		if (isAmazon && /^\d{3}-\d{7}-\d{7}$/.test(orderId)) {
			return `https://www.amazon.com/gp/your-account/order-details?orderID=${encodeURIComponent(orderId)}`;
		}
		return null;
	});

	let receiptFinancials = $derived.by(() => {
		if (!receipt) {
			return {
				total: '—',
				subtotal: '—',
				tax: '$0.00',
				shipping: '$0.00',
				discount: '$0.00'
			};
		}
		const hasTotal = receipt.total_amount != null && receipt.total_amount !== '';
		const totalCents = hasTotal ? toCents(receipt.total_amount) : null;
		const taxCents = toCents(receipt.tax_amount);
		const shipCents = toCents(receipt.shipping_amount);
		const discCents = toCents(receipt.discount_amount);

		let subtotalCents: number | null = null;
		if (receipt.line_items.length > 0) {
			subtotalCents = receipt.line_items.reduce((acc, it) => acc + toCents(it.amount), 0);
		} else if (totalCents !== null) {
			subtotalCents = Math.max(0, totalCents - taxCents - shipCents + discCents);
		}

		return {
			total: totalCents !== null ? `$${centsToDollars(totalCents)}` : '—',
			subtotal: subtotalCents !== null ? `$${centsToDollars(subtotalCents)}` : '—',
			tax: `$${centsToDollars(taxCents)}`,
			shipping: `$${centsToDollars(shipCents)}`,
			discount: discCents > 0 ? `-$${centsToDollars(discCents)}` : '$0.00'
		};
	});

	let perTxTotals = $derived.by(() => {
		return transactions.map((tx) => {
			const targetCents = Math.abs(toCents(tx.amount));
			const txRows = rows.filter((r) => r.transactionId === tx.id);
			const allocatedCents = txRows.reduce((acc, r) => acc + toCents(r.amountStr), 0);
			const currentCategory = tx.categoryId
				? categoriesById[tx.categoryId] || tx.categoryName || 'Uncategorized'
				: tx.categoryName || 'Uncategorized';
			return {
				tx,
				accountLabel: accountLabelForTx(tx),
				currentCategory,
				targetCents,
				allocatedCents,
				diffCents: allocatedCents - targetCents,
				rowCount: txRows.length
			};
		});
	});

	let allLinkedCategorized = $derived(
		transactions.length > 0 &&
			transactions.every((tx) =>
				Boolean(tx.categoryId || tx.plannedIncomeId || (tx.splits && tx.splits.length > 0))
			)
	);

	let canSubmit = $derived.by(() => {
		if (!receipt || transactions.length === 0 || isSubmitting) return false;
		if (perTxTotals.some((t) => t.rowCount === 0 || t.diffCents !== 0)) return false;
		return rows.every((r) => toCents(r.amountStr) > 0 && r.categoryId !== '');
	});

	async function handleCopyOrderId() {
		if (!receipt?.order_id) return;
		try {
			await navigator.clipboard?.writeText(receipt.order_id);
			copiedOrderId = true;
			if (copyTimer) clearTimeout(copyTimer);
			copyTimer = setTimeout(() => {
				copiedOrderId = false;
			}, 2000);
		} catch {
			// Clipboard API may be unavailable in restricted contexts
		}
	}

	async function loadAttachmentUrl(rId: string, attId: string): Promise<string | null> {
		const cacheKey = `${rId}:${attId}`;
		if (attachmentUrls[cacheKey]) {
			return attachmentUrls[cacheKey];
		}
		attachmentLoadingId = attId;
		attachmentError = '';
		try {
			const blob = await fetchReceiptAttachmentBlob(rId, attId);
			if (!open || receipt?.id !== rId) return null;
			const url = URL.createObjectURL(blob);
			attachmentUrls = { ...attachmentUrls, [cacheKey]: url };
			return url;
		} catch (err) {
			if (open && receipt?.id === rId) {
				attachmentError = err instanceof Error ? err.message : 'Failed to load attachment';
			}
			return null;
		} finally {
			if (attachmentLoadingId === attId) {
				attachmentLoadingId = null;
			}
		}
	}

	async function handlePreviewAttachment(att: ReceiptAttachmentMetaDTO) {
		if (!receipt) return;
		selectedAttachmentId = att.id;
		await loadAttachmentUrl(receipt.id, att.id);
	}

	async function handleDownloadAttachment(att: ReceiptAttachmentMetaDTO) {
		if (!receipt) return;
		const url = await loadAttachmentUrl(receipt.id, att.id);
		if (!url) return;
		const a = document.createElement('a');
		a.href = url;
		a.download = att.filename;
		document.body.appendChild(a);
		a.click();
		a.remove();
	}

	function addRow(txId: string) {
		const tx = transactions.find((t) => t.id === txId);
		rows = [
			...rows,
			{
				key: `custom-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
				transactionId: txId,
				description: '',
				amountStr: '0.00',
				categoryId: tx?.categoryId || ''
			}
		];
	}

	function removeRow(key: string) {
		rows = rows.filter((r) => r.key !== key);
	}

	function rebalanceTransaction(txId: string) {
		const tx = transactions.find((t) => t.id === txId);
		if (!tx) return;
		const targetCents = Math.abs(toCents(tx.amount));
		const txRowIndexes = rows
			.map((r, idx) => (r.transactionId === txId ? idx : -1))
			.filter((idx) => idx !== -1);
		if (txRowIndexes.length === 0) return;
		const sumOther = txRowIndexes
			.slice(0, -1)
			.reduce((acc, idx) => acc + toCents(rows[idx].amountStr), 0);
		const lastIdx = txRowIndexes[txRowIndexes.length - 1];
		const neededCents = Math.max(0, targetCents - sumOther);
		rows = rows.map((r, idx) =>
			idx === lastIdx ? { ...r, amountStr: centsToDollars(neededCents) } : r
		);
	}

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (!receipt || !canSubmit) return;
		isSubmitting = true;
		errorMsg = '';
		isClosedMonthError = false;

		try {
			const assignments: TransactionSplitAssignment[] = transactions.map((tx) => {
				const isExpense = tx.amount < 0;
				const txRows = rows.filter((r) => r.transactionId === tx.id);
				const splits = txRows.map((r) => {
					const cents = toCents(r.amountStr);
					const signed = isExpense ? -cents : cents;
					return {
						amount: centsToDollars(signed),
						category_id: r.categoryId,
						user_notes: r.description.trim()
					};
				});
				if (splits.length === 1) {
					return {
						transaction_id: tx.id,
						category_id: splits[0].category_id,
						splits
					};
				}
				return {
					transaction_id: tx.id,
					splits
				};
			});

			const updated = await applyReceiptSplits(receipt.id, assignments);
			onApplied(updated);
		} catch (err) {
			const msg = err instanceof Error ? err.message : 'Failed to apply splits';
			errorMsg = msg;
			isClosedMonthError = msg.toLowerCase().includes('closed');
		} finally {
			isSubmitting = false;
		}
	}

	function handleNativeClose() {
		if (dialogEl) dialogEl.returnValue = '';
		if (!isSubmitting) onClose();
	}

	function handleCancel(e: Event) {
		if (isSubmitting) e.preventDefault();
	}
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<dialog
	bind:this={dialogEl}
	aria-labelledby="receipt-split-modal-title"
	closedby={isSubmitting ? 'none' : 'any'}
	data-testid="receipt-split-modal"
	onclose={handleNativeClose}
	oncancel={handleCancel}
	class="m-auto w-[calc(100%-1.5rem)] max-w-5xl rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	{#if open && receipt}
		<form onsubmit={handleSubmit} class="p-5 sm:p-6 space-y-4">
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<div>
					<h1 id="receipt-split-modal-title" class="text-base font-semibold text-ink-primary">
						Review &amp; Apply Receipt Splits
					</h1>
					<p class="text-xs text-ink-secondary mt-0.5">
						{receipt.merchant_name || 'Unknown Merchant'} · Receipt Total {receiptFinancials.total}
						{#if receipt.tax_amount && Number(receipt.tax_amount) > 0}
							(Tax ${Number(receipt.tax_amount).toFixed(2)} proportionally allocated)
						{/if}
					</p>
				</div>
				<button
					type="button"
					aria-label="Close modal"
					disabled={isSubmitting}
					onclick={() => (typeof dialogEl?.close === 'function' ? dialogEl.close() : onClose())}
					class="rounded-lg p-1 text-ink-muted hover:bg-surface-hover hover:text-ink-primary disabled:opacity-40"
				>
					✕
				</button>
			</div>

			{#if errorMsg}
				<div
					role="alert"
					data-testid="split-modal-error"
					class="rounded-xl border border-status-danger/40 bg-status-danger-bg px-3.5 py-2.5 text-xs text-status-danger space-y-1"
				>
					<p class="font-semibold">
						{isClosedMonthError ? 'Closed Budget Month (409)' : 'Could not apply splits'}
					</p>
					<p>{errorMsg}</p>
				</div>
			{/if}

			<div class="grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
				<!-- Left Reference Pane -->
				<section
					aria-label="Receipt & Source Details"
					data-testid="receipt-reference-pane"
					class="lg:col-span-5 space-y-4"
				>
					<div class="rounded-xl border border-border bg-subtle/40 p-3.5 space-y-3">
						<div class="flex items-start justify-between gap-2">
							<h2 class="text-xs font-bold uppercase tracking-wide text-ink-secondary">
								Receipt &amp; Source Details
							</h2>
							<span class="inline-flex items-center px-1.5 py-0.5 rounded border border-border bg-surface text-[10px] font-medium text-ink-secondary">
								{receipt.source}
							</span>
						</div>

						<div class="space-y-1.5">
							<div class="text-sm font-bold text-ink-primary break-words">
								{receipt.merchant_name || 'Unknown Merchant'}
							</div>

							{#if receipt.subject}
								<p
									data-testid="receipt-subject"
									class="text-xs text-ink-primary break-words whitespace-normal leading-snug"
								>
									{receipt.subject}
								</p>
							{/if}

							{#if receipt.sender_email}
								<p class="text-[11px] text-ink-secondary break-all">
									From: <span class="font-mono text-ink-primary">{receipt.sender_email}</span>
								</p>
							{/if}

							<div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-ink-secondary">
								<span>
									Date: <strong class="text-ink-primary">{receipt.receipt_date || 'Unknown'}</strong>
								</span>
								<span>
									Received: <strong class="text-ink-primary">{formatTimestamp(receipt.created_at)}</strong>
								</span>
							</div>

							{#if receipt.order_id}
								<div class="flex flex-wrap items-center gap-2 pt-0.5">
									<span class="text-[11px] text-ink-secondary">
										Order: <span class="font-mono text-ink-primary" data-testid="receipt-order-id">{receipt.order_id}</span>
									</span>
									<button
										type="button"
										data-testid="copy-order-id-btn"
										onclick={handleCopyOrderId}
										class="px-1.5 py-0.5 rounded border border-border bg-surface hover:bg-surface-hover text-[10px] font-medium text-ink-secondary hover:text-ink-primary"
									>
										{copiedOrderId ? 'Copied!' : 'Copy'}
									</button>
									{#if amazonOrderUrl}
										<a
											href={amazonOrderUrl}
											target="_blank"
											rel="noopener noreferrer"
											data-testid="amazon-order-link"
											class="text-[11px] font-medium text-accent-pop hover:underline"
										>
											View on Amazon ↗
										</a>
									{/if}
								</div>
							{/if}
						</div>

						<!-- Financial Breakdown -->
						<div class="grid grid-cols-2 sm:grid-cols-3 gap-2 pt-2 border-t border-border/70">
							<div class="rounded-lg border border-border bg-canvas px-2.5 py-1.5">
								<div class="text-[10px] text-ink-muted uppercase font-semibold">Total</div>
								<div class="text-xs font-mono font-bold text-ink-primary">{receiptFinancials.total}</div>
							</div>
							<div class="rounded-lg border border-border bg-canvas px-2.5 py-1.5">
								<div class="text-[10px] text-ink-muted uppercase font-semibold">Subtotal</div>
								<div class="text-xs font-mono font-semibold text-ink-primary">{receiptFinancials.subtotal}</div>
							</div>
							<div class="rounded-lg border border-border bg-canvas px-2.5 py-1.5">
								<div class="text-[10px] text-ink-muted uppercase font-semibold">Tax</div>
								<div class="text-xs font-mono text-ink-primary">{receiptFinancials.tax}</div>
							</div>
							<div class="rounded-lg border border-border bg-canvas px-2.5 py-1.5">
								<div class="text-[10px] text-ink-muted uppercase font-semibold">Shipping</div>
								<div class="text-xs font-mono text-ink-primary">{receiptFinancials.shipping}</div>
							</div>
							<div class="rounded-lg border border-border bg-canvas px-2.5 py-1.5">
								<div class="text-[10px] text-ink-muted uppercase font-semibold">Discount</div>
								<div class="text-xs font-mono text-ink-primary">{receiptFinancials.discount}</div>
							</div>
						</div>
					</div>

					<!-- Original Parsed Line Items -->
					<div class="rounded-xl border border-border bg-subtle/40 p-3.5 space-y-2">
						<div class="flex items-center justify-between gap-2">
							<h3 class="text-xs font-bold uppercase tracking-wide text-ink-secondary">
								Original Parsed Line Items ({receipt.line_items.length})
							</h3>
							{#if receipt.line_items.length > 0}
								<span class="text-[10px] text-ink-muted">Pre-tax reference</span>
							{/if}
						</div>

						{#if receipt.line_items.length > 0}
							<ul data-testid="original-line-items" class="divide-y divide-border/70">
								{#each receipt.line_items as item (item.id)}
									<li class="py-1.5 flex items-start justify-between gap-2 text-xs">
										<div class="min-w-0 space-y-0.5">
											<div class="text-ink-primary break-words">
												{item.description}
												{#if item.quantity > 1}
													<span class="ml-1 text-[11px] font-mono text-ink-muted">×{item.quantity}</span>
												{/if}
											</div>
											{#if item.suggested_category_id && categoriesById[item.suggested_category_id]}
												<span class="inline-flex items-center px-1.5 py-0.5 rounded bg-accent-tint text-accent-pop text-[10px] font-medium">
													{categoriesById[item.suggested_category_id]}
												</span>
											{/if}
										</div>
										<span class="font-mono font-medium text-ink-primary shrink-0">
											{formatCurrency(item.amount)}
										</span>
									</li>
								{/each}
							</ul>
						{:else}
							<div
								data-testid="empty-line-items-notice"
								class="rounded-lg border border-border bg-canvas px-3 py-2.5 text-xs text-ink-secondary leading-relaxed"
							>
								No itemized prices were parsed from this receipt. Check the original email or attachment preview below to verify individual items, then adjust or add split rows on the right.
							</div>
						{/if}
					</div>

					<!-- Original Email & Attachments Viewer -->
					<div
						data-testid="receipt-source-viewer"
						class="rounded-xl border border-border bg-subtle/40 p-3.5 space-y-2.5"
					>
						<h3 class="text-xs font-bold uppercase tracking-wide text-ink-secondary">
							Original Email &amp; Attachments
						</h3>

						{#if hasTextTab || hasHtmlTab || hasAttachmentsTab}
							<div role="tablist" aria-label="Receipt source views" class="flex flex-wrap gap-1.5 border-b border-border pb-2">
								{#if hasTextTab}
									<button
										type="button"
										role="tab"
										aria-selected={activeSourceTab === 'text'}
										data-testid="source-tab-text"
										onclick={() => (activeSourceTab = 'text')}
										class="px-2.5 py-1 rounded-lg text-[11px] font-semibold transition-colors {activeSourceTab === 'text'
											? 'bg-accent-primary text-accent-primary-text'
											: 'bg-canvas border border-border text-ink-secondary hover:text-ink-primary'}"
									>
										Email Text
									</button>
								{/if}
								{#if hasHtmlTab}
									<button
										type="button"
										role="tab"
										aria-selected={activeSourceTab === 'html'}
										data-testid="source-tab-html"
										onclick={() => (activeSourceTab = 'html')}
										class="px-2.5 py-1 rounded-lg text-[11px] font-semibold transition-colors {activeSourceTab === 'html'
											? 'bg-accent-primary text-accent-primary-text'
											: 'bg-canvas border border-border text-ink-secondary hover:text-ink-primary'}"
									>
										Email HTML
									</button>
								{/if}
								{#if hasAttachmentsTab}
									<button
										type="button"
										role="tab"
										aria-selected={activeSourceTab === 'attachments'}
										data-testid="source-tab-attachments"
										onclick={() => (activeSourceTab = 'attachments')}
										class="px-2.5 py-1 rounded-lg text-[11px] font-semibold transition-colors {activeSourceTab === 'attachments'
											? 'bg-accent-primary text-accent-primary-text'
											: 'bg-canvas border border-border text-ink-secondary hover:text-ink-primary'}"
									>
										Attachments ({receipt.attachments.length})
									</button>
								{/if}
							</div>

							{#if activeSourceTab === 'text'}
								{#if rawLoading}
									<div data-testid="receipt-raw-loading" class="p-3 text-xs text-ink-secondary">
										Loading original email...
									</div>
								{:else if rawError}
									<div data-testid="receipt-raw-error" class="rounded-lg border border-status-danger/40 bg-status-danger-bg px-3 py-2 text-xs text-status-danger flex items-center justify-between gap-2">
										<span>{rawError}</span>
										<button
											type="button"
											onclick={() => receipt && loadRawContent(receipt)}
											class="underline font-semibold shrink-0"
										>
											Retry
										</button>
									</div>
								{:else if rawContent?.raw_text}
									<pre
										data-testid="receipt-raw-text"
										class="max-h-72 overflow-auto rounded-lg border border-border bg-canvas p-3 text-[11px] leading-relaxed text-ink-primary whitespace-pre-wrap break-words font-mono"
									>{rawContent.raw_text}</pre>
								{:else}
									<p class="text-xs text-ink-muted py-2">No plain-text email body available.</p>
								{/if}
							{:else if activeSourceTab === 'html'}
								{#if rawLoading}
									<div data-testid="receipt-raw-loading" class="p-3 text-xs text-ink-secondary">
										Loading original email...
									</div>
								{:else if rawError}
									<div data-testid="receipt-raw-error" class="rounded-lg border border-status-danger/40 bg-status-danger-bg px-3 py-2 text-xs text-status-danger flex items-center justify-between gap-2">
										<span>{rawError}</span>
										<button
											type="button"
											onclick={() => receipt && loadRawContent(receipt)}
											class="underline font-semibold shrink-0"
										>
											Retry
										</button>
									</div>
								{:else if rawContent?.raw_html}
									<iframe
										title={`Original email HTML for ${receipt.merchant_name || 'receipt'}`}
										sandbox="allow-popups allow-popups-to-escape-sandbox"
										referrerpolicy="no-referrer"
										srcdoc={preparedRawHtml}
										data-testid="receipt-raw-html-iframe"
										class="w-full h-72 rounded-lg border border-border bg-white"
									></iframe>
								{:else}
									<p class="text-xs text-ink-muted py-2">No HTML email body available.</p>
								{/if}
							{:else if activeSourceTab === 'attachments'}
								<div class="space-y-2.5">
									{#if attachmentError}
										<div class="rounded-lg border border-status-danger/40 bg-status-danger-bg px-3 py-2 text-xs text-status-danger">
											{attachmentError}
										</div>
									{/if}

									<ul class="space-y-1.5">
										{#each receipt.attachments as att (att.id)}
											{@const cachedUrl = attachmentUrls[`${receipt.id}:${att.id}`]}
											<li class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-canvas px-2.5 py-2 text-xs">
												<div class="min-w-0">
													<div class="font-medium text-ink-primary truncate">{att.filename}</div>
													<div class="text-[10px] text-ink-muted">
														{att.content_type} · {formatBytes(att.size_bytes)}
													</div>
												</div>
												<div class="flex items-center gap-2 shrink-0">
													<button
														type="button"
														data-testid={`preview-attachment-${att.id}`}
														disabled={attachmentLoadingId === att.id}
														onclick={() => handlePreviewAttachment(att)}
														class="px-2 py-1 rounded border border-border bg-subtle hover:bg-surface-hover text-[11px] font-medium text-accent-pop"
													>
														{attachmentLoadingId === att.id ? 'Loading...' : 'Preview'}
													</button>
													{#if cachedUrl}
														<a
															href={cachedUrl}
															download={att.filename}
															data-testid={`download-attachment-${att.id}`}
															class="px-2 py-1 rounded border border-border bg-subtle hover:bg-surface-hover text-[11px] font-medium text-ink-primary"
														>
															Download
														</a>
													{:else}
														<button
															type="button"
															data-testid={`download-attachment-${att.id}`}
															disabled={attachmentLoadingId === att.id}
															onclick={() => handleDownloadAttachment(att)}
															class="px-2 py-1 rounded border border-border bg-subtle hover:bg-surface-hover text-[11px] font-medium text-ink-primary"
														>
															Download
														</button>
													{/if}
												</div>
											</li>
										{/each}
									</ul>

									{#if selectedAttachmentId}
										{@const selAtt = receipt.attachments.find((a) => a.id === selectedAttachmentId)}
										{@const selUrl = selAtt ? attachmentUrls[`${receipt.id}:${selAtt.id}`] : undefined}
										{#if selAtt && selUrl}
											<div data-testid="attachment-inline-preview" class="pt-1">
												{#if selAtt.content_type.startsWith('image/')}
													<img
														src={selUrl}
														alt={selAtt.filename}
														class="max-h-72 w-full rounded-lg border border-border bg-canvas object-contain"
													/>
												{:else if selAtt.content_type === 'application/pdf'}
													<iframe
														src={selUrl}
														title={selAtt.filename}
														class="w-full h-72 rounded-lg border border-border bg-canvas"
													></iframe>
												{:else}
													<div class="rounded-lg border border-border bg-canvas p-3 text-center text-xs text-ink-secondary">
														Inline preview is not supported for {selAtt.content_type}. Use Download above.
													</div>
												{/if}
											</div>
										{/if}
									{/if}
								</div>
							{/if}
						{:else}
							<p class="text-xs text-ink-muted">
								No original email body or attachments are stored for this receipt.
							</p>
						{/if}
					</div>
				</section>

				<!-- Right Split Editor Pane -->
				<section
					aria-label="Split Allocation"
					data-testid="receipt-split-editor-pane"
					class="lg:col-span-7 space-y-4"
				>
					<div class="flex items-center justify-between gap-2">
						<h2 class="text-xs font-bold uppercase tracking-wide text-ink-secondary">
							Split Allocation
						</h2>
						{#if transactions.length > 0}
							<span class="text-[11px] text-ink-muted">
								{transactions.length} linked {transactions.length === 1 ? 'charge' : 'charges'}
							</span>
						{/if}
					</div>

					{#if transactions.length === 0}
						<div class="rounded-xl border border-status-warn/40 bg-status-warn-bg p-3 text-xs text-status-warn">
							Linked bank transaction details could not be loaded. Refresh the page and try again.
						</div>
					{:else}
						<!-- Linked bank charge summary cards -->
						<div
							class="grid grid-cols-1 gap-2.5 {transactions.length >= 2
								? 'sm:grid-cols-2'
								: 'sm:grid-cols-1'}"
						>
							{#each perTxTotals as info (info.tx.id)}
								<div
									data-testid="linked-charge-card"
									class="rounded-xl border p-3 text-xs space-y-1.5 {info.diffCents === 0 && info.rowCount > 0
										? 'border-status-good/40 bg-status-good-bg/40'
										: 'border-status-warn/40 bg-status-warn-bg/40'}"
								>
									<div class="flex items-start justify-between gap-2">
										<div class="min-w-0 space-y-0.5">
											<div class="font-semibold text-ink-primary break-words">
												{info.tx.merchantClean || info.tx.merchantRaw}
											</div>
											{#if info.tx.merchantClean && info.tx.merchantClean !== info.tx.merchantRaw}
												<div class="text-[10px] text-ink-muted truncate">
													Raw: {info.tx.merchantRaw}
												</div>
											{/if}
										</div>
										{#if info.accountLabel}
											<span
												data-testid="charge-account-badge"
												class="shrink-0 inline-flex items-center px-2 py-0.5 rounded-full border border-border bg-surface text-[10px] font-semibold text-ink-primary"
											>
												{info.accountLabel}
											</span>
										{/if}
									</div>

									<div class="flex flex-wrap items-center justify-between gap-1 text-[11px] text-ink-secondary">
										<span>{info.tx.transactionDate}</span>
										<span class="truncate">
											Category: <strong class="text-ink-primary">{info.currentCategory}</strong>
										</span>
									</div>

									<div class="flex items-center justify-between font-mono text-[11px] pt-1 border-t border-border/50">
										<span>Allocated: <strong>${centsToDollars(info.allocatedCents)}</strong></span>
										<span>Target: <strong>${centsToDollars(info.targetCents)}</strong></span>
									</div>

									{#if info.diffCents !== 0}
										<div class="flex items-center justify-between text-[11px] text-status-danger font-medium">
											<span>
												{info.diffCents > 0 ? 'Over' : 'Short'} by ${centsToDollars(Math.abs(info.diffCents))}
											</span>
											{#if info.rowCount > 0}
												<button
													type="button"
													onclick={() => rebalanceTransaction(info.tx.id)}
													class="underline font-semibold"
												>
													Auto-balance
												</button>
											{/if}
										</div>
									{/if}
								</div>
							{/each}
						</div>

						<!-- Split line items (2-row compact layout per split card so Bank Charge never truncates) -->
						<div class="space-y-2.5">
							{#each rows as row, idx (row.key)}
								<div
									data-testid="split-row-card"
									class="rounded-xl border border-border bg-subtle/40 p-3 space-y-2.5"
								>
									<div class="grid grid-cols-1 sm:grid-cols-12 gap-2.5 items-end">
										<div class="sm:col-span-7">
											<label for={`split-desc-${idx}`} class="block text-[10px] font-semibold text-ink-secondary mb-1">
												Description / Note
											</label>
											<input
												id={`split-desc-${idx}`}
												type="text"
												bind:value={row.description}
												placeholder="Item description"
												class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs text-ink-primary"
											/>
										</div>

										<div class="sm:col-span-4">
											<label for={`split-amt-${idx}`} class="block text-[10px] font-semibold text-ink-secondary mb-1">
												Amount ($)
											</label>
											<input
												id={`split-amt-${idx}`}
												type="number"
												step="0.01"
												min="0.01"
												bind:value={row.amountStr}
												required
												class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono text-ink-primary"
											/>
										</div>

										<div class="sm:col-span-1 flex justify-end">
											<button
												type="button"
												aria-label="Remove split row"
												disabled={rows.length <= transactions.length}
												onclick={() => removeRow(row.key)}
												class="px-2 py-1.5 rounded-lg text-xs text-status-danger hover:bg-status-danger-bg/60 disabled:opacity-30"
											>
												✕
											</button>
										</div>
									</div>

									<div class="grid grid-cols-1 sm:grid-cols-12 gap-2.5 items-start">
										<div class={transactions.length > 1 ? 'sm:col-span-6' : 'sm:col-span-12'}>
											<label for={`split-cat-${idx}`} class="block text-[10px] font-semibold text-ink-secondary mb-1">
												Category
											</label>
											<CategorySearchPicker
												id={`split-cat-${idx}`}
												ariaLabel="Category"
												{categories}
												bind:value={row.categoryId}
												collapsible
												fallbackLabel="Select category..."
												testIdPrefix={`split-cat-${idx}`}
											/>
										</div>

										{#if transactions.length > 1}
											<div class="sm:col-span-6">
												<label for={`split-tx-${idx}`} class="block text-[10px] font-semibold text-ink-secondary mb-1">
													Bank Charge
												</label>
												<select
													id={`split-tx-${idx}`}
													bind:value={row.transactionId}
													class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs text-ink-primary"
												>
													{#each transactions as tx (tx.id)}
														{@const acctName = accountLabelForTx(tx)}
														<option value={tx.id}>
															${Math.abs(tx.amount).toFixed(2)} · {tx.transactionDate}{acctName ? ` · ${acctName}` : ''}
														</option>
													{/each}
												</select>
											</div>
										{/if}
									</div>
								</div>
							{/each}

							<div class="flex flex-wrap gap-2">
								{#each transactions as tx (tx.id)}
									{@const acctName = accountLabelForTx(tx)}
									<button
										type="button"
										onclick={() => addRow(tx.id)}
										class="px-2.5 py-1 rounded-lg border border-border bg-subtle hover:bg-surface-hover text-xs font-medium text-ink-secondary hover:text-ink-primary"
									>
										+ Add Split Row{transactions.length > 1
											? ` ($${Math.abs(tx.amount).toFixed(2)}${acctName ? ` · ${acctName}` : ''})`
											: ''}
									</button>
								{/each}
							</div>
						</div>
					{/if}
				</section>
			</div>

			<div class="flex flex-wrap items-center justify-end gap-2 border-t border-border pt-3">
				{#if allLinkedCategorized && onKeepExisting}
					<button
						type="button"
						disabled={isSubmitting}
						data-testid="modal-keep-existing-btn"
						onclick={() => onKeepExisting(receipt)}
						class="mr-auto px-3.5 py-2 rounded-lg text-xs font-semibold bg-status-good text-white hover:opacity-90 disabled:opacity-40"
					>
						Keep Existing
					</button>
				{/if}
				<button
					type="button"
					disabled={isSubmitting}
					onclick={() => (typeof dialogEl?.close === 'function' ? dialogEl.close() : onClose())}
					class="px-3.5 py-2 rounded-lg text-xs font-medium border border-border bg-subtle hover:bg-surface-hover text-ink-primary"
				>
					Cancel
				</button>
				<button
					type="submit"
					disabled={!canSubmit}
					data-testid="submit-apply-splits-btn"
					class="px-4 py-2 rounded-lg text-xs font-semibold bg-accent-primary text-accent-primary-text hover:opacity-90 disabled:opacity-40"
				>
					{isSubmitting ? 'Applying...' : 'Apply Splits'}
				</button>
			</div>
		</form>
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

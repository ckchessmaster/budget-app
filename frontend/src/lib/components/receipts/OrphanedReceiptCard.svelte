<script lang="ts">
	import { onDestroy } from 'svelte';
	import type { ReceiptAttachmentMetaDTO, ReceiptDTO } from '$lib/api/receipts';
	import type { TransactionItemModel } from '$lib/types/transaction';

	interface Props {
		receipt: ReceiptDTO;
		canEdit: boolean;
		categoriesById?: Record<string, string>;
		accountsById?: Record<string, string>;
		linkedTransactions?: TransactionItemModel[];
		highlighted?: boolean;
		busy?: boolean;
		parsing?: boolean;
		onReviewSplits?: (receipt: ReceiptDTO) => void;
		onKeepExisting?: (receipt: ReceiptDTO) => void;
		onTryMatch?: (receipt: ReceiptDTO) => void;
		onLink?: (receipt: ReceiptDTO) => void;
		onUnlink?: (receipt: ReceiptDTO) => void;
		onConvert?: (receipt: ReceiptDTO) => void;
		onEdit?: (receipt: ReceiptDTO) => void;
		onDismiss?: (receipt: ReceiptDTO) => void;
		onViewAttachment?: (receipt: ReceiptDTO, att: ReceiptAttachmentMetaDTO) => void;
		onDeleteAttachment?: (receipt: ReceiptDTO, att: ReceiptAttachmentMetaDTO) => void;
		onViewEmail?: (receipt: ReceiptDTO) => void;
		onReparse?: (receipt: ReceiptDTO) => void;
	}

	let {
		receipt,
		canEdit,
		categoriesById = {},
		accountsById = {},
		linkedTransactions = [],
		highlighted = false,
		busy = false,
		parsing = false,
		onReviewSplits,
		onKeepExisting,
		onTryMatch,
		onLink,
		onUnlink,
		onConvert,
		onEdit,
		onDismiss,
		onViewAttachment,
		onDeleteAttachment,
		onViewEmail,
		onReparse
	}: Props = $props();

	let copiedOrderId = $state(false);
	let copyTimer: ReturnType<typeof setTimeout> | null = null;
	let confirmingUnlink = $state(false);

	$effect(() => {
		// Reset inline unlink confirmation when the receipt identity or status changes.
		void receipt.id;
		void receipt.status;
		confirmingUnlink = false;
	});

	onDestroy(() => {
		if (copyTimer) clearTimeout(copyTimer);
	});

	let isMatched = $derived(
		receipt.status === 'MATCHED_SINGLE' || receipt.status === 'MATCHED_MULTI'
	);
	let canChangeMatch = $derived(
		canEdit &&
			(receipt.status === 'MATCHED_SINGLE' ||
				receipt.status === 'MATCHED_MULTI' ||
				receipt.status === 'MANUAL')
	);
	let canReviewSplits = $derived(canEdit && isMatched && !receipt.splits_applied);
	let allLinkedCategorized = $derived(
		linkedTransactions.length > 0 &&
			linkedTransactions.every((tx) =>
				Boolean(tx.categoryId || tx.plannedIncomeId || (tx.splits && tx.splits.length > 0))
			)
	);
	let canResolveUnmatched = $derived(
		canEdit && (receipt.status === 'UNMATCHED' || receipt.status === 'ORPHANED')
	);
	let canModify = $derived(canEdit && receipt.status !== 'DISMISSED');
	let hasRawEmail = $derived(Boolean(receipt.has_raw_html || receipt.has_raw_text));
	// Amazon sends one email per order lifecycle stage. Surplus copies are parked
	// against this receipt rather than shown as their own cards, so count them here
	// and let the modal's switcher expose them.
	let companionCount = $derived(receipt.companion_emails?.length ?? 0);
	let hasAnyRawEmail = $derived(hasRawEmail || companionCount > 0);
	let totalEmailCount = $derived(companionCount + (hasRawEmail ? 1 : 0));
	// Uploaded receipts show extracted text, not an email: label the button accordingly.
	let rawContentLabel = $derived(
		receipt.source === 'UPLOAD'
			? 'View OCR Text'
			: companionCount > 0
				? `View Email (${totalEmailCount})`
				: 'View Email'
	);
	let hasParseWarnings = $derived(
		Boolean(receipt.parse_warnings && receipt.parse_warnings.length > 0)
	);
	let canReparse = $derived(
		canEdit && !parsing && receipt.source === 'UPLOAD' && receipt.attachments.length > 0
	);
	let showSenderEmail = $derived(
		Boolean(
			receipt.sender_email &&
				receipt.sender_email !== 'manual@local' &&
				receipt.sender_email !== 'upload@local'
		)
	);
	let receivedTimestamp = $derived(formatTimestamp(receipt.created_at));
	let isAmazonOrder = $derived(
		Boolean(
			receipt.order_id &&
				receipt.merchant_name?.toLowerCase().includes('amazon') &&
				/^\d{3}-\d{7}-\d{7}$/.test(receipt.order_id)
		)
	);
	let subtotalAmount = $derived.by(() => {
		if (receipt.total_amount == null || receipt.total_amount === '') return null;
		const total = Number(receipt.total_amount);
		if (!Number.isFinite(total)) return null;
		const tax = Number(receipt.tax_amount ?? 0) || 0;
		const ship = Number(receipt.shipping_amount ?? 0) || 0;
		const disc = Number(receipt.discount_amount ?? 0) || 0;
		if (tax === 0 && ship === 0 && disc === 0) return null;
		const sub = Math.round((total - tax - ship + disc) * 100) / 100;
		return sub > 0 ? sub : null;
	});

	async function copyOrderId() {
		if (!receipt.order_id) return;
		try {
			await navigator.clipboard?.writeText(receipt.order_id);
		} catch {
			// Ignore clipboard failures in restricted environments
		}
		copiedOrderId = true;
		if (copyTimer) clearTimeout(copyTimer);
		copyTimer = setTimeout(() => {
			copiedOrderId = false;
		}, 2000);
	}

	function formatTimestamp(iso: string | null | undefined): string {
		if (!iso) return '';
		const d = new Date(iso);
		if (Number.isNaN(d.getTime())) return '';
		return d.toLocaleString('en-US', {
			month: 'short',
			day: 'numeric',
			year: 'numeric',
			hour: 'numeric',
			minute: '2-digit'
		});
	}

	function formatCurrency(val: string | null | undefined): string {
		if (val == null || val === '') return '—';
		const n = Number(val);
		if (!Number.isFinite(n)) return val;
		return `$${n.toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		})}`;
	}

	function formatBytes(bytes: number): string {
		if (!Number.isFinite(bytes) || bytes < 1024) return `${bytes} B`;
		if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
		return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
	}

	function statusBadgeClass(status: ReceiptDTO['status']): string {
		switch (status) {
			case 'MATCHED_SINGLE':
			case 'MATCHED_MULTI':
				return 'bg-status-good-bg text-status-good border-status-good/30';
			case 'ORPHANED':
				return 'bg-status-danger-bg text-status-danger border-status-danger/30';
			case 'UNMATCHED':
				return 'bg-status-warn-bg text-status-warn border-status-warn/30';
			case 'MANUAL':
				return 'bg-accent-tint text-accent-pop border-accent-pop/30';
			case 'DISMISSED':
			case 'HANDLED_SYSTEM':
			default:
				return 'bg-subtle text-ink-secondary border-border';
		}
	}

	function parseMethodLabel(method: string | null | undefined): string | null {
		if (!method) return null;
		switch (method) {
			case 'vision_llm':
			case 'vision_pdf':
				return 'Vision AI';
			case 'ocr_image':
			case 'ocr_pdf':
				return 'OCR';
			case 'html_walmart':
			case 'html_amazon':
			case 'html_target':
				return 'Email Parser';
			default:
				if (method.startsWith('text_') || method.startsWith('html_')) return 'Email Parser';
				if (method === 'manual') return 'Manual';
				return method;
		}
	}

	function statusLabel(status: ReceiptDTO['status']): string {
		switch (status) {
			case 'MATCHED_SINGLE':
				return 'Matched (1 charge)';
			case 'MATCHED_MULTI':
				return 'Matched (Multi-package)';
			case 'ORPHANED':
				return 'Orphaned (7d+ unmatched)';
			case 'UNMATCHED':
				return 'Pending Match';
			case 'MANUAL':
				return 'Manual Transaction';
			case 'DISMISSED':
				return 'Dismissed';
			case 'HANDLED_SYSTEM':
				return 'System Email';
			default:
				return status;
		}
	}
</script>

<article
	data-testid="receipt-card"
	data-receipt-id={receipt.id}
	class="rounded-2xl border bg-surface p-4 sm:p-5 space-y-3 transition-colors {highlighted
		? 'border-accent-pop ring-2 ring-accent-pop/40 bg-accent-tint/15'
		: 'border-border'}"
>
	<div class="flex flex-wrap items-start justify-between gap-3">
		<div class="min-w-0 flex-1 space-y-1">
			<div class="flex flex-wrap items-center gap-1.5">
				<h2 class="text-sm font-bold text-ink-primary truncate">
					{receipt.merchant_name || 'Unknown Merchant'}
				</h2>
				<span
					data-testid="receipt-status-badge"
					class="inline-flex items-center px-2 py-0.5 rounded-full border text-[11px] font-semibold {statusBadgeClass(
						receipt.status
					)}"
				>
					{statusLabel(receipt.status)}
				</span>
				{#if parsing && !receipt.parse_error}
					<span
						data-testid="receipt-scanning-badge"
						class="inline-flex items-center px-2 py-0.5 rounded-full border border-accent-pop/30 bg-accent-tint text-accent-pop text-[11px] font-semibold animate-pulse"
					>
						Scanning…
					</span>
				{/if}
				{#if receipt.splits_applied}
					<span
						data-testid="receipt-splits-applied-badge"
						class="inline-flex items-center px-2 py-0.5 rounded-full border border-status-good/30 bg-status-good-bg text-status-good text-[11px] font-semibold"
					>
						Splits Applied
					</span>
				{/if}
				<span
					class="inline-flex items-center px-1.5 py-0.5 rounded bg-subtle border border-border text-[10px] font-medium text-ink-secondary"
				>
					{receipt.source}
				</span>
				{#if parseMethodLabel(receipt.parse_method)}
					<span
						data-testid="receipt-parse-method-badge"
						title={`Parsed with ${receipt.parse_method}`}
						class="inline-flex items-center px-1.5 py-0.5 rounded border text-[10px] font-semibold {receipt.parse_method?.startsWith('vision_')
							? 'border-accent-pop/30 bg-accent-tint text-accent-pop'
							: 'border-border bg-subtle text-ink-secondary'}"
					>
						{parseMethodLabel(receipt.parse_method)}
					</span>
				{/if}
			</div>

			<div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-ink-secondary">
				<span>Date: <strong class="text-ink-primary">{receipt.receipt_date || 'Unknown'}</strong></span>
				{#if receipt.order_id}
					<span class="inline-flex items-center gap-1.5 font-mono text-[11px]">
						<span>Order #{receipt.order_id}</span>
						<button
							type="button"
							data-testid="copy-order-id-btn"
							aria-label={`Copy order ID ${receipt.order_id}`}
							onclick={copyOrderId}
							class="px-1.5 py-0.5 rounded border border-border bg-subtle hover:bg-surface-hover text-[10px] font-sans text-ink-secondary hover:text-ink-primary transition-colors"
						>
							{copiedOrderId ? 'Copied' : 'Copy'}
						</button>
						{#if isAmazonOrder}
							<a
								href={`https://www.amazon.com/gp/your-account/order-details?orderID=${encodeURIComponent(receipt.order_id)}`}
								target="_blank"
								rel="noopener noreferrer"
								data-testid="amazon-order-link"
								class="font-sans text-[11px] font-medium text-accent-pop hover:underline"
							>
								View on Amazon ↗
							</a>
						{/if}
					</span>
				{/if}
				{#if receipt.linked_transaction_ids.length > 0}
					<span class="text-status-good font-medium">
						{receipt.linked_transaction_ids.length} linked bank {receipt.linked_transaction_ids.length === 1
							? 'charge'
							: 'charges'}
					</span>
				{/if}
			</div>

			{#if showSenderEmail || receivedTimestamp}
				<div class="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-ink-muted">
					{#if showSenderEmail}
						<span data-testid="receipt-sender-email">
							From <span class="text-ink-secondary">{receipt.sender_email}</span>
						</span>
					{/if}
					{#if receivedTimestamp}
						<span data-testid="receipt-received-at">Received {receivedTimestamp}</span>
					{/if}
				</div>
			{/if}

			{#if receipt.subject}
				<p data-testid="receipt-subject" class="text-[11px] text-ink-muted line-clamp-2 break-words">
					{receipt.subject}
				</p>
			{/if}
		</div>

		<div class="text-right shrink-0 space-y-0.5">
			<div class="text-base font-mono font-bold text-ink-primary">
				{formatCurrency(receipt.total_amount)}
			</div>
			<div class="flex flex-wrap justify-end gap-1.5 text-[10px] text-ink-secondary font-mono">
				{#if subtotalAmount !== null}
					<span data-testid="receipt-subtotal">Sub {formatCurrency(String(subtotalAmount))}</span>
				{/if}
				{#if receipt.tax_amount && Number(receipt.tax_amount) > 0}
					<span>Tax {formatCurrency(receipt.tax_amount)}</span>
				{/if}
				{#if receipt.shipping_amount && Number(receipt.shipping_amount) > 0}
					<span>Ship {formatCurrency(receipt.shipping_amount)}</span>
				{/if}
				{#if receipt.discount_amount && Number(receipt.discount_amount) > 0}
					<span>Disc -{formatCurrency(receipt.discount_amount)}</span>
				{/if}
			</div>
		</div>
	</div>

	{#if parsing && !receipt.parse_error}
		<div
			role="status"
			data-testid="receipt-parsing-banner"
			class="rounded-xl border border-accent-pop/30 bg-accent-tint/40 px-3 py-2 text-xs text-ink-primary flex items-center gap-2"
		>
			<span class="inline-block h-2 w-2 rounded-full bg-accent-pop animate-pulse shrink-0"></span>
			<span>Extracting receipt details in the background…</span>
		</div>
	{/if}

	{#if receipt.parse_error}
		<div
			role="alert"
			class="rounded-xl border border-status-warn/40 bg-status-warn-bg/60 px-3 py-2 text-xs text-status-warn flex items-center justify-between gap-2"
		>
			<span>
				Parser note: <span class="font-mono">{receipt.parse_error}</span>. Edit fields manually to match or convert.
			</span>
		</div>
	{/if}

	{#if hasParseWarnings}
		<div
			data-testid="receipt-parse-warnings"
			class="rounded-xl border border-status-warn/30 bg-status-warn-bg/40 px-3 py-2 text-xs text-ink-primary space-y-1"
		>
			<div class="font-semibold text-status-warn">Parser warnings</div>
			<ul class="list-disc pl-4 space-y-0.5">
				{#each receipt.parse_warnings ?? [] as warning}
					<li>{warning}</li>
				{/each}
			</ul>
		</div>
	{/if}

	{#if receipt.line_items.length > 0}
		<div class="rounded-xl border border-border bg-subtle/50 p-3 space-y-1.5">
			<div class="text-[11px] font-semibold uppercase tracking-wide text-ink-secondary">
				Line Items ({receipt.line_items.length})
			</div>
			<ul class="divide-y divide-border/70">
				{#each receipt.line_items as item (item.id)}
					<li class="py-1.5 flex items-center justify-between gap-2 text-xs">
						<div class="min-w-0 flex items-center gap-2 flex-wrap">
							<span class="text-ink-primary truncate">{item.description}</span>
							{#if item.quantity > 1}
								<span class="text-[11px] font-mono text-ink-muted">×{item.quantity}</span>
							{/if}
							{#if item.suggested_category_id && categoriesById[item.suggested_category_id]}
								<span
									class="inline-flex items-center px-1.5 py-0.5 rounded bg-accent-tint text-accent-pop text-[10px] font-medium"
								>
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
		</div>
	{/if}

	{#if linkedTransactions.length > 0}
		<div
			data-testid="linked-transactions-section"
			class="rounded-xl border border-status-good/30 bg-status-good-bg/25 p-3 space-y-1.5"
		>
			<div class="text-[11px] font-semibold uppercase tracking-wide text-status-good">
				Linked Bank {linkedTransactions.length === 1 ? 'Charge' : 'Charges'} ({linkedTransactions.length})
			</div>
			<ul class="divide-y divide-border/70">
				{#each linkedTransactions as tx (tx.id)}
					{@const primaryMerchant = tx.merchantClean || tx.merchantRaw}
					{@const accountName = accountsById[tx.accountId]}
					{@const categoryName = tx.categoryId ? categoriesById[tx.categoryId] : undefined}
					<li
						data-testid="linked-transaction-item"
						class="py-1.5 flex items-center justify-between gap-2 text-xs"
					>
						<div class="min-w-0 flex items-center gap-2 flex-wrap">
							<span class="font-mono text-[11px] text-ink-secondary shrink-0">
								{tx.transactionDate}
							</span>
							{#if accountName}
								<span
									class="inline-flex items-center px-1.5 py-0.5 rounded bg-subtle border border-border text-[10px] font-medium text-ink-secondary"
								>
									{accountName}
								</span>
							{/if}
							<span class="text-ink-primary font-medium truncate">
								{primaryMerchant}
							</span>
							{#if tx.merchantClean && tx.merchantRaw && tx.merchantClean !== tx.merchantRaw}
								<span class="text-[11px] text-ink-muted truncate">
									({tx.merchantRaw})
								</span>
							{/if}
							{#if categoryName}
								<span
									class="inline-flex items-center px-1.5 py-0.5 rounded bg-accent-tint text-accent-pop text-[10px] font-medium"
								>
									{categoryName}
								</span>
							{/if}
						</div>
						<span class="font-mono font-semibold text-ink-primary shrink-0">
							{formatCurrency(String(Math.abs(tx.amount)))}
						</span>
					</li>
				{/each}
			</ul>
		</div>
	{/if}

	{#if receipt.attachments.length > 0 || hasAnyRawEmail}
		<div class="flex flex-wrap items-center gap-2">
			{#if hasAnyRawEmail}
				<button
					type="button"
					disabled={busy}
					data-testid="view-email-btn"
					onclick={() => onViewEmail?.(receipt)}
					class="inline-flex items-center gap-1.5 rounded-lg border border-border bg-subtle hover:bg-surface-hover px-2.5 py-1 text-xs font-medium text-accent-pop disabled:opacity-50 transition-colors"
				>
					{rawContentLabel}
				</button>
			{/if}
			{#each receipt.attachments as att (att.id)}
				<div
					class="inline-flex items-center gap-1.5 rounded-lg border border-border bg-subtle px-2.5 py-1 text-xs"
				>
					<span class="text-ink-primary font-medium truncate max-w-[180px]">{att.filename}</span>
					<span class="text-[10px] text-ink-muted">({formatBytes(att.size_bytes)})</span>
					<button
						type="button"
						disabled={busy}
						onclick={() => onViewAttachment?.(receipt, att)}
						class="text-accent-pop hover:underline font-medium"
					>
						View Original
					</button>
					{#if canEdit}
						<button
							type="button"
							disabled={busy}
							aria-label={`Delete attachment ${att.filename}`}
							onclick={() => onDeleteAttachment?.(receipt, att)}
							class="text-status-danger hover:underline text-[11px]"
						>
							Delete
						</button>
					{/if}
				</div>
			{/each}
		</div>
	{/if}

	{#if canEdit}
		<div class="pt-1 flex flex-wrap items-center gap-2 border-t border-border/70">
			{#if canReviewSplits}
				{#if allLinkedCategorized && onKeepExisting}
					<button
						type="button"
						disabled={busy}
						data-testid="keep-existing-btn"
						onclick={() => onKeepExisting(receipt)}
						class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-status-good text-white hover:opacity-90 disabled:opacity-50 transition-opacity"
					>
						Keep Existing
					</button>
				{/if}
				<button
					type="button"
					disabled={busy}
					data-testid="review-splits-btn"
					onclick={() => onReviewSplits?.(receipt)}
					class="px-3 py-1.5 rounded-lg text-xs font-semibold {allLinkedCategorized
						? 'border border-border bg-subtle hover:bg-surface-hover text-ink-primary'
						: 'bg-accent-primary text-accent-primary-text hover:opacity-90'} disabled:opacity-50 transition-opacity"
				>
					Review &amp; Apply Splits
				</button>
			{/if}

			{#if canResolveUnmatched}
				<button
					type="button"
					disabled={busy}
					data-testid="try-match-btn"
					onclick={() => onTryMatch?.(receipt)}
					class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-accent-primary text-accent-primary-text hover:opacity-90 disabled:opacity-50 transition-opacity"
				>
					Try Match
				</button>
				<button
					type="button"
					disabled={busy}
					data-testid="link-charge-btn"
					onclick={() => onLink?.(receipt)}
					class="px-3 py-1.5 rounded-lg text-xs font-medium border border-border bg-subtle hover:bg-surface-hover text-ink-primary disabled:opacity-50 transition-colors"
				>
					Link to Bank Charge
				</button>
				<button
					type="button"
					disabled={busy}
					data-testid="convert-manual-btn"
					onclick={() => onConvert?.(receipt)}
					class="px-3 py-1.5 rounded-lg text-xs font-medium border border-border bg-subtle hover:bg-surface-hover text-ink-primary disabled:opacity-50 transition-colors"
				>
					Convert to Manual
				</button>
			{/if}

			{#if canChangeMatch}
				<button
					type="button"
					disabled={busy}
					data-testid="change-match-btn"
					onclick={() => onLink?.(receipt)}
					class="px-2.5 py-1.5 rounded-lg text-xs font-medium border border-border bg-subtle hover:bg-surface-hover text-ink-primary disabled:opacity-50 transition-colors"
				>
					Change Match
				</button>
				{#if confirmingUnlink}
					<div
						data-testid="unlink-confirm-bar"
						class="w-full flex flex-wrap items-center justify-between gap-2 rounded-lg border border-status-warn/40 bg-status-warn-bg/60 px-3 py-2 text-xs text-ink-primary"
					>
						<span>
							Existing categories or splits on the linked bank charge(s) will remain unchanged. Unlink this receipt?
						</span>
						<div class="flex items-center gap-1.5 shrink-0">
							<button
								type="button"
								disabled={busy}
								data-testid="confirm-unlink-btn"
								onclick={() => {
									confirmingUnlink = false;
									onUnlink?.(receipt);
								}}
								class="px-2.5 py-1 rounded-md text-xs font-semibold bg-status-danger text-white hover:opacity-90 disabled:opacity-50"
							>
								Confirm Unlink
							</button>
							<button
								type="button"
								disabled={busy}
								onclick={() => (confirmingUnlink = false)}
								class="px-2.5 py-1 rounded-md text-xs font-medium border border-border bg-surface hover:bg-surface-hover"
							>
								Cancel
							</button>
						</div>
					</div>
				{:else}
					<button
						type="button"
						disabled={busy}
						data-testid="unlink-receipt-btn"
						onclick={() => {
							if (receipt.splits_applied) {
								confirmingUnlink = true;
							} else {
								onUnlink?.(receipt);
							}
						}}
						class="px-2.5 py-1.5 rounded-lg text-xs font-medium border border-border bg-subtle hover:bg-surface-hover text-ink-secondary hover:text-ink-primary disabled:opacity-50 transition-colors"
					>
						Unlink
					</button>
				{/if}
			{/if}

			{#if canReparse && onReparse}
				<button
					type="button"
					disabled={busy}
					data-testid="reparse-receipt-btn"
					onclick={() => onReparse(receipt)}
					class="px-2.5 py-1.5 rounded-lg text-xs font-medium border border-border bg-subtle hover:bg-surface-hover text-ink-primary disabled:opacity-50 transition-colors"
				>
					Re-run Parser
				</button>
			{/if}

			{#if canModify}
				<button
					type="button"
					disabled={busy}
					data-testid="edit-receipt-btn"
					onclick={() => onEdit?.(receipt)}
					class="px-2.5 py-1.5 rounded-lg text-xs font-medium text-ink-secondary hover:text-ink-primary hover:bg-surface-hover disabled:opacity-50 transition-colors"
				>
					Edit
				</button>
				<button
					type="button"
					disabled={busy}
					data-testid="discard-receipt-btn"
					onclick={() => onDismiss?.(receipt)}
					class="ml-auto px-2.5 py-1.5 rounded-lg text-xs font-medium text-status-danger hover:bg-status-danger-bg/60 disabled:opacity-50 transition-colors"
				>
					Discard
				</button>
			{/if}
		</div>
	{/if}
</article>

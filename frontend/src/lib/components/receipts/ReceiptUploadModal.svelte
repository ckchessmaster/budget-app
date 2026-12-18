<script lang="ts">
	import { onMount } from 'svelte';
	import {
		createReceipt,
		uploadReceiptFile,
		type ReceiptDTO
	} from '$lib/api/receipts';
	import CategorySearchPicker from '$lib/components/budget/CategorySearchPicker.svelte';
	import {
		MAX_RECEIPT_ATTACHMENT_BYTES,
		buildOversizedFileErrorMessage,
		buildValidLineItemInputs,
		formatFileSizeMB,
		isCompressibleReceiptImage,
		normalizeOptionalDecimalInput,
		prepareReceiptFileForUpload,
		type NumericInputValue,
		type ReceiptLineItemDraft
	} from '$lib/utils/receiptUpload';

	interface CategoryOption {
		id: string;
		name: string;
		groupName: string;
	}

	interface Props {
		open: boolean;
		categories?: CategoryOption[];
		onClose: () => void;
		onCreated: (receipt: ReceiptDTO) => void;
	}

	let { open, categories = [], onClose, onCreated }: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let mode = $state<'upload' | 'manual'>('upload');
	let isSubmitting = $state(false);
	let submitStage = $state<'idle' | 'optimizing' | 'uploading' | 'saving'>('idle');
	let errorMsg = $state('');
	let fileNotice = $state('');

	// Upload tab state
	let selectedFile = $state<File | null>(null);
	let uploadMerchant = $state('');
	let uploadDate = $state('');
	let uploadTotal = $state<NumericInputValue>('');

	// Manual / Paste Email tab state
	let merchantName = $state('');
	let orderId = $state('');
	let receiptDate = $state(new Date().toISOString().slice(0, 10));
	let totalAmount = $state<NumericInputValue>('');
	let taxAmount = $state<NumericInputValue>('');
	let shippingAmount = $state<NumericInputValue>('');
	let rawEmailContent = $state('');
	let lineItems = $state<ReceiptLineItemDraft[]>([]);

	let hasUncompressibleOversizedFile = $derived(
		Boolean(
			selectedFile &&
				selectedFile.size > MAX_RECEIPT_ATTACHMENT_BYTES &&
				!isCompressibleReceiptImage(selectedFile)
		)
	);

	function resetForm() {
		mode = 'upload';
		selectedFile = null;
		uploadMerchant = '';
		uploadDate = '';
		uploadTotal = '';
		merchantName = '';
		orderId = '';
		receiptDate = new Date().toISOString().slice(0, 10);
		totalAmount = '';
		taxAmount = '';
		shippingAmount = '';
		rawEmailContent = '';
		lineItems = [];
		errorMsg = '';
		fileNotice = '';
		submitStage = 'idle';
	}

	let wasOpen = $state(false);
	$effect(() => {
		if (!dialogEl) return;
		if (open && !wasOpen) {
			wasOpen = true;
			resetForm();
			if (!dialogEl.open && typeof dialogEl.showModal === 'function') {
				dialogEl.showModal();
			} else if (!dialogEl.open) {
				dialogEl.setAttribute('open', '');
			}
		} else if (!open && wasOpen) {
			wasOpen = false;
			if (dialogEl.open) {
				if (typeof dialogEl.close === 'function') dialogEl.close();
				else dialogEl.removeAttribute('open');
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
			if (pressedOutside && el.open && !isSubmitting && isOutside(e)) el.close();
			pressedOutside = false;
		};
		el.addEventListener('pointerdown', onDown);
		el.addEventListener('pointerup', onUp);
		return () => {
			el.removeEventListener('pointerdown', onDown);
			el.removeEventListener('pointerup', onUp);
		};
	});

	function handleFileChange(e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		selectedFile = input.files?.[0] ?? null;
		errorMsg = '';
		fileNotice = '';
		if (selectedFile && selectedFile.size > MAX_RECEIPT_ATTACHMENT_BYTES) {
			if (isCompressibleReceiptImage(selectedFile)) {
				fileNotice = `Large photo (${formatFileSizeMB(selectedFile.size)} MB) — will be automatically optimized to under 5 MB on upload.`;
			} else {
				errorMsg = buildOversizedFileErrorMessage(selectedFile);
			}
		}
	}

	function addLineItem() {
		lineItems = [...lineItems, { description: '', amount: '', quantity: 1, suggested_category_id: null }];
	}

	function removeLineItem(idx: number) {
		lineItems = lineItems.filter((_, i) => i !== idx);
	}

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		errorMsg = '';
		isSubmitting = true;
		try {
			if (mode === 'upload') {
				if (!selectedFile) {
					errorMsg = 'Please choose a PDF or image receipt file.';
					return;
				}
				if (
					selectedFile.size > MAX_RECEIPT_ATTACHMENT_BYTES &&
					!isCompressibleReceiptImage(selectedFile)
				) {
					errorMsg = buildOversizedFileErrorMessage(selectedFile);
					return;
				}
				submitStage =
					selectedFile.size > MAX_RECEIPT_ATTACHMENT_BYTES ? 'optimizing' : 'uploading';
				const prepared = await prepareReceiptFileForUpload(selectedFile);
				submitStage = 'uploading';
				const created = await uploadReceiptFile(prepared.file, {
					merchant_name: uploadMerchant.trim() || undefined,
					receipt_date: uploadDate || undefined,
					total_amount: normalizeOptionalDecimalInput(uploadTotal)
				});
				onCreated(created);
			} else {
				submitStage = 'saving';
				const trimmedRaw = rawEmailContent.trim();
				const looksLikeHtml = trimmedRaw.startsWith('<') && /<(html|body|table|div|p|tr)/i.test(trimmedRaw);
				const validItems = buildValidLineItemInputs(lineItems);
				const created = await createReceipt({
					merchant_name: merchantName.trim() || undefined,
					order_id: orderId.trim() || undefined,
					receipt_date: receiptDate || undefined,
					total_amount: normalizeOptionalDecimalInput(totalAmount),
					tax_amount: normalizeOptionalDecimalInput(taxAmount),
					shipping_amount: normalizeOptionalDecimalInput(shippingAmount),
					raw_html: looksLikeHtml ? trimmedRaw : undefined,
					raw_text: !looksLikeHtml && trimmedRaw ? trimmedRaw : undefined,
					line_items: validItems.length > 0 ? validItems : undefined
				});
				onCreated(created);
			}
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to save receipt';
		} finally {
			isSubmitting = false;
			submitStage = 'idle';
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
	aria-labelledby="receipt-upload-modal-title"
	closedby={isSubmitting ? 'none' : 'any'}
	data-testid="receipt-upload-modal"
	onclose={handleNativeClose}
	oncancel={handleCancel}
	class="m-auto w-[calc(100%-1.5rem)] max-w-xl rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	{#if open}
		<form onsubmit={handleSubmit} class="p-5 sm:p-6 space-y-4">
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<h1 id="receipt-upload-modal-title" class="text-base font-semibold text-ink-primary">
					Add Receipt
				</h1>
				<button
					type="button"
					aria-label="Close modal"
					disabled={isSubmitting}
					onclick={() => (typeof dialogEl?.close === 'function' ? dialogEl.close() : onClose())}
					class="rounded-lg p-1 text-ink-muted hover:bg-surface-hover hover:text-ink-primary"
				>
					✕
				</button>
			</div>

			<div class="flex gap-1.5 rounded-xl bg-subtle p-1">
				<button
					type="button"
					onclick={() => (mode = 'upload')}
					class="flex-1 px-3 py-1.5 rounded-lg text-xs font-semibold transition-colors {mode === 'upload'
						? 'bg-surface text-ink-primary shadow-xs'
						: 'text-ink-secondary hover:text-ink-primary'}"
				>
					Upload Photo / PDF
				</button>
				<button
					type="button"
					onclick={() => (mode = 'manual')}
					class="flex-1 px-3 py-1.5 rounded-lg text-xs font-semibold transition-colors {mode === 'manual'
						? 'bg-surface text-ink-primary shadow-xs'
						: 'text-ink-secondary hover:text-ink-primary'}"
				>
					Paste Email / Manual Entry
				</button>
			</div>

			{#if errorMsg}
				<div role="alert" class="rounded-xl border border-status-danger/40 bg-status-danger-bg px-3 py-2 text-xs text-status-danger">
					{errorMsg}
				</div>
			{/if}

			{#if mode === 'upload' && fileNotice}
				<div role="status" class="rounded-xl border border-border bg-subtle px-3 py-2 text-xs text-ink-secondary">
					{fileNotice}
				</div>
			{/if}

			{#if mode === 'upload'}
				<div class="space-y-3">
					<div>
						<label for="receipt-file-input" class="block text-xs font-medium text-ink-secondary mb-1">
							Receipt PDF or Image (max 5 MB)
						</label>
						<input
							id="receipt-file-input"
							type="file"
							accept="application/pdf,image/png,image/jpeg,image/webp"
							onchange={handleFileChange}
							class="block w-full text-xs text-ink-secondary file:mr-3 file:rounded-lg file:border-0 file:bg-accent-tint file:px-3 file:py-1.5 file:text-xs file:font-semibold file:text-accent-pop"
						/>
						<p class="mt-1 text-[11px] text-ink-muted">
							We extract text from PDFs and run OCR on receipt photos automatically.
						</p>
					</div>

					<div class="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
						<div>
							<label for="upload-merchant" class="block text-[11px] text-ink-secondary mb-1">Merchant (optional)</label>
							<input id="upload-merchant" type="text" bind:value={uploadMerchant} placeholder="e.g. Target" class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs" />
						</div>
						<div>
							<label for="upload-date" class="block text-[11px] text-ink-secondary mb-1">Date (optional)</label>
							<input id="upload-date" type="date" bind:value={uploadDate} class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs" />
						</div>
						<div>
							<label for="upload-total" class="block text-[11px] text-ink-secondary mb-1">Total $ (optional)</label>
							<input id="upload-total" type="number" step="0.01" min="0" bind:value={uploadTotal} placeholder="0.00" class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono" />
						</div>
					</div>
				</div>
			{:else}
				<div class="space-y-3">
					<div class="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
						<div>
							<label for="manual-merchant" class="block text-[11px] text-ink-secondary mb-1">Merchant</label>
							<input id="manual-merchant" type="text" bind:value={merchantName} placeholder="e.g. Amazon" class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs" />
						</div>
						<div>
							<label for="manual-date" class="block text-[11px] text-ink-secondary mb-1">Date</label>
							<input id="manual-date" type="date" bind:value={receiptDate} class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs" />
						</div>
						<div>
							<label for="manual-order" class="block text-[11px] text-ink-secondary mb-1">Order ID (optional)</label>
							<input id="manual-order" type="text" bind:value={orderId} placeholder="112-..." class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono" />
						</div>
					</div>

					<div class="grid grid-cols-3 gap-2.5">
						<div>
							<label for="manual-total" class="block text-[11px] text-ink-secondary mb-1">Total ($)</label>
							<input id="manual-total" type="number" step="0.01" min="0" bind:value={totalAmount} placeholder="0.00" class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono" />
						</div>
						<div>
							<label for="manual-tax" class="block text-[11px] text-ink-secondary mb-1">Tax ($)</label>
							<input id="manual-tax" type="number" step="0.01" min="0" bind:value={taxAmount} placeholder="0.00" class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono" />
						</div>
						<div>
							<label for="manual-ship" class="block text-[11px] text-ink-secondary mb-1">Shipping ($)</label>
							<input id="manual-ship" type="number" step="0.01" min="0" bind:value={shippingAmount} placeholder="0.00" class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono" />
						</div>
					</div>

					<div>
						<label for="manual-raw" class="block text-[11px] text-ink-secondary mb-1">
							Paste Email Receipt Text or HTML (auto-parsed if fields above are blank)
						</label>
						<textarea
							id="manual-raw"
							rows="4"
							bind:value={rawEmailContent}
							placeholder="Paste order confirmation email body or HTML here..."
							class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono"
						></textarea>
					</div>

					<div class="space-y-2">
						<div class="flex items-center justify-between">
							<span class="text-xs font-semibold text-ink-secondary">Line Items (optional)</span>
							<button
								type="button"
								onclick={addLineItem}
								class="px-2 py-1 rounded-md border border-border bg-subtle hover:bg-surface-hover text-[11px] font-medium"
							>
								+ Add Item
							</button>
						</div>
						{#each lineItems as item, idx (idx)}
							<div class="grid grid-cols-12 gap-1.5 items-start">
								<input
									type="text"
									bind:value={item.description}
									placeholder="Description"
									class="col-span-5 rounded-md border border-border bg-canvas px-2 py-1 text-xs"
								/>
								<input
									type="number"
									step="0.01"
									min="0"
									bind:value={item.amount}
									placeholder="0.00"
									class="col-span-3 rounded-md border border-border bg-canvas px-2 py-1 text-xs font-mono"
								/>
								<div class="col-span-3">
									<CategorySearchPicker
										ariaLabel={`Item ${idx + 1} category`}
										{categories}
										value={item.suggested_category_id ?? ''}
										onchange={(val) => {
											item.suggested_category_id = val || null;
										}}
										collapsible
										emptyOptionLabel="Category..."
										testIdPrefix={`upload-item-cat-${idx}`}
									/>
								</div>
								<button
									type="button"
									aria-label="Remove item"
									onclick={() => removeLineItem(idx)}
									class="col-span-1 text-xs text-status-danger pt-1"
								>
									✕
								</button>
							</div>
						{/each}
					</div>
				</div>
			{/if}

			<div class="flex items-center justify-end gap-2 border-t border-border pt-3">
				<button
					type="button"
					disabled={isSubmitting}
					onclick={() => (typeof dialogEl?.close === 'function' ? dialogEl.close() : onClose())}
					class="px-3.5 py-2 rounded-lg text-xs font-medium border border-border bg-subtle hover:bg-surface-hover"
				>
					Cancel
				</button>
				<button
					type="submit"
					disabled={isSubmitting || (mode === 'upload' && (!selectedFile || hasUncompressibleOversizedFile))}
					class="px-4 py-2 rounded-lg text-xs font-semibold bg-accent-primary text-accent-primary-text hover:opacity-90 disabled:opacity-40"
				>
					{submitStage === 'optimizing'
						? 'Optimizing photo...'
						: submitStage === 'uploading'
							? 'Uploading...'
							: submitStage === 'saving'
								? 'Saving...'
								: mode === 'upload'
									? 'Upload Receipt'
									: 'Save Receipt'}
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

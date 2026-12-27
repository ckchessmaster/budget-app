<script lang="ts">
	import { connectPrivacy } from '$lib/api/privacy';
	import type { PrivacyStatusResponse } from '$lib/types/privacy';

	interface Props {
		open: boolean;
		onClose: () => void;
		onConnected: (
			status: PrivacyStatusResponse & { workflow_id?: string }
		) => Promise<void> | void;
	}

	let { open, onClose, onConnected }: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let apiKeyInput = $state('');
	let webhookSecretInput = $state('');
	let connecting = $state(false);
	let errorMsg = $state<string | null>(null);

	function resetState() {
		apiKeyInput = '';
		webhookSecretInput = '';
		connecting = false;
		errorMsg = null;
	}

	$effect(() => {
		if (!dialogEl) return;
		if (open) {
			resetState();
			if (!dialogEl.open) dialogEl.showModal();
		} else if (dialogEl.open) {
			dialogEl.close();
		}
	});

	function handleNativeClose() {
		if (connecting) return;
		resetState();
		onClose();
	}

	function handleCancel(e: Event) {
		if (connecting) e.preventDefault();
	}

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		errorMsg = null;

		const key = apiKeyInput.trim();
		if (!key) {
			errorMsg = 'Privacy.com API key is required.';
			return;
		}

		connecting = true;
		try {
			const res = await connectPrivacy({
				api_key: key,
				webhook_secret: webhookSecretInput.trim() || undefined,
				show_declined_in_catchup: true
			});
			resetState();
			await onConnected(res);
			if (dialogEl?.open) dialogEl.close();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to connect Privacy.com';
		} finally {
			connecting = false;
		}
	}
</script>

<dialog
	bind:this={dialogEl}
	onclose={handleNativeClose}
	oncancel={handleCancel}
	data-testid="privacy-setup-modal"
	aria-labelledby="privacy-setup-modal-title"
	class="m-auto rounded-2xl border border-border bg-surface text-ink-primary p-4 sm:p-6 shadow-2xl w-[calc(100%-1.5rem)] max-w-lg max-h-[90dvh] overflow-y-auto backdrop:bg-black/50"
>
	<div class="flex items-start justify-between gap-4">
		<div>
			<h2 id="privacy-setup-modal-title" class="text-base font-bold text-ink-primary">
				Connect Privacy.com
			</h2>
			<p class="text-xs text-ink-secondary mt-0.5">
				Virtual cards ingest charges in real time, route spend to envelopes, and auto-match
				Privacy Clearing transfers.
			</p>
		</div>
		<button
			type="button"
			disabled={connecting}
			onclick={() => dialogEl?.close()}
			class="rounded-lg px-2 py-1 text-xs text-ink-secondary hover:bg-surface-hover disabled:opacity-40"
		>
			✕
		</button>
	</div>

	{#if errorMsg}
		<div
			data-testid="privacy-setup-error"
			role="alert"
			class="mt-4 rounded-lg border border-status-danger/40 bg-status-danger-bg px-3.5 py-2.5 text-xs text-status-danger font-medium"
		>
			{errorMsg}
		</div>
	{/if}

	<form onsubmit={handleSubmit} class="mt-4 space-y-3">
		<label class="flex flex-col gap-1.5 text-xs font-medium text-ink-secondary">
			API Key
			<input
				type="password"
				bind:value={apiKeyInput}
				data-testid="privacy-api-key-input"
				placeholder="Privacy.com API key"
				required
				autocomplete="off"
				class="rounded-lg border border-border bg-subtle px-3 py-2 text-sm text-ink-primary"
			/>
		</label>

		<label class="flex flex-col gap-1.5 text-xs font-medium text-ink-secondary">
			Webhook Secret (optional)
			<input
				type="password"
				bind:value={webhookSecretInput}
				data-testid="privacy-webhook-secret-input"
				placeholder="Used to verify X-Privacy-HMAC"
				autocomplete="off"
				class="rounded-lg border border-border bg-subtle px-3 py-2 text-sm text-ink-primary"
			/>
		</label>

		<p class="text-[11px] text-ink-muted">
			API keys are encrypted at rest with the workspace Vault key.
		</p>

		<div class="flex items-center justify-end gap-2 border-t border-border pt-3">
			<button
				type="button"
				disabled={connecting}
				onclick={() => dialogEl?.close()}
				class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover disabled:opacity-40"
			>
				Cancel
			</button>
			<button
				type="submit"
				data-testid="privacy-connect-submit-btn"
				disabled={connecting}
				class="rounded-lg bg-accent-primary px-4 py-2 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-60"
			>
				{connecting ? 'Connecting...' : 'Connect Privacy.com'}
			</button>
		</div>
	</form>
</dialog>
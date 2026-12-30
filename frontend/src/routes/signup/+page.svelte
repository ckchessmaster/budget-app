<script lang="ts">
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { redeemPlatformInvite, validatePlatformInvite } from '$lib/api/admin';
	import { ApiError } from '$lib/api/workspaces';

	let token = $derived((page.url.searchParams.get('invite') || '').trim());
	let loading = $state(true);
	let submitting = $state(false);
	let inviteValid = $state(false);
	let expiresAt = $state('');
	let inviteError = $state<string | null>(null);
	let submitError = $state<string | null>(null);
	let showLoginLink = $state(false);

	let emailInput = $state('');
	let emailLocked = $state(false);

	function mapSignupError(err: unknown): { message: string; offerLogin?: boolean } {
		if (err instanceof ApiError) {
			if (err.status === 410 || err.code === 'invitation_expired') {
				return {
					message: 'This invite link has expired. Ask your administrator for a fresh invite link.'
				};
			}
			if (err.code === 'invitation_already_redeemed') {
				return { message: 'This invite link has already been redeemed.', offerLogin: true };
			}
			if (err.code === 'invitation_already_claimed') {
				return {
					message: 'This single-use invite link has already been claimed by another email address.',
					offerLogin: true
				};
			}
			if (err.code === 'invitation_revoked') {
				return { message: 'This invite link has been revoked by an administrator.' };
			}
			if (err.status === 404 || err.code === 'invitation_not_found') {
				return { message: 'This invite link is invalid or could not be found.' };
			}
			if (err.code === 'email_already_registered') {
				return {
					message: 'An account with this email address already exists. Please sign in instead.',
					offerLogin: true
				};
			}
			if (err.code === 'email_mismatch') {
				return {
					message: 'This invite is locked to the email address it was sent to.'
				};
			}
			if (err.code === 'invalid_email') {
				return { message: 'Enter a valid email address in the format you@example.com.' };
			}
			if (err.code === 'identity_provider_error') {
				return {
					message:
						'Our identity provider could not complete account setup right now. Please try again or contact your administrator.'
				};
			}
			return { message: err.message };
		}
		return {
			message: err instanceof Error ? err.message : 'Unable to process invitation.'
		};
	}

	async function checkInvite() {
		if (!token) {
			loading = false;
			inviteValid = false;
			inviteError = 'No invite token was provided in this URL.';
			return;
		}
		loading = true;
		inviteError = null;
		try {
			const res = await validatePlatformInvite(token);
			inviteValid = Boolean(res.valid);
			expiresAt = res.expires_at;
			if (res.email && res.email.trim()) {
				emailInput = res.email.trim();
				emailLocked = true;
			}
		} catch (err) {
			inviteValid = false;
			inviteError = mapSignupError(err).message;
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void checkInvite();
	});

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (!token || !inviteValid) return;

		submitting = true;
		submitError = null;
		showLoginLink = false;
		try {
			const res = await redeemPlatformInvite({
				token,
				email: emailInput.trim()
			});
			window.location.assign(res.setup_url);
		} catch (err) {
			const mapped = mapSignupError(err);
			if (
				err instanceof ApiError &&
				(err.status === 410 ||
					err.code === 'invitation_already_redeemed' ||
					err.code === 'invitation_revoked' ||
					err.status === 404)
			) {
				inviteValid = false;
				inviteError = mapped.message;
			} else {
				submitError = mapped.message;
				showLoginLink = Boolean(mapped.offerLogin);
			}
			submitting = false;
		}
	}
</script>

<div class="min-h-full flex items-center justify-center p-4">
	<div
		data-testid="signup-card"
		class="w-full max-w-md rounded-2xl border border-border bg-surface p-6 shadow-xl space-y-5"
	>
		<div class="text-center space-y-2">
			<img
				src="/icons/icon-192.png"
				alt="Kingdon Finance"
				class="inline-block w-11 h-11 rounded-xl object-cover"
			/>
			<h2 class="text-xl font-bold text-ink-primary">Create Your Account</h2>
			<p class="text-xs text-ink-secondary">
				Confirm your email to continue to single-use account setup where you will set your name and
				password.
			</p>
		</div>

		{#if loading}
			<div class="py-6 text-center text-xs text-ink-secondary">Validating invite link...</div>
		{:else if inviteError || !inviteValid}
			<div
				data-testid="signup-invite-error"
				class="rounded-xl border border-status-danger/30 bg-status-danger-bg p-4 text-xs text-status-danger space-y-3"
			>
				<p class="font-medium">Error: {inviteError || 'This invite link is invalid.'}</p>
				<a
					href="/login"
					class="inline-block rounded-lg border border-border bg-surface px-3 py-1.5 text-xs font-medium text-ink-primary hover:bg-surface-hover"
				>
					Go to Sign In
				</a>
			</div>
		{:else}
			{#if expiresAt}
				<p class="text-[11px] text-center text-ink-secondary">
					Invite expires {new Date(expiresAt).toLocaleString()}
				</p>
			{/if}

			{#if submitError}
				<div
					data-testid="signup-submit-error"
					role="alert"
					class="rounded-xl border border-status-danger/30 bg-status-danger-bg p-3 text-xs text-status-danger font-medium space-y-2"
				>
					<p>Error: {submitError}</p>
					{#if showLoginLink}
						<a
							href="/login"
							class="inline-block rounded-lg border border-border bg-surface px-3 py-1.5 text-xs font-medium text-ink-primary hover:bg-surface-hover"
						>
							Go to Sign In
						</a>
					{/if}
				</div>
			{/if}

			<form onsubmit={handleSubmit} class="space-y-4">
				<div>
					<label for="signup-email" class="block text-xs font-medium text-ink-primary mb-1">
						Email Address
					</label>
					<span id="signup-email-hint" class="block text-[11px] text-ink-secondary mb-1">
						{#if emailLocked}
							This invite is locked to this email address.
						{:else}
							Format: you@example.com — used as your sign-in username.
						{/if}
					</span>
					<input
						id="signup-email"
						name="email"
						type="email"
						autocomplete="email"
						spellcheck="false"
						enterkeyhint="done"
						aria-describedby="signup-email-hint"
						required
						readonly={emailLocked}
						placeholder="mike@example.com"
						bind:value={emailInput}
						class="signup-input w-full rounded-lg border border-border bg-subtle px-3 py-2 text-sm text-ink-primary read-only:opacity-80"
					/>
				</div>

				<button
					type="submit"
					disabled={submitting}
					data-testid="signup-submit-btn"
					class="w-full py-2.5 px-4 rounded-lg bg-accent-primary hover:opacity-90 disabled:opacity-50 text-accent-primary-text text-sm font-semibold transition-opacity"
				>
					{submitting ? 'Redirecting...' : 'Continue to Account Setup'}
				</button>
			</form>
		{/if}
	</div>
</div>

<style>
	.signup-input:user-invalid {
		border-color: rgb(225 29 72);
	}
	.signup-input:user-valid {
		border-color: rgb(5 150 105);
	}
</style>

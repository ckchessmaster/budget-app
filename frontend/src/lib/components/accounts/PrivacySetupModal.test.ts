import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const { connectPrivacyMock } = vi.hoisted(() => ({
	connectPrivacyMock: vi.fn()
}));

vi.mock('$lib/api/privacy', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/privacy')>('$lib/api/privacy');
	return {
		...actual,
		connectPrivacy: (...args: unknown[]) => connectPrivacyMock(...args)
	};
});

import PrivacySetupModal from './PrivacySetupModal.svelte';
import type { PrivacyStatusResponse } from '$lib/types/privacy';

interface ModalTestProps {
	open: boolean;
	onClose: () => void;
	onConnected: (
		status: PrivacyStatusResponse & { workflow_id?: string }
	) => Promise<void> | void;
}

function renderModal(overrides: Partial<ModalTestProps> = {}) {
	return render(PrivacySetupModal, {
		props: {
			open: true,
			onClose: vi.fn(),
			onConnected: vi.fn(),
			...overrides
		}
	});
}

describe('PrivacySetupModal', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
			this.setAttribute('open', '');
		});
		HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
			this.removeAttribute('open');
			this.dispatchEvent(new Event('close'));
		});
	});

	it('blocks an empty API key without calling connect', async () => {
		const onConnected = vi.fn();
		const { container, getByTestId } = renderModal({ onConnected });

		const form = container.querySelector('form') as HTMLFormElement;
		await fireEvent.submit(form);

		expect(getByTestId('privacy-setup-error').textContent).toContain('API key is required');
		expect(connectPrivacyMock).not.toHaveBeenCalled();
		expect(onConnected).not.toHaveBeenCalled();
		expect(getByTestId('privacy-setup-modal').hasAttribute('open')).toBe(true);
	});

	it('submits trimmed credentials and reports the connected status', async () => {
		connectPrivacyMock.mockResolvedValue({
			connected: true,
			is_enabled: true,
			show_declined_in_catchup: true,
			has_webhook_secret: true,
			webhook_url: 'https://example.test/api/v1/privacy/webhook',
			workflow_id: 'privacy-wf-1'
		});
		const onConnected = vi.fn();
		const { getByTestId } = renderModal({ onConnected });

		await fireEvent.input(getByTestId('privacy-api-key-input'), {
			target: { value: '  pk_live_abc  ' }
		});
		await fireEvent.input(getByTestId('privacy-webhook-secret-input'), {
			target: { value: '  whsec_xyz  ' }
		});
		await fireEvent.click(getByTestId('privacy-connect-submit-btn'));

		await waitFor(() => {
			expect(connectPrivacyMock).toHaveBeenCalledWith({
				api_key: 'pk_live_abc',
				webhook_secret: 'whsec_xyz',
				show_declined_in_catchup: true
			});
			expect(onConnected).toHaveBeenCalledWith(
				expect.objectContaining({ connected: true, workflow_id: 'privacy-wf-1' })
			);
		});
	});

	it('omits an empty webhook secret from the payload', async () => {
		connectPrivacyMock.mockResolvedValue({ connected: true });
		const { getByTestId } = renderModal();

		await fireEvent.input(getByTestId('privacy-api-key-input'), { target: { value: 'pk_live_only' } });
		await fireEvent.click(getByTestId('privacy-connect-submit-btn'));

		await waitFor(() => {
			expect(connectPrivacyMock).toHaveBeenCalledWith({
				api_key: 'pk_live_only',
				webhook_secret: undefined,
				show_declined_in_catchup: true
			});
		});
	});

	it('surfaces an API error inside the modal and keeps it open', async () => {
		connectPrivacyMock.mockRejectedValue(new Error('Privacy.com rejected the API key'));
		const onConnected = vi.fn();
		const { getByTestId } = renderModal({ onConnected });

		await fireEvent.input(getByTestId('privacy-api-key-input'), { target: { value: 'pk_bad' } });
		await fireEvent.click(getByTestId('privacy-connect-submit-btn'));

		await waitFor(() => {
			expect(getByTestId('privacy-setup-error').textContent).toContain('Privacy.com rejected');
		});
		expect(onConnected).not.toHaveBeenCalled();
		expect(getByTestId('privacy-setup-modal').hasAttribute('open')).toBe(true);
	});

	it('clears the inputs when the modal is reopened', async () => {
		connectPrivacyMock.mockResolvedValue({ connected: true });
		const { getByTestId, queryByTestId, rerender } = renderModal();

		await fireEvent.input(getByTestId('privacy-api-key-input'), { target: { value: 'pk_live_abc' } });
		await fireEvent.input(getByTestId('privacy-webhook-secret-input'), {
			target: { value: 'whsec_xyz' }
		});

		await rerender({ open: false, onClose: vi.fn(), onConnected: vi.fn() });
		await rerender({ open: true, onClose: vi.fn(), onConnected: vi.fn() });

		await waitFor(() => {
			expect((getByTestId('privacy-api-key-input') as HTMLInputElement).value).toBe('');
			expect((getByTestId('privacy-webhook-secret-input') as HTMLInputElement).value).toBe('');
			expect(queryByTestId('privacy-setup-error')).toBeNull();
		});
	});
});
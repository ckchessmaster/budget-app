import { fireEvent, render } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import CloseMonthModal from './CloseMonthModal.svelte';

beforeEach(() => {
	HTMLDialogElement.prototype.showModal = function () {
		this.setAttribute('open', '');
	};
	HTMLDialogElement.prototype.close = function () {
		this.removeAttribute('open');
		this.dispatchEvent(new Event('close'));
	};
});

describe('CloseMonthModal', () => {
	it('confirms normal close & rollover by default', async () => {
		const onConfirm = vi.fn();
		const onCancel = vi.fn();

		const { getByTestId } = render(CloseMonthModal, {
			props: {
				yearMonth: '2026-10',
				onCancel,
				onConfirm
			}
		});

		const confirmBtn = getByTestId('confirm-close-month-btn');
		expect(confirmBtn.textContent).toContain('Close & Roll Over');

		await fireEvent.click(confirmBtn);
		expect(onConfirm).toHaveBeenCalledWith(false);
	});

	it('passes skipRollover=true when Close without rollover is checked', async () => {
		const onConfirm = vi.fn();

		const { getByTestId } = render(CloseMonthModal, {
			props: {
				yearMonth: '2026-10',
				onCancel: vi.fn(),
				onConfirm
			}
		});

		const checkbox = getByTestId('close-without-rollover-checkbox') as HTMLInputElement;
		await fireEvent.click(checkbox);
		expect(checkbox.checked).toBe(true);

		const confirmBtn = getByTestId('confirm-close-month-btn');
		expect(confirmBtn.textContent).toContain('Close (No Rollover)');

		await fireEvent.click(confirmBtn);
		expect(onConfirm).toHaveBeenCalledWith(true);
	});
});

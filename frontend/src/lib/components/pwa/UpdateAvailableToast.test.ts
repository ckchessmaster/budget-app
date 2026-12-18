import { fireEvent, render } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const storeMock = vi.hoisted(() => ({
	shouldShow: false,
	availableVersion: null as string | null,
	reloading: false,
	applyUpdate: vi.fn(async () => {}),
	dismiss: vi.fn()
}));

vi.mock('$lib/stores/appUpdate.svelte', () => ({ appUpdate: storeMock }));

import UpdateAvailableToast from './UpdateAvailableToast.svelte';

function setStore(overrides: Partial<typeof storeMock>): void {
	storeMock.shouldShow = false;
	storeMock.availableVersion = null;
	storeMock.reloading = false;
	Object.assign(storeMock, overrides);
}

describe('UpdateAvailableToast', () => {
	beforeEach(() => {
		vi.restoreAllMocks();
		setStore({});
	});

	it('renders nothing when no update is available', () => {
		const { queryByTestId } = render(UpdateAvailableToast);
		expect(queryByTestId('app-update-toast')).toBeNull();
	});

	it('shows the title and versioned subtitle when a new version is known', () => {
		setStore({ shouldShow: true, availableVersion: 'v1.22.8' });
		const { getByText, getByTestId } = render(UpdateAvailableToast);

		expect(getByTestId('app-update-toast')).toBeTruthy();
		expect(getByText('New version available')).toBeTruthy();
		expect(getByTestId('app-update-subtitle').textContent?.trim()).toBe(
			'Reload to update to v1.22.8.'
		);
	});

	it('falls back to the generic subtitle when only a build change is known', () => {
		setStore({ shouldShow: true, availableVersion: null });
		const { getByTestId } = render(UpdateAvailableToast);
		expect(getByTestId('app-update-subtitle').textContent?.trim()).toBe(
			'Reload to apply the latest update.'
		);
	});

	it('calls applyUpdate on Reload and shows the reloading state', async () => {
		setStore({ shouldShow: true });
		const { getByTestId } = render(UpdateAvailableToast);

		await fireEvent.click(getByTestId('app-update-reload-btn'));
		expect(storeMock.applyUpdate).toHaveBeenCalledTimes(1);
	});

	it('renders the disabled Reloading state once applyUpdate begins', () => {
		setStore({ shouldShow: true, reloading: true });
		const { getByTestId } = render(UpdateAvailableToast);

		const reloadBtn = getByTestId('app-update-reload-btn') as HTMLButtonElement;
		expect(reloadBtn.disabled).toBe(true);
		expect(reloadBtn.textContent?.trim()).toBe('Reloading…');
	});

	it('calls dismiss on the × button', async () => {
		setStore({ shouldShow: true });
		const { getByTestId } = render(UpdateAvailableToast);

		await fireEvent.click(getByTestId('app-update-dismiss-btn'));
		expect(storeMock.dismiss).toHaveBeenCalledTimes(1);
	});

	it('sits above the mobile bottom nav when offsetForMobileNav is set', () => {
		setStore({ shouldShow: true });
		const { getByTestId, rerender } = render(UpdateAvailableToast, {
			props: { offsetForMobileNav: false }
		});
		expect(getByTestId('app-update-toast').className).toContain('bottom-[calc(1rem+env(safe-area-inset-bottom,0px))]');

		rerender({ offsetForMobileNav: true });
		expect(getByTestId('app-update-toast').className).toContain(
			'bottom-[calc(4.75rem+env(safe-area-inset-bottom,0px))]'
		);
	});
});
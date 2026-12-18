import { expect, test } from '@playwright/test';

// The update checker polls /version.json (no-store) on mount, on tab focus, and
// on a 5-minute interval. These tests drive it through Playwright route
// interception and visibilitychange, which the dev-server middleware also serves.
//
// The generous timeouts account for a cold vite dev server: the first page load
// can trigger dependency optimization and a mid-flight reload, so the app may
// take several seconds to mount.

const MOUNT_TIMEOUT = 20_000;

test('update toast stays hidden when the served version matches the running app', async ({
	page
}) => {
	// No interception: the vite dev middleware answers /version.json with the
	// same appVersion the running bundle reports, so nothing should fire.
	await page.goto('/login');
	await expect(page.getByRole('heading', { name: 'Welcome Back' })).toBeVisible({
		timeout: MOUNT_TIMEOUT
	});
	// Give the mount-time update check a moment to resolve before asserting absence.
	await page.waitForTimeout(1_000);
	await expect(page.getByTestId('app-update-toast')).toHaveCount(0);
});

test('update toast appears for a new version, dismisses, and returns for a newer one', async ({
	page
}) => {
	let manifest = { version: 'build-e2e-1', appVersion: '9.9.9' };
	await page.route('**/version.json', (route) =>
		route.fulfill({
			status: 200,
			contentType: 'application/json',
			headers: { 'Cache-Control': 'no-store' },
			body: JSON.stringify(manifest)
		})
	);

	await page.goto('/login');

	const toast = page.getByTestId('app-update-toast');
	await expect(toast).toBeVisible({ timeout: MOUNT_TIMEOUT });
	await expect(page.getByTestId('app-update-subtitle')).toHaveText('Reload to update to v9.9.9.');

	// Dismiss hides it for this deployment...
	await page.getByTestId('app-update-dismiss-btn').click();
	await expect(toast).toHaveCount(0);

	// ...and rechecks of the same deployment (tab focus) keep it hidden.
	await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
	await page.evaluate(() => window.dispatchEvent(new Event('online')));
	await page.waitForTimeout(500);
	await expect(toast).toHaveCount(0);

	// A newer deployment brings it back with the new version.
	manifest = { version: 'build-e2e-2', appVersion: '9.9.10' };
	await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
	await expect(toast).toBeVisible();
	await expect(page.getByTestId('app-update-subtitle')).toHaveText('Reload to update to v9.9.10.');
});
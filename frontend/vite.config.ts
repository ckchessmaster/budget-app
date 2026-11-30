import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig } from 'vitest/config';
import pkg from './package.json';

const appVersion =
	(globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env
		?.APP_VERSION ||
	pkg.version ||
	'dev';

export default defineConfig({
	plugins: [sveltekit()],
	define: {
		__APP_VERSION__: JSON.stringify(appVersion)
	},
	server: {
		host: true,
		port: 5173
	},
	resolve: {
		conditions: ['browser']
	},
	test: {
		environment: 'jsdom',
		globals: true,
		css: {
			include: [/\.css\?raw$/]
		},
		include: ['src/**/*.{test,spec}.{js,ts}']
	}
});

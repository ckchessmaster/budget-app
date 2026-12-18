import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig } from 'vitest/config';
import type { Plugin, ViteDevServer } from 'vite';
import pkg from './package.json';

const appVersion =
	(globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env
		?.APP_VERSION ||
	pkg.version ||
	'dev';

// Serves GET /version.json during `vite dev` so the update checker (and its E2E
// tests) never see a 404 or a false positive while developing. The build id is
// left empty because there is no kit build hash in dev mode.
function versionManifestDevPlugin(): Plugin {
	return {
		name: 'version-manifest-dev',
		configureServer(server: ViteDevServer) {
			server.middlewares.use((req, res, next) => {
				// The connect types resolve `req` against a conflicting IncomingMessage
				// declaration here; the fields we need are plain and always present.
				const request = req as unknown as { url?: string; method?: string };
				const pathname = (request.url ?? '').split('?')[0];
				if (request.method !== 'GET' && request.method !== 'HEAD') return next();
				if (pathname !== '/version.json') return next();
				res.statusCode = 200;
				res.setHeader('Content-Type', 'application/json');
				res.setHeader('Cache-Control', 'no-store');
				res.end(JSON.stringify({ version: '', appVersion }));
			});
		}
	};
}

export default defineConfig({
	plugins: [versionManifestDevPlugin(), sveltekit()],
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

/// <reference types="@sveltejs/kit" />
/// <reference no-default-lib="true"/>
/// <reference lib="esnext" />
/// <reference lib="webworker" />

import { build, files, version } from '$service-worker';
import { handleNotificationClick, handlePushEvent } from '$lib/notifications/sw-push';
import { handleSkipWaitingMessage, shouldBypassServiceWorkerFetch } from '$lib/pwa/sw-update';

const sw = self as unknown as ServiceWorkerGlobalScope;
const CACHE_NAME = `budget-app-cache-${version}`;
const NEVER_PRECACHE = new Set([
	'/config.js',
	'/manifest.webmanifest',
	'/version.json',
	'/_app/version.json'
]);
const ASSETS = [...build, ...files.filter((file) => !NEVER_PRECACHE.has(file))];

// Deliberately no `skipWaiting()` here: an updated worker stays `waiting` so the
// open tab keeps its cached chunks until the user confirms the "New version
// available" toast, which sends a SKIP_WAITING message (see below).
sw.addEventListener('install', (event) => {
	event.waitUntil(
		caches
			.open(CACHE_NAME)
			.then((cache) => cache.addAll(ASSETS))
	);
});

sw.addEventListener('activate', (event) => {
	event.waitUntil(
		caches
			.keys()
			.then((keys) => Promise.all(keys.filter((key) => key !== CACHE_NAME).map((key) => caches.delete(key))))
			.then(() => sw.clients.claim())
	);
});

sw.addEventListener('fetch', (event) => {
	if (event.request.method !== 'GET') return;

	const url = new URL(event.request.url);
	if (url.origin !== sw.location.origin) return;
	if (shouldBypassServiceWorkerFetch(url.pathname)) return;

	event.respondWith(
		(async () => {
			const cache = await caches.open(CACHE_NAME);
			if (url.pathname !== '/config.js' && ASSETS.includes(url.pathname)) {
				const cached = await cache.match(url.pathname);
				if (cached) return cached;
			}

			try {
				const response = await fetch(event.request);
				if (response.status === 200 && url.origin === sw.location.origin) {
					void cache.put(event.request, response.clone());
				}
				return response;
			} catch {
				const cached = await cache.match(event.request);
				if (cached) return cached;
				const fallback = await cache.match('/');
				if (fallback) return fallback;
				return new Response('Offline', { status: 503, statusText: 'Offline' });
			}
		})()
	);
});

// The page posts SKIP_WAITING when the user clicks Reload on the update toast;
// unrelated messages (e.g. from other integrations) are ignored. waitUntil keeps
// the worker alive while activation completes.
sw.addEventListener('message', (event) => {
	handleSkipWaitingMessage(event, () => event.waitUntil(sw.skipWaiting()));
});

interface SyncEvent extends ExtendableEvent {
	tag: string;
}

sw.addEventListener('sync', ((event: SyncEvent) => {
	if (event.tag === 'sync-transactions') {
		event.waitUntil(
			sw.clients.matchAll({ includeUncontrolled: true, type: 'window' }).then((clients) => {
				for (const client of clients) {
					client.postMessage({ type: 'SYNC_TRANSACTIONS_REQUESTED' });
				}
			})
		);
	}
}) as EventListener);

sw.addEventListener('push', (event) => {
	handlePushEvent(event, sw.registration);
});

sw.addEventListener('notificationclick', (event) => {
	handleNotificationClick(event, sw.clients, sw.location.origin);
});

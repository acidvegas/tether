// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/sw.js
// Keeps the app's own files on the device, so it opens right away on a slow connection and also
// without one. tether puts a hash of those files in here: when it changes the browser installs this
// again, which fetches the ones that are new. API calls go straight to the network. Other pages show
// the offline page when they can't be reached. Also opens the session for a tapped notification.

'use strict';

const CACHE = 'tether-app-BUILD_ID';
const CHATS = 'tether-chats'; // kept by saved.js
// Car-mode speech detection files under /vendor/vad/, filled on first use. Bump this when the
// vendored files change (see vendor/vad/README), or clients keep the old copies.
const VAD_CACHE = 'tether-vad-1';
const OFFLINE = '/offline.html';
const MORE = [OFFLINE, '/vendor/file-icons.js', '/fonts/JetBrainsMono-Regular.woff2', '/fonts/JetBrainsMono-Bold.woff2', '/fonts/Unbounded-title.woff2', '/icons/favicon.svg'];

// Puts a file in the cache, without downloading it again when the last version's copy is the same.
async function keep(cache, url) {
	const old = await caches.match(url);
	const etag = old?.headers.get('ETag');
	const res = await fetch(url, etag ? { headers: { 'If-None-Match': etag } } : {});
	if (res.status === 304) return cache.put(url, old);
	if (!res.ok) throw new Error(`${url}: HTTP ${res.status}`);
	return cache.put(url, res);
}

self.addEventListener('install', (e) => {
	e.waitUntil((async () => {
		const page = await fetch('/');
		if (!page.ok || !page.headers.get('X-Tether-App')) throw new Error('not the app'); // signed out: tried again on the next visit
		const cache = await caches.open(CACHE);
		const files = [...(await page.clone().text()).matchAll(/(?:src|href)="(\/[^"#]+)"/g)].map((m) => m[1]);
		await Promise.all([...new Set([...files, ...MORE])].map((url) => keep(cache, url)));
		await cache.put('/', page);
		self.skipWaiting();
	})());
});

self.addEventListener('activate', (e) => {
	e.waitUntil(caches.keys()
		.then((keys) => Promise.all(keys.filter((k) => k !== CACHE && k !== CHATS && k !== VAD_CACHE).map((k) => caches.delete(k))))
		.then(() => self.clients.claim()));
});

// A tapped notification opens its session in an open tether window, or in a new one.
self.addEventListener('notificationclick', (e) => {
	e.notification.close();
	const name = e.notification.data?.name || '';
	e.waitUntil(self.clients.matchAll({ type: 'window' }).then((wins) => {
		if (!wins.length) return self.clients.openWindow(name ? `/#/s/${encodeURIComponent(name)}` : '/');
		wins[0].postMessage({ open: name });
		return wins[0].focus();
	}));
});

self.addEventListener('fetch', (e) => {
	const r = e.request, url = new URL(r.url);
	if (r.method !== 'GET' || url.origin !== location.origin) return;
	if (r.mode === 'navigate') {
		if (url.pathname === '/share') return; // the browser's own request, so the server sees where it came from
		if (url.pathname === '/' && !url.searchParams.has('signin')) e.respondWith(appFile('/').catch(() => offline()));
		else e.respondWith(fetch(r).then((res) => (res.status >= 502 && res.status <= 504 ? offline(res) : res), () => offline()));
		return;
	}
	if (url.pathname.startsWith('/vendor/vad/')) {
		e.respondWith(vadFile(e));
		return;
	}
	if (!/^\/(api\/|ws$|sw\.js$)/.test(url.pathname)) e.respondWith(appFile(r));
});

const offline = async (res) => (await caches.match(OFFLINE)) || res || Response.error();

// Car-mode speech detection files: served from the cache when present, otherwise fetched once and kept.
async function vadFile(e) {
	const cache = await caches.open(VAD_CACHE);
	const hit = await cache.match(e.request);
	if (hit) return hit;
	const res = await fetch(e.request);
	if (vadKeepable(res)) e.waitUntil(cache.put(e.request, res.clone()));
	return res;
}

// Only the file itself is kept forever: with a PIN set, a request before signing in gets the sign-in
// page (200, HTML, no-store), which would otherwise stand in for the file until the cache is bumped.
function vadKeepable(res) {
	return res.status === 200 && res.type === 'basic'
		&& !/text\/html/i.test(res.headers.get('Content-Type') || '')
		&& !/no-store/i.test(res.headers.get('Cache-Control') || '');
}

// The app's own files never change within a version, so the kept copy is the right one.
async function appFile(r) {
	const cache = await caches.open(CACHE);
	const kept = await cache.match(r);
	if (kept) return kept;
	const res = await fetch(r);
	if (r === '/') return res.status >= 502 && res.status <= 504 ? offline(res) : res; // maybe the sign-in page: not kept
	if (res.ok) await cache.put(r, res.clone()).catch(() => {});
	return res;
}

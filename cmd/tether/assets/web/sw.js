// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/sw.js
// Shows the offline page when a page load can't reach tether: no network, or the HTTPS proxy
// answering 502 because tether is down. Everything else goes straight to the network. Also opens
// the session for a tapped notification.

'use strict';

const CACHE = 'tether-offline-1';
const OFFLINE = '/offline.html';
const FILES = [OFFLINE, '/fonts/JetBrainsMono-Bold.woff2', '/icons/favicon.svg'];

self.addEventListener('install', (e) => {
	e.waitUntil(caches.open(CACHE).then((c) => c.addAll(FILES)));
	self.skipWaiting();
});

self.addEventListener('activate', (e) => {
	e.waitUntil(caches.keys()
		.then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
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
	const r = e.request;
	if (r.mode === 'navigate') {
		e.respondWith(fetch(r)
			.then((res) => (res.status >= 502 && res.status <= 504 ? caches.match(OFFLINE).then((o) => o || res) : res))
			.catch(() => caches.match(OFFLINE)));
	} else if (FILES.includes(new URL(r.url).pathname)) {
		e.respondWith(fetch(r).catch(() => caches.match(r)));
	}
});

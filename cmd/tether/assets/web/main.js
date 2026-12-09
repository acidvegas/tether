// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/main.js
// Routing between the home screen and a session; loaded last, it starts the app.

'use strict';

function go(name) {
	location.hash = name ? `#/s/${encodeURIComponent(name)}` : '';
}

function route() {
	const m = location.hash.match(/^#\/s\/([a-z0-9_-]+)$/);
	if (m) {
		if (!view || view.name !== m[1]) openView(m[1]);
		return;
	}
	closeView();
	$('view').hidden = true;
	$('missing').hidden = true;
	$('home').hidden = false;
	renderLive();
	renderRecent();
	startPolling();
	loadDirs();
}

document.addEventListener('visibilitychange', () => {
	if (document.hidden) return;
	keepAwake();
	refresh();
	if (view && !view.ended && view.mode === 'term' && (!view.ws || view.ws.readyState !== WebSocket.OPEN)) reconnect(view);
	if (view && view.mode === 'chat') pollChat(view, true);
});

window.addEventListener('hashchange', route);
if ('serviceWorker' in navigator) navigator.serviceWorker.register('/sw.js').catch(() => {}); // offline page; needs HTTPS
fitViewport();
route();

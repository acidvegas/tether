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
	navOrder = null;
	$('view').hidden = true;
	$('missing').hidden = true;
	$('home').hidden = false;
	renderLive();
	renderRecent();
	startPolling();
	loadDirs();
}

// Left/right arrows, or a swipe across a chat on a phone, step through the live sessions in the home
// list's order: waiting on you and unread first, then the rest. The order is kept from the first
// step until back home, so a session read on the way doesn't reshuffle the ones after it.
let navOrder = null;
function stepSession(d) {
	const names = new Set(live.map((s) => s.name));
	if (!navOrder || (view && !navOrder.includes(view.name))) navOrder = liveOrder().map((s) => s.name);
	navOrder = navOrder.filter((n) => names.has(n));
	if (!navOrder.length) return;
	const i = view ? navOrder.indexOf(view.name) : d > 0 ? -1 : 0;
	go(navOrder[(i + d + navOrder.length) % navOrder.length]);
}

document.addEventListener('keydown', (e) => {
	if ((e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || e.isComposing) return;
	const t = e.target;
	if (t.closest?.('.xterm, dialog') || !$('viewer').hidden || document.querySelector('dialog[open]')) return; // the terminal and dialogs keep their arrows
	if ((t.matches?.('input, textarea') && t.value) || t.isContentEditable) return; // moving the cursor in typed text
	e.preventDefault();
	stepSession(e.key === 'ArrowRight' ? 1 : -1);
});

{
	let start = null;
	document.addEventListener('touchstart', (e) => {
		start = null;
		if (!view || view.mode !== 'chat' || e.touches.length !== 1) return;
		const { clientX: x, clientY: y } = e.touches[0];
		if (x < 24 || x > innerWidth - 24) return; // screen edges are the browser's back/forward swipe
		for (let n = e.target; n instanceof Element; n = n.parentElement) { // code blocks and tables scroll sideways themselves
			if (n.scrollWidth > n.clientWidth && /auto|scroll/.test(getComputedStyle(n).overflowX)) return;
		}
		start = { x, y, t: e.timeStamp };
	}, { passive: true });
	document.addEventListener('touchend', (e) => {
		if (!start || e.changedTouches.length !== 1) return;
		const dx = e.changedTouches[0].clientX - start.x;
		const dy = e.changedTouches[0].clientY - start.y;
		const quick = e.timeStamp - start.t < 600;
		start = null;
		if (quick && Math.abs(dx) > 80 && Math.abs(dx) > 2 * Math.abs(dy)) stepSession(dx < 0 ? 1 : -1);
	}, { passive: true });
}

document.addEventListener('visibilitychange', () => {
	if (document.hidden) return;
	keepAwake();
	refresh();
	if (view && !view.ended && view.mode === 'term' && (!view.ws || view.ws.readyState !== WebSocket.OPEN)) reconnect(view);
	if (view && view.mode === 'chat') pollChat(view, true);
});

window.addEventListener('online', () => { // signal back: catch up now instead of at the next tick
	refresh();
	flushOutbox();
	if (view && view.mode === 'chat') pollChat(view, true);
});
window.addEventListener('hashchange', route);
if ('serviceWorker' in navigator) navigator.serviceWorker.register('/sw.js').catch(() => {}); // offline page; needs HTTPS
fitViewport();
route();

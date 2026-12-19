// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/main.js
// Routing between the home screen, the settings page and a session; loaded last, it starts the app.

'use strict';

function go(name) {
	location.hash = name ? `#/s/${encodeURIComponent(name)}` : '';
}

// The home screen shortcuts, #/new and #/needs: the address is swapped for where it leads, so Back
// doesn't land on it again. Returns what to do once that page is up.
function shortcut() {
	if (location.hash !== '#/new' && location.hash !== '#/needs') return null;
	const r = routeFor(location.hash, firstWaiting(), $('new-dialog').open);
	history.replaceState(null, '', r.go === 'session' ? `#/s/${encodeURIComponent(r.name)}` : `${location.pathname}${location.search}`);
	return r;
}

function route() {
	const sc = shortcut();
	routePage();
	if (sc?.go === 'new' && !view) $('new-btn').click();
}

function routePage() {
	const m = location.hash.match(/^#\/s\/([a-z0-9_-]+)(?:\/files(?:[/?].*)?)?$/);
	const doc = location.hash.match(/^#\/docs(?:\/([a-z0-9-]+))?$/);
	if (!doc) $('docs').hidden = true;
	if (m) {
		if (!view || view.name !== m[1]) openView(m[1]);
		else { showMode(view); selectShared(view.name); } // from the files view, text just put in the message
		return;
	}
	closeView();
	applyTheme(themeId());
	trail = [];
	$('view').hidden = true;
	$('missing').hidden = true;
	if (location.hash === '#/settings') {
		$('home').hidden = true;
		openSettings();
		startPolling();
		return;
	}
	closeSettings();
	if (doc) {
		$('home').hidden = true;
		openDocs(doc[1]);
		startPolling();
		return;
	}
	$('home').hidden = false;
	renderLive();
	renderRecent();
	startPolling();
	loadDirs();
}

// Left/right arrows, or a swipe across a chat on a phone, step through the live sessions. Right opens
// the most pressing one not seen yet on this walk, in the home list's order as it is now: waiting on
// you, unread, working, idle. One already seen comes up again if it has since started waiting on you or
// replied, and after the last one the walk starts over. Left goes back the way you came, and from the
// start of the walk on to the least pressing. Going home ends the walk.
let trail = []; // the walk's sessions in order
let trailAt = 0; // where the open one is in it
const leftAt = new Map(); // session name -> its priority when last left
function nextStep(d) {
	const here = view ? [view.name] : [];
	const order = liveOrder().filter((s) => s.name !== view?.name);
	if (!order.length) return null;
	const onTrail = view && trail[trailAt] === view.name;
	const alive = (n) => order.some((s) => s.name === n);
	let back = onTrail ? trail.slice(0, trailAt).filter(alive) : [];
	let ahead = onTrail ? trail.slice(trailAt + 1).filter(alive) : [];
	if (d > 0) {
		const again = (s) => priority(s) < 2 && priority(s) < leftAt.get(s.name);
		let s = order.find((x) => !back.includes(x.name) || again(x));
		if (!s) { s = order.find((x) => x.name !== back[back.length - 1]) || order[0]; back = []; } // over again, but not straight back to the last one
		back = [...back.filter((n) => n !== s.name), ...here];
		return { name: s.name, trail: [...back, s.name], at: back.length };
	}
	if (back.length) return { name: back[back.length - 1], trail: [...back, ...here, ...ahead], at: back.length - 1 };
	let s = order.filter((x) => !ahead.includes(x.name)).pop();
	if (!s) { ahead = []; s = order[order.length - 1]; }
	return { name: s.name, trail: [s.name, ...here, ...ahead], at: 0 };
}
function stepSession(d) {
	const step = nextStep(d);
	if (!step) return;
	const s = view && live.find((x) => x.name === view.name);
	if (s) leftAt.set(s.name, priority(s));
	trail = step.trail;
	trailAt = step.at;
	go(step.name);
}

// Desktop: the sessions the arrows would open, dimly on either side of the compose box.
// Each is named by its repo, or outside one by its folder and the folder that's in: "projects/example".
// The home folder itself is written out, as a lone "~" says little.
const hintName = (s) => s.repo ? s.project : tilde(s.cwd).replace(/\u200e/g, '').split('/').filter(Boolean).slice(-2).join('/').replace(/^~$/, s.cwd);
const hintsOn = () => !touch && localStorage.getItem('tether.hints') !== '0';
function navHints() {
	const on = hintsOn() && view;
	for (const [id, d] of [['hint-prev', -1], ['hint-next', 1]]) {
		const step = on && nextStep(d);
		const s = step && live.find((x) => x.name === step.name);
		$(id).hidden = !s || (d < 0 && step.name === nextStep(1)?.name); // both ways lead to the same one: shown once, on the right
		if ($(id).hidden) continue;
		const unread = s.state === 'idle' && unreadCount(s) > 0;
		const title = s.title || s.prompt || dirName(s.cwd);
		setText($(id).querySelector('.hint-name'), hintName(s));
		$(id).querySelector('.hint-dot').className = `hint-dot ${unread ? 'unread-dot' : s.state}`;
		$(id).title = `${title} (${unread ? 'new messages' : STATE_LABEL[s.state] || s.state})`;
	}
}
$('hint-prev').onclick = () => stepSession(-1);
$('hint-next').onclick = () => stepSession(1);
$('hints-sec').hidden = touch;
// Desktop: a wider chat and message box
const wideMode = () => document.documentElement.classList.toggle('wide', $('wide-on').checked);
$('wide-on').checked = localStorage.getItem('tether.wide') === '1';
$('wide-on').onchange = (e) => { localStorage.setItem('tether.wide', e.target.checked ? '1' : '0'); wideMode(); };
wideMode();
$('hints-on').checked = hintsOn();
$('hints-on').onchange = (e) => localStorage.setItem('tether.hints', e.target.checked ? '1' : '0');

// Keyboard shortcuts, each changeable in ~/.config/tether/hotkeys.env; an empty one is off.
const hotkeys = { KEY_PREV: 'ArrowLeft', KEY_NEXT: 'ArrowRight', KEY_PICK: '1-9', KEY_NEW: 'n', KEY_STOP: 'Escape', KEY_END: 'Shift+Delete', KEY_HOME: 'h' };
api('/api/hotkeys').then((k) => Object.assign(hotkeys, k), () => {});

// Whether a key press is the shortcut: the same modifiers held and the same key. For "1-9" it
// returns the digit, read from the key's place so Shift+1 is still 1. A Mac's delete key is
// Backspace to the browser, so there it counts as Delete too.
const mac = navigator.platform.startsWith('Mac');
function hotkey(e, name) {
	const parts = (hotkeys[name] || '').toLowerCase().split('+'), key = parts.pop();
	if (!key) return false;
	const mods = new Set(parts.map((m) => m === 'cmd' ? 'meta' : m));
	if (['shift', 'ctrl', 'alt', 'meta'].some((m) => mods.has(m) !== e[`${m}Key`])) return false;
	if (key === '1-9') return /^Digit[1-9]$/.test(e.code) && Number(e.code.slice(5));
	const pressed = e.key === ' ' ? 'space' : e.key.toLowerCase();
	return pressed === key || (mac && key === 'delete' && pressed === 'backspace');
}

document.addEventListener('keydown', (e) => {
	const step = hotkey(e, 'KEY_NEXT') ? 1 : hotkey(e, 'KEY_PREV') ? -1 : 0;
	if (!step || e.isComposing) return;
	const t = e.target;
	if (t.closest?.('.xterm, dialog') || !$('viewer').hidden || !$('settings').hidden || !$('docs').hidden || view?.mode === 'files' || document.querySelector('dialog[open]')) return; // the terminal and dialogs keep their arrows
	if ((t.matches?.('input, textarea') && t.value) || t.isContentEditable) return; // moving the cursor in typed text
	e.preventDefault();
	stepSession(step);
});

// Keys that only act outside text fields, the terminal and dialogs: pick an option on the open card,
// start a session from home, stop Claude, ask to end the session, go home, and Enter back into the
// message box. Stop works from the message box too.
document.addEventListener('keydown', (e) => {
	if (e.isComposing || e.defaultPrevented) return; // Escape that just closed the image viewer
	const t = e.target;
	if (t.id === 'compose-input' && view && hotkey(e, 'KEY_STOP')) {
		e.preventDefault();
		$('chat-status').querySelector('.status-stop')?.click();
		return;
	}
	if (t.closest?.('.xterm, dialog') || t.matches?.('input, textarea, select') || t.isContentEditable) return;
	if (!$('viewer').hidden || !$('settings').hidden || !$('docs').hidden || document.querySelector('dialog[open]')) return;
	const pick = view?.mode === 'chat' && hotkey(e, 'KEY_PICK');
	if (pick) {
		const opt = $('view').querySelector('.ask:not(.done):not(.trust) .ask-opts')?.querySelectorAll('.ask-opt')[pick - 1];
		if (opt && !opt.disabled) { e.preventDefault(); opt.click(); }
	} else if (!view && !$('home').hidden && hotkey(e, 'KEY_NEW')) {
		e.preventDefault();
		$('new-btn').click();
	} else if (view && view.mode !== 'files' && hotkey(e, 'KEY_STOP')) {
		e.preventDefault();
		$('chat-status').querySelector('.status-stop')?.click();
	} else if (view && view.mode !== 'files' && hotkey(e, 'KEY_END')) {
		e.preventDefault();
		confirmKill(view.name);
	} else if (view && hotkey(e, 'KEY_HOME')) {
		e.preventDefault();
		homeSel = `l:${view.name}`; // come back to the session you left
		go('');
	} else if (view?.mode === 'chat' && e.key === 'Enter' && !e.ctrlKey && !e.metaKey && !e.altKey && t === document.body) {
		e.preventDefault();
		$('compose-input').focus();
	}
});

// Home screen: Up/Down or Tab walk the session rows (from the search box too), Enter opens the
// picked one, and typing anything else goes into the search box.
document.addEventListener('keydown', (e) => {
	if (e.isComposing || e.defaultPrevented || view || $('home').hidden || document.querySelector('dialog[open]')) return;
	if (!$('viewer').hidden || !$('settings').hidden || !$('docs').hidden) return;
	const t = e.target, inSearch = t.id === 'recent-filter';
	if ((e.key === 'Tab' || e.key === 'Enter') && t.closest?.('.needs-stat')) return; // the waiting count is a button of its own
	if (!inSearch && (t.matches?.('input, textarea, select') || t.isContentEditable)) return;
	const step = e.key === 'ArrowDown' || (e.key === 'Tab' && !e.shiftKey) ? 1 : e.key === 'ArrowUp' || (e.key === 'Tab' && e.shiftKey) ? -1 : 0;
	const rows = homeRows();
	if (step && rows.length && !e.ctrlKey && !e.metaKey && !e.altKey) {
		e.preventDefault();
		const i = rows.findIndex((r) => r.dataset.key === homeSel);
		homeSel = rows[i < 0 ? (step > 0 ? 0 : rows.length - 1) : Math.min(Math.max(i + step, 0), rows.length - 1)].dataset.key;
		markHome();
	} else if (e.key === 'Enter' && homeSel && !e.shiftKey && !e.ctrlKey && !e.metaKey && !e.altKey) {
		const row = rows.find((r) => r.dataset.key === homeSel);
		if (row) { e.preventDefault(); row.click(); }
	} else if (!inSearch && t === document.body && e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
		$('recent-filter').focus(); // the key itself lands in the box
	}
});

{
	let start = null;
	document.addEventListener('touchstart', (e) => {
		start = null;
		if (!view || view.mode !== 'chat' || e.touches.length !== 1 || document.querySelector('dialog[open]')) return; // a sheet's own swipes stay in it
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

// Catches up at once. After a switch of network, or the phone having slept, a connection can look open
// and be dead: one the server hasn't been heard on for a while is opened again (it pings every 20s).
const DEAD = 45000;
function catchUp(quiet) {
	refresh(true);
	if (!events.ok || Date.now() - events.heard > quiet) { events.retry = 0; watchEvents(); }
	if (!view || view.ended) return;
	if (view.mode === 'term' && view.term && (view.ws?.readyState !== WebSocket.OPEN || Date.now() - view.heard > quiet)) { view.retry = 0; reconnect(view); }
	if (view.mode === 'chat') {
		if (view.chat?.ctl && Date.now() - view.chat.asked > 2000) view.chat.ctl.abort(); // likely on the old connection
		pollChat(view, true);
	}
}
document.addEventListener('visibilitychange', () => {
	if (document.hidden) { if (updated) freshen(); return; }
	keepAwake();
	catchUp(25000);
});
setInterval(() => {
	if (document.hidden) return;
	if (events.ws && Date.now() - events.heard > (events.ok ? DEAD : 15000)) watchEvents();
	if (view?.mode === 'term' && view.ws && !view.ended && Date.now() - view.heard > (view.ws.readyState === WebSocket.OPEN ? DEAD : 15000)) reconnect(view);
}, 5000);

// A newer tether is running: its files are fetched in the background, and the page reloads to use them
// as soon as that doesn't get in your way, at the latest when you leave it for a moment.
const loadedAt = Date.now();
let build = '', updated = false;
function newBuild(b) {
	if (b && build && b !== build) navigator.serviceWorker?.getRegistration().then((r) => r?.update()).catch(() => {});
	build = b || build;
}
function freshen() {
	const busy = listening || speaking || attached.size || unheard.length || document.querySelector('dialog[open]') || (view && carOn(view.name));
	if (!busy && (document.hidden || (Date.now() - loadedAt < 8000 && !$('compose-input').value && location.hash !== '#/settings'))) location.reload();
}

// A tap outside a popup closes it, like Cancel. It has to start outside too, so selecting text in a
// box and letting go past its edge doesn't close it.
for (const d of document.querySelectorAll('dialog')) {
	const outside = (e) => {
		const r = d.getBoundingClientRect();
		return e.target === d && (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom);
	};
	let began = false;
	d.addEventListener('pointerdown', (e) => { began = outside(e); });
	d.addEventListener('click', (e) => { if (began && outside(e)) d.close(); });
}

window.addEventListener('online', () => { // signal back: catch up now instead of at the next tick
	sending?.abort();
	catchUp(0);
	flushOutbox();
	retryUploads();
	hearLater();
});
window.addEventListener('hashchange', route);
if ('serviceWorker' in navigator) { // keeps the app's files on this device; needs HTTPS
	const had = !!navigator.serviceWorker.controller;
	navigator.serviceWorker.register('/sw.js', { updateViaCache: 'none' }).catch(() => {});
	navigator.serviceWorker.addEventListener('controllerchange', () => { if (had) { updated = true; freshen(); } });
}
fitViewport();
// A share or #/needs needs the sessions as they are now, not as this device last saw them.
const fresh = location.pathname === '/share' || location.hash === '#/needs';
Promise.race([savedSessions(), new Promise((done) => setTimeout(done, 400))])
	.then(() => fresh && Promise.race([refresh(true), new Promise((done) => setTimeout(done, 3000))]))
	.finally(() => {
		route();
		if (location.pathname === '/share') openShare(new URLSearchParams(location.search));
	});

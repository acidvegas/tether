// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/view.js
// Session view: header, menu, terminal, key bar, compose box, uploads.

'use strict';

function fontSize() {
	const saved = parseInt(localStorage.getItem('tether.fontSize'), 10);
	if (saved >= 7 && saved <= 28) return saved;
	return window.innerWidth < 600 ? 11 : 14;
}

function wsURL(name, cols, rows) {
	const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
	return `${proto}//${location.host}/ws?name=${encodeURIComponent(name)}&cols=${cols}&rows=${rows}`;
}

async function openView(name) {
	closeView();
	gitLine(null); // the last session's branch never shows on this one
	// a link to a session that ended or never existed: say so instead of opening an empty view
	if (!live.some((s) => s.name === name)) {
		const known = await api('/api/sessions').then((d) => (d.live || []).some((s) => s.name === name), () => true);
		if (location.hash.split('/')[2] !== name) return; // moved on while checking
		if (!known) {
			$('home').hidden = true;
			closeSettings();
			$('view').hidden = true;
			$('missing-text').textContent = `No live session named ${name}. It may have ended.`;
			$('missing').hidden = false;
			applyTheme(themeId());
			return;
		}
	}
	$('missing').hidden = true;
	$('home').hidden = true;
	closeSettings();
	$('view').hidden = false;
	giveTheme(name);
	applyTheme(themeId(name));
	viewHeader(name, 'running');
	$('compose-input').value = localStorage.getItem(draftKey(name)) || '';
	loadCommands(name); // for the / autocomplete
	renderAttached();
	contextBar(null); // until this session's first poll
	permMode(null);
	if ($('todos')) $('todos').hidden = true;
	renderModelChip(null);
	growCompose();
	$('jump').hidden = true;

	const v = { name, term: null, fit: null, ws: null, heard: 0, ctrl: false, ended: false, retry: 0, retryTimer: null, ro: null, gone: new AbortController(), mode: '', chat: null };
	view = v;
	keepAwake();
	updateViewState();
	startPolling();
	showMode(v);
	if (desktop.matches && v.mode === 'chat') $('compose-input').focus(); // type right away; Tab leaves the box for the other keys
	selectShared(name); // text just shared into this session, highlighted
}

// Loads the terminal and its fonts, and puts it on the page: not before it's shown, as it's most of
// what there is to download.
async function makeTerminal(v) {
	const fine = window.matchMedia('(pointer: fine)').matches;
	if (!document.querySelector('link[href="/vendor/xterm.css"]')) {
		const css = el('link');
		css.rel = 'stylesheet';
		css.href = '/vendor/xterm.css';
		document.head.prepend(css); // before app.css, which changes some of it
	}
	await script('/vendor/xterm.js');
	await Promise.all(['fit', 'unicode11', ...(fine ? ['webgl'] : [])].map((n) => script(`/vendor/addon-${n}.js`)));
	await document.fonts.load(`${fontSize()}px "JetBrains Mono"`).catch(() => {});
	await document.fonts.load(`bold ${fontSize()}px "JetBrains Mono"`).catch(() => {});
	if (v !== view || v.term) return;
	const term = v.term = new Terminal({
		fontFamily: '"JetBrains Mono", ui-monospace, monospace',
		fontSize: fontSize(),
		lineHeight: 1.1,
		cursorBlink: true,
		cursorStyle: 'block',
		allowProposedApi: true,
		scrollback: 2000,
		theme: termTheme(v.name),
		macOptionIsMeta: true,
		rightClickSelectsWord: true,
		drawBoldTextInBrightColors: false,
		minimumContrastRatio: 1,
	});
	const fit = v.fit = new FitAddon.FitAddon();
	term.loadAddon(fit);
	term.loadAddon(new Unicode11Addon.Unicode11Addon());
	term.unicode.activeVersion = '11';
	term.open($('term'));
	// WebGL on desktop only: at phone pixel ratios (3x) its glyphs rendered 3x too large in
	// testing, while the DOM renderer is correct there and fast enough for a phone screen.
	if (fine) {
		try {
			const webgl = new WebglAddon.WebglAddon();
			webgl.onContextLoss(() => webgl.dispose());
			term.loadAddon(webgl);
		} catch { /* DOM renderer fallback */ }
	}
	term.onData((d) => {
		if (v.ctrl && d.length === 1) {
			const c = d.toUpperCase().charCodeAt(0);
			if (c >= 64 && c <= 95) d = String.fromCharCode(c & 31);
			setCtrl(false);
		}
		send(enc.encode(d));
	});
	term.onBinary((d) => send(Uint8Array.from(d, (ch) => ch.charCodeAt(0))));
	term.onResize(({ cols, rows }) => sendJSON({ t: 'resize', cols, rows }));
	let fitTimer;
	v.ro = new ResizeObserver(() => { clearTimeout(fitTimer); fitTimer = setTimeout(() => { if (v.mode === 'term') fit.fit(); }, 60); });
	v.ro.observe($('term'));
	touchScroll(v);
}

function showTerminal(v) {
	if (!v.term) msg(['Loading the terminal…']);
	makeTerminal(v).then(() => {
		if (v !== view || v.mode !== 'term') return;
		msg(null);
		requestAnimationFrame(() => { if (v !== view || v.mode !== 'term') return; v.fit.fit(); if (!v.ended) connect(v); });
		if (window.matchMedia('(pointer: fine)').matches) v.term.focus();
	}, () => { // no connection: again in a moment
		if (v !== view || v.mode !== 'term') return;
		msg(['Reconnecting…']);
		v.retryTimer = setTimeout(() => { if (v === view && v.mode === 'term') showTerminal(v); }, 3000);
	});
}

// The address says when it's the file browser; otherwise it's the chat or the terminal, whichever was last.
function showMode(v) {
	const place = filesPlace();
	setMode(v, place ? 'files' : localStorage.getItem('tether.mode') === 'term' ? 'term' : 'chat');
	if (place) { v.filesAt = location.hash; openFiles(); }
}

// Chat mode reads the transcript and needs no terminal; the terminal only attaches (and only resizes
// the tmux window to this screen) while terminal mode is open.
const MODE_ICONS = {
	term: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="3"/><path d="M7 9l3 3-3 3M12.5 15H17"/></svg>',
	files: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 18.5V6a2 2 0 0 1 2-2h4.2l2.3 2.5H19a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>',
	chat: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 12a8 8 0 0 1-11.6 7.1L4 20l1-4.6A8 8 0 1 1 21 12z"/></svg>',
};

function setMode(v, mode) {
	if (v !== view || v.mode === mode) return;
	v.mode = mode;
	if (mode !== 'files') localStorage.setItem('tether.mode', mode);
	$('view').dataset.mode = mode;
	for (const [id, own, label] of [['mode-item', 'term', 'Open terminal'], ['files-item', 'files', 'Files']]) {
		const text = mode === own ? 'Back to chat' : label;
		$(id).innerHTML = MODE_ICONS[mode === own ? 'chat' : own] + `<span class="label">${text}</span>`;
		$(id).title = text;
	}
	applyFont(v);
	if (mode === 'term') {
		stopChat(v);
		showTerminal(v);
	} else {
		clearTimeout(v.retryTimer);
		if (v.ws) { v.ws.onclose = null; v.ws.close(1000); v.ws = null; }
		if (mode === 'chat') startChat(v);
		else stopChat(v);
	}
}

function connect(v) {
	if (v !== view || v.ended || v.mode !== 'term') return;
	const waiting = events.ws?.readyState === WebSocket.CONNECTING;
	const ws = v.ws = new WebSocket(wsURL(v.name, v.term.cols, v.term.rows));
	ws.binaryType = 'arraybuffer';
	v.heard = Date.now();
	if (waiting) watchEvents(); // out of the way, and again once this one is open
	openWithin(ws, 15000);
	setTimeout(() => { if (v === view && v.ws === ws && ws.readyState === WebSocket.CONNECTING) msg(['Connecting…']); }, 1000);
	ws.onopen = () => {
		v.retry = 0;
		msg(null);
		v.fit.fit();
		sendJSON({ t: 'resize', cols: v.term.cols, rows: v.term.rows });
	};
	ws.onmessage = (e) => {
		v.heard = Date.now();
		if (typeof e.data !== 'string') { v.term.write(new Uint8Array(e.data)); v.seenAt = v.seenAt || setTimeout(() => { v.seenAt = 0; markSeen(v.name); }, 2000); return; }
		try { if (JSON.parse(e.data).t === 'exit') ended(v); } catch { /* ignore */ }
	};
	ws.onclose = (e) => {
		if (v !== view || v.ws !== ws) return;
		if (e.code === 1000 || v.ended) { ended(v); return; }
		// Lost connection (phone slept, network blip): retry, tmux redraws the screen on attach.
		const delay = Math.min(1000 * 2 ** v.retry++, 10000);
		msg(['Reconnecting…']);
		v.retryTimer = setTimeout(() => reconnect(v), delay);
	};
}

function reconnect(v) {
	if (v !== view || v.ended || v.mode !== 'term' || !v.term) return;
	clearTimeout(v.retryTimer);
	if (v.ws) { v.ws.onclose = null; v.ws.onmessage = null; v.ws.close(); }
	v.term.reset();
	connect(v);
}

function ended(v) {
	if (v.ended) return;
	v.ended = true;
	badge($('view-state'), 'ended', 'view-state');
	localStorage.removeItem(draftKey(v.name));
	dropSaved(v.name);
	stopChat(v);
	if (v.mode === 'term') msg(['Session ended'], true);
	else chatStatus(v, 'ended');
}

function msg(lines, withBack) {
	const box = $('term-msg');
	if (!lines) { box.hidden = true; return; }
	box.replaceChildren(...lines.map((l) => el('div', null, l)));
	if (withBack) {
		const b = el('button', 'btn', 'Back to sessions');
		b.onclick = () => go(null);
		box.append(b);
	}
	box.hidden = false;
}

function closeView() {
	const v = view;
	if (!v) return;
	view = null;
	unwatch(v.name);
	carLeave();
	letSleep();
	clearTimeout(v.retryTimer);
	stopChat(v);
	v.gone.abort();
	closeSwitchSheet();
	leaveCommands();
	renderModelChip(null);
	renderUnsent(v, null);
	v.ro?.disconnect();
	if (v.ws) { v.ws.onclose = null; v.ws.close(1000); }
	v.term?.dispose();
	$('term').replaceChildren();
	$('chat-log').replaceChildren();
	$('chat-log').classList.remove('loading');
	$('chat-status').hidden = true;
	msg(null);
	setCtrl(false);
	renderStats(); // back to the home screen's title
}

// The screen stays on while a session is open, until 5 minutes pass without a touch or key; then
// the phone's own auto-lock applies again. The browser drops the lock whenever the page is hidden,
// so it is taken again when the page comes back (see main.js). Hands-free car mode keeps it with no
// 5-minute release, since the phone sits in a mount and is never touched (set by carPanel in car.js).
const awakeFor = 5 * 60 * 1000;
let wakeLock = null; // promise of the lock, or null
let sleepTimer = 0;
let carAwake = false;
function keepAwake() {
	if (!view || document.hidden || !navigator.wakeLock) return;
	clearTimeout(sleepTimer);
	if (!carAwake) sleepTimer = setTimeout(letSleep, awakeFor);
	if (wakeLock) return;
	const p = wakeLock = navigator.wakeLock.request('screen').then((l) => {
		l.onrelease = () => { if (wakeLock === p) wakeLock = null; };
		return l;
	}).catch(() => { if (wakeLock === p) wakeLock = null; });
}
function letSleep() {
	clearTimeout(sleepTimer);
	wakeLock?.then((l) => l?.release());
	wakeLock = null;
}
for (const ev of ['pointerdown', 'keydown', 'input', 'wheel', 'touchmove']) document.addEventListener(ev, keepAwake, { passive: true });

function send(bytes) {
	if (view && view.ws && view.ws.readyState === WebSocket.OPEN) view.ws.send(bytes);
}

function sendJSON(obj) {
	if (view && view.ws && view.ws.readyState === WebSocket.OPEN) view.ws.send(JSON.stringify(obj));
}

function updateViewState() {
	if (!view || view.ended) return;
	const s = live.find((x) => x.name === view.name);
	if (s) viewHeader(view.name, s.state);
}

// Header of the session view: avatar, the session's title (or its folder) and what it's doing.
function viewHeader(name, state) {
	const s = live.find((x) => x.name === name);
	$('view-name').textContent = s ? (s.title || s.prompt || dirName(s.cwd)) : name;
	$('view-proj').textContent = s?.project || '';
	$('view-proj').title = s ? tilde(s.cwd) : '';
	document.title = s?.project ? `${s.project}: ${$('view-name').textContent}` : `${$('view-name').textContent} - tether`;
	$('view-name').title = s?.renaming ? 'Renames when Claude finishes this turn' : 'Rename';
	$('view-name').classList.toggle('renaming', !!s?.renaming);
	avatar($('view-avatar'), name, s ? dirName(s.cwd) : name.replace(/^claude-/, ''), s ? iconURL(s.cwd, s.icon) : '');
	badge($('view-state'), state, 'view-state', (state === 'background' && s?.background) || undefined);
	$('view-shells').hidden = !(state === 'working' && s?.background);
	$('view-shells').textContent = s?.background || '';
	navHints();
}

// The repo's branch, uncommitted changes and commits ahead or behind, like a shell prompt: "main ✱ ↑2".
function gitLine(g) {
	const e = $('view-git');
	e.hidden = !g;
	if (!g) return;
	e.textContent = [g.branch + (g.dirty ? ' ✱' : ''), g.ahead ? `↑${g.ahead}` : '', g.behind ? `↓${g.behind}` : ''].filter(Boolean).join(' ');
	e.title = [`On ${g.branch}`, g.dirty && 'uncommitted changes', g.ahead && `${g.ahead} to push`, g.behind && `${g.behind} to pull`].filter(Boolean).join(', ');
}

function setCtrl(on) {
	if (view) view.ctrl = on;
	document.querySelector('[data-key="ctrl"]').classList.toggle('on', on);
}

// Swipes become mouse-wheel events, one per row of finger travel. tmux passes them to Claude, which
// tether starts with wheel acceleration off, so each event scrolls exactly one line and the view stays
// under the finger. A flick keeps going with momentum; touching the screen stops it.
function touchScroll(v) {
	const screen = $('term'), signal = v.gone.signal; // the element stays when the session closes
	let lastY = null;
	let lastT = 0;
	let vel = 0; // px per ms, positive = finger moving down = older output
	let acc = 0; // px not yet turned into whole rows
	let pending = 0; // wheel events not yet sent, positive = up
	let frame = 0;
	let fling = 0;

	const take = () => {
		const row = screen.clientHeight / v.term.rows;
		const lines = Math.trunc(acc / row);
		if (!lines) return;
		acc -= lines * row;
		pending += lines;
		if (!frame) frame = requestAnimationFrame(() => {
			frame = 0;
			const n = Math.min(Math.abs(pending), 200);
			const x = Math.ceil(v.term.cols / 2);
			const y = Math.ceil(v.term.rows / 2);
			if (n) send(enc.encode(`\x1b[<${pending > 0 ? 64 : 65};${x};${y}M`.repeat(n)));
			pending = 0;
		});
	};

	screen.addEventListener('touchstart', (e) => {
		cancelAnimationFrame(fling);
		if (e.touches.length !== 1) { lastY = null; return; }
		lastY = e.touches[0].clientY;
		lastT = e.timeStamp;
		vel = 0;
		acc = 0;
	}, { passive: true, capture: true, signal });

	screen.addEventListener('touchmove', (e) => {
		if (lastY === null || e.touches.length !== 1) return;
		e.preventDefault();
		e.stopPropagation();
		const cy = e.touches[0].clientY;
		const dt = Math.max(1, e.timeStamp - lastT);
		vel = 0.6 * ((cy - lastY) / dt) + 0.4 * vel;
		acc += cy - lastY;
		lastY = cy;
		lastT = e.timeStamp;
		take();
	}, { passive: false, capture: true, signal });

	screen.addEventListener('touchend', (e) => {
		if (lastY === null) return;
		lastY = null;
		if (e.timeStamp - lastT > 60 || Math.abs(vel) < 0.4) return; // finger stopped before lifting
		vel = Math.max(-3, Math.min(3, vel));
		let prev = performance.now();
		const tick = (now) => {
			const dt = Math.min(now - prev, 50);
			prev = now;
			acc += vel * dt;
			vel *= Math.pow(0.994, dt);
			take();
			if (Math.abs(vel) > 0.03) fling = requestAnimationFrame(tick);
		};
		fling = requestAnimationFrame(tick);
	}, { passive: true, capture: true, signal });
}

// Key bar: act on pointerdown and cancel it, so the phone keyboard and terminal focus stay put.
$('keybar').addEventListener('pointerdown', (e) => {
	const b = e.target.closest('button');
	if (!b || !view?.term) return;
	e.preventDefault();
	const k = b.dataset.key;
	if (k === 'ctrl') { setCtrl(!view.ctrl); return; }
	if (k === 'kbd') { view.term.focus(); return; }
	if (ARROWS[k]) {
		send(enc.encode((view.term.modes.applicationCursorKeysMode ? '\x1bO' : '\x1b[') + ARROWS[k]));
		return;
	}
	if (KEYS[k]) send(enc.encode(KEYS[k]));
});
$('keybar').addEventListener('click', (e) => e.preventDefault());

// Compose box: a whole message at once, so autocorrect and dictation work. The server pastes it
// into Claude as one bracketed paste and presses Enter.
// Holding the send button sends now, like Claude Code's Ctrl+X Ctrl+S: what's typed goes in right
// away instead of waiting behind Claude's turn, along with anything already queued.
let sendNow = false;
{
	const btn = $('compose').querySelector('.round-btn.send');
	let timer, held = false;
	btn.addEventListener('pointerdown', (e) => {
		if (e.button) return;
		held = false;
		clearTimeout(timer);
		timer = setTimeout(() => {
			held = sendNow = true;
			if (navigator.vibrate) navigator.vibrate(30);
			$('compose').requestSubmit();
		}, 500);
	});
	for (const t of ['pointerup', 'pointerleave', 'pointercancel']) btn.addEventListener(t, () => clearTimeout(timer));
	btn.addEventListener('click', (e) => { if (held) { held = false; e.preventDefault(); } }); // already sent
	btn.addEventListener('contextmenu', (e) => e.preventDefault()); // no long-press menu on phones
}

$('compose').onsubmit = (e) => {
	e.preventDefault();
	const now = sendNow;
	sendNow = false;
	if (!view) return;
	const v = view, input = $('compose-input');
	const files = attached.get(v.name) || [];
	if (files.some((f) => !f.path)) {
		toast(files.some((f) => f.failed) ? "An attachment isn't uploaded yet: tap it to try again, or remove it." : 'Still uploading…');
		return;
	}
	stopSpeaking(); // you sent something: what car mode was saying is moot
	const typed = input.value;
	// /model and /effort open the model sheet instead: typed, Claude Code would save them as defaults
	const prefill = files.length ? null : interceptSlash(typed);
	if (prefill) {
		input.value = '';
		saveDraft();
		growCompose();
		if (carOn(v.name)) { // nobody's looking at the screen: don't open a sheet, and don't send it either
			speak(PARKED);
			toast(PARKED);
			return;
		}
		if (window.matchMedia('(pointer: coarse)').matches) input.blur();
		openSwitchSheet(v, prefill);
		return;
	}
	const side = !files.length && !carOn(v.name) && /^\/btw(?:\s+([\s\S]*))?$/.exec(typed.trim());
	if (side) { // its answer isn't part of the chat
		input.value = '';
		saveDraft();
		growCompose();
		openSide(side[1] || '');
		return;
	}
	const text = files.length ? `${typed.trimEnd()} ${files.map((i) => i.path).join(' ')}`.trim() : typed;
	const item = { id: newID(), name: v.name, text, now, at: Date.now() };
	try { saveOutbox([...outbox(), item]); } catch { toast("This device's storage is full: the message wasn't sent."); return; }
	input.value = '';
	attached.delete(v.name);
	renderAttached();
	if (window.matchMedia('(pointer: coarse)').matches) input.blur(); // close the phone keyboard
	saveDraft();
	growCompose();
	const p = v.mode === 'chat' ? showSent(v, text) : null;
	if (p) { outboxShown.set(item.id, p); $('chat').scrollTop = $('chat').scrollHeight; }
	flushOutbox();
};

// Every message goes through an outbox in localStorage and leaves it once tether has it, so one sent
// with a bad connection survives a reload or the app being closed, and they go out in order. Each
// carries an ID, so the server types it into Claude once even when its answer got lost. One that
// tether refuses stays, marked as not sent, until you try it again or delete it.
const UNSENT_DAYS = 7;
const SESSION_ENDED = 'the session has ended';
const outbox = () => { try { return JSON.parse(localStorage.getItem('tether.outbox')) || []; } catch { return []; } };
const saveOutbox = (q) => localStorage.setItem('tether.outbox', JSON.stringify(q));
const outboxShown = new Map(); // id: its bubble
// A session that ended never comes back under its name, so what it didn't get isn't kept.
saveOutbox(outbox().filter((i) => !i.failed || i.failed !== SESSION_ENDED && Date.now() - i.at < UNSENT_DAYS * 864e5));

// Sent while the chat's model switch is pending: tether types it in once the switch is done. Until
// then an "enqueue" without text (see renderEvent) isn't this one.
function markHeld(p) {
	if (!p) { toast('Held until the switch finishes'); return; }
	p.held = true;
	p.wrap.classList.remove('unsent');
	p.wrap.classList.add('queued');
	p.wrap.querySelector('.msg-time').textContent = 'Held until the switch finishes';
}

// what a message's bubble says while it isn't sent
function markUnsent(item, text) {
	const p = outboxShown.get(item.id);
	if (!p?.wrap.isConnected) return;
	p.wrap.classList.add('queued');
	p.wrap.classList.toggle('unsent', !!item.failed);
	const time = p.wrap.querySelector('.msg-time');
	if (!item.failed) { if (time.textContent !== text) time.textContent = text; return; }
	const button = (label, act) => { const b = el('button', 'unsent-btn', label); b.type = 'button'; b.onclick = act; return b; };
	time.replaceChildren(`Not sent: ${item.failed}`, button('Try again', () => {
		saveOutbox(outbox().map((i) => (i.id === item.id ? { ...i, failed: undefined } : i)));
		markUnsent({ ...item, failed: undefined }, 'Sending…');
		flushOutbox();
	}), button('Delete', () => {
		saveOutbox(outbox().filter((i) => i.id !== item.id));
		outboxShown.delete(item.id);
		if (view) unshowSent(view, p);
	}));
}

// this session's messages that aren't sent yet, shown again after a reload or a fresh chat load
function showOutbox(v) {
	for (const item of outbox()) {
		if (item.name !== v.name || outboxShown.get(item.id)?.wrap.isConnected) continue;
		const p = showSent(v, item.text, !!item.failed);
		if (p) { outboxShown.set(item.id, p); markUnsent(item, 'Waiting for connection…'); }
	}
}

let flushing = false, sending = null;
async function flushOutbox() {
	if (flushing) return;
	const next = () => outbox().find((i) => !i.failed);
	if (!next()) return;
	flushing = true;
	let sent = false;
	try {
		for (let item; (item = next());) {
			const slow = setTimeout(() => markUnsent(item, 'Sending…'), 1500);
			let r;
			sending = new AbortController();
			try {
				r = await ask('/api/send', { body: { name: item.name, text: item.text, now: item.now }, id: item.id, ctl: sending });
			} catch {
				for (const i of outbox()) if (!i.failed) markUnsent(i, 'Waiting for connection…');
				connection(false);
				return;
			} finally { clearTimeout(slow); sending = null; }
			if (!r.ok) {
				item.failed = r.status === 404 ? SESSION_ENDED : r.data.error || `HTTP ${r.status}`;
				saveOutbox(outbox().map((i) => (i.id === item.id ? item : i)));
				if (view?.name === item.name && view.mode === 'chat' && !outboxShown.get(item.id)?.wrap.isConnected) showOutbox(view); // a command has no bubble until now
				markUnsent(item);
				if (!outboxShown.get(item.id)?.wrap.isConnected) toast(`Not sent: ${item.failed}`);
				continue;
			}
			sent = true;
			saveOutbox(outbox().filter((i) => i.id !== item.id));
			const p = outboxShown.get(item.id);
			outboxShown.delete(item.id);
			if (p?.slash && view) { unshowSent(view, p); if (r.data?.held) markHeld(null); }
			else if (r.data?.held) markHeld(p?.wrap.isConnected ? p : null); // a model switch is pending: tether sends it after
			else if (r.repeat && view?.chat?.pending.includes(p) && view.chat.said.some((text) => pendingMatch(p, text))) unshowSent(view, p); // the chat had it from the transcript already
			else if (p?.wrap.isConnected && p.wrap.classList.contains('queued') && view?.chat?.pending.includes(p) && p.sent) {
				p.wrap.classList.remove('queued', 'unsent');
				p.wrap.querySelector('.msg-time').replaceWith(stamp(new Date().toISOString()));
			}
		}
		connection(true);
	} finally {
		flushing = false;
		if (sent && view?.mode === 'chat') pollChat(view, true);
	}
}
setInterval(() => { flushOutbox(); retryUploads(); hearLater(); }, 5000);

// Half-typed messages are kept per session, across switching sessions, modes and reloads.
const draftKey = (name) => `tether.draft.${name}`;
function saveDraft() {
	if (!view) return;
	const t = $('compose-input').value;
	if (t) localStorage.setItem(draftKey(view.name), t);
	else localStorage.removeItem(draftKey(view.name));
}

// Files attached in the compose box, per session. Each is saved on the server for that session: an
// image stays as a thumbnail until sent, when its path goes behind the message; any other file's path
// is put in the message. One that can't be uploaded stays too, and is tried again once there's a
// connection, or with a tap. Kept in memory only: a reload drops them.
const attached = new Map(); // session name -> [{name, blob, url, path, pct, failed}]
function renderAttached() {
	const box = $('compose-images');
	const files = (view && attached.get(view.name)) || [];
	const name = view?.name;
	box.replaceChildren(...files.map((f) => {
		const tile = el('div', `compose-img${f.path ? '' : f.failed ? ' failed' : ' loading'}`);
		if (f.url) {
			const pic = el('img');
			pic.src = f.url;
			pic.alt = '';
			tile.append(pic);
		} else tile.append(el('span', 'compose-file-name', f.name));
		if (!f.path) {
			const note = f.note = el('span', 'compose-img-note', f.failed ? 'Retry' : `${f.pct}%`);
			tile.append(note);
			if (f.failed) { tile.title = f.failed; tile.onclick = () => { if (!/can't reach/i.test(f.failed)) toast(f.failed); sendFile(name, f); }; }
		}
		const x = el('button');
		x.type = 'button';
		x.title = 'Remove';
		x.setAttribute('aria-label', 'Remove');
		x.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg>';
		x.onclick = (e) => { e.stopPropagation(); detach(name, f); };
		tile.append(x);
		return tile;
	}));
	box.hidden = !files.length;
}

function detach(name, f) {
	const left = (attached.get(name) || []).filter((i) => i !== f);
	if (left.length) attached.set(name, left); else attached.delete(name);
	renderAttached();
}

// A photo is made smaller first: Claude looks at no more than this many pixels a side, and it's sent
// many times faster. Screenshots that fit stay as they are.
const PHOTO_MAX = 2576;
async function smaller(blob, name) {
	const type = /^image\/(png|jpeg|webp|heic|heif)$/.exec(blob.type)?.[1];
	if (!type) return { blob, name };
	try {
		const pic = await createImageBitmap(blob);
		const k = Math.min(1, PHOTO_MAX / Math.max(pic.width, pic.height));
		const keep = !type.startsWith('hei'); // Claude can't read those
		if (k === 1 && keep && (type === 'png' || blob.size < 1.5e6)) return { blob, name };
		const c = el('canvas');
		c.width = Math.round(pic.width * k);
		c.height = Math.round(pic.height * k);
		const g = c.getContext('2d');
		g.imageSmoothingQuality = 'high';
		g.drawImage(pic, 0, 0, c.width, c.height);
		pic.close();
		const as = (t, q) => new Promise((done) => c.toBlob(done, t, q));
		let out = type === 'png' && await as('image/png');
		if (!out || out.size > 1.5e6) {
			g.globalCompositeOperation = 'destination-over'; // what was see-through turns white, not black
			g.fillStyle = '#fff';
			g.fillRect(0, 0, c.width, c.height);
			out = await as('image/jpeg', 0.87);
		}
		if (!out || (keep && out.size >= blob.size)) return { blob, name };
		return { blob: out, name: `${name.replace(/\.\w+$/, '')}.${out.type === 'image/png' ? 'png' : 'jpg'}` };
	} catch { return { blob, name }; } // not a picture this browser can read
}

async function sendFile(session, f) {
	if (f.busy || f.path) return;
	f.busy = true;
	f.failed = '';
	f.pct = 0;
	renderAttached();
	try {
		const { path } = await upload(`/api/upload?${new URLSearchParams({ name: session, filename: f.name })}`, f.blob, (pct) => { f.pct = pct; if (f.note?.isConnected) f.note.textContent = `${pct}%`; });
		f.path = path;
	} catch (err) {
		f.failed = err.message;
		f.offline = err.offline;
	}
	f.busy = false;
	if (!(attached.get(session) || []).includes(f)) return; // removed meanwhile
	if (!f.path) { renderAttached(); return; }
	// desktop terminal view has no message box: type the path into the terminal instead
	const open = view?.name === session, term = open && getComputedStyle($('compose')).display === 'none';
	if (f.url) sentImages.set(f.path, f.url); // previewed in the sent bubble
	if (f.url && !term) { renderAttached(); return; }
	detach(session, f);
	if (term) { send(enc.encode(`${f.path} `)); return; }
	const add = (t) => (t && !/\s$/.test(t) ? `${t} ` : t) + `${f.path} `;
	if (!open) { localStorage.setItem(draftKey(session), add(localStorage.getItem(draftKey(session)) || '')); return; }
	$('compose-input').value = add($('compose-input').value);
	saveDraft();
	growCompose();
}

function retryUploads() {
	for (const [session, files] of attached) for (const f of files) if (f.failed && f.offline) sendFile(session, f);
}

$('compose-attach').onclick = () => $('compose-file').click();
$('compose-attach-btn').onclick = () => $('compose-file').click();
$('compose-file').onchange = async () => {
	const picked = [...$('compose-file').files];
	$('compose-file').value = '';
	if (!view || !picked.length) return;
	const session = view.name;
	const hidden = getComputedStyle($('compose')).display === 'none';
	if (hidden) toast(picked.length === 1 ? 'Uploading…' : `Uploading ${picked.length} files…`);
	for (const file of picked) {
		try {
			// read once into memory: on iOS the picked file can vanish later, breaking a preview made from it
			const f = await smaller(new Blob([await file.arrayBuffer()], { type: file.type }), file.name);
			if (/^image\/(png|jpeg|gif|webp)$/.test(f.blob.type)) f.url = URL.createObjectURL(f.blob);
			attached.set(session, [...(attached.get(session) || []), f]);
			const sent = sendFile(session, f);
			if (hidden) { await sent; if (f.failed) { toast(f.failed); detach(session, f); } }
		} catch (err) { toast(err.message); }
	}
	if (view?.name === session) (hidden ? view.term : $('compose-input'))?.focus();
};

// Jump to latest: shown when scrolled up past a question card's buttons, which it would cover, or when
// new messages arrived meanwhile, with a dot.
$('chat').addEventListener('scroll', () => {
	const box = $('chat');
	const left = box.scrollHeight - box.scrollTop - box.clientHeight, atBottom = left < 4;
	if (view?.chat) view.chat.stuck = atBottom; // scrolled up even a little: new content no longer pulls you down
	if (view && box.scrollTop < 400) loadOlder(view);
	if (atBottom) $('jump').classList.remove('new');
	$('jump').hidden = left < 120 && !$('jump').classList.contains('new');
}, { passive: true });
$('jump').onclick = () => { const box = $('chat'); box.scrollTo({ top: box.scrollHeight, behavior: 'smooth' }); };
$('mode-item').onclick = () => {
	if (!view) return;
	if (view.mode !== 'files') { setMode(view, view.mode === 'chat' ? 'term' : 'chat'); return; }
	localStorage.setItem('tether.mode', 'term');
	go(view.name);
};
$('files-item').onclick = () => {
	if (!view) return;
	if (view.mode !== 'files') { location.hash = view.filesAt || filesHash(view.name); return; } // where you left off
	localStorage.setItem('tether.mode', 'chat');
	go(view.name);
};
// A private session shows nothing of itself on the Even G2 glasses or in a phone alert. Only there when
// glasses are paired, or to turn it off again.
const GLASSES_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="6.5" cy="14" r="3.5"/><circle cx="17.5" cy="14" r="3.5"/><path d="M10 13.5a2.2 2.2 0 0 1 4 0M3 13l1.5-6H6M21 13l-1.5-6H18"/></svg>';
function privateMenu() {
	const s = view && live.find((x) => x.name === view.name);
	const label = s?.private ? 'Show on glasses' : 'Hide from glasses';
	$('private-item').hidden = !s || !(s.private || sessions.data.glasses);
	$('private-item').innerHTML = GLASSES_SVG + `<span class="label">${label}</span>`;
	$('private-item').title = label;
}
$('private-item').onclick = async () => {
	const s = view && live.find((x) => x.name === view.name);
	if (!s) return;
	const on = !s.private;
	try {
		await api('/api/private', { name: s.name, on });
		s.private = on;
		toast(on ? 'Private: glasses and phone alerts only say that Claude needs you or has finished' : 'This session is on the glasses again');
	} catch (err) {
		toast(err.message);
	}
};
$('menu-btn').onclick = (e) => { e.stopPropagation(); carMenu(); privateMenu(); $('menu').hidden = !$('menu').hidden; };
$('menu').addEventListener('click', () => { $('menu').hidden = true; });
document.addEventListener('click', (e) => { if (!$('menu').hidden && !e.target.closest('#menu')) $('menu').hidden = true; });
// Desktop (real keyboard): Enter sends, Shift-Enter adds a line. Phones: the return key adds a line
// and the send button sends.
const desktop = window.matchMedia('(hover: hover) and (pointer: fine)');
$('compose-input').setAttribute('enterkeyhint', desktop.matches ? 'send' : 'enter');
$('compose-input').addEventListener('keydown', (e) => {
	if (e.key === 'Enter' && !e.isComposing && e.shiftKey !== desktop.matches) {
		e.preventDefault();
		$('compose').requestSubmit();
	} else if (e.key === 'Tab' && !e.shiftKey && desktop.matches) {
		e.preventDefault();
		e.target.blur();
	}
});
// The bar keeps its height while the box is measured: otherwise the chat grows for that instant and
// WebKit pulls its scroll position up to fit, leaving the backlog shifted until the next poll.
function growCompose() {
	const t = $('compose-input');
	if (!t.offsetParent) return; // hidden (car mode): it would measure as 0 and stay squashed
	const bar = $('compose');
	bar.style.minHeight = `${bar.offsetHeight}px`;
	t.style.height = 'auto';
	t.style.height = `${t.scrollHeight}px`;
	bar.style.minHeight = '';
}
$('compose-input').addEventListener('input', () => { growCompose(); saveDraft(); });
let pinChatUntil = 0;
function chatToBottom() { const box = $('chat'); box.scrollTop = box.scrollHeight; }
$('compose-input').addEventListener('focus', () => {
	if (!view || view.mode !== 'chat') return;
	pinChatUntil = Date.now() + 1000;
	chatToBottom();
});

function chatFont() {
	const saved = parseInt(localStorage.getItem('tether.chatFont'), 10);
	return saved >= 10 && saved <= 24 ? saved : 14;
}

function applyFont(v) {
	for (const id of ['chat', 'files']) $(id).style.setProperty('--chat-fs', `${chatFont()}px`);
}

function setFont(delta) {
	if (!view) return;
	if (view.mode !== 'term') {
		localStorage.setItem('tether.chatFont', Math.max(10, Math.min(24, chatFont() + delta)));
		applyFont(view);
		return;
	}
	if (!view.term) return;
	const size = Math.max(7, Math.min(28, view.term.options.fontSize + delta));
	localStorage.setItem('tether.fontSize', size);
	view.term.options.fontSize = size;
	view.fit.fit();
}
$('font-down').onclick = () => setFont(-1);
$('font-up').onclick = () => setFont(1);
$('view-kill').onclick = () => { if (view) confirmKill(view.name); };
$('back').onclick = () => go(null);

// Keep the terminal view sized to the visible viewport when the phone keyboard opens.
// The keyboard is taken as open when the visible height drops well below the tallest seen so far
// (window.innerHeight can't be compared against: iOS standalone shrinks it along with the viewport).
let tallestViewport = 0;
function fitViewport() {
	const vv = window.visualViewport;
	if (!vv) return;
	tallestViewport = Math.max(tallestViewport, vv.height);
	document.documentElement.style.setProperty('--vvh', `${vv.height}px`);
	document.documentElement.classList.toggle('kbd', vv.height < tallestViewport - 120);
	$('view').style.transform = vv.offsetTop ? `translateY(${vv.offsetTop}px)` : '';
	if (Date.now() < pinChatUntil) chatToBottom();
}
if (window.visualViewport) {
	visualViewport.addEventListener('resize', fitViewport);
	visualViewport.addEventListener('scroll', fitViewport);
}

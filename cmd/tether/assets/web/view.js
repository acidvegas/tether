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
	renderComposeImages();
	contextBar(null); // until this session's first poll
	growCompose();
	$('jump').hidden = true;

	await document.fonts.load(`${fontSize()}px "JetBrains Mono"`).catch(() => {});
	await document.fonts.load(`bold ${fontSize()}px "JetBrains Mono"`).catch(() => {});

	const term = new Terminal({
		fontFamily: '"JetBrains Mono", ui-monospace, monospace',
		fontSize: fontSize(),
		lineHeight: 1.1,
		cursorBlink: true,
		cursorStyle: 'block',
		allowProposedApi: true,
		scrollback: 2000,
		theme: termTheme(name),
		macOptionIsMeta: true,
		rightClickSelectsWord: true,
		drawBoldTextInBrightColors: false,
		minimumContrastRatio: 1,
	});
	const fit = new FitAddon.FitAddon();
	term.loadAddon(fit);
	term.loadAddon(new Unicode11Addon.Unicode11Addon());
	term.unicode.activeVersion = '11';
	term.open($('term'));
	// WebGL on desktop only: at phone pixel ratios (3x) its glyphs rendered 3x too large in
	// testing, while the DOM renderer is correct there and fast enough for a phone screen.
	if (window.matchMedia('(pointer: fine)').matches) {
		try {
			const webgl = new WebglAddon.WebglAddon();
			webgl.onContextLoss(() => webgl.dispose());
			term.loadAddon(webgl);
		} catch { /* DOM renderer fallback */ }
	}
	const v = { name, term, fit, ws: null, ctrl: false, ended: false, retry: 0, retryTimer: null, ro: null, mode: '', chat: null };
	view = v;
	keepAwake();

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
	updateViewState();
	startPolling();
	showMode(v);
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
		msg(null);
		requestAnimationFrame(() => { v.fit.fit(); if (!v.ended) connect(v); });
		if (window.matchMedia('(pointer: fine)').matches) v.term.focus();
	} else {
		clearTimeout(v.retryTimer);
		if (v.ws) { v.ws.onclose = null; v.ws.close(1000); v.ws = null; }
		if (mode === 'chat') startChat(v);
		else stopChat(v);
	}
}

function connect(v) {
	if (v !== view || v.ended || v.mode !== 'term') return;
	const ws = new WebSocket(wsURL(v.name, v.term.cols, v.term.rows));
	ws.binaryType = 'arraybuffer';
	v.ws = ws;
	ws.onopen = () => {
		v.retry = 0;
		msg(null);
		v.fit.fit();
		sendJSON({ t: 'resize', cols: v.term.cols, rows: v.term.rows });
	};
	ws.onmessage = (e) => {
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
	if (v !== view || v.ended || v.mode !== 'term') return;
	clearTimeout(v.retryTimer);
	if (v.ws) { v.ws.onclose = null; v.ws.close(); }
	v.term.reset();
	connect(v);
}

function ended(v) {
	if (v.ended) return;
	v.ended = true;
	badge($('view-state'), 'ended', 'view-state');
	localStorage.removeItem(draftKey(v.name));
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
	v.ro.disconnect();
	if (v.ws) { v.ws.onclose = null; v.ws.close(1000); }
	v.term.dispose();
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
// so it is taken again when the page comes back (see main.js).
const awakeFor = 5 * 60 * 1000;
let wakeLock = null; // promise of the lock, or null
let sleepTimer = 0;
function keepAwake() {
	if (!view || document.hidden || !navigator.wakeLock) return;
	clearTimeout(sleepTimer);
	sleepTimer = setTimeout(letSleep, awakeFor);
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
	const screen = $('term');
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
	}, { passive: true, capture: true });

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
	}, { passive: false, capture: true });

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
	}, { passive: true, capture: true });
}

// Key bar: act on pointerdown and cancel it, so the phone keyboard and terminal focus stay put.
$('keybar').addEventListener('pointerdown', (e) => {
	const b = e.target.closest('button');
	if (!b || !view) return;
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

$('compose').onsubmit = async (e) => {
	e.preventDefault();
	const now = sendNow;
	sendNow = false;
	if (!view) return;
	const input = $('compose-input');
	const imgs = composeImages.get(view.name) || [];
	stopSpeaking(); // you sent something: what car mode was saying is moot
	const typed = input.value;
	const text = imgs.length ? `${typed.trimEnd()} ${imgs.map((i) => i.path).join(' ')}`.trim() : typed;
	input.value = '';
	composeImages.delete(view.name);
	renderComposeImages();
	if (window.matchMedia('(pointer: coarse)').matches) input.blur(); // close the phone keyboard
	saveDraft();
	growCompose();
	const v = view;
	const sent = v.mode === 'chat' ? showSent(v, text) : null;
	if (sent) $('chat').scrollTop = $('chat').scrollHeight;
	const item = { id: crypto.randomUUID ? crypto.randomUUID() : `${Date.now()}-${Math.random()}`, name: v.name, text, now };
	try {
		if (!await postSend(item)) { queueSend(v, item, sent); return; } // no connection: kept and retried
		if (view.mode === 'chat') { $('chat').scrollTop = $('chat').scrollHeight; pollChat(view, true); }
	} catch (err) {
		unshowSent(v, sent);
		if (imgs.length) composeImages.set(v.name, imgs);
		if (view === v) renderComposeImages();
		input.value = typed;
		saveDraft();
		growCompose();
		toast(err.message);
	}
};

// Messages sent without a connection wait in an outbox in localStorage, so a reload keeps them,
// and go out in order once tether answers again. Each carries an ID the server uses to drop a
// repeat, for when a send arrived but its reply was lost.
const outbox = () => { try { return JSON.parse(localStorage.getItem('tether.outbox')) || []; } catch { return []; } };
const saveOutbox = (q) => localStorage.setItem('tether.outbox', JSON.stringify(q));
const outboxShown = new Map(); // id: its bubble

// true when sent, false when tether couldn't be reached; throws when tether refused it
async function postSend(item) {
	let res;
	try {
		res = await fetch('/api/send', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(item) });
	} catch { connection(false); return false; }
	if (res.status >= 502 && res.status <= 504) { connection(false); return false; } // the proxy is up, tether isn't
	const data = await res.json().catch(() => ({}));
	if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
	connection(true);
	return true;
}

function markWaiting(p) {
	p.wrap.classList.add('queued');
	p.wrap.querySelector('.msg-time').textContent = 'Waiting for connection…';
}

function queueSend(v, item, p) {
	saveOutbox([...outbox(), item]);
	if (p) { markWaiting(p); outboxShown.set(item.id, p); }
	connection(false); // updates the banner's count
}

// this session's waiting messages, shown again after a reload or a fresh chat load
function showOutbox(v) {
	for (const item of outbox()) {
		if (item.name !== v.name || outboxShown.get(item.id)?.wrap.isConnected) continue;
		const p = showSent(v, item.text);
		if (p) { markWaiting(p); outboxShown.set(item.id, p); }
	}
}

let flushing = false;
async function flushOutbox() {
	if (flushing) return;
	flushing = true;
	try {
		for (let item; (item = outbox()[0]);) {
			let ok = true;
			try {
				ok = await postSend(item);
			} catch (err) { // refused, like a session that ended: retrying won't help
				toast(`Not sent: ${err.message}`);
				const p = outboxShown.get(item.id);
				if (p && view) unshowSent(view, p);
				if (!localStorage.getItem(draftKey(item.name))) localStorage.setItem(draftKey(item.name), item.text); // back in its compose box
			}
			if (!ok) break;
			saveOutbox(outbox().filter((i) => i.id !== item.id));
			const p = outboxShown.get(item.id);
			outboxShown.delete(item.id);
			if (p?.wrap.isConnected) {
				p.wrap.classList.remove('queued');
				p.wrap.querySelector('.msg-time').replaceWith(stamp(new Date().toISOString()));
			}
		}
	} finally {
		flushing = false;
	}
	if (view?.mode === 'chat') pollChat(view, true);
}
setInterval(() => { if (outbox().length) flushOutbox(); }, 5000);

// Half-typed messages are kept per session, across switching sessions, modes and reloads.
const draftKey = (name) => `tether.draft.${name}`;
function saveDraft() {
	if (!view) return;
	const t = $('compose-input').value;
	if (t) localStorage.setItem(draftKey(view.name), t);
	else localStorage.removeItem(draftKey(view.name));
}

// Images attached in the compose box, per session, shown as thumbnails until sent; their paths are
// put in front of the message on send. Kept in memory only: a reload drops them.
const composeImages = new Map();
function renderComposeImages() {
	const box = $('compose-images');
	const imgs = (view && composeImages.get(view.name)) || [];
	box.replaceChildren(...imgs.map((img) => {
		const tile = el('div', 'compose-img');
		const pic = document.createElement('img');
		pic.src = img.url;
		pic.alt = '';
		const x = document.createElement('button');
		x.type = 'button';
		x.title = 'Remove';
		x.setAttribute('aria-label', 'Remove');
		x.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg>';
		x.onclick = () => {
			const left = imgs.filter((i) => i !== img);
			if (left.length) composeImages.set(view.name, left); else composeImages.delete(view.name);
			renderComposeImages();
		};
		tile.append(pic, x);
		return tile;
	}));
	box.hidden = !imgs.length;
}

// Attach: each file is saved on the server for this session; an image shows as a thumbnail in the
// compose box, any other file has its path added to the message.
$('compose-attach').onclick = () => $('compose-file').click();
$('compose-attach-btn').onclick = () => $('compose-file').click();
$('compose-file').onchange = async () => {
	const files = [...$('compose-file').files];
	$('compose-file').value = '';
	if (!view || !files.length) return;
	const name = view.name;
	const btns = [$('compose-attach'), $('compose-attach-btn')];
	btns.forEach((b) => { b.disabled = true; });
	toast(files.length === 1 ? 'Uploading…' : `Uploading ${files.length} files…`);
	try {
		for (const f of files) {
			// read once into memory: on iOS the picked file can vanish later, breaking a preview made from it
			const buf = await f.arrayBuffer();
			const q = new URLSearchParams({ name, filename: f.name });
			const res = await fetch(`/api/upload?${q}`, { method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, body: buf });
			const data = await res.json().catch(() => ({}));
			if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
			if (!view || view.name !== name) return;
			const image = /^image\/(png|jpeg|gif|webp)$/.test(f.type);
			if (image) sentImages.set(data.path, URL.createObjectURL(new Blob([buf], { type: f.type }))); // previewed in the sent bubble
			// desktop terminal view has no message box: type the path into the terminal instead
			if (getComputedStyle($('compose')).display === 'none') { send(enc.encode(`${data.path} `)); continue; }
			if (image) {
				composeImages.set(name, [...(composeImages.get(name) || []), { path: data.path, url: sentImages.get(data.path) }]);
				renderComposeImages();
				continue;
			}
			const input = $('compose-input');
			input.value = (input.value && !/\s$/.test(input.value) ? `${input.value} ` : input.value) + `${data.path} `;
			saveDraft();
			growCompose();
		}
		if (view) (getComputedStyle($('compose')).display === 'none' ? view.term : $('compose-input')).focus();
	} catch (err) {
		toast(err.message);
	} finally {
		btns.forEach((b) => { b.disabled = false; });
	}
};

// Jump to latest: shown when scrolled up, with a dot when new messages arrived meanwhile.
$('chat').addEventListener('scroll', () => {
	const box = $('chat');
	const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 4;
	if (view?.chat) view.chat.stuck = atBottom; // scrolled up even a little: new content no longer pulls you down
	if (view && box.scrollTop < 400) loadOlder(view);
	if (atBottom) { $('jump').hidden = true; $('jump').classList.remove('new'); }
	else $('jump').hidden = false;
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
$('menu-btn').onclick = (e) => { e.stopPropagation(); carMenu(); $('menu').hidden = !$('menu').hidden; };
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

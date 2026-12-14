// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/core.js
// Shared state, constants and small helpers used by the other scripts.

'use strict';

const $ = (id) => document.getElementById(id);
const enc = new TextEncoder();

const THEME = {
	background: '#121212',
	foreground: '#e9e9e9',
	cursor: '#5a8ff5',
	cursorAccent: '#121212',
	selectionBackground: 'rgba(44, 107, 237, 0.45)',
	selectionForeground: '#ffffff',
	black: '#1e1e1e', red: '#f25d55', green: '#4cc26e', yellow: '#f0c75e',
	blue: '#5a8ff5', magenta: '#c792ea', cyan: '#56c6d6', white: '#d6d6d6',
	brightBlack: '#767676', brightRed: '#ff8a80', brightGreen: '#7ee29a', brightYellow: '#ffe08a',
	brightBlue: '#8fb3ff', brightMagenta: '#e0b3ff', brightCyan: '#8ee6f2', brightWhite: '#ffffff',
};

const STATE_LABEL = { working: 'working…', waiting: 'waiting for you', idle: 'idle', background: 'background tasks', running: 'running', ended: 'session ended' };
const AVATAR_COLORS = ['#2c6bed', '#c13c56', '#6b4fbb', '#1a8c6d', '#b8650f', '#a33d8f', '#3d7a99', '#5b7b2e', '#9a4a2f', '#3c5bd0'];

const KEYS = {
	esc: '\x1b', tab: '\t', stab: '\x1b[Z', ctrlc: '\x03', enter: '\r',
	1: '1', 2: '2', 3: '3', 4: '4',
};
const ARROWS = { up: 'A', down: 'B', right: 'C', left: 'D' };

let live = [];
let recent = [];
let pollTimer = null;
let view = null; // the open terminal view, see openView()


function el(tag, cls, text) {
	const e = document.createElement(tag);
	if (cls) e.className = cls;
	if (text != null) e.textContent = text;
	return e;
}

// LRM marks keep a path left-to-right wherever it is shown.
function tilde(p) { return `‎${(p || '').replace(/^\/(?:home|Users)\/[^/]+/, '~')}‎`; }

function ago(t) {
	const s = Math.max(0, (Date.now() - new Date(t).getTime()) / 1000);
	if (s < 60) return `${Math.floor(s)}s`;
	if (s < 3600) return `${Math.floor(s / 60)}m`;
	if (s < 86400) return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
	return `${Math.floor(s / 86400)}d ${Math.floor((s % 86400) / 3600)}h`;
}

let toastTimer;
function toast(msg, ms = 4000) {
	const t = $('toast');
	t.textContent = msg;
	t.hidden = false;
	clearTimeout(toastTimer);
	toastTimer = setTimeout(() => { t.hidden = true; }, ms);
}

// A banner while tether can't be reached (no signal, or tether down), cleared by the next answer.
// Back after 3 minutes or more, tether sends an ntfy alert; queued messages go out right away.
let offlineSince = 0;
// Whether you're looking at this page: on screen on a phone, the focused window on a desktop.
const pageFocused = () => document.visibilityState === 'visible' && (matchMedia('(pointer: coarse)').matches || document.hasFocus());

// Tells tether this page stopped looking at a session, so its phone alerts go out again at once.
// keepalive lets it finish as the page is hidden or closed.
function unwatch(name) {
	if (name) fetch('/api/unwatch', { method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ name }) }).catch(() => {});
}
window.addEventListener('blur', () => setTimeout(() => { if (view && !pageFocused()) unwatch(view.name); }, 0)); // hasFocus is settled after the event
window.addEventListener('focus', () => { if (view && view.mode === 'chat') pollChat(view, true); }); // says you're looking again
document.addEventListener('visibilitychange', () => {
	if (!view) return;
	if (document.visibilityState === 'hidden') unwatch(view.name);
	else if (view.mode === 'chat') pollChat(view, true);
});

function connection(ok) {
	$('conn').hidden = ok;
	carConnection(ok); // car mode says when the signal drops
	if (!ok) {
		offlineSince ||= Date.now();
		const n = outbox().length;
		$('conn').textContent = n ? `Reconnecting… ${n} message${n === 1 ? '' : 's'} queued` : 'Reconnecting…';
		return;
	}
	if (!offlineSince) return;
	const away = Math.round((Date.now() - offlineSince) / 1000);
	offlineSince = 0;
	if (away >= 180) api('/api/online', { name: view?.name || '', away, queued: outbox().length }).catch(() => {});
	flushOutbox();
}

async function api(path, body) {
	const opts = body === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) };
	const res = await fetch(path, opts);
	if (res.status === 401) { location.reload(); throw new Error('sign in'); } // signed out: the reload shows the PIN page
	const data = await res.json().catch(() => ({}));
	if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
	return data;
}

function badge(node, state, base = 'state-chip', label = STATE_LABEL[state] || state) {
	if (node.className !== `${base} ${state}`) node.className = `${base} ${state}`;
	if (node.textContent !== label) node.textContent = label;
}

const dirName = (p) => (p || '').split('/').filter(Boolean).pop() || '~';

// The URL of a folder's repo icon, given the version the server reported, or '' for none.
const iconURL = (dir, version) => version ? `/api/icon?${new URLSearchParams({ dir, v: version })}` : '';

// A coloured circle with two letters, like a Signal contact; the colour is stable per key. With
// an icon URL, the repo's icon fills the circle instead.
function avatar(node, key, label, icon) {
	let h = 0;
	for (const ch of key) h = (h * 31 + ch.charCodeAt(0)) >>> 0;
	const bg = icon ? `center / cover no-repeat url("${icon}"), var(--surface-2)` : AVATAR_COLORS[h % AVATAR_COLORS.length];
	if (node.dataset.bg !== bg) { node.style.background = bg; node.dataset.bg = bg; } // unchanged: don't reload the image
	const letters = icon ? '' : label.replace(/[^a-z0-9]/gi, '').slice(0, 2) || '?';
	if (node.firstChild?.nodeType === 3) node.firstChild.textContent = letters;
	else node.prepend(letters);
}

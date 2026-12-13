// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/home.js
// Home screen: live and recent sessions, usage bars, new-session and rename dialogs.

'use strict';

// Cards are built once per session and updated in place on each poll, so they don't flash or replay
// their entrance animation every few seconds.
const cards = new Map(); // session name -> { card, avatar, title, time, sub, badge, unread }

function makeCard(name) {
	const c = { card: el('button', 'row') };
	c.card.type = 'button';
	c.avatar = el('span', 'avatar');
	const main = el('div', 'row-main');
	const top = el('div', 'row-top');
	c.title = el('span', 'row-name');
	c.time = el('span', 'row-time');
	top.append(c.title, c.time);
	const bottom = el('div', 'row-bottom');
	c.sub = el('span', 'row-sub');
	c.badge = el('span');
	c.unread = el('span', 'unread');
	c.unread.title = 'new messages';
	c.avatar.append(c.unread);
	bottom.append(c.sub, c.badge);
	main.append(top, bottom);
	c.card.append(c.avatar, main);
	c.card.dataset.name = name;
	c.card.onclick = () => go(name);
	return c;
}

// Unread: a live card's avatar shows how many replies Claude wrote since you last had that session open.
const seenKey = 'tether.seen';
const seenMap = () => { try { return JSON.parse(localStorage.getItem(seenKey)) || {}; } catch { return {}; } };
function markSeen(name) {
	const m = seenMap();
	m[name] = new Date().toISOString();
	localStorage.setItem(seenKey, JSON.stringify(m));
}

function setText(node, text) {
	if (node.textContent !== text) node.textContent = text;
}

// when the conversation last moved (a message either way), or when the session started if it has none yet
const lastTouch = (s) => Math.max(Date.parse(s.updated) || 0, Date.parse(s.created) || 0);

const unreadCount = (s) => {
	const seen = Date.parse(seenMap()[s.name]) || 0;
	return (s.replies || []).filter((t) => t > seen).length;
};

// Sessions needing an answer come first, then unread replies, then sessions still working (or
// running shells/agents), and idle sessions with nothing new last; newest first within each.
const priority = (s) => s.state === 'waiting' ? 0 : s.state === 'working' || s.state === 'background' ? 2 : unreadCount(s) ? 1 : 3;

const liveOrder = () => [...live].sort((a, b) => priority(a) - priority(b) || lastTouch(b) - lastTouch(a));

function renderLive() {
	const box = $('live');
	const list = liveOrder();
	const names = new Set(list.map((s) => s.name));
	for (const [name, c] of cards) {
		if (!names.has(name)) { c.card.remove(); cards.delete(name); }
	}
	list.forEach((s, i) => {
		let c = cards.get(s.name);
		if (!c) { c = makeCard(s.name); cards.set(s.name, c); }
		const cls = `row ${s.state}`;
		if (c.card.className !== cls) c.card.className = cls;
		badge(c.badge, s.state, 'state-chip', s.background || undefined);
		avatar(c.avatar, s.name, dirName(s.cwd), iconURL(s.cwd, s.icon));
		setText(c.title, s.title || s.prompt || dirName(s.cwd));
		setText(c.time, ago(lastTouch(s)));
		setText(c.sub, tilde(s.cwd));
		const n = unreadCount(s);
		setText(c.unread, n > 99 ? '99+' : String(n));
		c.unread.hidden = n === 0;
		if (box.children[i] !== c.card) box.insertBefore(c.card, box.children[i] || null);
	});
	$('live-count').textContent = live.length;
	$('live-panel').hidden = live.length === 0;
}

// Recent starts folded; a search opens it so the matches show.
let recentOpen = false;
$('recent-toggle').onclick = () => { recentOpen = !recentOpen; renderRecent(); };

function renderRecent() {
	const box = $('recent');
	const q = $('recent-filter').value.trim().toLowerCase();
	const open = recentOpen || q !== '';
	$('recent-toggle').setAttribute('aria-expanded', String(open));
	box.hidden = !open;
	box.replaceChildren();
	const list = recent.filter((t) => !q || `${t.title} ${t.prompt} ${t.cwd}`.toLowerCase().includes(q));
	for (const t of list) {
		const row = el('button', 'row');
		row.type = 'button';
		const av = el('span', 'avatar');
		avatar(av, t.cwd || t.id, dirName(t.cwd), iconURL(t.cwd, t.icon));
		const main = el('div', 'row-main');
		const top = el('div', 'row-top');
		top.append(el('span', 'row-name', t.title || t.prompt), el('span', 'row-time', ago(t.modified)));
		const bottom = el('div', 'row-bottom');
		bottom.append(el('span', 'row-sub', tilde(t.cwd)));
		main.append(top, bottom);
		row.append(av, main);
		row.onclick = () => resume(t.id, row);
		box.append(row);
	}
	$('recent-count').textContent = recent.length;
	$('recent-empty').hidden = !open || recent.length > 0;
}

// Plan usage, top right of the home screen: the 5-hour session window and the weekly one.
function renderLimits(limits) {
	const box = $('limits');
	box.hidden = !limits;
	if (!limits) return;
	box.replaceChildren();
	for (const [key, name] of [['session', 'Session'], ['week', 'Week']]) {
		const l = limits[key];
		if (!l) continue;
		const left = l.reset * 1000 - Date.now();
		const pct = left > 0 ? Math.round(l.pct) : 0; // the window has reset since Claude last reported it
		const row = el('div', `limit${pct >= 90 ? ' hot' : pct >= 70 ? ' warm' : ''}`);
		const bar = el('span', 'limit-bar');
		const fill = el('i');
		fill.style.width = `${Math.min(100, pct)}%`;
		bar.append(fill);
		row.append(el('span', 'limit-name', name), bar, el('span', 'limit-pct', `${pct}%`), el('span', 'limit-reset', left > 0 ? ago(Date.now() - left) : ''));
		row.title = left > 0 ? `${name}: ${pct}% used, resets in ${ago(Date.now() - left)}` : `${name}: reset`;
		box.append(row);
	}
}

// The running version next to the title, and an alert button when GitHub has newer releases.
let updateList = [];
function renderVersion(version, updates) {
	$('version').textContent = version || '';
	updateList = updates || [];
	$('update-btn').hidden = !updateList.length;
}

$('update-btn').onclick = () => {
	const [latest] = updateList;
	if (!latest) return;
	const n = updateList.length;
	$('update-title').textContent = `${latest.tag} is out`;
	$('update-sub').textContent = `You are on ${$('version').textContent}${n > 1 ? `, ${n} versions behind` : ''}.`;
	const notes = $('update-notes');
	notes.replaceChildren();
	for (const r of updateList) { // newest first, each release's notes under its tag
		const body = el('div', 'msg-body');
		renderMarkdown(body, r.body || '_No release notes._');
		notes.append(el('h3', 'update-tag', r.name || r.tag), body);
	}
	$('update-link').href = latest.url;
	$('update-dialog').showModal();
};

function renderStats() {
	const waiting = live.filter((s) => s.state === 'waiting').length;
	const working = live.filter((s) => s.state === 'working').length;
	const stats = $('stats');
	stats.replaceChildren();
	const add = (n, label, cls) => { if (n) stats.append(el('b', cls, String(n)), ` ${label}   `); }; // zeros are left out
	add(live.length, 'live');
	add(working, 'working');
	add(waiting, 'waiting', 'hot');
	if (!view) document.title = waiting ? `(${waiting}) tether` : 'tether'; // a session sets its own title
}

let sessions = { etag: '', data: {} }; // the last session list: an unchanged one isn't sent again

async function refresh() {
	lastRefresh = Date.now();
	let data;
	try {
		const res = await fetch('/api/sessions', sessions.etag ? { headers: { 'If-None-Match': sessions.etag } } : {});
		if (res.status !== 304) {
			if (!res.ok) throw new Error(`HTTP ${res.status}`);
			sessions = { etag: res.headers.get('ETag'), data: await res.json() };
		}
		data = sessions.data;
	} catch { connection(false); return; } // offline for a moment: the next tick retries
	connection(true);
	try {
		live = data.live || [];
		checkAlerts();
		recent = data.recent || [];
		renderStats();
		renderLimits(data.limits);
		renderVersion(data.version, data.updates);
		if (view) updateViewState();
		else { renderLive(); renderRecent(); }
	} catch { /* the next tick retries */ }
}

function startPolling() {
	clearInterval(pollTimer);
	refresh();
	watchEvents();
	// a hidden tab keeps polling while notifications or sounds are on, so it can still alert; with
	// the events socket up, the server says when to fetch and this is only a 15s safety net
	pollTimer = setInterval(() => {
		if (events.ok && Date.now() - lastRefresh < 15000) return;
		if (!document.hidden || notifyOn() || soundOn()) refresh();
	}, view ? 5000 : 3000);
}

// The events socket: the server sends "live" when the session list changed and "chat" when the
// open session did, so the page fetches then instead of on a timer. Reopened for each view.
let lastRefresh = 0;
const events = { ws: null, ok: false, retry: 0, timer: 0 };
function watchEvents() {
	clearTimeout(events.timer);
	if (events.ws) { events.ws.onclose = null; events.ws.close(1000); }
	const name = view ? view.name : '';
	const ws = new WebSocket(`${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/api/events?name=${encodeURIComponent(name)}`);
	events.ws = ws;
	events.ok = false;
	ws.onopen = () => { events.ok = true; events.retry = 0; };
	ws.onmessage = (e) => {
		if (e.data === 'live' && (!document.hidden || notifyOn() || soundOn())) refresh();
		else if (e.data === 'chat' && view && view.name === name && view.mode === 'chat') pollChat(view);
	};
	ws.onclose = () => { // back to plain polling until it reconnects
		if (events.ws !== ws) return;
		events.ws = null;
		events.ok = false;
		events.timer = setTimeout(watchEvents, Math.min(1000 * 2 ** events.retry++, 30000));
	};
}

// New session sheet. Paths are relative to the root (~/dev), which is never typed or shown: recent
// folders and a folder browser, or search over every repo when something is typed. Tapping a row
// selects it; Start launches Claude there. Opening a folder selects it too.
const pick = { root: '', recent: [], repos: [], icons: {}, at: '', entries: [], sel: null };
const baseName = (rel) => rel.split('/').pop() || 'home';
const parentOf = (rel) => rel.split('/').slice(0, -1).join('/');

async function loadDirs() {
	try {
		Object.assign(pick, await api('/api/dirs'));
		renderPick();
	} catch { /* the browser still works */ }
}

async function browse(rel) {
	try {
		const { entries } = await api(`/api/ls?${new URLSearchParams({ dir: rel })}`);
		Object.assign(pick, { at: rel, entries, sel: rel || null });
		renderPick();
		if (rel) $('new-list').querySelector('.pick-crumbs').scrollIntoView({ block: 'start' }); // keep the opened folder in view below the recents
	} catch (e) {
		toast(e.message);
	}
}

// Every word must be in the path, or its letters in order in the folder name ("tht" finds tether);
// name matches rank first, then shorter paths.
function searchRepos(q) {
	const words = q.toLowerCase().split(/\s+/).filter(Boolean);
	const inOrder = (hay, w) => { let i = 0; for (const ch of hay) if (ch === w[i]) i++; return i === w.length; };
	const rank = (rel) => {
		const name = baseName(rel).toLowerCase();
		return words.reduce((n, w) => n + (name.startsWith(w) ? 0 : name.includes(w) ? 1 : rel.toLowerCase().includes(w) ? 2 : 3), 0);
	};
	return pick.repos.filter((rel) => words.every((w) => rel.toLowerCase().includes(w) || inOrder(baseName(rel).toLowerCase(), w)))
		.map((rel) => [rank(rel), rel]).sort((a, b) => a[0] - b[0] || a[1].length - b[1].length).slice(0, 50).map((x) => x[1]);
}

function pickRow(rel, sub, opens) {
	const row = el('div', `pick-row${pick.sel === rel ? ' on' : ''}`);
	const icon = iconURL(`${pick.root}/${rel}`, pick.icons[rel]);
	const ic = el('span', `pick-ic${pick.repos.includes(rel) ? ' repo' : ''}`, icon ? null : pick.repos.includes(rel) ? '⎇' : '▤');
	if (icon) ic.style.background = `center / cover no-repeat url("${icon}")`;
	row.append(ic);
	const nm = el('span', 'pick-nm', baseName(rel));
	if (live.some((s) => s.cwd === `${pick.root}/${rel}`)) nm.append(el('span', 'pick-live', ' ●'));
	const text = el('span', 'pick-text');
	text.append(nm, el('small', null, sub));
	row.append(text);
	row.onclick = () => { pick.sel = rel; renderPick(); };
	if (opens) {
		const open = el('button', 'pick-open', '›');
		open.type = 'button';
		open.setAttribute('aria-label', `Open ${baseName(rel)}`);
		open.onclick = (e) => { e.stopPropagation(); browse(rel); };
		row.append(open);
	}
	return row;
}

function renderPick() {
	const list = $('new-list');
	const q = $('new-search').value.trim();
	const rows = [];
	if (q) {
		const found = searchRepos(q);
		rows.push(el('div', 'pick-sec', found.length ? 'Projects' : 'No matching projects'));
		for (const rel of found) rows.push(pickRow(rel, parentOf(rel)));
	} else {
		if (pick.recent.length) rows.push(el('div', 'pick-sec', 'Recent'));
		for (const rel of pick.recent.slice(0, 3)) rows.push(pickRow(rel, parentOf(rel)));
		rows.push(el('div', 'pick-sec', 'Browse'));
		const crumbs = el('div', 'pick-crumbs');
		const parts = pick.at ? pick.at.split('/') : [];
		[['⌂', ''], ...parts.map((p, i) => [p, parts.slice(0, i + 1).join('/')])].forEach(([label, rel], i) => {
			if (i) crumbs.append(el('span', 'pick-sep', '›'));
			const c = el('button', `pick-crumb${rel === pick.at ? ' on' : ''}`, label);
			c.type = 'button';
			c.onclick = () => browse(rel);
			crumbs.append(c);
		});
		rows.push(crumbs);
		for (const e of pick.entries) {
			const rel = pick.at ? `${pick.at}/${e.name}` : e.name;
			rows.push(pickRow(rel, e.repo ? 'git repo' : `${e.folders} folder${e.folders === 1 ? '' : 's'}`, !e.repo && e.folders > 0)); // a repo is where you start, not a folder to go through
		}
	}
	list.replaceChildren(...rows);
	const start = $('new-start');
	start.disabled = pick.sel === null;
	start.textContent = pick.sel === null ? 'Start' : `Start in ${baseName(pick.sel)}`;
}
$('new-search').oninput = renderPick;

async function resume(id, btn) {
	btn.disabled = true;
	try {
		const { name } = await api('/api/resume', { id });
		go(name);
	} catch (e) {
		toast(e.message);
	} finally {
		btn.disabled = false;
	}
}

$('new-btn').onclick = () => {
	$('new-search').value = '';
	loadDirs();
	browse('');
	$('new-dialog').showModal();
	if (window.matchMedia('(pointer: coarse)').matches) $('new-search').blur(); // no keyboard until you tap search
};

// Rename runs Claude's own /rename, which saves the name in the transcript. While Claude is working the
// server queues it and sends it when the turn ends; the new name shows right away.
$('rename-btn').onclick = () => {
	if (!view) return;
	$('rename-input').value = $('view-name').textContent;
	$('rename-dialog').showModal();
	$('rename-input').select();
};
// Settings: the theme applies at once and is kept on this device.
const THEME_DEFAULT_SYN = ['', '', '#a5d6a7', '#f8a87a', '#82aaff', '#c792ea']; // tether's code colours, at the ansi indexes the tiles show
function renderThemes() {
	const cur = themeId();
	$('theme-grid').replaceChildren(...Object.entries(THEMES).map(([id, t]) => {
		// a tiny chat in the theme: Claude's bubble, yours, and code colours (keyword, string, type, number)
		const ui = t.ui || ['#121212', '#1b1b1b', '#232323', '#2c2c2c', '#303030', '#2c6bed', '#5a8ff5', '#e9e9e9'];
		const ansi = t.ansi || THEME_DEFAULT_SYN;
		const b = el('button', `theme-opt${id === cur ? ' on' : ''}`);
		b.type = 'button';
		b.style.background = ui[0];
		b.style.color = ui[7];
		const chat = el('span', 'theme-chat');
		const bin = el('i', 'in'), bout = el('i', 'out');
		bin.style.background = ui[4];
		bout.style.background = ui[5];
		chat.append(bin, bout);
		const dots = el('span', 'theme-dots');
		for (const c of [ansi[4], ansi[2], ansi[5], ansi[3]]) { const d = el('i'); d.style.background = c; dots.append(d); }
		b.append(chat, dots, el('span', null, t.name));
		b.onclick = () => {
			localStorage.setItem('tether.theme', id);
			applyTheme(id);
			if (view?.term) view.term.options.theme = termTheme();
			renderThemes();
		};
		return b;
	}));
	$('theme-val').textContent = THEMES[cur]?.name || cur;
}
$('settings-btn').onclick = () => { renderThemes(); renderPIN(); renderVoices(); $('settings-dialog').showModal(); };

// PIN lock: off until a PIN is set here; with one set, the current PIN is needed to change it,
// turn it off or sign other devices out. Forgotten: `tether pin --clear` on the machine.
async function renderPIN() {
	let on = false;
	try { ({ on } = await api('/api/pin')); } catch { /* shown as off */ }
	$('pin-val').textContent = on ? 'On' : 'Off';
	$('pin-state').textContent = on ? 'On: every device needs the PIN, then stays signed in for 30 days of use.' : 'Off. Set a PIN to require it on every device.';
	$('pin-current').hidden = !on;
	$('pin-off').hidden = !on;
	$('pin-out').hidden = !on;
	$('pin-save').textContent = on ? 'Change PIN' : 'Set PIN';
	$('pin-current').value = $('pin-new').value = '';
	$('pin-err').textContent = '';
}
async function pinAction(body, done) {
	$('pin-err').textContent = '';
	try {
		await api('/api/pin', { current: $('pin-current').value, ...body });
		toast(done);
		renderPIN();
	} catch (e) {
		$('pin-err').textContent = e.message;
	}
}
$('pin-save').onclick = () => pinAction({ new: $('pin-new').value }, 'PIN saved');
$('pin-off').onclick = () => pinAction({ new: '' }, 'PIN lock off');
$('pin-out').onclick = () => pinAction({ out: true }, 'Other devices signed out');
for (const id of ['pin-current', 'pin-new']) $(id).onkeydown = (e) => { if (e.key === 'Enter') { e.preventDefault(); $('pin-save').click(); } }; // not the sheet's form, which would close it

$('rename-cancel').onclick = () => $('rename-dialog').close();
$('rename-form').onsubmit = async (e) => {
	e.preventDefault();
	const name = $('rename-input').value.replace(/\s+/g, ' ').trim();
	if (!view || !name) return;
	try {
		await api('/api/rename', { name: view.name, title: name });
		$('rename-dialog').close();
		const s = live.find((x) => x.name === view.name);
		if (s) Object.assign(s, { title: name, renaming: view.chat?.state === 'working' });
		updateViewState();
	} catch (err) {
		toast(err.message);
	}
};
$('new-cancel').onclick = () => $('new-dialog').close();
$('new-form').onsubmit = async (e) => {
	e.preventDefault();
	const btn = e.submitter;
	if (btn) btn.disabled = true;
	try {
		const { name } = await api('/api/new', { dir: pick.sel ? `${pick.root}/${pick.sel}` : pick.root });
		$('new-dialog').close();
		go(name);
	} catch (err) {
		toast(err.message);
	} finally {
		if (btn) btn.disabled = false;
	}
};

$('recent-filter').oninput = () => { renderRecent(); $('msg-panel').hidden = true; };

// Enter in the search box: search what you and Claude wrote in the last 30 days of transcripts.
// Tapping a hit resumes its session, or opens it when it's still live.
let searchSeq = 0;
$('recent-filter').onkeydown = async (e) => {
	if (e.key !== 'Enter') return;
	e.preventDefault();
	const q = $('recent-filter').value.trim();
	if (q.length < 2) return;
	const seq = ++searchSeq;
	$('msg-panel').hidden = false;
	$('msg-count').textContent = '';
	$('msg-results').replaceChildren(el('p', 'empty', 'Searching…'));
	let hits;
	try {
		({ hits } = await api(`/api/search?${new URLSearchParams({ q })}`));
	} catch (err) {
		if (seq === searchSeq) $('msg-results').replaceChildren(el('p', 'empty', err.message));
		return;
	}
	if (seq !== searchSeq) return;
	$('msg-count').textContent = hits.length;
	if (!hits.length) { $('msg-results').replaceChildren(el('p', 'empty', 'No messages found in the last 30 days.')); return; }
	$('msg-results').replaceChildren(...hits.map((h) => {
		const row = el('button', 'row');
		row.type = 'button';
		const av = el('span', 'avatar');
		avatar(av, h.cwd || h.id, dirName(h.cwd), iconURL(h.cwd, h.icon));
		const main = el('div', 'row-main');
		const top = el('div', 'row-top');
		top.append(el('span', 'row-name', h.title || tilde(h.cwd)), el('span', 'row-time', ago(h.ts)));
		const bottom = el('div', 'row-bottom');
		bottom.append(el('span', 'row-sub msg-hit', `${h.role === 'user' ? 'You' : 'Claude'}: ${h.snippet}`));
		main.append(top, bottom);
		row.append(av, main);
		row.onclick = () => {
			const s = live.find((x) => x.session_id === h.id);
			if (s) go(s.name);
			else resume(h.id, row);
		};
		return row;
	}));
};

function confirmKill(name) {
	const dlg = $('confirm');
	$('confirm-text').textContent = `This stops Claude in ${name}.`;
	dlg.returnValue = '';
	dlg.onclose = async () => {
		document.activeElement?.blur(); // the dialog hands focus back to the button, which then stays lit
		if (dlg.returnValue !== 'ok') return;
		try {
			await api('/api/kill', { name });
			quietEnd.add(name);
			if (view) go('');
			else refresh();
		} catch (e) {
			toast(e.message);
		}
	};
	dlg.showModal();
}

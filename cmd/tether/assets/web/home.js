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
	c.card.dataset.key = `l:${name}`;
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
		badge(c.badge, s.state, 'state-chip', (s.state === 'background' && s.background) || undefined);
		avatar(c.avatar, s.name, dirName(s.cwd), iconURL(s.cwd, s.icon));
		setText(c.title, s.title || s.prompt || dirName(s.cwd));
		setText(c.time, ago(lastTouch(s)));
		setText(c.sub, s.project || tilde(s.cwd));
		c.sub.title = tilde(s.cwd);
		const n = unreadCount(s);
		setText(c.unread, n > 99 ? '99+' : String(n));
		c.unread.hidden = n === 0;
		if (box.children[i] !== c.card) box.insertBefore(c.card, box.children[i] || null);
	});
	$('live-count').textContent = live.length;
	markHome();
	$('live-panel').hidden = live.length === 0;
}

// Messages a model switch held but couldn't send because their chat ended (or the name went to a
// new chat): kept by tether until copied out and discarded here.
const unsentCards = new Map(); // id -> { card, confirm }
function renderUnsentHome(list) {
	const box = $('unsent-panel');
	const ids = new Set(list.map((r) => r.id));
	for (const [id, c] of unsentCards) {
		if (!ids.has(id)) { c.card.remove(); unsentCards.delete(id); }
	}
	for (const r of list) {
		if (unsentCards.has(r.id)) continue;
		const card = el('div', 'switch-unsent home-unsent');
		card.setAttribute('role', 'region');
		const n = r.texts.length;
		const title = el('p', 'unsent-text', `${n === 1 ? 'A message' : `${n} messages`} for ${r.name} couldn't be sent`);
		title.id = `unsent-${r.id}`;
		card.setAttribute('aria-labelledby', title.id);
		const ul = el('ul', 'unsent-list');
		ul.append(...r.texts.map((t) => el('li', null, t)));
		const copy = el('button', 'btn ghost', 'Copy');
		const discard = el('button', 'btn ghost', 'Discard');
		copy.type = discard.type = 'button';
		const actions = el('div', 'unsent-actions');
		actions.append(discard, copy);
		card.append(title, el('p', 'unsent-why', r.error || ''), ul, actions);
		const c = { card, confirm: false };
		const label = () => { // Discard asks first; Keep backs out
			discard.classList.toggle('danger', c.confirm);
			discard.classList.toggle('ghost', !c.confirm);
			copy.textContent = c.confirm ? 'Keep' : 'Copy';
			title.textContent = c.confirm ? `Discard ${n === 1 ? 'this message' : `these ${n} messages`}? They won't be sent.` : `${n === 1 ? 'A message' : `${n} messages`} for ${r.name} couldn't be sent`;
		};
		copy.onclick = async () => {
			if (c.confirm) { c.confirm = false; label(); copy.focus(); return; }
			try { await copyText(r.texts.join('\n\n')); toast('Copied'); } catch { toast("Couldn't copy. Select the text instead."); }
		};
		discard.onclick = async () => {
			if (!c.confirm) { c.confirm = true; label(); copy.focus(); return; } // the safe choice gets focus
			if (discard.getAttribute('aria-busy')) return;
			discard.setAttribute('aria-busy', 'true');
			try {
				await api('/api/unsent/dismiss', { id: r.id });
				card.remove();
				unsentCards.delete(r.id);
				box.hidden = unsentCards.size === 0;
			} catch (err) {
				toast(err.message);
			} finally {
				discard.removeAttribute('aria-busy');
			}
		};
		unsentCards.set(r.id, c);
		box.append(card);
	}
	box.hidden = unsentCards.size === 0;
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
		row.dataset.key = `r:${t.id}`;
		box.append(row);
	}
	$('recent-count').textContent = recent.length;
	$('recent-empty').hidden = !open || recent.length > 0;
	markHome();
}

// The home screen row picked with the keyboard, kept by key as the lists are redrawn every poll.
let homeSel = '';
const homeRows = () => [...document.querySelectorAll('#live .row, #recent .row, #msg-results .row')].filter((r) => r.offsetParent);
function markHome() {
	for (const r of document.querySelectorAll('#home .row')) r.classList.toggle('on', r.dataset.key === homeSel);
	document.querySelector('#home .row.on')?.scrollIntoView({ block: 'nearest' });
}

// Time left in one rounded unit: 42m, 3h, 2d.
const roughly = (ms) => {
	const m = Math.max(1, Math.round(ms / 6e4)), h = Math.round(m / 60);
	return m < 60 ? `${m}m` : h < 24 ? `${h}h` : `${Math.round(m / 1440)}d`;
};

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
		row.append(el('span', 'limit-name', name), bar, el('span', 'limit-pct', `${pct}%`), el('span', 'limit-reset', left > 0 ? roughly(left) : ''));
		row.title = left > 0 ? `${name}: ${pct}% used, resets in ${ago(Date.now() - left)}` : `${name}: reset`;
		box.append(row);
	}
}

// A warning beside the context bar of a session once 75% of the 5-hour or weekly limit is used. Phones
// have no context bar or hover: there it sits in the header, and a tap says it.
function limitWarn(limits) {
	let top = 0;
	const lines = [];
	for (const [key, name] of [['session', 'Session'], ['week', 'Weekly']]) {
		const l = limits?.[key];
		const left = l ? l.reset * 1000 - Date.now() : 0;
		const pct = left > 0 ? Math.round(l.pct) : 0; // the window has reset since Claude last reported it
		if (pct < 75) continue;
		top = Math.max(top, pct);
		lines.push(`${name} limit: ${pct}% used, resets in ${ago(Date.now() - left)}`);
	}
	for (const e of [$('limit-warn'), $('limit-warn-m')]) {
		e.hidden = !lines.length;
		e.classList.toggle('hot', top >= 90);
		e.dataset.tip = lines.join('\n');
		e.setAttribute('aria-label', lines.join('. '));
	}
}
$('limit-warn-m').onclick = () => toast($('limit-warn-m').dataset.tip);

// A line on the home screen and above the message box once Claude Code's login has 5 days or less
// left. Signing in runs /login in a session that isn't busy: the open one, or from the home screen
// the one used last. Dismissing it lasts until a day less is left.
let loginExpires = 0;
function loginHints() {
	let chat = $('chat-login');
	if (!chat) {
		chat = el('div', 'cache-hint login-hint');
		chat.id = 'chat-login';
		$('compose').before(chat);
	}
	const left = loginExpires - Date.now(), days = Math.floor(left / 864e5);
	const at = `${loginExpires}:${days}`;
	const show = left > 0 && localStorage.getItem('tether.login.hint') !== at;
	const idle = live.filter((s) => s.state === 'idle').sort((a, b) => lastTouch(b) - lastTouch(a))[0];
	for (const [h, name] of [[$('home-login'), idle?.name], [chat, view?.chat?.state === 'idle' ? view.name : '']]) {
		h.hidden = !show || (h === chat && !name);
		const key = `${at}:${name || ''}`;
		if (h.hidden || h.dataset.key === key) continue;
		h.dataset.key = key;
		h.replaceChildren(el('span', 'cache-hint-text', `🔑 Your Claude login expires in ${days > 1 ? `${days} days` : days ? '1 day' : left > 36e5 ? `${Math.floor(left / 36e5)}h` : 'less than an hour'}.`));
		if (name) {
			const b = el('button', 'cache-hint-btn', 'Sign in');
			b.type = 'button';
			b.onclick = async () => {
				b.disabled = true;
				try {
					await api('/api/claude-login', { name });
					if (view?.name === name) pollChat(view, true);
					else go(name);
				} catch (x) { toast(x.message, 8000); }
				b.disabled = false;
			};
			h.append(b);
		}
		const x = el('button', 'cache-hint-x', '✕');
		x.type = 'button';
		x.setAttribute('aria-label', 'Dismiss');
		x.onclick = () => { localStorage.setItem('tether.login.hint', at); loginHints(); };
		h.append(x);
	}
}

// The running version next to the title, and an alert button when GitHub has newer releases.
let updateList = [];
function renderVersion(version, updates) {
	$('version').textContent = version || '';
	updateList = updates || [];
	$('update-btn').hidden = !updateList.length;
}

// What each of the last releases changed, from the version or the alert button; the newest is open.
async function openChangelog() {
	const at = $('version').textContent, n = updateList.length;
	let all;
	try { all = await api('/api/releases'); } catch (x) { toast(x.message); return; }
	if (!all.length) { toast("GitHub hasn't answered yet, so there's no changelog to show"); return; }
	const fresh = new Set(updateList.map((r) => r.tag));
	$('update-title').textContent = n ? `${updateList[0].tag} is out` : "What's new";
	$('update-sub').textContent = n ? `You are on ${at}${n > 1 ? `, ${n} versions behind` : ''}.` : `You are on ${at}, the newest version.`;
	$('update-notes').replaceChildren(...all.map((r, i) => {
		const box = el('details', 'rel'), head = el('summary'), body = el('div', 'msg-body');
		box.open = !i;
		head.append(el('span', 'rel-tag', r.name || r.tag));
		if (fresh.has(r.tag)) head.append(el('span', 'rel-chip new', 'New'));
		else if (r.tag === at) head.append(el('span', 'rel-chip', 'Installed'));
		head.append(el('span', 'rel-date', new Date(r.date).toLocaleDateString([], { month: 'short', day: 'numeric', year: 'numeric' })));
		renderMarkdown(body, r.body.split(/\n+Requires /)[0] || '_No release notes._'); // the rest is how to install it, the same each time
		box.append(head, body);
		return box;
	}));
	$('update-now').hidden = !n;
	$('update-dialog').showModal();
	$('update-notes').scrollTop = 0;
}
$('version').onclick = $('update-btn').onclick = openChangelog;

// The server gets the release, checks it and starts again with it; the sessions keep running.
$('update-now').onclick = async () => {
	const b = $('update-now'), from = $('version').textContent;
	b.disabled = true;
	b.textContent = 'Updating…';
	try {
		const { tag } = await api('/api/update', {}, 300000);
		for (let n = 0; n < 60 && sessions.data.version !== tag; n++) {
			await new Promise((done) => setTimeout(done, 1000));
			await refresh(true);
		}
		if (sessions.data.version === from) throw new Error("It didn't restart by itself: restart tether on the computer");
		$('update-dialog').close();
		toast(`Updated to ${tag}`);
		if (updated) location.reload();
	} catch (x) { toast(x.message, 8000); }
	b.disabled = false;
	b.textContent = 'Update';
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
let refreshing = null; // the request for it, while there is one

async function refresh(now) {
	if (refreshing) {
		if (!now) return;
		refreshing.abort();
	}
	lastRefresh = Date.now();
	const ctl = refreshing = new AbortController();
	let r;
	try {
		r = await ask('/api/sessions', { etag: sessions.etag, ctl, slow: true });
		if (r.status !== 304 && !r.ok) throw new Error(`HTTP ${r.status}`);
	} catch { // offline for a moment: the next tick retries
		if (refreshing === ctl) { refreshing = null; connection(false); }
		return;
	}
	if (refreshing !== ctl) return;
	refreshing = null;
	connection(true);
	if (r.status !== 304) {
		sessions = { etag: r.etag, data: r.data };
		writeSaved('sessions', sessions);
	}
	showSessions(true);
	newBuild(sessions.data.build);
}

function showSessions(current) {
	const data = sessions.data;
	try {
		live = data.live || [];
		if (current) checkAlerts();
		recent = data.recent || [];
		renderStats();
		renderLimits(data.limits);
		limitWarn(data.limits);
		loginExpires = data.loginExpires || 0;
		loginHints();
		renderVersion(data.version, data.updates);
		renderUnsentHome(data.unsent || []);
		if (view) updateViewState();
		else { renderLive(); renderRecent(); }
	} catch { /* the next tick retries */ }
}

// The list as this device last had it, until the server answers.
async function savedSessions() {
	const kept = await readSaved('sessions');
	if (!kept || sessions.etag) return;
	sessions = kept;
	showSessions(false);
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
const events = { ws: null, ok: false, retry: 0, timer: 0, heard: 0 }; // heard: when the server last said anything
function watchEvents() {
	clearTimeout(events.timer);
	if (events.ws) { events.ws.onclose = null; events.ws.close(1000); events.ws = null; }
	events.ok = false;
	if (view?.ws?.readyState === WebSocket.CONNECTING) { events.timer = setTimeout(watchEvents, 1000); return; } // the terminal goes first, see openWithin
	const name = view ? view.name : '';
	const ws = new WebSocket(`${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/api/events?name=${encodeURIComponent(name)}`);
	events.ws = ws;
	events.heard = Date.now();
	openWithin(ws, 8000);
	ws.onopen = () => { events.ok = true; events.retry = 0; events.heard = Date.now(); };
	ws.onmessage = (e) => {
		events.heard = Date.now();
		if (e.data === 'live' && (!document.hidden || notifyOn() || soundOn())) refresh();
		else if (e.data === 'chat' && view && view.name === name && view.mode === 'chat') pollChat(view);
		else if (e.data === 'chat' && view && view.name === name && view.mode === 'files') filesNudge();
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
const pick = { root: '', recent: [], repos: [], icons: {}, at: '', entries: [], sel: null, rows: [], opens: new Set(), recentN: 0, idx: -1 };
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

// Every word must be in the path, or its letters in order in the folder name ("ttr" finds tether);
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

// entry is the folder as /api/ls lists it, for a row in the browser: pick.repos and pick.icons
// leave out repos too deep for the search.
function pickRow(rel, sub, opens, entry) {
	pick.rows.push(rel);
	if (opens) pick.opens.add(rel);
	const row = el('div', `pick-row${pick.sel === rel ? ' on' : ''}`);
	const icon = iconURL(`${pick.root}/${rel}`, entry?.icon || pick.icons[rel]);
	const repo = entry?.repo || pick.repos.includes(rel);
	const ic = el('span', `pick-ic${repo ? ' repo' : ''}`, icon ? null : repo ? '⎇' : '▤');
	if (icon) ic.style.background = `center / cover no-repeat url("${icon}")`;
	row.append(ic);
	const nm = el('span', 'pick-nm', baseName(rel));
	if (live.some((s) => s.cwd === `${pick.root}/${rel}`)) nm.append(el('span', 'pick-live', ' ●'));
	const text = el('span', 'pick-text');
	text.append(nm);
	if (sub) text.append(el('small', null, sub));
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
	Object.assign(pick, { rows: [], opens: new Set(), recentN: q ? 0 : Math.min(pick.recent.length, 3) });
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
			rows.push(pickRow(rel, e.repo ? 'git repo' : e.folders ? `${e.folders} folder${e.folders === 1 ? '' : 's'}` : '', !e.repo && e.folders > 0, e)); // a repo is where you start, not a folder to go through
		}
	}
	list.replaceChildren(...rows);
	list.querySelector('.pick-row.on')?.scrollIntoView({ block: 'nearest' });
	const start = $('new-start');
	start.disabled = pick.sel === null;
	start.textContent = pick.sel === null ? 'Start' : `Start in ${baseName(pick.sel)}`;
}
$('new-search').oninput = () => { pick.sel = null; renderPick(); }; // a new search drops the old highlight, so Enter can't start somewhere off the list

// Keys in the search box: Up/Down or Tab move the highlight, and with nothing typed Right opens the
// highlighted folder while Left or Backspace go up one. Enter is the form's Start.
$('new-search').onkeydown = async (e) => {
	if (e.isComposing) return;
	const typed = $('new-search').value !== '';
	const step = e.key === 'ArrowDown' || (e.key === 'Tab' && !e.shiftKey) ? 1 : e.key === 'ArrowUp' || (e.key === 'Tab' && e.shiftKey) ? -1 : 0;
	if (step && pick.rows.length) {
		e.preventDefault();
		let i = pick.rows[pick.idx] === pick.sel ? pick.idx : pick.rows.indexOf(pick.sel); // a recent folder can be listed twice
		if (i < 0) i = step > 0 ? (pick.sel === pick.at ? pick.recentN : 0) - 1 : pick.rows.length; // an opened folder goes on to its first entry
		if (step > 0 && i >= pick.rows.length - 1) { $('new-opts').querySelector('summary').focus(); return; } // past the last folder: on to the model and effort
		pick.idx = Math.min(Math.max(i + step, 0), pick.rows.length - 1);
		pick.sel = pick.rows[pick.idx];
		renderPick();
	} else if (!typed && e.key === 'ArrowRight' && pick.opens.has(pick.sel)) {
		e.preventDefault();
		browse(pick.sel);
	} else if (!typed && (e.key === 'ArrowLeft' || e.key === 'Backspace') && pick.at) {
		e.preventDefault();
		const from = pick.at;
		await browse(parentOf(from));
		pick.sel = from; // keep the folder you came out of highlighted
		renderPick();
	}
};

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

// New-session model, effort and ultracode. The last choice is remembered but the disclosure starts
// collapsed. With no running session to dry-run against, this is the one place the effort levels
// come from the client's own list (levelsFor in model-core.js); the server re-checks on submit.
const NEW_KEY = 'tether.new.choice';
let newSel = { model: '', effort: '', ultracode: false };
try { newSel = newChoice(JSON.parse(localStorage.getItem(NEW_KEY))); } catch { /* none saved */ }

function newSeg(host, items, current, pick) {
	const had = host.contains(document.activeElement); // picked from the keyboard: the focus stays in the row
	host.replaceChildren();
	for (const [value, label] of items) {
		const b = document.createElement('button');
		b.type = 'button';
		b.className = 'seg-opt';
		b.setAttribute('role', 'radio');
		b.setAttribute('aria-checked', String(value === current));
		b.tabIndex = value === current ? 0 : -1; // Tab stops once per row, on its choice
		b.textContent = label;
		b.onclick = () => pick(value);
		host.append(b);
	}
	if (!host.querySelector('[tabindex="0"]')) host.firstChild.tabIndex = 0;
	if (had) host.querySelector('[tabindex="0"]').focus();
}

function renderNewOpts() {
	newSel = newChoice(newSel);
	const levels = newSel.model ? levelsFor(newSel.model) : EFFORTS;
	newSeg($('new-models'), [['', 'Default'], ...MODEL_ALIASES.map((m) => [m, m[0].toUpperCase() + m.slice(1)])], newSel.model, (m) => { newSel.model = m; renderNewOpts(); });
	$('new-effort-row').hidden = !levels.length;
	newSeg($('new-efforts'), [['', 'Default'], ...levels.map((l) => [l, l])], newSel.ultracode ? '' : newSel.effort, (e) => { newSel.effort = e; newSel.ultracode = false; renderNewOpts(); });
	$('new-efforts').classList.toggle('dim', newSel.ultracode);
	const can = levels.includes('xhigh');
	const u = $('new-ultra');
	u.setAttribute('aria-checked', String(newSel.ultracode));
	u.setAttribute('aria-disabled', String(!can));
	$('new-ultra-why').hidden = can;
	// with Model on Default, tether can't tell which levels the default model takes
	const hint = $('new-default-hint');
	hint.textContent = 'Applies if your default model supports it.';
	hint.hidden = !!newSel.model || !(newSel.effort || newSel.ultracode);
}

$('new-ultra').onclick = () => {
	if ($('new-ultra').getAttribute('aria-disabled') === 'true') return;
	newSel.ultracode = !newSel.ultracode;
	renderNewOpts();
};

// Keys in the options, which go on from the folder list: Up and Down move between the disclosure and
// its rows (Up from the top back to the search box), Left and Right pick within a row (Right and Left
// open and close the disclosure), Tab and Space work as usual, and Enter is the form's Start, as it
// is in the search box.
$('new-opts').addEventListener('keydown', (e) => {
	if (e.isComposing || e.altKey || e.ctrlKey || e.metaKey) return;
	const opts = $('new-opts'), summary = opts.querySelector('summary');
	const rows = () => [summary, ...(opts.open ? [$('new-models'), ...($('new-effort-row').hidden ? [] : [$('new-efforts')]), $('new-ultra')] : [])];
	const focusRow = (r) => (r.classList.contains('seg') ? r.querySelector('[tabindex="0"]') : r).focus();
	const at = rows().findIndex((r) => r.contains(document.activeElement));
	if (at < 0) return;
	const row = rows()[at];
	if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
		e.preventDefault();
		if (e.key === 'ArrowUp' && !at) { $('new-search').focus(); return; } // back to the folders
		if (!opts.open) opts.open = true; // Down on the closed disclosure opens it
		focusRow(rows()[Math.min(Math.max(at + (e.key === 'ArrowDown' ? 1 : -1), 0), rows().length - 1)]);
	} else if (row === summary && (e.key === 'ArrowRight' || e.key === 'ArrowLeft')) {
		e.preventDefault();
		opts.open = e.key === 'ArrowRight';
	} else if (row.classList.contains('seg') && ['ArrowRight', 'ArrowLeft', 'Home', 'End'].includes(e.key)) {
		e.preventDefault();
		const btns = [...row.children], i = btns.indexOf(document.activeElement);
		const next = e.key === 'Home' ? btns[0] : e.key === 'End' ? btns[btns.length - 1] : btns[(i + (e.key === 'ArrowRight' ? 1 : -1) + btns.length) % btns.length];
		next.focus();
		next.click(); // the row is drawn again with the focus on the new choice (see newSeg)
	} else if (e.key === 'Enter' && row !== summary) { // the summary's Enter opens and closes it
		e.preventDefault();
		$('new-start').click(); // does nothing until a folder is picked
	}
});

$('new-btn').onclick = () => {
	renderNewOpts();
	$('new-search').value = '';
	loadDirs();
	browse('');
	$('new-dialog').showModal();
	if (window.matchMedia('(pointer: coarse)').matches) $('new-search').blur(); // no keyboard until you tap search
};

// Rename runs Claude's own /rename, which saves the name in the transcript. While Claude is working the
// server queues it and sends it when the turn ends; the new name shows right away.
$('view-name').onclick = () => {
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
		const ui = t.ui || TETHER_UI;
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
	const grid = $('theme-grid'), on = grid.querySelector('.on'); // on phones the row scrolls sideways; only that row moves
	if (on) grid.scrollLeft += on.getBoundingClientRect().left - grid.getBoundingClientRect().left - (grid.clientWidth - on.offsetWidth) / 2;
}
$('session-themes-on').checked = sessionThemesOn();
$('session-themes-on').onchange = (e) => { localStorage.setItem('tether.themePerSession', e.target.checked ? '1' : '0'); applyTheme(themeId()); }; // the app icon goes by it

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
		const choice = newChoice(newSel);
		try { localStorage.setItem(NEW_KEY, JSON.stringify(choice)); } catch { /* private mode */ }
		const { name } = await api('/api/new', { dir: pick.sel ? `${pick.root}/${pick.sel}` : pick.root, ...choice });
		startedShared(name);
		$('new-dialog').close();
		go(name);
	} catch (err) {
		toast(err.message);
	} finally {
		if (btn) btn.disabled = false;
	}
};

$('recent-filter').oninput = () => { homeSel = ''; renderRecent(); $('msg-panel').hidden = true; };

// Enter in the search box: search what you and Claude wrote in the last 30 days of transcripts.
// Tapping a hit resumes its session, or opens it when it's still live.
let searchSeq = 0;
$('recent-filter').onkeydown = async (e) => {
	if (e.key !== 'Enter' || document.querySelector('#home .row.on')) return; // a picked row: Enter opens it instead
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
	homeSel = '';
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
		row.dataset.key = `m:${h.id}:${h.ts}`;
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

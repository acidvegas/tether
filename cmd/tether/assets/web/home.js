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

function renderLive() {
	const box = $('live');
	const list = [...live].sort((a, b) => lastTouch(b) - lastTouch(a));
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
		avatar(c.avatar, s.name, dirName(s.cwd));
		setText(c.title, s.title || s.prompt || dirName(s.cwd));
		setText(c.time, ago(lastTouch(s)));
		setText(c.sub, tilde(s.cwd));
		const seen = Date.parse(seenMap()[s.name]) || 0;
		const n = (s.replies || []).filter((t) => t > seen).length;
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
		avatar(av, t.cwd || t.id, dirName(t.cwd));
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

async function refresh() {
	try {
		const data = await api('/api/sessions');
		live = data.live || [];
		checkAlerts();
		recent = data.recent || [];
		renderStats();
		renderLimits(data.limits);
		if (view) updateViewState();
		else { renderLive(); renderRecent(); }
	} catch { /* offline for a moment: the next tick retries */ }
}

function startPolling() {
	clearInterval(pollTimer);
	refresh();
	// a hidden tab keeps polling while notifications or sounds are on, so it can still alert
	pollTimer = setInterval(() => { if (!document.hidden || notifyOn() || soundOn()) refresh(); }, view ? 5000 : 3000);
}

async function loadDirs() {
	try {
		const { root, dirs } = await api('/api/dirs');
		$('new-sub').textContent = `Starts Claude in a folder under ${tilde(root)}.`;
		$('new-dir').placeholder = `${tilde(root)}/…`;
		$('dirs').replaceChildren(...dirs.map((d) => { const o = el('option'); o.value = d; return o; }));
	} catch { /* suggestions only */ }
}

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

$('new-btn').onclick = () => { loadDirs(); $('new-dialog').showModal(); };

// Rename runs Claude's own /rename, which saves the name in the transcript. While Claude is working the
// server queues it and sends it when the turn ends; the new name shows right away.
$('rename-btn').onclick = () => {
	if (!view) return;
	$('rename-input').value = $('view-name').textContent;
	$('rename-dialog').showModal();
	$('rename-input').select();
};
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
		const { name } = await api('/api/new', { dir: $('new-dir').value.trim().replace(/^~(?=\/|$)/, homeDir()) });
		$('new-dir').value = '';
		$('new-dialog').close();
		go(name);
	} catch (err) {
		toast(err.message);
	} finally {
		if (btn) btn.disabled = false;
	}
};

$('recent-filter').oninput = renderRecent;

// the home directory, learnt from the paths the server returns (used to expand "~/" typed in the dialog)
function homeDir() {
	const p = [...live.map((s) => s.cwd), ...recent.map((t) => t.cwd)].find((x) => /^\/(?:home|Users)\/[^/]+/.test(x || ''));
	return p ? p.match(/^\/(?:home|Users)\/[^/]+/)[0] : '~';
}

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

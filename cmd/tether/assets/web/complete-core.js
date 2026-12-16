// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/complete-core.js
// Slash command autocomplete's pure helpers: when the list opens, how commands rank and the recent
// list. No DOM here, so node can test it (tests/js/complete-core.test.js).

'use strict';

const RANK_MAX = 50;
const RECENT_MAX = 20;

// The typed word after the slash while the message is a lone "/word", else null (list closed).
function slashQuery(text) {
	if (typeof text !== 'string') return null;
	const m = /^\/(\S*)$/.exec(text);
	return m ? m[1] : null;
}

// Each list of commands is prepared once (lowercase name, the part after a plugin's colon,
// description words) and sorted by name, so ranking on every keystroke is a cheap walk.
const prepared = new WeakMap();
function prepare(cmds) {
	let p = prepared.get(cmds);
	if (p) return p;
	p = [];
	for (const c of cmds) {
		if (!c || typeof c.name !== 'string') continue;
		const n = c.name.replace(/^\//, '').toLowerCase();
		const colon = n.indexOf(':');
		p.push({ c, n, tail: colon >= 0 ? n.slice(colon + 1) : '', words: String(c.desc || '').toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean) });
	}
	p.sort((a, b) => (a.n < b.n ? -1 : a.n > b.n ? 1 : 0));
	prepared.set(cmds, p);
	return p;
}

// rankCommands returns up to 50 commands matching the query (with or without its slash): recently
// used ones whose name has it first, most recent first; then names starting with it, then plugin names
// whose part after the colon starts with it, then names containing it, then descriptions with a word
// starting with it. Alphabetical within each group. An empty query lists recent commands, then all of them.
// limit (50 by default) caps the result.
function rankCommands(query, cmds, recent, limit = RANK_MAX) {
	if (!Array.isArray(cmds)) return [];
	const q = String(query || '').replace(/^\//, '').toLowerCase();
	const recentAt = new Map();
	(Array.isArray(recent) ? recent : []).forEach((name, i) => { if (!recentAt.has(name)) recentAt.set(name, i); });
	const tiers = [[], [], [], [], []];
	for (const e of prepare(cmds)) {
		let t;
		if (recentAt.has(e.c.name) && e.n.includes(q)) t = 0; // by name: a word in its description isn't what you typed
		else if (!q || e.n.startsWith(q)) t = 1;
		else if (e.tail.startsWith(q)) t = 2;
		else if (e.n.includes(q)) t = 3;
		else if (e.words.some((w) => w.startsWith(q))) t = 4;
		else continue;
		tiers[t].push(e.c);
	}
	tiers[0].sort((a, b) => recentAt.get(a.name) - recentAt.get(b.name));
	return [].concat(...tiers).slice(0, limit);
}

// The recent list after using a command: it goes first, without repeats, keeping the last 20.
function pushRecent(recent, name) {
	const list = Array.isArray(recent) ? recent.filter((n) => typeof n === 'string' && n !== name) : [];
	return [name, ...list].slice(0, RECENT_MAX);
}

if (typeof module === 'object') module.exports = { rankCommands, slashQuery, pushRecent };

// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/turn-core.js
// Pure helpers for the card that lists the files a turn changed. A classic script in the browser, a
// module under node --test.

'use strict';

const TURN_EDIT_TOOLS = ['Edit', 'Write', 'MultiEdit', 'NotebookEdit'];
const TURN_MAX = 6; // rows the card shows before "and N more"

const isEdit = (e) => e?.k === 'tool' && TURN_EDIT_TOOLS.includes(e.name) && !!e.file;

// What the turn's events after the last user message changed: the file of each edit, once, in the order first seen.
function turnEdits(events) {
	let from = 0;
	events.forEach((e, i) => { if (e?.k === 'user') from = i + 1; });
	return [...new Set(events.slice(from).filter(isEdit).map((e) => e.file))];
}

// Names the turn, so a card is drawn once however often the chat is redrawn: its first edit's tool call, which is unique to it.
function turnKey(events) {
	let from = 0;
	events.forEach((e, i) => { if (e?.k === 'user') from = i + 1; });
	return events.slice(from).find(isEdit)?.id || '';
}

// A path as the file browser writes it: no "./", no leading or doubled slashes, no backslashes.
const normPath = (p) => String(p ?? '').replace(/\\/g, '/').split('/').filter((s) => s && s !== '.').join('/');

// One row per file, with its counts when the changes list (null: the folder isn't a repo) has it. A rename matches by its old path too.
function editRows(files, changes) {
	const list = (changes || []).map((c) => ({ c, path: normPath(c.path), old: c.old ? normPath(c.old) : '' }));
	return files.map((file) => {
		const path = normPath(file);
		const hit = list.find((x) => x.path === path) || list.find((x) => x.old === path); // both are from the repo's root (linkFiles), so no guessing
		const kind = hit?.c.kind === 'A' ? 'new' : hit?.c.kind === 'D' ? 'deleted' : ''; // git's numstat has no lines for an untracked file, so counts would read +0 −0
		return { path: file, add: hit?.c.add || 0, del: hit?.c.del || 0, known: !!hit, kind };
	});
}

// The card comes when the turn is over: waiting can be a permission prompt in the middle of one.
const turnDone = (state) => state === 'idle';

function visibleRows(rows) {
	return { shown: rows.slice(0, TURN_MAX), more: Math.max(0, rows.length - TURN_MAX) };
}

if (typeof module === 'object') module.exports = { TURN_EDIT_TOOLS, TURN_MAX, turnEdits, turnKey, editRows, visibleRows, normPath, turnDone };

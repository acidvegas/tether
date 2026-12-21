// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/share-core.js
// Sharing into a session and the home screen shortcuts: what a share becomes as a message, and where
// #/new and #/needs lead. No DOM here, so node can test it (tests/js/share-core.test.js).

'use strict';

const SHARE_MAX = 8000;

// Text without what can't be seen in the message box: control characters but tab and newline, and
// invisible or direction-changing ones, which could hide instructions from you that Claude would
// read. Emoji and some scripts need the two joiners.
const visible = (s) => s.replace(/\r\n?/g, '\n').replace(/(?![\t\n\u200c\u200d])[\p{Cc}\p{Cf}]/gu, '');

// The title, text and link another app shared, as one message: each on its own line, the link only
// when the text doesn't already have it.
function shareJoin({ title, text, url } = {}) {
	const [t, body, u] = [title, text, url].map((x) => (typeof x === 'string' ? visible(x).trim() : ''));
	return [t, body, u && !body.includes(u) ? u : ''].filter(Boolean).join('\n').trim();
}

// Text capped at SHARE_MAX characters, with an ellipsis when it's cut. Never cuts an emoji in half.
function shareCap(s) {
	if (s.length <= SHARE_MAX) return s;
	let cut = s.slice(0, SHARE_MAX);
	if (/[\ud800-\udbff]$/.test(cut)) cut = cut.slice(0, -1);
	return `${cut}…`;
}

// That message, capped: a share can be a whole page.
function shareText(parts) {
	return shareCap(shareJoin(parts));
}

// Whether shareText had to cut it.
const shareCut = (parts) => shareJoin(parts).length > SHARE_MAX;

// What a shortcut address does: #/needs opens the session waiting longest in the home list's order, or
// goes home when none is; #/new opens the new-session sheet unless it's open already. Any other
// address is none of its business.
function routeFor(hash, waiting, sheetOpen) {
	if (hash === '#/needs') return waiting ? { go: 'session', name: waiting } : { go: 'home' };
	if (hash === '#/new') return sheetOpen ? { go: 'none' } : { go: 'new' };
	return { go: 'none' };
}

// A message box's text with something put in: instead of what's there, or in front of it with one
// blank line between, however the text put in ends.
function mergeDraft(old, text, mode) {
	if (!text) return old;
	return mode === 'prepend' && old ? `${text.replace(/\n+$/, '')}\n\n${old}` : text;
}

// A line of code from a diff, quoted to ask about: `path:line`, then the code as a one-line code span,
// then a blank line for the question. A deleted line has no number (null). Backticks in the code get a
// longer fence, padded when the code starts or ends with one. The code and the file's name are
// untrusted: only ever text, nothing invisible in them, and the code capped like a share (a minified
// line can be a whole file).
function lineQuote(path, line, text) {
	const flat = (s) => visible(String(s ?? '')).replace(/\n/g, ' ');
	const where = `\`${flat(path)}${line == null ? '' : `:${line}`}\``;
	const code = shareCap(flat(text).trim());
	if (!code.trim()) return `${where}\n\n`;
	const runs = code.match(/`+/g) || [];
	const fence = '`'.repeat(runs.length ? Math.max(1, ...runs.map((r) => r.length)) + 1 : 1);
	const pad = runs.length && (code.startsWith('`') || code.endsWith('`')) ? ' ' : '';
	return `${where}\n${fence}${pad}${code}${pad}${fence}\n\n`;
}

if (typeof module === 'object') module.exports = { shareText, shareCut, routeFor, mergeDraft, lineQuote, SHARE_MAX };

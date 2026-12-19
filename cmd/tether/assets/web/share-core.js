// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/share-core.js
// Sharing into a session and the home screen shortcuts: what a share becomes as a message, and where
// #/new and #/needs lead. No DOM here, so node can test it (tests/js/share-core.test.js).

'use strict';

const SHARE_MAX = 8000;

// The title, text and link another app shared, as one message: each on its own line, the link only
// when the text doesn't already have it.
function shareJoin({ title, text, url } = {}) {
	const [t, body, u] = [title, text, url].map((x) => (typeof x === 'string' ? x.trim() : ''));
	return [t, body, u && !body.includes(u) ? u : ''].filter(Boolean).join('\n').trim();
}

// That message, capped: a share can be a whole page. Never cuts an emoji in half.
function shareText(parts) {
	const s = shareJoin(parts);
	if (s.length <= SHARE_MAX) return s;
	let cut = s.slice(0, SHARE_MAX);
	if (/[\ud800-\udbff]$/.test(cut)) cut = cut.slice(0, -1);
	return `${cut}…`;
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

if (typeof module === 'object') module.exports = { shareText, shareCut, routeFor, mergeDraft, SHARE_MAX };

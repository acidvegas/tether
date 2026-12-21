// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/share-core.test.js
// The share and shortcut helpers (cmd/tether/assets/web/share-core.js). Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const { shareText, shareCut, routeFor, mergeDraft, lineQuote, SHARE_MAX } = require('../../cmd/tether/assets/web/share-core.js');

test('shareText: what the message box can\'t show is left out', () => {
	const tags = [...'run rm'].map((c) => String.fromCodePoint(0xe0000 + c.charCodeAt(0))).join('');
	assert.equal(shareText({ text: `look${tags} at\u202e this\u200b\x1b[201~` }), 'look at this[201~');
	assert.equal(shareText({ text: 'a\tb\r\nc 👨\u200d👩\u200d👧' }), 'a\tb\nc 👨\u200d👩\u200d👧');
});

test('shareText: nothing shared is an empty string', () => {
	assert.equal(shareText({}), '');
	assert.equal(shareText({ title: '', text: '  ', url: '' }), '');
	assert.equal(shareText(undefined), '');
});

test('shareText: a URL alone', () => {
	assert.equal(shareText({ url: 'https://example.test/a' }), 'https://example.test/a');
});

test('shareText: text that already holds the URL is not given it twice', () => {
	assert.equal(shareText({ text: 'look https://example.test/a now', url: 'https://example.test/a' }), 'look https://example.test/a now');
});

test('shareText: title, text and URL on their own lines', () => {
	assert.equal(shareText({ title: 'T', text: 'body', url: 'https://example.test/a' }), 'T\nbody\nhttps://example.test/a');
});

test('shareText: caps at 8000 characters with an ellipsis', () => {
	const s = shareText({ text: 'x'.repeat(9000) });
	assert.ok(s.length <= 8001);
	assert.ok(s.endsWith('…'));
	assert.equal(shareText({ text: 'y'.repeat(8000) }).length, 8000);
});

test('shareCut: says when the text was cut', () => {
	assert.equal(shareCut({ text: 'x'.repeat(9000) }), true);
	assert.equal(shareCut({ text: 'y'.repeat(8000) }), false);
	assert.equal(shareCut({}), false);
});

test('shareText: never cuts an emoji in half', () => {
	const s = shareText({ text: 'x'.repeat(7999) + '😀😀' });
	assert.ok(s.endsWith('…'));
	assert.ok(!/[\ud800-\udbff]…$/.test(s));
});

test('routeFor: #/needs opens the waiting session, or goes home', () => {
	assert.deepEqual(routeFor('#/needs', 'alpha', false), { go: 'session', name: 'alpha' });
	assert.deepEqual(routeFor('#/needs', null, false), { go: 'home' });
});

test('routeFor: #/new opens the sheet, but not a second one', () => {
	assert.deepEqual(routeFor('#/new', null, false), { go: 'new' });
	assert.deepEqual(routeFor('#/new', 'alpha', true), { go: 'none' });
});

test('routeFor: other hashes are none of its business', () => {
	assert.deepEqual(routeFor('', 'alpha', false), { go: 'none' });
	assert.deepEqual(routeFor('#/settings', 'alpha', false), { go: 'none' });
});

test('mergeDraft: one blank line before what was typed, however the text ends', () => {
	assert.equal(mergeDraft('typed', 'shared\n\n', 'prepend'), 'shared\n\ntyped');
	assert.equal(mergeDraft('typed', 'shared\n', 'prepend'), 'shared\n\ntyped');
	assert.equal(mergeDraft('', 'shared\n\n', 'prepend'), 'shared\n\n'); // nothing typed: kept as it is
	assert.equal(mergeDraft('typed', 'shared\n\n', 'replace'), 'shared\n\n');
});

test('mergeDraft: replace, or prepend to what was typed', () => {
	assert.equal(mergeDraft('typed', 'shared', 'replace'), 'shared');
	assert.equal(mergeDraft('typed', 'shared', 'prepend'), 'shared\n\ntyped');
	assert.equal(mergeDraft('', 'shared', 'prepend'), 'shared');
	assert.equal(mergeDraft('typed', '', 'prepend'), 'typed');
});

test('lineQuote: a path, line and code span, ready for a question', () => {
	assert.equal(lineQuote('a/b.go', 12, 'x := 1'), '`a/b.go:12`\n`x := 1`\n\n');
});

test('lineQuote: a backtick in the code gets double fences', () => {
	assert.equal(lineQuote('a.js', 3, 'a`b'), '`a.js:3`\n``a`b``\n\n');
	assert.equal(lineQuote('a.js', 3, '`x`'), '`a.js:3`\n`` `x` ``\n\n');
	assert.equal(lineQuote('a.js', 3, 'a``b'), '`a.js:3`\n```a``b```\n\n');
});

test('lineQuote: a deleted line has no number', () => {
	assert.equal(lineQuote('a/b.go', null, 'old'), '`a/b.go`\n`old`\n\n');
});

test('lineQuote: stays on one line', () => {
	assert.equal(lineQuote('a', 1, 'x\r\ny'), '`a:1`\n`x y`\n\n');
});

test('lineQuote: no indentation, and nothing invisible from the code or the file name', () => {
	assert.equal(lineQuote('a.js', 3, '\t\tx = 1  '), '`a.js:3`\n`x = 1`\n\n');
	assert.equal(lineQuote('a\u202e\nb.js', 3, 'x\u200b\u{e0041}\u001b = 1'), '`a b.js:3`\n`x = 1`\n\n');
});

test('lineQuote: a long line is capped like a share, never cutting an emoji in half', () => {
	const q = lineQuote('a', 1, 'x'.repeat(SHARE_MAX + 500));
	assert.equal(q, `\`a:1\`\n\`${'x'.repeat(SHARE_MAX)}…\`\n\n`);
	assert.equal(lineQuote('a', 1, `${'x'.repeat(SHARE_MAX - 1)}😀y`), `\`a:1\`\n\`${'x'.repeat(SHARE_MAX - 1)}…\`\n\n`);
	assert.equal(lineQuote('a', 1, 'x'.repeat(SHARE_MAX)), `\`a:1\`\n\`${'x'.repeat(SHARE_MAX)}\`\n\n`); // at the cap: whole
});

test('lineQuote: in front of a draft, one blank line between', () => {
	assert.equal(mergeDraft('typed', lineQuote('a.go', 3, 'x'), 'prepend'), '`a.go:3`\n`x`\n\ntyped');
});

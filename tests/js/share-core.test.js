// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/share-core.test.js
// The share and shortcut helpers (cmd/tether/assets/web/share-core.js). Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const { shareText, shareCut, routeFor, mergeDraft } = require('../../cmd/tether/assets/web/share-core.js');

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

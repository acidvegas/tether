// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/attention-core.test.js
// The needs-you helpers (cmd/tether/assets/web/attention-core.js). Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const { needsYou, applyBadge } = require('../../cmd/tether/assets/web/attention-core.js');

test('needsYou keeps the waiting sessions, in order', () => {
	const s = [{ name: 'a', state: 'working' }, { name: 'b', state: 'waiting' }, { name: 'c', state: 'idle' }, { name: 'd', state: 'waiting' }];
	assert.deepEqual(needsYou(s).map((x) => x.name), ['b', 'd']);
	assert.deepEqual(needsYou([]), []);
});

test('applyBadge sets the count, and clears at 0', () => {
	const calls = [];
	const nav = { setAppBadge: (n) => { calls.push(['set', n]); return Promise.resolve(); }, clearAppBadge: () => { calls.push(['clear']); return Promise.resolve(); } };
	applyBadge(3, nav);
	applyBadge(0, nav);
	assert.deepEqual(calls, [['set', 3], ['clear']]);
});

test('applyBadge without the API does nothing and does not throw', () => {
	assert.doesNotThrow(() => applyBadge(2, {}));
	assert.doesNotThrow(() => applyBadge(0, {}));
	assert.doesNotThrow(() => applyBadge(2, undefined));
});

test('applyBadge swallows a rejected promise and a throw', async () => {
	let unhandled = 0;
	const on = () => { unhandled++; };
	process.on('unhandledRejection', on);
	applyBadge(1, { setAppBadge: () => Promise.reject(new Error('denied')) });
	applyBadge(0, { clearAppBadge: () => Promise.reject(new Error('denied')) });
	assert.doesNotThrow(() => applyBadge(1, { setAppBadge: () => { throw new Error('boom'); } }));
	await new Promise((r) => setTimeout(r, 20));
	process.off('unhandledRejection', on);
	assert.equal(unhandled, 0);
});

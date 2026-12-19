// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/sw.test.js
// The service worker's navigation rule for /share (cmd/tether/assets/web/sw.js), run in a sandbox
// with just enough of a worker around it. Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const src = fs.readFileSync(path.join(__dirname, '../../cmd/tether/assets/web/sw.js'), 'utf8');

test('a navigation to /share is left to the browser: no respondWith, no offline fallback', () => {
	const on = {};
	const never = () => new Promise(() => {});
	const ctx = { URL, fetch: never, caches: { open: never, match: never }, self: { addEventListener: (type, fn) => { on[type] = fn; } }, location: { origin: 'https://tether.test' } };
	vm.runInNewContext(src, ctx);
	let answered = false;
	const ev = (u) => ({ request: { method: 'GET', mode: 'navigate', url: `https://tether.test${u}` }, respondWith: () => { answered = true; } });
	on.fetch(ev('/share?text=x'));
	assert.equal(answered, false);
	on.fetch(ev('/offline.html'));
	assert.equal(answered, true);
});

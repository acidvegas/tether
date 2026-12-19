// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/sw.test.js
// The service worker's rule for which speech detection files it keeps (cmd/tether/assets/web/sw.js),
// run in a sandbox with just enough of a worker around it. Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const src = fs.readFileSync(path.join(__dirname, '../../cmd/tether/assets/web/sw.js'), 'utf8');
const sw = { self: { addEventListener() {} }, location: { origin: 'https://tether.test' } };
vm.runInNewContext(src, sw);

const res = (status, type, headers) => ({ status, type, headers: new Headers(headers) });

test('vad files: the file itself is kept', () => {
	assert.equal(sw.vadKeepable(res(200, 'basic', { 'Content-Type': 'application/wasm', 'Cache-Control': 'no-cache' })), true);
	assert.equal(sw.vadKeepable(res(200, 'basic', { 'Content-Type': 'text/javascript; charset=utf-8' })), true);
	assert.equal(sw.vadKeepable(res(200, 'basic', {})), true);
});
test('vad files: the PIN sign-in page is never kept in a file\'s place', () => {
	assert.equal(sw.vadKeepable(res(200, 'basic', { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-store' })), false);
	assert.equal(sw.vadKeepable(res(200, 'basic', { 'Content-Type': 'text/html' })), false);
	assert.equal(sw.vadKeepable(res(200, 'basic', { 'Content-Type': 'application/octet-stream', 'Cache-Control': 'private, no-store' })), false);
});
test('vad files: errors, redirects and other origins are not kept', () => {
	assert.equal(sw.vadKeepable(res(404, 'basic', { 'Content-Type': 'text/plain' })), false);
	assert.equal(sw.vadKeepable(res(206, 'basic', { 'Content-Type': 'application/wasm' })), false);
	assert.equal(sw.vadKeepable(res(200, 'opaque', {})), false);
});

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

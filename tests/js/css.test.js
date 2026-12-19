// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/css.test.js
// app.css checks. Upstream uses .warn as a modifier (the context bar, a Settings note, a docs tip),
// so a rule for bare .warn restyles all of them; the switch sheet's warnings are .switch-warn.
// Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');

const css = fs.readFileSync(path.join(__dirname, '../../cmd/tether/assets/web/app.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');

// Every selector in front of a block, @media and the like included.
const selectors = (text) => [...text.matchAll(/([^{};]+)\{/g)].flatMap((m) => m[1].split(',').map((s) => s.trim()));

test('no rule styles a bare .warn', () => {
	const bare = selectors(css).filter((s) => /^\.warn(:{1,2}[\w-]+(\(.*\))?)*$/.test(s));
	assert.deepEqual(bare, []);
});

// Same for .hint and .pill: scripts and CSS share one global namespace, so new features prefix theirs.
// (.count is left out: upstream already has a bare rule for it.)
test('no rule styles a bare .hint or .pill', () => {
	const bare = selectors(css).filter((s) => /^\.(hint|pill)(:{1,2}[\w-]+(\(.*\))?)*$/.test(s));
	assert.deepEqual(bare, []);
});

test('the selector reader sees a bare .warn', () => {
	assert.deepEqual(selectors('.a .warn { x: 1 }\n.warn { y: 2 }\n@media (max-width: 9px) { .b, .warn { z: 3 } }').filter((s) => s === '.warn'), ['.warn', '.warn']);
});

test('the switch sheet has its own warning class', () => {
	assert.ok(selectors(css).includes('.switch-warn'));
});

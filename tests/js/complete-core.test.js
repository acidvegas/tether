// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/complete-core.test.js
// Slash command autocomplete's ranking (cmd/tether/assets/web/complete-core.js). Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const { fileQuery, fileMention, rankCommands, slashQuery, pushRecent } = require('../../cmd/tether/assets/web/complete-core.js');

const CMDS = [
	{ name: '/zap', desc: 'Review the last diff for typos', source: 'your skill' },
	{ name: '/code-review:code-review', desc: 'Code review a pull request', source: 'code-review' },
	{ name: '/review', desc: 'Review a pull request', source: 'built-in' },
	{ name: '/clear', desc: 'Clear conversation history', source: 'built-in' },
	{ name: '/ecc:review-pr', desc: 'Comprehensive PR review', source: 'ecc' },
	{ name: '/compact', desc: 'Clear history but keep a summary', source: 'built-in' },
	{ name: '/abc', desc: 'previewing things', source: 'project' },
];
const names = (list) => list.map((c) => c.name);

test('name prefix, then the part after the colon, then substring, then description word', () => {
	assert.deepStrictEqual(names(rankCommands('rev', CMDS, [])), ['/review', '/ecc:review-pr', '/code-review:code-review', '/zap']);
});

test('the leading slash and case are ignored', () => {
	assert.deepStrictEqual(names(rankCommands('/REV', CMDS, [])), names(rankCommands('rev', CMDS, [])));
});

test('recently used commands jump first among the matches', () => {
	assert.deepStrictEqual(names(rankCommands('rev', CMDS, ['/ecc:review-pr'])), ['/ecc:review-pr', '/review', '/code-review:code-review', '/zap']);
	// most recent first; a recent command that doesn't match stays out
	assert.deepStrictEqual(names(rankCommands('rev', CMDS, ['/clear', '/ecc:review-pr', '/review'])), ['/ecc:review-pr', '/review', '/code-review:code-review', '/zap']);
});

test('a recent command matched only by its description keeps its place', () => {
	// "/comp" is about /compact, not the recent /ecc:review-pr ("Comprehensive PR review")
	assert.deepStrictEqual(names(rankCommands('comp', CMDS, ['/ecc:review-pr'])), ['/compact', '/ecc:review-pr']);
	assert.deepStrictEqual(names(rankCommands('rev', CMDS, ['/zap'])), ['/review', '/ecc:review-pr', '/code-review:code-review', '/zap']);
});

test('empty query: recent, then everything alphabetically', () => {
	assert.deepStrictEqual(names(rankCommands('', CMDS, ['/review', '/gone'])), ['/review', '/abc', '/clear', '/code-review:code-review', '/compact', '/ecc:review-pr', '/zap']);
});

test('no match gives an empty list', () => {
	assert.deepStrictEqual(rankCommands('zzz', CMDS, []), []);
});

test('description matches only at the start of a word', () => {
	// "view" is inside "review" and "previewing" but starts no word, and no name has it
	assert.deepStrictEqual(names(rankCommands('view', CMDS, [])), ['/code-review:code-review', '/ecc:review-pr', '/review']);
	assert.deepStrictEqual(names(rankCommands('summ', CMDS, [])), ['/compact']);
});

test('at most 50 results, and the input is left alone', () => {
	const many = Array.from({ length: 120 }, (_, i) => ({ name: `/cmd${String(i).padStart(3, '0')}`, desc: '', source: 'built-in' }));
	const copy = JSON.stringify(many);
	const r = rankCommands('cmd', many, []);
	assert.strictEqual(r.length, 50);
	assert.strictEqual(r[0].name, '/cmd000');
	assert.strictEqual(JSON.stringify(many), copy);
	assert.strictEqual(rankCommands('', many, []).length, 50);
	// a larger limit, so the caller can tell "50+"
	assert.strictEqual(rankCommands('cmd', many, [], 51).length, 51);
	assert.strictEqual(rankCommands('cmd', many.slice(0, 50), [], 51).length, 50);
});

test('bad input is safe', () => {
	assert.deepStrictEqual(rankCommands('a', null, null), []);
	assert.deepStrictEqual(names(rankCommands(undefined, [{ name: '/a' }], undefined)), ['/a']);
});

test('slashQuery: the list opens only for a lone /word', () => {
	assert.strictEqual(slashQuery('/'), '');
	assert.strictEqual(slashQuery('/rev'), 'rev');
	assert.strictEqual(slashQuery('/ecc:review-pr'), 'ecc:review-pr');
	assert.strictEqual(slashQuery('/review '), null);
	assert.strictEqual(slashQuery('/a\n'), null);
	assert.strictEqual(slashQuery(' /a'), null);
	assert.strictEqual(slashQuery('hi /a'), null);
	assert.strictEqual(slashQuery(''), null);
	assert.strictEqual(slashQuery(null), null);
});

test('pushRecent: most recent first, no repeats, last 20', () => {
	assert.deepStrictEqual(pushRecent(['/a', '/b'], '/b'), ['/b', '/a']);
	assert.deepStrictEqual(pushRecent(null, '/a'), ['/a']);
	const full = Array.from({ length: 20 }, (_, i) => `/c${i}`);
	const r = pushRecent(full, '/new');
	assert.strictEqual(r.length, 20);
	assert.strictEqual(r[0], '/new');
	assert.strictEqual(r[19], '/c18');
});

test('fileQuery: an @word that ends at the cursor', () => {
	assert.deepEqual(fileQuery('look at @no', 11), { from: 8, q: 'no' });
	assert.deepEqual(fileQuery('@', 1), { from: 0, q: '' });
	assert.deepEqual(fileQuery('see @src/a and more', 10), { from: 4, q: 'src/a' });
	for (const [text, caret] of [['me@example.com', 14], ['@done then', 10], ['@half', 3], ['@"a b"', 6], ['', 0]]) assert.equal(fileQuery(text, caret), null, text);
});

test('fileMention: from the session\'s folder, quoted when it has a space', () => {
	assert.equal(fileMention('a.go', '.'), '@a.go');
	assert.equal(fileMention('cmd/x/a.go', 'cmd/x'), '@a.go');
	assert.equal(fileMention('cmd/y/a.go', 'cmd/x'), '@../y/a.go');
	assert.equal(fileMention('README.md', 'cmd/x'), '@../../README.md');
	assert.equal(fileMention('my notes.txt', '.'), '@"my notes.txt"');
	assert.equal(fileMention('my old notes.txt', '.', true), '@my\\ old\\ notes.txt'); // Qwen Code
	assert.equal(fileMention('cmd', 'cmd'), '@../cmd');
});

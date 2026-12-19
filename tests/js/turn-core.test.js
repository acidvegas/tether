// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/turn-core.test.js
// The turn edits card helpers (cmd/tether/assets/web/turn-core.js). Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const { turnDone, TURN_EDIT_TOOLS, TURN_MAX, turnEdits, turnKey, editRows, visibleRows } = require('../../cmd/tether/assets/web/turn-core.js');

const tool = (name, file, id) => ({ k: 'tool', name, file, id: id || `t-${name}-${file}` });
const user = (text) => ({ k: 'user', text });

test('turnEdits: no user message means every edit', () => {
	assert.deepEqual(turnEdits([tool('Edit', 'a.go'), tool('Write', 'b.go')]), ['a.go', 'b.go']);
});

test('turnEdits: edits before the last user message are left out', () => {
	assert.deepEqual(turnEdits([tool('Edit', 'old.go'), user('next'), tool('Write', 'new.go')]), ['new.go']);
	assert.deepEqual(turnEdits([tool('Edit', 'old.go'), user('next')]), []);
});

test('turnEdits: a file edited twice is listed once, in first-seen order', () => {
	assert.deepEqual(turnEdits([tool('Edit', 'b.go'), tool('Edit', 'a.go'), tool('MultiEdit', 'b.go'), tool('NotebookEdit', 'n.ipynb')]), ['b.go', 'a.go', 'n.ipynb']);
});

test('turnEdits: Read, Bash and edits the browser cannot open are ignored', () => {
	assert.deepEqual(turnEdits([tool('Read', 'a.go'), tool('Bash', ''), tool('Edit', ''), { k: 'text', text: 'x' }]), []);
	assert.deepEqual(TURN_EDIT_TOOLS, ['Edit', 'Write', 'MultiEdit', 'NotebookEdit']);
});

test('turnKey: the first edit of the turn, nothing without one', () => {
	assert.equal(turnKey([tool('Edit', 'x', 'old'), user('go'), tool('Read', 'a'), tool('Edit', 'a', 'one'), tool('Edit', 'b', 'two')]), 'one');
	assert.equal(turnKey([user('go'), tool('Read', 'a')]), '');
});

test('editRows: counts come from the matching change', () => {
	assert.deepEqual(editRows(['src/a.go'], [{ path: 'src/a.go', kind: 'M', add: 12, del: 3 }]), [{ path: 'src/a.go', add: 12, del: 3, known: true, kind: '' }]);
});

test('editRows: a renamed file matches by its old path', () => {
	const [r] = editRows(['old.go'], [{ path: 'new.go', old: 'old.go', kind: 'R', add: 1, del: 2 }]);
	assert.deepEqual(r, { path: 'old.go', add: 1, del: 2, known: true, kind: '' });
});

test('editRows: a file with no change (deleted, reverted, outside the repo) is unknown with zero counts', () => {
	assert.deepEqual(editRows(['gone.go'], [{ path: 'a.go', add: 5, del: 5 }]), [{ path: 'gone.go', add: 0, del: 0, known: false, kind: '' }]);
});

test('editRows: no changes list (not a repo) leaves every row unknown', () => {
	assert.deepEqual(editRows(['a.go', 'b.go'], null), [{ path: 'a.go', add: 0, del: 0, known: false, kind: '' }, { path: 'b.go', add: 0, del: 0, known: false, kind: '' }]);
});

test('editRows: paths are compared normalised', () => {
	const ch = [{ path: 'src/a.go', add: 4, del: 0 }];
	assert.equal(editRows(['./src//a.go'], ch)[0].known, true);
	assert.equal(editRows(['/src/a.go'], ch)[0].known, true);
	assert.equal(editRows(['src\\a.go'], ch)[0].known, true);
	assert.equal(editRows(['a.go'], ch)[0].known, false); // no suffix guessing
	assert.equal(editRows(['xsrc/a.go'], ch)[0].known, false);
	assert.equal(editRows(['b.go'], [{ path: 'src/a.go', add: 1, del: 1 }])[0].known, false);
});

test('visibleRows: more than the maximum is cut, with how many are left', () => {
	const rows = Array.from({ length: 8 }, (_, i) => ({ path: `f${i}` }));
	const v = visibleRows(rows);
	assert.equal(TURN_MAX, 6);
	assert.equal(v.shown.length, 6);
	assert.equal(v.more, 2);
	assert.deepEqual(visibleRows(rows.slice(0, 3)), { shown: rows.slice(0, 3), more: 0 });
});

test('editRows: an exact path beats a rename\'s old path', () => {
	const ch = [{ path: 'x.go', old: 'a.go', add: 1, del: 1 }, { path: 'a.go', add: 7, del: 0 }];
	assert.equal(editRows(['a.go'], ch)[0].add, 7);
});

test('editRows: only the exact path counts, never a path that merely ends the same', () => {
	assert.equal(editRows(['a.go'], [{ path: 'src/a.go', add: 2, del: 0 }, { path: 'lib/a.go', add: 9, del: 9 }])[0].known, false);
	assert.equal(editRows(['a/util.go'], [{ path: 'b/a/util.go', add: 3, del: 0 }])[0].known, false);
	assert.equal(editRows(['sub/a.go'], [{ path: 'a.go', add: 1, del: 1 }])[0].known, false);
	assert.equal(editRows(['a.go'], [{ path: 'sub/a.go', add: 1, del: 1 }, { path: 'a.go', add: 4, del: 0 }])[0].add, 4);
});

test('turnDone: only idle, not waiting on a prompt', () => {
	assert.equal(turnDone('idle'), true);
	for (const s of ['working', 'waiting', 'ended', '', undefined]) assert.equal(turnDone(s), false);
});

test('editRows: a new file reads "new" and a deleted one "deleted", never fake counts', () => {
	const r = editRows(['n.go', 'd.go', 'm.go'], [{ path: 'n.go', kind: 'A', add: 0, del: 0 }, { path: 'd.go', kind: 'D', add: 0, del: 4 }, { path: 'm.go', kind: 'M', add: 2, del: 1 }]);
	assert.deepEqual(r.map((x) => x.kind), ['new', 'deleted', '']);
	assert.equal(r[2].add, 2);
});

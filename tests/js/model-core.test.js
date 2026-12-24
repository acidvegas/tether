// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/model-core.test.js
// The model chip and switch sheet's pure helpers (cmd/tether/assets/web/model-core.js). Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const {
	newChoice, MODEL_PICKS, modelArg,
	interceptSlash, validModel, levelsFor, familyOf, shortName, modelLabel, modelMatches, lostSwitch, fallbackText, onlyUltracode,
} = require('../../cmd/tether/assets/web/model-core.js');

test('slash commands that open the sheet', () => {
	assert.deepStrictEqual(interceptSlash('/model'), {});
	assert.deepStrictEqual(interceptSlash('/model fable'), { model: 'fable' });
	assert.deepStrictEqual(interceptSlash('/model  Opus '), { model: 'opus' });
	assert.deepStrictEqual(interceptSlash('  /model sonnet[1m]'), { model: 'sonnet[1m]' });
	assert.deepStrictEqual(interceptSlash('/effort high'), { effort: 'high' });
	assert.deepStrictEqual(interceptSlash('/effort XHIGH'), { effort: 'xhigh' });
	assert.deepStrictEqual(interceptSlash('/effort'), {});
	assert.deepStrictEqual(interceptSlash('/effort loud'), {}); // not a level: the sheet opens without one
	assert.deepStrictEqual(interceptSlash('/model\n'), {});
	assert.deepStrictEqual(interceptSlash('/effort high\n'), { effort: 'high' }); // a trailing newline is still one line
});

test('slash commands sent as typed', () => {
	assert.strictEqual(interceptSlash('/effort ultracode on'), null);
	assert.strictEqual(interceptSlash('/effort ultracode off'), null);
	assert.strictEqual(interceptSlash('/effort ultracode'), null);
	assert.strictEqual(interceptSlash('/models'), null);
	assert.strictEqual(interceptSlash('/modelx fable'), null);
	assert.strictEqual(interceptSlash('/efforts high'), null);
	assert.strictEqual(interceptSlash('model fable'), null);
	assert.strictEqual(interceptSlash('please run /model fable'), null);
	assert.strictEqual(interceptSlash('/compact'), null);
	assert.strictEqual(interceptSlash(''), null);
	assert.strictEqual(interceptSlash(null), null);
	assert.strictEqual(interceptSlash('/model fable\nand then fix the tests'), null); // more than one line: a message
	assert.strictEqual(interceptSlash('/model\n\n/effort high'), null);
});

test('model names: aliases and ids', () => {
	for (const m of ['fable', 'opus', 'opusplan', 'sonnet[1m]', 'claude-opus-4-6', 'claude-fable-5-1-20261101', 'a']) assert.ok(validModel(m), m);
	for (const m of ['', 'Opus', '-opus', 'opus 4', 'opus;rm', 'a'.repeat(65), 'claude_opus', '.x']) assert.ok(!validModel(m), m);
	assert.ok(validModel('a'.repeat(64)));
});

test('effort levels by model', () => {
	const full = ['low', 'medium', 'high', 'xhigh', 'max'];
	assert.deepStrictEqual(levelsFor('fable'), full);
	assert.deepStrictEqual(levelsFor('opus'), full);
	assert.deepStrictEqual(levelsFor('opusplan'), full);
	assert.deepStrictEqual(levelsFor('sonnet[1m]'), full);
	assert.deepStrictEqual(levelsFor('haiku'), full);
	assert.deepStrictEqual(levelsFor('claude-opus-4-7'), full);
	assert.deepStrictEqual(levelsFor('claude-fable-5-1[1m]'), full);
	assert.deepStrictEqual(levelsFor('claude-opus-4-6'), ['low', 'medium', 'high', 'max']);
	assert.deepStrictEqual(levelsFor('claude-sonnet-4-6-20260101'), ['low', 'medium', 'high', 'max']);
	assert.deepStrictEqual(levelsFor('claude-haiku-4-5'), []);
	assert.deepStrictEqual(levelsFor('claude-opus-4-5'), []);
	assert.deepStrictEqual(levelsFor(''), []);
});

test('family of a model id', () => {
	assert.strictEqual(familyOf('claude-fable-5-1'), 'fable');
	assert.strictEqual(familyOf('claude-opus-4-7[1m]'), 'opus');
	assert.strictEqual(familyOf('sonnet'), 'sonnet');
	assert.strictEqual(familyOf('opusplan'), '');
	assert.strictEqual(familyOf('claude-3-haiku'), '');
	assert.strictEqual(familyOf(''), '');
});

// Claude Code refuses the mythos alias, so the button asks by id; every other button is Claude Code's alias.
test('Mythos goes to --model by id', () => {
	assert.ok(MODEL_PICKS.includes('mythos'));
	assert.strictEqual(modelArg('mythos'), 'claude-mythos-5-2');
	for (const a of ['fable', 'opus', 'sonnet', 'haiku', 'claude-opus-4-6', '']) assert.strictEqual(modelArg(a), a);
	assert.strictEqual(familyOf('mythos'), 'mythos');
	assert.strictEqual(familyOf('claude-mythos-5-2'), 'mythos');
	assert.strictEqual(familyOf('claude-mythos-5-1[1m]'), 'mythos');
	const full = ['low', 'medium', 'high', 'xhigh', 'max'];
	assert.deepStrictEqual(levelsFor('mythos'), full);
	assert.deepStrictEqual(levelsFor(modelArg('mythos')), full);
	assert.deepStrictEqual(newChoice({ model: 'mythos', effort: 'xhigh', ultracode: false }), { model: 'mythos', effort: 'xhigh', ultracode: false });
	assert.ok(modelMatches({ id: 'claude-mythos-5-2', effort: 'high' }, { model: modelArg('mythos'), effort: 'high' }));
	assert.ok(!modelMatches({ id: 'claude-fable-5-2', effort: 'high' }, { model: modelArg('mythos'), effort: 'high' }));
	assert.ok(onlyUltracode({ id: 'claude-mythos-5-2', effort: 'high', ultracode: false }, { model: modelArg('mythos'), effort: 'high', ultracode: true }));
});

test('chip label', () => {
	assert.strictEqual(shortName('Opus 4.7 (1M context)', 'claude-opus-4-7[1m]'), 'Opus 4.7');
	assert.strictEqual(shortName('', 'claude-fable-5-1'), 'Fable');
	assert.strictEqual(shortName('', 'some-model'), 'some-model');
	assert.strictEqual(modelLabel({ id: 'claude-fable-5-1', name: 'Fable', effort: 'high', ultracode: false }), 'Fable · high');
	assert.strictEqual(modelLabel({ id: 'claude-opus-5', name: 'Opus 5', effort: 'xhigh', ultracode: true }), 'Opus 5 · xhigh · ultracode');
	assert.strictEqual(modelLabel({ id: 'claude-haiku-4-5', name: 'Haiku 4.5', effort: '' }), 'Haiku 4.5');
	assert.strictEqual(modelLabel({ id: '', name: '' }), '');
	assert.strictEqual(modelLabel(null), '');
	// what was asked for, before Claude Code reports
	assert.strictEqual(modelLabel({ model: 'fable', effort: 'high', ultracode: true }), 'Fable · high · ultracode');
	assert.strictEqual(modelLabel({ model: '', effort: 'low' }), 'low');
});

test('reported model matches a request', () => {
	const m = { id: 'claude-fable-5-1', effort: 'high', ultracode: false };
	assert.ok(modelMatches(m, { model: 'fable', effort: 'high' }));
	assert.ok(modelMatches(m, { model: 'fable', effort: '' }));
	assert.ok(modelMatches(m, { model: '', effort: 'high' }));
	assert.ok(modelMatches(m, { model: 'claude-fable-5-1' }));
	assert.ok(modelMatches({ ...m, id: 'claude-fable-5-1-20261101' }, { model: 'claude-fable-5-1' }));
	assert.ok(!modelMatches(m, { model: 'opus', effort: 'high' }));
	assert.ok(!modelMatches(m, { model: 'fable', effort: 'max' }));
	assert.ok(!modelMatches(m, { model: 'fable', ultracode: true }));
	assert.ok(modelMatches({ ...m, effort: 'xhigh', ultracode: true }, { model: 'fable', effort: 'high', ultracode: true }));
	assert.ok(modelMatches(m, { model: 'opusplan' })); // can't be told apart: taken as a match
	assert.ok(!modelMatches({ id: '' }, { model: 'fable' }));
});

test('fallback toast copy', () => {
	assert.strictEqual(fallbackText('fable', { id: 'claude-opus-5', name: 'Opus 5' }), 'Fable was busy, so this reply used Opus 5.');
	assert.strictEqual(fallbackText('fable', { id: 'claude-fable-5-1', name: 'Fable' }), '');
	assert.strictEqual(fallbackText('claude-fable-5-1', { id: 'claude-opus-5', name: '' }), 'Fable was busy, so this reply used Opus.');
	assert.strictEqual(fallbackText('opusplan', { id: 'claude-sonnet-5', name: 'Sonnet' }), ''); // no family to compare
	assert.strictEqual(fallbackText('', { id: 'claude-opus-5', name: 'Opus' }), '');
	assert.strictEqual(fallbackText('fable', { id: '', name: '' }), '');
});

test('only ultracode changed', () => {
	const cur = { id: 'claude-opus-5', effort: 'high', ultracode: false };
	assert.ok(onlyUltracode(cur, { model: 'opus', effort: 'high', ultracode: true }));
	assert.ok(onlyUltracode(cur, { model: '', effort: '', ultracode: true }));
	assert.ok(!onlyUltracode(cur, { model: 'opus', effort: 'high', ultracode: false })); // nothing changed
	assert.ok(!onlyUltracode(cur, { model: 'fable', effort: 'high', ultracode: true }));
	assert.ok(!onlyUltracode(cur, { model: 'opus', effort: 'max', ultracode: true }));
});

test('new-session choice', () => {
	assert.deepStrictEqual(newChoice(null), { model: '', effort: '', ultracode: false });
	assert.deepStrictEqual(newChoice({ model: 'sonnet', effort: 'low' }), { model: 'sonnet', effort: 'low', ultracode: false });
	assert.deepStrictEqual(newChoice({ model: 'opus', effort: 'low', ultracode: true }), { model: 'opus', effort: '', ultracode: true });
	assert.deepStrictEqual(newChoice({ model: 'claude-opus-4-6', effort: 'xhigh', ultracode: true }), { model: 'claude-opus-4-6', effort: '', ultracode: false });
	assert.deepStrictEqual(newChoice({ model: '--x', effort: 'max' }), { model: '', effort: 'max', ultracode: false });
	assert.deepStrictEqual(newChoice({ model: 'claude-3-haiku', effort: 'high' }), { model: 'claude-3-haiku', effort: '', ultracode: false }); // no levels
});

test('a switch dropped by a tether restart', () => {
	const stored = { model: 'fable', effort: 'high', ultracode: false };
	const opus = { id: 'claude-opus-5-5', name: 'Opus 5.5', effort: 'high', ultracode: false };
	// the server says its last switch was lost
	assert.strictEqual(lostSwitch(stored, { ...opus, ended: 'lost' }), true);
	assert.strictEqual(lostSwitch(stored, { id: '', ended: 'lost' }), true); // no status line needed
	// it ended while this page was away, even long ago: its outcome isn't news
	for (const ended of ['failed', 'done', 'cancelled']) assert.strictEqual(lostSwitch(stored, { ...opus, ended }), false, ended);
	// the server doesn't remember (it restarted too): judged by the model the chat runs
	assert.strictEqual(lostSwitch(stored, { ...opus, ended: '' }), true);
	assert.strictEqual(lostSwitch(stored, { id: 'claude-fable-5-2', effort: 'high', ultracode: false, ended: '' }), false);
	assert.strictEqual(lostSwitch(stored, { id: '', ended: '' }), false);
	// still on the server: not lost
	assert.strictEqual(lostSwitch(stored, { ...opus, status: 'pending' }), false);
	assert.strictEqual(lostSwitch(null, opus), false);
});

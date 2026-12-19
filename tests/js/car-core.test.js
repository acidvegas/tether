// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/car-core.test.js
// Car mode's pure helpers (cmd/tether/assets/web/car-core.js). Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const {
	handsfreeOK, DETECT, rmsDb, createLevelDetector, isJunk, cueWav, listenEnd, detectorEnd, shouldSend,
	NEURAL, neuralOptions, createNeuralGate, detectorModeOf, pickMic, shortMicLabel, micChipText, callAudioMic,
	askCue, ASK_BUZZ,
} = require('../../cmd/tether/assets/web/car-core.js');

test('android chromium only', () => {
	const vanadium = 'Mozilla/5.0 (Linux; Android 17) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Mobile Safari/537.36';
	assert.equal(handsfreeOK(vanadium, true, true), true);
	assert.equal(handsfreeOK(vanadium, false, true), false);
	assert.equal(handsfreeOK(vanadium, true, false), false);
	assert.equal(handsfreeOK('Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 Version/19.0 Mobile/15E148 Safari/604.1', true, true), false);
	assert.equal(handsfreeOK('Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36', true, true), false);
	assert.equal(handsfreeOK('Mozilla/5.0 (Android 17; Mobile; rv:140.0) Gecko/140.0 Firefox/140.0', true, true), false);
});

// Level detector: frames of [dB, ms], 50 ms apart.
const run = (d, frames) => frames.map(([db, t]) => d.push(db, t)).filter(Boolean);
const seq = (db, from, to) => { const o = []; for (let t = from; t < to; t += 50) o.push([db, t]); return o; };

test('speech then 1.5s quiet ends', () => {
	const d = createLevelDetector();
	const ev = run(d, [...seq(-60, 0, 300), ...seq(-45, 300, 2300), ...seq(-60, 2300, 4000)]);
	assert.deepEqual(ev, ['start', 'end']);
});
test('two loud frames are not speech', () => {
	const d = createLevelDetector();
	assert.deepEqual(run(d, [...seq(-60, 0, 300), [-45, 300], [-45, 350], ...seq(-60, 400, 10500)]), ['nothing']);
});
test('gust at start cannot raise floor above -35', () => {
	const d = createLevelDetector();
	run(d, seq(-20, 0, 300));
	assert.ok(d.floorDb <= -35);
});
test('wind stuck in speech hits max', () => {
	const d = createLevelDetector();
	assert.deepEqual(run(d, [...seq(-60, 0, 300), ...seq(-40, 300, 60100)]), ['start', 'max']);
});
test('floor falls fast, rises slow', () => {
	const d = createLevelDetector();
	run(d, seq(-50, 0, 300));
	run(d, seq(-70, 300, 600));
	assert.ok(d.floorDb < -65);
	const before = d.floorDb;
	run(d, seq(-60, 600, 650));
	assert.ok(d.floorDb - before < 1);
});
test('floor is frozen in speech, even when the level drops below it', () => {
	const d = createLevelDetector();
	assert.deepEqual(run(d, [...seq(-60, 0, 1000), ...seq(-45, 1000, 1150)]), ['start']);
	assert.equal(d.inSpeech, true);
	const floor = d.floorDb;
	assert.deepEqual(run(d, seq(-80, 1150, 2400)), []); // quieter than the floor, but under the 1.5 s hang
	assert.equal(d.floorDb, floor);
});
test('junk', () => {
	for (const s of ['', ' ', 'Thank you.', 'thanks for watching!', 'You', 'bye', '.', 'Okay']) assert.equal(isJunk(s), true, s);
	for (const s of ['run the tests', 'Thank you, now deploy it']) assert.equal(isJunk(s), false, s);
});
test('rmsDb', () => {
	assert.equal(rmsDb(new Float32Array(512)), -100);
	assert.ok(Math.abs(rmsDb(new Float32Array(512).fill(1)) - 0) < 0.01);
});

test('cueWav makes short quiet faded mono 16k wavs', () => {
	for (const kind of ['listen', 'sent', 'nothing', 'ask']) {
		const w = cueWav(kind), v = new DataView(w.buffer, w.byteOffset, w.byteLength);
		const tag = (o) => String.fromCharCode(...w.subarray(o, o + 4));
		assert.equal(tag(0), 'RIFF');
		assert.equal(tag(8), 'WAVE');
		assert.equal(v.getUint32(24, true), 16000);
		const size = v.getUint32(40, true), n = size / 2;
		assert.equal(w.length, 44 + size);
		assert.ok(n / 16000 <= 0.4, kind + ' duration');
		let peak = 0;
		for (let i = 0; i < n; i++) peak = Math.max(peak, Math.abs(v.getInt16(44 + i * 2, true)) / 32768);
		assert.ok(peak <= 0.26 && peak > 0.1, kind + ' peak ' + peak);
		assert.ok(Math.abs(v.getInt16(44, true)) / 32768 < 0.01);
		assert.ok(Math.abs(v.getInt16(44 + (n - 1) * 2, true)) / 32768 < 0.01);
	}
});

test('listen end reasons: only a press, a pause after speech or the time limit transcribe', () => {
	for (const r of ['press', 'silence', 'max']) assert.deepEqual(listenEnd(r), { transcribe: true, cue: null }, r);
	assert.deepEqual(listenEnd('nothing'), { transcribe: false, cue: 'nothing' });
	assert.deepEqual(listenEnd('cancel'), { transcribe: false, cue: 'nothing' });
	assert.deepEqual(listenEnd('carOff'), { transcribe: false, cue: null });
	assert.throws(() => listenEnd('bogus'));
});
test('detector events map to end reasons', () => {
	assert.equal(detectorEnd('end'), 'silence');
	assert.equal(detectorEnd('max'), 'max');
	assert.equal(detectorEnd('nothing'), 'nothing');
	assert.equal(detectorEnd('start'), null);
	assert.equal(detectorEnd(null), null);
});
test('shouldSend: an answer to an open prompt skips the junk filter, everything else goes through it', () => {
	assert.equal(shouldSend('yes', true), 'send');
	assert.equal(shouldSend('yes', false), 'junk');
	assert.equal(shouldSend('Thank you.', false), 'junk');
	assert.equal(shouldSend('run the tests', false), 'send');
	assert.equal(shouldSend('', true), 'junk');
	assert.equal(shouldSend(undefined, false), 'junk');
});

test('detector setting: basic only when chosen, auto otherwise', () => {
	assert.equal(detectorModeOf('basic'), 'basic');
	for (const v of ['auto', null, '', 'neural']) assert.equal(detectorModeOf(v), 'auto');
});
test('Silero options: v5 thresholds, 3 frames of 32 ms, 1.5 s redemption', () => {
	const o = neuralOptions();
	assert.equal(o.model, 'v5');
	assert.equal(o.positiveSpeechThreshold, 0.6);
	assert.equal(o.negativeSpeechThreshold, 0.35);
	assert.equal(Math.floor(o.minSpeechMs / NEURAL.frameMs), 3);
	assert.equal(o.redemptionMs, 1500);
	assert.equal(NEURAL.loadMs, 3000);
});
test('neural gate: speech then the model hearing it end ends', () => {
	const g = createNeuralGate(1000);
	assert.equal(g.tick(5000), null);
	assert.equal(g.event('end'), null); // no end without a start
	assert.equal(g.event('start'), 'start');
	assert.equal(g.spoke, true);
	assert.equal(g.tick(30000), null); // talking for long is fine until the max
	assert.equal(g.event('end'), 'end');
	assert.equal(g.event('start'), null); // over
	assert.equal(g.tick(99999), null);
});
test('neural gate keeps the level detector limits: nothing at 10 s, max at 60 s', () => {
	const quiet = createNeuralGate(1000);
	assert.equal(quiet.tick(1000 + DETECT.nothingMs - 1), null);
	assert.equal(quiet.tick(1000 + DETECT.nothingMs), 'nothing');
	assert.equal(quiet.tick(1000 + DETECT.maxMs), null);
	const long = createNeuralGate(0);
	long.event('start');
	assert.equal(long.tick(DETECT.nothingMs + 1), null); // spoke, so never 'nothing'
	assert.equal(long.tick(DETECT.maxMs), 'max');
	assert.equal(long.event('end'), null);
});

const INS = [{ deviceId: 'd1', label: 'Default' }, { deviceId: 'a2', label: 'AirPods Pro' }, { deviceId: 'p3', label: 'Speakerphone' }];
test('pickMic: no saved pick is the default', () => {
	assert.deepEqual(pickMic(INS, null), { deviceId: null, label: 'Default', missing: false });
	assert.deepEqual(pickMic([], null), { deviceId: null, label: 'Phone', missing: false });
});
test('pickMic: matches by label even when the id rotated', () => {
	assert.deepEqual(pickMic(INS, { id: 'old', label: 'AirPods Pro' }), { deviceId: 'a2', label: 'AirPods Pro', missing: false });
});
test('pickMic: falls back to the id when the label is gone', () => {
	assert.deepEqual(pickMic(INS, { id: 'p3', label: 'Something else' }), { deviceId: 'p3', label: 'Speakerphone', missing: false });
});
test('pickMic: saved mic absent is missing, on the phone', () => {
	assert.deepEqual(pickMic([INS[0], INS[2]], { id: 'a2', label: 'AirPods Pro' }), { deviceId: null, label: 'Phone', missing: true });
});
test('shortMicLabel: each of Android Chromium\'s inputs reads differently', () => {
	assert.equal(shortMicLabel('Default'), 'Phone');
	assert.equal(shortMicLabel('Speakerphone'), 'Speaker');
	assert.equal(shortMicLabel('Headset earpiece'), 'Earpiece');
	assert.equal(shortMicLabel('Bluetooth headset'), 'Bluetooth');
	assert.equal(shortMicLabel('AirPods Max'), 'AirPods');
	assert.equal(shortMicLabel('iPhone Microphone'), 'Phone');
	assert.equal(shortMicLabel('Built-in Mic'), 'Phone');
	assert.equal(shortMicLabel('Phone'), 'Phone');
	assert.equal(shortMicLabel(''), 'Phone');
	assert.equal(shortMicLabel(undefined), 'Phone');
});
test('shortMicLabel: any other name is cut to fit the chip', () => {
	assert.equal(shortMicLabel('USB Audio'), 'USB Audio');
	const long = shortMicLabel('Some Very Long USB Microphone Name');
	assert.ok(long.length <= 16, long);
	assert.ok(long.endsWith('…'), long);
});
test('micChipText', () => {
	assert.equal(micChipText({ label: 'Default', missing: false }, null), 'Phone');
	assert.equal(micChipText({ label: 'AirPods Pro', missing: false }, null), 'AirPods');
	assert.equal(micChipText({ label: 'Bluetooth headset', missing: false }, null), 'Bluetooth');
	assert.equal(micChipText({ label: 'Phone', missing: true }, { id: 'x', label: 'AirPods Pro' }), 'Phone (AirPods not connected)');
	assert.equal(micChipText({ label: 'Phone', missing: true }, { id: 'x', label: 'Bluetooth headset' }), 'Phone (Bluetooth not connected)');
});
test('callAudioMic: only Bluetooth and AirPods mics get the call-audio hint', () => {
	for (const l of ['Bluetooth headset', 'AirPods Pro']) assert.equal(callAudioMic(l), true, l);
	for (const l of ['Default', 'Speakerphone', 'Headset earpiece', 'Phone', '', undefined]) assert.equal(callAudioMic(l), false, String(l));
});

test('the ask cue fires once per move into waiting, with car mode on', () => {
	assert.equal(askCue(undefined, 'waiting', true), true);
	assert.equal(askCue('working', 'waiting', true), true);
	assert.equal(askCue('waiting', 'waiting', true), false);
	assert.equal(askCue('working', 'waiting', false), false);
	assert.equal(askCue('waiting', 'idle', true), false);
	assert.deepEqual(ASK_BUZZ, [80, 60, 80]);
});

test('the ask cue sounds unlike the listen cue', () => {
	assert.notDeepEqual(cueWav('ask'), cueWav('listen'));
});

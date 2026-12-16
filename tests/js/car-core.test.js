const test = require('node:test'); const assert = require('node:assert');
const { handsfreeOK } = require('../../cmd/tether/assets/web/car-core.js');
test('android chromium only', () => {
  const vanadium = 'Mozilla/5.0 (Linux; Android 17) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Mobile Safari/537.36';
  assert.equal(handsfreeOK(vanadium, true, true), true);
  assert.equal(handsfreeOK(vanadium, false, true), false);
  assert.equal(handsfreeOK(vanadium, true, false), false);
  assert.equal(handsfreeOK('Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 Version/19.0 Mobile/15E148 Safari/604.1', true, true), false);
  assert.equal(handsfreeOK('Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36', true, true), false);
  assert.equal(handsfreeOK('Mozilla/5.0 (Android 17; Mobile; rv:140.0) Gecko/140.0 Firefox/140.0', true, true), false);
});

const { createLevelDetector, isJunk, rmsDb } = require('../../cmd/tether/assets/web/car-core.js');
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
  const d = createLevelDetector(); run(d, seq(-20, 0, 300)); assert.ok(d.floorDb <= -35);
});
test('wind stuck in speech hits max', () => {
  const d = createLevelDetector();
  assert.deepEqual(run(d, [...seq(-60, 0, 300), ...seq(-40, 300, 60100)]), ['start', 'max']);
});
test('floor falls fast, rises slow, frozen in speech', () => {
  const d = createLevelDetector(); run(d, seq(-50, 0, 300)); run(d, seq(-70, 300, 600));
  assert.ok(d.floorDb < -65);
  const before = d.floorDb; run(d, seq(-60, 600, 650)); assert.ok(d.floorDb - before < 1);
});
test('junk', () => {
  for (const s of ['', ' ', 'Thank you.', 'thanks for watching!', 'You', 'bye', '.', 'Okay']) assert.equal(isJunk(s), true, s);
  for (const s of ['run the tests', 'Thank you, now deploy it']) assert.equal(isJunk(s), false, s);
});
test('rmsDb', () => { assert.equal(rmsDb(new Float32Array(512)), -100); assert.ok(Math.abs(rmsDb(new Float32Array(512).fill(1)) - 0) < 0.01); });

const { cueWav } = require('../../cmd/tether/assets/web/car-core.js');
test('cueWav makes short quiet faded mono 16k wavs', () => {
  for (const kind of ['listen', 'sent', 'nothing']) {
    const w = cueWav(kind), v = new DataView(w.buffer, w.byteOffset, w.byteLength);
    const tag = (o) => String.fromCharCode(...w.subarray(o, o + 4));
    assert.equal(tag(0), 'RIFF'); assert.equal(tag(8), 'WAVE');
    assert.equal(v.getUint32(24, true), 16000);
    const size = v.getUint32(40, true), n = size / 2;
    assert.equal(w.length, 44 + size);
    assert.ok(n / 16000 <= 0.4, kind + ' duration');
    let peak = 0; for (let i = 0; i < n; i++) peak = Math.max(peak, Math.abs(v.getInt16(44 + i * 2, true)) / 32768);
    assert.ok(peak <= 0.26 && peak > 0.1, kind + ' peak ' + peak);
    assert.ok(Math.abs(v.getInt16(44, true)) / 32768 < 0.01);
    assert.ok(Math.abs(v.getInt16(44 + (n - 1) * 2, true)) / 32768 < 0.01);
  }
});

const { listenEnd, detectorEnd, shouldSend } = require('../../cmd/tether/assets/web/car-core.js');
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

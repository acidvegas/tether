// Pure helpers for car mode. A classic script in the browser, a module under node --test.

// Hands-free car mode needs Android Chromium: the media button session, and an audio worklet for the mic.
function handsfreeOK(ua, hasMediaSession, hasWorklet) {
	return /Android/.test(ua) && /Chrome\//.test(ua) && !/Firefox\//.test(ua) && !!hasMediaSession && !!hasWorklet;
}

// Level detector tuning. Speech must beat an adaptive noise floor, so road noise raises the bar instead of holding the mic open.
const DETECT = { frameMs: 50, startDb: 9, contDb: 5, startFrames: 3, hangMs: 1500, floorCapDb: -35, initMs: 300, fallAlpha: 0.3, riseAlpha: 0.02, maxMs: 60000, nothingMs: 10000 };

// RMS level of a sample block in dBFS; -100 for silence.
function rmsDb(samples) {
	let sum = 0;
	for (let i = 0; i < samples.length; i++) sum += samples[i] * samples[i];
	const rms = Math.sqrt(sum / (samples.length || 1));
	return rms > 0 ? Math.max(-100, 20 * Math.log10(rms)) : -100;
}

// Feed one level per frame; push() returns null or one terminal event ('end' | 'max' | 'nothing') or 'start'.
function createLevelDetector(opts = DETECT) {
	let t0 = null, floor = -100, initMax = -100, ready = false;
	let loudRun = 0, lastLoud = 0, done = false;
	const d = {
		get floorDb() { return floor; },
		inSpeech: false,
		spoke: false,
		push(db, tMs) {
			if (done) return null;
			if (t0 === null) t0 = tMs;
			const t = tMs - t0;
			// The floor starts as the loudest of the first frames, capped so a gust at the start cannot deafen us.
			if (!ready) {
				if (t < opts.initMs) { initMax = Math.max(initMax, db); floor = Math.min(initMax, opts.floorCapDb); return null; }
				ready = true;
			}
			const end = (ev) => { done = true; return ev; };
			if (t >= opts.maxMs) return end('max');
			if (!d.inSpeech) {
				// Frozen during speech so our own voice never becomes the floor.
				floor += (db < floor ? opts.fallAlpha : opts.riseAlpha) * (db - floor);
				loudRun = db >= floor + opts.startDb ? loudRun + 1 : 0;
				if (loudRun >= opts.startFrames) { d.inSpeech = d.spoke = true; lastLoud = tMs; return 'start'; }
				return !d.spoke && t >= opts.nothingMs ? end('nothing') : null;
			}
			if (db >= floor + opts.contDb) lastLoud = tMs;
			return tMs - lastLoud >= opts.hangMs ? end('end') : null;
		},
	};
	return d;
}

const JUNK = new Set(['thank you', 'thanks for watching', 'you', 'bye']);

// Whisper hallucinates these on silence and road noise, so drop them rather than send them to Claude.
function isJunk(text) {
	const t = String(text).toLowerCase().replace(/[^\p{L}\p{N}\s]/gu, '').replace(/\s+/g, ' ').trim();
	return t.split(' ').length < 2 || JUNK.has(t);
}

// Short generated tones, so cues work offline. 16-bit mono PCM WAV at 16 kHz, peak -12 dBFS, 10 ms fades.
function cueWav(kind) {
	const tones = { listen: [[660, 120], [880, 120]], sent: [[880, 150]], nothing: [[330, 250]] }[kind];
	if (!tones) throw new Error('unknown cue: ' + kind);
	const rate = 16000, amp = 0.25 * 32767, fade = Math.round(rate * 0.01);
	const samples = [];
	for (const [hz, ms] of tones) {
		const n = Math.round(rate * ms / 1000);
		for (let i = 0; i < n; i++) {
			const env = Math.min(1, i / fade, (n - 1 - i) / fade);
			samples.push(Math.round(Math.sin(2 * Math.PI * hz * i / rate) * amp * env));
		}
	}
	const buf = new Uint8Array(44 + samples.length * 2), v = new DataView(buf.buffer);
	const tag = (o, s) => { for (let i = 0; i < 4; i++) buf[o + i] = s.charCodeAt(i); };
	tag(0, 'RIFF'); v.setUint32(4, 36 + samples.length * 2, true); tag(8, 'WAVE'); tag(12, 'fmt ');
	v.setUint32(16, 16, true); v.setUint16(20, 1, true); v.setUint16(22, 1, true);
	v.setUint32(24, rate, true); v.setUint32(28, rate * 2, true); v.setUint16(32, 2, true); v.setUint16(34, 16, true);
	tag(36, 'data'); v.setUint32(40, samples.length * 2, true);
	samples.forEach((x, i) => v.setInt16(44 + i * 2, x, true));
	return buf;
}

// What a hands-free listen does as it ends, by why it ended. Only a press, a pause after speech or the
// time limit turn the recording into words; a cancel or nothing heard says so with a cue, and car mode
// going off stays quiet.
const LISTEN_END = {
	press: { transcribe: true, cue: null },
	silence: { transcribe: true, cue: null },
	max: { transcribe: true, cue: null },
	nothing: { transcribe: false, cue: 'nothing' },
	cancel: { transcribe: false, cue: 'nothing' },
	carOff: { transcribe: false, cue: null },
};
function listenEnd(reason) {
	if (!Object.hasOwn(LISTEN_END, reason)) throw new Error('unknown listen end: ' + reason);
	return LISTEN_END[reason];
}

// The end reason a detector event means, or null while the listen goes on.
const detectorEnd = (ev) => ({ end: 'silence', max: 'max', nothing: 'nothing' })[ev] || null;

// Whether the words a listen produced are sent or dropped as junk. A short answer to an open prompt or
// question ("yes", "two") is meant, so it skips the junk filter; empty never sends.
const shouldSend = (text, hasPick) => {
	const t = String(text ?? '').trim();
	return t && (hasPick || !isJunk(t)) ? 'send' : 'junk';
};

if (typeof module === 'object') module.exports = { handsfreeOK, DETECT, rmsDb, createLevelDetector, isJunk, cueWav, listenEnd, detectorEnd, shouldSend };

// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/car-core.js
// Pure helpers for car mode. A classic script in the browser, a module under node --test.

'use strict';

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

// Neural detector tuning (Silero v5 through vad-web, see car-vad.js). The model scores each 32 ms frame
// (512 samples at 16 kHz) from 0 to 1: speech starts at 0.6 held for 3 frames, and ends after 1.5 s below 0.35.
// If it isn't ready in 3 s that listen uses the level detector and the next one tries again; if it fails
// to load, the level detector takes over for the rest of the visit.
const NEURAL = { model: 'v5', frameMs: 32, positiveSpeechThreshold: 0.6, negativeSpeechThreshold: 0.35, minSpeechFrames: 3, redemptionMs: 1500, loadMs: 3000 };

// The settings vad-web's MicVAD takes, in its own names: it counts the minimum speech in ms, not frames.
const neuralOptions = (n = NEURAL) => ({
	model: n.model,
	positiveSpeechThreshold: n.positiveSpeechThreshold,
	negativeSpeechThreshold: n.negativeSpeechThreshold,
	minSpeechMs: n.minSpeechFrames * n.frameMs,
	redemptionMs: n.redemptionMs,
});

// "Speech detection" in Settings (tether.car.detector): Basic is the level detector alone, Auto is the
// neural one with the level detector as its fallback.
const detectorModeOf = (stored) => (stored === 'basic' ? 'basic' : 'auto');

// With the neural detector the model says when speech starts and ends, and the level detector's time
// limits still hold, counted from when listening began: nothing heard in 10 s drops it, 60 s at most.
// event() takes the model's 'start' or 'end', tick() the time; both return null, 'start', or one
// terminal event ('end' | 'max' | 'nothing') like createLevelDetector.
function createNeuralGate(t0, opts = DETECT) {
	let spoke = false, done = false;
	const end = (ev) => { done = true; return ev; };
	return {
		get spoke() { return spoke; },
		event(ev) {
			if (done) return null;
			if (ev === 'start') { spoke = true; return 'start'; }
			return ev === 'end' && spoke ? end('end') : null;
		},
		tick(tMs) {
			if (done) return null;
			if (tMs - t0 >= opts.maxMs) return end('max');
			return !spoke && tMs - t0 >= opts.nothingMs ? end('nothing') : null;
		},
	};
}

const JUNK = new Set(['thank you', 'thanks for watching', 'you', 'bye']);

// Whisper hallucinates these on silence and road noise, so drop them rather than send them to Claude.
function isJunk(text) {
	const t = String(text).toLowerCase().replace(/[^\p{L}\p{N}\s]/gu, '').replace(/\s+/g, ' ').trim();
	return t.split(' ').length < 2 || JUNK.has(t);
}

// Short generated tones, so cues work offline. 16-bit mono PCM WAV at 16 kHz, peak -12 dBFS, 10 ms fades.
function cueWav(kind) {
	const tones = { listen: [[660, 120], [880, 120]], sent: [[880, 150]], nothing: [[330, 250]], ask: [[784, 110], [523, 160]] }[kind];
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

// The mic car mode records with. A saved pick ({id, label}) is matched by label first (device ids rotate
// between sessions), then by id; one that isn't there falls back to the phone's own mic and says so.
// deviceId null means "the default input".
function pickMic(inputs, saved) {
	const ins = inputs || [];
	if (saved) {
		const hit = ins.find((d) => d.label && d.label === saved.label) || ins.find((d) => d.deviceId && d.deviceId === saved.id);
		if (hit) return { deviceId: hit.deviceId, label: hit.label, missing: false };
	}
	if (saved) return { deviceId: null, label: 'Phone', missing: true };
	const def = ins.find((d) => /^default/i.test(d.label || ''));
	return { deviceId: null, label: def ? def.label : 'Phone', missing: false };
}

// A mic name short enough for a chip. Android Chromium reports "Default | Speakerphone | Headset earpiece
// | Bluetooth headset", so each of those reads differently; any other name is cut to fit.
const MIC_CHIP_MAX = 16;
function shortMicLabel(label) {
	const l = String(label || '').trim();
	if (/airpods/i.test(l)) return 'AirPods';
	if (/bluetooth/i.test(l)) return 'Bluetooth';
	if (/earpiece/i.test(l)) return 'Earpiece';
	if (/speaker/i.test(l)) return 'Speaker';
	if (!l || /^default|built-in|iphone/i.test(l)) return 'Phone';
	return l.length > MIC_CHIP_MAX ? `${l.slice(0, MIC_CHIP_MAX - 1).trim()}…` : l;
}

const micChipText = (pick, saved) => (pick.missing ? `Phone (${shortMicLabel(saved && saved.label)} not connected)` : shortMicLabel(pick.label));

// A Bluetooth mic puts the headset in call audio while it listens, where its own buttons may not reach tether.
const callAudioMic = (label) => /bluetooth|airpods/i.test(String(label || ''));

// Claude now needs the driver: once per move into 'waiting', and only with car mode on.
const ASK_BUZZ = [80, 60, 80];
const askCue = (prev, next, on) => !!on && next === 'waiting' && prev !== 'waiting';

if (typeof module === 'object') module.exports = { askCue, ASK_BUZZ, pickMic, shortMicLabel, micChipText, callAudioMic, handsfreeOK, DETECT, rmsDb, createLevelDetector, NEURAL, neuralOptions, detectorModeOf, createNeuralGate, isJunk, cueWav, listenEnd, detectorEnd, shouldSend };

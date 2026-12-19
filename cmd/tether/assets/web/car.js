// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/car.js
// Car mode: the phone speaks for the open session, with its own voices or a server voice. At the end of each
// turn, Claude Haiku turns the reply into a line or two worth hearing; permission prompts and
// Claude's questions are read out as they appear. On per session, per device.

'use strict';

const carOn = (name) => localStorage.getItem(`tether.car.${name}`) === '1';

// What inline code is said as: a plain word as itself, a path as its last name, "say.go:90" as
// "say.go line 90", "foo()" as "foo", a commit hash as nothing. Anything else is CODE, said once
// per sentence as "the code on screen" (see speakable).
const CODE = '\x01';
function sayCode(c) {
	c = c.trim().replace(/^--?(?=[A-Za-z])/, ''); // a flag by its name
	if (/^(?=.*\d)[0-9a-f]{7,40}$/i.test(c)) return '';
	if (/^[A-Za-z_][\w.]*\(.*\)$/.test(c)) c = c.slice(0, c.indexOf('('));
	const p = c.match(/^((?:[~.\w@-]*\/)*)([\w.@-]*[A-Za-z][\w.@-]*)\/?(?::(\d+)(?:-\d+)?)?$/);
	if (p && p[2].length <= 30) return (p[1].length > 1 ? p[2] : p[1] + p[2]) + (p[3] ? ` line ${p[3]}` : ''); // "/health" stays whole
	return CODE;
}

// What can be said out loud: code is pointed at, never read, and hashes and ids are dropped.
function speakable(text) {
	return text
		.replace(/```[\s\S]*?(```|$)/g, ' Look at the code block on the screen. ')
		.replace(/(^[ \t]*\|.*(\n|$))+/gm, ' There\'s a table on the screen. ')
		.replace(/\[([^\]\n]+)\]\([^)\s]*\)/g, '$1') // a markdown link by its text
		.replace(/\s+(as|is|in|at)\s+`(?=[0-9a-f]*\d)[0-9a-f]{7,40}`/gi, '') // "committed as `abc1234`" is "committed"
		.replace(/`([^`\n]+)`/g, (m, c) => sayCode(c))
		.replace(/\b(the|a|an)\s+(?=\x01)/gi, '')
		.replace(/[^.!?\n]+[.!?]*/g, (s) => { let n = 0; return s.replace(/\x01/g, () => (n++ ? '' : 'the code on screen')); })
		.replace(/(\s*,)+(\s*(and|or)\s*)?(?=\s*[,.!?:;]|\s*$)/gm, '') // what a dropped one left: "for X, Y and Z" was "for the code on screen, , and"
		.replace(/\b[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}\b/gi, '')
		.replace(/\b(?=[0-9a-f]*\d)(?=[0-9a-f]*[a-f])[0-9a-f]{7,64}\b/gi, '') // commit hashes, uuids' parts
		.replace(/\b(toolu|msg|req)_\w+/g, '')
		.replace(/^[ \t]*(#+|>)[ \t]*/gm, '') // markdown headings and quotes
		.replace(/(\w)_(\w)/g, '$1 $2') // snake_case, x86_64
		.replace(/[*_|]|#(?!\d)/g, '') // but "#42" is said "number 42"
		.replace(/\(\s*(see\s*)?\)/gi, '')
		.replace(/\s+([.,?!])(?=\s|$)/g, '$1') // not the dot of ".env"
		.replace(/\s{2,}/g, ' ')
		.trim();
}

// The voice and speed picked in Settings, per device: a phone voice, or the server voice
// (tts.env on the server, see the docs) when one is set up.
const voiceRate = () => +(localStorage.getItem('tether.voice.rate') || 0.95);
const voiceFor = () => {
	const uri = localStorage.getItem('tether.voice');
	return uri ? window.speechSynthesis?.getVoices().find((x) => x.voiceURI === uri) : null;
};
let serverVoice = null; // its name, when the server has one
let serverSTT = false; // the server can transcribe (stt.env, see the docs)
let liveSTT = false; // and may be asked again and again while you talk
const loadServerVoice = () => api('/api/voice/info').then((r) => { serverVoice = r.server ? r.name : null; serverSTT = !!r.stt; liveSTT = !!r.sttLive; if (HANDSFREE) carStarted(); }).catch(() => {});
loadServerVoice();
const useServerVoice = () => serverVoice && localStorage.getItem('tether.voice') === 'server';

// Phone voices say one sentence at a time with a short breath between them; one long utterance runs
// them together. A server voice gets the whole text, since its model paces itself.
const SENTENCE_GAP = 400;
const SERVER_GAP = 120; // a server clip already ends in a little silence
let speechQueue = [];
let speaking = false;
let resetting = false; // the phone is leaving call audio after the mic (see backToMusic): nothing plays meanwhile
let speechGen = 0; // bumped by stopSpeaking, so a clip or timer from before a stop never plays

// Server voice audio plays in one audio element, which a tap unlocks for later (see below).
const carAudio = new Audio();
// On Android Chromium the silent hold loop keeps playing on carAudio and clips play on their own
// element: a short clip replacing the loop makes the browser drop the page's media button session.
const HANDSFREE = handsfreeOK(navigator.userAgent, 'mediaSession' in navigator, 'AudioWorkletNode' in window);
const speechAudio = new Audio();
const speechEl = HANDSFREE ? speechAudio : carAudio; // where clips play
const SILENT_AUDIO = 'data:audio/mp4;base64,AAAAHGZ0eXBNNEEgAAACAE00QSBpc29taXNvMgAAAxNtb292AAAAbG12aGQAAAAAAAAAAAAAAAAAAAPoAAAAyAABAAABAAAAAAAAAAAAAAAAAQAAAAAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAACAAACPXRyYWsAAABcdGtoZAAAAAMAAAAAAAAAAAAAAAEAAAAAAAAAyAAAAAAAAAAAAAAAAQEAAAAAAQAAAAAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAACRlZHRzAAAAHGVsc3QAAAAAAAAAAQAAAMgAAAQAAAEAAAAAAbVtZGlhAAAAIG1kaGQAAAAAAAAAAAAAAAAAAF3AAAAWwFXEAAAAAAAtaGRscgAAAAAAAAAAc291bgAAAAAAAAAAAAAAAFNvdW5kSGFuZGxlcgAAAAFgbWluZgAAABBzbWhkAAAAAAAAAAAAAAAkZGluZgAAABxkcmVmAAAAAAAAAAEAAAAMdXJsIAAAAAEAAAEkc3RibAAAAGpzdHNkAAAAAAAAAAEAAABabXA0YQAAAAAAAAABAAAAAAAAAAAAAQAQAAAAAF3AAAAAAAA2ZXNkcwAAAAADgICAJQABAASAgIAXQBUAAAAAAH0AAAAFRwWAgIAFEwhW5QAGgICAAQIAAAAgc3R0cwAAAAAAAAACAAAABQAABAAAAAABAAACwAAAABxzdHNjAAAAAAAAAAEAAAABAAAABgAAAAEAAAAsc3RzegAAAAAAAAAAAAAABgAAABUAAAAEAAAABAAAAAQAAAAEAAAABAAAABRzdGNvAAAAAAAAAAEAAAM/AAAAGnNncGQBAAAAcm9sbAAAAAIAAAAB//8AAAAcc2JncAAAAAByb2xsAAAAAQAAAAYAAAABAAAAYnVkdGEAAABabWV0YQAAAAAAAAAhaGRscgAAAAAAAAAAbWRpcmFwcGwAAAAAAAAAAAAAAAAtaWxzdAAAACWpdG9vAAAAHWRhdGEAAAABAAAAAExhdmY2MC4xNi4xMDAAAAAIZnJlZQAAADFtZGF03gIATGF2YzYwLjMxLjEwMgACMEAOARggBwEYIAcBGCAHARggBwEYIAc=';

// Debug log for the steering wheel controls, sent to the server (see handleCarLog) while they're on,
// since what a phone's audio does can't be seen from anywhere else.
const carLogBuf = [];
function clog(...a) {
	if (localStorage.getItem('tether.car.wheel') !== '1') return;
	const d = new Date();
	carLogBuf.push(`${d.toTimeString().slice(0, 8)}.${String(d.getMilliseconds()).padStart(3, '0')} ${a.join(' ')}`);
}
function flushCarLog() {
	if (!carLogBuf.length) return;
	fetch('/api/carlog', { method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ lines: carLogBuf.splice(0) }) }).catch(() => {});
}
setInterval(flushCarLog, 2000);
document.addEventListener('visibilitychange', () => { clog('page', document.visibilityState); flushCarLog(); });
window.addEventListener('focus', () => clog('page focus'));
window.addEventListener('blur', () => clog('page blur'));
for (const ev of ['play', 'playing', 'pause', 'ended', 'error', 'stalled', 'waiting', 'emptied', 'suspend']) {
	carAudio.addEventListener(ev, () => clog('audio', ev, carAudio.loop ? 'silent' : 'clip', `t=${carAudio.currentTime.toFixed(1)}`, carAudio.error ? `err=${carAudio.error.code}` : ''));
}
if (HANDSFREE) {
	for (const ev of ['play', 'playing', 'pause', 'ended', 'error', 'stalled', 'waiting', 'emptied', 'suspend']) {
		speechAudio.addEventListener(ev, () => clog('speech', ev, `t=${speechAudio.currentTime.toFixed(1)}`, speechAudio.error ? `err=${speechAudio.error.code}` : ''));
	}
}
clog('load', navigator.userAgent.replace(/.*(iPhone OS [\d_]+|Android [\d.]+).*/, '$1'), `mediaSession=${'mediaSession' in navigator}`, `audioSession=${navigator.audioSession ? navigator.audioSession.type : 'none'}`);

// Browsers only let a page make sound after a tap. Car mode stays on across reloads, so the first
// tap anywhere after one unlocks the speech voice and the audio element for later.
let carUnlocked = false;
function unlockSpeech() {
	if (!carAudio.src || carAudio.ended || carAudio.paused) { carAudio.src = SILENT_AUDIO; carAudio.play().catch(() => {}); }
	if (HANDSFREE && (!speechAudio.src || speechAudio.ended || speechAudio.paused)) { speechAudio.src = SILENT_AUDIO; speechAudio.play().catch(() => {}); }
	if ('speechSynthesis' in window) speechSynthesis.speak(new SpeechSynthesisUtterance(''));
}
document.addEventListener('pointerdown', () => { if (!carUnlocked) { carUnlocked = true; unlockSpeech(); wheelHold(); } }, { passive: true });

// Short tone cues on the speech element (never the hold loop). Blob URLs are built once per kind.
const cueUrls = {};
function playCue(kind) {
	return new Promise((resolve) => {
		let done = false;
		const finish = (how) => { if (done) return; done = true; clearTimeout(timer); speechAudio.removeEventListener('ended', finish); clog('cue', kind, 'end', typeof how === 'string' ? how : ''); resolve(); };
		const timer = setTimeout(() => finish('(timer)'), 600);
		try {
			if (!cueUrls[kind]) cueUrls[kind] = URL.createObjectURL(new Blob([cueWav(kind)], { type: 'audio/wav' }));
			clog('cue', kind, 'start');
			speechAudio.addEventListener('ended', finish);
			speechAudio.src = cueUrls[kind];
			speechAudio.play().catch((x) => { clog('cue play failed', kind, x.name); finish('(failed)'); });
		} catch (x) { clog('cue failed', kind, x.message); finish('(failed)'); }
	});
}

function speak(text) {
	if (!text) return;
	const said = speakable(text);
	if (!said) return;
	if (useServerVoice()) speechQueue.push({ text: said, server: true });
	else speechQueue.push({ text: said, phone: true }); // spelled for speaking and cut into sentences when its turn comes
	if (!speaking && !listening && !resetting) speakNext(); // never over the open mic: it would hear itself, nor while the phone leaves call audio
}

// Summary parts for the server voice, as the server cut them: it may already be making their clips.
function sayParts(parts) {
	speechQueue.push(...parts.map((text) => ({ text, server: true })));
	if (!speaking && !listening && !resetting) speakNext();
}

const DONE_CUES = ["Alright, that's done.", "Okay, Claude's finished.", "That one's finished."]; // a voice rushes a one-word line

let speechNow = null; // the item being said
async function speakNext() {
	const item = speechQueue.shift();
	speechNow = item || null;
	if (!item) { speaking = false; wheelHold(); return; }
	speaking = true;
	carScreen(item.line || item.text);
	if (item.narr && !speechQueue.some((x) => x.narr)) narrStarted = Date.now(); // the line itself, not the skip before it
	const gen = speechGen;
	const next = (gap) => () => { if (gen === speechGen) setTimeout(() => gen === speechGen && speakNext(), gap); };
	if (item.clip) { // a server voice clip kept in memory (see keepClips)
		speechEl.loop = false;
		speechEl.src = item.clip;
		speechEl.playbackRate = voiceRate() / 0.95;
		speechEl.onended = speechEl.onerror = next(SERVER_GAP);
		speechEl.play().catch(next(0));
		return;
	}
	if (item.server) {
		try {
			const url = `/api/voice?${new URLSearchParams({ text: item.text })}`;
			const res = await fetch(url, { signal: AbortSignal.timeout(20000) }); // made first, so the player's own requests hit the server's cache
			if (gen !== speechGen) return; // stopped while the clip was made
			if (!res.ok) throw new Error(`HTTP ${res.status}`);
			speechEl.loop = false;
			speechEl.src = url;
			speechEl.playbackRate = voiceRate() / 0.95;
			speechEl.onended = speechEl.onerror = next(SERVER_GAP);
			await speechEl.play();
			return;
		} catch {
			// the server voice failed: the phone's voice says it instead
			speechEl.onended = speechEl.onerror = null;
			if (gen !== speechGen) return;
		}
	}
	if (item.phone) {
		// the server spells it the way it's said ("Python3" "Python three", "e.g." "for example"),
		// then each sentence is said on its own with a short breath between them
		let text = item.text;
		try { text = (await (await fetch(`/api/say?${new URLSearchParams({ text })}`, { signal: AbortSignal.timeout(3000) })).json()).text || text; } catch {} // as written if the server can't
		if (gen !== speechGen) return;
		const sentences = (text.match(/[^.!?]+[.!?]+["')\]]*|[^.!?]+$/g) || [text]).map((x) => x.trim()).filter(Boolean);
		speechQueue.unshift(...sentences.map((x) => ({ text: x, narr: item.narr })));
		speaking = false;
		speakNext();
		return;
	}
	if (!window.speechSynthesis) { next(0)(); return; }
	const u = new SpeechSynthesisUtterance(item.text);
	u.rate = voiceRate();
	const voice = voiceFor();
	if (voice) { u.voice = voice; u.lang = voice.lang; }
	u.onend = u.onerror = next(SENTENCE_GAP);
	speechSynthesis.speak(u);
}

// Narrate while working (Settings, per device): the first sentence of Claude's newest thinking or
// mid-turn note, at most one every NARRATE_GAP and only when nothing else is being said, so it never
// falls behind. A prompt, a question or the end of the turn cuts it off.
const narrateOn = () => localStorage.getItem('tether.car.narrate') === '1';
const NARRATE_GAP = 15000;
const NARRATE_MIN_PLAY = 3000; // a line plays this long before newer thinking can skip past it
const SKIP_LINE = 'Yada yada yada.'; // said when narration skips ahead, so it isn't a bare cut-off
let narrStarted = 0; // when the narration playing now began

// When newer thinking comes in while a narration line still plays, it skips ahead: SKIP_LINE, then
// the newest line, instead of waiting for the old one to finish.
function narrate(car, events) {
	const e = events.findLast((x) => x.k === 'thinking' || x.k === 'text');
	if (e) car.narration = e.text;
	if (!car.narration || listening || resetting) return;
	const busy = speaking || speechQueue.length > 0;
	const skip = busy && !!e && speechNow?.narr && speechQueue.every((x) => x.narr) && Date.now() - narrStarted >= NARRATE_MIN_PLAY;
	if (busy ? !skip : Date.now() - (car.narratedAt || 0) < NARRATE_GAP) return;
	const said = speakable(car.narration).match(/^.*?[.!?](?=\s|$)|^.+/s)?.[0].split(/\s+/).slice(0, 30).join(' ');
	car.narration = '';
	if (!said || said.split(' ').length < 3) return;
	car.narratedAt = Date.now();
	const item = useServerVoice() ? { text: said, server: true, narr: true } : { text: said, phone: true, narr: true };
	if (skip) {
		stopSpeaking();
		speechQueue = [{ ...lineItem(SKIP_LINE), narr: true }, item];
	} else speechQueue.push(item);
	speakNext();
}

// Drops narration that's queued or playing, so what comes next is heard at once.
function cutNarration() {
	speechQueue = speechQueue.filter((x) => !x.narr);
	if (speechNow?.narr) {
		const rest = speechQueue;
		stopSpeaking();
		speechQueue = rest;
		if (rest.length && !listening && !resetting) speakNext();
	}
}

// Steering wheel controls (Settings, per device): the car's next and previous track buttons, and
// play/pause, reach tether through the Media Session API, and the car's screen shows what's said as
// the track title. Both need tether to own the phone's "now playing", so while car mode is open it
// plays silence on a loop, which pauses other music. The hang-up button is a phone call control,
// which web pages never get.
const wheelOn = () => localStorage.getItem('tether.car.wheel') === '1' && 'mediaSession' in navigator;
const wheelActive = () => wheelOn() && !!view && carOn(view.name) && $('view').classList.contains('car');

// Keeps the now-playing slot while nothing is said, or lets it go when car mode or the setting is off.
function wheelHold() {
	if (!wheelActive()) {
		if (carAudio.loop) { clog('hold: release'); carAudio.loop = false; carAudio.pause(); }
		if ('mediaSession' in navigator && navigator.mediaSession.metadata) navigator.mediaSession.metadata = null;
		return;
	}
	if (resetting) return; // backToMusic starts it again
	if (speaking && !HANDSFREE) return; // hands-free: clips play on their own element, so the hold loop goes on under them
	if (!listening) audioMode('playback');
	if (!carAudio.loop || carAudio.paused) { // after a reload this waits for the first tap, like all car mode sound
		if (!carAudio.loop || !carAudio.src.endsWith('/silence.mp3')) carAudio.src = '/silence.mp3'; // 30s: phones don't treat a clip of a fraction of a second as media
		carAudio.loop = true;
		carAudio.onended = carAudio.onerror = null;
		clog('hold: start silent track', `paused=${carAudio.paused}`);
		carAudio.play().then(() => clog('hold: started'), (x) => clog('hold: play failed', x.name, x.message));
	}
	navigator.mediaSession.playbackState = 'playing';
	if (listening || speaking) return; // the screen shows what you're saying, or what's being said
	const s = live.find((x) => x.name === view.name);
	carScreen(s ? s.title || s.project || view.name : view.name);
}

// The car's screen: line as the track title, the project and state as the artist.
function carScreen(line) {
	if (!wheelActive() || !line) return;
	const s = live.find((x) => x.name === view.name);
	const title = line.replace(/\s+/g, ' ').slice(0, 160), artist = `${s?.project || 'tether'} · ${STATE_LABEL[s?.state] || 'car mode'}`;
	const m = navigator.mediaSession.metadata;
	if (m && m.title === title && m.artist === artist) return; // unchanged: some car screens flicker on every update
	navigator.mediaSession.metadata = new MediaMetadata({ title, artist, album: 'tether', artwork: [{ src: '/icons/icon-512.png', sizes: '512x512', type: 'image/png' }] });
}

// Next track: talk; it sends once you stop (see quietSoon). Previous track: say again.
// iOS ignores handlers set before the audio became "now playing", and drops them whenever its audio
// session restarts (the mic switches it to call audio and back), so they're set again on every
// "playing". Seek handlers stay null: with them iOS shows ±10s buttons in place of next and previous.
function wheelButtons() {
	if (!('mediaSession' in navigator)) return;
	for (const a of ['seekbackward', 'seekforward']) {
		try { navigator.mediaSession.setActionHandler(a, null); } catch { /* not offered here */ }
	}
	const act = (fn, name) => () => {
		clog('button', name, `active=${wheelActive()}`, `listening=${!!listening}`, `speaking=${speaking}`);
		if (wheelActive()) fn();
	};
	navigator.mediaSession.setActionHandler('nexttrack', act(() => {
		if (listening) { sendAfter = true; listening.stop(); return; } // if the car does send it while the mic is open
		if ($('car-mic').disabled) return; // still turning the last one into words
		setCarText('');
		autoSend = true;
		listen(true);
	}, 'next'));
	navigator.mediaSession.setActionHandler('previoustrack', act(() => {
		if (HANDSFREE && listening?.cancel) { listening.cancel(); return; } // hands-free: a triple press while listening throws it away
		$('car-again').click();
	}, 'previous'));
	// Cars send play and pause by themselves whenever the phone switches between call audio (mic open)
	// and music, so they only keep the silent track going; acting on them cancelled the mic just opened.
	navigator.mediaSession.setActionHandler('play', act(() => (resetting ? endReset() : wheelHold()), 'play'));
	navigator.mediaSession.setActionHandler('pause', act(() => (resetting ? endReset() : wheelHold()), 'pause'));
}

function stopSpeaking() {
	speechGen++;
	speechQueue = [];
	speaking = false;
	if (!speechEl.loop) speechEl.pause(); // the silent track keeps playing: restarting it unsettles the phone's now playing
	speechEl.onended = speechEl.onerror = null;
	wheelHold();
	window.speechSynthesis?.cancel();
}

// Settings: the voices the browser offers, and the speed. Some browsers fill the
// list in late, so it is asked for again a few times.
const voicePick = $('voice-pick'), voiceRow = $('voice-row'), voiceNote = $('voice-note'), rateSlider = $('voice-rate'), rateValue = $('voice-rate-val'); // settings.js moves them into the Voice card
function renderVoices(tries = 0) {
	const voices = 'speechSynthesis' in window ? speechSynthesis.getVoices().filter((x) => /^en/i.test(x.lang)).sort((a, b) => a.name.localeCompare(b.name)) : [];
	if (!voices.length && tries < 8 && 'speechSynthesis' in window) setTimeout(() => renderVoices(tries + 1), 250);
	const cur = localStorage.getItem('tether.voice') || '';
	const opts = [new Option('Default voice', '')];
	opts.push(...voices.map((x) => new Option(`${x.name}${/premium/i.test(x.voiceURI) ? ' (Premium)' : /enhanced/i.test(x.voiceURI) ? ' (Enhanced)' : ''} · ${x.lang}`, x.voiceURI, false, !!cur && x.voiceURI === cur)));
	voicePick.replaceChildren(...opts);
	voiceRow.hidden = opts.length < 2;
	voiceNote.hidden = opts.length > 1;
	voiceNote.textContent = 'This browser offers tether no voices to choose from, so car mode uses its default voice.';
	$('narrate-on').checked = narrateOn();
	$('wheel-on').checked = localStorage.getItem('tether.car.wheel') === '1';
	$('wheel-row').hidden = !('mediaSession' in navigator);
	$('detector-row').hidden = !(HANDSFREE && serverSTT); // only hands-free listening has a detector
	for (const r of document.querySelectorAll('input[name=detector]')) r.checked = r.value === detectorMode();
	rateSlider.value = voiceRate();
	rateValue.textContent = `${voiceRate().toFixed(2)}×`;
}
if ('speechSynthesis' in window) speechSynthesis.onvoiceschanged = () => { if (!$('settings').hidden) renderVoices(); };
voicePick.onchange = (e) => { e.target.value ? localStorage.setItem('tether.voice', e.target.value) : localStorage.removeItem('tether.voice'); renderVoices(8); };
rateSlider.oninput = (e) => { localStorage.setItem('tether.voice.rate', e.target.value); renderVoices(8); };
if (wheelOn()) wheelButtons(); // with the setting off the phone's own play and pause stay in charge
carAudio.addEventListener('playing', () => { if (wheelOn()) { wheelButtons(); clog('handlers set again'); } });
$('wheel-on').onchange = (e) => {
	e.target.checked ? localStorage.setItem('tether.car.wheel', '1') : localStorage.removeItem('tether.car.wheel');
	if (e.target.checked) wheelButtons();
	else if ('mediaSession' in navigator) {
		for (const a of ['nexttrack', 'previoustrack', 'play', 'pause']) navigator.mediaSession.setActionHandler(a, null);
	}
	wheelHold(); // this change event is a tap, so the silent loop may start now
};
for (const r of document.querySelectorAll('input[name=detector]')) r.onchange = () => localStorage.setItem('tether.car.detector', r.value);
$('narrate-on').onchange = (e) => (e.target.checked ? localStorage.setItem('tether.car.narrate', '1') : localStorage.removeItem('tether.car.narrate'));
const testVoice = () => { stopSpeaking(); unlockSpeech(); speak('Claude finished. I fixed the bug and the tests pass. The diff is on the screen if you want a look.'); };

const CAR_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="2.2"/><path d="M3.3 10.5Q7 9.5 9.9 11.2M20.7 10.5Q17 9.5 14.1 11.2M12 14.2V21"/></svg>';

function carMenu() {
	const on = view && carOn(view.name);
	const label = on ? 'Turn off car mode' : 'Car mode';
	$('car-item').innerHTML = CAR_SVG + `<span class="label">${label}</span>`;
	$('car-item').classList.toggle('on', !!on);
	$('car-item').title = label;
}

// The panel in place of the compose bar: a big mic, what was heard in large text (tap it to edit
// with the keyboard), clear and send. The browser's own recognition is used first; when it fails
// and the server can transcribe, recordings go there instead for the rest of the visit.
const Recognition = window.SpeechRecognition || window.webkitSpeechRecognition;
const MIC = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3a3 3 0 0 0-3 3v6a3 3 0 0 0 6 0V6a3 3 0 0 0-3-3zM5 11a7 7 0 0 0 14 0M12 18v3"/></svg>';
const MIC_STOP = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="7" y="7" width="10" height="10" rx="2"/></svg>';
let browserSTT = !!Recognition;
let listening = null; // { stop } while the mic is on
let sendAfter = false; // Send was tapped while listening: send once the words are in

function carPanel() {
	const on = !!view && carOn(view.name);
	const was = $('view').classList.contains('car');
	$('view').classList.toggle('car', on);
	carMenu(); // the desktop toolbar shows it without opening the menu
	if (!on && listening) listening.cancel ? listening.cancel('carOff') : listening.stop(); // hands-free: dropped, not sent
	if (!on) growCompose(); // back from hidden: size it to its text
	if (HANDSFREE) { // the screen stays on while car mode is (see keepAwake), then the 5-minute rule again
		if (on) { carAwake = true; keepAwake(); } else if (carAwake) { carAwake = false; keepAwake(); }
		if (on && !was) carStarted();
	}
	wheelHold();
}

// Hands-free car mode just came on (or the server said it can transcribe): show the mic chip, and fetch
// the speech model ahead of the first listen so Auto has it ready (see prefetchVAD).
function carStarted() {
	$('car-microw').hidden = !serverSTT; // hands-free listening needs the server to transcribe
	if (!serverSTT || !view || !carOn(view.name)) return;
	micChip();
	if (detectorMode() === 'auto') prefetchVAD();
}

function micState(busy) {
	const mic = $('car-mic');
	mic.className = `car-mic${listening ? ' on' : ''}${busy ? ' busy' : ''}`;
	mic.innerHTML = listening ? MIC_STOP : MIC;
	mic.disabled = !!busy;
	mic.title = listening ? 'Stop' : 'Talk';
	mic.setAttribute('aria-label', mic.title);
}

// Leaving a session: stop talking and listening, and drop what was heard, so none of it carries
// over to the next session.
function carLeave() {
	stopSpeaking();
	sendAfter = false;
	if (listening) listening.cancel ? listening.cancel('carOff') : listening.stop();
	carAwake = false; // the next session's screen goes back to the 5-minute rule until its car mode is on
	setCarText('');
	$('view').classList.remove('car');
	wheelHold();
}

function setCarText(text) {
	$('car-text').value = text;
	if (listening && text) carScreen(`You: ${text.slice(-120)}`);
	carHint();
	renderCarView();
}

// What was heard: the last four lines large, earlier ones above them smaller, kept scrolled to the end.
// Only whole lines move to the small text, so words don't jump between sizes as they come in. A tap
// switches to the plain text box to edit with the keyboard.
const CAR_BIG = 4; // lines kept large
let carSplit = 0; // words before this are in the small text
function renderCarView() {
	const box = $('car-view');
	const words = $('car-text').value.trim().split(/\s+/).filter(Boolean);
	if (carSplit > words.length) carSplit = 0;
	if (!words.length) { box.replaceChildren(el('span', 'car-empty', 'Tap the mic and talk')); return; }
	const fill = () => {
		const now = el('span', 'car-new');
		now.append(...words.slice(carSplit).map((w) => el('span', null, `${w} `)));
		box.replaceChildren(...(carSplit ? [el('span', 'car-old', words.slice(0, carSplit).join(' '))] : []), now);
		return now;
	};
	const tops = [...fill().children].map((x) => x.offsetTop);
	const lines = [...new Set(tops)];
	if (lines.length > CAR_BIG) { carSplit += tops.indexOf(lines[lines.length - CAR_BIG]); fill(); }
	box.scrollTop = box.scrollHeight;
}

function growCarText() {
	const t = $('car-text');
	t.style.height = 'auto';
	t.style.height = `${t.scrollHeight}px`;
}

// Talking again after a stop starts a new sentence.
const joinWords = (a, b) => (!a || !b ? a || b : `${/[.!?,;:]$/.test(a) ? a : `${a}.`} ${b[0].toUpperCase()}${b.slice(1)}`);

// After listening: speak what waited, show the answer it would pick, or send if asked to.
// iPhones keep a page that used the mic in phone-call audio, which a car shows as a call and which
// takes the car's music buttons away. Safari 17's Audio Session API switches it: call audio only
// while the mic is open, music otherwise.
function audioMode(type) {
	if (!navigator.audioSession || navigator.audioSession.type === type) return false;
	clog('audioMode', navigator.audioSession.type, '->', type);
	navigator.audioSession.type = type;
	return true;
}

// A mic opened from the steering wheel sends on its own once you stop talking: while the mic is open
// the car is in call mode and sends no music buttons, so a second press can't reach tether.
const QUIET_SEND = 2000; // this long after your last word
const NO_WORDS = 10000; // and gives up, sending nothing, if you say nothing this long
let autoSend = false;
let quietTimer = 0;
// After the mic, the phone stays in call audio (the car shows a call and sends no music buttons) as
// long as any of tether's audio keeps playing: a new audio type only applies when the phone's audio
// starts afresh. So everything stops for a moment, then the silent track starts again as music,
// with the handlers and now playing set again, since the restart drops them.
function backToMusic() {
	audioMode('playback');
	if (!wheelActive()) return;
	resetting = true;
	holdSpeech(); // a line playing now waits for the switch instead of hanging paused
	if (HANDSFREE) speechEl.pause(); // the hold loop stays up: pausing it drops the media button session
	else carAudio.pause();
	clog('back to music: audio stopped');
	clearTimeout(resetTimer);
	resetTimer = setTimeout(endReset, 1200);
}

// The line being said goes back to the front of the queue, to be said again from its start.
function holdSpeech() {
	if (!speaking) return;
	if (speechNow) speechQueue.unshift(speechNow);
	speechGen++;
	speaking = false;
	speechEl.onended = speechEl.onerror = null;
	window.speechSynthesis?.cancel();
}

// The end of backToMusic: the silent track plays again as music. Also run at once when the car says
// play meanwhile: an app that doesn't play when the car asks stops getting the car's buttons.
let resetTimer = 0;
function endReset() {
	clearTimeout(resetTimer);
	if (!resetting) return;
	resetting = false;
	if (!wheelActive() || listening) return;
	audioMode('playback');
	wheelButtons();
	if ('mediaSession' in navigator) navigator.mediaSession.metadata = null; // so carScreen sets it afresh
	wheelHold();
	clog('back to music: silent track again');
	if (speechQueue.length && !speaking) speakNext(); // what waited for the switch
}

// The phone pauses the silent track on its own (call audio for the mic, another app's sound): start it
// again, or the car's buttons go back to the phone instead of tether.
carAudio.addEventListener('pause', () => { if (carAudio.loop && !resetting) setTimeout(wheelHold, 800); });
function quietSoon(words) {
	if (!autoSend) return;
	clearTimeout(quietTimer);
	quietTimer = setTimeout(() => {
		clog('quiet timer', words ? 'send' : 'no words', `listening=${!!listening}`);
		if (!listening) return;
		sendAfter = words;
		listening.stop();
	}, words ? QUIET_SEND : NO_WORDS);
}

function heard() {
	clog('mic heard', `send=${sendAfter}`, `chars=${$('car-text').value.length}`);
	listening = null;
	autoSend = false;
	clearTimeout(quietTimer);
	backToMusic();
	micState();
	carHint();
	if (sendAfter) { sendAfter = false; carSend(); }
	if (speechQueue.length && !speaking && !resetting) speakNext();
}

// fromWheel: started by the car's next track button. With a transcription server it records with the
// phone's own mic: the phone's speech recognition always uses the car's mic, which puts the car in
// call mode, and a car in call mode sends no more music buttons.
function listen(fromWheel = false) {
	if (HANDSFREE && serverSTT) { listenHandsfree(fromWheel ? 'wheel' : 'tap'); return; } // a tap sends on its own too
	clog('mic listen', fromWheel && serverSTT ? 'server, own mic' : browserSTT ? 'phone' : serverSTT ? 'server' : 'none', `autoSend=${autoSend}`);
	stopSpeaking();
	if (!browserSTT && !serverSTT) { autoSend = false; toast('This browser can\'t listen here. Tap the text and use the keyboard\'s mic.'); return; }
	audioMode('play-and-record');
	// started right away, inside the tap: iOS only lets a page listen from a tap, and a delay loses it.
	// When the switch to call audio aborts the first try, listenBrowser starts again on its own.
	if (fromWheel && serverSTT) listenServer(true);
	else if (browserSTT) listenBrowser();
	else if (serverSTT) listenServer();
}

function listenBrowser(retried = false) {
	const rec = new Recognition();
	rec.continuous = true;
	rec.interimResults = true;
	rec.lang = navigator.language || 'en-US';
	const before = $('car-text').value.trim(), started = Date.now();
	let got = false, failed = '', aborted = false, stopped = false, ended = false;
	let heardText = '';
	rec.onresult = (e) => {
		if (ended) return; // after the watchdog finished it: already sent or dropped
		if (!got) clog('rec first words', `${Date.now() - started}ms`, `final=${e.results[e.results.length - 1]?.isFinal}`);
		got = true;
		const text = [...e.results].map((r) => r[0].transcript).join('').trim();
		setCarText(joinWords(before, text));
		if (text !== heardText) { heardText = text; quietSoon(true); } // iOS repeats the same words while you're quiet, which kept the quiet timer from ever running out
	};
	rec.onerror = (e) => {
		clog('rec error', e.error);
		if (e.error === 'aborted') aborted = true;
		else if (e.error !== 'no-speech') failed = e.error;
		setTimeout(finish, 800); // iOS doesn't always follow an error with "end", which left the mic stuck open
	};
	function finish() {
		if (ended) return;
		ended = true;
		try { rec.abort(); } catch { /* already over */ }
		clog('rec end', `got=${got}`, `failed=${failed}`, document.visibilityState);
		// the first recognition after the switch to call audio is often aborted by iOS before it hears
		// anything (the first mic of a visit picked up nothing): start again, once, as if nothing happened
		if (aborted && !got && !stopped && !retried && listening) { clog('rec retry'); listenBrowser(true); return; }
		if (autoSend && got && !stopped) sendAfter = true; // iOS ended it on its own after you spoke: a steering wheel mic still sends
		// iOS sometimes listens and never returns words, mostly after audio played. With the phone
		// locked it can't listen at all, which says nothing about the browser's recognition.
		const hidden = document.visibilityState !== 'visible';
		// only iPhones get the silent-recognizer bug; elsewhere no words just means you hadn't spoken yet,
		// and switching would lose the words shown as you talk for the rest of the visit
		const ios = /iPhone|iPad|iPod/.test(navigator.userAgent) || (/Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1);
		if (!hidden && (failed || (ios && !got && Date.now() - started > 2500)) && serverSTT) {
			browserSTT = false;
			sendAfter = false;
			toast('Didn\'t catch that. Switched to server transcription: tap the mic and say it again.');
		} else if (failed && !hidden) toast(/not-allowed|service/.test(failed) ? 'The microphone or speech recognition is blocked' : `Speech recognition failed: ${failed}`);
		heard();
	}
	rec.onend = finish;
	try { rec.start(); } catch (x) { // e.g. Firefox with its AI features blocked in Settings
		clog('rec start threw', x.name, x.message);
		browserSTT = false;
		if (serverSTT) {
			// the words then only show once you stop: say why, since it's a setting away
			if (/AI settings/i.test(x.message)) toast('Words show only after you stop: allow speech recognition in this browser\'s AI settings to see them as you talk.', 8000);
			listenServer();
		} else {
			toast(/AI settings/i.test(x.message) ? 'Speech recognition is turned off in this browser\'s AI settings. Allow it there, or tap the text and type.' : `Speech recognition failed: ${x.message}`);
			sendAfter = false;
			heard(); // ends the mic, a retry's included, and goes back to music
		}
		return;
	}
	listening = { stop: () => { stopped = true; try { rec.stop(); } catch { /* already over */ } setTimeout(finish, 1500); } }; // "end" may never come
	micState();
	quietSoon(false);
}

// The iPhone's own mic as a getUserMedia constraint, or any mic where there's no such choice. Mic
// names only show once the mic is allowed, so it asks for any mic once first if needed.
async function phoneMic() {
	const inputs = async () => (await navigator.mediaDevices.enumerateDevices()).filter((d) => d.kind === 'audioinput');
	let ins = await inputs();
	if (!ins.some((d) => d.label)) {
		(await navigator.mediaDevices.getUserMedia({ audio: true })).getTracks().forEach((t) => t.stop());
		ins = await inputs();
	}
	const phone = ins.find((d) => /iphone|built-in/i.test(d.label));
	clog('mic inputs', ins.map((d) => d.label).join(' | '), '->', phone?.label || 'default');
	return phone ? { deviceId: { exact: phone.deviceId } } : true;
}

// Shows the words of a recording while it's still going, so you can check them: a second, small
// recording of the same mic is transcribed, as far as it got, every 2 seconds. What's sent is still the whole
// recording, once you stop. Returns what ends it.
const LIVE_MAX = 3 * 60e3;
function showWhileTalking(stream, type, v, before) {
	let over = !liveSTT, busy = false, rec;
	const parts = [], started = Date.now();
	if (over) return () => {};
	try {
		rec = new MediaRecorder(stream, { ...(type ? { mimeType: type } : {}), audioBitsPerSecond: 32000 });
		rec.ondataavailable = async (e) => {
			if (e.data.size) parts.push(e.data);
			if (over || busy || !e.data.size || Date.now() - started > LIVE_MAX) return;
			busy = true; // a slow server is asked less often, with more to go on
			try {
				const text = await transcribed(parts, rec.mimeType, 10000);
				if (!over && view === v && text) setCarText(joinWords(before, text));
				clog('live words', `${Date.now() - started}ms`, `chars=${text.length}`);
			} catch (x) { clog('live words', x.message.slice(0, 80)); } // the next one, or the whole recording at the end
			busy = false;
		};
		rec.start(2000);
	} catch (x) { clog('live words', x.name); over = true; }
	return () => { over = true; try { rec.stop(); } catch { /* already over */ } };
}

async function transcribed(parts, type, wait) {
	const ext = /mp4/.test(type) ? 'mp4' : /ogg/.test(type) ? 'ogg' : 'webm';
	return (await upload(`/api/transcribe?ext=${ext}`, new Blob(parts, { type }), undefined, wait)).text;
}

// Recordings made without a connection, oldest first: turned into words once it's back, and sent if
// that was what they were for. Only while the app is open.
const unheard = [];
const KEPT_LINE = "I kept what you said. I'll pass it on when the signal is back.";
let hearing = false;
async function hearLater() {
	if (hearing || listening || !unheard.length) return;
	hearing = true;
	try {
		while (unheard.length && !listening) {
			const clip = unheard[0];
			let text = '';
			try { text = await transcribed(clip.parts, clip.type, 60000); } catch (x) {
				if (x.offline) return;
				toast(x.message);
			}
			unheard.shift();
			if (!text) continue;
			if (view?.name !== clip.name || !carOn(clip.name)) { // you're elsewhere: into that session's message box
				if (view?.name === clip.name) { $('compose-input').value = joinWords($('compose-input').value.trim(), text); saveDraft(); growCompose(); }
				else localStorage.setItem(draftKey(clip.name), joinWords((localStorage.getItem(draftKey(clip.name)) || '').trim(), text));
				toast('What you said while offline is in the message box');
				continue;
			}
			setCarText(joinWords($('car-text').value.trim(), text));
			if (clip.send) carSend();
		}
	} finally {
		hearing = false;
		carHint();
	}
}

async function listenServer(ownMic = false) {
	// listening while the mic permission is asked for, so a second tap or car mode going off stops it
	let cancelled = false;
	const v = view;
	const mine = { stop: () => { cancelled = true; heard(); } };
	listening = mine;
	micState();
	let stream;
	try { stream = await navigator.mediaDevices.getUserMedia({ audio: ownMic ? await phoneMic() : true }); } catch {
		if (!cancelled) { toast('The microphone is blocked'); heard(); }
		return;
	}
	if (cancelled) { stream.getTracks().forEach((t) => t.stop()); return; }
	const type = ['audio/mp4', 'audio/webm', 'audio/ogg'].find((t) => MediaRecorder.isTypeSupported(t));
	const rec = new MediaRecorder(stream, type ? { mimeType: type } : undefined);
	const parts = [], before = $('car-text').value.trim();
	let endLive = () => {};
	rec.ondataavailable = (e) => parts.push(e.data);
	rec.onstop = async () => {
		endLive();
		stream.getTracks().forEach((t) => t.stop());
		listening = null;
		micState(true);
		let kept = false;
		try {
			const text = await transcribed(parts, rec.mimeType, 60000);
			if (view === v) setCarText(joinWords(before, text)); // not into another session
		} catch (x) {
			kept = !!x.offline;
			if (kept) unheard.push({ name: v.name, parts, type: rec.mimeType, send: sendAfter });
			else toast(x.message);
			sendAfter = false;
		}
		heard();
		if (kept && !carLine(KEPT_LINE)) toast(KEPT_LINE);
	};
	rec.start();
	endLive = showWhileTalking(stream, type, v, before);
	mine.stop = () => rec.stop();
	if (autoSend) quietByLevel(stream, rec);
}

// For server transcription words come late or not until the end, so quiet is told from the mic's level:
// the first moment sets the room's noise, and talking is clearly louder than that.
function quietByLevel(stream, rec) {
	const ctx = new AudioContext();
	ctx.resume().catch(() => {}); // started from a car button, not a tap, it may begin suspended
	const an = ctx.createAnalyser();
	ctx.createMediaStreamSource(stream).connect(an);
	const buf = new Float32Array(an.fftSize);
	const started = Date.now();
	let floor = 0, spoke = 0, last = 0;
	const tick = setInterval(() => {
		if (rec.state !== 'recording') { clearInterval(tick); ctx.close(); return; }
		an.getFloatTimeDomainData(buf);
		const rms = Math.sqrt(buf.reduce((a, x) => a + x * x, 0) / buf.length);
		const t = Date.now() - started;
		if (t < 300) { floor = Math.max(floor, rms); return; }
		if (rms > Math.max(floor * 3, 0.01)) { spoke = spoke || t; last = t; }
		if ((spoke && t - last > QUIET_SEND) || (!spoke && t > NO_WORDS)) {
			clearInterval(tick);
			sendAfter = !!spoke;
			rec.stop();
		}
	}, 100);
}

// Hands-free listening (Android Chromium with a transcription server), for the steering wheel and the
// mic tap alike: a cue says the mic is open, a detector on the voice band of the mic tells when you
// stopped talking, and what you said sends on its own with a cue, or is dropped with another when it
// was nothing or junk. A press or a tap on the mic sends at once; a triple press throws it away. The
// hold loop keeps playing throughout, so the buttons keep reaching tether.

// The mic to record from. The phone's voice processing is asked for by name (it's Chromium's default
// anyway), so what Whisper gets doesn't depend on the browser.
async function micConstraints() {
	const c = { noiseSuppression: true, autoGainControl: true, echoCancellation: true };
	const pick = pickMic(await micInputs(!!savedMic()), savedMic());
	clog('mic ->', pick.label + (pick.missing ? ' (saved mic missing)' : ''));
	if (pick.deviceId) c.deviceId = { exact: pick.deviceId };
	return c;
}

// The chosen mic, kept as {id, label}. Ids rotate, so the label is what finds it again (see pickMic).
function savedMic() {
	try { const m = JSON.parse(localStorage.getItem('tether.car.mic')); return m && typeof m.label === 'string' ? m : null; } catch { return null; }
}

// The audio inputs. Names only show once the mic is allowed, so with allowAsk it asks for any mic once.
async function micInputs(allowAsk) {
	const inputs = async () => (await navigator.mediaDevices.enumerateDevices()).filter((d) => d.kind === 'audioinput');
	try {
		let ins = await inputs();
		if (allowAsk && !ins.some((d) => d.label)) {
			(await navigator.mediaDevices.getUserMedia({ audio: true })).getTracks().forEach((t) => t.stop());
			ins = await inputs();
		}
		clog('mic inputs', ins.map((d) => d.label).join(' | '));
		return ins.filter((d) => d.label);
	} catch { return []; }
}

// The chip beside the big mic: shows the mic car mode listens with, and a tap moves to the next one.
// Looked up when car mode comes on, on a tap and when a mic comes or goes; only the newest lookup shows.
let micChipSeq = 0;
async function micChip() {
	if (!HANDSFREE || !serverSTT) return;
	const seq = ++micChipSeq;
	const saved = savedMic();
	const pick = pickMic(await micInputs(false), saved);
	if (seq !== micChipSeq) return; // a newer lookup started meanwhile
	const text = micChipText(pick, saved);
	const chip = $('car-micpick');
	chip.textContent = text;
	chip.setAttribute('aria-label', `Microphone: ${text}, tap to change`);
	$('car-mic-hint').textContent = !pick.missing && callAudioMic(pick.label) ? MIC_BT_HINT : '';
}
const MIC_BT_HINT = 'AirPods mic switches them to call audio; presses may not work while listening';

async function micChipNext() {
	const ins = await micInputs(true);
	if (ins.length) {
		const cur = pickMic(ins, savedMic());
		const at = ins.findIndex((d) => d.deviceId === cur.deviceId || (cur.deviceId === null && d === ins[0]));
		const next = ins[(Math.max(at, 0) + 1) % ins.length];
		localStorage.setItem('tether.car.mic', JSON.stringify({ id: next.deviceId, label: next.label }));
	}
	micChip();
}

// Detector A: the level of the band-passed mic against an adaptive noise floor (see createLevelDetector).
// A detector is handed the filtered node and calls onEvent with 'start', 'end', 'max' or 'nothing';
// stop() ends it. Another kind can be put in its place as long as it keeps that shape.
function levelDetector(ctx, node, onEvent) {
	const an = ctx.createAnalyser();
	an.fftSize = 1024;
	node.connect(an);
	const buf = new Float32Array(an.fftSize);
	const d = createLevelDetector();
	let frames = 0, peak = -100;
	const tick = setInterval(() => {
		an.getFloatTimeDomainData(buf);
		const db = rmsDb(buf);
		peak = Math.max(peak, db);
		const ev = d.push(db, performance.now());
		if (++frames % (1000 / DETECT.frameMs) === 0) { clog('floor', d.floorDb.toFixed(1), 'level', peak.toFixed(1)); peak = -100; } // once a second, for tuning from the carlog
		if (ev) onEvent(ev);
	}, DETECT.frameMs);
	return { name: 'A', get spoke() { return d.spoke; }, stop: () => clearInterval(tick) };
}

// Detector B (car-vad.js) failed to load or start: the level detector alone until the page reloads. Only
// being slow doesn't count: that listen uses A, and the next one tries B again.
let neuralFailed = false;

// Hands-free words on their way to the server, with cancel() for Clear, which throws them away.
let transcribing = null;

function listenHandsfree(source) {
	stopSpeaking(); // also so the cue below doesn't cut a clip off: it plays on the same element
	const hinted = micPermissionHint(); // getUserMedia doesn't wait for it; only the detectors do
	const v = view;
	let over = false, stream = null, rec = null, ctx = null, det = null, endedAt = 0;
	let neuralReady = null, gate = null, peak = 0, peakAt = 0, bInSpeech = false; // detector B before it takes over, its time limits, its carlog
	const parts = [];
	const mine = {
		stop: (send = true) => end('press', send), // a press, a tap on the mic or Send; false only fills the text box
		cancel: (reason = 'cancel') => end(reason), // a triple press or Clear, or 'carOff' when car mode goes away
	};
	listening = mine;
	micState();
	clog('mic listen', 'handsfree', source);

	// Everything that hears the mic stops, on every way out.
	const release = () => { det?.stop(); det = null; neuralReady?.stop(); neuralReady = null; ctx?.close().catch(() => {}); ctx = null; };
	const drop = (cue) => {
		if (rec?.state === 'recording') { rec.onstop = null; rec.stop(); }
		stream?.getTracks().forEach((t) => t.stop());
		if (listening === mine) listening = null;
		handsfreeDone(false, cue);
	};
	function end(reason, send = true) {
		if (over) return;
		over = true;
		endedAt = performance.now();
		clog('end', reason);
		release();
		const { transcribe, cue } = listenEnd(reason);
		if (transcribe && rec?.state === 'recording') { rec.onstop = () => words(send); rec.stop(); return; }
		drop(transcribe ? 'nothing' : cue); // pressed before the mic was even open: there's nothing to send
	}
	function fail(x) {
		if (over) return;
		over = true;
		clog('mic failed', x.name || '', x.message || '');
		release();
		toast(x.name === 'NotAllowedError' ? 'The microphone is blocked' : `The microphone failed: ${x.message || x.name}`);
		drop('nothing');
	}

	async function words(send) {
		stream.getTracks().forEach((t) => t.stop());
		if (listening === mine) listening = null;
		micState(true); // a press now is ignored until the words are in
		let cleared = false;
		const job = transcribing = { cancel: () => { cleared = true; transcribing = null; clog('words dropped: cleared'); handsfreeDone(false, 'nothing'); } };
		const ext = /mp4/.test(rec.mimeType) ? 'mp4' : /ogg/.test(rec.mimeType) ? 'ogg' : 'webm';
		const asked = performance.now();
		let text;
		try {
			const res = await fetch(`/api/transcribe?ext=${ext}`, { method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, body: new Blob(parts, { type: rec.mimeType }), signal: AbortSignal.timeout(60000) });
			const data = await res.json().catch(() => ({}));
			if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
			text = data.text || '';
			clog('transcribed in', `${Math.round(performance.now() - asked)}ms`, `chars=${text.length}`);
		} catch (x) {
			clog('transcribe failed', x.message);
			if (!cleared) toast(x.message);
		}
		if (cleared) return; // Clear threw it away meanwhile, and already finished the listen
		if (transcribing === job) transcribing = null;
		if (view !== v || !carOn(v.name)) { clog('words dropped: car mode left'); handsfreeDone(false, null); return; } // not into another session, and no cue
		if (text === undefined) { handsfreeDone(false, 'nothing'); return; } // transcription failed
		const joined = joinWords($('car-text').value.trim(), text);
		if (!send) { setCarText(joined); handsfreeDone(false, null); return; }
		const o = openOptions(); // a one-word answer to an open prompt is meant, not junk
		const pick = o && pickOption(joined, o.opts);
		if (shouldSend(text, !!pick) === 'junk') { clog('junk dropped', `"${text}"`); handsfreeDone(false, 'nothing'); return; }
		if (pick && isJunk(text)) clog('prompt answer', `"${text}"`, '->', pick.firstChild.textContent);
		setCarText(joined);
		handsfreeDone(true, 'sent', endedAt);
	}

	// What a detector heard: speech starting, or the end of the listen.
	const onDetect = (ev) => {
		if (ev === 'start') { clog('speech start'); return; }
		const reason = detectorEnd(ev);
		if (reason === 'silence') clog('speech end');
		if (reason) end(reason);
	};

	// The mic opens while the cue plays, so words said right after it aren't lost to the mic's start-up;
	// the detectors only count once the cue is over, so the cue isn't taken for speech.
	const cued = playCue('listen');
	(async () => {
		let constraints;
		try { constraints = await micConstraints(); } catch (x) { fail(x); return; }
		if (over) return; // cancelled during the device lookup: never open the mic
		try { stream = await navigator.mediaDevices.getUserMedia({ audio: constraints }); } catch (x) {
			// the picked mic went away or can't be opened as asked: the default one instead
			if (!constraints.deviceId || !['OverconstrainedError', 'NotFoundError'].includes(x.name)) { fail(x); return; }
			clog('mic', x.name, 'for the picked mic, trying the default');
			if (over) return;
			delete constraints.deviceId;
			try { stream = await navigator.mediaDevices.getUserMedia({ audio: constraints }); } catch (y) { fail(y); return; }
		}
		if (over) { stream.getTracks().forEach((t) => t.stop()); return; } // cancelled while the mic opened
		const track = stream.getAudioTracks()[0], got = track?.getSettings?.() || {};
		clog('track', `"${track?.label || ''}"`, `ec=${got.echoCancellation}`, `ns=${got.noiseSuppression}`, `agc=${got.autoGainControl}`, `rate=${got.sampleRate}`);
		let lp;
		try {
			const type = ['audio/mp4', 'audio/webm', 'audio/ogg'].find((t) => MediaRecorder.isTypeSupported(t));
			rec = new MediaRecorder(stream, type ? { mimeType: type } : undefined);
			rec.ondataavailable = (e) => parts.push(e.data);
			rec.start();
			// the detector hears only the voice band; the recording keeps the full band, which Whisper does better with
			const c = ctx = new AudioContext();
			c.onstatechange = () => clog('ctx', c.state);
			c.resume().catch(() => {}); // started from a car button, not a tap, it may begin suspended
			const hp = c.createBiquadFilter();
			hp.type = 'highpass';
			hp.frequency.value = 250;
			hp.Q.value = 0.7;
			lp = c.createBiquadFilter();
			lp.type = 'lowpass';
			lp.frequency.value = 3800;
			c.createMediaStreamSource(stream).connect(hp).connect(lp);
		} catch (x) { fail(x); return; }
		if (detectorMode() === 'auto' && !neuralFailed) neural(lp); // loads while the cue plays
		await cued;
		await hinted;
		if (over) return; // ended during the cue: end() already let everything go
		gate = createNeuralGate(performance.now()); // B's time limits count from here, like A's
		try {
			det = levelDetector(ctx, lp, (ev) => { if (det?.name === 'A') onDetect(ev); }); // once B takes over, A only measures
			clog('detector', det.name, `ctx=${ctx.state}`);
		} catch (x) { fail(x); return; } // no detector means a listen that never ends on its own: give up instead
		handover();
	})();

	// Auto: Silero starts loading as soon as the mic is open, and takes over from the level detector once
	// both it's ready and the cue is over, unless A already heard speech start (B would miss its
	// beginning). B keeps A's 60 s and 10 s limits (createNeuralGate).
	function neural(lp) {
		const at = performance.now();
		const onFrame = (p) => { // the highest speech probability each second, for tuning from the carlog
			if (det?.name !== 'B') return;
			peak = Math.max(peak, p);
			const now = performance.now();
			if (now - peakAt >= 1000) { clog('B peak', peak.toFixed(2)); peak = 0; peakAt = now; }
		};
		const onEvent = (ev) => {
			bInSpeech = ev === 'start';
			if (det?.name === 'B') onDetect(gate.event(ev));
		};
		startNeuralVAD(stream, ctx, lp, onEvent, onFrame).then((b) => {
			if (over) { b.stop(); return; }
			clog('detector B ready in', `${Math.round(performance.now() - at)}ms`);
			neuralReady = b;
			handover();
		}, (x) => {
			if (over) return; // the listen ended first and took the audio context with it: not B's fault
			if (x.name === 'TimeoutError') { clog(`detector B timeout after ${NEURAL.loadMs} ms (retry next listen)`); return; }
			neuralFailed = true;
			clog(`detector B failed after ${Math.round(performance.now() - at)} ms:`, x.message || String(x));
			clog('detector A for the rest of this visit');
		});
	}
	function handover() {
		if (!neuralReady || over || det?.name !== 'A') return; // still waiting on the other: B loading, or the cue
		const a = det, b = neuralReady;
		neuralReady = null;
		if (a.spoke) { b.stop(); clog('detector B ready after speech began, staying on A'); return; }
		const tick = setInterval(() => onDetect(gate.tick(performance.now())), 250);
		det = { name: 'B', stop: () => { clearInterval(tick); b.stop(); a.stop(); } };
		peakAt = performance.now();
		clog('detector', det.name, `ctx=${ctx.state}`);
		if (bInSpeech) onDetect(gate.event('start')); // talking began as the cue ended: B won't say start again until it stops
	}
}

// The end of a hands-free listen, like heard(): the mic button comes back, the phone goes back to
// music, the words are sent if they're to be, and the cue plays before anything that waited is said.
// endedAt: when the listen ended, to log how long sending took.
async function handsfreeDone(send, cue, endedAt = 0) {
	clog('mic heard', `send=${send}`, `chars=${$('car-text').value.length}`);
	sendAfter = false;
	autoSend = false;
	backToMusic();
	micState();
	carHint();
	if (send) carSend();
	if (cue) {
		holdSpeech(); // a line that began while the words were made waits for the cue, rather than being cut by it
		if (endedAt) clog('cue', cue, `${Math.round(performance.now() - endedAt)}ms after the end`);
		await playCue(cue);
	}
	if (speechQueue.length && !speaking && !resetting && !listening) speakNext();
}

// What Claude is waiting on, if anything: a permission prompt, or a single question's options
// and its Submit.
function openOptions() {
	const prompt = document.querySelector('.chat-status.has-prompt .ask-opts');
	if (prompt) return { opts: [...prompt.querySelectorAll('.ask-opt')] };
	const ask = view?.chat && [...view.chat.asks.values()].find((a) => !a.classList.contains('done') && !a.querySelector('.ask-tab'));
	if (!ask) return null;
	return { opts: [...ask.querySelectorAll('.ask-opt')], submit: [...ask.querySelectorAll('.ask-foot .btn')].find((b) => b.textContent === 'Submit') };
}

// The option a short spoken answer means: "two", "option one", "approve", "always", "deny", or a label.
const ORDINAL = { one: 1, first: 1, two: 2, second: 2, three: 3, third: 3, four: 4, fourth: 4, 1: 1, 2: 2, 3: 3, 4: 4 };
function pickOption(said, opts) {
	const s = said.toLowerCase().replace(/[’]/g, "'").replace(/[^\w\s']/g, ' ').replace(/\s+/g, ' ').trim();
	if (!s || s.split(' ').length > 5) return null; // longer is a message, not a pick
	const labels = opts.map((b) => b.firstChild.textContent.toLowerCase().replace(/[’]/g, "'").replace(/[^\w\s']/g, ' ').replace(/\s+/g, ' ').trim());
	const find = (re) => opts[labels.findIndex((l) => re.test(l))] || null;
	const n = s.match(/^(?:option |number |choice )?(one|two|three|four|first|second|third|fourth|[1-4])(?: option| one)?$/);
	if (n) return opts[ORDINAL[n[1]] - 1] || null;
	const exact = labels.indexOf(s);
	if (exact >= 0) return opts[exact];
	if (/^(always|yes always|always allow|don't ask again)\b/.test(s)) return find(/don't ask again/);
	if (/^(yes|yeah|yep|approve|approved|allow|ok|okay|sure|do it|go ahead)\b/.test(s)) return find(/^yes\b/);
	if (/^(no|nope|deny|denied|don't|stop|reject)\b/.test(s)) return find(/^no\b/);
	return opts[labels.findIndex((l) => l.length > 2 && s.includes(l))] || null;
}

function carHint() {
	const o = openOptions();
	const b = o && pickOption($('car-text').value, o.opts);
	$('car-hint').textContent = b ? `Will answer: ${b.firstChild.textContent}` : unheard.length ? 'What you said is kept until the signal is back' : '';
	$('car-send').disabled = !$('car-text').value.trim();
	return b ? { b, submit: o.submit } : null;
}

function carSend() {
	const text = $('car-text').value.trim();
	if (!text || !view) return;
	const pick = carHint();
	setCarText('');
	if (pick) {
		pick.b.click();
		pick.submit?.click();
		return;
	}
	$('compose-input').value = text;
	$('compose').requestSubmit();
}

if (HANDSFREE) {
	$('car-micpick').hidden = false; // its row shows once the server says it can transcribe (see carStarted)
	$('car-micpick').onclick = micChipNext;
	navigator.mediaDevices?.addEventListener?.('devicechange', () => { if (view && carOn(view.name)) micChip(); });
}

// The first hands-free listen can sit on a permission prompt the driver can't see. The permission is
// watched from load, so it is known the moment a listen starts; the hint is said once per page load,
// by the phone's voice directly: the shared audio element is busy with the listen cue, and the listen
// guard would only queue it until after the listen.
let micPerm = null, micHinted = false;
if (HANDSFREE && navigator.permissions?.query) {
	navigator.permissions.query({ name: 'microphone' }).then((st) => {
		micPerm = st.state;
		st.onchange = () => { micPerm = st.state; };
	}, () => {});
}
// Resolves once the hint is over (or at once when there is none), so the detectors don't take it for
// speech if the driver taps Allow while it is still talking.
function micPermissionHint() {
	if (micHinted || micPerm !== 'prompt' || !window.speechSynthesis) return Promise.resolve();
	micHinted = true;
	clog('mic hint');
	return new Promise((resolve) => {
		const cap = setTimeout(resolve, 4000); // in case onend never fires
		const done = () => { clearTimeout(cap); resolve(); };
		setTimeout(() => { // a tick after stopSpeaking's cancel(), which can swallow an utterance queued straight after it
			const u = new SpeechSynthesisUtterance('Allow the microphone on the screen first.');
			u.rate = voiceRate();
			const voice = voiceFor();
			if (voice) { u.voice = voice; u.lang = voice.lang; }
			u.onend = u.onerror = done;
			speechSynthesis.speak(u);
		}, 50);
	});
}
$('car-mic').onclick = () => (listening ? listening.stop() : listen());
// Says a summary ({text, parts}) or a prompt ({text}): a server voice plays the first sentence while it makes the rest.
function sayAgain(r) {
	if (useServerVoice() && r.parts?.length) sayParts(r.parts);
	else speak(r.text);
}

// Say again: the last thing car mode read out, or after a reload the last reply's summary.
$('car-again').onclick = async () => {
	const v = view;
	if (!v) return;
	stopSpeaking();
	let last = v.chat?.car?.last;
	if (!last) {
		try { last = await api(`/api/speech?${new URLSearchParams({ name: v.name })}`); } catch { speak('I could not get the last reply.'); return; }
		if (v !== view) return;
	}
	if (last.text) sayAgain(last);
	else speak("There's nothing to say again yet.");
};

$('car-clear').onclick = () => { stopSpeaking(); sendAfter = false; if (listening) listening.cancel ? listening.cancel() : listening.stop(); transcribing?.cancel(); setCarText(''); }; // also hushes whatever is being said
$('car-send').onclick = () => {
	if (listening) { sendAfter = true; listening.stop(); } else carSend();
};
$('car-text').oninput = () => { carHint(); growCarText(); };
$('car-view').onkeydown = (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); $('car-view').click(); } };
$('car-view').onclick = () => {
	if (listening) listening.stop(false); // hands-free: the words come into the box to edit, not sent
	$('car-view').hidden = true;
	const t = $('car-text');
	t.hidden = false;
	growCarText();
	t.focus();
	t.setSelectionRange(t.value.length, t.value.length);
	t.scrollTop = t.scrollHeight;
};
$('car-text').onblur = () => {
	$('car-text').hidden = true;
	$('car-view').hidden = false;
	renderCarView();
};
renderCarView();

$('car-item').onclick = () => {
	if (!view) return;
	const key = `tether.car.${view.name}`;
	if (carOn(view.name)) {
		localStorage.removeItem(key);
		stopSpeaking();
	} else {
		localStorage.setItem(key, '1');
		unlockSpeech();
		speak("Car mode is on. I'll read replies out loud."); // speaking from a tap is what lets iPhones speak later without one
		if (useServerVoice()) warmVoice();
		if (view.chat) view.chat.car = { state: view.chat.state, prompt: '' };
	}
	$('menu').hidden = true;
	carMenu();
	carPanel();
};

// What kind of command, said as "a git command" or "a delete command", from its first program.
const CMD_WORDS = { rm: 'a delete command', rmdir: 'a delete command', mv: 'a move command', cp: 'a copy command', curl: 'a web request', wget: 'a download', ssh: 'a command on another machine', scp: 'a file copy to another machine', rsync: 'a file sync', sudo: 'a command as root', kill: 'a command that stops a process', pkill: 'a command that stops a process', chmod: 'a permissions change', chown: 'an owner change', mkdir: 'a new folder', ls: 'a file listing', cat: 'a file read', grep: 'a search', rg: 'a search', find: 'a file search', sed: 'a text edit', python: 'a Python script', python3: 'a Python script', node: 'a Node script', bash: 'a shell script', sh: 'a shell script', npm: 'an npm command' };
function commandKind(cmd) {
	const first = (cmd.replace(/^(\s*(cd\s+\S+|export\s+\S+)\s*(&&|;)\s*)+/, '').replace(/^(\w+=\S*\s+)+/, '').trim().split(/[\s;|&]/)[0] || '').split('/').pop();
	if (Object.hasOwn(CMD_WORDS, first)) return CMD_WORDS[first];
	if (/^[a-z][a-z0-9-]{1,15}$/.test(first)) return `${/^[aeio]/.test(first) ? 'an' : 'a'} ${first} command`;
	return 'the command on the screen';
}

// Lines said often, made in the server voice ahead of time so the first time is as quick as a repeat.
const COMMON_LINES = ["Car mode is on. I'll read replies out loud.", ...DONE_CUES, ...[...new Set([...Object.values(CMD_WORDS), 'a git command', 'a go command', 'a docker command', 'a systemctl command', 'a make command', 'the command on the screen'])]
	.map((k) => `Claude wants to run ${k}. Approve or deny?`)];
async function warmVoice() {
	for (const line of COMMON_LINES) {
		try { await fetch(`/api/voice?${new URLSearchParams({ text: speakable(line) })}`); } catch { return; }
	}
}

// The words for a prompt on screen: what Claude wants to do, then the choice.
function promptSpeech(v, prompt) {
	const tool = prompt.tool;
	const name = tool?.name || '';
	const sum = tool?.summary || '';
	if (!tool) return `${prompt.question} ${prompt.options.map((o) => o.label).join(', or ')}?`;
	const cmd = (tool.code || '').replace(/\s+/g, ' ').trim();
	const isCmd = !sum || (cmd && cmd.startsWith(sum.replace(/…$/, '').slice(0, 30))); // no description: the summary is the command itself
	const what = name === 'Bash' ? (isCmd ? `run ${commandKind(cmd)}` : `run a command: ${sum}`) : name ? `use ${name}${sum && !isCmd ? `: ${sum}` : ''}` : sum;
	return `Claude wants to ${what}. Approve or deny?`;
}

// Called after every chat poll with what it returned. Speaks only what is new since car mode was
// turned on and this view went live, never the history.
async function carUpdate(v, data, wasLive) {
	carPanel();
	if (carOn(v.name)) carHint(); // the prompt it would answer may have come or gone
	const c = v.chat;
	if (!carOn(v.name) || !wasLive) { c.car = { state: data.state, prompt: '' }; return; }
	const car = c.car || (c.car = { state: data.state, prompt: '' });
	keepClips();
	const was = car.state;
	car.state = data.state;
	if (askCue(was, data.state, carOn(v.name)) && carHere()) {
		navigator.vibrate?.(ASK_BUZZ);
		// never a tone into an open mic, nor over a clip that can't be held: outside hands-free the clip plays
		// on the hold loop's element, which holdSpeech doesn't pause
		if (!listening && (HANDSFREE || !speaking)) {
			if (HANDSFREE) holdSpeech(); // a line playing now waits for the cue instead of being cut, as after a listen
			await playCue('ask');
			if (view !== v || !carOn(v.name)) return;
			if (HANDSFREE && speechQueue.length && !speaking && !resetting && !listening) speakNext();
		}
	}
	const here = carHere();
	for (const e of data.events) {
		// a new question, or the next one of several sent at once, which shows when the one before it is answered
		const card = e.k === 'ask' ? c.asks.get(e.id) : e.k === 'result' ? c.asks.get(e.id)?.nextElementSibling : null;
		if (!card?.questions?.length || card.matches('.done, .ask:not(.done) + .ask')) continue;
		carSay(car, { text: questionSpeech(card.questions[0], 0, card.questions.length) }, here);
	}
	const openAsk = [...c.asks.values()].some((a) => !a.classList.contains('done')); // read out above, from the transcript
	if (data.state === 'waiting' && data.prompt && !openAsk) {
		const key = JSON.stringify([data.prompt.question, data.prompt.options.map((o) => o.label), data.prompt.tool?.id || '']);
		if (key !== car.prompt) { car.prompt = key; carSay(car, { text: promptSpeech(v, data.prompt) }, here); }
	} else car.prompt = '';
	if (data.state !== 'waiting') car.pending = null; // answered, here or elsewhere
	if (data.state === 'working' && narrateOn() && here) narrate(car, data.events);
	if (data.state === 'idle' && (was === 'working' || data.events.some((e) => e.k === 'text'))) { // a short turn can finish between two polls
		cutNarration();
		car.narration = '';
		if (!here) { car.summaryDue = true; return; } // said when you come back to this tab
		if (was === 'working') speak(DONE_CUES[Math.floor(Math.random() * DONE_CUES.length)]); // right away, while the summary is made
		await saySummary(v, car);
	}
}

// Lines car mode may need at once or with no signal: in a server voice they're fetched while there's
// signal and kept in memory, since the server can't be reached when the signal drops. The phone's
// own voices work offline.
const CHOPPY_LINE = 'Our signal is a little choppy. Give me a minute.';
const BACK_LINE = "And we're back online.";
const clips = { voice: null, urls: new Map(), loading: new Set() };
function keepClips() {
	if (!useServerVoice()) return;
	if (clips.voice !== serverVoice) { clips.voice = serverVoice; clips.urls.clear(); }
	const voice = serverVoice;
	for (const line of [CHOPPY_LINE, BACK_LINE, ...(serverSTT ? [KEPT_LINE] : []), ...(narrateOn() ? [SKIP_LINE] : [])]) {
		if (clips.urls.has(line) || clips.loading.has(line)) continue;
		clips.loading.add(line);
		fetch(`/api/voice?${new URLSearchParams({ text: line })}`, { signal: AbortSignal.timeout(20000) })
			.then((res) => (res.ok ? res.blob() : Promise.reject(new Error(`HTTP ${res.status}`))))
			.then((blob) => { if (clips.voice === voice) clips.urls.set(line, URL.createObjectURL(blob)); })
			.catch(() => {}) // tried again on the next poll
			.finally(() => clips.loading.delete(line));
	}
}

// A queue item for line: its kept clip in the server voice, or the line for a voice to say.
const lineItem = (line) => (useServerVoice() && clips.urls.has(line) ? { clip: clips.urls.get(line), line } : useServerVoice() ? { text: line, server: true } : { text: line, phone: true });

// Called with every connection check. A drop is announced after it has lasted a few seconds, so a
// blip or tether restarting says nothing, and its return is announced too. Once a drop has been
// announced, drops in the next CHOPPY_QUIET say nothing, so spotty signal doesn't repeat the pair.
const CHOPPY_QUIET = 120000;
let choppyTimer = 0;
let choppySaid = false;
let choppyAt = 0;
function carConnection(ok) {
	if (ok) {
		clearTimeout(choppyTimer);
		choppyTimer = 0;
		if (choppySaid) { choppySaid = false; carLine(BACK_LINE); }
		return;
	}
	if (choppyTimer || choppySaid) return;
	choppyTimer = setTimeout(() => {
		choppyTimer = 0;
		if (Date.now() - choppyAt < CHOPPY_QUIET || !carLine(CHOPPY_LINE)) return;
		choppySaid = true;
		choppyAt = Date.now();
	}, 5000);
}

// Says line now in the open session's car mode, cutting off anything else. False when it can't.
function carLine(line) {
	const v = view;
	if (!v || !carOn(v.name) || !carHere()) return false;
	stopSpeaking();
	speechQueue = [lineItem(line)];
	if (!listening && !resetting) speakNext(); // else said once the mic closes (heard, backToMusic)
	return true;
}

// Only the tab you're using speaks: on a phone that's tether on screen, on a desktop the focused window.
const carHere = pageFocused;

// What one question of a card sounds like: "Question 2 of 4: ...", or "Claude asks: ..." for one.
const questionSpeech = (q, i, n) => `${n > 1 ? `Question ${i + 1} of ${n}:` : 'Claude asks:'} ${q.question} ${q.options.map((o) => o.label).join(', or ')}?`;

// Says a prompt or question now, or keeps it for when you come back to this tab.
function carSay(car, item, here) {
	car.last = item;
	if (!here) { car.pending = item; return; }
	cutNarration();
	speak(item.text);
}

async function saySummary(v, car) {
	car.summaryDue = false;
	try {
		const r = await api(`/api/speech?${new URLSearchParams({ name: v.name })}`);
		if (r.key !== car.spoken && carOn(v.name) && v === view) { // still in this session
			car.spoken = r.key;
			car.last = r;
			sayAgain(r);
		}
	} catch (x) { if (carOn(v.name) && v === view) speak('I could not summarize that reply.'); }
}

// Back to this tab: say only the latest thing missed, the open prompt or question, else the summary
// of a reply that came in meanwhile. Narration and cues from while you were away are dropped.
function carCatchUp() {
	const v = view;
	const car = v?.chat?.car;
	if (!car || !carOn(v.name) || !carHere() || speaking) return;
	car.narration = '';
	if (car.state === 'waiting' && car.pending) {
		const item = car.pending;
		car.pending = null;
		car.summaryDue = false;
		speak(item.text);
	} else if (car.summaryDue && car.state === 'idle') saySummary(v, car);
}

// Leaving this tab stops its speech, so only the tab you're on talks.
function carAway() {
	if (!carHere()) stopSpeaking();
}
window.addEventListener('focus', carCatchUp);
window.addEventListener('blur', () => setTimeout(carAway, 0)); // hasFocus is settled after the event
document.addEventListener('visibilitychange', () => (document.visibilityState === 'visible' ? carCatchUp() : carAway()));

// A step through a card of several questions: you answered one or picked a tab, so read that one
// (or the review) instead of what was being said.
function carAskStep(v, qs, i) {
	stopSpeaking();
	if (!carOn(v.name) || v !== view || !carHere() || !v.chat.car) return;
	carSay(v.chat.car, { text: i < qs.length ? questionSpeech(qs[i], i, qs.length) : 'That is all of them. Check your answers, then submit.' }, true);
}

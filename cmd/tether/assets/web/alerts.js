// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/alerts.js
// Notifications and sounds when a session needs you, Claude finishes, or a session ends. They come
// from the session list polls, so they cover every session, but only while tether is open somewhere.

'use strict';

const soundOn = () => localStorage.getItem('tether.sound') !== '0';
const touch = window.matchMedia('(pointer: coarse)').matches; // phones get ntfy pushes instead, see README
const notifyOn = () => !touch && localStorage.getItem('tether.notify') === '1' && 'Notification' in window && Notification.permission === 'granted';

let lastStates = null; // session name -> state at the previous poll; null until the first one
const quietEnd = new Set(); // sessions ended from this page: no alert for those

function checkAlerts() {
	if (lastStates) {
		for (const s of live) {
			const was = lastStates.get(s.name);
			if (was === undefined || was === s.state) continue;
			if (s.state === 'waiting') alertFor('waiting', s);
			else if (s.state === 'idle' && was === 'working') alertFor('done', s);
		}
		for (const name of lastStates.keys()) {
			if (live.some((s) => s.name === name)) continue;
			if (quietEnd.delete(name)) continue;
			alertFor('ended', { name });
		}
	}
	lastStates = new Map(live.map((s) => [s.name, s.state]));
}

const ALERTS = {
	waiting: { body: 'Claude is waiting on you.', notes: [[660, 0, 0.12], [880, 0.13, 0.22]], buzz: [80, 60, 80] },
	done:    { body: 'Claude finished.', notes: [[740, 0, 0.25]], buzz: [60] },
	ended:   { body: 'Session ended.', notes: [[330, 0, 0.3]], buzz: [150] },
};

// Every open tab sees the same state change, so the first to claim it sounds the alert and the rest
// stay quiet. A change is named by its session, kind and time; claims are kept a minute, and made
// under a lock shared by the tabs where there is one.
const ALERT_CLAIM = 60000;
function claimAlert(key) {
	const claim = () => {
		let seen = {};
		try { seen = JSON.parse(localStorage.getItem('tether.alerts')) || {}; } catch { /* start over */ }
		const now = Date.now();
		for (const k of Object.keys(seen)) if (!(now - seen[k] < ALERT_CLAIM)) delete seen[k];
		const mine = !seen[key];
		if (mine) seen[key] = now;
		localStorage.setItem('tether.alerts', JSON.stringify(seen));
		return mine;
	};
	return navigator.locks ? navigator.locks.request('tether-alerts', claim) : Promise.resolve(claim());
}

async function alertFor(kind, s) {
	if (!(await claimAlert(`${kind}:${s.name}:${s.updated || ''}`))) return;
	const a = ALERTS[kind];
	// Car mode cues a question and a finished turn itself, but only for the session on screen, in its chat,
	// past the chat's first load, while the page is focused: carUpdate runs from the chat's poll (pollChat,
	// chat mode only), stays quiet until the chat is live, and carHere() is pageFocused(). Skip the tone only
	// under that same condition, or a session car mode is not watching (its files or terminal on screen
	// included) would get no cue at all.
	const carCues = (kind === 'waiting' || kind === 'done') && typeof carOn === 'function' && carOn(s.name)
		&& view?.name === s.name && view.mode === 'chat' && !!view.chat?.live
		&& typeof pageFocused === 'function' && pageFocused();
	if (soundOn() && !carCues) {
		tones(a.notes);
		navigator.vibrate?.(a.buzz); // Android; iPhones have no vibration API
	}
	// no notification for the session you are looking at right now
	const watching = view && view.name === s.name && !document.hidden && document.hasFocus();
	if (!notifyOn() || watching) return;
	const title = s.cwd ? (s.title || s.prompt || dirName(s.cwd)) : s.name;
	const opts = { body: a.body, tag: s.name, icon: '/icons/icon-192.png', data: { name: kind === 'ended' ? '' : s.name } };
	// phones only show notifications through the service worker; plain HTTP has no service worker
	navigator.serviceWorker?.getRegistration().then((reg) => {
		if (reg) return reg.showNotification(title, opts);
		const n = new Notification(title, opts);
		n.onclick = () => { window.focus(); go(opts.data.name); n.close(); };
	}).catch(() => {});
}

// Clicking a notification shown by the service worker: it focuses this page and asks it to open the session.
navigator.serviceWorker?.addEventListener('message', (e) => { if (e.data && 'open' in e.data) go(e.data.open); });

// Tones are made with Web Audio. Browsers only allow sound after the page was touched, so the audio
// context starts on the first tap or key press.
let audio = null;
function unlockAudio() {
	if (!audio) audio = new (window.AudioContext || window.webkitAudioContext)();
	if (audio.state === 'suspended') audio.resume();
}
document.addEventListener('pointerdown', unlockAudio, { passive: true });
document.addEventListener('keydown', unlockAudio);

function tones(notes) {
	if (!audio || audio.state !== 'running') return;
	const t0 = audio.currentTime + 0.01;
	for (const [freq, at, dur] of notes) {
		const osc = audio.createOscillator();
		const gain = audio.createGain();
		osc.type = 'sine';
		osc.frequency.value = freq;
		gain.gain.setValueAtTime(0.0001, t0 + at);
		gain.gain.exponentialRampToValueAtTime(0.25, t0 + at + 0.015);
		gain.gain.exponentialRampToValueAtTime(0.0001, t0 + at + dur);
		osc.connect(gain).connect(audio.destination);
		osc.start(t0 + at);
		osc.stop(t0 + at + dur + 0.02);
	}
}

// Settings > Notifications: this browser's notifications. Phone alerts are the Ntfy card in settings.js.
function renderNotify() {
	$('notify-on').checked = notifyOn();
	$('notify-row').hidden = touch; // phones rely on the phone alerts
}

$('notify-on').onchange = async () => {
	if (!$('notify-on').checked) {
		localStorage.removeItem('tether.notify');
	} else if (!('Notification' in window)) {
		toast('This browser can\'t show notifications here');
	} else if (await Notification.requestPermission() === 'granted') {
		localStorage.setItem('tether.notify', '1');
	} else {
		toast('Notifications are blocked in the browser settings');
	}
	renderNotify();
};

// Menu toggle
const SPEAKER = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 9h4l5-4v14l-5-4H4zM16.5 8.5a5 5 0 0 1 0 7M19 6a8.5 8.5 0 0 1 0 12"/></svg>';
const SPEAKER_OFF = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 9h4l5-4v14l-5-4H4zM17 9.5l5 5M22 9.5l-5 5"/></svg>';

function alertMenu() {
	const s = soundOn();
	const sLabel = s ? 'Turn off sounds' : 'Turn on sounds';
	$('sound-item').innerHTML = (s ? SPEAKER : SPEAKER_OFF) + `<span class="label">${sLabel}</span>`;
	$('sound-item').title = sLabel;
}

$('sound-item').onclick = () => {
	localStorage.setItem('tether.sound', soundOn() ? '0' : '1');
	unlockAudio();
	if (soundOn()) tones(ALERTS.done.notes);
	alertMenu();
};

alertMenu();

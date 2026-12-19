// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/settings.js
// The settings page: setup checks, and the servers for car mode's voice, transcription and phone
// alerts. The switches and pickers on it belong to home.js, alerts.js, car.js and main.js.

'use strict';

// Each server's card. A preset decides the address and which fields show; "own" asks for the address.
// A field: [setting, label, placeholder, options].
const SERVERS = {
	tts: {
		title: 'Voice', off: 'Default',
		presets: { default: 'Default', openai: 'OpenAI', elevenlabs: 'ElevenLabs', own: 'Custom' },
		preset: (v) => (v.TTS_PROVIDER === 'elevenlabs' ? 'elevenlabs' : v.TTS_URL && v.TTS_URL !== 'https://api.openai.com/v1' ? 'own' : 'openai'),
		values: (p) => ({ TTS_PROVIDER: p === 'elevenlabs' ? p : 'openai', TTS_URL: '' }),
		fields: (p) => [
			p === 'own' && ['TTS_URL', 'Server address', 'http://127.0.0.1:8880/v1', { type: 'url', note: 'OpenAI-compatible text to speech URL, usually ending in /v1' }],
			['TTS_KEY', p === 'own' ? 'API key (optional)' : 'API key', p === 'openai' ? 'sk-…' : '', { secret: true }],
			['TTS_VOICE', 'Voice', { openai: 'alloy', elevenlabs: 'From the voice\'s page on ElevenLabs', own: 'af_heart' }[p], { half: true, voices: p !== 'own' }],
			['TTS_MODEL', 'Model', { openai: 'tts-1', elevenlabs: 'eleven_flash_v2_5', own: 'kokoro' }[p], { half: true }],
		],
		status: (v) => v.TTS_NAME || v.TTS_VOICE,
	},
	stt: {
		title: 'Speech to text', off: 'Not set up. The mic uses the browser\'s own recognition.',
		hint: 'Turns what you say into text when the browser\'s own recognition doesn\'t work, with OpenAI or a Whisper server you run.',
		presets: { openai: 'OpenAI', own: 'Custom' },
		preset: (v) => (v.STT_URL && v.STT_URL !== 'https://api.openai.com/v1' ? 'own' : 'openai'),
		values: () => ({ STT_URL: '' }),
		fields: (p) => [
			p === 'own' && ['STT_URL', 'Server address', 'http://127.0.0.1:8000/v1', { type: 'url', note: 'OpenAI-compatible speech to text URL, usually ending in /v1' }],
			['STT_KEY', p === 'own' ? 'API key (optional)' : 'API key', p === 'own' ? '' : 'sk-…', { secret: true }],
			['STT_MODEL', 'Model', 'whisper-1'],
		],
		status: (v) => v.STT_MODEL || 'whisper-1',
	},
	ntfy: {
		title: 'Ntfy', off: 'Not set up. Get a push when a session needs you.',
		presets: { ntfy: 'ntfy' },
		preset: () => 'ntfy',
		// tapping an alert opens this page. Answer buttons, set up in ntfy.env, have a token for the old server: they go when it changes
		values: (p, saved, typed) => ({
			TETHER_URL: saved.TETHER_URL || location.origin,
			...(saved.NTFY_REPLY_TOPIC && typed.NTFY_URL !== saved.NTFY_URL ? { NTFY_REPLY_TOPIC: '', NTFY_REPLY_TOKEN: '' } : {}),
		}),
		fields: () => [
			['NTFY_URL', 'Server', 'https://ntfy.sh', { type: 'url', initial: 'https://ntfy.sh' }],
			['NTFY_TOPIC', 'Topic', 'Pick a name nobody would guess'],
			['NTFY_TOKEN', 'Token (optional)', '', { secret: true }],
		],
		status: (v) => `${v.NTFY_URL.replace(/^https?:\/\//, '')} · ${v.NTFY_TOPIC}`,
	},
};

// The kinds of alert, as the server names them.
const ALERT_KINDS = [['needs', 'Claude needs you'], ['done', 'Claude finished'], ['error', 'Claude stopped on an error'], ['login', 'Login expired or about to'], ['online', 'Tether is back online'], ['pin', 'Too many wrong PINs']];

// A switch per kind of alert; each applies at once.
function alertKinds(data) {
	const box = el('div', 'srv-kinds');
	box.append(el('span', 'srv-label', 'Send me'));
	for (const [kind, text] of ALERT_KINDS) {
		const row = el('label', 'set-toggle srv-kind'), on = el('input');
		on.type = 'checkbox';
		on.checked = !data.muted.includes(kind);
		on.onchange = async () => {
			try { data.muted = (await api('/api/push', { kind, on: on.checked })).muted; } catch (e) { toast(e.message); }
			on.checked = !data.muted.includes(kind);
		};
		row.append(el('span', null, text), on);
		box.append(row);
	}
	if (data.values.NTFY_REPLY_TOPIC) box.append(el('p', 'srv-note warn', 'Anyone who can read this topic can press Approve, so keep it private.'));
	return box;
}

let settingsPIN = ''; // kept until you leave the page, so it's asked for once

// Asks for the PIN when one is set and it hasn't been given yet; null when you cancel.
function askPIN(needed) {
	if (!needed || settingsPIN) return Promise.resolve(settingsPIN);
	if (needed === 'key') return proveKey();
	const d = $('pin-dialog'), input = $('pin-input');
	input.value = '';
	d.returnValue = '';
	d.showModal();
	return new Promise((done) => {
		d.onclose = () => { settingsPIN = d.returnValue === 'ok' ? input.value : ''; done(settingsPIN || null); };
	});
}
// With passkeys there is no PIN: using one counts for the changes of the next minutes.
async function proveKey() {
	const { proof } = await api('/api/key/login', { ...await useKey(await api('/api/key/challenge', {})), proof: true });
	setTimeout(() => { settingsPIN = ''; }, 9 * 60e3);
	return settingsPIN = proof;
}
$('pin-form').onsubmit = (e) => { e.preventDefault(); $('pin-dialog').close('ok'); };
$('pin-cancel').onclick = () => $('pin-dialog').close();

async function settingsPost(path, body, pin) {
	const given = await askPIN(pin);
	if (given === null) return null;
	const res = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ...body, pin: given }) });
	if (res.status === 401) { signIn(); return null; }
	if (res.ok) return res;
	if (res.status === 403) settingsPIN = ''; // wrong PIN: ask again next time
	throw new Error((await res.json().catch(() => ({}))).error || `HTTP ${res.status}`);
}

const CHEVRON = '<svg class="set-chev" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 9l6 6 6-6"/></svg>';

const deviceVoice = $('device-voice'), voiceSpeed = $('voice-speed');
const testPlayer = new Audio();
const testClips = new Map(); // the last voice tests: settings -> { url, levels }

// How loud a clip is over time, 0 to 1, for the sound meter.
const LEVELS_PER_SEC = 30;
async function soundLevels(audio) {
	try {
		const buf = await new OfflineAudioContext(1, 1, 44100).decodeAudioData(await audio.arrayBuffer());
		const data = buf.getChannelData(0), step = Math.floor(buf.sampleRate / LEVELS_PER_SEC), out = [];
		for (let i = 0; i < data.length; i += step) {
			let sum = 0;
			const end = Math.min(i + step, data.length);
			for (let j = i; j < end; j++) sum += data[j] * data[j];
			out.push(Math.sqrt(sum / (end - i)));
		}
		const top = Math.max(...out) || 1;
		return out.map((x) => x / top);
	} catch { return []; } // plays all the same, with a flat meter
}

// OpenAI has no call that lists its voices. The tts-1 models lack the last four.
const OPENAI_VOICES = ['alloy', 'ash', 'coral', 'echo', 'fable', 'nova', 'onyx', 'sage', 'shimmer', 'ballad', 'cedar', 'marin', 'verse'];

function serverCard(id, data, pin) {
	const spec = SERVERS[id], saved = data.values;
	const card = el('div', 'set-card srv');
	card.id = `srv-${id}`;
	const sum = el('button', 'set-row srv-head');
	sum.type = 'button';
	const open = (on) => { card.classList.toggle('open', on); sum.setAttribute('aria-expanded', on); };
	open(false);
	sum.onclick = () => { open(!card.classList.contains('open')); loadVoices(); };
	const name = el('span', 'set-name', spec.title);
	name.append(el('small', null, data.on ? '' : spec.off));
	if (data.on) name.lastChild.append(id === 'ntfy' ? spec.status(saved) : `${spec.presets[spec.preset(saved)]} · ${spec.status(saved)}`);
	sum.append(name);
	if (!data.on && id !== 'tts') sum.append(el('span', 'set-state', 'Set up'));
	sum.insertAdjacentHTML('beforeend', CHEVRON);
	const form = el('form', 'srv-form');
	form.autocomplete = 'off';
	const pick = el('select');
	pick.setAttribute('aria-label', `${spec.title} provider`);
	for (const [k, label] of Object.entries(spec.presets)) pick.append(new Option(label, k));
	const usesServer = () => id !== 'tts' || (data.on && localStorage.getItem('tether.voice') === 'server'); // the voice is picked per device
	pick.value = usesServer() ? spec.preset(saved) : 'default';
	const picker = el('div', 'srv-pick');
	picker.innerHTML = CHEVRON;
	picker.prepend(pick);
	const fields = el('div', 'srv-fields');
	const inputs = new Map();
	let kinds = null;
	const draw = () => {
		const same = pick.value === spec.preset(saved); // another provider starts empty: its voices and models are its own
		inputs.clear();
		if (pick.value === 'default') { fields.replaceChildren(); return; }
		fields.replaceChildren(...spec.fields(pick.value).filter(Boolean).map(([key, label, ph, o = {}]) => {
			const row = el('label', `srv-field${o.half ? ' half' : ''}`);
			const input = el('input');
			if (o.voices) input.dataset.voices = '1';
			input.type = o.secret ? 'password' : o.type || 'text';
			input.autocomplete = o.secret ? 'new-password' : 'off';
			input.spellcheck = false;
			input.autocapitalize = 'off';
			const kept = same && o.secret && data.set[key];
			input.placeholder = kept ? '•'.repeat(kept) : ph;
			input.value = (same && saved[key]) || (!data.on && o.initial) || '';
			inputs.set(key, input);
			row.append(el('span', 'srv-label', label), input);
			if (o.note) row.append(el('small', null, o.note));
			if (kept) {
				input.dataset.kept = '1';
				input.dataset.ph = ph;
			}
			return row;
		}));
		loadVoices();
	};
	// OpenAI's and ElevenLabs' voices come as a dropdown, greyed out until there's a key. A custom
	// server has no standard way to list its own, so that one is typed in.
	let asked = 0, askTimer = 0; // only the newest request's answer counts
	const loadVoices = async () => {
		const old = inputs.get('TTS_VOICE'), key = inputs.get('TTS_KEY');
		if (!old?.dataset.voices || !card.classList.contains('open')) return;
		const n = ++asked, cur = old.value;
		const show = (field) => {
			const now = inputs.get('TTS_VOICE'), box = now.closest('.srv-pick') || now;
			field.dataset.voices = '1';
			const next = el('span', 'srv-pick');
			if (field.tagName === 'SELECT') { next.innerHTML = CHEVRON; next.prepend(field); }
			box.replaceWith(field.tagName === 'SELECT' ? next : field);
			inputs.set('TTS_VOICE', field);
		};
		const select = (options) => { const s = el('select'); s.append(...options); return s; };
		const wait = (text) => { const s = select([new Option(text, cur)]); s.disabled = true; show(s); };
		if (!key.value.trim() && !key.dataset.kept) { wait('Enter the API key first'); return; }
		let list = OPENAI_VOICES.map((v) => ({ voice_id: v, name: v }));
		if (pick.value === 'openai') {
			if (/^tts-1|^$/.test(inputs.get('TTS_MODEL').value.trim())) list = list.slice(0, 9);
		} else {
			wait('Loading voices…');
			try { list = (await api('/api/settings/voices', { group: 'tts', values: values() })).voices || []; } catch (e) { list = []; say(`${e.message}. Type the voice ID instead.`, 'err'); }
			if (n !== asked) return; // the key changed meanwhile
		}
		if (!list.length) {
			const typed = el('input');
			typed.autocomplete = 'off';
			typed.spellcheck = false;
			typed.autocapitalize = 'off';
			typed.value = cur;
			typed.placeholder = 'Voice ID';
			show(typed);
			return;
		}
		const s = select(list.map((v) => new Option(v.name, v.voice_id)));
		if (!list.some((v) => v.voice_id === cur)) s.prepend(new Option(cur || 'Pick a voice', cur));
		s.value = cur;
		show(s);
	};
	// a saved key belongs to its server: with another address its dots go, and it's dropped when you save
	const moved = () => [...inputs].some(([key, input]) => input.type === 'url' && input.value.trim() !== (saved[key] || ''));
	fields.oninput = (e) => {
		if ([inputs.get('TTS_KEY'), inputs.get('TTS_MODEL')].includes(e.target)) { clearTimeout(askTimer); askTimer = setTimeout(loadVoices, 600); } // once you stop typing
		for (const [key, input] of inputs) if (input.dataset.kept) input.placeholder = moved() ? input.dataset.ph : '•'.repeat(data.set[key]);
	};
	// the voice's Default is this device's own: nothing to save, so it applies as you pick it, like a server that's already set up
	const drawVoice = () => {
		const device = pick.value === 'default', same = data.on && pick.value === spec.preset(saved);
		if (device && usesServer()) localStorage.removeItem('tether.voice');
		if (same) localStorage.setItem('tether.voice', 'server');
		name.lastChild.textContent = usesServer() ? `${spec.presets[spec.preset(saved)]} · ${spec.status(saved)}` : spec.off;
		fields.hidden = note.hidden = save.hidden = device;
		deviceVoice.hidden = !device;
		if (foot.querySelector('.srv-reset')) foot.querySelector('.srv-reset').hidden = !same;
		renderVoices();
	};
	const values = () => {
		const typed = {};
		for (const [key, input] of inputs) if (input.value.trim() || !input.dataset.kept || moved()) typed[key] = input.value.trim(); // a kept key is left out, so the server keeps it
		if (id === 'tts') { // an ElevenLabs voice is an ID, so its name is saved along with it to show in the card
			const v = inputs.get('TTS_VOICE'), o = v.disabled ? null : v.selectedOptions?.[0];
			typed.TTS_NAME = pick.value !== 'elevenlabs' ? '' : o?.value && o.text !== o.value ? o.text : v.value === saved.TTS_VOICE ? saved.TTS_NAME : '';
		}
		return { ...spec.values(pick.value, saved, typed), ...typed };
	};
	const note = el('div', 'srv-note');
	note.setAttribute('role', 'status');
	const say = (text, cls = '') => { note.className = `srv-note ${cls}`; note.replaceChildren(text); };
	const test = el('button', 'btn', 'Test'), save = el('button', 'btn primary', 'Save');
	test.type = 'button';
	const busy = async (text, work) => {
		const all = form.querySelectorAll('button');
		all.forEach((b) => { b.disabled = true; });
		say(text);
		try { await work(); } catch (e) { say(e.message, 'err'); } finally { all.forEach((b) => { b.disabled = false; }); }
	};
	const middle = el('div', 'srv-middle'); // between the buttons: a spinner while a voice loads, then its sound meter
	// Shows the meter until it's taken away; level says how loud it is, 0 to 1, a few steps back from now.
	const showMeter = (level) => {
		const meter = el('span', 'srv-meter');
		middle.replaceChildren(meter);
		const mid = Math.max(4, Math.floor((meter.clientWidth / 7 - 1) / 2)); // as many bars as fit between the buttons
		const bars = Array.from({ length: mid * 2 + 1 }, () => meter.appendChild(el('i')));
		const draw = () => {
			if (!meter.isConnected) return;
			bars.forEach((b, i) => { b.style.transform = `scaleY(${Math.max(0.12, level(Math.abs(i - mid), i) || 0)})`; }); // the middle bar is now, the ones beside it a moment before
			requestAnimationFrame(draw);
		};
		draw();
		return meter;
	};
	// This device's own voice doesn't give its sound to the page, so its meter just moves while it talks.
	const testDevice = () => {
		testVoice();
		let began = false;
		const start = Date.now();
		const meter = showMeter((back, i) => {
			began ||= speaking;
			if (began ? !speaking : Date.now() - start > 5000) meter.remove();
			const t = Date.now() / 1000;
			return speaking ? 0.2 + 0.8 * Math.abs(Math.sin(t * 7 + i * 0.9) * Math.sin(t * 2.3 + i * 0.4)) : 0;
		});
	};
	// A voice server can be slow, so the last few test clips are kept and play at once.
	const testServer = async () => {
		const sent = values(), clipKey = JSON.stringify(sent);
		testPlayer.onended = testPlayer.onpause = null;
		testPlayer.src = '/silence.mp3'; // started by the tap, so phones let the real clip play after the wait
		testPlayer.play().catch(() => {});
		say('');
		let clip = testClips.get(clipKey);
		if (!clip) {
			const all = form.querySelectorAll('button');
			all.forEach((b) => { b.disabled = true; });
			middle.replaceChildren(el('span', 'srv-spin'));
			try {
				const res = await settingsPost('/api/settings/test', { group: id, values: sent }, pin);
				if (res) {
					const audio = await res.blob();
					clip = { url: URL.createObjectURL(audio), levels: await soundLevels(audio) };
				}
			} catch (e) { say(e.message, 'err'); } finally {
				middle.replaceChildren();
				all.forEach((b) => { b.disabled = false; });
			}
			if (!clip) { testPlayer.pause(); return; }
		}
		testClips.delete(clipKey);
		testClips.set(clipKey, clip); // newest last
		if (testClips.size > 6) {
			const [oldest, old] = testClips.entries().next().value;
			URL.revokeObjectURL(old.url);
			testClips.delete(oldest);
		}
		if (!card.isConnected || $('settings').hidden) { testPlayer.pause(); return; } // left meanwhile
		const meter = showMeter((back) => clip.levels[Math.floor(testPlayer.currentTime * LEVELS_PER_SEC) - back]);
		testPlayer.src = clip.url;
		testPlayer.playbackRate = voiceRate() / 0.95; // as car mode plays it
		testPlayer.onended = testPlayer.onpause = () => meter.remove();
		try { await testPlayer.play(); } catch { meter.remove(); say('Ready. Tap Test to hear it.', 'ok'); } // the browser wants another tap
	};
	// Speech to text: say something, and see what the server heard. It stops once you've been quiet for a
	// moment, or on a second tap.
	let recording = null;
	const testSpeech = async () => {
		if (recording) { recording.stop(); return; }
		const url = inputs.get('STT_URL'), key = inputs.get('STT_KEY');
		if (url ? !url.value.trim() : !key.value.trim() && !key.dataset.kept) { say(url ? 'Enter the server address first' : 'Enter the API key first', 'err'); return; }
		if (await askPIN(pin) === null) return;
		say('');
		let stream;
		try { stream = await navigator.mediaDevices.getUserMedia({ audio: true }); } catch { say('The microphone is blocked', 'err'); return; }
		const type = ['audio/mp4', 'audio/webm', 'audio/ogg'].find((t) => MediaRecorder.isTypeSupported(t));
		const rec = recording = new MediaRecorder(stream, type ? { mimeType: type } : undefined);
		const parts = [], levels = [], ctx = new AudioContext(), ear = ctx.createAnalyser(), wave = new Float32Array(ear.fftSize);
		ctx.createMediaStreamSource(stream).connect(ear);
		rec.ondataavailable = (e) => parts.push(e.data);
		const stopped = new Promise((done) => { rec.onstop = done; });
		rec.start();
		test.textContent = 'Stop';
		save.disabled = true;
		const began = Date.now();
		let spoke = 0;
		showMeter((back) => levels[levels.length - 1 - back]);
		const listen = setInterval(() => {
			ear.getFloatTimeDomainData(wave);
			const loud = Math.sqrt(wave.reduce((a, x) => a + x * x, 0) / wave.length), now = Date.now();
			levels.push(Math.min(1, loud * 8));
			if (loud > 0.02) spoke = now;
			const left = `Say something… ${Math.max(1, Math.ceil((10000 - now + began) / 1000))}`;
			if (note.textContent !== left) say(left);
			if ((spoke && now - spoke > 1500) || now - began > 10000 || !card.isConnected || $('settings').hidden) rec.stop();
		}, 1000 / LEVELS_PER_SEC);
		await stopped;
		clearInterval(listen);
		ctx.close();
		stream.getTracks().forEach((t) => t.stop());
		recording = null;
		test.textContent = 'Test';
		test.disabled = true;
		middle.replaceChildren(el('span', 'srv-spin'));
		say('');
		try {
			const audio = await new Promise((done) => { const r = new FileReader(); r.onload = () => done(r.result.split(',')[1]); r.readAsDataURL(new Blob(parts)); });
			const ext = /mp4/.test(rec.mimeType) ? 'mp4' : /ogg/.test(rec.mimeType) ? 'ogg' : 'webm';
			const res = await settingsPost('/api/settings/test', { group: id, values: values(), audio, ext }, pin);
			const heard = res && (await res.json()).text;
			if (res) say(heard ? `Heard: “${heard}”` : 'The server answered, but heard no words. Try again a bit louder.', heard ? 'ok' : 'err');
		} catch (e) { say(e.message, 'err'); }
		middle.replaceChildren();
		test.disabled = save.disabled = false;
	};
	test.onclick = () => (pick.value === 'default' ? testDevice() : id === 'tts' ? testServer() : id === 'stt' ? testSpeech() : busy('Testing…', async () => {
		const res = await settingsPost('/api/settings/test', { group: id, values: values() }, pin);
		if (!res) { say(''); return; }
		say('Sent. It should be on your phone now.', 'ok');
	}));
	form.onsubmit = (e) => {
		e.preventDefault();
		busy('Saving…', async () => {
			const sent = values();
			if (!await settingsPost('/api/settings', { group: id, values: sent }, pin)) { say(''); return; }
			if (id === 'tts') localStorage.setItem('tether.voice', 'server');
			if (sent.TTS_KEY !== undefined) testClips.clear(); // made with the old key
			toast(`${spec.title} saved${sent.NTFY_REPLY_TOPIC === '' ? '. Answer buttons are off: their token was for the old server' : ''}`);
			renderServers();
		});
	};
	const foot = el('div', 'srv-foot');
	if (data.on) {
		const reset = el('button', 'btn danger srv-reset', 'Reset');
		reset.type = 'button';
		reset.onclick = () => {
			if (!confirm(`Reset ${spec.title.toLowerCase()}? Its address and key are deleted from the server.`)) return;
			busy('Resetting…', async () => {
				if (!await settingsPost('/api/settings', { group: id, remove: true }, pin)) { say(''); return; }
				if (id === 'tts') localStorage.removeItem('tether.voice');
				toast(`${spec.title} reset`);
				renderServers();
			});
		};
		foot.append(reset);
		if (id === 'ntfy') { // stops and starts the alerts, keeping the server
			kinds = alertKinds(data);
			const label = el('label', 'set-toggle srv-toggle'), on = el('input'), word = el('span');
			const show = () => { on.checked = !data.paused; word.textContent = data.paused ? 'Disabled' : 'Enabled'; for (const input of [...inputs.values(), ...kinds.querySelectorAll('input')]) input.disabled = data.paused; name.lastChild.textContent = data.paused ? 'Disabled' : spec.status(saved); };
			label.title = 'Turn phone alerts on or off';
			on.type = 'checkbox';
			show();
			on.onchange = async () => {
				try { data.paused = !(await api('/api/push', { on: on.checked })).on; } catch (e) { toast(e.message); }
				show();
			};
			label.append(on, word);
			foot.append(label);
		}
	}
	foot.append(middle, test, save);
	pick.onchange = () => { say(''); testPlayer.pause(); middle.replaceChildren(); draw(); if (id === 'tts') drawVoice(); };
	draw();
	if (id === 'tts') drawVoice();
	if (spec.hint) form.append(el('p', 'srv-hint', spec.hint));
	if (pick.options.length > 1) form.append(picker);
	if (id === 'tts') form.append(deviceVoice); // the speed goes under the fields: it's for every voice
	form.append(fields, ...(kinds ? [kinds] : []), ...(id === 'tts' ? [voiceSpeed] : []), note, foot);
	const body = el('div', 'srv-body'); // slides open: its one row grows from nothing to the form's height
	body.append(form);
	card.append(sum, body);
	return card;
}

async function renderServers() {
	let data;
	try {
		data = await api('/api/settings');
		const push = await api('/api/push');
		Object.assign(data.ntfy, { paused: !push.on, muted: push.muted });
	} catch (e) { toast(e.message); return; }
	for (const id of Object.keys(SERVERS)) {
		const old = $(`srv-${id}`), card = serverCard(id, data[id], data.key ? 'key' : data.pin);
		const was = old.classList.contains('open');
		card.classList.toggle('open', was);
		old.replaceWith(card);
		if (was) { card.offsetHeight; card.classList.remove('open'); } // just saved or reset: slide shut
	}
	$('pin-note').hidden = data.pin;
	renderKeys(data);
	await loadServerVoice();
	renderVoices();
	renderNotify();
}

// Asks before something about the keys; go runs on the tap itself, as browsers want for a key.
function keyDialog(title, text, label, go) {
	const d = $('key-dialog'), b = $('key-go');
	$('key-title').textContent = title;
	$('key-text').textContent = text;
	$('key-code').hidden = true;
	$('key-close').textContent = 'Cancel';
	b.hidden = false;
	b.disabled = false;
	b.textContent = label;
	b.onclick = async () => {
		b.disabled = true;
		try { if (await go(d) !== false) d.close(); } catch (x) { toast(x.message, 8000); }
		b.disabled = false;
	};
	if (!d.open) d.showModal();
}

// The passkeys and security keys that sign in. With one, the PIN no longer does.
async function renderKeys(data) {
	const box = $('keys-card');
	let got;
	try { got = await api('/api/keys'); } catch { return; }
	const needed = data.key ? 'key' : data.pin;
	const change = async (path, body) => {
		const res = await settingsPost(path, body, needed);
		return res && res.json();
	};
	const row = (name, small, button) => {
		const r = el('div', 'set-row'), n = el('span', 'set-name', name);
		n.append(el('small', null, small));
		r.append(n);
		if (button) r.append(button);
		box.append(r);
	};
	const button = (label, act, cls = 'btn') => { const b = el('button', cls, label); b.type = 'button'; b.onclick = act; return b; };
	const day = (t) => new Date(t).toLocaleDateString([], { month: 'short', day: 'numeric' });
	box.replaceChildren();
	for (const k of got.keys) {
		const last = got.keys.length === 1;
		row(k.name, [`Added ${day(k.added)}`, k.used && `used ${day(k.used)}`, k.rp !== got.rp && `for ${k.rp}`].filter(Boolean).join(', '), button('Remove', () => keyDialog(`Remove ${k.name}?`, !last ? "It can't sign in any more. Devices that are signed in stay so." : got.pin ? 'It is the last one, so the PIN signs in again.' : 'It is the last one and no PIN is set, so anyone who can open this page can type into Claude.', 'Remove', async () => {
			if (!await change('/api/key/remove', { id: k.id })) return false;
			toast(`${k.name} removed`);
			renderServers();
			return true;
		})));
	}
	row(got.keys.length ? 'Add another' : 'Passkey or security key', got.keys.length ? 'Another device or a spare key, in case you lose one' : keysWork() ? 'Sign in with Face ID, a fingerprint or a YubiKey instead of the PIN' : NO_KEYS, keysWork() && button('Add', () => keyDialog(
		got.keys.length ? 'Add another key' : 'Sign in with a key',
		got.keys.length ? 'Your browser asks which one to use next.' : `${got.pin ? 'The PIN stops working for signing in. ' : ''}If you lose the key, "tether key --code" on the computer lets you back in. Your browser asks which one to use next.`,
		'Add', async () => {
			if (needed && !settingsPIN) { // first this, as each use of a key needs a tap of its own
				if (await askPIN(needed) === null) return false;
				if (needed === 'key') { $('key-text').textContent = 'Thanks. Now the new key: tap Add again.'; return false; }
			}
			if (!await change('/api/key/add', await makeKey(await api('/api/key/challenge', {})))) return false;
			toast('Key added');
			renderServers();
			return true;
		})));
	if (got.keys.length) row('Sign in another device', 'A one-time code for its sign-in page', button('Get code', () => keyDialog('Sign in another device', 'Makes a code that works once, for the next 10 minutes. Only use it on a device of yours.', 'Get code', async () => {
		const made = await change('/api/key/code', {});
		if (!made) return false;
		$('key-text').textContent = 'On the other device, tap "Use a one-time code" and enter this. It works once, for the next 10 minutes.';
		$('key-code').textContent = made.code;
		$('key-code').hidden = false;
		$('key-go').hidden = true;
		$('key-close').textContent = 'Done';
		return false;
	})));
}

// What tether needs on the server, with the missing hooks added in one tap once you've seen them.
async function renderSetup() {
	const box = $('setup-card');
	let data;
	try { data = await api('/api/setup'); } catch { return; } // can't tell: nothing to show
	const row = (label, text, ok) => {
		const r = el('div', 'set-row');
		const name = el('span', 'set-name', label);
		name.append(el('small', null, text));
		r.append(name, el('span', `set-state ${ok ? 'on' : 'bad'}`, ok ? 'OK' : 'Needs a fix'));
		return r;
	};
	const h = data.hooks;
	const hooks = row('Claude Code hooks', h.error || (h.ok ? 'Claude Code tells tether what each session is doing' : 'Without them tether can\'t show chats or what each session is doing'), h.ok);
	box.replaceChildren(row('tmux', data.tmux.text, data.tmux.ok), row('Claude Code', data.claude.text, data.claude.ok), hooks);
	// Optional: chats show their model and effort, and the usage bars fill, with the status line. A
	// status line of your own may pass the JSON on from a script tether can't see into, so the note
	// can be hidden for good on this device.
	const LINE_KEY = 'tether.setup.statusline';
	const noLine = h.statusLine === false, muted = noLine && localStorage.getItem(LINE_KEY) === 'hidden';
	const line = noLine && !muted;
	if (line) {
		const r = row('Status line', "Optional: model and effort in chats need the status line to pass its JSON to tether limits. Run tether install, or see Hooks in the docs if you have a status line of your own.", true);
		const hide = el('button', 'btn ghost', 'Hide');
		hide.type = 'button';
		hide.setAttribute('aria-label', 'Hide the status line note');
		hide.onclick = () => { localStorage.setItem(LINE_KEY, 'hidden'); renderSetup(); };
		r.lastChild.replaceWith(hide);
		box.append(r);
	}
	// The way back is a link at the foot of Settings, there only while the note is hidden, so Setup
	// itself still goes once nothing needs a fix.
	$('set-notes').hidden = !muted;
	$('set-notes-show').onclick = () => { localStorage.removeItem(LINE_KEY); renderSetup(); };
	$('set-setup').hidden = data.tmux.ok && data.claude.ok && h.ok && !line; // only there while something needs a fix, or with the status line note until it's hidden
	if (h.ok || h.error) return;
	const add = el('button', 'btn primary', 'Add hooks');
	hooks.lastChild.replaceWith(add);
	add.onclick = () => {
		const more = el('div', 'setup-hooks');
		const go = el('button', 'btn primary', `Add to settings.json`);
		more.append(el('p', null, `This goes into ${h.missing.length === 1 ? 'the' : 'each of the'} ${h.missing.join(', ')} hook list${h.missing.length === 1 ? '' : 's'} in ${h.path}. Nothing else in the file changes.`), el('pre', null, h.entry), go);
		go.onclick = async () => {
			go.disabled = true;
			try {
				await api('/api/setup/hooks', { sum: h.sum });
				toast('Hooks added. Sessions started from now on use them.');
			} catch (e) { toast(e.message); }
			renderSetup();
		};
		add.remove();
		hooks.after(more);
	};
}

function openSettings() {
	$('settings').hidden = false;
	scrollTo(0, 0);
	renderThemes(); // the page is showing, so the theme row can be measured
	renderServers();
	renderSetup();
}
function closeSettings() {
	if ($('settings').hidden) return;
	$('settings').hidden = true;
	testPlayer.pause();
	settingsPIN = '';
	$('settings').querySelectorAll('.srv').forEach((d) => { d.classList.remove('open'); d.firstChild.setAttribute('aria-expanded', 'false'); });
}
$('settings-btn').onclick = () => { location.hash = '#/settings'; };
$('settings-back').onclick = () => go('');

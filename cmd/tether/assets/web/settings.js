// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/settings.js
// The settings page: setup checks, and the servers for car mode's voice, transcription and phone
// alerts. The switches and pickers on it belong to home.js, alerts.js, car.js and main.js.

'use strict';

// Each server's card. A preset decides the address and which fields show; "own" asks for the address.
// A field: [setting, label, placeholder, options].
const SERVERS = {
	tts: {
		title: 'Server voice', off: 'Not set up. Car mode uses this device\'s own voices.',
		hint: 'A more natural voice for car mode, from OpenAI, ElevenLabs or a server you run, like Kokoro-FastAPI or LocalAI.',
		presets: { openai: 'OpenAI', elevenlabs: 'ElevenLabs', own: 'My own server' },
		preset: (v) => (v.TTS_PROVIDER === 'elevenlabs' ? 'elevenlabs' : v.TTS_URL && v.TTS_URL !== 'https://api.openai.com/v1' ? 'own' : 'openai'),
		values: (p) => ({ TTS_PROVIDER: p === 'elevenlabs' ? p : 'openai', TTS_URL: '' }),
		fields: (p) => [
			p === 'own' && ['TTS_URL', 'Server address', 'http://127.0.0.1:8880/v1', { type: 'url' }],
			['TTS_KEY', 'API key', p === 'own' ? 'Only if your server needs one' : p === 'openai' ? 'sk-…' : '', { secret: true }],
			['TTS_VOICE', p === 'elevenlabs' ? 'Voice ID' : 'Voice', { openai: 'alloy', elevenlabs: 'From the voice\'s page on ElevenLabs', own: 'af_heart' }[p]],
			['TTS_MODEL', 'Model', { openai: 'tts-1', elevenlabs: 'eleven_flash_v2_5', own: 'kokoro' }[p], { optional: p !== 'own' }],
			['TTS_NAME', 'Name to show', 'Same as the voice', { optional: true }],
		],
		status: (v) => v.TTS_NAME || v.TTS_VOICE,
	},
	stt: {
		title: 'Speech to text', off: 'Not set up. The mic uses the browser\'s own recognition.',
		hint: 'Turns what you say into text when the browser\'s own recognition doesn\'t work, with OpenAI or a Whisper server you run.',
		presets: { openai: 'OpenAI', own: 'My own server' },
		preset: (v) => (v.STT_URL && v.STT_URL !== 'https://api.openai.com/v1' ? 'own' : 'openai'),
		values: () => ({ STT_URL: '' }),
		fields: (p) => [
			p === 'own' && ['STT_URL', 'Server address', 'http://127.0.0.1:8000/v1', { type: 'url' }],
			['STT_KEY', 'API key', p === 'own' ? 'Only if your server needs one' : 'sk-…', { secret: true }],
			['STT_MODEL', 'Model', 'whisper-1', { optional: true }],
		],
		status: (v) => v.STT_MODEL || 'whisper-1',
	},
	ntfy: {
		title: 'Phone alerts', off: 'Not set up. Get a push when a session needs you.',
		hint: 'Install the ntfy app on your phone and subscribe to the same topic there. On ntfy.sh anyone who knows a topic can read it, so pick a name nobody would guess.',
		presets: { ntfysh: 'ntfy.sh', own: 'My own server' },
		preset: (v) => (v.NTFY_URL && v.NTFY_URL !== 'https://ntfy.sh' ? 'own' : 'ntfysh'),
		values: () => ({ NTFY_URL: 'https://ntfy.sh' }),
		fields: (p) => [
			p === 'own' && ['NTFY_URL', 'Server address', 'https://ntfy.example.com', { type: 'url' }],
			['NTFY_TOPIC', 'Topic', 'tether-x7k2m9'],
			['NTFY_TOKEN', 'Access token', 'Only if the topic needs one', { secret: true, optional: true }],
			['TETHER_URL', 'This page\'s address', 'https://tether.example.com', { type: 'url', optional: true, initial: location.origin, note: 'Opened when you tap an alert' }],
			['NTFY_REPLY_TOPIC', 'Reply topic', '', { optional: true, note: 'Adds Approve and Deny buttons to alerts' }],
			['NTFY_REPLY_TOKEN', 'Reply token', '', { secret: true, optional: true, note: 'Write-only, as it travels inside every alert' }],
		],
		status: (v) => v.NTFY_TOPIC,
	},
};

let settingsPIN = ''; // kept until you leave the page, so it's asked for once

// Asks for the PIN when one is set and it hasn't been given yet; null when you cancel.
function askPIN(needed) {
	if (!needed || settingsPIN) return Promise.resolve(settingsPIN);
	const d = $('pin-dialog'), input = $('pin-input');
	input.value = '';
	d.returnValue = '';
	d.showModal();
	return new Promise((done) => {
		d.onclose = () => { settingsPIN = d.returnValue === 'ok' ? input.value : ''; done(settingsPIN || null); };
	});
}
$('pin-form').onsubmit = (e) => { e.preventDefault(); $('pin-dialog').close('ok'); };
$('pin-cancel').onclick = () => $('pin-dialog').close();

async function settingsPost(path, body, pin) {
	const given = await askPIN(pin);
	if (given === null) return null;
	const res = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ...body, pin: given }) });
	if (res.status === 401) { location.reload(); return null; }
	if (res.ok) return res;
	if (res.status === 403) settingsPIN = ''; // wrong PIN: ask again next time
	throw new Error((await res.json().catch(() => ({}))).error || `HTTP ${res.status}`);
}

function serverCard(id, data, pin) {
	const spec = SERVERS[id], saved = data.values;
	const card = el('details', 'set-card srv');
	card.id = `srv-${id}`;
	const sum = el('summary', 'set-row');
	const name = el('span', 'set-name', spec.title);
	name.append(el('small', null, data.on ? '' : spec.off));
	if (data.on) name.lastChild.append(`${spec.presets[spec.preset(saved)]} · ${spec.status(saved)}`);
	sum.append(name, el('span', `set-state${data.on ? ' on' : ''}`, data.on ? 'On' : 'Set up'));
	const form = el('form', 'srv-form');
	form.autocomplete = 'off';
	const pick = el('select');
	pick.setAttribute('aria-label', `${spec.title} provider`);
	for (const [k, label] of Object.entries(spec.presets)) pick.append(new Option(label, k));
	pick.value = spec.preset(saved);
	const fields = el('div', 'srv-fields');
	const inputs = new Map();
	const draw = () => {
		const same = pick.value === spec.preset(saved); // another provider starts empty: its voices and models are its own
		inputs.clear();
		fields.replaceChildren(...spec.fields(pick.value).filter(Boolean).map(([key, label, ph, o = {}]) => {
			const row = el('label', 'srv-field');
			const cap = el('span', 'srv-label', label);
			if (o.optional) cap.append(el('i', null, 'optional'));
			const input = el('input');
			input.type = o.secret ? 'password' : o.type || 'text';
			input.autocomplete = o.secret ? 'new-password' : 'off';
			input.spellcheck = false;
			input.autocapitalize = 'off';
			const kept = same && o.secret && data.set.includes(key);
			input.placeholder = kept ? 'Saved. Leave empty to keep it' : ph;
			input.value = (same && saved[key]) || (!data.on && o.initial) || '';
			inputs.set(key, input);
			row.append(cap, input);
			if (o.note) row.append(el('small', null, o.note));
			if (kept) {
				input.dataset.kept = '1';
				const clear = el('button', 'srv-clear', 'Clear the saved one');
				clear.type = 'button';
				clear.onclick = (e) => { e.preventDefault(); delete input.dataset.kept; input.placeholder = 'Will be cleared when you save'; clear.remove(); };
				row.append(clear);
			}
			return row;
		}));
	};
	pick.onchange = draw;
	draw();
	const values = () => {
		const out = spec.values(pick.value);
		for (const [key, input] of inputs) if (input.value.trim() || !input.dataset.kept) out[key] = input.value.trim(); // a kept key is left out, so the server keeps it
		return out;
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
	test.onclick = () => busy('Testing…', async () => {
		const res = await settingsPost('/api/settings/test', { group: id, values: values() }, pin);
		if (!res) { say(''); return; }
		if (id !== 'tts') { say(id === 'ntfy' ? 'Sent. It should be on your phone now.' : 'It works.', 'ok'); return; }
		say('It works.', 'ok');
		const player = el('audio');
		player.controls = player.autoplay = true;
		player.src = URL.createObjectURL(await res.blob());
		note.append(player);
	});
	form.onsubmit = (e) => {
		e.preventDefault();
		busy('Saving…', async () => {
			if (!await settingsPost('/api/settings', { group: id, values: values() }, pin)) { say(''); return; }
			if (id === 'tts' && !localStorage.getItem('tether.voice')) localStorage.setItem('tether.voice', 'server'); // a voice you just set up is one you want to hear
			toast(`${spec.title} saved`);
			renderServers();
		});
	};
	const foot = el('div', 'srv-foot');
	if (data.on) {
		const remove = el('button', 'btn ghost srv-remove', 'Remove');
		remove.type = 'button';
		remove.onclick = () => {
			if (!confirm(`Remove ${spec.title.toLowerCase()}? Its address and key are deleted from the server.`)) return;
			busy('Removing…', async () => {
				if (!await settingsPost('/api/settings', { group: id, remove: true }, pin)) { say(''); return; }
				toast(`${spec.title} removed`);
				renderServers();
			});
		};
		foot.append(remove);
	}
	foot.append(test, save);
	form.append(el('p', 'srv-hint', spec.hint), pick, fields, note, foot);
	card.append(sum, form);
	return card;
}

async function renderServers() {
	let data;
	try { data = await api('/api/settings'); } catch (e) { toast(e.message); return; }
	for (const id of Object.keys(SERVERS)) $(`srv-${id}`).replaceWith(serverCard(id, data[id], data.pin));
	$('pin-note').hidden = data.pin;
	await loadServerVoice();
	renderVoices();
	renderNotify();
}

// What tether needs on the server, with the missing hooks added in one tap once you've seen them.
async function renderSetup() {
	const box = $('setup-card');
	let data;
	try { data = await api('/api/setup'); } catch (e) { box.replaceChildren(el('p', 'set-row set-note', e.message)); return; }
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
	$('set-setup').classList.toggle('done', data.tmux.ok && data.claude.ok && h.ok); // all good: it moves to the end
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
	settingsPIN = '';
	$('settings').querySelectorAll('.srv').forEach((d) => { d.open = false; });
}
$('settings-btn').onclick = () => { location.hash = '#/settings'; };
$('settings-back').onclick = () => go('');

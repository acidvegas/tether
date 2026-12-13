// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/car.js
// Car mode: the phone speaks for the open session, with its own voices or a server voice. At the end of each
// turn, Claude Haiku turns the reply into a line or two worth hearing; permission prompts and
// Claude's questions are read out as they appear. On per session, per device.

'use strict';

const carOn = (name) => localStorage.getItem(`tether.car.${name}`) === '1';

// What can be said out loud: code is pointed at, never read, and hashes and ids are dropped.
function speakable(text) {
	return text
		.replace(/```[\s\S]*?(```|$)/g, ' Look at the code block on the screen. ')
		.replace(/`([^`\n]+)`/g, (m, c) => /^[A-Za-z][\w.-]{0,24}$/.test(c) ? c : 'the code on screen') // a plain word like `main` is just said
		.replace(/\b[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}\b/gi, '')
		.replace(/\b(?=[0-9a-f]*\d)(?=[0-9a-f]*[a-f])[0-9a-f]{7,64}\b/gi, '') // commit hashes, uuids' parts
		.replace(/\b(toolu|msg|req)_\w+/g, '')
		.replace(/[*_#>|]/g, '')
		.replace(/\(\s*(see\s*)?\)/gi, '')
		.replace(/\s+([.,?!])/g, '$1')
		.replace(/\s{2,}/g, ' ')
		.trim();
}

// The voice and speed picked in Settings, per device: a phone voice, or the server voice
// (tts.env on the server, see README) when one is set up.
const voiceRate = () => +(localStorage.getItem('tether.voice.rate') || 0.95);
const voiceFor = () => {
	const uri = localStorage.getItem('tether.voice');
	return uri ? speechSynthesis.getVoices().find((x) => x.voiceURI === uri) : null;
};
let serverVoice = null; // its name, when the server has one
api('/api/voice/info').then((r) => { serverVoice = r.server ? r.name : null; }).catch(() => {});
const useServerVoice = () => serverVoice && localStorage.getItem('tether.voice') === 'server';

// Phone voices say one sentence at a time with a short breath between them; one long utterance runs
// them together. A server voice gets the whole text, since its model paces itself.
const SENTENCE_GAP = 400;
let speechQueue = [];
let speaking = false;

// Server voice audio plays in one audio element, which a tap unlocks for later (see below).
const carAudio = new Audio();
const SILENT_AUDIO = 'data:audio/mp4;base64,AAAAHGZ0eXBNNEEgAAACAE00QSBpc29taXNvMgAAAxNtb292AAAAbG12aGQAAAAAAAAAAAAAAAAAAAPoAAAAyAABAAABAAAAAAAAAAAAAAAAAQAAAAAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAACAAACPXRyYWsAAABcdGtoZAAAAAMAAAAAAAAAAAAAAAEAAAAAAAAAyAAAAAAAAAAAAAAAAQEAAAAAAQAAAAAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAEAAAAAAAAAAAAAAAAAAACRlZHRzAAAAHGVsc3QAAAAAAAAAAQAAAMgAAAQAAAEAAAAAAbVtZGlhAAAAIG1kaGQAAAAAAAAAAAAAAAAAAF3AAAAWwFXEAAAAAAAtaGRscgAAAAAAAAAAc291bgAAAAAAAAAAAAAAAFNvdW5kSGFuZGxlcgAAAAFgbWluZgAAABBzbWhkAAAAAAAAAAAAAAAkZGluZgAAABxkcmVmAAAAAAAAAAEAAAAMdXJsIAAAAAEAAAEkc3RibAAAAGpzdHNkAAAAAAAAAAEAAABabXA0YQAAAAAAAAABAAAAAAAAAAAAAQAQAAAAAF3AAAAAAAA2ZXNkcwAAAAADgICAJQABAASAgIAXQBUAAAAAAH0AAAAFRwWAgIAFEwhW5QAGgICAAQIAAAAgc3R0cwAAAAAAAAACAAAABQAABAAAAAABAAACwAAAABxzdHNjAAAAAAAAAAEAAAABAAAABgAAAAEAAAAsc3RzegAAAAAAAAAAAAAABgAAABUAAAAEAAAABAAAAAQAAAAEAAAABAAAABRzdGNvAAAAAAAAAAEAAAM/AAAAGnNncGQBAAAAcm9sbAAAAAIAAAAB//8AAAAcc2JncAAAAAByb2xsAAAAAQAAAAYAAAABAAAAYnVkdGEAAABabWV0YQAAAAAAAAAhaGRscgAAAAAAAAAAbWRpcmFwcGwAAAAAAAAAAAAAAAAtaWxzdAAAACWpdG9vAAAAHWRhdGEAAAABAAAAAExhdmY2MC4xNi4xMDAAAAAIZnJlZQAAADFtZGF03gIATGF2YzYwLjMxLjEwMgACMEAOARggBwEYIAcBGCAHARggBwEYIAc=';

// Browsers only let a page make sound after a tap. Car mode stays on across reloads, so the first
// tap anywhere after one unlocks the speech voice and the audio element for later.
let carUnlocked = false;
function unlockSpeech() {
	if (!carAudio.src || carAudio.ended || carAudio.paused) { carAudio.src = SILENT_AUDIO; carAudio.play().catch(() => {}); }
	if ('speechSynthesis' in window) speechSynthesis.speak(new SpeechSynthesisUtterance(''));
}
document.addEventListener('pointerdown', () => { if (!carUnlocked) { carUnlocked = true; unlockSpeech(); } }, { passive: true });

function speak(text) {
	if (!text) return;
	const said = speakable(text);
	if (!said) return;
	if (useServerVoice()) speechQueue.push({ text: said, server: true });
	else speechQueue.push(...(said.match(/[^.!?]+[.!?]+["')\]]*|[^.!?]+$/g) || [said]).map((x) => x.trim()).filter(Boolean).map((x) => ({ text: x })));
	if (!speaking) speakNext();
}

async function speakNext() {
	const item = speechQueue.shift();
	if (!item) { speaking = false; return; }
	speaking = true;
	if (item.server) {
		try {
			const url = `/api/voice?${new URLSearchParams({ text: item.text })}`;
			const res = await fetch(url); // made first, so the player's own requests hit the server's cache
			if (!res.ok) throw new Error(`HTTP ${res.status}`);
			carAudio.src = url;
			carAudio.playbackRate = voiceRate() / 0.95;
			carAudio.onended = carAudio.onerror = () => setTimeout(speakNext, SENTENCE_GAP);
			await carAudio.play();
			return;
		} catch { /* the server voice failed: the phone's voice says it instead */ }
	}
	const u = new SpeechSynthesisUtterance(item.text);
	u.rate = voiceRate();
	const voice = voiceFor();
	if (voice) { u.voice = voice; u.lang = voice.lang; }
	u.onend = u.onerror = () => setTimeout(speakNext, SENTENCE_GAP);
	speechSynthesis.speak(u);
}

function stopSpeaking() {
	speechQueue = [];
	speaking = false;
	carAudio.pause();
	speechSynthesis?.cancel();
}

// Settings: the server voice, the voices the browser offers, and the speed. Some browsers fill the
// list in late, so it is asked for again a few times.
function renderVoices(tries = 0) {
	const pick = $('voice-pick'), note = $('voice-note');
	const voices = 'speechSynthesis' in window ? speechSynthesis.getVoices().filter((x) => /^en/i.test(x.lang)).sort((a, b) => a.name.localeCompare(b.name)) : [];
	if (!voices.length && tries < 8 && 'speechSynthesis' in window) setTimeout(() => renderVoices(tries + 1), 250);
	const cur = localStorage.getItem('tether.voice') || '';
	const opts = [new Option('Default voice', '')];
	if (serverVoice) opts.push(new Option(`${serverVoice} (server)`, 'server', false, cur === 'server'));
	opts.push(...voices.map((x) => new Option(`${x.name}${/premium/i.test(x.voiceURI) ? ' (Premium)' : /enhanced/i.test(x.voiceURI) ? ' (Enhanced)' : ''} · ${x.lang}`, x.voiceURI, false, x.voiceURI === cur)));
	pick.replaceChildren(...opts);
	pick.hidden = opts.length < 2;
	note.hidden = opts.length > 1;
	note.textContent = 'This browser offers tether no voices to choose from, so car mode uses its default voice.';
	$('voice-rate').value = voiceRate();
	$('voice-rate-val').textContent = `${voiceRate().toFixed(2)}×`;
	const name = useServerVoice() ? serverVoice : voices.find((x) => x.voiceURI === cur)?.name || 'Default';
	$('voice-val').textContent = `${name} · ${voiceRate().toFixed(2)}×`;
}
if ('speechSynthesis' in window) speechSynthesis.onvoiceschanged = () => { if ($('settings-dialog').open) renderVoices(); };
$('voice-pick').onchange = (e) => { e.target.value ? localStorage.setItem('tether.voice', e.target.value) : localStorage.removeItem('tether.voice'); renderVoices(8); };
$('voice-rate').oninput = (e) => { localStorage.setItem('tether.voice.rate', e.target.value); renderVoices(8); };
$('voice-test').onclick = () => { stopSpeaking(); unlockSpeech(); speak('Claude finished. I fixed the bug and the tests pass. The diff is on the screen if you want a look.'); };

const CAR = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 16V12l2-5h10l2 5v4M3 16h18v2H3zM7.5 16v2.5M16.5 16v2.5M5 12h14"/></svg>';

function carMenu() {
	const on = view && carOn(view.name);
	const label = on ? 'Turn off car mode' : 'Car mode';
	$('car-item').innerHTML = CAR + `<span class="label">${label}</span>`;
	$('car-item').title = label;
}

$('car-item').onclick = () => {
	if (!view) return;
	const key = `tether.car.${view.name}`;
	if (carOn(view.name)) {
		localStorage.removeItem(key);
		stopSpeaking();
		toast('Car mode off');
	} else {
		localStorage.setItem(key, '1');
		unlockSpeech();
		speak('Car mode on.'); // speaking from a tap is what lets iPhones speak later without one
		if (view.chat) view.chat.car = { state: view.chat.state, prompt: '' };
	}
	$('menu').hidden = true;
	carMenu();
};

// The words for a prompt on screen: what Claude wants to do, then the choice.
function promptSpeech(v, prompt) {
	const tool = [...v.chat.tools.values()].reverse().find((t) => (t.item || t.card).classList.contains('running'));
	const head = tool && (tool.item || tool.card).querySelector('.tool-head');
	const name = head?.querySelector('.tool-name')?.textContent || '';
	const sum = (head?.querySelector('.tool-sum')?.textContent || '').replace(/^ · /, '');
	if (!tool) return `${prompt.question} ${prompt.options.map((o) => o.label).join(', or ')}?`;
	const cmd = (tool.code || '').replace(/\s+/g, ' ').trim();
	const isCmd = !sum || (cmd && cmd.startsWith(sum.replace(/…$/, '').slice(0, 30))); // no description: the summary is the command itself
	const what = name === 'Bash' ? (isCmd ? 'run the command on the screen' : `run a command: ${sum}`) : name ? `use ${name}${sum && !isCmd ? `: ${sum}` : ''}` : sum;
	return `Claude wants to ${what}. Approve or deny?`;
}

// Called after every chat poll with what it returned. Speaks only what is new since car mode was
// turned on and this view went live, never the history.
async function carUpdate(v, data, wasLive) {
	const c = v.chat;
	if (!carOn(v.name) || !wasLive) { c.car = { state: data.state, prompt: '' }; return; }
	const car = c.car || (c.car = { state: data.state, prompt: '' });
	for (const e of data.events) {
		if (e.k !== 'ask' || !e.questions?.length) continue;
		const q = e.questions[0];
		speak(`Claude asks: ${q.question} ${q.options.map((o) => o.label).join(', or ')}?${e.questions.length > 1 ? ` And ${e.questions.length - 1} more on the screen.` : ''}`);
	}
	const openAsk = [...c.asks.values()].some((a) => !a.classList.contains('done')); // read out above, from the transcript
	if (data.state === 'waiting' && data.prompt && !openAsk) {
		const running = [...c.tools].reverse().find(([, t]) => (t.item || t.card).classList.contains('running'));
		const key = JSON.stringify([data.prompt.question, data.prompt.options.map((o) => o.label), running?.[0] || '']);
		if (key !== car.prompt) { car.prompt = key; speak(promptSpeech(v, data.prompt)); }
	} else car.prompt = '';
	const was = car.state;
	car.state = data.state;
	if (data.state === 'idle' && (was === 'working' || data.events.some((e) => e.k === 'text'))) { // a short turn can finish between two polls
		try {
			const r = await api(`/api/speech?${new URLSearchParams({ name: v.name })}`);
			if (r.key !== car.spoken && carOn(v.name)) { car.spoken = r.key; speak(r.text); }
		} catch (x) { speak('I could not summarize that reply.'); }
	}
}

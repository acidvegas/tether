// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/car.js
// Car mode: the phone speaks for the open session with its own built-in voices. At the end of each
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

function speak(text) {
	if (!text || !('speechSynthesis' in window)) return;
	const u = new SpeechSynthesisUtterance(speakable(text));
	u.rate = 1.05;
	speechSynthesis.speak(u);
}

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
		speechSynthesis?.cancel();
		toast('Car mode off');
	} else {
		localStorage.setItem(key, '1');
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

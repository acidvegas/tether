// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/work.js
// Claude's to-do list above the message box, its subagents, the permission mode, and side questions.

'use strict';

// ---------- to-dos ----------

const todosDismissed = new Map(); // session name: the list as it was when it was closed
const TODO_MARKS = { completed: '✓', in_progress: '●', pending: '' };

function todoList(v, data) {
	let box = $('todos');
	if (!box) {
		box = el('details', 'todos');
		box.id = 'todos';
		const head = el('summary'), x = el('button', 'cache-hint-x', '✕');
		x.type = 'button';
		x.setAttribute('aria-label', 'Dismiss');
		x.onclick = (e) => { e.preventDefault(); todosDismissed.set(box.dataset.name, box.dataset.key); box.hidden = true; };
		head.append(el('b'), el('span', 'todos-now'), x);
		box.append(head, el('ul', 'todos-list'));
		$('compose').before(box);
	}
	const list = data.todos || [], key = JSON.stringify(list), done = list.filter((t) => t.status === 'completed').length;
	box.hidden = !list.length || todosDismissed.get(v.name) === key || (done === list.length && data.state !== 'working');
	if (box.dataset.name !== v.name) box.open = false;
	if (box.hidden || (box.dataset.key === key && box.dataset.name === v.name)) return;
	Object.assign(box.dataset, { key, name: v.name });
	const now = list.find((t) => t.status === 'in_progress');
	box.querySelector('b').textContent = `${done} of ${list.length} done`;
	box.querySelector('.todos-now').textContent = now ? now.activeForm || now.subject : '';
	box.querySelector('.todos-list').replaceChildren(...list.map((t) => {
		const li = el('li', t.status);
		li.append(el('span', 'todo-mark', TODO_MARKS[t.status]), el('span', null, t.subject));
		return li;
	}));
}

// ---------- subagents ----------

const AGENT_TOOLS = new Set(['Agent', 'Task']);

// A subagent in the chat, outside the folded line like a file change; a tap shows what it's doing.
function agentCard(v, e) {
	endGroup(v);
	const card = agentButton(v, { tool: e.id, about: e.summary || '', type: e.name });
	card.classList.add('running');
	$('chat-log').append(card);
	v.chat.tools.set(e.id, { agent: card });
}

function agentButton(v, a) {
	const card = el('button', 'agent-card');
	card.type = 'button';
	card.append(el('span', 'tool-dot', '●'), el('span', 'agent-about', a.about || 'Agent'), el('span', 'agent-more'));
	card.onclick = () => openAgent(v.name, a);
	return card;
}

// One in the background only says that it started; Claude Code's notice says when it ended.
function agentResult(card, e) {
	if (!e.error && /^Async agent launched/.test(e.text || '')) return;
	agentEnded(card, e.error);
}

function agentEnded(card, failed) {
	card.classList.remove('running');
	card.classList.toggle('failed', !!failed);
}

const agentOpen = { timer: 0, at: null }; // the one in the dialog

function openAgent(name, a) {
	$('agent-title').textContent = a.about || 'Agent';
	$('agent-sub').textContent = 'Loading…';
	$('agent-log').replaceChildren();
	const chat = { tools: new Map(), asks: new Map(), group: null, followed: null, prevTS: 0, pending: [], said: [], folds: [], live: false };
	agentOpen.at = { v: { name, chat }, tool: a.tool, offset: 0 };
	if (!$('agent-dialog').open) $('agent-dialog').showModal();
	drawAgent();
}

async function drawAgent() {
	clearTimeout(agentOpen.timer);
	const at = agentOpen.at, dialog = $('agent-dialog'), box = $('agent-log');
	if (!at || !dialog.open) return;
	let data, gone = '';
	try { data = await api(`/api/agent?${new URLSearchParams({ name: at.v.name, tool: at.tool, offset: at.offset })}`); } catch (x) { gone = x.message; }
	if (agentOpen.at !== at || !dialog.open) return;
	if (data) {
		at.offset = data.offset;
		const end = dialog.scrollHeight - dialog.scrollTop - dialog.clientHeight < 40;
		const log = $('chat-log');
		log.id = ''; // drawn like the chat, which draws into $('chat-log')
		box.id = 'chat-log';
		try {
			for (const e of data.events) renderEvent(at.v, e);
			if (data.agent.done) endGroup(at.v);
			else if (at.v.chat.group) at.v.chat.group.el.open = true;
		} finally {
			box.id = 'agent-log';
			log.id = 'chat-log';
		}
		$('agent-sub').textContent = `${data.agent.type ? `${data.agent.type} · ` : ''}${data.agent.done ? 'finished' : `started ${ago(Date.parse(data.agent.since))}`}`;
		if (end) dialog.scrollTop = dialog.scrollHeight;
		if (data.agent.done && !data.more) return;
	} else if (!at.offset) $('agent-sub').textContent = gone; // it may not have written anything yet
	agentOpen.timer = setTimeout(drawAgent, data?.more ? 0 : 2000);
}

$('agent-close').onclick = () => $('agent-dialog').close();

// ---------- permission mode ----------

const PERM_MODES = [
	['manual', 'Manual', 'Asks before it changes files or runs commands'],
	['accept', 'Accept edits', 'Changes files without asking'],
	['plan', 'Plan', 'Only looks around and makes a plan first'],
	['auto', 'Auto', 'Goes ahead, with a safety check on each action'],
	['bypass', 'Bypass', 'Never asks. Only in a session started with it'],
];

const CODEX_MODES = [
	['workspace', 'Ask for approval', 'Can edit the workspace. Asks for network access and changes outside it.'],
	['review', 'Approve for me', 'Codex reviews approval requests and asks you about risky actions.'],
	['full', 'Full Access', 'Can edit files anywhere and use the network without asking.'],
	['readonly', 'Read Only', 'Asks before editing files or using the network.'],
];

function permMode(v, mode) {
	const item = $('perm-item'), chip = $('perm-chip'), modes = v?.codex ? CODEX_MODES : PERM_MODES;
	if (v) v.perm = mode || v.perm; // a prompt over Claude Code's footer hides it for a moment
	const now = modes.find((m) => m[0] === v?.perm)?.[1] || (v?.codex && mode === 'custom' ? 'Custom' : '');
	item.hidden = !now && !(v?.codex && v.chat?.transcript);
	item.querySelector('.model-now').textContent = now;
	chip.hidden = v?.codex ? item.hidden : !['plan', 'accept'].includes(v?.perm);
	chip.textContent = now || 'Permissions';
}

function openPermModes() {
	const v = view, box = $('perm-opts'), err = $('perm-err');
	if (!v) return;
	const modes = v.codex ? CODEX_MODES : PERM_MODES, threadId = v.chat?.transcript;
	err.textContent = '';
	box.replaceChildren(...modes.map(([mode, label, about]) => {
		const b = el('button', `ask-opt${mode === v.perm ? ' on' : ''}`, label);
		b.type = 'button';
		b.append(el('small', null, about));
		b.onclick = async () => {
			if (mode === 'full' && !confirm('Enable Full Access for this session? Codex can edit files anywhere and run commands with network access without asking.')) return;
			box.querySelectorAll('button').forEach((x) => { x.disabled = true; });
			err.textContent = '';
			try {
				const body = { name: v.name, mode };
				if (v.codex) Object.assign(body, { threadId, confirmed: mode === 'full' });
				await api('/api/mode', body);
				if (view === v) {
					if (v.codex) {
						if (!v.perm || chipChat(v.name).m?.legacy) permMode(v, mode);
						pollChat(v, true);
					}
					else permMode(v, mode);
				}
				$('perm-dialog').close();
			} catch (x) { err.textContent = x.message; }
			box.querySelectorAll('button').forEach((x) => { x.disabled = false; });
		};
		return b;
	}));
	$('perm-dialog').showModal();
	if (v.codex) box.querySelector('.on')?.focus();
}

$('perm-item').onclick = $('perm-chip').onclick = openPermModes;
$('perm-close').onclick = () => $('perm-dialog').close();

// ---------- side questions ----------

function openSide(question) {
	if (!view) return;
	const dialog = $('side-dialog');
	if (dialog.session !== view.name) { $('side-answer').replaceChildren(); $('side-input').value = ''; }
	dialog.session = view.name;
	if (question) $('side-input').value = question;
	if (!dialog.open) dialog.showModal();
	if (question) $('side-form').requestSubmit();
	else $('side-input').focus();
}

$('side-form').onsubmit = async (e) => {
	e.preventDefault();
	const text = $('side-input').value.trim(), box = $('side-answer'), send = $('side-ask'), name = $('side-dialog').session;
	if (!text || send.disabled) return;
	send.disabled = true;
	box.className = 'side-answer';
	box.textContent = isCodex(name) ? 'Codex is answering…' : 'Claude is answering…';
	try {
		const { answer } = await api('/api/side', { name, text }, 90000);
		if ($('side-dialog').session !== name) { send.disabled = false; return; }
		renderMarkdown(box, answer);
		italicAsides(box);
		box.className = 'side-answer msg-body';
	} catch (x) {
		box.className = 'side-answer ask-err';
		box.textContent = x.message;
	}
	send.disabled = false;
};
$('side-input').addEventListener('keydown', (e) => {
	if (e.key !== 'Enter' || e.isComposing || e.shiftKey === desktop.matches) return; // like the message box
	e.preventDefault();
	$('side-form').requestSubmit();
});
$('side-item').onclick = () => openSide('');
$('side-close').onclick = () => $('side-dialog').close();

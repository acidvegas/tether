// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/rewind.js
// Going back to an earlier message, with Claude Code's /rewind, and the messages that were undone.

'use strict';

const REWIND_ICON = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 14L4 9l5-5"/><path d="M4 9h10.5a5.5 5.5 0 0 1 0 11H11"/></svg>';

// Beside the copy button of each message Claude Code can go back to.
function rewindButton(v, id) {
	const b = el('button', 'msg-copy msg-rewind');
	b.type = 'button';
	b.title = 'Go back to here';
	b.setAttribute('aria-label', 'Go back to here');
	b.innerHTML = REWIND_ICON;
	b.onclick = (e) => { e.stopPropagation(); openRewind(v, id); };
	return b;
}

// Ties a message on screen to its place in the transcript.
function markPrompt(v, wrap, id) {
	if (!id || $('chat-log').querySelector(`[data-prompt="${CSS.escape(id)}"]`)) return; // one message, drawn as several bubbles
	wrap.dataset.prompt = id;
	wrap.querySelector('.msg-user').append(rewindButton(v, id));
}

const REWIND_ACTS = { both: ['Undo messages and file changes', 'btn danger'], chat: ['Undo messages only', 'btn'], code: ['Undo file changes only', 'btn'] };

async function openRewind(v, id) {
	const box = $('rewind-body'), dialog = $('rewind-dialog');
	const say = (text, cls = 'dialog-sub') => box.append(el('p', cls, text));
	box.replaceChildren();
	say('Checking what changes…');
	dialog.showModal();
	const at = dialog.at = {}; // a check still running for another message answers too late
	let offer;
	try { offer = await api('/api/rewind', { name: v.name, id, mode: '' }); } catch (x) {
		if (dialog.at === at) box.replaceChildren(el('p', 'ask-err', x.message));
		return;
	}
	if (dialog.at !== at || !dialog.open) return;
	box.replaceChildren(el('div', 'rewind-quote', dropImageTags(offer.text)));
	say('Claude forgets this message and everything after it. The message goes back in your message box.');
	if (offer.modes.includes('code')) say(`${offer.files}${offer.warn ? ` ${offer.warn}` : ''}`);
	const err = el('p', 'ask-err');
	const acts = el('div', 'rewind-acts');
	for (const mode of offer.modes) {
		const [label, cls] = REWIND_ACTS[mode];
		const b = el('button', cls, label);
		b.type = 'button';
		b.onclick = async () => {
			acts.querySelectorAll('button').forEach((x) => { x.disabled = true; });
			err.textContent = '';
			b.textContent = 'Going back…';
			try { await api('/api/rewind', { name: v.name, id, mode }); } catch (x) {
				err.textContent = x.message;
				b.textContent = label;
				acts.querySelectorAll('button').forEach((x2) => { x2.disabled = false; });
				return;
			}
			if (dialog.at === at) dialog.close();
			if (mode === 'code') { toast('The files are back to before that message'); return; }
			putBack(v.name, offer.text);
			if (view === v) pollChat(v, true);
		};
		acts.append(b);
	}
	box.append(err, acts);
}

// The undone message is there to change and send again, unless you were already typing another.
function putBack(name, text) {
	const plain = dropImageTags(text), draft = localStorage.getItem(draftKey(name));
	if (draft?.trim()) { toast('Your message box already has text: copy the undone message from the chat', 6000); return; }
	localStorage.setItem(draftKey(name), plain);
	if (plain !== text) toast('Attach the picture again before you send it');
	if (view?.name !== name) return;
	$('compose-input').value = plain;
	growCompose();
}

// Folds the messages a rewind undid, from the one with that id to the end. If the history on screen
// starts later, the fold stays open to what loadOlder brings.
function foldUndone(v, id) {
	const c = v.chat, log = $('chat-log'), at = `[data-prompt="${CSS.escape(id)}"]`;
	if (c.folds.some((f) => f.id === id)) return;
	const from = log.querySelector(`:scope > ${at}`);
	if (!from && log.querySelector(at)) return; // folded already
	endGroup(v);
	const waiting = c.pending.map((p) => p.wrap);
	const all = [...log.children].filter((n) => !waiting.includes(n) && !n.classList.contains('chat-empty'));
	const d = compactBlock('');
	d.classList.add('undone');
	d.dataset.undone = id;
	const fold = { id, el: d, body: d.querySelector('.compact-body') };
	fold.body.className = 'undone-body';
	const its = from ? all.slice(all.indexOf(from)) : all;
	if (its.length) its[0].before(d); else if (waiting[0]?.parentElement === log) waiting[0].before(d); else log.append(d);
	fillFold(fold, its);
	if (!from) c.folds.push(fold);
}

function fillFold(fold, nodes) {
	fold.body.prepend(...nodes);
	const n = fold.body.querySelectorAll(':scope > .msg-user-wrap').length;
	fold.el.querySelector('.group-label').textContent = n === 1 ? '1 message undone' : `${n || 'Earlier'} messages undone`;
}

// Older history came in: what of it belongs to the folds that were waiting for their start, the inner
// ones first. Returns the ones that still wait.
function fillFolds(folds, older) {
	return folds.filter((fold) => {
		const nodes = [...older.children], from = nodes.findIndex((n) => n.dataset.prompt === fold.id);
		fillFold(fold, nodes.slice(Math.max(0, from)));
		return from < 0;
	});
}

// A rewind the server says isn't in the transcript yet, or not anymore: Claude Code was started again
// before the next message, and has all of it back.
function showRewound(v, data) {
	const c = v.chat, was = c.rewound;
	c.rewound = data.rewound || '';
	if (c.rewound) foldUndone(v, c.rewound);
	else if (was && !data.events.some((e) => e.k === 'rewind' && e.id === was)) {
		const d = $('chat-log').querySelector(`:scope > [data-undone="${CSS.escape(was)}"]`);
		d?.replaceWith(...d.querySelector('.undone-body').childNodes);
		c.folds = c.folds.filter((f) => f.id !== was);
	}
}

$('rewind-close').onclick = () => $('rewind-dialog').close();

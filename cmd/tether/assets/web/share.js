// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/share.js
// Sharing into a session: another app's share lands on /share (the server only lets the browser's own
// share sheet or launcher in, never a link from a site), and a sheet asks which session gets it. The
// text goes into that session's message box, never sent, and is selected there so it's seen. What was
// shared is untrusted: it only ever reaches the page as a value or as text.

'use strict';

let pendingShare = ''; // shared text waiting for a session that "New session" is about to start
let pendingSelect = null; // the inserted text to highlight when that session's chat opens
const SELECT_TTL = 30000; // a chat that opens later than this wasn't opened for it

// Puts text in a session's unsent message, instead of what's there or in front of it. It is kept as
// that session's draft, so it's there when the session opens, and stays through a reload. The text
// is highlighted once the chat is up (selectShared): selected ('select'), or with the caret after it
// ('caret', for a quote to ask about). Says so when it can't be kept.
function prefillDraft(name, text, mode = 'replace', how = 'select') {
	const open = view?.name === name;
	const old = (open ? $('compose-input').value : localStorage.getItem(draftKey(name))) || '';
	const next = mergeDraft(old, text, mode);
	if (next === old) return;
	const rest = mode === 'prepend' && old ? old.length + 2 : 0; // the draft after it, and the blank line between
	const end = next.length - rest; // where the text put in ends
	const mark = { name, how, end: how === 'caret' && rest ? end + 1 : end, at: Date.now() }; // caret: on the blank line, above the draft
	const full = () => toast("Couldn't keep the shared text: this device's storage is full"); // it's lost if the chat doesn't open
	if (open) {
		$('compose-input').value = next;
		growCompose();
		try {
			saveDraft();
		} catch {
			full();
			return;
		}
		pendingSelect = mark;
		if (view.mode !== 'files') selectShared(name); // from the files view, the chat comes up next
		return;
	}
	try {
		localStorage.setItem(draftKey(name), next);
	} catch {
		full();
		return;
	}
	pendingSelect = mark;
}

// Highlights the text prefillDraft put in, in the box of the chat that just opened. On a computer the
// box is focused with it selected, or with the caret after a quote so typing the question doesn't
// replace it; on a phone focusing would raise the keyboard, so the box is only scrolled to and flashed.
// Used once: another session's chat opening, or this one's much later, drops it.
function selectShared(name) {
	const p = pendingSelect;
	if (!p) return;
	pendingSelect = null;
	if (p.name !== name || Date.now() - p.at > SELECT_TTL) return;
	const box = $('compose-input');
	if (desktop.matches) {
		box.focus();
		box.setSelectionRange(p.how === 'caret' ? p.end : 0, p.end);
		return;
	}
	box.scrollIntoView({ block: 'nearest' });
	box.classList.add('share-flash');
	setTimeout(() => box.classList.remove('share-flash'), 1500);
}

// "Ask about this line" from a diff: the line, quoted, goes in front of that session's message and the
// chat opens with it, ready for the question. Never sent.
function askAboutLine(name, path, line, text) {
	prefillDraft(name, lineQuote(path, line, text), 'prepend', 'caret');
	chatNext();
	go(name);
}

// Shows the sheet for what /share was given. The address goes back to plain / at once, so a reload
// doesn't share it again.
function openShare(params) {
	const parts = { title: params.get('title'), text: params.get('text'), url: params.get('url') };
	const text = shareText(parts);
	history.replaceState(null, '', `/${location.hash}`);
	if (!text) return;
	const pick = (name) => {
		$('share-dialog').close();
		prefillDraft(name, text, 'prepend');
		chatNext();
		go(name);
	};
	const rows = liveOrder().map((s) => {
		const b = el('button', 'share-row');
		b.type = 'button';
		b.append(el('span', 'share-name', s.title || s.prompt || dirName(s.cwd)), el('span', 'share-state', STATE_LABEL[s.state] || s.state));
		b.onclick = () => pick(s.name);
		return b;
	});
	$('share-preview').value = text;
	$('share-cut').hidden = !shareCut(parts);
	$('share-none').hidden = rows.length > 0;
	$('share-list').replaceChildren(...rows);
	$('share-new').onclick = () => {
		pendingShare = text;
		$('share-dialog').close();
		$('new-btn').click();
	};
	if (!$('share-dialog').open) $('share-dialog').showModal();
}

// The shared text is given up on when the new-session sheet closes without a session started.
function startedShared(name) {
	if (pendingShare) {
		prefillDraft(name, pendingShare, 'prepend');
		chatNext();
	}
	pendingShare = '';
}
$('new-dialog').addEventListener('close', () => setTimeout(() => { pendingShare = ''; }, 0)); // after the form's own handler has used it
$('share-cancel').onclick = () => $('share-dialog').close();

// What's put in a session's message is read in its chat: the session opens there next, not in the
// terminal even when that was used last.
function chatNext() {
	try { localStorage.setItem('tether.mode', 'chat'); } catch { /* storage full: it opens as it did last */ }
}

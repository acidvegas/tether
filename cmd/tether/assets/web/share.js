// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/share.js
// Sharing into a session: another app's share lands on /share (the server only lets the browser's own
// share sheet or launcher in, never a link from a site), and a sheet asks which session gets it. The
// text goes into that session's message box, never sent, and is selected there so it's seen. What was
// shared is untrusted: it only ever reaches the page as a value or as text.

'use strict';

let pendingShare = ''; // shared text waiting for a session that "New session" is about to start
let pendingSelect = null; // the inserted text to highlight when that session's chat opens

// Puts text in a session's unsent message, instead of what's there or in front of it. It is kept as
// that session's draft, so it's there when the session opens, and stays through a reload. The text
// is highlighted once the chat is up (selectShared). Says so when it can't be kept.
function prefillDraft(name, text, mode = 'replace') {
	const open = view?.name === name;
	const old = (open ? $('compose-input').value : localStorage.getItem(draftKey(name))) || '';
	const next = mergeDraft(old, text, mode);
	if (next === old) return;
	pendingSelect = { name, end: text.length };
	if (open) {
		$('compose-input').value = next;
		growCompose();
		saveDraft();
		selectShared(name);
		return;
	}
	try {
		localStorage.setItem(draftKey(name), next);
	} catch {
		toast("Couldn't keep the shared text: this device's storage is full"); // it's lost if the chat doesn't open
	}
}

// Highlights the text prefillDraft put in, in the box of the chat that just opened.
function selectShared(name) {
	const p = pendingSelect;
	if (!p || p.name !== name) return;
	pendingSelect = null;
	const box = $('compose-input');
	box.focus();
	box.setSelectionRange(0, p.end);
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

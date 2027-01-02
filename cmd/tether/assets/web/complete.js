// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/complete.js
// Slash command autocomplete in the message box, like the Claude Code app: a lone "/word" lists the
// chat's commands (built-ins, your skills, plugin and project commands) just above the box, inside the
// area kept clear of the phone keyboard. The list comes from GET /api/commands once per chat open and
// again when the page comes back; ranking is in complete-core.js. Picking /model or /effort opens the
// model sheet instead (model.js), as sending them would. An "@word" lists the project's files the same way.

'use strict';

const ac = { // the autocomplete list's state
	name: '',       // the chat the list was loaded for
	list: [],       // its commands: {name, desc, source}
	loading: null,  // the request in flight
	open: false,
	shown: [],      // the ranked commands on screen, or files: {file, start}
	active: -1,     // the highlighted row
	dismissed: null, // the text Escape closed the list on: it stays closed until that changes
	at: 0,          // when the list last arrived
	composing: false, // a phone keyboard is composing a word in the box
	pending: null,  // the command picked mid-composition, put in when the composition ends
	shiftEnter: false, // the line break coming is Shift-Enter's: a new line, not a pick
};
const CMD_RECENT = 'tether.cmd.recent';
const recentCmds = () => { try { return JSON.parse(localStorage.getItem(CMD_RECENT)) || []; } catch { return []; } };

function loadCommands(name) {
	if (!name) return;
	if (isCodex(name)) { ac.name = name; ac.list = []; return; } // /model and /permissions open local pickers
	if (name !== ac.name) { ac.name = name; ac.list = []; } // another folder's project commands don't apply
	const p = api(`/api/commands?${new URLSearchParams({ name })}`).then((d) => {
		if (ac.loading !== p) return; // a newer request answers instead
		ac.loading = null;
		ac.at = Date.now();
		if (ac.name !== name) return;
		ac.list = Array.isArray(d.commands) ? d.commands : [];
		if (document.activeElement === $('compose-input')) updateCommands(true);
	}, () => { if (ac.loading === p) ac.loading = null; }); // none this time: the box works as before
	ac.loading = p;
}

// Opens, refreshes or closes the list for what's in the box. Only while the box is shown and focused,
// so never in car mode or the desktop terminal, where the box is hidden. With keep (a refetch while the
// list is up), the highlighted command and the scroll position stay where they were.
function updateCommands(keep = false) {
	const input = $('compose-input');
	const q = view && input.offsetParent && document.activeElement === input ? slashQuery(input.value) : null;
	const file = q === null && view && input.offsetParent && document.activeElement === input ? fileQuery(input.value, input.selectionStart) : null;
	if (file) { updateFiles(file, keep); return; }
	if (q === null) ac.dismissed = null;
	if (q === null || input.value === ac.dismissed) { closeCommands(); return; }
	ac.dismissed = null;
	if (ac.name !== view.name) loadCommands(view.name);
	const ranked = rankCommands(q, ac.list, recentCmds(), RANK_MAX + 1); // one more, to tell "50+"
	const shown = ranked.slice(0, RANK_MAX);
	if (!shown.length) { closeCommands(); return; }
	showCommands(shown, keep, ranked.length > RANK_MAX ? `${RANK_MAX}+ commands` : `${shown.length} command${shown.length === 1 ? '' : 's'}`);
}

function showCommands(shown, keep, count) {
	const input = $('compose-input');
	const list = $('cmd-list');
	const was = keep && ac.open ? { name: ac.shown[ac.active]?.name, top: list.scrollTop } : null;
	ac.shown = shown;
	ac.active = Math.max(0, was ? shown.findIndex((c) => c.name === was.name) : 0); // else the first row, what Enter or Tab picks
	list.replaceChildren(...shown.map((c, i) => {
		const row = el('div', 'cmd-row'); // names and descriptions come from files: text only, never HTML
		row.id = `cmd-opt-${i}`;
		row.dataset.i = i;
		row.setAttribute('role', 'option');
		row.setAttribute('aria-selected', 'false');
		row.append(el('span', 'cmd-name', c.name), el('span', 'cmd-desc', c.desc || ''), el('span', 'cmd-src', c.source || ''));
		return row;
	}));
	if (!ac.open) {
		ac.open = true;
		list.hidden = false;
		$('view').classList.add('cmd-open'); // hides the cache hint above the box while the list is up
		input.setAttribute('aria-expanded', 'true');
	}
	sizeCommands();
	list.scrollTop = was ? was.top : 0;
	markCommand();
	clearTimeout(ac.sayTimer);
	ac.sayTimer = setTimeout(() => { $('cmd-status').textContent = count; }, 500);
}

// Lists the files for an "@word", once the typing pauses; the ones on screen stay until then.
function updateFiles({ q }, keep) {
	const input = $('compose-input'), name = view.name, text = input.value;
	clearTimeout(ac.fileTimer);
	if (text === ac.dismissed) { closeCommands(); return; }
	ac.dismissed = null;
	if (ac.open && !ac.shown[0]?.file) closeCommands();
	ac.fileTimer = setTimeout(async () => {
		const data = await api(`/api/files/find?${new URLSearchParams({ name, q })}`).catch(() => null); // none this time
		if (view?.name !== name || input.value !== text || text === ac.dismissed || document.activeElement !== input || fileQuery(text, input.selectionStart)?.q !== q) return;
		const shown = (data?.files || []).slice(0, RANK_MAX).map((path) => {
			const cut = path.lastIndexOf('/') + 1;
			return { file: path, start: data.start, name: path.slice(cut), desc: path.slice(0, cut) };
		});
		if (!shown.length) { closeCommands(); return; }
		showCommands(shown, keep, `${shown.length} file${shown.length === 1 ? '' : 's'}`);
	}, 120);
}

function closeCommands() {
	clearTimeout(ac.fileTimer);
	if (!ac.open) return;
	ac.open = false;
	ac.shown = [];
	ac.active = -1;
	const list = $('cmd-list');
	list.hidden = true;
	list.replaceChildren();
	list.style.maxHeight = '';
	$('view').classList.remove('cmd-open');
	const input = $('compose-input');
	input.setAttribute('aria-expanded', 'false');
	input.removeAttribute('aria-activedescendant');
	clearTimeout(ac.sayTimer);
	$('cmd-status').textContent = '';
}

// Leaving the chat: closed, and nothing remembered for the next one.
function leaveCommands() {
	closeCommands();
	ac.dismissed = null;
	ac.composing = false; // a composition the keyboard never ended (the chat closed mid-word) can't hold the next pick
	ac.pending = null;
	clearTimeout(ac.pendingTimer);
}

// At most five rows, fewer when the space between the header and the box is smaller (a short
// landscape screen with the keyboard up), so the list never runs under the header.
function sizeCommands() {
	const room = $('compose').getBoundingClientRect().top - $('view').querySelector('.view-bar').getBoundingClientRect().bottom - 12;
	$('cmd-list').style.maxHeight = room < 242 ? `${Math.max(48, room)}px` : '';
}

// Highlights the active row for sight and screen readers, scrolling the list (only the list: not the
// page, which would move under the phone keyboard) to keep it in view.
function markCommand() {
	const list = $('cmd-list');
	for (const r of list.querySelectorAll('[aria-selected="true"]')) r.setAttribute('aria-selected', 'false');
	const row = list.children[ac.active];
	if (!row) return;
	row.setAttribute('aria-selected', 'true');
	$('compose-input').setAttribute('aria-activedescendant', row.id);
	if (row.offsetTop < list.scrollTop) list.scrollTop = row.offsetTop;
	else if (row.offsetTop + row.offsetHeight > list.scrollTop + list.clientHeight) list.scrollTop = row.offsetTop + row.offsetHeight - list.clientHeight;
}

// Puts "/name " in the box with the cursor after it, keeping the box focused so the phone keyboard
// stays up. /model and /effort open the model sheet instead, as they do when sent.
function pickCommand(c) {
	if (!c || !view) return;
	if (c.file) { pickFile(c); return; }
	try { localStorage.setItem(CMD_RECENT, JSON.stringify(pushRecent(recentCmds(), c.name))); } catch { /* full or blocked: just not remembered */ }
	closeCommands();
	const input = $('compose-input');
	const prefill = interceptSlash(c.name);
	if (prefill) {
		input.value = '';
		saveDraft();
		growCompose();
		if (window.matchMedia('(pointer: coarse)').matches) input.blur();
		openSwitchSheet(view, prefill);
		return;
	}
	input.value = `${c.name} `;
	input.focus();
	input.setSelectionRange(input.value.length, input.value.length);
	saveDraft();
	growCompose();
}

// Puts the file where its "@word" is.
function pickFile(c) {
	const input = $('compose-input'), at = fileQuery(input.value, input.selectionStart);
	closeCommands();
	if (!at) return;
	const end = at.from + 1 + at.q.length, put = `${fileMention(c.file, c.start, isQwen(view.name))} `;
	input.value = input.value.slice(0, at.from) + put + input.value.slice(end).replace(/^ /, '');
	input.focus();
	input.setSelectionRange(at.from + put.length, at.from + put.length);
	saveDraft();
	growCompose();
}

// The box is never rewritten while a phone keyboard is composing a word (Gboard nearly always is,
// mid "/rev"): some keyboards would then repeat or drop text. A pick made then waits for the
// composition to end. A tap may not end it by itself, so after a moment leaving and refocusing the box
// commits the word, as the browser does on blur.
function requestPick(c, tapped = false) {
	if (!c) return;
	if (!ac.composing) { pickCommand(c); return; }
	ac.pending = c;
	clearTimeout(ac.pendingTimer);
	if (tapped) ac.pendingTimer = setTimeout(() => {
		if (!ac.pending || !ac.composing) return;
		const input = $('compose-input');
		input.blur();
		input.focus();
		ac.composing = false;
		finishPick();
	}, 300);
}

function finishPick() {
	clearTimeout(ac.pendingTimer);
	const c = ac.pending;
	ac.pending = null;
	// still just the /word (and maybe the line break that couldn't be held back): else it was edited meanwhile
	if (c && view && (c.file || /^\/\S*\s?$/.test($('compose-input').value))) pickCommand(c);
}

{
	const input = $('compose-input');
	const list = $('cmd-list');
	input.addEventListener('input', () => updateCommands());
	input.addEventListener('focus', () => updateCommands());
	input.addEventListener('blur', closeCommands);
	input.addEventListener('compositionstart', () => { ac.composing = true; });
	input.addEventListener('compositionend', () => {
		ac.composing = false;
		if (ac.pending) setTimeout(finishPick, 0); // after the keyboard's own last word is in
	});
	$('compose').addEventListener('submit', closeCommands, true);
	// Hardware keys, ahead of the box's own Enter-sends handler (view.js): arrows move, Enter or Tab
	// picks, Escape closes.
	$('compose').addEventListener('keydown', (e) => {
		if (e.target === input) ac.shiftEnter = e.key === 'Enter' && e.shiftKey;
		if (!ac.open || e.target !== input || e.isComposing || e.keyCode === 229 || e.altKey || e.ctrlKey || e.metaKey) return;
		const n = ac.shown.length;
		if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
			ac.active = (ac.active + (e.key === 'ArrowDown' ? 1 : -1) + n) % n;
			markCommand();
		} else if ((e.key === 'Enter' || e.key === 'Tab') && !e.shiftKey) {
			requestPick(ac.shown[ac.active]);
		} else if (e.key === 'Escape') {
			ac.dismissed = input.value;
			closeCommands();
		} else return;
		e.preventDefault();
		e.stopPropagation();
	}, true);
	// A phone keyboard's return can arrive as a line break with no usable keydown (mid-word with Gboard):
	// it picks too, rather than adding a line; mid-word, once the word is done. Shift-Enter still adds a
	// line (which closes the list).
	input.addEventListener('beforeinput', (e) => {
		if (e.inputType !== 'insertLineBreak' && e.inputType !== 'insertParagraph') return;
		const shift = ac.shiftEnter;
		ac.shiftEnter = false;
		if (!ac.open || shift) return;
		if (e.cancelable) e.preventDefault();
		if (e.isComposing) ac.composing = true;
		requestPick(ac.shown[ac.active]);
	});
	// A tap or click on a row must not take focus from the box (that would drop the phone keyboard);
	// picking waits for the click, so dragging to scroll the list picks nothing.
	for (const t of ['pointerdown', 'mousedown']) list.addEventListener(t, (e) => e.preventDefault());
	list.addEventListener('click', (e) => {
		const row = e.target.closest('.cmd-row');
		if (row) requestPick(ac.shown[Number(row.dataset.i)], true);
	});
	if (window.visualViewport) visualViewport.addEventListener('resize', () => { if (ac.open) sizeCommands(); });
	// back to the page: skills may have been added meanwhile (not when the chat's first load is under way or just done)
	document.addEventListener('visibilitychange', () => { if (!document.hidden && view && !ac.loading && Date.now() - ac.at > 5000) loadCommands(view.name); });
}

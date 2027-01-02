// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/model.js
// The model and effort in the chat header and their menu: pick a model, effort and ultracode for
// this chat, see what the switch costs, and apply it. Tether restarts Claude Code on the same
// conversation with the new flags (or types the ultracode toggle); it only says "Switched"
// once Claude Code's status line reports the new model.

'use strict';

const LOST_SWITCH = 'A pending switch was dropped when tether restarted.';
const PARKED = 'Open the model menu when parked.';
const BAD_MODEL = 'Use lowercase letters, digits, dots, dashes or [ ], up to 64 characters.';
const CUSTOM_HELP = 'Any alias or full model id. Replaces the choice above.';

// What each chat's chip last showed, for the changes worth a word: a switch that ended, a reply
// from another model than the one asked for.
const chipChats = new Map(); // session name: { m, status, state, turn, toastTurn, flaggedTurn, want }
const chipChat = (name) => {
	if (!chipChats.has(name)) chipChats.set(name, { m: null, status: undefined, state: '', turn: 0, toastTurn: -1, flagged: false, flaggedTurn: -1, misses: 0, want: '', wantTurn: 0 });
	return chipChats.get(name);
};

// A switch asked for from this device, kept until it ends: after a reload with no switch on the
// server and a model that doesn't match, tether restarted and dropped it.
const pendingKey = (name) => `tether.switch.${name}`;
const pendingSwitch = (name) => { try { return JSON.parse(localStorage.getItem(pendingKey(name))); } catch { return null; } };

function sayModel(text) {
	const live = $('model-live');
	live.textContent = '';
	requestAnimationFrame(() => { live.textContent = text; });
}

// A failure or notice goes inline in the sheet when it's open for this chat, otherwise one toast.
function modelNotice(name, text) {
	if (sheet.open && sheet.name === name && sheet.mode) { sheetError(text); return; }
	toast(text, 6000);
}

// renderModelChip draws the chip from the chat poll's model block; null hides it.
function renderModelChip(v, m) {
	const chip = $('model-chip');
	const effort = $('effort-chip');
	const item = $('model-item'); // the same in the phone's menu
	if (!v || !m) { chip.hidden = effort.hidden = item.hidden = true; return; }
	const st = chipChat(v.name);
	for (const button of [chip, effort, item]) button.setAttribute('aria-controls', v.codex ? 'codex-model-dialog' : 'switch-sheet');
	const prev = st.status;
	const status = m.status || '';
	const req = m.requested || null;
	st.m = m;
	st.status = status;
	const state = v.chat?.state || '';
	if (state === 'working' && st.state !== 'working') st.turn++; // a new reply
	if (st.flagged) { st.flaggedTurn = st.turn; st.flagged = false; } // drawn in this poll (chat.js), so it's this reply's
	st.state = state;
	// done, failed, cancelled, or none in flight (a reload): tether holds no bubble back now (see markHeld)
	if (status !== 'pending' && status !== 'switching') for (const p of v.chat?.pending || []) p.held = false;

	const stored = pendingSwitch(v.name);
	const watched = prev === 'pending' || prev === 'switching' || !!stored; // this page saw it asked for, or asked for it
	if (status !== prev) {
		if (status === 'pending' || status === 'switching') {
			if (!stored && req) localStorage.setItem(pendingKey(v.name), JSON.stringify({ ...req, at: Date.now() }));
			if (status === 'switching' && prev === 'pending') sayModel('Switching…');
		} else if (status === 'done' || status === 'failed') {
			localStorage.removeItem(pendingKey(v.name));
			if (status === 'done' && !m.error && req && familyOf(req.model)) { st.want = req.model; st.wantTurn = st.turn; } // judged on the replies after this
			if (watched) {
				if (status === 'done') {
					if (!m.error) toast(`Switched to ${modelLabel(m.id ? m : req)}`);
					sayModel(`Switched to ${modelLabel(m.id ? m : req)}`);
				}
				if (m.error) modelNotice(v.name, m.error); // failed, or switched but the default wasn't saved
			}
		}
	}
	if (!status && stored && (m.id || m.ended) && Date.now() - (stored.at || 0) > 5000) {
		localStorage.removeItem(pendingKey(v.name));
		if (lostSwitch(stored, m)) modelNotice(v.name, LOST_SWITCH);
	}
	if (!status || status === 'done') {
		const fb = fallbackText(st.want, m);
		if (!fb) st.misses = 0;
		else if (st.turn > st.wantTurn && st.toastTurn !== st.turn && st.flaggedTurn !== st.turn) { // a flagged reply says itself why another model answered
			st.toastTurn = st.turn;
			// three replies in a row on another model: it was most likely changed elsewhere (in the terminal), so stop
			if (++st.misses >= 3) st.want = '';
			else toast(fb, 6000);
		}
	}

	let text, busy = true;
	if (status === 'pending') {
		const ws = m.warnings || [];
		text = ws.some((w) => w.kind === 'background') ? 'Switch pending: waiting for background work'
			: ws.some((w) => w.kind === 'queued') ? 'Switch pending: waiting for queued messages'
			: 'Switch pending'; // "Switching…" is the restart itself
		chip.title = text;
		text = 'Switch pending'; // why is in the tooltip and the menu
	} else if (status === 'switching') chip.title = text = 'Switching…';
	else {
		busy = false;
		const name = v.codex && !m.name ? m.id?.replace(/^gpt-(\d+(?:\.\d+)?)(?:-([a-z]+))?$/i, (_, version, variant) =>
			'GPT-' + version + (variant ? ' ' + cap(variant) : '')) : m.name;
		text = shortName(name, m.id) || 'Model'; // until the status line first reports
	}
	chip.hidden = false;
	chip.classList.toggle('busy', busy);
	if (busy) chip.setAttribute('aria-busy', 'true');
	else chip.removeAttribute('aria-busy');
	if (!busy) chip.title = 'Change model';
	setText(chip, text);
	chip.setAttribute('aria-label', busy ? chip.title : `Model: ${text}`);
	const level = m.ultracode ? 'ultracode' : m.effort;
	item.hidden = false;
	const label = busy || !level ? text : `${text} · ${level}`;
	setText(item.querySelector('.model-now'), v.codex && !m.id && !m.name ? '' : label);
	effort.hidden = busy || !level;
	effort.title = 'Change effort';
	setText(effort, level || '');
	effort.setAttribute('aria-label', `Effort: ${level}`);

	renderUnsent(v, m);
	if (sheet.open && sheet.name === v.name) sheetSync(m);
}

// ---------- messages a switch couldn't send ----------

let unsentConfirm = false;
function renderUnsent(v, m) {
	const box = $('switch-unsent');
	const texts = m?.unsent || [];
	if (!texts.length) { box.hidden = true; unsentConfirm = false; return; }
	const key = JSON.stringify(texts);
	if (box.hidden || box.dataset.key !== key) {
		box.dataset.key = key;
		unsentConfirm = false;
		$('unsent-list').replaceChildren(...texts.map((t) => el('li', null, t)));
	}
	box.dataset.name = v.name;
	box.dataset.error = m.unsentError || '';
	unsentButtons(texts.length);
	box.hidden = false;
}

function unsentButtons(n) {
	const box = $('switch-unsent');
	const what = n === 1 ? 'this message' : `these ${n} messages`;
	setText($('unsent-text'), unsentConfirm ? `Discard ${what}? They won't be sent.` : box.dataset.error || `Couldn't send ${what}.`);
	setText($('unsent-discard'), unsentConfirm ? 'Keep' : 'Discard');
	setText($('unsent-restore'), unsentConfirm ? 'Discard' : 'Put back in the message box');
	$('unsent-restore').classList.toggle('primary', !unsentConfirm);
	$('unsent-restore').classList.toggle('danger', unsentConfirm);
}

// true once tether has forgotten them, so they can't come back (or be put back twice)
async function dismissUnsent(name) {
	let ok = false;
	try {
		await api('/api/switch/dismiss', { name });
		$('switch-unsent').hidden = true;
		unsentConfirm = false;
		ok = true;
	} catch (err) {
		toast(err.message);
	}
	if (view?.name === name && view.mode === 'chat') pollChat(view, true);
	return ok;
}

$('unsent-discard').onclick = () => {
	unsentConfirm = !unsentConfirm; // Discard asks first; Keep backs out
	unsentButtons($('unsent-list').children.length);
	(unsentConfirm ? $('unsent-discard') : $('unsent-restore')).focus();
};
$('unsent-restore').onclick = async () => {
	const btn = $('unsent-restore');
	const name = $('switch-unsent').dataset.name;
	if (!name || btn.getAttribute('aria-busy')) return;
	if (unsentConfirm) { dismissUnsent(name); return; }
	const texts = [...$('unsent-list').children].map((li) => li.textContent);
	// Into that chat's saved draft first, so they're kept whichever chat is open by the time tether
	// answers; then tether forgets them. A failed dismiss takes them back out: they stay on tether.
	const input = $('compose-input');
	const here = () => view?.name === name;
	const key = draftKey(name);
	const before = here() ? input.value : localStorage.getItem(key) || '';
	const after = [before.trimEnd(), ...texts].filter(Boolean).join('\n\n');
	try { localStorage.setItem(key, after); } catch { if (!here()) { toast("Couldn't keep them on this device."); return; } }
	if (here()) { input.value = after; growCompose(); }
	btn.setAttribute('aria-busy', 'true');
	const ok = await dismissUnsent(name);
	btn.removeAttribute('aria-busy');
	if (!ok) {
		if (here() && input.value === after) { input.value = before; growCompose(); }
		try {
			if ((localStorage.getItem(key) || '') === after) {
				if (before) localStorage.setItem(key, before);
				else localStorage.removeItem(key);
			}
		} catch { /* left as is */ }
		return;
	}
	if (here()) input.focus();
};

// ---------- the sheet ----------

const sheet = $('switch-sheet');
sheet.name = '';
sheet.mode = ''; // pick (choose and apply) or pending (a switch is waiting: cancel or go now)
let sheetPick = null; // the sheet's choices: { cur, was (them as they are now), model, custom, effort, ultracode, makeDefault, levels and levelsModel (the model they are for), levelsErr, warnings, restart }
let dryTimer = 0, drySeq = 0, dryDue = false, applying = false;

const MODEL_LABELS = { fable: 'Fable', opus: 'Opus', sonnet: 'Sonnet', haiku: 'Haiku' };

const codexModelSheet = $('codex-model-dialog');

async function openCodexModel(v, prefill, part) {
	const current = chipChat(v.name).m || {}, threadId = v.chat?.transcript;
	const legacy = current.legacy;
	const model = $('codex-model'), effort = $('codex-effort'), row = $('codex-effort-row');
	const apply = $('codex-model-apply'), err = $('codex-model-err');
	model.hidden = row.hidden = apply.hidden = true;
	// Each opening gets new handlers, even when the model list is unchanged.
	delete model.dataset.items;
	delete effort.dataset.items;
	err.textContent = 'Loading models…';
	const chip = $(part === 'effort' ? 'effort-chip' : 'model-chip');
	const anchor = chip.offsetParent ? chip : $('menu-btn');
	showModelSheet(codexModelSheet, anchor);
	let models;
	try {
		({ models } = await api('/api/models?' + new URLSearchParams({ name: v.name })));
		if (!models?.length) throw new Error('Codex returned no models');
	} catch (x) { err.textContent = x.message; return; }
	if (!codexModelSheet.open || view !== v) return;

	const items = models.map((m) => ({ value: m.model, label: m.displayName || m.model }));
	const active = models.find((m) => m.model === current.id || m.model === current.name || m.current);
	const initialEffort = current.effort || active?.defaultReasoningEffort || '';
	let choice = models.find((m) => m.model === prefill?.model) || active;
	let loading = false;
	let level = prefill?.effort || initialEffort;

	function render() {
		segmented(model, items, choice?.model, async (id) => {
			choice = models.find((m) => m.model === id);
			if (legacy && !choice.supportedReasoningEfforts) {
				model.inert = loading = true;
				err.textContent = 'Loading reasoning levels…';
				render();
				try {
					const result = await api('/api/models?' + new URLSearchParams({ name: v.name, model: id }));
					Object.assign(choice, result.models[0]);
					err.textContent = '';
				} catch (x) { err.textContent = x.message; }
				finally { model.inert = loading = false; }
			}
			render();
		});
		const levels = (choice?.supportedReasoningEfforts || []).map(({reasoningEffort}) => ({ value: reasoningEffort, label: reasoningEffort }));
		if (!levels.some((e) => e.value === level)) level = choice?.defaultReasoningEffort || levels[0]?.value || '';
		segmented(effort, levels, level, (value) => { level = value; render(); });
		row.hidden = !levels.length;
		apply.disabled = !choice || loading || (legacy && !levels.length) || (choice.model === current.id && level === initialEffort);
	}
	err.textContent = current.id && !active ? `Current model: ${current.id}` : '';
	model.hidden = apply.hidden = false;
	render();
	model.querySelector('[aria-checked="true"]')?.scrollIntoView({ block: 'nearest' });
	apply.onclick = async () => {
		apply.disabled = true;
		model.inert = effort.inert = true;
		try {
			await api('/api/model', { name: v.name, threadId, model: choice.model, effort: level });
			codexModelSheet.close();
			if (view === v) pollChat(v, true);
		} catch (x) { err.textContent = x.message; render(); }
		finally { model.inert = effort.inert = false; }
	};
}

$('codex-model-close').onclick = () => codexModelSheet.close();
codexModelSheet.addEventListener('click', (e) => { if (e.target === codexModelSheet) codexModelSheet.close(); });

function showModelSheet(dialog, anchor) {
	const at = anchor.getBoundingClientRect();
	dialog.style.top = `${at.bottom + 6}px`;
	dialog.style.maxHeight = `calc(100dvh - ${at.bottom + 14}px)`;
	if (!dialog.open) dialog.showModal();
	dialog.style.left = `${Math.max(8, Math.min(at.left - 12, document.documentElement.clientWidth - dialog.offsetWidth - 8))}px`;
}

// openSwitchSheet opens the sheet for a chat, prefilled from /model or /effort typed in the compose box.
// part shows only the 'model' or the 'effort' choices, under the one that was tapped.
let sheetFrom = null; // what it opened under, which gets the focus back
function openSwitchSheet(v, prefill, part = '') {
	if (!v) return;
	if (v.codex) return openCodexModel(v, prefill, part);
	const st = chipChat(v.name);
	const m = st.m || { id: '', name: '', effort: '', ultracode: false };
	sheet.name = v.name;
	sheetError('');
	if (m.status === 'pending' || m.status === 'switching') {
		sheet.mode = 'pending';
		sheetPending(m);
	} else {
		sheet.mode = 'pick';
		const fam = familyOf(m.id);
		const want = prefill?.model ?? (fam || m.id || '');
		sheetPick = {
			cur: m,
			model: MODEL_ALIASES.includes(want) ? want : '',
			custom: MODEL_ALIASES.includes(want) ? '' : want,
			effort: prefill?.effort ?? m.effort ?? '',
			ultracode: !!m.ultracode,
			makeDefault: false,
			levels: null,
			warnings: [],
			restart: false,
		};
		sheetPick.was = pickKey({ ...sheetPick, model: fam, custom: fam ? '' : m.id || '', effort: m.effort || '' });
		$('sheet-custom').value = sheetPick.custom;
		$('sheet-custom-wrap').hidden = !sheetPick.custom;
		$('sheet-more').setAttribute('aria-expanded', String(!!sheetPick.custom));
		customHelp();
		sheetRender();
		sheetDry(0);
	}
	$('sheet-pick').hidden = sheet.mode !== 'pick';
	if (sheet.mode === 'pending') part = '';
	sheet.dataset.part = part;
	setText($('sheet-title'), sheet.mode === 'pending' ? 'Switch pending' : { model: 'Model', effort: 'Effort' }[part] || 'Model and effort');
	sheetFrom = $(part === 'effort' ? 'effort-chip' : 'model-chip');
	if (!sheetFrom.offsetParent) sheetFrom = $('menu-btn'); // on a phone they're in its menu
	sheetFrom.setAttribute('aria-expanded', 'true');
	showModelSheet(sheet, sheetFrom);
	const first = sheet.mode === 'pick' // a choice, not the text field: no keyboard popping up on a phone
		? $(part === 'effort' ? 'sheet-efforts' : 'sheet-models').querySelector('[tabindex="0"]')
		: [$('sheet-cancel'), $('sheet-now')].find((b) => !b.hidden); // the safe choice first
	if (first) first.focus({ preventScroll: true });
}

function closeSwitchSheet() {
	if (sheet.open) sheet.close();
}

sheet.addEventListener('close', () => {
	clearTimeout(dryTimer);
	drySeq++;
	dryDue = false;
	applying = false;
	sheet.mode = '';
	sheetPick = null;
	sheetBusy(false);
	sheetFrom?.setAttribute('aria-expanded', 'false');
	if (view && view.name === sheet.name && sheetFrom && !sheetFrom.hidden) sheetFrom.focus({ preventScroll: true });
});
// The backdrop (the body fills the dialog, so only the backdrop targets it): pressed and let go
// there, not a drag that started inside the sheet and ended outside it.
let downOnBackdrop = false;
sheet.addEventListener('pointerdown', (e) => { downOnBackdrop = e.target === sheet; });
sheet.addEventListener('click', (e) => { if (e.target === sheet && downOnBackdrop) closeSwitchSheet(); downOnBackdrop = false; });
$('model-chip').onclick = () => { if (view) openSwitchSheet(view, null, 'model'); };
$('model-item').onclick = () => { if (view) openSwitchSheet(view); };
$('effort-chip').onclick = () => { if (view) openSwitchSheet(view, null, 'effort'); };

function sheetError(text) {
	const e = $('sheet-error');
	e.hidden = !text;
	setText(e, text);
}

function sheetBusy(on) {
	const b = $('sheet-apply');
	b.classList.toggle('busy', on);
	if (on) b.setAttribute('aria-busy', 'true');
	else b.removeAttribute('aria-busy');
	setText(b.querySelector('.label'), on ? 'Switching…' : applyLabel());
}

const applyLabel = () => (sheetPick?.warnings || []).some((w) => w.kind === 'busy' || w.kind === 'queued') ? 'Switch when done' : 'Switch';

// What's chosen, to tell whether anything changed.
const pickKey = (p) => [p.custom || p.model, p.effort, p.ultracode, p.makeDefault].join();

// The model the sheet would ask for: the typed one when "More models" has text, else the picked alias.
const pickModel = () => (sheetPick.custom ? sheetPick.custom : sheetPick.model);
// The effort levels: what the server last sent for this model choice, else this page's own list, or null
// for a model neither knows yet (the effort row stays hidden, and no effort is sent on a guess).
function pickLevels() {
	if (sheetPick.levelsModel === pickModel()) return sheetPick.levels;
	const known = levelsFor(pickModel());
	return known.length ? known : null;
}
const levelsFailed = () => sheetPick.levelsErr === pickModel() && !pickLevels();

function pickRequest() {
	const levels = pickLevels() || [];
	const req = { model: pickModel(), effort: levels.includes(sheetPick.effort) ? sheetPick.effort : '', ultracode: sheetPick.ultracode };
	req.makeDefault = sheetPick.makeDefault && !onlyUltracode(sheetPick.cur, req);
	return req;
}

// A segmented control: radio buttons in a radiogroup, arrow keys move the choice.
function segmented(group, items, value, onPick) {
	const want = items.map((i) => i.value).join('\n');
	if (group.dataset.items !== want) {
		group.dataset.items = want;
		group.replaceChildren(...items.map((i) => {
			const b = el('button', 'seg-opt', i.label);
			b.type = 'button';
			b.setAttribute('role', 'radio');
			b.dataset.value = i.value;
			b.onclick = () => onPick(i.value);
			return b;
		}));
	}
	const btns = [...group.children];
	const on = btns.find((b) => b.dataset.value === value);
	for (const b of btns) {
		b.setAttribute('aria-checked', String(b === on));
		b.tabIndex = b === (on || btns[0]) ? 0 : -1;
	}
}

for (const id of ['sheet-models', 'sheet-efforts', 'codex-model', 'codex-effort']) {
	$(id).addEventListener('keydown', (e) => {
		const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
		const btns = [...e.currentTarget.children];
		const i = btns.indexOf(document.activeElement);
		let next;
		if (step) next = btns[(Math.max(i, 0) + step + btns.length) % btns.length];
		else if (e.key === 'Home') next = btns[0];
		else if (e.key === 'End') next = btns[btns.length - 1];
		if (!next) return;
		e.preventDefault();
		next.click();
		next.focus();
	});
}

function sheetRender() {
	if (!sheetPick) return;
	segmented($('sheet-models'), MODEL_ALIASES.map((a) => ({ value: a, label: MODEL_LABELS[a] })), sheetPick.custom ? '' : sheetPick.model, (a) => {
		sheetPick.model = a;
		sheetPick.custom = '';
		$('sheet-custom').value = '';
		pickChanged();
	});
	const levels = pickLevels();
	const failed = levelsFailed();
	$('sheet-effort-row').hidden = !levels?.length && !failed;
	$('sheet-efforts').hidden = failed;
	$('sheet-levels-err').hidden = !failed;
	segmented($('sheet-efforts'), (levels || []).map((l) => ({ value: l, label: l })), sheetPick.effort, (l) => { sheetPick.effort = l; pickChanged(); });
	$('sheet-efforts').classList.toggle('dim', sheetPick.ultracode);
	$('sheet-effort-note').hidden = !sheetPick.ultracode || failed;
	const ultraOK = !levels || levels.includes('xhigh'); // not known yet: the dry run says if it can't
	$('sheet-ultra').setAttribute('aria-checked', String(sheetPick.ultracode));
	$('sheet-ultra').setAttribute('aria-disabled', String(!ultraOK && !sheetPick.ultracode));
	$('sheet-ultra-why').hidden = ultraOK;
	const req = pickRequest();
	$('sheet-default').hidden = onlyUltracode(sheetPick.cur, req);
	$('sheet-default').setAttribute('aria-checked', String(sheetPick.makeDefault));
	sheetWarnings(sheetPick.warnings);
	if (!applying) setText($('sheet-apply').querySelector('.label'), applyLabel());
	$('sheet-apply').hidden = false;
	$('sheet-apply').disabled = !applying && pickKey(sheetPick) === sheetPick.was; // nothing to switch
	$('sheet-now').hidden = true;
	$('sheet-cancel').hidden = true;
	$('sheet-pending').hidden = true;
}

function sheetWarnings(ws) {
	const list = $('sheet-warnings');
	const key = ws.map((w) => `${w.blocks ? '!' : ''}${w.text}`).join('\n');
	if (list.dataset.key === key) return; // unchanged: don't announce it again
	list.dataset.key = key;
	list.replaceChildren(...ws.map((w) => {
		const li = el('li', w.blocks ? 'switch-warn blocks' : 'switch-warn');
		li.append(el('span', 'switch-warn-icon'), el('span', 'switch-warn-text', w.text));
		li.firstChild.setAttribute('aria-hidden', 'true');
		li.firstChild.textContent = w.blocks ? '✕' : '!';
		return li;
	}));
}

function pickChanged() {
	sheetError('');
	sheetRender();
	sheetDry(150);
}

// A dry run after every change (150 ms apart at most): the warnings, whether Claude Code restarts,
// and the levels the target model takes, from the server.
function sheetDry(ms) {
	clearTimeout(dryTimer);
	const seq = ++drySeq;
	dryDue = true;
	dryTimer = setTimeout(() => runDry(seq), ms);
}

async function runDry(seq, again = true) {
	dryDue = false;
	if (!sheetPick || !sheet.open) return;
	const m = pickModel();
	if (m && !validModel(m)) { sheetPick.warnings = []; sheetRender(); return; }
	// the chosen effort goes along even before this model's levels are known: it's only a question
	const req = { ...pickRequest(), effort: sheetPick.effort || '' };
	try {
		const d = await api('/api/switch', { name: sheet.name, ...req, dry: true });
		if (seq !== drySeq || !sheetPick) return;
		sheetPick.levels = d.levels || [];
		sheetPick.levelsModel = m;
		sheetPick.levelsErr = null;
		sheetPick.warnings = d.warnings || [];
		sheetPick.restart = !!d.restart;
		sheetRender();
	} catch {
		if (seq !== drySeq || !sheetPick) return;
		if (again) { dryTimer = setTimeout(() => runDry(seq, false), 1000); return; } // one lost request isn't worth a word
		if (sheetPick.levelsModel !== m) { sheetPick.levelsErr = m; sheetRender(); } // otherwise keep the last answer
	}
}

$('sheet-ultra').onclick = () => {
	if (!sheetPick) return;
	if ($('sheet-ultra').getAttribute('aria-disabled') === 'true') { sheetError($('sheet-ultra-why').textContent); return; }
	sheetPick.ultracode = !sheetPick.ultracode;
	pickChanged();
};
$('sheet-default').onclick = () => {
	if (!sheetPick) return;
	sheetPick.makeDefault = !sheetPick.makeDefault;
	pickChanged();
};
$('sheet-more').onclick = () => {
	const open = $('sheet-custom-wrap').hidden;
	$('sheet-custom-wrap').hidden = !open;
	$('sheet-more').setAttribute('aria-expanded', String(open));
	if (open) $('sheet-custom').focus();
	else if (sheetPick && sheetPick.custom) { sheetPick.custom = ''; $('sheet-custom').value = ''; pickChanged(); }
};
$('sheet-custom').addEventListener('input', () => {
	if (!sheetPick) return;
	sheetPick.custom = $('sheet-custom').value.trim().toLowerCase();
	customHelp();
	pickChanged();
});
function customHelp() {
	const bad = !!sheetPick.custom && !validModel(sheetPick.custom);
	$('sheet-custom').setAttribute('aria-invalid', String(bad));
	setText($('sheet-custom-help'), bad ? BAD_MODEL : CUSTOM_HELP);
	$('sheet-custom-help').classList.toggle('bad', bad);
}
$('sheet-custom').addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); $('sheet-custom').blur(); } });

$('sheet-apply').onclick = async () => {
	if (!sheetPick || applying) return; // busy is not disabled: a second tap does nothing
	const m = pickModel();
	if (m && !validModel(m)) { sheetError(BAD_MODEL); return; }
	const name = sheet.name;
	applying = true;
	sheetError('');
	sheetBusy(true);
	if (dryDue || (!pickLevels() && !levelsFailed())) { // the last answer isn't for this choice yet: ask now
		clearTimeout(dryTimer);
		await runDry(++drySeq);
		if (!sheetPick || !sheet.open || sheet.name !== name) return;
	}
	const block = sheetPick.warnings.find((w) => w.blocks)?.text
		|| (sheetPick.ultracode && pickLevels() && !pickLevels().includes('xhigh') && $('sheet-ultra-why').textContent);
	if (block) { applying = false; sheetBusy(false); sheetError(block); return; }
	const req = pickRequest();
	try {
		const d = await api('/api/switch', { name, ...req });
		if (d.status === 'pending') localStorage.setItem(pendingKey(name), JSON.stringify({ ...req, at: Date.now() }));
		closeSwitchSheet(); // the header says so from the next poll on
		if (view?.name === name && view.mode === 'chat') pollChat(view, true);
	} catch (err) {
		applying = false;
		sheetBusy(false);
		sheetError(err.message);
		sheetDry(0); // the chat may have moved on (a question came up): fresh warnings
	}
};

// A switch waiting in this chat: what holds it, and Cancel or "Switch now anyway".
function sheetPending(m) {
	const bg = (m.warnings || []).some((w) => w.kind === 'background' || w.kind === 'queued'); // what "Switch now anyway" goes past
	const what = modelLabel(m.requested || {});
	setText($('sheet-pending'), m.status === 'switching'
		? `Switching${what ? ` to ${what}` : ''}…`
		: `${what ? `Switching to ${what}` : 'A switch is waiting'} once Claude is free.`);
	$('sheet-pending').hidden = false;
	sheetWarnings(m.status === 'pending' ? m.warnings || [] : []);
	$('sheet-apply').hidden = true;
	$('sheet-now').hidden = !(m.status === 'pending' && bg);
	// forced past Claude Code's own queue, the restart drops what is in it
	setText($('sheet-now'), (m.warnings || []).some((w) => w.kind === 'queued') ? 'Switch now anyway (queued messages will be lost)' : 'Switch now anyway');
	$('sheet-cancel').hidden = m.status !== 'pending';
}

// The chat poll moved on while the sheet is open.
function sheetSync(m) {
	if (sheet.mode === 'pick' && sheetPick) { sheetPick.cur = m.id ? m : sheetPick.cur; return; }
	if (sheet.mode !== 'pending') return;
	if (m.status === 'pending' || m.status === 'switching') { sheetPending(m); return; }
	if (m.status === 'failed') { // the error is already shown inline (modelNotice); nothing left to cancel
		$('sheet-now').hidden = $('sheet-cancel').hidden = true;
		$('sheet-pending').hidden = true;
		sheetWarnings([]);
		return;
	}
	closeSwitchSheet();
}

async function pendingAction(path, btn) {
	if (btn.getAttribute('aria-busy')) return;
	btn.setAttribute('aria-busy', 'true');
	const name = sheet.name;
	try {
		await api(path, { name });
		if (path.endsWith('/cancel')) localStorage.removeItem(pendingKey(name));
		closeSwitchSheet();
	} catch (err) {
		sheetError(err.message);
	} finally {
		btn.removeAttribute('aria-busy');
	}
	if (view?.name === name && view.mode === 'chat') pollChat(view, true);
}
$('sheet-cancel').onclick = () => pendingAction('/api/switch/cancel', $('sheet-cancel'));
$('sheet-now').onclick = () => pendingAction('/api/switch/now', $('sheet-now'));

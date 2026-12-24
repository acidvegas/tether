// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/model-core.js
// The model chip and switch sheet's pure helpers: which slash commands open the sheet, model names,
// effort levels and the chip's words. No DOM here, so node can test it (tests/js/model-core.test.js).

'use strict';

const MODEL_ALIASES = ['fable', 'opus', 'sonnet', 'haiku'];
// The model buttons. Claude Code refuses its mythos alias even for an account that runs Mythos
// (2.1.358), so tether asks for the model by id: modelArg turns a button or a typed name into what goes
// to --model.
const MODEL_PICKS = ['fable', 'mythos', 'opus', 'sonnet', 'haiku'];
const PICK_IDS = { mythos: 'claude-mythos-5-2' };
const modelArg = (m) => PICK_IDS[m] || m;
const EFFORTS = ['low', 'medium', 'high', 'xhigh', 'max'];
// Any alias or full id Claude Code's --model takes; the server checks the same pattern.
const MODEL_RE = /^[a-z0-9][a-z0-9.\-[\]]{0,63}$/;
const validModel = (m) => typeof m === 'string' && MODEL_RE.test(m);

// The model an alias runs today, for its effort levels (the server's aliasLevels).
const ALIAS_LEVELS = { fable: 'claude-fable', mythos: 'claude-mythos', opus: 'claude-opus-5', opusplan: 'claude-opus-5', sonnet: 'claude-sonnet-5', haiku: 'claude-haiku-5-5' };
const EFFORT_FULL_RE = /^claude-(fable|mythos|opus-5|sonnet-5|haiku-5-5|opus-4-8|opus-4-7)/;
const EFFORT_SHORT_RE = /^claude-(opus|sonnet)-4-6/;
const strip1m = (m) => String(m || '').replace(/\[1m\]$/, '');

// The effort levels a model id or alias takes; empty means none (no effort row, no ultracode).
function levelsFor(model) {
	let id = strip1m(model);
	id = ALIAS_LEVELS[id] || id;
	if (EFFORT_FULL_RE.test(id)) return EFFORTS.slice();
	if (EFFORT_SHORT_RE.test(id)) return ['low', 'medium', 'high', 'max'];
	return [];
}

// fable, mythos, opus, sonnet or haiku for a model button or a claude-<family>- id; '' for anything else.
function familyOf(model) {
	const id = strip1m(model);
	if (MODEL_PICKS.includes(id)) return id;
	return /^claude-(fable|mythos|opus|sonnet|haiku)-/.exec(id)?.[1] || '';
}

const cap = (s) => s.charAt(0).toUpperCase() + s.slice(1);

// A model's name for the chip: the status line's name without "(1M context)", else its family.
function shortName(name, id) {
	const n = String(name || '').replace(/\s*\([^)]*\)\s*$/, '').trim();
	if (n) return n;
	const f = familyOf(id);
	return f ? cap(f) : String(id || '');
}

// "Fable · high · ultracode": from what the status line reported ({id, name, effort, ultracode}),
// or from a request ({model, effort, ultracode}) before Claude Code reports.
function modelLabel(m) {
	if (!m) return '';
	if ('id' in m) {
		if (!m.id) return '';
		return [shortName(m.name, m.id), m.effort, m.ultracode && 'ultracode'].filter(Boolean).join(' · ');
	}
	return [m.model && shortName('', m.model), m.effort, m.ultracode && 'ultracode'].filter(Boolean).join(' · ');
}

// Whether the reported model is what a request asked for. Aliases match their family; a full id
// matches exactly or with a snapshot date after it; other aliases (opusplan) can't be told apart
// and count as a match.
function modelMatches(m, req) {
	if (!m || !m.id || !req) return false;
	const want = strip1m(req.model);
	const id = strip1m(m.id);
	if (MODEL_ALIASES.includes(want)) {
		if (familyOf(id) !== want) return false;
	} else if (want.startsWith('claude-')) {
		if (id !== want && !(id.startsWith(want) && /^-\d{8}$/.test(id.slice(want.length)))) return false;
	}
	if (!!req.ultracode !== !!m.ultracode) return false;
	if (req.ultracode || !req.effort || !levelsFor(m.id).length) return true;
	return m.effort === req.effort;
}

// Whether to say that a switch this page asked for (stored: the request, kept until it ends) was
// dropped when tether restarted. Only once the server shows no switch for the chat: then its last
// switch was lost, or, when the server doesn't remember one (it restarted itself), the chat doesn't
// run what was asked. A switch the server saw end (done, failed or cancelled, even long ago) says
// nothing: its outcome was shown, or is old news.
function lostSwitch(stored, m) {
	if (!stored || !m || m.status) return false;
	if (m.ended) return m.ended === 'lost';
	return !!m.id && !modelMatches(m, stored);
}

// The toast when Claude Code answered with another model than the one asked for (automatic
// fallback): "Fable was busy, so this reply used Opus." '' when there's nothing to say.
function fallbackText(want, m) {
	const wf = familyOf(want);
	if (!wf || !m || !m.id) return '';
	const got = familyOf(m.id);
	if (!got || got === wf) return '';
	return `${cap(wf)} was busy, so this reply used ${shortName(m.name, m.id)}.`;
}

// Whether a request changes only ultracode, which needs no restart: then "Make this my default"
// (model and effort only) has nothing to save.
function onlyUltracode(cur, req) {
	if (!cur || !req) return false;
	const sameModel = !req.model || req.model === cur.id || (MODEL_ALIASES.includes(req.model) && familyOf(cur.id) === req.model);
	const sameEffort = !req.effort || req.effort === cur.effort;
	return sameModel && sameEffort && !!req.ultracode !== !!cur.ultracode;
}

// "/model", "/model <x>", "/effort" and "/effort <level>" typed in the compose box open the sheet,
// prefilled, instead of being sent: typed, Claude Code would save them as your defaults.
// "/effort ultracode …" is session-only and goes as typed, and so does anything over more than one
// line. Returns the prefill, or null to send.
function interceptSlash(text) {
	if (typeof text !== 'string' || text.trim().includes('\n')) return null;
	const m = /^\/(model|effort)(?:[ \t]+(.*))?$/.exec(text.trim());
	if (!m) return null;
	const arg = (m[2] || '').trim().split(/\s+/)[0].toLowerCase();
	if (m[1] === 'model') return arg ? { model: arg } : {};
	if (arg === 'ultracode') return null;
	return EFFORTS.includes(arg) ? { effort: arg } : {};
}

// What the new-session picker posts and remembers. sel is {model, effort, ultracode}; '' means the
// default. Effort and ultracode only count when the model's levels allow them, so a stale choice
// (say effort xhigh after switching to a 4.6 model) is dropped instead of refused by the server.
function newChoice(sel) {
	const s = sel || {};
	const model = s.model === '' || validModel(s.model) ? s.model || '' : '';
	const levels = model ? levelsFor(model) : EFFORTS;
	const ultra = !!s.ultracode && levels.includes('xhigh');
	const effort = !ultra && levels.includes(s.effort) ? s.effort : '';
	return { model, effort, ultracode: ultra };
}

if (typeof module === 'object') module.exports = { newChoice, MODEL_ALIASES, MODEL_PICKS, modelArg, EFFORTS, MODEL_RE, validModel, levelsFor, familyOf, shortName, modelLabel, modelMatches, lostSwitch, fallbackText, onlyUltracode, interceptSlash };

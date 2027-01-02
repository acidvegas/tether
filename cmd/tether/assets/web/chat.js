// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/chat.js
// Chat view: transcript events rendered as bubbles, groups, question and prompt cards.

'use strict';

// Markdown comes from Claude and from any repo's README, so nothing in it may pass for a part of
// tether: no forms, no styles or tether's own classes, and ids get a prefix.
const PURIFY = { SANITIZE_NAMED_PROPS: true, ALLOW_DATA_ATTR: false, ALLOW_ARIA_ATTR: false, FORBID_ATTR: ['style'], FORBID_TAGS: ['style', 'form', 'textarea', 'button', 'select', 'dialog'] };
DOMPurify.addHook('afterSanitizeAttributes', (node) => {
	if (node.hasAttribute?.('class')) {
		const lang = node.tagName === 'CODE' && node.getAttribute('class').match(/(?:^|\s)(language-[^\s]+)/);
		if (lang) node.setAttribute('class', lang[1]);
		else node.removeAttribute('class');
	}
	if (node.tagName === 'INPUT') { // only a task list's checkbox
		if (node.getAttribute('type') === 'checkbox') node.setAttribute('disabled', '');
		else node.remove();
	}
	if (node.tagName === 'A') { node.setAttribute('target', '_blank'); node.setAttribute('rel', 'noopener noreferrer'); }
});

const timeFmt = (ts) => (ts ? new Date(ts).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }) : '');

// Clipboard API needs HTTPS, which a plain IP address isn't, so fall back to a selected textarea.
function copyText(text) {
	if (navigator.clipboard && window.isSecureContext) return navigator.clipboard.writeText(text);
	const t = el('textarea');
	t.value = text;
	t.setAttribute('readonly', '');
	t.style.cssText = 'position:fixed;top:0;left:0;opacity:0';
	document.body.append(t);
	t.select();
	t.setSelectionRange(0, text.length);
	const ok = document.execCommand('copy');
	t.remove();
	return ok ? Promise.resolve() : Promise.reject(new Error('copy failed'));
}

// Context bar, top center of the chat on desktop: tokens in the context window out of the model's
// window, with a mark where Claude Code auto-compacts. Turns amber near the mark and red past it.
const fmtTokens = (n) => n >= 1e6 ? `${+(n / 1e6).toFixed(1)}M` : `${Math.round(n / 1e3)}K`;
function contextBar(c, u) {
	const bar = $('ctx-bar');
	bar.hidden = !c;
	if (!c) return;
	const pct = (n) => `${Math.min(100, n * 100 / c.size)}%`;
	bar.querySelector('.ctx-fill').style.width = pct(c.tokens);
	const mark = bar.querySelector('.ctx-mark');
	mark.hidden = !c.compact || c.compact >= c.size;
	mark.style.left = pct(c.compact);
	const left = c.compact ? c.tokens / c.compact : 0;
	bar.classList.toggle('warn', left >= 0.8 && left < 1);
	bar.classList.toggle('over', left >= 1);
	bar.querySelector('.ctx-label').textContent = `${fmtTokens(c.tokens)} / ${fmtTokens(c.size)}`;
	bar.dataset.tip = `Context: ${fmtTokens(c.tokens)} of ${fmtTokens(c.size)} tokens` + (c.compact ? `, auto-compacts at ~${fmtTokens(c.compact)}` : '') +
		(u ? `\nSession: ${fmtTokens(u.in + u.cacheRead + u.cacheWrite)} in (${fmtTokens(u.cacheRead)} from cache), ${fmtTokens(u.out)} out` : '');
}

// Claude Code's prompt cache expires when a session sits idle (5 minutes or an hour). After that the
// next message re-sends the whole context at full price: with a big context, offer to compact or
// clear first. Dismissed per cache expiry, so it comes back the next time the cache runs out.
const cacheDismissed = new Map(); // session name: the cache time dismissed
function cacheHint(v, data) {
	let h = $('cache-hint');
	if (!h) {
		h = el('div', 'cache-hint');
		h.id = 'cache-hint';
		h.append(el('span', 'cache-hint-text'));
		const act = (label, cmd) => {
			const b = el('button', 'cache-hint-btn', label);
			b.type = 'button';
			b.onclick = () => { h.hidden = true; resend(cmd); };
			return b;
		};
		const x = el('button', 'cache-hint-x', '✕');
		x.type = 'button';
		x.setAttribute('aria-label', 'Dismiss');
		x.onclick = () => { h.hidden = true; cacheDismissed.set(h.dataset.name, h.dataset.at); };
		h.append(act('Compact', '/compact'), act('Clear', '/clear'), x);
		$('compose').before(h);
	}
	const c = data.cache, tokens = data.context?.tokens || 0;
	const expired = c && Date.now() - Date.parse(c.at) > c.ttl * 1000;
	h.hidden = !(expired && data.state !== 'working' && tokens >= 50000 && cacheDismissed.get(v.name) !== c.at);
	if (h.hidden) return;
	Object.assign(h.dataset, { name: v.name, at: c.at });
	h.querySelector('.cache-hint-text').textContent = `Cache expired: your next message re-sends ${fmtTokens(tokens)} tokens uncached.`;
}

function copyButton(getText) {
	const b = el('button', 'copy-btn', 'Copy');
	b.type = 'button';
	b.onclick = (e) => {
		e.stopPropagation();
		copyText(getText()).then(() => { b.textContent = 'Copied'; setTimeout(() => { b.textContent = 'Copy'; }, 1200); }, () => toast('copy failed'));
	};
	return b;
}

// highlighted code: a <pre><code> with highlight.js applied, or plain when the language is unknown
function codeBlock(text, lang, cls) {
	const pre = el('pre', cls);
	const code = el('code', 'hljs');
	if (lang === 'output') code.innerHTML = highlightOutput(text);
	else if (lang && hljs.getLanguage(lang)) code.innerHTML = hljs.highlight(text, { language: lang, ignoreIllegals: true }).value;
	else code.textContent = text;
	pre.append(code);
	return pre;
}

const PREVIEW_LINES = 6;
const PREVIEW_CHARS = 700;
const OUTPUT_LANGS = ['json', 'bash', 'diff', 'yaml', 'ini', 'xml', 'python', 'go', 'javascript', 'sql', 'makefile'];

// The language a tool result is shown in: JSON when it parses, otherwise highlight.js's best guess
// when it is confident, and bash for Bash output it can't place (so shell output is always coloured).
function outputLang(text, tool) {
	const t = text.trim();
	if ((t.startsWith('{') || t.startsWith('[')) && (() => { try { JSON.parse(t); return true; } catch { return false; } })()) return 'json';
	const guess = hljs.highlightAuto(text.slice(0, 2000), OUTPUT_LANGS);
	if (guess.relevance >= 5) return guess.language;
	return tool === 'Bash' ? 'output' : '';
}

// Plain command output (ls, seq, ps, logs...) has nothing a language grammar recognises, so it gets
// terminal-style colouring instead: errors, URLs, paths, permission strings, times, numbers, strings.
const OUTPUT_RE = /(?<bad>\b(?:error|errors|failed|failure|fatal|denied|refused|panic|not found)\b)|(?<good>\b(?:ok|success|succeeded|passed|done|active)\b)|(?<url>https?:\/\/[^\s'"<>]+)|(?<perm>(?<![\w-])[dlcbsp-][rwxsStT-]{9}[.+@]?(?!\w))|(?<path>(?:~|\.{1,2})?\/[\w.@%+-]+(?:\/[\w.@%+-]*)*|(?<![\w/])[\w.@%+-]+\/(?=\s|$))|(?<time>\b\d{1,2}:\d{2}(?::\d{2})?\b)|(?<num>\b\d+(?:\.\d+)?[kKmMgGtT]?\b)|(?<str>"[^"\n]*"|'[^'\n]*')/gi;
const OUTPUT_CLS = { bad: 'hljs-deletion', good: 'hljs-addition', url: 'hljs-link', perm: 'hljs-keyword', path: 'hljs-attr', time: 'hljs-symbol', num: 'hljs-number', str: 'hljs-string' };
const escapeHTML = (t) => t.replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[ch]);

function highlightOutput(text) {
	let out = '';
	let last = 0;
	for (const m of text.matchAll(OUTPUT_RE)) {
		const kind = Object.keys(m.groups).find((k) => m.groups[k] !== undefined);
		out += escapeHTML(text.slice(last, m.index)) + `<span class="${OUTPUT_CLS[kind]}">${escapeHTML(m[0])}</span>`;
		last = m.index + m[0].length;
	}
	return out + escapeHTML(text.slice(last));
}

// A code/output block that shows the first few lines, with a button to show the rest.
function previewBlock(text, lang, cls) {
	const lines = text.split('\n');
	const long = lines.length > PREVIEW_LINES || text.length > PREVIEW_CHARS;
	const wrap = el('div', 'pv');
	let pre = codeBlock(long ? lines.slice(0, PREVIEW_LINES).join('\n').slice(0, PREVIEW_CHARS) : text, lang, cls);
	wrap.append(pre);
	if (long) {
		const more = el('button', 'pv-more', `▸ show all ${lines.length} line${lines.length === 1 ? '' : 's'}`);
		more.type = 'button';
		more.onclick = () => { const full = codeBlock(text, lang, cls); pre.replaceWith(full); pre = full; more.remove(); };
		wrap.append(more);
	}
	return wrap;
}

// Puts asides (like this one) in italics: each "(" with its ")" in the same paragraph, also around
// links and code, which keep their own look. "file(s)" and "main()" are no asides.
function italicAsides(box) {
	const nodes = [], open = [], asides = [];
	const walk = document.createTreeWalker(box, NodeFilter.SHOW_TEXT);
	let block = null, before = '';
	for (let node; (node = walk.nextNode());) {
		const code = node.parentElement.closest('pre, code'), its = node.parentElement.closest('p, li, td, th, h1, h2, h3, h4, h5, h6, blockquote, div');
		if (its !== block) { open.length = 0; block = its; before = ''; }
		if (code) { before = node.data.slice(-1) || before; continue; }
		const n = nodes.push(node) - 1;
		for (let i = 0; i < node.data.length; i++) {
			const ch = node.data[i];
			if (ch === '(') open.push({ n, i, aside: !/[\p{L}\p{N}_]/u.test(before) });
			else if (ch === ')' && open.length) {
				const from = open.pop();
				if (from.aside && !open.some((o) => o.aside) && !(from.n === n && from.i === i - 1)) asides.push([from, { n, i }]);
			}
			before = ch;
		}
	}
	for (const [from, to] of asides.reverse()) { // from the end, so the places before stay right
		for (let n = to.n; n >= from.n; n--) {
			const part = document.createRange();
			part.setStart(nodes[n], n === from.n ? from.i : 0);
			part.setEnd(nodes[n], n === to.n ? to.i + 1 : nodes[n].data.length);
			if (part.toString().trim()) part.surroundContents(el('i'));
		}
	}
}

function renderMarkdown(target, text) {
	target.innerHTML = DOMPurify.sanitize(marked.parse(text, { gfm: true }), PURIFY);
	target.querySelectorAll('pre > code').forEach((code) => {
		const lang = [...code.classList].find((c) => c.startsWith('language-'))?.slice(9);
		if (lang && hljs.getLanguage(lang)) code.innerHTML = hljs.highlight(code.textContent, { language: lang, ignoreIllegals: true }).value;
		else hljs.highlightElement(code);
		code.classList.add('hljs');
		const pre = code.parentElement;
		pre.classList.add('has-copy');
		pre.append(copyButton(() => code.textContent));
	});
	target.querySelectorAll('table').forEach((table) => {
		const wrap = el('div', 'table-wrap');
		table.replaceWith(wrap);
		wrap.append(table);
		// browsers ignore max-width on a table cell: a box inside caps it, so a long cell wraps instead of stretching
		table.querySelectorAll('th, td').forEach((cell) => { const d = el('div', 'cell'); d.append(...cell.childNodes); cell.append(d); });
	});
}


// The last touch, scroll or key anywhere in the page, sent with every chat poll so tether can record when someone was reading
let lastInput = Date.now();
for (const type of ['pointerdown', 'keydown', 'wheel', 'touchmove', 'scroll']) document.addEventListener(type, () => { lastInput = Date.now(); }, { passive: true, capture: true });

function startChat(v) {
	if (!v.chat) {
		const c = v.chat = { offset: -1, transcript: null, tools: new Map(), asks: new Map(), timer: 0, busy: false, state: '', live: false, group: null, prevTS: 0, pending: [], said: [], turn: [], folds: [] }; // said: your messages in the transcript that had no bubble yet
		$('chat-log').classList.add('loading'); // a big spinner until the backlog is drawn
		c.busy = true; // what this device kept of it comes first, then what's new
		savedChat(v.name).then((kept) => {
			if (v !== view || !kept) return;
			try { drawChat(v, { ...kept, state: live.find((s) => s.name === v.name)?.state || 'idle' }); } catch { Object.assign(c, { offset: -1, transcript: null }); return; }
			c.saved = true;
			c.offset = kept.offset;
			endGroup(v);
			$('chat-log').classList.remove('loading');
			$('chat-status').hidden = true; // what it's doing now isn't known yet
			contextBar(kept.context, kept.usage);
			gitLine(kept.git);
			$('chat').scrollTop = $('chat').scrollHeight;
		}).finally(() => { c.busy = false; pollChat(v, true); });
		return;
	}
	pollChat(v, true);
}

// Draws a chat's events: all it has on a first load, or what's new.
function drawChat(v, data) {
	const c = v.chat, log = $('chat-log');
	if (data.transcript !== c.transcript) { // first load, /clear, or a resume switched transcripts
		log.replaceChildren();
		c.tools.clear();
		c.asks.clear();
		c.legacyAsk = null;
		c.group = null;
		c.prevTS = 0;
		c.followed = null;
		c.pending = [];
		c.said = [];
		c.cacheSeen = new Set();
		c.turn = [];
		c.folds = [];
		c.rewound = '';
		c.transcript = data.transcript;
		c.live = false;
		c.start = data.start || 0; // where the loaded history begins; scrolling up loads what's before it
	}
	for (const e of data.events) {
		renderEvent(v, e);
		if (e.k === 'user') c.turn = []; // what a turn changed is counted from its message on
		c.turn.push(e);
	}
	const legacy = data.legacyQuestion;
	if (legacy?.id !== c.legacyAsk?.id) {
		if (c.legacyAsk && !c.legacyAsk.card.classList.contains('done')) {
			c.legacyAsk.card.remove();
			c.asks.delete(c.legacyAsk.id);
		}
		c.legacyAsk = null;
		if (legacy) {
			endGroup(v);
			const card = askCard(v, legacy);
			log.append(card);
			c.legacyAsk = { id: legacy.id, card };
		}
	}
	if (!data.more) showRewound(v, data);
	showSendNow(v);
	showOutbox(v); // messages still waiting to be sent, at the bottom
}

// The last queued message has a button that sends everything queued now, like holding the send button
// does: Claude Code's send-now key takes the whole queue, also with nothing typed.
function showSendNow(v) {
	const last = v.chat.pending.findLast((p) => !p.sent); // sent: not in Claude's queue yet
	const old = $('chat-log').querySelector('.send-now');
	if (last && old && last.wrap.contains(old)) return;
	old?.remove();
	if (!last) return;
	const b = el('button', 'unsent-btn send-now', 'Send now');
	b.type = 'button';
	b.onclick = async () => {
		b.disabled = true;
		try { await api('/api/send', { name: v.name, text: '', now: true }); } catch (x) { toast(x.message); }
		b.disabled = false;
	};
	last.wrap.querySelector('.msg-time').append(b);
}

function stopChat(v) {
	if (v.chat) clearTimeout(v.chat.timer);
}

async function pollChat(v, now) {
	const c = v.chat;
	if (!c || v !== view || v.mode !== 'chat' || v.ended) return;
	clearTimeout(c.timer);
	if (!now && document.hidden && !carOn(v.name)) { c.timer = setTimeout(() => pollChat(v), 2000); return; } // car mode speaks from a background tab too
	if (c.busy) { c.again = true; return; } // a nudge mid-fetch: fetch again once this one is done
	c.busy = true;
	c.asked = Date.now();
	c.ctl = new AbortController();
	let failed = true, more = false; // more: a long backlog comes in parts
	try {
		const q = new URLSearchParams({ name: v.name, offset: c.offset, transcript: c.transcript || '', idle: ((Date.now() - lastInput) / 1000).toFixed(1) });
		if (carOn(v.name)) q.set('car', '1'); // the server starts the spoken summary as soon as a turn ends
		if (pageFocused()) q.set('focus', '1'); // you're looking at it: the server holds its phone alerts
		const res = await ask(`/api/chat?${q}`, { ctl: c.ctl, slow: true }).catch(() => ({ offline: true }));
		if (res.offline && c.again) { failed = false; return; } // given up for a new try, see catchUp
		if (v !== view) return;
		if (res.status === 404) { $('chat-log').classList.remove('loading'); ended(v); return; }
		if (!res.ok) { connection(false); $('chat-log').classList.remove('loading'); showOutbox(v); return; } // keep what's on screen
		const data = res.data;
		failed = false;
		connection(true);
		if (v !== view || v.mode !== 'chat') return;
		const log = $('chat-log'), box = $('chat');
		const fresh = data.transcript !== c.transcript;
		const nearBottom = fresh || (!c.live && !c.saved) || c.stuck !== false; // at the bottom as of your last scroll: follow new content
		drawChat(v, data);
		if (data.transcript) keepChat(v.name, data, fresh);
		if (!c.live && data.state === 'working') { // opened while Claude works: what it's on now is open, as if you had watched it start
			const last = c.group?.body.lastElementChild;
			if (last?.matches('.tool-item, .think-item')) { last.open = true; c.followed = last; }
		}
		c.offset = data.offset;
		more = !!data.more;
		c.state = data.state;
		if (turnDone(data.state)) log.querySelectorAll('.agent-card.running').forEach((x) => x.classList.remove('running')); // nothing is: it ended with an earlier Claude Code
		if (!more && turnDone(data.state) && c.turn?.length) showTurnEdits(v.name, c.turn); // the live turn only: older history (loadOlder) never feeds c.turn
		if (data.state !== 'working' || COMPACTING_RE.test(data.activity || '')) endGroup(v); // turn over, or compacting: fold it
		else if (c.group && !c.group.opened) c.group.el.open = c.group.opened = true; // running: open once, so you see it work; closing it yourself sticks
		const empty = log.querySelector(':scope > .chat-empty');
		if (log.children.length > (empty ? 1 : 0)) empty?.remove();
		else if (!empty) log.append(el('div', 'chat-empty', data.transcript ? 'No messages yet' : 'Waiting for the session to start…'));
		else empty.textContent = data.transcript ? 'No messages yet' : 'Waiting for the session to start…';
		chatStatus(v, data.state, data.activity, data.prompt, data.login, data.error, data.notice);
		carUpdate(v, data, c.live); // before c.live is set below: nothing from the first load is spoken
		markSeen(v.name);
		const s = live.find((x) => x.name === v.name);
		if (s && data.title) s.title = data.title; // a /rename shows without waiting for the session list
		viewHeader(v.name, data.state);
		renderModelChip(v, data.model);
		contextBar(data.context, data.usage);
		cacheHint(v, data);
		todoList(v, data);
		permMode(v, data.mode);
		loginHints();
		gitLine(data.git);
		if (nearBottom) box.scrollTop = box.scrollHeight;
		else if (data.events.length) { $('jump').classList.add('new'); $('jump').hidden = false; }
		if (!c.live && box.scrollTop < 400) await loadOlder(v); // first load too short to scroll: fill the screen from further back
		c.live ||= !more; // the rest of the backlog isn't new either
		if ($('chat-log').classList.contains('loading')) {
			$('chat-log').classList.remove('loading');
			box.scrollTop = box.scrollHeight; // the status line just appeared under the backlog
		}
	} catch { /* network blip: try again on the next tick */ } finally {
		c.busy = false;
		const again = c.again;
		c.again = false;
		if (v === view && v.mode === 'chat' && !v.ended) c.timer = setTimeout(() => pollChat(v), again || more ? 0 : failed ? 3000 : events.ok ? 15000 : c.state === 'working' ? 800 : 2000);
	}
}

const TOOL_VERBS = {
	Bash: ['ran', 'shell command'], Read: ['read', 'file'], Write: ['wrote', 'file'], Edit: ['edited', 'file'],
	MultiEdit: ['edited', 'file'], NotebookEdit: ['edited', 'notebook'], Grep: ['searched', 'time'], Glob: ['searched', 'time'],
	WebFetch: ['fetched', 'page'], WebSearch: ['searched the web', 'time'],
	Skill: ['used', 'skill'], TodoWrite: ['updated', 'todo list'],
};

// Claude Code folds each turn's thinking and tool calls into one line like "Thought for 20s, ran 2
// shell commands". Same here, split at each text: the thinking and tool calls before a reply fold
// into one line above it, and the reply shows as a normal message. The group stays open while it
// runs and folds at the next text, message or question, or when Claude stops working.
// An MCP tool's name, mcp__server__tool, as "server · tool"; other names as they are.
function toolLabel(name) {
	const m = /^mcp__(.+?)__(.+)$/.exec(name || '');
	return m ? `${m[1]} · ${m[2]}` : name;
}

function groupSummary(g) {
	const parts = [];
	if (g.think) parts.push(`thought for ${Math.max(1, Math.round(g.think))}s`);
	const counts = new Map();
	for (const name of g.tools) {
		const [verb, noun] = TOOL_VERBS[name] || ['used', 'tool'];
		const key = `${verb}|${noun}`;
		counts.set(key, (counts.get(key) || 0) + 1);
	}
	for (const [key, n] of counts) {
		const [verb, noun] = key.split('|');
		parts.push(noun === 'time' ? `${verb} ${n} time${n === 1 ? '' : 's'}` : `${verb} ${n} ${noun}${n === 1 ? '' : 's'}`);
	}
	const text = parts.join(', ') || 'working';
	g.label.textContent = text[0].toUpperCase() + text.slice(1);
	g.el.classList.toggle('running', g.running > 0);
}

function currentGroup(v) {
	const c = v.chat;
	if (c.group) return c.group;
	const d = el('details', 'group');
	const sum = el('summary');
	const label = el('span', 'group-label');
	sum.append(label);
	const body = el('div', 'group-body');
	d.append(sum, body);
	const g = { el: d, label, body, think: 0, tools: [], running: 0 };
	$('chat-log').append(d);
	c.group = g;
	groupSummary(g);
	return g;
}

function endGroup(v) {
	unfollow(v.chat);
	const g = v.chat.group;
	if (g) g.el.open = false;
	v.chat.group = null;
}

// Scrolled near the top: render the history before what's loaded off-page, then put it above,
// keeping what's on screen where it was.
async function loadOlder(v) {
	const c = v.chat;
	if (!c || c.loadingOlder || !c.start || !c.transcript) return;
	c.loadingOlder = true;
	let moved = false;
	try {
		const q = new URLSearchParams({ name: v.name, transcript: c.transcript, before: c.start });
		const res = await ask(`/api/chat?${q}`).catch(() => null); // no connection: the next scroll tries again
		if (!res?.ok) return;
		const data = res.data;
		if (v !== view || q.get('transcript') !== c.transcript) return;
		const log = $('chat-log');
		const older = el('div', 'chat-log');
		const saved = { group: c.group, followed: c.followed, prevTS: c.prevTS, live: c.live, pending: c.pending, folds: c.folds };
		Object.assign(c, { group: null, followed: null, prevTS: 0, live: false, pending: [], folds: [] });
		older.hidden = true;
		let folds = [];
		log.before(older); // in the page while it renders, so $('chat-log') finds it
		log.id = '';
		older.id = 'chat-log';
		try {
			for (const e of data.events) renderEvent(v, e);
			endGroup(v);
		} finally {
			older.id = '';
			log.id = 'chat-log';
			folds = c.folds;
			Object.assign(c, saved);
			older.remove(); // keeps its children, which move above the log next
		}
		older.querySelectorAll('.running').forEach((x) => x.classList.remove('running')); // their results are in the newer part
		c.folds = [...folds, ...fillFolds(c.folds, older)];
		c.start = data.start;
		moved = true;
		const box = $('chat');
		const h = box.scrollHeight;
		log.querySelector(':scope > .chat-empty')?.remove();
		log.prepend(...older.childNodes);
		box.scrollTop += box.scrollHeight - h;
	} finally {
		c.loadingOlder = false;
	}
	if (v === view && moved && $('chat').scrollTop < 400) await loadOlder(v); // still near the top: keep going
}

// Follow along: while Claude works, the newest thinking or tool call is open; it folds again when the
// next one arrives or Claude replies. Items you opened yourself are left alone.
function follow(c, item) {
	if (!c.live) return;
	unfollow(c);
	item.open = true;
	c.followed = item;
}
function unfollow(c) {
	if (c.followed) c.followed.open = false;
	c.followed = null;
}

// File changes show like Claude Code: outside the folded line, open, as a diff. The turn's line
// closes before the card and a new one starts after it.
const EDIT_TOOLS = new Set(['Edit', 'MultiEdit', 'Write']);
// On a running command: Claude Code's Ctrl+B, which leaves it running and lets Claude go on.
function backgroundButton(v) {
	const b = el('button', 'tool-bg', 'Run in background');
	b.type = 'button';
	b.title = 'Leave it running and let Claude go on';
	b.onclick = async () => {
		b.disabled = true;
		try { await api('/api/key', { name: v.name, key: 'background' }); } catch (x) { toast(x.message); }
		setTimeout(() => { b.disabled = false; }, 3000); // gone by then if it worked
	};
	return b;
}

// what a tool call is about; a file the file browser can open is a link to it
function toolSum(v, e) {
	if (!e.summary) return '';
	const sum = el('span', 'tool-sum', ' · ');
	if (!e.file) { sum.append(e.summary); return sum; }
	const a = el('a', 'tool-file', e.summary);
	a.href = filesHash(v.name, e.file, EDIT_TOOLS.has(e.name)); // an edit opens at its changes, while they aren't committed
	a.title = 'Open in Files';
	sum.append(a);
	return sum;
}

const DIFF_PREVIEW = 40;

function editCard(v, e) {
	endGroup(v);
	const card = el('div', 'edit-card running');
	const head = el('div', 'tool-head');
	head.append(el('span', 'tool-dot', '●'), el('span', 'tool-name', e.name), toolSum(v, e));
	const body = editBody(e);
	card.append(head, body);
	$('chat-log').append(card);
	v.chat.tools.set(e.id, { card, body, e });
}

// an edit's change: a diff for Edit and MultiEdit, the content for Write
function editBody(e) {
	if (e.patch?.length) return diffView(null, e.patch, e.fileLang);
	return e.lang === 'diff' ? diffView(e.code.split('\n').map((l) => l[0] + l.slice(2)), null, e.fileLang) : e.code ? previewBlock(e.code, e.lang) : el('div');
}

// The result: Claude Code's own patch, with line numbers, replaces the diff made from the input. A
// new file has no patch and keeps its content; a failed or refused change shows why.
function editResult(t, e) {
	t.card.classList.remove('running');
	const [first, ...more] = e.patches || [];
	const patch = first?.hunks || e.patch;
	if (patch?.length) {
		const d = diffView(null, patch, first?.lang || t.e?.fileLang);
		t.body.replaceWith(d);
		t.body = d;
	}
	for (const p of more) {
		if (p.hunks?.length) t.card.append(el('div', 'tool-head', p.path), diffView(null, p.hunks, p.lang));
	}
	if (e.error) {
		t.card.classList.add('failed');
		t.card.append(previewBlock(e.text || 'failed', '', 'err'));
	}
}

// A diff, from lines prefixed ' ', '-' or '+' (anything else is a gap between parts), or from patch
// hunks, which number each line. Long diffs show the first lines with a button for the rest. Each
// line's code is coloured in the file's language, when known. With ask ({name, path}: a session's file),
// tapping a line offers "Ask about this line".
function diffView(lines, hunks, lang, all, ask) {
	const rows = [];
	if (hunks) {
		hunks.forEach((h, i) => {
			if (i) rows.push(['gap', '', '⋯']);
			let o = h.oldStart, n = h.newStart;
			for (const l of h.lines) {
				if (l[0] === '-') rows.push(['del', o++, l.slice(1)]);
				else if (l[0] === '+') rows.push(['add', n++, l.slice(1)]);
				else { rows.push(['ctx', n++, l.slice(1)]); o++; }
			}
		});
	} else {
		for (const l of lines) rows.push([{ '-': 'del', '+': 'add', ' ': 'ctx' }[l[0]] || 'gap', '', l[0] === '-' || l[0] === '+' || l[0] === ' ' ? l.slice(1) : l]);
	}
	const wrap = el('div', 'diff');
	const add = (from, to) => {
		for (const [kind, num, text] of rows.slice(from, to)) {
			const row = el('div', `dl ${kind}`);
			const dt = el('span', 'dt hljs');
			if (kind !== 'gap' && lang && hljs.getLanguage(lang)) dt.innerHTML = hljs.highlight(text, { language: lang, ignoreIllegals: true }).value;
			else dt.textContent = text;
			row.append(el('span', 'dn', String(num)), el('span', 'dm', { del: '-', add: '+' }[kind] || ' '), dt);
			if (ask && kind !== 'gap') row.addEventListener('click', (e) => askOffer(row, e, ask, num === '' || kind === 'del' ? null : num, text));
			wrap.insertBefore(row, wrap.querySelector(':scope > .pv-more'));
		}
	};
	add(0, all ? rows.length : DIFF_PREVIEW);
	if (!all && rows.length > DIFF_PREVIEW) {
		const more = el('button', 'pv-more', `▸ show all ${rows.length} lines`);
		more.type = 'button';
		more.onclick = () => { add(DIFF_PREVIEW); more.remove(); };
		wrap.append(more);
	}
	return wrap;
}

// The one open "Ask about this line" button, on a diff line. The code is untrusted file content: only
// ever text. A deleted line has no number on the new side.
let askOpen = null;
function askClose() {
	askOpen?.remove();
	askOpen = null;
}
function askOffer(row, e, ask, line, text) {
	if (e.target.closest('.turn-ask') || getSelection()?.toString()) return;
	const had = askOpen?.previousSibling === row;
	askClose();
	if (had) return;
	const b = el('button', 'turn-ask', 'Ask about this line');
	b.type = 'button';
	b.onclick = () => { askClose(); askAboutLine(ask.name, ask.path, line, text); };
	row.after(b);
	askOpen = b;
}
document.addEventListener('click', (e) => { if (askOpen && !askOpen.previousSibling.contains(e.target) && e.target !== askOpen) askClose(); });
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && askOpen) askClose(); });

// An image from the transcript; tap to open it full size.
function chatImage(v, ref) {
	return imageLink(`/api/image?${new URLSearchParams({ name: v.name, transcript: v.chat.transcript, ref })}`);
}

// Pictures in Claude's reply are files on the server, by path.
function replyImages(v, body) {
	for (const img of body.querySelectorAll('img')) {
		let path = img.getAttribute('src') || '';
		if (!path || /^([a-z][a-z0-9+.-]*:|\/\/|#)/i.test(path)) continue;
		try { path = decodeURIComponent(path); } catch { /* a plain % in the name */ }
		const a = imageLink(`/api/image/file?${new URLSearchParams({ name: v.name, path })}`, 'picture not found');
		if (img.alt) a.firstChild.alt = img.alt;
		img.replaceWith(a);
	}
}

function imageLink(src, gone = src.startsWith('/api/upload') && 'expired') { // uploads are removed after 7 days
	const a = el('a', 'chat-img loading');
	a.href = src;
	a.target = '_blank';
	a.rel = 'noopener';
	const img = el('img');
	img.src = src;
	img.alt = 'image';
	img.loading = 'lazy';
	for (const done of ['load', 'error']) img.addEventListener(done, () => a.classList.remove('loading'), { once: true });
	img.addEventListener('load', () => { // an image above the bottom grew the page: stay at the bottom if you were there
		const box = $('chat');
		if (view?.chat && view.chat.stuck !== false && box.contains(img)) box.scrollTop = box.scrollHeight;
	}, { once: true });
	if (gone) img.addEventListener('error', () => {
		const tile = el('div', 'chat-img-expired');
		tile.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="2"/><path d="M3 16l5-5 4 4M14 13l2-2 5 5M4 4l16 16"/></svg>';
		tile.append(el('span', null, gone));
		a.replaceWith(tile);
	}, { once: true });
	a.append(img);
	a.onclick = (e) => { e.preventDefault(); openViewer(src); }; // a new window in a Home Screen app has no way back
	return a;
}

// Full-size image viewer: tap anywhere, the close button or Esc to close.
function openViewer(src) {
	$('viewer-img').src = src;
	$('viewer').hidden = false;
}
function closeViewer() {
	$('viewer').hidden = true;
	$('viewer-img').removeAttribute('src');
}
$('viewer').onclick = closeViewer;
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && !$('viewer').hidden) { e.preventDefault(); closeViewer(); } });

// Copy: on every message, shown on hover with a mouse and always on touch screens.
const COPY_ICON = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="8" y="8" width="12" height="12" rx="2.5"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/></svg>';
// With a mouse, the copy button shows while the pointer is anywhere on the message's row, not
// only over the bubble itself.
{
	let hovered = null, frame = 0, y = 0;
	const set = (m) => {
		if (m === hovered) return;
		hovered?.classList.remove('msg-row-hover');
		hovered = m;
		m?.classList.add('msg-row-hover');
	};
	$('chat').addEventListener('mousemove', (e) => {
		y = e.clientY;
		if (frame) return;
		frame = requestAnimationFrame(() => {
			frame = 0;
			set([...$('chat').querySelectorAll('.msg-user, .msg-ai')].find((m) => {
				const r = m.getBoundingClientRect();
				return r.top <= y && y <= r.bottom && m.checkVisibility(); // not inside a folded turn
			}) || null);
		});
	});
	$('chat').addEventListener('mouseleave', () => set(null));
}

function msgCopyButton(text) {
	const b = el('button', 'msg-copy');
	b.type = 'button';
	b.title = 'Copy';
	b.setAttribute('aria-label', 'Copy');
	b.innerHTML = COPY_ICON;
	b.onclick = async (e) => {
		e.stopPropagation();
		try {
			await copyText(text);
			b.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>';
			setTimeout(() => { b.innerHTML = COPY_ICON; }, 1200);
		} catch (x) {
			toast(x.message);
		}
	};
	return b;
}

function stamp(ts) {
	return el('div', 'msg-time', timeFmt(ts));
}

// Images attached from the compose box, by their upload path, with a local preview URL. Claude Code
// turns each image path in a message into "[Image #1]", so a message with images is shown with the
// previews instead of the paths, and matched to the transcript with the image tags left out.
const sentImages = new Map();
const imageTags = (t) => t.replace(/\[Image #\d+\]/g, ' ').replace(/\s+/g, ' ').trim();
const dropImageTags = (t) => t.replace(/ *\[Image #\d+\] */g, ' ').replace(/^ +| +$/gm, '').trim(); // for showing: the image is in the bubble
// A message sent while Claude works reaches the transcript as plain text with each upload's path,
// not as an image, so the paths of this session's uploaded images are shown as the images.
function uploadImages(v, text) {
	const re = new RegExp(`\\S*/uploads/${v.name}/(\\d{6}-\\d+-[\\w.-]+\\.(?:png|jpe?g|gif|webp))(?=\\s|$)`, 'gi');
	const files = [];
	const rest = text.replace(re, (_, f) => { files.push(f); return ' '; });
	if (!files.length) return { text, imgs: [] };
	return { text: rest.replace(/^ +| +$/gm, '').trim(), imgs: files.map((f) => imageLink(`/api/upload?${new URLSearchParams({ name: v.name, file: f })}`)) };
}
const atSpaces = (s) => s.replace(/ *@/g, '@'); // Qwen Code puts a space before every @
const pendingMatch = (p, text) => atSpaces(p.text) === atSpaces(text) || p.text === unwrapPastes(text).trim() || (p.imgKey !== undefined && p.imgKey === imageTags(text));
// A message sent with text left in Claude's box is joined to the end of it: the joined one is shown instead.
const joinedMatch = (p, text) => unwrapPastes(text).trim().endsWith(p.text) || (!!p.imgKey && imageTags(text).endsWith(p.imgKey));

// Claude Code wraps pasted text in <pasted_content id="…"> tags; a bubble shows it as a quote block.
const PASTE_RE = /<pasted_content id="([^"]*)">\n?([\s\S]*?)\n?<\/pasted_content(?: id="\1")?>/g;
const unwrapPastes = (text) => text.replace(PASTE_RE, '$2');
// A queued message shows each paste folded to "Pasted N lines", tap to open; it opens once delivered.
function userBubble(text, queued) {
	const bubble = el('div', 'msg-user');
	if (!text) return bubble;
	text = text.replace(/\n{3,}/g, '\n\n');
	let last = 0;
	for (const m of text.matchAll(PASTE_RE)) {
		const before = text.slice(last, m.index).replace(/\s+$/, '');
		if (before) bubble.append(before);
		if (queued) {
			const n = m[2].split('\n').length;
			const paste = el('div', 'msg-paste folded');
			const fold = el('button', 'msg-paste-fold', `Pasted ${n} line${n === 1 ? '' : 's'}`);
			fold.type = 'button';
			fold.onclick = (e) => { e.stopPropagation(); paste.classList.toggle('folded'); };
			paste.append(fold, el('div', 'msg-paste-body', m[2]));
			bubble.append(paste);
		} else {
			bubble.append(el('div', 'msg-paste', m[2]));
		}
		last = m.index + m[0].length;
	}
	const rest = last ? text.slice(last).replace(/^\s+/, '') : text;
	if (rest) bubble.append(rest);
	return bubble;
}

// The compose box shows the message right away instead of waiting for it to reach the transcript;
// the user event matches it by text like a queued one. Slash and ! commands never show as messages.
function showSent(v, text, always) {
	const c = v.chat;
	text = text.trim();
	if (!c || !text) return null;
	const imgs = [...sentImages.keys()].filter((path) => text.includes(path));
	let shown = text;
	for (const path of imgs) shown = shown.split(path).join(' ');
	shown = imgs.length ? shown.replace(/[ \t]+/g, ' ').trim() : shown;
	const slash = /^[\/!]/.test(shown); // checked without the image paths, which start with "/"
	if (slash && !always) return null;
	const wrap = el('div', 'msg-user-wrap');
	const bubble = el('div', 'msg-user', shown ? shown.replace(/\n{3,}/g, '\n\n') : null);
	for (const path of imgs) bubble.append(imageLink(sentImages.get(path)));
	bubble.append(stamp(new Date().toISOString()));
	if (shown) bubble.append(msgCopyButton(shown));
	wrap.append(bubble);
	$('chat-log').querySelector(':scope > .chat-empty')?.remove();
	$('chat-log').append(wrap);
	const p = { text, wrap, ts: '', sent: true, slash };
	if (imgs.length) p.imgKey = imageTags(shown);
	c.pending.push(p);
	return p;
}

function unshowSent(v, p) {
	if (!p) return;
	p.wrap.remove();
	const i = v.chat.pending.indexOf(p);
	if (i >= 0) v.chat.pending.splice(i, 1);
}

// A compaction: one folded line, tap it for the summary Claude carries on from.
function compactBlock(label) {
	const d = el('details', 'group compact');
	const sum = el('summary');
	sum.append(el('span', 'group-label', label));
	d.append(sum, el('div', 'compact-body'));
	return d;
}

function renderEvent(v, e) {
	const c = v.chat;
	const log = $('chat-log');
	const ts = e.ts ? Date.parse(e.ts) : 0;
	const since = ts && c.prevTS ? Math.max(1, Math.round((ts - c.prevTS) / 1000)) : 1;
	if (ts) c.prevTS = ts;
	switch (e.k) {
	case 'queued': {
		// sent while Claude works: show it now, marked queued, until Claude takes it in
		const sent = c.pending.find((p) => p.sent && (!e.text ? !p.held : pendingMatch(p, e.text))); // no text: sent during a compaction, so not one tether still holds for a model switch
		if (sent) { // already on screen from the compose box: just mark it queued
			sent.sent = false;
			sent.wrap.classList.add('queued');
			if (sent.imgKey === undefined && e.text?.includes('<pasted_content')) { // Claude took it as a paste: fold it like one
				const bubble = userBubble(e.text, true);
				bubble.append(el('div', 'msg-time'), msgCopyButton(unwrapPastes(e.text)));
				sent.wrap.replaceChildren(bubble);
			}
			sent.wrap.querySelector('.msg-time').textContent = 'Queued';
			break;
		}
		if (!e.text) break; // typed elsewhere: it shows once Claude takes it in
		unshowSent(v, c.pending.find((p) => p.sent && joinedMatch(p, e.text.trim())));
		const wrap = el('div', 'msg-user-wrap queued');
		const up = uploadImages(v, e.text);
		const bubble = userBubble(up.text, true);
		bubble.append(...up.imgs, el('div', 'msg-time', 'Queued'));
		if (up.text) bubble.append(msgCopyButton(unwrapPastes(up.text)));
		wrap.append(bubble);
		log.append(wrap);
		c.pending.push({ text: e.text, wrap, ts: e.ts });
		c.said.push(e.text.trim());
		break;
	}
	case 'cache': { // a reply that re-sent its context uncached: one line per reply, which spans several transcript lines
		if (!c.cacheSeen || c.cacheSeen.has(e.id)) break;
		c.cacheSeen.add(e.id);
		endGroup(v);
		const d = el('div', 'cache-miss', `Cache miss · ${fmtTokens(e.n)} tokens re-sent uncached`);
		d.title = 'The prompt cache had expired, or the conversation was just compacted or started, so this reply sent its whole context at full price.';
		log.append(d);
		break;
	}
	case 'interrupt': // you stopped Claude mid-turn
		endGroup(v);
		log.append(el('div', 'interrupted', 'Interrupted'));
		break;
	case 'unqueued':
		for (const p of c.pending) p.wrap.remove(); // pulled back into Claude's input box
		c.pending = [];
		break;
	case 'user': {
		endGroup(v);
		if (e.text) c.lastSent = { text: unwrapPastes(dropImageTags(e.text)), img: false }; // for the buttons under an error
		if (e.img) c.lastSent = { text: c.lastSent?.text || '', img: true };
		const i = e.text ? c.pending.findIndex((p) => pendingMatch(p, e.text.trim())) : -1;
		if (i >= 0) { // the queued bubble, now delivered: move it to where Claude took it in
			const [p] = c.pending.splice(i, 1);
			p.wrap.classList.remove('queued');
			p.wrap.querySelectorAll('.msg-paste-fold').forEach((b) => b.remove());
			p.wrap.querySelectorAll('.msg-paste.folded').forEach((d) => d.classList.remove('folded'));
			if (e.img) { // the server's copy from here on, which also works after a reload
				p.wrap.querySelectorAll('.chat-img').forEach((x) => x.remove()); // the other images come as their own events
				p.wrap.querySelector('.msg-time').before(chatImage(v, e.img));
			}
			p.wrap.querySelector('.msg-time').replaceWith(stamp(e.ts || p.ts));
			log.append(p.wrap, ...c.pending.slice(i).map((q) => q.wrap)); // the ones sent after it stay under it
			markPrompt(v, p.wrap, e.id);
			break;
		}
		if (e.text) unshowSent(v, c.pending.find((p) => p.sent && joinedMatch(p, e.text.trim())));
		if (e.text && isQwen(v.name)) c.pending.filter((p) => p.sent && `\n${atSpaces(e.text)}\n`.includes(`\n${atSpaces(p.text)}\n`)).forEach((p) => unshowSent(v, p)); // stopped, it takes the ones that waited as one
		if (e.text) c.said.push(e.text.trim());
		const wrap = el('div', 'msg-user-wrap');
		const up = uploadImages(v, e.text && e.img ? dropImageTags(e.text) : e.text || '');
		const bubble = userBubble(up.text);
		bubble.append(...up.imgs);
		if (e.img) bubble.append(chatImage(v, e.img));
		bubble.append(stamp(e.ts));
		if (up.text) bubble.append(msgCopyButton(unwrapPastes(up.text)));
		wrap.append(bubble);
		log.append(wrap);
		markPrompt(v, wrap, e.id);
		break;
	}
	case 'rewind': // you went back: the message with this id and what followed it is undone
		foldUndone(v, e.id);
		break;
	case 'ended': // something in the background; only agents show it
		if (c.tools.get(e.id)?.agent) agentEnded(c.tools.get(e.id).agent, e.text === 'failed');
		break;
	case 'text': {
		endGroup(v); // what came before folds above this reply
		if (e.error) { // the turn is over: only this notice stays of those since your last message
			for (let n = log.lastElementChild; n && !n.classList.contains('msg-user-wrap');) {
				const prev = n.previousElementSibling;
				if (n.matches('.flagged, .blocked')) n.remove();
				n = prev;
			}
		}
		const d = el('div', `msg-ai${e.error ? ' blocked' : ''}`); // blocked: the safeguards or an API error stopped the turn
		const body = el('div', 'msg-body');
		d.append(body, stamp(e.ts), msgCopyButton(e.text));
		log.append(d);
		renderMarkdown(body, e.text);
		replyImages(v, body);
		italicAsides(body);
		if (e.error && e.name) body.after(errorButtons(v, e.name));
		break;
	}
	case 'flagged': { // the safeguards flagged it and another model took over
		if (log.lastElementChild?.classList.contains('blocked')) break; // that one was blocked too; Claude Code logs the switch after
		endGroup(v);
		if (log.lastElementChild?.classList.contains('flagged')) log.lastElementChild.remove(); // switched twice in a row: the last model is the one answering
		const d = el('div', 'msg-ai flagged');
		d.append(el('div', 'msg-body', e.text), stamp(e.ts));
		if (c.live) chipChat(v.name).flagged = true; // this reply, as it comes in: the model chip doesn't call it a busy fallback (model.js). Not from the first load or older history
		log.append(d);
		break;
	}
	case 'compact': { // Claude Code compacted the conversation; its summary follows
		endGroup(v);
		log.append(compactBlock(e.ms ? `Compacted in ${Math.max(1, Math.round(e.ms / 1000))}s` : 'Compacted'));
		break;
	}
	case 'summary': {
		let d = log.lastElementChild;
		if (!d?.classList.contains('compact') || d.querySelector('.compact-body').textContent) {
			endGroup(v);
			d = compactBlock('Compacted');
			log.append(d);
		}
		d.querySelector('.compact-body').textContent = e.text;
		break;
	}
	case 'thinking': {
		// one tappable line with its first words, or the whole text, as set in Settings
		const g = currentGroup(v);
		g.think += e.ms ? e.ms / 1000 : since; // recorded duration; older transcripts: time since the previous event
		const text = e.text.trim();
		const item = el('details', 'think-item');
		const head = el('summary', 'think-head');
		head.append(el('span', 'think-label', 'Thinking'), el('span', 'think-preview', text.split('\n')[0]));
		item.append(head, el('div', 'think-line', text));
		g.body.append(item);
		follow(c, item);
		groupSummary(g);
		break;
	}
	case 'tool': {
		if (EDIT_TOOLS.has(e.name)) { editCard(v, e); break; }
		if (AGENT_TOOLS.has(e.name)) { agentCard(v, e); break; }
		const g = currentGroup(v);
		const item = el('details', 'tool-item running'); // collapsed: tap the line for the command and output
		const head = el('summary', 'tool-head');
		head.append(el('span', 'tool-dot', '●'), el('span', 'tool-name', e.name), toolSum(v, e));
		item.append(head);
		if (e.code) item.append(previewBlock(e.code, e.lang));
		if (e.name === 'Bash' && !isQwen(v.name) && !isCodex(v.name)) item.append(backgroundButton(v));
		item.toolName = e.name;
		g.body.append(item);
		follow(c, item);
		g.tools.push(e.name);
		g.running++;
		c.tools.set(e.id, { item, g });
		groupSummary(g);
		break;
	}
	case 'result': {
		const ask = c.asks.get(e.id);
		if (ask) { ask.answered(e.text); break; }
		const t = c.tools.get(e.id);
		if (!t) break;
		if (t.card) { editResult(t, e); break; }
		if (t.agent) { agentResult(t.agent, e); break; }
		t.item.classList.remove('running');
		t.g.running = Math.max(0, t.g.running - 1);
		if (e.text || e.img) {
			const out = el('div', `tool-out${e.error ? ' err' : ''}`);
			if (e.text) out.append(previewBlock(e.text, e.error ? '' : outputLang(e.text, t.item.toolName), e.error ? 'err' : null));
			if (e.img) out.append(chatImage(v, e.img));
			t.item.append(out);
		}
		groupSummary(t.g);
		break;
	}
	case 'ask':
		endGroup(v);
		log.append(askCard(v, e));
		break;
	}
}

// One of Claude's questions, drawn as markdown like its replies.
function questionText(text) {
	const d = el('div', 'ask-text msg-body');
	renderMarkdown(d, text || '');
	italicAsides(d);
	return d;
}

// A terminal prompt's text as it is, with its URLs as links that open in a new tab.
function askText(text) {
	const d = el('div', 'ask-text');
	const s = text || '';
	let at = 0;
	for (const m of s.matchAll(/https?:\/\/[^\s<>"')\]]+/g)) {
		const url = m[0].replace(/[.,;:!?]+$/, '');
		const a = el('a', null, url);
		a.href = url;
		a.target = '_blank';
		a.rel = 'noopener noreferrer';
		d.append(s.slice(at, m.index), a);
		at = m.index + url.length;
	}
	d.append(s.slice(at));
	return d;
}

// A question card. One question shows directly; several (or a multi-select) get tabs like Claude's
// own menu: one question at a time, then a SUBMIT tab that reviews the answers. Every question has
// a "type your own" box. The server turns the answers into the keys Claude's menu expects.
const askDrafts = new Map(); // half-answered question cards, kept while you look at other sessions

function askCard(v, e) {
	const qs = e.questions;
	const card = el('div', 'ask');
	const key = `${v.name}\n${e.id}`;
	if (!askDrafts.has(key)) askDrafts.set(key, { picks: qs.map(() => new Set()), texts: qs.map(() => ''), active: 0 });
	const draft = askDrafts.get(key);
	const { picks, texts } = draft;
	const tabbed = qs.length > 1 || qs[0]?.multiSelect;
	let active = draft.active;

	const answered = (i) => picks[i].size > 0 || texts[i] !== '';
	const answerLabel = (i) => [...[...picks[i]].sort((a, b) => a - b).map((n) => qs[i].options[n - 1].label), texts[i]].filter(Boolean).join(', ');

	const questionBody = (q) => {
		// Codex sends command approvals as async questions. Keep the original title for the reply.
		if (e.async && q.options.length === 2 && q.options[0].label === 'Cancel' && q.options[1].label === 'Approve once') {
			const approval = /^(Approve once in \/[^\r\n]*?\?) ([\s\S]+)$/.exec(q.question);
			if (approval) {
				const [, label, command] = approval;
				const block = codeBlock(command, 'bash', 'ask-body');
				const code = block.firstChild;
				const program = /^(\s*)([\w./-]+)/.exec(command);
				// Bash highlighting skips bare external commands such as git.
				if (!code.firstElementChild && program) {
					code.replaceChildren(program[1], el('span', 'hljs-title', program[2]), command.slice(program[0].length));
				}
				const body = document.createDocumentFragment();
				body.append(el('div', 'ask-text', label), block);
				return body;
			}
		}
		return questionText(q.question);
	};

	const tabs = el('div', 'ask-tabs');
	const panel = el('div', 'ask-panel');
	const err = el('div', 'ask-err');
	card.append(...(tabbed ? [tabs] : []), panel, err);

	// Cancel presses Esc in Claude, which declines the question the same way it does in the terminal.
	const cancelButton = () => {
		const b = el('button', 'btn ghost', 'Cancel');
		b.onclick = async () => {
			stopSpeaking(); // answered: what car mode was saying is moot
			b.disabled = true;
			err.textContent = '';
			try {
				await api('/api/key', { name: v.name, key: 'escape' });
				pollChat(v, true);
			} catch (x) {
				err.replaceChildren(x.message);
				b.disabled = false;
			}
		};
		return b;
	};

	const submit = async (btn) => {
		const answers = qs.map((q, i) => ({ choices: [...picks[i]].sort((a, b) => a - b), text: texts[i] }));
		stopSpeaking();
		btn.disabled = true;
		err.textContent = '';
		try {
			await api('/api/answer', { name: v.name, id: e.id, answers });
			if (v.chat.legacyAsk?.card === card) card.answered(qs.map((_, i) => answerLabel(i)).join(', '));
			btn.textContent = 'Sent';
			pollChat(v, true);
		} catch (x) {
			err.replaceChildren(x.message);
			if (/terminal/i.test(x.message)) {
				const t = el('button', 'btn', 'Open terminal');
				t.onclick = () => setMode(v, 'term');
				err.append(' ', t);
			}
			btn.disabled = false;
		}
	};

	// On a phone the tabs can be wider than the card: bring the open one to the middle.
	const centerTab = () => {
		const on = tabs.querySelector('.on');
		if (on) tabs.scrollLeft = on.offsetLeft - tabs.offsetLeft - (tabs.clientWidth - on.offsetWidth) / 2;
	};

	const show = (i) => {
		if (i !== active) carAskStep(v, qs, i); // moved on to another question: read it out in car mode
		active = draft.active = i;
		tabs.replaceChildren();
		qs.forEach((q, k) => {
			const t = el('button', `ask-tab${k === active ? ' on' : ''}`, `${answered(k) ? '☒' : '☐'} ${q.header || `Q${k + 1}`}`);
			t.type = 'button';
			t.onclick = () => show(k);
			tabs.append(t);
		});
		const st = el('button', `ask-tab${active === qs.length ? ' on' : ''}`, 'Review');
		st.type = 'button';
		st.onclick = () => show(qs.length);
		tabs.append(st);
		centerTab();

		panel.replaceChildren();
		if (active === qs.length) { // review tab
			qs.forEach((q, k) => {
				const row = el('div', 'ask-review');
				row.append(questionBody(q), el('div', answered(k) ? 'ask-pick' : 'ask-missing', answered(k) ? `→ ${answerLabel(k)}` : '→ not answered'));
				panel.append(row);
			});
			const b = el('button', 'btn', 'Submit');
			b.disabled = !qs.every((q, k) => answered(k));
			b.onclick = () => submit(b);
			const foot = el('div', 'ask-foot');
			if (!e.async) foot.append(cancelButton());
			foot.append(b);
			panel.append(foot);
			return;
		}
		const q = qs[i];
		if (q.header) panel.append(el('div', 'ask-head', q.header.toUpperCase()));
		panel.append(questionBody(q));
		const opts = el('div', 'ask-opts');
		const refresh = () => opts.querySelectorAll('.ask-opt').forEach((x, k) => x.classList.toggle('on', picks[i].has(k + 1)));
		q.options.forEach((o, j) => {
			const b = el('button', 'ask-opt', o.label);
			b.type = 'button';
			if (o.description && o.description !== o.label) b.append(el('small', null, o.description));
			b.onclick = () => {
				stopSpeaking();
				if (q.multiSelect) {
					picks[i].has(j + 1) ? picks[i].delete(j + 1) : picks[i].add(j + 1);
					refresh();
					if (tabbed) show(i);
				} else {
					picks[i].clear();
					picks[i].add(j + 1);
					texts[i] = '';
					if (tabbed) show(i + 1); // like Claude: a single pick moves on
					else { refresh(); other.value = ''; }
				}
			};
			opts.append(b);
		});
		panel.append(opts);
		const other = el('input', 'ask-other');
		other.placeholder = q.multiSelect ? 'add your own answer…' : 'or type your own answer…';
		other.value = texts[i];
		other.oninput = () => {
			texts[i] = other.value.trim();
			if (!q.multiSelect && texts[i]) { picks[i].clear(); refresh(); }
		};
		other.onkeydown = (ev) => { // Enter is the Next or Submit button, and goes on to the next answer
			if (ev.key !== 'Enter' || ev.isComposing || !answered(i)) return;
			ev.preventDefault();
			foot.lastChild.click();
			if (tabbed && !touch) (panel.querySelector('.ask-other') || panel.querySelector('.ask-foot').lastChild).focus(); // a phone's keyboard would cover the options
		};
		panel.append(other);
		refresh();
		const foot = el('div', 'ask-foot');
		if (!e.async) foot.append(cancelButton());
		if (tabbed) {
			const next = el('button', 'btn', 'Next');
			next.onclick = () => show(i + 1);
			foot.append(next);
		} else {
			const b = el('button', 'btn', 'Submit');
			b.onclick = () => {
				if (!answered(0)) { err.textContent = 'pick an option or type an answer'; return; }
				submit(b);
			};
			foot.append(b);
		}
		panel.append(foot);
	};

	card.answered = (text) => {
		card.classList.add('done');
		tabs.remove();
		err.remove();
		panel.replaceChildren();
		qs.forEach((q) => panel.append(questionBody(q)));
		panel.append(el('div', 'ask-answer', /^The user doesn't want to proceed/.test(text) ? 'Cancelled' : text));
	};
	show(draft.active);
	requestAnimationFrame(centerTab); // a half-answered card drawn again: it has no size until it's on the page
	card.questions = qs;
	v.chat.asks.set(e.id, card);
	return card;
}

// commands that destroy data or history, tagged red on a permission card
const DESTRUCTIVE_RE = /\brm\s+(-\w*[rf]|--recursive|--force)|\bgit\s+push\b.*\s(--force\S*|-f)\b|\bgit\s+reset\s+--hard|\bgit\s+clean\s+-\w*f|\bgit\s+branch\s+-D\b|\bdd\b.*\bof=|\bmkfs|\bwipefs\b|\bshred\b|\b(zfs|zpool)\s+destroy|\bDROP\s+(TABLE|DATABASE)\b|\bTRUNCATE\s+TABLE\b|>\s*\/dev\/(sd|nvme)/;

// The page is only told when the status words change, so it counts the seconds of "Thinking… (7s)" itself.
let activityTimer = 0;
const COMPACTING_RE = /^Compacting/; // its status line gets a spinner instead of the typing dots
function showActivity(txt, activity) {
	clearInterval(activityTimer);
	const put = (words, time) => txt.replaceChildren(words, el('i', null, `(${time})`));
	txt.textContent = activity || 'Working…';
	const m = /^(.* )\((?:(\d+)h\s*)?(?:(\d+)m\s*)?(?:(\d+)s)?\)$/.exec(activity || '');
	if (!m || !(m[2] || m[3] || m[4])) return;
	put(m[1], activity.slice(m[1].length + 1, -1));
	const start = Date.now() - ((+m[2] || 0) * 3600 + (+m[3] || 0) * 60 + (+m[4] || 0)) * 1000;
	activityTimer = setInterval(() => {
		if (!txt.isConnected) { clearInterval(activityTimer); return; }
		const t = Math.floor((Date.now() - start) / 1000), h = Math.floor(t / 3600), min = Math.floor(t % 3600 / 60), sec = t % 60;
		put(m[1], h ? `${h}h ${min}m` : min ? `${min}m ${sec}s` : `${sec}s`);
	}, 1000);
}

// The line under the chat: what Claude is doing right now (its live status line), a prompt the chat
// can't show, or the session ending.
function chatStatus(v, state, activity, prompt, login, error, notice) {
	const s = $('chat-status');
	if (s.hidden) { delete s.dataset.key; s.classList.remove('working'); } // hidden when you left the chat: draw it again, also if nothing changed since
	const openAsk = [...v.chat.asks.values()].some((a) => !a.classList.contains('done'));
	const key = JSON.stringify([state, activity || '', prompt || null, openAsk, login || null, error || null, notice || null]);
	if (s.dataset.key === key) return; // unchanged: keep the card (and any error on it) as is
	s.dataset.key = key;
	// still working, only the timer moved: change the text and keep the stop button under the finger
	const txt = s.querySelector('.status-text');
	const compacting = COMPACTING_RE.test(activity || '');
	const retrying = /^⚠️/.test(activity || '');
	if (state === 'working' && s.classList.contains('working') && txt) { s.classList.toggle('compacting', compacting); s.classList.toggle('retrying', retrying); showActivity(txt, activity); return; }
	s.className = 'chat-status';
	s.replaceChildren();
	if (login) {
		s.classList.add('has-prompt');
		s.append(loginCard(v, login));
	} else if (state === 'waiting' && prompt) {
		s.classList.add('has-prompt');
		const card = el('div', 'ask');
		if (prompt.title === 'Accessing workspace') card.classList.add('trust'); // starts on "No, exit": no number keys, so 1 can't quit Claude
		if (prompt.title) card.append(el('div', 'ask-head', prompt.title.toUpperCase()));
		const tool = prompt.tool; // the tool call it asks about, whole; the screen's copy is cut to the pane
		if (EDIT_TOOLS.has(tool?.name)) card.append(editBody(tool)); // a file edit: the change itself
		else if (tool?.code) {
			if (tool.lang === 'bash' && DESTRUCTIVE_RE.test(tool.code)) card.append(el('div', 'ask-danger', 'destructive'));
			else if (/^mcp__/.test(tool.name)) card.append(el('div', 'ask-tool', toolLabel(tool.name))); // its input alone doesn't say what it runs
			if (tool.code !== '{}' && tool.name !== 'ExitPlanMode') card.append(codeBlock(tool.code, tool.lang, 'ask-body')); // a plan already shows above the card
		} else if (prompt.body) card.append(el('pre', 'ask-body', prompt.body));
		card.append(askText(prompt.question));
		const why = el('div', 'ask-explain');
		why.hidden = true;
		card.append(why);
		const opts = el('div', 'ask-opts');
		const err = el('div', 'ask-err');
		prompt.options.forEach((o) => {
			const b = el('button', 'ask-opt', o.label);
			b.type = 'button';
			b.onclick = async () => {
				stopSpeaking();
				opts.querySelectorAll('button').forEach((x) => { x.disabled = true; });
				err.replaceChildren();
				try {
					await api('/api/prompt', { name: v.name, question: prompt.question, key: prompt.key, n: o.n });
					pollChat(v, true);
				} catch (x) {
					err.replaceChildren(x.message);
					opts.querySelectorAll('button').forEach((x2) => { x2.disabled = false; });
				}
			};
			opts.append(b);
		});
		const term = el('button', 'btn', 'Open terminal');
		term.onclick = () => setMode(v, 'term');
		const foot = el('div', 'ask-foot');
		if (tool && !isQwen(v.name) && !isCodex(v.name)) { // Claude Haiku explains the call in a sentence or two
			const ex = el('button', 'btn ghost', 'What does this do?');
			ex.onclick = async () => {
				ex.disabled = true;
				why.hidden = false;
				why.classList.remove('err');
				why.textContent = 'Asking Haiku…';
				try {
					why.textContent = (await api('/api/explain', { name: v.name, id: tool.id })).text;
					ex.remove();
				} catch (x) {
					why.classList.add('err');
					why.textContent = x.message;
					ex.disabled = false;
				}
			};
			foot.append(ex);
		}
		foot.append(term);
		card.append(opts, err, foot);
		s.append(card);
	} else if (state === 'working') {
		s.classList.add('working');
		s.classList.toggle('compacting', compacting);
		s.classList.toggle('retrying', retrying);
		const stop = el('button', 'status-stop');
		stop.type = 'button';
		stop.title = `Stop ${agentName(v.name)}${hotkeys.KEY_STOP ? ` (${hotkeys.KEY_STOP})` : ''}`;
		stop.setAttribute('aria-label', `Stop ${agentName(v.name)}`);
		stop.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg>';
		stop.onclick = () => stopSpeaking() || api('/api/key', { name: v.name, key: 'escape' }).catch((e) => toast(e.message));
		const t = el('span', 'status-text');
		showActivity(t, activity);
		s.append(t, stop);
	} else if (notice || (state === 'waiting' && !openAsk)) {
		s.classList.add('waiting');
		const b = el('button', 'btn', 'Open terminal');
		b.onclick = () => setMode(v, 'term');
		s.append(el('span', null, notice || `${agentName(v.name)} is waiting on a prompt the chat view cannot show.`), b);
	} else if (state === 'ended') {
		s.textContent = 'session ended';
	} else if (error) { // Qwen Code's transcript doesn't say that a request failed
		s.classList.add('failed');
		s.textContent = `⚠️ ${error}`;
	} else {
		s.hidden = true;
		return;
	}
	s.hidden = false;
}

// Claude Code's login expired: start its /login, then open the sign-in link it gives and paste the
// code back. Its "Select login method" menu in between shows as an ordinary prompt card.
function loginCard(v, login) {
	const card = el('div', 'ask');
	card.append(el('div', 'ask-head', 'SIGN IN TO CLAUDE'));
	const err = el('div', 'ask-err', login.error || '');
	const foot = el('div', 'ask-foot');
	const term = el('button', 'btn ghost', 'Open terminal');
	term.onclick = () => setMode(v, 'term');
	if (!login.url) {
		card.append(el('div', 'ask-text', "Claude Code's login expired. Sign in again to keep going; it covers every session."));
		const go = el('button', 'btn', 'Sign in');
		go.onclick = async () => {
			go.disabled = true;
			err.replaceChildren();
			try {
				await api('/api/claude-login', { name: v.name });
				pollChat(v, true);
			} catch (x) {
				err.replaceChildren(x.message);
				go.disabled = false;
			}
		};
		foot.append(term, go);
		card.append(err, foot);
		return card;
	}
	card.append(el('div', 'ask-text', 'Open the sign-in page, approve it, then paste the code it shows you here.'));
	const open = el('a', 'btn login-open', 'Open sign-in page');
	open.href = login.url;
	open.target = '_blank';
	open.rel = 'noopener noreferrer';
	const code = el('input', 'ask-other');
	code.placeholder = 'Paste the code';
	code.autocomplete = 'off';
	code.autocapitalize = 'off';
	code.spellcheck = false;
	const send = el('button', 'btn', 'Sign in');
	send.onclick = async () => {
		if (!code.value.trim()) { code.focus(); return; }
		send.disabled = code.disabled = true;
		err.replaceChildren();
		try {
			await api('/api/claude-login-code', { name: v.name, code: code.value.trim() });
			toast(loginExpires > Date.now() ? 'Signed in.' : 'Signed in. Send your last message again.'); // renewed early, or after it had expired
			refresh();
			pollChat(v, true);
		} catch (x) {
			toast(x.message, 8000); // a refused code goes back to the login menu, and this card with it
			send.disabled = code.disabled = false;
			pollChat(v, true);
		}
	};
	code.onkeydown = (e) => { if (e.key === 'Enter') send.click(); };
	foot.append(term, send);
	card.append(open, code, err, foot);
	return card;
}

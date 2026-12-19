// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/files.js
// The file browser of a session, in place of the chat: folders, files with highlighting, what changed
// in them since the last commit, images, and the repo's commits. Where you are is in the address
// (#/s/<name>/files/<path>, ?log for the commits, ?c=<hash> for one), so the browser's back button
// works. It only reads.

'use strict';

const CHANGE_WORDS = { M: 'Modified', A: 'New', D: 'Deleted', R: 'Renamed', U: 'Conflict' };
const HIGHLIGHT_MAX = 400000; // characters: colouring more makes a phone stutter
const files = { load: 0, shown: '', changes: [], timer: 0, changedAt: 0 };

// query is true for a file's changes, or like "log" or "c=<hash>".
const filesHash = (name, path, query) => `#/s/${name}/files${path === undefined ? '' : `/${path.split('/').map(encodeURIComponent).join('/')}`}${query ? `?${query === true ? 'diff' : query}` : ''}`;

// Where the address points: null outside the file browser, else a path (undefined for where the
// session runs), whether it's a file's changes, the commit list, or a commit.
function filesPlace() {
	const m = location.hash.match(/^#\/s\/[a-z0-9_-]+\/files(?:\/([^?]*))?(?:\?(diff|log|c=([0-9a-f]{7,64})))?$/);
	if (!m) return null;
	let path = m[1];
	try { path = path === undefined ? undefined : path.split('/').map(decodeURIComponent).join('/'); } catch { path = undefined; }
	return { path, diff: m[2] === 'diff', log: m[2] === 'log', commit: m[3] };
}

const filesQuery = (extra) => new URLSearchParams({ name: view.name, ...extra });
const hiddenOn = () => localStorage.getItem('tether.files.hide') !== '1'; // dotfiles and what git ignores
const fmtSize = (n) => n < 1000 ? `${n} B` : n < 1e6 ? `${(n / 1e3).toFixed(n < 1e4 ? 1 : 0)} KB` : `${(n / 1e6).toFixed(n < 1e7 ? 1 : 0)} MB`;

const iconURLs = new Map();
function fileIcon(name, dir) {
	if (typeof FILE_ICONS === 'undefined') return el('span', 'file-icon');
	const low = name.toLowerCase();
	let key = dir ? FILE_ICON_FOLDERS[low] || 'folder' : FILE_ICON_NAMES[low];
	for (let i = low.indexOf('.'); !key && i >= 0; i = low.indexOf('.', i + 1)) key = FILE_ICON_EXT[low.slice(i + 1)]; // "d.ts" before "ts"
	key ||= low.startsWith('.env') ? 'tune' : 'file';
	if (!iconURLs.has(key)) iconURLs.set(key, `data:image/svg+xml,${encodeURIComponent(FILE_ICONS[key] || FILE_ICONS.file)}`);
	const img = el('img', 'file-icon');
	img.src = iconURLs.get(key);
	img.alt = '';
	return img;
}

function changeBadge(c) {
	const b = el('span', `file-git ${c.kind}`, c.kind);
	b.title = CHANGE_WORDS[c.kind];
	return b;
}

// One line of a list. dim is said after the name, like the folder a found file is in.
function fileRow(name, href, { dir, dim, hidden, badges = [], meta = '' } = {}) {
	const row = el(href ? 'a' : 'span', `file-row${hidden ? ' dimmed' : ''}`);
	if (href) row.href = href;
	const label = el('span', 'file-name', name);
	if (dim) label.append(el('small', null, dim));
	row.append(fileIcon(name, dir), label, ...badges, el('span', 'file-meta', meta));
	return row;
}

const fileName = (path) => path.slice(path.lastIndexOf('/') + 1);
const folderOf = (path) => path.slice(0, Math.max(0, path.lastIndexOf('/')));

function drawPath(root, path) {
	const nav = $('files-path');
	const parts = path ? path.split('/') : [];
	nav.replaceChildren();
	[root, ...parts].forEach((name, i) => {
		if (i) nav.append(el('span', 'files-sep', '/'));
		const a = el('a', i === parts.length ? 'on' : null, name);
		a.href = filesHash(view.name, parts.slice(0, i).join('/'));
		nav.append(a);
	});
	nav.scrollLeft = nav.scrollWidth; // where you are is at the end
}

const FILE_ACTS = {
	eye: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z"/><circle cx="12" cy="12" r="2.8"/></svg>',
	eyeOff: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z"/><circle cx="12" cy="12" r="2.8"/><path d="M4 4l16 16"/></svg>',
	copy: '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="8" y="8" width="12" height="12" rx="2.5"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/></svg>',
	download: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 4v11M7 10.5l5 5 5-5M5 20h14"/></svg>',
};

function actButton(icon, title) {
	const b = el(icon === 'download' ? 'a' : 'button', 'files-act');
	b.innerHTML = FILE_ACTS[icon];
	b.title = title;
	b.setAttribute('aria-label', title);
	return b;
}

function drawActs(abs, path) {
	const acts = $('files-acts');
	acts.replaceChildren();
	if (!abs) return;
	const copy = actButton('copy', 'Copy path');
	copy.type = 'button';
	copy.onclick = () => copyText(abs).then(() => toast('Path copied', 1500), () => toast('copy failed'));
	acts.append(copy);
	if (path === undefined) return; // a folder, or a deleted file
	const down = actButton('download', 'Download');
	down.href = `/api/file/raw?${filesQuery({ path, dl: '1' })}`;
	down.download = fileName(path);
	acts.prepend(down);
}

// Two ways to look at one file, like its changes and the whole of it.
function fileTabs(tabs) {
	const box = el('div', 'files-tabs');
	for (const [label, on, pick] of tabs) {
		const b = el('button', on ? 'on' : null, label);
		b.type = 'button';
		b.onclick = pick;
		box.append(b);
	}
	return box;
}

function codeView(text, lang) {
	const box = el('div', 'file-code'), lines = text.split('\n');
	if (lines.length > 1 && lines[lines.length - 1] === '') lines.pop(); // the file's last line break
	const code = el('code', 'hljs');
	if (lang && hljs.getLanguage(lang) && text.length < HIGHLIGHT_MAX) code.innerHTML = hljs.highlight(text, { language: lang, ignoreIllegals: true }).value;
	else code.textContent = text;
	const pre = el('pre');
	pre.append(code);
	const nums = el('pre', 'file-nums', lines.map((_, i) => i + 1).join('\n'));
	nums.setAttribute('aria-hidden', 'true');
	box.append(nums, pre);
	return box;
}

// A README's own links and pictures are beside it in the repo.
function markdownView(text, path) {
	const box = el('div', 'msg-body file-md');
	renderMarkdown(box, text);
	const at = (to) => {
		const out = to.startsWith('/') ? [] : folderOf(path).split('/').filter(Boolean);
		for (const p of to.split(/[?#]/)[0].split('/')) {
			if (p === '..') out.pop();
			else if (p && p !== '.') { try { out.push(decodeURIComponent(p)); } catch { out.push(p); } }
		}
		return out.join('/');
	};
	const local = (to) => to && !/^([a-z][a-z0-9+.-]*:|\/\/|#)/i.test(to);
	for (const img of box.querySelectorAll('img')) {
		const to = img.getAttribute('src');
		if (local(to)) img.src = `/api/file/raw?${filesQuery({ path: at(to) })}`;
	}
	for (const a of box.querySelectorAll('a[href]')) {
		const to = a.getAttribute('href');
		if (to.startsWith('#')) a.removeAttribute('href'); // the address is the app's
		else if (local(to)) { a.href = filesHash(view.name, at(to)); a.removeAttribute('target'); }
	}
	return box;
}

function imageView(path, mod) {
	const box = el('div', 'file-image'), img = el('img');
	img.src = `/api/file/raw?${filesQuery({ path, v: mod })}`; // v: a changed picture is a new address
	img.alt = fileName(path);
	img.onclick = () => box.classList.toggle('full'); // its own size, to look around in
	box.append(img);
	return box;
}

const fileNote = (text) => el('p', 'files-note', text);

// Fetches what the address points at and draws it. quiet is a refresh while Claude works: it only
// redraws when something changed, and stays where you scrolled to.
async function openFiles(quiet) {
	const v = view, place = filesPlace(), load = ++files.load;
	if (!v || !place) return;
	const here = () => load === files.load && view === v && v.mode === 'files';
	const body = $('files-body');
	if (!quiet) { files.shown = ''; body.classList.add('loading'); }
	if (place.log || place.commit) { openHistory(place, here, quiet); return; }
	const at = place.path === undefined ? {} : { path: place.path };
	let page;
	try {
		const [got, changes] = await Promise.all([
			api(`/api/files?${filesQuery({ ...at, ...(hiddenOn() ? { all: '1' } : {}) })}`).catch((e) => ({ gone: e.message })),
			api(`/api/files/changes?${filesQuery()}`),
			script('/vendor/file-icons.js').catch(() => {}), // without them it still works
		]);
		if (!here()) return;
		page = got;
		files.changes = changes.changes;
		page.change = files.changes.find((c) => c.path === place.path);
		if (page.gone && !page.change) throw new Error(page.gone);
		const readme = page.entries?.find((e) => !e.dir && !e.outside && /^readme(\.(md|markdown|txt))?$/i.test(e.name));
		if (readme) {
			const path = (page.path ? `${page.path}/` : '') + readme.name;
			page.readme = { name: readme.name, path, ...await api(`/api/file?${filesQuery({ path })}`).catch(() => ({})) };
		}
		if (!page.entries) {
			const diff = (place.diff || page.gone) && await api(`/api/file/diff?${filesQuery(at)}`);
			if (!here()) return;
			page.diff = diff && (diff.hunks?.length || page.gone) ? diff : null; // no changes left, like after a commit: the file itself
			page.file = page.diff ? null : await api(`/api/file?${filesQuery(at)}`);
		}
		if (!here()) return;
	} catch (e) {
		if (here() && !quiet) filesFailed(e, place.path || '');
		return;
	}
	body.classList.remove('loading');
	const key = JSON.stringify([page, files.changes]);
	if (key === files.shown) return;
	if (quiet && $('files-find').value.trim()) return; // looking for a file: the results stay
	files.shown = key;
	const top = body.scrollTop;
	if (page.entries) drawFolder(page);
	else drawFile(page, place.path);
	body.scrollTop = quiet ? top : 0;
}

function filesFailed(e, path) {
	$('files-body').classList.remove('loading');
	$('files-tools').hidden = true;
	$('files-acts').replaceChildren();
	drawPath('files', path);
	$('files-body').replaceChildren(fileNote(`${e.message[0].toUpperCase()}${e.message.slice(1)}.`));
}

// The commits: the latest ones, one commit's message and files, or what it changed in one file.
async function openHistory(place, here, quiet) {
	const body = $('files-body');
	let page;
	try {
		page = place.log ? await api(`/api/files/log?${filesQuery()}`)
			: place.path === undefined ? await api(`/api/files/commit?${filesQuery({ c: place.commit })}`)
			: await api(`/api/file/diff?${filesQuery({ path: place.path, c: place.commit })}`);
	} catch (e) {
		if (here() && !quiet) filesFailed(e, place.path || '');
		return;
	}
	if (!here()) return;
	body.classList.remove('loading');
	const key = JSON.stringify(page);
	if (key === files.shown) return;
	files.shown = key;
	const top = body.scrollTop;
	$('files-tools').hidden = true;
	if (place.log) drawLog(page);
	else if (place.path === undefined) drawCommit(page.commit, page.root);
	else drawCommitFile(page, place);
	body.scrollTop = quiet ? top : 0;
}

// +added −removed in color, and a bar of five blocks like GitHub's.
function lineStats(c) {
	const box = el('span', 'commit-stat'), total = c.add + c.del || 0, adds = total && Math.round(5 * c.add / total);
	if (c.add) box.append(el('span', 'add', `+${c.add}`));
	if (c.del) box.append(el('span', 'del', `−${c.del}`));
	if (!total) return box;
	const bar = el('span', 'stat-bar');
	for (let i = 0; i < 5; i++) bar.append(el('i', i < adds ? 'add' : 'del'));
	box.append(bar);
	return box;
}

const dayName = (d) => {
	const days = Math.round((new Date().setHours(0, 0, 0, 0) - new Date(d).setHours(0, 0, 0, 0)) / 864e5);
	return days === 0 ? 'Today' : days === 1 ? 'Yesterday' : d.toLocaleDateString(undefined, { weekday: 'long', month: 'short', day: 'numeric', ...(days > 300 ? { year: 'numeric' } : {}) });
};

function hashPill(hash) {
	const b = el('button', 'commit-hash', hash.slice(0, 7));
	b.type = 'button';
	b.title = 'Copy the full hash';
	b.onclick = (e) => { e.preventDefault(); copyText(hash).then(() => toast('Hash copied', 1500), () => toast('copy failed')); };
	return b;
}

// The path bar in the commits: the repo, Commits, then the commit and the file when there's one.
function historyPath(root, hash, path) {
	drawPath(root, '');
	const nav = $('files-path'), crumbs = [['Commits', filesHash(view.name, undefined, 'log')]];
	if (hash) crumbs.push([hash.slice(0, 7), filesHash(view.name, undefined, `c=${hash}`)]);
	if (path) crumbs.push([fileName(path), '']);
	nav.querySelector('a.on')?.classList.remove('on');
	crumbs.forEach(([label, href], i) => {
		const a = el('a', i === crumbs.length - 1 ? 'on' : null, label);
		if (href) a.href = href;
		nav.append(el('span', 'files-sep', '/'), a);
	});
	nav.scrollLeft = nav.scrollWidth;
}

// The commits as a timeline, a group for each day.
function drawLog(page) {
	historyPath(page.root);
	drawActs('');
	const body = $('files-body');
	body.replaceChildren();
	let day = '', list;
	for (const c of page.commits) {
		const when = new Date(c.when * 1000);
		if (dayName(when) !== day) {
			day = dayName(when);
			list = el('div', 'commit-list');
			body.append(el('div', 'commit-day', day), list);
		}
		const row = el('a', 'commit-row'), main = el('span', 'commit-main'), sub = el('span', 'commit-sub');
		row.href = filesHash(view.name, undefined, `c=${c.hash}`);
		sub.append(hashPill(c.hash), el('span', null, `${c.author} · ${ago(c.when * 1000)} ago · ${c.files} file${c.files === 1 ? '' : 's'}`));
		main.append(el('span', 'commit-subject', c.subject), sub);
		row.title = when.toLocaleString();
		row.append(el('span', 'commit-dot'), main, lineStats(c));
		list.append(row);
	}
	if (!page.commits.length) body.append(fileNote('There are no commits yet.'));
	if (page.commits.length === page.max) body.append(fileNote(`Only the latest ${page.max} are shown.`));
}

// One commit like GitHub shows it: the message, then every file's changes, each one foldable.
function drawCommit(c, root) {
	historyPath(root, c.hash);
	drawActs('');
	const body = $('files-body'), head = el('div', 'commit-head'), meta = el('div', 'commit-meta');
	head.append(el('div', 'commit-title', c.subject));
	if (c.body) head.append(el('div', 'commit-body', c.body));
	const who = el('span', null, `${c.author} · ${ago(c.when * 1000)} ago · ${c.files} file${c.files === 1 ? '' : 's'} changed`);
	who.title = new Date(c.when * 1000).toLocaleString();
	meta.append(who, lineStats(c));
	head.append(meta);
	body.replaceChildren(head);
	for (const ch of c.changes) {
		const box = el('details', 'commit-file'), top = el('summary', 'commit-file-head'), name = el('span', 'commit-file-name');
		box.open = ch.kind !== 'D' && (ch.hunks?.reduce((n, h) => n + h.lines.length, 0) ?? 0) < 400; // deleted or long ones start folded
		if (folderOf(ch.path)) name.append(el('small', null, `${folderOf(ch.path)}/`));
		name.append(fileName(ch.path));
		if (ch.old) name.append(el('small', null, ` ← ${ch.old}`));
		top.append(fileIcon(fileName(ch.path)), name, changeBadge(ch), lineStats(ch));
		box.append(top);
		if (ch.big) {
			const a = el('a', 'files-hidden', 'This commit is long: open this file on its own');
			a.href = filesHash(view.name, ch.path, `c=${c.hash}`);
			box.append(a);
		} else if (ch.hunks?.length) box.append(diffView(null, ch.hunks, ch.lang, true, { name: view.name, path: ch.path }));
		else box.append(fileNote(ch.kind === 'R' ? 'Renamed, with no changes.' : 'This change can\'t be shown as text.'));
		if (ch.cut) box.append(fileNote('The rest of this diff is too long to show.'));
		body.append(box);
	}
	if (!c.changes.length) body.append(fileNote('This commit changed no files.'));
}

function drawCommitFile(diff, place) {
	historyPath(diff.root || 'files', place.commit, place.path);
	drawActs(diff.abs);
	const body = $('files-body');
	body.replaceChildren(diff.hunks?.length ? diffView(null, diff.hunks, diff.lang, true, { name: view.name, path: place.path }) : fileNote('This change can\'t be shown as text.'));
	if (diff.cut) body.append(fileNote('The rest of this diff is too long to show.'));
}

function drawFolder(page) {
	const name = view.name;
	$('files-tools').hidden = false;
	$('files-log').hidden = !page.repo;
	$('files-find').value = '';
	drawPath(page.root, page.path);
	drawActs(page.path === page.start ? '' : page.abs); // where the session runs needs no copying
	const body = $('files-body');
	body.replaceChildren();
	const list = el('div', 'files-list');
	const inside = page.path ? `${page.path}/` : '';
	if (page.path) list.append(fileRow('..', filesHash(name, folderOf(page.path)), { dir: true }));
	for (const e of page.entries) {
		const path = inside + e.name, when = ago(Date.parse(e.mod)), badges = [];
		if (e.outside) { list.append(fileRow(e.name, '', { hidden: true, dim: 'link that leads outside' })); continue; }
		if (e.dir) {
			const n = files.changes.filter((c) => c.path.startsWith(`${path}/`)).length;
			if (n) {
				const b = el('span', 'file-git dir', String(n));
				b.title = `${n} changed inside`;
				badges.push(b);
			}
		} else {
			const c = files.changes.find((x) => x.path === path);
			if (c) badges.push(changeBadge(c));
		}
		list.append(fileRow(e.name, filesHash(name, path), { dir: e.dir, hidden: e.hidden, badges, meta: e.dir ? when : `${fmtSize(e.size || 0)} · ${when}` }));
	}
	body.append(list);
	if (page.more) body.append(fileNote(`${page.more} more aren't shown.`));
	if (!page.entries.length && !page.hidden) body.append(fileNote('This folder is empty.'));
	if (page.hidden) {
		const b = el('button', 'files-hidden', `Show ${page.hidden} hidden`);
		b.type = 'button';
		b.onclick = () => $('files-all').click();
		body.append(b);
	}
	if (page.readme?.text && page.readme.kind === 'text') { // shown under the files, like on GitHub
		const { name: title, path, text, lang } = page.readme;
		const head = fileRow(title, filesHash(name, path));
		head.classList.add('files-readme');
		body.append(head, lang === 'markdown' ? markdownView(text, path) : codeView(text, lang));
	}
}

function drawFile(page, path) {
	const { file, diff, change } = page, name = view.name;
	$('files-tools').hidden = true;
	drawPath(page.root || 'files', path);
	drawActs((file || diff).abs, page.gone ? undefined : path);
	const body = $('files-body'), info = el('div', 'files-info');
	body.replaceChildren(info);
	if (change) info.append(changeBadge(change));
	if (change && change.kind !== 'D') {
		info.append(fileTabs([['Changes', !!diff, () => { location.hash = filesHash(name, path, true); }], ['Whole file', !diff, () => { location.hash = filesHash(name, path); }]]));
	}
	if (diff) {
		info.append(el('span', 'file-meta', [change?.add && `+${change.add}`, change?.del && `−${change.del}`].filter(Boolean).join(' ')));
		if (diff.hunks?.length) body.append(diffView(null, diff.hunks, diff.lang, true, { name, path }));
		else body.append(fileNote('This change can\'t be shown as text.'));
		if (diff.cut) body.append(fileNote('The rest of this diff is too long to show.'));
		return;
	}
	const meta = el('span', 'file-meta', `${fmtSize(file.size)} · ${ago(Date.parse(file.mod))}`);
	info.append(meta);
	if (file.kind === 'binary') { body.append(fileNote('This type of file can\'t be shown. You can download it.')); return; }
	if (file.kind === 'text' && !file.text) { body.append(fileNote('This file is empty.')); return; }
	const content = el('div');
	body.append(content);
	const both = file.text && (file.lang === 'markdown' || file.kind === 'image'); // drawn, or its source
	let tabs = null;
	const show = (raw) => {
		content.replaceChildren(raw || !(both || file.kind === 'image') ? codeView(file.text, file.lang) : file.kind === 'image' ? imageView(path, file.mod) : markdownView(file.text, path));
		if (!both) return;
		tabs?.remove();
		tabs = fileTabs([['Preview', !raw, () => show(false)], ['Source', raw, () => show(true)]]);
		meta.before(tabs);
	};
	show(false);
	if (file.cut) body.append(fileNote(`Only the first ${fmtSize(1 << 20)} is shown. Download it for the rest.`));
}

// Finding a file by name, across the whole folder
let findTimer = 0;
async function findFile() {
	const q = $('files-find').value.trim(), v = view;
	if (!q) { openFiles(); return; }
	const load = ++files.load;
	let found;
	try { found = (await api(`/api/files/find?${filesQuery({ q, ...(hiddenOn() ? { all: '1' } : {}) })}`)).files; } catch (e) { toast(e.message); return; }
	if (load !== files.load || view !== v || v.mode !== 'files') return;
	const list = el('div', 'files-list');
	for (const path of found) {
		const c = files.changes.find((x) => x.path === path);
		list.append(fileRow(fileName(path), filesHash(v.name, path), { dim: folderOf(path), badges: c ? [changeBadge(c)] : [] }));
	}
	$('files-body').replaceChildren(found.length ? list : fileNote('No file has that in its name.'));
	$('files-body').scrollTop = 0;
}
$('files-find').oninput = () => { clearTimeout(findTimer); findTimer = setTimeout(findFile, 180); };
$('files-find').onkeydown = (e) => {
	if (e.key === 'Escape' && e.target.value) { e.target.value = ''; findFile(); }
	if (e.key === 'Enter') $('files-body').querySelector('a.file-row')?.click();
};
function drawHiddenButton() {
	const b = $('files-all'), on = hiddenOn();
	b.innerHTML = on ? FILE_ACTS.eye : FILE_ACTS.eyeOff;
	b.title = on ? 'Hide hidden files' : 'Show hidden files';
	b.setAttribute('aria-label', b.title);
}
$('files-log').innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3.5 12a8.5 8.5 0 1 0 2.5-6M3.5 4v4.5H8"/><path d="M12 7.5V12l3 2"/></svg>';
$('files-log').onclick = () => { location.hash = filesHash(view.name, undefined, 'log'); };
$('files-all').onclick = () => {
	if (hiddenOn()) localStorage.setItem('tether.files.hide', '1');
	else localStorage.removeItem('tether.files.hide');
	drawHiddenButton();
	findFile();
};
drawHiddenButton();

// Claude did something: show it, at most every 2 seconds.
function filesNudge() {
	if (files.timer) return;
	files.timer = setTimeout(() => {
		files.timer = 0;
		files.changedAt = Date.now();
		if (view?.mode === 'files' && !document.hidden) openFiles(true);
	}, Math.max(0, 2000 - (Date.now() - files.changedAt)));
}

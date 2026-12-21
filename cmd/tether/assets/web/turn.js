// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/turn.js
// After a turn, a card in the chat lists the files it changed, each opening its diff. Uses turn-core.js
// and filesHash from files.js.

'use strict';

const turnCards = new Set(); // cards being fetched, so a poll doesn't start a second one

// Puts the card after the chat's last element, once per turn; it's drawn again when the turn went on and changed more files. Not for a turn still working (chat.js asks only when it's over).
async function showTurnEdits(name, events) {
	const key = turnKey(events), files = turnEdits(events), log = $('chat-log');
	if (!key || !files.length || !log) return;
	const id = `${name}\0${key}`, list = files.join('\n');
	const drawn = () => [...log.querySelectorAll('.turn-edits')].find((d) => d.dataset.turn === key);
	if (turnCards.has(id) || drawn()?.dataset.files === list) return;
	turnCards.add(id);
	const anchor = log.lastElementChild;
	let changes = null; // not a repo, or no answer: the files without counts
	try { changes = (await api(`/api/files/changes?${new URLSearchParams({ name })}`)).changes || null; } catch { /* listed without counts */ }
	turnCards.delete(id);
	if (!log.isConnected || view?.name !== name) return;
	const old = drawn(), card = turnCard(name, key, editRows(files, changes));
	card.dataset.files = list;
	card.open = !!old?.open;
	const box = $('chat'), follow = view.chat?.stuck !== false;
	if (anchor?.isConnected && anchor.parentNode === log) anchor.after(card); else log.append(card);
	old?.remove();
	if (follow && box) box.scrollTop = box.scrollHeight; // pinned to the bottom stays there
}

function turnCard(name, key, rows) {
	const card = el('details', 'turn-edits');
	card.dataset.turn = key;
	const sum = el('summary', 'turn-edits-title'), add = rows.reduce((n, r) => n + r.add, 0), del = rows.reduce((n, r) => n + r.del, 0);
	sum.append(el('span', 'turn-edits-name', `Changed ${rows.length} ${rows.length === 1 ? 'file' : 'files'}`));
	if (add || del) sum.append(el('span', 'turn-edits-add', `+${add}`), el('span', 'turn-edits-del', `−${del}`));
	card.append(sum);
	const { shown, more } = visibleRows(rows);
	for (const r of shown) {
		const a = el('a', 'turn-edits-row');
		a.href = filesHash(name, r.path, true);
		if (r.kind) a.setAttribute('aria-label', `${r.path}, ${r.kind}`);
		else if (r.known) a.setAttribute('aria-label', `${r.path}, +${r.add} \u2212${r.del}, ${r.add} added, ${r.del} removed`); // starts with what's shown
		const nm = el('span', 'turn-edits-name', r.path);
		a.append(nm);
		if (r.kind) a.append(el('span', r.kind === 'new' ? 'turn-edits-add' : 'turn-edits-del', r.kind));
		else if (r.known) a.append(el('span', 'turn-edits-add', `+${r.add}`), el('span', 'turn-edits-del', `−${r.del}`));
		card.append(a);
	}
	if (more) card.append(el('div', 'turn-edits-more', `and ${more} more`));
	return card;
}

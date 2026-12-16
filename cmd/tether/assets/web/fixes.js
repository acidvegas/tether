// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/fixes.js
// The buttons under an error that stopped Claude, and the list of commands running in the background.

'use strict';

// Sends a message as if it was typed, leaving what's in the message box alone, pictures included.
function resend(text) {
	const box = $('compose-input'), draft = box.value, imgs = attached.get(view.name);
	attached.delete(view.name);
	box.value = text;
	$('compose').requestSubmit();
	box.value = draft;
	if (imgs) attached.set(view.name, imgs);
	renderAttached();
	growCompose();
	saveDraft();
}

// What helps depends on the error; the server says which (errorFix in chat.go).
function errorButtons(v, fix) {
	const box = el('div', 'fixes');
	const add = (label, act) => {
		const b = el('button', null, label);
		b.type = 'button';
		b.onclick = act;
		box.append(b);
		return b;
	};
	const sent = v.chat.lastSent;
	const edit = () => {
		const input = $('compose-input');
		if (input.value.trim()) { toast('Your message box already has text'); return; }
		input.value = sent.text;
		growCompose();
		saveDraft();
		input.focus();
		if (sent.img) toast('Attach the picture again before you send it');
	};
	const draw = () => {
		box.replaceChildren();
		if (fix === 'continue') add('Continue', () => resend('continue'));
		if (fix === 'compact') add('Compact', () => resend('/compact'));
		if (fix === 'retry' && sent?.text && !sent.img) add('Try again', () => resend(sent.text));
		if (sent?.text) add('Edit message', edit);
		if (fix !== 'continue' && fix !== 'compact') add('Switch model', models);
	};
	const models = async () => {
		box.querySelectorAll('button').forEach((b) => { b.disabled = true; });
		box.lastChild.textContent = 'Reading models…';
		let list;
		try { ({ models: list } = await api(`/api/models?${new URLSearchParams({ name: v.name })}`)); } catch (x) { toast(x.message, 6000); draw(); return; }
		box.replaceChildren(el('p', null, 'For this session only. Claude reads the whole chat again on its next reply.'));
		for (const m of list) {
			const b = add(m.label, async () => {
				box.querySelectorAll('button').forEach((x) => { x.disabled = true; });
				try {
					await api('/api/model', { name: v.name, label: m.label });
					chipChat(v.name).want = ''; // your pick for this session: the model chip's last switch no longer says what should answer (model.js)
					toast(`This session uses ${m.about.split(' · ')[0]} now`);
					fix = 'retry'; // another model may take the same message
				} catch (x) { toast(x.message, 6000); }
				draw();
			});
			b.title = m.about;
			b.append(el('small', null, m.about.split(' · ')[0]));
		}
		add('Cancel', draw);
	};
	draw();
	return box;
}

// ---------- commands in the background ----------

const shells = { timer: 0, rows: new Map() };

async function openShells() {
	if (!view) return;
	$('shells').replaceChildren();
	shells.rows.clear();
	$('shells-dialog').showModal();
	drawShells();
}

async function drawShells() {
	clearTimeout(shells.timer);
	const v = view, box = $('shells');
	if (!v || !$('shells-dialog').open) return;
	let data;
	try { data = await api(`/api/shells?${new URLSearchParams({ name: v.name })}`); } catch { data = null; } // the next one may work
	if (view !== v || !$('shells-dialog').open) return;
	if (data) {
		for (const [id, row] of shells.rows) if (!data.shells.some((s) => s.id === id)) { row.el.remove(); shells.rows.delete(id); }
		for (const s of data.shells) {
			const row = shells.rows.get(s.id) || shellRow(v, s);
			setText(row.since, `running ${ago(Date.parse(s.since))}`);
			if (row.out.textContent !== s.tail) {
				const end = row.out.scrollHeight - row.out.scrollTop - row.out.clientHeight < 20; // stays at the end unless you scrolled up
				row.out.textContent = s.tail;
				if (end) row.out.scrollTop = row.out.scrollHeight;
			}
		}
		box.querySelector('.dialog-sub')?.remove();
		const others = !data.shells.length && data.background; // agents and monitors
		if (!data.shells.length) box.append(el('p', 'dialog-sub', others ? `${others[0].toUpperCase()}${others.slice(1)} running, but no command. Type /tasks in the terminal to see it.` : 'Nothing is running anymore.'));
	}
	shells.timer = setTimeout(drawShells, 2000);
}

function shellRow(v, s) {
	const row = { el: el('div', 'shell'), since: el('small'), out: el('pre', 'shell-out') };
	const head = el('div', 'shell-head'), name = el('span', 'shell-name', s.about || s.command.split('\n')[0]);
	const stop = el('button', 'btn ghost', 'Stop');
	stop.type = 'button';
	stop.onclick = async () => {
		stop.disabled = true;
		stop.textContent = 'Stopping…';
		try { await api('/api/shells/stop', { name: v.name, id: s.id }); } catch (x) {
			toast(x.message, 6000);
			stop.disabled = false;
			stop.textContent = 'Stop';
		}
		drawShells();
	};
	name.append(row.since);
	head.append(name, stop);
	row.el.append(head, ...(s.about ? [el('div', 'shell-cmd', s.command)] : []), row.out);
	$('shells').append(row.el);
	shells.rows.set(s.id, row);
	return row;
}

$('shells-close').onclick = () => $('shells-dialog').close();
$('view-shells').onclick = openShells;
$('view-state').onclick = () => { if ($('view-state').classList.contains('background')) openShells(); };

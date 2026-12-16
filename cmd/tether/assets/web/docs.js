// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/docs.js
// The documentation page: the website's text, in the app's own theme. #/docs/<id> opens at a section.

'use strict';

async function openDocs(id) {
	const box = $('docs-body');
	$('docs').hidden = false;
	if (!box.firstChild) {
		try {
			const res = await fetch('/api/docs');
			if (!res.ok) throw new Error(`HTTP ${res.status}`);
			box.innerHTML = await res.text();
		} catch (e) { toast(`The docs didn't load: ${e.message}`); return; }
		for (const e of box.querySelectorAll('[id]')) e.id = `doc-${e.id}`; // the app has a #chat and #settings of its own
		for (const a of box.querySelectorAll('a[href]')) {
			const to = a.getAttribute('href');
			if (to.startsWith('#')) a.href = `#/docs/${to.slice(1)}`;
			else { a.target = '_blank'; a.rel = 'noopener noreferrer'; }
		}
	}
	const at = id && $(`doc-${id}`);
	if (at && box.contains(at)) at.scrollIntoView();
	else scrollTo(0, 0);
}

// Picking the section already in the address scrolls back to it.
$('docs-body').onclick = (e) => {
	const a = e.target.closest('a');
	if (a && a.getAttribute('href') === location.hash) openDocs(location.hash.slice(7));
};
$('docs-btn').onclick = () => { location.hash = '#/docs'; };
$('docs-back').onclick = () => go('');

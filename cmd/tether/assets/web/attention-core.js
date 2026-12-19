// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/attention-core.js
// What needs you: which sessions are waiting on an answer, and the app icon's badge for the count.
// No DOM here, so node can test it (tests/js/attention-core.test.js).

'use strict';

// The sessions waiting on you, in the order given.
const needsYou = (sessions) => sessions.filter((s) => s.state === 'waiting');

// Puts the count on the app icon, or takes it off at 0. Browsers without the Badging API do nothing.
function applyBadge(n, nav = globalThis.navigator) {
	try {
		const p = n > 0 ? nav?.setAppBadge?.(n) : nav?.clearAppBadge?.();
		if (p && typeof p.catch === 'function') p.catch(() => {});
	} catch { /* a badge is never worth an error */ }
}

if (typeof module === 'object') module.exports = { needsYou, applyBadge };

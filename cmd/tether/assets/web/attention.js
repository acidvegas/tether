// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/attention.js
// Needs-you on the home screen: the first session waiting on you (what the header count opens) and
// the app icon's badge. The helpers are in attention-core.js; the count itself is drawn by renderStats.

'use strict';

// The first waiting session in the order the home list shows, or null.
function firstWaiting() {
	const first = liveOrder().find((s) => s.state === 'waiting');
	return first ? first.name : null;
}

// Keeps the app icon's badge in step with the count renderStats shows.
function showAttention(sessions) {
	applyBadge(needsYou(sessions).length);
}

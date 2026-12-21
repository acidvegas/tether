// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/attention.js
// The first session waiting on you, for the "Needs you" shortcut.

'use strict';

// The first waiting session in the order the home list shows, or null.
function firstWaiting() {
	const first = liveOrder().find((s) => s.state === 'waiting');
	return first ? first.name : null;
}

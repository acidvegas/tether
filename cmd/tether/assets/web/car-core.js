// Pure helpers for car mode. A classic script in the browser, a module under node --test.

// Hands-free car mode needs Android Chromium: the media button session, and an audio worklet for the mic.
function handsfreeOK(ua, hasMediaSession, hasWorklet) {
	return /Android/.test(ua) && /Chrome\//.test(ua) && !/Firefox\//.test(ua) && !!hasMediaSession && !!hasWorklet;
}

if (typeof module === 'object') module.exports = { handsfreeOK };

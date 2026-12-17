// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/keys.js
// Passkeys and security keys (WebAuthn), for the sign-in page and Settings.

'use strict';

const toB64 = (buf) => btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
const fromB64 = (s) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0));

// Browsers only allow keys on a secure page with a name: HTTPS, or localhost
const keysWork = () => window.isSecureContext && 'PublicKeyCredential' in window && !/^[\d.]+$|:/.test(location.hostname);
const NO_KEYS = 'Passkeys need HTTPS and a name instead of an IP address. On the computer itself, http://localhost works.';

const keyError = (x) => new Error(
	x.name === 'NotAllowedError' ? 'That was cancelled or took too long'
	: x.name === 'InvalidStateError' ? 'That key was added before'
	: x.message);

// Has a key sign in: asked is the server's challenge. Returns what the server checks.
async function useKey(asked) {
	if (!keysWork()) throw new Error(NO_KEYS);
	if (!asked.keys.length) throw new Error(`There's no passkey for ${asked.rp} yet: use the address it was added on, or a one-time code`);
	let c;
	try {
		c = await navigator.credentials.get({ publicKey: {
			challenge: fromB64(asked.challenge), rpId: asked.rp, timeout: 120000, userVerification: 'preferred',
			allowCredentials: asked.keys.map((k) => ({ type: 'public-key', id: fromB64(k.id), transports: k.transports })),
		} });
	} catch (x) { throw keyError(x); }
	return { id: toB64(c.rawId), auth: toB64(c.response.authenticatorData), client: toB64(c.response.clientDataJSON), sig: toB64(c.response.signature) };
}

// Makes a new key for this address.
async function makeKey(asked) {
	if (!keysWork()) throw new Error(NO_KEYS);
	let c;
	try {
		c = await navigator.credentials.create({ publicKey: {
			challenge: fromB64(asked.challenge), rp: { id: asked.rp, name: 'tether' }, timeout: 120000,
			user: { id: crypto.getRandomValues(new Uint8Array(16)), name: 'tether', displayName: 'tether' },
			pubKeyCredParams: [-7, -8, -257].map((alg) => ({ type: 'public-key', alg })),
			authenticatorSelection: { residentKey: 'preferred', userVerification: 'preferred' },
			excludeCredentials: asked.keys.map((k) => ({ type: 'public-key', id: fromB64(k.id), transports: k.transports })),
		} });
	} catch (x) { throw keyError(x); }
	const r = c.response, pub = r.getPublicKey?.();
	if (!pub) throw new Error("This browser can't add that key: update it, or try another");
	const ua = navigator.userAgent;
	const here = /iPhone/.test(ua) ? 'iPhone' : /iPad/.test(ua) ? 'iPad' : /Android/.test(ua) ? 'Android' : /Mac/.test(ua) ? 'Mac' : /Windows/.test(ua) ? 'Windows' : 'This computer';
	return {
		id: toB64(c.rawId), auth: toB64(r.getAuthenticatorData()), client: toB64(r.clientDataJSON), public: toB64(pub),
		transports: r.getTransports?.() || [], name: c.authenticatorAttachment === 'platform' ? here : 'Security key',
	};
}

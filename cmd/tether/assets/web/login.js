// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/login.js

// The sign-in page: sends the PIN, or has a passkey sign in, then loads the page that was asked for.
// With a passkey set up there is no PIN, but a one-time code works too.
const pin = document.getElementById('pin'), code = document.getElementById('code');

async function post(path, body) {
	const res = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
	const data = await res.json().catch(() => ({}));
	if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
	return data;
}

document.getElementById('login').onsubmit = async (e) => {
	e.preventDefault();
	const err = document.getElementById('err');
	const btn = e.target.querySelector('button[type="submit"]');
	btn.disabled = true;
	err.textContent = '';
	try {
		if (pin) await post('/api/login', { pin: pin.value });
		else await post('/api/key/login', code.hidden ? await useKey(await post('/api/key/challenge', {})) : { code: code.value });
		location.replace(location.pathname === '/share' ? `/share${location.search}` : `/${location.hash}`); // a share carries on into the app
		return;
	} catch (x) {
		err.textContent = x instanceof TypeError ? "Can't reach tether" : x.message;
	}
	btn.disabled = false;
	(pin || code).select();
};

const other = document.getElementById('other');
if (other) other.onclick = () => {
	code.hidden = !code.hidden;
	code.required = !code.hidden;
	document.getElementById('err').textContent = '';
	document.getElementById('how').textContent = code.hidden ? 'Use your passkey or security key to sign in on this device.' : 'Get one in Settings on a device that is signed in, or with "tether key --code" on the computer.';
	other.textContent = code.hidden ? 'Use a one-time code' : 'Use a passkey';
	if (!code.hidden) code.focus();
};

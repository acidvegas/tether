// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/login.js

// The PIN sign-in page: send the PIN, then load the page that was asked for.
document.getElementById('login').onsubmit = async (e) => {
	e.preventDefault();
	const err = document.getElementById('err');
	const btn = e.target.querySelector('button');
	btn.disabled = true;
	err.textContent = '';
	try {
		const res = await fetch('/api/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ pin: document.getElementById('pin').value }) });
		if (res.ok) { location.replace(`/${location.hash}`); return; }
		err.textContent = (await res.json().catch(() => ({}))).error || `HTTP ${res.status}`;
	} catch {
		err.textContent = "Can't reach tether";
	}
	btn.disabled = false;
	document.getElementById('pin').select();
};

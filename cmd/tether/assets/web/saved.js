// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/saved.js
// The session list and the chats opened last, kept on this device: they show at once, also without a
// connection, and opening a chat again only loads what's new. Signing out removes them.

'use strict';

const SAVED = 'tether-chats'; // sw.js leaves this cache alone
const SAVED_MAX = 8; // chats
const SAVED_CHARS = 1.5e6; // a longer one isn't kept: the next open loads its end again
const savedChats = new Map(); // session name -> {transcript, start, offset, events, title, context, usage, cache, git, size}

async function savedCache() {
	return 'caches' in window ? caches.open(SAVED).catch(() => null) : null; // needs HTTPS
}

async function readSaved(key) {
	try { return await (await (await savedCache())?.match(`/saved/${key}`))?.json(); } catch { return undefined; }
}

async function writeSaved(key, data) {
	try { await (await savedCache())?.put(`/saved/${key}`, new Response(JSON.stringify(data))); } catch { /* full, or not allowed */ }
}

async function dropSaved(name) {
	savedChats.delete(name);
	localStorage.setItem('tether.saved', JSON.stringify(savedNames().filter((n) => n !== name)));
	try { await (await savedCache())?.delete(`/saved/chat/${name}`); } catch { /* not there */ }
}

async function forgetSaved() {
	savedChats.clear();
	localStorage.removeItem('tether.saved');
	if ('caches' in window) await caches.delete(SAVED).catch(() => {});
}

const savedNames = () => { try { return JSON.parse(localStorage.getItem('tether.saved')) || []; } catch { return []; } }; // last opened first

async function savedChat(name) {
	if (!savedChats.has(name) && savedNames().includes(name)) {
		const chat = await readSaved(`chat/${name}`);
		if (chat && !savedChats.has(name)) savedChats.set(name, chat);
	}
	return savedChats.get(name);
}

// Adds what a poll brought to the kept chat; fresh when it was a first load instead.
const savedTimers = new Map();
function keepChat(name, data, fresh) {
	let chat = savedChats.get(name);
	if (fresh) savedChats.set(name, chat = { transcript: data.transcript, start: data.start || 0, events: [], size: 0 });
	if (!chat || chat.transcript !== data.transcript) return;
	if (data.events.length) {
		chat.events.push(...data.events);
		chat.size += JSON.stringify(data.events).length;
	} else if (!fresh && chat.offset === data.offset) return;
	if (chat.size > SAVED_CHARS) { dropSaved(name); return; }
	Object.assign(chat, { offset: data.offset, title: data.title, context: data.context, usage: data.usage, cache: data.cache, git: data.git });
	clearTimeout(savedTimers.get(name));
	savedTimers.set(name, setTimeout(() => {
		if (savedChats.get(name) !== chat) return;
		const names = [name, ...savedNames().filter((n) => n !== name)];
		names.slice(SAVED_MAX).forEach(dropSaved);
		localStorage.setItem('tether.saved', JSON.stringify(names.slice(0, SAVED_MAX)));
		writeSaved(`chat/${name}`, chat);
	}, 1500));
}

// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// tests/js/globals.test.js
// The page's scripts are classic scripts that share one global scope, so a top-level const, let or class
// in one of them can't reuse a name another one declares, as a const, let, class or function: the
// browser refuses the later script with "Identifier ... has already been declared", and nothing in it
// runs. Two functions of one name are allowed (the later one wins). Top-level means a line that starts
// with the keyword, which is how these files are written. Run with: node --test tests/js/

'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');

const web = path.join(__dirname, '../../cmd/tether/assets/web');
const html = fs.readFileSync(path.join(web, 'index.html'), 'utf8');

// index.html's own scripts, in page order: the vendored libraries are left out.
const scripts = [...html.matchAll(/<script\b[^>]*\bsrc="\/([^"]+)"/g)].map((m) => m[1]).filter((s) => !s.startsWith('vendor/'));

// The names in "a = 1, b = [2, 3], c;": each one that starts the line or follows a comma outside
// brackets and strings. (A destructuring pattern isn't read; none of the scripts has one at the top.)
function declarators(rest) {
	const names = [];
	let depth = 0, quote = '', start = true;
	for (let i = 0; i < rest.length; i++) {
		const ch = rest[i];
		if (quote) {
			if (ch === '\\') i++;
			else if (ch === quote) quote = '';
			continue;
		}
		if (start) {
			const m = rest.slice(i).match(/^\s*([A-Za-z_$][\w$]*)/);
			if (m) names.push(m[1]);
			start = false;
		}
		if ('\'"`'.includes(ch)) quote = ch;
		else if ('([{'.includes(ch)) depth++;
		else if (')]}'.includes(ch)) depth--;
		else if (ch === ',' && depth === 0) start = true;
		else if (ch === ';' && depth === 0) break;
	}
	return names;
}

// A script's top-level names: lexical (const, let, class) and functions.
function declared(src) {
	const lexical = new Set(), fns = new Set();
	for (const line of src.split('\n')) {
		let m = line.match(/^(?:async\s+)?function\s*\*?\s*([A-Za-z_$][\w$]*)/);
		if (m) {
			fns.add(m[1]);
			continue;
		}
		m = line.match(/^class\s+([A-Za-z_$][\w$]*)/);
		if (m) {
			lexical.add(m[1]);
			continue;
		}
		m = line.match(/^(?:const|let)\s+(.*)/);
		if (m) for (const n of declarators(m[1])) lexical.add(n);
	}
	return { lexical, fns };
}

// Each name that a const, let or class takes in one script and some declaration takes in another.
function clashes(files) {
	const by = new Map(); // name -> { lexical: [script], fns: [script] }
	for (const [file, src] of files) {
		const { lexical, fns } = declared(src);
		for (const [kind, names] of [['lexical', lexical], ['fns', fns]]) {
			for (const n of names) {
				if (!by.has(n)) by.set(n, { lexical: [], fns: [] });
				by.get(n)[kind].push(file);
			}
		}
	}
	const out = [];
	for (const [n, { lexical, fns }] of by) {
		const where = files.map(([f]) => f).filter((f) => lexical.includes(f) || fns.includes(f)); // in page order
		if (lexical.length && where.length > 1) out.push(`${n}: ${where.join(', ')}`);
	}
	return out;
}

test('index.html loads its own scripts', () => {
	assert.ok(scripts.length > 10, `only ${scripts.length} scripts found`);
	assert.ok(scripts.includes('turn-core.js') && scripts.includes('chat.js') && scripts.at(-1) === 'main.js');
});

test('no top-level name is declared by two of the page scripts', () => {
	assert.deepEqual(clashes(scripts.map((s) => [s, fs.readFileSync(path.join(web, s), 'utf8')])), []);
});

test('the check sees a clash, whichever kind of declaration it is', () => {
	assert.deepEqual(clashes([['a.js', 'const X = 1;'], ['b.js', 'const X = 2;']]), ['X: a.js, b.js']);
	assert.deepEqual(clashes([['a.js', 'function f() {}'], ['b.js', 'let f = 1;']]), ['f: a.js, b.js']);
	assert.deepEqual(clashes([['a.js', 'class C {}'], ['b.js', 'async function C() {}']]), ['C: a.js, b.js']);
	assert.deepEqual(clashes([['a.js', "const a = f(1, 2), s = 'x, y = 1', b = [1, 2];"], ['b.js', 'let b, y;']]), ['b: a.js, b.js']);
});

test('the check lets alone what the browser allows', () => {
	assert.deepEqual(clashes([['a.js', 'function g() {}'], ['b.js', 'function g() {}']]), []); // the later one wins
	assert.deepEqual(clashes([['a.js', 'const Z = 1;'], ['b.js', 'function h() {\n\tconst Z = 2;\n}']]), []); // not top-level
	assert.deepEqual(clashes([['a.js', 'const Q = 1;\nconst Q2 = 2;']]), []);
});

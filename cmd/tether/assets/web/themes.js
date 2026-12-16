// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/themes.js

// Dark colour themes, chosen in Settings and kept per device. Loaded in <head> so the page is drawn
// in the saved theme from the start. "tether" is the stylesheet's own palette; the others set its
// colours on the root element. ui: page, bars, cards, raised cards, Claude's bubbles, your bubbles
// (white text sits on them), links and highlights, text, secondary text, faint text, lines, then
// danger, ok and warn. ansi: the 16 terminal colours, which also colour code blocks.
const THEMES = {
	tether: { name: 'tether' },
	github: { name: 'GitHub Dark',
		ui: ['#0d1117', '#161b22', '#1c2128', '#252a31', '#2b3037', '#1f6feb', '#58a6ff', '#e6edf3', '#9198a1', '#6e7681', '#30363d', '#f85149', '#3fb950', '#d29922'],
		ansi: ['#484f58', '#ff7b72', '#3fb950', '#d29922', '#58a6ff', '#bc8cff', '#39c5cf', '#b1bac4', '#6e7681', '#ffa198', '#56d364', '#e3b341', '#79c0ff', '#d2a8ff', '#56d4dd', '#ffffff'] },
	dracula: { name: 'Dracula',
		ui: ['#282a36', '#21222c', '#343746', '#44475a', '#44475a', '#7c5cc4', '#bd93f9', '#f8f8f2', '#c4c6d4', '#6877a7', '#44475a', '#ff5555', '#50fa7b', '#ffb86c'],
		ansi: ['#21222c', '#ff5555', '#50fa7b', '#f1fa8c', '#bd93f9', '#ff79c6', '#8be9fd', '#f8f8f2', '#6272a4', '#ff6e6e', '#69ff94', '#ffffa5', '#d6acff', '#ff92df', '#a4ffff', '#ffffff'] },
	onedark: { name: 'One Dark',
		ui: ['#282c34', '#21252b', '#31363f', '#3a3f48', '#3f4450', '#3e6fc2', '#61afef', '#dcdfe4', '#abb2bf', '#737985', '#3e4451', '#e06c75', '#98c379', '#d19a66'],
		ansi: ['#3f4451', '#e06c75', '#98c379', '#e5c07b', '#61afef', '#c678dd', '#56b6c2', '#abb2bf', '#5c6370', '#ef7b85', '#a5d089', '#f0cb8c', '#74bdf7', '#d38aea', '#66c4d0', '#ffffff'] },
	tokyonight: { name: 'Tokyo Night',
		ui: ['#1a1b26', '#16161e', '#24283b', '#2c3146', '#31364b', '#3d59a1', '#7aa2f7', '#c0caf5', '#a9b1d6', '#606993', '#292e42', '#f7768e', '#9ece6a', '#e0af68'],
		ansi: ['#15161e', '#f7768e', '#9ece6a', '#e0af68', '#7aa2f7', '#bb9af7', '#7dcfff', '#a9b1d6', '#414868', '#f7768e', '#9ece6a', '#e0af68', '#7aa2f7', '#bb9af7', '#7dcfff', '#c0caf5'] },
	catppuccin: { name: 'Catppuccin Mocha',
		ui: ['#1e1e2e', '#181825', '#313244', '#45475a', '#363749', '#8839ef', '#cba6f7', '#cdd6f4', '#a6adc8', '#6c7086', '#313244', '#f38ba8', '#a6e3a1', '#fab387'],
		ansi: ['#45475a', '#f38ba8', '#a6e3a1', '#f9e2af', '#89b4fa', '#f5c2e7', '#94e2d5', '#bac2de', '#585b70', '#f38ba8', '#a6e3a1', '#f9e2af', '#89b4fa', '#f5c2e7', '#94e2d5', '#a6adc8'] },
	nord: { name: 'Nord',
		ui: ['#2e3440', '#292e39', '#3b4252', '#434c5e', '#444b5a', '#5e81ac', '#88c0d0', '#eceff4', '#d8dee9', '#7b88a1', '#3b4252', '#bf616a', '#a3be8c', '#ebcb8b'],
		ansi: ['#3b4252', '#bf616a', '#a3be8c', '#ebcb8b', '#81a1c1', '#b48ead', '#88c0d0', '#e5e9f0', '#4c566a', '#bf616a', '#a3be8c', '#ebcb8b', '#81a1c1', '#b48ead', '#8fbcbb', '#eceff4'] },
	gruvbox: { name: 'Gruvbox Dark',
		ui: ['#282828', '#1d2021', '#343230', '#3e3a37', '#433f3b', '#076678', '#83a598', '#ebdbb2', '#bdae93', '#928374', '#3c3836', '#fb4934', '#b8bb26', '#fabd2f'],
		ansi: ['#282828', '#cc241d', '#98971a', '#d79921', '#458588', '#b16286', '#689d6a', '#a89984', '#928374', '#fb4934', '#b8bb26', '#fabd2f', '#83a598', '#d3869b', '#8ec07c', '#ebdbb2'] },
	solarized: { name: 'Solarized Dark',
		ui: ['#002b36', '#00222b', '#073642', '#0b4452', '#18444e', '#1a6fa8', '#268bd2', '#c4cccc', '#93a1a1', '#64787f', '#0b4452', '#dc322f', '#859900', '#b58900'],
		ansi: ['#073642', '#dc322f', '#859900', '#b58900', '#268bd2', '#d33682', '#2aa198', '#eee8d5', '#586e75', '#cb4b16', '#859900', '#b58900', '#268bd2', '#6c71c4', '#2aa198', '#fdf6e3'] },
	monokai: { name: 'Monokai',
		ui: ['#272822', '#1e1f1c', '#33342e', '#3e3d32', '#403f34', '#7a4fd6', '#66d9ef', '#f8f8f2', '#cfcfc2', '#797562', '#3e3d32', '#f92672', '#a6e22e', '#fd971f'],
		ansi: ['#272822', '#f92672', '#a6e22e', '#e6db74', '#66d9ef', '#ae81ff', '#a1efe4', '#f8f8f2', '#75715e', '#f92672', '#a6e22e', '#e6db74', '#66d9ef', '#ae81ff', '#a1efe4', '#f9f8f5'] },
	rosepine: { name: 'Rosé Pine',
		ui: ['#191724', '#1f1d2e', '#252334', '#2f2c43', '#353249', '#31748f', '#9ccfd8', '#e0def4', '#908caa', '#6e6a86', '#26233a', '#eb6f92', '#9ccfd8', '#f6c177'],
		ansi: ['#26233a', '#eb6f92', '#31748f', '#f6c177', '#9ccfd8', '#c4a7e7', '#ebbcba', '#e0def4', '#6e6a86', '#eb6f92', '#31748f', '#f6c177', '#9ccfd8', '#c4a7e7', '#ebbcba', '#e0def4'] },
	ayu: { name: 'Ayu Dark',
		ui: ['#0b0e14', '#0f131a', '#1a1e27', '#242932', '#292d36', '#1f6f8b', '#59c2ff', '#bfbdb6', '#8a9199', '#5f646d', '#1c212b', '#f07178', '#aad94c', '#ffb454'],
		ansi: ['#11151c', '#ea6c73', '#7fd962', '#f9af4f', '#53bdfa', '#cda1fa', '#90e1c6', '#c7c7c7', '#686868', '#f07178', '#aad94c', '#ffb454', '#59c2ff', '#d2a6ff', '#95e6cb', '#ffffff'] },
	kanagawa: { name: 'Kanagawa',
		ui: ['#1f1f28', '#16161d', '#2a2a37', '#363646', '#383841', '#2d4f67', '#7e9cd8', '#dcd7ba', '#c8c093', '#727169', '#363646', '#e82424', '#98bb6c', '#ff9e3b'],
		ansi: ['#090618', '#c34043', '#76946a', '#c0a36e', '#7e9cd8', '#957fb8', '#6a9589', '#c8c093', '#727169', '#e82424', '#98bb6c', '#e6c384', '#7fb4ca', '#938aa9', '#7aa89f', '#dcd7ba'] },
	oled: { name: 'OLED Black',
		ui: ['#000000', '#000000', '#171717', '#222222', '#282828', '#2c6bed', '#5a8ff5', '#e9e9e9', '#a7a7a7', '#767676', '#222222', '#f25d55', '#4cc26e', '#f0a33a'],
		ansi: ['#1e1e1e', '#f25d55', '#4cc26e', '#f0c75e', '#5a8ff5', '#c792ea', '#56c6d6', '#d6d6d6', '#767676', '#ff8a80', '#7ee29a', '#ffe08a', '#8fb3ff', '#e0b3ff', '#8ee6f2', '#ffffff'] },
};

const UI_VARS = ['--bg', '--bar', '--surface', '--surface-2', '--bubble-in', '--bubble-out', '--accent-hi', '--text', '--text-2', '--text-3', '--line', '--danger', '--ok', '--warn'];
const ANSI_NAMES = ['black', 'red', 'green', 'yellow', 'blue', 'magenta', 'cyan', 'white', 'brightBlack', 'brightRed', 'brightGreen', 'brightYellow', 'brightBlue', 'brightMagenta', 'brightCyan', 'brightWhite'];
// code block colours, from the terminal colours: [variable, ansi index]
const SYN_VARS = [['--syn-kw', 4], ['--syn-str', 2], ['--syn-num', 3], ['--syn-attr', 6], ['--syn-title', 11], ['--syn-type', 5], ['--syn-del', 1], ['--syn-comment', 8]];

// tether's own ui colours, in the same order, up to text
const TETHER_UI = ['#121212', '#1b1b1b', '#232323', '#2c2c2c', '#303030', '#2c6bed', '#5a8ff5', '#e9e9e9'];

// the theme picked in Settings, or with "Different theme per session" on, the one a session was given
const sessionThemesOn = () => localStorage.getItem('tether.themePerSession') === '1';
const sessionThemes = () => { try { return JSON.parse(localStorage.getItem('tether.sessionThemes')) || {}; } catch { return {}; } };
function themeId(session) {
	const own = session && sessionThemesOn() && sessionThemes()[session];
	if (THEMES[own]) return own;
	return THEMES[localStorage.getItem('tether.theme')] ? localStorage.getItem('tether.theme') : 'tether';
}

// Gives a session a theme no other live session or the home screen has, the one that looks least like
// those. It keeps it from then on, unless another live session has the same one. With every theme
// taken, they repeat.
function giveTheme(session) {
	if (!sessionThemesOn()) return;
	const given = sessionThemes();
	const used = live.filter((s) => s.name !== session && given[s.name]).map((s) => given[s.name]);
	if (THEMES[given[session]] && !used.includes(given[session])) return;
	used.push(themeId());
	const free = Object.keys(THEMES).filter((id) => !used.includes(id));
	if (!free.length && THEMES[given[session]]) return;
	const rgb = (id) => [0, 0, 0, 5, 6].flatMap((i) => [1, 3, 5].map((c) => parseInt((THEMES[id].ui || TETHER_UI)[i].slice(c, c + 2), 16))); // page (counted more, as they're all dark), your bubbles, links
	const apart = (a, b) => { const y = rgb(b); return rgb(a).reduce((n, x, i) => n + Math.abs(x - y[i]), 0); };
	const nearest = (id) => Math.min(...used.filter((u) => THEMES[u]).map((u) => apart(id, u)));
	given[session] = free.length ? free.reduce((a, b) => (nearest(b) > nearest(a) ? b : a)) : Object.keys(THEMES)[used.length % Object.keys(THEMES).length];
	localStorage.setItem('tether.sessionThemes', JSON.stringify(given));
}

// a colour k of the way from hex a to hex b
const mixHex = (a, b, k) => '#' + [1, 3, 5].map((i) => Math.round(parseInt(a.slice(i, i + 2), 16) * (1 - k) + parseInt(b.slice(i, i + 2), 16) * k).toString(16).padStart(2, '0')).join('');

function applyTheme(id) {
	const t = THEMES[id] || THEMES.tether;
	const root = document.documentElement.style;
	for (const v of [...UI_VARS, '--accent', '--code-bg', '--pre-bg', '--code-fg', '--line-2', '--rule', ...SYN_VARS.map(([v]) => v)]) root.removeProperty(v);
	if (t.ui) {
		UI_VARS.forEach((v, i) => root.setProperty(v, t.ui[i]));
		root.setProperty('--accent', t.ui[5]);
		root.setProperty('--code-bg', t.ui[1]);
		root.setProperty('--pre-bg', t.ui[1]);
		root.setProperty('--code-fg', t.ui[7]);
		// lines are worked out from the faint text colour, so they show on whatever they sit on
		root.setProperty('--line', mixHex(t.ui[0], t.ui[9], 0.3));
		root.setProperty('--line-2', mixHex(t.ui[2], t.ui[9], 0.35));
		root.setProperty('--rule', mixHex(t.ui[4], t.ui[9], 0.4));
		for (const [v, i] of SYN_VARS) root.setProperty(v, t.ansi[i]);
	}
	document.querySelector('meta[name="theme-color"]')?.setAttribute('content', t.ui ? t.ui[0] : '#121212');
}

// the terminal's colours for a session's theme; THEME (core.js) is tether's own
function termTheme(session) {
	const t = THEMES[themeId(session)];
	if (!t.ui) return THEME;
	const out = { background: t.ui[0], foreground: t.ui[7], cursor: t.ui[6], cursorAccent: t.ui[0], selectionBackground: t.ui[5] + '73', selectionForeground: '#ffffff' };
	ANSI_NAMES.forEach((n, i) => { out[n] = t.ansi[i]; });
	return out;
}

applyTheme(themeId(location.hash.replace('#/s/', '')));

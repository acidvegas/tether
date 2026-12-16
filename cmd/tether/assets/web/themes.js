// tether - Developed by acidvegas in JavaScript (https://github.com/acidvegas)
// cmd/tether/assets/web/themes.js

// Dark colour themes, chosen in Settings and kept per device. Loaded in <head> so the page is drawn
// in the saved theme from the start. "tether" is the stylesheet's own palette; the others set its
// colours on the root element. ui: page, bars, cards, raised cards, Claude's bubbles, your bubbles
// (white text sits on them), links and highlights, text, secondary text, faint text, lines, then
// danger, ok and warn. ansi: the 16 terminal colours, which also colour code blocks.
const THEMES = {
	tether: { name: 'tether' },
	claude: { name: 'Claude',
		ui: ['#262624', '#1f1e1d', '#31302d', '#3f3e3a', '#3b3a36', '#b8552f', '#e8926f', '#faf9f5', '#c2c0b6', '#8f8d84', '#3f3e3a', '#f2616f', '#8fc26f', '#e5b94e'],
		ansi: ['#4a4944', '#f2616f', '#8fc26f', '#e5b94e', '#7fb2e5', '#c9a0dc', '#7cc5b8', '#e3e0d5', '#8f8d84', '#ff8b95', '#b0d896', '#f2cf7a', '#a8ccf0', '#dcbfea', '#a3dbd0', '#ffffff'] },
	github: { name: 'GitHub',
		ui: ['#0d1117', '#161b22', '#1c2128', '#252a31', '#2b3037', '#1f6feb', '#58a6ff', '#e6edf3', '#9198a1', '#6e7681', '#30363d', '#f85149', '#3fb950', '#d29922'],
		ansi: ['#484f58', '#ff7b72', '#3fb950', '#d29922', '#58a6ff', '#bc8cff', '#39c5cf', '#b1bac4', '#6e7681', '#ffa198', '#56d364', '#e3b341', '#79c0ff', '#d2a8ff', '#56d4dd', '#ffffff'] },
	dracula: { name: 'Dracula',
		ui: ['#282a36', '#21222c', '#343746', '#44475a', '#44475a', '#7c5cc4', '#bd93f9', '#f8f8f2', '#c4c6d4', '#6877a7', '#44475a', '#ff5555', '#50fa7b', '#ffb86c'],
		ansi: ['#21222c', '#ff5555', '#50fa7b', '#f1fa8c', '#bd93f9', '#ff79c6', '#8be9fd', '#f8f8f2', '#6272a4', '#ff6e6e', '#69ff94', '#ffffa5', '#d6acff', '#ff92df', '#a4ffff', '#ffffff'] },
	onedark: { name: 'Atom One',
		ui: ['#282c34', '#21252b', '#31363f', '#3a3f48', '#3f4450', '#3e6fc2', '#61afef', '#dcdfe4', '#abb2bf', '#737985', '#3e4451', '#e06c75', '#98c379', '#d19a66'],
		ansi: ['#3f4451', '#e06c75', '#98c379', '#e5c07b', '#61afef', '#c678dd', '#56b6c2', '#abb2bf', '#5c6370', '#ef7b85', '#a5d089', '#f0cb8c', '#74bdf7', '#d38aea', '#66c4d0', '#ffffff'] },
	tokyonight: { name: 'Tokyo Night',
		ui: ['#1a1b26', '#16161e', '#24283b', '#2c3146', '#31364b', '#3d59a1', '#7aa2f7', '#c0caf5', '#a9b1d6', '#606993', '#292e42', '#f7768e', '#9ece6a', '#e0af68'],
		ansi: ['#15161e', '#f7768e', '#9ece6a', '#e0af68', '#7aa2f7', '#bb9af7', '#7dcfff', '#a9b1d6', '#414868', '#f7768e', '#9ece6a', '#e0af68', '#7aa2f7', '#bb9af7', '#7dcfff', '#c0caf5'] },
	catppuccin: { name: 'Catppuccin',
		ui: ['#1e1e2e', '#181825', '#313244', '#45475a', '#363749', '#8839ef', '#cba6f7', '#cdd6f4', '#a6adc8', '#6c7086', '#313244', '#f38ba8', '#a6e3a1', '#fab387'],
		ansi: ['#45475a', '#f38ba8', '#a6e3a1', '#f9e2af', '#89b4fa', '#f5c2e7', '#94e2d5', '#bac2de', '#585b70', '#f38ba8', '#a6e3a1', '#f9e2af', '#89b4fa', '#f5c2e7', '#94e2d5', '#a6adc8'] },
	nord: { name: 'Nord',
		ui: ['#2e3440', '#292e39', '#3b4252', '#434c5e', '#444b5a', '#5e81ac', '#88c0d0', '#eceff4', '#d8dee9', '#7b88a1', '#3b4252', '#bf616a', '#a3be8c', '#ebcb8b'],
		ansi: ['#3b4252', '#bf616a', '#a3be8c', '#ebcb8b', '#81a1c1', '#b48ead', '#88c0d0', '#e5e9f0', '#4c566a', '#bf616a', '#a3be8c', '#ebcb8b', '#81a1c1', '#b48ead', '#8fbcbb', '#eceff4'] },
	gruvbox: { name: 'Gruvbox',
		ui: ['#282828', '#1d2021', '#343230', '#3e3a37', '#433f3b', '#076678', '#83a598', '#ebdbb2', '#bdae93', '#928374', '#3c3836', '#fb4934', '#b8bb26', '#fabd2f'],
		ansi: ['#282828', '#cc241d', '#98971a', '#d79921', '#458588', '#b16286', '#689d6a', '#a89984', '#928374', '#fb4934', '#b8bb26', '#fabd2f', '#83a598', '#d3869b', '#8ec07c', '#ebdbb2'] },
	solarized: { name: 'Solarized',
		ui: ['#002b36', '#00222b', '#073642', '#0b4452', '#18444e', '#1a6fa8', '#268bd2', '#c4cccc', '#93a1a1', '#64787f', '#0b4452', '#dc322f', '#859900', '#b58900'],
		ansi: ['#073642', '#dc322f', '#859900', '#b58900', '#268bd2', '#d33682', '#2aa198', '#eee8d5', '#586e75', '#cb4b16', '#859900', '#b58900', '#268bd2', '#6c71c4', '#2aa198', '#fdf6e3'] },
	monokai: { name: 'Monokai',
		ui: ['#272822', '#1e1f1c', '#33342e', '#3e3d32', '#403f34', '#7a4fd6', '#66d9ef', '#f8f8f2', '#cfcfc2', '#797562', '#3e3d32', '#f92672', '#a6e22e', '#fd971f'],
		ansi: ['#272822', '#f92672', '#a6e22e', '#e6db74', '#66d9ef', '#ae81ff', '#a1efe4', '#f8f8f2', '#75715e', '#f92672', '#a6e22e', '#e6db74', '#66d9ef', '#ae81ff', '#a1efe4', '#f9f8f5'] },
	rosepine: { name: 'Rosé Pine',
		ui: ['#191724', '#1f1d2e', '#252334', '#2f2c43', '#353249', '#31748f', '#9ccfd8', '#e0def4', '#908caa', '#6e6a86', '#26233a', '#eb6f92', '#9ccfd8', '#f6c177'],
		ansi: ['#26233a', '#eb6f92', '#31748f', '#f6c177', '#9ccfd8', '#c4a7e7', '#ebbcba', '#e0def4', '#6e6a86', '#eb6f92', '#31748f', '#f6c177', '#9ccfd8', '#c4a7e7', '#ebbcba', '#e0def4'] },
	ayu: { name: 'Ayu',
		ui: ['#0b0e14', '#0f131a', '#1a1e27', '#242932', '#292d36', '#1f6f8b', '#59c2ff', '#bfbdb6', '#8a9199', '#5f646d', '#1c212b', '#f07178', '#aad94c', '#ffb454'],
		ansi: ['#11151c', '#ea6c73', '#7fd962', '#f9af4f', '#53bdfa', '#cda1fa', '#90e1c6', '#c7c7c7', '#686868', '#f07178', '#aad94c', '#ffb454', '#59c2ff', '#d2a6ff', '#95e6cb', '#ffffff'] },
	kanagawa: { name: 'Kanagawa',
		ui: ['#1f1f28', '#16161d', '#2a2a37', '#363646', '#383841', '#2d4f67', '#7e9cd8', '#dcd7ba', '#c8c093', '#727169', '#363646', '#e82424', '#98bb6c', '#ff9e3b'],
		ansi: ['#090618', '#c34043', '#76946a', '#c0a36e', '#7e9cd8', '#957fb8', '#6a9589', '#c8c093', '#727169', '#e82424', '#98bb6c', '#e6c384', '#7fb4ca', '#938aa9', '#7aa89f', '#dcd7ba'] },
	oled: { name: 'OLED',
		ui: ['#000000', '#000000', '#171717', '#222222', '#282828', '#6d3df5', '#a78bfa', '#e9e9e9', '#a7a7a7', '#767676', '#222222', '#f25d55', '#4cc26e', '#f0a33a'],
		ansi: ['#1e1e1e', '#f25d55', '#4cc26e', '#f0c75e', '#5a8ff5', '#c792ea', '#56c6d6', '#d6d6d6', '#767676', '#ff8a80', '#7ee29a', '#ffe08a', '#8fb3ff', '#e0b3ff', '#8ee6f2', '#ffffff'] },
	obsidian: { name: 'Obsidian',
		ui: ['#1e1e1e', '#181818', '#262626', '#363636', '#303030', '#7a4be8', '#a68af9', '#dadada', '#b3b3b3', '#7d7d7d', '#363636', '#fb464c', '#44cf6e', '#e9973f'],
		ansi: ['#3f3f3f', '#fb464c', '#44cf6e', '#e0de71', '#5b9dff', '#a882ff', '#53dfdd', '#dadada', '#666666', '#ff7479', '#74de94', '#ece99a', '#8bb9ff', '#c4a9ff', '#8aeceb', '#ffffff'] },
	slack: { name: 'Slack',
		ui: ['#1a1d21', '#350d36', '#24272c', '#303338', '#2f3237', '#7c2a86', '#36c5f0', '#f8f8f8', '#ababad', '#808287', '#35373b', '#f2557f', '#2eb67d', '#ecb22e'],
		ansi: ['#44474d', '#f2557f', '#2eb67d', '#ecb22e', '#36c5f0', '#d08ad9', '#5cd3d3', '#d1d2d3', '#808287', '#ff7d9d', '#5fd3a1', '#f7cd66', '#74d9f7', '#e2aeea', '#8ae6e6', '#ffffff'] },
	discord: { name: 'Discord',
		ui: ['#313338', '#1e1f22', '#3a3c42', '#46484f', '#44464d', '#5865f2', '#3fb8ff', '#f2f3f5', '#b5bac1', '#8d919b', '#4a4c53', '#ff6b6e', '#3ecf7c', '#f0b232'],
		ansi: ['#4e5058', '#ff6b6e', '#3ecf7c', '#f0b232', '#8ea1ff', '#eb7fc0', '#3fb8ff', '#dbdee1', '#8d919b', '#ff8c8e', '#6fe09d', '#ffd166', '#aab8ff', '#f5a6d6', '#7fd0ff', '#ffffff'] },
	whatsapp: { name: 'WhatsApp',
		ui: ['#0b141a', '#121e25', '#17232a', '#2a3942', '#202c33', '#005c4b', '#53bdeb', '#e9edef', '#aebac1', '#7d8b93', '#2a3942', '#f15c6d', '#00c298', '#ffd279'],
		ansi: ['#3b4a54', '#f15c6d', '#00c298', '#ffd279', '#53bdeb', '#c79bf2', '#4fd6c8', '#d1d7db', '#7d8b93', '#ff8592', '#4fe0bf', '#ffe2a6', '#88d4f5', '#dcbcfa', '#86e8de', '#ffffff'] },
	telegram: { name: 'Telegram',
		ui: ['#0e1621', '#17212b', '#1a2736', '#263445', '#213041', '#2b6a9e', '#6ab3f3', '#f5f5f5', '#a9b7c5', '#728599', '#25344a', '#ef5b63', '#4dcd5e', '#e8a93a'],
		ansi: ['#34465a', '#ef5b63', '#4dcd5e', '#e8a93a', '#6ab3f3', '#b694f0', '#5ccfe0', '#cfd9e3', '#728599', '#ff8288', '#7fe08c', '#f7c873', '#94caf8', '#cdb4f7', '#8fe1ec', '#ffffff'] },
	vscode: { name: 'VS Code',
		ui: ['#1f1f1f', '#181818', '#2a2a2b', '#37373a', '#333336', '#0070c5', '#4daafc', '#e4e4e4', '#adadad', '#828282', '#3c3c3c', '#f85149', '#5cbf74', '#d7ba7d'],
		ansi: ['#4b4b4b', '#f14c4c', '#89d185', '#d7ba7d', '#569cd6', '#c586c0', '#4ec9b0', '#d4d4d4', '#828282', '#ff7b72', '#b5cea8', '#dcdcaa', '#9cdcfe', '#daa5d6', '#7fe0cc', '#ffffff'] },
	nightowl: { name: 'Night Owl',
		ui: ['#011627', '#010e1a', '#0b2942', '#1d3b53', '#183a56', '#7e57c2', '#82aaff', '#d6deeb', '#a7bbc7', '#6b8396', '#1d3b53', '#ef5350', '#22da6e', '#ffcb8b'],
		ansi: ['#1d3b53', '#ef5350', '#22da6e', '#c5e478', '#82aaff', '#c792ea', '#21c7a8', '#d6deeb', '#6b8396', '#ff7b78', '#5fe898', '#ffeb95', '#a6c3ff', '#dab5f2', '#7fdbca', '#ffffff'] },
	synthwave: { name: "Synthwave '84",
		ui: ['#262335', '#1e1a2b', '#322d47', '#423b5e', '#3c3556', '#a8328c', '#ff7edb', '#f4eeff', '#c0b8d8', '#868dbd', '#433c5f', '#ff5c68', '#72f1b8', '#fede5d'],
		ansi: ['#34294f', '#ff5c68', '#72f1b8', '#fede5d', '#4bc8ff', '#ff7edb', '#36f9f6', '#f4eeff', '#868dbd', '#ff8790', '#9df7cf', '#ffe98a', '#86dbff', '#ffa8e6', '#86fcfa', '#ffffff'] },
	everforest: { name: 'Everforest',
		ui: ['#2d353b', '#232a2e', '#374247', '#434f55', '#414c52', '#4a7560', '#a7c080', '#d3c6aa', '#a9b3a6', '#859289', '#414b50', '#e67e80', '#a7c080', '#dbbc7f'],
		ansi: ['#475258', '#e67e80', '#a7c080', '#dbbc7f', '#7fbbb3', '#d699b6', '#83c092', '#d3c6aa', '#859289', '#f09a9c', '#bcd198', '#e8cf9c', '#9dcfc8', '#e4b5cb', '#a1d3ad', '#f2e8cf'] },
	spotify: { name: 'Spotify',
		ui: ['#0f0f0f', '#000000', '#1a1a1a', '#2a2a2a', '#262626', '#128040', '#1ed760', '#ffffff', '#b3b3b3', '#7c7c7c', '#2a2a2a', '#f3727f', '#1ed760', '#ffa42b'],
		ansi: ['#404040', '#f3727f', '#1ed760', '#ffa42b', '#6fb7ff', '#c79bff', '#4fd8d0', '#d9d9d9', '#7c7c7c', '#ff9aa4', '#6be897', '#ffc773', '#9bcdff', '#dcc0ff', '#8ae9e3', '#ffffff'] },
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
	// the tab's icon in the theme's colour, and the home screen app's: the theme picked in
	// Settings, or tether's own when each session has a different one
	const app = THEMES[sessionThemesOn() ? 'tether' : themeId()];
	const inColor = (rel, file, x) => document.querySelector(`link[rel="${rel}"]`)?.setAttribute('href', file + (x.ui ? `?c=${x.ui[5].slice(1)}` : ''));
	inColor('icon', '/icons/favicon.svg', t);
	inColor('apple-touch-icon', '/icons/apple-touch-icon.png', app);
	inColor('manifest', '/manifest.webmanifest', app);
}

// the terminal's colours for a session's theme; THEME (core.js) is tether's own
function termTheme(session) {
	const t = THEMES[themeId(session)];
	if (!t.ui) return THEME;
	const out = { background: t.ui[0], foreground: t.ui[7], cursor: t.ui[6], cursorAccent: t.ui[0], selectionBackground: t.ui[5] + '73', selectionForeground: '#ffffff' };
	ANSI_NAMES.forEach((n, i) => { out[n] = t.ansi[i]; });
	return out;
}

applyTheme(themeId(location.hash.split('/')[2])); // #/s/<session>

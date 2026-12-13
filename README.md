<p align="center">
	<img src="cmd/tether/assets/web/icons/favicon.svg" width="112" alt="tether icon">
</p>

<h1 align="center">tether</h1>

<p align="center">
	<b>Claude Code sessions in tmux, with a web UI for your phone and desktop.</b>
</p>

<p align="center">
	<img src="https://img.shields.io/badge/go-1.27-2c6bed?style=flat-square&logo=go&logoColor=white" alt="Go 1.27">
	<img src="https://img.shields.io/badge/claude_code-hooks-2c6bed?style=flat-square&logo=claude&logoColor=white" alt="Claude Code">
	<img src="https://img.shields.io/badge/tmux-3.4%2B-2c6bed?style=flat-square&logo=tmux&logoColor=white" alt="tmux 3.4+">
	<img src="https://img.shields.io/badge/platform-linux_%7C_macOS-2c6bed?style=flat-square&logo=linux&logoColor=white" alt="Linux | macOS">
	<img src="https://img.shields.io/badge/PWA-iOS_%7C_Android-2c6bed?style=flat-square" alt="PWA">
	<img src="https://img.shields.io/badge/license-ISC-2c6bed?style=flat-square" alt="ISC license">
</p>

<p align="center">
	<img src=".screens/home.png" width="30%" alt="Session list">
	&nbsp;
	<img src=".screens/chat.png" width="30%" alt="Chat view">
	&nbsp;
	<img src=".screens/question.png" width="30%" alt="Question card">
</p>

Every interactive Claude Code session runs inside its own tmux session, and a small web UI lists them so you can attach from any browser, including your phone. Watch progress, answer questions, type replies, resume recent sessions or start new ones. Claude keeps running in tmux the whole time, so you can pick the same session back up from a terminal.

## Features

- **Live session list** with what each session is doing *(working, waiting for you, background tasks)*, unread counts and your plan usage.
- **Chat view** built from the transcript: markdown replies, grouped tool calls with diffs and highlighted output, inline images.
- **Answer from your phone**: question menus, permission prompts and plan approvals become tap-to-answer cards.
- **Full terminal** when you need it, with a key bar and swipe scrolling on phones.
- **Start, resume and end sessions** from the browser, in any project under `~/dev` *(or the folder set with `-root`)*.
- **Notifications and sounds** when a session needs you, finishes or ends, plus optional ntfy pushes when the app is closed.
- **Single binary**: the web UI, fonts and libraries are embedded. Nothing loads from a CDN.
- **Private by default**: a mode-600 Unix socket behind your HTTPS proxy, strict CSP and same-origin checks.

## How it works

- `claude` in an interactive zsh shell runs `tether run`, which starts the real `claude` as the only process of a new tmux session named `claude-<dir>-<n>` on a dedicated tmux server *(`tmux -L tether`)* and attaches you to it.
- Claude is started with `--settings '{"wheelScrollAccelerationEnabled":false}'` *(unless you pass your own `--settings`)*. Claude Code otherwise speeds up wheel scrolling based on event timing, which made phone swipes unpredictable; with it off, every wheel event scrolls one line, so a swipe tracks your finger.
- `claude --resume <id>` or `claude -c` on a conversation that is already live attaches you to its tmux session instead of starting a second claude on the same transcript. A bare `claude --resume` first lists the sessions live in that directory so you can attach to one.
- When `claude` exits, its tmux session ends with it. There are no leftover sessions to clean up.
- Claude Code hooks call `tether hook`, which records each session's state *(working, waiting, idle)* and its session id in `~/.local/state/tether/sessions/`. State for sessions that no longer exist is removed automatically.
- `tether serve` serves the web UI. The chat view is read from the session's transcript. Each open page keeps a WebSocket that tells it when the session list or the open session changed, so it fetches then instead of polling *(with a 15s fallback, and plain polling while the socket is down)*. The terminal view is a `tmux attach` running on a PTY and relayed over a WebSocket to [xterm.js](https://xtermjs.org/). Closing the tab, a sleeping phone *(detected by a 20s ping)* or tether itself exiting all end that viewer. The `claude` process is never touched.
- Restarting or upgrading tether does not affect running sessions. Open browser tabs reconnect on their own.

## Build

```sh
go build -o tether ./cmd/tether
install -m755 tether ~/.local/bin/tether
```

The binary embeds the web UI, fonts and vendored xterm.js. Nothing is loaded from a CDN.

## Setup

**zsh wrapper** *(in your `.zshrc`)*

```zsh
function claude {
	local a sub
	for a in "$@"; do
		[[ $a == (-p|--print|-v|--version|-h|--help) ]] && { command claude "$@"; return; }
		[[ -z $sub && $a != -* ]] && sub=$a
	done
	if [[ -n $TETHER_SESSION || $TETHER == 0 || ! -t 0 || ! -t 1 ]] || (( ! $+commands[tether] )) \
		|| [[ $sub == (agents|attach|auth|auto-mode|doctor|gateway|import|install|kill|logs|mcp|plugin|plugins|purge|respawn|rm|setup-token|stop|ultrareview|update|upgrade) ]]; then
		command claude "$@"
		return
	fi
	tether run -- "$@"
}
```

Print mode, `--version`, `--help`, subcommands, pipes and anything already inside a tether session run `claude` directly. `TETHER=0 claude ...` skips the wrapper. All arguments pass through, so `claude --resume`, `claude -c` and `claude --resume <id>` work as usual.

**Claude Code hooks** *(in `~/.claude/settings.json`)*

Add this entry to the `SessionStart`, `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, `Notification` and `Stop` hook lists:

```json
{ "hooks": [{ "type": "command", "command": "/home/you/.local/bin/tether hook", "timeout": 5 }] }
```

The hook exits immediately unless `TETHER_SESSION` is set, so it costs nothing in sessions started outside tether.

**Usage and context bars** *(optional, in your status line script)*

Claude Code only hands your plan usage and context window use to the status line command, so pass its input on to tether:

```sh
input=$(cat)
command -v tether >/dev/null && tether limits <<<"$input"
```

If tether is your whole status line, set `"statusLine": {"type": "command", "command": "tether limits"}` instead *(it prints nothing)*.

**Web UI** *(systemd user service on Linux)*

```sh
cp contrib/tether.service ~/.config/systemd/user/
systemctl --user enable --now tether
```

On macOS use the launchd agent instead *(logs go to `~/Library/Logs/tether.log`)*:

```sh
sed "s|@HOME@|$HOME|g" contrib/tether.plist > ~/Library/LaunchAgents/tether.plist
launchctl load -w ~/Library/LaunchAgents/tether.plist
```

The service runs `tether serve -listen unix:$HOME/.local/state/tether/tether.sock` through a login shell, so sessions started from the web UI get the same environment as a terminal. The socket is mode 600, so only you and root can reach tether; a loopback port would be open to every local process and container, and anything that reaches tether can type into Claude. `KillMode=process` *(`AbandonProcessGroup` on macOS)* keeps the tmux server *(and every Claude session)* alive when the service restarts. Put any HTTPS reverse proxy that can reach a Unix socket in front of it. [Tailscale Serve](https://tailscale.com/kb/1312/serve) is recommended, since it keeps tether off the public internet. Without a PIN *(`tether pin`)*, whoever can reach the proxy can use tether.

Add `-skip-permissions` to the `ExecStart` line *(or the `ProgramArguments` command on macOS)* to start sessions launched from the web UI with `--dangerously-skip-permissions`, to match a `claude` alias that adds it. It is off by default.

## Usage

| Command                                                       | Description                                                                                                         |
|---------------------------------------------------------------|---------------------------------------------------------------------------------------------------------------------|
| `tether run [--] [args]`                                      | start `claude [args]` in a new session and attach                                                                   |
| `tether ls`                                                   | list live sessions with state, viewers, age and directory                                                           |
| `tether attach <name>`                                        | attach to a live session from a terminal                                                                            |
| `tether kill <name>`                                          | end a session                                                                                                       |
| `tether serve [-listen addr] [-skip-permissions] [-root dir]` | serve the web UI *(default `127.0.0.1:3000`, or `unix:/path`)*; new sessions only under `-root` *(default `~/dev`)* |
| `tether push <name> <title> <body>`                           | send one ntfy alert, started by `tether hook`                                                                       |
| `tether hook`                                                 | record session state, called by Claude Code hooks                                                                   |
| `tether limits`                                               | record plan and context usage from the status line JSON on stdin                                                    |
| `tether pin [--clear \| --signout]`                           | set the web UI's PIN *(asked for on the terminal)*, remove it, or sign every device out                             |

Detach from a session in a terminal with `Ctrl-b d`. Claude keeps running and stays in the web UI. Since Claude Code uses `Ctrl-b` itself, press it twice to send it through.

## Web UI

<p align="center">
	<img src=".screens/desktop.png" alt="Chat view on desktop">
</p>

- **Live**: every running session with its state, sorted by what needs you: sessions waiting on an answer first, then ones with unread replies, then ones still working or running background tasks, then idle ones with nothing new; newest message first within each. A session waiting on you *(a question or permission prompt)* shows its time in red, and a bubble on its avatar counts the replies from Claude since you last opened it on that device *(up to 99+)*. Idle sessions carry no tag; one whose turn is over but still has shells, agents or monitors running in the background shows Claude's own count, like "2 shells". Zero counts are left out of the summary line.
- **Repo icons**: a session in a git repo with a logo shows it instead of the letter avatar, in the session list, the chat header and the new session picker. tether looks in `.git/logo.*` *(never committed, so it stays on this machine)*, then `logo.*` in the repo root *(GitLab's project avatar convention)*, then `.screens/logo.*`, then `docs/logo.*`, as png, svg, jpg or webp. In each place `icon.*` works too, when there is no `logo.*`. The file comes from the repo, so only a regular file *(not a symlink)* of 512 KB or less whose bytes match its extension is used, raster images no larger than 2048 pixels a side, served under a policy that lets nothing in it run or load.
- **PIN lock** *(optional, off by default)*: run `tether pin` on the machine to set a 4-12 digit PIN, and every device must enter it once, then stays signed in for 30 days of use. Five wrong PINs lock sign-in for 15 minutes. Run it again to change the PIN, `tether pin --clear` to turn it off, or `tether pin --signout` to sign every device out. A running tether picks up the change at once. Only a salted hash is stored, in `~/.config/tether/pin`; if that file is there but can't be read, sign-in is refused until `tether pin` sets it again, rather than the lock turning off.
- **Message search**: type in the search box and press Enter to search what you and Claude wrote in the last 30 days of transcripts *(tool calls and output are skipped)*. Tap a hit to open or resume its session.
- **Settings** *(gear, top right)*: pick a theme, kept per device: tether, GitHub Dark, Dracula, One Dark, Tokyo Night, Catppuccin Mocha, Nord, Gruvbox Dark, Solarized Dark, Monokai, Rosé Pine, Ayu Dark, Kanagawa or OLED Black. Each recolours the chat, code blocks and terminal.
- **Version**: the running version shows next to the title. tether checks GitHub for newer releases at start and every 6 hours; if there are any, an alert icon opens the newest version's number, how many versions behind you are, and the release notes.
- **Switching sessions**: the left and right arrow keys step through the live sessions in this order, wrapping around. On a phone, swipe left or right across a chat to do the same. Arrows keep their usual job while you type and in the terminal.
- **Usage**: two bars at the top right show the plan's 5-hour session and weekly usage, recorded by `tether limits` from your status line *(hidden until it has run, and on API keys, which have no plan limits)*.
- **New session**: the + button opens a picker for folders under the root, `~/dev` unless `tether serve -root <dir>` sets another, with paths shown relative to it. It lists your 3 most recent project folders and a folder browser with breadcrumbs; typing searches every git repo under the root *(up to 4 levels deep)*. Tap a folder to select it, then Start. Hidden folders and links that lead outside the root are left out, and the server refuses anything outside it.
- **Recent**: transcripts from the last 7 days that are not live, with their title and first prompt. Collapsed until you tap its header or search. Tapping one opens `claude --resume <id>` in the original directory, or attaches to it if it is already running.
- **Chat**: the default view of a session, built from the session's transcript rather than the terminal screen. Reading it attaches nothing, so it never resizes the session on your PC.
  - Replies render as markdown *(sanitized)* with highlighted, copyable code blocks and a timestamp on every message. Every message has a copy button *(on hover with a mouse, always on touch screens)*. Scrolling up loads older history back to the start of the session.
  - When tether can't be reached *(lost signal, or tether restarting)*, a "Reconnecting…" banner shows at the top and the chat stays as it was until the connection is back. Messages sent meanwhile show as "Waiting for connection…", are kept through a reload, and go out in order once tether answers again *(each with an ID, so a retry is never typed into Claude twice)*. Back after 3 minutes or more, tether sends an ntfy alert saying so.
  - On desktop, a bar at the top center shows how full the context window is, with a mark where Claude Code auto-compacts *(hover the mark for the size)*, recorded by `tether limits` from your status line.
  - When Claude compacts the conversation, a "Compacting…" line shows while it runs and becomes "Compacted in 42s" when done; tap it for the full summary Claude carries on from.
  - The thinking and tool calls before each reply sit under one line like Claude Code's own, e.g. "Thought for 20s, ran 2 shell commands" *(thinking time as Claude Code recorded it)*, open while Claude works and folded when the next reply arrives or the turn ends. Each reply, including the progress notes Claude writes mid-turn, shows as a normal message between those lines. Opened, each thinking block and tool call is its own tappable line; tool calls show the first lines of their command and output, with "show all". Bash output and JSON are syntax highlighted.
  - File changes *(Edit, Write)* show outside the folded line as open cards: a diff with line numbers and surrounding context, or a new file's content, with "show all" past 40 lines. Tap any line to open it.
  - The ⋮ menu has Open terminal, text size, Attach photo or file, sounds on/off, Rename *(runs Claude's `/rename`; while Claude works the new name shows at once and the rename is sent when the turn ends)* and End session *(with a confirm step)*; on desktop they are icon buttons in the header instead.
  - AskUserQuestion menus become tabbed cards with a type-your-own box on every question and a Cancel button; permission prompts *(with the command or file they ask about)*, plan approvals and the folder trust screen *(shown the first time Claude opens a folder)* become button cards read from the terminal. tether types the matching keys into Claude and checks the prompt really closed, and offers the terminal if it didn't. Text left in Claude's message box blocks a menu, so tether first stashes it *(Ctrl+S; Claude Code gives it back after your next message)*, or clears it when a draft is already stashed.
  - A permission card has a **What does this do?** button: Claude Haiku explains the tool call in a sentence or two, given the tool, its input and the session's folder. It runs as a one-off `claude -p --model haiku` with no tools, hooks, MCP servers or saved session, so it uses your normal Claude login and a little of your plan. Answers are cached in memory per call until tether restarts.
  - **Car mode** *(chat menu, per session and per device)*: the phone speaks for the open session with its built-in voices. When a turn ends, Claude Haiku turns the reply into a line or two worth hearing, conversational and without code, and says when something is on the screen to look at. Permission prompts are read out as "Claude wants to run a command: …, approve or deny?" *(without a description, the kind of command: "a git command", "a delete command")*, and Claude's questions with their options. Each sentence is spoken on its own with a short pause; pick the voice and speed under Settings → Car mode. The voices are the English ones the phone offers web pages *(on iPhone that leaves out downloaded Enhanced and Premium voices)*, plus a [server voice](#server-voice) when one is set up. When a turn ends, a short cue *("Alright, that's done.")* plays at once; tether starts the summary on the server the moment the turn ends, and a server voice plays each sentence while it makes the next. Car mode keeps listening for the end of a turn while tether is in a background tab. Numbers, times and units are said as words *("3.7s" is "three point seven seconds")*. History is never read out. Safari only speaks while tether is open on screen, so keep the phone unlocked; the first tap after opening tether is what lets it speak later.
  - **Voice style** *(optional)*: write how car mode's spoken summaries should sound in `~/.config/tether/voice-style.md`, in plain words *("talk like a laid-back friend, call me dude")*. It's added to Haiku's instructions for every summary and read each time, so edits apply at once. The rules about code and length still hold. Fixed lines, like permission prompts, aren't affected.
  - **Car mode mic**: in car mode the compose bar becomes a big mic button with what you say shown in large text. Tap the mic, talk, tap it again to stop, then tap send. Stopping and talking again starts a new sentence. Tap the text to fix it with the keyboard, or ✕ to clear it. While a permission prompt or a single question is open, a short answer picks an option instead *("yes", "always", "deny", "option two" or an option's name)*, shown as "Will answer: …" before you send. Speech is recognized by the browser *(Safari uses Siri's)*. On iPhone that sometimes stops returning words in a Home Screen app after audio played; when it does and a [transcription server](#server-transcription) is set up, tether switches to it for the rest of the visit.
  - Images in the conversation *(pasted screenshots, images Claude read)* are shown inline.
  - The compose box sends messages *(one bracketed paste plus Enter)*. On desktop Enter sends and Shift-Enter adds a line; on phones the return key adds a line and the send button sends. While Claude works, a line at the bottom shows its status and elapsed time *(e.g. "Committing crimes… (5s)")*, with an × that stops it *(Esc)*. A message sent while Claude works shows at once as "Queued" until Claude takes it in; pasted text in it folds to "Pasted N lines" *(tap to open)* until then. Holding the send button sends now instead *(Claude Code's `Ctrl+X Ctrl+S`)*: the message goes in right away along with anything queued, rather than waiting for the turn to end. Half-typed messages are kept per session.
  - Attach photo or file *(⋮ menu, or the paperclip left of the compose box on desktop)*: each is saved to `~/.local/state/tether/uploads/<session>/` *(50 MB limit, removed after 7 days or when the session ends; an expired image shows as a grey "expired" tile)* and its path is added to the message for Claude to read. Images show as thumbnails in the compose box with an × to remove them until you send.
  - A ↓ button appears when scrolled up, with a dot when new messages arrived.
- **Terminal**: Open terminal in the ⋮ menu switches to the live terminal. Full color *(16, 256 and truecolor)*, Unicode 11 widths, box drawing and curses apps. On phones there is a key bar *(Esc, Tab, Shift-Tab, sticky Ctrl, arrows, ^C, Enter, 1-4 for menu picks)*, a compose box that sends a whole line so autocorrect and dictation work, and swipe scrolling through tmux history. On desktop you type straight into the terminal, so the key bar and compose box are hidden. Text size is adjustable and saved per device.
- Installable to the home screen on iOS and Android. The screen stays on while a session is open, until 5 minutes without a touch, key or dictated text *(Screen Wake Lock, needs HTTPS)*.
- **Notifications and sounds**: while tether is open *(a background tab counts on desktop)*, a chime plays and, if turned on, a system notification shows when any session starts waiting on you, Claude finishes, or a session ends. There's no notification for the session you're looking at, and with several tabs open only one of them sounds each alert. Tapping one opens the session. Sounds are on by default and need one tap on the page first; notifications are off until turned on in Settings → Notifications, which only offers them on desktop *(a backgrounded phone app is suspended, so phones rely on ntfy)*. Android also vibrates. Closed-app alerts are the ntfy pushes below.
- **Error pages**: unknown pages and refused requests get a styled error page *(the API keeps plain errors)*, a link to an ended session shows "Session not found", and a service worker shows an offline page when tether can't be reached.

The terminal size follows whichever client was used most recently *(`window-size latest`)*, so attaching from a phone fits the phone, and the PC snaps back as soon as you use it.

## Push alerts

When a session starts waiting on you *(a question, permission prompt or plan approval)*, you have used that session from the web UI in the last hour, and the last chat view you touched, scrolled or typed in was on a phone *(not a desktop browser)*, the hook sends one high-priority ntfy push with the question and its options. Tapping it opens that session in the web UI. Configure it in `~/.config/tether/ntfy.env` *(mode 600)*:

```sh
NTFY_URL=https://ntfy.example.com
NTFY_TOPIC=tether
NTFY_TOKEN=tk_...
TETHER_URL=https://tether.example.com
NTFY_REPLY_TOPIC=tether-reply   # optional: answer buttons
NTFY_REPLY_TOKEN=tk_...         # a token that can only write to NTFY_REPLY_TOPIC
```

No file means no pushes. Settings → Notifications → Phone alerts turns them off and on for every session without touching the file. The push is sent from a detached process, so a slow ntfy server never holds up Claude.

With a reply topic set, alerts carry answer buttons: **Approve**, **Always** *(when the prompt offers "don't ask again")* and **Deny** for permission prompts and plan approvals, or the first two options of a single question plus a button that opens the session to type your own. A tap makes the ntfy app post a signed reply to the reply topic, and `tether serve` reads that topic over its own outbound connection, so nothing has to reach tether from the phone. A reply is HMAC-signed with a key kept in tether's state directory and names the session, the waiting tool call and the option; tether acts on it only if that same call is still waiting with that same option, and then sends a quiet alert saying whether it went through. Give `NTFY_TOKEN` read access to the reply topic, and keep `NTFY_REPLY_TOKEN` write-only since it travels inside every alert.

## Server voice

Car mode can speak in a voice made on the server instead of the phone's own: any OpenAI-compatible speech endpoint *(OpenAI, or a local server such as [Kokoro-FastAPI](https://github.com/remsky/Kokoro-FastAPI) or [LocalAI](https://localai.io))*, or [ElevenLabs](https://elevenlabs.io). Configure it in `~/.config/tether/tts.env` *(mode 600)*:

```sh
TTS_PROVIDER=openai                 # openai (default) or elevenlabs
TTS_URL=http://127.0.0.1:8880/v1    # default: https://api.openai.com/v1, or https://api.elevenlabs.io/v1
TTS_KEY=sk-...                      # optional for a local server
TTS_MODEL=kokoro                    # default: tts-1, or eleven_flash_v2_5
TTS_VOICE=af_heart                  # the voice name, or the ElevenLabs voice ID
TTS_NAME=Heart                      # optional: the name shown in Settings
```

It then shows up in Settings → Car mode → Voice as "*name* (server)". tether asks the endpoint for MP3 and plays it on the phone, so the key never leaves the server; each text is kept in `~/.local/state/tether/voice/` *(the 1,000 most recently said)*, so a line is only made once. Turning car mode on makes the common lines, like permission prompts, ahead of time. Voice models often come out quiet, so when `ffmpeg` is installed each clip is raised to about -15 LUFS, with its peaks limited. If the server voice fails, the phone's voice says it instead. The file is read on every request, so changes need no restart.

## Server transcription

The car mode mic falls back to a transcription server when the browser's own recognition fails: any OpenAI-compatible endpoint * *(OpenAI, or a local Whisper server such as [LocalAI](https://localai.io))*. Configure it in `~/.config/tether/stt.env` *(mode 600)*:

```sh
STT_URL=http://127.0.0.1:8000/v1    # default: https://api.openai.com/v1
STT_KEY=sk-...                      # optional for a local server
STT_MODEL=whisper-1                 # default: whisper-1
```

The phone records what you say and tether sends it on *(10 MB at most)*, so the key never leaves the server. The words appear once you stop talking. The file is read on every request, so changes need no restart.

## Tests

```sh
go test ./...
```

Unit and integration tests, including a real tmux server on a private socket.

```sh
python3 -m venv .venv && .venv/bin/pip install -r tests/requirements.txt && .venv/bin/playwright install webkit
TETHER_URL=https://tether.example.com .venv/bin/python tests/e2e.py
```

End-to-end test in WebKit with an iPhone profile: starts a throwaway session, drives the chat view through markdown, grouped tool calls, a tabbed question card, a permission card *(needs an `ask` rule for `git push`)*, an inline image and the unread markers, then kills the session. It talks to real Claude, so it uses a little of your plan.

## Security

- On a TCP port, requests with an unknown `Host` header are rejected, which blocks DNS rebinding. IP literals, `localhost` and this machine's hostname are allowed. On the Unix socket the HTTPS proxy's certificate already pins the name, so the host it forwards is trusted.
- WebSocket upgrades and `POST` requests must come from the same origin, so another page open in your browser cannot drive a session.
- Strict Content Security Policy, no third-party assets, session names and ids are validated, and tmux is always run without a shell.
- Sessions get a cleaned environment: the parent's tmux, Claude Code and `GPG_TTY` variables are dropped so they do not leak into the new session.

## Files

| Path                                | Purpose                                                                  |
|-------------------------------------|--------------------------------------------------------------------------|
| `~/.local/state/tether/tether.sock` | the web UI's socket, mode 600, behind your HTTPS proxy                   |
| `~/.local/state/tether/tmux.conf`   | config for the tether tmux server, written from the embedded copy        |
| `~/.local/state/tether/sessions/`   | per-session state written by the hooks                                   |
| `~/.local/state/tether/uploads/`    | files attached from the web UI, removed after 7 days or with the session |
| `~/.local/state/tether/webuse/`     | when each session was last used from the web UI, for push alerts         |
| `~/.local/state/tether/seen/`       | last touch, scroll or key in each session's chat view, for time trackers |
| `~/.local/state/tether/rename/`     | renames waiting for Claude to finish its turn                            |
| `~/.claude/projects/*/*.jsonl`      | Claude Code transcripts, read for the recent list and the chat           |
| `~/.local/state/tether/limits.json` | plan usage recorded by `tether limits`, shown on the home screen         |
| `~/.local/state/tether/context/`    | context window use per session, recorded by `tether limits`              |
| `~/.config/tether/ntfy.env`         | ntfy server, topic, token and tap link for push alerts                   |
| `~/.config/tether/tts.env`          | optional server voice for car mode                                       |
| `~/.config/tether/voice-style.md`  | optional speaking style for car mode's summaries                         |
| `~/.config/tether/stt.env`          | optional transcription server for car mode's mic                         |
| `~/.config/tether/pin`              | the PIN's salted hash, written by `tether pin`                           |
| `~/.local/state/tether/voice/`      | server voice clips, the 1,000 most recently said                         |
| `~/.local/state/tether/push-off`    | there while phone alerts are turned off in Settings                      |

## Credits

- [xterm.js](https://github.com/xtermjs/xterm.js) *(MIT)*
- [marked](https://github.com/markedjs/marked) *(MIT)*, [DOMPurify](https://github.com/cure53/DOMPurify) *(Apache-2.0 / MPL-2.0)* and [highlight.js](https://github.com/highlightjs/highlight.js) *(BSD-3-Clause)*
- [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) *(SIL Open Font License)*
- [Unbounded](https://github.com/googlefonts/unbounded) *(SIL Open Font License; Bold, cut down to the letters of the title)*

---

###### Mirrors: [SuperNETs](https://git.supernets.org/acidvegas/) • [GitHub](https://github.com/acidvegas/) • [GitLab](https://gitlab.com/acidvegas/) • [Codeberg](https://codeberg.org/acidvegas/)

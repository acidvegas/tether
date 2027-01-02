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
	<img src="docs/img/home.webp" width="30%" alt="Session list">
	&nbsp;
	<img src="docs/img/approval.webp" width="30%" alt="Permission prompt">
	&nbsp;
	<img src="docs/img/files.webp" width="30%" alt="File browser">
</p>

<p align="center">
	<img src="docs/img/desktop.webp" width="94%" alt="A question from Claude on the desktop">
</p>

<p align="center">
	<img src="docs/img/themes.webp" width="94%" alt="Six of the themes">
</p>

Every interactive Claude Code session runs inside its own tmux session, and a small web UI lists them so you can follow, answer and steer them from any browser, including your phone. Claude keeps running in tmux the whole time, so you can pick the same session back up from a terminal.

**Website and full docs: [tether.acid.vegas](https://tether.acid.vegas/)**

## Features

- **Live session list** sorted by what needs you, with your plan usage.
- **Tap-to-answer cards** for permission prompts, plan approvals and Claude's questions.
- **Chat view** built from the transcript, with markdown, diffs, folded tool calls and the pictures Claude puts in its replies.
- **Full terminal** in the browser when you need it.
- **File browser** with highlighted code, pictures, and diffs of what isn't committed yet.
- **Car mode** reads replies and prompts out loud and takes spoken answers.
- **Hands-free car mode** on Android Chromium: headset double-press to talk, silence or a second press to send, tone cues.
- **Model, effort and ultracode per chat**, switched from the chat header with warnings about cost and interruptions first.
- **Rewind**: go back to one of your messages, undoing the chat, Claude's file changes or both.
- **To-do list and subagents**: see how far Claude is, and tap a subagent to watch what it's doing.
- **Permission modes**, like plan mode, switched from the menu.
- **Side questions** (`/btw`) answered in their own window, without interrupting Claude.
- **Autocomplete** for slash commands (built-ins, skills, plugins) and for your project's files with `@`.
- **Phone alerts** over ntfy when Claude needs you, finishes or stops on an error, with Approve and Deny buttons on the notification. Finished turns are quieter than the rest.
- **App icon shortcuts**: long-press the installed app's icon for a new session or the one waiting on you.
- **Share into a session** from other apps (Android WebAPK installs): the text lands in the message box, never sent for you.
- **Turn edits**: a folded card of the files a turn changed, each opening its diff, and "Ask about this line" from a diff.
- **[Qwen Code](https://tether.acid.vegas/docs.html#qwen)** sessions next to your Claude ones, with the same chat, cards and alerts.
- **25 themes**, for the whole app or a different one per session.
- **Passkeys**: sign in with Face ID, a fingerprint or a YubiKey, or just a PIN.
- **Private by default**: one self-hosted binary that only your own computer can reach until you say otherwise, nothing from a CDN.

## Install

You need Linux, macOS or [Windows with WSL](https://tether.acid.vegas/docs.html#windows), tmux 3.4 or newer and Claude Code. Then:

```sh
curl -fsSL https://tether.acid.vegas/install.sh | sh
```

It downloads the latest release, checks it, shows what it will do and asks first: copy `tether` to `~/.local/bin`, run the web UI from boot, and add the [Claude Code hooks](https://tether.acid.vegas/docs.html#hooks). Then open [http://127.0.0.1:3000](http://127.0.0.1:3000) and go to Settings for voices, speech to text and phone alerts. `tether update` gets new versions, and `tether uninstall` takes it all out again.

Binaries are on the [releases page](https://github.com/acidvegas/tether/releases/latest) too. To build it yourself: `go build -o tether ./cmd/tether && ./tether install`

## Setup

- **From your phone**: install [Tailscale](https://tailscale.com) on both, run `tailscale serve --bg 3000` on the computer and open the address it prints. The [phone guide](https://tether.acid.vegas/docs.html#phone) goes step by step. Anyone who can reach Tether can type into its open sessions, so set a PIN with `tether pin`, or a passkey, if others can.
- **From a terminal**: `tether install` offers to set up `claude` and `codex` for zsh and bash. With the wrappers enabled, typing either command starts a session in Tether's tmux server. `claude --resume` and `codex resume` open the agent's resume flow.

Everything else *(car mode voices, phone alerts, commands, security, [troubleshooting](https://tether.acid.vegas/docs.html#trouble))* is in the [docs](https://tether.acid.vegas/docs.html).

## Qwen Code and Codex

Tether lists its live Claude Code, Qwen Code and Codex tmux sessions together. Install the agent on the host, then choose it in **New session** or run `tether qwen` or `tether codex` from a project directory. Each session has a web chat and a terminal view, and you can also attach from a local terminal with `tether attach <name>`.

For Codex, sign in on the host with `codex login`. Use **Recent** to resume a conversation from Tether, `codex resume` to pick one in the terminal, or `codex resume --last` to resume the latest. When the selected conversation is already open in Tether, the terminal attaches to it. Use `tether codex resume` if you skipped the shell wrapper. See the [Qwen Code](https://tether.acid.vegas/docs.html#qwen) and [Codex](https://tether.acid.vegas/docs.html#codex) setup notes.

## Keyboard shortcuts

Outside a text box, Esc stops Claude and Shift+Delete asks to end the session *(Shift+delete on a Mac keyboard)*. N starts a new session from the home screen, H goes back to it, 1-9 pick an option on a prompt card, and the arrow keys switch sessions. The message box has the cursor when a session opens: Tab leaves it and Enter goes back in. On the home screen, Up/Down pick a session and Enter opens it. You can [change any of them](https://tether.acid.vegas/docs.html#hotkeys).

Typing `/` in the message box lists slash commands: the arrows move, Enter or Tab picks and Esc closes the list. While it's open those keys are its own, so Esc doesn't stop Claude.

On a Mac, Firefox leaves full screen when you press Esc. To keep it in full screen, open `about:config` and set `browser.fullscreen.exit_on_escape` to `false`.

## Credits

- [xterm.js](https://github.com/xtermjs/xterm.js) *(MIT)*
- [marked](https://github.com/markedjs/marked) *(MIT)*, [DOMPurify](https://github.com/cure53/DOMPurify) *(Apache-2.0 / MPL-2.0)* and [highlight.js](https://github.com/highlightjs/highlight.js) *(BSD-3-Clause)*
- [Material Icon Theme](https://github.com/material-extensions/vscode-material-icon-theme) *(MIT; some of its file icons)*
- [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) *(SIL Open Font License)*
- [Unbounded](https://github.com/googlefonts/unbounded) *(SIL Open Font License; Bold, cut down to the letters of the title)*

---

###### Mirrors: [SuperNETs](https://git.supernets.org/acidvegas/) • [GitHub](https://github.com/acidvegas/) • [GitLab](https://gitlab.com/acidvegas/) • [Codeberg](https://codeberg.org/acidvegas/)

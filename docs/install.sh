#!/bin/sh
# tether - Developed by acidvegas in POSIX Shell (https://github.com/acidvegas)
# docs/install.sh
#
# Downloads the newest release for this machine, checks it and runs its installer, which says what it
# will do and asks first:
#
#     curl -fsSL https://tether.acid.vegas/install.sh | sh
#
# Options go to the installer:
#
#     curl -fsSL https://tether.acid.vegas/install.sh | sh -s -- -listen unix:$HOME/.local/state/tether/tether.sock

set -eu

fail() {
	echo "tether: $1" >&2
	exit 1
}

# In a function, so a download cut off halfway runs nothing
main() {
	case "$(uname -s)" in
		Linux)  os=linux ;;
		Darwin) os=darwin ;;
		*)      fail "there's no download for $(uname -s). On Windows, run this inside WSL: https://tether.acid.vegas/docs.html#windows" ;;
	esac
	case "$(uname -m)" in
		x86_64 | amd64)  arch=amd64 ;;
		aarch64 | arm64) arch=arm64 ;;
		*)               fail "there's no download for $(uname -m): build it with Go instead, see https://tether.acid.vegas/docs.html#install" ;;
	esac
	command -v curl   >/dev/null || fail 'curl is missing'
	command -v tmux   >/dev/null || fail 'tmux is missing: install it first, like "sudo apt install tmux" or "brew install tmux"'
	command -v claude >/dev/null || [ -x "$HOME/.local/bin/claude" ] || fail 'Claude Code is missing: get it from https://claude.com/claude-code first'

	url="https://github.com/acidvegas/tether/releases/latest/download"
	file="tether-$os-$arch"
	dir=$(mktemp -d)
	trap 'rm -rf "$dir"' EXIT
	trap 'exit 1' HUP INT TERM

	echo "Downloading tether for $os on $arch..."
	curl -fsSL -o "$dir/$file" "$url/$file"
	curl -fsSL -o "$dir/SHA256SUMS" "$url/SHA256SUMS"
	want=$(awk -v f="$file" '$2 == f { print $1 }' "$dir/SHA256SUMS")
	if command -v sha256sum >/dev/null; then
		got=$(sha256sum "$dir/$file")
	else
		got=$(shasum -a 256 "$dir/$file")
	fi
	[ -n "$want" ] && [ "${got%% *}" = "$want" ] || fail "the download doesn't match its checksum, try again"
	chmod +x "$dir/$file"

	# the script itself comes in on stdin: the installer's questions need the terminal
	if (: </dev/tty) 2>/dev/null; then
		"$dir/$file" install "$@" </dev/tty
	else
		"$dir/$file" install "$@"
	fi
}

main "$@"

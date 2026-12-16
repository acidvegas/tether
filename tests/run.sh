#!/bin/bash
# tether - Developed by acidvegas in Bash (https://github.com/acidvegas)
# tests/run.sh

# Runs offline.py, setting up its Python venv and browser the first time.
set -e
cd "$(dirname "$0")/.."

for cmd in go python3 tmux claude; do
	command -v "$cmd" > /dev/null || { echo "$cmd is not installed"; exit 1; }
done

[ -x .venv/bin/python ] || python3 -m venv .venv
.venv/bin/pip install --quiet --disable-pip-version-check -r tests/requirements.txt
.venv/bin/playwright install webkit > /dev/null

exec .venv/bin/python -B tests/offline.py "$@"

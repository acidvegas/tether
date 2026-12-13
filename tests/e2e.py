#!/usr/bin/env python3
# tether - Developed by acidvegas in Python (https://github.com/acidvegas)
# tests/e2e.py

'''
End-to-end test of the tether web UI against a real Claude session, in WebKit with an iPhone profile.

It starts a throwaway tether session, drives it through the chat view and checks each feature:
markdown, grouped tool calls with previews and highlighting, tabbed question cards, a permission
card, inline images and unread markers. It talks to real Claude, so it costs a little usage.

    python3 -m venv .venv && .venv/bin/pip install -r tests/requirements.txt && .venv/bin/playwright install webkit
    TETHER_URL=https://tether.example.com .venv/bin/python tests/e2e.py
'''

import asyncio
import json
import os
import subprocess
import sys
import tempfile

from playwright.async_api import async_playwright

# tether serves on a private socket behind an HTTPS proxy, so the test needs the HTTPS address
BASE = os.environ.get('TETHER_URL', '').rstrip('/')
if not BASE:
	sys.exit('set TETHER_URL to the web UI address, e.g. https://tether.example.com')
REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
STATE_DIR = os.path.expanduser('~/.local/state/tether/sessions')
results = []


def check(name: str, ok: bool, detail=''):
	'''Record and print one result.

	:param name: what was checked
	:param ok: whether it passed
	:param detail: shown with the result
	'''

	results.append(bool(ok))
	print(f'{"PASS" if ok else "FAIL"}  {name}  {detail}')


def tmux(*args: str) -> str:
	'''Run a tmux command on the tether server and return its output.'''

	return subprocess.run(['tmux', '-L', 'tether', *args], capture_output=True, text=True).stdout


def state(name: str) -> str:
	'''Return what the hooks last recorded for a session.'''

	try:
		with open(os.path.join(STATE_DIR, name + '.json')) as f:
			return json.load(f).get('state', '')
	except (OSError, ValueError):
		return ''


async def wait_state(page, name: str, want: str, secs: int = 150) -> bool:
	'''Wait until the session reaches a state.'''

	for _ in range(secs):
		await page.wait_for_timeout(1000)
		if state(name) == want:
			return True
	return False


def start_session() -> str:
	'''Start a throwaway claude session in this repo (no skip-permissions flag) and answer the folder trust prompt if shown.'''

	env = {k: v for k, v in os.environ.items() if k != 'TETHER_SESSION'}
	env['TETHER'] = '0'
	name = subprocess.run([os.path.expanduser('~/.local/bin/tether'), 'run'], cwd=REPO, env=env, stdin=subprocess.DEVNULL, capture_output=True, text=True).stdout.strip()
	subprocess.run(['sleep', '5'])
	if 'trust this folder' in tmux('capture-pane', '-p', '-t', f'={name}:'):
		tmux('send-keys', '-t', f'={name}:', 'Down')
		subprocess.run(['sleep', '0.4'])
		tmux('send-keys', '-t', f'={name}:', 'Enter')
	for _ in range(15):
		subprocess.run(['sleep', '2'])
		if state(name):
			break
	return name


async def send(page, text: str):
	'''Send a message through the compose box.'''

	await page.fill('#compose-input', text)
	await page.click('#compose button[type=submit]')


async def run(name: str, scratch: str):
	async with async_playwright() as p:
		browser = await p.webkit.launch()
		ctx = await browser.new_context(**p.devices['iPhone 14'])
		page = await ctx.new_page()
		errors = []
		page.on('pageerror', lambda e: errors.append(str(e)))

		await page.goto(BASE + '/')
		await page.wait_for_timeout(2500)
		dot = await page.evaluate(f"""(() => {{ const c = document.querySelector('.row[data-name="{name}"]'); return c ? !c.querySelector('.unread').hidden : null; }})()""")
		check('no unread count before Claude has replied', dot is False)

		await page.goto(f'{BASE}/#/s/{name}')
		await page.wait_for_timeout(2500)
		check('session opens in chat mode', await page.evaluate("document.getElementById('view').dataset.mode") == 'chat')

		# markdown reply
		await send(page, 'Reply with: a heading "Fruits", a bullet list of 3 fruits, and a fenced python code block printing hi. No tools.')
		await wait_state(page, name, 'working', 20)
		await wait_state(page, name, 'idle')
		await page.wait_for_timeout(3500)
		md = await page.evaluate("""() => { const m = [...document.querySelectorAll('.msg-ai')].pop();
			return { h: !!m?.querySelector('h1,h2,h3'), li: m?.querySelectorAll('li').length, hl: !!m?.querySelector('pre code span'), copy: !!m?.querySelector('.copy-btn'), time: !!m?.querySelector('.msg-time')?.textContent }; }""")
		check('markdown: heading, list, highlighted code, copy button, timestamp', md['h'] and md['li'] == 3 and md['hl'] and md['copy'] and md['time'], md)

		# grouped tool calls with previews and highlighting
		out_file = os.path.join(scratch, 'e2e_written.py')
		await send(page, f'Think briefly, then: 1) run the bash command: seq 1 20  2) use the Write tool to write {out_file} with a 12-line python script with a function and a loop. Then reply "done".')
		await wait_state(page, name, 'working', 20)
		await wait_state(page, name, 'idle')
		await page.wait_for_timeout(3500)
		# the shell command folds into the group; the written file shows as its own open card below it
		grp = await page.evaluate("""() => { const g = [...document.querySelectorAll('.group')].pop(); const w = [...document.querySelectorAll('.edit-card')].pop();
			return { summary: g?.querySelector('.group-label').textContent, open: g?.open, toolsClosed: [...(g?.querySelectorAll('.tool-item') || [])].every((t) => !t.open), think: g?.querySelectorAll('.think-line').length,
			         more: g?.querySelectorAll('.pv-more').length, outHl: g?.querySelector('.tool-out pre code')?.querySelectorAll('span').length,
			         card: w?.querySelector('.tool-name')?.textContent, fileHl: w?.querySelector('pre code')?.querySelectorAll('span').length }; }""")
		ok = bool(grp['summary']) and 'shell command' in grp['summary'] and not grp['open'] and grp['toolsClosed'] and grp['more'] >= 1 and grp['outHl'] and grp['card'] == 'Write' and grp['fileHl']
		check('group: summary line, folded after reply, tool calls folded, bash output highlighted; written file as a highlighted card', ok, grp)

		# tabbed question card with free text on a multi-select
		await send(page, 'Use AskUserQuestion once with TWO questions: Q1 header "Color" question "Pick a color" single-select options Red, Blue. Q2 header "Pets" question "Pick pets" multiSelect true options Cat, Dog. Then reply with one line repeating my answers.')
		await wait_state(page, name, 'waiting')
		await page.wait_for_timeout(2500)
		card = page.locator('.ask:not(.done)').last
		tabs = await card.locator('.ask-tab').all_inner_texts()
		await card.locator('.ask-opt', has_text='Blue').click()
		await card.locator('.ask-opt', has_text='Cat').click()
		await card.locator('.ask-other').fill('Axolotl')
		await card.locator('button', has_text='Next').click()
		await card.locator('button', has_text='Submit').click()
		await wait_state(page, name, 'idle')
		await page.wait_for_timeout(3500)
		answer = await page.evaluate("[...document.querySelectorAll('.ask')].pop().querySelector('.ask-answer')?.textContent || ''")
		check('question tabs + free text answered', len(tabs) == 3 and '"Pick a color"="Blue"' in answer and 'Cat, Axolotl' in answer, answer[:90])

		# permission card: an "ask" rule (git push) in a repo with no remote, answered No
		push_repo = os.path.join(scratch, 'pushprobe')
		subprocess.run(['git', 'init', '-q', push_repo])
		await send(page, f'Run exactly this one command with the Bash tool and nothing else: cd {push_repo} && git push')
		if await wait_state(page, name, 'waiting', 60):
			await page.wait_for_timeout(3000)
			opts = await page.locator('#chat-status .ask-opt').all_inner_texts()
			if 'No' in opts:
				await page.locator('#chat-status .ask-opt', has_text='No').click()
				await page.wait_for_timeout(4000)
			gone = await page.evaluate("!document.querySelector('#chat-status .ask')")
			check('permission card shown and answered', 'Yes' in opts and 'No' in opts and gone, opts)
		else:
			check('permission card shown and answered', False, 'no permission prompt (is there an ask rule for git push?)')
		await wait_state(page, name, 'idle', 60)

		# image preview
		icon = os.path.join(REPO, 'cmd', 'tether', 'assets', 'web', 'icons', 'icon-192.png')
		await send(page, f'Use the Read tool to read the image {icon}, then reply with one short sentence.')
		await wait_state(page, name, 'working', 20)
		await wait_state(page, name, 'idle')
		await page.wait_for_timeout(3000)
		await page.click('.group:last-of-type > summary')
		await page.wait_for_timeout(1500)
		img = await page.evaluate("(() => { const i = [...document.querySelectorAll('.chat-img img')].pop(); return i ? i.complete && i.naturalWidth > 0 : false; })()")
		check('image shown inline', img)

		await page.goto(BASE + '/')
		await page.wait_for_timeout(2500)
		dot = await page.evaluate(f"""(() => {{ const c = document.querySelector('.row[data-name="{name}"]'); return c ? !c.querySelector('.unread').hidden : null; }})()""")
		check('unread count cleared after opening the session', dot is False)

		fresh = await (await browser.new_context(**p.devices['iPhone 14'])).new_page()
		await fresh.goto(BASE + '/')
		await fresh.wait_for_timeout(2500)
		count = await fresh.evaluate(f"""(() => {{ const u = document.querySelector('.row[data-name="{name}"] .unread'); return u && !u.hidden ? u.textContent : null; }})()""")
		check('unread count of Claude\'s replies on a device that never opened the session', bool(count) and count.rstrip('+').isdigit() and int(count.rstrip('+')) > 0, count)
		check('no page errors', not errors, errors)
		await browser.close()


def main():
	name = start_session()
	if not name:
		sys.exit('could not start a session')
	print(f'session {name}')
	with tempfile.TemporaryDirectory() as scratch:
		try:
			asyncio.run(run(name, scratch))
		finally:
			subprocess.run([os.path.expanduser('~/.local/bin/tether'), 'kill', name])
	print(f'{sum(results)}/{len(results)} passed')
	sys.exit(0 if all(results) else 1)


if __name__ == '__main__':
	main()

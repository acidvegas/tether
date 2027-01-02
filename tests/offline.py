#!/usr/bin/env python3
# tether - Developed by acidvegas in Python (https://github.com/acidvegas)
# tests/offline.py

'''
Checks that tether still understands Claude Code's screen, with the Claude Code installed here and a fake API.

Run it after a Claude Code update: tether reads prompts, the status line and the sign-in menu off the screen, so new wording can
break it. It builds tether, runs it with its own home folder and tmux server, and needs no Claude login, so it costs no usage.

    ./tests/run.sh              every check
    ./tests/run.sh retry login  only the ones named
'''

import asyncio
import json
import os
import re
import shutil
import sys
import tempfile
import time
import urllib.error
import urllib.request

try:
	from playwright.async_api import Page, async_playwright
except ImportError:
	sys.exit('missing playwright: run tests/run.sh, which installs it')

from fake_api import FakeAPI


API_PORT = int(os.environ.get('TEST_API_PORT', 20002))
GLASSES  = int(os.environ.get('TEST_GLASSES_PORT', 20003))
PORT     = int(os.environ.get('TEST_PORT', 20001))
REPO     = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SOCKET   = 'tether-offline-test'


class Bench:
	'''A throwaway tether, Claude Code and browser page for the checks to use.'''

	def __init__(self, api: FakeAPI, page: Page, root: str, env: dict):
		'''
		Keep what the checks need.

		:param api: The fake API.
		:param page: The browser page, as a phone.
		:param root: The temporary folder everything lives in.
		:param env: The environment tether runs in.
		'''

		self.api  = api
		self.env  = env
		self.name = ''
		self.page = page
		self.root = root


	async def card(self, text: str, seconds: float = 15) -> str:
		'''
		Wait for a prompt card and return what it says.

		:param text: Words the card has to have.
		:param seconds: How long to wait.
		'''

		return await self.until(lambda: self.status(), lambda found: text.lower() in found.lower(), seconds, f'a card with "{text}"')


	async def home(self):
		'''Leave the session, so its alerts go to the phone.'''

		await self.page.evaluate("location.hash = ''")


	async def idle(self, seconds: float = 30):
		'''
		Wait until Claude is done and nothing is asked.

		:param seconds: How long to wait.
		'''

		await self.until(lambda: self.page.inner_text('#view-state'), lambda state: state.startswith('idle'), seconds, 'the session to go idle')


	async def last(self, text: str, seconds: float = 20) -> str:
		'''
		Wait for Claude's last message to have some words, and return it with its style.

		:param text: Words it has to have.
		:param seconds: How long to wait.
		'''

		script = "(() => { const m = [...document.querySelectorAll('#chat-log > .msg-ai, #chat-log > .msg-user-wrap')].pop(); return m ? m.className + ': ' + (m.querySelector('.msg-body')?.textContent || '') : '' })()"
		return await self.until(lambda: self.page.evaluate(script), lambda found: text in found, seconds, f'a last message with "{text}"')


	async def open(self):
		'''Show the session.'''

		await self.page.evaluate('name => { location.hash = `#/s/${name}` }', self.name)
		await self.page.wait_for_selector('#compose-input')


	async def pick(self, label: str):
		'''
		Press a button of the card on screen.

		:param label: The button's words.
		'''

		await self.page.locator('#chat-status button', has_text=label).first.click()


	async def screen(self) -> str:
		'''Return what Claude Code's terminal shows.'''

		return await run('tmux', '-L', SOCKET, 'capture-pane', '-p', '-t', f'={self.name}:')


	async def send(self, text: str):
		'''
		Send a message from the chat.

		:param text: The message.
		'''

		await self.page.fill('#compose-input', text)
		await self.page.evaluate("$('compose').requestSubmit()")


	async def status(self) -> str:
		'''Return the line or card under the chat.'''

		return await self.page.evaluate("$('chat-status').hidden ? '' : $('chat-status').innerText")


	async def until(self, read: callable, done: callable, seconds: float, what: str) -> str:
		'''
		Read something over and over until it's as wanted.

		:param read: Coroutine function that reads it.
		:param done: Says whether what was read will do.
		:param seconds: How long to keep trying.
		:param what: What is waited for, for the error.
		'''

		end   = time.monotonic() + seconds
		found = ''
		while time.monotonic() < end:
			found = await read()
			if done(found):
				return found
			await asyncio.sleep(0.2)
		raise AssertionError(f'waited {seconds:g}s for {what}, found {found!r}')


class Glasses:
	'''The Even Realities app, as far as tether sees it.'''

	def __init__(self, token: str):
		'''
		Keep the token from the pairing code.

		:param token: The token.
		'''

		self.name  = ''
		self.seen  = 0 # the last message looked at
		self.token = token


	async def ask(self, path: str, **data) -> tuple:
		'''
		Send one request and return its status and what came back.

		:param path: The path, with its query.
		:param data: What to post; nothing makes it a GET.
		'''

		def fetch() -> tuple:
			request = urllib.request.Request(f'http://127.0.0.1:{GLASSES}{path}', data=json.dumps(data).encode() if data else None, headers={'Authorization': f'Bearer {self.token}', 'Content-Type': 'application/json'})
			try:
				with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(request, timeout=30) as response:
					return response.status, json.load(response)
			except urllib.error.HTTPError as error:
				return error.code, json.load(error)

		return await asyncio.to_thread(fetch)


	async def message(self, kind: str, seconds: float = 25) -> dict:
		'''
		Wait for the session's next message of a kind and return it.

		:param kind: Its type.
		:param seconds: How long to wait.
		'''

		end = time.monotonic() + seconds
		got = []
		while time.monotonic() < end:
			_, found = await self.ask(f'/api/messages?sessionId={self.name}&after={self.seen}')
			for message in found['messages']:
				self.seen = message['id']
				got.append(message)
				if message['type'] == kind:
					return message
			await asyncio.sleep(0.2)
		raise AssertionError(f'waited {seconds:g}s for {kind}, got {got}')


	async def send(self, text: str, **data):
		'''
		Send a message, starting a session when there is none yet.

		:param text: The message.
		:param data: More to post with it.
		'''

		if self.name:
			data['sessionId'] = self.name
		status, reply = await self.ask('/api/prompt', text=text, provider='claude', **data)
		assert status == 202, f'the message was refused: {status} {reply}'
		self.name = reply['sessionId']


async def check_activity(bench: Bench):
	'''The status line shows what Claude is doing right away, and for how long once Claude Code says so.'''

	bench.api.set(delay=25)
	await bench.send('take your time')
	await bench.until(bench.status, lambda found: '…' in found and not found.startswith('Working…'), 4, 'the status line')
	await bench.until(bench.status, lambda found: re.search(r'… \(\d+s\)', found), 24, 'the status line with its seconds')
	await bench.idle()


async def check_agent(bench: Bench):
	'''A subagent has its own card in the chat, which opens to what it's doing.'''

	bench.api.set(tool=('Agent', {'description': 'Count the files', 'prompt': 'count them all', 'subagent_type': 'general-purpose'}), delay=3)
	await bench.send('use an agent')
	card = bench.page.locator('#chat-log > .agent-card')
	await card.wait_for(timeout=15_000)
	bench.api.set(delay=3, text='There are 12.')
	assert 'running' in await card.get_attribute('class') and 'Count the files' in await card.inner_text(), 'the card does not say what runs'
	await card.click()
	log = bench.page.locator('#agent-log')
	await bench.until(lambda: log.inner_text(), lambda text: 'count them all' in text, 5, 'what the agent was asked')
	await bench.until(lambda: log.inner_text(), lambda text: 'There are 12.' in text, 15, 'what the agent said')
	await bench.until(lambda: bench.page.inner_text('#agent-sub'), lambda text: 'finished' in text, 10, 'the agent to be finished')
	await bench.page.click('#agent-close')
	await bench.until(lambda: card.get_attribute('class'), lambda found: 'running' not in found, 10, 'the card to stop')
	await bench.idle()


async def check_alerts(bench: Bench):
	'''The phone hears when Claude finishes, stops on an error or needs an answer.'''

	async def alert(title: str, text: str):
		'''
		Send a message, leave, and wait for the alert.

		:param title: How the alert's title has to end.
		:param text: Words it has to have.
		'''

		bench.api.alerts.clear()
		await bench.open()
		await bench.send('tell my phone')
		await asyncio.sleep(1)
		await bench.home()
		await bench.until(lambda: asyncio.sleep(0, json.dumps(bench.api.alerts, ensure_ascii=False)), lambda found: any(sent['title'].endswith(title) and text in sent['message'] for sent in bench.api.alerts), 25, f'an alert "{title}"')

	bench.api.set(delay=4)
	await alert('finished', 'Done.')
	bench.api.set('credit', delay=4)
	await alert('stopped', 'credit balance')
	bench.api.set(tool=('Bash', {'command': 'touch alerted', 'description': 'Make a file'}), delay=4)
	await alert('needs you', '')
	await bench.open()
	await bench.card('proceed')
	await bench.pick('Yes')


async def check_background(bench: Bench):
	'''A session with a shell still running doesn't count as idle.'''

	bench.api.set(tool=('Bash', {'command': 'sleep 300', 'description': 'Wait', 'run_in_background': True}))
	await bench.send('start it in the background')
	await bench.until(lambda: bench.page.inner_text('#view-state'), lambda state: '1 shell' in state, 20, 'the header to say "1 shell"')


async def check_connection(bench: Bench):
	'''A message whose answer is lost is sent once, and messages written without a connection go out in order, also after a reload.'''

	async def lose(route):
		'''
		Let the request through, lose its answer and the connection.

		:param route: The request.
		'''

		await bench.page.route('**/api/**', lambda route: route.abort()) # before it's tried again
		await route.fetch()
		await route.abort()

	async def late(route):
		'''
		Let the request through once the page has drawn the history, which has the first message.

		:param route: The request.
		'''

		await asyncio.sleep(2)
		await route.continue_()

	await bench.page.route('**/api/send', lose, times=1)
	await bench.send('the answer is lost')
	await bench.until(lambda: bench.page.inner_text('#chat-log'), lambda text: 'Waiting for connection' in text, 10, 'the message to wait')
	for text in ('written first', 'written second'):
		await bench.send(text)
	await bench.until(lambda: bench.page.inner_text('#chat-log'), lambda text: text.count('Waiting for connection') == 3, 10, 'all three messages to wait')
	await bench.page.unroute('**/api/**')
	await bench.page.route('**/api/send', late, times=1)
	await bench.page.reload()
	await bench.until(lambda: bench.page.evaluate('outbox().length'), lambda left: left == 0, 20, 'the messages to go out')
	await bench.last('Done.')
	await bench.idle()
	text = await bench.page.inner_text('#chat-log')
	assert [text.count(sent) for sent in ('the answer is lost', 'written first', 'written second')] == [1, 1, 1], f'lost or sent twice: {text!r}'
	assert text.index('written first') < text.index('written second'), 'out of order'


async def check_ended(bench: Bench):
	'''A new session in the same folder doesn't get the unsent message or draft of one that ended.'''

	folder = os.path.join(bench.root, 'work')
	first  = bench.name
	try:
		bench.name = ended = (await bench.page.evaluate('dir => api("/api/new", { dir })', folder))['name']
		await bench.open()
		await bench.until(bench.screen, lambda screen: '❯' in screen, 20, "Claude Code's message box")
		await bench.page.evaluate('name => api("/api/kill", { name })', ended)
		await bench.page.evaluate("""name => {
			saveOutbox([...outbox(), { id: newID(), name, text: 'meant for the old session', at: Date.now() }]);
			localStorage.setItem(draftKey(name), 'an old draft');
			flushOutbox();
		}""", ended)
		await bench.until(lambda: bench.page.evaluate("outbox().map((i) => i.failed || '').join()"), lambda failed: failed == 'the session has ended', 10, 'the message to be refused')
		bench.name = (await bench.page.evaluate('dir => api("/api/new", { dir })', folder))['name']
		await bench.open()
		await bench.until(bench.screen, lambda screen: '❯' in screen, 20, "Claude Code's message box")
		await bench.send('hello')
		await bench.last('Done.')
		text = await bench.page.inner_text('#chat-log')
		assert 'meant for the old session' not in text, f'the old message is in the new session: {text!r}'
		assert bench.name != ended, f'{ended} was used again'
		assert not await bench.page.evaluate('name => localStorage.getItem(draftKey(name))', bench.name), 'the old draft is in the new session'
		await bench.page.reload()
		await bench.until(lambda: bench.page.evaluate('outbox().length'), lambda left: left == 0, 10, 'the old message to be dropped')
		await bench.page.evaluate('name => api("/api/kill", { name })', bench.name)
	finally:
		bench.name = first


async def check_errors(bench: Bench):
	'''Errors that stop Claude show as one short red message.'''

	for mode, text in {'credit': 'credit balance is too low', 'refusal': 'safeguards blocked this message', 'too_long': 'too long for Claude'}.items():
		bench.api.set(mode)
		await bench.send(f'fail with {mode}')
		found = await bench.last(text)
		assert 'blocked' in found.split(':')[0], f'not red: {found}'
		await bench.idle()


async def check_mention(bench: Bench):
	'''An @word lists the files, and Claude Code reads the one picked, also with a space in its name.'''

	with open(os.path.join(bench.root, 'work', 'my notes.txt'), 'w') as file:
		file.write('the secret word is xylophone')
	bench.api.set()
	await bench.page.click('#compose-input')
	await bench.page.keyboard.type('look at @notes')
	await bench.page.locator('#cmd-list .cmd-row', has_text='my notes.txt').click(timeout=5_000)
	assert await bench.page.input_value('#compose-input') == 'look at @"my notes.txt" ', 'the file is not in the message'
	await bench.page.evaluate("$('compose').requestSubmit()")
	await bench.last('Done.')
	await bench.idle()
	assert 'xylophone' in bench.api.asked, 'Claude Code did not read the file'


async def check_mode(bench: Bench):
	'''The menu switches the permission mode, and says when the session doesn't have one.'''

	async def switch(label: str):
		'''
		Pick a mode from the menu.

		:param label: Its name.
		'''

		await bench.page.click('#menu-btn')
		await bench.page.click('#perm-item')
		await bench.page.locator('#perm-opts .ask-opt').filter(has_text=re.compile(f'^{label}')).click()

	await switch('Plan')
	await bench.page.locator('#perm-chip', has_text='Plan').wait_for(timeout=10_000)
	assert 'plan mode on' in await bench.screen(), 'Claude Code is not in plan mode'
	await switch('Bypass')
	await bench.until(lambda: bench.page.inner_text('#perm-err'), lambda text: "doesn't have that mode" in text, 15, 'the refusal')
	assert 'plan mode on' in await bench.screen(), 'a refused switch left it in another mode'
	await bench.page.click('#perm-close')
	await switch('Manual')
	await bench.page.locator('#perm-chip').wait_for(state='hidden', timeout=10_000)
	assert 'manual mode on' in await bench.screen(), 'Claude Code is not back in manual mode'


async def check_glasses(bench: Bench):
	'''Paired glasses start a session, read it, answer its prompts and questions, and stop it, until they are turned off.'''

	tether = os.path.join(bench.root, 'tether')
	folder = os.path.join(bench.root, 'glasses') # new to Claude Code, so it asks whether to trust it
	os.makedirs(folder)
	out    = await run(tether, 'glasses', '-listen', f'127.0.0.1:{GLASSES}', '-url', 'http://100.64.0.1:3457', env=bench.env)
	app    = Glasses(re.search(r'token\s+(\w+)', out)[1])
	assert (await Glasses('wrong').ask('/api/providers'))[0] == 401, 'a wrong token gets in'
	assert (await app.ask('/api/providers'))[1]['providers'] == [{'id': 'claude', 'displayName': 'Claude'}], 'Claude is not offered'

	await app.send('-hello from my glasses', cwd=folder)
	try:
		request = await app.message('user_question')
		assert (await app.ask('/api/question-response', sessionId=app.name, answer='Yes, I trust this folder', requestId=request['requestId']))[0] == 200, 'the folder could not be trusted'
		assert (await app.message('user_prompt'))['text'] == '-hello from my glasses', 'the first message came out different'
		assert (await app.message('text_delta'))['text'] == 'Done.', 'the reply is not there'
		result = await app.message('result')
		assert result['success'] and result['text'] == 'Done.', f'a wrong result: {result}'
		assert (await app.ask(f'/api/status?sessionId={app.name}'))[1]['state'] == 'idle', 'not idle after a turn'
		assert app.name in [session['id'] for session in (await app.ask('/api/sessions'))[1]['sessions']], 'the session is not listed'
		assert [said['text'] for said in (await app.ask(f'/api/sessions/{app.name}/history'))[1]['history']] == ['-hello from my glasses', 'Done.'], 'the history is wrong'

		for choice, there in {'allow': True, 'deny': False}.items():
			bench.api.set(tool=('Bash', {'command': f'touch glasses-{choice}', 'description': 'Make a file'}))
			await app.send(f'{choice} this')
			request = await app.message('permission_request', 10)
			assert request['toolName'] == 'Bash' and f'touch glasses-{choice}' in request['detail'], f'the prompt does not say what for: {request}'
			assert (await app.ask('/api/prompt', sessionId=app.name, text='1'))[0] == 409, 'a message went into the menu'
			assert (await app.ask('/api/permission-response', sessionId=app.name, decision=choice, requestId='stale'))[0] == 409, 'an answer to another prompt was taken'
			assert [option['key'] for option in request['options']] == ['allow', 'deny'], f'something can be allowed for good: {request}'
			assert (await app.ask('/api/permission-response', sessionId=app.name, decision='allowAlways', requestId=request['requestId']))[0] == 400, 'it was allowed for good'
			status, reply = await app.ask('/api/permission-response', sessionId=app.name, decision=choice, requestId=request['requestId'])
			assert status == 200, f'the answer was refused: {status} {reply}'
			await app.message('result')
			assert os.path.exists(os.path.join(folder, f'glasses-{choice}')) == there, f'{choice} did not do what it says'
		bench.api.set()
		await app.send('carry on') # the fake API calls no tool right after a refused one
		await app.message('result')

		colour = {'question': 'Which colour?', 'header': 'Colour', 'multiSelect': False, 'options': [{'label': 'Red', 'description': 'Warm'}, {'label': 'Blue', 'description': 'Cold'}]}
		tools  = {'question': 'Which tools?', 'header': 'Tools', 'multiSelect': True, 'options': [{'label': 'Saw', 'description': ''}, {'label': 'Axe', 'description': ''}]}
		for asked, answer, wanted in (([colour], {'Which colour?': 'Blue'}, ('Blue',)), ([colour], {'Colour': 'Green'}, ('Green',)), ([colour, tools], {'Which colour?': 'Red', 'Tools': 'Saw, Axe'}, ('Red', 'Saw', 'Axe'))):
			bench.api.set(tool=('AskUserQuestion', {'questions': asked}))
			await app.send('ask me')
			request = await app.message('user_question')
			assert [question['question'] for question in request['questions']] == [question['question'] for question in asked], f'wrong questions: {request}'
			status, reply = await app.ask('/api/question-response', sessionId=app.name, answer=json.dumps(answer), requestId=request['requestId'])
			assert status == 200, f'the answer was refused: {status} {reply}'
			await app.message('result')
			content = json.loads(bench.api.asked)['messages']
			assert all(text in json.dumps(content[-2:]) for text in wanted), f'Claude did not get {wanted}: {content[-2:]}'

		for _ in range(2): # manual, accept edits, plan
			await run('tmux', '-L', SOCKET, 'send-keys', '-t', f'={app.name}:', 'BTab')
			await asyncio.sleep(0.5)
		bench.api.set()
		await app.send('plan it')
		await app.message('result')
		plan = re.findall(r'/[\w/.-]+/plans/[\w-]+\.md', bench.api.asked)[-1] # where Claude Code wants the plan
		os.makedirs(os.path.dirname(plan), exist_ok=True)
		with open(plan, 'w') as file:
			file.write('1. Build a "shed"\n')
		bench.api.set(tool=('ExitPlanMode', {}))
		for answer in ('use bricks', 'Yes, manually approve edits'):
			await app.send('show me the plan')
			assert (await app.message('text_delta'))['text'].startswith('1. Build a "shed"'), 'the plan is not there'
			request = await app.message('user_question')
			assert not any('auto' in option['label'] for option in request['questions'][0]['options']), f'later edits can be allowed too: {request}'
			assert answer in [option['label'] for option in request['questions'][0]['options']] + ['use bricks'], f'the choices are wrong: {request}'
			status, reply = await app.ask('/api/question-response', sessionId=app.name, answer=answer, requestId=request['requestId'])
			assert status == 200, f'the answer was refused: {status} {reply}'
			await app.message('result')
			if answer == 'use bricks':
				assert answer in bench.api.asked, 'Claude did not get what to change'
				bench.api.set()
				await app.send('carry on')
				await app.message('result')
				bench.api.set(tool=('ExitPlanMode', {}))

		bench.api.set(delay=20)
		await app.send('take your time')
		await app.message('user_prompt')
		assert (await app.ask('/api/interrupt', sessionId=app.name))[0] == 200, 'it could not be stopped'
		assert not (await app.message('result', 10))['success'], 'a stopped turn counts as done'
		bench.api.set()
		await app.send('go on')
		assert (await app.message('user_prompt'))['text'] == 'go on', 'the stopped message was sent again'
		await app.message('result')

		first, bench.name = bench.name, app.name
		await bench.open()
		await bench.page.locator('#view-state', has_text='idle').wait_for(timeout=10_000)
		await bench.page.locator('#menu-btn').click()
		await bench.page.locator('#private-item', has_text='Hide from glasses').click()
		await bench.page.locator('.toast', has_text='Private').wait_for(timeout=5_000)
		named    = app.name
		sessions = (await app.ask('/api/sessions'))[1]['sessions']
		app.name = next(session['id'] for session in sessions if session['title'] == 'Private session')
		assert named not in json.dumps(sessions) and 'glasses' not in json.dumps(sessions), f'a private session has its name in the list: {sessions}'
		assert (await app.ask('/api/prompt', sessionId=app.name, text='hi'))[0] == 409, 'a private session takes a message'
		app.seen = 0
		await app.ask(f'/api/status?sessionId={app.name}')
		bench.api.set(tool=('Bash', {'command': 'touch very-secret', 'description': 'Make a secret file'}))
		await bench.send('a secret')
		assert 'needs you' in (await app.message('text_delta'))['text'], 'it does not say that Claude waits'
		assert (await app.ask(f'/api/status?sessionId={app.name}'))[1]['state'] == 'awaiting', 'it does not wait'
		assert (await app.ask('/api/permission-response', sessionId=app.name, decision='allow'))[0] == 409, 'a private prompt was answered'
		await bench.pick('Yes')
		assert 'has finished' in (await app.message('result'))['text'], 'it does not say that Claude has finished'
		said = json.dumps((await app.ask(f'/api/messages?sessionId={app.name}'))[1])
		assert 'secret' not in said and named not in said and 'Done.' not in said, f'a private session talks: {said}'
		app.name = named
		bench.name = first
		await bench.home()
	finally:
		await run('tmux', '-L', SOCKET, 'kill-session', '-t', f'={app.name}', check=False)
	await run(tether, 'glasses', '--off', env=bench.env)
	for _ in range(30):
		try:
			await app.ask('/health')
		except urllib.error.URLError:
			return
		await asyncio.sleep(0.2)
	raise AssertionError('it still answers after it was turned off')


async def check_joined(bench: Bench):
	'''Messages stay in order after Claude is stopped before it answers, which puts the message back in its box.'''

	async def stop(text: str, terminal: bool):
		'''
		Send a message and stop Claude before it answers.

		:param text: The message.
		:param terminal: Press Esc in the terminal instead of the X.
		'''

		bench.api.set(delay=60)
		await bench.send(text)
		await bench.page.locator('.status-stop').wait_for(timeout=15_000)
		await bench.until(bench.screen, lambda found: 'esc to interrupt' in found, 10, 'Claude to start')
		bench.api.set()
		if terminal:
			await run('tmux', '-L', SOCKET, 'send-keys', '-t', f'={bench.name}:', 'Escape')
			await bench.until(bench.screen, lambda found: text.split()[-1] in found.rpartition('❯')[2], 10, 'the message back in the box')
		else:
			await bench.page.locator('.status-stop').click()

	async def order(*texts: str):
		'''
		Send the messages and check they are the last ones in the chat, in that order.

		:param texts: The messages, the first as the chat should show it.
		'''

		script = "[...document.querySelectorAll('#chat-log > .msg-user-wrap')].map(w => w.querySelector('.msg-user').firstChild.textContent)"
		await bench.until(lambda: bench.page.evaluate(script), lambda found: found[-len(texts):] == list(texts) and found.count(texts[0]) == 1, 10, f'the messages in order: {texts}')

	await stop('drop one\nof two lines', False)
	await bench.send('sent at once') # while the box is still being cleared
	await bench.until(lambda: bench.page.evaluate("$('chat-log').innerText"), lambda found: 'Done.' in found.rpartition('sent at once')[2], 20, 'the answer')
	for text in ('second', 'third'):
		await bench.send(text)
		await bench.last('Done.')
		await bench.idle()
	await order('sent at once', 'second', 'third')
	assert 'drop one' not in bench.api.asked, 'Claude still has the stopped message'
	await stop('left behind', True)
	for text in ('+joined', 'fifth', 'sixth'):
		await bench.send(text)
		await bench.last('Done.')
		await bench.idle()
	await order('left behind+joined', 'fifth', 'sixth')


async def check_login(bench: Bench):
	'''The Sign in button opens Claude Code's sign-in menu as a card.'''

	await bench.page.locator('#chat-login button', has_text='Sign in').click()
	await bench.card('Select login method')
	await run('tmux', '-L', SOCKET, 'send-keys', '-t', f'={bench.name}:', 'Escape')
	await bench.idle()


async def check_permission(bench: Bench):
	'''A permission prompt shows as a card, right away and with the whole command, and its buttons work.'''

	bench.api.set(tool=('Bash', {'command': 'touch allowed', 'description': 'Make a file'}))
	await bench.send('make a file')
	found = await bench.card('proceed', 4) # Claude Code's own notice comes after 6 seconds: later means "esc to cancel" wasn't seen
	assert 'touch allowed' in found, f'the command is missing: {found!r}'
	await bench.home()
	await asyncio.sleep(1)
	await bench.open()
	await bench.page.locator('#chat-status .ask').wait_for(timeout=5_000) # still there when you leave the chat and come back
	await bench.pick('Yes')
	await bench.last('Done.')
	assert os.path.exists(os.path.join(bench.root, 'work', 'allowed')), "the command didn't run"


async def check_pictures(bench: Bench):
	'''A picture in a reply is drawn from its file, and one that isn't there says so.'''

	folder = os.path.join(bench.root, 'some pictures') # outside the session's folder
	os.makedirs(folder)
	shutil.copy(os.path.join(REPO, 'docs', 'img', 'themes.webp'), folder)
	bench.api.set(text=f'Here it is:\n\n![the themes](<{folder}/themes.webp>)\n\n![gone](/nowhere/gone.png)')
	await bench.send('show me a picture')
	picture = bench.page.locator('.msg-ai .chat-img img[alt="the themes"]')
	await picture.wait_for(timeout=20_000)
	await bench.page.wait_for_function('document.querySelector(\'.msg-ai img[alt="the themes"]\').naturalWidth > 0', timeout=10_000)
	await bench.page.locator('.msg-ai .chat-img-expired', has_text='picture not found').wait_for(timeout=10_000)
	await bench.idle()
	assert 'a chat page that draws pictures' in bench.api.asked, "Claude wasn't told it can send pictures"
	for path, status in {f'{folder}/themes.webp': 200, '/etc/passwd': 404, folder: 404}.items():
		found = await bench.page.evaluate('async ([name, path]) => (await fetch(`/api/image/file?${new URLSearchParams({ name, path })}`)).status', [bench.name, path])
		assert found == status, f'{path}: {found}'
	await picture.click()
	await bench.page.wait_for_function("!$('viewer').hidden && $('viewer-img').naturalWidth > 0", timeout=10_000)
	await bench.page.keyboard.press('Escape')


async def check_plugin(bench: Bench):
	'''The offer to install a language plugin shows as a card, and a message sent over it isn't lost.'''

	bench.api.set(tool=('Write', {'file_path': os.path.join(bench.root, 'work', 'main.go'), 'content': 'package main\n'}))
	await bench.send('write some Go')
	await bench.card('main.go')
	await bench.pick('Yes')
	await bench.card('Install this LSP plugin?')
	bench.api.set()
	await bench.send('sent over the prompt')
	await bench.last('Done.')


async def check_question(bench: Bench):
	'''A question from Claude shows as a card, and the answer reaches it.'''

	question = {'question': 'Which colour?', 'header': 'Colour', 'multiSelect': False, 'options': [{'label': 'Red', 'description': 'Warm'}, {'label': 'Blue', 'description': 'Cold'}]}
	bench.api.set(tool=('AskUserQuestion', {'questions': [question]}))
	await bench.send('ask me')
	card = bench.page.locator('#chat-log .ask:not(.done)')
	await card.locator('.ask-opt', has_text='Blue').click(timeout=15_000)
	if await card.locator('button', has_text='Submit').count():
		await card.locator('button', has_text='Submit').click()
	await bench.last('Done.')
	assert 'Blue' in await bench.page.locator('#chat-log .ask.done').last.inner_text(), "the card doesn't show the answer"
	await bench.idle()
	bench.api.set(tool=('AskUserQuestion', {'questions': [question, question | {'question': 'Which size?', 'header': 'Size'}]}))
	await bench.send('ask me two things')
	for answer in ('Green', 'Huge'): # typed, with Enter to go on
		await card.locator('.ask-other').fill(answer, timeout=15_000)
		await card.locator('.ask-other').press('Enter')
	await card.locator('button', has_text='Submit').click()
	await bench.until(lambda: bench.page.evaluate("[...document.querySelectorAll('#chat-log .ask.done')].pop().innerText"), lambda text: 'Green' in text and 'Huge' in text, 20, 'both typed answers')
	for pick, typed in (('Red', ''), ('', 'Neither')): # a lone question with several picks: no key may be left over in Claude's message box
		await bench.idle()
		bench.api.set(tool=('AskUserQuestion', {'questions': [question | {'multiSelect': True}]}))
		await bench.send(f'ask me for several {pick or typed}')
		if pick:
			await card.locator('.ask-opt', has_text=pick).click(timeout=15_000)
		else:
			await card.locator('.ask-other').fill(typed, timeout=15_000)
		await card.locator('button', has_text='Next').click()
		await card.locator('button', has_text='Submit').click()
		await bench.until(lambda: bench.page.evaluate("[...document.querySelectorAll('#chat-log .ask.done')].pop().innerText"), lambda text: (pick or typed) in text, 20, 'the answer')
		await bench.idle()
		await bench.send(f'after {pick or typed}')
		screen = await bench.until(bench.screen, lambda found: f'after {pick or typed}' in found, 10, 'the next message')
		assert f'1after {pick or typed}' not in screen, 'a key of the answer was left in the message box'


async def check_queue(bench: Bench):
	'''The last queued message has a button that sends all of them now, not once Claude's command is done.'''

	bench.api.set(tool=('Bash', {'command': 'sleep 300', 'description': 'Wait'}))
	await bench.send('run something long')
	await bench.until(bench.screen, lambda found: '$ sleep 300' in found.partition('run something long')[2], 20, 'the command to run')
	bench.api.set()
	for text in ('queued first', 'queued second'):
		await bench.send(text)
		await bench.page.locator('.msg-user-wrap.queued', has_text=text).locator('.send-now').wait_for(timeout=10_000)
	assert await bench.page.locator('.send-now').count() == 1, 'more than one button'
	await bench.page.locator('.send-now').click()
	await bench.until(lambda: bench.page.locator('.msg-user-wrap.queued, .send-now').count(), lambda left: left == 0, 15, 'both messages to go in')
	await bench.last('Done.')


async def check_retry(bench: Bench):
	'''The status line says Claude Code is trying again, and a short message says when it gives up.'''

	bench.api.set('overloaded')
	await bench.send('is anyone there')
	await bench.until(bench.status, lambda found: re.search(r'trying again \(\d+ of \d+\)', found), 20, 'the retry line')
	await bench.last('servers are overloaded', 40)


async def check_rewind(bench: Bench):
	'''Going back to a message undoes it and what followed, puts it in the message box, and can put files back.'''

	async def back(text: str, button: str):
		'''
		Go back to before a message.

		:param text: The message.
		:param button: What to undo.
		'''

		await bench.page.locator('#chat-log > .msg-user-wrap', has_text=text).last.locator('.msg-rewind').click()
		await bench.page.locator('#rewind-body button', has_text=button).click(timeout=20_000)
		await bench.page.locator('#rewind-dialog').wait_for(state='hidden', timeout=20_000)

	path = os.path.join(bench.root, 'work', 'undo.txt')
	bench.api.set()
	await bench.send('keep this one')
	await bench.last('Done.')
	await bench.idle()
	bench.api.set(tool=('Write', {'file_path': path, 'content': 'oops'}))
	await bench.send('make undo.txt')
	await bench.card('undo.txt')
	await bench.pick('Yes')
	await bench.idle()
	bench.api.set()
	await bench.send('and then this')
	await bench.last('Done.')
	await bench.idle()
	assert os.path.exists(path), 'the file was not made'
	await back('make undo.txt', 'Undo messages and file changes')
	assert not os.path.exists(path), 'the file is still there'
	assert await bench.page.input_value('#compose-input') == 'make undo.txt', 'the message is not back in the box'
	fold = bench.page.locator('#chat-log > .undone').last
	await bench.until(lambda: fold.inner_text(), lambda text: '2 messages undone' in text, 10, 'the undone messages to fold')
	await bench.send('something else')
	await bench.last('Done.')
	await bench.idle()
	assert 'keep this one' in bench.api.asked and 'and then this' not in bench.api.asked, 'Claude still has the undone messages'
	await bench.page.reload()
	await bench.open()
	await bench.until(lambda: fold.inner_text(), lambda text: '2 messages undone' in text, 10, 'the fold after a reload')


async def check_running(bench: Bench):
	'''A running command is open, also when the page is opened meanwhile, and can go on in the background.'''

	item = bench.page.locator('#chat-log .tool-item').last
	bench.api.set(tool=('Bash', {'command': 'sleep 60', 'description': 'Wait a moment'}))
	await bench.send('run something slow')
	await bench.page.wait_for_selector('#chat-log .tool-item.running[open]', timeout=15_000)
	await bench.page.reload()
	await bench.page.wait_for_selector('#chat-log .tool-item.running[open]', timeout=10_000)
	assert 'sleep 60' in await item.inner_text(), "the command isn't shown"
	await asyncio.sleep(3) # Claude Code offers the background after a moment
	await item.locator('.tool-bg').click()
	await bench.last('Done.', 15)
	assert await bench.page.locator('#chat-log .group[open]').count() == 0, "the turn's steps didn't fold"
	await bench.until(lambda: bench.page.inner_text('#view-state'), lambda state: 'shell' in state, 10, 'the header to count the shell')


async def check_fixes(bench: Bench):
	'''The buttons under an error send the message again, bring it back to edit, and switch the model for this session.'''

	fixes = bench.page.locator('#chat-log > .msg-ai.blocked:last-child .fixes')
	bench.api.set('credit')
	await bench.send('please work')
	await bench.last('credit balance')
	await bench.idle()
	bench.api.set()
	await fixes.locator('button', has_text='Try again').click()
	await bench.last('Done.')
	bench.api.set('refusal')
	await bench.send('a delicate matter')
	await bench.last('safeguards')
	await bench.idle()
	await fixes.locator('button', has_text='Edit message').click()
	assert await bench.page.input_value('#compose-input') == 'a delicate matter', 'the message is not back in the box'
	await fixes.locator('button', has_text='Switch model').click()
	await fixes.locator('button', has_text='Sonnet').click(timeout=15_000)
	await fixes.locator('button', has_text='Try again').wait_for(timeout=20_000)
	with open(os.path.join(bench.root, 'claude', 'settings.json')) as file:
		assert 'sonnet' not in file.read(), 'it became the default for new sessions'
	bench.api.set()
	await fixes.locator('button', has_text='Try again').click()
	await bench.last('Done.')
	assert 'sonnet' in bench.api.model, f'still asks {bench.api.model}'
	await bench.page.fill('#compose-input', '')


async def check_shells(bench: Bench):
	'''Background commands are listed with what they print, and Stop ends the one it's on, also while Claude works.'''

	for number in (71, 72, 73):
		bench.api.set(tool=('Bash', {'command': f'echo number {number}; sleep 3{number}', 'description': f'Nap {number}', 'run_in_background': True}))
		await bench.send(f'start {number}')
		await bench.last('Done.')
		await asyncio.sleep(1)
	await bench.page.locator('#view-state.background').click(timeout=10_000)
	rows = bench.page.locator('#shells .shell')
	row  = rows.filter(has_text='Nap 72')
	await bench.until(lambda: row.inner_text(), lambda text: 'number 72' in text, 10, 'what the command printed')
	await row.locator('.shell-stop').click()
	await row.wait_for(state='detached', timeout=15_000)
	assert await rows.filter(has_text='Nap 71').count() and await rows.filter(has_text='Nap 73').count(), 'it stopped another one'
	await bench.page.click('#shells-close')
	bench.api.set(delay=12)
	await bench.send('think')
	await asyncio.sleep(1)
	await run('tmux', '-L', SOCKET, 'send-keys', '-t', f'={bench.name}:', '-l', 'half a thought') # typed in the terminal
	await bench.page.click('#view-shells', timeout=10_000)
	await rows.filter(has_text='Nap 73').locator('.shell-stop').click()
	await rows.filter(has_text='Nap 73').wait_for(state='detached', timeout=15_000)
	await rows.filter(has_text='Nap 71').locator('.shell-stop').click()
	await rows.filter(has_text='Nap 71').wait_for(state='detached', timeout=15_000)
	await bench.page.click('#shells-close')
	await bench.last('Done.', 25) # stopping them didn't stop Claude
	await bench.until(bench.screen, lambda screen: '❯\xa0half a thought' in screen, 5, 'the text typed in the terminal to be back')
	await run('tmux', '-L', SOCKET, 'send-keys', '-t', f'={bench.name}:', 'C-u')


async def check_side(bench: Bench):
	'''/btw shows Claude's whole answer in its own window, also while Claude works, and leaves the chat alone.'''

	before = await bench.page.locator('#chat-log > *').count()
	bench.api.set(text='It is a **test**.\n\n- one\n- two')
	await bench.send('/btw what is this?')
	answer = bench.page.locator('#side-answer')
	await bench.until(lambda: answer.inner_html(), lambda html: '<strong>test</strong>' in html and '<li>two</li>' in html, 30, 'the answer')
	await bench.page.click('#side-close')
	assert await bench.page.locator('#chat-log > *').count() == before, 'it is in the chat'
	bench.api.set(delay=8)
	await bench.send('think for a while')
	await bench.page.locator('.status-stop').wait_for(timeout=10_000)
	bench.api.set(delay=8, text='Still busy.')
	await bench.page.click('#menu-btn')
	await bench.page.click('#side-item')
	await bench.page.fill('#side-input', 'how is it going? ' * 80) # long enough for Claude Code to fold
	await bench.page.click('#side-ask')
	await bench.until(lambda: answer.inner_text(), lambda text: 'Still busy.' in text, 40, 'the second answer')
	await bench.page.click('#side-close')
	await bench.idle()
	assert not await bench.page.locator('#chat-log > .interrupted:last-child').count(), 'it stopped Claude'


async def check_stop(bench: Bench):
	'''The X stops Claude, also with its terminal left scrolled up, and Esc in the terminal ends the spinner in the chat.'''

	async def work(text: str):
		'''
		Send a message and wait for Claude to run a command.

		:param text: The message.
		'''

		bench.api.set(tool=('Bash', {'command': 'sleep 300', 'description': 'Wait'}))
		await bench.send(text)
		await bench.until(bench.screen, lambda found: text in found and '$ sleep 300' in found.rpartition(text)[2] and 'esc to interrupt' in found, 20, 'the command to run')
		await bench.page.locator('.status-stop').wait_for()

	async def stopped(count: int):
		'''
		Wait for the chat to say Claude was stopped, without the spinner.

		:param count: How many times it has been by now.
		'''

		await bench.until(lambda: bench.page.locator('.interrupted').count(), lambda found: found == count, 5, 'the interrupt in the chat')
		await bench.idle(5)
		bench.api.set()
		await bench.send('carry on') # or the fake API takes the next message for the command's result
		await bench.last('Done.')
		await bench.idle()

	before = await bench.page.locator('.interrupted').count()
	await work('stop me while scrolled up')
	await run('tmux', '-L', SOCKET, 'copy-mode', '-t', f'={bench.name}:')
	await bench.page.locator('.status-stop').click()
	await stopped(before + 1)
	await work('stop me from the terminal')
	await run('tmux', '-L', SOCKET, 'send-keys', '-t', f'={bench.name}:', 'Escape')
	await stopped(before + 2)


async def check_todos(bench: Bench):
	'''Claude's to-do list shows above the message box, and goes once it's all done.'''

	for name in ('Write the parser', 'Test the parser'):
		bench.api.set(tool=('TaskCreate', {'subject': name, 'description': name, 'activeForm': f'On it: {name}'}))
		await bench.send(f'plan: {name}')
		await bench.last('Done.')
		await bench.idle()
	bench.api.set(tool=('TaskUpdate', {'taskId': '1', 'status': 'completed'}))
	await bench.send('first one')
	await bench.until(lambda: bench.page.inner_text('#todos summary'), lambda text: '1 of 2 done' in text, 15, 'how far it is')
	await bench.idle()
	await bench.page.click('#todos summary b')
	assert 'Test the parser' in await bench.page.inner_text('#todos .pending'), 'the list does not open'
	bench.api.set(tool=('TaskUpdate', {'taskId': '2', 'status': 'completed'}))
	await bench.send('second one')
	await bench.page.locator('#todos').wait_for(state='hidden', timeout=15_000)
	await bench.idle()


async def check_trust(bench: Bench):
	'''A folder Claude Code hasn't opened yet asks to be trusted, as a card.'''

	await bench.until(bench.screen, lambda screen: 'trust this folder' in screen, 25, 'the trust screen')
	await bench.card('Do you trust this folder?', 4) # the page is told, and doesn't wait for its next look 15s later
	await bench.pick('Yes, I trust this folder')
	await bench.until(bench.screen, lambda screen: 'Claude Code v' in screen and '❯' in screen, 20, "Claude Code's message box")
	await asyncio.sleep(1)
	await bench.send('hello')
	await bench.last('Done.')


async def main(only: list) -> int:
	'''
	Set everything up, run the checks and say how they went.

	:param only: Names of the checks to run; none runs them all.
	'''

	checks = {'trust': check_trust, 'permission': check_permission, 'question': check_question, 'activity': check_activity, 'mention': check_mention, 'side': check_side, 'todos': check_todos, 'agent': check_agent, 'rewind': check_rewind, 'connection': check_connection, 'ended': check_ended, 'retry': check_retry, 'errors': check_errors, 'stop': check_stop, 'joined': check_joined, 'fixes': check_fixes, 'shells': check_shells, 'pictures': check_pictures, 'plugin': check_plugin, 'login': check_login, 'alerts': check_alerts, 'background': check_background, 'running': check_running, 'queue': check_queue, 'mode': check_mode, 'glasses': check_glasses}
	if unknown := set(only) - set(checks):
		sys.exit(f'no such check: {", ".join(sorted(unknown))}. There is {", ".join(checks)}.')
	api    = FakeAPI()
	failed = []
	root   = os.path.realpath(tempfile.mkdtemp(prefix='tether-test-'))
	server = await asyncio.start_server(api.handle, '127.0.0.1', API_PORT, limit=2 ** 20)
	tether = None
	try:
		await run('go', 'build', '-o', os.path.join(root, 'tether'), './cmd/tether', cwd=REPO)
		env    = prepare(root)
		tether = await asyncio.create_subprocess_exec(os.path.join(root, 'tether'), 'serve', '-root', root, '-listen', f'127.0.0.1:{PORT}', env=env, stdout=asyncio.subprocess.DEVNULL, stderr=asyncio.subprocess.DEVNULL)
		print(await run(shutil.which('claude'), '--version'), end='')
		async with async_playwright() as playwright:
			browser = await playwright.webkit.launch()
			context = await browser.new_context(**playwright.devices['iPhone 15'], service_workers='block') # or it answers before the checks can
			page    = await context.new_page()
			errors  = []
			page.on('pageerror', lambda error: 'access control checks' in str(error) or errors.append(str(error))) # a request cut off by a reload
			await asyncio.sleep(1)
			assert tether.returncode is None, f"tether didn't start: is port {PORT} taken?"
			await page.goto(f'http://127.0.0.1:{PORT}/')
			bench      = Bench(api, page, root, env)
			bench.name = (await page.evaluate('dir => api("/api/new", { dir })', os.path.join(root, 'work')))['name']
			await bench.open()
			for name, check in checks.items():
				if only and name not in only and name != 'trust': # every other check needs the folder trusted
					continue
				try:
					await check(bench)
					print(f'PASS  {name}')
				except Exception as error:
					failed.append(name)
					print(f'FAIL  {name}: {error}\n      {check.__doc__}\n{await bench.screen()}')
					await page.screenshot(path=os.path.join(tempfile.gettempdir(), f'tether-test-{name}.png'))
					await run('tmux', '-L', SOCKET, 'send-keys', '-t', f'={bench.name}:', 'Escape')
				api.set()
				await asyncio.sleep(1)
				await bench.open()
			if errors:
				failed.append('page')
				print(f'FAIL  page errors: {errors}')
			await browser.close()
	finally:
		if tether and tether.returncode is None:
			tether.terminate()
			await tether.wait()
		await run('tmux', '-L', SOCKET, 'kill-server', check=False)
		server.close()
		shutil.rmtree(root, ignore_errors=True)
	print(f'{len(failed)} failed: {", ".join(failed)}. Screenshots are in {tempfile.gettempdir()}.' if failed else 'All passed.')
	return 1 if failed else 0


def prepare(root: str) -> dict:
	'''
	Write the settings of a Claude Code that uses the fake API, and return the environment to run tether in.

	:param root: The temporary folder everything lives in.
	'''

	config = os.path.join(root, 'claude') # not ~/.claude, so a moved CLAUDE_CONFIG_DIR is tested as well
	market = os.path.join(config, 'plugins', 'marketplaces', 'claude-plugins-official')
	key    = 'key-for-the-fake-api'
	plugin = {'name': 'gopls-lsp', 'description': 'Go language server', 'version': '1.0.0', 'source': './plugins/gopls-lsp', 'lspServers': {'gopls': {'command': 'sh', 'extensionToLanguage': {'.go': 'go'}}}}
	hooks  = {event: [{'hooks': [{'type': 'command', 'command': f'{root}/tether hook'}]}] for event in ('SessionStart', 'UserPromptSubmit', 'PreToolUse', 'PostToolUse', 'Notification', 'PreCompact', 'Stop', 'StopFailure')}
	files  = {
		f'{config}/.claude.json'                     : {'hasCompletedOnboarding': True, 'theme': 'dark', 'numStartups': 50, 'customApiKeyResponses': {'approved': [key[-20:]], 'rejected': []}},
		f'{config}/.credentials.json'                : {'claudeAiOauth': {'accessToken': 'x', 'refreshToken': 'x', 'expiresAt': int((time.time() + 900_000) * 1000), 'refreshTokenExpiresAt': int((time.time() + 260_000) * 1000), 'scopes': ['user:inference'], 'subscriptionType': 'max'}}, # 3 days left, so tether offers to sign in
		f'{config}/plugins/known_marketplaces.json'  : {'claude-plugins-official': {'source': {'source': 'github', 'repo': 'anthropics/claude-plugins-official'}, 'installLocation': market, 'lastUpdated': time.strftime('%Y-%m-%dT%H:%M:%S.000Z', time.gmtime())}},
		f'{config}/settings.json'                    : {'hooks': hooks},
		f'{market}/.claude-plugin/marketplace.json'  : {'name': 'claude-plugins-official', 'owner': {'name': 'test'}, 'plugins': [plugin]},
	}
	for path, data in files.items():
		os.makedirs(os.path.dirname(path), exist_ok=True)
		with open(path, 'w') as file:
			json.dump(data, file)
	for folder in ('config/tether', 'state', 'work'):
		os.makedirs(os.path.join(root, folder))
	with open(os.path.join(root, 'config', 'tether', 'ntfy.env'), 'w') as file:
		file.write(f'NTFY_URL=http://127.0.0.1:{API_PORT}\nNTFY_TOPIC=test\n')
	wrapper = os.path.join(root, 'claude.sh') # tether starts sessions without the CLAUDE_ settings it was run with
	with open(wrapper, 'w') as file:
		file.write(f'#!/bin/sh\nexport CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 CLAUDE_CODE_MAX_RETRIES=4\nexec "{os.path.realpath(shutil.which("claude"))}" --model claude-haiku-4-5 "$@"\n')
	os.chmod(wrapper, 0o700)
	env = {name: value for name, value in os.environ.items() if not name.startswith(('ANTHROPIC_', 'CLAUDE', 'TETHER_', 'TMUX'))}
	return env | {'ANTHROPIC_API_KEY': key, 'ANTHROPIC_BASE_URL': f'http://127.0.0.1:{API_PORT}', 'CLAUDE_CONFIG_DIR': config, 'DISABLE_AUTOUPDATER': '1', 'HOME': root, 'TETHER_CLAUDE': wrapper, 'TETHER_TMUX_SOCKET': SOCKET, 'XDG_CONFIG_HOME': os.path.join(root, 'config'), 'XDG_STATE_HOME': os.path.join(root, 'state')}


async def run(*command: str, check: bool = True, cwd: str = None, env: dict = None) -> str:
	'''
	Run a command and return what it prints.

	:param command: The command and its arguments.
	:param check: Stop with its error when it fails.
	:param cwd: The folder to run it in.
	:param env: The environment to run it in.
	'''

	process     = await asyncio.create_subprocess_exec(*command, cwd=cwd, env=env, stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE)
	out, errors = await process.communicate()
	if check and process.returncode:
		raise RuntimeError(f'{command[0]}: {errors.decode().strip()}')
	return out.decode()



if __name__ == '__main__':
	sys.exit(asyncio.run(main(sys.argv[1:])))

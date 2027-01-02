#!/usr/bin/env python3
# tether - Developed by acidvegas in Python (https://github.com/acidvegas)
# tests/fake_api.py

import asyncio
import json


# What the API says for each kind of error: status, type, message
ERRORS = {
	'credit'     : (400, 'invalid_request_error', 'Your credit balance is too low to access the Anthropic API.'),
	'overloaded' : (529, 'overloaded_error',      'Overloaded'),
	'too_long'   : (400, 'invalid_request_error', 'prompt is too long: 250000 tokens > 200000 maximum'),
}


class FakeAPI:
	'''Stands in for the Claude API, for the OpenAI one Qwen Code uses, and for an ntfy server.'''

	def __init__(self):
		'''Start out answering every message with "Done."'''

		self.alerts = [] # what tether sent to ntfy
		self.calls  = 0
		self.delay  = 0  # seconds before each answer
		self.mode   = 'reply' # reply, refusal, or a key of ERRORS
		self.model  = ''      # the model last asked
		self.asked  = ''      # the last request in the chat, as JSON
		self.text   = 'Done.' # what a reply says
		self.tool   = None # (name, input) of a tool to call before replying


	def answer(self, request: dict) -> list:
		'''
		Build the events of one streamed answer.

		:param request: The request Claude Code sent.
		'''

		self.calls += 1
		self.model  = request['model']
		if request.get('tools'): # not the one for the session's title
			self.asked = json.dumps(request)
		content = [message for message in request['messages'] if message['role'] != 'system'][-1]['content'] # Claude Code can add a reminder after a tool's result
		after   = isinstance(content, list) and any(block.get('type') == 'tool_result' for block in content)
		tools   = [tool['name'] for tool in request.get('tools', [])]
		blocks  = []
		stop    = 'end_turn'
		if self.mode == 'refusal':
			stop = 'refusal'
		elif tools and self.tool and not after and self.tool[0] in json.dumps(request): # some are only named in a message until they're used
			stop   = 'tool_use'
			blocks = [({'type': 'tool_use', 'id': f'toolu_{self.calls}', 'name': self.tool[0], 'input': {}}, {'type': 'input_json_delta', 'partial_json': json.dumps(self.tool[1])})]
		else:
			blocks = [({'type': 'text', 'text': ''}, {'type': 'text_delta', 'text': self.text})]
		events = [{'type': 'message_start', 'message': {'id': f'msg_{self.calls}', 'type': 'message', 'role': 'assistant', 'model': request['model'], 'content': [], 'stop_reason': None, 'stop_sequence': None, 'usage': {'input_tokens': 10, 'output_tokens': 1}}}]
		for index, (block, delta) in enumerate(blocks):
			events.append({'type': 'content_block_start', 'index': index, 'content_block': block})
			events.append({'type': 'content_block_delta', 'index': index, 'delta': delta})
			events.append({'type': 'content_block_stop', 'index': index})
		events.append({'type': 'message_delta', 'delta': {'stop_reason': stop, 'stop_sequence': None}, 'usage': {'output_tokens': 5}})
		events.append({'type': 'message_stop'})
		return events


	def chat(self, request: dict) -> bytes:
		'''
		Build one answer as the OpenAI API has it, which is what Qwen Code asks.

		:param request: The request Qwen Code sent.
		'''

		self.calls += 1
		tools       = [tool['function']['name'] for tool in request.get('tools', [])]
		if 'run_shell_command' in tools: # not one for the session's title or its memory
			self.asked = json.dumps(request)
		calls       = self.tool if isinstance(self.tool, list) else [self.tool] if self.tool else []
		use         = calls and calls[0][0] in tools and request['messages'][-1]['role'] != 'tool'
		answer      = {'role': 'assistant', 'content': None if use else self.text}
		if use:
			answer['tool_calls'] = [{'index': i, 'id': f'call_{self.calls}_{i}', 'type': 'function', 'function': {'name': name, 'arguments': json.dumps(given)}} for i, (name, given) in enumerate(calls)]
		reply = {'id': f'chat_{self.calls}', 'created': 1, 'model': request['model']}
		usage = {'prompt_tokens': 1000, 'completion_tokens': 5, 'total_tokens': 1005}
		stop  = 'tool_calls' if use else 'stop'
		if not request.get('stream'):
			return json.dumps(reply | {'object': 'chat.completion', 'choices': [{'index': 0, 'message': answer, 'finish_reason': stop}], 'usage': usage}).encode()
		chunks = [{'choices': [{'index': 0, 'delta': answer, 'finish_reason': None}]}, {'choices': [{'index': 0, 'delta': {}, 'finish_reason': stop}]}, {'choices': [], 'usage': usage}]
		return ''.join(f'data: {json.dumps(reply | {"object": "chat.completion.chunk"} | chunk)}\n\n' for chunk in chunks).encode() + b'data: [DONE]\n\n'


	async def handle(self, reader: asyncio.StreamReader, writer: asyncio.StreamWriter):
		'''
		Answer one HTTP request and close the connection.

		:param reader: What the client sends.
		:param writer: What it gets back.
		'''

		try:
			head    = (await reader.readuntil(b'\r\n\r\n')).decode()
			path    = head.split(' ', 2)[1]
			headers = dict(line.lower().split(': ', 1) for line in head.split('\r\n')[1:] if ': ' in line)
			body    = await reader.readexactly(int(headers.get('content-length', 0)))
			status, kind, data = await self.respond(path, body)
			writer.write(f'HTTP/1.1 {status} X\r\nContent-Type: {kind}\r\nContent-Length: {len(data)}\r\nConnection: close\r\n\r\n'.encode() + data)
			await writer.drain()
		except (asyncio.IncompleteReadError, ConnectionError):
			pass # Claude Code hung up, as it does when a turn is stopped
		finally:
			writer.close()


	async def respond(self, path: str, body: bytes) -> tuple:
		'''
		Pick the answer to a request: status, content type and body.

		:param path: The path asked for.
		:param body: The request's body.
		'''

		if path == '/' and body: # ntfy takes alerts at its root
			self.alerts.append(json.loads(body))
			return 200, 'application/json', b'{}'
		if path == '/v1/chat/completions':
			request = json.loads(body)
			await asyncio.sleep(self.delay)
			if self.mode in ERRORS:
				status, kind, message = ERRORS[self.mode]
				return status, 'application/json', json.dumps({'error': {'type': kind, 'message': message}}).encode()
			return 200, 'text/event-stream' if request.get('stream') else 'application/json', self.chat(request)
		if not path.startswith('/v1/messages') or 'count_tokens' in path:
			return 200, 'application/json', b'{"input_tokens": 10}'
		await asyncio.sleep(self.delay)
		if self.mode in ERRORS:
			status, kind, message = ERRORS[self.mode]
			return status, 'application/json', json.dumps({'type': 'error', 'error': {'type': kind, 'message': message}}).encode()
		events = self.answer(json.loads(body))
		return 200, 'text/event-stream', ''.join(f'event: {event["type"]}\ndata: {json.dumps(event)}\n\n' for event in events).encode()


	def set(self, mode: str = 'reply', tool: tuple = None, delay: int = 0, text: str = 'Done.'):
		'''
		Choose how the next messages are answered.

		:param mode: reply, refusal, or a key of ERRORS.
		:param tool: The name and input of a tool to call before replying. For Qwen Code also a list of them, for one turn.
		:param delay: Seconds before each answer.
		:param text: What a reply says.
		'''

		self.mode, self.tool, self.delay, self.text = mode, tool, delay, text

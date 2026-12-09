// A deterministic model for end-to-end tests. It speaks the OpenAI-compatible API
// (Pi, /v1/chat/completions) and the Anthropic Messages API (Claude Code, `claude -p`,
// /v1/messages). Neither needs real credentials or network access.
//
//   "Reply only OK."                       -> "OK" (the Worker readiness check)
//   'create FILE containing "TEXT"'        -> the agent's write tool, then "Created FILE."
//   "what did you create?"                 -> recalls the file from earlier turns
//   anything else                          -> "Done. No files changed."
import { createServer } from 'node:http';
import { resolve } from 'node:path';

const text = (message) => typeof message?.content === 'string'
  ? message.content
  : (message?.content ?? []).map((part) => part.text ?? '').join('');

function reply(messages) {
  const last = messages.at(-1);
  const task = text(messages.findLast((message) => message.role === 'user'));
  if (last.role === 'tool') return { content: created(messages) };
  if (/Reply only OK\./.test(task)) return { content: 'OK' };
  const create = task.match(/create (\S+) containing "([^"]*)"/i);
  if (create) {
    return { tool_calls: [{ index: 0, id: 'call-write', type: 'function', function: { name: 'write', arguments: JSON.stringify({ path: create[1], content: `${create[2]}\n` }) } }] };
  }
  if (/what did you create\?/i.test(task)) {
    const earlier = messages.map(text).reverse().find((content) => /^Created \S+\.$/.test(content));
    return { content: earlier ? `Earlier in this Thread: ${earlier}` : 'I have not created anything in this Thread.' };
  }
  return { content: 'Done. No files changed.' };
}

// The file name of the most recent write call, for the reply after the tool runs.
function created(messages) {
  const call = messages.findLast((message) => message.tool_calls)?.tool_calls?.[0];
  return `Created ${JSON.parse(call?.function?.arguments ?? '{}').path ?? 'the file'}.`;
}

function stream(response, delta) {
  response.writeHead(200, { 'Content-Type': 'text/event-stream' });
  const finish = delta.tool_calls ? 'tool_calls' : 'stop';
  for (const [part, finish_reason] of [[{ role: 'assistant', ...delta }, null], [{}, finish]]) {
    response.write(`data: ${JSON.stringify({ id: 'fake', object: 'chat.completion.chunk', created: 0, model: 'scripted', choices: [{ index: 0, delta: part, finish_reason }] })}\n\n`);
  }
  response.end('data: [DONE]\n\n');
}

// Anthropic Messages API. Claude Code sends the task as a user message and, for a
// file write, gets a tool_use turn for the request's own file-writing tool, so the
// Thread's worktree is changed by Claude Code itself, not by this server.
const anthropicText = (content) => typeof content === 'string'
  ? content
  : (content ?? []).map((part) => (part.type === 'text' ? part.text : '')).join('');

const textTurn = (value) => ({ content: [{ type: 'text', text: value }], stop_reason: 'end_turn' });
const toolTurn = (name, input) => ({ content: [{ type: 'tool_use', id: 'toolu_fake_write', name, input }], stop_reason: 'tool_use' });

// The newest user turn with text. A tool_result turn has none, so this is the task itself.
const anthropicTask = (messages) => anthropicText(messages.findLast((message) => message.role === 'user' && anthropicText(message.content).trim() !== '')?.content);

const writeTool = (tools) => tools.find((tool) => tool.name === 'Write')
  ?? tools.find((tool) => ['file_path', 'content'].every((key) => key in (tool.input_schema?.properties ?? {})));

function anthropicTurn(body) {
  const messages = body.messages ?? [];
  const last = messages.at(-1);
  const result = Array.isArray(last?.content) ? last.content.find((part) => part.type === 'tool_result') : undefined;
  if (result) {
    const file = messages.filter((message) => message.role === 'user')
      .map((message) => anthropicText(message.content).match(/create (\S+) containing "/i))
      .filter(Boolean).at(-1)?.[1] ?? 'the file';
    return textTurn(result.is_error ? `Could not create ${file}.` : `Created ${file}.`);
  }
  const task = anthropicTask(messages);
  if (/Reply only OK\./.test(task)) return textTurn('OK');
  const create = task.match(/create (\S+) containing "([^"]*)"/i);
  if (create) {
    const tool = writeTool(body.tools ?? []);
    // Claude Code states the cwd in its environment block, which is in the system prompt or an early user turn.
    const context = [body.system, ...messages.map((message) => message.content)].map(anthropicText).join('\n');
    const cwd = context.match(/working directory:\s*(\S+)/i)?.[1];
    if (!tool || !cwd) return textTurn(`Could not create ${create[1]}: no file-writing tool or working directory.`);
    return toolTurn(tool.name, { file_path: resolve(cwd, create[1]), content: `${create[2]}\n` });
  }
  if (/what did you create\?/i.test(task)) {
    const earlier = messages.filter((message) => message.role === 'assistant')
      .map((message) => anthropicText(message.content).trim()).reverse()
      .find((content) => /^Created \S+\.$/.test(content));
    return textTurn(earlier ? `Earlier in this Thread: ${earlier}` : 'I have not created anything in this Thread.');
  }
  return textTurn('Done. No files changed.');
}

let messageCount = 0;

function anthropicMessage(model, turn) {
  messageCount += 1;
  return { id: `msg_fake_${messageCount}`, type: 'message', role: 'assistant', model, content: turn.content, stop_reason: turn.stop_reason, stop_sequence: null, usage: { input_tokens: 0, output_tokens: 1 } };
}

function streamAnthropic(response, message) {
  response.writeHead(200, { 'Content-Type': 'text/event-stream' });
  const send = (type, data) => response.write(`event: ${type}\ndata: ${JSON.stringify({ type, ...data })}\n\n`);
  send('message_start', { message: { ...message, content: [], stop_reason: null } });
  message.content.forEach((block, index) => {
    if (block.type === 'text') {
      send('content_block_start', { index, content_block: { type: 'text', text: '' } });
      send('content_block_delta', { index, delta: { type: 'text_delta', text: block.text } });
    } else {
      send('content_block_start', { index, content_block: { type: 'tool_use', id: block.id, name: block.name, input: {} } });
      send('content_block_delta', { index, delta: { type: 'input_json_delta', partial_json: JSON.stringify(block.input) } });
    }
    send('content_block_stop', { index });
  });
  send('message_delta', { delta: { stop_reason: message.stop_reason, stop_sequence: null }, usage: { output_tokens: 1 } });
  send('message_stop', {});
  response.end();
}

function anthropicError(response, status, type, message) {
  response.writeHead(status, { 'Content-Type': 'application/json' });
  response.end(JSON.stringify({ type: 'error', error: { type, message } }));
}

async function anthropic(request, response) {
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  let body;
  try {
    body = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}');
  } catch {
    return anthropicError(response, 400, 'invalid_request_error', 'request body is not JSON');
  }
  if (request.headers['x-api-key'] !== 'fake-key') return anthropicError(response, 401, 'authentication_error', 'invalid x-api-key');
  if (!/^(sonnet|opus|haiku|scripted|claude-[\w.-]+)$/.test(body.model ?? '')) return anthropicError(response, 404, 'not_found_error', `model: ${body.model}`);
  // Claude Code adds a query string, e.g. /v1/messages?beta=true, so match the pathname only.
  const path = new URL(request.url, 'http://model').pathname;
  if (path === '/v1/messages/count_tokens') {
    response.writeHead(200, { 'Content-Type': 'application/json' });
    return response.end(JSON.stringify({ input_tokens: Math.ceil(JSON.stringify(body).length / 4) }));
  }
  if (path !== '/v1/messages') return anthropicError(response, 404, 'not_found_error', `path: ${path}`);
  const message = anthropicMessage(body.model, anthropicTurn(body));
  console.log(JSON.stringify({ task: anthropicTask(body.messages ?? []).slice(-120), reply: message.content.map((block) => block.text ?? `tool_use ${block.name}`).join('') }));
  if (body.stream) return streamAnthropic(response, message);
  response.writeHead(200, { 'Content-Type': 'application/json' });
  response.end(JSON.stringify(message));
}

// Phone alerts from the Controller land here, ntfy style, so the tour can read them back.
const alerts = new Map();
async function alert(request, response) {
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  const topic = request.url.slice('/alerts/'.length);
  if (request.method === 'POST') {
    alerts.set(topic, [...(alerts.get(topic) ?? []), { title: request.headers.title ?? '', body: Buffer.concat(chunks).toString('utf8'), click: request.headers.click ?? '' }]);
    return response.end('{}');
  }
  response.writeHead(200, { 'Content-Type': 'application/json' });
  response.end(JSON.stringify(alerts.get(topic) ?? []));
}

createServer(async (request, response) => {
  if (request.method === 'GET' && request.url === '/health') return response.end('ok');
  if (request.url.startsWith('/alerts/')) return alert(request, response);
  if (request.method === 'POST' && request.url.startsWith('/v1/messages')) return anthropic(request, response);
  if (request.method !== 'POST' || request.url !== '/v1/chat/completions') return response.writeHead(404).end();
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  const { messages } = JSON.parse(Buffer.concat(chunks).toString('utf8'));
  const result = reply(messages);
  console.log(JSON.stringify({ task: text(messages.findLast((message) => message.role === 'user')).slice(-120), reply: result.content ?? 'write tool call' }));
  stream(response, result);
}).listen(8080);

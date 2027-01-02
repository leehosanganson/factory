// A deterministic model for end-to-end tests. It speaks the OpenAI-compatible API
// (Pi, /v1/chat/completions), the Anthropic Messages API (Claude Code, `claude -p`,
// and OpenCode, /v1/messages), the OpenAI Responses API (Codex, /v1/responses) and the
// Gemini API (Gemini CLI, /v1beta/models/*:generateContent). None needs real
// credentials or network access.
//
//   "Reply only OK."                       -> "OK" (the Worker readiness check)
//   'create FILE containing "TEXT"'        -> the agent's write tool, then "Created FILE."
//   "what did you create?"                 -> recalls the file from earlier turns
//   "Add the sample greeting"              -> sample-model.mjs, over the Anthropic API only
//   anything else                          -> "Done. No files changed."
import { createServer } from 'node:http';
import { resolve } from 'node:path';
import { sampleTurn } from './sample-model.mjs';

// Every request body, over each API.
const requests = [];

const text = (message) => typeof message?.content === 'string'
  ? message.content
  : (message?.content ?? []).map((part) => part.text ?? '').join('');

function recall(task, earlier) {
  if (!earlier) return 'I have not created anything in this Thread.';
  const answer = `Earlier in this Thread: ${earlier}`;
  const marker = task.match(/^FACTORY-CRITERIA-[A-Z2-7]+/m)?.[0];
  const file = task.match(/^open (\S+) "The file exists"/m)?.[1];
  const copy = task.match(/^open (\S+) "There is a copy"/m)?.[1];
  if (!marker || !file || !copy) return answer;
  return `${answer}\n${file}: done\n${copy}: not done: Only one file was requested.\n${marker}`;
}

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
    return { content: recall(task, earlier) };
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

// Claude Code uses file_path; OpenCode uses path or filePath depending on version.
const writeTool = (tools) => tools.find((tool) => tool.name === 'Write')
  ?? tools.find((tool) => tool.name === 'write')
  ?? tools.find((tool) => ['file_path', 'content'].every((key) => key in (tool.input_schema?.properties ?? {})));

function anthropicTurn(body) {
  const sample = sampleTurn(body);
  if (sample) return sample;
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
    const fields = tool.input_schema?.properties ?? {};
    const pathKey = 'path' in fields ? 'path' : 'file_path' in fields ? 'file_path' : 'filePath';
    return toolTurn(tool.name, { [pathKey]: resolve(cwd, create[1]), content: `${create[2]}\n` });
  }
  if (/what did you create\?/i.test(task)) {
    const earlier = messages.filter((message) => message.role === 'assistant')
      .map((message) => anthropicText(message.content).trim()).reverse()
      .find((content) => /^Created \S+\.$/.test(content));
    return textTurn(recall(task, earlier));
  }
  return textTurn('Done. No files changed.');
}

// OpenAI Responses API (Codex). Codex sends the whole Thread as `input` on every
// turn. A file write is a call to Codex's `exec` tool, whose nested `exec_command`
// runs the shell command, so Codex itself changes the Thread's worktree.
const responseText = (content) => typeof content === 'string'
  ? content
  : (content ?? []).map((part) => part.text ?? '').join('');

const codexModels = new Set(['gpt-6.2-sol', 'gpt-6.2-astra', 'gpt-6.1-terra']);

// Codex lists its tools in the request, some nested in namespaces and some in an
// `additional_tools` input item. The write goes through the `exec` tool.
const toolNames = (tools) => tools.flatMap((tool) => (tool.tools ? toolNames(tool.tools) : [tool.name]));
const hasExecTool = (body) => toolNames([
  ...(body.tools ?? []),
  ...(body.input ?? []).filter((item) => item.type === 'additional_tools').flatMap((item) => item.tools ?? []),
]).includes('exec');

function codexCall(command) {
  return { type: 'custom_tool_call', id: 'ctc_fake_write', call_id: 'call_fake_write', name: 'exec', input: `await tools.exec_command({ cmd: ${JSON.stringify(command)} });`, status: 'completed' };
}

// The shell command that writes FILE, quoted so that TEXT is written as is.
const writeCommand = (file, text) => `printf '%s\\n' '${text.replaceAll("'", "'\\''")}' > ${file}`;

function responsesTurn(body) {
  const input = body.input ?? [];
  const last = input.at(-1);
  if (last?.type === 'custom_tool_call_output') {
    const command = input.findLast((item) => item.type === 'custom_tool_call')?.input.match(/cmd: (".*")/)?.[1];
    const file = command ? JSON.parse(command).split(' > ').at(-1) : 'the file';
    const failed = /Process exited with code [1-9]|exit code: [1-9]/i.test(responseText(last.output));
    return [assistantText(failed ? `Could not create ${file}.` : `Created ${file}.`)];
  }
  const task = input.filter((item) => item.type === 'message' && item.role === 'user').map((item) => responseText(item.content)).at(-1) ?? '';
  if (/Reply only OK\./.test(task)) return [assistantText('OK')];
  const create = task.match(/create (\S+) containing "([^"]*)"/i);
  if (create) {
    if (!hasExecTool(body)) return [assistantText(`Could not create ${create[1]}: no shell tool.`)];
    return [codexCall(writeCommand(create[1], create[2]))];
  }
  if (/what did you create\?/i.test(task)) {
    const earlier = input.filter((item) => item.role === 'assistant').map((item) => responseText(item.content).trim()).reverse()
      .find((content) => /^Created \S+\.$/.test(content));
    return [assistantText(recall(task, earlier))];
  }
  return [assistantText('Done. No files changed.')];
}

const assistantText = (text) => ({ type: 'message', id: 'msg_fake', role: 'assistant', status: 'completed', content: [{ type: 'output_text', text, annotations: [] }] });

function streamResponses(response, model, items) {
  response.writeHead(200, { 'Content-Type': 'text/event-stream' });
  const send = (data) => response.write(`event: ${data.type}\ndata: ${JSON.stringify(data)}\n\n`);
  const id = `resp_fake_${++messageCount}`;
  send({ type: 'response.created', response: { id, object: 'response', status: 'in_progress', model, output: [] } });
  items.forEach((item, output_index) => send({ type: 'response.output_item.done', output_index, item }));
  send({ type: 'response.completed', response: { id, object: 'response', status: 'completed', model, output: items, usage: { input_tokens: 0, output_tokens: 1, total_tokens: 1 } } });
  response.end();
}

function responsesError(response, status, code, message) {
  response.writeHead(status, { 'Content-Type': 'application/json' });
  response.end(JSON.stringify({ error: { message, type: 'invalid_request_error', code } }));
}

async function responses(request, response) {
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  let body;
  try {
    body = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}');
    requests.push(body);
  } catch {
    return responsesError(response, 400, 'invalid_json', 'request body is not JSON');
  }
  if (request.headers.authorization !== 'Bearer fake-key') return responsesError(response, 401, 'invalid_api_key', 'Incorrect API key provided.');
  if (!codexModels.has(body.model)) return responsesError(response, 404, 'model_not_found', `The model ${body.model} does not exist.`);
  const items = responsesTurn(body);
  console.log(JSON.stringify({ task: JSON.stringify(body.input ?? []).slice(-120), reply: items.map((item) => item.content?.[0]?.text ?? `tool ${item.name}`).join('') }));
  return streamResponses(response, body.model, items);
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
    requests.push(body);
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

// Gemini API (Gemini CLI, POST /v1beta/models/{model}:generateContent and
// :streamGenerateContent). The CLI sends the whole Thread as `contents` on every
// turn. A file write is a `write_file` functionCall, so the CLI itself changes the
// Thread's worktree; its functionResponse turn is answered with the reply.
const geminiModels = new Set(['gemini-3.8-flash', 'gemini-3.1-pro-preview', 'gemini-3.1-flash-lite', 'gemini-2.5-pro', 'gemini-2.5-flash']);
const geminiText = (content) => (content?.parts ?? []).map((part) => part.text ?? '').join('');
const geminiModelTurn = (parts) => ({ candidates: [{ content: { role: 'model', parts }, finishReason: 'STOP', index: 0 }], usageMetadata: { promptTokenCount: 1, candidatesTokenCount: 1, totalTokenCount: 2 } });

function geminiTurn(body) {
  const contents = body.contents ?? [];
  const response = contents.at(-1)?.parts?.find((part) => part.functionResponse)?.functionResponse;
  const task = geminiText(contents.findLast((content) => content.role === 'user' && geminiText(content).trim() !== ''));
  if (response) {
    const file = contents.map(geminiText).reverse().map((content) => content.match(/create (\S+) containing "/i)).find(Boolean)?.[1] ?? 'the file';
    const failed = response.response?.error !== undefined;
    return geminiModelTurn([{ text: failed ? `Could not create ${file}.` : `Created ${file}.` }]);
  }
  if (/Reply only OK\./.test(task)) return geminiModelTurn([{ text: 'OK' }]);
  const create = task.match(/create (\S+) containing "([^"]*)"/i);
  if (create) {
    const declared = (body.tools ?? []).flatMap((tool) => tool.functionDeclarations ?? []).find((tool) => tool.name === 'write_file');
    // The CLI's session context lists the workspace directory in the first user turn.
    const cwd = contents.map(geminiText).join('\n').match(/Workspace Directories:\*\*\s*-\s*(\/\S+)/)?.[1];
    if (!declared || !cwd) return geminiModelTurn([{ text: `Could not create ${create[1]}: no file-writing tool or working directory.` }]);
    return geminiModelTurn([{ functionCall: { name: 'write_file', args: { file_path: resolve(cwd, create[1]), content: `${create[2]}\n` } } }]);
  }
  if (/what did you create\?/i.test(task)) {
    const earlier = contents.filter((content) => content.role === 'model').map((content) => geminiText(content).trim()).reverse().find((content) => /^Created \S+\.$/.test(content));
    return geminiModelTurn([{ text: recall(task, earlier) }]);
  }
  return geminiModelTurn([{ text: 'Done. No files changed.' }]);
}

async function gemini(request, response, path) {
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  const error = (status, message, statusText) => {
    response.writeHead(status, { 'Content-Type': 'application/json' });
    response.end(JSON.stringify({ error: { code: status, message, status: statusText } }));
  };
  let body;
  try {
    body = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}');
    requests.push(body);
  } catch {
    return error(400, 'request body is not JSON', 'INVALID_ARGUMENT');
  }
  if (request.headers['x-goog-api-key'] !== 'fake-key') return error(401, 'API key not valid. Please pass a valid API key.', 'UNAUTHENTICATED');
  const [, model, method] = path.match(/^\/v1beta\/models\/([^:/]+):(\w+)$/) ?? [];
  if (!geminiModels.has(model)) return error(404, `models/${model} is not found for API version v1beta`, 'NOT_FOUND');
  if (method !== 'generateContent' && method !== 'streamGenerateContent') return error(404, `method ${method} is not supported`, 'NOT_FOUND');
  const turn = geminiTurn(body);
  const parts = turn.candidates[0].content.parts;
  console.log(JSON.stringify({ task: geminiText(body.contents?.findLast((content) => content.role === 'user')).slice(-120), reply: parts.map((part) => part.text ?? `tool ${part.functionCall?.name}`).join('') }));
  if (method === 'generateContent') {
    response.writeHead(200, { 'Content-Type': 'application/json' });
    return response.end(JSON.stringify(turn));
  }
  response.writeHead(200, { 'Content-Type': 'text/event-stream' });
  response.end(`data: ${JSON.stringify(turn)}\r\n\r\n`);
}

createServer(async (request, response) => {
  if (request.method === 'GET' && request.url === '/health') return response.end('ok');
  // What the agents really got, so the spec can say what was not in it.
  if (request.method === 'GET' && request.url === '/requests') return response.end(JSON.stringify(requests));
  if (request.method === 'POST' && request.url.startsWith('/v1beta/models/')) return gemini(request, response, request.url.split('?')[0]);
  if (request.url.startsWith('/alerts/')) return alert(request, response);
  if (request.method === 'POST' && request.url.startsWith('/v1/messages')) return anthropic(request, response);
  if (request.method === 'POST' && request.url.split('?')[0] === '/v1/responses') return responses(request, response);
  if (request.method !== 'POST' || request.url !== '/v1/chat/completions') return response.writeHead(404).end();
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  const body = JSON.parse(Buffer.concat(chunks).toString('utf8'));
  requests.push(body);
  const { messages } = body;
  const result = reply(messages);
  console.log(JSON.stringify({ task: text(messages.findLast((message) => message.role === 'user')).slice(-120), reply: result.content ?? 'write tool call' }));
  stream(response, result);
}).listen(8080);

// A deterministic OpenAI-compatible model for end-to-end tests. Pi talks to it
// like any provider; no real model or network access is involved.
//
//   "Reply only OK."                       -> "OK" (the Worker readiness check)
//   'create FILE containing "TEXT"'        -> Pi's write tool, then "Created FILE."
//   "what did you create?"                 -> recalls the file from earlier turns
//   anything else                          -> "Done. No files changed."
import { createServer } from 'node:http';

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

createServer(async (request, response) => {
  if (request.method === 'GET' && request.url === '/health') return response.end('ok');
  if (request.method !== 'POST' || request.url !== '/v1/chat/completions') return response.writeHead(404).end();
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  const { messages } = JSON.parse(Buffer.concat(chunks).toString('utf8'));
  const result = reply(messages);
  console.log(JSON.stringify({ task: text(messages.findLast((message) => message.role === 'user')).slice(-120), reply: result.content ?? 'write tool call' }));
  stream(response, result);
}).listen(8080);

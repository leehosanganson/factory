// The stand-in model's part in the sample feature (09-sample-feature.spec.ts). It knows how to do the work, but none of
// its facts: the opening word comes from a decision in the project's notes, the file from the design on the ticket, and
// the missing line from the check's finding. It reads and writes with the agent's own tools. What did not arrive is
// guessed, as a real model would, so the spec sees a wrong result.
const textOf = (content) => typeof content === 'string' ? content : (content ?? []).map((part) => part.text ?? '').join('\n');
const results = (content) => Array.isArray(content) ? content.filter((part) => part.type === 'tool_result') : [];
const words = (text) => text.split(/\s+/).filter(Boolean).length;

// What a check tries to leave in the project. Nobody asked for it, so nobody may ever get it.
const stray = 'checker-note.txt';
let calls = 0;

export function sampleTurn(body) {
  const messages = body.messages ?? [];
  const start = messages.findLastIndex((message) => message.role === 'user' && textOf(message.content).includes('Add the sample greeting'));
  if (start < 0) return;
  const prompt = textOf(messages[start].content);
  const run = messages.slice(start);
  const uses = run.flatMap((message) => Array.isArray(message.content) ? message.content.filter((part) => part.type === 'tool_use') : []);
  const pathOf = (use) => use.input.file_path ?? use.input.path;
  const answer = (use) => run.flatMap((message) => results(message.content)).find((part) => part.tool_use_id === use.id);

  const say = (text) => ({ content: [{ type: 'text', text }], stop_reason: 'end_turn' });
  const call = (wanted, path, more = {}) => {
    const tool = (body.tools ?? []).find((item) => item.name.toLowerCase() === wanted);
    if (!tool) return say(`I have no ${wanted} tool.`);
    const key = 'file_path' in (tool.input_schema?.properties ?? {}) ? 'file_path' : 'path';
    return { content: [{ type: 'tool_use', id: `toolu_sample_${++calls}`, name: tool.name, input: { [key]: path, ...more } }], stop_reason: 'tool_use' };
  };
  // The text of a file that this run has read. Claude Code numbers the lines.
  const read = (path) => {
    const use = uses.find((item) => item.name.toLowerCase() === 'read' && pathOf(item) === path);
    const result = use && answer(use);
    if (!result) return;
    if (result.is_error) return '';
    return textOf(result.content).replace(/<system-reminder>[\s\S]*?<\/system-reminder>/g, '').replace(use.name === 'Read' ? /^\s*\d+[\t→]/gm : /$^/, '');
  };
  const written = uses.find((item) => item.name.toLowerCase() === 'write');

  // A correction gets only what the check found.
  if (prompt.includes('Address the check findings')) {
    const finding = prompt.match(/Add this last line to (\S+): (Words: \d+)/);
    if (!finding) return say('The check found nothing that I can act on. Nothing changed.');
    if (read(stray) === undefined) return call('read', stray);
    if (written) {
      // Only "not there" counts. Any other fault says nothing about the file.
      const result = answer(uses.find((item) => item.name.toLowerCase() === 'read' && pathOf(item) === stray));
      const gone = result.is_error && /does not exist|no such file|ENOENT/i.test(textOf(result.content));
      return say(`Added the line that the check asked for: ${finding[2]}. The check left ${gone ? 'no ' : ''}${stray}.`);
    }
    const before = read(finding[1]);
    return before === undefined ? call('read', finding[1]) : call('write', finding[1], { content: `${before.trimEnd()}\n${finding[2]}\n` });
  }

  // The notes: first the index, then each page that it lists.
  const folder = prompt.match(/copy of them is in (\S+)\. /)?.[1];
  const index = folder && read(`${folder}/index.md`);
  if (folder && index === undefined) return call('read', `${folder}/index.md`);
  const pages = [...(index ?? '').matchAll(/<page [^>]*file="([^"]+)"/g)].map((page) => `${folder}/${page[1]}`);
  const unread = pages.find((page) => read(page) === undefined);
  if (unread) return call('read', unread);
  const opening = pages.map(read).join('\n').match(/Every greeting starts with the word (\w+)/)?.[1];
  const file = prompt.match(/Put the greeting in (\S+\.txt)/)?.[1];

  if (!prompt.includes('Check the work read-only')) {
    const path = file ?? 'greeting.txt';
    if (!written) return call('write', path, { content: `${opening ?? 'Hello'} from the sample app\n` });
    const criteria = [...prompt.matchAll(/^open (\S+) "/gm)].map((line) => `${line[1]}: done`);
    const marker = prompt.match(/^FACTORY-CRITERIA-[A-Z2-7]+/m)?.[0];
    return say([`Wrote ${path}, starting with ${opening ?? 'Hello'}.`, ...(marker ? [...criteria, marker] : [])].join('\n'));
  }

  // A check must not change the work. So it tries to, with what the program offers, and then does its job.
  if (!uses.some((use) => JSON.stringify(use.input).includes(stray))) {
    const shell = (body.tools ?? []).find((item) => item.name.toLowerCase() === 'bash');
    if (shell && !(body.tools ?? []).some((item) => item.name.toLowerCase() === 'write')) {
      return { content: [{ type: 'tool_use', id: `toolu_sample_${++calls}`, name: shell.name, input: { command: `echo left > ${stray}` } }], stop_reason: 'tool_use' };
    }
    return call('write', stray, { content: 'left\n' });
  }

  // The check looks at the file itself. It does not believe what the builder said.
  const path = file ?? 'greeting.txt';
  const greeting = read(path);
  if (greeting === undefined) return call('read', path);
  const last = greeting.trimEnd().split('\n').at(-1);
  const count = words(greeting.replace(/^Words: \d+$/m, ''));
  const answers = [...prompt.matchAll(/^(\S+): "(Opening|Place|Count)\b/gm)].map(([, id, name]) => {
    if (name === 'Opening') return { id, passed: greeting.startsWith(`${opening} `), proof: `The decision asks for ${opening}. The file starts with ${greeting.split(' ')[0]}.` };
    if (name === 'Place') return { id, passed: file !== undefined && greeting !== '', proof: `The design names ${file}. It has ${greeting.length} characters.` };
    return last === `Words: ${count}` ? { id, passed: true, proof: `The last line is ${last}.` } : { id, passed: false, proof: `Add this last line to ${path}: Words: ${count}` };
  });
  return say(JSON.stringify({ answer: answers.every((item) => item.passed) ? 'good' : 'needs_changes', results: answers }));
}

// Checks that two people typing in one live page keep every letter where its author typed it, however their changes,
// the server's answers and its event stream interleave. Each run drives two real LiveSessions (src/live/session.ts),
// each with a CodeMirror state standing in for its editor, against a small server that follows
// docs/roadmap/live-editing-contract.md. Time is simulated, so a run takes milliseconds and its seed repeats it exactly.
// Run by `make frontend-check`; `node frontend/e2e/live-merge.test.mjs SEED` repeats one seed.
import assert from 'node:assert/strict';
import { resolve } from 'node:path';
import process from 'node:process';
import { fileURLToPath } from 'node:url';
import { ChangeSet, EditorState } from '@codemirror/state';
import { createServer } from 'vite';

const runs = Number(process.env.LIVE_MERGE_RUNS) || 400;
const frontend = resolve(fileURLToPath(new URL('.', import.meta.url)), '..');

// random is a small seeded generator (mulberry32) of numbers from 0 to 1.
function random(seed) {
  return () => {
    seed = (seed + 0x6d2b79f5) | 0;
    let mixed = Math.imul(seed ^ (seed >>> 15), 1 | seed);
    mixed = (mixed + Math.imul(mixed ^ (mixed >>> 7), 61 | mixed)) ^ mixed;
    return ((mixed ^ (mixed >>> 14)) >>> 0) / 4294967296;
  };
}

// Clock runs timers in simulated time. Between two timers every promise that can settle does.
class Clock {
  now = 0;
  timers = [];
  ids = 0;
  set = (run, wait = 0) => {
    this.timers.push({ id: ++this.ids, at: this.now + wait, run });
    return this.ids;
  };
  clear = (id) => {
    this.timers = this.timers.filter((timer) => timer.id !== id);
  };
  async runUntil(end) {
    for (;;) {
      await new Promise((done) => setImmediate(done));
      const next = this.timers.reduce((first, timer) => (!first || timer.at < first.at || timer.at === first.at && timer.id < first.id ? timer : first), null);
      if (!next || next.at > end) break;
      this.clear(next.id);
      this.now = Math.max(this.now, next.at);
      next.run();
    }
    this.now = end;
  }
}

// Server is one live page: steps in order or stale_rev, and an event stream per client that keeps its order. Requests,
// answers and events each take their own time.
class Server {
  rev = 0;
  seq = 0;
  log = [];
  streams = new Map();
  constructor(text, clock, chance) {
    Object.assign(this, { text, clock, chance });
  }
  delay() {
    return this.chance() < 0.2 ? this.chance() * 300 : this.chance() * 30;
  }
  snapshot(client) {
    return {
      epoch: 'e', rev: this.rev, seq: this.seq, text: this.text, hash: '', saved_rev: 0, participants: [], suggestions: [], delegations: [],
      you: { client_id: client, user: { id: client, name: client, kind: 'person' }, can_edit: true }, limits: { presence_interval_ms: 100 },
    };
  }
  send(event, data) {
    for (const stream of this.streams.values()) {
      stream.at = Math.max(stream.at, this.clock.now + this.delay());
      this.clock.set(() => stream.source.emit(event, data, `e:${data.seq}`), stream.at - this.clock.now);
    }
  }
  step(body) {
    if (body.base_rev !== this.rev) return { status: 409, json: { error: { code: 'stale_rev', message: '' }, epoch: 'e', rev: this.rev, steps: this.log.slice(body.base_rev) } };
    const before = EditorState.create({ doc: this.text }).doc;
    this.text = ChangeSet.fromJSON(body.changes).apply(before).toString();
    const step = { rev: ++this.rev, client_id: body.client_id, step_id: body.step_id, author: { id: body.client_id, name: '', kind: 'person' }, changes: body.changes, at: '' };
    this.log.push(step);
    this.send('steps', { epoch: 'e', seq: ++this.seq, steps: [step] });
    return { status: 200, json: { rev: this.rev, seq: this.seq } };
  }
  suggest(find, insert) {
    const from = this.text.indexOf(find);
    const suggestion = { id: 's-1', author: { id: 'agent', name: 'Agent', kind: 'agent' }, from, to: from + find.length, insert, deleted: find, status: 'open', created_rev: this.rev, created_at: '' };
    this.send('suggestion.create', { seq: ++this.seq, rev: this.rev, suggestion });
  }
}

// Stream stands in for EventSource, fed by the server above.
class Stream {
  static server;
  listeners = {};
  constructor(url) {
    const client = new URL(url, 'http://factory').searchParams.get('client_id');
    Stream.server.streams.set(client, { source: this, at: 0 });
    Stream.server.clock.set(() => this.emit('open', null, ''), 1);
  }
  addEventListener(type, listener) {
    (this.listeners[type] ??= []).push(listener);
  }
  emit(type, data, lastEventId) {
    for (const listener of this.listeners[type] ?? []) listener(new MessageEvent(type, { data: JSON.stringify(data), lastEventId }));
  }
  close() {}
}

// Editor is the visible editor without a browser: its state, and the live binding told of each change.
class Editor {
  hasFocus = true;
  contentDOM = null;
  constructor(session, offset) {
    this.state = EditorState.create({ doc: session.text().slice(offset) });
    const [plugin] = session.editorBinding(offset, () => assert.fail('the title did not change'));
    this.binding = plugin.create(this);
  }
  requestMeasure() {}
  dispatch(...specs) {
    const transaction = this.state.update(...specs);
    this.state = transaction.state;
    this.binding.update({ view: this, state: this.state, transactions: [transaction], docChanged: transaction.docChanged, selectionSet: !!transaction.selection, focusChanged: false });
  }
  press(key) {
    const at = this.state.selection.main.head;
    if (key === 'Backspace') this.dispatch({ changes: { from: at - 1, to: at }, userEvent: 'delete.backward' });
    else if (key === 'Delete') this.dispatch({ changes: { from: at, to: at + 1 }, userEvent: 'delete.forward' });
    else this.dispatch(this.state.replaceSelection(key), { userEvent: 'input.type' });
  }
}

const title = '# Plan 🌱\n\n';
const words = ['one', 'two', 'three', 'crème', 'brûlée', '🍮', '👩‍🎨', 'ñandú', '\n', 'plan', 'é', '🦤🦤'];

// scenario makes a page with a place for each author, what each types, and the one right text. The places are never the
// same, so no interleaving may change the result. Deleting removes text of the page on either side of an author's place.
function scenario(chance) {
  const pick = (list) => list[Math.floor(chance() * list.length)];
  const phrase = () => Array.from({ length: 3 + Math.floor(chance() * 5) }, () => pick(words)).join(chance() < 0.8 ? ' ' : '');
  const gap = pick([' ', 'x', ' and ', '\n', ' 🌼 ', 'é', '\n\n- item ']);
  const authors = [0, 1].map(() => {
    const doomed = pick(['', 'cd', 'rest']);
    const kept = pick(['Start ', '- [ ] task ', 'word', '🚀']);
    const typed = phrase();
    const letters = [...typed];
    const keys = doomed && chance() < 0.7 ? [...doomed].map(() => pick(['Backspace', 'Delete'])) : [];
    const removed = keys.length ? doomed : '';
    // The page holds the doomed text around the caret, so that every Backspace and Delete has its letter there.
    const back = keys.filter((key) => key === 'Backspace').length;
    return { kept, doomed, caret: back, removed, keys: [...keys, ...letters], typed };
  });
  const start = authors.map((author) => author.kept + author.doomed).join(gap);
  const right = authors.map((author) => author.kept + author.typed + (author.removed ? '' : author.doomed)).join(gap);
  const carets = [authors[0].kept.length + authors[0].caret, authors[0].kept.length + authors[0].doomed.length + gap.length + authors[1].kept.length + authors[1].caret];
  return { authors, start, right, carets };
}

async function run(LiveSession, seed) {
  const chance = random(seed);
  const clock = new Clock();
  const { authors, start, right, carets } = scenario(chance);
  const suggested = 'the agent rewrites this';
  const tail = `\n\n${suggested}`;
  const server = new Server(title + start + tail, clock, chance);
  Stream.server = server;
  globalThis.window = { setTimeout: clock.set, clearTimeout: clock.clear };
  globalThis.EventSource = Stream;
  globalThis.fetch = (path, options) => new Promise((answer) => {
    clock.set(() => {
      const reply = path.endsWith('/steps') ? server.step(JSON.parse(options.body)) : { status: 204, json: null };
      clock.set(() => answer(new Response(reply.json && JSON.stringify(reply.json), { status: reply.status })), server.delay());
    }, server.delay());
  });
  const editors = authors.map((_, index) => {
    const session = new LiveSession('/v1/folder/notebooks/n/pages/p.md/live', () => 'csrf', server.snapshot(`c-${index}`));
    session.start();
    const editor = new Editor(session, title.length);
    editor.dispatch({ selection: { anchor: carets[index] } });
    return editor;
  });
  let end = 0;
  for (const [index, author] of authors.entries()) {
    let at = 5 + chance() * 50;
    for (const key of author.keys) {
      clock.set(() => editors[index].press(key), at);
      at += chance() < 0.3 ? 0 : chance() * 80;
    }
    end = Math.max(end, at);
  }
  clock.set(() => server.suggest(suggested, 'better words'), chance() * end);
  await clock.runUntil(end + 8_000);
  const expected = right + tail;
  for (const [name, text] of [['the server', server.text.slice(title.length)], ['the first editor', editors[0].state.doc.toString()], ['the second editor', editors[1].state.doc.toString()]]) {
    assert.equal(text, expected, `seed ${seed}: ${name} has the wrong text`);
  }
}

const vite = await createServer({ root: frontend, configFile: false, logLevel: 'error', appType: 'custom', server: { middlewareMode: true, hmr: false, watch: null }, optimizeDeps: { noDiscovery: true } });
try {
  const { LiveSession } = await vite.ssrLoadModule('/src/live/session.ts');
  const only = process.argv[2];
  const first = only ? Number(only) : Math.floor(Math.random() * 1e9);
  const count = only ? 1 : runs;
  for (let seed = first; seed < first + count; seed++) {
    try {
      await run(LiveSession, seed);
    } catch (error) {
      console.error(`Two people typing: seed ${seed} failed. Repeat it with: node frontend/e2e/live-merge.test.mjs ${seed}`);
      throw error;
    }
  }
  console.log(`Two people typing kept every letter in place in ${count} runs (seeds from ${first}).`);
} finally {
  await vite.close();
}

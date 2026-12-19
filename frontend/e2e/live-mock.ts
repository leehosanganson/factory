import type { Page, Route } from '@playwright/test';
import { ChangeSet, Text } from '@codemirror/state';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import type { ChangeSetJSON, Snapshot, Step, StepsRequest, User } from '../src/live/contract.js';

// A live page server for browser specs, built on Playwright routes. It follows docs/roadmap/live-editing-contract.md
// for one page: GET P opens a client, P/events serves the event stream, P/steps applies changes in order or answers
// stale_rev, and P/presence answers 204. Several pages can share one mock. Shapes start from the contract fixtures.
//
// A fulfilled route cannot stay open, so each stream request is held until there is something to send (or a second
// passes), answered, and closed; the stream asks the browser to reconnect at once, which it does with Last-Event-ID.

const fixtures = fileURLToPath(new URL('../../docs/roadmap/live-editing-fixtures/', import.meta.url));
const fixture = <T>(name: string): T => JSON.parse(readFileSync(fixtures + name, 'utf8')) as T;

type Frame = { seq: number; type: string; data: unknown };
type Posted = { key: string | undefined; csrf: string | undefined; body: StepsRequest };

const sha = (text: string) => createHash('sha256').update(text).digest('hex');

export class LiveMock {
  text: string;
  rev = 0;
  seq = 0;
  epoch = 'epoch-1';
  // posts records every steps POST as it arrived, accepted or not.
  readonly posts: Posted[] = [];
  // refused lists the error codes the live routes answered, in order.
  readonly refused: string[] = [];
  presence = 0;
  // streamsRefused counts event streams refused with HTTP 404 because the mock forgot their client.
  streamsRefused = 0;
  // offline makes every live route fail as a lost network would.
  offline = false;
  // forbidden makes the steps route refuse with a plain 403 and no JSON, as a failed CSRF check does.
  forbidden = false;
  private log: Step[] = [];
  private frames: Frame[] = [];
  private clients = 0;
  // known lists the clients the mock still remembers; drop forgets them all.
  private known = new Set<string>();
  private wake: (() => void)[] = [];
  private answers = new Map<string, { status: number; json: unknown }>();
  private held: { client: string; release: () => void }[] = [];
  private holding = new Set<string>();

  constructor(text: string) {
    this.text = text;
  }

  // attach serves the live routes of notebook/file to one page. Each open is a new client, named client-1, client-2...
  async attach(page: Page, notebook: string, file: string, user: User = { id: 'u-ana', name: 'Ana', kind: 'person' }) {
    const path = `/ui/api/v1/folder/notebooks/${encodeURIComponent(notebook)}/pages/${encodeURIComponent(file)}/live`;
    const at = (suffix: string) => (url: URL) => url.pathname === path + suffix;
    await page.route(at(''), (route) => this.open(route, user));
    await page.route(at('/events'), (route) => this.events(route));
    await page.route(at('/steps'), (route) => this.steps(route, user));
    await page.route(at('/presence'), (route) => {
      if (this.offline) return route.abort('internetdisconnected');
      if (!this.known.has((route.request().postDataJSON() as { client_id: string }).client_id)) return this.error(route, 404, 'not_found');
      this.presence++;
      return route.fulfill({ status: 204 });
    });
  }

  // hold keeps the steps POSTs of one client unanswered until release is called.
  hold(client: string) {
    this.holding.add(client);
  }

  release(client: string) {
    this.holding.delete(client);
    for (const held of this.held.filter((entry) => entry.client === client)) held.release();
    this.held = this.held.filter((entry) => entry.client !== client);
  }

  // restart starts a new epoch, as an API restart without a persisted log would. Open streams get resync.
  restart() {
    this.epoch = `epoch-${Number(this.epoch.split('-')[1]) + 1}`;
    this.rev = 0;
    this.seq = 0;
    this.log = [];
    this.frames = [];
    this.answers.clear();
    this.notify();
  }

  // openCount is how many times the page was opened, one client each.
  get openCount() {
    return this.clients;
  }

  // drop forgets every client, as a server does after it restarts or drops an idle page: steps and presence from them
  // answer not_found and their event streams answer HTTP 404. The page's text and log are kept.
  drop() {
    this.known.clear();
    this.notify();
  }

  // remote applies a change from another person, as if their tab sent it.
  remote(changes: ChangeSetJSON) {
    this.apply({ epoch: this.epoch, base_rev: this.rev, client_id: 'c-ben-1', step_id: `remote-${this.rev}`, changes }, { id: 'u-ben', name: 'Ben', kind: 'person' });
  }

  private notify() {
    for (const wake of this.wake.splice(0)) wake();
  }

  private snapshot(user: User): Snapshot {
    const template = fixture<Snapshot>('response-open.json');
    this.clients++;
    this.known.add(`client-${this.clients}`);
    return {
      ...template,
      epoch: this.epoch,
      rev: this.rev,
      seq: this.seq,
      text: this.text,
      hash: sha(this.text),
      saved_rev: this.rev,
      participants: [],
      suggestions: [],
      delegations: [],
      you: { client_id: `client-${this.clients}`, user, can_edit: true },
    };
  }

  private open(route: Route, user: User) {
    if (this.offline) return route.abort('internetdisconnected');
    return route.fulfill({ json: this.snapshot(user) });
  }

  private async events(route: Route) {
    if (this.offline) return route.abort('internetdisconnected');
    const url = new URL(route.request().url());
    let epoch = url.searchParams.get('epoch') ?? '';
    let from = Number(url.searchParams.get('from_seq'));
    const last = route.request().headers()['last-event-id'];
    if (last) {
      const at = last.lastIndexOf(':');
      epoch = last.slice(0, at);
      from = Number(last.slice(at + 1));
    }
    const client = url.searchParams.get('client_id') ?? '';
    if (!this.known.has(client)) {
      this.streamsRefused++;
      return this.error(route, 404, 'not_found');
    }
    if (epoch === this.epoch && !this.frames.some((frame) => frame.seq > from)) {
      await new Promise<void>((resolve) => {
        const timer = setTimeout(resolve, 1000);
        this.wake.push(() => {
          clearTimeout(timer);
          resolve();
        });
      });
    }
    if (this.offline) return route.abort('internetdisconnected').catch(() => {});
    // A client dropped while its stream was held gets the stream closed, and its next request is refused.
    if (!this.known.has(client)) return route.fulfill({ status: 200, headers: { 'Content-Type': 'text/event-stream' }, body: 'retry: 20\n\n' }).catch(() => {});
    let body = 'retry: 20\n\n';
    if (epoch !== this.epoch) {
      const resync = fixture<{ data: object }>('event-resync.json');
      body += `event: resync\ndata: ${JSON.stringify({ ...resync.data, reason: 'epoch_changed', epoch: this.epoch })}\n\n`;
    } else {
      for (const frame of this.frames.filter((entry) => entry.seq > from)) {
        body += `event: ${frame.type}\nid: ${this.epoch}:${frame.seq}\ndata: ${JSON.stringify(frame.data)}\n\n`;
      }
    }
    // A page that closed while its stream was held has nothing left to answer.
    await route.fulfill({ status: 200, headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' }, body }).catch(() => {});
  }

  private error(route: Route, status: number, code: string, extra: object = {}) {
    this.refused.push(code);
    return route.fulfill({ status, json: { error: { code, message: `Mock refused: ${code}` }, ...extra } });
  }

  private async steps(route: Route, user: User) {
    const request = route.request();
    const body = request.postDataJSON() as StepsRequest;
    const headers = request.headers();
    this.posts.push({ key: headers['idempotency-key'], csrf: headers['x-csrf-token'], body });
    if (this.holding.has(body.client_id)) await new Promise<void>((release) => this.held.push({ client: body.client_id, release }));
    if (this.offline) return route.abort('internetdisconnected');
    if (!headers['x-csrf-token'] || this.forbidden) return route.fulfill({ status: 403, body: 'Forbidden' });
    if (headers['idempotency-key'] !== body.step_id) return this.error(route, 400, 'invalid_request');
    if (!this.known.has(body.client_id)) return this.error(route, 404, 'not_found');
    const earlier = this.answers.get(body.step_id);
    if (earlier) return route.fulfill(earlier);
    if (body.epoch !== this.epoch) return this.error(route, 409, 'epoch_changed', { epoch: this.epoch, rev: this.rev });
    if (body.base_rev > this.rev) return this.error(route, 400, 'invalid_changes');
    if (body.base_rev < this.rev) {
      return this.error(route, 409, 'stale_rev', { epoch: this.epoch, rev: this.rev, steps: this.log.filter((step) => step.rev > body.base_rev) });
    }
    const changes = ChangeSet.fromJSON(body.changes);
    if (changes.length !== this.text.length) return this.error(route, 400, 'invalid_changes');
    const answer = { status: 200, json: this.apply(body, user) };
    this.answers.set(body.step_id, answer);
    return route.fulfill(answer);
  }

  private apply(body: StepsRequest, author: User) {
    this.text = ChangeSet.fromJSON(body.changes).apply(Text.of(this.text.split('\n'))).toString();
    this.rev++;
    this.seq++;
    const step: Step = { rev: this.rev, client_id: body.client_id, step_id: body.step_id, author, changes: body.changes, at: new Date().toISOString() };
    this.log.push(step);
    this.frames.push({ seq: this.seq, type: 'steps', data: { epoch: this.epoch, seq: this.seq, steps: [step] } });
    const answer = { rev: this.rev, seq: this.seq };
    this.notify();
    // The text is written to disk a moment later, as the session's flush does.
    const rev = this.rev;
    const epoch = this.epoch;
    setTimeout(() => {
      if (epoch !== this.epoch || rev !== this.rev) return;
      this.seq++;
      const { commit: _commit, ...saved } = fixture<{ data: { commit?: string } }>('event-saved.json').data;
      this.frames.push({ seq: this.seq, type: 'saved', data: { ...saved, seq: this.seq, rev, hash: sha(this.text), committed: false, at: new Date().toISOString() } });
      this.notify();
    }, 300);
    return answer;
  }
}

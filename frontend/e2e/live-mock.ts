import type { Page, Route } from '@playwright/test';
import { ChangeSet, Text } from '@codemirror/state';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import type { ChangeSetJSON, CommentRequest, Cursor, Delegation, DelegationRequest, DelegationStatus, PageComment, Participant, Snapshot, Step, StepsRequest, Suggestion, SuggestionDecisionResponse, User } from '../src/live/contract.js';

// A live page server for browser specs, built on Playwright routes. It follows docs/roadmap/live-editing-contract.md
// for one page: GET P opens a client, P/events serves the event stream, P/steps applies changes in order or answers
// stale_rev, P/presence answers 204, and P/suggestions/... keeps and drops suggestions. Several pages can share one
// mock. Shapes start from the contract fixtures. A spec adds other people (join, move), agent suggestions (suggest)
// and delegations (delegate) as the server would announce them. The notebook's delegation routes start, read and cancel
// delegations as internal/api/livedelegations.go does, and a started one runs a short script (see run).
//
// A fulfilled route cannot stay open, so each stream request is held until there is something to send (or idle
// passes), answered, and closed; the stream asks the browser to reconnect at once, which it does with Last-Event-ID.

const fixtures = fileURLToPath(new URL('../../docs/roadmap/live-editing-fixtures/', import.meta.url));
const fixture = <T>(name: string): T => JSON.parse(readFileSync(fixtures + name, 'utf8')) as T;

type Frame = { seq: number; type: string; data: unknown };
type Posted = { key: string | undefined; csrf: string | undefined; body: StepsRequest };
type Decided = { path: string; key: string | undefined; csrf: string | undefined; body: { epoch: string; ids?: string[] } };
type Commented = { method: string; path: string; key: string | undefined; csrf: string | undefined; body: Partial<CommentRequest> | null };
type Delegated = { key: string | undefined; csrf: string | undefined; body: DelegationRequest };
// An agent's change in a scripted run: replace the first occurrence of find with insert.
type Edit = { find: string; insert: string };

export const agentUser: User = { id: 'agent-research', name: 'Research agent', kind: 'agent' };
// The server's participant palette (internal/livepage), in order of joining.
const palette = ['#5e6ad2', '#d9730d', '#0f7b6c', '#e03e3e', '#9065b0', '#2f80ed', '#c4554d', '#448361'];

let notes = 0;

const sha = (text: string) => createHash('sha256').update(text).digest('hex');

export class LiveMock {
  text: string;
  rev = 0;
  seq = 0;
  epoch = 'epoch-1';
  assetID?: string;
  // identity says which note this is, whatever its name, text or epoch. Each mock is another note.
  identity = `note-${++notes}`;
  // file is the page's file name once rename gave it another one, or null after remove. Until then attach's name holds.
  file?: string | null;
  // busy is how many of the next opens are refused, with busyAs: a server that restarts or cannot reach the note now.
  busy = 0;
  busyAs: 404 | 503 = 503;
  // opening holds the answers of the next opens until it is resolved.
  opening: Promise<void> = Promise.resolve();
  // posts records every steps POST as it arrived, accepted or not.
  readonly posts: Posted[] = [];
  // decisions records every keep and drop POST as it arrived.
  readonly decisions: Decided[] = [];
  // suggestions holds every suggestion with its positions at the current revision; decided ones stay for the record.
  readonly suggestions: Suggestion[] = [];
  // comments holds every comment with its positions at the current revision, and commented every comment call as it
  // arrived.
  readonly comments: PageComment[] = [];
  readonly commented: Commented[] = [];
  // failComments makes the next N comment calls act and then lose the answer, as a network that drops just then does.
  failComments = 0;
  private participants = new Map<string, Participant>();
  private delegations = new Map<string, Delegation>();
  private ids = 0;
  // lastClient is the client each page opened last, which the server knows a page's decisions came from.
  private lastClient = new Map<Page, string>();
  // refused lists the error codes the live routes answered, in order.
  readonly refused: string[] = [];
  // delegated records every delegation POST as it arrived, and cancels every cancel POST's delegation id.
  readonly delegated: Delegated[] = [];
  readonly cancels: string[] = [];
  // run is the script a started delegation follows: 'finish' moves it to working, then makes edits as suggestions and
  // ends it done; 'hold' leaves it working until a spec calls finish, or someone cancels it.
  run: 'finish' | 'hold' = 'finish';
  edits: Edit[] = [];
  // agentLabels names the configured agents, as the server's agent choices do.
  agentLabels: Record<string, string> = {};
  // executionReady false refuses new delegations with execution_not_ready, as a server whose agents cannot run does.
  executionReady = true;
  // failDelegations makes the next N delegation POSTs fail as a lost network would, after they are recorded.
  failDelegations = 0;
  presence = 0;
  // placing holds the answers to cursors until it is resolved.
  placing: Promise<void> = Promise.resolve();
  // presenceFrom lists the client of each presence POST the mock accepted, in order.
  readonly presenceFrom: string[] = [];
  // cursorSent is the cursor in the last accepted presence POST, null when it took the cursor off the page.
  cursorSent: unknown;
  // disk is the text in the page's file: what page lists and searches read. A page is saved a moment after a change.
  // With savesSoon false it is saved only when asked to, as on a server while people are still typing.
  disk: string;
  savesSoon = true;
  // saving holds the answers of the save route until it is resolved.
  saving: Promise<void> = Promise.resolve();
  // canEdit is what each new client may do; false opens the page read-only, and decisions are refused with read_only.
  canEdit = true;
  // failDecisions makes the next N keep and drop POSTs fail as a lost network would, after they are recorded.
  failDecisions = 0;
  // users says who opened each client, so a comment's messages say which are the reader's own.
  private users = new Map<string, string>();
  // streamsRefused counts event streams refused with HTTP 404 because the mock forgot their client.
  streamsRefused = 0;
  // idle is how many milliseconds a stream with nothing to send is held. The app shows Offline after a second without one.
  idle = 1000;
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
  // sent holds the last event ID each stream address was given. An EventSource that reconnects by itself returns it in
  // Last-Event-ID, but Playwright leaves that header out of the requests it intercepts.
  private sent = new Map<string, string>();
  private answers = new Map<string, { status: number; json: unknown; fingerprint?: string }>();
  private held: { client: string; release: () => void }[] = [];
  private holding = new Set<string>();

  constructor(text: string) {
    this.text = text;
    this.disk = text;
  }

  // attach serves the live routes of notebook/file to one page. Each open is a new client, named client-1, client-2...
  async attach(page: Page, notebook: string, file: string, user: User = { id: 'u-ana', name: 'Ana', kind: 'person' }) {
    const pathOf = (name: string) => `/ui/api/v1/folder/notebooks/${encodeURIComponent(notebook)}/pages/${encodeURIComponent(name)}/live`;
    const path = pathOf(file);
    const now = () => (this.file === null ? '' : pathOf(this.file ?? file));
    // A renamed or removed page is not at its old address any more, so the notebook's own route answers there.
    const at = (suffix: string) => (url: URL) => url.pathname === now() + suffix;
    await page.route((url) => !!this.assetID && url.pathname === `/ui/api/v1/assets/${this.assetID}`, (route) => {
      if (this.offline) return route.abort('internetdisconnected');
      if (this.file === null) return this.error(route, 404, 'not_found');
      return route.fulfill({ json: { asset_id: this.assetID, kind: 'page', title: 'Renovation plan', project: notebook, file: this.file ?? file } });
    });
    await page.route(at(''), (route) => this.open(route, user, page));
    await page.route(at('/events'), (route) => this.events(route, now));
    await page.route(at('/steps'), (route) => this.steps(route, user, now));
    await page.route((url) => url.pathname.startsWith(path + '/suggestions/'), (route) => this.decide(route, page, path, user));
    await page.route((url) => url.pathname.startsWith(path + '/comments'), (route) => this.comment(route, path, user));
    const delegations = `/ui/api/v1/folder/notebooks/${encodeURIComponent(notebook)}/delegations`;
    await page.route((url) => url.pathname === delegations || url.pathname.startsWith(delegations + '/'), (route) => this.delegation(route, delegations, notebook, user));
    await page.route(at('/save'), (route) => this.save(route));
    await page.route(at('/presence'), async (route) => {
      await this.placing;
      if (!at('/presence')(new URL(route.request().url()))) return this.error(route, 404, 'not_found');
      if (this.offline) return route.abort('internetdisconnected');
      const { client_id: client, cursor } = route.request().postDataJSON() as { client_id: string; cursor: unknown };
      if (!this.known.has(client)) return this.error(route, 404, 'not_found');
      this.presence++;
      this.cursorSent = cursor;
      this.presenceFrom.push(client);
      return route.fulfill({ status: 204 });
    });
  }

  // save answers POST P/save.
  private async save(route: Route) {
    const { epoch } = route.request().postDataJSON() as { epoch: string };
    const headers = route.request().headers();
    if (!headers['idempotency-key'] || !headers['x-csrf-token']) return this.error(route, 400, 'invalid_request');
    if (epoch !== this.epoch) return this.error(route, 409, 'epoch_changed', { epoch: this.epoch, rev: this.rev });
    await this.saving;
    this.disk = this.text;
    return route.fulfill({ json: { rev: this.rev, hash: sha(this.text), committed: true } });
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

  // rename gives the page another file name, and remove takes it away. Open streams are told it moved and end; the old
  // address then answers not_found. The page's text, log and epoch are kept, as the server keeps a renamed note's.
  rename(file: string) {
    this.file = file;
    this.notify();
  }

  remove() {
    this.file = null;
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
    this.users.set(`client-${this.clients}`, user.id);
    return {
      ...template,
      asset_id: this.assetID,
      identity: this.identity,
      epoch: this.epoch,
      rev: this.rev,
      seq: this.seq,
      text: this.text,
      hash: sha(this.text),
      saved_rev: this.rev,
      participants: [...this.participants.values()].map((participant) => ({ ...participant })),
      comments: this.comments.map((comment) => this.seenBy(comment, user.id)),
      suggestions: this.suggestions.filter((suggestion) => suggestion.status === 'open' || suggestion.status === 'outdated').map((suggestion) => ({ ...suggestion })),
      delegations: [...this.delegations.values()],
      you: { client_id: `client-${this.clients}`, user, can_edit: this.canEdit },
    };
  }

  private async open(route: Route, user: User, page: Page) {
    await this.opening;
    if (this.offline) return route.abort('internetdisconnected');
    if (this.busy > 0) {
      this.busy--;
      return this.error(route, this.busyAs, this.busyAs === 404 ? 'not_found' : 'notebook_unavailable');
    }
    const snapshot = this.snapshot(user);
    this.lastClient.set(page, snapshot.you.client_id);
    return route.fulfill({ json: snapshot });
  }

  // join adds another tab to the page, as when Ben opens it, with an optional cursor at the current revision.
  join(clientID: string, user: User, cursor?: { anchor: number; head: number }) {
    const color = palette[this.participants.size % palette.length];
    this.participants.set(clientID, { client_id: clientID, user, color, can_edit: true, cursor: cursor ? { ...cursor, rev: this.rev } : null });
    this.notify();
  }

  // move sends another tab's cursor, at the current revision.
  move(clientID: string, cursor: { anchor: number; head: number } | null) {
    const participant = this.participants.get(clientID)!;
    participant.cursor = cursor ? { ...cursor, rev: this.rev } : null;
    this.notify();
  }

  leave(clientID: string) {
    this.participants.delete(clientID);
    this.notify();
  }

  // suggest adds an agent's suggestion to replace from..to with insert, at the current revision.
  suggest(from: number, to: number, insert: string, author: User = agentUser, delegation = 'd-1'): string {
    const id = `s-${++this.ids}`;
    const suggestion: Suggestion = { id, author, delegation_id: delegation, from, to, insert, deleted: this.text.slice(from, to), status: 'open', created_rev: this.rev, created_at: new Date().toISOString() };
    this.suggestions.push(suggestion);
    this.emitSuggestion('suggestion.create', suggestion);
    return id;
  }

  // seenBy is a comment as one person gets it: their own messages are marked.
  private seenBy(comment: PageComment, user: string): PageComment {
    return { ...comment, messages: comment.messages.map((message) => ({ ...message, mine: message.author === user })) };
  }

  private emitComment(comment: PageComment) {
    this.seq++;
    this.frames.push({ seq: this.seq, type: 'comment', data: { seq: this.seq, rev: this.rev, comment: this.seenBy(comment, '') } });
    this.notify();
  }

  // addComment adds a comment on the first place of quote, as another person's tab would.
  addComment(quote: string, body: string, author: User = { id: 'u-ben', name: 'Ben', kind: 'person' }): PageComment {
    const from = this.text.indexOf(quote);
    const now = new Date().toISOString();
    const comment: PageComment = { id: `pc-${++this.ids}`, from, to: from + quote.length, quote, detached: false, resolved: false, created_at: now, messages: [] };
    this.comments.push(comment);
    this.addMessage(comment, body, author);
    return comment;
  }

  // addMessage adds a reply to a comment.
  addMessage(comment: PageComment, body: string, author: User = { id: 'u-ben', name: 'Ben', kind: 'person' }) {
    comment.messages.push({ id: `cm-${++this.ids}`, author: author.id, author_name: author.name, body, created_at: new Date().toISOString(), mine: false });
    this.emitComment(comment);
  }

  private removeComment(comment: PageComment) {
    this.comments.splice(this.comments.indexOf(comment), 1);
    this.seq++;
    this.frames.push({ seq: this.seq, type: 'comment_removed', data: { seq: this.seq, id: comment.id } });
    this.notify();
  }

  // comment answers POST P/comments, .../{id}/replies, /resolve and /reopen, and DELETE .../{id}/messages/{mid}, with
  // the words of internal/livepage/comments.go.
  private comment(route: Route, path: string, user: User) {
    const request = route.request();
    const headers = request.headers();
    const [id, action, message] = new URL(request.url()).pathname.slice(path.length + '/comments'.length).split('/').slice(1).map(decodeURIComponent);
    const body = request.method() === 'POST' ? request.postDataJSON() as Partial<CommentRequest> : null;
    const key = headers['idempotency-key'];
    this.commented.push({ method: request.method(), path: [id, action, message].filter(Boolean).join('/'), key, csrf: headers['x-csrf-token'], body });
    const refuse = (status: number, code: string, text: string, extra: object = {}) => {
      this.refused.push(code);
      return route.fulfill({ status, json: { error: { code, message: text }, ...extra } });
    };
    if (this.offline) return route.abort('internetdisconnected');
    if (!headers['x-csrf-token']) return route.fulfill({ status: 403, body: 'Forbidden' });
    if (!this.canEdit) return refuse(403, 'read_only', 'You can read this page but not change it.');
    const send = (status: number, json?: unknown) => {
      if (this.failComments > 0) {
        this.failComments--;
        return route.abort('internetdisconnected');
      }
      return route.fulfill(json ? { status, json } : { status });
    };
    const answer = (status: number, json?: unknown) => {
      if (key) this.answers.set(`comment:${key}`, { status, json });
      return send(status, json);
    };
    if (body) {
      if (!key || !/^[A-Za-z0-9_-]{1,128}$/.test(key)) return this.error(route, 400, 'invalid_request');
      const earlier = this.answers.get(`comment:${key}`);
      if (earlier) return send(earlier.status, earlier.json);
    }
    if (body && action !== 'resolve' && action !== 'reopen') {
      const length = Array.from(body.body?.trim() ?? '').length;
      if (length < 1 || length > 4000) return refuse(400, 'invalid_request', 'A comment must be 1 to 4,000 characters.');
    }
    if (!id) {
      const sent = body as CommentRequest;
      if (sent.epoch !== this.epoch) return this.error(route, 409, 'epoch_changed', { epoch: this.epoch, rev: this.rev });
      let [from, to] = [sent.from, sent.to];
      for (const step of this.log.filter((entry) => entry.rev > sent.rev)) {
        const changes = ChangeSet.fromJSON(step.changes);
        [from, to] = [changes.mapPos(from, 1), changes.mapPos(to, -1)];
      }
      if (to <= from) return refuse(409, 'target_changed', 'The text you selected was deleted.');
      const comment = this.addComment(this.text.slice(from, to), sent.body.trim(), user);
      [comment.from, comment.to] = [from, to];
      return answer(201, this.seenBy(comment, user.id));
    }
    const comment = this.comments.find((entry) => entry.id === id);
    if (!comment) return refuse(404, 'not_found', 'This comment is no longer on the page.');
    if (action === 'messages') {
      const found = comment.messages.find((entry) => entry.id === message);
      if (!found) return refuse(404, 'not_found', 'This comment is no longer on the page.');
      if (found.author !== user.id) return refuse(403, 'forbidden', 'You can delete only your own messages.');
      if (comment.messages[0] === found) this.removeComment(comment);
      else {
        comment.messages.splice(comment.messages.indexOf(found), 1);
        this.emitComment(comment);
      }
      return answer(204);
    }
    if (action === 'replies') {
      this.addMessage(comment, body!.body!.trim(), user);
      return answer(201, this.seenBy(comment, user.id));
    }
    comment.resolved = action === 'resolve';
    if (comment.resolved) comment.resolved_by_name = user.name;
    else delete comment.resolved_by_name;
    this.emitComment(comment);
    return answer(200, this.seenBy(comment, user.id));
  }

  // delegate sets a delegation's status and activity, as the agent's run moves on.
  delegate(status: DelegationStatus, activity?: string, id = 'd-1') {
    const template = fixture<{ data: { delegation: Delegation } }>('event-delegation-status.json').data.delegation;
    const { activity: _activity, ...rest } = this.delegations.get(id) ?? { ...template, id, agent: agentUser };
    const delegation: Delegation = { ...rest, status, ...(activity ? { activity } : {}), updated_at: new Date().toISOString() };
    this.delegations.set(id, delegation);
    this.emitDelegation(status === 'queued' || status === 'working' ? 'delegation.status' : 'delegation.done', delegation);
    return delegation;
  }

  // delegation is the mock's current state of one delegation.
  delegationOf(id: string): Delegation | undefined {
    return this.delegations.get(id);
  }

  private emitSuggestion(type: string, suggestion: Suggestion) {
    this.seq++;
    this.frames.push({ seq: this.seq, type, data: { seq: this.seq, rev: this.rev, suggestion: { ...suggestion } } });
    this.notify();
  }

  // decide answers P/suggestions/{id}/keep, .../drop, P/suggestions/keep-all and .../drop-all as the contract says.
  // A keep applies the replacement as a step authored by the person, from the client their page last opened.
  private decide(route: Route, page: Page, path: string, user: User) {
    const request = route.request();
    const headers = request.headers();
    const body = request.postDataJSON() as { epoch: string; ids?: string[] };
    const tail = new URL(request.url()).pathname.slice(path.length + '/suggestions/'.length);
    this.decisions.push({ path: tail, key: headers['idempotency-key'], csrf: headers['x-csrf-token'], body });
    if (this.offline) return route.abort('internetdisconnected');
    if (this.failDecisions > 0) {
      this.failDecisions--;
      return route.abort('internetdisconnected');
    }
    if (!headers['x-csrf-token']) return route.fulfill({ status: 403, body: 'Forbidden' });
    if (!headers['idempotency-key']) return this.error(route, 400, 'invalid_request');
    const earlier = this.answers.get(headers['idempotency-key']);
    if (earlier) return route.fulfill(earlier);
    if (body.epoch !== this.epoch) return this.error(route, 409, 'epoch_changed', { epoch: this.epoch, rev: this.rev });
    if (!this.canEdit) return this.error(route, 403, 'read_only');
    const batch = tail === 'keep-all' || tail === 'drop-all';
    const keep = batch ? tail === 'keep-all' : tail.endsWith('/keep');
    const ids = batch ? body.ids ?? [] : [decodeURIComponent(tail.slice(0, tail.lastIndexOf('/')))];
    const targets = ids.map((id) => this.suggestions.find((suggestion) => suggestion.id === id));
    if (targets.some((target) => !target)) return this.error(route, 404, 'not_found');
    const want = keep ? 'kept' : 'dropped';
    if (!batch) {
      const status = targets[0]!.status;
      if (keep && status === 'outdated') return this.error(route, 409, 'suggestion_outdated');
      if ((status === 'kept' || status === 'dropped') && status !== want) return this.error(route, 409, 'suggestion_resolved');
    }
    for (const suggestion of targets as Suggestion[]) {
      if (suggestion.status !== 'open' && !(suggestion.status === 'outdated' && !keep && !batch)) continue;
      if (keep) {
        const changes = ChangeSet.of([{ from: suggestion.from, to: suggestion.to, insert: suggestion.insert }], this.text.length).toJSON() as ChangeSetJSON;
        this.apply({ epoch: this.epoch, base_rev: this.rev, client_id: this.lastClient.get(page) ?? 'client-1', step_id: `keep-${suggestion.id}`, changes }, user, suggestion.id);
        suggestion.to = suggestion.from + suggestion.insert.length;
      }
      suggestion.status = want;
      suggestion.decided_by = user;
      suggestion.decided_at = new Date().toISOString();
      this.emitSuggestion('suggestion.resolve', suggestion);
    }
    const answer = { status: 200, json: { rev: this.rev, seq: this.seq, suggestions: targets.map((target) => ({ ...target! })) } satisfies SuggestionDecisionResponse };
    this.answers.set(headers['idempotency-key'], answer);
    return route.fulfill(answer);
  }

  // delegation answers POST delegations, GET delegations/{id} and POST delegations/{id}/cancel as the server does.
  private delegation(route: Route, base: string, notebook: string, user: User) {
    const request = route.request();
    const headers = request.headers();
    const tail = new URL(request.url()).pathname.slice(base.length);
    if (request.method() === 'GET') {
      const found = this.delegations.get(decodeURIComponent(tail.slice(1)));
      return found ? route.fulfill({ json: found }) : this.error(route, 404, 'not_found');
    }
    if (tail.endsWith('/cancel')) {
      const id = decodeURIComponent(tail.slice(1, -'/cancel'.length));
      this.cancels.push(id);
      if (!headers['x-csrf-token']) return route.fulfill({ status: 403, body: 'Forbidden' });
      if (!this.canEdit) return this.error(route, 403, 'read_only');
      const found = this.delegations.get(id);
      if (!found) return this.error(route, 404, 'not_found');
      if (found.status === 'done' || found.status === 'failed' || found.status === 'cancelled') return this.error(route, 409, 'delegation_finished');
      return route.fulfill({ json: this.delegate('cancelled', undefined, id) });
    }
    const body = request.postDataJSON() as DelegationRequest;
    const key = headers['idempotency-key'];
    this.delegated.push({ key, csrf: headers['x-csrf-token'], body });
    if (this.offline) return route.abort('internetdisconnected');
    if (this.failDelegations > 0) {
      this.failDelegations--;
      return route.abort('internetdisconnected');
    }
    if (!headers['x-csrf-token']) return route.fulfill({ status: 403, body: 'Forbidden' });
    if (!this.canEdit) return this.error(route, 403, 'read_only');
    if (!key || !/^[A-Za-z0-9_-]{1,128}$/.test(key)) return this.error(route, 400, 'invalid_request');
    const fingerprint = JSON.stringify(body);
    const earlier = this.answers.get(`delegation:${key}`);
    if (earlier) {
      if (earlier.fingerprint !== fingerprint) return this.error(route, 409, 'idempotency_conflict');
      return route.fulfill({ status: earlier.status, json: earlier.json });
    }
    const target = body.target;
    const instruction = body.instruction ?? '';
    if (!instruction.trim() || Buffer.byteLength(instruction) > 4096) return this.error(route, 400, 'invalid_request');
    if (body.parent_id && !['done', 'failed', 'cancelled'].includes(this.delegations.get(body.parent_id)?.status ?? '')) return this.error(route, 400, 'invalid_request');
    if (target.kind === 'card' || body.result === 'pr') return this.error(route, 501, 'not_supported');
    if (body.agent !== 'automatic' && !(body.agent in this.agentLabels)) return this.error(route, 400, 'invalid_request');
    if (!this.executionReady) return this.error(route, 503, 'execution_not_ready');
    if (target.kind === 'selection') {
      let [from, to] = [target.from, target.to];
      for (const step of this.log.filter((entry) => entry.rev > target.rev)) {
        const changes = ChangeSet.fromJSON(step.changes);
        [from, to] = [changes.mapPos(from, 1), changes.mapPos(to, -1)];
      }
      if (this.text.slice(from, to) !== target.quote) return this.error(route, 409, 'target_changed');
    } else if (!this.sectionFound(target.heading_path)) return this.error(route, 409, 'target_changed');
    const id = `d-${++this.ids}`;
    const stamp = new Date().toISOString();
    const agent: User = body.agent === 'automatic' ? { id: 'automatic', name: 'Any agent', kind: 'agent' } : { id: body.agent, name: this.agentLabels[body.agent], kind: 'agent' };
    const delegation: Delegation = {
      id, notebook, page: body.page, target, agent, instruction, result: body.result, status: 'queued', activity: 'Waiting for an agent',
      ...(body.parent_id ? { parent_id: body.parent_id } : {}), requested_by: user, created_at: stamp, updated_at: stamp,
    };
    this.delegations.set(id, delegation);
    this.emitDelegation('delegation.status', delegation);
    const answer = { status: 201, json: delegation, fingerprint };
    this.answers.set(`delegation:${key}`, answer);
    this.script(id);
    return route.fulfill({ status: answer.status, json: answer.json });
  }

  // sectionFound is true when the page has a section under headingPath, read as the server reads headings.
  private sectionFound(headingPath: string[]) {
    const stack: { level: number; title: string }[] = [];
    for (const line of this.text.split('\n')) {
      const match = /^ {0,3}(#{1,6})[ \t]+(.*?)[ \t#]*$/.exec(line);
      if (!match) continue;
      const level = match[1].length;
      while (stack.length && stack[stack.length - 1].level >= level) stack.pop();
      stack.push({ level, title: match[2] });
      if (stack.length === headingPath.length && stack.every((entry, index) => entry.title === headingPath[index])) return true;
    }
    return false;
  }

  // script runs a started delegation as the server's watcher reports a job: working shortly after it starts, then, when
  // run is 'finish', its edits added as suggestions and the delegation done.
  private script(id: string) {
    setTimeout(() => {
      if (this.delegations.get(id)?.status !== 'queued') return;
      this.delegate('working', 'Making the change', id);
      if (this.run === 'finish') setTimeout(() => this.finish(id), 400);
    }, 200);
  }

  // finish ends a delegation that is at work: its edits become suggestions, and it is done with their ids.
  finish(id: string, edits: Edit[] = this.edits) {
    const delegation = this.delegations.get(id);
    if (!delegation || delegation.status === 'done' || delegation.status === 'failed' || delegation.status === 'cancelled') return;
    const ids = edits.map(({ find, insert }) => {
      const from = this.text.indexOf(find);
      return this.suggest(from, from + find.length, insert, delegation.agent, id);
    });
    const message = ids.length === 0 ? 'No changes: the agent left the page as it was.' : ids.length === 1 ? 'One change to review.' : `${ids.length} changes to review.`;
    this.end(id, 'done', { suggestion_ids: ids, message });
  }

  // fail ends a delegation that is at work as failed, with the activity line the server gives.
  fail(id: string, activity = "The agent couldn't finish this") {
    this.end(id, 'failed', undefined, activity);
  }

  private end(id: string, status: DelegationStatus, outcome?: Delegation['outcome'], activity?: string) {
    const { activity: _activity, outcome: _outcome, ...rest } = this.delegations.get(id)!;
    const delegation: Delegation = { ...rest, status, ...(activity ? { activity } : {}), ...(outcome ? { outcome } : {}), updated_at: new Date().toISOString() };
    this.delegations.set(id, delegation);
    this.emitDelegation('delegation.done', delegation);
  }

  private emitDelegation(type: string, delegation: Delegation) {
    this.seq++;
    this.frames.push({ seq: this.seq, type, data: { seq: this.seq, delegation } });
    this.notify();
  }

  private async events(route: Route, now: () => string) {
    if (this.offline) return route.abort('internetdisconnected');
    const url = new URL(route.request().url());
    let epoch = url.searchParams.get('epoch') ?? '';
    let from = Number(url.searchParams.get('from_seq'));
    const last = this.sent.get(url.search);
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
        const timer = setTimeout(resolve, this.idle);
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
    let sent = '';
    if (url.pathname !== `${now()}/events`) {
      body += `event: resync\ndata: ${JSON.stringify({ reason: 'moved', epoch: this.epoch })}\n\n`;
    } else if (epoch !== this.epoch) {
      const resync = fixture<{ data: object }>('event-resync.json');
      body += `event: resync\ndata: ${JSON.stringify({ ...resync.data, reason: 'epoch_changed', epoch: this.epoch })}\n\n`;
    } else {
      const reader = this.users.get(client) ?? '';
      for (const frame of this.frames.filter((entry) => entry.seq > from)) {
        const data = frame.type === 'comment' ? { ...frame.data as object, comment: this.seenBy((frame.data as { comment: PageComment }).comment, reader) } : frame.data;
        body += `event: ${frame.type}\nid: ${this.epoch}:${frame.seq}\ndata: ${JSON.stringify(data)}\n\n`;
        sent = `${this.epoch}:${frame.seq}`;
      }
      // After the replay the server names everyone on the page, with their cursors; these events carry no id.
      for (const participant of this.participants.values()) body += `event: participant.join\ndata: ${JSON.stringify({ participant })}\n\n`;
    }
    // A page that closed while its stream was held has nothing left to answer.
    await route.fulfill({ status: 200, headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' }, body })
      .then(() => { if (sent) this.sent.set(url.search, sent); }, () => {});
  }

  private error(route: Route, status: number, code: string, extra: object = {}) {
    this.refused.push(code);
    return route.fulfill({ status, json: { error: { code, message: `Mock refused: ${code}` }, ...extra } });
  }

  private async steps(route: Route, user: User, now: () => string) {
    const request = route.request();
    const body = request.postDataJSON() as StepsRequest;
    const headers = request.headers();
    this.posts.push({ key: headers['idempotency-key'], csrf: headers['x-csrf-token'], body });
    if (this.holding.has(body.client_id)) await new Promise<void>((release) => this.held.push({ client: body.client_id, release }));
    if (this.offline) return route.abort('internetdisconnected');
    if (!headers['x-csrf-token'] || this.forbidden) return route.fulfill({ status: 403, body: 'Forbidden' });
    if (new URL(request.url()).pathname !== `${now()}/steps`) return this.error(route, 404, 'not_found');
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

  private apply(body: StepsRequest, author: User, keptID?: string) {
    const changes = ChangeSet.fromJSON(body.changes);
    this.text = changes.apply(Text.of(this.text.split('\n'))).toString();
    this.rev++;
    this.seq++;
    const step: Step = { rev: this.rev, client_id: body.client_id, step_id: body.step_id, author, changes: body.changes, ...(keptID ? { suggestion_id: keptID } : {}), at: new Date().toISOString() };
    this.log.push(step);
    this.frames.push({ seq: this.seq, type: 'steps', data: { epoch: this.epoch, seq: this.seq, steps: [step] } });
    // Suggestions move with the text: one whose inside was edited is outdated. Cursors move too.
    for (const suggestion of this.suggestions) {
      if (suggestion.id === keptID || (suggestion.status !== 'open' && suggestion.status !== 'outdated')) continue;
      let touched = false;
      changes.iterChanges((fromA, toA, fromB, toB) => {
        if (fromA === toA ? fromB < toB && fromA > suggestion.from && fromA < suggestion.to : fromA < suggestion.to && toA > suggestion.from) touched = true;
      });
      if (suggestion.from === suggestion.to) suggestion.from = suggestion.to = changes.mapPos(suggestion.from, 1);
      else {
        suggestion.from = changes.mapPos(suggestion.from, 1);
        suggestion.to = Math.max(suggestion.from, changes.mapPos(suggestion.to, -1));
      }
      if (touched && suggestion.status === 'open') {
        suggestion.status = 'outdated';
        this.emitSuggestion('suggestion.update', suggestion);
      }
    }
    // Comments move too; one whose whole text was deleted is detached and says so.
    for (const comment of this.comments) {
      if (comment.from === undefined || comment.to === undefined) continue;
      comment.from = changes.mapPos(comment.from, 1);
      comment.to = Math.max(comment.from, changes.mapPos(comment.to, -1));
      if (comment.from < comment.to) continue;
      delete comment.from;
      delete comment.to;
      comment.detached = true;
      this.emitComment(comment);
    }
    for (const participant of this.participants.values()) {
      const cursor: Cursor | null = participant.cursor;
      if (cursor) participant.cursor = { anchor: changes.mapPos(cursor.anchor), head: changes.mapPos(cursor.head), rev: this.rev };
    }
    const answer = { rev: this.rev, seq: this.seq };
    this.notify();
    // The text is written to disk a moment later, as the session's flush does.
    const rev = this.rev;
    const epoch = this.epoch;
    setTimeout(() => {
      if (!this.savesSoon || epoch !== this.epoch || rev !== this.rev) return;
      this.disk = this.text;
      this.seq++;
      const { commit: _commit, ...saved } = fixture<{ data: { commit?: string } }>('event-saved.json').data;
      this.frames.push({ seq: this.seq, type: 'saved', data: { ...saved, seq: this.seq, rev, hash: sha(this.text), committed: false, at: new Date().toISOString() } });
      this.notify();
    }, 300);
    return answer;
  }
}

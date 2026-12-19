// A live page session: the client write pipeline of docs/roadmap/live-editing-contract.md. The page text lives in a
// headless CodeMirror state with @codemirror/collab, so local changes are rebased over remote steps exactly as collab
// does. The visible editor mirrors it through editorBinding: its own changes come in, remote changes go out to it.

import { collab, getSyncedVersion, receiveUpdates, sendableUpdates } from '@codemirror/collab';
import { Annotation, ChangeSet, EditorState, StateEffect, Text, Transaction, type ChangeSpec, type Extension } from '@codemirror/state';
import { Decoration, ViewPlugin, type DecorationSet, type EditorView, type ViewUpdate } from '@codemirror/view';
import type { ChangeSetJSON, Cursor, LiveEvent, Snapshot, Step, WriteState } from './contract';
import { LiveError, openLive, openStream, postPresence, postSteps, retryDelay, type LiveStream } from './transport';

// liveRemote marks an editor change that came from the session, so the editor never sends it back.
const liveRemote = Annotation.define<boolean>();
// refreshMarks asks the editor to draw the waiting-text marks again after the session's state changed.
const refreshMarks = StateEffect.define<null>();
const waitingMark = Decoration.mark({ class: 'live-waiting-text' });
// A waiting change in Review shows about this many characters of the text around it.
const contextChars = 32;

// After this long without a stream, unsent changes are held for the person to decide on.
const offlineAfterMs = 10_000;
// A sent step shows "Sending" only after this long.
const slowAfterMs = 2_000;
// A stream that hears nothing for this long is treated as lost.
const silentAfterMs = 45_000;

const refusedForGood = new Set(['invalid_changes', 'read_only', 'step_too_large', 'page_too_large', 'idempotency_conflict', 'unauthorized', 'invalid_request']);

export type LiveStatus = {
  // write is the state of the newest unsent change, or 'confirmed' when everything sent was accepted.
  write: WriteState;
  // online is true while the event stream is connected.
  online: boolean;
  // waiting counts the local changes that are not accepted yet.
  waiting: number;
  // saved is true when every change is accepted and written to disk.
  saved: boolean;
  // slow is true while one step has been in flight for more than two seconds.
  slow: boolean;
  failure: string;
  canEdit: boolean;
};

// WaitingChange is one held change: the text it removes and the text it adds, with a few words of the page on each
// side so the person can tell where it is.
export type WaitingChange = { before: string; deleted: string; inserted: string; after: string };

type InFlight = { token: number; request: { epoch: string; base_rev: number; client_id: string; step_id: string; changes: ChangeSetJSON }; answered: boolean };

type Binding = { view: EditorView; offset: number; onTitleChange: (text: string) => void };

function textOf(value: string): Text {
  return Text.of(value.split('\n'));
}

function headless(doc: Text, version: number, clientID: string): EditorState {
  return EditorState.create({ doc, extensions: collab({ startVersion: version, clientID }) });
}

// diff is the smallest single-range change from a to b. It never splits a surrogate pair.
function diff(a: string, b: string): ChangeSet {
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  if (start > 0 && /[\uD800-\uDBFF]/.test(a[start - 1])) start--;
  let end = 0;
  while (end < a.length - start && end < b.length - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end++;
  if (end > 0 && /[\uDC00-\uDFFF]/.test(a[a.length - end])) end--;
  return ChangeSet.of(start === a.length && start === b.length ? [] : [{ from: start, to: a.length - end, insert: b.slice(start, b.length - end) }], a.length);
}

// shift moves a change by offset units: forward onto the whole page, or back (negative) onto the editor's part of it.
function shift(changes: ChangeSet, offset: number): ChangeSet {
  const specs: ChangeSpec[] = [];
  changes.iterChanges((fromA, toA, _fromB, _toB, inserted) => specs.push({ from: fromA + offset, to: toA + offset, insert: inserted }));
  return ChangeSet.of(specs, changes.length + offset);
}

// around trims the text beside a waiting change to whole words, with an ellipsis where it was cut, and stops at a line
// break so the context stays on the change's own line.
function around(text: string, side: 'before' | 'after', cut: boolean): string {
  if (side === 'before') {
    let kept = text.slice(text.lastIndexOf('\n') + 1);
    const trimmed = cut && kept.length === text.length;
    if (trimmed) kept = kept.replace(/^\S*\s/, '');
    return (trimmed ? '…' : '') + kept;
  }
  const line = text.indexOf('\n');
  let kept = line >= 0 ? text.slice(0, line) : text;
  const trimmed = cut && line < 0;
  if (trimmed) kept = kept.replace(/\s\S*$/, '');
  return kept + (trimmed ? '…' : '');
}

// refusedWithoutCode is a refusal with no error code that retrying cannot fix, such as a CSRF check's plain 403.
function refusedWithoutCode(error: LiveError): boolean {
  return error.code === '' && error.status >= 400 && error.status < 500 && error.status !== 408 && error.status !== 429;
}

function newStepID(): string {
  return typeof crypto.randomUUID === 'function' ? crypto.randomUUID() : `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
}

export class LiveSession {
  private readonly path: string;
  // csrf reads the dashboard's current CSRF token for each POST.
  private readonly csrf: () => string;
  private epoch: string;
  private clientID: string;
  private seq: number;
  // base is the server's text at the synced revision; state holds it with the local changes on top.
  private base: Text;
  private state: EditorState;
  private savedRev: number;
  private canEdit: boolean;
  private presenceInterval: number;
  private inFlight: InFlight | null = null;
  private token = 0;
  private queued = false;
  private failure = '';
  private slow = false;
  private slowTimer: number | undefined;
  private retryTimer: number | undefined;
  private retryAttempt = 0;
  // networkRetry is set while the step in flight waits to be sent again after a network error.
  private networkRetry = false;
  private stream: LiveStream | null = null;
  private online = false;
  private offline = false;
  // shownOnline follows online, but a drop is shown only after a second, so a stream the browser reopens at once does not flicker.
  private shownOnline = true;
  private shownTimer: number | undefined;
  private offlineTimer: number | undefined;
  private silentTimer: number | undefined;
  private reconnectTimer: number | undefined;
  private reconnectAttempt = 0;
  private resyncing = false;
  private closed = false;
  private binding: Binding | null = null;
  private cursor: Cursor | null = null;
  private sentCursor = 'null';
  private presenceTimer: number | undefined;
  private lastPresence = 0;
  private listeners = new Set<() => void>();
  private status: LiveStatus;
  // marksShown is the key of the waiting-text marks the editor last drew.
  private marksShown = '';

  constructor(path: string, csrf: () => string, snapshot: Snapshot) {
    this.path = path;
    this.csrf = csrf;
    this.epoch = snapshot.epoch;
    this.clientID = snapshot.you.client_id;
    this.seq = snapshot.seq;
    this.base = textOf(snapshot.text);
    this.state = headless(this.base, snapshot.rev, this.clientID);
    this.savedRev = snapshot.saved_rev;
    this.canEdit = snapshot.you.can_edit;
    this.presenceInterval = Math.max(100, snapshot.limits.presence_interval_ms || 100);
    this.status = this.computeStatus();
  }

  // subscribe and getStatus follow useSyncExternalStore: getStatus returns the same object until something changes.
  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  getStatus = () => this.status;

  text(): string {
    return this.state.doc.toString();
  }

  // start connects the event stream.
  start() {
    this.connect();
  }

  // close stops the stream and every timer. A step already sent still completes on the server.
  close() {
    this.closed = true;
    this.stream?.close();
    this.stream = null;
    for (const timer of [this.slowTimer, this.retryTimer, this.offlineTimer, this.silentTimer, this.reconnectTimer, this.presenceTimer, this.shownTimer]) window.clearTimeout(timer);
  }

  // editorBinding connects an editor that shows the page from offset on (after a hidden title). Its own changes are
  // sent; remote changes are applied to it. A remote change inside the hidden part calls onTitleChange with the whole
  // text, and the editor must then be made again.
  editorBinding(offset: number, onTitleChange: (text: string) => void): Extension {
    return ViewPlugin.define((view) => {
      const binding: Binding = { view, offset, onTitleChange };
      this.binding = binding;
      const plugin = {
        decorations: this.marks(offset, view.state.doc.length),
        update: (update: ViewUpdate) => {
          if (this.binding !== binding) return;
          for (const transaction of update.transactions) {
            if (!transaction.docChanged || transaction.annotation(liveRemote)) continue;
            if (!this.local(shift(transaction.changes, offset), offset, update.state.doc.toString())) return;
          }
          if (update.selectionSet || update.focusChanged || update.docChanged) this.moveCursor(view, offset);
          plugin.decorations = this.marks(offset, update.state.doc.length);
        },
        destroy: () => {
          if (this.binding === binding) this.binding = null;
        },
      };
      return plugin;
    }, { decorations: (plugin) => plugin.decorations });
  }

  // held is true while changes wait for the person or for the connection, when the page marks the waiting text.
  private held(): boolean {
    return this.queued || !!this.failure || !this.shownOnline;
  }

  // marks are the waiting-text marks for an editor that shows the page from offset on and is length long.
  private marks(offset: number, length: number): DecorationSet {
    const ranges = this.held() ? this.waitingRanges() : [];
    this.marksShown = JSON.stringify(ranges);
    const marks = ranges
      .map(([from, to]) => [Math.max(0, from - offset), Math.min(length, to - offset)])
      .filter(([from, to]) => from < to)
      .map(([from, to]) => waitingMark.range(from, to));
    return Decoration.set(marks, true);
  }

  // waitingRanges are the ranges of the page's text added by changes that are not accepted yet.
  private waitingRanges(): [number, number][] {
    const ranges: [number, number][] = [];
    this.composedLocal()?.iterChanges((_fromA, _toA, fromB, toB) => {
      if (fromB < toB) ranges.push([fromB, toB]);
    });
    return ranges;
  }

  // waitingChanges lists the held changes against the server's text, for Review.
  waitingChanges(): WaitingChange[] {
    const changes: WaitingChange[] = [];
    const doc = this.state.doc;
    this.composedLocal()?.iterChanges((fromA, toA, fromB, toB, inserted) => {
      changes.push({
        before: around(doc.sliceString(Math.max(0, fromB - contextChars), fromB), 'before', fromB > contextChars),
        deleted: this.base.sliceString(fromA, toA),
        inserted: inserted.toString(),
        after: around(doc.sliceString(toB, Math.min(doc.length, toB + contextChars)), 'after', doc.length - toB > contextChars),
      });
    });
    return changes;
  }

  // sendWaiting sends the held changes as one step, rebased onto the current page.
  sendWaiting() {
    if (!this.queued && !this.failure) return;
    this.queued = false;
    this.failure = '';
    this.notify();
    this.trySend();
  }

  // discardWaiting removes every change that is not accepted yet, from the page and from the editor.
  discardWaiting() {
    const local = this.composedLocal();
    this.cancelInFlight();
    this.queued = false;
    this.failure = '';
    if (local) {
      const undo = local.invert(this.base);
      this.state = headless(this.base, getSyncedVersion(this.state), this.clientID);
      this.toEditor(undo);
    }
    this.notify();
  }

  private composedLocal(): ChangeSet | null {
    const updates = sendableUpdates(this.state);
    if (!updates.length) return null;
    return updates.reduce((all, update) => all.compose(update.changes), ChangeSet.empty(updates[0].changes.length));
  }

  // local takes one change typed in the editor, which shows the page from offset on and now holds editorText. It
  // answers false when the editor no longer matched the page: its text is then kept as a held change, so nothing typed
  // is lost, and the editor is made again from the page.
  private local(changes: ChangeSet, offset: number, editorText: string): boolean {
    if (changes.length !== this.state.doc.length) {
      const wanted = this.state.doc.sliceString(0, offset) + editorText;
      const kept = diff(this.text(), wanted);
      if (!kept.empty) {
        this.state = this.state.update({ changes: kept }).state;
        this.cancelInFlight();
        this.queued = true;
      }
      const binding = this.binding;
      this.binding = null;
      binding?.onTitleChange(this.text());
      this.notify();
      return false;
    }
    this.state = this.state.update({ changes }).state;
    if (this.offline && !this.queued) this.queued = true;
    this.notify();
    this.trySend();
    return true;
  }

  // trySend sends the unsent changes as one step when nothing is in flight and the person has not been asked to decide.
  private trySend() {
    if (this.closed || this.inFlight || this.queued || this.failure || !this.canEdit || this.resyncing) return;
    const updates = sendableUpdates(this.state);
    if (!updates.length) return;
    // Later typing is folded into one step, so the step in flight is always the first unconfirmed update.
    if (updates.length > 1) {
      const composed = this.composedLocal()!;
      this.state = headless(this.base, getSyncedVersion(this.state), this.clientID).update({ changes: composed }).state;
    }
    const changes = sendableUpdates(this.state)[0].changes;
    const stepID = newStepID();
    this.inFlight = {
      token: ++this.token,
      answered: false,
      request: { epoch: this.epoch, base_rev: getSyncedVersion(this.state), client_id: this.clientID, step_id: stepID, changes: changes.toJSON() as ChangeSetJSON },
    };
    this.retryAttempt = 0;
    window.clearTimeout(this.slowTimer);
    this.slowTimer = window.setTimeout(() => {
      this.slow = true;
      this.notify();
    }, slowAfterMs);
    this.notify();
    void this.post(this.inFlight);
  }

  private async post(flight: InFlight) {
    try {
      const answer = await postSteps(this.path, this.csrf(), flight.request);
      if (this.inFlight?.token !== flight.token) return;
      this.retryAttempt = 0;
      if (answer.rev === getSyncedVersion(this.state) + 1) {
        // Nothing else landed in between, so the step is confirmed now; its echo on the stream is skipped by rev.
        const changes = ChangeSet.fromJSON(flight.request.changes);
        this.state = receiveUpdates(this.state, [{ changes, clientID: this.clientID }]).state;
        this.base = changes.apply(this.base);
        this.finishInFlight();
      } else {
        // Other steps landed first; the stream delivers them and then this one.
        flight.answered = true;
      }
    } catch (caught) {
      if (this.inFlight?.token !== flight.token) return;
      this.refused(flight, caught instanceof LiveError ? caught : new LiveError(0, 'network', 'Factory could not reach the server.'));
    }
  }

  private refused(flight: InFlight, error: LiveError) {
    if (error.code === 'stale_rev') {
      // The missed steps come with the answer. Applying them rebases the change, or confirms it when it already landed.
      this.inFlight = null;
      this.endSlow();
      this.applySteps(error.body.steps ?? []);
      if (this.inFlight !== null || this.resyncing) return;
      // The change is sent again at once when the page moved on since it was sent. A refusal that leaves the page where
      // the change was based is retried after a pause, so a confused server is not asked in a loop.
      if (getSyncedVersion(this.state) !== flight.request.base_rev) this.trySend();
      else {
        window.clearTimeout(this.retryTimer);
        this.retryTimer = window.setTimeout(() => this.trySend(), retryDelay(this.retryAttempt++));
        this.notify();
      }
      return;
    }
    // not_found means the server no longer knows this client, as after a restart or a dropped page: it is opened again.
    if (error.code === 'epoch_changed' || error.code === 'resync_required' || error.code === 'not_found') {
      void this.resync();
      return;
    }
    if (refusedForGood.has(error.code) || refusedWithoutCode(error)) {
      this.cancelInFlight();
      this.failure = error.code ? error.message : 'The server refused this change. Copy it, then reload the page.';
      this.notify();
      return;
    }
    // A network error while the stream is down holds the change for the person; otherwise the same request is retried.
    if (error.code === 'network' && !this.online) {
      this.cancelInFlight();
      this.queued = sendableUpdates(this.state).length > 0;
      this.notify();
      return;
    }
    const wait = error.retryAfter !== null ? error.retryAfter * 1000 : retryDelay(this.retryAttempt++);
    this.networkRetry = error.code === 'network';
    window.clearTimeout(this.retryTimer);
    this.retryTimer = window.setTimeout(() => {
      this.networkRetry = false;
      if (this.inFlight?.token === flight.token) void this.post(flight);
    }, wait);
  }

  private finishInFlight() {
    this.inFlight = null;
    this.endSlow();
    this.notify();
    this.trySend();
  }

  private cancelInFlight() {
    this.inFlight = null;
    this.networkRetry = false;
    window.clearTimeout(this.retryTimer);
    this.endSlow();
  }

  private endSlow() {
    window.clearTimeout(this.slowTimer);
    this.slow = false;
  }

  // applySteps applies accepted steps in order. Steps already applied are skipped; a gap or a step that does not fit the
  // text means the log cannot continue here, so the page is opened again.
  private applySteps(steps: Step[]) {
    let version = getSyncedVersion(this.state);
    const fresh = steps.filter((step) => step.rev > version);
    if (!fresh.length) return;
    const updates: { changes: ChangeSet; clientID: string }[] = [];
    let base = this.base;
    let own = false;
    for (const step of fresh) {
      if (step.rev !== version + 1) {
        void this.resync();
        return;
      }
      let changes: ChangeSet;
      try {
        changes = ChangeSet.fromJSON(step.changes);
      } catch {
        void this.resync();
        return;
      }
      if (changes.length !== base.length) {
        void this.resync();
        return;
      }
      base = changes.apply(base);
      version = step.rev;
      if (step.client_id === this.clientID) own = true;
      updates.push({ changes, clientID: step.client_id });
    }
    const transaction = receiveUpdates(this.state, updates);
    this.state = transaction.state;
    this.base = base;
    if (transaction.docChanged) this.toEditor(transaction.changes);
    // Held changes that the replayed log shows were accepted after all are no longer waiting.
    if (!sendableUpdates(this.state).length) this.queued = false;
    if (own && this.inFlight) this.finishInFlight();
    else this.notify();
  }

  // toEditor applies a change of the whole page to the bound editor, which shows the page from its offset on.
  private toEditor(changes: ChangeSet) {
    const binding = this.binding;
    if (!binding || changes.empty) return;
    let title = false;
    changes.iterChangedRanges((fromA) => {
      if (fromA < binding.offset) title = true;
    });
    if (title) {
      this.binding = null;
      binding.onTitleChange(this.text());
      return;
    }
    binding.view.dispatch({
      changes: shift(changes, -binding.offset),
      annotations: [liveRemote.of(true), Transaction.addToHistory.of(false), Transaction.remote.of(true)],
    });
  }

  private connect() {
    if (this.closed) return;
    this.stream?.close();
    // opened is true while the current connection is up. The browser closes the stream for good when the server refuses
    // it (any answer but a 200 event stream), which for a client it once knew means the server forgot it.
    let opened = false;
    this.stream = openStream(this.path, { client_id: this.clientID, epoch: this.epoch, from_seq: this.seq }, {
      onOpen: () => {
        opened = true;
        this.online = true;
        this.offline = false;
        this.shownOnline = true;
        window.clearTimeout(this.shownTimer);
        this.shownTimer = undefined;
        this.reconnectAttempt = 0;
        window.clearTimeout(this.offlineTimer);
        this.offlineTimer = undefined;
        this.heard();
        this.notify();
        this.trySend();
        this.schedulePresence();
      },
      onEvent: (event) => {
        this.heard();
        this.receive(event);
      },
      onLost: (closed) => {
        const refused = closed && !opened;
        opened = false;
        this.lost();
        if (refused) this.resyncLater();
        else if (closed) this.reconnectLater();
      },
    });
  }

  private reconnectLater() {
    this.stream?.close();
    this.stream = null;
    window.clearTimeout(this.reconnectTimer);
    this.reconnectTimer = window.setTimeout(() => this.connect(), retryDelay(this.reconnectAttempt++));
  }

  // resyncLater opens the page again after a back-off, so a server that keeps refusing the stream is not asked in a loop.
  private resyncLater() {
    this.stream?.close();
    this.stream = null;
    window.clearTimeout(this.reconnectTimer);
    this.reconnectTimer = window.setTimeout(() => void this.resync(), retryDelay(this.reconnectAttempt++));
  }

  private lost() {
    window.clearTimeout(this.silentTimer);
    this.online = false;
    // A step already failing on the network while the stream drops is held for the person, as the contract asks.
    if (this.networkRetry) {
      this.cancelInFlight();
      this.queued = sendableUpdates(this.state).length > 0;
      this.notify();
    }
    if (this.shownOnline && this.shownTimer === undefined) {
      this.shownTimer = window.setTimeout(() => {
        this.shownTimer = undefined;
        this.shownOnline = this.online;
        this.notify();
      }, 1_000);
    }
    if (this.offlineTimer === undefined) {
      this.offlineTimer = window.setTimeout(() => {
        this.offline = true;
        if (sendableUpdates(this.state).length) {
          this.cancelInFlight();
          this.queued = true;
        }
        this.notify();
      }, offlineAfterMs);
    }
  }

  // heard restarts the silence watchdog: a stream that hears nothing, not even a ping, is treated as lost.
  private heard() {
    window.clearTimeout(this.silentTimer);
    this.silentTimer = window.setTimeout(() => {
      this.lost();
      this.reconnectLater();
    }, silentAfterMs);
  }

  private receive(event: LiveEvent) {
    if ('seq' in event.data && typeof event.data.seq === 'number' && event.event !== 'resync') this.seq = Math.max(this.seq, event.data.seq);
    switch (event.event) {
      case 'steps':
        if (event.data.epoch !== this.epoch) {
          void this.resync();
          return;
        }
        this.applySteps(event.data.steps);
        return;
      case 'saved':
        this.savedRev = Math.max(this.savedRev, event.data.rev);
        this.notify();
        return;
      case 'resync':
        void this.resync();
        return;
      case 'error':
        // The server closes the stream after an error; it is opened again after a pause.
        this.lost();
        this.reconnectLater();
        return;
      default:
        // Presence, participants, suggestions and delegations are drawn by later screens.
        return;
    }
  }

  // resync opens the page again after the server could not continue the old step log. Unsent changes are kept and held
  // for the person to send, review or discard; they are never sent by themselves.
  private async resync() {
    if (this.resyncing || this.closed) return;
    this.resyncing = true;
    window.clearTimeout(this.reconnectTimer);
    window.clearTimeout(this.silentTimer);
    this.stream?.close();
    this.stream = null;
    this.online = false;
    this.shownOnline = false;
    this.cancelInFlight();
    this.notify();
    let snapshot: Snapshot | null = null;
    for (let attempt = 0; !this.closed; attempt++) {
      try {
        snapshot = await openLive(this.path);
      } catch {
        snapshot = null;
      }
      if (snapshot) break;
      await new Promise((resolve) => window.setTimeout(resolve, retryDelay(attempt)));
    }
    if (!snapshot || this.closed) return;
    const local = this.composedLocal();
    const current = this.state.doc.toString();
    const next = textOf(snapshot.text);
    let toEditor: ChangeSet;
    if (local && current !== snapshot.text) {
      // The server's text since the last known revision is one change, and the held changes are moved over it.
      const remote = diff(this.base.toString(), snapshot.text);
      const kept = local.map(remote);
      toEditor = remote.map(local, true);
      this.state = headless(next, snapshot.rev, snapshot.you.client_id).update({ changes: kept }).state;
      this.queued = !kept.empty;
    } else {
      toEditor = diff(current, snapshot.text);
      this.state = headless(next, snapshot.rev, snapshot.you.client_id);
      this.queued = false;
    }
    this.base = next;
    this.epoch = snapshot.epoch;
    this.clientID = snapshot.you.client_id;
    this.seq = snapshot.seq;
    this.savedRev = snapshot.saved_rev;
    this.canEdit = snapshot.you.can_edit;
    this.resyncing = false;
    this.toEditor(toEditor);
    this.notify();
    this.connect();
  }

  private moveCursor(view: EditorView, offset: number) {
    const local = this.composedLocal();
    // Positions are sent at the synced revision, so the change not yet accepted is undone from them first.
    const at = (position: number) => (local ? local.invertedDesc.mapPos(position + offset) : position + offset);
    const { anchor, head } = view.state.selection.main;
    this.cursor = view.hasFocus ? { anchor: at(anchor), head: at(head), rev: getSyncedVersion(this.state) } : null;
    this.schedulePresence();
  }

  // schedulePresence sends the cursor at most once per presence interval, and only when it moved.
  private schedulePresence() {
    if (this.presenceTimer !== undefined || !this.online || this.closed) return;
    const wait = Math.max(0, this.lastPresence + this.presenceInterval - Date.now());
    this.presenceTimer = window.setTimeout(() => {
      this.presenceTimer = undefined;
      const cursor = JSON.stringify(this.cursor);
      if (!this.online || cursor === this.sentCursor) return;
      this.sentCursor = cursor;
      this.lastPresence = Date.now();
      postPresence(this.path, this.csrf(), { epoch: this.epoch, client_id: this.clientID, cursor: this.cursor }).catch((caught) => {
        if (caught instanceof LiveError && (caught.code === 'epoch_changed' || caught.code === 'not_found')) void this.resync();
      });
    }, wait);
  }

  private computeStatus(): LiveStatus {
    // waiting counts the changes as Review lists them, so typing a word is one change, not one per key.
    let waiting = 0;
    this.composedLocal()?.iterChanges(() => waiting++);
    // Changes that cancel out still wait to be sent, and count as one.
    if (!waiting && sendableUpdates(this.state).length) waiting = 1;
    let write: WriteState = 'confirmed';
    if (this.failure) write = 'failed';
    else if (this.queued) write = 'queued';
    else if (this.inFlight) write = 'sent';
    else if (waiting) write = 'pending';
    return {
      write,
      online: this.shownOnline,
      waiting,
      saved: !waiting && !this.inFlight && this.savedRev >= getSyncedVersion(this.state),
      slow: this.slow,
      failure: this.failure,
      canEdit: this.canEdit,
    };
  }

  private notify() {
    const next = this.computeStatus();
    const previous = this.status;
    this.refreshMarks();
    if ((Object.keys(next) as (keyof LiveStatus)[]).every((key) => next[key] === previous[key])) return;
    this.status = next;
    for (const listener of this.listeners) listener();
  }

  // refreshMarks has the editor draw the waiting-text marks again when they changed without an editor update, such as
  // when the connection drops. It runs after the current editor update, which cannot be dispatched into.
  private refreshMarks() {
    const binding = this.binding;
    const changed = () => JSON.stringify(this.held() ? this.waitingRanges() : []) !== this.marksShown;
    if (!binding || !changed()) return;
    queueMicrotask(() => {
      if (this.binding === binding && !this.closed && changed()) binding.view.dispatch({ effects: refreshMarks.of(null) });
    });
  }
}

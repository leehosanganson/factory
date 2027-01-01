// A live page session: the client write pipeline of docs/roadmap/live-editing-contract.md. The page text lives in a
// headless CodeMirror state with @codemirror/collab, so local changes are rebased over remote steps exactly as collab
// does. The visible editor mirrors it through editorBinding: its own changes come in, remote changes go out to it.

import { collab, getSyncedVersion, receiveUpdates, sendableUpdates } from '@codemirror/collab';
import { Annotation, ChangeSet, EditorState, StateEffect, StateField, Text, Transaction, type ChangeSpec, type Extension } from '@codemirror/state';
import { Decoration, EditorView, ViewPlugin, WidgetType, type DecorationSet, type ViewUpdate } from '@codemirror/view';
import type { ChangeSetJSON, CommentMessage, CommentRequest, Cursor, Delegation, DelegationRequest, LiveEvent, PageComment, Participant, Snapshot, Step, Suggestion, SuggestionDecisionResponse, Target, User, WriteState } from './contract';
import { sameNote } from './identity';
import { cancelDelegation, delegationsPath, deleteCommentMessage, fileOf, getDelegation, LiveError, livePath, openLive, openStream, postComment, postCommentAction, postDecision, postDelegation, postPresence, postSave, postSteps, retryDelay, type LiveStream } from './transport';
import { readsWaitFor } from './leaving';
import { headingAbove, headings, sectionAt, sectionStart, type Heading } from './sections';
import { pageMarks, type PageMarks } from '../editor/marks';
import { fitCaretNames, mapRange, suggestionLabel, touchesInside, trackedDecorations, trackedSpot, whoClass, type ShownComment, type ShownCursor, type ShownSuggestion, type SuggestionSpot } from './tracked';

// liveRemote marks an editor change that came from the session, so the editor never sends it back.
const liveRemote = Annotation.define<boolean>();
// refreshMarks asks the editor to draw the waiting-text marks again after the session's state changed.
const refreshMarks = StateEffect.define<null>();
const waitingMark = Decoration.mark({ class: 'live-waiting-text' });
// setInstructGap makes room of this many pixels under the line the selection ends on, for the field an instruction for
// an agent is typed in, or takes the room away with 0.
const setInstructGap = StateEffect.define<number>();
const instructGapHeight = StateField.define<number>({
  create: () => 0,
  update: (height, transaction) => transaction.effects.reduce((value, effect) => (effect.is(setInstructGap) ? effect.value : value), height),
});

// InstructGap is the empty room in the text's flow that the field sits over, so the field pushes the text below it
// down instead of covering it.
class InstructGap extends WidgetType {
  constructor(readonly height: number) {
    super();
  }
  eq(other: InstructGap) {
    return other.height === this.height;
  }
  toDOM() {
    const gap = document.createElement('div');
    gap.className = 'live-instruct-gap';
    gap.setAttribute('aria-hidden', 'true');
    gap.style.height = `${this.height}px`;
    return gap;
  }
  get estimatedHeight() {
    return this.height;
  }
}

// instructGap draws the room after the whole line the selection ends on, so it never splits a line.
const instructGap = EditorView.decorations.compute([instructGapHeight, 'selection'], (state) => {
  const height = state.field(instructGapHeight);
  if (!height) return Decoration.none;
  const { from, to } = state.selection.main;
  // A selection that ends at the start of a line, as a whole selected line does, ends on the line before.
  const line = state.doc.lineAt(to > from && to > 0 && state.doc.lineAt(to).from === to ? to - 1 : to);
  return Decoration.set([Decoration.widget({ widget: new InstructGap(height), block: true, side: 1 }).range(line.to)]);
});

// A waiting change in Review shows about this many characters of the text around it.
const contextChars = 32;

// After this long without a stream, unsent changes are held for the person to decide on.
const offlineAfterMs = 10_000;
// A sent step shows "Sending" only after this long.
const slowAfterMs = 2_000;
// A stream that hears nothing for this long is treated as lost.
const silentAfterMs = 45_000;
// After a stream opens, the server names everyone on the page; anyone not named within this long has left.
const rejoinMs = 1_000;
// How many accepted steps are kept to move positions that arrive at an older revision.
const logSteps = 300;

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
  // file is the page's file name, which changes when the page is renamed while it is open.
  file: string;
  // gone is true once the page is not there any more. Nothing is sent after that; the text stays here to be copied.
  gone: boolean;
};

// WaitingChange is one held change: the text it removes and the text it adds, with a few words of the page on each
// side so the person can tell where it is.
export type WaitingChange = { before: string; deleted: string; inserted: string; after: string };

// LivePeople is who and what is on the page besides the text: the other participants, the agents working on it, and
// the suggestions waiting for a decision, in page order.
export type LivePeople = {
  canEdit: boolean;
  // place is the nearest heading above a person's cursor or an agent's text, '' before the first heading, or null when
  // it is not known. It is worked out only while watchPlaces asks for it.
  people: { clientID: string; user: User; colorClass: string; place: string | null }[];
  // about is the text an agent at work was asked about: the selected words, or the section's heading. queued is true until
  // the agent starts.
  agents: { id: string; agent: User; activity: string; queued: boolean; about: string; place: string | null }[];
  // finished lists the delegations that ended while this tab was open, until the person dismisses them.
  finished: FinishedDelegation[];
  suggestions: { id: string; author: User; createdAt: string; outdated: boolean; label: string }[];
  // active is the suggestion whose Keep and Drop are offered now, and activeAt where it starts in the page's text.
  active: string | null;
  activeAt: number;
  busy: boolean;
  error: string;
  // comments are the page's comments in page order, those whose text was deleted last.
  comments: ShownThread[];
  // comment is the comment shown open now, or newComment for one being written. commentAt is where its text starts in
  // the page, or -1 when its text was deleted, and commentQuote the text one being written is about. commentEntered is
  // true when the keyboard or the list opened it, so focus moves into it.
  comment: string | null;
  commentAt: number;
  commentQuote: string;
  commentEntered: boolean;
  // commentGone is the open comment after someone else deleted it, kept while a reply to it is half written.
  commentGone: ShownThread | null;
};

export type ShownThread = { id: string; quote: string; detached: boolean; resolved: boolean; resolvedBy: string; messages: CommentMessage[] };

// newComment is the id of the comment a person is writing. The server's ids start with "pc-".
export const newComment = 'new';

// CommentDraft is the text a new comment is about, at the synced revision. sent is a request whose answer was lost: it
// is sent again as it was, so the server adds the comment once.
type CommentDraft = { from: number; to: number; quote: string; sent?: { request: CommentRequest; key: string } };

export type Decision = 'keep' | 'drop';

// FinishedDelegation is one agent's ended work: done with the suggestions it made, failed or cancelled. about is the text
// it was asked about, as in LivePeople's agents.
export type FinishedDelegation = { id: string; agent: User; about: string; instruction: string; status: 'done' | 'failed' | 'cancelled'; activity: string; message: string; suggestionIDs: string[] };

// DelegateTarget is what a person asks an agent about: the target sent to the server, and the words that show it.
export type DelegateTarget = { target: Target; quote: string };

type InFlight = { token: number; request: { epoch: string; base_rev: number; client_id: string; step_id: string; changes: ChangeSetJSON }; answered: boolean };

// Hidden is the length of the title line the page hides at the start of a text, or 0 when it shows the whole text.
type Hidden = (text: string) => number;
type Caret = { anchor: number; head: number; focused: boolean };
// TitleChange hears that the part of the page the editor does not show has changed. kept says the editor goes on as it
// is, with its undo history; otherwise the page makes a new one.
type TitleChange = (text: string, kept: boolean) => void;
type Binding = { view: EditorView; offset: number; hidden: Hidden; onTitleChange: TitleChange };

// aboutWords is the text a delegation is about, as a person would point at it.
function aboutWords(target: Target): string {
  if (target.kind === 'selection') return target.quote.replace(/\s+/g, ' ').trim();
  if (target.kind === 'section') return target.heading_path[target.heading_path.length - 1] ?? '';
  return '';
}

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

// decisionMessage says in a few words why a keep or drop did not go through.
function decisionMessage(error: LiveError): string {
  switch (error.code) {
    case 'suggestion_outdated': return 'The text under this suggestion changed. Drop it instead.';
    case 'suggestion_resolved': return 'Someone already decided this suggestion.';
    case 'read_only': return 'You can read this page but not change it.';
    case 'not_found': return 'This suggestion is no longer on the page. The page was opened again.';
    case 'network': return 'Factory could not reach the server. Try again.';
    default: return error.code ? error.message : "Factory couldn't finish this. Reload the page, then try again.";
  }
}

// commentMessage says in a few words why a comment was not added or changed.
function commentMessage(error: LiveError): string {
  switch (error.code) {
    case 'read_only': return 'You can read this page but not change it.';
    case 'network': return 'Factory could not reach the server. Try again.';
    case 'not_found':
    case 'epoch_changed':
    case 'resync_required': return 'The page was opened again. Try again.';
    default: return error.code ? error.message : "Factory couldn't finish this. Reload the page, then try again.";
  }
}

const sameUser = (a: User, b: User) => a.id === b.id && a.name === b.name && a.kind === b.kind;

function sameList<T>(a: T[], b: T[], same: (x: T, y: T) => boolean): boolean {
  return a.length === b.length && a.every((x, i) => same(x, b[i]));
}

// samePeople is true when two LivePeople would show the same, compared field by field, which is cheap enough to run on
// every keystroke.
function samePeople(a: LivePeople, b: LivePeople): boolean {
  return a.canEdit === b.canEdit && a.active === b.active && a.activeAt === b.activeAt && a.busy === b.busy && a.error === b.error
    && a.comment === b.comment && a.commentAt === b.commentAt && a.commentQuote === b.commentQuote && a.commentEntered === b.commentEntered && a.commentGone === b.commentGone
    && sameList(a.comments, b.comments, (x, y) => x.id === y.id && x.quote === y.quote && x.detached === y.detached && x.resolved === y.resolved && x.resolvedBy === y.resolvedBy && x.messages === y.messages)
    && sameList(a.people, b.people, (x, y) => x.clientID === y.clientID && x.place === y.place && x.colorClass === y.colorClass && sameUser(x.user, y.user))
    && sameList(a.agents, b.agents, (x, y) => x.id === y.id && x.activity === y.activity && x.queued === y.queued && x.about === y.about && x.place === y.place && sameUser(x.agent, y.agent))
    && sameList(a.finished, b.finished, (x, y) => x.id === y.id && x.about === y.about && x.instruction === y.instruction && x.status === y.status && x.activity === y.activity && x.message === y.message
      && sameUser(x.agent, y.agent) && x.suggestionIDs.join() === y.suggestionIDs.join())
    && sameList(a.suggestions, b.suggestions, (x, y) => x.id === y.id && x.outdated === y.outdated && x.label === y.label && sameUser(x.author, y.author));
}

const shownThread = (c: PageComment): ShownThread => ({ id: c.id, quote: c.quote, detached: c.detached, resolved: c.resolved, resolvedBy: c.resolved_by_name ?? '', messages: c.messages });

const ended = (delegation: Delegation) => delegation.status === 'done' || delegation.status === 'failed' || delegation.status === 'cancelled';

export function newStepID(): string {
  return typeof crypto.randomUUID === 'function' ? crypto.randomUUID() : `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
}

export class LiveSession {
  private readonly notebook: string;
  private file: string;
  private path: string;
  private readonly delegationsPath: string;
  // assetID finds the page under its name now, and identity tells whether what is there is this same page.
  private assetID: string;
  readonly identity: string;
  private gone = false;
  // csrf reads the dashboard's current CSRF token for each POST.
  private readonly csrf: () => string;
  private epoch: string;
  private clientID: string;
  private readonly userID: string;
  private seq: number;
  // base is the server's text at the synced revision; state holds it with the local changes on top.
  private base: Text;
  private state: EditorState;
  private savedRev: number;
  // wroteRev is the last revision this tab made.
  private wroteRev = 0;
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
  // lostAt is when the live connection ended, and 0 while there is one.
  private lostAt = 0;
  private offlineTimer: number | undefined;
  private silentTimer: number | undefined;
  private reconnectTimer: number | undefined;
  // awaitsAnswer is true while opening the page again waits for the answer to the change on its way.
  private awaitsAnswer = false;
  private reconnectAttempt = 0;
  private resyncing = false;
  private followed = new Set<{ from: number; to: number }>();
  private closed = false;
  private binding: Binding | null = null;
  // caret is where the selection was in the whole page. It is set only while the page makes the editor again.
  private caret: Caret | null = null;
  private cursor: Cursor | null = null;
  private sentCursor = 'null';
  private presenceTimer: number | undefined;
  private lastPresence = 0;
  private listeners = new Set<() => void>();
  private status: LiveStatus;
  // marksShown is the key of the marks the editor last drew.
  private marksShown = '';
  // suggestions are the open and outdated suggestions, and kept ones whose step has not arrived, with positions in the
  // server's text at the synced revision. decided lists the ones settled here, so a late event cannot bring one back.
  private suggestions = new Map<string, Suggestion>();
  private decided = new Set<string>();
  // participants are the other tabs on the page; their cursors are kept at the synced revision.
  private participants = new Map<string, Participant>();
  // moves counts each participant's cursor moves, so their name shows for a moment after each one.
  private moves = new Map<string, number>();
  private delegations = new Map<string, Delegation>();
  // shownFinished lists, in the order they ended, the delegations whose end this tab saw and that are not dismissed.
  private shownFinished: string[] = [];
  // log holds the latest accepted changes, to move a position that arrives at an older revision.
  private log: { rev: number; changes: ChangeSet }[] = [];
  // joined collects who the server names after the stream opened; heardSince is set once anything arrived.
  private joined: Set<string> | null = null;
  private heardSince = false;
  private rejoinTimer: number | undefined;
  private active: string | null = null;
  // dismissed is the suggestion closed with Escape; the caret on it does not offer it again until the caret leaves it.
  private dismissed: string | null = null;
  private busy = false;
  private decisionError = '';
  // comments have their positions in the server's text at the synced revision. openThread is the one shown open.
  private comments = new Map<string, PageComment>();
  private openThread: string | null = null;
  private threadEntered = false;
  private commentDraft: CommentDraft | null = null;
  // lostDraft is a closed draft whose request has no answer yet, so writing it again sends that same request.
  private lostDraft: CommentDraft | null = null;
  // replying is true while the open comment holds typed words, and goneThread is that comment once it was deleted.
  private replying = false;
  private goneThread: ShownThread | null = null;
  // commentEvents counts the comment events heard, so an older answer never replaces what a newer event said.
  private commentEvents = 0;
  // replyKeys keeps one Idempotency-Key per reply until it is accepted.
  private replyKeys = new Map<string, string>();
  private peopleListeners = new Set<() => void>();
  private placeWatchers = 0;
  private people: LivePeople;

  constructor(notebook: string, file: string, csrf: () => string, snapshot: Snapshot) {
    this.notebook = notebook;
    this.file = file;
    this.path = livePath(notebook, file);
    this.delegationsPath = delegationsPath(this.path);
    this.assetID = snapshot.asset_id ?? '';
    this.identity = snapshot.identity ?? '';
    this.csrf = csrf;
    this.epoch = snapshot.epoch;
    this.clientID = snapshot.you.client_id;
    this.userID = snapshot.you.user.id;
    this.seq = snapshot.seq;
    this.base = textOf(snapshot.text);
    this.state = headless(this.base, snapshot.rev, this.clientID);
    this.savedRev = snapshot.saved_rev;
    this.canEdit = snapshot.you.can_edit;
    this.presenceInterval = Math.max(100, snapshot.limits.presence_interval_ms || 100);
    this.load(snapshot);
    this.status = this.computeStatus();
    this.people = this.computePeople();
  }

  // load takes the participants, suggestions and delegations of a snapshot, whose positions are at its revision.
  private load(snapshot: Snapshot) {
    this.log = [];
    this.suggestions.clear();
    this.decided.clear();
    this.participants.clear();
    this.moves.clear();
    // A snapshot lists only the delegations still at work; the ended ones this tab is showing stay.
    for (const [id, delegation] of this.delegations) if (!ended(delegation)) this.delegations.delete(id);
    for (const suggestion of snapshot.suggestions ?? []) this.placeSuggestion(suggestion, snapshot.rev);
    const open = this.comments.get(this.openThread ?? '');
    this.comments.clear();
    for (const comment of snapshot.comments ?? []) this.placeComment(comment, snapshot.rev);
    for (const draft of this.drafts()) Object.assign(draft, this.findAgain(draft));
    this.closeGoneThread(open);
    for (const participant of snapshot.participants ?? []) this.join(participant);
    for (const delegation of snapshot.delegations ?? []) this.takeDelegation(delegation);
    if (this.active && !this.suggestions.has(this.active)) this.active = null;
  }

  subscribePeople = (listener: () => void) => {
    this.peopleListeners.add(listener);
    return () => this.peopleListeners.delete(listener);
  };

  getPeople = () => this.people;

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
    window.addEventListener('pagehide', this.leaving);
    this.disconnected();
    this.connect();
  }

  // close stops the stream and every timer. A step already sent still completes on the server. The server saves a page a
  // moment after everyone left it; what this tab wrote is saved now, so the next screen reads it.
  close() {
    if (!this.closed && !this.gone && !this.resyncing && this.wroteRev > this.savedRev) readsWaitFor(postSave(this.path, this.csrf(), this.epoch, newStepID()));
    window.removeEventListener('pagehide', this.leaving);
    this.hideCursor(false);
    this.closed = true;
    this.stream?.close();
    this.stream = null;
    for (const timer of [this.slowTimer, this.retryTimer, this.offlineTimer, this.silentTimer, this.reconnectTimer, this.presenceTimer, this.shownTimer, this.rejoinTimer]) window.clearTimeout(timer);
  }

  // openEditor is what an editor made right now starts from: the text after the hidden title, and the extensions that
  // connect it from there. When it replaces an editor, it also has that one's selection and whether it had focus.
  // The editor's own changes are sent; remote changes are applied to it. A remote change to the hidden title calls
  // onTitleChange with the whole text, and unless the editor was kept it must then be made again before it returns, so no
  // key press is lost between the two editors.
  openEditor(hidden: Hidden, onTitleChange: TitleChange) {
    const text = this.text();
    const offset = hidden(text);
    const at = (position: number) => Math.max(0, Math.min(position - offset, text.length - offset));
    return {
      text: text.slice(offset),
      extensions: this.editorBinding(offset, hidden, onTitleChange),
      ...(this.caret ? { selection: { anchor: at(this.caret.anchor), head: at(this.caret.head) }, focus: this.caret.focused } : {}),
    };
  }

  private editorBinding(offset: number, hidden: Hidden, onTitleChange: TitleChange): Extension {
    return [ViewPlugin.define((view) => {
      const binding: Binding = { view, offset, hidden, onTitleChange };
      this.binding = binding;
      fitCaretNames(view);
      const plugin = {
        decorations: this.marks(offset, view.state.doc),
        update: (update: ViewUpdate) => {
          if (this.binding !== binding) return;
          for (const transaction of update.transactions) {
            if (!transaction.docChanged || transaction.annotation(liveRemote)) continue;
            if (!this.local(shift(transaction.changes, binding.offset), binding, update.state)) return;
          }
          if (update.selectionSet || update.focusChanged || update.docChanged) {
            this.moveCursor(view, binding.offset);
            if (view.hasFocus) {
              this.activateAtCaret(view.state.selection.main.head, binding.offset, update.state.doc.length);
              // Only the person's own move leaves a comment, not a change someone else makes meanwhile.
              if (update.selectionSet) this.leaveThread(view.state.selection.main.head + binding.offset);
            }
          }
          plugin.decorations = this.marks(binding.offset, update.state.doc);
          fitCaretNames(view);
        },
        destroy: () => {
          if (this.binding === binding) this.binding = null;
        },
      };
      return plugin;
    }, {
      decorations: (plugin) => plugin.decorations,
      // A click on commented text opens its comment, unless the click selected text or a suggestion there is offered.
      eventHandlers: {
        click: (event, view) => {
          const id = event.target instanceof Element && event.target.closest<HTMLElement>('.live-comment-text')?.dataset.comment;
          if (id && !this.active && view.state.selection.main.empty) this.openComment(id);
        },
      },
    }), pageMarks.of(() => this.placesToKeep(this.binding?.offset ?? offset)), instructGapHeight, instructGap];
  }

  // held is true while changes wait for the person or for the connection, when the page marks the waiting text.
  private held(): boolean {
    return this.queued || !!this.failure || !this.shownOnline;
  }

  // marks are the waiting-text marks, the suggestions and the other participants' cursors for an editor that shows
  // the page from offset on as doc.
  private marks(offset: number, doc: Text): DecorationSet {
    const { length } = doc;
    const ranges = this.held() ? this.waitingRanges() : [];
    this.marksShown = this.marksKey();
    const marks = ranges
      .map(([from, to]) => [Math.max(0, from - offset), Math.min(length, to - offset)])
      .filter(([from, to]) => from < to)
      .map(([from, to]) => waitingMark.range(from, to));
    const tracked = trackedDecorations(doc, this.shownComments(offset, length), this.shownSuggestions(offset, length), this.shownCursors(offset, length), this.writingAgents(offset, length),
      (id, entered) => this.openComment(id, entered), (id) => this.activate(id));
    return Decoration.set([...marks, ...tracked], true);
  }

  // marksKey changes whenever the marks would be drawn differently.
  private marksKey(): string {
    return JSON.stringify([this.held() ? this.waitingRanges() : [], this.active, [...this.suggestions.values()].map((s) => [s.id, s.from, s.to, s.status]),
      [...this.participants.values()].map((p) => [p.client_id, p.cursor, this.moves.get(p.client_id)]),
      [...this.delegations.values()].filter(d => d.status === 'working').map(d => d.id),
      [...this.comments.values()].map((c) => [c.id, c.from, c.to, c.resolved]), this.openThread, this.commentDraft && [this.commentDraft.from, this.commentDraft.to]]);
  }

  // shownComments places the open comments, the one shown open and the one being written in an editor that shows the
  // page from offset on.
  private shownComments(offset: number, length: number): ShownComment[] {
    const local = this.composedLocal();
    const shown: ShownComment[] = [];
    const add = (id: string, author: string, from = 0, to = 0) => {
      if (local) [from, to] = mapRange(local, from, to);
      from = Math.max(0, from - offset);
      to = Math.min(length, to - offset);
      if (from < to) shown.push({ id, from, to, author, active: id === this.openThread });
    };
    for (const comment of this.comments.values()) if (!comment.resolved || comment.id === this.openThread) add(comment.id, comment.messages[0]?.author_name ?? '', comment.from, comment.to);
    if (this.commentDraft) add(newComment, '', this.commentDraft.from, this.commentDraft.to);
    return shown.sort((a, b) => a.from - b.from);
  }

  // shownSuggestions places each suggestion in an editor that shows the page from offset on: through the local
  // changes not accepted yet, which outdate it when they edit inside it, as they will once the server has them.
  private shownSuggestions(offset: number, length: number): ShownSuggestion[] {
    const local = this.composedLocal();
    const shown: ShownSuggestion[] = [];
    for (const suggestion of this.suggestions.values()) {
      let { from, to } = suggestion;
      let outdated = suggestion.status === 'outdated';
      if (local) {
        outdated ||= touchesInside(local, from, to);
        [from, to] = mapRange(local, from, to);
      }
      from -= offset;
      to -= offset;
      if (from < 0 || to > length) continue;
      shown.push({ suggestion, from, to, outdated, active: suggestion.id === this.active });
    }
    return shown.sort((a, b) => a.from - b.from);
  }

  // Prefer the agent's own cursor. Without one, mark only a known section or selection, never a guessed position.
  private writingAgents(offset: number, length: number) {
    const markers = new Map<number, string>();
    const present = new Set<string>();
    for (const { user, client_id } of this.participants.values()) {
      if (user.kind !== 'agent') continue;
      const at = this.cursorAt(client_id);
      if (at === null) continue;
      present.add(user.id);
      if (at >= offset && at <= offset + length) markers.set(at - offset, user.name);
    }
    for (const job of this.delegations.values()) {
      if (job.status !== 'working' || present.has(job.agent.id)) continue;
      const at = this.agentAt(job.id);
      if (at !== null && at >= offset && at <= offset + length) markers.set(at - offset, job.agent.name);
    }
    return markers;
  }

  private shownCursors(offset: number, length: number): ShownCursor[] {
    const local = this.composedLocal();
    const shown: ShownCursor[] = [];
    for (const participant of this.participants.values()) {
      if (!participant.cursor) continue;
      const at = (position: number) => (local ? local.mapPos(position) : position) - offset;
      const anchor = at(participant.cursor.anchor);
      const head = at(participant.cursor.head);
      if (head < 0 || head > length) continue;
      shown.push({ name: participant.user.name, colorClass: whoClass(participant.color, participant.user.id), moves: this.moves.get(participant.client_id) ?? 0, anchor: Math.min(length, Math.max(0, anchor)), head });
    }
    return shown;
  }

  // placesToKeep are the open suggestions and the other people's cursors, for an edit that moves text around them.
  private placesToKeep(offset: number): PageMarks {
    const length = this.binding?.view.state.doc.length ?? 0;
    return {
      ranges: this.shownSuggestions(offset, length).filter((shown) => !shown.outdated).map(({ suggestion, from, to }) => ({ id: suggestion.id, from, to })),
      places: this.shownCursors(offset, length).flatMap(({ anchor, head }) => [anchor, head]),
    };
  }

  // activateAtCaret offers the suggestion under the caret, or none when the caret left them.
  private activateAtCaret(head: number, offset: number, length: number) {
    const under = this.shownSuggestions(offset, length).find((shown) => shown.from <= head && head <= shown.to);
    let next = under?.suggestion.id ?? null;
    if (next !== this.dismissed) this.dismissed = null;
    else next = null;
    if (next === this.active) return;
    this.active = next;
    if (next && this.openThread !== newComment) this.openThread = null;
    this.notifyPeople();
  }

  // activate offers Keep and Drop for one suggestion, as a click on it does; null closes the offer.
  activate(id: string | null) {
    if (id !== null && !this.suggestions.has(id)) return;
    this.dismissed = null;
    if (id === this.active) return;
    this.active = id;
    if (id && this.openThread !== newComment) this.openThread = null;
    this.decisionError = '';
    this.notifyPeople();
    this.refreshMarks();
  }

  // showSuggestion moves the caret to a suggestion in the editor, which offers it.
  showSuggestion(id: string) {
    const binding = this.binding;
    if (!binding) return;
    const shown = this.shownSuggestions(binding.offset, binding.view.state.doc.length).find((entry) => entry.suggestion.id === id);
    if (!shown) return;
    binding.view.focus();
    // Leave room for the decision buttons, not only the line they refer to.
    binding.view.dispatch({ selection: { anchor: shown.from }, effects: EditorView.scrollIntoView(shown.from, { y: 'center' }) });
    this.activate(id);
  }

  // dismiss closes the offer, as Escape does, and gives the text focus back without offering the suggestion again.
  dismiss() {
    const id = this.active;
    this.activate(null);
    this.dismissed = id;
    this.focusEditor();
  }

  // threadAt is where the open comment's text starts in this tab's text, or -1 when it has none.
  private threadAt(): number {
    const at = this.openThread === newComment ? this.commentDraft : this.comments.get(this.openThread ?? '');
    if (at?.from === undefined) return -1;
    return this.composedLocal()?.mapPos(at.from, 1) ?? at.from;
  }

  // closeGoneThread closes the open comment when it is no longer on the page. was is that comment, which stays on show
  // while the person is writing a reply, so their next words do not land in the page.
  private closeGoneThread(was?: PageComment) {
    if (!this.openThread || (this.openThread === newComment ? this.commentDraft : this.comments.has(this.openThread))) return;
    if (this.replying && was?.id === this.openThread) this.goneThread = shownThread(was);
    if (!this.replying || this.goneThread?.id !== this.openThread) this.openThread = null;
  }

  // holdComment says whether the person is writing in the open comment: focus is in its field, or it holds words.
  holdComment(writing: boolean) {
    this.replying = writing;
  }

  // drafts are the comment being written and the one whose answer was lost.
  private drafts(): CommentDraft[] {
    return [...new Set([this.commentDraft, this.lostDraft])].filter((draft) => draft !== null);
  }

  // dropDraft gives up the comment being written.
  private dropDraft() {
    if (this.commentDraft?.sent) this.lostDraft = this.commentDraft;
    this.commentDraft = null;
  }

  // leaveThread closes the open comment when the caret, at whole-page position head, leaves its text.
  private leaveThread(head: number) {
    const comment = this.comments.get(this.openThread ?? '');
    if (comment?.from === undefined || comment.to === undefined) return;
    const [from, to] = [comment.from, comment.to].map((position) => this.composedLocal()?.mapPos(position) ?? position);
    if (head >= from && head <= to) return;
    this.openThread = null;
    this.notifyPeople();
  }

  // openComment shows a comment open. entered moves focus into it.
  openComment(id: string, entered = false) {
    if (!this.comments.has(id)) return;
    if (this.active) {
      const offered = this.active;
      this.activate(null);
      this.dismissed = offered;
    }
    this.dropDraft();
    this.openThread = id;
    this.threadEntered = entered;
    this.notifyPeople();
    this.refreshMarks();
  }

  // showComment scrolls to a comment's text and opens it, with focus in it.
  showComment(id: string) {
    const binding = this.binding;
    this.openComment(id, true);
    const at = this.openThread === id ? this.threadAt() : -1;
    if (!binding || at < 0) return;
    const shown = Math.max(0, Math.min(at - binding.offset, binding.view.state.doc.length));
    binding.view.dispatch({ selection: { anchor: shown }, effects: EditorView.scrollIntoView(shown, { y: 'center' }) });
  }

  // startComment starts a comment on the selected text, and answers why it cannot.
  startComment(): string {
    if (!this.canEdit) return 'You can read this page but not change it.';
    const about = this.selectionTarget();
    if (!about || about.target.kind !== 'selection') {
      const selected = this.binding && !this.binding.view.state.selection.main.empty;
      return selected ? 'Factory is still saving this text. Try again in a moment.' : 'Select some text first.';
    }
    const { from, to } = about.target;
    if (this.base.sliceString(from, to) !== about.quote) return 'Factory is still saving this text. Try again in a moment.';
    this.activate(null);
    this.dropDraft();
    const lost = this.lostDraft;
    this.commentDraft = { from, to, quote: about.quote, sent: lost?.from === from && lost.to === to ? lost.sent : undefined };
    this.openThread = newComment;
    this.threadEntered = true;
    this.notifyPeople();
    this.refreshMarks();
    return '';
  }

  // closeComment closes the open comment, or gives up the one being written. With an id it closes only that one.
  closeComment(id = this.openThread) {
    if (id !== this.openThread) return;
    this.openThread = null;
    this.dropDraft();
    this.notifyPeople();
    this.refreshMarks();
  }

  // commentSpot is where the open comment's text is drawn, relative to container's box.
  commentSpot(id: string, container: HTMLElement): SuggestionSpot | null {
    return this.binding ? trackedSpot(this.binding.view, 'comment', id, container) : null;
  }

  // revealComment scrolls the open comment's text into view with margin pixels clear below it, for a phone's sheet.
  revealComment(margin: number) {
    const binding = this.binding;
    const at = this.threadAt();
    if (!binding || at < 0) return;
    const shown = Math.max(0, Math.min(at - binding.offset, binding.view.state.doc.length));
    binding.view.dispatch({ effects: EditorView.scrollIntoView(shown, { y: 'nearest', yMargin: margin }) });
  }

  // addComment adds the comment being written, and runs added just before its card closes. Like the calls below it
  // answers '' or why it failed in a few words.
  async addComment(body: string, added: () => void): Promise<string> {
    const draft = this.commentDraft;
    if (!draft) return 'Select the text again.';
    if (draft.to <= draft.from) return 'The text you selected changed. Select it again.';
    const again = draft.sent?.request.body === body && draft.sent.request.epoch === this.epoch ? draft.sent : null;
    const sent = again ?? { request: { epoch: this.epoch, rev: getSyncedVersion(this.state), from: draft.from, to: draft.to, body }, key: newStepID() };
    draft.sent = sent;
    const events = this.commentEvents;
    const answer = await this.sendComment(() => postComment(this.path, this.csrf(), sent.request, sent.key));
    if (typeof answer === 'string') return answer;
    if (this.lostDraft?.sent?.key === sent.key) this.lostDraft = null;
    // A late answer does not close a card the person opened since, where they may be typing.
    if (this.commentDraft !== draft) return '';
    // Steps since moved the draft's own range, and the event with the server's positions follows.
    if (events === this.commentEvents && !this.comments.has(answer.id)) this.comments.set(answer.id, { ...answer, from: draft.from, to: draft.to });
    draft.sent = undefined;
    added();
    this.closeComment(newComment);
    return '';
  }

  // reply adds a message to a comment.
  async reply(id: string, body: string): Promise<string> {
    const fingerprint = JSON.stringify([id, body]);
    const key = this.replyKeys.get(fingerprint) ?? newStepID();
    this.replyKeys.set(fingerprint, key);
    const refused = await this.changeComment(id, () => postCommentAction(this.path, this.csrf(), id, 'replies', { body }, key));
    if (!refused) this.replyKeys.delete(fingerprint);
    return refused;
  }

  // settleComment resolves a comment, or reopens it.
  settleComment(id: string, resolved: boolean): Promise<string> {
    const key = newStepID();
    return this.changeComment(id, () => postCommentAction(this.path, this.csrf(), id, resolved ? 'resolve' : 'reopen', {}, key));
  }

  // deleteMessage deletes one of the person's own messages, and the whole comment with its first one.
  async deleteMessage(id: string, message: string): Promise<string> {
    const events = this.commentEvents;
    const answer = await this.sendComment(() => deleteCommentMessage(this.path, this.csrf(), id, message));
    if (typeof answer === 'string') return answer;
    const known = this.comments.get(id);
    if (known && events === this.commentEvents) {
      if (known.messages[0]?.id === message) this.comments.delete(id);
      else this.comments.set(id, { ...known, messages: known.messages.filter((entry) => entry.id !== message) });
      this.closeGoneThread();
      this.notifyPeople();
      this.refreshMarks();
    }
    return '';
  }

  // changeComment takes the server's answer about a known comment. Its positions come only with events, so the known
  // ones stay.
  private async changeComment(id: string, send: () => Promise<PageComment>): Promise<string> {
    const events = this.commentEvents;
    const answer = await this.sendComment(send);
    if (typeof answer === 'string') return answer;
    const known = this.comments.get(id);
    if (known && events === this.commentEvents) {
      this.comments.set(id, { ...answer, from: known.from, to: known.to });
      this.notifyPeople();
      this.refreshMarks();
    }
    return '';
  }

  // sendComment sends one comment call, again after a network error, and answers with why it failed in a few words.
  private async sendComment<T>(send: () => Promise<T>): Promise<T | string> {
    for (let attempt = 0; ; attempt++) {
      try {
        return await send();
      } catch (caught) {
        const error = caught instanceof LiveError ? caught : new LiveError(0, 'network', 'Factory could not reach the server.');
        if (error.code === 'network' && attempt < 2 && !this.closed) {
          await new Promise((resolve) => window.setTimeout(resolve, retryDelay(attempt)));
          continue;
        }
        // An unknown comment or client, or a new epoch, means this tab's view of the page is out of date.
        if (error.code === 'epoch_changed' || error.code === 'resync_required' || error.code === 'not_found') this.outOfDate(error.code);
        return commentMessage(error);
      }
    }
  }

  // placeComment takes a comment whose positions are at rev and moves it to the synced revision.
  private placeComment(comment: PageComment, rev: number) {
    let { from, to } = comment;
    if (from !== undefined && to !== undefined) {
      for (const changes of this.since(rev)) [from, to] = mapRange(changes, from, to);
      from = Math.min(from, this.base.length);
      to = Math.min(to, this.base.length);
    }
    this.comments.set(comment.id, { ...comment, from, to });
  }

  // findAgain is where a draft's text is after the page was opened again: where it was, else its only place in the
  // page, else nowhere.
  private findAgain({ from, quote }: CommentDraft): { from: number; to: number } {
    const text = this.base.toString();
    const at = text.startsWith(quote, from) ? from : text.indexOf(quote);
    return at < 0 || (at !== from && text.includes(quote, at + 1)) ? { from: 0, to: 0 } : { from: at, to: at + quote.length };
  }

  // editorElement is the bound editor's text, where focus goes back to after a popover over it closes.
  editorElement(): HTMLElement | null {
    return this.binding?.view.contentDOM ?? null;
  }

  // focusEditor gives the editor focus back, as after a decision or Escape.
  focusEditor() {
    this.binding?.view.focus();
  }

  // popoverAt is where a suggestion's text is drawn, relative to container's box, for its popover.
  popoverAt(id: string, container: HTMLElement): SuggestionSpot | null {
    const binding = this.binding;
    return binding ? trackedSpot(binding.view, 'suggestion', id, container) : null;
  }

  // revealActive scrolls the offered suggestion into view with margin pixels clear below it, for a phone's bottom sheet.
  revealActive(margin: number) {
    const binding = this.binding;
    if (!binding || !this.active) return;
    const shown = this.shownSuggestions(binding.offset, binding.view.state.doc.length).find((entry) => entry.suggestion.id === this.active);
    if (shown) binding.view.dispatch({ effects: EditorView.scrollIntoView(shown.to, { y: 'nearest', yMargin: margin }) });
  }

  // decide keeps or drops one suggestion, or the listed ones with keep-all and drop-all. The change a keep makes comes
  // back as an ordinary step from the server, so nothing is applied here. A batch skips outdated suggestions, so after
  // drop-all the outdated ones it returned are dropped one at a time.
  async decide(decision: Decision, ids: string | string[]): Promise<boolean> {
    if (this.busy || this.closed) return false;
    this.busy = true;
    this.decisionError = '';
    this.notifyPeople();
    const answer = await this.sendDecision(decision, ids);
    let ok = answer !== null;
    if (answer && decision === 'drop' && Array.isArray(ids)) {
      for (const suggestion of answer.suggestions ?? []) {
        if (suggestion.status !== 'outdated') continue;
        if (!(await this.sendDecision('drop', suggestion.id))) {
          ok = false;
          break;
        }
      }
    }
    this.busy = false;
    if (this.active && !this.suggestions.has(this.active)) this.active = null;
    this.notifyPeople();
    this.refreshMarks();
    return ok;
  }

  // sendDecision posts one decision and settles the suggestions it answers with, or answers null and sets the error. A
  // retry after a network error reuses the Idempotency-Key, so the server answers it once.
  private async sendDecision(decision: Decision, ids: string | string[]): Promise<SuggestionDecisionResponse | null> {
    const batch = Array.isArray(ids);
    const path = batch ? `${this.path}/suggestions/${decision}-all` : `${this.path}/suggestions/${encodeURIComponent(ids)}/${decision}`;
    const body = batch ? { epoch: this.epoch, ids } : { epoch: this.epoch };
    const key = newStepID();
    for (let attempt = 0; !this.closed; attempt++) {
      try {
        const answer = await postDecision(path, this.csrf(), body, key);
        for (const suggestion of answer.suggestions ?? []) this.settle(suggestion, answer.rev);
        return answer;
      } catch (caught) {
        const error = caught instanceof LiveError ? caught : new LiveError(0, 'network', 'Factory could not reach the server.');
        if (error.code === 'network' && attempt < 2) {
          await new Promise((resolve) => window.setTimeout(resolve, retryDelay(attempt)));
          continue;
        }
        // An unknown suggestion or client, or a new epoch, means this tab's view of the page is out of date.
        if (error.code === 'epoch_changed' || error.code === 'not_found') this.outOfDate(error.code);
        this.decisionError = decisionMessage(error);
        return null;
      }
    }
    return null;
  }

  // takeDelegation records a delegation's newest state. One that ends while this tab watches is shown until dismissed.
  private takeDelegation(delegation: Delegation) {
    const known = this.delegations.get(delegation.id);
    if (known && ended(known) && !ended(delegation)) return;
    this.delegations.set(delegation.id, delegation);
    if ((!known || !ended(known)) && ended(delegation) && !this.shownFinished.includes(delegation.id)) this.shownFinished.push(delegation.id);
  }

  // selectionTarget is the editor's selection as a delegation target: its positions at the synced revision, and the
  // selected text. A change of this tab's that the server has not accepted yet is mapped out of the positions.
  selectionTarget(): DelegateTarget | null {
    const binding = this.binding;
    if (!binding) return null;
    const { from, to } = binding.view.state.selection.main;
    if (from === to) return null;
    const start = binding.offset + from;
    const end = binding.offset + to;
    const quote = this.state.doc.sliceString(start, end);
    const back = this.composedLocal()?.invertedDesc;
    const [base, baseEnd] = back ? [back.mapPos(start, 1), back.mapPos(end, -1)] : [start, end];
    // Text this tab typed that the server has not accepted yet has no place at the synced revision.
    if (baseEnd <= base) return null;
    return { target: { kind: 'selection', from: base, to: baseEnd, rev: getSyncedVersion(this.state), quote }, quote };
  }

  // replyTarget is what a reply note on an ended delegation is about: its selection, followed through the steps
  // since, while the text there is unchanged; otherwise the section that holds it now; or its own target as it was.
  replyTarget(id: string): DelegateTarget | null {
    const delegation = this.delegations.get(id);
    if (!delegation) return null;
    const target = delegation.target;
    if (target.kind === 'section') return { target, quote: target.heading_path[target.heading_path.length - 1] ?? '' };
    if (target.kind !== 'selection') return null;
    const synced = getSyncedVersion(this.state);
    let [from, to] = [target.from, target.to];
    if (target.rev !== synced) {
      const since = this.since(target.rev);
      if (!since.length) return { target, quote: target.quote };
      for (const changes of since) [from, to] = mapRange(changes, from, to);
    }
    if (this.base.sliceString(from, to) === target.quote) return { target: { ...target, from, to, rev: synced }, quote: target.quote };
    const section = sectionAt(this.base.toString(), from);
    return section ? { target: { kind: 'section', heading_path: section.path }, quote: section.path[section.path.length - 1] } : { target, quote: target.quote };
  }

  // spotAt is where the editor draws whole-page position pos, relative to container's box, for a popover beside it.
  spotAt(pos: number, container: HTMLElement): SuggestionSpot | null {
    const binding = this.binding;
    if (!binding) return null;
    const at = Math.max(0, Math.min(pos - binding.offset, binding.view.state.doc.length));
    const coords = binding.view.coordsAtPos(at);
    if (!coords) return null;
    const box = container.getBoundingClientRect();
    return { top: coords.top - box.top, bottom: coords.bottom - box.top, left: coords.left - box.left };
  }

  // selectionSpot is below the editor's selection, relative to container's box: under its last line, from where it
  // starts when it is one line, otherwise from the start of the text.
  selectionSpot(container: HTMLElement): SuggestionSpot | null {
    const binding = this.binding;
    if (!binding) return null;
    const { from, to } = binding.view.state.selection.main;
    const start = this.spotAt(binding.offset + from, container);
    const end = this.spotAt(binding.offset + to, container);
    if (!start || !end) return null;
    const left = start.top === end.top ? start.left : (this.spotAt(binding.offset, container)?.left ?? 0);
    return { ...end, left };
  }

  // makeInstructGap makes room of height pixels in the text's flow under the selection's last line, or none with 0, and
  // answers where the room is, relative to container's box.
  makeInstructGap(height: number, container: HTMLElement | null): { top: number } | null {
    const view = this.binding?.view;
    if (!view) return null;
    if (view.state.field(instructGapHeight, false) !== height) view.dispatch({ effects: setInstructGap.of(height) });
    const gap = view.dom.querySelector('.live-instruct-gap');
    if (!height || !gap || !container) return null;
    return { top: gap.getBoundingClientRect().top - container.getBoundingClientRect().top };
  }

  // delegate hands work to an agent with the request's Idempotency-Key. A retry after a network error reuses the key,
  // so the server starts the work once. The answer is shown as the agent's work at once; the stream follows it.
  async delegate(request: DelegationRequest, key: string): Promise<Delegation> {
    for (let attempt = 0; ; attempt++) {
      try {
        const delegation = await postDelegation(this.delegationsPath, this.csrf(), request, key);
        if (!this.closed) {
          this.takeDelegation(delegation);
          this.notifyPeople();
        }
        return delegation;
      } catch (caught) {
        const error = caught instanceof LiveError ? caught : new LiveError(0, 'network', 'Factory could not reach the server.');
        if (error.code === 'network' && attempt < 2 && !this.closed) {
          await new Promise((resolve) => window.setTimeout(resolve, retryDelay(attempt)));
          continue;
        }
        throw error;
      }
    }
  }

  // cancelDelegation stops an agent's work. Work that already ended is not an error: its end arrives on the stream,
  // and is read now in case it has not.
  async cancelDelegation(id: string): Promise<string> {
    try {
      this.takeDelegation(await cancelDelegation(this.delegationsPath, this.csrf(), id));
    } catch (caught) {
      const error = caught instanceof LiveError ? caught : new LiveError(0, 'network', 'Factory could not reach the server.');
      if (error.code !== 'delegation_finished') return error.code === 'read_only' ? 'You can read this page but not change it.' : error.code === 'network' ? 'Factory could not reach the server. Try again.' : error.message;
      try {
        this.takeDelegation(await getDelegation(this.delegationsPath, id));
      } catch {
        // The stream brings the end anyway.
      }
    }
    if (!this.closed) this.notifyPeople();
    return '';
  }

  // dismissDelegation stops showing an ended delegation.
  dismissDelegation(id: string) {
    this.shownFinished = this.shownFinished.filter((shown) => shown !== id);
    this.notifyPeople();
  }

  // placeSuggestion takes a suggestion whose positions are at rev and moves it to the synced revision, outdating it
  // when a step since then edited inside it.
  private placeSuggestion(suggestion: Suggestion, rev: number) {
    if (this.decided.has(suggestion.id)) return;
    let { from, to, status } = suggestion;
    for (const changes of this.since(rev)) {
      if (status === 'open' && touchesInside(changes, from, to)) status = 'outdated';
      [from, to] = mapRange(changes, from, to);
    }
    const length = this.base.length;
    this.suggestions.set(suggestion.id, { ...suggestion, from: Math.min(from, length), to: Math.min(Math.max(from, to), length), status });
  }

  // settle records a decision made at rev. A kept suggestion stays drawn until its step arrives.
  private settle(suggestion: Suggestion, rev: number) {
    if (suggestion.status === 'open' || suggestion.status === 'outdated') {
      const known = this.suggestions.get(suggestion.id);
      if (known) this.suggestions.set(suggestion.id, { ...known, status: known.status === 'outdated' ? 'outdated' : suggestion.status });
      return;
    }
    const known = this.suggestions.get(suggestion.id);
    if (suggestion.status === 'dropped' || getSyncedVersion(this.state) >= rev) {
      this.suggestions.delete(suggestion.id);
      this.decided.add(suggestion.id);
    } else if (known) this.suggestions.set(suggestion.id, { ...known, status: 'kept' });
  }

  // since lists the accepted changes after rev, or none when the log no longer reaches back that far.
  private since(rev: number): ChangeSet[] {
    const start = this.log.findIndex((entry) => entry.rev === rev + 1);
    return start < 0 ? [] : this.log.slice(start).map((entry) => entry.changes);
  }

  // advance moves the suggestions and cursors through one accepted step. The step that keeps a suggestion settles it.
  private advance(changes: ChangeSet, rev: number, keptID?: string) {
    this.log.push({ rev, changes });
    if (this.log.length > logSteps) this.log.shift();
    for (const [id, suggestion] of this.suggestions) {
      if (id === keptID) {
        this.suggestions.delete(id);
        this.decided.add(id);
        continue;
      }
      const status = suggestion.status === 'open' && touchesInside(changes, suggestion.from, suggestion.to) ? 'outdated' : suggestion.status;
      const [from, to] = mapRange(changes, suggestion.from, suggestion.to);
      this.suggestions.set(id, { ...suggestion, from, to, status });
    }
    for (const [id, comment] of this.comments) {
      if (comment.from === undefined || comment.to === undefined) continue;
      const [from, to] = mapRange(changes, comment.from, comment.to);
      if (from !== comment.from || to !== comment.to) this.comments.set(id, { ...comment, from, to });
    }
    for (const draft of this.drafts()) [draft.from, draft.to] = mapRange(changes, draft.from, draft.to);
    for (const participant of this.participants.values()) {
      if (participant.cursor) participant.cursor = { anchor: changes.mapPos(participant.cursor.anchor), head: changes.mapPos(participant.cursor.head), rev };
    }
    if (this.active && !this.suggestions.has(this.active)) this.active = null;
  }

  // join adds or updates another tab on the page; its cursor is moved to the synced revision.
  private join(participant: Participant) {
    if (participant.client_id === this.clientID) return;
    const cursor = this.placeCursor(participant.cursor);
    this.moveSeen(participant.client_id, this.participants.get(participant.client_id)?.cursor ?? null, cursor);
    this.participants.set(participant.client_id, { ...participant, cursor });
    this.joined?.add(participant.client_id);
  }

  // moveSeen counts a cursor move from before to after, so the caret shows its name again.
  private moveSeen(clientID: string, before: Cursor | null, after: Cursor | null) {
    if (after && (!before || before.anchor !== after.anchor || before.head !== after.head)) this.moves.set(clientID, (this.moves.get(clientID) ?? 0) + 1);
  }

  private placeCursor(cursor: Cursor | null): Cursor | null {
    if (!cursor) return null;
    const synced = getSyncedVersion(this.state);
    if (cursor.rev > synced) return null;
    let { anchor, head } = cursor;
    for (const changes of this.since(cursor.rev)) {
      anchor = changes.mapPos(anchor);
      head = changes.mapPos(head);
    }
    const length = this.base.length;
    return { anchor: Math.min(anchor, length), head: Math.min(head, length), rev: synced };
  }

  // rejoined drops the participants the server did not name again after the stream opened: they left meanwhile.
  private rejoined() {
    window.clearTimeout(this.rejoinTimer);
    const joined = this.joined;
    this.joined = null;
    if (!joined) return;
    for (const id of [...this.participants.keys()]) if (!joined.has(id)) {
      this.participants.delete(id);
      this.moves.delete(id);
    }
    this.notifyPeople();
    this.refreshMarks();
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

  // local takes one change typed in the bound editor, whose state is now editor. It
  // answers false when the editor no longer matched the page: its text is then kept as a held change, so nothing typed
  // is lost, and the editor is made again from the page.
  private local(changes: ChangeSet, binding: Binding, editor: EditorState): boolean {
    if (changes.length !== this.state.doc.length) {
      const wanted = this.state.doc.sliceString(0, binding.offset) + editor.doc.toString();
      const kept = diff(this.text(), wanted);
      if (!kept.empty) {
        this.state = this.state.update({ changes: kept }).state;
        this.moveFollowed(kept);
        this.cancelInFlight();
        this.queued = true;
      }
      const { anchor, head } = editor.selection.main;
      const caret = { anchor: anchor + binding.offset, head: head + binding.offset, focused: binding.view.hasFocus };
      this.binding = null;
      // The editor is in the middle of an update here, so it is replaced just after it.
      queueMicrotask(() => this.replaceEditor(binding, caret));
      this.notify();
      return false;
    }
    this.state = this.state.update({ changes }).state;
    this.moveFollowed(changes);
    if (this.offline && !this.queued) this.queued = true;
    this.notify();
    this.trySend();
    return true;
  }

  // follow keeps a range of the page in its place while this person and others write around it, until it is let go.
  follow(from: number, to: number) {
    const range = { from, to };
    this.followed.add(range);
    return { range, letGo: () => void this.followed.delete(range) };
  }

  private moveFollowed(changes: ChangeSet) {
    for (const range of this.followed) [range.from, range.to] = mapRange(changes, range.from, range.to);
  }

  // change takes one change of the whole page that this tab makes outside the editor, such as a new type.
  change(edit: { from: number; to: number; insert: string }) {
    if (this.closed || !this.canEdit || this.resyncing) return;
    const changes = this.state.changes(edit);
    this.state = this.state.update({ changes }).state;
    if (this.offline && !this.queued) this.queued = true;
    this.toEditor(changes);
    this.notify();
    this.trySend();
  }

  // trySend sends the unsent changes as one step when nothing is in flight and the person has not been asked to decide.
  private trySend() {
    this.checkOffline();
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
        this.advance(changes, answer.rev);
        this.state = receiveUpdates(this.state, [{ changes, clientID: this.clientID }]).state;
        this.base = changes.apply(this.base);
        this.wroteRev = answer.rev;
        this.finishInFlight();
        this.notifyPeople();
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
      // A change refused the first time it was sent is surely not in the page. One sent before may have landed.
      void this.resync(this.retryAttempt === 0);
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
    // A cursor sent before this step was accepted stands before its text.
    if (this.binding) this.moveCursor(this.binding.view, this.binding.offset);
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
      this.advance(changes, step.rev, step.suggestion_id);
      // A step that keeps a suggestion carries the client of the person who kept it, but the server made it: it is
      // never this tab's own typing, so it is applied as a remote change.
      if (step.client_id === this.clientID) this.wroteRev = step.rev;
      const mine = step.client_id === this.clientID && !step.suggestion_id;
      if (mine) own = true;
      updates.push({ changes, clientID: mine ? step.client_id : `server:${step.step_id}` });
    }
    const transaction = receiveUpdates(this.state, updates);
    this.state = transaction.state;
    this.base = base;
    if (transaction.docChanged) this.toEditor(transaction.changes);
    // Held changes that the replayed log shows were accepted after all are no longer waiting.
    if (!sendableUpdates(this.state).length) this.queued = false;
    if (own && this.inFlight) this.finishInFlight();
    else this.notify();
    this.notifyPeople();
  }

  // toEditor applies a change of the whole page to the bound editor, which shows the page from its offset on.
  private toEditor(changes: ChangeSet) {
    this.moveFollowed(changes);
    const binding = this.binding;
    if (!binding || changes.empty) return;
    let title = binding.hidden(this.text()) !== binding.offset;
    changes.iterChangedRanges((fromA) => {
      if (fromA < binding.offset) title = true;
    });
    if (title) {
      const offset = binding.hidden(this.text());
      if (this.state.doc.sliceString(offset) === binding.view.state.doc.toString()) {
        // Only the hidden part changed, such as the page's type.
        binding.offset = offset;
        binding.view.dispatch({ annotations: liveRemote.of(true) });
        binding.onTitleChange(this.text(), true);
        return;
      }
      const { anchor, head } = binding.view.state.selection.main;
      this.binding = null;
      this.replaceEditor(binding, { anchor: changes.mapPos(anchor + binding.offset), head: changes.mapPos(head + binding.offset), focused: binding.view.hasFocus });
      return;
    }
    binding.view.dispatch({
      changes: shift(changes, -binding.offset),
      annotations: [liveRemote.of(true), Transaction.addToHistory.of(false), Transaction.remote.of(true)],
    });
  }

  // replaceEditor has the page make the editor again. Only an editor made during the call takes the old one's caret.
  private replaceEditor(binding: Binding, caret: Caret) {
    this.caret = caret;
    try {
      binding.onTitleChange(this.text(), false);
    } finally {
      this.caret = null;
    }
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
        this.checkOffline();
        this.online = true;
        this.offline = false;
        this.lostAt = 0;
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
        // The server names everyone on the page after it opens the stream; whoever it does not name has left.
        this.joined = new Set();
        this.heardSince = false;
        window.clearTimeout(this.rejoinTimer);
        this.rejoinTimer = window.setTimeout(() => this.rejoined(), rejoinMs);
      },
      onEvent: (event) => {
        this.heard();
        this.heardSince = true;
        this.receive(event);
      },
      onLost: (closed) => {
        const refused = closed && !opened;
        opened = false;
        // A stream that closes after it was heard has named everyone already.
        if (this.joined && this.heardSince) this.rejoined();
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
  // While a change is on its way it waits for the answer, which tells whether the change landed: without it the person
  // would be asked to send the change themselves. Going offline ends that wait.
  private resyncLater() {
    this.stream?.close();
    this.stream = null;
    window.clearTimeout(this.reconnectTimer);
    this.awaitsAnswer = Boolean(this.inFlight && !this.inFlight.answered && !this.offline);
    this.reconnectTimer = window.setTimeout(() => {
      if (this.inFlight && !this.inFlight.answered && !this.offline) this.resyncLater();
      else void this.resync();
    }, retryDelay(this.reconnectAttempt++));
  }

  // outOfDate opens the page again after the server refused something other than a change of the text. A page that only
  // moved refuses a cursor or a comment too, and that can arrive before the answer to the change on its way.
  private outOfDate(code: string) {
    if (this.closed || this.gone) return;
    if (code === 'not_found' && this.inFlight && !this.offline) {
      this.lost();
      this.resyncLater();
    } else void this.resync();
  }

  private lost() {
    window.clearTimeout(this.silentTimer);
    this.disconnected();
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
  }

  // disconnected starts the offline limit at the moment the live connection ended, whatever the reason. Only a stream
  // that opens again stops it.
  private disconnected() {
    this.online = false;
    if (this.lostAt) return;
    this.lostAt = Date.now();
    this.offlineTimer = window.setTimeout(() => this.goOffline(), offlineAfterMs);
  }

  // checkOffline applies the limit also when its timer is late, as on a computer that slept.
  private checkOffline() {
    if (this.lostAt && !this.offline && !this.gone && Date.now() - this.lostAt >= offlineAfterMs) this.goOffline();
  }

  // goOffline holds every change not sent yet for the person. What they type from here on waits too.
  private goOffline() {
    this.offline = true;
    if (sendableUpdates(this.state).length) {
      this.cancelInFlight();
      this.queued = true;
    }
    this.notify();
    // The wait for the answer is over, so the person is asked now and not after the rest of a long back-off.
    if (this.awaitsAnswer) void this.resync();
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
        // The answer to a change on its way tells whether it landed, so it is heard first when the page only moved.
        if (event.data.reason === 'moved' && this.inFlight) {
          this.lost();
          this.resyncLater();
          return;
        }
        void this.resync();
        return;
      case 'error':
        // The server closes the stream after an error; it is opened again after a pause.
        this.lost();
        this.reconnectLater();
        return;
      case 'participant.join':
        this.join(event.data.participant);
        break;
      case 'participant.leave':
        this.participants.delete(event.data.client_id);
        this.moves.delete(event.data.client_id);
        break;
      case 'presence': {
        const participant = this.participants.get(event.data.client_id);
        if (!participant) return;
        const cursor = this.placeCursor(event.data.cursor);
        this.moveSeen(participant.client_id, participant.cursor, cursor);
        participant.cursor = cursor;
        break;
      }
      case 'suggestion.create':
      case 'suggestion.update':
        if (event.data.suggestion.status === 'open' || event.data.suggestion.status === 'outdated') this.placeSuggestion(event.data.suggestion, event.data.rev);
        else this.settle(event.data.suggestion, event.data.rev);
        break;
      case 'suggestion.resolve':
        this.settle(event.data.suggestion, event.data.rev);
        break;
      case 'delegation.status':
      case 'delegation.done':
        this.takeDelegation(event.data.delegation);
        break;
      case 'comment':
        this.commentEvents++;
        this.placeComment(event.data.comment, event.data.rev);
        break;
      case 'comment_removed':
        this.commentEvents++;
        {
          const was = this.comments.get(event.data.id);
          this.comments.delete(event.data.id);
          this.closeGoneThread(was);
        }
        break;
      default:
        return;
    }
    if (this.active && !this.suggestions.has(this.active)) this.active = null;
    this.notifyPeople();
    this.refreshMarks();
  }

  // resync opens the page again after the server could not continue the old step log. Unsent changes are kept and held
  // for the person to send, review or discard; they are never sent by themselves. The one exception is a page that was
  // only renamed, when nothing else changed in it and every unsent change surely did not land: typing then just goes on.
  // notLanded says that of the change in flight.
  // What was typed while the page could not be opened waits like all that was typed offline.
  private async resync(notLanded = false) {
    if (this.resyncing || this.closed || this.gone) return;
    this.resyncing = true;
    this.awaitsAnswer = false;
    const wasCalled = this.file;
    const sure = !this.queued && (!this.inFlight || notLanded);
    window.clearTimeout(this.reconnectTimer);
    window.clearTimeout(this.silentTimer);
    this.stream?.close();
    this.stream = null;
    this.disconnected();
    this.shownOnline = false;
    this.cancelInFlight();
    this.notify();
    const snapshot = await this.openAgain();
    if (!snapshot || this.closed) return;
    this.checkOffline();
    const goesOn = sure && !this.queued && this.file !== wasCalled && snapshot.epoch === this.epoch && snapshot.rev === getSyncedVersion(this.state);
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
      this.queued = !kept.empty && !goesOn;
    } else {
      toEditor = diff(current, snapshot.text);
      this.state = headless(next, snapshot.rev, snapshot.you.client_id);
      this.queued = false;
    }
    const reopened = diff(this.base.toString(), snapshot.text);
    for (const draft of this.drafts()) [draft.from, draft.to] = mapRange(reopened, draft.from, draft.to);
    this.base = next;
    this.epoch = snapshot.epoch;
    this.assetID = snapshot.asset_id || this.assetID;
    this.clientID = snapshot.you.client_id;
    this.seq = snapshot.seq;
    this.savedRev = snapshot.saved_rev;
    this.wroteRev = 0;
    this.canEdit = snapshot.you.can_edit;
    this.load(snapshot);
    this.resyncing = false;
    this.toEditor(toEditor);
    // The new client has told no one where its cursor is, so the cursor is announced again once the stream opens.
    this.sentCursor = 'null';
    if (this.binding) this.moveCursor(this.binding.view, this.binding.offset);
    this.notify();
    this.notifyPeople();
    this.connect();
  }

  // openAgain opens the page until the server answers, and follows it to its new name when it was renamed. It answers
  // null when the tab closed meanwhile, or when the page is gone.
  private async openAgain(): Promise<Snapshot | null> {
    let missing = 0;
    for (let attempt = 0; !this.closed; attempt++) {
      try {
        const snapshot = await this.openSame(this.file);
        if (snapshot) return snapshot;
        const file = this.assetID ? await fileOf(this.assetID, this.notebook) : '';
        const moved = file && file !== this.file ? await this.openSame(file) : null;
        if (moved) {
          this.file = file;
          this.path = livePath(this.notebook, file);
          return moved;
        }
        // A server that restarts may not know its pages for a moment, so it is asked once more before this is final.
        if (++missing > 1) {
          this.end();
          return null;
        }
      } catch {
        // No answer, or one that says nothing about the page: it is asked again, and the tab is offline until then.
        if (!this.offline) this.goOffline();
      }
      await new Promise((resolve) => window.setTimeout(resolve, retryDelay(attempt)));
    }
    return null;
  }

  // openSame opens the page with this file name. It answers null when there is none, or when it is another page, which
  // must never get this tab's text. An answer that does not say which page it is counts as no answer.
  private async openSame(file: string): Promise<Snapshot | null> {
    let snapshot: Snapshot | null;
    try {
      snapshot = await openLive(livePath(this.notebook, file));
    } catch (error) {
      if (error instanceof LiveError && error.code === 'not_found') return null;
      throw error;
    }
    if (!snapshot) throw new LiveError(0, '', "Factory couldn't finish this. Try again.");
    const which = sameNote(this, snapshot);
    if (which === 'unknown') throw new LiveError(0, '', "Factory couldn't finish this. Try again.");
    return which === 'same' ? snapshot : null;
  }

  // end stops a session whose page is gone. The text stays on the screen, with the changes that were not sent marked.
  private end() {
    if (this.closed) return;
    window.clearTimeout(this.offlineTimer);
    this.gone = true;
    this.canEdit = false;
    this.queued = false;
    this.resyncing = false;
    this.cursor = null;
    this.sentCursor = 'null';
    this.participants.clear();
    this.active = null;
    this.notify();
    this.notifyPeople();
    this.refreshMarks();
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
    // A cursor due now is sent at once, while the stream is known to be up.
    if (wait === 0) {
      this.sendPresence();
      return;
    }
    this.presenceTimer = window.setTimeout(() => {
      this.presenceTimer = undefined;
      this.sendPresence();
    }, wait);
  }

  // hideCursor takes this tab's cursor off the page as it leaves. The server keeps the tab itself a while longer, in
  // case it comes back, and its cursor would stand in the text as if someone were still there.
  private hideCursor(tabCloses: boolean) {
    if (this.closed || this.sentCursor === 'null') return;
    this.sentCursor = 'null';
    postPresence(this.path, this.csrf(), { epoch: this.epoch, client_id: this.clientID, cursor: null }, tabCloses).catch(() => {});
  }

  private leaving = () => this.hideCursor(true);

  private sendPresence() {
    const cursor = JSON.stringify(this.cursor);
    if (!this.online || this.closed || cursor === this.sentCursor) return;
    this.sentCursor = cursor;
    this.lastPresence = Date.now();
    postPresence(this.path, this.csrf(), { epoch: this.epoch, client_id: this.clientID, cursor: this.cursor }).catch((caught) => {
      if (caught instanceof LiveError && (caught.code === 'epoch_changed' || caught.code === 'not_found')) this.outOfDate(caught.code);
    });
  }

  private computeStatus(): LiveStatus {
    // waiting counts the changes as Review lists them, so typing a word is one change, not one per key.
    let waiting = 0;
    this.composedLocal()?.iterChanges(() => waiting++);
    // Changes that cancel out still wait to be sent, and count as one.
    if (!waiting && sendableUpdates(this.state).length) waiting = 1;
    let write: WriteState = 'confirmed';
    if (this.failure || (this.gone && waiting)) write = 'failed';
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
      file: this.file,
      gone: this.gone,
    };
  }

  // cursorAt is where a participant's cursor is in this tab's text, or null when it is not in the text.
  private cursorAt(clientID: string): number | null {
    const cursor = this.participants.get(clientID)?.cursor;
    return cursor ? this.composedLocal()?.mapPos(cursor.head) ?? cursor.head : null;
  }

  // agentAt is where the text an agent works on starts in this tab's text, or null when that is not known.
  private agentAt(id: string, all?: Heading[]): number | null {
    const target = this.delegations.get(id)?.target;
    if (target?.kind === 'section') {
      const start = sectionStart(all ?? headings(this.text()), target.heading_path);
      return start < 0 ? null : start;
    }
    if (target?.kind !== 'selection') return null;
    const since = target.rev === getSyncedVersion(this.state) ? [] : this.since(target.rev);
    if (!since.length && target.rev !== getSyncedVersion(this.state)) return null;
    const at = since.reduce((position, changes) => changes.mapPos(position, 1), target.from);
    return this.composedLocal()?.mapPos(at, 1) ?? at;
  }

  // watchPlaces keeps the places in LivePeople up to date until the returned function is called. Reading the page's
  // headings costs too much to do on every key press while nobody looks at them.
  watchPlaces = () => {
    this.placeWatchers++;
    this.notifyPeople();
    return () => {
      this.placeWatchers--;
      this.notifyPeople();
    };
  };

  // showPlace scrolls to a person's cursor, or to the text an agent works on. The caret here stays where it is, and
  // the person's name shows at their cursor again. It returns false when there is nowhere to scroll to.
  showPlace(id: string): boolean {
    const binding = this.binding;
    const at = this.cursorAt(id) ?? this.agentAt(id);
    if (!binding || at === null) return false;
    if (this.participants.has(id)) this.moves.set(id, (this.moves.get(id) ?? 0) + 1);
    const shown = Math.max(0, Math.min(at - binding.offset, binding.view.state.doc.length));
    binding.view.dispatch({ effects: EditorView.scrollIntoView(shown, { y: 'center' }) });
    this.refreshMarks();
    return true;
  }

  private computePeople(): LivePeople {
    const all = this.placeWatchers ? headings(this.text()) : null;
    const placeOf = (at: (all: Heading[]) => number | null) => {
      const position = all && at(all);
      return position === null ? null : headingAbove(all!, position);
    };
    const shown = [...this.suggestions.values()].sort((a, b) => a.from - b.from);
    const local = this.composedLocal();
    return {
      canEdit: this.canEdit,
      // This person's own other tabs, and the one they just reloaded, are not someone else on the page.
      people: [...this.participants.values()].filter((p) => p.user.id !== this.userID).map((p) => ({ clientID: p.client_id, user: p.user, colorClass: whoClass(p.color, p.user.id), place: placeOf(() => this.cursorAt(p.client_id)) })),
      agents: [...this.delegations.values()].filter((d) => !ended(d))
        .map((d) => ({ id: d.id, agent: d.agent, activity: d.activity || (d.status === 'queued' ? 'Waiting to start' : 'Working'), queued: d.status === 'queued', about: aboutWords(d.target), place: placeOf((all) => this.agentAt(d.id, all)) })),
      finished: this.shownFinished.map((id) => this.delegations.get(id)!).map((d) => ({
        id: d.id, agent: d.agent, about: aboutWords(d.target), instruction: d.instruction, status: d.status as FinishedDelegation['status'], activity: d.activity ?? '', message: d.outcome?.message ?? '', suggestionIDs: d.outcome?.suggestion_ids ?? [],
      })),
      suggestions: shown.map((s) => {
        const outdated = s.status === 'outdated' || (!!local && touchesInside(local, s.from, s.to));
        return { id: s.id, author: s.author, createdAt: s.created_at, outdated, label: suggestionLabel(s, outdated) };
      }),
      active: this.active,
      activeAt: this.active && this.suggestions.has(this.active) ? (local ? local.mapPos(this.suggestions.get(this.active)!.from, 1) : this.suggestions.get(this.active)!.from) : -1,
      busy: this.busy,
      error: this.decisionError,
      comments: [...this.comments.values()].sort((a, b) => (a.from ?? Infinity) - (b.from ?? Infinity) || a.created_at.localeCompare(b.created_at))
        .map(shownThread),
      comment: this.openThread,
      commentAt: this.threadAt(),
      commentQuote: this.commentDraft?.quote ?? '',
      commentEntered: this.threadEntered,
      commentGone: this.goneThread?.id === this.openThread ? this.goneThread : null,
    };
  }

  // notifyPeople tells the page's people, agents and suggestions views when what they show changed.
  private notifyPeople() {
    const next = this.computePeople();
    if (samePeople(next, this.people)) return;
    this.people = next;
    for (const listener of this.peopleListeners) listener();
  }

  private notify() {
    const next = this.computeStatus();
    const previous = this.status;
    this.refreshMarks();
    this.notifyPeople();
    if ((Object.keys(next) as (keyof LiveStatus)[]).every((key) => next[key] === previous[key])) return;
    this.status = next;
    for (const listener of this.listeners) listener();
  }

  // refreshMarks has the editor draw the waiting-text marks again when they changed without an editor update, such as
  // when the connection drops. It runs after the current editor update, which cannot be dispatched into.
  private refreshMarks() {
    const binding = this.binding;
    const changed = () => this.marksKey() !== this.marksShown;
    if (!binding || !changed()) return;
    queueMicrotask(() => {
      if (this.binding === binding && !this.closed && changed()) binding.view.dispatch({ effects: refreshMarks.of(null) });
    });
  }
}

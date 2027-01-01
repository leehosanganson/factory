// The live page transport: open a page (GET P), its Server-Sent Events stream (GET P/events), and the steps and
// presence POSTs, as docs/roadmap/live-editing-contract.md describes. It only moves data; live/session.ts decides
// what to send and when.

import type { CommentReplyRequest, CommentRequest, Delegation, DelegationRequest, ErrorCode, LiveEvent, LiveEventType, PageComment, PresenceRequest, Snapshot, Step, StepsRequest, StepsResponse, SuggestionBatchRequest, SuggestionDecisionRequest, SuggestionDecisionResponse } from './contract';

const base = '/ui/api/v1/folder/notebooks';

// livePath is P for one page, under the dashboard's /ui/api proxy.
export function livePath(notebook: string, file: string): string {
  return `${base}/${encodeURIComponent(notebook)}/pages/${encodeURIComponent(file)}/live`;
}

// delegationsPath is the notebook's delegations route, beside the live path P of one of its pages.
export function delegationsPath(path: string): string {
  return path.replace(/\/pages\/[^/]+\/live$/, '/delegations');
}

// LiveError is a refused or failed live call. code is the contract's error code, the job API's execution_not_ready when
// agents cannot run yet, or 'network' when no answer came. body keeps the whole error answer, which for stale_rev
// carries the missed steps.
export class LiveError extends Error {
  readonly status: number;
  readonly code: ErrorCode | 'execution_not_ready' | 'network' | '';
  readonly body: { epoch?: string; rev?: number; steps?: Step[] };
  readonly retryAfter: number | null;
  constructor(status: number, code: LiveError['code'], message: string, body: LiveError['body'] = {}, retryAfter: number | null = null) {
    super(message);
    this.status = status;
    this.code = code;
    this.body = body;
    this.retryAfter = retryAfter;
  }
}

const isRecord = (value: unknown): value is Record<string, unknown> => typeof value === 'object' && value !== null && !Array.isArray(value);

// isSnapshot checks the fields the client relies on, so an answer that is not a live snapshot (an older server, or a
// route that answers every path with the page) is never taken for one.
function isSnapshot(value: unknown): value is Snapshot {
  if (!isRecord(value) || !isRecord(value.you) || !isRecord(value.limits)) return false;
  return typeof value.epoch === 'string' && value.epoch !== '' && Number.isInteger(value.rev) && Number.isInteger(value.seq)
    && typeof value.text === 'string' && typeof value.hash === 'string' && Number.isInteger(value.saved_rev)
    && typeof value.you.client_id === 'string' && value.you.client_id !== '' && typeof value.you.can_edit === 'boolean';
}

async function failure(response: Response): Promise<LiveError> {
  const value: unknown = await response.json().catch(() => ({}));
  const error = isRecord(value) && isRecord(value.error) ? value.error : {};
  const code = typeof error.code === 'string' ? error.code as ErrorCode : '';
  const message = typeof error.message === 'string' && error.message ? error.message : "Factory couldn't finish this. Try again.";
  const seconds = Number(response.headers.get('Retry-After'));
  return new LiveError(response.status, code, message, isRecord(value) ? value as LiveError['body'] : {}, Number.isFinite(seconds) && seconds > 0 ? seconds : null);
}

async function send(url: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(url, { credentials: 'same-origin', cache: 'no-store', ...init });
  } catch {
    throw new LiveError(0, 'network', 'Factory could not reach the server.');
  }
}

// openLive opens the page live. It answers null when the answer is not a live snapshot, as from a server without live
// editing, and throws a LiveError for every refusal.
export async function openLive(path: string): Promise<Snapshot | null> {
  const response = await send(path, { method: 'GET' });
  if (!response.ok) throw await failure(response);
  const value: unknown = await response.json().catch(() => null);
  return isSnapshot(value) ? value : null;
}

// fileOf is the file name a note has now, by its asset ID, which stays when the note is renamed. It answers '' when the
// note is not in this notebook any more or the person may not see it, and throws a LiveError when that is not known.
export async function fileOf(assetID: string, notebook: string): Promise<string> {
  const response = await send(`/ui/api/v1/assets/${encodeURIComponent(assetID)}`, { method: 'GET' });
  if (response.status === 404) return '';
  if (!response.ok) throw await failure(response);
  const value: unknown = await response.json().catch(() => null);
  if (!isRecord(value)) throw new LiveError(response.status, '', "Factory couldn't finish this. Try again.");
  return value.kind === 'page' && value.project === notebook && typeof value.file === 'string' ? value.file : '';
}

function post(path: string, csrf: string, body: unknown, key?: string, keepalive = false): Promise<Response> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf };
  if (key) headers['Idempotency-Key'] = key;
  return send(path, { method: 'POST', headers, body: JSON.stringify(body), keepalive });
}

// postSteps sends one change. Its Idempotency-Key is its step_id, so a retry of the same body returns the first answer.
export async function postSteps(path: string, csrf: string, request: StepsRequest): Promise<StepsResponse> {
  const response = await post(`${path}/steps`, csrf, request, request.step_id);
  if (!response.ok) throw await failure(response);
  return await response.json() as StepsResponse;
}

// postSave writes the page's text to its file now. A retry with the same key and body returns the first answer.
export async function postSave(path: string, csrf: string, epoch: string, key: string): Promise<void> {
  const response = await post(`${path}/save`, csrf, { epoch }, key);
  if (!response.ok) throw await failure(response);
}

// postPresence sends this tab's cursor. The server answers 204 and never acknowledges it further. A request marked last
// still arrives when the tab closes right after it.
export async function postPresence(path: string, csrf: string, request: PresenceRequest, last = false): Promise<void> {
  const response = await post(`${path}/presence`, csrf, request, undefined, last);
  if (!response.ok) throw await failure(response);
}

// postDecision keeps or drops suggestions at url (P/suggestions/{id}/keep, .../drop, P/suggestions/keep-all or
// .../drop-all). A retry with the same key and body returns the first answer.
export async function postDecision(url: string, csrf: string, request: SuggestionDecisionRequest | SuggestionBatchRequest, key: string): Promise<SuggestionDecisionResponse> {
  const response = await post(url, csrf, request, key);
  if (!response.ok) throw await failure(response);
  return await response.json() as SuggestionDecisionResponse;
}

// postDelegation hands work to an agent. A retry with the same key and body returns the first answer.
export async function postDelegation(path: string, csrf: string, request: DelegationRequest, key: string): Promise<Delegation> {
  const response = await post(path, csrf, request, key);
  if (!response.ok) throw await failure(response);
  return await response.json() as Delegation;
}

// cancelDelegation cancels a queued or working delegation; one that already finished is refused with delegation_finished.
export async function cancelDelegation(path: string, csrf: string, id: string): Promise<Delegation> {
  const response = await post(`${path}/${encodeURIComponent(id)}/cancel`, csrf, {});
  if (!response.ok) throw await failure(response);
  return await response.json() as Delegation;
}

// getDelegation reads a delegation's current state.
export async function getDelegation(path: string, id: string): Promise<Delegation> {
  const response = await send(`${path}/${encodeURIComponent(id)}`, { method: 'GET' });
  if (!response.ok) throw await failure(response);
  return await response.json() as Delegation;
}

// postComment starts a comment on the text at request's positions. A retry with the same key returns the first answer.
export async function postComment(path: string, csrf: string, request: CommentRequest, key: string): Promise<PageComment> {
  const response = await post(`${path}/comments`, csrf, request, key);
  if (!response.ok) throw await failure(response);
  return await response.json() as PageComment;
}

// postCommentAction replies to, resolves or reopens one comment.
export async function postCommentAction(path: string, csrf: string, id: string, action: 'replies' | 'resolve' | 'reopen', request: CommentReplyRequest | Record<string, never>, key: string): Promise<PageComment> {
  const response = await post(`${path}/comments/${encodeURIComponent(id)}/${action}`, csrf, request, key);
  if (!response.ok) throw await failure(response);
  return await response.json() as PageComment;
}

// deleteCommentMessage deletes one of the person's own messages. The first message takes the whole comment with it.
export async function deleteCommentMessage(path: string, csrf: string, id: string, message: string): Promise<void> {
  const response = await send(`${path}/comments/${encodeURIComponent(id)}/messages/${encodeURIComponent(message)}`, { method: 'DELETE', headers: { 'X-CSRF-Token': csrf } });
  if (!response.ok) throw await failure(response);
}

const durable = new Set<LiveEventType>(['steps', 'suggestion.create', 'suggestion.update', 'suggestion.resolve', 'saved', 'delegation.status', 'delegation.done', 'comment', 'comment_removed']);
const eventTypes: LiveEventType[] = ['steps', 'presence', 'participant.join', 'participant.leave', 'suggestion.create', 'suggestion.update',
  'suggestion.resolve', 'saved', 'delegation.status', 'delegation.done', 'comment', 'comment_removed', 'resync', 'error', 'ping'];

export type StreamHandlers = {
  onOpen: () => void;
  onEvent: (event: LiveEvent) => void;
  // onLost runs when the connection drops. closed is true when the browser gave up and will not reconnect by itself.
  onLost: (closed: boolean) => void;
};

export type LiveStream = { close: () => void };

// openStream opens the page's event stream from a snapshot's epoch and seq. EventSource sends the session cookie and,
// when it reconnects by itself, Last-Event-ID, which the server prefers over from_seq.
export function openStream(path: string, query: { client_id: string; epoch: string; from_seq: number }, handlers: StreamHandlers): LiveStream {
  const params = new URLSearchParams({ client_id: query.client_id, epoch: query.epoch, from_seq: String(query.from_seq) });
  const source = new EventSource(`${path}/events?${params}`);
  let closed = false;
  source.addEventListener('open', () => {
    if (!closed) handlers.onOpen();
  });
  for (const type of eventTypes) {
    source.addEventListener(type, (event) => {
      if (closed) return;
      // The browser's own connection error is also called "error"; only a server event carries data.
      if (!(event instanceof MessageEvent)) {
        handlers.onLost(source.readyState === EventSource.CLOSED);
        return;
      }
      let data: unknown;
      try {
        data = JSON.parse(event.data as string);
      } catch {
        return;
      }
      if (!isRecord(data)) return;
      handlers.onEvent({ event: type, ...(durable.has(type) ? { id: event.lastEventId } : {}), data } as unknown as LiveEvent);
    });
  }
  return {
    close() {
      closed = true;
      source.close();
    },
  };
}

// retryDelay is the back-off before attempt n (from 0): about 0.5, 1, 2, 4 seconds and so on, up to 30 seconds.
export function retryDelay(attempt: number): number {
  const delay = Math.min(30_000, 500 * 2 ** Math.min(attempt, 6));
  return delay / 2 + Math.random() * (delay / 2);
}

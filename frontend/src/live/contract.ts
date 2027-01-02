// Wire types of the live page editing and delegation contract (docs/reference/live-editing.md and docs/reference/live-editing-api.md).
// This is a target contract: no route serves these yet. `make frontend-check` type-checks every
// fixture in docs/roadmap/live-editing-fixtures against these types, and the Go types in
// internal/livepage decode the same fixtures, so both sides fail CI when they drift.

/** Positions and lengths are UTF-16 code units, as in JavaScript strings and CodeMirror. */
export type Offset = number;

/**
 * Exactly `ChangeSet.toJSON()` from @codemirror/state: a number keeps that many units, `[n]`
 * deletes n units, and `[n, ...lines]` deletes n units and inserts the lines joined with "\n".
 */
export type ChangeSetJSON = (number | [number, ...string[]])[];

export type UserKind = 'person' | 'agent' | 'disk';

export interface User {
  id: string;
  name: string;
  kind: UserKind;
}

/** A selection at a revision. */
export interface Cursor {
  anchor: Offset;
  head: Offset;
  rev: number;
}

/** One client (one tab) on the page. */
export interface Participant {
  client_id: string;
  user: User;
  color: string;
  can_edit: boolean;
  cursor: Cursor | null;
}

export interface You {
  client_id: string;
  user: User;
  can_edit: boolean;
}

export interface Limits {
  max_step_bytes: number;
  max_page_bytes: number;
  steps_per_second: number;
  presence_interval_ms: number;
  stream_lifetime_seconds: number;
}

/** GET P */
export interface Snapshot {
  asset_id?: string;
  /** Says which note this is: the same note has the same one under every name, and no other note ever has it. */
  identity?: string;
  epoch: string;
  rev: number;
  seq: number;
  text: string;
  hash: string;
  saved_rev: number;
  participants: Participant[];
  suggestions: Suggestion[];
  delegations: Delegation[];
  comments: PageComment[];
  you: You;
  limits: Limits;
}

/** One accepted change; rev is the revision after it. */
export interface Step {
  rev: number;
  client_id: string;
  step_id: string;
  author: User;
  changes: ChangeSetJSON;
  suggestion_id?: string;
  at: string;
}

/** POST P/steps, sent with Idempotency-Key equal to step_id. */
export interface StepsRequest {
  epoch: string;
  base_rev: number;
  client_id: string;
  step_id: string;
  changes: ChangeSetJSON;
}

export interface StepsResponse {
  rev: number;
  seq: number;
}

/** POST P/presence; answered with 204 and never acknowledged. */
export interface PresenceRequest {
  epoch: string;
  client_id: string;
  cursor: Cursor | null;
}

export type SuggestionStatus = 'open' | 'outdated' | 'kept' | 'dropped';

/** An agent's tracked change: replace from..to with insert. */
export interface Suggestion {
  id: string;
  author: User;
  delegation_id?: string;
  from: Offset;
  to: Offset;
  insert: string;
  deleted: string;
  status: SuggestionStatus;
  created_rev: number;
  created_at: string;
  decided_by?: User;
  decided_at?: string;
}

/** POST P/suggestions/{id}/keep and .../drop */
export interface SuggestionDecisionRequest {
  epoch: string;
}

/** POST P/suggestions/keep-all and .../drop-all */
export interface SuggestionBatchRequest {
  epoch: string;
  ids: string[];
}

export interface SuggestionDecisionResponse {
  rev: number;
  seq: number;
  suggestions: Suggestion[];
}

/** A comment thread on a passage. from and to are at the rev of the snapshot or event that carried them; a detached comment has none. */
export interface PageComment {
  id: string;
  from?: Offset;
  to?: Offset;
  quote: string;
  detached: boolean;
  resolved: boolean;
  resolved_by_name?: string;
  created_at: string;
  messages: CommentMessage[];
}

export interface CommentMessage {
  id: string;
  author: string;
  author_name: string;
  body: string;
  created_at: string;
  edited_at?: string;
  mine: boolean;
}

/** POST P/comments */
export interface CommentRequest {
  epoch: string;
  rev: number;
  from: Offset;
  to: Offset;
  body: string;
}

/** POST P/comments/{id}/replies */
export interface CommentReplyRequest {
  body: string;
}

/** POST P/save */
export interface SaveRequest {
  epoch: string;
}

export interface SaveResponse {
  rev: number;
  hash: string;
  committed: boolean;
  commit?: string;
}

export type Target =
  | { kind: 'selection'; from: Offset; to: Offset; rev: number; quote: string }
  | { kind: 'section'; heading_path: string[] }
  | { kind: 'card'; card_id: string };

export type DelegationResult = 'suggestions' | 'pr';

export type DelegationStatus = 'queued' | 'working' | 'done' | 'failed' | 'cancelled';

/** POST /v1/folder/notebooks/{nb}/delegations */
export interface DelegationRequest {
  page?: string;
  target: Target;
  agent: string;
  instruction: string;
  result: DelegationResult;
  parent_id?: string;
}

export interface Outcome {
  suggestion_ids?: string[];
  pull_request_url?: string;
  message?: string;
}

export interface Delegation {
  id: string;
  notebook: string;
  page?: string;
  target: Target;
  agent: User;
  instruction: string;
  result: DelegationResult;
  status: DelegationStatus;
  activity?: string;
  parent_id?: string;
  requested_by: User;
  created_at: string;
  updated_at: string;
  outcome?: Outcome;
}

export type ErrorCode =
  | 'invalid_request'
  | 'invalid_changes'
  | 'unauthorized'
  | 'read_only'
  | 'not_found'
  | 'stale_rev'
  | 'epoch_changed'
  | 'resync_required'
  | 'idempotency_conflict'
  | 'suggestion_outdated'
  | 'suggestion_resolved'
  | 'target_changed'
  | 'delegation_finished'
  | 'page_live'
  | 'step_too_large'
  | 'page_too_large'
  | 'rate_limited'
  | 'not_supported'
  | 'stream_capacity'
  | 'notebook_unavailable'
  | 'notebook_timeout'
  | 'forbidden'
  | 'comment_limit';

export interface ErrorBody {
  code: ErrorCode;
  message: string;
}

export type ErrorResponse =
  | { error: ErrorBody & { code: 'stale_rev' }; epoch: string; rev: number; steps: Step[] }
  | { error: ErrorBody & { code: 'epoch_changed' | 'resync_required' }; epoch: string; rev: number }
  | { error: ErrorBody & { code: Exclude<ErrorCode, 'stale_rev' | 'epoch_changed' | 'resync_required'> } };

export interface StepsEvent {
  epoch: string;
  seq: number;
  steps: Step[];
}

export interface PresenceEvent {
  client_id: string;
  cursor: Cursor | null;
}

export interface ParticipantJoinEvent {
  participant: Participant;
}

export interface ParticipantLeaveEvent {
  client_id: string;
}

export interface SuggestionEvent {
  seq: number;
  rev: number;
  suggestion: Suggestion;
}

export interface CommentEvent {
  rev: number;
  comment: PageComment;
}

export interface CommentRemovedEvent {
  id: string;
}

export interface SavedEvent {
  seq: number;
  rev: number;
  hash: string;
  committed: boolean;
  commit?: string;
  at: string;
}

export interface DelegationEvent {
  seq: number;
  delegation: Delegation;
}

export interface ResyncEvent {
  reason: 'epoch_changed' | 'log_trimmed' | 'too_slow' | 'moved';
  epoch: string;
}

export interface ErrorEvent {
  code: ErrorCode;
  message: string;
}

export interface PingEvent {
  at: string;
}

/** Durable events carry an SSE id of `{epoch}:{seq}`; the others carry none. */
type Durable<E extends string, D> = { event: E; id: string; data: D };
type Passing<E extends string, D> = { event: E; id?: never; data: D };

/** One SSE frame: `event:` type, optional `id:`, and the JSON `data:`. */
export type LiveEvent =
  | Durable<'steps', StepsEvent>
  | Passing<'presence', PresenceEvent>
  | Passing<'participant.join', ParticipantJoinEvent>
  | Passing<'participant.leave', ParticipantLeaveEvent>
  | Durable<'suggestion.create' | 'suggestion.update' | 'suggestion.resolve', SuggestionEvent>
  | Durable<'comment', CommentEvent>
  | Durable<'comment_removed', CommentRemovedEvent>
  | Durable<'saved', SavedEvent>
  | Durable<'delegation.status' | 'delegation.done', DelegationEvent>
  | Passing<'resync', ResyncEvent>
  | Passing<'error', ErrorEvent>
  | Passing<'ping', PingEvent>;

export type LiveEventType = LiveEvent['event'];

/** The state of one local change on its way to the server; see "Client write pipeline". */
export type WriteState = 'pending' | 'sent' | 'confirmed' | 'failed' | 'queued';

import { api } from './api';
import type { Thread } from './thread-card';
import { clearQuickTickets } from './quick-tickets';
import { setTicketAttempt } from './ticket-attempt';
import type { PlannedTask } from './task-plan';
import type { ThreadRequest } from './thread-board';
import type { Criterion } from './ticket-criteria';

// Unsent text stays in this tab's sessionStorage so a reload does not lose it. Only the
// project alias, the task text, success criteria, unsent answers and stop instructions, notes on lines, the chosen assignee and goal, and the
// request key that lets a retry reuse one admission are stored; no secret field is ever written here. Storage can be
// missing (private mode, blocked site data, full quota), so every access is guarded and a
// failure is silent.
export type StoredDraft = { key: string; requestKey: string; request: ThreadRequest; goalID?: string };

const draftsKey = 'factory.drafts.v1';
// ownerKey names the person whose unsent text this tab keeps.
const ownerKey = 'factory.unsent.owner.v1';
const trayKey = 'factory.drafts.open';
const foldedKey = 'factory.board.folded';
const composeKey = 'factory.compose.v1';
const composeForKey = 'factory.compose.for.v1';
const pairPrefix = 'factory.last-pair:';

export function saveLastPair(project: string, agent?: string, checker?: string) {
  write(pairPrefix + project, agent && checker ? JSON.stringify({ agent, checker }) : '');
}

export function lastPair(project: string) {
  try {
    const pair = JSON.parse(read(pairPrefix + project) || 'null');
    if (typeof pair?.agent === 'string' && typeof pair.checker === 'string') return { agent: String(pair.agent), checker: String(pair.checker) };
  } catch { /* Ignore unreadable tab data. */ }
}
const followupPrefix = 'factory.followup.v1:';
const answerPrefix = 'factory.answer.v1:';
const notesPrefix = 'factory.notes.v1:';

type Store = 'sessionStorage' | 'localStorage';
function read(key: string, store: Store = 'sessionStorage'): string | null {
  try { return window[store].getItem(key); } catch { return null; }
}

function write(key: string, value: string, store: Store = 'sessionStorage') {
  try {
    if (value) window[store].setItem(key, value);
    else window[store].removeItem(key);
  } catch { /* The text then lasts only as long as this page. */ }
}

const assetFoldKey = 'factory.ticket.folded.';
export const assetFolded = (group: 'changed' | 'mentioned') => read(assetFoldKey + group, 'localStorage') === '1';
export const saveAssetFold = (group: 'changed' | 'mentioned', folded: boolean) => write(assetFoldKey + group, folded ? '1' : '', 'localStorage');

const orderKey = 'factory.discussion.order';
export const backlogOpen = () => read('factory-backlog', 'localStorage') === '1';
export const saveBacklogOpen = (open: boolean) => write('factory-backlog', open ? '1' : '', 'localStorage');
export const oldestFirst = () => read(orderKey, 'localStorage') === 'oldest';
export const saveOrder = (oldest: boolean) => write(orderKey, oldest ? 'oldest' : '', 'localStorage');

const settingsPrefix = 'factory.settings.draft:';

// Only non-secret form values belong here. Read a draft once, not on every background refresh.
export function settingsDraft<T extends object>(id: string, fallback: T): T {
  try {
    const saved = JSON.parse(read(settingsPrefix + id) || 'null');
    if (saved && Object.keys(fallback).every(key => typeof saved[key] === typeof fallback[key as keyof T])) return saved;
  } catch { /* Ignore damaged storage. */ }
  return fallback;
}

export function saveSettingsDraft(id: string, value?: object) {
  write(settingsPrefix + id, value ? JSON.stringify(value) : '');
}

function validDetails(value: unknown): value is TicketDetails {
  if (!value || typeof value !== 'object') return false;
  const { due_date, priority, labels } = value as TicketDetails;
  return (!due_date || typeof due_date === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(due_date))
    && (!priority || ['urgent', 'high', 'medium', 'low'].includes(priority))
    && (!labels || Array.isArray(labels) && labels.every(label => typeof label === 'string'));
}

function validPlan(value: unknown): value is PlannedTask[] {
  return Array.isArray(value) && value.length <= 30 && value.every(t => t && typeof t.id === 'string' && typeof t.text === 'string' && typeof t.who === 'string'
    && Array.isArray(t.waits) && t.waits.every((id: unknown) => typeof id === 'string'));
}

function isDraft(value: unknown): value is StoredDraft {
  if (!value || typeof value !== 'object') return false;
  const row = value as Partial<StoredDraft>;
  return typeof row.key === 'string' && typeof row.requestKey === 'string' && !!row.request && typeof row.request.repository === 'string' && typeof row.request.task === 'string'
    && (row.request.plan === undefined || validPlan(row.request.plan))
    && (row.request.checker === undefined || typeof row.request.checker === 'string' && !!row.request.agent)
    && (row.request.criteria === undefined || Array.isArray(row.request.criteria) && row.request.criteria.every(line => typeof line === 'string'))
    && (row.request.details === undefined || validDetails(row.request.details))
    && (row.goalID === undefined || typeof row.goalID === 'string');
}

export function loadTrayOpen() {
  return read(trayKey) === '1';
}

export function saveTrayOpen(open: boolean) {
  write(trayKey, open ? '1' : '');
}

// The board's Done and Stopped rows remember, for this tab, which of them the person folded away.
export function loadFolded(): string[] {
  try {
    const value: unknown = JSON.parse(read(foldedKey) ?? '[]');
    return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : [];
  } catch { return []; }
}

export function saveFolded(groups: string[]) {
  write(foldedKey, groups.length ? JSON.stringify(groups) : '');
}

export function loadDrafts(): StoredDraft[] {
  const raw = read(draftsKey);
  if (!raw) return [];
  try {
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed.filter(isDraft) : [];
  } catch { return []; }
}

export function saveDrafts(drafts: StoredDraft[]) {
  write(draftsKey, drafts.length ? JSON.stringify(drafts.map(({ key, requestKey, request, goalID }) => ({ key, requestKey, request, goalID }))) : '');
}

export function loadCompose(): string {
  return read(composeKey) ?? '';
}

export function saveCompose(task: string) {
  write(composeKey, task);
}

// The picker value is person:<id>, agent:<name>, or an explicit empty string for No one.
export function loadComposeFor(): { project: string; goal: string; plan?: PlannedTask[]; details?: TicketDetails; criteria?: string; checker?: string; assignee?: string; assigneeName?: string } {
  try {
    const { project, goal, details, criteria, assignee, assigneeName, checker, plan } = JSON.parse(read(composeForKey) ?? '{}') as Record<string, unknown>;
    if (typeof project === 'string' && typeof goal === 'string' && (goal || criteria || validPlan(plan) && plan.length || loadCompose().trim())) {
      return { project, goal, plan: validPlan(plan) ? plan : undefined, checker: typeof checker === 'string' ? checker : undefined, assignee: typeof assignee === 'string' ? assignee : undefined, assigneeName: typeof assigneeName === 'string' ? assigneeName : undefined, criteria: typeof criteria === 'string' ? criteria : undefined, details: validDetails(details) ? details : undefined };
    }
  } catch { /* An unreadable choice is made again. */ }
  // Only a valid older record can borrow a choice from a previous send attempt.
  return { project: '', goal: '', assignee: '' };
}

export function saveComposeFor(project: string, goal: string, details?: TicketDetails, criteria?: string, assignee?: string, assigneeName?: string, checker?: string, plan?: PlannedTask[]) {
  if (assignee !== undefined || project || goal || criteria || (details && Object.keys(details).length)) {
    try {
      window.sessionStorage.setItem(composeForKey, JSON.stringify({ project, goal, details, criteria, assignee, assigneeName, checker, plan }));
      return;
    } catch { /* A full tab must not leave an older assignee with the new text. */ }
  }
  write(composeForKey, '');
}

// The follow-up text is also kept in memory for this page, so it survives a remount even when storage is blocked.
export type DraftLink = { at: number; title: string; asset_id: string };
const unsentFollowups = new Map<string, string>();
const linkedPrefix = 'factory.followup.v2:';

export function loadFollowup(threadID: string): { text: string; links: DraftLink[] } {
  const raw = unsentFollowups.get(threadID) ?? read(linkedPrefix + threadID);
  if (raw) {
    try {
      const { text, links } = JSON.parse(raw);
      if (typeof text === 'string' && Array.isArray(links)) return { text, links: links.filter(link =>
        Number.isInteger(link?.at) && typeof link.title === 'string' && /^A-[1-9]\d*$/.test(link.asset_id) && text.startsWith('@' + link.title, link.at)) };
    } catch { /* Ignore damaged storage. */ }
  }
  return { text: read(followupPrefix + threadID) || loadAnswer(threadID), links: [] };
}

export function saveFollowup(threadID: string, text: string, links: DraftLink[]) {
  const raw = text ? JSON.stringify({ text, links }) : '';
  if (raw) unsentFollowups.set(threadID, raw);
  else unsentFollowups.delete(threadID);
  write(linkedPrefix + threadID, raw);
  write(followupPrefix + threadID, '');
}

// An unsent answer to an agent's question is kept per request the same way, so closing the review keeps it.
const unsentAnswers = new Map<string, string>();

export function loadAnswer(threadID: string): string {
  return read(answerPrefix + threadID) ?? unsentAnswers.get(threadID) ?? '';
}

export function saveAnswer(threadID: string, text: string) {
  if (text) unsentAnswers.set(threadID, text);
  else unsentAnswers.delete(threadID);
  write(answerPrefix + threadID, text);
}

// The words of one success criterion not saved yet, and the line they change when it is an edit.
export type CriterionDraft = { original?: Criterion; text: string };
const criterionPrefix = 'factory.criterion.v1:';
const unsentCriteria = new Map<string, string>();

export function loadCriterionDraft(threadID: string): CriterionDraft | undefined {
  try {
    const { text, original } = JSON.parse(unsentCriteria.get(threadID) ?? read(criterionPrefix + threadID) ?? '{}');
    if (typeof text === 'string' && (!original || typeof original.id === 'string' && typeof original.revision === 'number')) return { text, original };
  } catch { /* Ignore damaged storage. */ }
}

export function saveCriterionDraft(threadID: string, draft?: CriterionDraft) {
  const raw = draft?.text.trim() && draft.text !== draft.original?.text ? JSON.stringify(draft) : '';
  if (raw) unsentCriteria.set(threadID, raw);
  else unsentCriteria.delete(threadID);
  write(criterionPrefix + threadID, raw);
}

const stopPrefix = 'factory.stop.v1:';
const unsentInstructions = new Map<string, string>();

export function loadInstructions(jobID: string) {
  return unsentInstructions.get(jobID) ?? read(stopPrefix + jobID) ?? '';
}

export function saveInstructions(jobID: string, text: string) {
  if (text) unsentInstructions.set(jobID, text);
  else unsentInstructions.delete(jobID);
  write(stopPrefix + jobID, text);
}

// LineNote is a note on one line of a run's change, not sent yet. side says which file numbered the line: the new one,
// or the old one for a removed line. text is the line itself, so the note still reads after a newer run.
export type LineNote = { jobID: string; path: string; side: 'new' | 'old'; line: number; text: string; note: string };

// The array for a ticket is replaced, never changed, so a screen can tell that its notes changed.
const unsentNotes = new Map<string, LineNote[]>();

function isLineNote(value: unknown): value is LineNote {
  if (!value || typeof value !== 'object') return false;
  const row = value as Partial<LineNote>;
  return typeof row.jobID === 'string' && typeof row.path === 'string' && (row.side === 'new' || row.side === 'old')
    && typeof row.line === 'number' && typeof row.text === 'string' && typeof row.note === 'string' && !!row.note.trim();
}

export function loadLineNotes(threadID: string): LineNote[] {
  const known = unsentNotes.get(threadID);
  if (known) return known;
  let notes: LineNote[] = [];
  try {
    const parsed: unknown = JSON.parse(read(notesPrefix + threadID) ?? '[]');
    if (Array.isArray(parsed)) notes = parsed.filter(isLineNote);
  } catch { /* Unreadable notes are dropped. */ }
  unsentNotes.set(threadID, notes);
  return notes;
}

export function saveLineNotes(threadID: string, notes: LineNote[]) {
  unsentNotes.set(threadID, notes);
  write(notesPrefix + threadID, notes.length ? JSON.stringify(notes) : '');
}

// claimUnsentText runs before anything is shown to the person who is signed in. Another tab may have signed in someone
// else, so text that belongs to another person is dropped. Text without an owner is from before owners were kept: it stays
// with the first person seen, but a ticket that was being sent does not.
export function claimUnsentText(session: { authenticated: boolean; principal_id?: string }) {
  if (!session.authenticated) return;
  // Without a personal ID we cannot tell who returns, even when the last session had no ID either.
  const person = session.principal_id || '(shared token)';
  const owner = read(ownerKey);
  if (!session.principal_id || (owner && owner !== person)) clearUnsentText();
  else if (!owner) setTicketAttempt(null);
  write(ownerKey, person);
}

// Signing out must not leave one person's unsent text for the next person in this browser. The owner stays named, so text
// written after this is not taken for older text without one.
export function clearUnsentText() {
  unsentFollowups.clear();
  unsentAnswers.clear();
  unsentInstructions.clear();
  unsentCriteria.clear();
  unsentNotes.clear();
  clearQuickTickets();
  setTicketAttempt(null);
  try {
    for (const key of Object.keys(window.sessionStorage)) {
      if (key.startsWith('factory-notebook-draft:') || key.startsWith(settingsPrefix) || key.startsWith(criterionPrefix) || key === draftsKey || key === trayKey || key === composeKey || key === composeForKey || key.startsWith(pairPrefix) || key.startsWith(linkedPrefix) || key.startsWith(followupPrefix) || key.startsWith(answerPrefix) || key.startsWith(stopPrefix) || key.startsWith(notesPrefix)) window.sessionStorage.removeItem(key);
    }
  } catch { /* Nothing readable was stored. */ }
}

export type TicketDetails = Pick<Thread, 'priority' | 'due_date' | 'labels'>;

// Creation does not accept dates, priority or labels. Like a goal, these are separate writes:
// failure must not turn a successful creation into a second ticket on retry.
export async function attachTicketDetails(thread: Thread, details: TicketDetails | undefined, csrf?: string, signal?: AbortSignal) {
  if (!details) return true;
  const save = async (path: string, fields: TicketDetails) => {
    await api('/v1/threads/' + encodeURIComponent(thread.id) + '/' + path, {
      method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(fields), signal,
    }, csrf);
    Object.assign(thread, fields);
  };
  const { due_date, priority, labels } = details;
  const results = await Promise.allSettled([
    due_date && save('due-date', { due_date }),
    priority && save('priority', { priority }),
    labels?.length && save('labels', { labels }),
  ]);
  return results.every(result => result.status === 'fulfilled');
}

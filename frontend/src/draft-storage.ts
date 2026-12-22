import { clearQuickTickets } from './quick-tickets';
import type { ThreadRequest } from './thread-board';

// Unsent text stays in this tab's sessionStorage so a reload does not lose it. Only the
// project alias, the task text, an unsent answer, the chosen agent and goal, and the request key that lets a
// retry reuse one admission are stored; no secret field is ever written here. Storage can be
// missing (private mode, blocked site data, full quota), so every access is guarded and a
// failure is silent.
export type StoredDraft = { key: string; requestKey: string; request: ThreadRequest; goalID?: string };

const draftsKey = 'factory.drafts.v1';
const trayKey = 'factory.drafts.open';
const foldedKey = 'factory.board.folded';
const composeKey = 'factory.compose.v1';
const followupPrefix = 'factory.followup.v1:';
const answerPrefix = 'factory.answer.v1:';

function read(key: string): string | null {
  try { return window.sessionStorage.getItem(key); } catch { return null; }
}

function write(key: string, value: string) {
  try {
    if (value) window.sessionStorage.setItem(key, value);
    else window.sessionStorage.removeItem(key);
  } catch { /* The text then lasts only as long as this page. */ }
}

function isDraft(value: unknown): value is StoredDraft {
  if (!value || typeof value !== 'object') return false;
  const row = value as Partial<StoredDraft>;
  return typeof row.key === 'string' && typeof row.requestKey === 'string' && !!row.request && typeof row.request.repository === 'string' && typeof row.request.task === 'string'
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

// The follow-up text is also kept in memory for this page, so it survives a remount even when storage is blocked.
const unsentFollowups = new Map<string, string>();

export function loadFollowup(threadID: string): string {
  return read(followupPrefix + threadID) ?? unsentFollowups.get(threadID) ?? '';
}

export function saveFollowup(threadID: string, task: string) {
  if (task) unsentFollowups.set(threadID, task);
  else unsentFollowups.delete(threadID);
  write(followupPrefix + threadID, task);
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

// Signing out must not leave one person's unsent text for the next person in this browser.
export function clearUnsentText() {
  unsentFollowups.clear();
  unsentAnswers.clear();
  clearQuickTickets();
  try {
    for (const key of Object.keys(window.sessionStorage)) {
      if (key === draftsKey || key === trayKey || key === composeKey || key.startsWith(followupPrefix) || key.startsWith(answerPrefix)) window.sessionStorage.removeItem(key);
    }
  } catch { /* Nothing readable was stored. */ }
}

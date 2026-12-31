// The notebook HTTP calls: every request the notebook screens send to the dashboard's notebook routes under
// /ui/api/v1/folder/notebooks and the request routes under /ui/api, with the shapes they answer and the downloads.

import { sameSession } from './actions';
import { leftNoteSaved } from './live/leaving';
import type { Receipt } from './note-picks';
import type { Maker } from './version-makers';

export type NotebookSummary = { name: string; title: string };
export type PageInfo = { file: string; asset_id?: string; title: string; type?: string; hash: string; size: number; updated_at: string; links?: string[] };
export type PageList = { pages: PageInfo[]; pictures?: { file: string; asset_id?: string; size: number; updated_at?: string }[]; truncated: boolean; skipped: { file: string; problem: string }[] };
export type PageRead = { page: PageInfo; content: string };
// makers is missing when no names were recorded, and who still says so.
export type Version = { id: string; time: string; who: string; makers?: Maker[]; description: string; added?: number; removed?: number };
export type VersionList = { versions: Version[]; truncated: boolean };
export type VersionRead = { version: Version; content: string };
export type JobStatus = { id: string; status: string };

// notebookChecksSkippedLimitation is the fixed limitation the Worker records on a notebook job. It is how the
// dashboard knows a job ran in a notebook, because a job snapshot names only its project.
export const notebookChecksSkippedLimitation = 'Factory did not run checks because this is a notebook.';

const base = '/ui/api/v1/folder/notebooks';

export type PageMatch = { file: string; asset_id?: string; title: string; type?: string; snippet: string };
export type PageResult = PageMatch & { notebook: string; notebook_title: string; updated_at?: string };
export type PageSearch = { results: PageResult[]; truncated: boolean };

// findPages reads a page search or the pages that link to a page. Both go stale fast, so unlike notebookCall it can be
// stopped and never retries.
export async function findPages<T>(path: string, signal: AbortSignal): Promise<T> {
  await leftNoteSaved();
  const response = await fetch(base + path, { signal, cache: 'no-store' });
  const data = await response.json();
  if (!response.ok) throw new NotebookError(data.error?.code, data.error?.message);
  return data;
}

const handFailure = "Factory couldn't send this to an agent. Try again.";
export const downloadFailure = "Factory couldn't prepare this download. Try again.";

export class NotebookError extends Error {
  code: string;
  // pages names the pages a refusal is about, such as the pages that clash or changed since a Keep.
  pages: string[];
  constructor(code: string, message: string, pages: string[] = [], readonly result?: Receipt) {
    super(message);
    this.code = code;
    this.pages = pages;
  }
}

export function messageOf(caught: unknown): string {
  return caught instanceof Error && caught.message ? caught.message : "Factory couldn't finish this. Try again.";
}

// notebookRetryDelays waits before each retry of a call the Worker refused as not connected yet: three tries in
// about six seconds. A refused call was never queued, so the same call can be sent again with its Idempotency-Key.
const notebookRetryDelays = [2000, 4000];

// pause waits, and stops waiting as soon as the signal is aborted, so a page that was left does not keep retrying.
function pause(ms: number, signal?: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    const aborted = () => new DOMException('The call was stopped.', 'AbortError');
    if (signal?.aborted) return reject(aborted());
    const onAbort = () => { window.clearTimeout(timer); reject(aborted()); };
    const timer = window.setTimeout(() => { signal?.removeEventListener('abort', onAbort); resolve(); }, ms);
    signal?.addEventListener('abort', onAbort, { once: true });
  });
}

// notebookCall sends one request to the notebook routes. Changes send the CSRF token. A refusal as not connected
// (503 notebook_unavailable) is retried a few times, but not once the person signed out; any other failure is thrown at once. A signal stops the call and its retries.
export async function notebookCall<T>(path: string, method = 'GET', csrf = '', body?: unknown, key?: string, signal?: AbortSignal): Promise<T> {
  const headers: Record<string, string> = {};
  if (key) headers['Idempotency-Key'] = key;
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const signedIn = sameSession();
  if (method === 'GET') await leftNoteSaved();
  for (let attempt = 0; ; attempt++) {
    const response = await fetch(`${base}${path}`, {
      method,
      headers,
      credentials: 'same-origin',
      cache: 'no-store',
      signal,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const value = await response.json().catch(() => ({}));
    if (response.ok) return value as T;
    if (response.status === 503 && value.error?.code === 'notebook_unavailable' && attempt < notebookRetryDelays.length) {
      await pause(notebookRetryDelays[attempt], signal);
      if (signedIn()) continue;
    }
    const affected = value.error?.code === 'notes_changed' ? value.notes : value.error?.pages;
    const pages = Array.isArray(affected) ? affected.filter((page: unknown): page is string => typeof page === 'string') : [];
    throw new NotebookError(value.error?.code ?? '', value.error?.message || "Factory couldn't finish this. Try again.", pages, value.result);
  }
}

// readBase64 reads part of a file as base64, the form a piece of a file is sent in.
function readBase64(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => { const url = String(reader.result); resolve(url.slice(url.indexOf(',') + 1)); };
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(blob);
  });
}

// A notebook upload fits the channel in 256 KiB pieces. Drop the unfinished file on failure.
export async function uploadFile(name: string, folder: 'sources' | 'pictures', csrf: string, file: File, onProgress: (percent: number) => void, signal?: AbortSignal) {
  const upload = Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, '0')).join('');
  const path = `/${encodeURIComponent(name)}/${folder}`;
  let offset = 0;
  let answer: { file: string; size: number };
  try {
    do {
      const end = Math.min(offset + 256 * 1024, file.size);
      const data = await readBase64(file.slice(offset, end));
      answer = await notebookCall(path, 'POST', csrf, { upload, file: file.name, offset, data, done: end === file.size }, undefined, signal);
      offset = end;
      onProgress(file.size ? Math.round((offset * 100) / file.size) : 100);
    } while (offset < file.size);
    return answer;
  } catch (caught) {
    void notebookCall(path, 'POST', csrf, { upload, abort: true }).catch(() => undefined);
    throw caught;
  }
}

// saveFile starts a browser download of text or a zip under the name the person sees. The link is removed and the
// object URL is released once the save has started.
export function saveFile(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = name;
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

// notebookZip fetches the zip of a notebook's pages. A refusal carries its message, as other notebook calls do.
export async function notebookZip(name: string): Promise<Blob> {
  const response = await fetch(`${base}/${encodeURIComponent(name)}/download`, { credentials: 'same-origin', cache: 'no-store' });
  if (!response.ok) {
    const value = await response.json().catch(() => ({}));
    throw new NotebookError(value.error?.code ?? '', value.error?.message || downloadFailure);
  }
  return response.blob();
}

// wordFileName reads the file name from a Word download's Content-Disposition: the UTF-8 name when it is there, then the
// plain name, then the page's own name.
function wordFileName(disposition: string | null, file: string): string {
  const encoded = /filename\*=UTF-8''([^;]+)/i.exec(disposition ?? '');
  const name = encoded ? decodePart(encoded[1]) : /filename="([^"]+)"/.exec(disposition ?? '')?.[1] ?? '';
  return name.endsWith('.docx') && !/[\\/]/.test(name) ? name : `${file.replace(/\.md$/, '')}.docx`;
}

// notebookWord fetches one saved page as a Word file, made by Factory from the page's Markdown. A refusal carries its
// message, as other notebook calls do.
export async function notebookWord(name: string, file: string): Promise<{ blob: Blob; fileName: string }> {
  const stem = file.replace(/\.md$/, '');
  const response = await fetch(`${base}/${encodeURIComponent(name)}/download/${encodeURIComponent(stem)}.docx`, { credentials: 'same-origin', cache: 'no-store' });
  if (!response.ok) {
    const value = await response.json().catch(() => ({}));
    throw new NotebookError(value.error?.code ?? '', value.error?.message || downloadFailure);
  }
  return { blob: await response.blob(), fileName: wordFileName(response.headers.get('Content-Disposition'), file) };
}

export function decodePart(part: string): string {
  try {
    return decodeURIComponent(part);
  } catch {
    return '';
  }
}

// The Worker's limitation identifies finished notebook jobs even if the shared list is unavailable.
// The limitation string must match LimitationNotebookChecksSkipped in internal/jobs/manager.go.
let notebookRepositories = new Set<string>();

export function isNotebookRepository(name: string): boolean {
  return notebookRepositories.has(name);
}

// loadNotebooks reads the shared notebooks. It rejects when the list cannot be read.
export async function loadNotebooks(): Promise<NotebookSummary[]> {
  const value = await notebookCall<{ notebooks: NotebookSummary[] }>('');
  return value.notebooks;
}

// readNotebooksOnce reads the notebook list once, without the retries loadNotebooks waits through. It rejects on any failure.
export async function readNotebooksOnce(signal: AbortSignal): Promise<NotebookSummary[]> {
  const response = await fetch(base, { credentials: 'same-origin', cache: 'no-store', signal });
  if (!response.ok) throw new Error('Your notes could not be listed.');
  const value = await response.json() as { notebooks?: NotebookSummary[] };
  return value.notebooks ?? [];
}

// refreshNotebookRepositories reads the notebook names. A failed read keeps the names already known.
export async function refreshNotebookRepositories(): Promise<void> {
  try {
    const value = await notebookCall<{ notebooks: NotebookSummary[] }>('');
    notebookRepositories = new Set(value.notebooks.map((notebook) => notebook.name));
  } catch {
    // Keep the names already known; the limitation still marks finished notebook jobs.
  }
}

// WorkingHandOff is one hand-off to a notebook that an agent is still working on, or whose changes wait for review.
// request is the title of its ticket.
export type WorkingHandOff = { notebook: string; job_id: string; thread_id: string; status: string; changes_waiting: boolean; request: string };

// jobCall sends one request to the request routes, such as admitting a job. Changes send the CSRF token and
// the idempotency key, so a retried admission returns the job it already made. Reads send no key.
export async function jobCall<T>(path: string, method = 'GET', csrf = '', body?: unknown, key?: string): Promise<T> {
  const headers: Record<string, string> = {};
  if (key) headers['Idempotency-Key'] = key;
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(`/ui/api${path}`, {
    method,
    headers,
    credentials: 'same-origin',
    cache: 'no-store',
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) {
    throw new NotebookError(value.error?.code ?? value.code ?? '', value.error?.message || value.message || handFailure);
  }
  return value as T;
}

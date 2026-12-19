import { Icon, IconButton, IconLink } from './icons';
import { confirmLayer, MenuButton, useLayer } from './layer';
import { Component, useCallback, useDeferredValue, useEffect, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { AgentChip } from './thread-card';
import { jobStatus, statusEntry, StatusChip } from './status';
import { Markdown } from './markdown';
import { AgentField, type AgentChoice } from './agent-field';
import { DraftSetup, setupBlockedReason } from './draft-setup';
import { formatPage } from './page-format';
import type { FormatAction } from './page-format';
import { TrustLine, type RunDetails } from './trust-line';
import { tableCsv } from './table-csv';
import { announce, useAnnounce, useAnnounceChange } from './announcer';
import { Page } from './page';
import { runAction, ToastSlot, UndoChip, useToastLive } from './actions';

// The notebook screens: the list of notebooks, a notebook's pages, and one page read or edited.
// They use the dashboard's notebook routes under /ui/api/v1/folder/notebooks.

export type NotebookSummary = { name: string; title: string };
type PageInfo = { file: string; title: string; hash: string; size: number; updated_at: string };
type PageList = { pages: PageInfo[]; truncated: boolean; skipped: { file: string; problem: string }[] };
type PageRead = { page: PageInfo; content: string };
type Version = { id: string; time: string; who: string; description: string };
type VersionList = { versions: Version[]; truncated: boolean };
type VersionRead = { version: Version; content: string };
type JobStatus = { id: string; status: string };

// notebookChecksSkippedLimitation is the fixed limitation the Worker records on a notebook job. It is how the
// dashboard knows a job ran in a notebook, because a job snapshot names only its project.
export const notebookChecksSkippedLimitation = 'Factory did not run checks because this is a notebook.';
// notebookPrivacyWords says where a notebook's text goes. It holds on every setup: pages are files in the projects
// folder, and a hand-off sends the request and the notebook text to the AI service the operator chose in Settings.
const notebookPrivacyWords = (service = 'the AI service set in Settings') => `Pages are saved as files in Factory's projects folder. When you hand a request to an agent, the request and the notebook text go to ${service}.`;
export const notebookReviewWords = 'Review the changes before you keep them. Factory does not run checks on notebooks.';

export const notebookTemplates = [
  { id: 'blank', label: 'Blank' },
  { id: 'house-renovation', label: 'House renovation' },
  { id: 'property-purchase', label: 'Property purchase' },
  { id: 'product-research', label: 'Product research' },
  { id: 'compare-options', label: 'Compare options' },
  { id: 'diary', label: 'Diary' },
];

const base = '/ui/api/v1/folder/notebooks';
const loadFailure = "Factory couldn't load your notebooks. Refresh the page to try again.";
const listFailure = "Factory couldn't load your notebooks.";
const leaveWarning = 'Your unsaved text stays in this tab until you save or discard it.';
const discardWarning = 'The text you typed here is removed.';
const staleMessage = 'This page changed while you were editing. Your text is kept below. Reload to see the newest version, then Save to replace it with your text.';
const staleRestoreMessage = 'This page changed since you opened its History. Reload the History to see the newest versions, then restore again.';
const restoredNotice = 'Restored. The page shows the earlier version now, and the newer text is still in its History.';
const handFailure = "Factory couldn't send this to an agent. Try again.";
const downloadFailure = "Factory couldn't prepare this download. Try again.";
function handHelp(highlight: boolean, files: boolean, service = 'the AI service') {
  const request = highlight ? 'The highlighted words, your request' : 'Your request';
  return `${request}${files ? ', the notebook text and the chosen files' : ' and the notebook text'} are sent to ${service}.`;
}
// notebookJobStatus names a notebook hand-off's state: its finished changes always wait for the person to review them.
const notebookJobStatus = (job: { status: string }) => (job.status === 'succeeded' ? statusEntry('review') : jobStatus(job));

class NotebookError extends Error {
  code: string;
  // pages names the pages a refusal is about, such as the pages that clash or changed since a Keep.
  pages: string[];
  constructor(code: string, message: string, pages: string[] = []) {
    super(message);
    this.code = code;
    this.pages = pages;
  }
}

function messageOf(caught: unknown): string {
  return caught instanceof Error && caught.message ? caught.message : "Factory couldn't finish this. Try again.";
}

// A highlight is the text a person selected inside a rendered page, with the source lines of the blocks it
// touches. Its text is plain text from the DOM and is only ever shown or sent as text.
// The page facts travel with the highlight, so a request never pairs words from one version with another hash.
export type Highlight = { text: string; start: number; end: number; file: string; title: string; hash: string };
export type PageFacts = { file: string; title: string; hash: string };

const highlightLimit = 4000;
const highlightBytes = 12 << 10;
const excerptLimit = 240;
const quoteLimit = 120;
const selectionAnnounced = 'Hand this to an agent is available below.';
// compareInstruction fills an empty hand-off box for a comparison table. The person still sends it themselves.
const compareInstruction = 'Compare the options in this notebook against what matters in the question. Put the result in a Markdown table with one row per option and a Source column that links where each fact came from. Then add a short recommendation under the table, and say what you could not check.';
// Several questions in one hand-off: at least 2 filled-in questions, and at most 8 question fields.
const severalMinimum = 2;
const severalLimit = 8;
const severalIntro = 'Answer each of these questions about this notebook. Add one section to the notebook for each question, in the same order. Each section has a heading that repeats the question, a Markdown table with one row per fact and a source link for each fact, a one-line answer, and a line saying what you could not check.';
// composeSeveralQuestions numbers the filled-in questions under the instruction. It is empty when fewer than two are filled in.
export function composeSeveralQuestions(questions: string[]): string {
  const filled = questions.map((question) => question.trim()).filter((question) => question !== '');
  if (filled.length < severalMinimum) return '';
  return `${severalIntro}\n\nQuestions:\n${filled.map((question, index) => `${index + 1}. ${question}`).join('\n')}`;
}
const tooLongMessage = 'This request is too long for Factory to send. Shorten what you wrote, then send it again.';
// A refusal for an invalid request is read as too long only when the request is this large, so the plain message is not shown for other refusals.
const tooLongBytes = 200_000;

// shortened returns the first limit characters of text, with an ellipsis when anything was left out.
function shortened(text: string, limit: number): string {
  const characters = Array.from(text);
  return characters.length > limit ? `${characters.slice(0, limit).join('')}…` : text;
}

// capHighlight returns the start of text that fits both limits: highlightLimit characters and highlightBytes of
// UTF-8. It stops between characters, so a surrogate pair is never split.
export function capHighlight(text: string): { quote: string; cut: boolean } {
  const encoder = new TextEncoder();
  let quote = '';
  let characters = 0;
  let bytes = 0;
  for (const character of text) {
    const size = encoder.encode(character).length;
    if (characters === highlightLimit || bytes + size > highlightBytes) return { quote, cut: true };
    quote += character;
    characters++;
    bytes += size;
  }
  return { quote, cut: false };
}

// edgePoint returns the first or last text position inside element, or its own edge when it holds no text.
function edgePoint(element: HTMLElement, atEnd: boolean): Range {
  const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
  let first: Text | null = null;
  let last: Text | null = null;
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    first ??= node as Text;
    last = node as Text;
  }
  const point = document.createRange();
  if (atEnd && last) point.setStart(last, last.length);
  else if (!atEnd && first) point.setStart(first, 0);
  else point.setStart(element, atEnd ? element.childNodes.length : 0);
  point.collapse(true);
  return point;
}

// touchesBlock reports whether the range has text inside the block. A range that only ends at the block's
// first position, or only starts at its last, does not count, so a boundary offset 0 never adds a block.
function touchesBlock(range: Range, element: HTMLElement): boolean {
  if (!range.intersectsNode(element)) return false;
  const start = document.createRange();
  start.setStart(range.startContainer, range.startOffset);
  start.collapse(true);
  const end = document.createRange();
  end.setStart(range.endContainer, range.endOffset);
  end.collapse(true);
  if (end.compareBoundaryPoints(Range.START_TO_START, edgePoint(element, false)) <= 0) return false;
  return start.compareBoundaryPoints(Range.START_TO_START, edgePoint(element, true)) < 0;
}

// readHighlight returns the selection inside the page body as a highlight, or null when there is no usable
// selection. A selection whose ends sit just outside the body, such as after a triple-click on the last
// paragraph, is clamped to the body. It counts only when all of its text is inside the body.
export function readHighlight(body: HTMLElement | null, page: PageFacts): Highlight | null {
  const selection = window.getSelection();
  if (!body || !selection || selection.rangeCount === 0 || selection.isCollapsed) return null;
  const whole = selection.toString().trim();
  const range = selection.getRangeAt(0).cloneRange();
  const inside = document.createRange();
  inside.selectNodeContents(body);
  if (range.compareBoundaryPoints(Range.START_TO_START, inside) < 0) range.setStart(inside.startContainer, inside.startOffset);
  if (range.compareBoundaryPoints(Range.END_TO_END, inside) > 0) range.setEnd(inside.endContainer, inside.endOffset);
  const text = range.toString().trim();
  if (text === '' || text !== whole) return null;
  // The blocks the selection touches, keeping only the innermost ones so a list reports its items, not the whole list.
  const touched = Array.from(body.querySelectorAll<HTMLElement>('[data-line-start]')).filter((element) => touchesBlock(range, element));
  const innermost = touched.filter((element) => !touched.some((other) => other !== element && element.contains(other)));
  const starts = innermost.map((element) => Number(element.dataset.lineStart));
  const ends = innermost.map((element) => Number(element.dataset.lineEnd));
  if (starts.length === 0 || !starts.every(Number.isInteger) || !ends.every(Number.isInteger)) return null;
  return { text, start: Math.min(...starts), end: Math.max(...ends), file: page.file, title: page.title, hash: page.hash };
}

function sameHighlight(left: Highlight | null, right: Highlight | null): boolean {
  if (left === null || right === null) return left === right;
  return left.text === right.text && left.start === right.start && left.end === right.end && left.hash === right.hash && left.file === right.file;
}

// selectionTask builds the request text for a highlight: the person's instruction, where the highlight is, the
// exact words, and what the agent should start with. The page version lets a reader see which text was meant.
export function selectionTask(input: { instruction: string; highlight: Highlight }): string {
  const { highlight } = input;
  const { quote, cut } = capHighlight(highlight.text);
  const lines = [
    input.instruction,
    '',
    `Page: ${highlight.title.trim()}`,
    `Path: pages/${highlight.file}`,
    `Page version: ${highlight.hash}`,
    `Source lines: ${highlight.start}-${highlight.end}`,
    '',
    'Highlighted words, as shown on the page and quoted exactly:',
    ...quote.split('\n').map((line) => `> ${line}`),
  ];
  if (cut) lines.push('', `(The highlight was too long, so only the first ${Array.from(quote).length.toLocaleString('en-US')} characters are quoted here.)`);
  lines.push('', 'Start with the highlighted part. You may read any page in this notebook. Edit other pages only if the work needs it.');
  return lines.join('\n');
}

// notebookRetryDelays waits before each retry of a call the Worker refused as not connected yet: three tries in
// about six seconds. A refused call was never queued, so the same call can be sent again with its Idempotency-Key.
const notebookRetryDelays = [2000, 4000];

// notebookCall sends one request to the notebook routes. Changes send the CSRF token. A refusal as not connected
// (503 notebook_unavailable) is retried a few times; any other failure is thrown at once.
async function notebookCall<T>(path: string, method = 'GET', csrf = '', body?: unknown, key?: string): Promise<T> {
  const headers: Record<string, string> = {};
  if (key) headers['Idempotency-Key'] = key;
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  for (let attempt = 0; ; attempt++) {
    const response = await fetch(`${base}${path}`, {
      method,
      headers,
      credentials: 'same-origin',
      cache: 'no-store',
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const value = await response.json().catch(() => ({}));
    if (response.ok) return value as T;
    if (response.status === 503 && value.error?.code === 'notebook_unavailable' && attempt < notebookRetryDelays.length) {
      await new Promise((resolve) => window.setTimeout(resolve, notebookRetryDelays[attempt]));
      continue;
    }
    const pages = Array.isArray(value.error?.pages) ? value.error.pages.filter((page: unknown): page is string => typeof page === 'string') : [];
    throw new NotebookError(value.error?.code ?? '', value.error?.message || "Factory couldn't finish this. Try again.", pages);
  }
}

// saveFile starts a browser download of text or a zip under the name the person sees. The link is removed and the
// object URL is released once the save has started.
function saveFile(blob: Blob, name: string) {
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
async function notebookZip(name: string): Promise<Blob> {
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
async function notebookWord(name: string, file: string): Promise<{ blob: Blob; fileName: string }> {
  const stem = file.replace(/\.md$/, '');
  const response = await fetch(`${base}/${encodeURIComponent(name)}/download/${encodeURIComponent(stem)}.docx`, { credentials: 'same-origin', cache: 'no-store' });
  if (!response.ok) {
    const value = await response.json().catch(() => ({}));
    throw new NotebookError(value.error?.code ?? '', value.error?.message || downloadFailure);
  }
  return { blob: await response.blob(), fileName: wordFileName(response.headers.get('Content-Disposition'), file) };
}

function decodePart(part: string): string {
  try {
    return decodeURIComponent(part);
  } catch {
    return '';
  }
}

// notebookRoute reads #notebook/<name>, #notebook/<name>/<page file>, the page's History at
// .../history, one old version at .../history/<version>, and an agent's result at
// #notebook/<name>/result/<job id>. A page file always ends in .md, so "result" is never a page.
export function notebookRoute(hash: string): { name: string; file: string; history: boolean; version: string; result: string } {
  const [name = '', file = '', section = '', version = ''] = hash.replace(/^#notebook\//, '').split('/').map(decodePart);
  if (file === 'result') return { name, file: '', history: false, version: '', result: section };
  return { name, file, history: section === 'history', version, result: '' };
}

export function notebookHref(name: string): string {
  return `#notebook/${encodeURIComponent(name)}`;
}

// notebookPageHref links to one page of a notebook. file is the page file name, such as plan.md.
export function notebookPageHref(name: string, file: string): string {
  return `${notebookHref(name)}/${encodeURIComponent(file)}`;
}

// notebookResultHref links to one agent result's review.
export function notebookResultHref(name: string, jobID: string): string {
  return `${notebookHref(name)}/result/${encodeURIComponent(jobID)}`;
}

function pageHref(name: string, file: string): string {
  return `#notebook/${encodeURIComponent(name)}/${encodeURIComponent(file)}`;
}

function historyHref(name: string, file: string): string {
  return `${pageHref(name, file)}/history`;
}

function versionHref(name: string, file: string, version: string): string {
  return `${historyHref(name, file)}/${encodeURIComponent(version)}`;
}

// carriedNotice is one line shown on the page after a screen change, such as a restore. The page reads it
// when it opens and clears it once it has been shown.
let carriedNotice = '';

// whenText shows a version time to the minute, such as "Dec 10, 2026, 9:00 AM".
function whenText(value: string): string {
  const time = new Date(value);
  return Number.isNaN(time.getTime()) ? '' : time.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
}

function updatedText(value: string): string {
  const time = new Date(value);
  return Number.isNaN(time.getTime()) ? '' : `Updated ${time.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })}`;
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
  if (!response.ok) throw new Error('The notebook list could not be read.');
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

// Unsaved text is kept in this tab's session storage, keyed by notebook, page and the version it was
// typed against, so it is offered again when the person comes back to the same page.
function draftKey(name: string, file: string, hash: string): string {
  return `factory-notebook-draft:${name}/${file}/${hash}`;
}

function readDraft(key: string): string | null {
  try {
    return window.sessionStorage.getItem(key);
  } catch {
    return null;
  }
}

function writeDraft(key: string, text: string) {
  try {
    window.sessionStorage.setItem(key, text);
  } catch {
    // Storage can be unavailable; the text stays in the editor for this visit.
  }
}

function clearDraft(key: string) {
  try {
    window.sessionStorage.removeItem(key);
  } catch {
    // Nothing to clear when storage is unavailable.
  }
}

// The open page's unsaved-text check. The App asks before any hash change, so a link, the Back
// button or Sign out cannot silently drop typed text.
let unsavedCheck: (() => boolean) | null = null;

// hasUnsavedText is true while the open page has typed text that is not saved.
export function hasUnsavedText(): boolean {
  return !!unsavedCheck?.();
}

// confirmLeave resolves true when a navigation may go ahead. With unsaved text it asks first.
export function confirmLeave(): Promise<boolean> {
  if (!hasUnsavedText()) return Promise.resolve(true);
  return confirmLayer({ title: 'Leave this page?', body: leaveWarning, action: 'Leave' });
}

// HandSetup says whether a hand-off can be sent now. blocked is true while AI model setup is not finished; refresh re-reads it.
export type HandSetup = { agents?: AgentChoice[]; role?: 'operator' | 'submitter'; blocked: boolean; refresh: () => void };

function handService(agents?: AgentChoice[], selected?: string) {
  if (selected && agents && agents.length > 1) return agents.find(agent => agent.name === selected)?.service_label || undefined;
  const service = agents?.[0]?.service_label;
  return service && agents?.every(agent => agent.service_label === service) ? service : undefined;
}

// NotebookScreen chooses the notebook screen for the address.
export function NotebookScreen({ csrf, hash, setup }: { csrf: string; hash: string; setup: HandSetup }) {
  const { name, file, history, version, result } = notebookRoute(hash);
  if (name && result) {
    return <PageBoundary key={hash}><ResultScreen key={`${name}/${result}`} csrf={csrf} name={name} jobID={result} /></PageBoundary>;
  }
  return (
    <PageBoundary key={hash}>
      {!name && <NotebooksPage csrf={csrf} />}
      {name && file && history && version && <OldVersion key={`${name}/${file}/${version}`} csrf={csrf} name={name} file={file} version={version} />}
      {name && file && history && !version && <PageHistory key={`${name}/${file}/history`} name={name} file={file} />}
      {name && file && !history && <NotebookPage key={`${name}/${file}`} csrf={csrf} name={name} file={file} setup={setup} />}
      {name && !file && <NotebookPages key={name} name={name} serviceLabel={handService(setup.agents)} />}
    </PageBoundary>
  );
}

// PageBoundary shows a plain message when a page cannot be drawn, so one bad page does not blank the dashboard.
class PageBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError(): { failed: boolean } {
    return { failed: true };
  }

  componentDidCatch() {
    announce("Factory couldn't show this page. Reload the page to try again.", 'assertive');
  }

  render() {
    if (this.state.failed) {
      return (
        <section className="notebook-page" aria-labelledby="notebook-failed-title">
          <h2 id="notebook-failed-title">Notebook unavailable</h2>
          <p data-message="error" className="notebook-error">Factory couldn't show this page. Reload the page to try again.</p>
        </section>
      );
    }
    return this.props.children;
  }
}

// workingRefreshMs is how often the Working on list reloads while the page is open.
const workingRefreshMs = 5000;

// WorkingHandOff is one hand-off to a notebook that an agent is still working on, or whose changes wait for review.
type WorkingHandOff = { notebook: string; job_id: string; thread_id: string; status: string; changes_waiting: boolean; request: string };

// WorkingCounts summarizes every hand-off the Working on list reads. Partial means the counts may miss some.
type WorkingCounts = { total: number; running: number; ready_to_review: number; finished: number; failed: number; partial: boolean };

// workingSummaryLine words the counts as one plain line, without the failed part. It is empty when there is one hand-off or none.
function workingSummaryLine(counts: WorkingCounts): string {
  if (counts.total <= 1) return '';
  const total = `${counts.partial ? 'at least ' : ''}${counts.total}`;
  if (counts.finished === counts.total) return `${counts.partial ? 'At least ' : 'All '}${counts.total} hand-offs finished`;
  const parts: string[] = [];
  if (counts.running > 0) parts.push(`${counts.running} of ${total} hand-offs ${counts.running === 1 ? 'is' : 'are'} still running`);
  else if (counts.finished === 0 && counts.ready_to_review > 0) {
    parts.push(`${counts.ready_to_review} of ${total} hand-offs ${counts.ready_to_review === 1 ? 'is' : 'are'} ready to review`);
    return parts.join('; ');
  } else parts.push(`${counts.finished} of ${total} hand-offs finished`);
  if (counts.ready_to_review > 0) parts.push(`${counts.ready_to_review} ${counts.ready_to_review === 1 ? 'is' : 'are'} ready to review`);
  return parts.join('; ');
}

// NotebooksPage lists the notebooks and offers New notebook.
export function NotebooksPage({ csrf }: { csrf: string }) {
  const [notebooks, setNotebooks] = useState<NotebookSummary[]>();
  const [failed, setFailed] = useState('');
  // The Requests page links to #notebooks/new to open the New notebook form straight away.
  const [creating, setCreating] = useState(() => window.location.hash === '#notebooks/new');
  const [attempt, setAttempt] = useState(0);
  const [pending, setPending] = useState(false);
  const [working, setWorking] = useState<WorkingHandOff[]>();
  const [workingMore, setWorkingMore] = useState(false);
  const [workingCounts, setWorkingCounts] = useState<WorkingCounts>();
  const [workingFailed, setWorkingFailed] = useState(false);
  // At most one read is in flight, so a slow read is not joined by the next tick or by Try again.
  const workingBusy = useRef(false);
  const workingMounted = useRef(false);
  // A failed refresh keeps the last list on screen next to the alert, so a hand-off is not shown as gone by a blip.
  const loadWorking = useCallback(() => {
    if (workingBusy.current) return;
    workingBusy.current = true;
    notebookCall<{ hand_offs: WorkingHandOff[]; more: boolean; counts?: WorkingCounts }>('/working')
      .then((value) => {
        if (!workingMounted.current) return;
        setWorking(value.hand_offs);
        setWorkingMore(value.more);
        setWorkingCounts(value.counts);
        setWorkingFailed(false);
      })
      .catch(() => { if (workingMounted.current) setWorkingFailed(true); })
      .finally(() => { workingBusy.current = false; });
  }, []);
  useEffect(() => {
    workingMounted.current = true;
    loadWorking();
    // The list refreshes while the page is open, so a finished hand-off leaves it and a new one appears without a reload.
    const timer = window.setInterval(() => { if (!document.hidden) loadWorking(); }, workingRefreshMs);
    return () => {
      workingMounted.current = false;
      window.clearInterval(timer);
    };
  }, [loadWorking]);
  useEffect(() => {
    let active = true;
    setPending(true);
    notebookCall<{ notebooks: NotebookSummary[] }>('')
      .then((value) => { if (active) { setNotebooks(value.notebooks); setFailed(''); } })
      .catch((caught) => { if (active) setFailed(caught instanceof NotebookError && caught.message ? caught.message : listFailure); })
      .finally(() => { if (active) setPending(false); });
    return () => { active = false; };
  }, [attempt]);
  const workingSummary = workingCounts ? workingSummaryLine(workingCounts) : '';
  // Working on is left out while it loads and when it has nothing to show, so an empty list adds no weight to the page.
  const showWorking = workingFailed || (working?.length ?? 0) > 0 || workingSummary !== '';
  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && !notebooks && 'Loading notebooks', 'polite', 1000);
  useAnnounceChange(workingSummary);
  useAnnounce(workingFailed && 'Could not load what is being worked on.', 'assertive');
  return (
    <Page id="notebooks" className="notebook-page" title="Notebooks"
      tools={<>
        <IconLink icon="workbench" label="See all requests" href="#workbench" />
        {!creating && <button type="button" onClick={() => setCreating(true)}>New notebook</button>}
      </>}
      messages={<>
        {failed && <p data-message="error" className="notebook-error">{failed} <button type="button" className="secondary" disabled={pending} onClick={() => setAttempt((value) => value + 1)}>Try again</button></p>}
        {!failed && !notebooks && <p className="muted" data-message="note">Loading notebooks…</p>}
      </>}>
      {creating && <NewNotebook csrf={csrf} cancel={() => setCreating(false)} />}
      {notebooks && notebooks.length === 0 && <p className="empty">No notebooks yet. Create one to start writing.</p>}
      {notebooks && notebooks.length > 0 && (
        <ul className="notebook-list" aria-label="Your notebooks">
          {notebooks.map((notebook) => (
            <li key={notebook.name}><a className="notebook-link" href={notebookHref(notebook.name)}>{notebook.title || notebook.name}</a></li>
          ))}
        </ul>
      )}
      {showWorking && <section className="working-on" aria-labelledby="working-on-title">
        <h2 id="working-on-title">Working on{working && <span className="working-count"> ({working.length}{workingMore ? '+' : ''})</span>}</h2>
        {workingCounts && workingSummary && (
          <p className="working-summary" data-message="note">
            {workingSummary}
            {workingCounts.failed > 0 && <>; <strong>{workingCounts.failed} failed or stopped</strong>. <a href="#threads-title">See failed requests</a></>}
          </p>
        )}
        {workingFailed && (
          <div className="working-error">
            <p data-message="error" className="notebook-error">Could not load what is being worked on.</p>
            <button type="button" className="secondary" onClick={loadWorking}>Try again</button>
          </div>
        )}
        {working && working.length === 0 && <p className="muted">Nothing is being worked on right now.</p>}
        {working && working.length > 0 && (
          <ul className="working-list" aria-label="Working on">
            {working.map((item) => {
              const title = notebooks?.find((notebook) => notebook.name === item.notebook)?.title || item.notebook;
              // A queued hand-off has no helper yet; Factory does not record a wait beyond that, so the reason says only that.
              const status = item.changes_waiting ? statusEntry('review') : jobStatus(item);
              const href = item.changes_waiting ? notebookResultHref(item.notebook, item.job_id) : notebookHref(item.notebook);
              return (
                <li key={item.job_id}>
                  <div className="working-text">
                    <a href={href}>{item.request || title}</a>
                    {item.request && <span className="working-notebook">{title}</span>}
                  </div>
                  <StatusChip status={status} className="status"/>
                </li>
              );
            })}
          </ul>
        )}
      </section>}
    </Page>
  );
}

// NewNotebook takes a title and a starting template. Success opens the new notebook.
function NewNotebook({ csrf, cancel }: { csrf: string; cancel: () => void }) {
  const [title, setTitle] = useState('');
  const [template, setTemplate] = useState('blank');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function submit(event: FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError('');
    try {
      const created = await notebookCall<{ name: string }>('', 'POST', csrf, { title: title.trim(), template });
      window.location.hash = notebookHref(created.name);
    } catch (caught) {
      setError(messageOf(caught));
      setBusy(false);
    }
  }
  const needsTitle = title.trim() === '';
  const hint = needsTitle ? 'new-notebook-hint' : undefined;
  useAnnounce(error, 'assertive');
  return (
    <section className="new-notebook">
    <form className="notebook-form" onSubmit={submit} aria-labelledby="new-notebook-title">
      <h2 id="new-notebook-title">New notebook</h2>
      <label htmlFor="notebook-title">Notebook title</label>
      <input id="notebook-title" value={title} maxLength={80} required aria-describedby={hint} onChange={(event) => setTitle(event.target.value)} />
      <label htmlFor="notebook-template">Start from</label>
      <select id="notebook-template" value={template} onChange={(event) => setTemplate(event.target.value)}>
        {notebookTemplates.map((option) => <option key={option.id} value={option.id}>{option.label}</option>)}
      </select>
      {error && <p data-message="error" className="notebook-error">{error}</p>}
      <div className="actions">
        <button type="submit" disabled={busy || needsTitle} aria-describedby={hint}>{busy ? 'Creating…' : 'Create notebook'}</button>
        <button type="button" className="secondary" onClick={cancel}>Cancel</button>
      </div>
      {needsTitle && <p id="new-notebook-hint" className="muted">Add a title first.</p>}
    </form>
    </section>
  );
}

// NotebookPages lists one notebook's pages. Files Factory cannot show are listed as skipped, with the reason.
function NotebookPages({ name, serviceLabel }: { name: string; serviceLabel?: string }) {
  const [title, setTitle] = useState('');
  const [list, setList] = useState<PageList>();
  const [failed, setFailed] = useState('');
  const [downloading, setDownloading] = useState(false);
  const [downloadError, setDownloadError] = useState('');
  useEffect(() => {
    let active = true;
    Promise.all([
      notebookCall<{ notebooks: NotebookSummary[] }>(''),
      notebookCall<PageList>(`/${encodeURIComponent(name)}/pages`),
    ])
      .then(([notebooks, pages]) => {
        if (!active) return;
        setTitle(notebooks.notebooks.find((notebook) => notebook.name === name)?.title || name);
        setList(pages);
      })
      .catch((caught) => { if (active) setFailed(caught instanceof NotebookError && caught.message ? caught.message : loadFailure); });
    return () => { active = false; };
  }, [name]);
  const downloadNotebook = async () => {
    setDownloading(true);
    setDownloadError('');
    try {
      saveFile(await notebookZip(name), `${name}.zip`);
    } catch (caught) {
      setDownloadError(caught instanceof NotebookError && caught.message ? caught.message : downloadFailure);
    } finally {
      setDownloading(false);
    }
  };
  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && !list && 'Loading pages', 'polite', 1000);
  useAnnounce(downloadError, 'assertive');
  return (
    <section className="notebook-page" aria-labelledby="notebook-title">
      <p><IconLink icon="back" label="Back to notebooks" href="#notebooks" /></p>
      <h1 id="notebook-title">{title}</h1>
      <p className="muted">{notebookPrivacyWords(serviceLabel)}</p>
      {failed && <p data-message="error" className="notebook-error">{failed}</p>}
      {!failed && !list && <p className="muted" data-message="note">Loading pages…</p>}
      {list && list.pages.length === 0 && <p className="empty">No pages yet.</p>}
      {list && list.pages.length > 0 && (
        <>
          <h2>Pages</h2>
          <ul className="page-list" aria-label="Pages">
            {list.pages.map((page) => (
              <li key={page.file}>
                <a className="page-link" href={pageHref(name, page.file)}>{page.title || page.file}</a>
                <span className="muted">{updatedText(page.updated_at)}</span>
              </li>
            ))}
          </ul>
          <div className="actions notebook-download">
            <IconButton icon="download" label={downloading ? 'Preparing the zip…' : 'Download the whole notebook (.zip)'} disabled={downloading} onClick={() => void downloadNotebook()} />
          </div>
          {downloadError && <p data-message="error" className="notebook-error">{downloadError}</p>}
        </>
      )}
      {list?.truncated && <p className="muted">This notebook has more pages than are listed here.</p>}
      {list && list.skipped.length > 0 && (
        <>
          <h2>Not shown</h2>
          <ul className="skipped-list" aria-label="Skipped files">
            {list.skipped.map((entry) => (
              <li key={entry.file}>
                <span className="skipped-label">Skipped</span> <strong>{entry.file}</strong>: {entry.problem}
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  );
}

// jobCall sends one request to the request routes, such as admitting a job. Changes send the CSRF token and
// the idempotency key, so a retried admission returns the job it already made. Reads send no key.
async function jobCall<T>(path: string, method = 'GET', csrf = '', body?: unknown, key?: string): Promise<T> {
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

// PageHistory lists the saved versions of one page, newest first. Each version opens read-only.
function PageHistory({ name, file }: { name: string; file: string }) {
  const [page, setPage] = useState<PageRead>();
  const [history, setHistory] = useState<VersionList>();
  const [failed, setFailed] = useState('');
  const pagePath = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`;
  useEffect(() => {
    let active = true;
    Promise.all([notebookCall<PageRead>(pagePath), notebookCall<VersionList>(`${pagePath}/history`)])
      .then(([loaded, versions]) => {
        if (!active) return;
        setPage(loaded);
        setHistory(versions);
        setFailed('');
      })
      .catch((caught) => { if (active) setFailed(messageOf(caught)); });
    return () => { active = false; };
  }, [pagePath]);
  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && !history && 'Loading history', 'polite', 1000);
  return (
    <Page id="history" className="notebook-page history-page" title="History" subtitle={page?.page.title || file}
      back={<IconLink icon="back" label="Back to page" href={pageHref(name, file)} />}
      messages={<>
        {failed && <p data-message="error" className="notebook-error">{failed}</p>}
        {!failed && !history && <p className="muted" data-message="note">Loading history…</p>}
      </>}>
      {history && history.versions.length === 0 && <p className="empty">No earlier versions yet.</p>}
      {history && history.versions.length > 0 && (
        <ol className="history-list" aria-label="Versions">
          {history.versions.map((version, index) => (
            <li key={version.id} className="history-item">
              <a className="history-version" href={versionHref(name, file, version.id)}>{version.description || 'Changed this page'}</a>
              <span className="history-meta"><time dateTime={version.time}>{whenText(version.time)}</time> · Made by {version.who}</span>
              {index === 0 && <span className="history-current">Current</span>}
            </li>
          ))}
        </ol>
      )}
      {history?.truncated && <p className="muted">Only the newest 50 versions are listed. Older versions are not shown here.</p>}
    </Page>
  );
}

// OldVersion shows one saved version of a page, read-only. Restore asks first, then saves this version as the
// person's new save. The base hash is the page's hash as it was when this screen opened, so a page changed since
// is refused and nothing is written.
function OldVersion({ csrf, name, file, version }: { csrf: string; name: string; file: string; version: string }) {
  const [page, setPage] = useState<PageRead>();
  const [old, setOld] = useState<VersionRead>();
  const [failed, setFailed] = useState('');
  const [confirming, setConfirming] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const [restoreError, setRestoreError] = useState('');
  const [stale, setStale] = useState(false);
  const pagePath = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`;
  const versionPath = `${pagePath}/history/${encodeURIComponent(version)}`;
  useEffect(() => {
    let active = true;
    Promise.all([notebookCall<PageRead>(pagePath), notebookCall<VersionRead>(versionPath)])
      .then(([loaded, read]) => {
        if (!active) return;
        setPage(loaded);
        setOld(read);
        setFailed('');
      })
      .catch((caught) => { if (active) setFailed(messageOf(caught)); });
    return () => { active = false; };
  }, [pagePath, versionPath]);

  async function restore() {
    if (!page) return;
    setRestoring(true);
    setRestoreError('');
    setStale(false);
    try {
      await notebookCall(`${versionPath}/restore`, 'POST', csrf, { base_hash: page.page.hash });
      carriedNotice = restoredNotice;
      window.location.hash = pageHref(name, file);
    } catch (caught) {
      const isStale = caught instanceof NotebookError && caught.code === 'page_changed';
      setStale(isStale);
      setRestoreError(isStale ? staleRestoreMessage : messageOf(caught));
      setConfirming(false);
    } finally {
      setRestoring(false);
    }
  }

  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && (!page || !old) && 'Loading old version', 'polite', 1000);
  useAnnounce(restoreError, 'assertive');
  if (failed) {
    return (
      <section className="notebook-page" aria-labelledby="old-version-title">
        <p><IconLink icon="back" label="Back to History" href={historyHref(name, file)} /></p>
        <h1 id="old-version-title">Old version</h1>
        <p data-message="error" className="notebook-error">{failed}</p>
      </section>
    );
  }
  if (!page || !old) return <p className="muted" data-message="note">Loading old version…</p>;
  return (
    <section className="notebook-page page-view old-version" aria-labelledby="old-version-title">
      <p><IconLink icon="back" label="Back to History" href={historyHref(name, file)} /></p>
      <h1 id="old-version-title">Old version</h1>
      <section className="old-version-note" aria-label="Old version notice">
        <p><strong>Old version.</strong> This is not the current page. It was saved {whenText(old.version.time)} by {old.version.who}, and it is read only.</p>
      </section>
      {restoreError && <p data-message="error" className="notebook-error">{restoreError}</p>}
      {stale && (
        <div className="actions">
          <button type="button" onClick={() => { window.location.hash = historyHref(name, file); }}>Reload History</button>
        </div>
      )}
      {!confirming && !stale && <div className="actions"><button type="button" onClick={() => setConfirming(true)} disabled={restoring}>Restore this version</button></div>}
      {confirming && (
        <section className="restore-confirm" aria-label="Confirm restore">
          <h2>Restore this version?</h2>
          <p>The page will show this old version. The newer text stays in the page's History, so you can get it back.</p>
          <div className="actions">
            <button type="button" onClick={() => void restore()} disabled={restoring}>{restoring ? 'Restoring…' : 'Yes, restore this version'}</button>
            <button type="button" className="secondary" onClick={() => setConfirming(false)} disabled={restoring}>Cancel</button>
          </div>
        </section>
      )}
      <article className="page-body old-version-text" aria-label="Old version text">
        <PageBoundary>
          <Markdown source={old.content} shift={1} skipTitle={page.page.title} />
        </PageBoundary>
      </article>
    </section>
  );
}

// SeveralQuestions lists the questions for one hand-off. Use these questions writes them into the instruction box,
// where the person can still edit them before sending; Stop asking several questions drops the list.
function SeveralQuestions({ boxText, onUse, onStop }: { boxText: string; onUse: (instruction: string) => void; onStop: () => void }) {
  const [fields, setFields] = useState([{ id: 0, text: '' }, { id: 1, text: '' }]);
  const [error, setError] = useState('');
  const boxHasText = boxText.trim() !== '';
  // An edit to the box or a question clears the alert, so a message does not outlive the text it was about.
  useEffect(() => {
    setError('');
  }, [boxText]);
  const nextID = useRef(2);
  const inputs = useRef(new Map<number, HTMLInputElement>());
  // focusID is the question field to focus after the list changes: the first one when it opens.
  const focusID = useRef<number | null>(0);
  useEffect(() => {
    if (focusID.current !== null) inputs.current.get(focusID.current)?.focus();
    focusID.current = null;
  });
  function add() {
    const id = nextID.current++;
    focusID.current = id;
    setError('');
    setFields([...fields, { id, text: '' }]);
  }
  function remove(index: number) {
    const remaining = fields.filter((_, position) => position !== index);
    // Focus moves to the question that took the removed one's place, or to the last one.
    focusID.current = remaining[Math.min(index, remaining.length - 1)].id;
    setError('');
    setFields(remaining);
  }
  function type(id: number, text: string) {
    setError('');
    setFields(fields.map((field) => (field.id === id ? { ...field, text } : field)));
  }
  function use() {
    const instruction = composeSeveralQuestions(fields.map((field) => field.text));
    if (instruction === '') {
      setError(`Fill in at least ${severalMinimum} questions to ask several at once.`);
      announce(`Fill in at least ${severalMinimum} questions to ask several at once.`, 'assertive');
      return;
    }
    // The box is replaced, so text typed into it since the list opened is not overwritten silently.
    if (boxHasText) {
      setError('Clear the box first to use these questions.');
      announce('Clear the box first to use these questions.', 'assertive');
      return;
    }
    onUse(instruction);
  }
  return (
    <section className="several-questions" aria-labelledby="several-title">
      <h3 id="several-title">Several questions</h3>
      <p className="muted">The agent adds one section and table for each question. Empty questions are ignored.</p>
      {fields.map((field, index) => (
        <div className="several-row" key={field.id}>
          <label htmlFor={`several-question-${field.id}`}>{`Question ${index + 1}`}</label>
          <input id={`several-question-${field.id}`} type="text" ref={(element) => { if (element) inputs.current.set(field.id, element); else inputs.current.delete(field.id); }} value={field.text} onChange={(event) => type(field.id, event.target.value)} />
          <IconButton icon="trash" label={`Remove question ${index + 1}`} onClick={() => remove(index)} disabled={fields.length === 1} />
        </div>
      ))}
      <div className="several-actions">
        <button type="button" className="secondary" onClick={add} disabled={fields.length >= severalLimit} aria-describedby={fields.length >= severalLimit ? 'several-limit' : undefined}>Add a question</button>
        {fields.length >= severalLimit && <p id="several-limit" className="muted">Up to {severalLimit} questions.</p>}
        <button type="button" onClick={use}>Use these questions</button>
        <button type="button" className="quiet" onClick={onStop}>Stop asking several questions</button>
      </div>
      {error && <p data-message="error" className="notebook-error">{error}</p>}
    </section>
  );
}

// NotebookSource is one file in the notebook's sources folder that an agent can be given; a skipped one has a reason instead.
type NotebookSource = { file: string; size: number };
type SkippedSource = { file: string; problem: string };
// uploads is set when the Worker that holds the notebook takes files added here.
type SourceListing = { sources: NotebookSource[]; skipped: SkippedSource[]; truncated: boolean; folder: string; uploads: boolean; web_research: boolean };
// maxSources matches the most sources one hand-off may name, and maxListedSources the most entries a list looks at.
const maxSources = 10;
const maxListedSources = 200;
const sourcesHelp = 'The agent reads the files you choose and names the file and the page or section for each fact it takes from them.';
const searchPrivacy = 'Your request text is sent to the search service.';
const sourcesKinds = `PDF, Word (.docx), text, Markdown or CSV, up to 20 MB each, ${maxSources} per hand-off.`;
const sourcesFailure = "Factory couldn't list this notebook's source files. You can still send the request without them.";

// A file is added in pieces that fit Factory's notebook channel; the Worker checks each piece again.
const sourcePieceBytes = 256 * 1024;
const maxSourceBytes = 20 * 1024 * 1024;
const sourceKinds = /\.(pdf|docx|txt|md|csv)$/i;
const sourceKindProblem = "This kind of file can't be added. Use PDF, Word (.docx), text, Markdown or CSV.";
const sourceSizeProblem = 'This file is larger than 20 MB. Choose a smaller file, or split it into parts.';
const sourceUnreachable = "Factory couldn't reach this notebook, so the file wasn't added. Try again in a moment.";
// AddedSource is one file the person chose to add, with how far it got or why it was not added.
type AddedSource = { file: string; state: 'adding' | 'added' | 'failed'; percent: number; message: string };

// readBase64 reads part of a file as base64, the form a piece of a file is sent in.
function readBase64(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => { const url = String(reader.result); resolve(url.slice(url.indexOf(',') + 1)); };
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(blob);
  });
}

// addSourceFile sends one file to the notebook's sources folder in pieces. When a piece is refused, the
// Worker is asked to drop the part already written, and the refusal is passed on.
async function addSourceFile(name: string, csrf: string, file: File, onProgress: (percent: number) => void) {
  const upload = Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, '0')).join('');
  const path = `/${encodeURIComponent(name)}/sources`;
  let offset = 0;
  try {
    do {
      const end = Math.min(offset + sourcePieceBytes, file.size);
      const data = await readBase64(file.slice(offset, end));
      await notebookCall(path, 'POST', csrf, { upload, file: file.name, offset, data, done: end === file.size });
      offset = end;
      onProgress(file.size ? Math.round((offset * 100) / file.size) : 100);
    } while (offset < file.size);
  } catch (caught) {
    void notebookCall(path, 'POST', csrf, { upload, abort: true }).catch(() => undefined);
    throw caught;
  }
}

function sizeWords(bytes: number): string {
  if (bytes < 1024) return `${bytes} bytes`;
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

// SourcePicker lists the files in the notebook's sources folder, so the person can choose which ones the agent uses and cites.
// It says where the folder is, which files work, and why each file that can't be used is left out.
// When the Worker takes added files, Add files sends chosen files to the folder one at a time and says how each one went.
function SourcePicker({ csrf, name, picked, onPick, disabled, web, onWeb }: { web: boolean; onWeb: (checked: boolean) => void; csrf: string; name: string; picked: string[]; onPick: (files: string[]) => void; disabled: boolean }) {
  const [listing, setListing] = useState<SourceListing>();
  const [failed, setFailed] = useState(false);
  const [reload, setReload] = useState(0);
  const [added, setAdded] = useState<AddedSource[]>([]);
  const adding = added.some((item) => item.state === 'adding');
  useEffect(() => {
    let active = true;
    notebookCall<Partial<SourceListing>>(`/${encodeURIComponent(name)}/sources`)
      .then((value) => { if (active) { setListing({ sources: value.sources ?? [], skipped: value.skipped ?? [], truncated: value.truncated === true, folder: value.folder ?? '', uploads: value.uploads === true, web_research: value.web_research === true }); setFailed(false); } })
      .catch(() => { if (active) setFailed(true); });
    return () => { active = false; };
  }, [name, reload]);
  async function addFiles(files: File[]) {
    setAdded(files.map((file) => ({ file: file.name, state: 'adding', percent: 0, message: '' })));
    const update = (index: number, change: Partial<AddedSource>) => setAdded((items) => items.map((item, at) => (at === index ? { ...item, ...change } : item)));
    // Each file's outcome is read once; the upload percentage is not.
    const refuse = (index: number, file: File, message: string) => { update(index, { state: 'failed', message }); announce(`${file.name}: ${message}`, 'assertive'); };
    for (const [index, file] of files.entries()) {
      if (!sourceKinds.test(file.name)) { refuse(index, file, sourceKindProblem); continue; }
      if (file.size > maxSourceBytes) { refuse(index, file, sourceSizeProblem); continue; }
      try {
        await addSourceFile(name, csrf, file, (percent) => update(index, { percent }));
        update(index, { state: 'added', percent: 100 });
        announce(`${file.name} added`);
        setReload((count) => count + 1);
      } catch (caught) {
        refuse(index, file, caught instanceof NotebookError && caught.code !== 'notebook_unavailable' && caught.code !== 'notebook_timeout' ? caught.message : sourceUnreachable);
      }
    }
  }
  const full = picked.length >= maxSources;
  useAnnounce(!failed && !listing && 'Loading the source files', 'polite', 1000);
  useAnnounce(failed && sourcesFailure, 'assertive');
  function toggle(file: string, checked: boolean) {
    onPick(checked ? [...picked, file] : picked.filter((item) => item !== file));
  }
  const folder = listing?.folder ? <> (<code>{listing.folder.split('/').map((part, index) => <span key={index}>{index > 0 && <>/<wbr /></>}{part}</span>)}</code>)</> : null;
  const where = listing?.uploads
    ? <>You can also put files in the sources folder inside this notebook's folder{folder}. Reopen this panel to see files put there.</>
    : <>To add files, put them in the sources folder inside this notebook's folder{folder}. Reopen this panel to see new files.</>;
  return (
    <fieldset className="hand-sources" aria-describedby="hand-sources-help">
      <legend>Sources (optional)</legend>
      <p id="hand-sources-help" className="muted">{sourcesHelp}</p>
      {failed && <p className="muted">{sourcesFailure}</p>}
      {listing && !listing.uploads && <p className="muted">{where}</p>}
      {listing && <p className="muted">{sourcesKinds}</p>}
      {!failed && !listing && <p className="muted" data-message="note">Loading the source files…</p>}
      {listing && listing.sources.length === 0 && <p>No files to choose yet.</p>}
      {listing && listing.sources.length > 0 && (
        <ul className="hand-source-list">
          {listing.sources.map((source) => {
            const checked = picked.includes(source.file);
            return (
              <li key={source.file}>
                <label className="hand-source">
                  <input type="checkbox" checked={checked} disabled={disabled || (full && !checked)} onChange={(event) => toggle(source.file, event.target.checked)} />
                  <span className="hand-source-name">{source.file}</span>
                  <span className="muted">{sizeWords(source.size)}</span>
                </label>
              </li>
            );
          })}
        </ul>
      )}
      {listing?.uploads && (
        <label className="secondary hand-source-add" data-disabled={disabled || adding ? 'true' : undefined}>
          Add files
          <input type="file" multiple accept=".pdf,.docx,.txt,.md,.csv" disabled={disabled || adding} onChange={(event) => { const files = Array.from(event.target.files ?? []); event.target.value = ''; if (files.length) void addFiles(files); }} />
        </label>
      )}
      {added.length > 0 && (
        <ul className="hand-source-adding" aria-label="Files you added">
          {added.map((item, index) => (
            <li key={index} className={item.state === 'failed' ? 'notebook-error' : item.state === 'adding' ? 'hand-source-progress' : 'muted'}>
              <span className="hand-source-name">{item.file}</span>
              {' — '}
              {item.state === 'adding' ? `Adding… ${item.percent}%` : item.state === 'added' ? 'Added. You can choose it above.' : item.message}
              {item.state === 'adding' && <progress max={100} value={item.percent} aria-label={item.file} />}
            </li>
          ))}
        </ul>
      )}
      {listing?.uploads && (
        <details className="hand-source-where">
          <summary>Where are these files kept?</summary>
          <p className="muted">{where}</p>
        </details>
      )}
      {listing?.web_research && (
        <>
          <label className="hand-source">
            <input type="checkbox" name="web_research" checked={web} onChange={(event) => onWeb(event.target.checked)} disabled={disabled} aria-describedby={web ? 'web-research-help search-privacy' : 'web-research-help'} />
            <span className="hand-source-name">Also search the web</span>
          </label>
          <p id="web-research-help" className="muted">Factory searches the web for your request and adds the pages it finds as sources.{!web && ' ' + searchPrivacy}</p>
        </>
      )}
      {full && <p className="muted">You can choose up to {maxSources} sources.</p>}
      {listing && listing.skipped.length > 0 && (
        <div className="hand-sources-skipped">
          <p className="muted">{listing.skipped.length === 1 ? "This file can't be used:" : "These files can't be used:"}</p>
          <ul aria-label="Files that can't be used">
            {listing.skipped.map((item) => <li key={item.file} className="muted"><span className="hand-source-name">{item.file}</span> — {item.problem}</li>)}
          </ul>
        </div>
      )}
      {listing?.truncated && <p className="muted">Only {maxListedSources} files in the sources folder are shown.</p>}
    </fieldset>
  );
}

// HandToAgent asks for one job on this notebook. Its text stays in the page until it is sent or the person cancels.
// With a highlight, the form is in selection mode: the highlighted words are shown read-only and the request
// names them. Without one, the form asks for work on the whole page.
function HandToAgent({ csrf, name, text, onText, onCancel, onClear, onSent, highlight, setup, initialAgent, unsaved }: {
  initialAgent: string;
  unsaved: boolean;
  csrf: string;
  setup: HandSetup;
  name: string;
  text: string;
  onText: (value: string) => void;
  onCancel: () => void;
  onClear: () => void;
  onSent: (threadID: string, job: JobStatus, agent: string, quote: string | null) => void;
  highlight: Highlight | null;
}) {
  const [busy, setBusy] = useState(false);
  const handOff = useRef<HTMLElement>(null);
  // The form is a non-modal layer: Escape inside it cancels, unless a send is in progress.
  useLayer(handOff, true, { close: () => { if (!busy) onCancel(); }, initialFocus: 'none' });
  const [error, setError] = useState('');
  const [sources, setSources] = useState<string[]>([]);
  const [web, setWeb] = useState(false);
  const [selectedAgent, setSelectedAgent] = useState(initialAgent);
  const [options, setOptions] = useState(false);
  const agentLabel = setup.agents?.find(agent => agent.name === selectedAgent)?.label || (setup.agents?.length === 1 ? setup.agents[0].label : 'the agent');
  const serviceLabel = handService(setup.agents, selectedAgent);
  // The key stays the same while the same request is retried, so a send whose reply was lost does not
  // queue a second job. A changed request gets a new key.
  const attempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const area = useRef<HTMLTextAreaElement>(null);
  const [several, setSeveral] = useState(false);
  const askButton = useRef<HTMLButtonElement>(null);
  // Stop returns focus to the button that opened the list, once the button is shown again.
  const returnFocus = useRef(false);
  useEffect(() => {
    if (!several && returnFocus.current) askButton.current?.focus();
    returnFocus.current = false;
  }, [several]);
  const hadHighlight = useRef(highlight !== null);
  const sourceSummary = [sources.length || '', web ? 'web' : ''].filter(Boolean).join(' + ');
  const hint = text.trim() === '' ? 'hand-off-hint' : undefined;
  const described = [hint && 'hand-off-hint', setup.blocked && 'hand-off-setup-reason'].filter(Boolean).join(' ') || undefined;
  const instruction = text.trim();
  // Clearing the selection moves focus to the instruction, so the person can keep writing it.
  useEffect(() => {
    if (hadHighlight.current && highlight === null) area.current?.focus();
    hadHighlight.current = highlight !== null;
  }, [highlight]);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !instruction || setup.blocked) return;
    const task = highlight ? selectionTask({ instruction, highlight }) : instruction;
    const form = new FormData(event.currentTarget);
    const agent = form.get('agent');
    const body = {
      repository: name, task,
      ...(agent ? { agent } : {}),
      ...(sources.length ? { sources } : {}),
      ...(form.has('web_research') ? { web_research: true } : {}),
    };
    const fingerprint = JSON.stringify(body);
    if (!attempt.current || attempt.current.fingerprint !== fingerprint) attempt.current = { fingerprint, key: crypto.randomUUID() };
    const key = attempt.current.key;
    setBusy(true);
    setError('');
    try {
      // The hand-off starts a Thread, so the person can send more instructions on it later.
      const created = await jobCall<{ thread: { id: string }; job: JobStatus }>('/v1/threads', 'POST', csrf, body, key);
      attempt.current = null;
      onSent(created.thread.id, created.job, agentLabel, highlight ? shortened(highlight.text, quoteLimit) : null);
    } catch (caught) {
      // A not_ready answer may also mean AI model setup is not finished after all, so readiness is re-read and the reason shows if so.
      if (caught instanceof NotebookError && caught.code === 'not_ready') setup.refresh();
      setError(refusalMessage(caught, task));
    } finally {
      setBusy(false);
    }
  }
  const cap = highlight ? capHighlight(highlight.text) : null;
  const shownText = highlight ? shortened(highlight.text, excerptLimit) : '';
  // One note says what was shortened: the sent words when the cap cut them, otherwise the on-screen excerpt.
  let note = '';
  if (highlight && cap) {
    if (cap.cut) note = `Shortened here. Only the first ${Array.from(cap.quote).length.toLocaleString('en-US')} characters of your highlight are sent.`;
    else if (shownText !== highlight.text) note = 'Shortened here. The full highlight is sent.';
  }
  useAnnounce(error, 'assertive');
  return (
    <section className="hand-off" aria-labelledby="hand-off-title" ref={handOff}>
      <form className="notebook-form" onSubmit={submit} aria-labelledby="hand-off-title">
        <h2 id="hand-off-title" className="sr-only">{highlight ? 'Hand this to an agent' : 'Assign to an agent'}</h2>
        {highlight && (
          <div className="hand-excerpt">
            <p id="hand-excerpt-label" className="muted">Highlighted words</p>
            <blockquote aria-labelledby="hand-excerpt-label" className="hand-excerpt-text">{shownText}</blockquote>
            {note && <p className="muted">{note}</p>}
          </div>
        )}
        <AgentField id="hand-off-agent" agents={setup.agents} value={selectedAgent} onChange={setSelectedAgent} disabled={busy}/>
        <label className="sr-only" htmlFor="hand-off-task">{highlight ? 'What should the agent do with this part?' : 'What should the agent do?'}</label>
        <textarea id="hand-off-task" ref={area} className="page-textarea" rows={3} value={text} disabled={busy} autoFocus placeholder={`What should ${agentLabel} do?`} onKeyDown={event => {
          if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && !event.repeat) {
            event.preventDefault();
            event.currentTarget.form?.requestSubmit();
          }
        }} aria-describedby={error ? 'hand-off-help hand-off-error' : 'hand-off-help'} aria-invalid={error ? true : undefined} onChange={(event) => onText(event.target.value)} />
        <p id="hand-off-help" className="muted">{handHelp(!!highlight, sources.length > 0, serviceLabel)}{web && <span id="search-privacy"> {searchPrivacy}</span>}</p>
        {unsaved && <p className="muted">The agent reads the saved page, not your draft.</p>}
        {hint && <p id="hand-off-hint" className="sr-only">Describe the work first.</p>}
        {setup.blocked && <p id="hand-off-setup-reason" className="muted disabled-reason">{setupBlockedReason}</p>}
        {error && <p id="hand-off-error" data-message="error" className="notebook-error">{error}</p>}
        <div className="actions">
          <button type="submit" disabled={busy || setup.blocked || text.trim() === ''} className={setup.blocked ? 'setup-blocked' : undefined} aria-label="Send to the agent" aria-describedby={described}>{busy ? 'Sending…' : 'Send'}</button>
          <button type="button" className="secondary" onClick={onCancel} disabled={busy}>Cancel</button>
          <IconButton icon="more" label="Request options" title="Request options" aria-expanded={options} onClick={() => setOptions(!options)} />
          {!options && sourceSummary && <span>{sourceSummary}</span>}
          {highlight && <button type="button" className="quiet" onClick={onClear} disabled={busy}>Clear the selection</button>}
        </div>
        <div hidden={!options}>
          <details className="hand-options">
            <summary><Icon name="plus" />Add sources{sourceSummary && ' (' + sourceSummary + ')'}</summary>
            <SourcePicker web={web} onWeb={setWeb} csrf={csrf} name={name} picked={sources} onPick={setSources} disabled={busy} />
          </details>
          {!highlight && (
            <div className="hand-quick">
              {/* Filling the box disables this button, so focus moves to the box to keep the keyboard in place. */}
              <button type="button" className="quiet" onClick={() => { onText(compareInstruction); area.current?.focus(); }} disabled={busy || text.trim() !== ''} aria-describedby={text.trim() !== '' ? 'hand-quick-hint' : undefined}>Compare options</button>
              {/* The list replaces this button while it is open, so the button does not look unavailable beside it. */}
              {!several && <button ref={askButton} type="button" className="quiet" onClick={() => setSeveral(true)} disabled={busy || text.trim() !== ''} aria-describedby={text.trim() !== '' ? 'hand-quick-hint' : undefined}>Ask several questions</button>}
              {text.trim() !== '' && <p id="hand-quick-hint" className="muted">Clear the box first to use this.</p>}
            </div>
          )}
          {!highlight && several && (
            <SeveralQuestions boxText={text} onUse={(instruction) => { onText(instruction); setSeveral(false); area.current?.focus(); }} onStop={() => { returnFocus.current = true; setSeveral(false); }} />
          )}
        </div>
      </form>
      {setup.blocked && <DraftSetup role={setup.role} csrf={csrf} onReady={setup.refresh} kept="Your text stays here." />}
    </section>
  );
}

// finishedRequestMessage says a follow-up was refused because its request is already complete. The server's code is thread_closed.
const finishedRequestMessage = "This request is finished, so it can't take more changes. Start a new request from the notebook.";

// refusalMessage says a refused request in plain words. An invalid request this large is almost always one that is too long.
function refusalMessage(caught: unknown, task: string): string {
  if (caught instanceof NotebookError && caught.code === 'not_ready') return 'Factory is starting up or busy. Nothing was sent, and your text is kept.';
  if (caught instanceof NotebookError && caught.code === 'invalid_request' && caught.message === 'Request is invalid.' && new TextEncoder().encode(task).length >= tooLongBytes) return tooLongMessage;
  if (caught instanceof NotebookError && caught.code === 'thread_closed') return finishedRequestMessage;
  return messageOf(caught);
}

// HandStatus shows where a job handed to an agent stands, and checks again while it is queued or running.
// It takes focus when it appears, so a keyboard user is not left at the top of the page. Once the job has
// settled, the person can send more instructions in the same Thread; the agent starts again from the notebook
// as it is now, and the earlier change waits for review as before.
function HandStatus({ job, setJob, quote, csrf, name, threadID }: { job: JobStatus; setJob: (job: JobStatus) => void; quote: string | null; csrf: string; name: string; threadID: string }) {
  const [sentMore, setSentMore] = useState(false);
  const [more, setMore] = useState('');
  const [sending, setSending] = useState(false);
  const [moreError, setMoreError] = useState('');
  const moreAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    heading.current?.focus();
  }, []);
  useEffect(() => {
    if (job.status !== 'queued' && job.status !== 'running') return;
    let active = true;
    const timer = window.setTimeout(() => {
      jobCall<JobStatus>(`/v1/jobs/${encodeURIComponent(job.id)}`)
        .then((latest) => { if (active) setJob(latest); })
        .catch(() => { if (active) setJob({ ...job }); });
    }, 3000);
    return () => { active = false; window.clearTimeout(timer); };
  }, [job, setJob]);
  const settled = job.status !== 'queued' && job.status !== 'running';
  // The status is read when it changes, such as Working to Ready to review; the heading is read when it opens.
  useAnnounceChange(notebookJobStatus(job).word);
  useAnnounce(moreError, 'assertive');
  async function sendMore(event: FormEvent) {
    event.preventDefault();
    const task = more.trim();
    const body = { repository: name, task };
    const fingerprint = JSON.stringify(body);
    if (!moreAttempt.current || moreAttempt.current.fingerprint !== fingerprint) moreAttempt.current = { fingerprint, key: crypto.randomUUID() };
    const key = moreAttempt.current.key;
    setSending(true);
    setMoreError('');
    try {
      const created = await jobCall<{ job: JobStatus }>(`/v1/threads/${encodeURIComponent(threadID)}/jobs`, 'POST', csrf, body, key);
      moreAttempt.current = null;
      setJob(created.job);
      setSentMore(true);
      setMore('');
    } catch (caught) {
      setMoreError(refusalMessage(caught, task));
    } finally {
      setSending(false);
    }
  }
  return (
    <section className="hand-status" aria-labelledby="hand-status-title">
      <h2 className="sr-only" id="hand-status-title" ref={heading} tabIndex={-1}>Sent to the agent</h2>
      <a href="#threads-title" className="hand-status-link">
        <StatusChip status={notebookJobStatus(job)}/>
        {quote !== null && !sentMore && <span className="sr-only">{' “' + quote + '”'}</span>}
      </a>
      {settled && <details>
        <summary><Icon name="reply" />Send more instructions</summary>
        <form className="notebook-form hand-more" onSubmit={sendMore} aria-labelledby="hand-more-title">
          <h3 id="hand-more-title">Send more instructions on this hand-off</h3>
          <p className="muted">Starts a new run with this notebook and the last result.</p>
          <label htmlFor="hand-more-task">What should the agent do next?</label>
          <textarea id="hand-more-task" className="page-textarea" rows={4} value={more} disabled={sending} aria-invalid={moreError ? true : undefined} onChange={(event) => setMore(event.target.value)} />
          {moreError && <p data-message="error" className="notebook-error">{moreError}</p>}
          <div className="actions">
            <button type="submit" disabled={sending || more.trim() === ''}>{sending ? 'Sending…' : 'Send more instructions'}</button>
          </div>
        </form>
      </details>}
    </section>
  );
}

function PageMenu({ children, label = 'Page options' }: { children: ReactNode; label?: string }) {
  return <MenuButton label={label} className="page-download" menuClassName="download-options">{children}</MenuButton>;
}

// NotebookPage shows one page rendered from Markdown, and edits it in a textarea.
function NotebookPage({ csrf, name, file, setup }: { csrf: string; name: string; file: string; setup: HandSetup }) {
  const [loaded, setLoaded] = useState<PageRead>();
  const [failed, setFailed] = useState('');
  const [mention, setMention] = useState<{ agent: string; remaining: string }>();
  const [formatting, setFormatting] = useState(false);
  const [raw, setRaw] = useState(false);
  const [draft, setDraft] = useState('');
  const [baseHash, setBaseHash] = useState('');
  const [saving, setSaving] = useState(false);
  const [stale, setStale] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [notice, setNotice] = useState(() => carriedNotice);
  const [latest, setLatest] = useState<PageRead>();
  const [offer, setOffer] = useState<string | null>(null);
  const [handing, setHanding] = useState(false);
  const [handText, setHandText] = useState('');
  const [handJob, setHandJob] = useState<JobStatus>();
  const [revision, setRevision] = useState(0);
  // highlight is the text selected on the page now, and handHighlight is the one the open form was started with.
  const [highlight, setHighlight] = useState<Highlight | null>(null);
  const [handHighlight, setHandHighlight] = useState<Highlight | null>(null);
  const [handAgent, setHandAgent] = useState('');
  const [handQuote, setHandQuote] = useState<string | null>(null);
  const [handThread, setHandThread] = useState('');
  const [preview, setPreview] = useState(false);
  const [selection, setSelection] = useState<Highlight | null>(null);
  const pageArea = useRef<HTMLTextAreaElement>(null);
  // pendingSelection is a selection to restore after the draft changes without the browser's undo, such as in a fallback.
  const pendingSelection = useRef<[number, number] | null>(null);
  const [copyNote, setCopyNote] = useState<{ ok: boolean; text: string } | null>(null);
  const [wordBusy, setWordBusy] = useState(false);
  const [wordError, setWordError] = useState('');
  // The preview renders the draft at a lower priority, so typing stays responsive on a long page.
  const previewSource = useDeferredValue(draft);
  const bodyRef = useRef<HTMLElement>(null);
  const toolRef = useRef<HTMLButtonElement>(null);
  // returnFocus is set when the form is cancelled, so focus goes back to the button that opened it.
  const returnFocus = useRef(false);
  // holdRef is set while the person presses the selection action. A tap can clear the selection before its click,
  // so selection changes are ignored until the press ends.
  const holdRef = useRef(false);
  const holdTimer = useRef<number | undefined>(undefined);
  const pagePath = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`;
  const dirty = !!loaded && draft !== loaded.content;
  const title = loaded?.page.title || file;
  // Hide only the repeated Markdown title. Keep its exact spacing in saves and line references.
  const heading = '# ' + title + '\n';
  const savedHeading = loaded?.content.startsWith(heading + '\n') ? heading + '\n' : heading;
  const prefix = !raw && loaded?.content.startsWith(heading) && draft.startsWith(savedHeading) ? savedHeading : '';
  const body = draft.slice(prefix.length);
  // Hand-off text that has not been sent is unsaved text too, so the leave guard covers it.
  const unsaved = dirty || (handing && handText.trim() !== '');
  const key = draftKey(name, file, baseHash);
  const dirtyRef = useRef(false);
  dirtyRef.current = unsaved;

  // The carried notice is shown once, so a later visit does not repeat it.
  useEffect(() => {
    carriedNotice = '';
  }, []);

  useEffect(() => {
    let active = true;
    notebookCall<PageRead>(pagePath)
      .then((value) => {
        if (!active) return;
        // A review can update this page. Never replace text typed while the update loaded.
        if (revision && dirtyRef.current) return;
        setLoaded(value);
        setDraft(value.content);
        setBaseHash(value.page.hash);
        const stored = readDraft(draftKey(name, file, value.page.hash));
        setOffer(stored !== null && stored !== value.content ? stored : null);
      })
      .catch((caught) => {
        if (!active) return;
        if (revision) setSaveError(messageOf(caught));
        else setFailed(messageOf(caught));
      });
    return () => { active = false; };
  }, [pagePath, name, file, revision]);

  // The App checks this before any hash change, so a navigation with unsaved text asks first.
  useEffect(() => {
    unsavedCheck = () => dirtyRef.current;
    return () => { unsavedCheck = null; };
  }, []);

  // While the editor holds unsaved text, the text is kept for this tab and a reload or close asks first.
  // A stored draft the person has not chosen to restore or discard is left alone, so typing cannot overwrite it.
  // Text edited back to match the page clears the stored draft.
  useEffect(() => {
    if (!loaded || !baseHash || offer !== null) return;
    if (dirty) writeDraft(key, draft);
    else clearDraft(key);
  }, [loaded, baseHash, dirty, draft, key, offer]);

  useEffect(() => {
    if (!unsaved) return;
    const warnOnClose = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('beforeunload', warnOnClose);
    return () => window.removeEventListener('beforeunload', warnOnClose);
  }, [unsaved]);

  useEffect(() => {
    if (!preview || handing) {
      setHighlight(null);
      return;
    }
    if (!loaded) return;
    const page: PageFacts = { file, title: loaded.page.title || file, hash: loaded.page.hash };
    const update = () => {
      if (holdRef.current) return;
      const next = readHighlight(bodyRef.current, page);
      setHighlight((previous) => (sameHighlight(previous, next) ? previous : next));
    };
    update();
    document.addEventListener('selectionchange', update);
    return () => document.removeEventListener('selectionchange', update);
  }, [preview, handing, loaded, pagePath, file]);

  // React's onSelect skips some programmatic selections, including setSelectionRange after formatting.
  useEffect(() => {
    const area = pageArea.current;
    if (!area || handing) return;
    const update = () => {
      const selected = area.value.slice(area.selectionStart, area.selectionEnd);
      const text = selected.trim();
      if (!text) {
        setSelection(null);
        return;
      }
      const start = (prefix + area.value.slice(0, area.selectionStart + selected.indexOf(text))).split('\n').length;
      const next = { text, file, title, hash: baseHash, start, end: start + text.split('\n').length - 1 };
      setSelection(current => sameHighlight(current, next) ? current : next);
    };
    area.addEventListener('select', update);
    area.addEventListener('selectionchange', update);
    return () => {
      area.removeEventListener('select', update);
      area.removeEventListener('selectionchange', update);
    };
  }, [loaded, handing, prefix, file, title, baseHash]);

  // A new highlight is announced once. The reference only changes for a different selection, so repeated
  // selectionchange events with the same words do not announce again.
  useEffect(() => {
    if (highlight || selection) announce(selectionAnnounced);
  }, [highlight, selection]);

  // Focus returns to the button that opened the form once it closes after a cancel.
  useEffect(() => {
    if (!handing && returnFocus.current) {
      returnFocus.current = false;
      toolRef.current?.focus();
    }
  }, [handing]);

  // A formatting edit that could not use the browser's undo sets the draft, then the selection is put back here.
  useEffect(() => {
    const selection = pendingSelection.current;
    if (!selection || !pageArea.current) return;
    pendingSelection.current = null;
    pageArea.current.setSelectionRange(selection[0], selection[1]);
  }, [draft]);

  // A pending hold timer is dropped when the page leaves the screen, so it never sets state after unmount.
  useEffect(() => () => window.clearTimeout(holdTimer.current), []);

  async function cancelHanding() {
    if (handText.trim() !== '' && !(await confirmLayer({ title: 'Discard your text?', body: discardWarning, action: 'Discard', danger: true }))) return;
    returnFocus.current = true;
    setHanding(false);
    setMention(undefined);
    setHandText('');
    setHandHighlight(null);
  }

  // holdSelection keeps the selection action mounted while it is pressed. When the press ends, the selection is
  // read again after a short pause, so a selection that was cleared by the press goes away.
  function holdSelection() {
    holdRef.current = true;
    const release = () => {
      window.clearTimeout(holdTimer.current);
      holdTimer.current = window.setTimeout(() => {
        holdRef.current = false;
        if (!loaded) return;
        const page: PageFacts = { file, title: loaded.page.title || file, hash: loaded.page.hash };
        setHighlight((previous) => {
          const next = readHighlight(bodyRef.current, page);
          return sameHighlight(previous, next) ? previous : next;
        });
      }, 400);
    };
    window.addEventListener('pointerup', release, { once: true });
    window.addEventListener('pointercancel', release, { once: true });
  }

  // startHighlightHandOff opens the form for the highlight the person selected, and keeps it for the whole form.
  function startHighlightHandOff() {
    holdRef.current = false;
    setHandHighlight(highlight || selection);
    setHanding(true);
  }

  // clearHighlight drops the selection and returns the open form to a whole-page hand-off. Its text is kept.
  function clearHighlight() {
    window.getSelection()?.removeAllRanges();
    setHandHighlight(null);
  }

  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && !loaded && 'Loading page', 'polite', 1000);
  useAnnounce(notice);
  useAnnounce(wordBusy && 'Preparing the Word file', 'polite', 1000);
  useAnnounce(wordError, 'assertive');
  useAnnounce(saveError, 'assertive');
  if (failed) {
    return (
      <section className="notebook-page" aria-labelledby="notebook-page-title">
        <p><IconLink icon="back" label="Back to pages" href={notebookHref(name)} /></p>
        <h1 id="notebook-page-title">Page</h1>
        <p data-message="error" className="notebook-error">{failed}</p>
      </section>
    );
  }
  if (!loaded) return <p className="muted" data-message="note">Loading page…</p>;

  // applyFormat runs one toolbar action on the editor's selection. The change goes through the browser's insertText
  // command where it works, so Undo reverts it. Where it does not, the draft is set directly.
  function applyFormat(action: FormatAction) {
    const area = pageArea.current;
    if (!area || area.readOnly) return;
    const edit = formatPage(area.value, area.selectionStart, area.selectionEnd, action);
    const next = area.value.slice(0, edit.from) + edit.insert + area.value.slice(edit.to);
    area.focus();
    if (next === area.value) {
      area.setSelectionRange(edit.selectStart, edit.selectEnd);
      return;
    }
    area.setSelectionRange(edit.from, edit.to);
    const inserted = document.execCommand('insertText', false, edit.insert);
    if (inserted && area.value === next) {
      area.setSelectionRange(edit.selectStart, edit.selectEnd);
      setDraft(prefix + next);
      return;
    }
    pendingSelection.current = [edit.selectStart, edit.selectEnd];
    setDraft(prefix + next);
  }

  // downloadWord saves the saved page as a Word file, which Factory makes from the page's Markdown.
  async function downloadWord() {
    setWordBusy(true);
    setWordError('');
    try {
      const { blob, fileName } = await notebookWord(name, file);
      saveFile(blob, fileName);
    } catch (caught) {
      setWordError(caught instanceof NotebookError && caught.message ? caught.message : downloadFailure);
    } finally {
      setWordBusy(false);
    }
  }

  // downloadTable saves one table of the saved page as <page>-table-<n>.csv, made in the browser from the cells shown.
  function downloadTable(table: HTMLTableElement, number: number) {
    saveFile(new Blob([tableCsv(table)], { type: 'text/csv;charset=utf-8' }), `${file.replace(/\.md$/, '')}-table-${number}.csv`);
  }

  // copyPage puts the rendered page on the clipboard as HTML, with plain text as the fallback, so Word and
  // Google Docs keep the headings, bold text, lists and tables.
  async function copyPage() {
    const body = bodyRef.current;
    if (!body) return;
    const title = loaded!.page.title || loaded!.page.file;
    try {
      if (typeof ClipboardItem === 'undefined' || !navigator.clipboard?.write) throw new Error('clipboard unavailable');
      const wrapper = document.createElement('div');
      const heading = document.createElement('h1');
      heading.textContent = title;
      wrapper.append(heading, ...Array.from(body.childNodes, (node) => node.cloneNode(true)));
      // The sideways-scroll cue under a wide table is screen help, not page text.
      // The Download as CSV button under each table is screen help too.
      wrapper.querySelectorAll('.markdown-table-cue, .markdown-table-tools').forEach((cue) => cue.remove());
      const cues = new Set(Array.from(body.querySelectorAll('.markdown-table-cue, .markdown-table-tools'), (cue) => cue.textContent ?? ''));
      const text = body.innerText.split('\n').filter((line) => !cues.has(line)).join('\n');
      const html = new Blob([wrapper.innerHTML], { type: 'text/html' });
      const plain = new Blob([`${title}\n\n${text}`], { type: 'text/plain' });
      await navigator.clipboard.write([new ClipboardItem({ 'text/html': html, 'text/plain': plain })]);
      setCopyNote({ ok: true, text: 'Copied. Paste it into Word or Google Docs.' });
      announce('Copied');
    } catch {
      setCopyNote({ ok: false, text: "This browser won't let Factory copy the page. Select the text on the page and copy it instead." });
      announce("This browser won't let Factory copy the page. Select the text on the page and copy it instead.", 'assertive');
    }
  }

  function offerMention(area: HTMLTextAreaElement) {
    const end = area.selectionEnd;
    if (area.selectionStart !== end || (end < body.length && body[end] !== '\n')) return false;
    const start = body.lastIndexOf('\n', end - 1) + 1;
    const line = body.slice(start, end);
    if (!line.startsWith('@')) return false;
    const command = line.slice(1).toLowerCase();
    for (const agent of setup.agents ?? []) {
      for (const alias of [agent.label, agent.name]) {
        if (!alias || !(command === alias.toLowerCase() || command.startsWith(alias.toLowerCase() + ' '))) continue;
        const remaining = prefix + body.slice(0, start) + body.slice(end + 1);
        setMention({ agent: agent.name, remaining });
        setHandText(line.slice(alias.length + 1).trim());
        setHanding(true);
        return true;
      }
    }
    return false;
  }

  function restoreOffer() {
    if (offer === null) return;
    setDraft(offer);
    setOffer(null);
    setSaveError('');
    setNotice('');
  }

  function discardOffer() {
    clearDraft(key);
    setOffer(null);
  }

  async function cancelEditing() {
    if (dirty && !(await confirmLayer({ title: 'Discard your edits?', body: discardWarning, action: 'Discard', danger: true }))) return;
    clearDraft(key);
    setDraft(loaded!.content);
    setStale(false);
    setSaveError('');
    setLatest(undefined);
  }

  async function save() {
    if (saving || !dirty || handing) return;
    setSaving(true);
    setSaveError('');
    setNotice('');
    try {
      const value = await notebookCall<{ page: PageInfo }>(pagePath, 'PUT', csrf, { content: draft, base_hash: baseHash });
      clearDraft(key);
      setLoaded({ page: value.page, content: draft });
      setBaseHash(value.page.hash);
      setStale(false);
      setLatest(undefined);
      setNotice('Saved.');
    } catch (caught) {
      const isStale = caught instanceof NotebookError && caught.code === 'page_changed';
      setStale(isStale);
      setSaveError(isStale ? staleMessage : messageOf(caught));
    } finally {
      setSaving(false);
    }
  }

  // reload fetches the newest version. It appears below the editor, and the person's text stays in the editor.
  async function reload() {
    setSaveError('');
    try {
      const value = await notebookCall<PageRead>(pagePath);
      setLatest(value);
      setBaseHash(value.page.hash);
      setStale(false);
      setNotice('Reloaded. The newest version is shown under the editor. Your text is still in the editor.');
    } catch (caught) {
      setSaveError(messageOf(caught));
    }
  }

  const live = handJob?.status === 'running' || handJob?.status === 'queued';
  const agent = live && handAgent ? handAgent : setup.agents?.length === 1 ? setup.agents[0].label : 'Agent';
  return (
    <section className={`notebook-page page-view writing-page${preview ? ' with-preview' : ''}`} aria-labelledby="notebook-page-title">
      <div className="page-tools">
        <IconLink icon="back" label="Back to pages" href={notebookHref(name)} />
        <h1 id="notebook-page-title">{title}</h1>
        {dirty && <IconButton icon="save" label="Save" title="Save" aria-keyshortcuts="Control+S Meta+S" disabled={saving || handing} onClick={() => void save()} />}
        <PageMenu>
          <button type="button" onClick={() => saveFile(new Blob([loaded.content], { type: 'text/markdown;charset=utf-8' }), file)}><Icon name="download" />Markdown (.md)</button>
          <button type="button" disabled={wordBusy} onClick={() => void downloadWord()}><Icon name="download" />{wordBusy ? 'Preparing the Word file…' : 'Word (.docx)'}</button>
          <a href={historyHref(name, file)}><Icon name="history" />History</a>
          <button type="button" onClick={() => void copyPage()}><Icon name="copy" />Copy formatted text</button>
          <button type="button" title="To make a PDF, choose Save as PDF as the destination in the print dialog." aria-description="To make a PDF, choose Save as PDF as the destination in the print dialog." onClick={() => window.print()}><Icon name="print" />Print or save as PDF</button>
          <button type="button" aria-pressed={preview} onClick={() => { setPreview(!preview); setSelection(null); }}><Icon name="expand" />{preview ? 'Write' : 'Preview'}</button>
          <button type="button" aria-pressed={formatting} onClick={() => setFormatting(!formatting)}><Icon name="code" />Formatting</button>
          {(prefix || raw) && <button type="button" onClick={() => { setRaw(!raw); setSelection(null); }}><Icon name="edit" />{raw ? 'Hide repeated title' : 'Edit Markdown title'}</button>}
          {dirty && <button type="button" disabled={saving || handing} onClick={() => void cancelEditing()}><Icon name="trash" />Discard edits</button>}
        </PageMenu>
        <IconButton icon="assign" label="Assign" title={`Assign to ${agent}`} className={live ? 'page-agent live' : 'page-agent'} ref={toolRef} disabled={saving || handing} aria-expanded={handing} onClick={() => setHanding(true)}>
          <AgentChip name={agent} avatarOnly />
        </IconButton>
        {handing && <HandToAgent csrf={csrf} name={name} text={handText} onText={setHandText} onCancel={() => void cancelHanding()}
          onClear={clearHighlight} highlight={handHighlight} setup={setup} initialAgent={mention?.agent || ''}
          unsaved={(mention?.remaining ?? draft) !== loaded.content}
          onSent={(threadID, job, agentLabel, quote) => {
            setHandAgent(agentLabel === 'the agent' ? 'Agent' : agentLabel);
            if (mention) setDraft(mention.remaining);
            setMention(undefined);
            setHandThread(threadID);
            setHandJob(job);
            setHandQuote(quote);
            setHanding(false);
            setHandText('');
            setHandHighlight(null);
            setSelection(null);
          }} />}
      </div>
      <h1 className="print-title">{title}</h1>
      {highlight && !handing && <div className="selection-action" role="region" aria-label="Selected text">
        <p className="selection-words" aria-hidden="true">{shortened(highlight.text, 60)}</p>
        <button type="button" onMouseDown={event => event.preventDefault()} onPointerDown={holdSelection} onClick={startHighlightHandOff}>Hand this to an agent</button>
      </div>}
      {handJob && <HandStatus key={handThread} job={handJob} setJob={setHandJob} quote={handQuote} csrf={csrf} name={name} threadID={handThread} />}
      {handJob?.status === 'succeeded' && <NotebookReview key={handJob.id} name={name} jobID={handJob.id} csrf={csrf} level={2} threadID={handThread} onUpdate={() => setRevision(n => n + 1)} />}
      {notice && <p data-message="note" className="notebook-status">{notice}</p>}
      {offer !== null && (
        <section className="draft-offer" aria-label="Unsaved text from earlier">
          <p>You have unsaved text from earlier. Restore it to edit it, or discard it.</p>
          <div className="actions">
            <button type="button" onClick={restoreOffer}>Restore it</button>
            <button type="button" className="secondary" onClick={discardOffer}>Discard it</button>
          </div>
        </section>
      )}
      {wordBusy && <p data-message="note" className="notebook-status">Preparing the Word file…</p>}
      {wordError && <p data-message="error" className="notebook-error">{wordError}</p>}
      {copyNote && <p data-message={copyNote.ok ? 'note' : 'error'} className={copyNote.ok ? 'notebook-status' : 'notebook-error'}>{copyNote.text}</p>}
      {saveError && <p data-message="error" className="notebook-error">{saveError}</p>}
      {stale && <button type="button" className="secondary" onClick={() => void reload()}>Reload</button>}
      <div className="page-editor-panes" data-view={preview && !handing ? 'preview' : 'write'}>
        <div className="page-editor">
          <label className="sr-only" htmlFor="page-text">Page text</label>
          <p id="page-text-hint" className="sr-only">Select text to format it. Add a date like @2026-12-18, or a date and time like @2026-12-18 14:30, to a line to see it on This week.</p>
          <textarea id="page-text" ref={pageArea} autoFocus className="page-textarea" aria-describedby="page-text-hint"
            value={body} rows={18} readOnly={saving || handing || offer !== null}
            onChange={event => { setDraft(prefix + event.target.value); setSelection(null); setNotice(''); }}
            onKeyDown={event => {
              // While the text is read-only, Ctrl/Cmd+S still must not open the browser's own Save page dialog.
              if (event.currentTarget.readOnly && (event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') event.preventDefault();
              if (event.currentTarget.readOnly || event.nativeEvent.isComposing || event.shiftKey || event.altKey) return;
              if (!(event.ctrlKey || event.metaKey)) {
                if (event.key === 'Enter' && offerMention(event.currentTarget)) event.preventDefault();
                return;
              }
              const key = event.key.toLowerCase();
              if (key === 's') {
                event.preventDefault();
                void save();
              } else if (key === 'b' || key === 'i') {
                event.preventDefault();
                applyFormat(key === 'b' ? 'bold' : 'italic');
              }
            }} />
          {!handing && !offer && (selection || formatting) && (
            <div className="page-format" role="group" aria-label="Formatting" aria-controls="page-text">
              <button type="button" className="secondary page-format-button" disabled={saving} onClick={() => applyFormat('heading')}>Heading</button>
              <button type="button" className="secondary page-format-button" disabled={saving} aria-keyshortcuts="Control+B Meta+B" onClick={() => applyFormat('bold')}>Bold</button>
              <button type="button" className="secondary page-format-button" disabled={saving} aria-keyshortcuts="Control+I Meta+I" onClick={() => applyFormat('italic')}>Italic</button>
              <button type="button" className="secondary page-format-button" disabled={saving} onClick={() => applyFormat('bullet')}>Bulleted list</button>
              <button type="button" className="secondary page-format-button" disabled={saving} onClick={() => applyFormat('numbered')}>Numbered list</button>
              <button type="button" className="secondary page-format-button" disabled={saving} onClick={() => applyFormat('checklist')}>Checklist item</button>
              <button type="button" className="secondary page-format-button" disabled={saving} onClick={() => applyFormat('link')}>Link</button>
              {selection && <button type="button" onClick={startHighlightHandOff}>Hand this to an agent</button>}
            </div>
          )}
        </div>
        <section className="page-preview" aria-label="Preview">
          <article className="page-body" aria-label="Page" ref={bodyRef}>
            <PageBoundary>
              <Markdown source={previewSource} shift={1} skipTitle={loaded.page.title} tableDownload={downloadTable} />
            </PageBoundary>
          </article>
        </section>
      </div>
      {latest && (
        <section className="latest-version" aria-label="Latest version">
          <h2>Latest version</h2>
          <div className="page-body">
            <PageBoundary>
              <Markdown source={latest.content} shift={1} />
            </PageBoundary>
          </div>
        </section>
      )}
    </section>
  );
}

// The review of an agent's result. It shows what the agent changed in the notebook as readable text, then offers
// Keep, Discard and Restore the version before this. The server authorizes each review and action.
type ReviewRegion = { before_start: number; before_end: number; after_start: number; after_end: number; before: string; after: string };
type ReviewPage = { path: string; title: string; status: string; problem?: string; regions: ReviewRegion[] };
type ReviewResult = RunDetails & { checks_skipped?: boolean; kept: boolean; pages: ReviewPage[]; truncated: boolean; truncated_reason?: string; combined?: { request: string }; combine_job?: string; sources?: string[] };
// Keep, Discard and Restore each send one request. Combine starts an agent job; the three choices settle the result by hand.
type ReviewAction = 'keep' | 'keep-rest' | 'discard' | 'restore' | 'combine' | 'mine' | 'factory' | 'both';
type ReviewOutcome = '' | 'kept' | 'discarded' | 'restored' | 'settled' | 'superseded';
type ReviewLoad = '' | 'missing' | 'failed';
type ChoiceAction = 'mine' | 'factory' | 'both';

const reviewActionPaths: Record<'keep' | 'discard' | 'restore', string> = { keep: 'keep', discard: 'discard', restore: 'restore-before' };
const combineStarting = "Combining your changes with Factory's…";
const combineWords = "An agent will read your page and Factory's changes and write one page for you to review. Nothing is kept until you say so.";
const combinedWords = "This combines your changes with Factory's.";
const combineLimitWords = 'Factory has tried to combine these twice.';
const combineFailedWords = "Factory couldn't combine these pages. Choose what to keep:";
const combiningLeaveWords = "You'll see the combined page here when it's ready. You can leave this page.";
const choiceNotices: Record<ChoiceAction, string> = {
  mine: "Kept your pages. Factory's changes are not in your notebook.",
  factory: "Kept. Factory's version of the pages you both changed is now in your notebook.",
  both: "Kept both versions. Each page you both changed has your text, then Factory's.",
};
const choiceLines: Record<ChoiceAction | 'discard', string> = {
  mine: "Keep your pages as they are. Factory's changes are not kept, and this review closes.",
  factory: "Use Factory's version of each page you both changed. Your text on those pages is replaced.",
  both: "Keep your text and Factory's text on each page you both changed, one under the other.",
  discard: "Drop Factory's changes without keeping them. This can't be undone.",
};
const choiceLabels: Record<ChoiceAction, string> = { mine: 'Keep mine', factory: "Use Factory's", both: 'Keep both' };
const choiceAsks: Record<ChoiceAction, string> = {
  mine: "Keep your pages as they are? Factory's changes will not be kept, and this review closes.",
  factory: "Use Factory's version of each page you both changed? Your text on those pages is replaced, and it stays in each page's History. Other changes are kept.",
  both: "Keep both versions on each page you both changed? Your text stays, with Factory's text below a divider. Other changes are kept.",
};
const choiceYes: Record<ChoiceAction, string> = { mine: 'Yes, keep mine', factory: "Yes, use Factory's", both: 'Yes, keep both' };
const reviewStatusWords: Record<string, string> = { added: 'New page', changed: 'Changed', removed: 'Removed' };
const reviewCannotKeep = "Can't keep";
const reviewLeftOut = 'Left out';
const reviewWillBeLeftOut = 'Will be left out';
// cannotKeepWords summarises the changes Factory cannot keep, above Discard, when no page of the result can be kept.
// The server would refuse any Keep, so Keep is not offered.
const cannotKeepWords = (left: ReviewPage[]) => `${changeCount(left)} can't be kept, so this result can't be kept. Discard these changes, then hand the work to an agent again.`;
// cannotKeepSomeWords is the summary when some pages can be kept: it names the pages and files that will be left out.
const cannotKeepSomeWords = (left: ReviewPage[], keepable: number) => `${changeCount(left)} can't be kept (${nameList(left.map(pageTitleOf))}), so ${left.length === 1 ? 'it will' : 'they will'} be left out if you keep the rest. The other ${pageCount(keepable)} can be kept.`;
// keepSomeAsk is the question before Keep of the pages that can be kept, and what happens to the rest.
const keepSomeAsk = (keepable: number, left: ReviewPage[]) => `Keep the ${pageCount(keepable)} that can be kept? ${nameList(left.map(pageTitleOf))} ${left.length === 1 ? "can't be kept, so it is" : "can't be kept, so they are"} left out and not changed. You can restore the version before this from History.`;
// keptSomeWords says what a partial Keep kept and what it left out.
const keptSomeWords = (keepable: number, left: ReviewPage[]) => `Kept ${pageCount(keepable)}. ${nameList(left.map(pageTitleOf))} ${left.length === 1 ? "was" : "were"} left out, so ${left.length === 1 ? "it is" : "they are"} not in your notebook.`;
// notebookPagePath mirrors the server's page rule: a flat page file under pages/ with a name the server accepts. Any
// other changed file is outside the notebook's pages, so it is named by its path rather than a page title.
const notebookPagePath = /^pages\/(?!id_)[a-z0-9][a-z0-9._-]{0,79}\.md$/;
const isOutsidePages = (page: ReviewPage) => !notebookPagePath.test(page.path) || /\.env|\.pem|\.npmrc/.test(page.path);
const pageTitleOf = (page: ReviewPage) => (isOutsidePages(page) ? page.path : page.title || pageFile(page.path));
// changeCount counts changed pages and files outside the pages apart, such as "2 pages and 1 file".
function changeCount(changes: ReviewPage[]): string {
  const files = changes.filter(isOutsidePages).length;
  const pages = changes.length - files;
  const fileWords = files === 1 ? '1 file' : `${files} files`;
  return files === 0 ? pageCount(pages) : pages === 0 ? fileWords : `${pageCount(pages)} and ${fileWords}`;
}
const outsideLeftOutWords = "This file is outside the notebook's pages, so Factory can't keep it. It will be left out if you keep the rest.";
// leftOutWords is the sentence shown for a change that will be left out when the rest can be kept: the reason, then
// what happens. A page's reason is the server's problem without its next step.
const leftOutWords = (page: ReviewPage) => (isOutsidePages(page) ? outsideLeftOutWords : `${(page.problem ?? '').split('. Discard these changes')[0]}. It will be left out if you keep the rest.`);
// reviewSummaryWords says in one sentence what the result would do to the notebook, so the person knows what
// Keep means before reading each page's Before and After text. Long name lists end with "and N more".
const summaryVerbs: [string, string][] = [['added', 'adds'], ['changed', 'changes'], ['removed', 'removes']];
function pageCount(count: number): string {
  return count === 1 ? '1 page' : `${count} pages`;
}
function nameList(names: string[]): string {
  const shown = names.length > 3 ? [...names.slice(0, 3), `${names.length - 3} more`] : names;
  return shown.length === 1 ? shown[0] : `${shown.slice(0, -1).join(', ')} and ${shown[shown.length - 1]}`;
}
function reviewSummaryWords(pages: ReviewPage[]): string {
  const parts = summaryVerbs.flatMap(([status, verb]) => {
    const group = pages.filter((page) => (reviewStatusWords[page.status] ? page.status : 'changed') === status);
    return group.length ? [`${verb} ${changeCount(group)} (${nameList(group.map(pageTitleOf))})`] : [];
  });
  return `This result ${nameList(parts)}.`;
}
const reviewLoadFailure = "Factory couldn't load this review. Try again.";
const reviewActionFailure = "Factory couldn't finish that. Try again.";
const reviewMissingWords = 'This result is no longer saved. It may have been discarded.';
const reviewKeptHelp = 'You kept these changes. You can restore the version before this from here or from History.';
const reviewRestoreHelp = 'This puts the changed pages back the way they were before you kept them.';
const keepWords = 'Keep these changes in your notebook. You can restore the version before this from History.';
const discardWords = "Discard these changes? This can't be undone.";
const restoreWords = "Restore the version before this? The pages this result changed go back to how they were before it was kept. The newer text stays in each page's History.";
const keptWords = 'Kept. These changes are now in your notebook.';
const keptStateWords = 'These changes are in your notebook.';
const notKeptStateWords = 'These changes are not in your notebook.';
const restoredStateWords = 'The pages show the versions from before this was kept.';
const discardedWords = 'Discarded. These changes are not in your notebook.';
const restoredWords = "Restored. The pages show the versions from before this was kept. The newer text is still in each page's History.";
const clashLead = "Your pages changed while Factory was working, so these changes can't be kept as they are. Combine them into one page you can review, or discard Factory's changes.";
const staleWords = 'These pages changed after this was kept, so nothing was restored. Open History on each page to choose a version:';

// namesFile reports whether text names file on its own, not as part of a longer name such as data.md for a.md.
function namesFile(text: string, file: string): boolean {
  for (let at = text.indexOf(file); at >= 0; at = text.indexOf(file, at + 1)) {
    const before = text[at - 1] ?? '';
    const after = text[at + file.length] ?? '';
    if (!/[A-Za-z0-9_.-]/.test(before) && !/[A-Za-z0-9_-]/.test(after)) return true;
  }
  return false;
}

// sourcePlaces lists the page or section given right after each place text names file, such as "p. 4" in
// "(Survey 2026.pdf, p. 4)", once each and in the order they appear.
const sourcePlacePattern = /^[`*_]*\s*[,:]?\s*((?:pp?\.|pages?|sections?|sec\.|§|slides?|rows?|tables?|chapters?|ch\.)\s*\d[\dA-Za-z.]*(?:\s*[-–]\s*\d[\dA-Za-z.]*)?)/i;
function sourcePlaces(text: string, file: string): string[] {
  const places: string[] = [];
  for (let at = text.indexOf(file); at >= 0; at = text.indexOf(file, at + 1)) {
    const before = text[at - 1] ?? '';
    const after = text[at + file.length] ?? '';
    if (/[A-Za-z0-9_.-]/.test(before) || /[A-Za-z0-9_-]/.test(after)) continue;
    const place = sourcePlacePattern.exec(text.slice(at + file.length, at + file.length + 40))?.[1].replace(/\s+/g, ' ').replace(/\.$/, '');
    if (place && !places.includes(place)) places.push(place);
  }
  return places;
}

const maxShownPlaces = 8;
const maxShownUnsourced = 20;
const maxUnsourcedLine = 160;

// sourceWords says whether the changed text names file, and which pages or sections it gives for it.
function sourceWords(text: string, file: string): string {
  if (!namesFile(text, file)) return '(not named in these changes)';
  const places = sourcePlaces(text, file);
  if (places.length === 0) return '(named in these changes, with no page or section)';
  const shown = places.slice(0, maxShownPlaces).join(', ');
  const more = places.length > maxShownPlaces ? `, and ${places.length - maxShownPlaces} more` : '';
  return `(named in these changes: ${shown}${more})`;
}

// unsourcedLines lists the added lines that state a number but name none of the given files and no web link. These are
// the facts a person should check before relying on them. Headings, table rules, code and date markers are left out.
function unsourcedLines(pages: ReviewPage[], sources: string[]): string[] {
  const lines: string[] = [];
  for (const page of pages) {
    for (const region of page.regions) {
      const earlier = new Set(region.before.split('\n').map((line) => line.trim()));
      let fenced = false;
      for (const raw of region.after.split('\n')) {
        const line = raw.trim();
        if (/^(```|~~~)/.test(line)) {
          fenced = !fenced;
          continue;
        }
        if (fenced || line === '' || earlier.has(line) || line.startsWith('#')) continue;
        if (/^\|?\s*:?-{3,}/.test(line)) continue;
        if (!/\d/.test(line.replace(/^(?:[-*+]|\d+[.)])\s+/, '').replace(/@\d{4}-\d{2}-\d{2}/g, ''))) continue;
        if (/https?:\/\//i.test(line) || sources.some((file) => namesFile(line, file))) continue;
        const shown = line.startsWith('|') ? line.replace(/^\||\|$/g, '').split('|').map((cell) => cell.trim()).join(' · ') : line;
        if (!lines.includes(shown)) lines.push(shown);
      }
    }
  }
  return lines;
}

// ReviewSources names the source files the hand-off gave the agent, says whether the changed text names each one and
// with which pages or sections, and lists added lines with numbers that name no source.
function ReviewSources({ sources, pages }: { sources: string[]; pages: ReviewPage[] }) {
  const after = pages.flatMap((page) => page.regions.map((region) => region.after)).join('\n');
  const unsourced = unsourcedLines(pages, sources);
  return (
    <div className="review-sources">
      <p className="review-caption">Sources you gave the agent:</p>
      <ul aria-label="Sources you gave the agent">
        {sources.map((file) => (
          <li key={file}>
            <span className="hand-source-name">{file}</span>{' '}
            <span className="muted">{sourceWords(after, file)}</span>
          </li>
        ))}
      </ul>
      <p className="muted">Named means the file name appears in the changed text. A page or section is shown when the agent wrote one right after the name, such as (paper.pdf, p. 4).</p>
      {unsourced.length === 0 ? (
        <p className="muted">Every checked added line with a number names one of these files or a web link.</p>
      ) : (
        <details className="review-unsourced">
          <summary>{unsourced.length === 1 ? '1 added line with a number names no source' : `${unsourced.length} added lines with numbers name no source`}</summary>
          <p className="muted">These lines name none of your files and no web link. Check them before you rely on them.</p>
          <ul aria-label="Added lines with no source">
            {unsourced.slice(0, maxShownUnsourced).map((line) => (
              <li key={line}>{line.length > maxUnsourcedLine ? `${line.slice(0, maxUnsourcedLine)}…` : line}</li>
            ))}
          </ul>
          {unsourced.length > maxShownUnsourced && <p className="muted">{`And ${unsourced.length - maxShownUnsourced} more.`}</p>}
        </details>
      )}
    </div>
  );
}

// pageFile is the page's file name, such as plan.md, from a path such as pages/plan.md.
function pageFile(path: string): string {
  return path.replace(/^pages\//, '');
}

// ReviewRegionBlocks shows one changed place in a page. The text is shown with the bounded Markdown renderer, so a
// heading or list reads as one, and a region that starts or ends inside a list or code block still shows its text.
// Its labels are words, so colour is not the only cue.
function ReviewRegionBlocks({ region }: { region: ReviewRegion }) {
  const added = region.before === '';
  const removed = region.after === '';
  return (
    <div className="review-region">
      {!added && (
        <div className="review-block">
          <p className="review-label">Before</p>
          <div className="review-text"><Markdown source={region.before.trimEnd()} shift={3} /></div>
        </div>
      )}
      {!removed && (
        <div className="review-block review-after">
          <p className="review-label">{added ? 'Added' : 'After'}</p>
          <div className="review-text"><Markdown source={region.after.trimEnd()} shift={3} /></div>
        </div>
      )}
    </div>
  );
}

// NotebookReview shows one agent result. Level 1 stands alone, level 2 sits below the page title and level 3 is inside a request.
export function NotebookReview({ name, jobID, csrf, level, standalone = false, threadID = '', onUpdate }: { name: string; jobID: string; csrf: string; level: 1 | 2 | 3; standalone?: boolean; threadID?: string; onUpdate?: () => void }) {
  const [review, setReview] = useState<ReviewResult>();
  const [loadError, setLoadError] = useState<ReviewLoad>('');
  const [loadAttempt, setLoadAttempt] = useState(0);
  const [pending, setPending] = useState<ReviewAction | ''>('');
  const [busy, setBusy] = useState(false);
  const [outcome, setOutcome] = useState<ReviewOutcome>('');
  const [error, setError] = useState('');
  const [clash, setClash] = useState<string[]>();
  const [stale, setStale] = useState<string[]>();
  const [released, setReleased] = useState(false);
  const [limited, setLimited] = useState(false);
  // A result settled another way stays open with only Discard, so the person can still remove the saved copy.
  const [elsewhere, setElsewhere] = useState(false);
  const [combineJob, setCombineJob] = useState<JobStatus>();
  const [settled, setSettled] = useState(0);
  // Ask for changes sends more instructions on the result's Thread. The thread id comes from the page when it is known,
  // and otherwise from the Working on list, which names the Thread of each hand-off whose changes wait for review.
  const [askOpen, setAskOpen] = useState(false);
  const [changes, setChanges] = useState('');
  const [sendingChanges, setSendingChanges] = useState(false);
  const [changesError, setChangesError] = useState('');
  const [changesSent, setChangesSent] = useState(false);
  const [lookedUpThread, setLookedUpThread] = useState('');
  const changeAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const changesField = useRef<HTMLTextAreaElement>(null);
  const inFlight = useRef(false);
  // An Idempotency-Key is kept until its request is answered, so a retry after a lost reply does not run twice.
  const keys = useRef<Partial<Record<ReviewAction, string>>>({});
  const sectionRef = useRef<HTMLElement>(null);
  const resultPath = `/${encodeURIComponent(name)}/results/${encodeURIComponent(jobID)}`;
  const headingID = `review-heading-${jobID}`;
  // An action's result shows in place, as this review's toast; once it ends, the state line and its Undo chip show.
  const resultScope = `review:${jobID}`;
  const toastLive = useToastLive(resultScope);
  const Heading = level === 1 ? 'h1' : level === 2 ? 'h2' : 'h3';
  const Subheading = level === 1 ? 'h2' : level === 2 ? 'h3' : 'h4';

  const askable = !!review && outcome === '' && !review.kept && !released && !elsewhere;
  useEffect(() => {
    if (!askable || threadID) return;
    let active = true;
    notebookCall<{ hand_offs: WorkingHandOff[] }>('/working')
      .then((value) => { if (active) setLookedUpThread(value.hand_offs.find((item) => item.notebook === name && item.job_id === jobID)?.thread_id ?? ''); })
      .catch(() => undefined);
    return () => { active = false; };
  }, [askable, threadID, name, jobID]);
  // The field takes focus when the form opens, so a keyboard user can start typing at once.
  useEffect(() => {
    if (!askOpen) return;
    changesField.current?.focus();
    if (standalone && window.matchMedia('(max-width: 640px)').matches) changesField.current?.form?.scrollIntoView({ block: 'nearest' });
  }, [askOpen, standalone]);

  useEffect(() => {
    let active = true;
    notebookCall<ReviewResult>(resultPath)
      .then((value) => {
        if (!active) return;
        setReview({ ...value, pages: value.pages ?? [] });
        // A combine still running from an earlier visit is shown again, so a reload does not offer the clash afresh.
        if (value.combine_job) {
          jobCall<JobStatus>(`/v1/jobs/${encodeURIComponent(value.combine_job)}`)
            .then((job) => { if (active) setCombineJob(job); })
            .catch(() => undefined);
        }
      })
      .catch((caught) => {
        if (!active) return;
        setLoadError(caught instanceof NotebookError && caught.code === 'not_found' ? 'missing' : 'failed');
      });
    return () => { active = false; };
  }, [resultPath, loadAttempt]);

  // Moving focus keeps keyboard and screen reader users on what changed: a confirm panel takes focus when it opens,
  // and the message an action leaves takes focus once the action has settled.
  // Cancel hands focus back to the action button that opened the confirm panel.
  const cancelledFrom = useRef('');
  const cancel = () => { cancelledFrom.current = pending; setPending(''); };
  useEffect(() => {
    if (pending) {
      const confirm = sectionRef.current?.querySelector<HTMLElement>('[data-confirm]');
      confirm?.focus();
      if (standalone && window.matchMedia('(max-width: 640px)').matches) confirm?.closest('.review-confirm')?.scrollIntoView({ block: 'nearest' });
    } else if (cancelledFrom.current) sectionRef.current?.querySelector<HTMLElement>(`[data-action="${cancelledFrom.current}"]`)?.focus();
    cancelledFrom.current = '';
  }, [pending, standalone]);
  useEffect(() => {
    if (settled) (sectionRef.current?.querySelector<HTMLElement>('[data-message="error"][data-outcome]') ?? sectionRef.current?.querySelector<HTMLElement>('[data-outcome]'))?.focus();
  }, [settled]);

  // A combine job is checked again while it is queued or running, with the same delay as a hand-off's status.
  useEffect(() => {
    if (!combineJob || (combineJob.status !== 'queued' && combineJob.status !== 'running')) return;
    let active = true;
    const timer = window.setTimeout(() => {
      jobCall<JobStatus>(`/v1/jobs/${encodeURIComponent(combineJob.id)}`)
        .then((latest) => { if (active) setCombineJob(latest); })
        .catch(() => undefined);
    }, 3000);
    return () => { active = false; window.clearTimeout(timer); };
  }, [combineJob]);

  const heading = <Heading id={headingID} className={level === 2 ? 'sr-only' : undefined}>Review</Heading>;
  // An action's outcome takes focus, so it is read from there; loading and a failed load are announced.
  useAnnounce(loadError === 'failed' && reviewLoadFailure, 'assertive');
  useAnnounce(!loadError && !review && 'Loading the review', 'polite', 1000);
  if (loadError === 'failed') {
    return (
      <section className="review" aria-labelledby={headingID}>
        {heading}
        <p data-message="error" tabIndex={-1} data-outcome className="notebook-error">{reviewLoadFailure}</p>
        <p><button type="button" className="secondary" onClick={() => { setLoadError(''); setLoadAttempt((count) => count + 1); }}>Try again</button></p>
      </section>
    );
  }
  if (loadError === 'missing') {
    return <section className="review" aria-labelledby={headingID}>{heading}<p className="muted">{reviewMissingWords}</p></section>;
  }
  if (!review) {
    return <section className="review" aria-labelledby={headingID}>{heading}<p className="muted" data-message="note">Loading the review…</p></section>;
  }
  // The outcome of this screen decides what is offered: a result that is closed has no actions left.
  const closed = outcome === 'discarded' || outcome === 'restored' || outcome === 'settled' || outcome === 'superseded';
  const kept = !closed && (outcome === 'kept' || review.kept);
  const titleOf = (file: string) => review.pages.find((page) => pageFile(page.path) === file)?.title || file;
  const cannotKeepPages = review.pages.filter((page) => page.problem);
  const keepablePages = review.pages.filter((page) => !page.problem);
  const linkedPages = keepablePages.filter((page) => page.status !== 'removed');
  const stateText = kept ? keptStateWords : outcome === 'discarded' || (outcome === 'settled' && !error) ? notKeptStateWords : outcome === 'restored' && !error ? restoredStateWords : '';
  const cannotKeep = cannotKeepPages.length;
  // Some pages can be kept: Keep offers those pages and leaves out the rest, including files outside the notebook's
  // pages, and the whole-result Keep is not offered. When no page can be kept, the whole-result summary stays.
  const keepSome = cannotKeep > 0 && keepablePages.length > 0;
  // keepNone: the server would refuse the whole result, so Keep is not offered and Discard becomes the main action.
  const keepNone = cannotKeep > 0 && !keepSome;
  const combining = combineJob !== undefined && (combineJob.status === 'queued' || combineJob.status === 'running' || combineJob.status === 'succeeded');
  const combineEnded = combineJob !== undefined && !combining;
  // Hand choices replace Combine once the combine has failed or has reached its limit.
  const handChoices = !closed && !kept && !released && !combining && !elsewhere && (limited || combineEnded);

  // keyFor reuses the key of a request that is not answered yet, and makes a new one otherwise.
  function keyFor(action: ReviewAction): string {
    keys.current[action] ??= crypto.randomUUID();
    return keys.current[action];
  }

  // undoKeep takes a kept result back by restoring the version before it, as Restore does without its question.
  async function undoKeep() {
    try {
      await notebookCall(`${resultPath}/${reviewActionPaths.restore}`, 'POST', csrf);
    } catch (caught) {
      throw new Error(caught instanceof NotebookError && caught.message ? caught.message : reviewActionFailure, { cause: caught });
    }
    setOutcome('restored');
    setError('');
    setReview((current) => current && { ...current, kept: false });
    onUpdate?.();
  }

  // write runs one review change through the action toast, which shows here in the review. A refusal is shown
  // inline below, with what it means for this result. A change that keeps pages can be undone.
  async function write(label: string, call: () => Promise<unknown>, undoable: boolean) {
    const outcome = await runAction({ label, run: call, undo: undoable ? undoKeep : undefined, target: resultScope, scope: resultScope, inlineFailure: true });
    if (!outcome.ok) throw outcome.error;
  }

  async function act(action: ReviewAction) {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setError('');
    setClash(undefined);
    setStale(undefined);
    try {
      if (action === 'combine') {
        const created = await notebookCall<{ job: JobStatus }>(`${resultPath}/combine`, 'POST', csrf, undefined, keyFor(action));
        delete keys.current[action];
        setPending('');
        setCombineJob(created.job);
      } else if (action === 'mine' || action === 'factory' || action === 'both') {
        await write(choiceNotices[action], () => notebookCall(`${resultPath}/choose`, 'POST', csrf, { choice: action }, keyFor(action)), action !== 'mine');
        delete keys.current[action];
        setPending('');
        if (action === 'mine') {
          setOutcome('settled');
        } else {
          setOutcome('kept');
          setReview((current) => current && { ...current, kept: true });
        }
      } else if (action === 'keep-rest') {
        // The body asks the server to keep the pages that can be kept and leave out the rest; the server checks them again.
        await write(keptSomeWords(keepablePages.length, cannotKeepPages), () => notebookCall(`${resultPath}/keep`, 'POST', csrf, { skip_pages_with_problems: true }), true);
        setPending('');
        setOutcome('kept');
        setReview((current) => current && { ...current, kept: true });
      } else {
        const words = action === 'keep' ? keptWords : action === 'discard' ? discardedWords : restoredWords;
        await write(words, () => notebookCall(`${resultPath}/${reviewActionPaths[action]}`, 'POST', csrf), action === 'keep');
        setPending('');
        if (action === 'keep') {
          setOutcome('kept');
          setReview((current) => current && { ...current, kept: true });
        } else if (action === 'discard') {
          setOutcome('discarded');
        } else {
          setOutcome('restored');
          setReview((current) => current && { ...current, kept: false });
        }
      }
      if (action !== 'combine' && action !== 'discard' && action !== 'mine') onUpdate?.();
    } catch (caught) {
      setPending('');
      if (!(caught instanceof NotebookError)) {
        setError(reviewActionFailure);
        return;
      }
      // A refusal changed nothing on the server, so the next try sends a new request.
      delete keys.current[action];
      const pages = caught.pages.map(pageFile);
      switch (caught.code) {
        case 'notebook_changes_clash':
          setClash(pages);
          break;
        case 'notebook_pages_changed':
          setStale(pages);
          break;
        case 'notebook_no_clash':
          setError(caught.message);
          break;
        case 'combine_limit':
          setLimited(true);
          break;
        case 'result_kept':
          setReview((current) => current && { ...current, kept: true });
          setError(caught.message);
          break;
        case 'result_superseded':
          setOutcome('superseded');
          setError(caught.message);
          break;
        case 'result_handled':
          setOutcome('settled');
          setError(caught.message);
          break;
        case 'result_settled_elsewhere':
          setElsewhere(true);
          setError(caught.message);
          break;
        case 'keep_both_too_long':
          setError(caught.message);
          break;
        case 'result_released':
          setReleased(true);
          setError(caught.message);
          break;
        case 'result_not_kept':
          setReview((current) => current && { ...current, kept: false });
          setError(caught.message);
          break;
        case 'result_restored':
          setOutcome('restored');
          setError(caught.message);
          break;
        default:
          setError(caught.message || reviewActionFailure);
      }
    } finally {
      inFlight.current = false;
      setBusy(false);
      setSettled((count) => count + 1);
    }
  }

  const askThread = threadID || lookedUpThread;
  // sendChanges sends the instructions as a follow-up on the result's Thread. An identical retry reuses its Idempotency-Key.
  async function sendChanges(event: FormEvent) {
    event.preventDefault();
    const task = changes.trim();
    if (task === '' || !askThread) return;
    const body = { repository: name, task };
    const fingerprint = JSON.stringify(body);
    if (!changeAttempt.current || changeAttempt.current.fingerprint !== fingerprint) changeAttempt.current = { fingerprint, key: crypto.randomUUID() };
    const key = changeAttempt.current.key;
    setSendingChanges(true);
    setChangesError('');
    try {
      await jobCall<{ job: JobStatus }>(`/v1/threads/${encodeURIComponent(askThread)}/jobs`, 'POST', csrf, body, key);
      changeAttempt.current = null;
      setChanges('');
      setAskOpen(false);
      setChangesSent(true);
      announce('Sent');
    } catch (caught) {
      setChangesError(refusalMessage(caught, task));
      announce(refusalMessage(caught, task), 'assertive');
    } finally {
      setSendingChanges(false);
    }
  }
  const cancelChanges = () => {
    setAskOpen(false);
    sectionRef.current?.querySelector<HTMLButtonElement>('.review-actions .icon-action')?.focus();
  };

  const asks: Record<ReviewAction, string> = { keep: keepWords, 'keep-rest': keepSomeAsk(keepablePages.length, cannotKeepPages), discard: discardWords, restore: restoreWords, combine: combineWords, ...choiceAsks };
  const yes: Record<ReviewAction, string> = { keep: 'Yes, keep these changes', 'keep-rest': `Yes, keep the ${pageCount(keepablePages.length)}`, discard: 'Yes, discard these changes', restore: 'Yes, restore it', combine: 'Yes, combine the changes', ...choiceYes };
  const busyWords: Record<ReviewAction, string> = { keep: 'Keeping…', 'keep-rest': 'Keeping…', discard: 'Discarding…', restore: 'Restoring…', combine: 'Starting…', mine: 'Keeping…', factory: 'Applying…', both: 'Keeping…' };

  return (
    <section className="review" aria-labelledby={headingID} ref={sectionRef}>
      {heading}
      <TrustLine job={review} checks={review.checks_skipped ? 'No automatic checks — read the changes before you keep them' : undefined} />
      {!closed && kept && <p className="review-intro muted">{reviewKeptHelp}</p>}
      {review.combined && (
        <div className="review-combined">
          <p>{combinedWords}</p>
          <p className="muted">Original request: “{review.combined.request}”</p>
        </div>
      )}
      <ToastSlot rank={3} scope={resultScope} />
      {stateText && !toastLive && (
        <div className="review-state">
          <p data-message="note" tabIndex={-1} data-outcome className="review-notice">{stateText}</p>
          <UndoChip target={resultScope} />
        </div>
      )}
      {review.sources && review.sources.length > 0 && <ReviewSources sources={review.sources} pages={review.pages} />}
      {review.truncated && <p className="muted">Some of this review is left out. {review.truncated_reason}</p>}
      {review.pages.length > 0 && !closed && !kept && !combining && (level !== 2 || review.pages.length > 1) && <p className="review-summary">{reviewSummaryWords(review.pages)}</p>}
      {review.pages.length === 0 && <p className="empty">No pages changed.</p>}
      {review.pages.length > 0 && !combining && (
        <ul className="review-pages" aria-label="Changed pages">
          {review.pages.map((page) => (
            <li className="review-page" key={page.path}>
              <Subheading>{pageTitleOf(page)}</Subheading>
              <p className="review-status">{page.problem ? (kept ? reviewLeftOut : keepSome ? reviewWillBeLeftOut : reviewCannotKeep) : reviewStatusWords[page.status] ?? 'Changed'}</p>
              {page.problem && !kept && <p className="review-problem">{keepSome ? leftOutWords(page) : page.problem}</p>}
              {page.regions.map((region, index) => <ReviewRegionBlocks key={index} region={region} />)}
            </li>
          ))}
        </ul>
      )}
      {kept && linkedPages.length > 0 && (
        <section className="review-kept-pages" aria-label="Kept pages">
          <p className="review-caption">Changed pages:</p>
          <ul className="review-links" aria-label="Changed pages in your notebook">
            {linkedPages.map((page) => <li key={page.path}><a href={pageHref(name, pageFile(page.path))}>{page.title || pageFile(page.path)}</a></li>)}
          </ul>
        </section>
      )}
      {combining && combineJob && (
        <section className="review-combining" data-message="note" tabIndex={-1} data-outcome aria-labelledby={`${headingID}-combining`}>
          <p id={`${headingID}-combining`}><strong>{combineStarting}</strong></p>
          <StatusChip as="p" status={notebookJobStatus(combineJob)}/>
          <p>{combiningLeaveWords}</p>
          {combineJob.status === 'succeeded'
            ? <p><a href={notebookResultHref(name, combineJob.id)}>Review the combined changes</a></p>
            : <p className="muted">Its progress also shows under <a className="back-link" href="#threads-title">Requests</a>.</p>}
        </section>
      )}
      {clash && !closed && !elsewhere && !combining && !pending && (
        <div className="review-confirm" data-message="error" tabIndex={-1} data-outcome>
          <p>{clashLead}</p>
          <ul className="review-links review-history" aria-label="Pages to check">
            {clash.map((file) => <li key={file}><a href={historyHref(name, file)}>History for {titleOf(file)}</a></li>)}
          </ul>
        </div>
      )}
      {stale && !closed && (
        <div className="review-confirm" data-message="error" tabIndex={-1} data-outcome>
          <p>{staleWords}</p>
          <ul className="review-links">
            {stale.map((file) => <li key={file}><a href={historyHref(name, file)}>Open History for {titleOf(file)}</a></li>)}
          </ul>
        </div>
      )}
      {error && <p data-message="error" tabIndex={-1} data-outcome className="notebook-error">{error}</p>}
      {cannotKeep > 0 && !closed && !kept && !released && !elsewhere && !combining && !handChoices && (!pending || pending === 'keep' || pending === 'keep-rest') && (
        <p className="review-cannot-keep">{keepSome ? cannotKeepSomeWords(cannotKeepPages, keepablePages.length) : cannotKeepWords(cannotKeepPages)}</p>
      )}
      {pending && !closed && (
        <div className="review-confirm">
          <p>{asks[pending]}</p>
          <div className="actions">
            <button type="button" className={pending === 'discard' ? 'danger' : undefined} data-confirm onClick={() => void act(pending)} disabled={busy}>{busy ? busyWords[pending] : yes[pending]}</button>
            <button type="button" className="secondary" onClick={cancel} disabled={busy}>Cancel</button>
          </div>
        </div>
      )}
      {handChoices && !pending && (
        <section className="review-choices" aria-labelledby={`${headingID}-choices`}>
          <p id={`${headingID}-choices`} className="review-caption">{combineFailedWords}</p>
          {limited && <p className="muted">{combineLimitWords}</p>}
          <ul className="review-choice-list">
            {(['mine', 'factory', 'both'] as const).map((choice) => (
              <li key={choice} className="review-choice">
                <button type="button" className="secondary" data-action={choice} aria-describedby={`${headingID}-${choice}`} onClick={() => setPending(choice)} disabled={busy}>{choiceLabels[choice]}</button>
                <p id={`${headingID}-${choice}`} className="muted">{choiceLines[choice]}</p>
              </li>
            ))}
            <li className="review-choice review-choice-discard">
              <button type="button" className="quiet" data-action="discard" aria-describedby={`${headingID}-discard`} onClick={() => setPending('discard')} disabled={busy}>Discard these changes</button>
              <p id={`${headingID}-discard`} className="muted">{choiceLines.discard}</p>
            </li>
          </ul>
        </section>
      )}
      {!closed && !pending && !combining && !handChoices && (
        <>
          {kept && <p className="muted review-restore-help">{reviewRestoreHelp}</p>}
          <div className="review-actions actions">
            {!kept && !released && !clash && !elsewhere && !keepSome && !keepNone && <button type="button" data-action="keep" onClick={() => setPending('keep')} disabled={busy} aria-label="Keep these changes" title="Keep these changes"><Icon name="check" />Keep</button>}
            {!kept && !released && !clash && !elsewhere && keepSome && <button type="button" data-action="keep-rest" onClick={() => setPending('keep-rest')} disabled={busy}>Keep the {pageCount(keepablePages.length)} that can be kept</button>}
            {!kept && !released && clash && !elsewhere && <button type="button" data-action="combine" onClick={() => setPending('combine')} disabled={busy}>Combine the changes</button>}
            {!kept && <button type="button" className={keepNone && !clash && !elsewhere && !released ? undefined : 'secondary'} data-action="discard" onClick={() => setPending('discard')} disabled={busy} aria-label="Discard these changes" title="Discard these changes"><Icon name="close" />Discard</button>}
            {kept && !released && <button type="button" className="secondary" data-action="restore" onClick={() => setPending('restore')} disabled={busy}>Restore the version before this</button>}
            {askable && askThread && <PageMenu label="Review options">
              <button type="button" data-action="ask" onClick={() => { setChangesSent(false); setAskOpen(true); }} disabled={busy || sendingChanges}>Ask for changes</button>
            </PageMenu>}
          </div>
          {changesSent && askable && <p data-message="note" className="notebook-status">Sent. When the new result is ready, find it under Working on or on the Requests page.</p>}
          {askOpen && askable && askThread && (
            <form className="notebook-form review-ask" onSubmit={sendChanges} aria-labelledby={`${headingID}-ask`}>
              <h3 id={`${headingID}-ask`}>Ask for changes</h3>
              <label htmlFor={`${headingID}-changes`}>What should change?</label>
              <textarea id={`${headingID}-changes`} ref={changesField} className="page-textarea" rows={4} value={changes} disabled={sendingChanges} aria-describedby={`${headingID}-changes-help`} aria-invalid={changesError ? true : undefined} onChange={(event) => setChanges(event.target.value)} />
              <p id={`${headingID}-changes-help`} className="muted">The agent tries again from your notebook as it is now and sees the most recent earlier result in this request that changed this notebook. Its new result will wait for review. This result stays here until you keep or discard it.</p>
              {changesError && <p data-message="error" className="notebook-error">{changesError}</p>}
              <div className="actions">
                <button type="submit" disabled={sendingChanges || changes.trim() === ''}>{sendingChanges ? 'Sending…' : 'Send'}</button>
                <button type="button" className="secondary" onClick={cancelChanges} disabled={sendingChanges}>Cancel</button>
              </div>
            </form>
          )}
        </>
      )}
      {level === 2 && <IconLink className="inline-review-link" icon="expand" label="Open this review on its own page" href={notebookResultHref(name, jobID)} />}
      {!standalone && level !== 2 && <p className="review-open"><a href={notebookResultHref(name, jobID)}>Open this review on its own page</a></p>}
    </section>
  );
}

// ResultScreen is the review on its own page, at #notebook/<name>/result/<job id>.
export function ResultScreen({ csrf, name, jobID }: { csrf: string; name: string; jobID: string }) {
  return (
    <section className="notebook-page review-screen">
      <p><IconLink icon="back" label="Back to notebook" href={notebookHref(name)} /></p>
      <NotebookReview name={name} jobID={jobID} csrf={csrf} level={1} standalone />
    </section>
  );
}

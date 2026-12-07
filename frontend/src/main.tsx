import { useCallback, useEffect, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { ThreadBoard } from './thread-board';
import { SetupGate } from './setup';
import { HarnessSettings } from './harness-settings';
import type { Thread, ThreadRequest } from './thread-board';
import './style.css';

type Session = { execution_ready?: boolean; password_login?: boolean; authenticated: boolean; csrf?: string; role?: 'operator' | 'submitter' };
type Job = { recorded_progress?: { stage: string; state: string }; specification?: { repository: string; task: string }; recovery_state?: 'needs_operator' | 'not_needed' | 'unavailable'; reply?: string; reply_truncated?: boolean; id: string; status: string; created_at: string; updated_at: string; submitted_by?: string; worker?: { worker_id: string; boot_id: string }; progress?: { stage: string; state: string }; provider?: { repository: string; number: number; url?: string }; verification?: { checks?: { name: string; outcome: string }[]; limitations?: string[] } };
type History = { events?: { at: string; type: string; stage?: string; state?: string }[] };
type Schedule = { id: string; status: string; cron: string; revision: number; pending_occurrence_at?: string; skipped_occurrences?: { count: number; first_at: string; last_at: string } };
type ScheduleDefinition = { id: string; status: string; cron: string; repository: string; task: string };
type ThreadPage = { threads?: Thread[]; has_more?: boolean; next_cursor?: string; next_sequence?: number; snapshot_sequence?: number };
type ThreadPagination = { page: Omit<ThreadPage, 'threads'>; extended?: boolean; expired?: boolean };
type ThreadRead = { thread: Thread; order: number };
type ThreadReadMode = 'reset' | 'older' | 'quiet';
const threadListTimeoutMs = 10_000;
type Notification = { id: number; thread_id: string; status: string; created_at: string };
type WorkerSession = { id: string; principal_id: string; status: string; created_at: string; retired_at: string | null; heartbeat_at: string | null };
type WorkerSessionPage = { sessions?: WorkerSession[]; has_more?: boolean; next_created_at?: string; next_id?: string };
type ApiError = Error & { code?: string };
const api = async <T,>(path: string, options: RequestInit = {}, csrf = '', onResponse?: (response: Response) => void): Promise<T> => {
  const headers = new Headers(options.headers || {});
  if (options.method && options.method !== 'GET') headers.set('X-CSRF-Token', csrf);
  const response = await fetch(`/ui/api${path}`, { ...options, headers, credentials: 'same-origin', cache: 'no-store' });
  onResponse?.(response);
  if (!response.ok) {
    let message = `Request failed (${response.status}).`;
    let code = '';
    try {
      const body = await response.json();
      if (body.message) message = body.message;
      if (body.error?.code) { code = body.error.code; message = body.error.message || message; }
    } catch { /* Use the bounded status message. */ }
    const error = new Error(message) as ApiError;
    error.code = code;
    throw error;
  }
  return (response.status === 204 ? null : response.json()) as Promise<T>;
};
const idempotency = () => crypto.randomUUID();
const date = (value: string) => new Date(value).toLocaleString();

function newestThreadRead(previous: ThreadRead | undefined, incoming: ThreadRead) {
  if (!previous) return incoming;
  if (Boolean(incoming.thread.completed_at) !== Boolean(previous.thread.completed_at)) {
    return incoming.thread.completed_at ? incoming : previous;
  }
  const a = incoming.thread.updated_at;
  const b = previous.thread.updated_at;
  // Date.parse drops the sub-millisecond part of the server's timestamps.
  const fraction = (timestamp: string) => (timestamp.match(/\.(\d+)/)?.[1] ?? '').padEnd(9, '0');
  const comparison = Date.parse(a) - Date.parse(b) || fraction(a).localeCompare(fraction(b)) || incoming.order - previous.order;
  return comparison >= 0 ? incoming : previous;
}

function mergeThreadReads(previous: ThreadRead[], incoming: ThreadRead[], mode: ThreadReadMode) {
  const seen = new Map(previous.map((row) => [row.thread.id, row]));
  const page = new Map(incoming.map((row) => [row.thread.id, newestThreadRead(seen.get(row.thread.id), row)]));
  if (mode === 'older') return [...new Map([...seen, ...page]).values()];
  if (mode === 'reset') return [...page.values()];
  return [...page.values(), ...previous.filter((row) => !page.has(row.thread.id))];
}

function App() {
  const [settingsOpen, setSettingsOpen] = useState(window.location.hash === '#harness');
  useEffect(() => { const changed = () => setSettingsOpen(window.location.hash === '#harness'); window.addEventListener('hashchange', changed); return () => window.removeEventListener('hashchange', changed); }, []);
  const [session, setSession] = useState<Session>({ authenticated: false });
  const [token, setToken] = useState('');
  const [username, setUsername] = useState('');
  const loginGeneration = useRef(0);
  const [loginPending, setLoginPending] = useState(false);
  const [loginError, setLoginError] = useState('');
  const [notice, setNoticeText] = useState('');
  const [noticeTone, setNoticeTone] = useState<'error' | 'success'>('error');
  const setNotice = useCallback((message: string, tone: 'error' | 'success' = 'error') => { setNoticeText(message); setNoticeTone(tone); }, []);
  const [jobs, setJobs] = useState<Job[]>([]);
  const [loading, setLoading] = useState('');
  const [recoveryRefresh, setRecoveryRefresh] = useState(0);
  const [admissionPending, setAdmissionPending] = useState(false);
  const selectionGeneration = useRef(0);
  const activeSelection = useRef('');
  const [detail, setDetail] = useState<{ job: Job; history: History } | null>(null);
  const [schedules, setSchedules] = useState<Schedule[]>([]);
  const [scheduleLoading, setScheduleLoading] = useState('');
  const [scheduleRevision, setScheduleRevision] = useState(0);
  const [thread, setThread] = useState<Thread | null>(null);
  const [threadReads, setThreadReads] = useState<ThreadRead[]>([]);
  const threads = threadReads.map((row) => row.thread);
  const [threadPagination, setThreadPagination] = useState<ThreadPagination>({ page: {} });
  const threadPaginationRef = useRef(threadPagination);
  const threadListRead = useRef<{ mode: ThreadReadMode; controller: AbortController } | null>(null);
  const threadReadOrder = useRef(0);
  const threadDetailForeground = useRef(0);
  const threadDetailApplied = useRef(0);
  const [threadLoading, setThreadLoading] = useState('');
  const [threadPageError, setThreadPageError] = useState('');
  const [threadJobs, setThreadJobs] = useState<Job[]>([]);
  const [notifications, setNotifications] = useState<Notification[]>([]);
  const [threadPending, setThreadPending] = useState(false);
  const threadMutationGeneration = useRef(0);
  const threadCreationGeneration = useRef(0);
  const mounted = useRef(true);
  const activeThreadID = useRef('');
  const threadHeading = useRef<HTMLHeadingElement>(null);
  const threadSelection = useRef<{ id: string } | null>(null);
  const [threadFocus, setThreadFocus] = useState<typeof threadSelection.current>(null);
  const [schedulePending, setSchedulePending] = useState(false);
  const scheduleKey = useRef('');
  const stream = useRef<EventSource | null>(null);
  const refreshTimer = useRef<number | undefined>(undefined);
  const threadAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const appendAttempt = useRef<{ thread: string; fingerprint: string; key: string } | null>(null);
  const scheduleAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const admissionAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const scheduleGeneration = useRef(0);
  const jobRefreshGeneration = useRef(0);
  const scheduleRefreshGeneration = useRef(0);

  const refreshJobs = useCallback(async () => {
    const generation = ++jobRefreshGeneration.current;
    setLoading('Refreshing…');
    try {
      let page = await api<{ jobs?: Job[]; has_more?: boolean; next_sequence?: number; snapshot_sequence?: number }>('/v1/jobs?limit=100', {}, session.csrf);
      let rows = page.jobs || [];
      for (let pages = 1; page.has_more && pages < 10; pages++) {
        page = await api(`/v1/jobs?limit=100&after=${page.next_sequence}&snapshot=${page.snapshot_sequence}`, {}, session.csrf);
        rows = rows.concat(page.jobs || []);
      }
      if (generation !== jobRefreshGeneration.current || !mounted.current) return;
      setJobs(rows.slice(-50));
      setLoading('');
      if (activeSelection.current) await inspect(activeSelection.current, false);
    } catch (error) { if (generation === jobRefreshGeneration.current && mounted.current) { setLoading(''); setNotice((error as Error).message); } }
  }, [session.csrf]);

  const refreshThreads = useCallback(async (mode: ThreadReadMode = 'reset') => {
    const owner = session.role === 'submitter';
    const pagination = threadPaginationRef.current;
    const older = mode === 'older';
    const quiet = mode === 'quiet';
    const previous = threadListRead.current;
    if (!mounted.current || (previous && mode !== 'reset' && !(older && previous.mode === 'quiet'))) return;
    const query = new URLSearchParams({ limit: '50' });
    if (older) {
      if (!pagination.page.has_more || pagination.expired) return;
      if (owner) {
        if (!pagination.page.next_cursor) return;
        query.set('cursor', pagination.page.next_cursor);
      } else {
        query.set('before_sequence', String(pagination.page.next_sequence));
        query.set('snapshot_sequence', String(pagination.page.snapshot_sequence));
      }
    }
    const controller = new AbortController();
    const read = { mode, controller };
    threadListRead.current = read;
    previous?.controller.abort();
    const timeout = window.setTimeout(() => controller.abort(), threadListTimeoutMs);
    const order = ++threadReadOrder.current;
    const current = () => threadListRead.current === read && mounted.current;
    if (!quiet) {
      setThreadLoading(older ? 'Loading older Threads…' : 'Refreshing…');
      setThreadPageError('');
    }
    function updatePagination(next: ThreadPagination) {
      threadPaginationRef.current = next;
      setThreadPagination(next);
    }
    try {
      const { threads: summaries, ...page } = await api<ThreadPage>(`/v1/threads?${query}`, { signal: controller.signal }, session.csrf);
      controller.signal.throwIfAborted();
      if (!current()) return;
      // Keep the continuation tied to the original snapshot once history is open.
      const keepHistory = quiet && (pagination.extended || pagination.expired);
      const incoming = (summaries ?? []).map((thread) => ({ thread, order }));
      setThreadReads((rows) => mergeThreadReads(rows, incoming, keepHistory ? 'quiet' : older ? 'older' : 'reset'));
      setThreadPageError('');
      if (!keepHistory) updatePagination({ page, extended: older });
    } catch (error) {
      if (!current() || quiet) return;
      if (!controller.signal.aborted && owner && older && (error as ApiError).code === 'invalid_request') {
        updatePagination({ ...pagination, expired: true });
      } else {
        const message = controller.signal.aborted ? 'Loading Threads timed out. Try again.' : (error as Error).message;
        setThreadPageError(message);
        if (!owner) setNotice(message);
      }
    } finally {
      window.clearTimeout(timeout);
      if (current()) {
        threadListRead.current = null;
        if (!quiet) setThreadLoading('');
      }
    }
  }, [session.csrf, session.role]);

  const refreshSchedules = useCallback(async (): Promise<Schedule[]> => {
    const generation = ++scheduleRefreshGeneration.current;
    const current = () => generation === scheduleRefreshGeneration.current;
    setScheduleLoading('Refreshing…');
    try {
      const page = await api<{ schedules?: Schedule[] }>('/v1/schedules', {}, session.csrf);
      if (!current() || !mounted.current) return [];
      const rows = page.schedules || [];
      setSchedules(rows);
      setScheduleRevision(generation);
      if (current()) setScheduleLoading('');
      return rows;
    } catch (error) { if (current() && mounted.current) { setScheduleLoading(''); setNotice((error as Error).message); } return []; }
  }, [session.csrf]);

  async function inspect(id: string, scroll = true) {
    const changed = activeSelection.current !== id;
    const generation = ++selectionGeneration.current;
    activeSelection.current = id;
    try {
      if (changed && stream.current) { stream.current.close(); stream.current = null; }
      const [job, history] = await Promise.all([api<Job>(`/v1/jobs/${encodeURIComponent(id)}`, {}, session.csrf), api<History>(`/v1/jobs/${encodeURIComponent(id)}/history`, {}, session.csrf)]);
      if (generation !== selectionGeneration.current || activeSelection.current !== id) return;
      setDetail({ job, history });
      if (scroll) window.setTimeout(() => document.getElementById('detail')?.scrollIntoView({ behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth', block: 'start' }), 0);
      if (!stream.current && !['succeeded', 'failed', 'canceled'].includes(job.status)) {
        const source = new EventSource(`/ui/api/v1/jobs/${encodeURIComponent(id)}/events`);
        for (const event of ['queued', 'running', 'canceled', 'failed', 'succeeded', 'workflow_progress', 'terminal_snapshot']) source.addEventListener(event, () => { window.clearTimeout(refreshTimer.current); refreshTimer.current = window.setTimeout(() => void refreshJobs(), 200); });
        stream.current = source;
      }
      if (['succeeded', 'failed', 'canceled'].includes(job.status) && stream.current) { stream.current.close(); stream.current = null; }
    } catch (error) { if (generation === selectionGeneration.current && activeSelection.current === id) setNotice((error as Error).message); }
  }

  useEffect(() => {
    void fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' }).then((response) => response.json()).then((value: Session) => { setSession(value); }).catch(() => undefined);
  }, []);
  useEffect(() => {
    if (!session.authenticated) return;
    if (session.role === 'operator') { void refreshJobs(); void refreshSchedules(); }
    void refreshThreads();
    const refreshInbox = async () => {
      if (session.role !== 'submitter') return;
      try { const page = await api<{ notifications?: Notification[] }>('/v1/notifications?limit=50', {}, session.csrf); if (mounted.current) setNotifications(page.notifications || []); }
      catch (error) { if (mounted.current) setNotice((error as Error).message); }
    };
    void refreshInbox();
    let active = true;
    async function checkSubmitterSession() {
      try {
        const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' });
        if (!response.ok || !active || !mounted.current) return false;
        const current: Session = await response.json();
        if (!active || !mounted.current) return false;
        if (current.authenticated && current.role === session.role && current.csrf === session.csrf) return true;
        // Another tab may have replaced the shared cookie. Do not carry this tab's state into that session.
        window.location.reload();
      } catch { /* A transient connection failure does not invalidate local drafts. */ }
      return false;
    }
    const checkOnFocus = () => { void checkSubmitterSession(); };
    if (session.role === 'submitter') window.addEventListener('focus', checkOnFocus);
    const timer = window.setInterval(async () => {
      if (session.role === 'submitter') {
        if (!await checkSubmitterSession()) return;
        void refreshThreads('quiet');
      } else if (session.role === 'operator') { void refreshJobs(); void refreshSchedules(); void refreshThreads('quiet'); }
      void refreshInbox();
      if (activeThreadID.current) void inspectThread(activeThreadID.current, undefined, true);
    }, 5000);
    return () => {
      active = false;
      const read = threadListRead.current;
      threadListRead.current = null;
      read?.controller.abort();
      window.removeEventListener('focus', checkOnFocus);
      window.clearInterval(timer);
    };
  }, [session.authenticated, session.role, session.csrf, refreshJobs, refreshSchedules, refreshThreads]);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      stream.current?.close();
      window.clearTimeout(refreshTimer.current);
    };
  }, []);

  async function login(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (loginPending) return; const generation = ++loginGeneration.current; mounted.current = true; setLoginPending(true); setLoginError(''); const value = token; setToken('');
    try {
      const response = await fetch('/ui/login', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams(session.password_login ? { username, password: value } : { token: value }), cache: 'no-store' });
      if (!response.ok) throw new Error(session.password_login ? 'Username or password was not accepted.' : 'This enabled account token was not accepted.');
      const newSession = await response.json();
      if (mounted.current && loginGeneration.current === generation) setSession({ ...newSession, password_login: session.password_login });
    } catch (error) { if (mounted.current && loginGeneration.current === generation) setLoginError((error as Error).message); }
    finally { if (mounted.current && loginGeneration.current === generation) setLoginPending(false); }
  }
  async function logout() {
    mounted.current = false;
    const read = threadListRead.current;
    threadListRead.current = null;
    read?.controller.abort();
    try { await fetch('/ui/logout', { method: 'POST', credentials: 'same-origin', headers: { 'X-CSRF-Token': session.csrf || '' }, cache: 'no-store' }); }
    finally {
      stream.current?.close(); stream.current = null; activeSelection.current = ''; selectionGeneration.current++; activeThreadID.current = ''; threadMutationGeneration.current++; threadCreationGeneration.current++; loginGeneration.current++; jobRefreshGeneration.current++; scheduleRefreshGeneration.current++; scheduleGeneration.current++;
      setThreadPending(false); setSession({ authenticated: false, password_login: session.password_login }); setDetail(null); setNotifications([]); setThread(null); setThreadReads([]); threadPaginationRef.current = { page: {} }; setThreadPagination(threadPaginationRef.current); setThreadLoading(''); setThreadPageError(''); setThreadJobs([]); setSchedules([]); setNotice('');
      threadSelection.current = null;
      threadAttempt.current = null; appendAttempt.current = null; scheduleAttempt.current = null; scheduleKey.current = ''; admissionAttempt.current = null; setAdmissionPending(false);
    }
  }
  async function admit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (admissionPending || session.execution_ready === false) return; setAdmissionPending(true); setNotice(''); const formElement = event.currentTarget; const form = new FormData(formElement); const input = { repository: String(form.get('repository') || '').trim(), task: String(form.get('task') || '') }; const fingerprint = JSON.stringify(input);
    if (!admissionAttempt.current || admissionAttempt.current.fingerprint !== fingerprint) admissionAttempt.current = { fingerprint, key: idempotency() };
    const key = admissionAttempt.current.key;
    try {
      const response = await api<{ job: Job }>('/v1/jobs', { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: fingerprint }, session.csrf);
      if (!mounted.current || admissionAttempt.current?.key !== key) return;
      admissionAttempt.current = null; formElement.reset(); setNotice(`Job ${response.job.id} admitted.`, 'success'); await refreshJobs(); await inspect(response.job.id);
    } catch (error) { if (mounted.current) setNotice((error as Error).message); }
    finally { if (mounted.current) setAdmissionPending(false); }
  }
  async function createThread(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (session.execution_ready === false) return; threadCreationGeneration.current++; setNotice(''); const formElement = event.currentTarget; const form = new FormData(formElement); const input = { repository: String(form.get('repository') || '').trim(), task: String(form.get('task') || '') };
    const fingerprint = JSON.stringify(input);
    if (!threadAttempt.current || threadAttempt.current.fingerprint !== fingerprint) threadAttempt.current = { fingerprint, key: idempotency() };
    try {
      const result = await api<{ thread: Thread; job: Job }>('/v1/threads', { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': threadAttempt.current.key }, body: fingerprint }, session.csrf);
      if (!mounted.current) return;
      threadCreationGeneration.current++;
      threadSelection.current = null;
      threadMutationGeneration.current++; activeThreadID.current = result.thread.id; setThreadJobs([]); setThread(result.thread); setThreadPending(false); appendAttempt.current = null; threadAttempt.current = null; formElement.reset(); setNotice(`Thread ${result.thread.id} created with Job ${result.job.id}.`, 'success'); await refreshThreads(); await inspectThread(result.thread.id);
    } catch (error) { if (mounted.current) { setNotice((error as Error).message); setThreadPending(false); } }
  }
  async function queueDraft(request: ThreadRequest, key: string) {
    const generation = loginGeneration.current;
    const result = await api<{ thread: Thread; job: Job }>('/v1/threads', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify(request),
    }, session.csrf);
    if (!mounted.current || loginGeneration.current !== generation) return;
    setNotice(`Thread ${result.thread.id} created with Job ${result.job.id}.`, 'success');
    selectThread(result.thread.id);
    void refreshThreads('quiet');
  }
  async function inspectThread(id: string, selection?: { id: string }, quiet = false) {
    const generation = threadMutationGeneration.current;
    const order = ++threadReadOrder.current;
    if (!quiet) threadDetailForeground.current = order;
    // A poll only supersedes a pending selection once it supplies usable detail.
    const current = () => generation === threadMutationGeneration.current && activeThreadID.current === id && mounted.current
      && order >= threadDetailForeground.current && order >= threadDetailApplied.current;
    try {
      const result = await api<{ thread: Thread; jobs?: Job[] }>(`/v1/threads/${encodeURIComponent(id)}`, {}, session.csrf);
      if (!current()) return;
      if (result.thread.id !== id) throw new Error('Thread detail did not match the requested Thread.');
      threadDetailApplied.current = order;
      setThread(result.thread);
      setThreadJobs(result.jobs || []);
      const incoming = { thread: result.thread, order };
      setThreadReads((rows) => rows.map((row) => row.thread.id === id ? newestThreadRead(row, incoming) : row));
      const pending = threadSelection.current;
      if (pending?.id === id) setThreadFocus(pending);
    } catch (error) {
      if (quiet) return;
      if (mounted.current && selection && threadSelection.current === selection && (current() || session.role === 'operator')) threadSelection.current = null;
      if (current()) setNotice((error as Error).message);
    }
  }
  function selectThread(id: string) {
    const selection = { id };
    threadSelection.current = selection;
    if (activeThreadID.current !== id) {
      activeThreadID.current = id;
      threadMutationGeneration.current++;
      setThread(null);
      setThreadJobs([]);
      setThreadPending(false);
    }
    void inspectThread(id, selection);
  }
  const renderedThreadID = thread?.id;
  useEffect(() => {
    const heading = threadHeading.current;
    if (!heading || !mounted.current || !threadFocus || threadFocus !== threadSelection.current || renderedThreadID !== threadFocus.id) return;
    threadSelection.current = null;
    heading.focus({ preventScroll: true });
    heading.scrollIntoView({ behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth', block: 'start' });
  }, [threadFocus, renderedThreadID]);
  async function appendThread(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (!thread || activeThreadID.current !== thread.id || thread.completed_at || threadPending) return;
    const formElement = event.currentTarget; const form = new FormData(formElement); const input = { repository: String(form.get('repository') || '').trim(), task: String(form.get('task') || '') }; const fingerprint = JSON.stringify(input);
    if (!appendAttempt.current || appendAttempt.current.thread !== thread.id || appendAttempt.current.fingerprint !== fingerprint) appendAttempt.current = { thread: thread.id, fingerprint, key: idempotency() };
    const id = thread.id; setThreadPending(true);
    try {
      const result = await api<{ job: Job; replayed: boolean }>(`/v1/threads/${encodeURIComponent(id)}/jobs`, { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': appendAttempt.current.key }, body: fingerprint }, session.csrf);
      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        appendAttempt.current = null;
        formElement.reset();
        setNotice(result.replayed ? `Job ${result.job.id} was already appended to Thread ${id}.` : `Job ${result.job.id} appended to Thread ${id}.`, 'success');
        await inspectThread(id);
        if (session.role === 'submitter') void refreshThreads('quiet');
      }
    } catch (error) {
      if (activeThreadID.current === id && mounted.current) {
        if ((error as ApiError).code === 'thread_closed') { await inspectThread(id); setNotice('This Thread is already completed. Its current state has been refreshed.'); }
        else setNotice((error as Error).message);
      }
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  async function completeThread() {
    if (!thread || thread.completed_at || threadPending) return; const id = thread.id; setThreadPending(true);
    try {
      await api(`/v1/threads/${encodeURIComponent(id)}/complete`, { method: 'POST' }, session.csrf);
      if (activeThreadID.current === id && mounted.current) { threadMutationGeneration.current++; setNotice(`Thread ${id} completed.`, 'success'); await inspectThread(id); }
    } catch (error) {
      if (activeThreadID.current === id && mounted.current) {
        if ((error as ApiError).code === 'thread_closed') { await inspectThread(id); setNotice('This Thread is already completed. Its current state has been refreshed.'); }
        else setNotice((error as Error).message);
      }
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  async function createSchedule(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (schedulePending) return; setNotice(''); const formElement = event.currentTarget; const form = new FormData(formElement);
    const input = { cron: String(form.get('cron') || '').trim(), repository: String(form.get('repository') || '').trim(), task: String(form.get('task') || '') }; const fingerprint = JSON.stringify(input);
    if (!scheduleAttempt.current || scheduleAttempt.current.fingerprint !== fingerprint) scheduleAttempt.current = { fingerprint, key: idempotency() };
    const key = scheduleAttempt.current.key;
    scheduleKey.current = key;
    setSchedulePending(true);
    try {
      const response = await api<{ schedule: { id: string }; replayed?: boolean }>('/v1/schedules', { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: fingerprint }, session.csrf);
      if (!mounted.current || scheduleAttempt.current?.key !== key) return;
      formElement.reset(); scheduleAttempt.current = null; scheduleKey.current = ''; setNotice(response.replayed ? `Schedule ${response.schedule.id} was already created.` : `Schedule ${response.schedule.id} created.`, 'success'); await refreshSchedules();
    } catch (error) { if (mounted.current && scheduleAttempt.current?.key === key) setNotice((error as Error).message); }
    finally { if (mounted.current && scheduleKey.current === key) setSchedulePending(false); }
  }

  const readiness = session.execution_ready === false ? <section className="panel" role="status"><h2>Worker setup required</h2><p>Real work is blocked. Configure private Pi provider credentials on the Worker, then open Harness settings to check and confirm readiness. Container health does not prove model access.</p><p>See the Compose setup guide for the private credential import command. Do not paste secrets into a task.</p></section> : null;

  if (!session.authenticated) return <><header className="topbar"><a className="brand" href="/ui">Factory <span>Control Plane</span></a></header><main><section className="panel narrow" aria-labelledby="login-title"><p className="eyebrow">FACTORY ACCESS</p><h1 id="login-title">Sign in</h1><p className="muted">{session.password_login ? 'Use your Factory username and password.' : 'Use your enabled account token. It is held only in this form and is not saved.'}</p><form onSubmit={login}>{session.password_login && <><label htmlFor="username">Username</label><input id="username" name="username" autoComplete="username" required maxLength={64} value={username} onChange={(e) => setUsername(e.target.value)} /></>}<label htmlFor="token">{session.password_login ? 'Password' : 'Access token'}</label><input id="token" name={session.password_login ? 'password' : 'token'} type="password" autoComplete="current-password" maxLength={1024} required value={token} onChange={(e) => setToken(e.target.value)} /><button type="submit" disabled={loginPending}>Sign in</button></form><p className="error" role="alert">{loginError}</p></section></main></>;

  if (session.role === 'submitter') return <div className="workbench"><aside className="workspace-rail" aria-label="Workspace navigation"><a className="workspace-logo" href="/ui" aria-label="Factory home">f<span>Factory</span></a><p className="rail-caption">WORKSPACE</p><a className="rail-link is-current" href="#threads-title">Threads <span>01</span></a><a className="rail-link" href="#inbox-title">Inbox <span>02</span></a><div className="rail-footer"><span className="workspace-dot"/>Personal workspace<p>Work with intent.<br/>Keep the outcome.</p></div></aside><header className="topbar"><a className="brand" href="/ui">Factory <span>Workbench</span></a><button className="quiet" type="button" onClick={() => void logout()}>Sign out</button></header><main>
    <div className="welcome"><div><p className="eyebrow">WORKSPACE / OVERVIEW</p><h1>Threads</h1><p className="muted">Turn an idea into a task. Follow the work, then pick up where you left off.</p></div><button className="secondary" type="button" onClick={() => { void refreshThreads(); if (thread) void inspectThread(thread.id); }}>Refresh</button></div>
    <div className={`notice ${noticeTone}`} role="status" aria-live="polite">{notice}</div>
    <section className="panel threads-panel owner-board" aria-labelledby="threads-title">
      <div className="section-heading"><h2 id="threads-title">Your Threads</h2></div>
      <div className={`board-review-layout${thread ? ' has-selection' : ''}`}><div className="board-surface">
      <ThreadBoard key={session.csrf} threads={threads} selectedID={thread?.id} onSelect={selectThread} onQueue={queueDraft}/>
      <div className="thread-pagination">
        {(threadPagination.page.next_cursor || threadPagination.extended) && <button className="secondary" type="button"
          aria-disabled={Boolean(threadLoading || threadPagination.expired || !threadPagination.page.next_cursor)}
          onClick={() => { if (!threadLoading) void refreshThreads('older'); }}>Load older Threads</button>}
        <span role="status" className="muted">{threadLoading || threadPageError || (threadPagination.expired
          ? 'This page link expired. Select Refresh to restart from the newest Threads.'
          : threadPagination.extended && !threadPagination.page.has_more ? `No older Threads in this history view. ${threads.length} loaded.`
          : threadPagination.extended ? `${threads.length} Threads loaded.` : '')}</span>
      </div>
      </div><section className="thread-review" aria-label="Thread review">
      <div className="thread-result" aria-live="polite">{thread && <><div className="review-header"><p className="review-kicker">WORK ITEM / THREAD</p><button type="button" className="secondary review-close" aria-label="Close Thread review" onClick={() => { const id = thread.id; activeThreadID.current = ''; threadSelection.current = null; setThreadFocus(null); setThread(null); setThreadJobs([]); window.requestAnimationFrame(() => { document.querySelector<HTMLButtonElement>(`[data-thread-id="${CSS.escape(id)}"]`)?.focus(); }); }}>Back to board</button></div><h2 ref={threadHeading} tabIndex={-1}>Thread {thread.id}</h2><p className="status">Thread status: {thread.status}</p><p className="muted">Recorded workflow stages are not live harness presence.</p>{threadJobs.map((job) => <article className="thread-job" key={job.id}><strong>Job {job.id}</strong><span className={`status ${job.status}`}>{job.status}</span><span className="job-meta">Created {date(job.created_at)} · Updated {date(job.updated_at)}</span><p className="muted">{job.recorded_progress ? `Last recorded stage: ${job.recorded_progress.stage} / ${job.recorded_progress.state}` : 'No stage activity recorded.'}</p>{job.specification && <section className="submitted-specification"><h3>Submitted specification</h3><p className="muted">Repository / {job.specification.repository} · Read-only record of the submitted request.</p><p className="specification-text">{job.specification.task}</p></section>}{job.reply && <div className="safe-outcome"><h3>Reply</h3><p className="task-reply">{job.reply}</p>{job.reply_truncated && <p className="muted">Reply truncated.</p>}</div>}{job.verification && <div className="safe-outcome"><h3>Safe outcome</h3><p>Factory recorded the Job as {job.status}.</p>{job.verification.checks?.map((check) => <p key={check.name}>{check.name}: {check.outcome}</p>)}{job.verification.limitations?.map((limitation) => <p className="muted" key={limitation}>{limitation}</p>)}</div>}</article>)}</>}</div>
      {thread && !thread.completed_at && <section className="thread-controls" aria-label="Current Thread actions"><h3>Continue this Thread</h3><form key={thread.id} className="thread-form" onSubmit={appendThread}><label htmlFor="thread-append-repository">Follow-up repository alias</label><input id="thread-append-repository" name="repository" maxLength={64} required autoComplete="off"/><label htmlFor="thread-append-task">Follow-up task</label><textarea id="thread-append-task" name="task" rows={3} maxLength={262144} required/><button type="submit" disabled={threadPending}>Send follow-up</button></form></section>}
      {!thread && <div className="review-placeholder"><p className="review-kicker">YOUR NEXT CHAPTER</p><h3>Every task has a story.</h3><p>Select a work item to review its specification, recorded activity, and results.</p></div>}
      </section></div>

    </section>
    <section className="panel threads-panel" aria-labelledby="inbox-title"><div className="section-heading"><h2 id="inbox-title">Inbox</h2></div><div className="notification-list" aria-live="polite">{notifications.length ? notifications.map((item) => <article className="thread-row" key={item.id}><button className="thread-select" type="button" onClick={() => selectThread(item.thread_id)}>Thread {item.thread_id}</button><span className={`status ${item.status}`}>{item.status}</span><span className="job-meta">Completed {date(item.created_at)}</span></article>) : <p className="empty">No completed Threads yet. A notice appears here when all Jobs in a Thread reach a terminal outcome.</p>}</div></section>
  </main></div>;

  if (settingsOpen) return <><header className="topbar"><a className="brand" href="#dashboard">Factory <span>Control Plane</span></a><a href="#dashboard">Back to dashboard</a><button className="quiet" type="button" onClick={() => void logout()}>Sign out</button></header><main><HarnessSettings key={session.csrf} csrf={session.csrf || ''} /></main></>;
  return <><header className="topbar"><a className="brand" href="/ui">Factory <span>Control Plane</span></a><a href="#harness">Harness settings</a><button className="quiet" type="button" onClick={() => void logout()}>Sign out</button></header><main>{readiness}
    <div className="welcome"><div><p className="eyebrow">LOCAL JOB SERVICE</p><h1>Jobs</h1><p className="muted">Admit work, monitor safe lifecycle progress, and inspect outcomes.</p></div><button className="secondary" type="button" onClick={() => { void refreshJobs(); void refreshSchedules(); void refreshThreads(); setRecoveryRefresh((current) => current + 1); if (thread) void inspectThread(thread.id); }}>Refresh</button></div>
    <div className={`notice ${noticeTone}`} role="status" aria-live="polite">{notice}</div>
    <div className="layout"><section className="panel admission" aria-labelledby="admit-title"><h2 id="admit-title">Admit a job</h2><form onSubmit={admit}><label htmlFor="repository">Repository alias</label><input id="repository" name="repository" maxLength={64} required autoComplete="off"/><label htmlFor="task">Task</label><textarea id="task" name="task" rows={6} maxLength={262144} required/><button type="submit" disabled={admissionPending || session.execution_ready === false} className={session.execution_ready === false ? 'setup-blocked' : undefined} aria-describedby={session.execution_ready === false ? 'job-setup-help' : undefined}>{admissionPending ? 'Queueing…' : 'Queue job'}</button>{session.execution_ready === false && <p id="job-setup-help" className="muted">Submission is unavailable until Worker setup is complete. <a href="#harness">Open Harness settings</a>.</p>}</form></section>
    <section className="panel jobs-panel" aria-labelledby="jobs-title"><div className="section-heading"><h2 id="jobs-title">Recent jobs</h2><span className="muted" role="status">{loading}</span></div><div className="job-list" aria-live="polite">{jobs.length ? jobs.map((job) => <article className="job-row" key={job.id}><a className="job-link" href={`#job-${encodeURIComponent(job.id)}`} onClick={(e) => { e.preventDefault(); void inspect(job.id); }}>{job.id}</a><span className={`status ${job.status}`}>{job.status}</span><span className="job-meta">{date(job.created_at)} · Updated {date(job.updated_at)}</span></article>) : <p className="empty">No jobs yet. Submit a task to create the first job.</p>}</div></section></div>
    <section className="panel threads-panel" aria-labelledby="threads-title"><div className="section-heading"><h2 id="threads-title">Threads</h2><span className="muted" role="status">{threadLoading}</span></div><p className="muted">Browse recent Threads and select one to reopen its safe job summary.</p><div className="thread-list" aria-live="polite">{threads.length ? threads.map((item) => <article className="thread-row" key={item.id}><button className="thread-select" type="button" onClick={() => selectThread(item.id)}>{item.id}</button><span className={`status ${item.status}`}>{item.status}</span><span className="job-meta">{date(item.created_at)} · Updated {date(item.updated_at)}{item.completed_at ? ` · Completed ${date(item.completed_at)}` : ''}</span></article>) : <p className={threadPageError ? 'error' : 'empty'} role={threadPageError ? 'alert' : undefined}>{threadPageError || (threadLoading ? 'Loading Threads...' : 'No retained Threads yet.')}</p>}</div>{threadPagination.page.has_more && <button className="secondary" type="button" onClick={() => void refreshThreads('older')}>Load older Threads</button>}<h3>Start a Thread</h3><form className="thread-form" onSubmit={createThread}><label htmlFor="thread-repository">Repository alias</label><input id="thread-repository" name="repository" maxLength={64} required autoComplete="off"/><label htmlFor="thread-task">Task</label><textarea id="thread-task" name="task" rows={4} maxLength={262144} required/><button type="submit" disabled={session.execution_ready === false} className={session.execution_ready === false ? 'setup-blocked' : undefined} aria-describedby={session.execution_ready === false ? 'thread-setup-help' : undefined}>Create Thread</button>{session.execution_ready === false && <p id="thread-setup-help" className="muted">Submission is unavailable until Worker setup is complete. <a href="#harness">Open Harness settings</a>.</p>}</form>
      <div className="thread-result" aria-live="polite">{thread && <><h3 ref={threadHeading} tabIndex={-1}>Thread {thread.id}</h3><span className={`status ${thread.status}`}>{thread.status}</span>{thread.completed_at && <p className="job-meta">Completed {date(thread.completed_at)}</p>}{threadJobs.map((job) => <article className="thread-job" key={job.id}><strong>Job {job.id}</strong><span className={`status ${job.status}`}>{job.status}</span><span className="job-meta">Created {date(job.created_at)} · Updated {date(job.updated_at)}</span></article>)}</>}</div>
      {thread && !thread.completed_at && <section className="thread-controls" aria-label="Current Thread actions"><h3>Continue this Thread</h3><form className="thread-form" onSubmit={appendThread}><label htmlFor="thread-append-repository">Repository alias</label><input id="thread-append-repository" name="repository" maxLength={64} required autoComplete="off"/><label htmlFor="thread-append-task">Follow-up task</label><textarea id="thread-append-task" name="task" rows={3} maxLength={262144} required/><button type="submit" disabled={threadPending}>Append Job</button></form><button className="danger" type="button" disabled={threadPending} onClick={() => void completeThread()}>Complete Thread</button></section>}</section>
    <RecoveryCount refresh={recoveryRefresh} />
    <WorkerSessions csrf={session.csrf || ''} />
    <section className="panel schedules-panel" aria-labelledby="schedules-title"><div className="section-heading"><h2 id="schedules-title">Schedules</h2><span className="muted" role="status">{scheduleLoading}</span></div><p className="muted">Schedule tasks run on their cron times. Cron uses UTC and supports one-minute minimum recurrence.</p><form className="schedule-form" onSubmit={createSchedule}><label htmlFor="schedule-cron">Cron (UTC)</label><input id="schedule-cron" name="cron" maxLength={128} required autoComplete="off" placeholder="0 9 * * 1-5"/><span className="muted">Five fields; UTC; one-minute minimum recurrence.</span><label htmlFor="schedule-repository">Repository alias</label><input id="schedule-repository" name="repository" maxLength={64} required autoComplete="off"/><label htmlFor="schedule-task">Task</label><textarea id="schedule-task" name="task" rows={4} maxLength={262144} required/><button id="schedule-submit" type="submit" disabled={schedulePending}>Create schedule</button></form>
      <div className="schedule-list" aria-live="polite">{schedules.length ? schedules.map((schedule) => <ScheduleCard key={schedule.id} schedule={schedule} revision={scheduleRevision} csrf={session.csrf || ''} onInspect={(id) => void inspect(id)} onRefresh={refreshSchedules} onError={setNotice}/> ) : <p className="empty">No schedules are configured.</p>}</div></section>
    {detail && <JobDetail key={detail.job.id} job={detail.job} history={detail.history} csrf={session.csrf || ''} onRefresh={() => { void refreshJobs(); }} onError={setNotice} />}
  </main></>;
}

function RecoveryCount({ refresh }: { refresh: number }) {
  const [count, setCount] = useState<number | 'loading' | 'unavailable'>('loading');

  useEffect(() => {
    const controller = new AbortController();
    setCount('loading');
    async function load() {
      try {
        const summary = await api<{ recovery_needed?: unknown } | null>('/v1/operations', { signal: controller.signal });
        if (controller.signal.aborted) return;
        const value = summary?.recovery_needed;
        setCount(typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : 'unavailable');
      } catch {
        if (!controller.signal.aborted) setCount('unavailable');
      }
    }
    void load();
    return () => controller.abort();
  }, [refresh]);

  return <section className="panel" aria-labelledby="recovery-count-title">
    <div className="section-heading"><h2 id="recovery-count-title">Jobs needing recovery</h2><span role="status">{count === 'loading' ? 'Loading…' : count === 'unavailable' ? 'Unavailable' : count}</span></div>
    <p className="muted">This count does not show whether a Worker has stopped.</p>
  </section>;
}

function WorkerSessions({ csrf }: { csrf: string }) {
  const [sessions, setSessions] = useState<WorkerSession[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [loaded, setLoaded] = useState(false);
  const loadInProgress = useRef(false);
  const pageCursor = useRef<{ createdAt: string; id: string } | null>(null);
  const moreAvailable = useRef(false);

  const load = useCallback(async (older = false) => {
    if (loadInProgress.current || older && (!moreAvailable.current || !pageCursor.current)) return;
    loadInProgress.current = true;
    setLoading(true);
    setError('');
    try {
      const query = new URLSearchParams({ limit: '50' });
      if (older && pageCursor.current) {
        query.set('before_created_at', pageCursor.current.createdAt);
        query.set('before_id', pageCursor.current.id);
      }
      const page = await api<WorkerSessionPage>(`/v1/worker-sessions?${query.toString()}`, {}, csrf);
      const rows = page.sessions || [];
      setSessions((current) => older ? current.concat(rows) : rows);
      const nextCursor = page.has_more && page.next_created_at && page.next_id ? { createdAt: page.next_created_at, id: page.next_id } : null;
      pageCursor.current = nextCursor;
      moreAvailable.current = Boolean(page.has_more && nextCursor);
      setHasMore(Boolean(page.has_more && nextCursor));
      setLoaded(true);
    } catch (failure) {
      setError((failure as Error).message);
    } finally {
      loadInProgress.current = false;
      setLoading(false);
    }
  }, [csrf]);

  useEffect(() => { void load(); }, [load]);

  return <section className="panel worker-sessions-panel" aria-labelledby="worker-sessions-title">
    <div className="section-heading"><h2 id="worker-sessions-title">Worker sessions</h2><span className="muted" role="status">{loading ? 'Loading…' : ''}</span></div>
    <p className="muted">Read-only registration records. Heartbeat timestamps are advisory; they do not show whether a Worker is online or available.</p>
    {error && <p className="error" role="alert">Could not load Worker sessions: {error} <button className="secondary" type="button" disabled={loading} onClick={() => void load()}>Retry</button></p>}
    {loaded && sessions.length === 0 && !error && <p className="empty">No Worker sessions have been registered.</p>}
    {sessions.length > 0 && <div className="worker-session-table-wrap"><table className="worker-session-table"><thead><tr><th scope="col">Principal</th><th scope="col">Session ID</th><th scope="col">Stored status</th><th scope="col">Created at</th><th scope="col">Retired at</th><th scope="col">Heartbeat at (advisory)</th></tr></thead><tbody>{sessions.map((session) => <tr key={session.id}><td>{session.principal_id}</td><td>{session.id}</td><td>{session.status}</td><td><time dateTime={session.created_at}>{session.created_at}</time></td><td>{session.retired_at ? <time dateTime={session.retired_at}>{session.retired_at}</time> : '—'}</td><td>{session.heartbeat_at ? <time dateTime={session.heartbeat_at}>{session.heartbeat_at}</time> : '—'}</td></tr>)}</tbody></table></div>}
    {hasMore && <button className="secondary" type="button" disabled={loading} onClick={() => void load(true)}>Load older sessions</button>}
  </section>;
}

function ScheduleCard({ schedule, revision, csrf, onInspect, onRefresh, onError }: { schedule: Schedule; revision: number; csrf: string; onInspect: (id: string) => void; onRefresh: () => Promise<Schedule[]>; onError: (message: string, tone?: 'error' | 'success') => void }) {
  const [runs, setRuns] = useState<{ occurrence_at: string; status: string; job_id: string }[]>([]);
  const [edit, setEdit] = useState<ScheduleDefinition | null>(null);
  const [editETag, setEditETag] = useState('');
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  useEffect(() => { let active = true; void api<{ runs?: typeof runs }>(`/v1/schedules/${encodeURIComponent(schedule.id)}/runs?limit=5`, {}, csrf).then((page) => { if (active) setRuns(page.runs || []); }).catch((error) => { if (active) onError((error as Error).message); }); return () => { active = false; }; }, [schedule.id, revision, csrf, onError]);
  async function openEdit() {
    setBusy(true);
    try {
      let etag = '';
      const definition = await api<ScheduleDefinition>(`/v1/schedules/${encodeURIComponent(schedule.id)}`, {}, csrf, (response) => { etag = response.headers.get('ETag') || ''; });
      if (!etag) throw new Error('The schedule response did not include a revision ETag. Refresh and try again.');
      if (mounted.current) { setEdit(definition); setEditETag(etag); }
    } catch (error) { if (mounted.current) onError((error as Error).message); }
    finally { if (mounted.current) setBusy(false); }
  }
  async function mutate(action: 'edit' | 'pause' | 'resume' | 'remove', form?: HTMLFormElement) {
    if (busy) return;
    setBusy(true);
    try {
      let etag = editETag;
      if (action !== 'edit') {
        const latest = await onRefresh();
        const current = latest.find((item) => item.id === schedule.id);
        if (!current) throw new Error('Schedule is no longer available. The list has been refreshed.');
        etag = `"${current.revision}"`;
      }
      let body: string | undefined;
      if (action === 'edit' && form) {
        const values = new FormData(form);
        body = JSON.stringify({ action, cron: String(values.get('cron') || '').trim(), repository: String(values.get('repository') || '').trim(), task: String(values.get('task') || '') });
      } else if (action !== 'remove') body = JSON.stringify({ action });
      await api(`/v1/schedules/${encodeURIComponent(schedule.id)}`, { method: action === 'remove' ? 'DELETE' : 'PATCH', headers: { ...(body ? { 'Content-Type': 'application/json' } : {}), 'If-Match': etag }, ...(body ? { body } : {}) }, csrf);
      if (!mounted.current) return;
      setEdit(null); setEditETag(''); onError(`Schedule ${action === 'remove' ? 'removed' : action === 'pause' ? 'paused' : action === 'resume' ? 'resumed' : 'updated'}.`, 'success'); await onRefresh();
    } catch (error) {
      if (!mounted.current) return;
      const failure = error as ApiError;
      if (failure.code === 'revision_conflict' || failure.code === 'precondition_required') {
        setEdit(null); setEditETag('');
        await onRefresh();
        onError(failure.code === 'revision_conflict' ? 'Schedule changed since this view was loaded. The list is refreshed; review it and open edit again before trying again.' : 'The server requires a current revision. The list is refreshed; review it and try the action again.');
      } else onError(failure.message);
    } finally { if (mounted.current) setBusy(false); }
  }
  return <article className="schedule-row"><div className="schedule-heading"><h3>{schedule.id}</h3><span className={`status ${schedule.status}`}>{schedule.status}</span></div><p className="schedule-meta"><span className="schedule-cron">UTC · {schedule.cron}</span></p>{schedule.pending_occurrence_at && <p className="schedule-summary">Pending occurrence: {new Date(schedule.pending_occurrence_at).toISOString()}</p>}{schedule.skipped_occurrences && <p className="schedule-summary">Skipped {schedule.skipped_occurrences.count} occurrence{schedule.skipped_occurrences.count === 1 ? '' : 's'} · {new Date(schedule.skipped_occurrences.first_at).toISOString()} to {new Date(schedule.skipped_occurrences.last_at).toISOString()}</p>}<div className="actions" aria-label={`Schedule ${schedule.id} controls`}><button className="secondary" type="button" disabled={busy || schedule.status === 'removed'} onClick={() => void openEdit()}>Edit</button>{schedule.status !== 'removed' && <button className="secondary" type="button" disabled={busy} onClick={() => void mutate(schedule.status === 'paused' ? 'resume' : 'pause')}>{schedule.status === 'paused' ? 'Resume' : 'Pause'}</button>}{schedule.status !== 'removed' && <button className="danger" type="button" disabled={busy} onClick={() => { if (window.confirm('Remove this schedule? Existing Jobs are not changed.')) void mutate('remove'); }}>Remove</button>}</div>{edit && <form className="schedule-form schedule-edit" aria-label={`Edit schedule ${schedule.id}`} onSubmit={(event) => { event.preventDefault(); void mutate('edit', event.currentTarget); }}><h4>Edit schedule</h4><label htmlFor={`edit-cron-${schedule.id}`}>Cron (UTC)</label><input id={`edit-cron-${schedule.id}`} name="cron" maxLength={128} required autoComplete="off" value={edit.cron} onChange={(event) => setEdit({ ...edit, cron: event.target.value })}/><label htmlFor={`edit-repository-${schedule.id}`}>Repository alias</label><input id={`edit-repository-${schedule.id}`} name="repository" maxLength={64} required autoComplete="off" value={edit.repository} onChange={(event) => setEdit({ ...edit, repository: event.target.value })}/><label htmlFor={`edit-task-${schedule.id}`}>Task</label><textarea id={`edit-task-${schedule.id}`} name="task" rows={4} maxLength={262144} required value={edit.task} onChange={(event) => setEdit({ ...edit, task: event.target.value })}/><div className="actions"><button type="submit" disabled={busy}>Save schedule</button><button className="secondary" type="button" disabled={busy} onClick={() => { setEdit(null); setEditETag(''); }}>Cancel</button></div></form>}<h4 className="schedule-runs-title">Recent runs</h4>{runs.length === 0 ? <p className="muted">No retained runs.</p> : <ul className="schedule-runs">{runs.map((run) => <li key={run.job_id}><span className="schedule-run-time">{new Date(run.occurrence_at).toISOString()}</span><span className={`status ${run.status}`}>{run.status}</span><a className="schedule-run-link" href={`#job-${encodeURIComponent(run.job_id)}`} onClick={(e) => { e.preventDefault(); onInspect(run.job_id); }}>Job {run.job_id}</a></li>)}</ul>}</article>;
}
function JobDetail({ job, history, csrf, onRefresh, onError }: { job: Job; history: History; csrf: string; onRefresh: () => void; onError: (message: string) => void }) {
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  const field = (label: string, value?: string) => <div key={label}><span className="detail-label">{label}</span><span className="detail-value">{value || 'Not available'}</span></div>;
  const recoveryLabel = job.recovery_state === 'needs_operator' ? 'Needs operator attention' : job.recovery_state === 'not_needed' ? 'Not needed' : 'Unavailable';
  async function cancel() {
    setBusy(true);
    try {
      await api(`/v1/jobs/${encodeURIComponent(job.id)}/cancel`, { method: 'POST' }, csrf);
      onRefresh();
    } catch (error) {
      onError((error as Error).message);
    } finally {
      if (mounted.current) setBusy(false);
    }
  }
  return <section id="detail" className="panel detail" aria-labelledby="detail-title" aria-live="polite"><p className="eyebrow">JOB INSPECTION</p><h2 id="detail-title">Job {job.id}</h2><div className="detail-grid">{field('Status', job.status)}{field('Recovery', recoveryLabel)}{field('Submitted by', job.submitted_by)}{field('Created', date(job.created_at))}{field('Updated', date(job.updated_at))}{job.worker && field('Worker', job.worker.worker_id)}{job.worker && field('Worker boot', job.worker.boot_id)}{job.progress && field('Stage', `${job.progress.stage} · ${job.progress.state}`)}{job.provider && field('Pull request', `${job.provider.repository}#${job.provider.number}`)}</div>{job.recovery_state === 'needs_operator' && <p className="muted">Investigate this job before taking action. This signal does not prove the process stopped or that retrying is safe.</p>}{job.status === 'running' && job.progress && <><p>Current stage: {job.progress.stage} — {job.progress.state}</p><div className="progress-track"><span/></div></>}{job.verification && <><h3>Verification</h3>{(job.verification.checks || []).map((check) => <p key={check.name}>{check.name}: {check.outcome}</p>)}{(job.verification.limitations || []).map((limitation) => <p className="muted" key={limitation}>{limitation}</p>)}</>}{job.provider?.url && <a href={job.provider.url} target="_blank" rel="noopener noreferrer">Open pull request</a>}<h3>Lifecycle</h3>{history.events?.length ? <ol className="event-list">{history.events.map((event, index) => <li key={`${event.at}-${index}`}>{date(event.at)} · {event.type}{event.stage ? ` · ${event.stage} ${event.state || ''}` : ''}</li>)}</ol> : <p className="muted">No retained lifecycle events.</p>}{!['succeeded', 'failed', 'canceled'].includes(job.status) && <div className="actions">{['queued', 'running'].includes(job.status) && <button className="danger" type="button" disabled={busy} onClick={() => void cancel()}>Request cancellation</button>}</div>}</section>;
}

createRoot(document.getElementById('root')!).render(<StrictMode><SetupGate><App/></SetupGate></StrictMode>);

import { changeRequest, ChangeRequestContext, useChangeRequest } from './change-request';
import { Icon, IconButton, IconLink } from './icons';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { RequestPeek } from './request-peek';
import { ConfirmHost, confirmLayer } from './layer';
import { Announcer, useAnnounce, announce } from './announcer';
import { leaveToast, notify, runAction, ToastSlot, UndoShortcut } from './actions';
import { ThreadBoard, type ThreadRequest } from './thread-board';
import { ListError, LoadingRows, Page, PageNotices } from './page';
import { threadLabel, updatedAgo, type CardAction, type Thread } from './thread-card';
import { jobStatus, requestStatus, StatusChip } from './status';
import { usePeople } from './thread-owner';
import type { TicketRequest } from './request-composer';
import { boardLabels, dropQueuedWrites } from './ticket-fields';
import { useThreadEvents } from './thread-events';
import { focusCardAction, RequestReview, checkRequestTask, agentNotVerdictLimitation, checkSentence, plural, type Session, type Job, type ApproveOutcome } from './request-review';
import { SetupGate, setupOutcome } from './setup';
import { HarnessSettings } from './harness-settings';
import { GitHubSettings, useIntakeStore } from './github-settings';
import { GitLinkSettings } from './git-link-settings';
import { FolderSettings } from './folder-settings';
import { EmptyRequests, FirstRunCard } from './first-run-card';
import { factoryPromise } from './promise';
import { FirstRequestOffer, practiceProject } from './first-request';
import { DraftSetup, setupBlockedReason } from './draft-setup';
import { StartChoice, hasCodeProject, hasLinkedProject } from './start-choice';
import { IssueIntakeSettings } from './issue-intake-settings';
import { TeammatesSettings } from './teammates-settings';
import { SettingsOverview, settingsTitle, settingsSection, notificationSettings } from './settings';
import { SetupSummary, setupNeeds } from './setup-checklist';
import { SignInCode, TwoStepSettings } from './two-step';
import { LinkedSignIns, ProviderButtons, signInOutcome, startProviderSignIn } from './sign-in-providers';
import { ChoosePasswordPage } from './choose-password';
import { InvitePage } from './invite';
import { ProjectChecksSettings, chosenNoChecksLimitation, noWebPagesLimitation } from './project-checks';
import { RequestTemplatesPanel, StartFromTemplate } from './request-templates';
import { GoalPage, GoalsPage, goalIDFromHash, type GoalRef } from './goals';
import { WeeklyDigest } from './weekly-digest';
import { NotebookScreen, NotebooksPage } from './notebooks';
import { confirmLeave, hasUnsavedText } from './notebook-page';
import { readNotebooksOnce, notebookChecksSkippedLimitation, refreshNotebookRepositories } from './notebook-api';
import { notebookReviewWords } from './notebook-review';
import { RepositoryField } from './repository-field';
import { AgentField } from './agent-field';
import { NotificationChoices, useDoneAlerts } from './alerts';
import { AppShell, type ShellPage } from './app-shell';
import { InstallApp } from './install-app';
import { SchedulePicker, describeCron } from './schedule-words';
import { clearUnsentText } from './draft-storage';
import type { EntryPage } from './discussion';
import { ProjectSourceContext, useProjectSource } from './project-source';
import { ResultDestination } from './result-destination';
import { FolderProjectsContext } from './repository-field';
import './style.css';

// Limitation sentences are fixed protocol values; show each in plain words.
// The Worker records this when its sandbox, not the agent, failed. It must match LimitationSandboxUnavailable in internal/jobs/manager.go.
const sandboxUnavailableLimitation = 'The sandbox or model gateway on the Worker failed, not the agent.';
const limitationWords: Record<string, string> = {
  [agentNotVerdictLimitation]: 'The agent says it finished, but nobody has checked its work yet. Review the change before you use it.',
  'No operator-configured verification checks were run.': 'No automatic checks are set up for this project.',
  'Factory found no tests or checks to run in this project.': 'Factory found no tests or checks to run in this project.',
  [noWebPagesLimitation]: noWebPagesLimitation,
  [chosenNoChecksLimitation]: 'You can change this in Settings.',
  [notebookChecksSkippedLimitation]: notebookReviewWords,
  [sandboxUnavailableLimitation]: 'The agent did not cause this. The sandbox Factory runs agents in, or its link to the AI service, was not working. Try again in a few minutes. If it keeps happening, ask the person who runs Factory to check the sandbox.',
};

// Long IDs (UUIDs) are shortened for list rows; the full ID is in the row's title and detail view.
type History = { events?: { at: string; type: string; stage?: string; state?: string }[] };
type Schedule = { id: string; status: string; cron: string; revision: number; pending_occurrence_at?: string; skipped_occurrences?: { count: number; first_at: string; last_at: string } };
type ScheduleDefinition = { id: string; status: string; cron: string; repository: string; task: string };
type ThreadPage = { threads?: Thread[]; has_more?: boolean; next_cursor?: string; next_sequence?: number; snapshot_sequence?: number };
type ThreadPagination = { page: Omit<ThreadPage, 'threads'>; extended?: boolean; expired?: boolean };
type ThreadRead = { thread: Thread; order: number };
type ThreadReadMode = 'reset' | 'older' | 'quiet';
// BoardFollowup is a follow-up a board card sends without opening its request: a check, or Start again.
type BoardFollowup = 'check' | 'restart';
const threadListTimeoutMs = 10_000;
type Notification = { id: number; thread_id: string; title?: string; status: string; count?: number; created_at: string };
type WorkerSession = { id: string; principal_id: string; status: string; created_at: string; retired_at: string | null; heartbeat_at: string | null };
type WorkerSessionPage = { sessions?: WorkerSession[]; has_more?: boolean; next_created_at?: string; next_id?: string };
type ApiError = Error & { code?: string; status?: number };
// A not_ready answer means the server refused before running the request, so nothing was changed.
// Reads retry with these delays; writes never retry, because the person decides whether to send again.
const readRetryDelaysMs = [1000, 2000, 4000];
const notRespondingMessage = 'Factory is not responding. Check that it is running, then reload this page.';
const notReadyWriteMessage = 'Factory is starting up or busy. Nothing was sent. Try again.';
const waitBeforeRetry = (ms: number, signal?: AbortSignal | null) => new Promise<void>((resolve, reject) => {
  const onAbort = () => { window.clearTimeout(timer); reject(signal?.reason ?? new DOMException('The request was aborted.', 'AbortError')); };
  const timer = window.setTimeout(() => { signal?.removeEventListener('abort', onAbort); resolve(); }, ms);
  signal?.addEventListener('abort', onAbort, { once: true });
});
const passwordChangeRequiredEvent = 'factory:password-change-required';
const api = async <T,>(path: string, options: RequestInit = {}, csrf = '', onResponse?: (response: Response) => void): Promise<T> => {
  const method = (options.method || 'GET').toUpperCase();
  for (let attempt = 0; ; attempt++) {
    const headers = new Headers(options.headers || {});
    if (method !== 'GET') headers.set('X-CSRF-Token', csrf);
    const response = await fetch(`/ui/api${path}`, { ...options, headers, credentials: 'same-origin', cache: 'no-store' });
    onResponse?.(response);
    if (response.ok) return (response.status === 204 ? null : response.json()) as Promise<T>;
    let message = `Request failed (${response.status}).`;
    let code = '';
    try {
      const body = await response.json();
      if (body.message) message = body.message;
      if (body.error?.code) { code = body.error.code; message = body.error.message || message; }
    } catch { /* Use the bounded status message. */ }
    // A teammate who must choose a password is sent back to that screen from any other call.
    if (code === 'password_change_required') window.dispatchEvent(new Event(passwordChangeRequiredEvent));
    if (code === 'not_ready') {
      if (method !== 'GET') message = notReadyWriteMessage;
      else if (attempt < readRetryDelaysMs.length) { await waitBeforeRetry(readRetryDelaysMs[attempt], options.signal); continue; }
      else message = notRespondingMessage;
    }
    const error = new Error(message) as ApiError;
    error.code = code;
    error.status = response.status;
    throw error;
  }
};


const idempotency = () => crypto.randomUUID();
const date = (value: string) => new Date(value).toLocaleString();
const shortDate = (value: string) => new Date(value).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });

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

// A saved priority, label list or place holds over every read that started before it was saved, so a slow refresh never
// puts the old value back for a moment.
type SavedFields = Map<string, { fields: Partial<Thread>; order: number }>;
function withSaved(saved: SavedFields, thread: Thread, order: number) {
  const row = saved.get(thread.id);
  return row && order < row.order ? { ...thread, ...row.fields } : thread;
}

type Route = 'inbox' | 'workbench' | 'operations' | 'harness' | 'digest' | 'goals' | 'goal' | 'notebooks' | 'notebook' | 'account';

function decodeRequestID(value: string) {
  try { return decodeURIComponent(value); } catch { return value; }
}

function routeFromHash(hash: string): Route {
  if (hash === '#inbox-title') return 'inbox';
  if (hash === '#digest') return 'digest';
  if (hash === '#goals') return 'goals';
  if (hash.startsWith('#goal/')) return 'goal';
  if (hash === '#settings' || hash.startsWith('#settings/') || hash === '#notifications' || hash === '#alerts' || hash === '#harness' || hash === '#setup' || hash === '#ai-model' || hash === '#add-project' || hash === '#github' || hash === '#teammates') return 'harness';
  if (hash === '#notebooks' || hash === '#notebooks/new') return 'notebooks';
  if (hash.startsWith('#notebook/')) return 'notebook';
  if (hash === '#operations') return 'operations';
  if (hash === '#account') return 'account';
  return 'workbench';
}

// scrollTargets names the element each setup link scrolls to, in order of preference. GitHub settings without GitHub
// support have no connection card, so their heading is the fallback.
const scrollTargets: Record<string, string[]> = { '#setup': ['setup-checklist'], '#ai-model': ['harness-title'], '#add-project': ['add-project'], '#github': ['github-connection', 'github-title'], '#teammates': ['teammates-title'] };

const landingWaitMs = 1500;
const noFolders: string[] = [];

const themeKey = 'factory.theme';

function applyTheme(theme: string | null) {
  if (theme === 'light' || theme === 'dark') document.documentElement.dataset.theme = theme;
  else delete document.documentElement.dataset.theme;
}

try {
  applyTheme(localStorage.getItem(themeKey));
} catch {
  // Storage may be blocked. Keep following the system preference.
}

function chooseTheme(theme: string) {
  applyTheme(theme);
  try {
    localStorage.setItem(themeKey, theme);
  } catch {
    // The selection still applies to this page.
  }
}

function ThemeSwitch() {
  return (
    <div className="theme" role="radiogroup" aria-label="Theme">
      Theme
      <div className="theme-options">
        {([['Light', 'sun'], ['Dark', 'moon'], ['System', 'monitor']] as const).map(([label, icon]) => (
          <label key={icon} title={label}>
            <input type="radio" name="theme" aria-label={label} value={label.toLowerCase()}
              defaultChecked={(document.documentElement.dataset.theme ?? 'system') === label.toLowerCase()}
              onChange={event => chooseTheme(event.currentTarget.value)} />
            <Icon name={icon} />
          </label>
        ))}
      </div>
    </div>
  );
}

function App() {
  const [route, setRoute] = useState<Route>(() => routeFromHash(window.location.hash));
  const [hash, setHash] = useState(() => window.location.hash);
  const request = /^#request\/([^/]+)(\/page)?$/.exec(hash);
  const requestID = request ? decodeRequestID(request[1]) : '';
  const fullPage = Boolean(request?.[2]);
  const [unavailable, setUnavailable] = useState('');
  const [threadGoal, setThreadGoal] = useState<GoalRef | null>(null);
  // Execution readiness and connected projects change in AI model settings, so operators re-read them instead of keeping the sign-in snapshot.
  const refreshReadiness = useCallback(async () => {
    try {
      const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' });
      if (!response.ok || !mounted.current) return;
      const current: Session = await response.json();
      if (!current.authenticated || current.role !== 'operator' || typeof current.execution_ready !== 'boolean') return;
      // Connected GitHub projects are listed in the session's repositories, so they are re-read with readiness.
      setSession((previous) => {
        if (!previous.authenticated || previous.role !== 'operator' || previous.csrf !== current.csrf) return previous;
        const repositoriesChanged = JSON.stringify(previous.repositories ?? []) !== JSON.stringify(current.repositories ?? []);
        const agentsChanged = JSON.stringify(previous.agents ?? []) !== JSON.stringify(current.agents ?? []);
        const foldersChanged = JSON.stringify(previous.folder_projects ?? []) !== JSON.stringify(current.folder_projects ?? []);
        if (previous.execution_ready === current.execution_ready && !repositoriesChanged && !agentsChanged && !foldersChanged) return previous;
        return { ...previous, execution_ready: current.execution_ready, repositories: current.repositories, agents: current.agents, folder_projects: current.folder_projects };
      });
    } catch { /* Keep the last known readiness when the check cannot complete. */ }
  }, []);
  const [newRequest, setNewRequest] = useState(false);
  const lastHash = useRef(window.location.hash);
  const revertingHash = useRef(false);
  // leaving is set while a navigation the person agreed to in the leave confirm goes ahead.
  const leaving = useRef(false);
  useEffect(() => {
    // A navigation that would leave unsaved notebook text is undone unless the person agrees to leave.
    const changed = () => {
      if (revertingHash.current) {
        revertingHash.current = false;
        return;
      }
      if (leaving.current) leaving.current = false;
      else if (!lastHash.current.startsWith('#request/') && hasUnsavedText()) {
        const target = window.location.hash;
        revertingHash.current = true;
        window.location.hash = lastHash.current;
        void confirmLeave().then((ok) => {
          if (!ok) {
            setNewRequest(false);
            return;
          }
          leaving.current = true;
          window.location.hash = target;
        });
        return;
      }
      lastHash.current = window.location.hash;
      const next = routeFromHash(window.location.hash);
      setRoute(next);
      setHash(window.location.hash);
      // A banner about one request does not follow the person to another screen.
      if (next !== 'workbench') leaveToast();
      if (next === 'workbench') void refreshReadiness();
    };
    window.addEventListener('hashchange', changed);
    return () => window.removeEventListener('hashchange', changed);
  }, [refreshReadiness]);
  // A link to one setup control opens its page lower down, so the page scrolls to that control once it is drawn.
  useEffect(() => {
    const target = (scrollTargets[window.location.hash] ?? []).map((id) => document.getElementById(id)).find(Boolean);
    if (target) target.scrollIntoView({ block: 'start' });
    else if (route === 'harness' || route === 'inbox' || hash === '#workbench') window.scrollTo(0, 0);
  }, [route, hash]);
  const [session, setSession] = useState<Session>({ authenticated: false });
  // The sign-in form waits for the first session read, so a signed-in person never sees it flash before the dashboard.
  const [sessionLoaded, setSessionLoaded] = useState(false);
  // Once signed in, each page load reads the notebook list once to tell whether an operator's only projects are notebooks.
  // Such an operator opening the bare address is moved to Notebooks; an address that names a page, such as #workbench
  // from the page links, is always kept.
  const landing = useRef(true);
  const bareAddress = useRef(window.location.hash === '');
  // notebookFirst puts Notebooks and This week first in the page links. It is set only by that quick first read, before
  // any click or key press, so the links never reorder under a person who has started using the page.
  const [notebookFirst, setNotebookFirst] = useState(false);
  const [token, setToken] = useState('');
  const [username, setUsername] = useState('');
  const loginGeneration = useRef(0);
  const [loginPending, setLoginPending] = useState(false);
  // A Google or GitHub sign-in comes back to the page with its outcome, which can be the second step still to do.
  const [loginError, setLoginError] = useState(() => signInOutcome().message);
  // The notice is filled in after the first render, into a live region already on the page, so screen readers announce it.
  const [signInNotice, setSignInNotice] = useState('');
  useEffect(() => setSignInNotice(signInOutcome().notice), []);
  // secondStep is set when the password was right and the account also needs a code from its authenticator app.
  const [secondStep, setSecondStep] = useState(() => signInOutcome().secondStep);
  const [providerPending, setProviderPending] = useState('');
  const clearProviderPending = useCallback(() => setProviderPending(''), []);
  const [notice, setNoticeText] = useState('');
  const [setupNotice, setSetupNotice] = useState(() => setupOutcome().signedIn ? setupOutcome().message : '');
  const [loginHint, setLoginHint] = useState(() => setupOutcome().signedIn ? '' : setupOutcome().message);
  // A message belongs to the page that produced it, so leaving the page clears it.
  const shownRoute = useRef(route);
  useEffect(() => {
    if (shownRoute.current !== route) { shownRoute.current = route; setNoticeText(''); setSetupNotice(''); }
  }, [route]);
  // The inline notice holds a failure to read the page's data, announced each time it is set, even with the same words.
  // The result of the person's own action goes to the action toast instead, as one message.
  const setNotice = useCallback((message: string, tone: 'error' | 'success' = 'error') => {
    if (tone === 'success') { if (message) notify(message); return; }
    setNoticeText(message);
    announce(message, 'assertive');
  }, []);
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
  // The operator's GitHub, public-link and notebook state decides what an open request's note offers and what the request forms say about where the result goes.
  // It is read again when GitHub settings connect or disconnect, so the setup checklist on the same page shows the change.
  const githubVersion = useIntakeStore().version;
  const projectSource = useProjectSource(!!session.authenticated && session.role === 'operator', session.csrf ?? '', `${route === 'harness' ? hash : route}|${thread?.id ?? ''}|${githubVersion}`);
  // Read notebook names when a request opens so a notebook job is labelled while it runs.
  const [, setNotebookListVersion] = useState(0);
  useEffect(() => {
    if (!session.authenticated || !thread?.id) return;
    let active = true;
    void refreshNotebookRepositories().then(() => { if (active) setNotebookListVersion((version) => version + 1); });
    return () => { active = false; };
  }, [session.authenticated, session.role, session.csrf, thread?.id]);
  // threadReadOnly is true while the open request is a teammate's: its detail carries no controls.
  const [threadReadOnly, setThreadReadOnly] = useState(false);
  const [boardScope, setBoardScope] = useState<'mine' | 'project'>('mine');
  const [projectThreads, setProjectThreads] = useState<Thread[]>([]);
  const people = usePeople(!!session.authenticated, session.csrf ?? '');
  const [projectCursor, setProjectCursor] = useState('');
  const [projectHasMore, setProjectHasMore] = useState(false);
  const [projectStatus, setProjectStatus] = useState('');
  const [projectError, setProjectError] = useState('');
  const projectRead = useRef(0);
  // projectBusy is true while a read that shows its status runs. A quiet read asked for meanwhile is owed until it ends.
  const projectBusy = useRef(false);
  const projectOwed = useRef(false);
  const [threadReads, setThreadReads] = useState<ThreadRead[]>([]);
  const threads = useMemo(() => threadReads.map((row) => row.thread), [threadReads]);
  const [threadPagination, setThreadPagination] = useState<ThreadPagination>({ page: {} });
  // The request sent from the first-request offer; set, it hides the offer and confirms the send on that request.
  const [firstRequestID, setFirstRequestID] = useState('');
  const threadPaginationRef = useRef(threadPagination);
  const threadListRead = useRef<{ mode: ThreadReadMode; controller: AbortController } | null>(null);
  const threadReadOrder = useRef(0);
  const savedFields = useRef<SavedFields>(new Map());
  const threadDetailForeground = useRef(0);
  const threadDetailApplied = useRef(0);
  const [threadLoading, setThreadLoading] = useState('');
  const [threadPageError, setThreadPageError] = useState('');
  const [threadJobs, setThreadJobs] = useState<Job[]>([]);
  const [notifications, setNotifications] = useState<Notification[]>();
  const [inboxError, setInboxError] = useState('');
  const [lastSeen, setLastSeen] = useState(0);
  const inboxRead = useRef<AbortController | null>(null);
  const refreshInbox = useCallback(async () => {
    if (inboxRead.current) return;
    const controller = new AbortController();
    inboxRead.current = controller;
    try {
      const page = await api<{ notifications?: Notification[] }>('/v1/notifications?limit=50', { signal: controller.signal }, session.csrf);
      if (!controller.signal.aborted) {
        setNotifications(page.notifications ?? []);
        setInboxError('');
      }
    } catch {
      if (!controller.signal.aborted) setInboxError("Couldn't load Inbox.");
    } finally {
      if (inboxRead.current === controller) inboxRead.current = null;
    }
  }, [session.csrf]);
  // Completion IDs are ordered, but the API has no read receipts.
  const seenKey = session.principal_id && 'factory.inbox.lastSeen.' + session.principal_id;
  useLayoutEffect(() => {
    if (!notifications) return;
    const newest = route === 'inbox' ? Math.max(0, ...notifications.map(item => item.id)) : 0;
    let seen = newest;
    if (seenKey) {
      try {
        const value = Number(localStorage.getItem(seenKey));
        const stored = Number.isSafeInteger(value) ? value : 0;
        seen = Math.max(stored, newest);
        if (newest > stored) localStorage.setItem(seenKey, String(newest));
      } catch { /* Keep tracking this tab when browser storage is blocked. */ }
    }
    setLastSeen(previous => Math.max(previous, seen));
  }, [route, notifications, seenKey]);
  const unread = notifications?.filter(item => item.id > lastSeen).length ?? 0;
  const [threadPending, setThreadPending] = useState(false);
  const threadMutationGeneration = useRef(0);
  const mounted = useRef(true);
  const activeThreadID = useRef('');
  const threadHeading = useRef<HTMLHeadingElement>(null);
  const boardScroll = useRef<number | null>(null);
  const cardAction = useRef<{ id: string; action: CardAction } | null>(null);
  const threadSelection = useRef<{ id: string; action?: CardAction } | null>(null);
  const [threadFocus, setThreadFocus] = useState<typeof threadSelection.current>(null);
  const [schedulePending, setSchedulePending] = useState(false);
  const [scheduleFormKey, setScheduleFormKey] = useState(0);
  // A finished request's project and task, carried to the schedule form by Repeat on a schedule.
  const [schedulePrefill, setSchedulePrefill] = useState<{ repository: string; task: string } | null>(null);
  const scheduleFocusPending = useRef(false);
  useEffect(() => {
    if (route !== 'operations' || !schedulePrefill || !scheduleFocusPending.current) return;
    scheduleFocusPending.current = false;
    document.getElementById('schedules-title')?.scrollIntoView({ block: 'start' });
    document.getElementById('schedule-repeat')?.focus({ preventScroll: true });
  }, [route, schedulePrefill]);
  const scheduleKey = useRef('');
  const stream = useRef<EventSource | null>(null);
  const refreshTimer = useRef<number | undefined>(undefined);
  const appendAttempt = useRef<{ thread: string; fingerprint: string; key: string } | null>(null);
  const boardFollowupAttempt = useRef<{ thread: string; kind: BoardFollowup; key: string } | null>(null);
  const scheduleAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const admissionAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const scheduleGeneration = useRef(0);
  const jobRefreshGeneration = useRef(0);
  const scheduleRefreshGeneration = useRef(0);
  const alerts = useDoneAlerts(threads, selectThread, session.csrf ?? '');
  const refreshJobs = useCallback(async () => {
    const generation = ++jobRefreshGeneration.current;
    setLoading('Refreshing…');
    try {
      const page = await api<{ jobs?: Job[] }>('/v1/jobs?newest=true&limit=50', {}, session.csrf);
      if (generation !== jobRefreshGeneration.current || !mounted.current) return;
      setJobs(page.jobs || []);
      setLoading('');
      if (activeSelection.current) await inspect(activeSelection.current, false);
    } catch (error) { if (generation === jobRefreshGeneration.current && mounted.current) { setLoading(''); setNotice((error as Error).message); } }
    // inspect is a new function each render; depending on it would rebuild this callback and restart polling every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.csrf, setNotice]);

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
      setThreadLoading(older ? 'Loading older requests…' : 'Refreshing…');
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
      const incoming = (summaries ?? []).map((thread) => ({ thread: withSaved(savedFields.current, thread, order), order }));
      setThreadReads((rows) => mergeThreadReads(rows, incoming, keepHistory ? 'quiet' : older ? 'older' : 'reset'));
      setThreadPageError('');
      if (!keepHistory) updatePagination({ page, extended: older });
    } catch (error) {
      if (!current() || quiet) return;
      if (!controller.signal.aborted && owner && older && (error as ApiError).code === 'invalid_request') {
        updatePagination({ ...pagination, expired: true });
      } else {
        const message = controller.signal.aborted ? 'Loading requests timed out. Try again.' : (error as Error).message;
        setThreadPageError(message);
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
  }, [session.csrf, setNotice]);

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
    void fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' }).then((response) => response.json()).then((value: Session) => {
      // A sign-in that started meanwhile owns the session; a late initial read must not sign it out.
      if (loginGeneration.current === 0) setSession(value);
    }).catch(() => undefined).finally(() => setSessionLoaded(true));
  }, []);
  useEffect(() => {
    if (!landing.current || !session.authenticated || session.must_change_password) return;
    // The list is read once per page load; the opened page shows meanwhile, exactly as before.
    landing.current = false;
    const repositories = session.repositories ?? [];
    if (session.role !== 'operator' || hasLinkedProject(repositories, session.folder_projects ?? [])) return;
    // Only a quick answer counts: a click or key press, or a list slower than the short wait, keeps the page and the usual links.
    const controller = new AbortController();
    const stop = () => controller.abort();
    const timer = window.setTimeout(stop, landingWaitMs);
    window.addEventListener('pointerdown', stop, true);
    window.addEventListener('keydown', stop, true);
    readNotebooksOnce(controller.signal)
      .then((notebooks) => {
        if (controller.signal.aborted || !mounted.current) return;
        if (notebooks.length === 0 || hasCodeProject(repositories, notebooks)) return;
        setNotebookFirst(true);
        if (!bareAddress.current || window.location.hash !== '') return;
        window.history.replaceState(null, '', '#notebooks');
        lastHash.current = '#notebooks';
        setHash('#notebooks');
        setRoute('notebooks');
      })
      .catch(() => undefined)
      .finally(() => {
        window.clearTimeout(timer);
        window.removeEventListener('pointerdown', stop, true);
        window.removeEventListener('keydown', stop, true);
      });
  }, [session.authenticated, session.must_change_password, session.role, session.repositories, session.folder_projects]);
  useEffect(() => {
    const requireChange = () => setSession((previous) => previous.authenticated && !previous.must_change_password ? { ...previous, must_change_password: true } : previous);
    window.addEventListener(passwordChangeRequiredEvent, requireChange);
    return () => window.removeEventListener(passwordChangeRequiredEvent, requireChange);
  }, []);
  const { live: threadsLive, refresh: readBoardAgain } = useThreadEvents(session.authenticated && !session.must_change_password, refreshFromEvents);
  useEffect(() => {
    if (!session.authenticated || session.must_change_password) return;
    if (session.role === 'operator') { void refreshJobs(); void refreshSchedules(); }
    void refreshThreads();
    void refreshInbox();
    let active = true;
    async function checkSubmitterSession() {
      try {
        const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' });
        if (!response.ok || !active || !mounted.current) return false;
        const current: Session = await response.json();
        if (!active || !mounted.current) return false;
        if (current.authenticated && current.role === session.role && current.csrf === session.csrf) {
          // A submitter cannot change settings, but the operator's setup changes whether their sends are blocked, so the same check re-reads it.
          if (typeof current.execution_ready === 'boolean') { const ready = current.execution_ready; setSession((previous) => previous.execution_ready === ready ? previous : { ...previous, execution_ready: ready }); }
          return true;
        }
        // Another tab may have replaced the shared cookie. Do not carry this tab's state, including unsent text, into that session.
        clearUnsentText();
        window.location.reload();
      } catch { /* A transient connection failure does not invalidate local drafts. */ }
      return false;
    }
    const checkOnFocus = () => { void checkSubmitterSession(); };
    if (session.role === 'submitter') window.addEventListener('focus', checkOnFocus);
    else if (session.role === 'operator') window.addEventListener('focus', refreshReadiness);
    let ticks = 0;
    const timer = window.setInterval(async () => {
      // While the server sends ticket events, the timed read of the list is only a slow safety net.
      const listDue = ++ticks % 6 === 0 || !threadsLive.current;
      if (session.role === 'submitter') {
        if (!await checkSubmitterSession()) return;
        if (listDue) void refreshThreads('quiet');
      } else if (session.role === 'operator') { void refreshJobs(); void refreshSchedules(); if (listDue) void refreshThreads('quiet'); void refreshReadiness(); }
      void refreshInbox();
      if (activeThreadID.current) void inspectThread(activeThreadID.current, undefined, true);
    }, 5000);
    return () => {
      active = false;
      inboxRead.current?.abort();
      inboxRead.current = null;
      const read = threadListRead.current;
      threadListRead.current = null;
      read?.controller.abort();
      window.removeEventListener('focus', checkOnFocus);
      window.removeEventListener('focus', refreshReadiness);
      window.clearInterval(timer);
    };
    // inspectThread is a new function each render; depending on it would restart the session timers every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.authenticated, session.role, session.csrf, session.must_change_password, refreshJobs, refreshSchedules, refreshThreads, refreshReadiness, refreshInbox]);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      stream.current?.close();
      window.clearTimeout(refreshTimer.current);
    };
  }, []);

  // refreshFromEvents reads what a ticket event says changed. It answers false while the list is already being read, so
  // the event is not lost.
  function refreshFromEvents(ids?: string[]) {
    if (threadListRead.current) return false;
    void refreshThreads('quiet');
    if (boardScope === 'project') void loadProjectThreads(false, true);
    if (activeThreadID.current && (!ids || ids.includes(activeThreadID.current))) void inspectThread(activeThreadID.current, undefined, true);
    return true;
  }

  async function login(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (loginPending) return; const generation = ++loginGeneration.current; mounted.current = true; setLoginPending(true); setLoginError(''); setSignInNotice(''); const value = token; setToken('');
    try {
      const response = await fetch('/ui/login', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams(session.password_login ? { username, password: value } : { token: value }), cache: 'no-store' });
      if (response.status === 429) { const text = (await response.text()).trim(); throw new Error(text.startsWith('Too many sign-in attempts.') ? text : 'Too many sign-in attempts. Try again in a minute.'); }
      if (!response.ok) throw new Error(session.password_login ? 'Username or password was not accepted.' : 'This enabled account token was not accepted.');
      const newSession = await response.json();
      if (mounted.current && loginGeneration.current === generation) {
        setLoginHint('');
        if (newSession.second_step) setSecondStep(true);
        else setSession({ ...newSession, password_login: session.password_login });
      }
    } catch (error) { if (mounted.current && loginGeneration.current === generation) setLoginError((error as Error).message); }
    finally { if (mounted.current && loginGeneration.current === generation) setLoginPending(false); }
  }
  async function providerSignIn(provider: string) {
    setProviderPending(provider); setLoginError(''); setLoginHint(''); setSignInNotice('');
    const refused = await startProviderSignIn(provider, { purpose: 'sign-in' });
    if (!refused || !mounted.current) return;
    setProviderPending(''); setLoginError(refused.message);
  }
  // A password change keeps this session, so the page reads the full session again instead of signing in.
  async function finishPasswordChange() {
    try {
      const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' });
      const current: Session = await response.json();
      if (response.ok && current.authenticated && !current.must_change_password) { setSession(current); return; }
    } catch { /* Fall through: the page still needs to leave the password screen. */ }
    setSession((previous) => ({ ...previous, must_change_password: false }));
  }
  async function logout() {
    mounted.current = false;
    dropQueuedWrites();
    const read = threadListRead.current;
    threadListRead.current = null;
    read?.controller.abort();
    try { await fetch('/ui/logout', { method: 'POST', credentials: 'same-origin', headers: { 'X-CSRF-Token': session.csrf || '' }, cache: 'no-store' }); }
    finally {
      stream.current?.close(); stream.current = null; activeSelection.current = ''; selectionGeneration.current++; activeThreadID.current = ''; threadMutationGeneration.current++; loginGeneration.current++; jobRefreshGeneration.current++; scheduleRefreshGeneration.current++; scheduleGeneration.current++;
      clearUnsentText(); setThreadPending(false); setSession({ authenticated: false, password_login: session.password_login, sign_in_providers: session.sign_in_providers }); setNotebookFirst(false); setDetail(null); setNotifications(undefined); setInboxError(''); setLastSeen(0); setThread(null); setThreadReads([]); projectRead.current++; projectBusy.current = false; projectOwed.current = false; setBoardScope('mine'); setProjectThreads([]); setProjectStatus(''); setProjectError(''); threadPaginationRef.current = { page: {} }; setThreadPagination(threadPaginationRef.current); setThreadLoading(''); setThreadPageError(''); setThreadJobs([]); setSchedules([]); setNotice(''); setSetupNotice(''); setFirstRequestID('');
      threadSelection.current = null;
      appendAttempt.current = null; scheduleAttempt.current = null; scheduleKey.current = ''; admissionAttempt.current = null; setAdmissionPending(false);
    }
  }
  async function admit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (admissionPending || session.execution_ready === false) return; setAdmissionPending(true); setNotice(''); const formElement = event.currentTarget; const form = new FormData(formElement); const agent = String(form.get('agent') || ''); const input = { repository: String(form.get('repository') || '').trim(), task: String(form.get('task') || ''), ...(agent ? { agent } : {}) }; const fingerprint = JSON.stringify(input);
    if (!admissionAttempt.current || admissionAttempt.current.fingerprint !== fingerprint) admissionAttempt.current = { fingerprint, key: idempotency() };
    const key = admissionAttempt.current.key;
    try {
      const outcome = await runAction({ label: 'Request sent.', run: () => api<{ job: Job }>('/v1/jobs', { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: fingerprint }, session.csrf) });
      // A not_ready answer may mean AI model setup is not finished after all, so readiness is re-read and the reason shows if so.
      if (!outcome.ok) { if ((outcome.error as ApiError).code === 'not_ready') void refreshReadiness(); return; }
      if (!mounted.current || admissionAttempt.current?.key !== key) return;
      admissionAttempt.current = null; formElement.reset(); await refreshJobs(); await inspect(outcome.value.job.id);
    }
    finally { if (mounted.current) setAdmissionPending(false); }
  }
  // The first request's page says it was sent in place, so that send leaves no toast (sentShown).
  async function queueDraft(request: ThreadRequest, key: string, goalID?: string, sentShown = false) {
    const generation = loginGeneration.current;
    const result = await api<{ thread: Thread; job: Job }>('/v1/threads', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify(request),
    }, session.csrf);
    if (!mounted.current || loginGeneration.current !== generation) return;
    // The request exists now, so a failed goal attach is reported rather than retried as a new request.
    let attached = true;
    if (goalID) {
      try {
        await api(`/v1/threads/${encodeURIComponent(result.thread.id)}/goal`, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ goal_id: goalID }) }, session.csrf);
      } catch {
        attached = false;
      }
    }
    // One message says how the send went, including a goal that could not be attached.
    if (attached) { if (!sentShown) notify(`Sent: ${shorten(request.task)}`); }
    else notify('Your request was sent, but it could not be added to the goal. Try again from the request page.', 'error');
    selectThread(result.thread.id);
    void refreshThreads('quiet');
    return result.thread.id;
  }
  // addTicket adds a ticket that no agent works on yet. It stays on the board, in Todo, until someone assigns an agent or completes it.
  async function addTicket(ticket: TicketRequest, key: string, goalID?: string, quiet = false) {
    const generation = loginGeneration.current;
    const result = await api<{ thread: Thread }>('/v1/threads', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify({ ...ticket, start: false }),
    }, session.csrf);
    if (!mounted.current || loginGeneration.current !== generation) return;
    let attached = true;
    if (goalID) {
      try {
        await api(`/v1/threads/${encodeURIComponent(result.thread.id)}/goal`, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ goal_id: goalID }) }, session.csrf);
      } catch {
        attached = false;
      }
    }
    // Quick add shows the card right under its field, so it only reads the result out.
    if (attached && quiet) announce(`Added: ${shorten(ticket.task)}`);
    else if (attached) notify(`Added: ${shorten(ticket.task)}`);
    else notify('Your ticket was added, but it could not be added to the goal. Try again from its page.', 'error');
    setThreadReads((rows) => rows.some((row) => row.thread.id === result.thread.id) ? rows : [{ thread: result.thread, order: ++threadReadOrder.current }, ...rows]);
    void refreshThreads('quiet');
    if (boardScope === 'project') void loadProjectThreads(false, true);
  }
  // loadProjectThreads reads the teammate-visible listing of every request in the projects this submitter may read.
  // quiet reads the newest page after a change by someone else: it shows no status and keeps older rows already loaded.
  async function loadProjectThreads(older = false, quiet = false) {
    if (quiet && projectBusy.current) { projectOwed.current = true; return; }
    const read = ++projectRead.current;
    const order = ++threadReadOrder.current;
    if (!quiet) {
      projectBusy.current = true;
      setProjectError('');
      setProjectStatus(older ? 'Loading older requests…' : 'Loading requests…');
    }
    try {
      const cursor = older && projectCursor ? `&cursor=${encodeURIComponent(projectCursor)}` : '';
      const page = await api<{ threads: Thread[]; has_more: boolean; next_cursor?: string }>(`/v1/threads?scope=project${cursor}`, {}, session.csrf);
      if (read !== projectRead.current || !mounted.current) return;
      const incoming = (page.threads ?? []).map((row) => withSaved(savedFields.current, row, order));
      if (quiet) {
        if (projectThreads.length > incoming.length && page.has_more) {
          setProjectThreads((rows) => [...incoming, ...rows.filter((row) => !incoming.some((known) => known.id === row.id))]);
          return;
        }
      }
      setProjectThreads((rows) => older ? [...rows, ...incoming.filter((row) => !rows.some((known) => known.id === row.id))] : incoming);
      setProjectCursor(page.next_cursor ?? '');
      setProjectHasMore(page.has_more);
      projectBusy.current = false;
      setProjectStatus('');
    } catch (error) {
      if (read === projectRead.current && !quiet) { projectBusy.current = false; setProjectStatus(''); setProjectError((error as Error).message); }
    }
  }
  useEffect(() => {
    if (projectStatus || !projectOwed.current) return;
    projectOwed.current = false;
    if (boardScope === 'project') void loadProjectThreads(false, true);
    // Only the end of a read that showed its status pays the owed one.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [projectStatus]);
  useEffect(() => {
    if (!newRequest || fullPage || route !== 'workbench') return;
    document.getElementById('board-new-request')?.click();
    setNewRequest(false);
  }, [newRequest, route, fullPage]);

  function chooseScope(scope: 'mine' | 'project') {
    setBoardScope(scope);
    if (scope === 'project') void loadProjectThreads(false);
  }

  async function inspectThread(id: string, selection?: { id: string }, quiet = false) {
    const generation = threadMutationGeneration.current;
    const order = ++threadReadOrder.current;
    if (!quiet) threadDetailForeground.current = order;
    // A poll only supersedes a pending selection once it supplies usable detail.
    const current = () => generation === threadMutationGeneration.current && activeThreadID.current === id && mounted.current
      && order >= threadDetailForeground.current && order >= threadDetailApplied.current;
    try {
      const result = await api<{ thread: Thread; jobs?: Job[]; read_only?: boolean; goal?: GoalRef | null }>(`/v1/threads/${encodeURIComponent(id)}`, {}, session.csrf);
      if (!current()) return;
      if (result.thread.id !== id) throw new Error('Request details did not match the requested request.');
      threadDetailApplied.current = order;
      const read = withSaved(savedFields.current, result.thread, order);
      setUnavailable('');
      setThread(read);
      setThreadGoal(result.goal ?? null);
      setThreadReadOnly(result.read_only === true);
      setThreadJobs(result.jobs || []);
      const incoming = { thread: read, order };
      setThreadReads((rows) => rows.map((row) => row.thread.id === id ? newestThreadRead(row, incoming) : row));
      const pending = threadSelection.current;
      if (pending?.id === id) setThreadFocus(pending);
    } catch (error) {
      if (quiet) return;
      if (mounted.current && selection && threadSelection.current === selection && (current() || session.role === 'operator')) threadSelection.current = null;
      if (current()) {
        if (selection && thread?.id !== id) setUnavailable(id);
        else setNotice((error as Error).message);
      }
    }
  }
  // applyAssignee shows a saved assignee on the open request and on its board cards. An agent that started work moves
  // the request out of Todo, so the list and the open request are read again.
  function applyAssignee(id: string, fields: Partial<Thread>) {
    setThread((current) => current && current.id === id ? { ...current, ...fields } : current);
    setThreadReads((rows) => rows.map((row) => row.thread.id === id ? { ...row, thread: { ...row.thread, ...fields } } : row));
    setProjectThreads((rows) => rows.map((row) => row.id === id ? { ...row, ...fields } : row));
    if (fields.status === undefined) return;
    if (activeThreadID.current === id) { threadMutationGeneration.current++; void inspectThread(id); }
    void refreshThreads('quiet');
    if (boardScope === 'project') void loadProjectThreads(false);
  }
  const assign = { people, agents: session.agents, csrf: session.csrf || '', changed: applyAssignee, saved: applySaved, refused: readBoardAgain, labels: boardLabels([...threads, ...projectThreads]) };
  // applyDueDate shows a saved due date on the open request and on its board cards.
  function applyDueDate(id: string, fields: Partial<Thread>) {
    setThread((current) => current && current.id === id ? { ...current, ...fields } : current);
    setThreadReads((rows) => rows.map((row) => row.thread.id === id ? { ...row, thread: { ...row.thread, ...fields } } : row));
    setProjectThreads((rows) => rows.map((row) => row.id === id ? { ...row, ...fields } : row));
  }

  // applySaved shows a saved priority, label list or place, and keeps it over reads that started earlier.
  function applySaved(id: string, fields: Partial<Thread>) {
    savedFields.current.set(id, { fields: { ...savedFields.current.get(id)?.fields, ...fields }, order: ++threadReadOrder.current });
    applyDueDate(id, fields);
  }

  function selectThread(id: string, action?: CardAction) {
    cardAction.current = action ? { id, action } : null;
    const target = '#request/' + encodeURIComponent(id);
    if (window.location.hash === target) {
      openThread(id);
      return;
    }
    if (routeFromHash(window.location.hash) !== 'workbench') {
      window.location.hash = target;
      return;
    }
    // Replace rather than stack peeks. Only our own board entries are safe to go back to.
    if (window.location.hash.startsWith('#request/')) history.replaceState(history.state, '', target);
    else {
      if (!window.location.hash) history.replaceState(null, '', '#workbench');
      boardScroll.current = window.scrollY;
      history.pushState({ fromBoard: true }, '', target);
    }
    lastHash.current = target;
    setHash(target);
  }
  function closePeek() {
    if (history.state?.fromBoard) history.back();
    else window.location.replace('#workbench');
  }
  function openThread(id: string) {
    setUnavailable('');
    leaveToast(`thread:${id}`);
    const selection = { id, action: cardAction.current?.id === id ? cardAction.current.action : undefined };
    cardAction.current = null;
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
  useEffect(() => {
    if (!session.authenticated || session.must_change_password) return;
    const previous = activeThreadID.current;
    if (requestID) {
      if (fullPage) {
        boardScroll.current = null;
        window.scrollTo(0, 0);
      }
      if (previous !== requestID) openThread(requestID);
      else threadHeading.current?.focus({ preventScroll: true });
    } else if (previous) {
      activeThreadID.current = '';
      threadMutationGeneration.current++;
      threadSelection.current = null;
      setThreadFocus(null);
      setThread(null);
      setThreadJobs([]);
      if (route === 'workbench' && boardScroll.current !== null) window.scrollTo(0, boardScroll.current);
      boardScroll.current = null;
    }
    // openThread is a new function each render; only a route or session change should open or close a request.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [requestID, fullPage, session.authenticated, session.must_change_password, route]);
  const renderedThreadID = thread?.id;
  useEffect(() => {
    const heading = threadHeading.current;
    if (!heading || !mounted.current || !threadFocus || threadFocus !== threadSelection.current || renderedThreadID !== threadFocus.id) return;
    threadSelection.current = null;
    heading.focus({ preventScroll: true });
    heading.closest('.request-peek')?.scrollTo(0, 0);
    if (threadFocus.action) focusCardAction(heading, threadFocus.action);
    // Narrowing the board can move the selected lane to a second row.
    if (window.matchMedia('(min-width: 1200px)').matches) {
      document.querySelector('.ticket.is-selected')?.scrollIntoView({ block: 'nearest' });
    }
  }, [threadFocus, renderedThreadID, route]);
  const readEntries = useCallback((id: string, cursor: string, signal: AbortSignal) =>
    api<EntryPage>('/v1/threads/' + encodeURIComponent(id) + '/entries?limit=100' + (cursor ? '&after=' + encodeURIComponent(cursor) : ''), { signal }), []);
  async function sendComment(text: string, key: string, steerJob?: string) {
    if (!thread || activeThreadID.current !== thread.id || threadPending) return false;
    const id = thread.id;
    setThreadPending(true);
    try {
      const outcome = await runAction({
        label: (result) => result.started_job_id ? thread.status === 'needs_answer' ? 'Answer sent. The agent is working on it.' : 'Follow-up sent. It appears below.' : steerJob ? 'Steer note saved.' : 'Comment added.',
        run: () => api<{ started_job_id?: string }>('/v1/threads/' + encodeURIComponent(id) + '/comments', {
          method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify({ body: text, steer_job_id: steerJob }),
        }, session.csrf),
      });
      if (!outcome.ok) return false;
      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        await inspectThread(id);
        void refreshThreads('quiet');
      }
      return true;
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  // postFollowup adds a follow-up Job to a request. body is the JSON follow-up; key keeps a retried send from adding a second Job.
  const postFollowup = (id: string, body: string, key: string) => api<{ job: Job; replayed: boolean }>(`/v1/threads/${encodeURIComponent(id)}/jobs`, { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body }, session.csrf);
  // followupFromBoard sends a follow-up from a board card without opening the request: the request page's check
  // follow-up for a finished card, or the latest task again (Start again) for a stopped one. The card has no project or
  // task, so the request is read first for them. A failed send keeps its key, so a retry cannot add a second Job.
  async function followupFromBoard(id: string, kind: BoardFollowup) {
    const detail = await api<{ jobs?: Job[] }>(`/v1/threads/${encodeURIComponent(id)}`, {}, session.csrf);
    const specification = [...(detail.jobs ?? [])].reverse().find((job) => job.specification)?.specification;
    const task = kind === 'check' ? checkRequestTask : specification?.task;
    if (!specification?.repository || !task) throw new Error(kind === 'check' ? 'Open the request to ask Factory to check it.' : 'Open the request to start it again.');
    const body = JSON.stringify({ repository: specification.repository, task });
    const attempt = boardFollowupAttempt.current;
    if (attempt?.thread !== id || attempt.kind !== kind) boardFollowupAttempt.current = { thread: id, kind, key: idempotency() };
    try {
      await postFollowup(id, body, boardFollowupAttempt.current!.key);
    } catch (error) {
      if ((error as ApiError).code === 'thread_closed') { void refreshThreads('quiet'); throw new Error('This request is already completed.', { cause: error }); }
      throw error;
    }
    boardFollowupAttempt.current = null;
    if (!mounted.current) return;
    if (activeThreadID.current === id) { threadMutationGeneration.current++; void inspectThread(id); }
    void refreshThreads('quiet');
    if (boardScope === 'project') void loadProjectThreads(false);
  }
  // Start again, Check and Stop and send are explicit Job actions, not comments.
  async function sendFollowup(input: { repository: string; task: string; agent?: string }, notice?: string): Promise<boolean> {
    if (!thread || activeThreadID.current !== thread.id || thread.completed_at || threadPending) return false;
    const fingerprint = JSON.stringify(input);
    if (!appendAttempt.current || appendAttempt.current.thread !== thread.id || appendAttempt.current.fingerprint !== fingerprint) appendAttempt.current = { thread: thread.id, fingerprint, key: idempotency() };
    const id = thread.id; const key = appendAttempt.current.key; setThreadPending(true);
    try {
      const outcome = await runAction({
        label: (result) => notice ?? (result.replayed ? 'That follow-up was already sent.' : 'Follow-up sent. It appears below.'),
        run: async () => {
          try { return await postFollowup(id, fingerprint, key); }
          catch (error) {
            if ((error as ApiError).code !== 'thread_closed') throw error;
            if (activeThreadID.current === id && mounted.current) await inspectThread(id);
            throw new Error('This request is already completed. Its current state has been refreshed.', { cause: error });
          }
        },
      });
      if (!outcome.ok) return false;

      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        appendAttempt.current = null;
        await inspectThread(id);
        void refreshThreads('quiet');
      }
      return true;
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  async function completeThread() {
    if (!thread || thread.completed_at || threadPending) return; const id = thread.id; setThreadPending(true);
    try {
      const outcome = await runAction({
        label: 'Request marked complete.',
        run: async () => {
          try { await api(`/v1/threads/${encodeURIComponent(id)}/complete`, { method: 'POST' }, session.csrf); }
          catch (error) {
            if ((error as ApiError).code !== 'thread_closed') throw error;
            if (activeThreadID.current === id && mounted.current) await inspectThread(id);
            throw new Error('This request is already completed. Its current state has been refreshed.', { cause: error });
          }
        },
      });
      if (outcome.ok && activeThreadID.current === id && mounted.current) { threadMutationGeneration.current++; await inspectThread(id); }
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  // approveThread merges the request's pull request on GitHub. A refusal comes back with the server's plain words for the sheet to show.
  async function approveThread(): Promise<ApproveOutcome> {
    if (!thread || thread.completed_at) return { ok: false, code: 'thread_closed', message: 'This request is already completed.' };
    const id = thread.id; setThreadPending(true);
    try {
      const outcome = await runAction({
        inlineFailure: true,
        label: (result) => `Approved. Pull request #${result.number} merged.`,
        run: async () => {
          await api(`/v1/threads/${encodeURIComponent(id)}/merge`, { method: 'POST' }, session.csrf);
          return { number: threadJobs.at(-1)?.pull_request?.number ?? 0 };
        },
      });
      if (!outcome.ok) {
        const error = outcome.error as ApiError;
        return { ok: false, code: error.code ?? '', message: error.code ? error.message : 'Factory could not reach GitHub. Try again in a minute.' };
      }
      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        await inspectThread(id);
        void refreshThreads('quiet');
        if (boardScope === 'project') void loadProjectThreads(false);
      }
      return { ok: true };
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  // repeatOnSchedule opens Tasks and schedules with the schedule form filled in from a finished request.
  function repeatOnSchedule(repository: string, task: string) {
    setSchedulePrefill({ repository, task });
    scheduleFocusPending.current = true;
    setScheduleFormKey((value) => value + 1);
    window.location.hash = '#operations';
  }
  async function createSchedule(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (schedulePending) return; setNotice(''); const formElement = event.currentTarget; const form = new FormData(formElement);
    const input = { cron: String(form.get('cron') || '').trim(), repository: String(form.get('repository') || '').trim(), task: String(form.get('task') || '') }; const fingerprint = JSON.stringify(input);
    if (!scheduleAttempt.current || scheduleAttempt.current.fingerprint !== fingerprint) scheduleAttempt.current = { fingerprint, key: idempotency() };
    const key = scheduleAttempt.current.key;
    scheduleKey.current = key;
    setSchedulePending(true);
    try {
      const runs = describeCron(input.cron).replace(/^./, (first) => first.toLowerCase());
      const outcome = await runAction({
        label: (response) => response.replayed ? `Schedule was already created. It runs ${runs}.` : `Schedule created. It runs ${runs}.`,
        run: () => api<{ schedule: { id: string }; replayed?: boolean }>('/v1/schedules', { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: fingerprint }, session.csrf),
      });
      if (!outcome.ok || !mounted.current || scheduleAttempt.current?.key !== key) return;
      formElement.reset(); setSchedulePrefill(null); setScheduleFormKey((value) => value + 1); scheduleAttempt.current = null; scheduleKey.current = ''; setSchedulePending(false); await refreshSchedules();
    }
    finally { if (mounted.current && scheduleKey.current === key) setSchedulePending(false); }
  }

  const notificationLabel = (item: Notification) => { const match = threads.find((row) => row.id === item.thread_id); return match ? threadLabel(match) : item.title || `Request from ${date(item.created_at)}`; };

  // A new operator with a ready AI model and no requests is offered one ready-made request to the practice project.
  // threadPagination gains extended after the first list read, so the offer never shows before the list is known.
  const firstRequest = session.role === 'operator' && session.execution_ready === true && !firstRequestID && 'extended' in threadPagination
    && threads.length === 0 && (session.repositories ?? []).includes(practiceProject)
    ? <FirstRequestOffer onSend={async (task, key) => {
      setFirstRequestID(await queueDraft({ repository: practiceProject, task }, key, undefined, true) ?? '');
    }}/> : null;
  const readiness = session.execution_ready === false ? <SetupSummary needs={['an AI model']} /> : null;
  useAnnounce(!sessionLoaded && 'Opening Factory', 'polite', 1000);
  useAnnounce(signInNotice);
  useAnnounce(loginHint);
  useAnnounce(loginError, 'assertive');
  useAnnounce(setupNotice);
  // A message is read when it changes, so a failed refresh that repeats the same words is read once.
  useAnnounce(!!requestID && thread?.id !== requestID && unavailable !== requestID && 'Loading request', 'polite', 1000);
  useAnnounce(!!requestID && thread?.id !== requestID && unavailable === requestID && 'This request is not available.', 'assertive');
  useAnnounce(threadPageError, 'assertive');
  useAnnounce(boardScope === 'project' && projectError, 'assertive');
  useAnnounce((route === 'inbox' || (route === 'workbench' && session.role === 'submitter')) && inboxError, 'assertive');
  useAnnounce(route === 'inbox' && !inboxError && !notifications && 'Loading Inbox', 'polite', 1000);
  useAnnounce(route === 'workbench' && !!threadLoading && !threads.length && 'Loading requests', 'polite', 1000);

  if (sessionLoaded && session.authenticated && session.must_change_password)
    return <ChoosePasswordPage csrf={session.csrf || ''} onChanged={() => void finishPasswordChange()} onSignOut={() => void logout()} />;
  if (!sessionLoaded) return <><header className="topbar"><div className="brand-group"><a className="brand" href="/ui">Factory</a></div></header><main><p className="session-opening" data-message="note">Opening Factory…</p></main></>;
  if (!session.authenticated)
    return (
      <>
        {secondStep && <header className="topbar"><a className="brand" href="/ui">Factory</a></header>}
        <main>
          {secondStep ? (
            <SignInCode<Session>
              onSignedIn={(signedIn) => { setSecondStep(false); setLoginError(''); setSession({ ...signedIn, password_login: session.password_login }); }}
              onStartOver={(message) => { setSecondStep(false); setLoginError(message); }}
            />
          ) : (
          <section className="panel narrow" aria-labelledby="login-title">
            <a className="brand" href="/ui">Factory</a>
            <p className="login-promise">{factoryPromise}</p>
            <h1 id="login-title">Sign in</h1>
            <p className="sign-in-notice" data-message="note">{signInNotice}</p>
            {loginHint && (
              <p className="notice success" data-message="note">
                {loginHint}
              </p>
            )}
            <p className="muted">
              {session.password_login
                ? 'Use your Factory username and password.'
                : 'Use your enabled account token. It is held only in this form and is not saved.'}
            </p>
            <form onSubmit={login}>
              {session.password_login && (
                <>
                  <label htmlFor="username">Username</label>
                  <input
                    id="username"
                    name="username"
                    autoComplete="username"
                    required
                    maxLength={64}
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                  />
                </>
              )}
              <label htmlFor="token">{session.password_login ? 'Password' : 'Access token'}</label>
              <input
                id="token"
                name={session.password_login ? 'password' : 'token'}
                type="password"
                autoComplete="current-password"
                maxLength={1024}
                required
                value={token}
                onChange={(e) => setToken(e.target.value)}
              />
              <button type="submit" disabled={loginPending}>
                Sign in
              </button>
            </form>
            <ProviderButtons providers={session.sign_in_providers ?? []} pending={providerPending} onChoose={(provider) => void providerSignIn(provider)} onBack={clearProviderPending} />
            <p className="error" data-message="error">
              {loginError}
            </p>
            <InstallApp place="sign-in" />
          </section>
          )}
        </main>
      </>
    );

  // A submitter has no settings except their own Notifications section.
  const submitterBlocked = route === 'operations' || (route === 'harness' && settingsSection(hash) !== 'notifications');
  const current: Route = session.role === 'submitter' && submitterBlocked ? 'workbench' : route;
  // A Goal page is listed under Goals in the navigation.
  // A submitter opens Notifications from the Inbox and has no Settings link, so the Inbox stays marked as the current page.
  const navPage: Route = current === 'goal' ? 'goals' : current === 'notebook' ? 'notebooks'
    : current === 'harness' && session.role === 'submitter' ? 'inbox' : current;
  function refreshBoard() {
    void refreshThreads();
    if (thread) void inspectThread(thread.id);
  }
  const pages: ShellPage[] = session.role === 'submitter'
    ? [['workbench', 'Requests', 'threads-title'], ['inbox', 'Inbox', 'inbox-title'], ['notebooks', 'Notebooks'], ['goals', 'Goals'], ['digest', 'This week']]
    : notebookFirst
    ? [['notebooks', 'Notebooks'], ['inbox', 'Inbox', 'inbox-title'], ['digest', 'This week'], ['workbench', 'Requests'], ['goals', 'Goals'], ['operations', 'Tasks and schedules'], ['harness', 'Settings', 'settings']]
    : [['workbench', 'Requests'], ['inbox', 'Inbox', 'inbox-title'], ['notebooks', 'Notebooks'], ['goals', 'Goals'], ['digest', 'This week'], ['operations', 'Tasks and schedules'], ['harness', 'Settings', 'settings']];
  // Every signed-in page shares one frame so navigation and styling stay consistent.
  const cr = changeRequest(session.provider);
  const folderNames = session.folder_projects ?? noFolders;
  function openNewRequest() {
    chooseScope('mine');
    setNewRequest(true);
    window.location.hash = 'workbench';
  }
  const setupMessage = setupNotice && <p className="notice success" data-message="note">{setupNotice}</p>;
  const frame = (content: ReactNode, pageLayout = true) => (
    <ChangeRequestContext.Provider value={cr}>
    <FolderProjectsContext.Provider value={folderNames}>
    <ProjectSourceContext.Provider value={projectSource}>
      <div className="workbench">
        <AppShell
          pages={pages}
          unread={unread}
          current={navPage}
          theme={<ThemeSwitch />}
          onSwitchTheme={() => chooseTheme(getComputedStyle(document.documentElement).colorScheme === 'dark' ? 'light' : 'dark')}
          passwordLogin={session.password_login}
          signInOff={session.sign_in_off}
          onNewRequest={openNewRequest}
          onSignOut={() => { void confirmLeave().then((ok) => { if (ok) void logout(); }); }}
        />
        <main>
          {/* A page's setup result sits in its message slot; the screens without the shared layout show it above them. */}
          {!pageLayout && setupMessage}
          {/* Screens without the page layout show the action toast here; a page's own message slot takes it first. */}
          <div className="page-messages frame-messages"><ToastSlot rank={0} /></div>
          <PageNotices.Provider value={setupMessage}>{content}</PageNotices.Provider>
        </main>
        <ConfirmHost />
        <UndoShortcut />
      </div>
    </ProjectSourceContext.Provider>
    </FolderProjectsContext.Provider>
    </ChangeRequestContext.Provider>
  );
  const inbox = (
    <div className="notification-list">
      {inboxError && <ListError message={inboxError} retry={refreshInbox} />}
      {!notifications ? (!inboxError && <LoadingRows />) : notifications.length ? (
        notifications.map((item) => {
          const comment = item.status === 'comment';
          const comments = item.count && item.count > 1 ? `${item.count} new comments` : 'New comment';
          const event = comment ? comments : item.status === 'assigned' ? 'Assigned to you' : '';
          return (
            <article className="thread-row notice-row" key={item.id}>
              <button className="thread-select" type="button" title={item.thread_id} aria-label={event ? `${event}${comment ? ' on' : ':'} ${notificationLabel(item)}` : undefined} onClick={() => selectThread(item.thread_id)}>
                {notificationLabel(item)}
              </button>
              {event ? <span className="notice-comments" aria-hidden="true">{event}</span> : <StatusChip status={requestStatus(threads.find((row) => row.id === item.thread_id) ?? item)} className="status"/>}
              <time dateTime={item.created_at} title={(({ comment: 'Commented ', assigned: 'Assigned ', needs_answer: 'Asked ' } as Record<string, string>)[item.status] ?? 'Completed ') + date(item.created_at)}>{shortDate(item.created_at)}</time>
            </article>
          );
        })
      ) : (
        <p className="muted">Nothing new yet.</p>
      )}
    </div>
  );
  const notificationLink = <IconLink icon="notifications" label="Notification settings" href={notificationSettings} />;
  if (current === 'inbox') return frame(<Page id="inbox" title="Inbox" tools={notificationLink}>{inbox}</Page>);
  if (current === 'digest') return frame(<WeeklyDigest />);
  if (current === 'account') return frame(<><TwoStepSettings key={`two-step-${session.csrf}`} csrf={session.csrf || ''} /><LinkedSignIns key={`sign-ins-${session.csrf}`} csrf={session.csrf || ''} /></>, false);
  if (current === 'goals') return frame(<GoalsPage csrf={session.csrf || ''} repositories={session.repositories}/>);
  if (current === 'notebooks') return frame(<NotebooksPage csrf={session.csrf || ''}/>);
  if (current === 'notebook') return frame(<NotebookScreen csrf={session.csrf || ''} hash={hash} setup={{ agents: session.agents, role: session.role, blocked: session.execution_ready === false, refresh: refreshReadiness }}/>);
  if (current === 'goal') { const goalID = goalIDFromHash(hash); return frame(<GoalPage key={goalID} csrf={session.csrf || ''} id={goalID}/>); }
  const review = (
    <section className="thread-review" aria-label={fullPage ? "Request review" : undefined}>
      {notice && <div className="notice error" data-message="error">{notice}</div>}
      {thread?.id === requestID ? <RequestReview
        key={thread.id} thread={thread} threadJobs={threadJobs} threadReadOnly={threadReadOnly}
        threadHeading={threadHeading} session={session} firstRequestID={firstRequestID}
        threadGoal={threadGoal} setThreadGoal={setThreadGoal} projectSource={projectSource}
        limitationWords={limitationWords} threadPending={threadPending} assign={assign} applyDueDate={applyDueDate}
        sendFollowup={sendFollowup} readEntries={readEntries} sendComment={sendComment}
        completeThread={completeThread} approveThread={approveThread} inspectThread={inspectThread} repeatOnSchedule={repeatOnSchedule}
        cancel={(id) => api(`/v1/jobs/${encodeURIComponent(id)}/cancel`, { method: 'POST' }, session.csrf).then(() => undefined)}
        readStatus={(id) => api<Job>(`/v1/jobs/${encodeURIComponent(id)}`, {}, session.csrf).then((latest) => latest.status)}
      /> : unavailable === requestID ? (
        <><p data-message="note">This request is not available.</p>{!fullPage && <IconLink className="request-back" icon="back" label="Back to Requests" href="#workbench" />}</>
      ) : <p data-message="note">Loading request…</p>}
    </section>
  );
  if (fullPage) return frame(<><IconLink className="request-back" icon="back" label="← Requests" href="#workbench" />{review}</>, false);
  const boardThreads = boardScope === 'project' ? projectThreads : threads;
  const emptyBoard = boardScope === 'mine' && 'extended' in threadPagination && !threads.length;
  const projectFailed = boardScope === 'project' && !!projectError;
  const boardError = projectFailed ? projectError : threadPageError;
  const initialLoad = !boardThreads.length && (boardScope === 'mine'
    ? !threadPageError && (!emptyBoard || !!threadLoading)
    : !!projectStatus);
  const firstRun = emptyBoard && session.role === 'operator' && (Boolean(firstRequest) || !session.repositories?.some(name => name !== practiceProject));
  if (current === 'workbench') return frame(
    <ThreadBoard
      count={!initialLoad && (!boardError || boardThreads.length > 0) ? `${boardThreads.length} ${boardThreads.length === 1 ? 'request' : 'requests'}` : <span aria-hidden="true">{'\u00a0'}</span>}
      messages={!requestID && notice && <div className="notice error" data-message="error">{notice}</div>}
      listError={boardError && <ListError message={boardError} retry={() => projectFailed ? loadProjectThreads() : refreshThreads()} />}
      intro={session.role === 'operator' && <div className="setup-home">
        <SetupSummary needs={setupNeeds(session.execution_ready, session.repositories ?? [])} checking={session.execution_ready === undefined}/>
        {firstRun && firstRequest}
        <StartChoice
          repositories={session.repositories ?? []}
          folders={session.folder_projects ?? []}
          fallback={!session.repositories?.some(name => name !== practiceProject) ? <FirstRunCard /> : null}
        />
      </div>}
      label={boardScope === 'project' ? 'Requests on this project' : 'Your requests'}
      footer={<>
        {boardScope === 'mine' && (
          <div className="thread-pagination">
            {(threadPagination.page.has_more || threadPagination.extended) && (
              <button
                className="secondary"
                type="button"
                aria-disabled={Boolean(threadLoading || threadPagination.expired || !threadPagination.page.has_more)}
                onClick={() => {
                  if (!threadLoading) void refreshThreads('older');
                }}
              >
                Load older requests
              </button>
            )}
            <span data-message="note" className="muted">
              {(!initialLoad && threadLoading) ||
                (threadPagination.expired
                  ? 'This page link expired. Select Refresh to restart from the newest requests.'
                  : threadPagination.extended && !threadPagination.page.has_more
                    ? `No older requests in this view. ${threads.length} loaded.`
                    : threadPagination.extended
                      ? `${threads.length} ${threads.length === 1 ? 'request' : 'requests'} loaded.`
                      : '')}
            </span>
          </div>
        )}
        {boardScope === 'project' && (
          <div className="thread-pagination">
            {projectHasMore && (
              <button className="secondary" type="button" disabled={!!projectStatus} onClick={() => void loadProjectThreads(true)}>
                Load older requests
              </button>
            )}
            <span data-message="note" className="muted">
              {!initialLoad && projectStatus}
            </span>
          </div>
        )}
        {requestID && <RequestPeek key={requestID} id={requestID} close={closePeek}>{review}</RequestPeek>}
      </>}
      onRefresh={refreshBoard}
      key={session.csrf}
      threads={boardThreads}
      emptyState={initialLoad ? <LoadingRows /> : !boardError && !firstRun && <EmptyRequests onNewRequest={openNewRequest} />}
      people={people}
      morePages={boardScope === 'project' ? projectHasMore : threadPagination.page.has_more}
      scope={boardScope}
      onScope={session.role === 'submitter' ? chooseScope : undefined}
      agents={session.agents}
      selectedID={requestID}
      onSelect={selectThread}
      onQueue={async (request, key, goalID) => { await queueDraft(request, key, goalID); }}
      onAddTicket={addTicket}
      onQuickAdd={(ticket, key) => addTicket(ticket, key, undefined, true)}
      assign={assign}
      onAskCheck={(id) => followupFromBoard(id, 'check')}
      onRestart={(id) => followupFromBoard(id, 'restart')}
      queueBlocked={session.execution_ready === false}
      queueSetup={<DraftSetup role={session.role} csrf={session.csrf || ''} onReady={refreshReadiness} />}
      repositories={session.repositories}
    >
      {!initialLoad && !boardError && <RequestTemplatesPanel csrf={session.csrf || ''} repositories={session.repositories} agents={session.agents} />}
      {!initialLoad && !boardError && session.role === 'submitter' && !!notifications?.length && (
        <section className="panel threads-panel" aria-labelledby="inbox-title">
          <div className="section-heading">
            <h2 id="inbox-title">Inbox</h2>
            {unread > 0 && <span className="count-badge" aria-label={`${unread} unread`}>{unread}</span>}
            {notificationLink}
          </div>
          {inbox}
        </section>
      )}
    </ThreadBoard>,
  );

  if (current === 'harness') {
    const section = settingsSection(hash);
    // Keep the target of a GitHub link above the other code forms as they finish loading.
    const githubFirst = hash === '#github' || hash.startsWith('#settings/code/');
    const csrf = session.csrf || '';
    // A submitter reaches Notifications from the Inbox and has no other settings, so its back link returns there.
    const back = session.role === 'submitter'
      ? <IconLink className="settings-back" icon="back" label="Back to Inbox" href="#inbox-title" />
      : <IconLink className="settings-back" icon="back" label="Back to Settings" href="#settings" />;
    const notificationsSection = section === 'notifications';
    return frame(<Page id="settings" key={csrf} className={'settings-page' + (notificationsSection ? ' notifications-page' : '')}
      label={notificationsSection ? 'Notifications' : undefined} title={section ? settingsTitle(section) : 'Settings'} back={section && back}>
      {!section && <SettingsOverview session={session} source={projectSource} alertsOn={alerts.enabled} showSetup={hash === '#setup'} />}
      {section === 'ai-model' && <>
        <HarnessSettings csrf={csrf} onReady={refreshReadiness} />
        {firstRequest && <div className="narrow">{firstRequest}</div>}
      </>}
      {section === 'code' && <div id="add-project">
        {githubFirst && <GitHubSettings csrf={csrf} onRepositoriesChanged={refreshReadiness} />}
        <GitLinkSettings csrf={csrf} onProjectsChanged={refreshReadiness} />
        <FolderSettings csrf={csrf} onProjectsChanged={refreshReadiness} />
        {!githubFirst && <GitHubSettings csrf={csrf} onRepositoriesChanged={refreshReadiness} />}
      </div>}
      {section === 'teammates' && <TeammatesSettings csrf={csrf} />}
      {(section === 'issues' || section === 'code') && <IssueIntakeSettings csrf={csrf} monitorOnly={section === 'code'} />}
      {notificationsSection && <NotificationChoices alerts={alerts} csrf={csrf} operator={session.role === 'operator'} />}
      {section === 'checks' && <ProjectChecksSettings csrf={csrf} projects={session.repositories ?? []} folders={folderNames} />}
    </Page>);
  }
  return frame(
    <Page id="operations" title="Tasks and schedules"
      subtitle="Send one-off requests, check recent requests and schedules, and look into anything that needs attention."
      tools={<IconButton icon="refresh" label="Refresh" onClick={() => {
        void refreshJobs();
        void refreshSchedules();
        setRecoveryRefresh((current) => current + 1);
      }} />}
      messages={<>
        {readiness}
        {notice && <div className="notice error" data-message="error">{notice}</div>}
      </>}>
      <div className="layout">
        <section className="panel admission" aria-labelledby="admit-title">
          <h2 id="admit-title">Send a request</h2>
          <form onSubmit={admit}>
            <RepositoryField id="repository" label="Project" repositories={session.repositories} />
            <ResultDestination />
            <StartFromTemplate id="template" />
            <AgentField id="agent" agents={session.agents} />
            <label htmlFor="task">Task</label>
            <textarea id="task" name="task" rows={6} maxLength={262144} required aria-describedby="task-security" />
            <small id="task-security">Never include passwords or API keys.</small>
            <button
              type="submit"
              disabled={admissionPending || session.execution_ready === false}
              className={session.execution_ready === false ? 'setup-blocked' : undefined}
              aria-describedby={session.execution_ready === false ? 'job-setup-help' : undefined}
            >
              {admissionPending ? 'Sending…' : 'Send request'}
            </button>
            {session.execution_ready === false && (
              <p id="job-setup-help" className="muted disabled-reason">
                {setupBlockedReason}
              </p>
            )}
          </form>
          {session.execution_ready === false && (
            <DraftSetup role={session.role} csrf={session.csrf || ''} onReady={refreshReadiness} kept="Your request stays as it is." />
          )}
        </section>
        <section className="panel jobs-panel" aria-labelledby="jobs-title">
          <div className="section-heading">
            <h2 id="jobs-title">Recent requests</h2>
            <span className="muted" data-message="note">
              {loading}
            </span>
          </div>
          <RecentRequests onNewRequest={openNewRequest} jobs={jobs} onOpen={(id) => void inspect(id)} />
        </section>
      </div>
      <RecoveryCount refresh={recoveryRefresh} csrf={session.csrf || ''} />
      <section className="panel schedules-panel" aria-labelledby="schedules-title">
        <div className="section-heading">
          <h2 id="schedules-title">Schedules</h2>
          <span className="muted" data-message="note">
            {scheduleLoading}
          </span>
        </div>
        <p className="muted">
          A schedule sends the same task again and again, for example every weekday morning. Each run appears under Recent runs.
        </p>
        {schedulePrefill && (
          <p className="schedule-prefill" data-message="note">
            Filled in from your request. Choose how often it runs, then select Create schedule.
          </p>
        )}
        <form key={scheduleFormKey} className="schedule-form" onSubmit={createSchedule}>
          <SchedulePicker id="schedule" />
          <RepositoryField
            id="schedule-repository"
            label="Project"
            repositories={session.repositories}
            defaultValue={schedulePrefill?.repository}
          />
          <label htmlFor="schedule-task">Task</label>
          <textarea id="schedule-task" name="task" rows={4} maxLength={262144} required defaultValue={schedulePrefill?.task} />
          <button id="schedule-submit" type="submit" disabled={schedulePending}>
            Create schedule
          </button>
        </form>
        <div className="schedule-list">
          {schedules.length ? (
            schedules.map((schedule) => (
              <ScheduleCard
                key={schedule.id}
                schedule={schedule}
                repositories={session.repositories}
                revision={scheduleRevision}
                csrf={session.csrf || ''}
                onInspect={(id) => void inspect(id)}
                onRefresh={refreshSchedules}
                onError={setNotice}
              />
            ))
          ) : (
            <p className="empty">No schedules are configured.</p>
          )}
        </div>
      </section>
      {detail && (
        <JobDetail
          key={detail.job.id}
          job={{ ...jobs.find((row) => row.id === detail.job.id && row.status === detail.job.status), ...detail.job }}
          history={detail.history}
          csrf={session.csrf || ''}
          onRefresh={() => {
            void refreshJobs();
          }}
          onError={setNotice}
        />
      )}
      <WorkerSessions csrf={session.csrf || ''} />
    </Page>,
  );
}


function RecoveryCount({ refresh, csrf }: { refresh: number; csrf: string }) {
  const [count, setCount] = useState<number | 'loading' | 'unavailable'>('loading');
  const [attempt, setAttempt] = useState(0);
  const [retrying, setRetrying] = useState(false);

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
    void load().finally(() => { if (!controller.signal.aborted) setRetrying(false); });
    return () => controller.abort();
  }, [refresh, attempt]);

  return <section className="panel" aria-labelledby="recovery-count-title">
    <div className="section-heading"><h2 id="recovery-count-title">Requests needing recovery</h2><span data-message="note">{count === 'loading' ? 'Loading…' : count === 'unavailable' ? 'Not loaded' : count}</span></div>
    <HelperStatus csrf={csrf} refresh={refresh} />
    {(count === 'unavailable' || retrying) && <p className="muted">Factory could not load this count. <button type="button" className="secondary" disabled={retrying} onClick={() => { setRetrying(true); setAttempt((value) => value + 1); }}>Try again</button></p>}
    <p className="muted">A request needs recovery when Factory restarted while its work was running. Factory does not run it again, because it may already have changed something outside Factory. If the count is above 0, open each request under Recent requests and check what it did before choosing a recovery action.</p>
  </section>;
}

type HelperCheck = { worker_online?: boolean; helper_checked_at?: string | null; helper_mode?: 'in_process' | 'separate'; execution_ready?: boolean };
type HelperLine = { tone: 'ok' | 'warn' | 'neutral'; text: string; link?: { label: string; href: string } };

const helperName = "Factory's helper, the program that carries out requests,";
const helperRetryLimit = 3;
// helperFreshSeconds matches the server's worker_online window, so contact inside it is never called stale.
const helperFreshSeconds = 15;

// helperStatusLine words the helper state from the server snapshot; the age is read from the browser clock.
// worker_online is the server's own freshness rule. An in-process helper sends no reports, so its line describes whether the server can take requests.
function helperStatusLine(check: HelperCheck, now: number): HelperLine {
  if (check.helper_mode === 'in_process') {
    if (check.execution_ready) return { tone: 'ok', text: `${helperName} is part of this server and takes requests while Factory is running.` };
    return { tone: 'warn', text: `${helperName} is part of this server, but AI model setup is not finished, so requests cannot be sent yet.`, link: { label: 'Finish setup in AI model settings', href: '#harness' } };
  }
  if (!check.helper_checked_at) return { tone: 'neutral', text: "Factory has had no check-in from a separate helper, the program that carries out requests, since this server started. Not every helper checks in here; open a request under Recent requests to see whether it ran." };
  const seconds = Math.max(0, Math.floor((now - Date.parse(check.helper_checked_at)) / 1000));
  if (check.worker_online) return { tone: 'ok', text: `${helperName} is running. It checked in ${plural(seconds, 'second')} ago.` };
  // A recent report that does not match the server's settings revision is contact without confirmation: never call it "not checked in".
  if (seconds < helperFreshSeconds) return { tone: 'warn', text: `${helperName} checked in ${plural(seconds, 'second')} ago, but its AI model settings are not confirmed yet.`, link: { label: 'Open AI model settings', href: '#harness' } };
  const since = seconds < 120 ? plural(seconds, 'second') : plural(Math.floor(seconds / 60), 'minute');
  return { tone: 'warn', text: `${helperName} has not checked in for ${since}. Check that its process is still running.` };
}

// HelperStatus polls the snapshot while the page is visible, keeps the last good answer through brief failures, and ignores responses that arrive out of order.
function HelperStatus({ csrf, refresh }: { csrf: string; refresh: number }) {
  const [state, setState] = useState<{ check?: HelperCheck; failures: number }>({ failures: 0 });
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    let active = true;
    let timer: number | undefined;
    let latest = 0;
    let applied = 0;
    let inFlight: AbortController | null = null;
    const stop = () => { if (timer !== undefined) window.clearInterval(timer); timer = undefined; };
    const load = () => {
      if (!active || document.hidden) return;
      const id = ++latest;
      inFlight?.abort();
      const controller = new AbortController();
      inFlight = controller;
      api<HelperCheck>('/v1/harness', { signal: controller.signal }, csrf)
        .then((value) => {
          if (!active || id < applied) return;
          applied = id;
          setState({ check: value, failures: 0 });
        })
        .catch((error: ApiError) => {
          if (!active || controller.signal.aborted || id < applied) return;
          if (error.status === 401 || error.status === 403) { stop(); setState((prev) => ({ ...prev, failures: helperRetryLimit })); return; }
          setState((prev) => ({ ...prev, failures: prev.failures + 1 }));
        });
    };
    const start = () => { if (timer === undefined && active) timer = window.setInterval(() => { setNow(Date.now()); load(); }, 5000); };
    const onVisibility = () => { if (document.hidden) { stop(); inFlight?.abort(); } else { load(); start(); } };
    setState((prev) => ({ ...prev, failures: 0 }));
    load();
    start();
    document.addEventListener('visibilitychange', onVisibility);
    return () => { active = false; stop(); inFlight?.abort(); document.removeEventListener('visibilitychange', onVisibility); };
  }, [csrf, refresh]);

  if (state.check === undefined && state.failures === 0) return <StatusRow tone="neutral" text="Checking whether Factory's helper is running." />;
  if (state.check === undefined || state.failures >= helperRetryLimit) {
    return <StatusRow tone="warn" text="Factory could not read whether its helper is running. Try Refresh." />;
  }
  const line = helperStatusLine(state.check, now);
  return <StatusRow tone={line.tone} text={line.text} link={line.link} />;
}

// StatusRow is a plain line beside the count; the dot carries the state, and the text stays the muted body colour for contrast.
function StatusRow({ tone, text, link }: HelperLine & { tone: HelperLine['tone'] }) {
  return <div className={`helper-status helper-status-${tone}`}>
    <span className="helper-dot" aria-hidden="true" />
    <p className="muted">{text}{link && <> <a href={link.href}>{link.label}</a>.</>}</p>
  </div>;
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

  // The table is folded away by default, so the page starts with the forms people use. The count is the rows loaded so far.
  const count = loaded ? ` (${sessions.length}${hasMore ? '+' : ''})` : '';
  useAnnounce(error && `Could not load helper sessions: ${error}`, 'assertive');
  return (
    <section className="panel worker-sessions-panel" aria-labelledby="worker-sessions-title">
      <details className="worker-sessions-disclosure">
        <summary>
          <h2 id="worker-sessions-title">Helper sessions{count}</h2>
        </summary>
        <span className="muted" data-message="note">
          {loading ? 'Loading…' : ''}
        </span>
        <p className="muted">
          Helpers that have connected to Factory. The time last seen is a hint only; it does not prove a helper is running now.
        </p>
        {error && (
          <p className="error" data-message="error">
            Could not load helper sessions: {error}{' '}
            <button className="secondary" type="button" disabled={loading} onClick={() => void load()}>
              Retry
            </button>
          </p>
        )}
        {loaded && sessions.length === 0 && !error && (
          <p className="empty">No separately started helpers. A helper that runs inside this server has no session to list.</p>
        )}
        {sessions.length > 0 && (
          <div className="worker-session-table-wrap">
            <table className="worker-session-table" role="table">
              <thead role="rowgroup">
                <tr role="row">
                  <th scope="col" role="columnheader">
                    Owner
                  </th>
                  <th scope="col" role="columnheader">
                    Session
                  </th>
                  <th scope="col" role="columnheader">
                    Status
                  </th>
                  <th scope="col" role="columnheader">
                    Connected
                  </th>
                  <th scope="col" role="columnheader">
                    Stopped
                  </th>
                  <th scope="col" role="columnheader">
                    Last seen (hint)
                  </th>
                </tr>
              </thead>
              <tbody role="rowgroup">
                {sessions.map((session) => (
                  <tr key={session.id} role="row">
                    <td data-label="Owner" role="cell">
                      {session.principal_id}
                    </td>
                    <td data-label="Session" role="cell">
                      {session.id}
                    </td>
                    <td data-label="Status" role="cell">
                      {session.status}
                    </td>
                    <td data-label="Connected" role="cell">
                      <time dateTime={session.created_at}>{session.created_at}</time>
                    </td>
                    <td data-label="Stopped" role="cell">
                      {session.retired_at ? <time dateTime={session.retired_at}>{session.retired_at}</time> : '—'}
                    </td>
                    <td data-label="Last seen (hint)" role="cell">
                      {session.heartbeat_at ? <time dateTime={session.heartbeat_at}>{session.heartbeat_at}</time> : '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {hasMore && (
          <button className="secondary" type="button" disabled={loading} onClick={() => void load(true)}>
            Load older sessions
          </button>
        )}
      </details>
    </section>
  );
}

function ScheduleCard({ schedule, repositories, revision, csrf, onInspect, onRefresh, onError }: { schedule: Schedule; repositories?: string[]; revision: number; csrf: string; onInspect: (id: string) => void; onRefresh: () => Promise<Schedule[]>; onError: (message: string, tone?: 'error' | 'success') => void }) {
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
  async function runNow() {
    if (busy) return;
    setBusy(true);
    try {
      await api(`/v1/schedules/${encodeURIComponent(schedule.id)}/run`, { method: 'POST' }, csrf);
      if (!mounted.current) return;
      onError('Run started now. It appears under Recent runs.', 'success');
      const page = await api<{ runs?: typeof runs }>(`/v1/schedules/${encodeURIComponent(schedule.id)}/runs?limit=5`, {}, csrf);
      if (mounted.current) setRuns(page.runs || []);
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
  return (
    <article className="schedule-row">
      <div className="schedule-heading">
        <h3 title={`Stored as ${schedule.cron} (UTC)`}>{describeCron(schedule.cron)}</h3>
        <span className={`status ${schedule.status}`}>{schedule.status.charAt(0).toUpperCase() + schedule.status.slice(1)}</span>
      </div>
      <span className="schedule-id" title={schedule.id} hidden />
      {schedule.pending_occurrence_at && (
        <p className="schedule-summary">Waiting to start: the run due {new Date(schedule.pending_occurrence_at).toLocaleString()}</p>
      )}
      {schedule.skipped_occurrences && (
        <p className="schedule-summary">
          Skipped {schedule.skipped_occurrences.count} run{schedule.skipped_occurrences.count === 1 ? '' : 's'}{', from '}
          {new Date(schedule.skipped_occurrences.first_at).toLocaleString()}{' to '}
          {new Date(schedule.skipped_occurrences.last_at).toLocaleString()}
        </p>
      )}
      <div className="actions" aria-label={`Schedule ${schedule.id} controls`}>
        <IconButton icon="edit" label="Edit" disabled={busy || schedule.status === 'removed'} onClick={() => void openEdit()} />
        {schedule.status !== 'removed' && (
          <button className="secondary" type="button" disabled={busy} onClick={() => void runNow()}>
            Run now
          </button>
        )}
        {schedule.status !== 'removed' && (
          <button
            className="secondary"
            type="button"
            disabled={busy}
            onClick={() => void mutate(schedule.status === 'paused' ? 'resume' : 'pause')}
          >
            {schedule.status === 'paused' ? 'Resume' : 'Pause'}
          </button>
        )}
        {schedule.status !== 'removed' && (
          <IconButton icon="trash" label={`Remove schedule ${describeCron(schedule.cron)}`} disabled={busy}
            onClick={() => {
              void confirmLayer({ title: 'Remove schedule?', body: 'Requests it already started are not changed.', action: 'Remove', danger: true })
                .then((ok) => { if (ok) void mutate('remove'); });
            }}
          />
        )}
      </div>
      {edit && (
        <form
          className="schedule-form schedule-edit"
          aria-label={`Edit schedule ${schedule.id}`}
          onSubmit={(event) => {
            event.preventDefault();
            void mutate('edit', event.currentTarget);
          }}
        >
          <h4>Edit schedule</h4>
          <SchedulePicker id={`edit-${schedule.id}`} initialCron={edit.cron} />
          <RepositoryField
            id={`edit-repository-${schedule.id}`}
            label="Project"
            repositories={repositories}
            value={edit.repository}
            onChange={(repository) => setEdit({ ...edit, repository })}
          />
          <label htmlFor={`edit-task-${schedule.id}`}>Task</label>
          <textarea
            id={`edit-task-${schedule.id}`}
            name="task"
            rows={4}
            maxLength={262144}
            required
            value={edit.task}
            onChange={(event) => setEdit({ ...edit, task: event.target.value })}
          />
          <div className="actions">
            <button type="submit" disabled={busy}>
              Save schedule
            </button>
            <button
              className="secondary"
              type="button"
              disabled={busy}
              onClick={() => {
                setEdit(null);
                setEditETag('');
              }}
            >
              Cancel
            </button>
          </div>
        </form>
      )}
      <h4 className="schedule-runs-title">Recent runs</h4>
      {runs.length === 0 ? (
        <p className="muted">No runs yet.</p>
      ) : (
        <ul className="schedule-runs">
          {runs.map((run) => (
            <li key={run.job_id}>
              <span className="schedule-run-time">{new Date(run.occurrence_at).toLocaleString()}</span>
              <StatusChip status={jobStatus(run)} className="status"/>
              <a
                className="schedule-run-link"
                href={`#job-${encodeURIComponent(run.job_id)}`}
                aria-label={`Open request ${run.job_id}`}
                onClick={(e) => {
                  e.preventDefault();
                  onInspect(run.job_id);
                }}
              >
                Open
              </a>
            </li>
          ))}
        </ul>
      )}
    </article>
  );
}
function JobDetail({ job, history, csrf, onRefresh, onError }: { job: Job; history: History; csrf: string; onRefresh: () => void; onError: (message: string) => void }) {
  const cr = useChangeRequest();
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
  return (
    <section id="detail" className="panel detail" aria-labelledby="detail-title">
      <p className="eyebrow">Request details</p>
      <h2 id="detail-title">{jobLabel(job)}</h2>
      <details className="technical-details">
        <summary>More details</summary>
        <p>
          ID <span className="job-id">{job.id}</span>
        </p>
      </details>
      <div className="detail-grid">
        {field('Status', jobStatus(job).word)}
        {field('Recovery', recoveryLabel)}
        {field('Submitted by', job.submitted_by)}
        {field('Created', date(job.created_at))}
        {field('Updated', date(job.updated_at))}
        {job.worker && field("Factory's helper", job.worker.worker_id)}
        {job.worker && field('Helper start ID', job.worker.boot_id)}
        {job.progress && field('Stage', `${job.progress.stage} · ${job.progress.state}`)}
        {job.provider && field(cr.title, `${job.provider.repository}${cr.prefix}${job.provider.number}`)}
      </div>
      {job.recovery_state === 'needs_operator' && (
        <p className="muted">
          Investigate this request before taking action. This signal does not prove the process stopped or that retrying is safe.
        </p>
      )}
      {job.status === 'running' && job.progress && (
        <>
          <p>
            Current stage: {job.progress.stage} — {job.progress.state}
          </p>
          <div className="progress-track">
            <span />
          </div>
        </>
      )}
      {job.verification && (
        <>
          <h3>Verification</h3>
          {(job.verification.checks || []).map((check) => (
            <p key={check.name}>{checkSentence(check, true)}</p>
          ))}
          {(job.verification.limitations || []).map((limitation) => (
            <p className="muted" key={limitation}>
              {limitationWords[limitation] ?? limitation}
            </p>
          ))}
        </>
      )}
      {job.provider?.url && (
        <a href={job.provider.url} target="_blank" rel="noopener noreferrer">
          Open {cr.noun}
        </a>
      )}
      <h3>Lifecycle</h3>
      {history.events?.length ? (
        <ol className="event-list">
          {history.events.map((event, index) => (
            <li key={`${event.at}-${index}`}>
              {date(event.at)} · {event.type}
              {event.stage ? ` · ${event.stage} ${event.state || ''}` : ''}
            </li>
          ))}
        </ol>
      ) : (
        <p className="muted">No retained lifecycle events.</p>
      )}
      {!['succeeded', 'failed', 'canceled'].includes(job.status) && (
        <div className="actions">
          {['queued', 'running'].includes(job.status) && (
            <button className="danger" type="button" disabled={busy} onClick={() => void cancel()}>
              Request cancellation
            </button>
          )}
        </div>
      )}
    </section>
  );
}

// recentRequestsStep is how many requests Recent requests shows at first, and how many more each Show more requests adds.
const recentRequestsStep = 10;

// RecentRequests lists the loaded requests newest first. It shows the first 10 and adds 10 more each time
// Show more requests is pressed, so the page stays short. When the last ones are shown the button goes away,
// so focus moves to the first request it revealed.
function RecentRequests({ jobs, onOpen, onNewRequest }: { onNewRequest: () => void; jobs: Job[]; onOpen: (id: string) => void }) {
  const [shown, setShown] = useState(recentRequestsStep);
  const list = useRef<HTMLDivElement>(null);
  const focusAt = useRef<number | null>(null);
  useEffect(() => {
    const index = focusAt.current;
    focusAt.current = null;
    if (index !== null) list.current?.querySelectorAll<HTMLAnchorElement>('.job-link')[index]?.focus();
  }, [shown]);
  const newest = [...jobs].reverse();
  const visible = newest.slice(0, shown);
  function showMore() {
    if (shown + recentRequestsStep >= newest.length) focusAt.current = shown;
    setShown(shown + recentRequestsStep);
    announce(`Showing ${Math.min(shown + recentRequestsStep, newest.length)} of ${newest.length} requests.`);
  }
  return <>
    <div className="job-list" ref={list}>
      {visible.length ? (
        visible.map((job) => (
          <article className="job-row" key={job.id}>
            <a
              className="job-link"
              href={`#job-${encodeURIComponent(job.id)}`}
              title={job.id}
              onClick={(e) => {
                e.preventDefault();
                onOpen(job.id);
              }}
            >
              {jobLabel(job)}
            </a>
            <StatusChip status={jobStatus(job)} className="status"/>
            <time className="job-meta" dateTime={job.updated_at} title={`Sent ${date(job.created_at)} · Updated ${date(job.updated_at)}`}>{updatedAgo(new Date(job.updated_at))}</time>
          </article>
        ))
      ) : (
        <EmptyRequests onNewRequest={onNewRequest} />
      )}
    </div>
    {newest.length > recentRequestsStep && <div className="job-more">
      <p className="muted" data-message="note">Showing {visible.length} of {newest.length} requests.</p>
      {visible.length < newest.length && <button type="button" className="secondary" onClick={showMore}>Show more requests</button>}
    </div>}
  </>;
}

// jobLabel names a request by its task's first line. The server sends that line only for your own
// requests, so another person's request is named by who sent it and when.
function jobLabel(job: Job) {
  const line = job.title || (job.specification ? shorten(job.specification.task) : '');
  if (line) return line;
  return job.submitter_name ? `Request by ${job.submitter_name}, ${date(job.created_at)}` : `Request from ${date(job.created_at)}`;
}

function shorten(text: string): string {
  const line = text.trim().split('\n')[0];
  return line.length > 80 ? `${line.slice(0, 77)}…` : line;
}

// An invite link opens its own page, before any account or setup check.
createRoot(document.getElementById('root')!).render(<StrictMode><Announcer/>{window.location.pathname === '/ui/invite' ? <InvitePage/> : <SetupGate><App/></SetupGate>}</StrictMode>);

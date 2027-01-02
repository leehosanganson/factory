import { dockedReview } from './layout';
import { changeRequest, ChangeRequestContext } from './change-request';
import { IconLink } from './icons';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { RequestPeek, TicketPage } from './request-peek';
import { leavePresence } from './ticket-presence';
import { ConfirmHost, confirmLayer } from './layer';
import { appear } from './motion';
import { Announcer, useAnnounce, announce } from './announcer';
import { forgetActions, leavePage, leaveToast, notify, runAction, ToastSlot, UndoShortcut } from './actions';
import { applyCriterion, type CriterionChange, type Criterion } from './ticket-criteria';
import type { TicketAsset } from './ticket-assets';
import { startPair } from './ticket-steps';
import { ThreadBoard, type ThreadRequest } from './thread-board';
import { ListError, LoadingRows, Page, PageNotices } from './page';
import { InboxList, type Notification } from './inbox';
import { type CardAction, type Thread } from './thread-card';
import { answerPending, personWorking, requestStatus } from './status';
import { threadAgentLabel } from './agent-field';
import { AdminInvites } from './assignee-picker';
import { shownAssignment, usePeople, type OwnerFields } from './thread-owner';
import type { TicketRequest } from './request-composer';
import { boardLabels } from './ticket-fields';
import { clearComments, commentFailure, nextSequence, removeStoredComment, restoreWrites, storeComment, ticketWrites, type CommentDraft, type CommentWrite } from './ticket-writes';
import type { Entry } from './discussion-rows';
import { useThreadEvents } from './thread-events';
import { focusCardAction, RequestReview, checkRequestTask, type Session, type Job, type ApproveOutcome } from './request-review';
import { documentsResult } from './run-checks';
import { SetupGate, setupOutcome } from './setup';
import { AgentMarks, AgentNames } from './face';
import { AgentRoles } from './mentions';
import { ComputePage } from './compute';
import { agentMarks } from './face-initials';
import { GitHubSettings, useIntakeStore } from './github-settings';
import { GitLinkSettings } from './git-link-settings';
import { FolderSettings } from './folder-settings';
import { EmptyRequests } from './first-run-card';
import { TeamWork } from './team-work';
import { FirstRequestOffer, practiceProject } from './first-request';
import { DraftSetup } from './draft-setup';
import { IssueIntakeSettings } from './issue-intake-settings';
import { UsersPage } from './users-settings';
import { CodeOverview, SettingsOverview, settingsTitle, settingsSection, notificationSettings } from './settings';
import { GetStarted, SetupReminder } from './setup-checklist';
import { SignInCode, TwoStepSettings } from './two-step';
import { LinkedSignIns, providerError, signInOutcome, startProviderSignIn } from './sign-in-providers';
import { AccountName } from './account-name';
import { ChoosePasswordPage, PasswordSettings } from './choose-password';
import { InvitePage } from './invite';
import { ProjectChecksSettings } from './project-checks';
import { type RequestTemplate, RequestTemplatesPanel, startNextRequestFrom, takeNextStart } from './request-templates';
import { GoalPage, GoalsPage, goalIDFromHash, type GoalRef } from './goals';
import { CalendarPage } from './calendar';
import { forgetDatedLines, WeeklyDigest } from './weekly-digest';
import { NotebookScreen, notebookRoute } from './notebooks';
import { NewProject } from './project-edit';
import { ProjectPage } from './project-page';
import { startFolder, useProjects } from './project-directory';
import { EverythingPage } from './everything';
import { confirmLeave, hasUnsavedWork } from './notebook-page';
import { refreshNotebookRepositories } from './notebook-api';
import { ProjectUser, recentFolders } from './repository-field';
import { MyName } from './turn';
import { AssetAddress } from './asset-address';
import { AgentPage, AgentsGroup, PersonPage } from './agents-page';
import { NotificationChoices, useDoneAlerts } from './alerts';
import { AppShell, type ShellPage } from './app-shell';
import { EntryLoading, InsecureAddress, insecure, unreachable } from './entry-page';
import { SignInPage, addressChanged, passwordAdvice, passwordRefused, signInFailed, tokenRefused } from './sign-in-page';
import { attachTicketDetails, claimUnsentText, clearUnsentText, loadCompose } from './draft-storage';
import type { EntryPage } from './discussion';
import { ProjectSourceContext, useProjectSource } from './project-source';
import { FolderNames, FolderProjectsContext } from './folder-names';
import { LimitedProjectsContext } from './project-lock';
import { type ApiError, passwordChangeRequiredEvent, api, idempotency } from './api';
import { limitationWords } from './limitation-words';
import type { History } from './operations';
import { Activity } from './activity';
import { shorten } from './recent-requests';
import { agentAddress, agentFromHash, type Route, replaceOldLinks, decodeRequestID, pageOf, routeFromHash, scheduleFromHash } from './route';
import type { Schedule } from './schedule-card';
import type { ScheduleStart } from './schedule-sheet';
import { type Loaded, RunSheet, TasksAndSchedules } from './tasks-and-schedules';
import { chooseTheme, ThemeSwitch } from './theme';
import { type ThreadPage, type ThreadRead, newestThreadRead, mergeThreadReads, type SavedFields, patchThread, savedAfter, withSaved } from './thread-reads';
import { readPages, type ThreadPagination, type ThreadReadMode } from './thread-pages';
import { useLatestCallback } from './use-latest-callback';
import './style.css';

const threadListTimeoutMs = 10_000;
// Loaded history is several reads, so it rests between two refreshes.
const historyRestMs = 3000;

// projectsOf changes when the projects the signed-in person may open, or who else may open them, do.
const projectsOf = (session: Session) => JSON.stringify([session.repositories ?? [], session.folder_projects ?? [], session.limited_projects ?? []]);
const noFolders: string[] = [];

replaceOldLinks();

function App() {
  const [route, setRoute] = useState<Route>(() => routeFromHash(window.location.hash));
  const [hash, setHash] = useState(() => window.location.hash);
  const request = /^#request\/([^/]+)(\/page)?$/.exec(hash);
  const requestID = request ? decodeRequestID(request[1]) : '';
  const fullPage = Boolean(request?.[2]);
  const [unavailable, setUnavailable] = useState('');
  const [threadGoal, setThreadGoal] = useState<GoalRef | null>(null);
  const [sessionFailed, setSessionFailed] = useState(false);
  const [session, setSession] = useState<Session>({ authenticated: false });
  const { authenticated, role, csrf, principal_id, must_change_password } = session;
  const signedIn = useRef({ authenticated, role, csrf, principal_id, must_change_password, read: 0, prompted: '' });
  useLayoutEffect(() => {
    signedIn.current = { authenticated, role, csrf, principal_id, must_change_password, read: 0, prompted: '' };
  }, [authenticated, role, csrf, principal_id, must_change_password]);

  const checkSession = useCallback(async (): Promise<'same' | 'changed' | 'unknown' | 'overtaken'> => {
    const started = signedIn.current;
    if (!started.authenticated || started.must_change_password) return 'changed';
    const read = ++started.read;
    const controller = new AbortController();
    const timeout = window.setTimeout(() => controller.abort(), 4000);
    let current: Session | undefined;
    try {
      const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
      if (response.ok) current = await response.json();
    } catch { /* A failed check says nothing about who is signed in. */ }
    finally { window.clearTimeout(timeout); }
    if (!mounted.current || started !== signedIn.current) return 'changed';
    const fallback = started.prompted ? 'changed' : 'unknown';
    if (read !== started.read) return started.prompted ? 'changed' : 'overtaken';
    if (typeof current?.authenticated !== 'boolean') { setSessionFailed(true); return fallback; }
    setSessionFailed(false);
    if (!current.authenticated || current.role !== started.role || current.csrf !== started.csrf || current.principal_id !== started.principal_id) {
      // A note can block the reload. Ask only once for the same answer, but keep checking.
      const replacement = current.authenticated ? JSON.stringify([current.principal_id, current.role, current.csrf]) : 'signed out';
      if (started.prompted === replacement) return 'changed';
      started.prompted = replacement;
      // Unmount first so the old editor cannot block navigation or write back a draft after cleanup.
      const replaced = current.authenticated && (!started.principal_id || current.principal_id !== started.principal_id);
      if (replaced || !current.authenticated) clearComments();
      else ticketWrites.reset();
      if (replaced) root.unmount();
      // Without a personal ID we cannot tell who returns, so remove the words even on expiry.
      if (replaced || !started.principal_id) clearUnsentText();
      window.location.reload();
      return 'changed';
    }
    started.prompted = '';
    if (typeof current.execution_ready === 'boolean') setSession((previous) => {
      // Someone on the invite page stays there when the admin turns invites off, and the page says so on their next action.
      const can_invite = current.can_invite || previous.can_invite && routeFromHash(window.location.hash) === 'users';
      return previous.execution_ready === current.execution_ready && previous.can_invite === can_invite && previous.account_name === current.account_name && JSON.stringify(previous.agents ?? []) === JSON.stringify(current.agents ?? []) && projectsOf(previous) === projectsOf(current)
        ? previous : { ...previous, account_name: current.account_name, execution_ready: current.execution_ready, can_invite, agents: current.agents, repositories: current.repositories, folder_projects: current.folder_projects, limited_projects: current.limited_projects };
    });
    return 'same';
  }, []);
  useEffect(() => {
    // Back can bring a signed-in page out of the browser's memory. Nobody sees it until the server says that it is still theirs.
    if (!authenticated) return;
    let visit = 0;
    const hide = (event: PageTransitionEvent) => {
      visit++;
      if (event.persisted) document.documentElement.hidden = true;
    };
    const show = async (event: PageTransitionEvent) => {
      if (!event.persisted) return;
      const mine = ++visit;
      let answer;
      let failed = 0;
      // The checks on focus and every five seconds can overtake this one. That says nothing, so ask again.
      // A check left over from an earlier visit stops, or the two would overtake each other for ever.
      do {
        answer = await checkSession();
        if (mine !== visit) return;
      } while (answer === 'overtaken' || answer === 'unknown' && failed++ === 0);
      if (answer !== 'same') { root.unmount(); window.location.reload(); }
      else document.documentElement.hidden = false;
    };
    window.addEventListener('pagehide', hide);
    window.addEventListener('pageshow', show);
    return () => { window.removeEventListener('pagehide', hide); window.removeEventListener('pageshow', show); };
  }, [authenticated, checkSession]);
  const [newRequest, setNewRequest] = useState(false);
  const lastHash = useRef(window.location.hash);
  const placeOf = useRef(new Map<string, number>());
  const revertingHash = useRef(false);
  // leaving is set while a navigation the person agreed to in the leave confirm goes ahead.
  const leaving = useRef(false);
  useEffect(() => {
    // A navigation that would leave unsaved notebook text or a picture still being added is undone unless the person agrees to leave.
    const changed = () => {
      if (revertingHash.current) {
        revertingHash.current = false;
        return;
      }
      if (leaving.current) leaving.current = false;
      else if (!lastHash.current.startsWith('#request/') && hasUnsavedWork()) {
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
      // Board and Inbox come back where they were left. A ticket has its own way back (openThread).
      if (!lastHash.current.startsWith('#request/')) placeOf.current.set(routeFromHash(lastHash.current), window.scrollY);
      replaceOldLinks();
      lastHash.current = window.location.hash;
      const next = routeFromHash(window.location.hash);
      setRoute(next);
      setHash(window.location.hash);
      if (next === 'workbench') void checkSession();
    };
    window.addEventListener('hashchange', changed);
    return () => window.removeEventListener('hashchange', changed);
  }, [checkSession]);
  // A finished action's message does not follow the person to another page.
  useEffect(() => leavePage(pageOf(hash)), [hash]);
  const roles = useMemo(() => new Map((session.agents ?? []).map(agent => [agent.name, agent.role ?? ''])), [session.agents]);
  const marks = useMemo(() => agentMarks(session.agents ?? []), [session.agents]);
  const agentNames = useMemo(() => new Map((session.agents ?? []).map(agent => [agent.name, agent.label])), [session.agents]);
  const [newProject, setNewProject] = useState('');
  const directory = useProjects(session.repositories ?? noFolders, session.folder_projects ?? noFolders, session.authenticated ? JSON.stringify([session.principal_id, session.csrf, session.role]) : '', route === 'project' ? hash : '', route === 'everything');
  // The AI model settings became each agent's own page, so their addresses, which are still in links and notes, lead there.
  const moved = session.authenticated && session.role === 'operator' ? agentAddress(hash, session.agents ?? []) : undefined;
  const replaceAddress = useCallback((address: string) => {
    if (!address.startsWith('#')) { window.location.replace(address); return; }
    window.history.replaceState(null, '', address);
    lastHash.current = address;
    setRoute(routeFromHash(address));
    setHash(address);
  }, []);
  useLayoutEffect(() => { if (moved) replaceAddress(moved); }, [moved, replaceAddress]);
  useEffect(() => {
    if (route === 'harness' || route === 'agents' || route === 'users') {
      const id = hash === '#setup' ? 'setup-checklist-title' : route === 'harness' ? 'settings-title' : `${route}-title`;
      const heading = (route === 'agents' && document.getElementById('agent-title')) || document.getElementById(id);
      // Setup is first in Settings. Keep any load error above it in view too.
      window.scrollTo(0, 0);
      heading?.focus({ preventScroll: true });
    } else if (route === 'inbox' || hash === '#workbench') window.scrollTo(0, placeOf.current.get(route) ?? 0);
    else if (route === 'project') window.scrollTo(0, 0);
  }, [route, hash, session.authenticated]);
  const lastRoute = useRef(route);
  useLayoutEffect(() => {
    if (lastRoute.current === route) return;
    lastRoute.current = route;
    const page = document.querySelector('.page-frame');
    if (page) appear(page);
  }, [route]);
  // The sign-in form waits for the first session read, so a signed-in person never sees it flash before the dashboard.
  const [sessionLoaded, setSessionLoaded] = useState(false);
  const [token, setToken] = useState('');
  const [username, setUsername] = useState('');
  const loginGeneration = useRef(0);
  const [loginPending, setLoginPending] = useState(false);
  // A provider sign-in comes back to the page with its outcome, which can be the second step still to do.
  const [loginError, setLoginError] = useState('');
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
  const [jobs, setJobs] = useState<Loaded<Job>>({});
  const selectionGeneration = useRef(0);
  const activeSelection = useRef('');
  const [detail, setDetail] = useState<{ job: Job; history: History } | null>(null);
  const [schedules, setSchedules] = useState<Loaded<Schedule>>({});
  const [scheduleRevision, setScheduleRevision] = useState(0);
  const [thread, setThread] = useState<Thread | null>(null);
  // The operator's GitHub, public-link and notebook state decides what an open request's note offers and what the request forms say about where the result goes.
  // It is read again when GitHub settings connect or disconnect, so the setup checklist on the same page shows the change.
  const githubVersion = useIntakeStore().version;
  const [settingsAttempt, setSettingsAttempt] = useState(0);
  const retrySettings = () => setSettingsAttempt(value => value + 1);
  const projectSource = useProjectSource(!!session.authenticated && session.role === 'operator', session.csrf ?? '', `${route === 'harness' ? hash + settingsAttempt : route}|${thread?.id ?? ''}|${githubVersion}`);
  // Read notebook names when a request opens so a notebook job is labelled while it runs.
  const [, setNotebookListVersion] = useState(0);
  useEffect(() => {
    if (!session.authenticated || !thread?.id) return;
    let active = true;
    void refreshNotebookRepositories().then(() => { if (active) setNotebookListVersion((version) => version + 1); });
    return () => { active = false; };
  }, [session.authenticated, session.role, session.csrf, thread?.id]);
  // threadReadOnly is true while the open request is someone else's: its detail carries no controls.
  const [threadReadOnly, setThreadReadOnly] = useState(false);
  const [boardScope, setBoardScope] = useState<'mine' | 'project'>('mine');
  const [projectThreads, setProjectThreads] = useState<Thread[]>([]);
  // Before the effects of the pages, whose first reads belong to the new session.
  useLayoutEffect(forgetActions, [session.authenticated]);
  useLayoutEffect(() => {
    if (authenticated) restoreWrites(principal_id);
    return () => ticketWrites.reset();
  }, [authenticated, principal_id, csrf, must_change_password]);
  const { people, loaded: peopleLoaded, peopleError } = usePeople(!!session.authenticated, session.csrf ?? '', session.account_name);
  const [projectHasMore, setProjectHasMore] = useState(false);
  const [projectStatus, setProjectStatus] = useState('');
  const [projectError, setProjectError] = useState('');
  const projectRead = useRef(0);
  const projectPagination = useRef<ThreadPagination>({ page: {} });
  // projectBusy is true while a read that shows its status runs. A quiet read asked for meanwhile is owed until it ends.
  const projectBusy = useRef(false);
  const projectOwed = useRef(false);
  const [threadReads, setThreadReads] = useState<ThreadRead[]>([]);
  const threads = useMemo(() => threadReads.map((row) => row.thread), [threadReads]);
  // A submitter's own list and the project list overlap.
  const teamThreads = useMemo(() => {
    const mine = new Set(threads.map(row => row.id));
    return [...threads, ...projectThreads.filter(row => !mine.has(row.id))];
  }, [threads, projectThreads]);
  const [threadPagination, setThreadPagination] = useState<ThreadPagination>({ page: {} });
  // The request sent from the first-request offer; set, it hides the offer and confirms the send on that request.
  const [firstRequestID, setFirstRequestID] = useState('');
  const threadPaginationRef = useRef(threadPagination);
  const threadListRead = useRef<{ mode: ThreadReadMode; controller: AbortController } | null>(null);
  // historyRest is when loaded history may be read again; Infinity while it is being read.
  const historyRest = useRef(0);
  const historyFailed = useRef(false);
  const threadReadOrder = useRef(0);
  const savedFields = useRef<SavedFields>(new Map());
  const account = useRef(session.principal_id);
  useLayoutEffect(() => { account.current = session.principal_id; }, [session.principal_id]);
  const threadDetailForeground = useRef(0);
  const threadDetailApplied = useRef(0);
  const [threadLoading, setThreadLoading] = useState('');
  const [threadPageError, setThreadPageError] = useState('');
  const [threadJobs, setThreadJobs] = useState<Job[]>([]);
  const [notifications, setNotifications] = useState<Notification[]>();
  const [inboxError, setInboxError] = useState('');
  const [lastSeen, setLastSeen] = useState(0);
  const [opened, setOpened] = useState<number[]>([]);
  // What had been read when the Inbox opened. Its rows keep their unread marks until the person leaves the page.
  const [visit, setVisit] = useState<{ seen: number }>();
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
  useLayoutEffect(() => { setOpened([]); setLastSeen(0); setVisit(undefined); }, [seenKey]);
  useLayoutEffect(() => {
    if (route !== 'inbox') setVisit(undefined);
    if (!notifications) return;
    const newest = route === 'inbox' ? Math.max(0, ...notifications.map(item => item.id)) : 0;
    let seen = newest;
    // The open ticket's latest notice counts as read, however the ticket was opened.
    const read = notifications.find(item => item.thread_id === requestID)?.id;
    const add = (ids: number[]) => read && !ids.includes(read) ? [...ids, read] : ids;
    let saved: number[] = [];
    let stored = 0;
    if (seenKey) {
      try {
        const value = Number(localStorage.getItem(seenKey));
        const listed = new Set(notifications.map(item => item.id));
        saved = (localStorage.getItem(seenKey + '.opened') ?? '').split(',').map(Number).filter(id => listed.has(id));
        if (newest) localStorage.removeItem(seenKey + '.opened');
        else if (read && !saved.includes(read)) localStorage.setItem(seenKey + '.opened', add(saved).join(','));
        stored = Number.isSafeInteger(value) ? value : 0;
        seen = Math.max(stored, newest);
        if (newest > stored) localStorage.setItem(seenKey, String(newest));
      } catch { /* Keep tracking this tab when browser storage is blocked. */ }
    }
    setOpened(previous => add([...new Set([...previous, ...saved])]));
    if (route === 'inbox') setVisit(previous => previous ?? { seen: Math.max(stored, lastSeen) });
    setLastSeen(previous => Math.max(previous, seen));
  }, [route, requestID, notifications, seenKey, lastSeen]);
  // Newest first. A comment or assignment doesn't settle an earlier question.
  const notices = new Map<string, Notification>();
  const transitions = new Map<string, string>();
  for (const item of notifications ?? []) {
    if (!notices.has(item.thread_id)) notices.set(item.thread_id, item);
    if (!transitions.has(item.thread_id) && (item.status === 'needs_answer' || item.status === 'done')) {
      transitions.set(item.thread_id, item.status);
    }
  }
  const inboxRows = [...notices.values()];
  const unreadSince = (seen: number) => (item: Notification) => item.id > seen && !opened.includes(item.id);
  const unread = inboxRows.filter(unreadSince(visit?.seen ?? lastSeen)).length;
  const [threadPending, setThreadPending] = useState(false);
  const threadMutationGeneration = useRef(0);
  const mounted = useRef(true);
  const activeThreadID = useRef('');
  const threadHeading = useRef<HTMLHeadingElement>(null);
  const boardScroll = useRef<number | null>(null);
  const cardAction = useRef<{ id: string; action: CardAction } | null>(null);
  const threadSelection = useRef<{ id: string; action?: CardAction } | null>(null);
  const [threadFocus, setThreadFocus] = useState<typeof threadSelection.current>(null);
  // A finished request's project and task, carried to New schedule by Repeat on a schedule.
  const [scheduleStart, setScheduleStart] = useState<ScheduleStart | null>(null);
  const stream = useRef<EventSource | null>(null);
  const refreshTimer = useRef<number | undefined>(undefined);
  const appendAttempt = useRef<{ thread: string; fingerprint: string; key: string } | null>(null);
  const boardFollowupAttempt = useRef<{ thread: string; key: string } | null>(null);
  const jobRefreshGeneration = useRef(0);
  const scheduleRefreshGeneration = useRef(0);
  const alerts = useDoneAlerts(threads, selectThread, session.csrf ?? '');
  const refreshJobs = useCallback(async () => {
    const generation = ++jobRefreshGeneration.current;
    try {
      const page = await api<{ jobs?: Job[]; has_more?: boolean }>('/v1/jobs?newest=true&limit=50', {}, session.csrf);
      if (generation !== jobRefreshGeneration.current || !mounted.current) return;
      setJobs({ rows: page.jobs || [], more: page.has_more });
      if (activeSelection.current) await inspect(activeSelection.current);
    } catch (error) { if (generation === jobRefreshGeneration.current && mounted.current) { const reason = (error as Error).message; setJobs((last) => ({ ...last, error: reason })); } }
    // inspect is a new function each render; depending on it would rebuild this callback and restart polling every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.csrf, setNotice]);

  // refreshThreads, loadProjectThreads and inspectThread answer true when what they read is on the page.
  const refreshThreads = useCallback(async (mode: ThreadReadMode = 'reset'): Promise<boolean> => {
    const owner = session.role === 'submitter';
    const pagination = threadPaginationRef.current;
    const older = mode === 'older';
    const quiet = mode === 'quiet';
    const previous = threadListRead.current;
    if (!mounted.current || (previous && mode !== 'reset' && !(older && previous.mode === 'quiet'))) return false;
    const pageAfter = (page?: ThreadPage) => {
      const query = new URLSearchParams({ limit: '50' });
      if (page && owner) query.set('cursor', page.next_cursor ?? '');
      else if (page) {
        query.set('before_sequence', String(page.next_sequence));
        query.set('snapshot_sequence', String(page.snapshot_sequence));
      }
      return query;
    };
    if (older && (!pagination.page.has_more || pagination.expired || owner && !pagination.page.next_cursor)) return false;
    const controller = new AbortController();
    const read = { mode, controller };
    threadListRead.current = read;
    previous?.controller.abort();
    let timeout: number | undefined;
    const order = ++threadReadOrder.current;
    const current = () => threadListRead.current === read && mounted.current;
    if (!quiet) {
      setThreadLoading(older ? 'Loading older tickets…' : 'Refreshing…');
      setThreadPageError('');
    }
    function updatePagination(next: ThreadPagination) {
      threadPaginationRef.current = next;
      setThreadPagination(next);
    }
    try {
      const { threads, pagination: nextPage } = await readPages(pagination, mode, async (after) => {
        window.clearTimeout(timeout);
        timeout = window.setTimeout(() => controller.abort(), threadListTimeoutMs);
        const next = await api<ThreadPage>(`/v1/threads?${pageAfter(after)}`, { signal: controller.signal }, session.csrf);
        controller.signal.throwIfAborted();
        return next;
      }, !owner);
      if (!current()) return false;
      const incoming = threads.map((thread) => ({ thread: withSaved(savedFields.current, thread, order), order }));
      setThreadReads((rows) => mergeThreadReads(rows, incoming, quiet && pagination.depth ? 'history' : older ? 'older' : 'reset',
        // Added or moved here while the pages were read, so it may have slipped between two of them.
        (row) => row.order > order || savedAfter(savedFields.current, row.thread.id, order)));
      setThreadPageError('');
      updatePagination(nextPage);
      return true;
    } catch (error) {
      if (!current() || quiet) return false;
      if (!controller.signal.aborted && owner && older && (error as ApiError).code === 'invalid_request') {
        updatePagination({ ...pagination, expired: true });
      } else {
        const message = controller.signal.aborted ? 'Loading tickets timed out. Try again.' : (error as Error).message;
        setThreadPageError(message);
      }
    } finally {
      window.clearTimeout(timeout);
      if (current()) {
        threadListRead.current = null;
        if (!quiet) setThreadLoading('');
      }
    }
    return false;
  }, [session.csrf, session.role]);

  // refreshSchedules gives the rows it read even when a later refresh is the one that shows, and null when it could not
  // read them, so a caller can tell that from a schedule that is gone.
  const refreshSchedules = useCallback(async (): Promise<Schedule[] | null> => {
    const generation = ++scheduleRefreshGeneration.current;
    const current = () => generation === scheduleRefreshGeneration.current;
    try {
      const page = await api<{ schedules?: Schedule[] }>('/v1/schedules', {}, session.csrf);
      const rows = page.schedules || [];
      if (!current() || !mounted.current) return rows;
      setSchedules({ rows });
      setScheduleRevision(generation);
      return rows;
    } catch (error) { if (current() && mounted.current) { const reason = (error as Error).message; setSchedules(({ rows }) => ({ rows, error: reason })); } return null; }
  }, [session.csrf]);

  async function inspect(id: string) {
    const changed = activeSelection.current !== id;
    const generation = ++selectionGeneration.current;
    activeSelection.current = id;
    try {
      if (changed && stream.current) { stream.current.close(); stream.current = null; }
      const [job, history] = await Promise.all([api<Job>(`/v1/jobs/${encodeURIComponent(id)}`, {}, session.csrf), api<History>(`/v1/jobs/${encodeURIComponent(id)}/history`, {}, session.csrf)]);
      if (generation !== selectionGeneration.current || activeSelection.current !== id) return;
      setDetail({ job, history });
      if (!stream.current && !['succeeded', 'failed', 'canceled'].includes(job.status)) {
        const source = new EventSource(`/ui/api/v1/jobs/${encodeURIComponent(id)}/events`);
        for (const event of ['queued', 'running', 'canceled', 'failed', 'succeeded', 'workflow_progress', 'terminal_snapshot']) source.addEventListener(event, () => { window.clearTimeout(refreshTimer.current); refreshTimer.current = window.setTimeout(() => void refreshJobs(), 200); });
        stream.current = source;
      }
      if (['succeeded', 'failed', 'canceled'].includes(job.status) && stream.current) { stream.current.close(); stream.current = null; }
    } catch (error) { if (generation === selectionGeneration.current && activeSelection.current === id) setNotice((error as Error).message); }
  }

  function closeDetail() {
    activeSelection.current = '';
    selectionGeneration.current++;
    stream.current?.close();
    stream.current = null;
    setDetail(null);
  }
  useEffect(() => {
    if (route !== 'operations' && hash !== '#settings/activity') closeDetail();
  }, [route, hash]);

  useEffect(() => {
    void fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' }).then(async response => {
      if (!response.ok) throw new Error('Session unavailable');
      const value: Session = await response.json();
      // A sign-in that started meanwhile owns the session; a late initial read must not sign it out.
      if (loginGeneration.current === 0) {
        if (value.authenticated === false) clearComments();
        claimUnsentText(value);
        setSession(value);
        setLoginError(signInOutcome(value.sign_in_names?.oidc).message);
      }
    }).catch(() => {
      // Without the session the service's own name is unknown, so the message uses the general one.
      if (loginGeneration.current === 0) setLoginError(signInOutcome().message);
    }).finally(() => setSessionLoaded(true));
  }, []);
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
    window.addEventListener('focus', checkSession);
    let ticks = 0;
    const timer = window.setInterval(async () => {
      // While the server sends ticket events, the timed read of the list is only a slow safety net.
      const listDue = ++ticks % 6 === 0 || !threadsLive.current || historyFailed.current;
      if (await checkSession() === 'changed') return;
      if (session.role === 'operator') { void refreshJobs(); void refreshSchedules(); }
      if (listDue) readLists();
      void refreshInbox();
      if (activeThreadID.current) void inspectThread(activeThreadID.current, undefined, true);
    }, 5000);
    return () => {
      inboxRead.current?.abort();
      inboxRead.current = null;
      const read = threadListRead.current;
      threadListRead.current = null;
      read?.controller.abort();
      window.removeEventListener('focus', checkSession);
      window.clearInterval(timer);
    };
    // inspectThread is a new function each render; depending on it would restart the session timers every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.authenticated, session.role, session.csrf, session.must_change_password, refreshJobs, refreshSchedules, refreshThreads, checkSession, refreshInbox]);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      stream.current?.close();
      window.clearTimeout(refreshTimer.current);
    };
  }, []);

  const historyOpen = () => !!threadPaginationRef.current.depth || boardScope === 'project' && !!projectPagination.current.depth;
  // readLists reads the loaded lists again: the newest page, or every page once older ones are loaded. It answers false
  // while the list is already being read or loaded history rests, so the caller can ask again.
  const readLists = useLatestCallback(() => {
    if (threadListRead.current || performance.now() < historyRest.current) return false;
    const reads = [refreshThreads('quiet')];
    if (boardScope === 'project') reads.push(loadProjectThreads(false, true));
    historyFailed.current = false;
    if (historyOpen()) {
      historyRest.current = Infinity;
      void Promise.all(reads).then((read) => {
        historyRest.current = performance.now() + historyRestMs;
        historyFailed.current = read.includes(false);
      });
    }
    return true;
  });

  // readBoard shows a change made here. Loaded history waits for its turn.
  function readBoard() {
    if (historyOpen()) return readBoardAgain();
    void refreshThreads('quiet');
    if (boardScope === 'project') void loadProjectThreads(false, true);
  }

  // refreshFromEvents reads what a ticket event says changed. It answers false while the lists cannot be read yet, so
  // the event is not lost.
  function refreshFromEvents(ids?: string[]) {
    if (!readLists()) return false;
    if (activeThreadID.current && (!ids || ids.includes(activeThreadID.current))) void inspectThread(activeThreadID.current, undefined, true);
    return true;
  }

  async function login(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (loginPending || providerPending) return; const generation = ++loginGeneration.current; mounted.current = true; setLoginPending(true); setLoginError(''); setSignInNotice(''); const value = token; setToken('');
    try {
      const response = await fetch('/ui/login', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams(session.password_login ? { username, password: value } : { token: value }), cache: 'no-store' });
      if (response.status === 429) { const text = (await response.text()).trim(); throw new Error(text.startsWith('Too many sign-in attempts.') ? text : 'Too many sign-in attempts. Try again in a minute.'); }
      if (response.status === 400) throw new Error(addressChanged);
      if (response.status === 401) throw new Error(session.password_login ? passwordRefused : tokenRefused);
      if (!response.ok) throw new Error(signInFailed);
      const newSession = await response.json();
      if (mounted.current && loginGeneration.current === generation) {
        setLoginHint('');
        if (newSession.second_step) setSecondStep(true);
        else {
          claimUnsentText(newSession);
          setSession({ ...newSession, password_login: session.password_login });
        }
      }
    } catch (error) { if (mounted.current && loginGeneration.current === generation) setLoginError(error instanceof TypeError ? unreachable : (error as Error).message); }
    finally { if (mounted.current && loginGeneration.current === generation) setLoginPending(false); }
  }
  async function providerSignIn(provider: string) {
    if (loginPending || providerPending) return;
    setProviderPending(provider); setLoginError(''); setLoginHint(''); setSignInNotice('');
    const refused = await startProviderSignIn(provider, { purpose: 'sign-in' });
    if (!refused || !mounted.current) return;
    setProviderPending(''); setLoginError(providerError(refused, provider, session.sign_in_names?.oidc));
  }
  // A password change keeps this session, so the page reads the full session again instead of signing in.
  async function finishPasswordChange() {
    try {
      const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' });
      const current: Session = await response.json();
      if (response.ok && current.authenticated && !current.must_change_password) { claimUnsentText(current); setSession(current); return; }
    } catch { /* Fall through: the page still needs to leave the password screen. */ }
    setSession((previous) => ({ ...previous, must_change_password: false }));
  }
  async function logout() {
    mounted.current = false;
    clearComments();
    const read = threadListRead.current;
    threadListRead.current = null;
    read?.controller.abort();
    await leavePresence();
    try { await fetch('/ui/logout', { method: 'POST', credentials: 'same-origin', headers: { 'X-CSRF-Token': session.csrf || '' }, cache: 'no-store' }); }
    finally {
      stream.current?.close(); stream.current = null; activeSelection.current = ''; selectionGeneration.current++; activeThreadID.current = ''; threadMutationGeneration.current++; loginGeneration.current++; jobRefreshGeneration.current++; scheduleRefreshGeneration.current++;
      moving.current.clear(); setMoves(new Map());
      clearUnsentText(); savedFields.current.clear(); forgetDatedLines(); setThreadPending(false); setSession({ authenticated: false, password_login: session.password_login, sign_in_providers: session.sign_in_providers, sign_in_names: session.sign_in_names }); setDetail(null); setNotifications(undefined); setOpened([]); setInboxError(''); setLastSeen(0); setThread(null); setThreadReads([]); projectRead.current++; projectPagination.current = { page: {} }; projectBusy.current = false; projectOwed.current = false; setBoardScope('mine'); setProjectThreads([]); setProjectStatus(''); setProjectError(''); threadPaginationRef.current = { page: {} }; setThreadPagination(threadPaginationRef.current); setThreadLoading(''); setThreadPageError(''); setThreadJobs([]); setSchedules({}); setJobs({}); setNotice(''); setSetupNotice(''); setFirstRequestID('');
      threadSelection.current = null;
      appendAttempt.current = null;
    }
  }
  // The first request's page says it was sent in place, so that send leaves no toast (sentShown).
  async function queueDraft({ details, checker, ...request }: ThreadRequest, key: string, goalID?: string, sentShown = false) {
    const generation = loginGeneration.current;
    const result = await api<{ thread: Thread; job: Job }>('/v1/threads', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify(checker ? { ...request, agent: undefined, start: false } : request),
    }, session.csrf);
    if (!mounted.current || loginGeneration.current !== generation) return;
    if (checker) {
      try {
        await startPair(result.thread.id, request.agent!, checker, key + '-steps', session.csrf || '');
      } catch {
        void refreshThreads('quiet');
        throw new Error('Ticket saved. Could not confirm the steps. Retry Send from Drafts.');
      }
      if (!mounted.current || loginGeneration.current !== generation) return;
    }
    // The request exists now, so a failed goal attach is reported rather than retried as a new request.
    let attached = true;
    if (goalID) {
      try {
        await api(`/v1/threads/${encodeURIComponent(result.thread.id)}/goal`, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ goal_id: goalID }) }, session.csrf);
      } catch {
        attached = false;
      }
      if (loginGeneration.current !== generation) return;
    }
    const complete = await attachTicketDetails(result.thread, details, session.csrf);
    if (!mounted.current || loginGeneration.current !== generation) return;
    if (!complete) notify('Ticket sent, but some details could not be saved. Check the ticket.', 'error');
    else if (attached) { if (!sentShown) notify(`Sent: ${shorten(request.task)}`, 'note', 'workbench'); }
    else notify('Your ticket was sent, but it could not be added to the goal. Try again from the ticket page.', 'error');
    selectThread(result.thread.id);
    readBoard();
    return result.thread.id;
  }
  // addTicket creates a plain ticket in Todo, without a run. Once signal ends it, it rejects and reports nothing itself.
  async function addTicket({ details, ...ticket }: TicketRequest, key: string, goalID?: string, signal?: AbortSignal, quiet = false) {
    const generation = loginGeneration.current;
    const result = await api<{ thread: Thread }>('/v1/threads', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify({ ...ticket, start: false }), signal,
    }, session.csrf);
    if (!mounted.current || loginGeneration.current !== generation) return;
    let attached = true;
    if (goalID) {
      try {
        await api(`/v1/threads/${encodeURIComponent(result.thread.id)}/goal`, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ goal_id: goalID }), signal }, session.csrf);
      } catch {
        signal?.throwIfAborted();
        attached = false;
      }
      if (loginGeneration.current !== generation) return;
    }
    // Quick add shows the card right under its field, so it only reads the result out.
    const complete = await attachTicketDetails(result.thread, details, session.csrf, signal);
    signal?.throwIfAborted();
    if (!mounted.current || loginGeneration.current !== generation) return;
    if (!complete) notify('Ticket added, but some details could not be saved. Check the ticket.', 'error');
    else if (attached && quiet) announce(`Added: ${shorten(ticket.task)}`);
    else if (attached) notify(`Added: ${shorten(ticket.task)}`);
    else notify('Your ticket was added, but it could not be added to the goal. Try again from its page.', 'error');
    setThreadReads((rows) => rows.some((row) => row.thread.id === result.thread.id) ? rows : [{ thread: result.thread, order: ++threadReadOrder.current }, ...rows]);
    readBoard();
  }
  // loadProjectThreads reads every request others may see in the projects this submitter may read.
  // quiet reads every page already loaded again after a change by someone else, and shows no status.
  async function loadProjectThreads(older = false, quiet = false): Promise<boolean> {
    if (quiet && projectBusy.current) { projectOwed.current = true; return false; }
    const read = ++projectRead.current;
    if (!quiet) {
      projectBusy.current = true;
      setProjectError('');
      setProjectStatus(older ? 'Loading older tickets…' : 'Loading tickets…');
    }
    const order = ++threadReadOrder.current;
    try {
      const mode = older ? 'older' : quiet ? 'quiet' : 'reset';
      const { threads: incoming, pagination } = await readPages(projectPagination.current, mode, async (after) => {
        const cursor = after?.next_cursor ? `&cursor=${encodeURIComponent(after.next_cursor)}` : '';
        const next = await api<ThreadPage>(`/v1/threads?scope=project${cursor}`, { signal: quiet ? AbortSignal.timeout(threadListTimeoutMs) : undefined }, session.csrf);
        if (read !== projectRead.current) throw new Error('A newer read took over.');
        return next;
      });
      if (!mounted.current) return false;
      setProjectError('');
      // A ticket that moved between two pages can be in both; the later read counts.
      const fresh = new Map(incoming.map((row) => [row.id, withSaved(savedFields.current, row, order)]));
      setProjectThreads((rows) => {
        if (older) return [...new Map([...rows, ...fresh.values()].map(row => [row.id, row])).values()];
        const kept = rows.filter((row) => quiet && !fresh.has(row.id) && savedAfter(savedFields.current, row.id, order));
        return [...fresh.values(), ...kept];
      });
      projectPagination.current = pagination;
      setProjectHasMore(!!pagination.page.has_more);
      projectBusy.current = false;
      setProjectStatus('');
      return true;
    } catch (error) {
      if (read === projectRead.current && !quiet) { projectBusy.current = false; setProjectStatus(''); setProjectError((error as Error).message); }
    }
    return false;
  }
  useEffect(() => {
    if (projectStatus || !projectOwed.current) return;
    projectOwed.current = false;
    if (boardScope === 'project') readBoardAgain();
    // Only the end of a read that showed its status pays the owed one.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [projectStatus]);
  // Drop closed projects before paint, even if the new ticket lists never arrive.
  const openProjects = useRef({ csrf: session.csrf, projects: projectsOf(session) });
  useLayoutEffect(() => {
    const last = openProjects.current;
    const projects = projectsOf(session);
    openProjects.current = { csrf: session.csrf, projects };
    if (session.role !== 'submitter' || last.csrf !== session.csrf || last.projects === projects) return;
    const allowed = new Set(session.repositories);
    const visible = (row: Thread) => !row.project || allowed.has(row.project);
    setThreadReads(rows => rows.filter(row => visible(row.thread)));
    setProjectThreads(rows => rows.filter(visible));
    void refreshThreads();
    if (boardScope === 'project') void loadProjectThreads();
    else {
      // A read started in Everyone before switching to Mine must not restore closed projects.
      projectRead.current++;
      projectBusy.current = false;
      setProjectStatus('');
    }
    if (thread && !visible(thread)) {
      setUnavailable(thread.id);
      setThread(null);
    }
    // Only a change of the projects counts, not a new board or an opened request.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session]);
  useEffect(() => {
    if (!newRequest) return;
    // Leaving before the board is there drops the saved request too, so it never fills in a later New request.
    if (!session.authenticated || pageOf(window.location.hash) !== 'workbench') {
      takeNextStart();
      setNewRequest(false);
      return;
    }
    const open = !fullPage && route === 'workbench' && document.getElementById('board-new-request');
    if (!open) return;
    open.click();
    setNewRequest(false);
  }, [newRequest, route, hash, fullPage, session.authenticated]);

  function chooseScope(scope: 'mine' | 'project') {
    setBoardScope(scope);
    if (scope === 'project') void loadProjectThreads(false);
  }

  async function inspectThread(id: string, selection?: { id: string }, quiet = false): Promise<boolean> {
    const generation = threadMutationGeneration.current;
    const order = ++threadReadOrder.current;
    if (!quiet) threadDetailForeground.current = order;
    // A poll only supersedes a pending selection once it supplies usable detail.
    const current = () => generation === threadMutationGeneration.current && activeThreadID.current === id && mounted.current
      && order >= threadDetailForeground.current && order >= threadDetailApplied.current;
    try {
      const result = await api<{ thread: Thread; criteria?: Criterion[]; assets?: TicketAsset[]; jobs?: Job[]; read_only?: boolean; goal?: GoalRef | null }>(`/v1/threads/${encodeURIComponent(id)}`, {}, session.csrf);
      if (!current()) return false;
      if (result.thread.id !== id) throw new Error('Ticket details did not match the requested ticket.');
      threadDetailApplied.current = order;
      // Older detail responses only carry some of the fallback fields on the last run.
      const last = result.jobs?.at(-1);
      const read = withSaved(savedFields.current, {
        outcome: last?.status === 'failed' ? 'failed' : last?.status === 'canceled' ? 'stopped' : undefined,
        stopping: last?.stopping, queued: last?.status === 'queued', ...result.thread, criteria: result.criteria ?? [], assets: result.assets ?? [],
      }, order);
      setUnavailable('');
      setThread(read);
      setThreadGoal(result.goal ?? null);
      setThreadReadOnly(result.read_only === true);
      setThreadJobs(result.jobs || []);
      const incoming = { thread: read, order };
      setThreadReads((rows) => rows.map((row) => row.thread.id === id ? newestThreadRead(row, incoming) : row));
      const pending = threadSelection.current;
      if (pending?.id === id) setThreadFocus(pending);
      return true;
    } catch (error) {
      if (current() && [403, 404].includes((error as ApiError).status ?? 0)) {
        setUnavailable(id);
        setThread(null);
        return false;
      }
      if (quiet) return false;
      if (mounted.current && selection && threadSelection.current === selection && (current() || session.role === 'operator')) threadSelection.current = null;
      if (current()) {
        if (selection && thread?.id !== id) setUnavailable(id);
        else setNotice((error as Error).message);
      }
    }
    return false;
  }
  // True means the immediate reads succeeded. With older tickets loaded, only the open ticket
  // is read immediately. The board refresh is scheduled separately and can still fail.
  async function ticketChanged(id: string) {
    const reads: Promise<boolean>[] = [];
    if (activeThreadID.current === id) { threadMutationGeneration.current++; reads.push(inspectThread(id)); }
    if (historyOpen()) readBoardAgain();
    else {
      reads.push(refreshThreads('quiet'));
      if (boardScope === 'project') reads.push(loadProjectThreads(false));
    }
    return (await Promise.all(reads)).every(Boolean);
  }
  // Preview a move only over the version it started from. A reassignment, completion
  // or new run wins even while the PUT is still in flight.
  const moving = useRef(new Map<string, { before: Thread; fields: Partial<Thread> }>());
  const [moves, setMoves] = useState(new Map(moving.current));
  function unchanged(row: Thread, before: Thread) {
    return row.id === before.id && row.owner === before.owner && row.updated_at === before.updated_at &&
      requestStatus(row).key === requestStatus(before).key;
  }
  function preview(row: Thread) {
    const move = moves.get(row.id);
    return move && unchanged(row, move.before) ? patchThread(row, move.fields) : row;
  }
  async function work(before: Thread, working: boolean) {
    const { id } = before;
    if (moving.current.has(id)) return;
    const generation = loginGeneration.current;
    const fields: Partial<Thread> = working ? { state: 'working', ...(before.backlog ? { backlog: false } : {}), started_at: new Date().toISOString(), owner_mine: true,
      owner: before.owner || session.principal_id, owner_name: before.owner_name || people.find(p => p.id === session.principal_id)?.name || session.account_name }
      : { state: 'todo', started_at: undefined };
    moving.current.set(id, { before, fields });
    setMoves(new Map(moving.current));
    try {
      // Like /owner, the reply only contains the owner. Read the actual state and start time back.
      const owner = await api<OwnerFields>('/v1/threads/' + encodeURIComponent(id) + '/working', {
        method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ working, shown: shownAssignment(before), issue_version: working ? before.github_issue?.version : undefined }), signal: AbortSignal.timeout(15000),
      }, session.csrf);
      if (generation !== loginGeneration.current) return;
      // Keep the confirmed move if a list refresh is busy or this ticket is on an older page.
      const order = ++threadReadOrder.current;
      const confirm = (row: Thread) => unchanged(row, before) ? patchThread(row, { ...fields, ...owner }) : row;
      setThread(current => current && confirm(current));
      setThreadReads(rows => rows.map(row => unchanged(row.thread, before) ? { thread: confirm(row.thread), order } : row));
      setProjectThreads(rows => rows.map(confirm));
      notify(working ? 'Moved to Working' : 'Moved to Todo');
      await ticketChanged(id);
    } catch (cause) {
      if (generation !== loginGeneration.current) return;
      const error = cause as ApiError;
      const changed = error.status === 409 || error.status === 404;
      notify(error.code === 'owned_by_other' ? 'Someone else owns this ticket.' : changed ? 'This ticket has changed.' : 'The card was not moved. Check your connection.', 'error');
      // Without an answer the server may still have moved it, so its own state is read back in every case.
      void ticketChanged(id);
    } finally {
      if (moving.current.get(id)?.before === before) {
        moving.current.delete(id);
        setMoves(new Map(moving.current));
      }
    }
  }
  // applyAssignee shows a saved assignee on the open request and on its board cards. An agent that started work moves
  // the request out of Todo, so the list and the open request are read again.
  function applyAssignee(id: string, fields: Partial<Thread>) {
    // A status moves on by itself, so only a plain assignee holds over a read that started earlier.
    (fields.status === undefined ? applySaved : applyFields)(id, fields);
    if (fields.status === undefined && !('owner' in fields && threads.some(row => row.id === id && personWorking(row)))) return;
    void ticketChanged(id);
  }
  const assign = { self: session.principal_id, work: work, pending: new Set(moves.keys()), people, agents: session.agents, csrf: session.csrf || '', changed: applyAssignee, refresh: ticketChanged, saved: applySaved, refused: readBoardAgain, labels: boardLabels([...threads, ...projectThreads]) };
  function applyFields(id: string, fields: Partial<Thread>) {
    // The answer to a write of someone who signed out since must not reach the next person's tickets.
    if (account.current !== session.principal_id) return;
    setThread((current) => current && current.id === id ? patchThread(current, fields) : current);
    setThreadReads((rows) => rows.map((row) => row.thread.id === id ? { ...row, thread: patchThread(row.thread, fields) } : row));
    setProjectThreads((rows) => rows.map((row) => row.id === id ? patchThread(row, fields) : row));
  }

  // applySaved shows a saved assignee, priority, label list or place, and keeps it over reads that started earlier.
  function applySaved(id: string, fields: Partial<Thread>) {
    if (account.current !== session.principal_id) return;
    savedFields.current.set(id, [...savedFields.current.get(id) ?? [], { fields, order: ++threadReadOrder.current }]);
    applyFields(id, fields);
  }

  // detailChanged reads the open ticket again. The server alone knows the order, the limit and what this person may
  // still open. A read that started before the change cannot replace this one.
  // It answers true when the new list is shown.
  async function detailChanged(id: string, change?: CriterionChange) {
    if (activeThreadID.current !== id) return false;
    // Even if this read fails, a late poll must not replace the write.
    threadDetailForeground.current = threadReadOrder.current + 1;
    if (change) setThread(current => current?.id === id ? { ...current, criteria: applyCriterion(current.criteria ?? [], change) } : current);
    return inspectThread(id, undefined, true);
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
    if (window.matchMedia(dockedReview).matches) {
      document.querySelector('.ticket.is-selected')?.scrollIntoView({ block: 'nearest' });
    }
  }, [threadFocus, renderedThreadID, route]);
  const readEntries = useCallback((id: string, cursor: string, signal: AbortSignal) =>
    api<EntryPage>('/v1/threads/' + encodeURIComponent(id) + '/entries?limit=100' + (cursor ? '&after=' + encodeURIComponent(cursor) : ''), { signal }), []);
  function sendComment(comment: CommentDraft | CommentWrite) {
    if (!thread || activeThreadID.current !== thread.id || threadPending || !mounted.current) return false;
    const id = thread.id;
    const author = session.principal_id ?? '';
    const retry = 'key' in comment ? comment : undefined;
    if (retry && (retry.author !== author || retry.id !== id || !retry.reason || !ticketWrites.snapshot().includes(retry))) return false;
    const row: CommentWrite = retry ? { ...retry, reason: undefined } : {
      ...comment, id, author, key: idempotency(), sequence: nextSequence(),
    };
    storeComment(row);
    void ticketWrites.enqueue(row, signal => api<{ entry?: Entry; started_job_id?: string }>(
      '/v1/threads/' + encodeURIComponent(id) + '/comments', {
        signal, method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': 'comment:' + row.key },
        body: JSON.stringify({ body: row.body, steer_job_id: row.steerJob, reply_only: row.replyOnly || undefined, issue_version: row.starting ? thread.github_issue?.version : undefined, start: thread.github_issue && !row.starting ? false : undefined }),
      }, session.csrf), {
      retry,
      saved: result => {
        removeStoredComment(row);
        if (ticketWrites.snapshot().includes(row)) {
          if (result.started_job_id) notify(answerPending(thread) ? 'Answer sent.' : 'Follow-up sent.');
          else announce(row.steerJob ? 'Note saved.' : 'Comment added.');
        }
        void ticketChanged(id);
        // Keep the returned entry visible until a timeline read catches up.
        if (result.entry?.id) return { ...row, saved: { ...result.entry, client_id: row.key } };
      },
      failed: error => {
        if (!ticketWrites.snapshot().includes(row)) return;
        if ((error as ApiError).code === 'issue_changed' && activeThreadID.current === id) void inspectThread(id);
        const reason = commentFailure(error as ApiError);
        const failed = { ...row, reason };
        storeComment(failed);
        announce('Not sent. ' + reason + '. Try again or discard.', 'assertive');
        return failed;
      },
    }).catch(() => { /* The comment itself shows the refusal. */ });
    return true;
  }
  async function sendInstruction(text: string, key: string, steerJob: string) {
    if (!thread || activeThreadID.current !== thread.id || threadPending) return false;
    const id = thread.id;
    setThreadPending(true);
    try {
      const outcome = await runAction({
        label: (result) => {
          if (result.started_job_id && result.already_finished) return 'It had already finished, so your message was sent as a follow-up.';
          return result.started_job_id ? 'Follow-up sent.' : 'Instructions saved.';
        },
        run: () => api<{ started_job_id?: string; already_finished?: boolean }>('/v1/threads/' + encodeURIComponent(id) + '/comments', {
          method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify({ body: text, steer_job_id: steerJob, stop: true, issue_version: thread.github_issue?.version }),
        }, session.csrf),
      });
      if (!outcome.ok) return false;
      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        await inspectThread(id);
        readBoard();
      }
      return true;
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  // postFollowup adds a follow-up Job to a request. body is the JSON follow-up; key keeps a retried send from adding a second Job.
  const postFollowup = (id: string, body: string, key: string, version?: string) => api<{ job: Job; replayed: boolean }>(`/v1/threads/${encodeURIComponent(id)}/jobs`, { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key, ...(version && { 'Factory-Issue-Version': version }) }, body }, session.csrf);
  // checkFromBoard asks for a check of a finished request from its card's menu, without opening it. The card has no
  // project, so the request is read first for it. A failed send keeps its key, so a retry cannot add a second Job.
  async function checkFromBoard(id: string) {
    const detail = await api<{ jobs?: Job[] }>(`/v1/threads/${encodeURIComponent(id)}`, {}, session.csrf);
    const specification = [...(detail.jobs ?? [])].reverse().find((job) => job.specification)?.specification;
    if (!specification?.repository) throw new Error('Open the ticket to check this work.');
    const body = JSON.stringify({ repository: specification.repository, task: checkRequestTask });
    if (boardFollowupAttempt.current?.thread !== id) boardFollowupAttempt.current = { thread: id, key: idempotency() };
    try {
      await postFollowup(id, body, boardFollowupAttempt.current!.key);
    } catch (error) {
      if ((error as ApiError).code === 'thread_closed') { readBoard(); throw new Error('This ticket is already completed.', { cause: error }); }
      throw error;
    }
    boardFollowupAttempt.current = null;
    if (!mounted.current) return;
    void ticketChanged(id);
  }
  // Start again, Check and Stop and send are explicit Job actions, not comments.
  async function sendFollowup(input: { repository: string; task?: string; agent?: string }, notice?: string, updateOf?: string): Promise<boolean> {
    if (!thread || activeThreadID.current !== thread.id || requestStatus(thread).key === 'done' || threadPending) return false;
    const fingerprint = JSON.stringify({ ...input, update_of: updateOf });
    if (!appendAttempt.current || appendAttempt.current.thread !== thread.id || appendAttempt.current.fingerprint !== fingerprint) appendAttempt.current = { thread: thread.id, fingerprint, key: idempotency() };
    const latest = threadJobs.at(-1);
    if (updateOf && !latest) return false;
    const id = thread.id; const key = updateOf && latest ? 'update-' + latest.id : appendAttempt.current.key; setThreadPending(true);
    try {
      const outcome = await runAction({
        label: (result) => notice ?? (result.replayed ? 'That follow-up was already sent.' : 'Follow-up sent.'),
        run: async () => {
          try { return await postFollowup(id, fingerprint, key, thread.github_issue?.version); }
          catch (error) {
            if ((error as ApiError).code !== 'thread_closed') throw error;
            if (activeThreadID.current === id && mounted.current) await inspectThread(id);
            throw new Error('This ticket is already completed. Its current state has been refreshed.', { cause: error });
          }
        },
      });
      if (!outcome.ok) return false;

      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        appendAttempt.current = null;
        await inspectThread(id);
        readBoard();
      }
      return true;
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  async function completeThread() {
    if (!thread || requestStatus(thread).key === 'done' || threadPending) return; const id = thread.id; setThreadPending(true);
    try {
      const outcome = await runAction({
        label: 'Ticket marked complete.',
        run: async () => {
          try { await api(`/v1/threads/${encodeURIComponent(id)}/complete`, { method: 'POST' }, session.csrf); }
          catch (error) {
            if ((error as ApiError).code !== 'thread_closed') throw error;
            if (activeThreadID.current === id && mounted.current) await inspectThread(id);
            throw new Error('This ticket is already completed. Its current state has been refreshed.', { cause: error });
          }
        },
      });
      if (outcome.ok && activeThreadID.current === id && mounted.current) { threadMutationGeneration.current++; await inspectThread(id); }
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  // A folder approval is queued. The normal ticket refresh reads the Worker's outcome.
  async function approveThread(wanted: () => boolean, result: Job, latestID: string): Promise<ApproveOutcome> {
    if (!thread || requestStatus(thread).key === 'done') return { ok: false, code: 'thread_closed', message: 'This ticket is already completed.' };
    const id = thread.id; setThreadPending(true);
    const documents = documentsResult(result);
    try {
      const outcome = await runAction({
        inlineFailure: true, wanted,
        label: (answer) => answer.applying ? 'Approval sent' : documents ? 'Approved.' : answer.merged ? `Approved. Pull request #${result.pull_request?.number} merged.` : 'Approved. Ticket marked as done.',
        run: async () => {
          const branch = result.folder_result?.other_branch?.open;
          const base = result.pull_request?.review?.base;
          const version = thread.github_issue?.version;
          const headers = latestID ? { ...(version && { 'Factory-Issue-Version': version }), 'If-Match': '"' + latestID + '"', ...(base && { 'Factory-Expected-Base': encodeURIComponent(base) }), ...(branch && { 'Factory-Open-Branch': encodeURIComponent(branch) }) } : undefined;
          return api<{ applying?: boolean; merged?: boolean }>(`/v1/threads/${encodeURIComponent(id)}/merge`, { method: 'POST', headers }, session.csrf);
        },
      });
      if (!outcome.ok) {
        const error = outcome.error as ApiError;
        // Not awaited, so the row has the refusal before it names the new destination.
        if ((error.code === 'base_changed' || error.code === 'issue_changed' || error.code === 'behind' || error.code === 'comparison_unavailable') && activeThreadID.current === id && mounted.current) void inspectThread(id);
        return { ok: false, code: error.code ?? '', message: error.code ? error.message : result.folder_result?.can_approve ? 'Check the project before retrying. Factory did not respond.' : result.can_accept ? 'Factory did not respond. Refresh the ticket before trying again.' : 'Factory could not reach GitHub. Try again in a minute.' };
      }
      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        await inspectThread(id);
        readBoard();
      }
      return { ok: true };
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  // repeatOnSchedule opens Schedules with New schedule filled in from a finished request.
  function repeatOnSchedule(repository: string, task: string) {
    setScheduleStart({ repository, task });
    window.location.hash = '#operations';
  }
  // openSavedRequest opens New request filled in from a saved one. Text not sent yet is replaced only on a yes.
  async function openSavedRequest(template: RequestTemplate) {
    const unsent = loadCompose();
    if (unsent.trim() && unsent !== template.task && !(await confirmLayer({ title: 'Replace your unsent ticket?', body: 'New ticket still holds text you typed earlier.', action: 'Replace', danger: true }))) return;
    startNextRequestFrom(template);
    openNewRequest();
  }


  // A new operator with a ready agent and no requests is offered one ready-made request to the practice project.
  // Where this server keeps projects, a person makes their own instead.
  // The first successful read sets depth to zero until someone loads older tickets.
  const firstRequest = session.role === 'operator' && session.execution_ready === true && !firstRequestID && directory.read && !directory.editable && 'depth' in threadPagination
    && threads.length === 0 && (session.repositories ?? []).includes(practiceProject)
    ? <FirstRequestOffer step={route === 'workbench'} onSend={async (task, key) => {
      setFirstRequestID(await queueDraft({ repository: practiceProject, task }, key, undefined, true) ?? '');
    }}/> : null;
  const readiness = session.execution_ready === false ? <SetupReminder /> : null;
  useAnnounce(!sessionLoaded && 'Opening Factory', 'polite', 1000);
  useAnnounce(signInNotice);
  useAnnounce(loginHint);
  useAnnounce(loginError === passwordRefused ? `${passwordRefused} ${passwordAdvice}` : loginError, 'assertive');
  useAnnounce(setupNotice);
  // A message is read when it changes, so a failed refresh that repeats the same words is read once.
  useAnnounce(!!requestID && thread?.id !== requestID && unavailable !== requestID && 'Loading ticket', 'polite', 1000);
  useAnnounce(!!requestID && thread?.id !== requestID && unavailable === requestID && 'This ticket is not available.', 'assertive');
  useAnnounce(threadPageError, 'assertive');
  useAnnounce(boardScope === 'project' && projectError, 'assertive');
  useAnnounce(route === 'inbox' && inboxError, 'assertive');
  useAnnounce(route === 'inbox' && !inboxError && !notifications && 'Loading Inbox', 'polite', 1000);
  useAnnounce(route === 'workbench' && !!threadLoading && !threads.length && 'Loading tickets', 'polite', 1000);

  const [imported, setImported] = useState(false);
  if (sessionLoaded && session.authenticated && session.must_change_password)
    return <ChoosePasswordPage csrf={session.csrf || ''} known={session.starting_password_known === true} onChanged={() => void finishPasswordChange()} onSignOut={() => void logout()} />;
  if (!sessionLoaded) return <EntryLoading>Opening Factory…</EntryLoading>;
  if (!session.authenticated) return secondStep ? <SignInCode<Session>
    onSignedIn={(signedIn) => { setSecondStep(false); setLoginError(''); claimUnsentText(signedIn); setSession({ ...signedIn, password_login: session.password_login }); }}
    onStartOver={(message) => { setSecondStep(false); setLoginError(message); }}
  /> : <SignInPage
    passwordLogin={session.password_login === true} username={username} onUsername={setUsername} secret={token} onSecret={setToken}
    pending={loginPending} error={loginError} notice={signInNotice} hint={loginHint} onSubmit={login}
    oidcName={session.sign_in_names?.oidc} providers={session.sign_in_providers ?? []} providerPending={providerPending} onProvider={(provider) => void providerSignIn(provider)} onProviderBack={clearProviderPending}
  />;

  const submitterBlocked = route === 'operations' || (route === 'harness' && settingsSection(hash) !== 'notifications');
  const current: Route = session.role === 'submitter' && submitterBlocked ? 'workbench' : route;
  // A Goal page is listed under Goals in the navigation, notebooks under Assets, and This week under the Board.
  // A submitter opens Notifications from the Inbox and has no Settings link, so the Inbox stays marked as the current page.
  const navPage: Route = current === 'goal' ? 'goals' : current === 'notebook' || current === 'asset' ? 'everything' : current === 'digest' ? 'inbox'
    : current === 'harness' && session.role === 'submitter' ? 'inbox' : current;
  async function refreshBoard() {
    const reads = [refreshThreads()];
    // With older pages loaded, Refresh starts again from the newest one.
    if (boardScope === 'project') reads.push(loadProjectThreads(false, !projectPagination.current.depth));
    if (thread && activeThreadID.current === thread.id) reads.push(inspectThread(thread.id));
    return (await Promise.all(reads)).every(Boolean);
  }
  // This week opens from Inbox or the command menu.
  const operator = session.role !== 'submitter';
  const pages: ShellPage[] = [
    ['inbox', 'Inbox', 'inbox-title'],
    ['workbench', 'Board', operator ? 'workbench' : 'threads-title'],
    ['everything', 'Assets', 'everything'],
    ['calendar', 'Calendar', 'calendar'],
    ['goals', 'Goals', 'goals'],
    ...(operator ? [['operations', 'Schedules', 'operations'], ['harness', 'Settings', 'settings', 'foot']] as ShellPage[] : []),
    ['digest', 'This week', 'digest', 'commands'],
  ];
  // Every signed-in page shares one frame so navigation and styling stay consistent.
  const cr = changeRequest(session.provider);
  const folderNames = session.folder_projects ?? noFolders;
  // A request begun on a project's page or in one of its notebooks starts in that project.
  function newRequestHere() {
    const open = route === 'notebook' ? notebookRoute(hash).name : '';
    const project = open ? directory.projects.find(({ folders }) => folders.includes(open)) : directory.current;
    const start = open || (project && startFolder(project, directory.folderOf, recentFolders(session.principal_id)));
    if (start && session.repositories?.includes(start)) startNextRequestFrom({ project: start, folders: project?.folders ?? [start] });
    openNewRequest();
  }
  function openNewRequest() {
    chooseScope('mine');
    setNewRequest(true);
    window.location.hash = 'workbench';
  }
  const setupMessage = setupNotice && <p className="notice success" data-message="note">{setupNotice}</p>;
  const runSheet = <RunSheet csrf={session.csrf || ''} detail={detail} jobs={jobs} onCloseDetail={closeDetail} refreshJobs={refreshJobs}/>;
  const frame = (content: ReactNode, pageLayout = true) => (
    <ChangeRequestContext.Provider value={cr}>
    <AgentRoles.Provider value={roles}><AgentMarks.Provider value={marks}><AgentNames.Provider value={agentNames}>
    <ProjectUser.Provider value={session.principal_id}>
    <MyName.Provider value={people.find(({ id }) => id === session.principal_id)?.name}>
    <AdminInvites.Provider value={session.role === 'submitter' && session.can_invite === false}>
    <FolderProjectsContext.Provider value={folderNames}>
    <FolderNames.Provider value={directory.nameOf}>
    <LimitedProjectsContext.Provider value={session.limited_projects ?? noFolders}>
    <ProjectSourceContext.Provider value={session.role === 'operator' ? projectSource : null}>
      <div className="workbench">
        <AppShell
          role={session.role ?? ''}
          pages={pages}
          projects={directory.links}
          activeProject={directory.current?.href}
          unread={unread}
          current={navPage}
          theme={<ThemeSwitch />}
          onSwitchTheme={() => chooseTheme(getComputedStyle(document.documentElement).colorScheme === 'dark' ? 'light' : 'dark')}
          passwordLogin={session.password_login}
          signInOff={session.sign_in_off}
          onNewRequest={newRequestHere}
          onNewProject={directory.editable ? () => setNewProject(directory.session) : undefined}
          onSignOut={() => { void confirmLeave().then((ok) => { if (ok) void logout(); }); }}
        />
        <main>
          {/* A page's setup result sits in its message slot; the screens without the shared layout show it above them. */}
          {!pageLayout && setupMessage}
          {/* Screens without the page layout show the action toast here; a page's own message slot takes it first. */}
          <div className="page-messages frame-messages"><ToastSlot rank={0} /></div>
          <PageNotices.Provider value={setupMessage}>{content}</PageNotices.Provider>
        </main>
        {newProject === directory.session && directory.editable && <NewProject directory={directory} csrf={session.csrf ?? ''} changed={checkSession} onClose={() => setNewProject('')}/>}
        <ConfirmHost />
        <UndoShortcut />
      </div>
    </ProjectSourceContext.Provider>
    </LimitedProjectsContext.Provider>
    </FolderNames.Provider>
    </FolderProjectsContext.Provider>
    </AdminInvites.Provider>
    </MyName.Provider>
    </ProjectUser.Provider>
    </AgentNames.Provider></AgentMarks.Provider></AgentRoles.Provider>
    </ChangeRequestContext.Provider>
  );
  // agentOf names the agent on a loaded request, or nobody when the request is not loaded or any agent may take it.
  const agentOf = (threadID: string) => {
    const thread = threads.find(row => row.id === threadID);
    const name = thread && threadAgentLabel(session.agents, thread);
    return name === 'Any agent' ? undefined : name;
  };
  const inbox = <InboxList rows={notifications && inboxRows} asked={(id) => transitions.get(id) === 'needs_answer'}
    unread={unreadSince(visit?.seen ?? lastSeen)} threads={threads} agentOf={agentOf} error={inboxError} retry={() => void refreshInbox()}
    open={selectThread} canAnswer={!operator}/>;
  const notificationLink = <IconLink icon="notifications" label="Notification settings" href={notificationSettings} />;
  if (current === 'project') return frame(<ProjectPage showBacklog={() => { setImported(true); window.location.hash = '#workbench'; void refreshBoard(); }} key={hash + directory.session} directory={directory} onNewRequest={(project, folders) => { startNextRequestFrom({ project, folders }); openNewRequest(); }} role={session.role ?? ''} csrf={session.csrf ?? ''} changed={checkSession} />);
  if (current === 'everything') return frame(<EverythingPage key={session.principal_id ?? ''} folders={projectsOf(session)} changed={checkSession} csrf={session.csrf ?? ''} directory={directory} role={session.role ?? ''} hash={hash} onNewRequest={openNewRequest} />);
  if (current === 'asset') return frame(<AssetAddress hash={hash} open={replaceAddress}/>);
  if (current === 'inbox') return frame(<Page id="inbox" title="Inbox" tools={<><a className="inbox-week" href="#digest">This week</a>{notificationLink}</>}>{inbox}</Page>);
  if (current === 'digest') return frame(<WeeklyDigest />);
  if (current === 'account') return frame(<Page id="account" title="Account">
    {session.account_name && !session.sign_in_off && <AccountName name={session.account_name} csrf={session.csrf || ''} saved={name => setSession(previous => ({ ...previous, account_name: name }))}/>}
    {session.password_change && <PasswordSettings onChanged={() => { signedIn.current.read++; }} csrf={session.csrf || ''} change={session.password_change} operator={session.role === 'operator'}/>}
    <TwoStepSettings key={`two-step-${session.csrf}`} csrf={session.csrf || ''} /><LinkedSignIns oidcName={session.sign_in_names?.oidc} key={`sign-ins-${session.csrf}`} csrf={session.csrf || ''} /></Page>);
  if (current === 'agents' || current === 'users') {
    if (hash.startsWith('#users/')) return frame(<PersonPage key={hash} id={decodeRequestID(hash.slice('#users/'.length))} threads={teamThreads}/>);
    const known = { agents: session.agents, threads: teamThreads, operator: session.role === 'operator', csrf: session.csrf || '', failed: sessionFailed, retry: async () => { await checkSession(); } };
    const id = agentFromHash(hash);
    return frame(id ? <AgentPage schedules={schedules.rows} key={id} id={id} {...known}>{firstRequest && <div className="narrow">{firstRequest}</div>}</AgentPage> :
      <UsersPage oidcName={session.sign_in_names?.oidc} key={session.csrf} csrf={known.csrf} self={session.account_name} selfID={session.principal_id} member={!known.operator} canInvite={session.can_invite} signInOff={session.sign_in_off}
        people={people} agentsFailed={sessionFailed} retryAgents={known.retry}>
        <AgentsGroup {...known}/>
      </UsersPage>);
  }
  if (current === 'calendar') return frame(<CalendarPage key={session.principal_id ?? ''} operator={session.role === 'operator'} csrf={session.csrf || ''} repositories={session.repositories ?? noFolders}/>);
  if (current === 'goals') return frame(<GoalsPage threads={threads} people={people} creator={session.principal_id} csrf={session.csrf || ''} repositories={session.repositories}/>);
  if (current === 'notebook') return frame(<NotebookScreen csrf={session.csrf || ''} hash={hash} setup={{ people, agents: session.agents, role: session.role, blocked: session.execution_ready === false, refresh: checkSession }}/>);
  if (current === 'goal') { const goalID = goalIDFromHash(hash); return frame(<GoalPage threads={threads} agentOf={agentOf} people={people} agents={session.agents} key={goalID} csrf={session.csrf || ''} id={goalID}
    onNewTicket={({ id, name, project }) => { startNextRequestFrom({ project, folders: [project], goal: { id, name } }); openNewRequest(); }}/>); }
  const review = (
    <section className="thread-review" aria-label={fullPage ? "Ticket review" : undefined}>
      {notice && <div className="notice error" data-message="error">{notice}</div>}
      {thread?.id === requestID ? <RequestReview
        key={thread.id} thread={preview(thread)} detailChanged={detailChanged} threadJobs={threadJobs} threadReadOnly={threadReadOnly}
        threadHeading={threadHeading} session={session} firstRequestID={firstRequestID}
        threadGoal={threadGoal} setThreadGoal={setThreadGoal} projectSource={projectSource}
        limitationWords={limitationWords} threadPending={threadPending} assign={assign} applyDates={applyFields}
        sendFollowup={sendFollowup} readEntries={readEntries} sendComment={sendComment} sendInstruction={sendInstruction}
        completeThread={completeThread} approveThread={approveThread} inspectThread={inspectThread} ticketChanged={ticketChanged} repeatOnSchedule={repeatOnSchedule}
        cancel={(id) => api(`/v1/jobs/${encodeURIComponent(id)}/cancel`, { method: 'POST' }, session.csrf).then(() => undefined)}
        readStatus={(id) => api<Job>(`/v1/jobs/${encodeURIComponent(id)}`, {}, session.csrf).then((latest) => latest.status)}
      /> : unavailable === requestID ? (
        <><p data-message="note">This ticket is not available.</p>{!fullPage && <IconLink className="request-back" icon="back" label="Back to the Board" href="#workbench" />}</>
      ) : <p data-message="note">Loading ticket…</p>}
    </section>
  );
  if (fullPage) return frame(<TicketPage id={requestID || undefined}>{review}</TicketPage>, false);
  const boardThreads = boardScope === 'project' ? projectThreads : threads;
  const extended = !!threadPagination.depth;
  const emptyBoard = boardScope === 'mine' && 'depth' in threadPagination && !threads.length;
  const projectFailed = boardScope === 'project' && !!projectError;
  const boardError = projectFailed ? projectError : threadPageError;
  const initialLoad = !boardThreads.length && (boardScope === 'mine'
    ? !threadPageError && !emptyBoard
    : !!projectStatus);
  const firstRun = emptyBoard && session.role === 'operator' && (Boolean(firstRequest) || (!directory.stored.length && !session.repositories?.some(name => name !== practiceProject)));
  if (current === 'workbench') return frame(
    <ThreadBoard
      operator={session.role === 'operator'} imported={imported} onImported={() => setImported(false)}
      supportsBacklog={threadPagination.page.supports_backlog}
      loading={initialLoad}
      messages={!requestID && notice && <div className="notice error" data-message="error">{notice}</div>}
      listError={boardError && <ListError message={boardError} retry={() => projectFailed ? loadProjectThreads() : refreshThreads()} />}
      intro={session.role === 'operator' && directory.read && <div className="setup-home">
        <GetStarted executionReady={session.execution_ready} repositories={session.repositories ?? []} practice={firstRun && firstRequest}
        csrf={session.csrf ?? ''} onAgentReady={checkSession} made={directory.stored.length > 0} newProject={directory.editable ? () => setNewProject(directory.session) : undefined}/>
      </div>}
      label={boardScope === 'project' ? "Everyone's tickets" : 'Your tickets'}
      footer={<>
        {boardScope === 'mine' && (
          <div className="thread-pagination">
            {(threadPagination.page.has_more || extended) && (
              <button
                className="secondary"
                type="button"
                aria-disabled={Boolean(threadLoading || threadPagination.expired || !threadPagination.page.has_more)}
                onClick={() => {
                  if (!threadLoading) void refreshThreads('older');
                }}
              >
                Load older tickets
              </button>
            )}
            <span data-message="note" className="muted">
              {(!initialLoad && threadLoading) ||
                (threadPagination.expired
                  ? 'This page link expired. Select Refresh to restart from the newest tickets.'
                  : extended && !threadPagination.page.has_more
                    ? `No older tickets in this view. ${threads.length} loaded.`
                    : extended
                      ? `${threads.length} ${threads.length === 1 ? 'ticket' : 'tickets'} loaded.`
                      : '')}
            </span>
          </div>
        )}
        {boardScope === 'project' && (
          <div className="thread-pagination">
            {projectHasMore && (
              <button className="secondary" type="button" disabled={!!projectStatus} onClick={() => void loadProjectThreads(true)}>
                Load older tickets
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
      threads={moves.size ? boardThreads.map(preview) : boardThreads}
      emptyState={(searching) => initialLoad ? <LoadingRows /> : !boardError && !firstRun && <>
        <EmptyRequests onNewRequest={openNewRequest} searching={searching} />
        {boardScope === 'mine' && session.role === 'submitter' && <TeamWork />}
      </>}
      people={people}
      peopleLoaded={peopleLoaded}
      peopleError={peopleError}
      morePages={boardScope === 'project' ? projectHasMore : threadPagination.page.has_more}
      scope={boardScope}
      onScope={session.role === 'submitter' ? chooseScope : undefined}
      agents={session.agents}
      selectedID={requestID}
      onSelect={selectThread}
      onQueue={async (request, key, goalID) => { await queueDraft(request, key, goalID); }}
      onAddTicket={addTicket}
      onQuickAdd={(ticket, key) => addTicket(ticket, key, undefined, undefined, true)}
      assign={assign}
      onAskCheck={checkFromBoard}
      queueBlocked={session.execution_ready === false}
      queueSetup={<DraftSetup role={session.role} csrf={session.csrf || ''} onReady={checkSession} />}
      repositories={session.repositories}
    >
      {/* An admin keeps saved requests on Schedules, beside the work that repeats. */}
      {session.role === 'submitter' && !initialLoad && !boardError && <RequestTemplatesPanel csrf={session.csrf || ''} repositories={session.repositories} agents={session.agents} />}
    </ThreadBoard>,
  );

  if (current === 'harness') {
    if (session.role === 'operator' && /^#settings\/compute(?:\/|$)/.test(hash)) return frame(<ComputePage key={hash} hash={hash} csrf={session.csrf || ''} onNewRequest={openNewRequest}/>);
    const section = settingsSection(hash);
    const csrf = session.csrf || '';
    // A submitter reaches Notifications from the Inbox and has no other settings, so its back link returns there.
    const back = session.role === 'submitter'
      ? <IconLink className="settings-back" icon="back" label="Back to Inbox" href="#inbox-title" />
      : section?.startsWith('code/') ? <IconLink className="settings-back" icon="back" label="Back to Code" href="#settings/code" />
      : <IconLink className="settings-back" icon="back" label="Back to Settings" href="#settings" />;
    const notificationsSection = section === 'notifications';
    return frame(<Page id="settings" key={csrf} className={'settings-page' + (notificationsSection ? ' notifications-page' : '')}
      label={notificationsSection ? 'Notifications' : undefined} title={section ? settingsTitle(section) : 'Settings'} back={section && back}>
      {!section && <SettingsOverview key={settingsAttempt} retry={retrySettings} session={session} source={projectSource} alertsOn={alerts.enabled} browserStatus={alerts.browserStatus} showSetup={hash === '#setup'} />}
      {section === 'activity' && <>
        {notice && <div className="notice error" data-message="error">{notice}</div>}
        <Activity csrf={csrf} detail={detail} jobs={jobs} onOpen={inspect} onCloseDetail={closeDetail} refreshJobs={refreshJobs}/>
      </>}
      {section === 'code' && <CodeOverview retry={retrySettings} session={session} source={projectSource} changed={checkSession}/>}
      {section === 'code/link' && <GitLinkSettings csrf={csrf} onProjectsChanged={checkSession} />}
      {section === 'code/folder' && <FolderSettings csrf={csrf} onProjectsChanged={checkSession} />}
      {section === 'code/github' && <GitHubSettings csrf={csrf} onRepositoriesChanged={checkSession} />}
      {(section === 'issues' || section === 'code/github') && <IssueIntakeSettings csrf={csrf} monitorOnly={section === 'code/github'} />}
      {notificationsSection && <NotificationChoices alerts={alerts} csrf={csrf} operator={session.role === 'operator'} />}
      {section === 'checks' && <ProjectChecksSettings csrf={csrf} projects={session.repositories ?? []} notebooks={projectSource?.notebooks} />}
    </Page>);
  }
  return frame(
    <TasksAndSchedules opened={scheduleFromHash(hash)} session={session} people={people} schedules={schedules} scheduleRevision={scheduleRevision} jobs={jobs} runSheet={runSheet}
      start={scheduleStart} onStarted={() => setScheduleStart(null)}
      messages={<>
        {readiness}
        {notice && <div className="notice error" data-message="error">{notice}</div>}
      </>}
      onInspect={inspect}
      onRefresh={() => {
        void refreshJobs();
        void refreshSchedules();
      }}
      refreshSchedules={refreshSchedules} refreshJobs={refreshJobs} onError={setNotice}
      onUse={(template) => void openSavedRequest(template)}/>,
  );
}


// An invite link opens its own page, before any account or setup check.
const root = createRoot(document.getElementById('root')!);
root.render(<StrictMode><Announcer/>{window.location.pathname === '/ui/invite' ? insecure ? <InsecureAddress/> : <InvitePage/> : <SetupGate><App/></SetupGate>}</StrictMode>);

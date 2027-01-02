import { changeRequest, ChangeRequestContext } from './change-request';
import { IconLink } from './icons';
import { useMemo, useState, StrictMode, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { RequestPeek, TicketPage } from './request-peek';
import { leavePresence } from './ticket-presence';
import { ConfirmHost } from './layer';
import { Announcer } from './announcer';
import { ToastSlot, UndoShortcut } from './actions';
import { ThreadBoard } from './thread-board';
import { ListError, LoadingRows, Page, PageNotices } from './page';
import { InboxList } from './inbox';
import { threadAgentLabel } from './agent-field';
import { AdminInvites } from './assignee-picker';
import { usePeople } from './thread-owner';
import { clearComments } from './ticket-writes';
import { RequestReview, type Job } from './request-review';
import { SetupGate } from './setup';
import { AgentMarks, AgentNames } from './face';
import { AgentRoles } from './mentions';
import { ComputePage } from './compute';
import { agentMarks } from './face-initials';
import { GitHubSettings } from './github-settings';
import { GitLinkSettings } from './git-link-settings';
import { FolderSettings } from './folder-settings';
import { EmptyRequests } from './first-run-card';
import { TeamWork } from './team-work';
import { practiceProject } from './first-request';
import { DraftSetup } from './draft-setup';
import { IssueIntakeSettings } from './issue-intake-settings';
import { UsersPage } from './users-settings';
import { CodeOverview, SettingsOverview, settingsTitle, settingsSection, notificationSettings } from './settings';
import { GetStarted, SetupReminder } from './setup-checklist';
import { TwoStepSettings } from './two-step';
import { LinkedSignIns } from './sign-in-providers';
import { AccountName } from './account-name';
import { ChoosePasswordPage, PasswordSettings } from './choose-password';
import { InvitePage } from './invite';
import { ProjectChecksSettings } from './project-checks';
import { RequestTemplatesPanel, startNextRequestFrom } from './request-templates';
import { GoalPage, GoalsPage, goalIDFromHash } from './goals';
import { CalendarPage } from './calendar';
import { forgetDatedLines, WeeklyDigest } from './weekly-digest';
import { NotebookScreen } from './notebooks';
import { NewProject } from './project-edit';
import { ProjectPage } from './project-page';
import { useProjects } from './project-directory';
import { EverythingPage } from './everything';
import { confirmLeave } from './notebook-page';
import { ProjectUser } from './repository-field';
import { MyName } from './turn';
import { AssetAddress } from './asset-address';
import { AgentPage, AgentsGroup, PersonPage } from './agents-page';
import { NotificationChoices, useDoneAlerts } from './alerts';
import { AppShell, type ShellPage } from './app-shell';
import { EntryLoading, InsecureAddress, insecure } from './entry-page';
import { clearUnsentText } from './draft-storage';
import { ProjectSourceContext } from './project-source';
import { FolderNames, FolderProjectsContext } from './folder-names';
import { LimitedProjectsContext } from './project-lock';
import { api } from './api';
import { limitationWords } from './limitation-words';
import { Activity } from './activity';
import { agentFromHash, replaceOldLinks, decodeRequestID, scheduleFromHash, type Route } from './route';
import { RunSheet, TasksAndSchedules } from './tasks-and-schedules';
import { chooseTheme, ThemeSwitch } from './theme';
import { useSession, projectsOf } from './use-session';
import { useAddress } from './use-address';
import { useNotices } from './use-notices';
import { useSources } from './use-sources';
import { useInbox } from './use-inbox';
import { useRuns } from './use-runs';
import { useSchedules } from './use-schedules';
import { useTicketLists } from './use-ticket-lists';
import { useOpenTicket, useFollowTicket } from './use-open-ticket';
import { useLiveTickets } from './use-live-tickets';
import { useTicketChanges } from './use-ticket-changes';
import { useTicketActions } from './use-ticket-actions';
import { useNewTickets } from './use-new-tickets';
import { useSignIn, SignInEntry } from './sign-in';
import { useAnnouncements } from './use-announcements';
import './style.css';

const noFolders: string[] = [];

replaceOldLinks();

function App() {
  const auth = useSession(unmount);
  const { session, setSession, sessionFailed, checkSession, overtakeChecks, mounted, loginGeneration } = auth;
  const address = useAddress(auth);
  const { route, hash, requestID, fullPage, replaceAddress } = address;
  const notices = useNotices(route);
  const { notice, setNotice, setupNotice } = notices;
  const roles = useMemo(() => new Map((session.agents ?? []).map(agent => [agent.name, agent.role ?? ''])), [session.agents]);
  const marks = useMemo(() => agentMarks(session.agents ?? []), [session.agents]);
  const agentNames = useMemo(() => new Map((session.agents ?? []).map(agent => [agent.name, agent.label])), [session.agents]);
  const [newProject, setNewProject] = useState('');
  const directory = useProjects(session.repositories ?? noFolders, session.folder_projects ?? noFolders, session.authenticated ? JSON.stringify([session.principal_id, session.csrf, session.role]) : '', route === 'project' ? hash : '', route === 'everything');
  const lists = useTicketLists(auth);
  const { own, project } = lists;
  const { teamThreads, boardScope, chooseScope, imported, setImported } = lists;
  const { threads, threadPagination, threadLoading, threadPageError, refreshThreads } = own;
  const { projectThreads, projectHasMore, projectStatus, projectError, loadProjectThreads } = project;
  const ticket = useOpenTicket(auth, address, lists, setNotice);
  const { thread, threadJobs, threadGoal, setThreadGoal, threadReadOnly, unavailable, threadHeading, threadPending, inspectThread, detailChanged, selectThread, closePeek } = ticket;
  const sources = useSources(session, address, thread?.id);
  const { projectSource, settingsAttempt, retrySettings } = sources;
  const { people, loaded: peopleLoaded, peopleError } = usePeople(!!session.authenticated, session.csrf ?? '', session.account_name);
  const inbox = useInbox(session, address);
  const alerts = useDoneAlerts(threads, selectThread, session.csrf ?? '');
  const runs = useRuns(auth, address, setNotice);
  const { jobs, detail, refreshJobs, inspect, closeDetail } = runs;
  const scheduleData = useSchedules(auth);
  const { schedules, scheduleRevision, refreshSchedules, scheduleStart, setScheduleStart, repeatOnSchedule } = scheduleData;
  const signIn = useSignIn(auth);
  const live = useLiveTickets(auth, lists, ticket, inbox, runs, scheduleData);
  const { ticketChanged, refreshBoard } = live;
  const changes = useTicketChanges(auth, lists, ticket, people, live);
  const { assign, preview, previewAll, applyFields, checkFromBoard } = changes;
  const actions = useTicketActions(auth, ticket, live);
  const { readEntries, sendComment, sendInstruction, sendFollowup, completeThread, approveThread } = actions;
  const newTickets = useNewTickets(auth, address, directory, lists, selectThread, live.readBoard);
  const { queueDraft, addTicket, openNewRequest, newRequestHere, openSavedRequest, firstRequestID, firstRequest } = newTickets;

  async function logout() {
    mounted.current = false;
    clearComments();
    own.stop();
    await leavePresence();
    try { await fetch('/ui/logout', { method: 'POST', credentials: 'same-origin', headers: { 'X-CSRF-Token': session.csrf || '' }, cache: 'no-store' }); }
    finally {
      loginGeneration.current++;
      clearUnsentText(); forgetDatedLines();
      setSession({ authenticated: false, password_login: session.password_login, sign_in_providers: session.sign_in_providers, sign_in_names: session.sign_in_names });
      for (const part of [runs, scheduleData, lists, ticket, changes, actions, newTickets, inbox, notices]) part.reset();
    }
  }

  useFollowTicket(auth, address, ticket);
  const readiness = session.execution_ready === false ? <SetupReminder /> : null;
  useAnnouncements(signIn, setupNotice, address, ticket, lists, inbox);
  if (signIn.sessionLoaded && session.authenticated && session.must_change_password)
    return <ChoosePasswordPage csrf={session.csrf || ''} known={session.starting_password_known === true} onChanged={() => void signIn.finishPasswordChange()} onSignOut={() => void logout()} />;
  if (!signIn.sessionLoaded) return <EntryLoading>Opening Factory…</EntryLoading>;
  if (!session.authenticated) return <SignInEntry auth={auth} signIn={signIn}/>;

  const submitterBlocked = route === 'operations' || (route === 'harness' && settingsSection(hash) !== 'notifications');
  const current: Route = session.role === 'submitter' && submitterBlocked ? 'workbench' : route;
  // A Goal page is listed under Goals in the navigation, notebooks under Assets, and This week under the Board.
  // A submitter opens Notifications from the Inbox and has no Settings link, so the Inbox stays marked as the current page.
  const navPage: Route = current === 'goal' ? 'goals' : current === 'notebook' || current === 'asset' ? 'everything' : current === 'digest' ? 'inbox'
    : current === 'harness' && session.role === 'submitter' ? 'inbox' : current;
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
          unread={inbox.unread}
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
  const notificationLink = <IconLink icon="notifications" label="Notification settings" href={notificationSettings} />;
  if (current === 'project') return frame(<ProjectPage showBacklog={() => { setImported(true); window.location.hash = '#workbench'; void refreshBoard(); }} key={hash + directory.session} directory={directory} onNewRequest={(project, folders) => { startNextRequestFrom({ project, folders }); openNewRequest(); }} role={session.role ?? ''} csrf={session.csrf ?? ''} changed={checkSession} />);
  if (current === 'everything') return frame(<EverythingPage key={session.principal_id ?? ''} folders={projectsOf(session)} changed={checkSession} csrf={session.csrf ?? ''} directory={directory} role={session.role ?? ''} hash={hash} onNewRequest={openNewRequest} />);
  if (current === 'asset') return frame(<AssetAddress hash={hash} open={replaceAddress}/>);
  if (current === 'inbox') return frame(<Page id="inbox" title="Inbox" tools={<><a className="inbox-week" href="#digest">This week</a>{notificationLink}</>}>
    <InboxList rows={inbox.rows} asked={inbox.asked} unread={inbox.isUnread} threads={threads} agentOf={agentOf} error={inbox.inboxError} retry={() => void inbox.refreshInbox()}
      open={selectThread} canAnswer={!operator}/>
  </Page>);
  if (current === 'digest') return frame(<WeeklyDigest />);
  if (current === 'account') return frame(<Page id="account" title="Account">
    {session.account_name && !session.sign_in_off && <AccountName name={session.account_name} csrf={session.csrf || ''} saved={name => setSession(previous => ({ ...previous, account_name: name }))}/>}
    {session.password_change && <PasswordSettings onChanged={overtakeChecks} csrf={session.csrf || ''} change={session.password_change} operator={session.role === 'operator'}/>}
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
      threads={previewAll(boardThreads)}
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
    if (session.role === 'operator' && /^#settings\/compute(?:\/|$)/.test(hash)) return frame(<ComputePage key={hash} hash={hash} csrf={session.csrf || ''}/>);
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
const unmount = () => root.unmount();
root.render(<StrictMode><Announcer/>{window.location.pathname === '/ui/invite' ? insecure ? <InsecureAddress/> : <InvitePage/> : <SetupGate><App/></SetupGate>}</StrictMode>);

import { IconLink } from './icons';
import { useState, StrictMode, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { TicketPage } from './request-peek';
import { leavePresence } from './ticket-presence';
import { Announcer } from './announcer';
import { Page } from './page';
import { InboxList } from './inbox';
import { threadAgentLabel } from './agent-field';
import { usePeople } from './thread-owner';
import { clearComments } from './ticket-writes';
import { SetupGate } from './setup';
import { notificationSettings } from './settings';
import { TwoStepSettings } from './two-step';
import { LinkedSignIns } from './sign-in-providers';
import { AccountName } from './account-name';
import { ChoosePasswordPage, PasswordSettings } from './choose-password';
import { InvitePage } from './invite';
import { startNextRequestFrom } from './request-templates';
import { GoalPage, GoalsPage, goalIDFromHash } from './goals';
import { CalendarPage } from './calendar';
import { forgetDatedLines, WeeklyDigest } from './weekly-digest';
import { NotebookScreen } from './notebooks';
import { ProjectPage } from './project-page';
import { useProjects } from './project-directory';
import { EverythingPage } from './everything';
import { AssetAddress } from './asset-address';
import { useDoneAlerts } from './alerts';
import { EntryLoading, InsecureAddress, insecure } from './entry-page';
import { clearUnsentText } from './draft-storage';
import { replaceOldLinks } from './route';
import { useSession, projectsOf, noFolders } from './use-session';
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
import { TicketReview } from './ticket-review';
import { BoardPage } from './board-page';
import { SettingsPage } from './settings-page';
import { UsersPages } from './users-pages';
import { SchedulesPage } from './schedules-page';
import { AppFrame } from './app-frame';
import { SessionContexts } from './session-contexts';
import { shownPage } from './shown-page';
import './style.css';

replaceOldLinks();

// App holds the state of the signed-in app, one hook for each subject, and shows the page the address names.
// The hooks are called in the order of their first reads.
function App() {
  const auth = useSession(unmount);
  const { session, setSession, checkSession, mounted, loginGeneration } = auth;
  const address = useAddress(auth);
  const { route, hash, requestID, fullPage } = address;
  const notices = useNotices(route);
  const { notice, setNotice, setupNotice } = notices;
  const [newProject, setNewProject] = useState('');
  const directory = useProjects(session.repositories ?? noFolders, session.folder_projects ?? noFolders, session.authenticated ? JSON.stringify([session.principal_id, session.csrf, session.role]) : '', route === 'project' ? hash : '', route === 'everything');
  const lists = useTicketLists(auth);
  const { threads } = lists.own;
  const ticket = useOpenTicket(auth, address, lists, setNotice);
  const sources = useSources(session, address, ticket.thread?.id);
  const { projectSource } = sources;
  const people = usePeople(!!session.authenticated, session.csrf ?? '', session.account_name);
  const inbox = useInbox(session, address);
  const alerts = useDoneAlerts(threads, ticket.selectThread, session.csrf ?? '');
  const runs = useRuns(auth, address, setNotice);
  const scheduleData = useSchedules(auth);
  const signIn = useSignIn(auth);
  const live = useLiveTickets(auth, lists, ticket, inbox, runs, scheduleData);
  const changes = useTicketChanges(auth, lists, ticket, people.people, live);
  const actions = useTicketActions(auth, ticket, live);
  const newTickets = useNewTickets(auth, address, directory, lists, ticket.selectThread, live.readBoard);
  useFollowTicket(auth, address, ticket);
  useAnnouncements(signIn, setupNotice, address, ticket, lists, inbox);

  async function logout() {
    mounted.current = false;
    clearComments();
    lists.own.stop();
    await leavePresence();
    try { await fetch('/ui/logout', { method: 'POST', credentials: 'same-origin', headers: { 'X-CSRF-Token': session.csrf || '' }, cache: 'no-store' }); }
    finally {
      loginGeneration.current++;
      clearUnsentText(); forgetDatedLines();
      setSession({ authenticated: false, password_login: session.password_login, sign_in_providers: session.sign_in_providers, sign_in_names: session.sign_in_names });
      for (const part of [runs, scheduleData, lists, ticket, changes, actions, newTickets, inbox, notices]) part.reset();
    }
  }

  if (signIn.sessionLoaded && session.authenticated && session.must_change_password)
    return <ChoosePasswordPage csrf={session.csrf || ''} known={session.starting_password_known === true} onChanged={() => void signIn.finishPasswordChange()} onSignOut={() => void logout()} />;
  if (!signIn.sessionLoaded) return <EntryLoading>Opening Factory…</EntryLoading>;
  if (!session.authenticated) return <SignInEntry auth={auth} signIn={signIn}/>;

  const operator = session.role !== 'submitter';
  const current = shownPage(route, hash, session.role);
  const frame = (content: ReactNode) => (
    <SessionContexts session={session} directory={directory} people={people.people} projectSource={projectSource}>
      <AppFrame auth={auth} directory={directory} current={current} unread={inbox.unread} setupNotice={setupNotice} pageLayout={!fullPage}
        newProject={newProject} setNewProject={setNewProject} onNewRequest={newTickets.newRequestHere} onSignOut={() => void logout()}>
        {content}
      </AppFrame>
    </SessionContexts>
  );
  // agentOf names the agent on a loaded request, or nobody when the request is not loaded or any agent may take it.
  const agentOf = (threadID: string) => {
    const thread = threads.find(row => row.id === threadID);
    const name = thread && threadAgentLabel(session.agents, thread);
    return name === 'Any agent' ? undefined : name;
  };
  const notificationLink = <IconLink icon="notifications" label="Notification settings" href={notificationSettings} />;
  if (current === 'project') return frame(<ProjectPage showBacklog={() => { lists.setImported(true); window.location.hash = '#workbench'; void live.refreshBoard(); }} key={hash + directory.session} directory={directory} onNewRequest={(project, folders) => { startNextRequestFrom({ project, folders }); newTickets.openNewRequest(); }} role={session.role ?? ''} csrf={session.csrf ?? ''} changed={checkSession} />);
  if (current === 'everything') return frame(<EverythingPage key={session.principal_id ?? ''} folders={projectsOf(session)} changed={checkSession} csrf={session.csrf ?? ''} directory={directory} role={session.role ?? ''} hash={hash} onNewRequest={newTickets.openNewRequest} />);
  if (current === 'asset') return frame(<AssetAddress hash={hash} open={address.replaceAddress}/>);
  if (current === 'inbox') return frame(<Page id="inbox" title="Inbox" tools={<><a className="inbox-week" href="#digest">This week</a>{notificationLink}</>}>
    <InboxList rows={inbox.rows} asked={inbox.asked} unread={inbox.isUnread} threads={threads} agentOf={agentOf} error={inbox.inboxError} retry={() => void inbox.refreshInbox()}
      open={ticket.selectThread} canAnswer={!operator}/>
  </Page>);
  if (current === 'digest') return frame(<WeeklyDigest />);
  if (current === 'account') return frame(<Page id="account" title="Account">
    {session.account_name && !session.sign_in_off && <AccountName name={session.account_name} csrf={session.csrf || ''} saved={name => setSession(previous => ({ ...previous, account_name: name }))}/>}
    {session.password_change && <PasswordSettings onChanged={auth.overtakeChecks} csrf={session.csrf || ''} change={session.password_change} operator={session.role === 'operator'}/>}
    <TwoStepSettings key={`two-step-${session.csrf}`} csrf={session.csrf || ''} /><LinkedSignIns oidcName={session.sign_in_names?.oidc} key={`sign-ins-${session.csrf}`} csrf={session.csrf || ''} /></Page>);
  if (current === 'agents' || current === 'users') return frame(<UsersPages auth={auth} hash={hash} people={people.people} teamThreads={lists.teamThreads} schedules={scheduleData.schedules.rows} firstRequest={newTickets.firstRequest}/>);
  if (current === 'calendar') return frame(<CalendarPage key={session.principal_id ?? ''} operator={session.role === 'operator'} csrf={session.csrf || ''} repositories={session.repositories ?? noFolders}/>);
  if (current === 'goals') return frame(<GoalsPage threads={threads} people={people.people} creator={session.principal_id} csrf={session.csrf || ''} repositories={session.repositories}/>);
  if (current === 'notebook') return frame(<NotebookScreen csrf={session.csrf || ''} hash={hash} setup={{ people: people.people, agents: session.agents, role: session.role, blocked: session.execution_ready === false, refresh: checkSession }}/>);
  if (current === 'goal') { const goalID = goalIDFromHash(hash); return frame(<GoalPage threads={threads} agentOf={agentOf} people={people.people} agents={session.agents} key={goalID} csrf={session.csrf || ''} id={goalID}
    onNewTicket={({ id, name, project }) => { startNextRequestFrom({ project, folders: [project], goal: { id, name } }); newTickets.openNewRequest(); }}/>); }
  if (current === 'harness') return frame(<SettingsPage auth={auth} hash={hash} notice={notice} sources={sources} alerts={alerts} runs={runs}/>);
  if (current === 'operations') return frame(<SchedulesPage auth={auth} hash={hash} people={people.people} notice={notice} setNotice={setNotice} runs={runs} scheduleData={scheduleData}
    onUse={(template) => void newTickets.openSavedRequest(template)}/>);

  const review = <TicketReview session={session} address={address} notice={notice} ticket={ticket} changes={changes} actions={actions} ticketChanged={live.ticketChanged}
    projectSource={projectSource} firstRequestID={newTickets.firstRequestID} repeatOnSchedule={scheduleData.repeatOnSchedule}/>;
  if (fullPage) return frame(<TicketPage id={requestID || undefined}>{review}</TicketPage>);
  return frame(<BoardPage auth={auth} directory={directory} people={people} lists={lists} requestID={requestID} notice={notice} ticket={ticket} changes={changes} newTickets={newTickets}
    refreshBoard={live.refreshBoard} onNewProject={() => setNewProject(directory.session)}>{review}</BoardPage>);
}

// An invite link opens its own page, before any account or setup check.
const root = createRoot(document.getElementById('root')!);
const unmount = () => root.unmount();
root.render(<StrictMode><Announcer/>{window.location.pathname === '/ui/invite' ? insecure ? <InsecureAddress/> : <InvitePage/> : <SetupGate><App/></SetupGate>}</StrictMode>);

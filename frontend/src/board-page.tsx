import type { ReactNode } from 'react';
import { RequestPeek } from './request-peek';
import { ThreadBoard } from './thread-board';
import { ListError, LoadingRows } from './page';
import { EmptyRequests } from './first-run-card';
import { TeamWork } from './team-work';
import { practiceProject } from './first-request';
import { DraftSetup } from './draft-setup';
import { GetStarted } from './setup-checklist';
import { RequestTemplatesPanel } from './request-templates';
import type { SignedIn } from './use-session';
import type { TicketLists } from './use-ticket-lists';
import type { OpenTicket } from './use-open-ticket';
import type { LiveTickets } from './use-live-tickets';
import type { TicketChanges } from './use-ticket-changes';
import type { NewTickets } from './use-new-tickets';
import type { ProjectDirectory } from './project-directory';
import type { People } from './thread-owner';

type Props = {
  auth: SignedIn; directory: ProjectDirectory; people: People; lists: TicketLists; requestID: string; notice: string;
  ticket: OpenTicket; changes: TicketChanges; newTickets: NewTickets; refreshBoard: LiveTickets['refreshBoard'];
  onNewProject: () => void;
  // children is the open ticket, shown in a side panel.
  children: ReactNode;
};

// BoardPage picks the list of the Board and says how far it is read.
export function BoardPage({ auth: { session, checkSession }, directory, people: { people, loaded: peopleLoaded, peopleError }, lists, requestID, notice, ticket: { selectThread, closePeek }, changes, newTickets, refreshBoard, onNewProject, children }: Props) {
  const { own: { threads, threadPagination, threadLoading, threadPageError, refreshThreads }, boardScope, chooseScope, imported, setImported } = lists;
  const { projectThreads, projectHasMore, projectStatus, projectError, loadProjectThreads } = lists.project;
  const { assign, previewAll, checkFromBoard } = changes;
  const { queueDraft, addTicket, openNewRequest, firstRequest } = newTickets;
  const boardThreads = boardScope === 'project' ? projectThreads : threads;
  const extended = !!threadPagination.depth;
  const emptyBoard = boardScope === 'mine' && 'depth' in threadPagination && !threads.length;
  const projectFailed = boardScope === 'project' && !!projectError;
  const boardError = projectFailed ? projectError : threadPageError;
  const initialLoad = !boardThreads.length && (boardScope === 'mine'
    ? !threadPageError && !emptyBoard
    : !!projectStatus);
  const firstRun = emptyBoard && session.role === 'operator' && (Boolean(firstRequest) || (!directory.stored.length && !session.repositories?.some(name => name !== practiceProject)));
  return (
    <ThreadBoard
      operator={session.role === 'operator'} imported={imported} onImported={() => setImported(false)}
      supportsBacklog={threadPagination.page.supports_backlog}
      loading={initialLoad}
      messages={!requestID && notice && <div className="notice error" data-message="error">{notice}</div>}
      listError={boardError && <ListError message={boardError} retry={() => projectFailed ? loadProjectThreads() : refreshThreads()} />}
      intro={session.role === 'operator' && directory.read && <div className="setup-home">
        <GetStarted executionReady={session.execution_ready} repositories={session.repositories ?? []} practice={firstRun && firstRequest}
        csrf={session.csrf ?? ''} onAgentReady={checkSession} made={directory.stored.length > 0} newProject={directory.editable ? onNewProject : undefined}/>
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
        {requestID && <RequestPeek key={requestID} id={requestID} close={closePeek}>{children}</RequestPeek>}
      </>}
      onRefresh={refreshBoard}
      key={session.csrf}
      threads={previewAll(boardThreads)}
      emptyState={(searching) => initialLoad ? <LoadingRows /> : !boardError && !firstRun && <>
        <EmptyRequests onNewRequest={openNewRequest} searching={searching} />
        {boardScope === 'mine' && session.role === 'submitter' && <TeamWork />}
      </>}
      me={session.principal_id} people={people}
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
    </ThreadBoard>
  );
}

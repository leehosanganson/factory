import { api } from './api';
import { TicketHeader, useOpenColumn } from './request-peek';
import { UpdatedLine } from './updated';
import { ProjectPictureMark } from './project-pictures';
import { projectHref } from './project-groups';
import { movable, useTicketFields } from './ticket-fields';
import { TicketMarks } from './ticket-marks';
import { StepLine as TicketStepLine } from './ticket-steps';
import { useCriteria } from './success-criteria';
import type { CriterionChange } from './ticket-criteria';
import { useTicketAssets } from './ticket-asset-lists';
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type Ref } from 'react';
import { Icon, IconButton } from './icons';
import type { PublishingProvider } from './change-request';
import { RunPlace, type RunDetails } from './trust-line';
import type { AgentStep } from './live-step';
import { AgentChip, threadLabel, type CardAction, type Thread } from './thread-card';
import { useTicketPresence } from './ticket-presence';
import { statusEntry, answerPending, personWorking, requestStatus, StateMark, StatusChip } from './status';
import { userHref } from './route';
import { ownerLabel } from './thread-owner';
import { assignedAgentLabel, ThreadAssigneePicker, ThreadReviewerPicker, type ThreadAssign } from './assignee-picker';
import { DateSummary, ThreadDatesControl, type DateFields } from './thread-due-date';
import { ThreadGoalControl, type GoalRef } from './goals';
import { useNotebookReview, type NotebookDecision } from './notebook-review';
import { isNotebookRepository } from './notebook-api';
import { useFolderLabel } from './folder-names';
import type { GivenNote } from './given-notes';
import { personTurn, TurnFace } from './turn';
import type { DiscussionProps } from './discussion';
import { TaskControls, TicketTaskList } from './ticket-tasks';
import { useTicketTasks } from './use-ticket-tasks';
import { taskState } from './task-list';
import { agentLabel, threadAgentLabel, type AgentChoice } from './agent-field';
import type { FolderResult } from './folder-result';
import type { ProjectSource } from './project-source';
import type { CheckEvidence } from './check-setup';
import { RunCommit, isNotebookJob, isUnfinishedJob } from './run-checks';
import { useShownWhole } from './whole-documents';
import { confirmLayer } from './layer';
import { deliveryWords, type Delivery } from './work-copy';
import { useAnnounce, useAnnounceChange } from './announcer';
import { AssetTag } from './asset-tag';
import { ShownResults, ChangesLink } from './changed-files';
import { runDescription, date, approvalJob, newestNotes, EarlierAttempts, Instructions } from './ticket-result';
import { FoldedCriteria, focusLost, TeammateReview, TodoTicket, MoreMenu, Decision } from './ticket-decision';

export { plural } from './changed-files';
export { checkRequestTask } from './ticket-decision';

export type Session = {
  provider?: PublishingProvider;
  repositories?: string[];
  folder_projects?: string[];
  // limited_projects are the projects of the list that not everyone may open.
  limited_projects?: string[];
  agents?: AgentChoice[];
  execution_ready?: boolean;
  password_login?: boolean;
  // account_name is the signed-in person's own shown name, sent only when they can change it.
  account_name?: string;
  must_change_password?: boolean;
  // starting_password_known: this sign-in used the starting password a moment ago, so it need not be typed again.
  starting_password_known?: boolean;
  // password_change says where the signed-in person's password can be changed; absent when they have none.
  password_change?: 'here' | 'password_file';
  sign_in_off?: boolean;
  sign_in_providers?: string[];
  sign_in_names?: { oidc?: string };
  // can_invite says whether this person may invite people right now; absent for a session without an account here.
  can_invite?: boolean;
  authenticated: boolean;
  principal_id?: string;
  csrf?: string;
  role?: 'operator' | 'submitter';
};
export type PullRequestReview = {
  state: 'waiting' | 'approved' | 'changes_requested' | 'merged' | 'closed';
  by?: string;
  factory_by?: string;
  at?: string;
  behind?: boolean;
  comparison_unavailable?: boolean;
  // base is the branch the pull request goes into.
  base?: string;
};

export type Job = RunDetails & {
  failure_reason?: string;
  title?: string;
  submitter_name?: string;
  interrupted?: boolean;
  // request_status and request_closed are the request's own state, sent only on its newest run in the operator's list.
  request_status?: string;
  request_closed?: boolean;
  agent_name?: string;
  // waiting says that a queued run's agent is not available.
  waiting?: string;
  computer?: string;
  fresh?: { job: string; source: string; destination: string; revision: number };
  requested_agent?: string;
  steps?: AgentStep[];
  recorded_progress?: { stage: string; state: string };
  specification?: { repository: string; task: string };
  recovery_state?: 'needs_operator' | 'not_needed' | 'unavailable';
  proof?: { key: string; name: string; caption?: string; requirement?: string; media_type?: string; reason?: string }[];
  reply?: string;
  reply_truncated?: boolean;
  changes?: ChangedFile[];
  changes_truncated?: boolean;
  // notes are the project's notes the agent got copies of, as far as this viewer can open them; notes_total also counts those that a long list leaves out.
  notes?: GivenNote[];
  notes_total?: number;
  // can_merge is true when this viewer may approve, which merges the pull request. A missing value means no.
  pull_request?: { url: string; number: number; commit?: string; head?: string; review?: PullRequestReview; update?: boolean; can_merge?: boolean;
    merge_blocked?: 'changed' | 'unknown' | 'pending' | 'criteria' | 'closed' };
  delivery?: Delivery;
  download?: boolean;
  download_left_out?: number;
  download_too_large?: boolean;
  folder_result?: FolderResult;
  can_accept?: boolean;
  stopping?: boolean;
  // can_stop is true when this viewer may stop the run. A missing value means no.
  can_stop?: boolean;
  awaiting_answer?: { question: string };
  id: string;
  status: string;
  created_at: string;
  updated_at: string;
  submitted_by?: string;
  worker?: { worker_id: string; boot_id: string };
  progress?: { stage: string; state: string };
  provider?: { repository: string; number: number; url?: string };
  verification?: { checks?: CheckEvidence[]; limitations?: string[] };
};
export type ChangedFile = { path: string; added: number; deleted: number; binary?: boolean; preview?: string; preview_truncated?: boolean };
export type ReviewProps = DiscussionProps & {
  sendInstruction: (text: string, key: string, job: string) => Promise<boolean>;
  detailChanged: (id: string, change?: CriterionChange) => Promise<boolean>;
  limitationWords: Record<string, string>;
  thread: Thread;
  threadJobs: Job[];
  threadReadOnly: boolean;
  session: Session;
  threadGoal: GoalRef | null;
  projectSource?: ProjectSource;
  threadHeading: Ref<HTMLHeadingElement>;
  firstRequestID: string;
  threadPending: boolean;
  assign: ThreadAssign;
  applyDates: (id: string, fields: DateFields) => void;
  setThreadGoal: (goal: GoalRef | null) => void;
  inspectThread: (id: string) => Promise<unknown>;
  ticketChanged: (id: string) => Promise<boolean>;
  repeatOnSchedule: (repo: string, task: string) => void;
  cancel: (id: string) => Promise<void>;
  readStatus: (id: string) => Promise<string>;
  sendFollowup: (input: { repository: string; task?: string; agent?: string }, notice?: string, updateOf?: string) => Promise<boolean>;
  completeThread: () => void;
  approveThread: (wanted: () => boolean, job: Job, latestID: string) => Promise<ApproveOutcome>;
};
export type ApproveOutcome = { ok: true } | { ok: false; code: string; message: string };
function FreshStart({ choice, waiting, review, onStarted }: { onStarted: () => void; choice: NonNullable<Job['fresh']>; waiting?: string; review: Pick<OwnerProps, 'session' | 'ticketChanged' | 'thread' | 'threadPending'> }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  async function start() {
    const accepted = await confirmLayer({ title: 'Start afresh?', action: 'Start afresh',
      body: `On ${choice.destination}, the agent will use a clean project copy and the ticket discussion. Changes only on ${choice.source} will stay there and won't be included.` });
    if (!accepted) return;
    setBusy(true);
    setError('');
    try {
      await api(`/v1/threads/${encodeURIComponent(review.thread.id)}/fresh`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(choice) }, review.session.csrf);
      if (focusLost()) onStarted();
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      await review.ticketChanged(review.thread.id);
      setBusy(false);
    }
  }
  return <div className="fresh-start">
    <span>{waiting}</span>
    <button type="button" aria-busy={busy} disabled={busy || review.threadPending} onClick={() => void start()}>Start afresh</button>
    {error && <span data-message="error">{error}</span>}
  </div>;
}

// Open only the form still offered after loading the request. Never activate a confirmation.
export function focusCardAction(heading: HTMLElement, action: CardAction) {
  const review = heading.closest('.thread-result');
  if (!review) return;

  if (action === 'stop') review.querySelector<HTMLButtonElement>('[data-open-stop]')?.click();
  if (action === 'due') {
    const dates = review.querySelector<HTMLButtonElement>('[data-ticket-dates]');
    if (dates?.hidden) review.querySelector<HTMLButtonElement>('[aria-label="Add ticket fields"]')?.click();
    if (dates?.getAttribute('aria-expanded') !== 'true') dates?.click();
  }
  const target = { answer: '#thread-comment', due: '#thread-due-input', followup: '#thread-comment', stop: '.stop-confirm' };
  requestAnimationFrame(() => review.querySelector<HTMLElement>(target[action])?.focus());
}

export function RequestReview(props: ReviewProps) {
  const folderLabel = useFolderLabel();
  const delivery = props.threadJobs.at(-1)?.delivery;
  if (delivery) props = { ...props, thread: { ...props.thread, delivery } };
  useAnnounceChange(!props.thread.completed_at && delivery && deliveryWords(delivery));
  const { thread, threadJobs, threadReadOnly, session, threadGoal, threadHeading, assign, applyDates } = props;
  // The checks and Approve below ask whether every document can be read here.
  useShownWhole();
  useTicketPresence(thread.id, session.csrf || '');
  const threadRepository = threadReadOnly
    ? (thread.project ?? '')
    : ([...threadJobs].reverse().find((job) => job.specification)?.specification?.repository ?? thread.project ?? '');
  // The submitter, the owner or an operator may change the open request's owner and due date.
  const threadMetaEditable = !threadReadOnly || session.role === 'operator' || thread.owner_mine === true;
  // They pick the assignee of an open request in one place, beside its status; everyone else reads the owner below.
  const status = requestStatus(thread);
  const canAssign = threadMetaEditable && status.key !== 'done';
  const latest = threadJobs.at(-1);
  const blocked = threadJobs.find(job => job.fresh);
  const continued = latest?.computer && !threadReadOnly && latest.status === 'running' ? [...threadJobs].reverse().find(job => job.pull_request) : undefined;
  const agent = thread.step_turn && thread.step_turn !== 'agent' ? undefined : threadReadOnly ? thread.run_agent : latest?.agent || threadAgentLabel(session.agents, thread, latest?.agent_name || thread.agent || latest?.requested_agent);
  const assignee = assignedAgentLabel(assign.agents, thread) || agent;
  const working = status.key === 'working' && latest?.status === 'running' && !latest.stopping && !latest.interrupted;
  const showingAgent = agent && agent === assignee;
  const ran = !threadReadOnly && latest && (latest.status === 'succeeded' || isUnfinishedJob(latest)) ? latest : undefined;
  // Once the next run exists, the question has its answer, even if the ticket's own status arrives later.
  const answering = !threadReadOnly && thread.mine !== false && !thread.github_check_state && answerPending(thread) && latest?.status !== 'queued' && latest?.status !== 'running';
  const started = personWorking(thread);
  const todo = thread.step_turn === 'person' || started || status.key === 'todo' || (status.key === 'done' && thread.status === 'todo');
  const [extra, setExtra] = useState(false);
  // The latest run when this person approved. A newer run is not approved by a late answer.
  const [approved, setApproved] = useState<string>();
  const newest = useRef(latest?.id);
  useLayoutEffect(() => { newest.current = latest?.id; });
  const ticket = useRef<HTMLDivElement>(null);
  // The ticket is keyed by ID. Only a person's action can advance this version,
  // not a quiet read while a picker, a confirmation or a draft is open.
  const visibleIssue = useRef(thread.github_issue);
  useLayoutEffect(() => { visibleIssue.current = thread.github_issue; });
  const seen = useRef(thread.github_issue?.version);
  const [issueNotice, setIssueNotice] = useState('');
  function reviewIssue() {
    const issue = visibleIssue.current;
    if (!issue) return true;
    if (issue.version && issue.version === seen.current && issue.state === 'open') {
      setIssueNotice('');
      return true;
    }
    const report = ticket.current?.querySelector<HTMLElement>('.issue-report');
    if (report) {
      seen.current = issue.version;
      // A phone picker must release its focus trap first.
      requestAnimationFrame(() => {
        report.focus({ preventScroll: true });
        report.scrollIntoView({ block: 'start' });
      });
    }
    setIssueNotice(issue.state !== 'open' || !issue.version ? 'Check the issue on GitHub.' : 'Issue changed. Read the new report.');
    return false;
  }
  const outcome = useRef<HTMLSpanElement>(null);
  const openColumn = useOpenColumn();
  async function approveThread(wanted: () => boolean, job: Job, latestID: string) {
    const run = latest?.id;
    if (!reviewIssue()) return { ok: false, code: 'issue_changed', message: 'Check the issue before approving.' };
    const answer = await props.approveThread(wanted, job, latestID);
    if (answer.ok && newest.current === run) setApproved(run);
    return answer;
  }
  const finished = !!latest && approved === latest.id && status.key === 'done';
  const open = status.key !== 'done';
  const notesJob = threadReadOnly || answering ? undefined : newestNotes(threadJobs);
  const notesRun = latest?.id ?? '';
  const decision = useNotebookReview({ name: notesJob?.specification?.repository ?? '', jobID: notesJob?.id ?? '', csrf: session.csrf || '',
    onUpdate: () => props.ticketChanged(thread.id),
    ticket: { run: notesRun, about: JSON.stringify([thread.updated_at, thread.completed_at, notesRun]), done: !open } });
  // An earlier result stands in the discussion only when it is known to wait, or was decided just now.
  const notesShown = notesJob === latest || !!decision.refusal || open && !!decision.review && (!!decision.outcome || !decision.review.kept);
  // Until it is read it may still wait, so the row is its own and Approve does not come before it.
  const notesUnread = !decision.review && decision.loadError !== 'missing';
  // A change to code that still waits takes the row once the notes are kept.
  const notesWait = (notesShown || notesUnread) && open && decision.waiting && !(decision.kept && !decision.busy && approvalJob(thread, threadJobs));
  const notes: NotesResult | undefined = notesJob && { job: notesJob, decision, shown: notesShown, waits: notesWait };
  // Safari does not focus a button that is pressed, so an approval moves the focus by itself, except from a field in use.
  useEffect(() => {
    if (finished && !document.activeElement?.matches('input, textarea')) outcome.current?.focus();
  }, [finished]);
  // The decision row can leave while its button is in use, as after someone else merged.
  const deciding = !!ticket.current?.querySelector('.ticket-choice')?.contains(document.activeElement);
  useLayoutEffect(() => {
    if (deciding && focusLost() && !ticket.current?.querySelector('.ticket-choice')) outcome.current?.focus();
  });
  const movedDuringRun = latest?.delivery?.reason === 'review_moved' && latest.delivery.state === 'refused';
  const progress = working ? latest?.steps?.at(-1) : undefined;
  const pullReview = [...threadJobs].reverse().find(row => row.pull_request?.review)?.pull_request?.review;
  const updateLine = movedDuringRun ? 'Project changed again' : !working && pullReview?.comparison_unavailable ? `Factory cannot compare this with ${pullReview.base || 'the project'} right now.`
    : progress?.code === 'checking' ? 'Checking' : progress?.code === 'updating' ? 'Updating' : '';
  useAnnounceChange(updateLine);
  const pullURL = [...threadJobs].reverse().find(row => row.pull_request)?.pull_request?.url;
  const ticketAssets = useTicketAssets(thread, threadRepository, canAssign, assign.csrf, props.detailChanged, updateLine && pullURL ? { url: pullURL, text: updateLine } : undefined);
  const criteria = useCriteria(thread.id, thread.criteria ?? [], !thread.github_number && threadMetaEditable && !!threadRepository, assign.csrf, props.detailChanged, thread.steps);
  const shown = { id: latest?.id, pull: ticketAssets.lines.some(line => line.icon === 'pullRequest' && line.href === latest?.pull_request?.url),
    download: ticketAssets.lines.some(line => line.icon === 'download' && line.row.job_id === latest?.id) };
  const review = { ...props, threadRepository, answering, approveThread, notes,
    issueNotice, assign: { ...assign, reviewIssue },
    sendComment: (comment) => (!comment.starting || reviewIssue()) && props.sendComment(comment),
    sendInstruction: async (...args) => reviewIssue() && props.sendInstruction(...args),
    sendFollowup: async (...args) => reviewIssue() && props.sendFollowup(...args),
  } satisfies OwnerProps;
  const tasks = useTicketTasks(review);
  const taskTicket = tasks.hasList && !tasks.pair;
  const taskTurn = taskTicket && !thread.completed_at && (tasks.open > 0 || !(pullURL || latest?.folder_result || notes?.waits));
  const waitingForStart = taskTurn && status.key === 'todo' && tasks.tasks.some(t => t.agent && t.state === 'ready');
  const shownStatus = taskTurn && (tasks.mineNow || !tasks.open && !threadReadOnly) ? statusEntry('needs_you')
    : waitingForStart ? { ...status, word: 'Waiting to start' } : status;
  const [editing, setEditing] = useState<'dates' | 'goal'>();
  const project = threadRepository && folderLabel(threadRepository);
  const fields = useTicketFields()(thread);
  const dated = !!(thread.start_date || thread.due_date);
  const missing = (threadMetaEditable && (!dated || (movable(thread) && (!fields.priority || !fields.labels?.length)))) || (!threadReadOnly && !threadGoal);
  const projectName = project && <><ProjectPictureMark mark={project.project ?? { id: threadRepository, notebook: isNotebookRepository(threadRepository) }}/><span>{project.text}</span></>;
  const dates = <span className="thread-meta-line meta-due"><span className="visually-hidden">{thread.start_date ? 'Dates: ' : 'Due date: '}</span><DateSummary start={thread.start_date} due={thread.due_date} done={status.key === 'done'} /></span>;
  const turn = todo || answering || threadReadOnly && status.key === 'needs_you' ? personTurn(thread) : undefined;
  const ownerTurn = canAssign && turn?.owner && !thread.assigned_agent && !agent ? turn : undefined;
  const assignment = canAssign ? (
    <span className="assignee-field" data-unassigned={!thread.owner && !assignee || undefined} data-turn={ownerTurn?.tone} data-mine={ownerTurn?.mine || undefined} data-live={working && showingAgent ? 'true' : undefined}>
      <ThreadAssigneePicker id="thread-assignee" thread={thread} assign={review.assign} runAgent={agent}
        allowCheck={status.key === 'todo' && !latest && !thread.steps?.length && !!thread.criteria?.length}
        turnNote={ownerTurn && (ownerTurn.mine ? 'waiting for you' : 'waiting for them')}/>
    </span>
  ) : assignee && <AgentChip link id={threadReadOnly ? undefined : thread.assigned_agent || latest?.agent_name || thread.agent} name={assignee}/>;
  const details = (
    <details className="request-details technical-details">
      <summary>Details</summary>
      {!canAssign && <p>Owner: {thread.owner ? <a href={userHref('person', thread.owner)}>{ownerLabel(thread)}</a> : ownerLabel(thread)}</p>}
      {/* The owner reviews the work, even when the run has no saved agent assignment. */}
      {canAssign && assignee && <span className="assignee-field is-quiet">
        <span className="assignee-field-label" aria-hidden="true">Reviewer</span>
        <ThreadReviewerPicker id="thread-reviewer" thread={thread} assign={assign}/>
      </span>}
      {threadRepository && (
        <p>
          {isNotebookRepository(threadRepository) || (!threadReadOnly && latest && isNotebookJob(latest))
            ? 'Notes: '
            : 'Project: '}{folderLabel(threadRepository).text}
        </p>
      )}
      <RunPlace run={ran?.run}/>
      {threadReadOnly && threadJobs.map(job => <RunCommit key={job.id} job={job}/>)}
      {!threadReadOnly && !todo && <EarlierAttempts {...review} />}
      {threadJobs.map((job) => job.folder_result && !isNotebookJob(job) && (
        <p className="job-meta" key={job.id}>Branch <code>{job.folder_result.branch}</code></p>
      ))}
      {!threadReadOnly && !todo && <>
        <p className="job-meta">
          Ticket <code>{thread.id}</code>
        </p>
        <Instructions jobs={threadJobs}/>
        {threadJobs.map((job, index) => (
          <div key={job.id}>
            <strong>{index === 0 ? 'First run' : 'Follow-up run ' + index}</strong>
            <RunCommit job={job}/>
            {job.run && <p className="job-meta">{runDescription(job.run)}</p>}
            <p className="job-meta">
              Started {date(job.created_at)} · Updated {date(job.updated_at)}
            </p>
            <p className="job-meta">
              <span className="job-id">ID {job.id}</span>
            </p>
          </div>
        ))}
      </>}
    </details>
  );
  const heading = (
    <h2 ref={threadHeading} tabIndex={-1} data-current-thread={thread.id}>
      {threadLabel(thread)}
    </h2>
  );
  const updated = <UpdatedLine time={thread.updated_at} by={thread.updated_by}/>;
  // One set of elements for both layouts: beside the discussion where there is room, and in line with it where there is not.
  const side = (
    <div className="ticket-side">
      <div className="ticket-about">
        <div className="ticket-facts">
          <div className="request-context">
            <span ref={outcome} tabIndex={-1} className="ticket-state" data-approved={finished || undefined}><StateMark state={shownStatus.key} still={started}/><StatusChip status={shownStatus} className="status"/></span>
            {!taskTicket && (canAssign || !thread.steps?.length) && assignment}
            {!taskTicket && turn && !ownerTurn && <TurnFace turn={turn}/>}
          </div>
          <TicketStepLine thread={thread} assign={assign} refresh={props.ticketChanged} pullURL={[...threadJobs].reverse().find(job => job.pull_request)?.pull_request?.url}/>
          <div className="ticket-properties">
            {dated && <Icon name="calendar"/>}
            {threadMetaEditable ? <button type="button" data-ticket-dates hidden={!dated && !extra} className="ticket-chip" aria-expanded={editing === 'dates'}
              onClick={() => setEditing(editing === 'dates' ? undefined : 'dates')}>{dated ? dates : 'Dates'}</button> : dated && dates}
            <TicketMarks thread={thread} assign={assign} canEdit={threadMetaEditable} expanded={extra}/>
            {threadGoal && <Icon name="goal"/>}
            {!threadReadOnly && (threadGoal || extra) && <button type="button" className="ticket-chip" aria-expanded={editing === 'goal'}
              onClick={() => setEditing(editing === 'goal' ? undefined : 'goal')}>{threadGoal ? <><span className="visually-hidden">Change goal: </span>{threadGoal.name}</> : 'Goal'}</button>}
            {threadGoal && (threadReadOnly || editing === 'goal') && <a className="goal-link" href={'#goal/' + encodeURIComponent(threadGoal.id)}>Open {threadGoal.name}</a>}
          </div>
          <FoldedCriteria thread={thread}/>
          {(missing || canAssign) && <IconButton className="folded-add" icon="plus" label="Add ticket fields" onClick={() => {
            openColumn();
            setExtra(true);
            outcome.current?.focus();
          }}/>}
          <div className="ticket-tools">
            {ticketAssets.trigger}
            {criteria.trigger}
            {(missing || extra) && <IconButton icon={extra ? 'close' : 'plus'} label={extra ? 'Hide empty fields' : 'Add ticket fields'} aria-expanded={extra} onClick={() => { setExtra(!extra); setEditing(undefined); }}/>}
          </div>
        </div>
        {continued && <div className="fresh-start"><span>On {latest?.computer}</span><ChangesLink job={continued}/></div>}
        {blocked?.fresh && <FreshStart key={blocked.id} choice={blocked.fresh} waiting={blocked.waiting} review={props} onStarted={() => outcome.current?.focus()}/>}
        {editing === 'dates' && <ThreadDatesControl threadID={thread.id} start={thread.start_date} due={thread.due_date} canChange={threadMetaEditable} csrf={session.csrf || ''} changed={(fields) => applyDates(thread.id, fields)}/>}
        {editing === 'goal' && !threadReadOnly && <ThreadGoalControl threadID={thread.id} repository={threadRepository} goal={threadGoal} csrf={session.csrf || ''} changed={props.setThreadGoal}/>}
      </div>
      <TicketTaskList model={tasks} review={review}/>
      {criteria.section}
      {thread.github_issue && <section className="issue-related"><h3>Related</h3>
        <a href={thread.github_issue.url} target="_blank" rel="noopener noreferrer">GitHub #{thread.github_issue.number}</a>
        <span className="muted">{thread.github_issue.state === 'open' ? 'Open' : thread.github_issue.state === 'closed' ? 'Closed' : 'Unavailable'}</span>
        <div>{thread.github_issue.title}</div>
        {!!thread.github_issue.labels?.length && <small className="muted">{thread.github_issue.labels.join(' · ')}</small>}
      </section>}
      {ticketAssets.section}
    </div>
  );
  const asked = tasks.tasks.find(t => taskState(t) === 'needs_answer');
  const frame = { taskTurn, asking: asked?.agent && `${agentLabel(assign.agents, asked.agent)} · ${asked.text}`, heading: <>{heading}{updated}</>, side, details };
  return (
    <div className="thread-result" ref={ticket}>
      <TicketHeader>
        {project && (project.project ? <a className="ticket-project" href={projectHref(project.project.id)}>{projectName}</a> : <div className="ticket-project">{projectName}</div>)}
        {criteria.jump}
        <AssetTag type="Ticket" id={thread.asset_id}/>
      </TicketHeader>
      {!taskTicket && started && canAssign && <MoreMenu captureOnOpen disabled={props.threadPending || assign.pending?.has(thread.id)}>
        <button type="button" onClick={() => void assign.work?.(thread, false)}>Move to Todo</button>
      </MoreMenu>}
      <ShownResults value={shown}>
        {threadReadOnly ? <TeammateReview review={review} frame={frame}/>
          : <Decision review={review} frame={frame} job={latest} agent={agent} todo={(taskTurn || todo) && <TodoTicket key="todo" review={review}
            controls={taskTurn ? <TaskControls model={tasks} review={review}/> : tasks.loading ? false : undefined}/>}/>}
      </ShownResults>
    </div>
  );
}

// Frame is what stands around the discussion on every ticket.
export type Frame = { taskTurn: boolean; asking?: string; heading: ReactNode; side: ReactNode; details: ReactNode };
// NotesResult is the newest change to notes: whether it stands in the discussion, and whether it waits for a decision.
export type NotesResult = { job: Job; decision: NotebookDecision; shown: boolean; waits: boolean };
export type OwnerProps = ReviewProps & { threadRepository: string; answering: boolean; notes?: NotesResult };

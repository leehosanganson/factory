import { TicketHeader, useOpenColumn } from './request-peek';
import { ticketWrites } from './ticket-writes';
import { checkedCriteria, PairActions } from './ticket-steps';
import { CriteriaCount } from './success-criteria';
import { useContext, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type MouseEvent, type ReactNode } from 'react';
import { Icon } from './icons';
import { useChangeRequest } from './change-request';
import { RunSteps } from './live-step';
import { threadLabel, type Thread } from './thread-card';
import { answerPending, personWorking, requestStatus } from './status';
import { ProjectChecksPanel, noProjectChecksLimitation, noWebPagesLimitation } from './project-checks';
import { SaveAsTemplate } from './request-templates';
import { Markdown } from './markdown';
import { notebookRow } from './notebook-review';
import { isNotebookRepository } from './notebook-api';
import { GivenNotes } from './given-notes';
import { Discussion } from './discussion';
import { StopRequest } from './stop-request';
import { FolderResultLine, otherBranchWords } from './folder-result';
import { checkState, isNotebookJob, isUnfinishedJob, documentsResult, skippedUnchanged, useRunChecks } from './run-checks';
import { approvalDoubts, approvalEffect, ApproveQuestion } from './approve-question';
import { useLineNotes } from './line-notes';
import { confirmLayer, MenuButton } from './layer';
import { DeliveryAction, DeliveryLine, offline, providerName } from './work-copy';
import { announce, useAnnounce } from './announcer';
import type { Job, ReviewProps, Frame, OwnerProps } from './request-review';
import { pullRequestOffer, HtmlPreview, FileTotal, ShownResults, changedHead, ChangesLink, ResultLinks, leadPage, ChangedFiles } from './changed-files';
import { StepLine, approvalJob, EarlierChangeNote, OpenCriteria, mergeReason, outcomeSentence, RunLine, TeammateJob, noteScope, CompleteButton, NotesReview, Attempt } from './ticket-result';

// AskForCheck sends the fixed follow-up that asks the agent to test its own work.
function AskForCheck({ review, secondary }: { review: OwnerProps; secondary?: boolean }) {
  return (
    <button
      className={secondary ? 'ask-check secondary' : undefined}
      type="button"
      disabled={review.threadPending}
      onClick={() => void review.sendFollowup({ repository: review.threadRepository, task: checkRequestTask })}
    >
      Check this work
    </button>
  );
}
// stoppedNextStep gives a failed, stopped or interrupted request one thing the owner can do now. It is empty when the Start again button already says it.
function stoppedNextStep(canContinue: boolean, canStartAgain: boolean, canClose: boolean, failure?: string) {
  if (!canContinue) return 'This ticket is closed, so start a new ticket to try again.';
  if (failure === 'no_changes') return `Add details in a comment and send it back${canClose ? ', or close the ticket' : ''}.`;
  if (failure === 'unknown') return 'The admin can find more in the log of Factory’s helper on the server.';
  if (failure === 'publish') return 'Check whether the changes were published before you try again.';
  if (failure === 'service' || failure === 'sandbox' || failure === 'start') return 'The admin should check the AI service settings before you try again.';
  if (failure === 'workspace') return 'The admin should check this project in Settings before you try again.';
  return canStartAgain ? undefined : 'Send back with new instructions.';
}
// Reuse the original task for a stopped run or an out-of-date check.
function StartAgain({ busy, secondary, start, check }: { busy: boolean; secondary?: boolean; start: () => Promise<boolean>; check?: boolean }) {
  const [error, setError] = useState('');
  async function click() {
    setError('');
    if (!(await start())) setError('Factory could not send the ticket again. Try again, or use Send back.');
  }
  useAnnounce(error, 'assertive');
  return (
    <div className="start-again">
      <button type="button" className={secondary ? 'secondary' : undefined} disabled={busy} onClick={() => void click()}>
        {check ? 'Check again' : 'Start again'}
      </button>
      {error && (
        <p className="error" data-message="error">
          {error}
        </p>
      )}
    </div>
  );
}
// The fixed follow-up sent by "Check this work". Plain words, so the owner can read what was sent.
export const checkRequestTask =
  'Add a test that proves this change works, or run the test that already covers it. Report what the test showed in your reply.';
// Retrying the same decision cannot resolve these refusals.
const approveGone = ['changes_requested', 'pr_closed', 'not_available'];

// approveEffect says what Approve does. The marks beside the button show it; this is its tooltip and description.
function approveEffect(job: Job | undefined, noun: string) {
  const base = job?.pull_request?.review?.base;
  if (job?.pull_request?.can_merge) return `Merges ${noun} ${job.pull_request.number}${base ? ` into ${base}` : ''}`;
  if (job?.folder_result?.can_approve) return `Applies the change to “${job.folder_result.project}”`;
  return job && acceptanceNote(job);
}

function acceptanceNote(job: Job) {
  if (job.download) return 'Approve marks this as done. Your files stay as they are.';
  if (job.changes?.length) return 'Approve marks this as done without changing your files.';
  return job.specification ? 'Approve marks this answer as done.' : 'Approve marks this result as done.';
}

// useApprove is the only way to Approve, so the question it asks first cannot be skipped. notes counts the unsent notes on lines.
function useApprove({ thread, approveThread }: ReviewProps, job?: Job, latestID = '', notes = 0, ask?: ReactNode) {
  const cr = useChangeRequest();
  const folder = job?.folder_result;
  const pull = job?.pull_request;
  // A refresh can change what Approve does without changing either run ID.
  const result = JSON.stringify([thread.id, thread.github_issue?.version, thread.owner, thread.owner_mine, job?.id, latestID, pull?.number, pull?.commit, pull?.head, pull?.review?.base, pull?.review?.by, pull?.can_merge, folder?.project, folder?.branch, folder?.other_branch?.open, folder?.can_approve]);
  const [busy, setBusy] = useState(false);
  const [refusal, setRefusal] = useState<{ code: string; message: string; keep?: string } | null>(null);
  const run = JSON.stringify([thread.id, job?.id, latestID, pull?.number]);
  const sending = useRef<(() => boolean) | null>(null);
  useLayoutEffect(() => {
    setBusy(false);
    // "This change now goes into release" stays through the one refresh that brings the new destination.
    setRefusal(old => old?.keep === run ? { ...old, keep: undefined } : null);
    return () => { sending.current = null; };
  }, [result, run]);
  const doubts = approvalDoubts(job, notes);
  // The question is about one result. When that changes, or nothing is left to ask, it closes.
  const [askedFor, setAskedFor] = useState('');
  const asking = askedFor === result && doubts.length > 0 && !folder?.applying;
  if (askedFor && !asking) setAskedFor('');
  const approveButton = useRef<HTMLButtonElement>(null);
  const refocus = useRef(false);
  useEffect(() => {
    if (!refocus.current) return;
    refocus.current = false;
    approveButton.current?.focus();
  });
  function closeQuestion() {
    refocus.current = true;
    setAskedFor('');
  }
  function press() {
    if (sending.current || folder?.applying) return;
    if (doubts.length) setAskedFor(result);
    else void send();
  }
  async function send() {
    if (!job || sending.current || folder?.applying) return;
    const wanted = (): boolean => sending.current === wanted;
    sending.current = wanted;
    setBusy(true);
    setRefusal(null);
    try {
      const outcome = await approveThread(wanted, job, latestID);
      if (wanted() && !outcome.ok) { setRefusal({ ...outcome, keep: outcome.code === 'base_changed' ? run : undefined }); announce(outcome.message, 'assertive'); }
    } finally {
      if (wanted()) { sending.current = null; setBusy(false); }
    }
  }
  const shown = !refusal || !(approveGone.includes(refusal.code) || pull && refusal.code === 'branch_changed');
  const question = shown && asking && (
    <ApproveQuestion doubts={doubts} effect={approvalEffect(job, cr.label)} ask={ask} cancel={closeQuestion} approve={() => { closeQuestion(); void send(); }} />
  );
  const button = shown && !asking && (
    <button key={result} ref={approveButton} type="button" className="approve-button" aria-label={job && job.id !== latestID && !thread.steps?.length && !busy && !folder?.applying ? 'Approve earlier result' : undefined} aria-busy={busy || folder?.applying || undefined} title={approveEffect(job, cr.noun)} aria-disabled={busy || folder?.applying || undefined} onClick={press}>
      {folder?.applying || (busy && folder) ? 'Applying…' : busy ? (job?.can_accept || job && documentsResult(job) ? 'Approving…' : 'Merging…') : 'Approve'}
    </button>
  );
  const otherBranch = folder?.other_branch && !folder.applying ? otherBranchWords(folder.other_branch) : undefined;
  const message = refusal?.message || folder?.approval_error || (!asking && otherBranch);
  useAnnounce(folder?.approval_error || otherBranch, 'assertive');
  const error = message && <p className="approve-error" data-message="error">{message}</p>;
  return { button, error, question, shown };
}

export function FoldedCriteria({ thread }: { thread: Thread }) {
  const rows = thread.criteria ?? [];
  const openColumn = useOpenColumn();
  return rows.length ? <button type="button" className="quiet folded-criteria" onClick={event => {
    const layout = event.currentTarget.closest('.ticket-layout')!;
    openColumn();
    const list = layout.querySelector<HTMLElement>('.success-criteria');
    list?.focus({ preventScroll: true });
    list?.scrollIntoView({ block: 'nearest' });
  }}><CriteriaCount rows={checkedCriteria(rows, thread.steps)}/></button> : null;
}

// The row changes under the pointer, so the second press of a double click would land on something else.
const secondPress = (event: MouseEvent) => {
  if (event.detail < 2 || (event.target as Element).closest('.check-mark')) return;
  event.preventDefault();
  event.stopPropagation();
};
export const focusLost = () => !document.activeElement || document.activeElement === document.body;

type RowParts = { thread: Thread; job?: Job; earlier?: () => void; approval: Partial<Pick<ReturnType<typeof useApprove>, 'error' | 'question'>> & { button?: ReactNode }; checks: Partial<ReturnType<typeof useRunChecks>>; changes?: ReactNode; children?: ReactNode };
// DecisionRow stands at the end of the ticket and stays at the bottom of the reading column while the discussion scrolls.
// It is there only while there is something to decide. Whatever a press in it brings up opens in it too, so it is always in sight.
function DecisionRow({ thread, job, earlier, approval, checks, changes, children }: RowParts) {
  const row = useRef<HTMLElement>(null);
  const moved = changedHead(job);
  const destination = approval.button && (job?.pull_request?.can_merge ? job.pull_request.review?.base : job?.folder_result?.can_approve && job.folder_result.project);
  // Zoom, expanded checks and the confirmation all change the space focus and messages must clear.
  useLayoutEffect(() => {
    const bar = row.current!;
    const root = bar.closest<HTMLElement>('.workbench')!;
    const observer = new ResizeObserver(() => root.style.setProperty('--decision-height', bar.offsetHeight + 'px'));
    observer.observe(bar);
    // Some browsers take a control half behind the row for visible and leave it there when Tab reaches it, so the ticket moves
    // it clear itself. A press or a closing dialog also moves the focus, but must not move the page.
    const sheet = bar.closest<HTMLElement>('.request-peek, .ticket-page')!;
    const clear = () => {
      const node = document.activeElement!;
      if (!bar.previousElementSibling?.contains(node) || getComputedStyle(bar).position !== 'sticky') return;
      const box = node.getBoundingClientRect();
      const edge = bar.getBoundingClientRect();
      const covered = box.bottom + 8 - edge.top;
      // The column beside the row is not covered, and a control taller than the room keeps its first line in sight.
      const room = box.top - Math.max(0, sheet.getBoundingClientRect().top) - 72;
      if (covered > 0 && room > 0 && box.right > edge.left && box.left < edge.right)
        (sheet.matches('.request-peek') ? sheet : document.documentElement).scrollBy({ top: Math.min(covered, room), behavior: 'instant' });
    };
    // Tab moves the focus right after this event. A dialog that keeps Tab inside may have moved it already, so look again.
    let tabbing = false;
    const tab = (event: KeyboardEvent) => {
      if (event.key !== 'Tab') return;
      tabbing = true;
      window.setTimeout(() => { tabbing = false; clear(); });
    };
    const arrived = () => { if (tabbing) clear(); };
    window.addEventListener('keydown', tab, true);
    sheet.addEventListener('focusin', arrived);
    return () => {
      observer.disconnect();
      window.removeEventListener('keydown', tab, true);
      sheet.removeEventListener('focusin', arrived);
      root.style.removeProperty('--decision-height');
    };
  }, []);
  // A final refusal takes Approve away while it is in use.
  const used = !!row.current?.contains(document.activeElement);
  useEffect(() => {
    if (used && focusLost()) (row.current?.querySelector<HTMLElement>('.pr-link') ?? row.current)?.focus();
  });
  return (
    <section ref={row} className="ticket-choice" aria-label="Decision" tabIndex={-1} onMouseDownCapture={secondPress} onClickCapture={secondPress}>
      {approval.error}
      {approval.question}
      {checks.opened}
      <div className="decision-actions">
        {checks.mark}
        {moved && <span className="changed-head"><span>{moved.request} </span>now at {moved.commit}</span>}
        {earlier && <a className="result-place" href="#earlier-result" onClick={event => { event.preventDefault(); earlier(); }}>Earlier result</a>}
        <span className="decision-review">
          {changes}
          {job && <ChangesLink job={job} lands={!!approval.button}/>}
          {destination && <span className="decision-destination" title={`Into ${destination}`}>Into {destination}</span>}
        </span>
        <FoldedCriteria thread={thread}/>
        {(children || approval.button) && <div className="choice-buttons">
          {!approval.question && <OpenCriteria thread={thread}/>}
          {children}
          {approval.button}
        </div>}
      </div>
    </section>
  );
}

// TeammateReview is someone else's ticket. Its owner can approve it, and otherwise reads it as anyone else does.
export function TeammateReview({ review, frame }: { review: OwnerProps; frame: Frame }) {
  const { thread, threadJobs, session } = review;
  const waiting = thread.owner_mine ? approvalJob(thread, threadJobs) : undefined;
  const job = waiting ?? (thread.owner_mine && !thread.completed_at ? threadJobs.find(changedHead) : undefined);
  const latestID = thread.review?.latest_id ?? threadJobs.at(-1)?.id;
  const approval = useApprove(review, job, latestID);
  const checks = useRunChecks(job, { asking: !!approval.question });
  const decision = job && (
    <section className="decision-block" aria-label="Outcome and next action">
      {waiting && approval.shown && job.id !== latestID && <EarlierChangeNote job={job} />}
      <div className="decision-actions">
        <ResultLinks job={{ ...job, download: false }} secondary teammate lands />
        {job.folder_result && <FolderResultLine jobID={job.id} result={job.folder_result} operator={false} csrf="" refresh={() => undefined} />}
        {session.role === 'operator' && needsCheckSetup(job) && <MoreMenu><CheckSetupLink /></MoreMenu>}
      </div>
      {checks.below}
    </section>
  );
  if (frame.taskTurn) return <Discussion {...review} {...frame} answering={false}/>;
  return <Discussion {...review} {...frame} answering={false} actionable={job}
    run={row => <TeammateJob job={row} review={review} decision={row === job && decision}/>}
    decision={job && (({ earlier }) => <DecisionRow thread={thread} job={job} earlier={earlier} approval={waiting ? approval : {}} checks={checks}/>)} />;
}

// Personal work uses the same controls before and after an agent handoff.
export function TodoTicket({ review, controls }: { review: ReviewProps; controls?: ReactNode }) {
  const { thread, threadPending, completeThread, assign } = review;
  const started = personWorking(thread);
  const start = (!thread.github_issue || (thread.github_issue.state === 'open' && thread.github_issue.version)) && !started && assign.work && (!thread.owner || thread.owner_mine);
  const busy = threadPending || assign.pending?.has(thread.id);
  // The sheet's title is often the text's own first line, so the text below it starts after that line.
  const [first, ...rest] = (thread.task ?? '').trim().split('\n');
  const text = first.trim() === threadLabel(thread).trim() ? rest.join('\n').trim() : thread.task;
  return (
    <article className="thread-job current-attempt todo-ticket">
      <section className="decision-block" aria-label="Ticket">
        {thread.github_issue ? null : text ? <div className="ticket-task"><Markdown source={text} shift={3} breaks /></div> : !controls && !thread.task && <p className="muted">No description.</p>}
        {controls ?? ((started || requestStatus(thread).key === 'todo') && <div className="decision-actions">
          <OpenCriteria thread={thread}/>
          <button type="button" className={started ? undefined : 'secondary'} disabled={busy} onClick={event => { if (event.detail < 2) void completeThread(); }}>Complete</button>
          {start && <button type="button" disabled={busy} onClick={() => { if (assign.reviewIssue?.() !== false) void assign.work?.(thread, true); }}>Start</button>}
        </div>)}
      </section>
    </article>
  );
}

// MoreMenu holds actions outside the primary decision.
export function MoreMenu({ disabled, captureOnOpen, children }: { disabled?: boolean; captureOnOpen?: boolean; children: ReactNode }) {
  return <TicketHeader><MenuButton captureOnOpen={captureOnOpen} label="More actions" className="close-options" menuClassName="page-more-menu close-options-menu" disabled={disabled}>{children}</MenuButton></TicketHeader>;
}
const CheckSetupLink = () => <a href="#settings/checks">Set up checks in Settings</a>;

// Decision is the discussion of a ticket this person may act on, with the decision inside the run it is about. A ticket
// without a run passes through here too, so the page keeps its focus and drafts when the first run starts.
export function Decision({ review, frame, job, agent, todo }: { review: OwnerProps; frame: Frame; job?: Job; agent?: string; todo: ReactNode }) {
  const {
    thread,
    threadJobs,
    threadRepository,
    session,
    threadPending,
    sendFollowup,
    inspectThread,
    cancel,
    readStatus,
    firstRequestID,
    completeThread,
    repeatOnSchedule,
  } = review;
  const cr = useChangeRequest();
  const { key } = requestStatus(thread);
  const open = key !== 'done';
  const operator = session.role === 'operator';
  // The change saved in the projects folder, which may come from an earlier run.
  const saved = threadJobs.find((row) => row.folder_result) ?? job;
  const canClose = operator && open && !saved?.folder_result?.applying;
  const offered = approvalJob(thread, threadJobs);
  const waiting = thread.review?.paired ? undefined : offered;
  const moved = open && !review.answering ? threadJobs.find(changedHead) : undefined;
  const target = waiting ?? moved;
  const closeHelp = job?.pull_request || waiting?.pull_request
    ? 'Closes this ticket in Factory. It does not approve or merge the ' + (session.provider === 'gitlab' ? 'merge request.' : 'pull request.')
    : 'Closes this ticket in Factory.';
  const threadStopping = key === 'stopped' && threadJobs.some((row) => row.stopping);
  const pendingAnswer = review.answering;
  const stoppedHere = job && (isUnfinishedJob(job) || job.interrupted);
  // Without a pull request to review, a run without changes asks for details instead of repeating the same task.
  const delivery = job?.delivery;
  const held = delivery?.state === 'held';
  const deliveryAction = delivery && <DeliveryAction delivery={delivery} csrf={session.csrf || ''} refresh={() => review.ticketChanged(thread.id)}/>;
  const copy = job && (delivery || (stoppedHere && !job.folder_result && !job.pull_request && (job.download || job.download_too_large)));
  const updateTarget = threadJobs.find(row => row.pull_request?.update);
  const lastStep = thread.steps?.at(-1);
  const pair = thread.review?.paired ? lastStep : undefined;
  const retryableRun = lastStep ? !!thread.review?.restart && (lastStep.kind !== 'check' || !!thread.criteria?.length) : !!stoppedHere;
  const restartTask = lastStep ? thread.task || thread.title || 'Resume this ticket.' : job?.specification?.task;
  const recheck = !!lastStep?.report && retryableRun;
  const canStartAgain = !updateTarget && !!job && (delivery && !thread.step_turn ? delivery.state === 'refused' || !!delivery.queued : retryableRun) && (thread.failure !== 'no_changes' || !!waiting?.pull_request) && open && (!pendingAnswer || recheck) && !!threadRepository && !!restartTask;
  const approvable = !!waiting;
  // The newest result is decided first.
  const notesResult = review.notes?.shown ? review.notes : undefined;
  const notesWait = review.notes?.waits;
  const notesRefused = !notesWait && !!notesResult?.decision.refusal;
  // The row belongs to the notes, also to say that they were refused, unless Approve needs it.
  const notesRow = notesWait || (notesRefused && !approvable);
  const restart = !delivery && canStartAgain && <StartAgain key={job.id} check={recheck} busy={threadPending} secondary={approvable || notesWait}
    start={() => sendFollowup({ repository: threadRepository, task: thread.github_issue ? undefined : restartTask })}/>;
  const running = key === 'working' && job?.status === 'running' && !job.interrupted && !job.stopping;
  const step = running && (job.recorded_progress ?? job.progress);
  const firstQueued = thread.id === firstRequestID && key === 'queued' && job?.status === 'queued';
  // The run on the page: the one Approve is about, or else the latest.
  const decided = target ?? (pendingAnswer ? undefined : job);
  const notes = useLineNotes(thread.id);
  const writes = useSyncExternalStore(ticketWrites.subscribe, ticketWrites.snapshot);
  const unsent = writes.reduce((count, row) => row.id === thread.id && 'key' in row && !row.saved ? count + (row.noteCount ?? 0) : count, notes.length);
  const askCheck = !lastStep && !!decided && canAskForCheck(review, decided);
  const approval = useApprove(review, offered ?? saved, thread.review?.latest_id ?? job?.id, unsent, askCheck ? <AskForCheck review={review} /> : undefined);
  const pairApproval = notesRow && review.notes && review.notes.job.id === thread.review?.job_id
    ? notebookRow(review.notes.decision, open && <CompleteButton review={review}/>)
    : offered ? approval : { button: null, question: null, error: approval.error };
  const checks = useRunChecks(decided && !decided.pull_request?.update && !isNotebookJob(decided) ? decided : undefined, { words: review.limitationWords, asking: approvable && !!approval.question });
  const check = askCheck && !approval.question && <AskForCheck review={review} secondary />;
  const preview = leadPage(waiting);
  const earlierChange = target && target.id !== job?.id ? target : undefined;
  const earlierNotes = notesResult && notesResult.job !== job ? notesResult.job : undefined;
  const outcome = !review.answering && outcomeSentence(thread, job);
  // Why a run ended comes before what to do about it. Who approved a result comes after the result.
  const nextStep = stoppedHere && stoppedNextStep(open, canStartAgain, canClose, thread.failure);
  const reasonFirst = !!stoppedHere || key === 'failed' || key === 'needs_you';
  const reason = key === 'review' && job?.pull_request && mergeReason(job.pull_request, cr.noun, agent);
  const said = <>
    {outcome && <p className="outcome-sentence" data-message="note">{outcome}</p>}
    {reason && <p className="muted merge-reason">{reason}</p>}
  </>;
  const finished = job?.status === 'succeeded' && !!job.specification && !pendingAnswer ? job : undefined;
  const [panel, setPanel] = useState<'save' | 'checks'>();
  const row = useRef<HTMLDivElement>(null);
  function closePanel() {
    setPanel(undefined);
    const ticket = row.current?.closest('.request-peek') ?? document.querySelector('.request-top');
    ticket?.querySelector<HTMLElement>('.close-options > button')?.focus();
  }
  const offer = operator && job && !job.awaiting_answer ? pullRequestOffer(job, cr.gitlab, review.projectSource) : undefined;
  // A choice in the menu puts focus back on its button first, so the form opens after that and takes it.
  const show = (name: 'save' | 'checks') => () => { requestAnimationFrame(() => setPanel(name)); };
  const more = [
    delivery && canStartAgain && <button key="restart" type="button" disabled={threadPending} onClick={() => void sendFollowup({ repository: threadRepository, task: thread.github_issue ? undefined : restartTask })}>Start again</button>,
    finished && <button key="save" type="button" onClick={show('save')}>Save for reuse</button>,
    finished && operator && !isNotebookJob(finished) && (
      <button key="repeat" type="button" onClick={() => repeatOnSchedule(finished.specification!.repository, (threadJobs[0].specification ?? finished.specification!).task)}>Repeat on a schedule</button>
    ),
    operator && decided && offersChecksChoice(decided) && <button key="checks" type="button" onClick={show('checks')}>Tell Factory how to check this project</button>,
    operator && decided && needsCheckSetup(decided) && <CheckSetupLink key="setup" />,
    offer && <a key="github" href="#github">{offer}</a>,
    open && delivery?.queued && <button key="complete" type="button" disabled={threadPending} onClick={() => void completeThread()}>Complete</button>,
    canClose && !delivery?.queued && delivery?.state !== 'sending' && (
      <button key="close" type="button" disabled={threadPending} onClick={() => {
        void confirmLayer({ title: 'Close this ticket?', body: closeHelp, action: 'Close ticket' })
          .then((ok) => { if (ok) void completeThread(); });
      }}>Close ticket</button>
    ),
  ].filter(Boolean);
  useAnnounce(firstQueued && 'Sent. Factory will start shortly.');
  // A failed follow-up can leave an earlier change ready to approve. Keep retry and download with the run they act on.
  const shown = useContext(ShownResults);
  const currentActions = <>
    {copy && (held && !job.download_too_large ? <ResultLinks job={job} secondary/> : <FileTotal key={'files-' + job.id} job={job}/>)}
    {!!job?.download_left_out && <span className="copy-line muted"><Icon name="lock"/>{job.download_left_out === 1 ? '1 file' : `${job.download_left_out} files`} not in download</span>}
    {job?.download_too_large && <span className="muted">Too large to copy</span>}
    {job && job.status !== 'succeeded' && <FolderAction key={'ended-' + job.id} job={job} review={review} />}
    {copy && !held && <div className="copy-actions">
      {job.download && !shown.download && !job.download_too_large && <a className={delivery && offline(delivery) ? 'download-link' : 'download-link secondary'} href={`/ui/api/v1/jobs/${encodeURIComponent(job.id)}/download`} download aria-label="Download the changed files (.zip)">Download</a>}
      {delivery && open && operator && delivery.state === 'refused' && delivery.tries > 1 && !offline(delivery) && <a className="secondary" href={delivery.provider === 'github' ? '#github' : '#setup'}>{providerName(delivery)} settings</a>}
      {deliveryAction}
      {restart}
    </div>}
    {!copy && !pair && restart}
    {!delivery && job?.status === 'succeeded' && !isNotebookJob(job) && <ResultLinks job={job} secondary={pendingAnswer || approvable || !open} lands={!!target && !earlierChange} />}
    {!copy && !reasonFirst && said}
  </>;
  // Something waits for this person's decision, so the row is there.
  const update = updateTarget && threadRepository && <button type="button" className="approve-button" disabled={threadPending}
    onClick={() => void sendFollowup({ repository: threadRepository, task: 'Update this pull request.' }, 'Updating', updateTarget.id)}>Update</button>;
  const deciding = !!update || approvable || notesRow || (held && open) || !!moved;
  // Only the newest successful change can still need a merge after a follow-up.
  const result = !target && !pendingAnswer && !threadStopping && !cr.gitlab && (key === 'review' || key === 'failed' || key === 'stopped')
    ? [...threadJobs].reverse().find(row => row.status === 'succeeded' && (row.pull_request || row.changes?.length || row.folder_result)) : undefined;
  const pull = result?.pull_request;
  const missingCommit = pull && !pull.commit && !pull.can_merge && !['merged', 'closed', 'changes_requested'].includes(pull.review?.state ?? '') ? result : undefined;
  const instructions = <p className="check-next">Factory cannot show the recorded commit. Merge on GitHub and ask an operator to close the ticket.</p>;
  const canStop = job?.can_stop && (key === 'working' || key === 'queued' || threadStopping) && (job.status === 'queued' || job.status === 'running') && !job.interrupted;
  if (todo || !job) return <Discussion {...review} {...frame} answering={frame.taskTurn && review.answering} agent={agent} todo={todo}/>;
  const previousCheck = !earlierChange && skippedUnchanged(job) && (thread.check === 'check_failed' || thread.check === 'not_checked')
    ? threadJobs.filter(run => run.status === 'succeeded' && !skippedUnchanged(run)).at(-1) : undefined;
  const current = <>
    <GivenNotes notes={job.notes} total={job.notes_total} key={job.id}/>
    {!earlierChange && preview && <HtmlPreview key={'preview-' + job.id} jobID={job.id} file={preview} />}
    {running && job.steps?.length ? <RunSteps steps={job.steps}/> : step && <StepLine step={step} />}
    {canStop && (
      <StopRequest
        key={'stop-' + job.id}
        job={job}
        notebook={isNotebookRepository(threadRepository) || isNotebookJob(job)}
        busy={threadPending}
        cancel={cancel}
        readStatus={readStatus}
        sendInstruction={(text, key) => review.sendInstruction(text, key, job.id)}
        refresh={() => inspectThread(thread.id)}
      />
    )}
    {delivery && <DeliveryLine delivery={delivery}/>}
    {copy && !delivery && <div className="copy-line"><Icon name="clock" className="state-failed"/><span>{thread.failure_reason || job.failure_reason || (key === 'stopped' ? 'Stopped' : 'Run failed')}</span><span className="muted">Unfinished</span></div>}
    {!copy && reasonFirst && said}
    {!copy && nextStep && <p className="check-next">{nextStep}</p>}
    {job === missingCommit && instructions}
    <Attempt key={job.id} job={job} review={review} index={threadJobs.length - 1} />
    {earlierChange && <div className="decision-actions">{currentActions}</div>}
  </>;
  const decision = (
    <section className="decision-block" aria-label="Outcome and next action">
      {!earlierChange && current}
      {earlierChange && approvable && approval.shown && !notesWait && <EarlierChangeNote job={earlierChange} />}
      {earlierChange && preview && <HtmlPreview key={'preview-' + earlierChange.id} jobID={earlierChange.id} file={preview} />}
      {earlierChange && <ChangedFiles job={earlierChange} notes={noteScope(review, earlierChange)} />}
      <div className="decision-actions" ref={row}>
        {(!deciding || notesRow) && (!copy || delivery) && checks.mark}
        {earlierChange ? <ResultLinks job={earlierChange} secondary lands={!notesWait} /> : currentActions}
        {saved?.status === 'succeeded' && !isNotebookJob(saved) && <FolderAction key={'folder-' + saved.id} job={saved} review={review} />}
        {check}
        {!!more.length && <MoreMenu>{more}</MoreMenu>}
      </div>
      {!approvable && saved?.folder_result?.approval_error && approval.error}
      {panel === 'save' && finished && (
        <SaveAsTemplate
          csrf={session.csrf || ''}
          project={finished.specification!.repository}
          task={finished.specification!.task}
          agent={finished.requested_agent ?? ''}
          agents={session.agents}
          admin={operator}
          onClose={closePanel}
        />
      )}
      {panel === 'checks' && decided?.specification && <ProjectChecksPanel project={decided.specification.repository} csrf={session.csrf || ''} onClose={closePanel} />}
      {(!deciding || notesRow) && checks.opened}
      {checks.below}
      {threadStopping && <p className="muted">You can add more once the agent has stopped.</p>}
    </section>
  );
  return <Discussion {...review} {...frame} agent={agent} noteJobs={offered && offered !== job ? [job, offered] : [job]}
    actionable={(notesWait || !waiting ? notesResult?.job : undefined) ?? target ?? (update ? job : undefined) ?? missingCommit ?? (canStop || (held && open) ? job : undefined)}
    run={item => {
      if (item === earlierChange) return decision;
      if (item === previousCheck) return <RunLine job={{ ...item, pull_request: undefined, download: false }} />;
      if (item === earlierNotes) return <section className="decision-block" aria-label="Earlier result"><NotesReview review={review} notes={notesResult!}/></section>;
      if (item !== job && item === missingCommit) return <section className="decision-block" aria-label="Earlier result">{instructions}<ResultLinks job={item} secondary /></section>;
      if (pair && item === offered) return <><ChangedFiles job={item} notes={noteScope(review, item)} />{item.pull_request && <ResultLinks job={item} secondary />}</>;
      if (item !== job) return null;
      if (lastStep && (running || job.status === 'queued') && !canStop && !step && !job.steps?.length && !job.notes?.length && !threadStopping) return null;
      return earlierChange ? <section className="decision-block" aria-label="Latest run">{current}</section> : decision;
    }}
    decision={pair ? ({ feedback }) => <PairActions feedback={feedback} key={pair.job_id} thread={thread} assign={review.assign} refresh={review.ticketChanged} approval={update ? { ...pairApproval, button: update } : pairApproval} restart={restart} pending={threadPending}/> : deciding ? ({ earlier, showResult, pending, sendBack }) => {
      const back = sendBack && <button type="button" className={held && !approvable && !notesWait ? undefined : 'secondary'} onClick={sendBack}
        aria-label="Send back" aria-describedby={pending ? 'send-back-contents' : undefined}>
        Send back{pending && <small id="send-back-contents"> {pending}</small>}
      </button>;
      if (notesRow) {
        const { decision: notes } = review.notes!;
        const parts = notebookRow(notes, open && <CompleteButton review={review}/>);
        return <DecisionRow thread={thread} approval={parts} checks={{}}
          changes={notes.review && notes.loadError !== 'missing' && <a className="pr-link result-place" href="#changes" onClick={event => { event.preventDefault(); showResult(); }}>Review changes</a>}>
          {!parts.question && back}
        </DecisionRow>;
      }
      return <DecisionRow thread={thread} job={target} earlier={earlier} approval={approvable ? { ...approval, error: <>{notesRefused && notebookRow(notesResult!.decision).error}{approval.error}</> } : {}} checks={checks}>
        {!(approvable && approval.question) && <>
          {held && open && deliveryAction}
          {back}
          {update}
        </>}
      </DecisionRow>;
    } : undefined} />;
}

function FolderAction({ review, job }: { review: OwnerProps; job: Job }) {
  const { session, inspectThread, thread } = review;
  return (
    <>
      {job.folder_result &&
        !isNotebookJob(job) &&
        (!isUnfinishedJob(job) || (session.role === 'operator' && (job.folder_result.applied || job.folder_result.undone))) && (
          <FolderResultLine
            jobID={job.id}
            result={job.folder_result}
            operator={session.role === 'operator'}
            csrf={session.csrf || ''}
            refresh={() => void inspectThread(thread.id)}
          />
        )}
    </>
  );
}
// offersChecksChoice says whether an admin can choose here how Factory checks the project, instead of in Settings.
const offersChecksChoice = (job: Job) =>
  job.status === 'succeeded' && !!job.specification && checkState(job)?.tone === 'unchecked' && !job.verification?.checks?.length &&
  !!job.verification?.limitations?.some((limitation) => limitation === noProjectChecksLimitation || limitation === noWebPagesLimitation);
// needsCheckSetup says that nothing checked this work, and that the choice is made in Settings.
const needsCheckSetup = (job: Job) =>
  job.status === 'succeeded' && checkState(job)?.tone === 'unchecked' && !job.verification?.checks?.length && !offersChecksChoice(job);
// canAskForCheck says whether Check this work is offered: on the latest finished result, unless every check passed.
function canAskForCheck({ thread, threadJobs, threadRepository, session }: OwnerProps, job: Job) {
  const tone = checkState(job)?.tone;
  // Factory does not offer to check a change in the projects folder again.
  const inFolder = !!job.folder_result || (session.folder_projects ?? []).includes(threadRepository);
  return (
    job.id === threadJobs.at(-1)?.id &&
    !inFolder &&
    requestStatus(thread).key === 'review' &&
    !!threadRepository &&
    job.status === 'succeeded' &&
    (tone === 'unchecked' || tone === 'failed') &&
    !answerPending(thread)
  );
}

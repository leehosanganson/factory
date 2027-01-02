import { checkedCriteria } from './ticket-steps';
import { CriteriaCount } from './success-criteria';
import type { ReactNode } from 'react';
import { runPlaces, TrustLine, type RunDetails } from './trust-line';
import type { Thread } from './thread-card';
import { answerPending, jobStatus, requestStatus, StatusChip } from './status';
import { plainInline } from './markdown';
import { NotebookChanges, NotebookReview } from './notebook-review';
import { useFolderLabel } from './folder-names';
import { GivenNotes } from './given-notes';
import { FolderResultLine } from './folder-result';
import { checkState, isNotebookJob, isUnfinishedJob, documentsResult, skippedUnchanged, useRunChecks } from './run-checks';
import { canSendBack, type NoteScope } from './line-notes';
import { DeliveryLine } from './work-copy';
import type { Job, NotesResult, OwnerProps } from './request-review';
import { ReviewLine, changedHead, ResultLinks, leadPage, ChangedFiles } from './changed-files';

// A Job the server marks interrupted is still recorded as running, but a restart cut it off and Factory does not run it again by itself.
const interruptedWords = 'Factory lost track of this while it was running, for example after a restart, so it did not finish.';
export function runDescription(run: NonNullable<RunDetails['run']>) {
  const { usage } = run;
  const counts = (['input', 'cached', 'output'] as const).flatMap((key) => {
    const count = usage?.[key];
    return count == null ? [] : [count.toLocaleString() + ' ' + key];
  });
  return [run.service_label, usage?.model ?? run.model, runPlaces[run.isolation], counts.length ? 'Tokens: ' + counts.join(' · ') : ''].filter(Boolean).join(' · ');
}

const stageWords: Record<string, string> = {
  requirements: 'reading your ticket',
  implement: 'making the change',
  review: 'checking the change',
  document: 'writing up the change',
};
const stages = Object.keys(stageWords);
const stateWords: Record<string, string> = { started: 'started', completed: 'done', failed: 'failed' };
// StepLine shows the last recorded stage when the agent does not report live steps.
export function StepLine({ step }: { step: { stage: string; state: string } }) {
  const at = stages.indexOf(step.stage);
  const word = stageWords[step.stage] ?? step.stage;
  const said = `Last recorded step: ${word}, ${stateWords[step.state] ?? step.state}.`;
  const state = (index: number) => (index < at ? 'completed' : index === at ? step.state : undefined);
  return (
    <p className="step-line">
      {at >= 0 && (
        <span className="step-track" role="img" aria-label={said} title={said}>
          {stages.map((stage, index) => <span key={stage} data-state={state(index)} />)}
        </span>
      )}
      <span>{word[0].toUpperCase() + word.slice(1)}{step.state === 'failed' && ' failed'}</span>
    </p>
  );
}
export const date = (value: string) => new Date(value).toLocaleString();

function canApprove(job?: Job) {
  return job?.status === 'succeeded' && !isNotebookJob(job) &&
    (job.folder_result?.can_approve || job.pull_request?.can_merge || !job.awaiting_answer && job.can_accept);
}

// The server marks the change still waiting after a later run only answered, failed or was stopped.
export function approvalJob(thread: Thread, jobs: Job[]) {
  const { key } = requestStatus(thread);
  if (thread.steps?.length) {
    const job = jobs.find(row => row.id === thread.review?.job_id);
    return job?.can_accept || job?.pull_request?.can_merge || job?.folder_result?.can_approve ? job : undefined;
  }
  const waiting = jobs.find((job) => job.folder_result?.can_approve || job.pull_request?.can_merge);
  const job = waiting ?? jobs.at(-1);
  // Undelivered work names the ticket Needs you, so ask for it by itself.
  const undelivered = key === 'needs_you' && typeof thread.delivery === 'object';
  const ready = key === 'review' || (!!waiting && (key === 'failed' || key === 'stopped' || undelivered));
  return ready && !answerPending(thread) && canApprove(job) && !changedHead(job) ? job : undefined;
}

export function EarlierChangeNote({ job }: { job: Job }) {
  const folderLabel = useFolderLabel();
  const project = job.specification?.repository;
  const line = job.reply?.trim().split('\n', 1)[0];
  const summary = line && !/^(?:```|~~~|\||https?:\/\/)/.test(line) && plainInline(line.replace(/^(?:#{1,6}|[-*])\s+/, ''));
  const review = job.pull_request?.review;
  return (
    <>
      <p className="outcome-sentence approve-note" data-message="note">
        {job.pull_request ? 'Approve merges the pull request from an earlier run.' : 'Approve applies the change from an earlier run.'}
        {review?.state === 'approved' && <> <ReviewLine review={review} /></>}
        {review?.state === 'waiting' && ' Waiting for review.'}
      </p>
      {summary && <p className="result-summary">{summary}</p>}
      {project && <span className="result-project muted">Project: {folderLabel(project).text}</span>}
    </>
  );
}

export function OpenCriteria({ thread }: { thread: Thread }) {
  const rows = checkedCriteria(thread.criteria ?? [], thread.steps);
  return rows.some(row => !row.checked) ? <small className="criteria-open"><CriteriaCount rows={rows}/></small> : null;
}

// The server supplies a fixed failure reason. Never derive one from a reply or diagnostics.
export function mergeReason(pull: NonNullable<Job['pull_request']>, noun: string, agent?: string) {
  switch (pull.merge_blocked) {
    case 'changed': return `More commits after ${agent ? `${agent}’s` : 'the agent’s'} checks.`;
    case 'unknown': return 'Factory couldn’t confirm which commit merged.';
    case 'pending': return `Not all ${noun}s have merged yet.`;
    case 'criteria': return 'Some success criteria are still open.';
    case 'closed': return pull.review?.state !== 'closed' && `Another ${noun} closed without merging.`;
  }
}

export function outcomeSentence(thread: Thread, job: Job | undefined) {
  const { key } = requestStatus(thread);
  // Finishing a request does not hide how its last run ended.
  const ended = key === 'done' && job?.status !== 'succeeded';
  if (job?.interrupted && (key === 'needs_you' || ended)) return interruptedWords;
  if (key === 'needs_you') {
    return answerPending(thread) ? null : 'This ticket needs attention.';
  }
  if (key === 'failed' || (ended && (job?.status === 'failed' || thread.outcome === 'failed'))) {
    const reason = thread.failure_reason?.trim();
    return reason ? reason + (/[.!?]$/.test(reason) ? '' : '.') : 'Factory could not finish this ticket.';
  }
  if (key === 'queued') return job?.fresh || (thread.steps?.at(-1)?.kind === 'check' && thread.waiting) ? undefined : job?.waiting;
  if ((key === 'review' || key === 'done') && job?.status === 'succeeded' && job.pull_request?.review && job.pull_request.review.state !== 'waiting') return <ReviewLine review={job.pull_request.review} documents={documentsResult(job)} />;
  return null;
}

// RunLine is one run's checks and where its result is, on a run that has no decision of its own.
export function RunLine({ job, words, teammate = false }: { job: Job; words?: Record<string, string>; teammate?: boolean }) {
  const checks = useRunChecks(job, { words });
  const folder = !teammate || isNotebookJob(job) || isUnfinishedJob(job) ? undefined : job.folder_result;
  const links = !isNotebookJob(job) && !isUnfinishedJob(job) && (!!job.pull_request || job.download);
  if (!checks.mark && !checks.below && !links && !folder) return null;
  return (
    <div className="run-checks">
      {(checks.mark || links || folder) && <div className="result-links">
        {checks.mark}
        {links && <ResultLinks job={job} secondary teammate={teammate} />}
        {folder && <FolderResultLine jobID={job.id} result={folder} operator={false} csrf="" refresh={() => undefined} />}
      </div>}
      {checks.opened}
      {checks.below}
    </div>
  );
}

// Teammates only see the public message from the discussion.
export function TeammateJob({ job, review, decision }: { job: Job; review: OwnerProps; decision?: ReactNode }) {
  const { threadJobs: jobs, thread } = review;
  const status = requestStatus(thread);
  const index = jobs.indexOf(job);
  const latest = jobs.at(-1);
  return <>
    {jobs.length > 1 && <strong>{index === 0 ? 'First run' : `Follow-up run ${index}`}</strong>}
    {job === latest && <GivenNotes notes={job.notes} total={job.notes_total}/>}
    {job === latest && !thread.owner_mine && status.key === 'review' && job.status === 'succeeded' && !isNotebookJob(job) && <p className="muted">The person who sent it, the owner or an admin can approve.</p>}
    {job.delivery && <DeliveryLine delivery={job.delivery}/>}
    {job === latest && !job.delivery && thread.failure && thread.failure_reason && <p className="outcome-sentence">{thread.failure_reason}</p>}
    {index < jobs.length - 1 && job.failure_reason && <p>{job.failure_reason}</p>}
    {(index < jobs.length - 1 || jobStatus(job).key !== status.key) && <StatusChip status={jobStatus(job)} className="status"/>}
    {job.interrupted && <p className="interrupted-note">{interruptedWords}</p>}
    {jobs.length > 1 && <span className="job-meta">
      Started {date(job.created_at)} · Updated {date(job.updated_at)}
    </span>}
    <ChangedFiles job={{ ...job, download: false }} teammate />
    {decision || <RunLine job={{ ...job, download: false }} teammate />}
  </>;
}
// newestNotes is the newest result, when it changed notes. A later run that changed nothing does not replace it.
export function newestNotes(jobs: Job[]) {
  for (const job of [...jobs].reverse()) {
    if (job.status === 'queued' || job.status === 'running' || job.awaiting_answer) return undefined;
    if (job.status === 'succeeded' && isNotebookJob(job) && job.changes?.length && job.specification) return job;
    if (job.pull_request || job.delivery || job.changes?.length) return undefined;
  }
  return undefined;
}

export const noteScope = ({ thread, threadJobs, threadReadOnly }: OwnerProps, job: Job): NoteScope =>
  ({ threadID: thread.id, jobID: job.id, canAdd: canSendBack(thread, threadJobs, threadReadOnly) || (!threadReadOnly && thread.mine !== false && !!thread.review?.send_back) });
export const CompleteButton = ({ review: { threadPending, completeThread } }: { review: OwnerProps }) =>
  <button type="button" disabled={threadPending} onClick={() => void completeThread()}>Complete</button>;
// KeptAction finishes a ticket that stayed open after its result was kept.
function KeptAction({ review }: { review: OwnerProps }) {
  return ['review', 'failed', 'stopped'].includes(requestStatus(review.thread).key) && <><OpenCriteria thread={review.thread}/><CompleteButton review={review}/></>;
}
export const NotesReview = ({ review, notes }: { review: OwnerProps; notes: NotesResult }) =>
  <NotebookChanges decision={notes.decision} inRow={notes.waits || !!notes.decision.refusal} level={3} threadID={review.thread.id} keptAction={<KeptAction review={review}/>}/>;
export function Attempt({ review, job, index }: { review: OwnerProps; job: Job; index: number }) {
  const { threadJobs, thread, session, ticketChanged } = review;
  const earlier = index < threadJobs.length - 1;
  const showNotebookReview = isNotebookJob(job) && job.status === 'succeeded' && !!job.changes?.length && !!job.specification;
  // The run the page decides shows its checks beside the decision.
  const approval = approvalJob(thread, threadJobs);
  const moved = !thread.completed_at && !answerPending(thread) ? threadJobs.find(changedHead) : undefined;
  const decided = (approval ?? moved ?? (answerPending(thread) ? undefined : threadJobs.at(-1)))?.id === job.id;
  const rejected = !earlier && review.answering && thread.steps?.at(-1)?.report?.answer === 'needs_changes';
  return (
    <>
      {earlier && (
        <>
          <strong>{index === 0 ? 'First run' : 'Follow-up run ' + index}</strong>
          <div className="attempt-context">
            <StatusChip status={jobStatus(job)} className="status"/>
            <TrustLine job={job}/>
          </div>
          <GivenNotes notes={job.notes} total={job.notes_total}/>
          {job.interrupted && <p className="interrupted-note">{interruptedWords}</p>}
          {job.failure_reason && <p>{job.failure_reason}</p>}
        </>
      )}
      {!earlier && !decided && approval && job.verification && !isNotebookJob(job) && <strong className="latest-label">Latest run</strong>}
      {showNotebookReview && job.specification && (
        job.id === review.notes?.job.id ? <NotesReview review={review} notes={review.notes}/> :
        <NotebookReview name={job.specification.repository} jobID={job.id} csrf={session.csrf || ''} level={3} threadID={thread.id} onUpdate={() => void ticketChanged(thread.id)}
          keptAction={<KeptAction review={review}/>} />
      )}
      {!earlier && !thread.steps?.some(step => step.kind === 'check' && step.job_id === job.id) && job.status === 'succeeded' && job.reply?.trim() && !job.awaiting_answer && !job.pull_request && !job.folder_result && !job.changes?.length && !job.changes_truncated && !isNotebookJob(job) && !skippedUnchanged(job) &&
        !thread.assets?.some(row => row.kind === 'file' && row.job_id === job.id) && (
        <p className="outcome-sentence">No files were changed.</p>
      )}
      {!(earlier && decided) && !isNotebookJob(job) && <ChangedFiles job={job} copyShown={!earlier && !job.folder_result && !job.pull_request} previewed={!earlier && decided ? leadPage(approval) : undefined} notes={earlier ? undefined : noteScope(review, job)} />}
      {!decided && !isNotebookJob(job) && !(rejected && checkState(job)?.word === 'Not checked') && <RunLine job={earlier ? job : { ...job, pull_request: undefined, download: false }} words={review.limitationWords} />}
    </>
  );
}
export function EarlierAttempts(review: OwnerProps) {
  const { threadJobs, notes } = review;
  const earlier = threadJobs.slice(0, -1);
  if (!earlier.length) return null;
  return (
    <details className="earlier-attempts">
      <summary>Earlier attempts</summary>
      {earlier.map((row, index) => !(notes?.shown && notes.job === row) && (
        <article key={row.id} className="thread-job" data-status={row.status}>
          <Attempt job={row} review={review} index={index} />
        </article>
      ))}
    </details>
  );
}
// Instructions keeps what each run was sent. The discussion shows what people wrote, so the rest waits under Details.
export function Instructions({ jobs }: { jobs: Job[] }) {
  const folderLabel = useFolderLabel();
  if (!jobs.some((job) => job.specification)) return null;
  return (
    <details className="submitted-specification">
      <summary>Instructions</summary>
      {jobs.map(
        (job, index) =>
          job.specification && (
            <div key={job.id}>
              {jobs.length > 1 && (
                <strong>
                  {index === 0 ? 'First run' : 'Follow-up run ' + index} ·{' '}
                  {isNotebookJob(job)
                    ? 'Notes: '
                    : 'Project: '}{folderLabel(job.specification.repository).text}
                </strong>
              )}
              <p className="specification-text">{job.specification.task}</p>
            </div>
          ),
      )}
    </details>
  );
}

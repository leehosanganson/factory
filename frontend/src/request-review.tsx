import { api } from './api';
import { TicketHeader, useOpenColumn } from './request-peek';
import { UpdatedLine } from './updated';
import { updatedAgo } from './dates';
import { ProjectPictureMark } from './project-pictures';
import { projectHref } from './project-groups';
import { movable, useTicketFields } from './ticket-fields';
import { ticketWrites } from './ticket-writes';
import { TicketMarks } from './ticket-marks';
import { checkedCriteria, PairActions, StepLine as TicketStepLine } from './ticket-steps';
import { CriteriaCount, useCriteria } from './success-criteria';
import type { CriterionChange } from './ticket-criteria';
import { useTicketAssets } from './ticket-asset-lists';
import { createContext, useContext, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type MouseEvent, type ReactNode, type Ref } from 'react';
import { Icon, IconButton, IconLink } from './icons';
import { useChangeRequest, type PublishingProvider } from './change-request';
import { RunPlace, runPlaces, TrustLine, type RunDetails } from './trust-line';
import { RunSteps, type AgentStep } from './live-step';
import { AgentChip, threadLabel, type CardAction, type Thread } from './thread-card';
import { useTicketPresence } from './ticket-presence';
import { answerPending, jobStatus, personWorking, requestStatus, StateMark, StatusChip } from './status';
import { userHref } from './route';
import { ownerLabel } from './thread-owner';
import { assignedAgentLabel, ThreadAssigneePicker, ThreadReviewerPicker, type ThreadAssign } from './assignee-picker';
import { DateSummary, ThreadDatesControl, type DateFields } from './thread-due-date';
import { ProjectChecksPanel, noProjectChecksLimitation, noWebPagesLimitation } from './project-checks';
import { SaveAsTemplate } from './request-templates';
import { ThreadGoalControl, type GoalRef } from './goals';
import { Markdown, plainInline } from './markdown';
import { NotebookChanges, NotebookReview, notebookRow, useNotebookReview, type NotebookDecision } from './notebook-review';
import { isNotebookRepository } from './notebook-api';
import { useFolderLabel } from './folder-names';
import { GivenNotes, type GivenNote } from './given-notes';
import { personTurn, TurnFace } from './turn';
import { Discussion, type DiscussionProps } from './discussion';
import { threadAgentLabel, type AgentChoice } from './agent-field';
import { StopRequest } from './stop-request';
import { FolderResultLine, otherBranchWords, type FolderResult } from './folder-result';
import type { ProjectSource } from './project-source';
import type { CheckEvidence } from './check-setup';
import { RunCommit, checkState, isNotebookJob, isUnfinishedJob, documentsResult, skippedUnchanged, useRunChecks } from './run-checks';
import { useShownWhole } from './whole-documents';
import { approvalDoubts, approvalEffect, ApproveQuestion } from './approve-question';
import { DocumentPreview, useFileLines } from './document-result';
import { documentParts, isRemovedDocument } from './document-parts';
import { canSendBack, useLineNotes, type NoteScope } from './line-notes';
import { confirmLayer, MenuButton } from './layer';
import { DeliveryAction, DeliveryLine, deliveryWords, offline, providerName, type Delivery } from './work-copy';
import { announce, useAnnounce, useAnnounceChange } from './announcer';
import { AssetTag } from './asset-tag';

// A Job the server marks interrupted is still recorded as running, but a restart cut it off and Factory does not run it again by itself.
const interruptedWords = 'Factory lost track of this while it was running, for example after a restart, so it did not finish.';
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
type PullRequestReview = {
  state: 'waiting' | 'approved' | 'changes_requested' | 'merged' | 'closed';
  by?: string;
  factory_by?: string;
  at?: string;
  behind?: boolean;
  comparison_unavailable?: boolean;
  // base is the branch the pull request goes into.
  base?: string;
};

function runDescription(run: NonNullable<RunDetails['run']>) {
  const { usage } = run;
  const counts = (['input', 'cached', 'output'] as const).flatMap((key) => {
    const count = usage?.[key];
    return count == null ? [] : [count.toLocaleString() + ' ' + key];
  });
  return [run.service_label, usage?.model ?? run.model, runPlaces[run.isolation], counts.length ? 'Tokens: ' + counts.join(' · ') : ''].filter(Boolean).join(' · ');
}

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
const stageWords: Record<string, string> = {
  requirements: 'reading your ticket',
  implement: 'making the change',
  review: 'checking the change',
  document: 'writing up the change',
};
const stages = Object.keys(stageWords);
const stateWords: Record<string, string> = { started: 'started', completed: 'done', failed: 'failed' };
// StepLine shows the last recorded stage when the agent does not report live steps.
function StepLine({ step }: { step: { stage: string; state: string } }) {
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
export type ChangedFile = { path: string; added: number; deleted: number; binary?: boolean; preview?: string; preview_truncated?: boolean };
function DocumentChange({ file, jobID, notes }: { file: ChangedFile; jobID?: string; notes?: NoteScope }) {
  const place = useRef<HTMLDivElement>(null);
  const { lines, cut } = useFileLines(file, place, jobID);
  const parts = useMemo(() => documentParts(file, lines), [file, lines]);
  const removed = isRemovedDocument(file);
  return (
    <details open={!removed}>
      <summary>{removed ? <code className="removed-name"><span className="visually-hidden">Removed: </span>{file.path}</code> : <code>{file.path}</code>}</summary>
      <div ref={place}>{parts && <DocumentPreview file={file} lines={lines} parts={parts} cut={cut} notes={notes} />}</div>
    </details>
  );
}

export const plural = (count: number, word: string) => `${count} ${word}${count === 1 ? '' : 's'}`;
// linkURLOf returns the public link of the job's project, or undefined when the project is not a link project.
const linkURLOf = (job: Job, source?: ProjectSource) => {
  const alias = job.specification?.repository ?? '';
  return source && Object.prototype.hasOwnProperty.call(source.linkURLs, alias) ? source.linkURLs[alias] : undefined;
};

// hostOf returns the host name of a link, or an empty text when the link does not parse.
const hostOf = (link: string) => {
  try {
    return new URL(link).hostname;
  } catch {
    return '';
  }
};

// pullRequestOffer is what the operator can do in Settings so that the next change comes as a pull request. It is offered
// only where GitHub could give one.
function pullRequestOffer(job: Job, gitlab: boolean, source?: ProjectSource) {
  if (gitlab || job.status !== 'succeeded' || job.pull_request || job.folder_result || !job.changes?.length || isNotebookJob(job)) return undefined;
  const link = linkURLOf(job, source);
  const connect = 'Connect GitHub';
  if (link === undefined) return source?.github === 'not_connected' ? connect : undefined;
  if (source?.github === 'unavailable' || hostOf(link) !== 'github.com') return undefined;
  return source?.github === 'connected' ? 'Add this repository in GitHub' : connect;
}

// htmlPreviewable is true for a changed text web page, the only kind of change the owner can preview as a page.
const htmlPreviewable = (file: ChangedFile) => !file.binary && /\.html?$/i.test(file.path);
const htmlPreviewNote = 'Scripts and external files are blocked.';
type HtmlPreviewState = { status: 'closed' } | { status: 'loading' } | { status: 'ready' } | { status: 'failed' };

// HtmlPreview shows a changed web page the way it will look. The page is loaded into an empty sandbox, so its scripts never run and it cannot reach Factory.
// The frame loads the page from its own address, where the server sends a policy that allows inline styles; a frame filled from here would get the dashboard's policy, which blocks them.
// The first request only finds out whether there is a page to show, because a frame does not tell when it was refused.
// Close returns focus to the Preview button, which stays in place while the panel is open.
function HtmlPreview({ jobID, file }: { jobID: string; file: ChangedFile }) {
  const [state, setState] = useState<HtmlPreviewState>({ status: 'closed' });
  const previewButton = useRef<HTMLButtonElement>(null);
  const attempt = useRef(0);
  const panelID = `html-preview-${useId()}`;
  const open = state.status !== 'closed';
  const address = `/ui/api/v1/jobs/${encodeURIComponent(jobID)}/files?path=${encodeURIComponent(file.path)}`;
  async function openPreview() {
    const current = ++attempt.current;
    setState({ status: 'loading' });
    try {
      const response = await fetch(address, {
        credentials: 'same-origin',
        cache: 'no-store',
      });
      if (!response.ok) throw new Error(`Request failed (${response.status}).`);
      if (current === attempt.current) setState({ status: 'ready' });
    } catch {
      if (current === attempt.current) setState({ status: 'failed' });
    }
  }
  function close() {
    attempt.current++;
    setState({ status: 'closed' });
    previewButton.current?.focus();
  }
  useAnnounce(state.status === 'loading' && 'Loading the preview', 'polite', 1000);
  useAnnounce(state.status === 'failed' && 'The preview could not be loaded. Download the changed files (.zip) to open this page on your computer.', 'assertive');
  return (
    <div className="html-preview-row">
      <span id={panelID + '-name'}>{file.path}</span>
      <button
        aria-describedby={panelID + '-name'}
        ref={previewButton}
        type="button"
        className="secondary"
        aria-expanded={open}
        aria-controls={open ? panelID : undefined}
        onClick={() => (open ? close() : void openPreview())}
      >
        Preview
      </button>
      {open && (
        <section id={panelID} className="html-preview" aria-label={`Preview of ${file.path}`}>
          <p className="muted">{htmlPreviewNote}</p>
          {state.status === 'loading' && <p data-message="note">Loading the preview…</p>}
          {state.status === 'failed' && (
            <p data-message="error">The preview could not be loaded. Download the changed files (.zip) to open this page on your computer.</p>
          )}
          {state.status === 'ready' && (
            <iframe className="html-preview-frame" sandbox="" src={`${address}&view=page`} title={`Preview of ${file.path}`} />
          )}
          <p>
            <IconButton icon="close" label="Close preview" onClick={close} />
          </p>
        </section>
      )}
    </div>
  );
}
// documents says that the result is only documents, where the pull request is just how they are kept.
function ReviewLine({ review, documents }: { review: PullRequestReview; documents?: boolean }): ReactNode {
  const cr = useChangeRequest();
  const host = cr.gitlab ? 'GitLab' : 'GitHub';
  const { state, by, at } = review;
  const actor = review.factory_by ? ' by ' + review.factory_by : by ? ' by @' + by : '';
  const when = at && new Date(at);
  const time = when && <>, <time dateTime={at} title={when.toLocaleString()}>{updatedAgo(when).replace('Just', 'just')}</time></>;
  switch (state) {
    case 'approved': return <>Approved{actor} on {host}{time}.</>;
    case 'changes_requested': return <>Changes requested{actor} on {host}.</>;
    case 'merged': return <span className="merged">{!review.factory_by ? 'Merged' : documents ? 'Approved' : 'Approved and merged'}{actor}{time}.</span>;
    case 'closed': return <>{cr.title} closed without merging.</>;
    default: return null;
  }
}

const pullLink = (job: Job) => job.pull_request?.url?.startsWith('https://') ? job.pull_request : undefined;
// Without a link to read the change elsewhere, the names say what it touched.
const showNames = (job: Job) => !job.download && !pullLink(job);

function FileTotal({ job }: { job: Job }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const files = job.changes;
  if (!files?.length || showNames(job)) return null;
  const count = job.changes_truncated ? files.length + '+ files' : plural(files.length, 'file');
  if (job.status !== 'succeeded') return <span className="file-total">{count}</span>;
  return (
    <>
      <button type="button" className="file-total" aria-expanded={open} aria-controls={open ? id : undefined} onClick={() => setOpen(!open)}>
        {count}
      </button>
      {open && <div id={id} className="result-files">
        <ul>{files.map(file => <li key={file.path}><bdi>{file.path}</bdi></li>)}</ul>
        {job.changes_truncated && <span className="muted">More files not shown</span>}
      </div>}
    </>
  );
}

const ShownResults = createContext<{ id?: string; pull?: boolean; download?: boolean }>({});

function changedHead(job?: Job) {
  const pull = job?.pull_request;
  if (pull?.review?.state === 'merged' || pull?.review?.state === 'closed') return;
  if (!pull?.commit || !pull.head || pull.head.toLowerCase() === pull.commit.toLowerCase()) return;
  return { request: pull.url.includes('/-/merge_requests/') ? 'Merge request' : 'Pull request', commit: pull.head.slice(0, 7) };
}

// ChangesLink opens the pull request at its host. Its name also says which one, and where approving would merge it.
function ChangesLink({ job, lands }: { job: Job; lands?: boolean }) {
  const cr = useChangeRequest();
  const pull = pullLink(job);
  if (!pull) return null;
  const name = cr.review(pull.number, lands ? pull.review?.base : undefined);
  return <a className="pr-link result-place" href={pull.url} target="_blank" rel="noreferrer noopener" aria-label={name} title={name}>Review {cr.gitlab ? 'MR !' : 'PR #'}{pull.number}</a>;
}

// ResultLinks says where one run's result is. While Approve is offered (lands), DecisionRow has the link and this names the branch.
function ResultLinks({ job, secondary = false, teammate = false, lands = false }: { job: Job; secondary?: boolean; teammate?: boolean; lands?: boolean }) {
  const state = !teammate && job.pull_request?.review?.state;
  const needsReview = state === 'waiting' || state === 'changes_requested';
  const cr = useChangeRequest();
  const shown = useContext(ShownResults);
  const base = lands && pullLink(job)?.review?.base;
  const pull = lands || shown.id === job.id && shown.pull ? undefined : pullLink(job);
  return (
    <>
      {base && <span className="result-place-name">Merge into {base}</span>}
      {pull && (secondary ? <ChangesLink job={job}/> : <a className="secondary pr-link" href={pull.url} target="_blank" rel="noreferrer noopener">
        {needsReview && !cr.gitlab ? `Review on GitHub (#${pull.number})` : cr.open(pull.number)}
      </a>)}
      {job.download && !(shown.id === job.id && shown.download) && (secondary || job.pull_request || job.folder_result ? (
        <IconLink icon="download" label="Download the changed files (.zip)" className="download-link secondary"
          href={`/ui/api/v1/jobs/${encodeURIComponent(job.id)}/download`} download />
      ) : (
        <a className="main download-link" href={`/ui/api/v1/jobs/${encodeURIComponent(job.id)}/download`} download aria-label="Download the changed files (.zip)">
          Download
        </a>
      ))}
      <FileTotal key={job.id} job={job} />
    </>
  );
}
function leadPage(job?: Job) {
  if (!job?.download || job.pull_request || !job.can_accept) return;
  return job.changes?.find(file => /^index\.html?$/i.test(file.path) && htmlPreviewable(file)) ?? job.changes?.find(htmlPreviewable);
}

function ChangedFiles({ job, notes, teammate, previewed, copyShown }: { job: Job; copyShown?: boolean; notes?: NoteScope; teammate?: boolean; previewed?: ChangedFile }) {
  const unfinished = isUnfinishedJob(job);
  const names = showNames(job);
  const website = job.download && job.verification?.checks?.some((check) => check.name === 'website');
  const files = job.changes?.map((file) => {
    if (file === previewed) return null;
    if (documentParts(file)) return <li key={file.path}><DocumentChange file={file} jobID={job.download ? job.id : undefined} notes={notes} /></li>;
    if (job.download && htmlPreviewable(file)) return <li key={file.path}><HtmlPreview jobID={job.id} file={file} /></li>;
    return names && <li key={file.path}><code>{file.path}</code></li>;
  }).filter(Boolean);
  if (!files?.length && !website && !(unfinished && (pullLink(job) || (job.download && !copyShown)))) return null;
  const list = (
    <>
      <h3 className="visually-hidden">What changed</h3>
      {unfinished && !copyShown && <div className="result-links"><ResultLinks job={job} secondary teammate={teammate} /></div>}
      {!!files?.length && <ul className="changed-files">{files}</ul>}
      {names && job.changes_truncated && <p className="muted">More files not shown</p>}
      {website && <WebsiteSteps />}
    </>
  );
  if (!isUnfinishedJob(job)) return <div className="job-changes">{list}</div>;
  return (
    <div className="job-changes">
      <details className="unfinished-changes">
        <summary>Show the unfinished changes</summary>
        <p className="unfinished-caution">Don't use these changes yet. They are unfinished.</p>
        {list}
      </details>
    </div>
  );
}
// WebsiteSteps tells the owner of a website project how to get the downloaded change onto the live site. A website
// project is one Factory checked as a website, so the steps show only where they apply.
function WebsiteSteps() {
  return (
    <details className="website-steps">
      <summary>How to put this on your website</summary>
      <ol>
        <li>Download the changed files and open the zip.</li>
        <li>Open your web host's file manager, or the app you use to upload your site.</li>
        <li>
          Upload each file from the zip's <strong>files</strong> folder to the same place on your site. It replaces the old file.
        </li>
        <li>If READ-ME.txt in the zip lists files to delete, delete them on your site too.</li>
        <li>Open your website and check the changed pages.</li>
      </ol>
    </details>
  );
}


const date = (value: string) => new Date(value).toLocaleString();

type ReviewProps = DiscussionProps & {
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
// Retrying the same decision cannot resolve these refusals.
const approveGone = ['changes_requested', 'pr_closed', 'not_available'];

function canApprove(job?: Job) {
  return job?.status === 'succeeded' && !isNotebookJob(job) &&
    (job.folder_result?.can_approve || job.pull_request?.can_merge || !job.awaiting_answer && job.can_accept);
}

// The server marks the change still waiting after a later run only answered, failed or was stopped.
function approvalJob(thread: Thread, jobs: Job[]) {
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

function EarlierChangeNote({ job }: { job: Job }) {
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

function FoldedCriteria({ thread }: { thread: Thread }) {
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

function OpenCriteria({ thread }: { thread: Thread }) {
  const rows = checkedCriteria(thread.criteria ?? [], thread.steps);
  return rows.some(row => !row.checked) ? <small className="criteria-open"><CriteriaCount rows={rows}/></small> : null;
}

// The row changes under the pointer, so the second press of a double click would land on something else.
const secondPress = (event: MouseEvent) => {
  if (event.detail < 2 || (event.target as Element).closest('.check-mark')) return;
  event.preventDefault();
  event.stopPropagation();
};
const focusLost = () => !document.activeElement || document.activeElement === document.body;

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

// The server supplies a fixed failure reason. Never derive one from a reply or diagnostics.
function mergeReason(pull: NonNullable<Job['pull_request']>, noun: string, agent?: string) {
  switch (pull.merge_blocked) {
    case 'changed': return `More commits after ${agent ? `${agent}’s` : 'the agent’s'} checks.`;
    case 'unknown': return 'Factory couldn’t confirm which commit merged.';
    case 'pending': return `Not all ${noun}s have merged yet.`;
    case 'criteria': return 'Some success criteria are still open.';
    case 'closed': return pull.review?.state !== 'closed' && `Another ${noun} closed without merging.`;
  }
}

function outcomeSentence(thread: Thread, job: Job | undefined) {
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

// RunLine is one run's checks and where its result is, on a run that has no decision of its own.
function RunLine({ job, words, teammate = false }: { job: Job; words?: Record<string, string>; teammate?: boolean }) {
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
function TeammateJob({ job, review, decision }: { job: Job; review: OwnerProps; decision?: ReactNode }) {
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
// TeammateReview is someone else's ticket. Its owner can approve it, and otherwise reads it as anyone else does.
function TeammateReview({ review, frame }: { review: OwnerProps; frame: Frame }) {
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
  return <Discussion {...review} {...frame} answering={false} actionable={job}
    run={row => <TeammateJob job={row} review={review} decision={row === job && decision}/>}
    decision={job && (({ earlier }) => <DecisionRow thread={thread} job={job} earlier={earlier} approval={waiting ? approval : {}} checks={checks}/>)} />;
}

// newestNotes is the newest result, when it changed notes. A later run that changed nothing does not replace it.
function newestNotes(jobs: Job[]) {
  for (const job of [...jobs].reverse()) {
    if (job.status === 'queued' || job.status === 'running' || job.awaiting_answer) return undefined;
    if (job.status === 'succeeded' && isNotebookJob(job) && job.changes?.length && job.specification) return job;
    if (job.pull_request || job.delivery || job.changes?.length) return undefined;
  }
  return undefined;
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
            <span ref={outcome} tabIndex={-1} className="ticket-state" data-approved={finished || undefined}><StateMark state={status.key} still={started}/><StatusChip status={status} className="status"/></span>
            {(canAssign || !thread.steps?.length) && assignment}
            {turn && !ownerTurn && <TurnFace turn={turn}/>}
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
  const frame = { heading: <>{heading}{updated}</>, side, details };
  return (
    <div className="thread-result" ref={ticket}>
      <TicketHeader>
        {project && (project.project ? <a className="ticket-project" href={projectHref(project.project.id)}>{projectName}</a> : <div className="ticket-project">{projectName}</div>)}
        {criteria.jump}
        <AssetTag type="Ticket" id={thread.asset_id}/>
      </TicketHeader>
      {started && canAssign && <MoreMenu captureOnOpen disabled={props.threadPending || assign.pending?.has(thread.id)}>
        <button type="button" onClick={() => void assign.work?.(thread, false)}>Move to Todo</button>
      </MoreMenu>}
      <ShownResults value={shown}>
        {threadReadOnly ? <TeammateReview review={review} frame={frame}/>
          : <Decision review={review} frame={frame} job={latest} agent={agent} todo={todo && <TodoTicket key="todo" review={review}/>}/>}
      </ShownResults>
    </div>
  );
}

// Personal work uses the same controls before and after an agent handoff.
function TodoTicket({ review }: { review: ReviewProps }) {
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
        {thread.github_issue ? null : text ? <div className="ticket-task"><Markdown source={text} shift={3} breaks /></div> : !thread.task && <p className="muted">No description.</p>}
        {(started || requestStatus(thread).key === 'todo') && <div className="decision-actions">
          <OpenCriteria thread={thread}/>
          <button type="button" className={started ? undefined : 'secondary'} disabled={busy} onClick={event => { if (event.detail < 2) void completeThread(); }}>Complete</button>
          {start && <button type="button" disabled={busy} onClick={() => { if (assign.reviewIssue?.() !== false) void assign.work?.(thread, true); }}>Start</button>}
        </div>}
      </section>
    </article>
  );
}

// Frame is what stands around the discussion on every ticket.
type Frame = { heading: ReactNode; side: ReactNode; details: ReactNode };
// NotesResult is the newest change to notes: whether it stands in the discussion, and whether it waits for a decision.
type NotesResult = { job: Job; decision: NotebookDecision; shown: boolean; waits: boolean };
type OwnerProps = ReviewProps & { threadRepository: string; answering: boolean; notes?: NotesResult };
// MoreMenu holds actions outside the primary decision.
function MoreMenu({ disabled, captureOnOpen, children }: { disabled?: boolean; captureOnOpen?: boolean; children: ReactNode }) {
  return <TicketHeader><MenuButton captureOnOpen={captureOnOpen} label="More actions" className="close-options" menuClassName="page-more-menu close-options-menu" disabled={disabled}>{children}</MenuButton></TicketHeader>;
}
const CheckSetupLink = () => <a href="#settings/checks">Set up checks in Settings</a>;

// Decision is the discussion of a ticket this person may act on, with the decision inside the run it is about. A ticket
// without a run passes through here too, so the page keeps its focus and drafts when the first run starts.
function Decision({ review, frame, job, agent, todo }: { review: OwnerProps; frame: Frame; job?: Job; agent?: string; todo: ReactNode }) {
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
  if (todo || !job) return <Discussion {...review} {...frame} answering={false} todo={todo}/>;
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
const noteScope = ({ thread, threadJobs, threadReadOnly }: OwnerProps, job: Job): NoteScope =>
  ({ threadID: thread.id, jobID: job.id, canAdd: canSendBack(thread, threadJobs, threadReadOnly) || (!threadReadOnly && thread.mine !== false && !!thread.review?.send_back) });
const CompleteButton = ({ review: { threadPending, completeThread } }: { review: OwnerProps }) =>
  <button type="button" disabled={threadPending} onClick={() => void completeThread()}>Complete</button>;
// KeptAction finishes a ticket that stayed open after its result was kept.
function KeptAction({ review }: { review: OwnerProps }) {
  return ['review', 'failed', 'stopped'].includes(requestStatus(review.thread).key) && <><OpenCriteria thread={review.thread}/><CompleteButton review={review}/></>;
}
const NotesReview = ({ review, notes }: { review: OwnerProps; notes: NotesResult }) =>
  <NotebookChanges decision={notes.decision} inRow={notes.waits || !!notes.decision.refusal} level={3} threadID={review.thread.id} keptAction={<KeptAction review={review}/>}/>;
function Attempt({ review, job, index }: { review: OwnerProps; job: Job; index: number }) {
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
function EarlierAttempts(review: OwnerProps) {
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
// Instructions keeps what each run was sent. The discussion shows the same words, so they wait under Details.
function Instructions({ jobs }: { jobs: Job[] }) {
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

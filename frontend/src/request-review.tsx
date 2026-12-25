import { useNarrowScreen } from './phone-fold';
import { TicketMarks } from './ticket-marks';
import { Fragment, useEffect, useId, useMemo, useRef, useState, type CSSProperties, type ReactNode, type Ref } from 'react';
import { Icon, IconButton, IconLink } from './icons';
import { useChangeRequest, type PublishingProvider } from './change-request';
import { RunPlace, runPlaces, TrustLine, type RunDetails } from './trust-line';
import { AgentChip, updatedAgo, threadLabel, type CardAction, type Thread } from './thread-card';
import { useTicketPresence } from './ticket-presence';
import { answerPending, jobStatus, requestStatus, StatusChip, type Status } from './status';
import { ownerLabel } from './thread-owner';
import { assignedAgentLabel, ThreadAssigneePicker, ThreadReviewerPicker, type ThreadAssign } from './assignee-picker';
import { DueSummary, ThreadDueDateControl, type DueFields } from './thread-due-date';
import { ProjectChecksPanel, noProjectChecksLimitation, noWebPagesLimitation } from './project-checks';
import { SaveAsTemplate } from './request-templates';
import { ThreadGoalControl, type GoalRef } from './goals';
import { NotebookReview } from './notebook-review';
import { isNotebookRepository } from './notebook-api';
import { useFolderLabel } from './folder-names';
import { Discussion, ViaByline, type DiscussionProps } from './discussion';
import { threadAgentLabel, type AgentChoice } from './agent-field';
import { StopRequest } from './stop-request';
import { FolderResultLine, type FolderResult } from './folder-result';
import type { ProjectSource } from './project-source';
import type { CheckEvidence } from './check-results';
import { checkState, isNotebookJob, isUnfinishedJob, documentsResult, useRunChecks } from './run-checks';
import { useShownWhole } from './whole-documents';
import { approvalDoubts, approvalEffect, ApproveQuestion } from './approve-question';
import { DocumentPreview, documentParts, isRemovedDocument, useFileLines, ViewSwitch } from './document-result';
import { canSendBack, useLineNotes, useNoteRows, type DiffLine, type NoteScope } from './line-notes';
import { confirmLayer, MenuButton } from './layer';
import { announce, useAnnounce } from './announcer';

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
  requested_agent?: string;
  recorded_progress?: { stage: string; state: string };
  specification?: { repository: string; task: string };
  recovery_state?: 'needs_operator' | 'not_needed' | 'unavailable';
  reply?: string;
  reply_truncated?: boolean;
  changes?: ChangedFile[];
  changes_truncated?: boolean;
  // can_merge is true when this viewer may approve, which merges the pull request. A missing value means no.
  pull_request?: { url: string; number: number; review?: PullRequestReview; can_merge?: boolean };
  download?: boolean;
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
  requirements: 'reading your request',
  implement: 'making the change',
  review: 'checking the change',
  document: 'writing up the change',
};
const stages = Object.keys(stageWords);
const stateWords: Record<string, string> = { started: 'started', completed: 'done', failed: 'failed' };
// StepLine draws the last step the Worker recorded as one bar for each step. Factory does not watch the agent live, so a
// running job names only that step.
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
  if (!canContinue) return 'This request is closed, so start a new request to try again.';
  if (failure === 'no_changes') return `Add details in a comment and send it back${canClose ? ', or close the request' : ''}.`;
  if (failure === 'unknown') return 'The admin can find more in the log of Factory’s helper on the server.';
  if (failure === 'publish') return 'Check whether the changes were published before you try again.';
  if (failure === 'service' || failure === 'sandbox' || failure === 'start') return 'The admin should check the AI service settings before you try again.';
  if (failure === 'workspace') return 'The admin should check this project in Settings before you try again.';
  return canStartAgain ? undefined : 'Send back with new instructions.';
}
// StartAgain sends a failed, stopped or interrupted request's own task again as a follow-up, so the owner does not retype it.
function StartAgain({ busy, secondary, start }: { busy: boolean; secondary?: boolean; start: () => Promise<boolean> }) {
  const [error, setError] = useState('');
  async function click() {
    setError('');
    if (!(await start())) setError('Factory could not send the request again. Try again, or use Send back.');
  }
  useAnnounce(error, 'assertive');
  return (
    <div className="start-again">
      <button type="button" className={secondary ? 'secondary' : undefined} disabled={busy} onClick={() => void click()}>
        Start again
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
// The first few files open by default so the change itself is visible without a click.
const openPreviews = 3;

// The bar shares five squares between added and removed lines. A side that changed always has at least one.
const barSquares = 5;
function changeBar({ added, deleted }: ChangedFile) {
  const total = added + deleted;
  const share = (count: number) => (count ? Math.max(1, Math.round((count / total) * Math.min(barSquares, total))) : 0);
  const green = Math.min(share(added), deleted ? barSquares - 1 : barSquares);
  const red = Math.min(share(deleted), barSquares - green);
  return Array.from({ length: barSquares }, (_, index) => (index < green ? 'added' : index < green + red ? 'deleted' : undefined));
}
function FileSummary({ file }: { file: ChangedFile }) {
  return (
    <>
      {isRemovedDocument(file) ? <code className="removed-name"><span className="visually-hidden">Removed: </span>{file.path}</code> : <code>{file.path}</code>}{' '}
      <span className="file-counts">
        {file.binary ? (
          'binary file'
        ) : (
          <>
            {(file.added > 0 || file.deleted === 0) && <span className="added">+{file.added}</span>}{' '}
            {file.deleted > 0 && <span className="deleted">−{file.deleted}</span>}
            <span className="change-bar" aria-hidden="true">{changeBar(file).map((side, index) => <span key={index} data-side={side} />)}</span>
          </>
        )}
      </span>
    </>
  );
}

// DiffPreview shows the recorded diff lines with their numbers. A gap between two parts is a dashed line, and the + and −
// signs stay so the meaning does not depend on colour alone.
export function DiffPreview({ file, lines, cut, notes }: { file: ChangedFile; lines: DiffLine[]; cut?: boolean; notes?: NoteScope }) {
  const hint = useId();
  const { rows, onKeyDown, tap, control, under } = useNoteRows(file.path, lines, notes);
  const digits = String(Math.max(0, ...lines.map(({ line }) => line ?? 0))).length;
  return (
    <div ref={rows} className="diff-preview" style={{ '--digits': digits } as CSSProperties} role="group" aria-label={`Change to ${file.path}`} aria-describedby={notes?.canAdd ? hint : undefined} onKeyDown={onKeyDown}>
      {notes?.canAdd && <span id={hint} className="visually-hidden">To add a note, move between lines with the arrow keys and press Enter.</span>}
      {lines.map(({ kind, text, line }, index) => {
        if (kind === 'hunk')
          return (
            <div key={index} className="diff-hunk" data-gap={index > 0 || undefined}>
              <span className="visually-hidden">{text}</span>
            </div>
          );
        if (kind === 'marker') return <div key={index} className="diff-marker">{text}</div>;
        return (
          <Fragment key={index}>
            <div className={`diff-line diff-${kind}`} onClick={(event) => tap(event, index)}>
              <span className="diff-number" aria-hidden="true">{line}</span>
              <span className="diff-sign" aria-hidden="true">
                {kind === 'added' ? '+' : kind === 'deleted' ? '−' : ' '}
              </span>
              <span className="diff-text">
                <span className="visually-hidden">{kind === 'added' ? 'Added: ' : kind === 'deleted' ? 'Removed: ' : ''}</span>
                {text || ' '}
              </span>
              {control(index)}
            </div>
            {under(index)}
          </Fragment>
        );
      })}
      {cut && <div className="diff-marker">The rest of this file's change is not shown here.</div>}
    </div>
  );
}

// FileChange is one file's change. A document opens as a page, and its switch shows the lines instead, for this visit.
function FileChange({ file, jobID, notes }: { file: ChangedFile; jobID?: string; notes?: NoteScope }) {
  const place = useRef<HTMLDivElement>(null);
  const { lines, cut } = useFileLines(file, place, jobID);
  const parts = useMemo(() => documentParts(file, lines), [file, lines]);
  const [asLines, setAsLines] = useState(false);
  return (
    <>
      {parts && <ViewSwitch place={place} path={file.path} asLines={asLines} choose={setAsLines} />}
      {parts && !asLines ? <DocumentPreview file={file} lines={lines} parts={parts} cut={cut} notes={notes} /> : <DiffPreview file={file} lines={lines} cut={cut} notes={notes} />}
    </>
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
const htmlPreviewNote =
  'Preview of the changed page. Scripts are off, and nothing loads from other files or websites, so some pictures or styles may not show.';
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
      <button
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
          <p className="html-preview-title">
            <strong>Preview: {file.path}</strong>
          </p>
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
  const { state, by, at } = review;
  const actor = review.factory_by ? ' by ' + review.factory_by : by ? ' by @' + by : '';
  const when = at && new Date(at);
  const time = when && <>, <time dateTime={at} title={when.toLocaleString()}>{updatedAgo(when).toLowerCase()}</time></>;
  switch (state) {
    case 'approved': return <>Approved{actor} on GitHub{time}.</>;
    case 'changes_requested': return <>Changes requested{actor} on GitHub.</>;
    case 'merged': return <span className="merged">{!review.factory_by ? 'Merged' : documents ? 'Approved' : 'Approved and merged'}{actor}{time}.</span>;
    case 'closed': return <>Pull request closed without merging.</>;
    default: return null;
  }
}

// ResultLinks is where a result is: its pull request and its download. Beside Approve they are small marks, and lands
// draws the arrow from Approve to the pull request it merges, and on to the branch that goes into. Where the link is the next step, it is a button in words.
function ResultLinks({ job, secondary = false, teammate = false, lands = false }: { job: Job; secondary?: boolean; teammate?: boolean; lands?: boolean }) {
  const state = !teammate && job.pull_request?.review?.state;
  const needsReview = state === 'waiting' || state === 'changes_requested';
  const cr = useChangeRequest();
  const pull = job.pull_request && /^https:\/\//.test(job.pull_request.url) ? job.pull_request : undefined;
  const base = lands && pull?.review?.base;
  const name = pull && (needsReview ? `Review on GitHub (#${pull.number})` : cr.open(pull.number)) + (base ? `, into ${base}` : '');
  return (
    <>
      {pull && (secondary ? (
        <a className="pr-link result-place" href={pull.url} target="_blank" rel="noreferrer noopener" aria-label={name} title={name}>
          {lands && <Icon name="arrow" />}<Icon name="pullRequest" /><span className="result-number">{cr.prefix}{pull.number}</span>
          {base && <><Icon name="arrow" /><Icon name="merge" /><span className="result-place-name">{base}</span></>}
        </a>
      ) : <a className="pr-link" href={pull.url} target="_blank" rel="noreferrer noopener">{name}</a>)}
      {job.download && (secondary || job.pull_request || job.folder_result ? (
        <IconLink icon="download" label="Download the changed files (.zip)" className="download-link secondary"
          href={`/ui/api/v1/jobs/${encodeURIComponent(job.id)}/download`} download />
      ) : (
        <a className="download-link" href={`/ui/api/v1/jobs/${encodeURIComponent(job.id)}/download`} download aria-label="Download the changed files (.zip)">
          Download
        </a>
      ))}
    </>
  );
}
// ChangedFiles is the change itself. The run's links stand beside its decision, so it does not repeat them.
function ChangedFiles({ job, notes }: { job: Job; notes?: NoteScope }) {
  if (!job.changes?.length && !(isUnfinishedJob(job) && (job.pull_request || job.download))) return null;
  const list = (
    <>
      <h3 className="visually-hidden">What changed</h3>
      {isUnfinishedJob(job) && <div className="result-links"><ResultLinks job={job} secondary /></div>}
      {!!job.changes?.length && (
        <ul className="changed-files">
          {job.changes.map((file, index) => (
            <li key={file.path}>
              {file.preview ? (
                <details open={index < openPreviews && !isRemovedDocument(file)}>
                  <summary>
                    <FileSummary file={file} />
                  </summary>
                  <FileChange file={file} jobID={job.download ? job.id : undefined} notes={notes} />
                </details>
              ) : (
                <div className="file-row"><FileSummary file={file} /></div>
              )}
              {job.download && htmlPreviewable(file) && <HtmlPreview jobID={job.id} file={file} />}
            </li>
          ))}
        </ul>
      )}
      {job.changes_truncated && (
        <p className="muted">
          The list is cut short: only the first {job.changes?.length} files are shown.
          {job.download ? ' Download the changed files (.zip) to get the rest.' : ''}
        </p>
      )}
      {job.download && job.verification?.checks?.some((check) => check.name === 'website') && <WebsiteSteps />}
    </>
  );
  // A failed or stopped request's work is partial and was not checked, so its list and download sit behind a closed disclosure under a caution.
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
  applyDueDate: (id: string, fields: DueFields) => void;
  setThreadGoal: (goal: GoalRef | null) => void;
  inspectThread: (id: string) => Promise<void>;
  ticketChanged: (id: string) => void;
  repeatOnSchedule: (repo: string, task: string) => void;
  cancel: (id: string) => Promise<void>;
  readStatus: (id: string) => Promise<string>;
  sendFollowup: (input: { repository: string; task: string; agent?: string }, notice?: string) => Promise<boolean>;
  completeThread: () => void;
  approveThread: () => Promise<ApproveOutcome>;
};
export type ApproveOutcome = { ok: true } | { ok: false; code: string; message: string };
// After these refusals, trying again cannot work: the reviewer wants changes, the pull request is closed, or Approve is not available here.
const approveGone = ['changes_requested', 'pr_closed', 'not_available'];

function canApprove(job?: Job) {
  return job?.status === 'succeeded' && !isNotebookJob(job) &&
    (job.folder_result?.can_approve || job.pull_request?.can_merge || !job.awaiting_answer && job.can_accept);
}

// The server marks the change still waiting after a later run only answered, failed or was stopped.
function approvalJob(thread: Thread, jobs: Job[]) {
  const { key } = requestStatus(thread);
  const waiting = jobs.find((job) => job.folder_result?.can_approve || job.pull_request?.can_merge);
  const job = waiting ?? jobs.at(-1);
  const ready = key === 'review' || (!!waiting && (key === 'failed' || key === 'stopped'));
  return ready && !answerPending(thread) && canApprove(job) ? job : undefined;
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
function useApprove(approve: () => Promise<ApproveOutcome>, job?: Job, latestID = '', notes = 0, ask?: ReactNode) {
  const cr = useChangeRequest();
  const folder = job?.folder_result;
  const [busy, setBusy] = useState(false);
  // A refusal belongs to the latest run it was given for, so a newer run starts without it.
  const [answer, setRefusal] = useState<{ latestID: string; code: string; message: string } | null>(null);
  const refusal = answer?.latestID === latestID ? answer : null;
  const sending = useRef(false);
  const doubts = approvalDoubts(job, notes);
  // The question is about one result. When that changes, or nothing is left to ask, it closes.
  const [askedFor, setAskedFor] = useState('');
  const result = (job?.id ?? '') + ' ' + latestID;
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
    if (sending.current || folder?.applying) return;
    sending.current = true; setBusy(true); setRefusal(null);
    try {
      const outcome = await approve();
      if (!outcome.ok) { setRefusal({ ...outcome, latestID }); announce(outcome.message, 'assertive'); }
    } finally { sending.current = false; setBusy(false); }
  }
  const shown = !refusal || !approveGone.includes(refusal.code);
  const question = shown && asking && (
    <ApproveQuestion doubts={doubts} effect={approvalEffect(job, cr.label)} ask={ask} cancel={closeQuestion} approve={() => { closeQuestion(); void send(); }} />
  );
  const button = shown && !asking && (
    <button ref={approveButton} type="button" className="approve-button" title={approveEffect(job, cr.noun)} aria-disabled={busy || folder?.applying || undefined} onClick={press}>
      {folder?.applying || (busy && folder) ? 'Applying…' : busy ? (job?.can_accept || job && documentsResult(job) ? 'Approving…' : 'Merging…') : 'Approve'}
    </button>
  );
  const message = refusal?.message || folder?.approval_error;
  useAnnounce(folder?.approval_error, 'assertive');
  const error = message && <p className="approve-error" data-message="error">{message}</p>;
  return { button, error, question, shown };
}

function EarlierChangeNote({ job }: { job: Job }) {
  const review = job.pull_request?.review;
  return (
    <p className="outcome-sentence approve-note" data-message="note">
      {job.pull_request ? 'Approve merges the pull request from an earlier run.' : 'Approve applies the change from an earlier run.'}
      {review?.state === 'approved' && <> <ReviewLine review={review} /></>}
      {review?.state === 'waiting' && ' Waiting for review.'}
    </p>
  );
}

// OwnerApprove offers Approve to the owner of a request someone else submitted, who otherwise reads it as a teammate does.
function OwnerApprove({ approve, job, latestID, admin }: { approve: () => Promise<ApproveOutcome>; job: Job; latestID?: string; admin: boolean }) {
  const { button, error, question, shown } = useApprove(approve, job, latestID);
  const checks = useRunChecks(job, { asking: !!question });
  return (
    <section className="decision-block" aria-label="Outcome and next action">
      {question}
      <div className="decision-actions">
        {button}
        {checks.mark}
        <ResultLinks job={{ ...job, download: false }} secondary teammate lands={!!button} />
        {job.folder_result && <FolderResultLine jobID={job.id} result={job.folder_result} operator={false} csrf="" refresh={() => undefined} />}
        {admin && needsCheckSetup(job) && <MoreMenu><CheckSetupLink /></MoreMenu>}
      </div>
      {error}
      {shown && job.id !== latestID && <EarlierChangeNote job={job} />}
      {checks.below}
    </section>
  );
}

// The server supplies a fixed failure reason. Never derive one from a reply or diagnostics.
function outcomeSentence(thread: Thread, job: Job | undefined) {
  const { key } = requestStatus(thread);
  // Finishing a request does not hide how its last run ended.
  const ended = key === 'done' && job?.status !== 'succeeded';
  if (job?.interrupted && (key === 'needs_you' || ended)) return interruptedWords;
  if (key === 'needs_you') {
    return answerPending(thread) ? null : 'This request needs attention.';
  }
  if (key === 'failed' || (ended && (job?.status === 'failed' || thread.outcome === 'failed'))) {
    const reason = thread.failure_reason?.trim();
    return reason ? reason + (/[.!?]$/.test(reason) ? '' : '.') : 'Factory could not finish this request.';
  }
  if (key === 'queued') return job?.waiting;
  if ((key === 'review' || key === 'done') && job?.status === 'succeeded' && job.pull_request?.review && job.pull_request.review.state !== 'waiting') return <ReviewLine review={job.pull_request.review} documents={documentsResult(job)} />;
  return null;
}

// Open only the form still offered after loading the request. Never activate a confirmation.
export function focusCardAction(heading: HTMLElement, action: CardAction) {
  const review = heading.closest('.thread-result');
  if (!review) return;

  if (action === 'stop') review.querySelector<HTMLButtonElement>('[data-open-stop]')?.click();
  if (action === 'due') {
    const details = review.querySelector<HTMLDetailsElement>('.request-details');
    if (details) details.open = true;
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
      {checks.below}
    </div>
  );
}

// TeammateJobs shows a teammate's request: the pull request, What changed and the checks. It shows no reply, question, agent, progress or controls.
// decidedAbove is the run whose checks and links already stand beside Approve.
function TeammateJobs({ jobs, status, decidedAbove }: { jobs: Job[]; status: Status; decidedAbove?: string }) {
  return (
    <>
      <p className="teammate-callout" role="note"><strong>Read only.</strong> You can comment, but only the submitter can send work back.</p>
      {jobs.map((job, index) => (
        <article className="thread-job teammate-job" data-status={job.status} key={job.id}>
          {jobs.length > 1 && <strong>{index === 0 ? 'First request' : `Follow-up request ${index}`}</strong>}
          {index < jobs.length - 1 && job.failure_reason && <p>{job.failure_reason}</p>}
          {(index < jobs.length - 1 || jobStatus(job).key !== status.key) && <StatusChip status={jobStatus(job)} className="status"/>}
          {job.interrupted && <p className="interrupted-note">{interruptedWords}</p>}
          {jobs.length > 1 && <span className="job-meta">
            Started {date(job.created_at)} · Updated {date(job.updated_at)}
          </span>}
          {job.id !== decidedAbove && <RunLine job={{ ...job, download: false }} teammate />}
          <ChangedFiles job={{ ...job, download: false, pull_request: undefined }} />
        </article>
      ))}
    </>
  );
}

export function RequestReview(props: ReviewProps) {
  const folderLabel = useFolderLabel();
  const { thread, threadJobs, threadReadOnly, session, threadGoal, threadHeading, assign, applyDueDate } = props;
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
  const agent = threadReadOnly ? thread.run_agent : latest?.agent || threadAgentLabel(session.agents, thread, latest?.agent_name || thread.agent || latest?.requested_agent);
  const assignee = assignedAgentLabel(assign.agents, thread) || (!thread.owner ? agent : undefined);
  const working = status.key === 'working' && latest?.status === 'running' && !latest.stopping && !latest.interrupted;
  const showingAgent = agent && agent === assignee;
  // The run that made what the page shows. Its agent is named only where the assignee is someone else.
  const ran = !threadReadOnly && latest && (latest.status === 'succeeded' || isUnfinishedJob(latest)) ? latest : undefined;
  const answering = !threadReadOnly && answerPending(thread) && !!latest?.awaiting_answer && session.role === 'submitter';
  const todo = !threadJobs.length && (status.key === 'todo' || status.key === 'done');
  const review = { ...props, threadRepository, answering };
  const narrow = useNarrowScreen();
  const approval = approvalJob(thread, threadJobs);
  const approvalFirst = narrow && !!approval && (!threadReadOnly || thread.owner_mine);
  const assignment = canAssign ? (
    <span className="assignee-field" data-live={working && showingAgent ? 'true' : undefined}>
      <ThreadAssigneePicker id="thread-assignee" thread={thread} assign={assign} runAgent={agent}/>
    </span>
  ) : assignee && <AgentChip name={assignee}/>;
  // On a phone Approve comes right after who does the work, and before the other fields a person can change.
  const context = (
    <div className="request-context">
      <StatusChip as="p" status={status} className="status"/>
      {assignment}
      {agent && (working || ran?.agent) && !showingAgent && (
        <span className="agent-byline" data-live={working || undefined}><AgentChip name={agent}/></span>
      )}
      {ran?.run?.service_label && <span className="muted">{ran.run.service_label}</span>}
      <RunPlace run={ran?.run}/>
    </div>
  );
  const metadata = (
    <>
      <div className="ticket-fields">
        <TicketMarks thread={thread} assign={assign} canEdit={threadMetaEditable}/>
      </div>
      {(threadGoal || thread.due_date) && <div className="thread-meta-line">
        {threadGoal && (
          <a className="goal-link" href={'#goal/' + encodeURIComponent(threadGoal.id)}>
            <Icon name="goal"/><span className="visually-hidden">Goal: </span>{threadGoal.name}
          </a>
        )}
        {thread.due_date && <span className="meta-due"><Icon name="digest"/><span className="visually-hidden">Due date: </span><DueSummary due={thread.due_date} done={status.key === 'done'} /></span>}
      </div>}
    </>
  );
  return (
    <div className="thread-result">
      <h2 ref={threadHeading} tabIndex={-1} data-current-thread={thread.id}>
        {threadLabel(thread)}
      </h2>
      <div className="ticket-facts">
        {context}
        {!approvalFirst && metadata}
      </div>
      {threadReadOnly && thread.owner_mine && approval && (
        <OwnerApprove job={approval} latestID={latest?.id} key={latest?.id} approve={props.approveThread} admin={session.role === 'operator'} />
      )}
      {threadReadOnly && approvalFirst && metadata}
      {threadReadOnly && !thread.owner_mine && status.key === 'review' && latest?.status === 'succeeded' && !isNotebookJob(latest) && <p className="muted">The person who sent it, the owner or an admin can approve.</p>}
      {threadReadOnly && thread.failure && thread.failure_reason && <p className="outcome-sentence">{thread.failure_reason}</p>}
      {threadReadOnly && thread.via && <p className="discussion-byline"><ViaByline agent={thread.via} person={thread.via_for}/></p>}
      {threadReadOnly ? <TeammateJobs jobs={threadJobs} status={status} decidedAbove={thread.owner_mine ? approval?.id : undefined} /> : todo ? <TodoTicket review={props}/> : (
        <article className="thread-job current-attempt" data-status={latest?.status}>
          <Decision review={review} job={latest} />
          {approvalFirst && metadata}
          {!answering && latest && <Attempt key={latest.id} job={latest} review={review} index={threadJobs.length - 1} />}
        </article>
      )}
      <Discussion {...props} noteJobs={threadReadOnly ? undefined : [latest, approval].filter((job) => !!job)} />
      {!threadReadOnly && !todo && !answering && <EarlierAttempts {...review} />}
      <details className="request-details technical-details">
        <summary>Details</summary>
        {/* A card leaves the time out when its row is full, so it is always here. */}
        <p>Updated {date(thread.updated_at)}</p>
        {!canAssign && <p>Owner: {ownerLabel(thread)}</p>}
        {/* While an agent is assigned, the owner is the person who approves its work. */}
        {canAssign && thread.assigned_agent && <span className="assignee-field is-quiet">
          <span className="assignee-field-label" aria-hidden="true">Reviewer</span>
          <ThreadReviewerPicker id="thread-reviewer" thread={thread} assign={assign}/>
        </span>}
        {threadRepository && (
          <p>
            {isNotebookRepository(threadRepository) || (!threadReadOnly && latest && isNotebookJob(latest))
              ? 'Notebook: '
              : 'Project: '}{folderLabel(threadRepository).text}
          </p>
        )}
        {!threadReadOnly && <ThreadGoalControl threadID={thread.id} repository={threadRepository} goal={threadGoal} csrf={session.csrf || ''} changed={props.setThreadGoal}/>}
        <ThreadDueDateControl
          threadID={thread.id}
          due={thread.due_date}
          done={status.key === 'done'}
          canChange={threadMetaEditable}
          csrf={session.csrf || ''}
          changed={(fields: DueFields) => applyDueDate(thread.id, fields)}
          showLabel={false}
        />
        {threadJobs.map((job) => job.folder_result && !isNotebookJob(job) && (
          <p className="job-meta" key={job.id}>Branch <code>{job.folder_result.branch}</code></p>
        ))}
        {!threadReadOnly && !todo && <>
          <p className="job-meta">
            Request <code>{thread.id}</code>
          </p>
          <Instructions jobs={threadJobs}/>
          {threadJobs.map((job, index) => (
            <div key={job.id}>
              <strong>{index === 0 ? 'First request' : 'Follow-up request ' + index}</strong>
              {job.run && <p className="job-meta">{[job.run.service_label, job.run.model, runPlaces[job.run.isolation]].filter(Boolean).join(' · ')}</p>}
              <p className="job-meta">
                Started {date(job.created_at)} · Updated {date(job.updated_at)}
              </p>
              <p className="job-meta">
                <span className="job-id">ID {job.id}</span>
              </p>
            </div>
          ))}
        </>}
        {answering && <>
          {latest && <Attempt job={latest} review={review} index={threadJobs.length - 1} />}
          <EarlierAttempts {...review} />
        </>}
      </details>
    </div>
  );
}

// TodoTicket is a ticket no agent has started: its text, and Complete for when a person has finished it. Picking an
// agent in the Assignee picker above starts the work instead.
function TodoTicket({ review }: { review: ReviewProps }) {
  const { thread, threadPending, completeThread } = review;
  // The sheet's title is often the text's own first line, so the text below it starts after that line.
  const [first, ...rest] = (thread.task ?? '').trim().split('\n');
  const text = first.trim() === threadLabel(thread).trim() ? rest.join('\n').trim() : thread.task;
  return (
    <article className="thread-job current-attempt todo-ticket">
      <section className="decision-block" aria-label="Request">
        {thread.via && <p className="discussion-byline"><ViaByline agent={thread.via} person={thread.via_for}/></p>}
        {text ? <p className="specification-text ticket-task">{text}</p> : !thread.task && <p className="muted">No description.</p>}
        {requestStatus(thread).key === 'todo' && <div className="decision-actions">
          <button type="button" disabled={threadPending} onClick={() => void completeThread()}>Complete</button>
        </div>}
      </section>
    </article>
  );
}

type OwnerProps = ReviewProps & { threadRepository: string; answering: boolean };
// MoreMenu holds what a finished result offers besides its decision.
function MoreMenu({ disabled, children }: { disabled?: boolean; children: ReactNode }) {
  return <MenuButton label="More actions" className="close-options" menuClassName="page-more-menu close-options-menu" disabled={disabled}>{children}</MenuButton>;
}
const CheckSetupLink = () => <a href="#settings/checks">Set up checks in Settings</a>;

function Decision({ review, job }: { review: OwnerProps; job?: Job }) {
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
  const waiting = approvalJob(thread, threadJobs);
  const closeHelp = job?.pull_request || waiting?.pull_request
    ? 'Closes this request in Factory. It does not approve or merge the ' + (session.provider === 'gitlab' ? 'merge request.' : 'pull request.')
    : 'Closes this request in Factory.';
  const threadStopping = key === 'stopped' && threadJobs.some((row) => row.stopping);
  const pendingAnswer = answerPending(thread);
  const stoppedHere = job && (isUnfinishedJob(job) || job.interrupted);
  // Without a pull request to review, a run without changes asks for details instead of repeating the same task.
  const canStartAgain = !!stoppedHere && (thread.failure !== 'no_changes' || !!waiting?.pull_request) && open && !pendingAnswer && !!threadRepository && !!job.specification?.task;
  const step = key === 'working' && job?.status === 'running' && !job.interrupted && job.recorded_progress;
  const firstQueued = thread.id === firstRequestID && key === 'queued' && job?.status === 'queued';
  const approvable = !!waiting;
  // The run on the page: the one Approve is about, or else the latest.
  const decided = waiting ?? (pendingAnswer ? undefined : job);
  const notes = useLineNotes(thread.id);
  const askCheck = !!decided && canAskForCheck(review, decided);
  const approval = useApprove(review.approveThread, waiting ?? saved, job?.id, notes.length, askCheck ? <AskForCheck review={review} /> : undefined);
  const checks = useRunChecks(decided && !isNotebookJob(decided) ? decided : undefined, { words: review.limitationWords, asking: approvable && !!approval.question });
  const earlierChange = waiting && waiting.id !== job?.id ? waiting : undefined;
  const outcome = !review.answering && outcomeSentence(thread, job);
  // Why a run ended comes before what to do about it. Who approved a result comes after the result.
  const nextStep = stoppedHere && stoppedNextStep(open, canStartAgain, canClose, thread.failure);
  const reasonFirst = !!stoppedHere || key === 'failed' || key === 'needs_you';
  const said = outcome && <p className="outcome-sentence" data-message="note">{outcome}</p>;
  const finished = job?.status === 'succeeded' && !!job.specification && !pendingAnswer ? job : undefined;
  const [panel, setPanel] = useState<'save' | 'checks'>();
  const row = useRef<HTMLDivElement>(null);
  function closePanel() {
    setPanel(undefined);
    row.current?.querySelector<HTMLElement>('.close-options > button')?.focus();
  }
  const offer = operator && job && !job.awaiting_answer ? pullRequestOffer(job, cr.gitlab, review.projectSource) : undefined;
  // A choice in the menu puts focus back on its button first, so the form opens after that and takes it.
  const show = (name: 'save' | 'checks') => () => { requestAnimationFrame(() => setPanel(name)); };
  const more = [
    finished && <button key="save" type="button" onClick={show('save')}>Save for reuse</button>,
    finished && operator && !isNotebookJob(finished) && (
      <button key="repeat" type="button" onClick={() => repeatOnSchedule(finished.specification!.repository, (threadJobs[0].specification ?? finished.specification!).task)}>Repeat on a schedule</button>
    ),
    operator && decided && offersChecksChoice(decided) && <button key="checks" type="button" onClick={show('checks')}>Tell Factory how to check this project</button>,
    operator && decided && needsCheckSetup(decided) && <CheckSetupLink key="setup" />,
    offer && <a key="github" href="#github">{offer}</a>,
    canClose && (
      <button key="close" type="button" disabled={threadPending} onClick={() => {
        void confirmLayer({ title: 'Close this request?', body: closeHelp, action: 'Close request' })
          .then((ok) => { if (ok) void completeThread(); });
      }}>Close request</button>
    ),
  ].filter(Boolean);
  useAnnounce(firstQueued && 'Sent. Factory will start shortly.');
  return (
    <section className="decision-block" aria-label="Outcome and next action">
      {step && <StepLine step={step} />}
      {session.role === 'submitter' && job?.can_stop && (key === 'working' || key === 'queued' || threadStopping) && (job.status === 'queued' || job.status === 'running') && !job.interrupted && (
        <StopRequest
          key={job.id}
          job={job}
          notebook={isNotebookRepository(threadRepository) || isNotebookJob(job)}
          busy={threadPending}
          cancel={cancel}
          readStatus={readStatus}
          sendInstruction={(text, key) => review.sendComment(text, key, job.id, true)}
          refresh={() => inspectThread(thread.id)}
        />
      )}
      {reasonFirst && said}
      {nextStep && <p className="check-next">{nextStep}</p>}
      {approvable && approval.question}
      <div className="decision-actions" ref={row}>
        {/* The mark is drawn before Approve, but the keyboard still reaches Approve first. */}
        {approvable && approval.button}
        {checks.mark}
        {earlierChange?.pull_request && <ResultLinks job={earlierChange} secondary lands={!!approval.button} />}
        {saved?.status === 'succeeded' && !isNotebookJob(saved) && <FolderAction key={'folder-' + saved.id} job={saved} review={review} />}
        {job && job.status !== 'succeeded' && <FolderAction key={'ended-' + job.id} job={job} review={review} />}
        {canStartAgain && (
          <StartAgain
            key={job.id}
            busy={threadPending}
            secondary={approvable}
            start={() => sendFollowup({ repository: threadRepository, task: job.specification!.task })}
          />
        )}
        {job?.status === 'succeeded' && !isNotebookJob(job) && <ResultLinks job={job} secondary={pendingAnswer || approvable || !open} lands={approvable && !earlierChange && !!approval.button} />}
        {askCheck && !approval.question && <AskForCheck review={review} secondary />}
        {!reasonFirst && said}
        {!!more.length && <MoreMenu>{more}</MoreMenu>}
      </div>
      {(approvable || saved?.folder_result?.approval_error) && approval.error}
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
      {earlierChange && approval.shown && <EarlierChangeNote job={earlierChange} />}
      {checks.below}
      {earlierChange && <ChangedFiles job={earlierChange} notes={noteScope(review, earlierChange)} />}
      {threadStopping && <p className="muted">You can add more once the agent has stopped.</p>}
    </section>
  );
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
    !job.awaiting_answer
  );
}
const noteScope = ({ thread, threadJobs, threadReadOnly }: OwnerProps, job: Job): NoteScope =>
  ({ threadID: thread.id, jobID: job.id, canAdd: canSendBack(thread, threadJobs, threadReadOnly) });
function Attempt({ review, job, index }: { review: OwnerProps; job: Job; index: number }) {
  const { threadJobs, thread, session, threadPending, completeThread, ticketChanged } = review;
  const earlier = index < threadJobs.length - 1;
  const showNotebookReview = isNotebookJob(job) && job.status === 'succeeded' && !!job.changes?.length && !!job.specification;
  // The run the page decides shows its checks beside the decision.
  const decided = (approvalJob(thread, threadJobs) ?? (answerPending(thread) ? undefined : threadJobs.at(-1)))?.id === job.id;
  return (
    <>
      {earlier && (
        <>
          <strong>{index === 0 ? 'First request' : 'Follow-up request ' + index}</strong>
          <div className="attempt-context">
            <StatusChip status={jobStatus(job)} className="status"/>
            <TrustLine job={job}/>
          </div>
          {job.interrupted && <p className="interrupted-note">{interruptedWords}</p>}
          {job.failure_reason && <p>{job.failure_reason}</p>}
        </>
      )}
      {!decided && !isNotebookJob(job) && <RunLine job={earlier ? job : { ...job, pull_request: undefined, download: false }} words={review.limitationWords} />}
      {showNotebookReview && job.specification && (
        <NotebookReview name={job.specification.repository} jobID={job.id} csrf={session.csrf || ''} level={3} threadID={thread.id} onUpdate={() => ticketChanged(thread.id)}
          keptAction={['review', 'failed', 'stopped'].includes(requestStatus(thread).key) && <button type="button" disabled={threadPending} onClick={() => void completeThread()}>Complete</button>} />
      )}
      {!isNotebookJob(job) && <ChangedFiles job={job} notes={earlier ? undefined : noteScope(review, job)} />}
    </>
  );
}
function EarlierAttempts(review: OwnerProps) {
  const { threadJobs } = review;
  if (threadJobs.length < 2) return null;
  return (
    <details className="earlier-attempts">
      <summary>Earlier attempts</summary>
      {threadJobs.slice(0, -1).map((row, index) => (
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
                  {index === 0 ? 'First request' : 'Follow-up request ' + index} ·{' '}
                  {isNotebookJob(job)
                    ? 'Notebook: '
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

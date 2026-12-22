import { useNarrowScreen } from './phone-fold';
import { TicketMarks } from './ticket-marks';
import { Fragment, useId, useRef, useState, type Ref } from 'react';
import { IconButton, IconLink } from './icons';
import { useChangeRequest, changeRequest, type PublishingProvider } from './change-request';
import { TrustLine, type RunDetails } from './trust-line';
import { AgentChip, updatedAgo, threadLabel, type CardAction, type Thread } from './thread-card';
import { answerPending, jobStatus, requestStatus, StatusChip, type Status } from './status';
import { ownerLabel } from './thread-owner';
import { assignedAgentLabel, ThreadAssigneePicker, ThreadReviewerPicker, type ThreadAssign } from './assignee-picker';
import { DueSummary, ThreadDueDateControl, type DueFields } from './thread-due-date';
import { ProjectChecksChoice, chosenNoChecksLimitation, noProjectChecksLimitation, noWebPagesLimitation } from './project-checks';
import { SaveAsTemplate } from './request-templates';
import { ThreadGoalControl, type GoalRef } from './goals';
import { NotebookReview, notebookReviewWords } from './notebook-review';
import { isNotebookRepository, notebookChecksSkippedLimitation } from './notebook-api';
import { repositoryLabel } from './repository-field';
import { Discussion, type DiscussionProps } from './discussion';
import { threadAgentLabel, type AgentChoice } from './agent-field';
import { StopRequest } from './stop-request';
import { FolderResultLine, type FolderResult } from './folder-result';
import type { ProjectSource } from './project-source';
import { confirmLayer, MenuButton } from './layer';
import { announce, useAnnounce } from './announcer';

// A Job the server marks interrupted is still recorded as running, but a restart cut it off and Factory does not run it again by itself.
const interruptedWords = 'Factory lost track of this while it was running, for example after a restart, so it did not finish.';
export type Session = {
  provider?: PublishingProvider;
  repositories?: string[];
  folder_projects?: string[];
  agents?: AgentChoice[];
  execution_ready?: boolean;
  password_login?: boolean;
  // account_name is the signed-in person's own shown name, sent only when they can change it.
  account_name?: string;
  must_change_password?: boolean;
  sign_in_off?: boolean;
  sign_in_providers?: string[];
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
  awaiting_answer?: { question: string };
  id: string;
  status: string;
  created_at: string;
  updated_at: string;
  submitted_by?: string;
  worker?: { worker_id: string; boot_id: string };
  progress?: { stage: string; state: string };
  provider?: { repository: string; number: number; url?: string };
  verification?: { checks?: { name: string; outcome: string; detail?: string; description?: string }[]; limitations?: string[] };
};
export const agentNotVerdictLimitation = 'Agent-reported completion is not an independent correctness verdict.';
const stageWords: Record<string, string> = {
  requirements: 'reading your request',
  implement: 'making the change',
  review: 'checking the change',
  document: 'writing up the change',
};
const stateWords: Record<string, string> = { started: 'started', completed: 'done', failed: 'failed' };
// progressLine says where a job stands in plain words. Factory does not watch the agent
// live, so a running job only names a step the Worker recorded, if any. Finished jobs
// need no line: their status already says it.
function progressLine(job: Job) {
  // While a stop is being applied, the stop status is the only progress to show.
  if (job.stopping) return null;
  // An interrupted Job is not being worked on, so it gets no progress line.
  if (job.interrupted) return null;
  if (job.status === 'queued') return job.waiting || 'Waiting to start. Factory will pick this up shortly.';
  if (job.status !== 'running') return null;
  const step = job.recorded_progress;
  const recorded = step ? ` Last recorded step: ${stageWords[step.stage] ?? step.stage}, ${stateWords[step.state] ?? step.state}.` : '';
  return `Factory is working on this now. The result appears here when it finishes.${recorded}`;
}
const checkWords: Record<string, string> = {
  passed: 'passed',
  failed: 'failed',
  not_completed: 'did not finish',
  not_run: 'did not run',
  canceled: 'was canceled',
};
function checkSummary(checks: CheckEvidence[]) {
  if (!checks.length || checks.every((check) => check.outcome === 'not_run')) return 'Checks did not run';
  if (checks.every((check) => check.outcome === 'passed')) return plural(checks.length, 'check') + ' ' + checkWords.passed;
  return ['failed', 'not_run', 'not_completed', 'canceled'].map((outcome) => {
    const count = checks.filter((check) => check.outcome === outcome).length;
    if (!count) return '';
    const words = outcome === 'canceled' && count > 1 ? 'were canceled' : checkWords[outcome];
    return plural(count, 'check') + ' ' + words;
  }).filter(Boolean).join(', ');
}

function RequestTrustLine({ job }: { job: Job }) {
  const outcomes = job.verification?.checks ?? [];
  // A failed run's reason is already on the page, and each check is listed below it.
  const checks = job.failure_reason ? undefined : job.verification && checkSummary(outcomes);
  const failed = outcomes.some((check) => check.outcome === 'failed');
  return <TrustLine job={job} finished={job.status === 'succeeded' && !job.awaiting_answer} checks={checks} failed={failed} />;
}

// Named project checks the Worker detected get plain labels. Generated check names (check-01) become "Project check 1" for everyone; operators also see the command each one ran.
const namedCheckWords: Record<string, string> = {
  tests: 'Project tests',
  lint: 'Project lint check',
  vet: 'Go code check',
  build: 'Project build',
  website: 'Website pages and links',
};
// Leads "How it was checked" with what was verified, so an unchecked result never reads as a pass.
// isNotebookJob is true when the job ran in a notebook. The dashboard matches the job's project against notebook
// names, which works while the job runs. The Worker's limitation is the fallback, and it appears once the job has finished.
const isNotebookJob = (job: Job) =>
  isNotebookRepository(job.specification?.repository ?? '') || !!job.verification?.limitations?.includes(notebookChecksSkippedLimitation);
function checkVerdict(job: Job): { text: string; tone: string } {
  if (isUnfinishedJob(job)) {
    // A check can run and fail before the attempt stops; saying "not checked" then would contradict the failed check listed below.
    if (job.verification?.checks?.some((check) => check.outcome === 'failed')) return { text: 'This work did not finish, and a check failed.', tone: 'stopped' };
    return { text: 'This work was not checked.', tone: 'stopped' };
  }
  if (job.status !== 'succeeded') return { text: `Result: ${jobStatus(job).word}.`, tone: '' };
  // A notebook has no checks to pass or fail, so the code-check wording does not apply to it.
  if (isNotebookJob(job)) return { text: notebookReviewWords, tone: 'notebook' };
  const checks = job.verification?.checks ?? [];
  // A deliberate choice is not a warning: the owner decided Factory should not run checks here.
  if (!checks.length && job.verification?.limitations?.includes(chosenNoChecksLimitation))
    return { text: 'Finished. You chose to check this project yourself, so Factory ran no checks.', tone: 'chosen' };
  if (!checks.length) return { text: 'Finished, but not checked: no tests or checks ran.', tone: 'unchecked' };
  if (checks.every((check) => check.outcome === 'passed')) return { text: '', tone: 'checked' };
  return { text: 'Finished, but not every check passed. Look at the problem below before you use this.', tone: 'unchecked' };
}
function CheckHeadline({ job }: { job: Job }) {
  const { text, tone } = checkVerdict(job);
  return text && !job.failure_reason ? <p className={`check-headline ${tone}`}>{text}</p> : null;
}
// uncheckedNextStep turns "not checked" into one thing the owner can do now.
function uncheckedNextStep(job: Job, canAskForCheck: boolean, noun: string) {
  const look = job.pull_request
    ? `Open the ${noun} and read the changes before you merge it.`
    : job.changes?.length
      ? 'Read the changes under "What changed" below and confirm they do what you asked.'
      : 'Look at the project and confirm the work is there.';
  return `${look} ${canAskForCheck ? 'If you are unsure, ask Factory to check this work.' : 'If something looks wrong, send a follow-up.'}`;
}
// stoppedNextStep gives a failed, stopped or interrupted request one thing the owner can do now. It only points at Send back when that box is on the page, and at Start again when that button is.
function stoppedNextStep(canContinue: boolean, canStartAgain: boolean, canClose: boolean, failure?: string) {
  if (!canContinue) return 'This request is closed, so start a new request to try again.';
  if (failure === 'no_changes') return `Add details in a comment and send it back${canClose ? ', or close the request' : ''}.`;
  if (failure === 'unknown') return 'The admin can find more in the log of Factory’s helper on the server.';
  if (failure === 'publish') return 'Check whether the changes were published before you try again.';
  if (failure === 'service' || failure === 'sandbox' || failure === 'start') return 'The admin should check the AI service settings before you try again.';
  if (failure === 'workspace') return 'The admin should check this project in Settings before you try again.';
  return canStartAgain ? 'Start again to retry, or send back with new instructions.' : 'Send back with new instructions.';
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
const shownLimitations = (job: Job, done: boolean) =>
  (job.verification?.limitations ?? []).filter(
    (limitation) =>
      !(isNotebookJob(job) && limitation === notebookChecksSkippedLimitation) &&
      !(limitation === agentNotVerdictLimitation && (done || job.status !== 'succeeded' || job.pull_request?.review?.state === 'approved' || job.pull_request?.review?.state === 'merged')),
  );
// The fixed follow-up sent by "Ask Factory to check this work". Plain words, so the owner can read what was asked.
export const checkRequestTask =
  'Add a test that proves this change works, or run the test that already covers it. Report what the test showed in your reply.';
const checkLabel = (name: string) => namedCheckWords[name] ?? (/^check-\d+$/.test(name) ? `Project check ${Number(name.slice(6))}` : name);
// The server sends a check's description (the command it ran) only to operators, so it is shown only when present.
type CheckEvidence = { name: string; outcome: string; description?: string };
const checkCommand = (check: CheckEvidence) => (/^check-\d+$/.test(check.name) ? check.description : undefined);
// A request review leads each check with plain words; an operator's commands wait in CheckCommands.
// The operator's job detail page keeps the command on the line.
export const checkSentence = (check: CheckEvidence, detailPage: boolean) => {
  const outcome = checkWords[check.outcome] ?? check.outcome;
  const command = detailPage ? checkCommand(check) : undefined;
  if (command)
    return (
      <>
        Ran <code>{command}</code>: {outcome}
      </>
    );
  return (
    <>
      {checkLabel(check.name)}
      {detailPage ? ': ' : ' '}
      {outcome}
      {detailPage ? '' : '.'}
    </>
  );
};
function CheckCommands({ checks }: { checks?: CheckEvidence[] }) {
  const ran = (checks ?? []).filter((check) => checkCommand(check));
  if (!ran.length) return null;
  return (
    <details className="check-commands">
      <summary>Show the commands these checks ran</summary>
      <ul>
        {ran.map((check) => (
          <li key={check.name}>
            {checkLabel(check.name)}: <code>{checkCommand(check)}</code>
          </li>
        ))}
      </ul>
    </details>
  );
}
type ChangedFile = { path: string; added: number; deleted: number; binary?: boolean; preview?: string; preview_truncated?: boolean };
// The first few files open by default so the change itself is visible without a click.
const openPreviews = 3;

function FileSummary({ file }: { file: ChangedFile }) {
  return (
    <>
      <code>{file.path}</code>{' '}
      <span className="muted">
        {file.binary ? (
          'binary file'
        ) : (
          <>
            <span className="added">+{file.added}</span> <span className="deleted">−{file.deleted}</span>
          </>
        )}
      </span>
    </>
  );
}

// DiffPreview shows the recorded diff lines. Each "@@" header becomes "Starting at line N", and
// the + and − signs stay so the meaning does not depend on colour alone.
function DiffPreview({ file }: { file: ChangedFile }) {
  const lines = (file.preview ?? '').replace(/\n$/, '').split('\n');
  return (
    <div className="diff-preview" role="group" aria-label={`Change to ${file.path}`}>
      {lines.map((line, index) => {
        const hunk = /^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
        if (hunk)
          return (
            <div key={index} className="diff-hunk">
              Starting at line {Math.max(1, Number(hunk[1]))}
            </div>
          );
        // Git's "\ No newline at end of file" marker; other text after "\" is kept as sent.
        if (line.startsWith('\\'))
          return (
            <div key={index} className="diff-hunk">
              {line === '\\ No newline at end of file' ? 'The file has no line break at the end.' : line.slice(1).trim()}
            </div>
          );
        const kind = line.startsWith('+') ? 'diff-added' : line.startsWith('-') ? 'diff-deleted' : 'diff-context';
        const sign = kind === 'diff-added' ? '+' : kind === 'diff-deleted' ? '−' : ' ';
        return (
          <div key={index} className={`diff-line ${kind}`}>
            <span className="diff-sign" aria-hidden="true">
              {sign}
            </span>
            <span className="diff-text">
              <span className="visually-hidden">{kind === 'diff-added' ? 'Added: ' : kind === 'diff-deleted' ? 'Removed: ' : ''}</span>
              {line.slice(1) || ' '}
            </span>
          </div>
        );
      })}
      {file.preview_truncated && <div className="diff-hunk">The rest of this file's change is not shown here.</div>}
    </div>
  );
}

export const plural = (count: number, word: string) => `${count} ${word}${count === 1 ? '' : 's'}`;
// changeSentence says what the recorded counts mean in plain words, so the change reads without the +/- signs.
function changeSentence(files: ChangedFile[], truncated?: boolean) {
  function action(file: ChangedFile) {
    if (file.binary) return 'changed the binary file';
    if (file.added && file.deleted)
      return `added ${plural(file.added, 'line')} and removed ${plural(file.deleted, 'line')} from`;
    if (file.added) return `added ${plural(file.added, 'line')} to`;
    if (file.deleted) return `removed ${plural(file.deleted, 'line')} from`;
    return 'changed';
  }
  return <>
    {truncated ? 'Changed at least' : 'Changed'} {plural(files.length, 'file')}:{' '}
    {files.map((file, index) => (
      <Fragment key={file.path}>
        {index > 0 && ' '}{action(file)}{' '}
        {file.path.split('/').map((part, i, parts) => (
          // The comma or closing full stop stays inside the last part, so it never wraps onto a line of its own.
          <span className="path-part" key={i}>{part}{i < parts.length - 1 ? '/' : index < files.length - 1 ? ',' : '.'}</span>
        ))}
      </Fragment>
    ))}
  </>;
}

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

// NoPullRequestNote says why a finished change has no pull request, and the next step this viewer can take.
// Only the operator is offered Connect GitHub, and only where GitHub could give a pull request.
function NoPullRequestNote({
  job,
  teammate,
  operator,
  source,
}: {
  job: Job;
  teammate: boolean;
  operator: boolean;
  source?: ProjectSource;
}) {
  const cr = useChangeRequest();
  if (teammate) return <p className="delivery-note">No {cr.noun} was opened for this project.</p>;
  const download = job.download ? ' Download the changed files to copy them into your project; the download explains how.' : '';
  const followUp = ' Follow-ups you send in this request build on this change.';
  if (job.folder_result)
    return (
      <p className="delivery-note">
        No {cr.noun} was opened, because this project is in your projects folder.
        {followUp}
      </p>
    );
  const link = linkURLOf(job, source);
  if (link !== undefined) {
    const offer = !cr.gitlab && operator && source?.github !== 'unavailable' && hostOf(link) === 'github.com';
    const words =
      source?.github === 'connected'
        ? 'Add this repository in GitHub to get pull requests next time'
        : 'Connect GitHub to get pull requests next time';
    return (
      <p className="delivery-note">
        No {cr.noun} was opened, because this project is a public link{cr.gitlab ? '' : ', not a GitHub project'}.{download}
        {offer && (
          <>
            {' '}
            <a href="#github">{words}</a>.
          </>
        )}
        {followUp}
      </p>
    );
  }
  const offer = !cr.gitlab && operator && source?.github === 'not_connected';
  return (
    <p className="delivery-note">
      {offer ? 'No pull request was opened, because GitHub is not connected to Factory.' : `No ${cr.noun} was opened for this project.`}
      {download}
      {offer && (
        <>
          {' '}
          <a href="#github">Connect GitHub to get pull requests next time</a>.
        </>
      )}
      {followUp}
    </p>
  );
}

// isUnfinishedJob is true for a failed or stopped Job: its work is partial and was not checked.
function isUnfinishedJob(job: Job) {
  return job.status === 'failed' || job.status === 'canceled';
}

// htmlPreviewable is true for a changed text web page, the only kind of change the owner can preview as a page.
const htmlPreviewable = (file: ChangedFile) => !file.binary && /\.html?$/i.test(file.path);
const htmlPreviewNote =
  'Preview of the changed page. Scripts are off, and nothing loads from other files or websites, so some pictures or styles may not show.';
// htmlPreviewPolicy blocks every request the page could make, except inline styles and data: pictures and fonts. Browsers intersect policies, so the page cannot loosen it. The doctype comes first so the page still renders in standards mode.
const htmlPreviewPolicy =
  '<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src \'none\'; style-src \'unsafe-inline\'; img-src data:; font-src data:">';
type HtmlPreviewState = { status: 'closed' } | { status: 'loading' } | { status: 'ready'; html: string } | { status: 'failed' };

// HtmlPreview shows a changed web page the way it will look. The page is loaded into an empty sandbox, so its scripts never run and it cannot reach Factory.
// Close returns focus to the Preview button, which stays in place while the panel is open.
function HtmlPreview({ jobID, file }: { jobID: string; file: ChangedFile }) {
  const [state, setState] = useState<HtmlPreviewState>({ status: 'closed' });
  const previewButton = useRef<HTMLButtonElement>(null);
  const attempt = useRef(0);
  const panelID = `html-preview-${useId()}`;
  const open = state.status !== 'closed';
  async function openPreview() {
    const current = ++attempt.current;
    setState({ status: 'loading' });
    try {
      const response = await fetch(`/ui/api/v1/jobs/${encodeURIComponent(jobID)}/files?path=${encodeURIComponent(file.path)}`, {
        credentials: 'same-origin',
        cache: 'no-store',
      });
      if (!response.ok) throw new Error(`Request failed (${response.status}).`);
      const html = await response.text();
      if (current === attempt.current) setState({ status: 'ready', html });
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
            <iframe className="html-preview-frame" sandbox="" srcDoc={htmlPreviewPolicy + state.html} title={`Preview of ${file.path}`} />
          )}
          <p>
            <IconButton icon="close" label="Close preview" onClick={close} />
          </p>
        </section>
      )}
    </div>
  );
}
function ReviewLine({ review }: { review: PullRequestReview }) {
  const { state, by, at } = review;
  const actor = review.factory_by ? ' by ' + review.factory_by : by ? ' by @' + by : '';
  const when = at && new Date(at);
  const time = when && <>, <time dateTime={at} title={when.toLocaleString()}>{updatedAgo(when).toLowerCase()}</time></>;
  switch (state) {
    case 'waiting': return <>Waiting for your review on GitHub.</>;
    case 'approved': return <>Approved{actor} on GitHub{time}.</>;
    case 'changes_requested': return <>Changes requested{actor} on GitHub.</>;
    case 'merged': return <span className="merged">Merged{actor}{time}.</span>;
    case 'closed': return <>Pull request closed without merging.</>;
  }
}

function ResultLinks({ job, secondary = false, teammate = false }: { job: Job; secondary?: boolean; teammate?: boolean }) {
  const state = !teammate && job.pull_request?.review?.state;
  const needsReview = state === 'waiting' || state === 'changes_requested';
  const cr = useChangeRequest();
  return (
    <>
      {job.pull_request && /^https:\/\//.test(job.pull_request.url) && (
        <a className={secondary ? 'pr-link secondary' : 'pr-link'} href={job.pull_request.url} target="_blank" rel="noreferrer noopener">
          {needsReview ? `Review on GitHub (#${job.pull_request.number})` : cr.open(job.pull_request.number)}
        </a>
      )}
      {job.download && (secondary || job.pull_request || job.folder_result ? (
        <IconLink icon="download" label="Download the changed files (.zip)" className="download-link secondary"
          href={`/ui/api/v1/jobs/${encodeURIComponent(job.id)}/download`} download />
      ) : (
        <a className="download-link" href={`/ui/api/v1/jobs/${encodeURIComponent(job.id)}/download`} download>
          Download the changed files (.zip)
        </a>
      ))}
    </>
  );
}
// teammate is true on a request a teammate made: the follow-up hint is the owner's to read, so it is left out.
function ChangedFiles({
  job,
  teammate = false,
  operator = false,
  source,
  promoted = false,
}: {
  job: Job;
  teammate?: boolean;
  operator?: boolean;
  source?: ProjectSource;
  promoted?: boolean;
}) {
  if (!job.changes?.length && (promoted || (!job.pull_request && !job.download))) return null;
  const previews = job.changes?.some((file) => file.preview);
  const list = (
    <>
      <h3>What changed</h3>
      {!promoted && <ResultLinks job={job} secondary={!teammate || !!job.pull_request?.can_merge} teammate={teammate} />}
      {/* With GitHub connected, a Job succeeds only once its pull request is published, so a succeeded Job with changes and no pull request ran without GitHub. */}
      {job.status === 'succeeded' && !job.pull_request && !!job.changes?.length && !isNotebookJob(job) && (
        <NoPullRequestNote job={job} teammate={teammate} operator={operator} source={source} />
      )}
      {!!job.changes?.length && <p className="change-summary">{changeSentence(job.changes, job.changes_truncated)}</p>}
      {previews && <p className="muted diff-intro">Green lines (+) were added; red lines (−) were removed.</p>}
      {!!job.changes?.length && (
        <ul className="changed-files">
          {job.changes.map((file, index) => (
            <li key={file.path}>
              {file.preview ? (
                <details open={index < openPreviews}>
                  <summary>
                    <FileSummary file={file} />
                  </summary>
                  <DiffPreview file={file} />
                </details>
              ) : (
                <FileSummary file={file} />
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

function acceptanceNote(job: Job) {
  if (job.download) return 'Approve marks this as done. Your files stay as they are.';
  if (job.changes?.length) return 'Approve marks this as done without changing your files.';
  return job.specification ? 'Approve marks this answer as done.' : 'Approve marks this result as done.';
}

function useApprove(approve: () => Promise<ApproveOutcome>, job?: Job, latestID = '') {
  const folder = job?.folder_result;
  const [busy, setBusy] = useState(false);
  // A refusal belongs to the latest run it was given for, so a newer run starts without it.
  const [answer, setRefusal] = useState<{ latestID: string; code: string; message: string } | null>(null);
  const refusal = answer?.latestID === latestID ? answer : null;
  const sending = useRef(false);
  async function press() {
    if (sending.current || folder?.applying) return;
    sending.current = true; setBusy(true); setRefusal(null);
    try {
      const outcome = await approve();
      if (!outcome.ok) { setRefusal({ ...outcome, latestID }); announce(outcome.message, 'assertive'); }
    } finally { sending.current = false; setBusy(false); }
  }
  const shown = !refusal || !approveGone.includes(refusal.code);
  const button = shown && (
    <button type="button" className="approve-button" aria-disabled={busy || folder?.applying || undefined} onClick={() => void press()}>
      {folder?.applying || (busy && folder) ? 'Applying…' : busy ? (job?.can_accept ? 'Approving…' : 'Merging…') : 'Approve'}
    </button>
  );
  const message = refusal?.message || folder?.approval_error;
  useAnnounce(folder?.approval_error, 'assertive');
  const error = message && <p className="approve-error" data-message="error">{message}</p>;
  return { button, error };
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
function OwnerApprove({ approve, job, latestID }: { approve: () => Promise<ApproveOutcome>; job: Job; latestID?: string }) {
  const { button, error } = useApprove(approve, job, latestID);
  return (
    <section className="decision-block" aria-label="Outcome and next action">
      {button && <div className="decision-actions">{button}</div>}
      {error}
      {button && job.can_accept && <p className="outcome-sentence approve-note">{acceptanceNote(job)}</p>}
      {button && job.id !== latestID && <EarlierChangeNote job={job} />}
    </section>
  );
}

// The server supplies a fixed failure reason. Never derive one from a reply or diagnostics.
function outcomeSentence(thread: Thread, job: Job | undefined, provider?: PublishingProvider) {
  const { key } = requestStatus(thread);
  // Finishing a request does not hide how its last run ended.
  const ended = key === 'done' && job?.status !== 'succeeded';
  if (job?.interrupted && (key === 'needs_you' || ended)) return interruptedWords;
  if (key === 'needs_you') {
    return answerPending(thread) ? 'Waiting for your answer.' : 'This request needs attention.';
  }
  if (key === 'failed' || (ended && (job?.status === 'failed' || thread.outcome === 'failed'))) {
    const reason = thread.failure_reason?.trim();
    return reason ? reason + (/[.!?]$/.test(reason) ? '' : '.') : 'Factory could not finish this request.';
  }
  if (key === 'stopped' && job?.stopping) return 'Waiting for the agent to stop.';
  if (key === 'queued' && job) return progressLine(job);
  if (key !== 'review' && key !== 'done') return null;
  if (job?.status === 'succeeded') {
    if (job.pull_request?.review) return <ReviewLine review={job.pull_request.review} />;
    if (job.pull_request) return changeRequest(provider).label(job.pull_request.number) + ' is open.';
    if (job.folder_result) return 'Changes saved in your projects folder.';
    if (job.download) return 'Ready to download as a zip.';
    if (key === 'done') return 'Finished.';
  }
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

// TeammateJobs shows a teammate's request: the pull request, What changed and the checks. It shows no reply, question, agent, progress or controls.
function TeammateJobs({ jobs, status }: { jobs: Job[]; status: Status }) {
  return (
    <>
      <p className="teammate-callout" role="note"><strong>Read only.</strong> You can comment, but only the submitter can send work back.</p>
      {jobs.map((job, index) => (
        <article className="thread-job teammate-job" data-status={job.status} key={job.id}>
          <strong>{index === 0 ? 'First request' : `Follow-up request ${index}`}</strong>
          {index < jobs.length - 1 && job.failure_reason && <p>{job.failure_reason}</p>}
          {(index < jobs.length - 1 || jobStatus(job).key !== status.key) && <StatusChip status={jobStatus(job)} className="status"/>}
          {job.interrupted && <p className="interrupted-note">{interruptedWords}</p>}
          <span className="job-meta">
            Started {date(job.created_at)} · Updated {date(job.updated_at)}
          </span>
          {job.verification && (!job.failure_reason || !!job.verification.checks?.length) && (
            <div className="safe-outcome">
              <h3>How it was checked</h3>
              <CheckHeadline job={job} />
              {job.verification.checks?.map((check) => (
                <Fragment key={check.name}>
                  <p>{checkSentence(check, false)}</p>
                  {check.detail && <p className="check-detail">{check.detail}</p>}
                </Fragment>
              ))}
              <CheckCommands checks={job.verification.checks} />
            </div>
          )}
          {job.folder_result && !isNotebookJob(job) && !isUnfinishedJob(job) && (
            <FolderResultLine jobID={job.id} result={job.folder_result} operator={false} csrf="" refresh={() => undefined} />
          )}
          <ChangedFiles job={{ ...job, download: false }} teammate />
        </article>
      ))}
    </>
  );
}

export function RequestReview(props: ReviewProps) {
  const { thread, threadJobs, threadReadOnly, session, threadGoal, threadHeading, assign, applyDueDate } = props;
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
  const answering = !threadReadOnly && answerPending(thread) && !!latest?.awaiting_answer && session.role === 'submitter';
  const todo = !threadJobs.length && (status.key === 'todo' || status.key === 'done');
  const review = { ...props, threadRepository, answering };
  const narrow = useNarrowScreen();
  const approval = approvalJob(thread, threadJobs);
  const approvalFirst = narrow && !!approval && (!threadReadOnly || thread.owner_mine);
  const metadata = (
    <>
      <div className="request-context">
        <StatusChip as="p" status={status} className="status"/>
        {canAssign && <span className="assignee-field" data-live={working && showingAgent ? 'true' : undefined}>
          <span className="assignee-field-label" aria-hidden="true">Assignee</span>
          <ThreadAssigneePicker id="thread-assignee" thread={thread} assign={assign} runAgent={agent}/>
        </span>}
        {!canAssign && assignee && <AgentChip name={assignee}/>}
        {working && agent && !showingAgent && (
          <span className="agent-byline"><AgentChip name={agent}/></span>
        )}
      </div>
      <TicketMarks thread={thread} assign={assign} canEdit={threadMetaEditable}/>
      {(threadGoal || thread.due_date) && <div className="thread-meta-line">
        {threadGoal && (
          <span>
            Goal:{' '}
            <a className="goal-link" href={'#goal/' + encodeURIComponent(threadGoal.id)}>
              {threadGoal.name}
            </a>
          </span>
        )}
        {threadGoal && thread.due_date && ' · '}
        {thread.due_date && <>Due date: <DueSummary due={thread.due_date} done={status.key === 'done'} /></>}
      </div>}
    </>
  );
  return (
    <div className="thread-result">
      <h2 ref={threadHeading} tabIndex={-1} data-current-thread={thread.id}>
        {threadLabel(thread)}
      </h2>
      {!approvalFirst && metadata}
      {threadReadOnly && thread.owner_mine && approval && (
        <OwnerApprove job={approval} latestID={latest?.id} key={latest?.id} approve={props.approveThread} />
      )}
      {threadReadOnly && approvalFirst && metadata}
      {threadReadOnly && !thread.owner_mine && status.key === 'review' && latest?.status === 'succeeded' && !isNotebookJob(latest) && <p className="muted">The person who asked, the owner or an admin can approve.</p>}
      {threadReadOnly && thread.failure && thread.failure_reason && <p className="outcome-sentence">{thread.failure_reason}</p>}
      {threadReadOnly ? <TeammateJobs jobs={threadJobs} status={status} /> : todo ? <TodoTicket review={props}/> : (
        <article className="thread-job current-attempt" data-status={latest?.status}>
          <Decision review={review} job={latest} />
          {approvalFirst && metadata}
          {!answering && latest && <Attempt key={latest.id} job={latest} review={review} index={threadJobs.length - 1} />}
        </article>
      )}
      <Discussion {...props} />
      {!threadReadOnly && !todo && !answering && <OwnerOptions {...review} />}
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
              ? 'Notebook: ' + threadRepository
              : 'Project: ' + repositoryLabel(threadRepository, session.folder_projects ?? [])}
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
        {!threadReadOnly && !todo && <>
          <p className="job-meta">
            Request <code>{thread.id}</code>
          </p>
          {threadJobs.map((job, index) => (
            <div key={job.id}>
              <strong>{index === 0 ? 'First request' : 'Follow-up request ' + index}</strong>
              <p className="job-meta">
                Started {date(job.created_at)} · Updated {date(job.updated_at)}
              </p>
              <p className="job-meta">
                <span className="job-id">ID {job.id}</span>
              </p>
            </div>
          ))}
        </>}
        {answering && <OwnerOptions {...review} />}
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
      <section className="decision-block" aria-label="Ticket">
        {text ? <p className="specification-text ticket-task">{text}</p> : !thread.task && <p className="muted">No description.</p>}
        {requestStatus(thread).key === 'todo' && <div className="decision-actions">
          <button type="button" disabled={threadPending} onClick={() => void completeThread()}>Complete</button>
        </div>}
      </section>
    </article>
  );
}

type OwnerProps = ReviewProps & { threadRepository: string; answering: boolean };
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
  } = review;
  const { key } = requestStatus(thread);
  const open = key !== 'done';
  // The change saved in the projects folder, which may come from an earlier run.
  const saved = threadJobs.find((row) => row.folder_result) ?? job;
  const canClose = session.role === 'operator' && open && !saved?.folder_result?.applying;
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
  const approval = useApprove(review.approveThread, waiting ?? saved, job?.id);
  const earlierChange = waiting && waiting.id !== job?.id ? waiting : undefined;
  // Where Approve works here, "Waiting for your review on GitHub" is untrue, and a refusal says what to do instead.
  const approveHere = approvable && job?.pull_request?.review?.state === 'waiting';
  const outcome = !review.answering && !firstQueued && !approveHere && (
    approvable && job?.can_accept ? approval.button && acceptanceNote(job) : outcomeSentence(thread, job, session.provider)
  );
  useAnnounce(firstQueued && 'Sent. Factory will start shortly.');
  return (
    <section className="decision-block" aria-label="Outcome and next action">
      {firstQueued && (
        <p className="notice success" data-message="note">
          Sent. Factory will start shortly; progress shows here.
        </p>
      )}
      {step && (
        <p className="muted">
          Last recorded step: {stageWords[step.stage] ?? step.stage}, {stateWords[step.state] ?? step.state}.
        </p>
      )}
      {job && (
        <>
          {session.role === 'submitter' && (key === 'working' || key === 'queued' || threadStopping) && (job.status === 'queued' || job.status === 'running') && !job.interrupted && (
            <StopRequest
              key={job.id}
              job={job}
              notebook={isNotebookRepository(threadRepository) || isNotebookJob(job)}
              busy={threadPending}
              cancel={cancel}
              readStatus={readStatus}
              sendFollowup={(text, notice) => sendFollowup({ repository: threadRepository, task: text }, notice)}
              refresh={() => inspectThread(thread.id)}
            />
          )}
        </>
      )}
      <div className="decision-actions" data-finished={job?.status === 'succeeded'}>
        {approvable && approval.button}
        {earlierChange?.pull_request && <ResultLinks job={earlierChange} secondary />}
        {canStartAgain && (
          <StartAgain
            key={job.id}
            busy={threadPending}
            secondary={approvable}
            start={() => sendFollowup({ repository: threadRepository, task: job.specification!.task })}
          />
        )}
        {job?.status === 'succeeded' && !isNotebookJob(job) && <ResultLinks job={job} secondary={pendingAnswer || approvable || !open} />}

        {canClose && (
          <MenuButton label="More actions" className="close-options" menuClassName="close-options-menu">
            <button type="button" className="secondary" disabled={threadPending} onClick={() => {
              void confirmLayer({ title: 'Close this request?', body: closeHelp, action: 'Close request' })
                .then((ok) => { if (ok) void completeThread(); });
            }}>
              Close request
            </button>
          </MenuButton>
        )}
      </div>
      {(approvable || saved?.folder_result?.approval_error) && approval.error}
      {saved?.status === 'succeeded' && !isNotebookJob(saved) && <FolderAction key={'folder-' + saved.id} job={saved} review={review} />}
      {outcome && <p className={`outcome-sentence${approvable && job?.can_accept ? ' approve-note' : ''}`} data-message="note">{outcome}</p>}
      {stoppedHere && <p className="check-next">{stoppedNextStep(open, canStartAgain, canClose, thread.failure)}</p>}
      {earlierChange && approval.button && <EarlierChangeNote job={earlierChange} />}
      {earlierChange && <ChangedFiles job={earlierChange} operator={session.role === 'operator'} source={review.projectSource} promoted />}
      {threadStopping && <p className="muted">You can send new instructions once the request has stopped.</p>}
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
function Attempt({ review, job, index }: { review: OwnerProps; job: Job; index: number }) {
  const { threadJobs, thread, threadRepository, threadPending, sendFollowup, session, projectSource } = review;
  const cr = useChangeRequest();
  const earlier = index < threadJobs.length - 1;
  const showNotebookReview = isNotebookJob(job) && job.status === 'succeeded' && !!job.changes?.length && !!job.specification;
  // Factory does not offer to check a change in the projects folder again.
  const inFolder = !!job.folder_result || (session.folder_projects ?? []).includes(threadRepository);
  const askForCheck =
    !earlier &&
    !inFolder &&
    requestStatus(thread).key === 'review' &&
    !!threadRepository &&
    job.status === 'succeeded' &&
    checkVerdict(job).tone === 'unchecked' &&
    !job.awaiting_answer;
  return (
    <>
      {earlier && (
        <>
          <strong>{index === 0 ? 'First request' : 'Follow-up request ' + index}</strong>
          <StatusChip status={jobStatus(job)} className="status"/>
          {job.interrupted && <p className="interrupted-note">{interruptedWords}</p>}
          {job.failure_reason && <p>{job.failure_reason}</p>}
          {progressLine(job) && <p className="muted">{progressLine(job)}</p>}
        </>
      )}

      {!showNotebookReview && (earlier || job.status === 'succeeded' || isUnfinishedJob(job)) && <RequestTrustLine job={job} />}

      {job.verification && !isNotebookJob(job) && (!job.failure_reason || !!job.verification.checks?.length || shownLimitations(job, requestStatus(thread).key === 'done').length > 0) && (
        <div className="safe-outcome">
          <h3>How it was checked</h3>
          <CheckHeadline job={job} />
          {job.verification.checks?.map((check) => (
            <Fragment key={check.name}>
              <p>{checkSentence(check, false)}</p>
              {check.detail && <p className="check-detail">{check.detail}</p>}
            </Fragment>
          ))}
          <CheckCommands checks={job.verification.checks} />
          {shownLimitations(job, requestStatus(thread).key === 'done').map((limitation) => (
            <p className="muted" key={limitation}>
              {review.limitationWords[limitation] ?? limitation}
            </p>
          ))}
          {job.status === 'succeeded' && checkVerdict(job).tone === 'unchecked' && !job.awaiting_answer && (
            <p className="check-next">
              <strong>What to do next:</strong> {uncheckedNextStep(job, askForCheck, cr.noun)}
            </p>
          )}
        </div>
      )}
      {askForCheck && (
        <p>
          <button
            className="secondary"
            type="button"
            disabled={threadPending}
            onClick={() => void sendFollowup({ repository: threadRepository, task: checkRequestTask })}
          >
            Ask Factory to check this work
          </button>
        </p>
      )}
      {session.role === 'operator' &&
        job.status === 'succeeded' &&
        !!job.specification &&
        checkVerdict(job).tone === 'unchecked' &&
        !job.verification?.checks?.length &&
        !!job.verification?.limitations?.some(
          (limitation) => limitation === noProjectChecksLimitation || limitation === noWebPagesLimitation,
        ) && <ProjectChecksChoice project={job.specification.repository} csrf={session.csrf || ''} />}
      {showNotebookReview && job.specification && (
        <NotebookReview name={job.specification.repository} jobID={job.id} csrf={session.csrf || ''} level={3} threadID={thread.id} />
      )}
      {!earlier && job.status !== 'succeeded' && <FolderAction job={job} review={review} />}
      {!isNotebookJob(job) && (
        <ChangedFiles
          job={job}
          operator={session.role === 'operator'}
          source={projectSource}
          promoted={!earlier && job.status === 'succeeded'}
        />
      )}
    </>
  );
}
function OwnerOptions(review: OwnerProps) {
  const { thread, threadJobs, session, repeatOnSchedule } = review;
  const job = threadJobs.at(-1);
  const { key } = requestStatus(thread);
  const waiting = answerPending(thread) || key === 'working' || key === 'queued';
  const folderNames = session.folder_projects ?? [];
  return (
    <>
      {review.answering && job && <Attempt key={job.id} job={job} review={review} index={threadJobs.length - 1} />}
      {threadJobs.length > 1 && (
        <details className="earlier-attempts">
          <summary>Earlier attempts</summary>
          {threadJobs.slice(0, -1).map((row, index) => (
            <article key={row.id} className="thread-job" data-status={row.status}>
              <Attempt job={row} review={review} index={index} />
            </article>
          ))}
        </details>
      )}
      {threadJobs.some((row) => row.specification) && (
        <details className="submitted-specification" open={!!waiting}>
          <summary>What you asked</summary>
          {threadJobs.map(
            (job, index) =>
              job.specification && (
                <div key={job.id}>
                  {threadJobs.length > 1 && (
                    <strong>
                      {index === 0 ? 'First request' : 'Follow-up request ' + index} ·{' '}
                      {isNotebookJob(job)
                        ? 'Notebook: ' + job.specification.repository
                        : 'Project: ' + repositoryLabel(job.specification.repository, folderNames)}
                    </strong>
                  )}
                  <p className="specification-text">{job.specification.task}</p>
                </div>
              ),
          )}
        </details>
      )}
      {job && (
        <Fragment key={job.id}>
          {(session.role === 'submitter' || session.role === 'operator') && job.status === 'succeeded' && job.specification && (
            <SaveAsTemplate
              csrf={session.csrf || ''}
              project={job.specification.repository}
              task={job.specification.task}
              agent={job.requested_agent ?? ''}
              agents={session.agents}
            />
          )}
          {session.role === 'operator' && job.status === 'succeeded' && job.specification && !isNotebookJob(job) && (
            <p className="repeat-schedule">
              <button
                type="button"
                className="secondary"
                onClick={() => repeatOnSchedule(job.specification!.repository, (threadJobs[0].specification ?? job.specification!).task)}
              >
                Repeat on a schedule
              </button>
            </p>
          )}
        </Fragment>
      )}
    </>
  );
}

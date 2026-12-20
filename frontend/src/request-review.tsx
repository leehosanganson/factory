import { Fragment, useId, useRef, useState, type FormEvent, type ReactNode, type Ref } from 'react';
import { Icon, IconButton, IconLink } from './icons';
import { useChangeRequest, changeRequest, type PublishingProvider } from './change-request';
import { TrustLine, type RunDetails } from './trust-line';
import { AgentChip, updatedAgo, threadLabel, type CardAction, type Thread } from './thread-card';
import { jobStatus, requestStatus, StatusChip } from './status';
import { ownerLabel } from './thread-owner';
import { ThreadAssigneePicker, ThreadReviewerPicker, type ThreadAssign } from './assignee-picker';
import { DueSummary, ThreadDueDateControl, type DueFields } from './thread-due-date';
import { ProjectChecksChoice, chosenNoChecksLimitation, noProjectChecksLimitation, noWebPagesLimitation } from './project-checks';
import { SaveAsTemplate } from './request-templates';
import { ThreadGoalControl, type GoalRef } from './goals';
import { NotebookReview, notebookReviewWords } from './notebook-review';
import { isNotebookRepository, notebookChecksSkippedLimitation } from './notebook-api';
import { RepositoryField, repositoryLabel } from './repository-field';
import { Markdown } from './markdown';
import { AgentField, threadAgentLabel, type AgentChoice } from './agent-field';
import { loadAnswer, saveAnswer, saveFollowup } from './draft-storage';
import { StopRequest } from './stop-request';
import { FolderResultLine, type FolderResult } from './folder-result';
import type { ProjectSource } from './project-source';
import { confirmLayer, MenuButton } from './layer';
import { useAnnounce } from './announcer';

// A Job the server marks interrupted is still recorded as running, but a restart cut it off and Factory does not run it again by itself.
const interruptedWords = 'Factory lost track of this while it was running, for example after a restart, so it did not finish.';
export type Session = {
  provider?: PublishingProvider;
  repositories?: string[];
  folder_projects?: string[];
  agents?: AgentChoice[];
  execution_ready?: boolean;
  password_login?: boolean;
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
  at?: string;
};

export type Job = RunDetails & {
  title?: string;
  submitter_name?: string;
  interrupted?: boolean;
  agent_name?: string;
  requested_agent?: string;
  recorded_progress?: { stage: string; state: string };
  specification?: { repository: string; task: string };
  recovery_state?: 'needs_operator' | 'not_needed' | 'unavailable';
  reply?: string;
  reply_truncated?: boolean;
  changes?: ChangedFile[];
  changes_truncated?: boolean;
  pull_request?: { url: string; number: number; review?: PullRequestReview };
  download?: boolean;
  folder_result?: FolderResult;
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
  if (job.status === 'queued') return 'Waiting to start. Factory will pick this up shortly.';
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
  const checks = job.verification && checkSummary(outcomes);
  const failed = outcomes.some((check) => check.outcome === 'failed');
  const passed = outcomes.length > 0 && outcomes.every((check) => check.outcome === 'passed');
  return <TrustLine job={job} checks={checks} failed={failed} passed={passed} />;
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
  return text ? <p className={`check-headline ${tone}`}>{text}</p> : null;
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
function stoppedNextStep(canContinue: boolean, canStartAgain: boolean) {
  if (!canContinue) return 'This request is closed, so start a new request to try again.';
  return canStartAgain ? 'Start again to retry, or send back with new instructions.' : 'Send back with new instructions.';
}
// StartAgain sends a failed, stopped or interrupted request's own task again as a follow-up, so the owner does not retype it.
function StartAgain({ busy, start }: { busy: boolean; start: () => Promise<boolean> }) {
  const [error, setError] = useState('');
  async function click() {
    setError('');
    if (!(await start())) setError('Factory could not send the request again. Try again, or use Send back.');
  }
  useAnnounce(error, 'assertive');
  return (
    <div className="start-again">
      <button type="button" disabled={busy} onClick={() => void click()}>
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
// A finished-by-agent note does not fit a request that did not finish, so it is left out there.
const shownLimitations = (job: Job) =>
  (job.verification?.limitations ?? []).filter(
    (limitation) =>
      !(isNotebookJob(job) && limitation === notebookChecksSkippedLimitation) &&
      !(job.status !== 'succeeded' && limitation === agentNotVerdictLimitation),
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
        {operator
          ? ' Use Apply to project above to copy the change into the project.'
          : ' The operator can apply the change to the project.'}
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
  const actor = by ? ' by @' + by : '';
  const when = at && new Date(at);
  const time = when && <>, <time dateTime={at} title={when.toLocaleString()}>{updatedAgo(when).toLowerCase()}</time></>;
  switch (state) {
    case 'waiting': return <><Icon name="history" />Waiting for your review on GitHub.</>;
    case 'approved': return <><Icon name="checkCircle" />Approved{actor} on GitHub{time}.</>;
    case 'changes_requested': return <><Icon name="reply" />Changes requested{actor} on GitHub.</>;
    case 'merged': return <span className="merged"><Icon name="checkCircle" />Merged{actor}{time}.</span>;
    case 'closed': return <><Icon name="close" />Pull request closed without merging.</>;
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
          <Icon name="external" />{needsReview ? `Review on GitHub (#${job.pull_request.number})` : cr.open(job.pull_request.number)}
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
      {!promoted && <ResultLinks job={job} secondary={!teammate} teammate={teammate} />}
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
// AnswerBox shows the question the agent asked and sends the answer as a normal follow-up. The box clears only after the follow-up is accepted.
function AnswerBox({ threadID, agent, question, busy, send }: { threadID: string; agent: string; question: string; busy: boolean; send: (text: string) => Promise<boolean> }) {
  const [text, setText] = useState(() => loadAnswer(threadID));
  // kept shows when the box opened with an answer typed earlier, for example before the review was closed.
  const [kept] = useState(() => loadAnswer(threadID).trim() !== '');
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const answer = text.trim();
    if (answer && (await send(answer))) {
      setText('');
      saveAnswer(threadID, '');
    }
  }
  return (
    <section className="answer-request" aria-labelledby="answer-request-title">
      <h3 id="answer-request-title"><AgentChip name={agent}/> asks</h3>
      <p className="answer-question">{question}</p>
      <form className="answer-form" onSubmit={submit}>
        <label className="visually-hidden" htmlFor="answer-request-text">Your answer</label>
        <textarea
          id="answer-request-text"
          data-kept
          placeholder="Write an answer to send it."
          rows={3}
          maxLength={262144}
          required
          value={text}
          onChange={(event) => {
            setText(event.target.value);
            saveAnswer(threadID, event.target.value);
          }}
        />
        {kept && text.trim() !== '' && <p className="draft-kept" role="note"><Icon name="save" />Draft kept</p>}
        <button type="submit" disabled={busy || !text.trim()}>
          <Icon name="reply" />Answer
        </button>
      </form>
    </section>
  );
}
const date = (value: string) => new Date(value).toLocaleString();
// TeammateJobs shows a teammate's request: the pull request, What changed and the checks. It shows no reply, question, agent, progress or controls.
function TeammateJobs({ jobs }: { jobs: Job[] }) {
  return (
    <>
      <div className="teammate-callout" role="note">
        <strong>Read only.</strong> A teammate made this request, so you can see its result but not change it.
      </div>
      {jobs.map((job, index) => (
        <article className="thread-job teammate-job" data-status={job.status} key={job.id}>
          <strong>{index === 0 ? 'First request' : `Follow-up request ${index}`}</strong>
          <StatusChip status={jobStatus(job)} className="status"/>
          {job.interrupted && <p className="interrupted-note">{interruptedWords}</p>}
          <span className="job-meta">
            Started {date(job.created_at)} · Updated {date(job.updated_at)}
          </span>
          {job.verification && (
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

type ReviewProps = {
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
  sendFollowup: (input: { repository: string; task: string; agent?: string }, form?: HTMLFormElement, notice?: string) => Promise<boolean>;
  appendThread: (event: FormEvent<HTMLFormElement>) => void;
  completeThread: () => void;
  restoreFollowup: Ref<HTMLTextAreaElement>;
};

// The server supplies a safe, owner-only failure reason. Never derive one from a reply or diagnostics.
export function outcomeSentence(thread: Thread, job: Job | undefined, provider?: PublishingProvider) {
  if (job?.interrupted) return interruptedWords;
  if (job?.status === 'failed' || thread.outcome === 'failed') {
    const reason = thread.failure_reason?.trim();
    return reason ? reason + (/[.!?]$/.test(reason) ? '' : '.') : 'Factory could not finish this request.';
  }
  if (job?.status === 'canceled' || thread.outcome === 'stopped') return 'Stopped.';
  if (!thread.completed_at && (job?.awaiting_answer || thread.status === 'needs_answer')) return 'Waiting for your answer.';
  if (job?.stopping) return 'Waiting for the agent to stop.';
  if (job?.status === 'queued') return progressLine(job);
  if (job?.status === 'running' || (!job && thread.status === 'in_progress')) return 'Working on it.';
  if (job?.status === 'succeeded') {
    if (job.pull_request?.review) return <ReviewLine review={job.pull_request.review} />;
    if (job.pull_request) return changeRequest(provider).label(job.pull_request.number) + ' is open.';
    if (job.folder_result) return 'Changes saved in your projects folder.';
    if (job.download) return 'Ready to download as a zip.';
    return 'Finished.';
  }
  return thread.status === 'done' ? 'Finished.' : 'This request needs attention.';
}

// Open only the form still offered after loading the request. Never activate a confirmation.
export function focusCardAction(heading: HTMLElement, action: CardAction) {
  const review = heading.closest('.thread-result');
  if (!review) return;
  if (action === 'followup') review.querySelector<HTMLButtonElement>('[data-open-followup][aria-expanded="false"]')?.click();
  if (action === 'stop') review.querySelector<HTMLButtonElement>('[data-open-stop]')?.click();
  if (action === 'due') {
    review.querySelectorAll<HTMLDetailsElement>('.answer-options, .thread-meta-fold').forEach(details => { details.open = true; });
  }
  const target = { answer: '#answer-request-text', due: '#thread-due-input', followup: '#thread-append-task', stop: '.stop-confirm' };
  requestAnimationFrame(() => review.querySelector<HTMLElement>(target[action])?.focus());
}

export function RequestReview(props: ReviewProps) {
  const { thread, threadJobs, threadReadOnly, session, threadGoal, threadHeading, assign, applyDueDate } = props;
  const threadRepository = threadReadOnly
    ? (thread.project ?? '')
    : ([...threadJobs].reverse().find((job) => job.specification)?.specification?.repository ?? thread.project ?? '');
  // The submitter, the owner or an operator may change the open request's owner and due date.
  const threadMetaEditable = !threadReadOnly || session.role === 'operator' || thread.owner_mine === true;
  // They pick the assignee of an open request in one place, beside its status; everyone else reads the owner below.
  const canAssign = threadMetaEditable && !thread.completed_at;
  const latest = threadJobs.at(-1);
  const failed = thread.outcome === 'failed' || latest?.status === 'failed';
  const stopped = thread.outcome === 'stopped' || latest?.status === 'canceled';
  // The latest run can be newer than the listed request, so its failure or stop wins.
  const status = requestStatus({ ...thread, outcome: failed ? 'failed' : stopped ? 'stopped' : thread.outcome, stopping: thread.stopping || latest?.stopping });
  const agent = !threadReadOnly && (latest?.agent || threadAgentLabel(session.agents, thread, latest?.agent_name || thread.agent || latest?.requested_agent));
  const working = latest?.status === 'running' && !latest.stopping && !latest.interrupted;
  const answering = !threadReadOnly && !!latest?.awaiting_answer && !thread.completed_at && session.role === 'submitter';
  const metadata = <>
      <p className="thread-meta-line">
        {!canAssign && <>Owner: {ownerLabel(thread)}{' · '}</>}
        {thread.due_date ? (
          <>
            Due date: <DueSummary due={thread.due_date} done={thread.status === 'done'} />
          </>
        ) : (
          'No due date'
        )}
      </p>
      <details className="thread-meta-fold" open={!threadMetaEditable}>
        <summary hidden={!threadMetaEditable}>Change due date</summary>
        <ThreadDueDateControl
          key={thread.id}
          threadID={thread.id}
          due={thread.due_date}
          done={thread.status === 'done'}
          canChange={threadMetaEditable}
          csrf={session.csrf || ''}
          changed={(fields: DueFields) => applyDueDate(thread.id, fields)}
          showLabel={false}
        />
      </details>
  </>;
  return (
    <div className="thread-result">
      <h2 ref={threadHeading} tabIndex={-1} data-current-thread={thread.id}>
        {threadLabel(thread)}
      </h2>
      <div className="request-context">
        <StatusChip as="p" status={status} className="status"/>
        {canAssign && <span className="assignee-field">
          <span className="assignee-field-label" aria-hidden="true">Assignee</span>
          <ThreadAssigneePicker id="thread-assignee" thread={thread} assign={assign}/>
        </span>}
        {/* While an agent is assigned, the owner is the person who approves its work. */}
        {canAssign && thread.assigned_agent && <span className="assignee-field is-quiet">
          <span className="assignee-field-label" aria-hidden="true">Reviewer</span>
          <ThreadReviewerPicker id="thread-reviewer" thread={thread} assign={assign}/>
        </span>}
        {threadRepository && (
          <span>
            {isNotebookRepository(threadRepository) || (!threadReadOnly && latest && isNotebookJob(latest))
              ? 'Notebook: ' + threadRepository
              : 'Project: ' + repositoryLabel(threadRepository, session.folder_projects ?? [])}
          </span>
        )}
        {agent && working && (
          <span className="agent-byline">
            <AgentChip name={agent}/> is working on this
          </span>
        )}
        {threadGoal && (
          <span>
            Goal:{' '}
            <a className="goal-link" href={'#goal/' + encodeURIComponent(threadGoal.id)}>
              {threadGoal.name}
            </a>
          </span>
        )}
      </div>
      {threadReadOnly ? <>{metadata}<TeammateJobs jobs={threadJobs} /></>
        : thread.status === 'todo' && !threadJobs.length ? <TodoTicket review={props} repository={threadRepository} details={metadata}/>
          : <OwnerReview {...props} threadRepository={threadRepository} answering={answering} details={metadata} />}
    </div>
  );
}

// TodoTicket is a ticket no agent has started: its text, and Complete for when a person has finished it. Picking an
// agent in the Assignee picker above starts the work instead.
function TodoTicket({ review, repository, details }: { review: ReviewProps; repository: string; details: ReactNode }) {
  const { thread, threadGoal, session, threadPending, completeThread, setThreadGoal } = review;
  return <>
    <article className="thread-job current-attempt todo-ticket">
      <section className="decision-block" aria-label="Ticket">
        {thread.task ? <p className="specification-text ticket-task">{thread.task}</p> : <p className="muted">No description.</p>}
        {!thread.completed_at && <div className="decision-actions">
          <button type="button" disabled={threadPending} onClick={() => void completeThread()}><Icon name="checkCircle" />Complete</button>
        </div>}
      </section>
    </article>
    {details}
    <ThreadGoalControl threadID={thread.id} repository={repository} goal={threadGoal} csrf={session.csrf || ''} changed={setThreadGoal}/>
  </>;
}

type OwnerProps = ReviewProps & { threadRepository: string; answering: boolean; details: ReactNode };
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
    appendThread,
    restoreFollowup,
    completeThread,
  } = review;
  const [open, setOpen] = useState(false);
  // The thread's last explicit choice: the latest Job's requested agent, or Any available agent when it asked for none.
  const threadAgent = threadJobs.at(-1)?.requested_agent ?? '';
  const canClose = session.role === 'operator' && !thread.completed_at;
  const closeHelp = job?.pull_request
    ? 'Closes this request in Factory. It does not approve or merge the ' + (session.provider === 'gitlab' ? 'merge request.' : 'pull request.')
    : 'Closes this request in Factory.';
  const threadStopping = threadJobs.some((row) => row.stopping);
  const pendingAnswer = !!job?.awaiting_answer && !thread.completed_at;
  const stoppedHere = job && (isUnfinishedJob(job) || job.interrupted);
  const canStartAgain = !!stoppedHere && !thread.completed_at && !pendingAnswer && !!threadRepository && !!job.specification?.task;
  const step = job?.status === 'running' && !job.stopping && !job.interrupted && job.recorded_progress;
  useAnnounce(thread.id === firstRequestID && thread.status === 'in_progress' && 'Sent. Factory will start shortly.');
  return (
    <section className="decision-block" aria-label="Outcome and next action">
      {!review.answering && <p className="outcome-sentence" data-message="note">
        {outcomeSentence(thread, job, session.provider)}
      </p>}
      {thread.id === firstRequestID && thread.status === 'in_progress' && (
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
          {session.role === 'submitter' && (job.status === 'queued' || job.status === 'running') && !job.interrupted && (
            <StopRequest
              key={job.id}
              job={job}
              busy={threadPending}
              cancel={cancel}
              readStatus={readStatus}
              sendFollowup={(text, notice) => sendFollowup({ repository: threadRepository, task: text }, undefined, notice)}
              refresh={() => inspectThread(thread.id)}
            />
          )}
          {job.awaiting_answer && pendingAnswer && session.role === 'submitter' && (
            <AnswerBox
              key={'answer-' + job.id}
              threadID={thread.id}
              agent={job.agent || threadAgentLabel(session.agents, thread, job.agent_name || thread.agent || job.requested_agent) || 'Agent'}
              question={job.awaiting_answer.question}
              busy={threadPending}
              send={(text) =>
                sendFollowup({ repository: threadRepository, task: text }, undefined, 'Answer sent. The agent is working on it.')
              }
            />
          )}
          {stoppedHere && <p className="check-next">{stoppedNextStep(!thread.completed_at, canStartAgain)}</p>}
          {job.status === 'succeeded' && !isNotebookJob(job) && <FolderAction key={'folder-' + job.id} job={job} review={review} />}
        </>
      )}
      <div className="decision-actions" data-finished={job?.status === 'succeeded'}>
        {canStartAgain && (
          <StartAgain
            key={job.id}
            busy={threadPending}
            start={() => sendFollowup({ repository: threadRepository, task: job.specification!.task })}
          />
        )}
        {job?.status === 'succeeded' && !isNotebookJob(job) && <ResultLinks job={job} secondary={pendingAnswer} />}
        {!thread.completed_at && !pendingAnswer && (
          <button type="button" className="secondary" data-open-followup aria-expanded={open} disabled={threadStopping} onClick={() => setOpen(!open)}>
            <Icon name="reply" />Send back
          </button>
        )}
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
      {threadStopping && !open && <p className="muted">You can send new instructions once the request has stopped.</p>}
      {open && !thread.completed_at && !pendingAnswer && (
        <form key={`${thread.id}/${threadRepository}/${threadAgent}`} className="thread-form" onSubmit={appendThread}>
          <RepositoryField
            id="thread-append-repository"
            label="Follow-up project"
            repositories={session.repositories}
            defaultValue={threadRepository}
            disabled={threadStopping}
          />
          <AgentField id="thread-append-agent" agents={session.agents} defaultValue={threadAgent} disabled={threadStopping} />
          <label htmlFor="thread-append-task">Follow-up task</label>
          <textarea
            id="thread-append-task"
            name="task"
            rows={3}
            maxLength={262144}
            required
            disabled={threadStopping}
            ref={restoreFollowup}
            data-kept
            onChange={(event) => {
              saveFollowup(thread.id, event.currentTarget.value);
            }}
          />
          {threadStopping && (
            <p className="muted" id="followup-stopping-reason">
              You can send new instructions once the request has stopped.
            </p>
          )}
          <button
            className="secondary"
            type="submit"
            disabled={threadPending || threadStopping}
            aria-describedby={threadStopping ? 'followup-stopping-reason' : undefined}
          >
            Send instructions
          </button>
        </form>
      )}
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
            unfinished={isUnfinishedJob(job)}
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
  const askForCheck =
    !earlier &&
    !thread.completed_at &&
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
          {progressLine(job) && <p className="muted">{progressLine(job)}</p>}
        </>
      )}
      {job.reply && (
        <div className="safe-outcome">
          <h3>Agent's reply</h3>
          <div className="task-reply">
            <Markdown source={job.reply} shift={3} breaks />
          </div>
          {job.reply_truncated && <p className="muted">Reply truncated.</p>}
        </div>
      )}
      {!showNotebookReview && (earlier || job.status === 'succeeded' || isUnfinishedJob(job)) && <RequestTrustLine job={job} />}
      {job.awaiting_answer && earlier && (
        <section className="answer-request answered" aria-label="Answer sent">
          <h3>Answer sent</h3>
          <p className="answer-question">{job.awaiting_answer.question}</p>
          <p>
            You answered: <strong>{threadJobs[index + 1]?.specification?.task}</strong>
          </p>
        </section>
      )}
      {job.verification && !isNotebookJob(job) && (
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
          {shownLimitations(job).map((limitation) => (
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
            <Icon name="checkCircle" />Ask Factory to check this work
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
      {(earlier || job.status !== 'succeeded') && <FolderAction job={job} review={review} />}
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
function OwnerReview(review: OwnerProps) {
  const { thread, threadJobs, threadRepository, threadGoal, session, repeatOnSchedule, setThreadGoal } = review;
  const job = threadJobs.at(-1);
  const waiting =
    !thread.completed_at &&
    (thread.status === 'needs_answer' ||
      !!job?.awaiting_answer ||
      (job && !job.interrupted && (job.status === 'running' || job.status === 'queued')));
  const folderNames = session.folder_projects ?? [];
  const options = <>
      {review.details}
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
                <Icon name="repeat" />Repeat on a schedule
              </button>
            </p>
          )}
        </Fragment>
      )}
      <ThreadGoalControl
        threadID={thread.id}
        repository={threadRepository}
        goal={threadGoal}
        csrf={session.csrf || ''}
        changed={setThreadGoal}
      />
      <details className="technical-details">
        <summary>More details</summary>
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
      </details>
  </>;
  return (
    <>
      <article className="thread-job current-attempt" data-status={job?.status}>
        <Decision review={review} job={job} />
        {!review.answering && job && <Attempt key={job.id} job={job} review={review} index={threadJobs.length - 1} />}
      </article>
      {review.answering ? <details className="answer-options"><summary>Request details</summary>{options}</details> : options}
    </>
  );
}

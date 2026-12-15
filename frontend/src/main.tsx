import { changeRequest, ChangeRequestContext, useChangeRequest, type PublishingProvider } from './change-request';
import { useCallback, useEffect, useId, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { Fragment, StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { ThreadBoard, statusWords, threadLabel, threadWords } from './thread-board';
import { ThreadOwnerControl, ownerLabel, usePeople, type OwnerFields } from './thread-owner';
import { DueSummary, ThreadDueDateControl, type DueFields } from './thread-due-date';
import { PhoneFold, useNarrowScreen } from './phone-fold';
import { SetupGate, setupOutcome } from './setup';
import { HarnessSettings } from './harness-settings';
import { GitHubSettings, useIntakeStore } from './github-settings';
import { GitLinkSettings } from './git-link-settings';
import { FolderSettings } from './folder-settings';
import { FirstRunCard } from './first-run-card';
import { FirstRequestOffer, practiceProject } from './first-request';
import { DraftSetup, setupBlockedReason } from './draft-setup';
import { StartChoice, hasCodeProject, hasLinkedProject } from './start-choice';
import { IssueIntakeSettings } from './issue-intake-settings';
import { TeammatesSettings } from './teammates-settings';
import { SetupChecklist, SetupSummary, setupNeeds } from './setup-checklist';
import { SignInCode, TwoStepSettings } from './two-step';
import { LinkedSignIns, ProviderButtons, signInOutcome, startProviderSignIn } from './sign-in-providers';
import { ChoosePasswordPage } from './choose-password';
import { InvitePage } from './invite';
import { ProjectChecksChoice, ProjectChecksSettings, chosenNoChecksLimitation, noProjectChecksLimitation, noWebPagesLimitation } from './project-checks';
import { RequestTemplatesPanel, SaveAsTemplate, StartFromTemplate } from './request-templates';
import { GoalPage, GoalsPage, ThreadGoalControl, goalIDFromHash, type GoalRef } from './goals';
import { WeeklyDigest } from './weekly-digest';
import { NotebookReview, NotebookScreen, NotebooksPage, allowLeave, isNotebookRepository, readNotebooksOnce, notebookChecksSkippedLimitation, notebookReviewWords, refreshNotebookRepositories } from './notebooks';
import { RepositoryField } from './repository-field';
import { Markdown } from './markdown';
import { AgentField, type AgentChoice } from './agent-field';
import { NotificationChoices, useDoneAlerts } from './alerts';
import { InstallApp } from './install-app';
import type { Thread, ThreadRequest } from './thread-board';

// workStatus names one request's state in the words the board uses.
const workStatus = (status: string) => status === 'succeeded' ? 'Finished' : statusWords(status);
// A Job the server marks interrupted is still recorded as running, but a restart cut it off and Factory does not run it again by itself.
const interruptedWords = 'Factory lost track of this while it was running, for example after a restart, so it did not finish.';
const jobStatusWords = (job: Job) => job.interrupted ? 'Did not finish' : workStatus(job.status);
const jobStatusClass = (job: Job) => job.interrupted ? 'failed' : job.status === 'succeeded' ? 'finished' : job.status;
import { SchedulePicker, describeCron } from './schedule-words';
import { clearUnsentText, loadFollowup, saveFollowup } from './draft-storage';
import { StopRequest } from './stop-request';
import { FolderResultLine, type FolderResult } from './folder-result';
import { ProjectSourceContext, useProjectSource, type ProjectSource } from './project-source';
import { ResultDestination } from './result-destination';
import { FolderProjectsContext, repositoryLabel } from './repository-field';
import './style.css';

type Session = { provider?: PublishingProvider; repositories?: string[]; folder_projects?: string[];agents?: AgentChoice[]; execution_ready?: boolean; password_login?: boolean; must_change_password?: boolean; sign_in_off?: boolean; sign_in_providers?: string[]; authenticated: boolean; csrf?: string; role?: 'operator' | 'submitter' };
type Job = { title?: string; submitter_name?: string; interrupted?: boolean; agent?: string; agent_name?: string; requested_agent?: string; recorded_progress?: { stage: string; state: string }; specification?: { repository: string; task: string }; recovery_state?: 'needs_operator' | 'not_needed' | 'unavailable'; reply?: string; reply_truncated?: boolean; changes?: ChangedFile[]; changes_truncated?: boolean; pull_request?: { url: string; number: number }; download?: boolean; folder_result?: FolderResult; stopping?: boolean; awaiting_answer?: { question: string }; id: string; status: string; created_at: string; updated_at: string; submitted_by?: string; worker?: { worker_id: string; boot_id: string }; progress?: { stage: string; state: string }; provider?: { repository: string; number: number; url?: string }; verification?: { checks?: { name: string; outcome: string; detail?: string; description?: string }[]; limitations?: string[] } };
// Limitation sentences are fixed protocol values; show each in plain words.
const agentNotVerdictLimitation = 'Agent-reported completion is not an independent correctness verdict.';
// The Worker records this when its sandbox, not the agent, failed. It must match LimitationSandboxUnavailable in internal/jobs/manager.go.
const sandboxUnavailableLimitation = 'The sandbox or model gateway on the Worker failed, not the agent.';
const limitationWords: Record<string, string> = {
  [agentNotVerdictLimitation]: 'The agent says it finished, but nobody has checked its work yet. Review the change before you use it.',
  'No operator-configured verification checks were run.': 'No automatic checks are set up for this project.',
  'Factory found no tests or checks to run in this project.': 'Factory found no tests or checks to run in this project.',
  [noWebPagesLimitation]: noWebPagesLimitation,
  [chosenNoChecksLimitation]: 'You can change this in Settings.',
  [notebookChecksSkippedLimitation]: notebookReviewWords,
  [sandboxUnavailableLimitation]: 'The agent did not cause this. The sandbox Factory runs agents in, or its link to the AI service, was not working. Try again in a few minutes. If it keeps happening, ask the person who runs Factory to check the sandbox.',
};
const stageWords: Record<string, string> = { requirements: 'reading your request', implement: 'making the change', review: 'checking the change', document: 'writing up the change' };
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
const checkWords: Record<string, string> = { passed: 'passed', failed: 'failed', not_completed: 'did not finish', canceled: 'was canceled' };
// Named project checks the Worker detected get plain labels. Generated check names (check-01) become "Project check 1" for everyone; operators also see the command each one ran.
const namedCheckWords: Record<string, string> = { tests: 'Project tests', lint: 'Project lint check', vet: 'Go code check', build: 'Project build', website: 'Website pages and links' };
// jobCheckWarning names the board's check warning for a finished request from its latest Job, with the same rule the server applies to the thread list.
function jobCheckWarning(job: Job | undefined): string | undefined {
  if (!job || job.status !== 'succeeded' || checkVerdict(job).tone !== 'unchecked') return undefined;
  return (job.verification?.checks ?? []).length ? 'check_failed' : 'not_checked';
}
// Leads "How it was checked" with what was verified, so an unchecked result never reads as a pass.
// isNotebookJob is true when the job ran in a notebook. An operator matches the job's project against their notebook
// names, which works while the job runs. The Worker's limitation is the fallback, and it appears once the job has finished.
const isNotebookJob = (job: Job) => isNotebookRepository(job.specification?.repository ?? '') || !!job.verification?.limitations?.includes(notebookChecksSkippedLimitation);
function checkVerdict(job: Job): { text: string; tone: string } {
  if (job.status === 'failed') return { text: 'Factory could not finish this request, so its work was not checked.', tone: 'stopped' };
  if (job.status === 'canceled') return { text: 'This request was stopped before it finished, so its work was not checked.', tone: 'stopped' };
  if (job.status !== 'succeeded') return { text: `Result: ${statusWords(job.status)}.`, tone: '' };
  // A notebook has no checks to pass or fail, so the code-check wording does not apply to it.
  if (isNotebookJob(job)) return { text: notebookReviewWords, tone: 'notebook' };
  const checks = job.verification?.checks ?? [];
  // A deliberate choice is not a warning: the owner decided Factory should not run checks here.
  if (!checks.length && job.verification?.limitations?.includes(chosenNoChecksLimitation)) return { text: 'Finished. You chose to check this project yourself, so Factory ran no checks.', tone: 'chosen' };
  if (!checks.length) return { text: 'Finished, but not checked: no tests or checks ran.', tone: 'unchecked' };
  if (checks.every((check) => check.outcome === 'passed')) return { text: checks.length === 1 ? 'Finished, and its check passed.' : `Finished, and all ${checks.length} checks passed.`, tone: 'checked' };
  return { text: 'Finished, but not every check passed. Look at the problem below before you use this.', tone: 'unchecked' };
}
// uncheckedNextStep turns "not checked" into one thing the owner can do now.
function uncheckedNextStep(job: Job, canAskForCheck: boolean, noun: string) {
  const look = job.pull_request ? `Open the ${noun} and read the changes before you merge it.` : job.changes?.length ? 'Read the changes under "What changed" below and confirm they do what you asked.' : 'Look at the project and confirm the work is there.';
  return `${look} ${canAskForCheck ? 'If you are unsure, ask Factory to check this work.' : 'If something looks wrong, send a follow-up.'}`;
}
// stoppedNextStep gives a failed, stopped or interrupted request one thing the owner can do now. It only points at Continue this request when that box is on the page, and at Start again when that button is.
function stoppedNextStep(job: Job, canContinue: boolean, canStartAgain: boolean) {
  const reply = job.reply ? 'Read the agent\'s reply above to see how far it got. ' : '';
  if (!canContinue) return `${reply}This request is closed, so start a new request to try again.`;
  if (canStartAgain) return job.status === 'canceled' ? `${reply}Select Start again to send the same request again, or use Continue this request below to carry on or say what to do differently.` : `${reply}Select Start again to send the same request again, or use Continue this request below to say what to do differently.`;
  return job.status === 'canceled' ? `${reply}To carry on, use Continue this request below.` : `${reply}To try again, use Continue this request below. You can repeat the request or say what to do differently.`;
}
// StartAgain sends a failed, stopped or interrupted request's own task again as a follow-up, so the owner does not retype it.
function StartAgain({ busy, start }: { busy: boolean; start: () => Promise<boolean> }) {
  const [error, setError] = useState('');
  async function click() {
    setError('');
    if (!await start()) setError('Factory could not send the request again. Try again, or use Continue this request below.');
  }
  return <div className="start-again">
    <button type="button" disabled={busy} onClick={() => void click()}>Start again</button>
    {error && <p className="error" role="alert">{error}</p>}
  </div>;
}
// A finished-by-agent note does not fit a request that did not finish, so it is left out there.
const shownLimitations = (job: Job) => (job.verification?.limitations ?? []).filter((limitation) => !(isNotebookJob(job) && limitation === notebookChecksSkippedLimitation) && !(job.status !== 'succeeded' && limitation === agentNotVerdictLimitation));
// The fixed follow-up sent by "Ask Factory to check this work". Plain words, so the owner can read what was asked.
const checkRequestTask = 'Add a test that proves this change works, or run the test that already covers it. Report what the test showed in your reply.';
const checkLabel = (name: string) => namedCheckWords[name] ?? (/^check-\d+$/.test(name) ? `Project check ${Number(name.slice(6))}` : name);
// The server sends a check's description (the command it ran) only to operators, so it is shown only when present.
type CheckEvidence = { name: string; outcome: string; description?: string };
const checkCommand = (check: CheckEvidence) => /^check-\d+$/.test(check.name) ? check.description : undefined;
// A request review leads each check with plain words; an operator's commands wait in CheckCommands.
// The operator's job detail page keeps the command on the line.
const checkSentence = (check: CheckEvidence, detailPage: boolean) => {
  const outcome = checkWords[check.outcome] ?? check.outcome;
  const command = detailPage ? checkCommand(check) : undefined;
  if (command) return <>Ran <code>{command}</code>: {outcome}</>;
  return <>{checkLabel(check.name)}{detailPage ? ': ' : ' '}{outcome}{detailPage ? '' : '.'}</>;
};
function CheckCommands({ checks }: { checks?: CheckEvidence[] }) {
  const ran = (checks ?? []).filter((check) => checkCommand(check));
  if (!ran.length) return null;
  return <details className="check-commands"><summary>Show the commands these checks ran</summary><ul>{ran.map((check) => <li key={check.name}>{checkLabel(check.name)}: <code>{checkCommand(check)}</code></li>)}</ul></details>;
}
type ChangedFile = { path: string; added: number; deleted: number; binary?: boolean; preview?: string; preview_truncated?: boolean };
// The first few files open by default so the change itself is visible without a click.
const openPreviews = 3;

function FileSummary({ file }: { file: ChangedFile }) {
  return <><code>{file.path}</code> <span className="muted">{file.binary ? 'binary file' : <><span className="added">+{file.added}</span> <span className="deleted">−{file.deleted}</span></>}</span></>;
}

// DiffPreview shows the recorded diff lines. Each "@@" header becomes "Starting at line N", and
// the + and − signs stay so the meaning does not depend on colour alone.
function DiffPreview({ file }: { file: ChangedFile }) {
  const lines = (file.preview ?? '').replace(/\n$/, '').split('\n');
  return <div className="diff-preview" role="group" aria-label={`Change to ${file.path}`}>
    {lines.map((line, index) => {
      const hunk = /^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
      if (hunk) return <div key={index} className="diff-hunk">Starting at line {Math.max(1, Number(hunk[1]))}</div>;
      // Git's "\ No newline at end of file" marker; other text after "\" is kept as sent.
      if (line.startsWith('\\')) return <div key={index} className="diff-hunk">{line === '\\ No newline at end of file' ? 'The file has no line break at the end.' : line.slice(1).trim()}</div>;
      const kind = line.startsWith('+') ? 'diff-added' : line.startsWith('-') ? 'diff-deleted' : 'diff-context';
      const sign = kind === 'diff-added' ? '+' : kind === 'diff-deleted' ? '−' : ' ';
      return <div key={index} className={`diff-line ${kind}`}><span className="diff-sign" aria-hidden="true">{sign}</span><span className="diff-text"><span className="visually-hidden">{kind === 'diff-added' ? 'Added: ' : kind === 'diff-deleted' ? 'Removed: ' : ''}</span>{line.slice(1) || ' '}</span></div>;
    })}
    {file.preview_truncated && <div className="diff-hunk">The rest of this file's change is not shown here.</div>}
  </div>;
}

const plural = (count: number, word: string) => `${count} ${word}${count === 1 ? '' : 's'}`;
// changeSentence says what the recorded counts mean in plain words, so the change reads without the +/- signs.
function changeSentence(files: ChangedFile[], truncated?: boolean): string {
  const parts = files.map((file) => {
    if (file.binary) return `changed the binary file ${file.path}`;
    if (file.added && file.deleted) return `added ${plural(file.added, 'line')} and removed ${plural(file.deleted, 'line')} from ${file.path}`;
    if (file.added) return `added ${plural(file.added, 'line')} to ${file.path}`;
    if (file.deleted) return `removed ${plural(file.deleted, 'line')} from ${file.path}`;
    return `changed ${file.path}`;
  });
  return `${truncated ? 'Changed at least' : 'Changed'} ${plural(files.length, 'file')}: ${parts.join(', ')}.`;
}

// linkURLOf returns the public link of the job's project, or undefined when the project is not a link project.
const linkURLOf = (job: Job, source?: ProjectSource) => {
  const alias = job.specification?.repository ?? '';
  return source && Object.prototype.hasOwnProperty.call(source.linkURLs, alias) ? source.linkURLs[alias] : undefined;
};

// hostOf returns the host name of a link, or an empty text when the link does not parse.
const hostOf = (link: string) => { try { return new URL(link).hostname; } catch { return ''; } };

// NoPullRequestNote says why a finished change has no pull request, and the next step this viewer can take.
// Only the operator is offered Connect GitHub, and only where GitHub could give a pull request.
function NoPullRequestNote({ job, teammate, operator, source }: { job: Job; teammate: boolean; operator: boolean; source?: ProjectSource }) {
  const cr = useChangeRequest();
  if (teammate) return <p className="delivery-note">No {cr.noun} was opened for this project.</p>;
  const download = job.download ? ' Download the changed files to copy them into your project; the download explains how.' : '';
  const followUp = ' Follow-ups you send in this request build on this change.';
  if (job.folder_result) return <p className="delivery-note">No {cr.noun} was opened, because this project is in your projects folder.{operator ? ' Use Apply to project above to copy the change into the project.' : ' The operator can apply the change to the project.'}{followUp}</p>;
  const link = linkURLOf(job, source);
  if (link !== undefined) {
    const offer = !cr.gitlab && operator && source?.github !== 'unavailable' && hostOf(link) === 'github.com';
    const words = source?.github === 'connected' ? 'Add this repository in GitHub to get pull requests next time' : 'Connect GitHub to get pull requests next time';
    return <p className="delivery-note">No {cr.noun} was opened, because this project is a public link{cr.gitlab ? '' : ', not a GitHub project'}.{download}{offer && <> <a href="#github">{words}</a>.</>}{followUp}</p>;
  }
  const offer = !cr.gitlab && operator && source?.github === 'not_connected';
  return <p className="delivery-note">{offer ? 'No pull request was opened, because GitHub is not connected to Factory.' : `No ${cr.noun} was opened for this project.`}{download}{offer && <> <a href="#github">Connect GitHub to get pull requests next time</a>.</>}{followUp}</p>;
}

// isUnfinishedJob is true for a failed or stopped Job: its work is partial and was not checked.
function isUnfinishedJob(job: Job) {
  return job.status === 'failed' || job.status === 'canceled';
}

// htmlPreviewable is true for a changed text web page, the only kind of change the owner can preview as a page.
const htmlPreviewable = (file: ChangedFile) => !file.binary && /\.html?$/i.test(file.path);
const htmlPreviewNote = 'Preview of the changed page. Scripts are off, and nothing loads from other files or websites, so some pictures or styles may not show.';
// htmlPreviewPolicy blocks every request the page could make, except inline styles and data: pictures and fonts. Browsers intersect policies, so the page cannot loosen it. The doctype comes first so the page still renders in standards mode.
const htmlPreviewPolicy = '<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src \'none\'; style-src \'unsafe-inline\'; img-src data:; font-src data:">';
type HtmlPreviewState = { status: 'closed' } | { status: 'loading' } | { status: 'ready'; html: string } | { status: 'failed' };

// HtmlPreview shows a changed web page the way it will look. The page is loaded into an empty sandbox, so its scripts never run and it cannot reach Factory.
// Close returns focus to the Preview button, which stays in place while the panel is open. The first page's Preview is the primary action.
function HtmlPreview({ jobID, file, primary }: { jobID: string; file: ChangedFile; primary: boolean }) {
  const [state, setState] = useState<HtmlPreviewState>({ status: 'closed' });
  const previewButton = useRef<HTMLButtonElement>(null);
  const attempt = useRef(0);
  const panelID = `html-preview-${useId()}`;
  const open = state.status !== 'closed';
  async function openPreview() {
    const current = ++attempt.current;
    setState({ status: 'loading' });
    try {
      const response = await fetch(`/ui/api/v1/jobs/${encodeURIComponent(jobID)}/files?path=${encodeURIComponent(file.path)}`, { credentials: 'same-origin', cache: 'no-store' });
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
  return <div className="html-preview-row">
    <button ref={previewButton} type="button" className={primary ? undefined : 'secondary'} aria-expanded={open} aria-controls={open ? panelID : undefined} onClick={() => (open ? close() : void openPreview())}>Preview</button>
    {open && <section id={panelID} className="html-preview" aria-label={`Preview of ${file.path}`}>
      <p className="html-preview-title"><strong>Preview: {file.path}</strong></p>
      <p className="muted">{htmlPreviewNote}</p>
      {state.status === 'loading' && <p role="status">Loading the preview…</p>}
      {state.status === 'failed' && <p role="alert">The preview could not be loaded. Download the changed files (.zip) to open this page on your computer.</p>}
      {state.status === 'ready' && <iframe className="html-preview-frame" sandbox="" srcDoc={htmlPreviewPolicy + state.html} title={`Preview of ${file.path}`}/>}
      <p><button type="button" className="secondary" onClick={close}>Close preview</button></p>
    </section>}
  </div>;
}
// teammate is true on a request a teammate made: the follow-up hint is the owner's to read, so it is left out.
function ChangedFiles({ job, teammate = false, operator = false, source, singleAttempt = false }: { job: Job; teammate?: boolean; operator?: boolean; source?: ProjectSource; singleAttempt?: boolean }) {
  const cr = useChangeRequest();
  if (!job.changes?.length && !job.pull_request) return null;
  const previews = job.changes?.some((file) => file.preview);
  // A website change is best checked by looking at it, so the first changed page's Preview leads and the zip follows.
  const firstPage = job.download ? job.changes?.find(htmlPreviewable) : undefined;
  const list = <>
    <h3>What changed</h3>
    {job.pull_request && <DeliveryLine jobs={[job]} operator={operator} source={source} singleAttempt={singleAttempt}/>}
    {job.pull_request && /^https:\/\//.test(job.pull_request.url) && <p><a className="pr-link" href={job.pull_request.url} target="_blank" rel="noreferrer noopener">{cr.open(job.pull_request.number)}</a></p>}
    {/* With GitHub connected, a Job succeeds only once its pull request is published, so a succeeded Job with changes and no pull request ran without GitHub. */}
    {job.status === 'succeeded' && !job.pull_request && !!job.changes?.length && !isNotebookJob(job) && <NoPullRequestNote job={job} teammate={teammate} operator={operator} source={source}/>}
    {!!job.changes?.length && <p className="change-summary">{changeSentence(job.changes, job.changes_truncated)}</p>}
    {previews && <p className="muted diff-intro">Green lines (+) were added; red lines (−) were removed.</p>}
    {!!job.changes?.length && <ul className="changed-files">{job.changes.map((file, index) => <li key={file.path}>{file.preview
      ? <details open={index < openPreviews}><summary><FileSummary file={file}/></summary><DiffPreview file={file}/></details>
      : <FileSummary file={file}/>}{job.download && htmlPreviewable(file) && <HtmlPreview jobID={job.id} file={file} primary={file === firstPage}/>}</li>)}</ul>}
    {job.changes_truncated && <p className="muted">The list is cut short: only the first {job.changes?.length} files are shown.{job.download ? ' Download the changed files (.zip) below to get the rest.' : ''}</p>}
    {/* The zip is how the owner gets the whole change, so its button is the main action below the list, unless a page Preview leads. */}
    {!job.pull_request && (job.download || job.folder_result) && <DeliveryLine jobs={[job]} operator={operator} source={source} singleAttempt={singleAttempt}/>}
    {job.download && <p className="secondary-action"><a className={firstPage ? 'download-link secondary' : 'download-link'} href={`/ui/api/v1/jobs/${encodeURIComponent(job.id)}/download`} download>Download the changed files (.zip)</a></p>}
    {job.download && job.verification?.checks?.some((check) => check.name === 'website') && <WebsiteSteps/>}
  </>;
  // A failed or stopped request's work is partial and was not checked, so its list and download sit behind a closed disclosure under a caution.
  if (!isUnfinishedJob(job)) return <div className="job-changes">{list}</div>;
  return <div className="job-changes"><p className="unfinished-caution">Don't use these changes yet. They are unfinished.</p><details className="unfinished-changes"><summary>Show the unfinished changes</summary>{list}</details></div>;
}
// WebsiteSteps tells the owner of a website project how to get the downloaded change onto the live site. A website
// project is one Factory checked as a website, so the steps show only where they apply.
function WebsiteSteps() {
  return <details className="website-steps"><summary>How to put this on your website</summary><ol>
    <li>Download the changed files and open the zip.</li>
    <li>Open your web host's file manager, or the app you use to upload your site.</li>
    <li>Upload each file from the zip's <strong>files</strong> folder to the same place on your site. It replaces the old file.</li>
    <li>If READ-ME.txt in the zip lists files to delete, delete them on your site too.</li>
    <li>Open your website and check the changed pages.</li>
  </ol></details>;
}
// deliveryLine says where the newest finished change went, in one line near the top of the result.
// A published pull request is named; without GitHub the change comes back as a zip, which the owner can download.
function DeliveryLine({ jobs, operator = false, source, singleAttempt = false }: { jobs: Job[]; operator?: boolean; source?: ProjectSource; singleAttempt?: boolean }) {
  const cr = useChangeRequest();
  const job = [...jobs].reverse().find((row) => row.status === 'succeeded' && (row.pull_request || row.changes?.length));
  if (!job) return null;
  if (job.pull_request && /^https:\/\//.test(job.pull_request.url)) return <p className="delivery-line"><a href={job.pull_request.url} target="_blank" rel="noreferrer noopener">{cr.label(job.pull_request.number)} opened</a></p>;
  if (isNotebookJob(job)) return null;
  // Each line names the project kind the same way the note under What changed does.
  if (job.folder_result) return <p className="delivery-line">{operator ? 'Saved in your projects folder. Use Apply to project to copy it into the project.' : 'Saved in your projects folder.'}</p>;
  if (!job.download) return null;
  // A single attempt's Download button sits right below this line and the note explains why there is no pull request, so the zip line would repeat them.
  if (singleAttempt) return null;
  if (linkURLOf(job, source) !== undefined) return <p className="delivery-line">Ready to download as a zip. This project is a public link{cr.gitlab ? '' : ', not a GitHub project'}.</p>;
  if (!cr.gitlab && operator && source?.github === 'not_connected') return <p className="delivery-line">Ready to download as a zip. GitHub is not connected to Factory.</p>;
  return <p className="delivery-line">Ready to download as a zip.</p>;
}
// Long IDs (UUIDs) are shortened for list rows; the full ID is in the row's title and detail view.
type History = { events?: { at: string; type: string; stage?: string; state?: string }[] };
type Schedule = { id: string; status: string; cron: string; revision: number; pending_occurrence_at?: string; skipped_occurrences?: { count: number; first_at: string; last_at: string } };
type ScheduleDefinition = { id: string; status: string; cron: string; repository: string; task: string };
type ThreadPage = { threads?: Thread[]; has_more?: boolean; next_cursor?: string; next_sequence?: number; snapshot_sequence?: number };
type ThreadPagination = { page: Omit<ThreadPage, 'threads'>; extended?: boolean; expired?: boolean };
type ThreadRead = { thread: Thread; order: number };
type ThreadReadMode = 'reset' | 'older' | 'quiet';
const threadListTimeoutMs = 10_000;
type Notification = { id: number; thread_id: string; status: string; created_at: string };
type WorkerSession = { id: string; principal_id: string; status: string; created_at: string; retired_at: string | null; heartbeat_at: string | null };
type WorkerSessionPage = { sessions?: WorkerSession[]; has_more?: boolean; next_created_at?: string; next_id?: string };
type ApiError = Error & { code?: string; status?: number };
// A not_ready answer means the server refused before running the request, so nothing was changed.
// Reads retry with these delays; writes never retry, because the person decides whether to send again.
const readRetryDelaysMs = [1000, 2000, 4000];
const notRespondingMessage = 'Factory is not responding. Check that it is running, then reload this page.';
const notReadyWriteMessage = 'Factory is starting up or busy. Nothing was sent. Try again.';
const waitBeforeRetry = (ms: number, signal?: AbortSignal | null) => new Promise<void>((resolve, reject) => {
  const onAbort = () => { window.clearTimeout(timer); reject(signal?.reason ?? new DOMException('The request was aborted.', 'AbortError')); };
  const timer = window.setTimeout(() => { signal?.removeEventListener('abort', onAbort); resolve(); }, ms);
  signal?.addEventListener('abort', onAbort, { once: true });
});
const passwordChangeRequiredEvent = 'factory:password-change-required';
const api = async <T,>(path: string, options: RequestInit = {}, csrf = '', onResponse?: (response: Response) => void): Promise<T> => {
  const method = (options.method || 'GET').toUpperCase();
  for (let attempt = 0; ; attempt++) {
    const headers = new Headers(options.headers || {});
    if (method !== 'GET') headers.set('X-CSRF-Token', csrf);
    const response = await fetch(`/ui/api${path}`, { ...options, headers, credentials: 'same-origin', cache: 'no-store' });
    onResponse?.(response);
    if (response.ok) return (response.status === 204 ? null : response.json()) as Promise<T>;
    let message = `Request failed (${response.status}).`;
    let code = '';
    try {
      const body = await response.json();
      if (body.message) message = body.message;
      if (body.error?.code) { code = body.error.code; message = body.error.message || message; }
    } catch { /* Use the bounded status message. */ }
    // A teammate who must choose a password is sent back to that screen from any other call.
    if (code === 'password_change_required') window.dispatchEvent(new Event(passwordChangeRequiredEvent));
    if (code === 'not_ready') {
      if (method !== 'GET') message = notReadyWriteMessage;
      else if (attempt < readRetryDelaysMs.length) { await waitBeforeRetry(readRetryDelaysMs[attempt], options.signal); continue; }
      else message = notRespondingMessage;
    }
    const error = new Error(message) as ApiError;
    error.code = code;
    error.status = response.status;
    throw error;
  }
};
// AnswerBox shows the question the agent asked and sends the answer as a normal follow-up. The box clears only after the follow-up is accepted.
function AnswerBox({ question, busy, send }: { question: string; busy: boolean; send: (text: string) => Promise<boolean> }) {
  const [text, setText] = useState('');
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const answer = text.trim();
    if (answer && await send(answer)) setText('');
  }
  return <section className="answer-request" aria-labelledby="answer-request-title"><h3 id="answer-request-title">The agent asked you:</h3><p className="answer-question">{question}</p><form className="answer-form" onSubmit={submit}><label htmlFor="answer-request-text">Your answer</label><textarea id="answer-request-text" rows={3} maxLength={262144} required value={text} onChange={(event) => setText(event.target.value)}/><button type="submit" disabled={busy || !text.trim()} aria-describedby={!busy && !text.trim() ? 'answer-request-reason' : undefined}>Send answer</button>{!busy && !text.trim() && <p className="muted disabled-reason" id="answer-request-reason">Write an answer to send it.</p>}</form></section>;
}

const idempotency = () => crypto.randomUUID();
const date = (value: string) => new Date(value).toLocaleString();

function newestThreadRead(previous: ThreadRead | undefined, incoming: ThreadRead) {
  if (!previous) return incoming;
  if (Boolean(incoming.thread.completed_at) !== Boolean(previous.thread.completed_at)) {
    return incoming.thread.completed_at ? incoming : previous;
  }
  const a = incoming.thread.updated_at;
  const b = previous.thread.updated_at;
  // Date.parse drops the sub-millisecond part of the server's timestamps.
  const fraction = (timestamp: string) => (timestamp.match(/\.(\d+)/)?.[1] ?? '').padEnd(9, '0');
  const comparison = Date.parse(a) - Date.parse(b) || fraction(a).localeCompare(fraction(b)) || incoming.order - previous.order;
  return comparison >= 0 ? incoming : previous;
}

function mergeThreadReads(previous: ThreadRead[], incoming: ThreadRead[], mode: ThreadReadMode) {
  const seen = new Map(previous.map((row) => [row.thread.id, row]));
  const page = new Map(incoming.map((row) => [row.thread.id, newestThreadRead(seen.get(row.thread.id), row)]));
  if (mode === 'older') return [...new Map([...seen, ...page]).values()];
  if (mode === 'reset') return [...page.values()];
  return [...page.values(), ...previous.filter((row) => !page.has(row.thread.id))];
}

type Route = 'workbench' | 'operations' | 'harness' | 'digest' | 'goals' | 'goal' | 'notebooks' | 'notebook' | 'account';

function routeFromHash(hash: string): Route {
  if (hash === '#digest') return 'digest';
  if (hash === '#goals') return 'goals';
  if (hash.startsWith('#goal/')) return 'goal';
  if (hash === '#harness' || hash === '#setup' || hash === '#ai-model' || hash === '#add-project' || hash === '#github' || hash === '#teammates') return 'harness';
  if (hash === '#notebooks' || hash === '#notebooks/new') return 'notebooks';
  if (hash.startsWith('#notebook/')) return 'notebook';
  if (hash === '#operations') return 'operations';
  if (hash === '#account') return 'account';
  return 'workbench';
}

// scrollTargets names the element each setup link scrolls to, in order of preference. GitHub settings without GitHub
// support have no connection card, so their heading is the fallback.
const scrollTargets: Record<string, string[]> = { '#setup': ['setup-checklist'], '#ai-model': ['harness-title'], '#add-project': ['add-project'], '#github': ['github-connection', 'github-title'], '#teammates': ['teammates-title'], '#alerts': ['alerts'] };

const landingWaitMs = 1500;

const themeKey = 'factory.theme';

function applyTheme(theme: string | null) {
  if (theme === 'light' || theme === 'dark') document.documentElement.dataset.theme = theme;
  else delete document.documentElement.dataset.theme;
}

try {
  applyTheme(localStorage.getItem(themeKey));
} catch {
  // Storage may be blocked. Keep following the system preference.
}

function ThemeSwitch() {
  function choose(theme: string) {
    applyTheme(theme);
    try {
      localStorage.setItem(themeKey, theme);
    } catch {
      // The selection still applies to this page.
    }
  }

  return (
    <select className="theme" aria-label="Theme" title="Theme" defaultValue={document.documentElement.dataset.theme ?? 'system'} onChange={event => choose(event.currentTarget.value)}>
      <option value="system">System</option>
      <option value="light">Light</option>
      <option value="dark">Dark</option>
    </select>
  );
}

function App() {
  const [route, setRoute] = useState<Route>(() => routeFromHash(window.location.hash));
  // goalHash keeps the #goal/<id> link so moving between two Goals re-renders the page.
  const [goalHash, setGoalHash] = useState(() => window.location.hash);
  const [threadGoal, setThreadGoal] = useState<GoalRef | null>(null);
  // Execution readiness and connected projects change in AI model settings, so operators re-read them instead of keeping the sign-in snapshot.
  const refreshReadiness = useCallback(async () => {
    try {
      const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' });
      if (!response.ok || !mounted.current) return;
      const current: Session = await response.json();
      if (!current.authenticated || current.role !== 'operator' || typeof current.execution_ready !== 'boolean') return;
      // Connected GitHub projects are listed in the session's repositories, so they are re-read with readiness.
      setSession((previous) => {
        if (!previous.authenticated || previous.role !== 'operator' || previous.csrf !== current.csrf) return previous;
        const repositoriesChanged = JSON.stringify(previous.repositories ?? []) !== JSON.stringify(current.repositories ?? []);
        const agentsChanged = JSON.stringify(previous.agents ?? []) !== JSON.stringify(current.agents ?? []);
        const foldersChanged = JSON.stringify(previous.folder_projects ?? []) !== JSON.stringify(current.folder_projects ?? []);
        if (previous.execution_ready === current.execution_ready && !repositoriesChanged && !agentsChanged && !foldersChanged) return previous;
        return { ...previous, execution_ready: current.execution_ready, repositories: current.repositories, agents: current.agents, folder_projects: current.folder_projects };
      });
    } catch { /* Keep the last known readiness when the check cannot complete. */ }
  }, []);
  const lastHash = useRef(window.location.hash);
  const revertingHash = useRef(false);
  useEffect(() => {
    // A navigation that would leave unsaved notebook text is undone unless the person agrees to leave.
    const changed = () => {
      if (revertingHash.current) {
        revertingHash.current = false;
        return;
      }
      if (!allowLeave()) {
        revertingHash.current = true;
        window.location.hash = lastHash.current;
        return;
      }
      lastHash.current = window.location.hash;
      const next = routeFromHash(window.location.hash);
      setRoute(next);
      setGoalHash(window.location.hash);
      if (next === 'workbench') void refreshReadiness();
    };
    window.addEventListener('hashchange', changed);
    return () => window.removeEventListener('hashchange', changed);
  }, [refreshReadiness]);
  // A link to one setup control opens its page lower down, so the page scrolls to that control once it is drawn.
  useEffect(() => {
    const target = (scrollTargets[window.location.hash] ?? []).map((id) => document.getElementById(id)).find(Boolean);
    target?.scrollIntoView({ block: 'start' });
  }, [route, goalHash]);
  const [session, setSession] = useState<Session>({ authenticated: false });
  // The sign-in form waits for the first session read, so a signed-in person never sees it flash before the dashboard.
  const [sessionLoaded, setSessionLoaded] = useState(false);
  // Once signed in, each page load reads the notebook list once to tell whether an operator's only projects are notebooks.
  // Such an operator opening the bare address is moved to Notebooks; an address that names a page, such as #workbench
  // from the page links, is always kept.
  const landing = useRef(true);
  const bareAddress = useRef(window.location.hash === '');
  // notebookFirst puts Notebooks and This week first in the page links. It is set only by that quick first read, before
  // any click or key press, so the links never reorder under a person who has started using the page.
  const [notebookFirst, setNotebookFirst] = useState(false);
  const [token, setToken] = useState('');
  const [username, setUsername] = useState('');
  const loginGeneration = useRef(0);
  const [loginPending, setLoginPending] = useState(false);
  // A Google or GitHub sign-in comes back to the page with its outcome, which can be the second step still to do.
  const [loginError, setLoginError] = useState(() => signInOutcome().message);
  // The notice is filled in after the first render, into a live region already on the page, so screen readers announce it.
  const [signInNotice, setSignInNotice] = useState('');
  useEffect(() => setSignInNotice(signInOutcome().notice), []);
  // secondStep is set when the password was right and the account also needs a code from its authenticator app.
  const [secondStep, setSecondStep] = useState(() => signInOutcome().secondStep);
  const [providerPending, setProviderPending] = useState('');
  const clearProviderPending = useCallback(() => setProviderPending(''), []);
  const [notice, setNoticeText] = useState('');
  const [setupNotice, setSetupNotice] = useState(() => setupOutcome().signedIn ? setupOutcome().message : '');
  const [loginHint, setLoginHint] = useState(() => setupOutcome().signedIn ? '' : setupOutcome().message);
  const [noticeTone, setNoticeTone] = useState<'error' | 'success'>('success');
  // A message belongs to the page that produced it, so leaving the page clears it.
  const shownRoute = useRef(route);
  useEffect(() => {
    if (shownRoute.current !== route) { shownRoute.current = route; setNoticeText(''); setSetupNotice(''); }
  }, [route]);
  const setNotice = useCallback((message: string, tone: 'error' | 'success' = 'error') => { setNoticeText(message); setNoticeTone(tone); }, []);
  const [jobs, setJobs] = useState<Job[]>([]);
  const [loading, setLoading] = useState('');
  const [recoveryRefresh, setRecoveryRefresh] = useState(0);
  const [admissionPending, setAdmissionPending] = useState(false);
  const selectionGeneration = useRef(0);
  const activeSelection = useRef('');
  const [detail, setDetail] = useState<{ job: Job; history: History } | null>(null);
  const [schedules, setSchedules] = useState<Schedule[]>([]);
  const [scheduleLoading, setScheduleLoading] = useState('');
  const [scheduleRevision, setScheduleRevision] = useState(0);
  const [thread, setThread] = useState<Thread | null>(null);
  // The operator's GitHub, public-link and notebook state decides what an open request's note offers and what the request forms say about where the result goes.
  // It is read again when GitHub settings connect or disconnect, so the setup checklist on the same page shows the change.
  const githubVersion = useIntakeStore().version;
  const projectSource = useProjectSource(!!session.authenticated && session.role === 'operator', session.csrf ?? '', `${route}|${thread?.id ?? ''}|${githubVersion}`);
  // An operator's notebook names are read when a request is opened, so a notebook job is labelled while it runs.
  // Other roles cannot read them and rely on the Worker's limitation once a job has finished.
  const [, setNotebookListVersion] = useState(0);
  useEffect(() => {
    if (!session.authenticated || session.role !== 'operator' || !thread) return;
    let active = true;
    void refreshNotebookRepositories().then(() => { if (active) setNotebookListVersion((version) => version + 1); });
    return () => { active = false; };
  }, [session.authenticated, session.role, session.csrf, thread?.id]);
  // threadReadOnly is true while the open request is a teammate's: its detail carries no controls.
  const [threadReadOnly, setThreadReadOnly] = useState(false);
  const [boardScope, setBoardScope] = useState<'mine' | 'project'>('mine');
  const [projectThreads, setProjectThreads] = useState<Thread[]>([]);
  const people = usePeople(!!session.authenticated, session.csrf ?? '');
  const narrow = useNarrowScreen();
  const [projectCursor, setProjectCursor] = useState('');
  const [projectHasMore, setProjectHasMore] = useState(false);
  const [projectStatus, setProjectStatus] = useState('');
  const projectRead = useRef(0);
  const [threadReads, setThreadReads] = useState<ThreadRead[]>([]);
  const threads = threadReads.map((row) => row.thread);
  const [threadPagination, setThreadPagination] = useState<ThreadPagination>({ page: {} });
  // The request sent from the first-request offer; set, it hides the offer and confirms the send on that request.
  const [firstRequestID, setFirstRequestID] = useState('');
  const threadPaginationRef = useRef(threadPagination);
  const threadListRead = useRef<{ mode: ThreadReadMode; controller: AbortController } | null>(null);
  const threadReadOrder = useRef(0);
  const threadDetailForeground = useRef(0);
  const threadDetailApplied = useRef(0);
  const [threadLoading, setThreadLoading] = useState('');
  const [threadPageError, setThreadPageError] = useState('');
  const [threadJobs, setThreadJobs] = useState<Job[]>([]);
  const [notifications, setNotifications] = useState<Notification[]>([]);
  const [threadPending, setThreadPending] = useState(false);
  const threadMutationGeneration = useRef(0);
  const mounted = useRef(true);
  const activeThreadID = useRef('');
  const threadHeading = useRef<HTMLHeadingElement>(null);
  const threadSelection = useRef<{ id: string } | null>(null);
  const [threadFocus, setThreadFocus] = useState<typeof threadSelection.current>(null);
  const [schedulePending, setSchedulePending] = useState(false);
  const [scheduleFormKey, setScheduleFormKey] = useState(0);
  // A finished request's project and task, carried to the schedule form by Repeat on a schedule.
  const [schedulePrefill, setSchedulePrefill] = useState<{ repository: string; task: string } | null>(null);
  const scheduleFocusPending = useRef(false);
  useEffect(() => {
    if (route !== 'operations' || !schedulePrefill || !scheduleFocusPending.current) return;
    scheduleFocusPending.current = false;
    document.getElementById('schedules-title')?.scrollIntoView({ block: 'start' });
    document.getElementById('schedule-repeat')?.focus({ preventScroll: true });
  }, [route, schedulePrefill]);
  const scheduleKey = useRef('');
  const stream = useRef<EventSource | null>(null);
  const refreshTimer = useRef<number | undefined>(undefined);
  const appendAttempt = useRef<{ thread: string; fingerprint: string; key: string } | null>(null);
  const boardCheckAttempt = useRef<{ thread: string; key: string } | null>(null);
  const scheduleAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const admissionAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const scheduleGeneration = useRef(0);
  const jobRefreshGeneration = useRef(0);
  const scheduleRefreshGeneration = useRef(0);
  const alerts = useDoneAlerts(threads, (id) => selectThread(id), session.csrf ?? '');
  // "Sent: …" and "Follow-up sent." describe the moment of sending; drop them once that
  // request has moved on and left Work. `since` is the request's update time when the notice
  // appeared, so a request still showing its old finished state does not clear it at once.
  const sentNotice = useRef<{ id: string; text: string; since?: string; working: boolean } | null>(null);
  const noteSent = (id: string, text: string) => {
    setNotice(text, 'success');
    sentNotice.current = { id, text, since: threads.find((item) => item.id === id)?.updated_at, working: false };
  };
  useEffect(() => {
    const sent = sentNotice.current;
    const row = sent && threads.find((item) => item.id === sent.id);
    if (!sent || !row) return;
    if (row.status === 'in_progress') { sent.working = true; return; }
    if (!sent.working && row.updated_at === sent.since) return;
    sentNotice.current = null;
    setNoticeText((text) => text === sent.text ? '' : text);
  });

  const refreshJobs = useCallback(async () => {
    const generation = ++jobRefreshGeneration.current;
    setLoading('Refreshing…');
    try {
      let page = await api<{ jobs?: Job[]; has_more?: boolean; next_sequence?: number; snapshot_sequence?: number }>('/v1/jobs?limit=100', {}, session.csrf);
      let rows = page.jobs || [];
      for (let pages = 1; page.has_more && pages < 10; pages++) {
        page = await api(`/v1/jobs?limit=100&after=${page.next_sequence}&snapshot=${page.snapshot_sequence}`, {}, session.csrf);
        rows = rows.concat(page.jobs || []);
      }
      if (generation !== jobRefreshGeneration.current || !mounted.current) return;
      setJobs(rows.slice(-50));
      setLoading('');
      if (activeSelection.current) await inspect(activeSelection.current, false);
    } catch (error) { if (generation === jobRefreshGeneration.current && mounted.current) { setLoading(''); setNotice((error as Error).message); } }
  }, [session.csrf]);

  const refreshThreads = useCallback(async (mode: ThreadReadMode = 'reset') => {
    const owner = session.role === 'submitter';
    const pagination = threadPaginationRef.current;
    const older = mode === 'older';
    const quiet = mode === 'quiet';
    const previous = threadListRead.current;
    if (!mounted.current || (previous && mode !== 'reset' && !(older && previous.mode === 'quiet'))) return;
    const query = new URLSearchParams({ limit: '50' });
    if (older) {
      if (!pagination.page.has_more || pagination.expired) return;
      if (owner) {
        if (!pagination.page.next_cursor) return;
        query.set('cursor', pagination.page.next_cursor);
      } else {
        query.set('before_sequence', String(pagination.page.next_sequence));
        query.set('snapshot_sequence', String(pagination.page.snapshot_sequence));
      }
    }
    const controller = new AbortController();
    const read = { mode, controller };
    threadListRead.current = read;
    previous?.controller.abort();
    const timeout = window.setTimeout(() => controller.abort(), threadListTimeoutMs);
    const order = ++threadReadOrder.current;
    const current = () => threadListRead.current === read && mounted.current;
    if (!quiet) {
      setThreadLoading(older ? 'Loading older requests…' : 'Refreshing…');
      setThreadPageError('');
    }
    function updatePagination(next: ThreadPagination) {
      threadPaginationRef.current = next;
      setThreadPagination(next);
    }
    try {
      const { threads: summaries, ...page } = await api<ThreadPage>(`/v1/threads?${query}`, { signal: controller.signal }, session.csrf);
      controller.signal.throwIfAborted();
      if (!current()) return;
      // Keep the continuation tied to the original snapshot once history is open.
      const keepHistory = quiet && (pagination.extended || pagination.expired);
      const incoming = (summaries ?? []).map((thread) => ({ thread, order }));
      setThreadReads((rows) => mergeThreadReads(rows, incoming, keepHistory ? 'quiet' : older ? 'older' : 'reset'));
      setThreadPageError('');
      if (!keepHistory) updatePagination({ page, extended: older });
    } catch (error) {
      if (!current() || quiet) return;
      if (!controller.signal.aborted && owner && older && (error as ApiError).code === 'invalid_request') {
        updatePagination({ ...pagination, expired: true });
      } else {
        const message = controller.signal.aborted ? 'Loading requests timed out. Try again.' : (error as Error).message;
        // The board's status line under the list is the one place this error shows.
        setThreadPageError(message);
      }
    } finally {
      window.clearTimeout(timeout);
      if (current()) {
        threadListRead.current = null;
        if (!quiet) setThreadLoading('');
      }
    }
  }, [session.csrf, session.role]);

  const refreshSchedules = useCallback(async (): Promise<Schedule[]> => {
    const generation = ++scheduleRefreshGeneration.current;
    const current = () => generation === scheduleRefreshGeneration.current;
    setScheduleLoading('Refreshing…');
    try {
      const page = await api<{ schedules?: Schedule[] }>('/v1/schedules', {}, session.csrf);
      if (!current() || !mounted.current) return [];
      const rows = page.schedules || [];
      setSchedules(rows);
      setScheduleRevision(generation);
      if (current()) setScheduleLoading('');
      return rows;
    } catch (error) { if (current() && mounted.current) { setScheduleLoading(''); setNotice((error as Error).message); } return []; }
  }, [session.csrf]);

  async function inspect(id: string, scroll = true) {
    const changed = activeSelection.current !== id;
    const generation = ++selectionGeneration.current;
    activeSelection.current = id;
    try {
      if (changed && stream.current) { stream.current.close(); stream.current = null; }
      const [job, history] = await Promise.all([api<Job>(`/v1/jobs/${encodeURIComponent(id)}`, {}, session.csrf), api<History>(`/v1/jobs/${encodeURIComponent(id)}/history`, {}, session.csrf)]);
      if (generation !== selectionGeneration.current || activeSelection.current !== id) return;
      setDetail({ job, history });
      if (scroll) window.setTimeout(() => document.getElementById('detail')?.scrollIntoView({ behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth', block: 'start' }), 0);
      if (!stream.current && !['succeeded', 'failed', 'canceled'].includes(job.status)) {
        const source = new EventSource(`/ui/api/v1/jobs/${encodeURIComponent(id)}/events`);
        for (const event of ['queued', 'running', 'canceled', 'failed', 'succeeded', 'workflow_progress', 'terminal_snapshot']) source.addEventListener(event, () => { window.clearTimeout(refreshTimer.current); refreshTimer.current = window.setTimeout(() => void refreshJobs(), 200); });
        stream.current = source;
      }
      if (['succeeded', 'failed', 'canceled'].includes(job.status) && stream.current) { stream.current.close(); stream.current = null; }
    } catch (error) { if (generation === selectionGeneration.current && activeSelection.current === id) setNotice((error as Error).message); }
  }

  useEffect(() => {
    void fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' }).then((response) => response.json()).then((value: Session) => {
      // A sign-in that started meanwhile owns the session; a late initial read must not sign it out.
      if (loginGeneration.current === 0) setSession(value);
    }).catch(() => undefined).finally(() => setSessionLoaded(true));
  }, []);
  useEffect(() => {
    if (!landing.current || !session.authenticated || session.must_change_password) return;
    // The list is read once per page load; the opened page shows meanwhile, exactly as before.
    landing.current = false;
    const repositories = session.repositories ?? [];
    if (session.role !== 'operator' || hasLinkedProject(repositories, session.folder_projects ?? [])) return;
    // Only a quick answer counts: a click or key press, or a list slower than the short wait, keeps the page and the usual links.
    const controller = new AbortController();
    const stop = () => controller.abort();
    const timer = window.setTimeout(stop, landingWaitMs);
    window.addEventListener('pointerdown', stop, true);
    window.addEventListener('keydown', stop, true);
    readNotebooksOnce(controller.signal)
      .then((notebooks) => {
        if (controller.signal.aborted || !mounted.current) return;
        if (notebooks.length === 0 || hasCodeProject(repositories, notebooks)) return;
        setNotebookFirst(true);
        if (!bareAddress.current || window.location.hash !== '') return;
        window.history.replaceState(null, '', '#notebooks');
        lastHash.current = '#notebooks';
        setGoalHash('#notebooks');
        setRoute('notebooks');
      })
      .catch(() => undefined)
      .finally(() => {
        window.clearTimeout(timer);
        window.removeEventListener('pointerdown', stop, true);
        window.removeEventListener('keydown', stop, true);
      });
  }, [session.authenticated, session.must_change_password, session.role, session.repositories, session.folder_projects]);
  useEffect(() => {
    const requireChange = () => setSession((previous) => previous.authenticated && !previous.must_change_password ? { ...previous, must_change_password: true } : previous);
    window.addEventListener(passwordChangeRequiredEvent, requireChange);
    return () => window.removeEventListener(passwordChangeRequiredEvent, requireChange);
  }, []);
  useEffect(() => {
    if (!session.authenticated || session.must_change_password) return;
    if (session.role === 'operator') { void refreshJobs(); void refreshSchedules(); }
    void refreshThreads();
    const refreshInbox = async () => {
      if (session.role !== 'submitter') return;
      try { const page = await api<{ notifications?: Notification[] }>('/v1/notifications?limit=50', {}, session.csrf); if (mounted.current) setNotifications(page.notifications || []); }
      catch (error) { if (mounted.current) setNotice((error as Error).message); }
    };
    void refreshInbox();
    let active = true;
    async function checkSubmitterSession() {
      try {
        const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' });
        if (!response.ok || !active || !mounted.current) return false;
        const current: Session = await response.json();
        if (!active || !mounted.current) return false;
        if (current.authenticated && current.role === session.role && current.csrf === session.csrf) {
          // A submitter cannot change settings, but the operator's setup changes whether their sends are blocked, so the same check re-reads it.
          if (typeof current.execution_ready === 'boolean') { const ready = current.execution_ready; setSession((previous) => previous.execution_ready === ready ? previous : { ...previous, execution_ready: ready }); }
          return true;
        }
        // Another tab may have replaced the shared cookie. Do not carry this tab's state, including unsent text, into that session.
        clearUnsentText();
        window.location.reload();
      } catch { /* A transient connection failure does not invalidate local drafts. */ }
      return false;
    }
    const checkOnFocus = () => { void checkSubmitterSession(); };
    if (session.role === 'submitter') window.addEventListener('focus', checkOnFocus);
    else if (session.role === 'operator') window.addEventListener('focus', refreshReadiness);
    const timer = window.setInterval(async () => {
      if (session.role === 'submitter') {
        if (!await checkSubmitterSession()) return;
        void refreshThreads('quiet');
      } else if (session.role === 'operator') { void refreshJobs(); void refreshSchedules(); void refreshThreads('quiet'); void refreshReadiness(); }
      void refreshInbox();
      if (activeThreadID.current) void inspectThread(activeThreadID.current, undefined, true);
    }, 5000);
    return () => {
      active = false;
      const read = threadListRead.current;
      threadListRead.current = null;
      read?.controller.abort();
      window.removeEventListener('focus', checkOnFocus);
      window.removeEventListener('focus', refreshReadiness);
      window.clearInterval(timer);
    };
  }, [session.authenticated, session.role, session.csrf, session.must_change_password, refreshJobs, refreshSchedules, refreshThreads, refreshReadiness]);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      stream.current?.close();
      window.clearTimeout(refreshTimer.current);
    };
  }, []);

  async function login(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (loginPending) return; const generation = ++loginGeneration.current; mounted.current = true; setLoginPending(true); setLoginError(''); setSignInNotice(''); const value = token; setToken('');
    try {
      const response = await fetch('/ui/login', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams(session.password_login ? { username, password: value } : { token: value }), cache: 'no-store' });
      if (response.status === 429) { const text = (await response.text()).trim(); throw new Error(text.startsWith('Too many sign-in attempts.') ? text : 'Too many sign-in attempts. Try again in a minute.'); }
      if (!response.ok) throw new Error(session.password_login ? 'Username or password was not accepted.' : 'This enabled account token was not accepted.');
      const newSession = await response.json();
      if (mounted.current && loginGeneration.current === generation) {
        setLoginHint('');
        if (newSession.second_step) setSecondStep(true);
        else setSession({ ...newSession, password_login: session.password_login });
      }
    } catch (error) { if (mounted.current && loginGeneration.current === generation) setLoginError((error as Error).message); }
    finally { if (mounted.current && loginGeneration.current === generation) setLoginPending(false); }
  }
  async function providerSignIn(provider: string) {
    setProviderPending(provider); setLoginError(''); setLoginHint(''); setSignInNotice('');
    const refused = await startProviderSignIn(provider, { purpose: 'sign-in' });
    if (!refused || !mounted.current) return;
    setProviderPending(''); setLoginError(refused.message);
  }
  // A password change keeps this session, so the page reads the full session again instead of signing in.
  async function finishPasswordChange() {
    try {
      const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store' });
      const current: Session = await response.json();
      if (response.ok && current.authenticated && !current.must_change_password) { setSession(current); return; }
    } catch { /* Fall through: the page still needs to leave the password screen. */ }
    setSession((previous) => ({ ...previous, must_change_password: false }));
  }
  async function logout() {
    mounted.current = false;
    const read = threadListRead.current;
    threadListRead.current = null;
    read?.controller.abort();
    try { await fetch('/ui/logout', { method: 'POST', credentials: 'same-origin', headers: { 'X-CSRF-Token': session.csrf || '' }, cache: 'no-store' }); }
    finally {
      stream.current?.close(); stream.current = null; activeSelection.current = ''; selectionGeneration.current++; activeThreadID.current = ''; threadMutationGeneration.current++; loginGeneration.current++; jobRefreshGeneration.current++; scheduleRefreshGeneration.current++; scheduleGeneration.current++;
      clearUnsentText(); setThreadPending(false); setSession({ authenticated: false, password_login: session.password_login, sign_in_providers: session.sign_in_providers }); setNotebookFirst(false); setDetail(null); setNotifications([]); setThread(null); setThreadReads([]); threadPaginationRef.current = { page: {} }; setThreadPagination(threadPaginationRef.current); setThreadLoading(''); setThreadPageError(''); setThreadJobs([]); setSchedules([]); setNotice(''); setSetupNotice(''); setFirstRequestID('');
      threadSelection.current = null;
      appendAttempt.current = null; scheduleAttempt.current = null; scheduleKey.current = ''; admissionAttempt.current = null; setAdmissionPending(false);
    }
  }
  async function admit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (admissionPending || session.execution_ready === false) return; setAdmissionPending(true); setNotice(''); const formElement = event.currentTarget; const form = new FormData(formElement); const agent = String(form.get('agent') || ''); const input = { repository: String(form.get('repository') || '').trim(), task: String(form.get('task') || ''), ...(agent ? { agent } : {}) }; const fingerprint = JSON.stringify(input);
    if (!admissionAttempt.current || admissionAttempt.current.fingerprint !== fingerprint) admissionAttempt.current = { fingerprint, key: idempotency() };
    const key = admissionAttempt.current.key;
    try {
      const response = await api<{ job: Job }>('/v1/jobs', { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: fingerprint }, session.csrf);
      if (!mounted.current || admissionAttempt.current?.key !== key) return;
      admissionAttempt.current = null; formElement.reset(); setNotice('Request sent.', 'success'); await refreshJobs(); await inspect(response.job.id);
    } catch (error) {
      // A not_ready answer may mean AI model setup is not finished after all, so readiness is re-read and the reason shows if so.
      if ((error as ApiError).code === 'not_ready') void refreshReadiness();
      if (mounted.current) setNotice((error as Error).message);
    }
    finally { if (mounted.current) setAdmissionPending(false); }
  }
  async function queueDraft(request: ThreadRequest, key: string, goalID?: string) {
    const generation = loginGeneration.current;
    const result = await api<{ thread: Thread; job: Job }>('/v1/threads', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify(request),
    }, session.csrf);
    if (!mounted.current || loginGeneration.current !== generation) return;
    // The request exists now, so a failed goal attach is reported rather than retried as a new request.
    let attached = true;
    if (goalID) {
      try {
        await api(`/v1/threads/${encodeURIComponent(result.thread.id)}/goal`, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ goal_id: goalID }) }, session.csrf);
      } catch {
        attached = false;
      }
    }
    noteSent(result.thread.id, `Sent: ${shorten(request.task)}`);
    // The failure notice is set after the success notice so it is not overwritten.
    if (!attached && mounted.current) setNotice('Your request was sent, but it could not be added to the goal. Try again from the request page.', 'error');
    selectThread(result.thread.id);
    void refreshThreads('quiet');
    return result.thread.id;
  }
  // loadProjectThreads reads the teammate-visible listing of every request in the projects this submitter may read.
  async function loadProjectThreads(older = false) {
    const read = ++projectRead.current;
    setProjectStatus(older ? 'Loading older requests…' : 'Loading requests…');
    try {
      const cursor = older && projectCursor ? `&cursor=${encodeURIComponent(projectCursor)}` : '';
      const page = await api<{ threads: Thread[]; has_more: boolean; next_cursor?: string }>(`/v1/threads?scope=project${cursor}`, {}, session.csrf);
      if (read !== projectRead.current || !mounted.current) return;
      setProjectThreads((rows) => older ? [...rows, ...(page.threads ?? []).filter((row) => !rows.some((known) => known.id === row.id))] : page.threads ?? []);
      setProjectCursor(page.next_cursor ?? '');
      setProjectHasMore(page.has_more);
      setProjectStatus('');
    } catch (error) {
      if (read === projectRead.current) setProjectStatus((error as Error).message);
    }
  }
  function chooseScope(scope: 'mine' | 'project') {
    setBoardScope(scope);
    if (scope === 'project') void loadProjectThreads(false);
  }

  async function inspectThread(id: string, selection?: { id: string }, quiet = false) {
    const generation = threadMutationGeneration.current;
    const order = ++threadReadOrder.current;
    if (!quiet) threadDetailForeground.current = order;
    // A poll only supersedes a pending selection once it supplies usable detail.
    const current = () => generation === threadMutationGeneration.current && activeThreadID.current === id && mounted.current
      && order >= threadDetailForeground.current && order >= threadDetailApplied.current;
    try {
      const result = await api<{ thread: Thread; jobs?: Job[]; read_only?: boolean; goal?: GoalRef | null }>(`/v1/threads/${encodeURIComponent(id)}`, {}, session.csrf);
      if (!current()) return;
      if (result.thread.id !== id) throw new Error('Request details did not match the requested request.');
      threadDetailApplied.current = order;
      setThread(result.thread);
      setThreadGoal(result.goal ?? null);
      setThreadReadOnly(result.read_only === true);
      setThreadJobs(result.jobs || []);
      const incoming = { thread: result.thread, order };
      setThreadReads((rows) => rows.map((row) => row.thread.id === id ? newestThreadRead(row, incoming) : row));
      const pending = threadSelection.current;
      if (pending?.id === id) setThreadFocus(pending);
    } catch (error) {
      if (quiet) return;
      if (mounted.current && selection && threadSelection.current === selection && (current() || session.role === 'operator')) threadSelection.current = null;
      if (current()) setNotice((error as Error).message);
    }
  }
  // applyOwner shows a saved owner on the open request and on its board cards.
  function applyOwner(id: string, fields: OwnerFields) {
    setThread((current) => current && current.id === id ? { ...current, ...fields } : current);
    setThreadReads((rows) => rows.map((row) => row.thread.id === id ? { ...row, thread: { ...row.thread, ...fields } } : row));
    setProjectThreads((rows) => rows.map((row) => row.id === id ? { ...row, ...fields } : row));
  }
  // applyDueDate shows a saved due date on the open request and on its board cards.
  function applyDueDate(id: string, fields: DueFields) {
    setThread((current) => current && current.id === id ? { ...current, ...fields } : current);
    setThreadReads((rows) => rows.map((row) => row.thread.id === id ? { ...row, thread: { ...row.thread, ...fields } } : row));
    setProjectThreads((rows) => rows.map((row) => row.id === id ? { ...row, ...fields } : row));
  }

  function selectThread(id: string) {
    const selection = { id };
    threadSelection.current = selection;
    if (activeThreadID.current !== id) {
      activeThreadID.current = id;
      threadMutationGeneration.current++;
      setThread(null);
      setThreadJobs([]);
      setThreadPending(false);
    }
    void inspectThread(id, selection);
  }
  const renderedThreadID = thread?.id;
  useEffect(() => {
    const heading = threadHeading.current;
    if (!heading || !mounted.current || !threadFocus || threadFocus !== threadSelection.current || renderedThreadID !== threadFocus.id) return;
    threadSelection.current = null;
    heading.focus({ preventScroll: true });
    heading.scrollIntoView({ behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth', block: 'start' });
    // route is listed so a request sent from Settings is focused once the Requests page draws it.
  }, [threadFocus, renderedThreadID, route]);
  async function appendThread(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const formElement = event.currentTarget; const form = new FormData(formElement);
    // The select is in the form only when two or more agents exist. Its value is always sent then, so Automatic ("") clears the Thread's choice; without it the follow-up inherits.
    const agent = form.get('agent');
    await sendFollowup({ repository: String(form.get('repository') || '').trim(), task: String(form.get('task') || ''), ...(agent === null ? {} : { agent: String(agent) }) }, formElement);
  }
  // postFollowup adds a follow-up Job to a request. body is the JSON follow-up; key keeps a retried send from adding a second Job.
  const postFollowup = (id: string, body: string, key: string) => api<{ job: Job; replayed: boolean }>(`/v1/threads/${encodeURIComponent(id)}/jobs`, { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body }, session.csrf);
  // askCheckFromBoard sends the request page's check follow-up from a finished board card. The card has no project, so the request is read first for it. A failed send keeps its key, so a retry cannot add a second Job.
  async function askCheckFromBoard(id: string) {
    const detail = await api<{ jobs?: Job[] }>(`/v1/threads/${encodeURIComponent(id)}`, {}, session.csrf);
    const repository = [...(detail.jobs ?? [])].reverse().find((job) => job.specification)?.specification?.repository;
    if (!repository) throw new Error('Open the request to ask Factory to check it.');
    const body = JSON.stringify({ repository, task: checkRequestTask });
    if (boardCheckAttempt.current?.thread !== id) boardCheckAttempt.current = { thread: id, key: idempotency() };
    try {
      await postFollowup(id, body, boardCheckAttempt.current.key);
    } catch (error) {
      if ((error as ApiError).code === 'thread_closed') { void refreshThreads('quiet'); throw new Error('This request is already completed.'); }
      throw error;
    }
    boardCheckAttempt.current = null;
    if (!mounted.current) return;
    if (activeThreadID.current === id) { threadMutationGeneration.current++; void inspectThread(id); }
    void refreshThreads('quiet');
    if (boardScope === 'project') void loadProjectThreads(false);
  }
  // Every follow-up goes through here, typed, from the check button, or from Stop and send. A typed follow-up (formElement given) clears its form and saved draft once sent; the check button leaves any draft the person is still writing alone. notice replaces the default sent message. Resolves true once the follow-up was accepted.
  async function sendFollowup(input: { repository: string; task: string; agent?: string }, formElement?: HTMLFormElement, notice?: string): Promise<boolean> {
    if (!thread || activeThreadID.current !== thread.id || thread.completed_at || threadPending) return false;
    const fingerprint = JSON.stringify(input);
    if (!appendAttempt.current || appendAttempt.current.thread !== thread.id || appendAttempt.current.fingerprint !== fingerprint) appendAttempt.current = { thread: thread.id, fingerprint, key: idempotency() };
    const id = thread.id; setThreadPending(true);
    try {
      const result = await postFollowup(id, fingerprint, appendAttempt.current.key);
      // Sent text is cleared even if the person has moved to another Thread meanwhile.
      if (formElement) saveFollowup(id, '');
      if (activeThreadID.current === id && mounted.current) {
        threadMutationGeneration.current++;
        appendAttempt.current = null;
        formElement?.reset();
        noteSent(id, notice ?? (result.replayed ? 'That follow-up was already sent.' : 'Follow-up sent. It appears below.'));
        await inspectThread(id);
        void refreshThreads('quiet');
      }
      return true;
    } catch (error) {
      if (activeThreadID.current === id && mounted.current) {
        if ((error as ApiError).code === 'thread_closed') { await inspectThread(id); setNotice('This request is already completed. Its current state has been refreshed.'); }
        else setNotice((error as Error).message);
      }
      return false;
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  async function completeThread() {
    if (!thread || thread.completed_at || threadPending) return; const id = thread.id; setThreadPending(true);
    try {
      await api(`/v1/threads/${encodeURIComponent(id)}/complete`, { method: 'POST' }, session.csrf);
      if (activeThreadID.current === id && mounted.current) { threadMutationGeneration.current++; setNotice('Request marked complete.', 'success'); await inspectThread(id); }
    } catch (error) {
      if (activeThreadID.current === id && mounted.current) {
        if ((error as ApiError).code === 'thread_closed') { await inspectThread(id); setNotice('This request is already completed. Its current state has been refreshed.'); }
        else setNotice((error as Error).message);
      }
    } finally { if (activeThreadID.current === id && mounted.current) setThreadPending(false); }
  }
  // repeatOnSchedule opens Tasks and schedules with the schedule form filled in from a finished request.
  function repeatOnSchedule(repository: string, task: string) {
    setSchedulePrefill({ repository, task });
    scheduleFocusPending.current = true;
    setScheduleFormKey((value) => value + 1);
    window.location.hash = '#operations';
  }
  async function createSchedule(event: FormEvent<HTMLFormElement>) {
    event.preventDefault(); if (schedulePending) return; setNotice(''); const formElement = event.currentTarget; const form = new FormData(formElement);
    const input = { cron: String(form.get('cron') || '').trim(), repository: String(form.get('repository') || '').trim(), task: String(form.get('task') || '') }; const fingerprint = JSON.stringify(input);
    if (!scheduleAttempt.current || scheduleAttempt.current.fingerprint !== fingerprint) scheduleAttempt.current = { fingerprint, key: idempotency() };
    const key = scheduleAttempt.current.key;
    scheduleKey.current = key;
    setSchedulePending(true);
    try {
      const response = await api<{ schedule: { id: string }; replayed?: boolean }>('/v1/schedules', { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: fingerprint }, session.csrf);
      if (!mounted.current || scheduleAttempt.current?.key !== key) return;
      formElement.reset(); setSchedulePrefill(null); setScheduleFormKey((value) => value + 1); scheduleAttempt.current = null; scheduleKey.current = ''; setSchedulePending(false); setNotice(response.replayed ? `Schedule was already created. It runs ${describeCron(input.cron).replace(/^./, (first) => first.toLowerCase())}.` : `Schedule created. It runs ${describeCron(input.cron).replace(/^./, (first) => first.toLowerCase())}.`, 'success'); await refreshSchedules();
    } catch (error) { if (mounted.current && scheduleAttempt.current?.key === key) setNotice((error as Error).message); }
    finally { if (mounted.current && scheduleKey.current === key) setSchedulePending(false); }
  }

  const notificationLabel = (item: Notification) => { const match = threads.find((row) => row.id === item.thread_id); return match ? threadLabel(match) : `Request from ${date(item.created_at)}`; };
  const threadRepository = [...threadJobs].reverse().find((job) => job.specification)?.specification?.repository ?? '';
  // The thread's last explicit choice: the latest Job's requested agent, or Automatic when it asked for none.
  const threadAgent = threadJobs.at(-1)?.requested_agent ?? '';
  // The request-level state the page shows: a stop being applied, the latest Job waiting for a Worker, and a question waiting for the owner.
  const threadStopping = threadJobs.some((job) => job.stopping);
  const latestJob = threadJobs[threadJobs.length - 1];
  const threadWaiting = latestJob?.status === 'queued';
  // The submitter, the owner or an operator may change the open request's owner and due date.
  const threadMetaEditable = !!thread && (!threadReadOnly || session.role === 'operator' || thread.owner_mine === true);
  const answerPending = !!thread && !thread.completed_at && !!latestJob?.awaiting_answer;
  // While a follow-up waits for a Worker, its form stays folded until the owner asks for it. Holds the Thread id whose form was opened. The saved draft is restored whenever the textarea mounts.
  const [followupOpen, setFollowupOpen] = useState<string | null>(null);
  const followupThread = thread?.id ?? '';
  // The callback is stable per Thread, so React does not re-run it on every render and overwrite what the owner is typing.
  const restoreFollowup = useCallback((field: HTMLTextAreaElement | null) => { if (field && followupThread) field.value = loadFollowup(followupThread); }, [followupThread]);
  // A new operator with a ready AI model and no requests is offered one ready-made request to the practice project.
  // threadPagination gains extended after the first list read, so the offer never shows before the list is known.
  const firstRequest = session.role === 'operator' && session.execution_ready === true && !firstRequestID && 'extended' in threadPagination
    && threads.length === 0 && (session.repositories ?? []).includes(practiceProject)
    ? <FirstRequestOffer onSend={async (task, key) => {
      setFirstRequestID(await queueDraft({ repository: practiceProject, task }, key) ?? '');
      window.location.hash = '#workbench';
    }}/> : null;
  const readiness = session.execution_ready === false ? <section className="panel readiness" role="status"><h2>Next step: choose an AI model</h2><p>Tasks can start once an AI model is set up. <a href="#harness">Open AI model settings</a> to choose, check, and confirm it.</p><p className="muted">Never paste passwords or API keys (secret keys for online services) into a task.</p></section> : null;

  if (sessionLoaded && session.authenticated && session.must_change_password)
    return <ChoosePasswordPage csrf={session.csrf || ''} onChanged={() => void finishPasswordChange()} onSignOut={() => void logout()} />;
  if (!sessionLoaded) return <><header className="topbar"><div className="brand-group"><a className="brand" href="/ui">Factory</a></div></header><main><p className="session-opening" role="status">Opening Factory…</p></main></>;
  if (!session.authenticated)
    return (
      <>
        <header className="topbar">
          <div className="brand-group">
            <a className="brand" href="/ui">
              Factory
            </a>
            <span>Sign in</span>
          </div>
        </header>
        <main>
          {secondStep ? (
            <SignInCode<Session>
              onSignedIn={(signedIn) => { setSecondStep(false); setLoginError(''); setSession({ ...signedIn, password_login: session.password_login }); }}
              onStartOver={(message) => { setSecondStep(false); setLoginError(message); }}
            />
          ) : (
          <section className="panel narrow" aria-labelledby="login-title">
            <p className="eyebrow">FACTORY ACCESS</p>
            <h1 id="login-title">Sign in</h1>
            <p className="sign-in-notice" role="status">{signInNotice}</p>
            {loginHint && (
              <p className="notice success" role="status">
                {loginHint}
              </p>
            )}
            <p className="muted">
              {session.password_login
                ? 'Use your Factory username and password.'
                : 'Use your enabled account token. It is held only in this form and is not saved.'}
            </p>
            <form onSubmit={login}>
              {session.password_login && (
                <>
                  <label htmlFor="username">Username</label>
                  <input
                    id="username"
                    name="username"
                    autoComplete="username"
                    required
                    maxLength={64}
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                  />
                </>
              )}
              <label htmlFor="token">{session.password_login ? 'Password' : 'Access token'}</label>
              <input
                id="token"
                name={session.password_login ? 'password' : 'token'}
                type="password"
                autoComplete="current-password"
                maxLength={1024}
                required
                value={token}
                onChange={(e) => setToken(e.target.value)}
              />
              <button type="submit" disabled={loginPending}>
                Sign in
              </button>
            </form>
            <ProviderButtons providers={session.sign_in_providers ?? []} pending={providerPending} onChoose={(provider) => void providerSignIn(provider)} onBack={clearProviderPending} />
            <p className="error" role="alert">
              {loginError}
            </p>
            <InstallApp place="sign-in" />
          </section>
          )}
        </main>
      </>
    );

  const current: Route = session.role === 'submitter' && route !== 'digest' && route !== 'goals' && route !== 'goal' && route !== 'account' ? 'workbench' : route;
  // A Goal page is listed under Goals in the navigation.
  const navPage: Route = current === 'goal' ? 'goals' : current === 'notebook' ? 'notebooks' : current;
  const pages: [Route, string][] = notebookFirst
    ? [['notebooks', 'Notebooks'], ['digest', 'This week'], ['workbench', 'Requests'], ['goals', 'Goals'], ['operations', 'Tasks and schedules'], ['harness', 'Settings']]
    : [['workbench', 'Requests'], ['goals', 'Goals'], ['notebooks', 'Notebooks'], ['digest', 'This week'], ['operations', 'Tasks and schedules'], ['harness', 'Settings']];
  // Every signed-in page shares one frame so navigation and styling stay consistent.
  const cr = changeRequest(session.provider);
  const folderNames = session.folder_projects ?? [];
  const frame = (content: ReactNode) => (
    <ChangeRequestContext.Provider value={cr}>
    <FolderProjectsContext.Provider value={folderNames}>
    <ProjectSourceContext.Provider value={projectSource}>
      <div className="workbench">
        <aside className="workspace-rail" aria-label="Workspace navigation">
          <a className="workspace-logo" href="/ui" aria-label="Factory home">
            f<span>Factory</span>
          </a>
          {(current === 'workbench' || session.role === 'submitter') && (
            <>
              <p className="rail-caption">Workspace</p>
              <a
                className={`rail-link${current === 'workbench' ? ' is-current' : ''}`}
                href="#threads-title"
                aria-current={current === 'workbench' ? 'page' : undefined}
              >
                Requests <span>01</span>
              </a>
              {session.role === 'submitter' && (
                <a className="rail-link" href="#inbox-title">
                  Inbox <span>02</span>
                </a>
              )}
            </>
          )}
          {session.role === 'submitter' && (
            <a
              className={`rail-link${navPage === 'goals' ? ' is-current' : ''}`}
              href="#goals"
              aria-current={navPage === 'goals' ? 'page' : undefined}
            >
              Goals
            </a>
          )}
          {session.role === 'submitter' && (
            <a
              className={`rail-link${current === 'digest' ? ' is-current' : ''}`}
              href="#digest"
              aria-current={current === 'digest' ? 'page' : undefined}
            >
              This week
            </a>
          )}
          <div className="rail-footer">
            <span className="workspace-dot" />
            Personal workspace<p>Describe the work you need, then follow it here.</p>
          </div>
        </aside>
        <header className="topbar">
          <div className="brand-group">
            <a className="brand" href="/ui">
              Factory
            </a>
            <span>{pages.find(([key]) => key === navPage)?.[1] ?? (current === 'account' ? 'Your account' : '')}</span>
          </div>
          {session.role === 'operator' && (
            <nav className="page-nav" aria-label="Pages">
              {pages.map(([key, label]) => (
                <a key={key} href={`#${key}`} aria-current={navPage === key ? 'page' : undefined}>
                  {label}
                </a>
              ))}
            </nav>
          )}
          <div className="topbar-account">
            <ThemeSwitch />
            <InstallApp place="header" />
            {session.sign_in_off ? (
              <span className="sign-in-off" title="Factory can be opened only from this computer, so it does not ask for a password.">
                Sign-in is off on this computer
              </span>
            ) : (
              <>
                {session.password_login && (
                  <a className="topbar-account-link" href="#account" aria-current={current === 'account' ? 'page' : undefined}>
                    Account
                  </a>
                )}
                <button
                  className="quiet"
                  type="button"
                  onClick={() => {
                    if (allowLeave()) void logout();
                  }}
                >
                  Sign out
                </button>
              </>
            )}
          </div>
        </header>
        <main>
          {setupNotice && (
            <p className="notice success" role="status">
              {setupNotice}
            </p>
          )}
          {content}
        </main>
      </div>
    </ProjectSourceContext.Provider>
    </FolderProjectsContext.Provider>
    </ChangeRequestContext.Provider>
  );
  if (current === 'digest') return frame(<WeeklyDigest />);
  if (current === 'account') return frame(<><TwoStepSettings key={`two-step-${session.csrf}`} csrf={session.csrf || ''} /><LinkedSignIns key={`sign-ins-${session.csrf}`} csrf={session.csrf || ''} /></>);
  if (current === 'goals') return frame(<GoalsPage csrf={session.csrf || ''} repositories={session.repositories}/>);
  if (current === 'notebooks') return frame(<NotebooksPage csrf={session.csrf || ''}/>);
  if (current === 'notebook') return frame(<NotebookScreen csrf={session.csrf || ''} hash={goalHash} setup={{ role: session.role, blocked: session.execution_ready === false, refresh: refreshReadiness }}/>);
  if (current === 'goal') { const goalID = goalIDFromHash(goalHash); return frame(<GoalPage key={goalID} csrf={session.csrf || ''} id={goalID}/>); }
  if (current === 'workbench') return frame(
    <>
      {session.role === 'operator' && <SetupSummary needs={setupNeeds(session.execution_ready, session.repositories ?? [])}/>}
      {session.role === 'operator' && readiness}
      {firstRequest}
      {session.role === 'operator' && (
        <StartChoice
          repositories={session.repositories ?? []}
          folders={session.folder_projects ?? []}
          quiet={Boolean(firstRequest)}
          fallback={!(session.repositories ?? []).some((name) => name !== 'local') ? <FirstRunCard quiet={Boolean(firstRequest)} /> : null}
        />
      )}
      <div className="welcome requests-welcome">
        <div>
          <h1>Requests</h1>
          <p className="muted">Turn an idea into a task. Follow the work, then pick up where you left off.</p>
        </div>
        <button
          className="secondary"
          type="button"
          onClick={() => {
            void refreshThreads();
            if (thread) void inspectThread(thread.id);
          }}
        >
          Refresh
        </button>
      </div>
      <div className={`notice ${noticeTone}`} role="status" aria-live="polite">
        {notice}
      </div>
      <section className="panel threads-panel owner-board" aria-labelledby="threads-title">
        <div className="section-heading">
          <h2 id="threads-title">{boardScope === 'project' ? 'Requests on this project' : 'Your requests'}</h2>
        </div>
        <div className={`board-review-layout${thread ? ' has-selection' : ''}`}>
          <div className="board-surface">
            <ThreadBoard
              key={session.csrf}
              threads={boardScope === 'project' ? projectThreads : threads}
              people={people}
              morePages={boardScope === 'project' ? projectHasMore : threadPagination.page.has_more}
              scope={boardScope}
              onScope={session.role === 'submitter' ? chooseScope : undefined}
              agents={session.agents}
              selectedID={thread?.id}
              onSelect={selectThread}
              onQueue={async (request, key, goalID) => { await queueDraft(request, key, goalID); }}
              onAskCheck={askCheckFromBoard}
              queueBlocked={session.execution_ready === false}
              queueSetup={<DraftSetup role={session.role} csrf={session.csrf || ''} onReady={refreshReadiness} />}
              repositories={session.repositories}
            />
            {boardScope === 'mine' && (
              <div className="thread-pagination">
                {(threadPagination.page.has_more || threadPagination.extended) && (
                  <button
                    className="secondary"
                    type="button"
                    aria-disabled={Boolean(threadLoading || threadPagination.expired || !threadPagination.page.has_more)}
                    onClick={() => {
                      if (!threadLoading) void refreshThreads('older');
                    }}
                  >
                    Load older requests
                  </button>
                )}
                <span role="status" className="muted">
                  {threadLoading ||
                    threadPageError ||
                    (threadPagination.expired
                      ? 'This page link expired. Select Refresh to restart from the newest requests.'
                      : threadPagination.extended && !threadPagination.page.has_more
                        ? `No older requests in this view. ${threads.length} loaded.`
                        : threadPagination.extended
                          ? `${threads.length} ${threads.length === 1 ? 'request' : 'requests'} loaded.`
                          : '')}
                </span>
              </div>
            )}
            {boardScope === 'project' && (
              <div className="thread-pagination">
                {projectHasMore && (
                  <button className="secondary" type="button" disabled={!!projectStatus} onClick={() => void loadProjectThreads(true)}>
                    Load older requests
                  </button>
                )}
                <span role="status" className="muted">
                  {projectStatus || threadPageError}
                </span>
              </div>
            )}
          </div>
          <section className="thread-review" aria-label="Request review">
            <div className="thread-result" aria-live="polite">
              {thread && (
                <>
                  <div className="review-header">
                    <p className="review-kicker">Request</p>
                    <button
                      type="button"
                      className="secondary review-close"
                      aria-label="Close request review"
                      onClick={() => {
                        const id = thread.id;
                        activeThreadID.current = '';
                        threadSelection.current = null;
                        setThreadFocus(null);
                        setThread(null);
                        setThreadJobs([]);
                        window.requestAnimationFrame(() => {
                          document.querySelector<HTMLButtonElement>(`[data-thread-id="${CSS.escape(id)}"]`)?.focus();
                        });
                      }}
                    >
                      Back to board
                    </button>
                  </div>
                  <h2 ref={threadHeading} tabIndex={-1} data-current-thread={thread.id}>
                    {threadLabel(thread)}
                  </h2>
                  <p
                    className={`status ${threadStopping ? 'stopping' : threadWaiting && thread.status === 'in_progress' ? 'queued' : thread.status}`}
                  >
                    {'Request status: '}
                    {threadWords({ status: thread.status, stopping: threadStopping, queued: threadWaiting, check: jobCheckWarning(latestJob) })}
                  </p>
                  {thread.id === firstRequestID && thread.status === 'in_progress' && <p className="notice success" role="status">Sent. Factory will start shortly; progress shows here.</p>}
                  {threadWaiting && latestJob && progressLine(latestJob) && (
                    <p className="muted" role="status">
                      {progressLine(latestJob)}
                    </p>
                  )}
                  {narrow && (
                    <p className="thread-meta-line">
                      Owner: {ownerLabel(thread)}
                      {' · '}
                      {thread.due_date ? <>Due date: <DueSummary due={thread.due_date} done={thread.status === 'done'} /></> : 'No due date'}
                    </p>
                  )}
                  {/* On a phone the owner and due date editors fold away under one line, so the work comes first. */}
                  <PhoneFold key={thread.id} className="thread-meta-fold" summary="Change owner or due date" fold={threadMetaEditable}>
                    <ThreadOwnerControl
                      threadID={thread.id}
                      fields={thread}
                      people={people}
                      canChange={threadMetaEditable}
                      csrf={session.csrf || ''}
                      changed={(fields: OwnerFields) => applyOwner(thread.id, fields)}
                      showLabel={!narrow}
                    />
                    <ThreadDueDateControl
                      key={thread.id}
                      threadID={thread.id}
                      due={thread.due_date}
                      done={thread.status === 'done'}
                      canChange={threadMetaEditable}
                      csrf={session.csrf || ''}
                      changed={(fields: DueFields) => applyDueDate(thread.id, fields)}
                      showLabel={!narrow}
                    />
                  </PhoneFold>
                  {threadReadOnly ? (
                    <TeammateJobs jobs={threadJobs} />
                  ) : (
                    threadJobs.map((job, index) => {
                      const askForCheck =
                        !threadReadOnly &&
                        !thread.completed_at &&
                        !!threadRepository &&
                        index === threadJobs.length - 1 &&
                        job.status === 'succeeded' &&
                        checkVerdict(job).tone === 'unchecked' &&
                        !job.awaiting_answer;
                      const jobStopping = !!job.stopping && (job.status === 'running' || job.status === 'queued');
                      const pendingAnswer = !!job.awaiting_answer && index === threadJobs.length - 1 && !thread.completed_at;
                      const answered = !!job.awaiting_answer && index < threadJobs.length - 1;
                      const stoppedHere = (job.status === 'failed' || job.status === 'canceled' || !!job.interrupted) && index === threadJobs.length - 1;
                      // Start again shows wherever Continue this request does, and repeats this attempt's own task.
                      const canStartAgain = stoppedHere && !thread.completed_at && !answerPending && !!threadRepository && !!job.specification?.task;
                      const startAgain = canStartAgain && (
                        <StartAgain
                          busy={threadPending}
                          start={() => sendFollowup({ repository: threadRepository, task: job.specification!.task })}
                        />
                      );
                      return (
                        <article className="thread-job" key={job.id}>
                          <strong>{index === 0 ? 'First request' : `Follow-up request ${index}`}</strong>
                          {(threadJobs.length > 1 || job.status !== 'succeeded' || pendingAnswer) && (
                            <span
                              className={`status ${jobStopping ? 'stopping' : pendingAnswer ? 'needs_answer' : jobStatusClass(job)}`}
                            >
                              {jobStopping ? 'Stopping' : pendingAnswer ? 'Needs your answer' : jobStatusWords(job)}
                            </span>
                          )}
                          {job.interrupted && <p className="interrupted-note">{interruptedWords}</p>}
                          {progressLine(job) && !(job.status === 'queued' && index === threadJobs.length - 1) && (
                            <p className="muted">{progressLine(job)}</p>
                          )}
                          {job.agent && <p className="job-agent">Done by {job.agent}</p>}
                          {session.role === 'submitter' &&
                            index === threadJobs.length - 1 &&
                            (job.status === 'queued' || job.status === 'running') &&
                            !job.interrupted && (
                              <StopRequest
                                key={job.id}
                                job={job}
                                busy={threadPending}
                                cancel={(id) =>
                                  api(`/v1/jobs/${encodeURIComponent(id)}/cancel`, { method: 'POST' }, session.csrf).then(() => undefined)
                                }
                                readStatus={(id) =>
                                  api<Job>(`/v1/jobs/${encodeURIComponent(id)}`, {}, session.csrf).then((latest) => latest.status)
                                }
                                sendFollowup={(text, notice) =>
                                  sendFollowup({ repository: threadRepository, task: text }, undefined, notice)
                                }
                                refresh={() => inspectThread(thread.id)}
                              />
                            )}
                          {isNotebookJob(job) && job.status === 'succeeded' && !!job.changes?.length && job.specification && (
                            <NotebookReview
                              name={job.specification.repository}
                              jobID={job.id}
                              csrf={session.csrf || ''}
                              operator={session.role === 'operator'}
                              level={3}
                              threadID={thread.id}
                            />
                          )}
                          {job.specification && (
                            <section className="submitted-specification">
                              <h3>What you asked for</h3>
                              <p className="muted">
                                {isNotebookJob(job) ? `Notebook: ${job.specification.repository}` : `Project: ${repositoryLabel(job.specification.repository, folderNames)}`}
                              </p>
                              <p className="specification-text">{job.specification.task}</p>
                            </section>
                          )}
                          {job.reply && (
                            <div className="safe-outcome">
                              <h3>Agent's reply</h3>
                              <div className="task-reply"><Markdown source={job.reply} shift={3} breaks /></div>
                              {job.reply_truncated && <p className="muted">Reply truncated.</p>}
                            </div>
                          )}
                          {job.awaiting_answer && pendingAnswer && session.role === 'submitter' && (
                            <AnswerBox
                              question={job.awaiting_answer.question}
                              busy={threadPending}
                              send={(text) =>
                                sendFollowup(
                                  { repository: threadRepository, task: text },
                                  undefined,
                                  'Answer sent. The agent is working on it.',
                                )
                              }
                            />
                          )}
                          {job.awaiting_answer && answered && (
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
                              <p className={`check-headline ${checkVerdict(job).tone}`}>{checkVerdict(job).text}</p>
                              {job.verification.checks?.map((check) => (
                                <Fragment key={check.name}>
                                  <p>{checkSentence(check, false)}</p>
                                  {check.detail && <p className="check-detail">{check.detail}</p>}
                                </Fragment>
                              ))}
                              <CheckCommands checks={job.verification.checks} />
                              {shownLimitations(job).map((limitation) => (
                                <p className="muted" key={limitation}>
                                  {limitationWords[limitation] ?? limitation}
                                </p>
                              ))}
                              {job.status === 'succeeded' && checkVerdict(job).tone === 'unchecked' && !job.awaiting_answer && (
                                <p className="check-next">
                                  <strong>What to do next:</strong> {uncheckedNextStep(job, askForCheck, cr.noun)}
                                </p>
                              )}
                              {stoppedHere && (
                                <p className="check-next">
                                  <strong>What to do next:</strong> {stoppedNextStep(job, !thread.completed_at, canStartAgain)}
                                </p>
                              )}
                              {startAgain}
                            </div>
                          )}
                          {stoppedHere && !(job.verification && !isNotebookJob(job)) && (
                            <>
                              <p className="check-next">
                                <strong>What to do next:</strong> {stoppedNextStep(job, !thread.completed_at, canStartAgain)}
                              </p>
                              {startAgain}
                            </>
                          )}
                          {askForCheck && (
                            <p>
                              <button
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
                          {job.folder_result &&
                            !isNotebookJob(job) &&
                            (!isUnfinishedJob(job) ||
                              (session.role === 'operator' && (job.folder_result.applied || job.folder_result.undone))) && (
                              <FolderResultLine
                                jobID={job.id}
                                result={job.folder_result}
                                operator={session.role === 'operator'}
                                unfinished={isUnfinishedJob(job)}
                                csrf={session.csrf || ''}
                                refresh={() => void inspectThread(thread.id)}
                              />
                            )}
                          {!isNotebookJob(job) && (
                            <ChangedFiles
                              job={job}
                              operator={session.role === 'operator'}
                              source={projectSource}
                              singleAttempt={threadJobs.length === 1}
                            />
                          )}
                          {(session.role === 'submitter' || session.role === 'operator') &&
                            index === threadJobs.length - 1 &&
                            job.status === 'succeeded' &&
                            job.specification && (
                              <SaveAsTemplate
                                csrf={session.csrf || ''}
                                project={job.specification.repository}
                                task={job.specification.task}
                                agent={job.requested_agent ?? ''}
                                agents={session.agents}
                              />
                            )}
                          {session.role === 'operator' &&
                            !threadReadOnly &&
                            index === threadJobs.length - 1 &&
                            job.status === 'succeeded' &&
                            job.specification &&
                            !isNotebookJob(job) && (
                              <p className="repeat-schedule">
                                <button
                                  type="button"
                                  className="secondary"
                                  onClick={() =>
                                    repeatOnSchedule(
                                      job.specification!.repository,
                                      (threadJobs[0].specification ?? job.specification!).task,
                                    )
                                  }
                                >
                                  Repeat on a schedule
                                </button>
                              </p>
                            )}
                          <details className="technical-details">
                            <summary>More details</summary>
                            <p className="job-meta">
                              Started {date(job.created_at)} · Updated {date(job.updated_at)}
                            </p>
                            <p className="job-meta">
                              <span className="job-id">ID {job.id}</span>
                              {index === 0 && (
                                <>
                                  {' · Request '}<code>{thread.id}</code>
                                </>
                              )}
                            </p>
                          </details>
                        </article>
                      );
                    })
                  )}
                </>
              )}
            </div>
            {thread && !threadReadOnly && !thread.completed_at && !answerPending && (
              <section className="thread-controls" aria-label="Current request actions">
                {threadWaiting && followupOpen !== thread.id ? (
                  threadStopping ? (
                    <p className="muted">You can send new instructions once the request has stopped.</p>
                  ) : (
                    <button type="button" className="secondary" onClick={() => setFollowupOpen(thread.id)}>
                      Send more instructions
                    </button>
                  )
                ) : (
                  <>
                    <h3>Continue this request</h3>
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
                        onChange={(event) => {
                          if (thread) saveFollowup(thread.id, event.currentTarget.value);
                        }}
                      />
                      {threadStopping && (
                        <p className="muted" id="followup-stopping-reason">
                          You can send new instructions once the request has stopped.
                        </p>
                      )}
                      <button
                        type="submit"
                        disabled={threadPending || threadStopping}
                        aria-describedby={threadStopping ? 'followup-stopping-reason' : undefined}
                      >
                        Send follow-up
                      </button>
                    </form>
                  </>
                )}
              </section>
            )}
            {session.role === 'operator' && thread && !thread.completed_at && (
              <section className="thread-controls" aria-label="Operator request actions">
                <h3>Complete this request</h3>
                <p className="muted">Marks this request complete. Work already done is kept.</p>
                <button type="button" className="secondary" disabled={threadPending} onClick={() => void completeThread()}>
                  Mark request complete
                </button>
              </section>
            )}
            {thread && (
              <ThreadGoalControl
                threadID={thread.id}
                repository={threadRepository}
                goal={threadGoal}
                csrf={session.csrf || ''}
                owner={!threadReadOnly}
                changed={setThreadGoal}
              />
            )}
            {!thread && (
              <div className="review-placeholder">
                <p className="review-kicker">Request review</p>
                <h3>No request selected</h3>
                <p>
                  {boardScope === 'project'
                    ? 'Select a card on the board to see its outcome. Teammate requests are read only.'
                    : 'Select a card on the board to see its task, replies, and outcome, and to send a follow-up.'}
                </p>
              </div>
            )}
          </section>
        </div>
      </section>
      {/* Notification choices follow the board and the request review, so on a phone the work is not pushed down. */}
      <div id="alerts"><NotificationChoices alerts={alerts} csrf={session.csrf ?? ''} operator={session.role === 'operator'} /></div>
      <RequestTemplatesPanel csrf={session.csrf || ''} repositories={session.repositories} agents={session.agents} />
      {session.role === 'submitter' && (
        <section className="panel threads-panel" aria-labelledby="inbox-title">
          <div className="section-heading">
            <h2 id="inbox-title">Inbox</h2>
          </div>
          <div className="notification-list" aria-live="polite">
            {notifications.length ? (
              notifications.map((item) => (
                <article className="thread-row" key={item.id}>
                  <button className="thread-select" type="button" title={item.thread_id} onClick={() => selectThread(item.thread_id)}>
                    {notificationLabel(item)}
                  </button>
                  <span className={`status ${item.status}`}>{statusWords(item.status)}</span>
                  <span className="job-meta">Completed {date(item.created_at)}</span>
                </article>
              ))
            ) : (
              <p className="empty">No finished requests yet. A notice appears here when all the work on a request is done.</p>
            )}
          </div>
        </section>
      )}
    </>,
  );

  // Each card's key is its own, so React removes every card when the page changes; shared keys left cards behind.
  if (route === 'harness') return frame(<>
    {session.role === 'operator' && <SetupChecklist key={`setup-${session.csrf}`} csrf={session.csrf || ''} executionReady={session.execution_ready} repositories={session.repositories ?? []} folders={session.folder_projects ?? []} github={projectSource?.github} alertsOn={alerts.enabled}/>}
    <HarnessSettings key={`harness-${session.csrf}`} csrf={session.csrf || ''} onReady={refreshReadiness} />
    {firstRequest && <div className="narrow">{firstRequest}</div>}
    <div id="add-project">
    {session.role === 'operator' && <GitLinkSettings key={`link-${session.csrf}`} csrf={session.csrf || ''} onProjectsChanged={() => void refreshReadiness()} />}
    {session.role === 'operator' && <FolderSettings key={`folder-${session.csrf}`} csrf={session.csrf || ''} onProjectsChanged={() => void refreshReadiness()} />}
    {session.role === 'operator' && <GitHubSettings key={`github-${session.csrf}`} csrf={session.csrf || ''} onRepositoriesChanged={() => void refreshReadiness()} />}
    </div>
    {session.role === 'operator' && <TeammatesSettings key={`teammates-${session.csrf}`} csrf={session.csrf || ''} />}
    {session.role === 'operator' && <IssueIntakeSettings key={`intake-${session.csrf}`} csrf={session.csrf || ''} />}
    {session.role === 'operator' && <ProjectChecksSettings key={`checks-${session.csrf}`} csrf={session.csrf || ''} projects={session.repositories ?? []} folders={session.folder_projects ?? []}/>}
  </>);
  return frame(
    <>
      {readiness}
      <div className="welcome">
        <div>
          <h1>Tasks and schedules</h1>
          <p className="muted">Send one-off requests, check recent requests and schedules, and look into anything that needs attention.</p>
        </div>
        <button
          className="secondary"
          type="button"
          onClick={() => {
            void refreshJobs();
            void refreshSchedules();
            setRecoveryRefresh((current) => current + 1);
          }}
        >
          Refresh
        </button>
      </div>
      <div className={`notice ${noticeTone}`} role="status" aria-live="polite">
        {notice}
      </div>
      <div className="layout">
        <section className="panel admission" aria-labelledby="admit-title">
          <h2 id="admit-title">Send a request</h2>
          <form onSubmit={admit}>
            <RepositoryField id="repository" label="Project" repositories={session.repositories} />
            <ResultDestination />
            <StartFromTemplate id="template" />
            <AgentField id="agent" agents={session.agents} />
            <label htmlFor="task">Task</label>
            <textarea id="task" name="task" rows={6} maxLength={262144} required />
            <button
              type="submit"
              disabled={admissionPending || session.execution_ready === false}
              className={session.execution_ready === false ? 'setup-blocked' : undefined}
              aria-describedby={session.execution_ready === false ? 'job-setup-help' : undefined}
            >
              {admissionPending ? 'Sending…' : 'Send request'}
            </button>
            {session.execution_ready === false && (
              <p id="job-setup-help" className="muted disabled-reason">
                {setupBlockedReason}
              </p>
            )}
          </form>
          {session.execution_ready === false && (
            <DraftSetup role={session.role} csrf={session.csrf || ''} onReady={refreshReadiness} kept="Your request stays as it is." />
          )}
        </section>
        <section className="panel jobs-panel" aria-labelledby="jobs-title">
          <div className="section-heading">
            <h2 id="jobs-title">Recent requests</h2>
            <span className="muted" role="status">
              {loading}
            </span>
          </div>
          <RecentRequests jobs={jobs} onOpen={(id) => void inspect(id)} />
        </section>
      </div>
      <RecoveryCount refresh={recoveryRefresh} csrf={session.csrf || ''} />
      <section className="panel schedules-panel" aria-labelledby="schedules-title">
        <div className="section-heading">
          <h2 id="schedules-title">Schedules</h2>
          <span className="muted" role="status">
            {scheduleLoading}
          </span>
        </div>
        <p className="muted">
          A schedule sends the same task again and again, for example every weekday morning. Each run appears under Recent runs.
        </p>
        {schedulePrefill && (
          <p className="schedule-prefill" role="status">
            Filled in from your request. Choose how often it runs, then select Create schedule.
          </p>
        )}
        <form key={scheduleFormKey} className="schedule-form" onSubmit={createSchedule}>
          <SchedulePicker id="schedule" />
          <RepositoryField
            id="schedule-repository"
            label="Project"
            repositories={session.repositories}
            defaultValue={schedulePrefill?.repository}
          />
          <label htmlFor="schedule-task">Task</label>
          <textarea id="schedule-task" name="task" rows={4} maxLength={262144} required defaultValue={schedulePrefill?.task} />
          <button id="schedule-submit" type="submit" disabled={schedulePending}>
            Create schedule
          </button>
        </form>
        <div className="schedule-list" aria-live="polite">
          {schedules.length ? (
            schedules.map((schedule) => (
              <ScheduleCard
                key={schedule.id}
                schedule={schedule}
                repositories={session.repositories}
                revision={scheduleRevision}
                csrf={session.csrf || ''}
                onInspect={(id) => void inspect(id)}
                onRefresh={refreshSchedules}
                onError={setNotice}
              />
            ))
          ) : (
            <p className="empty">No schedules are configured.</p>
          )}
        </div>
      </section>
      {detail && (
        <JobDetail
          key={detail.job.id}
          job={detail.job}
          history={detail.history}
          csrf={session.csrf || ''}
          onRefresh={() => {
            void refreshJobs();
          }}
          onError={setNotice}
        />
      )}
      <WorkerSessions csrf={session.csrf || ''} />
    </>,
  );
}

// TeammateJobs shows a teammate's request: the pull request, What changed and the checks. It shows no reply, question, agent, progress or controls.
function TeammateJobs({ jobs }: { jobs: Job[] }) {
  return <>
    <div className="teammate-callout" role="note"><strong>Read only.</strong> A teammate made this request, so you can see its result but not change it.</div>
    {jobs.map((job, index) => <article className="thread-job teammate-job" key={job.id}>
      <strong>{index === 0 ? 'First request' : `Follow-up request ${index}`}</strong>
      <span className={`status ${jobStatusClass(job)}`}>{jobStatusWords(job)}</span>
      {job.interrupted && <p className="interrupted-note">{interruptedWords}</p>}
      <span className="job-meta">Started {date(job.created_at)} · Updated {date(job.updated_at)}</span>
      {job.verification && <div className="safe-outcome"><h3>How it was checked</h3><p className={`check-headline ${checkVerdict(job).tone}`}>{checkVerdict(job).text}</p>{job.verification.checks?.map((check) => <Fragment key={check.name}><p>{checkSentence(check, false)}</p>{check.detail && <p className="check-detail">{check.detail}</p>}</Fragment>)}<CheckCommands checks={job.verification.checks}/></div>}
      {job.folder_result && !isNotebookJob(job) && !isUnfinishedJob(job) && <FolderResultLine jobID={job.id} result={job.folder_result} operator={false} csrf="" refresh={() => undefined}/>}
      <ChangedFiles job={job} teammate/>
    </article>)}
  </>;
}

function RecoveryCount({ refresh, csrf }: { refresh: number; csrf: string }) {
  const [count, setCount] = useState<number | 'loading' | 'unavailable'>('loading');
  const [attempt, setAttempt] = useState(0);
  const [retrying, setRetrying] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    setCount('loading');
    async function load() {
      try {
        const summary = await api<{ recovery_needed?: unknown } | null>('/v1/operations', { signal: controller.signal });
        if (controller.signal.aborted) return;
        const value = summary?.recovery_needed;
        setCount(typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : 'unavailable');
      } catch {
        if (!controller.signal.aborted) setCount('unavailable');
      }
    }
    void load().finally(() => { if (!controller.signal.aborted) setRetrying(false); });
    return () => controller.abort();
  }, [refresh, attempt]);

  return <section className="panel" aria-labelledby="recovery-count-title">
    <div className="section-heading"><h2 id="recovery-count-title">Requests needing recovery</h2><span role="status">{count === 'loading' ? 'Loading…' : count === 'unavailable' ? 'Not loaded' : count}</span></div>
    <HelperStatus csrf={csrf} refresh={refresh} />
    {(count === 'unavailable' || retrying) && <p className="muted">Factory could not load this count. <button type="button" className="secondary" disabled={retrying} onClick={() => { setRetrying(true); setAttempt((value) => value + 1); }}>Try again</button></p>}
    <p className="muted">A request needs recovery when Factory restarted while its work was running. Factory does not run it again, because it may already have changed something outside Factory. If the count is above 0, open each request under Recent requests and check what it did before choosing a recovery action.</p>
  </section>;
}

type HelperCheck = { worker_online?: boolean; helper_checked_at?: string | null; helper_mode?: 'in_process' | 'separate'; execution_ready?: boolean };
type HelperLine = { tone: 'ok' | 'warn' | 'neutral'; text: string; link?: { label: string; href: string } };

const helperName = "Factory's helper, the program that carries out requests,";
const helperRetryLimit = 3;
// helperFreshSeconds matches the server's worker_online window, so contact inside it is never called stale.
const helperFreshSeconds = 15;

// helperStatusLine words the helper state from the server snapshot; the age is read from the browser clock.
// worker_online is the server's own freshness rule. An in-process helper sends no reports, so its line describes whether the server can take requests.
function helperStatusLine(check: HelperCheck, now: number): HelperLine {
  if (check.helper_mode === 'in_process') {
    if (check.execution_ready) return { tone: 'ok', text: `${helperName} is part of this server and takes requests while Factory is running.` };
    return { tone: 'warn', text: `${helperName} is part of this server, but AI model setup is not finished, so requests cannot be sent yet.`, link: { label: 'Finish setup in AI model settings', href: '#harness' } };
  }
  if (!check.helper_checked_at) return { tone: 'neutral', text: "Factory has had no check-in from a separate helper, the program that carries out requests, since this server started. Not every helper checks in here; open a request under Recent requests to see whether it ran." };
  const seconds = Math.max(0, Math.floor((now - Date.parse(check.helper_checked_at)) / 1000));
  if (check.worker_online) return { tone: 'ok', text: `${helperName} is running. It checked in ${plural(seconds, 'second')} ago.` };
  // A recent report that does not match the server's settings revision is contact without confirmation: never call it "not checked in".
  if (seconds < helperFreshSeconds) return { tone: 'warn', text: `${helperName} checked in ${plural(seconds, 'second')} ago, but its AI model settings are not confirmed yet.`, link: { label: 'Open AI model settings', href: '#harness' } };
  const since = seconds < 120 ? plural(seconds, 'second') : plural(Math.floor(seconds / 60), 'minute');
  return { tone: 'warn', text: `${helperName} has not checked in for ${since}. Check that its process is still running.` };
}

// HelperStatus polls the snapshot while the page is visible, keeps the last good answer through brief failures, and ignores responses that arrive out of order.
function HelperStatus({ csrf, refresh }: { csrf: string; refresh: number }) {
  const [state, setState] = useState<{ check?: HelperCheck; failures: number }>({ failures: 0 });
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    let active = true;
    let timer: number | undefined;
    let latest = 0;
    let applied = 0;
    let inFlight: AbortController | null = null;
    const stop = () => { if (timer !== undefined) window.clearInterval(timer); timer = undefined; };
    const load = () => {
      if (!active || document.hidden) return;
      const id = ++latest;
      inFlight?.abort();
      const controller = new AbortController();
      inFlight = controller;
      api<HelperCheck>('/v1/harness', { signal: controller.signal }, csrf)
        .then((value) => {
          if (!active || id < applied) return;
          applied = id;
          setState({ check: value, failures: 0 });
        })
        .catch((error: ApiError) => {
          if (!active || controller.signal.aborted || id < applied) return;
          if (error.status === 401 || error.status === 403) { stop(); setState((prev) => ({ ...prev, failures: helperRetryLimit })); return; }
          setState((prev) => ({ ...prev, failures: prev.failures + 1 }));
        });
    };
    const start = () => { if (timer === undefined && active) timer = window.setInterval(() => { setNow(Date.now()); load(); }, 5000); };
    const onVisibility = () => { if (document.hidden) { stop(); inFlight?.abort(); } else { load(); start(); } };
    setState((prev) => ({ ...prev, failures: 0 }));
    load();
    start();
    document.addEventListener('visibilitychange', onVisibility);
    return () => { active = false; stop(); inFlight?.abort(); document.removeEventListener('visibilitychange', onVisibility); };
  }, [csrf, refresh]);

  if (state.check === undefined && state.failures === 0) return <StatusRow tone="neutral" text="Checking whether Factory's helper is running." />;
  if (state.check === undefined || state.failures >= helperRetryLimit) {
    return <StatusRow tone="warn" text="Factory could not read whether its helper is running. Try Refresh." />;
  }
  const line = helperStatusLine(state.check, now);
  return <StatusRow tone={line.tone} text={line.text} link={line.link} />;
}

// StatusRow is a plain live region beside the count; the dot carries the state, and the text stays the muted body colour for contrast.
function StatusRow({ tone, text, link }: HelperLine & { tone: HelperLine['tone'] }) {
  return <div className={`helper-status helper-status-${tone}`} aria-live="polite">
    <span className="helper-dot" aria-hidden="true" />
    <p className="muted">{text}{link && <> <a href={link.href}>{link.label}</a>.</>}</p>
  </div>;
}

function WorkerSessions({ csrf }: { csrf: string }) {
  const [sessions, setSessions] = useState<WorkerSession[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [loaded, setLoaded] = useState(false);
  const loadInProgress = useRef(false);
  const pageCursor = useRef<{ createdAt: string; id: string } | null>(null);
  const moreAvailable = useRef(false);

  const load = useCallback(async (older = false) => {
    if (loadInProgress.current || older && (!moreAvailable.current || !pageCursor.current)) return;
    loadInProgress.current = true;
    setLoading(true);
    setError('');
    try {
      const query = new URLSearchParams({ limit: '50' });
      if (older && pageCursor.current) {
        query.set('before_created_at', pageCursor.current.createdAt);
        query.set('before_id', pageCursor.current.id);
      }
      const page = await api<WorkerSessionPage>(`/v1/worker-sessions?${query.toString()}`, {}, csrf);
      const rows = page.sessions || [];
      setSessions((current) => older ? current.concat(rows) : rows);
      const nextCursor = page.has_more && page.next_created_at && page.next_id ? { createdAt: page.next_created_at, id: page.next_id } : null;
      pageCursor.current = nextCursor;
      moreAvailable.current = Boolean(page.has_more && nextCursor);
      setHasMore(Boolean(page.has_more && nextCursor));
      setLoaded(true);
    } catch (failure) {
      setError((failure as Error).message);
    } finally {
      loadInProgress.current = false;
      setLoading(false);
    }
  }, [csrf]);

  useEffect(() => { void load(); }, [load]);

  // The table is folded away by default, so the page starts with the forms people use. The count is the rows loaded so far.
  const count = loaded ? ` (${sessions.length}${hasMore ? '+' : ''})` : '';
  return (
    <section className="panel worker-sessions-panel" aria-labelledby="worker-sessions-title">
      <details className="worker-sessions-disclosure">
        <summary>
          <h2 id="worker-sessions-title">Helper sessions{count}</h2>
        </summary>
        <span className="muted" role="status">
          {loading ? 'Loading…' : ''}
        </span>
        <p className="muted">
          Helpers that have connected to Factory. The time last seen is a hint only; it does not prove a helper is running now.
        </p>
        {error && (
          <p className="error" role="alert">
            Could not load helper sessions: {error}{' '}
            <button className="secondary" type="button" disabled={loading} onClick={() => void load()}>
              Retry
            </button>
          </p>
        )}
        {loaded && sessions.length === 0 && !error && (
          <p className="empty">No separately started helpers. A helper that runs inside this server has no session to list.</p>
        )}
        {sessions.length > 0 && (
          <div className="worker-session-table-wrap">
            <table className="worker-session-table" role="table">
              <thead role="rowgroup">
                <tr role="row">
                  <th scope="col" role="columnheader">
                    Owner
                  </th>
                  <th scope="col" role="columnheader">
                    Session
                  </th>
                  <th scope="col" role="columnheader">
                    Status
                  </th>
                  <th scope="col" role="columnheader">
                    Connected
                  </th>
                  <th scope="col" role="columnheader">
                    Stopped
                  </th>
                  <th scope="col" role="columnheader">
                    Last seen (hint)
                  </th>
                </tr>
              </thead>
              <tbody role="rowgroup">
                {sessions.map((session) => (
                  <tr key={session.id} role="row">
                    <td data-label="Owner" role="cell">
                      {session.principal_id}
                    </td>
                    <td data-label="Session" role="cell">
                      {session.id}
                    </td>
                    <td data-label="Status" role="cell">
                      {session.status}
                    </td>
                    <td data-label="Connected" role="cell">
                      <time dateTime={session.created_at}>{session.created_at}</time>
                    </td>
                    <td data-label="Stopped" role="cell">
                      {session.retired_at ? <time dateTime={session.retired_at}>{session.retired_at}</time> : '—'}
                    </td>
                    <td data-label="Last seen (hint)" role="cell">
                      {session.heartbeat_at ? <time dateTime={session.heartbeat_at}>{session.heartbeat_at}</time> : '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {hasMore && (
          <button className="secondary" type="button" disabled={loading} onClick={() => void load(true)}>
            Load older sessions
          </button>
        )}
      </details>
    </section>
  );
}

function ScheduleCard({ schedule, repositories, revision, csrf, onInspect, onRefresh, onError }: { schedule: Schedule; repositories?: string[]; revision: number; csrf: string; onInspect: (id: string) => void; onRefresh: () => Promise<Schedule[]>; onError: (message: string, tone?: 'error' | 'success') => void }) {
  const [runs, setRuns] = useState<{ occurrence_at: string; status: string; job_id: string }[]>([]);
  const [edit, setEdit] = useState<ScheduleDefinition | null>(null);
  const [editETag, setEditETag] = useState('');
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  useEffect(() => { let active = true; void api<{ runs?: typeof runs }>(`/v1/schedules/${encodeURIComponent(schedule.id)}/runs?limit=5`, {}, csrf).then((page) => { if (active) setRuns(page.runs || []); }).catch((error) => { if (active) onError((error as Error).message); }); return () => { active = false; }; }, [schedule.id, revision, csrf, onError]);
  async function openEdit() {
    setBusy(true);
    try {
      let etag = '';
      const definition = await api<ScheduleDefinition>(`/v1/schedules/${encodeURIComponent(schedule.id)}`, {}, csrf, (response) => { etag = response.headers.get('ETag') || ''; });
      if (!etag) throw new Error('The schedule response did not include a revision ETag. Refresh and try again.');
      if (mounted.current) { setEdit(definition); setEditETag(etag); }
    } catch (error) { if (mounted.current) onError((error as Error).message); }
    finally { if (mounted.current) setBusy(false); }
  }
  async function runNow() {
    if (busy) return;
    setBusy(true);
    try {
      await api(`/v1/schedules/${encodeURIComponent(schedule.id)}/run`, { method: 'POST' }, csrf);
      if (!mounted.current) return;
      onError('Run started now. It appears under Recent runs.', 'success');
      const page = await api<{ runs?: typeof runs }>(`/v1/schedules/${encodeURIComponent(schedule.id)}/runs?limit=5`, {}, csrf);
      if (mounted.current) setRuns(page.runs || []);
    } catch (error) { if (mounted.current) onError((error as Error).message); }
    finally { if (mounted.current) setBusy(false); }
  }
  async function mutate(action: 'edit' | 'pause' | 'resume' | 'remove', form?: HTMLFormElement) {
    if (busy) return;
    setBusy(true);
    try {
      let etag = editETag;
      if (action !== 'edit') {
        const latest = await onRefresh();
        const current = latest.find((item) => item.id === schedule.id);
        if (!current) throw new Error('Schedule is no longer available. The list has been refreshed.');
        etag = `"${current.revision}"`;
      }
      let body: string | undefined;
      if (action === 'edit' && form) {
        const values = new FormData(form);
        body = JSON.stringify({ action, cron: String(values.get('cron') || '').trim(), repository: String(values.get('repository') || '').trim(), task: String(values.get('task') || '') });
      } else if (action !== 'remove') body = JSON.stringify({ action });
      await api(`/v1/schedules/${encodeURIComponent(schedule.id)}`, { method: action === 'remove' ? 'DELETE' : 'PATCH', headers: { ...(body ? { 'Content-Type': 'application/json' } : {}), 'If-Match': etag }, ...(body ? { body } : {}) }, csrf);
      if (!mounted.current) return;
      setEdit(null); setEditETag(''); onError(`Schedule ${action === 'remove' ? 'removed' : action === 'pause' ? 'paused' : action === 'resume' ? 'resumed' : 'updated'}.`, 'success'); await onRefresh();
    } catch (error) {
      if (!mounted.current) return;
      const failure = error as ApiError;
      if (failure.code === 'revision_conflict' || failure.code === 'precondition_required') {
        setEdit(null); setEditETag('');
        await onRefresh();
        onError(failure.code === 'revision_conflict' ? 'Schedule changed since this view was loaded. The list is refreshed; review it and open edit again before trying again.' : 'The server requires a current revision. The list is refreshed; review it and try the action again.');
      } else onError(failure.message);
    } finally { if (mounted.current) setBusy(false); }
  }
  return (
    <article className="schedule-row">
      <div className="schedule-heading">
        <h3 title={`Stored as ${schedule.cron} (UTC)`}>{describeCron(schedule.cron)}</h3>
        <span className={`status ${schedule.status}`}>{schedule.status.charAt(0).toUpperCase() + schedule.status.slice(1)}</span>
      </div>
      <span className="schedule-id" title={schedule.id} hidden />
      {schedule.pending_occurrence_at && (
        <p className="schedule-summary">Waiting to start: the run due {new Date(schedule.pending_occurrence_at).toLocaleString()}</p>
      )}
      {schedule.skipped_occurrences && (
        <p className="schedule-summary">
          Skipped {schedule.skipped_occurrences.count} run{schedule.skipped_occurrences.count === 1 ? '' : 's'}{', from '}
          {new Date(schedule.skipped_occurrences.first_at).toLocaleString()}{' to '}
          {new Date(schedule.skipped_occurrences.last_at).toLocaleString()}
        </p>
      )}
      <div className="actions" aria-label={`Schedule ${schedule.id} controls`}>
        <button className="secondary" type="button" disabled={busy || schedule.status === 'removed'} onClick={() => void openEdit()}>
          Edit
        </button>
        {schedule.status !== 'removed' && (
          <button className="secondary" type="button" disabled={busy} onClick={() => void runNow()}>
            Run now
          </button>
        )}
        {schedule.status !== 'removed' && (
          <button
            className="secondary"
            type="button"
            disabled={busy}
            onClick={() => void mutate(schedule.status === 'paused' ? 'resume' : 'pause')}
          >
            {schedule.status === 'paused' ? 'Resume' : 'Pause'}
          </button>
        )}
        {schedule.status !== 'removed' && (
          <button
            className="danger"
            type="button"
            disabled={busy}
            onClick={() => {
              if (window.confirm('Remove this schedule? Requests it already started are not changed.')) void mutate('remove');
            }}
          >
            Remove
          </button>
        )}
      </div>
      {edit && (
        <form
          className="schedule-form schedule-edit"
          aria-label={`Edit schedule ${schedule.id}`}
          onSubmit={(event) => {
            event.preventDefault();
            void mutate('edit', event.currentTarget);
          }}
        >
          <h4>Edit schedule</h4>
          <SchedulePicker id={`edit-${schedule.id}`} initialCron={edit.cron} />
          <RepositoryField
            id={`edit-repository-${schedule.id}`}
            label="Project"
            repositories={repositories}
            value={edit.repository}
            onChange={(repository) => setEdit({ ...edit, repository })}
          />
          <label htmlFor={`edit-task-${schedule.id}`}>Task</label>
          <textarea
            id={`edit-task-${schedule.id}`}
            name="task"
            rows={4}
            maxLength={262144}
            required
            value={edit.task}
            onChange={(event) => setEdit({ ...edit, task: event.target.value })}
          />
          <div className="actions">
            <button type="submit" disabled={busy}>
              Save schedule
            </button>
            <button
              className="secondary"
              type="button"
              disabled={busy}
              onClick={() => {
                setEdit(null);
                setEditETag('');
              }}
            >
              Cancel
            </button>
          </div>
        </form>
      )}
      <h4 className="schedule-runs-title">Recent runs</h4>
      {runs.length === 0 ? (
        <p className="muted">No runs yet.</p>
      ) : (
        <ul className="schedule-runs">
          {runs.map((run) => (
            <li key={run.job_id}>
              <span className="schedule-run-time">{new Date(run.occurrence_at).toLocaleString()}</span>
              <span className={`status ${run.status}`}>{workStatus(run.status)}</span>
              <a
                className="schedule-run-link"
                href={`#job-${encodeURIComponent(run.job_id)}`}
                aria-label={`Open request ${run.job_id}`}
                onClick={(e) => {
                  e.preventDefault();
                  onInspect(run.job_id);
                }}
              >
                Open
              </a>
            </li>
          ))}
        </ul>
      )}
    </article>
  );
}
function JobDetail({ job, history, csrf, onRefresh, onError }: { job: Job; history: History; csrf: string; onRefresh: () => void; onError: (message: string) => void }) {
  const cr = useChangeRequest();
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  const field = (label: string, value?: string) => <div key={label}><span className="detail-label">{label}</span><span className="detail-value">{value || 'Not available'}</span></div>;
  const recoveryLabel = job.recovery_state === 'needs_operator' ? 'Needs operator attention' : job.recovery_state === 'not_needed' ? 'Not needed' : 'Unavailable';
  async function cancel() {
    setBusy(true);
    try {
      await api(`/v1/jobs/${encodeURIComponent(job.id)}/cancel`, { method: 'POST' }, csrf);
      onRefresh();
    } catch (error) {
      onError((error as Error).message);
    } finally {
      if (mounted.current) setBusy(false);
    }
  }
  return (
    <section id="detail" className="panel detail" aria-labelledby="detail-title" aria-live="polite">
      <p className="eyebrow">Request details</p>
      <h2 id="detail-title">{jobLabel(job)}</h2>
      <details className="technical-details">
        <summary>More details</summary>
        <p>
          ID <span className="job-id">{job.id}</span>
        </p>
      </details>
      <div className="detail-grid">
        {field('Status', workStatus(job.status))}
        {field('Recovery', recoveryLabel)}
        {field('Submitted by', job.submitted_by)}
        {field('Created', date(job.created_at))}
        {field('Updated', date(job.updated_at))}
        {job.worker && field("Factory's helper", job.worker.worker_id)}
        {job.worker && field('Helper start ID', job.worker.boot_id)}
        {job.progress && field('Stage', `${job.progress.stage} · ${job.progress.state}`)}
        {job.provider && field(cr.title, `${job.provider.repository}${cr.prefix}${job.provider.number}`)}
      </div>
      {job.recovery_state === 'needs_operator' && (
        <p className="muted">
          Investigate this request before taking action. This signal does not prove the process stopped or that retrying is safe.
        </p>
      )}
      {job.status === 'running' && job.progress && (
        <>
          <p>
            Current stage: {job.progress.stage} — {job.progress.state}
          </p>
          <div className="progress-track">
            <span />
          </div>
        </>
      )}
      {job.verification && (
        <>
          <h3>Verification</h3>
          {(job.verification.checks || []).map((check) => (
            <p key={check.name}>{checkSentence(check, true)}</p>
          ))}
          {(job.verification.limitations || []).map((limitation) => (
            <p className="muted" key={limitation}>
              {limitationWords[limitation] ?? limitation}
            </p>
          ))}
        </>
      )}
      {job.provider?.url && (
        <a href={job.provider.url} target="_blank" rel="noopener noreferrer">
          Open {cr.noun}
        </a>
      )}
      <h3>Lifecycle</h3>
      {history.events?.length ? (
        <ol className="event-list">
          {history.events.map((event, index) => (
            <li key={`${event.at}-${index}`}>
              {date(event.at)} · {event.type}
              {event.stage ? ` · ${event.stage} ${event.state || ''}` : ''}
            </li>
          ))}
        </ol>
      ) : (
        <p className="muted">No retained lifecycle events.</p>
      )}
      {!['succeeded', 'failed', 'canceled'].includes(job.status) && (
        <div className="actions">
          {['queued', 'running'].includes(job.status) && (
            <button className="danger" type="button" disabled={busy} onClick={() => void cancel()}>
              Request cancellation
            </button>
          )}
        </div>
      )}
    </section>
  );
}

// recentRequestsStep is how many requests Recent requests shows at first, and how many more each Show more requests adds.
const recentRequestsStep = 10;

// RecentRequests lists the loaded requests newest first. It shows the first 10 and adds 10 more each time
// Show more requests is pressed, so the page stays short. When the last ones are shown the button goes away,
// so focus moves to the first request it revealed.
function RecentRequests({ jobs, onOpen }: { jobs: Job[]; onOpen: (id: string) => void }) {
  const [shown, setShown] = useState(recentRequestsStep);
  const list = useRef<HTMLDivElement>(null);
  const focusAt = useRef<number | null>(null);
  useEffect(() => {
    const index = focusAt.current;
    focusAt.current = null;
    if (index !== null) list.current?.querySelectorAll<HTMLAnchorElement>('.job-link')[index]?.focus();
  }, [shown]);
  const newest = [...jobs].reverse();
  const visible = newest.slice(0, shown);
  function showMore() {
    if (shown + recentRequestsStep >= newest.length) focusAt.current = shown;
    setShown(shown + recentRequestsStep);
  }
  return <>
    <div className="job-list" aria-live="polite" ref={list}>
      {visible.length ? (
        visible.map((job) => (
          <article className="job-row" key={job.id}>
            <a
              className="job-link"
              href={`#job-${encodeURIComponent(job.id)}`}
              title={job.id}
              onClick={(e) => {
                e.preventDefault();
                onOpen(job.id);
              }}
            >
              {jobLabel(job)}
            </a>
            <span className={`status ${job.status}`}>{workStatus(job.status)}</span>
            <span className="job-meta">
              {date(job.created_at)} · Updated {date(job.updated_at)}
            </span>
          </article>
        ))
      ) : (
        <p className="empty">No requests yet. Send a task to create the first request.</p>
      )}
    </div>
    {newest.length > recentRequestsStep && <div className="job-more">
      <p className="muted" role="status">Showing {visible.length} of {newest.length} requests.</p>
      {visible.length < newest.length && <button type="button" className="secondary" onClick={showMore}>Show more requests</button>}
    </div>}
  </>;
}

// jobLabel names a request by its task's first line. The server sends that line only for your own
// requests, so another person's request is named by who sent it and when.
function jobLabel(job: Job) {
  const line = job.title || (job.specification ? shorten(job.specification.task) : '');
  if (line) return line;
  return job.submitter_name ? `Request by ${job.submitter_name}, ${date(job.created_at)}` : `Request from ${date(job.created_at)}`;
}

function shorten(text: string): string {
  const line = text.trim().split('\n')[0];
  return line.length > 80 ? `${line.slice(0, 77)}…` : line;
}

// An invite link opens its own page, before any account or setup check.
createRoot(document.getElementById('root')!).render(<StrictMode>{window.location.pathname === '/ui/invite' ? <InvitePage/> : <SetupGate><App/></SetupGate>}</StrictMode>);

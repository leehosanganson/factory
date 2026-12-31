import { useId, useState } from 'react';
import { CheckList, checkLabel, checkResult, problemsFirst } from './check-results';
import { displayedCheck } from './check-setup';
import { Icon, type IconName } from './icons';
import { isNotebookRepository, notebookChecksSkippedLimitation } from './notebook-api';
import { chosenNoChecksLimitation, noProjectChecksLimitation, noWebPagesLimitation } from './project-checks';
import type { Job } from './request-review';
import { documentParts, isRemovedDocument } from './document-parts';
import { isShownWhole } from './whole-documents';

export const agentNotVerdictLimitation = 'Agent-reported completion is not an independent correctness verdict.';
const unchangedLimitation = 'No project files changed. Checks skipped.';

export const skippedUnchanged = (job: Job) => job.status === 'succeeded' && !job.verification?.checks?.length &&
  !!job.verification?.limitations?.includes(unchangedLimitation) && !isNotebookJob(job);

// isNotebookJob is true when the job ran in a notebook. The dashboard matches the job's project against notebook
// names, which works while the job runs. The Worker's limitation is the fallback, and it appears once the job has finished.
export const isNotebookJob = (job: Job) =>
  isNotebookRepository(job.specification?.repository ?? '') || !!job.verification?.limitations?.includes(notebookChecksSkippedLimitation);

// A delivery failure can leave a finished, checked change.
export const isUnfinishedJob = (job: Job) => !job.delivery && (job.status === 'failed' || job.status === 'canceled');

// Pages that steer agents or tools are not documents to read: files agents take instructions from, and folders that tools
// read, such as .github and .claude.
const steersWork = /(^|\/)(\.|(agents?|commands|instructions|prompts|rules|skills)\/|(agents?|claude|gemini|qwen|skill|[^/]*instructions)(\.[^/]*)?\.(md|markdown)$)/i;

// documentsResult is true for a finished result that is documents and nothing else, on work no check ran on.
export function documentsResult(job: Job) {
  return job.status === 'succeeded' && !!job.verification && !job.verification.checks?.length && !!job.changes?.length && !job.changes_truncated &&
    job.changes.every(({ path, binary }) => !binary && /\.(md|markdown)$/i.test(path) && !steersWork.test(path));
}

// onlyDocuments is true when reading such a result is its check, so every document must be on the page from start to end.
// A removed document is not: the page folds it away, and approving deletes it.
export function onlyDocuments(job: Job) {
  return documentsResult(job) && job.changes!.every((file) => !isRemovedDocument(file) && !!documentParts(file) && (!file.preview_truncated || isShownWhole(job.id, file.path)));
}

// quiet is a state nobody has to act on: a choice someone made, or work that never got far enough to be checked.
type CheckState = { word: string; tone: 'passed' | 'failed' | 'unchecked' | 'quiet'; icon: IconName; why?: string };

// checkState is the one mark for a run's checks, so an unchecked result never reads as a pass. It uses the board's icons.
export function checkState(job: Job): CheckState | undefined {
  if (!job.verification || skippedUnchanged(job)) return undefined;
  const checks = job.verification.checks ?? [];
  const limitations = job.verification.limitations ?? [];
  const failed = checks.some((check) => check.outcome === 'failed');
  // A check can run and fail before the attempt stops; saying "Not checked" then would contradict the failed check listed below.
  if (failed) return { word: 'Failed', tone: 'failed', icon: 'failed' };
  if (isUnfinishedJob(job)) return checks.length ? { word: 'Not finished', tone: 'quiet', icon: 'clock' } : { word: 'Not checked', tone: 'quiet', icon: 'clock' };
  if (!job.delivery && job.status !== 'succeeded') return undefined;
  // A notebook has no checks to pass or fail.
  if (isNotebookJob(job)) return { word: 'No automatic checks', tone: 'quiet', icon: 'clock' };
  if (checks.length) return checks.every((check) => check.outcome === 'passed') ? { word: 'Passed', tone: 'passed', icon: 'checkCircle' } : { word: 'Not finished', tone: 'unchecked', icon: 'warning' };
  // A deliberate choice is not a warning: the owner decided Factory should not run checks here.
  if (limitations.includes(chosenNoChecksLimitation)) return { word: 'Checks off', tone: 'quiet', icon: 'clock', why: 'You chose to check this project yourself, so Factory ran no checks.' };
  if (onlyDocuments(job)) return undefined;
  return { word: 'Not checked', tone: 'unchecked', icon: 'clock', why: limitations.includes(noWebPagesLimitation) ? noWebPagesLimitation : 'No tests or checks ran.' };
}

// The mark already says these.
const saidByMark = [agentNotVerdictLimitation, noProjectChecksLimitation, noWebPagesLimitation, chosenNoChecksLimitation, notebookChecksSkippedLimitation, 'No operator-configured verification checks were run.'];

export function focusWhenScrollable(list: HTMLDivElement | null) {
  if (!list) return;
  const overflow = new ResizeObserver(() => { list.tabIndex = list.scrollHeight > list.clientHeight ? 0 : -1; });
  overflow.observe(list);
  return () => overflow.disconnect();
}

export function RunCommit({ job }: { job: Job }) {
  const pull = job.pull_request;
  if (!pull?.url?.startsWith('https://') || !pull.commit || !/^[0-9a-f]{7,64}$/i.test(pull.commit)) return null;
  const commit = pull.commit;
  const href = pull.url.replace(/\/(pull|merge_requests)\/\d+$/, '/commit/' + commit);
  const label = job.verification?.checks?.length ? 'Factory checks' : 'Run commit';
  return <div className="run-commit">{label}: <a href={href} target="_blank" rel="noreferrer noopener" title={commit} aria-label={label + ': ' + commit.slice(0, 7)}>{commit.slice(0, 7)}</a></div>;
}

// useRunChecks gives a run's checks as the mark, which counts the results, or names the only check when it passed, and the words.
// below is always in the run's block: a check that did not pass. opened stands beside the mark once it is pressed and has them
// all, because a phone has no tooltips and the mark may stay in sight while that block does not. Only one of the two shows.
// While Approve asks about the same checks, only their results stay, so the page says the warning once.
// words puts the run's limitations in plain words; without it, as for someone else's run, only the results are shown.
export function useRunChecks(job?: Job, { words, asking = false }: { words?: Record<string, string>; asking?: boolean } = {}) {
  const [openFor, setOpenFor] = useState<string>();
  const panel = useId();
  const state = job && checkState(job);
  if (!job || !state && !onlyDocuments(job) && !skippedUnchanged(job)) return { mark: null, below: null, opened: null };
  const checks = problemsFirst(job.verification?.checks ?? []).map(displayedCheck);
  const problems = checks.filter((check) => check.outcome !== 'passed');
  const limitations = job.verification?.limitations ?? [];
  const open = !asking && openFor === job.id && checks.length > 0;
  const review = job.pull_request?.review?.state;
  const readFirst = words && open && job.status === 'succeeded' && review !== 'approved' && review !== 'merged' && limitations.includes(agentNotVerdictLimitation);
  const said = limitations.filter((limitation) => limitation === unchangedLimitation ? skippedUnchanged(job) : words && !saidByMark.includes(limitation));
  const setups = problems.filter(check => check.outcome === 'setup').length;
  const failures = problems.filter(check => check.outcome === 'failed').length;
  const tone = failures ? 'failed' : setups ? 'setup' : state?.tone;
  const count = failures || problems.length || checks.length;
  const counted = setups
    ? `${failures ? `${failures} failed, ` : ''}${setups} setup problem${setups === 1 ? '' : 's'}`
    : `${count} ${failures ? 'failed' : state?.word.toLowerCase()}`;
  const missing = problems.length === 1 && !failures && !setups ? checkResult(problems[0]) : undefined;
  const summary = checks.length > 3 && !setups
    ? `${count} of ${checks.length} ${failures ? 'failed' : state?.word.toLowerCase()}${missing ? `: ${missing}` : ''}`
    : `${counted}: ${checks.map(checkResult).join(', ')}`;
  const mark = !state || asking || job.failure_reason && !checks.length ? null : checks.length ? (
    <button type="button" className="check-mark" data-check={tone} aria-expanded={open} aria-controls={open ? panel : undefined} aria-label={summary} onClick={() => setOpenFor(open ? undefined : job.id)}>
      <Icon name={tone === 'setup' ? 'warning' : failures ? 'failed' : state.icon} />
      <span>{checks.length === 1 && state.tone === 'passed' ? checkLabel(checks[0].name) : missing ?? counted}</span>
      <Icon name="chevronDown" />
    </button>
  ) : (
    <span className="check-mark" data-check={state.tone} title={state.why}>
      <Icon name={state.icon} />
      <span>{state.word}</span>
      {state.why && <span className="visually-hidden">{state.why}</span>}
    </span>
  );
  const listed = open ? checks : problems;
  const list = !!(listed.length || said.length) && (
    <div className="safe-outcome" id={panel} ref={open ? focusWhenScrollable : undefined}>
      {open && <RunCommit job={job}/>}
      <CheckList key={job.id} checks={listed} commands={open} />
      {said.map((limitation) => <p className="muted" key={limitation}>{words?.[limitation] ?? limitation}</p>)}
      {readFirst && <p className="muted">{words[agentNotVerdictLimitation] ?? agentNotVerdictLimitation}</p>}
    </div>
  );
  return { mark, below: open ? null : list, opened: open ? list : null };
}

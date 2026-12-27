import { useId, useState } from 'react';
import { CheckList, checkLabel, checkResult, problemsFirst } from './check-results';
import { Icon, type IconName } from './icons';
import { isNotebookRepository, notebookChecksSkippedLimitation } from './notebook-api';
import { chosenNoChecksLimitation, noProjectChecksLimitation, noWebPagesLimitation } from './project-checks';
import type { Job } from './request-review';
import { documentParts, isRemovedDocument } from './document-parts';
import { isShownWhole } from './whole-documents';

export const agentNotVerdictLimitation = 'Agent-reported completion is not an independent correctness verdict.';

// isNotebookJob is true when the job ran in a notebook. The dashboard matches the job's project against notebook
// names, which works while the job runs. The Worker's limitation is the fallback, and it appears once the job has finished.
export const isNotebookJob = (job: Job) =>
  isNotebookRepository(job.specification?.repository ?? '') || !!job.verification?.limitations?.includes(notebookChecksSkippedLimitation);

// isUnfinishedJob is true for a failed or stopped Job: its work is partial and was not checked.
export const isUnfinishedJob = (job: Job) => job.status === 'failed' || job.status === 'canceled';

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
  if (!job.verification) return undefined;
  const checks = job.verification.checks ?? [];
  const limitations = job.verification.limitations ?? [];
  const failed = checks.some((check) => check.outcome === 'failed');
  // A check can run and fail before the attempt stops; saying "Not checked" then would contradict the failed check listed below.
  if (failed) return { word: 'Failed', tone: 'failed', icon: 'failed' };
  if (isUnfinishedJob(job)) return checks.length ? { word: 'Not finished', tone: 'quiet', icon: 'clock' } : { word: 'Not checked', tone: 'quiet', icon: 'clock' };
  if (job.status !== 'succeeded') return undefined;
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

// useRunChecks gives a run's checks as two parts: the mark, which stands beside the decision and counts the results, or names the only check when it passed, and what goes below it.
// Below, a check that did not pass is always in words. The mark opens the rest, because a phone has no tooltips.
// While Approve asks about the same checks, only their results stay, so the page says the warning once.
// words puts the run's limitations in plain words; without it, as for someone else's run, only the results are shown.
export function useRunChecks(job?: Job, { words, asking = false }: { words?: Record<string, string>; asking?: boolean } = {}) {
  const [openFor, setOpenFor] = useState<string>();
  const panel = useId();
  const state = job && checkState(job);
  if (!job || !state && !onlyDocuments(job)) return { mark: null, below: null };
  const checks = problemsFirst(job.verification?.checks ?? []);
  const problems = checks.filter((check) => check.outcome !== 'passed');
  const limitations = job.verification?.limitations ?? [];
  const open = openFor === job.id && checks.length > 0;
  const review = job.pull_request?.review?.state;
  const readFirst = words && open && job.status === 'succeeded' && review !== 'approved' && review !== 'merged' && limitations.includes(agentNotVerdictLimitation);
  const said = words ? limitations.filter((limitation) => !saidByMark.includes(limitation)) : [];
  const counted = state && `${problems.length ? problems.filter((check) => state.tone !== 'failed' || check.outcome === 'failed').length : checks.length} ${state.word.toLowerCase()}`;
  const mark = !state || asking && state.tone !== 'passed' && state.tone !== 'quiet' || job.failure_reason && !checks.length ? null : checks.length ? (
    <button type="button" className="check-mark" data-check={state.tone} aria-expanded={open} aria-controls={open ? panel : undefined} aria-label={`${counted}: ${checks.map(checkResult).join(', ')}`} onClick={() => setOpenFor(open ? undefined : job.id)}>
      <Icon name={state.icon} />
      <span>{checks.length === 1 && state.tone === 'passed' ? checkLabel(checks[0].name) : counted}</span>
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
  const below = !!(listed.length || said.length) && (
    <div className="safe-outcome" id={panel}>
      <CheckList key={job.id} checks={listed} commands={open} />
      {said.map((limitation) => <p className="muted" key={limitation}>{words?.[limitation] ?? limitation}</p>)}
      {readFirst && <p className="muted">{words[agentNotVerdictLimitation] ?? agentNotVerdictLimitation}</p>}
    </div>
  );
  return { mark, below };
}

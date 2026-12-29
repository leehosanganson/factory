import { useLayoutEffect, useRef, type ReactNode } from 'react';
import { useLayer } from './layer';
import { checkResult } from './check-results';
import { chosenNoChecksLimitation } from './project-checks';
import type { Job } from './request-review';
import { focusWhenScrollable, onlyDocuments } from './run-checks';
import { otherBranchWords } from './folder-result';

const changesSomething = (job: Job) => !!(job.pull_request || job.folder_result || job.changes?.length || job.download);

type Doubt = string | { summary: string; details: string };

// approvalDoubts lists, in plain words, why Approve should ask first. It is empty when one press is enough.
export function approvalDoubts(job: Job | undefined, notes: number): Doubt[] {
  const doubts: Doubt[] = [];
  if (job && changesSomething(job)) {
    const checks = job.verification?.checks ?? [];
    const problems = checks.filter((check) => check.outcome !== 'passed');
    // An admin who does not hold the request is not sent its checks.
    if (!job.verification) doubts.push('Factory cannot show you whether this work was checked.');
    else if (!checks.length && !job.verification.limitations?.includes(chosenNoChecksLimitation) && !onlyDocuments(job)) doubts.push('No tests or checks ran on this work.');
    if (job.folder_result?.other_branch) doubts.push(otherBranchWords(job.folder_result.other_branch));
    if (problems.length) {
      const failed = problems.filter(check => check.outcome === 'failed').length;
      doubts.push({
        summary: failed ? `${failed} of ${checks.length} failed.` : `${problems.length} of ${checks.length} not finished.`,
        details: `Not every check passed: ${problems.map(checkResult).join(', ')}.`,
      });
    }
  }
  if (notes) doubts.push(notes === 1 ? 'Your note was not sent. Approving leaves it unsent.' : `Your ${notes} notes were not sent. Approving leaves them unsent.`);
  return doubts;
}

// approvalEffect says what Approve does. changeLabel names a pull request by its number, such as "Pull request #3".
export function approvalEffect(job: Job | undefined, changeLabel: (number: number) => string) {
  if (job?.pull_request?.can_merge) {
    const label = changeLabel(job.pull_request.number);
    const base = job.pull_request.review?.base;
    return `If you approve, ${label[0].toLowerCase() + label.slice(1)} is merged${base ? ` into ${base}` : ''}.`;
  }
  if (job?.folder_result?.other_branch) return `If you approve, the change is added to ${job.folder_result.other_branch.open}. Factory does not switch branches.`;
  if (job?.folder_result?.can_approve) return 'If you approve, the change is applied to the project.';
  return 'If you approve, this is marked as done. Your files stay as they are.';
}

// ApproveQuestion takes the place of Approve while it asks. Focus starts on the question, not on a button, so a second press of Enter approves nothing.
// The safe choice comes first and is the only filled button: ask, when Factory can check this work, or else Cancel.
export function ApproveQuestion({ doubts, effect, approve, cancel, ask }: { doubts: Doubt[]; effect: string; approve: () => void; cancel: () => void; ask?: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  const reasons = doubts.map((_, index) => 'approve-reason-' + index);
  // useApprove puts focus back on Approve.
  useLayer(box, true, { close: cancel, initialFocus: () => box.current, leaveFocus: () => true });
  useLayoutEffect(() => {
    const question = box.current!;
    question.scrollIntoView({ block: 'nearest' });
    const viewport = window.visualViewport;
    if (viewport && !question.closest('.request-peek')) {
      const hidden = question.getBoundingClientRect().bottom - viewport.offsetTop - viewport.height;
      if (hidden > 0) window.scrollBy(0, hidden + 8);
    }
  }, []);
  return (
    <div ref={box} className="approve-question" role="group" tabIndex={-1} aria-labelledby="approve-question-title" aria-describedby={[...reasons, 'approve-effect'].join(' ')}>
      <p id="approve-question-title"><strong>Approve anyway?</strong></p>
      <div id="approve-question-why" ref={focusWhenScrollable}>
        {doubts.map((doubt, index) => typeof doubt === 'string'
          ? <p key={doubt} id={reasons[index]}>{doubt}</p>
          : <p key={doubt.summary}><span id={reasons[index]} hidden>{doubt.summary}</span>{doubt.details}</p>)}
      </div>
      <p id="approve-effect">{effect}</p>
      <div className="actions">
        {ask}
        <button type="button" className={ask ? 'secondary' : undefined} onClick={cancel}>Cancel</button>
        <button type="button" className="secondary" onClick={approve}>Approve anyway</button>
      </div>
    </div>
  );
}

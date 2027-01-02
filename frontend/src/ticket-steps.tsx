import { useState, type ReactNode } from 'react';
import { api } from './api';
import { announce, useAnnounce, useAnnounceChange } from './announcer';
import { agentLabel, type AgentChoice } from './agent-field';
import { agentValue, assigneeOptions, AssigneePicker, parseAssignee, type ThreadAssign } from './assignee-picker';
import { CheckOutput } from './check-results';
import { Face } from './face';
import { shownAssignment, writeOwner } from './thread-owner';
import { repairWords, type Thread } from './thread-card';
import type { Criterion } from './ticket-criteria';
import './ticket-steps.css';

type GitHubFailure = { name: string; url: string; required: boolean; result?: 'cancelled' | 'action_required'; output?: string; output_truncated?: boolean; no_output?: 'permission' | 'secret' | 'unavailable' };

export type TicketStep = {
  job_id: string; kind: 'build' | 'check'; round: number; builder: string; checker: string; agent: string;
  state: string; wait_reason?: string; new_plan?: boolean;
  github_checks?: { state: 'waiting' | 'offline' | 'failed' | 'passed' | 'stale' | 'stopped'; reason?: 'closed'; correction?: number; stuck?: string; failed?: GitHubFailure[] };
  report?: { answer: 'good' | 'needs_changes'; stale?: boolean; results: { id: string; revision: number; passed: boolean; proof: string }[] };
};

export function startPair(id: string, agent: string, checker: string, key: string, csrf: string, thread?: Thread, feedback?: string) {
  return api(`/v1/threads/${encodeURIComponent(id)}/agent`, {
    method: 'PUT', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify({ agent, checker, feedback: feedback || undefined, issue_version: thread?.github_issue?.version, shown: thread ? shownAssignment(thread) : { agent: '', owner: '', step: '', revision: 0 } }),
  }, csrf);
}

export function CheckPicker({ agents, builder, checker, change }: { agents?: AgentChoice[]; builder: string; checker: string; change: (value: string) => void }) {
  const options = assigneeOptions([], agents).filter(item => item.choice && item.choice.name !== builder);
  options.unshift({ value: '', name: 'Skip check', agent: false });
  return <AssigneePicker id="ticket-checker" label="Check" options={options} value={checker ? agentValue(checker) : ''} onPick={value => {
    const pick = parseAssignee(value);
    change(pick.kind === 'agent' ? pick.name : '');
  }}/>;
}

export function currentProof(step: TicketStep, criteria: Criterion[] = []) {
  const report = step.report;
  return !!report && !report.stale && criteria.length > 0 && criteria.length === report.results.length &&
    criteria.every(row => report.results.some(result => result.id === row.id && result.revision === row.revision));
}

// While a builder repairs a red GitHub check, the check before it still stands: the criteria were met.
function standing(steps: TicketStep[]) {
  const last = steps.at(-1);
  return last?.kind === 'build' && ['queued', 'running'].includes(last.state) && steps.at(-2)?.github_checks?.correction ? steps.slice(0, -1) : steps;
}

export function checkedCriteria(rows: Criterion[], steps: TicketStep[] = []) {
  const last = steps.at(-1);
  const step = last?.kind === 'build' && last.round > 1 && ['queued', 'running'].includes(last.state) ? reports(steps).at(-1) : last;
  if (!step || !currentProof(step, rows)) return rows;
  return rows.map(row => step.report!.results.some(p => p.id === row.id && p.passed) ? { ...row, checked: true } : row);
}

function checkName(step: TicketStep) {
  return step.round === 1 ? 'First check' : 'Correction ' + (step.round - 1);
}

function stopReason(step: TicketStep) {
  if (step.round === 6) return 'Five corrections used';
  const why = step.new_plan || step.github_checks?.stuck ? 'New plan failed' : 'Needs changes';
  return why + ' · ' + checkName(step);
}

function reports(steps: TicketStep[]) {
  const start = steps.map(step => step.kind === 'build' && step.round === 1).lastIndexOf(true);
  return steps.slice(Math.max(0, start)).filter(step => step.report);
}

// reportsInCriteria gives the checks whose proof stands beside the criteria. While an agent works again on the criteria, there are none.
function reportsInCriteria(steps: TicketStep[]) {
  return standing(steps).at(-1)?.report ? reports(steps) : [];
}

// EarlierProof keeps the proof of a check in the discussion when the criteria do not show it.
export function EarlierProof({ thread, step }: { thread: Thread; step: TicketStep }) {
  const steps = thread.steps ?? [], beside = reportsInCriteria(steps).includes(step);
  return step.report?.results.filter(result => !beside || !thread.criteria?.some(row => row.id === result.id)).map(result => <span key={result.id} className="step-proof">
    <strong>{result.passed ? 'Passed' : 'Needs changes'}</strong> · {result.proof}
  </span>);
}

export function CriterionProof({ steps, row }: { steps: TicketStep[]; row: Criterion }) {
  const checks = reportsInCriteria(steps);
  const results = checks.map(step => {
    const result = step.report?.results.find(item => item.id === row.id);
    if (!result) return null;
    const stale = step.report?.stale || result.revision !== row.revision;
    return <span key={step.job_id} className="step-proof" data-result={stale ? 'old' : result.passed ? 'pass' : 'fail'}>
      <strong>{checks.length > 1 && `${checkName(step)} · `}{stale ? 'Out of date' : result.passed ? 'Passed' : 'Needs changes'}</strong> · {result.proof}
    </span>;
  });
  return <>{results.at(-1)}{results.slice(0, -1).map((result, i) => result && <details key={checks[i].job_id} className="step-proof"><summary>{checkName(checks[i])}</summary>{result}</details>)}</>;
}

export function manualStep(name: string) {
  return name === '@skip' || name === '@owner';
}

const githubLabels = { waiting: 'Waiting for GitHub', offline: 'GitHub does not answer', passed: 'GitHub passed', failed: 'GitHub check failed', stale: 'Check out of date', stopped: 'Stopped' };

const failureWords = { cancelled: 'cancelled', action_required: 'needs approval on GitHub' };
const noOutputWords = { permission: 'Output not allowed', secret: 'Output hidden, possible secret', unavailable: '' };

// A failed check links to GitHub. The end of its output stays folded.
function FailedCheck({ failure, named }: { failure: GitHubFailure; named: boolean }) {
  const [open, setOpen] = useState(false);
  const { name, url, required, result, output, no_output } = failure;
  const missing = no_output && noOutputWords[no_output];
  return <div className="failed-check" data-result={result}>
    <small><a href={url} target="_blank" rel="noreferrer">{named ? 'GitHub check failed' : `${name} ${result ? failureWords[result] : 'failed'}`}</a>{!required && ' · Not required'}{missing && ` · ${missing}`}</small>
    {output && <details onToggle={event => setOpen(event.currentTarget.open)}>
      <summary>Last output<span className="visually-hidden"> of {name}</span></summary>
      {open && <CheckOutput label={`Last output of ${name}`} check={failure}/>}
    </details>}
  </div>;
}

export function StepLine({ thread, assign, refresh, pullURL }: { pullURL?: string; thread: Thread; assign: ThreadAssign; refresh: (id: string) => Promise<boolean> }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const agents = assign.agents;
  const step = thread.steps?.at(-1);
  const github = step?.report?.stale && step.github_checks?.state !== 'stopped' ? undefined : step?.github_checks;
  const repair = repairWords(thread);
  // A repair belongs to the last check, which found the red result.
  const red = repair ? thread.steps?.filter(item => item.kind === 'check').at(-1)?.github_checks : undefined;
  const shown = github ?? red;
  const used = github?.state === 'failed' && !github.reason && step && step.round > 1 ? ` · Correction ${step.round - 1}` : '';
  const githubLabel = red ? repair : github?.stuck && step ? stopReason(step) : github && (github.reason === 'closed' ? 'Pull request closed' : githubLabels[github.state] + used);
  // Stop announces itself.
  useAnnounceChange(github?.state !== 'stopped' && githubLabel);
  if (!step || thread.step_turn === 'nobody' && thread.status === 'todo') return null;
  const personal = thread.step_turn === 'person';
  const live = !thread.completed_at && !thread.stopping && (personal ? thread.state === 'working' : thread.step_turn !== 'nobody' && ['queued', 'running'].includes(step.state));
  const person = thread.owner && !thread.owner_mine ? thread.owner_name || thread.owner : 'You';
  const label = (name: string) => name === '@skip' ? 'Skipped' : name === '@owner' ? person : agentLabel(agents, name);
  const names = [label(step.builder), label(step.checker), ...(shown ? ['GitHub'] : []), person];
  async function change(turn: TicketStep, kind: TicketStep['kind'], value: string) {
    if (busy || assign.reviewIssue?.() === false) return;
    const pick = parseAssignee(value);
    const action = pick.kind === 'agent' ? 'assign' : value === '@owner' ? 'take' : 'skip';
    const previous = kind === 'check' ? turn.checker : turn.builder;
    setBusy(true);
    setError('');
    try {
      await api(`/v1/threads/${encodeURIComponent(thread.id)}/agent`, {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ agent: pick.kind === 'agent' ? pick.name : '', issue_version: thread.github_issue?.version, shown: shownAssignment(thread), step: { kind, job_id: turn.job_id, previous, action } }),
      }, assign.csrf);
      if (await refresh(thread.id)) announce('Step changed.');
      else setError('Reload to see the latest turn.');
    } catch (cause) {
      void refresh(thread.id);
      setError(cause instanceof Error && !(cause instanceof TypeError) ? cause.message : 'Could not reach Factory. Reload the ticket.');
    } finally { setBusy(false); }
  }
  function picker(turn: TicketStep, kind: TicketStep['kind']) {
    const checking = kind === 'check';
    const name = checking ? turn.checker : turn.builder;
    const options = assigneeOptions([], agents).filter(item => item.choice && item.choice.name !== (checking ? turn.builder : turn.checker));
    if (!manualStep(name) && !options.some(item => item.choice?.name === name)) options.unshift({ value: agentValue(name), name: label(name), agent: true });
    options.push({ value: '@skip', name: 'Skip step', agent: false }, { value: '@owner', name: 'Take it myself', agent: false });
    return <AssigneePicker id={`step-${kind}`} quiet label={checking ? 'Check' : 'Build'} busy={busy} disabled={busy} options={options}
      value={manualStep(name) ? name : agentValue(name)} onPick={value => void change(turn, kind, value)}/>;
  }
  const building = personal ? step.builder === '@owner' : step.kind === 'build';
  const current = live ? building ? 0 : 1 : thread.completed_at ? -1 : github && ['waiting', 'offline'].includes(github.state) ? 2 : names.length - 1;
  const wait = !building && thread.waiting || (step.wait_reason === 'needs_step_worker' ? 'Waiting for a Worker that supports steps.' : step.wait_reason === 'worker_unavailable' ? 'Waiting for a Worker with this project.' : step.wait_reason ? 'Waiting for the agent.' : '');
  const previous = reports(thread.steps!).at(-1);
  const results = previous && currentProof(previous, thread.criteria) && previous.report?.results;
  const met = results ? `${results.filter(row => row.passed).length} of ${results.length} met` : '';
  const correction = [met, `Correction ${step.round - 1}`].filter(Boolean).join(' · ');
  const phase = personal ? '' : live ? building ? step.round === 1 ? 'Building' : correction : step.round === 1 ? 'Checking' : 'Checking again'
    : step.report && !currentProof(step, thread.criteria) ? 'Check out of date' : thread.review?.take_over && step.round > 1 ? stopReason(step) : '';
  const failures = shown?.failed?.filter(item => !red || item.required && !item.result);
  return <div className="ticket-steps" data-repair={!!red || undefined} data-needs-you={github?.state === 'failed' || undefined}>
    <ol aria-label="Ticket steps">{names.map((name, i) => <li key={i} aria-current={i === current ? 'step' : undefined}>
      <span className="visually-hidden">{i === names.length - 1 ? 'Approve' : ['Build', 'Check', 'Checks'][i]}: </span>
      {live && (i === 0 && building && step.state === 'queued' || i === 1 && !!thread.criteria?.length && (building || step.state === 'queued'))
        ? picker(step, i === 0 ? 'build' : 'check')
        : shown && i === 2 ? (pullURL ? <a href={pullURL} target="_blank" rel="noreferrer">GitHub</a> : name) : <>{name !== 'Skipped' && <Face name={name} agent={i < 2 && !manualStep(i ? step.checker : step.builder)} captioned/>}{name}</>}
    </li>)}</ol>
    {error && <small data-message="error">{error}</small>}
    {shown && <div className="github-checks" data-state={red ? 'repair' : shown.state}>
      <strong>{githubLabel}</strong>
      {(red || github?.stuck) && met && <small>Criteria: {met}</small>}
      {github?.stuck && <small>{github.stuck}</small>}
      {shown.state === 'offline' ? <small>Retrying</small> : shown.state !== 'failed' && step.report && !step.report.stale && <small>{step.report.results.length} of {step.report.results.length} met</small>}
      {failures?.map((item, i) => <FailedCheck key={i} failure={item} named={!!red && failures.length === 1}/>)}
    </div>}
    {!shown && phase && <small>{phase}</small>}{live && wait && <small>{wait}</small>}
  </div>;
}

export function PairActions({ thread, assign, refresh, approval, restart, pending, feedback }: {
  feedback: { body: string; sent: () => void };
  restart: ReactNode;
  thread: Thread; assign: ThreadAssign; refresh: (id: string) => Promise<boolean>; pending: boolean;
  approval: { button: ReactNode; question?: ReactNode; error: ReactNode };
}) {
  const step = thread.steps!.at(-1)!;
  const [builder, setBuilder] = useState(step.builder);
  const [checker, setChecker] = useState(step.checker);
  const [retry, setRetry] = useState<{ key: string; from?: Thread }>(() => ({ key: crypto.randomUUID() }));
  const failed = step.state === 'failed';
  const known = (name: string) => assign.agents?.some(agent => agent.name === name);
  const missing = !!assign.agents && (!known(builder) || !known(checker));
  function replacement(check: boolean) {
    const name = check ? checker : builder;
    const options = assigneeOptions([], assign.agents).filter(item => item.choice && item.choice.name !== (check ? builder : checker));
    return <AssigneePicker placeholder="Choose agent" id={check ? 'retry-check' : 'retry-build'} label={check ? 'Check' : 'Build'} quiet disabled={!options.length || pending || !!busy} options={options} value={agentValue(name)} onPick={value => {
      const pick = parseAssignee(value);
      if (pick.kind !== 'agent') return;
      setRetry({ key: crypto.randomUUID(), from: thread });
      if (check) setChecker(pick.name);
      else setBuilder(pick.name);
    }}/>;
  }
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const good = !!thread.review?.job_id;
  const github = step.github_checks;
  const waiting = !!github && ['waiting', 'offline'].includes(github.state);
  const dispute = !github && thread.review?.take_over;
  const stopped = dispute || github?.stuck;
  async function decide(action: string) {
    if (busy || pending) return;
    if (action === 'Send back') {
      if (!feedback.body && step.report?.answer === 'good') {
        document.getElementById('thread-comment')?.focus();
        return;
      }
      if ([...feedback.body].length > 4000) {
        setError('Shorten the message to 4,000 characters.');
        return;
      }
    }
    if ((!github || action === 'Send back') && assign.reviewIssue?.() === false) return;
    setBusy(action);
    setError('');
    try {
      if (github && action !== 'Send back') {
        await api(`/v1/threads/${encodeURIComponent(thread.id)}/agent`, {
          method: 'PUT', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ agent: '', issue_version: thread.github_issue?.version, shown: shownAssignment(thread), step: { kind: 'github', job_id: step.job_id, previous: github.state, action: action === 'Stop' ? 'skip' : 'take' } }),
        }, assign.csrf);
        announce(action === 'Stop' ? 'Stopped.' : 'You own this ticket.');
      } else if (action === 'Take over') {
        if (assign.self && !thread.owner_mine) await writeOwner(thread, assign.self, assign.csrf);
        announce('You own this ticket.');
      } else {
        await startPair(thread.id, builder, checker, retry.key, assign.csrf, retry.from ?? thread, feedback.body);
        feedback.sent();
        announce('Sent back to the builder.');
      }
      if (!await refresh(thread.id)) setError('Reload to see the latest turn.');
      if (action === 'Take over') document.getElementById('thread-comment')?.focus();
    } catch (cause) {
      if (cause instanceof Error && 'status' in cause && cause.status === 409) setRetry({ key: crypto.randomUUID() });
      void refresh(thread.id);
      setError(cause instanceof Error && !(cause instanceof TypeError) ? cause.message : 'Could not reach Factory. Try again.');
    } finally { setBusy(''); }
  }
  const button = (action: string, secondary = false) => <button type="button" className={secondary ? 'secondary' : undefined} disabled={pending || !!busy || (action === 'Send back' && missing)} aria-busy={busy === action} onClick={() => void decide(action)}>{action}</button>;
  return <section className="ticket-choice" aria-label="Decision">
    {error && <p className="approve-error" data-message="error">{error}</p>}
    {good && approval.error}
    {(failed || missing) && <div className="step-pickers">{replacement(false)}{replacement(true)}</div>}
    {good && approval.question ? approval.question : <div className="decision-actions">{(!github || good || stopped) && (!restart || stopped) && <span className="decision-review">{stopped ? stopReason(step) : good ? 'Check passed' : 'Check again'}</span>}
      <div className="choice-buttons">{thread.review?.send_back && button('Send back', good || dispute || !!restart || waiting)}{restart}{waiting && button('Stop', true)}{good ? approval.button : thread.review?.take_over && assign.self && button('Take over', !!restart || !!github)}</div>
    </div>}
  </section>;
}

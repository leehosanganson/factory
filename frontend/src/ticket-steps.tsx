import { useState } from 'react';
import { api } from './api';
import { announce, useAnnounce } from './announcer';
import { agentLabel, type AgentChoice } from './agent-field';
import { agentValue, assigneeOptions, AssigneePicker, parseAssignee, type ThreadAssign } from './assignee-picker';
import { Face } from './face';
import { writeOwner } from './thread-owner';
import type { Thread } from './thread-card';
import type { Criterion } from './ticket-criteria';
import './ticket-steps.css';

export type TicketStep = {
  job_id: string; kind: 'build' | 'check'; round: number; builder: string; checker: string; agent: string;
  state: string; wait_reason?: string;
  report?: { answer: 'good' | 'needs_changes'; stale?: boolean; results: { id: string; revision: number; passed: boolean; proof: string }[] };
};

export function startPair(id: string, agent: string, checker: string, key: string, csrf: string) {
  return api(`/v1/threads/${encodeURIComponent(id)}/agent`, {
    method: 'PUT', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: JSON.stringify({ agent, checker }),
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

export function checkedCriteria(rows: Criterion[], steps?: TicketStep[]) {
  const step = steps?.at(-1);
  if (!step || !currentProof(step, rows)) return rows;
  return rows.map(row => step.report!.results.some(p => p.id === row.id && p.passed) ? { ...row, checked: true } : row);
}

export function CriterionProof({ steps, row }: { steps: TicketStep[]; row: Criterion }) {
  const checks = steps.filter(step => step.report);
  const last = checks.at(-1);
  if (!last) return null;
  const results = checks.slice(-last.round).map(step => {
    const result = step.report?.results.find(item => item.id === row.id);
    if (!result) return null;
    const stale = step.report?.stale || result.revision !== row.revision;
    return <span key={step.job_id} className="step-proof" data-result={stale ? 'old' : result.passed ? 'pass' : 'fail'}>
      <strong>{last.round > 1 && `Round ${step.round} · `}{stale ? 'Out of date' : result.passed ? 'Passed' : 'Needs changes'}</strong> · {result.proof}
    </span>;
  });
  return <>{results.at(-1)}{results.length > 1 && <details className="step-proof"><summary>Round 1</summary>{results[0]}</details>}</>;
}

export function manualStep(name: string) {
  return name === '@skip' || name === '@owner';
}

export function StepLine({ thread, assign, refresh }: { thread: Thread; assign: ThreadAssign; refresh: (id: string) => Promise<boolean> }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const agents = assign.agents;
  const step = thread.steps?.at(-1);
  if (!step) return null;
  const live = !thread.completed_at && !thread.stopping && ['queued', 'running'].includes(step.state);
  const person = thread.owner && !thread.owner_mine ? thread.owner_name || thread.owner : 'You';
  const label = (name: string) => name === '@skip' ? 'Skipped' : name === '@owner' ? person : agentLabel(agents, name);
  const names = [label(step.builder), label(step.checker), person];
  async function change(turn: TicketStep, kind: TicketStep['kind'], value: string) {
    if (busy) return;
    const pick = parseAssignee(value);
    const action = pick.kind === 'agent' ? 'assign' : value === '@owner' ? 'take' : 'skip';
    const previous = kind === 'check' ? turn.checker : turn.builder;
    setBusy(true);
    setError('');
    try {
      await api(`/v1/threads/${encodeURIComponent(thread.id)}/agent`, {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ agent: pick.kind === 'agent' ? pick.name : '', step: { kind, job_id: turn.job_id, previous, action } }),
      }, assign.csrf);
      if (await refresh(thread.id)) announce('Step changed.');
      else setError('Reload to see the latest turn.');
    } catch (cause) {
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
  const current = live ? step.kind === 'build' ? 0 : 1 : thread.completed_at ? -1 : 2;
  const wait = step.wait_reason === 'needs_step_worker' ? 'Waiting for a Worker that supports steps.' : step.wait_reason === 'worker_unavailable' ? 'Waiting for a Worker with this project.' : step.wait_reason ? 'Waiting for the agent.' : '';
  const phase = live ? step.kind === 'build' ? step.round === 1 ? 'Building' : `Sent back to ${names[0]}` : step.round === 1 ? 'Checking' : 'Checking again'
    : step.report && !currentProof(step, thread.criteria) ? 'Check out of date' : step.report?.answer === 'needs_changes' && step.round === 2 ? 'Disagreement · 2 rounds' : '';
  return <div className="ticket-steps">
    <ol aria-label="Ticket steps">{names.map((name, i) => <li key={i} aria-current={i === current ? 'step' : undefined}>
      <span className="visually-hidden">{['Build', 'Check', 'Approve'][i]}: </span>
      {live && (i === 0 && step.kind === 'build' && step.state === 'queued' || i === 1 && (step.kind === 'build' || step.state === 'queued'))
        ? picker(step, i === 0 ? 'build' : 'check')
        : <>{name !== 'Skipped' && <Face name={name} agent={i !== 2 && !manualStep(i ? step.checker : step.builder)} captioned/>}{name}</>}
    </li>)}</ol>
    {error && <small data-message="error">{error}</small>}
    {phase && <small>{phase}</small>}{live && wait && <small>{wait}</small>}
  </div>;
}

export function PairActions({ thread, assign, refresh, approve, pending }: {
  thread: Thread; assign: ThreadAssign; refresh: (id: string) => Promise<boolean>; pending: boolean;
  approve: (wanted: () => boolean) => Promise<{ ok: true } | { ok: false; message: string }>;
}) {
  const step = thread.steps!.at(-1)!;
  const [key] = useState(() => crypto.randomUUID());
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const good = currentProof(step, thread.criteria) && step.report?.answer === 'good';
  const dispute = thread.status === 'needs_answer' && step.round === 2 && step.report?.answer === 'needs_changes';
  async function decide(action: string) {
    if (busy || pending) return;
    setBusy(action);
    setError('');
    try {
      if (action === 'Approve') {
        const answer = await approve(() => true);
        if (!answer.ok) setError(answer.message);
        return;
      }
      if (action === 'Take over') {
        if (assign.self && !thread.owner_mine) await writeOwner(thread.id, assign.self, thread.owner ?? '', assign.csrf);
        announce('You own this ticket.');
      } else {
        await startPair(thread.id, step.builder, step.checker, key, assign.csrf);
        announce('Sent back to the builder.');
      }
      if (!await refresh(thread.id)) setError('Reload to see the latest turn.');
      if (action === 'Take over') document.getElementById('thread-comment')?.focus();
    } catch (cause) {
      setError(cause instanceof Error && !(cause instanceof TypeError) ? cause.message : 'Could not reach Factory. Try again.');
    } finally { setBusy(''); }
  }
  const button = (action: string, secondary = false) => <button type="button" className={secondary ? 'secondary' : undefined} disabled={pending || !!busy} aria-busy={busy === action} onClick={() => void decide(action)}>{action}</button>;
  return <section className="ticket-choice" aria-label="Decision">
    {error && <p className="approve-error" data-message="error">{error}</p>}
    <div className="decision-actions"><span className="decision-review">{dispute ? '2 rounds · No agreement' : good ? 'Check passed' : 'Check again'}</span>
      <div className="choice-buttons">{button('Send back', good || dispute)}{good ? button('Approve') : dispute && assign.self && button('Take over')}</div>
    </div>
  </section>;
}

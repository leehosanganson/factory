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
  return <>{results}</>;
}

export function StepLine({ thread, agents }: { thread: Thread; agents?: AgentChoice[] }) {
  const step = thread.steps?.at(-1);
  if (!step) return null;
  const live = !thread.completed_at && !thread.stopping && ['queued', 'running'].includes(step.state);
  const person = thread.owner && !thread.owner_mine ? thread.owner_name || thread.owner : 'You';
  const names = [agentLabel(agents, step.builder), agentLabel(agents, step.checker), person];
  const current = live ? step.kind === 'build' ? 0 : 1 : thread.completed_at ? -1 : 2;
  const wait = step.wait_reason === 'needs_step_worker' ? 'Waiting for a Worker that supports steps.' : step.wait_reason === 'worker_unavailable' ? 'Waiting for a Worker with this project.' : step.wait_reason ? 'Waiting for the agent.' : '';
  const phase = live ? step.kind === 'build' ? step.round === 1 ? 'Building' : `Sent back to ${names[0]}` : step.round === 1 ? 'Checking' : 'Checking again'
    : step.report && !currentProof(step, thread.criteria) ? 'Check out of date' : step.report?.answer === 'needs_changes' && step.round === 2 ? 'Disagreement · 2 rounds' : step.report?.answer === 'good' ? 'Good' : '';
  return <div className="ticket-steps">
    <ol aria-label="Ticket steps">{names.map((name, i) => <li key={i} aria-current={i === current ? 'step' : undefined}>
      <span className="visually-hidden">{['Build', 'Check', 'Approve'][i]}: </span><Face name={name} agent={i !== 2} captioned/>{name}
    </li>)}</ol>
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

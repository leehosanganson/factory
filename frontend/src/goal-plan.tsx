import { useRef, useState, type FormEvent } from 'react';
import { notify, runAction } from './actions';
import type { AgentChoice } from './agent-field';
import { api, idempotency, type ApiError } from './api';
import { AssigneePicker, agentValue, anyAgent, assigneeOptions, parseAssignee } from './assignee-picker';
import { useAnnounce } from './announcer';
import { Face } from './face';
import type { Goal, GoalListItem } from './goals';
import { IconButton } from './icons';
import { requestStatus, StatusChip } from './status';
import type { Person } from './thread-owner';

// A plan is one ticket that asks a person or an agent for the tickets of a goal. What an agent hands in there is a
// proposal: it starts nothing and becomes a ticket only when someone adds it.
export type Plan = { thread_id: string; assignee_kind: 'person' | 'agent'; assignee: string; assignee_name: string; state: string; can_send_back: boolean };
export type Proposal = { id: string; title: string; body: string; by: string; by_name: string; suggested_assignee: string; suggested_name: string; created_at: string };
type Accepted = { tickets: { proposal_id: string; thread_id: string }[]; failed: { proposal_id: string; code: string }[] };

const saveFailure = 'Factory could not save this change. Try again.';
const refusals: Record<string, string> = {
  plan_running: 'This goal already has a plan.',
  goal_closed: 'This goal is closed.',
  agent_unavailable: 'This agent is not available. Choose another.',
  goal_limit: 'This goal is full.',
  not_found: 'No longer available.',
};

async function write<T>(goal: string, action: string, csrf: string, body: object, key?: string): Promise<T> {
  try {
    return await api<T>(`/v1/goals/${encodeURIComponent(goal)}/${action}`, {
      method: 'POST', headers: { 'Content-Type': 'application/json', ...(key && { 'Idempotency-Key': key }) }, body: JSON.stringify(body),
    }, csrf);
  } catch (failure) {
    const { code = '', message } = failure as ApiError;
    throw new Error(refusals[code] ?? (code ? message : saveFailure), { cause: failure });
  }
}

// useRetryKey keeps the key of a write until it is answered, so sending it again after a lost answer changes nothing twice.
function useRetryKey() {
  const last = useRef<{ what: string; key: string } | null>(null);
  return {
    keyFor(what: string) {
      if (last.current?.what !== what) last.current = { what, key: idempotency() };
      return last.current.key;
    },
    answered() { last.current = null; },
  };
}

// nextStep says in a few words what a goal needs now.
export function nextStep(goal: GoalListItem): { text: string; tone: 'accent' | 'warn' | 'review' | 'muted' } | undefined {
  const { total, todo = 0, in_progress, needs_attention, review = 0, stopped = 0, done } = goal.progress;
  const proposals = goal.proposals ?? 0;
  if (goal.closed) return undefined;
  const attention = needs_attention === 1 ? '1 needs attention' : `${needs_attention} need attention`;
  if (goal.plan_state === 'failed' || goal.plan_state === 'needs_you') {
    const planner = goal.plan_state === 'failed' ? 'Planner failed' : 'Answer planner';
    return { text: needs_attention ? `${planner} · ${attention}` : planner, tone: 'warn' };
  }
  if (needs_attention) return { text: attention, tone: 'warn' };
  if (proposals) return { text: proposals === 1 ? 'Review 1 proposal' : `Review ${proposals} proposals`, tone: 'accent' };
  if (goal.plan_state === 'review') return goal.can_edit ? { text: 'Review plan', tone: 'accent' } : { text: 'Plan ready', tone: 'muted' };
  if (goal.plan_state === 'queued') return { text: 'Plan queued', tone: 'muted' };
  if (goal.plan_state === 'todo' || goal.plan_state === 'assigned') return { text: 'Planner assigned', tone: 'muted' };
  if (goal.plan_state === 'stopped') return { text: 'Plan stopped', tone: 'muted' };
  if (goal.plan_state === 'working') return { text: 'Planning', tone: 'muted' };
  if (!total) return goal.can_edit && goal.plan_state ? { text: 'Assign a planner', tone: 'accent' } : { text: 'No tickets yet', tone: 'muted' };
  if (review) return { text: `${review} to review`, tone: 'review' };
  if (in_progress) return { text: `${in_progress} in progress`, tone: 'muted' };
  if (todo) return { text: `${todo} to do`, tone: 'muted' };
  if (stopped) return { text: `${stopped} stopped`, tone: 'muted' };
  return done === total ? { text: 'All done', tone: 'muted' } : undefined;
}

// PlannerField asks someone to plan the goal. The person or agent gets an ordinary ticket for it.
export function PlannerField({ goal, people, agents, withAgents, csrf, changed }: {
  goal: Goal; people: Person[]; agents?: AgentChoice[]; withAgents: boolean; csrf: string; changed: () => Promise<unknown>;
}) {
  const [pending, setPending] = useState(false);
  const retry = useRetryKey();
  // The plan names its agent, so Any agent is not a choice here, and one that is not ready cannot start.
  const options = assigneeOptions(people, agents, { withAgents }).filter(({ value }) => value !== agentValue(anyAgent))
    .map((option) => ({ ...option, disabled: agents?.some(({ name, ready }) => !ready && agentValue(name) === option.value) }));
  async function pick(value: string) {
    const choice = parseAssignee(value);
    if (pending || choice.kind === 'none') return;
    const body = { assignee_kind: choice.kind, assignee: choice.kind === 'person' ? choice.id : choice.name };
    setPending(true);
    const result = await runAction({
      inlineFailure: true,
      label: `Assigned to ${options.find((option) => option.value === value)?.name}.`,
      run: () => write(goal.id, 'plan', csrf, body, retry.keyFor(value)),
    });
    if (result.ok) retry.answered();
    else notify(result.error instanceof Error ? result.error.message : 'Factory could not save this change.', 'error', undefined, {
      text: 'Try again', run: () => void pick(value),
    });
    // Someone else may have been quicker, so a refusal reads the goal again too.
    await changed();
    setPending(false);
  }
  return <AssigneePicker quiet id="goal-planner" label="Planner" value="" placeholder="Planner" options={options.filter(o => o.value)} busy={pending} onPick={(value) => void pick(value)}/>;
}

// GoalPlan shows who plans the goal, how that goes, and the tickets they propose. Only someone who may edit an open goal
// can decide about them.
export function GoalPlan({ goal, plan, proposals, agents, csrf, changed }: {
  goal: Goal; plan: Plan | null; proposals: Proposal[]; agents?: AgentChoice[]; csrf: string; changed: () => Promise<unknown>;
}) {
  const decides = goal.can_edit && !goal.closed;
  const [picked, setPicked] = useState<string[]>([]);
  const [open, setOpen] = useState<string[]>([]);
  const [refused, setRefused] = useState<Record<string, string>>({});
  const [pending, setPending] = useState<'accept' | 'dismiss' | ''>('');
  const [sending, setSending] = useState('');
  const heading = useRef<HTMLHeadingElement>(null);
  const sendBack = useRef<HTMLButtonElement>(null);
  const retry = useRetryKey();
  const chosen = proposals.filter(({ id }) => picked.includes(id)).map(({ id }) => id);
  const status = plan && plan.state !== 'assigned' ? requestStatus({ state: plan.state, status: plan.state }) : null;
  const canSendBack = decides && !!plan?.can_send_back && !!status && ['review', 'failed', 'stopped'].includes(status.key);
  const toggle = (list: string[], id: string) => list.includes(id) ? list.filter((known) => known !== id) : [...list, id];

  async function accept() {
    if (pending || !chosen.length) return;
    setPending('accept');
    const result = await runAction({
      run: () => write<Accepted>(goal.id, 'proposals/accept', csrf, { ids: chosen }, retry.keyFor(chosen.join())),
      label: ({ tickets, failed }) => [
        tickets.length ? `Added ${tickets.length} ${tickets.length === 1 ? 'ticket' : 'tickets'}` : '',
        failed.length ? `${failed.length} not added` : '',
      ].filter(Boolean).join(', ') + '.',
      partly: ({ failed }) => failed.length > 0,
    });
    if (result.ok) {
      retry.answered();
      setRefused(Object.fromEntries(result.value.failed.map(({ proposal_id, code }) => [proposal_id, refusals[code] ?? 'Not added. Try again.'])));
      setPicked(result.value.failed.map(({ proposal_id }) => proposal_id));
      await changed();
      heading.current?.focus();
    }
    setPending('');
  }
  async function dismiss({ id, title }: Proposal) {
    if (pending) return;
    setPending('dismiss');
    const result = await runAction({
      label: `Dismissed “${title}”.`,
      run: () => write(goal.id, 'proposals/dismiss', csrf, { ids: [id] }),
      undo: async () => { await write(goal.id, 'proposals/restore', csrf, { ids: [id] }); await changed(); },
    });
    if (result.ok) {
      setPicked((ids) => ids.filter((known) => known !== id));
      await changed();
      heading.current?.focus();
    }
    setPending('');
  }

  if (!plan && !proposals.length && !sending) return null;
  const planner = plan ? plan.assignee_name || 'No one' : proposals[0]?.by_name ?? '';
  const byAgent = plan ? plan.assignee_kind === 'agent' : true;
  const name = <>{planner !== 'No one' && <Face name={planner} agent={byAgent} captioned/>}<span>{planner}</span></>;
  return <section className="goal-plan" aria-labelledby="goal-plan-title">
    <div className="goal-section-head">
      <h2 id="goal-plan-title" ref={heading} tabIndex={-1}>{proposals.length ? 'Proposed tickets' : 'Plan'}</h2>
      {plan ? <a className="goal-planner" href={`#request/${encodeURIComponent(plan.thread_id)}`} aria-label={`Planner: ${planner}`}>{name}</a> : planner && <span className="goal-planner">{name}</span>}
      {plan?.state === 'assigned' && <span className="status-chip status" data-tone="neutral">Assigned</span>}
      {status && !(proposals.length && status.key === 'review') && <StatusChip status={status} className="status"/>}
    </div>
    {proposals.length > 0 && <ul className="goal-proposals">
      {proposals.map((proposal) => {
        const { id, title, body, suggested_name } = proposal;
        const shown = open.includes(id);
        return <li key={id}>
          {decides && <label className="goal-pick"><input type="checkbox" aria-label={title} checked={picked.includes(id)} disabled={pending === 'accept'}
            aria-describedby={refused[id] ? `refused-${id}` : undefined} onChange={() => setPicked((ids) => toggle(ids, id))}/></label>}
          {body ? <button type="button" className="quiet goal-proposal-title" aria-expanded={shown} onClick={() => setOpen((ids) => toggle(ids, id))}>{title}</button>
            : <span className="goal-proposal-title">{title}</span>}
          {suggested_name && <span className="goal-suggested" title={`Suggested: ${suggested_name}`}><span className="visually-hidden">Suggested: {suggested_name}</span>
            <Face name={suggested_name} agent={agents?.some((agent) => agent.name === proposal.suggested_assignee)} captioned/></span>}
          {decides && <IconButton icon="close" label={`Dismiss “${title}”`} title="Dismiss" disabled={!!pending} onClick={() => void dismiss(proposal)}/>}
          {refused[id] && <p id={`refused-${id}`} className="error" data-message="error">{refused[id]}</p>}
          {shown && <p className="goal-proposal-body">{body}</p>}
        </li>;
      })}
    </ul>}
    {sending ? <SendBack planID={sending} goal={goal.id} csrf={csrf} close={() => { setSending(''); requestAnimationFrame(() => (sendBack.current ?? heading.current)?.focus()); }} changed={changed}/>
      : decides && (proposals.length > 0 || canSendBack || status?.key === 'needs_you') && <div className="goal-decision">
        {plan && status?.key === 'needs_you' && <a className="secondary" href={`#request/${encodeURIComponent(plan.thread_id)}`}>Answer</a>}
        {plan && canSendBack && <button ref={sendBack} type="button" className="secondary" disabled={!!pending} onClick={() => setSending(plan.thread_id)}>Send back</button>}
        {proposals.length > 0 && <>
          <button type="button" aria-busy={pending === 'accept' || undefined} disabled={!chosen.length || !!pending} aria-describedby={chosen.length ? undefined : 'goal-accept-reason'} onClick={() => void accept()}>
            {pending === 'accept' ? 'Adding…' : !chosen.length ? 'Add tickets' : chosen.length === 1 ? 'Add 1 ticket' : `Add ${chosen.length} tickets`}
          </button>
          {!chosen.length && <span id="goal-accept-reason" className="visually-hidden">Choose tickets to add.</span>}
        </>}
      </div>}
  </section>;
}

function SendBack({ goal, planID, csrf, close, changed }: { goal: string; planID: string; csrf: string; close: () => void; changed: () => Promise<unknown> }) {
  const retry = useRetryKey();
  const [comment, setComment] = useState('');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  async function send(event: FormEvent) {
    event.preventDefault();
    if (pending || !comment.trim()) return;
    setPending(true);
    setError('');
    const result = await runAction({ label: 'Sent back.', inlineFailure: true, run: () => write(goal, 'plan/send-back', csrf, { plan_id: planID, comment: comment.trim() }, retry.keyFor(comment.trim())) });
    if (result.ok) {
      await changed();
      close();
      return;
    }
    setError((result.error as Error).message);
    setPending(false);
  }
  return <form className="goal-send-back" aria-label="Send back" onSubmit={(event) => void send(event)} onKeyDown={(event) => { if (event.key === 'Escape' && !pending) { event.stopPropagation(); close(); } }}>
    <label htmlFor="goal-comment">What should change?</label>
    <textarea id="goal-comment" readOnly={pending} autoFocus required rows={3} maxLength={4000} value={comment} onChange={(event) => setComment(event.target.value)}/>
    {error && <p className="error" data-message="error">{error}</p>}
    <div className="goal-decision">
      <button type="button" className="secondary" disabled={pending} onClick={close}>Cancel</button>
      <button type="submit" aria-busy={pending || undefined} disabled={pending || !comment.trim()}>{pending ? 'Sending…' : 'Send back'}</button>
    </div>
  </form>;
}

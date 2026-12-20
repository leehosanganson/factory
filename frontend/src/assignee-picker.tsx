import { useEffect, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import { Icon } from './icons';
import { Sheet, useLayer } from './layer';
import { useNarrowScreen } from './phone-fold';
import { phoneLayout } from './app-shell';
import { runAction } from './actions';
import { Face, type Thread } from './thread-card';
import { writeOwner, type Person } from './thread-owner';
import type { AgentChoice } from './agent-field';

// An assignee is one value: '' for no one, 'person:<id>' for a person, or 'agent:<name>' for an agent. The agent name
// 'automatic' lets Factory pick any available agent. Picking an agent starts its work; picking a person keeps the
// request a human task.
export const anyAgent = 'automatic';
export const personValue = (id: string) => `person:${id}`;
export const agentValue = (name: string) => `agent:${name}`;
export function parseAssignee(value: string): { kind: 'none' } | { kind: 'person'; id: string } | { kind: 'agent'; name: string } {
  if (value.startsWith('person:')) return { kind: 'person', id: value.slice('person:'.length) };
  if (value.startsWith('agent:')) return { kind: 'agent', name: value.slice('agent:'.length) };
  return { kind: 'none' };
}

export type AssigneeOption = { value: string; name: string; agent: boolean; disabled?: boolean };

// assigneeOptions lists No one, then the people, then the agents. With two or more agents, or none known, Any agent
// comes first among them. Not-ready agents are listed but turned off when notReadyOff is set.
export function assigneeOptions(people: Person[], agents: AgentChoice[] | undefined, { withAgents = true, notReadyOff = false, keep = [] as AssigneeOption[] } = {}) {
  const options: AssigneeOption[] = [{ value: '', name: 'No one', agent: false }];
  options.push(...people.map((person) => ({ value: personValue(person.id), name: person.name || person.id, agent: false })));
  if (withAgents) {
    if ((agents?.length ?? 0) !== 1) options.push({ value: agentValue(anyAgent), name: 'Any agent', agent: true });
    options.push(...(agents ?? []).map((agent) => ({ value: agentValue(agent.name), name: agent.ready ? agent.label : `${agent.label} (not ready)`, agent: true, disabled: notReadyOff && !agent.ready })));
  }
  // A current value that is no longer offered, such as a disabled owner, still shows so the trigger names it.
  for (const option of keep) if (option.value && !options.some((known) => known.value === option.value)) options.push(option);
  return options;
}

// threadAssignee is the value a request's picker shows: its assigned agent when one is set, otherwise its owner.
// (thread.agent is the latest run's agent, which can differ from the one assigned.)
export function threadAssignee(thread: Pick<Thread, 'assigned_agent' | 'owner'>) {
  if (thread.assigned_agent) return agentValue(thread.assigned_agent);
  return thread.owner ? personValue(thread.owner) : '';
}

function AssigneeFace({ option }: { option: AssigneeOption }) {
  if (!option.value) return <span className="assignee-empty" aria-hidden="true"><Icon name="person"/></span>;
  return <Face name={option.name.replace(/ \(not ready\)$/, '')} agent={option.agent}/>;
}

// AssigneePicker is the one Assignee control: a button that shows the current assignee and opens the list. On a
// desktop the list drops down under the button; on a phone it opens as a sheet. Arrow keys, Home and End move through
// it, Enter or Space picks, and Escape closes it and returns to the button.
export function AssigneePicker({ id, value, options, onPick, disabled, compact = false, label = 'Assignee' }: {
  id: string;
  value: string;
  options: AssigneeOption[];
  onPick: (value: string) => void;
  disabled?: boolean;
  // compact shows the face only, as on a board card; the name stays in the button's accessible name.
  compact?: boolean;
  label?: string;
}) {
  const phone = useNarrowScreen(phoneLayout);
  const [open, setOpen] = useState(false);
  const wrapper = useRef<HTMLSpanElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const clickedAway = useRef(false);
  const selected = options.find((option) => option.value === value) ?? options[0];
  const close = () => setOpen(false);
  const checked = () => menu.current?.querySelector<HTMLElement>('[aria-checked="true"]:not(:disabled)') ?? menu.current?.querySelector<HTMLElement>('button:not(:disabled)');
  useLayer(menu, open && !phone, { close, initialFocus: checked, leaveFocus: () => clickedAway.current });
  useEffect(() => {
    if (!open || phone) return;
    clickedAway.current = false;
    function onPointerDown(event: PointerEvent) {
      if (wrapper.current?.contains(event.target as Node)) return;
      clickedAway.current = true;
      setOpen(false);
    }
    document.addEventListener('pointerdown', onPointerDown, true);
    return () => document.removeEventListener('pointerdown', onPointerDown, true);
  }, [open, phone]);

  function pick(option: AssigneeOption) {
    setOpen(false);
    trigger.current?.focus({ preventScroll: true });
    if (option.value !== value) onPick(option.value);
  }
  function move(event: ReactKeyboardEvent) {
    const root = menu.current;
    if (!root || !['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
    const items = Array.from(root.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]:not(:disabled)'));
    if (!items.length) return;
    event.preventDefault();
    const index = items.indexOf(document.activeElement as HTMLButtonElement);
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1
      : event.key === 'ArrowDown' ? (index + 1) % items.length : (index <= 0 ? items.length - 1 : index - 1);
    items[next].focus();
  }
  const groups = [
    { name: 'People', rows: options.filter((option) => !option.agent) },
    { name: 'Agents', rows: options.filter((option) => option.agent) },
  ].filter((group) => group.rows.length);
  const list = <div ref={menu} role="menu" aria-label={label} className="assignee-menu" onKeyDown={move}
    onBlur={(event) => { if (!phone && open && !wrapper.current?.contains(event.relatedTarget)) setOpen(false); }}>
    {groups.map((group) => <div role="group" aria-label={group.name} key={group.name} className="assignee-group">
      <p className="assignee-group-name" aria-hidden="true">{group.name}</p>
      {group.rows.map((option) => <button key={option.value} type="button" role="menuitemradio" aria-checked={option.value === selected.value}
        className="assignee-option" disabled={option.disabled} onClick={() => pick(option)}>
        <AssigneeFace option={option}/><span className="assignee-option-name">{option.name}</span>
        {option.value === selected.value && <Icon name="check"/>}
      </button>)}
    </div>)}
  </div>;
  return <span ref={wrapper} className={`assignee-picker${compact ? ' is-compact' : ''}`}
    // A board card swipes and opens on its own pointer events; the picker keeps them to itself.
    onPointerDown={(event) => event.stopPropagation()}>
    <button ref={trigger} id={id} type="button" className="assignee-trigger" aria-haspopup={phone ? 'dialog' : 'menu'} aria-expanded={open}
      aria-label={`${label}: ${selected.name}`} title={`${label}: ${selected.name}`} disabled={disabled}
      onClick={() => setOpen(!open)}
      onKeyDown={(event) => {
        if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
        event.preventDefault();
        setOpen(true);
      }}>
      <AssigneeFace option={selected}/>
      {!compact && <span className="assignee-name">{selected.name}</span>}
    </button>
    {open && !phone && list}
    {open && phone && <Sheet open onClose={close} className="assignee-sheet" labelledBy={`${id}-sheet-title`} initialFocus={checked}>
      <h2 id={`${id}-sheet-title`}>{label}</h2>
      {list}
    </Sheet>}
  </span>;
}

type AgentAnswer = { thread?: Partial<Thread>; job?: { id: string } | null };

// agentRefusal turns the agent route's error into one plain sentence.
function agentRefusal(status: number, code: string) {
  if (code === 'agent_not_ready') return 'This agent is not ready. Choose another agent.';
  if (code === 'thread_closed') return 'This request is already completed.';
  if (code === 'invalid_request') return 'That agent is not available. Choose another.';
  if (status === 404) return 'This request is not available.';
  return 'The assignee was not saved. Try again.';
}

async function send(url: string, csrf: string, init: RequestInit, refusal: (status: number, code: string) => string) {
  let response: Response;
  try {
    response = await fetch(url, { ...init, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf, ...init.headers }, credentials: 'same-origin', cache: 'no-store' });
  } catch {
    throw new Error('The assignee was not saved. Check your connection, then try again.');
  }
  if (response.ok) return response.status === 204 ? null : response.json();
  let code = '';
  try { code = (await response.json())?.error?.code ?? ''; } catch { /* The status alone decides the message. */ }
  throw new Error(refusal(response.status, code));
}

// writeAgent sets a request's agent ('' clears it). On a todo request it starts the first run, which comes back as job.
export function writeAgent(threadID: string, agent: string, csrf: string): Promise<AgentAnswer> {
  return send(`/ui/api/v1/threads/${encodeURIComponent(threadID)}/agent`, csrf, {
    method: 'PUT', headers: { 'Idempotency-Key': crypto.randomUUID() }, body: JSON.stringify({ agent }),
  }, agentRefusal);
}

const stopJob = (jobID: string, csrf: string) => send(`/ui/api/v1/jobs/${encodeURIComponent(jobID)}/cancel`, csrf, { method: 'POST' },
  () => 'The work was not stopped. Open the request to stop it.');

// assignThread saves a pick from a request's Assignee picker and reports it once. An agent is set on the request (on
// a todo request that starts its work, and the toast offers Stop). A person, or No one, becomes the owner, after any
// agent is cleared. changed gets the saved fields so the card and the page show them at once.
export function assignThread({ thread, value, options, csrf, changed }: {
  thread: Pick<Thread, 'id' | 'assigned_agent' | 'owner' | 'status'>;
  value: string;
  options: AssigneeOption[];
  csrf: string;
  changed: (fields: Partial<Thread>) => void;
}) {
  const choice = parseAssignee(value);
  const name = options.find((option) => option.value === value)?.name ?? '';
  const target = `thread:${thread.id}`;
  const previousAgent = thread.assigned_agent ?? '';
  const previousOwner = thread.owner ?? '';
  if (choice.kind === 'agent') {
    return runAction({
      label: (answer: AgentAnswer) => answer.job ? `${name} started.` : `Assigned to ${name}.`,
      run: async () => {
        const answer = await writeAgent(thread.id, choice.name, csrf) ?? {};
        changed({ ...answer.thread, assigned_agent: answer.thread?.assigned_agent ?? choice.name });
        return answer;
      },
      // Taking back an assignment that started work stops that work; otherwise the earlier agent is set again.
      undo: async (answer) => {
        if (answer.job) return stopJob(answer.job.id, csrf);
        const back = await writeAgent(thread.id, previousAgent, csrf) ?? {};
        changed({ ...back.thread, assigned_agent: previousAgent });
      },
      undoButton: (answer) => answer.job ? { text: 'Stop', icon: 'stop' } : undefined,
      target,
    });
  }
  const owner = choice.kind === 'person' ? choice.id : '';
  return runAction({
    label: owner ? `Assigned to ${name}.` : 'Assignee cleared.',
    run: async () => {
      if (previousAgent) {
        await writeAgent(thread.id, '', csrf);
        changed({ assigned_agent: '' });
      }
      changed(await writeOwner(thread.id, owner, csrf));
    },
    // The earlier agent comes back only on a request that already ran; on a todo request it would start work.
    undo: async () => {
      changed(await writeOwner(thread.id, previousOwner, csrf));
      if (previousAgent && thread.status !== 'todo') {
        await writeAgent(thread.id, previousAgent, csrf);
        changed({ assigned_agent: previousAgent });
      }
    },
    target,
  });
}

// assignedAgentLabel names a request's assigned agent. A teammate's row already carries a label, never an agent name.
export function assignedAgentLabel(agents: AgentChoice[] | undefined, thread: Pick<Thread, 'assigned_agent' | 'mine'>) {
  const name = thread.assigned_agent;
  if (!name) return undefined;
  if (name === anyAgent) return 'Any agent';
  if (thread.mine === false) return name;
  return agents?.find((agent) => agent.name === name)?.label || name;
}

// ThreadAssign is what a request's Assignee picker needs: who can be picked, and where a saved pick goes.
export type ThreadAssign = { people: Person[]; agents?: AgentChoice[]; csrf: string; changed: (id: string, fields: Partial<Thread>) => void };

// ThreadAssigneePicker is a request's Assignee picker, on its card and its page. The current agent or owner is kept in
// the list even when it is no longer offered, so the button always names it.
export function ThreadAssigneePicker({ id, thread, assign, compact = false }: {
  id: string;
  thread: Thread;
  assign: ThreadAssign;
  compact?: boolean;
}) {
  const keep = [
    ...(thread.assigned_agent ? [{ value: agentValue(thread.assigned_agent), name: assignedAgentLabel(assign.agents, thread)!, agent: true }] : []),
    ...(thread.owner ? [{ value: personValue(thread.owner), name: thread.owner_name || thread.owner, agent: false }] : []),
  ];
  const options = assigneeOptions(assign.people, assign.agents, { notReadyOff: true, keep });
  return <AssigneePicker id={id} compact={compact} value={threadAssignee(thread)} options={options}
    onPick={(value) => void assignThread({ thread, value, options, csrf: assign.csrf, changed: (fields) => assign.changed(thread.id, fields) })}/>;
}

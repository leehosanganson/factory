import { createContext, useContext, useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import { useAnnounce } from './announcer';
import { Icon, IconButton } from './icons';
import { ToolsAndSkills, useAgentProfile } from './agent-tools';
import { Sheet, useLayer } from './layer';
import { useNarrowScreen } from './phone-fold';
import { phoneLayout } from './layout';
import { PartlySaved, runAction } from './actions';
import { Face } from './face';
import { threadLabel, type Thread } from './thread-card';
import { writeOwner, type Person } from './thread-owner';
import { agentLabel, type AgentChoice } from './agent-field';

// An assignee is one value: '' for no one, 'person:<id>' for a person, or 'agent:<name>' for an agent. The agent name
// 'automatic' lets Factory pick any available agent. On an existing ticket, assigning an agent starts work.
export const anyAgent = 'automatic';
export const personValue = (id: string) => `person:${id}`;
export const agentValue = (name: string) => `agent:${name}`;
export function parseAssignee(value: string): { kind: 'none' } | { kind: 'person'; id: string } | { kind: 'agent'; name: string } {
  if (value.startsWith('person:')) return { kind: 'person', id: value.slice('person:'.length) };
  if (value.startsWith('agent:')) return { kind: 'agent', name: value.slice('agent:'.length) };
  return { kind: 'none' };
}

// A short place cuts a long name, so the trigger shows this end of it apart from the name.
const notReady = / \(not ready\)$/;

export type AssigneeOption = { choice?: AgentChoice; role?: string; value: string; name: string; agent: boolean; disabled?: boolean };

// assigneeOptions lists No one, then the people, then the agents. With two or more agents, or none known, Any agent
// comes first among them. A known agent can take a ticket even while offline.
export function assigneeOptions(people: Person[], agents: AgentChoice[] | undefined, { withAgents = true, keep = [] as AssigneeOption[] } = {}) {
  const options: AssigneeOption[] = [{ value: '', name: 'No one', agent: false }];
  options.push(...people.map((person) => ({ value: personValue(person.id), name: person.name || person.id, agent: false })));
  if (withAgents) {
    if ((agents?.length ?? 0) !== 1) options.push({ value: agentValue(anyAgent), name: 'Any agent', agent: true });
    options.push(...(agents ?? []).map((agent) => ({ value: agentValue(agent.name), choice: agent, role: agent.role, name: agent.ready ? agent.label : `${agent.label} (not ready)`, agent: true })));
  }
  // A current value that is no longer offered, such as a disabled owner, still shows so the trigger names it.
  for (const option of keep) if (option.value && !options.some((known) => known.value === option.value)) options.push(option);
  return options;
}

// threadAssignee is the saved value checked in the menu: its assigned agent when one is set, otherwise its owner.
// (thread.agent is the latest run's agent, which can differ from the one assigned.)
export function threadAssignee(thread: Pick<Thread, 'assigned_agent' | 'owner'>) {
  if (thread.assigned_agent) return agentValue(thread.assigned_agent);
  return thread.owner ? personValue(thread.owner) : '';
}

function AssigneeFace({ option }: { option: AssigneeOption; }) {
  return <Face name={option.name.replace(notReady, '')} agent={option.agent} captioned/>;
}

type OptionProps = { option: AssigneeOption; checked: boolean; pick: () => void };

function PickOption({ option, checked, pick }: OptionProps) {
  return <button type="button" role="menuitemradio" aria-checked={checked} className="assignee-option" disabled={option.disabled} onClick={pick}>
    {option.value ? <AssigneeFace option={option}/> : <span className="assignee-no-face"/>}
    <span className="assignee-option-name">{option.name}{option.role && <small className="agent-role">{option.role}</small>}</span>
    {checked && <Icon name="check"/>}
  </button>;
}

function inspectButton(button: HTMLButtonElement | null) {
  if (!button) return;
  return () => {
    // A refresh can remove this button just before Enter. Never redirect it to an assignment.
    if (button === document.activeElement) button.closest<HTMLElement>('.assignee-menu')?.focus({ preventScroll: true });
  };
}

function AgentOption({ agent, option, checked, pick, inspecting, inspect }: OptionProps & {
  agent: AgentChoice; inspecting: boolean; inspect: (open: boolean) => void;
}) {
  const row = useRef<HTMLDivElement>(null);
  const back = useRef<HTMLButtonElement>(null);
  const [visible, setVisible] = useState(false);
  // A long directory should not poll profiles outside the scroll window.
  useEffect(() => {
    if (inspecting || !row.current) return;
    const observer = new IntersectionObserver(([entry]) => setVisible(entry.isIntersecting));
    observer.observe(row.current);
    return () => observer.disconnect();
  }, [inspecting]);
  const { report, profileFailed } = useAgentProfile(agent.name, visible || inspecting);
  const missing = report?.stale || profileFailed ? 0 : report?.items?.filter(item => item.state === 'missing').length;
  const returning = useRef(false);
  useLayoutEffect(() => {
    if (inspecting) back.current?.focus();
    else if (returning.current) row.current?.querySelector<HTMLButtonElement>('[role="menuitem"]')?.focus();
    returning.current = inspecting;
  }, [inspecting]);
  if (inspecting) return <div className="assignee-details">
    <div className="assignee-heading">
      <IconButton ref={back} icon="back" label="Back" onClick={() => inspect(false)}/>
      <strong>{agent.label}</strong><span className="muted">{agent.ready ? 'Ready' : 'Not ready'}</span>
    </div>
    <ToolsAndSkills compact report={report} failed={profileFailed || !report} loading={false}/>
    <button type="button" className="main" disabled={option.disabled || checked} onClick={pick}>Assign</button>
  </div>;
  return <div ref={row} className="assignee-agent">
    <PickOption option={option} checked={checked} pick={pick}/>
    {report && <IconButton ref={inspectButton} role="menuitem" icon="info" label={'Tools and skills for ' + agent.label}
      aria-description={missing ? missing + ' missing' : undefined} onClick={() => inspect(true)}>
      {!!missing && <small className="assignee-missing">{missing} missing</small>}
    </IconButton>}
  </div>;
}

// AdminInvites is true for a member who may not invite people. The People list is where a member sees the team, so it
// says who can.
export const AdminInvites = createContext(false);
const adminInvites = 'Only the admin can invite';

// AssigneePicker is the one Assignee control: a button that shows the current assignee and opens the list. On a
// desktop the list drops down under the button; on a phone it opens as a sheet. Arrow keys, Home and End move through
// it, Enter or Space activates the focused control, and Escape closes it and returns to the button.
export function AssigneePicker({ id, value, options, placeholder, onPick, onOpen, disabled, busy, compact = false, quiet = false, label = 'Assignee', note, runAgent }: {
  id: string;
  value: string;
  options: AssigneeOption[];
  placeholder?: string;
  onPick: (value: string) => void;
  onOpen?: () => void;
  disabled?: boolean;
  busy?: boolean;
  // compact shows the face only, or a dashed place for one when there is no one, as on a board card; the name stays in the button's accessible name.
  compact?: boolean;
  // quiet draws the trigger without its chip border, for a second field such as Reviewer.
  quiet?: boolean;
  label?: string;
  // note adds to the button's name and tooltip, such as who reviews an agent's work.
  note?: string;
  runAgent?: string;
}) {
  const phone = useNarrowScreen(phoneLayout);
  const inviteNote = useContext(AdminInvites) ? adminInvites : undefined;
  const [open, setOpen] = useState(false);
  const [inspected, setInspected] = useState('');
  const [query, setQuery] = useState('');
  const recent = useRef<string[]>([]);
  const searchable = options.some(item => item.agent) && options.some(item => !item.agent);
  const wrapper = useRef<HTMLSpanElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const clickedAway = useRef(false);
  const selected = options.find((option) => option.value === value) ?? (placeholder ? { value: '', name: placeholder, agent: false } : options[0]);
  const close = () => { setOpen(false); setQuery(''); setInspected(''); };
  const checked = () => menu.current?.querySelector<HTMLElement>('[aria-checked="true"]:not(:disabled)') ?? menu.current?.querySelector<HTMLElement>('button:not(:disabled)');
  // The Board and a ticket's side scroll, so an absolute list would be cut off by them. On a ticket the list also has to
  // lie above the dialog, so it goes to the browser's top layer.
  useLayoutEffect(() => {
    const list = menu.current;
    const button = trigger.current;
    const track = button?.closest('.ticket-lanes, .ticket-side, .ticket-choice');
    if (!open || phone || !list || !button || !track) return;
    const onTicket = track.matches('.ticket-side, .ticket-choice');
    if (onTicket) {
      list.popover = 'manual';
      list.showPopover();
    }
    const place = () => {
      const box = button.getBoundingClientRect();
      const below = window.innerHeight - box.bottom;
      const above = (track.matches('.ticket-choice') || below < list.scrollHeight) && box.top > below;
      list.style.position = 'fixed';
      if (onTicket) {
        list.style.right = 'auto';
        list.style.left = Math.max(8, Math.min(box.left, window.innerWidth - list.offsetWidth - 8)) + 'px';
      } else list.style.right = Math.max(8, Math.min(window.innerWidth - box.right, window.innerWidth - track.getBoundingClientRect().left - list.offsetWidth - 8)) + 'px';
      list.style.maxHeight = Math.min(360, (above ? box.top : below) - 12) + 'px';
      // Hold the edge beside the button, so the list stays with it when a search makes it shorter.
      list.style.top = above ? 'auto' : box.bottom + 4 + 'px';
      list.style.bottom = above ? window.innerHeight - box.top + 4 + 'px' : 'auto';
    };
    place();
    window.addEventListener('scroll', place, true);
    window.addEventListener('resize', place);
    return () => {
      window.removeEventListener('scroll', place, true);
      window.removeEventListener('resize', place);
    };
  }, [open, phone]);
  useLayer(menu, open && !phone, { close, initialFocus: checked, leaveFocus: () => clickedAway.current });
  useEffect(() => {
    if (!open || phone) return;
    clickedAway.current = false;
    function onPointerDown(event: PointerEvent) {
      if (wrapper.current?.contains(event.target as Node)) return;
      clickedAway.current = true;
      close();
    }
    document.addEventListener('pointerdown', onPointerDown, true);
    return () => document.removeEventListener('pointerdown', onPointerDown, true);
  }, [open, phone]);

  function pick(option: AssigneeOption) {
    recent.current = [option.value, ...recent.current.filter(value => value !== option.value)].slice(0, 3);
    close();
    trigger.current?.focus({ preventScroll: true });
    if (option.value !== value) onPick(option.value);
  }
  function move(event: ReactKeyboardEvent) {
    const root = menu.current;
    // The browser does not press a focused choice when Control or Command is held with Enter.
    if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && event.target instanceof HTMLButtonElement) {
      event.preventDefault();
      event.target.click();
      return;
    }
    if (!root || !['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
    if (event.target instanceof HTMLInputElement && (event.key === 'Home' || event.key === 'End')) return;
    const items = Array.from(root.querySelectorAll<HTMLButtonElement>(':is([role="menuitemradio"], [role="menuitem"]):not(:disabled)'));
    if (!items.length) return;
    event.preventDefault();
    const index = items.indexOf(document.activeElement as HTMLButtonElement);
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1
      : event.key === 'ArrowDown' ? (index + 1) % items.length : (index <= 0 ? items.length - 1 : index - 1);
    items[next].focus();
  }
  const inspecting = options.some(option => option.choice && option.value === inspected);
  useLayoutEffect(() => {
    if (inspected && !inspecting) {
      setInspected('');
      menu.current?.focus({ preventScroll: true });
    }
  }, [inspected, inspecting]);
  const matching = options.filter(item => inspecting ? item.value === inspected : item.name.toLowerCase().includes(query.trim().toLowerCase()));
  const rank = (option: AssigneeOption) => {
    const index = recent.current.indexOf(option.value);
    return index === -1 ? recent.current.length : index;
  };
  if (searchable) matching.sort((a, b) => rank(a) - rank(b));
  const groups = [
    { name: 'People', note: inviteNote, rows: matching.filter((option) => !option.agent) },
    { name: 'Agents', note: undefined, rows: matching.filter((option) => option.agent) },
  ].filter((group) => group.rows.length);
  useAnnounce(open && !groups.length && 'No matches');
  const list = <div ref={menu} className="assignee-menu" tabIndex={-1} data-search={searchable || undefined} onKeyDown={move}
    onBlur={(event) => { if (!phone && open && !wrapper.current?.contains(event.relatedTarget)) close(); }}>
    {!inspecting && searchable && <input type="search" aria-label="Find people or agents" placeholder="Find people or agents" value={query}
      onChange={event => setQuery(event.target.value)} onKeyDown={event => {
        if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
        event.preventDefault();
        const matches = menu.current?.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]:not(:disabled)');
        // An agent starts work. Never infer that choice from ambiguous search results.
        if (matches?.length === 1) matches[0].click();
        else matches?.[0]?.focus();
      }}/>}
    {!groups.length && <p className="muted">No matches</p>}
    <div role={inspecting ? undefined : 'menu'} aria-label={inspecting ? undefined : label} className="assignee-groups">
    {groups.map((group) => <div role={inspecting ? undefined : 'group'} aria-label={inspecting ? undefined : group.name} aria-description={group.note} key={group.name} className="assignee-group">
      {!inspecting && <p className="assignee-group-name" aria-hidden="true">{group.name}{group.note && <span>{group.note}</span>}</p>}
      {group.rows.map((option) => option.choice ? <AgentOption key={option.value} option={option} agent={option.choice}
        checked={option.value === selected.value} pick={() => pick(option)} inspecting={inspecting} inspect={show => {
          menu.current?.focus({ preventScroll: true });
          setInspected(show ? option.value : '');
        }}/> : <PickOption key={option.value} option={option} checked={option.value === selected.value} pick={() => pick(option)}/>)}
    </div>)}
    </div>
  </div>;
  // The menu checks the saved pin. The trigger can show who ran the last job without pinning them.
  const shown = runAgent && !selected.agent ? { value: 'run', name: runAgent, agent: true } : selected;
  const named = `${label}: ${shown.name}${note ? `, ${note}` : ''}`;
  return <span ref={wrapper} className={`assignee-picker${compact ? ' is-compact' : ''}${compact && !shown.value ? ' is-empty' : ''}${quiet ? ' is-quiet' : ''}`}
    // A board card swipes and opens on its own pointer events; the picker keeps them to itself.
    onPointerDown={(event) => event.stopPropagation()}>
    <button ref={trigger} id={id} type="button" className="assignee-trigger" aria-haspopup={phone ? 'dialog' : 'menu'} aria-expanded={open}
      aria-label={named} title={named} disabled={disabled} aria-busy={busy} aria-disabled={busy || undefined}
      onClick={() => { if (busy) return; if (open) close(); else { onOpen?.(); setOpen(true); } }}
      onKeyDown={(event) => {
        if (busy || (event.key !== 'ArrowDown' && event.key !== 'ArrowUp')) return;
        event.preventDefault();
        onOpen?.();
        setOpen(true);
      }}>
      {shown.value ? <AssigneeFace option={shown}/> : compact && <Icon name="assign"/>}
      {!compact && <><span className="assignee-name">{shown.name.replace(notReady, '')}</span>{notReady.test(shown.name) && <small className="assignee-ready">(not ready)</small>}<span className="assignee-chevron" aria-hidden="true"><Icon name="chevronDown"/></span></>}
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
  if (code === 'step_running') return 'This step is already running.';
  if (code === 'step_partner') return 'Choose a different agent for each step.';
  if (code === 'step_named') return 'Choose a named agent for this step.';
  if (code === 'step_changed') return 'The step changed. Refresh the ticket.';
  if (code === 'agent_not_ready') return 'This agent is not ready. Choose another agent.';
  if (code === 'thread_closed') return 'This ticket is already completed.';
  if (code === 'invalid_request') return 'That agent is not available. Choose another.';
  if (status === 404) return 'This ticket is not available.';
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

// writeAgent sets a request's agent ('' clears it). By default on an idle open request it starts a run, which comes back as job.
export function writeAgent(threadID: string, agent: string, csrf: string, start = true): Promise<AgentAnswer> {
  return send(`/ui/api/v1/threads/${encodeURIComponent(threadID)}/agent`, csrf, {
    method: 'PUT', headers: { 'Idempotency-Key': crypto.randomUUID() }, body: JSON.stringify(start ? { agent } : { agent, start }),
  }, agentRefusal);
}

const activeStep = (thread: Partial<Thread>) => !!thread.ticket_turn && thread.status === 'in_progress';

const stopJob = (jobID: string, csrf: string) => send(`/ui/api/v1/jobs/${encodeURIComponent(jobID)}/cancel`, csrf, { method: 'POST' },
  () => 'The work was not stopped. Open the ticket to stop it.');

// assignThread saves a pick from a request's Assignee picker and reports it once. An agent is set on the request (on
// a todo request that starts its work, and the toast offers Stop). A person, or No one, becomes the owner, after any
// agent is cleared. Such a pick is two writes: when the second fails the first is taken back, and the message says
// nothing changed, or, when that fails too, exactly what was saved. Undo works the same way. changed gets the saved
// fields so the card and the page show them at once.
export function assignThread({ thread, value, options, csrf, changed }: {
  thread: Thread;
  value: string;
  options: AssigneeOption[];
  csrf: string;
  changed: (fields: Partial<Thread>) => void;
}) {
  const choice = parseAssignee(value);
  const nameOf = (option: string) => (options.find((known) => known.value === option)?.name ?? '').replace(notReady, '');
  const name = nameOf(value);
  const target = `thread:${thread.id}`;
  const previousAgent = thread.assigned_agent ?? '';
  const previousOwner = thread.owner ?? '';
  const agentName = previousAgent ? nameOf(agentValue(previousAgent)) || previousAgent : '';
  if (choice.kind === 'agent') {
    return runAction({
      label: (answer: AgentAnswer) => answer.job ? `${name} started on “${threadLabel(thread)}”` : `Assigned to ${name}.`,
      run: async () => {
        const answer = await writeAgent(thread.id, choice.name, csrf) ?? {};
        changed({ ...answer.thread, assigned_agent: answer.thread?.assigned_agent ?? choice.name });
        return answer;
      },
      // A queued step may already have passed to the next agent by the time Undo runs.
      canUndo: (answer) => !!answer.job || !activeStep(answer.thread ?? thread),
      undo: async (answer) => {
        if (answer.job) return stopJob(answer.job.id, csrf);
        const back = await writeAgent(thread.id, previousAgent, csrf, false) ?? {};
        changed({ ...back.thread, assigned_agent: previousAgent });
      },
      undoButton: (answer) => answer.job ? { text: 'Stop' } : undefined,
      // The started banner is about this request only; it ends when the person opens another one or the composer.
      fleeting: (answer) => !!answer.job,
      target,
    });
  }
  const owner = choice.kind === 'person' ? choice.id : '';
  // Taking or skipping a queued step cancels its job. Never split that into
  // a clear and an owner write, or offer Undo that would start another job.
  if (activeStep(thread)) {
    return runAction({
      label: owner ? `Assigned to ${name}.` : 'Step skipped.',
      run: async () => {
        const answer: AgentAnswer = await send(`/ui/api/v1/threads/${encodeURIComponent(thread.id)}/agent`, csrf, {
          method: 'PUT', headers: { 'Idempotency-Key': crypto.randomUUID() }, body: JSON.stringify({ agent: '', owner: owner || undefined }),
        }, agentRefusal);
        changed({ ...answer.thread, assigned_agent: '', run_agent: undefined });
      },
      target,
    });
  }
  const ownerChanges = owner !== previousOwner;
  // The latest owner change is the only one Undo takes back.
  let undoOwner: (() => Promise<Partial<Thread>>) | undefined;
  const saveOwner = async () => {
    const saved = await writeOwner(thread.id, owner, previousOwner, csrf);
    undoOwner = saved.undo;
    changed(saved.fields);
  };
  return runAction({
    label: owner ? `Assigned to ${name}.` : 'Assignee cleared.',
    run: async () => {
      if (previousAgent) {
        await writeAgent(thread.id, '', csrf);
        changed({ assigned_agent: '' });
      }
      if (!ownerChanges) return;
      try {
        await saveOwner();
      } catch (error) {
        if (!previousAgent) throw error;
        const lost = owner ? `${name} was not set as assignee` : 'the owner was not cleared';
        try {
          await writeAgent(thread.id, previousAgent, csrf, false);
          changed({ assigned_agent: previousAgent });
        } catch {
          throw new PartlySaved(`${agentName} was removed, but ${lost}.`);
        }
        throw new Error(`${sentenceStart(lost)}. Nothing changed.`, { cause: error });
      }
    },
    undo: async () => {
      if (undoOwner) {
        changed(await undoOwner());
        undoOwner = undefined;
      }
      if (!previousAgent) return;
      try {
        await writeAgent(thread.id, previousAgent, csrf, false);
        changed({ assigned_agent: previousAgent });
      } catch (error) {
        if (!ownerChanges) throw error;
        // The owner stays put back and Undo ends: writing the pick again, or trying the agent again later, could replace
        // a choice someone made in between.
        const ownerName = nameOf(personValue(previousOwner)) || previousOwner;
        const saved = previousOwner ? `${ownerName} is the owner again` : 'The owner was cleared';
        throw new PartlySaved(`${saved}, but ${agentName} was not set again.`, true);
      }
    },
    target,
  });
}

const sentenceStart = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

// assignReviewer saves a pick from the Reviewer picker: the person who approves an agent's work. It sets the owner and
// leaves the agent as it is.
export function assignReviewer({ thread, value, options, csrf, changed }: {
  thread: Pick<Thread, 'id' | 'owner'>;
  value: string;
  options: AssigneeOption[];
  csrf: string;
  changed: (fields: Partial<Thread>) => void;
}) {
  const choice = parseAssignee(value);
  const owner = choice.kind === 'person' ? choice.id : '';
  const name = options.find((option) => option.value === value)?.name ?? owner;
  const previousOwner = thread.owner ?? '';
  return runAction({
    label: owner ? `Reviewer: ${name}.` : 'Reviewer cleared.',
    run: async () => {
      const saved = await writeOwner(thread.id, owner, previousOwner, csrf);
      changed(saved.fields);
      return saved;
    },
    undo: async (saved) => changed(await saved.undo()),
    target: `thread:${thread.id}`,
  });
}

// assignedAgentLabel names a request's assigned agent. Someone else's row already carries a label, never an agent name.
export function assignedAgentLabel(agents: AgentChoice[] | undefined, thread: Pick<Thread, 'assigned_agent' | 'mine'>) {
  const name = thread.assigned_agent;
  if (!name) return undefined;
  if (name === anyAgent) return 'Any agent';
  if (thread.mine === false) return name;
  return agentLabel(agents, name);
}

// ThreadAssign is what a request's Assignee picker needs: who can be picked, and where a saved pick goes.
export type ThreadAssign = { people: Person[]; agents?: AgentChoice[]; csrf: string; changed: (id: string, fields: Partial<Thread>) => void;
  work?: (thread: Thread, working: boolean) => Promise<void>;
  pending?: ReadonlySet<string>;
  self?: string;
  movingToWork?: () => boolean;
  // saved shows a saved priority, label list or place; labels are the names already used on the board.
  saved?: (id: string, fields: Partial<Thread>) => void; labels?: string[];
  // refused reads the board again after a change to one of those was not saved.
  refused?: () => void };

// ThreadAssigneePicker is a request's Assignee picker, on its card and its page. The current agent or owner is kept in
// the list even when it is no longer offered, so the button always names it.
export function ThreadAssigneePicker({ id, thread, assign, compact = false, runAgent, turnNote }: {
  // turnNote says who the request waits for, when the ring round this face shows it.
  turnNote?: string;
  runAgent?: string;
  id: string;
  thread: Thread;
  assign: ThreadAssign;
  compact?: boolean;
}) {
  const moving = useRef(false);
  const keep = [
    ...(thread.assigned_agent ? [{ value: agentValue(thread.assigned_agent), name: assignedAgentLabel(assign.agents, thread)!, agent: true }] : []),
    ...(thread.owner ? [{ value: personValue(thread.owner), name: thread.owner_name || thread.owner, agent: false }] : []),
  ];
  const options = assigneeOptions(assign.people, assign.agents, { keep });
  return <AssigneePicker id={id} compact={compact} runAgent={runAgent} value={threadAssignee(thread)} options={options} note={turnNote}
    onOpen={() => { moving.current = !!assign.movingToWork?.(); }}
    onPick={(value) => {
      if (moving.current && !thread.ticket_turn && !thread.owner && assign.self && value === personValue(assign.self) && assign.work) void assign.work(thread, true);
      else void assignThread({ thread, value, options, csrf: assign.csrf, changed: (fields) => assign.changed(thread.id, fields) });
    }}/>;
}

// ThreadReviewerPicker is the request page's Reviewer picker, shown alongside an agent: the person who
// approves the agent's work. It lists people only, and a pick keeps the agent.
export function ThreadReviewerPicker({ id, thread, assign }: { id: string; thread: Thread; assign: ThreadAssign }) {
  const keep = thread.owner ? [{ value: personValue(thread.owner), name: thread.owner_name || thread.owner, agent: false }] : [];
  const options = assigneeOptions(assign.people, assign.agents, { withAgents: false, keep });
  return <AssigneePicker id={id} label="Reviewer" quiet value={thread.owner ? personValue(thread.owner) : ''} options={options}
    onPick={(value) => void assignReviewer({ thread, value, options, csrf: assign.csrf, changed: (fields) => assign.changed(thread.id, fields) })}/>;
}

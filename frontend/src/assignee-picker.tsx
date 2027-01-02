import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import { useAnnounce } from './announcer';
import { Icon, IconButton } from './icons';
import { ToolsAndSkills, useAgentProfile } from './agent-tools';
import { Sheet, useLayer, useMenuOpening } from './layer';
import { useNarrowScreen } from './phone-fold';
import { phoneLayout } from './layout';
import { notify, runAction, sameSession } from './actions';
import { Select } from './select';
import { Face } from './face';
import { threadLabel, type Thread } from './thread-card';
import { shownAssignment, writeOwner, type Person } from './thread-owner';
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

export type AssigneeOption = { choice?: AgentChoice; role?: string; value: string; name: string; agent: boolean; disabled?: boolean; face?: string };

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

// nameMe says You for the reader, whose face keeps the initials of their name.
export const nameMe = (options: AssigneeOption[], me?: string) =>
  options.map(o => me && o.value === personValue(me) ? { ...o, name: 'You', face: o.name } : o);

// threadAssignee is the saved value checked in the menu: its assigned agent when one is set, otherwise its owner.
// (thread.agent is the latest run's agent, which can differ from the one assigned.)
export function threadAssignee(thread: Pick<Thread, 'assigned_agent' | 'owner'>) {
  if (thread.assigned_agent) return agentValue(thread.assigned_agent);
  return thread.owner ? personValue(thread.owner) : '';
}

function AssigneeFace({ option }: { option: AssigneeOption; }) {
  return <Face name={option.name.replace(notReady, '')} agent={option.agent} captioned/>;
}

type OptionProps = { start?: boolean; option: AssigneeOption; checked: boolean; pick: () => void };

function PickOption({ option, checked, pick, start }: OptionProps) {
  return <button type="button" role="menuitemradio" aria-checked={checked} className="assignee-option" disabled={option.disabled} onClick={pick}>
    {option.value ? <AssigneeFace option={option}/> : <span className="assignee-no-face"/>}
    <span className="assignee-option-name">{option.name}{option.role && <small className="agent-role">{option.role}</small>}</span>
    {start && <span className="assignee-start">Start</span>}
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

function AgentOption({ agent, option, checked, pick, start, inspecting, inspect, keepRoom }: OptionProps & {
  agent: AgentChoice; inspecting: boolean; inspect: (open: boolean) => void; keepRoom: () => void;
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
  useLayoutEffect(() => { if (report) keepRoom(); }, [report, keepRoom]);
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
    <button type="button" className="main" disabled={option.disabled || (checked && !start)} onClick={pick}>{start ? 'Start' : 'Assign'}</button>
  </div>;
  return <div ref={row} className="assignee-agent">
    <PickOption start={start} option={option} checked={checked} pick={pick}/>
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

type PickerChoice = {
  value: string;
  onPick: (value: string) => void;
  ticketTitle?: string;
  startAgent?: (value: string, checker: string) => Promise<string> | undefined;
};

// AssigneePicker is the one Assignee control: a button that shows the current assignee and opens the list. On a
// desktop the list drops down under the button; on a phone it opens as a sheet. Arrow keys, Home and End move through
// it, Enter or Space activates the focused control, and Escape closes it and returns to the button.
export function AssigneePicker({ id, value, options, placeholder, onPick, onOpen, disabled, busy, compact = false, quiet = false, label = 'Assignee', note, runAgent, allowCheck }: {
  allowCheck?: boolean;
  id: string;
  value: string;
  options: AssigneeOption[];
  placeholder?: string;
  onPick: (value: string) => void;
  onOpen?: () => PickerChoice | undefined;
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
  // Once one agent has shown its tools button, every row keeps the room for it, also when that agent or its report goes
  // away. So a tap meant for the button never picks an agent.
  const [tools, setTools] = useState(false);
  const keepRoom = useCallback(() => setTools(true), []);
  const inviteNote = useContext(AdminInvites) ? adminInvites : undefined;
  const { opening: choice, begin: setChoice, close: dismiss } = useMenuOpening<PickerChoice>();
  const open = !!choice;
  const startAgent = choice?.startAgent;
  const begin = () => setChoice(onOpen?.() ?? { value, onPick });
  const [inspected, setInspected] = useState('');
  const [checker, setChecker] = useState('');
  const [starting, setStarting] = useState(false);
  const [failure, setFailure] = useState('');
  useAnnounce(failure, 'assertive');
  const [query, setQuery] = useState('');
  const recent = useRef<string[]>([]);
  const searchable = options.some(item => item.agent) && options.some(item => !item.agent);
  const wrapper = useRef<HTMLSpanElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const clickedAway = useRef(false);
  const selected = options.find((option) => option.value === value) ?? (placeholder ? { value: '', name: placeholder, agent: false } : options[0]);
  const close = useCallback(() => { dismiss(); setChecker(''); setFailure(''); setQuery(''); setInspected(''); }, [dismiss]);
  useLayoutEffect(() => {
    if (startAgent && !allowCheck) close();
    else if (checker && !options.some(option => option.choice?.name === checker)) setChecker('');
  }, [startAgent, allowCheck, close, checker, options]);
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
  }, [open, phone, close]);

  function pick(option: AssigneeOption) {
    if (starting) return;
    recent.current = [option.value, ...recent.current.filter(value => value !== option.value)].slice(0, 3);
    if (option.agent && startAgent) {
      const list = menu.current;
      const currentSession = sameSession();
      const result = startAgent(option.value, checker);
      if (result) {
        setStarting(true);
        setFailure('');
        void result.then(message => {
          setStarting(false);
          if (menu.current !== list) {
            if (message && currentSession()) notify(`“${choice.ticketTitle}”: ${message}`, 'error');
            return;
          }
          if (message) setFailure(option.name + ': ' + message);
          else close();
        });
      } else close();
      return;
    }
    close();
    trigger.current?.focus({ preventScroll: true });
    if (choice && option.value !== choice.value) choice.onPick(option.value);
  }
  function move(event: ReactKeyboardEvent) {
    if ((event.target as HTMLElement).closest('.select-picker')) return;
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
  const available = startAgent && checker ? options.filter(item => !item.agent || item.choice && item.choice.name !== checker) : options;
  const matching = available.filter(item => inspecting ? item.value === inspected : item.name.toLowerCase().includes(query.trim().toLowerCase()));
  const rank = (option: AssigneeOption) => {
    const index = recent.current.indexOf(option.value);
    return index === -1 ? recent.current.length : index;
  };
  if (searchable) matching.sort((a, b) => rank(a) - rank(b));
  const groups = [
    { name: 'People', note: inviteNote, rows: matching.filter((option) => !option.agent) },
    { name: startAgent ? 'Build' : 'Agents', note: undefined, rows: matching.filter((option) => option.agent) },
  ].filter((group) => group.rows.length);
  if (startAgent) groups.reverse();
  useAnnounce(open && !groups.length && 'No matches');
  const list = <div ref={menu} className="assignee-menu" aria-busy={starting || undefined} tabIndex={-1} data-search={searchable || undefined} onKeyDown={move}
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
    {startAgent && !inspecting && <div className="assignee-check">
      <label htmlFor={id + '-check'}>Check</label>
      <Select id={id + '-check'} listboxLabel="Check" value={checker} disabled={starting} onChange={event => { setChecker(event.target.value); setFailure(''); }}>
        <option value="">Skip check</option>
        {options.map(({ choice }) => choice && <option key={choice.name} value={choice.name} disabled={!choice.ready}>{choice.label}</option>)}
      </Select>
    </div>}
    {failure && <p className="error">{failure}</p>}
    {!groups.length && <p className="muted">No matches</p>}
    <div role={inspecting ? undefined : 'menu'} aria-label={inspecting ? undefined : label} className="assignee-groups" data-tools={tools || undefined}>
    {groups.map((group) => <div role={inspecting ? undefined : 'group'} aria-label={inspecting ? undefined : group.name} aria-description={group.note} key={group.name} className="assignee-group">
      {!inspecting && <p className="assignee-group-name" aria-hidden="true">{group.name}{group.note && <span>{group.note}</span>}</p>}
      {group.rows.map((option) => option.choice ? <AgentOption start={!!startAgent} key={option.value} option={option} agent={option.choice}
        checked={option.value === (choice?.value ?? selected.value)} pick={() => pick(option)} inspecting={inspecting} keepRoom={keepRoom} inspect={show => {
          menu.current?.focus({ preventScroll: true });
          setInspected(show ? option.value : '');
        }}/> : <PickOption start={!!startAgent && option.agent} key={option.value} option={option} checked={option.value === (choice?.value ?? selected.value)} pick={() => pick(option)}/>)}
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
      onClick={() => { if (busy) return; if (open) close(); else begin(); }}
      onKeyDown={(event) => {
        if (busy || (event.key !== 'ArrowDown' && event.key !== 'ArrowUp')) return;
        event.preventDefault();
        if (!open) begin();
      }}>
      {shown.value ? <AssigneeFace option={shown}/> : compact && <Icon name="assign"/>}
      {!compact && <><span className="assignee-name">{shown.name.replace(notReady, '')}</span>{notReady.test(shown.name) && <small className="assignee-ready">(not ready)</small>}<span className="assignee-chevron" aria-hidden="true"><Icon name="chevronDown"/></span></>}
    </button>
    {open && !phone && list}
    {open && phone && <Sheet open onClose={close} className="assignee-sheet" labelledBy={`${id}-sheet-title`} initialFocus={checked} returnFocus={() => trigger.current}>
      <h2 id={`${id}-sheet-title`}>{label}</h2>
      {list}
    </Sheet>}
  </span>;
}

type AgentAnswer = { thread: Thread; job?: { id: string } | null };

// agentRefusal turns the agent route's error into one plain sentence.
function agentRefusal(status: number, code: string) {
  if (code === 'issue_changed') return 'Open the latest issue on the ticket before starting.';
  if (code === 'issue_unavailable') return 'The issue is unavailable. Check GitHub.';
  if (code === 'step_running') return 'This step is already running.';
  if (code === 'step_partner') return 'Choose a different agent for each step.';
  if (code === 'step_named') return 'Choose a named agent for this step.';
  if (code === 'step_changed') return 'The step changed. Refresh the ticket.';
  if (code === 'agent_not_ready') return 'This agent is not ready. Choose another agent.';
  if (code === 'thread_blocked') return 'This ticket is waiting for another ticket. Complete or remove its blockers first.';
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

async function writeAssignment(thread: Thread, fields: object, assign: ThreadAssign): Promise<AgentAnswer> {
  try {
    const answer: AgentAnswer = await send(`/ui/api/v1/threads/${encodeURIComponent(thread.id)}/agent`, assign.csrf, {
      method: 'PUT', headers: { 'Idempotency-Key': crypto.randomUUID() }, body: JSON.stringify({ ...fields, issue_version: thread.github_issue?.version, shown: shownAssignment(thread) }),
    }, agentRefusal);
    const saved = answer.thread;
    if (!saved) throw new Error('The assignee was not saved. Try again.');
    // Empty fields are omitted from a full server response, not from a patch.
    assign.changed(thread.id, { assigned_agent: undefined, owner: undefined, owner_name: undefined, owner_mine: false, active_step: undefined, owner_revision: undefined, steps: undefined, step_turn: undefined, ticket_turn: undefined, review: undefined, ...saved });
    return answer;
  } catch (error) {
    assign.refresh?.(thread.id);
    throw error;
  }
}

const stopJob = (jobID: string, csrf: string) => send(`/ui/api/v1/jobs/${encodeURIComponent(jobID)}/cancel`, csrf, { method: 'POST' },
  () => 'The work was not stopped. Open the ticket to stop it.');

function assignThread(thread: Thread, value: string, options: AssigneeOption[], assign: ThreadAssign, checker?: string) {
  const choice = parseAssignee(value);
  const name = options.find(option => option.value === value)?.name.replace(notReady, '') ?? '';
  const step = !!thread.active_step;
  const agent = choice.kind === 'agent' ? choice.name : '';
  if (agent && assign.reviewIssue?.() === false) return;
  const owner = choice.kind === 'person' ? choice.id : '';
  const label = value ? `Assigned to ${name}.` : step ? 'Step skipped.' : 'Assignee cleared.';
  if (!agent && !thread.assigned_agent && !step) return assignOwner(thread, owner, label, assign);
  const changeOwner = !agent && (step || owner !== (thread.owner ?? ''));
  const previous = shownAssignment(thread);
  return runAction({
    label: ({ job, thread: saved }: AgentAnswer) => job ? `${saved.run_agent || agentLabel(assign.agents, saved.agent || saved.assigned_agent)} started on “${threadLabel(thread)}”` : label,
    inlineFailure: checker !== undefined,
    run: () => writeAssignment(thread, { agent, checker: checker || undefined, owner: changeOwner ? owner : undefined }, assign),
    canUndo: answer => !!answer.job || !step,
    undo: async (answer) => {
      if (answer.job) return stopJob(answer.job.id, assign.csrf);
      const restore = changeOwner ? { owner: previous.owner, chosen: !!previous.owner || !!previous.revision } : {};
      await writeAssignment(answer.thread, { agent: previous.agent, start: false, ...restore }, assign);
    },
    undoButton: (answer) => answer.job ? { text: 'Stop' } : undefined,
    fleeting: (answer) => !!answer.job,
    target: `thread:${thread.id}`,
  });
}

function assignOwner(thread: Thread, owner: string, label: string, assign: ThreadAssign) {
  return runAction({
    label,
    run: async () => {
      const saved = await writeOwner(thread, owner, assign.csrf, assign.refresh);
      assign.changed(thread.id, saved.fields);
      return saved;
    },
    undo: async saved => assign.changed(thread.id, await saved.undo()),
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
  refresh?: (id: string) => void;
  pending?: ReadonlySet<string>;
  self?: string;
  movingToWork?: () => Thread | undefined;
  reviewIssue?: () => boolean;
  // saved shows a saved priority, label list or place; labels are the names already used on the board.
  saved?: (id: string, fields: Partial<Thread>) => void; labels?: string[];
  // refused reads the board again after a change to one of those was not saved.
  refused?: () => void };

// ThreadAssigneePicker is a request's Assignee picker, on its card and its page. The current agent or owner is kept in
// the list even when it is no longer offered, so the button always names it.
export function ThreadAssigneePicker({ id, thread, assign, compact = false, runAgent, turnNote, allowCheck }: {
  allowCheck?: boolean;
  // turnNote says who the request waits for, when the ring round this face shows it.
  turnNote?: string;
  runAgent?: string;
  id: string;
  thread: Thread;
  assign: ThreadAssign;
  compact?: boolean;
}) {
  const keep = [
    ...(thread.assigned_agent ? [{ value: agentValue(thread.assigned_agent), name: assignedAgentLabel(assign.agents, thread)!, agent: true }] : []),
    ...(thread.owner ? [{ value: personValue(thread.owner), name: thread.owner_name || thread.owner, agent: false }] : []),
  ];
  const options = assigneeOptions(assign.people, assign.agents, { keep });
  const pick = (value: string) => void assignThread(thread, value, options, assign);
  return <AssigneePicker allowCheck={allowCheck} id={id} compact={compact} runAgent={runAgent} value={threadAssignee(thread)} options={options} note={turnNote}
    onPick={pick}
    onOpen={() => {
      if (allowCheck && (assign.agents?.length ?? 0) > 1) return {
        value: threadAssignee(thread), onPick: pick, ticketTitle: threadLabel(thread),
        startAgent: (value, checker) => assignThread(thread, value, options, assign, checker)?.then(result => {
          if (result.ok) return '';
          return result.error instanceof Error ? result.error.message : 'The agent did not start.';
        }),
      };
      const started = assign.movingToWork?.();
      if (!started) return;
      return { value: threadAssignee(started), onPick(value) {
        if (!started.ticket_turn && !started.owner && assign.self && value === personValue(assign.self) && assign.work) { if (assign.reviewIssue?.() !== false) void assign.work(started, true); }
        else void assignThread(started, value, options, assign);
      } };
    }}/>;
}

// ThreadReviewerPicker is the request page's Reviewer picker, shown alongside an agent: the person who
// approves the agent's work. It lists people only, and a pick keeps the agent.
export function ThreadReviewerPicker({ id, thread, assign }: { id: string; thread: Thread; assign: ThreadAssign }) {
  const keep = thread.owner ? [{ value: personValue(thread.owner), name: thread.owner_name || thread.owner, agent: false }] : [];
  const options = assigneeOptions(assign.people, assign.agents, { withAgents: false, keep });
  return <AssigneePicker id={id} label="Reviewer" quiet value={thread.owner ? personValue(thread.owner) : ''} options={options}
    onPick={value => {
      const choice = parseAssignee(value);
      const owner = choice.kind === 'person' ? choice.id : '';
      const name = options.find(option => option.value === value)?.name ?? owner;
      void assignOwner(thread, owner, owner ? 'Reviewer: ' + name + '.' : 'Reviewer cleared.', assign);
    }}/>;
}

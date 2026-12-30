import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { agentValue, anyAgent, AssigneePicker, assigneeOptions, parseAssignee, personValue } from './assignee-picker';
import type { AgentChoice } from './agent-field';
import type { Person } from './thread-owner';
import { runAction } from './actions';
import { useAnnounce } from './announcer';
import { LinkedFrom } from './ticket-asset-lists';
import { AssetTag } from './asset-tag';
import { type ApiError, api, idempotency } from './api';
import { Sheet } from './layer';
import { shorten } from './recent-requests';
import { useFolderLabel } from './folder-names';
import { RepositoryField } from './repository-field';
import { describeSchedule, onReaderClock } from './schedule-rules';
import { SchedulePicker } from './schedule-words';
import { UpdatedLine } from './updated';

// ScheduleStart is a request to repeat, carried from a finished request or a saved one.
export type ScheduleStart = { repository: string; task: string };
export type ScheduleAssignee = { kind: 'automatic' } | { kind: 'agent'; agent: string } | { kind: 'person'; owner: string };
export type ScheduleDefinition = ScheduleStart & { assignee?: ScheduleAssignee; id: string; asset_id?: string; status: string; cron: string; time_zone?: string; owner?: string; revision?: number; updated_at?: string; updated_by?: string };

const assigneeValue = (saved?: ScheduleAssignee) => saved?.kind === 'person' ? personValue(saved.owner) : agentValue(saved?.kind === 'agent' ? saved.agent : anyAgent);

function values(form: HTMLFormElement) {
  const data = new FormData(form);
  const pick = parseAssignee(String(data.get('assignee')));
  const assignee: ScheduleAssignee = pick.kind === 'person' ? { kind: 'person', owner: pick.id }
    : pick.kind === 'agent' && pick.name !== anyAgent ? { kind: 'agent', agent: pick.name } : { kind: 'automatic' };
  return { assignee, cron: String(data.get('cron') || '').trim(), time_zone: String(data.get('time_zone')), repository: String(data.get('repository') || '').trim(), task: String(data.get('task') || '') };
}

// ScheduleFields are the fields New schedule and Edit schedule share: the request, when it runs, then where and who for.
function ScheduleFields({ picker, repositoryID, taskID, repositories, people, agents, initial, run, error, note, children }: {
  picker: string;
  repositoryID: string;
  taskID: string;
  repositories?: string[];
  people: Person[];
  agents?: AgentChoice[];
  initial?: Partial<ScheduleDefinition>;
  run: 'First' | 'Next' | 'Paused';
  error: string;
  note?: ReactNode;
  children: ReactNode;
}) {
  useAnnounce(error, 'assertive');
  const saved = initial?.assignee;
  const automatic = agentValue(anyAgent);
  // A new schedule starts with an agent. Any agent stays only for a schedule that already has it, or while no agent is known.
  const [first] = useState(initial?.id ? assigneeValue(saved) : agentValue((agents?.find((agent) => agent.ready) ?? agents?.[0])?.name ?? anyAgent));
  const [value, setValue] = useState(first);
  const options = assigneeOptions(people, agents, { keep: [
    { value: automatic, name: 'Any agent', agent: true },
    { value, name: saved?.kind === 'agent' ? saved.agent : 'Choose who', agent: saved?.kind === 'agent', disabled: true },
  ] }).filter((option) => option.value && (option.value !== automatic || first === automatic));
  return <>
    <label className="visually-hidden" htmlFor={taskID}>Ticket</label>
    <textarea id={taskID} name="task" rows={4} maxLength={262144} required placeholder="What needs doing each time?" defaultValue={initial?.task}/>
    <SchedulePicker id={picker} saved={initial} run={run}>
      <div className="schedule-where">
        <RepositoryField id={repositoryID} label="Project" repositories={repositories} defaultValue={initial?.repository}/>
        <input type="hidden" name="assignee" value={value}/>
        <AssigneePicker id={`${picker}-assignee`} options={options} value={value} onPick={setValue}/>
      </div>
    </SchedulePicker>
    {note}
    {error && <p className="error" data-message="error">{error}</p>}
    <div className="composer-actions">{children}</div>
  </>;
}

// NewScheduleSheet keeps what was typed while it is closed. start fills it in, and focus goes to how often it runs,
// the one thing still to choose.
export function NewScheduleSheet({ open, start, repositories, people, agents, csrf, onClose, onCreated }: {
  open: boolean;
  start: ScheduleStart | null;
  repositories?: string[];
  people: Person[];
  agents?: AgentChoice[];
  csrf: string;
  onClose: () => void;
  onCreated: () => Promise<unknown>;
}) {
  const form = useRef<HTMLFormElement>(null);
  const attempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const [formKey, setFormKey] = useState(0);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    const input = values(event.currentTarget);
    const fingerprint = JSON.stringify(input);
    // A retry of the same schedule keeps its key, so a lost answer cannot create it twice.
    if (attempt.current?.fingerprint !== fingerprint) attempt.current = { fingerprint, key: idempotency() };
    const key = attempt.current.key;
    setPending(true);
    setError('');
    const runs = describeSchedule({ cron: input.cron, zone: input.time_zone }).replace(/^./, (first) => first.toLowerCase());
    const outcome = await runAction({
      label: (response) => `Schedule ${response.replayed ? 'was already created' : 'created'}. It runs ${runs}.`,
      run: () => api<{ replayed?: boolean }>('/v1/schedules', { method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': key }, body: fingerprint }, csrf),
      inlineFailure: true,
    });
    setPending(false);
    if (!outcome.ok) {
      setError((outcome.error as ApiError).message);
      return;
    }
    attempt.current = null;
    onClose();
    setFormKey((value) => value + 1);
    await onCreated();
  }

  return <Sheet open={open} onClose={onClose} className="request-composer schedule-sheet" labelledBy="new-schedule-title"
    initialFocus={() => form.current?.querySelector<HTMLElement>(start ? '#schedule-repeat input:checked' : '#schedule-task')}
    kept={() => !!form.current?.querySelector<HTMLTextAreaElement>('#schedule-task')?.value.trim()}>
    <h2 id="new-schedule-title">New schedule</h2>
    <form key={formKey} ref={form} className="schedule-form" autoComplete="off" onSubmit={(event) => void create(event)}>
      <ScheduleFields people={people} agents={agents} picker="schedule" repositoryID="schedule-repository" taskID="schedule-task" repositories={repositories} initial={start ?? undefined} run="First" error={error}>
        <button type="button" className="secondary" onClick={onClose}>Cancel</button>
        <button id="schedule-submit" type="submit" aria-busy={pending || undefined} disabled={pending}>{pending ? 'Creating…' : 'Create schedule'}</button>
      </ScheduleFields>
    </form>
  </Sheet>;
}

// EditScheduleSheet changes one schedule. onSave rejects with the reason to show here.
// newer is the version somebody saved while this sheet was open; the typed text stays, and saving replaces that version.
export function EditScheduleSheet({ definition, updated, assign, newer, repositories, people, agents, onClose, onSave, returnFocus }: {
  definition: ScheduleDefinition;
  // The list is read again while the sheet is open, so its time can be newer than the definition.
  updated: { updated_at?: string; updated_by?: string };
  assign?: boolean;
  newer?: ScheduleDefinition;
  repositories?: string[];
  people: Person[];
  agents?: AgentChoice[];
  onClose: () => void;
  onSave: (change: Omit<ReturnType<typeof values>, 'assignee'> & { assignee?: ScheduleAssignee }) => Promise<void>;
  returnFocus: () => HTMLElement | null | undefined;
}) {
  const folderLabel = useFolderLabel();
  const cancel = useRef<HTMLButtonElement>(null);
  const removed = newer?.status === 'removed';
  const conflict = newer && (removed ? 'This schedule was removed while you were editing, so your changes cannot be saved.'
    : `This schedule changed while you were editing. Your changes are not saved. It now reads “${shorten(newer.task)}”, ${describeSchedule(onReaderClock(newer)).replace(/^./, (first) => first.toLowerCase())}, in ${folderLabel(newer.repository).text}.`);
  useAnnounce(conflict, 'assertive');
  // The safe choice has the focus, so Enter never saves over the newer version by surprise.
  useEffect(() => { if (newer) cancel.current?.focus(); }, [newer]);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    setPending(true);
    setError('');
    try {
      const { assignee, ...change } = values(event.currentTarget);
      // An assignee nobody changed is left out, so a schedule whose assignee was removed can still be edited.
      const same = assigneeValue(assignee) === assigneeValue((newer ?? definition).assignee);
      await onSave(same ? change : { ...change, assignee });
    } catch (failure) {
      if (mounted.current) setError((failure as Error).message);
    } finally {
      if (mounted.current) setPending(false);
    }
  }

  return <Sheet open onClose={onClose} className="request-composer schedule-sheet" labelledBy="edit-schedule-title" returnFocus={returnFocus}
    initialFocus={assign ? () => document.getElementById(`edit-${definition.id}-assignee`) : undefined}>
    <div className="schedule-title"><h2 id="edit-schedule-title">Edit schedule</h2><AssetTag type="Schedule" id={definition.asset_id}/></div>
    <UpdatedLine time={updated.updated_at} by={updated.updated_by}/>
    <form className="schedule-form" aria-label={`Edit schedule ${definition.id}`} autoComplete="off" onSubmit={(event) => void save(event)}>
      <ScheduleFields people={people} agents={agents} picker={`edit-${definition.id}`} repositoryID={`edit-repository-${definition.id}`} taskID={`edit-task-${definition.id}`} repositories={repositories} initial={definition} run={(newer ?? definition).status === 'paused' ? 'Paused' : 'Next'} error={error} note={conflict && <p className="schedule-conflict" data-message="error">{conflict}</p>}>
        <button ref={cancel} type="button" className="secondary" onClick={onClose}>{removed ? 'Close' : newer ? 'Discard my changes' : 'Cancel'}</button>
        {!removed && <button type="submit" className={newer ? 'secondary schedule-replace' : undefined} aria-busy={pending || undefined} disabled={pending}>{pending ? 'Saving…' : newer ? 'Replace newer version' : 'Save schedule'}</button>}
      </ScheduleFields>
      {!removed && <LinkedFrom id={definition.asset_id}/>}
    </form>
  </Sheet>;
}

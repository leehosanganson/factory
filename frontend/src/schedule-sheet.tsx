import { useContext, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { runAction } from './actions';
import { useAnnounce } from './announcer';
import { type ApiError, api, idempotency } from './api';
import { Sheet } from './layer';
import { shorten } from './recent-requests';
import { FolderProjectsContext, RepositoryField, repositoryLabel } from './repository-field';
import { SchedulePicker, describeCron } from './schedule-words';

// ScheduleStart is a request to repeat, carried from a finished request or a saved one.
export type ScheduleStart = { repository: string; task: string };
export type ScheduleDefinition = ScheduleStart & { id: string; status: string; cron: string; owner?: string };

function values(form: HTMLFormElement) {
  const data = new FormData(form);
  return { cron: String(data.get('cron') || '').trim(), repository: String(data.get('repository') || '').trim(), task: String(data.get('task') || '') };
}

// ScheduleFields are the fields New schedule and Edit schedule share: the request, then when and where it runs as a sentence.
function ScheduleFields({ picker, repositoryID, taskID, repositories, initial, run, error, note, children }: {
  picker: string;
  repositoryID: string;
  taskID: string;
  repositories?: string[];
  initial?: Partial<ScheduleDefinition>;
  run: 'First' | 'Next' | 'Paused';
  error: string;
  note?: ReactNode;
  children: ReactNode;
}) {
  useAnnounce(error, 'assertive');
  return <>
    <label htmlFor={taskID}>Request</label>
    <textarea id={taskID} name="task" rows={4} maxLength={262144} required placeholder="What needs doing each time?" defaultValue={initial?.task}/>
    <SchedulePicker id={picker} initialCron={initial?.cron} run={run} project={
      <span className="when-part when-project"><span aria-hidden="true">in</span>
        <RepositoryField id={repositoryID} label="Project" repositories={repositories} defaultValue={initial?.repository}/>
      </span>}/>
    {note}
    {error && <p className="error" data-message="error">{error}</p>}
    <div className="composer-actions">{children}</div>
  </>;
}

// NewScheduleSheet keeps what was typed while it is closed. start fills it in, and focus goes to how often it runs,
// the one thing still to choose.
export function NewScheduleSheet({ open, start, repositories, csrf, onClose, onCreated }: {
  open: boolean;
  start: ScheduleStart | null;
  repositories?: string[];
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
    const runs = describeCron(input.cron).replace(/^./, (first) => first.toLowerCase());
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
    initialFocus={() => form.current?.querySelector<HTMLElement>(start ? '#schedule-repeat' : '#schedule-task')}
    kept={() => !!form.current?.querySelector<HTMLTextAreaElement>('#schedule-task')?.value.trim()}>
    <h2 id="new-schedule-title">New schedule</h2>
    <form key={formKey} ref={form} className="schedule-form" autoComplete="off" onSubmit={(event) => void create(event)}>
      <ScheduleFields picker="schedule" repositoryID="schedule-repository" taskID="schedule-task" repositories={repositories} initial={start ?? undefined} run="First" error={error}>
        <button type="button" className="secondary" onClick={onClose}>Cancel</button>
        <button id="schedule-submit" type="submit" disabled={pending}>{pending ? 'Creating…' : 'Create schedule'}</button>
      </ScheduleFields>
    </form>
  </Sheet>;
}

// EditScheduleSheet changes one schedule. onSave rejects with the reason to show here.
// newer is the version somebody saved while this sheet was open; the typed text stays, and saving replaces that version.
export function EditScheduleSheet({ definition, newer, repositories, onClose, onSave, returnFocus }: {
  definition: ScheduleDefinition;
  newer?: ScheduleDefinition;
  repositories?: string[];
  onClose: () => void;
  onSave: (change: { cron: string; repository: string; task: string }) => Promise<void>;
  returnFocus: () => HTMLElement | null | undefined;
}) {
  const folders = useContext(FolderProjectsContext);
  const cancel = useRef<HTMLButtonElement>(null);
  const removed = newer?.status === 'removed';
  const conflict = newer && (removed ? 'This schedule was removed while you were editing, so your changes cannot be saved.'
    : `This schedule changed while you were editing. Your changes are not saved. It now reads “${shorten(newer.task)}”, ${describeCron(newer.cron).replace(/^./, (first) => first.toLowerCase())}, in ${repositoryLabel(newer.repository, folders)}.`);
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
      await onSave(values(event.currentTarget));
    } catch (failure) {
      if (mounted.current) setError((failure as Error).message);
    } finally {
      if (mounted.current) setPending(false);
    }
  }

  return <Sheet open onClose={onClose} className="request-composer schedule-sheet" labelledBy="edit-schedule-title" returnFocus={returnFocus}>
    <h2 id="edit-schedule-title">Edit schedule</h2>
    <form className="schedule-form" aria-label={`Edit schedule ${definition.id}`} autoComplete="off" onSubmit={(event) => void save(event)}>
      <ScheduleFields picker={`edit-${definition.id}`} repositoryID={`edit-repository-${definition.id}`} taskID={`edit-task-${definition.id}`} repositories={repositories} initial={definition} run={(newer ?? definition).status === 'paused' ? 'Paused' : 'Next'} error={error} note={conflict && <p className="schedule-conflict" data-message="error">{conflict}</p>}>
        <button ref={cancel} type="button" className="secondary" onClick={onClose}>{removed ? 'Close' : newer ? 'Discard my changes' : 'Cancel'}</button>
        {!removed && <button type="submit" className={newer ? 'secondary schedule-replace' : undefined} disabled={pending}>{pending ? 'Saving…' : newer ? 'Replace newer version' : 'Save schedule'}</button>}
      </ScheduleFields>
    </form>
  </Sheet>;
}

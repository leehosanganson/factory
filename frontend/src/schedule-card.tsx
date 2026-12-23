import { useContext, useEffect, useRef, useState } from 'react';
import { type ApiError, api } from './api';
import { date, shortDate } from './dates';
import { confirmLayer, MenuButton } from './layer';
import { shorten } from './recent-requests';
import { FolderProjectsContext, repositoryLabel } from './repository-field';
import { EditScheduleSheet, type ScheduleDefinition } from './schedule-sheet';
import { describeCron, nextWords } from './schedule-words';
import { jobStatus, StatusChip } from './status';
import type { Person } from './thread-owner';

export type Schedule = { id: string; status: string; cron: string; revision: number; pending_occurrence_at?: string; skipped_occurrences?: { count: number; first_at: string; last_at: string } };
type ScheduleRun = { occurrence_at: string; status: string; job_id: string };

// The newest run is worth a chip on the row only when it asks for attention or is still going.
const tellingRuns = ['failed', 'needs_you', 'working'];

// ScheduleCard is one schedule: what it does, when and where, and its next run. The row opens in place for the whole
// request and its recent runs.
export function ScheduleCard({ schedule, repositories, people, me, revision, csrf, onInspect, onRefresh, onError }: {
  schedule: Schedule;
  repositories?: string[];
  people: Person[];
  me?: string;
  revision: number;
  csrf: string;
  onInspect: (id: string) => void;
  onRefresh: () => Promise<Schedule[]>;
  onError: (message: string, tone?: 'error' | 'success') => void;
}) {
  const [runs, setRuns] = useState<ScheduleRun[]>();
  const [runsFailed, setRunsFailed] = useState(false);
  const [definition, setDefinition] = useState<ScheduleDefinition | null>();
  const [open, setOpen] = useState(false);
  const [edit, setEdit] = useState<{ definition: ScheduleDefinition; etag: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);
  const folders = useContext(FolderProjectsContext);
  const path = `/v1/schedules/${encodeURIComponent(schedule.id)}`;
  const removed = schedule.status === 'removed';
  const paused = schedule.status === 'paused';

  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  // The list leaves out what a schedule does, so each row reads it once for every saved version.
  useEffect(() => {
    let active = true;
    api<ScheduleDefinition>(path, {}, csrf)
      .then((value) => { if (active) setDefinition(value); })
      .catch(() => { if (active) setDefinition((known) => known ?? null); });
    return () => { active = false; };
  }, [path, schedule.revision, csrf]);
  useEffect(() => {
    let active = true;
    api<{ runs?: ScheduleRun[] }>(`${path}/runs?limit=5`, {}, csrf)
      .then((page) => { if (active) { setRuns(page.runs || []); setRunsFailed(false); } })
      .catch(() => { if (active) setRunsFailed(true); });
    return () => { active = false; };
  }, [path, revision, csrf]);

  async function act(work: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    try { await work(); }
    catch (error) { if (mounted.current) onError((error as Error).message); }
    finally { if (mounted.current) setBusy(false); }
  }

  const openEdit = () => act(async () => {
    let etag = '';
    const latest = await api<ScheduleDefinition>(path, {}, csrf, (response) => { etag = response.headers.get('ETag') || ''; });
    if (!etag) throw new Error('The schedule response did not include a revision ETag. Refresh and try again.');
    if (mounted.current) setEdit({ definition: latest, etag });
  });

  const runNow = () => act(async () => {
    await api(`${path}/run`, { method: 'POST' }, csrf);
    if (!mounted.current) return;
    setOpen(true);
    onError('Run started now. It appears under Recent runs.', 'success');
    const page = await api<{ runs?: ScheduleRun[] }>(`${path}/runs?limit=5`, {}, csrf);
    if (mounted.current) setRuns(page.runs || []);
  });

  // send makes one change to the version the person saw. It returns the reason when a newer version is in the way.
  async function send(method: 'PATCH' | 'DELETE', etag: string, done: string, body?: object) {
    try {
      await api(path, { method, headers: { ...(body ? { 'Content-Type': 'application/json' } : {}), 'If-Match': etag }, ...(body ? { body: JSON.stringify(body) } : {}) }, csrf);
    } catch (error) {
      const { code } = error as ApiError;
      if (code !== 'revision_conflict' && code !== 'precondition_required') throw error;
      if (mounted.current) setEdit(null);
      await onRefresh();
      onError(code === 'revision_conflict' ? 'Schedule changed since this view was loaded. The list is refreshed; review it and open edit again before trying again.' : 'The server requires a current revision. The list is refreshed; review it and try the action again.');
      return;
    }
    if (!mounted.current) return;
    setEdit(null);
    onError(`Schedule ${done}.`, 'success');
    await onRefresh();
    // The removed row took its menu with it, so focus goes to the list's heading.
    if (method === 'DELETE') document.getElementById('schedules-title')?.focus();
  }

  const change = (action: 'pause' | 'resume' | 'remove') => act(async () => {
    const current = (await onRefresh()).find((item) => item.id === schedule.id);
    if (!current) throw new Error('Schedule is no longer available. The list has been refreshed.');
    const etag = `"${current.revision}"`;
    if (action === 'remove') await send('DELETE', etag, 'removed');
    else await send('PATCH', etag, `${action}d`, { action });
  });

  async function remove() {
    if (await confirmLayer({ title: 'Remove schedule?', body: 'Requests it already started are not changed.', action: 'Remove', danger: true })) await change('remove');
  }

  const when = describeCron(schedule.cron);
  // Another person's request is named by who set it up; opening the row shows its words.
  const other = definition?.owner && definition.owner !== me ? definition.owner : '';
  const name = other ? `Schedule by ${people.find((person) => person.id === other)?.name || 'another person'}`
    : definition ? shorten(definition.task) : definition === null ? 'Schedule' : 'Loading…';
  const last = runs?.length ? jobStatus(runs[0]) : null;
  const next = schedule.status === 'active' ? nextWords(schedule.cron) : '';
  const facts = [when === 'Custom timing' ? `Custom timing (${schedule.cron}, UTC)` : when, definition && repositoryLabel(definition.repository, folders), next].filter(Boolean);
  const more = `schedule-more-${schedule.id}`;
  return (
    <article className="schedule-row">
      <div className="schedule-line">
        <div className="schedule-words">
          <h3 title={`Stored as ${schedule.cron} (UTC)`}>
            <button type="button" className="schedule-open" aria-expanded={open} aria-controls={open ? more : undefined} onClick={() => setOpen(!open)}>{name}</button>
          </h3>
          <p className="schedule-facts">{facts.map((fact) => <span key={fact}>{fact}</span>)}</p>
        </div>
        <span className="schedule-id" title={schedule.id} hidden />
        {paused ? <span className="status-chip status" data-status="paused">Paused</span>
          : !removed && last && tellingRuns.includes(last.key) && <StatusChip status={last} className="status" title="Last run"/>}
        {!removed && <MenuButton label={`More for ${name}`} className="page-more" menuClassName="page-more-menu" disabled={busy}>
          <button type="button" onClick={() => void runNow()}>Run now</button>
          <button type="button" onClick={() => void openEdit()}>Edit</button>
          <button type="button" onClick={() => void change(paused ? 'resume' : 'pause')}>{paused ? 'Resume' : 'Pause'}</button>
          <button type="button" className="danger-text" onClick={() => void remove()}>Remove</button>
        </MenuButton>}
      </div>
      {open && <div className="schedule-more" id={more}>
        {definition && definition.task.trim() !== name && <p className="schedule-task">{definition.task}</p>}
        {definition === null && <p className="muted">Factory could not load this request.</p>}
        {schedule.pending_occurrence_at && <p className="muted">Waiting to start: the run due <time dateTime={schedule.pending_occurrence_at} title={date(schedule.pending_occurrence_at)}>{shortDate(schedule.pending_occurrence_at)}</time></p>}
        {schedule.skipped_occurrences && <p className="muted" title={`${date(schedule.skipped_occurrences.first_at)} to ${date(schedule.skipped_occurrences.last_at)}`}>
          Skipped {schedule.skipped_occurrences.count} run{schedule.skipped_occurrences.count === 1 ? '' : 's'}, from {shortDate(schedule.skipped_occurrences.first_at)} to {shortDate(schedule.skipped_occurrences.last_at)}
        </p>}
        <h4>Recent runs</h4>
        {!runs ? <p className="muted">{runsFailed ? 'Factory could not load the runs. Try Refresh.' : 'Loading…'}</p>
          : !runs.length ? <p className="muted">No runs yet.</p>
            : <ul className="schedule-runs">
              {runs.map((run) => <li key={run.job_id}>
                <a className="schedule-run-link" href={`#job-${encodeURIComponent(run.job_id)}`} title={date(run.occurrence_at)} aria-label={`Open run from ${shortDate(run.occurrence_at)}`} data-job-id={run.job_id}
                  onClick={(event) => {
                    event.preventDefault();
                    onInspect(run.job_id);
                  }}>{shortDate(run.occurrence_at)}</a>
                <StatusChip status={jobStatus(run)} className="status"/>
              </li>)}
            </ul>}
      </div>}
      {edit && <EditScheduleSheet definition={edit.definition} repositories={repositories} onClose={() => setEdit(null)}
        onSave={(values) => send('PATCH', edit.etag, 'updated', { action: 'edit', ...values })}/>}
    </article>
  );
}

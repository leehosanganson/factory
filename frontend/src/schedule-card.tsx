import { useEffect, useRef, useState } from 'react';
import { type ApiError, api } from './api';
import { IconButton } from './icons';
import { confirmLayer } from './layer';
import { RepositoryField } from './repository-field';
import { SchedulePicker, describeCron } from './schedule-words';
import { jobStatus, StatusChip } from './status';

export type Schedule = { id: string; status: string; cron: string; revision: number; pending_occurrence_at?: string; skipped_occurrences?: { count: number; first_at: string; last_at: string } };
type ScheduleDefinition = { id: string; status: string; cron: string; repository: string; task: string };

export function ScheduleCard({ schedule, repositories, revision, csrf, onInspect, onRefresh, onError }: { schedule: Schedule; repositories?: string[]; revision: number; csrf: string; onInspect: (id: string) => void; onRefresh: () => Promise<Schedule[]>; onError: (message: string, tone?: 'error' | 'success') => void }) {
  const [runs, setRuns] = useState<{ occurrence_at: string; status: string; job_id: string }[]>([]);
  const [edit, setEdit] = useState<ScheduleDefinition | null>(null);
  const [editETag, setEditETag] = useState('');
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  useEffect(() => { let active = true; void api<{ runs?: typeof runs }>(`/v1/schedules/${encodeURIComponent(schedule.id)}/runs?limit=5`, {}, csrf).then((page) => { if (active) setRuns(page.runs || []); }).catch((error) => { if (active) onError((error as Error).message); }); return () => { active = false; }; }, [schedule.id, revision, csrf, onError]);
  async function openEdit() {
    setBusy(true);
    try {
      let etag = '';
      const definition = await api<ScheduleDefinition>(`/v1/schedules/${encodeURIComponent(schedule.id)}`, {}, csrf, (response) => { etag = response.headers.get('ETag') || ''; });
      if (!etag) throw new Error('The schedule response did not include a revision ETag. Refresh and try again.');
      if (mounted.current) { setEdit(definition); setEditETag(etag); }
    } catch (error) { if (mounted.current) onError((error as Error).message); }
    finally { if (mounted.current) setBusy(false); }
  }
  async function runNow() {
    if (busy) return;
    setBusy(true);
    try {
      await api(`/v1/schedules/${encodeURIComponent(schedule.id)}/run`, { method: 'POST' }, csrf);
      if (!mounted.current) return;
      onError('Run started now. It appears under Recent runs.', 'success');
      const page = await api<{ runs?: typeof runs }>(`/v1/schedules/${encodeURIComponent(schedule.id)}/runs?limit=5`, {}, csrf);
      if (mounted.current) setRuns(page.runs || []);
    } catch (error) { if (mounted.current) onError((error as Error).message); }
    finally { if (mounted.current) setBusy(false); }
  }
  async function mutate(action: 'edit' | 'pause' | 'resume' | 'remove', form?: HTMLFormElement) {
    if (busy) return;
    setBusy(true);
    try {
      let etag = editETag;
      if (action !== 'edit') {
        const latest = await onRefresh();
        const current = latest.find((item) => item.id === schedule.id);
        if (!current) throw new Error('Schedule is no longer available. The list has been refreshed.');
        etag = `"${current.revision}"`;
      }
      let body: string | undefined;
      if (action === 'edit' && form) {
        const values = new FormData(form);
        body = JSON.stringify({ action, cron: String(values.get('cron') || '').trim(), repository: String(values.get('repository') || '').trim(), task: String(values.get('task') || '') });
      } else if (action !== 'remove') body = JSON.stringify({ action });
      await api(`/v1/schedules/${encodeURIComponent(schedule.id)}`, { method: action === 'remove' ? 'DELETE' : 'PATCH', headers: { ...(body ? { 'Content-Type': 'application/json' } : {}), 'If-Match': etag }, ...(body ? { body } : {}) }, csrf);
      if (!mounted.current) return;
      setEdit(null); setEditETag(''); onError(`Schedule ${action === 'remove' ? 'removed' : action === 'pause' ? 'paused' : action === 'resume' ? 'resumed' : 'updated'}.`, 'success'); await onRefresh();
    } catch (error) {
      if (!mounted.current) return;
      const failure = error as ApiError;
      if (failure.code === 'revision_conflict' || failure.code === 'precondition_required') {
        setEdit(null); setEditETag('');
        await onRefresh();
        onError(failure.code === 'revision_conflict' ? 'Schedule changed since this view was loaded. The list is refreshed; review it and open edit again before trying again.' : 'The server requires a current revision. The list is refreshed; review it and try the action again.');
      } else onError(failure.message);
    } finally { if (mounted.current) setBusy(false); }
  }
  return (
    <article className="schedule-row">
      <div className="schedule-heading">
        <h3 title={`Stored as ${schedule.cron} (UTC)`}>{describeCron(schedule.cron)}</h3>
        <span className={`status ${schedule.status}`}>{schedule.status.charAt(0).toUpperCase() + schedule.status.slice(1)}</span>
      </div>
      <span className="schedule-id" title={schedule.id} hidden />
      {schedule.pending_occurrence_at && (
        <p className="schedule-summary">Waiting to start: the run due {new Date(schedule.pending_occurrence_at).toLocaleString()}</p>
      )}
      {schedule.skipped_occurrences && (
        <p className="schedule-summary">
          Skipped {schedule.skipped_occurrences.count} run{schedule.skipped_occurrences.count === 1 ? '' : 's'}{', from '}
          {new Date(schedule.skipped_occurrences.first_at).toLocaleString()}{' to '}
          {new Date(schedule.skipped_occurrences.last_at).toLocaleString()}
        </p>
      )}
      <div className="actions" aria-label={`Schedule ${schedule.id} controls`}>
        <IconButton icon="edit" label="Edit" disabled={busy || schedule.status === 'removed'} onClick={() => void openEdit()} />
        {schedule.status !== 'removed' && (
          <button className="secondary" type="button" disabled={busy} onClick={() => void runNow()}>
            Run now
          </button>
        )}
        {schedule.status !== 'removed' && (
          <button
            className="secondary"
            type="button"
            disabled={busy}
            onClick={() => void mutate(schedule.status === 'paused' ? 'resume' : 'pause')}
          >
            {schedule.status === 'paused' ? 'Resume' : 'Pause'}
          </button>
        )}
        {schedule.status !== 'removed' && (
          <IconButton icon="trash" label={`Remove schedule ${describeCron(schedule.cron)}`} disabled={busy}
            onClick={() => {
              void confirmLayer({ title: 'Remove schedule?', body: 'Requests it already started are not changed.', action: 'Remove', danger: true })
                .then((ok) => { if (ok) void mutate('remove'); });
            }}
          />
        )}
      </div>
      {edit && (
        <form
          className="schedule-form schedule-edit"
          aria-label={`Edit schedule ${schedule.id}`}
          onSubmit={(event) => {
            event.preventDefault();
            void mutate('edit', event.currentTarget);
          }}
        >
          <h4>Edit schedule</h4>
          <SchedulePicker id={`edit-${schedule.id}`} initialCron={edit.cron} />
          <RepositoryField
            id={`edit-repository-${schedule.id}`}
            label="Project"
            repositories={repositories}
            value={edit.repository}
            onChange={(repository) => setEdit({ ...edit, repository })}
          />
          <label htmlFor={`edit-task-${schedule.id}`}>Request</label>
          <textarea
            id={`edit-task-${schedule.id}`}
            name="task"
            rows={4}
            maxLength={262144}
            required
            value={edit.task}
            onChange={(event) => setEdit({ ...edit, task: event.target.value })}
          />
          <div className="actions">
            <button type="submit" disabled={busy}>
              Save schedule
            </button>
            <button
              className="secondary"
              type="button"
              disabled={busy}
              onClick={() => {
                setEdit(null);
                setEditETag('');
              }}
            >
              Cancel
            </button>
          </div>
        </form>
      )}
      <h4 className="schedule-runs-title">Recent runs</h4>
      {runs.length === 0 ? (
        <p className="muted">No runs yet.</p>
      ) : (
        <ul className="schedule-runs">
          {runs.map((run) => (
            <li key={run.job_id}>
              <span className="schedule-run-time">{new Date(run.occurrence_at).toLocaleString()}</span>
              <StatusChip status={jobStatus(run)} className="status"/>
              <a
                className="schedule-run-link"
                href={`#job-${encodeURIComponent(run.job_id)}`}
                aria-label={`Open request ${run.job_id}`}
                onClick={(e) => {
                  e.preventDefault();
                  onInspect(run.job_id);
                }}
              >
                Open
              </a>
            </li>
          ))}
        </ul>
      )}
    </article>
  );
}

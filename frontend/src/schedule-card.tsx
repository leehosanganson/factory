import { useEffect, useRef, useState } from 'react';
import { agentLabel, type AgentChoice } from './agent-field';
import { userHref } from './route';
import { Face } from './face';
import { useAnnounce } from './announcer';
import { type ApiError, api } from './api';
import { date, shortDate } from './dates';
import { Icon, type IconName, Tooltip } from './icons';
import { confirmLayer, MenuButton } from './layer';
import { ListError, LoadingRows } from './page';
import { shorten } from './recent-requests';
import { FolderName, useFolderLabel } from './folder-names';
import { EditScheduleSheet, type ScheduleDefinition, type ScheduleAssignee } from './schedule-sheet';
import { describeSchedule, nextWords, onReaderClock, otherZone, plainCron } from './schedule-rules';
import { type Fact, Facts, ScheduleWhen } from './schedule-words';
import { UpdatedLine } from './updated';
import { jobStatus, StatusChip, statusEntry, type StatusKey } from './status';
import type { Person } from './thread-owner';

export type Schedule = { assignee?: ScheduleAssignee; needs_assignee?: boolean; id: string; status: string; cron: string; time_zone?: string; revision: number; updated_at?: string; updated_by?: string; pause_reason?: string; next_run_at?: string; pending_occurrence_at?: string; skipped_occurrences?: { count: number; first_at: string; last_at: string }; open_thread_id?: string };
// A teammate's run has only a ticket, and an agent's run a ticket and a job. One from before that has only a job.
type ScheduleRun = { occurrence_at: string; status: string; state?: StatusKey; waiting?: string } & ({ job_id: string; thread_id?: string } | { thread_id: string; job_id?: never });

// The mark in front of a row is its newest run. The words name the run, so they are never read as the schedule being
// switched on.
const lastRunWords: Partial<Record<StatusKey, string>> = { todo: 'Last ticket in Todo', failed: 'Last run failed', needs_you: 'Last run needs you', review: 'Last run ready to review', working: 'Running now', done: 'Last run done', stopped: 'Last run stopped', queued: 'Run waiting' };
const runsFailure = 'Factory could not load the runs.';
const definitionFailure = 'Factory could not load this schedule.';
const staleFailure = 'This schedule changed, and Factory could not load the newer schedule.';

const ticketLink = (id: string) => `#request/${encodeURIComponent(id)}`;
// A run stands where its ticket stands, so one that waits for a person says so here too.
const runStatus = (run: ScheduleRun) => run.state ? statusEntry(run.state) : jobStatus(run);

const changedMeanwhile = (error: unknown) => ['revision_conflict', 'precondition_required'].includes((error as ApiError).code ?? '');

const listHeading = () => document.getElementById('schedules-title') ?? document.getElementById('operations-title');

// ScheduleCard is one schedule: what it does, when and where, and its next run. The row opens in place for the whole
// request and its recent runs.
export function ScheduleCard({ schedule, repositories, people, agents, me, revision, csrf, onInspect, onRefresh, onError, opened, onEditing }: {
  schedule: Schedule;
  repositories?: string[];
  people: Person[];
  agents?: AgentChoice[];
  me?: string;
  revision: number;
  csrf: string;
  onInspect: (id: string) => void;
  onRefresh: () => Promise<Schedule[] | null>;
  onError: (message: string, tone?: 'error' | 'success') => void;
  // opened is true while the page's address names this schedule.
  opened: boolean;
  // onEditing says whether this schedule's Edit sheet is open, so the page keeps the row, and the typed text, until it closes.
  onEditing: (open: boolean) => void;
}) {
  const [runs, setRuns] = useState<ScheduleRun[]>();
  const [runsAttempt, setRunsAttempt] = useState(0);
  const [runsFailed, setRunsFailed] = useState(false);
  const [definition, setDefinition] = useState<ScheduleDefinition | null>();
  const [open, setOpen] = useState(false);
  const [edit, setEdit] = useState<{ assign?: boolean; definition: ScheduleDefinition; etag: string; newer?: ScheduleDefinition } | null>(null);
  const [attempt, setAttempt] = useState(0);
  const sheet = useRef<typeof edit>(null);
  const unread = useRef(false);
  const [stale, setStale] = useState(false);
  const row = useRef<HTMLElement>(null);
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);
  const folderLabel = useFolderLabel();
  const path = `/v1/schedules/${encodeURIComponent(schedule.id)}`;
  const removed = schedule.status === 'removed';
  const paused = schedule.status === 'paused';

  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  // The list leaves out what a schedule does, so each row reads it once for every saved version. A read that failed is
  // tried again whenever the list is read again, and from the open row.
  useEffect(() => {
    let active = true;
    const read = (failed: boolean) => { unread.current = failed; setStale(failed); };
    api<ScheduleDefinition>(path, {}, csrf)
      .then((value) => { if (active) { read(false); setDefinition(value); } })
      .catch(() => { if (active) { read(true); setDefinition((known) => known ?? null); } });
    return () => { active = false; };
  }, [path, schedule.revision, csrf, attempt]);
  useEffect(() => { if (unread.current) setAttempt((value) => value + 1); }, [revision]);
  useEffect(() => {
    let active = true;
    api<{ runs?: ScheduleRun[] }>(`${path}/runs?limit=5`, {}, csrf)
      .then((page) => { if (active) { setRuns(page.runs || []); setRunsFailed(false); } })
      .catch(() => { if (active) setRunsFailed(true); });
    return () => { active = false; };
  }, [path, revision, csrf, runsAttempt]);

  async function act(work: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    try { await work(); }
    catch (error) { if (mounted.current) onError((error as Error).message); }
    finally { if (mounted.current) setBusy(false); }
  }

  async function readLatest() {
    let etag = '';
    const latest = await api<ScheduleDefinition>(path, {}, csrf, (response) => { etag = response.headers.get('ETag') || ''; });
    if (!etag) throw new Error('The schedule response did not include a revision ETag. Refresh and try again.');
    return { definition: latest, etag };
  }

  function showEdit(next: typeof edit) {
    sheet.current = next;
    setEdit(next);
    onEditing(!!next);
  }

  const openEdit = (assign = false) => act(async () => {
    const latest = await readLatest();
    if (mounted.current) showEdit({ ...latest, assign });
  });

  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { if (opened && !removed && !edit) void openEdit(); }, [opened]);

  // saveEdit saves over the version the sheet knows. When a newer one is in the way nothing is saved: the sheet stays
  // open with the typed text, shows the newer version, and only a second, knowing save replaces it. An answer that comes
  // after its sheet was closed never touches a sheet opened since; it is told as a notice.
  async function saveEdit(values: { cron: string; time_zone: string; repository: string; task: string; assignee?: ScheduleAssignee }) {
    if (!edit) return;
    const showing = () => mounted.current && sheet.current === edit;
    try {
      await write('PATCH', edit.etag, { action: 'edit', ...values });
    } catch (error) {
      const conflict = changedMeanwhile(error);
      const newer = conflict && showing() ? await readLatest().catch(() => null) : null;
      if (!showing()) {
        if (mounted.current) onError(conflict ? 'This schedule changed while you were editing, so your changes were not saved.' : `Your changes to the schedule were not saved. ${(error as Error).message}`);
        void onRefresh();
        return;
      }
      if (!conflict) throw error;
      if (!newer) throw new Error('This schedule changed while you were editing, and Factory could not load the newer version. Your changes are not saved. Try again.', { cause: error });
      showEdit({ ...edit, etag: newer.etag, newer: newer.definition });
      void onRefresh();
      return;
    }
    if (!mounted.current) return;
    if (showing()) showEdit(null);
    onError('Schedule updated.', 'success');
    await onRefresh();
  }

  const runNow = () => act(async () => {
    await api(`${path}/run`, { method: 'POST' }, csrf);
    if (!mounted.current) return;
    setOpen(true);
    onError('Ticket created.', 'success');
    setRunsAttempt((value) => value + 1);
  });

  const write = (method: 'PATCH' | 'DELETE', etag: string, body?: object) =>
    api(path, { method, headers: { ...(body ? { 'Content-Type': 'application/json' } : {}), 'If-Match': etag }, ...(body ? { body: JSON.stringify(body) } : {}) }, csrf);

  // send makes one change from the menu to the version the list shows. A newer version in the way stops it.
  async function send(method: 'PATCH' | 'DELETE', etag: string, done: string, body?: object) {
    try {
      await write(method, etag, body);
    } catch (error) {
      if (!changedMeanwhile(error)) throw error;
      await onRefresh();
      onError('This schedule changed meanwhile, so nothing was done. The list is up to date now. Check it and try again.');
      return;
    }
    if (!mounted.current) return;
    onError(`Schedule ${done}.`, 'success');
    await onRefresh();
    // The removed row took its menu with it, so focus goes to the list's heading.
    if (method === 'DELETE') listHeading()?.focus();
  }

  const change = (action: 'pause' | 'resume' | 'remove') => act(async () => {
    const rows = await onRefresh();
    if (!rows) throw new Error('Factory could not read your schedules, so nothing was done. Try again.');
    const current = rows.find((item) => item.id === schedule.id);
    if (!current) throw new Error('Schedule is no longer available. The list has been refreshed.');
    const etag = `"${current.revision}"`;
    if (action === 'remove') await send('DELETE', etag, 'removed');
    else await send('PATCH', etag, `${action}d`, { action });
  });

  async function remove() {
    if (await confirmLayer({ title: 'Remove schedule?', body: 'Tickets it already started are not changed.', action: 'Remove', danger: true })) await change('remove');
  }

  // The Try again button goes away once the request is read, so focus moves to the row first.
  function retryDefinition() {
    row.current?.querySelector<HTMLElement>('.schedule-open')?.focus();
    setAttempt((value) => value + 1);
  }

  function retryRuns() {
    row.current?.querySelector<HTMLElement>('.schedule-open')?.focus();
    setRunsFailed(false);
    setRunsAttempt((value) => value + 1);
  }

  // A name read earlier stays when a newer version could not be read; the open row says so.
  const failure = definition === null ? definitionFailure : stale && staleFailure;
  useAnnounce(open && !runs && !runsFailed && 'Loading recent runs.', 'polite', 1000);
  useAnnounce(open && runsFailed && runsFailure, 'assertive');
  useAnnounce(open && failure, 'assertive');
  const { cron, zone } = onReaderClock(schedule);
  const other = otherZone(zone);
  // Keep attribution separate so two schedules by the same person are distinguishable.
  const author = definition?.owner && definition.owner !== me ? definition.owner : '';
  const creator = author && `By ${people.find((person) => person.id === author)?.name || 'another person'}`;
  const name = definition ? definition.task.trim().split('\n')[0].slice(0, 300) : definition === null ? 'Schedule' : 'Loading…';
  // A short request is its own title, which wraps when the row opens; a longer one is shown whole inside.
  const whole = !!definition && shorten(definition.task) === definition.task.trim();
  const last = !removed && (runs?.[0]?.job_id || runs?.[0]?.state) ? runStatus(runs[0]) : null;
  const lastWords = last && lastRunWords[last.key];
  const mark: { icon: IconName; words: string; tone?: string } = removed ? { icon: 'trash', words: 'Removed' }
    // Factory paused it, so a person has to look at why.
    : paused && schedule.pause_reason ? { icon: 'warning', words: `Paused: ${schedule.pause_reason}`, tone: 'warn' }
    : paused ? { icon: 'pause', words: 'Paused' }
    : last && lastWords ? { icon: last.icon, words: lastWords, tone: last.tone } : { icon: 'clock', words: 'Active' };
  const blocked = schedule.status === 'active' && !!schedule.open_thread_id;
  const next = !blocked && schedule.status === 'active' ? nextWords(cron, zone, schedule.next_run_at) : '';
  const skipped = schedule.skipped_occurrences;
  const pick = schedule.assignee ?? definition?.assignee;
  // A person who left has no name to show; the note beside the title asks for another one.
  const assigned = pick?.kind === 'person' ? people.find((person) => person.id === pick.owner)?.name
    : pick?.kind === 'agent' ? agentLabel(agents, pick.agent) : '';
  const automatic = !!(pick || definition) && (pick?.kind ?? 'automatic') === 'automatic' && !schedule.needs_assignee;
  const project = definition && folderLabel(definition.repository);
  // What a picture cannot say, or what needs a person, stays in words beside the name.
  const failedTicket = last?.key === 'failed' && runs?.[0]?.thread_id;
  const notes = [creator, schedule.needs_assignee && !removed && { words: 'Needs a new assignee', tone: 'warn' }, schedule.pending_occurrence_at && 'Waiting to start',
    skipped && { words: `Skipped ${skipped.count} run${skipped.count === 1 ? '' : 's'}`, tone: 'warn' },
    schedule.open_thread_id && schedule.open_thread_id !== failedTicket && !removed && { words: 'Review open ticket', tone: 'warn', href: ticketLink(schedule.open_thread_id) },
    last?.key === 'failed' && lastWords && { words: lastWords, tone: 'bad', href: failedTicket ? ticketLink(failedTicket) : undefined },
    paused && last && ['needs_you', 'working'].includes(last.key) && lastWords].filter((fact): fact is Fact => !!fact);
  const timing = describeSchedule({ cron, zone });
  const more = `schedule-more-${schedule.id}`;
  return (
    <article className="schedule-row" data-paused={paused || undefined} ref={row}>
      {/* The line opens the row. Its pictures stand above the title's click area so they can show their tooltips. */}
      <div className="schedule-line" onClick={(event) => { if ((event.target as Element).closest('[role="img"]')) setOpen(!open); }}>
        <span className="schedule-mark" role="img" aria-label={mark.words} data-tone={mark.tone}><Icon name={mark.icon}/><Tooltip label={mark.words}/></span>
        <div className="schedule-name">
          <h3>
            <button type="button" className="schedule-open" data-whole={whole || undefined} aria-expanded={open} aria-controls={open ? more : undefined} onClick={() => setOpen(!open)}><span>{name}</span><Icon name="next"/></button>
          </h3>
          <span className="schedule-project">{project && <FolderName label={project}/>}</span>
          {notes.length > 0 && <Facts facts={notes}/>}
        </div>
        <div className="schedule-glance">
          <ScheduleWhen cron={cron} zone={zone} next={next} waiting={blocked} timing={timing}/>
          {assigned && pick && pick.kind !== 'automatic' ? <a className="assignee-link" href={userHref(pick.kind, pick.kind === 'person' ? pick.owner : pick.agent)} aria-label={assigned}>
            <Face name={assigned} agent={pick.kind === 'agent'} captioned/>
          </a> : automatic && <Face name="Any agent" agent/>}
        </div>
        {!removed && <button type="button" role="switch" className="schedule-switch" aria-checked={!paused}
          aria-label={`Run on schedule: ${shorten(name)}`} title={paused ? 'Resume' : 'Pause'} aria-disabled={busy}
          onClick={() => void change(paused ? 'resume' : 'pause')}/>}
        <span className="schedule-id" title={schedule.id} hidden />
        {!removed && <MenuButton label={`More for ${shorten(name)}`} className="page-more" menuClassName="page-more-menu" disabled={busy}>
          <button type="button" onClick={() => void runNow()}>Run now</button>
          <button type="button" onClick={() => void openEdit()}>Edit</button>
          <button type="button" onClick={() => void change(paused ? 'resume' : 'pause')}>{paused ? 'Resume' : 'Pause'}</button>
          <button type="button" className="danger-text" onClick={() => void remove()}>Remove</button>
        </MenuButton>}
      </div>
      {open && <div className="schedule-more" id={more}>
        <UpdatedLine time={schedule.updated_at} by={schedule.updated_by}/>
        {paused && schedule.pause_reason && <p>{schedule.pause_reason}</p>}
        {/* In one column the face has no tooltip to name it. */}
        {(assigned || automatic) && <p className="schedule-who">Assigned to <strong>{assigned || 'Any agent'}</strong></p>}
        {schedule.needs_assignee && !removed && <div className="schedule-unassigned"><span>New tickets have no assignee.</span><button type="button" className="secondary schedule-assign" aria-disabled={busy} onClick={() => void openEdit(true)}>Assign</button></div>}
        {/* The closed line says how many runs were skipped; these are their dates, right under it. */}
        {skipped && <p className="muted schedule-skipped" title={`${date(skipped.first_at)} to ${date(skipped.last_at)}`}>
          {skipped.count === 1 ? `Skipped ${shortDate(skipped.first_at)}` : `Skipped ${shortDate(skipped.first_at)} – ${shortDate(skipped.last_at)}`}
        </p>}
        {definition && !whole && <p className="schedule-task">{definition.task}</p>}
        {failure && <ListError message={failure} retry={retryDefinition}/>}
        {schedule.pending_occurrence_at && <p className="muted">Waiting to start: the run due <time dateTime={schedule.pending_occurrence_at} title={date(schedule.pending_occurrence_at)}>{shortDate(schedule.pending_occurrence_at)}</time></p>}
        {!plainCron(cron) && <details className="schedule-cron"><summary>Cron</summary><code>{cron}</code>{other && ` (${other})`}</details>}
        <h4>Recent runs</h4>
        {runsFailed && <ListError message={runsFailure} retry={retryRuns}/>}
        {!runs ? !runsFailed && <LoadingRows/>
          : !runs.length ? <p className="muted">No runs yet.</p>
            : <ul className="schedule-runs">
              {runs.map((run) => run.job_id === undefined ? <li key={run.thread_id}>
                <a className="schedule-run-link" href={ticketLink(run.thread_id)} title={date(run.occurrence_at)} aria-label={`Open ticket from ${shortDate(run.occurrence_at)}`}>{shortDate(run.occurrence_at)}</a>
                {run.state ? <StatusChip status={runStatus(run)} className="status"/> : <span className="muted">Ticket</span>}
              </li> : <li key={run.job_id}>
                {run.thread_id ? <a className="schedule-run-link" href={ticketLink(run.thread_id)} title={date(run.occurrence_at)} aria-label={`Open ticket from ${shortDate(run.occurrence_at)}`} data-job-id={run.job_id}>{shortDate(run.occurrence_at)}</a>
                  : <a className="schedule-run-link" href={`#job-${encodeURIComponent(run.job_id)}`} title={date(run.occurrence_at)} aria-label={`Open run from ${shortDate(run.occurrence_at)}`} data-job-id={run.job_id}
                    onClick={(event) => {
                      event.preventDefault();
                      onInspect(run.job_id);
                    }}>{shortDate(run.occurrence_at)}</a>}
                <StatusChip status={runStatus(run)} className="status"/>
                {run.waiting && <p className="muted">{run.waiting}</p>}
              </li>)}
            </ul>}
      </div>}
      {edit && <EditScheduleSheet assign={edit.assign} agents={agents} people={people} definition={edit.definition} updated={schedule} newer={edit.newer} repositories={repositories} onClose={() => showEdit(null)} onSave={saveEdit}
        returnFocus={() => row.current?.querySelector<HTMLElement>(edit.assign ? '.schedule-assign' : '.page-more > button') ?? listHeading()}/>}
    </article>
  );
}

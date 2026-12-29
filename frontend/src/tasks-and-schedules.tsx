import { useEffect, useRef, useState, type ComponentProps, type ReactNode } from 'react';
import { useAnnounce } from './announcer';
import { IconButton } from './icons';
import { confirmLayer, Sheet } from './layer';
import { type History, JobDetail, Recovery, useRecoveryCount } from './operations';
import { ListError, LoadingRows, Page } from './page';
import { RecentRequests } from './recent-requests';
import { scheduleFromHash } from './route';
import type { Job, Session } from './request-review';
import { type RequestTemplate, SavedRequests } from './request-templates';
import { type Schedule, ScheduleCard } from './schedule-card';
import { NewScheduleSheet, type ScheduleStart } from './schedule-sheet';
import type { Person } from './thread-owner';

// Loaded is a list this page reads: undefined rows were never read, more says that not all of them were read,
// and error is why the last read failed.
export type Loaded<T> = { rows?: T[]; more?: boolean; error?: string };

const schedulesFailure = 'Factory could not load your schedules.';
const jobsFailure = 'Factory could not load recent tickets.';

// RecentPanel lists what ran lately, so a request that needs recovery can be opened. Folded, it keeps runs that have no
// ticket within reach while nothing needs recovery.
export function RecentPanel({ jobs, folded, onOpen, retry }: { jobs: Loaded<Job>; folded?: boolean; onOpen: ComponentProps<typeof RecentRequests>['onOpen']; retry: () => void }) {
  useAnnounce(jobs.error && jobsFailure, 'assertive');
  if (folded && !jobs.error && !jobs.rows?.length) return null;
  if (folded && jobs.rows?.length) return <section className="panel jobs-panel" aria-labelledby="jobs-title">
    {jobs.error && <ListError message={jobsFailure} retry={retry}/>}
    <details className="worker-sessions-disclosure">
      <summary><h2 id="jobs-title">Recent tickets{!jobs.more && ` (${jobs.rows.length})`}</h2></summary>
      <RecentRequests jobs={jobs.rows} onOpen={onOpen}/>
    </details>
  </section>;
  return <section className="panel jobs-panel" aria-labelledby="jobs-title">
    <h2 id="jobs-title">Recent tickets</h2>
    {jobs.error && <ListError message={jobsFailure} retry={retry}/>}
    {jobs.rows ? <RecentRequests jobs={jobs.rows} onOpen={onOpen}/> : !jobs.error && <LoadingRows/>}
  </section>;
}

// TasksAndSchedules is the admin's page of work that repeats and work kept for reuse. What needs recovery comes first,
// and only while something does.
export function TasksAndSchedules({ opened, session, people, schedules, scheduleRevision, jobs, runSheet, start, onStarted, messages, onInspect, onRefresh, refreshSchedules, refreshJobs, onError, onUse }: {
  // opened is the schedule its own address names. Its sheet opens, and closing it leads back to the list.
  opened: string;
  session: Session;
  people: Person[];
  schedules: Loaded<Schedule>;
  scheduleRevision: number;
  jobs: Loaded<Job>;
  runSheet: ReactNode;
  // start opens New schedule filled in from a finished request.
  start: ScheduleStart | null;
  onStarted: () => void;
  messages: ReactNode;
  onInspect: (id: string) => void;
  onRefresh: () => void;
  refreshSchedules: () => Promise<Schedule[] | null>;
  refreshJobs: () => Promise<void>;
  onError: (message: string, tone?: 'error' | 'success') => void;
  onUse: (template: RequestTemplate) => void;
}) {
  const csrf = session.csrf || '';
  const [filled, setFilled] = useState(start);
  const [composing, setComposing] = useState(!!start);
  // A new start replaces what the sheet held.
  const [sheetKey, setSheetKey] = useState(0);
  const [refresh, setRefresh] = useState(0);
  const recovery = useRecoveryCount(refresh);
  const [showRemoved, setShowRemoved] = useState(false);
  const [editing, setEditing] = useState('');
  const edited = useRef('');
  useEffect(() => {
    if (edited.current && !editing && scheduleFromHash(window.location.hash)) window.location.replace('#operations');
    edited.current = editing;
  }, [editing]);
  // The start is used once, so coming back to this page later does not open the sheet again.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => onStarted(), []);
  useAnnounce(!schedules.rows && !schedules.error && 'Loading schedules.', 'polite', 1000);
  useAnnounce(schedules.error && schedulesFailure, 'assertive');
  // A schedule removed while its Edit sheet is open keeps its row until the sheet closes, so the typed text is not lost.
  const kept = schedules.rows?.filter((schedule) => schedule.status !== 'removed' || schedule.id === editing);
  const removed = schedules.rows?.filter((schedule) => schedule.status === 'removed' && schedule.id !== editing) ?? [];

  // Text not sent yet is replaced only on a yes. The same request opened again keeps what was already chosen for it.
  async function repeat({ project, task }: RequestTemplate) {
    const unsent = document.querySelector<HTMLTextAreaElement>('#schedule-task')?.value ?? '';
    if (unsent === task && filled?.task === task && filled.repository === project) {
      setComposing(true);
      return;
    }
    if (unsent.trim() && unsent !== task && !(await confirmLayer({ title: 'Replace your unsent schedule?', body: 'New schedule still holds text you typed earlier.', action: 'Replace', danger: true }))) return;
    setFilled({ repository: project, task });
    setSheetKey((value) => value + 1);
    setComposing(true);
  }
  const empty = !schedules.error && kept?.length === 0;
  const create = <button type="button" className="page-create" aria-haspopup="dialog" onClick={() => setComposing(true)}>New schedule</button>;
  const card = (schedule: Schedule) => <ScheduleCard key={schedule.id} schedule={schedule} agents={session.agents} repositories={session.repositories} people={people} me={session.principal_id}
    revision={scheduleRevision} csrf={csrf} onInspect={onInspect} onRefresh={refreshSchedules} onError={onError} opened={opened === schedule.id} onEditing={(open) => setEditing(open ? schedule.id : '')}/>;

  return <Page id="operations" title="Schedules" className="schedules-page" messages={messages} tools={<>
    <IconButton icon="refresh" label="Refresh" onClick={() => {
      onRefresh();
      setRefresh((value) => value + 1);
    }}/>
    {!empty && create}
  </>}>
    <Recovery recovery={recovery} refresh={refresh} csrf={csrf}><RecentPanel jobs={jobs} onOpen={onInspect} retry={refreshJobs}/></Recovery>
    <section className="panel schedules-panel" aria-labelledby={recovery.count ? 'schedules-title' : 'operations-title'}>
      {/* The page's own title names the list, unless requests to recover stand between them. */}
      <div className="schedules-head">{!!recovery.count && <h2 id="schedules-title" tabIndex={-1}>All schedules</h2>}</div>
      {schedules.error ? <ListError message={schedulesFailure} retry={() => void refreshSchedules()}/>
        : !kept ? <LoadingRows/>
          : empty && <div className="schedules-empty muted">Nothing repeats yet.{create}</div>}
      {kept?.map(card)}
      {removed.length > 0 && <details className="removed-schedules" open={showRemoved} onToggle={(event) => setShowRemoved(event.currentTarget.open)}>
        <summary>Removed ({removed.length})</summary>
        {showRemoved && removed.map(card)}
      </details>}
    </section>
    <SavedRequests csrf={csrf} agents={session.agents} onUse={onUse} onRepeat={(template) => void repeat(template)}/>
    <NewScheduleSheet key={sheetKey} open={composing} start={filled} people={people} agents={session.agents} repositories={session.repositories} csrf={csrf} onClose={() => setComposing(false)}
      onCreated={() => {
        setFilled(null);
        return refreshSchedules();
      }}/>
    {runSheet}
  </Page>;
}

export function RunSheet({ csrf, detail, jobs, onCloseDetail, refreshJobs, onResolved }: {
  csrf: string;
  detail: { job: Job; history: History } | null;
  jobs: Loaded<Job>;
  onCloseDetail: () => void;
  onResolved?: (result: string) => void;
  refreshJobs: () => Promise<void>;
}) {
  const [saving, setSaving] = useState(false);
  return detail && <Sheet open onClose={() => { if (!saving) onCloseDetail(); }} className="request-composer run-sheet" labelledBy="detail-title"
    initialFocus={() => document.getElementById('detail-title')}>
    <IconButton icon="close" label="Close" className="run-close" disabled={saving} onClick={onCloseDetail}/>
    <JobDetail key={detail.job.id} job={{ ...jobs.rows?.find((row) => row.id === detail.job.id && row.status === detail.job.status), ...detail.job }}
      history={detail.history} onSaving={setSaving} csrf={csrf} onResolved={onResolved} onRefresh={() => void refreshJobs()}/>
  </Sheet>;
}

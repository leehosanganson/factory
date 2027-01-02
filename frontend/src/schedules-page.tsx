import { SetupReminder } from './setup-checklist';
import type { RequestTemplate } from './request-templates';
import { scheduleFromHash } from './route';
import { RunSheet, TasksAndSchedules } from './tasks-and-schedules';
import type { SignedIn } from './use-session';
import type { Notices } from './use-notices';
import type { Runs } from './use-runs';
import type { Schedules } from './use-schedules';
import type { Person } from './thread-owner';

type Props = {
  auth: SignedIn; hash: string; people: Person[]; notice: string; setNotice: Notices['setNotice']; runs: Runs; scheduleData: Schedules;
  onUse: (template: RequestTemplate) => void;
};

// SchedulesPage shows the schedules, the saved requests and the runs they made.
export function SchedulesPage({ auth: { session }, hash, people, notice, setNotice, runs, scheduleData, onUse }: Props) {
  const { jobs, detail, refreshJobs, inspect, closeDetail } = runs;
  const { schedules, scheduleRevision, refreshSchedules, scheduleStart, setScheduleStart } = scheduleData;
  const readiness = session.execution_ready === false ? <SetupReminder /> : null;
  const runSheet = <RunSheet csrf={session.csrf || ''} detail={detail} jobs={jobs} onCloseDetail={closeDetail} refreshJobs={refreshJobs}/>;
  return (
    <TasksAndSchedules opened={scheduleFromHash(hash)} session={session} people={people} schedules={schedules} scheduleRevision={scheduleRevision} jobs={jobs} runSheet={runSheet}
      start={scheduleStart} onStarted={() => setScheduleStart(null)}
      messages={<>
        {readiness}
        {notice && <div className="notice error" data-message="error">{notice}</div>}
      </>}
      onInspect={inspect}
      onRefresh={() => {
        void refreshJobs();
        void refreshSchedules();
      }}
      refreshSchedules={refreshSchedules} refreshJobs={refreshJobs} onError={setNotice}
      onUse={onUse}/>
  );
}

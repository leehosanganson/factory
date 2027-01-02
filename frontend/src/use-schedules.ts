import { useCallback, useRef, useState } from 'react';
import { api } from './api';
import type { Schedule } from './schedule-card';
import type { ScheduleStart } from './schedule-sheet';
import type { Loaded } from './tasks-and-schedules';
import type { SignedIn } from './use-session';

export type Schedules = ReturnType<typeof useSchedules>;

// useSchedules holds the schedules, and the work that a new one starts from.
export function useSchedules({ session, mounted }: SignedIn) {
  const [schedules, setSchedules] = useState<Loaded<Schedule>>({});
  const [scheduleRevision, setScheduleRevision] = useState(0);
  // A finished request's project and task, carried to New schedule by Repeat on a schedule.
  const [scheduleStart, setScheduleStart] = useState<ScheduleStart | null>(null);
  const scheduleRefreshGeneration = useRef(0);

  // refreshSchedules gives the rows it read even when a later refresh is the one that shows, and null when it could not
  // read them, so a caller can tell that from a schedule that is gone.
  const refreshSchedules = useCallback(async (): Promise<Schedule[] | null> => {
    const generation = ++scheduleRefreshGeneration.current;
    const current = () => generation === scheduleRefreshGeneration.current;
    try {
      const page = await api<{ schedules?: Schedule[] }>('/v1/schedules', {}, session.csrf);
      const rows = page.schedules || [];
      if (!current() || !mounted.current) return rows;
      setSchedules({ rows });
      setScheduleRevision(generation);
      return rows;
    } catch (error) { if (current() && mounted.current) { const reason = (error as Error).message; setSchedules(({ rows }) => ({ rows, error: reason })); } return null; }
  }, [session.csrf, mounted]);

  // repeatOnSchedule opens Schedules with New schedule filled in from a finished request.
  function repeatOnSchedule(repository: string, task: string) {
    setScheduleStart({ repository, task });
    window.location.hash = '#operations';
  }
  function reset() {
    scheduleRefreshGeneration.current++;
    setSchedules({});
  }
  return { schedules, scheduleRevision, refreshSchedules, scheduleStart, setScheduleStart, repeatOnSchedule, reset };
}

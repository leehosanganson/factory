import { useCallback, useEffect, useRef, useState } from 'react';
import type { Job } from './request-review';
import { api } from './api';
import type { History } from './operations';
import type { Loaded } from './tasks-and-schedules';
import type { SignedIn } from './use-session';
import type { Address } from './use-address';
import type { Notices } from './use-notices';

export type Runs = ReturnType<typeof useRuns>;

// useRuns holds the newest runs of an admin's agents, and the one that is open with its live events.
export function useRuns({ session, mounted }: SignedIn, { route, hash }: Address, setNotice: Notices['setNotice']) {
  const [jobs, setJobs] = useState<Loaded<Job>>({});
  const selectionGeneration = useRef(0);
  const activeSelection = useRef('');
  const [detail, setDetail] = useState<{ job: Job; history: History } | null>(null);
  const stream = useRef<EventSource | null>(null);
  const refreshTimer = useRef<number | undefined>(undefined);
  const jobRefreshGeneration = useRef(0);
  const refreshJobs = useCallback(async () => {
    const generation = ++jobRefreshGeneration.current;
    try {
      const page = await api<{ jobs?: Job[]; has_more?: boolean }>('/v1/jobs?newest=true&limit=50', {}, session.csrf);
      if (generation !== jobRefreshGeneration.current || !mounted.current) return;
      setJobs({ rows: page.jobs || [], more: page.has_more });
      if (activeSelection.current) await inspect(activeSelection.current);
    } catch (error) { if (generation === jobRefreshGeneration.current && mounted.current) { const reason = (error as Error).message; setJobs((last) => ({ ...last, error: reason })); } }
    // inspect is a new function each render; depending on it would rebuild this callback and restart polling every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.csrf, setNotice, mounted]);

  async function inspect(id: string) {
    const changed = activeSelection.current !== id;
    const generation = ++selectionGeneration.current;
    activeSelection.current = id;
    try {
      if (changed && stream.current) { stream.current.close(); stream.current = null; }
      const [job, history] = await Promise.all([api<Job>(`/v1/jobs/${encodeURIComponent(id)}`, {}, session.csrf), api<History>(`/v1/jobs/${encodeURIComponent(id)}/history`, {}, session.csrf)]);
      if (generation !== selectionGeneration.current || activeSelection.current !== id) return;
      setDetail({ job, history });
      if (!stream.current && !['succeeded', 'failed', 'canceled'].includes(job.status)) {
        const source = new EventSource(`/ui/api/v1/jobs/${encodeURIComponent(id)}/events`);
        for (const event of ['queued', 'running', 'canceled', 'failed', 'succeeded', 'workflow_progress', 'terminal_snapshot']) source.addEventListener(event, () => { window.clearTimeout(refreshTimer.current); refreshTimer.current = window.setTimeout(() => void refreshJobs(), 200); });
        stream.current = source;
      }
      if (['succeeded', 'failed', 'canceled'].includes(job.status) && stream.current) { stream.current.close(); stream.current = null; }
    } catch (error) { if (generation === selectionGeneration.current && activeSelection.current === id) setNotice((error as Error).message); }
  }

  function closeDetail() {
    activeSelection.current = '';
    selectionGeneration.current++;
    stream.current?.close();
    stream.current = null;
    setDetail(null);
  }
  useEffect(() => {
    if (route !== 'operations' && hash !== '#settings/activity') closeDetail();
  }, [route, hash]);
  useEffect(() => () => {
    stream.current?.close();
    window.clearTimeout(refreshTimer.current);
  }, []);
  function reset() {
    closeDetail();
    jobRefreshGeneration.current++;
    setJobs({});
  }
  return { jobs, detail, refreshJobs, inspect, closeDetail, reset };
}

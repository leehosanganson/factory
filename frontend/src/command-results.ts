import { useEffect, useState } from 'react';
import { api } from './api';
import { useFolderLabel } from './folder-names';
import type { Goal } from './goals';
import { useRequests } from './resource-loads';
import { threadLabel } from './thread-card';

const mostRequests = 6;

// Read once per search session, not once per letter. Leaving the menu cancels both listings.
export function useCommandResults(role: string, term: string) {
  const [started, setStarted] = useState(false);
  useEffect(() => { if (term) setStarted(true); }, [term]);
  const requests = useRequests(started ? role : undefined);
  const [goals, setGoals] = useState<Goal[] | null>();
  const label = useFolderLabel();
  useEffect(() => {
    if (!started) return;
    const controller = new AbortController();
    const { signal } = controller;
    api<{ goals: Goal[] }>('/v1/goals', { signal })
      .then(data => { if (!signal.aborted) setGoals(data.goals ?? []); })
      .catch(() => { if (!signal.aborted) setGoals(null); });
    return () => controller.abort();
  }, [started]);
  if (!term) return { results: [], pending: false, incomplete: false };
  const words = term.toLocaleLowerCase().split(/\s+/);
  const matches = (name: string) => words.every(word => name.toLocaleLowerCase().includes(word));
  const found = requests.threads.filter(thread => matches(threadLabel(thread)));
  // One letter can match hundreds of requests. Keep goals and notes in sight; Assets shows the rest.
  const results = [
    ...found.slice(0, mostRequests).map(thread => ({
      name: threadLabel(thread), href: '#request/' + encodeURIComponent(thread.id),
      project: label(thread.project ?? '').text, kind: 'Request', icon: 'checkCircle' as const,
    })),
    ...(found.length > mostRequests ? [{
      name: `Show all ${found.length} requests`, href: '#everything?' + new URLSearchParams({ q: term, kind: 'request' }),
      project: '', kind: 'Assets', icon: 'everything' as const, more: true,
    }] : []),
    ...(goals ?? []).filter(goal => matches(goal.name)).map(goal => ({
      name: goal.name, href: '#goal/' + encodeURIComponent(goal.id),
      project: label(goal.project).text, kind: 'Goal', icon: 'goal' as const,
    })),
  ];
  const incomplete = goals === null || requests.state === 'failed' || requests.state === 'partial';
  return { results, incomplete, pending: goals === undefined || requests.state === 'loading' };
}

import { useContext, useEffect, useState } from 'react';
import { useKeyboardInset } from './phone-fold';
import { api } from './api';
import { statusIcons } from './everything';
import { FolderNames, FolderProjectsContext, repositoryLabel } from './folder-names';
import type { Goal } from './goals';
import { folderAddress, type ProjectLink } from './project-directory';
import { useRequests } from './resource-loads';
import { requestStatus } from './status';
import { threadLabel } from './thread-card';

const mostRequests = 6;

// A folder reads the same beside a request, a goal and a page: by its title, as in the left bar.
export function useResultProject(projects: ProjectLink[]) {
  const nameOf = useContext(FolderNames);
  const folders = useContext(FolderProjectsContext);
  return (alias: string, title?: string) => nameOf(alias, title
    || projects.find(({ href }) => href === folderAddress + encodeURIComponent(alias))?.name
    || repositoryLabel(alias, folders)).text;
}

// Read once per search session, not once per letter. Leaving the menu cancels both listings.
export function useCommandResults(role: string, term: string, projectOf: (alias: string) => string) {
  useKeyboardInset(true);
  const [started, setStarted] = useState(false);
  useEffect(() => { if (term) setStarted(true); }, [term]);
  const requests = useRequests(started ? role : undefined);
  const [goals, setGoals] = useState<Goal[] | null>();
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
  // One letter can match hundreds of requests. Keep notes in sight; the last row opens the rest in Assets.
  const results = [
    ...(goals ?? []).filter(goal => matches(goal.name)).map(goal => ({
      name: goal.name, href: '#goal/' + encodeURIComponent(goal.id),
      preview: goal.description, face: goal.owner_name, agent: false, project: projectOf(goal.project), kind: 'Goal', icon: 'goal' as const,
    })),
    ...found.slice(0, mostRequests).map(thread => {
      const { key, word, tone } = requestStatus(thread);
      return {
        name: threadLabel(thread), href: '#request/' + encodeURIComponent(thread.id),
        project: projectOf(thread.project ?? ''), kind: 'Ticket: ' + word, preview: thread.question || (thread.title && thread.task !== thread.title ? thread.task : ''),
        face: thread.assigned_agent || thread.agent || thread.owner_name, agent: !!(thread.assigned_agent || thread.agent), icon: statusIcons[key], tone,
      };
    }),
    ...(found.length > mostRequests ? [{
      name: `Show all ${found.length} tickets`, href: '#everything?' + new URLSearchParams({ q: term, kind: 'request' }),
      project: '', kind: 'Assets', icon: 'arrow' as const, more: true,
    }] : []),
  ];
  const incomplete = goals === null || requests.state === 'failed' || requests.state === 'partial';
  return { results, incomplete, pending: goals === undefined || requests.state === 'loading' };
}

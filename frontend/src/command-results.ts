import { useContext, useEffect, useState } from 'react';
import { useKeyboardInset } from './phone-fold';
import { api, type ApiError } from './api';
import { statusIcons } from './everything';
import { assetHref, assetID, readAsset, type Asset } from './asset-address';
import { findPages, type PageRead } from './notebook-api';
import { typeOf } from './page-types';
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

const assetLooks = {
  ticket: { word: 'Ticket', icon: 'checkCircle' }, page: { word: 'Note', icon: 'page' }, picture: { word: 'File', icon: 'picture' },
  schedule: { word: 'Schedule', icon: 'clock' }, code: { word: 'Code', icon: 'code' },
} as const;

// useAssetResult finds the one asset a search such as "a-142" names. Only a page's notebook knows its title and type, so that
// is asked too, and the file name stands in when no Worker answers.
export function useAssetResult(term: string, projectOf: (alias: string) => string) {
  const wanted = assetID(term);
  const [answer, setAnswer] = useState<{ id: string; asset?: Asset; page?: PageRead['page']; failed?: boolean }>();
  useEffect(() => {
    if (!wanted) return;
    const controller = new AbortController();
    const { signal } = controller;
    const timer = window.setTimeout(async () => {
      try {
        const asset = await readAsset(wanted, signal);
        const page = asset.kind === 'page' ? await findPages<PageRead>(`/${encodeURIComponent(asset.project!)}/pages/${encodeURIComponent(asset.file!)}`, signal).then(read => read.page, () => undefined) : undefined;
        if (!signal.aborted) setAnswer({ id: wanted, asset, page });
      } catch (error) {
        if (!signal.aborted) setAnswer({ id: wanted, failed: (error as ApiError).status !== 404 });
      }
    }, 200);
    return () => { window.clearTimeout(timer); controller.abort(); };
  }, [wanted]);
  if (!wanted || answer?.id !== wanted) return { pending: !!wanted, failed: false };
  const { asset, page } = answer;
  if (!asset) return { pending: false, failed: !!answer.failed };
  const type = page && typeOf(page.type);
  const look = assetLooks[asset.kind];
  return { pending: false, failed: false, found: {
    name: page?.title || asset.title || asset.file || asset.project || wanted, href: assetHref(asset), project: projectOf(asset.project ?? ''), preview: wanted,
    kind: type?.name ?? look.word, icon: type?.icon ?? look.icon,
  } };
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

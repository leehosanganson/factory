export type Route = 'project' | 'everything' | 'inbox' | 'workbench' | 'operations' | 'harness' | 'digest' | 'calendar' | 'goals' | 'goal' | 'notebook' | 'account' | 'agents';

export function decodeRequestID(value: string) {
  try { return decodeURIComponent(value); } catch { return value; }
}

export const notebookAssets = '#everything?kind=notebook';
export const createNotebook = notebookAssets + '&new=notebook';

export function replaceNotebookLinks() {
  const hash = window.location.hash;
  if (hash === '#notebooks/new') window.history.replaceState(null, '', createNotebook);
  else if (hash === '#notebooks' || hash === '#notebook/') window.history.replaceState(null, '', notebookAssets);
}

export function routeFromHash(hash: string): Route {
  if (hash === '#everything' || hash.startsWith('#everything?')) return 'everything';
  if (hash.startsWith('#project/')) return 'project';
  if (hash === '#inbox-title') return 'inbox';
  if (hash === '#digest') return 'digest';
  if (hash === '#calendar') return 'calendar';
  if (hash === '#goals') return 'goals';
  if (hash.startsWith('#goal/')) return 'goal';
  if (hash === '#settings' || hash.startsWith('#settings/') || hash === '#notifications' || hash === '#alerts' || hash === '#harness' || hash === '#setup' || hash === '#ai-model' || hash === '#add-project' || hash === '#github' || hash === '#teammates') return 'harness';
  if (hash.startsWith('#notebook/')) return 'notebook';
  if (hash === '#operations') return 'operations';
  if (hash === '#account') return 'account';
  if (hash === '#agents') return 'agents';
  return 'workbench';
}

// pageOf names the page an address shows. A request's sheet opens over the board, so the two are one page.
export function pageOf(hash: string) {
  // The search, project and kind in an Everything address are one page, so changing them does not count as leaving it.
  if (routeFromHash(hash) === 'everything') return '#everything';
  return routeFromHash(hash) === 'workbench' && !/^#request\/[^/]+\/page$/.test(hash) ? 'workbench' : hash;
}

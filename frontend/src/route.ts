export type Route = 'inbox' | 'workbench' | 'operations' | 'harness' | 'digest' | 'goals' | 'goal' | 'notebooks' | 'notebook' | 'account' | 'agents';

export function decodeRequestID(value: string) {
  try { return decodeURIComponent(value); } catch { return value; }
}

export function routeFromHash(hash: string): Route {
  if (hash === '#inbox-title') return 'inbox';
  if (hash === '#digest') return 'digest';
  if (hash === '#goals') return 'goals';
  if (hash.startsWith('#goal/')) return 'goal';
  if (hash === '#settings' || hash.startsWith('#settings/') || hash === '#notifications' || hash === '#alerts' || hash === '#harness' || hash === '#setup' || hash === '#ai-model' || hash === '#add-project' || hash === '#github' || hash === '#teammates') return 'harness';
  if (hash === '#notebooks' || hash === '#notebooks/new') return 'notebooks';
  if (hash.startsWith('#notebook/')) return 'notebook';
  if (hash === '#operations') return 'operations';
  if (hash === '#account') return 'account';
  if (hash === '#agents') return 'agents';
  return 'workbench';
}

// pageOf names the page an address shows. A request's sheet opens over the board, so the two are one page.
export function pageOf(hash: string) {
  return routeFromHash(hash) === 'workbench' && !/^#request\/[^/]+\/page$/.test(hash) ? 'workbench' : hash;
}

// scrollTargets names the element each setup link scrolls to, in order of preference. GitHub settings without GitHub
// support have no connection card, so their heading is the fallback.
export const scrollTargets: Record<string, string[]> = { '#setup': ['setup-checklist'], '#ai-model': ['harness-title'], '#add-project': ['add-project'], '#github': ['github-connection', 'github-title'], '#teammates': ['teammates-title'] };

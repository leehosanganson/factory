export type Route = 'project' | 'everything' | 'inbox' | 'workbench' | 'operations' | 'harness' | 'digest' | 'calendar' | 'goals' | 'goal' | 'notebook' | 'account' | 'teammates' | 'agents';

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
  if (/^#(?:everything|assets)(?:\?|$)/.test(hash)) return 'everything';
  if (hash.startsWith('#project/')) return 'project';
  if (hash === '#inbox-title') return 'inbox';
  if (hash === '#digest') return 'digest';
  if (hash === '#calendar') return 'calendar';
  if (hash === '#goals') return 'goals';
  if (hash.startsWith('#goal/')) return 'goal';
  if (hash === '#teammates' || hash === '#settings/teammates' || hash === '#agents') return 'teammates';
  if (hash === '#settings' || hash.startsWith('#settings/') || hash === '#notifications' || hash === '#alerts' || hash === '#harness' || hash === '#setup' || hash === '#ai-model' || hash === '#add-project' || hash === '#github') return 'harness';
  if (hash.startsWith('#notebook/')) return 'notebook';
  if (hash === '#operations') return 'operations';
  if (hash === '#account') return 'account';
  if (hash.startsWith('#agents/')) return 'agents';
  return 'workbench';
}

// unnamedAgent stands in an address for the one agent of a server where no agent has a name yet, such as before any Worker
// has reported.
export const unnamedAgent = '-';
export const agentHref = (name: string) => '#agents/' + encodeURIComponent(name || unnamedAgent);
export const agentFromHash = (hash: string) => hash.startsWith('#agents/') ? decodeRequestID(hash.slice('#agents/'.length)) : '';

// chooseModel is the address that opens the agent to set up: its own page when there is one, or the list to pick from.
export const chooseModel = '#ai-model';

// agentAddress is where an address of the former AI model settings leads now, or undefined for any other address.
export function agentAddress(hash: string, agents: { name: string }[]) {
  if (hash === `#agents/${unnamedAgent}` ? !agents.length : !['#settings/ai-model', chooseModel, '#harness'].includes(hash)) return undefined;
  return agents.length > 1 ? '#teammates' : agentHref(agents[0]?.name ?? '');
}

// pageOf names the page an address shows. A request's sheet opens over the board, so the two are one page.
export function pageOf(hash: string) {
  // The search, project and kind in an Everything address are one page, so changing them does not count as leaving it.
  if (routeFromHash(hash) === 'everything') return '#everything';
  return routeFromHash(hash) === 'workbench' && !/^#request\/[^/]+\/page$/.test(hash) ? 'workbench' : hash;
}

export type Route = 'project' | 'everything' | 'inbox' | 'workbench' | 'operations' | 'harness' | 'digest' | 'calendar' | 'goals' | 'goal' | 'notebook' | 'account' | 'asset' | 'users' | 'agents';

export function decodeRequestID(value: string) {
  try { return decodeURIComponent(value); } catch { return value; }
}

export const folderAddress = '#project/folder/';
export const notebookAssets = '#everything?kind=notebook';
export const createNotebook = notebookAssets + '&new=notebook';

// A schedule's own address opens its sheet over the list of schedules.
const scheduleAddress = '#operations/';
export const scheduleHref = (id: string) => scheduleAddress + encodeURIComponent(id);
export const scheduleFromHash = (hash: string) => hash.startsWith(scheduleAddress) ? decodeRequestID(hash.slice(scheduleAddress.length)) : '';

// replaceOldLinks turns an address from before a rename into the current one, so saved links keep working.
export function replaceOldLinks() {
  const hash = window.location.hash;
  if (/^#(?:settings\/)?teammates(?:[/?]|$)/.test(hash)) window.history.replaceState(null, '', '#users');
  else if (hash === '#notebooks/new') window.history.replaceState(null, '', createNotebook);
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
  if (hash === '#users' || /^#users\/.+/.test(hash) || hash === '#settings/users' || hash === '#agents') return 'users';
  if (hash === '#settings' || hash.startsWith('#settings/') || hash === '#notifications' || hash === '#alerts' || hash === '#harness' || hash === '#setup' || hash === '#ai-model' || hash === '#add-project' || hash === '#github') return 'harness';
  if (hash.startsWith('#notebook/')) return 'notebook';
  if (hash === '#operations' || hash.startsWith(scheduleAddress)) return 'operations';
  if (hash.startsWith('#asset/')) return 'asset';
  if (hash === '#account') return 'account';
  if (hash.startsWith('#agents/')) return 'agents';
  return 'workbench';
}

// unnamedAgent stands in an address for the one agent of a server where no agent has a name yet, such as before any Worker
// has reported.
export const unnamedAgent = '-';
export const agentHref = (name: string) => '#agents/' + encodeURIComponent(name || unnamedAgent);
export const userHref = (kind: 'person' | 'agent', id: string) => kind === 'agent' ? agentHref(id) : '#users/' + encodeURIComponent(id);
export const agentFromHash = (hash: string) => hash.startsWith('#agents/') ? decodeRequestID(hash.slice('#agents/'.length)) : '';

// A setup can itself be named 'new', so creation has a separate address.
export const newAgent = '#agents/+';
export const setupAgent = '#ai-model';

// agentAddress is where an address of the former AI model settings leads now, or undefined for any other address.
export function agentAddress(hash: string, agents: { name: string }[]) {
  if (hash === `#agents/${unnamedAgent}` ? !agents.length : !['#settings/ai-model', setupAgent, '#harness'].includes(hash)) return undefined;
  return agents.length > 1 ? '#users' : agentHref(agents[0]?.name ?? '');
}

// pageOf names the page an address shows. A request's sheet opens over the board, so the two are one page.
export function pageOf(hash: string) {
  // The search, project and kind in an Everything address are one page, so changing them does not count as leaving it.
  if (routeFromHash(hash) === 'everything') return '#everything';
  if (routeFromHash(hash) === 'operations') return '#operations';
  return routeFromHash(hash) === 'workbench' && !/^#request\/[^/]+\/page$/.test(hash) ? 'workbench' : hash;
}

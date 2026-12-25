import { readFile } from 'node:fs/promises';
import { expect, test, type Page, type Route } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A small stand-in for the server's projects: the same addresses, rules and refusals, so a test can say who is asking.
type MockProject = { id: string; name: string; picture: string; main: string | null; folders: string[]; can_manage: boolean; revision: number };
export const project = (id: string, name: string, folders: string[] = [], more: Partial<MockProject> = {}): MockProject =>
  ({ id, name, picture: '', main: folders[0] ?? null, folders, can_manage: true, revision: 1, ...more });

const texts: Record<string, string> = {
  bakery: '- [x] Sign the lease\n- [ ] Oven delivered and tested\n- [ ] Menu printed\n\nDoors open at 7:30. Mia is on the till, Ruth is on the ovens, and the first fifty people get a free bun.',
  suppliers: '| Mill | 25 kg | Days |\n| --- | ---: | ---: |\n| Hill Farm | £19 | 2 |\n| Stone & Co | £23 | 1 |\n| Bakers Direct | £17 | 4 |\n| Old Weir | £21 | 2 |',
  recipes: '500 g flour, 250 ml milk, 80 g butter, 7 g yeast.\n\nProve for an hour, roll thin, and be generous with the filling.',
};
export const titles: Record<string, string> = { bakery: 'Opening plan', suppliers: 'Suppliers', recipes: 'Recipes', market: 'Market stall', names: 'Names' };
export const site = 'acme/site';
const at = (day: number) => new Date(2026, 1, day).toISOString();
const threads = [
  { id: 'flour', title: 'Compare flour prices', state: 'working', project: 'suppliers', assigned_agent: 'Claude' },
  { id: 'oven', title: 'Order the oven', state: 'needs_you', project: 'bakery', owner: 'mia', owner_name: 'Mia' },
  { id: 'menu', title: 'Menu on the website', state: 'review', project: site, assigned_agent: 'Claude' },
  { id: 'prices', title: 'Update prices', state: 'done', project: site, assigned_agent: 'Claude' },
  { id: 'elsewhere', title: 'Paint the stall', state: 'todo', project: 'market', owner: 'mia', owner_name: 'Mia' },
].map((row, index) => ({ ...row, status: 'todo', created_at: at(9 - index), updated_at: at(9 - index) }));
const preview = '@@ -1,4 +1,5 @@\n <h1>Menu</h1>\n-<li>Buns</li>\n+<li>Cinnamon buns</li>\n+<li>Rye loaf</li>\n </ul>';

export type Setup = { projects?: MockProject[]; editable?: boolean; role?: 'operator' | 'submitter'; names?: string[]; limited?: string[]; address?: string; old?: boolean };

// openProjects signs in on a dashboard with these projects. state can be changed later, as another person would;
// refuse, when set, answers the next change with that refusal; hold, when set, makes the next change wait for it; sent
// keeps every change that was asked for; place false leaves the next notebooks out of their project. old is a server from before there were projects.
export async function openProjects(page: Page, setup: Setup = {}) {
  const state = {
    projects: setup.projects ?? [], editable: setup.editable ?? true, names: setup.names ?? [...Object.keys(titles), site],
    place: true, refuse: undefined as { status: number; code: string; message?: string } | undefined, unread: false,
    hold: undefined as Promise<void> | undefined,
    sent: [] as { method: string; path: string; body: Record<string, unknown> }[],
  };
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  const session = async (route: Route) => {
    const response = await route.fetch();
    const folders = state.names.filter(name => name !== site);
    await route.fulfill({ response, json: { ...await response.json(), repositories: state.names, folder_projects: folders, limited_projects: setup.limited ?? [] } });
  };
  await page.route('**/ui/login', session);
  await page.route('**/ui/session', session);
  await page.route('**/ui/api/v1/goals**', route => route.fulfill({ json: { goals: [
    { id: '1', project: 'bakery', name: 'Open the shop', due_date: '2030-03-10', progress: { done: 2, total: 5 } },
    { id: '2', project: 'market', name: 'Sell at the fair', progress: { done: 0, total: 1 } },
  ] } }));
  await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads, has_more: false } }));
  await page.route('**/ui/api/v1/threads/prices', route => route.fulfill({ json: { thread: threads[3], jobs: [{
    id: 'job', status: 'succeeded', specification: { repository: site, task: 'Update prices' }, changes: [{ path: 'menu.html', added: 2, deleted: 1, preview }],
  }] } }));
  const made: Record<string, string> = {};
  await page.route('**/ui/api/v1/folder/notebooks**', async route => {
    const path = decodeURIComponent(new URL(route.request().url()).pathname.split('/notebooks')[1]);
    if (!path && route.request().method() === 'POST') {
      const body = route.request().postDataJSON();
      state.sent.push({ method: 'POST', path: '/folder/notebooks', body });
      const { hold } = state;
      state.hold = undefined;
      await hold;
      const refuse = (status: number, code: string, message = 'Refused.') => route.fulfill({ status, json: { error: { code, message } } });
      if (state.refuse) { const { status, code, message } = state.refuse; state.refuse = undefined; return refuse(status, code, message); }
      const into = state.projects.find(item => item.id === body.project);
      if (body.project !== undefined && !into) return refuse(404, 'not_found');
      const name = body.title.toLowerCase().replaceAll(' ', '-');
      made[name] = body.title;
      state.names = [...state.names, name];
      if (into && state.place) into.folders = [...into.folders, name];
      return route.fulfill({ status: 201, json: { name, title: body.title, ...(body.project === undefined ? {} : { placed: state.place }) } });
    }
    if (!path) return route.fulfill({ json: { notebooks: state.names.filter(name => name !== site).map(name => ({ name, title: made[name] ?? titles[name] ?? name })) } });
    const [, name] = path.split('/');
    const info = { file: 'plan.md', title: titles[name], hash: name, updated_at: at(3) };
    if (path.endsWith('/pages')) return route.fulfill({ json: { pages: name in texts ? [info] : [], truncated: false, skipped: [] } });
    return route.fulfill({ json: { page: info, content: texts[name] } });
  });
  await page.route('**/ui/api/v1/project-groups**', async route => {
    const request = route.request();
    const id = decodeURIComponent(new URL(request.url()).pathname.split('/project-groups/')[1] ?? '');
    const refuse = (status: number, code: string, message = 'Refused.') => route.fulfill({ status, json: { error: { code, message } } });
    if (setup.old) return refuse(404, 'not_found');
    if (request.method() === 'GET') return state.unread ? refuse(503, 'projects_unavailable') : route.fulfill({ json: { editable: state.editable, projects: state.projects } });
    const body = request.postDataJSON() ?? {};
    state.sent.push({ method: request.method(), path: '/project-groups/' + id, body });
    const { hold } = state;
    state.hold = undefined;
    await hold;
    if (state.refuse) { const { status, code, message } = state.refuse; state.refuse = undefined; return refuse(status, code, message); }
    if (request.method() === 'POST') {
      const made = project('made' + state.projects.length, body.name, body.folder ? [body.folder] : [], { picture: body.picture ?? '' });
      state.projects = [...state.projects, made].sort((a, b) => a.name.localeCompare(b.name));
      return route.fulfill({ status: 201, json: made });
    }
    const found = state.projects.find(item => item.id === id);
    if (!found) return refuse(404, 'not_found');
    if (request.method() === 'DELETE') {
      state.projects = state.projects.filter(item => item !== found);
      return route.fulfill({ status: 204 });
    }
    if (body.revision !== found.revision) return refuse(409, 'revision_conflict');
    const picture = body.picture ?? found.picture;
    if (body.main && body.main !== found.main) {
      if (!found.folders.includes(body.main)) return refuse(404, 'not_found');
      Object.assign(found, { main: body.main, revision: found.revision + 1, folders: [body.main, ...found.folders.filter(item => item !== body.main)] });
    }
    if (body.name !== found.name || picture !== found.picture) Object.assign(found, { name: body.name, picture, revision: found.revision + 1 });
    return route.fulfill({ json: found });
  });
  await page.route('**/ui/api/v1/project-folders/**', async route => {
    const alias = decodeURIComponent(new URL(route.request().url()).pathname.split('/project-folders/')[1]);
    const body = route.request().postDataJSON() as { project: string | null; from: string | null };
    state.sent.push({ method: 'PUT', path: '/project-folders/' + alias, body });
    const { hold } = state;
    state.hold = undefined;
    await hold;
    const refuse = (status: number, code: string) => route.fulfill({ status, json: { error: { code, message: 'Refused.' } } });
    if (state.refuse) { const { status, code } = state.refuse; state.refuse = undefined; return refuse(status, code); }
    const from = state.projects.find(item => item.folders.includes(alias));
    const to = state.projects.find(item => item.id === body.project);
    if (body.project && !to) return refuse(404, 'not_found');
    if ((from?.id ?? null) !== body.from) return refuse(409, 'revision_conflict');
    let left: number | null = null;
    if (from?.main === alias) {
      if (from.folders.length > 1) return refuse(409, 'main_folder');
      Object.assign(from, { main: null, revision: from.revision + 1 });
      left = from.revision;
    }
    if (from) from.folders = from.folders.filter(item => item !== alias);
    if (to) to.folders = [...to.folders, alias];
    await route.fulfill({ json: { folder: alias, project: body.project, left_revision: left } });
  });
  // Nobody moved a card of a canvas yet.
  await page.route('**/ui/api/v1/project-*/*/canvas', route => route.fulfill({ json: { editable: true, places: [] } }));
  await page.goto(runtime.url + (setup.address ?? '#everything'));
  const signIn = async () => {
    await page.getByLabel('Access token').fill(setup.role === 'submitter' ? runtime.submitterToken : runtime.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
  };
  await signIn();
  await page.mouse.move(0, 0);
  await expect(page.locator('h1')).toBeAttached();
  return Object.assign(state, { signIn });
}

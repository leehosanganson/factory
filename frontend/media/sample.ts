import { project } from '../e2e/projects-mock.js';
import { event } from '../e2e/calendar-mock.js';
import type { Row } from '../e2e/tickets-mock.js';

// Sample data for the README pictures: a made-up team of three opens a pottery studio, redoes a kitchen, builds a small
// app and writes a newsletter. Nobody and nothing here is real.
export const now = Date.parse('2026-05-12T09:40:00Z');
export const ago = (minutes: number) => new Date(now - minutes * 60_000).toISOString();

export const people = [{ id: 'nora', name: 'Nora Lind' }, { id: 'theo', name: 'Theo Park' }, { id: 'priya', name: 'Priya Raman' }];
export const agents = [
  { name: 'claude', label: 'Claude Code', ready: true, service_label: 'Anthropic', model: 'opus', isolation: 'process' },
  { name: 'pi', label: 'Pi', ready: true, service_label: 'OpenAI', model: 'gpt-5', isolation: 'process' },
];

export const projects = [
  project('kitchen', 'New kitchen', ['kitchen'], { picture: 'house' }),
  project('letter', 'Newsletter', ['newsletter'], { picture: 'book' }),
  project('studio', 'Pottery studio', ['studio', 'studio-website'], { picture: 'shop' }),
  project('trails', 'Trail app', ['trail-app'], { picture: 'globe' }),
];
export const folders = ['kitchen', 'newsletter', 'studio', 'studio-website', 'trail-app'];
export const code = ['studio-website', 'trail-app'];

type Fields = Partial<Row> & { question?: string; run_agent?: string };
const row = (id: string, title: string, project: string, status: string, minutes: number, fields: Fields = {}) =>
  ({ id, title, project, status, mine: true, job_ids: [], created_at: ago(minutes + 90), updated_at: ago(minutes), position: 5000 - minutes, ...fields });
const by = (agent: 'claude' | 'pi') => ({ run_agent: agent === 'pi' ? 'Pi' : 'Claude Code' });
const of = (index: number) => ({ owner: people[index].id, owner_name: people[index].name, owner_mine: index === 0 });

export const tickets: (Row & Fields)[] = [
  row('clay', 'Order clay', 'studio', 'todo', 25, { ...of(2), due_date: '2026-05-15' }),
  row('tiles', 'Pick the wall tiles', 'kitchen', 'todo', 140, of(0)),
  row('photos', 'Glaze photos', 'newsletter', 'todo', 200, { ...of(1), due_date: '2026-05-20' }),
  row('oven', 'Compare three ovens', 'kitchen', 'needs_answer', 12, { ...by('claude'), priority: 'high', question: 'Is gas possible, or only electric?' }),
  row('gpx', 'Import a route from a file', 'trail-app', 'needs_answer', 48, { ...by('pi'), question: 'Are GPX files enough for now?' }),
  row('prices', 'Add class prices to the website', 'studio-website', 'done', 8, { ...by('claude'), due_date: '2026-05-15', check: 'passed', check_count: 3 }),
  row('may', 'Draft the May newsletter', 'newsletter', 'done', 31, { ...by('claude'), ...of(0) }),
  row('nearby', 'Show the trails near me', 'trail-app', 'done', 66, { ...by('pi'), check: 'passed', check_count: 12 }),
  row('booking', 'Fix the booking link on phones', 'studio-website', 'in_progress', 4, { ...by('pi'), step: { code: 'testing', at: ago(1) } }),
  row('visitors', 'Sum up what visitors told us', 'studio', 'in_progress', 9, { ...by('claude'), step: { code: 'reading', at: ago(1) } }),
  row('lease', 'Sign the lease', 'studio', 'done', 2600, { ...of(0), completed_at: ago(2600) }),
  row('measure', 'Measure the kitchen', 'kitchen', 'done', 1500, { ...of(1), completed_at: ago(1500) }),
  row('names', 'Collect names for the app', 'trail-app', 'done', 900, { ...by('claude'), completed_at: ago(900) }),
];

export const goals = [
  { id: 'open', project: 'studio', name: 'Open the doors', due_date: '2026-06-06', owner: 'nora', owner_name: 'Nora Lind', can_edit: true, progress: { done: 1, total: 3, todo: 1, in_progress: 1 } },
  { id: 'beta', project: 'trail-app', name: 'First walk with testers', due_date: '2026-05-30', progress: { done: 2, total: 6 } },
  { id: 'cook', project: 'kitchen', name: 'Cook the first dinner', due_date: '2026-07-18', progress: { done: 1, total: 4 } },
];

export const studioGoal = {
  goal: goals[0], progress: goals[0].progress, can_plan_with_agents: true,
  plan: { thread_id: 'plan', assignee_kind: 'agent', assignee: 'pi', assignee_name: 'Pi', state: 'review', can_send_back: true },
  proposals: [
    { id: 'kiln', title: 'Test the kiln', body: 'Fire a small batch of cups before the first class.', suggested_assignee: 'theo', suggested_name: 'Theo Park' },
    { id: 'sign', title: 'Paint a sign for the front door', body: 'Include the opening hours.', suggested_assignee: 'priya', suggested_name: 'Priya Raman' },
    { id: 'invite', title: 'Draft an invitation for the neighbours', body: 'Mention the two wheel demonstrations.' },
  ].map((proposal) => ({ ...proposal, by: 'pi', by_name: 'Pi', created_at: ago(10) })),
  requests: tickets.filter(({ project }) => project === 'studio').map((ticket) => ({ ...ticket, state: ticket.status, can_open: true })),
  pull_requests: [],
};

type Note = { file: string; title: string; type?: string; links?: string[]; text: string };
export const notes: Record<string, Note[]> = {
  studio: [
    { file: 'opening-plan.md', title: 'Opening plan', links: ['wheels.md', 'kiln.md', 'studio.png', 'classes.md'],
      text: 'Doors open on Saturday, June 6 at 10:00.\n\nThe first twenty people take home a small cup.\n\n## Before we open\n\n- [x] Sign the lease\n- [x] Paint the front room\n- [ ] Test the kiln\n- [ ] Put the class prices online\n\n## On the day\n\nTheo shows the wheel at 11:00 and 14:00. Priya is at the door. We close at 17:00 and tidy up together.\n' },
    { file: 'wheels.md', title: 'We start with six wheels', type: 'decision', links: ['classes.md'], text: 'Six fit in the front room with space to walk. We can add two in the autumn.' },
    { file: 'kiln.md', title: 'Which kiln suits us?', type: 'research', links: ['opening-plan.md'], text: '| Kiln | Size | Power |\n| --- | ---: | ---: |\n| Front | 190 l | 13 kW |\n| Top | 160 l | 9 kW |\n' },
    { file: 'classes.md', title: 'Classes and prices', text: 'First class: 35\n\nFive evenings: 160' },
  ],
  kitchen: [{ file: 'plan.md', title: 'Kitchen plan', text: 'The sink stays under the window.' }],
  newsletter: [{ file: 'ideas.md', title: 'Ideas for spring', text: 'Glazes made from wood ash.' }],
};
export const titles: Record<string, string> = { studio: 'Studio notes', kitchen: 'Kitchen notes', newsletter: 'Drafts' };
export const picture = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 280"><rect width="400" height="280" fill="#e9dfd2"/><rect y="205" width="400" height="75" fill="#c9b299"/><rect x="28" y="28" width="150" height="112" rx="4" fill="#bcd3dc"/><path d="M103 28v112M28 84h150" stroke="#f7f1e8" stroke-width="7"/><path d="M215 84h157M215 146h157" stroke="#8a6a4d" stroke-width="7"/><path d="M228 80c-7-13-5-26 2-34h20c7 8 9 21 2 34z" fill="#b5603c"/><path d="M280 80v-22h30v22z" fill="#5b7d8c"/><path d="M335 80c-10-16 0-24-1-40h16c-1 16 9 24-1 40z" fill="#d49a4a"/><path d="M232 142c-9-10-8-20-6-28h36c2 8 3 18-6 28z" fill="#6f8f6b"/><path d="M296 142v-32h22v32z" fill="#b5603c"/><path d="M344 142c-6-8-5-15-3-21h24c2 6 3 13-3 21z" fill="#5b7d8c"/><ellipse cx="104" cy="214" rx="64" ry="13" fill="#6b5442"/><rect x="92" y="216" width="24" height="46" fill="#6b5442"/><path d="M76 210c-10-20-7-32 0-42h56c7 10 10 22 0 42z" fill="#a9785a"/><ellipse cx="104" cy="168" rx="28" ry="6" fill="#7d5237"/></svg>';

const by2 = { created_by: { id: 'nora', name: 'Nora Lind' } };
export const events = [
  event('e1', 'Kiln delivery', '2026-05-07T09:00', '2026-05-07T11:00', { ...by2, repository: 'studio' }),
  event('e2', 'Team breakfast', '2026-05-05T08:30', '2026-05-05T09:15', { ...by2, repeat: 'week' }),
  event('e3', 'Tile samples arrive', '2026-05-13T14:00', '2026-05-13T14:30', { ...by2, repository: 'kitchen' }),
  event('e4', 'Trail walk', '2026-05-16', '2026-05-17', { ...by2, repository: 'trail-app' }),
  event('e5', 'Photo day', '2026-05-21T10:00', '2026-05-21T13:00', { ...by2, repository: 'studio' }),
  event('e6', 'Electrician', '2026-05-27T08:00', '2026-05-27T10:00', { ...by2, repository: 'kitchen' }),
  event('e7', 'Practice class', '2026-05-29T18:00', '2026-05-29T20:00', { ...by2, repository: 'studio' }),
];
export const runs = [{ schedule_id: 's1', title: 'Bookings', repository: 'studio', assignee: { kind: 'agent' as const, agent: 'claude' }, at: ['18', '25'].map((day) => `2026-05-${day}T07:00:00Z`), more: false }];

const change = (path: string, added: number, deleted = 0) => ({ path, added, deleted });
const run = (id: string, task: string, fields: object) => ({ id, created_at: ago(20), updated_at: ago(8), specification: { repository: 'studio-website', task }, agent: 'Claude Code', ...fields });
const finished = (number: number) => ({
  status: 'succeeded', verification: { checks: [{ name: 'Website build', outcome: 'passed' }] },
  pull_request: { url: `https://github.com/example/studio-website/pull/${number}`, number, can_merge: true, review: { state: 'waiting', base: 'main', factory_by: 'you' } },
});
const given = (...files: string[]) => ({ notes: files.map((file) => ({ folder: 'studio', kind: 'note', ...notes.studio.find((note) => note.file === file)! })).map(({ folder, file, title, type }) => ({ folder, file, title, kind: type })), notes_total: files.length });

// The ticket with a discussion: people and agents answer each other in one place.
const pricesTask = 'Add class prices to the website';
export const jobs: Record<string, object[]> = {
  prices: [run('run-prices', pricesTask, { ...finished(14), ...given('classes.md'), reply: 'The class page now shows both prices with a **Book a place** button. The numbers come from your note.', changes: [change('classes.html', 24, 3), change('site.css', 9)] })],
};
const said = (id: string, kind: string, minutes: number, author: string, body: string, fields: object = {}) =>
  ({ id, kind, author, author_name: author, author_kind: 'person', created_at: ago(minutes), body, mentions: [], ...fields });
const pi = { kind: 'agent', id: 'pi', name: 'Pi' };
export const mentionChoices = [...people.slice(1).map((person) => ({ kind: 'person', ...person })), { kind: 'agent', id: 'claude', name: 'Claude Code' }, pi];
export const entries: Record<string, object[]> = {
  prices: [
    said('1', 'request', 20, 'Nora Lind', `${pricesTask}\n\nOne class and five evenings, next to the photo.`, { job_id: 'run-prices' }),
    said('2', 'comment', 6, 'Theo Park', '@Pi does the button fit on a small phone?', { mentions: [pi] }),
    said('3', 'agent_reply', 5, 'pi', 'Yes. Below 400 pixels the two prices stack, and the button keeps its full width.', { author_name: 'Pi', author_kind: 'agent', reply_state: 'done', reply_to: '2', requested_by: 'theo', requested_by_name: 'Theo Park' }),
  ],
};

// What counts as finished, and what the ticket delivered.
const criterion = (id: string, text: string, by?: { id: string; name: string }) =>
  ({ id, text, revision: 1, checked: !!by, ...(by && { checked_by: { ...by, kind: 'person' }, checked_at: ago(4) }) });
export const extras: Record<string, object> = {
  prices: {
    criteria: [
      criterion('1', 'Both prices are on the class page', { id: 'priya', name: 'Priya Raman' }),
      criterion('2', 'The button fits on a small phone', { id: 'theo', name: 'Theo Park' }),
      criterion('3', 'Someone books a test place'),
    ],
    criteria_summary: { open: 1, total: 3 },
    assets: [{ group: 'changed', title: '', kind: 'pull_request', number: 14, url: 'https://github.com/example/studio-website/pull/14', state: 'open', at: ago(8), removable: false }, { group: 'mentioned', asset_id: 'A-61', kind: 'page', title: 'How we set prices', project: 'studio', file: 'prices.md', type: 'decision', by: { id: 'claude', name: 'Claude Code', kind: 'agent' }, at: ago(8), removable: false }],
  },
};

// The hero film: this ticket is typed, given to an agent and approved.
export const opening = {
  title: 'Add an opening day page',
  body: 'The date, the hours and what happens. It is all in our opening plan.',
  request: said('1', 'request', 0, 'Nora Lind', 'Add an opening day page\n\nThe date, the hours and what happens. It is all in our opening plan.', { job_id: 'run-opening' }),
  row: row('opening', 'Add an opening day page', 'studio-website', 'in_progress', 0, by('claude')),
  running: (stage: string) => run('run-opening', 'Add an opening day page', { created_at: ago(0), updated_at: ago(0), status: 'running', can_stop: true, recorded_progress: { stage, state: 'started' } }),
  done: run('run-opening', 'Add an opening day page', { created_at: ago(0), updated_at: ago(0), ...finished(15), ...given('opening-plan.md', 'classes.md', 'wheels.md'), reply: 'The opening day page is ready, with the date, the hours and the two wheel demonstrations.', changes: [change('opening-day.html', 46), change('index.html', 1)] }),
};

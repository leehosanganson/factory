import { expect, type Page } from './fixture.js';
import { result } from './review-mock.js';
import { todoRow, type Row } from './tickets-mock.js';

// One set of tickets that are hard to draw, for the tests and the review pictures. When a fault was only seen with
// certain content, add that content here.
export const longWord = 'https://example.com/' + 'a-very-long-address-without-a-single-space/'.repeat(4);
export const longTitle = 'Compare every supplier for the summer market, ask three of them for a new price, and write down which one also delivers on a Sunday morning';
const at = '2026-12-19T09:00:00Z';
const everything: Partial<Row> = {
  priority: 'urgent', labels: ['customer promise', 'needs a decision', 'a label that is far too long for one line'], due_date: '2026-12-01',
  owner: 'bob', owner_name: 'Maximiliana Featherstonehaugh-Cholmondeley', owner_mine: false, project: 'a-project-with-a-long-name',
};
const ran = (fields: Partial<Row>): Partial<Row> => ({ job_ids: ['job'], agent: 'Claude Code', assigned_agent: 'claude', ...fields });

export const awkwardRows = (): Row[] => [
  todoRow('plain', 'Buy tape'),
  todoRow('started', longTitle, { ...everything, state: 'working', started_at: at }),
  todoRow('full', longTitle, everything),
  todoRow('word', longWord, { priority: 'low' }),
  todoRow('letters', '日本語のタイトル 🎪 العنوان', { labels: ['市場'] }),
  { ...todoRow('question', longTitle, ran({ ...everything, status: 'needs_answer' })), question: longTitle } as Row,
  todoRow('review', longTitle, ran({ ...everything, status: 'done', check: 'failed', check_count: 12 })),
  todoRow('review-plain', 'Print the signs', ran({ status: 'done', check: 'passed', check_count: 1 })),
  todoRow('work', longTitle, ran({ ...everything, status: 'in_progress', step: { code: 'running', at } })),
  todoRow('queued', longWord, ran({ status: 'in_progress', queued: true, waiting: 'Claude Code is not available right now. This starts when it is back.' })),
  todoRow('failed', longTitle, ran({ ...everything, status: 'done', outcome: 'failed', failure_reason: 'The agent stopped without a result. ' + longWord })),
  todoRow('stopped', 'Paint the gate', ran({ status: 'done', outcome: 'stopped' })),
  ...Array.from({ length: 12 }, (_, i) => todoRow('many-' + i, 'Small task ' + (i + 1), i % 3 ? {} : everything)),
];

const entry = (id: string, body: string, fields: object = {}) => ({
  id, kind: 'comment', body, author: 'bob', author_name: 'Maximiliana Featherstonehaugh-Cholmondeley', author_kind: 'person', created_at: '2026-12-21T11:00:00Z', ...fields,
});
const agent = { author: 'claude', author_name: 'Claude Code', author_kind: 'agent' };
const report = [
  'I compared the suppliers.', '```text\n' + 'supplier price delivery '.repeat(12) + '\n```',
  '| Supplier | Price | Delivers on Sunday | Note |\n| --- | --- | --- | --- |\n| ' + longWord + ' | 120 | yes | ' + longTitle + ' |',
  '- ' + Array.from({ length: 9 }, (_, i) => 'Point ' + (i + 1)).join('\n- '), longWord,
].join('\n\n');

// awkwardReview is what openReview needs for one ticket with a long history: a failed run, a second try, a waiting
// reply, and a result with many files.
export const awkwardReview = (merged = false) => ({
  assets: [
    ...(merged ? [{ group: 'changed', kind: 'pull_request', number: 3, url: 'https://github.com/example/site/pull/3', state: 'merged', at, removable: false }] : []),
    ...['changed', 'mentioned'].flatMap((group, index) => Array.from({ length: 30 }, (_, i) => ({
      group, kind: 'page', asset_id: 'A-' + (100 + index * 30 + i), title: i === 0 ? longTitle : i === 1 ? longWord : 'Supplier ' + (i + 1),
      project: 'site', file: group + i + '.md', at: '2026-12-21T11:00:00Z', removable: !index || i % 2 === 0,
      by: index ? { id: 'bob', kind: 'person', name: everything.owner_name } : { id: 'claude', kind: 'agent', name: 'Claude Code' },
    }))),
  ],
  criteria: Array.from({ length: 30 }, (_, i) => ({
    id: 'criterion-' + i, revision: 1, text: i === 0 ? '供應商'.repeat(166) + '配送' : i === 1 ? 'x'.repeat(500) : 'Check supplier ' + (i + 1),
    checked: i % 3 === 0, ...(i % 3 === 0 && { checked_by: { kind: 'agent', id: 'connected-1', name: 'Claude Code' }, checked_at: '2026-12-21T11:00:00Z' }),
  })),
  thread: { title: longTitle, project: 'site', priority: 'urgent', labels: everything.labels, due_date: '2026-12-01' },
  entries: [
    entry('start', longTitle + '\n\n' + longWord, { kind: 'request', job_id: 'failed' }),
    ...Array.from({ length: 9 }, (_, i) => entry('c' + i, i % 4 ? 'Pass ' + (i + 1) : longWord)),
    entry('failure', 'The price list was missing.', { kind: 'result', ...agent, job_id: 'failed' }),
    entry('steer', 'Use the list from last year. ' + longTitle, { kind: 'steer_note' }),
    entry('done', report, { kind: 'result', ...agent, job_id: 'run-1' }),
    entry('pending', '', { kind: 'agent_reply', ...agent, requested_by_name: 'Bob Lee', reply_state: 'pending' }),
    entry('last', 'Looks good on my phone.'),
  ],
  jobs: [
    result({ id: 'failed', status: 'failed', pull_request: undefined, reply: 'The price list was missing.' }),
    result({
      ...(merged && { pull_request: { url: 'https://github.com/example/site/pull/3', number: 3, review: { state: 'merged', by: 'maximiliana-featherstonehaugh', at }, merge_blocked: 'changed' } }),
      reply: report, verification: { checks: [{ name: 'tests', outcome: 'failed' }, { name: longTitle, outcome: 'passed' }] },
      changes: Array.from({ length: 24 }, (_, i) => ({ path: `suppliers/${'deep/'.repeat(i % 7)}${i % 5 ? 'list' : 'a-very-long-file-name-'.repeat(5)}-${i}.md`, added: i * 97, deleted: i, preview: '' })),
    }),
  ],
});

// expectNothingBroken checks what must hold with any content: the page does not move sideways, no text runs out of its
// box, and no control lies on top of another. Marks that a full card hides, and a bar that stays in sight while the page
// moves beneath it, are meant to be so.
export async function expectNothingBroken(page: Page, area: string) {
  await page.mouse.move(0, 0); // A card shows more controls under the mouse.
  const faults = () => page.evaluate((area) => {
    const roots = [...document.querySelectorAll(area)];
    if (!roots.length) return ['nothing found at ' + area];
    const name = (el: Element) => `${el.tagName.toLowerCase()}.${el.getAttribute('class') ?? ''} "${(el.textContent || el.getAttribute('aria-label') || '').trim().slice(0, 40)}"`;
    const found: string[] = [];
    if (document.documentElement.scrollWidth > innerWidth + 1) found.push('the page is wider than the screen');
    for (const root of roots) {
      const within = (el: Element, is: (style: CSSStyleDeclaration) => boolean) => {
        for (let up: Element | null = el; up && up !== root; up = up.parentElement) if (is(getComputedStyle(up))) return up;
      };
      const seen = (el: Element) => el.checkVisibility({ opacityProperty: true, visibilityProperty: true }) && !within(el, style => style.clipPath === 'inset(50%)');
      for (const el of root.querySelectorAll('*')) {
        if (!seen(el) || el.closest('svg') || ![...el.childNodes].some(node => node.nodeType === 3 && node.textContent!.trim())) continue;
        const box = el.getBoundingClientRect();
        const range = document.createRange();
        range.selectNodeContents(el);
        let clip: Element | null = el;
        while (clip && getComputedStyle(clip).overflowX === 'visible') clip = clip.parentElement;
        // A long word must not make the whole area scroll; a table or a code block may scroll by itself.
        const outside = !clip || clip.contains(root);
        const edge = (outside ? root : clip!).getBoundingClientRect();
        const mode = getComputedStyle(clip ?? root);
        const handled = !outside && (mode.overflowX === 'auto' || mode.overflowX === 'scroll' || mode.textOverflow === 'ellipsis' || mode.webkitLineClamp !== 'none');
        if (box.width > 1 && !handled && range.getBoundingClientRect().right > edge.right + 1) found.push('text is cut off: ' + name(el));
      }
      const controls = [...root.querySelectorAll('button, a[href], input, select, textarea')].filter(seen).map(el => ({ el, box: el.getBoundingClientRect(), bar: within(el, style => style.position === 'sticky') })).filter(({ box }) => box.width > 1 && box.height > 1);
      for (const [i, a] of controls.entries()) for (const b of controls.slice(i + 1)) {
        if (a.el.contains(b.el) || b.el.contains(a.el) || a.bar !== b.bar) continue;
        const wide = Math.min(a.box.right, b.box.right) - Math.max(a.box.left, b.box.left);
        const high = Math.min(a.box.bottom, b.box.bottom) - Math.max(a.box.top, b.box.top);
        if (wide > 2 && high > 2) found.push(`${name(a.el)} lies on ${name(b.el)}`);
      }
    }
    return found;
  }, area);
  await expect.poll(faults).toEqual([]);
}

import assert from 'node:assert/strict';
import test from 'node:test';
import { execFileSync } from 'node:child_process';
import { createRequire } from 'node:module';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { resolve } from 'node:path';
import { tmpdir } from 'node:os';
import { visitGallery } from './library.mjs';

const keys = `
  main/rest main/hover main/press main/focus main/busy main/disabled
  secondary/rest secondary/hover secondary/press secondary/focus secondary/busy secondary/disabled
  quiet/rest quiet/hover quiet/press quiet/focus quiet/busy quiet/disabled
  danger/rest danger/hover danger/press danger/focus danger/busy danger/disabled
  field/rest field/focus field/disabled select segment
  chip/todo chip/needs_you chip/working chip/queued chip/review chip/done chip/stopped chip/failed
  person agent list-row toast ticket/rest ticket/hover ticket/selected priority-menu sheet logo project
  icon/cards icon/addrow icon/removerow icon/addcolumn icon/removecolumn icon/inbox icon/everything
  icon/settings icon/menu icon/workbench icon/calendar icon/digest icon/notifications icon/info
  icon/warning icon/history icon/clock icon/progress icon/todo icon/agent icon/person
  icon/marginnote icon/bubble icon/code icon/edit icon/trash icon/copy icon/back
  icon/previous icon/next icon/sun icon/moon icon/monitor icon/chevrondown icon/chevronup
  icon/more icon/download icon/checkcircle icon/external icon/reply icon/send icon/check
  icon/eye icon/eyeoff icon/failed icon/folder icon/stop icon/save icon/tag
  icon/assign icon/refresh icon/search icon/filter icon/plus icon/expand icon/close
  icon/heading icon/bold icon/italic icon/canvas icon/tidy icon/minus icon/bulletlist
  icon/numberlist icon/checklist icon/link icon/moveup icon/movedown icon/arrow icon/merge
  icon/shield icon/shieldoff icon/goal icon/picture icon/page icon/decision icon/research
  icon/pagenew icon/book icon/pagechanged icon/pageremoved icon/bookmark icon/pause icon/lock
  icon/people icon/pin icon/key icon/pullrequest icon/panelleft icon/panelright
`.trim().split(/\s+/);

test('the gallery exports each checked-in key once', async () => {
  const actual = [];
  await visitGallery(async (_page, _theme, parts) => {
    for (const { componentKey } of parts) {
      assert.match(componentKey, /^(light|dark)\/[^/]+/);
      actual.push(componentKey);
    }
  });
  assert.equal(new Set(actual).size, actual.length);
  const expected = ['light', 'dark'].flatMap(theme => keys.map(key => theme + '/' + key));
  assert.deepEqual(actual.sort(), expected.sort());
});

const tool = process.env.OPENPENCIL_DIR;
test('the saved library has repeatable editable screens and survives capture failure', { skip: !tool && 'Set OPENPENCIL_DIR to test .fig export' }, async t => {
  const dir = mkdtempSync(resolve(tmpdir(), 'library-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const name = resolve(dir, 'sample.fig');
  const run = (...args) => execFileSync(process.execPath, ['library.mjs', name, ...args], { encoding: 'utf8', stdio: 'pipe' });
  assert.match(run(), /276 parts {2}24 screens {2}from main [a-f0-9]+/);
  const data = readFileSync(name);
  const require = createRequire(resolve(tool, 'package.json'));
  const { IORegistry, BUILTIN_IO_FORMATS } = await import(require.resolve('@open-pencil/core/io'));
  const io = new IORegistry(BUILTIN_IO_FORMATS);
  const { graph } = await io.readDocument({ name, data });
  assert.deepEqual(graph.getPages().map(p => p.name), ['Parts', 'Screens']);
  const { populateAllFigPages } = await import(require.resolve('@open-pencil/core/io/formats/fig'));
  populateAllFigPages(graph);
  const frames = graph.getChildren(graph.getPages()[1].id);
  const screens = ['Ticket page', 'Ticket pop-up', 'Board', 'Inbox', 'Project', 'New ticket'];
  const expected = screens.flatMap(s => [1440, 390].flatMap(w => ['light', 'dark'].map(c => `${s} ${w} ${c}`)));
  assert.deepEqual(frames.map(f => f.name).sort(), expected.sort());
  const walk = n => [n, ...graph.getChildren(n.id).flatMap(walk)];
  for (const frame of frames) {
    const layers = walk(frame);
    if (frame.name.startsWith('Ticket')) assert.ok(layers.some(n => n.text === 'Complete'), frame.name);
    assert.ok(!layers.some(n => n.text === 'River walk' || n.text === 'Cancel'), frame.name);
    if (frame.name.startsWith('Board 390')) assert.ok(layers.some(n => n.name === 'Window ends'));
    if (frame.name.startsWith('New ticket')) assert.ok(layers.some(n => n.text === 'Start now'), frame.name);
    assert.ok(layers.some(n => n.type === 'TEXT' && n.text && n.lineHeight), frame.name);
    const parts = layers.filter(n => n.type === 'INSTANCE').map(n => graph.getNode(n.componentId)?.name);
    assert.ok(parts.some(name => name?.includes('/Icon/')), frame.name);
    if (frame.name.startsWith('Project')) assert.ok(parts.some(name => name?.endsWith('/List row')), frame.name);
    if (frame.name.startsWith('Board')) assert.ok(parts.some(name => name?.includes('/Ticket/')), frame.name);
    if (frame.name.startsWith('New ticket')) assert.ok(parts.some(name => name?.includes('/Field/')), frame.name);
  }
  run();
  assert.ok(data.equals(readFileSync(name)), 'same bytes');
  assert.throws(() => run('--screens', 'Board,Missing'), /Missing/);
  assert.ok(data.equals(readFileSync(name)), 'last good file');
});

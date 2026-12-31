/* global Image, document */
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

test('screen measurements follow Chromium paint, lines and clipping', async t => {
  const { chromium } = await import('@playwright/test');
  const { measure } = await import('./library-screens.mjs');
  const browser = await chromium.launch({ executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const page = await browser.newPage();
  await page.setContent(`<style>
    @font-face { font-family:Inter; font-weight:100 900; src:url(data:font/woff2;base64,${readFileSync('public/InterVariable.woff2', 'base64')}) }
    body { font: 500 16px/20px Inter }
    span { display:inline-block }
    .tab { position:relative; width:50px; height:50px; border-radius:28% 0 6px 0 }
    .tab::after { content:''; position:absolute; inset:auto 0 0; height:3px; background:red; border-radius:2px }
    .tab::before { content:'5' }
  </style><div class="tab"></div><a style="position:absolute;top:-80px">Hidden</a>
  <div><span>Buy</span> <span>tape</span></div><div style="width:70px">First second</div>
  <div style="width:45px;overflow:hidden;white-space:nowrap;text-overflow:ellipsis">asking</div>
  <div style="display:flex"><b style="display:contents">Loose words</b></div>
  <svg width="12" height="12" style="transform:rotate(180deg)"><g><rect width="5" height="5"/></g></svg>`);
  await page.evaluate(() => document.fonts.ready);
  const layout = await page.evaluate(measure, {});
  const layers = node => [node, ...(node.children ?? []).flatMap(layers)];
  const all = layers(layout);
  const tab = all.find(n => n.name === 'tab');
  assert.deepEqual([tab.topLeftRadius, tab.topRightRadius, tab.bottomRightRadius, tab.bottomLeftRadius], [14, 0, 6, 0]);
  assert.ok(tab.children.some(n => n.y === 47 && n.width === 50 && n.cornerRadius === 2 && n.fills[0].color.r === 1));
  assert.deepEqual(all.filter(n => n.text).map(n => n.text), ['5', 'Buy tape', 'First\nsecond', 'aski…', 'Loose words']);
  assert.equal(all.find(n => n.text?.includes('First')).width, 70);
  const pixels = await page.evaluate(async png => {
    const img = new Image();
    img.src = 'data:image/png;base64,' + png;
    await img.decode();
    const ctx = document.createElement('canvas').getContext('2d');
    ctx.drawImage(img, 0, 0);
    return [img.width, ...[2, 21].map(x => ctx.getImageData(x, x, 1, 1).data[3])];
  }, all.find(n => n.png)?.png);
  assert.deepEqual(pixels, [24, 0, 255]);
});

const tool = process.env.OPENPENCIL_DIR;
test('the saved library has repeatable editable screens and survives capture failure', { skip: !tool && 'Set OPENPENCIL_DIR to test .fig export' }, async t => {
  const dir = mkdtempSync(resolve(tmpdir(), 'library-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const name = resolve(dir, 'sample.fig');
  const run = (...args) => execFileSync(process.execPath, ['library.mjs', name, ...args], { encoding: 'utf8', stdio: 'pipe' });
  assert.match(run(), /276 parts {2}24 screens {2}from commit [a-f0-9]+/);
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
    if (frame.name.startsWith('Ticket')) for (const word of ['Send back', 'Approve', 'Check passed', 'Changed', 'Mentioned', 'Print the signs', '1 of 2', 'Use the new prices.', 'The list is ready.', 'I prepared five signs for the market.']) {
      assert.ok(layers.some(n => n.text === word), frame.name + ': ' + word);
    }
    // A touch screen always shows the button that removes a criterion; a mouse has to point at it.
    if (frame.name.startsWith('Ticket page')) assert.equal(layers.filter(n => n.name === 'Icon/close').length, frame.name.includes(' 390 ') ? 2 : 0, frame.name);
    if (frame.name === 'Board 1440 light') {
      assert.ok(layers.some(n => n.text === 'Buy tape' && n.fontWeight === 500));
      assert.ok(layers.some(n => n.text === 'New ticket' && n.fontWeight === 600));
      assert.ok(layers.some(n => n.text?.includes('\n') && n.text.endsWith('ask…')));
      assert.ok(layers.some(n => n.strokes.some(s => s.dashPattern?.length)));
    }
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

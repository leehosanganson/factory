// npm install --prefix /tmp/pencil --ignore-scripts @open-pencil/cli@0.19.0
// OPENPENCIL_DIR=/tmp/pencil npm run library -- /tmp/factory-ui.fig
/* global document, MouseEvent, HTMLButtonElement, getComputedStyle */
import { execFileSync } from 'node:child_process';
import { captureScreens } from './library-screens.mjs';
import { createHash } from 'node:crypto';
import { createRequire } from 'node:module';
import { resolve } from 'node:path';
import { readFile, rename, rm, writeFile } from 'node:fs/promises';
import { build, createServer, loadConfigFromFile } from 'vite';
import { chromium } from '@playwright/test';

// OpenPencil matches instance overrides by layer ID, not just by component key.
function layerId(key) {
  return '1:' + createHash('sha256').update(key).digest().readUInt32BE(0);
}

function image(graph, computeImageHash, bytes) {
  const imageHash = computeImageHash(bytes);
  graph.images.set(imageHash, bytes);
  return [{ type: 'IMAGE', imageHash, imageScaleMode: 'FILL', visible: true, opacity: 1, color: { r: 1, g: 1, b: 1, a: 1 } }];
}

async function openGallery(browser, server, theme, visit) {
  const page = await browser.newPage({ viewport: { width: 1100, height: 1100 }, deviceScaleFactor: 2 });
  page.on('pageerror', error => console.error(error));
  await page.clock.setFixedTime(new Date('2026-06-12T12:00:00Z'));
  await page.route('**/gallery?theme=*', route => route.fulfill({ contentType: 'text/html',
    body: `<!doctype html><html data-theme="${theme.toLowerCase()}"><div id="gallery"></div><script type="module" src="/library.tsx"></script></html>` }));
  await page.goto(`${server.resolvedUrls.local[0]}gallery?theme=${theme}`);
  await page.waitForSelector('dialog[open]', { timeout: 10000 });
  await page.evaluate(async () => {
    // Keep the real sheet in flow, without the modal backdrop or focus trap.
    const dialog = document.querySelector('dialog');
    document.querySelector('.action-toast').dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    dialog.close();
    dialog.show();
    document.activeElement.blur();
    await document.fonts.ready;
  });
  const parts = [];
  for (const sample of await page.locator('[data-part]').all()) {
    const name = await sample.getAttribute('data-part');
    if (!name.trim()) throw Error('Missing part name');
    const componentKey = `${theme}/${name}`.toLowerCase().replaceAll(' ', '-');
    parts.push({ name, componentKey, sample });
  }
  if (!parts.length) throw Error('No parts');
  await visit(page, theme, parts);
  await page.close();
}

async function capture(page, theme, parts, graph, computeImageHash) {
  const x = theme === 'Light' ? 0 : 1160;
  const dev = await page.context().newCDPSession(page);
  await dev.send('DOM.enable');
  await dev.send('CSS.enable');
  const { root } = await dev.send('DOM.getDocument');
  for (const [state, forcedPseudoClasses] of Object.entries({ Hover: ['hover'], Press: ['active'], Focus: ['focus', 'focus-visible'] })) {
    const { nodeIds } = await dev.send('DOM.querySelectorAll', { nodeId: root.nodeId, selector: `[data-part$="/${state}"] > *` });
    for (const nodeId of nodeIds) await dev.send('CSS.forcePseudoState', { nodeId, forcedPseudoClasses });
  }
  const height = await page.locator('#gallery').evaluate(el => el.offsetHeight);
  const frame = graph.createNode('FRAME', graph.getPages()[0].id, { name: theme, width: 1100, height, x });
  // Preserve browser-only details (icons, shadows, pseudo-elements) as transparent paint.
  // Button labels stay separate so an instance can override them.
  const paint = await page.addStyleTag({ content: 'html, body { background: transparent !important } [data-part] > button { -webkit-text-fill-color: transparent }' });
  for (const { name, componentKey, sample } of parts) {
    const element = sample.locator(':scope > *').first();
    const box = await element.boundingBox();
    if (!box) throw Error(`Missing ${name}`);
    const shadow = name === 'Toast' || name === 'Sheet';
    const pad = shadow ? 60 : 5;
    const clip = { x: Math.floor(box.x) - pad, y: Math.floor(box.y) - pad, width: Math.ceil(box.width) + 2 * pad, height: Math.ceil(box.height) + 2 * pad };
    // Wide shadow crops must not include the neighbouring samples.
    const isolate = shadow && await page.addStyleTag({ content: `#gallery { visibility: hidden } [data-part="${name}"] { visibility: visible }` });
    const fills = image(graph, computeImageHash, await page.screenshot({ clip, omitBackground: true }));
    if (isolate) await isolate.evaluate(el => el.remove());
    const part = graph.createNode('COMPONENT', frame.id, { name: `${theme}/${name}`, componentKey, ...clip, fills }, layerId(componentKey));
    const label = await element.evaluate(el => {
      if (!(el instanceof HTMLButtonElement)) return;
      const { fontFamily, fontSize, fontWeight, color } = getComputedStyle(el);
      return { text: el.textContent, fontFamily: fontFamily.split(',')[0].trim().replace(/^"|"$/g, ''),
        fontSize: parseFloat(fontSize), fontWeight: Number(fontWeight), rgb: color.match(/\d+/g).map(n => Number(n) / 255) };
    });
    if (label) {
      const { rgb: [r, g, b], ...type } = label;
      graph.createNode('TEXT', part.id, { name: 'Label', ...type, width: clip.width, height: clip.height,
        textAlignHorizontal: 'CENTER', textAlignVertical: 'CENTER', textAutoResize: 'NONE',
        fills: [{ type: 'SOLID', visible: true, opacity: 1, color: { r, g, b, a: 1 } }] }, layerId(componentKey + '/label'));
    }
  }
  await paint.evaluate(el => el.remove());
  await page.addStyleTag({ content: '[data-part] { visibility: hidden }' });
  graph.updateNode(frame.id, { fills: image(graph, computeImageHash, await page.screenshot({ clip: { x: 0, y: 0, width: 1100, height } })) });
}

export async function visitGallery(visit, screens) {
  // Use the app's desktop media queries without starting its development proxy.
  const { config } = await loadConfigFromFile({ command: 'build', mode: 'production' });
  const server = await createServer({ configFile: false, css: config.css, esbuild: { jsx: 'automatic' }, server: { host: '127.0.0.1', port: 0 } });
  let browser;
  try {
    await server.listen();
    browser = await chromium.launch({ executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE });
    for (const theme of ['Light', 'Dark']) await openGallery(browser, server, theme, visit);
    await screens?.(browser, server);
  } finally {
    await browser?.close();
    await server.close();
  }
}

if (process.argv[1] && resolve(process.argv[1]) === import.meta.filename) {
  const output = process.argv[2];
  if (!output?.endsWith('.fig') || !process.env.OPENPENCIL_DIR) throw Error('Set OPENPENCIL_DIR and supply an output .fig path');
  const fromTool = createRequire(resolve(process.env.OPENPENCIL_DIR, 'package.json'));
  const pencil = specifier => import(fromTool.resolve(specifier));
  const pkg = resolve(process.env.OPENPENCIL_DIR, 'node_modules/@open-pencil/core/package.json');
  if (JSON.parse(await readFile(pkg, 'utf8')).version !== '0.19.0') throw Error('Use OpenPencil 0.19.0');
  const { SceneGraph, setIdSession } = await pencil('@open-pencil/scene-graph');
  const { recordInstanceOverride } = await pencil('@open-pencil/scene-graph/instances');
  const { computeImageHash } = await pencil('@open-pencil/scene-graph/images');
  const { publishLibraryInDocument } = await pencil('@open-pencil/core/library');
  const { IORegistry, BUILTIN_IO_FORMATS } = await pencil('@open-pencil/core/io');
  // Keep generated page and layer IDs deterministic, separate from the keyed parts (1:...).
  setIdSession(2);
  const graph = new SceneGraph();
  const commit = execFileSync('git', ['rev-parse', '--short', 'HEAD'], { encoding: 'utf8' }).trim();
  graph.updateNode(graph.getPages()[0].id, { name: 'Parts' });
  if (process.argv.length > 3 && (process.argv[3] !== '--screens' || !process.argv[4] || process.argv.length > 5)) throw Error('Expected --screens "Board,Inbox"');
  // Build in memory, without the plugin that clears the embedded dashboard directory.
  const { config } = await loadConfigFromFile({ command: 'build', mode: 'production' });
  const assets = await build({ configFile: false, base: config.base, css: config.css, logLevel: 'error', build: { ...config.build, write: false } });
  await visitGallery((page, theme, parts) => capture(page, theme, parts, graph, computeImageHash),
    (browser, server) => captureScreens(browser, server, graph, assets.output, { layerId, recordInstanceOverride, image: bytes => image(graph, computeImageHash, bytes) }, process.argv[4]));
  const revision = await publishLibraryInDocument(graph, { libraryId: 'factory-ui', name: 'Factory UI', publishedAt: '2026-06-12T12:00:00Z' });
  const io = new IORegistry(BUILTIN_IO_FORMATS);
  const { data } = await io.writeDocument('fig', graph, {});
  const temp = `${output}.${process.pid}.tmp`;
  // Never write through a file or link that is already there.
  await writeFile(temp, data, { flag: 'wx' });
  await rename(temp, output).catch(async error => { await rm(temp); throw error; });
  console.log(`${output}  ${revision.manifest.assets.length} parts  ${graph.getChildren(graph.getPages()[1].id).length} screens  from commit ${commit}`);
}

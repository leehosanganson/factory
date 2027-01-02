// Write a journey down from the running app, or compare it with an earlier one. See "Write a journey down" in docs/development/design-tools.md.
// pnpm run journey "Approve after the fix" --out /tmp/today
// pnpm run journey "Approve after the fix" --out /tmp/now --against /tmp/agreed
import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, readdirSync, realpathSync, rmSync } from 'node:fs';
import { chromium } from '@playwright/test';
import { join, relative, resolve } from 'node:path';
import { parseArgs } from 'node:util';

// differences gives the lines that are in only one of two texts, under the step they belong to.
export function differences(before, after) {
  const a = before.split('\n'), b = after.split('\n');
  const long = Array.from({ length: a.length + 1 }, () => new Uint32Array(b.length + 1));
  for (let i = a.length - 1; i >= 0; i--) for (let j = b.length - 1; j >= 0; j--) long[i][j] = a[i] === b[j] ? long[i + 1][j + 1] + 1 : Math.max(long[i + 1][j], long[i][j + 1]);
  const found = [];
  let step = '', named = '', i = 0, j = 0;
  const add = (sign, line) => {
    if (!line || line.startsWith('picture ')) return;
    if (step && named !== step) found.push(step);
    named = step;
    found.push(`${sign} ${line}`);
  };
  while (i < a.length || j < b.length) {
    if (i < a.length && j < b.length && a[i] === b[j]) { if (a[i].startsWith('## ')) step = a[i]; i++; j++; }
    else if (j === b.length || (i < a.length && long[i + 1][j] >= long[i][j + 1])) add('-', a[i++]);
    else add('+', b[j++]);
  }
  return found;
}

// screensOf reads the steps back from screens.md: what the person does, what they press first, and the picture that shows the result.
export function screensOf(text) {
  let picture = '';
  return text.split(/^## /m).slice(1).map(part => {
    const [step, ...rest] = part.split('\n');
    picture = /^picture (.+)$/m.exec(part)?.[1] ?? picture;
    return { step, presses: rest[0]?.startsWith('presses ') ? rest[0].slice(8) : '', picture, same: rest.includes('same screen') };
  });
}

// draw makes the one picture for people: every screen in order, or the agreed screen beside the screen of now.
async function draw(browser, folder, agreed) {
  const read = from => screensOf(readFileSync(join(from, 'screens.md'), 'utf8')), now = read(folder), then = agreed ? read(agreed) : [];
  const safe = text => text.replace(/[&<>]/g, one => `&#${one.charCodeAt(0)};`);
  const image = (from, name) => `<img src="data:image/png;base64,${readFileSync(join(from, name)).toString('base64')}">`;
  const steps = [...now, ...then.filter(old => !now.some(one => one.step === old.step)).map(old => ({ ...old, gone: true }))];
  const cards = steps.filter(one => !one.same).map((one, n) => {
    const old = then.find(other => other.step === one.step);
    return `<figure><figcaption><b>${n + 1}. ${safe(one.step)}</b>${one.presses ? `<br>Presses ${safe(one.presses)}` : ''}</figcaption>${agreed
      ? `<div><section>Agreed${old ? image(agreed, old.picture) : '<p>Not in the agreed journey</p>'}</section><section>Now${one.gone ? '<p>Missing</p>' : image(folder, one.picture)}</section></div>` : image(folder, one.picture)}</figure>`;
  });
  const phone = folder.endsWith('phone'), wide = (phone ? 300 : 620) * (agreed ? 2 : 1), columns = Math.min(cards.length, Math.max(1, Math.floor(2000 / wide)));
  const page = await browser.newPage({ viewport: { width: columns * (wide + 24) + 24, height: 600 } });
  await page.setContent(`<style>body{margin:0;padding:24px;background:#eef1f7;color:#1b2130;font:16px/1.4 Inter,system-ui,sans-serif;display:grid;grid-template-columns:repeat(${columns},${wide}px);gap:28px 24px}
    figure{margin:0}figcaption{min-height:52px;margin-bottom:8px;overflow-wrap:anywhere}img{width:100%;display:block;border:1px solid #c9d1e0;border-radius:8px}div{display:flex;gap:12px}section{flex:1;min-width:0}</style>${cards.join('')}`);
  await page.screenshot({ path: join(folder, agreed ? 'compare.png' : 'journey.png'), fullPage: true });
  await page.close();
}

const sizes = ['computer', 'phone'];

// refusal says why a folder must not be used: an earlier journey is replaced, anything else is never deleted.
export function refusal(out, against) {
  const inside = (one, other) => !relative(realpathSync(one), realpathSync(other)).startsWith('..');
  if (against && (inside(out, against) || inside(against, out))) return '--out and --against must be two separate folders.';
  const foreign = sizes.map(size => join(out, size)).find(one => existsSync(one) && readdirSync(one).some(file => !/^(\d+\.png|frames|screens\.md|film\.webp|journey\.png|compare\.png)$/.test(file)));
  return foreign && `${foreign} holds other files. Choose another folder.`;
}

async function main() {
  const { values, positionals } = parseArgs({ allowPositionals: true, options: { out: { type: 'string' }, against: { type: 'string' } } });
  if (positionals.length !== 1 || !values.out) {
    console.error('Use: pnpm run journey "<name of a scenario, or its @tag>" --out <folder> [--against <earlier folder>]');
    return 2;
  }
  const out = resolve(values.out), against = values.against && resolve(values.against);
  if (against && !sizes.some(size => existsSync(join(against, size, 'screens.md')))) { console.error(`No screens.md in ${against}.`); return 2; }
  mkdirSync(out, { recursive: true });
  const problem = refusal(out, against);
  if (problem) { console.error(problem); return 2; }
  const env = { ...process.env, JOURNEY_OUT: out }, config = 'playwright.journeys.config.ts';
  const name = positionals[0].replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const run = (args, stdio = 'inherit') => spawnSync('pnpm', ['exec', ...args], { env, stdio, encoding: 'utf8' });
  const made = run(['bddgen', '-c', config]);
  if (made.status) return made.status;
  const test = ['playwright', 'test', '-c', config, '--workers=1', '--retries=0', '--grep', name];
  const picked = [...new Set([...run([...test, '--list'], 'pipe').stdout.matchAll(/^\s*\[(?:computer|phone)\] › (.+)$/gm)].map(one => one[1]))];
  if (picked.length !== 1) {
    console.error(picked.length ? `This picks ${picked.length} scenarios. Name one:\n${picked.join('\n')}` : 'No scenario has this name or tag.');
    return 2;
  }
  for (const size of sizes) rmSync(join(out, size), { recursive: true, force: true });
  const { status } = run(test);
  if (status) return status;
  const executablePath = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE, browser = await chromium.launch(executablePath ? { executablePath } : {});
  for (const size of sizes.filter(one => existsSync(join(out, one, 'screens.md')))) {
    await draw(browser, join(out, size));
    if (against && existsSync(join(against, size, 'screens.md'))) await draw(browser, join(out, size), join(against, size));
  }
  await browser.close();
  console.log(`Written to ${out}`);
  if (!against) return 0;
  let different = 0;
  for (const size of sizes) {
    const [before, after] = [against, out].map(folder => join(folder, size, 'screens.md'));
    if (!existsSync(before) && !existsSync(after)) continue;
    if (!existsSync(before) || !existsSync(after)) { console.log(`${size}: only in ${existsSync(before) ? against : out}`); different++; continue; }
    const found = differences(readFileSync(before, 'utf8'), readFileSync(after, 'utf8'));
    console.log(found.length ? `\n${size}: different\n${found.join('\n')}` : `${size}: the same`);
    different += found.length;
  }
  return different ? 1 : 0;
}

if (import.meta.main) process.exitCode = await main();

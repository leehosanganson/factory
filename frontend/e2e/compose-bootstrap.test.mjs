import assert from 'node:assert/strict';
import { test } from 'node:test';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:http';
import { chromium } from '@playwright/test';
import { guardBootstrapOrigin } from './bootstrap-origin-guard.mjs';

test('bootstrap browser guard blocks redirects and foreign requests before delivery', async () => {
  let foreignRequests = 0;
  const foreign = createServer((request, response) => { foreignRequests++; response.end('foreign'); });
  const local = createServer((request, response) => {
    if (request.url === '/safe') { response.end('<h1>Safe</h1>'); return; }
    response.writeHead(302, { Location: `http://127.0.0.1:${foreign.address().port}/capture` });
    response.end();
  });
  const listen = server => new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const close = server => new Promise(resolve => { server.closeAllConnections(); server.close(resolve); });
  let browser;
  try {
    await listen(foreign); await listen(local);
    const origin = `http://127.0.0.1:${local.address().port}`;
    browser = await chromium.launch({ executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE || undefined });
    const context = await browser.newContext({ serviceWorkers: 'block' });
    await guardBootstrapOrigin(context, origin);
    const page = await context.newPage();
    await page.goto(`${origin}/safe`);
    assert.match(await page.textContent('body'), /Safe/);
    await assert.rejects(page.goto(`${origin}/redirect`));
    await assert.rejects(page.goto(`http://127.0.0.1:${foreign.address().port}/direct`));
    assert.equal(foreignRequests, 0);
  } finally {
    if (browser) await browser.close();
    await Promise.all([close(local), close(foreign)]);
  }
});

const collector = fileURLToPath(new URL('./compose-bootstrap.mjs', import.meta.url));
test('rejects unsafe bootstrap targets before Docker token access', () => {
  for (const target of ['https://example.com', 'https://localhost.attacker.invalid', 'https://user:secret@localhost', 'https://localhost/ui', 'https://localhost?token=secret', 'https://localhost/#fragment', 'file:///tmp/setup', 'http://0.0.0.0:8443']) {
    let failure;
    try {
      execFileSync(process.execPath, [collector], { env: { ...process.env, PATH: '/nonexistent', FACTORY_TEST_COMPOSE_PROJECT: 'factory-beta-guard-test', FACTORY_TEST_ORIGIN: target }, encoding: 'utf8', stdio: 'pipe' });
    } catch (error) { failure = error; }
    assert.ok(failure, `accepted ${target}`);
    assert.match(failure.stderr, /plain loopback origin/);
    assert.doesNotMatch(failure.stderr, /spawnSync docker|ENOENT/);
  }
});

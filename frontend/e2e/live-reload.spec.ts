import { test, expect } from '@playwright/test';
import { readFile, mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { execFileSync } from 'node:child_process';
import { createServer } from 'vite';

test('development UI proxies login and receives source reload events', async ({ page }) => {
  const runtime = JSON.parse(await readFile(test.info().config.metadata.dashboardRuntimeFile, 'utf8'));
  const scratch = await mkdtemp(join(tmpdir(), 'factory-ui-reload-'));
  execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-keyout', join(scratch, 'key.pem'), '-out', join(scratch, 'cert.pem'), '-days', '1', '-subj', '/CN=localhost'], { stdio: 'ignore' });
  const { devOptions } = await import('../dev-server.mjs');
  const options = devOptions({ FACTORY_UI_BACKEND: runtime.url, FACTORY_UI_TLS_CERT: join(scratch, 'cert.pem'), FACTORY_UI_TLS_KEY: join(scratch, 'key.pem') });
  // The isolated fixture certificate is self-signed; this exception exists only in this test.
  const proxy = options.proxy!['^/ui/(login|logout|session|api)(/|\\?|$)'];
  if (typeof proxy !== 'string') proxy.secure = false;
  const server = await createServer({ configFile: false, root: resolve(import.meta.dirname, '..'), server: { ...options, port: 0, strictPort: false } });
  try {
    await server.listen();
    const address = server.httpServer!.address();
    if (!address || typeof address === 'string') throw new Error('missing dev listener');
    await page.goto(`https://127.0.0.1:${address.port}/ui`);
    await page.getByLabel('Access token', { exact: true }).fill(runtime.submitterToken);
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Threads', exact: true })).toBeVisible();
    const navigation = page.waitForEvent('load');
    server.watcher.emit('change', resolve(import.meta.dirname, '../src/main.tsx'));
    await navigation;
    await expect(page.getByRole('heading', { name: 'Threads', exact: true })).toBeVisible();
  } finally {
    await server.close();
    await rm(scratch, { recursive: true, force: true });
  }
});

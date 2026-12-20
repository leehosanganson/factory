// Run from desktop/ under Xvfb with the path to the built Linux binary.
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

async function fixture(cookie) {
  const server = createServer((req, res) => {
    if (req.url === '/ui/') {
      server.cookie = req.headers.cookie;
      res.writeHead(302, {
        Location: '/dashboard',
        'Set-Cookie': `session=${cookie}; Path=/; Max-Age=600; HttpOnly`,
      }).end();
    } else if (req.url === '/dashboard') {
      res.writeHead(200, { 'Content-Type': 'text/html' }).end(`<!doctype html>
        <script>
          const bridge = ['__TAURI__', '__TAURI_INTERNALS__', 'ipc'].some(key => key in window);
          fetch(bridge ? '/exposed' : '/isolated').then(() => {
            if (${Boolean(server.failNext)}) setTimeout(() => location.assign('/offline'), 250);
          });
        </script>`);
    } else if (req.url === '/offline') {
      server.failNext = false;
      res.writeHead(503).end();
    } else {
      res.end();
      if (req.url === '/isolated' || req.url === '/exposed') server.emit('result', req.url, req.headers.cookie);
    }
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  server.origin = `http://127.0.0.1:${server.address().port}`;
  return server;
}

const home = mkdtempSync(join(tmpdir(), 'factory-desktop-'));
const config = join(home, 'com.leehosanganson.factory.desktop');
mkdirSync(config);

async function launch(server, expected, cookie) {
  const app = spawn(process.argv[2], [], {
    env: { ...process.env, XDG_CONFIG_HOME: home, XDG_DATA_HOME: home, XDG_CACHE_HOME: home },
    stdio: 'inherit',
  });
  const exit = once(app, 'exit');
  try {
    const signal = AbortSignal.timeout(30000);
    const loads = server.failNext ? 2 : 1;
    for (let i = 0; i < loads; i++) {
      const [result, sent] = await Promise.race([once(server, 'result', { signal }), exit]);
      assert.equal(result, '/isolated');
      assert.equal(server.cookie, expected);
      assert.equal(sent, `session=${cookie}`);
    }
  } finally {
    app.kill();
    await exit;
  }
}

const a = await fixture('a');
const b = await fixture('b');
try {
  writeFileSync(join(config, 'server'), a.origin);
  await launch(a, undefined, 'a');
  console.log('Migrated server A, followed a same-origin redirect without a native bridge');
  const file = join(config, 'servers.json');
  const entries = JSON.parse(readFileSync(file, 'utf8'));
  assert.equal(entries[0].origin, a.origin);
  entries.unshift({ origin: b.origin, name: 'B', last_used: Date.now() });
  writeFileSync(file, JSON.stringify(entries));
  await launch(b, undefined, 'b');
  console.log('Server B on the same host did not receive A’s cookie');
  writeFileSync(file, JSON.stringify(entries.reverse()));
  a.failNext = true;
  await launch(a, 'session=a', 'a');
  assert.equal(a.failNext, false);
  console.log('Server A kept its own cookie after restart and recovered from a later HTTP 503');
} finally {
  a.close();
  b.close();
  rmSync(home, { recursive: true, force: true });
}

// Run from desktop/ under Xvfb with the path to the built Linux binary.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { setTimeout as delay } from 'node:timers/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const token = 'test_factory_invitation'.padEnd(43, '0');

async function fixture(cookie) {
  const server = createServer((req, res) => {
    if (req.url === '/ui/api/v1/notifications?limit=100') {
      server.polls++;
      const notifications = [{ id: 1, thread_id: 'old', status: 'done' }];
      if (server.polls > 1) notifications.unshift({ id: 2, thread_id: 't-42', status: 'needs_answer' });
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ notifications }));
      server.emit('poll', req.headers.cookie);
    } else if (req.url === '/ui/' && server.polls) {
      res.writeHead(200, { 'Content-Type': 'text/html' }).end(`<!doctype html>
        <script>if (location.hash === '#request/t-42') fetch('/opened')</script>`);
    } else if (req.url === '/opened') {
      res.end();
      server.emit('opened', req.headers.cookie);
    } else if (req.url === '/ui/invite') {
      server.invites++;
      res.writeHead(200, { 'Content-Type': 'text/html' }).end(`<!doctype html>
        <script>fetch(location.hash === '#' + 'test_factory_invitation'.padEnd(43, '0') ? '/accepted' : '/missing')</script>`);
    } else if (req.url === '/ui/') {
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
      if (req.url === '/accepted' || req.url === '/missing') server.emit('invite', req.url, req.headers.cookie);
      if (req.url === '/isolated' || req.url === '/exposed') server.emit('result', req.url, req.headers.cookie);
    }
  });
  server.invites = 0;
  server.polls = 0;
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  server.origin = `http://127.0.0.1:${server.address().port}`;
  return server;
}

const home = mkdtempSync(join(tmpdir(), 'factory-desktop-'));
const config = join(home, 'com.leehosanganson.factory.desktop');
mkdirSync(config);

function start(args = []) {
  return spawn(process.argv[2], args, {
    env: { ...process.env, XDG_CONFIG_HOME: home, XDG_DATA_HOME: home, XDG_CACHE_HOME: home },
    stdio: 'inherit',
  });
}

function checkStorage() {
  for (const entry of readdirSync(home, { recursive: true, withFileTypes: true })) {
    if (entry.isFile()) {
      const contents = readFileSync(join(entry.parentPath, entry.name));
      assert.equal(contents.includes(token), false, 'Invitation found in app storage');
    }
  }
}

async function invitations(a, b) {
  const args = server => [`factory://invite?server=${encodeURIComponent(server.origin)}#${token}`];
  const app = start(args(b));
  const exit = once(app, 'exit');
  const signal = AbortSignal.timeout(60000);
  const focus = () => execFileSync('xdotool', ['search', '--sync', '--onlyvisible', '--name', '^Factory Desktop$', 'windowfocus', 'sleep', '1'], { timeout: 10000 });
  async function deliver(server) {
    const second = start(args(server));
    try {
      const [code] = await once(second, 'exit', { signal });
      assert.equal(code, 0);
    } finally {
      second.kill();
    }
  }
  try {
    for (const server of [b, a]) {
      if (server === a) await deliver(a);
      const result = once(server, 'invite', { signal });
      focus();
      assert.equal(server.invites, 0);
      execFileSync('xdotool', ['key', 'Tab', 'Return']);
      const [path, cookie] = await Promise.race([result, exit]);
      assert.equal(path, '/accepted');
      assert.equal(cookie, server === a ? 'session=a' : 'session=b');
      assert.equal(JSON.parse(readFileSync(join(config, 'servers.json'), 'utf8'))[0].origin, server.origin);
    }
    // Open a confirmation just as a warm link replaces it. Either the first link
    // opens or it is stale; the newer confirmation must follow, not an error.
    await deliver(b);
    focus();
    const result = once(a, 'invite', { signal });
    await deliver(a);
    execFileSync('xdotool', ['key', 'Tab', 'Return']);
    if (!await Promise.race([result.then(() => true), delay(3000, false)])) {
      focus();
      execFileSync('xdotool', ['key', 'Tab', 'Return']);
    }
    const [path, cookie] = await Promise.race([result, exit]);
    assert.equal(path, '/accepted');
    assert.equal(cookie, 'session=a');
  } finally {
    app.kill();
    await exit;
  }
}

async function notifications(server) {
  const wm = spawn('openbox', ['--sm-disable'], { stdio: 'inherit' });
  const conf = join(home, 'dunstrc');
  writeFileSync(conf, '[global]\nforce_xwayland = true\n');
  const daemon = spawn('dunst', ['-config', conf], { stdio: 'inherit' });
  const visible = ['search', '--onlyvisible', '--name', 'development, unencrypted'];
  const app = start(['--autostart']);
  const exit = once(app, 'exit');
  const signal = AbortSignal.timeout(45000);
  try {
    const [cookie] = await Promise.race([once(server, 'poll', { signal }), exit]);
    assert.equal(cookie, 'session=a');
    assert.throws(() => execFileSync('xdotool', visible));
    assert.throws(() => execFileSync('xdotool', ['search', '--onlyvisible', '--name', '^Factory Desktop$']));
    const second = start();
    try {
      assert.deepEqual(await once(second, 'exit', { signal }), [0, null]);
    } finally {
      second.kill();
    }
    execFileSync('xdotool', ['search', '--sync', ...visible.slice(1)], { timeout: 5000 });
    execFileSync('wmctrl', ['-c', 'development, unencrypted']);
    const count = () => Number(execFileSync('dunstctl', ['count', 'displayed']));
    await delay(1000);
    assert.equal(count(), 0, 'Old inbox entries should not trigger alerts');
    await once(server, 'poll', { signal });
    assert.throws(() => execFileSync('xdotool', visible));
    while (!count()) await delay(200, undefined, { signal });
    assert.equal(count(), 1);
    assert.equal(server.polls, 2, 'Delivery must not wait for a third poll');
    if (process.env.NOTIFICATION_SHOT) execFileSync('import', ['-window', 'root', process.env.NOTIFICATION_SHOT]);
    const opened = once(server, 'opened', { signal });
    execFileSync('dunstctl', ['action']);
    assert.deepEqual(await Promise.race([opened, exit]), ['session=a']);
    execFileSync('xdotool', visible);
  } finally {
    app.kill();
    daemon.kill();
    wm.kill();
    await exit;
  }
}

async function launch(server, expected, cookie) {
  const app = start();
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
  await invitations(a, b);
  console.log('Cold, warm and racing invitations waited for confirmation and opened in their own profiles');
  assert.equal(a.polls + b.polls, 0);
  if (process.env.TEST_NOTIFICATIONS) {
    const saved = JSON.parse(readFileSync(file, 'utf8'));
    saved[0].notifications = true;
    writeFileSync(file, JSON.stringify(saved));
    await notifications(a);
    console.log('Hidden dashboard delivered a native alert and its action opened the right request');
  }
  checkStorage();
} finally {
  a.close();
  b.close();
  rmSync(home, { recursive: true, force: true });
}

// Run from desktop/ under Xvfb with the path to the built Linux binary.
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const server = createServer((req, res) => {
  if (req.url === '/ui/') {
    res.writeHead(302, { Location: '/dashboard' }).end();
  } else if (req.url === '/dashboard') {
    res.writeHead(200, { 'Content-Type': 'text/html' }).end(`<!doctype html>
      <script>
        const bridge = ['__TAURI__', '__TAURI_INTERNALS__', 'ipc'].some(key => key in window);
        fetch(bridge ? '/exposed' : '/isolated');
      </script>`);
  } else {
    res.end();
    if (req.url === '/isolated' || req.url === '/exposed') server.emit('result', req.url);
  }
});
server.listen(0, '127.0.0.1');
await once(server, 'listening');
const home = mkdtempSync(join(tmpdir(), 'factory-desktop-'));
const config = join(home, 'com.leehosanganson.factory.desktop');
mkdirSync(config);
writeFileSync(join(config, 'server'), `http://127.0.0.1:${server.address().port}`);
const app = spawn(process.argv[2], [], {
  env: { ...process.env, XDG_CONFIG_HOME: home },
  stdio: 'inherit',
});
try {
  const [result] = await Promise.race([
    once(server, 'result', { signal: AbortSignal.timeout(30000) }),
    once(app, 'exit'),
  ]);
  if (result !== '/isolated') throw new Error(`Unexpected desktop result: ${result}`);
  console.log('Loaded /ui/ and followed a same-origin redirect without a native bridge');
} finally {
  app.kill();
  server.close();
  rmSync(home, { recursive: true, force: true });
}

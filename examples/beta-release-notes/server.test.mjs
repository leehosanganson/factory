import assert from 'node:assert/strict';
import { once } from 'node:events';
import { request } from 'node:http';
import test from 'node:test';
import { createServer } from './server.mjs';

function readResponse(port, path, method = 'GET') {
  return new Promise((resolve, reject) => {
    const req = request({ hostname: '127.0.0.1', port, path, method, agent: false }, (response) => {
      response.setEncoding('utf8');
      let body = '';
      response.on('data', (chunk) => { body += chunk; });
      response.on('end', () => resolve({ status: response.statusCode, headers: response.headers, body }));
      response.on('error', reject);
    });
    req.on('error', reject);
    req.end();
  });
}

test('preview serves only its two GET routes over loopback HTTP', async (t) => {
  const server = createServer();
  assert.equal(server.listening, false);
  t.after(() => new Promise((resolve, reject) => {
    server.close((error) => error ? reject(error) : resolve());
  }));
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const { port } = server.address();

  await t.test('root serves the release-notes form', async () => {
    const response = await readResponse(port, '/');
    assert.equal(response.status, 200);
    assert.match(response.headers['content-type'], /^text\/html/);
    assert.match(response.body, /<form/);
    assert.match(response.body, /Release notes/);
    assert.match(response.body, /textContent/);
    assert.doesNotMatch(response.body, /innerHTML/);
  });

  await t.test('health returns the exact JSON status', async () => {
    const response = await readResponse(port, '/healthz');
    assert.equal(response.status, 200);
    assert.match(response.headers['content-type'], /^application\/json/);
    assert.equal(response.body, '{"status":"ok"}');
  });

  await t.test('missing routes and non-GET requests return 404', async () => {
    for (const [path, method] of [
      ['/missing', 'GET'], ['/server.mjs', 'GET'], ['/?query=1', 'GET'],
      ['/', 'POST'], ['/healthz', 'POST'], ['/', 'HEAD'],
    ]) {
      const response = await readResponse(port, path, method);
      assert.equal(response.status, 404, `${method} ${path}`);
    }
  });
});

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { devOptions } from './dev-server.mjs';

test('dev server stays loopback and proxies only browser endpoints', () => {
  const options = devOptions({ FACTORY_UI_BACKEND: 'https://localhost:19444' }, () => Buffer.from('certificate'));
  assert.equal(options.host, '127.0.0.1');
  assert.equal(options.strictPort, true);
  assert.equal(options.proxy['^/ui/(login|logout|session|api)(/|\\?|$)'].changeOrigin, false);
  assert.equal(options.proxy['^/ui/(login|logout|session|api)(/|\\?|$)'].secure, true);
  assert.ok(options.https);
});

test('reject remote targets and missing certificates', () => {
  for (const target of ['https://example.com', 'http://0.0.0.0:8080', 'http://user:secret@localhost:8080', 'http://localhost:8080/path']) {
    assert.throws(() => devOptions({ FACTORY_UI_BACKEND: target }, () => Buffer.from('cert')));
  }
  assert.throws(() => devOptions({}, () => { throw new Error('missing certificate'); }));
});

import { readFileSync } from 'node:fs';

export function devOptions(env = process.env, read = readFileSync) {
  if (env.FACTORY_UI_CONTAINER === '1') {
    return { host: '127.0.0.1', port: 5173, strictPort: true, hmr: { protocol: 'wss', clientPort: Number(env.FACTORY_UI_PORT || 8443) } };
  }
  const target = new URL(env.FACTORY_UI_BACKEND || 'http://127.0.0.1:8080');
  if (!['http:', 'https:'].includes(target.protocol) || !['localhost', '127.0.0.1', '[::1]'].includes(target.hostname) || target.username || target.password || target.pathname !== '/' || target.search || target.hash) {
    throw new Error('FACTORY_UI_BACKEND must be a loopback HTTP(S) origin without credentials.');
  }
  const cert = read(env.FACTORY_UI_TLS_CERT || '../.local/ui-dev/cert.pem');
  const key = read(env.FACTORY_UI_TLS_KEY || '../.local/ui-dev/key.pem');
  return {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
    https: { cert, key },
    proxy: {
      '^/ui/(login|logout|session|api)(/|\\?|$)': {
        target: target.origin,
        changeOrigin: false,
        secure: true,
      },
    },
  };
}

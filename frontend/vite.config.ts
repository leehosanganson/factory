import { createLogger, defineConfig } from 'vite';
import { fileURLToPath } from 'node:url';
import process from 'node:process';
import { devOptions } from './dev-server.mjs';

// A CSS syntax error is only a warning to the minifier, but it silently moves every
// later rule into the wrong block, so the build fails on it instead.
const logger = createLogger();
const warn = logger.warn.bind(logger);
logger.warn = (message, options) => {
  if (message.includes('[css-syntax-error]')) throw new Error(`CSS syntax error in the dashboard styles:\n${message}`);
  warn(message, options);
};

export default defineConfig(({ command }) => ({
  customLogger: logger,
  base: command === 'serve' ? '/' : '/ui/assets/',
  ...(command === 'serve' ? { server: devOptions() } : {}),
  build: {
    modulePreload: { polyfill: false },
    outDir: process.env.FACTORY_ASSET_OUT_DIR || fileURLToPath(new URL('../internal/web/assets', import.meta.url)),
    emptyOutDir: true,
    sourcemap: false,
    manifest: false,
    rollupOptions: {
      output: {
        minifyInternalExports: false,
        compact: true,
        entryFileNames: 'dashboard.js',
        chunkFileNames: 'chunk-[hash].js',
        assetFileNames: (asset) => asset.name?.endsWith('.css') ? 'dashboard.css' : '[name][extname]',
      },
    },
  },
}));

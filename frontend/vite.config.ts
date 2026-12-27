import { createLogger, defineConfig } from 'vite';
import { existsSync, readdirSync, rmSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import process from 'node:process';
import { phoneLayout, wideLayout } from './src/layout';
import { devOptions } from './dev-server.mjs';

// A CSS syntax error is only a warning to the minifier, but it silently moves every
// later rule into the wrong block, so the build fails on it instead.
const logger = createLogger();
const warn = logger.warn.bind(logger);
logger.warn = (message, options) => {
  if (message.includes('[css-syntax-error]')) throw new Error(`CSS syntax error in the dashboard styles:\n${message}`);
  warn(message, options);
};

const outDir = process.env.FACTORY_ASSET_OUT_DIR || fileURLToPath(new URL('../internal/web/assets', import.meta.url));

// Vite's own emptyOutDir would also delete the README.md that Git tracks in the output folder.
const emptyOutDir = {
  name: 'empty-out-dir',
  apply: 'build' as const,
  buildStart() {
    if (!existsSync(outDir)) return;
    for (const name of readdirSync(outDir)) if (name !== 'README.md') rmSync(resolve(outDir, name), { recursive: true });
  },
};

export default defineConfig(({ command }) => ({
  customLogger: logger,
  plugins: [emptyOutDir],
  css: {
    postcss: {
      plugins: [{
        postcssPlugin: 'factory-layout',
        AtRule: {
          media(rule) {
            rule.params = rule.params.replaceAll('(--phone)', phoneLayout).replaceAll('(--wide)', wideLayout);
          },
        },
      }],
    },
  },
  base: command === 'serve' ? '/' : '/ui/assets/',
  ...(command === 'serve' ? { server: devOptions() } : {}),
  build: {
    modulePreload: { polyfill: false },
    outDir,
    emptyOutDir: false,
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

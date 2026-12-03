import { defineConfig } from 'vite';
import { fileURLToPath } from 'node:url';
import process from 'node:process';
import { devOptions } from './dev-server.mjs';

export default defineConfig(({ command }) => ({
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

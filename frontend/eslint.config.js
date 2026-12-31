import js from '@eslint/js';
import reactHooks from 'eslint-plugin-react-hooks';
import globals from 'globals';
import { defineConfig } from 'eslint/config';
// package.json aliases TypeScript 6 as "typescript" for typescript-eslint (and import-rules.mjs) alongside tsc 7 ("@typescript/native"); drop it once typescript-eslint supports TypeScript 7.
import tseslint from 'typescript-eslint';

export default defineConfig(
  // Build output and Playwright reports; the dashboard bundle itself is written outside frontend/.
  { ignores: ['node_modules/', 'test-results/', 'playwright-report/', 'e2e/report/', 'journeys/.generated/'] },
  js.configs.recommended,
  tseslint.configs.recommended,
  {
    rules: {
      '@typescript-eslint/no-unused-vars': ['error', { ignoreRestSiblings: true }],
    },
  },
  {
    files: ['src/**/*.{ts,tsx}'],
    plugins: { 'react-hooks': reactHooks },
    rules: {
      'react-hooks/rules-of-hooks': 'error',
      'react-hooks/exhaustive-deps': 'error',
    },
  },
  { files: ['public/sw.js'], languageOptions: { globals: globals.serviceworker } },
  { files: ['public/offline.js'], languageOptions: { globals: globals.browser } },
  { files: ['*.{js,mjs,ts}', 'unit/**/*.ts', 'e2e/**/*.{ts,mjs}', 'journeys/**/*.ts'], languageOptions: { globals: globals.node } },
);

import { defineConfig } from '@playwright/test';
import base from './playwright.config.js';

// Takes the pictures of the README again; no test suite runs it. See docs/development/design-tools.md.
export default defineConfig({ ...base, testDir: './media', timeout: 180_000, retries: 0 });

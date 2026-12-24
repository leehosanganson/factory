import AxeBuilder from '@axe-core/playwright';
import { expect, test } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectNoHorizontalScroll, settle } from './notebook-screens.js';
import type { LiveMock } from './live-mock.js';
import type { User } from '../src/live/contract.js';

// Setup for the page editor's writing tools: one notebook with a few pages, opened live against a mock server or
// saved by hand, and shots of the screen.
export const title = '# Renovation plan\n\n';
export type Entry = { file: string; title: string };
export const otherPages: Entry[] = [{ file: 'budget.md', title: 'Budget' }, { file: 'paint-colours.md', title: 'Paint colours' }];
export const agents = [{ name: 'claude', label: 'Claude Code', ready: true }, { name: 'codex', label: 'Codex', ready: true }];
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
const info = (entry: Entry, content: string) => ({ ...entry, hash: sha(content), size: Buffer.byteLength(content), updated_at: '2026-12-10T09:00:00Z' });

export type Notebook = { lists: number; saves: string[]; pages: Entry[] };

// openEditor signs in and opens the Renovation plan page with this body, live when a mock is given.
export async function openEditor(page: Page, body: string, mock: LiveMock | null = null, user?: User): Promise<{ editor: Locator; notebook: Notebook }> {
  const runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  const text = title + body;
  const plan = { file: 'plan.md', title: 'Renovation plan' };
  const notebook: Notebook = { lists: 0, saves: [], pages: [plan, ...otherPages] };
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...(await response.json()), agents, execution_ready: true } });
    });
  }
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') {
      notebook.lists++;
      return route.fulfill({ json: { pages: notebook.pages.map((entry) => info(entry, text)), truncated: false, skipped: [] } });
    }
    if (path.includes('/live')) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
    if (route.request().method() === 'PUT') {
      const { content } = route.request().postDataJSON() as { content: string };
      notebook.saves.push(content);
      return route.fulfill({ json: { page: info(plan, content) } });
    }
    const other = otherPages.find((entry) => path === `/house-plan/pages/${entry.file}`);
    if (other) return route.fulfill({ json: { page: info(other, `# ${other.title}\n`), content: `# ${other.title}\n` } });
    return route.fulfill({ json: { page: info(plan, text), content: text } });
  });
  if (mock) await mock.attach(page, 'house-plan', 'plan.md', user);
  await page.goto(`${runtime.url}#notebook/house-plan/plan.md`);
  const token = page.getByLabel('Access token');
  const editor = page.getByLabel('Page text');
  await expect(token.or(editor)).toBeVisible();
  if (await token.isVisible()) {
    await token.fill(runtime.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
  }
  await expect(editor).toBeVisible();
  return { editor, notebook };
}

// at is where words start in text; the editor shows a page without its hidden title.
export function at(text: string, words: string) {
  const found = text.indexOf(words);
  if (found < 0) throw new Error(`"${words}" is not in the text`);
  return found;
}

// insertStep is a change that puts insert at position of a text length long.
export function insertStep(length: number, position: number, insert: string) {
  return [...(position ? [position] : []), [0, ...insert.split('\n')], ...(length - position ? [length - position] : [])] as Parameters<LiveMock['remote']>[0];
}

// shoot checks the screen with axe and saves it, in light and dark, at the desktop and phone widths, for review.
export async function shoot(page: Page, name: string, ready?: () => Promise<void>) {
  const dir = resolve(process.cwd(), '..', '.local', 'editor-ui');
  mkdirSync(dir, { recursive: true });
  for (const size of [{ width: 1440, height: 900 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(size);
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
      await settle(page);
      await ready?.();
      await expectNoHorizontalScroll(page);
      const found = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
      expect(found.violations.map((violation) => [violation.id, violation.nodes.map((node) => node.failureSummary)])).toEqual([]);
      await page.screenshot({ path: `${dir}/${name}-${size.width}-${colorScheme}.png`, animations: 'disabled' });
    }
  }
}

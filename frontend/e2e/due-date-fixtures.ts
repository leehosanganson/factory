import { reopen } from './fixture.js';
import { expect } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { TestInfo } from '@playwright/test';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A request's due date is a calendar day. These helpers mock the board, request and due-date routes; the sign-in is the real runtime.
// The mock keeps each request's due date between polls, so a saved date stays on the card as it would on the server.
export type DueRow = {
  id: string;
  title: string;
  status: string;
  completed_at?: string;
  mine: boolean;
  created_at: string;
  updated_at: string;
  project?: string;
  owner?: string;
  owner_name?: string;
  owner_mine?: boolean;
  start_date?: string;
  due_date?: string;
};
const created = '2026-01-01T12:00:00Z';
const stamp = { created_at: created, updated_at: created, project: 'fixture' };

// dayFrom returns the calendar day offset from today on this clock, as YYYY-MM-DD, the form the server stores.
export function dayFrom(offset: number): string {
  const date = new Date();
  date.setDate(date.getDate() + offset);
  const month = String(date.getMonth() + 1).padStart(2, '0');
  const day = String(date.getDate()).padStart(2, '0');
  return `${date.getFullYear()}-${month}-${day}`;
}

// dayWords is the card wording for a day, in the browser fixture’s en-US locale.
export function dayWords(day: string): string {
  const [year, month, date] = day.split('-').map(Number);
  const value = new Date(year, month - 1, date);
  return value.toLocaleDateString('en-US', { weekday: 'short', day: 'numeric', month: 'short' }).replace(',', '');
}

export const overdueRow: DueRow = { ...stamp, id: 'due-overdue', title: 'Late work', status: 'need_attention', mine: true, due_date: dayFrom(-3) };
export const todayRow: DueRow = { ...stamp, id: 'due-today', title: 'Today work', status: 'in_progress', mine: true, due_date: dayFrom(0) };
export const futureRow: DueRow = { ...stamp, id: 'due-future', title: 'Planned work', status: 'in_progress', mine: true, due_date: dayFrom(7) };
export const doneLateRow: DueRow = { ...stamp, id: 'due-done-late', title: 'Finished late work', status: 'done', completed_at: created, mine: true, due_date: dayFrom(-3) };
export const undatedRow: DueRow = { ...stamp, id: 'due-none', title: 'Undated work', status: 'in_progress', mine: true };
export const teammateDatedRow: DueRow = { ...stamp, id: 'due-teammate', title: 'Teammate work', status: 'in_progress', mine: false, owner: 'carol', owner_name: 'Carol Chen', owner_mine: false, due_date: dayFrom(2) };
export const mineRows = [overdueRow, todayRow, futureRow, doneLateRow, undatedRow];

export async function runtimeFixture(testInfo: TestInfo): Promise<Runtime> {
  const path = dashboardRuntimeFile(testInfo);
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

export async function signIn(page: Page, testInfo: TestInfo) {
  const fixture = await runtimeFixture(testInfo);
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await reopen(page);
}

// mockDue answers the board and request routes and records each due-date save. failSave makes saves fail.
export async function mockDue(page: Page, options: { mine?: DueRow[]; project?: DueRow[]; failSave?: boolean } = {}) {
  const mine = options.mine ?? mineRows;
  const project = options.project ?? [...mine, teammateDatedRow];
  const live = new Map<string, Partial<DueRow>>();
  const view = (row: DueRow): DueRow => ({ ...row, ...live.get(row.id) });
  const saves: { start_date?: string | null; due_date: string | null; csrf: string }[] = [];
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: mine.map(view), has_more: false } }));
  await page.route('**/ui/api/v1/threads?scope=project', (route) => route.fulfill({ json: { threads: project.map(view), has_more: false } }));
  await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people: [] } }));
  for (const row of [...mine, ...project]) {
    await page.route(`**/ui/api/v1/threads/${row.id}`, (route) => route.fulfill({ json: { thread: view(row), jobs: [], read_only: !row.mine } }));
  }
  await page.route('**/ui/api/v1/threads/*/due-date', async (route: Route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split('/')[5]);
    const body = route.request().postDataJSON() as { start_date?: string | null; due_date: string | null };
    saves.push({ start_date: body.start_date, due_date: body.due_date, csrf: route.request().headers()['x-csrf-token'] ?? '' });
    if (options.failSave) return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Failed.' } } });
    const dates = { start_date: body.start_date ?? undefined, due_date: body.due_date ?? undefined };
    live.set(id, dates);
    return route.fulfill({ json: { id, ...dates } });
  });
  return saves;
}

export const card = (page: Page, id: string) => page.locator(`[data-thread-id="${id}"]`).locator('xpath=ancestor::article[1]');

import { readFileSync } from "node:fs";
import { expect, type Page } from "@playwright/test";

// One operator account is created by 01-first-run and reused by later specs.
export const operator = { username: "e2e-operator", password: "e2e-operator-password-123" };

const runtime = process.env.E2E_RUNTIME ?? "../.local/e2e/runtime";

export function setupToken(): string {
  return readFileSync(`${runtime}/setup/setup-token`, "utf8").trim();
}

// `make e2e-tour` sets E2E_TOUR to a folder; each call then saves a
// full-page screenshot there for visual review. Otherwise it does nothing.
export async function shot(page: Page, name: string) {
  const folder = process.env.E2E_TOUR;
  if (folder) await page.screenshot({ path: `${folder}/${name}.png`, fullPage: true });
}

export async function signIn(page: Page) {
  await page.goto("/ui");
  await page.getByLabel("Username").fill(operator.username);
  await page.getByLabel(/^Password/).fill(operator.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
}

// Drafts live only in the browser tab; queueing one starts a Thread.
export async function addDraft(page: Page, task: string) {
  const drafts = page.getByRole("region", { name: "Drafts" });
  await drafts.getByLabel("Repository", { exact: true }).selectOption("local");
  await drafts.getByLabel("Task").fill(task);
  await drafts.getByRole("button", { name: "Add draft" }).click();
  return drafts.getByRole("article").filter({ hasText: task });
}

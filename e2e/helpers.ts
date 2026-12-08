import { readFileSync } from "node:fs";
import { expect, type Page } from "@playwright/test";

// One operator account is created by 01-first-run and reused by later specs.
export const operator = { username: "e2e-operator", password: "e2e-operator-password-123" };

const runtime = process.env.E2E_RUNTIME ?? "../.local/e2e/runtime";

export function setupToken(): string {
  return readFileSync(`${runtime}/setup/setup-token`, "utf8").trim();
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
  await drafts.getByLabel("Repository alias").fill("local");
  await drafts.getByLabel("Task").fill(task);
  await drafts.getByRole("button", { name: "Add draft" }).click();
  return drafts.getByRole("article").filter({ hasText: task });
}

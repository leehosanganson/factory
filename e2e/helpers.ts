import { expect, type Page } from "@playwright/test";

// One operator account is created by 01-first-run and reused by later specs.
export const operator = { username: "e2e-operator", password: "e2e-operator-password-123" };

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
  // On a phone, Sign out sits inside the Menu drawer, so the Menu button shows sign-in finished.
  await expect(page.getByRole("button", { name: "Sign out" }).or(page.getByRole("button", { name: "Menu", exact: true }))).toBeVisible();
}

// Drafts live only in the browser tab; queueing one starts a Thread.
export async function addDraft(page: Page, task: string, project = "local") {
  await page.getByRole("button", { name: "New request" }).and(page.locator("#new-request")).click();
  const dialog = page.getByRole("dialog", { name: "New request" });
  await dialog.getByLabel("Project", { exact: true }).selectOption(project);
  await dialog.getByLabel("Task").fill(task);
  await dialog.getByRole("button", { name: "Save as draft" }).click();
  if (await page.locator(".drafts-tray:not([open])").count()) await page.locator(".drafts-tray summary").click();
  const drafts = page.getByRole("region", { name: "Drafts" });
  return drafts.getByRole("article").filter({ hasText: task });
}

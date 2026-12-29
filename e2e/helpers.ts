import { expect, type Page } from "@playwright/test";

// One operator account is created by 01-first-run and reused by later specs.
export const operator = { username: "e2e-operator", password: "e2e-operator-password-123" };

// `make e2e-tour` sets E2E_TOUR to a folder; each call then saves a
// full-page screenshot there for visual review. Otherwise it does nothing.
export async function shot(page: Page, name: string) {
  const folder = process.env.E2E_TOUR;
  if (folder) await page.screenshot({ path: `${folder}/${name}.png`, fullPage: true });
}

// Sign out and the theme live in the account menu at the bottom of the sidebar.
export async function openAccount(page: Page) {
  const trigger = page.getByRole("button", { name: "Your account", exact: true });
  if ((await trigger.getAttribute("aria-expanded")) !== "true") await trigger.click();
}

export async function signIn(page: Page) {
  await page.goto("/ui");
  await page.getByLabel("Username").fill(operator.username);
  await page.getByLabel(/^Password/).fill(operator.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  // On a phone, the account menu sits inside the Menu drawer, so the More button shows sign-in finished.
  await expect(page.getByRole("button", { name: "Your account", exact: true }).or(phoneMenu(page))).toBeVisible();
}

// The phone bar's own More button. Every ticket card has a button with the same name.
export function phoneMenu(page: Page) {
  return page.getByRole("navigation", { name: "Quick navigation" }).getByRole("button", { name: "More", exact: true });
}

// Drafts live only in the browser tab; queueing one starts a Thread.
export async function addDraft(page: Page, task: string, project = "local", criteria = "") {
  await page.getByRole("button", { name: "New ticket" }).and(page.locator("#new-request")).click();
  const dialog = page.getByRole("dialog", { name: "New ticket" });
  await dialog.getByRole("button", { name: "Project", exact: true }).click();
  const label = project === "local" ? "Practice project (empty)" : project;
  await page.getByRole("option", { name: label, exact: true }).click();
  await dialog.getByLabel("Ticket title", { exact: true }).fill(task);
  if (criteria) {
    await dialog.getByRole("button", { name: "Add success criteria" }).click();
    await dialog.getByLabel("Success criteria", { exact: true }).fill(criteria);
  }
  await dialog.getByRole("button", { name: "Save draft" }).click();
  if (await page.locator(".drafts-tray:not([open])").count()) await page.locator(".drafts-tray summary").click();
  const drafts = page.getByRole("region", { name: "Drafts" });
  return drafts.getByRole("article").filter({ hasText: task });
}

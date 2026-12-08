import { expect, test, type Page } from "@playwright/test";
import { addDraft, shot, signIn } from "./helpers";

async function openHarnessSettings(page: Page) {
  await signIn(page);
  await page.getByRole("banner").getByRole("link", { name: "AI model settings" }).click();
}

// Claude Code offers its tier aliases; Pi lists e2e/pi/models.json. Either way
// the fake model answers.
const workerModel = process.env.E2E_HARNESS === "pi" ? "fake / scripted" : "anthropic / sonnet";

const readiness = (page: Page) => page.locator("main").getByRole("status");

test("before a model is set up, new work is blocked with a pointer to AI model settings", async ({ page }) => {
  await signIn(page);
  await expect(page.getByRole("heading", { name: "Worker setup required" })).toBeVisible();
  const draft = await addDraft(page, "a task written before setup");
  await expect(draft.getByRole("button", { name: "Queue" })).toBeDisabled();
  await shot(page, "04-setup-required");
});

test("a model the Worker cannot use fails with a specific reason", async ({ page }) => {
  await openHarnessSettings(page);
  await page.getByLabel("Model", { exact: true }).selectOption({ label: "Other…" });
  await page.getByLabel("Provider ID").fill("missing");
  await page.getByLabel("Model ID").fill("nothing");
  await page.getByRole("button", { name: "Save and check" }).click();

  await expect(readiness(page)).toHaveText("Connection check failed.", { timeout: 30_000 });
  await expect(page.getByText("The Worker's coding agent has no provider named missing.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Use this model for new work" })).toBeDisabled();
  await shot(page, "05-model-check-failed");
});

test("the operator picks an installed model, checks it, and uses it for new work", async ({ page }) => {
  await openHarnessSettings(page);
  await page.getByLabel("Model", { exact: true }).selectOption({ label: workerModel });
  await page.getByRole("button", { name: "Save and check" }).click();
  await expect(readiness(page)).toHaveText(/Connection validated/, { timeout: 30_000 });
  await page.getByRole("button", { name: "Use this model for new work" }).click();
  await expect(readiness(page)).toHaveText("Confirmed for new work");
  await shot(page, "06-model-confirmed");

  await page.getByRole("banner").getByRole("link", { name: /Factory/ }).click();
  await expect(page.getByRole("heading", { name: "Worker setup required" })).toHaveCount(0);
  const draft = await addDraft(page, "a task written after setup");
  await expect(draft.getByRole("button", { name: "Queue" })).toBeEnabled();
  await shot(page, "07-ready-with-draft");
});

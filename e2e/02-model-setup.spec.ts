import { expect, test, type Page } from "@playwright/test";
import { addDraft, shot, signIn } from "./helpers";

async function openAiModelSettings(page: Page) {
  await signIn(page);
  await page.getByRole("complementary", { name: "Workspace navigation" }).getByRole("link", { name: "Settings", exact: true }).click();
  await page.locator('.settings-list a[href="#users"]').click();
  await page.locator(".agents-list a").first().click();
  await page.getByRole("listitem").filter({ hasText: /^Model/ }).getByRole("link").click();
  await expect(page.getByRole("region", { name: "AI model", exact: true })).toBeVisible();
}

// Claude Code offers its tier aliases; Pi lists e2e/pi/models.json; Codex lists
// its own models under the openai provider; OpenCode lists Anthropic models. Either
// way the fake model answers.
const harness = process.env.E2E_HARNESS ?? "claude";
const keyProvider = { codex: "OpenAI", gemini: "Google" }[harness] ?? "Anthropic";
const workerModel = { pi: "scripted", codex: "gpt-6.2-sol", opencode: "claude-sonnet-5", gemini: "gemini-3.8-flash" }[harness] ?? "sonnet";

// A choice is tested at once. Its row then says "Testing" and "Failed" or "In use" after the name.
const pickWorkerModel = (page: Page) => page.getByRole("button", { name: new RegExp(`^${workerModel}( |$)`) }).first().click();

// A sandboxed agent reaches the model only through the gateway, with a key saved in the browser.
const sandboxed = process.env.E2E_SANDBOX === "1";

// Such an agent, OpenCode and Gemini CLI need a model chosen in Factory. The others run on the Worker's own settings.
const needsModel = sandboxed || harness === "opencode" || harness === "gemini";
const setUp = (page: Page) => needsModel
  ? page.getByRole("link", { name: "Set up agent", exact: true })
  : page.getByRole("button", { name: /^Use (Claude Code|Codex|Pi)$/ });

const readiness = (page: Page) => page.locator('.model-choice[aria-pressed="true"] .model-state');

test("before the agent is set up, new work is blocked and the Board offers the setup", async ({ page }) => {
  await signIn(page);
  await expect(setUp(page).first()).toBeVisible();
  const draft = await addDraft(page, "a task written before setup");
  await expect(draft.getByRole("button", { name: "Send", exact: true })).toBeDisabled();
  await shot(page, "04-setup-required");
});

test("a model the Worker cannot use fails with a specific reason and is not used", async ({ page }) => {
  test.skip(!needsModel, "This agent runs on the Worker's own settings");
  await openAiModelSettings(page);
  await page.getByRole("button", { name: "Type a model", exact: true }).click();
  await page.getByLabel("AI service", { exact: true }).fill("anthropci");
  await page.getByLabel("Model name", { exact: true }).fill("gpt-4o");
  await page.getByRole("button", { name: "Save and test", exact: true }).click();
  await expect(readiness(page)).toHaveText("Failed", { timeout: 30_000 });
  await expect(page.locator("#root").getByText("Unknown AI service.", { exact: false })).toBeVisible();
  await expect(page.getByText("In use", { exact: true })).toHaveCount(0);
  await shot(page, "05b-model-check-failed");
});

// The fake model accepts only the Worker's own key, "fake-key". A different key
// saved in the browser must reach the agent and replace it, so the test fails.
test("an API key saved in the browser reaches the Worker and can be removed", async ({ page }) => {
  test.skip(!sandboxed, "This agent uses the Worker's own login");
  test.skip(harness === "pi", "Pi does not use keys saved in the browser yet");
  await openAiModelSettings(page);
  await pickWorkerModel(page);
  // The page asks for a key only after a test without one.
  const key = page.getByLabel(`API key for ${keyProvider}`);
  await key.fill("sk-e2e-not-the-fake-key", { timeout: 30_000 });
  await page.getByRole("button", { name: "Save and test", exact: true }).click();
  await expect(page.locator("#root").getByText(/rejected the login or key/)).toBeVisible({ timeout: 30_000 });
  await expect(readiness(page)).toHaveText("Failed");
  await expect(page.locator("#root").getByText(/^Key saved \D+ \d+$/)).toBeVisible();
  await expect(key).toHaveCount(0);
  await shot(page, "14-api-key-saved");

  await page.getByRole("button", { name: "Remove saved key" }).click();
  await page.getByRole("button", { name: "Remove", exact: true }).click();
  await expect(page.locator("#root").getByText(`Add an API key for ${keyProvider}.`)).toBeVisible({ timeout: 30_000 });
  await expect(key).toHaveValue("");
});

test("one press tests the agent and uses it for new work", async ({ page }) => {
  if (needsModel) {
    await openAiModelSettings(page);
    await pickWorkerModel(page);
    if (sandboxed) {
      await page.getByLabel(`API key for ${keyProvider}`).fill("fake-key", { timeout: 30_000 });
      await page.getByRole("button", { name: "Save and test", exact: true }).click();
    }
    await expect(readiness(page)).toHaveText("In use", { timeout: 30_000 });
  } else {
    await signIn(page);
    await setUp(page).first().click();
    // The step says "Checking…" during the test and goes away when the agent is ready.
    await expect(page.locator(".setup-model")).toHaveCount(0, { timeout: 30_000 });
  }
  await shot(page, "06-model-confirmed");

  await page.getByRole("complementary", { name: "Workspace navigation" }).getByRole("link", { name: /Factory/ }).click();
  await expect(setUp(page)).toHaveCount(0);
  const draft = await addDraft(page, "a task written after setup");
  await expect(draft.getByRole("button", { name: "Send", exact: true })).toBeEnabled();
  await shot(page, "07-ready-with-draft");
});

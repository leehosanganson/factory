import { expect, test, type Page } from "@playwright/test";
import { addDraft, shot, signIn } from "./helpers";

async function openAiModelSettings(page: Page) {
  await signIn(page);
  await page.getByRole("complementary", { name: "Workspace navigation" }).getByRole("link", { name: "Settings", exact: true }).click();
  await page.locator('.settings-list a[href="#teammates"]').click();
  await page.locator(".agents-list a").first().click();
  await page.getByRole("link", { name: "Model settings", exact: true }).click();
  await expect(page.getByRole("region", { name: "AI model", exact: true })).toBeVisible();
}

// Claude Code offers its tier aliases; Pi lists e2e/pi/models.json; Codex lists
// its own models under the openai provider; OpenCode lists Anthropic models. Either
// way the fake model answers.
const harness = process.env.E2E_HARNESS ?? "claude";
const keyProvider = { codex: "OpenAI", gemini: "Google" }[harness] ?? "Anthropic";
// The Model list shows model names only once their service is chosen, so these are the names alone.
const workerModel = { pi: "scripted", codex: "gpt-6.2-sol", opencode: "claude-sonnet-5", gemini: "gemini-3.8-flash" }[harness] ?? "sonnet";
const noKeySaved = harness === "codex"
  ? "Get a key at platform.openai.com."
  : "No key. Uses the server’s own sign-in, if any.";

// An earlier test may leave a typed service saved; then the list is unfiltered and labels read "Service — model".
async function pickWorkerModel(page: Page) {
  const select = page.getByLabel("Model", { exact: true });
  await select.click();
  await page.getByRole("option", { name: new RegExp(`(^|— )${workerModel}$`) }).first().click();
}

// A sandboxed agent reaches the model only through the gateway, with a key saved in the browser.
const sandboxed = process.env.E2E_SANDBOX === "1";

// Such an agent, OpenCode and Gemini CLI need a model chosen in Factory. The others run on the Worker's own settings.
const needsModel = sandboxed || harness === "opencode" || harness === "gemini";
const setUp = (page: Page) => needsModel
  ? page.getByRole("link", { name: "Set up agent", exact: true })
  : page.getByRole("button", { name: /^Use (Claude Code|Codex|Pi)$/ });

const readiness = (page: Page) => page.getByRole("region", { name: "AI model", exact: true }).locator(".model-state");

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
  await page.getByLabel("Model", { exact: true }).click();
  await page.getByRole("option", { name: "Type a different model…" }).click();
  // The Worker's names are a select, so a typo is only possible through the Other path. The typo swaps the last two
  // letters of a service this harness lists, so the page offers the listed name before anything is saved.
  const services = page.getByLabel("AI service", { exact: true });
  const listed = (await services.locator("..").locator("select option").evaluateAll((options) => options.map((option) => (option as HTMLOptionElement).value))).filter((value) => value && value !== "other");
  expect(listed.length).toBeGreaterThan(0);
  const service = listed[0];
  const typo = `${service.slice(0, -2)}${service.slice(-1)}${service.slice(-2, -1)}`;
  await services.click();
  await page.getByRole("option", { name: "Other (type a name)" }).click();
  await page.getByLabel("Other AI service", { exact: true }).fill(typo);
  await expect(page.locator("#root").getByText(`does not list an AI service named "${typo}"`, { exact: false })).toBeVisible();
  await expect(page.locator("#root").getByText(/^Did you mean /)).toBeVisible();
  await expect(page.locator(".service-suggestion").getByRole("button", { name: /^Use / })).toBeVisible();
  await shot(page, "05-model-typo-hint");

  // Saving the typo anyway is tested, so the failure reason is plain and the model is not used.
  await page.getByLabel("Model name", { exact: true }).fill("gpt-4o");
  await page.getByRole("button", { name: "Use this model", exact: true }).click();
  await expect(readiness(page)).toHaveText(/(^|: )Failed$/, { timeout: 30_000 });
  await expect(page.locator("#root").getByText(`does not know an AI service named ${typo}.`, { exact: false })).toBeVisible();
  await expect(page.getByRole("button", { name: "Use this model for new work" })).toHaveCount(0);
  await shot(page, "05b-model-check-failed");
});

// The fake model accepts only the Worker's own key, "fake-key". A different key
// saved in the browser must reach the agent and replace it, so the test fails.
test("an API key saved in the browser reaches the Worker and can be removed", async ({ page }) => {
  test.skip(!needsModel, "This agent uses the Worker's own login");
  test.skip(harness === "pi", "Pi does not use keys saved in the browser yet");
  await openAiModelSettings(page);
  await pickWorkerModel(page);
  await page.getByLabel(`API key for ${keyProvider}`).fill("sk-e2e-not-the-fake-key");
  await page.getByRole("button", { name: "Use this model", exact: true }).click();
  await expect(readiness(page)).toHaveText(/(^|: )Failed$/, { timeout: 30_000 });
  await expect(page.locator("#root").getByText(/did not accept the helper's login or key/)).toBeVisible();
  await expect(page.locator("#root").getByText(/^Saved \D+ \d+$/)).toBeVisible();
  await expect(page.getByLabel(`API key for ${keyProvider}`)).toHaveValue("");
  await shot(page, "14-api-key-saved");

  await page.getByRole("button", { name: "Remove saved key" }).click();
  await expect(page.locator("#root").getByText(noKeySaved)).toBeVisible();
});

test("one press tests the agent and uses it for new work", async ({ page }) => {
  if (needsModel) {
    await openAiModelSettings(page);
    await pickWorkerModel(page);
    if (sandboxed) await page.getByLabel(`API key for ${keyProvider}`).fill("fake-key");
    await page.getByRole("button", { name: "Use this model", exact: true }).click();
    await expect(readiness(page)).toHaveText(/(^|: )In use$/, { timeout: 30_000 });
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

import { expect, test, type APIRequestContext } from "@playwright/test";
import { addDraft, shot, signIn } from "./helpers";

// `make e2e` runs this after Controller and Worker restart, with sign-in required.
// It talks only to the fake GitHub in e2e/fake-github, which accepts one token.
// The token and fake repository are fixed here and in e2e/compose.yaml.
const token = "e2e-fake-github-token-0123456789";
const repository = "e2e-owner/sample-app";
const project = "sample-app";
const task = 'create github-change.txt containing "hello from github e2e"';

// Playwright shares the ui container's network. `make e2e` passes the fake's address.
const fakeGitHub = `http://${process.env.E2E_GITHUB_IP || "github-fake"}:8080`;

type Inspection = {
  branches: string[];
  pull_requests: { head: string; base: string; title: string }[];
  wrong_token_requests: number;
};

async function inspectFakeGitHub(request: APIRequestContext) {
  return (await (await request.get(`${fakeGitHub}/inspect`)).json()) as Inspection;
}

test.describe("@github", () => {
  test("an operator connects GitHub, adds a repository, and a finished task opens a pull request", async ({ page }) => {
    await signIn(page);
    await page.getByRole("complementary", { name: "Workspace navigation" }).getByRole("link", { name: "Settings", exact: true }).click();
    await page.locator('.settings-list a[href="#github"]').click();

    await page.getByLabel("GitHub token").fill(token);
    await page.getByRole("button", { name: "Connect", exact: true }).click();
    await expect(page.locator("#root").getByText("Connected as e2e-fake-user.")).toBeVisible();
    // The token is sent once and never shown again, so the page must not hold it.
    expect(await page.content()).not.toContain(token);
    await shot(page, "16-github-connected");

    await page.getByLabel("Add a repository").fill(repository);
    await page.getByRole("button", { name: "Add", exact: true }).click();
    await expect(page.locator("[data-message]").filter({ hasText: `${repository} was added.` })).toBeVisible({ timeout: 60_000 });
    expect(await page.content()).not.toContain(token);

    await page.getByRole("complementary", { name: "Workspace navigation" }).getByRole("link", { name: "Board", exact: true }).click();
    const draft = await addDraft(page, task, project);
    await draft.getByRole("button", { name: "Send", exact: true }).click();
    await page.getByRole("dialog", { name: "Ticket review" }).getByRole("button", { name: "Close", exact: true }).click();

    const finished = page.getByRole("region", { name: "Ready to review" });
    await expect(finished.getByRole("article").filter({ hasText: task })).toHaveCount(1, { timeout: 120_000 });
    await finished.getByRole("button", { name: task }).click();

    const review = page.getByRole("dialog", { name: "Ticket review" });
    await expect(review.getByText("Created github-change.txt.")).toBeVisible();
    const pullRequest = review.getByRole("region", { name: "Changed" }).getByRole("link", { name: /Pull request #\d+ Open$/ });
    await expect(pullRequest).toBeVisible();
    await expect(pullRequest).toHaveAttribute("href", /^https:\/\/github\.com\/e2e-owner\/sample-app\/pull\/\d+$/);
    await shot(page, "17-github-pull-request");

    // The fake records what reached it: one pushed job branch and one pull request into main.
    const inspection = await inspectFakeGitHub(page.request);
    const branches = inspection.branches.filter((name) => name.startsWith("factory/job/"));
    expect(branches).toHaveLength(1);
    expect(inspection.pull_requests).toEqual([expect.objectContaining({ head: branches[0], base: "main" })]);
    // Every request the Controller and Worker sent carried the fake's token.
    expect(inspection.wrong_token_requests).toBe(0);
  });
});

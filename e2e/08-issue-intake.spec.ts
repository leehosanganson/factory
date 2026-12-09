import { expect, test, type APIRequestContext, type Locator } from "@playwright/test";
import { signIn } from "./helpers";

// `make e2e` runs this in the @github phase, after 06 has connected GitHub and added
// sample-app. It uses only the fake GitHub in e2e/fake-github and the fake model; no
// live GitHub or model calls.
const repository = "e2e-owner/sample-app";
const task = 'create github-issue.txt containing "hello from an issue e2e"';

// Playwright shares the ui container's network. `make e2e` passes the fake's address.
const fakeGitHub = `http://${process.env.E2E_GITHUB_IP || "github-fake"}:8080`;

type FakeIssue = { number: number; title: string; body: string; labels: { name: string }[] };

async function openLabelledIssue(request: APIRequestContext): Promise<FakeIssue> {
  const response = await request.post(`${fakeGitHub}/control/issues`, { data: { title: task, body: "", labels: ["factory"] } });
  expect(response.status()).toBe(201);
  return (await response.json()) as FakeIssue;
}

async function labelsOn(request: APIRequestContext, number: number): Promise<string[] | undefined> {
  const issues = (await (await request.get(`${fakeGitHub}/control/issues`)).json()) as FakeIssue[];
  return issues.find((item) => item.number === number)?.labels.map((label) => label.name);
}

// The tour keeps a screenshot of the intake section for review; otherwise it does nothing.
async function regionShot(locator: Locator, name: string) {
  const folder = process.env.E2E_TOUR;
  if (folder) await locator.screenshot({ path: `${folder}/${name}.png` });
}

test.describe("@github", () => {
  test("turning intake on starts a request from a labelled issue, and the trigger label is removed", async ({ page }) => {
    await signIn(page);
    await page.getByRole("banner").getByRole("link", { name: "Settings", exact: true }).click();

    const intake = page.getByRole("region", { name: "Start work from GitHub issues", exact: true });
    await expect(intake.getByRole("heading", { level: 3, name: repository })).toBeVisible();
    await intake.getByRole("switch", { name: "Turn on for this project" }).check();
    await expect(intake.getByRole("status").filter({ hasText: `Watching ${repository} for the label factory.` })).toBeVisible({ timeout: 30_000 });
    await regionShot(intake, "18-issue-intake");
    await page.setViewportSize({ width: 390, height: 844 });
    await regionShot(intake, "18-issue-intake-phone");
    await page.setViewportSize({ width: 1280, height: 900 });

    const issue = await openLabelledIssue(page.request);
    expect(await labelsOn(page.request, issue.number)).toEqual(["factory"]);

    await page.getByRole("banner").getByRole("link", { name: "Workbench", exact: true }).click();
    const finished = page.getByRole("region", { name: "Finished" });
    await expect(finished.getByRole("article").filter({ hasText: "github-issue.txt" })).toHaveCount(1, { timeout: 240_000 });

    // The label is removed only after the request was durably admitted, and the issue stays open.
    await expect.poll(() => labelsOn(page.request, issue.number), { timeout: 240_000 }).toEqual([]);
  });
});

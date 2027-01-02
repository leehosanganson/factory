import { expect, test, type APIRequestContext, type Locator, type TestInfo } from "@playwright/test";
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

// attachState records the job list and harness snapshot the dashboard reads, through the operator's session.
async function attachState(request: APIRequestContext, info: TestInfo) {
  for (const [name, path] of [["jobs.json", "/ui/api/v1/jobs"], ["harness.json", "/ui/api/v1/harness"]] as const) {
    const response = await request.get(path);
    await info.attach(name, { body: `HTTP ${response.status()}\n${await response.text()}`, contentType: "application/json" });
  }
  const listing = (await (await request.get("/ui/api/v1/jobs")).json()) as { jobs?: { id: string; status: string }[] };
  for (const job of (listing.jobs || []).filter((item) => item.status === "queued")) {
    const detail = await request.get(`/ui/api/v1/jobs/${job.id}`);
    await info.attach(`queued-job-${job.id}.json`, { body: `HTTP ${detail.status()}\n${await detail.text()}`, contentType: "application/json" });
  }
}

// The tour keeps a screenshot of the intake section for review; otherwise it does nothing.
async function regionShot(locator: Locator, name: string) {
  const folder = process.env.E2E_TOUR;
  if (folder) await locator.screenshot({ path: `${folder}/${name}.png` });
}

test.describe("@github", () => {
  test("turning intake on starts a request from a labelled issue, and the trigger label is removed", async ({ page }) => {
    // The poller checks each project every few seconds in this build, but the run that follows can take longer than the default 90 seconds.
    test.setTimeout(300_000);
    await signIn(page);
    await page.getByRole("complementary", { name: "Workspace navigation" }).getByRole("link", { name: "Settings", exact: true }).click();
    await page.locator('.settings-list a[href="#settings/issues"]').click();

    const intake = page.getByRole("region", { name: "Issue intake", exact: true });
    await expect(intake.getByRole("heading", { level: 2, name: repository })).toBeVisible();
    // The switch follows the saved state, so wait for it to flip after the save returns.
    const toggle = intake.locator(".issue-intake-project").filter({ hasText: repository }).getByRole("switch");
    await toggle.click();
    await expect(toggle).toBeChecked({ timeout: 30_000 });
    await expect(intake.locator("[data-message]").filter({ hasText: "Turned on." })).toBeVisible({ timeout: 30_000 });
    await regionShot(intake, "18-issue-intake");
    await page.setViewportSize({ width: 390, height: 844 });
    await regionShot(intake, "18-issue-intake-phone");
    await page.setViewportSize({ width: 1280, height: 900 });

    const issue = await openLabelledIssue(page.request);
    expect(await labelsOn(page.request, issue.number)).toEqual(["factory"]);

    await page.getByRole("complementary", { name: "Workspace navigation" }).getByRole("link", { name: "Board", exact: true }).click();
    const finished = page.getByRole("region", { name: "Ready to review" });
    try {
      // The card shows the start of the issue prompt, not the file name, so match the prompt's opening words.
      await expect(finished.getByRole("article").filter({ hasText: "Implement the requested work for the source issue" })).toHaveCount(1, { timeout: 240_000 });

      // The label is removed only after the request was durably admitted, and the issue stays open.
      await expect.poll(() => labelsOn(page.request, issue.number), { timeout: 240_000 }).toEqual([]);
    } catch (failure) {
      // Diagnostic only: record what the Worker and the job list say, so a stuck run can be read from the report.
      await attachState(page.request, test.info());
      throw failure;
    }
  });
});

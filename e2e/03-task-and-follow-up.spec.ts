import { expect, test } from "@playwright/test";
import { addDraft, shot, signIn } from "./helpers";

// The fake model (e2e/fake-model.mjs) answers `create FILE containing "TEXT"`
// by calling Pi's write tool, and answers "what did you create?" from the
// earlier messages in the same Thread.
const task = 'create hello.txt containing "hello from e2e"';

test("a queued draft runs on the Worker and the Thread shows the task and reply", async ({ page }) => {
  await signIn(page);
  const draft = await addDraft(page, task);
  await draft.getByRole("button", { name: "Queue" }).click();
  await shot(page, "08-queued");

  const finished = page.getByRole("region", { name: "Finished" });
  await expect(finished.getByRole("article")).toHaveCount(1, { timeout: 120_000 });
  await shot(page, "09-finished");
  // The owner sees the task's first line as the Thread's title.
  await finished.getByRole("button", { name: task }).click();

  const review = page.getByRole("region", { name: "Request review" });
  await expect(review.getByRole("heading", { level: 2, name: task })).toBeVisible();
  await expect(review.locator(".submitted-specification")).toContainText(task);
  await expect(review.getByText("Created hello.txt.")).toBeVisible();
  // The Worker records the change itself, so the owner can read it without opening git.
  const diff = review.getByRole("group", { name: "Change to hello.txt" });
  await expect(diff.locator(".diff-added")).toContainText("hello from e2e");
  // The tour's project has no GitHub connection, and the page says so.
  await expect(review.getByText("No pull request was opened, because this project is not connected to GitHub.", { exact: false })).toBeVisible();
  await shot(page, "10-thread-reply");
});

test("a follow-up in the same Thread builds on the earlier work", async ({ page }) => {
  await signIn(page);
  await page.getByRole("region", { name: "Finished" }).getByRole("article").getByRole("button").click();

  const review = page.getByRole("region", { name: "Request review" });
  // The follow-up starts in the Thread's repository.
  await expect(review.getByLabel("Follow-up project")).toHaveValue("local");
  await review.getByLabel("Follow-up task").fill("what did you create?");
  await review.getByRole("button", { name: "Send follow-up" }).click();

  await expect(review.getByText("Earlier in this Thread: Created hello.txt.")).toBeVisible({ timeout: 120_000 });
  await shot(page, "11-follow-up-reply");
  await page.setViewportSize({ width: 390, height: 844 });
  await shot(page, "12-phone-thread");
});

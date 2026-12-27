import { expect, test } from "@playwright/test";
import { addDraft, signIn } from "./helpers";

// `make e2e` restarts Controller and Worker before running these.
test.describe("@after-restart", () => {
  test("earlier Threads, tasks and replies are still there", async ({ page }) => {
    await signIn(page);
    // The run of the schedule left a finished ticket too.
    await page.getByRole("region", { name: "Ready to review" }).getByRole("article").filter({ hasText: "hello.txt" }).locator(".ticket-open").click();

    const review = page.getByRole("dialog", { name: "Ticket review" });
    // The first reply is in the discussion, which is open. Only a longer discussion folds its older messages.
    await expect(review.getByRole("list", { name: "Discussion" }).getByText("Created hello.txt.", { exact: true })).toBeVisible();
    await expect(review.getByText("Earlier in this Thread: Created hello.txt.")).toBeVisible();
  });

  test("the confirmed agent still runs new work", async ({ page }) => {
    await signIn(page);
    await expect(page.getByRole("link", { name: "Set up agent" }).or(page.getByRole("button", { name: /^Use (Claude Code|Codex|Pi)$/ }))).toHaveCount(0);
    const task = 'create after-restart.txt containing "still works"';
    const draft = await addDraft(page, task);
    await draft.getByRole("button", { name: "Send", exact: true }).click();

    const finished = page.getByRole("region", { name: "Ready to review" });
    await expect(finished.getByRole("article").filter({ hasText: task })).toHaveCount(1, { timeout: 120_000 });
  });
});

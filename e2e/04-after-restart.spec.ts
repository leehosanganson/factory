import { expect, test } from "@playwright/test";
import { addDraft, signIn } from "./helpers";

// `make e2e` restarts Controller and Worker before running these.
test.describe("@after-restart", () => {
  test("earlier Threads, tasks and replies are still there", async ({ page }) => {
    await signIn(page);
    await page.getByRole("region", { name: "Ready to review" }).getByRole("article").first().locator(".ticket-open").click();

    const review = page.getByRole("dialog", { name: "Ticket review" });
    // The first reply now sits in Details, under the folded Earlier attempts.
    await review.getByText("Details", { exact: true }).click();
    await review.getByText("Earlier attempts", { exact: true }).click();
    await expect(review.getByText("Created hello.txt.", { exact: true })).toBeVisible();
    await expect(review.getByText("Earlier in this Thread: Created hello.txt.")).toBeVisible();
  });

  test("the confirmed model still runs new work", async ({ page }) => {
    await signIn(page);
    await expect(page.getByRole("link", { name: "Choose an AI model" })).toHaveCount(0);
    const draft = await addDraft(page, 'create after-restart.txt containing "still works"');
    await draft.getByRole("button", { name: "Send", exact: true }).click();

    const finished = page.getByRole("region", { name: "Ready to review" });
    await expect(finished.getByRole("article")).toHaveCount(2, { timeout: 120_000 });
  });
});

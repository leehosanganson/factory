import { expect, test, type Page } from "@playwright/test";
import { addDraft, phoneMenu, shot, signIn } from "./helpers";

// The fake model (e2e/fake-model.mjs) answers `create FILE containing "TEXT"`
// by calling Pi's write tool, and answers "what did you create?" from the
// earlier messages in the same Thread.
const task = 'create hello.txt containing "hello from e2e"';

// The fake model also stands in for a phone alert service. Playwright cannot
// look up Compose service names, so `make e2e` passes the model's address.
const alertLink = `http://${process.env.E2E_MODEL_IP || "model"}:8080/alerts/tour`;
async function receivedAlerts(page: Page) {
  const response = await page.request.get(alertLink);
  return (await response.json()) as { title: string; body: string; click: string }[];
}

test("Notifications offers alerts in this browser", async ({ page }) => {
  await page.addInitScript(() => Object.defineProperty(Notification, 'permission', { configurable: true, value: 'granted' }));
  await signIn(page);
  await page.getByRole("link", { name: "Settings", exact: true }).click();
  await page.locator('.settings-list a[href="#settings/notifications"]').click();
  await expect(page.getByRole("region", { name: "On this device" }).getByRole("button", { name: "Turn on", exact: true })).toBeVisible();
  await shot(page, "15a-browser-notifications");
});

test("phone alerts are saved and a test alert arrives", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page);
  await phoneMenu(page).click();
  await page.getByRole("link", { name: "Settings", exact: true }).click();
  await page.locator('.settings-list a[href="#settings/notifications"]').click();
  await page.getByRole("region", { name: "On your phone" }).getByRole("button", { name: "Set up", exact: true }).click();
  await page.getByRole("button", { name: "Use a phone app instead" }).click();
  // The setup steps, as a person sees them on a phone before saving a link.
  await shot(page, "15-phone-alerts");
  await page.getByLabel("Alert link").fill(alertLink);
  await page.getByRole("button", { name: "Save and send a test" }).click();
  await expect(page.locator("#root").getByText("Saved. A test alert was sent. Check your phone or chat.")).toBeVisible();
  await expect(page.locator("#root").getByText("Phone alerts are on:", { exact: false })).toBeVisible();
  expect((await receivedAlerts(page)).map((alert) => alert.title)).toEqual(["Factory test alert"]);
});

test("a queued draft runs on the Worker and the Thread shows the task and reply", async ({ page }) => {
  await signIn(page);
  const draft = await addDraft(page, task, "local", "The file exists\nThere is a copy");
  await draft.getByRole("button", { name: "Send", exact: true }).click();
  await page.getByRole("dialog", { name: "Ticket review" }).getByRole("button", { name: "Close", exact: true }).click();
  await shot(page, "08-queued");

  const finished = page.getByRole("region", { name: "Ready to review" });
  await expect(finished.getByRole("article")).toHaveCount(1, { timeout: 120_000 });
  await shot(page, "09-finished");
  // The Controller sends the finished request to the saved alert link, with no tab needed.
  await expect.poll(async () => (await receivedAlerts(page)).map((alert) => alert.title), { timeout: 30_000 }).toContain(`"${task}" is finished`);
  // The owner sees the task's first line as the Thread's title.
  await finished.getByRole("button", { name: task }).click();

  const review = page.getByRole("dialog", { name: "Ticket review" });
  await expect(review.getByRole("heading", { level: 2, name: task })).toBeVisible();
  await expect(review.locator(".submitted-specification")).toContainText(task);
  await expect(review.getByText("Created hello.txt.")).toBeVisible();
  await expect(review.locator(".check-mark")).toContainText("Not checked");
  // The Worker records the change itself, so the owner can read it without opening git.
  await expect(review.locator(".file-total")).toHaveText("1 file");
  await expect(review.locator(".diff-line")).toHaveCount(0);
  // The tour's project has no GitHub connection, and the More menu offers it.
  const more = review.getByRole("button", { name: "More actions", exact: true });
  await more.click();
  await expect(review.getByRole("link", { name: "Connect GitHub", exact: true })).toHaveAttribute("href", "#github");
  await page.keyboard.press("Escape");
  await expect(more).toBeFocused();
  // Without GitHub, the owner takes the change away as a zip.
  const link = review.getByRole("region", { name: "Changed" }).getByRole("link", { name: "Download 1 file" });
  await expect(link).toBeVisible();
  const zip = await page.request.get((await link.getAttribute("href"))!);
  expect(zip.status()).toBe(200);
  expect(zip.headers()["content-type"]).toBe("application/zip");
  const bytes = await zip.body();
  expect(bytes.subarray(0, 4).toString("binary")).toBe("PK\x03\x04");
  // The zip stores names as plain text, so they can be found in its bytes.
  for (const name of ["READ-ME.txt", "changes.patch", "files/hello.txt"]) expect(bytes.includes(name)).toBe(true);
  await shot(page, "10-thread-reply");
});

test("a follow-up in the same Thread builds on the earlier work", async ({ page }) => {
  await signIn(page);
  await page.getByRole("region", { name: "Ready to review" }).getByRole("article").locator(".ticket-open").click();

  const review = page.getByRole("dialog", { name: "Ticket review" });
  await expect(review.locator(".request-details")).toContainText("Project: Practice project (empty)");
  await review.getByPlaceholder("Add a comment").fill("what did you create?");
  await review.locator(".comment-composer").getByRole("button", { name: /^Send (changes|back)$/ }).click();

  await expect(review.getByText("Earlier in this Thread: Created hello.txt.")).toBeVisible({ timeout: 120_000 });
  await expect(review.getByRole("checkbox", { name: "The file exists" })).toBeChecked();
  await expect(review.getByRole("checkbox", { name: "There is a copy" })).not.toBeChecked();
  await expect(review.getByRole("img", { name: /^Checked by / })).toBeVisible();
  await expect(review).toContainText("Not done: There is a copy — Only one file was requested.");
  await expect(review).not.toContainText("FACTORY-CRITERIA");
  await shot(page, "11-follow-up-reply");
  await page.reload();
  await expect(review.locator('[data-kind="comment"]')).toHaveText(/what did you create\?/);
  await page.setViewportSize({ width: 390, height: 844 });
  await shot(page, "12-phone-thread");
});

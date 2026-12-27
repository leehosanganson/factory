import { expect, test } from "@playwright/test";
import { shot, signIn } from "./helpers";

// The operator sets up a recurring task in plain words on Schedules.
// The operator then runs it once now, waits for that run to finish (its ticket is then "Ready to review"), and pauses the schedule
// before the spec ends, so it cannot start another run during the tour.
test("an operator schedules a weekday task in plain words, runs it now, and sees the finished run", async ({ page }) => {
  await signIn(page);
  await page.getByRole("complementary", { name: "Workspace navigation" }).getByRole("link", { name: "Schedules", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Schedules", exact: true })).toBeVisible();

  await page.getByRole("button", { name: "New schedule", exact: true }).click();
  await page.locator("#schedule-task").fill("Check the project each weekday and write a short status note.");
  const days = page.getByRole("group", { name: "Days", exact: true });
  await expect(days.getByRole("button", { pressed: true })).toHaveText(["M", "T", "W", "T", "F"]);
  await page.getByLabel("Time", { exact: true }).fill("08:30");
  await page.locator("#schedule-repository").click();
  await page.getByRole("option", { name: "Practice project (empty)" }).click();
  await page.getByRole("button", { name: "Create schedule" }).click();

  // The tour's stack has no schedules before this one, so the only row is the new one.
  const rows = page.locator(".schedules-panel .schedule-row");
  await expect(rows).toHaveCount(1);
  const row = rows.first();
  await expect(row.locator(".schedule-when")).toHaveAccessibleName(/^Every weekday at 8:30 AM/);

  // Run it now instead of waiting for 08:30. The row opens on its Recent runs, and
  // the run's status updates on the list's regular refresh until it finishes.
  const more = row.getByRole("button", { name: /^More for / });
  await more.click();
  await page.getByRole("button", { name: "Run now", exact: true }).click();
  const latestRun = row.locator(".schedule-runs li").first();
  await expect(latestRun.locator(".status")).toHaveText("Ready to review", { timeout: 120_000 });
  await shot(page, "18-schedule");

  // Pause it so no run is started by this schedule while the rest of the tour runs.
  await more.click();
  await page.getByRole("button", { name: "Pause", exact: true }).click();
  await expect(row.locator(".schedule-mark")).toHaveAccessibleName("Paused");
});

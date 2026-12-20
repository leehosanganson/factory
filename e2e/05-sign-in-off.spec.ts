import { expect, test } from "@playwright/test";
import { shot } from "./helpers";

// `make e2e` restarts the Controller with FACTORY_SIGN_IN=off, the Compose
// default, before running these.
test.describe("@sign-in-off", () => {
  test("a browser on this computer opens Factory without signing in", async ({ page }) => {
    await page.goto("/ui");
    await expect(page.locator("#root").getByText("Sign-in is off on this computer", { exact: true })).toBeVisible();
    await expect(page.getByRole("heading", { name: "Sign in" })).toHaveCount(0);
    await page.getByRole("button", { name: "Your account", exact: true }).click();
    await expect(page.getByRole("button", { name: "Sign out" })).toHaveCount(0);
    await expect(page.getByRole("region", { name: "Ready to review" })).toBeVisible();
    await shot(page, "13-sign-in-off");
  });
});

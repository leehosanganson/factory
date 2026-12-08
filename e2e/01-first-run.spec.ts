import { expect, test } from "@playwright/test";
import { operator, setupToken, signIn } from "./helpers";

test("a new installation asks for the setup token and creates the operator account", async ({ page }) => {
  await page.goto("/ui");
  await expect(page.getByRole("heading", { name: "Set up Factory" })).toBeVisible();

  await page.getByLabel("Setup token").fill(setupToken());
  await page.getByLabel("Username").fill(operator.username);
  await page.getByLabel(/^Password/).fill(operator.password);
  await page.getByRole("button", { name: "Create account" }).click();

  // Setup signs the new operator straight in and says so.
  await expect(page.getByText(`Account created. You are signed in as ${operator.username}.`)).toBeVisible();
  await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
});

test("the setup page is gone once the account exists", async ({ page }) => {
  await page.goto("/ui");
  await expect(page.getByRole("heading", { name: "Sign in" })).toBeVisible();
  await expect(page.getByLabel("Setup token")).toHaveCount(0);
});

test("the operator can sign in and out", async ({ page }) => {
  await signIn(page);
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByRole("heading", { name: "Sign in" })).toBeVisible();
});

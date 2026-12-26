import { expect, test } from "@playwright/test";
import { openAccount, operator, shot, signIn } from "./helpers";

test("the first visitor on this computer creates the operator account without a token", async ({ page }) => {
  await page.goto("/ui");
  await expect(page.getByRole("heading", { name: "Set up Factory" })).toBeVisible();
  await shot(page, "01-setup");

  await expect(page.locator("#root").getByText("This account will own Factory.", { exact: true })).toBeVisible();
  await expect(page.getByLabel("Setup token")).toHaveCount(0);
  await page.getByLabel("Username").fill(operator.username);
  await page.getByLabel(/^Password/).fill(operator.password);
  await page.getByRole("button", { name: "Create account" }).click();

  // Setup signs the new operator straight in and says so.
  await expect(page.locator("[data-message]").filter({ hasText: `Account created. You are signed in as ${operator.username}.` })).toBeVisible();
  await openAccount(page);
  await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
  await shot(page, "02-account-created");
});

test("the setup page is gone once the account exists", async ({ page }) => {
  await page.goto("/ui");
  await expect(page.getByRole("heading", { name: "Sign in" })).toBeVisible();
  await expect(page.getByLabel("Setup token")).toHaveCount(0);
  await shot(page, "03-sign-in");
});

test("the operator can sign in and out", async ({ page }) => {
  await signIn(page);
  await openAccount(page);
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByRole("heading", { name: "Sign in" })).toBeVisible();
});

// Browser push needs the service worker at /ui/ and the Home Screen manifest;
// the worker stores the offline page and its files when it installs.
test("the dashboard serves the notification worker, Home Screen and offline files", async ({ page }) => {
  const files: Record<string, string> = {
    "/ui/sw.js": "text/javascript",
    "/ui/assets/manifest.webmanifest": "application/manifest+json",
    "/ui/assets/favicon.svg": "image/svg+xml",
    "/ui/assets/favicon.png": "image/png",
    "/ui/assets/icon-192.png": "image/png",
    "/ui/assets/icon-512.png": "image/png",
    "/ui/assets/icon-maskable-192.png": "image/png",
    "/ui/assets/icon-maskable-512.png": "image/png",
    "/ui/assets/offline.html": "text/html",
    "/ui/assets/offline.css": "text/css",
    "/ui/assets/offline.js": "javascript",
  };
  for (const [path, type] of Object.entries(files)) {
    const response = await page.request.get(path);
    expect(response.status(), path).toBe(200);
    expect(response.headers()["content-type"], path).toContain(type);
  }
});

// The app registers /ui/sw.js on every page load. In this stack the browser
// does not trust the certificate for the worker's script, so each registration
// fails and its worker target is torn down again. CI runs with that churn
// failed mid-test with Playwright losing track of a page or a page load, so
// these specs run without a service worker; frontend/e2e tests the worker.
test("pages load without starting a service worker", async ({ page, context }) => {
  const started: string[] = [];
  context.on("serviceworker", (worker) => started.push(worker.url()));
  await page.goto("/ui");
  // Once this registration settles, the browser has tried to start the worker.
  // Rejection is expected: workers are blocked here.
  await page.evaluate(() => navigator.serviceWorker.register("/ui/sw.js", { scope: "/ui/" }).then(() => {}, () => {}));
  expect(started).toEqual([]);
});

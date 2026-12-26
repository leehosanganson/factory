import type { Page, Route } from '@playwright/test';

// Shared by the first-run AI setup specs. The helper's session readiness and AI model settings are a small stateful fake:
// saving stores the choice, and testing passes it and makes the helper ready when asked to use it. No model is called.
const unsaved = { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false };
export const reportedModels = [{ provider: 'anthropic', model: 'sonnet' }];

// The returned control makes the helper ready from outside, as another operator's setup would.
// repositories, when given, replaces the projects the session lists, such as the practice project local.
export async function mockAISetup(page: Page, options: { ready?: boolean; repositories?: string[] } = {}): Promise<{ makeReady: () => void; makeNotReady: () => void }> {
  const state = { ready: options.ready ?? false, settings: { ...unsaved } };
  // Sign-in returns the session too, so it is answered the same way as the session read.
  const withReadiness = async (route: Route) => {
    const projects = options.repositories ? { repositories: options.repositories } : {};
    let response, body;
    try { response = await route.fetch(); body = await response.json(); }
    catch { return; } // The page dropped this read (navigation or close) while it was in flight, so nothing waits for it.
    await route.fulfill({ response, json: { ...body, execution_ready: state.ready, ...projects } });
  };
  await page.route('**/ui/session', withReadiness);
  await page.route('**/ui/login', withReadiness);
  await page.route('**/ui/api/v1/harness', async (route: Route) => {
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON() as { action: string; provider?: string; model?: string; use?: boolean };
      const current = state.settings;
      if (body.action === 'save') state.settings = { ...current, revision: current.revision + 1, provider: body.provider ?? '', model: body.model ?? '', status: '', confirmed: false };
      if (body.action === 'validate') state.settings = { ...current, validation: current.validation + 1, status: 'passed', confirmed: !!body.use };
      if (body.action === 'confirm') state.settings = { ...current, confirmed: true };
      state.ready = state.settings.confirmed;
      return route.fulfill({ json: state.settings });
    }
    return route.fulfill({ json: { settings: state.settings, worker_online: true, execution_ready: state.ready, worker_models: reportedModels } });
  });
  return { makeReady: () => { state.ready = true; }, makeNotReady: () => { state.ready = false; } };
}

// keepsNoProjects makes the server one that cannot keep projects. The Board then offers the practice request and the older ways to begin.
export const keepsNoProjects = (page: Page) => page.route('**/ui/api/v1/project-groups', (route) => route.request().method() === 'GET' ? route.fulfill({ json: { editable: false, projects: [] } }) : route.fallback());

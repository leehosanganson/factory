import { randomBytes } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { expect, test, type Page } from "@playwright/test";
import { operator, shot, signIn } from "./helpers";

// `make e2e-sample` runs this after 01-first-run, in the Docker sandbox, with both agents on the Worker. One builds and
// the other checks. Only the model's answers are made up, and sample-model.mjs has none of the facts below: a greeting
// with the right word, in the right file, with its last line, means that the notes, the design and the finding arrived.
const builder = process.env.E2E_HARNESS === "pi" ? "pi" : "claude";
const checker = builder === "pi" ? "claude" : "pi";
const program = { claude: "Claude Code", pi: "Pi" };

const githubToken = "e2e-fake-github-token-0123456789";
const secrets = ["fake-key", "fake-model-key", githubToken, operator.password];
const fakeGitHub = `http://${process.env.E2E_GITHUB_IP || "github-fake"}:8080`;
const fakeModel = `http://${process.env.E2E_MODEL_IP || "model"}:8080`;
const api = "/ui/api/v1";

const random = (prefix: string) => prefix + randomBytes(4).toString("hex");
const word = random("Ahoy");
const privateWord = random("Private");
const file = `${random("greeting-")}.txt`;
const firstGreeting = `${word} from the sample app\n`;

type Result = { id: string; passed: boolean; proof: string };
type Step = { kind: string; round: number; state: string; job_id: string; agent: string; report?: { answer: string; commit: string; results: Result[] } };
type Job = {
  id: string; status: string; reply: string; notes?: { title: string }[]; pull_request?: { number: number };
  run: { isolation: string; worker_profile: string; worker_profile_version: string; program: string; program_version: string };
};
type Ticket = { thread: { id: string; state: string; steps?: Step[] }; jobs: Job[]; criteria: { id: string; text: string }[] };
type GitHub = { main: Record<string, string>; pull_requests: { head: string; merged: boolean; body: string; files: Record<string, string> }[] };

async function call<T>(page: Page, method: string, path: string, data?: unknown) {
  const { csrf } = await (await page.request.get("/ui/session")).json();
  const headers = { "X-CSRF-Token": csrf, Origin: new URL(page.url()).origin, "Idempotency-Key": random("sample-") };
  const response = await page.request.fetch(api + path, { method, data, headers });
  expect(response.ok(), `${method} ${path}: ${response.status()} ${await response.text()}`).toBe(true);
  return (await response.json()) as T;
}

async function github(page: Page) {
  const response = await page.request.get(`${fakeGitHub}/inspect`);
  expect(response.ok(), await response.text()).toBe(true);
  return (await response.json()) as GitHub;
}

// Saves the key and model of one agent and waits until its own program has answered through the gateway.
async function setUpAgent(page: Page, agent: "claude" | "pi") {
  type Settings = { revision: number; status: string; confirmed: boolean; failure_reason?: string };
  const settings = async () => (await call<{ agents: { name: string; settings: Settings }[] }>(page, "GET", "/harness")).agents.find((item) => item.name === agent)?.settings;
  await expect.poll(settings, { message: `${agent} is on the Worker`, timeout: 60_000 }).toBeTruthy();
  const model = agent === "pi" ? "scripted" : "sonnet";
  const saved = await call<Settings>(page, "POST", "/harness", { action: "save", agent, revision: (await settings())!.revision, provider: "anthropic", model, api_key: "fake-key" });
  await call(page, "POST", "/harness", { action: "validate", agent, revision: saved.revision, use: true });
  await expect.poll(settings, { message: `${agent} answers`, timeout: 90_000 }).toMatchObject({ status: "passed", confirmed: true });
}

async function addDecision(page: Page, project: string, title: string, text: string) {
  const notebook = await call<{ name: string; placed: boolean }>(page, "POST", "/folder/notebooks", { title, template: "blank", project });
  expect(notebook.placed).toBe(true);
  await call(page, "PUT", `/folder/notebooks/${notebook.name}/pages/decision.md`, { content: `---\ntype: decision\n---\n# ${title}\n\n${text}\n`, base_hash: "" });
  return notebook.name;
}

test(`@sample ${program[builder]} builds a feature from the project's notes and design, and ${program[checker]} checks it`, async ({ page }) => {
  test.setTimeout(8 * 60_000);
  await signIn(page);
  await setUpAgent(page, builder);
  await setUpAgent(page, checker);
  await call(page, "POST", "/github/token", { token: githubToken });
  await call(page, "POST", "/github/projects", { repository: "e2e-owner/sample-app" });

  // The project has one decision that everyone may read, and one that is limited to the administrator.
  const project = await call<{ id: string }>(page, "POST", "/project-groups", { name: "Sample", folder: "sample-app" });
  await addDecision(page, project.id, "How we greet", `Every greeting starts with the word ${word}.`);
  const hidden = await addDecision(page, project.id, "Not for everyone", `Every greeting starts with the word ${privateWord}.`);
  const access = await call<{ projects: { project: string; revision: number }[] }>(page, "GET", "/projects/access");
  await call(page, "PUT", `/projects/${hidden}/access`, { limited: true, members: [], revision: access.projects.find((item) => item.project === hidden)?.revision ?? 0 });

  // The ticket says what is wanted. Only the design in its comment says where.
  const { thread: { id } } = await call<Ticket>(page, "POST", "/threads", {
    repository: "sample-app", start: false, task: "Add the sample greeting",
    criteria: ["Opening: the greeting follows the project's decision", "Place: the greeting is where the design puts it", "Count: the last line says how many words come before it"],
  });
  await call(page, "POST", `/threads/${id}/comments`, { body: `Design: Put the greeting in ${file} and nowhere else.`, start: false });
  const before = await github(page);
  const ticket = () => call<Ticket>(page, "GET", `/threads/${id}`);
  await call(page, "PUT", `/threads/${id}/agent`, { agent: builder, checker });

  // Build, a check that finds a fault, the correction, and a check that finds none.
  const story = async () => (await ticket()).thread.steps?.map((step) => `${step.kind} ${step.round} ${step.state} ${step.report?.answer ?? ""}`.trim()) ?? [];
  await expect.poll(async () => (await ticket()).thread.state, { message: "the steps end", timeout: 6 * 60_000, intervals: [2_000] }).toMatch(/^(review|needs_you|failed|stopped|done)$/);
  expect(await story()).toEqual(["build 1 succeeded", "check 1 succeeded needs_changes", "build 2 succeeded", "check 2 succeeded good"]);
  const done = await ticket();
  const [build, firstCheck, correction, lastCheck] = done.thread.steps!;
  const jobs = [build, firstCheck, correction, lastCheck].map((step) => done.jobs.find((job) => job.id === step.job_id)!);

  // Each criterion has its own answer. The independent check found what the builder had called done.
  const names = (step: Step, passed: boolean) => step.report!.results.filter((item) => item.passed === passed).map((item) => done.criteria.find((criterion) => criterion.id === item.id)!.text.split(":")[0]).sort();
  expect(names(firstCheck, true)).toEqual(["Opening", "Place"]);
  expect(names(firstCheck, false)).toEqual(["Count"]);
  expect(names(lastCheck, true)).toEqual(["Count", "Opening", "Place"]);
  expect(jobs[0].reply).toContain(`Wrote ${file}`);

  // The checks are runs of their own, by the other agent. make e2e-sample looks for the sandbox of each run.
  expect(new Set(jobs.map((job) => job.id)).size).toBe(4);
  if (process.env.E2E_RUNTIME) writeFileSync(`${process.env.E2E_RUNTIME}/../sample-jobs`, jobs.map((job) => `${job.id}\n`).join(""));
  expect([build, firstCheck, correction, lastCheck].map((step) => step.agent)).toEqual([builder, checker, builder, checker]);
  const modelRequests = async () => {
    const response = await page.request.get(`${fakeModel}/requests`);
    expect(response.ok()).toBe(true);
    return response.text();
  };
  const requests = await modelRequests();
  const conversations = (JSON.parse(requests) as { model: string; messages: unknown[] }[]).map(({ model, messages }) => ({ agent: model === "scripted" ? "pi" : "claude", text: JSON.stringify(messages) })).filter(({ text }) => text.includes("Add the sample greeting"));
  const checks = conversations.filter(({ text }) => text.includes("Check the work read-only"));
  expect(new Set(checks.map(({ agent }) => agent))).toEqual(new Set([checker]));
  expect(new Set(conversations.filter((item) => !checks.includes(item)).map(({ agent }) => agent))).toEqual(new Set([builder]));

  // Each check tried to leave a file. The next build did not find it, and below it is in no branch.
  const parts = checks.flatMap(({ text }) => (JSON.parse(text) as { content: { type: string; id: string; tool_use_id?: string; is_error?: boolean; input: unknown }[] | string }[]).flatMap(({ content }) => typeof content === "string" ? [] : content));
  const attempts = parts.filter((part) => part.type === "tool_use" && /"(content|command)":/.test(JSON.stringify(part.input)) && JSON.stringify(part.input).includes("checker-note.txt"));
  const tried = [...new Set(attempts.map((part) => part.id))];
  expect(tried).toHaveLength(2);
  for (const id of tried) {
    const result = parts.find((part) => part.type === "tool_result" && part.tool_use_id === id);
    expect(result && !result.is_error, `the check could write its file: ${JSON.stringify(result)}`).toBe(true);
  }
  expect(jobs[2].reply).toContain("The check left no checker-note.txt.");

  // Both builds ran in a sandbox and say on which Worker and with which version. A check does not store this yet.
  const worker = JSON.parse(readFileSync("../workers/standard/worker.json", "utf8")) as { name: string; version: string };
  const versions = readFileSync("../Dockerfile", "utf8").match(/factory\.agents="([^"]+)"/)![1].split(" ").map((item) => item.split("="));
  for (const { run } of [jobs[0], jobs[2]]) {
    expect(run).toMatchObject({
      isolation: "sandbox", worker_profile: worker.name, worker_profile_version: worker.version,
      program: program[builder], program_version: versions.find(([agent]) => agent === builder)![1],
    });
  }

  // The first build got the open decision, and no run got the limited one. What the model was told is searched below.
  const notes = (job: Job) => job.notes?.map((note) => note.title) ?? [];
  expect(notes(jobs[0])).toContain("How we greet");
  expect(jobs.flatMap(notes)).not.toContain("Not for everyone");
  expect(requests).toContain(word);

  // A pull request waits for the person. Nothing is merged and the ticket is open, although the check is good.
  const waiting = await github(page);
  const ours = waiting.pull_requests.filter((item) => item.head.startsWith("factory/job/"));
  expect(ours).toHaveLength(1);
  expect(ours[0].merged).toBe(false);
  expect(waiting.main).toEqual(before.main);
  expect(done.thread.state).toBe("review");
  // The branch has exactly the one file that the design names, with the word of the decision and the line of the check.
  const greeting = `${firstGreeting}Words: ${firstGreeting.trim().split(" ").length}\n`;
  expect(ours[0].files).toEqual({ ...before.main, [file]: greeting });

  await page.goto(`/ui/#request/${id}`);
  const review = page.getByRole("dialog", { name: "Ticket review" });
  const approve = review.getByRole("button", { name: "Approve", exact: true });
  await expect(approve).toBeEnabled();
  await shot(page, "18-sample-checked");

  // No key of the stand-ins is in what people read, in what was published or in what the model was told, and the model
  // was told nothing of the limited decision. Asked again after the merge.
  const expectNoSecrets = async (published: GitHub) => {
    const told = await modelRequests();
    for (const hiddenText of [privateWord, "Not for everyone"]) expect(told.includes(hiddenText), "the limited decision is in a prompt").toBe(false);
    const shown = [JSON.stringify(await ticket()), await page.content(), JSON.stringify(published), told].join("\n");
    for (const secret of secrets) expect(shown.includes(secret), "a stand-in key is in a reply, a page, a file or a prompt").toBe(false);
  };
  await expectNoSecrets(waiting);

  // The sample project has no tests of its own, so Factory asks once more, and has not merged by then.
  await approve.click();
  await expect(review.getByText("Approve anyway?", { exact: true })).toBeVisible();
  expect((await github(page)).main).toEqual(before.main);
  await review.getByRole("button", { name: "Approve anyway", exact: true }).click();
  await expect.poll(async () => (await ticket()).thread.state, { timeout: 60_000 }).toBe("done");
  const merged = await github(page);
  expect(merged.pull_requests.filter((item) => item.merged).map((item) => item.head)).toEqual([ours[0].head]);
  expect(merged.main).toEqual({ ...before.main, [file]: greeting });
  await expect(review.getByText("Done", { exact: true }).first()).toBeVisible();
  await expectNoSecrets(merged);
  await shot(page, "19-sample-approved");
});

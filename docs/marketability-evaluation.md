# App marketability evaluation

## Goal and scope

Evaluate whether a new user can understand Factory, give it work, follow execution, and trust the result. Inspect the running application, not only source code or passing tests. This measures product readiness, not market demand or willingness to pay. Judge shipped behavior against the [browser UI documentation](features/rest-web-ui.md) and [Compose task board](features/compose-local-control-plane.md); label future capabilities separately.

Use an evaluator independent of the implementation. The evaluator must use Playwright to operate the application, capture screenshots, inspect those images, and assess the user journey. A browser contributor can collect evidence for an independent image-capable evaluator, but identify both roles. Accessibility snapshots supplement screenshots; they do not replace visual inspection. If image inspection is unavailable, report the visual assessment as `incomplete`, not a guessed score. Code review and product evaluation are separate gates.

## Prepare the evaluation

1. Record the commit, served build, date, browser version, URL, viewport sizes, test accounts, and environment. Confirm the browser serves the intended version.
2. Use a disposable local fixture or isolated Compose stack with non-sensitive tasks. Do not alter existing services, expose credentials, or run paid harness/provider operations without authorization.
3. Define the target user, core promise, expected journey outcomes, and supported capabilities before testing. Keep owner and operator permissions separate.
4. Prepare empty and populated workspaces, mixed statuses, long specifications and IDs, multiple Jobs, a failed Job, a successful Job with checks, and follow-ups. A single short happy-path example is insufficient.
5. Run relevant checks and retain exact commands, exit statuses, skips, and logs. `make test-dashboard-e2e` runs the retained browser suite. The former extended tier and mock Compose smoke are removed. Use the separate deployed bootstrap check in the Compose guide for first-run evidence; neither fixture tests nor bootstrap alone prove live execution. Set `PLAYWRIGHT_CHROMIUM_EXECUTABLE` when an installed native browser is required.
6. Label synthetic harnesses, intercepted responses, mock providers, and untested integrations. Mock execution does not prove real harness execution, provider publication, or multi-harness operation.

## Exercise the user journey

Perform actions through visible controls. For each journey, record expected versus actual behavior, pass/fail/not tested, reproduction steps, screenshots, and logs. Do not repair state with an API and report that the UI succeeded. Independent API reads can confirm outcomes and persistence.

| Journey | Actions and expected result |
| --- | --- |
| First visit and access | Identify the product purpose and next step; sign in, try invalid credentials, and sign out. Errors must be understandable and safe. |
| Idea to task | Enter a repository alias and task, create/edit/discard a local draft, then queue it. Local versus submitted state must be clear; retry must not create duplicate work. Drafts are tab-local and do not survive reload or sign-out; only drafts can be dragged. |
| Board to Thread | Find and open a Thread with mouse and keyboard, read details, then return. Selection, focus, context, and important actions must remain clear. |
| Follow execution | Observe queued/running work and recorded stages; verify updates without a reload. Missing activity must not be invented. Recorded stages are not live harness presence. |
| Understand outcomes | Inspect successful and failed Jobs, submitted specifications, replies, checks, and limitations. Distinguish completion, verification, approval, and provider pull request publication. Agent exit alone is not proof of correctness. |
| Continue and return | Send a follow-up, reload/reopen, find retained work, and inspect Inbox notices. Submitted work persists as documented; local draft lifetime is clear. |
| Recover safely | Exercise slow requests, unavailable server, failed admission, lost response/retry, closed Thread responses, and long content. Check for lost input, stuck controls, duplicate admission, and misleading success. |
| Operator controls | With an operator account, inspect Jobs and available Worker information. Check authorized cancellation, Thread controls, and schedule management where configured. Verify documented controls and permission boundaries. Worker session inspection is read-only; heartbeats are advisory, not proof of availability or progress. |
| Product promise | Exercise supported Compose-to-task-to-outcome behavior. When configured and authorized, verify real harness execution and required provider publication separately. Report missing routing, harnesses, or telemetry as gaps, not implemented features. |

Essential journeys that cannot be tested prevent a complete readiness verdict. Identify the missing evidence and environment needed. Do not hide a missing core capability by narrowing the scope after the run.

## Capture and inspect Playwright evidence

Use desktop 1440 x 900, mobile 390 x 844, and an intermediate width such as 1024 x 768. Resize around layout breakpoints. Also check 200% zoom, keyboard navigation, reduced motion, and long content.

- Capture empty workspace, populated board, selected Thread, outcome, error/recovery, and follow-up states. Capture desktop and mobile versions of the board and selected Thread.
- Save viewport screenshots to assess the first screen and full-page screenshots to inspect distant or clipped content. Scroll through the journey; a full-page image alone can hide poor navigation.
- Inspect every screenshot used as evidence. Explain which visible elements support each finding. Use stable names such as `desktop-board.png`, `mobile-thread.png`, and `admission-error.png`.
- Save accessibility snapshots, action notes, browser console errors, and test logs alongside images. Check accessible names, reading order, visible focus, Enter/Space activation, focus entry and return, contrast, and touch targets.
- Measure overflow and panel placement with details both open and closed. Confirm controls remain usable, not merely present. Check clipped text, sticky elements, dense lists, and unusually long replies/specifications.
- Keep artifacts in an approved task evidence directory, not versioned application assets. Redact credentials and private content before sharing; record readable paths and retain evidence through review.

## Assess clarity and usability

Answer these questions with observed evidence, not design intent:

- Can a first-time user identify what Factory does and the next useful action without coaching?
- Are task creation, queueing, selection, progress, results, and follow-ups easy to find and distinguish?
- Do hierarchy, typography, spacing, and color communicate meaning consistently? Is status understandable without color alone?
- Does the app provide meaningful work context, or force users to remember opaque IDs? Are specifications and outcomes easy to recover?
- Are empty, busy, slow, failed, and long-content states readable and actionable?
- Can users retry safely and tell whether their action succeeded? Does the app explain waiting?
- Does the design feel coherent across desktop and mobile? Are primary actions obvious without overwhelming the work?
- Could a user mistake recorded activity for live presence, or completion for approval? Are limitations honest and visible?

Separate observed failures, evaluator judgments, and untested hypotheses. Do not claim actual new-user confusion without observing users. Where practical, add an uncoached representative-user session and record completion, mistakes, help needed, and the user's own words.

## Scorecard and readiness gate

Score each category from 1 to 10 using screenshots and journey evidence. Keep the rubric stable across iterations; never raise scores merely to satisfy a requested target.

| Category | Weight | Evidence required |
| --- | --- | --- |
| Core feature reliability | 25% | Supported task-to-outcome flow, persistence, safe recovery, and checks. |
| Journey and information clarity | 20% | Clear next actions, retained context, useful work information, understandable results. |
| Usability and accessibility | 20% | Keyboard/focus, accessible controls, feedback, readable content, and error recovery. |
| Visual design and coherence | 15% | Inspected hierarchy, typography, spacing, color, consistency, and polished states. |
| Responsive behavior | 10% | Desktop/intermediate/mobile, zoom, long content, and unobstructed actions. |
| Trust and product credibility | 10% | Honest activity/outcome claims, permission boundaries, and explicit limits. |

Anchors: 1-3 means core tasks fail or mislead; 4-6 means significant friction or help needed; 7-8 means effective with visible gaps; 9 means clear, reliable, polished, and supported by broad journey evidence; 10 means exceptional quality in the evaluated scope, not perfection.

Compute the weighted mean and show category scores to one decimal place. Missing evidence means `not assessed`; do not redistribute its weight or claim a complete overall score. Report confidence and scope separately.

The requested 9/10 readiness target requires a weighted score of at least 9.0, no category below 8.0, inspected desktop/mobile screenshots, working core journeys, and no unresolved safety, privacy, data-loss, misleading-outcome, or core-task blocker. Passing tests alone cannot meet this gate. The score does not replace code review, CI, repository protections, or authorization to publish or merge.

## Required report

1. **Verdict:** `ready`, `needs improvement`, or `incomplete`; evaluated commit, scope, independent evaluator, and evidence collectors.
2. **Environment and limits:** served build, viewports/browser, fixture versus real integrations, commands/results/skips, and untested capabilities.
3. **Journey results:** expected versus actual behavior, pass/fail/not tested, reproduction steps, and screenshot/log paths.
4. **Findings:** blockers first, then major friction and polish; impact, visible evidence, and bounded desired outcome. Keep hypotheses separate.
5. **Scorecard:** six category scores and reasons, weighted mean only if fully assessed, confidence, and each readiness gate's result.
6. **Next iteration:** highest-impact bounded improvement, acceptance criteria, and journeys to repeat, within existing authorization.
7. **Session feedback:** testing friction, bad surprises, and concrete improvements to fixtures or evaluation.

Record follow-up in the relevant GitHub issue or PR without duplicating existing tracking. After fixes, repeat affected journeys and regression checks, capture fresh screenshots, and obtain independent re-evaluation. Label previous evidence with its original commit so it cannot be mistaken for proof of the new build.

# Agent adapters

Each `harness_profiles` entry restricts an absolute `executable` to one or more [repository aliases](worker-config.md). Treat every native tool call as preapproved. Without isolation, agents and extensions can change the Worker's own setup and affect later jobs.

| Profile | Rule |
| --- | --- |
| Native | ≤16. Name ≤64 ASCII alphanumeric or `_-`, first alphanumeric, distinct ignoring case. Set `adapter`, no extra `args`. Separate ticket sessions |
| Generic | Omit adapter. Direct `args` with `{task}` and `{system_prompt}` exactly once each. Staged workflow, no automatic publication. Never mix with native profiles |
| Selection | User can name an [agent](managed-agents.md), never paths, credentials or command arguments. Unspecified profile fallback uses job ID hash over sorted eligible profiles |
| `require_harness_credentials` | Require credentials for readiness; legacy `require_pi_credentials` accepted. Without credential requirement expect local setup, not saved keys |

## Native credentials

Saved [model keys](managed-agents.md#trying-another-model) override local credentials for the selected provider. Check [host](host-sandbox.md) and [Docker](docker-sandbox.md) restrictions before choosing.

| Adapter | Provider and local credentials | Execution |
| --- | --- | --- |
| `claude` | Anthropic sonnet, opus, haiku. `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN` or signed-in .credentials.json. Saved key suppresses local key and token | Bypasses permissions. PATH, HOME, `CLAUDE_CONFIG_DIR` and `ANTHROPIC_BASE_URL` plus credentials |
| `pi`, [`a2a-pi`](a2a-pi.md) | Private auth.json; no saved API key | Owner setup below |
| `codex` | OpenAI API models, `CODEX_API_KEY`, `CODEX_BASE_URL` for Responses API | Private CODEX_HOME. Bypasses approvals, Codex sandbox and repository check. No update checks, analytics or telemetry. Rejects flag-like models |
| `opencode` | Anthropic or OpenAI, only `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` respectively; `OPENCODE_BASE_URL` | Auto-approve unless denied. Private home, no project opencode.json, catalog fetch, Claude imports or updates |
| `gemini` | Google AI Studio, `GEMINI_API_KEY`, `GEMINI_BASE_URL` defaults to `https://generativelanguage.googleapis.com` | Private home. Trusted workspace, yolo approvals. No host sandbox |

Base URLs are Worker environment settings, not browser settings. Codex, OpenCode and Gemini reject whitespace, controls, quotes and backslashes. Live OpenAI for Codex and live providers for OpenCode and Gemini remain unverified.

Gemini requires `/opt/factory/gemini-system-settings.json`, regular non-link file with root ownership through parents, no group/other writes. Skipped settings fail execution. Image settings pin API auth, disable updates, statistics, telemetry, hooks and MCP and limit project environment overrides. **Project context, policies, skills, tools and unblocked .gemini/.env variables can still influence execution.**

## Use your own agent setup

Review existing settings before upgrading: unsandboxed jobs load them automatically. Use dedicated directories. Sandboxes hide them except [explicitly shared skills](host-sandbox.md#share-skills-in-the-host-sandbox).

| Agent | Owner setup | Project |
| --- | --- | --- |
| Claude | `CLAUDE_CONFIG_DIR` or ~/.claude and ~/.claude.json: commands, skills, hooks, subagents, MCP, CLAUDE.md | No .claude or .mcp.json setup. Root CLAUDE.md else AGENTS.md, ≤64 KiB, no external links, local/subdirectory files or automatic @ imports. Refresh on new conversation or compaction |
| Pi | `PI_CODING_AGENT_DIR` or ~/.pi/agent: extensions, prompts, skills, mcp.json, AGENTS.md; also ~/.agents/skills | Reads AGENTS.md and CLAUDE.md, not .pi or .agents/skills setup |

- Model tests and text-only replies omit project instructions and tools. Default Pi test may load extensions; Claude owner instructions and hooks can still run.
- MCP failure can leave tools absent. Configure MCP secrets privately; agents pass restricted environments. Detached children can survive unsandboxed cancellation.
- Pi extension failure stops execution; hangs consume job timeout. Direct stdout can enter replies.

## Publish tools and skills

Optional native `capabilities` array: restart after editing, upgrade first and remove before downgrade. All signed-in users see names and self-reported results. No readiness or service access guarantee.

| Field | Limit |
| --- | --- |
| `id`, `kind` | ≤32 entries, unique IDs following profile syntax. `tool` or `skill` |
| `label` | 1–64 letters, numbers, marks, spaces or `._+#()&'-`, no outer spaces |
| `check`, `name` | `declared` without name; `executable` on PATH (profile syntax plus dots and plus after first character); `skill` at owner skills/name/SKILL.md for Claude or Pi |
| Lookup | No execution. Unknown before first result, at ≥15s, in sandboxes, A2A or unsupported cases. Older Controller: retry field after 10 minutes |

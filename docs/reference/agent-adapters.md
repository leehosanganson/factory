# Agent adapters

How a Worker runs each agent program. An entry in `harness_profiles` names the absolute `executable` and the [repositories](worker-config.md) it may use.

**Every agent runs with its permission prompts off.** Only a sandbox limits it. Without one, an agent or its extensions can change the setup that later jobs load.

| Profile | Rule |
| --- | --- |
| With `adapter` | At most 16. Name of 1–64 letters, digits, `_` or `-`, starting with a letter or digit, different also without regard to case. No `args` |
| Without `adapter` (generic) | `args` contain `{task}` and `{system_prompt}` once each. Publishes nothing by itself. Cannot be mixed with the others, and needs `max_concurrent_jobs: 1` |
| Choice | People pick an [agent](managed-agents.md) by name. They cannot set paths, keys or arguments |
| `require_harness_credentials` | `true`: an agent is ready only with a key or login, and gets the key saved in Factory. Default `false`: **saved keys are not sent**, and the local setup must work |

## Native credentials

A [key saved in Factory](managed-agents.md#trying-another-model) goes before a local one of the same provider. The [host sandbox](host-sandbox.md#sign-in) and the [Docker sandbox](docker-sandbox.md#which-harnesses-can-use-it) allow less than this table.

| Adapter | Provider and local credentials | Execution |
| --- | --- | --- |
| `claude` | Anthropic sonnet, opus, haiku. `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN` or signed-in .credentials.json. Saved key suppresses local key and token | Bypasses permissions. PATH, HOME, `CLAUDE_CONFIG_DIR` and `ANTHROPIC_BASE_URL` plus credentials |
| `pi`, [`a2a-pi`](a2a-pi.md) | The `auth.json` of the Worker's Pi. Factory saves a key for `pi` only in the Docker sandbox | Your setup, see below |
| `codex` | OpenAI API models, `CODEX_API_KEY`, `CODEX_BASE_URL` for Responses API | Private CODEX_HOME. Bypasses approvals, Codex sandbox and repository check. No update checks, analytics or telemetry. Rejects flag-like models |
| `opencode` | Anthropic or OpenAI, only `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` respectively; `OPENCODE_BASE_URL` | Auto-approve unless denied. Private home, no project opencode.json, catalog fetch, Claude imports or updates |
| `gemini` | Google AI Studio, `GEMINI_API_KEY`, `GEMINI_BASE_URL` defaults to `https://generativelanguage.googleapis.com` | Private home. Trusted workspace, yolo approvals. No host sandbox |

Base URLs are Worker environment settings, not browser settings. Codex, OpenCode and Gemini reject whitespace, controls, quotes and backslashes. Live OpenAI for Codex and live providers for OpenCode and Gemini remain unverified.

Gemini needs `/opt/factory/gemini-system-settings.json`, which the Worker image contains. The file and all folders above it must belong to root, without links or write access for others; otherwise the run fails. It turns off updates, telemetry, hooks and MCP. **A project can still influence Gemini through its context files, policies, skills, tools and variables in `.gemini/.env`.**

## Use your own agent setup

Without a sandbox, jobs load the setup of the Worker's account, with its hooks, extensions and MCP servers. Look through it first, or give the Worker its own folders. In the sandboxes agents do not see it, except [skills you share](host-sandbox.md#share-skills-in-the-host-sandbox).

| Agent | Owner setup | Project |
| --- | --- | --- |
| Claude | `CLAUDE_CONFIG_DIR` or ~/.claude and ~/.claude.json: commands, skills, hooks, subagents, MCP, CLAUDE.md | No .claude or .mcp.json setup. Root CLAUDE.md else AGENTS.md, ≤64 KiB, no external links, local/subdirectory files or automatic @ imports. Refresh on new conversation or compaction |
| Pi | `PI_CODING_AGENT_DIR` or ~/.pi/agent: extensions, prompts, skills, mcp.json, AGENTS.md; also ~/.agents/skills | Reads AGENTS.md and CLAUDE.md, not .pi or .agents/skills setup |

- Model tests and text-only replies omit project instructions and tools. Default Pi test may load extensions; Claude owner instructions and hooks can still run.
- MCP failure can leave tools absent. Configure MCP secrets privately; agents pass restricted environments. Detached children can survive unsandboxed cancellation.
- Pi extension failure stops execution; hangs consume job timeout. Direct stdout can enter replies.

## Publish tools and skills

A profile can list the tools and skills of its agent. **Everyone who is signed in sees the names and results.** They are information only and give no access. Restart the Worker after a change, and remove the list before you go back to an older version.

```json
"capabilities": [
  {"id": "gh", "kind": "tool", "label": "GitHub CLI", "check": "executable", "name": "gh"},
  {"id": "review", "kind": "skill", "label": "Code review", "check": "declared"}
]
```

| Field | Limit |
| --- | --- |
| `id`, `kind` | ≤32 entries, unique IDs following profile syntax. `tool` or `skill` |
| `label` | 1–64 letters, numbers, marks, spaces or `._+#()&'-`, no outer spaces |
| `check`, `name` | `declared` without name; `executable` on PATH (profile syntax plus dots and plus after first character); `skill` at owner skills/name/SKILL.md for Claude or Pi |
| Lookup | No execution. Unknown before first result, at ≥15s, in sandboxes, A2A or unsupported cases. Older Controller: retry field after 10 minutes |

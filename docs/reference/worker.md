# Workers

A Worker asks the Controller for jobs, runs an agent and sends the result back. To set one up: [Add a computer](../guides/add-a-computer.md), or [compare the Workers](../../workers/README.md).

**Without a sandbox, agents and project checks can do everything the account of the Worker can**: read its files and keys, and change its setup. Use an account only for the Worker.

| Mode | Connection |
| --- | --- |
| `factory server` | Built-in workers on by default |
| `factory worker remote` | [HTTP protocol](worker-protocol.md), no database credentials. Used by Compose. Requires PostgreSQL Controller with [Worker API enabled](worker-keys.md) |
| `factory worker check` | None. Says [what this computer lacks](#check-a-computer) |
| [`factory worker`](postgres-worker.md) | Legacy direct PostgreSQL connection; separate config and claims |

The modes can run side by side: turning one on does not turn another off. Queued jobs go on after a restart. A job that was running stays for a person to decide: see [Interrupted work](../guides/interrupted-work.md). A lost Worker does not prove that its programs stopped.

## Standalone HTTP Worker

```sh
factory worker remote --config /etc/factory/remote-worker.json
```

The computer and its agents appear in **Settings → Compute**. See [JSON and storage](worker-config.md), [adapters](agent-adapters.md), [managed agents](managed-agents.md), [results](agent-results.md), [checks](project-checks.md), [publication](publishing.md) and [Nix](../guides/nix-worker.md).

## Check a computer

```sh
factory worker check [--config <absolute-path>] [--json]
```

It takes no job and no lock, calls no server and leaves the configuration alone. So it also runs beside a working Worker. Without `--config` it reads the file that `factory worker join` wrote, or the mounted one in an image. In a container of the Worker, run `/factory worker check`. For the service of `factory worker join` or `install` it takes the PATH and the agent folders from the unit file of that service, and ignores keys of your terminal. It does not see [keys in a drop-in file](../guides/agent-keys.md), and then warns that there is no login. For any other Worker it takes those of your terminal, as `factory worker remote` does: without `PI_CODING_AGENT_DIR`, that one looks for `auth.json` of Pi in the current folder.

| Part | Problem: ends with an error | Warning |
| --- | --- | --- |
| Setup | The configuration, or a key, certificate or provider token that it names, is missing or not usable | |
| Programs | One from the [description](../../workers/README.md) is missing | |
| Sandbox | The configured one is not ready | The Worker has none: personal skills and settings then load. Or Docker has few networks left, or its image is too old for a [build and check](ticket-build-check.md) |
| Agents | A configured one is missing, or gives no answer within 10 seconds | Its version cannot be read, or is older than the oldest that Factory was tried with. It still gets work, but a later release may not use it |
| Sign-in | No agent is left that can take work | No login on this computer. The check cannot see keys in Factory or in the model gateway |
| Capabilities | | One that the configuration promises is missing |

At startup the Worker lists missing agent programs in its log. If none of its configured agents has a program, it stops. Otherwise the other agents keep working. If a program disappears, jobs for that agent wait. Install it again at the same path. The Worker picks it up without a restart. An old version gives one warning per version and still gets work. The Worker does not start a wrapper script, such as an `npx` or `asdf` one, to read a version, so it cannot warn about that one.

The check starts each agent only with `--version`, in an empty home folder and without your keys. With the host sandbox, it starts them in it, or not at all when the sandbox is not ready. Without one, this is **no isolation**: a program can still reach all that your account can. The check never shows what a program or a file said, only the version number. With the Docker sandbox the agents are in another image, so their versions are not checked, and the check does not try to make a network.

## Which jobs a Worker gets

| Isolation | Jobs it gets |
| --- | --- |
| [Docker sandbox](docker-sandbox.md) | All projects. The only one that gets jobs of a project limited to some people. The Controller believes what the Worker says about this and cannot test it |
| [Host sandbox](host-sandbox.md), none, built-in or PostgreSQL worker | Only projects open to everyone |

When it hands out a job, the Controller checks again that the person can open the project. If not, the run fails with `access`.

## When a run fails

A run that fails, is stopped by a person or reaches its time limit keeps its unfinished changes in the ticket's folder on the Worker. The next run continues from them. Nothing is published. In the Docker sandbox a [shutdown or lost connection](docker-sandbox.md#a-stopped-run) loses them.

| `failure` of the run | Cure |
| --- | --- |
| `start`, `service`, `quota` | Check the agent's key, model and plan under **Users → Agents** |
| `timeout` | Raise `limits.job_timeout`, at most 24h |
| `checks` | Read [what the check printed](project-checks.md#what-a-check-printed) |
| `sandbox` | See [Docker sandbox failures](docker-sandbox.md#failures) |
| `no_changes` | The agent changed nothing where a change was required. Say what to change and start again |
| `push_refused`, `workflow_permission` | The provider refused the push. See [GitHub projects](publishing.md#github-projects) |
| `secret` | A change looks like it holds a secret. See [Secret check](publishing.md#secret-check-before-sending) |
| `ticket_identity`, `no_files`, `workspace` | The ticket's folder is missing or not usable. See [Continuation](publishing.md#continuation) |
| `fresh_space` | Free at least 1 GiB on the Worker |
| `check_commit` | The commit to check could not be fetched |
| `worker_lost` | Check the provider before you start again |
| `update_worker` | Update the Worker |

The [API](../openapi/rest-api-v1.json) lists all values.

## Values that a Worker removes

A Worker puts `[redacted]` in place of these values in everything it sends: replies, questions, hand-ins, notes, changed lines and what checks print. It does not send a returned file with such a value, leaves a changed file that has or had one out of a download, whose README names it, and [holds a push](publishing.md#secret-check-before-sending) that adds one.

| Value | From |
| --- | --- |
| Keys for its work | Its Worker secret and provider token; the model key and GitHub token that came with the job |
| Its own sign-ins | The key and token variables that it gives to agents, and the sign-in files of Claude Code, Codex, Pi, OpenCode and Gemini CLI, in any isolation. Read again during a run, so renewed tokens count too, and the old ones for 25 hours, at most 4,096: the oldest go first. Kept in memory only |

**Not removed**: sign-in values under 16 characters, Pi keys that are a command or the name of a variable, the macOS keychain, keys in other files, pictures, and base64 or split values.

## Model use

| Optional `usage` | Native ticket runs: Claude Code, Pi and Codex |
| --- | --- |
| `model` | ASCII alphanumeric first, up to 128 including `._:/-`; drops known secrets |
| `input`, `cached`, `output` | Integers 0–1,000,000,000. Input excludes hits; cached counts reads only. Codex needs a valid subtraction |
| Missing | Unknown, not zero. An unreported attempt invalidates totals. Pipeline executor collects none |

Upgrade Worker **before or with** sandbox helper: old Workers reject new result fields. Older Controllers can receive results without usage.

## Runs without publication

The run answers, asks or returns files, but Factory sends nothing and gives the Worker no GitHub token. The agent can still edit its copy, and use any other login it can reach. Older Workers do not get these jobs: see the [contract](../../workers/CONTRACT.md#what-a-worker-must-do).

| Connected project checkout | Constraint |
| --- | --- |
| [Attempt checkout](../openapi/rest-api-v1.json) | Authenticated, live uncanceled owner, `Factory-Attempt` identity, `Factory-Repository` owner/name, `Factory-Git-Read` refs or pack |
| Controller | Only GitHub git-upload-pack; rejects publication |
| Worker | Up to `limits.job_timeout`; closes temporary endpoint before execution. Read failure stops job |

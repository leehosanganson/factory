# What a Worker and the server expect of each other

A Worker asks the server for work, runs an agent and sends the result back. The server never connects to a Worker. Everything goes through `/v1/worker/` on the server's own address. The exact messages are in the [OpenAPI file](../docs/openapi/rest-api-v1.json), and the reasons and special cases in the [Worker protocol](../docs/reference/worker-protocol.md).

This page describes `factory worker remote`, which all Workers in this folder run. It says what the code does today. There is no version number for these messages yet, so nothing can tell you beforehand whether a Worker and a server fit together. Keep both on the same version where you can.

## Before they can talk

- The server uses PostgreSQL and has `remote_worker_api` turned on.
- Both have the same secret of 32 to 4,096 bytes. The Worker sends it with each request. It is one secret for all Workers that do not have a key of their own, and whoever has it can take any work and the keys that go with it. A Worker that [joined with a code](../docs/reference/worker-keys.md#a-key-for-each-computer) sends its own key instead. That key works for one `worker_id`, and an admin can end it. A Worker with the shared secret cannot use the `worker_id` of one that joined.
- The Worker reaches the server over HTTPS. Plain HTTP works only on the same computer, unless the Worker's settings allow it with `allow_insecure_http`. A Worker does not follow a redirect.
- Each Worker has its own `worker_id` and keeps it together with its state folder. A ticket's next run waits for the Worker that has its files. It can move to another Worker when its agent moved there and the ticket's last result is on GitHub, when a person confirms **Start afresh**, or when the files are gone and no unpublished work is lost with them. See [Continuation](../docs/reference/publishing.md#continuation) for the exact rules.

## What a Worker must do

1. **Say what it has.** It reports its agents, whether each one works, and which projects it can open. A Worker with its own key cannot report a project that another connected Worker has. Each server process knows only what was reported to it. When it asks for work, it also says whether jobs run in the Docker sandbox.
2. **Ask for work.** It sends a new ID with each claim, and repeats the same ID when it did not get an answer. So a lost answer never hands out a second job. Factory's Worker asks again after one second when there is nothing to do.
3. **Show that it is alive.** While a job runs, it sends a heartbeat. Factory's Worker does this every 5 seconds.
4. **Stop in time.** It stops the agent when a heartbeat says that someone asked for that, when the server refuses a heartbeat, or when none has arrived for 40 seconds. The server keeps the job for the Worker for one minute after each heartbeat, so the agent has stopped before that ends.
5. **Say what it is about to publish.** Before it sends a commit to GitHub or GitLab, it tells the server which one. After a crash, the server can then look for that commit instead of sending it twice.
6. **Finish once.** It sends the result with the outcome, up to 16 checks and what the agent could not do. When the answer is lost, it sends exactly the same result again. It says "canceled" only after someone asked for that.
7. **Keep secrets out.** Keys, tokens and its own secret do not go into results or logs.
8. **Refuse what it does not understand.** Unknown reply fields are errors. Send `tasks.md` only when the [claim](../docs/reference/worker-protocol.md#assignment) returns `hand_in_tasks: true`, and `evidence.report` only when it returns `hand_in_report: true`.

A Worker that sends `Factory-No-Publish: 1` can take a run with `job.request.no_publish: true`. It can answer, ask questions and return files. It reports changed files but sends no provider intent, publication, project branch or automatic download. On a connected project there is no GitHub token. Fetch with the attempt's checkout endpoint before starting the agent. See the [Worker reference](../docs/reference/worker.md#runs-without-publication).

## What the server promises

1. **One job, one Worker.** Each claim gets its own number and token. A heartbeat or result from an older claim is refused.
2. **The same answer to the same question.** A repeated claim gives the same job while it is active. A repeated, identical result is accepted again. A different one is refused.
3. **Nothing starts twice by itself.** When a Worker disappears during a job, the server does not hand that job to another Worker. A person decides whether to start again.
4. **No surprises for an older Worker.** The server sends a new field only to a Worker that said it can read it. [A test](../internal/server/runtime/older_worker_integration_test.go) lets one older Worker finish a ticket with the newest server. It covers that one version, not every older one.
5. **Limited projects stay with the Docker sandbox.** Jobs of a project that is limited to some people go only to a Worker that says it uses the Docker sandbox.

## What nobody promises

- **That a Worker tells the truth.** What it says about its sandbox, agents and checks is a claim. The server cannot test it. Add only computers you trust.
- **That an agent's work is right.** A finished job means that the agent ended and that the checks gave the results shown.
- **That a newer Worker works with every older server.** Factory's Worker leaves out some new fields when an older server refuses them, but not all of them are tested.

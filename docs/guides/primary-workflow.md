# Implement a task from the command line

Let an agent implement one task in a Git repository on your computer, without a Factory server. By default Factory commits the result, pushes it and opens a pull request.

The agent runs with all rights of your account, without a sandbox. Use repositories and tasks that you trust.

## Before you start

- `factory`, Git and an agent program, such as `pi`, on your `PATH`, with the agent signed in.
- For pull requests: `gh` signed in, and a GitHub remote.
- A checkout on a named branch with nothing uncommitted.

## Steps

1. Copy the example from the Factory repository:

   ```sh
   mkdir -p ~/.config/factory
   cp -n config.json.example ~/.config/factory/config.json
   ```

2. Set the checks that must pass. To keep the work on your computer, also set `auto_publish` to `false`:

   ```json
   "auto_publish": false,
   "pipeline_checks": [["make", "test"]]
   ```

3. In your repository, check the setup:

   ```sh
   factory doctor
   ```

   It checks the configuration, the agent and Git, and `gh` when `auto_publish` is on. It does not run your checks.

4. Start the work:

   ```sh
   factory implement "Reject empty names in the sign-up form"
   ```

   Factory makes a worktree, starts a background job and follows it. Ctrl-C leaves the job running. Add `--detach` to start without following, or `--gate` to work in the foreground and approve the plan first. They cannot be combined.

5. Review the change in the pull request or the worktree. A job that is `complete` ran without an error: that does not prove that the change is right.

Factory never merges, releases or deploys here.

## Manage the job

| Command | Does |
| --- | --- |
| `factory job list` | Lists jobs. |
| `factory job attach <id>` | Follows a job again. |
| `factory job logs <id>` | Prints its log. |
| `factory job stop <id>` | Asks it to stop. It may run on for a while. |

Work with `--gate` is listed by `factory run list` instead.

## If it fails

1. Read `factory job get <id>` and the log.
2. Look at the worktree: it can hold finished work that was not published.
3. Correct the cause and start a new job. Factory does not try again by itself.

[Detached jobs](../reference/jobs.md) covers states, limits and cleanup.

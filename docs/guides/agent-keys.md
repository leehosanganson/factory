# Keys for the service

The Worker service does not see the keys of your shell. Give an agent its key in one of two ways. Agents can read their own key: see [Sign-in in the host sandbox](../reference/host-sandbox.md#sign-in).

1. For an original agent with **Users → Agents → Model**, save its key there. For a local token instead create `~/.config/factory/agent.env` privately (mode 0600). Set `CLAUDE_CODE_OAUTH_TOKEN` from `claude setup-token` or set `CODEX_API_KEY`. Keep secrets out of command arguments.
2. For the file option run:

```sh
systemctl --user edit factory-host-worker.service
```

3. Add this override. Reinstallation preserves it.

```ini
[Service]
EnvironmentFile=%h/.config/factory/agent.env
```

4. Wait for jobs to finish and restart:

```sh
systemctl --user restart factory-host-worker.service
factory worker status
```

Check agent readiness in Compute. If sign-in fails check the variable and service account access to the file.

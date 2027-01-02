# Keys for the service

The Linux user service does not inherit shell credentials. Check [sandbox login rules](../reference/host-sandbox.md) first.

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

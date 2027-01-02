# Operator login

Let agents in the [Docker sandbox](../reference/docker-sandbox.md) use a login of the Worker instead of a key that stays in the gateway.

**Every job can read your login, send it out through the connection to the provider, and hide it in its result.** Agents and the code of a project both can. Use it only for projects and people you trust, and prefer [gateway keys](../reference/model-gateway.md). A Claude subscription is personal: use only the unmodified Claude Code binary for your own requests.

1. Add names, not values, inside the enabled [sandbox](../reference/docker-sandbox.md#worker-settings) block:

```json
"logins": {
  "claude": {"env": ["CLAUDE_CODE_OAUTH_TOKEN"]},
  "codex": {"env": ["CODEX_API_KEY"]}
}
```

2. Supply values privately in the Worker environment. With sops and a standalone Worker:

```sh
sops exec-env secrets.enc.yaml 'factory worker remote --config /etc/factory/remote-worker.json'
```

3. For the checkout Compose stack instead, add a private overlay listing the same variables (example for Claude only). Recreating services interrupts jobs; drain first. `make up` preserves login settings but does not add this overlay.

```yaml
services:
  worker:
    environment:
      - CLAUDE_CODE_OAUTH_TOKEN
```

```sh
sops exec-env secrets.enc.yaml 'docker compose -f docker-compose.yaml -f docker-compose.sandbox.yaml -f logins.yaml up -d'
```

4. Verify startup warning for each opted-in adapter and test the model. Missing or short values block readiness and execution even without `require_harness_credentials`. Login overrides saved keys. Check names without printing values.

| Rule | Constraint |
| --- | --- |
| `env` | Nonempty unique names matching `[A-Z][A-Z0-9_]{0,63}`. Exclude PATH, HOME, FACTORY_ and DOCKER_ prefixes and _PROXY and _BASE_URL suffixes. Values ≥8 bytes |
| Codex | Requires CODEX_API_KEY. Plugins, remote plugin and API model discovery disabled |
| Gemini | GEMINI_API_KEY only |
| Pi | Include ANTHROPIC_API_KEY or OPENAI_API_KEY for chosen provider |
| Transport | [HTTPS tunnel](../reference/model-gateway.md#tunnel). Docker receives names and private proxy file, no credential arguments. Gateway cannot inspect TLS. Checks do not inherit login or HTTPS_PROXY but share user access |
| Redaction | Exact matches only in reply, errors and logs. Matching changes fail; matching state files withheld. Encoding defeats protection. Successful real-provider login behavior unverified |

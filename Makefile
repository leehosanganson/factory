.PHONY: up watch down logs frontend-dev build frontend-build frontend-check test-frontend-unit test-dashboard-e2e e2e-spec container-build test test-changed test-coverage fmt fmt-check check vet lint vulncheck test-postgres-up test-postgres test-postgres-run test-postgres-down clean help

# On your own device, every command leaves the first core free for your other work. Go and Node count only the cores they
# may use. Without taskset, as on a Mac, Go still uses one core less. CI uses all cores.
ifeq ($(CI),)
OTHER_CORES := $(shell n=$$(getconf _NPROCESSORS_ONLN); [ "$$n" -lt 2 ] || echo $$((n - 1)))
ifneq ($(OTHER_CORES),)
export GOMAXPROCS ?= $(OTHER_CORES)
ifeq ($(shell taskset -c 1-$(OTHER_CORES) true 2>/dev/null && echo yes),yes)
SHELL = taskset
.SHELLFLAGS = -c 1-$(OTHER_CORES) /bin/sh -c
endif
endif
endif

# The built dashboard and the packages that build it. Folders are listed too, so a deleted file counts as a change.
# Go code built with GO_DASHBOARD does not compile without the dashboard.
DASHBOARD = internal/web/assets/index.html
DASHBOARD_SOURCES := $(shell find frontend/src frontend/public 2>/dev/null) $(addprefix frontend/,index.html package.json pnpm-lock.yaml pnpm-workspace.yaml tsconfig.json vite.config.ts dev-server.mjs)
NODE_MODULES = frontend/node_modules/.modules.yaml
# pnpm and its one version come from "packageManager" in package.json, which corepack reads. Corepack is part of Node.js 24.
INSTALL_FRONTEND = command -v pnpm >/dev/null || { echo 'Building the dashboard needs Node.js 24 and pnpm. With Node.js 24, run: mkdir -p ~/.local/bin && corepack enable --install-directory ~/.local/bin pnpm (that folder must be on your PATH; on NixOS, install the package pnpm instead). For the factory commands without the dashboard: go build -o bin/factory ./cmd/factory' >&2; exit 1; }; \
	cd frontend && pnpm install --frozen-lockfile
GO_DASHBOARD = -tags dashboard

build: $(DASHBOARD)
	mkdir -p bin
	go build $(GO_DASHBOARD) -o bin/factory ./cmd/factory

$(DASHBOARD): $(DASHBOARD_SOURCES) | $(NODE_MODULES)
	cd frontend && pnpm run build

$(NODE_MODULES): frontend/package.json frontend/pnpm-lock.yaml frontend/pnpm-workspace.yaml
	@$(INSTALL_FRONTEND)
	@touch $@

.PHONY: desktop-check desktop-build
desktop-check:
	cd desktop && cargo fmt --check
	cd desktop && cargo clippy --locked --all-targets -- -D warnings
	cd desktop && cargo test --locked

desktop-build:
	cd desktop && cargo tauri build --ci

frontend-dev:
	@$(INSTALL_FRONTEND)
	cd frontend && pnpm run dev

frontend-build:
	@$(INSTALL_FRONTEND)
	cd frontend && pnpm run build

# The web app's rules, without a browser or a server.
test-frontend-unit: $(NODE_MODULES)
	cd frontend && pnpm run test:unit

frontend-check:
	@$(INSTALL_FRONTEND)
	cd frontend && pnpm run lint
	node frontend/import-rules.mjs
	node frontend/typed-values.mjs
	@# Screens announce through frontend/src/announcer.tsx only (ui-design skill, section 8).
	@if grep -rnE 'aria-live|role="(status|alert)"|role=\{[^}]*(status|alert)' frontend/src --include='*.tsx' --include='*.ts' | grep -v '^frontend/src/announcer.tsx:'; then echo 'Use announce() from frontend/src/announcer.tsx instead of aria-live, role="status" or role="alert".'; exit 1; fi
	cd frontend && pnpm exec tsc -p e2e/tsconfig.json --noEmit && pnpm exec tsc -p journeys/tsconfig.json && pnpm exec tsc -p ../e2e/tsconfig.check.json
	cd frontend && pnpm run test:unit
	node frontend/e2e/live-contract-fixtures.mjs
	node frontend/e2e/live-merge.test.mjs
	node --test frontend/e2e/changed-tests.test.mjs
	node --test frontend/journey.test.mjs frontend/typed-values.test.mjs
	@set -eu; output="$$(mktemp -d)"; trap 'rm -rf "$$output"' EXIT; export FACTORY_ASSET_OUT_DIR="$$output"; (cd frontend && pnpm run build); \
	node --test frontend/inter-assets.test.mjs; \
	test -z "$$(git ls-files internal/web/assets | grep -v /README.md)" || { echo 'Do not commit the built dashboard.' >&2; exit 1; }; for file in index.html dashboard.css dashboard.js InterVariable.woff2 Inter-LICENSE.txt sw.js manifest.webmanifest favicon.svg favicon.png icon-192.png icon-512.png icon-maskable-192.png icon-maskable-512.png offline.html offline.css offline.js; do test -s "$$output/$$file" || { echo "The dashboard build made no $$file" >&2; exit 1; }; done; test "$$(find "$$output" -type f | wc -l)" -eq 16

# CI runs the dashboard suite in parts, side by side: PLAYWRIGHT_ARGS=--shard=1/6 with test:e2e:main, and
# test:e2e:accounts for the specs that need their own fixture server and the test of the design library.
DASHBOARD_E2E_SCRIPT ?= test:e2e

test-dashboard-e2e: build $(NODE_MODULES)
	@if [ -z "$$PLAYWRIGHT_CHROMIUM_EXECUTABLE" ]; then cd frontend && pnpm exec playwright install $(PLAYWRIGHT_INSTALL_FLAGS) chromium; fi
	cd frontend && pnpm run $(DASHBOARD_E2E_SCRIPT) $(PLAYWRIGHT_ARGS)

PLAYWRIGHT_IMAGE = mcr.microsoft.com/playwright:v1.58.2-noble
# That image has corepack, but no pnpm. The store stays outside the mounted folder.
CONTAINER_INSTALL = corepack pnpm install --frozen-lockfile --silent --store-dir /tmp/pnpm-store

# Run dashboard browser specs in the Playwright image the end-to-end suite uses, so no local browser is needed:
# `make e2e-spec SPEC=e2e/theme.spec.ts`. GREP picks tests by title, PLAYWRIGHT_ARGS adds options such as
# --repeat-each=20, and FACTORY_E2E_WORKERS sets how many workers (and fixture servers) run. A spec with its own
# fixture needs its variable, such as FACTORY_E2E_SETUP_DIR=1 for teammate-accounts.
e2e-spec: $(DASHBOARD)
	mkdir -p bin
	CGO_ENABLED=0 go build $(GO_DASHBOARD) -o bin/factory ./cmd/factory
	docker run --rm --init --ipc=host --user "$$(id -u):$$(id -g)" --env HOME=/tmp --env CI --env FACTORY_E2E_WORKERS \
		--env FACTORY_E2E_SETUP_DIR --env FACTORY_E2E_SIGN_IN_PROVIDERS --env FACTORY_E2E_PASSWORD_LOGIN \
		--volume "$(CURDIR):/work" --workdir /work/frontend $(PLAYWRIGHT_IMAGE) \
		sh -c '[ -d node_modules ] || $(CONTAINER_INSTALL); exec node_modules/.bin/playwright test "$$@"' sh $(SPEC) $(if $(GREP),--grep '$(GREP)') $(PLAYWRIGHT_ARGS)

# Local three-service stack. The Worker runs Claude Code; with SANDBOX=off it
# mounts your Claude Code login (~/.claude/.credentials.json) when it exists,
# and CLAUDE_CREDENTIALS picks another file. `make up HARNESS=pi PI_DIR=~/.pi/agent`
# runs Pi instead and copies its credentials. `make up HARNESS=codex` runs OpenAI
# Codex, `make up HARNESS=opencode` runs OpenCode, and `make up HARNESS=gemini` runs Gemini CLI; their API keys are pasted into
# Users > Agents in the browser, not read from disk.
# Recipes that use the generated .env unset POSTGRES_PASSWORD first: an
# exported value would override the generated one and lock the Controller out.
COMPOSE ?= docker compose

# Source builds must use the local image defaults, even with image names in the shell or .env.
override FACTORY_CONTROLLER_IMAGE :=
override FACTORY_WORKER_IMAGE :=
override FACTORY_UI_IMAGE :=
export FACTORY_CONTROLLER_IMAGE FACTORY_WORKER_IMAGE FACTORY_UI_IMAGE
PI_DIR ?=
PI_SOURCE := $(if $(PI_DIR),$(shell cd "$(patsubst ~%,$(HOME)%,$(PI_DIR))" 2>/dev/null && pwd))
HARNESS ?= claude
CLAUDE_CREDENTIALS ?= $(HOME)/.claude/.credentials.json
CLAUDE_LOGIN := $(if $(filter claude,$(HARNESS)),$(wildcard $(patsubst ~%,$(HOME)%,$(CLAUDE_CREDENTIALS))))
# Public mode: FACTORY_PUBLIC=1 adds docker-compose.public.yaml (trusted
# certificate, ports 80 and 443). A non-empty value in the environment wins;
# otherwise the last FACTORY_PUBLIC line in .env counts. PUBLIC_CHECK refuses
# any value other than empty, 0 or 1, so PUBLIC_MODE below only sees those.
# SHARE=off always leaves public mode.
PUBLIC_MODE := $(if $(filter off,$(value SHARE)),0,$(or $(strip $(FACTORY_PUBLIC)),$(shell sed -n 's/^\(export \)*FACTORY_PUBLIC=//p' .env 2>/dev/null | tail -n 1)))
# Sandbox mode runs each job's agent in its own Docker container
# (docker-compose.sandbox.yaml) with SANDBOX_IMAGE, pinned by its image ID. It
# is on for a new stack, one without .env. compose init records it in .env as
# FACTORY_SANDBOX=1 or 0, and later runs keep it until SANDBOX=on or off
# changes it. An .env without FACTORY_SANDBOX is from a stack made before the
# sandbox was the default, which stays native.
SANDBOX ?=
SANDBOX_IMAGE ?= $(SANDBOX_AGENT_IMAGE)
sandbox_recorded = $(shell sed -n 's/^FACTORY_SANDBOX=//p' $(1) 2>/dev/null | tail -n 1)
SANDBOX_RECORDED := $(if $(wildcard .env),$(call sandbox_recorded,.env),1)
SANDBOX_MODE := $(if $(filter on,$(SANDBOX)),1,$(if $(filter off,$(SANDBOX)),,$(filter 1,$(SANDBOX_RECORDED))))
SANDBOX_LEGACY := $(if $(SANDBOX)$(SANDBOX_RECORDED),,1)
# Turning the sandbox off first stops the stack with the overlay, which also
# removes the gateway and its control network.
SANDBOX_LEAVE := $(and $(filter off,$(SANDBOX)),$(filter 1,$(call sandbox_recorded,.env)))
SANDBOX_FILES := $(if $(filter 1,$(call sandbox_recorded,.env)), -f docker-compose.yaml -f docker-compose.sandbox.yaml)
SANDBOX_NEEDS_DOCKER = Sandbox mode needs a Linux Docker daemon and its socket at /var/run/docker.sock, which the Worker uses to start each job'"'"'s sandbox. Fix Docker, or run `make up SANDBOX=off` to run agents inside the Worker without a sandbox.
UP_COMPOSE := $(COMPOSE)$(if $(filter 1,$(PUBLIC_MODE))$(filter 1,$(SANDBOX_MODE)), -f docker-compose.yaml$(if $(filter 1,$(PUBLIC_MODE)), -f docker-compose.public.yaml)$(if $(filter 1,$(SANDBOX_MODE)), -f docker-compose.sandbox.yaml))
SANDBOX_CHECK = case "$(SANDBOX)" in ""|on|off) ;; *) echo 'SANDBOX must be on or off.' >&2; exit 2 ;; esac
# pin NAME prints the ID of NAME's image, which pins it with either of Docker's
# image stores: the ID hashes the image's content, so it is as strong as a
# registry digest, which a local build does not have in the classic store. It
# also tags the image REPOSITORY:pin-<short ID>, because rebuilding NAME from
# changed sources removes or unnames the old image, and the stack that pinned
# it keeps running it.
PIN_IMAGE = pin() { id="$$(docker image inspect --format '{{.Id}}' "$$1")" && repo="$${1%@*}" && \
	  case "$${repo\#\#*/}" in *:*) repo="$${repo%:*}" ;; esac && \
	  docker tag "$$id" "$$repo:pin-$$(printf %.12s "$${id\#sha256:}")" && echo "$$id"; }
# A literal "#" for use inside function calls, where Make 3.81 (macOS) would
# otherwise start a comment.
HASH := \#
# unpin REF removes the pin tags of a stack's previous sandbox image unless a
# container, such as another stack's Worker, is labelled with it.
unpin = $(if $(1),ref='$(1)'; id="$${ref$(HASH)*@}"; [ -n "$$(docker ps --all --quiet --filter "label=factory.sandbox.image=$$ref")" ] || \
	  docker image inspect --format '{{range .RepoTags}}{{println .}}{{end}}' "$$ref" 2>/dev/null | \
	  grep -x "[^@]*:pin-$$(printf %.12s "$${id$(HASH)sha256:}")" | xargs -r docker image rm >/dev/null || true)
SANDBOX_PINNED := $(shell sed -n 's/^FACTORY_SANDBOX_IMAGE=//p' .env 2>/dev/null | tail -n 1)
# The sandboxed Worker joins the group that owns the Docker socket as Docker
# itself sees it, which differs from the host's on Docker Desktop.
sandbox_init_args = $(PIN_IMAGE); sandbox_image="$$(pin '$(1)')"; \
	  docker_gid="$$(docker run --rm --mount type=bind,source=/var/run/docker.sock,target=/var/run/docker.sock --entrypoint stat factory-agent-worker:local -c %g /var/run/docker.sock)" || docker_gid=; \
	  [ -n "$$docker_gid" ] || { echo '$(SANDBOX_NEEDS_DOCKER)' >&2; exit 2; }; \
	  sandbox_args="--sandbox-image $$sandbox_image --docker-gid $$docker_gid$(2)"
# docker-compose.public.yaml uses the !override tag, added in Compose 2.24.4.
PUBLIC_CHECK = public="$${FACTORY_PUBLIC:-$(if $(filter off,$(value SHARE)),0,$$(sed -n 's/^\(export \)*FACTORY_PUBLIC=//p' .env 2>/dev/null | tail -n 1))}"; \
	case "$$public" in \
	""|0) ;; \
	1) $(if $(filter off,$(value SHARE)),echo 'Unset FACTORY_PUBLIC before turning sharing off.' >&2; exit 2;) version="$$($(COMPOSE) version --short 2>/dev/null)"; version="$${version\#v}"; \
	   if ! printf '2.24.4\n%s\n' "$$version" | sort -V -C; then echo "Public mode needs Docker Compose 2.24.4 or later; this is $${version:-an unknown version}." >&2; exit 2; fi; \
	   bind="$${FACTORY_UI_BIND:-$$(sed -n 's/^FACTORY_UI_BIND=//p' .env 2>/dev/null | tail -n 1)}"; bind="$(if $(value SHARE),0.0.0.0,$${bind:-127.0.0.1})"; \
	   case "$$bind" in 127.*|localhost|::1) echo "Public mode with FACTORY_UI_BIND=$$bind is reachable only from this device; set FACTORY_UI_BIND=0.0.0.0." >&2 ;; esac ;; \
	*) echo 'FACTORY_PUBLIC must be 0 or 1 (no quotes).' >&2; exit 2 ;; \
	esac

# Share only the names of environment variables with docker run, not their
# values on the command line. Validate before a sandbox switch can stop the stack.
ifneq ($(value SHARE),)
override SHARE := $(value SHARE)
export SHARE
SHARE_ENV := --env FACTORY_UI_HOSTNAME --env FACTORY_UI_BIND --env FACTORY_PUBLIC --env FACTORY_UI_PORT --env FACTORY_RUNTIME_DIR \
	--env FACTORY_ADMIN_USERNAME --env FACTORY_ADMIN_PASSWORD_FILE --env FACTORY_ADMIN_PASSWORD
endif
COMPOSE_INIT = docker run --rm --user "$$(id -u):$$(id -g)" --env FACTORY_IMAGE_ROLE= --env HOME=/tmp$(if $(SHARE_ENV), $(SHARE_ENV)) \
		--volume "$(CURDIR):$(CURDIR)" --workdir "$(CURDIR)" \
		$(if $(PI_SOURCE),--volume "$(PI_SOURCE):/pi-source:ro") \
		--entrypoint /factory factory-agent-worker:local compose init$(if $(SHARE_ENV), --share="$$SHARE")
INIT_STACK = $(if $(filter 1,$(SANDBOX_MODE)),set -e; $(call sandbox_init_args,$(SANDBOX_IMAGE));) $(COMPOSE_INIT) --harness $(HARNESS) \
		$(if $(PI_SOURCE),--pi-dir /pi-source) $(if $(filter 1,$(SANDBOX_MODE)),,$(if $(CLAUDE_LOGIN),--claude-credentials "$(abspath $(CLAUDE_LOGIN))")) $$sandbox_args
START_STACK = env -u POSTGRES_PASSWORD $(UP_COMPOSE) up --build --detach --wait$(if $(filter 1,$(SANDBOX_MODE)), || { echo 'The sandboxed stack did not start; see `make logs`. To run agents inside the Worker instead: make up SANDBOX=off' >&2; exit 1; })

# Copy only the public certificate, and keep the last good copy if this fails.
EXPORT_ROOT_CERT = cert=.local/factory-runtime/factory-root-ca.crt; src=ui:/data/caddy/pki/authorities/local/root.crt; \
	if tmp="$$(mktemp "$$cert.XXXXXX")" && $(COMPOSE) cp "$$src" "$$tmp" && chmod 600 "$$tmp" && mv -f "$$tmp" "$$cert"; then \
	    printf 'Root certificate: %s\n' "$$cert"; \
	else rm -f "$$tmp"; printf 'Could not export the certificate. Run: docker compose cp %s %s\n' "$$src" "$$cert"; fi; \
	printf 'To trust the certificate, see docs/guides/share-factory.md$(HASH)trust-the-certificate\n'
# A shared Factory keeps its own name in the address on later plain starts.
PRINT_ADDRESS = name="$${FACTORY_UI_HOSTNAME:-$$(sed -n 's/^\(export \)*FACTORY_UI_HOSTNAME=//p' .env | tail -n 1)}"; \
	port="$${FACTORY_UI_PORT:-$$(sed -n 's/^\(export \)*FACTORY_UI_PORT=//p' .env | tail -n 1)}"; \
	printf '\nFactory is running at https://%s:%s/ui\n' "$${name:-localhost}" "$${port:-8443}"

up:
	@if [ -n "$(PI_DIR)" ] && [ -z "$(PI_SOURCE)" ]; then echo "PI_DIR $(PI_DIR) is not a directory" >&2; exit 2; fi
	@$(PUBLIC_CHECK)
	@$(SANDBOX_CHECK)
	@$(if $(filter 1,$(SANDBOX_MODE)),[ "$$(docker info --format '{{.OSType}}' 2>/dev/null)" = linux ] || { echo '$(SANDBOX_NEEDS_DOCKER)' >&2; exit 2; })
ifneq ($(SHARE_ENV),)
	docker build --quiet --target agent-worker --tag factory-agent-worker:local . >/dev/null
	@$(COMPOSE_INIT) --check-share
endif
	$(if $(SANDBOX_LEAVE),$(COMPOSE) -f docker-compose.yaml -f docker-compose.sandbox.yaml down)
ifeq ($(SHARE_ENV),)
	docker build --quiet --target agent-worker --tag factory-agent-worker:local . >/dev/null
endif
	$(if $(filter 1,$(SANDBOX_MODE)),$(MAKE) --no-print-directory sandbox-agent-image)
ifneq ($(SHARE_ENV),)
	@set -e; notice="$$($(INIT_STACK))"; $(START_STACK); printf '\n%s\n' "$$notice"
	@$(call unpin,$(SANDBOX_PINNED))
ifeq ($(SHARE),off)
	@$(PRINT_ADDRESS)
else ifneq ($(PUBLIC_MODE),1)
	@$(EXPORT_ROOT_CERT)
endif
else
	$(INIT_STACK)
	$(START_STACK)
	@$(call unpin,$(SANDBOX_PINNED))
ifeq ($(PUBLIC_MODE),1)
	@name="$${FACTORY_UI_HOSTNAME:-$$(sed -n 's/^FACTORY_UI_HOSTNAME=//p' .env)}"; printf '\nFactory is running at https://%s/ui\n' "$$name"
else
	@$(PRINT_ADDRESS)
endif
	@if [ ! -e .local/factory-runtime/setup/web-passwords.json ]; then printf 'Open it to start.\n'; fi
endif
ifeq ($(SANDBOX_LEGACY),1)
	@printf '\nThis stack runs agents inside the Worker, with no sandbox. `make up SANDBOX=on` switches it.\n'
endif
ifeq ($(SANDBOX_MODE)$(filter claude,$(HARNESS)),1claude)
	@printf '\n%s\n' 'Sandbox is on. Your Claude Code login (~/.claude/.credentials.json) is not used inside it. Paste an Anthropic API key in Factory under Users > Agents, or run `claude setup-token`, set CLAUDE_CODE_OAUTH_TOKEN for the Worker and list it under sandbox.logins (docs/guides/sandbox-login.md); job code can read that token. To run agents inside the Worker instead: make up SANDBOX=off'
endif

watch:
	$(COMPOSE) $(or $(strip $(SANDBOX_FILES)),-f docker-compose.yaml) -f docker-compose.dev.yaml up --build --watch

down:
	$(COMPOSE)$(SANDBOX_FILES) down

logs:
	$(COMPOSE)$(SANDBOX_FILES) logs --follow

# Back up the Compose stack to one private file, and restore it. They run the
# Factory CLI on the host; without Go and pnpm installed, Docker builds it.
DESTINATION ?=
BACKUP ?=
REPLACE ?=
RECOVER ?=
.PHONY: backup restore host-cli
host-cli:
	@if command -v go >/dev/null && command -v pnpm >/dev/null; then $(MAKE) --no-print-directory build; else \
	  case "$$(uname -m)" in arm64|aarch64) arch=arm64 ;; *) arch=amd64 ;; esac; \
	  docker build --quiet --target cli --platform "$$(uname -s | tr '[:upper:]' '[:lower:]')/$$arch" --output type=local,dest=bin . >/dev/null; fi

backup: host-cli
	@./bin/factory compose backup $(if $(DESTINATION),--destination "$(patsubst ~%,$(HOME)%,$(DESTINATION))")

restore:
	@[ -n "$(BACKUP)$(filter 1,$(RECOVER))" ] || { echo 'Name the backup file: make restore BACKUP=~/factory-backups/<file>.tar.gz' >&2; exit 2; }
	@$(MAKE) --no-print-directory host-cli
	@./bin/factory compose restore $(if $(filter 1,$(RECOVER)),--recover,$(if $(filter 1,$(REPLACE)),--replace) "$(patsubst ~%,$(HOME)%,$(BACKUP))")

container-build:
	version=$$(git describe --tags --always --dirty 2>/dev/null || echo dev); \
	docker compose -f docker-compose.yaml build --build-arg VERSION=$$version controller worker ui

# Compose contract: the database password is required, and only the UI
# publishes a port. Needs Docker and jq; no containers are started.
CHECK_COMPOSE_IMAGES = .[0] as $$source | $$source.services as $$s | \
  ([$$s | to_entries[] | select(.value.ports) | .key] == ["ui"]) and \
  ($$s.controller.image == "factory-controller:local") and ($$s.worker.image == "factory-agent-worker:local") and \
  ($$s.ui.image == "factory-static-web:local") and ($$s.gateway == null or $$s.gateway.image == $$s.controller.image) and \
  (.[1] == ($$source | .services.controller.image = "controller:check" | .services.worker.image = "worker:check" | \
    .services.ui.image = "ui:check" | if .services.gateway then .services.gateway.image = "controller:check" else . end))

# deploy/compose is a file of its own, so it must keep what matters the same as the stack from a checkout:
# .[0] is that stack with its sandbox, .[1] deploy/compose alone and .[2] deploy/compose behind a proxy.
# `wanted` holds every difference in who a service runs as, which folders it sees, and what it waits for.
CHECK_DEPLOY_COMPOSE = def part($$s): .services[$$s] | {user, networks, health: .healthcheck.test, \
    after: ((.depends_on // {}) | map_values(.condition)), \
    mounts: ([.volumes[]? | {(.target): ((.source | sub(".*/(factory-runtime|deploy/compose/data|deploy/compose)/"; "")) + (if .read_only then ":ro" else "" end))}] | add)}; \
  def parts: . as $$c | [["postgres", "controller", "gateway", "worker", "ui"][] | {(.): (. as $$s | $$c | part($$s))}] | add; \
  def wanted: {prepare: "service_completed_successfully"} as $$made | parts | \
    .postgres.after += $$made | .controller.after += $$made | .gateway.after += $$made | \
    .postgres.mounts = {"/var/lib/postgresql": "postgres", "/run/factory-secrets": "postgres-secret:ro"} | \
    .gateway.mounts = {"/etc/factory": "gateway:ro", "/run/factory-secrets": "gateway-secret:ro"} | \
    .ui.mounts = {"/data": "caddy"} | \
    .worker.user = "0:0" | del(.worker.mounts["/var/lib/factory/claude/.credentials.json"]); \
  def mount($$s; $$folder; $$target): .services[$$s].volumes |= (map(select(.target != $$target)) + [{source: $$folder, target: $$target, read_only: true}]); \
  .[0] as $$a | .[1] as $$d | .[2] as $$p | \
  all($$d, $$p; parts == ($$a | wanted)) and \
  all(($$d | mount("ui"; "shared"; "/shared")), ($$d | mount("gateway"; "shared"; "/run/factory-secrets")), ($$d | mount("worker"; "controller"; "/controller")); parts != ($$a | wanted)) and \
  ([$$d.services[] | select(.build)] == []) and \
  ([$$d.services[].image] | unique == ["postgres:18", "registry.test/factory-controller:v9", "registry.test/factory-sandbox-agent:v9", "registry.test/factory-ui:v9", "registry.test/factory-worker:v9"]) and \
  ($$d.services.postgres.image == $$a.services.postgres.image) and \
  ([$$d.services | to_entries[] | select(.value.ports) | .key] == ["ui"]) and \
  ([$$d.services | to_entries[] | select(any(.value.volumes[]?; .source == "/var/run/docker.sock")) | .key] == ["prepare", "worker"]) and \
  ($$d.services.prepare.network_mode == "none") and ($$d.networks["sandbox-control"].internal) and ($$d.networks.web.ipam.config[0].gateway == "10.213.0.33") and \
  ($$d.services.gateway.entrypoint == $$a.services.gateway.entrypoint) and \
  ($$a.services.worker.environment == ($$d.services.worker.environment | del(.FACTORY_UID, .FACTORY_GID))) and \
  all($$d, $$p; .services.controller.environment | .FACTORY_SIGN_IN == "required" and .FACTORY_WEB_FRONT_HOST == "ui" and .FACTORY_ADMIN_USERNAME == "admin") and \
  ($$d.services.controller.environment.FACTORY_PUBLIC == "" and $$p.services.controller.environment.FACTORY_PUBLIC == "1") and \
  ($$d.services.ui.command[3] == "/etc/caddy/Caddyfile" and $$p.services.ui.command[3] == "/etc/caddy/ingress.Caddyfile") and \
  ($$d.services.ui.ports[0].target == 443 and $$p.services.ui.ports[0].target == 8443) and \
  ($$p.services.ui.environment.FACTORY_HTTP_PORT == "8443" and $$p.services.ui.environment.FACTORY_INGRESS_ADDRESSES == "192.168.1.5")

.PHONY: kubernetes-check
kubernetes-check:
	FACTORY_REQUIRE_KUBECTL=1 go test -count=1 -run TestKubernetes ./internal/localstack

.PHONY: compose-check
compose-check:
	@! POSTGRES_PASSWORD= $(COMPOSE) --env-file /dev/null -f docker-compose.yaml config --quiet 2>/dev/null || { echo 'Compose accepts an empty POSTGRES_PASSWORD' >&2; exit 1; }
	@POSTGRES_PASSWORD=check $(COMPOSE) --env-file /dev/null -f docker-compose.yaml config --format json \
		| jq -e '[.services | to_entries[] | select(.value.ports) | .key] == ["ui"]' >/dev/null || { echo 'A service other than ui publishes a port' >&2; exit 1; }
	@POSTGRES_PASSWORD=check $(COMPOSE) --env-file /dev/null -f docker-compose.yaml -f docker-compose.dev.yaml config --quiet
	@# Public mode publishes only the UI, on ports 80 and 443 with the public Caddyfile, and tells the Controller.
	@POSTGRES_PASSWORD=check FACTORY_UI_HOSTNAME=factory.example.com $(COMPOSE) --env-file /dev/null -f docker-compose.yaml -f docker-compose.public.yaml config --format json \
		| jq -e '([.services | to_entries[] | select(.value.ports) | .key] == ["ui"]) and ([.services.ui.ports[] | .published] == ["80", "443"]) and (.services.ui.command | index("/etc/caddy/public.Caddyfile")) != null and .services.controller.environment.FACTORY_PUBLIC == "1"' >/dev/null || { echo 'docker-compose.public.yaml must publish only the ui ports 80 and 443 with the public Caddyfile and set FACTORY_PUBLIC for the Controller' >&2; exit 1; }
	@# Sandbox mode adds the gateway, which publishes nothing, stays off the web network and has its own
	@# address on the control network, as has the Worker; only the Worker gets the Docker socket.
	@POSTGRES_PASSWORD=check FACTORY_GATEWAY_CONTAINER=factory-gateway-check FACTORY_SANDBOX_SUBNET=10.213.0.16/28 FACTORY_GATEWAY_IP=10.213.0.18 FACTORY_WORKER_IP=10.213.0.19 FACTORY_DOCKER_GID=999 FACTORY_SANDBOX_IMAGE=check \
	  $(COMPOSE) --env-file /dev/null -f docker-compose.yaml -f docker-compose.sandbox.yaml config --format json \
		| jq -e '([.services | to_entries[] | select(.value.ports) | .key] == ["ui"]) and ((.services.gateway.networks | keys) == ["default", "sandbox-control"]) and (.services.gateway.networks["sandbox-control"].ipv4_address == "10.213.0.18") and ((.services.worker.networks | keys) == ["default", "sandbox-control"]) and (.services.worker.networks["sandbox-control"].ipv4_address == "10.213.0.19") and .networks["sandbox-control"].internal and ([.services | to_entries[] | select(any(.value.volumes[]?; .source == "/var/run/docker.sock")) | .key] == ["worker"]) and (.services.worker.group_add == ["999"])' >/dev/null \
		|| { echo 'docker-compose.sandbox.yaml must keep the gateway unpublished and off the web network, give it and the Worker each a fixed control address, and give only the Worker the Docker socket' >&2; exit 1; }
	@POSTGRES_PASSWORD=check FACTORY_GATEWAY_CONTAINER=factory-gateway-check FACTORY_SANDBOX_SUBNET=10.213.0.16/28 FACTORY_GATEWAY_IP=10.213.0.18 FACTORY_WORKER_IP=10.213.0.19 FACTORY_DOCKER_GID=999 FACTORY_SANDBOX_IMAGE=check \
	  $(COMPOSE) --env-file /dev/null -f docker-compose.yaml -f e2e/compose.yaml -f docker-compose.sandbox.yaml -f e2e/compose.sandbox.yaml config --quiet
	@# Switching to published images must change only the Factory image names.
	@set -eu; export POSTGRES_PASSWORD=check FACTORY_UI_HOSTNAME=factory.example.com \
	  FACTORY_GATEWAY_CONTAINER=factory-gateway-check FACTORY_SANDBOX_SUBNET=10.213.0.16/28 \
	  FACTORY_GATEWAY_IP=10.213.0.18 FACTORY_WORKER_IP=10.213.0.19 FACTORY_DOCKER_GID=999 FACTORY_SANDBOX_IMAGE=check; \
	  render() { $(COMPOSE) --env-file /dev/null -f docker-compose.yaml "$$@" config --format json; }; \
	  check() { \
	    local_config="$$(render "$$@")"; \
	    published="$$(FACTORY_CONTROLLER_IMAGE=controller:check FACTORY_WORKER_IMAGE=worker:check FACTORY_UI_IMAGE=ui:check render "$$@")"; \
	    printf '%s\n' "$$local_config" "$$published" | jq -es '$(CHECK_COMPOSE_IMAGES)' >/dev/null \
	      || { echo "Unexpected Compose images, ports or settings: docker-compose.yaml $$*" >&2; exit 1; }; \
	  }; \
	  check; check -f docker-compose.sandbox.yaml; check -f docker-compose.public.yaml; \
	  check -f docker-compose.public.yaml -f docker-compose.sandbox.yaml
	@# The stack from ready-made images: only the name is left to set, and it agrees with the one above.
	@$(COMPOSE) --env-file deploy/compose/.env.example -f deploy/compose/compose.yaml config --quiet 2>&1 | grep -q 'Set FACTORY_UI_HOSTNAME in .env' || { echo 'deploy/compose must ask for FACTORY_UI_HOSTNAME' >&2; exit 1; }
	@set -eu; export POSTGRES_PASSWORD=check FACTORY_UID=1000 FACTORY_GID=1000 FACTORY_GATEWAY_CONTAINER=factory-gateway-check FACTORY_SANDBOX_SUBNET=10.213.0.16/28 \
	  FACTORY_GATEWAY_IP=10.213.0.18 FACTORY_WORKER_IP=10.213.0.19 FACTORY_DOCKER_GID=999 FACTORY_SANDBOX_IMAGE=check FACTORY_UI_HOSTNAME=factory.example.com; \
	  deploy() { env "$$@" FACTORY_REGISTRY=registry.test FACTORY_VERSION=v9 $(COMPOSE) --env-file deploy/compose/.env.example -f deploy/compose/compose.yaml config --format json; }; \
	  { $(COMPOSE) --env-file /dev/null -f docker-compose.yaml -f docker-compose.sandbox.yaml config --format json; \
	    deploy FACTORY_PROXY_ADDRESS=; deploy FACTORY_PROXY_ADDRESS=192.168.1.5; } | jq -es '$(CHECK_DEPLOY_COMPOSE)' >/dev/null \
	    || { echo 'deploy/compose/compose.yaml no longer agrees with docker-compose.yaml, or publishes or shares too much; see CHECK_DEPLOY_COMPOSE' >&2; exit 1; }
	@FACTORY_UI_HOSTNAME=factory.example.com FACTORY_WORKER_PORT=19090 $(COMPOSE) --env-file deploy/compose/.env.example -f deploy/compose/compose.yaml -f deploy/compose/compose.host-worker.yaml config --format json \
		| jq -e '.services | .worker.scale == 0 and .gateway.scale == 0 and (.controller.ports | length == 1 and .[0].host_ip == "127.0.0.1" and .[0].published == "19090" and .[0].target == 8080) and (["/run/factory-secrets", "/var/lib/factory/checkouts/local", "/var/lib/factory/projects"] - [.worker.volumes[] | select(.type == "bind").target] == [])' >/dev/null || { echo 'Host Worker mode must stop the Worker and gateway and publish the Controller only on loopback' >&2; exit 1; }
	@# Sandbox mode, from dry runs in a scratch copy: make up turns it on without an .env, keeps an .env from
	@# before that default native with a notice, and otherwise follows SANDBOX, then FACTORY_SANDBOX; down,
	@# logs and watch follow .env, and e2e only SANDBOX. A "!" pattern must not appear.
	@set -eu; dir="$$(mktemp -d)"; trap 'rm -rf "$$dir"' EXIT; cp Makefile "$$dir/"; touch "$$dir/login.json"; \
	  expect() { env="$$1" sandbox="$$2" goal="$$3"; shift 3; rm -f "$$dir/.env"; \
	    [ "$$env" = none ] || printf 'POSTGRES_PASSWORD=check\n%s\n' "$$env" >"$$dir/.env"; \
	    out="$$(MAKEFLAGS= $(MAKE) --no-print-directory -n -C "$$dir" HARNESS=claude CLAUDE_CREDENTIALS="$$dir/login.json" SANDBOX="$$sandbox" $$goal)"; \
	    for want in "$$@"; do case "$$want" in \
	      !*) ! printf '%s\n' "$$out" | grep -qF -- "$${want#!}" ;; \
	      *) printf '%s\n' "$$out" | grep -qF -- "$$want" ;; \
	    esac || { echo "make $$goal SANDBOX=$$sandbox with .env $$env: expected $$want" >&2; exit 1; }; done; }; \
	  expect none '' up 'docker-compose.sandbox.yaml up --build' --sandbox-image 'docker info' 'Your Claude Code login' '!--claude-credentials' '!with no sandbox'; \
	  expect none '' 'up SHARE=factory.home.arpa' --share --check-share 'root.crt' '!root.key' '!docker-compose.public.yaml'; \
	  expect none '' 'up SHARE=factory.example.com FACTORY_PUBLIC=1' --share 'docker-compose.public.yaml' '!root.crt'; \
	  expect FACTORY_PUBLIC=1 '' 'up SHARE=off' --share '!docker-compose.public.yaml' '!root.crt'; \
	  expect FACTORY_PUBLIC=1 '' 'up SHARE=factory.example.com' --share 'docker-compose.public.yaml' '!root.crt'; \
	  expect 'export FACTORY_PUBLIC=1' '' 'up SHARE=factory.example.com' --share 'docker-compose.public.yaml' '!root.crt'; \
	  expect FACTORY_PUBLIC=1 '' 'up SHARE=factory.example.com FACTORY_PUBLIC=0' --share 'root.crt' '!docker-compose.public.yaml'; \
	  expect FACTORY_PUBLIC=1 '' up 'docker-compose.public.yaml' '!--share' '!root.crt'; \
	  expect none '' 'up HARNESS=codex' 'docker-compose.sandbox.yaml up --build' '!Your Claude Code login'; \
	  expect FACTORY_UI_PORT=8443 '' up '!docker-compose.sandbox.yaml' '!--sandbox-image' '!docker info' 'with no sandbox' --claude-credentials '!Your Claude Code login'; \
	  expect FACTORY_SANDBOX=0 '' up '!docker-compose.sandbox.yaml' '!with no sandbox' --claude-credentials; \
	  expect FACTORY_SANDBOX=1 '' up 'docker-compose.sandbox.yaml up --build' '!with no sandbox' '!--claude-credentials'; \
	  expect FACTORY_SANDBOX=1 off up 'docker-compose.sandbox.yaml down' '!docker-compose.sandbox.yaml up' '!--sandbox-image' '!with no sandbox'; \
	  expect FACTORY_SANDBOX=0 on up 'docker-compose.sandbox.yaml up --build' --sandbox-image; \
	  expect FACTORY_UI_PORT=8443 on up 'docker-compose.sandbox.yaml up --build' '!with no sandbox'; \
	  expect FACTORY_SANDBOX=1 '' 'down logs' 'docker-compose.sandbox.yaml down' 'docker-compose.sandbox.yaml logs'; \
	  expect FACTORY_SANDBOX=0 '' 'down logs' '!docker-compose.sandbox.yaml'; \
	  expect FACTORY_UI_PORT=8443 '' 'down logs' '!docker-compose.sandbox.yaml'; \
	  expect FACTORY_SANDBOX=1 '' watch 'docker-compose.sandbox.yaml -f docker-compose.dev.yaml up --build --watch'; \
	  expect FACTORY_SANDBOX=0 '' watch 'compose -f docker-compose.yaml -f docker-compose.dev.yaml up --build --watch' '!docker-compose.sandbox.yaml'; \
	  expect none '' e2e-up '!docker-compose.sandbox.yaml' '!--sandbox-image'; \
	  expect none on e2e-up 'docker-compose.sandbox.yaml' --sandbox-image

# End-to-end suite: a disposable stack with a fake model, driven by Playwright
# in Docker. See e2e/README.md. A failed run leaves the stack up for
# inspection; `make e2e-down` removes it.
.PHONY: e2e e2e-run e2e-up e2e-down e2e-logs e2e-tour e2e-sample e2e-sample-logs
E2E_PROJECT ?= factory-e2e
E2E_PORT ?= 18444
E2E_DIR = $(CURDIR)/.local/e2e
E2E_ENV = env -u POSTGRES_PASSWORD FACTORY_UI_PORT=$(E2E_PORT)
# Only SANDBOX=on picks the sandbox lane, unlike make up. The env file records
# the lane the current stack runs, which e2e-down cleans up and e2e-up replaces.
E2E_SANDBOX := $(if $(filter on,$(SANDBOX)),1)
E2E_RECORDED_SANDBOX = $(filter 1,$(call sandbox_recorded,$(E2E_DIR)/.env))
E2E_PINNED := $(shell sed -n 's/^FACTORY_SANDBOX_IMAGE=//p' $(E2E_DIR)/.env 2>/dev/null | tail -n 1)
E2E_COMPOSE_ARGS = $(COMPOSE) --project-name $(E2E_PROJECT) --env-file $(E2E_DIR)/.env -f docker-compose.yaml -f e2e/compose.yaml$(if $(filter 1,$(E2E_SANDBOX)), -f docker-compose.sandbox.yaml -f e2e/compose.sandbox.yaml)
# Its own tag, so rebuilding it never replaces the image another stack pinned.
E2E_SANDBOX_IMAGE = $(if $(E2E_SAMPLE),$(E2E_SAMPLE_IMAGE),factory-sandbox-agent-e2e:local)
# Factory believes the agent versions of an image only under its published name. This one is built here from the same
# Dockerfile, so a run of the sample feature can record them.
E2E_SAMPLE_IMAGE = ghcr.io/leehosanganson/factory-sandbox-agent:e2e-sample
# Which agents are on the Worker. The sample feature needs both.
E2E_HARNESSES = $(HARNESS)
ifdef E2E_SAMPLE
E2E_HARNESSES = claude,pi
endif
# The sandboxed stack's Worker labels its sandbox containers and networks with its ID.
E2E_SANDBOX_LABEL = label=factory.sandbox.worker=$$(sed -n 's/^ *"worker_id": "\(.*\)",*$$/\1/p' $(E2E_DIR)/runtime/worker/remote-worker.json)
# Most specs exercise account setup and sign-in; @sign-in-off runs last with the Compose default.
E2E_COMPOSE = $(E2E_ENV) FACTORY_SIGN_IN=required $(E2E_COMPOSE_ARGS)
# CI throws the image away after the run, so it does not spend a minute on compressing the coding agents.
E2E_WORKER_IMAGE = --tag factory-agent-worker:local
ifdef CI
E2E_WORKER_IMAGE = --output type=image,name=factory-agent-worker:local,compression=uncompressed
endif
# Playwright shares the UI container's network, so https://localhost is Caddy
# on Linux and Docker Desktop alike.
E2E_PLAYWRIGHT = docker run --rm --init --ipc=host --network container:$(E2E_PROJECT)-ui-1 --user "$$(id -u):$$(id -g)" --env HOME=/tmp \
	--env E2E_MODEL_IP="$$(docker inspect -f '{{(index .NetworkSettings.Networks "$(E2E_PROJECT)_web").IPAddress}}' $(E2E_PROJECT)-model-1)" \
	--env E2E_GITHUB_IP="$$(docker inspect -f '{{(index .NetworkSettings.Networks "$(E2E_PROJECT)_web").IPAddress}}' $(E2E_PROJECT)-github-fake-1)" \
	--env E2E_BASE_URL=https://localhost --env E2E_RUNTIME=/work/.local/e2e/runtime --env E2E_HARNESS=$(HARNESS) --env E2E_TOUR=$(E2E_TOUR) --env E2E_SANDBOX=$(E2E_SANDBOX) \
	--volume "$(CURDIR):/work" --workdir /work/e2e $(PLAYWRIGHT_IMAGE)

e2e:
	@{ $(MAKE) --no-print-directory e2e-run$(if $(E2E_SAMPLE), && $(MAKE) --no-print-directory e2e-sample-logs); } || { echo 'E2E failed; stack left running at https://localhost:$(E2E_PORT). Report: e2e/report. Logs: make e2e-logs. Clean up: make e2e-down' >&2; exit 1; }
	@$(MAKE) --no-print-directory e2e-down

# One ticket through build, check, correction and approval. Claude Code and Pi are both on the Worker: HARNESS builds and
# the other one checks.
e2e-sample:
	@$(MAKE) --no-print-directory e2e SANDBOX=on E2E_SAMPLE=1

# No service may log a stand-in key. The fake model and the fake GitHub check the keys, but never log them either. This
# names the service and never prints the line.
E2E_KEYS = -F -e fake-key -e fake-model-key -e e2e-fake-github-token -e e2e-operator-password
e2e-sample-logs:
	@$(E2E_COMPOSE) logs --no-color >"$(E2E_DIR)/sample.log"
	@test -s "$(E2E_DIR)/sample.log" || { echo 'The services have no logs to search' >&2; exit 1; }
	@found=0; grep -q $(E2E_KEYS) "$(E2E_DIR)/sample.log" || found=$$?; case $$found in \
	  0) echo 'A key or password is in the log of:' >&2; grep $(E2E_KEYS) "$(E2E_DIR)/sample.log" | cut -d ' ' -f 1 | sort -u >&2; exit 1 ;; \
	  1) ;; \
	  *) echo 'The logs could not be searched' >&2; exit 1 ;; \
	esac

# The same suite, saving a screenshot of each step to .local/tour for review.
e2e-tour:
	rm -rf .local/tour && mkdir -p .local/tour
	@$(MAKE) --no-print-directory e2e E2E_TOUR=/work/.local/tour
	@echo "Screenshots: .local/tour"

e2e-run: e2e-up
	@# The Worker runs agent code; it must not reach the ui proxy that first-run setup trusts.
	$(E2E_COMPOSE) exec -T worker sh -c 'getent hosts controller >/dev/null && ! getent hosts ui'
	ui_ip="$$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $(E2E_PROJECT)-ui-1)"; test -n "$$ui_ip" && \
	docker run --rm --network $(E2E_PROJECT)_default curlimages/curl:8.11.1 sh -c "curl -sf --max-time 3 -o /dev/null http://controller:8080/healthz && ! curl -sk --max-time 3 -o /dev/null https://$$ui_ip/ui"
ifeq ($(E2E_SANDBOX),1)
	@# Every agent run starts a sandbox container, and none is left after its job.
	@set -eu; $(if $(E2E_SAMPLE),rm -f "$(E2E_DIR)/sample-jobs";) events="$$(mktemp)"; docker events --filter type=container --filter event=start --filter "$(E2E_SANDBOX_LABEL)" --format '{{index .Actor.Attributes "factory.sandbox.job"}}' >"$$events" & watcher=$$!; \
	  trap 'kill $$watcher 2>/dev/null || true; rm -f "$$events"' EXIT; \
	  $(E2E_PLAYWRIGHT) sh -c '$(CONTAINER_INSTALL) && node_modules/.bin/playwright test $(if $(E2E_SAMPLE),01,01 02 03) --grep-invert "@after-restart|@github|@sign-in-off"'; \
	  $(E2E_PLAYWRIGHT) node_modules/.bin/playwright test --grep $(if $(E2E_SAMPLE),@sample,@github); \
	  for attempt in $$(seq 30); do \
	    containers="$$(docker ps --all --quiet --filter "$(E2E_SANDBOX_LABEL)")"; networks="$$(docker network ls --quiet --filter "$(E2E_SANDBOX_LABEL)")"; \
	    if [ -z "$$containers$$networks" ]; then break; fi; sleep 1; \
	  done; \
	  kill $$watcher; wait $$watcher 2>/dev/null || true; \
	  started="$$(wc -l <"$$events")"; echo "Sandbox containers started: $$started"; test "$$started" -ge 3 || { echo 'Expected a sandbox container for each agent run' >&2; exit 1; }; \
	  $(if $(E2E_SAMPLE),test "$$(wc -l <"$(E2E_DIR)/sample-jobs")" -eq 4; while read -r job; do grep -qxF "$$job" "$$events" || { echo "No sandbox container started for job $$job" >&2; exit 1; }; done <"$(E2E_DIR)/sample-jobs";) \
	  test -z "$$containers$$networks" || { echo "Sandbox containers or networks left after their jobs:" $$containers $$networks >&2; exit 1; }
else
	$(E2E_PLAYWRIGHT) sh -c '$(CONTAINER_INSTALL) && node_modules/.bin/playwright test --grep-invert "@after-restart|@github|@sign-in-off|@sample"'
	$(E2E_COMPOSE) restart controller worker
	$(E2E_COMPOSE) up --detach --wait
	$(E2E_PLAYWRIGHT) node_modules/.bin/playwright test --grep @after-restart
	$(E2E_PLAYWRIGHT) node_modules/.bin/playwright test --grep @github
	$(E2E_ENV) FACTORY_SIGN_IN=off $(E2E_COMPOSE_ARGS) up --detach --wait controller
	$(E2E_PLAYWRIGHT) node_modules/.bin/playwright test --grep @sign-in-off
endif

e2e-up:
	@$(SANDBOX_CHECK)
	$(if $(filter-out $(E2E_SANDBOX),$(E2E_RECORDED_SANDBOX))$(filter-out $(E2E_RECORDED_SANDBOX),$(E2E_SANDBOX)),$(MAKE) --no-print-directory e2e-down)
	docker build --quiet --target agent-worker $(E2E_WORKER_IMAGE) . >/dev/null
	$(if $(filter 1,$(E2E_SANDBOX)),$(MAKE) --no-print-directory sandbox-agent-image SANDBOX_AGENT_IMAGE=$(E2E_SANDBOX_IMAGE))
	$(if $(filter 1,$(E2E_SANDBOX)),set -e; $(call sandbox_init_args,$(E2E_SANDBOX_IMAGE), --gateway-upstream http://model:8080);) docker run --rm --user "$$(id -u):$$(id -g)" --env FACTORY_IMAGE_ROLE= --env HOME=/tmp \
		--volume "$(CURDIR):$(CURDIR)" --workdir "$(CURDIR)" --entrypoint /factory factory-agent-worker:local \
		compose init --runtime-dir .local/e2e/runtime --env-file .local/e2e/.env --harness $(E2E_HARNESSES) $(if $(E2E_SAMPLE)$(filter pi,$(HARNESS)),--pi-dir e2e/pi) $$sandbox_args >/dev/null
	$(E2E_COMPOSE) up --build --detach --wait
	@$(call unpin,$(E2E_PINNED))

e2e-down e2e-logs: E2E_SANDBOX = $(E2E_RECORDED_SANDBOX)
e2e-down:
	@# Stop the Worker before removing its sandboxes, so it starts no more.
	$(if $(filter 1,$(E2E_SANDBOX)),if [ -f "$(E2E_DIR)/.env" ]; then $(E2E_COMPOSE) stop worker; \
	  docker ps --all --quiet --filter "$(E2E_SANDBOX_LABEL)" | xargs -r docker rm --force; fi)
	if [ -f "$(E2E_DIR)/.env" ]; then $(E2E_COMPOSE) down --volumes --remove-orphans; fi
	$(if $(filter 1,$(E2E_SANDBOX)),if [ -f "$(E2E_DIR)/.env" ]; then docker network ls --quiet --filter "$(E2E_SANDBOX_LABEL)" | xargs -r docker network rm; fi)
	@$(call unpin,$(E2E_PINNED))
	rm -rf "$(E2E_DIR)"

e2e-logs:
	$(E2E_COMPOSE) logs --no-color

# The tests make many small databases and write each step safely to disk, so a disk makes them wait. TEST_TMPDIR keeps
# their files in memory where Linux has at least 4 GB free there; what Go builds stays on the disk.
# `make test PKG=./internal/jobs` tests one package.
PKG ?= ./...
TEST_TMPDIR ?= $(shell test -w /dev/shm && test "$$(df -Pk /dev/shm | awk 'NR == 2 { print $$4 }')" -ge 4194304 && echo /dev/shm)
IN_MEMORY = $(if $(TEST_TMPDIR),GOTMPDIR="$${GOTMPDIR:-$${TMPDIR:-/tmp}}" TMPDIR="$(TEST_TMPDIR)")

test-changed:
	@set -e; export $(IN_MEMORY) GOPROXY=off GONOPROXY=none GOTOOLCHAIN=local GIT_NO_LAZY_FETCH=1 \
	  FACTORY_TEST_POSTGRES_URL= FACTORY_REQUIRE_POSTGRES_TEST=; \
	  tmp=$$(mktemp -d "$${GOTMPDIR:-$${TMPDIR:-/tmp}}/test-changed.XXXXXXXX"); trap 'rm -rf "$$tmp"' EXIT; \
	  go build -buildvcs=false -o "$$tmp/tests" ./cmd/test-changed; \
	  "$$tmp/tests" || { code=$$?; \
	    if [ "$$code" = 77 ] && [ -n "$$FACTORY_CHECK_SKIPPED" ]; then mkdir "$$FACTORY_CHECK_SKIPPED"; else exit "$$code"; fi; }

# Go runs the tests inside one package one after another. This helper divides them over the cores. FACTORY_TEST_PROCESSES
# sets how many run at the same time.
TEST_CORES = -exec $(CURDIR)/bin/test-cores
.PHONY: bin/test-cores
bin/test-cores:
	@mkdir -p bin
	@go build -o bin/test-cores ./cmd/test-cores

test: $(DASHBOARD) bin/test-cores
	$(IN_MEMORY) go test $(GO_DASHBOARD) $(TEST_CORES) $(PKG)

# Per-job sandbox images: the probe-mode helper and the agent sandbox, which
# sandbox mode runs. test-sandbox-docker runs the Docker backend's integration
# tests against both, each pinned by its image ID; make test does not need
# Docker.
SANDBOX_HELPER_IMAGE ?= factory-sandbox-helper:local
SANDBOX_AGENT_IMAGE ?= factory-sandbox-agent:local
.PHONY: sandbox-helper-image sandbox-agent-image test-sandbox-docker
sandbox-helper-image:
	docker build --quiet --target sandbox-helper --tag $(SANDBOX_HELPER_IMAGE) . >/dev/null

# Without a provenance record, which holds the build time, rebuilding unchanged
# sources keeps the image ID, so make up does not restart the Worker for it.
# It downloads five agents, so a failed build runs once more and shows why.
sandbox-agent-image:
	docker build --quiet --provenance=false --target sandbox-agent --tag $(SANDBOX_AGENT_IMAGE) . >/dev/null \
	  || docker build --progress=plain --provenance=false --target sandbox-agent --tag $(SANDBOX_AGENT_IMAGE) .

test-sandbox-docker: sandbox-helper-image sandbox-agent-image
	@set -eu; helper="$$(docker image inspect --format '{{.Id}}' '$(SANDBOX_HELPER_IMAGE)')"; \
	  agent="$$(docker image inspect --format '{{.Id}}' '$(SANDBOX_AGENT_IMAGE)')"; \
	  FACTORY_TEST_SANDBOX_IMAGE="$$helper" FACTORY_TEST_SANDBOX_AGENT_IMAGE="$$agent" go test ./internal/sandbox -run DockerIntegration -count=1 -v

# The table in workers/README.md comes from the worker.json files beside it.
.PHONY: workers-table workers-image-check
workers-table:
	FACTORY_WRITE_WORKERS_TABLE=1 go test -count=1 -run '^TestTableMatchesDescriptions$$' ./internal/workerfolder
	go test -count=1 ./internal/workerfolder

# Compares images that are already on this device with their descriptions in workers/. It builds nothing.
WORKER_IMAGES ?= factory-sandbox-agent=$(SANDBOX_AGENT_IMAGE)
workers-image-check:
	FACTORY_TEST_WORKER_IMAGES='$(WORKER_IMAGES)' go test -count=1 -run '^TestImagesMatchTheirDescriptions$$' -v ./internal/workerfolder

# The packages with a coverage floor take most of the time, so GitHub gives all others a runner of their own. Together
# the two targets test every package. The slowest come first, so that none of them runs alone at the end.
COVERAGE_PACKAGES = internal/server/runtime internal/worker/runtime internal/jobs internal/api internal/worker
test-coverage: $(DASHBOARD) bin/test-cores
	$(IN_MEMORY) go test $(GO_DASHBOARD) $(TEST_CORES) $(addprefix ./,$(COVERAGE_PACKAGES)) -coverprofile=coverage.out -count=1
	go run ./cmd/factory-coverage-gate -root . -profile coverage.out

.PHONY: test-without-coverage
test-without-coverage: $(DASHBOARD) bin/test-cores
	@set -e; module="$$(go list -m)"; packages="$$(go list $(GO_DASHBOARD) ./...)"; \
	  others="$$(echo "$$packages" | grep -vxF $(foreach package,$(COVERAGE_PACKAGES),-e "$$module/$(package)"))"; \
	  $(IN_MEMORY) go test $(GO_DASHBOARD) $(TEST_CORES) ./internal/web ./cmd/factory $$others -count=1

fmt:
	gofmt -w $$(find . -name node_modules -prune -o -name '*.go' -type f -print)

fmt-check:
	@files="$$(gofmt -l $$(find . -name node_modules -prune -o -name '*.go' -type f -print))" && test -z "$$files" || { echo "Not formatted, run make fmt: $$files" >&2; exit 1; }

# Everything quick to run before a pull request. Tests take longer and stay on their own: make test, make e2e-spec.
check:
	$(MAKE) --no-print-directory fmt-check
	go test ./internal/borders ./internal/docscheck
	$(MAKE) --no-print-directory vet
	$(MAKE) --no-print-directory lint
	$(MAKE) --no-print-directory frontend-check
	@echo 'All quick checks pass.'

vet:
	go vet ./...

# staticcheck (MIT) finds bugs, dead code and simplifications go vet misses; staticcheck.conf lists disabled checks.
STATICCHECK_VERSION ?= v0.8.2
lint:
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...

# flake.nix pins the tools. An index of its own tells when files changed, so the map is made again only then.
CODE_MAP_FLAKE := .
CODE_MAP := nix --extra-experimental-features 'nix-command flakes' develop --no-warn-dirty '$(CODE_MAP_FLAKE)' -c
CODE_MAP_FILES := -- . ':!*.json' ':!*.md' ':!*.sql' ':!*.svg'
IMPACT_BASE ?= origin/main
.PHONY: code-map code-users code-impact test-code-map
# Without --force, graphify 0.9.128 drops imports and some calls when it refreshes a map.
code-map:
	@set -e; mkdir -p bin/code-map; \
	GIT_INDEX_FILE=bin/code-map/index git add -A .; \
	state=$$(GIT_INDEX_FILE=bin/code-map/index git ls-files -s $(CODE_MAP_FILES) | git hash-object --stdin); \
	if [ ! -f bin/code-map/graph.json ] || [ "$$(cat bin/code-map/state 2>/dev/null)" != "$$state" ]; then \
	  $(CODE_MAP) true; echo 'Making the code map (about 20 seconds)' >&2; \
	  $(CODE_MAP) graphify update . --no-cluster --force > bin/code-map/log 2>&1 || { cat bin/code-map/log >&2; exit 1; }; \
	  echo "$$state" > bin/code-map/state; \
	fi

code-users:
	@test -n "$${NAME}" || { echo 'Give a name: make code-users NAME=followupStep' >&2; exit 2; }
	@$(MAKE) --no-print-directory code-map
	@$(CODE_MAP) graphify callers "$${NAME}" --graph bin/code-map/graph.json

code-impact: code-map
	@set -e; base=$$(git merge-base '$(IMPACT_BASE)' HEAD); \
	git -c core.quotePath=false diff -U0 --no-ext-diff --no-color --src-prefix=a/ --dst-prefix=b/ "$$base" $(CODE_MAP_FILES) | \
	$(CODE_MAP) jq -r --rawfile diff /dev/stdin -f '$(CODE_MAP_FLAKE)/nix/code-impact.jq' bin/code-map/graph.json

test-code-map:
	@set -eu; dir=$$(mktemp -d); trap 'rm -rf "$$dir"' EXIT; root=$$PWD; cp Makefile "$$dir"; cd "$$dir"; \
	git init -q; echo bin/ > .gitignore; \
	run() { $(MAKE) --no-print-directory CODE_MAP_FLAKE="$$root" IMPACT_BASE=HEAD "$$@"; }; \
	printf 'package example\n\nfunc target() {\n}\n\nfunc first() { target() }\n\nfunc outer() { first() }\n' > example.go; \
	run code-users NAME=target | grep -F 'first()'; \
	git add .; git -c user.name=test -c user.email=test@example.com -c commit.gpgsign=false commit --no-verify -qm start; \
	printf 'package example\n\nfunc second() { target() }\n' > second.go; \
	run code-users NAME=target | grep -F 'second()'; \
	rm second.go; \
	run code-users NAME=target > users; grep -F 'first()' users; \
	if grep -F 'second()' users; then echo 'A deleted function is still in the map' >&2; exit 1; fi; \
	run code-impact | grep -F 'No changed function'; \
	printf 'package example\n\nfunc target() {\n\tprintln()\n}\n\nfunc first() { target() }\n\nfunc outer() { first() }\n' > example.go; \
	run code-impact > impact; cat impact; \
	grep -Fx 'target()  example.go:3' impact; grep -Fx '  first()  example.go:7' impact; grep -Fx '  one step further: . 1' impact; \
	if grep -E '^(first|outer)\(\)' impact; then echo 'An unchanged function is listed' >&2; exit 1; fi; \
	git add .; git -c user.name=test -c user.email=test@example.com -c commit.gpgsign=false commit --no-verify -qm go; \
	printf 'export function Page() {\n  const row = () => 1;\n  const a = 1;\n  return row();\n}\n' > 'my page.tsx'; \
	git add .; git -c user.name=test -c user.email=test@example.com -c commit.gpgsign=false commit --no-verify -qm page; \
	printf 'export function Page() {\n  const row = () => 1;\n  const a = 1;\n  return row() + a;\n}\n' > 'my page.tsx'; \
	run code-impact > impact; cat impact; grep -F 'Page()  my page.tsx:1' impact

# govulncheck is the Go team's scanner (BSD-3); it reports only vulnerabilities the code can reach.
GOVULNCHECK_VERSION ?= v1.11.0
vulncheck:
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...
	cd frontend && pnpm audit --audit-level=high
	cd e2e && pnpm audit --audit-level=high

# Override the name for parallel test runs. No application volumes are mounted.
POSTGRES_TEST_CONTAINER ?= factory-postgres-test

test-postgres-up:
	@set -eu; \
	  docker run --detach --rm --name "$(POSTGRES_TEST_CONTAINER)" \
	    --label factory.disposable-postgres-test=true \
	    --env POSTGRES_USER=factory --env POSTGRES_PASSWORD=factory --env POSTGRES_DB=factory_test \
	    --publish 127.0.0.1::5432 --tmpfs /var/lib/postgresql \
	    --health-cmd 'pg_isready -U factory -d factory_test' \
	    --health-interval 2s --health-timeout 5s --health-retries 15 \
	    postgres:18 -c fsync=off -c synchronous_commit=off -c full_page_writes=off >/dev/null; \
	  trap 'docker rm -f "$(POSTGRES_TEST_CONTAINER)" >/dev/null 2>&1 || true' EXIT HUP INT TERM; \
	  attempts=0; \
	  until [ "$$(docker inspect --format '{{.State.Health.Status}}' "$(POSTGRES_TEST_CONTAINER)")" = healthy ]; do \
	    attempts=$$((attempts + 1)); \
	    [ "$$attempts" -lt 60 ] || { echo 'PostgreSQL test container did not become healthy' >&2; exit 1; }; \
	    sleep 1; \
	  done; \
	  trap - EXIT HUP INT TERM

test-postgres: test-postgres-up
	@set -eu; trap 'docker rm -f "$(POSTGRES_TEST_CONTAINER)" >/dev/null 2>&1 || true' EXIT HUP INT TERM; \
	  port="$$(docker port "$(POSTGRES_TEST_CONTAINER)" 5432/tcp | awk -F: '{print $$NF}')"; \
	  test -n "$$port" || { echo 'could not resolve published PostgreSQL test port' >&2; exit 1; }; \
	  FACTORY_TEST_POSTGRES_URL="postgres://factory:factory@127.0.0.1:$$port/factory_test?sslmode=disable" $(MAKE) --no-print-directory test-postgres-run

POSTGRES_TEST_PACKAGES ?= ./cmd/factory ./internal/api ./internal/jobs ./internal/server/runtime ./internal/worker/runtime ./internal/issue/poller ./internal/web
# Every test with Postgres in its name. test-cores gives each process a database of its own, because the lock of the issue
# poller and some others count for a whole database. A missing database is a failure, never a skip.
POSTGRES_TEST_RUN ?= Postgres

test-postgres-run: bin/test-cores
	@test -n "$$FACTORY_TEST_POSTGRES_URL" || { echo 'FACTORY_TEST_POSTGRES_URL is required' >&2; exit 1; }
	$(IN_MEMORY) FACTORY_REQUIRE_POSTGRES_TEST=1 go test $(TEST_CORES) $(POSTGRES_TEST_PACKAGES) -run '$(POSTGRES_TEST_RUN)' -count=1 -v -timeout=20m

test-postgres-down:
	@set -eu; \
	  label=$$(docker inspect --format '{{index .Config.Labels "factory.disposable-postgres-test"}}' "$(POSTGRES_TEST_CONTAINER)"); \
	  [ "$$label" = true ] || { echo 'refusing to remove a container without the test label' >&2; exit 1; }; \
	  docker rm -f "$(POSTGRES_TEST_CONTAINER)"

clean:
	rm -rf bin

help:
	@printf '%-20s %s\n' \
		up 'Build and start Factory locally with Claude Code; SHARE=<name> shares it, SHARE=off stops sharing; HARNESS=pi PI_DIR=~/.pi/agent uses Pi; HARNESS=codex uses OpenAI Codex; HARNESS=opencode uses OpenCode; HARNESS=gemini uses Gemini CLI; a new stack runs each job in a Docker sandbox (SANDBOX_IMAGE picks its image); SANDBOX=off runs agents inside the Worker, SANDBOX=on switches back' \
		watch 'Run the stack with rebuild-on-change (after make up)' \
		down 'Stop the stack and keep its data' \
		logs 'Follow service logs' \
		backup 'Save the whole stack in one private file in ~/factory-backups; DESTINATION=folder picks another place' \
		restore 'Restore a backup: BACKUP=file; REPLACE=1 sets an existing stack aside first; RECOVER=1 undoes or finishes an interrupted restore' \
		build 'Compile the Factory CLI' \
		frontend-dev 'Watch UI source and reload at https://127.0.0.1:5173 (requires local TLS files)' \
		frontend-build 'Compile React dashboard assets into the embedded Go asset directory' \
		desktop-check 'Check desktop formatting, lint and tests' \
		desktop-build 'Bundle Factory Desktop with the Tauri CLI' \
		check 'Run the quick checks before a pull request: formatting, borders, documentation, vet, lint and the dashboard' \
		code-impact 'List who uses each function that differs from IMPACT_BASE=origin/main (needs Nix)' \
		code-users 'List who calls a function: NAME=followupStep (needs Nix)' \
		frontend-check 'Type-check dashboard e2e tests and live contract fixtures, check that the build gives the expected files and that Git keeps none of them' \
		test-dashboard-e2e 'Run the authenticated operator dashboard browser test' \
		e2e-spec 'Run dashboard browser specs in the Playwright Docker image: SPEC=e2e/theme.spec.ts GREP=title PLAYWRIGHT_ARGS=--repeat-each=20' \
		container-build 'Build the Compose controller, Pi worker, and UI images' \
		compose-check 'Check the Compose contract: required DB password, only the UI publishes a port, the sandbox overlay, and how make up picks sandbox mode' \
		kubernetes-check 'Render the Kubernetes manifests with kubectl kustomize and check their security settings; needs no cluster' \
		e2e 'Run the end-to-end suite against a disposable stack with a fake model; HARNESS=pi, codex, opencode or gemini tests that agent; SANDBOX=on tests the sandbox' \
		e2e-up 'Start the end-to-end stack without running tests (for iterating on a spec)' \
		e2e-down 'Remove the end-to-end stack and its runtime' \
		e2e-logs 'Print the end-to-end stack'"'"'s service logs' \
		e2e-tour 'Run the end-to-end suite and save screenshots of each step to .local/tour' \
		test-changed 'Run affected unit tests offline' \
		test 'Run all Go tests' \
		sandbox-helper-image 'Build the per-job sandbox helper image' \
		sandbox-agent-image 'Build the per-job agent sandbox image' \
		test-sandbox-docker 'Run the Docker sandbox integration tests against the sandbox images' \
		workers-table 'Make the table in workers/README.md from the descriptions' \
		workers-image-check 'Compare Worker images on this device with their descriptions' \
		fmt 'Format Go source files' \
		vet 'Run go vet' \
		lint 'Run staticcheck at a pinned version' \
		vulncheck 'Scan Go and npm dependencies for known vulnerabilities (govulncheck and pnpm audit)' \
		test-postgres-up 'Start the disposable PostgreSQL 18 test service' \
		test-postgres 'Run PostgreSQL integration tests and remove the disposable container' \
		test-postgres-down 'Stop the PostgreSQL 18 test service' \
		clean 'Remove build artifacts' \
		help 'List available Make targets'

.PHONY: lint test test.release test.coverage test.coverage.autoparallel test.license.check check.generated.artifacts dev.up dev.setup dev.setup.app dev.setup.go dev.clean.go.cache dev.server dev.server.fg dev.runners dev.logs.runners doctor-local profile.cpu profile.heap profile.goroutines check.grpc.actions.status check.ee.imports simulate.usage simulate-usage db.reset.billing.trial db.reset.after.onboarding db.snapshot db.restore ensure.bun check.test.ui check.test.ui.shard check.test.ui.browser

MAKE=make
MAKEFLAGS+=--no-print-directory

# Auto-source local overrides from .env so host-side targets (e.g. profiling)
# see the same values docker compose interpolates from it. Command-line
# overrides still take precedence, and a missing .env file is ignored.
-include .env
export

DB_NAME=superplane
DB_PASSWORD=the-cake-is-a-lie
BASE_URL?=https://app.superplane.com
LOCAL_RUNNER_NETWORK?=superplane_default

# Quiet BuildKit and Compose progress in CI. Use DEBUG=1 for full logs.
COMPOSE_PROGRESS := auto
COMPOSE_UP_EXTRA :=
ifeq ($(DEBUG),1)
export BUILDKIT_PROGRESS := plain
COMPOSE_PROGRESS := plain
else
export BUILDKIT_PROGRESS := quiet
ifneq ($(strip $(CI)),)
COMPOSE_PROGRESS := quiet
COMPOSE_UP_EXTRA := --quiet-build
endif
endif

PKG_TEST_PACKAGES := ./pkg/... ./ee/...
E2E_TEST_PACKAGES := ./test/e2e/...

# On CI, overlay docker-compose.ci.yml so the Go module and build caches live in
# host directories that the CI cache can restore and store between jobs.
# Runner services live in docker-compose.dev.yml under the local-runner profile.
# CI does not enable that profile, so it does not build the worker image.
COMPOSE_FILES := -f docker-compose.dev.yml
GO_CACHE_DIRS :=
ifneq ($(strip $(CI)),)
COMPOSE_FILES += -f docker-compose.ci.yml
GO_CACHE_DIRS := tmp/go tmp/go-build
endif

COMPOSE=docker compose $(COMPOSE_FILES)
COMPOSE_RUNNER=$(COMPOSE) --profile local-runner --profile local-runner-image
GENERATED_ARTIFACT_PATHS := pkg/components/runner/superplane_mcp/generated pkg/automationspec/generated pkg/protos pkg/openapi_client web_src/src/api-client api/swagger/superplane.swagger.json
OPENAPI_GENERATOR_IMAGE := openapitools/openapi-generator-cli:v7.13.0

#
# Long sausage command to run tests with gotestsum
#
# - starts a docker container for unit tests
# - mounts tmp/screenshots
# - exports junit report
# - sets parallelism to 1
#
GOTESTSUM=$(COMPOSE) run --rm -e DB_NAME=superplane_test -v $(PWD)/tmp/screenshots:/app/test/screenshots app gotestsum --format short --junitfile junit-report.xml

#
# Targets for test environment
#

lint:
	$(COMPOSE) exec app revive -formatter friendly -config lint.toml -exclude ./tmp/... ./...

.PHONY: check.gosec
check.gosec: dev.test.is.running
	mkdir -p tmp/gosec
	$(COMPOSE) exec -T app bash /app/scripts/with-host-owned-output tmp/gosec gosec \
		-exclude-generated -exclude-dir=pkg/protos -exclude-dir=pkg/openapi_client \
		-exclude=G101,G104,G115,G117 \
		-nosec-require-rules -nosec-require-justification -track-suppressions \
		-fmt=json -out=tmp/gosec/report.json -stdout -verbose=text \
		./cmd/... ./pkg/... ./ee/...

tidy:
	$(COMPOSE) exec app go mod tidy

test.e2e:
	$(COMPOSE) exec -e DB_NAME=superplane_test app gotestsum --format short --junitfile junit-report.xml --rerun-fails=3 --rerun-fails-max-failures=1 --packages="$(E2E_TEST_PACKAGES)" -- -p 1 -timeout 30m

test.e2e.autoparallel:
	$(COMPOSE) exec -e DB_NAME=superplane_test -e SHARD_INDEX -e SHARD_COUNT app bash -lc "cd /app && bash scripts/test_e2e_autoparallel.sh"

test.e2e.single:
	bash ./scripts/vscode_run_tests.sh line $(FILE) $(LINE)

test:
	$(GOTESTSUM) --packages="$(PKG_TEST_PACKAGES)" -- -p 1

test.release:
	bash ./release/test.sh

test.coverage:
	$(GOTESTSUM) --packages="$(PKG_TEST_PACKAGES)" -- -p 1 -coverprofile=coverage-go.out -covermode=atomic
	$(COMPOSE) run --rm app go tool cover -func=coverage-go.out | grep '^total:'

test.coverage.check:
	$(MAKE) test.coverage
	$(MAKE) check.coverage.go

test.coverage.autoparallel:
	$(COMPOSE) run --rm -e DB_NAME=superplane_test -e SHARD_INDEX -e SHARD_COUNT -v $(PWD)/tmp/screenshots:/app/test/screenshots app bash -lc "cd /app && bash scripts/test_unit_autoparallel.sh"

test.coverage.baseline.update:
	$(MAKE) test.coverage
	$(MAKE) check.coverage.go.baseline.update

test.license.check:
	$(COMPOSE) exec -T app bash ./scripts/license-check.sh

.PHONY: test.license.scanner
test.license.scanner:
	$(COMPOSE) exec -T app bash ./scripts/license-check-test.sh

.PHONY: check.vulnerabilities
check.vulnerabilities:
	$(COMPOSE) exec -T app bash ./scripts/vulnerability-check.sh

test.watch:
	$(GOTESTSUM) --packages="$(PKG_TEST_PACKAGES)" --watch -- -p 1

test.shell:
	$(COMPOSE) run --rm -e DB_NAME=superplane_test -v $(PWD)/tmp/screenshots:/app/test/screenshots app /bin/bash

#
# Code formatting
#

format.go:
	$(COMPOSE) exec app bash -c "find . -name '*.go' -not -path './tmp/*' -print0 | xargs -0 gofmt -s -w"

check.format.go:
	$(COMPOSE) exec app bash -c "find . -name '*.go' -not -path './tmp/*' -print0 | xargs -0 gofmt -s -l | tee /dev/stderr | if read; then exit 1; else exit 0; fi"

format.js:
	cd web_src && npm run format

format.js.check:
	cd web_src && npm run format:check

dev.test.is.running:
	@test -n "$$($(COMPOSE) ps --status running -q app 2>/dev/null)" || { echo "Run \`make dev.up\` first (app container is not running)." >&2; exit 1; }

dev.up:
ifeq ($(strip $(CI)),)
	@bash ./scripts/check_dev_disk_space.sh
endif
	@mkdir -p tmp/screenshots $(GO_CACHE_DIRS)
	@echo "Starting development containers..."
	$(COMPOSE) --progress $(COMPOSE_PROGRESS) up -d --wait --build --pull always --quiet-pull $(COMPOSE_UP_EXTRA)
ifeq ($(strip $(CI)),)
	$(COMPOSE_RUNNER) --progress $(COMPOSE_PROGRESS) build runner fleet-manager
	@echo "Runner images built."
endif
	@echo "Development containers are ready."

dev.setup:
	@$(MAKE) dev.test.is.running
	$(MAKE) dev.setup.npm
ifeq ($(RELEASE_PREPARE_CACHE),1)
	+bash scripts/ci_release_cache.sh generate
else
	$(MAKE) pb.gen
endif
	$(MAKE) dev.setup.go
	$(MAKE) db.create DB_NAME=superplane_dev
	$(MAKE) db.migrate DB_NAME=superplane_dev
ifeq ($(strip $(CI)),)
	@$(MAKE) dev.setup.billing.catalog
endif
	@$(MAKE) dev.setup.runner.fleet
	$(MAKE) db.create DB_NAME=superplane_test
	$(MAKE) db.migrate DB_NAME=superplane_test

dev.setup.npm:
	@$(COMPOSE) exec app bash -lc "cd /app/web_src && npm install --no-audit --no-fund --loglevel error$(if $(filter 1,$(RELEASE_PREPARE_CACHE)), --prefer-offline --cache /app/tmp/release-cache/npm)"

dev.setup.go:
	@$(COMPOSE) exec app bash /app/scripts/go-mod-download
	$(MAKE) runner.integrations.gen
	@$(COMPOSE) exec app go build cmd/server/main.go

# CI jobs prepare only the tools, generated code, and services they use.
# Keep local development setup above unchanged.
.PHONY: ci.app.up ci.setup.modules ci.setup.go ci.setup.ui ci.setup.test-db ci.setup.unit ci.setup.e2e test.sharding
ci.app.up:
	@mkdir -p $(GO_CACHE_DIRS) tmp/screenshots
	$(COMPOSE) --progress plain up -d --no-deps --wait --build --pull always app

ci.setup.modules:
	$(COMPOSE) exec -T app bash /app/scripts/go-mod-download

ci.setup.go:
	$(MAKE) ci.app.up
	$(MAKE) pb.gen.go
	$(MAKE) openapi.spec.gen
	$(MAKE) openapi.client.gen
	$(MAKE) ci.setup.modules
	$(MAKE) runner.integrations.gen

ci.setup.ui:
	$(MAKE) ci.app.up
	$(MAKE) pb.gen.go
	$(MAKE) ci.setup.modules
	$(MAKE) runner.integrations.gen
	$(MAKE) dev.setup.npm
	$(MAKE) openapi.spec.gen
	$(MAKE) openapi.web.client.gen

ci.setup.test-db:
	$(COMPOSE) up -d --wait db rabbitmq
	$(MAKE) db.create DB_NAME=superplane_test
	$(MAKE) db.migrate DB_NAME=superplane_test

ci.setup.unit:
	$(MAKE) ci.setup.go
	$(MAKE) ci.setup.test-db

ci.setup.e2e:
	$(MAKE) ci.setup.ui
	$(MAKE) pb.gen.go
	$(MAKE) openapi.client.gen
	$(MAKE) ci.setup.modules
	$(MAKE) ci.setup.test-db

test.sharding:
	$(COMPOSE) exec -T app bash scripts/test_sharding_test.sh

.PHONY: test.ci.failure.intake
test.ci.failure.intake:
	bash scripts/notify_ci_failure_test.sh

.PHONY: test.dev.disk
test.dev.disk:
	bash scripts/check_dev_disk_space_test.sh

.PHONY: dev.setup.runner.fleet
dev.setup.runner.fleet:
	@$(MAKE) dev.test.is.running
	@$(COMPOSE) exec -T app ./scripts/db_seed_local_runner_fleet.sh superplane_dev

.PHONY: dev.setup.billing.catalog
dev.setup.billing.catalog:
	@$(MAKE) dev.test.is.running
	@$(COMPOSE) exec -T app bash ./ee/billing/development/db_seed_local_billing_catalog.sh superplane_dev

dev.clean.go.cache:
	@$(MAKE) dev.test.is.running
	$(COMPOSE) exec app go clean -modcache -cache

dev.setup.no.cache:
	rm -rf tmp
	$(COMPOSE) down -v --remove-orphans
	$(COMPOSE) build --no-cache
	$(MAKE) dev.up
	$(MAKE) dev.setup

dev.server:
	@test -n "$$($(COMPOSE) ps --status running -q app 2>/dev/null)" || { echo "Run \`make dev.up\` first (app container is not running)." >&2; exit 1; }
	$(COMPOSE) exec -d app bash /app/docker-entrypoint.dev.sh
	@bash ./scripts/wait-for-app
ifeq ($(strip $(CI)),)
	@$(MAKE) dev.runners
endif

dev.server.fg:
	@test -n "$$($(COMPOSE) ps --status running -q app 2>/dev/null)" || { echo "Run \`make dev.up\` first (app container is not running)." >&2; exit 1; }
ifeq ($(strip $(CI)),)
	@$(MAKE) dev.runners
endif
	$(COMPOSE) exec app bash /app/docker-entrypoint.dev.sh

dev.runners:
	@$(MAKE) dev.setup.runner.fleet
	$(COMPOSE_RUNNER) up -d --no-build --no-deps fleet-manager
	@echo "Fleet Manager is running with ephemeral Docker runners."

dev.start.ephemeral:
	bash ./scripts/ephemeral/start-caddy.sh $(BASE_URL)
	bash ./scripts/ephemeral/setup-env.sh $(BASE_URL)
	$(MAKE) dev.up
	$(MAKE) dev.server

dev.logs:
	$(COMPOSE) logs -f

dev.logs.app:
	$(COMPOSE) logs -f app

dev.logs.otel:
	$(COMPOSE) logs -f otel

dev.logs.runners:
	@seen=" "; \
	pids=""; \
	waiting_message_printed=0; \
	cleanup() { \
	  if [ -n "$$pids" ]; then kill $$pids 2>/dev/null || true; fi; \
	}; \
	trap cleanup EXIT; \
	trap 'exit 0' INT TERM; \
	while true; do \
	  found=0; \
	  for id in $$(docker ps -q \
	    --filter label=superplane.managed-runner=true \
	    --filter network=$(LOCAL_RUNNER_NETWORK)); do \
	    found=1; \
	    case "$$seen" in *" $$id "*) continue ;; esac; \
	    seen="$$seen$$id "; \
	    name="$$(docker inspect --format '{{.Name}}' "$$id" | tr -d /)"; \
	    echo "Following logs for $$name"; \
	    (docker logs --follow "$$id" 2>&1 | while IFS= read -r line; do \
	      printf '[%s] %s\n' "$$name" "$$line"; \
	    done) & \
	    pids="$$pids $$!"; \
	  done; \
	  if [ "$$found" -eq 0 ] && [ "$$waiting_message_printed" -eq 0 ]; then \
	    echo "Waiting for local runner containers. Press Ctrl-C to stop."; \
	    waiting_message_printed=1; \
	  fi; \
	  sleep 1; \
	done

dev.down:
	@$(COMPOSE_RUNNER) stop fleet-manager >/dev/null 2>&1 || true
	@ids="$$(docker ps -aq \
	  --filter label=superplane.managed-runner=true \
	  --filter network=$(LOCAL_RUNNER_NETWORK))"; \
	if [ -n "$$ids" ]; then \
	  echo "Removing local runner containers..."; \
	  docker rm -f $$ids; \
	fi
	$(COMPOSE_RUNNER) down --remove-orphans

doctor-local:
	$(COMPOSE_RUNNER) run --rm -T --no-deps --entrypoint sh runner -c '\
	  missing=0; \
	  for cmd in claude codex opencode playwright node git gh jq python3 bash ffmpeg ffprobe whisper-cli yt-dlp; do \
	    if ! command -v "$$cmd" >/dev/null 2>&1; then \
	      echo "$$cmd missing" >&2; \
	      missing=1; \
	      continue; \
	    fi; \
	    echo "$$cmd=$$(command -v "$$cmd")"; \
	  done; \
	  echo "claude=$$(claude --version 2>/dev/null | head -n1)"; \
	  echo "codex=$$(codex --version 2>/dev/null | head -n1)"; \
	  echo "opencode=$$(opencode --version 2>/dev/null | head -n1)"; \
	  echo "playwright=$$(playwright --version 2>/dev/null | head -n1)"; \
	  playwright cli --help >/dev/null 2>&1 || missing=1; \
	  echo "node=$$(node --version 2>/dev/null)"; \
	  check-cursor-sdk || missing=1; \
	  echo "gh=$$(gh --version 2>/dev/null | head -n1)"; \
	  echo "ffmpeg=$$(ffmpeg -version 2>/dev/null | head -n1)"; \
	  echo "ffprobe=$$(ffprobe -version 2>/dev/null | head -n1)"; \
	  echo "yt-dlp=$$(yt-dlp --version 2>/dev/null | head -n1)"; \
	  whisper-cli --help >/dev/null 2>&1 || missing=1; \
	  model=$${WHISPER_MODEL:-/usr/local/share/whisper/ggml-tiny.bin}; \
	  if [ ! -s "$$model" ]; then \
	    echo "whisper model missing: $$model" >&2; \
	    missing=1; \
	  else \
	    echo "whisper-model=$$model"; \
	  fi; \
	  shot=$$(mktemp /tmp/playwright-doctor.XXXXXX.png); \
	  playwright screenshot about:blank "$$shot" >/dev/null 2>&1 || missing=1; \
	  test -s "$$shot" || missing=1; \
	  rm -f "$$shot"; \
	  test "$$missing" -eq 0'

dev.console:
	$(COMPOSE) run --rm app /bin/bash

dev.db:
	$(COMPOSE) exec -it -e PGPASSWORD=$(DB_PASSWORD) app psql -h db -p 5432 -U postgres -d superplane_dev

dev.db.console:
	$(MAKE) db.console DB_NAME=superplane_dev

dev.pr.clean.checkout:
	bash ./scripts/clean-pr-checkout $(PR)

check.example.payloads:
	$(COMPOSE) run --rm app bash -c "go run scripts/check_example_payloads.go"

check.proto.field.numbers:
	bash ./scripts/check_proto_field_numbers.sh

check.configuration.fields:
	$(COMPOSE) run --rm app bash -c "go run scripts/check_configuration_fields.go"

check.configuration.fields.baseline.update:
	$(COMPOSE) run --rm app bash -c "go run scripts/check_configuration_fields.go --update-baseline"

check.models.tx.debt:
	@$(COMPOSE) exec app go run ./scripts/check_models_tx_debt.go

check.models.tx.debt.baseline.update:
	@$(COMPOSE) exec app go run ./scripts/check_models_tx_debt.go --update-baseline

.PHONY: check.admin.routes
check.admin.routes:
	@$(COMPOSE) exec app go run ./scripts/check_admin_routes.go

# Core workflows depend on billing contracts; server binds Enterprise code.
check.ee.imports:
	@$(COMPOSE) exec app go run ./scripts/check_ee_imports.go

check.grpc.actions.status:
	bash ./scripts/verify_grpc_actions_status.sh

check.db.structure:
	bash ./scripts/verify_db_structure_clean.sh

check.db.migrations:
	bash ./scripts/verify_no_future_migrations.sh
	bash ./scripts/verify_branch_migrations_are_latest.sh

check.build.ui:
	$(COMPOSE) exec app bash -c "cd web_src && NODE_OPTIONS=--max-old-space-size=4096 npm run build"

check.build.storybook:
	$(COMPOSE) exec app bash -c "cd web_src && npm run build-storybook"

ensure.bun:
	$(COMPOSE) exec app bash -lc 'command -v bun >/dev/null || bash /app/scripts/docker/install-bun.sh'

check.test.ui: ensure.bun
	$(COMPOSE) exec -e FILES="$(FILES)" app bash -lc "bash /app/scripts/test_ui_autoparallel.sh"

check.test.ui.shard: ensure.bun
	$(COMPOSE) exec -e SHARD_INDEX="$(SHARD_INDEX)" -e SHARD_COUNT="$(SHARD_COUNT)" app bash -lc "bash /app/scripts/test_ui_autoparallel.sh"

check.test.ui.browser:
	$(COMPOSE) exec app bash -lc "bash /app/scripts/check_monaco_worker_startup.sh"
	$(COMPOSE) exec app bash -lc "bash /app/scripts/check_backlog_create_tabs.sh"

check.format.js:
	$(COMPOSE) exec app bash -c "cd web_src && npm run format:check"

check.tool.configs:
	bash ./scripts/check_tool_config_guard.sh

check.fast.security:
	bash ./scripts/check_fast_security.sh

check.npm.audit.critical:
	@echo "==> npm audit (critical, production, lockfile only)"
	$(COMPOSE) exec app bash -c "cd web_src && npm audit --omit=dev --audit-level=critical --package-lock-only"
	@echo "==> npm audit: PASS"

check.lint.ui:
	$(COMPOSE) exec app bash -c "cd web_src && npm run lint:budget"

check.lint.ui.knip:
	$(COMPOSE) exec app bash -c "cd web_src && npm run lint:knip"

check.lint.ui.baseline.update:
	$(COMPOSE) exec app bash -c "cd web_src && npm run lint:baseline:update"

check.build.app:
	$(COMPOSE) exec app go build cmd/server/main.go

# Release step. It reads the live issuer key list, so CI does not run it.
license.keys.update:
	$(COMPOSE) exec app go run ./scripts/update_license_keys.go

check.generated.artifacts:
	@tracked="$$(git ls-files -- $(GENERATED_ARTIFACT_PATHS))"; \
	if [ -n "$$tracked" ]; then \
		echo "Tracked generated artifacts found:"; \
		echo "$$tracked"; \
		exit 1; \
	fi

check.coverage.go:
	go run ./scripts/check_go_coverage_budget.go --profile coverage-go.out

check.coverage.go.baseline.update:
	go run ./scripts/check_go_coverage_budget.go --profile coverage-go.out --update-baseline

#
# Performance profiling against the running dev server (PPROF_ENABLED=yes).
# See docs/contributing/profiling.md
#
profile.cpu:
	$(COMPOSE) exec app go tool pprof -top "http://localhost:$${PPROF_PORT:-6060}/debug/pprof/profile?seconds=$${SECONDS:-30}"

profile.heap:
	$(COMPOSE) exec app go tool pprof -top "http://localhost:$${PPROF_PORT:-6060}/debug/pprof/heap"

profile.goroutines:
	$(COMPOSE) exec app curl -s "http://localhost:$${PPROF_PORT:-6060}/debug/pprof/goroutine?debug=2"


storybook:
	$(COMPOSE) exec app /bin/bash -c "cd web_src && npm install && npm run storybook"

ui.setup:
	npm install

ui.start:
	npm run storybook

#
# Database target helpers (require a running app container: `make dev.up`)
#

db.create:
	@$(COMPOSE) exec app ./scripts/db_create.sh $(DB_NAME)

db.migration.create:
	$(COMPOSE) exec app mkdir -p db/migrations
	$(COMPOSE) exec app migrate create -ext sql -dir db/migrations $(NAME)
	ls -lah db/migrations/*$(NAME)*

db.data_migration.create:
	$(COMPOSE) exec app mkdir -p db/data_migrations
	$(COMPOSE) exec app migrate create -ext sql -dir db/data_migrations $(NAME)
	ls -lah db/data_migrations/*$(NAME)*

db.migrate:
	@$(COMPOSE) exec app ./scripts/db_migrate.sh $(DB_NAME)

db.migrate.all:
	$(MAKE) db.migrate DB_NAME=superplane_dev
	$(MAKE) db.migrate DB_NAME=superplane_test

# Put a stdlib Git checkout in .local/stdlib. The seed uses its HEAD offline.
# Replaces the stdlib catalog in superplane_dev.
.PHONY: db.seed.workspace.templates
db.seed.workspace.templates: dev.test.is.running
	@$(COMPOSE) exec -T -e GIT_CONFIG_COUNT=1 -e GIT_CONFIG_KEY_0=safe.directory -e GIT_CONFIG_VALUE_0=/app/.local/stdlib app go run ./scripts/seed_workspace_templates.go

# Local only. Writes this worktree's superplane_dev to
# .local/superplane_dev.dump so a later restore can skip owner setup
# and GitHub connection. Postgres in this stack is db:5432.
# The dump is gitignored.
db.snapshot:
	@$(COMPOSE) exec app ./scripts/db_snapshot.sh superplane_dev

# Local only. Replaces this worktree's superplane_dev from
# .local/superplane_dev.dump, then applies pending migrations. Use this
# to create a new local environment without owner setup or GitHub
# connection. It does not touch superplane_test. Restart make
# dev.server after restore if it is already running.
db.restore:
	@$(COMPOSE) exec app ./scripts/db_restore.sh superplane_dev

# Local only. Puts every org on a 14-day trial, clears Polar ids, and
# deletes usage ledger rows in superplane_dev. Cancel the Polar sandbox
# subscription separately.
db.reset.billing.trial:
	@$(COMPOSE) exec app ./ee/billing/development/db_reset_billing_trial.sh superplane_dev

# Local only. Keeps org, workspace, GitHub, apps, lines, and intakes in
# superplane_dev. Wipes tasks, runs, usage, subscription, and credits, then
# reseeds intake from GitHub. Cancel the Polar sandbox subscription
# separately. Run `make dev.server` so seeded intake events become tasks.
db.reset.after.onboarding:
	@$(COMPOSE) exec app ./ee/billing/development/db_reset_after_onboarding.sh superplane_dev

# Local only. Inserts fake hosted model + runner VM usage into superplane_dev.
# MONEY is the total dollar amount. It is spread across TASKS (default 20)
# over DAYS (default 30). Requires an organization and a factory.
# Example: make simulate.usage MONEY=20 TASKS=30 DAYS=30
# Optional: ORGANIZATION_ID=<uuid> FACTORY_ID=<uuid>
simulate.usage simulate-usage:
	@$(COMPOSE) exec \
		-e MONEY="$(MONEY)" \
		-e TASKS="$(TASKS)" \
		-e DAYS="$(DAYS)" \
		-e ORGANIZATION_ID="$(ORGANIZATION_ID)" \
		-e FACTORY_ID="$(FACTORY_ID)" \
		app ./ee/billing/development/db_simulate_usage.sh superplane_dev

db.console:
	$(COMPOSE) exec -it --user $$(id -u):$$(id -g) -e PGPASSWORD=the-cake-is-a-lie app psql -h db -p 5432 -U postgres $(DB_NAME)

db.delete:
	$(COMPOSE) exec --user $$(id -u):$$(id -g) -e PGPASSWORD=$(DB_PASSWORD) app dropdb -h db -p 5432 -U postgres $(DB_NAME)

db.recreate.all.dangerous:
	$(MAKE) dev.down
	$(COMPOSE) up -d --wait
	-$(MAKE) db.delete DB_NAME=superplane_dev
	-$(MAKE) db.delete DB_NAME=superplane_test
	$(MAKE) db.create DB_NAME=superplane_dev
	$(MAKE) db.create DB_NAME=superplane_test
	$(MAKE) db.migrate DB_NAME=superplane_dev
	$(MAKE) db.migrate DB_NAME=superplane_test

#
# Protobuf / OpenAPI codegen runs in the running `app` container (`make dev.up` first).
#

gen:
	$(MAKE) pb.gen
	$(MAKE) format.go
	$(MAKE) format.js
	$(MAKE) gen.components.docs
	$(MAKE) gen.integration.actions.docs

gen.components.docs:
	rm -rf docs/components
	go run scripts/generate_components_docs.go

check.components.docs:
	rm -rf docs/components
	$(COMPOSE) run --rm app bash -c "go run scripts/generate_components_docs.go"
	git diff --exit-code docs/components

.PHONY: gen.integration.actions.docs check.integration.actions.docs
gen.integration.actions.docs:
	$(COMPOSE) exec -T app bash -ec 'tmp=$$(mktemp -d docs/.integration-actions.XXXXXX); trap '\''rm -rf "$$tmp"'\'' EXIT; \
		go run ./cmd/runner-integrations -docs-dir "$$tmp/reference"; \
		rm -rf docs/integration-actions; mv "$$tmp/reference" docs/integration-actions'

check.integration.actions.docs:
	$(COMPOSE) exec -T app bash -ec 'tmp=$$(mktemp -d); trap '\''rm -rf "$$tmp"'\'' EXIT; \
		go run ./cmd/runner-integrations -docs-dir "$$tmp"; \
		diff -ru docs/integration-actions "$$tmp"'

MODULES := \
	authorization, \
	organizations, \
	integrations, \
	factories, \
	secrets, \
	users, \
	groups, \
	roles, \
	me, \
	configuration, \
	components, \
	actions, \
	triggers, \
	widgets, \
	canvases, \
	api_keys, \
	files, \
	admin/fleets, \
	admin/keys, \
	admin/organizations, \
	admin/workspace_templates, \
	admin/enterprise_features, \
	admin/sso, \
	sso
REST_API_MODULES := \
	authorization, \
	organizations, \
	integrations, \
	factories, \
	secrets, \
	users, \
	groups, \
	roles, \
	me, \
	configuration, \
	actions, \
	triggers, \
	widgets, \
	canvases, \
	api_keys, \
	files, \
	admin/fleets, \
	admin/keys, \
	admin/organizations, \
	admin/workspace_templates, \
	admin/enterprise_features, \
	admin/sso, \
	sso

pb.gen: dev.test.is.running
	$(MAKE) pb.gen.go
	$(MAKE) openapi.spec.gen
	$(MAKE) openapi.client.gen
	$(MAKE) openapi.web.client.gen
	@$(COMPOSE) exec --user $(shell id -u):$(shell id -g) app bash -lc 'date +%s%N > /app/.air-rebuild'

.PHONY: pb.gen.go
pb.gen.go: dev.test.is.running
	$(MAKE) pb.gen.models
	$(MAKE) pb.gen.gateway
	@$(COMPOSE) exec --user $(shell id -u):$(shell id -g) app bash -lc "find pkg/protos -name '*.go' -print0 | xargs -0 gofmt -s -w"

pb.gen.models:
	@$(COMPOSE) exec app /app/scripts/protoc.sh "$(MODULES)"

pb.gen.gateway:
	@$(COMPOSE) exec app /app/scripts/protoc_gateway.sh "$(REST_API_MODULES)"

openapi.spec.gen: dev.test.is.running
	@$(COMPOSE) exec app /app/scripts/protoc_openapi_spec.sh "$(REST_API_MODULES)"

# Recreate the output directory in the app container. A host rm and mkdir
# leaves Docker Desktop with a stale directory, and the generator cannot write.
openapi.client.gen: dev.test.is.running
	@$(COMPOSE) exec --user $(shell id -u):$(shell id -g) app bash -lc "rm -rf pkg/openapi_client && mkdir -p pkg/openapi_client"
	@./scripts/docker-pull-retry $(OPENAPI_GENERATOR_IMAGE) $(OPENAPI_GENERATOR_PLATFORM)
	@log=$$(mktemp); trap 'rm -f "$$log"' EXIT; \
	if ! docker run --rm --user $(shell id -u):$(shell id -g) \
		-v ${PWD}:/local $(OPENAPI_GENERATOR_IMAGE) generate \
		-i /local/api/swagger/superplane.swagger.json \
		-g go \
		-o /local/pkg/openapi_client \
		--additional-properties=packageName=openapi_client,enumClassPrefix=true,isGoSubmodule=true,withGoMod=false \
		>"$$log" 2>&1; then cat "$$log"; exit 1; fi
	@rm -rf pkg/openapi_client/test
	@rm -rf pkg/openapi_client/docs
	@rm -rf pkg/openapi_client/api
	@rm -rf pkg/openapi_client/.travis.yml
	@rm -rf pkg/openapi_client/README.md
	@rm -rf pkg/openapi_client/git_push.sh
	@$(COMPOSE) exec --user $(shell id -u):$(shell id -g) app bash -lc "find pkg/openapi_client -name '*.go' -print0 | xargs -0 gofmt -s -w"

openapi.web.client.gen: dev.test.is.running
	@rm -rf web_src/src/api-client
	@$(COMPOSE) exec --user $(shell id -u):$(shell id -g) app bash -lc "export HOME=/tmp && export NPM_CONFIG_CACHE=/tmp/.npm && cd web_src && npm -s run generate:api && npx prettier --log-level silent --write 'src/api-client/**/*.{ts,tsx}'"

.PHONY: release.cache.openapi-image
release.cache.openapi-image:
	@echo '$(OPENAPI_GENERATOR_IMAGE)'

#
# Image and CLI build
#

CLI_VERSION ?= $(shell git describe --tags --abbrev=0 2>/dev/null || echo "dev")

cli.build.prepare:
	$(MAKE) pb.gen

CLI_OUTPUT ?= build/cli

cli.build.binary:
	$(COMPOSE) exec -e GOOS=$(OS) -e GOARCH=$(ARCH) app bash -c 'go build -ldflags "-X github.com/superplanehq/superplane/pkg/cli.Version=$(CLI_VERSION)" -o $(CLI_OUTPUT) cmd/cli/main.go && chmod 0755 $(CLI_OUTPUT)'

cli.build: cli.build.prepare
	$(MAKE) cli.build.binary

cli.build.m1:
	$(MAKE) cli.build OS=darwin ARCH=arm64

IMAGE?=superplane
IMAGE_TAG?=$(shell git rev-list -1 HEAD -- .)
REGISTRY_HOST?=ghcr.io/superplanehq
DEV_BASE_IMAGE?=ghcr.io/superplanehq/superplane-dev-base:app-latest
VITE_ASSET_BASE_URL?=
FRONTEND_PREBUILT?=0
# pb.gen runs in the compose app container; run `make dev.up` first.
# Pass host Go caches into the builder when CI restored tmp/go and tmp/go-build.
image.build:
	$(MAKE) pb.gen
	mkdir -p tmp/go tmp/go-build
	DOCKER_DEFAULT_PLATFORM=linux/amd64 docker build -f Dockerfile --target runner \
	  --build-context ci-go-mod=tmp/go \
	  --build-context ci-go-build=tmp/go-build \
	  --cache-from $(DEV_BASE_IMAGE) \
	  --build-arg BASE_URL=$(BASE_URL) \
	  --build-arg VITE_ASSET_BASE_URL=$(VITE_ASSET_BASE_URL) \
	  --build-arg FRONTEND_PREBUILT=$(FRONTEND_PREBUILT) \
	  --build-arg GO_BUILD_TAGS=$(GO_BUILD_TAGS) \
	  --progress plain -t $(IMAGE):$(IMAGE_TAG) .

# CI builds in the app container so Go can use its mounted caches directly.
# Select arm64 explicitly when validating this path on an ARM development host.
IMAGE_PLATFORM?=linux/amd64
IMAGE_BUILD_DIR?=tmp/image-artifacts

.PHONY: image.ci.up image.prepare image.package image.scan image.scan.archive test.image
image.ci.up: ci.app.up

image.prepare:
	$(MAKE) pb.gen
	$(MAKE) runner.integrations.gen
	mkdir -p "$(IMAGE_BUILD_DIR)"
	$(COMPOSE) exec -T app bash /app/scripts/with-host-owned-output "$(IMAGE_BUILD_DIR)" bash -lec '\
	  test "$$(go env GOOS)/$$(go env GOARCH)" = "$(IMAGE_PLATFORM)" || { \
	    echo "Build container must match IMAGE_PLATFORM=$(IMAGE_PLATFORM)" >&2; exit 1; \
	  }; \
	  CGO_ENABLED=0 go build -o "$(IMAGE_BUILD_DIR)/app/build/superplane" cmd/server/main.go; \
	  mkdir -p "$(IMAGE_BUILD_DIR)/usr/bin"; \
	  cp /usr/bin/migrate "$(IMAGE_BUILD_DIR)/usr/bin/"'
	$(COMPOSE) exec -T app bash -lc 'cd web_src && NODE_OPTIONS=--max-old-space-size=4096 npx tsc -b'

image.package:
	mkdir -p "$(IMAGE_BUILD_DIR)/release/cursor-login"
	cp release/cursor-login/package.json release/cursor-login/package-lock.json "$(IMAGE_BUILD_DIR)/release/cursor-login/"
	docker build -f Dockerfile --target runner --platform $(IMAGE_PLATFORM) \
	  --build-arg ARTIFACTS_STAGE=prebuilt \
	  --progress plain -t $(IMAGE):$(IMAGE_TAG) "$(IMAGE_BUILD_DIR)"

image.scan:
	@mkdir -p tmp
	@set -eu; archive=$$(mktemp tmp/image-scan.XXXXXX); \
	  trap 'rm -f "$$archive"' EXIT; \
	  docker save --output "$$archive" $(IMAGE):$(IMAGE_TAG); \
	  $(MAKE) image.scan.archive IMAGE_ARCHIVE="$$archive"

image.scan.archive:
	$(COMPOSE) exec -T app bash ./scripts/vulnerability-check.sh --image-archive "/app/$(IMAGE_ARCHIVE)"

test.image:
	$(COMPOSE) exec -T app bash /app/scripts/build_image_ownership_test.sh
	bash scripts/build_image_test.sh

image.auth:
	@test -n "$$GHCR_PUSH_TOKEN" || (echo "GHCR_PUSH_TOKEN is empty" >&2; exit 1)
	@printf "%s" "$$GHCR_PUSH_TOKEN" | docker login ghcr.io -u superplanehq --password-stdin

.PHONY: image.push
image.push:
	docker tag "$(IMAGE):$(IMAGE_TAG)" "$(REGISTRY_HOST)/$(IMAGE):$(IMAGE_TAG)"
	@set -eu; \
	image="$(REGISTRY_HOST)/$(IMAGE):$(IMAGE_TAG)"; \
	delay=5; \
	for attempt in 1 2 3; do \
	  echo "Pushing $$image (attempt $$attempt/3)"; \
	  if docker push "$$image"; then exit 0; else status=$$?; fi; \
	  if [ "$$attempt" -eq 3 ]; then \
	    echo "docker push $$image failed after $$attempt attempts." >&2; \
	    exit "$$status"; \
	  fi; \
	  echo "docker push $$image failed; retrying in $${delay}s." >&2; \
	  sleep "$$delay"; \
	  delay=$$((delay * 2)); \
	done

.PHONY: runner.integrations.gen
runner.integrations.gen:
	$(COMPOSE) exec -T app go run ./cmd/runner-integrations

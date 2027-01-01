# RollHook Makefile — thin wrappers over the repo's own scripts and the exact CI gates.
# Self-documenting: `make` (or `make help`) lists every target below.
# Go runs with the native toolchain: go.mod's `toolchain` line makes `go` fetch the exact version itself,
# and golangci-lint is version-checked. `make check` needs no Docker. `make doctor` says what a machine lacks.
# On the factory's step hosts the `js`, `go` and `marketing-build` steps run in tools/step-image/Dockerfile (project.yaml `steps`).

.DEFAULT_GOAL := help

LINT_VERSION := v2.16.0

# The factory's step host runs a step as the command written: a bare `make` (the image has one), never `$(MAKE)`, which is
# the mini's absolute path. The step is named after the project, never the worktree directory: the factory learns a step's
# peak by name. Without `factory` (CI, a MacBook, a bare clone) the command runs plainly. The install stays outside the
# slot: the host installs on its own.
slot = $(if $(shell command -v factory 2>/dev/null),factory slot run --name "rollhook $(1)" --,)

# Production coordinates: the public prod domain and an ssh alias; the environment overrides both.
ROLLHOOK_URL      ?= https://rollhook.jkrumm.com
ROLLHOOK_SSH_HOST ?= vps

# JUnit for one test step, only when the factory asks for it (factory slot run sets FACTORY_JUNIT_DIR).
JUNIT_BUN   = $(if $(FACTORY_JUNIT_DIR),--reporter=junit --reporter-outfile=$(FACTORY_JUNIT_DIR)/$(1).xml)
GOTESTSUM_VERSION := v1.13.0
DEADCODE_VERSION := v0.54.0
# The profile of the one `go test`: scripts/coverage.sh holds the floor over it (80 % of internal/, 60 % of any package).
COVER_PROFILE := $(CURDIR)/.cover.out
# The spec the drift check generates: in the checkout, so two checks on one host never write the same file.
OPENAPI_FRESH := $(CURDIR)/.openapi-fresh.json
# gotestsum writes the Go JUnit file: the installed one (the step image has it), else go run fetches it.
GOTESTSUM = $(if $(shell command -v gotestsum 2>/dev/null),gotestsum,go run gotest.tools/gotestsum@$(GOTESTSUM_VERSION))
# -vet=off: go-vet runs every analyzer of go test's vet beside it, and a second pass over modernc.org/sqlite/lib held
# another ~700 MiB on a cold cache.
GO_TEST_ARGS = -vet=off -coverprofile=$(COVER_PROFILE) ./...
GO_TEST = $(if $(FACTORY_JUNIT_DIR),$(GOTESTSUM) --junitfile $(FACTORY_JUNIT_DIR)/go.xml --format pkgname -- $(GO_TEST_ARGS),go test $(GO_TEST_ARGS))

.PHONY: help doctor check check-full marketing-build marketing-build-steps check-js js-steps check-go go-steps check-fragment test-unit go-test go-vet go-lint go-deadcode go-openapi go-docs vuln lanes e2e bench-gap guides-verify image image-smoke step-image deploy verify logs

help: ## List available targets
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-8s\033[0m %s\n", $$1, $$2}'

doctor: ## Read-only: names each tool `make check` needs and the machine lacks (Go, Bun, golangci-lint, gotestsum) with its install command; exit 1 when check cannot run
	@bash scripts/doctor.sh

check: check-js check-go check-fragment ## Run the local validation CI runs (lint, format, typecheck, basalt, unit tests, Go, release-note fragments; no Docker) plus the missing-fragment gate

check-full: check image-smoke e2e ## check, then the image smoke test and the container suite (Docker)

check-js: ## CI's job js: install, lint, format, typecheck, basalt, unit tests, release-notes fragments parse (the step `js`)
	bun install --frozen-lockfile
# lint, format and typecheck read the tree and need no test slot: they run before the slot, the rest inside it.
	bun run lint
	bun run format:check
	bun run typecheck
	@$(call slot,js) make --no-print-directory js-steps

js-steps:
	bun run check:basalt
	$(MAKE) test-unit
	bash scripts/check-fragment.test.sh
	node_modules/.bin/changie batch 999.0.0 --dry-run >/dev/null # every pending fragment parses, or the release fails

# The scripts' tests spawn git, bash, jq, make and changie. On a loaded or background-throttled host one of them takes over
# bun's 5 s default per test and hook, so a green tree went red; the limit is only there to end a hang.
test-unit: ## Dashboard tests and the scripts' tests (the gate, the lanes, the release notes)
	cd apps/dashboard && bun test $(call JUNIT_BUN,dashboard)
	bun test scripts --timeout 60000 $(call JUNIT_BUN,scripts)

marketing-build: ## Build rollhook.com into apps/marketing/dist (the step `marketing-build`)
	bun install --frozen-lockfile
	@$(call slot,marketing-build) make --no-print-directory marketing-build-steps

marketing-build-steps:
	cd apps/marketing && bun run build

# CI's job go: build first, so the steps after it share a warm build cache; test, vet, lint and drift run side by side.
check-go: ## CI's job go: build, go mod tidy -diff, then test with the coverage floor, vet, golangci-lint, OpenAPI drift and the script tests that read Go side by side, then deadcode (the step `go`)
	@$(call slot,go) make --no-print-directory go-steps

# Peak memory (the factory's budget for a step is 2048 MiB, the sum of the whole process tree): go compiles and links
# one package per core, so the dev host linked a test binary of ~350 MiB in each of 12 places while deadcode held ~2 GiB.
# Four places (a CI runner's own count) per go command, and deadcode on its own after the others. -p caps no sum over the
# commands side by side: golangci-lint and deadcode are held by their own garbage collector settings below.
go-steps: export GOFLAGS += -p=4
go-steps:
	go build ./...
	go mod tidy -diff
	$(MAKE) -j4 go-test go-vet go-lint go-openapi go-docs
	$(MAKE) go-deadcode

go-test:
	$(GO_TEST)
	bash scripts/coverage.sh $(COVER_PROFILE)

go-vet:
	go vet ./...

go-lint:
	@golangci-lint --version | grep -q "version $(LINT_VERSION:v%=%) " || { echo "golangci-lint $(LINT_VERSION) required (found: $$(golangci-lint --version 2>&1)); make doctor names the install command"; exit 1; }
	GOGC=50 golangci-lint run

# Unreachable functions, tests counted as entry points (-test): the fakes in dockertest and telemetrytest are reached from tests.
go-deadcode:
	@out="$$(GOGC=50 GOMEMLIMIT=1400MiB go run golang.org/x/tools/cmd/deadcode@$(DEADCODE_VERSION) -test ./...)" || exit 1; test -z "$$out" || { echo "$$out"; echo "deadcode: unreachable functions above: delete them"; exit 1; }

# The script tests that read Go files: the docs name every setting, verb, exit code, failure kind and route of the code,
# the website's demo prints the server's log lines, and the step image pins go.mod's toolchain. Here too, not only in the
# js job, which a change of the Go code alone does not start. They need no installed dependencies.
go-docs:
	bun test scripts/docs.test.ts scripts/home.test.ts scripts/step-image.test.ts --timeout 60000

go-openapi:
	@go run ./cmd/gendocs 2>$(OPENAPI_FRESH).log > $(OPENAPI_FRESH) || { cat $(OPENAPI_FRESH).log >&2; exit 1; }
	diff -u apps/dashboard/openapi.json $(OPENAPI_FRESH)

# Blocking: a reachable advisory fails the run (CI's job vuln). An advisory that has no fix and is not reachable is
# printed by govulncheck as informational, never filtered out here.
vuln: ## govulncheck over the module (blocking)
	go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...

check-fragment: ## Missing-fragment gate: a feat/fix commit under the product paths needs a changie fragment (compares with origin/master; CI job js runs it on a full clone)
	bash scripts/check-fragment.sh origin/master

lanes: ## Which CI lanes this branch touches against origin/master (.github/lanes)
	@EVENT=local .github/lanes.sh

e2e: ## The container suite (Docker); builds the server image from the checkout unless CI already built it
	bun install --frozen-lockfile
	cd e2e && bun run test

guides-verify: ## Run the commands of the website's guides as written, each in a throwaway Docker daemon (Docker)
	bun e2e/guides/verify.ts

bench-gap: ## Measure failed requests during a deploy, docker compose up -d against RollHook (Docker; writes e2e/bench/compose-gap.json)
	bun install --frozen-lockfile
	cd e2e && bun bench/compose-gap.ts

image: ## Build the server image (rollhook:local) from the Dockerfile
	docker build -t rollhook:local .

# The image of the factory's `js` and `go` steps, built as the step host builds it (BUN from package.json's packageManager, no build context).
step-image: ## Build tools/step-image/Dockerfile (rollhook-step:local), the image the js and go steps run in on a step host
	docker build -t rollhook-step:local --build-arg BUN=$$(sed -n 's/.*"packageManager": "bun@\(.*\)".*/\1/p' package.json) - < tools/step-image/Dockerfile

image-smoke: image ## Smoke-test the built image (no shell in it): user, DATA_DIR, health verb, volume persistence, compressed size
	bash scripts/image-smoke.sh

deploy: ## CI-deployed: the server image ships via the manual Make Release workflow, the marketing site on a schedule
	@echo "deployed by CI (marketing site: twice a day when it changed, and on a hand start); the server image ships via the manual 'Make Release' workflow and the VPS pulls :latest - see AGENTS.md section Deploy. Nothing to run here."

verify: ## Probe production readiness at ROLLHOOK_URL (default: the public prod domain); exit 0 = live and healthy
	@curl -fsS --max-time 20 "$(ROLLHOOK_URL)/ready" | grep -q '"docker":"ok"' \
		&& echo "rollhook: healthy" \
		|| { echo "rollhook: UNHEALTHY ($(ROLLHOOK_URL)/ready)"; exit 1; }

logs: ## Bounded 200-line tail of production logs over ssh to ROLLHOOK_SSH_HOST (default: the vps alias), then exits (no follow)
	@ssh "$(ROLLHOOK_SSH_HOST)" 'docker logs --tail 200 $$(docker ps -q --filter "label=com.docker.compose.service=rollhook" | head -n1)'

# RollHook Makefile — thin wrappers over the repo's own scripts and the exact CI gates.
# Self-documenting: `make` (or `make help`) lists every target below.
# Go runs with the native toolchain: go.mod's `toolchain` line makes `go` fetch the exact version itself,
# and golangci-lint is version-checked. `make check` needs no Docker; GO_VIA=docker restores the pinned
# container path for a machine without Go (see AGENTS.md §Validate).

.DEFAULT_GOAL := help

GO_VIA       ?= native
GO_IMAGE     := golang:1.27.3-alpine
LINT_VERSION := v2.16.0
LINT_IMAGE   := golangci/golangci-lint:$(LINT_VERSION)

ifeq ($(GO_VIA),docker)
GO_RUN   := docker run --rm -v "$(CURDIR)":/workspace -w /workspace $(GO_IMAGE)
LINT_RUN := docker run --rm -v "$(CURDIR)":/workspace -w /workspace $(LINT_IMAGE) golangci-lint run
else ifeq ($(GO_VIA),native)
GO_RUN   :=
LINT_RUN := @golangci-lint --version | grep -q "version $(LINT_VERSION:v%=%) " || { echo "golangci-lint $(LINT_VERSION) required (found: $$(golangci-lint --version)); install it or use GO_VIA=docker"; exit 1; }; golangci-lint run
else
$(error GO_VIA must be native or docker)
endif

# Production coordinates: the public prod domain and an ssh alias; the environment overrides both.
ROLLHOOK_URL      ?= https://rollhook.jkrumm.com
ROLLHOOK_SSH_HOST ?= vps

# JUnit for one test step, only when the factory asks for it (factory slot run sets FACTORY_JUNIT_DIR).
JUNIT_BUN   = $(if $(FACTORY_JUNIT_DIR),--reporter=junit --reporter-outfile=$(FACTORY_JUNIT_DIR)/$(1).xml)
JUNIT_VITEST = $(if $(FACTORY_JUNIT_DIR),--reporter=default --reporter=junit --outputFile.junit=$(FACTORY_JUNIT_DIR)/$(1).xml)
GOTESTSUM_VERSION := v1.13.0
OPENAPI_FRESH := /tmp/rollhook-openapi.json
# gotestsum writes the Go JUnit file; the docker path has no FACTORY_JUNIT_DIR mount, so it runs plain go test.
GO_TEST = $(if $(and $(FACTORY_JUNIT_DIR),$(filter native,$(GO_VIA))),go run gotest.tools/gotestsum@$(GOTESTSUM_VERSION) --junitfile $(FACTORY_JUNIT_DIR)/go.xml --format pkgname -- ./...,$(GO_RUN) go test ./...)

.PHONY: help check check-full check-js check-go check-fragment test-unit go-test go-vet go-lint go-openapi vuln lanes e2e image image-smoke deploy verify logs

help: ## List available targets
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-8s\033[0m %s\n", $$1, $$2}'

check: check-js check-go check-fragment ## Run the local validation CI runs (lint, format, typecheck, basalt, unit tests, Go, release-note fragments; no Docker with GO_VIA=native, the default) plus the missing-fragment gate

check-full: check image-smoke e2e ## check, then the image smoke test and the container suite (Docker)

check-js: ## CI's job js: install, lint, format, typecheck, basalt, unit tests, release-notes fragments parse
	bun install --frozen-lockfile
	bun run lint
	bun run format:check
	bun run typecheck
	bun run check:basalt
	$(MAKE) test-unit
	bash scripts/check-fragment.test.sh
	node_modules/.bin/changie batch 999.0.0 --dry-run >/dev/null # every pending fragment parses, or the release fails

test-unit: ## Dashboard tests and the scripts' tests (the gate, the lanes, the release notes)
	cd apps/dashboard && bun test $(call JUNIT_BUN,dashboard)
	bun test scripts $(call JUNIT_BUN,scripts)

# CI's job go: build first, so the four steps after it share a warm build cache, then they run side by side.
check-go: ## CI's job go: build, then test, vet, golangci-lint and OpenAPI drift side by side (GO_VIA=docker runs them in the pinned images)
	$(GO_RUN) go build ./...
	$(MAKE) -j4 go-test go-vet go-lint go-openapi

go-test:
	$(GO_TEST)

go-vet:
	$(GO_RUN) go vet ./...

go-lint:
	$(LINT_RUN)

go-openapi:
	$(GO_RUN) go run ./cmd/gendocs 2>/dev/null > $(OPENAPI_FRESH)
	diff -u apps/dashboard/openapi.json $(OPENAPI_FRESH)

# Advisory until github.com/docker/docker moves to moby/moby (lean-moby): its two advisories have no fixed release.
vuln: ## govulncheck over the module (advisory, see lean-moby)
	$(GO_RUN) go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...

check-fragment: ## Missing-fragment gate: a feat/fix commit under the product paths needs a changie fragment (local only; CI has no base branch to compare)
	bash scripts/check-fragment.sh origin/master

lanes: ## Which CI lanes this branch touches against origin/master (.github/lanes)
	@EVENT=local .github/lanes.sh

e2e: ## The container suite (Docker); builds the server image from the checkout unless CI already built it
	bun install --frozen-lockfile
	cd e2e && bun run test $(call JUNIT_VITEST,e2e)

image: ## Build the server image (rollhook:local) from the Dockerfile
	docker build -t rollhook:local .

image-smoke: image ## Smoke-test the built image: non-root user, DATA_DIR=/data owned by rollhook, named-volume data survives recreate
	docker run --rm --entrypoint sh rollhook:local -c 'test "$$(id -un)" = rollhook && test "$$DATA_DIR" = /data && test "$$(stat -c %U /data)" = rollhook'
	docker volume rm -f rollhook-smoke >/dev/null
	docker run --rm -v rollhook-smoke:/data --entrypoint sh rollhook:local -c 'echo kept > /data/probe'
	docker run --rm -v rollhook-smoke:/data --entrypoint sh rollhook:local -c 'test "$$(cat /data/probe)" = kept'
	docker volume rm rollhook-smoke >/dev/null
	@echo "image-smoke: ok"

deploy: ## CI-deployed: the server image ships via the manual Make Release workflow, the marketing site on push
	@echo "deployed by CI on push (marketing site); the server image ships via the manual 'Make Release' workflow and the VPS pulls :latest - see AGENTS.md section Deploy. Nothing to run here."

verify: ## Probe production readiness at ROLLHOOK_URL (default: the public prod domain); exit 0 = live and healthy
	@curl -fsS --max-time 20 "$(ROLLHOOK_URL)/ready" | grep -q '"docker":"ok"' \
		&& echo "rollhook: healthy" \
		|| { echo "rollhook: UNHEALTHY ($(ROLLHOOK_URL)/ready)"; exit 1; }

logs: ## Bounded 200-line tail of production logs over ssh to ROLLHOOK_SSH_HOST (default: the vps alias), then exits (no follow)
	@ssh "$(ROLLHOOK_SSH_HOST)" 'docker logs --tail 200 $$(docker ps -q --filter "label=com.docker.compose.service=rollhook" | head -n1)'

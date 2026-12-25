#!/usr/bin/env bash
# make doctor: read-only, a few hundred milliseconds. Names each tool `make check` needs that this machine lacks or has at the
# wrong version, with its install command; exit 1 when `make check` cannot run. What only the image and container targets
# need (Docker, gotestsum's JUnit files) is a note. Versions come from go.mod, package.json and the Makefile, never from here.
set -u
cd "$(dirname "$0")/.." || exit 1

failed=0
fail() { # <line> <fix>
  printf 'MISSING %s\n  fix: %s\n' "$1" "$2"
  failed=1
}
note() { printf 'note    %s\n' "$1"; }
ok() { printf 'ok      %s\n' "$1"; }

# a >= b, for dotted numeric versions (no GNU sort -V on every host).
at_least() {
  local IFS=. i
  local -a a=($1) b=($2)
  for i in 0 1 2; do
    ((${a[i]:-0} > ${b[i]:-0})) && return 0
    ((${a[i]:-0} < ${b[i]:-0})) && return 1
  done
  return 0
}

go_line=$(sed -n 's/^go \([0-9.]*\)$/\1/p' go.mod)
go_toolchain=$(sed -n 's/^toolchain go\([0-9.]*\)$/\1/p' go.mod)
bun_pin=$(sed -n 's/.*"packageManager": "bun@\([0-9.]*\)".*/\1/p' package.json)
lint_pin=$(sed -n 's/^LINT_VERSION := v\(.*\)$/\1/p' Makefile)
sum_pin=$(sed -n 's/^GOTESTSUM_VERSION := \(.*\)$/\1/p' Makefile)

# Go: asked from a directory with no go.mod, so the answer is the installed toolchain, never a download. With GOTOOLCHAIN=auto
# (the default) go.mod's toolchain line is fetched on first use, so the installed one needs the `go` line only.
if ! command -v go >/dev/null 2>&1; then
  fail "go $go_toolchain" "brew install go (macOS) | https://go.dev/dl/ (Linux)"
else
  have=$(cd / && go env GOVERSION 2>/dev/null)
  have=${have#go}
  want=$go_line
  [ "$(cd / && go env GOTOOLCHAIN 2>/dev/null)" = local ] && want=$go_toolchain
  if at_least "${have:-0}" "$want"; then ok "go $have"; else
    fail "go $have is older than $want (go.mod)" "brew upgrade go (macOS) | https://go.dev/dl/ (Linux)"
  fi
fi

# Bun: the pinned version or newer (CI pins it; a newer one installs the same lockfile).
if ! command -v bun >/dev/null 2>&1; then
  fail "bun $bun_pin" "curl -fsSL https://bun.sh/install | bash -s bun-v$bun_pin"
else
  have=$(bun --version 2>/dev/null)
  if at_least "${have:-0}" "$bun_pin"; then ok "bun $have"; else
    fail "bun $have is older than $bun_pin (package.json packageManager)" "bun upgrade (or: curl -fsSL https://bun.sh/install | bash -s bun-v$bun_pin)"
  fi
fi

# golangci-lint: exactly the Makefile's version, as `make go-lint` requires.
install_lint="go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$lint_pin"
if ! command -v golangci-lint >/dev/null 2>&1; then
  fail "golangci-lint v$lint_pin" "$install_lint"
else
  have=$(golangci-lint --version 2>&1 | sed -n 's/.*version \([0-9.]*\) .*/\1/p')
  if [ "$have" = "$lint_pin" ]; then ok "golangci-lint $have"; else
    fail "golangci-lint ${have:-unknown} is not v$lint_pin (Makefile LINT_VERSION)" "$install_lint"
  fi
fi

# Node: changie's npm shim and the release-notes tests run it; any version.
command -v node >/dev/null 2>&1 && ok "node $(node --version)" || fail "node" "brew install node (macOS) | https://nodejs.org/en/download (Linux)"

# jq: .github/gate.sh and its test.
command -v jq >/dev/null 2>&1 && ok "jq" || fail "jq" "brew install jq (macOS) | apt-get install jq (Linux)"

command -v git >/dev/null 2>&1 && ok "git" || fail "git" "brew install git (macOS) | apt-get install git (Linux)"

# Only the JUnit files of a factory run read gotestsum; without it `go run` fetches it (the network).
if command -v gotestsum >/dev/null 2>&1; then ok "gotestsum"; else
  note "gotestsum missing: only the factory's JUnit run needs it (go run fetches it); go install gotest.tools/gotestsum@$sum_pin"
fi
if command -v docker >/dev/null 2>&1; then ok "docker (make image, image-smoke and e2e also need a running daemon)"; else
  note "docker missing: only make image, image-smoke, e2e and step-image need it"
fi

if [ "$failed" = 0 ]; then echo "doctor: make check can run"; else echo "doctor: make check cannot run"; fi
exit "$failed"

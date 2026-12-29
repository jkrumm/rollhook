# syntax=docker/dockerfile:1
# The image of the `js`, `go` and `marketing-build` steps on the factory's step hosts (project.yaml `steps.<name>.dockerfile`): Ubuntu 24.04 as
# CI's `ubuntu-latest`, with what `make check-js` and `make check-go` run: git, jq and make, the pinned bun, Go and
# golangci-lint, gotestsum for the JUnit files, and Node (changie's npm shim and the release-notes tests run it). Docker is not here:
# the image and container suites (`make image-smoke`, `make e2e`) stay on the dev host, the MacBook and GitHub. The step host
# builds this once per content, from stdin: there is no build context, so nothing here is COPYed.
#
# The tool versions are literals, checked against go.mod and the Makefile by scripts/step-image.test.ts: bump them together.
# Every download is checked by sha256 (amd64 and arm64: a MacBook's VM is arm64).
FROM ubuntu:24.04
# The factory passes BUN: the version of package.json's `packageManager`.
ARG BUN

RUN apt-get update \
 && apt-get install -y --no-install-recommends bash ca-certificates curl git jq libatomic1 make unzip \
 && rm -rf /var/lib/apt/lists/*
# The checkout belongs to the host's user, not the container's: git must not call it a dubious ownership.
RUN git config --system safe.directory '*'

# Go (go.mod's toolchain line), golangci-lint (the Makefile's LINT_VERSION), gotestsum (its GOTESTSUM_VERSION) and Node (the dev host's).
# GOTOOLCHAIN=local: a go.mod newer than this image fails by name instead of downloading a toolchain into a cache the user cannot write.
RUN set -eu; arch="$(dpkg --print-architecture)"; \
 case "$arch" in \
  amd64) go_sha=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91; lint_sha=9bb2f6f4a1d527a30f4dbf185efcb6435e86578f3bef62eb0a476467ca15e758; sum_sha=11ccddeaf708ef228889f9fe2f68291a75b27013ddfc3b18156e094f5f40e8ee; node_sha=a531f5c08156828506cb0db029ef0ed4c4411482a2961763bcb1408ff2dbc0c0; node_arch=x64 ;; \
  arm64) go_sha=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb; lint_sha=528fd13315d32c624407cbd1f8e0193cbb469c3911ff5c998fbc5a40091e1066; sum_sha=7644a4c5cd1bb978d56245aeab25a586ac5ac62adebed20a399548867c13499d; node_sha=7fee839b2ac4e5f1ed4cf56c2e484b317e9ca8e06b7829fa10ba465a98251e67; node_arch=arm64 ;; \
  *) echo "unsupported architecture $arch"; exit 1 ;; \
 esac; \
 fetch() { curl -fsSL -o "/tmp/$2" "$1"; echo "$3  /tmp/$2" | sha256sum -c -; }; \
 fetch "https://go.dev/dl/go1.27.5.linux-$arch.tar.gz" go.tgz "$go_sha"; \
 tar -xzf /tmp/go.tgz -C /usr/local; \
 fetch "https://github.com/golangci/golangci-lint/releases/download/v2.16.0/golangci-lint-2.16.0-linux-$arch.tar.gz" lint.tgz "$lint_sha"; \
 tar -xzf /tmp/lint.tgz -C /usr/local/bin --strip-components=1 "golangci-lint-2.16.0-linux-$arch/golangci-lint"; \
 fetch "https://github.com/gotestyourself/gotestsum/releases/download/v1.13.0/gotestsum_1.13.0_linux_$arch.tar.gz" sum.tgz "$sum_sha"; \
 tar -xzf /tmp/sum.tgz -C /usr/local/bin gotestsum; \
 fetch "https://nodejs.org/dist/v26.15.0/node-v26.15.0-linux-$node_arch.tar.gz" node.tgz "$node_sha"; \
 tar -xzf /tmp/node.tgz -C /usr/local/bin --strip-components=2 "node-v26.15.0-linux-$node_arch/bin/node"; \
 rm /tmp/*.tgz

# Bun: the version the factory passes. The release's own SHASUMS256.txt is the check (a digest per version cannot be a literal here).
RUN set -eu; test -n "$BUN" || { echo "build with --build-arg BUN=<package.json packageManager version>"; exit 1; }; \
 arch="$(dpkg --print-architecture)"; case "$arch" in amd64) bun_arch=x64 ;; arm64) bun_arch=aarch64 ;; esac; \
 base="https://github.com/oven-sh/bun/releases/download/bun-v$BUN"; \
 curl -fsSL -o "/tmp/bun-linux-$bun_arch.zip" "$base/bun-linux-$bun_arch.zip"; \
 curl -fsSL -o /tmp/SHASUMS256.txt "$base/SHASUMS256.txt"; \
 (cd /tmp && grep " bun-linux-$bun_arch.zip\$" SHASUMS256.txt | sha256sum -c -); \
 unzip -q "/tmp/bun-linux-$bun_arch.zip" -d /tmp && mv "/tmp/bun-linux-$bun_arch/bun" /usr/local/bin/bun && ln -s bun /usr/local/bin/bunx; \
 rm -rf /tmp/bun-linux-* /tmp/SHASUMS256.txt

# The factory runs the container as the host's user, never root: every cache a step writes goes to a directory any user can write.
ENV PATH=/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    GOTOOLCHAIN=local \
    GOPATH=/var/cache/go \
    GOCACHE=/var/cache/go/build \
    GOMODCACHE=/var/cache/go/mod \
    GOLANGCI_LINT_CACHE=/var/cache/golangci-lint
RUN mkdir -p /var/cache/go /var/cache/golangci-lint && chmod 1777 /var/cache/go /var/cache/golangci-lint \
 && go version && golangci-lint --version && gotestsum --version && bun --version

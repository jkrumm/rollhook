#!/usr/bin/env bash
# Job docker of release.yml: prints "true" when <version> is the highest v<major>.<minor>.<patch> tag on origin, else
# "false", so a rerun of an older release does not move the image's :latest back. Asks the remote, because the
# clone is shallow. A dry run passes "dev", which is no release.
#
# usage: scripts/release-latest.sh <version>
set -euo pipefail

VERSION="${1:?usage: release-latest.sh <version>}"

refs="$(git ls-remote --tags origin)"
highest="$(printf '%s\n' "$refs" |
  sed -nE 's|.*refs/tags/v([0-9]+\.[0-9]+\.[0-9]+)$|\1|p' |
  sort -t . -k 1,1n -k 2,2n -k 3,3n |
  tail -n 1)"

if [ "v$highest" = "$VERSION" ]; then echo true; else echo false; fi

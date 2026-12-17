#!/usr/bin/env bash
# The coverage floor: reads the profile `go test -coverprofile` wrote (each package measured by its own tests,
# E2E not counted) and fails when internal/ is below COVER_TOTAL_MIN percent (default 80) or any package is below
# COVER_PKG_MIN (default 60). A floor to hold, not a target to raise.
# Not counted: cmd/gendocs (it prints the spec), test-support packages (a directory whose name ends in "test":
# dockertest, telemetrytest) and files with a "Code generated ... DO NOT EDIT." header.
# A package without tests is at 0 % and fails the floor.
# usage: scripts/coverage.sh <profile>
set -euo pipefail
cd "$(dirname "$0")/.."

profile="${1:?usage: scripts/coverage.sh <profile>}"
total_min="${COVER_TOTAL_MIN:-80}"
pkg_min="${COVER_PKG_MIN:-60}"
module=$(sed -n 's/^module //p' go.mod)

generated=$(grep -rl --include='*.go' -E '^// Code generated .* DO NOT EDIT\.$' cmd internal 2>/dev/null | sed "s|^|$module/|" || true)

awk -v module="$module" -v total_min="$total_min" -v pkg_min="$pkg_min" -v generated="$generated" '
  BEGIN {
    n = split(generated, g, "\n")
    for (i = 1; i <= n; i++) skip[g[i]] = 1
  }
  NR == 1 { next }  # mode: ...
  {
    split($1, loc, ":")
    file = loc[1]
    if (file in skip) next
    pkg = file
    sub("/[^/]*$", "", pkg)
    sub("^" module "/", "", pkg)
    base = pkg
    sub(".*/", "", base)
    if (pkg == "cmd/gendocs" || base ~ /test$/) next
    # A block can appear more than once (a test binary that runs another): it counts once, covered if any copy was hit.
    if (!($1 in seen)) { seen[$1] = 1; stmts[pkg] += $2 }
    if ($3 > 0 && !($1 in hit)) { hit[$1] = 1; covered[pkg] += $2 }
  }
  END {
    failed = 0
    for (pkg in stmts) {
      pct = 100 * covered[pkg] / stmts[pkg]
      printf "%-28s %5.1f%%  (%d of %d statements)\n", pkg, pct, covered[pkg], stmts[pkg]
      if (pct < pkg_min) { printf "FAIL %s: %.1f%% is below the package floor of %s%%\n", pkg, pct, pkg_min; failed = 1 }
      if (pkg ~ /^internal\//) { all += stmts[pkg]; hits += covered[pkg] }
    }
    if (all == 0) { print "FAIL: no statements under internal/ in the profile"; exit 1 }
    total = 100 * hits / all
    printf "internal/ total              %5.1f%%  (%d of %d statements)\n", total, hits, all
    if (total < total_min) { printf "FAIL internal/: %.1f%% is below the floor of %s%%\n", total, total_min; failed = 1 }
    exit failed
  }
' "$profile" | sort -k1,1
exit "${PIPESTATUS[0]}"

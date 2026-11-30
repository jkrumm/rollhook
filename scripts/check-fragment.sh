#!/usr/bin/env bash
# Release-notes gate (repo-standards release.md): a branch with a feat or fix commit under the product paths
# must add a changie fragment under .changes/unreleased/. A commit that needs no release note says so with the
# trailer "Changelog: none" (a fix for a bug that never shipped).
#
# usage: scripts/check-fragment.sh [base-ref]   (default origin/master; run inside the repo to check)
set -euo pipefail

BASE_REF="${1:-origin/master}"

# What a user of the server image can notice. Not apps/marketing, e2e, docs, CI, or test files.
PRODUCT_PATHS=(
  cmd internal apps/dashboard packages Dockerfile
  ':(exclude)**/*_test.go' ':(exclude)**/*.test.ts' ':(exclude)**/*.test.tsx'
)

if ! git rev-parse --verify --quiet "$BASE_REF^{commit}" >/dev/null; then
  echo "check-fragment: $BASE_REF not found; gate skipped" >&2
  exit 0
fi
base="$(git merge-base "$BASE_REF" HEAD)"

offenders=()
while IFS= read -r commit; do
  [[ -n "$commit" ]] || continue
  subject="$(git log -1 --format=%s "$commit")"
  [[ "$subject" =~ ^(feat|fix)(\([^\)]*\))?!?: ]] || continue
  git log -1 --format=%B "$commit" | grep -qix 'Changelog: none' && continue
  [[ -n "$(git diff-tree --no-commit-id --name-only -r "$commit" -- "${PRODUCT_PATHS[@]}")" ]] || continue
  offenders+=("$(git log -1 --format='%h %s' "$commit")")
done < <(git log --no-merges --format=%H "$base..HEAD")

if [[ ${#offenders[@]} -eq 0 ]]; then
  exit 0
fi

# lead.md is the release lead, not a change.
added="$(git diff --name-only --no-renames --diff-filter=A "$base" HEAD -- '.changes/unreleased/*.yaml')"
if [[ -n "$added" ]]; then
  exit 0
fi

{
  echo "check-fragment: feat/fix commits change the product, and the branch adds no release-note fragment:"
  printf '  %s\n' "${offenders[@]}"
  echo "Write one sentence for the user, in the same commit:"
  echo "  bunx changie new --kind <Added|Changed|Fixed|Removed|Security> --body \"<sentence>\" --interactive=false"
  echo "A change with no user-visible effect carries the trailer 'Changelog: none' in its commit message."
} >&2
exit 1

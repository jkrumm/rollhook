#!/usr/bin/env bash
# Job cli of release.yml, before it uploads: the tag can be on master while publishing its GitHub release failed, and
# semantic-release then finds the tag and publishes nothing on any later try. Says how to create the release by hand.
#
# usage: scripts/release-published.sh <tag>   (in the checkout of that tag; needs gh and GH_TOKEN)
set -euo pipefail

TAG="${1:?usage: release-published.sh <tag>}"

if gh release view "$TAG" >/dev/null; then
  exit 0
fi

NOTES=".changes/${TAG#v}.md"
# The release name as releaseNameTemplate in .releaserc.json forms it from the notes' first line.
TITLE="$(sed -nE '1{s/^## ([^ ]+) - [^ ]+/v\1/;p;}' "$NOTES")"
# Single-quoted for the shell it is pasted into; a lead's title may hold quotes.
quote="'\\''"
TITLE="'${TITLE//\'/$quote}'"

cat <<MESSAGE
No GitHub release for $TAG. Create it from a checkout of this repository:

  gh release create $TAG --verify-tag --title $TITLE --notes-file $NOTES

Then use "Re-run failed jobs" on this run. Re-running all jobs checks out the old commit and publishes nothing.
MESSAGE
exit 1

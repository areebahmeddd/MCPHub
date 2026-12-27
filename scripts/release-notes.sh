#!/usr/bin/env bash
set -euo pipefail

version=${1:?usage: release-notes.sh vX.Y.Z}
changelog=$(dirname "$0")/../CHANGELOG.md

notes=$(awk -v heading="## [${version#v}]" '
  /^## / { on = index($0, heading) == 1; next }
  on && !/^\[/
' "$changelog")

if [[ -z ${notes//[[:space:]]/} ]]; then
  echo "CHANGELOG.md has no entry for $version" >&2
  exit 1
fi
echo "$notes"

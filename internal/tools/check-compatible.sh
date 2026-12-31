#!/usr/bin/env bash
# Lists what breaks programs that use the latest release, apart from pre-releases. It
# doesn't fail because of a break, because a minor version can have one until version 1.0.
set -euo pipefail

apidiff=("${GO:-go}" run golang.org/x/exp/cmd/apidiff@v0.0.0-20261221221335-b60be12c2001)

if ! tag=$(git describe --tags --abbrev=0 --match 'v*' --exclude '*-*' 2>/dev/null); then
  echo "There is no release yet."
  exit
fi
new=$PWD
old=$(mktemp -d)
trap 'rm -rf "$old"' EXIT
git archive "$tag" | tar -x -C "$old"
cd "$old"
"${apidiff[@]}" -w "$old/release.api" .
cd "$new"
breaks=$("${apidiff[@]}" -incompatible "$old/release.api" .)
if [ -z "$breaks" ]; then
  echo "Nothing breaks programs that use $tag."
else
  printf 'Changes since %s that break programs:\n\n%s\n' "$tag" "$breaks"
fi

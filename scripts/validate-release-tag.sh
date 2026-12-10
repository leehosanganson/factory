#!/usr/bin/env bash
set -euo pipefail

tag=${1:?usage: validate-release-tag.sh <tag>}
# Semantic version core, optionally followed by a prerelease such as v1.2.3-rc.1.
# Build metadata (+...) is not accepted. Numeric prerelease identifiers have no leading zeros.
identifier='(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)'
release_pattern="^v(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)(-${identifier}(\\.${identifier})*)?\$"
if [[ ! "$tag" =~ $release_pattern ]]; then
  echo "Refusing non-semantic version release tag: $tag" >&2
  exit 1
fi

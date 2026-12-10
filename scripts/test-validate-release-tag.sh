#!/usr/bin/env bash
set -euo pipefail

validator="$(dirname "$0")/validate-release-tag.sh"

for tag in v0.0.0 v1.2.3 v10.20.30 v0.1.0-alpha.1 v1.2.3-beta.2 v1.2.3-rc.1 v1.2.3-0.3.7 v1.2.3-x.7.z.92 v1.2.3-alpha-1 v1.2.3-0a v1.2.3-alpha.01a v1.2.3-0-0; do
  bash "$validator" "$tag"
done

for tag in v v1 v1.2 v01.2.3 v1.02.3 v1.2.03 vv1.2.3 1.2.3 v1.2.3- v1.2.3-alpha. v1.2.3-alpha..1 v1.2.3-.alpha v1.2.3-01 v1.2.3-alpha.01 v1.2.3-alpha_1 v1.2.3-alpha/1 v1.2.3+build.1 v1.2.3-rc.1+build.5 v1.2.3+build v1.2.3-rc.1-x+y v1.2.3-α; do
  if bash "$validator" "$tag" >/dev/null 2>&1; then
    echo "validator unexpectedly accepted: $tag" >&2
    exit 1
  fi
done

echo "Release tag validation tests passed."

#!/usr/bin/env bash
# Re-run the unchanged conformance driver against the later byte-verified pin.
set -euo pipefail

if [[ $# != 2 ]]; then
  echo "Usage: $0 PINNED_PI_CHECKOUT REPORT_JSON" >&2
  exit 2
fi
oracle=$(realpath "$1")
report=$(realpath -m "$2")
cd -- "$(dirname -- "$0")/../.."

original=fb0fe823539f6d04850f6e34748c01f01f212e1f
previous=85d8aa1104042064da11f68c1f77cbd931dbb769
pin=23b38e60d3506a7fefc2b31db65e680f4d7a8350
base=$(git rev-parse HEAD)
if [[ -n $(git status --porcelain) ]]; then
  echo "A clean Go checkout is required to identify the tested runtime" >&2
  exit 2
fi
if [[ $(git -C "$oracle" rev-parse HEAD) != "$pin" ]]; then
  echo "The pi checkout must be at $pin" >&2
  exit 2
fi
git -C "$oracle" diff --exit-code "$previous" "$pin" -- packages/schema/src packages/schema/test

# Byte-check tracked sources, tests and fixtures, including non-JSON inputs.
git -C "$oracle" ls-tree -rz --name-only "$pin" -- packages/schema/src packages/schema/test |
  while IFS= read -r -d '' path; do
    git -C "$oracle" cat-file blob "$pin:$path" | cmp - "$oracle/$path"
  done

# Only receipt metadata changes in the copied driver; keep the exact corpus
# checksum, vector expectations and nine expected-failure dispositions.
driver=docs/upstream-v1.7.0/tools/schema-conformance-audit/main.go
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
sed -E \
  -e "s/(pinnedCommit += )\"$original\"/\1\"$pin\"/" \
  -e "s/(testedRuntimeBase += )\"[0-9a-f]{40}\"/\1\"$base\"/" \
  "$driver" > "$scratch/audit.go"
grep -Eq "pinnedCommit += \"$pin\"" "$scratch/audit.go"
grep -Eq "testedRuntimeBase += \"$base\"" "$scratch/audit.go"
printf 'Go candidate: %s\nUpstream pin: %s\n' "$base" "$pin"
go run "$scratch/audit.go" -root "$oracle" -out "$report"

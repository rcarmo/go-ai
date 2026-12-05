#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

source "$repo_root/scripts/project-env.sh"
go_cmd="${GO:-go}"
tmp_root="$PROJECT_TMP_ROOT/runs/model-regeneration"
project_path_usable "$tmp_root"
mkdir -p "$tmp_root"
cache_base="$GO_AI_MODEL_REGEN_CACHE"

upstream_repo_url="${PI_AI_UPSTREAM_REPO_URL:-https://github.com/earendil-works/pi.git}"
upstream_tag="v1.7.0"
upstream_sha="${PI_AI_UPSTREAM_SHA:-fb0fe823539f6d04850f6e34748c01f01f212e1f}"
npm_version="${upstream_tag#v}"
npm_url="${PI_AI_NPM_TARBALL_URL:-https://registry.npmjs.org/@earendil-works/pi-ai/-/pi-ai-$npm_version.tgz}"
npm_sha256="d0dd546e7c7c1dfdab6582be8a177ed1184cc857b6a876d3ef576a1cc8088a12"
manifest_sha256="d9c5aa7766128bc032ebd68e055760530bdf5b3ef56af445c01cc6ab0ba3fce3"
# Image selectors changed in v1.8.0. Chat and classifier still use v1.7.0.
image_tag="v1.8.0"
image_npm_url="${PI_AI_IMAGE_NPM_TARBALL_URL:-https://registry.npmjs.org/@earendil-works/pi-ai/-/pi-ai-${image_tag#v}.tgz}"
image_npm_sha256="5f8b002ff0e38fd7b6d4637c4bc0660ba5d0b833502013263827fd9f408ebcbc"
image_manifest_sha256="f7e273b86b954b29a61deafa6411d88e130d4462b3c10604265d4d0e563eb56b"

workdir="$(mktemp -d "${tmp_root%/}/run-XXXXXX")"
export TMPDIR="$workdir" TMP="$workdir" TEMP="$workdir" GOTMPDIR="$workdir"
cleanup() {
  rm -rf "$workdir"
}
trap cleanup EXIT

fetch_file() {
  local url="$1"
  local out="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$out"
    return
  fi
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$url" "$out" <<'PY'
import sys
import urllib.request
url, out = sys.argv[1], sys.argv[2]
with urllib.request.urlopen(url) as response, open(out, "wb") as fh:
    fh.write(response.read())
PY
    return
  fi
  echo "cannot fetch $url: install curl or python3" >&2
  return 1
}

sha256_file() {
  local file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
    return
  fi
  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print $1}'
    return
  fi
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$file" <<'PY'
import hashlib
import sys
with open(sys.argv[1], "rb") as fh:
    print(hashlib.sha256(fh.read()).hexdigest())
PY
    return
  fi
  echo "cannot compute sha256: install sha256sum, shasum, or python3" >&2
  return 1
}

ensure_source_checkout() {
  local dir="$cache_base/pi-$upstream_sha"
  if [[ ! -d "$dir/.git" ]] || [[ "$(git -C "$dir" rev-parse HEAD 2>/dev/null || true)" != "$upstream_sha" ]]; then
    rm -rf "$dir"
    mkdir -p "$dir"
    git -C "$dir" init -q
    git -C "$dir" remote add origin "$upstream_repo_url"
    git -C "$dir" fetch -q --depth 1 origin "refs/tags/$upstream_tag"
    git -C "$dir" checkout -q --detach FETCH_HEAD
  fi
  local got
  got="$(git -C "$dir" rev-parse HEAD)"
  if [[ "$got" != "$upstream_sha" ]]; then
    echo "upstream source checkout resolved to $got, want $upstream_sha" >&2
    return 1
  fi
  printf '%s\n' "$dir"
}

ensure_npm_package() {
  local npm_version="$1" npm_url="$2" npm_sha256="$3"
  local dir="$cache_base/pi-ai-$npm_version-package"
  local marker="$dir/.sha256"
  if [[ ! -f "$dir/package/dist/models.generated.js" ]] || [[ "$(cat "$marker" 2>/dev/null || true)" != "$npm_sha256" ]]; then
    rm -rf "$dir"
    mkdir -p "$dir"
    local tgz="$workdir/pi-ai-$npm_version.tgz"
    fetch_file "$npm_url" "$tgz"
    local got
    got="$(sha256_file "$tgz")"
    if [[ "$got" != "$npm_sha256" ]]; then
      echo "npm tarball sha256 mismatch: got $got, want $npm_sha256" >&2
      return 1
    fi
    tar -xzf "$tgz" -C "$dir"
    printf '%s\n' "$npm_sha256" > "$marker"
  fi
  printf '%s\n' "$dir/package"
}

if [[ -n "${PI_AI_MODELS_GENERATED_JS:-}" ]]; then
  source_models_js="$PI_AI_MODELS_GENERATED_JS"
else
  npm_package="$(ensure_npm_package "$npm_version" "$npm_url" "$npm_sha256")"
  source_models_js="$npm_package/dist/models.generated.js"
fi

if [[ -n "${PI_AI_IMAGE_MODELS_GENERATED_JS:-}" ]]; then
  image_models_js="$PI_AI_IMAGE_MODELS_GENERATED_JS"
else
  image_package="$(ensure_npm_package "${image_tag#v}" "$image_npm_url" "$image_npm_sha256")"
  image_models_js="$image_package/dist/models.generated.js"
fi

generated_chat="$workdir/models_generated.go"
generated_images="$workdir/image_models_generated.go"
generated_classifiers="$workdir/classifier_models_generated.go"

if [[ ! -f "$source_models_js" ]]; then
  echo "model regeneration source not found: $source_models_js" >&2
  echo "Set PI_AI_MODELS_GENERATED_JS to the exact published dist/models.generated.js" >&2
  exit 1
fi

data_dir="$(dirname "$source_models_js")/providers/data"
manifest="$data_dir/.manifest.json"
if [[ ! -f "$manifest" || "$(sha256_file "$manifest")" != "$manifest_sha256" ]]; then
  echo "model regeneration requires the exact $upstream_tag schema-v6 catalog manifest" >&2
  exit 1
fi

image_data_dir="$(dirname "$image_models_js")/providers/data"
image_manifest="$image_data_dir/.manifest.json"
if [[ ! -f "$image_manifest" || "$(sha256_file "$image_manifest")" != "$image_manifest_sha256" ]]; then
  echo "model regeneration requires the exact $image_tag schema-v6 catalog manifest" >&2
  exit 1
fi

(
  cd "$repo_root"
  generator=("$go_cmd" run ./cmd/generate-models)
  if [[ -n ${GO_AI_HELPER_PROFILE_ROOT:-} ]]; then
    binary=$(mktemp "$GO_AI_HELPER_PROFILE_ROOT/generator-bin-XXXXXX")
    "$go_cmd" build -o "$binary" ./cmd/generate-models
    generator=("$binary")
  fi
  "${generator[@]}" -input "$source_models_js" -data-dir "$data_dir" -kind chat -output "$generated_chat" >/dev/null
  "${generator[@]}" -input "$image_models_js" -data-dir "$image_data_dir" -kind image -output "$generated_images" >/dev/null
  "${generator[@]}" -input "$source_models_js" -data-dir "$data_dir" -kind classifier -output "$generated_classifiers" >/dev/null
)
"$go_cmd" fmt "$generated_chat" "$generated_images" "$generated_classifiers" >/dev/null

compare_generated() {
  local want="$1"
  local got="$2"
  local label="$3" version="$4" source="$5"
  diff -u "$want" "$got" >/dev/null || {
    echo "$label does not match regeneration from exact $version schema-v6 catalog" >&2
    echo "source: $source" >&2
    diff -u "$want" "$got" >&2 || true
    exit 1
  }
}

compare_generated "$repo_root/models_generated.go" "$generated_chat" "models_generated.go" "$upstream_tag" "$source_models_js"
compare_generated "$repo_root/image_models_generated.go" "$generated_images" "image_models_generated.go" "$image_tag" "$image_models_js"
compare_generated "$repo_root/classifier_models_generated.go" "$generated_classifiers" "classifier_models_generated.go" "$upstream_tag" "$source_models_js"
(
  cd "$repo_root"
  "$go_cmd" run ./cmd/check-model-catalog -data-dir "$data_dir" -kinds chat,classifier
  "$go_cmd" run ./cmd/check-model-catalog -data-dir "$image_data_dir" -kinds image
)

echo "chat model regeneration comparator passed"
echo "image model regeneration comparator passed"
echo "classifier model regeneration comparator passed"

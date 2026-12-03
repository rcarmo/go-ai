# Schema conformance audit at v1.7.0

The native public validator matches all **4,213** pinned JSON Schema corpus vectors by pinned upstream runtime behaviour, except one upstream `it.fails` case that Go now evaluates to the official expected value. `Explain` and `Check` agree for all 4,213 vectors. The run found no unexpected compile, check, explanation or result differences.

This receipt covers the unchanged upstream pin `fb0fe823539f6d04850f6e34748c01f01f212e1f` and Go runtime base `f34627d6fea857d649c3966d58f8c556a76c1dc1`.

## Inputs

The driver accepts only that exact Git commit, rejects tracked fixture changes, and rejects any consumed JSON input that is not tracked at the pin. It also compares the computed corpus digest with the recorded pinned digest below, so a caller cannot pass a filtered or assumed-unchanged corpus with matching count fields.

- 144 test files under both `draft2020-12` and `draft7`
- 4,213 vectors
- 36 remote documents at `http://localhost:1234/<relative path>`
- 9 meta-schema resources: draft 7, draft 2020-12, and seven 2020-12 vocabularies
- 189 consumed JSON files in total
- fixture digest: `cc4e4efb31118f4a0c8cf1cf358edc97bd0a0cc70d083d8a0a952414fd120eec`

The digest sorts all used JSON files by relative path and hashes `relative-path + NUL + file bytes`.

## Options

For each vector, the Go driver calls the public `CompileJSONSchema`, `Check` and `Explain` methods with:

- `Draft`: the containing corpus directory (`JSONSchemaReferenceDraft202012` or `JSONSchemaReferenceDraft7`)
- `Resources`: the 45 prepared remote and meta-schema documents above
- `AssertFormats`: `true` only when the fixture path contains `/optional/format/`
- unresolved-reference policy: the `CompileJSONSchema` default (`RejectUnresolvedRefs == false`)
- instance: the fixture JSON as `json.RawMessage`

This follows `packages/schema/test/conformance.test.ts`: formats assert only for optional format files and remain annotations elsewhere. The driver treats an expected failure only by exact vector ID from the nine entries in that source file. New differences fail the reproduction; filenames do not assign policy dispositions.

## Results

| Measure | Count |
|---|---:|
| Vectors | 4,213 |
| Match pinned upstream runtime behaviour | 4,212 |
| Match official fixture values | 4,205 |
| `Explain` validity agrees with `Check` | 4,213 |
| Pinned upstream expected failures | 9 |
| Go inherits pinned upstream expected-failure behaviour | 8 |
| Go passes the official value where upstream expects failure | 1 |
| Unexpected compile, check, explanation or agreement differences | 0 |

The eight inherited failures are exact matches to pi's documented custom-vocabulary, format-assertion, cross-draft and content behaviour. The one resolved case is exactly `draft7/optional/cross-draft > refs to future drafts are processed as future drafts > missing bar is invalid`: pi v1.7.0 returns valid, while Go and the official fixture return invalid. The driver freezes this ID and kind, plus all eight inherited IDs, kinds and boolean values; a swapped 8/1 disposition fails.

The exact nine dispositions and machine-readable counts are in [schema-conformance-v170-audit.json](schema-conformance-v170-audit.json).

## Reproduction

Source the project environment and keep Go serialized under the shared focused-verification lock:

Set `PI_ORACLE` to the unchanged pinned checkout, then run from the Go repository root:

```sh
cd "$(git rev-parse --show-toplevel)"
export PI_ORACLE=/tmp/go-ai/runs/durable-port/pi-fb0fe823539f6d04850f6e34748c01f01f212e1f
source scripts/project-env.sh
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1
exec 9>/tmp/go-ai/v170-focused-verify.lock
flock -x 9
unshare -Urn sh -c '
  ip link set lo up
  unset HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy NO_PROXY no_proxy PI_PARITY_WAVE2_LIVE
  exec go run ./docs/upstream-v1.7.0/tools/schema-conformance-audit \
    -root "$PI_ORACLE" \
    -out /tmp/schema-conformance-v170-audit.json
'
```

Run the unchanged upstream receiver from the same pinned checkout with its already-installed Vitest binary. Do not use `bunx`, because that can attempt package installation:

```sh
cd "$PI_ORACLE/packages/schema"
unshare -Urn sh -c '
  ip link set lo up
  unset HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy NO_PROXY no_proxy PI_PARITY_WAVE2_LIVE
  exec "$PI_ORACLE/node_modules/.bin/vitest" --run test/conformance.test.ts --reporter=dot
'
```

Vitest reported **8,417 passed and 9 expected failures** across 8,426 check and error-agreement assertions. Its full receipt is `/tmp/go-ai/codemode-schema-closure/schema-upstream-vitest-exact.log`.

This audit checks JSON-schema test vectors and `Check`/`Explain` agreement. It does not compare diagnostic strings or cover non-JSON JavaScript values outside this corpus.

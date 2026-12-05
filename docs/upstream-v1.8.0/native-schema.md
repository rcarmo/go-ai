# Native Schema verification at pi v1.8.0

The eight Schema test files, the runtime sources and the test fixtures are unchanged from v1.7.0. All 254 tracked files under `packages/schema/src` and `packages/schema/test` matched their bytes at pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`. The package manifest changes only the version. The archived v1.7.0 run of all eight originals (8,744 passes, nine expected failures, two Symbol skips) is reused as unchanged-source evidence, not reported as a new upstream run.

## Native results

On a clean clone of `5df44cefc7a8b540cdd2c556eac4f9db88dda525`, 208 distinct native Schema witnesses named by the [historical assertion ledgers](../upstream-v1.7.0/assertions/) passed. Fifty historical subtest names used a flattened ordinal; their current run names were matched by the pinned fixture group, vector and description. No name was accepted merely because its parent test passed.

| Pinned assertions | Native evidence and boundary |
| --- | --- |
| `builders.test.ts`, `coerce-typebox.test.ts`, `typebox-static.test.ts` | `TestSchemaBuilderJSONProjection`, `TestSchemaPublicBuilders`, `TestSchemaTypeBoxCoercionProjection`, `TestSchemaTypeBoxNativeScalarProjection` and related named witnesses reran. TypeBox symbols, `Static` inference and the private conversion pass are not native API assertions. |
| `coerce.test.ts`, `validator.test.ts` | The named native coercion, compiled check, parse, copy-on-write and diagnostic witnesses reran. JS member presence, `Function` constructor availability, object freezing and detached method identity are outside the native Go API. Cyclic JS instances are not JSON inputs; no claim is made for those graphs. |
| `equal.test.ts`, `shared.test.ts` | `TestSchemaEqualityOriginalCases` and the named shared-compiler witnesses reran. JS function/regex identity, internal counters and collection via a JS `WeakRef` are excluded. The tests check native retained validator behaviour instead. |
| `conformance.test.ts`: validity and `Check`/`Explain` agreement | The driver ran all 4,213 vectors from the exact 189-file input digest. Go matched 4,212 pinned upstream validity results and agreed on `Check`/`Explain` validity for all 4,213. Eight expected failures match upstream behaviour. One draft-7 cross-draft case matches the official fixture rather than the pinned upstream failure. No unexpected differences. |

The corpus audit does not compare the text of diagnostics; named native tests cover diagnostic cases separately. This packet does not import historical assertion counts as new coverage or cover the rest of the 329-file inventory.

## Reproduction

Run in a clean Go checkout with the pinned pi checkout at `PI_ORACLE`. The wrapper byte-checks the Schema inputs and runs the unchanged audit driver with only the pin and receipt metadata changed. It retains the full corpus digest and exact expected-failure dispositions.

```sh
source scripts/project-env.sh
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1
export GOPROXY=off GOSUMDB=off
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy PI_PARITY_WAVE2_LIVE PI_LIVE_E2E
flock /tmp/go-ai/v170-focused-verify.lock unshare -Urn sh -ec '
  ip link set lo up
  exec bash docs/upstream-v1.8.0/check-schema.sh "$1" "$2"
' sh "$PI_ORACLE" /tmp/pi-v180-schema-audit.json
```

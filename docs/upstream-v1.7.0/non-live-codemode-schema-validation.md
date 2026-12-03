# Non-live Codemode and Schema v1.7.0 validation

## Scope

- Lane base: `bffe9324b1554023ef24b933aaaa06f149364558`
- Source pin: `fb0fe823539f6d04850f6e34748c01f01f212e1f`
- Scope: embedded Codemode execution/source, public declaration and schema compilation/coercion/diagnostics.
- Gortex anchors: `go-ai/durable/codemode_source.go::ParseCodemodeSource`, `go-ai/durable/codemode_runtime.go::CodemodeDelivery`, `go-ai/schema_validation_compile.go::CompileJSONSchema`, `go-ai/schema_validation_external_resources.go::prepareStandaloneSchemaValue`.

## Environment

Go 1.27.3, `CGO_ENABLED=0`, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOFLAGS=-p=1`, shared verification lock. Native ledgers were selected through their pinned `nativeTests` entries and rerun twice with shuffle 42.

## Results

All exact Codemode/Schema ledger-native selectors passed:

- root: 1.050s
- durable: 59.095s
- durable/tools: 1.658s
- internal/quickjs: 35.553s
- tests: 0.054s

Explicitly retained boundaries include JavaScript `vm.Script`/Worker/process mechanics, WASM/worker heap and identity observations, TypeBox symbol-backed keys, JavaScript detached object identity and direct cyclic host graphs. These remain partial/unmatched unless a Go-native observable contract exists and is demonstrated. No live provider call or host process claim is made.

## Combined Codemode and Schema gate

Commit `ff2ba3978fad5c24a068605740703f5661c746a7` passed the full shuffled offline Go suite with Go 1.27.3 on Linux arm64, `CGO_ENABLED=0`, seed 42 and a loopback-only network namespace. Durable took 868.244 seconds, Durable Tools 24.453 seconds and QuickJS 30.912 seconds. Vet and Staticcheck v0.8.2 passed with a file-only module proxy. The reviewed implementation preserves deterministic call and drain order, remote cancellation causes and legacy replay. Schema adds native builders and exact typed coercion while keeping raw JSON separate from native BigInt values.

| Pinned test area | Mapped | Partial | Unmatched |
| --- | ---: | ---: | ---: |
| Codemode | 217 | 37 | 17 |
| Schema | 757 | 53 | 4 |

The regenerated crosswalk contains 8,556 assertion sites across 311 directly scoped files, accounting for all 324 inventory files. Compared with `f34627d6`, it adds 81 assertion locators and maps 125 more sites. The byte-pinned expectations and unrelated ledger rows are unchanged. Remaining findings include Node/Bun Worker and process identity, the native setup-size limit and error envelopes, TypeScript-only Static inference, Symbol and WeakRef behaviour, and direct cyclic JavaScript objects.

The six unchanged Codemode files passed 231 cases. Vitest passed 8,744 cases across the eight byte-verified Schema files, with nine expected failures and two symbol skips. A separate TypeScript 7.0.2 check covered the pinned static and coercion tests. The native [full fixture audit](schema-conformance-v170-audit.md) reproduced 4,212 of 4,213 pinned runtime outcomes. Go matched 4,205 official values: it inherits eight upstream expected failures and matches the official expectation on one case upstream marks as an expected failure. `Check` and `Explain` agreed on all 4,213 vectors.

Two integration retries tightened test synchronization without production or deadline changes. The worker-abort witness now requires an admitted call, caller cancellation and joined release before cleanup. The Durable park/crash fixture now checks actual committed SQLite progress before sending `SIGKILL`. Its earlier failure also reproduced on unchanged `f34627d6`.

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

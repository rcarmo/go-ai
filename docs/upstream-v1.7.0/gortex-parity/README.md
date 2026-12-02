# Gortex public-API parity scan (v1.7.0)

This scan compares the **public API surface** of upstream pi v1.7.0 (`fb0fe823539f6d04850f6e34748c01f01f212e1f`) with go-ai, using the Gortex code graph. It measures **symbol-level correspondence only**. Behavioural parity is measured by the assertion crosswalk ([`../test-crosswalk.tsv`](../test-crosswalk.tsv)) and the native test suites, not by this scan.

## Method

- **Tool:** Gortex `v0.64.12-rcarmo.pre.2+d702d4f`, the [rcarmo/gortex](https://github.com/rcarmo/gortex/releases/tag/rcarmo-v0.64.12-pre.2) release binary for linux/arm64. Its SHA-256 was checked against `SHA256SUMS`.
- **Graphs:**
  - go-ai at `wip/audit-fix-1130`.
  - A subset of the pinned upstream: `packages/{durable,codemode,schema,ai}/{src,test}`.
  - Both were exported as GraphML with `gortex export --format graphml --no-synthetic`.
- **Upstream public surface:** each `package.json` `exports` entry point resolves to its source file. Re-export chains (`export {…} from`, `export * from`, aliases) are followed to the defining declaration in the graph. Members of exported classes and interfaces are included, except private members, `#`/`_` names and constructors.
- **Matching:** names are normalised (case, `_`, `Doc`→`Document`). The `create*` → `New*` and `is*` variants are also tried. Matches are scoped to the Go area that owns each package:

  | Upstream package | Go area |
  |---|---|
  | durable, codemode | `durable/`, `internal/quickjs/` |
  | schema | root package |
  | ai | root package, `inference/`, `oauth/`, `images/`, `transports/`, `internal/` |

  Members match only when the Go receiver corresponds to the upstream owner.
- **"Tested"** means the matched Go symbol has a direct `calls`, `references` or `instantiates` edge from a `_test.go` node in the graph.
- [`public-parity.ts`](public-parity.ts) reproduces the scan; [`kinds.ts`](kinds.ts) produces the table below.

## Results

| Package | Public symbols | Name-matched | Matched and directly tested | Unmatched, mentioned in docs |
|---|---:|---:|---:|---:|
| durable | 710 (388 top-level, 322 members) | 280 | 181 | 53 |
| codemode | 80 | 10 | 8 | 10 |
| schema | 43 | 1 | 1 | 29 |
| ai | 895 | 212 | 151 | 81 |

By kind:

| Package | Kind | Upstream | Name-matched | Gap |
|---|---|---:|---:|---:|
| durable | function | 54 | 14 | 40 |
| durable | value | 38 | 11 | 27 |
| durable | type | 283 | 138 | 145 |
| durable | member | 322 | 117 | 205 |
| codemode | all | 80 | 10 | 70 |
| schema | all | 43 | 1 | 42 |
| ai | function | 323 | 105 | 218 |
| ai | value | 210 | 11 | 199 |
| ai | type | 262 | 81 | 181 |
| ai | member | 100 | 15 | 85 |

Per-symbol rows are in [`public-api-parity.tsv`](public-api-parity.tsv), per-entry-point rollups in [`public-api-entries.tsv`](public-api-entries.tsv), and unmatched functions, values and classes in [`gap-functions-values.tsv`](gap-functions-values.tsv).

## Interpretation

Name matching **understates** parity. The Go port uses idiomatic Go shapes rather than a name-for-name translation.

Of 19 unmatched Durable functions, values and classes checked by hand, 11 have Go equivalents under different names or shapes:

| Upstream | Go equivalent |
|---|---|
| `defineExtension`, `defineTool` | the `Extension` and `ToolRegistration` structs |
| `wrapTool` | `extension_wrap.go`, `hooks.go` |
| `hookTask` | `generation_hook_tasks.go` |
| `ROOT_CONVERSATION_ID` | `harness.go` |
| `createCodemodeTool` | `codemode_catalog.go` |
| `createToolSearchTool` | `codemode_discovery.go` |
| `createBashTool` | `durable/tools/bash.go` |
| `createReadTool` | `durable/tools/read.go` |
| `applySqliteMigrations` | migration paths in `task_definition.go`, `generation.go` |
| `DURABLE_TELEMETRY_SCHEMA` | `telemetry.go` |

Further concepts exist in different shapes. Document families are a `Family` flag on documents; sections are `Extension.Sections []PromptSection`; retry policy is `RetryPolicy` in `retry.go`.

The `ai` provider modules (`providers/*.ts`, `*.models.ts`, `api/*.ts`) score 0 by name throughout. go-ai implements them as a generated, data-driven catalog. The catalog check reports all 1,858 published records matching.

These upstream surfaces have **no Go counterpart** in the scan or in a manual search:

| Surface | Disposition |
|---|---|
| `storage/jsonl`, `storage/indexeddb`, `storage/sqlite/cloudflare` (`openDurableObjectSqliteStorage`), Cloudflare image/codemode adapters | Alternate engines and hosts. Approved exclusion. |
| `images` Photon adapters (`createPhotonImages`, node and cloudflare variants) | Replaced by native Go image fitting (`durable/tools/image_fit.go`, `image_lanczos.go`, `image_prepare.go`) with no Photon/WASM dependency. Implementation adaptation; not name-matchable. |
| `testing` kit (`createStorageConformance`, `registerStorageConformance`, `createEnvConformance`, storage benchmark seeds, `TIMING_SCALE`) | go-ai keeps conformance as internal Go tests (`storage_conformance_test.go`) rather than an exported kit. Implementation adaptation. |
| `tools` bundle helper (`createCodingTools`, `CodingTools`) | Go exposes the individual tools (`tools.Read`, `Write`, `Edit`, `Bash`, `PowerShell`) as `ToolRegistration` constructors, so `create*Tool` names map to these; the one-call bundle is absent. Open (convenience API). |
| Exported default policy constants (`DEFAULT_COMPACTION_POLICY`, `DEFAULT_PROGRESS_POLICY`, `DEFAULT_RETRY_POLICY`, `DEFAULT_IMAGE_LIMITS`) | Defaults live inside Go settings constructors. Not exported as named values. |
| `schema` builders and checks (`builders.ts`, `checks.ts`, TypeBox-shaped API) | go-ai exposes JSON-Schema compile/validate (`CompileJSONSchema`) rather than the TypeBox builder API. Documented adaptation: 29 of 42 gaps are mentioned in docs. |

## Conclusion

The scan shows no unexplained **missing subsystem** in Durable outside the approved alternate-engine and host exclusions. One open item remains: the exported coding-tools bundle (`createCodingTools`/`CodingTools`). The Photon image adapters are replaced by native Go image fitting. Most other name gaps are Go renames, constructor or struct shapes, or deliberately unexported defaults.

This scan does not establish full compliance. Semantic parity remains governed by the assertion crosswalk (4,227 mapped, 3,964 partial, 284 unmatched) and the native test suites.

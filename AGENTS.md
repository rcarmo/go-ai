## Active port target

The active target is the official pi v1.7.0 release at `fb0fe823539f6d04850f6e34748c01f01f212e1f`. This supersedes v1.6.1 and older targets; their pins and receipts are historical evidence. Use [the v1.7.0 verification log and inventory](docs/upstream-v1.7.0/README.md) and the editable plan for execution scope and evidence. Verify unchanged pinned originals before changing the native port or its tests. Keep scoped work separate from the acceptance, profiling and publishing gates, which require explicit authorisation.

<!-- RUI-PROFILE-LIFECYCLE-20261005 -->
## Current profiling and cleanup rule — supersedes older text below

Rui's explicit rule: **profile and tune during pre-release tests; remove profiling data immediately after analysis/use.** Ordinary development tests do not require profiling on every run. Targeted diagnostic profiling is optional when useful and follows the same disposal rule.

- During pre-release verification, capture CPU and heap/allocation behaviour, analyse hotspots and tune avoidable allocations/repeated work. Compare equivalent workloads without weakening correctness/security/numerical contracts. For Go, inspect CPU, alloc_space and alloc_objects; coverage alone is not profiling.
- **Act on measured outliers before declaring profiling complete.** Rank material CPU, allocation, memory, latency and repeated-work outliers; investigate their cause and implement safe fixes, then remeasure equivalent workloads and verify correctness. Recording a hotspot and deleting captures is not completion. Judge optimizations by their measured overall benefit, not a zero-regression rule for every metric. Minor, quantified regressions in secondary performance/resource metrics are acceptable when justified by a larger verified improvement or a concrete incremental path to it. Compare equivalent workloads, account for measurement noise, document absolute and relative changes, downstream impact and the next validation step; do not assume speculative future gains. Preserve correctness, cancellation, security, isolation and numerical contracts. Revert changes with no demonstrated benefit or unacceptable net regressions; do not automatically reject a useful increment merely because another metric moves slightly backwards. Prioritise completing the release unless measurements show a major performance issue; do not expand optimisation indefinitely. Minor residual issues and justified secondary regressions may be documented as non-blocking follow-ups under Rui’s release direction. If a major outlier cannot safely be fixed within scope, record its measurements, cause or uncertainty, attempted fixes, concrete blocker and an owned follow-up; explicitly disclose it as unresolved and obtain Rui’s acceptance before treating pre-release profiling as complete. Do not silently defer it because an API contract or harness is involved; investigate contract-preserving options first. Dispose of captures only after the current analysis/comparison is finished; retain concise before/after conclusions, not raw archives.
- Keep captures and matching artifacts only while the current analysis needs them. Once used, immediately delete raw profiles, traces, matching test binaries, temporary fixtures and disposable logs, including failed/probe artifacts after diagnosis. Retain only concise conclusions and important measurements/limitations. Do not keep indefinite raw archives or copy them into exports/reports/evidence to evade cleanup.
- Remove all completed disposable cache/build/test/run data promptly. Never delete files still in use: finish or safely pause the owning job and clean at a safe boundary. Preserve source, installed toolchains, durable datasets/checkpoints and intentional release assets. Minimise disk usage; no random exports or redundant snapshots.
- This rule overrides **every conflicting older paragraph in this file and linked local guidance**, including “profile every test”, “unprofiled tests prohibited”, “retain all raw evidence”, “never delete profiles” and cleanup exclusions based only on an evidence/profiles directory name. Update helper/CI cleanup behaviour accordingly; do not weaken pre-release analysis.
- Existing no-agent-contact and execution-pause rules remain unchanged. This policy grants no unsolicited coordination or automatic job restart.
<!-- /RUI-PROFILE-LIFECYCLE-20261005 -->



# Coding

* Follow YAGNI principles.

## Active v1.5.0 scope and pure-Go requirement

* Rui's 2026-11-11 clarification: **this is a port with no users; backwards compatibility with the existing native Go implementation is not a constraint.** Full alignment with the pinned upstream is the goal. Replace incompatible native behaviour/APIs and update callers and tests against upstream rather than preserving a second contract. Existing data, secrets, unrelated work and immutable published assets remain protected.
* **Be proactive within the authorised alignment task.** Continue through implementation, source-derived/ported regressions, crosswalk updates and validation; do not stop after each bounded fix awaiting another “continue”. Commit and push verified changes under the existing explicit authority, and distinguish progress from full acceptance. Proactivity does not authorise unrelated work, delegation, destructive operations or release publication.

* Rui requires **all aspects** of official upstream v1.5.0 at `f9a26365568127461c47a07a37dcb42c140a3ac5`: pi-ai, pi-durable, pi-codemode and their relevant schema, dependency, metadata and test contracts. The scope extends beyond SQLite. Full alignment and release acceptance are unverified; use [the release inventory](docs/upstream-v1.5.0/README.md) for current limits.
* Rui's current clarification: **pi-durable must be a drop-in replacement for the pinned original, not an alternate runtime contract.** Preserve original public API semantics, canonical serialized records/writes/cursors, storage/migration contracts, publication/continuation ordering, recovery and readonly sharing. A second API with different guarantees, native-envelope normalization in acceptance tests, or a broad “Go adaptation”/N/A label does not establish compatibility. Idiomatic Go syntax must not shift semantic workarounds to consumers. Keep original tests/assertions authoritative; preserve private legacy data without presenting its format as canonical.
* Build, test, profile and static-analysis paths use **`CGO_ENABLED=0` only**. `Makefile` overrides and exports this setting; CI uses it for both jobs. Direct commands must source `scripts/project-env.sh` and explicitly export `CGO_ENABLED=0`. There is no authorised CGO=1 matrix or exception.
* Rui's 2026-11-03 clarification: **SQLite is the sole storage backend**, using CGO-free `modernc.org/sqlite`. Remove legacy Memory/Journal implementations and backend-selection paths; migrate shared test fixtures to SQLite without weakening storage, cancellation, ownership or security assertions. SQLite in-memory/file configurations, if needed, remain one engine; test fault-injection adapters do not introduce alternative storage implementations. Preserve existing durable data and immutable published assets. Older instructions to preserve memory/journal/SQLite coverage are superseded. A build tag, stub, skip or optional-SQLite label cannot satisfy the requirement. SQLite facade/schema/migration and wider-platform acceptance remain unverified.
* Go's race detector requires CGO. `make test-race` fails with an explicit explanation and is excluded from reproducibility/CI. Ordinary, shuffled, deterministic and profiled tests provide no race-detector coverage. Earlier CGO=1/race receipts retain only their historical scope.
* These instructions supersede every older release target, optional-SQLite qualification and CGO/race requirement. Earlier receipts provide historical context only; they do not establish v1.5.0 acceptance. Audit remaining runtime identity, generated-schema/catalogue and regeneration pins against v1.5.0. Reconcile retained legacy tests with its actual source, revise obsolete expectations and remove superseded active guidance. Immutable published refs/assets and unrelated work remain protected. No automatic job restart, agent contact, hosted dispatch or release publication is authorised; pushing requires the user's separate authority.

## Project-owned cache and temporary paths

- Canonical host root: `/workspace/tmp/go-ai/`. Reproducible caches use `cache/go-build`, `cache/go-mod`, `cache/go-path`, `cache/model-regeneration`, `cache/xdg`, `cache/npm`, `cache/bun`, and `cache/python`; ordinary build scratch uses `build/tmp`; isolated tests/regeneration use `runs/<purpose>/<run-id>`.
- `Makefile` exports `TMPDIR`, `TMP`, `TEMP`, `GOTMPDIR`, `GOCACHE`, `GOMODCACHE`, `GOPATH` and relevant Python/Bun/npm cache variables. Helpers source `scripts/project-env.sh`, which rejects paths outside the project root. For direct shell work, `source scripts/project-env.sh` before Go/Bun/Python commands. Never fall back to bare `/tmp` or home caches.
- The vendored `scripts/project-tmp.sh` snapshots inherited `TMPDIR` as `PROJECT_ORIGINAL_TMPDIR` and resolves once before exporting child paths. `PROJECT_TMP_BASE` selects `<base>/go-ai`; compatible `PROJECT_TMP_ROOT` must be absolute and end in `go-ai`. If both are set they must agree. Invalid, unusable or symlinked paths fail without fallback (this host's `/workspace` alias is allowed). CI chooses `$RUNNER_TEMP/go-ai`, original `$TMPDIR/go-ai`, then platform `/tmp/go-ai`, even when `/workspace` exists. Local hosts choose writable `/workspace/tmp/go-ai`, then platform `/tmp/go-ai`. Propagate the chosen root to children to prevent double nesting. CI requires no host-only helper or `/workspace/Makefile`.
- All fallback roots use the same `cache`, `build`, `tests`, `logs`, `runs` and `evidence` layout. `tests`/`logs` are disposable; test logs and profiles in `evidence` are transient and deleted immediately after analysis. Installed Go binaries/toolchains and pinned reference/data assets are preserved; this migration does not delete or relocate them.
- Capture CPU/heap profiles and matching binaries in transient `evidence/profiles` directories. After analysis, dispose them and full logs immediately; keep concise findings in `evidence/analysis`. The wrapper creates unique `runs/tests` scratch and removes it on exit. Test mutations must not target source/cache/conclusions.
- `make project-tmp-init` validates/creates paths without deletion. `clean` preserves conclusions and SBOM/release assets. Completed captures/runs/caches are disposable; never remove active work, source, fixtures/datasets, checkpoints or publication assets. No cross-project cleanup. Old completed go-ai profile/clone/log trees were disposed at Rui's request; old raw-evidence pointers are historical.

## Source tree layout

- Runnable repository tools live under `cmd/<name>/main.go` (`go run ./cmd/generate-models`). Shell/Python orchestration stays in `scripts/`; runnable user examples stay in `examples/<name>/`.
- Keep public library packages/import paths intact; a `pkg/` wrapper is not required by Go. Private implementation packages belong under `internal/`.
- Keep reorganisations mechanical and separate from runtime fixes. Regenerate catalogue headers with the command, never by editing generated files.

- The repository root is the public `goai` package. Keep production `.go` files and generated `models_generated.go` at the root unless a package-neutral move is proven necessary.
- Black-box tests that declare `package goai_test` live under `tests/` so the root public package stays focused on exported implementation files.
- White-box tests that need unexported access remain beside their package code, including any root tests that declare `package goai`.
- Generated files stay at their documented generator destinations; update generators and pinned inputs rather than hand-editing generated output.

## Change discipline

- Read relevant files before editing; never edit blind.
- Keep changes minimal and scoped. Preserve public compatibility unless a release audit explicitly requires a breaking change.
- Target the active official v1.5.0 contract across AI, durable and codemode. Rui's earlier removal of legacy durable API/journal compatibility remains in force; required upstream breaking semantics may change the native API. Preserve correctness, cancellation, ownership/security fences, unrelated compatibility and published refs/assets. Do not delete existing coverage merely because it tests an older surface.
- Do not hand-edit generated artifacts. Generated Go source and image/text catalogs must come from exact pinned upstream inputs and checked-in generators.
- Preserve unrelated local work and do not weaken existing tests or gates.
- Consolidate related tests while porting. Use coherent, version-neutral suite filenames instead of adding a file for every release delta. Keep source pins in comments/fixtures, update crosswalks, and verify that moves preserve test targets and assertions.

## Upstream semantic alignment

### Test-first porting — Rui's instruction, 31 October 2026

**Port the pinned upstream tests first, then verify whether the unchanged native implementation passes.** This order is mandatory for convergence work.

- Read the relevant upstream tests at the pinned revision before changing production code. Translate their inputs, scenarios and assertions into native tests through the real production paths. Reuse existing coverage only after verifying that it checks the same contract; maintain the per-test crosswalk.
- Run those tests against the unchanged implementation and record which pass or fail. A test-harness error is not a demonstrated implementation failure. If a case already passes, do not change production code for it.
- Preserve upstream assertions. Identify language/API adaptations explicitly, including assertions that cannot be represented natively. Do not silently weaken expectations, replace the behaviour under test with a helper or stub, or label a partial port as passing the complete upstream test.
- Fix demonstrated failures with the smallest contract-preserving change, then rerun the failing tests and applicable pure-Go regression and validation gates. Do not implement a speculative fix first and add tests afterwards.
- If upstream lacks a test for a concrete source delta, add a narrowly scoped source-derived regression first and distinguish it from a translated upstream test. Establish the current failure before changing production code; independent probes supplement the upstream suite and do not replace it.
- Keep unresolved differences explicit and preserve correctness, cancellation, ownership, security, DTO authority and numerical contracts. Passing a development slice does not establish full convergence or acceptance; the pre-release profiling and cleanup rules still apply.

### Scope and contracts

- **Full semantic alignment is always the goal of upstream convergence.** Matching API names, selected features or happy-path outputs is not sufficient. This applies to pi-ai, pi-durable and pi-codemode together, including their interactions.
- Cover observable behaviour and contracts: wire/event shapes, streaming and finalisation, validation/errors, ordering, cancellation, retries/timers, ownership and security boundaries, storage durability/adoption, watches, replay/checkpoints, usage accounting and worker isolation. Include relevant schemas, configuration, dependencies, generated metadata, fixtures and tests; do not silently omit changes outside production source files.
- Go-specific implementations and API adaptations are acceptable only when their observable semantics match the pinned upstream target. Port required upstream breaking semantics and update affected callers/tests; do not preserve obsolete behaviour merely for compatibility or assume that similarly named native features are equivalent. Unrelated public compatibility and published refs/assets remain protected.
- Pin the exact upstream v1.5.0 target before implementation. Earlier release pins are comparison inputs only, not acceptance targets. Maintain a complete changed-path disposition and upstream-test crosswalk. Verify through real production paths, translated upstream regressions, independent references where practical, adversarial/fault cases and applicable full-suite gates. Catalogue alignment requires full-record comparisons, not counts alone.
- Work may land in bounded, tested slices, but partial progress is not full parity. Keep each unverified behaviour and unresolved difference explicit, with its cause, impact and next action. Any intentional semantic divergence requires Rui's explicit acceptance; documentation or a broad N/A label alone does not establish alignment.
- Rui’s sole current target is official upstream v1.5.0 at `f9a26365568127461c47a07a37dcb42c140a3ac5`. Earlier moving-main inventories and release receipts are historical. Use `docs/upstream-v1.5.0/README.md` for current scope and unresolved contracts. Post-release main changes are excluded unless Rui authorises them. Do not preserve obsolete behaviour to satisfy legacy tests; revise those tests against the pinned release.

## Official release discovery and bounds

- Audit official `@earendil-works/pi-ai` v1.5.0 at the exact target above. Historical tags may identify changes but never define current expected behaviour. Do not generate release parity from upstream `main` unless explicitly instructed.
- Before implementation, record:
  - upstream release tag and tag SHA;
  - any historical comparison tag and SHA, clearly separated from the sole acceptance target;
  - npm package version, artifact provenance/path, and npm SHA-256;
  - exact changed-path `name-status` list and counts;
  - final upstream test corpus and changed-test markers;
  - full-record text and image catalog old→new counts plus added/removed/changed record counts.
- Keep exact source checkouts/artifacts reproducible and referenced from `RELEASE.md` and release ledgers.

## Coverage and evidence

- Maintain root `RELEASE.md` for every upstream `@earendil-works/pi-ai` release audit.
- Maintain the exact changed-path disposition matrix and per-file upstream test crosswalk alongside `RELEASE.md`.
- Every applicable upstream runtime/provider delta must be covered through production Go paths, not helper-only substitutes where transport differs.
- Prefer deterministic production-path tests for wire serialization, raw HTTP/SSE, parser behavior, replay semantics, errors, cancellation, usage accounting, and generated catalog metadata.
- Label live-credential/network-only remainders separately; give narrow, precise N/A rationales.
- No hidden skips, broad TODO classifications, test weakening, or unproven completion claims.
- `RELEASE.md` must record every Go implementation, fix, adaptation, N/A decision, local validation result, deliberate fault-gate result, SBOM/security evidence, hosted CI evidence, and final/rollback SHAs.

## Acceptance profiling and disposal

- **Run Go CPU and allocation profiling for acceptance/pre-release validation; ordinary development tests do not require profiling.** Targeted diagnostic profiling is optional and follows the same analysis/disposal rule. Use focused unprofiled regressions while implementing convergence slices; preparing benchmark fixtures does not require running them on every edit. At acceptance (including pre-release), capture CPU, alloc_space and alloc_objects, analyse hotspots, tune avoidable work and remeasure equivalent workloads before claiming acceptance. The profiling commands/wrappers below apply at that boundary.
- Delete raw captures, matching binaries, traces and disposable logs immediately after acceptance analysis/use; retain only concise conclusions and measured results. Missing or incomplete capture is a limitation, not a profiling pass. Preserve active-job files until a safe boundary, source, durable datasets/checkpoints and intentional release artifacts.

- Use `make test` for ordinary development tests. It calls ordinary `go test` with `PACKAGES` and `TEST_FLAGS`, using unique `runs/tests/ordinary-*` scratch through the same project environment and removing only that scratch on exit. It has no full-suite or profiling prerequisite.
- At acceptance/pre-release, use `make test-profile`, `make test-shuffle`, `make test-deterministic`, `make coverage`, `make bench` or `make fuzz`. These retain `scripts/test-profile.sh`, package-by-package cumulative CPU, `alloc_space` and `alloc_objects` analysis, concise conclusions and immediate raw-output disposal. `make test-repro` retains acceptance profiling through `test-profile`. Profiling and measured-outlier tuning remain mandatory at this boundary.
- Focus an ordinary run with `make test PACKAGES=./durable TEST_FLAGS='-run TestName -count=3'`, replacing `TestName` with an existing test. Use `make test-profile` with the same flags for optional diagnostics or acceptance profiling. `PROFILE_ROOT` is transient capture storage below the selected project root; disposable test roots use `runs/tests/<run-id>/`. The profiling wrapper rejects a successful run if required capture/analysis is missing. Exit traps dispose incomplete output too, after recording capture failures.
- Direct focused runs may use `go test ./package -cpuprofile=<run>/cpu.pprof -memprofile=<run>/heap.pprof -o <run>/test.bin`, followed by `go tool pprof -top -cum` for CPU and `-top -alloc_space` / `-top -alloc_objects` for heap. Capture separate profiles per package when testing several packages.
- Analyse profiles after failures too. Build failures and process crashes may prevent complete profiles; record a concise diagnostic and explicitly note unavailable data, then dispose failed output. Subprocess tests must profile their child work or explicitly use a profiled parent fixture; never silently drop child profiling.
- Inspect allocation and CPU call chains after each profiled run. Record measured reductions against comparable workloads, or state why no safe change applies. Generated reports enforce capture and provide the starting analysis; they do not replace engineering judgement. Do not weaken assertions, increase acceptance deadlines or skip verification to improve performance numbers.

## Local gates and review

- Rui's current validation instruction (28 October 2026): use one modern Go toolchain only, currently Go 1.27.3 (explicitly approved to remediate GO-2026-6809), for remaining work. Do not repeat minimum-version or dual-toolchain runs. Existing historical receipts and the declared module minimum keep their original scope; this instruction changes ongoing validation, not compatibility metadata.

- Required local validation for upstream release parity includes:
  - focused tests for every changed behavior;
  - full-record clean text and image regeneration checks;
  - independent deliberate text and image fault gates proving regeneration comparators fail on real drift;
  - `make test` and acceptance/pre-release `make test-profile`;
  - `make test-shuffle`;
  - `make vet` (`CGO_ENABLED=0`);
  - `make staticcheck`;
  - `make check-logging`;
  - `make test-repro`.
- Inspect diffs, generated drift, and `git diff --check` before committing.
- Resolve reviewer/auditor findings locally before the one final candidate push.

## Git and CI workflow

- Never use `git rebase`. Always use `git merge` / `git pull --no-rebase`.
- Commit as `Rui Carmo <392683+rcarmo@users.noreply.github.com>` unless explicitly told otherwise.
- Configure both local and global Git identity before committing:
  - `git config user.name "Rui Carmo"`
  - `git config user.email "392683+rcarmo@users.noreply.github.com"`
  - `git config --global user.name "Rui Carmo"`
  - `git config --global user.email "392683+rcarmo@users.noreply.github.com"`
- Use a local-first workflow: finish implementation, docs, regeneration, deliberate fault gates, focused/full pure-Go tests, static checks, SBOM/security checks, and git hygiene locally before pushing.
- Hosted CI runs only for explicit release preparation, after local validation. `.github/workflows/ci.yml` has no push, pull-request or scheduled trigger. Dispatch it on the candidate ref with `release_preparation=true`; a dispatch without confirmation skips validation. Do not use hosted CI as an iterative debugging loop.
- Weekly security review and urgent-advisory review are local/operator work; they do not automatically dispatch CI. Keep release security, SBOM, licence, profiling and fuzz gates intact. The pure-Go policy excludes the CGO-dependent race detector; no equivalent race coverage is available.
- Record the tested runtime SHA and any later docs-only SHA separately. SBOM publication remains an independent manual workflow requiring explicit publication authority.
- Final release parity state must be clean and synced with `origin/main`, Rui-authored, and non-rebased.

## Supply chain, SBOM, security, and licenses

- `make sbom` must generate a CycloneDX JSON SBOM plus SHA-256 checksum under the gitignored stable artifact directory `artifacts/` (`artifacts/sbom.cdx.json` and `artifacts/sbom.cdx.json.sha256`).
- SBOM generation uses the pinned `cyclonedx-gomod` version recorded in `Makefile`; do not use unpinned SBOM tooling.
- The SBOM must identify the root Go module/revision and resolved direct + transitive dependencies from `go.mod`/`go.sum`, avoid secrets and local absolute paths, and be normalized/reproducible or clearly artifact-only.
- `make sbom-check` must regenerate and validate the SBOM schema, required fields, checksum, root component, and non-empty dependency output; stale, malformed, path-leaking, or empty dependency SBOMs fail.
- `make vuln-check` must run a pinned `govulncheck` version. High/critical findings require documented owner, rationale, mitigation, and expiry before release completion.
- `make license-check` must run a pinned license scanner. Incompatible or unknown licenses require documented owner, rationale, mitigation, and expiry; never silently ignore them.
- Final CI must generate, validate, scan, and upload the SBOM and checksum with retention. Release evidence must record the SBOM tool/version, artifact names, digest, vulnerability scan disposition, and license review disposition.
- Do not commit volatile SBOM output or checksums.

## Native release tags and SBOM publication

- Publish accepted native versions under `vX.Y.Z`. The tag must be an annotated Git tag authored by `Rui Carmo <392683+rcarmo@users.noreply.github.com>` and must peel to the accepted runtime commit. Lightweight tags, bot-authored tags, docs/tooling heads, and overwritten or force-updated tags are invalid. Exception: on 2026-11-30 the owner directed a one-time history rewrite of every `rui.carmo@gmail.com` commit and tag to the GitHub identity; all existing tags were force-updated to the rewritten, tree-identical commits (pre-rewrite bundle kept outside Git).
- Treat the peeled tag commit as the release target. GitHub's `target_commitish` field may report `main` for a release created from an existing annotated tag; it is not the provenance authority.
- Check that the native tag and release are absent immediately before creation. Create the annotated tag with create-only semantics, then verify its object type, tagger identity, and peeled commit before creating the release.
- Keep `upstream-vX.Y.Z` tags and releases as immutable historical aliases. Do not retarget them, replace their assets, or use their SBOM as the native release SBOM.
- Generate native SBOM assets from the exact accepted runtime. The CycloneDX root version, purl, and bom-ref must match `X.Y.Z`; the root must record the exact peeled commit as its VCS revision and have a root dependency edge.
- Publish only the canonical `sbom.cdx.json` and `sbom.cdx.json.sha256` assets unless a release contract explicitly adds another asset. Download the public assets after publication, validate the checksum, and compare them with the accepted local or exact-SHA hosted artifacts.
- Record and verify the release title `go-ai vX.Y.Z`, annotated tag object, peeled commit, asset digests, SBOM root/version/revision, dependency graph, and preserved upstream alias before reporting completion.
- Process historical versions oldest to newest. Stop on any tag, release, CI, security, licence, checksum, provenance, or publisher conflict.

## Lifecycle maintenance

- Keep lockfiles/manifests consistent with `go.mod` and `go.sum`; dependency changes must run `go mod tidy`, tests, SBOM, vulnerability, and license checks.
- Review dependencies and security at least weekly using local checks or operator review, and immediately when urgent advisories are published or reported. Hosted validation runs only during explicit release preparation.
- Treat generated-data drift as a release blocker until explained by pinned upstream inputs and regeneration evidence.
- Review deprecations/removals for backward compatibility, migration notes, and tests before accepting upstream removals.
- Release/tag/changelog work must identify the accepted runtime SHA, final docs SHA if different, and rollback SHA.
- Preserve provenance/evidence pointers: upstream tag/artifact, npm SHA-256, local logs, CI run IDs, SBOM digest, scan dispositions, and fault-gate logs.
- After release, verify published artifacts/CI status and track any follow-up issues to closure.
- Lifecycle triggers include upstream release parity, dependency changes, release builds, scheduled weekly security scans, urgent security advisories, generated-data drift, and reviewer/auditor findings.

## Definition of Done

- Exact scope, changed-path matrix, and per-file test crosswalk are complete and current.
- Runtime/provider behavior has production-path evidence for every applicable delta.
- Text/image catalogs regenerate cleanly from pinned inputs and deliberate text + image fault gates fail as expected.
- Required Go gates pass with no hidden skips or weakened assertions.
- SBOM generation/check, vulnerability scan, and license review pass or have documented owner/rationale/mitigation/expiry.
- `RELEASE.md` records final release evidence, SBOM/security evidence, CI run, and rollback pointers.
- Exactly one final hosted CI run is green for the candidate, unless a docs-only `[skip ci]` evidence update is explicitly used.
- Git is clean and synced with `origin/main`; commits are Rui-authored and non-rebased.

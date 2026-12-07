# Broader native assertion register at pi v1.8.0

Pin: `867444aa64f64a5dd69efe74a620530fa5fd37ea`. This register consolidates the assertion-level evidence for the 329 pinned test files under the v1.8.0 pin. It extends (does not replace) the historical v1.7.0 ledger.

## Carry-forward of unchanged files

The v1.7.0 ledger (`docs/upstream-v1.7.0/assertions/`) records 8,556 assertion sites across 2,849 cases in 327 manifest files, with 4,352 mapped, 3,910 partial and 294 unmatched. Under the v1.8.0 pin, 270 of the 329 pinned test files are marked unchanged. **Every unchanged file is byte-identical between the two pins** (verified with `git cat-file` cmp over all 270 files; zero differences). Their assertion evidence therefore carries forward unchanged, with the same dispositions.

The v1.8.0 work adds the changed-path witnesses only. The 59 changed test paths were all dispositioned in the v1.8 packets; none of the 270 unchanged files changed.

## v1.8.0 changed-path witnesses

| Packet | Covers |
| --- | --- |
| [native-openrouter.md](native-openrouter.md) | mixed typed personalisation, raw listing parsing, image/classifier preservation, cache/legacy refresh compatibility |
| [native-durable-identities.md](native-durable-identities.md) | blank task kinds, keyless standalone document addresses, cursor scans across read-only reopen |
| [native-resource.md](native-resource.md) | bounded 12-MP Lanczos resize, atomic ownership-limit refusal |
| [native-schema.md](native-schema.md) | all eight Schema files byte-checked, 208 named native witnesses, 4,213 corpus vectors |
| [native-assertions.md](native-assertions.md) | per-path disposition of all 13 partial and two unmatched changed paths |
| [sqlite-v3.md](sqlite-v3.md), [session-identities.md](session-identities.md), [environment-flush.md](environment-flush.md), [task-graph-observer.md](task-graph-observer.md), [view-observer-lifetime.md](view-observer-lifetime.md) | Durable storage/identity/scheduler/observer specifics |

## Residual exclusions (unchanged from the historical ledger)

The 294 unmatched v1.7 sites are, as before, non-native contracts: JavaScript object/function identity, `WeakRef` collection, TypeScript-only static inference, Node worker/process lifecycle, `node:sqlite` prepare-counts, Chord/JSONL/Cloudflare adapters, and exact external codec bytes. None are v1.8 regressions and none become Native mappings by the v1.8 changes.

## Not inheritable

The v1.7 ledger's Go coverage counts are evidence of the v1.7 native behaviour only. They do not by themselves prove the same pass under v1.8 for the changed files; that is why each changed path has its own v1.8 witness above. For the unchanged files, byte-identity plus the recorded original runs are the basis.

## AI package completeness

The AI package has 202 pinned test files. All 202 are accounted for: 201 are carried forward from the v1.7 ledger (byte-identical at the v1.8 pin) and the one remaining file, `openrouter-chat-images.test.ts`, is a v1.8 addition mapped to `TestV180OpenRouterChatImages` in [openrouter-image-routes.md](openrouter-image-routes.md). No AI test file is unaccounted.

## Remaining open in this register

- The full credential-gated live provider matrix (OAuth, live reasoning events/characters, live listing retrieval, provider cache hits) has not run (no credentials configured).
- The Gortex independent graph gate still reports `BLOCK` from its own file-risk rules; see [native-gortex.md](native-gortex.md).
- The 20,000-deep one-commit ownership workload is refused atomically at the native write bound and is recorded as a non-verified workload.

# Codemode zero-crosswalk originals on pi v1.7.0

This receipt pins the two unchanged Codemode files that still had zero rows in the v1.7.0 assertion crosswalk. The lane starts at native main `07097a65a427a597577dc914624dc6818da8bbdb`; its sole runtime target is upstream `fb0fe823539f6d04850f6e34748c01f01f212e1f`.

## Byte-identical originals

| Original | Git blob | SHA-256 |
| --- | --- | --- |
| `packages/codemode/test/declarations.test.ts` | `df981337b7a150f4b9a393ac652e7e257ddd24ca` | `fa84187ee4b2a01a2055060ac3725f240c452f7ad0a0b0b38071c67b35498bb5` |
| `packages/codemode/test/sandbox.test.ts` | `d85c1e5d09c9ec89d54040eb39f21efe4ca6c512` | `a76f2e0f3688286fcb15de79a675cc05bae699117e5f740b12dd26dbb0090931` |

For each file, the checked-out bytes matched both the Git blob selected by `git hash-object` and the pinned source stream from the exact upstream commit. Both files remained unchanged in the detached source checkout.

## Original execution

Under the shared `/work/port-lanes/.v170-focused-verify.lock`, Vitest 4.1.12 on Node 26.13.0 ran both byte-identical files without copying or editing them, with `NODE_OPTIONS=--max-old-space-size=650`:

```text
Test Files  2 passed (2)
     Tests  175 passed (175)
  Duration  18.95s
```

The split was 19 declaration cases and 156 sandbox executions. The sandbox executions include 48 portable inline behaviors repeated across its worker, inline and remote adapters, one Node source-parse control, and 11 worker-host/process controls. The assertion ledgers distinguish exact mappings, explicit native adaptations and unmatched Node/Worker boundaries; repeated backend identities are not counted as additional source assertions.

No production change is justified by this original-only execution.

## Reconciled crosswalk and focused validation

`codemode-zero-crosswalk.jsonl` records every direct source assertion in both files. It contains 19 declaration cases and 54 sandbox source cases: 73 case records and 156 assertion sites overall. The mapped sites use named native Go test locators; the declaration budget calls and the two sandbox cases identified in `codemode-sandbox.md` are explicit `partial` adaptations. The Node `vm.Script`, worker-path, WASM, `--watch` and bridge-packet controls remain `unmatched` because they test nonportable host/Worker/process boundaries.

The current native locators passed twice under the project environment with `CGO_ENABLED=0`, Go 1.27.3, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOFLAGS=-p=1` and the shared focused-verification lock. `go vet` and Staticcheck v0.8.2 passed for `./internal/quickjs ./durable`. Assertion validation accepted 3,579 locators against both the Oracle checkout and pinned Git bytes, and the regenerated v1.7.0 crosswalk check passed with 42 mapped and 5 adapted declaration sites plus 99 mapped, 3 adapted and 7 unmatched sandbox sites.

# Accepted boundary packet 96d5fa49

Commit `96d5fa49825c5963144558eabd8c9b11e26f1de4` completed the five declaration-budget mappings. The tagged default, the explicit 20-character transition with tags removed, the 10-character `unknown` fallback, the 50-property 100-character fallback and the unbounded `field49` projection now have exact native assertions.

The packet does not relabel the large-image adaptation. The unchanged source is 1,048,671 bytes, exceeding the retained 1,048,576-byte setup-input boundary by 95 bytes. The native control instead generates and emits the same 1,048,588 base64 bytes, then verifies both image blocks' order, MIME, byte length and SHA-256. Preserving that source-size refusal avoids weakening an existing admission control.

The close-after-execute assertion remains shape-qualified: public Go `Start` followed by `Next` reports a terminal sandbox result containing `closed`, produces no guest output, and acquires/starts zero workers. Upstream instead rejects the JavaScript `execute` Promise.

The three selectors passed three shuffled repetitions in 2.499s under loopback-only `unshare -Urn`; `go vet ./durable` also passed. The receipt log is `/tmp/go-ai/codemode-schema-closure/codemode-boundary-packet-1.log`.

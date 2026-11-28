# pi v1.7.0 Durable lifecycle originals

This bounded lane owns the 16 exact pi v1.7.0 Durable originals below at `fb0fe823539f6d04850f6e34748c01f01f212e1f`. It starts from native `cf4520bda26f70ca68648a697ca5ee96fa5b4012` and does not claim files outside this list.

## Pinned originals

| File under `packages/durable/test/` | Git blob | SHA-256 | Passed |
| --- | --- | --- | ---: |
| `harness-hook-tasks.test.ts` | `cfa028b11ecb6d2542d7033af9c90446e29a6a2e` | `9df0a65276c2842d5a0b7954fad2b8bf953f6b6e3f363aab28b72446ab43439e` | 12 |
| `harness-host-inputs.test.ts` | `4922cd0d49e1955c8f60beb0484f3b1db4ff7c9` | `a1e299d1541f4e91654febfe9be2db03e839dc2c0e7c760030faa04d127b5748` | 4 |
| `harness-idle-scopes.test.ts` | `1f8b4be6f5a74df2c8266f6b1c7565791625c24c` | `452113d29266ef929d1821c61b29f0c2e3c2aa55ed07a6cfd9f029f8c320b30e` | 25 |
| `harness-inbox.test.ts` | `6a5bc0cf313bf22aec54632391571e9906685f2e` | `b1b0f6388d661abfd6556904f709a7e4dad1a4ee2d8b7d9f698d88f8559d6b03` | 37 |
| `harness-json.test.ts` | `96369977025d7d0b44a3389519e5662d8f6d2105` | `97b89beccdd40a0ce104031efaef9f83419fdc211e464b3b043acf491ed23b55` | 1 |
| `harness-live-deltas.test.ts` | `93ac8187c165777f3348f5c0d7260eed768901eb` | `a67f5358369eda4ed1fe888e07a37b7376db23bab4bb37f06bfb4bf72b73bd62` | 11 |
| `harness-observers.test.ts` | `0dc3b0af7d4c4cbaffd37eedcfd0cf1758183272` | `10da283d7ad1e19f2c904161bd4b4abee2ebbcd18f017c0d3a51388fda7ea899` | 15 |
| `harness-ownership.test.ts` | `d0251e24c96cd60c131f4ad75c23e0fa7182b6bb` | `87388689767d16e67003ff4ef04f34685e17f3b72559bb9ef71e36fd995041df` | 41 |
| `harness-partial-changes.test.ts` | `6a6411b01cd77ba089cc35c5aa4b8acb4c05848c` | `4f5cb1a0e08ffe0dcd677110be43044d7fcfd89455610adfea3d8bde22061648` | 7 |
| `harness-prompt.test.ts` | `39affbc58760481ae6be565ac88c7bcdc9ff5432` | `a504193a9194c59b1e13124d70aea11aed45ac48406991e023e77725d265b988` | 9 |
| `harness-read-only.test.ts` | `11a0cb38a3126557f71c8f71c172bd2a6ce70b2e` | `0bd9fb1ed6b56f2ccfb6158d158a0abd74d988adea103ddd045eadc7d2a1464d` | 5 |
| `harness-registry-reader.test.ts` | `54e0eb6e8de0012a1284d8beba04bad3c08244e6` | `64f6a318f5d6aee865438ef9fd595d7f65c5f81a29d0c5011b84d06d8fbf124f` | 3 |
| `harness-registry.test.ts` | `b51002576de8b7088616bfeea772dcd95342e33b` | `be2e2ec5b3bd216182bd0357bc000d25088360a570061271992a4659373c146f` | 10 |
| `harness-reports.test.ts` | `97a7acf51a8517cd4ad0a1458231a4140ecfafc8` | `f23056ef240df76fb954870a397975cd4ccd62fab343a90647c70b13617f2ccd` | 4 |
| `harness-restart-failure.test.ts` | `c8ece30c7f17ad40bda73c35180c905d872acf06` | `2f6731390f40740cadba373337fb5e01e89c34b9a4139bd6bb3a28f1a5711223` | 18 |
| `harness-run-failure.test.ts` | `638a4715b812e1fd9cb210e70bd6ecad9fa6ef5d` | `1338233d6d4e22748dd2bb4b36ad4c0aa9ae93edb63810353fc161a57bd3b632` | 5 |

The detached source checkout remained at the pin, and every file matched its Git object and SHA-256. Node 26.13.0 and Vitest 4.1.12 ran the unchanged files under one worker, a 650 MiB heap cap and the shared `/tmp/go-ai/v170-focused-verify.lock`: **207 passed, 0 failed, 0 skipped** across 48 reported suites in 31.1 seconds.

```sh
cd "$PI_MIRROR/packages/durable"
NODE_OPTIONS=--max-old-space-size=650 flock /tmp/go-ai/v170-focused-verify.lock \
  node --conditions=source ../../node_modules/vitest/vitest.mjs run --maxWorkers=1 \
  test/harness-hook-tasks.test.ts test/harness-host-inputs.test.ts \
  test/harness-idle-scopes.test.ts test/harness-inbox.test.ts \
  test/harness-json.test.ts test/harness-live-deltas.test.ts \
  test/harness-observers.test.ts test/harness-ownership.test.ts \
  test/harness-partial-changes.test.ts test/harness-prompt.test.ts \
  test/harness-read-only.test.ts test/harness-registry-reader.test.ts \
  test/harness-registry.test.ts test/harness-reports.test.ts \
  test/harness-restart-failure.test.ts test/harness-run-failure.test.ts
```

## Native public SQLite comparison

The unchanged native implementation was compared first. The broad package run reached unrelated pre-existing failures before the focused gate, so it is not presented as a lane pass. The scoped selector uses public `Harness`, conversation, task, registry, report and observer paths over SQLite. Pure JSON controls exercise bounded public value handling without substituting another storage backend.

The final selector contains 38 top-level controls and passed twice at shuffle seed 42: **76 successful runs, 0 failed, 0 skipped**. It covers hook and yield settlement, host model/settings access, idle ownership chains, inbox ordering, JSON detachment, partial/live publication, document observers, ownership cancellation, prompt/loadout persistence, read-only SQLite sharing, registry wakeup/replacement, attributed reports, restart limits and failed-run policy. No production mismatch was demonstrated in this scoped baseline, so no production or existing-test change was required.

```sh
source scripts/project-env.sh
export CGO_ENABLED=0 GOFLAGS=-p=1 GOMAXPROCS=2 GOGC=60 GOMEMLIMIT=650MiB
export GOTOOLCHAIN=go1.27.3
flock /tmp/go-ai/v170-focused-verify.lock \
  go test ./durable -run 'SELECTOR' -count=2 -shuffle=42 -timeout=8m
go vet ./durable
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./durable
git diff --check
```

`SELECTOR` is the 38-test exact locator set recorded in the lane command receipt. Vet and Staticcheck v0.8.2 both passed. Ownership, cancellation, report redaction, bounded JSON and SQLite storage assertions remain enabled; no skip or alternate backend was added.

## Crosswalk scope

The assertion ledger records 195 source case declarations and 619 direct `expect` locators. The 207 original tests include 12 parameter-expanded cases. Four direct expectations in shared helper bodies are exercised by their enclosing cases rather than duplicated as source declarations. Every scoped site is recorded as `partial`: the native controls assert observable public SQLite records, settlement, ownership and cancellation outcomes rather than JavaScript private helper identities, TypeScript object references, Chord/MemoryStorage tables or exact wall-clock scheduling.

This is a bounded unchanged-source comparison. It does not claim a full package pass, full acceptance, live replay, acceptance profiling, release publication or byte parity for JavaScript-only implementation details.

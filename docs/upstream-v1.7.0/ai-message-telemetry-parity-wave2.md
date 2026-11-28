# pi v1.7 AI message and telemetry parity wave 2

The bounded packet owns only the 14 pinned `packages/ai/test/` originals listed below at upstream `fb0fe823539f6d04850f6e34748c01f01f212e1f`. Native work starts at exactly `95aade7f165b40dd1830c2bdc4515fc5138bcfe4` on `port/parity-wave2-ai-message-telemetry`. This is not a full v1.7 acceptance claim and it does not acquire live-provider credentials.

## Original baseline and byte identity

The detached source checkout at `/work/port-lanes/.schema-equal-v170-source` was clean at `fb0fe823539f6d04850f6e34748c01f01f212e1f` before and after the run. The table records the pinned Git blob and the SHA-256 of the unchanged working-tree bytes. The checkout remained clean after Vitest.

| Original | Git blob | SHA-256 |
| --- | --- | --- |
| `supports-xhigh.test.ts` | `e6bbb4bfd7ed8701bb13bb0c4f90d04a95201324` | `860e331cccf16789c4bde6822556a35a27ed0f3c5dd2f4ac9403ce01fb328429` |
| `system-message-replay.test.ts` | `118af908455307591dd9ecdf2b02cd18ff7113c1` | `2c608b26f7608ba608c652ea8f6daee8916a4562b971a30972b556906480544a` |
| `telemetry-options.test.ts` | `8d0be3a3c1d881a39b6c4ab6de54cf80d8d615f6` | `4dda5ab2f96378f9574257802e1198fd54f4b8ada9ed5a899dc41d829d519de9` |
| `telemetry.test.ts` | `6412ffe22c2369e577fac54e0977b169613862ce` | `6631a2c246e40e0599ad6d79f8fd38635f6fbc53edcdcc021b0162b4b7e23238` |
| `text.test.ts` | `43dc21c84636c5362990684c643d48823236595b` | `e731172d854c7d603705fb43be143c98dfb4a722f7b4e98a8866d92e85d54a67` |
| `tokens.test.ts` | `ff78ea4d125d2af1e32eedbb1767d5d563c1c874` | `3f493a40d9a5e6f031d7ec9d183470f24e10537eb4a01fea4ef461839b1` |
| `tool-call-id-normalization.test.ts` | `bf9d21c64092a7d9f9e79637b77fdd736fc0e845` | `f6a4d974be95272352034091337206dd56502c3b8589afea71b67337421eb2b3` |
| `tool-call-without-result.test.ts` | `2ef9b6a0179c4b5fe34f1a2717be07b00a20c21e` | `f531e126ba16db2c748eb463f06cb7b8b5f49ab79600453c356424d1d8c6bdd5` |
| `total-tokens.test.ts` | `4f0a5c42c5b2162e46a3c1d849be10709cbde612` | `aba56689255451d9f299a1c22946636141b4441ddf6f8b859cec07ff8cce2ac0` |
| `transcript-tool-changes.test.ts` | `caaa7fe1265a692854baa35706a6dc82af531085` | `95e287e77f81bcbd4fb48cc9d18fc7ff48769221d0e40589a994a97cdd84a24c` |
| `transform-messages-copilot-openai-to-anthropic.test.ts` | `e4f6cae3ed532e509ed48985e773d61ad7a3febc` | `24ff52d8302f8f55d8517423c745040ee5db78d74e4a0c3238072228992de2f7` |
| `transform-messages-cross-model-thinking.test.ts` | `950f1fdc9189a5b223c688c5c2d59609e844678a` | `cb0b00f0d3c4d8aafc7664b40aae172e3ddc80d8bb3a6b8651acbd50996441b0` |
| `typesafe-system-one.test.ts` | `269af31854cc291f8ba0b5500363825ab747c8b3` | `186a57ad8181fd8c6ed564ffb5a7bbb7283146b36397640298d3685defa4ab38` |
| `unicode-surrogate.test.ts` | `3664f06ceaa366ef9774e8eab5b2a240a44495e2` | `c6e48008aa73f717a7805fc9efec5d81b3d603e1c591459a6463b8c6602213b8` |

Vitest 4.1.12 on Node 26.13.0 ran all 14 unchanged files once under `/work/port-lanes/.v170-focused-verify.lock`, with one worker and `NODE_OPTIONS=--max-old-space-size=650`. The run used an empty isolated `HOME` and provider credentials inherited by neither environment nor OAuth files. Result: **143 passed, 196 skipped, 0 failed** across **9 passed and 5 skipped files**. The skipped tests are the explicit live-provider matrix in `tokens`, `tool-call-id-normalization`, `tool-call-without-result`, `total-tokens`, and `unicode-surrogate`.

## Public native baseline and test-first result

Before adding packet tests or changing production, the existing public native catalog, transcript, telemetry and classifier selectors passed in the root and `./tests` packages. The new source-derived public test then reproduced one implementation failure: a terminal setup/dispatch `ErrorEvent` with `Err` but no provider `Message` ended its telemetry span without status or bounded error text. The source expected setup failures to be observed as request errors. `modelRequestObserver.onEvent` now synthesizes only a bounded telemetry message for that missing-provider shape; it does not replace the Go event or the public completion error.

The unchanged implementation and existing provider fixtures already satisfied the other deterministic paths translated here: generated thinking-level/model metadata, system replay, content text, transcript tool boundaries, cross-model thinking removal, synthetic tool results, TypeSafe System One request/answer/cost projection, Anthropic/OpenAI transcript tool changes, telemetry options, privacy, bounded poll errors and deferred usage accounting.

The only new production change is the demonstrated setup-error observation above. Live-provider behavior was not simulated into a passing result, and no JavaScript-only type contract was translated as a Go runtime assertion.

## Gaps and limits

- `telemetry-options.test.ts` contains a TypeScript `@ts-expect-error` check for the removed `telemetryContext` alias and `satisfies`-based dispatch typing. The native packet checks the equivalent process-local `StreamOptions.Telemetry` forwarding, but the negative compile-time contract is explicitly **TypeScript-only**.
- The 196 skipped source cases are **live-provider gaps**. No API key, OAuth credential, Amazon Bedrock credential or local model was used. Their helper assertions and credential gates are not counted as native passed behavior.
- Tool-call ID and Unicode live handoffs retain deterministic native transform/serializer controls in existing provider tests. This packet does not claim that a live remote provider accepted the request.
- The packet ports public observable behavior, not JavaScript internals. In-memory JS span lifetime/heap sampling, Vitest mocking, JavaScript `WeakRef`-style ownership and `it.each` type-system details remain representation boundaries where the Go API has no equivalent.

## Focused verification

All Go commands used `CGO_ENABLED=0`, `GOTOOLCHAIN=go1.27.3`, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOFLAGS=-p=1`, and `/work/port-lanes/.v170-focused-verify.lock`.

The focused selector covered the new public source packet plus root telemetry/transcript/System One controls and the existing Anthropic, Responses and Codex transcript fixtures. It completed twice with zero failures:

- run 1: **5 packages passed, 0 skipped, 0 failed**;
- run 2: **5 packages passed, 0 skipped, 0 failed**.

The final assertion validator accepted **110 case records / 336 source assertion locators: 220 mapped, 98 partial and 18 unmatched**. The regenerated global crosswalk reports **7,537 scoped sites across 253 of 324 inventoried files**. `make vet` and `make staticcheck` (Staticcheck v0.8.2) passed; `git diff --check` passed. No full acceptance, profiling, hosted CI, push or release operation was performed.

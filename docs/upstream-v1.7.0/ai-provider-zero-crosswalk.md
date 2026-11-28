# AI provider zero-crosswalk originals on pi v1.7.0

This bounded lane starts at native `cf4520bda26f70ca68648a697ca5ee96fa5b4012` on `port/parity-wave1-ai-provider`. Its sole upstream target is official pi `fb0fe823539f6d04850f6e34748c01f01f212e1f`. It owns only the twelve unchanged `packages/ai/test/` files below; neighboring lanes retain ownership of all other zero-crosswalk paths.

## Exact upstream bytes

The detached source checkout was clean at the upstream commit. Every file matched `git show`/the pinned Git blob and these SHA-256 values byte for byte:

| Original | Git blob | SHA-256 |
| --- | --- | --- |
| `abort.test.ts` | `3725bf03b69c0916fa4c0f0b3517742eee0e8af6` | `e61a0c28b3755d1b892780a4070959f8406a1d1ebc3c3c5f29f85febd34176b0` |
| `anthropic-strict-tool-fallback.test.ts` | `6c41999fc6c50ebd2e42fb98516c70d946b04849` | `218e9c5fc8a5c98b0d3d2eb1ff0efd0aa9c142392863d9afe039d60790cd0015` |
| `anthropic-temperature-compat.test.ts` | `498b7f5736f0f3e0244594e7628b6441b6fcce22` | `304e85db98b340ebe6fd592acaf00b7fed6aef10b8c8dce4b236df4bf3334371` |
| `anthropic-thinking-binding-e2e.test.ts` | `c51964a51252e79ad7517444ef97ebbfb80be463` | `8e585d8584c552f731d255b4644f790e6530d8bf537dcfd7ceb5ed0f3929257f` |
| `anthropic-thinking-disable.test.ts` | `3f55107c862897f712ac720c479b271690e801c2` | `dc9f94f9df2b2f57aabb47b33dbd94de7c6da776719ada066606a232ae6eabc8` |
| `anthropic-tool-name-normalization.test.ts` | `b8c45049b9bc82ef0252f16a168045f3e344e5eb` | `f603925db12079ff9849317214de2d51ec947df9de54e504ab910f8ac209b7df` |
| `bedrock-cache-write-1h-cost.test.ts` | `fecc1a63206a9359224d8a758c3ab126eb8ce6b3` | `7d74179a7b6df7649d991883571f678b0466565158f9559555f4207768f573d8` |
| `bedrock-credentials.test.ts` | `c57f57822ab9d28ee4188c4d0cf3aaafe6746ce3` | `c904815434927379161c2647afb8116e264f107d8396c3efd837de34dcb8d902` |
| `bedrock-custom-headers.test.ts` | `868180e4f0adb2dbfb5adb4817e93c1b20b54264` | `9ced72235859b78206d40a918223fb40f0d999241bc03ed4480a6c6cd3dad388` |
| `bedrock-endpoint-resolution.test.ts` | `62797d15f953b8d4d2ab6e470d6ec299615b7753` | `256644a52f42da4000520be9bb97f72bb996c2805650118e020d2d065d9c99aa` |
| `bedrock-stream-state.test.ts` | `190a8389b5a930f7f07626304f0968c4b050f113` | `4e3fa06dbece89937474cb249099b7c91f0465408a90f4ad68596b84d21dc173` |
| `bedrock-strict-tool-fallback.test.ts` | `1c24c559686792aa1cd68cc886d1f78d426cf8e0` | `2249801016bfca91462b543101ee203e86cc46109d7c293394b79fe160230e66` |

## Unchanged original execution

Vitest 4.1.12 and Node 26.13.0 ran the twelve unchanged files with one worker, `NODE_OPTIONS=--max-old-space-size=650`, an empty isolated home, and all provider credential variables removed. The run used the shared `/tmp/go-ai/v170-focused-verify.lock` and reported **9 passed files, 3 skipped files, 62 passed tests, and 49 credential-gated skips**. No credentials or live provider requests were used.

The three skipped files are explicit live-only remainders: all 43 abort matrix cases, four OAuth tool-name cases, and the signed-thinking binding case. The thinking-disable file's E2E case is also live-only; its seven payload cases ran. Deterministic local equivalents cover OAuth name round-tripping and every payload shape without claiming a live provider call.

## Native port

Before editing, the unchanged Anthropic and Bedrock packages passed with the required pure-Go project environment. New controls then used `goai.Stream`, `goai.Complete`, the registered model catalog and production HTTP/AWS transports. They add the missing Sonnet 5 temperature/thinking combinations, OAuth tool-name round trips, one-hour Bedrock cache pricing, monotonic argument previews, final argument equality, redaction finalisation, and absence of streaming-only fields on public blocks.

Existing production-path tests cover Anthropic strict fallback, credential signing precedence, proxy preservation, custom-header reservation, endpoint selection and the Bedrock retry boundary. The newly translated Bedrock session control first failed because a later request re-enabled preferred strict tools and emitted another fallback diagnostic. That demonstrated a native difference. The smallest runtime fix remembers only rejected session IDs behind the public session cleanup registry, disables preferred strict tools on later requests for that session, and leaves sessionless, different-session and required-tool behavior unchanged. Cleanup restores the next request to strict mode; the public control now passes.

The detailed JSONL ledger records source assertion locators, native anchors, JavaScript-only middleware/identity limits, and each credential-gated/live-only skip. This is a bounded parity packet, not full release acceptance.

## Focused verification

The tested runtime commit is `df01143b23a225e449d7f2fd8e30b29b8bb8a4f6`; the remaining crosswalk/receipt edits are non-runtime. Under the shared `/tmp/go-ai/v170-focused-verify.lock` with `CGO_ENABLED=0`, Go 1.27.3, `GOMEMLIMIT=650MiB`, `GOMAXPROCS=2` and `GOFLAGS=-p=1`:

- `go test ./inference/provider/anthropic ./inference/provider/bedrock -count=2`: pass (`1.111s`, `8.111s`);
- `go vet ./inference/provider/anthropic ./inference/provider/bedrock`: pass;
- Staticcheck v0.8.2 for the two provider packages: pass;
- the assertion validator accepted 4,300 pinned locators against both Oracle bytes and Git bytes, including this lane's 62 cases and 182 sites (130 mapped, 42 partial, 10 unmatched);
- `test-crosswalk.ts --check`: pass, with 4,300 sites across 168 of 324 paths;
- `git diff --check`: pass.

The ten unmatched direct locators are the signed Fable live-binding case (six) and the thinking-disable live E2E case (four). The abort matrix has no direct `expect()` locator inside its 43 live cases because assertions live in shared helpers, so it is an explicit live-only gap rather than a weakened source case. No hidden skip, live request or acceptance claim is made.

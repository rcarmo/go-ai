# pi v1.7 AI generic parity wave 1

The bounded packet owns only the 12 pinned `packages/ai/test/` originals named below at upstream `fb0fe823539f6d04850f6e34748c01f01f212e1f`. Native work starts from `cf4520bda26f70ca68648a697ca5ee96fa5b4012` on `port/parity-wave1-ai-generic`; it does not claim full v1.7.0 acceptance.

## Original baseline and byte identity

The detached source checkout at `/work/port-lanes/.schema-equal-v170-source` was clean at `fb0fe823539f6d04850f6e34748c01f01f212e1f`. Every file below matched its pinned Git object (`git hash-object HEAD:<path>`) before the run; the checkout remained clean after the run.

| Original | Git blob | SHA-256 |
| --- | --- | --- |
| `cache-retention.test.ts` | `3771a64d9f883cd4541066bbcf8b184100284e3b` | `08a7eac8d8a8fdf3a4f68603e63377ca8447fb8f1bfa66bc16a5d2e715bcd255` |
| `clamp-max-tokens.test.ts` | `ada7a22a4a4b9f3f260514289d2219a0f475e851` | `df80896bb514f1dfc0f4b4f3bb16027dc1b746741345597e666b09239f93691e` |
| `classifier-images-live.test.ts` | `b806e9fa4a8f057148e557ab774930ae54044824` | `90aa9ce656d02fb924d429249f57f643c21adb956bdc3ef6e420b21a80fe3b97` |
| `compat-env.test.ts` | `5992821180a79670fe1995e605624409164c9d27` | `d21e59ead5d900fabab11e8625633e7f827df6be7ef5f3ef6d720cb4af5ab1bf` |
| `compat-schema.test.ts` | `d1a6d66ca39cce988e182bf4552b645fb506296a` | `ba2d5e9d5a4555d29b518cc8cbd3a5a9ce126ce7341a90eb17f945ca283cc615` |
| `constrained-sampling.test.ts` | `9be8c2b03fadc8fac0570ee64b9e7113388aee6e` | `3e97196b5d54dcb970ce2367dfc522cbac1467aa3875918ddf184c9c059c26eb` |
| `context-overflow.test.ts` | `9093fadbb3e412b8ff27260e3413f5732e7a9cf6` | `d4234a8902b1db99a141c1cc756eb62ceacc6cf4e85ec33ba2b5950aab2d8efd` |
| `cross-provider-handoff.test.ts` | `d9721ba802a2164be9f9913852abbf9573cdef31` | `570fc7da4982321a07461f4ca71a7f2a81792345f060d4827e29cf153ac9ec57` |
| `empty.test.ts` | `4a40f8009c7d26d6c5f918403f3f91a89a6873eb` | `6e5e297fee16a627a3ea5beffbab5dc67f0bc45db6e7236d4400089e3d6514e0` |
| `env-api-keys.test.ts` | `76b1f69c93e79668348cadfb93237b23de729942` | `2c45db2fa2cc09996f22ae8d0e576d04f4b542ce353f87bb9b29f73238e3ff44` |
| `image-tool-result.test.ts` | `e8c42ad234b7c34e559a096af9dd0fa7c386efd9` | `3aad54caa277960bd8c23cefb1d728dad37af47f590b49185a8bf51d919a473c` |
| `images.test.ts` | `8f4a2acae223247f90622e4a5c6cd91712e65f0c` | `fba99a5b5e039f15e47e478243876cfecb28cc2fca6dc045f3157d15e8aa0d45` |

Vitest 4.1.12 on Node 26.13.0 ran those unchanged files once through `/work/port-lanes/.v170-focused-verify.lock`, with one worker and `NODE_OPTIONS=--max-old-space-size=650`. Every provider-key variable referenced by the packet, `PI_CACHE_RETENTION` and `PI_NO_LOCAL_LLM` were explicitly absent. No live provider, OAuth credential or local model was available. Result: **57 passed, 222 skipped, 0 failed** across **6 passed and 6 skipped files**. The skipped cases are the explicit live credential/local-service boundaries, not hidden native skips.

## Native translation and reproduced failures

`TestSourceV170AIGeneric*` translates the portable assertions through exported registry, completion, stream-hook, request-wire, schema, environment, clamp and overflow paths. Existing pinned provider fixtures supply constrained-sampling grammar/strict paths and deterministic classifier, image-generation and image-tool-result transports. Cross-provider handoff and semantic image/color answers remain explicitly live boundaries in the assertion ledger.

The first native test run on the unchanged implementation passed cache retention, clamp, registry, schema, environment and existing grammar/image controls. The new synthetic source-shape overflow table reproduced seven failures for `input is too long`, provider context-length wording and `input length ... limit` forms. `IsContextOverflow` then gained only the corresponding narrow patterns; non-overflow/rate-limit guards remain in force. One compatibility-schema check needed a Go JSON-Schema adaptation (`const` branches inside `anyOf`) and was corrected in the test; no production schema change was required.

The focused rerun completed twice under the shared lock with `CGO_ENABLED=0`, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOFLAGS=-p=1` and `GOTOOLCHAIN=go1.27.3`:

- run 1: **6 packages passed, 90 top-level tests passed, 133 subtests passed, 0 skipped, 0 failed**;
- run 2: **6 packages passed, 90 top-level tests passed, 133 subtests passed, 0 skipped, 0 failed**.

A broad preliminary selector also encountered two stale v1.6.0 OpenCode Kimi model subcases in an older historical test. They are not among the three OpenCode models in this pinned original, so that diagnostic did not drive a production change and the v1.7 selector uses the exact current IDs.

The raw originals contain 255 directly written `expect` sites. The standard validator scopes 212 sites inside 85 test cases; the remaining 43 assertions are helper-body checks invoked by live `empty`, `image-tool-result` and `images` cases and are disclosed as credential-bound helper gaps rather than incorrectly attributed to individual case bodies.

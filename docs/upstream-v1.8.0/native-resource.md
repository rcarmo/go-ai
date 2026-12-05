# Native ownership and image resource boundaries

## Ownership: atomic refusal at the native write limit

`harness-ownership.test.ts:315–336` creates a top task, 20,000 links and a live leaf in one commit, then checks that the top waits for the leaf. The archived pinned `harness-ownership.test.ts` run passed all 41 cases. The new Go witness, `TestV180NativeOwnershipBatchRefusalIsAtomic`, uses the same creation shape against a real Linux SQLite session. On unchanged `2f52ad90`, it staged 256 of 20,002 task writes and refused the next with `invalid write count`. The session sequence did not advance and SQLite contained no task rows.

This confirms the existing write bound and atomic refusal; it does not demonstrate settlement at 20,000-deep scale. Smaller admitted transactions have separate ownership and ended-bridge tests. No transaction, frame or retained-state limit was raised, and the fixture was not split across commits and counted as equivalent.

## Images: 12-megapixel JPEG now fits within the existing cap

`test-workers/images.test.ts:53–80` checks a 4000×3000 JPEG fits to 2000×1500 and then checks WASM-instance expiry. The instance check remains excluded. The image bytes were regenerated from the pinned fixture recipe and match SHA-256 `35399c0c7153e9f3bab97fb297ca107512c516029b74c528a0af072e44005af6`. The [earlier receipt](image-lifetime.md) records the successful unchanged upstream run.

On unchanged `2f52ad90`, the strict Go entry point refused those bytes with `image resize exceeds scratch budget`. The new native-only witness `TestV180NativeImageFitsTwelveMegapixels` generated the same raster with Go's JPEG encoder and independently failed because `NativeImageProcessor` returned no image. It uses no external fixtures or alternate engines in the Go gate.

`5df44cef` reuses horizontal Lanczos rows until the vertical kernel no longer needs them. For the 2:1 resize, the row reserve is 13 rows (416,000 bytes rather than 96,000,000 bytes), plus row tags and the existing coefficient reserve. The 64 MiB scratch cap and pixel and base64 limits are unchanged. Exact pinned input now produces a 2000×1500 JPEG of 818,980 bytes (1,091,976 base64 characters) and reports the original size. The native witness also checks encoded dimensions and that mutating the output does not change the input.

The five focused rounds checked the large resize, in-flight cancellation, malformed-input burst isolation, ownership and the existing Lanczos distribution and alpha assertions. The scratch guard also refuses a 1×400,000 source whose coefficient reserve would exceed the cap. A byte-digest comparison against the old resampler matched all 40 small-raster cases, including alpha, non-zero origin, upscale and extreme aspect ratios. No upstream codec byte equality or standard-library codec preemption is claimed.

The full shuffled offline Go suite (seed 42, Durable 503.629s), vet and Staticcheck passed on `5df44cef`. A clean clone at that commit passed 29 focused tests, the exact JPEG probe, pinned inventory checks and deterministic regeneration of all 1,845 public catalog records, including the negative controls.

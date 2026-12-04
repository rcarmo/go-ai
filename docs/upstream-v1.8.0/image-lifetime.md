# Durable image processor lifetime and backend scope

The Go image processor keeps no worker, pending request, WASM instance or idle clock. `NativeImageProcessor` runs the decoder, resampler and encoder in the caller's goroutine; its raster state and scratch belong to one call. This packet adds native regression tests at `5ea80daf34405525bdfa3cf1ad5c549217769e65`. Production code is unchanged from `1a5e87fb`.

## Pinned originals

The changed upstream image sources, worker fixtures and test files matched pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`. On Node 22.23.5 and Vitest 4.1.12 with loopback only, `images-pi-images.test.ts` passed 26 tests and `images-thread.test.ts` passed four. `test-workers/images.test.ts` passed five unchanged tests in local Workerd, including the real Durable Object harness. No hosted Cloudflare checks ran. The earlier packet ran all 58 `tools-images.test.ts` cases at the same pin, including both Node processor entries.

| Pinned case | Go counterpart or boundary |
| --- | --- |
| `images-pi-images.test.ts:60–146,213–327,329–354`: start/reuse one instance, re-arm idle clock, unref and collect, call `onDropped`, keep it for the worker lifetime | Node/WASM-specific. Go has no instance, expiry timer or drop callback. `TestV180NativeImageReleasesInputAndContext` checks the native ownership invariant instead: retaining the returned payload does not keep its input or call context reachable. It does not measure RSS or the time at which Go returns memory to the OS. |
| `images-pi-images.test.ts:148–211`: trap loses one burst instance, waiting caller gets another, bugs and failed opens reject | The Go decoder rejects the same 1×1 GIF positioned in a 16000×16000 canvas at its header pixel guard. `TestV180NativeImageBurstIsolation` verifies nil result for it and malformed input while unrelated requests succeed, then verifies a new call. WASM trap disposal, queued-instance replacement and module-open exceptions remain specific to upstream. |
| `images-thread.test.ts:21–99`: single fallback processor, failed posts leave no pending request, stale worker termination does not close its replacement | Node `worker_threads` and transfer-specific. The native processor has no post or fallback queue. Concurrent callers and result ownership are tested directly, not mapped to thread start or exit. |
| `images-pi-images.test.ts:356–373`: compiled module/promise and sniffed bytes | Module loading is backend-specific. Wrong declared MIME during native processing is covered separately in [Image preparation](image-preparation.md). |
| `images-pi-images.test.ts:375–403`: exact fixture size and format across both processors | An offline probe fed the same eight source PNG/JPEG files to Photon, pi-images and Go. Go matched output MIME and dimensions, including the upright dimensions for EXIF 6 and 8. This does not claim matching loss or encoded byte sequences across codecs. |
| `tools-images.test.ts:436–501`: event loop, Buffer and pooled ownership, caller/worker equality, concurrent burst and idle exit | Event-loop scheduling, transfer and idle exit are Node-specific. `TestV180NativeImageBurstIsolation` checks borrowed slices sharing a backing allocation, concurrent fits, failure isolation and returned-byte ownership. The exact v1.8 `noisyPng(1100,1100)` also produced equal serial/concurrent Go results with no caller/peer mutation. It is not the historical v1.6 ownership fixture, which still skips unless its exact bytes are supplied. |
| `test-workers/images.test.ts:32–80`: inline output, fit/refuse, 12-megapixel resize and instance expiry | Go checks output and refusal independently of Cloudflare. The exact 4000×3000 Workerd JPEG fit to 2000×1500 under pi-images; Go refused it at the existing 64 MiB resample scratch limit. The current native intermediate alone would require 96,000,000 bytes. This case is not mapped as a successful Go resize, and the limit was not raised. |

## Native cancellation and verification

`TestV180NativeImageCancelsDuringResample` cancels on the first source pixel of a real Lanczos pass. It checks that no partial raster is installed and that a fresh call can still use the raster. The burst test checks pre-cancelled submission separately. Neither asserts that the standard-library codec can be interrupted mid-call.

All three witnesses passed five times with unchanged Go runtime code. The broader seed-42 run passed 121 top-level Go tools tests; the existing opt-in historical Photon-input subtest was skipped. No test deadline changed.

The full offline `make test TEST_FLAGS='-count=1 -shuffle=42 -timeout=90m'` passed on `5ea80daf` with Go 1.27.3 (Durable: 840.131 s). `make vet` and `make staticcheck` passed in loopback isolation. A fresh clone reproduced the pinned path and test inventories and complete npm catalog differences. No live or release checks ran.

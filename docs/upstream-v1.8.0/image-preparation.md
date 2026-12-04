# Durable image preparation and model projection

Go `d3356bb359bb66cfd13eb5b59e6abaadac5644fb` aligns `NativeImageProcessor` with pi's image encoding policy. A direct processor call re-encodes bytes that contradict the declared MIME type; it never passes them through under the wrong type. `FitImages` still sniffs first, so an otherwise eligible JPEG declared PNG keeps its exact bytes with the correct MIME and no note. The older `PrepareImage` file API still rejects MIME mismatches.

The default encoder tries PNG then JPEG at 80, 70, 55 and 40, or JPEG first for a JPEG declaration. Each candidate is checked against the base64 limit. Retries take three quarters of each dimension, down to 1×1, and resample from the upright original. Fitting rounds half up and does not enlarge the image. Explicit Go JPEG-quality overrides keep their former fallback sequence. The Go codec's output bytes need not equal Photon or pi-images encodings.

The model projection hook did not change. The existing SQLite control confirms that top-level images fit the conversation model before the result is committed, with original diagnostics followed by resize notes. Nested tool results pass through to the caller unchanged.

## Source crosswalk

The three unchanged test files, fixtures and relevant processor sources were byte-checked against pi `867444aa64f64a5dd69efe74a620530fa5fd37ea`. The files passed all 92 tests under Node 22.23.5 and Vitest 4.1.12 with loopback only.

| Pinned test | Go witness or boundary |
| --- | --- |
| `images-encode.test.ts:27–47` | `TestV180ImagePassthroughPolicy`: permits PNG, JPEG, GIF and WebP under matching upright and base64 limits, refuses a BMP, wrong MIME, EXIF rotation and oversized data, and checks both dimension bounds. Uses native fixtures; the WebP uses its own exact encoded byte cap. |
| `images-encode.test.ts:51–68` | `TestV180ImageFittedSize`: both 0.5 ties, dimension-limited cases, no upscaling and at least one pixel per side. |
| `images-encode.test.ts:105–179` | `TestV180ImageEncodePolicy` drives the production encode loop with deterministic candidate lengths. Checks attempt order and first successful candidate, skipped encodings, metadata absence, exact shrinking rounds and refusal after 1×1. |
| `images-fit.test.ts:71–103` | `TestSourceV160FitPassthrough` reran with the pinned PNG bytes, forwarding and unchanged content; `TestSourceV160FitImages` also checks the explicit processor error. |
| `images-fit.test.ts:105–158` | Existing pinned Go witnesses reran: `TestSourceV160FitResizeOrderAndNote`, `TestSourceV160FitEncodedByteCap`, `TestSourceV160FitEXIFOrientation`, `TestSourceV160FitBMPConversion`, `TestSourceV160FitDeclaredImageType`, and `TestSourceV160FitImageOmissions`. They separate resize, conversion, MIME correction and the three omission paths. |
| `images-fit.test.ts:162–263` | `TestSourceV160FitImagesExtension` reran on SQLite. Checks 400×100 → 100×25 in stored output, text and exact diagnostic ordering, unchanged small result, and a real nested call that gets the original bytes with no additional processor call. |
| `tools-images.test.ts:112–271,311–341`: read/preparation cases | `TestV180ImageProcessorReencodesMismatchedDeclaration` uses the pinned BMP and JPEG bytes for the two v1.8 mismatch cases. Existing `TestSourceV160ImagePreparation`, `TestSourceV160PreparedImageReadDiagnostics`, `TestSourceV160ReadImageByContent`, `TestSourceV160InlineReadImageSafety`, `TestSourceV160ChangingImageRead`, and `TestImage120OrientationsPixelMappingAndMalformedEXIF` reran as complementary native controls. They do not measure Photon or pi-images worker behavior. |

Worker lifetime, transfer semantics and the Node heap benchmark remain separate. The focused Go suites skipped one historical exact Photon ownership fixture and four historical published-Codemode image fixture arms; the passing native controls do not substitute for those skips.

## Verification

On unchanged `9fddf883`, the two direct processor calls refused the inputs while both MIME sniffing through `FitImages` and the model projection control passed. The encode-policy probes initially lacked a shared policy seam; they now drive the same loop as the Go codec. Five targeted seed-42 rounds passed. The broader runs passed 118 tool tests and 44 Durable tests, excluding the existing opt-in skips noted above. No test deadline changed.

The full offline `make test TEST_FLAGS='-count=1 -shuffle=42 -timeout=90m'` passed on `d3356bb3` with Go 1.27.3 (Durable: 835.428 s). `make vet` and `make staticcheck` passed in loopback isolation. Staticcheck resolved modules from the local cache. A fresh clone reproduced the pinned path and test inventories and complete npm catalog differences. No live or release checks ran.

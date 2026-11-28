# AI edge models parity, wave 2

## Pinned originals and original execution

The comparison used the official pi v1.7.0 checkout `fb0fe823539f6d04850f6e34748c01f01f212e1f`. The owned files below matched the pinned Git blob and SHA-256 before execution. The isolated native lane began at exact base `95aade7f165b40dd1830c2bdc4515fc5138bcfe4` on `port/parity-wave2-ai-edge-models`.

| Original | Git blob | SHA-256 |
| --- | --- | --- |
| `abort.test.ts` | `3725bf03b69c0916fa4c0f0b3517742eee0e8af6` | `e61a0c28b3755d1b892780a4070959f8406a1d1ebc3c3c5f29f85febd34176b0` |
| `classifier-images-live.test.ts` | `b806e9fa4a8f057148e557ab774930ae54044824` | `90aa9ce656d02fb924d429249f57f643c21adb956bdc3ef6e420b21a80fe3b97` |
| `claude-model-generation.test.ts` | `b2e56ce0c4880c8166a9f73737e3481d2f3253f9` | `e63bdc453ce2cc2ba4ae07c8dd673a3feb412673ef05d01c20175a193538df67` |
| `cloudflare-ai-binding.test.ts` | `abbb8b91e80ce86f5fc36eba65bfeb1ce61116ec` | `292fc7320f1867259abaaf39f1b2d48208dffb8ce5299b02a9abbfddc083c9d8` |
| `cloudflare-stream.test.ts` | `47efcf53b0cba745386482f947c04206701ead83` | `a4fa89e5925737c7c1a00b06f6050b3f146955ffdd6f4092ad5fe6932c3157e0` |
| `cloudflare-workers-ai-system-one.test.ts` | `eb338c08319a600070a4baa37eb290024ca4e7eb` | `4cec794ad0dc3cace4a00e794d1187e084ca287378ced787f688e341fd73be08` |
| `empty.test.ts` | `4a40f8009c7d26d6c5f918403f3f91a89a6873eb` | `6e5e297fee16a627a3ea5beffbab5dc67f0bc45db6e7236d4400089e3d6514e0` |
| `fireworks-model-generation.test.ts` | `189f80ac5338a475b8a1adaa5661a5952c24d685` | `009bab2e1548ad5d2882ddfabb430c034141c823cc6581faa9d16fdd4af3a4d1` |
| `fireworks-models.test.ts` | `53821fd7acddd2d91cbe3fc0e78df2ad0785b8a4` | `d810f57c33ae7757503da655f034449587e31b828ae9b3376e3e0da886791e3a` |
| `google-thinking-disable.test.ts` | `3f6e36c7168e21d55f0b6c8ba5e8498d8eb26917` | `dc899136ae7d5c367b846aa68fc693cbe20fe12a85dfd8b41ff97fb8e6f22b10` |
| `image-tool-result.test.ts` | `e8c42ad234b7c34e559a096af9dd0fa7c386efd9` | `3aad54caa277960bd8c23cefb1d728dad37af47f590b49185a8bf51d919a473c` |
| `images.test.ts` | `8f4a2acae223247f90622e4a5c6cd91712e65f0c` | `fba99a5b5e039f15e47e478243876cfecb28cc2fca6dc045f3157d15e8aa0d45` |
| `interleaved-thinking.test.ts` | `b787a2cf765bf4c50d15499bc6312ef1e57191db` | `7434abff7d439beaf80bb3d7e5fd208cfa1397765f2c5ca7b546f14d9a743afe` |
| `llama-cpp-classify.test.ts` | `04fbcf4135161719512cb87224f4ac56be284e69` | `8ade7041462c422e62974f1bbcde9068627e79b7112a2a56b0ce6f69ea1a5652` |
| `mistral-http-transport.test.ts` | `cc1f115a5b82414bfa18b9e187a09d2560e03ac6` | `0e7bfc501808fd1c72ce14dfa3854c7ac35d9af2d6beb21d3ede452b36ef63d0` |
| `mistral-reasoning-mode.test.ts` | `ac3acf95684e81a309903faae66ad9ad762061d1` | `fe4e0e7f78105afc1c9c89da1b0755832439bc30d73f316c95ef1ec7d8dec1ba` |
| `node-http-proxy.test.ts` | `5ed530e2fa240c33691e1f0ed867ec076ba4534e` | `cb03e1e1d843492d5efb0417ed281ad2fa10c44560024b61cdd4c96572617742` |

Vitest 4.1.12 on Node 26.13.0 ran all 17 originals unchanged under an empty-credential environment: **100 passed, 236 skipped, 0 failed**. The ten deterministic files ran; seven live/provider files were skipped as declared by the originals. No live provider call was made and no skip suppression was used.

## Baseline before fixes

The first native public-path selector ran against unchanged production code after the source-port tests were added. Four boundaries failed:

- Cloudflare Worker classifier envelopes reported generic `unexpected response` text for queued runs and for envelope errors rather than the pinned run/error diagnostics; the label limit also exposed the Go transport's longer service label.
- The OpenAI completions worker-binding HTTP 400 and an already-cancelled request emitted `ErrorEvent` without an assistant terminal message. Existing callers could therefore receive no production result at the public `Stream`/`Complete` boundary.
- A request-scoped `HTTP_PROXY` and `NO_PROXY` were ignored by provider clients, so the proxy fixture instead reached the ambient resolver and returned DNS 502. Supported scoped proxy selection and unsupported SOCKS/PAC rejection were not available.
- The native immediate-abort control returned only `context canceled`; it did not retain the original assistant-shaped terminal contract.

Already-passing unchanged native controls covered the remaining transport, catalog, image, thinking, llama.cpp and Mistral assertions. No production edit was made for those paths.

## Demonstrated fixes and limits

`85fc6b31d9b291b1bbbdcd65cd1e9222d08ae654` contains the test-first changes. OpenAI pre-stream/network and worker-binding HTTP failures now retain assistant terminal metadata; Cloudflare classifier failures preserve the pinned diagnostic category; and provider-scoped proxy aliases, wildcard/domain/port `NO_PROXY`, and explicit unsupported-protocol rejection now reach the production HTTP transport. Classifier retry and request construction use the same scoped proxy source. `69d178c53c4f979d53e1c9e820fae2763eb32470` adds public-path Mistral, Fireworks and Google payload controls.

The dynamic Claude and Fireworks model-generation cases are partial in this native lane: Go consumes generated catalog records and tests the resulting public records, wire thinking maps and producer conversion; it does not execute the upstream JavaScript catalog generator as a production path. Live image classification, image generation, cross-provider tool semantics, interleaved thinking and empty-message provider acceptance are explicitly credential/model boundaries. Deterministic request transforms, local transports, event parsing, abort behavior and catalog records are exercised instead.

Focused native verification uses pure Go 1.27.3, `CGO_ENABLED=0`, `GOMEMLIMIT=650MiB`, `GOMAXPROCS=2`, `GOGC=60`, `GOFLAGS=-p=1`, and the shared `/work/port-lanes/.v170-focused-verify.lock`. The focused selector passed twice across root tests and the Anthropic, Google, Mistral, OpenAI and generator packages. `make vet`, pinned Staticcheck v0.8.2, the 7,462-locator assertion validator, the global crosswalk check and `git diff --check` passed. The packet's own ledger records **83 deterministic cases and 261 sites: 244 mapped and 17 partial**. Its crosswalk separately records 71 live/helper sites without presenting them as synthetic live results. No live provider claim, full acceptance claim, root commit, or push is included in this packet.

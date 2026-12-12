# pi v1.10.0 native parity target

The active target is official pi v1.10.0, `23b38e60d3506a7fefc2b31db65e680f4d7a8350`. Its ancestor v1.9.1 is `85d8aa1104042064da11f68c1f77cbd931dbb769`. The [verified Linux Go baseline](../upstream-v1.9.1/verification.md) is v1.9.1, including the [full deep-ownership run](../upstream-v1.9.1/deep-ownership.md#full-host-phase-run). The v1.10.0 runtime delta and acceptance tests are still open.

## Release inputs

All four published archives matched npm's SHA-512 integrity values and their internal package names and version. Local SHA-256 values:

| npm archive | SHA-256 |
| --- | --- |
| `pi-ai-1.10.0.tgz` | `f420440083d4019e957ebaa8cad67d81873c666232f088b9bc4dd4ae558d7c11` |
| `pi-codemode-1.10.0.tgz` | `fb68b089b495bae2548cfca26bab4ce6b14708692f38a3d33ec1a2deb98a5395` |
| `pi-durable-1.10.0.tgz` | `7a664ebed4c6fcfc12ac7f5890afdd3ce076e98865dd8135d8c52bd2a6726ec6` |
| `pi-schema-1.10.0.tgz` | `ded7720a2c28e6b51efe9b7533f5edfbdfedb643459b922c3d14fac8c554f9d8` |

## Changes from v1.9.1

The [48 changed paths](changed-paths.tsv) include source, tests, fixtures, package metadata and documentation. These are path counts, not assertion totals.

| Package | Changed paths | Changed `src` | Changed `test` | Byte-identical `src` / `test` | Native work to verify |
| --- | ---: | ---: | ---: | ---: | --- |
| AI | 18 | 5 | 7 | 223 / 210 | Anthropic Claude Code tool-name option, wire and replay contracts; GPT-6.3 Astra, Qwen thinking toggles and release identity. |
| Codemode | 16 | 11 | 3 | 9 / 7 | Pending namespace lookup and dispatch, longest matching namespace, segment-wise aliases and tool precedence, and discovery in live and deterministic execution. |
| Durable | 12 | 6 | 2 | 107 / 184 | Extension and pending namespaces, scoped late tool binding, `pi.tool` v5 recovery, timeout and error behaviour, and nested structured results. |
| Schema | 2 | 0 | 0 | 43 / 211 | Recheck the 254 identical inputs and rerun the Go corpus. |

Matching bytes let the audit reuse source evidence. Each affected native behaviour still needs a Go witness. The scope remains Linux Go with SQLite, embedded QuickJS and the native image processor. Live provider checks require approved credentials. Node-specific APIs, worker lifecycle, Windows and alternative Durable engines stay outside this scope.

## Published catalogue

The schema-v6 manifest covers 44 provider files; each file matched its manifest checksum. The manifest SHA-256 is `39bf272fc5a6e8e00f0f59d415883f75d5828c68aceb2664c66514820dca524d`, its structure hash is `ead090fd9a7cfdf7d744f4a04fc374f6ac8eae46ad821c8cafca11f44d89427b`, and its generation time is `2026-12-11T22:05:30.887Z`.

The archive contains **1,885 public records**: 1,693 chat, 88 image and 104 classifier. The [catalogue delta](catalog-delta.tsv) keys records by provider, API, kind and model ID and ignores JSON key order. It contains 10 additions, 21 removals and 75 changed records. Go regeneration matched all public records and all three generated files. The Bedrock replay, image price and classifier name corruption controls failed as expected. The prior generator refused the new structure hash before the manifest was pinned. Catalogue receipts are under `/persistent/go-ai/evidence/pi-v1100-catalogue/`.

Pin, archive, byte-comparison and catalogue receipts are under `/persistent/go-ai/evidence/pi-v1100-pin/`.

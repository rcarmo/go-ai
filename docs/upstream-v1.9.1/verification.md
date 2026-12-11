# v1.9.1 Linux Go verification

The offline gate passed for the native AI, Codemode, Durable and Schema changes on a clean checkout of Go commit `4b7857265dca21cc665c706cd65d094ca234e121`, against pi `85d8aa1104042064da11f68c1f77cbd931dbb769`. The [assertion register](native-assertions.md) records the release delta and distinguishes source comparisons, failing baselines and passing Go witnesses.

## Clean-checkout results

Go 1.27.3 ran on Linux ARM64 with `CGO_ENABLED=0`, only loopback available, proxies unset and no live test switches.

| Gate | Result |
| --- | --- |
| Full shuffled Go suite, seed 42 | 28 packages passed tests; 12 packages had no tests. The JSON stream recorded 15,520 passing test and subtest events, 139 skipped events and zero failures. |
| Repository vet and Staticcheck | Both passed. |
| Catalogue regeneration | All 1,896 public records matched: 1,703 chat, 89 image and 104 classifier. All three generated Go files matched. The metadata corruption controls failed as expected. |
| Schema inputs and witnesses | All 254 source and test inputs matched their bytes. All 208 named Go witnesses passed; 50 historical fixture locators required exact name remapping. |
| Schema conformance | All 4,213 vectors agreed between native `Check` and `Explain`; 4,212 matched upstream validity. Eight cases retain upstream expected failures. One matches the official fixture instead of upstream's expected failure. No unexpected differences. |

The first clean-checkout run on `65ab7c3b` found obsolete expectations for prompt layout, retained tool order, LiveDoc version and error presentation. It also exposed an idle-cache fixture race: the read could succeed while a concurrent publication prevented cache installation. The updated fixture establishes that precondition through a read and verifies that the SQLite head does not advance. It passed 100 focused repetitions without extending the deadline. The final candidate changes only tests relative to `65ab7c3b`.

Receipts are under `/persistent/go-ai/evidence/pi-v191-integration-4b785726/`: `checkout.log`, `gates.log`, `full.log`, `go-counts.json`, `schema-corpus.json`, `schema-witness-check.log`, `catalogue.log`, `vet.log`, `staticcheck.log` and `receipts.sha256`. The first run and its diagnostic receipts are in `pi-v191-integration-65ab7c3b`.

## Boundaries

- Live provider requests did not run. Google AI Ultra sign-in, plan behaviour and OpenRouter's Mistral Large 2512 overflow response have offline fixtures only. No release or tag was created.
- The gate covers native Linux Go with SQLite, embedded QuickJS and the native image processor. Windows, Node-specific APIs and worker lifecycle, Chord, JSONL, Cloudflare and Workerd are outside scope.
- The verified `4b785726` candidate refused the [20,000-deep transaction](../upstream-v1.8.0/native-resource.md) atomically at the default write limit. The [deep-ownership follow-up](deep-ownership.md) uses explicit SQLite limits and has a separate witness and scope.
- Native input admission protects built-in control entry kinds. Discovery sorts Go-map fields, and the ranker checks the pinned Unicode vectors without claiming dictionary-wide equivalence to `Intl.Segmenter`. The optional file-search capability has an interface and no index implementation in Durable.
- The register covers the changed release contracts and selected affected tests. The run did not re-establish every historical upstream assertion or run the upstream JavaScript suite afresh.

## Reproduction

Use a clean checkout of the tested Go commit, the pinned pi checkout at `PI_ORACLE`, and the verified npm archive at `PI_AI_NPM_TARBALL_URL` (a `file://` URL).

```sh
source scripts/project-env.sh
export CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=650MiB GOGC=60 GOFLAGS=-p=1
export GOPROXY=off GOSUMDB=off
export PI_ORACLE PI_AI_NPM_TARBALL_URL
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy PI_PARITY_WAVE2_LIVE PI_LIVE_E2E
flock /tmp/go-ai/v170-focused-verify.lock unshare -Urn sh -ec '
  ip link set lo up
  bash docs/upstream-v1.9.1/check-schema.sh "$PI_ORACLE" /tmp/pi-v191-schema-audit.json
  make test TEST_FLAGS="-count=1 -shuffle=42 -timeout=90m -json"
  go vet ./...
  GOPROXY="file://$GOMODCACHE/cache/download" make staticcheck
  make check-model-regeneration check-model-regeneration-self-test
  test -z "$(git status --porcelain)"
'
```

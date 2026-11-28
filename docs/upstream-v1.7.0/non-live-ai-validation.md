# Non-live AI v1.7.0 validation

## Scope and baseline

- Lane base: `bffe9324b1554023ef24b933aaaa06f149364558`
- Source pin: `fb0fe823539f6d04850f6e34748c01f01f212e1f`
- Live provider calls: excluded.
- Offline HTTP/SSE, transport, replay, retry, routing and OAuth controls only.
- Gortex navigation anchors: `go-ai/inference/inference.go::Stream`, `go-ai/registry.go::Stream`, provider packages and `go-ai/transports/sse`.

## Environment

Go 1.27.3, `CGO_ENABLED=0`, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOFLAGS=-p=1`. HTTP proxy variables and `NO_PROXY` were removed for loopback/fixture determinism. The shared `/tmp/go-ai/v170-focused-verify.lock` guarded execution.

## Results

The provider package baseline passed for Anthropic, Bedrock, faux, Gemini CLI, GitHub Copilot, Google, Mistral, OpenAI, OpenAI Codex, OpenAI Responses, Pi Messages, SSE and OAuth. The v1.7 AI native-ledger selector passed twice, shuffled, across root, catalog generation, provider, OAuth, public tests and SSE packages.

An inherited workspace proxy and `NO_PROXY` interfered with loopback/provider fixtures when the first broad test run was launched. Removing proxy variables made the scoped offline proxy, SSE and HTTP transport controls pass. Temporary diagnostic logging was removed; no production AI change was required.

This validates deterministic offline contracts only. It does not claim live provider response parity.

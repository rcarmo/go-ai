# Schema validator/coerce complete source packet

## Scope and source lock

- Native base: `07097a65a427a597577dc914624dc6818da8bbdb` (`main`, fixed for this isolated lane).
- Upstream target: `fb0fe823539f6d04850f6e34748c01f01f212e1f` (`v1.7.0`).
- Oracle checkout: detached at the upstream target.
- The complete zero-crosswalk files are `packages/schema/test/coerce.test.ts` and `packages/schema/test/validator.test.ts`.
- `coerce.test.ts` matched Git blob `b264a442d9105ed53f1a3bb88dfd8a404886da7a` and SHA-256 `13794a83a21c67b24c5647232b1d850be4b49c15acfb3efc303d1678634f8092`.
- `validator.test.ts` matched Git blob `869eac0040e8d24827a0a8013c499fe7e0cd7d24` and SHA-256 `92509c88db8868df0dc81d53e8b8ecf5b479f6f962452c274446ed26d67cc601`.
- The unchanged originals ran together with Vitest 4.1.12, Node 26.13.0, one worker, file parallelism disabled and `NODE_OPTIONS=--max-old-space-size=650`: two files, 89 tests passed, no failures or skips.

## Native coverage disposition

The standard assertion ledger records every direct assertion site in both sources. Existing native coverage was reused only where its schema, input, output and diagnostics implement the same public contract. The Go evidence runs through exported standalone or compiled schema compile, check, explain/validate, coerce and parse paths; the adjacent tool-validation controls are retained where they supply the same coercion matrix. `TestSchemaCompiledRemainingMemberKeywords` adds the remaining exact declared/pattern/additional optional-null and tuple cases through `CompileJSONSchema.Parse` rather than treating tool-only coverage as complete.

The original packet found no difference on its then-selected analogous witnesses. A later exact reference-identity probe demonstrated that the Go passes eagerly copied unchanged object/array containers. The current runtime now uses copy-on-write identity for optional-null normalization, pass-2 member conversion and pass-3 type coercion. `TestSchemaCoerceCopyOnWriteIdentity` proves unchanged roots, nested siblings and slices retain identity; changed roots/children are detached; inputs stay unchanged; and an immutable-schema byte projection converts `{n:"7"}` without mutating the schema bytes. JavaScript-only observations that remain are runtime member presence, disabling the `Function` constructor, detached JavaScript binding and direct cyclic host-object graph identity.

## Copy-on-write identity receipt

This exact public Go witness maps coerce.test.ts assertions at lines 59, 68 and 69. The line-78 runtime result is also ported through the same frozen-source JSON projection and immutable schema bytes, but remains partial because Go cannot supply the original JavaScript frozen-object precondition. Go's representable map and slice identity is checked directly rather than replacing it with value equality alone.

## Verification

All commands used the project environment, `CGO_ENABLED=0`, Go 1.27.3, `GOMAXPROCS=2`, `GOMEMLIMIT=650MiB`, `GOGC=60`, `GOFLAGS=-p=1`, and shared lock `/tmp/go-ai/locks/next-schema-validator-shared.lock`.

Unchanged-native baseline:

```sh
go test . -run '^(TestSourceV160Schema|TestSourceV161Schema|TestSchemaCompiledMemberKeywordsStrictAndCoerced)' -count=1
go test . -run 'Schema' -count=1
go test ./tests -run '^(TestUpstreamValidation|TestSourceV160SchemaRecursive)' -count=1
```

After the original ledger installation, the 46-unique-function native locator selection passed in both root and `tests` packages with `-shuffle=42 -count=2`. The historical receipt covered 210 assertion sites across 88 source case records at 165 mapped, 42 partial and three unmatched sites. The current closure packet adds the four `expectTypeOf` static rows omitted by the original scanner and maps the representable TypeBox runtime projections, so the current validator/coerce ledger is 214 sites: 202 mapped, nine partial and three unmatched. Those counts are evidence-accounting values, not live/provider acceptance. Vet and Staticcheck are reported by the current lane receipts.

## TypeBox runtime projection receipt

`TestSchemaTypeBoxBuilderValidationProjection` consumes an unchanged-source TypeBox fixture at SHA-256 `5ca95ab809920f5051e1ae0375fe1fd50fbf8f89e47e9d8472dc1c773c01e928`. It uses the exact emitted Cyclic, Record, Object and Undefined JSON for the runtime assertions, while BigInt const/constraint values remain public in-memory `*big.Int` values. The test maps BigInt and undefined coercion/check/diagnostics, required-undefined presence, TypeBox object output, unresolved references, cyclic union conversion and Record member conversion. TypeScript-only static rows, JavaScript detached-function/freeze/member-presence seams, private pass-2 calls and direct cyclic host-object graphs remain explicitly partial or unmatched.

This packet does not claim full Schema acceptance, profiling, provider acceptance, publication readiness, a JavaScript identity contract, or full handling of arbitrary cyclic host object graphs. No full acceptance, root-worktree validation, hosted CI or push is included.

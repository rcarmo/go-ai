# Pinned Schema builder and TypeBox projection receipt

## Scope and source lock

- Native base: `d557b0a191976d8bf0c78e54488cf02162dfe062` (`main` at lane creation).
- Upstream target: `fb0fe823539f6d04850f6e34748c01f01f212e1f` (`v1.7.0`).
- Exactly these upstream files are owned by this lane:
  - `packages/schema/test/builders.test.ts`: SHA-256 `e5a3274c35c460d0e640d8fa24219788937375246744e97cfd87d245f2e9dae2`, Git blob `f87b27b41550d23a2eef19bc72ced004b7aa6511`.
  - `packages/schema/test/coerce-typebox.test.ts`: SHA-256 `3bdde8189ec5cf05e5bc8376d1def0d8bdfdaf6025098b4141d8bb5ed1220e85`, Git blob `fd28018641487f10cd394dde61c2f189d39362e5`.
  - `packages/schema/test/typebox-static.test.ts`: SHA-256 `6211182603cc9b548785be37bb399c8bb071ce9480fe38a84a7936eb8b60c377`, Git blob `c63c9268978f360db02929332db164899446f5bf`.
- Each working file matched the pinned Git object byte for byte before the run and remained unmodified.

## Pinned originals

The unchanged originals ran with Vitest 4.1.12 under the shared v1.7 focused-verification lock and a 650 MiB Node old-space limit:

```sh
bunx vitest run \
  packages/schema/test/builders.test.ts \
  packages/schema/test/coerce-typebox.test.ts \
  packages/schema/test/typebox-static.test.ts \
  --config packages/schema/vitest.config.ts
```

Result: **three files passed; 235 tests passed and two skipped**. The two skips are explicit TypeBox symbol-key/JavaScript-symbol cases and have no public JSON representation.

## Public native projection

`TestSchemaTypeBoxCoercionProjection` records the 229 conversion invocations in the 200 unique source case names. Each is compared through the public `CompileJSONSchema(...).Coerce` and optional `Check` paths after discarding TypeBox's symbol keys through its ordinary string-key JSON projection.

- 191 invocations map directly from the JSON fixture.
- Three invocations remain partial because the original deliberately calls private `convertOnly` (TypeBox pass 2); public `Coerce` also runs pi-schema's primitive type pass 3. The source result and the public result are both retained in the fixture and the public result is checked.
- `TestSchemaTypeBoxNativeScalarProjection` directly maps the other 21 fixtures whose schema is ordinary JSON: JavaScript `undefined`, `bigint` and `-0` are supplied with the public Go `SchemaUndefined`, `*big.Int` and signed-float carriers. It verifies root and array conversion, own-member undefined preservation, primitive conversions, non-conversion identity by value, signed zero and scalar-versus-type-array behavior.
- The 14 BigInt-`const` invocations are mapped through `CompileSchema`: the public Go schema retains `*big.Int` without inventing a raw-JSON literal, and `TestSchemaPublicBigIntLiteralCoercion` covers identical, convertible, and nonmember inputs. Const and enum conversion remain gated to explicit native calls; raw `json.RawMessage` input retains its decoded string/number value and is rejected by a typed bigint schema.
- The original's two explicit symbol skips remain partial. TypeBox's symbol-keyed kind and optional/readonly markers are omitted from JSON projection exactly as the original test comment describes.

`TestSchemaEqualityBigIntValues` supplies the missing source-derived checks for BigInt value equality and `uniqueItems`: equal BigInts compare equal, BigInt and ordinary number values remain distinct, including nested values. The existing mutable-*big.Int ownership test still proves that coercion cannot expose caller-owned integers through a returned pointer.

`TestSchemaBuilderJSONProjection` checks the emitted-schema semantics for plain objects, leaves, arrays, records, tuples, nullable/open objects, unconstrained unsafe schemas, bigint, recursive `$id`/`$ref` nesting and diagnostic ordering. `TestSchemaTypeBoxStaticJSONProjection` checks the corresponding runtime JSON projection. TypeScript-only `Static`, optional/readonly object shape and compile-time type narrowing have no Go generic counterpart and remain partial rather than being replaced by weaker runtime claims.

## Public builder API receipt

`TestSchemaPublicBuilders` now exercises the public Go translation of the upstream short builders (`Str`, `Num`, `Int`, `BigInt`, `Bool`, `Nul`, `Unknown`, `Lit`, `OneOf`, `Union`, `Nullable`, `Arr`, `Tuple`, `Map`, `Bytes`, `Unsafe`, `Recursive` and `Obj` with ordered `Prop`/`Opt` members). The fixture [`testdata/schema_builders_emitted_v170.json`](../../testdata/schema_builders_emitted_v170.json) was emitted by these same pinned source builders without changing the Oracle checkout; its SHA-256 is `6dbee301ec32f4f33cbf309fa69204589fab5ecca87d208899711eb355c0745c`. Go map encoding canonicalizes member order, so the test compares the emitted JSON values and retains ordered `required` output through `Obj` itself.

`CompileSchema` owns a detached bounded clone (256 depth, 1,048,576 nodes), rejects cycles and over-width containers before allocating their clone, converts representable JSON numbers to the validator's exact JavaScript-number form, rejects inexact ordinary integer/decimal schema literals, accepts exactly representable `json.Number` spellings such as `9007199254740992` while rejecting a Go `int64` outside the signed safe-integer input range, compares number/BigInt bound pairs exactly in either direction with bounded decimal parsing, retains native BigInt bounds exactly, and applies the same reference preflight, format and resource options as `CompileJSONSchema`. The test verifies caller mutation cannot change a compiled schema; exact BigInt values beyond JavaScript's safe-number range; positive and negative length, tuple/count, `contains`, numeric and BigInt `multipleOf` validation; cyclic/deep/wide input rejection; and recursive references. The public builder emits no TypeScript static brand: those compile-time assertions remain partial.

The original and JSON-projection baseline exposed no difference on the 191 already-representable invocations. The added typed public inputs reproduced real omissions for BigInt/undefined-to-scalar coercion and BigInt equality; this packet fixes those paths while retaining the documented JS-only, private-pass and non-JSON-schema boundaries.

## Native TypeBox scalar conversion receipt

The 21 promoted locator rows are covered by the public `CompileJSONSchema(...).Coerce` and `Check` paths in `TestSchemaTypeBoxNativeScalarProjection`, at the reviewed correction commit `3e39036846911729022189495dc884271178bceb`. The exact ordinary-JSON schemas are retained; BigInt, undefined and negative zero enter only as the documented in-memory carriers. Raw JSON input still does not opt into non-JSON conversions, and the source's scalar-versus-type-array distinction is asserted separately.

The follow-on supplemental controls cover pass-3 continuation from an unchanged `bigint` candidate to a later `string`/`number` candidate, plus `SchemaEqual` and linear, type-aware `uniqueItems` keys for nested native BigInts. Comparisons use length-delimited structural tokens, the existing 256-depth/1,048,576-node budget, and a collision control that distinguishes a native BigInt from lookalike plain JSON objects. The structural key gets an independent bounded pass, so it does not halve the accepted value-node budget; a 530,000-entry nested native witness remains valid.

## Bounded Schema closure remainder

The eight pinned Schema test files now account for **814 assertion/source call locators: 757 mapped, 53 partial and four unmatched**. The two `coerce-typebox.test.ts` helper calls at lines 26–27 (`Assert.IsTrue` and `Assert.IsFalse`) are delegated assertions exercised by each vector's mapped/retained source-result row, so they are represented through those invocations rather than counted again as duplicate locators. The 41 builder/TypeBox residuals are nine TypeScript static-brand/narrowing assertions, 27 TypeBox `Static`/symbol-marker assertions, two explicitly skipped JavaScript `Symbol` values and three calls to TypeBox's private `convertOnly` pass. Validator/coerce retains four TypeScript static rows, one JavaScript freeze precondition, one detached-function binding row and three direct cyclic host-object graph rows as partial; JavaScript member-presence and disabled-`Function` observations account for three unmatched rows. Shared-schema retention retains JavaScript function identity/WeakRef and private regex-count boundaries. These are not erased as broad “Go adaptations”: each locator keeps a named boundary and public-path evidence where one exists.

## Local gates

Focused tests run twice with shuffle seed 42 under the shared `/tmp/go-ai/v170-focused-verify.lock`, `CGO_ENABLED=0`, `GOMEMLIMIT=650MiB`, `GOMAXPROCS=2`, `GOFLAGS=-p=1` and Go 1.27.3:

```sh
go test . \
  -run '^TestSchema(BuilderJSONProjection|PublicBuilders|TypeBoxCoercionProjection|TypeBoxNativeScalarProjection|TypeBoxStaticJSONProjection|EqualityBigIntValues)$' \
  -shuffle=42 -count=2
```

`go vet ./...` passed under the same lock and resource ceiling. The scope excludes live provider calls, profiling, hosted CI, full acceptance, publishing and pushing.

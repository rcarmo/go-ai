package goai_test

import (
	"encoding/json"
	"math/big"
	"os"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Locator: packages/schema/test/coerce.test.ts and validator.test.ts. These
// cases previously depended on TypeBox symbol-backed schema objects; the Go
// public builders/CompileSchema now provide the same ordinary JSON structure
// plus the exact native BigInt/undefined value domains.
func TestSchemaTypeBoxBuilderValidationProjection(t *testing.T) {
	fixtureBytes, err := os.ReadFile("testdata/schema_typebox_projections_v170.json")
	if err != nil {
		t.Fatal(err)
	}
	var emitted struct {
		Tree   goai.Schema `json:"tree"`
		Record goai.Schema `json:"record"`
		Shape  goai.Schema `json:"shape"`
		Undef  goai.Schema `json:"undef"`
	}
	if err := json.Unmarshal(fixtureBytes, &emitted); err != nil {
		t.Fatal(err)
	}
	compile := func(t *testing.T, schema goai.Schema) *goai.CompiledJSONSchema {
		t.Helper()
		compiled, err := goai.CompileSchema(schema, goai.JSONSchemaCompileOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return compiled
	}
	check := func(t *testing.T, compiled *goai.CompiledJSONSchema, value any, want bool) {
		t.Helper()
		got, err := compiled.Check(value)
		if err != nil || got != want {
			t.Fatalf("Check(%#v) = %t, %v; want %t", value, got, err, want)
		}
	}

	t.Run("BigInt coercion and validation", func(t *testing.T) {
		nullable := compile(t, goai.Nullable(goai.BigInt(goai.SchemaOptions{"minimum": big.NewInt(0)})))
		for _, tc := range []struct {
			value any
			want  bool
		}{{big.NewInt(5), true}, {big.NewInt(0), true}, {nil, true}, {big.NewInt(-1), false}, {5, false}, {"5", false}, {goai.SchemaUndefined{}, false}} {
			check(t, nullable, tc.value, tc.want)
		}
		check(t, compile(t, goai.BigInt(goai.SchemaOptions{"maximum": big.NewInt(10), "multipleOf": big.NewInt(5)})), big.NewInt(10), true)
		check(t, compile(t, goai.BigInt(goai.SchemaOptions{"multipleOf": big.NewInt(5)})), big.NewInt(7), false)
		check(t, compile(t, goai.BigInt(goai.SchemaOptions{"exclusiveMaximum": big.NewInt(3)})), big.NewInt(3), false)
		issues, err := compile(t, goai.BigInt(goai.SchemaOptions{"minimum": big.NewInt(0)})).Explain(big.NewInt(-2))
		if err != nil {
			t.Fatal(err)
		}
		assertV160StructuredDiagnostics(t, issues, `[{"path":"","keyword":"minimum","message":"expected >= 0"}]`)
		issues, err = compile(t, goai.BigInt()).Explain(2)
		if err != nil {
			t.Fatal(err)
		}
		assertV160StructuredDiagnostics(t, issues, `[{"path":"","keyword":"type","message":"expected bigint, got integer"}]`)

		member := compile(t, goai.Schema{
			"type":       "object",
			"properties": map[string]any{"n": goai.BigInt(goai.SchemaOptions{"minimum": big.NewInt(0)})},
			"required":   []any{"n"},
		})
		parsed, diagnostics, err := member.Parse(map[string]any{"n": "42"})
		if err != nil || len(diagnostics) != 0 {
			t.Fatalf("BigInt Parse = %#v, %#v, %v", parsed, diagnostics, err)
		}
		assertV160PreparedBigIntMember(t, parsed, "n", big.NewInt(42))
		for _, tc := range []struct {
			input any
			want  any
		}{{"12n", big.NewInt(12)}, {"12.9", big.NewInt(12)}, {3.7, big.NewInt(3)}, {true, big.NewInt(1)}, {"x", "x"}} {
			got, err := compile(t, goai.BigInt()).Coerce(tc.input)
			if err != nil || !goai.SchemaEqual(got, tc.want) {
				t.Fatalf("BigInt Coerce(%#v) = %#v, %v; want %#v", tc.input, got, err, tc.want)
			}
		}
	})

	t.Run("undefined checks and presence", func(t *testing.T) {
		undefined := emitted.Undef
		leaf := compile(t, undefined)
		check(t, leaf, goai.SchemaUndefined{}, true)
		check(t, leaf, nil, false)
		for _, value := range []any{nil, 0, big.NewInt(0), false, "", "0", "null", "undefined"} {
			got, err := leaf.Coerce(value)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := got.(goai.SchemaUndefined); !ok {
				t.Fatalf("Undefined Coerce(%#v) = %#v; want undefined", value, got)
			}
		}
		got, err := leaf.Coerce("x")
		if err != nil || got != "x" {
			t.Fatalf("Undefined Coerce(x) = %#v, %v", got, err)
		}
		object := compile(t, goai.Schema{
			"type":       "object",
			"properties": map[string]any{"selection": goai.Lit("average"), "principalId": undefined},
			"required":   []any{"selection", "principalId"},
		})
		check(t, object, map[string]any{"selection": "average", "principalId": goai.SchemaUndefined{}}, true)
		check(t, object, map[string]any{"selection": "average"}, false)
		check(t, object, map[string]any{"selection": "average", "principalId": "x"}, false)
		check(t, object, map[string]any{"selection": "average", "principalId": nil}, false)
		issues, err := object.Explain(map[string]any{"selection": "average"})
		if err != nil {
			t.Fatal(err)
		}
		assertV160StructuredDiagnostics(t, issues, `[{"path":"/principalId","keyword":"required","message":"missing"}]`)
		issues, err = object.Explain(map[string]any{"selection": "average", "principalId": "x"})
		if err != nil {
			t.Fatal(err)
		}
		assertV160StructuredDiagnostics(t, issues, `[{"path":"/principalId","keyword":"type","message":"expected undefined, got string"}]`)

		properties := []goai.Schema{
			goai.Union([]goai.Schema{goai.Str(), undefined}),
			goai.Unknown(),
			goai.Schema{},
		}
		for _, property := range properties {
			for _, additional := range []bool{false, true} {
				schema := goai.Schema{"type": "object", "properties": map[string]any{"a": property}, "required": []any{"a"}}
				if additional {
					schema["additionalProperties"] = false
				}
				present := compile(t, schema)
				check(t, present, map[string]any{"a": goai.SchemaUndefined{}}, true)
				check(t, present, map[string]any{}, false)
			}
		}
		name := compile(t, goai.Schema{"type": "object", "properties": map[string]any{"name": goai.Str()}, "required": []any{"name"}})
		check(t, name, map[string]any{"name": goai.SchemaUndefined{}}, false)
		check(t, compile(t, goai.Schema{"type": "object", "properties": map[string]any{"name": goai.Str()}}), map[string]any{"name": goai.SchemaUndefined{}}, true)
	})

	t.Run("object projection and unresolved ref", func(t *testing.T) {
		shape := compile(t, emitted.Shape)
		check(t, shape, map[string]any{"name": "a", "tags": []any{}}, true)
		issues, err := shape.Explain(map[string]any{"name": "a", "tags": []any{1}})
		if err != nil {
			t.Fatal(err)
		}
		assertV160StructuredDiagnostics(t, issues, `[{"path":"/tags/0","keyword":"type","message":"expected string, got integer"}]`)

		ref := goai.Schema{"type": "object", "properties": map[string]any{"a": goai.Schema{"$ref": "A"}}, "required": []any{"a"}}
		unresolved, err := goai.CompileSchema(ref, goai.JSONSchemaCompileOptions{RejectUnresolvedRefs: true})
		if err != nil {
			t.Fatal(err)
		}
		issues, err = unresolved.Explain(map[string]any{"a": map[string]any{"x": "1"}})
		if err != nil {
			t.Fatal(err)
		}
		assertV160StructuredDiagnostics(t, issues, `[{"path":"/a","keyword":"$ref","message":"unresolved reference A"}]`)
	})

	t.Run("cyclic union and record", func(t *testing.T) {
		validator := compile(t, emitted.Tree)
		parsed, diagnostics, err := validator.Parse(map[string]any{"t": []any{5}})
		if err != nil || len(diagnostics) != 0 || !goai.SchemaEqual(parsed, map[string]any{"t": []any{"5"}}) {
			t.Fatalf("cyclic Parse = %#v, %#v, %v", parsed, diagnostics, err)
		}
		_, diagnostics, err = validator.Parse(map[string]any{"t": map[string]any{"a": 1}})
		if err != nil || len(diagnostics) == 0 {
			t.Fatalf("invalid cyclic Parse = %#v, %v", diagnostics, err)
		}

		parsed, diagnostics, err = compile(t, emitted.Record).Parse(map[string]any{"n1": "1"})
		if err != nil || len(diagnostics) != 0 || !goai.SchemaEqual(parsed, map[string]any{"n1": 1}) {
			t.Fatalf("record Parse = %#v, %#v, %v", parsed, diagnostics, err)
		}
	})
}

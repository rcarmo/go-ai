package goai_test

import (
	"encoding/json"
	"math/big"
	"os"
	"reflect"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Locator: packages/schema/test/builders.test.ts. The Go adaptation uses
// ordered SchemaProperty values so required-property order is not lost in a
// map, and CompileSchema accepts the public in-memory schema object directly.
func TestSchemaPublicBuilders(t *testing.T) {
	fixtureBytes, err := os.ReadFile("testdata/schema_builders_emitted_v170.json")
	if err != nil {
		t.Fatal(err)
	}
	var emitted struct {
		Plain  json.RawMessage   `json:"plain"`
		Leaves []json.RawMessage `json:"leaves"`
		Unsafe []json.RawMessage `json:"unsafe"`
	}
	if err := json.Unmarshal(fixtureBytes, &emitted); err != nil {
		t.Fatal(err)
	}
	assertEmitted := func(t *testing.T, schema goai.Schema, want json.RawMessage) {
		t.Helper()
		got, err := json.Marshal(schema)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(canonicalJSON(t, got), canonicalJSON(t, want)) {
			t.Fatalf("builder projection = %s; pinned TypeBox = %s", got, want)
		}
	}

	schema := goai.Obj([]goai.SchemaProperty{
		goai.Prop("path", goai.Str(goai.SchemaOptions{"description": "File path", "minLength": 1})),
		goai.Opt("offset", goai.Int(goai.SchemaOptions{"minimum": 1})),
		goai.Prop("mode", goai.OneOf([]any{"read", "write"})),
	})
	want := goai.Schema{
		"type": "object",
		"properties": map[string]any{
			"path":   goai.Schema{"type": "string", "description": "File path", "minLength": 1},
			"offset": goai.Schema{"type": "integer", "minimum": 1},
			"mode":   goai.Schema{"enum": []any{"read", "write"}},
		},
		"required":             []any{"path", "mode"},
		"additionalProperties": false,
	}
	if !reflect.DeepEqual(schema, want) {
		t.Fatalf("Obj = %#v; want %#v", schema, want)
	}
	assertEmitted(t, schema, emitted.Plain)
	compiled, err := goai.CompileSchema(schema, goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		value any
		valid bool
	}{
		{"valid", map[string]any{"path": "x", "mode": "read", "offset": 2}, true},
		{"bad mode", map[string]any{"path": "x", "mode": "append"}, false},
		{"missing required", map[string]any{"path": "x"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			valid, err := compiled.Check(tc.value)
			if err != nil || valid != tc.valid {
				issues, explainErr := compiled.Explain(tc.value)
				t.Fatalf("Check = %t, %v; want %t; Explain = %#v, %v; schema = %#v", valid, err, tc.valid, issues, explainErr, schema)
			}
		})
	}

	leaves := []struct {
		name   string
		schema goai.Schema
		want   goai.Schema
	}{
		{"string", goai.Str(), goai.Schema{"type": "string"}},
		{"number", goai.Num(), goai.Schema{"type": "number"}},
		{"integer", goai.Int(), goai.Schema{"type": "integer"}},
		{"boolean", goai.Bool(), goai.Schema{"type": "boolean"}},
		{"null", goai.Nul(), goai.Schema{"type": "null"}},
		{"unknown", goai.Unknown(), goai.Schema{}},
		{"literal", goai.Lit(3), goai.Schema{"const": 3}},
		{"bytes", goai.Bytes(goai.SchemaOptions{"maxLength": 8}), goai.Schema{"type": "bytes", "maxLength": 8}},
		{"array", goai.Arr(goai.Str(), goai.SchemaOptions{"maxItems": 2}), goai.Schema{"type": "array", "items": goai.Schema{"type": "string"}, "maxItems": 2}},
		{"map", goai.Map(goai.Num()), goai.Schema{"type": "object", "additionalProperties": goai.Schema{"type": "number"}}},
		{"tuple", goai.Tuple([]goai.Schema{goai.Str(), goai.Num()}), goai.Schema{"type": "array", "prefixItems": []any{goai.Schema{"type": "string"}, goai.Schema{"type": "number"}}, "items": false, "minItems": 2}},
		{"nullable", goai.Nullable(goai.Str()), goai.Schema{"anyOf": []any{goai.Schema{"type": "string"}, goai.Schema{"type": "null"}}}},
		{"open object", goai.Obj([]goai.SchemaProperty{goai.Prop("a", goai.Str())}, goai.SchemaOptions{"open": true}), goai.Schema{"type": "object", "properties": map[string]any{"a": goai.Schema{"type": "string"}}, "required": []any{"a"}}},
	}
	for i, tc := range leaves {
		t.Run(tc.name, func(t *testing.T) {
			if !reflect.DeepEqual(tc.schema, tc.want) {
				t.Fatalf("schema = %#v; want %#v", tc.schema, tc.want)
			}
			assertEmitted(t, tc.schema, emitted.Leaves[i])
		})
	}
	emptyEnum := goai.OneOf(nil)
	emptyJSON, err := json.Marshal(emptyEnum)
	if err != nil || string(emptyJSON) != `{"enum":[]}` {
		t.Fatalf("empty enum = %s, %v; want []", emptyJSON, err)
	}

	for _, tc := range []struct {
		name   string
		schema goai.Schema
		value  any
		valid  bool
	}{
		{"string minimum valid", goai.Str(goai.SchemaOptions{"minLength": 1}), "x", true},
		{"string minimum invalid", goai.Str(goai.SchemaOptions{"minLength": 1}), "", false},
		{"tuple arity valid", goai.Tuple([]goai.Schema{goai.Str(), goai.Int()}), []any{"x", 1}, true},
		{"tuple arity invalid", goai.Tuple([]goai.Schema{goai.Str(), goai.Int()}), []any{"x"}, false},
		{"object count valid", goai.Obj([]goai.SchemaProperty{goai.Opt("x", goai.Str())}, goai.SchemaOptions{"minProperties": 1}), map[string]any{"x": "x"}, true},
		{"object count invalid", goai.Obj([]goai.SchemaProperty{goai.Opt("x", goai.Str())}, goai.SchemaOptions{"minProperties": 1}), map[string]any{}, false},
		{"contains valid", goai.Arr(goai.Unknown(), goai.SchemaOptions{"contains": goai.Str(goai.SchemaOptions{"const": "x"}), "minContains": 2}), []any{"x", "x"}, true},
		{"contains invalid", goai.Arr(goai.Unknown(), goai.SchemaOptions{"contains": goai.Str(goai.SchemaOptions{"const": "x"}), "minContains": 2}), []any{"x", "y"}, false},
		{"multiple valid", goai.Num(goai.SchemaOptions{"multipleOf": 2}), 4, true},
		{"multiple invalid", goai.Num(goai.SchemaOptions{"multipleOf": 2}), 3, false},
		{"bytes length invalid", goai.Bytes(goai.SchemaOptions{"maxLength": 1}), []byte{1, 2}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compiled, err := goai.CompileSchema(tc.schema, goai.JSONSchemaCompileOptions{})
			if err != nil {
				t.Fatal(err)
			}
			valid, err := compiled.Check(tc.value)
			if err != nil || valid != tc.valid {
				t.Fatalf("Check(%#v) = %t, %v; want %t", tc.value, valid, err, tc.valid)
			}
		})
	}

	metric := goai.Nullable(goai.BigInt(goai.SchemaOptions{"minimum": big.NewInt(0)}))
	compiled, err = goai.CompileSchema(metric, goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value any
		valid bool
	}{{big.NewInt(3), true}, {big.NewInt(-1), false}, {3, false}} {
		valid, err := compiled.Check(tc.value)
		if err != nil || valid != tc.valid {
			t.Fatalf("BigInt Check(%#v) = %t, %v; want %t", tc.value, valid, err, tc.valid)
		}
	}

	largeBound := new(big.Int)
	if _, ok := largeBound.SetString("9007199254740993", 10); !ok {
		t.Fatal("bad large bigint")
	}
	largeMetric, err := goai.CompileSchema(goai.BigInt(goai.SchemaOptions{"minimum": largeBound}), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	largeBound.SetInt64(0)
	divisor, ok := new(big.Int).SetString("9007199254740993", 10)
	if !ok {
		t.Fatal("bad bigint divisor")
	}
	multipleBigInt, err := goai.CompileSchema(goai.BigInt(goai.SchemaOptions{"multipleOf": divisor}), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value any
		valid bool
	}{
		{big.NewInt(9007199254740993), true},
		{new(big.Int).Mul(new(big.Int).Set(divisor), big.NewInt(2)), true},
		{big.NewInt(9007199254740992), false},
	} {
		valid, err := multipleBigInt.Check(tc.value)
		if err != nil || valid != tc.valid {
			t.Fatalf("multipleOf Check(%#v) = %t, %v; want %t", tc.value, valid, err, tc.valid)
		}
	}
	for _, tc := range []struct {
		value any
		valid bool
	}{{big.NewInt(9007199254740993), true}, {big.NewInt(9007199254740992), false}} {
		valid, err := largeMetric.Check(tc.value)
		if err != nil || valid != tc.valid {
			t.Fatalf("large BigInt Check(%#v) = %t, %v; want %t", tc.value, valid, err, tc.valid)
		}
	}

	usage := goai.Unsafe()
	level := goai.Unsafe(goai.Schema{"type": "string", "enum": []any{"low", "high"}})
	if !reflect.DeepEqual(usage, goai.Schema{}) || !reflect.DeepEqual(level, goai.Schema{"type": "string", "enum": []any{"low", "high"}}) {
		t.Fatalf("Unsafe output = %#v / %#v", usage, level)
	}
	assertEmitted(t, usage, emitted.Unsafe[0])
	assertEmitted(t, level, emitted.Unsafe[1])

	owned := goai.Obj([]goai.SchemaProperty{goai.Prop("s", goai.Str(goai.SchemaOptions{"minLength": 1}))})
	ownedCompiled, err := goai.CompileSchema(owned, goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ownedProperties := owned["properties"].(map[string]any)
	ownedProperties["s"].(goai.Schema)["minLength"] = 100
	valid, err := ownedCompiled.Check(map[string]any{"s": "x"})
	if err != nil || !valid {
		t.Fatalf("compiled builder schema changed with its caller: %t, %v", valid, err)
	}

	cyclic := goai.Schema{}
	cyclic["self"] = cyclic
	if _, err := goai.CompileSchema(cyclic, goai.JSONSchemaCompileOptions{}); err == nil {
		t.Fatal("cyclic builder schema compiled")
	}
	deep := goai.Schema{"type": "null"}
	for range 258 {
		deep = goai.Schema{"allOf": []any{deep}}
	}
	if _, err := goai.CompileSchema(deep, goai.JSONSchemaCompileOptions{}); err == nil {
		t.Fatal("over-depth builder schema compiled")
	}
	if _, err := goai.CompileSchema(goai.Int(goai.SchemaOptions{"minimum": int64(9007199254740993)}), goai.JSONSchemaCompileOptions{}); err == nil {
		t.Fatal("inexact int64 JSON number bound compiled")
	}
	exactPowerOfTwo, err := goai.CompileSchema(goai.Int(goai.SchemaOptions{"minimum": json.Number("9007199254740992")}), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	valid, err = exactPowerOfTwo.Check(int64(9007199254740992))
	if err != nil || !valid {
		t.Fatalf("exact 2^53 JSON number bound = %t, %v; want true", valid, err)
	}
	mixedMinimum, err := goai.CompileSchema(goai.Num(goai.SchemaOptions{"minimum": big.NewInt(1)}), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value json.Number
		valid bool
	}{{"2", true}, {"0", false}, {"9007199254740993", true}, {"2/1", false}, {"1e100000", false}, {"1e-5000", false}} {
		valid, err := mixedMinimum.Check(tc.value)
		if err != nil || valid != tc.valid {
			t.Fatalf("mixed BigInt minimum %q = %t, %v; want %t", tc.value, valid, err, tc.valid)
		}
	}

	hugeBound, ok := new(big.Int).SetString("9007199254740993", 10)
	if !ok {
		t.Fatal("bad mixed bigint bound")
	}
	hugeMinimum, err := goai.CompileSchema(goai.Num(goai.SchemaOptions{"minimum": hugeBound}), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value json.Number
		valid bool
	}{{"9007199254740993", true}, {"9007199254740992", false}} {
		valid, err := hugeMinimum.Check(tc.value)
		if err != nil || valid != tc.valid {
			t.Fatalf("huge mixed BigInt minimum %q = %t, %v; want %t", tc.value, valid, err, tc.valid)
		}
	}

	mixedMultiple, err := goai.CompileSchema(goai.Num(goai.SchemaOptions{"multipleOf": big.NewInt(1)}), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value json.Number
		valid bool
	}{{"1e21", true}, {"1.5", false}, {"2/1", false}, {"1e100000", false}, {"1e-5000", false}} {
		valid, err := mixedMultiple.Check(tc.value)
		if err != nil || valid != tc.valid {
			t.Fatalf("mixed BigInt multiple %q = %t, %v; want %t", tc.value, valid, err, tc.valid)
		}
	}
	wide := goai.Schema{"enum": make([]any, 1<<20)}
	if _, err := goai.CompileSchema(wide, goai.JSONSchemaCompileOptions{}); err == nil {
		t.Fatal("over-width builder schema compiled")
	}

	tree := goai.Recursive("Tree", func(self goai.Schema) goai.Schema {
		return goai.Obj([]goai.SchemaProperty{
			goai.Prop("name", goai.Str()),
			goai.Prop("children", goai.Arr(self)),
		})
	})
	compiled, err = goai.CompileSchema(tree, goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	valid, err = compiled.Check(json.RawMessage(`{"name":"a","children":[{"name":"b","children":[]}]}`))
	if err != nil || !valid {
		t.Fatalf("recursive Check = %t, %v; want true", valid, err)
	}
}

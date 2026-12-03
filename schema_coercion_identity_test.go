package goai_test

import (
	"encoding/json"
	"reflect"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Locator: packages/schema/test/coerce.test.ts:56–71. The public Go value
// domain exposes map/slice references, so reference ownership is representable:
// unchanged input stays shared and only changed paths are copied.
func TestSchemaCoerceCopyOnWriteIdentity(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"a":{"type":"object","properties":{"b":{"type":"array","items":{"type":"number"}}}},"c":{"type":"object","properties":{"d":{"type":"number"}}}},"required":["a","c"]}`)
	compiled, err := goai.CompileJSONSchema(schema, goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}

	exactSchema, err := goai.CompileJSONSchema(json.RawMessage(`{"type":"object","properties":{"a":{"type":"object","properties":{"b":{"type":"array","items":{"type":"number"}}}},"c":{"type":"string"}},"required":["a","c"]}`), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	unchangedA := map[string]any{"b": []any{1, 2}}
	unchanged := map[string]any{"a": unchangedA, "c": "x"}
	exactGot, err := exactSchema.Coerce(unchanged)
	if err != nil || reflect.ValueOf(exactGot).Pointer() != reflect.ValueOf(unchanged).Pointer() {
		t.Fatalf("exact no-change Coerce = %#v, %v", exactGot, err)
	}

	changedNoopC := map[string]any{"d": 1}
	unchanged = map[string]any{"a": unchangedA, "c": changedNoopC}
	got, err := compiled.Coerce(unchanged)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.ValueOf(got).Pointer() != reflect.ValueOf(unchanged).Pointer() {
		t.Fatal("unchanged coercion replaced the root map")
	}
	if reflect.ValueOf(got.(map[string]any)["a"]).Pointer() != reflect.ValueOf(unchangedA).Pointer() {
		t.Fatal("unchanged coercion replaced a nested map")
	}

	changedA := map[string]any{"b": []any{1, 2}}
	changedC := map[string]any{"d": "1"}
	input := map[string]any{"a": changedA, "c": changedC}
	got, err = compiled.Coerce(input)
	if err != nil {
		t.Fatal(err)
	}
	root, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("changed result = %T", got)
	}
	if reflect.ValueOf(root).Pointer() == reflect.ValueOf(input).Pointer() {
		t.Fatal("changed coercion reused the root map")
	}
	if reflect.ValueOf(root["a"]).Pointer() != reflect.ValueOf(changedA).Pointer() {
		t.Fatal("changed coercion replaced the unchanged sibling map")
	}
	if reflect.ValueOf(root["c"]).Pointer() == reflect.ValueOf(changedC).Pointer() {
		t.Fatal("changed coercion reused the changed child map")
	}
	if changedC["d"] != "1" {
		t.Fatal("coercion mutated the input child")
	}
	if !goai.SchemaEqual(root, map[string]any{"a": changedA, "c": map[string]any{"d": 1}}) {
		t.Fatalf("changed result = %#v", root)
	}

	uncomparableSchema, err := goai.CompileJSONSchema(json.RawMessage(`{"type":"object","properties":{"x":{}}}`), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	uncomparable := struct{ V any }{V: []int{1}}
	uncomparableInput := map[string]any{"x": uncomparable}
	uncomparableGot, err := uncomparableSchema.Coerce(uncomparableInput)
	if err != nil || reflect.ValueOf(uncomparableGot).Pointer() != reflect.ValueOf(uncomparableInput).Pointer() {
		t.Fatalf("uncomparable no-change Coerce = %#v, %v", uncomparableGot, err)
	}

	frozenSchema := json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer"}}}`)
	frozenSchemaBefore := append([]byte(nil), frozenSchema...)
	frozenCompiled, err := goai.CompileJSONSchema(frozenSchema, goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	frozenGot, err := frozenCompiled.Coerce(map[string]any{"n": "7"})
	if err != nil || !goai.SchemaEqual(frozenGot, map[string]any{"n": 7}) {
		t.Fatalf("frozen projection Coerce = %#v, %v", frozenGot, err)
	}
	if string(frozenSchema) != string(frozenSchemaBefore) {
		t.Fatal("compile/coerce changed immutable schema bytes")
	}

	arrayInput := []any{"1", "2"}
	arrayCompiled, err := goai.CompileJSONSchema(json.RawMessage(`{"type":"array","items":{"type":"number"}}`), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	unchangedArray := []any{1, 2}
	unchangedArrayGot, err := arrayCompiled.Coerce(unchangedArray)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.ValueOf(unchangedArrayGot).Pointer() != reflect.ValueOf(unchangedArray).Pointer() {
		t.Fatal("unchanged array coercion replaced its backing slice")
	}
	arrayGot, err := arrayCompiled.Coerce(arrayInput)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.ValueOf(arrayGot).Pointer() == reflect.ValueOf(arrayInput).Pointer() {
		t.Fatal("converted array reused its backing slice")
	}
	if arrayInput[0] != "1" || arrayInput[1] != "2" {
		t.Fatal("coercion mutated the input array")
	}
}

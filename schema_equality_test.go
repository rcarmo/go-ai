package goai_test

import (
	"encoding/json"
	"math/big"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// equal.test.ts:8–28. Both pinned implementations produced this ten-entry
// vector. The typed sentinel preserves the two non-JSON undefined inputs.
func TestSchemaEqualityOriginalCases(t *testing.T) {
	undefined := goai.SchemaUndefined{}
	cases := [10][2]any{
		{float64(1), float64(1)},
		{"a", "b"},
		{nil, nil},
		{nil, undefined},
		// These JSON inputs list identical object members in opposite order.
		{
			decodeSchemaEqualityJSON(t, `{"a":1,"b":[1,{"c":2}]}`),
			decodeSchemaEqualityJSON(t, `{"b":[1,{"c":2}],"a":1}`),
		},
		{map[string]any{"a": float64(1)}, map[string]any{"a": float64(1), "b": float64(2)}},
		{[]any{float64(1), float64(2)}, []any{float64(2), float64(1)}},
		{[]any{float64(1)}, map[string]any{"0": float64(1)}},
		{map[string]any{}, []any{}},
		{map[string]any{"a": undefined}, map[string]any{}},
	}
	want := [10]bool{true, false, true, false, true, false, false, false, false, false}
	var got, reversed [10]bool
	for i, pair := range cases {
		got[i] = goai.SchemaEqual(pair[0], pair[1])
		reversed[i] = goai.SchemaEqual(pair[1], pair[0])
	}
	if got != want {
		t.Fatalf("equality in source order = %v; want %v", got, want)
	}
	if reversed != want {
		t.Fatalf("equality with operands reversed = %v; want %v", reversed, want)
	}

	for i, pair := range cases {
		for _, keyword := range []string{"const", "enum"} {
			value := pair[1]
			if keyword == "enum" {
				value = []any{pair[1]}
			}
			schema, err := json.Marshal(map[string]any{keyword: value})
			if err != nil {
				// Explicit undefined is a native-only input and cannot be a JSON schema literal.
				continue
			}
			compiled, err := goai.CompileJSONSchema(schema, goai.JSONSchemaCompileOptions{})
			if err != nil {
				t.Fatalf("%s case %d compile: %v", keyword, i, err)
			}
			accepted, err := compiled.Check(pair[0])
			if err != nil || accepted != want[i] {
				t.Errorf("%s case %d: accepted = %v, error = %v; want %v", keyword, i, accepted, err, want[i])
			}
		}
	}

	compiled, err := goai.CompileJSONSchema([]byte(`{"uniqueItems":true}`), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i, pair := range cases {
		accepted, err := compiled.Check([]any{pair[0], pair[1]})
		if err != nil {
			t.Fatalf("uniqueItems case %d: %v", i, err)
		}
		if accepted != !want[i] {
			t.Errorf("uniqueItems case %d: accepted = %v; want %v", i, accepted, !want[i])
		}
	}
	cyclic := map[string]any{"undefined": undefined}
	cyclic["self"] = cyclic
	if accepted, err := compiled.Check([]any{cyclic}); err != nil || accepted {
		t.Fatalf("cyclic unique item: accepted = %v, error = %v; want false", accepted, err)
	}
}

// Supplemental source-derived control: checks.ts deepEqual first separates
// JavaScript BigInt by primitive equality, so equal *big.Int values compare as
// a value while a BigInt never aliases the JSON/Go number domain.
func TestSchemaEqualityBigIntValues(t *testing.T) {
	oneA := big.NewInt(1)
	oneB := new(big.Int).Set(oneA)
	if !goai.SchemaEqual(oneA, oneB) || !goai.SchemaEqual(oneB, oneA) {
		t.Fatal("equal BigInt values differ")
	}
	if goai.SchemaEqual(oneA, 1) || goai.SchemaEqual(1, oneA) {
		t.Fatal("BigInt and number domains alias")
	}
	if !goai.SchemaEqual(map[string]any{"n": oneA}, map[string]any{"n": oneB}) {
		t.Fatal("nested BigInt equality differs")
	}

	compiled, err := goai.CompileJSONSchema([]byte(`{"uniqueItems":true}`), goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		items []any
		valid bool
	}{
		{"equal BigInt values", []any{oneA, oneB}, false},
		{"BigInt and number remain distinct", []any{oneA, 1}, true},
		{"nested equal BigInts", []any{[]any{oneA}, []any{oneB}}, false},
		{"nested BigInt and number remain distinct", []any{map[string]any{"n": oneA}, map[string]any{"n": 1}}, true},
		{"native-tag text cannot collide", []any{map[string]any{"n": oneA, "u": goai.SchemaUndefined{}}, map[string]any{"n": map[string]any{"$bigint": "1"}, "u": goai.SchemaUndefined{}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			valid, err := compiled.Check(tc.items)
			if err != nil || valid != tc.valid {
				t.Fatalf("Check = %t, %v; want %t", valid, err, tc.valid)
			}
		})
	}
	var deep any = big.NewInt(1)
	for range 258 {
		deep = []any{deep}
	}
	valid, checkErr := compiled.Check([]any{deep})
	if checkErr != nil || valid {
		t.Fatalf("over-depth native unique item: Check = %t, %v; want false", valid, checkErr)
	}

	// The linear native-key pass must retain the existing 1<<20 value-node
	// budget rather than consuming it twice for the same structure.
	large := make([]any, 530000)
	shared := big.NewInt(1)
	for i := range large {
		large[i] = shared
	}
	valid, checkErr = compiled.Check([]any{large})
	if checkErr != nil || !valid {
		t.Fatalf("bounded native unique item: Check = %t, %v; want true", valid, checkErr)
	}
}

func decodeSchemaEqualityJSON(t *testing.T, raw string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

package goai_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Locator: packages/schema/test/coerce-typebox.test.ts, 200 source cases.
// The pinned oracle records TypeBox's symbol-free JSON projection and the
// convertOnly result. Public Go Coerce is TypeBox pass 2 plus the schema
// primitive pass 3 described by the upstream coerce implementation.
func TestSchemaTypeBoxCoercionProjection(t *testing.T) {
	f, err := os.Open("testdata/schema_typebox_coercion_projection.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	mapped, jsOnly, passOnly := 0, 0, 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for scanner.Scan() {
		var row struct {
			Case       string          `json:"case"`
			Occurrence int             `json:"occurrence"`
			Status     string          `json:"status"`
			Reason     string          `json:"reason"`
			Schema     json.RawMessage `json:"schema"`
			Input      json.RawMessage `json:"input"`
			Result     json.RawMessage `json:"sourceResult"`
			Expected   json.RawMessage `json:"expected"`
			Public     json.RawMessage `json:"publicResult"`
			Check      *bool           `json:"check"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("%s/#%d", row.Case, row.Occurrence)
		if row.Status == "partial" {
			if row.Reason == "" {
				t.Fatal(name + ": partial row has no reason")
			}
			if len(row.Public) != 0 {
				passOnly++
				t.Run(name+"/public-pass", func(t *testing.T) {
					checkProjectedCoercion(t, row.Schema, row.Input, row.Public, row.Check)
				})
			} else {
				jsOnly++
				if len(row.Result) == 0 || len(row.Expected) == 0 {
					t.Fatal(name + ": partial JS row lost its source result")
				}
				if !bytes.Contains(append(append([]byte{}, row.Schema...), row.Input...), []byte(`$js`)) &&
					!bytes.Contains(row.Result, []byte(`$js`)) {
					t.Fatal(name + ": unexplained partial row")
				}
			}
			continue
		}
		if row.Status != "mapped" {
			t.Fatal(name + ": invalid disposition")
		}
		mapped++
		t.Run(name, func(t *testing.T) {
			checkProjectedCoercion(t, row.Schema, row.Input, row.Result, row.Check)
			if len(row.Expected) != 0 {
				if !bytes.Equal(canonicalJSON(t, row.Result), canonicalJSON(t, row.Expected)) {
					t.Fatalf("oracle result %s differs from assertion %s", row.Result, row.Expected)
				}
			}
		})
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if mapped != 191 || passOnly != 3 || jsOnly != 35 {
		t.Fatalf("projection disposition = mapped %d, pass-only %d, JS-only %d", mapped, passOnly, jsOnly)
	}
}

// Locator: packages/schema/test/coerce-typebox.test.ts. These rows used an
// ordinary JSON-schema projection but previously skipped public Go execution
// only because their input/result contained JavaScript BigInt, undefined or
// negative zero. The exported Go marker and *big.Int values make that public
// behavior representable without changing the JSON wire syntax.
func TestSchemaTypeBoxNativeScalarProjection(t *testing.T) {
	undefined := goai.SchemaUndefined{}
	coerce := func(t *testing.T, schema string, value any) any {
		t.Helper()
		compiled, err := goai.CompileJSONSchema(json.RawMessage(schema), goai.JSONSchemaCompileOptions{})
		if err != nil {
			t.Fatal(err)
		}
		got, err := compiled.Coerce(value)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	assertSame := func(t *testing.T, got, want any) {
		t.Helper()
		if !goai.SchemaEqual(got, want) {
			t.Fatalf("Coerce = %#v; want %#v", got, want)
		}
	}

	t.Run("container and unknown retain undefined", func(t *testing.T) {
		assertSame(t, coerce(t, `{}`, undefined), undefined)
		assertSame(t, coerce(t, `{"type":"array","items":{}}`, undefined), []any{undefined})
		assertSame(t, coerce(t, `{"type":"object","properties":{"x":{"type":"number"}}}`, map[string]any{"x": undefined}), map[string]any{"x": undefined})
		assertSame(t, coerce(t, `{"type":"object","properties":{"x":{"type":"bigint"}}}`, map[string]any{"x": undefined}), map[string]any{"x": undefined})
	})
	t.Run("array wraps bigint", func(t *testing.T) {
		input := big.NewInt(1)
		got := coerce(t, `{"type":"array","items":{"type":"bigint"}}`, input)
		items, ok := got.([]any)
		item, isBigInt := any(nil), false
		if ok && len(items) == 1 {
			item, isBigInt = items[0].(*big.Int)
		}
		if !isBigInt || item.(*big.Int).Cmp(input) != 0 {
			t.Fatalf("Coerce = %#v; want the bigint value in one item", got)
		}
		assertSame(t, coerce(t, `{"type":"bigint"}`, undefined), big.NewInt(0))
		assertSame(t, coerce(t, `{"type":"array","items":{"type":"bigint"}}`, []any{undefined}), []any{big.NewInt(0)})
	})
	t.Run("type arrays keep scalar pass-three boundaries", func(t *testing.T) {
		assertSame(t, coerce(t, `{"type":["number","boolean"]}`, undefined), undefined)
		assertSame(t, coerce(t, `{"type":["number","boolean"]}`, big.NewInt(1)), big.NewInt(1))
	})
	t.Run("type arrays continue after no bigint pass-three change", func(t *testing.T) {
		assertSame(t, coerce(t, `{"type":["bigint","string"]}`, true), "true")
		assertSame(t, coerce(t, `{"type":["bigint","number"]}`, true), float64(1))
		assertSame(t, coerce(t, `{"type":["bigint","string"]}`, big.NewInt(1)), big.NewInt(1))
	})
	t.Run("boolean", func(t *testing.T) {
		assertSame(t, coerce(t, `{"type":"boolean"}`, big.NewInt(0)), false)
		assertSame(t, coerce(t, `{"type":"boolean"}`, big.NewInt(1)), true)
		input := big.NewInt(2)
		got := coerce(t, `{"type":"boolean"}`, input)
		assertSame(t, got, input)
		assertSame(t, coerce(t, `{"type":"boolean"}`, undefined), false)
	})
	t.Run("signed zero", func(t *testing.T) {
		for _, kind := range []string{"integer", "number"} {
			got := coerce(t, `{"type":"`+kind+`"}`, "-0")
			zero, ok := got.(float64)
			if !ok || zero != 0 || !math.Signbit(zero) {
				t.Fatalf("%s -0 = %#v (%T); want a signed float zero", kind, got, got)
			}
		}
	})
	t.Run("null", func(t *testing.T) {
		assertSame(t, coerce(t, `{"type":"null"}`, big.NewInt(0)), nil)
		input := big.NewInt(1)
		got := coerce(t, `{"type":"null"}`, input)
		assertSame(t, got, input)
		assertSame(t, coerce(t, `{"type":"null"}`, undefined), nil)
	})
	t.Run("number", func(t *testing.T) {
		assertSame(t, coerce(t, `{"type":"number"}`, big.NewInt(0)), float64(0))
		for _, tc := range []struct {
			value string
			want  float64
		}{
			{"9007199254740991", 9007199254740991},
			{"-9007199254740991", -9007199254740991},
		} {
			input, ok := new(big.Int).SetString(tc.value, 10)
			if !ok {
				t.Fatalf("bad bounded bigint %q", tc.value)
			}
			for _, kind := range []string{"integer", "number"} {
				assertSame(t, coerce(t, `{"type":"`+kind+`"}`, input), tc.want)
			}
		}
		for _, text := range []string{"9007199254740992", "-9007199254740992"} {
			input, ok := new(big.Int).SetString(text, 10)
			if !ok {
				t.Fatalf("bad out-of-range bigint %q", text)
			}
			for _, kind := range []string{"integer", "number"} {
				assertSame(t, coerce(t, `{"type":"`+kind+`"}`, input), input)
			}
		}
		input, ok := new(big.Int).SetString("9999999999999999932209486743616279764617084419440640", 10)
		if !ok {
			t.Fatal("bad bigint fixture")
		}
		got := coerce(t, `{"type":"number"}`, input)
		assertSame(t, got, input)
		assertSame(t, coerce(t, `{"type":"number"}`, undefined), float64(0))
	})
	t.Run("string", func(t *testing.T) {
		assertSame(t, coerce(t, `{"type":"string"}`, big.NewInt(12345)), "12345")
		assertSame(t, coerce(t, `{"type":"string"}`, big.NewInt(42)), "42")
		assertSame(t, coerce(t, `{"type":"string"}`, undefined), "")
	})
}

func checkProjectedCoercion(t *testing.T, schema, input, want json.RawMessage, check *bool) {
	t.Helper()
	compiled, err := goai.CompileJSONSchema(schema, goai.JSONSchemaCompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(input, &value); err != nil {
		t.Fatal(err)
	}
	got, err := compiled.Coerce(value)
	if err != nil {
		t.Fatal(err)
	}
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(canonicalJSON(t, gotJSON), canonicalJSON(t, want)) {
		t.Fatalf("Coerce(%s, %s) = %s; want %s", schema, input, gotJSON, want)
	}
	if check != nil {
		valid, err := compiled.Check(got)
		if err != nil || valid != *check {
			t.Fatalf("Check(Coerce(...)) = %t, %v; want %t", valid, err, *check)
		}
	}
}

func canonicalJSON(t *testing.T, raw []byte) []byte {
	t.Helper()
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

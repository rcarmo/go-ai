package goai_test

import (
	"encoding/json"
	"strings"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Locator: packages/schema/test/coerce.test.ts, "member keywords across the
// passes" and the anyOf/oneOf node-candidate cases. Git blob
// b264a442d9105ed53f1a3bb88dfd8a404886da7a; the cases are translation-stable
// JSON schemas and inputs with no host or clock dependency.
func TestSchemaCompiledMemberKeywordsStrictAndCoerced(t *testing.T) {
	for _, tc := range []struct {
		name        string
		schema      json.RawMessage
		input       json.RawMessage
		coerced     json.RawMessage
		diagnostics string
	}{
		{
			name:    "pattern-and-additional-members",
			schema:  json.RawMessage(`{"type":"object","patternProperties":{"^n_":{"type":["integer","null"]}},"additionalProperties":{"type":"string"}}`),
			input:   json.RawMessage(`{"n_a":"5","other":7}`),
			coerced: json.RawMessage(`{"n_a":5,"other":"7"}`),
			diagnostics: `[{"path":"/n_a","keyword":"type","message":"expected integer or null, got string"},` +
				`{"path":"/other","keyword":"type","message":"expected string, got integer"}]`,
		},
		{
			name:        "properties-beside-anyOf",
			schema:      json.RawMessage(`{"type":"object","properties":{"a":{"type":"integer"},"b":{"type":"integer"}},"anyOf":[{"required":["a"]},{"required":["b"]}]}`),
			input:       json.RawMessage(`{"a":"3.5"}`),
			coerced:     json.RawMessage(`{"a":3}`),
			diagnostics: `[{"path":"/a","keyword":"type","message":"expected integer, got string"}]`,
		},
		{
			name:    "anyOf-candidate-after-node-properties",
			schema:  json.RawMessage(`{"type":"object","anyOf":[{"type":"object","properties":{"a":{"type":"array","items":{"type":"integer"}}},"required":["a"]},{"type":"object","properties":{"b":{"type":"boolean"}},"required":["b"]}],"properties":{"c":{"type":"integer"}},"required":["c"]}`),
			input:   json.RawMessage(`{"a":"3","c":"2"}`),
			coerced: json.RawMessage(`{"a":[3],"c":2}`),
			diagnostics: `[{"path":"/c","keyword":"type","message":"expected integer, got string"},` +
				`{"path":"/a","keyword":"type","message":"expected array, got string"}]`,
		},
		{
			name:    "oneOf-candidate-after-node-properties",
			schema:  json.RawMessage(`{"type":"object","oneOf":[{"type":"object","properties":{"a":{"type":"array","items":{"type":"integer"}}},"required":["a"]},{"type":"object","properties":{"b":{"type":"boolean"}},"required":["b"]}],"properties":{"c":{"type":"integer"}},"required":["c"]}`),
			input:   json.RawMessage(`{"a":"3","c":"2"}`),
			coerced: json.RawMessage(`{"a":[3],"c":2}`),
			diagnostics: `[{"path":"/c","keyword":"type","message":"expected integer, got string"},` +
				`{"path":"/a","keyword":"type","message":"expected array, got string"}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compiled, err := goai.CompileJSONSchema(tc.schema, goai.JSONSchemaCompileOptions{})
			if err != nil {
				t.Fatal(err)
			}

			var input, want any
			if err := json.Unmarshal(tc.input, &input); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(tc.coerced, &want); err != nil {
				t.Fatal(err)
			}
			before, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}

			ok, err := compiled.Check(input)
			if err != nil || ok {
				t.Fatalf("strict check = %t, %v; want false", ok, err)
			}
			issues, err := compiled.Explain(input)
			if err != nil {
				t.Fatal(err)
			}
			assertSchemaMemberDiagnostics(t, issues, tc.diagnostics)

			got, err := compiled.Coerce(input)
			if err != nil {
				t.Fatal(err)
			}
			gotJSON, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			wantJSON, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("coerced = %s; want %s", gotJSON, wantJSON)
			}
			parsed, parseIssues, err := compiled.Parse(input)
			if err != nil {
				t.Fatal(err)
			}
			parsedJSON, err := json.Marshal(parsed)
			if err != nil {
				t.Fatal(err)
			}
			if string(parsedJSON) != string(wantJSON) {
				t.Fatalf("parsed = %s; want %s", parsedJSON, wantJSON)
			}
			assertSchemaMemberDiagnostics(t, parseIssues, `[]`)

			ok, err = compiled.Check(got)
			if err != nil || !ok {
				t.Fatalf("coerced check = %t, %v; want true", ok, err)
			}
			issues, err = compiled.Explain(got)
			if err != nil {
				t.Fatal(err)
			}
			assertSchemaMemberDiagnostics(t, issues, `[]`)

			after, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatalf("coerce mutated input: before %s, after %s", before, after)
			}
		})
	}
}

// coerce.test.ts:459–486, through only the exported compiled API. These are
// the member/tuple cases adjacent to the four strict/coerced comparisons above.
func TestSchemaCompiledRemainingMemberKeywords(t *testing.T) {
	for _, tc := range []struct {
		name   string
		schema json.RawMessage
		input  json.RawMessage
		want   string
	}{
		{
			name:   "declared-optional-null",
			schema: json.RawMessage(`{"type":"object","properties":{"entry":{"type":"object","properties":{"n":{"type":"integer","minimum":1}}}}}`),
			input:  json.RawMessage(`{"entry":{"n":null}}`),
			want:   `{"entry":{}}`,
		},
		{
			name:   "additional-optional-null",
			schema: json.RawMessage(`{"type":"object","additionalProperties":{"type":"object","properties":{"n":{"type":"integer","minimum":1}}}}`),
			input:  json.RawMessage(`{"entry":{"n":null}}`),
			want:   `{"entry":{}}`,
		},
		{
			name:   "pattern-optional-null",
			schema: json.RawMessage(`{"type":"object","patternProperties":{"^entry$":{"type":"object","properties":{"n":{"type":"integer","minimum":1}}}},"additionalProperties":false}`),
			input:  json.RawMessage(`{"entry":{"n":null}}`),
			want:   `{"entry":{}}`,
		},
		{
			name:   "pattern-and-additional-null-remain-present",
			schema: json.RawMessage(`{"type":"object","additionalProperties":{"type":["integer","null"]}}`),
			input:  json.RawMessage(`{"n":null}`),
			want:   `{"n":null}`,
		},
		{
			name:   "array-optional-null-item",
			schema: json.RawMessage(`{"type":"array","items":{"type":"object","properties":{"n":{"type":"integer"}}}}`),
			input:  json.RawMessage(`[{"n":null}]`),
			want:   `[{}]`,
		},
		{
			name:   "tuple-optional-null-item",
			schema: json.RawMessage(`{"type":"array","prefixItems":[{"type":"object","properties":{"n":{"type":"integer"}}}],"items":false}`),
			input:  json.RawMessage(`[{"n":null}]`),
			want:   `[{}]`,
		},
		{
			name:   "tuple-item-primitive-coercion",
			schema: json.RawMessage(`{"type":"array","prefixItems":[{"type":["integer","null"]},{"type":["boolean","null"]}]}`),
			input:  json.RawMessage(`["5","true"]`),
			want:   `[5,true]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compiled, err := goai.CompileJSONSchema(tc.schema, goai.JSONSchemaCompileOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var input any
			if err := json.Unmarshal(tc.input, &input); err != nil {
				t.Fatal(err)
			}
			before, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			value, issues, err := compiled.Parse(input)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tc.want {
				t.Fatalf("parsed = %s; want %s", encoded, tc.want)
			}
			assertSchemaMemberDiagnostics(t, issues, `[]`)
			after, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Fatalf("parse mutated input: before %s, after %s", before, after)
			}
		})
	}
}

func assertSchemaMemberDiagnostics(t *testing.T, got any, want string) {
	t.Helper()
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(got); err != nil {
		t.Fatal(err)
	}
	if text := strings.TrimSuffix(encoded.String(), "\n"); text != want {
		t.Fatalf("diagnostics = %s; want %s", text, want)
	}
}

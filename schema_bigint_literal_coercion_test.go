package goai_test

import (
	"math/big"
	"testing"

	goai "github.com/rcarmo/go-ai"
)

// Locator: coerce-typebox.test.ts LiteralBigInt. CompileSchema preserves the
// native TypeBox schema projection, including a BigInt const, without
// inventing a JSON wire literal.
func TestSchemaPublicBigIntLiteralCoercion(t *testing.T) {
	cases := []struct {
		name    string
		literal int64
		input   any
		want    any
	}{
		{"unchanged bigint", 100, big.NewInt(100), big.NewInt(100)},
		{"number", 100, 100, big.NewInt(100)},
		{"true string", 1, "true", big.NewInt(1)},
		{"false string", 0, "false", big.NewInt(0)},
		{"numeric string", 1, "1", big.NewInt(1)},
		{"zero string", 0, "0", big.NewInt(0)},
		{"nonmember stays", 100, "2", "2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			schema := goai.BigInt(goai.SchemaOptions{"const": big.NewInt(tc.literal)})
			compiled, err := goai.CompileSchema(schema, goai.JSONSchemaCompileOptions{})
			if err != nil {
				t.Fatal(err)
			}
			got, err := compiled.Coerce(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			if !goai.SchemaEqual(got, tc.want) {
				t.Fatalf("Coerce(%#v) = %#v; want %#v", tc.input, got, tc.want)
			}
		})
	}
}

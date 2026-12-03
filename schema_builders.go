package goai

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
)

// Schema is the public in-memory JSON Schema object accepted by CompileSchema.
// Builder-created schemas are ordinary string-keyed data; the Go type carries
// no TypeScript brand or runtime metadata.
type Schema map[string]any

// SchemaOptions are copied after a builder's structural keywords, matching
// the upstream builders' annotation spread. The annotations describe the
// schema and do not insert values during validation.
type SchemaOptions map[string]any

// SchemaProperty preserves the declaration order of an object property. That
// order is observable in required-member diagnostics and in JSON Schema output.
type SchemaProperty struct {
	Name     string
	Schema   Schema
	Optional bool
}

// Prop declares a required object property.
func Prop(name string, schema Schema) SchemaProperty {
	return SchemaProperty{Name: name, Schema: schema}
}

// Opt declares an optional object property. In TypeScript this is Optional<S>;
// Go keeps the required/optional distinction in SchemaProperty instead.
func Opt(name string, schema Schema) SchemaProperty {
	return SchemaProperty{Name: name, Schema: schema, Optional: true}
}

func schemaWithOptions(schema Schema, options []SchemaOptions) Schema {
	for _, annotation := range options {
		for key, value := range annotation {
			schema[key] = value
		}
	}
	return schema
}

// Str builds a string schema with annotations and optional bounds.
func Str(options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"type": "string"}, options)
}

// Num builds a number schema.
func Num(options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"type": "number"}, options)
}

// Int builds an integer schema.
func Int(options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"type": "integer"}, options)
}

// BigInt builds a native bigint schema. Its non-JSON values are supported only
// through CompileSchema and explicit in-memory values, never the raw JSON path.
func BigInt(options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"type": "bigint"}, options)
}

// Bool builds a boolean schema.
func Bool(options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"type": "boolean"}, options)
}

// Nul builds a null schema.
func Nul(options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"type": "null"}, options)
}

// Unknown builds an unconstrained annotated schema.
func Unknown(options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{}, options)
}

// Lit builds an exact-value schema.
func Lit(value any, options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"const": value}, options)
}

// OneOf builds an enum schema from the given values.
func OneOf(values []any, options ...SchemaOptions) Schema {
	out := make([]any, len(values))
	copy(out, values)
	return schemaWithOptions(Schema{"enum": out}, options)
}

// Union builds an anyOf schema.
func Union(schemas []Schema, options ...SchemaOptions) Schema {
	branches := make([]any, len(schemas))
	for i, schema := range schemas {
		branches[i] = schema
	}
	return schemaWithOptions(Schema{"anyOf": branches}, options)
}

// Nullable accepts a schema's values or null.
func Nullable(schema Schema, options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"anyOf": []any{schema, Schema{"type": "null"}}}, options)
}

// Arr builds an array schema for items.
func Arr(items Schema, options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"type": "array", "items": items}, options)
}

// Tuple builds a fixed-length array schema.
func Tuple(items []Schema, options ...SchemaOptions) Schema {
	prefix := make([]any, len(items))
	for i, item := range items {
		prefix[i] = item
	}
	return schemaWithOptions(Schema{
		"type":        "array",
		"prefixItems": prefix,
		"items":       false,
		"minItems":    len(items),
	}, options)
}

// Map builds an object whose string-keyed values match value.
func Map(value Schema, options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"type": "object", "additionalProperties": value}, options)
}

// Bytes builds an explicit in-memory bytes schema.
func Bytes(options ...SchemaOptions) Schema {
	return schemaWithOptions(Schema{"type": "bytes"}, options)
}

// Unsafe returns an existing schema object unchanged. It carries no runtime
// type assertion; callers are responsible for any type relation represented by
// the schema.
func Unsafe(schema ...Schema) Schema {
	if len(schema) == 0 {
		return Schema{}
	}
	return schema[0]
}

// Recursive builds a self-referencing schema with id as its root $id and
// reference target.
func Recursive(id string, build func(Schema) Schema) Schema {
	built := build(Schema{"$ref": id})
	out := make(Schema, len(built)+1)
	for key, value := range built {
		out[key] = value
	}
	out["$id"] = id
	return out
}

// Obj builds a closed object in declaration order. An open:true option omits
// additionalProperties, as the upstream builder does.
func Obj(properties []SchemaProperty, options ...SchemaOptions) Schema {
	props := make(map[string]any, len(properties))
	required := make([]any, 0, len(properties))
	for _, property := range properties {
		props[property.Name] = property.Schema
		if !property.Optional {
			required = append(required, property.Name)
		}
	}
	out := Schema{"type": "object", "properties": props}
	if len(required) != 0 {
		out["required"] = required
	}
	open := false
	for _, annotation := range options {
		if value, ok := annotation["open"].(bool); ok {
			open = value
		}
	}
	if !open {
		out["additionalProperties"] = false
	}
	for _, annotation := range options {
		for key, value := range annotation {
			if key != "open" {
				out[key] = value
			}
		}
	}
	return out
}

// CompileSchema prepares an in-memory builder schema without a JSON round
// trip. It preserves explicit *big.Int schema values while still registering
// resources and applying the same preflight and validation options as
// CompileJSONSchema.
func CompileSchema(schema map[string]any, options JSONSchemaCompileOptions) (*CompiledJSONSchema, error) {
	var drafts []JSONSchemaReferenceDraft
	if options.Draft != "" {
		drafts = []JSONSchemaReferenceDraft{options.Draft}
	}
	nodes := 0
	cloned, err := cloneSchemaObject(schema, nil, 0, &nodes)
	if err != nil {
		return nil, err
	}
	root, ok := cloned.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("schema must be an object")
	}
	v, err := newToolSchemaResourceValidator(root, nil, options.Resources, drafts)
	if err != nil {
		return nil, err
	}
	v.formatPolicy = configuredSchemaFormats(options.AssertFormats)
	if err := v.preflightSchemaReferences(root, options.RejectUnresolvedRefs); err != nil {
		return nil, err
	}
	return &CompiledJSONSchema{schema: root, prepared: v}, nil
}

func schemaSafeJSONNumber(value int64) bool {
	return value >= -9007199254740991 && value <= 9007199254740991
}

type schemaCloneVisit struct {
	typ    reflect.Type
	ptr    uintptr
	length int
}

func cloneSchemaObject(value any, active map[schemaCloneVisit]bool, depth int, nodes *int) (any, error) {
	*nodes++
	if depth > 256 || *nodes > 1<<20 {
		return nil, fmt.Errorf("schema clone work limit")
	}
	visit := func(value reflect.Value) (func(), error) {
		if !value.IsValid() || (value.Kind() != reflect.Map && value.Kind() != reflect.Slice) || value.Len() == 0 {
			return nil, nil
		}
		key := schemaCloneVisit{typ: value.Type(), ptr: value.Pointer(), length: value.Len()}
		if active == nil {
			active = make(map[schemaCloneVisit]bool)
		}
		if active[key] {
			return nil, fmt.Errorf("cyclic schema object")
		}
		active[key] = true
		return func() { delete(active, key) }, nil
	}
	switch value := value.(type) {
	case Schema:
		leave, err := visit(reflect.ValueOf(value))
		if err != nil {
			return nil, err
		}
		if leave != nil {
			defer leave()
		}
		if len(value) > 1<<20-*nodes {
			return nil, fmt.Errorf("schema clone work limit")
		}
		out := make(map[string]any, len(value))
		for key, child := range value {
			copy, err := cloneSchemaObject(child, active, depth+1, nodes)
			if err != nil {
				return nil, err
			}
			out[key] = copy
		}
		return out, nil
	case map[string]any:
		leave, err := visit(reflect.ValueOf(value))
		if err != nil {
			return nil, err
		}
		if leave != nil {
			defer leave()
		}
		if len(value) > 1<<20-*nodes {
			return nil, fmt.Errorf("schema clone work limit")
		}
		out := make(map[string]any, len(value))
		for key, child := range value {
			copy, err := cloneSchemaObject(child, active, depth+1, nodes)
			if err != nil {
				return nil, err
			}
			out[key] = copy
		}
		return out, nil
	case []any:
		leave, err := visit(reflect.ValueOf(value))
		if err != nil {
			return nil, err
		}
		if leave != nil {
			defer leave()
		}
		if len(value) > 1<<20-*nodes {
			return nil, fmt.Errorf("schema clone work limit")
		}
		out := make([]any, len(value))
		for i, child := range value {
			copy, err := cloneSchemaObject(child, active, depth+1, nodes)
			if err != nil {
				return nil, err
			}
			out[i] = copy
		}
		return out, nil
	case *big.Int:
		if value == nil {
			return nil, fmt.Errorf("nil bigint schema literal")
		}
		return new(big.Int).Set(value), nil
	case nil, bool, string:
		return value, nil
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("non-finite schema number")
		}
		return value, nil
	case int:
		if !schemaSafeJSONNumber(int64(value)) {
			return nil, fmt.Errorf("schema integer %d is outside JavaScript's exact number range", value)
		}
		return float64(value), nil
	case int64:
		if !schemaSafeJSONNumber(value) {
			return nil, fmt.Errorf("schema integer %d is outside JavaScript's exact number range", value)
		}
		return float64(value), nil
	case json.Number:
		parsed, err := value.Float64()
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || !SchemaEqual(value, parsed) {
			return nil, fmt.Errorf("schema number %q is outside JavaScript's exact number range", value)
		}
		return parsed, nil
	default:
		return nil, fmt.Errorf("unsupported schema value %T", value)
	}
}

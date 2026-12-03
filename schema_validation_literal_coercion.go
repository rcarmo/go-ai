package goai

import "math/big"

func convertSchemaLiteral(literal, value interface{}, allowNative bool) (interface{}, bool) {
	if SchemaEqual(literal, value) {
		return value, false
	}
	kind := ""
	switch literal.(type) {
	case string:
		kind = "string"
	case bool:
		kind = "boolean"
	case *big.Int:
		if !allowNative {
			return value, false
		}
		candidate := coerceSchemaBigInt(value)
		if SchemaEqual(candidate, literal) {
			return candidate, true
		}
		return value, false
	case float64:
		kind = "number"
	default:
		return value, false
	}
	candidate, err := convertJSONSchemaPrimitive(value, kind)
	if err == nil && SchemaEqual(candidate, literal) {
		return candidate, true
	}
	return value, false
}

// Pass 3 follows the complete TypeBox-style pass, not individual union
// candidates. It deliberately does not follow $ref (coerce.ts at c9f4c7b9).
func (v *toolSchemaValidator) coerceValidationTypes(value interface{}, schema map[string]interface{}) interface{} {
	if branches, ok := schemaList(schema["allOf"]); ok {
		for _, branch := range branches {
			value = v.coerceValidationTypes(value, branch)
		}
	}
	for _, keyword := range []string{"anyOf", "oneOf"} {
		if branches, ok := schemaList(schema[keyword]); ok {
			matched := false
			for _, branch := range branches {
				if v.schemaAcceptsValue(value, branch) {
					matched = true
					break
				}
			}
			if !matched {
				for _, branch := range branches {
					candidate := v.coerceValidationTypes(value, branch)
					if v.schemaAcceptsValue(candidate, branch) {
						value = candidate
						break
					}
				}
			}
		}
	}
	types := schemaTypes(schema["type"])
	if !(len(types) > 1 && anyMatchesJSONSchemaType(value, types)) {
		for _, kind := range types {
			if matchesJSONSchemaType(value, kind) {
				continue
			}
			candidate, err := coerceJSONSchemaType(value, kind)
			if err == nil {
				value = candidate
				break
			}
		}
	}
	for _, kind := range types {
		switch kind {
		case "object":
			if object, ok := value.(map[string]interface{}); ok && object != nil {
				out := object
				owned := false
				members := v.membersFor(schema)
				for key, original := range object {
					current := original
					members.each(key, func(raw interface{}) bool {
						if child, ok := raw.(map[string]interface{}); ok {
							current = v.coerceValidationTypes(current, child)
						}
						return true
					})
					if !schemaSameValue(current, original) {
						if !owned {
							out = cloneSchemaStringMap(object)
							owned = true
						}
						out[key] = current
					}
				}
				return out
			}
		case "array":
			if array, ok := value.([]interface{}); ok {
				out := array
				owned := false
				for i, original := range array {
					current := original
					if child := coercionItemSchema(schema, i); child != nil {
						current = v.coerceValidationTypes(current, child)
					}
					if !schemaSameValue(current, original) {
						if !owned {
							out = append([]interface{}(nil), array...)
							owned = true
						}
						out[i] = current
					}
				}
				return out
			}
		}
	}
	return value
}

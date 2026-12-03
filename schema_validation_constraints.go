package goai

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// Constraints participate in membership as well as diagnostics: union selection
// must not regard a branch with failed bounds as a match.
func (v *toolSchemaValidator) constraintIssue(value interface{}, schema map[string]interface{}, path string, active map[toolSchemaMemoKey]bool, includeLogic bool) *toolSchemaIssue {
	fail := func(keyword, message string) *toolSchemaIssue { return &toolSchemaIssue{path, keyword, message} }
	if text, ok := schemaStringValue(value); ok {
		for _, bound := range []struct {
			key, description string
			below            bool
		}{{"minLength", "at least", true}, {"maxLength", "at most", false}} {
			if n, ok := schema[bound.key].(float64); ok && (bound.below && float64(schemaStringLength(value, text)) < n || !bound.below && float64(schemaStringLength(value, text)) > n) {
				return fail(bound.key, "expected "+bound.description+" "+schemaFloatString(n)+" characters")
			}
		}
	}
	if data, ok := value.([]byte); ok {
		// Bytes use the declared length bounds only when bytes is the sole
		// type. A bytes alternative in a type list only checks the type.
		if types := schemaTypes(schema["type"]); len(types) == 1 && types[0] == "bytes" {
			length := float64(len(data))
			if min, ok := schema["minLength"].(float64); ok && length < min {
				return fail("minLength", "expected at least "+schemaFloatString(min)+" bytes")
			}
			if max, ok := schema["maxLength"].(float64); ok && length > max {
				return fail("maxLength", "expected at most "+schemaFloatString(max)+" bytes")
			}
		}
	}
	if divisor, ok := schema["multipleOf"]; ok && schemaNumericBound(divisor) && (matchesJSONSchemaType(value, "number") || matchesJSONSchemaType(value, "bigint")) && !schemaNumberMultipleBound(value, divisor) {
		return fail("multipleOf", "expected a multiple of "+schemaNumericBoundString(divisor))
	}
	if object, ok := value.(map[string]interface{}); ok {
		if names, exists := schema["propertyNames"]; exists {
			for _, key := range sortedSchemaKeys(object) {
				if !v.acceptsRaw(key, names) {
					return &toolSchemaIssue{schemaIssuePath(path, key), "propertyNames", "invalid property name"}
				}
			}
		}
		for _, b := range []struct {
			key, description string
			below            bool
		}{{"minProperties", "at least", true}, {"maxProperties", "at most", false}} {
			if n, ok := schema[b.key].(float64); ok && (b.below && float64(len(object)) < n || !b.below && float64(len(object)) > n) {
				return fail(b.key, "expected "+b.description+" "+schemaFloatString(n)+" properties")
			}
		}
		// Legacy dependencies override dependentRequired for a duplicate key.
		dependencies := map[string]interface{}{}
		for _, keyword := range []string{"dependentRequired", "dependencies"} {
			if entries, ok := schema[keyword].(map[string]interface{}); ok {
				for key, entry := range entries {
					dependencies[key] = entry
				}
			}
		}
		for _, key := range sortedSchemaKeys(dependencies) {
			if _, present := object[key]; !present {
				continue
			}
			raw := dependencies[key]
			if required, ok := raw.([]interface{}); ok {
				for _, item := range required {
					if name, ok := item.(string); ok {
						if _, present := object[name]; !present {
							return &toolSchemaIssue{schemaIssuePath(path, name), "dependentRequired", "required when " + key + " is present"}
						}
					}
				}
			} else if !v.acceptsRaw(value, raw) {
				return v.rawIssue(value, raw, path, active)
			}
		}
		if entries, ok := schema["dependentSchemas"].(map[string]interface{}); ok {
			for _, key := range sortedSchemaKeys(entries) {
				if _, present := object[key]; present && !v.acceptsRaw(value, entries[key]) {
					return v.rawIssue(value, entries[key], path, active)
				}
			}
		}
	}
	if array, ok := value.([]interface{}); ok {
		for _, b := range []struct {
			key, description string
			below            bool
		}{{"minItems", "at least", true}, {"maxItems", "at most", false}} {
			if n, ok := schema[b.key].(float64); ok && (b.below && float64(len(array)) < n || !b.below && float64(len(array)) > n) {
				return fail(b.key, "expected "+b.description+" "+schemaFloatString(n)+" items")
			}
		}
		if unique, _ := schema["uniqueItems"].(bool); unique && !schemaUniqueItems(array) {
			return fail("uniqueItems", "expected unique items")
		}
		if contains, present := schema["contains"]; present {
			min, max := 1.0, math.Inf(1)
			if n, ok := schema["minContains"].(float64); ok {
				min = n
			}
			if n, ok := schema["maxContains"].(float64); ok {
				max = n
			}
			matches := 0
			for _, item := range array {
				if v.acceptsRaw(item, contains) {
					matches++
				}
			}
			if float64(matches) < min || float64(matches) > max {
				noun := "items"
				if min == 1 {
					noun = "item"
				}
				if math.IsInf(max, 1) {
					return fail("contains", "expected at least "+schemaFloatString(min)+" matching "+noun)
				}
				if min == 0 {
					noun := "items"
					if max == 1 {
						noun = "item"
					}
					return fail("contains", "expected at most "+schemaFloatString(max)+" matching "+noun)
				}
				return fail("contains", "expected between "+schemaFloatString(min)+" and "+schemaFloatString(max)+" matching items")
			}
		}
	}
	if !includeLogic {
		return nil
	}
	if negated, present := schema["not"]; present && v.acceptsRaw(value, negated) {
		return fail("not", "must not match the schema in not")
	}
	if branch, present := v.schemaConditionalBranch(value, schema); present && !v.acceptsRaw(value, branch) {
		return v.rawIssue(value, branch, path, active)
	}
	return nil
}

func (v *toolSchemaValidator) schemaConditionalBranch(value interface{}, schema map[string]interface{}) (interface{}, bool) {
	condition, present := schema["if"]
	if !present {
		return nil, false
	}
	key := "else"
	if v.acceptsRaw(value, condition) {
		key = "then"
	}
	branch, present := schema[key]
	return branch, present
}

func (v *toolSchemaValidator) rawIssue(value, raw interface{}, path string, active map[toolSchemaMemoKey]bool) *toolSchemaIssue {
	if no, ok := raw.(bool); ok && !no {
		return &toolSchemaIssue{path, "false", "no value is allowed here"}
	}
	if child, ok := raw.(map[string]interface{}); ok {
		return v.issue(value, child, path, active)
	}
	return &toolSchemaIssue{path, "schema", "value does not match schema"}
}

func validationItemRaw(schema map[string]interface{}, index int) interface{} {
	if prefix, tuple := validationTupleItems(schema); tuple {
		if index < len(prefix) {
			return prefix[index]
		}
		if _, legacy := schema["items"].([]interface{}); legacy {
			return schema["additionalItems"]
		}
	}
	return schema["items"]
}

func schemaNumberMultipleBound(value any, divisor any) bool {
	if divisor, ok := divisor.(float64); ok {
		return schemaNumberMultiple(value, divisor)
	}
	number, numberOK := schemaNumericRat(value)
	limit, limitOK := schemaNumericRat(divisor)
	if !numberOK || !limitOK || limit.Sign() == 0 {
		return false
	}
	_, valueBigInt := value.(*big.Int)
	_, divisorBigInt := divisor.(*big.Int)
	if (valueBigInt || divisorBigInt) && (!number.IsInt() || !limit.IsInt()) {
		return false
	}
	return new(big.Rat).Quo(number, limit).IsInt()
}

func schemaNumberMultiple(value interface{}, divisor float64) bool {
	if divisor == 0 || math.IsNaN(divisor) || math.IsInf(divisor, 0) {
		return false
	}
	if n, ok := value.(*big.Int); ok {
		var integer, remainder big.Int
		if _, accuracy := big.NewFloat(divisor).Int(&integer); n == nil || accuracy != big.Exact {
			return false
		}
		return remainder.Rem(n, &integer).Sign() == 0
	}
	text, ok := schemaLiteralNumber(value)
	if !ok {
		return false
	}
	// Bound exponent expansion for native exact decimal extensions too.
	n, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(n, 0) || n == 0 && text != "0" {
		return false
	}
	q := n / divisor
	_, sourceNumber := value.(float64)
	if sourceNumber {
		if math.IsInf(q, 0) {
			return math.Mod(n, divisor) == 0
		}
		if q == math.Trunc(q) {
			return true
		}
	}
	a, ok := new(big.Rat).SetString(text)
	if !ok {
		return false
	}
	b, ok := new(big.Rat).SetString(schemaFloatString(divisor))
	if !ok || b.Sign() == 0 {
		return false
	}
	return new(big.Rat).Quo(a, b).IsInt()
}

// Canonical exact numeric spellings make 1 and 1.0 equal without conflating
// numbers and strings. Encoding/json sorts object keys. Hash-map membership
// avoids quadratic comparison work for large arrays. Explicit undefined and
// *big.Int values cannot use JSON equality without losing their type, so those
// structural classes use type-aware native keys below.
func schemaUniqueItems(items []interface{}) bool {
	seen := make(map[string]bool, len(items))
	active := make(map[toolSchemaValueKey]bool)
	nodes := 0
	hasNative := false
	var canonical func(interface{}, int) (interface{}, error)
	canonical = func(value interface{}, depth int) (interface{}, error) {
		nodes++
		if depth > 256 || nodes > 1<<20 {
			return nil, fmt.Errorf("unique item work limit")
		}
		if key, ok := toolSchemaKey(nil, value); ok {
			if key.value.ptr != 0 {
				if active[key.value] {
					return nil, fmt.Errorf("cyclic unique item")
				}
				active[key.value] = true
				defer delete(active, key.value)
			}
		}
		if number, ok := schemaLiteralNumber(value); ok {
			return json.Number(number), nil
		}
		switch value := value.(type) {
		case map[string]interface{}:
			out := make(map[string]interface{}, len(value))
			for key, item := range value {
				x, err := canonical(item, depth+1)
				if err != nil {
					return nil, err
				}
				out[key] = x
			}
			return out, nil
		case []interface{}:
			out := make([]interface{}, len(value))
			for i, item := range value {
				x, err := canonical(item, depth+1)
				if err != nil {
					return nil, err
				}
				out[i] = x
			}
			return out, nil
		case nil, string, bool:
			return value, nil
		case SchemaUndefined:
			hasNative = true
			return nil, nil
		case *big.Int:
			if value == nil {
				return nil, fmt.Errorf("nil bigint unique item")
			}
			hasNative = true
			return nil, nil
		default:
			return nil, fmt.Errorf("non-JSON unique item")
		}
	}
	for _, item := range items {
		nodes++
		if nodes > 1<<20 {
			return false
		}
		var key string
		// Scalars need no detached tree or JSON encoder. Preserve exact numeric
		// equality and keep the number/string domains distinct.
		switch value := item.(type) {
		case int:
			key = "n:" + strconv.Itoa(value)
		case int64:
			key = "n:" + strconv.FormatInt(value, 10)
		case float64:
			if math.IsInf(value, 0) || math.IsNaN(value) {
				return false
			}
			key = "n:" + schemaFloatString(value)
		case json.Number:
			number, ok := schemaLiteralNumber(value)
			if !ok {
				return false
			}
			key = "n:" + number
		case *big.Int:
			if value == nil {
				return false
			}
			key = "z:" + value.String()
		case string:
			key = "s:" + value
		case bool:
			key = "b:" + strconv.FormatBool(value)
		case nil:
			key = "null"
		default:
			hasNative = false
			value, err := canonical(item, 0)
			if err != nil {
				return false
			}
			if hasNative {
				// The type-aware key is a second linear pass. Give it its own
				// budget so it does not halve the existing accepted value-node
				// limit of the first canonical traversal.
				var native strings.Builder
				active := make(map[toolSchemaValueKey]bool)
				nativeNodes := 0
				if err := writeSchemaUniqueNativeKey(&native, item, 0, &nativeNodes, active); err != nil {
					return false
				}
				key = "x:" + native.String()
				if seen[key] {
					return false
				}
				seen[key] = true
				continue
			}
			data, err := json.Marshal(value)
			if err != nil {
				return false
			}
			key = "j:" + string(data)
		}
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// Native undefined and *big.Int values need a type-aware structural key that a
// plain JSON object cannot collide with. Length-delimited tokens keep the walk
// linear and bounded; object member order is sorted just like JSON encoding.
func writeSchemaUniqueNativeKey(out *strings.Builder, value any, depth int, nodes *int, active map[toolSchemaValueKey]bool) error {
	*nodes++
	if depth > 256 || *nodes > 1<<20 {
		return fmt.Errorf("unique item work limit")
	}
	if key, ok := toolSchemaKey(nil, value); ok && key.value.ptr != 0 {
		if active[key.value] {
			return fmt.Errorf("cyclic unique item")
		}
		active[key.value] = true
		defer delete(active, key.value)
	}
	writePart := func(token string) {
		out.WriteString(strconv.Itoa(len(token)))
		out.WriteByte(':')
		out.WriteString(token)
	}
	switch value := value.(type) {
	case nil:
		out.WriteByte('0')
	case bool:
		if value {
			out.WriteString("b1")
		} else {
			out.WriteString("b0")
		}
	case string:
		out.WriteByte('s')
		writePart(value)
	case int:
		out.WriteByte('n')
		writePart(strconv.Itoa(value))
	case int64:
		out.WriteByte('n')
		writePart(strconv.FormatInt(value, 10))
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("non-finite unique item")
		}
		out.WriteByte('n')
		writePart(schemaFloatString(value))
	case json.Number:
		number, ok := schemaLiteralNumber(value)
		if !ok {
			return fmt.Errorf("invalid decimal unique item")
		}
		out.WriteByte('n')
		writePart(number)
	case *big.Int:
		if value == nil {
			return fmt.Errorf("nil bigint unique item")
		}
		out.WriteByte('z')
		writePart(value.String())
	case SchemaUndefined:
		out.WriteByte('u')
	case []any:
		out.WriteByte('a')
		out.WriteString(strconv.Itoa(len(value)))
		out.WriteByte('[')
		for _, child := range value {
			if err := writeSchemaUniqueNativeKey(out, child, depth+1, nodes, active); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out.WriteByte('o')
		out.WriteString(strconv.Itoa(len(keys)))
		out.WriteByte('{')
		for _, key := range keys {
			writePart(key)
			if err := writeSchemaUniqueNativeKey(out, value[key], depth+1, nodes, active); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	default:
		return fmt.Errorf("non-JSON native unique item %T", value)
	}
	return nil
}

// Collect the property annotations of successful in-place applicators. A local
// visited set cuts recursive references without confusing independent values.

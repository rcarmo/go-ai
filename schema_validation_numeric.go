package goai

import (
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Conversion and the legacy tool path keep their existing numeric rules.
// A standalone check or parse validation uses the strict source type domain.
func (v *toolSchemaValidator) useStandaloneNumericTypes() {
	if !v.strictNumbers {
		v.strictNumbers = true
		// Parse can have memoized reference matches during coercion.
		clear(v.checked)
	}
}

func (v *toolSchemaValidator) matchesDeclaredTypes(value any, types []string) bool {
	return v.rejectedNumberName(value) == "" && anyMatchesJSONSchemaType(value, types)
}

func (v *toolSchemaValidator) rejectedNumberName(value any) string {
	if v.strictNumbers {
		if n, ok := value.(float64); ok {
			switch {
			case math.IsNaN(n):
				return "NaN"
			case math.IsInf(n, 1):
				return "Infinity"
			case math.IsInf(n, -1):
				return "-Infinity"
			}
		}
	}
	return ""
}

// Numeric keywords constrain numbers even without a type declaration. Keep
// these checks out of conversion: a converted value can fail this branch's
// bounds but satisfy another branch of the enclosing union.
func schemaNumericBoundsReason(value interface{}, schema map[string]interface{}) string {
	_, reason := schemaNumericBoundFailure(value, schema)
	return reason
}

func schemaNumericBoundFailure(value interface{}, schema map[string]interface{}) (keyword, message string) {
	if !matchesJSONSchemaType(value, "number") && !matchesJSONSchemaType(value, "bigint") {
		return "", ""
	}
	for _, keyword := range []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum"} {
		bound, ok := schema[keyword]
		if !ok || !schemaNumericBound(bound) {
			continue // Upstream ignores boolean draft-04 exclusive bounds.
		}
		comparison, finite := compareSchemaNumberBound(value, bound)
		if !finite {
			return keyword, "expected number"
		}
		operator := ""
		switch {
		case keyword == "minimum" && comparison < 0:
			operator = ">="
		case keyword == "maximum" && comparison > 0:
			operator = "<="
		case keyword == "exclusiveMinimum" && comparison <= 0:
			operator = ">"
		case keyword == "exclusiveMaximum" && comparison >= 0:
			operator = "<"
		}
		if operator != "" {
			return keyword, "expected " + operator + " " + schemaNumericBoundString(bound)
		}
	}
	return "", ""
}

func schemaNumericBound(value any) bool {
	switch value.(type) {
	case float64, int, int64, json.Number, *big.Int:
		return true
	default:
		return false
	}
}

func schemaNumericBoundString(bound any) string {
	switch bound := bound.(type) {
	case *big.Int:
		if bound != nil {
			return bound.String()
		}
	case int:
		return strconv.Itoa(bound)
	case int64:
		return strconv.FormatInt(bound, 10)
	case json.Number:
		if text, err := schemaDecimalString(bound); err == nil {
			return text
		}
	case float64:
		return SafeJSONStringify(bound)
	}
	return "invalid"
}

func compareSchemaNumberBound(value any, bound any) (int, bool) {
	switch bound := bound.(type) {
	case float64:
		return compareSchemaNumber(value, bound)
	case int:
		return compareSchemaNativeBound(value, int64(bound))
	case int64:
		return compareSchemaNativeBound(value, bound)
	case json.Number:
		return compareSchemaNativeBound(value, bound)
	case *big.Int:
		if bound == nil {
			return 0, false
		}
		return compareSchemaNativeBound(value, bound)
	default:
		return 0, false
	}
}

func compareSchemaNativeBound(value, bound any) (int, bool) {
	number, ok := schemaNumericRat(value)
	if !ok {
		return 0, false
	}
	limit, ok := schemaNumericRat(bound)
	if !ok {
		return 0, false
	}
	return number.Cmp(limit), true
}

func schemaNumericRat(value any) (*big.Rat, bool) {
	switch value := value.(type) {
	case int:
		return new(big.Rat).SetInt64(int64(value)), true
	case int64:
		return new(big.Rat).SetInt64(value), true
	case *big.Int:
		if value == nil {
			return nil, false
		}
		return new(big.Rat).SetInt(value), true
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, false
		}
		return new(big.Rat).SetFloat64(value), true
	case json.Number:
		if len(value) > 4096 {
			return nil, false
		}
		text, err := schemaDecimalString(value)
		if err != nil {
			return nil, false
		}
		if marker := strings.IndexAny(text, "eE"); marker >= 0 {
			exponent, err := strconv.ParseInt(text[marker+1:], 10, 32)
			if err != nil {
				return nil, false
			}
			if exponent < -4096 || exponent > 4096 {
				parsed, err := value.Float64()
				if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
					return nil, false
				}
				return new(big.Rat).SetFloat64(parsed), true
			}
		}
		number, ok := new(big.Rat).SetString(text)
		return number, ok
	default:
		return nil, false
	}
}

func compareSchemaNumber(value interface{}, bound float64) (int, bool) {
	if math.IsNaN(bound) || math.IsInf(bound, 0) {
		return 0, false
	}
	switch number := value.(type) {
	case int:
		return compareSchemaInt64(int64(number), bound), true
	case int64:
		return compareSchemaInt64(number, bound), true
	case float64:
		return compareSchemaFloat(number, bound)
	case *big.Int:
		if number == nil {
			return 0, false
		}
		// Compare with the bound's exact integral part before resolving a
		// possible fraction. Never round the native integer to a float.
		var limit big.Int
		_, accuracy := big.NewFloat(bound).Int(&limit)
		if cmp := number.Cmp(&limit); cmp != 0 {
			return cmp, true
		}
		return int(accuracy), true
	case json.Number:
		if integer, err := number.Int64(); err == nil {
			return compareSchemaInt64(integer, bound), true
		}
		parsed, err := number.Float64()
		if err != nil {
			return 0, false
		}
		comparison, finite := compareSchemaFloat(parsed, bound)
		if !finite || comparison != 0 || strings.ContainsAny(string(number), ".eE") {
			return comparison, finite
		}
		// Only canonical integer lexemes outside int64 need the larger path.
		// Parsing float64 first bounds the integer's magnitude; no arbitrary
		// exponent can trigger an unbounded big-number allocation here.
		integer, ok := new(big.Int).SetString(string(number), 10)
		if !ok {
			return comparison, finite
		}
		limit, _ := new(big.Float).SetFloat64(bound).Int(nil)
		return integer.Cmp(limit), true
	default:
		return 0, false
	}
}

func compareSchemaFloat(value, bound float64) (int, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	if value < bound {
		return -1, true
	}
	if value > bound {
		return 1, true
	}
	return 0, true
}

func compareSchemaInt64(value int64, bound float64) int {
	comparison, _ := compareSchemaFloat(float64(value), bound)
	if comparison != 0 {
		return comparison
	}
	// A rounded tie needs an exact comparison. 2^63 cannot convert to int64;
	// every int64 value that rounds to that boundary is strictly smaller.
	if bound == 9223372036854775808.0 {
		return -1
	}
	limit := int64(bound)
	if value < limit {
		return -1
	}
	if value > limit {
		return 1
	}
	return 0
}

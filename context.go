// Context utilities — overflow detection, tool validation, token management.
package goai

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
)

// --- Context overflow detection ---

var overflowPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)prompt (?:is )?too long`),
	regexp.MustCompile(`(?i)prompt exceeds max length`),
	// Go's word boundary is ASCII. Keep S ASCII-only too: JavaScript's
	// non-Unicode /i does not equate it with the long s (ſ).
	regexp.MustCompile(`(?i)\breque(?-i:[sS])t_too_large\b`),
	regexp.MustCompile(`(?i)decoded body exceeds \d+ bytes`), // OpenCode Go HTTP 400 body cap
	regexp.MustCompile(`(?i)input is too long(?: for requested model)?`),
	regexp.MustCompile(`(?i)input exceeds (?:the )?(?:model )?context length`),
	regexp.MustCompile(`(?i)input length.*(?:exceeds|over).*limit`),
	regexp.MustCompile(`(?i)maximum context(?: length)?`),
	regexp.MustCompile(`(?i)exceeds the context window`),
	regexp.MustCompile(`(?i)exceeds (?:the )?(?:model'?s )?maximum context length(?: of [\d,]+ tokens?|\s*\([\d,]+\))`), // OpenAI/LiteLLM specific
	regexp.MustCompile(`(?i)context window exceeded`),                                                                   // LiteLLM pre-call context check
	regexp.MustCompile(`(?i)input token count.*exceeds the maximum`),
	regexp.MustCompile(`(?i)maximum prompt length is \d+`),
	regexp.MustCompile(`(?i)reduce the length of the messages`),
	regexp.MustCompile(`(?i)maximum context length is \d+ tokens`),
	regexp.MustCompile(`(?i)exceeds (?:the )?maximum allowed input length of [\d,]+ tokens?`),                // OpenRouter/Poolside
	regexp.MustCompile(`(?i)input \(\d+ tokens\) is longer than the model'?s context length \(\d+ tokens\)`), // Together AI
	regexp.MustCompile(`(?i)exceeds the limit of \d+`),
	regexp.MustCompile(`(?i)exceeds the available context size`),
	regexp.MustCompile(`(?i)prompt has [\d,]+ tokens?, but the configured context size is [\d,]+ tokens?`),
	regexp.MustCompile(`(?i)greater than the context length`),
	regexp.MustCompile(`(?i)context window exceeds limit`),
	regexp.MustCompile(`(?i)exceeded model token limit`),
	regexp.MustCompile(`(?i)too large for model with \d+ maximum context length`),
	regexp.MustCompile(`(?i)model_context_window_exceeded`),
	regexp.MustCompile(`(?i)prompt too long; exceeded (?:max )?context length`),
	regexp.MustCompile(`(?i)context[_ ]length[_ ]exceeded`),
	regexp.MustCompile(`(?i)too many tokens`),
	regexp.MustCompile(`(?i)token limit exceeded`),
	regexp.MustCompile(`(?i)range of input length should be`),
	// HTTP 413 means request-size overflow regardless of provider or body text
	// (e.g. GitHub Copilot "failed to parse request"). Match the formatted
	// provider-error prefix or a bare status, not a status mentioned in the body.
	regexp.MustCompile(`(?i)^(?:[\w -]+ API error \(413\):|413(?:\s|:|$))`),
}

var cerebrasBodylessOverflowPattern = regexp.MustCompile(`(?i)^(?:HTTP\s*)?4(?:00|13)\s*:?(?:\s*status code)?\s*\(no body\)`)

var nonOverflowPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^(Throttling error|Service unavailable):`),
	regexp.MustCompile(`(?i)rate limit`),
	regexp.MustCompile(`(?i)too many requests`),
}

// IsContextOverflow checks if a message represents a context window overflow.
func IsContextOverflow(msg *Message, contextWindow int) bool {
	if msg == nil {
		return false
	}
	if msg.StopReason == StopReasonError {
		texts := overflowCandidateTexts(msg)
		for _, text := range texts {
			for _, p := range nonOverflowPatterns {
				if p.MatchString(text) {
					return false
				}
			}
		}
		for _, text := range texts {
			for _, p := range overflowPatterns {
				if p.MatchString(text) {
					return true
				}
			}
			if msg.Provider == ProviderCerebras && cerebrasBodylessOverflowPattern.MatchString(text) {
				return true
			}
		}
	}
	if contextWindow > 0 && msg.StopReason == StopReasonStop && msg.Usage != nil {
		inputTokens := msg.Usage.Input + msg.Usage.CacheRead
		if inputTokens > contextWindow {
			return true
		}
	}
	// Case 3: Length-stop overflow (Xiaomi MiMo style) — server truncates oversized
	// input to fit the context window, leaving no room for output. Returns
	// stopReason "length" with output=0 and input+cacheRead filling the window.
	if contextWindow > 0 && msg.StopReason == StopReasonLength && msg.Usage != nil && msg.Usage.Output == 0 {
		inputTokens := msg.Usage.Input + msg.Usage.CacheRead
		if float64(inputTokens) >= float64(contextWindow)*0.99 {
			return true
		}
	}
	return false
}

// IsRecoverableLength reports whether a length stop ended before the caller's
// original maximum output target. Those responses can be retried once after a
// bounded context compaction, rather than treating every length stop as final.
func IsRecoverableLength(msg *Message, desiredMaxOutput int) bool {
	return msg != nil && msg.StopReason == StopReasonLength && desiredMaxOutput > 0 &&
		msg.Usage != nil && msg.Usage.Output < desiredMaxOutput
}

func overflowCandidateTexts(msg *Message) []string {
	texts := make([]string, 0, 1+len(msg.Diagnostics)*2)
	if msg.ErrorMessage != "" {
		texts = append(texts, msg.ErrorMessage)
	}
	for _, d := range msg.Diagnostics {
		if d.Error.Message != "" {
			texts = append(texts, d.Error.Message)
		}
		if d.Error.Code != nil {
			texts = append(texts, fmt.Sprint(d.Error.Code))
		}
	}
	return texts
}

// --- Tool call validation ---

// ValidateToolCall finds a tool by name and validates the arguments.
func ValidateToolCall(tools []Tool, tc ToolCall) (any, error) {
	var tool *Tool
	for i := range tools {
		if tools[i].Name == tc.Name {
			tool = &tools[i]
			break
		}
	}
	if tool == nil {
		return nil, fmt.Errorf("tool %q not found", tc.Name)
	}
	return ValidateToolArguments(tool, tc)
}

// ValidateToolArguments validates tool call arguments against the tool's JSON Schema.
func ValidateToolArguments(tool *Tool, tc ToolCall) (any, error) {
	if tc.ArgumentsError != "" {
		return nil, fmt.Errorf("invalid tool call arguments for tool %q: %s", tc.Name, tc.ArgumentsError)
	}
	owned, err := cloneToolArgumentValue(tc.Arguments)
	if err != nil {
		return nil, err
	}
	if len(tool.Parameters) == 0 {
		return owned, nil
	}
	var schema map[string]interface{}
	if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
		return owned, nil
	}
	v := newToolSchemaValidator(schema, tool.Parameters)
	v.coerceNativeTypes = true
	v.enableDynamicReferences()
	out := v.normalizeOptionalNulls(owned, schema)
	if v.patternFailure != nil {
		var syntaxErr *toolSchemaPatternSyntaxError
		if errors.As(v.patternFailure, &syntaxErr) {
			return nil, errors.New(syntaxErr.publicMessage())
		}
		return nil, fmt.Errorf("pattern checker unavailable: %w", v.patternFailure)
	}
	coerced, err := v.coerceWithJSONSchema(out, schema)
	if err != nil {
		var syntaxErr *toolSchemaPatternSyntaxError
		if errors.As(err, &syntaxErr) {
			return nil, errors.New(syntaxErr.publicMessage())
		}
		if issues, ok := err.(toolSchemaIssues); ok {
			received, marshalErr := json.MarshalIndent(tc.Arguments, "", "  ")
			if marshalErr != nil {
				received = []byte("<non-JSON arguments>")
			}
			//lint:ignore ST1005 The upstream outcome protocol recognises this exact capitalised prefix.
			return nil, fmt.Errorf("Validation failed for tool %q:\n%s\n\nReceived arguments:\n%s", tool.Name, issues, received)
		}
		return nil, fmt.Errorf("validation failed for tool %q: %w", tool.Name, err)
	}
	return coerced, nil
}

func schemaSameValue(left, right interface{}) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	lt, rt := reflect.TypeOf(left), reflect.TypeOf(right)
	if lt != rt {
		return false
	}
	lv, rv := reflect.ValueOf(left), reflect.ValueOf(right)
	switch lv.Kind() {
	case reflect.Map, reflect.Pointer:
		return lv.Pointer() == rv.Pointer()
	case reflect.Slice:
		return lv.Pointer() == rv.Pointer() && lv.Len() == rv.Len() && lv.Cap() == rv.Cap()
	}
	if lv.Comparable() && rv.Comparable() {
		return lv.Interface() == rv.Interface()
	}
	return reflect.DeepEqual(left, right)
}

func cloneSchemaStringMap(value map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(value))
	for key, item := range value {
		out[key] = item
	}
	return out
}

// Return owned containers along traversed schema paths: removing a nested null
// must not mutate the caller's arguments. Pattern/additional keys themselves
// stay present; only their nested declared optional properties can be removed.
func (validator *toolSchemaValidator) normalizeOptionalNulls(value interface{}, schema map[string]interface{}) interface{} {
	switch v := value.(type) {
	case []interface{}:
		out := v
		owned := false
		for i, current := range v {
			if child := coercionItemSchema(schema, i); child != nil {
				next := validator.normalizeOptionalNulls(current, child)
				if !schemaSameValue(current, next) {
					if !owned {
						out = append([]interface{}(nil), v...)
						owned = true
					}
					out[i] = next
				}
			}
		}
		return out
	case map[string]interface{}:
		if v == nil {
			return v
		}
		out := v
		owned := false
		set := func(key string, next interface{}) {
			if schemaSameValue(out[key], next) {
				return
			}
			if !owned {
				out = cloneSchemaStringMap(v)
				owned = true
			}
			out[key] = next
		}
		remove := func(key string) {
			if !owned {
				out = cloneSchemaStringMap(v)
				owned = true
			}
			delete(out, key)
		}
		properties, _ := schema["properties"].(map[string]interface{})
		required := map[string]bool{}
		if rawRequired, ok := schema["required"].([]interface{}); ok {
			for _, r := range rawRequired {
				if name, ok := r.(string); ok {
					required[name] = true
				}
			}
		}
		for key, rawProperty := range properties {
			propertySchema, objectSchema := rawProperty.(map[string]interface{})
			current, exists := v[key]
			if !exists {
				continue
			}
			if current == nil && !required[key] && !hasStringRef(propertySchema) && !validator.acceptsRaw(nil, rawProperty) {
				remove(key)
				continue
			}
			if objectSchema {
				set(key, validator.normalizeOptionalNulls(current, propertySchema))
			}
		}
		members := validator.membersFor(schema)
		for key, current := range out {
			// Declared children were already normalized above, including the
			// optional-null deletion rule. Apply matching patterns as well.
			declared := false
			_, declared = properties[key]
			members.each(key, func(raw interface{}) bool {
				if declared {
					declared = false
					return true
				}
				if child, ok := raw.(map[string]interface{}); ok {
					current = validator.normalizeOptionalNulls(current, child)
				}
				return true
			})
			set(key, current)
		}
		return out
	default:
		return value
	}
}

func hasStringRef(schema map[string]interface{}) bool {
	_, ok := schema["$ref"].(string)
	return ok
}

func (v *toolSchemaValidator) coerceWithJSONSchema(value interface{}, schema map[string]interface{}) (interface{}, error) {
	converted := v.coerceValidationTypes(v.convertValidationValue(value, schema), schema)
	accepted := v.schemaAcceptsValue(converted, schema)
	if v.patternFailure != nil {
		return nil, fmt.Errorf("pattern checker unavailable: %w", v.patternFailure)
	}
	if !accepted {
		issues := v.appendIssues(nil, converted, schema, "", make(map[toolSchemaMemoKey]bool), diagnosticsScoped)
		if v.patternFailure != nil {
			return nil, fmt.Errorf("pattern checker unavailable: %w", v.patternFailure)
		}
		return nil, issues
	}
	return converted, nil
}

// Conversion is separate from validation: a failed branch conversion can still
// produce a value accepted by another branch after sibling members convert.
// Each candidate owns changed containers; failed attempts cannot mutate input.
func (v *toolSchemaValidator) convertValidationValue(value interface{}, schema map[string]interface{}) interface{} {
	if v.work != nil {
		v.work.convertCalls++
	}
	if ref, ok := schema["$ref"].(string); ok {
		return v.convertReference(value, ref, schema)
	}
	if literal, exists := schema["const"]; exists {
		candidate, _ := convertSchemaLiteral(literal, value, v.coerceNativeTypes)
		return candidate
	}
	if values, ok := schema["enum"].([]interface{}); ok {
		if schemaLiteralsMatch(value, schema) {
			return value
		}
		for _, literal := range values {
			candidate, changed := convertSchemaLiteral(literal, value, v.coerceNativeTypes)
			if changed {
				if v.work != nil {
					v.work.literalCandidates++
				}
				if v.schemaAcceptsValue(candidate, schema) {
					return candidate
				}
			}
		}
		return value
	}
	if branches, ok := schemaList(schema["anyOf"]); ok {
		return v.convertValidationUnion(value, schema, branches)
	}
	if branches, ok := schemaList(schema["oneOf"]); ok {
		return v.convertValidationUnion(value, schema, branches)
	}
	if branches, ok := schemaList(schema["allOf"]); ok {
		for _, branch := range branches {
			value = v.convertValidationValue(value, branch)
		}
		return v.convertValidationMembers(value, schema)
	}
	// Type arrays belong to pass 3, after the whole pass-2 conversion.
	if _, array := schema["type"].([]interface{}); array {
		return value
	}
	types := schemaTypes(schema["type"])
	if v.coerceNativeTypes && len(types) == 1 {
		switch types[0] {
		case "undefined":
			return coerceSchemaUndefined(value)
		case "bigint":
			return coerceSchemaBigInt(value)
		}
	}
	if len(types) == 1 && types[0] == "array" {
		if _, array := value.([]interface{}); !array {
			_, tuple := validationTupleItems(schema)
			if tuple {
				return value
			}
			value = []interface{}{value}
		}
	} else if len(types) > 0 && !(len(types) > 1 && anyMatchesJSONSchemaType(value, types)) {
		for _, expectedType := range types {
			if matchesJSONSchemaType(value, expectedType) {
				break
			}
			var converted interface{}
			var err error
			if kind, scalar := schema["type"].(string); scalar {
				converted, err = convertJSONSchemaPrimitive(value, kind)
			} else {
				converted, err = coerceJSONSchemaType(value, expectedType)
			}
			if err == nil {
				value = converted
				break
			}
		}
	}
	if len(types) == 1 {
		switch types[0] {
		case "string", "number", "integer", "boolean", "null":
			return value
		case "object":
			if _, object := value.(map[string]interface{}); !object {
				return value
			}
		}
	}
	return v.convertValidationMembers(value, schema)
}

func (v *toolSchemaValidator) convertValidationUnion(value interface{}, schema map[string]interface{}, branches []map[string]interface{}) interface{} {
	for _, branch := range branches {
		if v.schemaAcceptsValue(value, branch) {
			return v.convertValidationMembers(value, schema)
		}
	}
	for _, branch := range branches {
		candidate := v.convertValidationMembers(v.convertValidationValue(value, branch), schema)
		// Whole-node validation includes sibling properties and exact oneOf
		// cardinality. A branch-only match cannot establish a valid candidate.
		if v.schemaAcceptsValue(candidate, schema) {
			return candidate
		}
	}
	return v.convertValidationMembers(value, schema)
}

func (v *toolSchemaValidator) convertValidationMembers(value interface{}, schema map[string]interface{}) interface{} {
	switch value := value.(type) {
	case map[string]interface{}:
		if value == nil {
			return value
		}
		members := v.membersFor(schema)
		if !members.hasSchemas() {
			return value
		}
		out := value
		owned := false
		for key, original := range value {
			current := original
			// JavaScript undefined is treated as an absent optional object
			// member by TypeBox pass 2. Keep the public Go marker present and
			// untouched here; roots and array positions still use scalar rules.
			if _, undefined := current.(SchemaUndefined); undefined {
				continue
			}
			members.each(key, func(raw interface{}) bool {
				if property, ok := raw.(map[string]interface{}); ok {
					current = v.convertValidationValue(current, property)
				}
				return true
			})
			if !schemaSameValue(current, original) {
				if !owned {
					out = cloneSchemaStringMap(value)
					owned = true
				}
				out[key] = current
			}
		}
		return out
	case []interface{}:
		if value == nil {
			return value
		}
		out := value
		owned := false
		for i, original := range value {
			current := original
			if item := coercionItemSchema(schema, i); item != nil {
				current = v.convertValidationValue(current, item)
			}
			if !schemaSameValue(current, original) {
				if !owned {
					out = append([]interface{}(nil), value...)
					owned = true
				}
				out[i] = current
			}
		}
		return out
	default:
		return value
	}
}

func validationTupleItems(schema map[string]interface{}) ([]interface{}, bool) {
	if items, ok := schema["items"].([]interface{}); ok {
		return items, true
	}
	items, ok := schema["prefixItems"].([]interface{})
	return items, ok
}

// coercionItemSchema follows the source traversal. Legacy additionalItems
// constrains validation, but never coerces the value in a tuple tail.
func coercionItemSchema(schema map[string]interface{}, index int) map[string]interface{} {
	raw := schema["items"]
	if prefix, _ := validationTupleItems(schema); index < len(prefix) {
		raw = prefix[index]
	}
	item, _ := raw.(map[string]interface{})
	return item
}

func schemaList(raw interface{}) ([]map[string]interface{}, bool) {
	items, ok := raw.([]interface{})
	if !ok {
		return nil, false
	}
	out := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		if schema, ok := item.(map[string]interface{}); ok {
			out = append(out, schema)
		}
	}
	return out, len(out) > 0
}

// CheckJSONSchemaValue checks a decoded JSON value without normalizing or
// coercing it. Use ordinary decoded JSON containers, or pass typed []byte
// for the schema's explicit bytes type.
func CheckJSONSchemaValue(schema map[string]any, value any) bool {
	validator := newToolSchemaValidator(schema)
	validator.enableDynamicReferences()
	return validator.schemaAcceptsValue(value, schema) && validator.patternFailure == nil
}

// Membership checks never coerce: union branch selection must not count a
// numeric string as an integer or an absent required property as a match.
func (v *toolSchemaValidator) schemaAcceptsValue(value interface{}, schema map[string]interface{}) bool {
	if v.trackDynamic {
		defer v.enterSchemaResource(schema)()
	}
	if v.draft7 {
		if ref, ok := schema["$ref"].(string); ok {
			return v.checkReference(value, ref, schema)
		}
	}
	if value == nil {
		return v.schemaAcceptsNull(schema)
	}
	if ref, ok := schema["$ref"].(string); ok && !v.checkReference(value, ref, schema) {
		return false
	}
	if !v.checkDynamicReference(value, schema) {
		return false
	}
	if !schemaLiteralsMatch(value, schema) {
		return false
	}
	for _, keyword := range []string{"allOf", "anyOf", "oneOf"} {
		if branches, ok := schema[keyword].([]interface{}); ok {
			matches, count := v.schemaApplicatorMatches(value, branches)
			if count > 0 && ((keyword == "allOf" && matches != count) ||
				(keyword == "anyOf" && matches == 0) || (keyword == "oneOf" && matches != 1)) {
				return false
			}
		}
	}
	types := schemaTypes(schema["type"])
	if len(types) > 0 && !v.matchesDeclaredTypes(value, types) {
		return false
	}
	if v.constraintIssue(value, schema, "", make(map[toolSchemaMemoKey]bool), true) != nil || schemaNumericBoundsReason(value, schema) != "" || v.stringFormatReason(value, schema) != "" || v.stringPatternReason(value, schema) != "" {
		return false
	}
	switch value := value.(type) {
	case map[string]interface{}:
		required, _ := schema["required"].([]interface{})
		for _, raw := range required {
			if key, ok := raw.(string); ok {
				if _, present := value[key]; !present {
					return false
				}
			}
		}
		members := v.membersFor(schema)
		for key, current := range value {
			// An explicit undefined omits the optional declared check when
			// this node has no unevaluated keyword. Pattern and additional
			// rules still inspect the actual key and value.
			checkDeclared := true
			if _, undefined := current.(SchemaUndefined); undefined {
				_, unevaluatedProperties := schema["unevaluatedProperties"]
				_, unevaluatedItems := schema["unevaluatedItems"]
				annotates := !v.draft7 && (unevaluatedProperties || unevaluatedItems)
				checkDeclared = annotates || schemaContainsLiteral(required, key)
			}
			if !members.eachCheckingDeclared(key, checkDeclared, func(raw interface{}) bool { return v.acceptsRaw(current, raw) }) {
				return false
			}
		}
		_, fails := v.firstUnevaluatedPropertyFailure(value, schema, true)
		return !fails
	case []interface{}:
		for i, current := range value {
			if item := validationItemRaw(schema, i); item != nil && !v.acceptsRaw(current, item) {
				return false
			}
		}
		return v.firstUnevaluatedItemFailure(value, schema, true) < 0
	}
	return true
}

func anyMatchesJSONSchemaType(value interface{}, types []string) bool {
	for _, expectedType := range types {
		if matchesJSONSchemaType(value, expectedType) {
			return true
		}
	}
	return false
}

func schemaTypes(raw interface{}) []string {
	switch t := raw.(type) {
	case string:
		return []string{t}
	case []interface{}:
		out := make([]string, 0, len(t))
		for _, v := range t {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func matchesJSONSchemaType(value interface{}, expectedType string) bool {
	switch expectedType {
	case "string":
		_, ok := schemaStringValue(value)
		return ok
	case "number":
		switch value.(type) {
		case float64, int, int64, json.Number:
			return true
		default:
			return false
		}
	case "integer":
		switch v := value.(type) {
		case int, int64:
			return true
		case float64:
			return !math.IsInf(v, 0) && v == math.Trunc(v)
		case json.Number:
			_, integer, err := schemaTruncateDecimal(v)
			return err == nil && integer
		default:
			return false
		}
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "bigint":
		n, ok := value.(*big.Int)
		return ok && n != nil
	case "null":
		return value == nil
	case "undefined":
		_, ok := value.(SchemaUndefined)
		return ok
	case "array":
		_, ok := value.([]interface{})
		return ok
	case "bytes":
		_, ok := value.([]byte)
		return ok
	case "object":
		_, ok := value.(map[string]interface{})
		return ok
	default:
		return false
	}
}

func coerceJSONSchemaType(value interface{}, expectedType string) (interface{}, error) {
	switch expectedType {
	case "bigint":
		if number, ok := value.(*big.Int); ok && number != nil {
			return number, nil
		}
		return nil, fmt.Errorf("expected bigint, got %T", value)
	case "undefined":
		if _, ok := value.(SchemaUndefined); ok {
			return value, nil
		}
		return nil, fmt.Errorf("expected undefined, got %T", value)
	case "string":
		switch v := value.(type) {
		case string:
			return v, nil
		case UTF16String:
			return v, nil
		case nil:
			return "", nil
		case bool:
			if v {
				return "true", nil
			}
			return "false", nil
		case float64:
			return schemaFloatString(v), nil
		case int:
			return strconv.FormatInt(int64(v), 10), nil
		case int64:
			return strconv.FormatInt(v, 10), nil
		case json.Number:
			return schemaDecimalString(v)
		default:
			return nil, fmt.Errorf("expected string, got %T", value)
		}
	case "number":
		return coerceNumber(value, false)
	case "integer":
		return coerceNumber(value, true)
	case "boolean":
		switch v := value.(type) {
		case nil:
			return false, nil
		case bool:
			return v, nil
		case string:
			if v == "true" {
				return true, nil
			}
			if v == "false" {
				return false, nil
			}
		case float64:
			if v == 1 {
				return true, nil
			}
			if v == 0 {
				return false, nil
			}
		case int:
			if v == 1 {
				return true, nil
			}
			if v == 0 {
				return false, nil
			}
		case int64:
			if v == 1 {
				return true, nil
			}
			if v == 0 {
				return false, nil
			}
		}
		return nil, fmt.Errorf("expected boolean, got %T", value)
	case "null":
		switch v := value.(type) {
		case nil:
			return nil, nil
		case string:
			if v == "" {
				return nil, nil
			}
		case float64:
			if v == 0 {
				return nil, nil
			}
		case int:
			if v == 0 {
				return nil, nil
			}
		case int64:
			if v == 0 {
				return nil, nil
			}
		case bool:
			if !v {
				return nil, nil
			}
		}
		return nil, fmt.Errorf("expected null, got %T", value)
	case "array":
		if _, ok := value.([]interface{}); !ok {
			return nil, fmt.Errorf("expected array, got %T", value)
		}
	case "object":
		if _, ok := value.(map[string]interface{}); !ok {
			return nil, fmt.Errorf("expected object, got %T", value)
		}
	}
	return value, nil
}

func coerceNumber(value interface{}, integer bool) (interface{}, error) {
	var f float64
	switch v := value.(type) {
	case float64:
		f = v
	case int:
		f = float64(v)
	case int64:
		f = float64(v)
	case json.Number:
		if integer {
			_, exact, err := schemaTruncateDecimal(v)
			if err != nil || !exact {
				return nil, fmt.Errorf("expected integer")
			}
			return v, nil
		}
		parsed, err := v.Float64()
		if err != nil {
			return nil, err
		}
		f = parsed
	case string:
		parsed, ok := schemaParseNumber(v, false)
		if !ok {
			return nil, fmt.Errorf("expected number")
		}
		f = parsed
	case bool:
		if v {
			f = 1
		} else {
			f = 0
		}
	case nil:
		f = 0
	default:
		return nil, fmt.Errorf("expected number, got %T", value)
	}
	if integer && (math.IsInf(f, 0) || f != math.Trunc(f)) {
		return nil, fmt.Errorf("expected integer, got %v", f)
	}
	if integer {
		return schemaIntegerValue(f), nil
	}
	return f, nil
}

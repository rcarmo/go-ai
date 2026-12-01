package durable

import (
	"math"
	"reflect"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/images"
	"github.com/rcarmo/go-ai/internal/jsonparse"
)

// sourceToolArguments is minted only by the builtin model-tool projection.
// Its scope permits JavaScript strings in arguments without granting arbitrary
// task input/checkpoints or caller marshalers UTF-16 encoding authority.
type sourceToolArguments struct{ value any }

// A public checkpoint value keeps its JSON shape even when marshalled without
// the surrounding TaskRecord. The sealed marker grants no caller marshal hooks.
func (value sourceToolArguments) MarshalJSON() ([]byte, error) {
	limits := maximumDurableLimits()
	return encodeBounded(value, limits, limits.MaxRecordBytes)
}

var sourceToolArgumentsType = reflect.TypeFor[sourceToolArguments]()

func reflectedToolArgumentValue(value reflect.Value) (sourceToolArguments, bool) {
	for value.IsValid() && value.Kind() == reflect.Interface {
		if value.IsNil() {
			return sourceToolArguments{}, false
		}
		value = value.Elem()
	}
	if value.IsValid() && value.Type() == sourceToolArgumentsType {
		return value.Interface().(sourceToolArguments), true
	}
	return sourceToolArguments{}, false
}

func unwrapToolArgumentValue(value any) any {
	if value, ok := value.(sourceToolArguments); ok {
		return unwrapToolArgumentValue(value.value)
	}
	return value
}

func toolCallArgumentValue(value any) any {
	value = unwrapToolArgumentValue(value)
	if object, ok := value.(JSON); ok {
		return map[string]any(object)
	}
	return value
}

var nativeToolCallType = reflect.TypeFor[goai.ToolCall]()
var nativeContentBlockType = reflect.TypeFor[goai.ContentBlock]()
var nativeUTF16Type = reflect.TypeFor[goai.UTF16String]()
var nativeArgumentsType = reflect.TypeFor[goai.StreamingArgumentsJSON]()

func isNativeJSONType(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t == nativeReceiptType || t == reflect.TypeFor[goai.Message]() || t == reflect.TypeFor[goai.ClassifierResult]() || t == reflect.TypeFor[images.AssistantImages]() || t == reflect.TypeFor[images.ImageInput]() || t == reflect.TypeFor[images.ImageOutput]() || t == reflect.TypeFor[readonlyJSON]() || t == reflect.TypeFor[ImmutableValue]() || t == reflect.TypeFor[NativeTaskExecution]() || t == reflect.TypeFor[TaskState]() || t == reflect.TypeFor[Conversation]() || t == reflect.TypeFor[Submission]() || t == reflect.TypeFor[Entry]() || t == reflect.TypeFor[ProgressSettings]() || t == reflect.TypeFor[CodemodeCall]() || t == nativeUsageType || t == nativeToolCallType || t == nativeContentBlockType || t == nativeUTF16Type || t == nativeArgumentsType
}
func nativeStreamingFields(v reflect.Value) bool {
	if nativeArgumentDTO(v.Type()) {
		return v.FieldByName("StreamingArguments").Bool()
	}
	switch v.Type() {
	case nativeToolCallType:
		return v.Interface().(goai.ToolCall).HasStreamingArguments()
	case nativeContentBlockType:
		return v.Interface().(goai.ContentBlock).HasStreamingArguments()
	}
	return false
}
func nativeJSONField(v reflect.Value, field jsonStructField) (reflect.Value, error) {
	value := v.Field(field.index)
	if v.Type() == reflect.TypeFor[Entry]() && field.name == "data" && v.FieldByName("Kind").String() == toolResultEntryKind {
		return reflect.ValueOf(sourceToolArguments{value.Interface()}), nil
	}
	if v.Type() == nativeReceiptType && field.name == "content" {
		r := v.Interface().(MessageReceipt)
		if err := r.validateContent(); err != nil {
			return reflect.Value{}, err
		}
		if r.ContentText != nil {
			return reflect.ValueOf(*r.ContentText), nil
		}
	}
	// Only this library-owned policy field follows JSON.stringify's nonfinite
	// number -> null rule. No caller marshaler is invoked and all other JSON
	// numbers retain the finite-only validation contract.
	if v.Type() == reflect.TypeFor[ProgressSettings]() && field.name == "persistWithinMs" && !value.IsNil() {
		number := value.Elem().Float()
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return reflect.ValueOf((*float64)(nil)), nil
		}
	}
	if v.Type() == nativeContentBlockType {
		block := v.Interface().(goai.ContentBlock)
		if (block.HasToolArgumentDiagnostic() || block.HasToolArgumentTranscript()) && block.Type != "text" {
			return reflect.Value{}, reject("argument diagnostic requires text block")
		}
	}
	if diagnosticTextField(v, field.name) {
		text, err := jsonparse.UTF16Text(value.String())
		if err != nil {
			return reflect.Value{}, err
		}
		return reflect.ValueOf(text), nil
	}
	if !nativeStreamingFields(v) {
		return value, nil
	}
	switch field.name {
	case "arguments":
		if v.Type() == nativeToolCallType {
			return reflect.ValueOf(sourceToolArguments{value.Interface()}), nil
		}
		if nativeArgumentDTO(v.Type()) {
			return reflect.ValueOf(goai.StreamingArgumentsJSON(value.Interface().(JSON))), nil
		}
		return reflect.ValueOf(goai.StreamingArgumentsJSON(value.Interface().(map[string]any))), nil
	case "argumentsError":
		text, err := jsonparse.UTF16Text(value.String())
		if err != nil {
			return reflect.Value{}, err
		}
		return reflect.ValueOf(text), nil
	}
	return value, nil
}
func nativeFieldPresent(v reflect.Value, name string) bool {
	// Source-prescribed optional arrays retain present-empty values, while
	// historical private frames must continue omitting nil fields.
	if v.Type() == reflect.TypeFor[Entry]() || v.Type() == reflect.TypeFor[storedEntry]() {
		switch name {
		case "model":
			return !v.FieldByName("Model").IsNil()
		case "edits":
			return !v.FieldByName("Edits").IsNil()
		}
	}
	if v.Type() == reflect.TypeFor[ContextEdit]() && name == "messages" {
		return v.FieldByName("Action").String() == "replace" && !v.FieldByName("Messages").IsNil()
	}
	if v.Type() == reflect.TypeFor[images.ImageInput]() || v.Type() == reflect.TypeFor[images.ImageOutput]() {
		kind := v.FieldByName("Type").String()
		return kind == "text" && name == "text" || kind == "image" && (name == "data" || name == "mimeType")
	}
	if v.Type() == reflect.TypeFor[toolOffer]() && name == "structuredOutputSchema" {
		return !v.FieldByName("StructuredOutputSchema").IsNil()
	}
	if (v.Type() == nativeReceiptType || v.Type() == reflect.TypeFor[goai.Message]() || v.Type() == reflect.TypeFor[goai.ClassifierResult]() || v.Type() == reflect.TypeFor[images.AssistantImages]()) && name == "errorMessage" {
		return v.FieldByName("ErrorMessagePresent").Bool()
	}
	if v.Type() == nativeContentBlockType && v.FieldByName("Type").String() == "text" && name == "text" {
		return true
	}
	if v.Type() == nativeReceiptType && name == "timestamp" {
		return true // every original Message arm requires its timestamp, including zero
	}
	if v.Type() == reflect.TypeFor[Submission]() && name == "requestId" {
		return v.Interface().(Submission).hasRequestID()
	}
	if v.Type() == reflect.TypeFor[ProgressSettings]() && name == "persistWithinMs" {
		return !v.FieldByName("PersistWithinMs").IsNil()
	}
	if usageZeroIsPresent(v, name) {
		return true
	}
	if (v.Type() == nativeToolCallType || v.Type() == nativeContentBlockType) && name == "arguments" && nativeStreamingFields(v) {
		return true
	}
	if v.Type() != nativeToolCallType && v.Type() != nativeContentBlockType {
		return false
	}
	flags := map[string]string{"thoughtSignature": "ThoughtSignaturePresent", "namespace": "NamespacePresent", "textSignature": "TextSignaturePresent", "thinkingSignature": "ThinkingSignaturePresent", "redacted": "RedactedPresent"}
	if flag := flags[name]; flag != "" {
		f := v.FieldByName(flag)
		return f.IsValid() && f.Bool()
	}
	return false
}
func (b *jsonBudget) key(text string) error {
	if !b.utf16Keys {
		return b.str(text)
	}
	b.hint(len(text) + 2)
	if len(text) > b.l.MaxStringBytes {
		return reject("JSON string byte limit")
	}
	if err := jsonparse.ValidateUTF16Key(text); err != nil {
		return reject("invalid UTF-16 argument key")
	}
	return nil
}
func encodeKey(b *limitedJSON, text string) error {
	if b.utf16Keys {
		return jsonparse.WriteUTF16Key(b, text)
	}
	return encodeString(b, text)
}

func (b *jsonBudget) nativeString(v reflect.Value) error {
	if !b.utf16Keys && !b.utf16Text {
		return reject("UTF-16 scalar outside typed arguments")
	}
	s := v.Interface().(goai.UTF16String)
	size := s.UTF8Size()
	b.hint(size + 2)
	if size > b.l.MaxStringBytes {
		return reject("JSON string byte limit")
	}
	return nil
}
func encodeUTF16Value(b *limitedJSON, v reflect.Value) error {
	return v.Interface().(goai.UTF16String).WriteJSON(b)
}
func restoreStreamingArguments(p []byte, target any) error {
	if err := goai.RestoreStreamingArgumentsJSON(p, target, true); err != nil {
		return reject("streaming argument JSON rejected")
	}
	return restoreCanonicalToolArguments(p, target)
}

func (b *jsonBudget) walkNativeField(v reflect.Value, field jsonStructField, depth int, objectsOnly bool) error {
	if nativeArgumentDTO(v.Type()) && (field.name == "utf16Arguments" || field.name == "streamingArguments") {
		return nil
	}
	if v.Type() == nativeReceiptType && field.name == "utf16Arguments" {
		return nil
	}
	value, err := nativeJSONField(v, field)
	if err != nil {
		return err
	}
	previousArgument, previousText := b.nativeArgument, b.utf16Text
	if diagnosticTextField(v, field.name) {
		b.utf16Text = true
	}
	if nativeStreamingFields(v) {
		if field.name == "arguments" {
			b.nativeArgument = true
		}
		if field.name == "argumentsError" {
			b.utf16Text = true
		}
	}
	err = b.walk(value, depth, objectsOnly)
	b.nativeArgument, b.utf16Text = previousArgument, previousText
	return err
}
func decodeUTF16JSONString(raw []byte) (string, error) {
	value, err := jsonparse.ParseJSONValue(string(raw), true)
	if err != nil {
		return "", err
	}
	switch text := value.(type) {
	case string:
		return text, nil
	case goai.UTF16String:
		return text.WTF8(), nil
	default:
		return "", reject("expected UTF-16 JSON string")
	}
}

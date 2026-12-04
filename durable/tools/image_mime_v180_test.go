package tools_test

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"testing"

	"github.com/rcarmo/go-ai/durable/tools"
)

// tools-images.test.ts:255–263. This is the direct processor, not FitImages,
// which intentionally sniffs the type before forwarding the input.
func TestV180ImageProcessorReencodesMismatchedDeclaration(t *testing.T) {
	limits := tools.ImageLimits{MaxWidth: 2000, MaxHeight: 2000, MaxBase64: 4718592}
	for _, fixture := range []struct {
		name, data, declared, convertedFrom string
		width, height                       int
	}{
		{"bmp-declared-webp", fitConversionBMP, "image/webp", "image/webp", 4, 4},
		{"jpeg-declared-png", fitDeclaredJPEG, "image/png", "", 8, 6},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			input, err := base64.StdEncoding.DecodeString(fixture.data)
			if err != nil {
				t.Fatal(err)
			}
			out, err := tools.NativeImageProcessor(t.Context(), input, fixture.declared, limits)
			if err != nil || out == nil {
				t.Fatalf("processor refused mismatched bytes: %v", err)
			}
			if out.MimeType != "image/png" || out.ConvertedFrom != fixture.convertedFrom || out.OriginalWidth != 0 || out.OriginalHeight != 0 {
				t.Fatalf("unexpected metadata: MIME=%s convertedFrom=%s original=%dx%d", out.MimeType, out.ConvertedFrom, out.OriginalWidth, out.OriginalHeight)
			}
			decoded, err := png.Decode(bytes.NewReader(out.Data))
			if err != nil || decoded.Bounds().Dx() != fixture.width || decoded.Bounds().Dy() != fixture.height || bytes.Equal(out.Data, input) {
				t.Fatalf("expected re-encoded %dx%d PNG: %v", fixture.width, fixture.height, err)
			}
		})
	}
}

package tools

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"image"
	"image/jpeg"
	"testing"
)

// Native reproduction of the 12-MP fit in test-workers/images.test.ts:53–80.
// The raster matches the pinned generator; encoding uses Go, not Photon/WASM.
func TestV180NativeImageFitsTwelveMegapixels(t *testing.T) {
	const width, height = 4000, 3000
	raster := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			at := raster.PixOffset(x, y)
			raster.Pix[at], raster.Pix[at+1], raster.Pix[at+2], raster.Pix[at+3] = byte(x*7), byte(y*5), byte(x+y), 255
		}
	}
	var input bytes.Buffer
	if err := jpeg.Encode(&input, raster, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	before := sha256.Sum256(input.Bytes())
	limits := ImageLimits{MaxWidth: 2000, MaxHeight: 2000, MaxBase64: 9 << 19}
	got, err := NativeImageProcessor(t.Context(), input.Bytes(), "image/jpeg", limits)
	if err != nil || got == nil {
		t.Fatalf("fit 4000×3000 JPEG returned no image (err=%v)", err)
	}
	if got.OriginalWidth != width || got.OriginalHeight != height || got.Width != 2000 || got.Height != 1500 || got.MimeType != "image/jpeg" {
		t.Fatalf("unexpected metadata: %dx%d → %dx%d (%s)", got.OriginalWidth, got.OriginalHeight, got.Width, got.Height, got.MimeType)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(got.Data))
	if err != nil || cfg.Width != got.Width || cfg.Height != got.Height || base64.StdEncoding.EncodedLen(len(got.Data)) > limits.MaxBase64 {
		t.Fatalf("unexpected encoded output: %dx%d, %d bytes: %v", cfg.Width, cfg.Height, len(got.Data), err)
	}
	got.Data[0] ^= 0xff
	if sha256.Sum256(input.Bytes()) != before {
		t.Fatal("preparation or result mutation changed the input JPEG")
	}
}

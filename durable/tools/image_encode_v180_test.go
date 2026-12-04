package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"slices"
	"testing"

	"golang.org/x/image/bmp"
)

// images-encode.test.ts:27–47. Native codec fixtures keep the same MIME,
// orientation, base64 and dimension boundaries as the upstream cases.
func TestV180ImagePassthroughPolicy(t *testing.T) {
	limits := ImageLimits{MaxWidth: 100, MaxHeight: 50, MaxBase64: 4000}
	fixture := func(encode func(*bytes.Buffer) error) []byte {
		t.Helper()
		var data bytes.Buffer
		if err := encode(&data); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	pixels := fitPNG(t, 4, 4)
	jpegData := fixture(func(b *bytes.Buffer) error { return jpeg.Encode(b, img, nil) })
	gifData := fixture(func(b *bytes.Buffer) error { return gif.Encode(b, img, nil) })
	bmpData := fixture(func(b *bytes.Buffer) error { return bmp.Encode(b, img) })
	webp, err := os.ReadFile("testdata/gopher-doc-lossless.webp")
	if err != nil {
		t.Fatal(err)
	}
	// This local WebP differs from the upstream 2x2 fixture; choose capacity
	// for its encoded length since this assertion excludes dimensions.
	webpLimits := limits
	webpLimits.MaxBase64 = base64.StdEncoding.EncodedLen(len(webp))
	if !mayReturnImageAsIs(webp, "image/webp", 1, webpLimits) {
		t.Fatal("upright in-budget WebP refused")
	}
	for mime, data := range map[string][]byte{"image/png": pixels, "image/jpeg": jpegData, "image/gif": gifData} {
		if !mayReturnImageAsIs(data, mime, 1, limits) {
			t.Errorf("upright in-budget %s refused", mime)
		}
	}
	noise := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	state := uint32(1)
	for y := 0; y < 40; y++ {
		for x := 0; x < 40; x++ {
			state = 1664525*state + 1013904223
			noise.SetNRGBA(x, y, color.NRGBA{uint8(state >> 24), uint8(state >> 16), uint8(state >> 8), 255})
		}
	}
	tooLarge := fixture(func(b *bytes.Buffer) error { return png.Encode(b, noise) })
	if base64.StdEncoding.EncodedLen(len(tooLarge)) <= limits.MaxBase64 {
		t.Fatal("fixture did not exceed the base64 budget")
	}
	if mayReturnImageAsIs(bmpData, "image/bmp", 1, limits) || mayReturnImageAsIs(jpegData, "image/jpeg", 6, limits) ||
		mayReturnImageAsIs(tooLarge, "image/png", 1, limits) || mayReturnImageAsIs(bmpData, "image/webp", 1, limits) ||
		mayReturnImageAsIs(pixels, "image/jpeg", 1, limits) {
		t.Fatal("accepted an incompatible format, orientation, byte count or declaration")
	}
	if !withinImageLimits(imageSize{100, 50}, limits) || withinImageLimits(imageSize{101, 50}, limits) || withinImageLimits(imageSize{100, 51}, limits) {
		t.Fatal("incorrect dimension boundaries")
	}
}

// images-encode.test.ts:51–68. Use the same dimensions, including both ties.
func TestV180ImageFittedSize(t *testing.T) {
	for _, tc := range []struct{ from, cap, want imageSize }{
		{imageSize{4000, 3000}, imageSize{2000, 2000}, imageSize{2000, 1500}},
		{imageSize{3000, 4000}, imageSize{2000, 2000}, imageSize{1500, 2000}},
		{imageSize{4, 3}, imageSize{2, 2000}, imageSize{2, 2}},
		{imageSize{3, 4}, imageSize{2000, 2}, imageSize{2, 2}},
		{imageSize{300, 200}, imageSize{2000, 2000}, imageSize{300, 200}},
		{imageSize{6000, 2}, imageSize{2000, 2000}, imageSize{2000, 1}},
	} {
		if got := fittedImageSize(tc.from, ImageLimits{MaxWidth: tc.cap.width, MaxHeight: tc.cap.height}); got != tc.want {
			t.Errorf("fit %+v to %+v: got %+v, want %+v", tc.from, tc.cap, got, tc.want)
		}
	}
}

type imageEncodeWitness struct {
	current imageSize
	pngRate float64
	jpgRate func(int) float64
	calls   []int // 0 is PNG; positive values are JPEG qualities
	shrinks []imageSize
}

func (e *imageEncodeWitness) shrink(_ context.Context, size imageSize) error {
	e.shrinks = append(e.shrinks, size)
	e.current = size
	return nil
}
func (e *imageEncodeWitness) png() []byte             { return e.encode(e.pngRate, 0) }
func (e *imageEncodeWitness) jpeg(quality int) []byte { return e.encode(e.jpgRate(quality), quality) }
func (e *imageEncodeWitness) encode(rate float64, quality int) []byte {
	e.calls = append(e.calls, quality)
	if rate == 0 {
		return nil
	}
	data := make([]byte, int(float64(e.current.width*e.current.height)*rate))
	data[0] = byte(quality)
	return data
}

// images-encode.test.ts:105–179. The real encode loop runs against a
// deterministic codec double so byte sizes and every attempted format are visible.
func TestV180ImageEncodePolicy(t *testing.T) {
	from := imageSize{400, 200}
	constant := func(rate float64) func(int) float64 { return func(int) float64 { return rate } }
	for _, tc := range []struct {
		name, declared, mime, convertedFrom string
		from, first, final                  imageSize
		limit                               int
		pngRate                             float64
		jpgRate                             func(int) float64
		calls                               []int
		shrinks                             []imageSize
		firstByte                           byte
	}{
		{"png-first", "image/png", "image/jpeg", "image/png", from, imageSize{100, 50}, imageSize{100, 50}, 700, 1,
			func(q int) float64 {
				if q > 55 {
					return 1
				}
				return .1
			}, []int{0, 80, 70, 55}, nil, 55},
		{"jpeg-first", "image/jpeg", "image/png", "image/jpeg", from, from, from, 1100, .01, constant(1), []int{80, 70, 55, 40, 0}, nil, 0},
		{"no-metadata", "image/png", "image/png", "", from, from, from, 1_000_000, 1, constant(1), []int{0}, nil, 0},
		{"three-quarter-rounds", "image/png", "image/jpeg", "image/png", from, imageSize{266, 133}, imageSize{149, 74}, base64.StdEncoding.EncodedLen(5625), 0,
			func(q int) float64 {
				if q == 40 {
					return .5
				}
				return 10
			}, []int{0, 80, 70, 55, 40, 0, 80, 70, 55, 40, 0, 80, 70, 55, 40}, []imageSize{{199, 99}, {149, 74}}, 40},
		{"missing-encodings", "image/png", "image/jpeg", "image/png", from, from, from, 1_000_000, 0,
			func(q int) float64 {
				if q == 70 {
					return .01
				}
				return 0
			}, []int{0, 80, 70}, nil, 70},
		{"nothing-fits", "image/png", "", "", imageSize{8, 1}, imageSize{8, 1}, imageSize{}, 10, 1000, constant(1000),
			[]int{0, 80, 70, 55, 40, 0, 80, 70, 55, 40, 0, 80, 70, 55, 40, 0, 80, 70, 55, 40, 0, 80, 70, 55, 40, 0, 80, 70, 55, 40},
			[]imageSize{{6, 1}, {4, 1}, {3, 1}, {2, 1}, {1, 1}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoder := &imageEncodeWitness{current: tc.first, pngRate: tc.pngRate, jpgRate: tc.jpgRate}
			got, err := encodeImageToFit(t.Context(), encoder, tc.from, tc.first, tc.declared, ImageLimits{MaxBase64: tc.limit})
			if !slices.Equal(encoder.calls, tc.calls) || !slices.Equal(encoder.shrinks, tc.shrinks) {
				t.Fatalf("encode calls=%v shrinks=%v; want %v and %v", encoder.calls, encoder.shrinks, tc.calls, tc.shrinks)
			}
			if tc.mime == "" {
				if err == nil || len(got.Data) != 0 {
					t.Fatalf("expected refusal at 1x1: %v", err)
				}
				return
			}
			if err != nil || len(got.Data) == 0 || got.Data[0] != tc.firstByte || base64.StdEncoding.EncodedLen(len(got.Data)) > tc.limit ||
				got.MimeType != tc.mime || got.ConvertedFrom != tc.convertedFrom || (imageSize{got.Width, got.Height}) != tc.final {
				t.Fatalf("unexpected encoding: MIME=%s from=%s size=%dx%d bytes=%d error=%v", got.MimeType, got.ConvertedFrom, got.Width, got.Height, len(got.Data), err)
			}
			wantOriginal := tc.from
			if tc.final == tc.from {
				wantOriginal = imageSize{}
			}
			if (imageSize{got.OriginalWidth, got.OriginalHeight}) != wantOriginal {
				t.Fatalf("original dimensions=%dx%d; want %+v", got.OriginalWidth, got.OriginalHeight, wantOriginal)
			}
		})
	}
}

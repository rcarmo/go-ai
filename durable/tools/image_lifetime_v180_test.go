package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"runtime"
	"sync"
	"testing"
	"weak"

	"golang.org/x/image/bmp"
)

var v180NativeImageLimits = ImageLimits{MaxWidth: 2000, MaxHeight: 2000, MaxBase64: 4718592}

// Native counterpart to the result-level assertions in images-pi-images.test.ts:
// 148–171 and tools-images.test.ts:489–501. There is no worker or instance to
// replace; exercise the same processor concurrently and again after refusal.
func TestV180NativeImageBurstIsolation(t *testing.T) {
	var bitmap bytes.Buffer
	if err := bmp.Encode(&bitmap, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	wide := fitPNG(t, 4000, 1000)
	// The pinned 1x1 GIF has a 16000x16000 logical canvas. Go rejects it
	// from the header before decoding, rather than trapping in a WASM instance.
	bigGIF, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint16(bigGIF[6:], 16000)
	binary.LittleEndian.PutUint16(bigGIF[8:], 16000)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	small := fitPNG(t, 8, 6)
	pooled := append(bytes.Clone(small), small...)
	before := bytes.Clone(pooled)
	type request struct {
		ctx    context.Context
		data   []byte
		mime   string
		want   imageSize
		cancel bool
	}
	calls := []request{
		{t.Context(), bitmap.Bytes(), "image/bmp", imageSize{4, 4}, false},
		{t.Context(), wide, "image/png", imageSize{2000, 500}, false},
		{t.Context(), []byte{1, 2, 3}, "image/png", imageSize{}, false},
		{t.Context(), bigGIF, "image/gif", imageSize{}, false},
		{cancelled, wide, "image/png", imageSize{}, true},
		{t.Context(), pooled[:len(small)], "image/png", imageSize{8, 6}, false},
		{t.Context(), pooled[len(small):], "image/png", imageSize{8, 6}, false},
	}
	type outcome struct {
		image *PreparedImage
		err   error
	}
	results := make([]outcome, len(calls))
	goNow := make(chan struct{})
	var waiting sync.WaitGroup
	for i, call := range calls {
		waiting.Go(func() {
			<-goNow
			results[i].image, results[i].err = NativeImageProcessor(call.ctx, call.data, call.mime, v180NativeImageLimits)
		})
	}
	close(goNow)
	waiting.Wait()
	for i, want := range calls {
		out := results[i]
		if want.cancel {
			if out.image != nil || !errors.Is(out.err, context.Canceled) {
				t.Fatalf("cancelled call %d: image=%v err=%v", i, out.image != nil, out.err)
			}
			continue
		}
		if want.want == (imageSize{}) {
			if out.image != nil || out.err != nil {
				t.Fatalf("refused call %d: image=%v err=%v", i, out.image != nil, out.err)
			}
			continue
		}
		if out.err != nil || out.image == nil || out.image.MimeType != "image/png" ||
			(imageSize{out.image.Width, out.image.Height}) != want.want {
			t.Fatalf("unexpected result for call %d: image=%v err=%v", i, out.image != nil, out.err)
		}
		if want.mime == "image/bmp" && out.image.ConvertedFrom != "image/bmp" {
			t.Fatal("BMP conversion lost its source type")
		}
	}
	first, neighbour := results[5].image.Data, results[6].image.Data
	if !bytes.Equal(first, small) || !bytes.Equal(neighbour, small) {
		t.Fatal("concurrent passthrough changed the PNG contents")
	}
	first[0] ^= 0xff
	if !bytes.Equal(neighbour, small) || !bytes.Equal(pooled, before) {
		t.Fatal("returned output aliases a caller or another invocation")
	}
	good, err := NativeImageProcessor(t.Context(), bitmap.Bytes(), "image/bmp", v180NativeImageLimits)
	if err != nil || good == nil || good.MimeType != "image/png" || !bytes.Equal(good.Data, results[0].image.Data) {
		t.Fatalf("next burst differs after refusal: %v", err)
	}
}

type v180ImageContext struct{ context.Context }

//go:noinline
func v180NativeImageLifetimeWitness(t *testing.T) (weak.Pointer[byte], weak.Pointer[v180ImageContext], *PreparedImage) {
	t.Helper()
	ctx := &v180ImageContext{Context: t.Context()}
	input := fitPNG(t, 8, 6)
	out, err := NativeImageProcessor(ctx, input, "image/png", v180NativeImageLimits)
	if err != nil || out == nil || !bytes.Equal(out.Data, input) {
		t.Fatalf("passthrough preparation failed: %v", err)
	}
	return weak.Make(&input[0]), weak.Make(ctx), out
}

// An ownership control analogous to the source GC checks, without a WASM
// instance, a finalizer, an idle timer or an assertion about Go RSS.
func TestV180NativeImageReleasesInputAndContext(t *testing.T) {
	input, ctx, retained := v180NativeImageLifetimeWitness(t)
	for range 3 {
		runtime.GC()
	}
	if input.Value() != nil || ctx.Value() != nil {
		t.Fatalf("retained output kept input=%t or context=%t alive", input.Value() != nil, ctx.Value() != nil)
	}
	if len(retained.Data) == 0 {
		t.Fatal("output was not retained by the caller")
	}
	runtime.KeepAlive(retained)
}

type v180CancellingRaster struct {
	image.Image
	cancel context.CancelFunc
	reads  int
}

func (r *v180CancellingRaster) At(x, y int) color.Color {
	if r.reads == 0 {
		r.cancel()
	}
	r.reads++
	return r.Image.At(x, y)
}

// Cancellation is Go-specific: stop once a real resample has entered its
// first row, leave no partial fitted image, and keep the caller's raster usable.
func TestV180NativeImageCancelsDuringResample(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pixels := image.NewRGBA(image.Rect(0, 0, 16, 16))
	raster := &v180CancellingRaster{Image: pixels, cancel: cancel}
	encoder := &nativeImageEncoder{upright: raster}
	if err := encoder.shrink(ctx, imageSize{8, 8}); !errors.Is(err, context.Canceled) || raster.reads == 0 || encoder.current != nil {
		t.Fatalf("cancelled resample: reads=%d current=%v err=%v", raster.reads, encoder.current != nil, err)
	}
	fresh := &nativeImageEncoder{upright: pixels}
	if err := fresh.shrink(t.Context(), imageSize{8, 8}); err != nil || len(fresh.png()) == 0 {
		t.Fatalf("fresh resample after cancellation: %v", err)
	}
}

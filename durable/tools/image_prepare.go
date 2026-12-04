package tools

import (
	"bytes"
	"context"
	"errors"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
	"image"
)

// ImageLimits bounds dimensions and base64 characters (the upstream maxBase64
// contract), not raw encoded bytes. Zero chooses the default budget.
type ImageLimits struct {
	MaxWidth, MaxHeight, MaxBase64 int
	// JPEGQuality selects the first lossy encoding attempt (1..100).
	// Zero selects the pinned 80/70/55/40 ladder. An explicit override
	// keeps the legacy Go fallback sequence.
	JPEGQuality int
}
type PreparedImage struct {
	Data                          []byte
	MimeType                      string
	Width, Height                 int
	ConvertedFrom                 string
	OriginalWidth, OriginalHeight int
}

// PrepareImage is the strict file-preparation entry point: its MIME must match
// the decoded image. NativeImageProcessor is the provider-facing counterpart.
func PrepareImage(ctx context.Context, data []byte, mimeType string, limits ImageLimits) (PreparedImage, error) {
	return prepareImage(ctx, data, mimeType, limits, false)
}

func prepareImage(ctx context.Context, data []byte, mimeType string, limits ImageLimits, model bool) (PreparedImage, error) {
	if ctx == nil {
		return PreparedImage{}, errors.New("nil image context")
	}
	if e := ctx.Err(); e != nil {
		return PreparedImage{}, e
	}
	if len(data) == 0 || len(data) > MaxImageBytes {
		return PreparedImage{}, errors.New("image input outside byte limit")
	}
	if limits.MaxWidth < 0 || limits.MaxHeight < 0 || limits.MaxBase64 < 0 {
		return PreparedImage{}, errors.New("negative image limit")
	}
	if limits.MaxWidth == 0 {
		limits.MaxWidth = 2000
	}
	if limits.MaxHeight == 0 {
		limits.MaxHeight = 2000
	}
	if limits.MaxBase64 == 0 {
		limits.MaxBase64 = 9 << 19
	}
	if limits.JPEGQuality < 0 || limits.JPEGQuality > 100 {
		return PreparedImage{}, errors.New("image JPEG quality outside 1..100")
	}
	if animatedPNG(data) {
		return PreparedImage{}, errors.New("animated PNG is not supported")
	}
	config, format, e := image.DecodeConfig(bytes.NewReader(data))
	if e != nil || config.Width < 1 || config.Height < 1 || int64(config.Width)*int64(config.Height) > MaxImagePixels {
		return PreparedImage{}, errors.New("image cannot be decoded within pixel budget")
	}
	decoded, _, e := image.Decode(bytes.NewReader(data))
	if e != nil {
		return PreparedImage{}, errors.New("image cannot be decoded")
	}
	if e = ctx.Err(); e != nil {
		return PreparedImage{}, e
	}
	actual := "image/" + format
	if !model && actual != mimeType {
		return PreparedImage{}, errors.New("image MIME mismatch")
	}
	orientation := imageOrientation(data)
	upright := orientImageContext(ctx, decoded, orientation)
	if e = ctx.Err(); e != nil {
		return PreparedImage{}, e
	}
	from := imageSize{upright.Bounds().Dx(), upright.Bounds().Dy()}
	if actual == mimeType && mayReturnImageAsIs(data, mimeType, orientation, limits) && withinImageLimits(from, limits) {
		return PreparedImage{Data: append([]byte(nil), data...), Width: from.width, Height: from.height, MimeType: actual}, nil
	}
	first := fittedImageSize(from, limits)
	encoder := &nativeImageEncoder{upright: upright}
	if err := encoder.shrink(ctx, first); err != nil {
		return PreparedImage{}, err
	}
	result, err := encodeImageToFit(ctx, encoder, from, first, mimeType, limits)
	if err == nil && !model && orientation != 1 {
		// The older strict file API reports raw dimensions for orientation changes.
		result.OriginalWidth, result.OriginalHeight = config.Width, config.Height
	}
	return result, err
}

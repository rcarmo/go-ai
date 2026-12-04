package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"math"
)

type imageSize struct{ width, height int }

func mayReturnImageAsIs(data []byte, mime string, orientation int, limits ImageLimits) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return detectImageMime(data) == mime && orientation == 1 && base64.StdEncoding.EncodedLen(len(data)) <= limits.MaxBase64
	default:
		return false
	}
}

func withinImageLimits(size imageSize, limits ImageLimits) bool {
	return size.width <= limits.MaxWidth && size.height <= limits.MaxHeight
}

func fittedImageSize(size imageSize, limits ImageLimits) imageSize {
	scale := math.Min(1, math.Min(float64(limits.MaxWidth)/float64(size.width), float64(limits.MaxHeight)/float64(size.height)))
	return imageSize{max(1, int(math.Round(float64(size.width)*scale))), max(1, int(math.Round(float64(size.height)*scale)))}
}

// The codec starts at the fitted size. Returned bytes only have to survive
// until the next encode call; nil means the codec could not make that format.
type imageEncoder interface {
	shrink(context.Context, imageSize) error
	png() []byte
	jpeg(quality int) []byte
}

func encodeImageToFit(ctx context.Context, encoder imageEncoder, from, first imageSize, declared string, limits ImageLimits) (PreparedImage, error) {
	qualities := imageJPEGQualities(limits.JPEGQuality)
	// Use 0 for PNG. JPEG declarations try JPEG first; others try PNG first.
	if declared == "image/jpeg" {
		qualities = append(qualities, 0)
	} else {
		qualities = append([]int{0}, qualities...)
	}
	for size := first; ; size = (imageSize{max(1, size.width*3/4), max(1, size.height*3/4)}) {
		if err := ctx.Err(); err != nil {
			return PreparedImage{}, err
		}
		if size != first {
			if err := encoder.shrink(ctx, size); err != nil {
				return PreparedImage{}, err
			}
		}
		for _, quality := range qualities {
			var data []byte
			mime := "image/png"
			if quality == 0 {
				data = encoder.png()
			} else {
				mime = "image/jpeg"
				data = encoder.jpeg(quality)
			}
			if err := ctx.Err(); err != nil {
				return PreparedImage{}, err
			}
			if len(data) == 0 || base64.StdEncoding.EncodedLen(len(data)) > limits.MaxBase64 {
				continue
			}
			result := PreparedImage{Data: bytes.Clone(data), MimeType: mime, Width: size.width, Height: size.height}
			if declared != mime {
				result.ConvertedFrom = declared
			}
			if size != from {
				result.OriginalWidth, result.OriginalHeight = from.width, from.height
			}
			return result, nil
		}
		if size == (imageSize{1, 1}) {
			return PreparedImage{}, errors.New("image cannot fit base64 limit")
		}
	}
}

type nativeImageEncoder struct {
	upright image.Image
	current image.Image
	output  bytes.Buffer
}

func (e *nativeImageEncoder) shrink(ctx context.Context, size imageSize) error {
	// Each retry starts with the upright original, not the previous downsample.
	raster, err := resizeLanczos3(ctx, e.upright, size.width, size.height)
	if err == nil {
		e.current = raster
	}
	return err
}
func (e *nativeImageEncoder) png() []byte {
	e.output.Reset()
	if err := png.Encode(&e.output, e.current); err != nil {
		return nil
	}
	return e.output.Bytes()
}
func (e *nativeImageEncoder) jpeg(quality int) []byte {
	e.output.Reset()
	if err := jpeg.Encode(&e.output, e.current, &jpeg.Options{Quality: quality}); err != nil {
		return nil
	}
	return e.output.Bytes()
}

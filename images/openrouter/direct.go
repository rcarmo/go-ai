package openrouter

import (
	"errors"
	"strings"

	goai "github.com/rcarmo/go-ai"
	"github.com/rcarmo/go-ai/images"
)

func buildDirectImagesPayload(model *images.ImagesModel, ctx images.ImagesContext, opts *images.ImagesOptions) (map[string]any, error) {
	var promptParts []string
	var references []any
	for _, item := range ctx.Input {
		if item.Type == "text" {
			promptParts = append(promptParts, goai.SanitizeSurrogates(item.Text))
		} else {
			references = append(references, imageURLInput(item))
		}
	}
	prompt := strings.TrimSpace(strings.Join(promptParts, "\n\n"))
	if prompt == "" {
		//lint:ignore ST1005 Preserve the pinned OpenRouter image diagnostic.
		return nil, errors.New("Image generation request requires a text prompt")
	}
	payload := map[string]any{"model": model.ID, "prompt": prompt, "response_format": "b64_json"}
	if len(references) != 0 {
		payload["input_references"] = references
	}
	if opts != nil {
		if opts.AspectRatio != nil && *opts.AspectRatio != "" {
			payload["aspect_ratio"] = *opts.AspectRatio
		}
		if opts.Size != nil && *opts.Size != "" {
			payload["resolution"] = *opts.Size
		}
	}
	return payload, nil
}

func parseDirectImagesResponse(body map[string]any, model *images.ImagesModel, out *images.AssistantImages) {
	if usage, ok := body["usage"].(map[string]any); ok {
		out.Usage = parseOpenRouterImageUsage(usage, model, true)
	}
	if message := imageChoiceError(body["error"]); message != "" {
		failImageResult(out, message)
		return
	}
	rows, _ := body["data"].([]any)
	if len(rows) == 0 {
		failImageResult(out, "Provider returned no images")
		return
	}
	imagesOut := make([]images.ImageOutput, 0, len(rows))
	for _, row := range rows {
		item, _ := row.(map[string]any)
		data, _ := item["b64_json"].(string)
		if data == "" {
			continue
		}
		if inline, ok := parseImageDataURL(data); ok {
			imagesOut = append(imagesOut, inline)
			continue
		}
		mediaType, _ := item["media_type"].(string)
		mediaType = strings.TrimSpace(mediaType)
		if mediaType == "" {
			failImageResult(out, "Provider returned an image without a media type")
			return
		}
		imagesOut = append(imagesOut, images.ImageOutput{Type: "image", MimeType: mediaType, Data: data})
	}
	if len(imagesOut) == 0 {
		failImageResult(out, "Provider returned no inline image data")
		return
	}
	out.Output = imagesOut
}

package goai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OpenRouterCatalogOptions keeps discovery/persistence scoped to the credential
// and endpoint. Stores contain models and an opaque scope ID, never the key.
// AllowNetwork=false loads only this scope's last known catalog or its baseline.
// Supply a durable ModelsStore to retain the catalog across process restarts.
type OpenRouterCatalogOptions struct {
	BaseURL      string
	Client       *http.Client
	Store        ModelsStore
	AllowNetwork bool
}

func openRouterCatalogScope(base, key string) (Provider, error) {
	u, e := url.Parse(base)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid OpenRouter catalog endpoint")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	sum := sha256.Sum256([]byte(u.String() + "\x00" + key))
	return Provider("openrouter-scope-" + hex.EncodeToString(sum[:])), nil
}

// ResolveOpenRouterCatalog is the chat-only view of ResolveOpenRouterModelEntry.
func ResolveOpenRouterCatalog(ctx context.Context, key string, baseline []*Model, options OpenRouterCatalogOptions) ([]*Model, error) {
	entry, err := ResolveOpenRouterModelEntry(ctx, key, &ModelsStoreEntry{Models: baseline}, options)
	if err != nil {
		return nil, err
	}
	return entry.Models, nil
}

// ResolveOpenRouterModelEntry loads and optionally refreshes a credential-scoped
// catalog without modifying the global registry. A failed refresh leaves the
// stored catalog intact. Legacy chat-only entries do not hide non-chat models.
func ResolveOpenRouterModelEntry(ctx context.Context, key string, baseline *ModelsStoreEntry, options OpenRouterCatalogOptions) (*ModelsStoreEntry, error) {
	if ctx == nil {
		return nil, fmt.Errorf("nil catalog context")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	base := options.BaseURL
	if base == "" {
		base = openRouterCatalogBaseURL
	}
	scope, e := openRouterCatalogScope(base, key)
	if e != nil {
		return nil, e
	}
	if baseline == nil {
		baseline = &ModelsStoreEntry{}
	}
	current := cloneModelsStoreEntry(baseline)
	if key == "" {
		return current, nil
	}
	if options.Store != nil {
		entry, e := options.Store.Read(scope)
		if e != nil {
			return nil, fmt.Errorf("OpenRouter catalog store read: %w", e)
		}
		if entry != nil {
			current = cloneModelsStoreEntry(entry)
			fillOpenRouterNonChat(current, baseline)
		}
	}
	if !options.AllowNetwork {
		return current, nil
	}
	updated, e := PersonalizeOpenRouterModelEntry(ctx, options.Client, base, key, baseline)
	if e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	// A caller that only has a chat baseline must not erase previously stored
	// image or classifier rows. An explicit empty typed list still replaces it.
	fillOpenRouterNonChat(updated, current)
	if options.Store != nil {
		snapshot := &ModelsStoreEntry{
			Models: updated.Models, ImageModels: updated.ImageModels, ClassifierModels: updated.ClassifierModels,
			CheckedAt: time.Now().UnixMilli(),
		}
		if e = options.Store.Write(scope, cloneModelsStoreEntry(snapshot)); e != nil {
			return nil, fmt.Errorf("OpenRouter catalog store write: %w", e)
		}
	}
	return updated, nil
}

func fillOpenRouterNonChat(dst, fallback *ModelsStoreEntry) {
	if dst.ImageModels == nil {
		dst.ImageModels = copyCatalogModels(fallback.ImageModels, cloneImageModel, nil)
	}
	if dst.ClassifierModels == nil {
		dst.ClassifierModels = copyCatalogModels(fallback.ClassifierModels, cloneClassifierModel, nil)
	}
}

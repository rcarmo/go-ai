package oauth

import (
	"context"
	"fmt"
	"net/http"

	goai "github.com/rcarmo/go-ai"
)

// RuntimeCredentials is the provider-specific credential material needed to
// call go-ai after an OAuth login or refresh.
type RuntimeCredentials struct {
	// Credentials are the original or refreshed credentials. Persist this value
	// if it differs from the caller's stored credentials.
	Credentials *Credentials
	// APIKey is the bearer/API token to pass in goai.StreamOptions.APIKey.
	APIKey string
	// Models is the built-in model registry filtered/modified by the OAuth
	// provider. For GitHub Copilot this applies account availability and token
	// derived base URLs.
	Models []*goai.Model
	// ImageModels is the credential-specific image catalog, when available.
	ImageModels []*goai.ImageModel
	// ClassifierModels is the credential-specific classifier catalog. ChatGPT
	// OAuth runtimes omit OpenAI Decisions, which accepts API keys only.
	ClassifierModels []*goai.ClassifierModel

	authorization string
}

// StreamOptions returns the runtime's API key and provider-specific authentication headers.
func (r *RuntimeCredentials) StreamOptions() *goai.StreamOptions {
	if r == nil {
		return &goai.StreamOptions{}
	}
	opts := &goai.StreamOptions{APIKey: r.APIKey}
	if r.authorization != "" {
		opts.Headers = map[string]string{"Authorization": r.authorization}
	}
	return opts
}

// ModelPickerItems returns stable provider/id labels for a UI model picker.
func (r *RuntimeCredentials) ModelPickerItems(provider goai.Provider) []string {
	if r == nil {
		return nil
	}
	return goai.ModelPickerItems(r.Models, provider)
}

// FindModel resolves a UI/storage model reference against this runtime's
// filtered model list.
func (r *RuntimeCredentials) FindModel(ref goai.ModelRef) *goai.Model {
	if r == nil {
		return nil
	}
	return goai.FindModelByRef(r.Models, ref)
}

// SelectModel resolves a provider/id string from a UI picker or persisted
// setting against this runtime's filtered model list.
func (r *RuntimeCredentials) SelectModel(selection string) (*goai.Model, error) {
	ref, err := goai.ParseModelRef(selection)
	if err != nil {
		return nil, err
	}
	model := r.FindModel(ref)
	if model == nil {
		return nil, fmt.Errorf("model %q is not available", selection)
	}
	return model, nil
}

// SwitchContextForModel transforms a conversation for a selected runtime model.
func (r *RuntimeCredentials) SwitchContextForModel(ctx *goai.Context, model *goai.Model) *goai.Context {
	return goai.SwitchModel(ctx, model)
}

// RuntimeForAPIKey exposes only this provider's API-key-capable native catalogs.
// It does not log in or reinterpret an OAuth bearer token as an API key.
func RuntimeForAPIKey(provider goai.Provider, apiKey string) (*RuntimeCredentials, error) {
	if apiKey == "" {
		return nil, goai.NewModelsError(goai.ModelsErrorAuth, "API key is required", nil)
	}
	goai.RegisterBuiltinModels()
	goai.RegisterBuiltinClassifierModels()
	runtime := &RuntimeCredentials{
		APIKey: apiKey, Models: goai.ListModels(provider), ClassifierModels: goai.ListClassifierModels(goai.ClassifierProvider(provider)),
	}
	if provider == goai.ProviderOpenRouter {
		goai.RegisterBuiltinImageModels()
		runtime.ImageModels = goai.ListImageModels(goai.ImageProviderOpenRouter)
	}
	return runtime, nil
}

// RuntimeForAPIKeyContext discovers a detached, key-scoped OpenRouter catalog.
// RuntimeForAPIKey remains offline; classifiers/images keep separate catalogs.
func RuntimeForAPIKeyContext(ctx context.Context, id, key, baseURL string, client *http.Client) (*RuntimeCredentials, error) {
	return RuntimeForAPIKeyWithCatalog(ctx, id, key, goai.OpenRouterCatalogOptions{BaseURL: baseURL, Client: client, AllowNetwork: true})
}

// RuntimeForAPIKeyWithCatalog supports caller-owned offline catalog persistence.
func RuntimeForAPIKeyWithCatalog(ctx context.Context, id, key string, options goai.OpenRouterCatalogOptions) (*RuntimeCredentials, error) {
	runtime, err := RuntimeForAPIKey(goai.Provider(id), key)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, fmt.Errorf("nil runtime context")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if id == "openrouter" {
		err = runtime.resolveOpenRouterCatalog(ctx, options)
	}
	if err != nil {
		return nil, err
	}
	return runtime, nil
}

// RuntimeForProvider refreshes OAuth credentials if needed, extracts the API
// key and returns provider-adjusted models for goai.Stream/Complete.
func RuntimeForProvider(id string, creds *Credentials) (*RuntimeCredentials, error) {
	return RuntimeForProviderContext(context.Background(), id, creds)
}

func RuntimeForProviderContext(ctx context.Context, id string, creds *Credentials) (*RuntimeCredentials, error) {
	return RuntimeForProviderWithCatalog(ctx, id, creds, goai.OpenRouterCatalogOptions{AllowNetwork: true})
}

// RuntimeForProviderWithCatalog allows regional/offline OpenRouter discovery
// after normal credential admission/refresh, with the same key-scoped store.
func RuntimeForProviderWithCatalog(ctx context.Context, id string, creds *Credentials, options goai.OpenRouterCatalogOptions) (*RuntimeCredentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	provider := GetProvider(id)
	if provider == nil {
		return nil, goai.NewModelsError(goai.ModelsErrorAuth, fmt.Sprintf("OAuth provider %q not registered", id), nil)
	}
	updated, apiKey, err := GetAPIKeyWithContext(ctx, id, creds)
	if err != nil {
		return nil, err
	}
	goai.RegisterBuiltinModels()
	if dynamic, ok := provider.(interface {
		goai.DynamicModelProvider
		SetRuntimeCredentials(*Credentials)
	}); ok {
		dynamic.SetRuntimeCredentials(updated)
		if !hasDynamicModelCatalog(dynamic) && updated != nil && updated.Refresh != "" {
			refreshed, err := refreshTokenWithContext(ctx, provider, updated)
			if err != nil {
				return nil, err
			}
			if refreshed != nil {
				updated = refreshed
				apiKey = provider.GetAPIKey(updated)
				dynamic.SetRuntimeCredentials(updated)
			}
		}
		goai.RegisterDynamicModelProvider(dynamic)
		result := goai.RefreshModels(ctx, true)
		if result.Aborted {
			return nil, goai.NewModelsError(goai.ModelsErrorModelSource, fmt.Sprintf("model refresh cancelled for %s", id), ctx.Err())
		}
		if err := result.Errors[goai.Provider(id)]; err != nil {
			return nil, err
		}
	}
	models := provider.ModifyModels(goai.ListModels(""), updated)
	goai.RegisterBuiltinClassifierModels()
	classifiers := goai.ListClassifierModels(goai.ClassifierProvider(id))
	if id == "github-copilot" {
		if available := availableCopilotCredentialSet(updated, "availableClassifierModelIds"); available != nil {
			selected := make([]*goai.ClassifierModel, 0, len(classifiers))
			for _, model := range classifiers {
				if available[model.ID] {
					selected = append(selected, model)
				}
			}
			classifiers = selected
		}
	}
	// openai-chatgpt credentials modify the OpenAI chat catalog only; they
	// must never make Decisions classifiers available.
	if id == "openai-chatgpt" || id == "openai-codex" {
		classifiers = nil
	}
	runtime := &RuntimeCredentials{Credentials: updated, APIKey: apiKey, Models: models, ClassifierModels: classifiers}
	if id == string(goai.ProviderGoogleAIUltra) {
		runtime.authorization = "Bearer " + apiKey
	}
	if id == "openrouter" {
		var selected []*goai.Model
		for _, model := range models {
			if model != nil && model.Provider == goai.ProviderOpenRouter {
				selected = append(selected, model)
			}
		}
		runtime.Models = selected
		goai.RegisterBuiltinImageModels()
		runtime.ImageModels = goai.ListImageModels(goai.ImageProviderOpenRouter)
		if err := runtime.resolveOpenRouterCatalog(ctx, options); err != nil {
			return nil, err
		}
	}
	return runtime, nil
}

func (r *RuntimeCredentials) resolveOpenRouterCatalog(ctx context.Context, options goai.OpenRouterCatalogOptions) error {
	entry, err := goai.ResolveOpenRouterModelEntry(ctx, r.APIKey, &goai.ModelsStoreEntry{
		Models: r.Models, ImageModels: r.ImageModels, ClassifierModels: r.ClassifierModels,
	}, options)
	if err == nil {
		r.Models, r.ImageModels, r.ClassifierModels = entry.Models, entry.ImageModels, entry.ClassifierModels
	}
	return err
}

// RuntimeForGitHubCopilot is a convenience wrapper around RuntimeForProvider
// for the GitHub Copilot OAuth provider.
func RuntimeForGitHubCopilot(creds *Credentials) (*RuntimeCredentials, error) {
	return RuntimeForProvider("github-copilot", creds)
}

func hasDynamicModelCatalog(provider goai.DynamicModelProvider) bool {
	if typed, ok := provider.(goai.DynamicModelStaticEntryProvider); ok {
		entry := typed.StaticModelEntry()
		return entry != nil && (len(entry.Models) > 0 || len(entry.ImageModels) > 0 || len(entry.ClassifierModels) > 0)
	}
	return len(provider.StaticModels()) > 0
}

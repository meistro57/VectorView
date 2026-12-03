package main

import (
	"context"
	"fmt"
	"strings"
)

const (
	embedProviderOpenRouter = "openrouter"
	embedProviderOpenAI     = "openai"
	embedProviderOllama     = "ollama"
)

// embeddingPlan is the resolved provider/model/dimension triple used to embed a
// semantic query for one collection.
type embeddingPlan struct {
	Provider string
	Model    string
	Dims     int
}

// embeddingPlanInputs carries everything resolveEmbeddingPlan needs so the
// decision can be tested without touching Qdrant.
type embeddingPlanInputs struct {
	RequestedProvider string
	RequestedModel    string
	RequestedDims     int

	DetectedProvider string
	DetectedModel    string
	DetectedDims     int

	ConfiguredProvider string

	OpenRouterModel string
	OpenAIModel     string
	OllamaModel     string
}

// resolveEmbeddingPlan picks the provider, model and output dimensions for a
// query. Precedence is: per-request override, VECTORVIEW_SEMANTIC_PROVIDER (when
// set to a concrete provider), collection payload metadata, then the dimension
// defaults. The dimensions are always pinned to the collection's stored vector
// size (or an explicit request) so Gemini Embedding 2 through OpenRouter can
// serve collections of any size.
func resolveEmbeddingPlan(in embeddingPlanInputs) embeddingPlan {
	plan := embeddingPlan{Dims: in.DetectedDims}
	if in.RequestedDims > 0 {
		plan.Dims = in.RequestedDims
	}

	requested := strings.ToLower(strings.TrimSpace(in.RequestedProvider))
	auto := requested == "" || requested == "auto"

	provider := requested
	if auto {
		switch {
		case in.ConfiguredProvider != "" && in.ConfiguredProvider != "auto":
			provider = in.ConfiguredProvider
		case in.DetectedProvider != "":
			provider = in.DetectedProvider
		default:
			provider = defaultEmbeddingProvider(plan.Dims)
		}
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	plan.Provider = provider

	requestedModel := strings.TrimSpace(in.RequestedModel)
	switch {
	case requestedModel != "":
		plan.Model = requestedModel
	case in.DetectedModel != "" && provider == in.DetectedProvider:
		plan.Model = in.DetectedModel
	case provider == embedProviderOpenRouter:
		plan.Model = in.OpenRouterModel
	case provider == embedProviderOpenAI:
		plan.Model = in.OpenAIModel
	default:
		plan.Model = in.OllamaModel
	}
	return plan
}

func defaultEmbeddingProvider(dims int) string {
	switch dims {
	case 3072:
		return embedProviderOpenRouter
	case 1536:
		return embedProviderOpenAI
	default:
		return embedProviderOllama
	}
}

func embeddingProviderLabel(provider string) string {
	switch provider {
	case embedProviderOpenRouter:
		return "OpenRouter"
	case embedProviderOpenAI:
		return "OpenAI"
	default:
		return "Ollama"
	}
}

func validateEmbeddingDims(plan embeddingPlan, collection string, got int) error {
	if plan.Dims <= 0 || got == plan.Dims {
		return nil
	}
	return fmt.Errorf(
		"provider %s (%s) returned %d dimensions but collection %q stores %d; pass a matching provider/model/dimensions or re-embed the collection with Gemini Embedding 2",
		embeddingProviderLabel(plan.Provider), plan.Model, got, collection, plan.Dims,
	)
}

func (s *server) embeddingPlanFor(ctx context.Context, collection, requestedProvider, requestedModel string, requestedDims int) embeddingPlan {
	detectedProvider, detectedModel, detectedDims := s.q.detectCollectionEmbedding(ctx, collection)
	return resolveEmbeddingPlan(embeddingPlanInputs{
		RequestedProvider:  requestedProvider,
		RequestedModel:     requestedModel,
		RequestedDims:      requestedDims,
		DetectedProvider:   detectedProvider,
		DetectedModel:      detectedModel,
		DetectedDims:       detectedDims,
		ConfiguredProvider: s.semanticProvider,
		OpenRouterModel:    s.openrouterModel,
		OpenAIModel:        s.openaiModel,
		OllamaModel:        s.embedModel,
	})
}

func (s *server) embeddingReadinessError(plan embeddingPlan) error {
	switch plan.Provider {
	case embedProviderOpenRouter:
		if strings.TrimSpace(s.openrouterKey) == "" {
			return fmt.Errorf(
				"collection needs %s via OpenRouter but OPENROUTER_API_KEY is not set (add it to .env or the environment)",
				plan.Model,
			)
		}
	case embedProviderOpenAI:
		if strings.TrimSpace(s.openaiKey) == "" {
			return fmt.Errorf(
				"collection needs %s via OpenAI but OPENAI_API_KEY is not set (set it, or re-embed the collection with Gemini Embedding 2 and query it through OpenRouter)",
				plan.Model,
			)
		}
	}
	return nil
}

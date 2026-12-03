package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveEmbeddingPlan(t *testing.T) {
	base := embeddingPlanInputs{
		OpenRouterModel: "google/gemini-embedding-2",
		OpenAIModel:     "text-embedding-3-small",
		OllamaModel:     "nomic-embed-text",
	}

	cases := []struct {
		name string
		in   embeddingPlanInputs
		want embeddingPlan
	}{
		{
			name: "detected openrouter metadata wins",
			in: embeddingPlanInputs{
				OpenRouterModel:  base.OpenRouterModel,
				OpenAIModel:      base.OpenAIModel,
				OllamaModel:      base.OllamaModel,
				DetectedProvider: "openrouter",
				DetectedModel:    "google/gemini-embedding-2-preview",
				DetectedDims:     3072,
			},
			want: embeddingPlan{Provider: "openrouter", Model: "google/gemini-embedding-2-preview", Dims: 3072},
		},
		{
			name: "detected ollama metadata wins",
			in: embeddingPlanInputs{
				OpenRouterModel:  base.OpenRouterModel,
				OpenAIModel:      base.OpenAIModel,
				OllamaModel:      base.OllamaModel,
				DetectedProvider: "ollama",
				DetectedModel:    "embeddinggemma",
				DetectedDims:     768,
			},
			want: embeddingPlan{Provider: "ollama", Model: "embeddinggemma", Dims: 768},
		},
		{
			name: "3072 without metadata defaults to openrouter gemini",
			in: embeddingPlanInputs{
				OpenRouterModel: base.OpenRouterModel,
				OpenAIModel:     base.OpenAIModel,
				OllamaModel:     base.OllamaModel,
				DetectedDims:    3072,
			},
			want: embeddingPlan{Provider: "openrouter", Model: "google/gemini-embedding-2", Dims: 3072},
		},
		{
			name: "1536 without metadata defaults to openai",
			in: embeddingPlanInputs{
				OpenRouterModel: base.OpenRouterModel,
				OpenAIModel:     base.OpenAIModel,
				OllamaModel:     base.OllamaModel,
				DetectedDims:    1536,
			},
			want: embeddingPlan{Provider: "openai", Model: "text-embedding-3-small", Dims: 1536},
		},
		{
			name: "768 without metadata defaults to ollama",
			in: embeddingPlanInputs{
				OpenRouterModel: base.OpenRouterModel,
				OpenAIModel:     base.OpenAIModel,
				OllamaModel:     base.OllamaModel,
				DetectedDims:    768,
			},
			want: embeddingPlan{Provider: "ollama", Model: "nomic-embed-text", Dims: 768},
		},
		{
			name: "requested provider and dimensions override detection",
			in: embeddingPlanInputs{
				RequestedProvider: "openrouter",
				RequestedDims:     768,
				OpenRouterModel:   base.OpenRouterModel,
				OpenAIModel:       base.OpenAIModel,
				OllamaModel:       base.OllamaModel,
				DetectedProvider:  "ollama",
				DetectedModel:     "embeddinggemma",
				DetectedDims:      768,
			},
			want: embeddingPlan{Provider: "openrouter", Model: "google/gemini-embedding-2", Dims: 768},
		},
		{
			name: "configured provider used when collection is silent",
			in: embeddingPlanInputs{
				ConfiguredProvider: "openrouter",
				OpenRouterModel:    base.OpenRouterModel,
				OpenAIModel:        base.OpenAIModel,
				OllamaModel:        base.OllamaModel,
				DetectedDims:       768,
			},
			want: embeddingPlan{Provider: "openrouter", Model: "google/gemini-embedding-2", Dims: 768},
		},
		{
			name: "configured provider overrides detected metadata",
			in: embeddingPlanInputs{
				ConfiguredProvider: "openrouter",
				OpenRouterModel:    base.OpenRouterModel,
				OpenAIModel:        base.OpenAIModel,
				OllamaModel:        base.OllamaModel,
				DetectedProvider:   "ollama",
				DetectedModel:      "embeddinggemma",
				DetectedDims:       768,
			},
			want: embeddingPlan{Provider: "openrouter", Model: "google/gemini-embedding-2", Dims: 768},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveEmbeddingPlan(tc.in)
			if got != tc.want {
				t.Errorf("resolveEmbeddingPlan() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestValidateEmbeddingDims(t *testing.T) {
	plan := embeddingPlan{Provider: "openrouter", Model: "google/gemini-embedding-2", Dims: 3072}
	if err := validateEmbeddingDims(plan, "frontpocket_memory", 3072); err != nil {
		t.Fatalf("matching dims rejected: %v", err)
	}
	err := validateEmbeddingDims(plan, "frontpocket_memory", 768)
	if err == nil {
		t.Fatal("expected dimension mismatch error")
	}
	for _, want := range []string{"768", "3072", "frontpocket_memory", "Gemini Embedding 2"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
	if err := validateEmbeddingDims(embeddingPlan{Dims: 0}, "unknown", 99); err != nil {
		t.Errorf("unknown collection dims should not fail: %v", err)
	}
}

func TestEmbeddingReadinessError(t *testing.T) {
	app := &server{}
	if err := app.embeddingReadinessError(embeddingPlan{Provider: "openrouter", Model: "google/gemini-embedding-2"}); err == nil {
		t.Fatal("expected missing OPENROUTER_API_KEY error")
	} else if !strings.Contains(err.Error(), "OPENROUTER_API_KEY") {
		t.Errorf("error %q does not name OPENROUTER_API_KEY", err)
	}

	app.openrouterKey = "test-key"
	if err := app.embeddingReadinessError(embeddingPlan{Provider: "openrouter", Model: "google/gemini-embedding-2"}); err != nil {
		t.Fatalf("configured OpenRouter rejected: %v", err)
	}

	if err := app.embeddingReadinessError(embeddingPlan{Provider: "openai", Model: "text-embedding-3-small"}); err == nil {
		t.Fatal("expected missing OPENAI_API_KEY error")
	}
	if err := app.embeddingReadinessError(embeddingPlan{Provider: "ollama", Model: "nomic-embed-text"}); err != nil {
		t.Fatalf("ollama should not require a key: %v", err)
	}
}

func TestEmbeddingPlanForUsesCollectionMetadata(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/points/scroll") {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"result": map[string]interface{}{
					"points": []map[string]interface{}{{
						"id": "p1",
						"payload": map[string]interface{}{
							"embedding_provider":   "openrouter",
							"embedding_model":      "google/gemini-embedding-2",
							"embedding_dimensions": 3072,
						},
					}},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"result": map[string]interface{}{
				"config": map[string]interface{}{
					"params": map[string]interface{}{
						"vectors": map[string]interface{}{"size": 3072},
					},
				},
			},
		})
	}))
	defer upstream.Close()

	app := &server{
		q:                newQdrant(upstream.URL, ""),
		semanticProvider: "auto",
		openrouterModel:  "google/gemini-embedding-2",
		openaiModel:      "text-embedding-3-small",
		embedModel:       "nomic-embed-text",
	}
	plan := app.embeddingPlanFor(context.Background(), "frontpocket_memory", "", "", 0)
	if plan.Provider != "openrouter" || plan.Model != "google/gemini-embedding-2" || plan.Dims != 3072 {
		t.Errorf("plan = %+v, want openrouter/google/gemini-embedding-2/3072", plan)
	}
}

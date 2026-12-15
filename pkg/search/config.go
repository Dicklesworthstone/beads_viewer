package search

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Dicklesworthstone/beads_viewer/internal/env"
)

// EmbeddingConfigFromEnv reads semantic embedding configuration from environment variables.
//
// Supported variables:
//   - BV_SEMANTIC_EMBEDDER: embedding provider (default: "hash")
//   - BV_SEMANTIC_MODEL: model identifier (provider-specific, optional)
//   - BV_SEMANTIC_DIM: embedding dimension (provider default if unset/invalid)
//   - BV_SEMANTIC_ALLOW_NETWORK: explicit opt-in ("1"/"true") for network access
//   - BV_SEMANTIC_PYTHON: Python executable for python-sentence-transformers
//   - BV_OPENAI_API_KEY / OPENAI_API_KEY: API key for openai (read only when provider=openai)
//   - BV_OPENAI_BASE_URL: OpenAI-compatible API base URL (read only when provider=openai)
func EmbeddingConfigFromEnv() EmbeddingConfig {
	provider := strings.ToLower(strings.TrimSpace(env.SemanticEmbedder.Get()))
	cfg := EmbeddingConfig{
		Provider:     Provider(provider),
		Model:        strings.TrimSpace(env.SemanticModel.Get()),
		AllowNetwork: env.SemanticAllowNetwork.Bool(),
	}
	if dimStr := env.SemanticDim.Get(); dimStr != "" {
		if dim, err := strconv.Atoi(dimStr); err == nil {
			cfg.Dim = dim
		}
	}
	if cfg.Provider == "" {
		cfg.Provider = ProviderHash
	}
	switch cfg.Provider {
	case ProviderPythonSentenceTransformers:
		cfg.PythonBin = strings.TrimSpace(env.SemanticPython.Get())
	case ProviderOpenAI:
		cfg.APIKey = strings.TrimSpace(env.SemanticOpenAIAPIKey.Get())
		if cfg.APIKey == "" {
			cfg.APIKey = strings.TrimSpace(env.OpenAIAPIKey.Get())
		}
		cfg.BaseURL = strings.TrimSpace(env.SemanticOpenAIBaseURL.Get())
	}
	return cfg.Normalized()
}

// NewEmbedderFromConfig constructs an Embedder for the given configuration.
func NewEmbedderFromConfig(cfg EmbeddingConfig) (Embedder, error) {
	cfg = cfg.Normalized()
	switch cfg.Provider {
	case "", ProviderHash:
		return NewHashEmbedderWithModel(cfg.Dim, cfg.Model), nil
	case ProviderPythonSentenceTransformers:
		return NewPythonSentenceTransformersEmbedder(cfg)
	case ProviderOpenAI:
		return NewOpenAIEmbedder(cfg)
	default:
		return nil, fmt.Errorf("unknown semantic embedder %q; expected %q, %q, or %q",
			cfg.Provider, ProviderHash, ProviderPythonSentenceTransformers, ProviderOpenAI)
	}
}

// SearchMode defines the search ranking mode.
type SearchMode string

const (
	SearchModeText   SearchMode = "text"
	SearchModeHybrid SearchMode = "hybrid"
)

const (
	EnvSearchMode    = "BV_SEARCH_MODE"
	EnvSearchPreset  = "BV_SEARCH_PRESET"
	EnvSearchWeights = "BV_SEARCH_WEIGHTS"
)

// SearchConfig captures hybrid search configuration from env or flags.
type SearchConfig struct {
	Mode       SearchMode
	Preset     PresetName
	HasPreset  bool
	Weights    Weights
	HasWeights bool
}

// SearchConfigFromEnv reads hybrid search configuration from environment variables.
// Defaults: mode=text, preset=default.
func SearchConfigFromEnv() (SearchConfig, error) {
	return ParseSearchConfig(env.SearchMode.Get(), env.SearchPreset.Get(), env.SearchWeights.Get())
}

// ParseSearchConfig validates effective values after the caller resolves their
// source precedence. Empty values use the normal defaults.
func ParseSearchConfig(modeValue, presetValue, weightsValue string) (SearchConfig, error) {
	cfg := SearchConfig{
		Mode:   SearchModeText,
		Preset: PresetDefault,
	}

	modeSet := false
	if mode := strings.TrimSpace(modeValue); mode != "" {
		switch SearchMode(strings.ToLower(mode)) {
		case SearchModeText, SearchModeHybrid:
			cfg.Mode = SearchMode(strings.ToLower(mode))
			modeSet = true
		default:
			return SearchConfig{}, fmt.Errorf("invalid search mode: %q (expected text|hybrid)", mode)
		}
	}

	if preset := strings.TrimSpace(presetValue); preset != "" {
		name := PresetName(strings.ToLower(preset))
		if _, err := GetPreset(name); err != nil {
			return SearchConfig{}, err
		}
		cfg.Preset = name
		cfg.HasPreset = true
		// A preset only affects hybrid ranking: setting one implies hybrid
		// mode unless the mode was pinned explicitly (text-only implies text).
		switch {
		case name == PresetTextOnly:
			if !modeSet {
				cfg.Mode = SearchModeText
			}
		case !modeSet:
			cfg.Mode = SearchModeHybrid
		case cfg.Mode == SearchModeText:
			return SearchConfig{}, fmt.Errorf("search preset %q needs hybrid mode; use hybrid mode or the text-only preset", preset)
		}
	}

	if raw := strings.TrimSpace(weightsValue); raw != "" {
		weights, err := ParseWeightsJSON(raw)
		if err != nil {
			return SearchConfig{}, err
		}
		cfg.Weights = weights
		cfg.HasWeights = true
		// Custom weights only affect hybrid ranking: setting them implies hybrid
		// mode unless text mode was pinned explicitly.
		switch {
		case !modeSet:
			cfg.Mode = SearchModeHybrid
		case cfg.Mode == SearchModeText:
			return SearchConfig{}, fmt.Errorf("search weights need hybrid mode; use hybrid mode or unset %s", EnvSearchMode)
		}
	}

	return cfg, nil
}

// ParseWeightsJSON parses a JSON string into Weights, enforcing required keys.
func ParseWeightsJSON(raw string) (Weights, error) {
	var payload map[string]float64
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return Weights{}, fmt.Errorf("invalid weights JSON: %w", err)
	}

	required := []string{"text", "pagerank", "status", "impact", "priority", "recency"}
	for _, key := range required {
		if _, ok := payload[key]; !ok {
			return Weights{}, fmt.Errorf("weights JSON missing %q", key)
		}
	}
	for key := range payload {
		if !isWeightKey(key) {
			return Weights{}, fmt.Errorf("weights JSON has unknown key %q", key)
		}
	}

	weights := Weights{
		TextRelevance: payload["text"],
		PageRank:      payload["pagerank"],
		Status:        payload["status"],
		Impact:        payload["impact"],
		Priority:      payload["priority"],
		Recency:       payload["recency"],
	}

	if err := weights.Validate(); err != nil {
		return Weights{}, err
	}

	return weights, nil
}

func isWeightKey(key string) bool {
	switch key {
	case "text", "pagerank", "status", "impact", "priority", "recency":
		return true
	default:
		return false
	}
}

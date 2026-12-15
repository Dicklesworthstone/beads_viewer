package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxOpenAIResponseBytes = 64 << 20 // 64 MiB safety ceiling for embedding payloads
	maxOpenAIErrorBytes    = 4 << 10  // 4 KiB error snippet cap
	defaultOpenAITimeout   = 30 * time.Second
)

// OpenAIEmbedder generates dense embeddings via an opt-in OpenAI-compatible HTTP API.
//
// Network use is strictly opt-in: construction refuses unless AllowNetwork is
// true (BV_SEMANTIC_ALLOW_NETWORK=1) and API credentials are explicitly supplied.
type OpenAIEmbedder struct {
	model      string
	dim        int
	apiKey     string
	endpoint   string
	httpClient *http.Client
}

// NewOpenAIEmbedder validates opt-in network authorization, credentials, and
// endpoint configuration before returning an embedder.
func NewOpenAIEmbedder(cfg EmbeddingConfig) (*OpenAIEmbedder, error) {
	cfg = cfg.Normalized()
	if !cfg.AllowNetwork {
		return nil, fmt.Errorf("openai semantic embedder requires explicit network opt-in (set %s=1); set %s=%q for deterministic offline fallback",
			EnvSemanticAllowNetwork, EnvSemanticEmbedder, ProviderHash)
	}
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("openai semantic embedder requires credentials (set %s or %s); set %s=%q for deterministic offline fallback",
			EnvSemanticOpenAIAPIKey, EnvOpenAIAPIKey, EnvSemanticEmbedder, ProviderHash)
	}
	if cfg.Dim <= 0 || uint64(cfg.Dim) > uint64(maxVectorIndexDimension) {
		return nil, fmt.Errorf("openai semantic embedder: invalid dim %d (must be 1..%d)", cfg.Dim, maxVectorIndexDimension)
	}

	parsed, err := url.Parse(cfg.BaseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("openai semantic embedder: invalid base URL %q (expected http:// or https:// URL)", cfg.BaseURL)
	}

	client := cfg.HTTPClient
	if client == nil {
		var transport http.RoundTripper
		if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
			transport = base.Clone()
		}
		client = &http.Client{
			Timeout:   defaultOpenAITimeout,
			Transport: transport,
		}
	}

	endpoint := strings.TrimRight(cfg.BaseURL, "/") + "/embeddings"
	return &OpenAIEmbedder{
		model:      cfg.Model,
		dim:        cfg.Dim,
		apiKey:     cfg.APIKey,
		endpoint:   endpoint,
		httpClient: client,
	}, nil
}

func (*OpenAIEmbedder) Provider() Provider { return ProviderOpenAI }
func (e *OpenAIEmbedder) Dim() int         { return e.dim }
func (e *OpenAIEmbedder) Model() string    { return e.model }
func (e *OpenAIEmbedder) Identity() EmbedderIdentity {
	return EmbedderIdentity{
		Provider:      ProviderOpenAI,
		Model:         e.model,
		Dim:           e.dim,
		Preprocessing: PreprocessingOpenAIEmbeddingsV1,
	}
}

type openAIEmbedRequest struct {
	Model      string   `json:"model"`
	Input      []string `json:"input"`
	Dimensions int      `json:"dimensions,omitempty"`
}

type openAIEmbedResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
}

func openAIModelSupportsDimensions(model string) bool {
	return !strings.EqualFold(strings.TrimSpace(model), "text-embedding-ada-002")
}

func (e *OpenAIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(texts) == 0 {
		return [][]float32{}, nil
	}

	reqPayload := openAIEmbedRequest{
		Model: e.model,
		Input: texts,
	}
	if openAIModelSupportsDimensions(e.model) {
		reqPayload.Dimensions = e.dim
	}

	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return nil, fmt.Errorf("openai embeddings: encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("openai embeddings: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+e.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := e.httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("openai embeddings: cancelled: %w", ctxErr)
		}
		return nil, fmt.Errorf("openai embeddings: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxOpenAIErrorBytes))
		var apiErr openAIEmbedResponse
		if json.Unmarshal(errBody, &apiErr) == nil && apiErr.Error != nil && strings.TrimSpace(apiErr.Error.Message) != "" {
			return nil, fmt.Errorf("openai embeddings: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(apiErr.Error.Message))
		}
		snippet := strings.TrimSpace(string(errBody))
		if snippet != "" {
			return nil, fmt.Errorf("openai embeddings: HTTP %d: %s", resp.StatusCode, snippet)
		}
		return nil, fmt.Errorf("openai embeddings: HTTP %d", resp.StatusCode)
	}

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxOpenAIResponseBytes+1))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("openai embeddings: cancelled while reading response: %w", ctxErr)
		}
		return nil, fmt.Errorf("openai embeddings: read response: %w", err)
	}
	if int64(len(respBytes)) > maxOpenAIResponseBytes {
		return nil, fmt.Errorf("openai embeddings: response exceeds maximum size %d bytes", maxOpenAIResponseBytes)
	}

	var parsed openAIEmbedResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, fmt.Errorf("openai embeddings: decode response: %w", err)
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		return nil, fmt.Errorf("openai embeddings: API error: %s", strings.TrimSpace(parsed.Error.Message))
	}
	if len(parsed.Data) != len(texts) {
		return nil, fmt.Errorf("openai embeddings: returned %d vectors for %d texts", len(parsed.Data), len(texts))
	}

	out := make([][]float32, len(texts))
	seen := make([]bool, len(texts))
	for i, item := range parsed.Data {
		idx := item.Index
		if idx < 0 || idx >= len(texts) {
			return nil, fmt.Errorf("openai embeddings: item %d has out-of-range index %d (expected 0..%d)", i, idx, len(texts)-1)
		}
		if seen[idx] {
			return nil, fmt.Errorf("openai embeddings: duplicate vector index %d", idx)
		}
		seen[idx] = true
		if len(item.Embedding) != e.dim {
			return nil, fmt.Errorf("openai embeddings: vector %d has length %d, expected dim %d", idx, len(item.Embedding), e.dim)
		}
		if err := validateFiniteVector(item.Embedding); err != nil {
			return nil, fmt.Errorf("openai embeddings: vector %d invalid: %w", idx, err)
		}
		vec := cloneVector(item.Embedding)
		normalizeL2(vec)
		out[idx] = vec
	}

	return out, nil
}

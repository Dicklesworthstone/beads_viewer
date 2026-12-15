package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
)

// Provider identifies an embedding backend.
type Provider string

const (
	// ProviderHash is a pure-Go, dependency-free hashed-token embedder intended as a
	// deterministic offline default (and for tests). It is not a learned language model.
	ProviderHash Provider = "hash"

	// ProviderPythonSentenceTransformers uses a Python subprocess running
	// sentence-transformers to generate dense embeddings.
	ProviderPythonSentenceTransformers Provider = "python-sentence-transformers"

	// ProviderOpenAI uses an opt-in OpenAI-compatible embeddings HTTP API.
	ProviderOpenAI Provider = "openai"
)

const (
	DefaultEmbeddingDim                    = 384
	DefaultOpenAIEmbeddingDim              = 1536
	DefaultPythonSentenceTransformersModel = "all-MiniLM-L6-v2"
	DefaultOpenAIModel                     = "text-embedding-3-small"
	DefaultOpenAIBaseURL                   = "https://api.openai.com/v1"
	DefaultSemanticPythonBin               = "python3"
)

const (
	PreprocessingHashV1                 = "fnv1a-ascii-lower-l2-v1"
	PreprocessingSentenceTransformersV1 = "sentence-transformers-l2-v1"
	PreprocessingOpenAIEmbeddingsV1     = "openai-embeddings-l2-v1"
)

const (
	EnvSemanticEmbedder      = "BV_SEMANTIC_EMBEDDER"
	EnvSemanticModel         = "BV_SEMANTIC_MODEL"
	EnvSemanticDim           = "BV_SEMANTIC_DIM"
	EnvSemanticAllowNetwork  = "BV_SEMANTIC_ALLOW_NETWORK"
	EnvSemanticPython        = "BV_SEMANTIC_PYTHON"
	EnvSemanticOpenAIAPIKey  = "BV_OPENAI_API_KEY"
	EnvOpenAIAPIKey          = "OPENAI_API_KEY"
	EnvSemanticOpenAIBaseURL = "BV_OPENAI_BASE_URL"
)

// EmbedderIdentity uniquely identifies the vector space produced by an Embedder.
// Persisted vector indexes bind this identity so incompatible vectors from a
// different provider, model, dimension, or preprocessing pipeline cannot mix.
type EmbedderIdentity struct {
	Provider      Provider `json:"provider"`
	Model         string   `json:"model,omitempty"`
	Dim           int      `json:"dim"`
	Preprocessing string   `json:"preprocessing"`
}

// IsZero reports whether no identity fields are populated (e.g. legacy BVVI v1 indexes).
func (id EmbedderIdentity) IsZero() bool {
	return id.Provider == "" && id.Model == "" && id.Dim == 0 && id.Preprocessing == ""
}

// Normalized returns a trimmed copy of the identity.
func (id EmbedderIdentity) Normalized() EmbedderIdentity {
	id.Provider = Provider(strings.ToLower(strings.TrimSpace(string(id.Provider))))
	id.Model = strings.TrimSpace(id.Model)
	id.Preprocessing = strings.TrimSpace(id.Preprocessing)
	return id
}

// Validate checks that required identity fields are present and well-formed.
func (id EmbedderIdentity) Validate() error {
	id = id.Normalized()
	if id.Provider == "" {
		return fmt.Errorf("embedder identity missing provider")
	}
	if id.Dim <= 0 {
		return fmt.Errorf("embedder identity has invalid dim %d", id.Dim)
	}
	if id.Preprocessing == "" {
		return fmt.Errorf("embedder identity missing preprocessing")
	}
	return nil
}

// Equals reports whether two identities describe the exact same vector space.
func (id EmbedderIdentity) Equals(other EmbedderIdentity) bool {
	return id.Normalized() == other.Normalized()
}

// Label returns a compact human-readable backend identifier for CLI/TUI display.
func (id EmbedderIdentity) Label() string {
	id = id.Normalized()
	if id.Provider == "" {
		return "unknown"
	}
	if id.Model != "" {
		return fmt.Sprintf("%s/%s", id.Provider, id.Model)
	}
	return string(id.Provider)
}

// String returns a descriptive backend summary including dimension and preprocessing.
func (id EmbedderIdentity) String() string {
	id = id.Normalized()
	if id.Preprocessing != "" {
		return fmt.Sprintf("%s (dim=%d, %s)", id.Label(), id.Dim, id.Preprocessing)
	}
	return fmt.Sprintf("%s (dim=%d)", id.Label(), id.Dim)
}

// ShortDigest returns a stable 12-hex-character digest of provider, model, dim,
// and preprocessing for isolating persisted index paths.
func (id EmbedderIdentity) ShortDigest() string {
	id = id.Normalized()
	payload := fmt.Sprintf("%s\x00%s\x00%d\x00%s", id.Provider, id.Model, id.Dim, id.Preprocessing)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:6])
}

// EmbeddingConfig captures embedder selection/configuration.
// Provider implementations ignore fields that do not apply to them.
type EmbeddingConfig struct {
	Provider     Provider
	Model        string
	Dim          int
	AllowNetwork bool
	PythonBin    string
	APIKey       string
	BaseURL      string
	HTTPClient   *http.Client
}

func defaultOpenAIDimForModel(model string) int {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "text-embedding-3-large":
		return 3072
	default:
		return DefaultOpenAIEmbeddingDim
	}
}

func (c EmbeddingConfig) Normalized() EmbeddingConfig {
	c.Provider = Provider(strings.ToLower(strings.TrimSpace(string(c.Provider))))
	c.Model = strings.TrimSpace(c.Model)
	c.PythonBin = strings.TrimSpace(c.PythonBin)
	c.APIKey = strings.TrimSpace(c.APIKey)
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")

	switch c.Provider {
	case ProviderPythonSentenceTransformers:
		if c.Model == "" {
			c.Model = DefaultPythonSentenceTransformersModel
		}
		if c.Dim <= 0 {
			c.Dim = DefaultEmbeddingDim
		}
		if c.PythonBin == "" {
			c.PythonBin = DefaultSemanticPythonBin
		}
	case ProviderOpenAI:
		if c.Model == "" {
			c.Model = DefaultOpenAIModel
		}
		if c.Dim <= 0 {
			c.Dim = defaultOpenAIDimForModel(c.Model)
		}
		if c.BaseURL == "" {
			c.BaseURL = DefaultOpenAIBaseURL
		}
	default:
		if c.Dim <= 0 {
			c.Dim = DefaultEmbeddingDim
		}
	}
	return c
}

// ResolvedIdentity returns the canonical EmbedderIdentity implied by cfg.
func (c EmbeddingConfig) ResolvedIdentity() EmbedderIdentity {
	norm := c.Normalized()
	provider := norm.Provider
	if provider == "" {
		provider = ProviderHash
	}
	preprocessing := PreprocessingHashV1
	switch provider {
	case ProviderPythonSentenceTransformers:
		preprocessing = PreprocessingSentenceTransformersV1
	case ProviderOpenAI:
		preprocessing = PreprocessingOpenAIEmbeddingsV1
	}
	return EmbedderIdentity{
		Provider:      provider,
		Model:         norm.Model,
		Dim:           norm.Dim,
		Preprocessing: preprocessing,
	}
}

// Embedder produces fixed-size dense vectors for text inputs.
type Embedder interface {
	Provider() Provider
	Dim() int
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// IdentityProvider is an optional interface implemented by Embedders that expose
// full model, dimension, and preprocessing identity metadata.
type IdentityProvider interface {
	Identity() EmbedderIdentity
}

// IdentityOf returns the canonical EmbedderIdentity for e, falling back to
// Provider(), Dim(), and default preprocessing when e does not implement
// IdentityProvider (such as custom test doubles).
func IdentityOf(e Embedder) EmbedderIdentity {
	if e == nil {
		return EmbedderIdentity{}
	}
	if ip, ok := e.(IdentityProvider); ok {
		return ip.Identity().Normalized()
	}
	provider := e.Provider()
	if provider == "" {
		provider = ProviderHash
	}
	preprocessing := PreprocessingHashV1
	switch provider {
	case ProviderPythonSentenceTransformers:
		preprocessing = PreprocessingSentenceTransformersV1
	case ProviderOpenAI:
		preprocessing = PreprocessingOpenAIEmbeddingsV1
	}
	return EmbedderIdentity{
		Provider:      provider,
		Dim:           e.Dim(),
		Preprocessing: preprocessing,
	}.Normalized()
}

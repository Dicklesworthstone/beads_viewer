package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const pythonSentenceTransformersScript = `
import json
import sys

def emit(payload, exit_code=0):
    sys.stdout.write(json.dumps(payload))
    sys.stdout.flush()
    sys.exit(exit_code)

try:
    req = json.load(sys.stdin)
except Exception as exc:
    emit({"code": "invalid_request", "error": f"invalid request JSON: {exc}"}, 1)

model_name = req.get("model", "")
texts = req.get("texts", [])
local_only = bool(req.get("local_files_only", True))

if not isinstance(texts, list):
    emit({"code": "invalid_request", "error": "texts must be a list"}, 1)

try:
    from sentence_transformers import SentenceTransformer
except Exception as exc:
    emit({"code": "missing_dependency", "error": f"sentence_transformers import failed: {exc}"}, 1)

try:
    try:
        model = SentenceTransformer(model_name, local_files_only=local_only)
    except TypeError:
        model = SentenceTransformer(model_name)
except Exception as exc:
    emit({"code": "model_unavailable", "error": f"failed to load model {model_name!r}: {exc}"}, 1)

try:
    vectors = model.encode(texts, normalize_embeddings=True)
    if hasattr(vectors, "tolist"):
        vectors = vectors.tolist()
    else:
        vectors = [v.tolist() if hasattr(v, "tolist") else list(v) for v in vectors]
except Exception as exc:
    emit({"code": "encode_failed", "error": f"failed to encode texts with {model_name!r}: {exc}"}, 1)

dim = len(vectors[0]) if vectors else 0
emit({"embeddings": vectors, "dim": dim}, 0)
`

// PythonSentenceTransformersEmbedder generates dense embeddings via an explicit
// local Python subprocess running sentence-transformers.
//
// Model loading stays offline by default (local_files_only=True, HF_HUB_OFFLINE=1,
// TRANSFORMERS_OFFLINE=1) unless AllowNetwork is explicitly enabled.
type PythonSentenceTransformersEmbedder struct {
	pythonBin    string
	model        string
	dim          int
	allowNetwork bool
}

// NewPythonSentenceTransformersEmbedder validates configuration and checks that
// the configured Python interpreter is resolvable before returning an embedder.
func NewPythonSentenceTransformersEmbedder(cfg EmbeddingConfig) (*PythonSentenceTransformersEmbedder, error) {
	cfg = cfg.Normalized()
	if cfg.Dim <= 0 || uint64(cfg.Dim) > uint64(maxVectorIndexDimension) {
		return nil, fmt.Errorf("python-sentence-transformers: invalid dim %d (must be 1..%d); set %s=%q for deterministic fallback",
			cfg.Dim, maxVectorIndexDimension, EnvSemanticEmbedder, ProviderHash)
	}
	resolvedBin, err := exec.LookPath(cfg.PythonBin)
	if err != nil {
		return nil, fmt.Errorf("python-sentence-transformers: Python executable %q not found (%w); set %s or use %s=%q for deterministic fallback",
			cfg.PythonBin, err, EnvSemanticPython, EnvSemanticEmbedder, ProviderHash)
	}
	return &PythonSentenceTransformersEmbedder{
		pythonBin:    resolvedBin,
		model:        cfg.Model,
		dim:          cfg.Dim,
		allowNetwork: cfg.AllowNetwork,
	}, nil
}

func (*PythonSentenceTransformersEmbedder) Provider() Provider {
	return ProviderPythonSentenceTransformers
}

func (e *PythonSentenceTransformersEmbedder) Dim() int {
	return e.dim
}

func (e *PythonSentenceTransformersEmbedder) Model() string {
	return e.model
}

func (e *PythonSentenceTransformersEmbedder) Identity() EmbedderIdentity {
	return EmbedderIdentity{
		Provider:      ProviderPythonSentenceTransformers,
		Model:         e.model,
		Dim:           e.dim,
		Preprocessing: PreprocessingSentenceTransformersV1,
	}
}

type pythonEmbedRequest struct {
	Model          string   `json:"model"`
	Texts          []string `json:"texts"`
	LocalFilesOnly bool     `json:"local_files_only"`
}

type pythonEmbedResponse struct {
	Embeddings [][]float32 `json:"embeddings"`
	Dim        int         `json:"dim"`
	Code       string      `json:"code"`
	Error      string      `json:"error"`
}

func (e *PythonSentenceTransformersEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(texts) == 0 {
		return [][]float32{}, nil
	}

	reqBytes, err := json.Marshal(pythonEmbedRequest{
		Model:          e.model,
		Texts:          texts,
		LocalFilesOnly: !e.allowNetwork,
	})
	if err != nil {
		return nil, fmt.Errorf("python-sentence-transformers: encode request: %w", err)
	}

	cmd := exec.CommandContext(ctx, e.pythonBin, "-c", pythonSentenceTransformersScript)
	cmd.Stdin = bytes.NewReader(reqBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if !e.allowNetwork {
		cmd.Env = append(os.Environ(), "HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1")
	}

	runErr := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("python-sentence-transformers: cancelled: %w", ctxErr)
	}

	var resp pythonEmbedResponse
	parseErr := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &resp)
	if runErr != nil {
		if parseErr == nil && resp.Error != "" {
			switch resp.Code {
			case "missing_dependency":
				return nil, fmt.Errorf("python-sentence-transformers: %s (install sentence-transformers or set %s=%q)",
					resp.Error, EnvSemanticEmbedder, ProviderHash)
			case "model_unavailable":
				if !e.allowNetwork {
					return nil, fmt.Errorf("python-sentence-transformers: model %q unavailable offline (%s); pre-download the model or opt in to network with %s=1",
						e.model, resp.Error, EnvSemanticAllowNetwork)
				}
				return nil, fmt.Errorf("python-sentence-transformers: model %q unavailable (%s)", e.model, resp.Error)
			default:
				return nil, fmt.Errorf("python-sentence-transformers: %s", resp.Error)
			}
		}
		errDetail := strings.TrimSpace(stderr.String())
		if len(errDetail) > 512 {
			errDetail = errDetail[:512] + "..."
		}
		if errDetail != "" {
			return nil, fmt.Errorf("python-sentence-transformers subprocess failed (%w): %s", runErr, errDetail)
		}
		return nil, fmt.Errorf("python-sentence-transformers subprocess failed: %w", runErr)
	}

	if parseErr != nil {
		return nil, fmt.Errorf("python-sentence-transformers: invalid JSON response: %w", parseErr)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("python-sentence-transformers: %s", resp.Error)
	}
	if len(resp.Embeddings) != len(texts) {
		return nil, fmt.Errorf("python-sentence-transformers: returned %d vectors for %d texts", len(resp.Embeddings), len(texts))
	}

	out := make([][]float32, len(resp.Embeddings))
	for i, vec := range resp.Embeddings {
		if len(vec) != e.dim {
			return nil, fmt.Errorf("python-sentence-transformers: vector %d has length %d, expected dim %d (check %s)",
				i, len(vec), e.dim, EnvSemanticDim)
		}
		if err := validateFiniteVector(vec); err != nil {
			return nil, fmt.Errorf("python-sentence-transformers: vector %d invalid: %w", i, err)
		}
		cloned := cloneVector(vec)
		normalizeL2(cloned)
		out[i] = cloned
	}

	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err)
	}
	return out, nil
}

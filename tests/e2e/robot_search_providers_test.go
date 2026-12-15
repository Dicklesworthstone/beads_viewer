package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type robotSearchProviderPayload struct {
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Dim           int    `json:"dim"`
	Preprocessing string `json:"preprocessing"`
	IndexPath     string `json:"index_path"`
	Loaded        bool   `json:"loaded"`
	Index         struct {
		Total    int `json:"total"`
		Added    int `json:"added"`
		Updated  int `json:"updated"`
		Skipped  int `json:"skipped"`
		Embedded int `json:"embedded"`
	} `json:"index"`
	Results []struct {
		IssueID string  `json:"issue_id"`
		Score   float64 `json:"score"`
	} `json:"results"`
}

func runRobotSearchE2E(t *testing.T, bv, dir string, query string, extraEnv []string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := exec.Command(bv, "--search", query, "--robot-search")
	cmd.Dir = dir
	// Strip any inherited semantic env vars so each test case has a clean slate.
	baseEnv := make([]string, 0, len(os.Environ())+len(extraEnv))
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "BV_SEMANTIC_") ||
			strings.HasPrefix(kv, "BV_OPENAI_") ||
			strings.HasPrefix(kv, "OPENAI_API_KEY=") ||
			strings.HasPrefix(kv, "PYTHONPATH=") {
			continue
		}
		baseEnv = append(baseEnv, kv)
	}
	cmd.Env = append(baseEnv, extraEnv...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

func TestRobotSearchProvidersEndToEnd(t *testing.T) {
	bv := buildBvBinary(t)
	ws := t.TempDir()
	writeBeads(t, ws, `{"id":"AUTH-1","title":"Fix authentication credentials","description":"user credential verification flow","status":"open","priority":1,"issue_type":"bug"}
{"id":"CACHE-1","title":"Optimize Redis cache invalidation","description":"eviction latency spike","status":"open","priority":2,"issue_type":"task"}
{"id":"UI-1","title":"Polish terminal panel layout","description":"border alignment in split view","status":"open","priority":2,"issue_type":"task"}`)

	// 1. Default hash config makes ZERO outbound network requests even when OpenAI env vars exist.
	var mode atomic.Value
	mode.Store("ok")
	var reqCount atomic.Int32
	const testKey = "sk-e2e-non-sensitive-fixture"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer "+testKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"unauthorized"}}`))
			return
		}
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch mode.Load().(string) {
		case "http500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"injected e2e 500"}}`))
			return
		case "wrong_len":
			data := make([]map[string]any, len(req.Input))
			for i := range req.Input {
				data[i] = map[string]any{"index": i, "embedding": []float32{1, 0}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			return
		}
		data := make([]map[string]any, len(req.Input))
		for i, txt := range req.Input {
			low := strings.ToLower(txt)
			vec := []float32{0.1, 0.1, 0.1, 0.1}
			if strings.Contains(low, "auth") || strings.Contains(low, "oauth") || strings.Contains(low, "credential") {
				vec = []float32{1, 0, 0, 0}
			} else if strings.Contains(low, "cache") || strings.Contains(low, "redis") {
				vec = []float32{0, 1, 0, 0}
			} else if strings.Contains(low, "panel") || strings.Contains(low, "layout") {
				vec = []float32{0, 0, 1, 0}
			}
			data[i] = map[string]any{"index": i, "embedding": vec}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	stdout, stderr, err := runRobotSearchE2E(t, bv, ws, "authentication", []string{
		"BV_SEMANTIC_ALLOW_NETWORK=1",
		"BV_OPENAI_API_KEY=" + testKey,
		"BV_OPENAI_BASE_URL=" + srv.URL + "/v1",
	})
	if err != nil {
		t.Fatalf("default hash robot-search failed: %v\nstderr=%s", err, stderr)
	}
	if reqCount.Load() != 0 {
		t.Fatalf("default hash config triggered %d outbound requests, want 0", reqCount.Load())
	}
	var hashResp robotSearchProviderPayload
	if err := json.Unmarshal([]byte(stdout), &hashResp); err != nil {
		t.Fatalf("decode hash response: %v\nout=%s", err, stdout)
	}
	if hashResp.Provider != "hash" || hashResp.Dim != 384 || hashResp.Preprocessing != "fnv1a-ascii-lower-l2-v1" {
		t.Fatalf("unexpected default hash backend metadata: %+v", hashResp)
	}

	// 2. Opt-in OpenAI remote endpoint happy path + isolated persisted index.
	stdout, stderr, err = runRobotSearchE2E(t, bv, ws, "oauth", []string{
		"BV_SEMANTIC_EMBEDDER=openai",
		"BV_SEMANTIC_MODEL=test-embed-v1",
		"BV_SEMANTIC_DIM=4",
		"BV_SEMANTIC_ALLOW_NETWORK=1",
		"BV_OPENAI_API_KEY=" + testKey,
		"BV_OPENAI_BASE_URL=" + srv.URL + "/v1",
	})
	if err != nil {
		t.Fatalf("openai robot-search failed: %v\nstderr=%s", err, stderr)
	}
	if reqCount.Load() == 0 {
		t.Fatal("expected outbound request for explicit opt-in openai provider")
	}
	var openAIResp robotSearchProviderPayload
	if err := json.Unmarshal([]byte(stdout), &openAIResp); err != nil {
		t.Fatalf("decode openai response: %v\nout=%s", err, stdout)
	}
	if openAIResp.Provider != "openai" || openAIResp.Model != "test-embed-v1" || openAIResp.Dim != 4 || openAIResp.Preprocessing != "openai-embeddings-l2-v1" {
		t.Fatalf("unexpected openai backend metadata: %+v", openAIResp)
	}
	if openAIResp.IndexPath == hashResp.IndexPath {
		t.Fatalf("openai and hash shared persisted index path %q", openAIResp.IndexPath)
	}
	if len(openAIResp.Results) == 0 || openAIResp.Results[0].IssueID != "AUTH-1" {
		t.Fatalf("expected AUTH-1 top match for oauth query via openai embeddings, got %+v", openAIResp.Results)
	}

	// 3. Reopening the exact same persisted index path after model change at EQUAL dimension invalidates incompatible vectors.
	stdout, stderr, err = runRobotSearchE2E(t, bv, ws, "oauth", []string{
		"BV_SEMANTIC_EMBEDDER=openai",
		"BV_SEMANTIC_MODEL=test-embed-v2",
		"BV_SEMANTIC_DIM=4",
		"BV_SEMANTIC_ALLOW_NETWORK=1",
		"BV_OPENAI_API_KEY=" + testKey,
		"BV_OPENAI_BASE_URL=" + srv.URL + "/v1",
	})
	if err != nil {
		t.Fatalf("openai v2 robot-search failed: %v\nstderr=%s", err, stderr)
	}
	var openAIV2 robotSearchProviderPayload
	if err := json.Unmarshal([]byte(stdout), &openAIV2); err != nil {
		t.Fatalf("decode openai v2 response: %v", err)
	}
	if openAIV2.IndexPath == openAIResp.IndexPath {
		t.Fatalf("distinct models at equal dim collided on index path %q", openAIV2.IndexPath)
	}
	if openAIV2.Loaded || openAIV2.Index.Embedded != 3 || openAIV2.Model != "test-embed-v2" {
		t.Fatalf("expected fresh index for model v2, got %+v", openAIV2)
	}
	// Now physically overwrite v2's index file with v1's bytes (equal dim=4, different model)
	// and reopen via robot-search: MUST invalidate incompatible vectors and re-embed all 3 issues!
	v1Bytes, err := os.ReadFile(openAIResp.IndexPath)
	if err != nil {
		t.Fatalf("read v1 index: %v", err)
	}
	if err := os.WriteFile(openAIV2.IndexPath, v1Bytes, 0o600); err != nil {
		t.Fatalf("plant incompatible v1 index at v2 path: %v", err)
	}
	stdout, stderr, err = runRobotSearchE2E(t, bv, ws, "oauth", []string{
		"BV_SEMANTIC_EMBEDDER=openai",
		"BV_SEMANTIC_MODEL=test-embed-v2",
		"BV_SEMANTIC_DIM=4",
		"BV_SEMANTIC_ALLOW_NETWORK=1",
		"BV_OPENAI_API_KEY=" + testKey,
		"BV_OPENAI_BASE_URL=" + srv.URL + "/v1",
	})
	if err != nil {
		t.Fatalf("openai v2 reopen after incompatible plant failed: %v\nstderr=%s", err, stderr)
	}
	var reopened robotSearchProviderPayload
	if err := json.Unmarshal([]byte(stdout), &reopened); err != nil {
		t.Fatalf("decode reopened response: %v", err)
	}
	if reopened.Loaded || reopened.Index.Embedded != 3 {
		t.Fatalf("robot-search failed to invalidate incompatible model vectors at equal dim: %+v", reopened)
	}

	// 4. Failed model selection / failed HTTP / wrong vector length must exit non-zero with empty stdout.
	stdout, stderr, err = runRobotSearchE2E(t, bv, ws, "oauth", []string{
		"BV_SEMANTIC_EMBEDDER=openai",
		"BV_OPENAI_API_KEY=" + testKey,
		"BV_OPENAI_BASE_URL=" + srv.URL + "/v1",
	})
	if err == nil || strings.TrimSpace(stdout) != "" || !strings.Contains(stderr, "BV_SEMANTIC_ALLOW_NETWORK") {
		t.Fatalf("expected opt-in refusal with empty stdout, got err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}

	mode.Store("wrong_len")
	stdout, stderr, err = runRobotSearchE2E(t, bv, ws, "oauth", []string{
		"BV_SEMANTIC_EMBEDDER=openai",
		"BV_SEMANTIC_MODEL=test-embed-badlen",
		"BV_SEMANTIC_DIM=4",
		"BV_SEMANTIC_ALLOW_NETWORK=1",
		"BV_OPENAI_API_KEY=" + testKey,
		"BV_OPENAI_BASE_URL=" + srv.URL + "/v1",
	})
	if err == nil || strings.TrimSpace(stdout) != "" || !strings.Contains(stderr, "expected dim 4") {
		t.Fatalf("expected wrong-dim failure with empty stdout, got err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}

	mode.Store("http500")
	stdout, stderr, err = runRobotSearchE2E(t, bv, ws, "oauth", []string{
		"BV_SEMANTIC_EMBEDDER=openai",
		"BV_SEMANTIC_MODEL=test-embed-err500",
		"BV_SEMANTIC_DIM=4",
		"BV_SEMANTIC_ALLOW_NETWORK=1",
		"BV_OPENAI_API_KEY=" + testKey,
		"BV_OPENAI_BASE_URL=" + srv.URL + "/v1",
	})
	if err == nil || strings.TrimSpace(stdout) != "" || !strings.Contains(stderr, "HTTP 500") {
		t.Fatalf("expected HTTP 500 failure with empty stdout, got err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}

	// 5. Real Python sentence-transformers subprocess end-to-end (when python3 is present).
	if pythonBin, pyErr := exec.LookPath("python3"); pyErr == nil {
		pyRoot := t.TempDir()
		pkgDir := filepath.Join(pyRoot, "sentence_transformers")
		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			t.Fatalf("mkdir sentence_transformers: %v", err)
		}
		pyCode := `import math
class SentenceTransformer:
    def __init__(self, model_name, local_files_only=True):
        self.model_name = model_name
    def encode(self, texts, normalize_embeddings=True):
        out = []
        for txt in texts:
            low = txt.lower()
            v = [
                1.0 if ("auth" in low or "oauth" in low or "credential" in low) else 0.05,
                1.0 if ("cache" in low or "redis" in low) else 0.05,
                1.0 if ("panel" in low or "layout" in low) else 0.05,
                0.1,
            ]
            n = math.sqrt(sum(x*x for x in v))
            out.append([x/n for x in v])
        return out
`
		if err := os.WriteFile(filepath.Join(pkgDir, "__init__.py"), []byte(pyCode), 0o600); err != nil {
			t.Fatalf("write fake sentence_transformers: %v", err)
		}
		stdout, stderr, err = runRobotSearchE2E(t, bv, ws, "oauth", []string{
			"BV_SEMANTIC_EMBEDDER=python-sentence-transformers",
			"BV_SEMANTIC_MODEL=local-e2e-mini",
			"BV_SEMANTIC_DIM=4",
			"BV_SEMANTIC_PYTHON=" + pythonBin,
			"PYTHONPATH=" + pyRoot,
		})
		if err != nil {
			t.Fatalf("python-sentence-transformers robot-search failed: %v\nstderr=%s", err, stderr)
		}
		var pyResp robotSearchProviderPayload
		if err := json.Unmarshal([]byte(stdout), &pyResp); err != nil {
			t.Fatalf("decode python response: %v\nout=%s", err, stdout)
		}
		if pyResp.Provider != "python-sentence-transformers" || pyResp.Model != "local-e2e-mini" || pyResp.Dim != 4 || pyResp.Preprocessing != "sentence-transformers-l2-v1" {
			t.Fatalf("unexpected python backend metadata: %+v", pyResp)
		}
		if len(pyResp.Results) == 0 || pyResp.Results[0].IssueID != "AUTH-1" {
			t.Fatalf("expected AUTH-1 top match for python concept model, got %+v", pyResp.Results)
		}
	}
}

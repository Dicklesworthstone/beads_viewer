package search

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func dotF32(a, b []float32) float64 {
	var sum float64
	for i := range a {
		sum += float64(a[i]) * float64(b[i])
	}
	return sum
}

func TestHashDefaultCorpus_RepeatabilityScoresAndStableTies(t *testing.T) {
	// Ensure default hash path makes zero outbound HTTP requests even if remote
	// OpenAI environment variables are present.
	var outboundHits atomic.Int32
	canary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outboundHits.Add(1)
		http.Error(w, "default hash must never hit network", http.StatusForbidden)
	}))
	defer canary.Close()

	t.Setenv(EnvSemanticEmbedder, "")
	t.Setenv(EnvSemanticModel, "")
	t.Setenv(EnvSemanticDim, "")
	t.Setenv(EnvSemanticAllowNetwork, "1")
	t.Setenv(EnvSemanticOpenAIAPIKey, "canary-key")
	t.Setenv(EnvSemanticOpenAIBaseURL, canary.URL)

	cfg := EmbeddingConfigFromEnv()
	if cfg.Provider != ProviderHash {
		t.Fatalf("default provider = %q, want %q", cfg.Provider, ProviderHash)
	}
	if cfg.APIKey != "" || cfg.BaseURL != "" {
		t.Fatalf("default hash config unexpectedly read remote fields: apiKey=%q baseURL=%q", cfg.APIKey, cfg.BaseURL)
	}

	docs := map[string]string{
		"AUTH-1": "Fix OAuth login redirect token refresh",
		"AUTH-2": "Fix OAuth login redirect token refresh", // intentional exact tie with AUTH-1
		"DB-1":   "Optimize SQLite WAL checkpoint query latency",
		"UI-1":   "Adjust terminal layout padding and border style",
	}

	runOnce := func() ([]SearchResult, EmbedderIdentity) {
		indexPath := filepath.Join(t.TempDir(), "hash.bvvi")
		session, err := OpenAndSyncSemanticIndex(context.Background(), cfg, indexPath, false, docs, 16)
		if err != nil {
			t.Fatalf("OpenAndSyncSemanticIndex: %v", err)
		}
		if err := session.Index.Save(indexPath); err != nil {
			t.Fatalf("Save: %v", err)
		}
		qvecs, err := session.Embedder.Embed(context.Background(), []string{"OAuth login token"})
		if err != nil {
			t.Fatalf("Embed query: %v", err)
		}
		results, err := session.Index.SearchTopK(qvecs[0], 4)
		if err != nil {
			t.Fatalf("SearchTopK: %v", err)
		}
		// Verify scores against actual embeddings from the embedder.
		docVecs, err := session.Embedder.Embed(context.Background(), []string{docs[results[0].IssueID]})
		if err != nil {
			t.Fatalf("Embed doc: %v", err)
		}
		wantScore := dotF32(qvecs[0], docVecs[0])
		if math.Abs(results[0].Score-wantScore) > 1e-6 {
			t.Fatalf("top score = %.8f, want exact dot product %.8f", results[0].Score, wantScore)
		}
		return results, session.Identity
	}

	res1, id1 := runOnce()
	res2, id2 := runOnce()

	if outboundHits.Load() != 0 {
		t.Fatalf("default hash path made %d outbound HTTP requests, want 0", outboundHits.Load())
	}
	if id1 != (EmbedderIdentity{Provider: ProviderHash, Model: "", Dim: DefaultEmbeddingDim, Preprocessing: PreprocessingHashV1}) {
		t.Fatalf("unexpected default identity: %+v", id1)
	}
	if id1 != id2 {
		t.Fatalf("identity drifted across runs: %+v vs %+v", id1, id2)
	}
	if len(res1) != 4 || len(res2) != 4 {
		t.Fatalf("unexpected result counts: %d, %d", len(res1), len(res2))
	}
	// Tied issues AUTH-1 and AUTH-2 must break ties stably by ascending ID.
	if res1[0].IssueID != "AUTH-1" || res1[1].IssueID != "AUTH-2" {
		t.Fatalf("unstable tie ordering: got %q then %q, want AUTH-1 then AUTH-2", res1[0].IssueID, res1[1].IssueID)
	}
	if math.Abs(res1[0].Score-res1[1].Score) > 1e-9 {
		t.Fatalf("tied docs had different scores: %.9f vs %.9f", res1[0].Score, res1[1].Score)
	}
	for i := range res1 {
		if res1[i].IssueID != res2[i].IssueID || math.Abs(res1[i].Score-res2[i].Score) > 1e-12 {
			t.Fatalf("non-repeatable hash ranking at %d: %+v vs %+v", i, res1[i], res2[i])
		}
	}
}

func writeFakeSentenceTransformersPackage(t *testing.T, dir string) {
	t.Helper()
	pkgDir := filepath.Join(dir, "sentence_transformers")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir fake sentence_transformers: %v", err)
	}
	code := `import math
import os
import time

class SentenceTransformer:
    def __init__(self, model_name, local_files_only=True):
        self.model_name = model_name
        self.local_files_only = local_files_only
        if model_name == "missing-local-model" and local_files_only:
            raise OSError("model not cached locally")
        if model_name == "sleep-model":
            time.sleep(10)

    def encode(self, texts, normalize_embeddings=True):
        if self.model_name == "wrong-dim-model":
            return [[1.0, 0.0, 0.0] for _ in texts]
        out = []
        for text in texts:
            low = text.lower()
            if self.model_name == "local-concept-v2":
                # Distinct rotation at the exact same dimension (4) to test equal-dim model change.
                v = [
                    1.0 if any(k in low for k in ("ui", "terminal", "layout", "render")) else 0.05,
                    1.0 if any(k in low for k in ("auth", "login", "oauth", "sign-in", "token")) else 0.05,
                    1.0 if any(k in low for k in ("db", "sqlite", "sql", "wal", "query")) else 0.05,
                    0.2 if os.environ.get("HF_HUB_OFFLINE") == "1" else 0.9,
                ]
            else:
                v = [
                    1.0 if any(k in low for k in ("auth", "login", "oauth", "sign-in", "token")) else 0.05,
                    1.0 if any(k in low for k in ("db", "sqlite", "sql", "wal", "query")) else 0.05,
                    1.0 if any(k in low for k in ("ui", "terminal", "layout", "render")) else 0.05,
                    0.2 if os.environ.get("HF_HUB_OFFLINE") == "1" else 0.9,
                ]
            norm = math.sqrt(sum(x * x for x in v))
            if normalize_embeddings and norm > 0:
                v = [x / norm for x in v]
            out.append(v)
        return out
`
	if err := os.WriteFile(filepath.Join(pkgDir, "__init__.py"), []byte(code), 0o600); err != nil {
		t.Fatalf("write fake sentence_transformers: %v", err)
	}
}

func TestPythonSentenceTransformers_LocalModelRealSubprocessAndScores(t *testing.T) {
	pythonBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available in test environment")
	}

	pkgRoot := t.TempDir()
	writeFakeSentenceTransformersPackage(t, pkgRoot)
	t.Setenv("PYTHONPATH", pkgRoot)

	docs := map[string]string{
		"AUTH-1": "Fix user authentication credentials",
		"DB-1":   "Speed up SQLite WAL checkpoint query",
		"UI-1":   "Polish terminal layout rendering",
	}

	cfg := EmbeddingConfig{
		Provider:     ProviderPythonSentenceTransformers,
		Model:        "local-concept-v1",
		Dim:          4,
		PythonBin:    pythonBin,
		AllowNetwork: false,
	}

	indexPath := filepath.Join(t.TempDir(), "py.bvvi")
	session, err := OpenAndSyncSemanticIndex(context.Background(), cfg, indexPath, false, docs, 8)
	if err != nil {
		t.Fatalf("OpenAndSyncSemanticIndex(python): %v", err)
	}
	if session.Identity != (EmbedderIdentity{
		Provider:      ProviderPythonSentenceTransformers,
		Model:         "local-concept-v1",
		Dim:           4,
		Preprocessing: PreprocessingSentenceTransformersV1,
	}) {
		t.Fatalf("unexpected python identity: %+v", session.Identity)
	}

	// Query uses synonym "oauth sign-in" (zero shared tokens with "Fix user authentication credentials").
	qvecs, err := session.Embedder.Embed(context.Background(), []string{"oauth sign-in"})
	if err != nil {
		t.Fatalf("Embed query: %v", err)
	}
	results, err := session.Index.SearchTopK(qvecs[0], 3)
	if err != nil {
		t.Fatalf("SearchTopK: %v", err)
	}
	if len(results) != 3 || results[0].IssueID != "AUTH-1" {
		t.Fatalf("expected AUTH-1 top match via concept embeddings, got %+v", results)
	}
	// Verify score matches exact dot product against actual embedding vector.
	entry, ok := session.Index.Get("AUTH-1")
	if !ok {
		t.Fatal("AUTH-1 missing from index")
	}
	wantScore := dotF32(qvecs[0], entry.Vector)
	if math.Abs(results[0].Score-wantScore) > 1e-6 {
		t.Fatalf("AUTH-1 score = %.8f, want exact dot product %.8f", results[0].Score, wantScore)
	}

	// Unavailable local model reports offline error clearly when AllowNetwork is false.
	missingCfg := cfg
	missingCfg.Model = "missing-local-model"
	missingEmb, err := NewEmbedderFromConfig(missingCfg)
	if err != nil {
		t.Fatalf("NewEmbedderFromConfig(missing model): %v", err)
	}
	if _, err := missingEmb.Embed(context.Background(), []string{"hello"}); err == nil || !strings.Contains(err.Error(), "unavailable offline") {
		t.Fatalf("expected offline model unavailable error, got %v", err)
	}

	// Wrong vector length is rejected explicitly.
	wrongDimCfg := cfg
	wrongDimCfg.Model = "wrong-dim-model"
	wrongDimEmb, err := NewEmbedderFromConfig(wrongDimCfg)
	if err != nil {
		t.Fatalf("NewEmbedderFromConfig(wrong dim): %v", err)
	}
	if _, err := wrongDimEmb.Embed(context.Background(), []string{"hello"}); err == nil || !strings.Contains(err.Error(), "length 3, expected dim 4") {
		t.Fatalf("expected wrong vector length error, got %v", err)
	}

	// Context cancellation terminates subprocess promptly.
	sleepCfg := cfg
	sleepCfg.Model = "sleep-model"
	sleepEmb, err := NewEmbedderFromConfig(sleepCfg)
	if err != nil {
		t.Fatalf("NewEmbedderFromConfig(sleep): %v", err)
	}
	cancelCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := sleepEmb.Embed(cancelCtx, []string{"hello"}); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected cancellation error, got %v", err)
	}

	// Missing sentence_transformers package reports clear dependency error.
	t.Setenv("PYTHONPATH", t.TempDir())
	if _, err := session.Embedder.Embed(context.Background(), []string{"hello"}); err == nil || !strings.Contains(err.Error(), "sentence_transformers") {
		t.Fatalf("expected missing sentence_transformers error, got %v", err)
	}
}

func TestOpenAI_AuthorizedEndpointAndFailureModes(t *testing.T) {
	const testSecret = "sk-test-non-sensitive-fixture"
	var mode atomic.Value
	mode.Store("ok")
	var reqCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		if r.URL.Path != "/v1/embeddings" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testSecret {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid test api key"}}`))
			return
		}
		var req struct {
			Model      string   `json:"model"`
			Input      []string `json:"input"`
			Dimensions int      `json:"dimensions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		switch mode.Load().(string) {
		case "http500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream failure"}}`))
			return
		case "slow":
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Second):
				w.WriteHeader(http.StatusGatewayTimeout)
				return
			}
		case "wrong_len":
			data := make([]map[string]any, len(req.Input))
			for i := range req.Input {
				data[i] = map[string]any{"index": i, "embedding": []float32{1, 0, 0}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			return
		case "ok":
			// Return entries in reverse order to verify index reordering.
			data := make([]map[string]any, 0, len(req.Input))
			for i := len(req.Input) - 1; i >= 0; i-- {
				low := strings.ToLower(req.Input[i])
				vec := []float32{0.1, 0.1, 0.1, 0.1}
				if strings.Contains(low, "auth") || strings.Contains(low, "oauth") {
					vec = []float32{3.0, 0.0, 0.0, 0.0}
				} else if strings.Contains(low, "cache") || strings.Contains(low, "redis") {
					vec = []float32{0.0, 4.0, 0.0, 0.0}
				} else if strings.Contains(low, "render") || strings.Contains(low, "panel") {
					vec = []float32{0.0, 0.0, 5.0, 0.0}
				}
				data = append(data, map[string]any{"index": i, "embedding": vec})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		}
	}))
	defer srv.Close()

	// 1. Unavailable configuration: missing network opt-in makes zero requests.
	if _, err := NewEmbedderFromConfig(EmbeddingConfig{
		Provider: ProviderOpenAI,
		Model:    "text-embedding-3-small",
		Dim:      4,
		APIKey:   testSecret,
		BaseURL:  srv.URL + "/v1",
	}); err == nil || !strings.Contains(err.Error(), EnvSemanticAllowNetwork) {
		t.Fatalf("expected opt-in network error, got %v", err)
	}
	// Missing credentials makes zero requests.
	if _, err := NewEmbedderFromConfig(EmbeddingConfig{
		Provider:     ProviderOpenAI,
		Model:        "text-embedding-3-small",
		Dim:          4,
		AllowNetwork: true,
		BaseURL:      srv.URL + "/v1",
	}); err == nil || !strings.Contains(err.Error(), EnvSemanticOpenAIAPIKey) {
		t.Fatalf("expected missing credentials error, got %v", err)
	}
	// Invalid base URL makes zero requests.
	if _, err := NewEmbedderFromConfig(EmbeddingConfig{
		Provider:     ProviderOpenAI,
		Model:        "text-embedding-3-small",
		Dim:          4,
		AllowNetwork: true,
		APIKey:       testSecret,
		BaseURL:      "ftp://invalid.local",
	}); err == nil || !strings.Contains(err.Error(), "invalid base URL") {
		t.Fatalf("expected invalid base URL error, got %v", err)
	}
	if reqCount.Load() != 0 {
		t.Fatalf("unavailable config triggered %d outbound requests, want 0", reqCount.Load())
	}

	// 2. Authorized endpoint happy path with non-sensitive corpus.
	cfg := EmbeddingConfig{
		Provider:     ProviderOpenAI,
		Model:        "text-embedding-3-small",
		Dim:          4,
		AllowNetwork: true,
		APIKey:       testSecret,
		BaseURL:      srv.URL + "/v1",
		HTTPClient:   srv.Client(),
	}
	docs := map[string]string{
		"DOC-AUTH":  "OAuth redirect verification",
		"DOC-CACHE": "Redis cache invalidation",
		"DOC-UI":    "Panel render alignment",
	}
	indexPath := filepath.Join(t.TempDir(), "openai.bvvi")
	session, err := OpenAndSyncSemanticIndex(context.Background(), cfg, indexPath, false, docs, 16)
	if err != nil {
		t.Fatalf("OpenAndSyncSemanticIndex(openai): %v", err)
	}
	if session.Identity != (EmbedderIdentity{
		Provider:      ProviderOpenAI,
		Model:         "text-embedding-3-small",
		Dim:           4,
		Preprocessing: PreprocessingOpenAIEmbeddingsV1,
	}) {
		t.Fatalf("unexpected openai identity: %+v", session.Identity)
	}
	qvecs, err := session.Embedder.Embed(context.Background(), []string{"cache"})
	if err != nil {
		t.Fatalf("Embed query: %v", err)
	}
	results, err := session.Index.SearchTopK(qvecs[0], 3)
	if err != nil {
		t.Fatalf("SearchTopK: %v", err)
	}
	if len(results) != 3 || results[0].IssueID != "DOC-CACHE" {
		t.Fatalf("expected DOC-CACHE #1, got %+v", results)
	}
	if math.Abs(results[0].Score-1.0) > 1e-6 {
		t.Fatalf("expected L2-normalized self-similarity 1.0, got %.8f", results[0].Score)
	}

	// 3. Failed response (HTTP 500) reports error cleanly without leaking API key.
	mode.Store("http500")
	if _, err := session.Embedder.Embed(context.Background(), []string{"cache"}); err == nil {
		t.Fatal("expected HTTP 500 error, got nil")
	} else {
		if !strings.Contains(err.Error(), "HTTP 500") || !strings.Contains(err.Error(), "upstream failure") {
			t.Fatalf("unexpected HTTP 500 error: %v", err)
		}
		if strings.Contains(err.Error(), testSecret) {
			t.Fatalf("error leaked API secret: %v", err)
		}
	}

	// 4. Wrong vector length rejected explicitly.
	mode.Store("wrong_len")
	if _, err := session.Embedder.Embed(context.Background(), []string{"cache"}); err == nil || !strings.Contains(err.Error(), "length 3, expected dim 4") {
		t.Fatalf("expected wrong vector length error, got %v", err)
	}

	// 5. Context cancellation aborts in-flight HTTP request promptly.
	mode.Store("slow")
	cancelCtx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	if _, err := session.Embedder.Embed(cancelCtx, []string{"cache"}); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected cancellation error, got %v", err)
	}
}

func TestVectorIndexV2_ModelChangeAtEqualDimInvalidates(t *testing.T) {
	dir := t.TempDir()
	sharedPath := filepath.Join(dir, "shared.bvvi")
	docs := map[string]string{
		"A": "Fix login flow",
		"B": "Improve cache invalidation",
	}

	cfgA := EmbeddingConfig{Provider: ProviderHash, Model: "model-alpha", Dim: 16}
	cfgB := EmbeddingConfig{Provider: ProviderHash, Model: "model-beta", Dim: 16}

	// DefaultIndexPath isolates distinct models/providers automatically.
	pathA := DefaultIndexPath(dir, cfgA)
	pathB := DefaultIndexPath(dir, cfgB)
	pathOpenAI := DefaultIndexPath(dir, EmbeddingConfig{Provider: ProviderOpenAI, Model: "model-alpha", Dim: 16})
	if pathA == pathB || pathA == pathOpenAI || pathB == pathOpenAI {
		t.Fatalf("DefaultIndexPath failed to isolate configs: A=%q B=%q OpenAI=%q", pathA, pathB, pathOpenAI)
	}

	// Build & save with model-alpha at sharedPath.
	s1, err := OpenAndSyncSemanticIndex(context.Background(), cfgA, sharedPath, false, docs, 8)
	if err != nil {
		t.Fatalf("OpenAndSyncSemanticIndex(model-alpha): %v", err)
	}
	if s1.Loaded || s1.Stats.Embedded != 2 {
		t.Fatalf("expected fresh build of 2 docs, got loaded=%v stats=%+v", s1.Loaded, s1.Stats)
	}
	if err := s1.Index.Save(sharedPath); err != nil {
		t.Fatalf("Save(model-alpha): %v", err)
	}

	// Reopen exact same path with same model-alpha -> cache hit, 0 re-embeds.
	s2, err := OpenAndSyncSemanticIndex(context.Background(), cfgA, sharedPath, false, docs, 8)
	if err != nil {
		t.Fatalf("reopen model-alpha: %v", err)
	}
	if !s2.Loaded || s2.Stats.Embedded != 0 || s2.Stats.Skipped != 2 {
		t.Fatalf("expected cache hit for matching model-alpha, got loaded=%v stats=%+v", s2.Loaded, s2.Stats)
	}

	// Change model identity to model-beta at EQUAL dimension (16) and reopen sharedPath.
	s3, err := OpenAndSyncSemanticIndex(context.Background(), cfgB, sharedPath, false, docs, 8)
	if err != nil {
		t.Fatalf("reopen with model-beta at equal dim: %v", err)
	}
	if s3.Loaded {
		t.Fatal("expected incompatible model-alpha vectors to be invalidated on model-beta reopen")
	}
	if s3.Stats.Embedded != 2 {
		t.Fatalf("expected full re-embed of 2 docs after model change, got %+v", s3.Stats)
	}
	if s3.Identity.Model != "model-beta" {
		t.Fatalf("session identity model = %q, want model-beta", s3.Identity.Model)
	}
	if err := s3.Index.Save(sharedPath); err != nil {
		t.Fatalf("Save(model-beta): %v", err)
	}

	// Verify an incompatible backup was preserved and the new file carries model-beta.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	foundBackup := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "shared.bvvi.incompatible-") {
			foundBackup = true
			break
		}
	}
	if !foundBackup {
		t.Fatalf("expected .incompatible-* backup of invalidated index in %s", dir)
	}
	reloaded, err := LoadVectorIndex(sharedPath)
	if err != nil {
		t.Fatalf("LoadVectorIndex(sharedPath): %v", err)
	}
	if !reloaded.Identity.Equals(cfgB.ResolvedIdentity()) {
		t.Fatalf("reloaded identity = %+v, want %+v", reloaded.Identity, cfgB.ResolvedIdentity())
	}

	// Legacy BVVI v1 index (zero identity) at equal dimension is also invalidated by identity-aware loader.
	v1Path := filepath.Join(dir, "legacy-v1.bvvi")
	legacyIdx := NewVectorIndex(16)
	if err := legacyIdx.Upsert("A", ComputeContentHash(docs["A"]), make([]float32, 16)); err != nil {
		t.Fatalf("legacy Upsert: %v", err)
	}
	if err := legacyIdx.Save(v1Path); err != nil {
		t.Fatalf("legacy Save: %v", err)
	}
	_, loadedLegacy, err := LoadOrNewVectorIndexForIdentity(v1Path, cfgA.ResolvedIdentity())
	if err != nil {
		t.Fatalf("LoadOrNewVectorIndexForIdentity(legacy v1): %v", err)
	}
	if loadedLegacy {
		t.Fatal("expected legacy v1 index without identity to be invalidated")
	}
}

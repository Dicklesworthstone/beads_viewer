package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/Dicklesworthstone/beads_viewer/pkg/search"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
)

type semanticSearchSnapshot struct {
	Ready    bool
	Index    *search.VectorIndex
	Embedder search.Embedder
	IDs      []string
	Docs     map[string]string
}

// semanticResultCache holds cached filter results and pending state
type semanticResultCache struct {
	results     map[string][]list.Rank // term -> ranks
	pendingTerm string                 // term awaiting async computation
	lastQuery   time.Time              // for debounce
}

type semanticHybridConfig struct {
	Enabled       bool
	Preset        search.PresetName
	Weights       search.Weights
	CustomWeights bool
}

type semanticScoreCache struct {
	byTerm map[string]map[string]SemanticScore
}

const semanticCacheMaxTerms = 20

type metricsCacheHolder struct {
	cache search.MetricsCache
}

// SemanticScore captures semantic/hybrid scoring details for a single issue.
type SemanticScore struct {
	Score      float64
	TextScore  float64
	Components map[string]float64
}

type SemanticSearch struct {
	cacheMu       sync.Mutex
	snapshot      atomic.Value // semanticSearchSnapshot
	cache         atomic.Value // *semanticResultCache
	scores        atomic.Value // *semanticScoreCache
	hybridConfig  atomic.Value // semanticHybridConfig
	metricsCache  atomic.Value // *metricsCacheHolder
	referenceTime atomic.Value // time.Time
}

func NewSemanticSearch() *SemanticSearch {
	s := &SemanticSearch{}
	s.snapshot.Store(semanticSearchSnapshot{})
	s.cache.Store(&semanticResultCache{results: make(map[string][]list.Rank)})
	s.scores.Store(&semanticScoreCache{byTerm: make(map[string]map[string]SemanticScore)})
	s.metricsCache.Store(&metricsCacheHolder{})
	s.referenceTime.Store(time.Time{})
	defaultWeights, err := search.GetPreset(search.PresetDefault)
	if err != nil {
		defaultWeights = search.Weights{TextRelevance: 1.0}
	}
	s.hybridConfig.Store(semanticHybridConfig{
		Enabled: false,
		Preset:  search.PresetDefault,
		Weights: defaultWeights.Normalize(),
	})
	return s
}

func (s *SemanticSearch) getCache() *semanticResultCache {
	v := s.cache.Load()
	if v == nil {
		return &semanticResultCache{results: make(map[string][]list.Rank)}
	}
	return v.(*semanticResultCache)
}

// GetPendingTerm returns the term awaiting async semantic computation, if any
func (s *SemanticSearch) GetPendingTerm() string {
	return s.getCache().pendingTerm
}

// GetLastQueryTime returns when the last filter query was made (for debouncing)
func (s *SemanticSearch) GetLastQueryTime() time.Time {
	return s.getCache().lastQuery
}

func (s *SemanticSearch) getScores() *semanticScoreCache {
	v := s.scores.Load()
	if v == nil {
		return &semanticScoreCache{byTerm: make(map[string]map[string]SemanticScore)}
	}
	return v.(*semanticScoreCache)
}

// prepareSemanticCacheTermLocked applies one distinct-term boundary to both
// rank and score caches. SetScores and SetCachedResults are intentionally
// separate API calls, so evicting only the cache touched first can leave the
// two views out of sync at the capacity boundary.
func (s *SemanticSearch) prepareSemanticCacheTermLocked(term string) {
	scores := s.getScores()
	results := s.getCache()
	if _, ok := scores.byTerm[term]; ok {
		return
	}
	if _, ok := results.results[term]; ok {
		return
	}

	distinctTerms := len(scores.byTerm)
	for cachedTerm := range results.results {
		if _, ok := scores.byTerm[cachedTerm]; !ok {
			distinctTerms++
		}
	}
	if distinctTerms < semanticCacheMaxTerms {
		return
	}

	s.scores.Store(&semanticScoreCache{byTerm: make(map[string]map[string]SemanticScore)})
	s.cache.Store(&semanticResultCache{
		results:     make(map[string][]list.Rank),
		pendingTerm: results.pendingTerm,
		lastQuery:   results.lastQuery,
	})
}

// SetScores stores the latest scores for a given term.
func (s *SemanticSearch) SetScores(term string, scores map[string]SemanticScore) {
	if strings.TrimSpace(term) == "" {
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()

	s.prepareSemanticCacheTermLocked(term)
	current := s.getScores()
	byTerm := make(map[string]map[string]SemanticScore, len(current.byTerm)+1)
	for cachedTerm, cachedScores := range current.byTerm {
		byTerm[cachedTerm] = cachedScores
	}
	if scores == nil {
		scores = make(map[string]SemanticScore)
	}
	byTerm[term] = scores
	s.scores.Store(&semanticScoreCache{byTerm: byTerm})
}

// Scores returns scores for a specific term if available.
func (s *SemanticSearch) Scores(term string) (map[string]SemanticScore, bool) {
	cache := s.getScores()
	scores, ok := cache.byTerm[term]
	if !ok || scores == nil {
		return nil, false
	}
	return scores, true
}

// ClearScores clears cached scores.
func (s *SemanticSearch) ClearScores() {
	s.cacheMu.Lock()
	s.scores.Store(&semanticScoreCache{byTerm: make(map[string]map[string]SemanticScore)})
	s.cacheMu.Unlock()
}

func (s *SemanticSearch) getHybridConfig() semanticHybridConfig {
	v := s.hybridConfig.Load()
	if v == nil {
		return semanticHybridConfig{Enabled: false, Preset: search.PresetDefault, Weights: search.Weights{TextRelevance: 1.0}}
	}
	return v.(semanticHybridConfig)
}

// SetHybridConfig updates hybrid scoring configuration.
func (s *SemanticSearch) SetHybridConfig(enabled bool, preset search.PresetName) {
	weights, err := search.GetPreset(preset)
	if err != nil {
		weights, _ = search.GetPreset(search.PresetDefault)
		preset = search.PresetDefault
	}
	s.hybridConfig.Store(semanticHybridConfig{
		Enabled:       enabled,
		Preset:        preset,
		Weights:       weights.Normalize(),
		CustomWeights: false,
	})
	s.ResetCache()
}

// SetHybridConfigWithWeights updates hybrid scoring configuration with explicit custom weights.
func (s *SemanticSearch) SetHybridConfigWithWeights(enabled bool, preset search.PresetName, weights search.Weights) {
	if preset != "custom" {
		if _, err := search.GetPreset(preset); err != nil {
			preset = search.PresetDefault
		}
	}
	s.hybridConfig.Store(semanticHybridConfig{
		Enabled:       enabled,
		Preset:        preset,
		Weights:       weights.Normalize(),
		CustomWeights: true,
	})
	s.ResetCache()
}

func (s *SemanticSearch) getMetricsCache() search.MetricsCache {
	v := s.metricsCache.Load()
	if v == nil {
		return nil
	}
	holder := v.(*metricsCacheHolder)
	return holder.cache
}

// SetMetricsCache sets the metrics cache used for hybrid scoring.
func (s *SemanticSearch) SetMetricsCache(cache search.MetricsCache) {
	s.metricsCache.Store(&metricsCacheHolder{cache: cache})
	s.ResetCache()
}

// SetReferenceTime sets an optional reference clock for hybrid recency/status scoring (e.g. --as-of).
func (s *SemanticSearch) SetReferenceTime(now time.Time) {
	if s.GetReferenceTime().Equal(now) {
		return
	}
	s.referenceTime.Store(now)
	s.ResetCache()
}

// GetReferenceTime returns the configured reference clock, or zero when wall-clock time is used.
func (s *SemanticSearch) GetReferenceTime() time.Time {
	v := s.referenceTime.Load()
	if v == nil {
		return time.Time{}
	}
	return v.(time.Time)
}

// ResetCache clears cached semantic results and scores.
func (s *SemanticSearch) ResetCache() {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.cache.Store(&semanticResultCache{results: make(map[string][]list.Rank)})
	s.scores.Store(&semanticScoreCache{byTerm: make(map[string]map[string]SemanticScore)})
}

// SetCachedResults stores semantic filter results and clears pending state if matching
func (s *SemanticSearch) SetCachedResults(term string, results []list.Rank) {
	if strings.TrimSpace(term) == "" {
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.prepareSemanticCacheTermLocked(term)
	c := s.getCache()

	// Only clear pending if this is the term that was pending
	// Otherwise preserve the current pending term (user may have typed a new query)
	newPendingTerm := c.pendingTerm
	if c.pendingTerm == term {
		newPendingTerm = ""
	}

	newCache := &semanticResultCache{
		results:     make(map[string][]list.Rank),
		pendingTerm: newPendingTerm,
		lastQuery:   c.lastQuery,
	}
	// Copy existing cache entries (keep a small LRU-like cache)
	for k, v := range c.results {
		newCache.results[k] = v
	}
	newCache.results[term] = results
	s.cache.Store(newCache)
}

// ClearPending clears the pending term (e.g., when user stops filtering)
func (s *SemanticSearch) ClearPending() {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	c := s.getCache()
	if c.pendingTerm == "" {
		return
	}
	newCache := &semanticResultCache{
		results:     c.results,
		pendingTerm: "",
		lastQuery:   c.lastQuery,
	}
	s.cache.Store(newCache)
}

// MarkPending records the current query as awaiting semantic computation.
func (s *SemanticSearch) MarkPending(term string) {
	if term == "" {
		s.ClearPending()
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	c := s.getCache()
	newCache := &semanticResultCache{
		results:     c.results,
		pendingTerm: term,
		lastQuery:   time.Now(),
	}
	s.cache.Store(newCache)
}

func (s *SemanticSearch) HasCachedResults(term string) bool {
	c := s.getCache()
	_, ok := c.results[term]
	return ok
}

func (s *SemanticSearch) Snapshot() semanticSearchSnapshot {
	v := s.snapshot.Load()
	if v == nil {
		return semanticSearchSnapshot{}
	}
	return v.(semanticSearchSnapshot)
}

func (s *SemanticSearch) SetIndex(idx *search.VectorIndex, embedder search.Embedder) {
	snap := s.Snapshot()
	snap.Index = idx
	snap.Embedder = embedder
	snap.Ready = idx != nil && embedder != nil
	s.snapshot.Store(snap)
	s.ResetCache()
}

func (s *SemanticSearch) SetIDs(ids []string) {
	snap := s.Snapshot()
	cp := make([]string, len(ids))
	copy(cp, ids)
	snap.IDs = cp
	s.snapshot.Store(snap)
	s.ResetCache()
}

func (s *SemanticSearch) SetDocs(docs map[string]string) {
	snap := s.Snapshot()
	if docs == nil {
		snap.Docs = nil
		s.snapshot.Store(snap)
		s.ResetCache()
		return
	}
	cp := make(map[string]string, len(docs))
	for id, doc := range docs {
		cp[id] = doc
	}
	snap.Docs = cp
	s.snapshot.Store(snap)
	s.ResetCache()
}

// SetDocuments installs copied IDs and documents in one atomic snapshot so an
// in-flight search cannot observe new IDs paired with old documents (or vice
// versa).
func (s *SemanticSearch) SetDocuments(ids []string, docs map[string]string) {
	snap := s.Snapshot()
	snap.IDs = append([]string(nil), ids...)
	if docs == nil {
		snap.Docs = nil
	} else {
		snap.Docs = make(map[string]string, len(docs))
		for id, doc := range docs {
			snap.Docs[id] = doc
		}
	}
	s.snapshot.Store(snap)
	s.ResetCache()
}

// setSnapshotDocuments installs immutable document metadata prepared by a
// DataSnapshot. The snapshot owns both containers for their entire lifetime,
// so the UI event loop does not need to copy every ID and document on reload.
func (s *SemanticSearch) setSnapshotDocuments(ids []string, docs map[string]string) {
	snap := s.Snapshot()
	snap.IDs = ids
	snap.Docs = docs
	s.snapshot.Store(snap)
	s.ResetCache()
}

// Filter implements list.FilterFunc, returning ranks sorted by semantic similarity.
// This is non-blocking: returns cached results or fuzzy fallback immediately,
// and marks the term as pending for async computation.
func (s *SemanticSearch) Filter(term string, targets []string) []list.Rank {
	if strings.TrimSpace(term) == "" {
		// Preserve existing sort order when the user hasn't entered a query yet.
		ranks := make([]list.Rank, len(targets))
		for i := range ranks {
			ranks[i].Index = i
		}
		return ranks
	}

	snap := s.Snapshot()
	if !snap.Ready || snap.Index == nil || snap.Embedder == nil {
		return list.DefaultFilter(term, targets)
	}
	if len(snap.IDs) != len(targets) {
		// If we don't have a stable ID mapping, fall back to fuzzy filtering.
		return list.DefaultFilter(term, targets)
	}

	// Check cache first - return immediately if we have cached results
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	c := s.getCache()
	if cached, ok := c.results[term]; ok {
		return cached
	}

	// No cached results - mark as pending and return fuzzy results
	// The async computation will be triggered by the model
	newCache := &semanticResultCache{
		results:     c.results,
		pendingTerm: term,
		lastQuery:   time.Now(),
	}
	s.cache.Store(newCache)

	// Return fuzzy results immediately so UI stays responsive
	return list.DefaultFilter(term, targets)
}

// ComputeSemanticResults computes semantic similarity results synchronously.
// Direct callers retain the historical behavior of installing the computed
// scores. Async commands use computeSemanticResults directly so the event loop
// can generation-fence both ranks and scores before installing either.
func (s *SemanticSearch) ComputeSemanticResults(term string) []list.Rank {
	results, scores, _ := s.computeSemanticResults(term)
	if scores != nil {
		s.SetScores(term, scores)
	}
	return results
}

// computeSemanticResults computes ranks and their score details without
// mutating SemanticSearch. This keeps stale async commands observational only.
func (s *SemanticSearch) computeSemanticResults(term string) ([]list.Rank, map[string]SemanticScore, error) {
	snap := s.Snapshot()
	if !snap.Ready || snap.Index == nil || snap.Embedder == nil {
		return nil, nil, nil
	}

	timeout := 500 * time.Millisecond
	if snap.Embedder.Provider() != search.ProviderHash {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	vecs, err := snap.Embedder.Embed(ctx, []string{term})
	if err != nil {
		return nil, nil, fmt.Errorf("embed semantic query: %w", err)
	}
	if len(vecs) != 1 {
		return nil, nil, fmt.Errorf("embed semantic query: got %d vectors, want 1", len(vecs))
	}
	q := vecs[0]

	hybridConfig := s.getHybridConfig()
	var scorer search.HybridScorer
	if hybridConfig.Enabled {
		if cache := s.getMetricsCache(); cache != nil {
			weights := search.AdjustWeightsForQuery(hybridConfig.Weights, term)
			if refNow := s.GetReferenceTime(); !refNow.IsZero() {
				scorer = search.NewHybridScorerAt(weights, cache, refNow)
			} else {
				scorer = search.NewHybridScorer(weights, cache)
			}
		}
	}

	type scored struct {
		index     int
		id        string
		score     float64
		textScore float64
		hasVector bool
	}

	scoredItems := make([]scored, len(snap.IDs))
	scoreMap := make(map[string]SemanticScore, len(snap.IDs))
	exactQuery := strings.TrimSpace(term)
	exactIssueID := ""
	foldedIssueID := ""
	foldedIssueIDCount := 0
	for i, id := range snap.IDs {
		if exactQuery != "" && strings.EqualFold(id, exactQuery) {
			foldedIssueID = id
			foldedIssueIDCount++
			if id == exactQuery {
				exactIssueID = id
			}
		}
		entry, ok := snap.Index.Get(id)
		textScore := 0.0
		score := 0.0
		if !ok {
			// Item not in index (e.g. new issue before re-indexing).
			// Assign lowest possible score to keep it in the list but at the bottom.
			score = -2.0
			textScore = score
		} else {
			textScore = dotFloat32(q, entry.Vector)
			if doc, ok := snap.Docs[id]; ok {
				textScore += search.ShortQueryLexicalBoost(term, doc)
			}
			score = textScore
		}
		scoredItems[i] = scored{
			index:     i,
			id:        id,
			score:     score,
			textScore: textScore,
			hasVector: ok,
		}
		scoreMap[id] = SemanticScore{
			Score:     score,
			TextScore: textScore,
		}
	}
	if exactIssueID == "" && foldedIssueIDCount == 1 {
		exactIssueID = foldedIssueID
	}

	limit := 75
	if scorer != nil {
		candidateLimit := search.HybridCandidateLimit(limit, len(scoredItems), term)
		var candidateIDs map[string]struct{}
		if candidateLimit < len(scoredItems) {
			candidates := make([]scored, len(scoredItems))
			copy(candidates, scoredItems)
			sort.Slice(candidates, func(i, j int) bool {
				if candidates[i].textScore == candidates[j].textScore {
					return candidates[i].id < candidates[j].id
				}
				return candidates[i].textScore > candidates[j].textScore
			})
			if candidateLimit < len(candidates) {
				candidates = candidates[:candidateLimit]
			}
			candidateIDs = make(map[string]struct{}, len(candidates))
			for _, item := range candidates {
				if item.hasVector {
					candidateIDs[item.id] = struct{}{}
				}
			}
			// An exact issue-ID lookup is a navigation intent, not merely another
			// semantic candidate. Include it in hybrid scoring even when its vector
			// score falls just outside the bounded candidate pool.
			if exactIssueID != "" {
				if entry, ok := snap.Index.Get(exactIssueID); ok && len(entry.Vector) > 0 {
					candidateIDs[exactIssueID] = struct{}{}
				}
			}
		}

		for i := range scoredItems {
			item := &scoredItems[i]
			if !item.hasVector {
				continue
			}
			if candidateIDs != nil {
				if _, ok := candidateIDs[item.id]; !ok {
					continue
				}
			}
			hybridScore, err := scorer.Score(item.id, item.textScore)
			if err != nil {
				continue
			}
			item.score = hybridScore.FinalScore
			scoreMap[item.id] = SemanticScore{
				Score:      hybridScore.FinalScore,
				TextScore:  hybridScore.TextScore,
				Components: hybridScore.ComponentScores,
			}
		}
	}

	sort.Slice(scoredItems, func(i, j int) bool {
		if scoredItems[i].score == scoredItems[j].score {
			return scoredItems[i].id < scoredItems[j].id
		}
		return scoredItems[i].score > scoredItems[j].score
	})
	if exactIssueID != "" {
		for i := range scoredItems {
			if scoredItems[i].id == exactIssueID {
				if i > 0 {
					exact := scoredItems[i]
					copy(scoredItems[1:i+1], scoredItems[:i])
					scoredItems[0] = exact
				}
				break
			}
		}
	}

	if len(scoredItems) > limit {
		scoredItems = scoredItems[:limit]
	}
	out := make([]list.Rank, 0, len(scoredItems))
	for _, it := range scoredItems {
		out = append(out, list.Rank{Index: it.index})
	}
	return out, scoreMap, nil
}

// SemanticIndexReadyMsg is emitted when the semantic index build/update completes.
type SemanticIndexReadyMsg struct {
	DataGeneration  uint64
	BuildGeneration uint64
	Embedder        search.Embedder
	Identity        search.EmbedderIdentity
	Index           *search.VectorIndex
	IndexPath       string
	Loaded          bool
	NeedsSave       bool
	Stats           search.IndexSyncStats
	Error           error
}

type semanticIndexSaveRequest struct {
	DataGeneration  uint64
	BuildGeneration uint64
	Index           *search.VectorIndex
	IndexPath       string
}

type semanticIndexSaveDoneMsg struct {
	DataGeneration  uint64
	BuildGeneration uint64
	IndexPath       string
	Error           error
}

type semanticIndexSaveFunc func(*search.VectorIndex, string) error

func saveSemanticIndex(idx *search.VectorIndex, path string) error {
	return idx.Save(path)
}

func saveSemanticIndexCmd(request semanticIndexSaveRequest, save semanticIndexSaveFunc) tea.Cmd {
	if request.Index == nil || request.IndexPath == "" || save == nil {
		return nil
	}
	return func() tea.Msg {
		return semanticIndexSaveDoneMsg{
			DataGeneration:  request.DataGeneration,
			BuildGeneration: request.BuildGeneration,
			IndexPath:       request.IndexPath,
			Error:           save(request.Index, request.IndexPath),
		}
	}
}

// SemanticFilterResultMsg is emitted when async semantic filter results are ready.
type SemanticFilterResultMsg struct {
	DataGeneration  uint64
	QueryGeneration uint64
	Term            string
	Results         []list.Rank
	Scores          map[string]SemanticScore
	Error           error
}

// HybridMetricsReadyMsg is emitted when hybrid metrics are ready for scoring.
type HybridMetricsReadyMsg struct {
	DataGeneration  uint64
	BuildGeneration uint64
	Cache           search.MetricsCache
	Error           error
}

// ComputeSemanticFilterCmd computes semantic filter results asynchronously.
func ComputeSemanticFilterCmd(s *SemanticSearch, term string, dataGen, queryGen uint64) tea.Cmd {
	return func() tea.Msg {
		results, scores, err := s.computeSemanticResults(term)
		return SemanticFilterResultMsg{
			DataGeneration:  dataGen,
			QueryGeneration: queryGen,
			Term:            term,
			Results:         results,
			Scores:          scores,
			Error:           err,
		}
	}
}

// BuildHybridMetricsCmd computes metrics for hybrid scoring asynchronously.
func BuildHybridMetricsCmd(issues []model.Issue, dataGen, buildGen uint64, readiness ...*model.ReadinessIndex) tea.Cmd {
	return BuildHybridMetricsAtCmd(issues, dataGen, buildGen, time.Time{}, readiness...)
}

// BuildHybridMetricsAtCmd computes metrics for hybrid scoring asynchronously anchored to refNow when non-zero.
func BuildHybridMetricsAtCmd(issues []model.Issue, dataGen, buildGen uint64, refNow time.Time, readiness ...*model.ReadinessIndex) tea.Cmd {
	var authReadiness *model.ReadinessIndex
	if len(readiness) > 0 {
		authReadiness = readiness[0]
	}
	return func() tea.Msg {
		loader := search.NewAnalyzerMetricsLoaderWithReadiness(issues, authReadiness).WithCache(analysis.GetGlobalCache())
		if !refNow.IsZero() {
			loader = loader.WithNow(refNow)
		}
		metrics, err := loader.LoadMetrics()
		if err != nil {
			return HybridMetricsReadyMsg{DataGeneration: dataGen, BuildGeneration: buildGen, Error: err}
		}

		maxBlocker := 0
		for _, metric := range metrics {
			if metric.BlockerCount > maxBlocker {
				maxBlocker = metric.BlockerCount
			}
		}

		cache := &staticMetricsCache{
			metrics:    metrics,
			maxBlocker: maxBlocker,
		}
		return HybridMetricsReadyMsg{DataGeneration: dataGen, BuildGeneration: buildGen, Cache: cache}
	}
}

// semanticIndexScopeKey derives the search.IndexPathForScope key for a live TUI
// source. Canonical single-repo .beads files under workDir return "" so the
// single-repo .bvvi path is unchanged; concrete files outside <workDir>/.beads
// or non-canonical custom --db / BEADS_DB files return "db:<cleanAbsBeads>".
func semanticIndexScopeKey(workDir, beadsPath string, isExplicitDB bool) string {
	workDir = strings.TrimSpace(workDir)
	beadsPath = strings.TrimSpace(beadsPath)
	if workDir == "" || beadsPath == "" || strings.HasPrefix(beadsPath, "git:") {
		return ""
	}
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		absWorkDir = filepath.Clean(workDir)
	} else {
		absWorkDir = filepath.Clean(absWorkDir)
	}
	absBeads, err := filepath.Abs(beadsPath)
	if err != nil {
		absBeads = filepath.Clean(beadsPath)
	} else {
		absBeads = filepath.Clean(absBeads)
	}
	if isExplicitDB {
		return "db:" + absBeads
	}
	expectedBeadsDir := filepath.Clean(filepath.Join(absWorkDir, ".beads"))
	beadsParent := filepath.Clean(filepath.Dir(absBeads))
	inCanonicalBeadsDir := beadsParent == expectedBeadsDir
	if !inCanonicalBeadsDir {
		if evalParent, err1 := filepath.EvalSymlinks(beadsParent); err1 == nil {
			if evalExpected, err2 := filepath.EvalSymlinks(expectedBeadsDir); err2 == nil &&
				filepath.Clean(evalParent) == filepath.Clean(evalExpected) {
				inCanonicalBeadsDir = true
			}
		}
	}
	if !inCanonicalBeadsDir {
		return "db:" + absBeads
	}
	switch strings.ToLower(filepath.Base(absBeads)) {
	case "issues.jsonl", "beads.jsonl", "beads.base.jsonl", "beads.db":
		return ""
	default:
		return "db:" + absBeads
	}
}

// BuildSemanticIndexCmd builds or updates the semantic index for the given issues.
// Optional workDir arguments specify [projectDir] or [projectDir, scopeKey].
func BuildSemanticIndexCmd(issues []model.Issue, dataGen, buildGen uint64, workDir ...string) tea.Cmd {
	return func() tea.Msg {
		cfg := search.EmbeddingConfigFromEnv()

		projectDir := ""
		if len(workDir) > 0 {
			projectDir = strings.TrimSpace(workDir[0])
		}
		scopeKey := ""
		if len(workDir) > 1 {
			scopeKey = strings.TrimSpace(workDir[1])
		}

		indexPath := ""
		if projectDir != "" {
			indexPath = search.IndexPathForScope(projectDir, cfg, scopeKey)
		}
		return buildSemanticIndexAtPath(issues, dataGen, buildGen, cfg, indexPath)
	}
}

// BuildSemanticIndexAtPathCmd builds or updates a semantic index at an explicit
// on-disk path (or in-memory when indexPath is empty) using the shared provider
// construction, identity validation, and incompatible-vector invalidation path.
func BuildSemanticIndexAtPathCmd(issues []model.Issue, dataGen, buildGen uint64, cfg search.EmbeddingConfig, indexPath string) tea.Cmd {
	return func() tea.Msg {
		return buildSemanticIndexAtPath(issues, dataGen, buildGen, cfg, indexPath)
	}
}

func buildSemanticIndexAtPath(issues []model.Issue, dataGen, buildGen uint64, cfg search.EmbeddingConfig, indexPath string) tea.Msg {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	docs := search.DocumentsFromIssues(issues)
	skipDisk := strings.TrimSpace(indexPath) == ""
	session, err := search.OpenAndSyncSemanticIndex(ctx, cfg, indexPath, skipDisk, docs, 64)
	if err != nil {
		return SemanticIndexReadyMsg{DataGeneration: dataGen, BuildGeneration: buildGen, Error: err}
	}

	return SemanticIndexReadyMsg{
		DataGeneration:  dataGen,
		BuildGeneration: buildGen,
		Embedder:        session.Embedder,
		Identity:        session.Identity,
		Index:           session.Index,
		IndexPath:       session.IndexPath,
		Loaded:          session.Loaded,
		NeedsSave:       !skipDisk && (!session.Loaded || session.Stats.Changed()),
		Stats:           session.Stats,
	}
}

func dotFloat32(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var sum float64
	for i := range a {
		sum += float64(a[i]) * float64(b[i])
	}
	return sum
}

type staticMetricsCache struct {
	metrics    map[string]search.IssueMetrics
	maxBlocker int
}

func (c *staticMetricsCache) Get(issueID string) (search.IssueMetrics, bool) {
	metric, ok := c.metrics[issueID]
	return metric, ok
}

func (c *staticMetricsCache) GetBatch(issueIDs []string) map[string]search.IssueMetrics {
	results := make(map[string]search.IssueMetrics, len(issueIDs))
	for _, id := range issueIDs {
		if metric, ok := c.metrics[id]; ok {
			results[id] = metric
		}
	}
	return results
}

func (c *staticMetricsCache) Refresh() error {
	return nil
}

func (c *staticMetricsCache) DataHash() string {
	return ""
}

func (c *staticMetricsCache) MaxBlockerCount() int {
	return c.maxBlocker
}

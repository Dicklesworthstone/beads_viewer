package analysis

import (
	"container/heap"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
)

// intHeap implements heap.Interface for a min-heap of ints.
// Used for deterministic O(log n) extraction in Kahn's algorithm.
type intHeap []int

func (h intHeap) Len() int           { return len(h) }
func (h intHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h intHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }

func (h *intHeap) Push(x any) { *h = append(*h, x.(int)) }
func (h *intHeap) Pop() any {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

// AdvancedInsightsConfig holds caps and limits for advanced analysis features.
// All caps ensure deterministic, bounded outputs suitable for agents.
type AdvancedInsightsConfig struct {
	// TopK caps
	TopKSetLimit     int `json:"topk_set_limit"`     // Max items in top-k unlock set (default 5)
	CoverageSetLimit int `json:"coverage_set_limit"` // Max items in coverage set (default 5)

	// Path caps
	KPathsLimit   int `json:"k_paths_limit"`   // Max number of critical paths (default 5)
	PathLengthCap int `json:"path_length_cap"` // Max path length before truncation (default 50)

	// Cycle break caps
	CycleBreakLimit int `json:"cycle_break_limit"` // Max cycle break suggestions (default 5)

	// Parallel analysis caps
	ParallelCutLimit  int `json:"parallel_cut_limit"`  // Max parallel cut suggestions (default 5)
	ParallelGainLimit int `json:"parallel_gain_limit"` // Max parallel gain metrics (default 5)
}

// DefaultAdvancedInsightsConfig returns safe defaults for all caps.
func DefaultAdvancedInsightsConfig() AdvancedInsightsConfig {
	return AdvancedInsightsConfig{
		TopKSetLimit:      5,
		CoverageSetLimit:  5,
		KPathsLimit:       5,
		PathLengthCap:     50,
		CycleBreakLimit:   5,
		ParallelCutLimit:  5,
		ParallelGainLimit: 5,
	}
}

// parallelGainMaxIssues bounds generateParallelGain: above this many issues the
// O(actionable x (V+E)) sweep is skipped with state=skipped, reason=size.
const (
	parallelGainMaxIssues       = 5000
	largeInsightsGraphThreshold = 500
	maxInsightsCandidateSweep   = 200
)

// normalized replaces zero or negative caps with the defaults so a partially
// populated config never disables a feature by accident.
func (c AdvancedInsightsConfig) normalized() AdvancedInsightsConfig {
	defaults := DefaultAdvancedInsightsConfig()
	if c.TopKSetLimit <= 0 {
		c.TopKSetLimit = defaults.TopKSetLimit
	}
	if c.CoverageSetLimit <= 0 {
		c.CoverageSetLimit = defaults.CoverageSetLimit
	}
	if c.KPathsLimit <= 0 {
		c.KPathsLimit = defaults.KPathsLimit
	}
	if c.PathLengthCap <= 0 {
		c.PathLengthCap = defaults.PathLengthCap
	}
	if c.CycleBreakLimit <= 0 {
		c.CycleBreakLimit = defaults.CycleBreakLimit
	}
	if c.ParallelCutLimit <= 0 {
		c.ParallelCutLimit = defaults.ParallelCutLimit
	}
	if c.ParallelGainLimit <= 0 {
		c.ParallelGainLimit = defaults.ParallelGainLimit
	}
	return c
}

// AdvancedInsights provides structured, capped outputs for advanced graph analysis.
// Each feature includes status tracking and usage hints for agent consumption.
type AdvancedInsights struct {
	// TopKSet: Greedy feasible sequence for downstream unlocks
	TopKSet *TopKSetResult `json:"topk_set,omitempty"`

	// CoverageSet: Bounded greedy set covering blocking dependency edges
	CoverageSet *CoverageSetResult `json:"coverage_set,omitempty"`

	// KPaths: representative longest critical paths through the dependency graph
	KPaths *KPathsResult `json:"k_paths,omitempty"`

	// ParallelCut: Suggestions for maximizing parallel work
	ParallelCut *ParallelCutResult `json:"parallel_cut,omitempty"`

	// ParallelGain: Parallelization gain metrics for top recommendations
	ParallelGain *ParallelGainResult `json:"parallel_gain,omitempty"`

	// CycleBreak: Frequency-ranked edges from representative stored cycles
	CycleBreak *CycleBreakResult `json:"cycle_break,omitempty"`

	// Config: Caps and limits used for this analysis
	Config AdvancedInsightsConfig `json:"config"`

	// UsageHints: Agent-friendly guidance for each feature
	UsageHints map[string]string `json:"usage_hints"`
}

// FeatureStatus tracks computation state for a single advanced feature.
type FeatureStatus struct {
	State      string `json:"state"`                 // available|computed|skipped|error
	Reason     string `json:"reason,omitempty"`      // Explanation when skipped/error/capped
	Capped     bool   `json:"capped,omitempty"`      // True if results were truncated
	Count      int    `json:"count,omitempty"`       // Number of results returned
	Limited    int    `json:"limited,omitempty"`     // Original count before capping
	DurationMs int64  `json:"duration_ms,omitempty"` // Wall-clock cost of the computation, when measured
}

// TopKSetResult represents a greedy sequence of issues chosen for downstream unlock.
type TopKSetResult struct {
	Status       FeatureStatus `json:"status"`
	Items        []TopKSetItem `json:"items,omitempty"`         // Ordered by selection sequence
	TotalGain    int           `json:"total_gain"`              // Total issues unlocked by set
	MarginalGain []int         `json:"marginal_gain,omitempty"` // Gain per item added
	HowToUse     string        `json:"how_to_use"`
}

// TopKSetItem represents one issue in the top-k unlock set.
type TopKSetItem struct {
	ID           string   `json:"id"`
	Title        string   `json:"title,omitempty"`
	MarginalGain int      `json:"marginal_gain"`      // Additional actionable issues from this pick
	Unblocks     []string `json:"unblocks,omitempty"` // IDs newly actionable after this pick
}

// CoverageSetResult represents a bounded set covering dependency edges (vertex cover).
// Uses a deterministic highest-uncovered-degree heuristic (bv-152).
type CoverageSetResult struct {
	Status        FeatureStatus  `json:"status"`
	Items         []CoverageItem `json:"items,omitempty"`
	EdgesCovered  int            `json:"edges_covered"`  // Number of edges covered by this set
	TotalEdges    int            `json:"total_edges"`    // Total edges in the dependency graph
	CoverageRatio float64        `json:"coverage_ratio"` // EdgesCovered / TotalEdges (0.0-1.0)
	Rationale     string         `json:"rationale"`      // Explanation of selection strategy
	HowToUse      string         `json:"how_to_use"`
}

// CoverageItem represents one issue in the coverage set.
type CoverageItem struct {
	ID           string `json:"id"`
	Title        string `json:"title,omitempty"`
	EdgesAdded   int    `json:"edges_added"`   // Edges newly covered by including this node
	TotalDegree  int    `json:"total_degree"`  // Total edges incident to this node
	SelectionSeq int    `json:"selection_seq"` // Order in which this was selected (1-indexed)
}

// KPathsResult represents representative longest critical paths.
type KPathsResult struct {
	Status   FeatureStatus  `json:"status"`
	Paths    []CriticalPath `json:"paths,omitempty"`
	HowToUse string         `json:"how_to_use"`
}

// CriticalPath represents one critical path through the graph.
type CriticalPath struct {
	Rank      int      `json:"rank"`                // 1-indexed path rank
	Length    int      `json:"length"`              // Number of nodes in path
	IssueIDs  []string `json:"issue_ids"`           // Path from source to sink
	Truncated bool     `json:"truncated,omitempty"` // True if path was capped
}

// ParallelCutResult represents suggestions for parallel work maximization.
type ParallelCutResult struct {
	Status      FeatureStatus     `json:"status"`
	Suggestions []ParallelCutItem `json:"suggestions,omitempty"`
	MaxParallel int               `json:"max_parallel"` // Projected ready width after completing returned suggestions
	HowToUse    string            `json:"how_to_use"`
}

// ParallelCutItem represents one parallel cut suggestion.
type ParallelCutItem struct {
	ID            string   `json:"id"`
	Title         string   `json:"title,omitempty"`
	ParallelGain  int      `json:"parallel_gain"`            // Additional parallel streams enabled
	EnabledTracks []string `json:"enabled_tracks,omitempty"` // Track IDs enabled
}

// ParallelGainResult reports, for each actionable issue, how many additional
// independent work tracks would open if that issue were closed now.
//
// A track is a connected component of the non-closed dependency graph (the
// union-find grouping plan.go uses) that contains at least one actionable
// issue. Gain(X) = tracks(after closing X) - tracks(now); the issues X would
// newly unblock are reported as context. Only issues with positive gain are
// listed, ordered by gain, then by unblock count, then by ID.
type ParallelGainResult struct {
	Status          FeatureStatus      `json:"status"`
	CurrentParallel int                `json:"current_parallel"` // Tracks with actionable work right now
	Metrics         []ParallelGainItem `json:"metrics,omitempty"`
	HowToUse        string             `json:"how_to_use"`
}

// ParallelGainItem represents parallelization gain for one issue.
type ParallelGainItem struct {
	ID                string   `json:"id"`
	Title             string   `json:"title,omitempty"`
	CurrentParallel   int      `json:"current_parallel"`   // Tracks with actionable work now
	PotentialParallel int      `json:"potential_parallel"` // Tracks after closing this issue
	Gain              int      `json:"gain"`               // PotentialParallel - CurrentParallel
	GainPercent       float64  `json:"gain_percent"`       // Gain relative to CurrentParallel
	Unblocks          []string `json:"unblocks,omitempty"` // Issues that become actionable
}

// CycleBreakResult provides suggestions for breaking cycles.
type CycleBreakResult struct {
	Status      FeatureStatus    `json:"status"`
	Suggestions []CycleBreakItem `json:"suggestions,omitempty"`
	CycleCount  int              `json:"cycle_count"` // Stored representative cycle records analyzed by this feature
	HowToUse    string           `json:"how_to_use"`
	Advisory    string           `json:"advisory"` // Important warning text
}

// CycleBreakItem represents one cycle break suggestion.
type CycleBreakItem struct {
	EdgeFrom                string              `json:"edge_from"`                           // Source node of edge to remove
	EdgeTo                  string              `json:"edge_to"`                             // Target node of edge to remove
	Impact                  int                 `json:"impact"`                              // Stored cycle records containing this edge
	Collateral              int                 `json:"collateral"`                          // Active blocking dependents of EdgeTo
	InCycles                []int               `json:"in_cycles"`                           // Cycle indices containing this edge
	Rationale               string              `json:"rationale"`                           // Why this edge is suggested
	Action                  *model.IssueCommand `json:"action,omitempty"`                    // Verified live tracker dep-remove command (W40-6)
	ActionCommand           string              `json:"action_command,omitempty"`            // Shell-quoted dep-remove command (W40-6)
	ActionUnavailableReason string              `json:"action_unavailable_reason,omitempty"` // Why no mutation command was emitted (W40-6)
}

// DefaultUsageHints returns agent-friendly guidance for each feature.
func DefaultUsageHints() map[string]string {
	return map[string]string{
		"topk_set":      "Best k issues to complete for max downstream unlock. Work these in order.",
		"coverage_set":  "Greedy dependency-edge coverage. Check coverage_ratio and capped before treating it as complete.",
		"k_paths":       "Representative longest critical paths. Focus on issues appearing in multiple paths.",
		"parallel_cut":  "Issues that enable parallel work. Complete to maximize team throughput.",
		"parallel_gain": "Independent work tracks gained by closing each actionable issue now (gain = tracks after - tracks now). Pick high-gain issues to widen parallel work; unblocks lists what opens up.",
		"cycle_break":   "Structural fix suggestions. Apply BEFORE working on cycle members.",
	}
}

// GenerateAdvancedInsights creates the advanced insights structure with current data.
func (a *Analyzer) GenerateAdvancedInsights(config AdvancedInsightsConfig) *AdvancedInsights {
	return a.GenerateAdvancedInsightsFromStats(nil, config)
}

// GenerateAdvancedInsightsFromStats creates the advanced insights structure,
// reusing completed graph statistics when supplied. A nil stats value preserves
// GenerateAdvancedInsights behavior by running analysis when cycle data is needed.
func (a *Analyzer) GenerateAdvancedInsightsFromStats(stats *GraphStats, config AdvancedInsightsConfig) *AdvancedInsights {
	config = config.normalized()
	insights := &AdvancedInsights{
		Config:     config,
		UsageHints: DefaultUsageHints(),
	}

	// TopK Set - greedy submodular selection for maximum unlock (bv-145)
	insights.TopKSet = a.generateTopKSet(config.TopKSetLimit)

	// Coverage Set - bounded greedy vertex-cover heuristic (bv-152)
	insights.CoverageSet = a.generateCoverageSet(config.CoverageSetLimit)

	// K-Paths - top k longest/critical paths through the dependency graph (bv-153)
	insights.KPaths = a.generateKPaths(config.KPathsLimit, config.PathLengthCap)

	// Parallel Cut - suggestions for maximizing parallel work (bv-154)
	insights.ParallelCut = a.generateParallelCut(config.ParallelCutLimit)

	// Parallel Gain - tracks gained per actionable issue (bv-129)
	insights.ParallelGain = a.generateParallelGain(config.ParallelGainLimit)

	// Cycle Break - implement basic version using existing cycle detection
	insights.CycleBreak = a.generateCycleBreakSuggestionsFromStats(stats, config.CycleBreakLimit)

	return insights
}

// generateCycleBreakSuggestionsFromStats creates cycle break suggestions from
// supplied cycle data, analyzing only when the caller has no reusable stats.
func (a *Analyzer) generateCycleBreakSuggestionsFromStats(stats *GraphStats, limit int) *CycleBreakResult {
	if limit <= 0 {
		limit = 5
	}

	if stats == nil {
		analyzed := a.Analyze()
		stats = &analyzed
	} else {
		stats.WaitForPhase2()
	}
	cycleStatus := stats.Status().Cycles
	if cycleStatus.State != "computed" {
		state := "error"
		switch cycleStatus.State {
		case "pending":
			state = "pending"
		case "skipped":
			state = "skipped"
		}

		reason := "cycle detection unavailable"
		if cycleStatus.State != "" {
			reason = "cycle detection " + cycleStatus.State
		}
		if cycleStatus.Reason != "" {
			reason += ": " + cycleStatus.Reason
		}
		return &CycleBreakResult{
			Status: FeatureStatus{
				State:  state,
				Reason: reason,
			},
			HowToUse: DefaultUsageHints()["cycle_break"],
			Advisory: "Cycle analysis is unavailable; do not infer that the dependency graph is acyclic.",
		}
	}
	rawCycles := stats.Cycles()
	cycles := make([][]string, 0, len(rawCycles))
	for _, cycle := range rawCycles {
		if len(cycle) == 0 {
			continue
		}
		if cycle[0] == "CYCLE_DETECTION_TIMEOUT" || cycle[0] == "..." {
			cycles = append(cycles, cycle)
			continue
		}
		hasCandidate := false
		for _, id := range cycle {
			if a.IsCandidate(id) {
				hasCandidate = true
				break
			}
		}
		if hasCandidate {
			cycles = append(cycles, cycle)
		}
	}

	if len(cycles) == 0 {
		return &CycleBreakResult{
			Status: FeatureStatus{
				State: "available",
				Count: 0,
			},
			CycleCount: 0,
			HowToUse:   DefaultUsageHints()["cycle_break"],
			Advisory:   "No cycles detected - dependency graph is a proper DAG.",
		}
	}

	// Build edge frequency map across cycles
	type edgeKey struct{ from, to string }
	edgeFreq := make(map[edgeKey][]int) // edge -> cycle indices

	for i, cycle := range cycles {
		if len(cycle) == 0 {
			continue
		}
		// Handle special markers
		if cycle[0] == "CYCLE_DETECTION_TIMEOUT" || cycle[0] == "..." {
			continue
		}

		// The graph detector returns closed paths (A,B,C,A), while test and
		// external callers may supply the compact form (A,B,C). Normalize both to
		// the same edge ring; closing an already-closed path would invent A->A.
		nodeCount := len(cycle)
		if nodeCount > 1 && cycle[0] == cycle[nodeCount-1] {
			nodeCount--
		}
		seenInCycle := make(map[edgeKey]struct{}, nodeCount)
		for j := 0; j < nodeCount; j++ {
			key := edgeKey{from: cycle[j], to: cycle[(j+1)%nodeCount]}
			if _, seen := seenInCycle[key]; seen {
				continue
			}
			seenInCycle[key] = struct{}{}
			edgeFreq[key] = append(edgeFreq[key], i)
		}
	}

	// Rank edges by cycle frequency descending, then active collateral ascending
	// (matching Standalone HTML cycle-break ranking so all surfaces agree on the
	// highest-impact, lowest-collateral cut edge).
	type edgeRank struct {
		key        edgeKey
		cycles     []int
		count      int
		collateral int
	}
	var ranked []edgeRank
	for k, cycs := range edgeFreq {
		ranked = append(ranked, edgeRank{
			key:        k,
			cycles:     cycs,
			count:      len(cycs),
			collateral: a.countDependents(k.to),
		})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].count != ranked[j].count {
			return ranked[i].count > ranked[j].count
		}
		if ranked[i].collateral != ranked[j].collateral {
			return ranked[i].collateral < ranked[j].collateral
		}
		// Deterministic tie-break by edge lexicographically
		if ranked[i].key.from != ranked[j].key.from {
			return ranked[i].key.from < ranked[j].key.from
		}
		return ranked[i].key.to < ranked[j].key.to
	})

	// Cap and build suggestions
	suggestions := make([]CycleBreakItem, 0, limit)
	for i, r := range ranked {
		if i >= limit {
			break
		}
		item := CycleBreakItem{
			EdgeFrom:   r.key.from,
			EdgeTo:     r.key.to,
			Impact:     r.count,
			Collateral: r.collateral,
			InCycles:   r.cycles,
			Rationale:  "Breaks the most stored cycles with lowest active collateral; review dependents before removing this dependency.",
		}
		if fromIss, okFrom := a.issueMap[r.key.from]; okFrom {
			if toIss, okTo := a.issueMap[r.key.to]; okTo {
				if cmd, reason := fromIss.MutationAction(model.MutationRemoveDependency, &toIss, ""); cmd != nil {
					item.Action = cmd
					item.ActionCommand = cmd.Shell
				} else if reason != "" {
					item.ActionUnavailableReason = reason
				}
			}
		}
		suggestions = append(suggestions, item)
	}

	inputCapped := strings.Contains(cycleStatus.Reason, "cycle representatives") && strings.Contains(cycleStatus.Reason, "truncated")
	capped := len(ranked) > limit || inputCapped
	advisory := "Cycle detection stores one representative cycle per cyclic component; review each edge and re-run analysis after a break."
	if inputCapped {
		advisory = "Cycle detection was capped; suggestions cover only stored cycles. " + advisory
	}
	return &CycleBreakResult{
		Status: FeatureStatus{
			State:   "available",
			Reason:  cycleStatus.Reason,
			Count:   len(suggestions),
			Capped:  capped,
			Limited: len(ranked),
		},
		Suggestions: suggestions,
		CycleCount:  len(cycles),
		HowToUse:    DefaultUsageHints()["cycle_break"],
		Advisory:    advisory,
	}
}

// countDependents returns the number of issues that depend on the given issue.
func (a *Analyzer) countDependents(issueID string) int {
	count := 0
	nodeID, exists := a.idToNode[issueID]
	if !exists {
		return 0
	}
	to := a.g.To(nodeID)
	for to.Next() {
		dependentID := a.nodeToID[to.Node().ID()]
		dependent, ok := a.issueMap[dependentID]
		if ok && !isClosedLikeStatus(dependent.Status) {
			count++
		}
	}
	return count
}

// generateTopKSet implements greedy submodular selection to find a feasible
// sequence of at most k issues that maximizes downstream unlocks (bv-145).
func (a *Analyzer) generateTopKSet(k int) *TopKSetResult {
	if k <= 0 {
		k = 5 // default
	}

	// Count the selected non-closed, non-deferred universe for status metadata.
	// Selection below is stricter: every pick must be actionable after the picks
	// before it have been simulated as complete. Graph context is not a candidate.
	potentialCandidates := 0
	for _, issue := range a.issueMap {
		if a.IsCandidate(issue.ID) && !isClosedLikeStatus(issue.Status) && !issue.IsDeferredAt(a.now) && !isWithheldIssue(&issue) {
			potentialCandidates++
		}
	}

	if potentialCandidates == 0 {
		return &TopKSetResult{
			Status: FeatureStatus{
				State:  "available",
				Count:  0,
				Reason: "No actionable issues",
			},
			HowToUse: DefaultUsageHints()["topk_set"],
		}
	}

	// Track which issues we've "completed" in our greedy selection
	completed := make(map[string]bool)
	var items []TopKSetItem
	var marginalGains []int
	totalGain := 0

	// Greedy selection: at each step, consider only issues that are actionable
	// after the preceding selections. This keeps "work these in order" honest:
	// a blocked high-fanout node can never precede its prerequisite.
	actionable := a.getActionableIssuesAfterCompletions(completed)
	before := a.initialUnblockReadySet(actionable)
	for i := 0; i < k; i++ {
		if len(actionable) == 0 {
			break
		}
		sweep := a.rankActionableFrontier(actionable)

		bestID := ""
		bestGain := -1
		var bestUnblocks []string

		// rankActionableFrontier returns ID-sorted results, so the
		// explicit tie-break below is defensive as well as deterministic.
		for _, candidate := range sweep {
			candID := candidate.ID
			unblocks := a.computeMarginalUnblocksFromBefore(candID, completed, before)
			gain := len(unblocks)
			// Tie-break by ID for determinism
			if gain > bestGain || (gain == bestGain && (bestID == "" || candID < bestID)) {
				bestID = candID
				bestGain = gain
				bestUnblocks = unblocks
			}
		}

		if bestID == "" {
			break // no more candidates
		}

		// Select this candidate and incrementally update actionable + before
		completed[bestID] = true
		delete(before, bestID)
		nextActionable := make([]model.Issue, 0, len(actionable)-1+len(bestUnblocks))
		for _, iss := range actionable {
			if iss.ID != bestID {
				nextActionable = append(nextActionable, iss)
			}
		}
		addedCandidate := false
		for _, uid := range bestUnblocks {
			if !before[uid] {
				before[uid] = true
				if a.IsCandidate(uid) {
					if uIss, ok := a.issueMap[uid]; ok {
						nextActionable = append(nextActionable, uIss)
						addedCandidate = true
					}
				}
			}
		}
		if addedCandidate {
			sort.Slice(nextActionable, func(i, j int) bool {
				return nextActionable[i].ID < nextActionable[j].ID
			})
		}
		actionable = nextActionable

		title := ""
		if issue, exists := a.issueMap[bestID]; exists {
			title = issue.Title
		}
		items = append(items, TopKSetItem{
			ID:           bestID,
			Title:        title,
			MarginalGain: bestGain,
			Unblocks:     bestUnblocks,
		})
		marginalGains = append(marginalGains, bestGain)
		totalGain += bestGain
	}

	// Reaching the output limit only means truncation when the simulated state
	// has another feasible pick. Counting every remaining open issue produced a
	// false capped claim for issues stranded in a dependency cycle.
	hasNextFeasiblePick := len(items) >= k && len(actionable) > 0
	status := FeatureStatus{
		State:   "available",
		Count:   len(items),
		Capped:  hasNextFeasiblePick,
		Limited: potentialCandidates,
	}
	if len(items) == 0 {
		status.Reason = "No actionable issues"
	}

	return &TopKSetResult{
		Status:       status,
		Items:        items,
		TotalGain:    totalGain,
		MarginalGain: marginalGains,
		HowToUse:     DefaultUsageHints()["topk_set"],
	}
}

func issueIDSet(issues []model.Issue) map[string]bool {
	result := make(map[string]bool, len(issues))
	for _, issue := range issues {
		result[issue.ID] = true
	}
	return result
}

func (a *Analyzer) initialUnblockReadySet(actionable []model.Issue) map[string]bool {
	result := issueIDSet(actionable)
	if a.unblockIDs == nil {
		return result
	}
	readiness := a.Readiness()
	for id := range a.unblockIDs {
		if !result[id] && readiness.Ready(id, a.now) {
			result[id] = true
		}
	}
	return result
}

// rankActionableFrontier bounds candidate sweeps on large graphs (>500 issues)
// to the top maxInsightsCandidateSweep actionable issues ranked deterministically
// by downstream unlock frontier size, active dependents, priority, and ID,
// re-sorted by ID so tie-breaking remains strictly deterministic.
func (a *Analyzer) rankActionableFrontier(actionable []model.Issue) []model.Issue {
	if len(a.issueMap) <= largeInsightsGraphThreshold || len(actionable) <= maxInsightsCandidateSweep {
		return actionable
	}
	type rankedIssue struct {
		issue      model.Issue
		unlockSize int
		activeDeps int
	}
	scored := make([]rankedIssue, len(actionable))
	for i, iss := range actionable {
		scored[i] = rankedIssue{
			issue:      iss,
			unlockSize: len(a.directUnlockFrontier(iss.ID)),
			activeDeps: a.countDependents(iss.ID),
		}
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].unlockSize != scored[j].unlockSize {
			return scored[i].unlockSize > scored[j].unlockSize
		}
		if scored[i].activeDeps != scored[j].activeDeps {
			return scored[i].activeDeps > scored[j].activeDeps
		}
		if scored[i].issue.Priority != scored[j].issue.Priority {
			return scored[i].issue.Priority < scored[j].issue.Priority
		}
		return scored[i].issue.ID < scored[j].issue.ID
	})
	top := make([]model.Issue, maxInsightsCandidateSweep)
	for i := 0; i < maxInsightsCandidateSweep; i++ {
		top[i] = scored[i].issue
	}
	sort.Slice(top, func(i, j int) bool {
		return top[i].ID < top[j].ID
	})
	return top
}

// computeMarginalUnblocksFromBefore returns newly actionable IDs after completing
// issueID on top of alreadyCompleted. before is the actionable ID set for
// alreadyCompleted, shared by callers evaluating independent candidates.
func (a *Analyzer) computeMarginalUnblocksFromBefore(issueID string, alreadyCompleted, before map[string]bool) []string {
	frontier := a.directUnlockFrontier(issueID)
	if len(frontier) == 0 {
		return nil
	}
	readiness := a.Readiness()
	var unblocks []string
	if len(alreadyCompleted) == 0 {
		for _, id := range frontier {
			if !before[id] && a.IsUnblockCandidate(id) && readiness.ReadyAfterSingle(id, a.now, issueID) {
				unblocks = append(unblocks, id)
			}
		}
		return unblocks
	}

	had, existed := alreadyCompleted[issueID]
	alreadyCompleted[issueID] = true

	for _, id := range frontier {
		// Already-actionable issues cannot be new unlocks. Evaluate only the
		// affected downstream frontier instead of scanning every issue in the graph.
		if !before[id] && a.IsUnblockCandidate(id) && readiness.ReadyAfter(id, a.now, alreadyCompleted) {
			unblocks = append(unblocks, id)
		}
	}
	if !existed {
		delete(alreadyCompleted, issueID)
	} else {
		alreadyCompleted[issueID] = had
	}
	return unblocks
}

// generateCoverageSet computes a bounded greedy vertex-cover heuristic over blocking edges.
// Uses only open non-withheld issues; returns deterministic ordering with caps.
func (a *Analyzer) generateCoverageSet(limit int) *CoverageSetResult {
	if limit <= 0 {
		limit = 5
	}

	// Build edge list of blocking deps between non-closed, non-withheld issues
	type edge struct{ from, to string }
	var edges []edge
	seenEdges := make(map[edge]struct{})
	totalDegree := make(map[string]int)
	incident := make(map[string][]int)
	for id, issue := range a.issueMap {
		if !a.IsCandidate(id) || isClosedLikeStatus(issue.Status) || isWithheldIssue(&issue) {
			continue
		}
		for _, dep := range issue.Dependencies {
			if dep == nil || !dep.Type.IsBlocking() || dep.DependsOnID == id {
				continue
			}
			if !a.IsCandidate(dep.DependsOnID) {
				continue
			}
			if target, ok := a.issueMap[dep.DependsOnID]; ok && !isClosedLikeStatus(target.Status) && !isWithheldIssue(&target) {
				e := edge{from: id, to: dep.DependsOnID}
				if _, seen := seenEdges[e]; !seen {
					seenEdges[e] = struct{}{}
					idx := len(edges)
					edges = append(edges, e)
					totalDegree[e.from]++
					totalDegree[e.to]++
					incident[e.from] = append(incident[e.from], idx)
					if e.to != e.from {
						incident[e.to] = append(incident[e.to], idx)
					}
				}
			}
		}
	}
	totalEdges := len(edges)
	if totalEdges == 0 {
		return &CoverageSetResult{
			Status: FeatureStatus{
				State:  "available",
				Count:  0,
				Reason: "No blocking edges to cover",
			},
			EdgesCovered:  0,
			TotalEdges:    0,
			CoverageRatio: 1.0,
			Rationale:     "Graph has no blocking dependencies.",
			HowToUse:      DefaultUsageHints()["coverage_set"],
		}
	}

	// Track uncovered edges and incremental node degrees
	covered := make([]bool, len(edges))
	uncoveredCount := len(edges)
	curDeg := make(map[string]int, len(totalDegree))
	for id, d := range totalDegree {
		curDeg[id] = d
	}

	var items []CoverageItem
	selection := 0
	edgesCovered := 0

	for uncoveredCount > 0 && len(items) < limit {
		// pick node with highest current uncovered degree (tie-break lexicographically)
		bestID := ""
		bestDeg := 0
		for id, d := range curDeg {
			if d <= 0 {
				continue
			}
			if d > bestDeg || (d == bestDeg && (bestID == "" || id < bestID)) {
				bestID, bestDeg = id, d
			}
		}
		if bestID == "" {
			break
		}

		// remove all edges incident to bestID and update neighbor degrees
		added := 0
		for _, idx := range incident[bestID] {
			if !covered[idx] {
				e := edges[idx]
				covered[idx] = true
				uncoveredCount--
				added++
				if e.from == bestID {
					curDeg[e.to]--
				} else {
					curDeg[e.from]--
				}
			}
		}
		delete(curDeg, bestID)
		edgesCovered += added
		selection++

		title := ""
		if issue, ok := a.issueMap[bestID]; ok {
			title = issue.Title
		}

		items = append(items, CoverageItem{
			ID:           bestID,
			Title:        title,
			EdgesAdded:   added,
			TotalDegree:  totalDegree[bestID],
			SelectionSeq: selection,
		})
	}

	capped := uncoveredCount > 0
	return &CoverageSetResult{
		Status: FeatureStatus{
			State:   "available",
			Count:   len(items),
			Capped:  capped,
			Limited: len(edges),
		},
		Items:         items,
		EdgesCovered:  edgesCovered,
		TotalEdges:    totalEdges,
		CoverageRatio: float64(edgesCovered) / float64(totalEdges),
		Rationale:     "Greedy vertex-cover heuristic: iteratively pick highest uncovered degree until edges are covered or cap is reached.",
		HowToUse:      DefaultUsageHints()["coverage_set"],
	}
}

// generateKPaths finds the k longest critical paths through the dependency graph (bv-153).
// Uses topological sort with DP to compute longest path distances, then reconstructs
// paths from nodes with highest distances. Only considers blocking edges between open issues.
func (a *Analyzer) generateKPaths(k int, pathLengthCap int) *KPathsResult {
	if k <= 0 {
		k = 5
	}
	if pathLengthCap <= 0 {
		pathLengthCap = 50
	}

	// Build adjacency list of blocking deps between non-closed issues
	// adj[from] = list of nodes that depend on 'from' (i.e., from blocks them)
	type nodeInfo struct {
		id    string
		index int
	}
	var nodes []nodeInfo
	idToIndex := make(map[string]int)

	// Collect non-closed candidate issues plus their transitive non-closed
	// upstream prerequisites so scoped critical paths preserve full blocker
	// chains while excluding disconnected or downstream out-of-scope subgraphs.
	relevant := make(map[string]bool, len(a.issueMap))
	var queue []string
	for id, issue := range a.issueMap {
		if a.IsCandidate(id) && !isClosedLikeStatus(issue.Status) {
			relevant[id] = true
			queue = append(queue, id)
		}
	}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		issue, ok := a.issueMap[curr]
		if !ok {
			continue
		}
		for _, dep := range issue.Dependencies {
			if dep == nil || !dep.Type.IsBlocking() || relevant[dep.DependsOnID] {
				continue
			}
			blocker, exists := a.issueMap[dep.DependsOnID]
			if !exists || isClosedLikeStatus(blocker.Status) {
				continue
			}
			relevant[dep.DependsOnID] = true
			queue = append(queue, dep.DependsOnID)
		}
	}
	for id := range relevant {
		idToIndex[id] = len(nodes)
		nodes = append(nodes, nodeInfo{id: id, index: len(nodes)})
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].id < nodes[j].id })
	// Re-index after sorting for determinism
	for i, n := range nodes {
		idToIndex[n.id] = i
	}

	n := len(nodes)
	if n == 0 {
		return &KPathsResult{
			Status: FeatureStatus{
				State:  "available",
				Count:  0,
				Reason: "No open issues",
			},
			HowToUse: DefaultUsageHints()["k_paths"],
		}
	}

	// Build adjacency: adj[i] = nodes that i blocks (i.e., they depend on i)
	adj := make([][]int, n)
	inDegree := make([]int, n)
	seenBlockerEpoch := make([]int, n)
	epoch := 0

	for _, node := range nodes {
		issue := a.issueMap[node.id]
		epoch++
		for _, dep := range issue.Dependencies {
			if dep == nil || !dep.Type.IsBlocking() {
				continue
			}
			// dep.DependsOnID blocks node.id
			fromIdx, ok := idToIndex[dep.DependsOnID]
			if !ok {
				continue // blocker is closed or not in graph
			}
			if seenBlockerEpoch[fromIdx] == epoch {
				continue
			}
			seenBlockerEpoch[fromIdx] = epoch
			toIdx := idToIndex[node.id]
			adj[fromIdx] = append(adj[fromIdx], toIdx)
			inDegree[toIdx]++
		}
	}

	// Sort adjacency lists for determinism
	for i := range adj {
		sort.Ints(adj[i])
	}

	// Kahn's algorithm for topological sort using min-heap for determinism
	// Min-heap gives O(log k) per operation vs O(k log k) for sorting each iteration
	var topoOrder []int
	pq := &intHeap{}
	for i := 0; i < n; i++ {
		if inDegree[i] == 0 {
			*pq = append(*pq, i)
		}
	}
	heap.Init(pq) // O(k) heapify

	tempInDegree := make([]int, n)
	copy(tempInDegree, inDegree)

	for pq.Len() > 0 {
		// Pop smallest index for deterministic processing - O(log k)
		u := heap.Pop(pq).(int)
		topoOrder = append(topoOrder, u)

		for _, v := range adj[u] {
			tempInDegree[v]--
			if tempInDegree[v] == 0 {
				heap.Push(pq, v) // O(log k)
			}
		}
	}

	// A partial topological order cannot support an honest longest-path result:
	// paths through or downstream of a cycle would be silently omitted. Fail
	// closed and direct the caller to the cycle-break feature instead.
	if len(topoOrder) != n {
		return &KPathsResult{
			Status: FeatureStatus{
				State:  "skipped",
				Reason: "Dependency graph contains a cycle; break cycles before computing critical paths",
			},
			HowToUse: DefaultUsageHints()["k_paths"],
		}
	}

	// DP for longest path distances and predecessor tracking
	dist := make([]int, n) // dist[i] = length of longest path ending at i
	pred := make([]int, n) // pred[i] = predecessor on longest path (-1 if source)
	source := make([]int, n)
	for i := range pred {
		pred[i] = -1
		source[i] = i
	}

	// Process in topological order
	for _, u := range topoOrder {
		for _, v := range adj[u] {
			if dist[u]+1 > dist[v] {
				dist[v] = dist[u] + 1
				pred[v] = u
				source[v] = source[u]
			} else if dist[u]+1 == dist[v] && (pred[v] == -1 || u < pred[v]) {
				// Tie-break: prefer smaller index predecessor for determinism
				pred[v] = u
				source[v] = source[u]
			}
		}
	}

	// Find nodes with longest paths (these are our path endpoints)
	type pathEnd struct {
		idx    int
		length int
		id     string
	}
	var pathEnds []pathEnd
	for i := 0; i < n; i++ {
		if !a.IsCandidate(nodes[i].id) {
			continue
		}
		pathEnds = append(pathEnds, pathEnd{idx: i, length: dist[i], id: nodes[i].id})
	}

	// Sort by length (descending), then by ID (ascending) for determinism
	sort.Slice(pathEnds, func(i, j int) bool {
		if pathEnds[i].length != pathEnds[j].length {
			return pathEnds[i].length > pathEnds[j].length
		}
		return pathEnds[i].id < pathEnds[j].id
	})

	// Reconstruct paths from top k endpoints
	var paths []CriticalPath
	usedSources := make(map[int]bool) // Avoid returning duplicate paths (same source)
	pathLengthCapped := false

	for _, pe := range pathEnds {
		if len(paths) >= k {
			break
		}
		// Skip trivial paths (single node, no dependencies)
		if pe.length == 0 {
			continue
		}

		// Reconstruct path by walking predecessors
		var pathIndices []int
		curr := pe.idx
		for curr != -1 {
			pathIndices = append(pathIndices, curr)
			curr = pred[curr]
		}

		// Path is in reverse order (sink to source), reverse it
		for i, j := 0, len(pathIndices)-1; i < j; i, j = i+1, j-1 {
			pathIndices[i], pathIndices[j] = pathIndices[j], pathIndices[i]
		}

		// Check if we already have a path from this source
		if len(pathIndices) > 0 {
			pathSource := source[pe.idx]
			if usedSources[pathSource] {
				continue // Skip duplicate source paths
			}
			usedSources[pathSource] = true
		}

		// Convert indices to issue IDs
		truncated := false
		if len(pathIndices) > pathLengthCap {
			pathIndices = pathIndices[:pathLengthCap]
			truncated = true
			pathLengthCapped = true
		}

		issueIDs := make([]string, len(pathIndices))
		for i, idx := range pathIndices {
			issueIDs[i] = nodes[idx].id
		}

		paths = append(paths, CriticalPath{
			Rank:      len(paths) + 1,
			Length:    len(issueIDs),
			IssueIDs:  issueIDs,
			Truncated: truncated,
		})
	}

	// Count the representative paths eligible for output, one per source. Using
	// every non-trivial endpoint here would make status.capped claim omissions
	// even when those endpoints are deliberately suppressed as duplicate-source
	// variants.
	representativeSources := make(map[int]struct{})
	for _, pe := range pathEnds {
		if pe.length > 0 {
			representativeSources[source[pe.idx]] = struct{}{}
		}
	}
	representativeCount := len(representativeSources)

	return &KPathsResult{
		Status: FeatureStatus{
			State:   "available",
			Count:   len(paths),
			Capped:  pathLengthCapped || (len(paths) >= k && representativeCount > k),
			Limited: representativeCount,
		},
		Paths:    paths,
		HowToUse: DefaultUsageHints()["k_paths"],
	}
}

// generateParallelCut finds nodes that maximize parallel work opportunities (bv-154).
// A node has positive "parallel gain" if completing it would unblock more than one
// dependent, increasing the number of items that can be worked on in parallel.
func (a *Analyzer) generateParallelCut(limit int) *ParallelCutResult {
	if limit <= 0 {
		limit = 5
	}

	actionable := a.getActionableIssuesAfterCompletions(nil)
	if len(actionable) == 0 {
		return &ParallelCutResult{
			Status: FeatureStatus{
				State:  "available",
				Count:  0,
				Reason: "No actionable issues",
			},
			MaxParallel: 0,
			HowToUse:    DefaultUsageHints()["parallel_cut"],
		}
	}

	before := a.initialUnblockReadySet(actionable)

	// Calculate parallel gain only for work that can actually start now. The
	// canonical readiness simulation handles blocking dependency types,
	// defer_until, and transitive parent-blocked propagation together.
	type parallelCandidate struct {
		id            string
		parallelGain  int
		enabledTracks []string
	}
	var candidates []parallelCandidate
	forkEligible := make([]model.Issue, 0, len(actionable))
	for _, issue := range actionable {
		if len(a.directUnlockFrontier(issue.ID)) >= 2 {
			forkEligible = append(forkEligible, issue)
		}
	}
	sweep := a.rankActionableFrontier(forkEligible)

	for _, issue := range sweep {
		id := issue.ID
		newlyActionable := a.computeMarginalUnblocksFromBefore(id, nil, before)

		// Parallel gain = newly actionable - 1 (the completed node leaves the actionable pool)
		// Positive gain means net increase in parallel work opportunities
		parallelGain := len(newlyActionable) - 1

		if parallelGain > 0 {
			candidates = append(candidates, parallelCandidate{
				id:            id,
				parallelGain:  parallelGain,
				enabledTracks: newlyActionable,
			})
		}
	}

	// Sort by parallel gain descending, then by ID for determinism
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].parallelGain != candidates[j].parallelGain {
			return candidates[i].parallelGain > candidates[j].parallelGain
		}
		return candidates[i].id < candidates[j].id
	})

	originalCandidateCount := len(candidates)
	// Cap to limit
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	// Build suggestions
	suggestions := make([]ParallelCutItem, len(candidates))
	for i, c := range candidates {
		title := ""
		if issue, ok := a.issueMap[c.id]; ok {
			title = issue.Title
		}
		suggestions[i] = ParallelCutItem{
			ID:            c.id,
			Title:         title,
			ParallelGain:  c.parallelGain,
			EnabledTracks: c.enabledTracks,
		}
	}

	// Project the ready width after completing the returned cut as a set. Summing
	// each candidate's independent marginal gain misses issues that require two or
	// more suggested blockers to complete before becoming actionable.
	completedCut := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		completedCut[c.id] = true
	}
	maxParallel := len(actionable) - len(completedCut)
	if len(completedCut) > 0 {
		readiness := a.Readiness()
		seenCutFrontier := make(map[string]bool)
		for _, c := range candidates {
			for _, uid := range a.directUnlockFrontier(c.id) {
				if seenCutFrontier[uid] || before[uid] || completedCut[uid] {
					continue
				}
				seenCutFrontier[uid] = true
				if a.IsUnblockCandidate(uid) && readiness.ReadyAfter(uid, a.now, completedCut) {
					maxParallel++
				}
			}
		}
	}

	return &ParallelCutResult{
		Status: FeatureStatus{
			State:   "available",
			Count:   len(suggestions),
			Capped:  originalCandidateCount > limit,
			Limited: originalCandidateCount,
		},
		Suggestions: suggestions,
		MaxParallel: maxParallel,
		HowToUse:    DefaultUsageHints()["parallel_cut"],
	}
}

// measuredDurationMs converts a measured wall-clock elapsed duration to
// milliseconds, rounding positive sub-millisecond runs up to 1ms so fast
// sweeps are not dropped by json:"duration_ms,omitempty" (pinned-clock callers
// explicitly clear DurationMs to 0).
func measuredDurationMs(start time.Time) int64 {
	if ms := time.Since(start).Milliseconds(); ms > 0 {
		return ms
	}
	return 1
}

// generateParallelGain measures, for every actionable issue, how many extra
// independent work tracks would open if that issue were closed now (bv-129).
//
// A track is a connected component of the non-closed dependency graph
// (blocking and parent-child edges, the grouping plan.go uses) that contains
// at least one actionable issue. For candidate X the graph is re-grouped with
// X removed and the actionable set becomes (actionable - X) + unblocks(X).
//
// Cost is O(actionable x (V+E)). The sweep is skipped above
// parallelGainMaxIssues and stops early when the Phase-2 budget from
// parallelGainBudget is exhausted, reporting the partial list as capped.
func (a *Analyzer) generateParallelGain(limit int) *ParallelGainResult {
	start := time.Now()
	if limit <= 0 {
		limit = 5
	}
	result := &ParallelGainResult{HowToUse: DefaultUsageHints()["parallel_gain"]}

	activeCandidateCount := 0
	for id, issue := range a.issueMap {
		if !isClosedLikeStatus(issue.Status) && a.IsCandidate(id) {
			activeCandidateCount++
		}
	}
	if activeCandidateCount > parallelGainMaxIssues {
		result.Status = FeatureStatus{
			State:  "skipped",
			Reason: fmt.Sprintf("size: %d issues exceeds the %d-issue cap", activeCandidateCount, parallelGainMaxIssues),
		}
		return result
	}

	// Open issues in sorted order so every walk below is deterministic.
	// When candidate-scoped, restrict openIDs to active candidates (and explicit
	// unblock-scope dependents) plus their open transitive blockers so large
	// out-of-scope PreRecipeIssues neither skip the sweep nor inflate tracksNow.
	var openIDs []string
	if a.HasScope() || a.unblockIDs != nil {
		keepOpen := make(map[string]bool, activeCandidateCount)
		queue := make([]string, 0, activeCandidateCount)
		for id, issue := range a.issueMap {
			if isClosedLikeStatus(issue.Status) {
				continue
			}
			if a.IsCandidate(id) || a.IsUnblockCandidate(id) {
				keepOpen[id] = true
				queue = append(queue, id)
			}
		}
		for head := 0; head < len(queue); head++ {
			cur := queue[head]
			for _, dep := range a.issueMap[cur].Dependencies {
				if dep == nil || !(dep.Type.IsBlocking() || dep.Type == model.DepParentChild) {
					continue
				}
				blk, ok := a.issueMap[dep.DependsOnID]
				if !ok || isClosedLikeStatus(blk.Status) || keepOpen[dep.DependsOnID] {
					continue
				}
				keepOpen[dep.DependsOnID] = true
				queue = append(queue, dep.DependsOnID)
			}
		}
		if len(keepOpen) > parallelGainMaxIssues {
			result.Status = FeatureStatus{
				State:  "skipped",
				Reason: fmt.Sprintf("size: %d issues exceeds the %d-issue cap", len(keepOpen), parallelGainMaxIssues),
			}
			return result
		}
		openIDs = make([]string, 0, len(keepOpen))
		for id := range keepOpen {
			openIDs = append(openIDs, id)
		}
	} else {
		openIDs = make([]string, 0, activeCandidateCount)
		for id, issue := range a.issueMap {
			if !isClosedLikeStatus(issue.Status) {
				openIDs = append(openIDs, id)
			}
		}
	}
	sort.Strings(openIDs)
	nOpen := len(openIDs)
	openIdx := make(map[string]int32, nOpen)
	for i, id := range openIDs {
		openIdx[id] = int32(i)
	}

	// Undirected edges between open issues, matching findConnectedComponents.
	var intEdges [][2]int32
	deg := make([]int32, nOpen)
	type idxPair struct{ lo, hi int32 }
	seenPairs := make(map[idxPair]struct{}, nOpen)
	for uIdx, id := range openIDs {
		u := int32(uIdx)
		for _, dep := range a.issueMap[id].Dependencies {
			if dep == nil || !(dep.Type.IsBlocking() || dep.Type == model.DepParentChild) {
				continue
			}
			v, ok := openIdx[dep.DependsOnID]
			if !ok || u == v {
				continue
			}
			lo, hi := u, v
			if lo > hi {
				lo, hi = hi, lo
			}
			pair := idxPair{lo: lo, hi: hi}
			if _, exists := seenPairs[pair]; exists {
				continue
			}
			seenPairs[pair] = struct{}{}
			intEdges = append(intEdges, [2]int32{lo, hi})
			deg[u]++
			deg[v]++
		}
	}

	actionable := a.GetActionableIssues()
	actionableIDs := make([]string, 0, len(actionable))
	actionableIndices := make([]int32, 0, len(actionable))
	for _, iss := range actionable {
		actionableIDs = append(actionableIDs, iss.ID)
		if idx, ok := openIdx[iss.ID]; ok {
			actionableIndices = append(actionableIndices, idx)
		}
	}
	sort.Strings(actionableIDs)
	beforeReady := a.initialUnblockReadySet(actionable)

	parent := make([]int32, nOpen)
	for i := int32(0); i < int32(nOpen); i++ {
		parent[i] = i
	}
	find := func(x int32) int32 {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	for _, e := range intEdges {
		pu, pv := find(e[0]), find(e[1])
		if pu == pv {
			continue
		}
		if pu < pv {
			parent[pv] = pu
		} else {
			parent[pu] = pv
		}
	}

	rootToComp := make([]int32, nOpen)
	for i := range rootToComp {
		rootToComp[i] = -1
	}
	compOfNode := make([]int32, nOpen)
	var compNodes [][]int32
	for i := int32(0); i < int32(nOpen); i++ {
		r := find(i)
		c := rootToComp[r]
		if c < 0 {
			c = int32(len(compNodes))
			rootToComp[r] = c
			compNodes = append(compNodes, nil)
		}
		compOfNode[i] = c
		compNodes[c] = append(compNodes[c], i)
	}
	nComps := len(compNodes)
	compEdges := make([][][2]int32, nComps)
	for _, e := range intEdges {
		c := compOfNode[e[0]]
		compEdges[c] = append(compEdges[c], e)
	}
	compAct := make([][]int32, nComps)
	for _, idx := range actionableIndices {
		c := compOfNode[idx]
		compAct[c] = append(compAct[c], idx)
	}
	compActiveNow := make([]bool, nComps)
	tracksNow := 0
	for c := 0; c < nComps; c++ {
		if len(compAct[c]) > 0 {
			compActiveNow[c] = true
			tracksNow++
		}
	}
	result.CurrentParallel = tracksNow

	seenRoot := make([]int32, nOpen)
	seenExtComp := make([]int32, nComps)
	var epoch int32

	// countTracksIdx recomputes connected components ONLY inside excludedIdx's
	// base component (all other base components are unaffected by removing
	// excludedIdx) and accounts for any newly unblocked open issues.
	countTracksIdx := func(excludedIdx int32, extraIndices []int32) int {
		epoch++
		curEpoch := epoch
		c0 := compOfNode[excludedIdx]
		localBefore := 0
		if compActiveNow[c0] {
			localBefore = 1
		}
		for _, v := range compNodes[c0] {
			parent[v] = v
		}
		for _, e := range compEdges[c0] {
			u, v := e[0], e[1]
			if u == excludedIdx || v == excludedIdx {
				continue
			}
			pu, pv := find(u), find(v)
			if pu == pv {
				continue
			}
			if pu < pv {
				parent[pv] = pu
			} else {
				parent[pu] = pv
			}
		}
		localAfter := 0
		for _, idx := range compAct[c0] {
			if idx == excludedIdx {
				continue
			}
			r := find(idx)
			if seenRoot[r] != curEpoch {
				seenRoot[r] = curEpoch
				localAfter++
			}
		}
		extGain := 0
		for _, idx := range extraIndices {
			if idx == excludedIdx {
				continue
			}
			cu := compOfNode[idx]
			if cu == c0 {
				r := find(idx)
				if seenRoot[r] != curEpoch {
					seenRoot[r] = curEpoch
					localAfter++
				}
			} else if !compActiveNow[cu] && seenExtComp[cu] != curEpoch {
				seenExtComp[cu] = curEpoch
				extGain++
			}
		}
		return tracksNow - localBefore + localAfter + extGain
	}

	if len(actionableIDs) == 0 {
		result.Status = FeatureStatus{
			State:      "computed",
			Count:      0,
			Reason:     "No actionable issues",
			DurationMs: measuredDurationMs(start),
		}
		return result
	}

	budget := a.parallelGainBudgetForSubgraph(nOpen, len(intEdges))
	var deadline time.Time
	if budget > 0 {
		deadline = start.Add(budget)
	}

	type pgCandidate struct {
		id       string
		idx      int32
		deg      int32
		unblocks []string
		priority int
	}
	nonTrivial := make([]pgCandidate, 0, len(actionableIDs))
	trivialSkipped := 0
	for _, id := range actionableIDs {
		if !a.IsCandidate(id) {
			continue
		}
		candIdx, ok := openIdx[id]
		if !ok {
			trivialSkipped++
			continue
		}
		unblocks := a.computeMarginalUnblocksFromBefore(id, nil, beforeReady)
		// Mathematical pruning: an isolated vertex (deg==0) or a leaf (deg==1)
		// cannot disconnect its open component, so unless out-of-graph parent links
		// exist it can never increase active tracks (gain <= 0).
		if deg[candIdx] <= 1 && (len(unblocks) == 0 || len(a.extParentLinked) == 0) {
			trivialSkipped++
			continue
		}
		nonTrivial = append(nonTrivial, pgCandidate{
			id:       id,
			idx:      candIdx,
			deg:      deg[candIdx],
			unblocks: unblocks,
			priority: a.issueMap[id].Priority,
		})
	}

	frontierCapped := false
	if nOpen > largeInsightsGraphThreshold && len(nonTrivial) > maxInsightsCandidateSweep {
		sort.Slice(nonTrivial, func(i, j int) bool {
			if len(nonTrivial[i].unblocks) != len(nonTrivial[j].unblocks) {
				return len(nonTrivial[i].unblocks) > len(nonTrivial[j].unblocks)
			}
			if nonTrivial[i].deg != nonTrivial[j].deg {
				return nonTrivial[i].deg > nonTrivial[j].deg
			}
			if nonTrivial[i].priority != nonTrivial[j].priority {
				return nonTrivial[i].priority < nonTrivial[j].priority
			}
			return nonTrivial[i].id < nonTrivial[j].id
		})
		nonTrivial = nonTrivial[:maxInsightsCandidateSweep]
		sort.Slice(nonTrivial, func(i, j int) bool {
			return nonTrivial[i].id < nonTrivial[j].id
		})
		frontierCapped = true
	}

	var items []ParallelGainItem
	var extraIndices []int32
	evaluated := trivialSkipped
	timedOut := false
	for _, cand := range nonTrivial {
		if !deadline.IsZero() && time.Now().After(deadline) {
			timedOut = true
			break
		}
		evaluated++

		extraIndices = extraIndices[:0]
		for _, u := range cand.unblocks {
			if uIdx, ok := openIdx[u]; ok {
				extraIndices = append(extraIndices, uIdx)
			}
		}
		tracksAfter := countTracksIdx(cand.idx, extraIndices)
		gain := tracksAfter - tracksNow
		if gain <= 0 {
			continue
		}
		pct := 0.0
		if tracksNow > 0 {
			pct = float64(gain) / float64(tracksNow) * 100
		}
		items = append(items, ParallelGainItem{
			ID:                cand.id,
			Title:             a.issueMap[cand.id].Title,
			CurrentParallel:   tracksNow,
			PotentialParallel: tracksAfter,
			Gain:              gain,
			GainPercent:       pct,
			Unblocks:          cand.unblocks,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Gain != items[j].Gain {
			return items[i].Gain > items[j].Gain
		}
		if len(items[i].Unblocks) != len(items[j].Unblocks) {
			return len(items[i].Unblocks) > len(items[j].Unblocks)
		}
		return items[i].ID < items[j].ID
	})

	total := len(items)
	if len(items) > limit {
		items = items[:limit]
	}
	status := FeatureStatus{
		State:      "computed",
		Count:      len(items),
		Capped:     total > limit || frontierCapped,
		Limited:    total,
		DurationMs: measuredDurationMs(start),
	}
	if timedOut {
		status.Capped = true
		status.Reason = fmt.Sprintf("time budget %s exhausted after %d of %d candidates", budget, evaluated, len(actionableIDs))
	} else if frontierCapped {
		status.Reason = fmt.Sprintf("frontier capped to top %d of %d actionable candidates", maxInsightsCandidateSweep, len(actionableIDs))
	}
	result.Status = status
	result.Metrics = items
	return result
}

// parallelGainBudget returns the wall-clock budget for the parallel-gain sweep:
// the betweenness timeout of the configured (SetConfig) or size-tier
// (ConfigForSize) analysis config, since both computations are in the same
// O(V*E) cost class. RunToCompletion (reproducible output) disables the budget.
func (a *Analyzer) parallelGainBudget() time.Duration {
	return a.parallelGainBudgetForSubgraph(len(a.issueMap), a.g.Edges().Len())
}

func (a *Analyzer) parallelGainBudgetForSubgraph(nodeCount, edgeCount int) time.Duration {
	var cfg AnalysisConfig
	if a.config != nil {
		cfg = *a.config
	} else {
		cfg = ConfigForSize(nodeCount, edgeCount)
	}
	if cfg.RunToCompletion {
		return 0
	}
	return cfg.BetweennessTimeout
}

// tree.go - Hierarchical tree view for epic/task/subtask relationships (bv-gllx)
package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/debug"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// TreeState represents the persistent state of the tree view (bv-zv7p).
// This is saved to .beads/tree-state.json to preserve expand/collapse state
// across sessions.
//
// File format (JSON):
//
//	{
//	  "version": 1,
//	  "expanded": {
//	    "bv-123": true,   // explicitly expanded
//	    "bv-456": false   // explicitly collapsed
//	  }
//	}
//
// Design notes:
//   - Only stores explicit user changes; nodes not in the map use default behavior
//   - Default: expanded for depth < 2, collapsed otherwise
//   - Version field enables future schema migrations
//   - Corrupted/missing file = use defaults (graceful degradation)
type TreeState struct {
	Version  int             `json:"version"`  // Schema version (currently 1)
	Expanded map[string]bool `json:"expanded"` // Issue ID -> explicitly set state
}

// TreeStateVersion is the current schema version for tree persistence
const TreeStateVersion = 1

// DefaultTreeState returns a new TreeState with sensible defaults
func DefaultTreeState() *TreeState {
	return &TreeState{
		Version:  TreeStateVersion,
		Expanded: make(map[string]bool),
	}
}

// treeStateFileName is the filename for persisted tree state
const treeStateFileName = "tree-state.json"

// TreeStatePath returns the path to the tree state file.
// By default this is .beads/tree-state.json in the current directory.
// The beadsDir parameter allows overriding the .beads directory location
// (e.g., from BEADS_DIR environment variable).
func TreeStatePath(beadsDir string) string {
	if beadsDir == "" {
		beadsDir = ".beads"
	}
	return filepath.Join(beadsDir, treeStateFileName)
}

// SetBeadsDir sets the beads directory for persistence (bv-19vz).
// This should be called before any expand/collapse operations if a custom
// beads directory is desired. When empty, persistence is disabled so tree
// navigation never writes to an unconfigured working directory.
func (t *TreeModel) SetBeadsDir(dir string) {
	if t.beadsDir != dir {
		t.beadsDir = dir
		t.hierarchyExpanded = nil
	}
}

// SetReadOnly marks the tree model as read-only (e.g., during --as-of or
// time-travel sessions) so expand/collapse changes are never persisted to disk.
func (t *TreeModel) SetReadOnly(readOnly bool) {
	t.readOnly = readOnly
}

// IsReadOnly reports whether persistence is disabled for this tree model.
func (t *TreeModel) IsReadOnly() bool {
	return t.readOnly
}

// persistenceDisabled reports whether reading/writing tree-state.json should be skipped.
func (t *TreeModel) persistenceDisabled() bool {
	return savedConfigDisabled() || t.readOnly || t.beadsDir == ""
}

// collectExpandOverrides walks the current tree roots and records explicit
// non-default expand/collapse states (ignoring secondary SharedRef leaf copies).
func (t *TreeModel) collectExpandOverrides() map[string]bool {
	overrides := make(map[string]bool)
	var walk func(node *IssueTreeNode)
	walk = func(node *IssueTreeNode) {
		if node == nil || node.Issue == nil || node.SharedRef {
			return
		}
		defaultExpanded := node.Depth < 2
		if node.Expanded != defaultExpanded {
			overrides[node.Issue.ID] = node.Expanded
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	for _, root := range t.roots {
		walk(root)
	}
	return overrides
}

// captureActiveExpandState stores the active mode's explicit expand/collapse
// overrides into its dedicated per-mode map so Hierarchy and Blocking modes
// never clobber one another.
func (t *TreeModel) captureActiveExpandState() {
	if t.mode == TreeModeBlocking {
		t.blockingExpanded = t.collectExpandOverrides()
	} else {
		t.hierarchyExpanded = t.collectExpandOverrides()
	}
}

// resetNodesToDefaultExpansion resets all non-SharedRef nodes to the default
// depth-based expansion (depth < 2) before applying per-mode overrides.
func (t *TreeModel) resetNodesToDefaultExpansion() {
	var walk func(node *IssueTreeNode)
	walk = func(node *IssueTreeNode) {
		if node == nil || node.SharedRef {
			return
		}
		node.Expanded = node.Depth < 2
		for _, child := range node.Children {
			walk(child)
		}
	}
	for _, root := range t.roots {
		walk(root)
	}
}

// saveState persists the current Hierarchy expand/collapse state to disk (bv-19vz).
// Only stores explicit user changes; nodes not in the map use default behavior.
// Strict no-op in TreeModeBlocking, when BV_NO_SAVED_CONFIG is set, when read-only,
// or when beadsDir is unset.
func (t *TreeModel) saveState() {
	if t.mode != TreeModeHierarchy {
		return
	}
	t.hierarchyExpanded = t.collectExpandOverrides()
	if t.persistenceDisabled() {
		return
	}

	state := &TreeState{
		Version:  TreeStateVersion,
		Expanded: make(map[string]bool, len(t.hierarchyExpanded)),
	}
	for id, exp := range t.hierarchyExpanded {
		state.Expanded[id] = exp
	}

	// Write to file
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		debug.Log("tree: failed to marshal tree state: %v", err)
		return
	}

	path := TreeStatePath(t.beadsDir)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		debug.Log("tree: failed to create state directory %s: %v", dir, err)
		return
	}

	if err := writeTreeStateFile(path, data); err != nil {
		debug.Log("tree: failed to write tree state to %s: %v", path, err)
		return
	}
}

func writeTreeStateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmpFile, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary tree state: %w", err)
	}

	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temporary tree state: %w", err)
	}
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("chmod temporary tree state: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temporary tree state: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace tree state: %w", err)
	}

	cleanup = false
	return nil
}

// loadState restores expand/collapse state for the active mode (bv-afcm).
// TreeModeBlocking uses its separate in-memory blockingExpanded map and never
// reads or mutates .beads/tree-state.json. TreeModeHierarchy uses in-memory
// hierarchyExpanded when present, or loads .beads/tree-state.json on first build.
func (t *TreeModel) loadState() {
	t.resetNodesToDefaultExpansion()

	if t.mode == TreeModeBlocking {
		if len(t.blockingExpanded) > 0 {
			t.applyState(&TreeState{Version: TreeStateVersion, Expanded: t.blockingExpanded})
		}
		return
	}

	if t.hierarchyExpanded != nil {
		t.applyState(&TreeState{Version: TreeStateVersion, Expanded: t.hierarchyExpanded})
		return
	}

	if savedConfigDisabled() || t.beadsDir == "" {
		return
	}

	path := TreeStatePath(t.beadsDir)
	data, err := os.ReadFile(path)
	if err != nil {
		// File doesn't exist = first run, use defaults
		return
	}

	var state TreeState
	if err := json.Unmarshal(data, &state); err != nil {
		debug.Log("tree: invalid tree state file, using defaults: %v", err)
		return
	}
	if state.Version != TreeStateVersion {
		debug.Log("tree: unsupported tree state version %d, using defaults", state.Version)
		return
	}

	t.hierarchyExpanded = make(map[string]bool, len(state.Expanded))
	for id, exp := range state.Expanded {
		t.hierarchyExpanded[id] = exp
	}

	// Apply loaded state to nodes
	t.applyState(&state)
}

// applyState sets expand state on nodes based on loaded state (bv-afcm).
// Unknown IDs in state are silently ignored (stale IDs handled by bv-0jaz).
func (t *TreeModel) applyState(state *TreeState) {
	if state == nil || len(state.Expanded) == 0 {
		return
	}

	for id, expanded := range state.Expanded {
		if node, ok := t.issueMap[id]; ok && !node.SharedRef {
			node.Expanded = expanded
		}
		// If ID not found, it's stale - ignore
	}
}

// TreeViewMode determines what relationships are displayed
type TreeViewMode int

const (
	TreeModeHierarchy TreeViewMode = iota // parent-child deps (default)
	TreeModeBlocking                      // blocking deps
)

const (
	maxBlockingTreeDepth = 64
	maxBlockingTreeNodes = 10000
)

// IssueTreeNode represents a node in the hierarchical issue tree
type IssueTreeNode struct {
	Issue     *model.Issue     // Reference to the actual issue
	Children  []*IssueTreeNode // Child nodes
	Expanded  bool             // Is this node expanded?
	Depth     int              // Nesting level (0 = root)
	Parent    *IssueTreeNode   // Back-reference for navigation
	SharedRef bool             // True when attached as a non-reexpanded shared DAG target
}

type treeNodeTelemetry struct {
	directUnblocks int
	activeBlockers int
	etaDays        float64
	hasETA         bool
}

// TreeModel manages the hierarchical tree view state
type TreeModel struct {
	roots          []*IssueTreeNode          // Root nodes (issues with no parent)
	flatList       []*IssueTreeNode          // Flattened visible nodes for navigation
	cursor         int                       // Current selection index in flatList
	theme          Theme                     // Visual styling
	mode           TreeViewMode              // Hierarchy vs blocking
	issueMap       map[string]*IssueTreeNode // Quick lookup by issue ID
	width          int                       // Available width
	height         int                       // Available height
	viewportOffset int                       // Index of first visible node (bv-r4ng)

	// Per-mode explicit expand/collapse state
	hierarchyExpanded map[string]bool
	blockingExpanded  map[string]bool

	// Build state
	built               bool           // Has tree been built?
	lastHash            string         // Hash of issues for cache invalidation
	issues              []model.Issue  // Cached source issues for mode switching
	orderIndex          map[string]int // Optional caller-defined sort ranking (roots & siblings)
	filterSummary       string         // Active filter/search/sort summary badge (#218)
	totalSourceCount    int            // Total unfiltered issue count when filterSummary is active
	hasParentChildEdges bool           // True when ≥1 parent-child edge exists in issues
	hasBlockingEdges    bool           // True when ≥1 blocking edge exists in issues

	// Optional enrichment telemetry (W28-3 + W33-5)
	workspaceMode     bool
	showPriorityHints bool
	priorityHints     map[string]*analysis.PriorityRecommendation
	riskByID          map[string]analysis.RiskSignals
	analyzer          *analysis.Analyzer
	analysis          *analysis.GraphStats
	etaCtx            *analysis.ETAContext
	rollupCache       map[string][2]int
	telemetryCache    map[string]treeNodeTelemetry

	// Persistence state (bv-19vz)
	beadsDir string // Directory containing .beads (for tree-state.json)
	readOnly bool   // When true, saveState is a strict no-op (e.g., --as-of / time-travel)

	// Multi-issue Batch What-If state (W38-5, matching Graph/Actionable/Board parity)
	whatIfBatchIDs    []string
	whatIfBatchSet    map[string]bool
	whatIfBatchResult *analysis.WhatIfBatchResult

	// Toggleable inline issue details pane (#218)
	showDetail          bool
	externalDetailShown bool
	detailVP            viewport.Model
	mdRenderer          *MarkdownRenderer
	detailCache         *treeDetailCache
	lastDetailID        string
	lastDetailWidth     int
	lastDetailDark      bool
	lastDetailPhase2    bool
	referenceTime       time.Time
}

type treeDetailLayoutMode int

const (
	treeDetailHidden treeDetailLayoutMode = iota
	treeDetailSideBySide
	treeDetailStacked
)

const (
	treeDetailMinSplitWidth  = 100
	treeDetailMinSplitHeight = 8
	treeDetailMinStackWidth  = 40
	treeDetailMinStackHeight = 16
)

type treeDetailCache struct {
	issueID     string
	width       int
	darkMode    bool
	phase2Ready bool
	rendered    string
}

// ToggleWhatIfBatch adds or removes an issue ID from the Tree Batch What-If selection.
func (t *TreeModel) ToggleWhatIfBatch(id string) bool {
	if id == "" {
		return false
	}
	if t.whatIfBatchSet == nil {
		t.whatIfBatchSet = make(map[string]bool)
	}
	if t.whatIfBatchSet[id] {
		delete(t.whatIfBatchSet, id)
		filtered := t.whatIfBatchIDs[:0]
		for _, existing := range t.whatIfBatchIDs {
			if existing != id {
				filtered = append(filtered, existing)
			}
		}
		t.whatIfBatchIDs = filtered
		t.whatIfBatchResult = nil
		t.ensureCursorVisible()
		return false
	}
	t.whatIfBatchSet[id] = true
	t.whatIfBatchIDs = append(t.whatIfBatchIDs, id)
	t.whatIfBatchResult = nil
	t.ensureCursorVisible()
	return true
}

// ClearWhatIfBatch resets the Tree Batch What-If selection and cached result.
func (t *TreeModel) ClearWhatIfBatch() {
	t.whatIfBatchIDs = nil
	t.whatIfBatchSet = nil
	t.whatIfBatchResult = nil
	t.ensureCursorVisible()
}

// HasWhatIfBatch reports whether any issue is currently queued in Tree Batch What-If.
func (t *TreeModel) HasWhatIfBatch() bool {
	return len(t.whatIfBatchIDs) > 0
}

// IsInWhatIfBatch reports whether id is currently queued in Tree Batch What-If.
func (t *TreeModel) IsInWhatIfBatch(id string) bool {
	return t.whatIfBatchSet != nil && t.whatIfBatchSet[id]
}

// WhatIfBatchIDs returns a defensive copy of the queued Tree Batch What-If IDs.
func (t *TreeModel) WhatIfBatchIDs() []string {
	return append([]string(nil), t.whatIfBatchIDs...)
}

// SetWhatIfBatchResult stores the latest joint What-If computation for Tree view.
func (t *TreeModel) SetWhatIfBatchResult(res *analysis.WhatIfBatchResult) {
	t.whatIfBatchResult = res
}

// SyncWhatIfBatch prunes any queued IDs that are no longer open/present in the
// active tree and returns true if any batch IDs remain.
func (t *TreeModel) SyncWhatIfBatch() bool {
	if len(t.whatIfBatchIDs) == 0 {
		return false
	}
	kept := make([]string, 0, len(t.whatIfBatchIDs))
	nextSet := make(map[string]bool, len(t.whatIfBatchIDs))
	for _, id := range t.whatIfBatchIDs {
		node, ok := t.issueMap[id]
		if !ok || node == nil || node.Issue == nil || isClosedLikeStatus(node.Issue.Status) || node.Issue.Status == model.StatusTombstone {
			continue
		}
		kept = append(kept, id)
		nextSet[id] = true
	}
	if len(kept) == 0 {
		t.ClearWhatIfBatch()
		return false
	}
	if len(kept) != len(t.whatIfBatchIDs) {
		t.whatIfBatchResult = nil
	}
	t.whatIfBatchIDs = kept
	t.whatIfBatchSet = nextSet
	t.ensureCursorVisible()
	return true
}

// SetWorkspaceMode enables multi-repo source_repo badges on tree rows.
func (t *TreeModel) SetWorkspaceMode(enabled bool) {
	t.workspaceMode = enabled
}

// SetPriorityHints injects priority misalignment hints for compact arrow badges.
func (t *TreeModel) SetPriorityHints(hints map[string]*analysis.PriorityRecommendation, show bool) {
	t.priorityHints = hints
	t.showPriorityHints = show
	t.invalidateDetailCache()
}

// SetRiskByID injects scoped operational risk signals for compact high-risk row badges (W33-5).
func (t *TreeModel) SetRiskByID(risk map[string]analysis.RiskSignals) {
	t.riskByID = risk
	t.invalidateDetailCache()
}

// SetTelemetry injects scoped graph analyzer, stats, and ETA context for tree badges.
func (t *TreeModel) SetTelemetry(analyzer *analysis.Analyzer, stats *analysis.GraphStats, etaCtx *analysis.ETAContext) {
	if t.analyzer != analyzer || t.analysis != stats || t.etaCtx != etaCtx {
		t.analyzer = analyzer
		t.analysis = stats
		t.etaCtx = etaCtx
		t.telemetryCache = nil
		t.invalidateDetailCache()
	}
}

// SetReferenceTime sets the reference clock used for relative timestamps in tree details.
func (t *TreeModel) SetReferenceTime(ts time.Time) {
	if !t.referenceTime.Equal(ts) {
		t.referenceTime = ts
		t.invalidateDetailCache()
	}
}

// SetTheme updates the tree view's theme and refreshes its detail markdown renderer.
func (t *TreeModel) SetTheme(theme Theme) {
	t.theme = theme
	t.lastDetailWidth = 0
	t.invalidateDetailCache()
	if t.mdRenderer != nil {
		w := max(t.mdRenderer.width, 20)
		wantDark := boardDarkMode(theme)
		t.mdRenderer = NewMarkdownRendererWithTheme(w, theme)
		t.mdRenderer.isDark = wantDark
		t.mdRenderer.SetWidthWithTheme(w, theme)
	}
}

// NewTreeModel creates an empty tree model
func NewTreeModel(theme Theme) TreeModel {
	return TreeModel{
		theme:       theme,
		mode:        TreeModeHierarchy,
		issueMap:    make(map[string]*IssueTreeNode),
		detailVP:    viewport.New(40, 15),
		detailCache: &treeDetailCache{},
	}
}

// Mode returns the active tree relationship mode (Hierarchy vs Blocking).
func (t *TreeModel) Mode() TreeViewMode {
	return t.mode
}

// ModeName returns the human-readable name for the active tree mode.
func (t *TreeModel) ModeName() string {
	if t.mode == TreeModeBlocking {
		return "Blocking Chain"
	}
	return "Hierarchy"
}

// SetFilterSummary records the active main-list filter/search/sort summary
// shown in the tree header and empty state (#218).
func (t *TreeModel) SetFilterSummary(summary string, totalSourceCount int) {
	t.filterSummary = strings.TrimSpace(summary)
	t.totalSourceCount = totalSourceCount
}

// SetMode sets the active tree mode and rebuilds while preserving the selected issue ID
// and each mode's independent expand/collapse state.
func (t *TreeModel) SetMode(mode TreeViewMode) {
	if t.mode == mode {
		return
	}
	prevSelectedID := t.GetSelectedID()
	if t.built {
		t.captureActiveExpandState()
	}
	t.mode = mode
	t.lastHash = ""
	if t.built {
		issues := t.issues
		orderIndex := t.orderIndex
		t.buildWithOrder(issues, orderIndex)
		if prevSelectedID != "" {
			t.SelectByID(prevSelectedID)
		}
	}
}

// CycleMode toggles between TreeModeHierarchy and TreeModeBlocking, preserving selection.
func (t *TreeModel) CycleMode() {
	if t.mode == TreeModeHierarchy {
		t.SetMode(TreeModeBlocking)
	} else {
		t.SetMode(TreeModeHierarchy)
	}
}

func scanTreeEdgePresence(issues []model.Issue) (hasParentChild, hasBlocking bool) {
	for i := range issues {
		for _, dep := range issues[i].Dependencies {
			if dep == nil {
				continue
			}
			if dep.Type == model.DepParentChild {
				hasParentChild = true
			}
			if dep.Type.IsBlocking() {
				hasBlocking = true
			}
			if hasParentChild && hasBlocking {
				return true, true
			}
		}
	}
	return hasParentChild, hasBlocking
}

// buildBlockingTreeNodes constructs blocker -> dependent chains over blocking edges
// in strictly O(V + E) nodes by expanding each issue's downstream DAG once and
// attaching leaf SharedRef nodes on secondary incoming blocking edges.
func buildBlockingTreeNodes(issues []model.Issue) ([]*IssueTreeNode, map[string]*IssueTreeNode, bool) {
	return buildBlockingTreeNodesOrdered(issues, nil)
}

func buildBlockingTreeNodesOrdered(issues []model.Issue, orderIndex map[string]int) ([]*IssueTreeNode, map[string]*IssueTreeNode, bool) {
	t := TreeModel{
		mode:       TreeModeBlocking,
		issueMap:   make(map[string]*IssueTreeNode),
		orderIndex: orderIndex,
	}
	if len(issues) == 0 {
		return nil, t.issueMap, false
	}

	issueByID := make(map[string]*model.Issue, len(issues))
	for i := range issues {
		issueByID[issues[i].ID] = &issues[i]
	}

	childrenOf := make(map[string][]*model.Issue)
	seenChildEdge := make(map[string]map[string]bool)
	hasInSetBlocker := make(map[string]bool)
	participates := make(map[string]bool)
	hasBlocking := false

	for i := range issues {
		issue := &issues[i]
		for _, dep := range issue.Dependencies {
			if dep == nil || !dep.Type.IsBlocking() {
				continue
			}
			hasBlocking = true
			participates[issue.ID] = true
			blockerID := dep.DependsOnID
			if _, ok := issueByID[blockerID]; ok {
				participates[blockerID] = true
				if seenChildEdge[blockerID] == nil {
					seenChildEdge[blockerID] = make(map[string]bool)
				}
				if !seenChildEdge[blockerID][issue.ID] {
					seenChildEdge[blockerID][issue.ID] = true
					childrenOf[blockerID] = append(childrenOf[blockerID], issue)
				}
				hasInSetBlocker[issue.ID] = true
			}
		}
	}

	if !hasBlocking {
		return nil, t.issueMap, false
	}

	sortBlockingIssues := func(list []*model.Issue) {
		sort.Slice(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if a == nil || b == nil {
				return a != nil
			}
			if len(orderIndex) > 0 {
				aIdx, aOK := orderIndex[a.ID]
				bIdx, bOK := orderIndex[b.ID]
				if aOK && bOK && aIdx != bIdx {
					return aIdx < bIdx
				}
				if aOK != bOK {
					return aOK
				}
			}
			if a.Priority != b.Priority {
				return a.Priority < b.Priority
			}
			return a.ID < b.ID
		})
	}

	var rootIssues []*model.Issue
	for i := range issues {
		issue := &issues[i]
		if participates[issue.ID] && !hasInSetBlocker[issue.ID] {
			rootIssues = append(rootIssues, issue)
		}
	}
	sortBlockingIssues(rootIssues)
	for id := range childrenOf {
		sortBlockingIssues(childrenOf[id])
	}

	// O(V + E) minimum-depth BFS pre-pass so shallow roots/branches always own the
	// primary expanded subtree and shared descendants are never hidden behind a
	// deeper collapsed path.
	claimed := make(map[string]bool, len(participates))
	primaryParent := make(map[string]string, len(participates))
	bfsDepth := make(map[string]int, len(participates))
	queue := make([]string, 0, len(participates))

	drainBFS := func() {
		for head := 0; head < len(queue); head++ {
			u := queue[head]
			if bfsDepth[u] >= maxBlockingTreeDepth {
				continue
			}
			for _, child := range childrenOf[u] {
				if child == nil || claimed[child.ID] {
					continue
				}
				claimed[child.ID] = true
				primaryParent[child.ID] = u
				bfsDepth[child.ID] = bfsDepth[u] + 1
				queue = append(queue, child.ID)
			}
		}
		queue = queue[:0]
	}

	for _, root := range rootIssues {
		if root == nil || claimed[root.ID] {
			continue
		}
		claimed[root.ID] = true
		primaryParent[root.ID] = ""
		bfsDepth[root.ID] = 0
		queue = append(queue, root.ID)
	}
	drainBFS()

	// Cycle fallback: if a connected component is a pure blocking cycle with no
	// unblocked root, deterministically walk blocking predecessors to the cycle,
	// pick the lowest-ID member as display root, and run BFS from it.
	var remaining []string
	for id := range participates {
		if !claimed[id] {
			remaining = append(remaining, id)
		}
	}
	sort.Strings(remaining)
	var cycleRoots []*model.Issue
	for _, startID := range remaining {
		if claimed[startID] {
			continue
		}
		curr := startID
		order := []string{}
		pos := make(map[string]int)
		for {
			if idx, seen := pos[curr]; seen {
				minID := order[idx]
				for _, cid := range order[idx+1:] {
					if cid < minID {
						minID = cid
					}
				}
				curr = minID
				break
			}
			pos[curr] = len(order)
			order = append(order, curr)
			nextBlocker := ""
			found := false
			for _, dep := range issueByID[curr].Dependencies {
				if dep == nil || !dep.Type.IsBlocking() || issueByID[dep.DependsOnID] == nil {
					continue
				}
				if !found || dep.DependsOnID < nextBlocker {
					nextBlocker = dep.DependsOnID
					found = true
				}
			}
			if !found {
				break
			}
			curr = nextBlocker
		}
		seedID := curr
		if claimed[seedID] {
			seedID = startID
		}
		if issueByID[seedID] != nil && !claimed[seedID] {
			claimed[seedID] = true
			primaryParent[seedID] = ""
			bfsDepth[seedID] = 0
			cycleRoots = append(cycleRoots, issueByID[seedID])
			queue = append(queue, seedID)
			drainBFS()
		}
	}
	sortBlockingIssues(cycleRoots)

	visited := make(map[string]bool)
	primaryBuilt := make(map[string]bool, len(issues))
	nodeCount := 0

	var buildDAGNode func(issue *model.Issue, depth int, parent *IssueTreeNode) *IssueTreeNode
	buildDAGNode = func(issue *model.Issue, depth int, parent *IssueTreeNode) *IssueTreeNode {
		if issue == nil || nodeCount >= maxBlockingTreeNodes {
			return nil
		}
		parentID := ""
		if parent != nil && parent.Issue != nil {
			parentID = parent.Issue.ID
		}
		isPrimary := !primaryBuilt[issue.ID] && primaryParent[issue.ID] == parentID
		if visited[issue.ID] || !isPrimary {
			nodeCount++
			return &IssueTreeNode{
				Issue:     issue,
				Depth:     depth,
				Parent:    parent,
				Expanded:  false,
				SharedRef: true,
			}
		}

		primaryBuilt[issue.ID] = true
		nodeCount++
		node := &IssueTreeNode{
			Issue:    issue,
			Depth:    depth,
			Parent:   parent,
			Expanded: depth < 2,
		}
		t.issueMap[issue.ID] = node
		if depth >= maxBlockingTreeDepth {
			return node
		}

		visited[issue.ID] = true
		defer func() { visited[issue.ID] = false }()

		for _, child := range childrenOf[issue.ID] {
			if nodeCount >= maxBlockingTreeNodes {
				break
			}
			if childNode := buildDAGNode(child, depth+1, node); childNode != nil {
				node.Children = append(node.Children, childNode)
			}
		}
		t.sortNodes(node.Children)
		return node
	}

	for _, issue := range rootIssues {
		if nodeCount >= maxBlockingTreeNodes {
			break
		}
		if node := buildDAGNode(issue, 0, nil); node != nil {
			t.roots = append(t.roots, node)
		}
	}
	for _, issue := range cycleRoots {
		if nodeCount >= maxBlockingTreeNodes {
			break
		}
		if node := buildDAGNode(issue, 0, nil); node != nil {
			t.roots = append(t.roots, node)
		}
	}

	t.sortNodes(t.roots)
	return t.roots, t.issueMap, true
}

// buildIssueTreeNodes constructs the hierarchical parent/child tree and returns:
// - roots: root nodes (sorted)
// - nodeMap: issue ID -> tree node
//
// This does NOT load persisted expand/collapse state or build the visible flat list.
// Those remain view concerns handled by TreeModel (so user state can change without
// requiring a snapshot rebuild).
func buildIssueTreeNodes(issues []model.Issue) ([]*IssueTreeNode, map[string]*IssueTreeNode) {
	return buildIssueTreeNodesOrdered(issues, nil)
}

func buildIssueTreeNodesOrdered(issues []model.Issue, orderIndex map[string]int) ([]*IssueTreeNode, map[string]*IssueTreeNode) {
	t := TreeModel{
		issueMap:   make(map[string]*IssueTreeNode),
		orderIndex: orderIndex,
	}
	if len(issues) == 0 {
		return nil, t.issueMap
	}

	// Step 1: Build parent→children index and track which issues have parents
	childrenOf := make(map[string][]*model.Issue)
	hasParent := make(map[string]bool)
	issueByID := make(map[string]*model.Issue)

	for i := range issues {
		issue := &issues[i]
		issueByID[issue.ID] = issue

		for _, dep := range issue.Dependencies {
			if dep != nil && dep.Type == model.DepParentChild {
				parentID := dep.DependsOnID
				childrenOf[parentID] = append(childrenOf[parentID], issue)
				hasParent[issue.ID] = true
			}
		}
	}

	// Step 2: Identify root nodes (issues with no parent OR whose parent doesn't exist)
	var rootIssues []*model.Issue
	for i := range issues {
		issue := &issues[i]
		if !hasParent[issue.ID] {
			rootIssues = append(rootIssues, issue)
			continue
		}

		// Issue declares a parent - verify at least one referenced parent exists
		hasValidParent := false
		for _, dep := range issue.Dependencies {
			if dep != nil && dep.Type == model.DepParentChild {
				if _, exists := issueByID[dep.DependsOnID]; exists {
					hasValidParent = true
					break
				}
			}
		}
		if !hasValidParent {
			rootIssues = append(rootIssues, issue)
		}
	}

	// Step 3: Build tree recursively with cycle detection
	visited := make(map[string]bool)
	for _, issue := range rootIssues {
		node := t.buildNode(issue, 0, childrenOf, nil, visited)
		if node != nil {
			t.roots = append(t.roots, node)
		}
	}

	// A component made entirely of parent-child cycles has no natural root.
	// Follow a deterministic parent chain from each unrepresented issue to a
	// cycle member and use that member as a display root. Starting at an
	// arbitrary descendant would unnecessarily split its hierarchy into roots.
	// The existing path guard keeps the resulting tree finite; source
	// dependencies are not changed.
	var remaining []string
	if len(t.issueMap) < len(issueByID) {
		for id := range issueByID {
			if t.issueMap[id] == nil {
				remaining = append(remaining, id)
			}
		}
	}
	sort.Strings(remaining)
	for _, id := range remaining {
		if t.issueMap[id] != nil {
			continue
		}
		onPath := make(map[string]bool)
		for !onPath[id] {
			onPath[id] = true
			parent := ""
			foundParent := false
			for _, dep := range issueByID[id].Dependencies {
				if dep == nil || dep.Type != model.DepParentChild || issueByID[dep.DependsOnID] == nil {
					continue
				}
				if !foundParent || dep.DependsOnID < parent {
					parent = dep.DependsOnID
					foundParent = true
				}
			}
			if !foundParent {
				break
			}
			id = parent
		}
		if node := t.buildNode(issueByID[id], 0, childrenOf, nil, visited); node != nil {
			t.roots = append(t.roots, node)
		}
	}

	// Step 4: Sort roots by priority, type, then created date
	t.sortNodes(t.roots)

	return t.roots, t.issueMap
}

// SetSize updates the available dimensions for the tree view
func (t *TreeModel) SetSize(width, height int) {
	t.width = width
	t.height = height
	t.syncDetailViewportSize()
	if t.showDetail {
		t.syncDetailContent()
	}
	t.ensureCursorVisible()
}

// Build constructs the tree from issues using the active mode (Hierarchy or Blocking).
// Implementation for bv-j3ck.
func (t *TreeModel) Build(issues []model.Issue) {
	t.buildWithOrder(issues, nil)
}

func (t *TreeModel) buildWithOrder(issues []model.Issue, orderIndex map[string]int) {
	// Reset state
	t.roots = nil
	t.flatList = nil
	t.issueMap = make(map[string]*IssueTreeNode)
	t.rollupCache = nil
	t.telemetryCache = nil
	t.invalidateDetailCache()
	t.cursor = 0
	t.viewportOffset = 0
	t.lastHash = ""
	t.issues = issues
	t.orderIndex = orderIndex
	t.hasParentChildEdges, t.hasBlockingEdges = scanTreeEdgePresence(issues)

	if len(issues) == 0 {
		t.built = true
		return
	}

	if t.mode == TreeModeBlocking {
		roots, nodeMap, _ := buildBlockingTreeNodesOrdered(issues, orderIndex)
		t.roots = roots
		t.issueMap = nodeMap
	} else {
		roots, nodeMap := buildIssueTreeNodesOrdered(issues, orderIndex)
		t.roots = roots
		t.issueMap = nodeMap
	}

	// Load persisted state (bv-afcm) before building the flat list.
	t.loadState()
	t.rebuildFlatList()
	t.built = true
}

// BuildFromOrderedIssues rebuilds the tree from an explicitly filtered and sorted
// main-list issue slice (#218). Roots and siblings follow the input slice order
// without breaking parent-child or blocking relationships, while preserving the
// current selection, expansion state, and scroll offset when possible.
func (t *TreeModel) BuildFromOrderedIssues(issues []model.Issue) {
	prevSelectedID := ""
	if issue := t.SelectedIssue(); issue != nil {
		prevSelectedID = issue.ID
	}
	prevOffset := t.viewportOffset
	if t.built {
		t.captureActiveExpandState()
	}
	orderIndex := make(map[string]int, len(issues))
	for i := range issues {
		if _, exists := orderIndex[issues[i].ID]; !exists {
			orderIndex[issues[i].ID] = i
		}
	}
	t.buildWithOrder(issues, orderIndex)
	if len(t.flatList) > 0 && prevOffset > 0 {
		if prevOffset >= len(t.flatList) {
			prevOffset = len(t.flatList) - 1
		}
		t.viewportOffset = prevOffset
	}
	if prevSelectedID != "" {
		t.SelectByID(prevSelectedID)
	} else {
		t.ensureCursorVisible()
	}
}

// BuildFromIssues rebuilds the tree from an explicit issue slice (e.g. repo-scoped
// issues in workspace mode) while preserving the currently selected issue when present.
func (t *TreeModel) BuildFromIssues(issues []model.Issue) {
	prevSelectedID := ""
	if issue := t.SelectedIssue(); issue != nil {
		prevSelectedID = issue.ID
	}
	t.Build(issues)
	if prevSelectedID != "" {
		t.SelectByID(prevSelectedID)
	}
}

// BuildFromSnapshot wires the tree view to precomputed tree data from a DataSnapshot.
// This avoids building the parent/child structure on the UI thread when the snapshot
// already contains it (bv-t435).
func (t *TreeModel) BuildFromSnapshot(snapshot *DataSnapshot) {
	if snapshot == nil {
		return
	}

	snapshotHash := ""
	if snapshot.DataHash != "" {
		snapshotHash = fmt.Sprintf("%s:mode=%d", snapshot.DataHash, t.mode)
	}

	// Skip work if we're already built for this snapshot and mode.
	if t.built && snapshotHash != "" && t.lastHash == snapshotHash {
		return
	}

	// Preserve current selection (best-effort) by issue ID.
	prevSelectedID := ""
	if issue := t.SelectedIssue(); issue != nil {
		prevSelectedID = issue.ID
	}

	t.issues = snapshot.Issues
	t.hasParentChildEdges, t.hasBlockingEdges = scanTreeEdgePresence(snapshot.Issues)

	// Snapshot precomputes Hierarchy roots only; Blocking mode builds from snapshot.Issues.
	if t.mode == TreeModeBlocking {
		t.Build(snapshot.Issues)
		t.lastHash = snapshotHash
		if prevSelectedID != "" {
			t.SelectByID(prevSelectedID)
		}
		return
	}

	// Deep-copy precomputed hierarchy roots and rebuild t.issueMap over the copied
	// nodes so ToggleExpand/ExpandAll/CollapseAll never mutate shared DataSnapshot.TreeRoots.
	t.roots, t.issueMap = deepCopyTree(snapshot.TreeRoots, snapshot.TreeNodeMap, snapshot.IssueMap)
	t.rollupCache = nil
	t.telemetryCache = nil
	t.invalidateDetailCache()
	if len(t.roots) > 0 && len(t.issueMap) == 0 {
		t.issueMap = make(map[string]*IssueTreeNode)
		var indexCopied func([]*IssueTreeNode)
		indexCopied = func(nodes []*IssueTreeNode) {
			for _, n := range nodes {
				if n == nil {
					continue
				}
				if n.Issue != nil && !n.SharedRef {
					if _, exists := t.issueMap[n.Issue.ID]; !exists {
						t.issueMap[n.Issue.ID] = n
					}
				}
				indexCopied(n.Children)
			}
		}
		indexCopied(t.roots)
	}

	// If the snapshot didn't include tree data, fall back to building it now.
	if len(t.roots) == 0 || len(t.issueMap) == 0 {
		t.Build(snapshot.Issues)
		t.lastHash = snapshotHash
		if prevSelectedID != "" {
			t.SelectByID(prevSelectedID)
		}
		return
	}

	// Apply persisted expand/collapse state and rebuild visible list.
	t.loadState()
	t.rebuildFlatList()
	t.built = true
	t.lastHash = snapshotHash

	// Restore selection if possible.
	if prevSelectedID != "" {
		t.SelectByID(prevSelectedID)
	}
}

// buildNode recursively builds a tree node and its children.
// Uses visited map for cycle detection.
func (t *TreeModel) buildNode(issue *model.Issue, depth int,
	childrenOf map[string][]*model.Issue,
	parent *IssueTreeNode,
	visited map[string]bool) *IssueTreeNode {

	if issue == nil {
		return nil
	}

	// Cycle detection - if we've already visited this node in current path
	if visited[issue.ID] {
		// Return a node marked as part of a cycle (no children to break the loop)
		return &IssueTreeNode{
			Issue:    issue,
			Depth:    depth,
			Parent:   parent,
			Expanded: false,
			// Children intentionally left empty to break cycle
		}
	}

	// Mark as visited for cycle detection
	visited[issue.ID] = true
	defer func() { visited[issue.ID] = false }()

	node := &IssueTreeNode{
		Issue:    issue,
		Depth:    depth,
		Parent:   parent,
		Expanded: depth < 2, // Auto-expand first 2 levels
	}

	// Store in lookup map
	t.issueMap[issue.ID] = node

	// Build children recursively
	children := childrenOf[issue.ID]
	for _, child := range children {
		childNode := t.buildNode(child, depth+1, childrenOf, node, visited)
		if childNode != nil {
			node.Children = append(node.Children, childNode)
		}
	}

	// Sort children
	t.sortNodes(node.Children)

	return node
}

// sortNodes sorts a slice of tree nodes by priority, issue type, then created date.
func (t *TreeModel) sortNodes(nodes []*IssueTreeNode) {
	if len(nodes) <= 1 {
		return
	}

	sort.Slice(nodes, func(i, j int) bool {
		// Defensive: check for nil nodes first
		if nodes[i] == nil || nodes[j] == nil {
			return nodes[i] != nil // Non-nil nodes first
		}
		a, b := nodes[i].Issue, nodes[j].Issue
		if a == nil || b == nil {
			return a != nil // Non-nil issues first
		}

		// 0. Explicit caller sort order from shared main-list pipeline (#218)
		if len(t.orderIndex) > 0 {
			aIdx, aOK := t.orderIndex[a.ID]
			bIdx, bOK := t.orderIndex[b.ID]
			if aOK && bOK && aIdx != bIdx {
				return aIdx < bIdx
			}
			if aOK != bOK {
				return aOK
			}
		}

		// 1. Priority (ascending - P0 first)
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}

		// 2. IssueType order: epic → feature → task → bug → chore
		aTypeOrder := issueTypeOrder(a.IssueType)
		bTypeOrder := issueTypeOrder(b.IssueType)
		if aTypeOrder != bTypeOrder {
			return aTypeOrder < bTypeOrder
		}

		// 3. CreatedAt (oldest first for stable ordering), then ID tiebreaker
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
}

// issueTypeOrder returns a numeric order for issue types.
// Lower numbers sort first: epic → feature → task → bug → chore
func issueTypeOrder(t model.IssueType) int {
	switch t {
	case model.TypeEpic:
		return 0
	case model.TypeFeature:
		return 1
	case model.TypeTask:
		return 2
	case model.TypeBug:
		return 3
	case model.TypeChore:
		return 4
	default:
		return 5
	}
}

// detailLayout computes responsive geometry for the tree and optional details pane.
// Wide terminals split side-by-side; medium narrow terminals stack vertically;
// very narrow or short terminals auto-hide details to keep the tree usable.
func (t *TreeModel) detailLayout() (mode treeDetailLayoutMode, treeWidth, treeHeight, detailOuterWidth, detailOuterHeight int) {
	treeWidth = t.width
	treeHeight = t.height
	if !t.showDetail || t.width <= 0 || t.height <= 0 {
		return treeDetailHidden, treeWidth, treeHeight, 0, 0
	}
	if t.width >= treeDetailMinSplitWidth && t.height >= treeDetailMinSplitHeight {
		detailOuterWidth = t.width * 40 / 100
		if detailOuterWidth < 38 {
			detailOuterWidth = 38
		}
		if detailOuterWidth > 82 {
			detailOuterWidth = 82
		}
		const minTreeWidth = 40
		if t.width-detailOuterWidth-1 < minTreeWidth {
			detailOuterWidth = t.width - minTreeWidth - 1
		}
		if detailOuterWidth >= 24 {
			treeWidth = t.width - detailOuterWidth - 1
			return treeDetailSideBySide, treeWidth, t.height, detailOuterWidth, t.height
		}
	}
	if t.width >= treeDetailMinStackWidth && t.height >= treeDetailMinStackHeight {
		treeHeight = t.height / 2
		if treeHeight < 6 {
			treeHeight = 6
		}
		detailOuterHeight = t.height - treeHeight
		if detailOuterHeight >= 8 {
			return treeDetailStacked, t.width, treeHeight, t.width, detailOuterHeight
		}
	}
	return treeDetailHidden, t.width, t.height, 0, 0
}

func (t *TreeModel) treePaneWidth() int {
	_, treeWidth, _, _, _ := t.detailLayout()
	return treeWidth
}

func (t *TreeModel) treePaneHeight() int {
	_, _, treeHeight, _, _ := t.detailLayout()
	return treeHeight
}

// ToggleDetail toggles the inline issue details pane inside Tree View.
func (t *TreeModel) ToggleDetail() {
	t.showDetail = !t.showDetail
	if t.showDetail {
		t.syncDetailViewportSize()
		t.syncDetailContent()
	}
	t.ensureCursorVisible()
}

// ShowDetail opens the inline issue details pane inside Tree View.
func (t *TreeModel) ShowDetail() {
	t.showDetail = true
	t.syncDetailViewportSize()
	t.syncDetailContent()
	t.ensureCursorVisible()
}

// HideDetail closes the inline issue details pane inside Tree View.
func (t *TreeModel) HideDetail() {
	t.showDetail = false
	t.ensureCursorVisible()
}

// SetExternalDetailShown records whether the enclosing Model is displaying the
// shared issue details pane alongside (or full-screen over) the tree (#218).
func (t *TreeModel) SetExternalDetailShown(shown bool) {
	t.externalDetailShown = shown
}

// IsDetailShown reports whether the user has toggled the inline details pane on.
func (t *TreeModel) IsDetailShown() bool {
	return t.showDetail
}

// DetailScrollDown scrolls the inline details pane down by lines.
func (t *TreeModel) DetailScrollDown(lines int) {
	if !t.showDetail {
		return
	}
	t.syncDetailViewportSize()
	t.syncDetailContent()
	t.detailVP.LineDown(lines)
}

// DetailScrollUp scrolls the inline details pane up by lines.
func (t *TreeModel) DetailScrollUp(lines int) {
	if !t.showDetail {
		return
	}
	t.syncDetailViewportSize()
	t.syncDetailContent()
	t.detailVP.LineUp(lines)
}

// DetailYOffset returns the current vertical scroll offset of the inline details pane.
func (t *TreeModel) DetailYOffset() int {
	return t.detailVP.YOffset
}

func (t *TreeModel) invalidateDetailCache() {
	t.lastDetailID = ""
	if t.detailCache != nil {
		t.detailCache.issueID = ""
	}
}

func (t *TreeModel) effectiveNow() time.Time {
	if !t.referenceTime.IsZero() {
		return t.referenceTime
	}
	return time.Now()
}

func (t *TreeModel) detailViewportDims(outerWidth, outerHeight int) (contentWidth, contentHeight, vpWidth, vpHeight int, showFooter bool) {
	contentWidth = max(outerWidth-2, 4)
	contentHeight = max(outerHeight-2, 2)
	vpWidth = max(contentWidth-2, 4)
	if contentHeight >= 4 {
		showFooter = true
		vpHeight = max(contentHeight-2, 1)
	} else {
		vpHeight = max(contentHeight-1, 1)
	}
	return contentWidth, contentHeight, vpWidth, vpHeight, showFooter
}

func (t *TreeModel) syncDetailViewportSize() {
	mode, _, _, detailOuterWidth, detailOuterHeight := t.detailLayout()
	if mode == treeDetailHidden || detailOuterWidth <= 0 || detailOuterHeight <= 0 {
		return
	}
	_, _, vpWidth, vpHeight, _ := t.detailViewportDims(detailOuterWidth, detailOuterHeight)
	t.detailVP.Width = vpWidth
	t.detailVP.Height = vpHeight
	wantDark := boardDarkMode(t.theme)
	if t.mdRenderer == nil || t.mdRenderer.IsDarkMode() != wantDark {
		t.mdRenderer = NewMarkdownRendererWithTheme(vpWidth, t.theme)
		t.mdRenderer.isDark = wantDark
		t.mdRenderer.SetWidthWithTheme(vpWidth, t.theme)
		t.lastDetailWidth = 0
	} else if t.mdRenderer.width != vpWidth {
		t.mdRenderer.SetWidthWithTheme(vpWidth, t.theme)
		t.lastDetailWidth = 0
	}
}

func (t *TreeModel) syncDetailContent() {
	if t.detailCache == nil {
		t.detailCache = &treeDetailCache{}
	}
	prevID := t.lastDetailID
	prevYOffset := t.detailVP.YOffset
	curWidth := max(t.detailVP.Width, 16)
	wantDark := boardDarkMode(t.theme)
	phase2Ready := t.analysis != nil && t.analysis.IsPhase2Ready()

	node := t.SelectedNode()
	var issue *model.Issue
	if node != nil {
		issue = node.Issue
	}
	if issue == nil {
		if prevID == "_none_" && t.lastDetailWidth == curWidth && t.lastDetailDark == wantDark {
			return
		}
		t.lastDetailID = "_none_"
		t.lastDetailWidth = curWidth
		t.lastDetailDark = wantDark
		rendered := "## No Selection\n\nNavigate with **j/k** to view issue details.\n\nPress **d** or **\\** to hide this panel."
		if t.mdRenderer != nil {
			if md, err := t.mdRenderer.Render(rendered); err == nil {
				rendered = boardStripANSIForTheme(t.theme, md)
			}
		}
		t.detailCache.issueID = "_none_"
		t.detailCache.width = curWidth
		t.detailCache.darkMode = wantDark
		t.detailCache.rendered = rendered
		t.detailVP.SetContent(rendered)
		if prevID != "_none_" {
			t.detailVP.GotoTop()
		} else {
			maxY := max(0, t.detailVP.TotalLineCount()-t.detailVP.Height)
			t.detailVP.SetYOffset(min(prevYOffset, maxY))
		}
		return
	}

	if prevID == issue.ID && t.lastDetailWidth == curWidth &&
		t.lastDetailDark == wantDark && t.lastDetailPhase2 == phase2Ready {
		return
	}
	t.lastDetailID = issue.ID
	t.lastDetailWidth = curWidth
	t.lastDetailDark = wantDark
	t.lastDetailPhase2 = phase2Ready

	if t.detailCache.issueID == issue.ID && t.detailCache.width == curWidth &&
		t.detailCache.darkMode == wantDark && t.detailCache.phase2Ready == phase2Ready {
		t.detailVP.SetContent(t.detailCache.rendered)
		if prevID != issue.ID {
			t.detailVP.GotoTop()
		} else {
			maxY := max(0, t.detailVP.TotalLineCount()-t.detailVP.Height)
			t.detailVP.SetYOffset(min(prevYOffset, maxY))
		}
		return
	}

	var content strings.Builder
	icon, _ := t.theme.GetTypeIcon(string(issue.IssueType))
	content.WriteString(fmt.Sprintf("## %s %s\n\n", icon, issue.ID))
	content.WriteString(fmt.Sprintf("**%s**\n\n", issue.Title))

	statusIcon := GetStatusIcon(string(issue.Status))
	prioIcon := GetPriorityIcon(issue.Priority)
	content.WriteString(fmt.Sprintf("%s %s  %s P%d\n\n",
		statusIcon, issue.Status, prioIcon, issue.Priority))

	// Tree relationship context (parent / children rollup)
	if node.Parent != nil && node.Parent.Issue != nil {
		content.WriteString(fmt.Sprintf("**Parent:** %s — %s\n\n", node.Parent.Issue.ID, node.Parent.Issue.Title))
	}
	if len(node.Children) > 0 {
		closedCnt, totalCnt := t.subtreeRollup(node)
		if totalCnt > 0 {
			content.WriteString(fmt.Sprintf("**Subtree:** %d/%d closed (%d direct)\n\n", closedCnt, totalCnt, len(node.Children)))
		}
	}

	if issue.Assignee != "" {
		content.WriteString(fmt.Sprintf("**Assignee:** @%s\n\n", issue.Assignee))
	}
	if strings.TrimSpace(issue.SourceRepo) != "" {
		content.WriteString(fmt.Sprintf("**Repo:** `%s`\n\n", strings.TrimSpace(issue.SourceRepo)))
	}
	if issue.EstimatedMinutes != nil && *issue.EstimatedMinutes > 0 {
		content.WriteString(fmt.Sprintf("**Estimate:** %s\n\n", formatEstimateDuration(*issue.EstimatedMinutes)))
	}
	if strings.TrimSpace(issue.CreatedBy) != "" {
		content.WriteString(fmt.Sprintf("**Created By:** @%s\n\n", strings.TrimSpace(issue.CreatedBy)))
	}
	if issue.DueDate != nil {
		content.WriteString(fmt.Sprintf("**Due:** %s\n\n", issue.DueDate.Format("2006-01-02")))
	}
	if issue.DeferUntil != nil {
		content.WriteString(fmt.Sprintf("**Deferred Until:** %s\n\n", issue.DeferUntil.Format("2006-01-02")))
	}
	if issue.ExternalRef != nil && *issue.ExternalRef != "" {
		content.WriteString(fmt.Sprintf("**External Ref:** `%s`\n\n", *issue.ExternalRef))
	}
	if strings.TrimSpace(issue.CloseReason) != "" {
		content.WriteString(fmt.Sprintf("**Close Reason:** %s\n\n", strings.TrimSpace(issue.CloseReason)))
	}
	if len(issue.Labels) > 0 {
		content.WriteString(fmt.Sprintf("**Labels:** %s\n\n", strings.Join(issue.Labels, ", ")))
	}

	isActive := !isClosedLikeStatus(issue.Status) && !issue.Status.IsTombstone()
	if isActive && !issue.IsTemplate && !issue.Pinned && issue.Status != model.StatusPinned && t.etaCtx != nil {
		eta := t.etaCtx.EstimateForIssue(*issue, 1)
		if eta.EstimatedDays > 0 && !eta.ETADate.IsZero() {
			content.WriteString(fmt.Sprintf("**ETA Forecast:** ~%.1fd (est. %s, %.0f%% conf)\n\n",
				eta.EstimatedDays, eta.ETADate.UTC().Format("2006-01-02"), eta.Confidence*100))
		}
	}

	if isActive && t.analysis != nil {
		var metricParts []string
		if pr := t.analysis.GetPageRankScore(issue.ID); pr > 0 {
			metricParts = append(metricParts, fmt.Sprintf("PR %.3f", pr))
		}
		if kcore := t.analysis.ActiveCoreNumber()[issue.ID]; kcore > 0 {
			metricParts = append(metricParts, fmt.Sprintf("K-Core k=%d", kcore))
		}
		if len(t.analysis.Cycles()) == 0 {
			if slackMap := t.analysis.ActiveSlack(); slackMap != nil {
				if slack, ok := slackMap[issue.ID]; ok {
					if slack == 0 {
						metricParts = append(metricParts, "Slack 0 (Crit)")
					} else {
						metricParts = append(metricParts, fmt.Sprintf("Slack %.0f", slack))
					}
				}
			}
		}
		if slices.Contains(t.analysis.ActiveArticulationPoints(), issue.ID) {
			metricParts = append(metricParts, "🔗 Cut Vertex")
		}
		if len(metricParts) > 0 {
			content.WriteString(fmt.Sprintf("**Graph:** %s\n\n", strings.Join(metricParts, " • ")))
		}
	}

	if isActive && !issue.IsTemplate && !issue.Pinned && issue.Status != model.StatusPinned && !issue.Ephemeral {
		if t.analyzer != nil && t.analyzer.Readiness() != nil && t.analyzer.Readiness().IsNotReady(issue.ID) {
			content.WriteString("**Readiness:** [not-ready] _(withheld by `BV_ROBOT_NOT_READY_LABELS`)_\n\n")
		}
		if sig, ok := t.riskByID[issue.ID]; ok && sig.CompositeRisk >= 0.35 {
			riskIcon := "🟡"
			if sig.CompositeRisk >= 0.60 {
				riskIcon = "🔴"
			}
			if expl := strings.TrimSpace(sig.Explanation); expl != "" {
				content.WriteString(fmt.Sprintf("**Operational Risk:** %s %.0f%% — %s\n\n", riskIcon, sig.CompositeRisk*100, expl))
			} else {
				content.WriteString(fmt.Sprintf("**Operational Risk:** %s %.0f%%\n\n", riskIcon, sig.CompositeRisk*100))
			}
		}
		if hint := t.priorityHints[issue.ID]; hint != nil && hint.SuggestedPriority != issue.Priority {
			arrow := "↓"
			if hint.Direction == "increase" {
				arrow = "↑"
			}
			reasonSuffix := ""
			if len(hint.Reasoning) > 0 && strings.TrimSpace(hint.Reasoning[0]) != "" {
				reasonSuffix = " — " + strings.TrimSpace(hint.Reasoning[0])
			}
			content.WriteString(fmt.Sprintf("**Priority Alignment:** %s P%d → P%d (%.0f%% conf)%s\n\n",
				arrow, hint.CurrentPriority, hint.SuggestedPriority, hint.Confidence*100, reasonSuffix))
		}
	}

	// Blocking dependencies
	var blockingDeps []*model.Dependency
	for _, dep := range issue.Dependencies {
		if dep != nil && dep.Type.IsBlocking() {
			blockingDeps = append(blockingDeps, dep)
		}
	}
	if len(blockingDeps) > 0 {
		content.WriteString("**Blocked by:**\n")
		for _, dep := range blockingDeps {
			if blkNode, ok := t.issueMap[dep.DependsOnID]; ok && blkNode != nil && blkNode.Issue != nil {
				content.WriteString(fmt.Sprintf("- %s: %s (%s)\n", dep.DependsOnID, blkNode.Issue.Title, blkNode.Issue.Status))
			} else {
				content.WriteString(fmt.Sprintf("- %s\n", dep.DependsOnID))
			}
		}
		content.WriteString("\n")
	}

	if isActive && t.analyzer != nil {
		if delta, err := t.analyzer.ComputeWhatIfDeltaFromStats(issue.ID, t.analysis); err == nil && delta != nil && (delta.DirectUnblocks > 0 || delta.TransitiveUnblocks > 0) {
			daysHint := ""
			if delta.EstimatedDaysSaved >= 0.1 {
				daysHint = fmt.Sprintf(" (~%.1fd saved)", delta.EstimatedDaysSaved)
			}
			content.WriteString(fmt.Sprintf("💡 **What-If Close:** Unblocks %d direct / %d total%s\n\n",
				delta.DirectUnblocks, delta.TransitiveUnblocks, daysHint))
		}
	}

	if issue.Description != "" {
		content.WriteString("---\n\n")
		content.WriteString(issue.Description)
		content.WriteString("\n")
	}

	if !issue.CreatedAt.IsZero() || !issue.UpdatedAt.IsZero() {
		now := t.effectiveNow()
		content.WriteString("\n---\n\n")
		if !issue.CreatedAt.IsZero() {
			content.WriteString(fmt.Sprintf("*Created: %s*\n", FormatTimeRelAt(issue.CreatedAt, now)))
		}
		if !issue.UpdatedAt.IsZero() {
			content.WriteString(fmt.Sprintf("*Updated: %s*\n", FormatTimeRelAt(issue.UpdatedAt, now)))
		}
	}

	rendered := content.String()
	if t.mdRenderer != nil {
		if md, err := t.mdRenderer.Render(rendered); err == nil {
			rendered = boardStripANSIForTheme(t.theme, md)
		}
	}
	t.detailCache.issueID = issue.ID
	t.detailCache.width = curWidth
	t.detailCache.darkMode = wantDark
	t.detailCache.phase2Ready = phase2Ready
	t.detailCache.rendered = rendered
	t.detailVP.SetContent(rendered)
	if prevID != issue.ID {
		t.detailVP.GotoTop()
	} else {
		maxY := max(0, t.detailVP.TotalLineCount()-t.detailVP.Height)
		t.detailVP.SetYOffset(min(prevYOffset, maxY))
	}
}

func (t *TreeModel) renderDetailPanel(outerWidth, outerHeight int) string {
	contentWidth, contentHeight, vpWidth, vpHeight, showFooter := t.detailViewportDims(outerWidth, outerHeight)
	t.detailVP.Width = vpWidth
	t.detailVP.Height = vpHeight

	wantDark := boardDarkMode(t.theme)
	if t.mdRenderer == nil || t.mdRenderer.IsDarkMode() != wantDark {
		t.mdRenderer = NewMarkdownRendererWithTheme(vpWidth, t.theme)
		t.mdRenderer.isDark = wantDark
		t.mdRenderer.SetWidthWithTheme(vpWidth, t.theme)
		t.lastDetailWidth = 0
	} else if t.mdRenderer.width != vpWidth {
		t.mdRenderer.SetWidthWithTheme(vpWidth, t.theme)
		t.lastDetailWidth = 0
	}

	t.syncDetailContent()

	titleBar := t.theme.Renderer.NewStyle().
		Bold(true).
		Foreground(t.theme.Primary).
		Width(vpWidth).
		Align(lipgloss.Center).
		Render("DETAILS")

	bodyParts := []string{titleBar, fitBlock(t.detailVP.View(), vpWidth, vpHeight)}
	if showFooter {
		scrollPct := int(t.detailVP.ScrollPercent() * 100)
		var footerText string
		if t.detailVP.TotalLineCount() > t.detailVP.Height {
			footerText = fmt.Sprintf("─ %d%% ─ ctrl+j/k scroll • d/\\ hide", scrollPct)
		} else {
			footerText = "d/\\: hide • Tab: full details"
		}
		footerLine := t.theme.Renderer.NewStyle().
			Foreground(t.theme.Secondary).
			Italic(true).
			Render(ansi.Truncate(footerText, vpWidth, "…"))
		bodyParts = append(bodyParts, footerLine)
	}

	panelStyle := t.theme.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.theme.Primary).
		Width(contentWidth).
		Height(contentHeight).
		MaxWidth(outerWidth).
		MaxHeight(outerHeight).
		Padding(0, 1)

	return panelStyle.Render(lipgloss.JoinVertical(lipgloss.Left, bodyParts...))
}

// treeViewportLayout returns (headerLines, visibleNodeCount, showFooter) so that
// View() never exceeds the active tree pane height (accounting for both the mode
// header line and the [start-end of total] scroll indicator footer).
func (t *TreeModel) treeViewportLayout() (headerLines, visibleCount int, showFooter bool) {
	totalHeight := t.treePaneHeight()
	if totalHeight <= 0 {
		totalHeight = 20
	}
	if totalHeight == 1 {
		return 0, 1, false
	}
	headerLines = 1
	if len(t.whatIfBatchIDs) > 0 && totalHeight >= 3 {
		headerLines = 2
	}
	availAfterHeader := totalHeight - headerLines
	if len(t.flatList) <= availAfterHeader {
		return headerLines, availAfterHeader, false
	}
	if availAfterHeader >= 2 {
		return headerLines, availAfterHeader - 1, true
	}
	return headerLines, 1, false
}

func (t *TreeModel) renderWhatIfBatchBanner() string {
	r := t.theme.Renderer
	count := len(t.whatIfBatchIDs)
	shown := t.whatIfBatchIDs
	more := ""
	if len(shown) > 4 {
		more = fmt.Sprintf(" +%d", len(shown)-4)
		shown = shown[:4]
	}
	summary := fmt.Sprintf("⚡ Batch What-If (%d: %s%s)", count, strings.Join(shown, ", "), more)
	if t.whatIfBatchResult != nil {
		syn := ""
		if t.whatIfBatchResult.SynergyUnblocks > 0 {
			syn = fmt.Sprintf(", ★ %d synergy", t.whatIfBatchResult.SynergyUnblocks)
		}
		summary = fmt.Sprintf("%s → +%d direct (+%d cascade%s) • W: toggle • Esc: clear",
			summary,
			t.whatIfBatchResult.Delta.DirectUnblocks,
			t.whatIfBatchResult.Delta.TransitiveUnblocks,
			syn)
	}
	line := r.NewStyle().Foreground(t.theme.Open).Bold(true).Render(summary)
	paneWidth := t.treePaneWidth()
	if paneWidth > 0 && lipgloss.Width(line) > paneWidth {
		tail := "…"
		if paneWidth <= 1 {
			tail = ""
		}
		line = ansi.Truncate(line, paneWidth, tail)
	}
	return line
}

func (t *TreeModel) renderHeader() string {
	r := t.theme.Renderer
	badgeStyle := r.NewStyle().Foreground(t.theme.Primary).Bold(true)
	hintStyle := r.NewStyle().Foreground(t.theme.Muted)

	detailMode, paneWidth, _, _, _ := t.detailLayout()
	detailHint := " • \\: details"
	if t.externalDetailShown {
		detailHint = " • \\: hide • Tab: focus"
	} else if t.showDetail {
		if detailMode == treeDetailHidden {
			detailHint = " • details hidden (narrow)"
		} else {
			detailHint = " • d/\\: hide • ^j/^k: scroll"
		}
	}

	var header string
	filterPart := ""
	if t.filterSummary != "" {
		filterPart = " " + r.NewStyle().Foreground(t.theme.Secondary).Render("["+t.filterSummary+"]")
	}
	if t.mode == TreeModeBlocking {
		header = badgeStyle.Render("Tree [Blocking Chain]") + filterPart + hintStyle.Render(" — b/m: Hierarchy"+detailHint+" • /: search • s: sort • W: batch What-If")
	} else {
		hint := " — b/m: Blocking Tree" + detailHint + " • /: search • s: sort • W: batch What-If"
		if !t.hasParentChildEdges && len(t.issues) > 0 {
			hint = " — no parent-child deps (press b/m for Blocking Tree mode" + detailHint + ")"
		}
		header = badgeStyle.Render("Tree [Hierarchy]") + filterPart + hintStyle.Render(hint)
	}
	if paneWidth > 0 {
		header = ansi.Truncate(header, paneWidth, "…")
	}
	return header
}

// View renders the tree view.
// Implementation for bv-1371, updated for windowed rendering (bv-db02).
// Only renders visible nodes based on viewportOffset and height for O(viewport)
// performance instead of O(n) where n is total nodes.
func (t *TreeModel) View() string {
	if !t.built || len(t.flatList) == 0 {
		return t.renderEmptyState()
	}

	detailMode, paneWidth, paneHeight, detailOuterWidth, detailOuterHeight := t.detailLayout()
	headerLines, _, showFooter := t.treeViewportLayout()
	start, end := t.visibleRange()

	lines := make([]string, 0, headerLines+(end-start)+1)
	if headerLines > 0 {
		lines = append(lines, t.renderHeader())
	}
	if headerLines >= 2 && len(t.whatIfBatchIDs) > 0 {
		lines = append(lines, t.renderWhatIfBatchBanner())
	}

	// Render only visible nodes (bv-db02: windowed rendering)
	for i := start; i < end; i++ {
		node := t.flatList[i]
		if node == nil || node.Issue == nil {
			continue
		}

		isSelected := i == t.cursor
		line := t.renderNode(node, isSelected)

		if isSelected {
			// Highlight selected row using theme's Selected style
			line = t.theme.Selected.Render(line)
		}
		if paneWidth > 0 && lipgloss.Width(line) > paneWidth {
			tail := "…"
			if paneWidth <= 1 {
				tail = ""
			}
			line = ansi.Truncate(line, paneWidth, tail)
		}

		lines = append(lines, line)
	}

	// Add position indicator if scrolling is needed (bv-2nax)
	if showFooter {
		lines = append(lines, t.renderPositionIndicator(start, end))
	}

	treeStr := strings.Join(lines, "\n")
	switch detailMode {
	case treeDetailSideBySide:
		left := fitBlock(treeStr, paneWidth, paneHeight)
		gap := fitBlock("", 1, paneHeight)
		right := t.renderDetailPanel(detailOuterWidth, detailOuterHeight)
		return lipgloss.JoinHorizontal(lipgloss.Top, left, gap, right)
	case treeDetailStacked:
		top := fitBlock(treeStr, paneWidth, paneHeight)
		bottom := t.renderDetailPanel(detailOuterWidth, detailOuterHeight)
		return lipgloss.JoinVertical(lipgloss.Left, top, bottom)
	default:
		return treeStr
	}
}

// renderPositionIndicator renders the scroll position indicator (bv-2nax).
// Shows the current visible range in the format "[start-end of total]".
// Uses 1-indexed numbers for user-friendly display.
func (t *TreeModel) renderPositionIndicator(start, end int) string {
	total := len(t.flatList)
	// Convert to 1-indexed for display
	displayStart := start + 1
	displayEnd := end

	indicator := fmt.Sprintf(" [%d-%d of %d]", displayStart, displayEnd, total)
	rendered := t.theme.Renderer.NewStyle().
		Foreground(t.theme.Muted).
		Render(indicator)
	paneWidth := t.treePaneWidth()
	if paneWidth > 0 && lipgloss.Width(rendered) > paneWidth {
		tail := "…"
		if paneWidth <= 1 {
			tail = ""
		}
		rendered = ansi.Truncate(rendered, paneWidth, tail)
	}
	return rendered
}

// renderEmptyState renders the view when there are no issues (or no blocking edges in Blocking mode).
func (t *TreeModel) renderEmptyState() string {
	r := t.theme.Renderer

	titleStyle := r.NewStyle().
		Foreground(t.theme.Primary).
		Bold(true)

	mutedStyle := r.NewStyle().
		Foreground(t.theme.Muted)

	var lines []string
	if t.mode == TreeModeBlocking && len(t.issues) > 0 {
		title := "Tree View [Blocking Chain]"
		if t.filterSummary != "" {
			title += " [" + t.filterSummary + "]"
		}
		lines = []string{
			titleStyle.Render(title),
			"",
			mutedStyle.Render("No blocking dependencies found in the current issue set."),
			mutedStyle.Render("Press b or m to switch to Hierarchy mode."),
			"",
			mutedStyle.Render("Press E to return to list view."),
		}
	} else if t.filterSummary != "" && t.totalSourceCount > 0 {
		lines = []string{
			titleStyle.Render(fmt.Sprintf("Tree View [%s] [%s]", t.ModeName(), t.filterSummary)),
			"",
			mutedStyle.Render(fmt.Sprintf("No issues match the current filter/search (0 of %d issues).", t.totalSourceCount)),
			"",
			mutedStyle.Render("Press o/c/r/L/w/' to change filters, / to search, or E to switch to flat list."),
		}
	} else {
		lines = []string{
			titleStyle.Render("Tree View [Hierarchy]"),
			"",
			mutedStyle.Render("No issues to display."),
			"",
			mutedStyle.Render("To create hierarchy, add parent-child dependencies:"),
			mutedStyle.Render("  br dep add <child> parent-child:<parent>"),
			mutedStyle.Render("Press b/m for Blocking Tree mode. Press E to return to list view."),
		}
	}
	if t.width > 0 {
		tail := "…"
		if t.width <= 1 {
			tail = ""
		}
		for i := range lines {
			if lipgloss.Width(lines[i]) > t.width {
				lines[i] = ansi.Truncate(lines[i], t.width, tail)
			}
		}
	}
	if t.height > 0 && len(lines) > t.height {
		lines = lines[:t.height]
	}
	return strings.Join(lines, "\n")
}

func (t *TreeModel) subtreeRollup(node *IssueTreeNode) (closed, total int) {
	if node == nil || node.Issue == nil || len(node.Children) == 0 {
		return 0, 0
	}
	if t.rollupCache != nil {
		if pair, ok := t.rollupCache[node.Issue.ID]; ok {
			return pair[0], pair[1]
		}
	} else {
		t.rollupCache = make(map[string][2]int)
	}
	seen := map[string]bool{node.Issue.ID: true}
	var walk func(children []*IssueTreeNode)
	walk = func(children []*IssueTreeNode) {
		for _, ch := range children {
			if ch == nil || ch.Issue == nil || seen[ch.Issue.ID] {
				continue
			}
			seen[ch.Issue.ID] = true
			total++
			if isClosedLikeStatus(ch.Issue.Status) || ch.Issue.Status == model.StatusTombstone {
				closed++
			}
			if !ch.SharedRef && len(ch.Children) > 0 {
				walk(ch.Children)
			}
		}
	}
	walk(node.Children)
	t.rollupCache[node.Issue.ID] = [2]int{closed, total}
	return closed, total
}

func (t *TreeModel) nodeTelemetry(issue *model.Issue) treeNodeTelemetry {
	if issue == nil || isClosedLikeStatus(issue.Status) || issue.Status == model.StatusTombstone {
		return treeNodeTelemetry{}
	}
	if t.telemetryCache != nil {
		if cached, ok := t.telemetryCache[issue.ID]; ok {
			return cached
		}
	} else {
		t.telemetryCache = make(map[string]treeNodeTelemetry)
	}
	var res treeNodeTelemetry
	if t.analyzer != nil {
		if r := t.analyzer.Readiness(); r != nil {
			for _, bid := range r.Blockers(issue.ID) {
				if _, inTree := t.issueMap[bid]; inTree {
					res.activeBlockers++
				}
			}
		}
		if delta, err := t.analyzer.ComputeWhatIfDeltaFromStats(issue.ID, t.analysis); err == nil && delta != nil {
			res.directUnblocks = delta.DirectUnblocks
		}
	}
	if t.etaCtx != nil && !issue.IsTemplate && !issue.Pinned && issue.Status != model.StatusPinned {
		est := t.etaCtx.EstimateForIssue(*issue, 1)
		if est.EstimatedDays > 0 && !est.ETADate.IsZero() {
			res.etaDays = est.EstimatedDays
			res.hasETA = true
		}
	}
	t.telemetryCache[issue.ID] = res
	return res
}

// renderNode renders a single tree node with tree characters and styling.
func (t *TreeModel) renderNode(node *IssueTreeNode, isSelected bool) string {
	if node == nil || node.Issue == nil {
		return ""
	}

	issue := node.Issue
	r := t.theme.Renderer
	var leftBuilder strings.Builder

	// Build the tree prefix (indentation + branch characters for node.Depth)
	prefix := t.buildTreePrefix(node)
	leftBuilder.WriteString(prefix)

	// Expand/collapse indicator
	indicator := t.getExpandIndicator(node)
	indicatorStyle := r.NewStyle().Foreground(t.theme.Secondary)
	leftBuilder.WriteString(indicatorStyle.Render(indicator))
	leftBuilder.WriteString(" ")

	// Type icon
	icon, iconColor := t.theme.GetTypeIcon(string(issue.IssueType))
	iconStyle := r.NewStyle().Foreground(iconColor)
	leftBuilder.WriteString(iconStyle.Render(icon))
	leftBuilder.WriteString(" ")

	// Priority badge (P0, P1, P2, etc.)
	prioText := fmt.Sprintf("P%d", issue.Priority)
	prioStyle := r.NewStyle().Bold(true)
	if issue.Priority <= 1 {
		prioStyle = prioStyle.Foreground(t.theme.Primary)
	} else {
		prioStyle = prioStyle.Foreground(t.theme.Muted)
	}
	leftBuilder.WriteString(prioStyle.Render(prioText))
	leftBuilder.WriteString(" ")

	// Issue ID (single-line sanitized)
	cleanID := strings.ReplaceAll(strings.ReplaceAll(issue.ID, "\r", ""), "\n", "")
	idStyle := r.NewStyle().Foreground(t.theme.Highlight)
	leftBuilder.WriteString(idStyle.Render(cleanID))
	leftBuilder.WriteString(" ")
	if t.IsInWhatIfBatch(issue.ID) {
		leftBuilder.WriteString(r.NewStyle().Foreground(t.theme.Open).Bold(true).Render("[W]"))
		leftBuilder.WriteString(" ")
	}

	leftBase := leftBuilder.String()

	// Optional workspace repo badge (dropped gracefully on narrow terminals)
	repoSeg := ""
	if t.workspaceMode && strings.TrimSpace(issue.SourceRepo) != "" {
		repoSeg = RenderRepoBadge(strings.TrimSpace(issue.SourceRepo)) + " "
	}

	// Optional right-side decision-intelligence segments (dropped gracefully on narrow terminals)
	rollupSeg := ""
	if t.mode == TreeModeHierarchy && len(node.Children) > 0 {
		closedCnt, totalCnt := t.subtreeRollup(node)
		if totalCnt > 0 {
			rStyle := r.NewStyle().Foreground(t.theme.Muted)
			if closedCnt == totalCnt {
				rStyle = r.NewStyle().Foreground(t.theme.Closed)
			}
			rollupSeg = " " + rStyle.Render(fmt.Sprintf("[%d/%d]", closedCnt, totalCnt))
		}
	}

	prioHintSeg := ""
	if !isClosedLikeStatus(issue.Status) && t.showPriorityHints && t.priorityHints != nil {
		if hint := t.priorityHints[issue.ID]; hint != nil && hint.SuggestedPriority != issue.Priority {
			if hint.Direction == "increase" {
				prioHintSeg = " " + r.NewStyle().Foreground(t.theme.Primary).Bold(true).Render("↑")
			} else {
				prioHintSeg = " " + r.NewStyle().Foreground(t.theme.Secondary).Render("↓")
			}
		}
	}

	graphSeg := ""
	etaSeg := ""
	riskSeg := ""
	notReadySeg := ""
	if !isClosedLikeStatus(issue.Status) && issue.Status != model.StatusTombstone {
		if !issue.IsTemplate && !issue.Pinned && issue.Status != model.StatusPinned && !issue.Ephemeral &&
			t.analyzer != nil && t.analyzer.Readiness() != nil && t.analyzer.Readiness().IsNotReady(issue.ID) {
			notReadySeg = " " + r.NewStyle().Foreground(t.theme.Muted).Render("[not-ready]")
		}
		if !issue.IsTemplate && !issue.Pinned && issue.Status != model.StatusPinned && t.riskByID != nil {
			if sig, ok := t.riskByID[issue.ID]; ok && sig.CompositeRisk >= 0.50 {
				riskColor := t.theme.InProgress
				if sig.CompositeRisk >= 0.60 {
					riskColor = t.theme.Blocked
				}
				riskSeg = " " + r.NewStyle().Foreground(riskColor).Bold(true).Render(fmt.Sprintf("⚠%.0f%%", sig.CompositeRisk*100))
			}
		}
		tel := t.nodeTelemetry(issue)
		var gParts []string
		if tel.directUnblocks > 0 {
			gParts = append(gParts, r.NewStyle().Foreground(t.theme.Open).Bold(true).Render(fmt.Sprintf("⚡+%d", tel.directUnblocks)))
		}
		if tel.activeBlockers > 0 {
			gParts = append(gParts, r.NewStyle().Foreground(t.theme.Blocked).Render(fmt.Sprintf("🔒%d", tel.activeBlockers)))
		}
		if len(gParts) > 0 {
			graphSeg = " " + strings.Join(gParts, " ")
		}
		if tel.hasETA {
			etaSeg = " " + r.NewStyle().Foreground(t.theme.Muted).Render(fmt.Sprintf("~%.1fd", tel.etaDays))
		}
	}

	// Status indicator (colored dot at end)
	statusColor := t.theme.GetStatusColor(string(issue.Status))
	statusDot := " " + GetStatusIcon(string(issue.Status))
	statusStyle := r.NewStyle().Foreground(statusColor)
	statusPart := statusStyle.Render(statusDot)

	// Compute cell-width budget from actual rendered node chrome (using node.Depth
	// prefix width + selected row border/padding chrome, with zero minimum floor).
	title := issue.Title
	paneWidth := t.treePaneWidth()
	if paneWidth > 0 {
		selectedChrome := 0
		if isSelected {
			selectedChrome = lipgloss.Width(t.theme.Selected.Render(""))
		}
		availRowWidth := paneWidth - selectedChrome
		if availRowWidth <= 0 {
			return ""
		}
		buildParts := func() (string, string, int) {
			lp := leftBase + repoSeg
			rp := rollupSeg + prioHintSeg + notReadySeg + riskSeg + graphSeg + etaSeg + statusPart
			return lp, rp, availRowWidth - lipgloss.Width(lp) - lipgloss.Width(rp)
		}
		leftPart, rightPart, maxTitleLen := buildParts()
		// Progressively shed optional badges so narrow terminals keep ID + Title + Status legible.
		if maxTitleLen < 12 && etaSeg != "" {
			etaSeg = ""
			leftPart, rightPart, maxTitleLen = buildParts()
		}
		if maxTitleLen < 12 && riskSeg != "" {
			riskSeg = ""
			leftPart, rightPart, maxTitleLen = buildParts()
		}
		if maxTitleLen < 12 && notReadySeg != "" {
			notReadySeg = ""
			leftPart, rightPart, maxTitleLen = buildParts()
		}
		if maxTitleLen < 12 && graphSeg != "" {
			graphSeg = ""
			leftPart, rightPart, maxTitleLen = buildParts()
		}
		if maxTitleLen < 12 && prioHintSeg != "" {
			prioHintSeg = ""
			leftPart, rightPart, maxTitleLen = buildParts()
		}
		if maxTitleLen < 12 && rollupSeg != "" {
			rollupSeg = ""
			leftPart, rightPart, maxTitleLen = buildParts()
		}
		if maxTitleLen < 10 && repoSeg != "" {
			repoSeg = ""
			leftPart, rightPart, maxTitleLen = buildParts()
		}
		if maxTitleLen > 0 {
			title = t.truncateTitle(title, maxTitleLen)
		} else {
			title = ""
		}
		line := leftPart + title + rightPart
		if lipgloss.Width(line) > availRowWidth {
			tail := "…"
			if availRowWidth <= 1 {
				tail = ""
			}
			line = ansi.Truncate(line, availRowWidth, tail)
		}
		return line
	}

	leftPart := leftBase + repoSeg
	rightPart := rollupSeg + prioHintSeg + riskSeg + graphSeg + etaSeg + statusPart
	title = t.truncateTitle(title, 80)
	return leftPart + title + rightPart
}

// buildTreePrefix builds the indentation and branch characters for a node.
func (t *TreeModel) buildTreePrefix(node *IssueTreeNode) string {
	if node.Depth == 0 {
		return "" // Root nodes have no prefix
	}

	r := t.theme.Renderer
	treeStyle := r.NewStyle().Foreground(t.theme.Muted)

	var prefixParts []string

	// Walk up the tree to build prefix
	ancestors := t.getAncestors(node)

	// For each ancestor level, determine if we need a vertical line
	for i := 0; i < len(ancestors)-1; i++ {
		ancestor := ancestors[i]
		if t.hasSiblingsBelow(ancestor) {
			prefixParts = append(prefixParts, "│   ")
		} else {
			prefixParts = append(prefixParts, "    ")
		}
	}

	// Add the branch character for this node
	if t.isLastChild(node) {
		prefixParts = append(prefixParts, "└── ")
	} else {
		prefixParts = append(prefixParts, "├── ")
	}

	prefix := strings.Join(prefixParts, "")
	return treeStyle.Render(prefix)
}

// getAncestors returns the ancestors of a node from root to parent, with the node itself at the end.
// The last element is the node - used by buildTreePrefix which iterates to len-1.
func (t *TreeModel) getAncestors(node *IssueTreeNode) []*IssueTreeNode {
	var ancestors []*IssueTreeNode
	current := node.Parent
	for current != nil {
		ancestors = append([]*IssueTreeNode{current}, ancestors...)
		current = current.Parent
	}
	ancestors = append(ancestors, node) // Include the node at the end
	return ancestors
}

// hasSiblingsBelow checks if a node has siblings below it in the tree.
func (t *TreeModel) hasSiblingsBelow(node *IssueTreeNode) bool {
	if node.Parent == nil {
		// For root nodes, check if there are more roots after this one
		for i, root := range t.roots {
			if root == node {
				return i < len(t.roots)-1
			}
		}
		return false
	}

	// For non-root nodes, check siblings
	for i, sibling := range node.Parent.Children {
		if sibling == node {
			return i < len(node.Parent.Children)-1
		}
	}
	return false
}

// isLastChild checks if a node is the last child of its parent.
func (t *TreeModel) isLastChild(node *IssueTreeNode) bool {
	if node.Parent == nil {
		// For root nodes, check if it's the last root
		return len(t.roots) > 0 && t.roots[len(t.roots)-1] == node
	}

	parent := node.Parent
	return len(parent.Children) > 0 && parent.Children[len(parent.Children)-1] == node
}

// getExpandIndicator returns the expand/collapse indicator for a node.
func (t *TreeModel) getExpandIndicator(node *IssueTreeNode) string {
	if len(node.Children) == 0 {
		if node.SharedRef {
			return "↪" // Shared DAG node already expanded elsewhere
		}
		return "•" // Leaf node
	}
	if node.Expanded {
		return "▾" // Expanded
	}
	return "▸" // Collapsed
}

// truncateTitle truncates a title to the given max cell width with ellipsis.
func (t *TreeModel) truncateTitle(title string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	clean := strings.ReplaceAll(strings.ReplaceAll(title, "\r", " "), "\n", " ")
	if maxLen <= 3 {
		return strings.Repeat(".", maxLen)
	}
	if lipgloss.Width(clean) <= maxLen {
		return clean
	}
	return ansi.Truncate(clean, maxLen, "…")
}

// GetPriorityColor returns the color for a priority level.
func (t *TreeModel) GetPriorityColor(priority int) lipgloss.AdaptiveColor {
	switch priority {
	case 0:
		return t.theme.Primary // Critical - red/bright
	case 1:
		return t.theme.Highlight // High - highlighted
	case 2:
		return t.theme.Secondary // Medium - yellow
	default:
		return t.theme.Muted // Low/backlog - gray
	}
}

// SelectedIssue returns the currently selected issue, or nil if none.
func (t *TreeModel) SelectedIssue() *model.Issue {
	if t.cursor >= 0 && t.cursor < len(t.flatList) {
		if node := t.flatList[t.cursor]; node != nil {
			return node.Issue
		}
	}
	return nil
}

// SelectedNode returns the currently selected tree node, or nil if none.
func (t *TreeModel) SelectedNode() *IssueTreeNode {
	if t.cursor >= 0 && t.cursor < len(t.flatList) {
		return t.flatList[t.cursor]
	}
	return nil
}

// MoveDown moves the cursor down in the flat list.
func (t *TreeModel) MoveDown() {
	if t.cursor < len(t.flatList)-1 {
		t.cursor++
		t.ensureCursorVisible()
	}
}

// MoveUp moves the cursor up in the flat list.
func (t *TreeModel) MoveUp() {
	if t.cursor > 0 {
		t.cursor--
		t.ensureCursorVisible()
	}
}

func (t *TreeModel) persistState() {
	t.captureActiveExpandState()
	t.saveState()
}

// jumpToPrimary reveals the primary (non-SharedRef) tree node for id by expanding
// any collapsed ancestors, rebuilding flatList, and focusing it.
func (t *TreeModel) jumpToPrimary(id string) bool {
	if id == "" || t.issueMap == nil {
		return false
	}
	target, ok := t.issueMap[id]
	if !ok || target == nil {
		return false
	}
	for p := target.Parent; p != nil; p = p.Parent {
		p.Expanded = true
	}
	t.rebuildFlatList()
	for i, n := range t.flatList {
		if n == target || (n != nil && !n.SharedRef && n.Issue != nil && n.Issue.ID == id) {
			t.cursor = i
			t.ensureCursorVisible()
			t.persistState()
			return true
		}
	}
	return false
}

// ToggleExpand expands or collapses the currently selected node, or jumps to the
// primary subtree occurrence when invoked on a SharedRef ("↪") node.
func (t *TreeModel) ToggleExpand() {
	node := t.SelectedNode()
	if node == nil {
		return
	}
	if node.SharedRef && node.Issue != nil {
		t.jumpToPrimary(node.Issue.ID)
		return
	}
	if len(node.Children) > 0 {
		node.Expanded = !node.Expanded
		t.persistState() // Persist expand/collapse state (bv-19vz)
		t.rebuildFlatList()
		t.ensureCursorVisible()
	}
}

// ExpandAll expands all nodes in the tree.
func (t *TreeModel) ExpandAll() {
	for _, root := range t.roots {
		t.setExpandedRecursive(root, true)
	}
	t.captureActiveExpandState()
	t.rebuildFlatList()
	t.saveState() // Persist expand/collapse state (bv-19vz)
	t.ensureCursorVisible()
}

// CollapseAll collapses all nodes in the tree.
func (t *TreeModel) CollapseAll() {
	for _, root := range t.roots {
		t.setExpandedRecursive(root, false)
	}
	t.captureActiveExpandState()
	t.rebuildFlatList()
	t.saveState() // Persist expand/collapse state (bv-19vz)
	t.ensureCursorVisible()
}

// JumpToTop moves cursor to the first node.
func (t *TreeModel) JumpToTop() {
	t.cursor = 0
	t.ensureCursorVisible()
}

// JumpToBottom moves cursor to the last node.
func (t *TreeModel) JumpToBottom() {
	if len(t.flatList) > 0 {
		t.cursor = len(t.flatList) - 1
		t.ensureCursorVisible()
	}
}

// JumpToParent moves cursor to the parent of the currently selected node.
// If already at a root node, does nothing.
func (t *TreeModel) JumpToParent() {
	node := t.SelectedNode()
	if node == nil || node.Parent == nil {
		return // No node selected or already at root
	}

	// Find parent in flatList
	for i, n := range t.flatList {
		if n == node.Parent {
			t.cursor = i
			t.ensureCursorVisible()
			return
		}
	}
}

// ExpandOrMoveToChild handles the → / l key:
// - If node is a SharedRef ("↪"): jump to its primary subtree occurrence
// - If node has children and is collapsed: expand it
// - If node has children and is expanded: move to first child
// - If node is a leaf: do nothing
func (t *TreeModel) ExpandOrMoveToChild() {
	node := t.SelectedNode()
	if node == nil {
		return
	}
	if node.SharedRef && node.Issue != nil {
		t.jumpToPrimary(node.Issue.ID)
		return
	}
	if len(node.Children) == 0 {
		return // Leaf node
	}

	if !node.Expanded {
		// Expand the node
		node.Expanded = true
		t.captureActiveExpandState()
		t.rebuildFlatList()
		t.saveState() // Persist expand/collapse state (bv-19vz)
		t.ensureCursorVisible()
	} else {
		// Move to first child
		// Find first child in flatList (should be right after current node)
		for i, n := range t.flatList {
			if n == node.Children[0] {
				t.cursor = i
				t.ensureCursorVisible()
				return
			}
		}
	}
}

// CollapseOrJumpToParent handles the ← / h key:
// - If node has children and is expanded: collapse it
// - If node is collapsed or is a leaf: jump to parent
func (t *TreeModel) CollapseOrJumpToParent() {
	node := t.SelectedNode()
	if node == nil {
		return
	}

	if len(node.Children) > 0 && node.Expanded {
		// Collapse the node
		node.Expanded = false
		t.captureActiveExpandState()
		t.rebuildFlatList()
		t.saveState() // Persist expand/collapse state (bv-19vz)
		t.ensureCursorVisible()
	} else {
		// Jump to parent (already calls ensureCursorVisible)
		t.JumpToParent()
	}
}

// PageDown moves cursor down by half a viewport.
func (t *TreeModel) PageDown() {
	pageSize := t.treePaneHeight() / 2
	if pageSize < 1 {
		pageSize = 5
	}
	t.cursor += pageSize
	if t.cursor >= len(t.flatList) {
		t.cursor = len(t.flatList) - 1
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	t.ensureCursorVisible()
}

// PageUp moves cursor up by half a viewport.
func (t *TreeModel) PageUp() {
	pageSize := t.treePaneHeight() / 2
	if pageSize < 1 {
		pageSize = 5
	}
	t.cursor -= pageSize
	if t.cursor < 0 {
		t.cursor = 0
	}
	t.ensureCursorVisible()
}

// visibleRange returns the start and end indices of nodes to render (bv-r4ng).
// The range [start, end) covers nodes visible in the viewport after reserving
// header and optional scroll-indicator footer rows so View() never exceeds t.height.
// This is an O(1) calculation based on viewportOffset and height.
func (t *TreeModel) visibleRange() (start, end int) {
	if len(t.flatList) == 0 {
		return 0, 0
	}

	_, visibleCount, _ := t.treeViewportLayout()

	// Start with the viewport offset, clamped to non-negative
	start = t.viewportOffset
	if start < 0 {
		start = 0
	}

	// Calculate end based on clamped start
	end = start + visibleCount

	// If end exceeds list, clamp it and adjust start to maximize visible items
	if end > len(t.flatList) {
		end = len(t.flatList)
		start = end - visibleCount
		if start < 0 {
			start = 0
		}
	}

	return start, end
}

// SelectByID moves cursor to the node with the given issue ID and scrolls it into view.
// If the target is hidden under a collapsed ancestor, it expands ancestors to reveal it.
// Returns true if found, false otherwise.
func (t *TreeModel) SelectByID(id string) bool {
	for i, node := range t.flatList {
		if node != nil && !node.SharedRef && node.Issue != nil && node.Issue.ID == id {
			t.cursor = i
			t.ensureCursorVisible()
			return true
		}
	}
	if t.jumpToPrimary(id) {
		return true
	}
	for i, node := range t.flatList {
		if node != nil && node.Issue != nil && node.Issue.ID == id {
			t.cursor = i
			t.ensureCursorVisible()
			return true
		}
	}
	return false
}

// GetSelectedID returns the ID of the currently selected issue, or empty string.
func (t *TreeModel) GetSelectedID() string {
	if issue := t.SelectedIssue(); issue != nil {
		return issue.ID
	}
	return ""
}

// setExpandedRecursive sets the expanded state for a node and all descendants.
func (t *TreeModel) setExpandedRecursive(node *IssueTreeNode, expanded bool) {
	if node == nil {
		return
	}
	node.Expanded = expanded
	for _, child := range node.Children {
		t.setExpandedRecursive(child, expanded)
	}
}

// rebuildFlatList rebuilds the flattened list of visible nodes.
func (t *TreeModel) rebuildFlatList() {
	t.flatList = t.flatList[:0]
	for _, root := range t.roots {
		t.appendVisible(root)
	}
	// Ensure cursor stays in bounds
	if t.cursor >= len(t.flatList) {
		t.cursor = len(t.flatList) - 1
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
}

// appendVisible adds a node and its visible descendants to flatList.
func (t *TreeModel) appendVisible(node *IssueTreeNode) {
	if node == nil {
		return
	}
	t.flatList = append(t.flatList, node)
	if node.Expanded {
		for _, child := range node.Children {
			t.appendVisible(child)
		}
	}
}

// IsBuilt returns whether the tree has been built.
func (t *TreeModel) IsBuilt() bool {
	return t.built
}

// NodeCount returns the total number of visible nodes.
func (t *TreeModel) NodeCount() int {
	return len(t.flatList)
}

// RootCount returns the number of root nodes.
func (t *TreeModel) RootCount() int {
	return len(t.roots)
}

// ensureCursorVisible adjusts viewportOffset so the cursor is visible (bv-lnc4).
// This method should be called after any cursor movement to maintain
// cursor-follows-viewport behavior. It implements cursor-at-edge scrolling:
// the viewport scrolls just enough to keep the cursor visible.
func (t *TreeModel) ensureCursorVisible() {
	if len(t.flatList) == 0 {
		return
	}

	_, visibleCount, _ := t.treeViewportLayout()

	// Cursor above viewport - scroll up to show cursor at top
	if t.cursor < t.viewportOffset {
		t.viewportOffset = t.cursor
	}

	// Cursor below viewport - scroll down to show cursor at bottom
	if t.cursor >= t.viewportOffset+visibleCount {
		t.viewportOffset = t.cursor - visibleCount + 1
	}

	// Clamp offset to valid range
	maxOffset := len(t.flatList) - visibleCount
	if maxOffset < 0 {
		maxOffset = 0
	}
	if t.viewportOffset > maxOffset {
		t.viewportOffset = maxOffset
	}
	if t.viewportOffset < 0 {
		t.viewportOffset = 0
	}
}

// GetViewportOffset returns the current viewport offset (for testing/debugging).
func (t *TreeModel) GetViewportOffset() int {
	return t.viewportOffset
}

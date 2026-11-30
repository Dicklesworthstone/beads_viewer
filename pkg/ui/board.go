package ui

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// BoardModel represents the Kanban board view with adaptive columns
type BoardModel struct {
	columns      [4][]model.Issue
	activeColIdx []int  // Indices of non-empty columns (for navigation)
	focusedCol   int    // Index into activeColIdx
	selectedRow  [4]int // Store selection for each column
	theme        Theme

	// Swimlane grouping mode (bv-wjs0)
	swimLaneMode SwimLaneMode
	allIssues    []model.Issue // Store all issues for re-grouping on mode change
	boardState   *BoardState   // Optional precomputed columns for all swimlane modes (bv-guxz)

	// Reverse dependency index: maps issue ID -> slice of issue IDs it blocks (bv-1daf)
	blocksIndex map[string][]string

	// Issue lookup map: ID -> *Issue for getting blocker titles (bv-kklp)
	issueMap map[string]*model.Issue

	// Optional full unscoped issue slice & map so downstream-unblock badges (⚡→N)
	// and blocker status lookups stay accurate even under Ready/Closed filters.
	fullIssues      []model.Issue
	fullIssueMap    map[string]*model.Issue
	fullBlocksReady bool

	// Optional full-graph readiness authority so hidden/cross-filter blockers
	// and closed/tombstone blockers resolve accurately.
	readiness *model.ReadinessIndex

	// Optional graph intelligence for the Kanban detail pane (What-If cascade,
	// transitive root blockers, structural metrics, ETA forecast, risk & priority alignment).
	analyzer      *analysis.Analyzer
	analysis      *analysis.GraphStats
	etaCtx        *analysis.ETAContext
	priorityHints map[string]*analysis.PriorityRecommendation
	riskByID      map[string]analysis.RiskSignals

	// Optional reference clock (e.g. --as-of) for time-gated deferral and card age.
	referenceNow time.Time

	// Detail panel (bv-r6kh)
	showDetail       bool
	detailVP         viewport.Model
	mdRenderer       *MarkdownRenderer
	cardMdRenderer   *MarkdownRenderer
	detailCache      *boardDetailCache // Shared across value-receiver View() frames
	lastDetailID     string            // Track which issue detail is currently rendered
	lastDetailWidth  int
	lastDetailDark   bool
	lastDetailPhase2 bool
	lastViewWidth    int
	lastViewHeight   int

	// Search state (bv-yg39)
	searchMode    bool
	searchQuery   string
	searchMatches []searchMatch // Cards matching current query
	searchCursor  int           // Current match index

	// Vim key combo tracking (bv-yg39)
	waitingForG bool // True if we're waiting for second 'g' in 'gg' combo

	// Empty column visibility override (bv-tf6j)
	// nil = auto (status shows all, priority/type hide empty)
	// true = always show all columns
	// false = always hide empty columns
	showEmptyColumns *bool

	// Inline card expansion (bv-i3ii)
	// expandedCardID tracks which card is currently expanded inline
	// Empty string means no card is expanded
	expandedCardID string

	// Multi-issue Batch What-If state (W35-6)
	whatIfBatchIDs    []string
	whatIfBatchSet    map[string]bool
	whatIfBatchResult *analysis.WhatIfBatchResult
}

// boardDetailCache shares rendered detail markdown across value-receiver View()
// frames so repeated redraws of the same selected issue at the same width/theme
// do not re-render Glamour markdown on every keypress.
type boardDetailCache struct {
	issueID     string
	width       int
	darkMode    bool
	phase2Ready bool
	rendered    string
	renders     int
}

func (b *BoardModel) invalidateDetailCache() {
	// P24A-7: Invalidate cached width/rendered output without zeroing b.lastDetailID so
	// in-place metadata refreshes (risk/priority/ETA updates) preserve the user's scroll
	// offset (clamped to maxY) while still forcing a full Glamour re-render.
	b.lastDetailWidth = 0
	if b.detailCache != nil {
		b.detailCache.width = 0
		b.detailCache.rendered = ""
	}
}

// searchMatch holds info about a matching card (bv-yg39)
type searchMatch struct {
	col     int    // Column index (0-3)
	row     int    // Row index within column
	issueID string // Issue ID for tracking matched card across column moves
}

// Column indices for the Kanban board
const (
	ColOpen       = 0
	ColInProgress = 1
	ColBlocked    = 2
	ColClosed     = 3
)

// SwimLaneMode determines how cards are grouped into columns (bv-wjs0)
type SwimLaneMode int

const (
	SwimByStatus   SwimLaneMode = iota // Default: Open | In Progress | Blocked | Closed
	SwimByPriority                     // P0 Critical | P1 High | P2 Medium | P3+ Other
	SwimByType                         // Bug | Feature | Task | Epic
)

// SwimLaneModeCount is the total number of swimlane modes for cycling
const SwimLaneModeCount = 3

// ColumnStats holds computed statistics for a board column (bv-nl8a)
type ColumnStats struct {
	Total        int           // Total issues in column
	P0Count      int           // Critical priority count
	P1Count      int           // High priority count
	BlockedCount int           // Issues with blocking dependencies
	OldestAge    time.Duration // Age of oldest item
}

// SetReadiness attaches an optional ReadinessIndex for authoritative blocker checks.
func (b *BoardModel) SetReadiness(r *model.ReadinessIndex) {
	if b.readiness == r {
		return
	}
	b.readiness = r
	b.invalidateDetailCache()
}

// SetAnalyzer attaches an optional Analyzer for What-If cascades and root-blocker inspection.
func (b *BoardModel) SetAnalyzer(a *analysis.Analyzer) {
	if b.analyzer == a {
		return
	}
	b.analyzer = a
	b.reconcileWhatIfBatchScope()
	b.invalidateDetailCache()
}

// SetAnalysis attaches optional GraphStats for structural metrics and What-If cascades.
func (b *BoardModel) SetAnalysis(s *analysis.GraphStats) {
	if b.analysis == s {
		return
	}
	b.analysis = s
	b.reconcileWhatIfBatchScope()
	b.invalidateDetailCache()
}

// SetETAContext attaches an optional ETAContext for per-issue ETA forecasts in the detail pane.
func (b *BoardModel) SetETAContext(ctx *analysis.ETAContext) {
	if b.etaCtx == ctx {
		return
	}
	b.etaCtx = ctx
	b.invalidateDetailCache()
}

func boardPriorityHintsEqual(a, b map[string]*analysis.PriorityRecommendation) bool {
	if len(a) != len(b) {
		return false
	}
	firstReason := func(rec *analysis.PriorityRecommendation) string {
		if rec == nil || len(rec.Reasoning) == 0 {
			return ""
		}
		return strings.TrimSpace(rec.Reasoning[0])
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok {
			return false
		}
		if va == vb {
			continue
		}
		if va == nil || vb == nil ||
			va.CurrentPriority != vb.CurrentPriority ||
			va.SuggestedPriority != vb.SuggestedPriority ||
			va.Direction != vb.Direction ||
			va.Confidence != vb.Confidence ||
			firstReason(va) != firstReason(vb) {
			return false
		}
	}
	return true
}

func boardRiskMapsEqual(a, b map[string]analysis.RiskSignals) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va.CompositeRisk != vb.CompositeRisk || va.Explanation != vb.Explanation {
			return false
		}
	}
	return true
}

// SetPriorityHints attaches scoped priority misalignment recommendations for the detail pane (W33-5).
func (b *BoardModel) SetPriorityHints(hints map[string]*analysis.PriorityRecommendation) {
	if boardPriorityHintsEqual(b.priorityHints, hints) {
		return
	}
	b.priorityHints = hints
	b.invalidateDetailCache()
}

// SetRiskByID attaches scoped operational risk signals for Kanban cards and detail pane (W33-5).
func (b *BoardModel) SetRiskByID(risk map[string]analysis.RiskSignals) {
	if boardRiskMapsEqual(b.riskByID, risk) {
		return
	}
	b.riskByID = risk
	b.invalidateDetailCache()
}

// ToggleWhatIfBatch adds or removes id from the Kanban board's multi-issue Batch What-If selection (W35-6).
func (b *BoardModel) ToggleWhatIfBatch(id string) bool {
	if id == "" {
		return false
	}
	if b.whatIfBatchSet == nil {
		b.whatIfBatchSet = make(map[string]bool)
	}
	if b.whatIfBatchSet[id] {
		delete(b.whatIfBatchSet, id)
		filtered := make([]string, 0, len(b.whatIfBatchIDs))
		for _, cur := range b.whatIfBatchIDs {
			if cur != id {
				filtered = append(filtered, cur)
			}
		}
		b.whatIfBatchIDs = filtered
		if len(b.whatIfBatchIDs) == 0 {
			b.whatIfBatchResult = nil
		}
		return false
	}
	b.whatIfBatchSet[id] = true
	b.whatIfBatchIDs = append(b.whatIfBatchIDs, id)
	return true
}

// ClearWhatIfBatch clears the active Kanban Batch What-If selection and cached result.
func (b *BoardModel) ClearWhatIfBatch() {
	b.whatIfBatchIDs = nil
	b.whatIfBatchSet = nil
	b.whatIfBatchResult = nil
}

// WhatIfBatchIDs returns a defensive copy of the currently selected Batch What-If IDs.
func (b *BoardModel) WhatIfBatchIDs() []string {
	if len(b.whatIfBatchIDs) == 0 {
		return nil
	}
	out := make([]string, len(b.whatIfBatchIDs))
	copy(out, b.whatIfBatchIDs)
	return out
}

// HasWhatIfBatch reports whether any issues are queued in Batch What-If mode.
func (b BoardModel) HasWhatIfBatch() bool {
	return len(b.whatIfBatchIDs) > 0
}

// IsInWhatIfBatch reports whether id is part of the active Batch What-If selection.
func (b BoardModel) IsInWhatIfBatch(id string) bool {
	return b.whatIfBatchSet != nil && b.whatIfBatchSet[id]
}

// SetWhatIfBatchResult stores the evaluated multi-issue Batch What-If delta.
func (b *BoardModel) SetWhatIfBatchResult(res *analysis.WhatIfBatchResult) {
	b.whatIfBatchResult = res
}

// WhatIfBatchResult returns the currently cached Batch What-If result (may be nil).
func (b BoardModel) WhatIfBatchResult() *analysis.WhatIfBatchResult {
	return b.whatIfBatchResult
}

// reconcileWhatIfBatchScope prunes closed/missing IDs from the Kanban Batch What-If queue
// and recomputes the cached batch delta whenever issues, snapshot, or analysis change.
func (b *BoardModel) reconcileWhatIfBatchScope() {
	if len(b.whatIfBatchIDs) == 0 {
		return
	}
	kept := make([]string, 0, len(b.whatIfBatchIDs))
	keptSet := make(map[string]bool, len(b.whatIfBatchIDs))
	for _, id := range b.whatIfBatchIDs {
		if iss := b.issueMap[id]; iss != nil && !isClosedLikeStatus(iss.Status) {
			kept = append(kept, id)
			keptSet[id] = true
		}
	}
	if len(kept) == 0 {
		b.ClearWhatIfBatch()
		return
	}
	b.whatIfBatchIDs = kept
	b.whatIfBatchSet = keptSet
	if b.analyzer != nil && b.analysis != nil {
		b.whatIfBatchResult = b.analyzer.ComputeWhatIfBatch(kept, b.analysis)
	} else {
		b.whatIfBatchResult = nil
	}
}

// SetFullIssues attaches the full unscoped issue slice so downstream-unblock
// counts (⚡→N) and cross-filter blocker status lookups remain accurate even
// when the board displays a filtered subset (e.g., Ready or Closed filter).
func (b *BoardModel) SetFullIssues(all []model.Issue) {
	b.fullIssues = all
	if len(all) == 0 {
		b.fullIssueMap = nil
		b.fullBlocksReady = false
	} else {
		b.fullIssueMap = make(map[string]*model.Issue, len(all))
		for i := range all {
			b.fullIssueMap[all[i].ID] = &all[i]
		}
		b.blocksIndex = buildBlocksIndex(all)
		b.fullBlocksReady = true
	}
	if !b.fullBlocksReady {
		b.rebuildBlocksIndex()
	}
	b.invalidateDetailCache()
}

// SetFullIssuesFromSnapshot attaches the snapshot's precomputed issue map and
// open-only blocking dependents index in O(1) without UI-thread allocations.
func (b *BoardModel) SetFullIssuesFromSnapshot(s *DataSnapshot) {
	if s == nil {
		b.SetFullIssues(nil)
		return
	}
	b.fullIssues = s.Issues
	b.fullIssueMap = s.IssueMap
	if s.BoardState != nil && s.BoardState.BlocksIndex != nil {
		b.blocksIndex = s.BoardState.BlocksIndex
		b.fullBlocksReady = len(s.Issues) > 0
	} else if len(s.Issues) > 0 {
		b.blocksIndex = buildBlocksIndex(s.Issues)
		b.fullBlocksReady = true
	} else {
		b.blocksIndex = nil
		b.fullBlocksReady = false
	}
	b.invalidateDetailCache()
}

func (b *BoardModel) rebuildBlocksIndex() {
	if len(b.fullIssues) > 0 {
		if !b.fullBlocksReady {
			b.blocksIndex = buildBlocksIndex(b.fullIssues)
			b.fullBlocksReady = true
		}
		return
	}
	b.blocksIndex = buildBlocksIndex(b.allIssues)
}

func (b BoardModel) lookupIssue(id string) (*model.Issue, bool) {
	if iss, ok := b.issueMap[id]; ok && iss != nil {
		return iss, true
	}
	if iss, ok := b.fullIssueMap[id]; ok && iss != nil {
		return iss, true
	}
	return nil, false
}

// isBlockerUnsatisfied reports whether blockerID still actively blocks issueID.
// Closed-like and tombstone blockers are satisfied and never count as active blockers.
func (b BoardModel) isBlockerUnsatisfied(issueID, blockerID string) bool {
	if blockerID == "" {
		return false
	}
	if blocker, ok := b.lookupIssue(blockerID); ok {
		return !isClosedLikeStatus(blocker.Status) && blocker.Status != model.StatusTombstone
	}
	if b.readiness != nil {
		if iss, ok := b.lookupIssue(issueID); ok && (isClosedLikeStatus(iss.Status) || iss.Status == model.StatusTombstone) {
			return !slices.Contains(b.readiness.ResolvedIDs(), blockerID)
		}
		return slices.Contains(b.readiness.Blockers(issueID), blockerID)
	}
	return true
}

// activeBlockingDeps returns only unsatisfied blocking dependencies of issue.
func (b BoardModel) activeBlockingDeps(issue model.Issue) []*model.Dependency {
	if isClosedLikeStatus(issue.Status) || issue.Status == model.StatusTombstone {
		return nil
	}
	var active []*model.Dependency
	for _, dep := range issue.Dependencies {
		if dep != nil && dep.Type.IsBlocking() && b.isBlockerUnsatisfied(issue.ID, dep.DependsOnID) {
			active = append(active, dep)
		}
	}
	return active
}

// SetReferenceTime sets an optional reference clock (e.g. --as-of) for time-gated deferral and card age.
func (b *BoardModel) SetReferenceTime(now time.Time) {
	if !b.referenceNow.Equal(now) {
		b.referenceNow = now
		b.invalidateDetailCache()
	}
}

func (b BoardModel) effectiveNow() time.Time {
	if !b.referenceNow.IsZero() {
		return b.referenceNow
	}
	if b.boardState != nil && !b.boardState.ReferenceNow.IsZero() {
		return b.boardState.ReferenceNow
	}
	return time.Now()
}

// customOpenColumnBadge returns a compact status pill for non-standard/parked
// issues routed into the Open column (e.g., deferred, draft, review, pinned, hooked).
func customOpenColumnBadge(issue model.Issue) string {
	return customOpenColumnBadgeAt(issue, time.Now())
}

func customOpenColumnBadgeAt(issue model.Issue, now time.Time) string {
	status := issue.Status
	if status != "" &&
		status != model.StatusOpen &&
		status != model.StatusInProgress &&
		status != model.StatusBlocked &&
		!isClosedLikeStatus(status) &&
		status != model.StatusTombstone {
		return "[" + string(status) + "]"
	}
	if status == model.StatusOpen {
		switch {
		case issue.Pinned:
			return "[pinned]"
		case issue.IsTemplate:
			return "[template]"
		case issue.Ephemeral:
			return "[ephemeral]"
		case issue.IsDeferredAt(now):
			return "[deferred]"
		}
	}
	return ""
}

func (b BoardModel) isCardClaimable(issue model.Issue, hasBlockingDeps bool, statusBadge string) bool {
	if hasBlockingDeps || statusBadge != "" || issue.Status != model.StatusOpen {
		return false
	}
	now := b.effectiveNow()
	if b.readiness != nil {
		return b.readiness.Claimable(issue.ID, now)
	}
	return !issue.Pinned && !issue.IsTemplate && !issue.Ephemeral && !issue.IsDeferredAt(now)
}

// computeColumnStats calculates statistics for issues in a column (bv-nl8a)
func (b BoardModel) computeColumnStats(issues []model.Issue) ColumnStats {
	stats := ColumnStats{Total: len(issues)}

	var oldest time.Time
	for _, issue := range issues {
		if issue.Priority == 0 {
			stats.P0Count++
		} else if issue.Priority == 1 {
			stats.P1Count++
		}

		// Count blocked items (has unresolved blocking deps)
		if len(b.activeBlockingDeps(issue)) > 0 {
			stats.BlockedCount++
		}

		// Track oldest by created date
		if !issue.CreatedAt.IsZero() {
			if oldest.IsZero() || issue.CreatedAt.Before(oldest) {
				oldest = issue.CreatedAt
			}
		}
	}

	if !oldest.IsZero() {
		age := b.effectiveNow().Sub(oldest)
		if age < 0 {
			age = 0
		}
		stats.OldestAge = age
	}

	return stats
}

// formatOldestAge formats age duration for display (bv-nl8a)
func formatOldestAge(d time.Duration) string {
	days := int(d.Hours() / 24)
	if days == 0 {
		return "<1d"
	}
	if days < 7 {
		return fmt.Sprintf("%dd", days)
	}
	if days < 30 {
		weeks := days / 7
		return fmt.Sprintf("%dw", weeks)
	}
	months := days / 30
	return fmt.Sprintf("%dmo", months)
}

// sortIssuesByPriorityAndDate sorts issues by priority (ascending), creation date (descending), then ID (ascending)
func sortIssuesByPriorityAndDate(issues []model.Issue) {
	sort.Slice(issues, func(i, j int) bool {
		if issues[i].Priority != issues[j].Priority {
			return issues[i].Priority < issues[j].Priority
		}
		if !issues[i].CreatedAt.Equal(issues[j].CreatedAt) {
			return issues[i].CreatedAt.After(issues[j].CreatedAt)
		}
		return issues[i].ID < issues[j].ID
	})
}

// updateActiveColumns rebuilds the list of non-empty column indices (bv-tf6j)
// Behavior depends on swimlane mode unless explicitly overridden:
// - Status mode: shows all 4 columns (even empty) for workflow visibility
// - Priority/Type modes: hides empty columns to save space
func (b *BoardModel) updateActiveColumns() {
	// Save the currently focused actual column to try and restore it
	var targetActualCol int
	if len(b.activeColIdx) > 0 && b.focusedCol >= 0 && b.focusedCol < len(b.activeColIdx) {
		targetActualCol = b.activeColIdx[b.focusedCol]
	} else {
		targetActualCol = 0
	}

	// Determine whether to show empty columns
	showEmpty := b.shouldShowEmptyColumns()

	b.activeColIdx = nil
	for i := 0; i < 4; i++ {
		if len(b.columns[i]) > 0 || showEmpty {
			b.activeColIdx = append(b.activeColIdx, i)
		}
	}
	// If all columns are empty (and we're hiding empty), include all columns anyway
	if len(b.activeColIdx) == 0 {
		b.activeColIdx = []int{ColOpen, ColInProgress, ColBlocked, ColClosed}
	}

	// Try to restore focus to the same actual column, or the nearest one
	newFocusedCol := 0
	minDist := 999
	for idx, actualCol := range b.activeColIdx {
		if actualCol == targetActualCol {
			newFocusedCol = idx
			minDist = 0
			break
		}
		dist := actualCol - targetActualCol
		if dist < 0 {
			dist = -dist
		}
		if dist < minDist {
			minDist = dist
			newFocusedCol = idx
		}
	}
	b.focusedCol = newFocusedCol
}

// shouldShowEmptyColumns returns whether empty columns should be visible (bv-tf6j)
func (b *BoardModel) shouldShowEmptyColumns() bool {
	// Explicit override takes precedence
	if b.showEmptyColumns != nil {
		return *b.showEmptyColumns
	}
	// Auto behavior: Status mode shows all, others hide empty
	return b.swimLaneMode == SwimByStatus
}

// ToggleEmptyColumns cycles through empty column visibility modes (bv-tf6j)
// nil (auto) -> true (show all) -> false (hide empty) -> nil (auto)
func (b *BoardModel) ToggleEmptyColumns() {
	if b.showEmptyColumns == nil {
		showAll := true
		b.showEmptyColumns = &showAll
	} else if *b.showEmptyColumns {
		hideEmpty := false
		b.showEmptyColumns = &hideEmpty
	} else {
		b.showEmptyColumns = nil // Back to auto
	}
	b.updateActiveColumns()
}

// GetEmptyColumnVisibilityMode returns the current visibility mode name (bv-tf6j)
func (b *BoardModel) GetEmptyColumnVisibilityMode() string {
	if b.showEmptyColumns == nil {
		return "Auto"
	}
	if *b.showEmptyColumns {
		return "Show All"
	}
	return "Hide Empty"
}

// HiddenColumnCount returns the number of empty columns currently hidden (bv-tf6j)
func (b *BoardModel) HiddenColumnCount() int {
	hidden := 0
	for i := 0; i < 4; i++ {
		if len(b.columns[i]) == 0 {
			// Check if this column is in activeColIdx
			found := false
			for _, idx := range b.activeColIdx {
				if idx == i {
					found = true
					break
				}
			}
			if !found {
				hidden++
			}
		}
	}
	return hidden
}

// buildBlocksIndex creates a reverse dependency map: for each active (non-closed,
// non-tombstone) blocker issue, it stores the list of non-closed, non-tombstone
// issue IDs that depend on it via blocking edges (bv-1daf).
func buildBlocksIndex(issues []model.Issue) map[string][]string {
	closedOrTombstone := make(map[string]bool, len(issues))
	for _, issue := range issues {
		if isClosedLikeStatus(issue.Status) || issue.Status == model.StatusTombstone {
			closedOrTombstone[issue.ID] = true
		}
	}
	index := make(map[string][]string)
	for _, issue := range issues {
		if closedOrTombstone[issue.ID] {
			continue
		}
		for _, dep := range issue.Dependencies {
			if dep != nil && dep.Type.IsBlocking() && !closedOrTombstone[dep.DependsOnID] {
				// Active dep.DependsOnID blocks open/ongoing issue.ID
				index[dep.DependsOnID] = append(index[dep.DependsOnID], issue.ID)
			}
		}
	}
	return index
}

// groupIssuesByMode distributes issues into 4 columns based on swimlane mode (bv-wjs0)
func groupIssuesByMode(issues []model.Issue, mode SwimLaneMode) [4][]model.Issue {
	var cols [4][]model.Issue
	var counts [4]int
	for i := range issues {
		counts[boardColumnForIssue(&issues[i], mode)]++
	}
	for i, count := range counts {
		if count > 0 {
			cols[i] = make([]model.Issue, 0, count)
		}
	}

	for i := range issues {
		colIdx := boardColumnForIssue(&issues[i], mode)
		cols[colIdx] = append(cols[colIdx], issues[i])
	}

	// Sort each column
	for i := 0; i < 4; i++ {
		sortIssuesByPriorityAndDate(cols[i])
	}

	return cols
}

func boardColumnForIssue(issue *model.Issue, mode SwimLaneMode) int {
	switch mode {
	case SwimByStatus:
		switch {
		case isClosedLikeStatus(issue.Status):
			return 3
		case issue.Status == model.StatusInProgress:
			return 1
		case issue.Status == model.StatusBlocked:
			return 2
		default:
			return 0
		}
	case SwimByPriority:
		if issue.Priority >= 0 && issue.Priority <= 2 {
			return issue.Priority
		}
		return 3
	case SwimByType:
		switch issue.IssueType {
		case model.TypeBug:
			return 0
		case model.TypeFeature:
			return 1
		case model.TypeEpic:
			return 3
		default:
			return 2
		}
	default:
		return 0
	}
}

// GetSwimLaneModeName returns the display name for the current swimlane mode (bv-wjs0)
func (b *BoardModel) GetSwimLaneModeName() string {
	switch b.swimLaneMode {
	case SwimByStatus:
		return "Status"
	case SwimByPriority:
		return "Priority"
	case SwimByType:
		return "Type"
	default:
		return "Status"
	}
}

// GetSwimLaneMode returns the current swimlane mode (bv-wjs0)
func (b *BoardModel) GetSwimLaneMode() SwimLaneMode {
	return b.swimLaneMode
}

// CycleSwimLaneMode cycles to the next swimlane mode and regroups issues (bv-wjs0)
func (b *BoardModel) CycleSwimLaneMode() {
	b.swimLaneMode = SwimLaneMode((int(b.swimLaneMode) + 1) % SwimLaneModeCount)
	b.regroupIssues()
}

// regroupIssues rebuilds columns based on current swimlane mode (bv-wjs0)
func (b *BoardModel) regroupIssues() {
	if b.boardState != nil {
		b.columns = b.boardState.ColumnsForMode(b.swimLaneMode)
	} else {
		b.columns = groupIssuesByMode(b.allIssues, b.swimLaneMode)
	}

	// Reset selection to avoid out-of-bounds
	for i := 0; i < 4; i++ {
		if b.selectedRow[i] >= len(b.columns[i]) {
			if len(b.columns[i]) > 0 {
				b.selectedRow[i] = len(b.columns[i]) - 1
			} else {
				b.selectedRow[i] = 0
			}
		}
	}

	b.updateActiveColumns()
	b.CancelSearch()          // Clear stale search matches
	b.invalidateDetailCache() // Force detail panel refresh
	b.expandedCardID = ""     // Clear expanded card on mode change
}

// getColumnHeaders returns the column header titles based on swimlane mode (bv-wjs0)
func (b *BoardModel) getColumnHeaders() ([]string, []string) {
	switch b.swimLaneMode {
	case SwimByPriority:
		return []string{"P0 CRITICAL", "P1 HIGH", "P2 MEDIUM", "P3+ OTHER"},
			[]string{"🔥", "⚡", "🔹", "💤"}
	case SwimByType:
		return []string{"BUG", "FEATURE", "TASK", "EPIC"},
			[]string{"🐛", "✨", "📋", "🎯"}
	default: // SwimByStatus
		return []string{"OPEN", "IN PROGRESS", "BLOCKED", "CLOSED"},
			[]string{"📋", "🔄", "🚫", "✅"}
	}
}

// NewBoardModel creates a new Kanban board from the given issues
func NewBoardModel(issues []model.Issue, theme Theme) BoardModel {
	// Group issues by default mode (status) - bv-wjs0
	cols := groupIssuesByMode(issues, SwimByStatus)

	// Initialize dedicated theme-aware markdown renderers for detail panel vs inline cards
	// so their widths never thrash each other across frames (honors --theme / BV_THEME / BV_NO_BG_QUERY).
	wantDark := boardDarkMode(theme)
	mdRenderer := NewMarkdownRendererWithTheme(50, theme)
	if mdRenderer.IsDarkMode() != wantDark {
		mdRenderer.isDark = wantDark
		mdRenderer.SetWidthWithTheme(50, theme)
	}
	cardMdRenderer := NewMarkdownRendererWithTheme(24, theme)
	if cardMdRenderer.IsDarkMode() != wantDark {
		cardMdRenderer.isDark = wantDark
		cardMdRenderer.SetWidthWithTheme(24, theme)
	}

	// Build issue lookup map for getting blocker titles (bv-kklp)
	issueMap := make(map[string]*model.Issue, len(issues))
	for i := range issues {
		issueMap[issues[i].ID] = &issues[i]
	}

	b := BoardModel{
		columns:        cols,
		focusedCol:     0,
		theme:          theme,
		swimLaneMode:   SwimByStatus, // Default mode (bv-wjs0)
		allIssues:      issues,       // Store for regrouping (bv-wjs0)
		blocksIndex:    buildBlocksIndex(issues),
		issueMap:       issueMap,
		detailVP:       viewport.New(40, 20),
		mdRenderer:     mdRenderer,
		cardMdRenderer: cardMdRenderer,
		detailCache:    &boardDetailCache{},
	}
	b.updateActiveColumns()
	return b
}

func (b BoardModel) containsIssueInColumns(id string) bool {
	if id == "" {
		return false
	}
	for col := 0; col < 4; col++ {
		for i := range b.columns[col] {
			if b.columns[col][i].ID == id {
				return true
			}
		}
	}
	return false
}

func (b *BoardModel) refreshPreservedSearch(prevMode bool, prevQuery string, prevCursor int, prevSelectedID string) {
	var prevMatchID string
	if prevCursor >= 0 && prevCursor < len(b.searchMatches) {
		prevMatchID = b.searchMatches[prevCursor].issueID
	}
	b.searchMode = prevMode
	b.searchQuery = prevQuery
	b.searchMatches = nil
	b.searchCursor = 0
	if prevQuery == "" {
		return
	}
	query := strings.ToLower(prevQuery)
	for colIdx, issues := range b.columns {
		for rowIdx, issue := range issues {
			if strings.Contains(strings.ToLower(issue.ID), query) || strings.Contains(strings.ToLower(issue.Title), query) {
				b.searchMatches = append(b.searchMatches, searchMatch{col: colIdx, row: rowIdx, issueID: issue.ID})
			}
		}
	}
	if len(b.searchMatches) == 0 {
		return
	}
	matchedIdx := -1
	if prevMatchID != "" {
		for idx, m := range b.searchMatches {
			if m.issueID == prevMatchID {
				matchedIdx = idx
				break
			}
		}
	}
	if matchedIdx >= 0 {
		b.searchCursor = matchedIdx
	} else {
		if prevCursor < 0 {
			prevCursor = 0
		}
		if prevCursor >= len(b.searchMatches) {
			prevCursor = len(b.searchMatches) - 1
		}
		b.searchCursor = prevCursor
	}
	if prevMode || prevSelectedID == "" || !b.containsIssueInColumns(prevSelectedID) || (matchedIdx >= 0 && prevSelectedID == prevMatchID) {
		b.jumpToMatch(b.searchCursor)
	}
}

// SetIssues updates the board data, typically after filtering
func (b *BoardModel) SetIssues(issues []model.Issue) {
	var prevSelectedID string
	if len(b.activeColIdx) > 0 {
		if sel := b.SelectedIssue(); sel != nil {
			prevSelectedID = sel.ID
		}
	}
	prevSearchMode := b.searchMode
	prevSearchQuery := b.searchQuery
	prevSearchCursor := b.searchCursor
	prevExpandedID := b.expandedCardID

	// Store all issues for regrouping on mode change (bv-wjs0)
	b.allIssues = issues
	b.boardState = nil

	// Group by current swimlane mode (bv-wjs0)
	b.columns = groupIssuesByMode(issues, b.swimLaneMode)

	b.rebuildBlocksIndex() // Rebuild reverse dependency index (bv-1daf)

	// Rebuild issue lookup map for blocker titles (bv-kklp)
	b.issueMap = make(map[string]*model.Issue, len(issues))
	for i := range issues {
		b.issueMap[issues[i].ID] = &issues[i]
	}
	b.reconcileWhatIfBatchScope()

	// Reset detail panel cache to force refresh if same issue is selected
	b.invalidateDetailCache()

	// Sanitize selection to prevent out-of-bounds
	for i := 0; i < 4; i++ {
		if b.selectedRow[i] >= len(b.columns[i]) {
			if len(b.columns[i]) > 0 {
				b.selectedRow[i] = len(b.columns[i]) - 1
			} else {
				b.selectedRow[i] = 0
			}
		}
	}

	b.updateActiveColumns()
	if prevSelectedID != "" {
		b.SelectIssueByID(prevSelectedID)
	}
	b.expandedCardID = ""
	if prevExpandedID != "" && b.containsIssueInColumns(prevExpandedID) {
		b.expandedCardID = prevExpandedID
	}
	b.refreshPreservedSearch(prevSearchMode, prevSearchQuery, prevSearchCursor, prevSelectedID)
}

// SetSnapshot updates the board data directly from a DataSnapshot (bv-guxz).
// This avoids UI-thread grouping/sorting work when the full dataset is shown.
func (b *BoardModel) SetSnapshot(s *DataSnapshot) {
	if s == nil {
		b.SetIssues(nil)
		return
	}

	var prevSelectedID string
	if len(b.activeColIdx) > 0 {
		if sel := b.SelectedIssue(); sel != nil {
			prevSelectedID = sel.ID
		}
	}
	prevSearchMode := b.searchMode
	prevSearchQuery := b.searchQuery
	prevSearchCursor := b.searchCursor
	prevExpandedID := b.expandedCardID

	b.allIssues = s.Issues
	b.boardState = s.BoardState

	if b.boardState != nil {
		b.columns = b.boardState.ColumnsForMode(b.swimLaneMode)
	} else {
		b.columns = groupIssuesByMode(s.Issues, b.swimLaneMode)
	}

	// Prefer snapshot-precomputed open-only blocking dependents index in O(1)
	// so closed/tombstone dependents and non-blocking hierarchy edges do not inflate ⚡→N.
	b.fullIssues = s.Issues
	b.fullIssueMap = s.IssueMap
	if s.BoardState != nil && s.BoardState.BlocksIndex != nil {
		b.blocksIndex = s.BoardState.BlocksIndex
		b.fullBlocksReady = len(s.Issues) > 0
	} else {
		b.fullBlocksReady = false
		b.rebuildBlocksIndex()
	}

	// Use snapshot issue map for blocker titles.
	b.issueMap = s.IssueMap
	b.reconcileWhatIfBatchScope()

	// Reset detail panel cache to force refresh if same issue is selected
	b.invalidateDetailCache()

	// Sanitize selection to prevent out-of-bounds
	for i := 0; i < 4; i++ {
		if b.selectedRow[i] >= len(b.columns[i]) {
			if len(b.columns[i]) > 0 {
				b.selectedRow[i] = len(b.columns[i]) - 1
			} else {
				b.selectedRow[i] = 0
			}
		}
	}

	b.updateActiveColumns()
	if prevSelectedID != "" {
		if cur := b.SelectedIssue(); cur == nil || cur.ID != prevSelectedID {
			b.SelectIssueByID(prevSelectedID)
		}
	}
	b.expandedCardID = ""
	if prevExpandedID != "" && b.containsIssueInColumns(prevExpandedID) {
		b.expandedCardID = prevExpandedID
	}
	b.refreshPreservedSearch(prevSearchMode, prevSearchQuery, prevSearchCursor, prevSelectedID)
}

// actualFocusedCol returns the actual column index (0-3) being focused
func (b *BoardModel) actualFocusedCol() int {
	if len(b.activeColIdx) == 0 {
		return 0
	}
	return b.activeColIdx[b.focusedCol]
}

// Navigation methods
func (b *BoardModel) MoveDown() {
	b.CollapseExpanded() // Auto-collapse on navigation (bv-i3ii)
	col := b.actualFocusedCol()
	count := len(b.columns[col])
	if count == 0 {
		return
	}
	if b.selectedRow[col] < count-1 {
		b.selectedRow[col]++
	}
}

func (b *BoardModel) MoveUp() {
	b.CollapseExpanded() // Auto-collapse on navigation (bv-i3ii)
	col := b.actualFocusedCol()
	if b.selectedRow[col] > 0 {
		b.selectedRow[col]--
	}
}

func (b *BoardModel) MoveRight() {
	b.CollapseExpanded() // Auto-collapse on navigation (bv-i3ii)
	if b.focusedCol < len(b.activeColIdx)-1 {
		b.focusedCol++
	}
}

func (b *BoardModel) MoveLeft() {
	b.CollapseExpanded() // Auto-collapse on navigation (bv-i3ii)
	if b.focusedCol > 0 {
		b.focusedCol--
	}
}

func (b *BoardModel) MoveToTop() {
	b.CollapseExpanded()
	col := b.actualFocusedCol()
	b.selectedRow[col] = 0
}

func (b *BoardModel) MoveToBottom() {
	b.CollapseExpanded()
	col := b.actualFocusedCol()
	count := len(b.columns[col])
	if count > 0 {
		b.selectedRow[col] = count - 1
	}
}

func (b *BoardModel) PageDown(visibleRows int) {
	b.CollapseExpanded()
	col := b.actualFocusedCol()
	count := len(b.columns[col])
	if count == 0 {
		return
	}
	step := max(1, visibleRows/2)
	newRow := b.selectedRow[col] + step
	if newRow >= count {
		newRow = count - 1
	}
	b.selectedRow[col] = newRow
}

func (b *BoardModel) PageUp(visibleRows int) {
	b.CollapseExpanded()
	col := b.actualFocusedCol()
	step := max(1, visibleRows/2)
	newRow := b.selectedRow[col] - step
	if newRow < 0 {
		newRow = 0
	}
	b.selectedRow[col] = newRow
}

// ═══════════════════════════════════════════════════════════════════════════
// Enhanced Navigation (bv-yg39)
// ═══════════════════════════════════════════════════════════════════════════

// JumpToColumn jumps directly to a specific column (1-4 maps to 0-3)
func (b *BoardModel) JumpToColumn(colIdx int) {
	if colIdx < 0 || colIdx > 3 {
		return
	}
	b.CollapseExpanded()
	for i, activeCol := range b.activeColIdx {
		if activeCol == colIdx {
			b.focusedCol = i
			return
		}
	}
	// Column is empty - find nearest active column
	bestIdx := 0
	bestDist := 100
	for i, activeCol := range b.activeColIdx {
		dist := activeCol - colIdx
		if dist < 0 {
			dist = -dist
		}
		if dist < bestDist {
			bestDist = dist
			bestIdx = i
		}
	}
	b.focusedCol = bestIdx
}

// JumpToFirstColumn jumps to the first non-empty column (H key)
func (b *BoardModel) JumpToFirstColumn() {
	if len(b.activeColIdx) > 0 && b.focusedCol != 0 {
		b.CollapseExpanded()
		b.focusedCol = 0
	}
}

// JumpToLastColumn jumps to the last non-empty column (L key)
func (b *BoardModel) JumpToLastColumn() {
	if len(b.activeColIdx) > 0 {
		lastIdx := len(b.activeColIdx) - 1
		if b.focusedCol != lastIdx {
			b.CollapseExpanded()
			b.focusedCol = lastIdx
		}
	}
}

// ClearWaitingForG clears the gg combo state
func (b *BoardModel) ClearWaitingForG() { b.waitingForG = false }

// SetWaitingForG sets the gg combo state
func (b *BoardModel) SetWaitingForG() { b.waitingForG = true }

// IsWaitingForG returns whether we're waiting for second g
func (b *BoardModel) IsWaitingForG() bool { return b.waitingForG }

// ═══════════════════════════════════════════════════════════════════════════
// Search functionality (bv-yg39)
// ═══════════════════════════════════════════════════════════════════════════

// IsSearchMode returns whether search mode is active
func (b *BoardModel) IsSearchMode() bool { return b.searchMode }

// StartSearch enters search mode
func (b *BoardModel) StartSearch() {
	b.searchMode = true
	b.searchQuery = ""
	b.searchMatches = nil
	b.searchCursor = 0
}

// CancelSearch exits search mode and clears results
func (b *BoardModel) CancelSearch() {
	b.searchMode = false
	b.searchQuery = ""
	b.searchMatches = nil
	b.searchCursor = 0
	if b.expandedCardID != "" {
		if sel := b.SelectedIssue(); sel == nil || sel.ID != b.expandedCardID {
			b.CollapseExpanded()
		}
	}
}

// ClearSearch exits search mode and clears any active search query/matches.
func (b *BoardModel) ClearSearch() {
	b.CancelSearch()
}

// FinishSearch exits search mode but keeps results for n/N navigation
func (b *BoardModel) FinishSearch() {
	b.searchMode = false
	if b.expandedCardID != "" {
		if sel := b.SelectedIssue(); sel == nil || sel.ID != b.expandedCardID {
			b.CollapseExpanded()
		}
	}
}

// SearchQuery returns the current search query
func (b *BoardModel) SearchQuery() string { return b.searchQuery }

// GetSearchQuery returns the current search query (alias for SearchQuery).
func (b *BoardModel) GetSearchQuery() string { return b.searchQuery }

// SearchMatchCount returns the number of matches
func (b *BoardModel) SearchMatchCount() int { return len(b.searchMatches) }

// SearchCursorPos returns current match position (1-indexed for display)
func (b *BoardModel) SearchCursorPos() int {
	if len(b.searchMatches) == 0 {
		return 0
	}
	return b.searchCursor + 1
}

// AppendSearchChar adds a character to the search query, normalizing
// newline/tab paste sequences to single spaces and ignoring control runes.
func (b *BoardModel) AppendSearchChar(ch rune) {
	if ch == '\r' || ch == '\n' || ch == '\t' {
		if b.searchQuery == "" || strings.HasSuffix(b.searchQuery, " ") {
			return
		}
		ch = ' '
	} else if unicode.IsControl(ch) {
		return
	}
	b.searchQuery += string(ch)
	b.updateSearchMatches()
}

// BackspaceSearch removes the last character from search query
func (b *BoardModel) BackspaceSearch() {
	if len(b.searchQuery) > 0 {
		runes := []rune(b.searchQuery)
		b.searchQuery = string(runes[:len(runes)-1])
		b.updateSearchMatches()
	}
}

// updateSearchMatches finds all cards matching the search query
func (b *BoardModel) updateSearchMatches() {
	b.searchMatches = nil
	b.searchCursor = 0
	if b.searchQuery == "" {
		return
	}
	query := strings.ToLower(b.searchQuery)
	for colIdx, issues := range b.columns {
		for rowIdx, issue := range issues {
			idLower := strings.ToLower(issue.ID)
			titleLower := strings.ToLower(issue.Title)
			if strings.Contains(idLower, query) || strings.Contains(titleLower, query) {
				b.searchMatches = append(b.searchMatches, searchMatch{col: colIdx, row: rowIdx, issueID: issue.ID})
			}
		}
	}
	if len(b.searchMatches) > 0 {
		b.jumpToMatch(0)
	}
}

// jumpToMatch navigates to a specific match
func (b *BoardModel) jumpToMatch(idx int) {
	if idx < 0 || idx >= len(b.searchMatches) {
		return
	}
	b.searchCursor = idx
	match := b.searchMatches[idx]
	if !b.searchMode && b.expandedCardID != "" && b.expandedCardID != match.issueID {
		b.CollapseExpanded()
	}
	for i, activeCol := range b.activeColIdx {
		if activeCol == match.col {
			b.focusedCol = i
			break
		}
	}
	b.selectedRow[match.col] = match.row
}

// NextMatch jumps to the next search match (n key)
func (b *BoardModel) NextMatch() {
	if len(b.searchMatches) == 0 {
		return
	}
	b.jumpToMatch((b.searchCursor + 1) % len(b.searchMatches))
}

// PrevMatch jumps to the previous search match (N key)
func (b *BoardModel) PrevMatch() {
	if len(b.searchMatches) == 0 {
		return
	}
	prevIdx := b.searchCursor - 1
	if prevIdx < 0 {
		prevIdx = len(b.searchMatches) - 1
	}
	b.jumpToMatch(prevIdx)
}

// IsMatchHighlighted returns true if position is current search match
func (b *BoardModel) IsMatchHighlighted(colIdx, rowIdx int) bool {
	if b.searchQuery == "" || len(b.searchMatches) == 0 {
		return false
	}
	if b.searchCursor < 0 || b.searchCursor >= len(b.searchMatches) {
		return false
	}
	match := b.searchMatches[b.searchCursor]
	return match.col == colIdx && match.row == rowIdx
}

// IsSearchMatch returns true if position matches the search query
func (b *BoardModel) IsSearchMatch(colIdx, rowIdx int) bool {
	if b.searchQuery == "" || len(b.searchMatches) == 0 {
		return false
	}
	for _, m := range b.searchMatches {
		if m.col == colIdx && m.row == rowIdx {
			return true
		}
	}
	return false
}

// Detail panel methods (bv-r6kh)

// SetSize updates the board's cached viewport dimensions for detail panel scrolling.
func (b *BoardModel) SetSize(width, height int) {
	if width <= 0 || height <= 0 {
		return
	}
	b.lastViewWidth = width
	b.lastViewHeight = height
	b.syncDetailViewportSize(width, height)
	if b.showDetail {
		b.syncDetailContent()
	}
}

func (b *BoardModel) syncDetailViewportSize(width, height int) {
	if width <= 120 || height <= 0 {
		return
	}
	detailWidth := width * 35 / 100
	if detailWidth < 40 {
		detailWidth = 40
	}
	if detailWidth > 80 {
		detailWidth = 80
	}
	vpWidth := max(detailWidth-4, 20)
	vpHeight := max((height-2)-6, 5)
	b.detailVP.Width = vpWidth
	b.detailVP.Height = vpHeight
	wantDark := boardDarkMode(b.theme)
	if b.mdRenderer == nil || b.mdRenderer.IsDarkMode() != wantDark {
		b.mdRenderer = NewMarkdownRendererWithTheme(vpWidth, b.theme)
		b.mdRenderer.isDark = wantDark
		b.mdRenderer.SetWidthWithTheme(vpWidth, b.theme)
		b.lastDetailWidth = 0
	} else if b.mdRenderer.width != vpWidth {
		b.mdRenderer.SetWidthWithTheme(vpWidth, b.theme)
		b.lastDetailWidth = 0
	}
}

// ToggleDetail toggles the detail panel visibility
func (b *BoardModel) ToggleDetail() {
	b.showDetail = !b.showDetail
	if b.showDetail {
		if b.lastViewWidth > 0 && b.lastViewHeight > 0 {
			b.syncDetailViewportSize(b.lastViewWidth, b.lastViewHeight)
		}
		b.syncDetailContent()
	}
}

// ShowDetail shows the detail panel
func (b *BoardModel) ShowDetail() {
	b.showDetail = true
	if b.lastViewWidth > 0 && b.lastViewHeight > 0 {
		b.syncDetailViewportSize(b.lastViewWidth, b.lastViewHeight)
	}
	b.syncDetailContent()
}

// HideDetail hides the detail panel
func (b *BoardModel) HideDetail() {
	b.showDetail = false
}

// IsDetailShown returns whether detail panel is visible
func (b *BoardModel) IsDetailShown() bool {
	return b.showDetail
}

// DetailScrollDown scrolls the detail panel down
func (b *BoardModel) DetailScrollDown(lines int) {
	if b.lastViewWidth > 0 && b.lastViewHeight > 0 {
		b.syncDetailViewportSize(b.lastViewWidth, b.lastViewHeight)
	}
	b.syncDetailContent()
	b.detailVP.LineDown(lines)
}

// DetailScrollUp scrolls the detail panel up
func (b *BoardModel) DetailScrollUp(lines int) {
	if b.lastViewWidth > 0 && b.lastViewHeight > 0 {
		b.syncDetailViewportSize(b.lastViewWidth, b.lastViewHeight)
	}
	b.syncDetailContent()
	b.detailVP.LineUp(lines)
}

// SelectedIssue returns the currently selected issue, or nil if none
func (b *BoardModel) SelectedIssue() *model.Issue {
	col := b.actualFocusedCol()
	cols := b.columns[col]
	row := b.selectedRow[col]
	if len(cols) > 0 && row < len(cols) {
		return &cols[row]
	}
	return nil
}

// SelectIssueByID attempts to focus and select the given issue ID on the board.
// Returns true if the issue was found in the current board columns.
func (b *BoardModel) SelectIssueByID(id string) bool {
	if id == "" {
		return false
	}

	// Search all columns; if found, set both focused column and selected row.
	for col := 0; col < 4; col++ {
		for row := range b.columns[col] {
			if b.columns[col][row].ID != id {
				continue
			}

			// Focus the matching column (focusedCol is an index into activeColIdx).
			for i, colIdx := range b.activeColIdx {
				if colIdx == col {
					b.focusedCol = i
					break
				}
			}
			b.selectedRow[col] = row
			return true
		}
	}

	return false
}

// ColumnCount returns the number of issues in a column
func (b *BoardModel) ColumnCount(col int) int {
	if col >= 0 && col < 4 {
		return len(b.columns[col])
	}
	return 0
}

// TotalCount returns the total number of issues across all columns
func (b *BoardModel) TotalCount() int {
	total := 0
	for i := 0; i < 4; i++ {
		total += len(b.columns[i])
	}
	return total
}

// ═══════════════════════════════════════════════════════════════════════════
// Inline card expansion (bv-i3ii)
// ═══════════════════════════════════════════════════════════════════════════

// ToggleExpand toggles inline expansion for the selected card
// If a different card is expanded, it collapses that and expands the new one
func (b *BoardModel) ToggleExpand() {
	selected := b.SelectedIssue()
	if selected == nil {
		return
	}
	if b.expandedCardID == selected.ID {
		// Collapse if already expanded
		b.expandedCardID = ""
	} else {
		// Expand selected card (auto-collapses previous)
		b.expandedCardID = selected.ID
	}
}

// CollapseExpanded collapses any currently expanded card
func (b *BoardModel) CollapseExpanded() {
	b.expandedCardID = ""
}

// IsCardExpanded returns true if the specified card is currently expanded
func (b *BoardModel) IsCardExpanded(id string) bool {
	return b.expandedCardID != "" && b.expandedCardID == id
}

// GetExpandedID returns the ID of the currently expanded card (empty if none)
func (b *BoardModel) GetExpandedID() string {
	return b.expandedCardID
}

// HasExpandedCard returns true if any card is currently expanded
func (b *BoardModel) HasExpandedCard() bool {
	return b.expandedCardID != ""
}

// View renders the Kanban board with adaptive columns
func (b BoardModel) View(width, height int) string {
	t := b.theme

	// Calculate how many columns we're showing
	numCols := len(b.activeColIdx)
	if numCols == 0 {
		return t.Renderer.NewStyle().
			Width(width).
			Height(height).
			Align(lipgloss.Center, lipgloss.Center).
			Foreground(t.Secondary).
			Render("No issues to display")
	}

	// Calculate board width vs detail panel width (bv-r6kh)
	// Detail panel takes ~35% of width when shown, min 40 chars.
	// The detail panel's lipgloss Width() sets content width; its
	// RoundedBorder() adds 2 characters (left + right) outside that,
	// so the total rendered detail width = detailWidth + 2.
	// We must account for this border overhead when splitting space
	// to prevent the combined layout from exceeding terminal width
	// and corrupting box-drawing characters (#116).
	boardWidth := width
	detailWidth := 0
	detailBorderOverhead := 2 // left + right border on detail panel
	if b.showDetail && width > 120 {
		detailWidth = width * 35 / 100
		if detailWidth < 40 {
			detailWidth = 40
		}
		if detailWidth > 80 {
			detailWidth = 80
		}
		boardWidth = width - detailWidth - detailBorderOverhead - 1 // 1 char gap + panel border
	}

	// Calculate column widths - distribute space evenly.
	// Each column is rendered with Border(RoundedBorder()) which adds 2
	// characters horizontally (left + right border). Lipgloss Width()
	// sets the content+padding width; the border is drawn outside that.
	// So each column's total rendered width = baseWidth + 2.
	// JoinHorizontal places columns edge-to-edge (no extra gap); the
	// adjacent borders of neighbouring columns provide visual separation.
	//
	// Total rendered width = numCols * (baseWidth + 2)
	// This must fit within boardWidth, so:
	//   baseWidth = (boardWidth / numCols) - 2
	//
	// We prefer a minimum of 28 for readability but will shrink below
	// that if the terminal is too narrow, with an absolute floor of 4.
	borderOverhead := 2 // left + right border character
	baseWidth := (boardWidth / numCols) - borderOverhead
	if baseWidth < 12 {
		baseWidth = 12
	}
	// Verify total does not exceed boardWidth; shrink further if needed.
	// Allow shrinking below the 12-char floor when the terminal is too
	// narrow for that many columns (absolute floor of 4 for content).
	for numCols*(baseWidth+borderOverhead) > boardWidth && baseWidth > 4 {
		baseWidth--
	}

	colHeight := height - 6 // Account for column header + title bar (bv-tf6j)
	if colHeight < 8 {
		colHeight = 8
	}

	// Get dynamic column headers based on swimlane mode (bv-wjs0)
	columnTitles, columnEmoji := b.getColumnHeaders()

	// Column colors - use appropriate colors based on mode
	var columnColors []lipgloss.AdaptiveColor
	switch b.swimLaneMode {
	case SwimByPriority:
		// P0 red, P1 orange, P2 blue, P3+ gray
		columnColors = []lipgloss.AdaptiveColor{
			{Light: "#c62828", Dark: "#ef5350"}, // Critical - red
			{Light: "#f57c00", Dark: "#ffb74d"}, // High - orange
			{Light: "#1565c0", Dark: "#64b5f6"}, // Medium - blue
			{Light: "#616161", Dark: "#9e9e9e"}, // Other - gray
		}
	case SwimByType:
		// Bug red, Feature green, Task blue, Epic purple
		columnColors = []lipgloss.AdaptiveColor{
			{Light: "#c62828", Dark: "#ef5350"}, // Bug - red
			{Light: "#2e7d32", Dark: "#81c784"}, // Feature - green
			{Light: "#1565c0", Dark: "#64b5f6"}, // Task - blue
			{Light: "#7b1fa2", Dark: "#ce93d8"}, // Epic - purple
		}
	default: // SwimByStatus
		columnColors = []lipgloss.AdaptiveColor{t.Open, t.InProgress, t.Blocked, t.Closed}
	}

	var renderedCols []string

	for i, colIdx := range b.activeColIdx {
		isFocused := b.focusedCol == i
		issues := b.columns[colIdx]
		issueCount := len(issues)

		// Compute column statistics (bv-nl8a)
		stats := b.computeColumnStats(issues)

		// Build header text with adaptive stats based on terminal width (bv-nl8a)
		// - Narrow (<100): Just count
		// - Medium (100-140): Count + P0/P1 counts
		// - Wide (>140): Full stats including oldest age
		var headerText string
		baseHeader := fmt.Sprintf("%s %s (%d)", columnEmoji[colIdx], columnTitles[colIdx], issueCount)

		if width < 100 {
			// Narrow: just the base header
			headerText = baseHeader
		} else if width < 140 {
			// Medium: add P0/P1 indicators if any exist
			var indicators []string
			if stats.P0Count > 0 {
				indicators = append(indicators, fmt.Sprintf("%d🔴", stats.P0Count))
			}
			if stats.P1Count > 0 {
				indicators = append(indicators, fmt.Sprintf("%d🟡", stats.P1Count))
			}
			if len(indicators) > 0 {
				headerText = baseHeader + " " + strings.Join(indicators, " ")
			} else {
				headerText = baseHeader
			}
		} else {
			// Wide: full stats including oldest age
			var indicators []string
			if stats.P0Count > 0 {
				indicators = append(indicators, fmt.Sprintf("%d🔴", stats.P0Count))
			}
			if stats.P1Count > 0 {
				indicators = append(indicators, fmt.Sprintf("%d🟡", stats.P1Count))
			}
			// Show blocked count in In Progress column (colIdx == ColInProgress when in status mode)
			if b.swimLaneMode == SwimByStatus && colIdx == ColInProgress && stats.BlockedCount > 0 {
				indicators = append(indicators, fmt.Sprintf("⚠️%d", stats.BlockedCount))
			}
			// Show oldest age with color indicator
			if stats.OldestAge > 0 && issueCount > 0 {
				ageStr := formatOldestAge(stats.OldestAge)
				indicators = append(indicators, fmt.Sprintf("⏱%s", ageStr))
			}
			if len(indicators) > 0 {
				headerText = baseHeader + " " + strings.Join(indicators, " ")
			} else {
				headerText = baseHeader
			}
		}

		headerStyle := t.Renderer.NewStyle().
			Width(baseWidth+borderOverhead). // Match total column width (content + border)
			Align(lipgloss.Center).
			Bold(true).
			Padding(0, 1)

		if isFocused {
			headerStyle = headerStyle.
				Background(columnColors[colIdx]).
				Foreground(lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#1a1a1a"})
		} else {
			headerStyle = headerStyle.
				Background(lipgloss.AdaptiveColor{Light: "#E0E0E0", Dark: "#2a2a2a"}).
				Foreground(columnColors[colIdx])
		}

		// Keep the header on one line: a header wider than the column
		// would wrap and push the column (and the footer) down.
		header := headerStyle.Render(ansi.Truncate(headerText, max(baseWidth, 1), "…"))

		// Calculate visible rows (bv-1daf: 3 content lines)
		// Card height breakdown:
		// - 3 content lines (line1: meta, line2: title, line3: deps/labels)
		// - 2 border lines (RoundedBorder adds top + bottom)
		// - 1 margin line (MarginBottom(1))
		// Total: 6 lines per card
		cardHeight := 6
		visibleCards := (colHeight - 1) / cardHeight
		if visibleCards < 1 {
			visibleCards = 1
		}

		sel := b.selectedRow[colIdx]
		if sel >= issueCount && issueCount > 0 {
			sel = issueCount - 1
		}

		// Card width = baseWidth - 4 to fit inside column padding (2) and
		// leave room for the card's own border (2). Clamp to minimum of 6.
		cardWidth := baseWidth - 4
		if cardWidth < 6 {
			cardWidth = 6
		}

		var cards []string
		start := 0
		end := issueCount
		if isFocused && issueCount > 0 && sel >= 0 && sel < issueCount && b.IsCardExpanded(issues[sel].ID) {
			// Anchor around the expanded card's true line height so collapsed cards
			// above sel never push the expanded body below fitBlock(..., colHeight).
			budget := colHeight
			if issueCount > 1 {
				budget = max(1, colHeight-1)
			}
			selCard := b.renderExpandedCard(issues[sel], cardWidth, colIdx, sel, budget)
			usedLines := lipgloss.Height(selCard)
			start = sel
			for r := sel - 1; r >= 0 && usedLines+cardHeight <= budget; r-- {
				start = r
				usedLines += cardHeight
			}
			end = sel + 1
			for r := sel + 1; r < issueCount && usedLines+cardHeight <= budget; r++ {
				end = r + 1
				usedLines += cardHeight
			}
			for rowIdx := start; rowIdx < end; rowIdx++ {
				if rowIdx == sel {
					cards = append(cards, selCard)
				} else {
					cards = append(cards, b.renderCard(issues[rowIdx], cardWidth, isFocused && rowIdx == sel, colIdx, rowIdx))
				}
			}
		} else {
			// Simple scrolling: keep selected card visible
			if sel >= visibleCards {
				start = sel - visibleCards + 1
			}
			end = start + visibleCards
			if end > issueCount {
				end = issueCount
			}
			for rowIdx := start; rowIdx < end; rowIdx++ {
				issue := issues[rowIdx]
				isSelected := isFocused && rowIdx == sel
				cards = append(cards, b.renderCard(issue, cardWidth, isSelected, colIdx, rowIdx))
			}
		}

		// Empty column placeholder
		if issueCount == 0 {
			emptyStyle := t.Renderer.NewStyle().
				Width(cardWidth).
				Height(colHeight-2).
				Align(lipgloss.Center, lipgloss.Center).
				Foreground(t.Secondary).
				Italic(true)
			cards = append(cards, emptyStyle.Render("(empty)"))
		}

		// Scroll indicator
		if issueCount > 0 && (end-start < issueCount || issueCount > visibleCards) {
			scrollInfo := fmt.Sprintf("↕ %d/%d", sel+1, issueCount)
			scrollStyle := t.Renderer.NewStyle().
				Width(cardWidth).
				Align(lipgloss.Center).
				Foreground(t.Secondary).
				Italic(true)
			cards = append(cards, scrollStyle.Render(scrollInfo))
		}

		// Column content, clipped to the column box. Cards are sized to
		// fit, but an expanded card can be taller than the 6 rows the
		// scrolling assumes; without the clip the column would grow past
		// the terminal and push the footer off-screen.
		content := fitBlock(lipgloss.JoinVertical(lipgloss.Left, cards...), max(baseWidth-2, 1), colHeight)

		// Column container
		colStyle := t.Renderer.NewStyle().
			Width(baseWidth).
			Height(colHeight).
			Padding(0, 1).
			Border(lipgloss.RoundedBorder())

		if isFocused {
			colStyle = colStyle.BorderForeground(columnColors[colIdx])
		} else {
			colStyle = colStyle.BorderForeground(t.Secondary)
		}

		column := lipgloss.JoinVertical(lipgloss.Center, header, colStyle.Render(content))
		renderedCols = append(renderedCols, column)
	}

	// Join columns edge-to-edge (adjacent borders provide visual separation)
	columnsView := lipgloss.JoinHorizontal(lipgloss.Top, renderedCols...)

	// The actual rendered width of all columns combined. Use this for
	// the title bar so it aligns exactly with the column borders below
	// it, preventing box-drawing misalignment when the detail panel is
	// visible (#116). Integer division in baseWidth can leave a
	// remainder that would cause the title bar (set to boardWidth) to
	// be wider than the columns.
	actualColumnsWidth := numCols * (baseWidth + borderOverhead)

	// Build title bar with swimlane mode and hidden column indicator (bv-tf6j)
	titleBar := b.renderTitleBar(actualColumnsWidth, t)

	// Combine title bar and columns
	boardView := lipgloss.JoinVertical(lipgloss.Left, titleBar, columnsView)

	// Add detail panel if shown (bv-r6kh)
	if detailWidth > 0 {
		detailPanel := b.renderDetailPanel(detailWidth, height-2)
		return lipgloss.JoinHorizontal(lipgloss.Top, boardView, detailPanel)
	}

	return boardView
}

// renderTitleBar creates the board title bar with swimlane mode, hidden column count,
// and active search query/match indicator (bv-tf6j, bv-yg39).
func (b BoardModel) renderTitleBar(width int, t Theme) string {
	// Build title: "BOARD [by: Status]" or "BOARD [by: Priority] [+2 hidden]"
	modeName := b.GetSwimLaneModeName()
	title := fmt.Sprintf("BOARD [by: %s]", modeName)

	// Add hidden column indicator if columns are hidden
	hiddenCount := b.HiddenColumnCount()
	if hiddenCount > 0 {
		title = fmt.Sprintf("%s [+%d hidden]", title, hiddenCount)
	}

	if b.searchMode || b.searchQuery != "" {
		var searchInfo string
		switch {
		case b.searchMode && b.searchQuery == "":
			searchInfo = "🔍 /_ — Enter done, Esc cancel"
		case len(b.searchMatches) > 0 && b.searchMode:
			searchInfo = fmt.Sprintf("🔍 %q (%d/%d) — Enter done, Esc cancel", b.searchQuery, b.SearchCursorPos(), len(b.searchMatches))
		case len(b.searchMatches) > 0:
			searchInfo = fmt.Sprintf("🔍 %q (%d/%d) — n/N next/prev, Esc clear", b.searchQuery, b.SearchCursorPos(), len(b.searchMatches))
		default:
			searchInfo = fmt.Sprintf("🔍 %q (0 matches) — Esc clear", b.searchQuery)
		}
		title = title + "  " + searchInfo
	}
	if b.HasWhatIfBatch() {
		var batchInfo string
		if res := b.whatIfBatchResult; res != nil {
			extra := ""
			if res.SynergyUnblocks > 0 {
				extra += fmt.Sprintf(" ★%d syn", res.SynergyUnblocks)
			}
			if res.Delta.ParallelizationGain != nil {
				extra += fmt.Sprintf(" Δ‖%+d", *res.Delta.ParallelizationGain)
			}
			batchInfo = fmt.Sprintf("⚡ Batch(%d): +%d dir/+%d tot%s • Esc clear",
				len(b.whatIfBatchIDs), res.Delta.DirectUnblocks, res.Delta.TransitiveUnblocks, extra)
		} else {
			batchInfo = fmt.Sprintf("⚡ Batch(%d) • W toggle • Esc clear", len(b.whatIfBatchIDs))
		}
		title = title + "  " + batchInfo
	}
	if width > 4 {
		title = truncateRunesHelper(title, width-2, "…")
	}

	// Style the title bar
	titleStyle := t.Renderer.NewStyle().
		Width(width).
		Align(lipgloss.Center).
		Foreground(t.Primary).
		Bold(true).
		Padding(0, 0, 1, 0) // Bottom padding

	return titleStyle.Render(title)
}

// getAgeColor returns a color based on issue age (bv-1daf)
// green (<7d), yellow (7-30d), red (>30d stale)
func getAgeColor(t time.Time) lipgloss.TerminalColor {
	return getAgeColorAt(t, time.Now())
}

func getAgeColorAt(t, now time.Time) lipgloss.TerminalColor {
	if t.IsZero() {
		return ColorMuted
	}
	if now.IsZero() {
		now = time.Now()
	}
	days := int(now.Sub(t).Hours() / 24)
	switch {
	case days < 7:
		return lipgloss.AdaptiveColor{Light: "#2e7d32", Dark: "#81c784"} // green
	case days < 30:
		return lipgloss.AdaptiveColor{Light: "#f57c00", Dark: "#ffb74d"} // yellow/orange
	default:
		return lipgloss.AdaptiveColor{Light: "#c62828", Dark: "#e57373"} // red
	}
}

// formatPriority returns priority as P0/P1/P2/P3/P4 (bv-1daf)
func formatPriority(p int) string {
	if p < 0 {
		p = 0
	}
	if p > 4 {
		p = 4
	}
	return fmt.Sprintf("P%d", p)
}

// renderCard creates a visually rich card for an issue (bv-1daf: 4-line format)
func (b BoardModel) renderCard(issue model.Issue, width int, selected bool, colIdx, rowIdx int) string {
	t := b.theme

	// ══════════════════════════════════════════════════════════════════════════
	// DETERMINE BLOCKING STATUS for color coding (bv-kklp)
	// ══════════════════════════════════════════════════════════════════════════
	activeBlockers := b.activeBlockingDeps(issue)
	hasBlockingDeps := len(activeBlockers) > 0
	blocksOthers := len(b.blocksIndex[issue.ID]) > 0
	statusBadge := customOpenColumnBadgeAt(issue, b.effectiveNow())

	// ══════════════════════════════════════════════════════════════════════════
	// SEARCH MATCH HIGHLIGHTING (bv-yg39)
	// ══════════════════════════════════════════════════════════════════════════
	isCurrentMatch := b.IsMatchHighlighted(colIdx, rowIdx) // Current search cursor position
	isAnyMatch := b.IsSearchMatch(colIdx, rowIdx)          // Any match in search results

	// ══════════════════════════════════════════════════════════════════════════
	// CARD STYLING - Fixed 4-line height (bv-1daf) with blocking colors (bv-kklp)
	// ══════════════════════════════════════════════════════════════════════════
	cardStyle := t.Renderer.NewStyle().
		Width(width).
		Padding(0, 1).
		MarginBottom(1)

	// Border color based on blocking status (bv-kklp):
	// - Red: Blocked (has unresolved blocking dependencies)
	// - Yellow/Orange: High-impact (blocks open others)
	// - Green: Ready to work (claimable open work)
	// - Default: Normal border
	// Search matches override border color (bv-yg39)
	var borderColor lipgloss.TerminalColor
	if selected {
		borderColor = t.Primary // Selected always uses primary
	} else if isCurrentMatch {
		borderColor = lipgloss.AdaptiveColor{Light: "#7b1fa2", Dark: "#ce93d8"} // Purple - current search match
	} else if isAnyMatch {
		borderColor = lipgloss.AdaptiveColor{Light: "#1565c0", Dark: "#64b5f6"} // Blue - search match
	} else if hasBlockingDeps {
		borderColor = lipgloss.AdaptiveColor{Light: "#c62828", Dark: "#ef5350"} // Red - blocked
	} else if blocksOthers {
		borderColor = lipgloss.AdaptiveColor{Light: "#f57c00", Dark: "#ffb74d"} // Yellow/orange - high impact
	} else if (b.swimLaneMode != SwimByStatus || colIdx == ColOpen) && b.isCardClaimable(issue, hasBlockingDeps, statusBadge) {
		borderColor = lipgloss.AdaptiveColor{Light: "#2e7d32", Dark: "#81c784"} // Green - ready
	} else {
		borderColor = t.Border // Default border
	}

	if selected {
		cardStyle = cardStyle.
			Background(t.Highlight).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(borderColor)
	} else if isCurrentMatch {
		// Highlight current match with subtle background (bv-yg39)
		cardStyle = cardStyle.
			Background(lipgloss.AdaptiveColor{Light: "#e1bee7", Dark: "#4a148c"}).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(borderColor)
	} else {
		cardStyle = cardStyle.
			Border(lipgloss.RoundedBorder()).
			BorderForeground(borderColor)
	}

	// ══════════════════════════════════════════════════════════════════════════
	// LINE 1: Type icon + Priority (P0/P1/P2) + ID + Age with color (bv-1daf)
	// ══════════════════════════════════════════════════════════════════════════
	icon, iconColor := t.GetTypeIcon(string(issue.IssueType))

	// Priority as P0/P1/P2 text (clearer than emoji flame levels)
	prioText := formatPriority(issue.Priority)
	prioStyle := t.Renderer.NewStyle().Bold(true)
	if issue.Priority <= 1 {
		prioStyle = prioStyle.Foreground(lipgloss.AdaptiveColor{Light: "#c62828", Dark: "#ef5350"})
	} else {
		prioStyle = prioStyle.Foreground(t.Secondary)
	}

	// Truncate ID for narrow cards - reserve space for age indicator
	maxIDLen := width - 14 // Icon(2) + space + P#(2) + space + age(6) + spacing
	if maxIDLen < 6 {
		maxIDLen = 6
	}
	displayID := truncateRunesHelper(issue.ID, maxIDLen, "…")

	// Age indicator with color coding: green(<7d), yellow(7-30d), red(>30d)
	now := b.effectiveNow()
	ageText := FormatTimeRelAt(issue.UpdatedAt, now)
	if len(ageText) > 6 {
		ageText = truncateRunesHelper(ageText, 6, "")
	}
	ageColor := getAgeColorAt(issue.UpdatedAt, now)
	ageStyled := t.Renderer.NewStyle().Foreground(ageColor).Render(ageText)

	line1 := fmt.Sprintf("%s %s %s %s",
		t.Renderer.NewStyle().Foreground(iconColor).Render(icon),
		prioStyle.Render(prioText),
		t.Renderer.NewStyle().Bold(true).Foreground(t.Secondary).Render(displayID),
		ageStyled,
	)

	// ══════════════════════════════════════════════════════════════════════════
	// LINE 2: Title with full available width (bv-1daf)
	// ══════════════════════════════════════════════════════════════════════════
	titleWidth := width - 2
	if titleWidth < 10 {
		titleWidth = 10
	}
	truncatedTitle := truncateRunesHelper(issue.Title, titleWidth, "…")

	titleStyle := t.Renderer.NewStyle()
	if selected {
		titleStyle = titleStyle.Foreground(t.Primary).Bold(true)
	} else {
		titleStyle = titleStyle.Foreground(t.Base.GetForeground())
	}
	line2 := titleStyle.Render(truncatedTitle)

	// ══════════════════════════════════════════════════════════════════════════
	// LINE 3: Status badge + Blocked-by + Blocks count + Labels (bv-1daf)
	// No @assignee - not useful for agent workflows per spec
	// ══════════════════════════════════════════════════════════════════════════
	var meta []string

	if statusBadge != "" {
		badgeStyle := t.Renderer.NewStyle().Foreground(t.Secondary).Bold(true)
		meta = append(meta, badgeStyle.Render(statusBadge))
	}
	if b.IsInWhatIfBatch(issue.ID) {
		batchStyle := t.Renderer.NewStyle().Foreground(t.Feature).Bold(true)
		meta = append(meta, batchStyle.Render("⚡BATCH"))
	}

	// Blocked-by indicator: 🚫←bv-456 (title...) - show first active blocking dep with title (bv-kklp)
	if len(activeBlockers) > 0 {
		dep := activeBlockers[0]
		blockerID := truncateRunesHelper(dep.DependsOnID, 10, "…")
		blockedStyle := t.Renderer.NewStyle().Foreground(t.Blocked)
		blockerBadge := "🚫←" + blockerID
		if blocker, ok := b.lookupIssue(dep.DependsOnID); ok && blocker != nil {
			titleSnippet := truncateRunesHelper(blocker.Title, 12, "…")
			blockerBadge = fmt.Sprintf("🚫←%s (%s)", blockerID, titleSnippet)
		}
		if len(activeBlockers) > 1 {
			blockerBadge = fmt.Sprintf("%s +%d", blockerBadge, len(activeBlockers)-1)
		}
		meta = append(meta, blockedStyle.Render(blockerBadge))
	}

	// Blocks count: ⚡→N (this card blocks N others) - from reverse index
	if blockedIDs, ok := b.blocksIndex[issue.ID]; ok && len(blockedIDs) > 0 {
		blocksStyle := t.Renderer.NewStyle().Foreground(t.Feature)
		meta = append(meta, blocksStyle.Render(fmt.Sprintf("⚡→%d", len(blockedIDs))))
	}

	// High operational risk & [not-ready] indicators on active cards (W33-5, W40-5)
	if !isClosedLikeStatus(issue.Status) && !issue.Status.IsTombstone() && !issue.IsTemplate && !issue.Pinned && issue.Status != model.StatusPinned && !issue.Ephemeral {
		if b.readiness != nil && b.readiness.IsNotReady(issue.ID) {
			meta = append(meta, t.Renderer.NewStyle().Foreground(t.Muted).Render("[not-ready]"))
		}
		if sig, ok := b.riskByID[issue.ID]; ok && sig.CompositeRisk >= 0.50 {
			riskColor := t.InProgress
			if sig.CompositeRisk >= 0.60 {
				riskColor = t.Blocked
			}
			riskStyle := t.Renderer.NewStyle().Foreground(riskColor).Bold(true)
			meta = append(meta, riskStyle.Render(fmt.Sprintf("⚠%.0f%%", sig.CompositeRisk*100)))
		}
	}

	// Labels: show 2-3 label names (no "+N" count per spec)
	if len(issue.Labels) > 0 {
		maxLabels := 3
		if len(issue.Labels) < maxLabels {
			maxLabels = len(issue.Labels)
		}
		var labelParts []string
		for i := 0; i < maxLabels; i++ {
			labelParts = append(labelParts, truncateRunesHelper(issue.Labels[i], 8, ""))
		}
		labelText := strings.Join(labelParts, ",")
		labelStyle := t.Renderer.NewStyle().Foreground(t.InProgress)
		meta = append(meta, labelStyle.Render(labelText))
	}

	line3 := ""
	if len(meta) > 0 {
		line3 = strings.Join(meta, " ")
	}

	// Render card with 3 content lines (line4 removed to eliminate extra
	// vertical gap). Each line is cut to the card's inner width: a wider line
	// (long labels, a blocker badge) would wrap, making the card taller than
	// the 6 rows the column's scrolling reserves for it.
	inner := max(width-2, 1)
	return cardStyle.Render(lipgloss.JoinVertical(lipgloss.Left,
		ansi.Truncate(line1, inner, "…"),
		ansi.Truncate(line2, inner, "…"),
		ansi.Truncate(line3, inner, "…")))
}

// renderExpandedCard creates an expanded inline view of a card (bv-i3ii)
// Shows full description, dependencies with titles, and all labels
// Note: colIdx, rowIdx kept for API consistency with renderCard but unused since
// expanded card is always the selected card (no separate search highlighting needed)
func (b BoardModel) renderExpandedCard(issue model.Issue, width int, _, _ int, maxHeight int) string {
	t := b.theme

	// ══════════════════════════════════════════════════════════════════════════
	// DETERMINE BLOCKING STATUS for color coding (same as renderCard)
	// ══════════════════════════════════════════════════════════════════════════
	activeBlockers := b.activeBlockingDeps(issue)
	hasBlockingDeps := len(activeBlockers) > 0
	blocksOthers := len(b.blocksIndex[issue.ID]) > 0
	statusBadge := customOpenColumnBadgeAt(issue, b.effectiveNow())

	// ══════════════════════════════════════════════════════════════════════════
	// CARD STYLING - Expanded card is always selected (since we expand selected)
	// ══════════════════════════════════════════════════════════════════════════
	cardStyle := t.Renderer.NewStyle().
		Width(width).
		Padding(0, 1).
		MarginBottom(1)

	// Border color based on blocking status
	var borderColor lipgloss.TerminalColor
	if hasBlockingDeps {
		borderColor = lipgloss.AdaptiveColor{Light: "#c62828", Dark: "#ef5350"} // Red - blocked
	} else if blocksOthers {
		borderColor = lipgloss.AdaptiveColor{Light: "#f57c00", Dark: "#ffb74d"} // Yellow - high impact
	} else if b.isCardClaimable(issue, hasBlockingDeps, statusBadge) {
		borderColor = lipgloss.AdaptiveColor{Light: "#2e7d32", Dark: "#81c784"} // Green - ready
	} else {
		borderColor = t.Primary // Selected uses primary
	}

	cardStyle = cardStyle.
		Background(t.Highlight).
		Border(lipgloss.DoubleBorder()). // Double border to distinguish expanded state
		BorderForeground(borderColor)

	// ══════════════════════════════════════════════════════════════════════════
	// HEADER: Type icon + Priority + ID + Expand indicator
	// ══════════════════════════════════════════════════════════════════════════
	icon, iconColor := t.GetTypeIcon(string(issue.IssueType))
	prioText := formatPriority(issue.Priority)
	prioStyle := t.Renderer.NewStyle().Bold(true)
	if issue.Priority <= 1 {
		prioStyle = prioStyle.Foreground(lipgloss.AdaptiveColor{Light: "#c62828", Dark: "#ef5350"})
	} else {
		prioStyle = prioStyle.Foreground(t.Secondary)
	}

	headerSuffix := "▼"
	if statusBadge != "" {
		headerSuffix = t.Renderer.NewStyle().Foreground(t.Secondary).Bold(true).Render(statusBadge) + " ▼"
	}
	header := fmt.Sprintf("%s %s %s %s",
		t.Renderer.NewStyle().Foreground(iconColor).Render(icon),
		prioStyle.Render(prioText),
		t.Renderer.NewStyle().Bold(true).Foreground(t.Primary).Render(issue.ID),
		headerSuffix,
	)

	// ══════════════════════════════════════════════════════════════════════════
	// TITLE: Full title (not truncated)
	// ══════════════════════════════════════════════════════════════════════════
	titleStyle := t.Renderer.NewStyle().Foreground(t.Primary).Bold(true)
	title := titleStyle.Render(issue.Title)

	// ══════════════════════════════════════════════════════════════════════════
	// SEPARATOR
	// ══════════════════════════════════════════════════════════════════════════
	sepStyle := t.Renderer.NewStyle().Foreground(t.Secondary)
	separator := sepStyle.Render(strings.Repeat("─", max(width-4, 0)))

	// ══════════════════════════════════════════════════════════════════════════
	// DESCRIPTION: First ~8 lines, rendered with glamour if possible
	// ══════════════════════════════════════════════════════════════════════════
	var descLines []string
	if issue.Description != "" {
		// Limit description to ~8 lines
		lines := strings.Split(issue.Description, "\n")
		maxLines := 8
		if len(lines) > maxLines {
			lines = lines[:maxLines]
			lines = append(lines, "...")
		}
		desc := strings.Join(lines, "\n")

		// Render with dedicated card markdown renderer so card width never thrashes detail panel width
		rendered := desc
		wrapWidth := max(width-4, 16)
		mdRenderer := b.cardMdRenderer
		wantDark := boardDarkMode(t)
		if mdRenderer == nil || mdRenderer.IsDarkMode() != wantDark {
			mdRenderer = NewMarkdownRendererWithTheme(wrapWidth, t)
			mdRenderer.isDark = wantDark
			mdRenderer.SetWidthWithTheme(wrapWidth, t)
		} else if mdRenderer.width != wrapWidth {
			mdRenderer.SetWidthWithTheme(wrapWidth, t)
		}
		if md, err := mdRenderer.Render(desc); err == nil {
			rendered = strings.TrimSpace(boardStripANSIForTheme(t, md))
		}
		descLines = append(descLines, rendered)
	}

	// ══════════════════════════════════════════════════════════════════════════
	// DEPENDENCIES: Show active vs resolved blocking deps with titles
	// ══════════════════════════════════════════════════════════════════════════
	var depLines []string
	var resolvedDeps []*model.Dependency
	for _, dep := range issue.Dependencies {
		if dep != nil && dep.Type.IsBlocking() && !b.isBlockerUnsatisfied(issue.ID, dep.DependsOnID) {
			resolvedDeps = append(resolvedDeps, dep)
		}
	}
	if len(activeBlockers) > 0 {
		depLines = append(depLines, t.Renderer.NewStyle().Bold(true).Foreground(t.Blocked).Render("Blocked by:"))
		for _, dep := range activeBlockers {
			blockerText := fmt.Sprintf("  • %s (active)", dep.DependsOnID)
			if blocker, ok := b.lookupIssue(dep.DependsOnID); ok {
				blockerText = fmt.Sprintf("  • %s: %s (%s, active)", dep.DependsOnID, blocker.Title, blocker.Status)
			}
			depLines = append(depLines, t.Renderer.NewStyle().Foreground(t.Blocked).Render(blockerText))
		}
	}
	if len(resolvedDeps) > 0 {
		depLines = append(depLines, t.Renderer.NewStyle().Foreground(t.Secondary).Render("Resolved blockers:"))
		for _, dep := range resolvedDeps {
			blockerText := fmt.Sprintf("  • %s (resolved)", dep.DependsOnID)
			if blocker, ok := b.lookupIssue(dep.DependsOnID); ok {
				blockerText = fmt.Sprintf("  • %s: %s (%s, resolved)", dep.DependsOnID, blocker.Title, blocker.Status)
			}
			depLines = append(depLines, t.Renderer.NewStyle().Foreground(t.Secondary).Render(blockerText))
		}
	}

	// Show what this blocks
	if blockedIDs, ok := b.blocksIndex[issue.ID]; ok && len(blockedIDs) > 0 {
		depLines = append(depLines, t.Renderer.NewStyle().Bold(true).Foreground(t.Feature).Render("Blocks:"))
		for _, blockedID := range blockedIDs {
			blockedText := fmt.Sprintf("  • %s", blockedID)
			if blocked, ok := b.lookupIssue(blockedID); ok {
				blockedText = fmt.Sprintf("  • %s: %s", blockedID, blocked.Title)
			}
			depLines = append(depLines, t.Renderer.NewStyle().Foreground(t.Feature).Render(blockedText))
		}
	}

	// ══════════════════════════════════════════════════════════════════════════
	// LABELS: Full label list
	// ══════════════════════════════════════════════════════════════════════════
	var labelLine string
	if len(issue.Labels) > 0 {
		labelStyle := t.Renderer.NewStyle().Foreground(t.InProgress)
		labelLine = labelStyle.Render("🏷 " + strings.Join(issue.Labels, ", "))
	}

	// ══════════════════════════════════════════════════════════════════════════
	// TIMESTAMPS
	// ══════════════════════════════════════════════════════════════════════════
	now := b.effectiveNow()
	timeStyle := t.Renderer.NewStyle().Foreground(t.Secondary).Italic(true)
	timestamps := timeStyle.Render(fmt.Sprintf("Created: %s | Updated: %s",
		FormatTimeRelAt(issue.CreatedAt, now), FormatTimeRelAt(issue.UpdatedAt, now)))

	// ══════════════════════════════════════════════════════════════════════════
	// ASSEMBLE CARD
	// ══════════════════════════════════════════════════════════════════════════
	var parts []string
	parts = append(parts, header, title, separator)
	parts = append(parts, descLines...)
	if len(depLines) > 0 {
		parts = append(parts, "") // blank line
		parts = append(parts, depLines...)
	}
	if labelLine != "" {
		parts = append(parts, "") // blank line
		parts = append(parts, labelLine)
	}
	parts = append(parts, separator, timestamps)

	full := cardStyle.Render(lipgloss.JoinVertical(lipgloss.Left, parts...))
	if maxHeight <= 0 || lipgloss.Height(full) <= maxHeight {
		return full
	}

	// Compact mode for constrained 24-row column heights so wrapped descriptions,
	// dependencies, or labels never push timestamps or the bottom border below maxHeight.
	tightStyle := cardStyle.MarginBottom(0)
	innerW := max(width-2, 1)
	if maxHeight < 3 {
		return fitBlock(ansi.Truncate(header, innerW, "…"), width+2, max(maxHeight, 1))
	}
	innerBudget := maxHeight - 2 // DoubleBorder uses 2 rows (top ╔═╗ + bottom ╚═╝)

	hdrLine := ansi.Truncate(header, innerW, "…")
	sepLine := sepStyle.Render(strings.Repeat("─", max(innerW, 0)))
	tsLine := ansi.Truncate(timestamps, innerW, "…")

	titleWrapped := strings.Split(t.Renderer.NewStyle().Width(innerW).Render(title), "\n")
	maxTitleLines := 2
	if innerBudget < 8 {
		maxTitleLines = 1
	}
	if len(titleWrapped) > maxTitleLines {
		titleWrapped = append([]string(nil), titleWrapped[:maxTitleLines]...)
		titleWrapped[maxTitleLines-1] = ansi.Truncate(titleWrapped[maxTitleLines-1], max(innerW-1, 1), "") + "…"
	}
	for i := range titleWrapped {
		titleWrapped[i] = ansi.Truncate(titleWrapped[i], innerW, "…")
	}

	var descWrapped []string
	if len(descLines) > 0 {
		for _, ln := range strings.Split(descLines[0], "\n") {
			descWrapped = append(descWrapped, ansi.Truncate(strings.TrimRight(ln, " "), innerW, "…"))
		}
	}
	var depWrapped []string
	for _, dl := range depLines {
		depWrapped = append(depWrapped, ansi.Truncate(dl, innerW, "…"))
	}
	var lblSingle string
	if labelLine != "" {
		lblSingle = ansi.Truncate(labelLine, innerW, "…")
	}

	// Build prioritized compact lines within innerBudget.
	if innerBudget <= 3 {
		lines := []string{hdrLine}
		if innerBudget >= 2 && len(titleWrapped) > 0 {
			lines = append(lines, titleWrapped[0])
		}
		if innerBudget >= 3 {
			lines = append(lines, tsLine)
		}
		return tightStyle.Render(strings.Join(lines[:min(len(lines), innerBudget)], "\n"))
	}

	includeTopSep := innerBudget >= 5
	includeBottomSep := innerBudget >= 6
	fixed := 1 + len(titleWrapped) + 1 // header + title + timestamps
	if includeTopSep {
		fixed++
	}
	if includeBottomSep {
		fixed++
	}
	rem := max(0, innerBudget-fixed)

	includeLabel := false
	if lblSingle != "" && rem > 0 {
		includeLabel = true
		rem--
	}

	var keptDeps []string
	if len(depWrapped) > 0 && rem > 0 {
		descReserve := 0
		if len(descWrapped) > 0 && rem > 1 {
			descReserve = 1
		}
		depAllow := max(0, rem-descReserve)
		if len(depWrapped) <= depAllow {
			keptDeps = depWrapped
		} else if depAllow > 0 {
			keptDeps = append([]string(nil), depWrapped[:depAllow]...)
			omitted := len(depWrapped) - depAllow + 1
			keptDeps[depAllow-1] = ansi.Truncate(
				t.Renderer.NewStyle().Foreground(t.Secondary).Render(fmt.Sprintf("  • … (+%d more)", omitted)),
				innerW,
				"…",
			)
		}
		rem -= len(keptDeps)
	}

	var keptDesc []string
	if len(descWrapped) > 0 && rem > 0 {
		if len(descWrapped) <= rem {
			keptDesc = descWrapped
		} else {
			keptDesc = append([]string(nil), descWrapped[:rem]...)
			keptDesc[rem-1] = ansi.Truncate(keptDesc[rem-1], max(innerW-1, 1), "") + "…"
		}
	}

	var innerLines []string
	innerLines = append(innerLines, hdrLine)
	innerLines = append(innerLines, titleWrapped...)
	if includeTopSep {
		innerLines = append(innerLines, sepLine)
	}
	innerLines = append(innerLines, keptDesc...)
	innerLines = append(innerLines, keptDeps...)
	if includeLabel {
		innerLines = append(innerLines, lblSingle)
	}
	if includeBottomSep {
		innerLines = append(innerLines, sepLine)
	}
	innerLines = append(innerLines, tsLine)
	if len(innerLines) > innerBudget {
		innerLines = innerLines[:innerBudget]
	}
	return tightStyle.Render(strings.Join(innerLines, "\n"))
}

// syncDetailContent populates detailVP for the currently selected issue when the
// selection has changed, preserving scroll offset across width/theme refreshes when unchanged.
func (b *BoardModel) syncDetailContent() {
	t := b.theme
	prevID := b.lastDetailID
	prevYOffset := b.detailVP.YOffset
	curWidth := max(b.detailVP.Width, 20)
	wantDark := boardDarkMode(t)
	phase2Ready := b.analysis != nil && b.analysis.IsPhase2Ready()
	issue := b.SelectedIssue()
	if issue == nil {
		if prevID == "_none_" && b.lastDetailWidth == curWidth && b.lastDetailDark == wantDark {
			return
		}
		b.lastDetailID = "_none_"
		b.lastDetailWidth = curWidth
		b.lastDetailDark = wantDark
		var rendered string
		if b.detailCache != nil && b.detailCache.issueID == "_none_" && b.detailCache.width == curWidth && b.detailCache.darkMode == wantDark {
			rendered = b.detailCache.rendered
		} else {
			helpText := "## No Selection\n\nNavigate to a card with **h/l** and **j/k** to see details here.\n\nPress **Tab** to hide this panel."
			rendered = helpText
			if b.mdRenderer != nil {
				if md, err := b.mdRenderer.Render(helpText); err == nil {
					rendered = boardStripANSIForTheme(t, md)
				}
			}
			if b.detailCache != nil {
				b.detailCache.issueID = "_none_"
				b.detailCache.width = curWidth
				b.detailCache.darkMode = wantDark
				b.detailCache.rendered = rendered
				b.detailCache.renders++
			}
		}
		b.detailVP.SetContent(rendered)
		if prevID != "_none_" {
			b.detailVP.GotoTop()
		} else {
			maxY := max(0, b.detailVP.TotalLineCount()-b.detailVP.Height)
			b.detailVP.SetYOffset(min(prevYOffset, maxY))
		}
		return
	}

	if prevID == issue.ID && b.lastDetailWidth == curWidth &&
		b.lastDetailDark == wantDark && b.lastDetailPhase2 == phase2Ready {
		return
	}
	b.lastDetailID = issue.ID
	b.lastDetailWidth = curWidth
	b.lastDetailDark = wantDark
	b.lastDetailPhase2 = phase2Ready

	if b.detailCache != nil && b.detailCache.issueID == issue.ID && b.detailCache.width == curWidth &&
		b.detailCache.darkMode == wantDark && b.detailCache.phase2Ready == phase2Ready {
		b.detailVP.SetContent(b.detailCache.rendered)
		if prevID != issue.ID {
			b.detailVP.GotoTop()
		} else {
			maxY := max(0, b.detailVP.TotalLineCount()-b.detailVP.Height)
			b.detailVP.SetYOffset(min(prevYOffset, maxY))
		}
		return
	}

	var content strings.Builder

	// Header with ID and type
	icon, _ := t.GetTypeIcon(string(issue.IssueType))
	content.WriteString(fmt.Sprintf("## %s %s\n\n", icon, issue.ID))

	// Title
	content.WriteString(fmt.Sprintf("**%s**\n\n", issue.Title))

	// Status and Priority
	statusIcon := GetStatusIcon(string(issue.Status))
	prioIcon := GetPriorityIcon(issue.Priority)
	content.WriteString(fmt.Sprintf("%s %s  %s P%d\n\n",
		statusIcon, issue.Status, prioIcon, issue.Priority))

	// Metadata section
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
	if strings.TrimSpace(issue.CloseReason) != "" {
		content.WriteString(fmt.Sprintf("**Close Reason:** %s\n\n", strings.TrimSpace(issue.CloseReason)))
	}

	if len(issue.Labels) > 0 {
		content.WriteString(fmt.Sprintf("**Labels:** %s\n\n", strings.Join(issue.Labels, ", ")))
	}

	isActive := !isClosedLikeStatus(issue.Status)
	if isActive && !issue.IsTemplate && !issue.Pinned && issue.Status != model.StatusPinned && b.etaCtx != nil {
		eta := b.etaCtx.EstimateForIssue(*issue, 1)
		if eta.EstimatedDays > 0 && !eta.ETADate.IsZero() {
			content.WriteString(fmt.Sprintf("**ETA Forecast:** ~%.1fd (est. %s, %.0f%% conf)\n\n",
				eta.EstimatedDays, eta.ETADate.UTC().Format("2006-01-02"), eta.Confidence*100))
		}
	}

	if isActive && b.analysis != nil {
		var metricParts []string
		if pr := b.analysis.GetPageRankScore(issue.ID); pr > 0 {
			metricParts = append(metricParts, fmt.Sprintf("PR %.3f", pr))
		}
		if kcore := b.analysis.ActiveCoreNumber()[issue.ID]; kcore > 0 {
			metricParts = append(metricParts, fmt.Sprintf("K-Core k=%d", kcore))
		}
		if len(b.analysis.Cycles()) == 0 {
			if slackMap := b.analysis.ActiveSlack(); slackMap != nil {
				if slack, ok := slackMap[issue.ID]; ok {
					if slack == 0 {
						metricParts = append(metricParts, "Slack 0 (Crit)")
					} else {
						metricParts = append(metricParts, fmt.Sprintf("Slack %.0f", slack))
					}
				}
			}
		}
		if slices.Contains(b.analysis.ActiveArticulationPoints(), issue.ID) {
			metricParts = append(metricParts, "🔗 Cut Vertex")
		}
		if len(metricParts) > 0 {
			content.WriteString(fmt.Sprintf("**Graph:** %s\n\n", strings.Join(metricParts, " • ")))
		}
	}

	// Operational Risk, Readiness & Priority Alignment (suppressed on closed/tombstone/template/pinned/ephemeral issues, W33-5, W40-5)
	if isActive && !issue.Status.IsTombstone() && !issue.IsTemplate && !issue.Pinned && issue.Status != model.StatusPinned && !issue.Ephemeral {
		if b.readiness != nil && b.readiness.IsNotReady(issue.ID) {
			content.WriteString("**Readiness:** [not-ready] _(withheld by `BV_ROBOT_NOT_READY_LABELS`)_\n\n")
		}
		if sig, ok := b.riskByID[issue.ID]; ok && sig.CompositeRisk >= 0.35 {
			riskIcon := "🟡"
			if sig.CompositeRisk >= 0.60 {
				riskIcon = "🔴"
			}
			expl := strings.TrimSpace(sig.Explanation)
			if expl != "" {
				content.WriteString(fmt.Sprintf("**Operational Risk:** %s %.0f%% — %s\n\n", riskIcon, sig.CompositeRisk*100, expl))
			} else {
				content.WriteString(fmt.Sprintf("**Operational Risk:** %s %.0f%%\n\n", riskIcon, sig.CompositeRisk*100))
			}
		}
		if hint := b.priorityHints[issue.ID]; hint != nil && hint.SuggestedPriority != issue.Priority {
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

	// Transitive Root-Blocker Chain ("Start Here") scoped strictly to visible board items
	if isActive && b.analyzer != nil {
		if chain := b.analyzer.GetBlockerChain(issue.ID); chain != nil && chain.IsBlocked && (len(chain.RootBlockers) > 0 || chain.HasCycle) {
			visibleRoots := make([]analysis.BlockerChainEntry, 0, len(chain.RootBlockers))
			for _, rb := range chain.RootBlockers {
				if _, ok := b.issueMap[rb.ID]; ok {
					visibleRoots = append(visibleRoots, rb)
				}
			}
			hiddenRoots := len(chain.RootBlockers) - len(visibleRoots)
			if len(visibleRoots) > 0 || chain.HasCycle || hiddenRoots > 0 {
				content.WriteString("**🎯 Start Here (Root Blockers):**\n")
				if chain.HasCycle {
					content.WriteString("- ⚠ Blocked by dependency cycle\n")
				}
				shown := visibleRoots
				if len(shown) > 4 {
					shown = shown[:4]
				}
				for _, rb := range shown {
					tag := "withheld"
					switch {
					case rb.NotReady:
						tag = "not-ready"
					case rb.Actionable:
						tag = "actionable now"
					}
					content.WriteString(fmt.Sprintf("- ▶ %s (P%d, %s): %s\n", rb.ID, rb.Priority, tag, rb.Title))
				}
				if len(visibleRoots) > 4 {
					content.WriteString(fmt.Sprintf("- *…and %d more root blocker(s)*\n", len(visibleRoots)-4))
				}
				if hiddenRoots > 0 {
					content.WriteString(fmt.Sprintf("- *…and %d out-of-scope upstream blocker(s)*\n", hiddenRoots))
				}
				content.WriteString("\n")
			}
		}
	}

	// Dependencies - show with titles and active/resolved state (bv-kklp)
	var blockingDeps []*model.Dependency
	for _, dep := range issue.Dependencies {
		if dep != nil && dep.Type.IsBlocking() {
			blockingDeps = append(blockingDeps, dep)
		}
	}
	if len(blockingDeps) > 0 {
		content.WriteString("**Blocked by:**\n")
		for _, dep := range blockingDeps {
			state := "active"
			if !b.isBlockerUnsatisfied(issue.ID, dep.DependsOnID) {
				state = "resolved"
			}
			if blocker, ok := b.lookupIssue(dep.DependsOnID); ok {
				content.WriteString(fmt.Sprintf("- %s: %s (%s, %s)\n",
					dep.DependsOnID, blocker.Title, blocker.Status, state))
			} else {
				content.WriteString(fmt.Sprintf("- %s (%s)\n", dep.DependsOnID, state))
			}
		}
		content.WriteString("\n")
	}

	// Show what this issue blocks (bv-kklp) + real What-If close cascade when analyzer is attached
	var whatIfDelta *analysis.WhatIfDelta
	whatIfEvaluated := false
	if isActive && b.analyzer != nil {
		if delta, err := b.analyzer.ComputeWhatIfDeltaFromStats(issue.ID, b.analysis); err == nil && delta != nil {
			whatIfEvaluated = true
			if delta.DirectUnblocks > 0 || delta.TransitiveUnblocks > 0 {
				whatIfDelta = delta
			}
		}
	}
	if blockedIDs, ok := b.blocksIndex[issue.ID]; ok && len(blockedIDs) > 0 {
		content.WriteString("**Blocks:**\n")
		for _, blockedID := range blockedIDs {
			if blocked, ok := b.lookupIssue(blockedID); ok {
				content.WriteString(fmt.Sprintf("- %s: %s\n", blockedID, blocked.Title))
			} else {
				content.WriteString(fmt.Sprintf("- %s\n", blockedID))
			}
		}
		if whatIfDelta != nil {
			daysHint := ""
			if whatIfDelta.EstimatedDaysSaved >= 0.1 {
				daysHint = fmt.Sprintf(" (~%.1fd saved)", whatIfDelta.EstimatedDaysSaved)
			}
			content.WriteString(fmt.Sprintf("\n💡 **What-If Close:** Unblocks %d direct / %d total%s\n\n",
				whatIfDelta.DirectUnblocks, whatIfDelta.TransitiveUnblocks, daysHint))
		} else if isActive && !whatIfEvaluated {
			content.WriteString(fmt.Sprintf("\n💡 Completing this would unblock %d issue(s)\n\n", len(blockedIDs)))
		} else {
			content.WriteString("\n")
		}
	} else if whatIfDelta != nil {
		daysHint := ""
		if whatIfDelta.EstimatedDaysSaved >= 0.1 {
			daysHint = fmt.Sprintf(" (~%.1fd saved)", whatIfDelta.EstimatedDaysSaved)
		}
		content.WriteString(fmt.Sprintf("💡 **What-If Close:** Unblocks %d direct / %d total%s\n\n",
			whatIfDelta.DirectUnblocks, whatIfDelta.TransitiveUnblocks, daysHint))
	}

	// Description
	if issue.Description != "" {
		content.WriteString("---\n\n")
		content.WriteString(issue.Description)
		content.WriteString("\n")
	}

	// Timestamps
	now := b.effectiveNow()
	content.WriteString("\n---\n\n")
	content.WriteString(fmt.Sprintf("*Created: %s*\n", FormatTimeRelAt(issue.CreatedAt, now)))
	content.WriteString(fmt.Sprintf("*Updated: %s*\n", FormatTimeRelAt(issue.UpdatedAt, now)))

	// Render with markdown
	rendered := content.String()
	if b.mdRenderer != nil {
		if md, err := b.mdRenderer.Render(rendered); err == nil {
			rendered = boardStripANSIForTheme(t, md)
		}
	}
	if b.detailCache != nil {
		b.detailCache.issueID = issue.ID
		b.detailCache.width = curWidth
		b.detailCache.darkMode = wantDark
		b.detailCache.phase2Ready = phase2Ready
		b.detailCache.rendered = rendered
		b.detailCache.renders++
	}
	b.detailVP.SetContent(rendered)
	if prevID != issue.ID {
		b.detailVP.GotoTop()
	} else {
		maxY := max(0, b.detailVP.TotalLineCount()-b.detailVP.Height)
		b.detailVP.SetYOffset(min(prevYOffset, maxY))
	}
}

func boardStripANSIForTheme(t Theme, s string) string {
	if t.Renderer != nil && t.Renderer.ColorProfile() == termenv.Ascii {
		return ansi.Strip(s)
	}
	return s
}

func boardDarkMode(t Theme) bool {
	if BVThemeOverride != "" {
		return BVThemeOverride == "dark"
	}
	if t.Renderer != nil {
		return t.Renderer.HasDarkBackground()
	}
	return lipgloss.HasDarkBackground()
}

// SetTheme updates the board's theme and refreshes its markdown renderers.
func (b *BoardModel) SetTheme(theme Theme) {
	b.theme = theme
	b.lastDetailWidth = 0
	b.invalidateDetailCache()
	wantDark := boardDarkMode(theme)
	w := 50
	if b.mdRenderer != nil && b.mdRenderer.width > 0 {
		w = b.mdRenderer.width
	}
	b.mdRenderer = NewMarkdownRendererWithTheme(w, theme)
	b.mdRenderer.isDark = wantDark
	b.mdRenderer.SetWidthWithTheme(w, theme)

	cardW := 24
	if b.cardMdRenderer != nil && b.cardMdRenderer.width > 0 {
		cardW = b.cardMdRenderer.width
	}
	b.cardMdRenderer = NewMarkdownRendererWithTheme(cardW, theme)
	b.cardMdRenderer.isDark = wantDark
	b.cardMdRenderer.SetWidthWithTheme(cardW, theme)
}

// renderDetailPanel renders the detail panel for the selected issue (bv-r6kh)
func (b *BoardModel) renderDetailPanel(width, height int) string {
	t := b.theme

	// Update viewport dimensions
	vpWidth := width - 4 // Account for border
	vpHeight := height - 6
	if vpWidth < 20 {
		vpWidth = 20
	}
	if vpHeight < 5 {
		vpHeight = 5
	}
	b.detailVP.Width = vpWidth
	b.detailVP.Height = vpHeight

	wantDark := boardDarkMode(t)
	if b.mdRenderer == nil || b.mdRenderer.IsDarkMode() != wantDark {
		b.mdRenderer = NewMarkdownRendererWithTheme(vpWidth, t)
		b.mdRenderer.isDark = wantDark
		b.mdRenderer.SetWidthWithTheme(vpWidth, t)
		b.lastDetailWidth = 0
	} else if b.mdRenderer.width != vpWidth {
		b.mdRenderer.SetWidthWithTheme(vpWidth, t)
		b.lastDetailWidth = 0
	}

	b.syncDetailContent()

	// Build scroll indicator
	var sb strings.Builder
	sb.WriteString(b.detailVP.View())

	scrollPercent := b.detailVP.ScrollPercent()
	if scrollPercent < 1.0 || b.detailVP.YOffset > 0 {
		scrollHint := t.Renderer.NewStyle().
			Foreground(t.Secondary).
			Italic(true).
			Render(fmt.Sprintf("─ %d%% ─ ctrl+j/k", int(scrollPercent*100)))
		sb.WriteString("\n")
		sb.WriteString(scrollHint)
	}

	// Panel border style
	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Primary).
		Width(width).
		Height(height).
		Padding(0, 1)

	// Title bar
	titleBar := t.Renderer.NewStyle().
		Bold(true).
		Foreground(t.Primary).
		Width(width - 4).
		Align(lipgloss.Center).
		Render("DETAILS")

	return panelStyle.Render(lipgloss.JoinVertical(lipgloss.Left, titleBar, sb.String()))
}

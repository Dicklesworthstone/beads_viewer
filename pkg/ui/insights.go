package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"
)

// MetricPanel represents each panel type in the insights view
type MetricPanel int

const (
	PanelBottlenecks MetricPanel = iota
	PanelKeystones
	PanelInfluencers
	PanelHubs
	PanelAuthorities
	PanelCores
	PanelArticulation
	PanelSlack
	PanelCycles
	PanelPriority // Agent-first priority recommendations
	PanelCount    // Sentinel for wrapping
)

// MetricInfo contains explanation for each metric
type MetricInfo struct {
	Icon        string
	Title       string
	ShortDesc   string
	WhatIs      string
	WhyUseful   string
	HowToUse    string
	FormulaHint string
}

var metricDescriptions = map[MetricPanel]MetricInfo{
	PanelBottlenecks: {
		Icon:        "🚧",
		Title:       "Bottlenecks",
		ShortDesc:   "Betweenness Centrality",
		WhatIs:      "Measures how often a bead lies on **shortest paths** between other beads in the dependency graph.",
		WhyUseful:   "High-scoring beads are *critical junctions*. Delays here ripple across the entire project.",
		HowToUse:    "**Prioritize** these to unblock parallel workstreams. Consider breaking them into smaller pieces.",
		FormulaHint: "`BW(v) = Σ (σst(v) / σst)` for all s≠v≠t",
	},
	PanelKeystones: {
		Icon:        "🏛️",
		Title:       "Keystones",
		ShortDesc:   "Impact Depth",
		WhatIs:      "Measures how **deep** in the dependency chain a bead sits (downstream chain length).",
		WhyUseful:   "Keystones are *foundational*. Everything above them depends on their completion.",
		HowToUse:    "**Complete these first.** Blocking a keystone blocks the entire chain above it.",
		FormulaHint: "`Impact(v) = 1 + max(Impact(u))` for all u depending on v",
	},
	PanelInfluencers: {
		Icon:        "🌐",
		Title:       "Influencers",
		ShortDesc:   "Eigenvector Centrality",
		WhatIs:      "Scores beads by their connections to other **well-connected** beads.",
		WhyUseful:   "Influencers are connected to *important* beads. Changes here have wide-reaching effects.",
		HowToUse:    "**Review carefully** before changes. They're central to project structure.",
		FormulaHint: "`EV(v) = (1/λ) × Σ A[v,u] × EV(u)`",
	},
	PanelHubs: {
		Icon:        "🛰️",
		Title:       "Hubs",
		ShortDesc:   "HITS Hub Score",
		WhatIs:      "Beads that **depend on** many important authorities (aggregators).",
		WhyUseful:   "Hubs collect dependencies. They often represent *high-level features* or epics.",
		HowToUse:    "**Track for milestones.** Their completion signals major project progress.",
		FormulaHint: "`Hub(v) = Σ Authority(u)` for all u where v→u",
	},
	PanelAuthorities: {
		Icon:        "📚",
		Title:       "Authorities",
		ShortDesc:   "HITS Authority Score",
		WhatIs:      "Beads that are **depended upon** by many important hubs (providers).",
		WhyUseful:   "Authorities are *foundational services/components* that many features need.",
		HowToUse:    "**Stabilize early.** Breaking an authority breaks many dependent hubs.",
		FormulaHint: "`Auth(v) = Σ Hub(u)` for all u where u→v",
	},
	PanelCores: {
		Icon:        "🧠",
		Title:       "Cores",
		ShortDesc:   "k-core Cohesion",
		WhatIs:      "Nodes with highest **k-core numbers** (embedded in dense subgraphs).",
		WhyUseful:   "High-core nodes sit in *tightly knit clusters*—changes can ripple locally.",
		HowToUse:    "Use for **resilience checks**; prioritize when breaking apart tightly coupled areas.",
		FormulaHint: "Max `k` such that node remains in k-core after peeling",
	},
	PanelArticulation: {
		Icon:        "🪢",
		Title:       "Cut Points",
		ShortDesc:   "Articulation Vertices",
		WhatIs:      "Nodes whose **removal disconnects** the undirected graph.",
		WhyUseful:   "*Single points of failure.* Instability here can isolate workstreams.",
		HowToUse:    "**Harden or split** these nodes; avoid piling more dependencies onto them.",
		FormulaHint: "Tarjan articulation detection on undirected view",
	},
	PanelSlack: {
		Icon:        "⏳",
		Title:       "Slack",
		ShortDesc:   "Longest-path slack",
		WhatIs:      "Distance from **critical chain** (`0` = critical path; higher = parallel-friendly).",
		WhyUseful:   "Zero-slack tasks are *schedule-critical*; high-slack can fill gaps without blocking.",
		HowToUse:    "**Schedule zero-slack early**; slot high-slack tasks when waiting on blockers.",
		FormulaHint: "`Slack(v) = max_path_len - dist_start(v) - dist_end(v)`",
	},
	PanelCycles: {
		Icon:        "🔄",
		Title:       "Cycles",
		ShortDesc:   "Circular Dependencies",
		WhatIs:      "Groups of beads forming **dependency loops** (A→B→C→A).",
		WhyUseful:   "Cycles indicate *structural problems*. They can't be resolved in sequence.",
		HowToUse:    "**Break cycles** by removing or reversing a dependency. Refactor to decouple.",
		FormulaHint: "Detected via Tarjan's SCC algorithm",
	},
	PanelPriority: {
		Icon:        "🎯",
		Title:       "Priority",
		ShortDesc:   "Agent-First Triage",
		WhatIs:      "AI-computed recommendations combining **multiple signals** into actionable picks.",
		WhyUseful:   "Provides the *single best answer* for 'what should I work on next?'",
		HowToUse:    "**Work top to bottom.** High scores = high impact. Check unblocks count.",
		FormulaHint: "`Score = Σ(PageRank + Betweenness + BlockerRatio + ...)`",
	},
}

// GlobalCapacitySummary captures project-wide Graham parallel capacity bounds
// over all open issues in the current TUI scope (works even without sprints.jsonl).
type GlobalCapacitySummary struct {
	OpenCount           int
	TotalMinutes        int
	CriticalPathMinutes int
	ParallelizablePct   float64
	Days1Agent          float64
	Days2Min            float64
	Days2Max            float64
	Days4Min            float64
	Days4Max            float64
}

// InsightsModel is an interactive insights dashboard
type InsightsModel struct {
	insights          analysis.Insights
	advancedInsights  *analysis.AdvancedInsights
	globalCapacity    *GlobalCapacitySummary
	feedbackSummary   *analysis.FeedbackJSON
	crossRepoFlow     *analysis.CrossRepoFlow
	riskByID          map[string]analysis.RiskSignals
	priorityHints     map[string]*analysis.PriorityRecommendation
	readiness         *model.ReadinessIndex
	whatIfBatchSet    map[string]bool
	whatIfBatchResult *analysis.WhatIfBatchResult
	issueMap          map[string]*model.Issue
	theme             Theme
	labelFlow         *analysis.CrossLabelFlow

	// Priority triage data (bv-91)
	topPicks []analysis.TopPick

	// Priority radar data (bv-93) - full recommendations with breakdown
	recommendations   []analysis.Recommendation
	recommendationMap map[string]*analysis.Recommendation // ID -> Recommendation for quick lookup
	triageDataHash    string                              // Hash of data used for triage

	// Cycle-cut removal preflight verdict for PanelCycles (RC-C41)
	cycleCutPreflight *graphCheckDepResult

	// Navigation state
	focusedPanel  MetricPanel
	selectedIndex [PanelCount]int // Selection per panel
	scrollOffset  [PanelCount]int // Scroll offset per panel

	// Heatmap navigation state (bv-t4yg)
	heatmapRow      int          // Selected row (depth bucket, 0-4)
	heatmapCol      int          // Selected column (score bucket, 0-4)
	heatmapDrill    bool         // In drill-down view?
	heatmapIssues   []string     // IDs in selected cell for drill-down
	heatmapDrillIdx int          // Selection index within drill-down list
	heatmapGrid     [][]int      // Cached grid data: [depth][score] = count
	heatmapIssueMap [][][]string // Cached grid data: [depth][score] = []issueIDs

	// View options
	showExplanations bool
	showCalculation  bool
	showDetailPanel  bool
	showHeatmap      bool // Toggle between list and heatmap view (bv-95)

	// Markdown rendering for detail panel (bv-ui-polish). mdRenderer always
	// wraps at the detail viewport's width; the metric panels' explanations
	// use their own renderer at the column width, so drawing them never
	// leaves the detail renderer at the wrong width (#214).
	mdRenderer      *MarkdownRenderer
	explainRenderer *MarkdownRenderer
	detailVP        viewport.Model
	detailContent   string  // cached markdown content
	detailRatio     float64 // detail panel share of the width; `<` / `>` adjust it

	// Dimensions
	width  int
	height int
	ready  bool
}

// NewInsightsModel creates a new interactive insights model
func NewInsightsModel(ins analysis.Insights, issueMap map[string]*model.Issue, theme Theme) InsightsModel {
	// Initialize markdown renderers with theme for consistent styling
	mdRenderer := NewMarkdownRendererWithTheme(50, theme)
	explainRenderer := NewMarkdownRendererWithTheme(50, theme)

	// Initialize viewport for detail panel scrolling. renderDetailPanel draws
	// the panel's border and padding, so the viewport itself has no frame and
	// its width is the content width.
	vp := viewport.New(50, 20)

	return InsightsModel{
		insights:         ins,
		issueMap:         issueMap,
		theme:            theme,
		showExplanations: true, // Visible by default
		showCalculation:  true, // Always show calculation details
		showDetailPanel:  true,
		mdRenderer:       mdRenderer,
		explainRenderer:  explainRenderer,
		detailVP:         vp,
		detailRatio:      insightsDetailDefaultRatio,
	}
}

// Detail panel geometry (#214). The panel appears on terminals wider than
// insightsDetailMinTerminal columns and takes detailRatio of the width, which
// `<` / `>` adjust like the list/detail split (#89). The metric columns keep at
// least insightsMainMinWidth columns.
const (
	insightsDetailMinTerminal  = 120
	insightsDetailDefaultRatio = 1.0 / 3.0
	insightsDetailMinRatio     = 0.2
	insightsDetailMaxRatio     = 0.6
	insightsDetailRatioStep    = 0.05
	insightsDetailMinWidth     = 30
	insightsMainMinWidth       = 60
	insightsDetailFrame        = 4 // rounded border (2) + horizontal padding (2)
)

// detailPanelWidth is the detail panel's total width including its frame, or
// 0 when the panel is hidden. View, SetSize and renderDetailPanel all derive
// their widths from it.
func (m *InsightsModel) detailPanelWidth() int {
	if !m.showDetailPanel || m.width <= insightsDetailMinTerminal {
		return 0
	}
	ratio := m.detailRatio
	if ratio <= 0 {
		ratio = insightsDetailDefaultRatio
	}
	width := int(float64(m.width) * ratio)
	width = min(width, m.width-1-insightsMainMinWidth)
	return max(width, insightsDetailMinWidth)
}

// detailContentWidth is the width the detail markdown wraps at: the panel
// width minus its border and padding.
func detailContentWidth(panelWidth int) int {
	return max(panelWidth-insightsDetailFrame, 20)
}

func (m *InsightsModel) SetSize(w, h int) {
	m.width = w
	m.height = h
	m.ready = true
	m.syncDetailWidth()
}

// syncDetailWidth sizes the detail viewport and its markdown renderer to the
// panel's content width. When that width changes, the cached detail is
// dropped so the next View re-renders it at the new width.
func (m *InsightsModel) syncDetailWidth() {
	panelWidth := m.detailPanelWidth()
	if panelWidth == 0 {
		return
	}
	contentWidth := detailContentWidth(panelWidth)
	m.detailVP.Width = contentWidth
	if m.mdRenderer != nil && m.mdRenderer.width != contentWidth {
		m.mdRenderer.SetWidthWithTheme(contentWidth, m.theme)
		m.detailContent = ""
	}
}

// WidenDetailPanel moves the divider left, giving the detail panel more of
// the width (`<`).
func (m *InsightsModel) WidenDetailPanel() {
	m.adjustDetailRatio(insightsDetailRatioStep)
}

// NarrowDetailPanel moves the divider right, giving the metric panels more
// of the width (`>`).
func (m *InsightsModel) NarrowDetailPanel() {
	m.adjustDetailRatio(-insightsDetailRatioStep)
}

func (m *InsightsModel) adjustDetailRatio(delta float64) {
	ratio := m.detailRatio
	if ratio <= 0 {
		ratio = insightsDetailDefaultRatio
	}
	m.detailRatio = min(max(ratio+delta, insightsDetailMinRatio), insightsDetailMaxRatio)
	m.syncDetailWidth()
}

func (m *InsightsModel) SetInsights(ins analysis.Insights) {
	m.insights = ins
	m.cycleCutPreflight = nil
	m.detailContent = ""
}

// SetCycleCutPreflight stores (or clears with nil) the live dependency-removal preflight
// verdict for the currently selected cycle in PanelCycles (RC-C41).
func (m *InsightsModel) SetCycleCutPreflight(res *graphCheckDepResult) {
	m.cycleCutPreflight = res
	m.detailContent = ""
	if m.ready && m.focusedPanel == PanelCycles {
		m.updateDetailContent()
	}
}

// CycleCutPreflight returns the active cycle-cut removal preflight verdict, if any.
func (m *InsightsModel) CycleCutPreflight() *graphCheckDepResult {
	return m.cycleCutPreflight
}

// SelectedCycle returns the currently selected cycle slice in PanelCycles (or nil).
func (m *InsightsModel) SelectedCycle() []string {
	idx := m.selectedIndex[PanelCycles]
	if idx < 0 || idx >= len(m.insights.Cycles) {
		return nil
	}
	return m.insights.Cycles[idx]
}

// SetAdvancedInsights sets advanced graph analysis results (cycle break, top-k unlock,
// parallel gain/cut, and vertex coverage set) for the insights detail panel.
func (m *InsightsModel) SetAdvancedInsights(adv *analysis.AdvancedInsights) {
	m.advancedInsights = adv
	m.detailContent = ""
	if adv != nil && m.ready {
		m.updateDetailContent()
	}
}

// SetGlobalCapacity attaches project-wide Graham capacity bounds for the Insights detail panel.
func (m *InsightsModel) SetGlobalCapacity(capSummary *GlobalCapacitySummary) {
	if m.globalCapacity == capSummary {
		return
	}
	m.globalCapacity = capSummary
	m.detailContent = ""
	if m.ready && m.focusedPanel == PanelPriority {
		m.updateDetailContent()
	}
}

// SetFeedbackSummary attaches adaptive triage feedback summary for display on PanelPriority.
func (m *InsightsModel) SetFeedbackSummary(fb *analysis.FeedbackJSON) {
	if m.feedbackSummary == fb {
		return
	}
	m.feedbackSummary = fb
	m.detailContent = ""
	if m.ready && m.focusedPanel == PanelPriority {
		m.updateDetailContent()
	}
}

// SetCrossRepoFlow attaches scoped cross-repo handoff bottlenecks for multi-repo workspaces (W33-4).
func (m *InsightsModel) SetCrossRepoFlow(flow *analysis.CrossRepoFlow) {
	if m.crossRepoFlow == flow {
		return
	}
	m.crossRepoFlow = flow
	m.detailContent = ""
	if m.ready && m.focusedPanel == PanelPriority {
		m.updateDetailContent()
	}
}

// SetRiskByID attaches scoped operational risk signals for the High-Risk Watchlist on PanelPriority (W35-2).
func (m *InsightsModel) SetRiskByID(riskMap map[string]analysis.RiskSignals) {
	m.riskByID = riskMap
	m.detailContent = ""
	if m.ready && m.focusedPanel == PanelPriority {
		m.updateDetailContent()
	}
}

// SetPriorityHints attaches priority misalignment recommendations for display in issue details.
func (m *InsightsModel) SetPriorityHints(hints map[string]*analysis.PriorityRecommendation) {
	m.priorityHints = hints
	m.detailContent = ""
}

// SetReadiness attaches the active readiness index so Insights renders [not-ready] badges (W41-5).
func (m *InsightsModel) SetReadiness(r *model.ReadinessIndex) {
	m.readiness = r
	m.detailContent = ""
}

// SetWhatIfBatch attaches the shared Batch What-If selection & simulation result (W41-5).
func (m *InsightsModel) SetWhatIfBatch(batchSet map[string]bool, res *analysis.WhatIfBatchResult) {
	m.whatIfBatchSet = batchSet
	m.whatIfBatchResult = res
	m.detailContent = ""
	if m.showDetailPanel {
		m.updateDetailContent()
	}
}

func (m *InsightsModel) isIssueNotReady(id string) bool {
	if m.readiness == nil || id == "" {
		return false
	}
	iss := m.issueMap[id]
	if iss != nil && (iss.Status.IsClosed() || iss.Status.IsTombstone() || iss.IsTemplate || iss.Pinned || iss.Status == model.StatusPinned || iss.Ephemeral) {
		return false
	}
	return m.readiness.IsNotReady(id)
}

// SetIssueMap updates the issue lookup map used when rendering panel items and details.
func (m *InsightsModel) SetIssueMap(issueMap map[string]*model.Issue) {
	m.issueMap = issueMap
	m.cycleCutPreflight = nil
	m.detailContent = ""
}

// SetTopPicks sets the priority triage recommendations (bv-91)
func (m *InsightsModel) SetTopPicks(picks []analysis.TopPick) {
	m.topPicks = picks
}

// SetRecommendations sets the full recommendations with breakdown data (bv-93)
func (m *InsightsModel) SetRecommendations(recs []analysis.Recommendation, dataHash string) {
	m.recommendations = recs
	m.triageDataHash = dataHash
	// Build lookup map
	m.recommendationMap = make(map[string]*analysis.Recommendation, len(recs))
	for i := range recs {
		m.recommendationMap[recs[i].ID] = &recs[i]
	}
}

// isPanelSkipped returns true and a reason if the metric for this panel was skipped
func (m *InsightsModel) isPanelSkipped(panel MetricPanel) (bool, string) {
	if m.insights.Stats == nil {
		return false, ""
	}

	// Check runtime status first (covers timeouts and dynamic skips)
	status := m.insights.Stats.Status()
	switch panel {
	case PanelBottlenecks:
		if status.Betweenness.State == "skipped" || status.Betweenness.State == "timeout" {
			return true, status.Betweenness.Reason
		}
	case PanelHubs, PanelAuthorities:
		if status.HITS.State == "skipped" || status.HITS.State == "timeout" {
			return true, status.HITS.Reason
		}
	case PanelCycles:
		if status.Cycles.State == "skipped" || status.Cycles.State == "timeout" {
			return true, status.Cycles.Reason
		}
	case PanelKeystones, PanelSlack: // Critical Path / Slack
		if status.Critical.State == "skipped" || status.Critical.State == "timeout" {
			return true, status.Critical.Reason
		}
	case PanelInfluencers: // Eigenvector
		if status.Eigenvector.State == "skipped" || status.Eigenvector.State == "timeout" {
			return true, status.Eigenvector.Reason
		}
	}

	// Fallback to config check (should be covered by status, but safe to keep)
	config := m.insights.Stats.Config

	switch panel {
	case PanelBottlenecks:
		if !config.ComputeBetweenness {
			return true, config.BetweennessSkipReason
		}
	case PanelHubs, PanelAuthorities:
		if !config.ComputeHITS {
			return true, config.HITSSkipReason
		}
	case PanelCycles:
		if !config.ComputeCycles {
			return true, config.CyclesSkipReason
		}
	}
	return false, ""
}

// cyclesTruncationReason returns the cycles truncation notice if cycle enumeration hit its cap.
func (m *InsightsModel) cyclesTruncationReason() string {
	if m.insights.Stats == nil {
		return ""
	}
	reason := strings.TrimSpace(m.insights.Stats.Status().Cycles.Reason)
	if strings.Contains(strings.ToLower(reason), "truncated") {
		return reason
	}
	return ""
}

// Navigation methods
func (m *InsightsModel) MoveUp() {
	count := m.currentPanelItemCount()
	if count == 0 {
		return
	}
	if m.selectedIndex[m.focusedPanel] > 0 {
		m.selectedIndex[m.focusedPanel]--
		if m.focusedPanel == PanelCycles {
			m.cycleCutPreflight = nil
		}
		m.updateDetailContent()
	}
}

func (m *InsightsModel) MoveDown() {
	count := m.currentPanelItemCount()
	if count == 0 {
		return
	}
	if m.selectedIndex[m.focusedPanel] < count-1 {
		m.selectedIndex[m.focusedPanel]++
		if m.focusedPanel == PanelCycles {
			m.cycleCutPreflight = nil
		}
		m.updateDetailContent()
	}
}

func (m *InsightsModel) MoveToTop() {
	if m.IsHeatmapActive() {
		if m.heatmapDrill {
			m.heatmapDrillIdx = 0
		} else {
			m.heatmapRow = 0
		}
		m.updateDetailContent()
		return
	}
	if m.currentPanelItemCount() == 0 {
		return
	}
	prevIdx := m.selectedIndex[m.focusedPanel]
	m.selectedIndex[m.focusedPanel] = 0
	m.scrollOffset[m.focusedPanel] = 0
	if m.focusedPanel == PanelCycles && prevIdx != 0 {
		m.cycleCutPreflight = nil
	}
	m.updateDetailContent()
}

func (m *InsightsModel) MoveToBottom() {
	if m.IsHeatmapActive() {
		if m.heatmapDrill {
			if len(m.heatmapIssues) > 0 {
				m.heatmapDrillIdx = len(m.heatmapIssues) - 1
			}
		} else {
			m.heatmapRow = heatmapDepthBuckets - 1
		}
		m.updateDetailContent()
		return
	}
	count := m.currentPanelItemCount()
	if count == 0 {
		return
	}
	prevIdx := m.selectedIndex[m.focusedPanel]
	m.selectedIndex[m.focusedPanel] = count - 1
	if m.focusedPanel == PanelCycles && prevIdx != count-1 {
		m.cycleCutPreflight = nil
	}
	m.updateDetailContent()
}

func (m *InsightsModel) PageDown() {
	step := max(3, (m.height-8)/2)
	if m.IsHeatmapActive() {
		if m.heatmapDrill {
			if len(m.heatmapIssues) > 0 {
				m.heatmapDrillIdx = min(len(m.heatmapIssues)-1, m.heatmapDrillIdx+step)
			}
		} else {
			m.heatmapRow = min(heatmapDepthBuckets-1, m.heatmapRow+step)
		}
		m.updateDetailContent()
		return
	}
	count := m.currentPanelItemCount()
	if count == 0 {
		return
	}
	prevIdx := m.selectedIndex[m.focusedPanel]
	m.selectedIndex[m.focusedPanel] = min(count-1, m.selectedIndex[m.focusedPanel]+step)
	if m.focusedPanel == PanelCycles && prevIdx != m.selectedIndex[PanelCycles] {
		m.cycleCutPreflight = nil
	}
	m.updateDetailContent()
}

func (m *InsightsModel) PageUp() {
	step := max(3, (m.height-8)/2)
	if m.IsHeatmapActive() {
		if m.heatmapDrill {
			m.heatmapDrillIdx = max(0, m.heatmapDrillIdx-step)
		} else {
			m.heatmapRow = max(0, m.heatmapRow-step)
		}
		m.updateDetailContent()
		return
	}
	if m.currentPanelItemCount() == 0 {
		return
	}
	prevIdx := m.selectedIndex[m.focusedPanel]
	m.selectedIndex[m.focusedPanel] = max(0, m.selectedIndex[m.focusedPanel]-step)
	if m.scrollOffset[m.focusedPanel] > m.selectedIndex[m.focusedPanel] {
		m.scrollOffset[m.focusedPanel] = m.selectedIndex[m.focusedPanel]
	}
	if m.focusedPanel == PanelCycles && prevIdx != m.selectedIndex[PanelCycles] {
		m.cycleCutPreflight = nil
	}
	m.updateDetailContent()
}

// ScrollDetailUp scrolls the detail panel viewport up
func (m *InsightsModel) ScrollDetailUp() {
	m.detailVP.LineUp(3)
}

// ScrollDetailDown scrolls the detail panel viewport down
func (m *InsightsModel) ScrollDetailDown() {
	m.detailVP.LineDown(3)
}

// updateDetailContent updates the viewport with current selection's markdown
func (m *InsightsModel) updateDetailContent() {
	selectedID := m.SelectedIssueID()
	var mdContent string
	if selectedID == "" {
		mdContent = `
## Select a Bead

Navigate to a metric panel and select an item to view its details here.

**Navigation:**
- ← → to switch panels
- ↑ ↓ to select items
- Ctrl+j/k scroll details
- Enter to view in main view
`
		if advMD := m.renderAdvancedInsightsMD(); advMD != "" {
			mdContent += "\n---\n\n" + advMD
		}
		if extraMD := m.renderPriorityExtrasMD(); extraMD != "" {
			mdContent += "\n---\n\n" + extraMD
		}
	} else {
		mdContent = m.buildDetailMarkdown(selectedID)
	}
	if m.mdRenderer != nil {
		rendered, err := m.mdRenderer.Render(mdContent)
		if err == nil {
			m.detailContent = rendered
			m.detailVP.SetContent(rendered)
			m.detailVP.GotoTop()
			return
		}
	}
	// Fallback to raw markdown
	m.detailContent = mdContent
	m.detailVP.SetContent(mdContent)
	m.detailVP.GotoTop()
}

// renderMarkdownExplanation renders markdown text for panel explanations.
// It uses the explanation renderer at the specified width (the detail
// renderer keeps its own width) and strips trailing whitespace.
func (m *InsightsModel) renderMarkdownExplanation(text string, width int) string {
	if m.explainRenderer == nil || width <= 0 {
		return text
	}

	// SetWidth rebuilds the renderer only when the width actually changes;
	// every metric panel shares one column width.
	m.explainRenderer.SetWidth(width)

	rendered, err := m.explainRenderer.Render(text)
	if err != nil {
		return text
	}

	// Strip trailing whitespace/newlines that glamour adds
	return strings.TrimRight(rendered, " \n\r\t")
}

func (m *InsightsModel) NextPanel() {
	m.focusedPanel = (m.focusedPanel + 1) % PanelCount
	if m.focusedPanel != PanelCycles {
		m.cycleCutPreflight = nil
	}
	m.updateDetailContent()
}

func (m *InsightsModel) PrevPanel() {
	if m.focusedPanel == 0 {
		m.focusedPanel = PanelCount - 1
	} else {
		m.focusedPanel--
	}
	if m.focusedPanel != PanelCycles {
		m.cycleCutPreflight = nil
	}
	m.updateDetailContent()
}

func (m *InsightsModel) ToggleExplanations() {
	m.showExplanations = !m.showExplanations
}

func (m *InsightsModel) ToggleCalculation() {
	m.showCalculation = !m.showCalculation
	m.detailContent = ""
	m.updateDetailContent()
}

// ToggleHeatmap toggles between priority list and heatmap view (bv-95)
func (m *InsightsModel) ToggleHeatmap() {
	m.showHeatmap = !m.showHeatmap
	if m.showHeatmap {
		m.rebuildHeatmapGrid() // Refresh grid data when entering heatmap view
	} else {
		m.heatmapDrill = false
		m.heatmapIssues = nil
		m.heatmapDrillIdx = 0
	}
	m.updateDetailContent()
}

// IsHeatmapActive returns true when the Priority panel is focused and showing the heatmap.
func (m *InsightsModel) IsHeatmapActive() bool {
	return m.focusedPanel == PanelPriority && m.showHeatmap
}

// Heatmap navigation methods (bv-t4yg)
const (
	heatmapDepthBuckets = 5 // D=0, D1-2, D3-5, D6-10, D10+
	heatmapScoreBuckets = 5 // 0-.2, .2-.4, .4-.6, .6-.8, .8-1
)

// HeatmapMoveUp moves selection up in heatmap (to lower depth)
func (m *InsightsModel) HeatmapMoveUp() {
	if m.heatmapDrill {
		if m.heatmapDrillIdx > 0 {
			m.heatmapDrillIdx--
			m.updateDetailContent()
		}
		return
	}
	if m.heatmapRow > 0 {
		m.heatmapRow--
		m.updateDetailContent()
	}
}

// HeatmapMoveDown moves selection down in heatmap (to higher depth)
func (m *InsightsModel) HeatmapMoveDown() {
	if m.heatmapDrill {
		if m.heatmapDrillIdx < len(m.heatmapIssues)-1 {
			m.heatmapDrillIdx++
			m.updateDetailContent()
		}
		return
	}
	if m.heatmapRow < heatmapDepthBuckets-1 {
		m.heatmapRow++
		m.updateDetailContent()
	}
}

// HeatmapMoveLeft moves selection left in heatmap (to lower score)
func (m *InsightsModel) HeatmapMoveLeft() {
	if m.heatmapDrill {
		return
	}
	if m.heatmapCol > 0 {
		m.heatmapCol--
		m.updateDetailContent()
	}
}

// HeatmapMoveRight moves selection right in heatmap (to higher score)
func (m *InsightsModel) HeatmapMoveRight() {
	if m.heatmapDrill {
		return
	}
	if m.heatmapCol < heatmapScoreBuckets-1 {
		m.heatmapCol++
		m.updateDetailContent()
	}
}

// HeatmapEnter enters drill-down mode for the selected cell
func (m *InsightsModel) HeatmapEnter() {
	if m.heatmapDrill {
		return
	}
	if m.heatmapIssueMap != nil &&
		m.heatmapRow >= 0 && m.heatmapRow < len(m.heatmapIssueMap) &&
		m.heatmapCol >= 0 && m.heatmapCol < len(m.heatmapIssueMap[m.heatmapRow]) {
		issues := m.heatmapIssueMap[m.heatmapRow][m.heatmapCol]
		if len(issues) > 0 {
			m.heatmapIssues = issues
			m.heatmapDrillIdx = 0
			m.heatmapDrill = true
			m.updateDetailContent()
		}
	}
}

// HeatmapBack exits drill-down mode
func (m *InsightsModel) HeatmapBack() {
	if m.heatmapDrill {
		m.heatmapDrill = false
		m.heatmapIssues = nil
		m.heatmapDrillIdx = 0
		m.updateDetailContent()
	}
}

// HeatmapSelectedIssueID returns the currently selected issue ID in heatmap mode
func (m *InsightsModel) HeatmapSelectedIssueID() string {
	if m.heatmapDrill && m.heatmapDrillIdx >= 0 && m.heatmapDrillIdx < len(m.heatmapIssues) {
		return m.heatmapIssues[m.heatmapDrillIdx]
	}
	return ""
}

// HeatmapCellCount returns the count in the currently selected cell
func (m *InsightsModel) HeatmapCellCount() int {
	if m.heatmapGrid != nil &&
		m.heatmapRow >= 0 && m.heatmapRow < len(m.heatmapGrid) &&
		m.heatmapCol >= 0 && m.heatmapCol < len(m.heatmapGrid[m.heatmapRow]) {
		return m.heatmapGrid[m.heatmapRow][m.heatmapCol]
	}
	return 0
}

// IsHeatmapDrillDown returns whether we're in drill-down mode
func (m *InsightsModel) IsHeatmapDrillDown() bool {
	return m.heatmapDrill
}

// rebuildHeatmapGrid rebuilds the cached heatmap grid data
func (m *InsightsModel) rebuildHeatmapGrid() {
	if len(m.topPicks) == 0 || m.insights.Stats == nil {
		m.heatmapGrid = nil
		m.heatmapIssueMap = nil
		return
	}

	m.heatmapGrid = make([][]int, heatmapDepthBuckets)
	m.heatmapIssueMap = make([][][]string, heatmapDepthBuckets)
	for i := range m.heatmapGrid {
		m.heatmapGrid[i] = make([]int, heatmapScoreBuckets)
		m.heatmapIssueMap[i] = make([][]string, heatmapScoreBuckets)
	}

	critPath := m.insights.Stats.CriticalPathScore()

	for _, pick := range m.topPicks {
		depth := critPath[pick.ID]
		depthBucket := getDepthBucket(depth)
		scoreBucket := int(pick.Score * float64(heatmapScoreBuckets))
		if scoreBucket < 0 {
			scoreBucket = 0
		}
		if scoreBucket >= heatmapScoreBuckets {
			scoreBucket = heatmapScoreBuckets - 1
		}

		m.heatmapGrid[depthBucket][scoreBucket]++
		m.heatmapIssueMap[depthBucket][scoreBucket] = append(
			m.heatmapIssueMap[depthBucket][scoreBucket], pick.ID)
	}
}

func getDepthBucket(depth float64) int {
	switch {
	case depth <= 0:
		return 0
	case depth <= 2:
		return 1
	case depth <= 5:
		return 2
	case depth <= 10:
		return 3
	default:
		return 4
	}
}

// currentPanelItemCount returns the number of items in the focused panel (including cycles)
func (m *InsightsModel) currentPanelItemCount() int {
	return m.panelItemCount(m.focusedPanel)
}

func (m *InsightsModel) panelItemCount(panel MetricPanel) int {
	switch panel {
	case PanelBottlenecks:
		return len(m.insights.Bottlenecks)
	case PanelKeystones:
		return len(m.insights.Keystones)
	case PanelInfluencers:
		return len(m.insights.Influencers)
	case PanelHubs:
		return len(m.insights.Hubs)
	case PanelAuthorities:
		return len(m.insights.Authorities)
	case PanelCores:
		return len(m.insights.Cores)
	case PanelArticulation:
		return len(m.insights.Articulation)
	case PanelSlack:
		return len(m.insights.Slack)
	case PanelCycles:
		return len(m.insights.Cycles)
	case PanelPriority:
		return len(m.topPicks)
	default:
		return 0
	}
}

// ClampSelections keeps focusedPanel, per-panel selectedIndex/scrollOffset, and
// heatmap drilldown state within bounds after rebuilding insights/recommendations.
func (m *InsightsModel) ClampSelections() {
	prevCycleIdx := m.selectedIndex[PanelCycles]
	if m.focusedPanel < 0 || m.focusedPanel >= PanelCount {
		m.focusedPanel = 0
	}
	for p := MetricPanel(0); p < PanelCount; p++ {
		count := m.panelItemCount(p)
		if count <= 0 {
			m.selectedIndex[p] = 0
			m.scrollOffset[p] = 0
			continue
		}
		if m.selectedIndex[p] >= count {
			m.selectedIndex[p] = count - 1
		}
		if m.selectedIndex[p] < 0 {
			m.selectedIndex[p] = 0
		}
		if m.scrollOffset[p] > m.selectedIndex[p] {
			m.scrollOffset[p] = m.selectedIndex[p]
		}
		if m.scrollOffset[p] < 0 {
			m.scrollOffset[p] = 0
		}
	}
	if len(m.insights.Cycles) == 0 || m.selectedIndex[PanelCycles] != prevCycleIdx {
		m.cycleCutPreflight = nil
	}
	if m.showHeatmap {
		m.rebuildHeatmapGrid()
		m.heatmapRow = max(0, min(m.heatmapRow, heatmapDepthBuckets-1))
		m.heatmapCol = max(0, min(m.heatmapCol, heatmapScoreBuckets-1))
		if m.heatmapDrill {
			if m.heatmapIssueMap != nil &&
				m.heatmapRow < len(m.heatmapIssueMap) &&
				m.heatmapCol < len(m.heatmapIssueMap[m.heatmapRow]) &&
				len(m.heatmapIssueMap[m.heatmapRow][m.heatmapCol]) > 0 {
				m.heatmapIssues = m.heatmapIssueMap[m.heatmapRow][m.heatmapCol]
				if m.heatmapDrillIdx >= len(m.heatmapIssues) {
					m.heatmapDrillIdx = len(m.heatmapIssues) - 1
				}
				if m.heatmapDrillIdx < 0 {
					m.heatmapDrillIdx = 0
				}
			} else {
				m.heatmapDrill = false
				m.heatmapIssues = nil
				m.heatmapDrillIdx = 0
			}
		}
	}
}

// getPanelItems returns the InsightItems for a given panel (nil for cycles)
func (m *InsightsModel) getPanelItems(panel MetricPanel) []analysis.InsightItem {
	switch panel {
	case PanelBottlenecks:
		return m.insights.Bottlenecks
	case PanelKeystones:
		return m.insights.Keystones
	case PanelInfluencers:
		return m.insights.Influencers
	case PanelHubs:
		return m.insights.Hubs
	case PanelAuthorities:
		return m.insights.Authorities
	case PanelCores:
		return m.insights.Cores
	case PanelArticulation:
		items := make([]analysis.InsightItem, 0, len(m.insights.Articulation))
		for _, id := range m.insights.Articulation {
			items = append(items, analysis.InsightItem{ID: id, Value: 0})
		}
		return items
	case PanelSlack:
		return m.insights.Slack
	default:
		return nil
	}
}

// SelectedIssueID returns the currently selected issue ID
func (m *InsightsModel) SelectedIssueID() string {
	if m.focusedPanel < 0 || m.focusedPanel >= PanelCount {
		return ""
	}
	// For cycles panel, return first item in selected cycle
	if m.focusedPanel == PanelCycles {
		idx := m.selectedIndex[PanelCycles]
		if idx >= 0 && idx < len(m.insights.Cycles) && len(m.insights.Cycles[idx]) > 0 {
			return m.insights.Cycles[idx][0]
		}
		return ""
	}

	// For priority panel, return selected heatmap issue (if heatmap active) or TopPick's ID
	if m.focusedPanel == PanelPriority {
		if m.showHeatmap {
			if m.heatmapDrill {
				return m.HeatmapSelectedIssueID()
			}
			if m.heatmapIssueMap != nil &&
				m.heatmapRow >= 0 && m.heatmapRow < len(m.heatmapIssueMap) &&
				m.heatmapCol >= 0 && m.heatmapCol < len(m.heatmapIssueMap[m.heatmapRow]) &&
				len(m.heatmapIssueMap[m.heatmapRow][m.heatmapCol]) > 0 {
				return m.heatmapIssueMap[m.heatmapRow][m.heatmapCol][0]
			}
			return ""
		}
		idx := m.selectedIndex[PanelPriority]
		if idx >= 0 && idx < len(m.topPicks) {
			return m.topPicks[idx].ID
		}
		return ""
	}

	// For other panels, return selected item's ID
	items := m.getPanelItems(m.focusedPanel)
	idx := m.selectedIndex[m.focusedPanel]
	if idx >= 0 && idx < len(items) {
		return items[idx].ID
	}
	return ""
}

// View renders the insights dashboard (pointer receiver to persist scroll state)
func (m *InsightsModel) View() string {
	if !m.ready {
		return ""
	}

	t := m.theme

	// Optional throughput summary
	velocityLine := ""
	if m.insights.Velocity != nil {
		v := m.insights.Velocity
		weekly := ""
		if len(v.Weekly) > 0 {
			limit := min(3, len(v.Weekly))
			parts := make([]string, 0, limit)
			for i := 0; i < limit; i++ {
				parts = append(parts, fmt.Sprintf("%d", v.Weekly[i]))
			}
			weekly = fmt.Sprintf(" • weekly: [%s]", strings.Join(parts, ","))
		}
		estimate := ""
		if v.Estimated {
			estimate = " (estimated)"
		}
		velocityLine = t.Base.Render(fmt.Sprintf("Velocity: 7d=%d, 30d=%d, avg=%.1fd%s%s",
			v.Closed7, v.Closed30, v.AvgDays, weekly, estimate))
	}

	// Calculate layout dimensions
	mainWidth := m.width
	detailWidth := m.detailPanelWidth()
	if detailWidth > 0 {
		mainWidth = m.width - detailWidth - 1
	}

	// 3-column layout; 4 rows (3 metric rows + 1 priority row). Every panel
	// is exactly (width+2) x (height+2) cells including its border, so the
	// three columns span mainWidth and the rows fit the height given to
	// SetSize. When the terminal is too short for all four rows at a usable
	// height, only a window of rows containing the focused panel is drawn.
	colWidth := max((mainWidth-6)/3, 8)

	velocityLines := 0
	if velocityLine != "" {
		velocityLines = 1
	}
	rowCount, firstRow, rowHeight := insightsRowLayout(m.height-velocityLines, insightsPanelRow(m.focusedPanel))

	panels := []string{
		m.renderMetricPanel(PanelBottlenecks, colWidth, rowHeight, t),
		m.renderMetricPanel(PanelKeystones, colWidth, rowHeight, t),
		m.renderMetricPanel(PanelInfluencers, colWidth, rowHeight, t),
		m.renderMetricPanel(PanelHubs, colWidth, rowHeight, t),
		m.renderMetricPanel(PanelAuthorities, colWidth, rowHeight, t),
		m.renderMetricPanel(PanelCores, colWidth, rowHeight, t),
		m.renderMetricPanel(PanelArticulation, colWidth, rowHeight, t),
		m.renderMetricPanel(PanelSlack, colWidth, rowHeight, t),
		m.renderCyclesPanel(colWidth, rowHeight, t),
	}

	row1 := lipgloss.JoinHorizontal(lipgloss.Top, panels[0], panels[1], panels[2])
	row2 := lipgloss.JoinHorizontal(lipgloss.Top, panels[3], panels[4], panels[5])
	row3 := lipgloss.JoinHorizontal(lipgloss.Top, panels[6], panels[7], panels[8])
	// Priority panel spans full width for prominence (bv-91)
	// Toggle between priority list and heatmap view (bv-95)
	var row4 string
	if m.showHeatmap {
		row4 = m.renderHeatmapPanel(mainWidth-2, rowHeight, t)
	} else {
		row4 = m.renderPriorityPanel(mainWidth-2, rowHeight, t)
	}

	rows := []string{row1, row2, row3, row4}
	mainContent := lipgloss.JoinVertical(lipgloss.Left, rows[firstRow:firstRow+rowCount]...)

	// Add detail panel if enabled
	view := mainContent
	if detailWidth > 0 {
		detailPanel := m.renderDetailPanel(detailWidth, m.height-2-velocityLines, t)
		view = lipgloss.JoinHorizontal(lipgloss.Top, mainContent, detailPanel)
	}
	if velocityLine != "" {
		view = lipgloss.JoinVertical(lipgloss.Left, velocityLine, view)
	}
	// Hard bound: the view never draws outside the area it was given.
	return fitBlock(view, max(m.width, 1), max(m.height, 1))
}

// insightsMinPanelHeight is the smallest useful content height for a panel
// row: title, subtitle, two items and a scroll indicator.
const insightsMinPanelHeight = 5

// insightsPanelRow returns the layout row (0-3) that holds a panel.
func insightsPanelRow(p MetricPanel) int {
	return min(int(p)/3, 3)
}

// insightsRowLayout decides how many of the four panel rows fit in height
// lines, which one comes first so focusedRow stays visible, and the content
// height of each panel (excluding its 2-line border).
func insightsRowLayout(height, focusedRow int) (rowCount, firstRow, panelHeight int) {
	rowCount = min(max(height/(insightsMinPanelHeight+2), 1), 4)
	panelHeight = max(height/rowCount-2, 1)
	firstRow = 0
	if focusedRow >= rowCount {
		firstRow = focusedRow - rowCount + 1
	}
	return rowCount, firstRow, panelHeight
}

// fitPanelBody lays out panel content lines in a panel whose lipgloss Width is
// width (1 column of padding each side) and whose content is height lines, so
// the rendered panel never wraps or grows past its box.
func fitPanelBody(lines []string, width, height int) string {
	return fitBlock(strings.Join(lines, "\n"), max(width-2, 1), max(height, 1))
}

// panelListRows splits the lines left in a panel after its fixed header
// between an optional explanation and a scrolling list of total items. The
// explanation is shortened so at least a few items stay visible. It returns
// the explanation lines to keep, how many items to show, and whether a scroll
// indicator line is needed.
func panelListRows(avail int, explanation []string, total int) (keep []string, visible int, indicator bool) {
	minItems := min(total, 3)
	reserve := minItems
	if total > minItems {
		reserve++ // scroll indicator
	}
	keepN := min(len(explanation), max(avail-reserve, 0))
	keep = explanation[:keepN]
	rows := avail - keepN
	if total <= rows {
		return keep, total, false
	}
	return keep, max(rows-1, 1), true
}

func (m *InsightsModel) renderMetricPanel(panel MetricPanel, width, height int, t Theme) string {
	info := metricDescriptions[panel]
	items := m.getPanelItems(panel)
	isFocused := m.focusedPanel == panel
	selectedIdx := m.selectedIndex[panel]

	// Check if this metric was skipped
	skipped, skipReason := m.isPanelSkipped(panel)

	// Panel border style
	borderColor := t.Secondary
	if isFocused {
		borderColor = t.Primary
	}
	if skipped {
		borderColor = t.Subtext // Dimmed for skipped panels
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width).
		Height(height).
		Padding(0, 1)

	// Title with count and value range
	titleStyle := t.Renderer.NewStyle().Bold(true)
	if skipped {
		titleStyle = titleStyle.Foreground(t.Subtext)
	} else if isFocused {
		titleStyle = titleStyle.Foreground(t.Primary)
	} else {
		titleStyle = titleStyle.Foreground(t.Secondary)
	}

	// Use slice + JoinVertical pattern (like Board) instead of strings.Builder + manual newlines
	var lines []string

	// Header line: Icon Title (count) or [Skipped]
	var headerLine string
	if skipped {
		headerLine = fmt.Sprintf("%s %s [Skipped]", info.Icon, info.Title)
	} else {
		headerLine = fmt.Sprintf("%s %s (%d)", info.Icon, info.Title, len(items))
	}
	lines = append(lines, titleStyle.Render(headerLine))

	// Subtitle: metric name
	subtitleStyle := t.Renderer.NewStyle().Foreground(t.Subtext).Italic(true)
	if skipped {
		subtitleStyle = subtitleStyle.Foreground(t.Subtext)
	}
	lines = append(lines, subtitleStyle.Render(info.ShortDesc))

	// Explanation (if enabled) - render as markdown for **bold** etc.
	var explanation []string
	if m.showExplanations {
		explanation = strings.Split(strings.TrimRight(m.renderMarkdownExplanation(info.WhatIs, width-4), "\n"), "\n")
	}

	// If metric was skipped, show skip reason instead of items
	if skipped {
		lines = append(lines, explanation...)
		skipStyle := t.Renderer.NewStyle().
			Foreground(t.Subtext).
			Italic(true).
			Width(width - 4).
			Align(lipgloss.Center)

		reason := skipReason
		if reason == "" {
			reason = "Skipped for performance"
		}
		lines = append(lines, skipStyle.Render(reason))
		lines = append(lines, skipStyle.Render("Use --force-full-analysis to compute"))

		return panelStyle.Render(fitPanelBody(lines, width, height))
	}

	// Items list: whatever the header and explanation leave of the panel.
	keptExplanation, visibleRows, needIndicator := panelListRows(height-len(lines), explanation, len(items))
	lines = append(lines, keptExplanation...)

	// Scrolling
	startIdx := m.scrollOffset[panel]
	if selectedIdx >= startIdx+visibleRows {
		startIdx = selectedIdx - visibleRows + 1
	}
	if selectedIdx < startIdx {
		startIdx = selectedIdx
	}
	m.scrollOffset[panel] = startIdx

	endIdx := startIdx + visibleRows
	if endIdx > len(items) {
		endIdx = len(items)
	}

	for i := startIdx; i < endIdx; i++ {
		item := items[i]
		isSelected := isFocused && i == selectedIdx

		row := m.renderInsightRow(item.ID, item.Value, width-4, isSelected, t)
		lines = append(lines, row)
	}

	// Scroll indicator
	if needIndicator {
		scrollInfo := fmt.Sprintf("↕ %d/%d", selectedIdx+1, len(items))
		scrollStyle := t.Renderer.NewStyle().
			Foreground(t.Subtext).
			Align(lipgloss.Center).
			Width(width - 4)
		lines = append(lines, scrollStyle.Render(scrollInfo))
	}

	return panelStyle.Render(fitPanelBody(lines, width, height))
}

func (m *InsightsModel) renderInsightRow(id string, value float64, width int, isSelected bool, t Theme) string {
	issue := m.issueMap[id]

	// Format value
	var valueStr string
	if value >= 1.0 {
		valueStr = fmt.Sprintf("%.1f", value)
	} else if value >= 0.01 {
		valueStr = fmt.Sprintf("%.3f", value)
	} else {
		valueStr = fmt.Sprintf("%.2e", value)
	}

	// Build row content
	var rowBuilder strings.Builder

	// Selection indicator
	if isSelected {
		rowBuilder.WriteString(t.Renderer.NewStyle().Foreground(t.Primary).Bold(true).Render("▸ "))
	} else {
		rowBuilder.WriteString("  ")
	}

	// Value badge
	valueStyle := t.Renderer.NewStyle().
		Background(lipgloss.AdaptiveColor{Light: "#E8E8E8", Dark: "#3D3D3D"}).
		Foreground(t.Primary).
		Bold(true).
		Padding(0, 1)
	rowBuilder.WriteString(valueStyle.Render(valueStr))
	rowBuilder.WriteString(" ")

	// Issue content
	if issue != nil {
		// Type icon - measure actual display width for proper alignment
		icon, iconColor := t.GetTypeIcon(string(issue.IssueType))
		iconRendered := t.Renderer.NewStyle().Foreground(iconColor).Render(icon)
		rowBuilder.WriteString(iconRendered)
		rowBuilder.WriteString(" ")

		// Status indicator
		statusColor := t.GetStatusColor(string(issue.Status))
		statusDot := t.Renderer.NewStyle().Foreground(statusColor).Render("●")
		rowBuilder.WriteString(statusDot)
		rowBuilder.WriteString(" ")

		badgePrefix := ""
		if m.whatIfBatchSet[id] {
			badgePrefix += "[W] "
		}
		if m.isIssueNotReady(id) {
			badgePrefix += "[not-ready] "
		}

		// Title (truncated) - leave room for description preview
		// Calculate actual used width by measuring rendered content
		// Selection(2) + valueBadge(rendered) + space(1) + icon(measured) + space(1) + dot(1) + space(1)
		usedWidth := 2 + lipgloss.Width(valueStyle.Render(valueStr)) + 1 + lipgloss.Width(icon) + 1 + 1 + 1 + lipgloss.Width(badgePrefix)
		remainingWidth := width - usedWidth
		titleWidth := remainingWidth * 2 / 3         // Title gets 2/3 of remaining
		descWidth := remainingWidth - titleWidth - 3 // -3 for " - "

		if titleWidth < 10 {
			titleWidth = 10
		}
		if descWidth < 5 {
			descWidth = 0 // Don't show description if not enough space
		}

		if badgePrefix != "" {
			badgeStyle := t.Renderer.NewStyle().Foreground(t.Secondary).Bold(true)
			rowBuilder.WriteString(badgeStyle.Render(badgePrefix))
		}
		title := truncateRunesHelper(issue.Title, titleWidth, "…")

		titleStyle := t.Renderer.NewStyle()
		if isSelected {
			titleStyle = titleStyle.Foreground(t.Primary).Bold(true)
		}
		rowBuilder.WriteString(titleStyle.Render(title))

		// Description preview (if space allows)
		if descWidth > 0 && issue.Description != "" {
			// Clean up description - remove newlines, trim whitespace
			desc := strings.Join(strings.Fields(issue.Description), " ")
			desc = truncateRunesHelper(desc, descWidth, "…")
			descStyle := t.Renderer.NewStyle().Foreground(t.Subtext).Italic(true)
			rowBuilder.WriteString(t.Renderer.NewStyle().Foreground(t.Secondary).Render(" - "))
			rowBuilder.WriteString(descStyle.Render(desc))
		}
	} else {
		// Fallback: just show ID
		idTrunc := truncateRunesHelper(id, width-12-len(valueStr), "…")
		idStyle := t.Renderer.NewStyle().Foreground(t.Secondary)
		if isSelected {
			idStyle = idStyle.Foreground(t.Primary).Bold(true)
		}
		rowBuilder.WriteString(idStyle.Render(idTrunc))
	}

	return rowBuilder.String()
}

func (m *InsightsModel) renderCyclesPanel(width, height int, t Theme) string {
	info := metricDescriptions[PanelCycles]
	isFocused := m.focusedPanel == PanelCycles
	cycles := m.insights.Cycles

	// Check if cycles detection was skipped
	skipped, skipReason := m.isPanelSkipped(PanelCycles)

	borderColor := t.Secondary
	if isFocused {
		borderColor = t.Primary
	}
	if skipped {
		borderColor = t.Subtext // Dimmed for skipped panels
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width).
		Height(height).
		Padding(0, 1)

	titleStyle := t.Renderer.NewStyle().Bold(true)
	if skipped {
		titleStyle = titleStyle.Foreground(t.Subtext)
	} else if isFocused {
		titleStyle = titleStyle.Foreground(t.Primary)
	} else {
		titleStyle = titleStyle.Foreground(t.Secondary)
	}

	// Use slice + JoinVertical pattern (like Board) instead of strings.Builder + manual newlines
	var lines []string

	// Header
	truncReason := m.cyclesTruncationReason()
	var headerLine string
	if skipped {
		headerLine = fmt.Sprintf("%s %s [Skipped]", info.Icon, info.Title)
	} else if truncReason != "" {
		headerLine = fmt.Sprintf("%s %s (%d, capped)", info.Icon, info.Title, len(cycles))
	} else {
		headerLine = fmt.Sprintf("%s %s (%d)", info.Icon, info.Title, len(cycles))
	}
	lines = append(lines, titleStyle.Render(headerLine))

	subtitleStyle := t.Renderer.NewStyle().Foreground(t.Subtext).Italic(true)
	if !skipped && truncReason != "" {
		warnSubStyle := t.Renderer.NewStyle().Foreground(t.Blocked).Italic(true)
		lines = append(lines, warnSubStyle.Render(truncateRunesHelper("⚠ "+truncReason, max(12, width-4), "…")))
	} else {
		lines = append(lines, subtitleStyle.Render(info.ShortDesc))
	}

	// Explanation (if enabled) - render as markdown for **bold** etc.
	var explanation []string
	if m.showExplanations {
		explanation = strings.Split(strings.TrimRight(m.renderMarkdownExplanation(info.WhatIs, width-4), "\n"), "\n")
	}

	// If skipped, show skip reason
	if skipped {
		lines = append(lines, explanation...)
		skipStyle := t.Renderer.NewStyle().
			Foreground(t.Subtext).
			Italic(true).
			Width(width - 4).
			Align(lipgloss.Center)

		reason := skipReason
		if reason == "" {
			reason = "Skipped for performance"
		}
		lines = append(lines, skipStyle.Render(reason))
		lines = append(lines, skipStyle.Render("Use --force-full-analysis to compute"))

		return panelStyle.Render(fitPanelBody(lines, width, height))
	}

	if len(cycles) == 0 {
		lines = append(lines, explanation...)
		healthyStyle := t.Renderer.NewStyle().
			Foreground(t.Open).
			Bold(true)
		lines = append(lines, healthyStyle.Render("✓ No cycles detected"))
		lines = append(lines, t.Renderer.NewStyle().Foreground(t.Subtext).Render("Graph is acyclic (DAG)"))
	} else {
		selectedIdx := m.selectedIndex[PanelCycles]
		keptExplanation, visibleRows, needIndicator := panelListRows(height-len(lines), explanation, len(cycles))
		lines = append(lines, keptExplanation...)

		// Scrolling support for cycles (same logic as metric panels)
		startIdx := m.scrollOffset[PanelCycles]
		if selectedIdx >= startIdx+visibleRows {
			startIdx = selectedIdx - visibleRows + 1
		}
		if selectedIdx < startIdx {
			startIdx = selectedIdx
		}
		m.scrollOffset[PanelCycles] = startIdx

		endIdx := startIdx + visibleRows
		if endIdx > len(cycles) {
			endIdx = len(cycles)
		}

		for i := startIdx; i < endIdx; i++ {
			cycle := cycles[i]
			isSelected := isFocused && i == selectedIdx
			prefix := "  "
			if isSelected {
				prefix = t.Renderer.NewStyle().Foreground(t.Primary).Bold(true).Render("▸ ")
			}

			// Render cycle as chain
			cycleStr := m.renderCycleChain(cycle, width-6, t)

			warningStyle := t.Renderer.NewStyle().Foreground(t.Blocked)
			if isSelected {
				warningStyle = warningStyle.Bold(true)
			}

			lines = append(lines, prefix+warningStyle.Render(cycleStr))
		}

		// Scroll indicator
		if needIndicator {
			scrollInfo := fmt.Sprintf("↕ %d/%d", selectedIdx+1, len(cycles))
			scrollStyle := t.Renderer.NewStyle().
				Foreground(t.Subtext).
				Align(lipgloss.Center).
				Width(width - 4)
			lines = append(lines, scrollStyle.Render(scrollInfo))
		}
	}

	return panelStyle.Render(fitPanelBody(lines, width, height))
}

// renderPriorityPanel renders the priority recommendations panel (bv-91)
func (m *InsightsModel) renderPriorityPanel(width, height int, t Theme) string {
	info := metricDescriptions[PanelPriority]
	isFocused := m.focusedPanel == PanelPriority
	picks := m.topPicks

	borderColor := t.Secondary
	if isFocused {
		borderColor = t.Primary
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width).
		Height(height).
		Padding(0, 1)

	titleStyle := t.Renderer.NewStyle().Bold(true)
	if isFocused {
		titleStyle = titleStyle.Foreground(t.Primary)
	} else {
		titleStyle = titleStyle.Foreground(t.Secondary)
	}

	// Use slice + JoinVertical pattern (like Board) instead of strings.Builder + manual newlines
	var lines []string

	// Header with inline subtitle
	headerLine := fmt.Sprintf("%s %s (%d)", info.Icon, info.Title, len(picks))
	subtitleStyle := t.Renderer.NewStyle().Foreground(t.Subtext).Italic(true)
	headerWithSubtitle := titleStyle.Render(headerLine) + "  " + subtitleStyle.Render(info.ShortDesc)
	lines = append(lines, headerWithSubtitle)

	if len(picks) == 0 {
		emptyStyle := t.Renderer.NewStyle().
			Foreground(t.Subtext).
			Italic(true)
		lines = append(lines, emptyStyle.Render("No priority recommendations available. Run 'bv --robot-triage' to generate."))
		return panelStyle.Render(fitPanelBody(lines, width, height))
	}

	selectedIdx := m.selectedIndex[PanelPriority]
	// For horizontal layout, show items side by side: up to 5, each at least
	// 30 cells wide, within the panel's content width.
	contentWidth := max(width-2, 1)
	visibleItems := min(len(picks), 5, max(contentWidth/30, 1))
	itemWidth := contentWidth / visibleItems

	// Scrolling for selection
	startIdx := m.scrollOffset[PanelPriority]
	if selectedIdx >= startIdx+visibleItems {
		startIdx = selectedIdx - visibleItems + 1
	}
	if selectedIdx < startIdx {
		startIdx = selectedIdx
	}
	m.scrollOffset[PanelPriority] = startIdx

	endIdx := startIdx + visibleItems
	if endIdx > len(picks) {
		endIdx = len(picks)
	}

	// The item cards get whatever the header, scroll indicator and hash
	// footer leave; each card's border takes 2 of those lines.
	footerLines := 0
	if len(picks) > visibleItems {
		footerLines++
	}
	if m.triageDataHash != "" {
		footerLines++
	}
	itemHeight := max(height-1-footerLines-2, 1)

	// Render picks horizontally
	var pickRenderings []string
	for i := startIdx; i < endIdx; i++ {
		pick := picks[i]
		isSelected := isFocused && i == selectedIdx
		pickRenderings = append(pickRenderings, m.renderPriorityItem(pick, itemWidth, itemHeight, isSelected, t))
	}

	lines = append(lines, lipgloss.JoinHorizontal(lipgloss.Top, pickRenderings...))

	// Scroll indicator
	if len(picks) > visibleItems {
		scrollInfo := fmt.Sprintf("◀ %d/%d ▶", selectedIdx+1, len(picks))
		scrollStyle := t.Renderer.NewStyle().
			Foreground(t.Subtext).
			Align(lipgloss.Center).
			Width(width - 4)
		lines = append(lines, scrollStyle.Render(scrollInfo))
	}

	// Data hash footer (bv-93)
	if m.triageDataHash != "" {
		hashStyle := t.Renderer.NewStyle().
			Foreground(t.Subtext).
			Italic(true).
			Align(lipgloss.Right).
			Width(width - 4)
		lines = append(lines, hashStyle.Render("📊 "+m.triageDataHash))
	}

	return panelStyle.Render(fitPanelBody(lines, width, height))
}

// renderMiniBar renders a compact progress bar for metric visualization (bv-93)
// label: 2-char label (e.g., "PR", "BW", "TI")
// value: normalized 0.0-1.0
// width: total width for the bar (including label)
func (m *InsightsModel) renderMiniBar(label string, value float64, width int, t Theme) string {
	// Ensure value is in range
	if value < 0 {
		value = 0
	}
	if value > 1 {
		value = 1
	}

	prefix := label + ":"
	prefixLen := len([]rune(prefix))

	// Bar width = total - prefix
	barWidth := width - prefixLen
	if barWidth < 1 {
		// Not enough space for any bar
		if width >= prefixLen {
			return t.Renderer.NewStyle().Foreground(t.Subtext).Render(prefix)
		}
		return ""
	}

	filled := int(float64(barWidth) * value)
	if filled > barWidth {
		filled = barWidth
	}

	// Color based on value intensity
	var barColor lipgloss.AdaptiveColor
	switch {
	case value >= 0.7:
		barColor = lipgloss.AdaptiveColor{Light: "#50FA7B", Dark: "#50FA7B"} // Green - high
	case value >= 0.4:
		barColor = lipgloss.AdaptiveColor{Light: "#FFB86C", Dark: "#FFB86C"} // Orange - medium
	default:
		barColor = lipgloss.AdaptiveColor{Light: "#6272A4", Dark: "#6272A4"} // Gray - low
	}

	labelStyle := t.Renderer.NewStyle().Foreground(t.Subtext)
	filledStyle := t.Renderer.NewStyle().Foreground(barColor)
	emptyStyle := t.Renderer.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#3D3D3D", Dark: "#3D3D3D"})

	filledBar := strings.Repeat("█", filled)
	emptyBar := strings.Repeat("░", barWidth-filled)

	return labelStyle.Render(prefix) + filledStyle.Render(filledBar) + emptyStyle.Render(emptyBar)
}

// renderPriorityItem renders a single priority recommendation item
func (m *InsightsModel) renderPriorityItem(pick analysis.TopPick, width, height int, isSelected bool, t Theme) string {
	itemStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		Width(width-2).
		Height(height).
		Padding(0, 1)

	if isSelected {
		itemStyle = itemStyle.BorderForeground(t.Primary)
	} else {
		itemStyle = itemStyle.BorderForeground(t.Secondary)
	}

	var sb strings.Builder

	// Selection indicator + Score badge
	if isSelected {
		sb.WriteString(t.Renderer.NewStyle().Foreground(t.Primary).Bold(true).Render("▸ "))
	} else {
		sb.WriteString("  ")
	}

	// Score badge
	scoreStr := fmt.Sprintf("%.2f", pick.Score)
	scoreStyle := t.Renderer.NewStyle().
		Background(lipgloss.AdaptiveColor{Light: "#E8E8E8", Dark: "#3D3D3D"}).
		Foreground(t.Primary).
		Bold(true).
		Padding(0, 1)
	sb.WriteString(strings.TrimRight(scoreStyle.Render(scoreStr), "\n\r"))
	sb.WriteString("\n")

	// Issue details
	issue := m.issueMap[pick.ID]
	if issue != nil {
		// Type icon + Status
		icon, iconColor := t.GetTypeIcon(string(issue.IssueType))
		statusColor := t.GetStatusColor(string(issue.Status))

		sb.WriteString(t.Renderer.NewStyle().Foreground(iconColor).Render(icon))
		sb.WriteString(" ")
		sb.WriteString(t.Renderer.NewStyle().Foreground(statusColor).Bold(true).Render(strings.ToUpper(string(issue.Status))))
		sb.WriteString(" ")
		sb.WriteString(GetPriorityIcon(issue.Priority))
		sb.WriteString(fmt.Sprintf("P%d", issue.Priority))
		if m.whatIfBatchSet[pick.ID] {
			sb.WriteString(" " + t.Renderer.NewStyle().Foreground(t.Primary).Bold(true).Render("[W]"))
		}
		if m.isIssueNotReady(pick.ID) {
			sb.WriteString(" " + t.Renderer.NewStyle().Foreground(t.Subtext).Render("[not-ready]"))
		}
		sb.WriteString("\n")

		// Title (truncated)
		titleWidth := width - 6
		title := truncateRunesHelper(issue.Title, titleWidth, "…")
		titleStyle := t.Renderer.NewStyle()
		if isSelected {
			titleStyle = titleStyle.Foreground(t.Primary).Bold(true)
		}
		sb.WriteString(strings.TrimRight(titleStyle.Render(title), "\n\r"))
		sb.WriteString("\n")
	} else {
		// Fallback to ID + Title from pick
		idStyle := t.Renderer.NewStyle().Foreground(t.Secondary)
		sb.WriteString(strings.TrimRight(idStyle.Render(pick.ID), "\n\r"))
		sb.WriteString("\n")
		titleStyle := t.Renderer.NewStyle()
		if isSelected {
			titleStyle = titleStyle.Foreground(t.Primary).Bold(true)
		}
		sb.WriteString(strings.TrimRight(titleStyle.Render(truncateRunesHelper(pick.Title, width-6, "…")), "\n\r"))
		sb.WriteString("\n")
	}

	// PR/BW/Impact mini-bars (bv-93)
	rec := m.recommendationMap[pick.ID]
	if rec != nil {
		barWidth := width - 4
		if barWidth > 20 {
			barWidth = 20 // Cap bar width for readability
		}
		sb.WriteString(strings.TrimRight(m.renderMiniBar("PR", rec.Breakdown.PageRankNorm, barWidth, t), "\n\r"))
		sb.WriteString(" ")
		sb.WriteString(strings.TrimRight(m.renderMiniBar("BW", rec.Breakdown.BetweennessNorm, barWidth, t), "\n\r"))
		sb.WriteString("\n")
		sb.WriteString(strings.TrimRight(m.renderMiniBar("TI", rec.Breakdown.TimeToImpactNorm, barWidth, t), "\n\r"))
		sb.WriteString("\n")
	}

	// Unblocks indicator
	if pick.Unblocks > 0 {
		unblockStyle := t.Renderer.NewStyle().Foreground(t.Open).Bold(true)
		sb.WriteString(strings.TrimRight(unblockStyle.Render(fmt.Sprintf("↳ Unblocks %d", pick.Unblocks)), "\n\r"))
		sb.WriteString("\n")
	}

	// Reasons (compact) - reduced to 1 reason to save space for bars
	reasonStyle := t.Renderer.NewStyle().Foreground(t.Subtext).Italic(true)
	for i, reason := range pick.Reasons {
		if i >= 1 { // Show max 1 reason (reduced from 2 to fit bars)
			break
		}
		reasonTrunc := truncateRunesHelper(reason, width-8, "…")
		sb.WriteString(strings.TrimRight(reasonStyle.Render("• "+reasonTrunc), "\n\r"))
		sb.WriteString("\n")
	}

	// width-2 is the card's lipgloss Width; its content is 2 narrower.
	return itemStyle.Render(fitBlock(strings.TrimRight(sb.String(), "\n"), max(width-4, 1), max(height, 1)))
}

// renderHeatmapPanel renders a priority/depth heatmap visualization (bv-95)
// Maps priority score (X) vs critical-path depth (Y) with color for urgency
// Enhanced with cell selection, drill-down, and background gradient colors (bv-t4yg)
func (m *InsightsModel) renderHeatmapPanel(width, height int, t Theme) string {
	isFocused := m.focusedPanel == PanelPriority

	borderColor := t.Secondary
	if isFocused {
		borderColor = t.Primary
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width).
		Height(height).
		Padding(0, 1)

	// If in drill-down mode, delegate to drill-down renderer
	if m.heatmapDrill {
		return panelStyle.Render(fitPanelBody([]string{m.renderHeatmapDrillDown(width-4, t)}, width, height))
	}

	var sb strings.Builder

	// Header with navigation hint
	titleStyle := t.Renderer.NewStyle().Bold(true)
	if isFocused {
		titleStyle = titleStyle.Foreground(t.Primary)
	} else {
		titleStyle = titleStyle.Foreground(t.Secondary)
	}
	sb.WriteString(strings.TrimRight(titleStyle.Render("📊 Priority Heatmap"), "\n\r"))
	sb.WriteString("  ")
	subtitleStyle := t.Renderer.NewStyle().Foreground(t.Subtext).Italic(true)
	sb.WriteString(strings.TrimRight(subtitleStyle.Render("j/k/h/l=navigate Enter=drill H=toggle"), "\n\r"))
	sb.WriteString("\n")

	if m.insights.Stats == nil || len(m.topPicks) == 0 {
		emptyStyle := t.Renderer.NewStyle().
			Foreground(t.Subtext).
			Italic(true)
		sb.WriteString(strings.TrimRight(emptyStyle.Render("No data available. Run 'bv --robot-triage' to generate."), "\n\r"))
		return panelStyle.Render(fitPanelBody([]string{sb.String()}, width, height))
	}

	// Use cached grid data (populated by rebuildHeatmapGrid)
	if m.heatmapGrid == nil {
		m.rebuildHeatmapGrid()
	}

	depthLabels := []string{"D=0", "D1-2", "D3-5", "D6-10", "D10+"}
	scoreLabels := []string{"0-.2", ".2-.4", ".4-.6", ".6-.8", ".8-1"}

	// Calculate max for normalization
	maxCount := 1
	rowTotals := make([]int, len(depthLabels))
	colTotals := make([]int, len(scoreLabels))
	grandTotal := 0

	for i, row := range m.heatmapGrid {
		for j, c := range row {
			if c > maxCount {
				maxCount = c
			}
			rowTotals[i] += c
			colTotals[j] += c
			grandTotal += c
		}
	}

	// Axis title
	sb.WriteString(strings.TrimRight(t.Renderer.NewStyle().Foreground(t.Subtext).Italic(true).Render(
		"      ──── Priority Score ────  Low→High"), "\n\r"))
	sb.WriteString("\n")

	// Render header row (score labels) with "Total" column
	cellWidth := (width - 18) / (len(scoreLabels) + 1) // +1 for total column
	if cellWidth < 5 {
		cellWidth = 5
	}

	headerStyle := t.Renderer.NewStyle().Foreground(t.Secondary).Bold(true)
	sb.WriteString(fmt.Sprintf("%5s │", "Depth"))
	for _, label := range scoreLabels {
		sb.WriteString(headerStyle.Render(fmt.Sprintf("%*s", cellWidth, label)))
	}
	sb.WriteString(headerStyle.Render(fmt.Sprintf("%*s", cellWidth, "Tot")))
	sb.WriteString("\n")

	// Separator
	sb.WriteString(fmt.Sprintf("%5s─┼", "─────"))
	for range scoreLabels {
		sb.WriteString(strings.Repeat("─", cellWidth))
	}
	sb.WriteString(strings.Repeat("─", cellWidth)) // Total column separator
	sb.WriteString("\n")

	// Render each depth row with selection highlighting
	for i, depthLabel := range depthLabels {
		labelStyle := t.Renderer.NewStyle().Foreground(t.Secondary)
		sb.WriteString(labelStyle.Render(fmt.Sprintf("%5s", depthLabel)))
		sb.WriteString(" │")

		for j := range scoreLabels {
			count := 0
			if i < len(m.heatmapGrid) && j < len(m.heatmapGrid[i]) {
				count = m.heatmapGrid[i][j]
			}
			isSelected := isFocused && i == m.heatmapRow && j == m.heatmapCol
			sb.WriteString(m.renderHeatmapCell(count, maxCount, cellWidth, isSelected, t))
		}

		// Row total
		totalStyle := t.Renderer.NewStyle().Foreground(t.Subtext)
		sb.WriteString(totalStyle.Render(fmt.Sprintf("%*d", cellWidth, rowTotals[i])))
		sb.WriteString("\n")
	}

	// Column totals row
	sb.WriteString(fmt.Sprintf("%5s─┼", "─────"))
	for range scoreLabels {
		sb.WriteString(strings.Repeat("─", cellWidth))
	}
	sb.WriteString(strings.Repeat("─", cellWidth))
	sb.WriteString("\n")

	totalLabelStyle := t.Renderer.NewStyle().Foreground(t.Secondary).Bold(true)
	sb.WriteString(totalLabelStyle.Render(fmt.Sprintf("%5s", "Tot")))
	sb.WriteString(" │")
	totalStyle := t.Renderer.NewStyle().Foreground(t.Subtext)
	for _, ct := range colTotals {
		sb.WriteString(totalStyle.Render(fmt.Sprintf("%*d", cellWidth, ct)))
	}
	sb.WriteString(t.Renderer.NewStyle().Foreground(t.Primary).Bold(true).Render(
		fmt.Sprintf("%*d", cellWidth, grandTotal)))
	sb.WriteString("\n")

	// Selection info bar (with bounds checking for safety)
	if isFocused && m.heatmapRow >= 0 && m.heatmapRow < len(depthLabels) &&
		m.heatmapCol >= 0 && m.heatmapCol < len(scoreLabels) {
		sb.WriteString("\n")
		selCount := m.HeatmapCellCount()
		selStyle := t.Renderer.NewStyle().Foreground(t.Primary)
		sb.WriteString(selStyle.Render(fmt.Sprintf("Selected: %s × %s (%d issues)",
			depthLabels[m.heatmapRow], scoreLabels[m.heatmapCol], selCount)))
		if selCount > 0 {
			sb.WriteString(t.Renderer.NewStyle().Foreground(t.Subtext).Italic(true).Render(" [Enter to view]"))
		}
	}

	// Legend with gradient colors
	sb.WriteString("\n")
	sb.WriteString(m.renderHeatmapLegend(t))

	return panelStyle.Render(fitPanelBody([]string{sb.String()}, width, height))
}

// renderHeatmapCell renders a single cell with background gradient color (bv-t4yg)
func (m *InsightsModel) renderHeatmapCell(count, maxCount, width int, isSelected bool, t Theme) string {
	if count == 0 {
		// Empty cell
		style := t.Renderer.NewStyle().Foreground(t.Secondary)
		if isSelected {
			style = style.Reverse(true)
		}
		return style.Render(fmt.Sprintf("%*s", width, "·"))
	}

	// Color based on count intensity using gradient
	intensity := float64(count) / float64(maxCount)
	bg, fg := GetHeatGradientColorBg(intensity)

	cellStyle := t.Renderer.NewStyle().
		Background(bg).
		Foreground(fg).
		Bold(count >= maxCount/2)

	if isSelected {
		cellStyle = cellStyle.Reverse(true)
	}

	// Show just the count centered
	return cellStyle.Render(fmt.Sprintf("%*d", width, count))
}

// renderHeatmapLegend renders the color gradient legend (bv-t4yg)
func (m *InsightsModel) renderHeatmapLegend(t Theme) string {
	var sb strings.Builder

	legendStyle := t.Renderer.NewStyle().Foreground(t.Subtext)
	sb.WriteString(legendStyle.Render("Heat: "))

	// Show gradient samples
	samples := []struct {
		intensity float64
		label     string
	}{
		{0.0, "·"},
		{0.2, "few"},
		{0.4, "some"},
		{0.6, "many"},
		{0.8, "hot"},
		{1.0, "max"},
	}

	for _, s := range samples {
		bg, fg := GetHeatGradientColorBg(s.intensity)
		sampleStyle := t.Renderer.NewStyle().Background(bg).Foreground(fg)
		sb.WriteString(sampleStyle.Render(fmt.Sprintf(" %s ", s.label)))
		sb.WriteString(" ")
	}

	return sb.String()
}

// renderHeatmapDrillDown renders the drill-down view showing issues in selected cell (bv-t4yg)
func (m *InsightsModel) renderHeatmapDrillDown(width int, t Theme) string {
	var sb strings.Builder

	depthLabels := []string{"D=0", "D1-2", "D3-5", "D6-10", "D10+"}
	scoreLabels := []string{"0-.2", ".2-.4", ".4-.6", ".6-.8", ".8-1"}

	// Header showing which cell we're viewing (with bounds checking)
	depthLabel := "?"
	scoreLabel := "?"
	if m.heatmapRow >= 0 && m.heatmapRow < len(depthLabels) {
		depthLabel = depthLabels[m.heatmapRow]
	}
	if m.heatmapCol >= 0 && m.heatmapCol < len(scoreLabels) {
		scoreLabel = scoreLabels[m.heatmapCol]
	}
	titleStyle := t.Renderer.NewStyle().Bold(true).Foreground(t.Primary)
	sb.WriteString(titleStyle.Render(fmt.Sprintf("📋 Issues in %s × %s (%d items)",
		depthLabel, scoreLabel, len(m.heatmapIssues))))
	sb.WriteString("\n")

	// Navigation hints
	hintStyle := t.Renderer.NewStyle().Foreground(t.Subtext).Italic(true)
	sb.WriteString(hintStyle.Render("j/k=navigate Enter=view Esc=back"))
	sb.WriteString("\n\n")

	if len(m.heatmapIssues) == 0 {
		sb.WriteString(t.Renderer.NewStyle().Foreground(t.Subtext).Italic(true).Render("No issues in this cell"))
		return sb.String()
	}

	// Scrollable list of issues
	maxVisible := 10
	startIdx := 0
	if m.heatmapDrillIdx >= maxVisible {
		startIdx = m.heatmapDrillIdx - maxVisible + 1
	}
	endIdx := startIdx + maxVisible
	if endIdx > len(m.heatmapIssues) {
		endIdx = len(m.heatmapIssues)
	}

	for i := startIdx; i < endIdx; i++ {
		issueID := m.heatmapIssues[i]
		isSelected := i == m.heatmapDrillIdx
		sb.WriteString(m.renderDrillDownIssue(issueID, isSelected, width, t))
		sb.WriteString("\n")
	}

	// Scroll indicator
	if len(m.heatmapIssues) > maxVisible {
		scrollStyle := t.Renderer.NewStyle().Foreground(t.Subtext)
		sb.WriteString(scrollStyle.Render(fmt.Sprintf("\n↕ %d/%d", m.heatmapDrillIdx+1, len(m.heatmapIssues))))
	}

	return sb.String()
}

// renderDrillDownIssue renders a single issue in the drill-down list (bv-t4yg)
func (m *InsightsModel) renderDrillDownIssue(issueID string, isSelected bool, width int, t Theme) string {
	var sb strings.Builder

	issue := m.issueMap[issueID]
	if issue == nil {
		style := t.Renderer.NewStyle().Foreground(t.Subtext)
		if isSelected {
			style = style.Reverse(true)
		}
		return style.Render(fmt.Sprintf("  %s (not found)", issueID))
	}

	// Selection indicator
	if isSelected {
		sb.WriteString(t.Renderer.NewStyle().Foreground(t.Primary).Bold(true).Render("▸ "))
	} else {
		sb.WriteString("  ")
	}

	// Type icon
	icon := "•"
	switch issue.IssueType {
	case "bug":
		icon = "🐛"
	case "feature":
		icon = "✨"
	case "task":
		icon = "📋"
	case "chore":
		icon = "🔧"
	case "epic":
		icon = "🎯"
	}
	sb.WriteString(icon + " ")

	// Status indicator (matches model.Status constants)
	statusColor := t.Secondary
	switch issue.Status {
	case "open":
		statusColor = t.Open
	case "in_progress":
		statusColor = t.InProgress
	case "closed":
		statusColor = t.Closed
	case "blocked":
		statusColor = t.Blocked
	}
	statusStyle := t.Renderer.NewStyle().Foreground(statusColor)
	sb.WriteString(statusStyle.Render(fmt.Sprintf("[%s] ", issue.Status)))

	// Priority if available (0 = P0 critical, 1-4 = P1-P4)
	if issue.Priority >= 0 {
		priStyle := t.Renderer.NewStyle().Foreground(t.Subtext)
		sb.WriteString(priStyle.Render(fmt.Sprintf("P%d ", issue.Priority)))
	}
	if m.whatIfBatchSet[issueID] {
		sb.WriteString(t.Renderer.NewStyle().Foreground(t.Primary).Bold(true).Render("[W] "))
	}
	if m.isIssueNotReady(issueID) {
		sb.WriteString(t.Renderer.NewStyle().Foreground(t.Subtext).Render("[not-ready] "))
	}

	// Title (truncated)
	titleWidth := width - 20
	if titleWidth < 20 {
		titleWidth = 20
	}
	title := truncateRunesHelper(issue.Title, titleWidth, "…")
	titleStyle := t.Base
	if isSelected {
		titleStyle = titleStyle.Bold(true)
	}
	sb.WriteString(titleStyle.Render(title))

	return sb.String()
}

func (m *InsightsModel) renderCycleChain(cycle []string, maxWidth int, t Theme) string {
	if len(cycle) == 0 {
		return ""
	}

	// Build chain: A → B → C → A
	var parts []string
	for _, id := range cycle {
		// Try to get short title (check both key existence and nil value)
		if issue, ok := m.issueMap[id]; ok && issue != nil {
			shortTitle := truncateRunesHelper(issue.Title, 15, "…")
			parts = append(parts, shortTitle)
		} else {
			parts = append(parts, truncateRunesHelper(id, 12, "…"))
		}
	}
	// Close the cycle
	if len(parts) > 0 {
		parts = append(parts, parts[0])
	}

	chain := strings.Join(parts, " → ")
	if len([]rune(chain)) > maxWidth {
		chain = truncateRunesHelper(chain, maxWidth, "…")
	}
	return chain
}

// buildDetailMarkdown generates markdown content for the detail panel
func (m *InsightsModel) buildDetailMarkdown(selectedID string) string {
	issue := m.issueMap[selectedID]
	if issue == nil {
		return ""
	}

	var sb strings.Builder

	// === HEADER: Title with Type Icon ===
	sb.WriteString(fmt.Sprintf("# %s %s\n\n", GetTypeIconMD(string(issue.IssueType)), issue.Title))

	// === Meta fields ===
	// One "**Field:** value" list item each, so every value gets the rest of
	// its line. A Markdown table here was stretched to the renderer width with
	// its columns widened evenly, leaving a wide label column and a narrow
	// value column (#214). (Glamour joins hard-line-break lines, so a list it
	// is.)
	meta := func(field, value string) {
		sb.WriteString(fmt.Sprintf("- **%s:** %s\n", field, value))
	}
	meta("ID", fmt.Sprintf("`%s`", issue.ID))
	statusLine := fmt.Sprintf("**%s**", strings.ToUpper(string(issue.Status)))
	if m.isIssueNotReady(issue.ID) {
		statusLine += " `[not-ready]`"
	}
	meta("Status", statusLine)
	if m.whatIfBatchResult != nil && len(m.whatIfBatchResult.IssueIDs) > 0 {
		extra := ""
		if m.whatIfBatchResult.SynergyUnblocks > 0 {
			extra = fmt.Sprintf(", ★ %d synergy", m.whatIfBatchResult.SynergyUnblocks)
		}
		meta("Batch What-If", fmt.Sprintf("%d selected (`%s`) → +%d direct (+%d total%s)",
			len(m.whatIfBatchResult.IssueIDs),
			strings.Join(m.whatIfBatchResult.IssueIDs, "`, `"),
			m.whatIfBatchResult.Delta.DirectUnblocks,
			m.whatIfBatchResult.Delta.TransitiveUnblocks,
			extra))
	}
	meta("Priority", fmt.Sprintf("%s P%d", GetPriorityIcon(issue.Priority), issue.Priority))
	if issue.Assignee != "" {
		meta("Assignee", "@"+issue.Assignee)
	}
	if strings.TrimSpace(issue.SourceRepo) != "" {
		meta("Repo", fmt.Sprintf("`%s`", strings.TrimSpace(issue.SourceRepo)))
	}
	if issue.EstimatedMinutes != nil && *issue.EstimatedMinutes > 0 {
		meta("Estimate", formatEstimateDuration(*issue.EstimatedMinutes))
	}
	if strings.TrimSpace(issue.CreatedBy) != "" {
		meta("Created By", "@"+strings.TrimSpace(issue.CreatedBy))
	}
	meta("Created", issue.CreatedAt.Format("2006-01-02"))
	if issue.DueDate != nil {
		meta("Due", issue.DueDate.Format("2006-01-02"))
	}
	if issue.DeferUntil != nil {
		meta("Deferred Until", issue.DeferUntil.Format("2006-01-02"))
	}
	// External reference (e.g. a linked spec/report path or JIRA ticket).
	// `br show` surfaces this as a "Ref:" line; mirror it here so the link is
	// visible in the TUI instead of forcing it into the description (#172).
	if issue.ExternalRef != nil && *issue.ExternalRef != "" {
		meta("External Ref", fmt.Sprintf("`%s`", *issue.ExternalRef))
	}
	if strings.TrimSpace(issue.CloseReason) != "" {
		meta("Close Reason", strings.TrimSpace(issue.CloseReason))
	}
	if !isClosedLikeStatus(issue.Status) && m.priorityHints != nil {
		if hint := m.priorityHints[selectedID]; hint != nil && hint.SuggestedPriority != issue.Priority {
			arrow := "↓"
			if hint.Direction == "increase" {
				arrow = "↑"
			}
			reasonSuffix := ""
			if len(hint.Reasoning) > 0 {
				reasonSuffix = " — " + strings.Join(hint.Reasoning[:min(2, len(hint.Reasoning))], "; ")
			}
			meta("Priority Hint", fmt.Sprintf("%s **P%d → P%d** (%.0f%% conf)%s",
				arrow, hint.CurrentPriority, hint.SuggestedPriority, hint.Confidence*100, reasonSuffix))
		}
	}
	if !isClosedLikeStatus(issue.Status) && len(m.recommendations) > 0 {
		for _, rec := range m.recommendations {
			if rec.ID != selectedID {
				continue
			}
			rs := rec.Breakdown.RiskSignals
			if rec.Breakdown.RiskExplanation != "" || (rs != nil && rs.CompositeRisk > 0.25) {
				var parts []string
				if rs != nil {
					if rs.FanVariance > 0 {
						parts = append(parts, fmt.Sprintf("fan %.0f%%", rs.FanVariance*100))
					}
					if rs.ActivityChurn > 0 {
						parts = append(parts, fmt.Sprintf("churn %.0f%%", rs.ActivityChurn*100))
					}
					if rs.CrossRepoRisk > 0 {
						parts = append(parts, fmt.Sprintf("cross-repo %.0f%%", rs.CrossRepoRisk*100))
					}
					if rs.StatusRisk > 0 {
						parts = append(parts, fmt.Sprintf("status %.0f%%", rs.StatusRisk*100))
					}
				}
				expl := rec.Breakdown.RiskExplanation
				if expl == "" && rs != nil {
					expl = rs.Explanation
				}
				riskVal := fmt.Sprintf("%.0f%%", rec.Breakdown.RiskNorm*100)
				if rs != nil && rs.CompositeRisk > 0 {
					riskVal = fmt.Sprintf("%.0f%%", rs.CompositeRisk*100)
				}
				if expl != "" {
					riskVal += " — " + expl
				}
				if len(parts) > 0 {
					riskVal += " (" + strings.Join(parts, " • ") + ")"
				}
				meta("Risk Signals", riskVal)
			}
			break
		}
	}
	sb.WriteString("\n")

	// === Labels ===
	if len(issue.Labels) > 0 {
		sb.WriteString(fmt.Sprintf("**Labels:** `%s`\n\n", strings.Join(issue.Labels, "` `")))
	}

	// === Graph Metrics Section ===
	if m.insights.Stats != nil {
		stats := m.insights.Stats
		sb.WriteString("### 📊 Graph Analysis\n\n")

		// Core metrics in a compact format
		pr := stats.GetPageRankScore(selectedID)
		bt := stats.GetBetweennessScore(selectedID)
		ev := stats.GetEigenvectorScore(selectedID)
		imp := stats.GetCriticalPathScore(selectedID)
		hub := stats.GetHubScore(selectedID)
		auth := stats.GetAuthorityScore(selectedID)

		sb.WriteString(fmt.Sprintf("- **Impact Depth:** `%.0f` _(downstream chain length)_\n", imp))
		sb.WriteString(fmt.Sprintf("- **Centrality:** PR `%.4f` • BW `%.4f` • EV `%.4f`\n", pr, bt, ev))
		sb.WriteString(fmt.Sprintf("- **Flow Role:** Hub `%.4f` • Auth `%.4f`\n", hub, auth))
		sb.WriteString(fmt.Sprintf("- **Degree:** In `%d` ← → Out `%d`\n", stats.InDegree[selectedID], stats.OutDegree[selectedID]))
		if stats.IsPhase2Ready() && !isClosedLikeStatus(issue.Status) {
			structParts := make([]string, 0, 3)
			if coreMap := stats.ActiveCoreNumber(); coreMap != nil {
				if kcore, ok := coreMap[selectedID]; ok {
					structParts = append(structParts, fmt.Sprintf("K-Core `%d`", kcore))
				}
			}
			if len(stats.Cycles()) == 0 {
				if slackMap := stats.ActiveSlack(); slackMap != nil {
					if sl, ok := slackMap[selectedID]; ok {
						structParts = append(structParts, fmt.Sprintf("Slack `%.1f`", sl))
					}
				}
			}
			for _, ap := range stats.ActiveArticulationPoints() {
				if ap == selectedID {
					structParts = append(structParts, "⚠ Cut Vertex")
					break
				}
			}
			if len(structParts) > 0 {
				sb.WriteString("- **Structure:** " + strings.Join(structParts, " • ") + "\n")
			}
		}
		sb.WriteString("\n")
	}

	if advMD := m.renderAdvancedInsightsMD(); advMD != "" {
		sb.WriteString(advMD)
	}
	if preflightMD := m.renderCycleCutPreflightMD(); preflightMD != "" {
		sb.WriteString(preflightMD)
	}
	if extraMD := m.renderPriorityExtrasMD(); extraMD != "" {
		sb.WriteString(extraMD)
	}

	// === Description ===
	if issue.Description != "" {
		sb.WriteString("### Description\n\n")
		sb.WriteString(issue.Description + "\n\n")
	}

	// === Design ===
	if issue.Design != "" {
		sb.WriteString("### Design\n\n")
		sb.WriteString(issue.Design + "\n\n")
	}

	// === Acceptance Criteria ===
	if issue.AcceptanceCriteria != "" {
		sb.WriteString("### Acceptance Criteria\n\n")
		sb.WriteString(issue.AcceptanceCriteria + "\n\n")
	}

	// === Notes ===
	if issue.Notes != "" {
		sb.WriteString("### Notes\n\n")
		sb.WriteString("> " + strings.ReplaceAll(issue.Notes, "\n", "\n> ") + "\n\n")
	}

	// === Dependencies ===
	if len(issue.Dependencies) > 0 {
		sb.WriteString(fmt.Sprintf("### Dependencies (%d)\n\n", len(issue.Dependencies)))
		for _, dep := range issue.Dependencies {
			if dep == nil {
				continue
			}
			depIssue := m.issueMap[dep.DependsOnID]
			if depIssue != nil {
				sb.WriteString(fmt.Sprintf("- **%s:** %s\n", dep.Type, depIssue.Title))
			} else {
				sb.WriteString(fmt.Sprintf("- **%s:** `%s`\n", dep.Type, dep.DependsOnID))
			}
		}
		sb.WriteString("\n")
	}

	// === Calculation Proof Section ===
	if m.showCalculation && m.insights.Stats != nil {
		sb.WriteString(m.renderCalculationProofMD(selectedID))
	}

	return sb.String()
}

// renderCalculationProofMD generates markdown for calculation proof
func (m *InsightsModel) renderCalculationProofMD(selectedID string) string {
	var sb strings.Builder
	stats := m.insights.Stats
	info := metricDescriptions[m.focusedPanel]

	sb.WriteString("---\n\n")
	sb.WriteString("### 🔬 Calculation Proof\n\n")
	sb.WriteString(fmt.Sprintf("**Formula:** %s\n\n", info.FormulaHint))

	switch m.focusedPanel {
	case PanelBottlenecks:
		bw := stats.GetBetweennessScore(selectedID)
		sb.WriteString(fmt.Sprintf("**Betweenness Score:** `%.4f`\n\n", bw))
		upstream := m.findDependents(selectedID)
		downstream := m.findDependencies(selectedID)
		if len(upstream) > 0 {
			sb.WriteString(fmt.Sprintf("**Beads depending on this (%d):**\n", len(upstream)))
			for i, id := range upstream {
				if i >= 5 {
					sb.WriteString(fmt.Sprintf("- _...+%d more_\n", len(upstream)-5))
					break
				}
				sb.WriteString(fmt.Sprintf("- ↓ %s\n", m.getBeadTitle(id, 40)))
			}
			sb.WriteString("\n")
		}
		if len(downstream) > 0 {
			sb.WriteString(fmt.Sprintf("**This depends on (%d):**\n", len(downstream)))
			for i, id := range downstream {
				if i >= 5 {
					sb.WriteString(fmt.Sprintf("- _...+%d more_\n", len(downstream)-5))
					break
				}
				sb.WriteString(fmt.Sprintf("- ↑ %s\n", m.getBeadTitle(id, 40)))
			}
		}
		sb.WriteString("\n> This bead lies on many shortest paths, making it a *critical junction*.\n\n")

	case PanelKeystones:
		impact := stats.GetCriticalPathScore(selectedID)
		sb.WriteString(fmt.Sprintf("**Impact Depth:** `%.0f` levels deep\n\n", impact))
		chain := m.buildImpactChain(selectedID, int(impact))
		if len(chain) > 0 {
			sb.WriteString("**Dependency chain:**\n```\n")
			for i, id := range chain {
				indent := strings.Repeat("  ", i)
				title := m.getBeadTitle(id, 35)
				sb.WriteString(fmt.Sprintf("%s└─ %s\n", indent, title))
				if i >= 6 {
					sb.WriteString(fmt.Sprintf("%s   ... chain continues\n", indent))
					break
				}
			}
			sb.WriteString("```\n\n")
		}

	case PanelHubs:
		hubScore := stats.GetHubScore(selectedID)
		sb.WriteString(fmt.Sprintf("**Hub Score:** `%.4f`\n\n", hubScore))
		deps := m.findDependenciesWithScores(selectedID, stats.Authorities())
		if len(deps) > 0 {
			sb.WriteString("**Depends on these authorities:**\n")
			sumAuth := 0.0
			for _, d := range deps {
				sumAuth += d.score
			}
			for i, d := range deps {
				if i >= 5 {
					sb.WriteString(fmt.Sprintf("- _...+%d more_\n", len(deps)-5))
					break
				}
				sb.WriteString(fmt.Sprintf("- → %s (Auth: `%.4f`)\n", m.getBeadTitle(d.id, 30), d.score))
			}
			sb.WriteString(fmt.Sprintf("\n> Sum of %d authority scores: `%.4f`\n\n", len(deps), sumAuth))
		}

	case PanelAuthorities:
		authScore := stats.GetAuthorityScore(selectedID)
		sb.WriteString(fmt.Sprintf("**Authority Score:** `%.4f`\n\n", authScore))
		dependents := m.findDependentsWithScores(selectedID, stats.Hubs())
		if len(dependents) > 0 {
			sb.WriteString("**Hubs that depend on this:**\n")
			sumHub := 0.0
			for _, d := range dependents {
				sumHub += d.score
			}
			for i, d := range dependents {
				if i >= 5 {
					sb.WriteString(fmt.Sprintf("- _...+%d more_\n", len(dependents)-5))
					break
				}
				sb.WriteString(fmt.Sprintf("- ← %s (Hub: `%.4f`)\n", m.getBeadTitle(d.id, 30), d.score))
			}
			sb.WriteString(fmt.Sprintf("\n> Sum of %d hub scores: `%.4f`\n\n", len(dependents), sumHub))
		}

	case PanelCycles:
		idx := m.selectedIndex[PanelCycles]
		if idx >= 0 && idx < len(m.insights.Cycles) {
			cycle := m.insights.Cycles[idx]
			sb.WriteString(fmt.Sprintf("**Cycle with %d beads:**\n```\n", len(cycle)))
			for i, id := range cycle {
				arrow := "→"
				if i == len(cycle)-1 {
					arrow = "↺"
				}
				sb.WriteString(fmt.Sprintf("%s %s\n", arrow, m.getBeadTitle(id, 35)))
			}
			sb.WriteString("```\n\n")
			sb.WriteString("> These beads form a circular dependency. *Break the cycle* by removing or reversing one edge. Press `X` to preflight removing a cycle edge (`c` to copy).\n\n")
		}

	default:
		// For other panels, show generic info
		sb.WriteString(fmt.Sprintf("> %s\n\n", info.HowToUse))
	}

	return sb.String()
}

// renderCycleCutPreflightMD renders the live PanelCycles edge-removal preflight verdict
// independently of the `x` calculation-proof toggle (P26-A7 / W35-3).
func (m *InsightsModel) renderCycleCutPreflightMD() string {
	if m.focusedPanel != PanelCycles || m.cycleCutPreflight == nil {
		return ""
	}
	res := m.cycleCutPreflight
	var sb strings.Builder
	sb.WriteString("### ✂️ Cycle-Cut Removal Preflight\n\n")
	sb.WriteString(fmt.Sprintf("- **Edge:** `%s -> %s`\n", res.FromID, res.ToID))
	if !res.Exists {
		sb.WriteString(fmt.Sprintf("- **Status:** ⚠️ %s\n", res.Warning))
		sb.WriteString("\n")
		return sb.String()
	}
	if res.CyclesBefore > 0 {
		switch {
		case res.CyclesTruncated && res.WouldBreakAllCycles:
			sb.WriteString(fmt.Sprintf("- **Cycles:** breaks `≥%d` (capped) → **acyclic**\n", res.CyclesBefore))
		case res.CyclesTruncated && res.CyclesBroken > 0:
			sb.WriteString(fmt.Sprintf("- **Cycles:** breaks `≥%d` (`%d` remaining; capped)\n", res.CyclesBroken, res.CyclesAfter))
		case res.CyclesTruncated:
			sb.WriteString(fmt.Sprintf("- **Cycles:** `%d` cycles (capped, inconclusive)\n", res.CyclesBefore))
		case res.WouldBreakAllCycles:
			sb.WriteString(fmt.Sprintf("- **Cycles:** breaks `%d/%d` → **acyclic**\n", res.CyclesBroken, res.CyclesBefore))
		default:
			sb.WriteString(fmt.Sprintf("- **Cycles:** breaks `%d/%d` (`%d` remaining)\n", res.CyclesBroken, res.CyclesBefore, res.CyclesAfter))
		}
	}
	if len(res.NewlyUnblocked) > 0 {
		sb.WriteString(fmt.Sprintf("- **Newly Unblocked (%d):** `%s`\n", len(res.NewlyUnblocked), strings.Join(res.NewlyUnblocked, "`, `")))
	}
	if res.Warning != "" {
		sb.WriteString(fmt.Sprintf("- **Warning:** %s\n", res.Warning))
	}
	if res.Command != "" {
		sb.WriteString(fmt.Sprintf("- **Command (`c` to copy):** `%s`\n", res.Command))
	} else {
		sb.WriteString("- **Command:** _withheld (read-only, historical, cross-repo, or workspace source)_\n")
	}
	sb.WriteString("\n")
	return sb.String()
}

// renderAdvancedInsightsMD renders panel-specific AdvancedInsights sections for
// Cycles (CycleBreak), Priority (TopKSet + ParallelGain), Bottlenecks (ParallelCut),
// and Articulation (CoverageSet).
func (m *InsightsModel) renderAdvancedInsightsMD() string {
	adv := m.advancedInsights
	if adv == nil {
		return ""
	}

	var sb strings.Builder
	switch m.focusedPanel {
	case PanelCycles:
		if adv.CycleBreak != nil && (len(adv.CycleBreak.Suggestions) > 0 || adv.CycleBreak.Status.Capped) {
			sb.WriteString("### ✂️ Cycle Break Suggestions\n\n")
			if adv.CycleBreak.CycleCount > 0 {
				if adv.CycleBreak.Status.Capped {
					sb.WriteString(fmt.Sprintf("**Cycles Analyzed:** `%d` _(capped)_\n\n", adv.CycleBreak.CycleCount))
				} else {
					sb.WriteString(fmt.Sprintf("**Cycles Analyzed:** `%d`\n\n", adv.CycleBreak.CycleCount))
				}
			}
			if adv.CycleBreak.Status.Capped {
				notice := strings.TrimSpace(adv.CycleBreak.Status.Reason)
				if notice == "" {
					notice = "Cycle enumeration reached its configured cap; counts and suggestions reflect a bounded sample."
				}
				sb.WriteString(fmt.Sprintf("> ⚠️ %s\n\n", notice))
			}
			limit := min(5, len(adv.CycleBreak.Suggestions))
			for i := 0; i < limit; i++ {
				s := adv.CycleBreak.Suggestions[i]
				sb.WriteString(fmt.Sprintf("- **`%s -> %s`** — breaks `%d` cycle(s) _(collateral: %d)_\n",
					s.EdgeFrom, s.EdgeTo, s.Impact, s.Collateral))
			}
			if limit > 0 {
				sb.WriteString("\n")
			}
		}

	case PanelPriority:
		if adv.TopKSet != nil && len(adv.TopKSet.Items) > 0 {
			sb.WriteString("### 🎯 Greedy Unlock Set\n\n")
			sb.WriteString(fmt.Sprintf("**Total Gain:** `+%d` unlocked issues\n\n", adv.TopKSet.TotalGain))
			limit := min(5, len(adv.TopKSet.Items))
			for i := 0; i < limit; i++ {
				it := adv.TopKSet.Items[i]
				title := it.Title
				if title == "" {
					title = m.getBeadTitle(it.ID, 32)
				} else {
					title = truncateRunesHelper(title, 32, "…")
				}
				sb.WriteString(fmt.Sprintf("%d. **`%s`** (+%d) — %s\n", i+1, it.ID, it.MarginalGain, title))
			}
			sb.WriteString("\n")
		}
		if adv.ParallelGain != nil && (adv.ParallelGain.CurrentParallel > 0 || len(adv.ParallelGain.Metrics) > 0) {
			sb.WriteString("### ⚡ Parallel Gain\n\n")
			sb.WriteString(fmt.Sprintf("**Current Parallel Tracks:** `%d`\n\n", adv.ParallelGain.CurrentParallel))
			limit := min(5, len(adv.ParallelGain.Metrics))
			for i := 0; i < limit; i++ {
				pg := adv.ParallelGain.Metrics[i]
				sb.WriteString(fmt.Sprintf("- **`%s`** — `+%d` track(s) (`%d -> %d`)\n",
					pg.ID, pg.Gain, pg.CurrentParallel, pg.PotentialParallel))
			}
			sb.WriteString("\n")
		}

	case PanelBottlenecks:
		if adv.ParallelCut != nil && (adv.ParallelCut.MaxParallel > 0 || len(adv.ParallelCut.Suggestions) > 0) {
			sb.WriteString("### 🔀 Parallel Cut Suggestions\n\n")
			sb.WriteString(fmt.Sprintf("**Max Parallel Streams:** `%d`\n\n", adv.ParallelCut.MaxParallel))
			limit := min(5, len(adv.ParallelCut.Suggestions))
			for i := 0; i < limit; i++ {
				pc := adv.ParallelCut.Suggestions[i]
				title := pc.Title
				if title == "" {
					title = m.getBeadTitle(pc.ID, 30)
				} else {
					title = truncateRunesHelper(title, 30, "…")
				}
				sb.WriteString(fmt.Sprintf("- **`%s`** — `+%d` stream(s) — %s\n", pc.ID, pc.ParallelGain, title))
			}
			sb.WriteString("\n")
		}

	case PanelKeystones, PanelSlack:
		if adv.KPaths != nil && len(adv.KPaths.Paths) > 0 {
			var visiblePaths [][]string
			for _, cp := range adv.KPaths.Paths {
				if len(visiblePaths) >= 4 {
					break
				}
				if len(cp.IssueIDs) < 2 {
					continue
				}
				// Only render paths whose every node is in the current view scope so we never
				// splice out hidden intermediate nodes and fabricate nonexistent direct edges.
				intact := true
				for _, id := range cp.IssueIDs {
					if m.issueMap[id] == nil {
						intact = false
						break
					}
				}
				if intact {
					visiblePaths = append(visiblePaths, cp.IssueIDs)
				}
			}
			if len(visiblePaths) > 0 {
				sb.WriteString("### 🛤️ Top Critical Paths\n\n")
				for i, chain := range visiblePaths {
					shown := chain
					suffix := ""
					if len(shown) > 6 {
						suffix = fmt.Sprintf(" … (+%d)", len(shown)-6)
						shown = shown[:6]
					}
					sb.WriteString(fmt.Sprintf("%d. `%s`%s _(len %d)_\n", i+1, strings.Join(shown, "` → `"), suffix, len(chain)))
				}
				sb.WriteString("\n")
			}
		}

	case PanelArticulation:
		if adv.CoverageSet != nil && (adv.CoverageSet.TotalEdges > 0 || len(adv.CoverageSet.Items) > 0) {
			sb.WriteString("### 🛡️ Vertex Coverage Set\n\n")
			sb.WriteString(fmt.Sprintf("**Coverage:** `%d/%d` blocking edges (`%.0f%%`)\n\n",
				adv.CoverageSet.EdgesCovered, adv.CoverageSet.TotalEdges, adv.CoverageSet.CoverageRatio*100))
			limit := min(5, len(adv.CoverageSet.Items))
			for i := 0; i < limit; i++ {
				cv := adv.CoverageSet.Items[i]
				title := cv.Title
				if title == "" {
					title = m.getBeadTitle(cv.ID, 30)
				} else {
					title = truncateRunesHelper(title, 30, "…")
				}
				sb.WriteString(fmt.Sprintf("- **`%s`** — `+%d` edges (deg `%d`) — %s\n",
					cv.ID, cv.EdgesAdded, cv.TotalDegree, title))
			}
			sb.WriteString("\n")
		}
	}

	return sb.String()
}

// renderPriorityExtrasMD renders backlog-wide Graham capacity bounds and adaptive
// feedback weight summaries on PanelPriority (even when Phase 2 AdvancedInsights is nil).
func (m *InsightsModel) renderPriorityExtrasMD() string {
	if m.focusedPanel != PanelPriority {
		return ""
	}
	var sb strings.Builder
	if capSum := m.globalCapacity; capSum != nil && capSum.TotalMinutes > 0 {
		sb.WriteString("### ⚡ Backlog Capacity (Graham Bounds)\n\n")
		sb.WriteString(fmt.Sprintf("- **Open Scope:** `%d` issues • **Work:** `%s` • **Crit Path:** `%s` • **Parallelizable:** `%.0f%%`\n",
			capSum.OpenCount,
			formatEstimateDuration(capSum.TotalMinutes),
			formatEstimateDuration(capSum.CriticalPathMinutes),
			capSum.ParallelizablePct))
		sb.WriteString(fmt.Sprintf("- **Makespan:** 1a `%.1fd` • 2a `%.1f–%.1fd` • 4a `%.1f–%.1fd`\n\n",
			capSum.Days1Agent, capSum.Days2Min, capSum.Days2Max, capSum.Days4Min, capSum.Days4Max))
	}
	if fb := m.feedbackSummary; fb != nil && fb.TotalEvents > 0 {
		sb.WriteString("### ⚖️ Adaptive Triage Weights\n\n")
		state := fmt.Sprintf("collecting (%d/%d events)", fb.TotalEvents, fb.MinSamples)
		if fb.Applied {
			state = "active"
		}
		sb.WriteString(fmt.Sprintf("- **Status:** `%s` (`%d` accepted / `%d` ignored) — press `+` to accept, `-` to ignore\n",
			state, fb.AcceptedCount, fb.IgnoredCount))
		if len(fb.WeightAdjustments) > 0 {
			type adjPair struct {
				name string
				mult float64
			}
			changed := make([]adjPair, 0, len(fb.WeightAdjustments))
			for k, v := range fb.WeightAdjustments {
				if v < 0.995 || v > 1.005 {
					changed = append(changed, adjPair{name: k, mult: v})
				}
			}
			sort.Slice(changed, func(i, j int) bool {
				di := changed[i].mult - 1.0
				if di < 0 {
					di = -di
				}
				dj := changed[j].mult - 1.0
				if dj < 0 {
					dj = -dj
				}
				if di != dj {
					return di > dj
				}
				return changed[i].name < changed[j].name
			})
			if len(changed) > 4 {
				changed = changed[:4]
			}
			if len(changed) > 0 {
				parts := make([]string, 0, len(changed))
				for _, p := range changed {
					parts = append(parts, fmt.Sprintf("%s `%.2fx`", p.name, p.mult))
				}
				sb.WriteString("- **Top Adjustments:** " + strings.Join(parts, " • ") + "\n")
			}
		}
		sb.WriteString("\n")
	}
	if crf := m.crossRepoFlow; crf != nil && crf.TotalCrossRepoDeps > 0 {
		sb.WriteString("### 🔀 Cross-Repo Handoffs\n\n")
		line := fmt.Sprintf("- **Active Edges:** `%d` across `%d` repos", crf.TotalCrossRepoDeps, len(crf.Repos))
		if len(crf.BottleneckRepos) > 0 {
			bRepos := make([]string, 0, min(len(crf.BottleneckRepos), 3))
			for i, r := range crf.BottleneckRepos {
				if i >= 3 {
					break
				}
				bRepos = append(bRepos, "`"+r+"`")
			}
			line += " • **Bottlenecks:** " + strings.Join(bRepos, ", ")
		}
		sb.WriteString(line + "\n")
		if len(crf.Dependencies) > 0 {
			edgeParts := make([]string, 0, min(len(crf.Dependencies), 3))
			for i, dep := range crf.Dependencies {
				if i >= 3 {
					break
				}
				edgeParts = append(edgeParts, fmt.Sprintf("`%s`→`%s` (`%d`)", dep.FromRepo, dep.ToRepo, dep.IssueCount))
			}
			sb.WriteString("- **Top Flows:** " + strings.Join(edgeParts, " • ") + "\n")
		}
		if len(crf.TopHandoffBlockers) > 0 {
			hbParts := make([]string, 0, min(len(crf.TopHandoffBlockers), 3))
			for i, hb := range crf.TopHandoffBlockers {
				if i >= 3 {
					break
				}
				hbParts = append(hbParts, fmt.Sprintf("`%s` (`%s`, `%d` blocked)", hb.IssueID, hb.SourceRepo, hb.BlockedCount))
			}
			sb.WriteString("- **Key Blockers:** " + strings.Join(hbParts, " • ") + "\n")
		}
		sb.WriteString("\n")
	}
	if len(m.riskByID) > 0 {
		type riskRow struct {
			id    string
			score float64
			expl  string
		}
		highRisks := make([]riskRow, 0, 8)
		for id, rs := range m.riskByID {
			if rs.CompositeRisk < 0.50 {
				continue
			}
			if iss := m.issueMap[id]; iss == nil || isClosedLikeStatus(iss.Status) || iss.IsTemplate || iss.Pinned || iss.Status == model.StatusPinned || iss.Ephemeral {
				continue
			}
			highRisks = append(highRisks, riskRow{
				id:    id,
				score: rs.CompositeRisk,
				expl:  strings.TrimSpace(rs.Explanation),
			})
		}
		if len(highRisks) > 0 {
			sort.Slice(highRisks, func(i, j int) bool {
				if highRisks[i].score != highRisks[j].score {
					return highRisks[i].score > highRisks[j].score
				}
				return highRisks[i].id < highRisks[j].id
			})
			sb.WriteString(fmt.Sprintf("### ⚠️ High-Risk Watchlist (%d)\n\n", len(highRisks)))
			limit := min(5, len(highRisks))
			for i := 0; i < limit; i++ {
				r := highRisks[i]
				line := fmt.Sprintf("- **`%s`** (`%.0f%%`) — %s", r.id, r.score*100, m.getBeadTitle(r.id, 30))
				if r.expl != "" {
					line += " _(" + truncateRunesHelper(r.expl, 42, "…") + ")_"
				}
				sb.WriteString(line + "\n")
			}
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

func (m *InsightsModel) renderDetailPanel(width, height int, t Theme) string {
	// width is detailPanelWidth(): size the viewport and the markdown
	// renderer to its content area (border and padding excluded).
	m.syncDetailWidth()
	vpHeight := height - 4 // Account for border and scroll hint
	if vpHeight < 5 {
		vpHeight = 5
	}
	m.detailVP.Height = vpHeight

	if m.detailContent == "" {
		// Ensure content (including empty-selection extras) is populated and cached.
		m.updateDetailContent()
	}

	// Build the panel with viewport and scroll indicator
	var sb strings.Builder
	sb.WriteString(strings.TrimRight(m.detailVP.View(), "\n\r"))

	// Add scroll indicator if content overflows
	scrollPercent := m.detailVP.ScrollPercent()
	if scrollPercent < 1.0 || m.detailVP.YOffset > 0 {
		scrollHint := t.Renderer.NewStyle().
			Foreground(t.Secondary).
			Italic(true).
			Render(fmt.Sprintf("─ %d%% ─ ctrl+j/k scroll", int(scrollPercent*100)))
		sb.WriteString("\n")
		sb.WriteString(strings.TrimRight(scrollHint, "\n\r"))
	}

	// Panel border style
	// Note: Width is omitted intentionally - lipgloss Width() on bordered content
	// with embedded newlines causes extra blank lines to appear due to per-line
	// width padding. The border + content naturally determines the panel width:
	// the viewport pads its lines to the content width, so the panel is exactly
	// width columns. MaxWidth is only a hard bound.
	// Height is safe to set for vertical space utilization.
	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Primary).
		Height(height).
		MaxWidth(width).
		Padding(0, 1)

	return panelStyle.Render(sb.String())
}

// formatMetricValue formats a metric value nicely
func formatMetricValue(v float64) string {
	if v >= 100 {
		return fmt.Sprintf("%.0f", v)
	} else if v >= 1.0 {
		return fmt.Sprintf("%.2f", v)
	} else if v >= 0.01 {
		return fmt.Sprintf("%.3f", v)
	} else if v > 0 {
		return fmt.Sprintf("%.2e", v)
	}
	return "0"
}

// Helper type for scored items
type scoredItem struct {
	id    string
	score float64
}

// getBeadTitle returns a truncated title for a bead ID
func (m *InsightsModel) getBeadTitle(id string, maxWidth int) string {
	if issue, ok := m.issueMap[id]; ok && issue != nil {
		return truncateRunesHelper(issue.Title, maxWidth, "…")
	}
	return truncateRunesHelper(id, maxWidth, "…")
}

// findDependents returns IDs of beads that have a blocking dependency on targetID (sorted for consistent order)
func (m *InsightsModel) findDependents(targetID string) []string {
	var dependents []string
	for id, issue := range m.issueMap {
		if issue == nil {
			continue
		}
		for _, dep := range issue.Dependencies {
			if dep == nil || !dep.Type.IsBlocking() {
				continue
			}
			if dep.DependsOnID == targetID {
				dependents = append(dependents, id)
				break
			}
		}
	}
	sort.Strings(dependents)
	return dependents
}

// findDependencies returns deduplicated IDs of beads that targetID has a blocking dependency on
func (m *InsightsModel) findDependencies(targetID string) []string {
	issue := m.issueMap[targetID]
	if issue == nil {
		return nil
	}
	var deps []string
	seen := make(map[string]struct{}, len(issue.Dependencies))
	for _, dep := range issue.Dependencies {
		if dep == nil || !dep.Type.IsBlocking() {
			continue
		}
		if _, dup := seen[dep.DependsOnID]; dup {
			continue
		}
		seen[dep.DependsOnID] = struct{}{}
		deps = append(deps, dep.DependsOnID)
	}
	return deps
}

// findNeighborsWithScores returns neighbors with their metric scores, sorted by score
func (m *InsightsModel) findNeighborsWithScores(targetID string, scores map[string]float64) []scoredItem {
	var items []scoredItem
	seen := make(map[string]bool)

	// Add dependents
	for _, id := range m.findDependents(targetID) {
		if !seen[id] {
			seen[id] = true
			items = append(items, scoredItem{id: id, score: scores[id]})
		}
	}
	// Add dependencies (avoid duplicates from cycles)
	for _, id := range m.findDependencies(targetID) {
		if !seen[id] {
			seen[id] = true
			items = append(items, scoredItem{id: id, score: scores[id]})
		}
	}

	// Sort by score descending
	for i := 0; i < len(items)-1; i++ {
		for j := i + 1; j < len(items); j++ {
			if items[j].score > items[i].score {
				items[i], items[j] = items[j], items[i]
			}
		}
	}
	return items
}

// findDependenciesWithScores returns dependencies with their metric scores
func (m *InsightsModel) findDependenciesWithScores(targetID string, scores map[string]float64) []scoredItem {
	var items []scoredItem
	for _, id := range m.findDependencies(targetID) {
		items = append(items, scoredItem{id: id, score: scores[id]})
	}
	// Sort by score descending
	for i := 0; i < len(items)-1; i++ {
		for j := i + 1; j < len(items); j++ {
			if items[j].score > items[i].score {
				items[i], items[j] = items[j], items[i]
			}
		}
	}
	return items
}

// findDependentsWithScores returns dependents with their metric scores
func (m *InsightsModel) findDependentsWithScores(targetID string, scores map[string]float64) []scoredItem {
	var items []scoredItem
	for _, id := range m.findDependents(targetID) {
		items = append(items, scoredItem{id: id, score: scores[id]})
	}
	// Sort by score descending
	for i := 0; i < len(items)-1; i++ {
		for j := i + 1; j < len(items); j++ {
			if items[j].score > items[i].score {
				items[i], items[j] = items[j], items[i]
			}
		}
	}
	return items
}

// buildImpactChain builds the dependency chain from a bead to its deepest dependency
func (m *InsightsModel) buildImpactChain(startID string, maxDepth int) []string {
	var chain []string
	if maxDepth <= 0 || m.insights.Stats == nil {
		return chain
	}

	current := startID
	visited := make(map[string]bool)

	for len(chain) < maxDepth && !visited[current] {
		visited[current] = true
		chain = append(chain, current)

		// Find the dependency with highest impact score
		deps := m.findDependencies(current)
		if len(deps) == 0 {
			break
		}

		bestDep := ""
		bestScore := -1.0
		for _, dep := range deps {
			score := m.insights.Stats.GetCriticalPathScore(dep)
			if score > bestScore {
				bestScore = score
				bestDep = dep
			}
		}
		if bestDep == "" {
			break
		}
		current = bestDep
	}
	return chain
}

// wrapText wraps text to fit within maxWidth
func wrapText(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return s
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return ""
	}

	var lines []string
	var currentLine strings.Builder
	currentLen := 0

	for _, word := range words {
		wordLen := len([]rune(word))
		if currentLen+wordLen+1 > maxWidth && currentLen > 0 {
			lines = append(lines, currentLine.String())
			currentLine.Reset()
			currentLen = 0
		}
		if currentLen > 0 {
			currentLine.WriteString(" ")
			currentLen++
		}
		currentLine.WriteString(word)
		currentLen += wordLen
	}
	if currentLen > 0 {
		lines = append(lines, currentLine.String())
	}

	return strings.Join(lines, "\n")
}

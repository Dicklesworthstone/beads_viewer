package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/internal/datasource"
	"github.com/Dicklesworthstone/beads_viewer/internal/env"
	"github.com/Dicklesworthstone/beads_viewer/pkg/agents"
	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/baseline"
	"github.com/Dicklesworthstone/beads_viewer/pkg/cass"
	"github.com/Dicklesworthstone/beads_viewer/pkg/correlation"
	"github.com/Dicklesworthstone/beads_viewer/pkg/debug"
	"github.com/Dicklesworthstone/beads_viewer/pkg/drift"
	"github.com/Dicklesworthstone/beads_viewer/pkg/export"
	"github.com/Dicklesworthstone/beads_viewer/pkg/instance"
	"github.com/Dicklesworthstone/beads_viewer/pkg/loader"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/Dicklesworthstone/beads_viewer/pkg/recipe"
	"github.com/Dicklesworthstone/beads_viewer/pkg/search"
	"github.com/Dicklesworthstone/beads_viewer/pkg/updater"
	"github.com/Dicklesworthstone/beads_viewer/pkg/watcher"
	"github.com/Dicklesworthstone/beads_viewer/pkg/workspace"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// View width thresholds for adaptive layout
const (
	SplitViewMinWidth      = 80
	SplitViewThreshold     = 100
	WideViewThreshold      = 140
	UltraWideViewThreshold = 180
)

// focus represents which UI element has keyboard focus
type focus int

const (
	focusList focus = iota
	focusDetail
	focusBoard
	focusGraph
	focusTree // Hierarchical tree view (bv-gllx)
	focusLabelDashboard
	focusInsights
	focusActionable
	focusRecipePicker
	focusRepoPicker
	focusHelp
	focusQuitConfirm
	focusTimeTravelInput
	focusHistory
	focusAttention
	focusLabelPicker
	focusSprint             // Sprint dashboard view (bv-161)
	focusAgentPrompt        // AGENTS.md integration prompt (bv-i8dk)
	focusFlowMatrix         // Cross-label flow matrix view
	focusTutorial           // Interactive tutorial (bv-8y31)
	focusCassModal          // Cass session preview modal (bv-5bqh)
	focusUpdateModal        // Self-update modal (bv-182)
	focusVelocityComparison // Side-by-side label velocity comparison (bv-125)
)

// embeddedTextInputTarget identifies one of the text inputs owned by Model.
// Bubble Tea commands may complete after focus has moved elsewhere, so the
// target alone is not enough to route their follow-up messages safely.
type embeddedTextInputTarget uint8

const (
	embeddedTextInputNone embeddedTextInputTarget = iota
	embeddedTextInputTimeTravel
	embeddedTextInputLabelPicker
	embeddedTextInputHistorySearch
)

// embeddedTextInputSession identifies one specific activation of an embedded
// text input. The generation prevents a delayed command from an earlier open
// from being delivered after the same input has been closed and reopened.
type embeddedTextInputSession struct {
	target     embeddedTextInputTarget
	generation uint64
}

// embeddedTextInputMsg carries a component command result back to the exact
// text input session that produced it.
type embeddedTextInputMsg struct {
	session embeddedTextInputSession
	msg     tea.Msg
}

// SortMode represents the current list sorting mode (bv-3ita)
type SortMode int

const (
	SortDefault     SortMode = iota // Priority asc, then created desc (original default)
	SortCreatedAsc                  // By creation date, oldest first
	SortCreatedDesc                 // By creation date, newest first
	SortPriority                    // By priority only (ascending)
	SortUpdated                     // By last update, newest first
	SortTriage                      // By triage impact score (highest first; active before closed/pinned/template)
	SortUnblocks                    // By direct unblock count (highest first; active before closed)
	SortRisk                        // By operational risk score (highest first; active before closed/pinned/template)
	SortETA                         // By estimated days to completion (soonest first; active before closed/pinned/template)
	numSortModes                    // Keep this last - used for cycling
)

// String returns a human-readable label for the sort mode
func (s SortMode) String() string {
	switch s {
	case SortCreatedAsc:
		return "Created ↑"
	case SortCreatedDesc:
		return "Created ↓"
	case SortPriority:
		return "Priority"
	case SortUpdated:
		return "Updated"
	case SortTriage:
		return "Triage ↓"
	case SortUnblocks:
		return "Unblocks ↓"
	case SortRisk:
		return "Risk ↓"
	case SortETA:
		return "ETA ↑"
	default:
		return "Default"
	}
}

// SortModeDoc describes a single list sort mode for documentation and parity checks.
type SortModeDoc struct {
	Mode          string
	KeyDisplay    string
	OrderingLogic string
	UseCase       string
}

// GetSortModeDocs returns documentation for every SortMode in exact cycle order.
func GetSortModeDocs() []SortModeDoc {
	return []SortModeDoc{
		{
			Mode:          "Default",
			KeyDisplay:    SortDefault.String(),
			OrderingLogic: "Active before closed → Priority (asc) → Created (desc)",
			UseCase:       "Standard priority-driven workflow",
		},
		{
			Mode:          "Created ↑",
			KeyDisplay:    SortCreatedAsc.String(),
			OrderingLogic: "Creation date ascending (oldest first)",
			UseCase:       "Audit: find long-standing issues",
		},
		{
			Mode:          "Created ↓",
			KeyDisplay:    SortCreatedDesc.String(),
			OrderingLogic: "Creation date descending (newest first)",
			UseCase:       "Review: see recently created work",
		},
		{
			Mode:          "Priority",
			KeyDisplay:    SortPriority.String(),
			OrderingLogic: "Priority only (P0 → P4)",
			UseCase:       "Pure priority triage",
		},
		{
			Mode:          "Updated",
			KeyDisplay:    SortUpdated.String(),
			OrderingLogic: "Last update descending (newest first)",
			UseCase:       "Activity tracking: see active issues",
		},
		{
			Mode:          "Triage ↓",
			KeyDisplay:    SortTriage.String(),
			OrderingLogic: "Active before closed/pinned/template → Triage impact score (desc) → Priority (asc)",
			UseCase:       "Graph-weighted impact prioritization",
		},
		{
			Mode:          "Unblocks ↓",
			KeyDisplay:    SortUnblocks.String(),
			OrderingLogic: "Active before closed → Direct unblock count (desc) → Priority (asc)",
			UseCase:       "Bottleneck clearing: maximize unblocked work",
		},
		{
			Mode:          "Risk ↓",
			KeyDisplay:    SortRisk.String(),
			OrderingLogic: "Operational risk score (desc) → Active before closed → Priority (asc)",
			UseCase:       "Risk management: surface highest-risk items",
		},
		{
			Mode:          "ETA ↑",
			KeyDisplay:    SortETA.String(),
			OrderingLogic: "Estimated days to completion (asc) → Active before closed → Priority (asc)",
			UseCase:       "Quick-win focus: soonest estimated completion",
		},
	}
}

// LabelGraphAnalysisResult holds label-specific graph analysis results (bv-109)
type LabelGraphAnalysisResult struct {
	Label        string
	Subgraph     analysis.LabelSubgraph
	PageRank     analysis.LabelPageRankResult
	CriticalPath analysis.LabelCriticalPathResult
}

// UpdateMsg is sent when a new version is available
type UpdateMsg struct {
	TagName string
	URL     string
}

// Phase2ReadyMsg is sent when async graph analysis Phase 2 completes
type Phase2ReadyMsg struct {
	Stats          *analysis.GraphStats // The stats that completed, to detect stale messages
	Insights       analysis.Insights    // Precomputed insights for Phase 2 metrics
	prepared       *DataSnapshot
	priorityHints  map[string]*analysis.PriorityRecommendation
	sourceSnapshot *DataSnapshot
	sourceAnalyzer *analysis.Analyzer
	sourceWeights  analysis.Weights
	sourceNow      time.Time
	preparationCtx context.Context
}

// WaitForPhase2Cmd returns a command that waits for Phase 2 and sends Phase2ReadyMsg
func WaitForPhase2Cmd(stats *analysis.GraphStats) tea.Cmd {
	return func() tea.Msg {
		if stats == nil {
			return Phase2ReadyMsg{}
		}
		stats.WaitForPhase2()
		ins := stats.GenerateInsights(stats.NodeCount)
		return Phase2ReadyMsg{Stats: stats, Insights: ins}
	}
}

// preparePhase2Cmd captures detached UI inputs before starting background work.
// The command never reads Model state: filters and selection are applied from
// the current model only when the prepared result is accepted by Update.
func (m *Model) preparePhase2Cmd() tea.Cmd {
	m.cancelPhase2Preparation()
	if m.analysis == nil || m.analyzer == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.phase2PreparationCancel = cancel
	stats, source, sourceAnalyzer := m.analysis, m.snapshot, m.analyzer
	input := source.detachedPhase2Input()
	var issues []model.Issue
	if input != nil {
		issues = input.Issues
	} else {
		issues = cloneIssuesForAsync(m.issues)
	}
	authority := sourceAnalyzer.Readiness()
	scoring := sourceAnalyzer.CaptureScoring()
	weights, now := sourceAnalyzer.Weights(), sourceAnalyzer.Now()
	beadsPath, workDir := m.beadsPath, m.workDir
	activeRecipe := m.activeRecipe
	snapIncludeInactive := recipeExplicitlyIncludesClosed(activeRecipe)
	if input != nil {
		snapIncludeInactive = recipeExplicitlyIncludesClosed(input.recipe)
	}
	var candidates map[string]bool
	if m.candidateIDs != nil {
		candidates = make(map[string]bool, len(m.candidateIDs))
		for id, selected := range m.candidateIDs {
			candidates[id] = selected
		}
	}
	return func() tea.Msg {
		if err := stats.WaitForPhase2Context(ctx); err != nil {
			return nil
		}
		analyzer := analysis.NewAnalyzer(issues)
		analyzer.SetReadinessScope(authority, candidates)
		analyzer.RestoreScoring(scoring)
		insights := generateTUIInsights(analyzer, stats, issues, len(issues), snapIncludeInactive)
		if ctx.Err() != nil {
			return nil
		}
		if input == nil {
			builder := NewSnapshotBuilder(issues, authority).
				WithBeadsPath(beadsPath).
				WithProjectDir(workDir).
				WithRecipe(activeRecipe).
				WithAnalysis(stats)
			builder.analyzer.RestoreScoring(scoring)
			builder.analyzer.SetReadinessScope(authority, candidates)
			input = builder.Build()
		} else {
			if input.beadsPath == "" && beadsPath != "" {
				input.beadsPath = beadsPath
			}
			if input.projectDir == "" && workDir != "" {
				input.projectDir = workDir
			}
		}
		prepared := input.WithPhase2(stats, insights, issues, analyzer)
		if ctx.Err() != nil {
			return nil
		}
		recommendations := analyzer.GenerateRecommendationsFromStats(stats, analysis.DefaultThresholds())
		priorityHints := make(map[string]*analysis.PriorityRecommendation, len(recommendations))
		for i := range recommendations {
			priorityHints[recommendations[i].IssueID] = &recommendations[i]
		}
		if ctx.Err() != nil {
			return nil
		}
		return Phase2ReadyMsg{
			Stats: stats, Insights: insights, prepared: prepared, priorityHints: priorityHints,
			sourceSnapshot: source, sourceAnalyzer: sourceAnalyzer, sourceWeights: weights, sourceNow: now, preparationCtx: ctx,
		}
	}
}

func (m *Model) cancelPhase2Preparation() {
	if m.phase2PreparationCancel != nil {
		m.phase2PreparationCancel()
		m.phase2PreparationCancel = nil
	}
}

// FileChangedMsg is sent when the beads file changes on disk. A source reload
// completion is private and belongs to one callback and request generation.
type FileChangedMsg struct {
	source        *SourceReloadResult
	err           error
	sourceVersion uint64
	request       uint64
}

// SourceReloadResult contains a fresh, consistently scoped source read. The
// caller must preserve complete dependency authority even for filtered views.
type SourceReloadResult struct {
	Issues              []model.Issue
	Authority           *model.ReadinessIndex
	CandidateIDs        map[string]bool
	LabelFilter         string
	RepoFilter          string
	Warnings            []string
	Workspace           *WorkspaceInfo
	Sprints             []model.Sprint
	SprintsLoaded       bool
	AuthorityIncomplete bool
	SourcePath          string
	SourceDegraded      bool
	ReloadDuration      time.Duration
}

// ExternalWatcherStatus summarizes live-reload polling/filesystem state from
// CLI-managed external watchers (e.g., workspace mode or single-repo sibling
// watchers when the internal watcher is disabled).
type ExternalWatcherStatus struct {
	Polling      bool
	Filesystem   watcher.FilesystemType
	PollInterval time.Duration
}

// SetExternalWatcherStatusProvider attaches a thread-safe provider queried by
// the footer when neither BackgroundWorker nor the internal watcher is active.
func (m *Model) SetExternalWatcherStatusProvider(provider func() ExternalWatcherStatus) {
	if m == nil {
		return
	}
	m.externalWatcherStatus = provider
}

// SetExplicitDB records whether the issue source was pinned via an explicit
// --db flag or BEADS_DB override, preventing auto-promotion to JSONL background
// file watching and scoping semantic index paths distinctly.
func (m *Model) SetExplicitDB(explicit bool) {
	if m == nil {
		return
	}
	if m.backgroundWorker != nil {
		m.backgroundWorker.SetSkipSourceDiff(explicit)
	}
	if m.isExplicitDB == explicit {
		return
	}
	m.isExplicitDB = explicit
	if m.analysis != nil && m.analyzer != nil {
		m.alerts, m.alertsSkippedChecks, m.alertsCritical, m.alertsWarning, m.alertsInfo = computeAlertsDetailedWithOptions(m.issues, m.analysis, m.analyzer, m.alertOptions())
		m.recomputeVisibleAlertCounts()
	}
}

// SetSourceReload supplies a live reload route for aggregated sources. Replacing
// it invalidates pending reloads and edits opened against the old source.
func (m *Model) SetSourceReload(reload func(context.Context) (SourceReloadResult, error)) {
	if m.sourceReloadCancel != nil {
		m.sourceReloadCancel()
		m.sourceReloadCancel = nil
	}
	if m.editorCancel != nil {
		m.editorCancel()
	}
	if m.bdRefreshCancel != nil {
		m.bdRefreshCancel()
		m.bdRefreshCancel = nil
	}
	if m.backgroundWorker != nil {
		m.backgroundWorker.Stop()
		m.backgroundWorker = nil
		m.syncInternalWatchedPath()
	}
	if m.statusMsg == "Background mode enabled" {
		m.statusMsg = ""
	}
	m.snapshotInitPending = false
	m.restoreBackgroundAfterEdit = false
	m.pendingTrackerRefresh = nil
	m.pendingExportSession = nil
	m.sourceStaleReason = ""
	m.sourceVersion++
	m.sourceReload = reload
	m.allowBackgroundAutoPromote = false
}

// SetBackgroundAutoPromote allows single-repo sessions configured with
// SetSourceReload (e.g., auto-discovered SQLite/JSONL authority loaders) to
// auto-promote into BackgroundWorker on slow reloads while keeping the same
// source loader.
func (m *Model) SetBackgroundAutoPromote(allow bool) {
	if m == nil {
		return
	}
	m.allowBackgroundAutoPromote = allow
}

// SetBackgroundSourceReload attaches an auto-discovery reload loader to an
// active BackgroundWorker (e.g., under BV_BACKGROUND_MODE=1 with sibling
// SQLite/JSONL watchers) without tearing down background mode.
func (m *Model) SetBackgroundSourceReload(reload func(context.Context) (SourceReloadResult, error)) {
	if m == nil {
		return
	}
	m.sourceReload = reload
	m.allowBackgroundAutoPromote = true
	if m.backgroundWorker != nil {
		m.backgroundWorker.SetSourceReload(reload)
	}
}

func (m *Model) sourceReloadCmd() tea.Cmd {
	if m.sourceReload == nil {
		return nil
	}
	if m.sourceReloadCancel != nil {
		m.sourceReloadCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), brUpdateTimeout)
	m.sourceReloadCancel = cancel
	m.sourceReloadRequest++
	reload, version, request := m.sourceReload, m.sourceVersion, m.sourceReloadRequest
	return func() tea.Msg {
		defer cancel()
		start := time.Now()
		result, err := reload(ctx)
		if ctx.Err() != nil {
			err = errors.Join(err, ctx.Err())
		}
		if err == nil && result.ReloadDuration == 0 {
			result.ReloadDuration = time.Since(start)
		}
		return FileChangedMsg{source: &result, err: err, sourceVersion: version, request: request}
	}
}

func (m *Model) startSourceReload() tea.Cmd {
	if m == nil {
		return nil
	}
	if m.pendingTrackerRefresh != nil {
		return m.retryEditorExport()
	}
	if m.backgroundWorker != nil && m.backgroundWorker.State() != WorkerStopped &&
		(m.sourceReload == nil || m.allowBackgroundAutoPromote) {
		m.backgroundWorker.HandleRefreshRequest(RefreshRequestMsg{Force: true})
		return nil
	}
	if m.backgroundWorker != nil && m.backgroundWorker.State() == WorkerStopped {
		m.backgroundWorker = nil
		m.syncInternalWatchedPath()
	}
	if m.sourceReload != nil {
		return m.sourceReloadCmd()
	}
	if (m.beadsPath == "" || isHistoricalGitBeadsPath(m.beadsPath)) && m.watcher == nil {
		return nil
	}
	return func() tea.Msg { return FileChangedMsg{} }
}

// TriggerSourceReload initiates a live reload of the configured issue source
// (aggregated workspace/multi-source reload callback, background worker, or file reload).
func (m *Model) TriggerSourceReload() tea.Cmd {
	return m.startSourceReload()
}

// editorExitMsg is sent when a terminal editor process exits after editing an issue (bv-134).
type editorExitMsg struct {
	issueID  string // The issue that was being edited
	tmpFile  string // Path to the temp file with edited content
	original string // Original content for diff comparison
	session  *editorSession
	err      error // Non-nil if the editor process failed
}

// An edit is bound to the immutable issue and live tracker selected when the
// editor opened. Display IDs and a later process cwd are never mutation routes.
type editorSession struct {
	issue         model.Issue
	sourcePath    string
	sourceVersion uint64
	reload        func(context.Context) (SourceReloadResult, error)
}

type brUpdateResultMsg struct {
	issueID    string
	fieldCount int
	output     string
	err        error
	refreshErr error
	session    *editorSession
	tmpFile    string
}

type editorExportRefreshMsg struct {
	origin        *model.IssueOrigin
	sourceVersion uint64
	request       uint64
	err           error
}

func (m *Model) reloadAfterEdit() tea.Cmd {
	if m.backgroundWorker != nil {
		m.backgroundWorker.Stop()
		m.backgroundWorker = nil
		m.syncInternalWatchedPath()
		m.restoreBackgroundAfterEdit = true
	}
	if m.sourceReload != nil {
		return m.sourceReloadCmd()
	}
	return func() tea.Msg { return FileChangedMsg{} }
}

func (m *Model) retryEditorExport() tea.Cmd {
	if m.bdRefreshCancel != nil {
		m.bdRefreshCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), brUpdateTimeout)
	m.bdRefreshCancel = cancel
	m.bdRefreshRequest++
	origin, sourcePath, session, version, request := m.pendingTrackerRefresh, m.pendingExportSource, m.pendingExportSession, m.sourceVersion, m.bdRefreshRequest
	return func() tea.Msg {
		defer cancel()
		var err error
		if session != nil {
			// The native write already succeeded. Recheck route ownership and
			// completeness, not the pre-edit field values we intentionally changed.
			err = revalidateEditorSource(ctx, session, false)
		}
		if err == nil {
			err = refreshEditorExport(ctx, *origin, sourcePath)
		}
		return editorExportRefreshMsg{origin: origin, sourceVersion: version, request: request, err: err}
	}
}

const (
	brUpdateTimeout       = 30 * time.Second
	editorDiagnosticLimit = 16 << 10
	editorShowLimit       = 8 << 20
)

type editorCommandOutput struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (o *editorCommandOutput) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := o.limit - o.buffer.Len(); len(p) > remaining {
		p = p[:remaining]
		o.truncated = true
	}
	_, _ = o.buffer.Write(p)
	return n, nil
}

func editorOriginError(origin *model.IssueOrigin) error {
	if origin == nil {
		return fmt.Errorf("source has no verified live tracker; historical and imported views are read-only")
	}
	if origin.ReadOnlyReason != "" {
		return fmt.Errorf("source is read-only: %s", origin.ReadOnlyReason)
	}
	if (origin.Tracker != "br" && origin.Tracker != "bd") || origin.LocalID == "" ||
		!filepath.IsAbs(origin.Executable) || !filepath.IsAbs(origin.WorkingDirectory) ||
		!filepath.IsAbs(origin.TrackerDirectory) || !filepath.IsAbs(origin.Database) {
		return fmt.Errorf("source has no complete, absolute tracker route")
	}
	for _, value := range []string{origin.LocalID, origin.Executable, origin.WorkingDirectory, origin.TrackerDirectory, origin.Database} {
		if strings.ContainsRune(value, '\x00') {
			return fmt.Errorf("tracker route contains an invalid NUL byte")
		}
	}
	return nil
}

func editorTrackerEnvironment(parent []string, origin model.IssueOrigin) []string {
	result := make([]string, 0, len(parent)+3)
	for _, entry := range parent {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "BEADS_DIR") || strings.EqualFold(key, "BEADS_DB") || strings.EqualFold(key, "BD_DB") || strings.EqualFold(key, "BEADS_JSONL") {
			continue
		}
		result = append(result, entry)
	}
	return append(result, "BEADS_DIR="+origin.TrackerDirectory, "BEADS_DB="+origin.Database, "BD_DB="+origin.Database)
}

func runEditorTracker(ctx context.Context, origin model.IssueOrigin, mutating bool, operation ...string) ([]byte, string, error) {
	if err := editorOriginError(&origin); err != nil {
		return nil, "", err
	}
	args := []string{"--db", origin.Database}
	if origin.Tracker == "br" {
		args = append(args, "--no-auto-import")
		if !mutating {
			args = append(args, "--no-auto-flush")
		}
	}
	args = append(args, operation...)
	cmd := exec.CommandContext(ctx, origin.Executable, args...)
	cmd.Dir = origin.WorkingDirectory
	cmd.Env = editorTrackerEnvironment(os.Environ(), origin)
	cmd.WaitDelay = time.Second
	limit := editorShowLimit
	if mutating {
		limit = editorDiagnosticLimit
	}
	stdout := &editorCommandOutput{limit: limit}
	stderr := &editorCommandOutput{limit: editorDiagnosticLimit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		err = errors.Join(ctx.Err(), err)
	}
	diagnostic := strings.TrimSpace(ansi.Strip(stderr.buffer.String()))
	if stderr.truncated {
		diagnostic += " [diagnostics truncated]"
	}
	if !mutating && stdout.truncated {
		err = errors.Join(err, fmt.Errorf("tracker issue response exceeds %d bytes", editorShowLimit))
	}
	return stdout.buffer.Bytes(), diagnostic, err
}

func editorFields(issue model.Issue) map[string]string {
	return map[string]string{
		"title": issue.Title, "status": string(issue.Status), "priority": strconv.Itoa(issue.Priority),
		"assignee": issue.Assignee, "type": string(issue.IssueType), "description": issue.Description,
	}
}

func editorIssueUnchanged(original, current model.Issue) bool {
	return maps.Equal(editorFields(original), editorFields(current)) && original.UpdatedAt.Equal(current.UpdatedAt)
}

func (m *Model) validateEditorSession(session *editorSession) error {
	if session == nil || session != m.editorSession {
		return fmt.Errorf("edit no longer belongs to the selected live source")
	}
	if session.sourcePath != m.beadsPath || session.sourceVersion != m.sourceVersion {
		return fmt.Errorf("source changed while editing")
	}
	if m.sourceReload != nil && session.reload == nil {
		return fmt.Errorf("edit has no captured source revalidation route")
	}
	if m.sourceStaleReason != "" {
		return fmt.Errorf("source needs a successful refresh before editing: %s", m.sourceStaleReason)
	}
	current := m.issueMap[session.issue.ID]
	if current == nil {
		return fmt.Errorf("issue %s no longer exists in the current view", session.issue.ID)
	}
	if err := editorOriginError(current.Origin); err != nil {
		return err
	}
	if err := editorOriginError(session.issue.Origin); err != nil {
		return err
	}
	if *current.Origin != *session.issue.Origin {
		return fmt.Errorf("issue tracker route changed while editing")
	}
	if !editorIssueUnchanged(session.issue, *current) {
		return fmt.Errorf("issue changed while editing; reopen it and reconcile the saved draft")
	}
	return nil
}

func (m *Model) editorFailure(message, draft string) {
	m.statusMsg = "❌ " + message
	if draft != "" {
		m.statusMsg += "; draft saved at " + draft
	}
	m.statusIsError = true
}

func readEditorLiveIssue(data []byte, localID string) (model.Issue, error) {
	data = bytes.TrimSpace(data)
	var issue model.Issue
	if len(data) == 0 {
		return issue, fmt.Errorf("tracker returned no issue")
	}
	if data[0] == '[' {
		var issues []model.Issue
		if err := json.Unmarshal(data, &issues); err != nil {
			return issue, fmt.Errorf("decode tracker issue: %w", err)
		}
		if len(issues) != 1 {
			return issue, fmt.Errorf("tracker returned %d issues, expected one", len(issues))
		}
		issue = issues[0]
	} else if err := json.Unmarshal(data, &issue); err != nil {
		return issue, fmt.Errorf("decode tracker issue: %w", err)
	}
	if issue.ID != localID {
		return issue, fmt.Errorf("tracker returned a different issue")
	}
	return issue, nil
}

func editorOriginSource(origin model.IssueOrigin, sourcePath string) string {
	if sourcePath != "" {
		return sourcePath
	}
	if origin.Tracker == "bd" {
		return filepath.Join(origin.TrackerDirectory, "issues.jsonl")
	}
	return origin.Database
}

func refreshEditorExport(ctx context.Context, origin model.IssueOrigin, sourcePath string) error {
	if err := loader.RevalidateIssueOrigin(editorOriginSource(origin, sourcePath), origin); err != nil {
		return err
	}
	if origin.Tracker == "bd" {
		return loader.RefreshBDExport(ctx, origin)
	}
	// An installed br may have sync.auto_flush disabled. An explicit guarded
	// flush keeps JSONL viewers current without enabling import or bypassing
	// native stale/empty database protections.
	_, diagnostic, err := runEditorTracker(ctx, origin, true, "sync", "--flush-only", "--json")
	if err != nil && diagnostic != "" {
		return fmt.Errorf("%w: %s", err, diagnostic)
	}
	return err
}

func revalidateEditorSource(ctx context.Context, session *editorSession, compareFields bool) error {
	if session.reload == nil {
		return nil
	}
	loaded, err := session.reload(ctx)
	if ctx.Err() != nil {
		err = errors.Join(err, ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("revalidate selected source before saving: %w", err)
	}
	var current *model.Issue
	for i := range loaded.Issues {
		if loaded.Issues[i].ID == session.issue.ID {
			if current != nil {
				return fmt.Errorf("selected source contains ambiguous issue IDs")
			}
			current = &loaded.Issues[i]
		}
	}
	if current == nil {
		return fmt.Errorf("issue is no longer present in the selected source")
	}
	if err := editorOriginError(current.Origin); err != nil {
		return err
	}
	if *current.Origin != *session.issue.Origin {
		return fmt.Errorf("selected workspace tracker route changed while editing")
	}
	if compareFields && !editorIssueUnchanged(session.issue, *current) {
		return fmt.Errorf("issue changed in the selected source while editing; reconcile the saved draft")
	}
	return nil
}

func runIssueUpdateCmd(ctx context.Context, cancel context.CancelFunc, session *editorSession, fields map[string]string, tmpFile string) tea.Cmd {
	return func() tea.Msg {
		defer cancel()
		result := brUpdateResultMsg{issueID: session.issue.ID, fieldCount: len(fields), session: session, tmpFile: tmpFile}
		if err := editorOriginError(session.issue.Origin); err != nil {
			result.err = err
			return result
		}
		if err := revalidateEditorSource(ctx, session, true); err != nil {
			result.err = err
			return result
		}
		origin := *session.issue.Origin
		sourcePath := editorOriginSource(origin, session.sourcePath)
		if err := loader.RevalidateIssueOrigin(sourcePath, origin); err != nil {
			result.err = err
			return result
		}
		// The TUI may have been suspended in an editor while another agent
		// changed the tracker. Re-read the same native ID before saving. This is
		// an optimistic conflict check, not an atomic compare-and-swap promise.
		data, diagnostic, err := runEditorTracker(ctx, origin, false, "show", "--json", "--", origin.LocalID)
		if err != nil {
			result.err, result.output = fmt.Errorf("verify current tracker issue: %w", err), diagnostic
			return result
		}
		current, err := readEditorLiveIssue(data, origin.LocalID)
		if err != nil {
			result.err = err
			return result
		}
		if !editorIssueUnchanged(session.issue, current) {
			result.err = fmt.Errorf("issue changed in the tracker while editing; reopen it and reconcile the saved draft")
			return result
		}
		args := []string{"update", "--json"}
		for _, key := range []string{"title", "status", "priority", "assignee", "type", "description"} {
			if value, ok := fields[key]; ok {
				args = append(args, "--"+key+"="+value)
			}
		}
		args = append(args, "--", origin.LocalID)
		_, result.output, result.err = runEditorTracker(ctx, origin, true, args...)
		if result.err != nil {
			return result
		}
		if origin.Tracker == "bd" || session.sourcePath == "" || strings.EqualFold(filepath.Ext(session.sourcePath), ".jsonl") {
			result.refreshErr = refreshEditorExport(ctx, origin, session.sourcePath)
		}
		return result
	}
}

// semanticDebounceTickMsg is sent after debounce delay to trigger semantic computation
type semanticDebounceTickMsg struct{}

// workerPollTickMsg drives a small background-mode status refresh (spinner + freshness) (bv-9nfy).
type workerPollTickMsg struct{}

// comboTickMsg fires after the combo timeout expires (bv-6fm0).
// If a combo key is pending and this fires, the pending key is dispatched as a single press.
type comboTickMsg struct {
	key string // The key that was pending
}

// comboTimeout is the window for detecting gg-style combos.
const comboTimeout = 200 * time.Millisecond

var workerSpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const (
	freshnessErrorRetries = 3
)

func freshnessWarnThreshold() time.Duration {
	return envDurationSeconds("BV_FRESHNESS_WARN_S", 30*time.Second)
}

func freshnessStaleThreshold() time.Duration {
	return envDurationSeconds("BV_FRESHNESS_STALE_S", 2*time.Minute)
}

func workerPollTickCmd() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg {
		return workerPollTickMsg{}
	})
}

// comboTickCmd returns a command that fires after the combo timeout (bv-6fm0).
// Used to detect single-key presses that don't form a combo (e.g., single g -> graph toggle).
func comboTickCmd(key string) tea.Cmd {
	return tea.Tick(comboTimeout, func(time.Time) tea.Msg {
		return comboTickMsg{key: key}
	})
}

// ReadyTimeoutMsg is sent after a short delay to ensure the UI becomes ready
// even if the terminal doesn't send WindowSizeMsg promptly (bv-7wl7)
type ReadyTimeoutMsg struct{}

// ReadyTimeoutCmd returns a command that sends ReadyTimeoutMsg after 100ms.
// This ensures the TUI doesn't hang on "Initializing..." if the terminal
// is slow to report its size (common in tmux, SSH, some terminal emulators).
func ReadyTimeoutCmd() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg {
		return ReadyTimeoutMsg{}
	})
}

// WatchFileCmd returns a command that waits for file changes and sends FileChangedMsg
func WatchFileCmd(w *watcher.Watcher) tea.Cmd {
	return func() tea.Msg {
		select {
		case <-w.Changed():
			return FileChangedMsg{}
		case <-w.Done():
			return nil
		}
	}
}

type reloadIssueData struct {
	loader.PooledIssues
	Authority         *model.ReadinessIndex
	AuthorityHash     string
	AuthorityComplete bool
}

func loadIssuesForReload(path string, opts loader.ParseOptions) (reloadIssueData, error) {
	return loadIssuesForReloadWithDegraded(path, opts, false)
}

func loadIssuesForReloadWithDegraded(path string, opts loader.ParseOptions, sourceDegraded bool) (reloadIssueData, error) {
	var loaded loader.PooledIssues
	var err error
	complete := true
	switch strings.ToLower(filepath.Ext(path)) {
	case ".db", ".sqlite", ".sqlite3":
		source, ok, err := datasource.SourceFromFile(path)
		if err != nil {
			return reloadIssueData{}, err
		}
		if !ok {
			return reloadIssueData{}, fmt.Errorf("unsupported SQLite source path: %s", path)
		}
		reader, err := datasource.NewSQLiteReader(source)
		if err != nil {
			return reloadIssueData{}, err
		}
		defer reader.Close()
		loaded.Issues, err = reader.LoadIssueAuthority()
		if err != nil {
			return reloadIssueData{}, err
		}
		report := reader.LoadReport()
		complete = report.Errors == 0 && report.ReadErrors == 0 && !report.Stale && len(report.AuthorityWarnings) == 0
	default:
		fullOpts := opts
		fullOpts.IssueFilter = nil
		var stats loader.ParseStats
		if fullOpts.Stats == nil {
			fullOpts.Stats = &stats
		}
		loaded, err = loader.LoadIssuesFromFileWithOptionsPooled(path, fullOpts)
		complete = fullOpts.Stats.Errors == 0
	}
	if err != nil {
		return reloadIssueData{}, err
	}
	if sourceDegraded {
		complete = false
	}
	loader.AttachIssueOrigins(loaded.Issues, path, complete)
	if !isSQLiteReloadPath(path) && len(loaded.Issues) > 0 {
		if orig := loaded.Issues[0].Origin; orig != nil && orig.Tracker == "br" && orig.Database != "" {
			sibSrc := datasource.DataSource{Type: datasource.SourceTypeSQLite, Path: orig.Database}
			if datasource.ValidateSource(&sibSrc) != nil {
				complete = false
				for i := range loaded.Issues {
					if loaded.Issues[i].Origin != nil {
						loaded.Issues[i].Origin.Database = ""
						loaded.Issues[i].Origin.ReadOnlyReason = "sibling SQLite database is corrupt"
					}
				}
			}
		}
	}
	result := reloadIssueData{
		Authority:         newTUIReadinessIndex(loaded.Issues),
		AuthorityHash:     analysis.ComputeDataHash(loaded.Issues),
		AuthorityComplete: complete,
	}
	loaded.Issues = issuesWithoutTombstones(loaded.Issues)
	if opts.IssueFilter != nil {
		visible := loaded.Issues[:0]
		for i := range loaded.Issues {
			if opts.IssueFilter(&loaded.Issues[i]) {
				visible = append(visible, loaded.Issues[i])
			}
		}
		clear(loaded.Issues[len(visible):])
		loaded.Issues = visible
	}
	result.PooledIssues = loaded
	return result, nil
}

func countIssuesForReload(path string) (int, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".db", ".sqlite", ".sqlite3":
		source, ok, err := datasource.SourceFromFile(path)
		if err != nil {
			return 0, err
		}
		if !ok {
			return 0, fmt.Errorf("unsupported SQLite source path: %s", path)
		}
		reader, err := datasource.NewReader(source)
		if err != nil {
			return 0, err
		}
		defer reader.Close()
		return reader.CountIssues()
	default:
		return countJSONLLines(path)
	}
}

// StartBackgroundWorkerCmd starts the background worker and triggers an initial refresh.
type backgroundWorkerStartErrorMsg struct {
	worker *BackgroundWorker
	err    error
}

// backgroundWorkerMsg binds a channel result to the worker whose waiter
// produced it. Worker generations are local to each instance, so generation
// numbers alone cannot reject a late completion after the model installs a new
// worker that also starts at generation 1.
type backgroundWorkerMsg struct {
	worker *BackgroundWorker
	msg    tea.Msg
}

func StartBackgroundWorkerCmd(w *BackgroundWorker) tea.Cmd {
	return func() tea.Msg {
		if w == nil {
			return nil
		}
		if err := w.Start(); err != nil {
			// Init starts the worker and its first channel waiter concurrently. A
			// failed Start cannot publish on that channel, so stop it to release the
			// waiter and return a distinct result that must not re-arm the chain.
			w.Stop()
			return backgroundWorkerStartErrorMsg{
				worker: w,
				err:    fmt.Errorf("starting background worker: %w", err),
			}
		}
		w.HandleRefreshRequest(RefreshRequestMsg{})
		return nil
	}
}

// WaitForBackgroundWorkerMsgCmd waits for the next BackgroundWorker message.
func WaitForBackgroundWorkerMsgCmd(w *BackgroundWorker) tea.Cmd {
	return func() tea.Msg {
		if w == nil {
			return nil
		}
		wrap := func(msg tea.Msg) tea.Msg {
			if msg == nil {
				return nil
			}
			return backgroundWorkerMsg{worker: w, msg: msg}
		}
		// Prefer an already-buffered result even after Stop has closed Done. Both
		// cases can be ready simultaneously for terminal recovery failures.
		select {
		case msg := <-w.Messages():
			return wrap(msg)
		default:
		}
		select {
		case msg := <-w.Messages():
			return wrap(msg)
		case <-w.Done():
			// A sender may have published immediately before cancellation while the
			// select chose Done. Drain once more before ending the waiter chain.
			select {
			case msg := <-w.Messages():
				return wrap(msg)
			default:
				return nil
			}
		}
	}
}

// StartupUpdateCheckMsg reports completion of the automatic startup release check
// so the TUI can record the one-time github.com disclosure even when already up to date.
type StartupUpdateCheckMsg struct {
	TagName string
	URL     string
	Err     error
}

// CheckUpdateCmd returns a command that runs the startup update check.
func CheckUpdateCmd() tea.Cmd {
	return func() tea.Msg {
		if env.TestMode.Get() != "" {
			return nil
		}
		tag, url, err := updater.CheckForUpdates()
		return StartupUpdateCheckMsg{TagName: tag, URL: url, Err: err}
	}
}

// manualUpdateCheckMsg reports completion of an explicit user-initiated update
// check triggered by pressing 'U' when no cached update is known yet.
type manualUpdateCheckMsg struct {
	TagName string
	URL     string
	Err     error
}

// manualUpdateCheckFunc is a test hook defaulting to updater.CheckForUpdates.
var manualUpdateCheckFunc = updater.CheckForUpdates

func manualCheckUpdateCmd() tea.Cmd {
	return func() tea.Msg {
		tag, url, err := manualUpdateCheckFunc()
		return manualUpdateCheckMsg{TagName: tag, URL: url, Err: err}
	}
}

// HistoryOrphanRootStat captures per-git-root orphan detection counts so
// workspace repo filtering can recompute an accurate scoped orphan ratio (P17-9).
type HistoryOrphanRootStat struct {
	RepoKeys     []string
	OrphanCount  int
	TotalCommits int
}

// HistoryLoadedMsg is sent when background history loading completes
type HistoryLoadedMsg struct {
	DataGeneration    uint64
	RequestGeneration uint64
	Report            *correlation.HistoryReport
	CommitRepoDirs    map[string]string
	BeadRepoKeys      map[string]string
	Orphans           []correlation.OrphanCandidate
	OrphanRatio       float64
	OrphanRepoKeys    map[string]string
	OrphanRootStats   []HistoryOrphanRootStat
	Error             error
}

// CausalityLoadedMsg is sent when on-demand temporal causality analysis finishes (W30-2).
type CausalityLoadedMsg struct {
	DataGeneration    uint64
	RequestGeneration uint64
	BeadID            string
	Result            *correlation.CausalityResult
	Error             error
}

// CassHealthMsg carries the startup cass detection result (E4): the footer
// shows it and V reuses the detector instead of probing again.
type CassHealthMsg struct {
	Status   cass.Status
	Detector *cass.Detector
}

// A request owns its cancellation and the selection that may receive its result.
// Commands only read these captured values, never the live model.
type cassSessionRequest struct {
	cancel         context.CancelFunc
	beadID         string
	localID        string
	issueWorkspace string
	focus          focus
	dataGeneration uint64
	workDir        string
	status         string
	budget         time.Duration // time allowed for all of the lookup's searches
}

// defaultCassLookupBudget bounds a `V` session lookup across all of its
// search strategies unless BV_CASS_SEARCH_TIMEOUT_MS says otherwise.
const defaultCassLookupBudget = 3 * time.Second

// maxCassLookupBudget caps BV_CASS_SEARCH_TIMEOUT_MS so an oversized value
// cannot overflow the duration.
const maxCassLookupBudget = time.Hour

// cassLookupBudget returns the session lookup's time budget: a positive
// BV_CASS_SEARCH_TIMEOUT_MS in milliseconds, else the default (#212).
func cassLookupBudget() time.Duration {
	raw := strings.TrimSpace(env.CassSearchTimeoutMS.Get())
	if raw == "" {
		return defaultCassLookupBudget
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ms <= 0 {
		return defaultCassLookupBudget
	}
	if ms >= maxCassLookupBudget.Milliseconds() {
		return maxCassLookupBudget
	}
	return time.Duration(ms) * time.Millisecond
}

type cassSessionsLoadedMsg struct {
	request *cassSessionRequest
	status  cass.Status
	result  cass.CorrelationResult
}

// CheckCassHealthCmd probes cass once at startup with a 2 s bound so a slow
// or hung `cass health` can never delay the UI.
func CheckCassHealthCmd() tea.Cmd {
	return func() tea.Msg {
		detector := cass.NewDetectorWithOptions(cass.WithHealthTimeout(2 * time.Second))
		return CassHealthMsg{Status: detector.Check(), Detector: detector}
	}
}

// AgentFileCheckMsg is sent after checking for AGENTS.md integration (bv-i8dk)
type AgentFileCheckMsg struct {
	ShouldPrompt    bool
	FilePath        string
	FileType        string
	IsUpgrade       bool
	ExistingVersion int
}

// CheckAgentFileCmd returns a command that checks if we should prompt for AGENTS.md
func CheckAgentFileCmd(workDir string) tea.Cmd {
	return func() tea.Msg {
		if workDir == "" {
			return AgentFileCheckMsg{ShouldPrompt: false}
		}

		// Detect agent file in workDir first; if not found, check up to 3 parent
		// directories so running in a subdirectory finds/upgrades a parent AGENTS.md
		// instead of prompting to create a duplicate file.
		detection := agents.DetectAgentFile(workDir)
		if !detection.Found() {
			detection = agents.DetectAgentFileInParents(workDir, 3)
		}
		if !detection.Found() {
			return AgentFileCheckMsg{ShouldPrompt: false}
		}

		prefDir := workDir
		if fileDir := filepath.Dir(detection.FilePath); fileDir != "" && fileDir != "." {
			prefDir = fileDir
		}

		// Fresh blurb prompt when file exists without any blurb
		if detection.NeedsBlurb() {
			if !agents.ShouldPromptForAgentFile(workDir) || (prefDir != workDir && !agents.ShouldPromptForAgentFile(prefDir)) {
				return AgentFileCheckMsg{ShouldPrompt: false}
			}
			return AgentFileCheckMsg{
				ShouldPrompt: true,
				FilePath:     detection.FilePath,
				FileType:     detection.FileType,
			}
		}

		// Upgrade prompt when file has an outdated blurb (v1..v7 or legacy) or
		// duplicate v8 blurbs requiring consolidation, never when future-versioned or malformed.
		if detection.NeedsUpgrade() && !detection.HasFutureBlurb() && !detection.HasMalformedBlurb() {
			canPromptDir := func(dir string) bool {
				if !detection.HasDuplicateBlurbs() {
					return agents.ShouldPromptForAgentUpgrade(dir, agents.BlurbVersion)
				}
				if agents.SavedConfigDisabled() {
					return false
				}
				pref, err := agents.LoadAgentPromptPreference(dir)
				if err != nil || pref == nil {
					return true
				}
				if pref.DontAskAgain {
					return false
				}
				if !pref.DeclinedAt.IsZero() && pref.BlurbVersionOffered >= agents.BlurbVersion {
					return false
				}
				return true
			}
			if !canPromptDir(workDir) || (prefDir != workDir && !canPromptDir(prefDir)) {
				return AgentFileCheckMsg{ShouldPrompt: false}
			}
			return AgentFileCheckMsg{
				ShouldPrompt:    true,
				FilePath:        detection.FilePath,
				FileType:        detection.FileType,
				IsUpgrade:       true,
				ExistingVersion: detection.BlurbVersion,
			}
		}

		return AgentFileCheckMsg{ShouldPrompt: false}
	}
}

type sharedIncrementalCorrelator struct {
	mu sync.Mutex
	ic *correlation.IncrementalCorrelator
}

func (s *sharedIncrementalCorrelator) generateReport(
	ctx context.Context,
	feedbackStore *correlation.FeedbackStore,
	beads []correlation.BeadInfo,
	opts correlation.CorrelatorOptions,
) (*correlation.HistoryReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	s.ic.WithContext(ctx).WithFeedbackStore(feedbackStore)
	return s.ic.GenerateReport(beads, opts)
}

func (s *sharedIncrementalCorrelator) cacheStats() correlation.IncrementalCorrelatorStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ic.CacheStats()
}

var (
	historyCorrelatorRegistryMu    sync.Mutex
	historyCorrelatorRegistry      = make(map[string]*sharedIncrementalCorrelator)
	historyCorrelatorRegistryOrder []string
)

const maxSharedHistoryCorrelators = 16

func getSharedIncrementalCorrelator(repoPath, correlationPath string) *sharedIncrementalCorrelator {
	key := repoPath + "\x00" + correlationPath
	historyCorrelatorRegistryMu.Lock()
	defer historyCorrelatorRegistryMu.Unlock()

	if entry, ok := historyCorrelatorRegistry[key]; ok {
		return entry
	}
	if len(historyCorrelatorRegistryOrder) >= maxSharedHistoryCorrelators {
		oldest := historyCorrelatorRegistryOrder[0]
		historyCorrelatorRegistryOrder = historyCorrelatorRegistryOrder[1:]
		delete(historyCorrelatorRegistry, oldest)
	}
	var ic *correlation.IncrementalCorrelator
	if correlationPath != "" {
		ic = correlation.NewIncrementalCorrelator(repoPath, correlationPath)
	} else {
		ic = correlation.NewIncrementalCorrelator(repoPath)
	}
	entry := &sharedIncrementalCorrelator{ic: ic}
	historyCorrelatorRegistry[key] = entry
	historyCorrelatorRegistryOrder = append(historyCorrelatorRegistryOrder, key)
	return entry
}

type historyLoadCommandFactory func(
	context.Context,
	[]correlation.BeadInfo,
	string,
	uint64,
	uint64,
) tea.Cmd

// LoadHistoryCmd returns a command that loads history data in the background.
// The caller owns ctx and cancels it when a newer dataset supersedes this load.
// beads must be an owned snapshot of the current ID, title and status fields.
func LoadHistoryCmd(
	ctx context.Context,
	beads []correlation.BeadInfo,
	beadsPath string,
	dataGeneration, requestGeneration uint64,
) tea.Cmd {
	return loadHistoryForWorkDirAtRevisionCmd(ctx, beads, beadsPath, "", "", time.Time{}, nil, dataGeneration, requestGeneration)
}

func loadHistoryForWorkDirCmd(
	ctx context.Context,
	beads []correlation.BeadInfo,
	beadsPath string,
	workDir string,
	dataGeneration, requestGeneration uint64,
) tea.Cmd {
	return loadHistoryForWorkDirAtRevisionCmd(ctx, beads, beadsPath, workDir, "", time.Time{}, nil, dataGeneration, requestGeneration)
}

func loadHistoryForWorkDirAtRevisionCmd(
	ctx context.Context,
	beads []correlation.BeadInfo,
	beadsPath string,
	workDir string,
	revision string,
	referenceNow time.Time,
	candidateIDs map[string]bool,
	dataGeneration, requestGeneration uint64,
) tea.Cmd {
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		var repoPath string
		var err error

		trimmedBeadsPath := strings.TrimSpace(beadsPath)
		fsBeadsPath := beadsPath
		effectiveRev := strings.TrimSpace(revision)
		if isHistoricalGitBeadsPath(trimmedBeadsPath) {
			if effectiveRev == "" {
				effectiveRev = gitRevisionFromBeadsPath(trimmedBeadsPath)
			}
			fsBeadsPath = ""
		}

		if fsBeadsPath != "" {
			// If beadsPath is provided (single-repo mode), derive repo root from it.
			// Try to resolve absolute path first.
			if absPath, e := filepath.Abs(fsBeadsPath); e == nil {
				dir := filepath.Dir(absPath)
				// Standard layout: <repo_root>/.beads/<file.jsonl>
				if filepath.Base(dir) == ".beads" {
					repoPath = filepath.Dir(dir)
				} else {
					// Legacy/Flat layout: <repo_root>/<file.jsonl>
					repoPath = dir
				}
			}
		} else if strings.TrimSpace(workDir) != "" {
			if absWork, e := filepath.Abs(strings.TrimSpace(workDir)); e == nil {
				repoPath = absWork
			} else {
				repoPath = strings.TrimSpace(workDir)
			}
		}

		// Fallback to CWD if beadsPath and workDir are empty (workspace mode) or Abs failed
		if repoPath == "" {
			repoPath, err = os.Getwd()
			if err != nil {
				return HistoryLoadedMsg{
					DataGeneration:    dataGeneration,
					RequestGeneration: requestGeneration,
					Error:             err,
				}
			}
		}

		// History correlations are derived from the git history of the *JSONL*
		// export, never the SQLite DB: the correlator runs `git log -p --follow`
		// over the followed file, and a binary (and usually gitignored) beads.db
		// yields zero lifecycle events. The smart data-source selector, however,
		// hands us whatever source has the freshest mtime — and after a normal
		// `br sync` the DB is routinely a few milliseconds newer than the JSONL,
		// so beadsPath arrives pointing at beads.db and every correlation is lost
		// (bv #171). The watch/load paths legitimately prefer the DB, so we scope
		// the JSONL preference to *this* (correlation) path only and resolve the
		// git-tracked JSONL ourselves whenever beadsPath is not already one.
		correlationPath := resolveHistoryCorrelationPath(fsBeadsPath, repoPath)

		// The History view is a read path: stored confirm/reject feedback lives
		// next to the followed JSONL and shapes the view like --robot-history.
		// A store that cannot be read must not take the whole view down.
		var feedbackStore *correlation.FeedbackStore
		if correlationPath != "" {
			fs := correlation.NewFeedbackStore(filepath.Dir(correlationPath))
			if err := fs.Load(); err != nil {
				debug.Log("history: correlation feedback not loaded: %v", err)
			} else {
				feedbackStore = fs
			}
		}
		resolvedRev := effectiveRev
		if resolvedRev != "" && repoPath != "" {
			if resolved, rErr := loader.NewGitLoader(repoPath).ResolveRevision(resolvedRev); rErr == nil && strings.TrimSpace(resolved) != "" {
				resolvedRev = strings.TrimSpace(resolved)
			}
		}
		opts := correlation.CorrelatorOptions{
			Revision: resolvedRev,
			Limit:    500, // Reasonable limit for TUI performance
		}

		var report *correlation.HistoryReport
		if repoPath != "" {
			entry := getSharedIncrementalCorrelator(repoPath, correlationPath)
			report, err = entry.generateReport(ctx, feedbackStore, beads, opts)
		} else {
			correlator := correlation.NewCorrelator(repoPath, correlationPath).
				WithContext(ctx).
				WithFeedbackStore(feedbackStore)
			report, err = correlator.GenerateReport(beads, opts)
		}
		var (
			orphans     []correlation.OrphanCandidate
			orphanRatio float64
		)
		if err == nil && report != nil && repoPath != "" {
			orphanGitRoot := repoPath
			if gr, grErr := correlation.FindGitRoot(repoPath); grErr == nil && gr != "" {
				orphanGitRoot = gr
			}
			canonPath := func(p string) string {
				if abs, aErr := filepath.Abs(p); aErr == nil {
					p = abs
				}
				if ev, eErr := filepath.EvalSymlinks(p); eErr == nil && ev != "" {
					p = ev
				}
				return filepath.Clean(p)
			}
			var storeDirs []string
			if correlationPath != "" {
				cRoot := canonPath(orphanGitRoot)
				cStore := canonPath(filepath.Dir(correlationPath))
				if rel, rErr := filepath.Rel(cRoot, cStore); rErr == nil && rel != "." && rel != "" && !strings.HasPrefix(rel, "..") {
					storeDirs = append(storeDirs, filepath.ToSlash(rel))
				}
			}
			orphanNow := referenceNow.UTC()
			if orphanNow.IsZero() {
				orphanNow = time.Now().UTC()
			}
			if candidateIDs != nil && len(candidateIDs) == 0 {
				// P35-A1-4: Explicit scope matching 0 issues emits 0 orphans and 0 orphan ratio.
				orphanRatio = 0
			} else {
				detector := correlation.NewOrphanDetectorAt(report, orphanGitRoot, orphanNow).
					WithStoreDirs(storeDirs...)
				if candidateIDs != nil {
					detector.WithScopeFilter(candidateIDs)
				}
				if orphRep, oErr := detector.
					DetectOrphans(correlation.ExtractOptions{Limit: 500, Revision: resolvedRev}); oErr == nil && orphRep != nil {
					orphanRatio = orphRep.Stats.OrphanRatio
					for _, c := range orphRep.Candidates {
						if c.SuspicionScore >= 30 {
							orphans = append(orphans, c)
						}
					}
					sort.Slice(orphans, func(i, j int) bool {
						if orphans[i].SuspicionScore != orphans[j].SuspicionScore {
							return orphans[i].SuspicionScore > orphans[j].SuspicionScore
						}
						if !orphans[i].Timestamp.Equal(orphans[j].Timestamp) {
							return orphans[i].Timestamp.After(orphans[j].Timestamp)
						}
						return orphans[i].SHA < orphans[j].SHA
					})
					if len(orphans) > 25 {
						orphans = orphans[:25]
					}
				}
			}
		}
		return HistoryLoadedMsg{
			DataGeneration:    dataGeneration,
			RequestGeneration: requestGeneration,
			Report:            report,
			Orphans:           orphans,
			OrphanRatio:       orphanRatio,
			Error:             err,
		}
	}
}

// resolveHistoryCorrelationPath returns the path the History correlator should
// follow through git history. Correlations come from the git history of the
// JSONL export, so if the selected source is already a .jsonl we keep it; if it
// is anything else (most importantly .beads/beads.db, which the freshest-mtime
// selector picks after sync bookkeeping makes the DB a few ms newer — bv #171),
// we locate the git-tracked JSONL in the same .beads/ directory instead. When no
// JSONL can be found we fall back to the original path so the correlator's own
// default-file logic still runs (it degrades gracefully to "no commits").
func resolveMetadataJSONLExport(beadsDir string) string {
	cleanDir := filepath.Clean(strings.TrimSpace(beadsDir))
	if cleanDir == "" || cleanDir == "." {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(cleanDir, "metadata.json"))
	if err != nil {
		return ""
	}
	var meta struct {
		JSONLExport string `json:"jsonl_export"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return ""
	}
	exp := strings.TrimSpace(meta.JSONLExport)
	if exp == "" || filepath.IsAbs(exp) || !strings.EqualFold(filepath.Ext(exp), ".jsonl") {
		return ""
	}
	joined := filepath.Clean(filepath.Join(cleanDir, exp))
	rel, relErr := filepath.Rel(cleanDir, joined)
	if relErr != nil || rel == "." || rel == "" || strings.HasPrefix(rel, "..") {
		return ""
	}
	return joined
}

func resolveHistoryCorrelationPath(beadsPath, repoPath string) string {
	trimmed := strings.TrimSpace(beadsPath)
	if trimmed == "" {
		if repoPath != "" {
			stdDir := filepath.Join(repoPath, ".beads")
			if jsonlPath, err := loader.FindJSONLPath(stdDir); err == nil && jsonlPath != "" {
				return jsonlPath
			}
			if metaJSONL := resolveMetadataJSONLExport(stdDir); metaJSONL != "" {
				return metaJSONL
			}
		}
		return ""
	}
	candidate := trimmed
	if !filepath.IsAbs(candidate) && repoPath != "" {
		candidate = filepath.Join(repoPath, candidate)
	}
	if strings.EqualFold(filepath.Ext(candidate), ".jsonl") {
		// Already a JSONL export — the correct correlation source.
		return candidate
	}
	info, statErr := os.Stat(candidate)
	isDirCandidate := (statErr == nil && info.IsDir()) ||
		(statErr != nil && (filepath.Base(candidate) == ".beads" || filepath.Ext(candidate) == ""))
	if isDirCandidate {
		if jsonlPath, findErr := loader.FindJSONLPath(candidate); findErr == nil && jsonlPath != "" {
			return jsonlPath
		}
		if metaJSONL := resolveMetadataJSONLExport(candidate); metaJSONL != "" {
			return metaJSONL
		}
		return filepath.Join(candidate, "issues.jsonl")
	}

	// The selected source is not a JSONL (e.g. beads.db). Find the JSONL that
	// lives alongside it so History follows git history rather than the binary DB.
	beadsDir := filepath.Dir(candidate)
	if jsonlPath, err := loader.FindJSONLPath(beadsDir); err == nil && jsonlPath != "" {
		return jsonlPath
	}
	if metaJSONL := resolveMetadataJSONLExport(beadsDir); metaJSONL != "" {
		return metaJSONL
	}
	// As a secondary attempt, try the repo's standard .beads/ directory in case
	// beadsPath used a non-standard layout.
	if repoPath != "" {
		stdDir := filepath.Join(repoPath, ".beads")
		if jsonlPath, err := loader.FindJSONLPath(stdDir); err == nil && jsonlPath != "" {
			return jsonlPath
		}
		if metaJSONL := resolveMetadataJSONLExport(stdDir); metaJSONL != "" {
			return metaJSONL
		}
	}
	// No JSONL found: preserve original behavior (correlator falls back to its
	// own default beads-file resolution).
	return candidate
}

type workspaceBeadCapture struct {
	qualifiedID    string
	localID        string
	title          string
	status         string
	sourceRepo     string
	originWorkDir  string
	originBeadsDir string
}

func recomputeUIHistoryStats(
	histories map[string]correlation.BeadHistory,
	strategies []correlation.StrategyRun,
	fb *correlation.FeedbackApplied,
) correlation.HistoryStats {
	stats := correlation.HistoryStats{
		TotalBeads:         len(histories),
		MethodDistribution: make(map[string]int),
		Strategies:         strategies,
		FeedbackApplied:    fb,
	}
	authors := make(map[string]bool)
	uniqueCommits := make(map[string]bool)
	var cycleTimes []time.Duration

	for _, history := range histories {
		if len(history.Commits) > 0 {
			stats.BeadsWithCommits++
		}
		for _, commit := range history.Commits {
			uniqueCommits[commit.SHA] = true
			if commit.Author != "" {
				authors[commit.Author] = true
			}
			for _, method := range commit.AllMethods() {
				stats.MethodDistribution[method]++
			}
			if commit.Confirmed {
				stats.MethodDistribution[correlation.MethodDistributionConfirmedByFeedback]++
			}
		}
		for _, event := range history.Events {
			if event.Author != "" {
				authors[event.Author] = true
			}
		}
		if history.CycleTime != nil && history.CycleTime.ClaimToClose != nil {
			cycleTimes = append(cycleTimes, *history.CycleTime.ClaimToClose)
		}
	}

	stats.TotalCommits = len(uniqueCommits)
	stats.UniqueAuthors = len(authors)
	if stats.BeadsWithCommits > 0 {
		stats.AvgCommitsPerBead = float64(stats.TotalCommits) / float64(stats.BeadsWithCommits)
	}
	if len(cycleTimes) > 0 {
		var total time.Duration
		for _, ct := range cycleTimes {
			total += ct
		}
		avgDays := total.Hours() / 24 / float64(len(cycleTimes))
		stats.AvgCycleTimeDays = &avgDays
	}
	return stats
}

func loadWorkspaceHistoryAtRevisionCmd(
	ctx context.Context,
	captured []workspaceBeadCapture,
	repos []WorkspaceRepoTarget,
	workDir string,
	revision string,
	scopeRepoFilter string,
	candidateIDs map[string]bool,
	dataHash string,
	referenceNow time.Time,
	dataGeneration, requestGeneration uint64,
) tea.Cmd {
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		type wsCorrTarget struct {
			label           string
			workDir         string
			repoPath        string
			gitRoot         string
			beadsDir        string
			effBeadsDir     string
			correlationPath string
			prefix          string
			sourceRepo      string
			revision        string
			subtreePrefix   string
		}
		canonDir := func(dir string) string {
			trimmed := strings.TrimSpace(dir)
			if trimmed == "" {
				return ""
			}
			clean := filepath.Clean(trimmed)
			if abs, err := filepath.Abs(clean); err == nil {
				clean = filepath.Clean(abs)
			}
			if eval, evalErr := filepath.EvalSymlinks(clean); evalErr == nil {
				return filepath.Clean(eval)
			}
			cur := clean
			var suffix []string
			for {
				parent := filepath.Dir(cur)
				if parent == cur {
					return clean
				}
				suffix = append(suffix, filepath.Base(cur))
				cur = parent
				if resolved, err := filepath.EvalSymlinks(cur); err == nil {
					for i := len(suffix) - 1; i >= 0; i-- {
						resolved = filepath.Join(resolved, suffix[i])
					}
					return filepath.Clean(resolved)
				}
			}
		}
		effectiveBeadsDir := func(repoWorkDir, beadsDir string) string {
			cWork := canonDir(repoWorkDir)
			trimmedBeads := strings.TrimSpace(beadsDir)
			if trimmedBeads == "" {
				if cWork == "" {
					return ""
				}
				return canonDir(filepath.Join(cWork, ".beads"))
			}
			resolved := trimmedBeads
			if !filepath.IsAbs(resolved) && cWork != "" {
				resolved = filepath.Join(cWork, resolved)
			}
			ext := strings.ToLower(filepath.Ext(resolved))
			if ext == ".jsonl" || ext == ".db" || ext == ".sqlite" || ext == ".sqlite3" {
				resolved = filepath.Dir(resolved)
			} else if info, err := os.Stat(resolved); err == nil && !info.IsDir() {
				resolved = filepath.Dir(resolved)
			}
			return canonDir(resolved)
		}
		resolveGitRepoRoot := func(dir string) string {
			cDir := canonDir(dir)
			if cDir == "" {
				return ""
			}
			probe := cDir
			for probe != "" {
				if _, err := os.Stat(probe); err == nil {
					break
				}
				parent := filepath.Dir(probe)
				if parent == probe {
					return ""
				}
				probe = parent
			}
			if root, err := correlation.FindGitRoot(probe); err == nil && root != "" {
				return canonDir(root)
			}
			return ""
		}
		resolveWorkspaceCorrelationJSONL := func(effBeads, beadsDir, rPath string) string {
			trimmed := strings.TrimSpace(beadsDir)
			if trimmed != "" {
				cand := trimmed
				if !filepath.IsAbs(cand) && rPath != "" {
					cand = filepath.Join(rPath, cand)
				}
				if strings.EqualFold(filepath.Ext(cand), ".jsonl") {
					return canonDir(cand)
				}
			}
			if effBeads == "" && rPath != "" {
				effBeads = canonDir(filepath.Join(rPath, ".beads"))
			}
			if effBeads == "" {
				return ""
			}
			if jsonlPath, err := loader.FindJSONLPath(effBeads); err == nil && jsonlPath != "" {
				return canonDir(jsonlPath)
			}
			if metaJSONL := resolveMetadataJSONLExport(effBeads); metaJSONL != "" {
				return canonDir(metaJSONL)
			}
			return canonDir(filepath.Join(effBeads, "issues.jsonl"))
		}
		computeStoreSubtreePrefix := func(gitRoot, rPath, effBeads, corrPath string) string {
			if gitRoot == "" {
				return ""
			}
			sDir := effBeads
			if corrPath != "" {
				sDir = canonDir(filepath.Dir(corrPath))
			}
			if sDir == "" {
				return ""
			}
			var containerDir string
			if rPath != "" && sDir == rPath && filepath.Base(sDir) != ".beads" && filepath.Base(sDir) != "_beads" {
				containerDir = rPath
			} else {
				containerDir = filepath.Dir(sDir)
				if filepath.Base(containerDir) == ".beads" || filepath.Base(containerDir) == "_beads" {
					containerDir = filepath.Dir(containerDir)
				}
			}
			rel, err := filepath.Rel(gitRoot, containerDir)
			if err != nil || rel == "." || rel == "" || strings.HasPrefix(rel, "..") {
				return ""
			}
			return strings.Trim(filepath.ToSlash(rel), "/") + "/"
		}

		var targets []wsCorrTarget
		seenTargets := make(map[string]bool)
		seenDirKeys := make(map[string]bool)
		seenSourceRepos := make(map[string]bool)

		addTarget := func(label, repoWorkDir, beadsDir, prefix, sourceRepo, rev string) {
			rPath := canonDir(repoWorkDir)
			if rPath == "" {
				return
			}
			effBeads := effectiveBeadsDir(repoWorkDir, beadsDir)
			dirKey := rPath + "\x00" + effBeads
			key := dirKey + "\x00" + prefix
			if seenTargets[key] {
				return
			}
			seenTargets[key] = true
			seenDirKeys[dirKey] = true
			if sourceRepo != "" {
				seenSourceRepos[sourceRepo] = true
			}
			gRoot := resolveGitRepoRoot(rPath)
			corrPath := resolveWorkspaceCorrelationJSONL(effBeads, beadsDir, rPath)
			subPrefix := computeStoreSubtreePrefix(gRoot, rPath, effBeads, corrPath)
			targets = append(targets, wsCorrTarget{
				label:           label,
				workDir:         repoWorkDir,
				repoPath:        rPath,
				gitRoot:         gRoot,
				beadsDir:        beadsDir,
				effBeadsDir:     effBeads,
				correlationPath: corrPath,
				prefix:          prefix,
				sourceRepo:      sourceRepo,
				revision:        strings.TrimSpace(rev),
				subtreePrefix:   subPrefix,
			})
		}

		for _, repo := range repos {
			repoWorkDir := strings.TrimSpace(repo.Path)
			beadsDir := strings.TrimSpace(repo.BeadsDir)
			if repoWorkDir == "" && beadsDir != "" && filepath.IsAbs(beadsDir) {
				repoWorkDir = filepath.Dir(beadsDir)
			}
			if repoWorkDir == "" {
				repoWorkDir = strings.TrimSpace(workDir)
			}
			if repoWorkDir == "" {
				continue
			}
			prefix := strings.TrimSpace(repo.Prefix)
			if prefix == "" {
				name := strings.TrimSpace(repo.Name)
				if name == "" {
					name = filepath.Base(repoWorkDir)
				}
				if name != "" {
					prefix = strings.ToLower(name) + "-"
				}
			}
			sourceRepo := normalizeRepoKey(prefix)
			if sourceRepo == "" {
				sourceRepo = normalizeRepoKey(repo.Name)
			}
			label := strings.TrimSpace(repo.Name)
			if label == "" {
				label = sourceRepo
			}
			addTarget(label, repoWorkDir, beadsDir, prefix, sourceRepo, repo.Revision)
		}

		for i := range captured {
			c := &captured[i]
			repoWorkDir := strings.TrimSpace(c.originWorkDir)
			beadsDir := strings.TrimSpace(c.originBeadsDir)
			if repoWorkDir == "" && beadsDir != "" {
				repoWorkDir = filepath.Dir(beadsDir)
			}
			if repoWorkDir == "" {
				repoWorkDir = strings.TrimSpace(workDir)
			}
			if repoWorkDir == "" {
				continue
			}
			prefix := ""
			if c.localID != "" && strings.HasSuffix(c.qualifiedID, c.localID) && len(c.qualifiedID) > len(c.localID) {
				prefix = c.qualifiedID[:len(c.qualifiedID)-len(c.localID)]
			} else if rp := ExtractRepoPrefix(c.qualifiedID); rp != "" && len(c.qualifiedID) > len(rp) {
				prefix = c.qualifiedID[:len(rp)+1]
			}
			sourceRepo := normalizeRepoKey(c.sourceRepo)
			if sourceRepo == "" {
				sourceRepo = normalizeRepoKey(prefix)
			}
			dirKey := canonDir(repoWorkDir) + "\x00" + effectiveBeadsDir(repoWorkDir, beadsDir)
			if seenDirKeys[dirKey] || (sourceRepo != "" && seenSourceRepos[sourceRepo]) {
				continue
			}
			addTarget(sourceRepo, repoWorkDir, beadsDir, prefix, sourceRepo, "")
		}

		// Assign each captured issue exclusively to at most one target:
		// - When c.sourceRepo != "", match target.sourceRepo == c.sourceRepo ONLY (no prefix fallback).
		// - When c.sourceRepo == "", prefer the longest matching target.prefix, then exact origin path.
		assignedByTarget := make([][]int, len(targets))
		beadRepoKeys := make(map[string]string, len(captured))
		for i := range captured {
			c := &captured[i]
			cRepo := normalizeRepoKey(c.sourceRepo)
			bestIdx := -1
			if cRepo != "" {
				cBeads := canonDir(c.originBeadsDir)
				cWork := canonDir(c.originWorkDir)
				for tIdx := range targets {
					if targets[tIdx].sourceRepo != cRepo {
						continue
					}
					if bestIdx == -1 {
						bestIdx = tIdx
					}
					if (cBeads != "" && cBeads == targets[tIdx].effBeadsDir) || (cWork != "" && cWork == targets[tIdx].repoPath) {
						bestIdx = tIdx
						break
					}
				}
			} else {
				bestPrefixLen := -1
				for tIdx := range targets {
					tp := targets[tIdx].prefix
					if tp != "" && len(c.qualifiedID) > len(tp) && strings.EqualFold(c.qualifiedID[:len(tp)], tp) {
						if len(tp) > bestPrefixLen {
							bestPrefixLen = len(tp)
							bestIdx = tIdx
						}
					}
				}
				if bestIdx == -1 {
					cBeads := canonDir(c.originBeadsDir)
					cWork := canonDir(c.originWorkDir)
					for tIdx := range targets {
						if cBeads != "" && cBeads == targets[tIdx].effBeadsDir {
							bestIdx = tIdx
							break
						}
						if bestIdx == -1 && cWork != "" && cWork == targets[tIdx].repoPath {
							bestIdx = tIdx
						}
					}
				}
			}
			if bestIdx >= 0 {
				assignedByTarget[bestIdx] = append(assignedByTarget[bestIdx], i)
				rk := targets[bestIdx].sourceRepo
				if rk == "" {
					rk = normalizeRepoKey(targets[bestIdx].label)
				}
				if rk != "" && c.qualifiedID != "" {
					beadRepoKeys[c.qualifiedID] = rk
				}
			}
		}

		resolveLocalIDForTarget := func(c *workspaceBeadCapture, target wsCorrTarget) string {
			localID := strings.TrimSpace(c.localID)
			if localID != "" {
				return localID
			}
			if target.prefix != "" && len(c.qualifiedID) > len(target.prefix) && strings.EqualFold(c.qualifiedID[:len(target.prefix)], target.prefix) {
				return c.qualifiedID[len(target.prefix):]
			}
			return c.qualifiedID
		}

		// Build shared-.git monorepo disambiguation metadata across all workspace targets.
		distinctRoots := make(map[string][]int)
		for tIdx := range targets {
			if targets[tIdx].gitRoot != "" {
				distinctRoots[targets[tIdx].gitRoot] = append(distinctRoots[targets[tIdx].gitRoot], tIdx)
			}
		}
		ambiguousByRoot := make(map[string]map[string]bool)
		siblingsByTarget := make([][]string, len(targets))
		for gRoot, groupIdxs := range distinctRoots {
			if len(groupIdxs) <= 1 {
				continue
			}
			localIDCounts := make(map[string]int)
			var nonEmptySubtrees []string
			seenSub := make(map[string]bool)
			for _, tIdx := range groupIdxs {
				if sub := targets[tIdx].subtreePrefix; sub != "" && !seenSub[sub] {
					seenSub[sub] = true
					nonEmptySubtrees = append(nonEmptySubtrees, sub)
				}
				seenInTarget := make(map[string]bool)
				for _, cIdx := range assignedByTarget[tIdx] {
					lid := strings.ToLower(strings.TrimSpace(resolveLocalIDForTarget(&captured[cIdx], targets[tIdx])))
					if lid != "" && !seenInTarget[lid] {
						seenInTarget[lid] = true
						localIDCounts[lid]++
					}
				}
			}
			sort.Strings(nonEmptySubtrees)
			amb := make(map[string]bool)
			for lid, cnt := range localIDCounts {
				if cnt > 1 {
					amb[lid] = true
				}
			}
			if len(amb) > 0 {
				ambiguousByRoot[gRoot] = amb
			}
			for _, tIdx := range groupIdxs {
				if targets[tIdx].subtreePrefix == "" && len(nonEmptySubtrees) > 0 {
					siblingsByTarget[tIdx] = nonEmptySubtrees
				}
			}
		}

		type wsOrphanGroupKey struct {
			gitRoot string
			rev     string
		}
		type wsOrphanRejectSource struct {
			report  *correlation.HistoryReport
			qualify func(string) string
		}
		type wsOrphanGroup struct {
			gitRoot          string
			rev              string
			allRootHistories map[string]correlation.BeadHistory
			scopedHistories  map[string]correlation.BeadHistory
			rejectSources    []wsOrphanRejectSource
			feedbackApplied  *correlation.FeedbackApplied
			storeDirs        []string
			seenStoreDir     map[string]bool
			repoKeys         []string
			seenRepoKey      map[string]bool
			subtreesByRepo   map[string]string
			rootRepoKey      string
			matchedSubtrees  []string
			unmatchedSubtree []string
			matchedRootStore bool
			totalRootTargets int
		}

		effectiveRev := strings.TrimSpace(revision)
		normScopeRepo := normalizeRepoKey(scopeRepoFilter)
		matchesScopeRepo := func(target wsCorrTarget) bool {
			if normScopeRepo == "" {
				return true
			}
			return target.sourceRepo == normScopeRepo ||
				normalizeRepoKey(target.label) == normScopeRepo ||
				normalizeRepoKey(target.prefix) == normScopeRepo
		}
		var scopedGitRoots map[string]bool
		if normScopeRepo != "" {
			scopedGitRoots = make(map[string]bool)
			for _, target := range targets {
				if !matchesScopeRepo(target) {
					continue
				}
				gr := target.gitRoot
				if gr == "" {
					gr = target.repoPath
				}
				if cg := canonDir(gr); cg != "" {
					scopedGitRoots[cg] = true
				}
			}
		}
		prefixFiles := len(distinctRoots) > 1
		mergedHistories := make(map[string]correlation.BeadHistory, len(captured))
		commitRepoDirs := make(map[string]string)
		orphanRepoKeys := make(map[string]string)
		seenOrphanSHAs := make(map[string]bool)
		orphanGroups := make(map[wsOrphanGroupKey]*wsOrphanGroup)
		var orphanGroupOrder []wsOrphanGroupKey
		var (
			allStrategies        []correlation.StrategyRun
			mergedFeedback       *correlation.FeedbackApplied
			gitRange             string
			latestSHA            string
			latestTime           time.Time
			totalWalkedCommits   int
			countedRoots         = make(map[string]bool)
			wsOrphans            []correlation.OrphanCandidate
			wsOrphanRootStats    []HistoryOrphanRootStat
			wsTotalOrphanCommits int
			wsOrphanCommitsCount int
			successCount         int
			lastErr              error
		)

		for tIdx, target := range targets {
			if ctx.Err() != nil {
				return HistoryLoadedMsg{
					DataGeneration:    dataGeneration,
					RequestGeneration: requestGeneration,
					Error:             ctx.Err(),
				}
			}
			repoPath := target.repoPath
			if repoPath == "" {
				continue
			}
			gitRoot := target.gitRoot
			if gitRoot == "" {
				gitRoot = repoPath
			}
			inScope := matchesScopeRepo(target)
			if !inScope {
				// P18A-3: Keep sibling targets on a shared-.git monorepo root so their
				// storeDirs, correlated commits, and subtrees prevent false-positive orphans.
				if scopedGitRoots == nil || !scopedGitRoots[canonDir(gitRoot)] {
					continue
				}
			}
			targetRepoKey := target.sourceRepo
			if targetRepoKey == "" {
				targetRepoKey = normalizeRepoKey(target.label)
			}

			localToQualified := make(map[string]string, len(assignedByTarget[tIdx]))
			var aliases map[string]string
			localBeads := make([]correlation.BeadInfo, 0, len(assignedByTarget[tIdx]))
			for _, cIdx := range assignedByTarget[tIdx] {
				c := &captured[cIdx]
				localID := resolveLocalIDForTarget(c, target)
				localToQualified[localID] = c.qualifiedID
				if c.qualifiedID != "" && localID != "" && !strings.EqualFold(c.qualifiedID, localID) {
					if aliases == nil {
						aliases = make(map[string]string)
					}
					aliases[c.qualifiedID] = localID
				}
				localBeads = append(localBeads, correlation.BeadInfo{
					ID:     localID,
					Title:  c.title,
					Status: c.status,
				})
			}

			targetRev := target.revision
			if targetRev == "" && effectiveRev != "" {
				targetRev = effectiveRev
				if gitRoot != "" {
					if resolved, rErr := loader.NewGitLoaderWithBeadsDir(gitRoot, target.effBeadsDir).ResolveRevision(effectiveRev); rErr == nil && strings.TrimSpace(resolved) != "" {
						targetRev = strings.TrimSpace(resolved)
					} else if resolved, rErr := loader.NewGitLoader(gitRoot).ResolveRevision(effectiveRev); rErr == nil && strings.TrimSpace(resolved) != "" {
						targetRev = strings.TrimSpace(resolved)
					}
				}
			}
			correlationPath := target.correlationPath
			var feedbackStore *correlation.FeedbackStore
			if targetRev == "" && correlationPath != "" {
				fs := correlation.NewFeedbackStore(filepath.Dir(correlationPath))
				if err := fs.Load(); err != nil {
					debug.Log("history: workspace correlation feedback not loaded for %s: %v", repoPath, err)
				} else {
					feedbackStore = fs
				}
			}
			opts := correlation.CorrelatorOptions{
				Revision:               targetRev,
				Limit:                  500,
				ExplicitIDAliases:      aliases,
				AmbiguousUnprefixedIDs: ambiguousByRoot[gitRoot],
				StoreSubtreePrefix:     target.subtreePrefix,
				SiblingSubtreePrefixes: siblingsByTarget[tIdx],
			}
			entry := getSharedIncrementalCorrelator(gitRoot, correlationPath)
			part, err := entry.generateReport(ctx, feedbackStore, localBeads, opts)
			if err != nil {
				if inScope {
					lastErr = err
				}
				continue
			}

			if inScope {
				successCount++
				if gitRange == "" && part.GitRange != "" {
					gitRange = part.GitRange
				}
				if part.Window != nil && !countedRoots[gitRoot] {
					countedRoots[gitRoot] = true
					totalWalkedCommits += part.Window.Commits
				}
				allStrategies = append(allStrategies, part.Stats.Strategies...)
				if part.Stats.FeedbackApplied != nil {
					if mergedFeedback == nil {
						mergedFeedback = &correlation.FeedbackApplied{}
					}
					mergedFeedback.Confirmed += part.Stats.FeedbackApplied.Confirmed
					mergedFeedback.Rejected += part.Stats.FeedbackApplied.Rejected
					mergedFeedback.Ignored += part.Stats.FeedbackApplied.Ignored
				}
				for sha := range part.CommitIndex {
					if low := strings.ToLower(strings.TrimSpace(sha)); low != "" {
						commitRepoDirs[low] = gitRoot
					}
				}
			}

			// Register per-(gitRoot, targetRev) orphan group so shared-.git monorepos
			// run OrphanDetector once across merged histories and all sibling storeDirs (P17-1, P18A-3).
			var orphanGroup *wsOrphanGroup
			if gitRoot != "" {
				canonRoot := canonDir(gitRoot)
				gKey := wsOrphanGroupKey{gitRoot: canonRoot, rev: targetRev}
				orphanGroup = orphanGroups[gKey]
				if orphanGroup == nil {
					orphanGroup = &wsOrphanGroup{
						gitRoot:          gitRoot,
						rev:              targetRev,
						allRootHistories: make(map[string]correlation.BeadHistory),
						scopedHistories:  make(map[string]correlation.BeadHistory),
						seenStoreDir:     make(map[string]bool),
						seenRepoKey:      make(map[string]bool),
						subtreesByRepo:   make(map[string]string),
					}
					orphanGroups[gKey] = orphanGroup
					orphanGroupOrder = append(orphanGroupOrder, gKey)
				}
				orphanGroup.totalRootTargets++
				if part.Stats.FeedbackApplied != nil {
					if orphanGroup.feedbackApplied == nil {
						orphanGroup.feedbackApplied = &correlation.FeedbackApplied{}
					}
					orphanGroup.feedbackApplied.Confirmed += part.Stats.FeedbackApplied.Confirmed
					orphanGroup.feedbackApplied.Rejected += part.Stats.FeedbackApplied.Rejected
					orphanGroup.feedbackApplied.Ignored += part.Stats.FeedbackApplied.Ignored
				}
				tLocalToQualified := localToQualified
				tPrefix := target.prefix
				orphanGroup.rejectSources = append(orphanGroup.rejectSources, wsOrphanRejectSource{
					report: part,
					qualify: func(localID string) string {
						if q := tLocalToQualified[localID]; q != "" {
							return q
						}
						if tPrefix != "" {
							return workspace.QualifyID(localID, tPrefix)
						}
						return localID
					},
				})
				cleanSub := strings.Trim(filepath.ToSlash(target.subtreePrefix), "/")
				if inScope {
					if targetRepoKey != "" && !orphanGroup.seenRepoKey[targetRepoKey] {
						orphanGroup.seenRepoKey[targetRepoKey] = true
						orphanGroup.repoKeys = append(orphanGroup.repoKeys, targetRepoKey)
					}
					if cleanSub != "" {
						if targetRepoKey != "" {
							orphanGroup.subtreesByRepo[targetRepoKey] = cleanSub
						}
						orphanGroup.matchedSubtrees = append(orphanGroup.matchedSubtrees, cleanSub)
					} else {
						orphanGroup.matchedRootStore = true
						if targetRepoKey != "" && orphanGroup.rootRepoKey == "" {
							orphanGroup.rootRepoKey = targetRepoKey
						}
					}
				} else if cleanSub != "" {
					orphanGroup.unmatchedSubtree = append(orphanGroup.unmatchedSubtree, cleanSub)
				}
				if correlationPath != "" {
					canonStore := canonDir(filepath.Dir(correlationPath))
					if rel, rErr := filepath.Rel(canonRoot, canonStore); rErr == nil && rel != "." && rel != "" && !strings.HasPrefix(rel, "..") {
						relSlash := filepath.ToSlash(rel)
						if !orphanGroup.seenStoreDir[relSlash] {
							orphanGroup.seenStoreDir[relSlash] = true
							orphanGroup.storeDirs = append(orphanGroup.storeDirs, relSlash)
						}
					}
				}
			}

			for localID, hist := range part.Histories {
				qualID := localToQualified[localID]
				if qualID == "" && target.prefix != "" {
					qualID = workspace.QualifyID(localID, target.prefix)
				}
				if qualID == "" {
					qualID = localID
				}
				if inScope && targetRepoKey != "" {
					beadRepoKeys[qualID] = targetRepoKey
				}
				hist.BeadID = qualID
				events := make([]correlation.BeadEvent, len(hist.Events))
				for i, ev := range hist.Events {
					ev.BeadID = qualID
					events[i] = ev
					if inScope {
						if ev.Timestamp.After(latestTime) {
							latestTime = ev.Timestamp
							latestSHA = ev.CommitSHA
						}
						if low := strings.ToLower(strings.TrimSpace(ev.CommitSHA)); low != "" {
							commitRepoDirs[low] = gitRoot
						}
					}
				}
				hist.Events = events
				hist.Milestones = correlation.GetBeadMilestones(hist.Events)

				// P18A-3: Preserve git-root-relative unprefixed commit file paths for OrphanDetector
				// before optional multi-root display prefixing mutates cc.Files.
				orphanCommits := make([]correlation.CorrelatedCommit, len(hist.Commits))
				commits := make([]correlation.CorrelatedCommit, len(hist.Commits))
				for i, cc := range hist.Commits {
					cc.BeadID = qualID
					orphanCC := cc
					if len(cc.Files) > 0 {
						orphanCC.Files = append([]correlation.FileChange(nil), cc.Files...)
					}
					orphanCommits[i] = orphanCC
					if inScope {
						if low := strings.ToLower(strings.TrimSpace(cc.SHA)); low != "" {
							commitRepoDirs[low] = gitRoot
						}
						if lowShort := strings.ToLower(strings.TrimSpace(cc.ShortSHA)); lowShort != "" {
							commitRepoDirs[lowShort] = gitRoot
						}
						if prefixFiles && target.label != "" && len(cc.Files) > 0 {
							files := make([]correlation.FileChange, len(cc.Files))
							repoPrefix := target.label + "/"
							for j, f := range cc.Files {
								cleanRel := strings.TrimPrefix(filepath.ToSlash(f.Path), "./")
								if !strings.HasPrefix(cleanRel, repoPrefix) {
									f.Path = repoPrefix + strings.TrimLeft(cleanRel, "/")
								} else {
									f.Path = cleanRel
								}
								files[j] = f
							}
							cc.Files = files
						}
						if cc.Timestamp.After(latestTime) {
							latestTime = cc.Timestamp
							latestSHA = cc.SHA
						}
					}
					commits[i] = cc
				}
				if orphanGroup != nil {
					orphanHist := hist
					orphanHist.Commits = orphanCommits
					orphanGroup.allRootHistories[qualID] = orphanHist
					if inScope {
						orphanGroup.scopedHistories[qualID] = orphanHist
					}
				}
				if inScope {
					hist.Commits = commits
					mergedHistories[qualID] = hist
				}
			}
			if inScope && latestSHA == "" && part.LatestCommitSHA != "" {
				latestSHA = part.LatestCommitSHA
			}
		}

		if successCount == 0 && lastErr != nil {
			return HistoryLoadedMsg{
				DataGeneration:    dataGeneration,
				RequestGeneration: requestGeneration,
				Error:             lastErr,
			}
		}

		// Run OrphanDetector once per distinct (gitRoot, targetRev) over merged histories and union storeDirs (P17-1, P17-9, P18A-3, P18A-15).
		for _, gKey := range orphanGroupOrder {
			if ctx.Err() != nil {
				break
			}
			grp := orphanGroups[gKey]
			if grp == nil || grp.gitRoot == "" || (len(grp.repoKeys) == 0 && len(grp.scopedHistories) == 0) {
				continue
			}
			grpReport := &correlation.HistoryReport{
				Stats:       correlation.HistoryStats{FeedbackApplied: grp.feedbackApplied},
				Histories:   grp.allRootHistories,
				CommitIndex: correlation.BuildCommitIndex(grp.allRootHistories),
			}
			for _, rs := range grp.rejectSources {
				grpReport.MergeRejectedPairs(rs.report, rs.qualify)
			}
			orphanNow := referenceNow.UTC()
			if orphanNow.IsZero() {
				orphanNow = time.Now().UTC()
			}
			detector := correlation.NewOrphanDetectorAt(grpReport, grp.gitRoot, orphanNow).
				WithStoreDirs(grp.storeDirs...)
			if candidateIDs != nil || len(grp.scopedHistories) < len(grp.allRootHistories) {
				grpScope := make(map[string]bool, len(grp.scopedHistories))
				for id := range grp.scopedHistories {
					if candidateIDs == nil || candidateIDs[id] {
						grpScope[id] = true
					}
				}
				// P35-A1-4: Skip git roots with zero matching in-scope beads (matching detectWorkspaceOrphans).
				if candidateIDs != nil && len(grpScope) == 0 {
					continue
				}
				detector.WithScopeFilter(grpScope)
			}
			if normScopeRepo != "" && grp.totalRootTargets > 1 {
				if grp.matchedRootStore && len(grp.unmatchedSubtree) > 0 {
					detector.WithSubtreeScope(nil, grp.unmatchedSubtree)
				} else if !grp.matchedRootStore && len(grp.matchedSubtrees) > 0 {
					detector.WithSubtreeScope(grp.matchedSubtrees, nil)
				}
			}
			oRep, oErr := detector.DetectOrphans(correlation.ExtractOptions{Limit: 500, Revision: grp.rev})
			if oErr != nil || oRep == nil {
				continue
			}
			wsTotalOrphanCommits += oRep.Stats.TotalCommits
			wsOrphanCommitsCount += oRep.Stats.OrphanCount
			wsOrphanRootStats = append(wsOrphanRootStats, HistoryOrphanRootStat{
				RepoKeys:     append([]string(nil), grp.repoKeys...),
				OrphanCount:  oRep.Stats.OrphanCount,
				TotalCommits: oRep.Stats.TotalCommits,
			})
			for _, cand := range oRep.Candidates {
				if cand.SuspicionScore < 30 {
					continue
				}
				lowSHA := strings.ToLower(strings.TrimSpace(cand.SHA))
				if lowSHA == "" || seenOrphanSHAs[lowSHA] {
					continue
				}
				seenOrphanSHAs[lowSHA] = true
				commitRepoDirs[lowSHA] = grp.gitRoot
				if lowShort := strings.ToLower(strings.TrimSpace(cand.ShortSHA)); lowShort != "" {
					commitRepoDirs[lowShort] = grp.gitRoot
				}
				if len(grp.repoKeys) == 1 {
					orphanRepoKeys[lowSHA] = grp.repoKeys[0]
				} else if len(grp.repoKeys) > 1 {
					matchedRepo := ""
					ambiguous := false
					for _, f := range cand.Files {
						cleanPath := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(f)), "./")
						fileRepo := ""
						bestLen := -1
						for rk, sub := range grp.subtreesByRepo {
							if sub == "" {
								continue
							}
							if (cleanPath == sub || strings.HasPrefix(cleanPath, sub+"/")) && len(sub) > bestLen {
								bestLen = len(sub)
								fileRepo = rk
							}
						}
						if fileRepo == "" && grp.rootRepoKey != "" {
							fileRepo = grp.rootRepoKey
						}
						if fileRepo != "" {
							if matchedRepo == "" {
								matchedRepo = fileRepo
							} else if matchedRepo != fileRepo {
								ambiguous = true
							}
						}
					}
					if matchedRepo == "" && !ambiguous && len(cand.ProbableBeads) > 0 {
						for _, pb := range cand.ProbableBeads {
							if rk := beadRepoKeys[pb.BeadID]; rk != "" {
								if matchedRepo == "" {
									matchedRepo = rk
								} else if matchedRepo != rk {
									ambiguous = true
								}
							}
						}
					}
					if matchedRepo != "" && !ambiguous {
						orphanRepoKeys[lowSHA] = matchedRepo
					}
				}
				wsOrphans = append(wsOrphans, cand)
			}
		}

		if effectiveRev != "" && latestSHA == "" {
			latestSHA = effectiveRev
		}
		commitIndex := correlation.BuildCommitIndex(mergedHistories)
		stats := recomputeUIHistoryStats(mergedHistories, allStrategies, mergedFeedback)
		report := &correlation.HistoryReport{
			GeneratedAt:     time.Now().UTC(),
			DataHash:        dataHash,
			GitRange:        gitRange,
			LatestCommitSHA: latestSHA,
			Window: &correlation.HistoryWindow{
				Revision: effectiveRev,
				Limit:    500,
				Commits:  totalWalkedCommits,
			},
			Stats:       stats,
			Histories:   mergedHistories,
			CommitIndex: commitIndex,
		}
		sort.Slice(wsOrphans, func(i, j int) bool {
			if wsOrphans[i].SuspicionScore != wsOrphans[j].SuspicionScore {
				return wsOrphans[i].SuspicionScore > wsOrphans[j].SuspicionScore
			}
			if !wsOrphans[i].Timestamp.Equal(wsOrphans[j].Timestamp) {
				return wsOrphans[i].Timestamp.After(wsOrphans[j].Timestamp)
			}
			return wsOrphans[i].SHA < wsOrphans[j].SHA
		})
		if len(wsOrphans) > 50 {
			wsOrphans = wsOrphans[:50]
		}
		var wsOrphanRatio float64
		if wsTotalOrphanCommits > 0 {
			wsOrphanRatio = float64(wsOrphanCommitsCount) / float64(wsTotalOrphanCommits)
		}
		return HistoryLoadedMsg{
			DataGeneration:    dataGeneration,
			RequestGeneration: requestGeneration,
			Report:            report,
			CommitRepoDirs:    commitRepoDirs,
			BeadRepoKeys:      beadRepoKeys,
			Orphans:           wsOrphans,
			OrphanRatio:       wsOrphanRatio,
			OrphanRepoKeys:    orphanRepoKeys,
			OrphanRootStats:   wsOrphanRootStats,
		}
	}
}

func cloneIssuesForAsync(issues []model.Issue) []model.Issue {
	if len(issues) == 0 {
		return nil
	}
	clones := make([]model.Issue, len(issues))
	for i := range issues {
		clones[i] = issues[i].Clone()
	}
	return clones
}

func splitHistoricalGitBeadsPath(beadsPath string) (rev, repoRelPath string, ok bool) {
	trimmed := strings.TrimSpace(beadsPath)
	if !strings.HasPrefix(trimmed, "git:") {
		return "", "", false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "git:"))
	if rest == "" {
		return "", "", true
	}
	braceDepth := 0
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '{':
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		case ':':
			if braceDepth == 0 {
				return strings.TrimSpace(rest[:i]), strings.TrimSpace(rest[i+1:]), true
			}
		}
	}
	return rest, "", true
}

func gitRevisionFromBeadsPath(beadsPath string) string {
	rev, _, _ := splitHistoricalGitBeadsPath(beadsPath)
	return rev
}

// ReadinessScope keeps selected work separate from graph context. A nil
// CandidateIDs map selects all issues; an empty map selects no work.
type ReadinessScope struct {
	Authority           *model.ReadinessIndex
	CandidateIDs        map[string]bool
	LabelFilter         string
	RepoFilter          string
	GraphRoot           string
	AuthorityIncomplete bool
	SourceDegraded      bool
	ExplicitDB          bool
	ForceFullAnalysis   bool
	ReferenceNow        time.Time
}

type advancedInsightsCacheKey struct {
	stats       *analysis.GraphStats
	dataGen     uint64
	recipeName  string
	activeRepos string
	scopeKey    string
}

// Model is the main Bubble Tea model for the beads viewer
type Model struct {
	// Data
	issues                   []model.Issue
	pooledIssues             []*model.Issue // Issue pool refs for sync reloads (return to pool on replace)
	issueMap                 map[string]*model.Issue
	analyzer                 *analysis.Analyzer
	analysis                 *analysis.GraphStats
	phase2PreparationCancel  context.CancelFunc
	candidateIDs             map[string]bool              // Owned selection; graph context remains in issues.
	scopeLabelFilter         string                       // Optional CLI --label filter for dynamic historical scoping.
	scopeRepoFilter          string                       // Optional CLI --repo filter for dynamic historical scoping.
	scopeGraphRoot           string                       // Optional CLI --graph-root epic/node scope (W36-5).
	scopeRecipeFilter        string                       // Immutable startup CLI --recipe scope paired with candidateIDs (P17-2).
	forceFullAnalysis        bool                         // CLI --force-full-analysis: compute exact Phase 2 metrics regardless of graph size (W36-1).
	authorityHash            string                       // Full authority hash (including tombstones) for export provenance.
	authorityIncomplete      bool                         // True when authority is incomplete, historical, or warned.
	sourceDegraded           bool                         // True when discovery fell back to a stale/degraded source.
	isExplicitDB             bool                         // True when source was explicitly pinned via --db / BEADS_DB.
	referenceNow             time.Time                    // Optional pinned reference clock (e.g. --as-of).
	asOfRevision             string                       // Optional revision bound for correlation history (e.g. --as-of).
	beadsPath                string                       // Path to beads.jsonl for reloading
	watcher                  *watcher.Watcher             // File watcher for live reload
	externalWatcherStatus    func() ExternalWatcherStatus // Optional polling/FS status for external CLI watchers
	instanceLock             *instance.Lock               // Multi-instance coordination lock
	cassPrefetchCancel       context.CancelFunc           // Cancels active debounced background cass lookup
	cassPrefetchGen          uint64                       // Generation fence for debounced background cass lookup
	cassPrefetchLastID       string                       // Last bead ID scheduled for debounced cass prefetch
	advancedInsightsCache    *analysis.AdvancedInsights
	advancedInsightsCacheKey advancedInsightsCacheKey
	advancedInsightsComputes uint64
	feedbackSummary          *analysis.FeedbackJSON

	// Background Worker (Phase 2 architecture - bv-m7v8)
	// snapshot is the current immutable data snapshot from BackgroundWorker.
	// Access is safe without locks because Bubble Tea ensures Update() and View()
	// don't run concurrently. When nil, the UI uses legacy m.issues/m.issueMap fields.
	snapshot *DataSnapshot
	// snapshotInitPending is true until we receive the first BackgroundWorker snapshot
	// (or an error), allowing a polished cold-start loading screen (bv-tspo).
	snapshotInitPending bool
	// backgroundWorker manages async data loading (nil if background mode disabled)
	backgroundWorker       *BackgroundWorker
	lastWorkerGeneration   uint64
	lastAppliedSnapshotVer uint64
	workerSpinnerIdx       int // Spinner frame for background worker activity (bv-9nfy)
	lastForceRefresh       time.Time

	// UI Components
	list                   list.Model
	listItemsBuffer        []list.Item
	listOrderHash          uint64
	snapshotListGeneration uint64 // Pristine rows installed from the current snapshot.
	listDataGeneration     uint64
	listQueryGeneration    uint64
	listWhatIfBatchIDs     []string
	listWhatIfBatchSet     map[string]bool
	listWhatIfBatchResult  *analysis.WhatIfBatchResult
	pendingFilterTerm      string
	pendingSelectedID      string
	viewport               viewport.Model
	viewportContent        string // Exact bytes last installed; cleared when recreating the viewport.
	renderer               *MarkdownRenderer
	board                  BoardModel
	labelDashboard         LabelDashboardModel
	velocityComparison     VelocityComparisonModel // bv-125
	shortcutsSidebar       ShortcutsSidebar        // bv-3qi5
	graphView              GraphModel
	tree                   TreeModel // Hierarchical tree view (bv-gllx)
	insightsPanel          InsightsModel
	flowMatrix             FlowMatrixModel // Cross-label flow matrix
	flowDetailID           string          // Read-only endpoint detail inside the flow view.
	theme                  Theme
	keyRegistry            *KeyRegistry // Centralized key dispatch (bv-3bsx)

	// Update State
	updateAvailable bool
	updateTag       string
	updateURL       string

	// Focus and View State
	focused                       focus
	focusBeforeHelp               focus // Stores focus before opening help overlay
	embeddedTextInputSession      embeddedTextInputSession
	embeddedTextInputGen          uint64
	isSplitView                   bool
	splitViewUserOverride         bool
	splitViewUserWant             bool
	splitPaneRatio                float64 // Ratio of list pane width (0.2-0.8), default 0.4
	isBoardView                   bool
	isGraphView                   bool
	isActionableView              bool
	isHistoryView                 bool
	isTreeView                    bool // True when main issue panel is using collapsible tree presentation (#218)
	treeDetailsEnabled            bool // True when details are toggled on in tree presentation (#218)
	treeDetailIssueID             string
	treeSavedFlatSplit            bool
	treeSavedFlatSplitOverride    bool
	treeSavedFlatSplitWant        bool
	treeSavedFlatShowDetails      bool
	treeHasSavedFlatLayout        bool
	showDetails                   bool
	showHelp                      bool
	helpScroll                    int // Scroll offset for help overlay
	showQuitConfirm               bool
	ready                         bool
	width                         int
	height                        int
	showLabelHealthDetail         bool
	showLabelDrilldown            bool
	showVelocityComparison        bool
	labelHealthDetail             *analysis.LabelHealth
	labelHealthDetailFlow         labelFlowSummary
	labelHealthDetailSparkline    string
	labelHealthDetailTrendSym     string
	labelHealthDetailAttention    *analysis.LabelAttentionScore
	labelHealthDetailCascade      *analysis.BlockageCascadeResult
	labelHealthDetailCooccurrence []labelCount
	labelHealthDetailTopUnblocks  []analysis.UnblockRecommendation
	labelDrilldownLabel           string
	labelDrilldownIssues          []model.Issue
	labelDrilldownCache           map[string][]model.Issue
	showLabelGraphAnalysis        bool
	labelGraphAnalysisResult      *LabelGraphAnalysisResult
	attentionView                 AttentionModel // ] ranked label attention view (bv-117)
	attentionCache                analysis.LabelAttentionResult
	attentionCached               bool
	showShortcutsSidebar          bool // bv-3qi5 toggleable shortcuts sidebar

	// Key combo state (bv-6fm0)
	pendingComboKey   string    // Key waiting for potential combo (e.g., "g" for gg)
	pendingComboTime  time.Time // When the pending key was pressed
	pendingComboFocus focus     // Focus context where combo started (prevents cross-view dispatch)
	labelHealthCached bool
	labelHealthCache  analysis.LabelAnalysisResult

	// Actionable view
	actionableView ActionableModel

	// History view
	historyView                  HistoryModel
	historyFullReport            *correlation.HistoryReport
	historyCommitRepoDirs        map[string]string
	historyBeadRepoKeys          map[string]string
	historyLoading               bool // True while history is being loaded in background
	historyLoadFailed            bool // True if history loading failed
	historyReportDataGeneration  uint64
	historyLoadDataGeneration    uint64
	historyLoadRequestGeneration uint64
	historyLoadCancel            context.CancelFunc
	historyLoadCommand           historyLoadCommandFactory

	// Filter and sort state
	currentFilter                  string
	sortMode                       SortMode // bv-3ita: current sort mode
	semanticSearchEnabled          bool
	semanticIndexBuilding          bool
	semanticSearchIdentity         search.EmbedderIdentity
	semanticQueryFailed            bool
	semanticDataGeneration         uint64
	semanticIndexBuildGen          uint64
	semanticIndexBuildData         uint64
	semanticIndexSaver             semanticIndexSaveFunc
	semanticIndexSaveActive        *semanticIndexSaveRequest
	semanticIndexSavePending       *semanticIndexSaveRequest
	semanticSearch                 *SemanticSearch
	semanticHybridEnabled          bool
	semanticHybridPreset           search.PresetName
	semanticHybridCustomWeights    search.Weights
	semanticHybridHasCustomWeights bool
	semanticHybridBuilding         bool
	semanticHybridBuildGen         uint64
	semanticHybridBuildData        uint64
	semanticHybridReady            bool
	semanticQueryGeneration        uint64
	semanticFilterBuilding         bool
	semanticFilterDataGen          uint64
	semanticFilterQueryGen         uint64
	semanticFilterTerm             string
	lastSearchTerm                 string

	// Stats (cached)
	countOpen    int
	countReady   int
	countBlocked int
	countClosed  int

	// Priority hints
	showPriorityHints bool
	priorityHints     map[string]*analysis.PriorityRecommendation // issueID -> recommendation

	// Triage insights (bv-151)
	triageScores  map[string]float64                // issueID -> triage score
	triageReasons map[string]analysis.TriageReasons // issueID -> reasons
	unblocksMap   map[string][]string               // issueID -> IDs that would be unblocked
	quickWinSet   map[string]bool                   // issueID -> true if quick win
	blockerSet    map[string]bool                   // issueID -> true if significant blocker

	// Recipe picker
	showRecipePicker     bool
	recipePicker         RecipePickerModel
	activeRecipe         *recipe.Recipe
	activeRecipeIssueIDs map[string]bool
	recipeLoader         *recipe.Loader
	recipeListItems      []list.Item
	recipeCollapsed      map[string]bool
	recipeMetricValues   map[string]map[string]float64
	recipeBlockerCounts  map[string]int
	recipeGraphOwned     bool

	// Label picker (bv-126)
	showLabelPicker bool
	labelPicker     LabelPickerModel

	// Repo picker (workspace mode)
	showRepoPicker        bool
	repoPicker            RepoPickerModel
	focusBeforeRepoPicker focus

	// Time-travel mode
	timeTravelMode         bool
	timeTravelDiff         *analysis.SnapshotDiff
	timeTravelModMap       map[string]*analysis.ModifiedIssue
	timeTravelSince        string
	timeTravelDensityDelta float64
	historyFullOrphans     []correlation.OrphanCandidate
	historyOrphanRatio     float64
	historyOrphanRepoKeys  map[string]string
	historyOrphanRootStats []HistoryOrphanRootStat
	causalityCancel        context.CancelFunc
	causalityRequestGen    uint64
	causalityLoadingBead   string
	newIssueIDs            map[string]bool // Issues in diff.NewIssues
	closedIssueIDs         map[string]bool // Issues in diff.ClosedIssues
	modifiedIssueIDs       map[string]bool // Issues in diff.ModifiedIssues
	reopenedIssueIDs       map[string]bool // Issues in diff.ReopenedIssues

	// Time-travel input prompt
	timeTravelInput      textinput.Model
	showTimeTravelPrompt bool

	// Status message (for temporary feedback)
	statusMsg                  string
	statusIsError              bool
	clipboardRequestID         uint64
	brUpdateInFlight           bool
	editorSession              *editorSession
	editorCancel               context.CancelFunc
	sourceReload               func(context.Context) (SourceReloadResult, error)
	sourceVersion              uint64
	sourceReloadRequest        uint64
	sourceReloadCancel         context.CancelFunc
	ownedAnalysis              *analysis.GraphStats
	analysisCancel             context.CancelFunc
	sourceStaleReason          string
	pendingTrackerRefresh      *model.IssueOrigin
	pendingExportSource        string
	pendingExportSession       *editorSession
	pendingExportDraft         string
	bdRefreshCancel            context.CancelFunc
	bdRefreshRequest           uint64
	restoreBackgroundAfterEdit bool
	allowBackgroundAutoPromote bool

	// Workspace mode state
	workspaceMode        bool            // True when viewing multiple repos
	workspaceInfo        WorkspaceInfo   // Full workspace metadata including configured repo targets
	workspaceFailedCount int             // Count of failed workspace repos
	availableRepos       []string        // List of repo prefixes available
	activeRepos          map[string]bool // Which repos are currently shown (nil = all)
	workspaceSummary     string          // Summary text for footer (e.g., "3 repos")

	// Alerts panel (bv-168)
	alerts                 []drift.Alert
	alertsSkippedChecks    []drift.SkippedCheck
	alertsCritical         int
	alertsWarning          int
	alertsInfo             int
	showAlertsPanel        bool
	alertsTab              int // 0 = Alerts, 1 = Hygiene Suggestions
	alertsCursor           int
	suggestionsCursor      int
	alertsSeverityFilter   string // "", "critical", "warning", "info" (W42-4)
	suggestionsTypeFilter  string // "", "cycle", "duplicate", "dependency", "label", "stale" (W42-4)
	dismissedAlerts        map[string]bool
	suggestionsCache       []analysis.Suggestion
	suggestionsCacheGen    uint64
	suggestionsCacheScope  string
	suggestionsCacheLoaded bool

	// Sprint view (bv-161)
	sprints                []model.Sprint
	sprintsLoadedFromDisk  bool
	selectedSprint         *model.Sprint
	isSprintView           bool
	sprintViewText         string
	sprintScroll           int
	sprintBeadCursor       int
	sprintAtRiskThresholds analysis.AtRiskThresholds

	// Cached dataset-level ETA context (O(1+L) per-issue forecasts on cursor move)
	etaCtx               *analysis.ETAContext
	etaCtxStats          *analysis.GraphStats
	etaCtxPhase2Ready    bool
	etaCtxDataGen        uint64
	etaCtxScopeKey       string
	etaCtxCount          int
	etaCtxMinute         int64
	boardScopedAnalyzer  *analysis.Analyzer
	boardScopedAnalysis  *analysis.GraphStats
	boardScopedETACtx    *analysis.ETAContext
	boardScopedPrioHints map[string]*analysis.PriorityRecommendation
	boardScopedStatsRef  *analysis.GraphStats
	boardScopedDataGen   uint64
	boardScopedScopeKey  string
	boardScopedRefNow    int64
	scopedRiskCache      map[string]analysis.RiskSignals
	scopedRiskStatsRef   *analysis.GraphStats
	scopedRiskPhase2     bool
	scopedRiskDataGen    uint64
	scopedRiskScopeKey   string
	scopedRiskRefNow     int64

	// Concurrently readable active internal watcher/worker path for external sibling watcher Sync.
	internalWatchedPath *atomic.Pointer[string]

	// AGENTS.md integration (bv-i8dk)
	showAgentPrompt  bool
	agentPromptModal AgentPromptModal
	workDir          string // Working directory for agent file detection

	// Tutorial integration (bv-8y31)
	showTutorial              bool
	tutorialModel             TutorialModel
	focusBeforeTutorial       focus
	contextBeforeTutorial     string
	capsLockTracker           *CapsLockTracker
	tutorialKeyBindings       TutorialKeyBindings
	tutorialKeyBindingsLoaded bool

	// Cass session preview modal (bv-5bqh)
	showCassModal   bool
	cassModal       CassSessionModal
	cassCorrelator  *cass.Correlator
	cassWorkspace   string
	cassDetector    *cass.Detector // set by the startup health check; reused by V
	cassStatus      cass.Status    // startup detection result shown in the footer
	cassRequest     *cassSessionRequest
	cassReturnFocus focus

	// Self-update modal (bv-182)
	showUpdateModal        bool
	updateModal            UpdateModal
	lastCompletedUpdateTag string
	lastCompletedUpdateURL string

	// Last active non-modal view focus for modal Z-order restoration
	savedViewFocus focus
	quitting       bool
}

// labelCount is a simple label->count pair for display
type labelCount struct {
	Label string
	Count int
}

type labelFlowSummary struct {
	Incoming []labelCount
	Outgoing []labelCount
}

// repoScopedIssues returns m.issues filtered by m.activeRepos when workspace
// repo filtering is active (nil activeRepos = all repos).
func (m *Model) repoScopedIssues() []model.Issue {
	if !m.workspaceMode || m.activeRepos == nil {
		return m.issues
	}
	scoped := make([]model.Issue, 0, len(m.issues))
	for _, issue := range m.issues {
		repoKey := issueRepoKey(issue)
		if repoKey != "" && !m.activeRepos[repoKey] {
			continue
		}
		scoped = append(scoped, issue)
	}
	return scoped
}

func (m *Model) candidateScopedIssues() []model.Issue {
	base := m.repoScopedIssues()
	if m.candidateIDs == nil {
		return base
	}
	scoped := make([]model.Issue, 0, len(base))
	for _, issue := range base {
		if m.candidateIDs[issue.ID] {
			scoped = append(scoped, issue)
		}
	}
	return scoped
}

// getCrossFlowsForLabel returns outgoing cross-label dependency counts for a label
func (m *Model) getCrossFlowsForLabel(label string) labelFlowSummary {
	cfg := analysis.DefaultLabelHealthConfig()
	flow := analysis.ComputeCrossLabelFlowWithScope(m.repoScopedIssues(), cfg, m.candidateIDs)
	out := labelFlowSummary{}
	inCounts := make(map[string]int)
	outCounts := make(map[string]int)

	for _, dep := range flow.Dependencies {
		if dep.ToLabel == label {
			inCounts[dep.FromLabel] += dep.IssueCount
		}
		if dep.FromLabel == label {
			outCounts[dep.ToLabel] += dep.IssueCount
		}
	}

	for lbl, c := range inCounts {
		out.Incoming = append(out.Incoming, labelCount{Label: lbl, Count: c})
	}
	for lbl, c := range outCounts {
		out.Outgoing = append(out.Outgoing, labelCount{Label: lbl, Count: c})
	}

	sort.Slice(out.Incoming, func(i, j int) bool {
		if out.Incoming[i].Count == out.Incoming[j].Count {
			return out.Incoming[i].Label < out.Incoming[j].Label
		}
		return out.Incoming[i].Count > out.Incoming[j].Count
	})
	sort.Slice(out.Outgoing, func(i, j int) bool {
		if out.Outgoing[i].Count == out.Outgoing[j].Count {
			return out.Outgoing[i].Label < out.Outgoing[j].Label
		}
		return out.Outgoing[i].Count > out.Outgoing[j].Count
	})

	return out
}

// filterIssuesByLabel returns issues that contain the given label (case-sensitive match)
func (m *Model) filterIssuesByLabel(label string) []model.Issue {
	if m.labelDrilldownCache != nil {
		if cached, ok := m.labelDrilldownCache[label]; ok {
			return cached
		}
	}

	var out []model.Issue
	for _, iss := range m.candidateScopedIssues() {
		for _, l := range iss.Labels {
			if l == label {
				out = append(out, iss)
				break
			}
		}
	}

	if m.labelDrilldownCache != nil {
		m.labelDrilldownCache[label] = out
	}
	return out
}

// extractLabelCounts converts LabelStats map to a simple count map for the label picker
func extractLabelCounts(stats map[string]*analysis.LabelStats) map[string]int {
	counts := make(map[string]int)
	for label, stat := range stats {
		if stat != nil {
			counts[label] = stat.TotalCount
		}
	}
	return counts
}

// WorkspaceRepoTarget describes a configured workspace repository for historical
// loading and scoping even when the repository has zero live issues at HEAD.
type WorkspaceRepoTarget struct {
	Name     string
	Path     string
	BeadsDir string
	Prefix   string
	Revision string
}

// WorkspaceInfo contains workspace loading metadata for TUI display
type WorkspaceInfo struct {
	Enabled      bool
	RepoCount    int
	FailedCount  int
	TotalIssues  int
	RepoPrefixes []string
	Repos        []WorkspaceRepoTarget
}

func (m *Model) updateSemanticIDs(items []list.Item) {
	if m.semanticSearch == nil {
		return
	}
	ids := make([]string, 0, len(items))
	docs := make(map[string]string, len(items))
	for _, it := range items {
		if issueItem, ok := it.(IssueItem); ok {
			id := issueItem.Issue.ID
			ids = append(ids, id)
			docs[id] = search.IssueDocument(issueItem.Issue)
		}
	}
	m.invalidateSemanticFilter()
	m.semanticSearch.SetDocuments(ids, docs)
}

func (m *Model) installSnapshotSemanticDocuments(ids []string, docs map[string]string) {
	if m.semanticSearch == nil {
		return
	}
	m.invalidateSemanticFilter()
	m.semanticSearch.setSnapshotDocuments(ids, docs)
}

func (m *Model) invalidateSemanticFilter() {
	m.semanticQueryGeneration++
	m.semanticFilterBuilding = false
	m.semanticFilterDataGen = 0
	m.semanticFilterQueryGen = 0
	m.semanticFilterTerm = ""
	if m.semanticSearch != nil {
		m.semanticSearch.ClearPending()
	}
}

func (m *Model) beginSemanticDatasetUpdate() {
	m.cancelCassLookup()
	// A command already running retains its old correlator/cache. Its results
	// cannot seed a lookup for refreshed title or timestamp metadata.
	m.cassCorrelator = nil
	m.historyView.ClearSessionCache()
	m.advancedInsightsCache = nil
	m.advancedInsightsCacheKey = advancedInsightsCacheKey{}
	m.etaCtx = nil
	m.suggestionsCacheLoaded = false
	m.suggestionsCache = nil
	m.semanticDataGeneration++
	m.invalidateSemanticFilter()
	m.semanticIndexBuilding = false
	m.semanticIndexBuildGen++
	m.semanticIndexBuildData = 0
	m.semanticSearchIdentity = search.EmbedderIdentity{}
	m.semanticQueryFailed = false
	// A save that has not started yet is obsolete as soon as its dataset is.
	// An active save cannot be cancelled safely; serialization ensures a later
	// accepted generation will be persisted after it completes.
	m.semanticIndexSavePending = nil
	m.semanticHybridBuilding = false
	m.semanticHybridBuildGen++
	m.semanticHybridBuildData = 0
	m.semanticHybridReady = false
	if m.semanticSearch != nil {
		// The old vectors and metrics describe the previous ordered dataset and
		// must not be observable while replacements are still in flight.
		m.semanticSearch.SetIndex(nil, nil)
		m.semanticSearch.ResetCache()
		m.semanticSearch.SetMetricsCache(nil)
	}
}

func (m *Model) semanticIndexScopeKey() string {
	return semanticIndexScopeKey(m.workDir, m.beadsPath, m.isExplicitDB)
}

func (m *Model) startSemanticIndexBuild() tea.Cmd {
	if m.semanticSearch == nil {
		return nil
	}
	if m.semanticIndexBuilding && m.semanticIndexBuildData == m.semanticDataGeneration {
		return nil
	}
	m.semanticIndexBuilding = true
	m.semanticIndexBuildGen++
	m.semanticIndexBuildData = m.semanticDataGeneration
	indexWorkDir := m.workDir
	if m.beadsPath == "" || strings.HasPrefix(strings.TrimSpace(m.beadsPath), "git:") {
		indexWorkDir = ""
	}
	return BuildSemanticIndexCmd(m.issuesForAsync(), m.semanticDataGeneration, m.semanticIndexBuildGen, indexWorkDir, m.semanticIndexScopeKey())
}

func (m *Model) queueSemanticIndexSave(request semanticIndexSaveRequest) tea.Cmd {
	if m.semanticIndexSaveActive != nil {
		// Only the newest accepted build needs to follow the active write. Keeping
		// one pending request both bounds memory and guarantees the final on-disk
		// index is the newest accepted generation.
		m.semanticIndexSavePending = &request
		return nil
	}
	save := m.semanticIndexSaver
	if save == nil {
		save = saveSemanticIndex
	}
	m.semanticIndexSaveActive = &request
	return saveSemanticIndexCmd(request, save)
}

func (m *Model) finishSemanticIndexSave(msg semanticIndexSaveDoneMsg) tea.Cmd {
	active := m.semanticIndexSaveActive
	if active == nil || msg.DataGeneration != active.DataGeneration ||
		msg.BuildGeneration != active.BuildGeneration || msg.IndexPath != active.IndexPath {
		return nil
	}
	m.semanticIndexSaveActive = nil

	pending := m.semanticIndexSavePending
	m.semanticIndexSavePending = nil
	if pending == nil || pending.DataGeneration != m.semanticDataGeneration ||
		pending.BuildGeneration != m.semanticIndexBuildGen {
		return nil
	}
	return m.queueSemanticIndexSave(*pending)
}

func (m *Model) syncSemanticHybridConfig(enabled bool) {
	if m.semanticSearch == nil {
		return
	}
	if m.semanticHybridHasCustomWeights {
		m.semanticSearch.SetHybridConfigWithWeights(enabled, m.semanticHybridPreset, m.semanticHybridCustomWeights)
	} else {
		m.semanticSearch.SetHybridConfig(enabled, m.semanticHybridPreset)
	}
}

func (m *Model) semanticHybridLabel() string {
	if m.semanticHybridHasCustomWeights && (m.semanticHybridPreset == "" || m.semanticHybridPreset == "custom") {
		return "custom"
	}
	if m.semanticHybridPreset == "" {
		return string(search.PresetDefault)
	}
	return string(m.semanticHybridPreset)
}

func (m *Model) startSemanticHybridBuild() tea.Cmd {
	if m.semanticSearch == nil {
		return nil
	}
	if m.semanticHybridBuilding && m.semanticHybridBuildData == m.semanticDataGeneration {
		return nil
	}
	m.semanticHybridBuilding = true
	m.semanticHybridBuildGen++
	m.semanticHybridBuildData = m.semanticDataGeneration
	var readiness *model.ReadinessIndex
	if m.analyzer != nil {
		readiness = m.analyzer.Readiness()
	}
	refNow := m.referenceNow
	if refNow.IsZero() {
		refNow = m.analysisReferenceTime()
	}
	return BuildHybridMetricsAtCmd(m.issuesForAsync(), m.semanticDataGeneration, m.semanticHybridBuildGen, refNow, readiness)
}

func (m *Model) startSemanticFilter(term string) tea.Cmd {
	if m.semanticSearch == nil || strings.TrimSpace(term) == "" || m.list.FilterState() == list.Unfiltered ||
		m.list.FilterInput.Value() != term || !m.semanticSearch.Snapshot().Ready {
		return nil
	}
	if m.semanticFilterBuilding && m.semanticFilterDataGen == m.semanticDataGeneration &&
		m.semanticFilterTerm == term {
		return nil
	}
	m.semanticQueryGeneration++
	m.semanticFilterBuilding = true
	m.semanticFilterDataGen = m.semanticDataGeneration
	m.semanticFilterQueryGen = m.semanticQueryGeneration
	m.semanticFilterTerm = term
	return ComputeSemanticFilterCmd(
		m.semanticSearch,
		term,
		m.semanticFilterDataGen,
		m.semanticFilterQueryGen,
	)
}

func (m *Model) pendingSemanticFilterCmd() tea.Cmd {
	if !m.semanticSearchEnabled || m.semanticSearch == nil || m.list.FilterState() == list.Unfiltered {
		return nil
	}
	pendingTerm := m.semanticSearch.GetPendingTerm()
	currentTerm := m.list.FilterInput.Value()
	if pendingTerm == "" {
		return nil
	}
	if strings.TrimSpace(currentTerm) == "" || pendingTerm != currentTerm {
		m.semanticSearch.ClearPending()
		return nil
	}
	elapsed := time.Since(m.semanticSearch.GetLastQueryTime())
	if elapsed >= 150*time.Millisecond {
		return m.startSemanticFilter(pendingTerm)
	}
	return tea.Tick(150*time.Millisecond-elapsed, func(time.Time) tea.Msg {
		return semanticDebounceTickMsg{}
	})
}

func (m *Model) rejectWorkerGeneration(generation uint64) bool {
	if generation == 0 {
		return m.lastWorkerGeneration != 0
	}
	if m.backgroundWorker != nil && generation != m.backgroundWorker.Generation() {
		return true
	}
	return m.lastWorkerGeneration != 0 && generation < m.lastWorkerGeneration
}

// installBackgroundWorker establishes a new worker identity and resets the
// sequence fences owned by the previous instance. Worker-local generation and
// snapshot counters restart from one; stale completions remain excluded by the
// backgroundWorkerMsg pointer-identity fence in Update.
func (m *Model) installBackgroundWorker(worker *BackgroundWorker) {
	if worker == nil || m.backgroundWorker == worker {
		return
	}
	m.backgroundWorker = worker
	m.lastWorkerGeneration = 0
	m.lastAppliedSnapshotVer = 0
	m.syncInternalWatchedPath()
}

func (m *Model) acceptWorkerGeneration(generation uint64) {
	if generation > m.lastWorkerGeneration {
		m.lastWorkerGeneration = generation
	}
}

type snapshotListFilterMsg struct {
	snapshot        *DataSnapshot
	dataGeneration  uint64
	queryGeneration uint64
	term            string
	selectedID      string
	matches         tea.Msg
}

func waitForSnapshotListFilterCmd(snapshot *DataSnapshot, dataGeneration, queryGeneration uint64, term, selectedID string, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		msg := cmd()
		switch typed := msg.(type) {
		case list.FilterMatchesMsg:
			return snapshotListFilterMsg{
				snapshot:        snapshot,
				dataGeneration:  dataGeneration,
				queryGeneration: queryGeneration,
				term:            term,
				selectedID:      selectedID,
				matches:         typed,
			}
		case tea.BatchMsg:
			// list.Update batches its asynchronous refilter with unrelated
			// commands such as cursor blinking. Fence only FilterMatchesMsg;
			// returning the other messages unchanged preserves their normal
			// Bubble Tea delivery semantics.
			wrapped := make(tea.BatchMsg, 0, len(typed))
			for _, child := range typed {
				if child != nil {
					wrapped = append(wrapped, waitForSnapshotListFilterCmd(
						snapshot,
						dataGeneration,
						queryGeneration,
						term,
						selectedID,
						child,
					))
				}
			}
			return wrapped
		default:
			return msg
		}
	}
}

func (m *Model) prepareSnapshotListFilterCmd(snapshot *DataSnapshot, term, selectedID string, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	m.pendingFilterTerm = term
	m.pendingSelectedID = selectedID
	return waitForSnapshotListFilterCmd(
		snapshot,
		m.listDataGeneration,
		m.listQueryGeneration,
		term,
		selectedID,
		cmd,
	)
}

func (m *Model) selectedListIssueID(filterActive bool, term string) string {
	if selected := m.list.SelectedItem(); selected != nil {
		if item, ok := selected.(IssueItem); ok {
			return item.Issue.ID
		}
	}
	if filterActive && m.pendingFilterTerm == term {
		return m.pendingSelectedID
	}
	return ""
}

func (m *Model) selectVisibleListItemByID(id string) bool {
	if id == "" {
		return false
	}
	for i, raw := range m.list.VisibleItems() {
		item, ok := raw.(IssueItem)
		if ok && item.Issue.ID == id {
			m.list.Select(i)
			return true
		}
	}
	return false
}

// selectListIndex selects row i of the rows the list currently shows, clamped
// to that range. list.Select takes an index into VisibleItems(), not Items():
// while a fuzzy filter is applied the two differ, and an index past the visible
// rows leaves the paginator on a page that does not exist, which panics inside
// list.View with "slice bounds out of range" (GH #210).
func (m *Model) selectListIndex(i int) {
	n := len(m.list.VisibleItems())
	if i >= n {
		i = n - 1
	}
	if i < 0 {
		i = 0
	}
	m.list.Select(i)
}

// selectListIssueByID selects the issue with this ID when another view jumps
// to it. If only the fuzzy list filter hides the issue, the filter is cleared
// so the jump still lands on it; an issue outside the list entirely (status
// filter, recipe) leaves the selection unchanged. It reports whether the issue
// is now selected.
func (m *Model) selectListIssueByID(id string) bool {
	if m.selectVisibleListItemByID(id) {
		return true
	}
	if id == "" || m.list.FilterState() == list.Unfiltered {
		return false
	}
	found := false
	for _, raw := range m.list.Items() {
		if item, ok := raw.(IssueItem); ok && item.Issue.ID == id {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	m.clearListFuzzyFilter()
	return m.selectVisibleListItemByID(id)
}

// clearListFuzzyFilter drops the list's fuzzy filter with the same follow-up
// Update performs when the list leaves filtering: regroup recipe rows and
// retire every filter and semantic-search result computed for the old term.
func (m *Model) clearListFuzzyFilter() {
	m.list.ResetFilter()
	if m.recipeGroupingActive() {
		m.setListItems(m.recipeListItems)
	}
	m.lastSearchTerm = ""
	m.listQueryGeneration++
	m.pendingFilterTerm = ""
	m.pendingSelectedID = ""
	m.invalidateSemanticFilter()
	if m.semanticSearchEnabled {
		m.clearSemanticScores()
	}
}

// listViewInBounds renders the list from a copy whose selection is clamped to
// the visible rows. list.View slices VisibleItems() by the paginator's page
// without checking it, so a stale page must never reach it (GH #210).
func (m *Model) listViewInBounds() string {
	l := m.list
	if n := len(l.VisibleItems()); n > 0 && l.Index() >= n {
		l.Select(n - 1)
	}
	return l.View()
}

// listIndexInBounds is the selected row as listViewInBounds draws it, so the
// page-info line never reports a page past the visible rows.
func (m *Model) listIndexInBounds() int {
	idx := m.list.Index()
	if n := len(m.list.VisibleItems()); idx >= n {
		idx = n - 1
	}
	if idx < 0 {
		idx = 0
	}
	return idx
}

// installSnapshotListItems installs detached precomputed snapshot items. Every
// list filtering command captures the then-current items slice and can execute
// off-thread, so reloads must never reuse or mutate its backing array.
func (m *Model) installSnapshotListItems(snapshot *DataSnapshot) tea.Cmd {
	m.listDataGeneration++
	items := snapshot.listModelItems
	m.listItemsBuffer = append([]list.Item(nil), items...)
	cmd := m.list.SetItems(m.listItemsBuffer)
	m.listOrderHash = snapshot.listOrderHash
	m.snapshotListGeneration = m.listDataGeneration
	return cmd
}

func (m *Model) setListItems(items []list.Item) tea.Cmd {
	filterState := m.list.FilterState()
	filterTerm := m.list.FilterInput.Value()
	selectedID := m.selectedListIssueID(filterState != list.Unfiltered, filterTerm)
	m.recipeListItems = append([]list.Item(nil), items...)
	if filterState == list.Unfiltered {
		items = m.groupRecipeItems(items)
	}
	m.listDataGeneration++
	cmd := m.list.SetItems(items)
	m.updateSemanticIDs(items)
	if filterState == list.Unfiltered {
		m.selectVisibleListItemByID(selectedID)
		return cmd
	}

	// Membership/sort changes are user-driven and comparatively rare. Refilter
	// them synchronously so callers that historically returned only *Model cannot
	// strand the list with an empty filteredItems slice by dropping SetItems' Cmd.
	m.refilterListSynchronously(filterState, filterTerm, selectedID)
	return nil
}

// refilterListSynchronously replaces the visible filtered-item copies and
// invalidates every older asynchronous FilterMatchesMsg. Callers use this for
// programmatic filter/data changes; user keystrokes retain the asynchronous,
// generation-fenced path.
func (m *Model) refilterListSynchronously(filterState list.FilterState, filterTerm, selectedID string) {
	if filterState == list.Unfiltered {
		return
	}
	m.listQueryGeneration++
	m.pendingFilterTerm = ""
	m.pendingSelectedID = ""
	m.list.Select(0)
	m.list.SetFilterText(filterTerm)
	if filterState == list.Filtering {
		m.list.SetFilterState(list.Filtering)
	}
	if !m.selectVisibleListItemByID(selectedID) && len(m.list.VisibleItems()) > 0 {
		m.list.Select(0)
	}
	m.refreshTreeViewIfActive()
}

// replaceListPresentation installs detached IssueItem values without changing
// semantic IDs/documents. Filter commands can still be reading the previous
// backing slice concurrently, so presentation-only updates must copy-on-write.
func (m *Model) replaceListPresentation(items []list.Item, selectedID string) {
	filterState := m.list.FilterState()
	filterTerm := m.list.FilterInput.Value()
	m.listDataGeneration++
	_ = m.list.SetItems(items)
	m.refilterListSynchronously(filterState, filterTerm, selectedID)
}

func (m *Model) shouldShowSearchScores() bool {
	if !m.semanticSearchEnabled || !m.semanticHybridEnabled || m.semanticSearch == nil {
		return false
	}
	if m.list.FilterState() == list.Unfiltered {
		return false
	}
	if strings.TrimSpace(m.list.FilterInput.Value()) == "" {
		return false
	}
	return true
}

func (m *Model) updateListDelegate() {
	var riskByID map[string]analysis.RiskSignals
	if m.sortMode == SortRisk {
		riskByID = m.activeScopeRiskMap()
	} else {
		riskByID = m.cachedScopeRiskMap()
	}
	delegate := IssueDelegate{
		Theme:             m.theme,
		ShowPriorityHints: m.showPriorityHints,
		PriorityHints:     m.activeScopePriorityHints(),
		WorkspaceMode:     m.workspaceMode,
		ShowSearchScores:  m.shouldShowSearchScores(),
		MetricNames:       recipeMetricNames(m.activeRecipe),
		MetricValues:      m.recipeMetricValues,
		BlockerCounts:     m.recipeBlockerCounts,
		ReferenceNow:      m.referenceNow,
		SortMode:          m.sortMode,
		RiskByID:          riskByID,
		WhatIfBatchSet:    m.listWhatIfBatchSet,
		Readiness:         m.exportReadiness(),
	}
	if m.activeRecipe != nil {
		delegate.Columns = m.activeRecipe.View.Columns
		delegate.TruncateTitle = m.activeRecipe.View.TruncateTitle
	}
	m.list.SetDelegate(delegate)
}

func (m *Model) applySemanticScores(term string) {
	if m.semanticSearch == nil {
		return
	}
	scores, ok := m.semanticSearch.Scores(term)
	if !ok {
		return
	}
	current := m.list.Items()
	var items []list.Item
	changed := false
	for i := range current {
		issueItem, ok := current[i].(IssueItem)
		if !ok {
			continue
		}
		desired := issueItem
		if score, ok := scores[issueItem.Issue.ID]; ok {
			desired.SearchScore = score.Score
			desired.SearchTextScore = score.TextScore
			desired.SearchComponents = score.Components
			desired.SearchScoreSet = true
		} else {
			desired.SearchScore = 0
			desired.SearchTextScore = 0
			desired.SearchComponents = nil
			desired.SearchScoreSet = false
		}
		if issueItem.SearchScore == desired.SearchScore &&
			issueItem.SearchTextScore == desired.SearchTextScore &&
			issueItem.SearchScoreSet == desired.SearchScoreSet &&
			maps.Equal(issueItem.SearchComponents, desired.SearchComponents) {
			continue
		}
		if !changed {
			items = append([]list.Item(nil), current...)
			changed = true
		}
		items[i] = desired
	}
	if changed {
		selectedID := m.selectedListIssueID(m.list.FilterState() != list.Unfiltered, m.list.FilterInput.Value())
		m.replaceListPresentation(items, selectedID)
	}
}

func (m *Model) clearSemanticScores() bool {
	current := m.list.Items()
	var items []list.Item
	changed := false
	for i := range current {
		issueItem, ok := current[i].(IssueItem)
		if !ok {
			continue
		}
		if issueItem.SearchScoreSet || issueItem.SearchComponents != nil {
			if !changed {
				items = append([]list.Item(nil), current...)
			}
			issueItem.SearchScore = 0
			issueItem.SearchTextScore = 0
			issueItem.SearchComponents = nil
			issueItem.SearchScoreSet = false
			items[i] = issueItem
			changed = true
		}
	}
	if changed {
		selectedID := m.selectedListIssueID(m.list.FilterState() != list.Unfiltered, m.list.FilterInput.Value())
		m.replaceListPresentation(items, selectedID)
	}
	return changed
}

func (m *Model) issuesForAsync() []model.Issue {
	if m == nil {
		return nil
	}
	// Every caller hands this slice to a tea.Cmd that can run concurrently with
	// later UI updates. Phase 2 recipe sorting mutates m.issues in place, so even
	// non-pooled data must be detached before it crosses the async boundary.
	return cloneIssuesForAsync(m.issues)
}

// startHistoryLoad assigns ownership of the next history completion to the
// current dataset and a unique request. Correlation walks git history and may
// finish well after a snapshot swap, so an untagged result must never replace
// the view for newer issues.
func (m *Model) startHistoryLoad() tea.Cmd {
	return m.startHistoryLoadForce(false)
}

func (m *Model) startHistoryLoadForce(force bool) tea.Cmd {
	if m == nil {
		return nil
	}
	// Repeated startup/snapshot notifications for the same semantic dataset
	// share the in-flight git walk unless force=true (e.g. after persisting
	// interactive correlation feedback). Only a request with an owned cancellation
	// context is eligible: NewModel marks historyLoading before Init schedules
	// the first real command.
	if !force &&
		len(m.issues) > 0 &&
		m.historyLoading &&
		m.historyLoadCancel != nil &&
		m.historyLoadDataGeneration == m.semanticDataGeneration {
		return nil
	}

	m.cancelHistoryLoad()
	m.cancelCausalityLoad()
	m.historyLoadRequestGeneration++
	m.historyLoadDataGeneration = m.semanticDataGeneration
	m.historyLoadFailed = false

	if len(m.issues) == 0 {
		m.historyLoading = false
		m.historyLoadDataGeneration = 0
		m.historyFullReport = nil
		m.historyCommitRepoDirs = nil
		m.historyBeadRepoKeys = nil
		m.historyFullOrphans = nil
		m.historyOrphanRatio = 0
		m.historyOrphanRepoKeys = nil
		m.historyOrphanRootStats = nil
		m.historyView.SetReport(nil)
		m.historyView.SetOrphans(nil, 0)
		m.historyReportDataGeneration = 0
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.historyLoadCancel = cancel
	m.historyLoading = true
	var cmd tea.Cmd
	if m.historyLoadCommand == nil && m.workspaceMode && (len(m.workspaceInfo.Repos) > 0 || m.hasWorkspaceOrigins()) {
		captured := make([]workspaceBeadCapture, len(m.issues))
		for i := range m.issues {
			var localID, originWorkDir, originBeadsDir string
			if orig := m.issues[i].Origin; orig != nil {
				localID = orig.LocalID
				originWorkDir = strings.TrimSpace(orig.WorkingDirectory)
				if originWorkDir != "" {
					originBeadsDir = strings.TrimSpace(orig.TrackerDirectory)
				} else if canDeriveWorkspaceFromTrackerOrigin(orig) {
					originBeadsDir = strings.TrimSpace(orig.TrackerDirectory)
					originWorkDir = filepath.Dir(filepath.Clean(originBeadsDir))
				}
			}
			captured[i] = workspaceBeadCapture{
				qualifiedID:    m.issues[i].ID,
				localID:        localID,
				title:          m.issues[i].Title,
				status:         string(m.issues[i].Status),
				sourceRepo:     m.issues[i].SourceRepo,
				originWorkDir:  originWorkDir,
				originBeadsDir: originBeadsDir,
			}
		}
		var candCopy map[string]bool
		if m.candidateIDs != nil {
			candCopy = make(map[string]bool, len(m.candidateIDs))
			for id, ok := range m.candidateIDs {
				if ok {
					candCopy[id] = true
				}
			}
		}
		refNow := m.analysisReferenceTime().UTC()
		repos := append([]WorkspaceRepoTarget(nil), m.workspaceInfo.Repos...)
		cmd = loadWorkspaceHistoryAtRevisionCmd(
			ctx,
			captured,
			repos,
			m.workDir,
			m.asOfRevision,
			m.scopeRepoFilter,
			candCopy,
			analysis.ComputeDataHash(m.issues),
			refNow,
			m.historyLoadDataGeneration,
			m.historyLoadRequestGeneration,
		)
	} else {
		// Correlation reads only current ID/title/status; lifecycle and assignee
		// evidence come from Git. Copy these immutable string values into an owned
		// slice before the command can run alongside later row edits or sorting.
		beads := make([]correlation.BeadInfo, len(m.issues))
		for i := range m.issues {
			beads[i] = correlation.BeadInfo{
				ID:     m.issues[i].ID,
				Title:  m.issues[i].Title,
				Status: string(m.issues[i].Status),
			}
		}
		var candCopy map[string]bool
		if m.candidateIDs != nil {
			candCopy = make(map[string]bool, len(m.candidateIDs))
			for id, ok := range m.candidateIDs {
				if ok {
					candCopy[id] = true
				}
			}
		}
		if m.historyLoadCommand != nil {
			cmd = m.historyLoadCommand(
				ctx,
				beads,
				m.beadsPath,
				m.historyLoadDataGeneration,
				m.historyLoadRequestGeneration,
			)
		} else {
			cmd = loadHistoryForWorkDirAtRevisionCmd(
				ctx,
				beads,
				m.beadsPath,
				m.workDir,
				m.asOfRevision,
				m.analysisReferenceTime().UTC(),
				candCopy,
				m.historyLoadDataGeneration,
				m.historyLoadRequestGeneration,
			)
		}
	}
	if cmd == nil {
		m.cancelHistoryLoad()
		m.historyLoading = false
		m.historyLoadDataGeneration = 0
	}
	return cmd
}

func (m *Model) hasWorkspaceOrigins() bool {
	for i := range m.issues {
		if orig := m.issues[i].Origin; orig != nil && (strings.TrimSpace(orig.WorkingDirectory) != "" || canDeriveWorkspaceFromTrackerOrigin(orig)) {
			return true
		}
	}
	return false
}

func (m *Model) scopeHistoryReportForActiveRepos(report *correlation.HistoryReport) *correlation.HistoryReport {
	if report == nil || !m.workspaceMode || m.activeRepos == nil {
		return report
	}
	filteredHistories := make(map[string]correlation.BeadHistory, len(report.Histories))
	for id, hist := range report.Histories {
		rk := ""
		if m.historyBeadRepoKeys != nil {
			rk = m.historyBeadRepoKeys[id]
		}
		if rk == "" {
			if iss, ok := m.issueMap[id]; ok && iss != nil {
				rk = issueRepoKey(*iss)
			} else {
				rk = issueRepoKey(model.Issue{ID: id})
			}
		}
		if rk != "" && !m.activeRepos[rk] {
			continue
		}
		filteredHistories[id] = hist
	}
	scoped := *report
	scoped.Histories = filteredHistories
	scoped.CommitIndex = correlation.BuildCommitIndex(filteredHistories)
	scoped.Stats = recomputeUIHistoryStats(filteredHistories, report.Stats.Strategies, report.Stats.FeedbackApplied)
	return &scoped
}

func (m *Model) cancelHistoryLoad() {
	if m == nil || m.historyLoadCancel == nil {
		return
	}
	m.historyLoadCancel()
	m.historyLoadCancel = nil
}

func (m *Model) quitCommand() tea.Cmd {
	m.quitting = true
	m.cancelOwnedAnalysis()
	m.cancelHistoryLoad()
	m.cancelCausalityLoad()
	m.cancelPhase2Preparation()
	m.cancelCassLookup()
	if m.editorCancel != nil {
		m.editorCancel()
	}
	if m.sourceReloadCancel != nil {
		m.sourceReloadCancel()
	}
	if m.bdRefreshCancel != nil {
		m.bdRefreshCancel()
	}
	return tea.Quit
}

// SetAsOfRevision bounds TUI history correlation (LoadHistoryCmd) to a specific
// Git revision (for example when launched with --as-of).
func (m *Model) SetAsOfRevision(rev string) {
	if m == nil {
		return
	}
	trimmed := strings.TrimSpace(rev)
	if m.asOfRevision == trimmed {
		return
	}
	m.asOfRevision = trimmed
	m.cancelHistoryLoad()
	m.cancelCausalityLoad()
	m.historyLoading = len(m.issues) > 0
	m.historyLoadFailed = false
	m.historyLoadDataGeneration = 0
	m.historyReportDataGeneration = 0
	m.historyFullReport = nil
	m.historyCommitRepoDirs = nil
	m.historyFullOrphans = nil
	m.historyOrphanRatio = 0
	m.historyOrphanRepoKeys = nil
	m.historyOrphanRootStats = nil
	m.historyView.SetReport(nil)
	m.historyView.SetOrphans(nil, 0)
	if m.analysis != nil && m.analyzer != nil {
		m.alerts, m.alertsSkippedChecks, m.alertsCritical, m.alertsWarning, m.alertsInfo = computeAlertsDetailedWithOptions(m.issues, m.analysis, m.analyzer, m.alertOptions())
		m.recomputeVisibleAlertCounts()
	}
}

// SetSprints replaces the in-memory sprint list (for example from --as-of
// historical snapshots or --workspace multi-repo aggregation), selects the
// active sprint at m.analysisReferenceTime(), and refreshes Sprint View.
func (m *Model) SetSprints(sprints []model.Sprint) {
	if m == nil {
		return
	}
	m.sprintsLoadedFromDisk = false
	m.sprintScroll = 0
	m.sprintBeadCursor = 0
	if len(sprints) == 0 {
		m.sprints = nil
		m.selectedSprint = nil
		m.sprintViewText = ""
	} else {
		cloned := make([]model.Sprint, len(sprints))
		for i := range sprints {
			cloned[i] = sprints[i]
			if len(sprints[i].BeadIDs) > 0 {
				cloned[i].BeadIDs = append([]string(nil), sprints[i].BeadIDs...)
			}
		}
		m.sprints = cloned
		idx := activeSprintIndex(m.sprints, m.analysisReferenceTime())
		m.selectedSprint = &m.sprints[idx]
	}
	if m.isSprintView || m.effectiveUnderlyingFocus() == focusSprint || m.selectedSprint != nil {
		m.sprintViewText = m.renderSprintDashboard()
	}
}

// NewModel creates a new Model from the given issues
// beadsPath is the path to the beads.jsonl file for live reload support
// An optional scope retains dependency authority and selected work separately.
func NewModel(issues []model.Issue, activeRecipe *recipe.Recipe, beadsPath string, scope ...ReadinessScope) *Model {
	var authority *model.ReadinessIndex
	authorityIncomplete := false
	sourceDegraded := false
	isExplicitDB := strings.TrimSpace(env.BeadsDB.Get()) != ""
	if len(scope) > 0 {
		authority = scope[0].Authority
		sourceDegraded = scope[0].SourceDegraded
		authorityIncomplete = scope[0].AuthorityIncomplete || sourceDegraded
		if scope[0].ExplicitDB {
			isExplicitDB = true
		}
	}
	if authority == nil {
		authority = newTUIReadinessIndex(issues)
	} else {
		authority = applyTUINotReadyLabels(authority)
	}
	authorityHash := analysis.ComputeDataHash(issues)
	issues = issuesWithoutTombstones(issues)
	// Graph Analysis - Phase 1 is instant, Phase 2 runs in background
	analyzer := analysis.NewAnalyzer(issues)
	var candidateIDs map[string]bool
	var scopeLabelFilter, scopeRepoFilter, scopeGraphRoot, scopeRecipeFilter string
	var referenceNow time.Time
	forceFullAnalysis := false
	if activeRecipe != nil {
		scopeRecipeFilter = strings.TrimSpace(activeRecipe.Name)
	}
	if len(scope) > 0 {
		if scope[0].CandidateIDs != nil {
			candidateIDs = make(map[string]bool, len(scope[0].CandidateIDs))
			for id, selected := range scope[0].CandidateIDs {
				candidateIDs[id] = selected
			}
		}
		scopeLabelFilter = strings.TrimSpace(scope[0].LabelFilter)
		scopeRepoFilter = strings.TrimSpace(scope[0].RepoFilter)
		scopeGraphRoot = strings.TrimSpace(scope[0].GraphRoot)
		forceFullAnalysis = scope[0].ForceFullAnalysis
		if !scope[0].ReferenceNow.IsZero() {
			referenceNow = scope[0].ReferenceNow
			analyzer.SetNow(referenceNow)
		}
	}
	analyzer.SetReadinessScope(authority, candidateIDs)
	// bv-90: accept/ignore feedback tunes the factor weights the priority
	// hints and actionable view rank with, exactly as --robot-triage does.
	initialWeights, initialFeedbackSummary := loadFeedbackForBeadsPath(beadsPath)
	if initialWeights != nil {
		analyzer.SetWeights(*initialWeights)
	}
	analysisCtx, analysisCancel := context.WithCancel(context.Background())
	var graphStats *analysis.GraphStats
	if forceFullAnalysis {
		fullCfg := analysis.FullAnalysisConfig()
		analyzer.SetConfig(&fullCfg)
		graphStats = analyzer.AnalyzeAsyncWithConfig(analysisCtx, fullCfg)
	} else {
		graphStats = analyzer.AnalyzeAsync(analysisCtx)
	}

	// Sort issues
	if activeRecipe != nil && activeRecipe.Sort.Field != "" {
		recipe.SortIssues(issues, buildTUIRecipeMetrics(issues, analyzer, graphStats, nil, activeRecipe, referenceNow), activeRecipe)
	} else {
		// Default Sort: Open first, then by Priority (ascending), then by date (newest first)
		sort.Slice(issues, func(i, j int) bool {
			iClosed := isClosedLikeStatus(issues[i].Status)
			jClosed := isClosedLikeStatus(issues[j].Status)
			if iClosed != jClosed {
				return !iClosed // Open issues first
			}
			if issues[i].Priority != issues[j].Priority {
				return issues[i].Priority < issues[j].Priority // Lower priority number = higher priority
			}
			if !issues[i].CreatedAt.Equal(issues[j].CreatedAt) {
				return issues[i].CreatedAt.After(issues[j].CreatedAt) // Newer first
			}
			return issues[i].ID < issues[j].ID
		})
	}

	// Build lookup map
	issueMap := make(map[string]*model.Issue, len(issues))

	// Build list items - scores may be 0 until Phase 2 completes
	items := make([]list.Item, len(issues))
	for i := range issues {
		issueMap[issues[i].ID] = &issues[i]

		items[i] = IssueItem{
			Issue:      issues[i],
			GraphScore: graphStats.GetPageRankScore(issues[i].ID),
			Impact:     graphStats.GetCriticalPathScore(issues[i].ID),
			RepoPrefix: issueRepoKey(issues[i]),
		}
	}

	// Compute stats
	cOpen, cReady, cBlocked, cClosed := 0, 0, 0, 0
	readiness := analyzer.Readiness()
	readyNow := analyzer.Now()
	for i := range issues {
		issue := &issues[i]
		if candidateIDs != nil && !candidateIDs[issue.ID] {
			continue
		}
		if isClosedLikeStatus(issue.Status) {
			cClosed++
			continue
		}

		cOpen++
		if issue.Status == model.StatusBlocked {
			cBlocked++
		}
		if analyzer.IsCandidate(issue.ID) && readiness.Ready(issue.ID, readyNow) {
			cReady++
		}
	}

	// Theme
	theme := DefaultTheme(lipgloss.NewRenderer(os.Stdout))

	// Default dimensions for immediate ready state (updated when WindowSizeMsg arrives)
	// This eliminates the "Initializing..." phase entirely, fixing slow startup issues
	// in tmux, SSH, and slow terminal emulators where the terminal may delay sending size.
	const defaultWidth = 120
	const defaultHeight = 40

	// List setup - initialize with default dimensions so UI is immediately usable
	delegate := IssueDelegate{Theme: theme, WorkspaceMode: false, ReferenceNow: referenceNow}
	l := list.New(items, delegate, defaultWidth, defaultHeight-3)
	l.Title = ""
	l.SetShowTitle(false)
	l.SetShowHelp(false)
	l.SetShowStatusBar(false)
	l.SetShowPagination(false)
	l.SetFilteringEnabled(true)
	l.DisableQuitKeybindings()
	// Clear all default styles that might add extra lines
	l.Styles.Title = lipgloss.NewStyle()
	l.Styles.TitleBar = lipgloss.NewStyle()
	l.Styles.FilterPrompt = lipgloss.NewStyle().Foreground(theme.Primary)
	l.Styles.FilterCursor = lipgloss.NewStyle().Foreground(theme.Primary)
	l.Styles.StatusBar = lipgloss.NewStyle()
	l.Styles.StatusEmpty = lipgloss.NewStyle()
	l.Styles.StatusBarActiveFilter = lipgloss.NewStyle()
	l.Styles.StatusBarFilterCount = lipgloss.NewStyle()
	l.Styles.NoItems = lipgloss.NewStyle()
	l.Styles.PaginationStyle = lipgloss.NewStyle()
	l.Styles.HelpStyle = lipgloss.NewStyle()

	// Theme-aware markdown renderer
	renderer := NewMarkdownRendererWithTheme(80, theme)

	// Initialize viewport with default dimensions
	vp := viewport.New(defaultWidth, defaultHeight-2)

	// Initialize sub-components
	board := NewBoardModel(issues, theme)
	board.SetReadiness(readiness)
	board.SetReferenceTime(analyzer.Now())
	board.SetFullIssues(issues)
	labelDashboard := NewLabelDashboardModel(theme)
	labelDashboard.SetSize(defaultWidth, defaultHeight-1)
	velocityComparison := NewVelocityComparisonModel(theme)                                                             // bv-125
	keyRegistry := NewKeyRegistry()                                                                                     // bv-xl6g: create early for sidebar
	shortcutsSidebar := NewShortcutsSidebar(theme)                                                                      // bv-3qi5
	shortcutsSidebar.SetKeyRegistry(keyRegistry)                                                                        // bv-xl6g: auto-generate help
	ins := generateTUIInsights(analyzer, graphStats, issues, len(issues), recipeExplicitlyIncludesClosed(activeRecipe)) // allow UI to show as many as fit
	insightsPanel := NewInsightsModel(ins, issueMap, theme)
	insightsPanel.SetReadiness(readiness)
	insightsPanel.SetSize(defaultWidth, defaultHeight-1)
	graphView := NewGraphModel(issues, &ins, theme)
	graphView.SetAnalyzer(analyzer, analyzer.Now)

	// Priority hints are generated asynchronously when Phase 2 completes
	// This avoids blocking startup on expensive graph analysis
	priorityHints := make(map[string]*analysis.PriorityRecommendation)

	// Compute triage insights (bv-151) - reuse existing analyzer/stats (bv-runn.12)
	triageResult := analysis.ComputeTriageFromAnalyzer(analyzer, graphStats, issues, tuiTriageOptions(nil), analyzer.Now())
	triageScores, triageReasons, quickWinSet, blockerSet, unblocksMap := extractTriageMaps(triageResult)

	// Update items with triage data
	for i := range items {
		if issueItem, ok := items[i].(IssueItem); ok {
			issueItem.TriageScore = triageScores[issueItem.Issue.ID]
			if reasons, exists := triageReasons[issueItem.Issue.ID]; exists {
				issueItem.TriageReason = reasons.Primary
				issueItem.TriageReasons = reasons.All
			}
			issueItem.IsQuickWin = quickWinSet[issueItem.Issue.ID]
			issueItem.IsBlocker = blockerSet[issueItem.Issue.ID]
			issueItem.UnblocksCount = len(unblocksMap[issueItem.Issue.ID])
			items[i] = issueItem
		}
	}

	workDir := cass.WorkspaceFromBeadsPath(beadsPath)

	// Initialize recipe loader (project-scoped when workDir is known)
	var recipeLoaderOpts []recipe.LoaderOption
	if workDir != "" {
		recipeLoaderOpts = append(recipeLoaderOpts, recipe.WithProjectDir(workDir))
	}
	recipeLoader := recipe.NewLoader(recipeLoaderOpts...)
	_ = recipeLoader.Load() // Load recipes (errors are non-fatal, warnings surfaced below)
	recipeWarnings := recipeLoader.Warnings()
	recipePicker := NewRecipePickerModel(recipeLoader.List(), theme)

	// Initialize label picker (bv-126)
	labelPickerIssues := issues
	if candidateIDs != nil {
		labelPickerIssues = make([]model.Issue, 0, len(issues))
		for _, iss := range issues {
			if candidateIDs[iss.ID] {
				labelPickerIssues = append(labelPickerIssues, iss)
			}
		}
	}
	labelExtraction := analysis.ExtractLabels(labelPickerIssues)
	labelCounts := extractLabelCounts(labelExtraction.Stats)
	labelPicker := NewLabelPickerModel(labelExtraction.Labels, labelCounts, theme)

	// Initialize time-travel input
	ti := textinput.New()
	ti.Placeholder = "HEAD~5, main, v1.0.0, 2024-01-01..."
	ti.CharLimit = 100
	ti.Width = 40
	ti.Prompt = "⏱️  Revision: "
	ti.PromptStyle = lipgloss.NewStyle().Foreground(theme.Primary).Bold(true)
	ti.TextStyle = lipgloss.NewStyle().Foreground(theme.Base.GetForeground())

	// Initialize file watcher for live reload
	var fileWatcher *watcher.Watcher
	var watcherErr error
	var backgroundWorker *BackgroundWorker
	var backgroundModeErr error
	backgroundModeRequested := false
	if v := strings.TrimSpace(env.BackgroundMode.Get()); v != "" {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			backgroundModeRequested = true
		case "0", "false", "no", "off":
			backgroundModeRequested = false
		}
	}

	isGitRefSource := isHistoricalGitBeadsPath(beadsPath)
	asOfRevision := ""
	if isGitRefSource {
		asOfRevision = gitRevisionFromBeadsPath(beadsPath)
	}

	if beadsPath != "" && !isGitRefSource && backgroundModeRequested {
		bw, err := NewBackgroundWorker(WorkerConfig{
			BeadsPath:         beadsPath,
			ProjectDir:        workDir,
			SourceDegraded:    sourceDegraded,
			SkipSourceDiff:    isExplicitDB,
			ForceFullAnalysis: forceFullAnalysis,
			DebounceDelay:     200 * time.Millisecond,
		})
		if err != nil {
			backgroundModeErr = err
		} else {
			bw.SetRecipe(activeRecipe)
			backgroundWorker = bw
		}
	}

	if beadsPath != "" && !isGitRefSource && backgroundWorker == nil {
		w, err := watcher.NewWatcher(beadsPath,
			watcher.WithDebounceDuration(200*time.Millisecond),
		)
		if err != nil {
			watcherErr = err
		} else if err := w.Start(); err != nil {
			watcherErr = err
		} else {
			fileWatcher = w
		}
	}

	// Initialize instance lock for multi-instance coordination (bv-vrvn)
	var instLock *instance.Lock
	if beadsPath != "" && !isGitRefSource {
		beadsDir := filepath.Dir(beadsPath)
		lock, err := instance.NewLock(beadsDir)
		if err == nil {
			instLock = lock
		}
		// Lock creation failure is non-fatal - we just won't have coordination
	}

	// Semantic search (bv-9gf.3): initialized lazily on first toggle.
	semanticSearch := NewSemanticSearch()
	semanticIDs := make([]string, 0, len(items))
	semanticDocs := make(map[string]string, len(items))
	for _, it := range items {
		if issueItem, ok := it.(IssueItem); ok {
			id := issueItem.Issue.ID
			semanticIDs = append(semanticIDs, id)
			semanticDocs[id] = search.IssueDocument(issueItem.Issue)
		}
	}
	semanticSearch.SetDocuments(semanticIDs, semanticDocs)
	semanticSearch.SetReferenceTime(analyzer.Now())
	semanticHybridEnabled := false
	semanticHybridPreset := search.PresetDefault
	var semanticHybridCustomWeights search.Weights
	semanticHybridHasCustomWeights := false
	if searchCfg, err := search.SearchConfigFromEnv(); err == nil {
		semanticHybridEnabled = searchCfg.Mode == search.SearchModeHybrid
		semanticHybridPreset = searchCfg.Preset
		if searchCfg.HasWeights {
			semanticHybridHasCustomWeights = true
			semanticHybridCustomWeights = searchCfg.Weights
			if !searchCfg.HasPreset {
				semanticHybridPreset = search.PresetName("custom")
			}
			semanticSearch.SetHybridConfigWithWeights(semanticHybridEnabled, semanticHybridPreset, searchCfg.Weights)
		} else if semanticHybridEnabled || semanticHybridPreset != search.PresetDefault {
			semanticSearch.SetHybridConfig(semanticHybridEnabled, semanticHybridPreset)
		}
	}
	semanticSearchEnabled := semanticHybridEnabled
	if semanticSearchEnabled {
		l.Filter = semanticSearch.Filter
	}

	// Build initial status message if watcher failed
	var initialStatus string
	var initialStatusErr bool
	if backgroundWorker != nil {
		initialStatus = "Background mode enabled"
		initialStatusErr = false
	} else if backgroundModeRequested && backgroundModeErr != nil {
		initialStatus = fmt.Sprintf("Background mode unavailable: %v (using sync reload)", backgroundModeErr)
		initialStatusErr = true
	} else if watcherErr != nil {
		initialStatus = fmt.Sprintf("Live reload unavailable: %v", watcherErr)
		initialStatusErr = true
	} else if len(recipeWarnings) > 0 {
		initialStatus = fmt.Sprintf("⚠️ Recipe config warning: %s", recipeWarnings[0])
		initialStatusErr = true
	}

	// Precompute drift/health alerts (bv-168)
	var initAlertScope *baseline.BaselineScope
	if scopeLabelFilter != "" || scopeRepoFilter != "" || scopeGraphRoot != "" || (activeRecipe != nil && strings.TrimSpace(activeRecipe.Name) != "") {
		recipeName := ""
		if activeRecipe != nil {
			recipeName = strings.TrimSpace(activeRecipe.Name)
		}
		initAlertScope = &baseline.BaselineScope{
			Label:     strings.TrimSpace(scopeLabelFilter),
			Repo:      strings.TrimSpace(scopeRepoFilter),
			GraphRoot: strings.TrimSpace(scopeGraphRoot),
			Recipe:    recipeName,
		}
	}
	alerts, alertsSkippedChecks, alertsCritical, alertsWarning, alertsInfo := computeAlertsDetailedWithOptions(issues, graphStats, analyzer, alertComputeOptions{
		ProjectDir:     workDir,
		BeadsPath:      beadsPath,
		CandidateIDs:   candidateIDs,
		Scope:          initAlertScope,
		SkipSourceDiff: asOfRevision != "" || isGitRefSource || isExplicitDB,
	})

	// Load sprints and sprint at-risk thresholds from project config (bv-161, bv-apal.28)
	var sprints []model.Sprint
	sprintsLoadedFromDisk := false
	if beadsPath != "" && !isGitRefSource {
		sprintsPath := filepath.Join(filepath.Dir(beadsPath), loader.SprintsFileName)
		if _, statErr := os.Stat(sprintsPath); statErr == nil {
			if loaded, err := loader.LoadSprintsFromFile(sprintsPath); err == nil {
				sprints = loaded
				sprintsLoadedFromDisk = true
			}
		}
	}
	sprintAtRiskThresholds := analysis.DefaultAtRiskThresholds()
	if driftCfg, err := drift.LoadConfig(workDir); err == nil && driftCfg != nil {
		sprintAtRiskThresholds = driftCfg.AtRiskThresholds()
	}

	// Tree view state should persist alongside the beads directory (e.g. BEADS_DIR overrides).
	// When beadsPath is empty (e.g. historical --as-of mode), mark the tree read-only so it
	// never writes .beads/tree-state.json into the working directory.
	treeModel := NewTreeModel(theme)
	if beadsPath != "" && !isGitRefSource {
		treeModel.SetBeadsDir(filepath.Dir(beadsPath))
	} else {
		treeModel.SetReadOnly(true)
	}

	historyView := NewHistoryModel(nil, theme) // Initialize with empty report for safe search access
	if !referenceNow.IsZero() {
		historyView.SetReferenceTime(referenceNow)
	}

	m := Model{
		issues:                         issues,
		issueMap:                       issueMap,
		analyzer:                       analyzer,
		candidateIDs:                   candidateIDs,
		scopeLabelFilter:               scopeLabelFilter,
		scopeRepoFilter:                scopeRepoFilter,
		scopeGraphRoot:                 scopeGraphRoot,
		scopeRecipeFilter:              scopeRecipeFilter,
		forceFullAnalysis:              forceFullAnalysis,
		authorityHash:                  authorityHash,
		referenceNow:                   referenceNow,
		asOfRevision:                   asOfRevision,
		authorityIncomplete:            authorityIncomplete,
		sourceDegraded:                 sourceDegraded,
		isExplicitDB:                   isExplicitDB,
		analysis:                       graphStats,
		ownedAnalysis:                  graphStats,
		analysisCancel:                 analysisCancel,
		beadsPath:                      beadsPath,
		watcher:                        fileWatcher,
		snapshotInitPending:            backgroundWorker != nil,
		instanceLock:                   instLock,
		list:                           l,
		listItemsBuffer:                items,
		listDataGeneration:             1,
		listQueryGeneration:            1,
		viewport:                       vp,
		renderer:                       renderer,
		board:                          board,
		labelDashboard:                 labelDashboard,
		attentionView:                  NewAttentionModel(theme),
		velocityComparison:             velocityComparison,
		shortcutsSidebar:               shortcutsSidebar,
		graphView:                      graphView,
		tree:                           treeModel,
		insightsPanel:                  insightsPanel,
		historyView:                    historyView,
		theme:                          theme,
		keyRegistry:                    keyRegistry,
		currentFilter:                  "all",
		semanticSearch:                 semanticSearch,
		semanticSearchEnabled:          semanticSearchEnabled,
		semanticIndexSaver:             saveSemanticIndex,
		semanticDataGeneration:         1,
		semanticQueryGeneration:        1,
		semanticHybridEnabled:          semanticHybridEnabled,
		semanticHybridPreset:           semanticHybridPreset,
		semanticHybridCustomWeights:    semanticHybridCustomWeights,
		semanticHybridHasCustomWeights: semanticHybridHasCustomWeights,
		semanticHybridBuilding:         false,
		semanticHybridReady:            false,
		lastSearchTerm:                 "",
		focused:                        focusList,
		splitPaneRatio:                 0.4, // Default: list pane gets 40% of width
		// Initialize as ready with default dimensions to eliminate "Initializing..." phase
		ready:               true,
		width:               defaultWidth,
		height:              defaultHeight,
		countOpen:           cOpen,
		countReady:          cReady,
		countBlocked:        cBlocked,
		countClosed:         cClosed,
		priorityHints:       priorityHints,
		showPriorityHints:   false, // Off by default, toggle with 'p'
		triageScores:        triageScores,
		feedbackSummary:     initialFeedbackSummary,
		triageReasons:       triageReasons,
		unblocksMap:         unblocksMap,
		quickWinSet:         quickWinSet,
		blockerSet:          blockerSet,
		recipeLoader:        recipeLoader,
		recipePicker:        recipePicker,
		activeRecipe:        activeRecipe,
		labelPicker:         labelPicker,
		labelDrilldownCache: make(map[string][]model.Issue),
		timeTravelInput:     ti,
		statusMsg:           initialStatus,
		statusIsError:       initialStatusErr,
		historyLoading:      len(issues) > 0, // Will be loaded in Init()
		// Alerts panel (bv-168)
		alerts:              alerts,
		alertsSkippedChecks: alertsSkippedChecks,
		alertsCritical:      alertsCritical,
		alertsWarning:       alertsWarning,
		alertsInfo:          alertsInfo,
		dismissedAlerts:     make(map[string]bool),
		// Sprint view (bv-161, bv-apal.28)
		sprints:                sprints,
		sprintsLoadedFromDisk:  sprintsLoadedFromDisk,
		sprintAtRiskThresholds: sprintAtRiskThresholds,
		internalWatchedPath:    new(atomic.Pointer[string]),
		// AGENTS.md integration (bv-i8dk) - workDir derived from beadsPath
		workDir: workDir,
		// Tutorial integration (bv-8y31)
		tutorialModel:             NewTutorialModel(theme),
		capsLockTracker:           NewCapsLockTracker(),
		tutorialKeyBindings:       DefaultTutorialKeyBindings(),
		tutorialKeyBindingsLoaded: true,
	}

	m.installBackgroundWorker(backgroundWorker)
	m.syncInternalWatchedPath()
	m.registerKeyBindings()
	m.attachHistoryCassLookup()
	m.recomputeVisibleAlertCounts()
	if activeRecipe != nil {
		m.setActiveRecipe(activeRecipe)
		m.applyRecipe(activeRecipe)
	}
	return &m
}

// SetWorkDir sets or overrides the project root directory (e.g. when running
// from a subdirectory, with BEADS_DIR outside the repo, or in read-only
// historical --as-of mode where beadsPath is empty).
func (m *Model) SetWorkDir(dir string) {
	if m == nil {
		return
	}
	nextDir := strings.TrimSpace(dir)
	dirChanged := nextDir != m.workDir
	m.workDir = nextDir
	if dirChanged {
		m.cancelCassLookup()
		m.cassCorrelator = nil
		m.historyView.ClearSessionCache()
	}
	var loaderOpts []recipe.LoaderOption
	if m.workDir != "" {
		loaderOpts = append(loaderOpts, recipe.WithProjectDir(m.workDir))
	}
	recipeLoader := recipe.NewLoader(loaderOpts...)
	_ = recipeLoader.Load()
	m.recipeLoader = recipeLoader
	m.recipePicker = NewRecipePickerModel(recipeLoader.List(), m.theme)
	m.recipePicker.SetSize(m.width, max(1, m.height-1))
	if m.backgroundWorker != nil {
		m.backgroundWorker.SetProjectDir(m.workDir)
	}
	if warnings := recipeLoader.Warnings(); len(warnings) > 0 && m.statusMsg == "" {
		m.statusMsg = fmt.Sprintf("⚠️ Recipe config warning: %s", warnings[0])
		m.statusIsError = true
	}
	if m.workDir != "" {
		if driftCfg, err := drift.LoadConfig(m.workDir); err == nil && driftCfg != nil {
			m.sprintAtRiskThresholds = driftCfg.AtRiskThresholds()
		}
		m.alerts, m.alertsSkippedChecks, m.alertsCritical, m.alertsWarning, m.alertsInfo = computeAlertsDetailedWithOptions(m.issues, m.analysis, m.analyzer, m.alertOptions())
		m.recomputeVisibleAlertCounts()
	}
}

// SetSearchConfig applies CLI/resolved search mode, preset, and custom weights
// directly to the interactive TUI search subsystem.
func (m *Model) SetSearchConfig(cfg search.SearchConfig) {
	if m == nil {
		return
	}
	preset := cfg.Preset
	if cfg.HasWeights && !cfg.HasPreset && (preset == "" || preset == search.PresetDefault) {
		preset = search.PresetName("custom")
	} else if preset == "" {
		preset = search.PresetDefault
	}
	hybrid := cfg.Mode == search.SearchModeHybrid
	m.semanticHybridEnabled = hybrid
	m.semanticHybridPreset = preset
	m.semanticHybridHasCustomWeights = cfg.HasWeights
	if cfg.HasWeights {
		m.semanticHybridCustomWeights = cfg.Weights
	} else {
		m.semanticHybridCustomWeights = search.Weights{}
	}
	if m.semanticSearch != nil {
		m.semanticSearch.SetReferenceTime(m.analysisReferenceTime())
		m.syncSemanticHybridConfig(hybrid)
	}
	if hybrid {
		m.semanticSearchEnabled = m.semanticSearch != nil
		if m.semanticSearch != nil {
			m.list.Filter = m.semanticSearch.Filter
		}
	} else if cfg.Mode == search.SearchModeText {
		m.semanticSearchEnabled = false
		m.list.Filter = list.DefaultFilter
		m.semanticHybridBuilding = false
		m.semanticHybridBuildData = 0
		m.semanticHybridBuildGen++
	}
	m.invalidateSemanticFilter()
	m.clearSemanticScores()
	m.updateListDelegate()
}

// refreshScopedTriageData replaces worker rankings computed without the UI's
// selected IDs. Context nodes still contribute graph metrics, but cannot be
// promoted to recommended work after a reload.
func (m *Model) refreshScopedTriageData() {
	triage := analysis.ComputeTriageFromAnalyzer(m.analyzer, m.analysis, m.issues, tuiTriageOptions(nil), m.analysisReferenceTime())
	m.triageScores, m.triageReasons, m.quickWinSet, m.blockerSet, m.unblocksMap = extractTriageMaps(triage)
	if !m.workspaceMode || m.activeRepos == nil {
		m.insightsPanel.SetTopPicks(triage.QuickRef.TopPicks)
		dataHash := fmt.Sprintf("v%s@%s#%d", triage.Meta.Version, triage.Meta.GeneratedAt.Format("15:04:05"), triage.Meta.IssueCount)
		m.insightsPanel.SetRecommendations(triage.Recommendations, dataHash)
	}
}

func (m *Model) computeGlobalCapacitySummary(scoped []model.Issue, scopedStats *analysis.GraphStats) *GlobalCapacitySummary {
	if len(scoped) == 0 {
		return nil
	}
	openIssues := make([]model.Issue, 0, len(scoped))
	for _, iss := range scoped {
		if m.candidateIDs != nil && !m.candidateIDs[iss.ID] {
			continue
		}
		if isClosedLikeStatus(iss.Status) || iss.IsTemplate || iss.Pinned || iss.Status == model.StatusPinned || iss.Ephemeral {
			continue
		}
		openIssues = append(openIssues, iss)
	}
	if len(openIssues) == 0 {
		return nil
	}
	stats := m.analysis
	velocityIssues := m.issues
	if len(velocityIssues) == 0 {
		velocityIssues = scoped
	}
	if scopedStats != nil && m.workspaceMode && m.activeRepos != nil {
		stats = scopedStats
		velocityIssues = scoped
	}
	if stats == nil {
		return nil
	}
	now := m.analysisReferenceTime().UTC()
	g1 := analysis.ComputeGrahamBounds(openIssues, velocityIssues, stats, 1, now)
	if g1.TotalMinutes <= 0 {
		return nil
	}
	g2 := analysis.ComputeGrahamBounds(openIssues, velocityIssues, stats, 2, now)
	g4 := analysis.ComputeGrahamBounds(openIssues, velocityIssues, stats, 4, now)
	parMin := max(0, g1.TotalMinutes-g1.CriticalPathMinutes)
	return &GlobalCapacitySummary{
		OpenCount:           len(openIssues),
		TotalMinutes:        g1.TotalMinutes,
		CriticalPathMinutes: g1.CriticalPathMinutes,
		ParallelizablePct:   float64(parMin) / float64(g1.TotalMinutes) * 100.0,
		Days1Agent:          g1.GrahamMinDays,
		Days2Min:            g2.GrahamMinDays,
		Days2Max:            g2.GrahamMaxDays,
		Days4Min:            g4.GrahamMinDays,
		Days4Max:            g4.GrahamMaxDays,
	}
}

// recordCorrelationFeedback persists interactive confirm ("+"), reject ("-"),
// or ignore ("x") correlation feedback for the currently selected (commit, bead)
// pair in the History view and triggers a cursor-preserving history reload (W28-1).
func (m *Model) recordCorrelationFeedback(action string) tea.Cmd {
	if m.timeTravelMode || strings.TrimSpace(m.asOfRevision) != "" || isHistoricalGitBeadsPath(m.beadsPath) {
		m.statusMsg = "Correlation feedback disabled in time-travel / historical snapshot mode"
		m.statusIsError = false
		return nil
	}
	if savedConfigDisabled() {
		m.statusMsg = "Correlation feedback persistence disabled (BV_NO_SAVED_CONFIG)"
		m.statusIsError = false
		return nil
	}
	if !m.workspaceMode && m.isExplicitDB && filepath.Base(filepath.Dir(m.beadsPath)) != ".beads" {
		m.statusMsg = "Correlation feedback disabled for standalone --db outside a .beads directory"
		m.statusIsError = false
		return nil
	}

	var sha, shortSHA, beadID string
	var origConf float64
	if m.historyView.IsOrphansMode() {
		if orph := m.historyView.SelectedOrphan(); orph != nil {
			sha = strings.TrimSpace(orph.SHA)
			shortSHA = strings.TrimSpace(orph.ShortSHA)
		}
		if pb := m.historyView.SelectedOrphanProbableBead(); pb != nil {
			beadID = strings.TrimSpace(pb.BeadID)
			origConf = float64(pb.Confidence) / 100.0
		}
	} else if m.historyView.IsGitMode() {
		if commit := m.historyView.SelectedGitCommit(); commit != nil {
			sha = strings.TrimSpace(commit.SHA)
			shortSHA = strings.TrimSpace(commit.ShortSHA)
		}
		beadID = strings.TrimSpace(m.historyView.SelectedRelatedBeadID())
		if sha != "" && beadID != "" && m.historyView.report != nil {
			if hist, ok := m.historyView.report.Histories[beadID]; ok {
				for _, c := range hist.Commits {
					if strings.EqualFold(c.SHA, sha) {
						origConf = c.Confidence
						break
					}
				}
			}
		}
	} else {
		if commit := m.historyView.SelectedCommit(); commit != nil {
			sha = strings.TrimSpace(commit.SHA)
			shortSHA = strings.TrimSpace(commit.ShortSHA)
			origConf = commit.Confidence
		}
		beadID = strings.TrimSpace(m.historyView.SelectedBeadID())
	}
	if sha == "" || beadID == "" {
		m.statusMsg = "❌ Select a commit and bead pair to record feedback"
		m.statusIsError = true
		return nil
	}
	if shortSHA == "" {
		if len(sha) > 7 {
			shortSHA = sha[:7]
		} else {
			shortSHA = sha
		}
	}

	feedbackDir, localBeadID := m.resolveCorrelationFeedbackTarget(beadID)
	if feedbackDir == "" || localBeadID == "" {
		m.statusMsg = "❌ Correlation feedback unavailable: cannot locate target .beads directory"
		m.statusIsError = true
		return nil
	}

	fs := correlation.NewFeedbackStore(feedbackDir)
	if err := fs.Load(); err != nil {
		debug.Log("history: feedback load before write: %v", err)
	}
	var (
		label   string
		saveErr error
	)
	switch action {
	case "confirm":
		saveErr = fs.Confirm(sha, localBeadID, "tui", origConf, "confirmed in TUI")
		label = fmt.Sprintf("✓ Confirmed correlation %s ↔ %s", shortSHA, beadID)
	case "reject":
		saveErr = fs.Reject(sha, localBeadID, "tui", origConf, "rejected in TUI")
		label = fmt.Sprintf("✕ Rejected correlation %s ↔ %s", shortSHA, beadID)
	case "ignore":
		saveErr = fs.Ignore(sha, localBeadID, "tui", origConf, "ignored in TUI")
		label = fmt.Sprintf("⊘ Ignored correlation %s ↔ %s", shortSHA, beadID)
	default:
		return nil
	}
	if saveErr != nil {
		m.statusMsg = fmt.Sprintf("❌ Failed to save correlation feedback: %v", saveErr)
		m.statusIsError = true
		return nil
	}
	m.statusMsg = label
	m.statusIsError = false
	return m.startHistoryLoadForce(true)
}

func (m *Model) resolveCorrelationFeedbackTarget(beadID string) (feedbackDir string, localBeadID string) {
	localBeadID = beadID
	canonPath := func(raw string) string {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return ""
		}
		clean := filepath.Clean(trimmed)
		if abs, err := filepath.Abs(clean); err == nil {
			clean = filepath.Clean(abs)
		}
		if eval, evalErr := filepath.EvalSymlinks(clean); evalErr == nil {
			return filepath.Clean(eval)
		}
		cur := clean
		var suffix []string
		for {
			parent := filepath.Dir(cur)
			if parent == cur {
				return clean
			}
			suffix = append(suffix, filepath.Base(cur))
			cur = parent
			if resolved, err := filepath.EvalSymlinks(cur); err == nil {
				for i := len(suffix) - 1; i >= 0; i-- {
					resolved = filepath.Join(resolved, suffix[i])
				}
				return filepath.Clean(resolved)
			}
		}
	}
	resolveDirPath := func(base, raw string) string {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return ""
		}
		if !filepath.IsAbs(trimmed) {
			if base != "" {
				trimmed = filepath.Join(base, trimmed)
			} else if strings.TrimSpace(m.workDir) != "" {
				trimmed = filepath.Join(strings.TrimSpace(m.workDir), trimmed)
			}
		}
		return canonPath(trimmed)
	}
	effectiveDir := func(repoWorkDir, rawBeadsDir string) string {
		cWork := canonPath(repoWorkDir)
		trimmed := strings.TrimSpace(rawBeadsDir)
		if trimmed == "" {
			if cWork == "" {
				return ""
			}
			return canonPath(filepath.Join(cWork, ".beads"))
		}
		resolved := resolveDirPath(cWork, trimmed)
		ext := strings.ToLower(filepath.Ext(resolved))
		if ext == ".jsonl" || ext == ".db" || ext == ".sqlite" || ext == ".sqlite3" {
			resolved = filepath.Dir(resolved)
		} else if info, err := os.Stat(resolved); err == nil && !info.IsDir() {
			resolved = filepath.Dir(resolved)
		}
		return canonPath(resolved)
	}
	resolveFeedbackStorageDir := func(effBeads, rawBeadsDir, repoWorkDir string) string {
		trimmed := strings.TrimSpace(rawBeadsDir)
		if trimmed != "" {
			cand := resolveDirPath(repoWorkDir, trimmed)
			if strings.EqualFold(filepath.Ext(cand), ".jsonl") {
				return canonPath(filepath.Dir(cand))
			}
		}
		if effBeads == "" && repoWorkDir != "" {
			effBeads = canonPath(filepath.Join(repoWorkDir, ".beads"))
		}
		if effBeads == "" {
			return ""
		}
		if jsonlPath, err := loader.FindJSONLPath(effBeads); err == nil && jsonlPath != "" {
			return canonPath(filepath.Dir(jsonlPath))
		}
		if metaJSONL := resolveMetadataJSONLExport(effBeads); metaJSONL != "" {
			return canonPath(filepath.Dir(metaJSONL))
		}
		return canonPath(effBeads)
	}

	if m.workspaceMode {
		if len(m.workspaceInfo.Repos) == 0 && !m.hasWorkspaceOrigins() {
			return "", ""
		}
		var sourceRepo, originLocalID, originTrackerDir, originWorkDir string
		if iss := m.issueMap[beadID]; iss != nil {
			sourceRepo = normalizeRepoKey(iss.SourceRepo)
			if iss.Origin != nil {
				originLocalID = strings.TrimSpace(iss.Origin.LocalID)
				originTrackerDir = strings.TrimSpace(iss.Origin.TrackerDirectory)
				originWorkDir = strings.TrimSpace(iss.Origin.WorkingDirectory)
			}
		}
		if originWorkDir != "" {
			originWorkDir = resolveDirPath(strings.TrimSpace(m.workDir), originWorkDir)
		}
		originEffBeads := ""
		if originTrackerDir != "" {
			originEffBeads = effectiveDir(originWorkDir, originTrackerDir)
		} else if originWorkDir != "" {
			originEffBeads = effectiveDir(originWorkDir, "")
		}

		var best *WorkspaceRepoTarget
		var bestPrefix string
		bestPrefixLen := -1
		for i := range m.workspaceInfo.Repos {
			repo := &m.workspaceInfo.Repos[i]
			repoWork := resolveDirPath(strings.TrimSpace(m.workDir), repo.Path)
			repoEffBeads := effectiveDir(repoWork, repo.BeadsDir)
			if repoWork == "" && repoEffBeads != "" {
				repoWork = filepath.Dir(repoEffBeads)
			}
			p := strings.TrimSpace(repo.Prefix)
			if p == "" {
				name := strings.TrimSpace(repo.Name)
				if name == "" && repoWork != "" {
					name = filepath.Base(repoWork)
				}
				if name != "" {
					p = strings.ToLower(name) + "-"
				}
			}
			// Match loadWorkspaceHistoryAtRevisionCmd precedence: normalizeRepoKey(prefix) first, then repo.Name.
			repoKey := normalizeRepoKey(p)
			if repoKey == "" {
				repoKey = normalizeRepoKey(repo.Name)
			}
			if sourceRepo != "" {
				if repoKey != sourceRepo {
					continue
				}
				if best == nil {
					best = repo
					bestPrefix = p
				}
				if (originEffBeads != "" && repoEffBeads == originEffBeads) || (originWorkDir != "" && repoWork == originWorkDir) {
					best = repo
					bestPrefix = p
					break
				}
				continue
			}
			if p != "" && len(beadID) > len(p) && strings.EqualFold(beadID[:len(p)], p) && len(p) > bestPrefixLen {
				bestPrefixLen = len(p)
				best = repo
				bestPrefix = p
			}
		}
		// Fallback origin-path match (matching loadWorkspaceHistoryAtRevisionCmd:1884-1896) so
		// issues with empty SourceRepo & unprefixed IDs still resolve their repo and honor Revision != "".
		if best == nil && (originEffBeads != "" || originWorkDir != "") {
			for i := range m.workspaceInfo.Repos {
				repo := &m.workspaceInfo.Repos[i]
				repoWork := resolveDirPath(strings.TrimSpace(m.workDir), repo.Path)
				repoEffBeads := effectiveDir(repoWork, repo.BeadsDir)
				if repoWork == "" && repoEffBeads != "" {
					repoWork = filepath.Dir(repoEffBeads)
				}
				if (originEffBeads != "" && repoEffBeads == originEffBeads) || (originWorkDir != "" && repoWork == originWorkDir) {
					best = repo
					bestPrefix = strings.TrimSpace(repo.Prefix)
					break
				}
			}
		}

		// Pinned-revision workspace repos are read-only (matching loadWorkspaceHistoryAtRevisionCmd).
		if best != nil && strings.TrimSpace(best.Revision) != "" {
			return "", ""
		}

		if originLocalID != "" {
			localBeadID = originLocalID
		} else if bestPrefix != "" && len(beadID) > len(bestPrefix) && strings.EqualFold(beadID[:len(bestPrefix)], bestPrefix) {
			localBeadID = beadID[len(bestPrefix):]
		} else if sourceRepo != "" {
			if rp := ExtractRepoPrefix(beadID); rp != "" && normalizeRepoKey(rp) == sourceRepo && len(beadID) > len(rp)+1 {
				localBeadID = beadID[len(rp)+1:]
			}
		}

		if originEffBeads != "" {
			return resolveFeedbackStorageDir(originEffBeads, originTrackerDir, originWorkDir), localBeadID
		}
		if best != nil {
			repoWork := resolveDirPath(strings.TrimSpace(m.workDir), best.Path)
			effBeads := effectiveDir(repoWork, best.BeadsDir)
			if dir := resolveFeedbackStorageDir(effBeads, best.BeadsDir, repoWork); dir != "" {
				return dir, localBeadID
			}
		}
		return "", ""
	}

	fsBeadsPath := strings.TrimSpace(m.beadsPath)
	if fsBeadsPath == "" {
		return "", ""
	}
	repoPath := ""
	if absPath, err := filepath.Abs(fsBeadsPath); err == nil {
		dir := filepath.Dir(absPath)
		if filepath.Base(dir) == ".beads" {
			repoPath = filepath.Dir(dir)
		} else {
			repoPath = dir
		}
	}
	if corrPath := resolveHistoryCorrelationPath(fsBeadsPath, repoPath); corrPath != "" {
		return canonPath(filepath.Dir(corrPath)), localBeadID
	}
	return canonPath(filepath.Dir(fsBeadsPath)), localBeadID
}

// feedbackBeadsDir returns the target .beads directory for persisting interactive
// triage feedback, or a human-readable refusal reason when persistence must be
// disabled (historical/time-travel snapshots, BV_NO_SAVED_CONFIG, multi-repo workspaces,
// or explicit standalone --db outside a .beads directory).
func (m *Model) feedbackBeadsDir() (string, string) {
	if m.timeTravelMode || m.asOfRevision != "" || isHistoricalGitBeadsPath(m.beadsPath) {
		return "", "Feedback disabled in time-travel / historical snapshot mode"
	}
	if savedConfigDisabled() {
		return "", "Feedback persistence disabled (BV_NO_SAVED_CONFIG)"
	}
	if m.workspaceMode && len(m.availableRepos) > 1 {
		return "", "Feedback disabled in multi-repo workspace mode"
	}
	if strings.TrimSpace(m.beadsPath) == "" {
		return "", "Feedback unavailable: no active single-repo beads path"
	}
	dir := filepath.Dir(m.beadsPath)
	if m.isExplicitDB && filepath.Base(dir) != ".beads" {
		return "", "Feedback disabled for standalone --db outside a .beads directory"
	}
	return dir, ""
}

// recordTriageFeedback records an interactive accept ("+") or ignore ("-") triage
// feedback event for the currently selected open issue, persists .beads/feedback.json,
// and refreshes triage weights/scores in-place once MinFeedbackSamples is reached.
func (m *Model) recordTriageFeedback(action string) {
	beadsDir, refuse := m.feedbackBeadsDir()
	if refuse != "" {
		m.statusMsg = refuse
		m.statusIsError = false
		return
	}
	var issueID string
	if m.focused == focusInsights {
		issueID = m.insightsPanel.SelectedIssueID()
	} else {
		if iss, errMsg := m.selectedIssueForActionWithReason(); iss != nil {
			issueID = iss.ID
		} else {
			m.statusMsg = errMsg
			m.statusIsError = true
			return
		}
	}
	if issueID == "" {
		m.statusMsg = "No issue selected for triage feedback"
		m.statusIsError = false
		return
	}
	iss := m.issueMap[issueID]
	if iss == nil {
		m.statusMsg = fmt.Sprintf("Issue %s not found", issueID)
		m.statusIsError = true
		return
	}
	if isClosedLikeStatus(iss.Status) {
		m.statusMsg = "Triage feedback applies to open issues only"
		m.statusIsError = false
		return
	}
	if m.analyzer == nil || m.analysis == nil {
		m.statusMsg = "Analysis still initializing; try again in a moment"
		m.statusIsError = false
		return
	}

	fb, err := analysis.LoadFeedback(beadsDir)
	if err != nil {
		m.statusMsg = fmt.Sprintf("Failed to load feedback: %v", err)
		m.statusIsError = true
		return
	}
	score := m.triageScores[issueID]
	var breakdown analysis.ScoreBreakdown
	scores := m.analyzer.ComputeImpactScoresFromStats(m.analysis, m.analysisReferenceTime())
	for _, s := range scores {
		if s.IssueID == issueID {
			if score == 0 {
				score = s.Score
			}
			breakdown = s.Breakdown
			break
		}
	}
	if err := fb.RecordFeedback(issueID, action, score, breakdown); err != nil {
		m.statusMsg = fmt.Sprintf("Failed to record feedback: %v", err)
		m.statusIsError = true
		return
	}
	if err := fb.Save(beadsDir); err != nil {
		m.statusMsg = fmt.Sprintf("Failed to save feedback: %v", err)
		m.statusIsError = true
		return
	}

	summary := fb.ToJSON()
	m.feedbackSummary = &summary
	if fb.Applies() {
		// Never mutate a snapshot/worker-owned Analyzer in-place; detach a UI-owned copy first.
		if m.snapshot != nil && m.analyzer == m.snapshot.Analyzer {
			detached := analysis.NewAnalyzer(m.issues)
			detached.RestoreScoring(m.snapshot.Analyzer.CaptureScoring())
			detached.SetNow(m.analysisReferenceTime())
			detached.SetReadinessScope(m.snapshot.Analyzer.Readiness(), m.candidateIDs)
			m.analyzer = detached
			m.graphView.SetAnalyzer(m.analyzer, m.analysisReferenceTime)
		}
		m.analyzer.SetWeights(fb.Weights())
		triage := analysis.ComputeTriageFromAnalyzer(m.analyzer, m.analysis, m.issues, tuiTriageOptions(nil), m.analysisReferenceTime())
		m.triageScores, m.triageReasons, m.quickWinSet, m.blockerSet, m.unblocksMap = extractTriageMaps(triage)
		recs := m.analyzer.GenerateRecommendationsFromStats(m.analysis, analysis.DefaultThresholds())
		m.priorityHints = make(map[string]*analysis.PriorityRecommendation, len(recs))
		for i := range recs {
			rec := recs[i]
			m.priorityHints[rec.IssueID] = &rec
		}
		m.boardScopedAnalyzer = nil
		m.boardScopedPrioHints = nil
		m.scopedRiskCache = nil
		m.updateListDelegate()
		if m.activeRecipe != nil && m.sortMode == SortDefault {
			m.applyRecipe(m.activeRecipe)
		} else {
			m.applyFilter()
		}
	}
	m.rebuildInsightsPanel()
	if m.isSplitView || m.showDetails {
		m.updateViewportContent()
	}

	verb := "accepted"
	if action == "ignore" {
		verb = "ignored"
	}
	if fb.Applies() {
		m.statusMsg = fmt.Sprintf("✓ Feedback: %s %s (%d events • adaptive weights active)", verb, issueID, summary.TotalEvents)
	} else {
		m.statusMsg = fmt.Sprintf("✓ Feedback: %s %s (%d/%d events until weights adapt)", verb, issueID, summary.TotalEvents, summary.MinSamples)
	}
	m.statusIsError = false
}

func triageWeightsDiffer(a, b analysis.Weights) bool {
	const eps = 1e-9
	diff := func(x, y float64) bool {
		if x > y {
			return x-y > eps
		}
		return y-x > eps
	}
	return diff(a.PageRank, b.PageRank) ||
		diff(a.Betweenness, b.Betweenness) ||
		diff(a.BlockerRatio, b.BlockerRatio) ||
		diff(a.Staleness, b.Staleness) ||
		diff(a.PriorityBoost, b.PriorityBoost) ||
		diff(a.TimeToImpact, b.TimeToImpact) ||
		diff(a.Urgency, b.Urgency) ||
		diff(a.Risk, b.Risk)
}

func (m *Model) syncBoardReadinessAndFullIssues() {
	refNow := m.analysisReferenceTime()
	m.board.SetReferenceTime(refNow)
	if m.semanticSearch != nil {
		m.semanticSearch.SetReferenceTime(refNow)
	}
	if m.analyzer != nil {
		m.board.SetReadiness(m.analyzer.Readiness())
	}
	m.board.SetPriorityHints(m.activeScopePriorityHints())
	if m.isBoardView {
		m.board.SetRiskByID(m.activeScopeRiskMap())
	} else {
		m.board.SetRiskByID(nil)
	}
	if m.workspaceMode && m.activeRepos != nil {
		m.board.SetFullIssues(m.repoScopedIssues())
		return
	}
	if m.snapshot != nil && len(m.snapshot.Issues) == len(m.issues) && m.snapshot.IssueMap != nil {
		m.board.SetFullIssuesFromSnapshot(m.snapshot)
		return
	}
	m.board.SetFullIssues(m.issues)
}

func (m *Model) activeScopeAnalysis() (*analysis.Analyzer, *analysis.GraphStats, *analysis.ETAContext) {
	if !m.workspaceMode || m.activeRepos == nil {
		return m.analyzer, m.analysis, m.etaContext()
	}
	scopeKey := m.etaScopeKey()
	now := m.analysisReferenceTime()
	nowBucket := now.Unix() / 60
	if !m.referenceNow.IsZero() || m.analyzer != nil {
		nowBucket = now.UnixNano()
	}
	if m.boardScopedAnalyzer != nil &&
		m.boardScopedStatsRef == m.analysis &&
		m.boardScopedDataGen == m.semanticDataGeneration &&
		m.boardScopedScopeKey == scopeKey &&
		m.boardScopedRefNow == nowBucket {
		return m.boardScopedAnalyzer, m.boardScopedAnalysis, m.boardScopedETACtx
	}
	scoped := m.repoScopedIssues()
	an := analysis.NewAnalyzer(scoped)
	if m.analyzer != nil {
		an.RestoreScoring(m.analyzer.CaptureScoring())
	}
	an.SetNow(now)
	scopedSet := make(map[string]bool, len(scoped))
	for i := range scoped {
		scopedSet[scoped[i].ID] = true
	}
	candidates := scopedSet
	if m.candidateIDs != nil {
		filtered := make(map[string]bool, len(m.candidateIDs))
		for id, ok := range m.candidateIDs {
			if ok && scopedSet[id] {
				filtered[id] = true
			}
		}
		candidates = filtered
	}
	if m.analyzer != nil {
		an.SetReadinessScope(m.analyzer.Readiness(), candidates)
	} else {
		an.SetReadinessScope(newTUIReadinessIndex(m.issues), candidates)
	}
	var stats analysis.GraphStats
	if m.forceFullAnalysis {
		fullCfg := analysis.FullAnalysisConfig()
		an.SetConfig(&fullCfg)
		stats = an.AnalyzeWithConfig(fullCfg)
	} else {
		stats = an.Analyze()
	}
	var etaCtx *analysis.ETAContext
	if etaScoped := m.candidateScopedIssues(); len(etaScoped) > 0 {
		etaCtx = analysis.NewETAContext(etaScoped, &stats, now)
	}
	scopedRecs := an.GenerateRecommendationsFromStats(&stats, analysis.DefaultThresholds())
	scopedHints := make(map[string]*analysis.PriorityRecommendation, len(scopedRecs))
	for i := range scopedRecs {
		rec := scopedRecs[i]
		scopedHints[rec.IssueID] = &rec
	}
	m.boardScopedAnalyzer = an
	m.boardScopedAnalysis = &stats
	m.boardScopedETACtx = etaCtx
	m.boardScopedPrioHints = scopedHints
	m.boardScopedStatsRef = m.analysis
	m.boardScopedDataGen = m.semanticDataGeneration
	m.boardScopedScopeKey = scopeKey
	m.boardScopedRefNow = nowBucket
	return m.boardScopedAnalyzer, m.boardScopedAnalysis, m.boardScopedETACtx
}

// retainPriorityHintsForReload keeps the priority hints that are still valid
// after a reload: the issue still exists, is not closed, and still has the
// priority the hint was computed from. A reload delivers Phase 1 data first and
// Phase 2 replaces the whole map when it finishes. Dropping every hint in
// between made the "Priority Hint" line in the detail pane (and the hint badges)
// vanish and reappear on each reload, shifting the text below it (#217).
//
// Stale hints are deleted in place, as the old clear() did, so the list
// delegate and the insights panel, which hold this same map until their next
// refresh, see the pruned hints too.
func retainPriorityHintsForReload(hints map[string]*analysis.PriorityRecommendation, issueMap map[string]*model.Issue) map[string]*analysis.PriorityRecommendation {
	if hints == nil {
		return make(map[string]*analysis.PriorityRecommendation)
	}
	for id, hint := range hints {
		issue := issueMap[id]
		if hint == nil || issue == nil || isClosedLikeStatus(issue.Status) || issue.Priority != hint.CurrentPriority {
			delete(hints, id)
		}
	}
	return hints
}

func (m *Model) activeScopePriorityHints() map[string]*analysis.PriorityRecommendation {
	if !m.workspaceMode || m.activeRepos == nil {
		return m.priorityHints
	}
	_, _, _ = m.activeScopeAnalysis()
	return m.boardScopedPrioHints
}

// cachedScopeRiskMap returns the already-computed operational risk cache if it
// is still fresh for the active snapshot/scope, without allocating on hot swap paths.
func (m *Model) cachedScopeRiskMap() map[string]analysis.RiskSignals {
	if m == nil || m.scopedRiskCache == nil {
		return nil
	}
	scopeStats := m.analysis
	if m.workspaceMode && m.activeRepos != nil {
		_, scopeStats, _ = m.activeScopeAnalysis()
	}
	if scopeStats == nil || m.scopedRiskStatsRef != scopeStats {
		return nil
	}
	if m.scopedRiskPhase2 != scopeStats.IsPhase2Ready() ||
		m.scopedRiskDataGen != m.semanticDataGeneration ||
		m.scopedRiskScopeKey != m.etaScopeKey() {
		return nil
	}
	now := m.analysisReferenceTime()
	nowBucket := now.Unix() / 60
	if !m.referenceNow.IsZero() || m.analyzer != nil {
		nowBucket = now.UnixNano()
	}
	if m.scopedRiskRefNow != nowBucket {
		return nil
	}
	return m.scopedRiskCache
}

// activeScopeRiskMap computes and caches operational risk signals for all active issues
// in the current repo/filter scope so Board, Tree, and Actionable share consistent risk badges (W33-5).
func (m *Model) activeScopeRiskMap() map[string]analysis.RiskSignals {
	scopeAn, scopeStats, _ := m.activeScopeAnalysis()
	if scopeStats == nil {
		return nil
	}
	scopeKey := m.etaScopeKey()
	now := m.analysisReferenceTime()
	nowBucket := now.Unix() / 60
	if !m.referenceNow.IsZero() || m.analyzer != nil {
		nowBucket = now.UnixNano()
	}
	phase2 := scopeStats.IsPhase2Ready()
	if m.scopedRiskCache != nil &&
		m.scopedRiskStatsRef == scopeStats &&
		m.scopedRiskPhase2 == phase2 &&
		m.scopedRiskDataGen == m.semanticDataGeneration &&
		m.scopedRiskScopeKey == scopeKey &&
		m.scopedRiskRefNow == nowBucket {
		return m.scopedRiskCache
	}
	scoped := m.repoScopedIssues()
	if len(scoped) == 0 {
		return nil
	}
	var readiness *model.ReadinessIndex
	if scopeAn != nil {
		readiness = scopeAn.Readiness()
	} else {
		readiness = m.exportReadiness()
	}
	issueValMap := make(map[string]model.Issue, len(scoped))
	for _, iss := range scoped {
		issueValMap[iss.ID] = iss
	}
	weights := analysis.DefaultRiskWeights()
	riskMap := make(map[string]analysis.RiskSignals, len(scoped))
	refUTC := now.UTC()
	for _, iss := range scoped {
		if isClosedLikeStatus(iss.Status) || iss.Status.IsTombstone() || iss.IsTemplate || iss.Pinned || iss.Status == model.StatusPinned || iss.Ephemeral {
			continue
		}
		issCopy := iss
		sig := analysis.ComputeRiskSignalsWithReadiness(&issCopy, scopeStats, issueValMap, readiness, refUTC, weights)
		if sig.CompositeRisk > 0 {
			riskMap[iss.ID] = sig
		}
	}
	m.scopedRiskCache = riskMap
	m.scopedRiskStatsRef = scopeStats
	m.scopedRiskPhase2 = phase2
	m.scopedRiskDataGen = m.semanticDataGeneration
	m.scopedRiskScopeKey = scopeKey
	m.scopedRiskRefNow = nowBucket
	return riskMap
}

func (m *Model) currentAdvancedInsightsKey() advancedInsightsCacheKey {
	recipeName := ""
	if m.activeRecipe != nil {
		recipeName = m.activeRecipe.Name
	}
	reposKey := ""
	if m.workspaceMode && m.activeRepos != nil {
		reposKey = strings.Join(sortedRepoKeys(m.activeRepos), ",")
	}
	return advancedInsightsCacheKey{
		stats:       m.analysis,
		dataGen:     m.semanticDataGeneration,
		recipeName:  recipeName,
		activeRepos: reposKey,
		scopeKey:    m.etaScopeKey(),
	}
}

func (m *Model) cachedOrComputeAdvancedInsights(analyzer *analysis.Analyzer, stats *analysis.GraphStats) *analysis.AdvancedInsights {
	if analyzer == nil || stats == nil {
		return nil
	}
	key := m.currentAdvancedInsightsKey()
	if m.advancedInsightsCache != nil && m.advancedInsightsCacheKey == key {
		return m.advancedInsightsCache
	}
	adv := analyzer.GenerateAdvancedInsightsFromStats(stats, analysis.DefaultAdvancedInsightsConfig())
	m.advancedInsightsComputes++
	m.advancedInsightsCache = adv
	m.advancedInsightsCacheKey = key
	return adv
}

func (m *Model) insightsIncludeInactive() bool {
	if m == nil {
		return false
	}
	return m.currentFilter == "closed" || recipeExplicitlyIncludesClosed(m.activeRecipe)
}

func (m *Model) canReuseSnapshotInsights(s *DataSnapshot) bool {
	return m != nil &&
		s != nil &&
		m.candidateIDs == nil &&
		(!m.workspaceMode || m.activeRepos == nil) &&
		recipeExplicitlyIncludesClosed(s.recipe) == m.insightsIncludeInactive()
}

func (m *Model) generateModelInsights(stats *analysis.GraphStats, limit int) analysis.Insights {
	if stats == nil {
		return analysis.Insights{}
	}
	return generateTUIInsights(m.analyzer, stats, m.issues, limit, m.insightsIncludeInactive())
}

// rebuildInsightsPanel refreshes the underlying insights view model from the
// current snapshot/analysis while preserving in-panel navigation state.
func (m *Model) rebuildInsightsPanel() {
	scoped := m.repoScopedIssues()
	issueMap := m.issueMap
	var ins analysis.Insights
	var scopedAnalyzer *analysis.Analyzer
	var scopedStats *analysis.GraphStats
	if m.workspaceMode && m.activeRepos != nil {
		issueMap = make(map[string]*model.Issue, len(scoped))
		for i := range scoped {
			issueMap[scoped[i].ID] = &scoped[i]
		}
		scopedAnalyzer, scopedStats, _ = m.activeScopeAnalysis()
		ins = generateTUIInsights(scopedAnalyzer, scopedStats, scoped, len(scoped), m.insightsIncludeInactive())
	} else {
		switch {
		case m.canReuseSnapshotInsights(m.snapshot):
			ins = m.snapshot.GetInsights()
		case m.analysis != nil:
			ins = m.generateModelInsights(m.analysis, len(m.issues))
		}
	}

	prev := m.insightsPanel
	prevSelectedID := prev.SelectedIssueID()
	panel := NewInsightsModel(ins, issueMap, m.theme)
	panel.focusedPanel = prev.focusedPanel
	panel.selectedIndex = prev.selectedIndex
	panel.scrollOffset = prev.scrollOffset
	panel.heatmapRow = prev.heatmapRow
	panel.heatmapCol = prev.heatmapCol
	panel.heatmapDrill = prev.heatmapDrill
	panel.heatmapDrillIdx = prev.heatmapDrillIdx
	panel.showExplanations = prev.showExplanations
	panel.showCalculation = prev.showCalculation
	panel.showDetailPanel = prev.showDetailPanel
	panel.showHeatmap = prev.showHeatmap
	panel.detailRatio = prev.detailRatio

	wantsAdvanced := m.effectiveUnderlyingFocus() == focusInsights
	if scopedAnalyzer != nil && scopedStats != nil {
		triage := analysis.ComputeTriageFromAnalyzer(scopedAnalyzer, scopedStats, scoped, tuiTriageOptions(nil), scopedAnalyzer.Now())
		panel.SetTopPicks(triage.QuickRef.TopPicks)
		dataHash := fmt.Sprintf("v%s@%s#%d", triage.Meta.Version, triage.Meta.GeneratedAt.Format("15:04:05"), triage.Meta.IssueCount)
		panel.SetRecommendations(triage.Recommendations, dataHash)
		if wantsAdvanced && scopedStats.IsPhase2Ready() {
			panel.SetAdvancedInsights(m.cachedOrComputeAdvancedInsights(scopedAnalyzer, scopedStats))
		} else {
			panel.SetAdvancedInsights(nil)
		}
	} else if m.analyzer != nil && m.analysis != nil {
		triage := analysis.ComputeTriageFromAnalyzer(m.analyzer, m.analysis, m.issues, tuiTriageOptions(nil), m.analyzer.Now())
		panel.SetTopPicks(triage.QuickRef.TopPicks)
		dataHash := fmt.Sprintf("v%s@%s#%d", triage.Meta.Version, triage.Meta.GeneratedAt.Format("15:04:05"), triage.Meta.IssueCount)
		panel.SetRecommendations(triage.Recommendations, dataHash)
		if wantsAdvanced && (m.analysis.IsPhase2Ready() || (m.snapshot != nil && m.snapshot.IsPhase2Ready())) {
			panel.SetAdvancedInsights(m.cachedOrComputeAdvancedInsights(m.analyzer, m.analysis))
		} else {
			panel.SetAdvancedInsights(nil)
		}
	} else {
		panel.SetAdvancedInsights(nil)
	}

	panel.SetGlobalCapacity(m.computeGlobalCapacitySummary(scoped, scopedStats))
	panel.SetFeedbackSummary(m.feedbackSummary)
	panel.SetPriorityHints(m.activeScopePriorityHints())
	panel.SetReadiness(m.exportReadiness())
	panel.SetWhatIfBatch(m.listWhatIfBatchSet, m.listWhatIfBatchResult)
	var crossRepoCandidates map[string]bool
	if m.candidateIDs != nil {
		crossRepoCandidates = make(map[string]bool, len(scoped))
		for i := range scoped {
			if m.candidateIDs[scoped[i].ID] {
				crossRepoCandidates[scoped[i].ID] = true
			}
		}
	}
	panel.SetCrossRepoFlow(analysis.ComputeCrossRepoFlow(scoped, crossRepoCandidates))
	panel.SetRiskByID(m.activeScopeRiskMap())

	panelHeight := m.height - 2
	if panelHeight < 3 {
		panelHeight = 3
	}
	wasHeatmapDrill := prev.heatmapDrill
	panel.ClampSelections()
	if prevSelectedID != "" && panel.focusedPanel == PanelPriority {
		if panel.showHeatmap && wasHeatmapDrill {
			relocated := false
			for idx, id := range panel.heatmapIssues {
				if id == prevSelectedID {
					panel.heatmapDrill = true
					panel.heatmapDrillIdx = idx
					relocated = true
					break
				}
			}
			if !relocated && panel.heatmapIssueMap != nil {
				for r := range panel.heatmapIssueMap {
					for c := range panel.heatmapIssueMap[r] {
						for idx, id := range panel.heatmapIssueMap[r][c] {
							if id == prevSelectedID {
								panel.heatmapRow = r
								panel.heatmapCol = c
								panel.heatmapIssues = panel.heatmapIssueMap[r][c]
								panel.heatmapDrill = true
								panel.heatmapDrillIdx = idx
								relocated = true
								break
							}
						}
						if relocated {
							break
						}
					}
					if relocated {
						break
					}
				}
			}
		} else if !panel.showHeatmap {
			for idx, pick := range panel.topPicks {
				if pick.ID == prevSelectedID {
					panel.selectedIndex[PanelPriority] = idx
					if panel.scrollOffset[PanelPriority] > idx {
						panel.scrollOffset[PanelPriority] = idx
					}
					break
				}
			}
		}
		panel.ClampSelections()
	}
	panel.SetSize(m.mainContentWidth(), panelHeight)
	m.insightsPanel = panel
}

func (m *Model) resizeAgentPromptModal() {
	modalW := 60
	if m.width > 0 && m.width < 64 {
		modalW = max(24, m.width-4)
	}
	m.agentPromptModal.SetSize(modalW, m.height)
}

func (m *Model) Init() tea.Cmd {
	// Note: ReadyTimeoutCmd is no longer needed since the model is now
	// initialized as ready with default dimensions in NewModel().
	// This eliminates the "Initializing..." phase entirely.
	cmds := []tea.Cmd{
		m.preparePhase2Cmd(),
	}
	if m.semanticSearchEnabled && m.semanticSearch != nil && !m.semanticSearch.Snapshot().Ready {
		if indexCmd := m.startSemanticIndexBuild(); indexCmd != nil {
			cmds = append(cmds, indexCmd)
		}
	}
	if m.semanticHybridEnabled && !m.semanticHybridReady {
		if hybridCmd := m.startSemanticHybridBuild(); hybridCmd != nil {
			cmds = append(cmds, hybridCmd)
		}
	}
	// The automatic release check is opt-out (BV_NO_UPDATE_CHECK=1 or
	// updates.check: false in ~/.config/bv/config.yaml); explicit
	// --check-update/--update still work when it is disabled (#197).
	// CheckUpdateCmd itself suppresses outbound network calls under BV_TEST_MODE.
	if updater.StartupCheckEnabled() {
		cmds = append(cmds, CheckUpdateCmd())
	}
	// cass detection at startup (E4); tests opt back in by clearing BV_TEST_MODE.
	if env.TestMode.Get() == "" {
		cmds = append(cmds, CheckCassHealthCmd())
	}
	if m.backgroundWorker != nil {
		cmds = append(cmds, StartBackgroundWorkerCmd(m.backgroundWorker))
		cmds = append(cmds, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker))
		cmds = append(cmds, workerPollTickCmd())
	} else if m.watcher != nil {
		cmds = append(cmds, WatchFileCmd(m.watcher))
	}
	// Start loading history in background.
	if historyCmd := m.startHistoryLoad(); historyCmd != nil {
		cmds = append(cmds, historyCmd)
	}
	// Check for AGENTS.md integration prompt (bv-i8dk).
	// Skip in read-only historical mode (beadsPath == "" or git:...) or workspace mode.
	if m.beadsPath != "" && !isHistoricalGitBeadsPath(m.beadsPath) && m.workDir != "" && !m.workspaceMode {
		cmds = append(cmds, CheckAgentFileCmd(m.workDir))
	}
	return tea.Batch(cmds...)
}

// wrapEmbeddedTextInputCmd scopes every message produced by cmd to session.
// Batch children are commands themselves, so each child must be wrapped too;
// otherwise Bubble Tea would execute them later and lose the input identity.
func wrapEmbeddedTextInputCmd(session embeddedTextInputSession, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		return wrapEmbeddedTextInputMsg(session, cmd())
	}
}

func wrapEmbeddedTextInputMsg(session embeddedTextInputSession, msg tea.Msg) tea.Msg {
	switch msg := msg.(type) {
	case nil:
		return nil
	case tea.BatchMsg:
		wrapped := make(tea.BatchMsg, 0, len(msg))
		for _, child := range msg {
			if childCmd := wrapEmbeddedTextInputCmd(session, child); childCmd != nil {
				wrapped = append(wrapped, childCmd)
			}
		}
		if len(wrapped) == 0 {
			return nil
		}
		return wrapped
	default:
		return embeddedTextInputMsg{session: session, msg: msg}
	}
}

func (m *Model) beginEmbeddedTextInputSession(target embeddedTextInputTarget, cmd tea.Cmd) tea.Cmd {
	m.embeddedTextInputGen++
	if m.embeddedTextInputGen == 0 {
		// Keep zero reserved for the inactive session after uint64 wraparound.
		m.embeddedTextInputGen++
	}
	m.embeddedTextInputSession = embeddedTextInputSession{
		target:     target,
		generation: m.embeddedTextInputGen,
	}
	return wrapEmbeddedTextInputCmd(m.embeddedTextInputSession, cmd)
}

func (m *Model) scopeEmbeddedTextInputCmd(target embeddedTextInputTarget, cmd tea.Cmd) tea.Cmd {
	if m.embeddedTextInputSession.target != target || m.embeddedTextInputSession.generation == 0 {
		return m.beginEmbeddedTextInputSession(target, cmd)
	}
	return wrapEmbeddedTextInputCmd(m.embeddedTextInputSession, cmd)
}

func (m *Model) endEmbeddedTextInputSession(target embeddedTextInputTarget) {
	if m.embeddedTextInputSession.target == target {
		m.embeddedTextInputSession = embeddedTextInputSession{}
	}
}

func (m *Model) embeddedTextInputSessionIsActive(session embeddedTextInputSession) bool {
	if session.generation == 0 || session != m.embeddedTextInputSession {
		return false
	}
	switch session.target {
	case embeddedTextInputTimeTravel:
		return m.focused == focusTimeTravelInput && m.showTimeTravelPrompt && m.timeTravelInput.Focused()
	case embeddedTextInputLabelPicker:
		return m.focused == focusLabelPicker && m.showLabelPicker && m.labelPicker.input.Focused()
	case embeddedTextInputHistorySearch:
		return m.focused == focusHistory && m.isHistoryView &&
			m.historyView.IsSearchActive() && m.historyView.searchInput.Focused()
	default:
		return false
	}
}

func (m *Model) updateHistorySearchInput(msg tea.Msg) tea.Cmd {
	cmd := m.historyView.UpdateSearchInput(msg)
	query := m.historyView.SearchQuery()
	if query != "" {
		m.statusMsg = fmt.Sprintf("🔍 Filtering: %s", query)
	} else {
		m.statusMsg = "🔍 Type to search..."
	}
	m.statusIsError = false
	return cmd
}

func (m *Model) updateEmbeddedTextInput(msg embeddedTextInputMsg) tea.Cmd {
	if !m.embeddedTextInputSessionIsActive(msg.session) {
		return nil
	}

	var cmd tea.Cmd
	switch msg.session.target {
	case embeddedTextInputTimeTravel:
		m.timeTravelInput, cmd = m.timeTravelInput.Update(msg.msg)
	case embeddedTextInputLabelPicker:
		cmd = m.labelPicker.UpdateInput(msg.msg)
	case embeddedTextInputHistorySearch:
		cmd = m.updateHistorySearchInput(msg.msg)
	default:
		return nil
	}
	return wrapEmbeddedTextInputCmd(msg.session, cmd)
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	modelOut, cmd := m.updateInternal(msg)
	if outM, ok := modelOut.(*Model); ok && outM != nil && !outM.quitting && outM.cassStatus == cass.StatusHealthy {
		if prefetchCmd := outM.scheduleCassPrefetch(); prefetchCmd != nil {
			if cmd == nil {
				cmd = prefetchCmd
			} else {
				cmd = tea.Batch(cmd, prefetchCmd)
			}
		}
	}
	return modelOut, cmd
}

func (m *Model) updateInternal(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	var cmds []tea.Cmd
	defer func() {
		if m.cassRequest != nil {
			if !m.cassLookupIsCurrent(m.cassRequest) {
				m.cancelCassLookup()
			} else if m.statusMsg == "" {
				m.statusMsg = m.cassRequest.status
			}
		}
	}()

	if m.backgroundWorker != nil {
		switch msg.(type) {
		case tea.KeyMsg, tea.MouseMsg:
			m.backgroundWorker.recordActivity()
		}
	}

	// Normalize direct non-split focusDetail state (e.g. unit tests constructing
	// single-pane detail focus without setting showDetails) while leaving
	// Split-View right-pane focus (m.isSplitView == true, m.showDetails == false)
	// intact so narrowing out of Split View transitions back to focusList.
	if m.focused == focusDetail && !m.isSplitView && !m.showDetails &&
		!m.isGraphView && !m.isBoardView && !m.isActionableView && !m.isHistoryView && !m.isSprintView && !m.showVelocityComparison {
		m.showDetails = true
	}

	m.recordSavedViewFocus()

	switch msg := msg.(type) {
	case embeddedTextInputMsg:
		return m, m.updateEmbeddedTextInput(msg)

	case cassClipboardCopyMsg:
		// A copy may finish after its modal has been dismissed. Only the modal
		// instance that is still visible owns the completion feedback.
		if !m.showCassModal {
			return m, nil
		}
		m.cassModal, cmd = m.cassModal.Update(msg)
		return m, cmd

	case clipboardStatusMsg:
		if msg.requestID != m.clipboardRequestID {
			return m, nil
		}
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("❌ Clipboard error: %v", msg.err)
			m.statusIsError = true
		} else {
			m.statusMsg = msg.success
			m.statusIsError = false
		}
		return m, nil

	case brUpdateResultMsg:
		if msg.session == nil || msg.session != m.editorSession {
			return m, nil
		}
		m.brUpdateInFlight = false
		m.editorCancel = nil
		m.editorSession = nil
		if msg.session.sourceVersion != m.sourceVersion || msg.session.sourcePath != m.beadsPath {
			// Cancellation can race with a successful tracker write. Keep the
			// recovery document and leave the replacement source's data/freshness
			// alone; this completion cannot refresh or approve the new source.
			m.editorFailure("Source changed before save completion; inspect the original tracker before retrying", msg.tmpFile)
			return m, nil
		}
		if msg.err != nil {
			message := fmt.Sprintf("Tracker update failed: %v", msg.err)
			if msg.output != "" {
				message += " — " + msg.output
			}
			m.editorFailure(message, msg.tmpFile)
			return m, nil
		}
		if msg.refreshErr != nil {
			origin := *msg.session.issue.Origin
			m.pendingTrackerRefresh = &origin
			m.pendingExportSource = msg.session.sourcePath
			m.pendingExportSession = msg.session
			m.pendingExportDraft = msg.tmpFile
			m.sourceStaleReason = fmt.Sprintf("Saved %s, but tracker export refresh failed: %v", msg.issueID, msg.refreshErr)
			m.editorFailure(m.sourceStaleReason, msg.tmpFile)
			return m, nil
		}
		_ = os.Remove(msg.tmpFile)
		m.sourceStaleReason = fmt.Sprintf("Saved %s; refreshing the view", msg.issueID)
		m.statusMsg = fmt.Sprintf("✅ Updated %d field(s) for %s; refreshing…", msg.fieldCount, msg.issueID)
		m.statusIsError = false
		return m, m.reloadAfterEdit()

	case editorExportRefreshMsg:
		if msg.origin != m.pendingTrackerRefresh || msg.sourceVersion != m.sourceVersion || msg.request != m.bdRefreshRequest {
			return m, nil
		}
		m.bdRefreshCancel = nil
		if msg.err != nil {
			m.sourceStaleReason = fmt.Sprintf("Tracker export refresh failed: %v", msg.err)
			m.editorFailure(m.sourceStaleReason, m.pendingExportDraft)
			return m, nil
		}
		m.pendingTrackerRefresh = nil
		m.pendingExportSession = nil
		_ = os.Remove(m.pendingExportDraft)
		m.pendingExportDraft = ""
		return m, m.reloadAfterEdit()

	case backgroundWorkerMsg:
		if msg.worker == nil || m.backgroundWorker != msg.worker {
			if msg.worker != nil {
				msg.worker.releaseDroppedMessage(msg.msg)
			}
			return m, nil
		}
		return m.Update(msg.msg)

	case backgroundWorkerStartErrorMsg:
		// Start runs asynchronously. If the user replaced or disabled this worker
		// before its failure arrived, the completion no longer owns model state.
		if m.backgroundWorker != msg.worker {
			return m, nil
		}
		m.backgroundWorker = nil
		m.syncInternalWatchedPath()
		if m.snapshotInitPending && m.snapshot == nil {
			m.snapshotInitPending = false
		}
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Background reload error: %v", msg.err)
			m.statusIsError = true
		}
		return m, nil

	case StartupUpdateCheckMsg:
		if updater.StartupDisclosurePending() {
			if m.statusMsg == "" || !m.statusIsError {
				m.statusMsg = updater.StartupCheckDisclosure
				m.statusIsError = false
				_ = updater.RecordStartupDisclosure()
			}
		}
		if msg.Err != nil || !updater.IsNewerThanCurrent(msg.TagName) {
			m.updateAvailable = false
			m.updateTag = ""
			m.updateURL = ""
			m.refreshVisibleUpdateNotice()
			return m, nil
		}
		m.updateAvailable = true
		m.updateTag = msg.TagName
		m.updateURL = msg.URL
		m.refreshVisibleUpdateNotice()
		return m, nil

	case manualUpdateCheckMsg:
		if msg.Err != nil {
			m.statusMsg = fmt.Sprintf("Update check failed: %v", msg.Err)
			m.statusIsError = true
			return m, nil
		}
		if !updater.IsNewerThanCurrent(msg.TagName) {
			m.updateAvailable = false
			m.updateTag = ""
			m.updateURL = ""
			m.refreshVisibleUpdateNotice()
			m.statusMsg = "No update available - you're running the latest version"
			m.statusIsError = false
			return m, nil
		}
		m.updateAvailable = true
		m.updateTag = msg.TagName
		m.updateURL = msg.URL
		m.refreshVisibleUpdateNotice()
		m.showSelfUpdateModal()
		return m, nil

	case UpdateMsg:
		if !updater.IsNewerThanCurrent(msg.TagName) {
			m.updateAvailable = false
			m.updateTag = ""
			m.updateURL = ""
			m.refreshVisibleUpdateNotice()
			return m, nil
		}
		m.updateAvailable = true
		m.updateTag = msg.TagName
		m.updateURL = msg.URL
		m.refreshVisibleUpdateNotice()

	case UpdateCompleteMsg:
		// The running process still reports its old compiled-in version after a
		// successful self-update. Clear the notice now so the user cannot launch
		// the same update a second time and replace the useful pre-update backup
		// with a backup of the already-updated binary.
		if msg.Success && msg.NewVersion == m.updateTag {
			m.lastCompletedUpdateTag = m.updateTag
			m.lastCompletedUpdateURL = m.updateURL
			m.updateAvailable = false
			m.updateTag = ""
			m.updateURL = ""
			m.refreshVisibleUpdateNotice()
		} else if msg.Success && msg.NewVersion != "" && m.lastCompletedUpdateTag == "" {
			m.lastCompletedUpdateTag = msg.NewVersion
		}
		// Forward to the update modal
		if m.showUpdateModal {
			m.updateModal, cmd = m.updateModal.Update(msg)
			cmds = append(cmds, cmd)
		}

	case RollbackCompleteMsg:
		if msg.Success {
			if !m.updateAvailable && m.lastCompletedUpdateTag != "" {
				m.updateAvailable = true
				m.updateTag = m.lastCompletedUpdateTag
				m.updateURL = m.lastCompletedUpdateURL
			}
			m.refreshVisibleUpdateNotice()
		}
		if m.showUpdateModal {
			m.updateModal, cmd = m.updateModal.Update(msg)
			cmds = append(cmds, cmd)
		}

	case UpdateProgressMsg:
		// Forward to the update modal
		if m.showUpdateModal {
			m.updateModal, cmd = m.updateModal.Update(msg)
			cmds = append(cmds, cmd)
		}

	case updateTickMsg:
		// Keep the modal's elapsed time and spinner repainting while the update
		// command runs. The modal stops the tick chain after completion.
		if m.showUpdateModal {
			m.updateModal, cmd = m.updateModal.Update(msg)
			cmds = append(cmds, cmd)
		}

	case snapshotListFilterMsg:
		// SetItems refilters asynchronously. Fence the result to the snapshot and
		// query that produced it so an older reload cannot replace newer rows.
		if msg.snapshot != m.snapshot || msg.dataGeneration != m.listDataGeneration ||
			msg.queryGeneration != m.listQueryGeneration ||
			m.list.FilterState() == list.Unfiltered ||
			m.list.FilterInput.Value() != msg.term || msg.matches == nil {
			if m.semanticSearchEnabled && m.semanticSearch != nil && m.list.FilterState() != list.Unfiltered {
				currentTerm := m.list.FilterInput.Value()
				if strings.TrimSpace(currentTerm) != "" && !m.semanticSearch.HasCachedResults(currentTerm) {
					m.semanticSearch.MarkPending(currentTerm)
				}
			}
			return m, m.pendingSemanticFilterCmd()
		}
		m.list, cmd = m.list.Update(msg.matches)
		// Bubbles does not refresh pagination when FilterMatchesMsg arrives.
		m.list.SetSize(m.list.Width(), m.list.Height())
		if !m.selectVisibleListItemByID(msg.selectedID) && len(m.list.VisibleItems()) > 0 {
			m.list.Select(0)
		}
		if m.pendingFilterTerm == msg.term && m.pendingSelectedID == msg.selectedID {
			m.pendingFilterTerm = ""
			m.pendingSelectedID = ""
		}
		m.updateListDelegate()
		m.refreshTreeViewIfActive()
		if m.isSplitView || m.showDetails || (m.isTreeView && m.treeDetailsEnabled) || (m.effectiveUnderlyingFocus() == focusFlowMatrix && m.flowDetailID != "") {
			m.updateViewportContent()
		}
		return m, tea.Batch(cmd, m.pendingSemanticFilterCmd())

	case editorExitMsg:
		if msg.err != nil {
			m.editorFailure(fmt.Sprintf("Editor exited with error: %v", msg.err), msg.tmpFile)
			return m, nil
		}
		editedBytes, err := os.ReadFile(msg.tmpFile)
		if err != nil {
			m.editorFailure(fmt.Sprintf("Failed to read edited file: %v", err), msg.tmpFile)
			return m, nil
		}
		editedContent := string(editedBytes)
		if editedContent == msg.original {
			_ = os.Remove(msg.tmpFile)
			if m.editorSession == msg.session {
				m.editorSession = nil
			}
			m.statusMsg = "No changes made"
			m.statusIsError = false
			return m, nil
		}

		if m.brUpdateInFlight {
			m.editorFailure("Another tracker update is still running", msg.tmpFile)
			return m, nil
		}
		if err := m.validateEditorSession(msg.session); err != nil {
			m.editorFailure(err.Error(), msg.tmpFile)
			return m, nil
		}
		// Changes are relative to the immutable document opened by this edit,
		// never a row replaced by a background reload while the editor ran.
		editedFields := parseIssueFrontmatter(editedContent)
		originalFields := editorFields(msg.session.issue)
		fields := make(map[string]string)
		for _, key := range []string{"title", "status", "priority", "assignee", "type"} {
			if value, ok := editedFields[key]; ok && value != originalFields[key] {
				fields[key] = value
			}
		}

		// Check for description (body) changes
		editedBody := parseBodyFromFrontmatter(editedContent)
		originalBody := parseBodyFromFrontmatter(msg.original)

		if editedBody != originalBody {
			fields["description"] = editedBody
		}

		if len(fields) == 0 {
			_ = os.Remove(msg.tmpFile)
			m.editorSession = nil
			m.statusMsg = "No field changes detected"
			m.statusIsError = false
			return m, nil
		}

		m.statusMsg = fmt.Sprintf("Updating %d field(s) for %s...", len(fields), msg.issueID)
		m.statusIsError = false
		m.brUpdateInFlight = true
		ctx, cancel := context.WithTimeout(context.Background(), brUpdateTimeout)
		m.editorCancel = cancel
		return m, runIssueUpdateCmd(ctx, cancel, msg.session, fields, msg.tmpFile)

	case ReadyTimeoutMsg:
		// bv-7wl7: Legacy fallback handler (no longer used).
		// The model is now initialized as ready with default dimensions in NewModel(),
		// so this handler should never execute. Kept for backwards compatibility.
		if !m.ready {
			m.width = 120
			m.height = 40
			m.ready = true
			m.list.SetSize(m.width, m.height-3)
			m.viewport = viewport.New(m.width, m.height-2)
			m.viewportContent = ""
			m.insightsPanel.SetSize(m.width, m.height-1)
			m.labelDashboard.SetSize(m.width, m.height-1)
		}

	case SemanticIndexReadyMsg:
		if msg.DataGeneration != m.semanticDataGeneration ||
			msg.DataGeneration != m.semanticIndexBuildData ||
			msg.BuildGeneration != m.semanticIndexBuildGen {
			break
		}
		m.semanticIndexBuilding = false
		m.semanticIndexBuildData = 0
		if msg.Error != nil {
			// If indexing fails, revert to fuzzy mode and clear any prior ready
			// backend so a failed model selection is never labeled semantic.
			m.semanticSearchEnabled = false
			m.semanticSearchIdentity = search.EmbedderIdentity{}
			m.semanticQueryFailed = false
			if m.semanticSearch != nil {
				m.semanticSearch.SetIndex(nil, nil)
			}
			m.list.Filter = list.DefaultFilter
			m.invalidateSemanticFilter()
			filterState := m.list.FilterState()
			m.refilterListSynchronously(filterState, m.list.FilterInput.Value(), m.selectedListIssueID(filterState != list.Unfiltered, m.list.FilterInput.Value()))
			m.statusMsg = fmt.Sprintf("Semantic search unavailable: %v", msg.Error)
			m.statusIsError = true
			break
		}
		// Even an index that matched disk when its build ran must be written after
		// an older active save. Otherwise that older save can physically finish
		// last and roll the on-disk index back after this newer build was accepted.
		mustSaveAfterActive := m.semanticIndexSaveActive != nil && msg.IndexPath != ""
		if msg.NeedsSave || mustSaveAfterActive {
			if msg.Index == nil || msg.IndexPath == "" {
				m.semanticSearchEnabled = false
				m.semanticSearchIdentity = search.EmbedderIdentity{}
				m.semanticQueryFailed = false
				if m.semanticSearch != nil {
					m.semanticSearch.SetIndex(nil, nil)
				}
				m.list.Filter = list.DefaultFilter
				m.invalidateSemanticFilter()
				filterState := m.list.FilterState()
				m.refilterListSynchronously(filterState, m.list.FilterInput.Value(), m.selectedListIssueID(filterState != list.Unfiltered, m.list.FilterInput.Value()))
				m.statusMsg = "Semantic search unavailable: completed index is missing save data"
				m.statusIsError = true
				break
			}
			// Persist only after this attempt wins the model fence, and perform the
			// physical writes serially outside Update. A newer accepted build replaces
			// the single pending request and is therefore always the final disk write.
			if saveCmd := m.queueSemanticIndexSave(semanticIndexSaveRequest{
				DataGeneration:  msg.DataGeneration,
				BuildGeneration: msg.BuildGeneration,
				Index:           msg.Index,
				IndexPath:       msg.IndexPath,
			}); saveCmd != nil {
				cmds = append(cmds, saveCmd)
			}
		}
		identity := msg.Identity
		if identity.IsZero() && msg.Embedder != nil {
			identity = search.IdentityOf(msg.Embedder)
		}
		m.semanticSearchIdentity = identity
		m.semanticQueryFailed = false
		if m.semanticSearch != nil {
			m.semanticSearch.SetIndex(msg.Index, msg.Embedder)
		}
		m.invalidateSemanticFilter()
		backendTag := ""
		if !identity.IsZero() {
			backendTag = fmt.Sprintf(" [%s]", identity.String())
		}
		if !msg.Loaded {
			m.statusMsg = fmt.Sprintf("Semantic index built%s (%d embedded)", backendTag, msg.Stats.Embedded)
		} else if msg.Stats.Changed() {
			m.statusMsg = fmt.Sprintf("Semantic index updated%s (+%d ~%d -%d)", backendTag, msg.Stats.Added, msg.Stats.Updated, msg.Stats.Removed)
		} else {
			m.statusMsg = fmt.Sprintf("Semantic index up to date%s", backendTag)
		}
		m.statusIsError = false

		// Refresh current filter view if the user is actively searching.
		if m.semanticSearchEnabled && m.list.FilterState() != list.Unfiltered {
			filterState := m.list.FilterState()
			filterText := m.list.FilterInput.Value()
			selectedID := m.selectedListIssueID(true, filterText)
			m.refilterListSynchronously(filterState, filterText, selectedID)
		}

	case semanticIndexSaveDoneMsg:
		active := m.semanticIndexSaveActive
		if active == nil || msg.DataGeneration != active.DataGeneration ||
			msg.BuildGeneration != active.BuildGeneration || msg.IndexPath != active.IndexPath {
			break
		}
		isCurrent := msg.DataGeneration == m.semanticDataGeneration &&
			msg.BuildGeneration == m.semanticIndexBuildGen
		nextSaveCmd := m.finishSemanticIndexSave(msg)
		if msg.Error != nil && isCurrent {
			m.semanticSearchEnabled = false
			m.list.Filter = list.DefaultFilter
			m.invalidateSemanticFilter()
			filterState := m.list.FilterState()
			filterText := m.list.FilterInput.Value()
			selectedID := m.selectedListIssueID(filterState != list.Unfiltered, filterText)
			m.refilterListSynchronously(filterState, filterText, selectedID)
			m.statusMsg = fmt.Sprintf("Semantic search unavailable: save index: %v", msg.Error)
			m.statusIsError = true
		}
		if nextSaveCmd != nil {
			cmds = append(cmds, nextSaveCmd)
		}

	case HybridMetricsReadyMsg:
		if msg.DataGeneration != m.semanticDataGeneration ||
			msg.DataGeneration != m.semanticHybridBuildData ||
			msg.BuildGeneration != m.semanticHybridBuildGen {
			break
		}
		m.semanticHybridBuilding = false
		m.semanticHybridBuildData = 0
		if msg.Error != nil {
			m.semanticHybridEnabled = false
			m.semanticHybridReady = false
			if m.semanticSearch != nil {
				m.semanticSearch.SetMetricsCache(nil)
				m.syncSemanticHybridConfig(false)
			}
			m.statusMsg = fmt.Sprintf("Hybrid search unavailable: %v", msg.Error)
			m.statusIsError = true
			break
		}
		if m.semanticSearch != nil && msg.Cache != nil {
			m.semanticSearch.SetMetricsCache(msg.Cache)
			m.syncSemanticHybridConfig(m.semanticHybridEnabled)
		}
		m.semanticHybridReady = msg.Cache != nil
		m.statusMsg = fmt.Sprintf("Hybrid search ready (%s)", m.semanticHybridLabel())
		m.statusIsError = false

		// Recompute semantic results if hybrid is enabled and search is active.
		if m.semanticHybridEnabled && m.semanticSearchEnabled && m.list.FilterState() != list.Unfiltered {
			currentTerm := m.list.FilterInput.Value()
			if currentTerm != "" {
				m.invalidateSemanticFilter()
				filterState := m.list.FilterState()
				selectedID := m.selectedListIssueID(true, currentTerm)
				m.refilterListSynchronously(filterState, currentTerm, selectedID)
				if filterCmd := m.startSemanticFilter(currentTerm); filterCmd != nil {
					cmds = append(cmds, filterCmd)
				}
			}
		}

	case SemanticFilterResultMsg:
		if msg.DataGeneration != m.semanticDataGeneration ||
			msg.QueryGeneration != m.semanticQueryGeneration ||
			msg.DataGeneration != m.semanticFilterDataGen ||
			msg.QueryGeneration != m.semanticFilterQueryGen {
			break
		}
		m.semanticFilterBuilding = false
		if msg.Error != nil {
			if m.semanticSearch != nil {
				m.semanticSearch.ClearPending()
			}
			m.semanticQueryFailed = true
			m.statusMsg = fmt.Sprintf("Semantic search query failed: %v", msg.Error)
			m.statusIsError = true
			break
		}
		m.semanticQueryFailed = false
		// Async semantic filter results arrived - cache and refresh list
		if m.semanticSearch != nil && msg.Results != nil {
			m.semanticSearch.SetScores(msg.Term, msg.Scores)
			m.semanticSearch.SetCachedResults(msg.Term, msg.Results)

			// Refresh list if still filtering with the same term
			currentTerm := m.list.FilterInput.Value()
			if m.semanticSearchEnabled && currentTerm == msg.Term {
				m.applySemanticScores(msg.Term)
				m.refreshTreeViewIfActive()
			}
		} else if m.semanticSearch != nil {
			m.semanticSearch.ClearPending()
		}

	case semanticDebounceTickMsg:
		return m, m.pendingSemanticFilterCmd()

	case comboTickMsg:
		// Combo timeout expired (bv-6fm0). If pending key matches AND we're still
		// in the same focus context, dispatch it as single key.
		if m.pendingComboKey == msg.key && (m.pendingComboFocus == focusBoard || m.pendingComboFocus == focusTree) && m.focused == m.pendingComboFocus {
			// Clear pending state
			m.pendingComboKey = ""
			m.pendingComboTime = time.Time{}

			// Dispatch single "g" as graph toggle
			if msg.key == "g" && !m.isGraphView {
				m.isGraphView = true
				m.exitBoardView()
				m.exitActionableView()
				m.exitTreeView()
				m.exitHistoryView()
				m.focused = focusGraph
				m.refreshBoardAndGraphForCurrentFilter()
			}
		} else if m.pendingComboKey == msg.key {
			// Focus changed or combo was cancelled - just clear pending state
			m.pendingComboKey = ""
			m.pendingComboTime = time.Time{}
		}

	case workerPollTickMsg:
		if m.backgroundWorker != nil {
			state := m.backgroundWorker.State()
			if state == WorkerProcessing {
				m.workerSpinnerIdx = (m.workerSpinnerIdx + 1) % len(workerSpinnerFrames)
			} else {
				m.workerSpinnerIdx = 0
			}
			if state != WorkerStopped {
				cmds = append(cmds, workerPollTickCmd())
			}
		}
		// Status ticks only affect the footer drawn by View. Keep them from
		// rebuilding and rendering the selected issue's Markdown every 120 ms.
		return m, tea.Batch(cmds...)

	case Phase2ReadyMsg:
		// Ignore stale Phase2 completions (from before a file reload)
		if msg.Stats != m.analysis {
			return m, nil
		}
		if msg.prepared != nil {
			if msg.preparationCtx == nil || msg.preparationCtx.Err() != nil ||
				msg.sourceSnapshot != m.snapshot || m.analyzer == nil {
				return m, nil
			}
			if msg.sourceAnalyzer != m.analyzer || msg.sourceWeights != m.analyzer.Weights() || !msg.sourceNow.Equal(m.analyzer.Now()) {
				return m, m.preparePhase2Cmd()
			}
			m.cancelPhase2Preparation()
		}
		listFilterActive := m.list.FilterState() != list.Unfiltered
		listFilterTerm := m.list.FilterInput.Value()
		selectedID := m.selectedListIssueID(listFilterActive, listFilterTerm)

		// Create new immutable snapshot with Phase 2 data (bv-b5q1).
		// Keep DataSnapshot.insights strictly keyed to recipeExplicitlyIncludesClosed(snap.recipe)
		// rather than baking transient m.currentFilter == "closed" into m.snapshot.
		snapIns := msg.Insights
		if msg.prepared == nil && m.analyzer != nil && msg.Stats != nil {
			snapRecipe := m.activeRecipe
			if m.snapshot != nil {
				snapRecipe = m.snapshot.recipe
			}
			snapIns = generateTUIInsights(m.analyzer, msg.Stats, m.issues, len(m.issues), recipeExplicitlyIncludesClosed(snapRecipe))
		}
		if msg.prepared != nil || m.snapshot != nil {
			newSnap := msg.prepared
			if newSnap == nil {
				newSnap = m.snapshot.WithPhase2(msg.Stats, snapIns, m.issues, m.analyzer)
			}
			m.snapshot = newSnap
			m.triageScores = newSnap.TriageScores
			m.triageReasons = newSnap.TriageReasons
			m.quickWinSet = newSnap.QuickWinSet
			m.blockerSet = newSnap.BlockerSet
			m.unblocksMap = newSnap.UnblocksMap
		} else if m.analyzer != nil && m.analysis != nil {
			triage := analysis.ComputeTriageFromAnalyzer(m.analyzer, m.analysis, m.issues, tuiTriageOptions(nil), m.analysisReferenceTime())
			m.triageScores, m.triageReasons, m.quickWinSet, m.blockerSet, m.unblocksMap = extractTriageMaps(triage)
		}

		uiIns := snapIns
		if m.canReuseSnapshotInsights(m.snapshot) {
			uiIns = m.snapshot.GetInsights()
		} else if m.analysis != nil {
			uiIns = m.generateModelInsights(m.analysis, len(m.issues))
		}

		// Update UI components with Phase 2 insights
		m.advancedInsightsCache = nil
		m.advancedInsightsCacheKey = advancedInsightsCacheKey{}
		m.etaCtx = nil
		m.suggestionsCacheLoaded = false
		m.suggestionsCache = nil
		m.graphView.SetETAContext(m.etaContext())

		// Generate priority recommendations BEFORE updating InsightsPanel & List delegate (A15-1)
		if msg.prepared != nil {
			m.priorityHints = msg.priorityHints
		} else {
			recommendations := m.analyzer.GenerateRecommendationsFromStats(m.analysis, analysis.DefaultThresholds())
			m.priorityHints = make(map[string]*analysis.PriorityRecommendation, len(recommendations))
			for i := range recommendations {
				m.priorityHints[recommendations[i].IssueID] = &recommendations[i]
			}
		}
		m.updateListDelegate()

		bodyHeight := m.height - 1
		if bodyHeight < 5 {
			bodyHeight = 5
		}
		if m.effectiveUnderlyingFocus() == focusInsights || (m.workspaceMode && m.activeRepos != nil) {
			m.insightsPanel.SetSize(m.mainContentWidth(), bodyHeight)
			m.rebuildInsightsPanel()
		} else {
			m.insightsPanel.SetInsights(uiIns)
			m.insightsPanel.issueMap = m.issueMap
			m.insightsPanel.SetSize(m.mainContentWidth(), bodyHeight)

			// Compute triage for insights panel (separate from snapshot triage for UI-specific features)
			var triage analysis.TriageResult
			if msg.prepared != nil && msg.prepared.phase2Triage != nil {
				triage = *msg.prepared.phase2Triage
			} else {
				triage = analysis.ComputeTriageFromAnalyzer(m.analyzer, m.analysis, m.issues, tuiTriageOptions(nil), m.analyzer.Now())
			}
			m.insightsPanel.SetTopPicks(triage.QuickRef.TopPicks)

			// Set full recommendations with breakdown for priority radar (bv-93)
			dataHash := fmt.Sprintf("v%s@%s#%d", triage.Meta.Version, triage.Meta.GeneratedAt.Format("15:04:05"), triage.Meta.IssueCount)
			m.insightsPanel.SetRecommendations(triage.Recommendations, dataHash)
			m.insightsPanel.SetAdvancedInsights(nil)
			m.insightsPanel.SetGlobalCapacity(nil)
			m.insightsPanel.SetFeedbackSummary(m.feedbackSummary)
			m.insightsPanel.SetPriorityHints(m.activeScopePriorityHints())
			m.insightsPanel.SetReadiness(m.exportReadiness())
			m.insightsPanel.SetWhatIfBatch(m.listWhatIfBatchSet, m.listWhatIfBatchResult)
			m.insightsPanel.ClampSelections()
		}
		if m.workspaceMode && m.activeRepos != nil {
			if m.isGraphView {
				m.refreshBoardAndGraphForCurrentFilter()
			}
		} else if m.snapshot != nil && m.canReuseSnapshotInsights(m.snapshot) {
			m.graphView.SetSnapshot(m.snapshot)
		} else {
			m.graphView.SetIssues(m.issues, &uiIns)
		}

		// Refresh alerts now that full Phase 2 metrics (cycles, etc.) are available
		if msg.prepared != nil && m.candidateIDs == nil && !m.workspaceMode &&
			m.scopeLabelFilter == "" && m.scopeRepoFilter == "" && m.scopeGraphRoot == "" &&
			m.scopeRecipeFilter == "" && m.activeRecipe == nil && !m.isExplicitDB && m.asOfRevision == "" && m.referenceNow.IsZero() {
			m.alerts = msg.prepared.alerts
			m.alertsSkippedChecks = msg.prepared.alertsSkippedChecks
			m.alertsCritical, m.alertsWarning, m.alertsInfo = msg.prepared.alertsCritical, msg.prepared.alertsWarning, msg.prepared.alertsInfo
		} else {
			m.alerts, m.alertsSkippedChecks, m.alertsCritical, m.alertsWarning, m.alertsInfo = computeAlertsDetailedWithOptions(m.issues, m.analysis, m.analyzer, m.alertOptions())
		}
		m.recomputeVisibleAlertCounts()

		// Invalidate label health and attention caches since we have new graph metrics (criticality)
		m.labelHealthCached = false
		m.attentionCached = false
		underlyingFocus := m.effectiveUnderlyingFocus()
		m.syncBoardReadinessAndFullIssues()
		if m.isBoardView {
			m.refreshBoardAndGraphForCurrentFilter()
		}
		if m.isActionableView || underlyingFocus == focusActionable {
			m.refreshActionableView()
		}
		if m.isSprintView || underlyingFocus == focusSprint {
			m.sprintViewText = m.renderSprintDashboard()
		}
		m.refreshLabelViews(underlyingFocus)
		if underlyingFocus == focusLabelDashboard {
			m.statusMsg = fmt.Sprintf("Labels: %d total • critical %d • warning %d", m.labelHealthCache.TotalLabels, m.labelHealthCache.CriticalCount, m.labelHealthCache.WarningCount)
		}
		if underlyingFocus == focusAttention {
			m.refreshAttentionView()
		}

		// Re-apply recipe filter if active (to update scores while preserving filter)
		// Otherwise, update list respecting current filter (open/ready/etc.) and sort mode
		if m.activeRecipe != nil {
			m.applyRecipe(m.activeRecipe)
		} else if (m.currentFilter == "" || m.currentFilter == "all") && m.sortMode == SortDefault && (!m.workspaceMode || m.activeRepos == nil) {
			m.refreshListItemsPhase2()
		} else {
			m.applyFilter()
		}
		if !listFilterActive && selectedID != "" {
			m.selectVisibleListItemByID(selectedID)
		} else if listFilterActive && !m.selectVisibleListItemByID(selectedID) && len(m.list.VisibleItems()) > 0 {
			m.list.Select(0)
		}
		if visible := len(m.list.VisibleItems()); visible > 0 && m.list.Index() >= visible {
			m.list.Select(0)
		}
		if m.isTreeView || underlyingFocus == focusTree || m.tree.IsBuilt() {
			m.refreshTreeView()
		}
		if m.isSplitView || m.showDetails || (m.isTreeView && m.treeDetailsEnabled) || (underlyingFocus == focusFlowMatrix && m.flowDetailID != "") {
			m.updateViewportContent()
		}

	case Phase2UpdateMsg:
		// BackgroundWorker notifies that Phase 2 analysis is complete (bv-e3ub)
		// Verify this update matches the exact current snapshot. Data hashes can
		// repeat on a forced refresh and cached analyses can share a Stats pointer,
		// so worker-emitted messages also carry the monotonic snapshot version.
		if m.rejectWorkerGeneration(msg.WorkerGeneration) ||
			m.snapshot == nil || m.snapshot.DataHash != msg.DataHash ||
			msg.Stats == nil || m.snapshot.Analysis != msg.Stats ||
			(msg.Snapshot != nil && m.snapshot != msg.Snapshot) ||
			(m.lastAppliedSnapshotVer != 0 && msg.SnapshotVer == 0) ||
			(msg.SnapshotVer != 0 && msg.SnapshotVer != m.lastAppliedSnapshotVer) {
			// Stale update - ignore
			if m.backgroundWorker != nil {
				return m, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker)
			}
			return m, nil
		}
		m.acceptWorkerGeneration(msg.WorkerGeneration)

		// Mark snapshot as Phase 2 ready
		m.snapshot.phase2Ready = true
		m.advancedInsightsCache = nil
		m.advancedInsightsCacheKey = advancedInsightsCacheKey{}
		m.etaCtx = nil
		m.suggestionsCacheLoaded = false
		m.suggestionsCache = nil
		m.graphView.SetETAContext(m.etaContext())
		m.syncBoardReadinessAndFullIssues()
		if m.effectiveUnderlyingFocus() == focusInsights || (m.workspaceMode && m.activeRepos != nil) {
			m.rebuildInsightsPanel()
		}
		if m.isBoardView || (m.isGraphView && m.workspaceMode && m.activeRepos != nil) {
			m.refreshBoardAndGraphForCurrentFilter()
		}
		if m.isActionableView {
			m.refreshActionableView()
		}
		if m.isSprintView {
			m.sprintViewText = m.renderSprintDashboard()
		}

		// Note: Phase2ReadyMsg handler (via WaitForPhase2Cmd) already handles
		// all the UI updates (insights, graph view, alerts, etc.). This message
		// is a complementary notification from the BackgroundWorker that Phase 2
		// completed. If Phase2ReadyMsg hasn't fired yet, it will handle the full
		// UI refresh. If it already fired (race condition), this is a no-op.
		if m.backgroundWorker != nil {
			return m, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker)
		}
		return m, nil

	case HistoryLoadedMsg:
		if !m.historyLoading ||
			msg.DataGeneration != m.semanticDataGeneration ||
			msg.DataGeneration != m.historyLoadDataGeneration ||
			msg.RequestGeneration != m.historyLoadRequestGeneration {
			return m, nil
		}
		// Background history loading completed
		m.cancelHistoryLoad()
		m.historyLoading = false
		m.historyLoadDataGeneration = 0
		if msg.Error != nil {
			m.historyLoadFailed = true
			// Retain the old report only as hidden state so a retry can restore the
			// user's bead/commit/file-tree identity. Generation gates below prevent
			// rendering or acting on it for a newer dataset.
			m.statusMsg = fmt.Sprintf("History load failed: %v", msg.Error)
			m.statusIsError = true
		} else {
			m.historyLoadFailed = false
			m.historyFullReport = msg.Report
			m.historyCommitRepoDirs = msg.CommitRepoDirs
			m.historyBeadRepoKeys = msg.BeadRepoKeys
			m.historyFullOrphans = msg.Orphans
			m.historyOrphanRatio = msg.OrphanRatio
			m.historyOrphanRepoKeys = msg.OrphanRepoKeys
			m.historyOrphanRootStats = msg.OrphanRootStats
			m.historyView.SetReportAndIssues(m.scopeHistoryReportForActiveRepos(msg.Report), m.issues)
			scopedOrphans, scopedRatio := m.scopeHistoryOrphansForActiveRepos(msg.Orphans)
			m.historyView.SetOrphans(scopedOrphans, scopedRatio)
			m.syncHistoryCassSessions()
			m.historyReportDataGeneration = msg.DataGeneration
			m.historyView.SetSize(m.mainContentWidth(), m.height-1)
			// Refresh detail pane if visible
			if m.isSplitView || m.showDetails {
				m.updateViewportContent()
			}
		}

	case CausalityLoadedMsg:
		if msg.DataGeneration != m.semanticDataGeneration || msg.RequestGeneration != m.causalityRequestGen {
			return m, nil
		}
		m.cancelCausalityLoad()
		if !m.isHistoryView {
			// P19-6: User left History view while causality was in flight; cache valid result
			// or reset stuck showCausality on failure silently without clobbering statusMsg.
			if msg.Error == nil && msg.Result != nil {
				m.historyView.SetCausality(msg.BeadID, msg.Result)
			} else if m.historyView.GetCausality(msg.BeadID) == nil {
				m.historyView.SetShowCausality(false)
			}
			return m, nil
		}
		if msg.Error != nil || msg.Result == nil {
			if m.historyView.GetCausality(msg.BeadID) == nil {
				m.historyView.SetShowCausality(false)
			}
			errText := "no causal history available"
			if msg.Error != nil {
				errText = msg.Error.Error()
			}
			m.statusMsg = fmt.Sprintf("⚠ Causality unavailable for %s: %s", msg.BeadID, errText)
			m.statusIsError = true
		} else {
			m.historyView.SetCausality(msg.BeadID, msg.Result)
			m.historyView.SetShowCausality(true)
			cov := "unknown"
			if msg.Result.Insights != nil && strings.TrimSpace(msg.Result.Insights.Coverage) != "" {
				cov = msg.Result.Insights.Coverage
			}
			m.statusMsg = fmt.Sprintf("⏱ Causality for %s [%s] — press W to hide", msg.BeadID, cov)
			m.statusIsError = false
		}

	case CassHealthMsg:
		// V can start before the startup probe returns. Keep the detector
		// already used by that lookup instead of replacing it underneath it.
		if m.cassDetector == nil {
			m.cassDetector = msg.Detector
		}
		if m.cassStatus == cass.StatusUnknown || m.cassDetector == msg.Detector {
			m.cassStatus = msg.Status
		}
		if m.cassStatus == cass.StatusHealthy {
			m.ensureCassCorrelator()
		}
		return m, tea.Batch(cmds...)

	case cassPrefetchTickMsg:
		if msg.gen != m.cassPrefetchGen || m.cassStatus != cass.StatusHealthy {
			return m, nil
		}
		if m.cassRequest != nil || m.cassPrefetchBlocked() {
			if m.cassPrefetchLastID == msg.beadID {
				m.cassPrefetchLastID = ""
			}
			return m, nil
		}
		issuePtr := m.focusedIssueForSessions()
		if issuePtr == nil || issuePtr.ID != msg.beadID {
			if m.cassPrefetchLastID == msg.beadID {
				m.cassPrefetchLastID = ""
			}
			return m, nil
		}
		m.ensureCassCorrelator()
		if m.cassCorrelator == nil || m.cassCorrelator.GetCached(issuePtr.ID) != nil {
			return m, nil
		}
		if m.cassPrefetchCancel != nil {
			m.cassPrefetchCancel()
		}
		ctx, cancel := context.WithTimeout(context.Background(), min(cassLookupBudget(), 3*time.Second))
		m.cassPrefetchCancel = cancel
		issue := issuePtr.Clone()
		correlator := m.cassCorrelator
		gen := msg.gen
		return m, func() tea.Msg {
			defer cancel()
			if ctx.Err() != nil {
				return cassPrefetchDoneMsg{gen: gen, beadID: issue.ID}
			}
			res := correlator.Correlate(ctx, &issue)
			return cassPrefetchDoneMsg{gen: gen, beadID: issue.ID, result: res}
		}

	case cassPrefetchDoneMsg:
		if msg.gen == m.cassPrefetchGen {
			m.cassPrefetchCancel = nil
			if len(msg.result.TopSessions) > 0 {
				m.historyView.SetSessionsForBead(msg.beadID, msg.result.TopSessions)
				if m.isSplitView || m.showDetails {
					if sel, ok := m.list.SelectedItem().(IssueItem); ok && sel.Issue.ID == msg.beadID {
						m.updateViewportContent()
					}
				}
			}
		}
		return m, nil

	case cassSessionsLoadedMsg:
		if !m.cassLookupIsCurrent(msg.request) {
			return m, nil
		}
		m.cancelCassLookup()
		m.cassStatus = msg.status
		if msg.status != cass.StatusHealthy && msg.status != cass.StatusNeedsIndex {
			m.statusMsg = "⚠️ cass not available (install it for session correlation)"
			m.statusIsError = false
			return m, nil
		}
		if len(msg.result.TopSessions) == 0 {
			switch {
			case msg.result.TimedOut:
				// Not "no sessions": the searches did not finish (#212).
				m.statusMsg = fmt.Sprintf("⚠️ Session lookup timed out after %s (BV_CASS_SEARCH_TIMEOUT_MS); press V to retry", msg.request.budget)
			case msg.result.Error != "":
				m.statusMsg = "⚠️ Session lookup incomplete; press V to retry"
			default:
				m.statusMsg = "No correlated sessions found for " + msg.request.beadID
			}
			// Keep background prefetch suppressed for this bead until cursor moves or user retries with V.
			m.cassPrefetchLastID = msg.request.beadID
			m.statusIsError = false
			return m, nil
		}
		m.historyView.SetSessionsForBead(msg.request.beadID, msg.result.TopSessions)
		if m.isSplitView || m.showDetails {
			if sel, ok := m.list.SelectedItem().(IssueItem); ok && sel.Issue.ID == msg.request.beadID {
				m.updateViewportContent()
			}
		}
		if msg.result.Error != "" {
			m.statusMsg = "⚠️ Session lookup incomplete; showing available matches"
			m.statusIsError = false
		}
		m.recordSavedViewFocus()
		m.cassModal = NewCassSessionModalWithOptions(msg.request.beadID, msg.result, m.theme, CassSessionModalOptions{
			LocalID:      msg.request.localID,
			Workspace:    msg.request.issueWorkspace,
			ReferenceNow: m.referenceNow,
		})
		m.cassModal.SetSize(m.width, m.height)
		m.showCassModal = true
		m.cassReturnFocus = msg.request.focus
		m.focused = m.restoreTopModalOrListFocus()
		return m, nil

	case AgentFileCheckMsg:
		// AGENTS.md integration check (bv-i8dk)
		if msg.ShouldPrompt && msg.FilePath != "" {
			m.recordSavedViewFocus()
			m.showAgentPrompt = true
			if msg.IsUpgrade {
				m.agentPromptModal = NewAgentUpgradePromptModal(msg.FilePath, msg.FileType, msg.ExistingVersion, m.theme)
			} else {
				m.agentPromptModal = NewAgentPromptModal(msg.FilePath, msg.FileType, m.theme)
			}
			m.resizeAgentPromptModal()
			m.focused = m.restoreTopModalOrListFocus()
		}

	case CapsLockTimerExpiredMsg:
		if m.capsLockTracker != nil && m.capsLockTracker.HandleTimerExpired() == TriggerFullTutorial {
			if !m.showTutorial && !m.isTextInputActive() && !m.showQuitConfirm {
				m.openFullTutorialFromFocus(m.focused)
			}
		}
		return m, nil

	case ShowTutorialMsg:
		if m.capsLockTracker != nil {
			m.capsLockTracker.Reset()
		}
		if msg.ContextOnly {
			ctx := msg.Context
			if ctx == "" {
				ctx = string(m.CurrentContext())
			}
			m.openContextTutorialWithContext(m.focused, ctx)
		} else {
			m.openFullTutorialFromFocus(m.focused)
		}
		return m, nil

	case SnapshotReadyMsg:
		// Background worker has a new snapshot ready (bv-m7v8)
		// This is the atomic pointer swap - O(1), sub-microsecond
		if msg.Snapshot == nil {
			if m.backgroundWorker != nil {
				return m, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker)
			}
			return m, nil
		}
		if msg.Snapshot == m.snapshot {
			if m.backgroundWorker != nil {
				return m, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker)
			}
			return m, nil
		}
		if m.rejectWorkerGeneration(msg.WorkerGeneration) {
			msg.Snapshot.releasePooledIssues()
			if m.backgroundWorker != nil {
				return m, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker)
			}
			return m, nil
		}
		if (m.lastAppliedSnapshotVer != 0 && msg.SnapshotVer == 0) ||
			(msg.SnapshotVer != 0 && msg.SnapshotVer <= m.lastAppliedSnapshotVer) {
			msg.Snapshot.releasePooledIssues()
			if m.backgroundWorker != nil {
				return m, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker)
			}
			return m, nil
		}
		if msg.SnapshotVer != 0 {
			m.lastAppliedSnapshotVer = msg.SnapshotVer
		}
		m.acceptWorkerGeneration(msg.WorkerGeneration)

		firstSnapshot := m.snapshotInitPending && m.snapshot == nil
		m.snapshotInitPending = false

		// Clear ephemeral overlays tied to old data

		// Exit time-travel mode if active (file changed, show current state)
		if m.timeTravelMode {
			m.timeTravelMode = false
			m.timeTravelDiff = nil
			m.timeTravelModMap = nil
			m.timeTravelSince = ""
			m.timeTravelDensityDelta = 0
			m.newIssueIDs = nil
			m.closedIssueIDs = nil
			m.modifiedIssueIDs = nil
			m.reopenedIssueIDs = nil
			m.tree.SetReadOnly(m.beadsPath == "" || strings.HasPrefix(strings.TrimSpace(m.beadsPath), "git:"))
		}

		listFilterActive := m.list.FilterState() != list.Unfiltered
		listFilterTerm := m.list.FilterInput.Value()
		selectedID := m.selectedListIssueID(listFilterActive, listFilterTerm)
		underlyingFocus := m.effectiveUnderlyingFocus()

		// Preserve board selection by issue ID (bv-6n4c).
		var boardSelectedID string
		if underlyingFocus == focusBoard {
			if sel := m.board.SelectedIssue(); sel != nil {
				boardSelectedID = sel.ID
			}
		}

		oldSnapshot := m.snapshot

		// Swap snapshot pointer
		m.snapshot = msg.Snapshot
		if !m.workspaceMode && msg.Snapshot.beadsPath != "" && msg.Snapshot.beadsPath != m.beadsPath {
			m.beadsPath = msg.Snapshot.beadsPath
			m.tree.SetBeadsDir(filepath.Dir(m.beadsPath))
		}
		if m.instanceLock != nil {
			m.instanceLock.Refresh()
		}
		switch {
		case msg.Snapshot.AuthorityHash != "":
			m.authorityHash = msg.Snapshot.AuthorityHash
		case msg.Snapshot.DataHash != "":
			m.authorityHash = msg.Snapshot.DataHash
		default:
			m.authorityHash = analysis.ComputeDataHash(msg.Snapshot.Issues)
		}
		if msg.Snapshot.SourceDegradedKnown {
			m.sourceDegraded = msg.Snapshot.SourceDegraded
		}
		m.authorityIncomplete = m.sourceDegraded || !msg.Snapshot.AuthorityComplete || msg.Snapshot.LoadWarningCount > 0
		if m.pendingTrackerRefresh == nil {
			m.sourceStaleReason = ""
		}
		if m.backgroundWorker != nil {
			latencyStart := msg.FileChangeAt
			if latencyStart.IsZero() {
				latencyStart = msg.SentAt
			}
			if !latencyStart.IsZero() {
				m.backgroundWorker.recordUIUpdateLatency(time.Since(latencyStart))
			}
		}

		// Update legacy fields for backwards compatibility during migration
		// Eventually these will be removed when all code reads from snapshot
		m.cancelOwnedAnalysis()
		m.issues = msg.Snapshot.Issues
		m.issueMap = msg.Snapshot.IssueMap
		m.analyzer = msg.Snapshot.Analyzer
		m.analysis = msg.Snapshot.Analysis
		reloadedWeights, reloadedFeedbackSummary := loadFeedbackForBeadsPath(m.beadsPath)
		m.feedbackSummary = reloadedFeedbackSummary
		feedbackGoverns := strings.TrimSpace(m.beadsPath) != "" && !isHistoricalGitBeadsPath(m.beadsPath) && !msg.Snapshot.explicitWeights
		desiredWeights := analysis.DefaultWeights()
		if reloadedWeights != nil {
			desiredWeights = *reloadedWeights
		}
		weightsDiverged := feedbackGoverns && m.analyzer != nil && triageWeightsDiffer(m.analyzer.Weights(), desiredWeights)
		if m.candidateIDs != nil || !m.referenceNow.IsZero() || weightsDiverged {
			// The worker owns its analyzer. Bind a UI-owned analyzer to the
			// fresh authority without mutating analysis still used off-thread.
			m.analyzer = analysis.NewAnalyzer(m.issues)
			if msg.Snapshot.Analyzer != nil {
				m.analyzer.RestoreScoring(msg.Snapshot.Analyzer.CaptureScoring())
			}
			if !m.referenceNow.IsZero() {
				m.analyzer.SetNow(m.referenceNow)
			}
			if msg.Snapshot.Analyzer != nil {
				m.analyzer.SetReadinessScope(applyTUINotReadyLabels(msg.Snapshot.Analyzer.Readiness()), m.candidateIDs)
			} else {
				m.analyzer.SetReadinessScope(newTUIReadinessIndex(m.issues), m.candidateIDs)
			}
			if feedbackGoverns {
				m.analyzer.SetWeights(desiredWeights)
			}
		}
		m.graphView.SetAnalyzer(m.analyzer, m.analysisReferenceTime)
		if m.candidateIDs != nil || !m.referenceNow.IsZero() {
			cOpen, cReady, cBlocked, cClosed := 0, 0, 0, 0
			readiness := m.analyzer.Readiness()
			readyNow := m.analysisReferenceTime()
			for i := range m.issues {
				issue := &m.issues[i]
				if m.candidateIDs != nil && !m.candidateIDs[issue.ID] {
					continue
				}
				if isClosedLikeStatus(issue.Status) {
					cClosed++
					continue
				}
				cOpen++
				if issue.Status == model.StatusBlocked {
					cBlocked++
				}
				if m.analyzer.IsCandidate(issue.ID) && readiness.Ready(issue.ID, readyNow) {
					cReady++
				}
			}
			m.countOpen = cOpen
			m.countReady = cReady
			m.countBlocked = cBlocked
			m.countClosed = cClosed
		} else {
			m.countOpen = msg.Snapshot.CountOpen
			m.countReady = msg.Snapshot.CountReady
			m.countBlocked = msg.Snapshot.CountBlocked
			m.countClosed = msg.Snapshot.CountClosed
		}
		oldPooled := m.pooledIssues
		m.pooledIssues = nil
		// Preserve existing triage data unless the snapshot has Phase 2 results.
		// Avoid flicker when Phase 1 snapshots arrive without triage data.
		if m.candidateIDs != nil || !m.referenceNow.IsZero() || weightsDiverged {
			m.refreshScopedTriageData()
		} else if msg.Snapshot.IsPhase2Ready() || len(msg.Snapshot.TriageScores) > 0 {
			m.triageScores = msg.Snapshot.TriageScores
			m.triageReasons = msg.Snapshot.TriageReasons
			m.unblocksMap = msg.Snapshot.UnblocksMap
			m.quickWinSet = msg.Snapshot.QuickWinSet
			m.blockerSet = msg.Snapshot.BlockerSet
		}

		// Clear caches that need recomputation. Priority hints are pruned in
		// place (#217) so Board and Insights, which share the map, drop stale
		// entries without the detail pane flashing empty until Phase 2.
		m.labelHealthCached = false
		m.attentionCached = false
		m.priorityHints = retainPriorityHintsForReload(m.priorityHints, m.issueMap)
		m.scopedRiskCache = nil
		if m.labelDrilldownCache == nil {
			m.labelDrilldownCache = make(map[string][]model.Issue)
		} else {
			clear(m.labelDrilldownCache)
		}

		// Alerts are derived while the immutable snapshot is built, off the UI loop,
		// except when candidateIDs scope the UI view (where global alerts must be
		// recomputed against the candidate-scoped analyzer).
		if m.dismissedAlerts == nil {
			m.dismissedAlerts = make(map[string]bool)
		} else {
			clear(m.dismissedAlerts)
		}
		if m.candidateIDs != nil || !m.referenceNow.IsZero() || m.workspaceMode ||
			m.scopeLabelFilter != "" || m.scopeRepoFilter != "" || m.scopeGraphRoot != "" ||
			m.scopeRecipeFilter != "" || m.activeRecipe != nil || m.isExplicitDB || m.asOfRevision != "" {
			m.alerts, m.alertsSkippedChecks, m.alertsCritical, m.alertsWarning, m.alertsInfo = computeAlertsDetailedWithOptions(m.issues, m.analysis, m.analyzer, m.alertOptions())
		} else {
			m.alerts = msg.Snapshot.alerts
			m.alertsSkippedChecks = msg.Snapshot.alertsSkippedChecks
			m.alertsCritical = msg.Snapshot.alertsCritical
			m.alertsWarning = msg.Snapshot.alertsWarning
			m.alertsInfo = msg.Snapshot.alertsInfo
		}
		m.cancelCassPrefetch()
		m.recomputeVisibleAlertCounts()
		m.showAlertsPanel = false

		// Invalidate every async semantic result from the previous dataset before
		// scheduling current-generation replacements and syncing board telemetry (P24A-7).
		m.beginSemanticDatasetUpdate()
		m.syncBoardReadinessAndFullIssues()
		if historyCmd := m.startHistoryLoad(); historyCmd != nil {
			cmds = append(cmds, historyCmd)
		}
		if m.semanticHybridEnabled {
			if hybridCmd := m.startSemanticHybridBuild(); hybridCmd != nil {
				cmds = append(cmds, hybridCmd)
			}
		}

		// Regenerate sub-views (Phase 1 data; Phase 2 will update via Phase2ReadyMsg)
		if underlyingFocus == focusInsights || (m.workspaceMode && m.activeRepos != nil) {
			m.rebuildInsightsPanel()
		} else {
			panelIns := m.snapshot.GetInsights()
			if !m.canReuseSnapshotInsights(m.snapshot) && m.analysis != nil {
				panelIns = m.generateModelInsights(m.analysis, len(m.issues))
			}
			m.insightsPanel.SetInsights(panelIns)
			m.insightsPanel.SetIssueMap(m.issueMap)
			m.insightsPanel.SetReadiness(m.exportReadiness())
			m.insightsPanel.SetWhatIfBatch(m.listWhatIfBatchSet, m.listWhatIfBatchResult)
			m.insightsPanel.SetAdvancedInsights(nil)
			m.insightsPanel.SetGlobalCapacity(nil)
			m.insightsPanel.SetFeedbackSummary(m.feedbackSummary)
			m.insightsPanel.ClampSelections()
			bodyHeight := m.height - 1
			if bodyHeight < 5 {
				bodyHeight = 5
			}
			m.insightsPanel.SetSize(m.mainContentWidth(), bodyHeight)
		}

		// Update list/board/graph views while preserving the current recipe/filter state.
		var listRefilterCmd tea.Cmd
		snapshotMatchesActiveRecipe := (m.activeRecipe == nil && msg.Snapshot.RecipeName == "") ||
			(m.activeRecipe != nil &&
				msg.Snapshot.RecipeName == m.activeRecipe.Name &&
				msg.Snapshot.RecipeHash == recipeFingerprint(m.activeRecipe))

		if m.activeRecipe != nil {
			// If the snapshot already includes recipe filtering/sorting AND no workspace
			// repo filter, candidate scope, feedback weight divergence, or custom reference clock is active, use it directly (bv-cwwd).
			if (!m.workspaceMode || m.activeRepos == nil) && m.candidateIDs == nil && m.referenceNow.IsZero() && !weightsDiverged && snapshotMatchesActiveRecipe {
				filteredItems := make([]list.Item, 0, len(msg.Snapshot.ListItems))
				filteredIssues := make([]model.Issue, 0, len(msg.Snapshot.ListItems))
				recipeIDs := make(map[string]bool, len(msg.Snapshot.ListItems))

				for _, item := range msg.Snapshot.ListItems {
					issue := item.Issue
					if m.candidateIDs != nil {
						item = m.itemWithTriage(item)
					}
					if m.activeRecipe.Filters.Actionable != nil && !m.analyzer.IsCandidate(issue.ID) {
						continue
					}

					// Workspace repo filter (nil = all repos)
					if m.workspaceMode && m.activeRepos != nil {
						repoKey := strings.ToLower(item.RepoPrefix)
						if repoKey != "" && !m.activeRepos[repoKey] {
							continue
						}
					}

					recipeIDs[issue.ID] = true
					filteredItems = append(filteredItems, item)
					filteredIssues = append(filteredIssues, issue)
				}
				m.activeRecipeIssueIDs = recipeIDs
				if m.sortMode != SortDefault {
					m.sortFilteredItems(filteredItems, filteredIssues)
				}

				listRefilterCmd = m.setListItems(filteredItems)
				if m.sortMode == SortDefault && !m.recipeGroupingActive() && len(filteredItems) == len(msg.Snapshot.ListItems) {
					m.installSnapshotSemanticDocuments(msg.Snapshot.semanticIDs, msg.Snapshot.semanticDocs)
				}
				m.board.SetIssues(filteredIssues)
				m.refreshRecipeMetrics()
				m.updateListDelegate()

				recipeIns := analysis.Insights{}
				if m.analysis != nil {
					recipeIns = m.generateModelInsights(m.analysis, len(filteredIssues))
				}
				m.graphView.SetIssues(filteredIssues, &recipeIns)

				m.currentFilter = "recipe:" + m.activeRecipe.Name

				// Keep selection in bounds
				if visible := len(m.list.VisibleItems()); visible > 0 && m.list.Index() >= visible {
					m.list.Select(0)
				}
			} else {
				m.applyRecipe(m.activeRecipe)
			}
		} else if !snapshotMatchesActiveRecipe {
			// Snapshot was built for a recipe that has since been cleared.
			// Never consume stale recipe-filtered/truncated msg.Snapshot.ListItems;
			// rebuild List, Board, and Graph directly from m.issues.
			if strings.HasPrefix(m.currentFilter, "recipe:") {
				m.currentFilter = "all"
			}
			m.applyFilter()
			if !listFilterActive && selectedID != "" {
				m.selectVisibleListItemByID(selectedID)
			}
			if visible := len(m.list.VisibleItems()); visible > 0 && m.list.Index() >= visible {
				m.list.Select(0)
			}
		} else {
			fastDefaultView := (m.currentFilter == "" || m.currentFilter == "all") &&
				m.sortMode == SortDefault &&
				m.candidateIDs == nil &&
				m.referenceNow.IsZero() &&
				!weightsDiverged &&
				(!m.workspaceMode || m.activeRepos == nil) &&
				len(msg.Snapshot.listModelItems) == len(msg.Snapshot.ListItems) &&
				msg.Snapshot.BoardState != nil && msg.Snapshot.GetGraphLayout() != nil
			if fastDefaultView {
				listRefilterCmd = m.installSnapshotListItems(msg.Snapshot)
				m.installSnapshotSemanticDocuments(msg.Snapshot.semanticIDs, msg.Snapshot.semanticDocs)
				m.board.SetSnapshot(msg.Snapshot)
				m.graphView.SetSnapshot(msg.Snapshot)
				m.graphView.SetAnalyzer(m.analyzer, m.analysisReferenceTime)
				if !listFilterActive && selectedID != "" {
					if index, ok := msg.Snapshot.listIndexByID[selectedID]; ok {
						m.list.Select(index)
					}
				}
			} else {
				var filteredItems []list.Item
				var filteredIssues []model.Issue

				filteredItems = make([]list.Item, 0, len(msg.Snapshot.ListItems))
				filteredIssues = make([]model.Issue, 0, len(msg.Snapshot.ListItems))
				filterNow := m.analysisReferenceTime()

				for _, item := range msg.Snapshot.ListItems {
					issue := item.Issue
					if m.candidateIDs != nil || !m.referenceNow.IsZero() || weightsDiverged {
						item = m.itemWithTriage(item)
					}

					// Workspace repo filter (nil = all repos)
					if m.workspaceMode && m.activeRepos != nil {
						repoKey := strings.ToLower(item.RepoPrefix)
						if repoKey != "" && !m.activeRepos[repoKey] {
							continue
						}
					}

					include := false
					switch m.currentFilter {
					case "", "all":
						include = true
					case "open":
						include = !isClosedLikeStatus(issue.Status)
					case "closed":
						include = isClosedLikeStatus(issue.Status)
					case "ready":
						include = m.analyzer.IsCandidate(issue.ID) && m.analyzer.Readiness().Ready(issue.ID, filterNow)
					default:
						if strings.HasPrefix(m.currentFilter, "label:") {
							label := strings.TrimPrefix(m.currentFilter, "label:")
							for _, l := range issue.Labels {
								if l == label {
									include = true
									break
								}
							}
						} else if strings.HasPrefix(m.currentFilter, "recipe:") {
							if m.activeRecipe == nil {
								include = true
							} else {
								ids := m.ensureActiveRecipeIssueIDs()
								include = ids[issue.ID]
							}
						}
					}

					if include {
						filteredItems = append(filteredItems, item)
						filteredIssues = append(filteredIssues, issue)
					}
				}

				m.sortFilteredItems(filteredItems, filteredIssues)
				listRefilterCmd = m.setListItems(filteredItems)
				if m.snapshot != nil && m.snapshot.RecipeName == "" && m.snapshot.BoardState != nil && (!m.workspaceMode || m.activeRepos == nil) && len(filteredIssues) == len(m.snapshot.Issues) {
					m.board.SetSnapshot(m.snapshot)
				} else {
					m.board.SetIssues(filteredIssues)
				}
				if m.snapshot != nil && m.snapshot.RecipeName == "" && m.snapshot.GetGraphLayout() != nil && m.canReuseSnapshotInsights(m.snapshot) && len(filteredIssues) == len(m.snapshot.Issues) {
					m.graphView.SetSnapshot(m.snapshot)
				} else {
					ins := m.snapshot.GetInsights()
					if !m.canReuseSnapshotInsights(m.snapshot) && m.analysis != nil {
						ins = m.generateModelInsights(m.analysis, len(filteredIssues))
					}
					m.graphView.SetIssues(filteredIssues, &ins)
				}

				// Restore selection if possible
				if !listFilterActive && selectedID != "" {
					m.selectVisibleListItemByID(selectedID)
				}

				// Keep selection in bounds
				if visible := len(m.list.VisibleItems()); visible > 0 && m.list.Index() >= visible {
					m.list.Select(0)
				}
			}
		}

		// Restore selection in recipe mode (applyRecipe rebuilds list items)
		if m.activeRecipe != nil && !listFilterActive && selectedID != "" {
			m.selectVisibleListItemByID(selectedID)
		}
		if listFilterActive && listRefilterCmd != nil {
			cmds = append(cmds, m.prepareSnapshotListFilterCmd(
				msg.Snapshot,
				listFilterTerm,
				selectedID,
				listRefilterCmd,
			))
		} else if listFilterActive && !m.selectVisibleListItemByID(selectedID) && len(m.list.VisibleItems()) > 0 {
			m.list.Select(0)
		}

		// Restore board selection after SetIssues/applyRecipe rebuilds columns (bv-6n4c).
		if boardSelectedID != "" {
			_ = m.board.SelectIssueByID(boardSelectedID)
		}
		m.syncListWhatIfBatch()
		m.updateListDelegate()

		// If the tree view is active or already built, rebuild it from the new snapshot
		// while preserving user state (selection + persisted expand/collapse) and repo scope (bv-6n4c).
		if m.isTreeView || underlyingFocus == focusTree || m.tree.IsBuilt() {
			m.refreshTreeView()
		}
		if underlyingFocus == focusFlowMatrix {
			m.refreshFlowMatrix()
		}
		if underlyingFocus == focusAttention {
			m.refreshAttentionView()
		}
		if m.isActionableView || underlyingFocus == focusActionable {
			m.refreshActionableView()
		}
		if m.isSprintView || underlyingFocus == focusSprint {
			m.sprintViewText = m.renderSprintDashboard()
		}
		m.refreshLabelViews(underlyingFocus)

		// Refresh detail pane if visible
		if m.isSplitView || m.showDetails || (m.isTreeView && m.treeDetailsEnabled) || (underlyingFocus == focusFlowMatrix && m.flowDetailID != "") {
			m.updateViewportContent()
		}
		if oldSnapshot != nil && oldSnapshot.hasPooledIssues() {
			go oldSnapshot.releasePooledIssues()
		}
		if len(oldPooled) > 0 {
			go loader.ReturnIssuePtrsToPool(oldPooled)
		}

		// Keep semantic index current when enabled.
		if m.semanticSearchEnabled {
			if indexCmd := m.startSemanticIndexBuild(); indexCmd != nil {
				cmds = append(cmds, indexCmd)
			}
		}

		// Reload sprints (bv-161)
		m.reloadSprintsFromDisk(underlyingFocus)

		if firstSnapshot {
			// For the initial background snapshot, avoid flashing "Reloaded" at startup.
			if msg.Snapshot.LoadWarningCount > 0 {
				m.statusMsg = fmt.Sprintf("Loaded %d issues (%d warnings)", len(m.issues), msg.Snapshot.LoadWarningCount)
			} else {
				m.statusMsg = ""
			}
		} else if msg.Snapshot.LoadWarningCount > 0 {
			m.statusMsg = fmt.Sprintf("Reloaded %d issues (%d warnings)", len(m.issues), msg.Snapshot.LoadWarningCount)
		} else {
			m.statusMsg = fmt.Sprintf("Reloaded %d issues", len(m.issues))
		}
		m.statusIsError = false

		// Wait for Phase 2 if not ready
		if msg.Snapshot.Analysis != nil {
			cmds = append(cmds, m.preparePhase2Cmd())
		}

		if m.backgroundWorker != nil {
			cmds = append(cmds, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker))
		}

		return m, tea.Batch(cmds...)

	case SnapshotErrorMsg:
		// Background worker encountered an error loading/processing data
		// If recoverable, we'll try again on next file change.
		if m.rejectWorkerGeneration(msg.WorkerGeneration) {
			if m.backgroundWorker != nil {
				cmds = append(cmds, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker))
			}
			return m, tea.Batch(cmds...)
		}
		m.acceptWorkerGeneration(msg.WorkerGeneration)
		if m.snapshotInitPending && m.snapshot == nil {
			m.snapshotInitPending = false
		}
		if msg.Err != nil {
			if msg.Recoverable {
				m.statusMsg = fmt.Sprintf("Background reload error (will retry): %v", msg.Err)
			} else {
				m.statusMsg = fmt.Sprintf("Background reload error: %v", msg.Err)
			}
			m.sourceStaleReason = m.statusMsg
			m.statusIsError = true
		}
		if !msg.Recoverable {
			failedWorker := m.backgroundWorker
			m.backgroundWorker = nil
			if failedWorker != nil {
				failedWorker.Stop()
			}
			if m.watcher == nil && (m.sourceReload == nil || m.allowBackgroundAutoPromote) && m.beadsPath != "" && !strings.HasPrefix(strings.TrimSpace(m.beadsPath), "git:") {
				if w, wErr := watcher.NewWatcher(m.beadsPath, watcher.WithDebounceDuration(200*time.Millisecond)); wErr == nil {
					if sErr := w.Start(); sErr == nil {
						m.watcher = w
						m.syncInternalWatchedPath()
						return m, WatchFileCmd(m.watcher)
					}
				}
			}
			m.syncInternalWatchedPath()
			return m, nil
		}
		if m.backgroundWorker != nil {
			cmds = append(cmds, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker))
		}
		return m, tea.Batch(cmds...)

	case FileChangedMsg:
		if m.pendingTrackerRefresh != nil {
			return m, m.retryEditorExport()
		}
		if msg.source != nil {
			if m.sourceReload == nil || msg.sourceVersion != m.sourceVersion || msg.request != m.sourceReloadRequest {
				return m, nil
			}
			m.sourceReloadCancel = nil
		}
		// In background mode the BackgroundWorker owns file watching and snapshot building,
		// while external sidecar/sibling watchers (e.g. sprints.jsonl or SQLite WAL) still deliver FileChangedMsg.
		// Only bypass sourceReloadCmd when no explicit sourceReload is set OR when this session
		// explicitly opted into background auto-promotion (where BackgroundWorker owns sourceReload).
		if m.backgroundWorker != nil && m.backgroundWorker.State() != WorkerStopped && msg.source == nil &&
			(m.sourceReload == nil || m.allowBackgroundAutoPromote) {
			m.reloadSprintsFromDisk(m.effectiveUnderlyingFocus())
			m.backgroundWorker.TriggerRefresh()
			if m.watcher != nil {
				cmds = append(cmds, WatchFileCmd(m.watcher))
			}
			return m, tea.Batch(cmds...)
		}
		// File changed on disk - reload issues and recompute analysis.
		if msg.source == nil && m.sourceReload != nil {
			return m, m.sourceReloadCmd()
		}
		if m.backgroundWorker != nil && m.backgroundWorker.State() == WorkerStopped {
			m.backgroundWorker = nil
			m.syncInternalWatchedPath()
		}
		if (m.beadsPath == "" || isHistoricalGitBeadsPath(m.beadsPath)) && msg.source == nil {
			// Re-start watch for next change
			if m.watcher != nil {
				cmds = append(cmds, WatchFileCmd(m.watcher))
			}
			return m, tea.Batch(cmds...)
		}
		reloadStart := time.Now()
		profileRefresh := debug.Enabled()
		var refreshTimings map[string]time.Duration
		recordTiming := func(name string, d time.Duration) {
			if !profileRefresh {
				return
			}
			if refreshTimings == nil {
				refreshTimings = make(map[string]time.Duration, 12)
			}
			refreshTimings[name] = d
			debug.LogTiming("refresh."+name, d)
		}
		if profileRefresh {
			debug.Log("refresh: file change detected path=%s", m.beadsPath)
		}

		// Clear ephemeral overlays tied to old data

		// Exit time-travel mode if active (file changed, show current state)
		if m.timeTravelMode {
			m.timeTravelMode = false
			m.timeTravelDiff = nil
			m.timeTravelModMap = nil
			m.timeTravelSince = ""
			m.timeTravelDensityDelta = 0
			m.newIssueIDs = nil
			m.closedIssueIDs = nil
			m.modifiedIssueIDs = nil
			m.reopenedIssueIDs = nil
			m.tree.SetReadOnly(m.beadsPath == "" || strings.HasPrefix(strings.TrimSpace(m.beadsPath), "git:"))
		}

		// Reload issues from disk
		// Use custom warning handler to prevent stderr pollution during TUI render (bv-fix)
		var reloadWarnings []string
		var loadStart time.Time
		if profileRefresh {
			loadStart = time.Now()
		}
		var loadedIssues reloadIssueData
		var err error
		if msg.source != nil {
			err = msg.err
			loadedIssues.Issues = issuesWithoutTombstones(msg.source.Issues)
			loadedIssues.Authority = msg.source.Authority
			if loadedIssues.Authority == nil {
				loadedIssues.Authority = newTUIReadinessIndex(msg.source.Issues)
			} else {
				loadedIssues.Authority = applyTUINotReadyLabels(loadedIssues.Authority)
			}
			reloadWarnings = msg.source.Warnings
		} else {
			loadedIssues, err = loadIssuesForReloadWithDegraded(m.beadsPath, loader.ParseOptions{
				WarningHandler: func(msg string) {
					reloadWarnings = append(reloadWarnings, msg)
				},
				BufferSize: envMaxLineSizeBytes(),
			}, m.sourceDegraded)
		}
		if profileRefresh {
			loadDur := time.Since(loadStart)
			if msg.source != nil {
				loadDur += msg.source.ReloadDuration
			}
			recordTiming("load_issues", loadDur)
		}
		if err != nil {
			m.statusMsg = fmt.Sprintf("Reload error: %v", err)
			m.sourceStaleReason = m.statusMsg
			m.statusIsError = true
			// Re-start watch for next change
			if m.watcher != nil {
				cmds = append(cmds, WatchFileCmd(m.watcher))
			}
			return m, tea.Batch(cmds...)
		}
		m.sourceStaleReason = ""
		if msg.source != nil {
			m.authorityHash = analysis.ComputeDataHash(msg.source.Issues)
			if msg.source.Workspace != nil {
				activeRepos := m.activeRepos
				m.EnableWorkspaceMode(*msg.source.Workspace)
				m.activeRepos = activeRepos
			}
			if !m.workspaceMode && msg.source.SourcePath != "" {
				prevPath := m.beadsPath
				m.beadsPath = msg.source.SourcePath
				if isHistoricalGitBeadsPath(m.beadsPath) {
					m.SetAsOfRevision(gitRevisionFromBeadsPath(m.beadsPath))
					m.tree.SetBeadsDir("")
					m.tree.SetReadOnly(true)
					if m.instanceLock != nil {
						m.instanceLock.Release()
						m.instanceLock = nil
					}
					if m.backgroundWorker != nil {
						m.backgroundWorker.Stop()
						m.backgroundWorker = nil
					}
					if m.watcher != nil {
						m.watcher.Stop()
						m.watcher = nil
					}
					m.syncInternalWatchedPath()
				} else {
					m.tree.SetBeadsDir(filepath.Dir(m.beadsPath))
					m.tree.SetReadOnly(false)
					if prevPath != m.beadsPath {
						if m.backgroundWorker != nil && !strings.HasSuffix(strings.ToLower(m.beadsPath), ".jsonl") {
							m.backgroundWorker.Stop()
							m.backgroundWorker = nil
						}
						if m.watcher != nil {
							if w, wErr := watcher.NewWatcher(m.beadsPath, watcher.WithDebounceDuration(200*time.Millisecond)); wErr == nil {
								if sErr := w.Start(); sErr == nil {
									m.watcher.Stop()
									m.watcher = w
								}
							}
						}
						m.syncInternalWatchedPath()
					}
				}
			}
			m.sourceDegraded = msg.source.SourceDegraded
			m.authorityIncomplete = msg.source.AuthorityIncomplete || msg.source.SourceDegraded
			m.candidateIDs = maps.Clone(msg.source.CandidateIDs)
			m.scopeLabelFilter = strings.TrimSpace(msg.source.LabelFilter)
			m.scopeRepoFilter = strings.TrimSpace(msg.source.RepoFilter)
		} else {
			m.authorityHash = loadedIssues.AuthorityHash
			m.authorityIncomplete = m.sourceDegraded || !loadedIssues.AuthorityComplete || len(reloadWarnings) > 0
		}
		if m.instanceLock != nil {
			m.instanceLock.Refresh()
		}
		// A synchronous reload after background mode stops must not retain the
		// previous worker snapshot. Its later Phase 2 completion would otherwise
		// clone stale list/tree/board surfaces through DataSnapshot.WithPhase2
		// while pairing them with the newly loaded issues and analysis.
		oldSnapshot := m.snapshot
		m.snapshot = nil
		oldPooled := m.pooledIssues
		m.pooledIssues = loadedIssues.PoolRefs
		newIssues := loadedIssues.Issues

		// Store the active query and selected issue so the asynchronous list
		// refilter can restore the same visible row after the reload.
		listFilterActive := m.list.FilterState() != list.Unfiltered
		listFilterTerm := m.list.FilterInput.Value()
		selectedID := m.selectedListIssueID(listFilterActive, listFilterTerm)
		var boardSelectedID string
		if sel := m.board.SelectedIssue(); sel != nil {
			boardSelectedID = sel.ID
		}

		// Apply default sorting (Open first, Priority, Date)
		var sortStart time.Time
		if profileRefresh {
			sortStart = time.Now()
		}
		sort.Slice(newIssues, func(i, j int) bool {
			iClosed := isClosedLikeStatus(newIssues[i].Status)
			jClosed := isClosedLikeStatus(newIssues[j].Status)
			if iClosed != jClosed {
				return !iClosed
			}
			if newIssues[i].Priority != newIssues[j].Priority {
				return newIssues[i].Priority < newIssues[j].Priority
			}
			if !newIssues[i].CreatedAt.Equal(newIssues[j].CreatedAt) {
				return newIssues[i].CreatedAt.After(newIssues[j].CreatedAt)
			}
			return newIssues[i].ID < newIssues[j].ID
		})
		if profileRefresh {
			recordTiming("sort_issues", time.Since(sortStart))
		}

		// Recompute analysis (async Phase 1/Phase 2) with caching
		m.issues = newIssues
		m.beginSemanticDatasetUpdate()
		if historyCmd := m.startHistoryLoad(); historyCmd != nil {
			cmds = append(cmds, historyCmd)
		}
		var analysisStart time.Time
		if profileRefresh {
			analysisStart = time.Now()
		}
		cachedAnalyzer := analysis.NewCachedAnalyzer(newIssues, nil)
		m.analyzer = cachedAnalyzer.Analyzer
		if !m.referenceNow.IsZero() {
			m.analyzer.SetNow(m.referenceNow)
		}
		m.analyzer.SetReadinessScope(loadedIssues.Authority, m.candidateIDs)
		reloadedWeights, reloadedFeedbackSummary := loadFeedbackForBeadsPath(m.beadsPath)
		m.feedbackSummary = reloadedFeedbackSummary
		if reloadedWeights != nil {
			m.analyzer.SetWeights(*reloadedWeights)
		}
		m.graphView.SetAnalyzer(m.analyzer, m.analysisReferenceTime)
		m.cancelOwnedAnalysis()
		analysisCtx, analysisCancel := context.WithCancel(context.Background())
		if m.forceFullAnalysis {
			fullCfg := analysis.FullAnalysisConfig()
			cachedAnalyzer.SetConfig(&fullCfg)
			m.analysis = cachedAnalyzer.AnalyzeAsyncWithConfig(analysisCtx, fullCfg)
		} else {
			m.analysis = cachedAnalyzer.AnalyzeAsync(analysisCtx)
		}
		cacheHit := cachedAnalyzer.WasCacheHit()
		if !cacheHit {
			m.ownedAnalysis = m.analysis
			m.analysisCancel = analysisCancel
		} else {
			analysisCancel()
		}
		if profileRefresh {
			recordTiming("phase1_setup", time.Since(analysisStart))
			debug.Log("refresh.phase1_cache_hit=%t issues=%d", cacheHit, len(newIssues))
		}
		m.labelHealthCached = false
		m.attentionCached = false
		if m.labelDrilldownCache == nil {
			m.labelDrilldownCache = make(map[string][]model.Issue)
		} else {
			clear(m.labelDrilldownCache)
		}

		// Rebuild lookup map
		var mapStart time.Time
		if profileRefresh {
			mapStart = time.Now()
		}
		m.issueMap = make(map[string]*model.Issue, len(newIssues))
		for i := range m.issues {
			m.issueMap[m.issues[i].ID] = &m.issues[i]
		}
		if profileRefresh {
			recordTiming("issue_map", time.Since(mapStart))
		}
		m.syncBoardReadinessAndFullIssues()

		// Phase 2 replaces the hints; keep the ones still valid until then (#217).
		m.priorityHints = retainPriorityHintsForReload(m.priorityHints, m.issueMap)

		// Recompute stats
		var statsStart time.Time
		if profileRefresh {
			statsStart = time.Now()
		}
		m.countOpen, m.countReady, m.countBlocked, m.countClosed = 0, 0, 0, 0
		readiness := m.analyzer.Readiness()
		readyNow := m.analysisReferenceTime()
		for i := range m.issues {
			issue := &m.issues[i]
			if m.candidateIDs != nil && !m.candidateIDs[issue.ID] {
				continue
			}
			if isClosedLikeStatus(issue.Status) {
				m.countClosed++
				continue
			}
			m.countOpen++
			if issue.Status == model.StatusBlocked {
				m.countBlocked++
			}
			if m.analyzer.IsCandidate(issue.ID) && readiness.Ready(issue.ID, readyNow) {
				m.countReady++
			}
		}
		if profileRefresh {
			recordTiming("counts", time.Since(statsStart))
		}

		// Recompute alerts for refreshed dataset
		var alertsStart time.Time
		if profileRefresh {
			alertsStart = time.Now()
		}
		m.alerts, m.alertsSkippedChecks, m.alertsCritical, m.alertsWarning, m.alertsInfo = computeAlertsDetailedWithOptions(m.issues, m.analysis, m.analyzer, m.alertOptions())
		m.cancelCassPrefetch()
		if profileRefresh {
			recordTiming("alerts", time.Since(alertsStart))
		}
		m.dismissedAlerts = make(map[string]bool)
		m.recomputeVisibleAlertCounts()
		m.showAlertsPanel = false

		// Rebuild list items (preserve triage data to avoid flicker)
		if m.candidateIDs != nil {
			m.refreshScopedTriageData()
		}
		var listStart time.Time
		if profileRefresh {
			listStart = time.Now()
		}
		items := make([]list.Item, len(m.issues))
		for i := range m.issues {
			item := IssueItem{
				Issue:      m.issues[i],
				GraphScore: m.analysis.GetPageRankScore(m.issues[i].ID),
				Impact:     m.analysis.GetCriticalPathScore(m.issues[i].ID),
				RepoPrefix: issueRepoKey(m.issues[i]),
			}
			if !isClosedLikeStatus(m.issues[i].Status) {
				item.TriageScore = m.triageScores[m.issues[i].ID]
				if reasons, exists := m.triageReasons[m.issues[i].ID]; exists {
					item.TriageReason = reasons.Primary
					item.TriageReasons = reasons.All
				}
				item.IsQuickWin = m.quickWinSet[m.issues[i].ID]
				item.IsBlocker = m.blockerSet[m.issues[i].ID]
				item.UnblocksCount = len(m.unblocksMap[m.issues[i].ID])
			}
			items[i] = item
		}
		if profileRefresh {
			recordTiming("list_items", time.Since(listStart))
		}
		if m.semanticHybridEnabled {
			if hybridCmd := m.startSemanticHybridBuild(); hybridCmd != nil {
				cmds = append(cmds, hybridCmd)
			}
		}

		// Regenerate sub-views (with Phase 1 data; Phase 2 will update via Phase2ReadyMsg)
		// Preserve triage data already computed to avoid UI flicker.
		underlyingFocus := m.effectiveUnderlyingFocus()
		needsInsights := underlyingFocus == focusInsights || (m.workspaceMode && m.activeRepos != nil)
		needsGraph := m.isGraphView
		if needsInsights {
			var insightsStart time.Time
			if profileRefresh {
				insightsStart = time.Now()
			}
			m.rebuildInsightsPanel()
			if profileRefresh {
				recordTiming("insights_generate", time.Since(insightsStart))
			}
		} else {
			m.insightsPanel.SetInsights(m.generateModelInsights(m.analysis, len(m.issues)))
			m.insightsPanel.SetIssueMap(m.issueMap)
			m.insightsPanel.SetReadiness(m.exportReadiness())
			m.insightsPanel.SetAdvancedInsights(nil)
			m.insightsPanel.SetGlobalCapacity(nil)
			m.insightsPanel.SetFeedbackSummary(m.feedbackSummary)
			m.insightsPanel.ClampSelections()
		}
		if underlyingFocus == focusAttention {
			var attentionStart time.Time
			if profileRefresh {
				attentionStart = time.Now()
			}
			m.refreshAttentionView()
			if profileRefresh {
				recordTiming("attention_view", time.Since(attentionStart))
			}
		}
		if underlyingFocus == focusFlowMatrix {
			m.refreshFlowMatrix()
		}
		if underlyingFocus == focusTree || m.tree.IsBuilt() {
			m.refreshTreeView()
		}
		m.syncListWhatIfBatch()
		m.updateListDelegate()
		if m.isSprintView || underlyingFocus == focusSprint {
			m.sprintViewText = m.renderSprintDashboard()
		}
		if m.isActionableView || underlyingFocus == focusActionable {
			m.refreshActionableView()
		}
		m.refreshLabelViews(underlyingFocus)
		if needsGraph || m.isBoardView {
			var graphStart time.Time
			if profileRefresh {
				graphStart = time.Now()
			}
			m.refreshBoardAndGraphForCurrentFilter()
			if profileRefresh {
				recordTiming("board_graph", time.Since(graphStart))
			}
		}

		// Re-apply recipe or filter/sort if active; otherwise install full item list
		if m.activeRecipe != nil {
			m.applyRecipe(m.activeRecipe)
		} else if (m.currentFilter == "" || m.currentFilter == "all") && m.sortMode == SortDefault && (!m.workspaceMode || m.activeRepos == nil) {
			m.setListItems(items)
			if !m.isBoardView {
				m.board.SetIssues(m.issues)
			}
			if !m.isGraphView {
				var syncIns analysis.Insights
				if m.analysis != nil {
					syncIns = m.generateModelInsights(m.analysis, len(m.issues))
				}
				m.graphView.SetIssues(m.issues, &syncIns)
			}
		} else {
			m.applyFilter()
		}
		if boardSelectedID != "" {
			_ = m.board.SelectIssueByID(boardSelectedID)
		}
		if !listFilterActive && selectedID != "" {
			m.selectVisibleListItemByID(selectedID)
		} else if listFilterActive && !m.selectVisibleListItemByID(selectedID) && len(m.list.VisibleItems()) > 0 {
			m.list.Select(0)
		}
		if visible := len(m.list.VisibleItems()); visible > 0 && m.list.Index() >= visible {
			m.list.Select(0)
		}
		if m.isTreeView || underlyingFocus == focusTree || m.tree.IsBuilt() {
			m.refreshTreeView()
		}
		if m.isSplitView || m.showDetails || (m.isTreeView && m.treeDetailsEnabled) || (underlyingFocus == focusFlowMatrix && m.flowDetailID != "") {
			m.updateViewportContent()
		}
		if oldSnapshot != nil && oldSnapshot.hasPooledIssues() {
			go oldSnapshot.releasePooledIssues()
		}
		if len(oldPooled) > 0 {
			loader.ReturnIssuePtrsToPool(oldPooled)
		}

		// Reload sprints (bv-161)
		if msg.source != nil && msg.source.SprintsLoaded {
			prevSprintID := ""
			if m.selectedSprint != nil {
				prevSprintID = m.selectedSprint.ID
			}
			m.SetSprints(msg.source.Sprints)
			if prevSprintID != "" && len(m.sprints) > 0 {
				for i := range m.sprints {
					if m.sprints[i].ID == prevSprintID {
						m.selectedSprint = &m.sprints[i]
						m.sprintViewText = m.renderSprintDashboard()
						break
					}
				}
			}
			if len(m.sprints) == 0 && (m.isSprintView || underlyingFocus == focusSprint) {
				m.sprintViewText = m.renderSprintDashboard()
			}
		} else if isHistoricalGitBeadsPath(m.beadsPath) {
			m.SetSprints(nil)
		} else {
			m.reloadSprintsFromDisk(underlyingFocus)
		}

		// Keep semantic index current when enabled.
		if m.semanticSearchEnabled {
			if indexCmd := m.startSemanticIndexBuild(); indexCmd != nil {
				cmds = append(cmds, indexCmd)
			}
		}

		if cacheHit {
			m.statusMsg = fmt.Sprintf("Reloaded %d issues (cached)", len(newIssues))
		} else {
			m.statusMsg = fmt.Sprintf("Reloaded %d issues", len(newIssues))
		}
		if len(reloadWarnings) > 0 {
			m.statusMsg += fmt.Sprintf(" (%d warnings)", len(reloadWarnings))
		}
		reloadDuration := time.Since(reloadStart)
		if msg.source != nil {
			reloadDuration += msg.source.ReloadDuration
		}
		if profileRefresh {
			recordTiming("total", reloadDuration)
		}
		if reloadDuration >= 500*time.Millisecond {
			m.statusMsg += fmt.Sprintf(" in %s", formatReloadDuration(reloadDuration))
		}
		if profileRefresh && len(refreshTimings) > 0 {
			addTiming := func(label, key string) {
				if d, ok := refreshTimings[key]; ok && d > 0 {
					m.statusMsg += fmt.Sprintf(" %s=%s", label, formatReloadDuration(d))
				}
			}
			m.statusMsg += " [debug"
			addTiming("load", "load_issues")
			addTiming("sort", "sort_issues")
			addTiming("phase1", "phase1_setup")
			addTiming("alerts", "alerts")
			addTiming("list", "list_items")
			addTiming("graph", "board_graph")
			addTiming("total", "total")
			m.statusMsg += "]"
		}
		// Auto-enable background mode after slow sync reloads (opt-out via BV_BACKGROUND_MODE=0).
		autoEnabled := false
		slowReload := reloadDuration >= time.Second
		sourceCanPromote := m.sourceReload == nil || m.allowBackgroundAutoPromote || m.restoreBackgroundAfterEdit
		pathCanPromote := m.beadsPath != "" && !isHistoricalGitBeadsPath(m.beadsPath) &&
			(strings.HasSuffix(strings.ToLower(m.beadsPath), ".jsonl") || (m.allowBackgroundAutoPromote && m.sourceReload != nil))
		canPromoteToBackground := !m.workspaceMode && !m.isExplicitDB && m.candidateIDs == nil &&
			sourceCanPromote && pathCanPromote
		if (slowReload || m.restoreBackgroundAfterEdit) && m.backgroundWorker == nil && canPromoteToBackground {
			autoAllowed := true
			if v := strings.TrimSpace(env.BackgroundMode.Get()); v != "" {
				switch strings.ToLower(v) {
				case "0", "false", "no", "off":
					autoAllowed = false
				}
			}
			if autoAllowed || m.restoreBackgroundAfterEdit {
				bw, err := NewBackgroundWorker(WorkerConfig{
					BeadsPath:         m.beadsPath,
					ProjectDir:        m.workDir,
					SourceDegraded:    m.sourceDegraded,
					SkipSourceDiff:    m.isExplicitDB,
					ForceFullAnalysis: m.forceFullAnalysis,
					SourceReload:      m.sourceReload,
					DebounceDelay:     200 * time.Millisecond,
				})
				if err == nil {
					if m.watcher != nil {
						m.watcher.Stop()
					}
					m.watcher = nil
					if m.sourceReloadCancel != nil {
						m.sourceReloadCancel()
						m.sourceReloadCancel = nil
					}
					bw.SetRecipe(m.activeRecipe)
					m.installBackgroundWorker(bw)
					m.restoreBackgroundAfterEdit = false
					if len(m.issues) == 0 && !m.ready {
						m.snapshotInitPending = true
					}
					autoEnabled = true
					cmds = append(cmds, StartBackgroundWorkerCmd(m.backgroundWorker))
					cmds = append(cmds, WaitForBackgroundWorkerMsgCmd(m.backgroundWorker))
					cmds = append(cmds, workerPollTickCmd())
				} else {
					m.statusMsg += fmt.Sprintf("; background mode unavailable: %v", err)
				}
			}
		}
		if slowReload {
			if autoEnabled {
				m.statusMsg += "; background mode auto-enabled"
			} else {
				m.statusMsg += "; consider BV_BACKGROUND_MODE=1"
			}
		}
		m.statusIsError = false
		// Invalidate label-derived caches
		m.labelHealthCached = false
		m.labelDrilldownCache = make(map[string][]model.Issue)
		m.updateViewportContent()

		// Re-start watching for next change + wait for Phase 2
		if m.watcher != nil && !autoEnabled {
			cmds = append(cmds, WatchFileCmd(m.watcher))
		}
		if !autoEnabled {
			cmds = append(cmds, m.preparePhase2Cmd())
		}
		return m, tea.Batch(cmds...)

	case tea.KeyMsg:
		// Clear status message on any keypress
		m.statusMsg = ""
		m.statusIsError = false
		if m.capsLockTracker != nil && m.capsLockTracker.IsPending() {
			tb := m.effectiveTutorialKeyBindings()
			if !IsCapsLock(msg) && !tb.IsDirectTutorial(msg) {
				m.capsLockTracker.Reset()
			}
		}
		if msg.String() == "ctrl+c" {
			return m, m.quitCommand()
		}

		// Route modal keys in exact renderMainView Z-order:
		// 1) Quit confirmation overlay
		if m.showQuitConfirm {
			m.focused = focusQuitConfirm
			switch msg.String() {
			case "esc", "y", "Y":
				return m, m.quitCommand()
			default:
				m.showQuitConfirm = false
				m.focused = m.restoreTopModalOrListFocus()
				m.ensureActiveModalInputFocus()
				return m, nil
			}
		}

		// 2) Help overlay (rendered above Tutorial, AgentPrompt, CassModal, UpdateModal, etc.)
		if m.showHelp {
			tb := m.effectiveTutorialKeyBindings()
			if tb.IsDirectTutorial(msg) || IsCapsLock(msg) {
				if m.capsLockTracker != nil {
					m.capsLockTracker.Reset()
				}
				if m.focusBeforeHelp != focusTutorial {
					m.focusBeforeTutorial = m.focusBeforeHelp
				}
				m.showHelp = false
				m.helpScroll = 0
				m.showTutorial = true
				m.tutorialModel.SetContextMode(false)
				m.syncTutorialSize()
				m.tutorialModel.markCurrentPageViewed()
				m.focused = focusTutorial
				return m, nil
			}
			if tb.IsContextHelp(msg) {
				if m.capsLockTracker != nil {
					m.capsLockTracker.Reset()
				}
				if m.focusBeforeHelp != focusTutorial {
					m.focusBeforeTutorial = m.focusBeforeHelp
				}
				m.showHelp = false
				m.helpScroll = 0
				ctx := string(m.CurrentContext())
				m.showTutorial = true
				m.tutorialModel.SetContext(ctx)
				m.tutorialModel.SetContextMode(true)
				m.syncTutorialSize()
				m.tutorialModel.markCurrentPageViewed()
				m.focused = focusTutorial
				return m, nil
			}
			m.focused = focusHelp
			m = m.handleHelpKeys(msg)
			m.ensureActiveModalInputFocus()
			return m, nil
		}

		// 3) Interactive tutorial overlay (rendered above AgentPrompt, CassModal, UpdateModal, etc.)
		if m.showTutorial {
			tb := m.effectiveTutorialKeyBindings()
			if msg.String() == "?" || msg.String() == "f1" {
				if m.capsLockTracker != nil {
					m.capsLockTracker.Reset()
				}
				m.openHelpFromFocus(focusTutorial)
				return m, nil
			}
			if (tb.IsDirectTutorial(msg) || IsCapsLock(msg)) && tb.DoubleTapEnable && m.capsLockTracker != nil && m.capsLockTracker.IsPending() {
				trigger, _ := m.capsLockTracker.HandlePress()
				if trigger == TriggerContextHelp {
					ctx := m.contextBeforeTutorial
					if ctx == "" {
						ctx = string(m.CurrentContext())
					}
					m.tutorialModel.SetContext(ctx)
					m.tutorialModel.SetContextMode(true)
					m.syncTutorialSize()
					m.tutorialModel.markCurrentPageViewed()
					m.focused = focusTutorial
					return m, nil
				}
			}
			if tb.IsDirectTutorial(msg) || tb.IsContextHelp(msg) || IsCapsLock(msg) {
				if m.capsLockTracker != nil {
					m.capsLockTracker.Reset()
				}
				m.closeTutorial()
				m.ensureActiveModalInputFocus()
				return m, nil
			}
			if m.capsLockTracker != nil {
				m.capsLockTracker.Reset()
			}
			m.focused = focusTutorial
			var tutorialCmd tea.Cmd
			m.tutorialModel, tutorialCmd = m.tutorialModel.Update(msg)
			if m.tutorialModel.ShouldClose() {
				m.closeTutorial()
				m.ensureActiveModalInputFocus()
			}
			return m, tutorialCmd
		}

		if m.cassRequest != nil && (msg.String() == "V" || msg.String() == "esc") {
			cancelledID := m.cassRequest.beadID
			m.cancelCassLookup()
			// Suppress immediate 250ms background re-prefetch on the cancelled bead until cursor moves.
			m.cassPrefetchLastID = cancelledID
			m.statusMsg = "Session lookup cancelled"
			return m, nil
		}

		// 4) Handle AGENTS.md prompt modal (bv-i8dk)
		if m.showAgentPrompt {
			m.focused = focusAgentPrompt
			if msg.String() == "?" || msg.String() == "f1" {
				m.openHelpFromFocus(focusAgentPrompt)
				return m, nil
			}
			if m.effectiveTutorialKeyBindings().IsContextHelp(msg) {
				m.openContextTutorialFromFocus(focusAgentPrompt)
				return m, nil
			}
			m.agentPromptModal, cmd = m.agentPromptModal.Update(msg)
			cmds = append(cmds, cmd)

			// Check if user made a decision
			switch m.agentPromptModal.Result() {
			case AgentPromptAccept:
				// User accepted - add or upgrade blurb in file
				filePath := m.agentPromptModal.FilePath()
				shouldUpgrade := m.agentPromptModal.IsUpgrade()
				if !shouldUpgrade && filePath != "" {
					if info, statErr := os.Lstat(filePath); statErr == nil && info.Mode().IsRegular() {
						if raw, readErr := os.ReadFile(filePath); readErr == nil {
							content := string(raw)
							shouldUpgrade = agents.ContainsAnyBlurb(content) || agents.NeedsUpdate(content)
						}
					}
				}
				var writeErr error
				if shouldUpgrade {
					writeErr = agents.UpdateBlurbInFile(filePath)
				} else {
					writeErr = agents.AppendBlurbToFile(filePath)
				}
				if writeErr != nil {
					m.statusMsg = "Failed to update " + filepath.Base(filePath) + ": " + writeErr.Error()
					m.statusIsError = true
				} else {
					if shouldUpgrade {
						m.statusMsg = "✓ Updated beads instructions in " + filepath.Base(filePath)
					} else {
						m.statusMsg = "✓ Added beads instructions to " + filepath.Base(filePath)
					}
					// Record acceptance
					if m.workDir != "" {
						_ = agents.RecordAccept(m.workDir)
					}
					if dir := filepath.Dir(filePath); dir != "" && dir != "." && dir != m.workDir {
						_ = agents.RecordAccept(dir)
					}
				}
				m.showAgentPrompt = false
				m.focused = m.restoreTopModalOrListFocus()
				m.ensureActiveModalInputFocus()
			case AgentPromptDecline:
				// User declined - suppress re-prompting for the current blurb version
				filePath := m.agentPromptModal.FilePath()
				if m.workDir != "" {
					_ = agents.RecordDecline(m.workDir, false)
				}
				if dir := filepath.Dir(filePath); dir != "" && dir != "." && dir != m.workDir {
					_ = agents.RecordDecline(dir, false)
				}
				m.showAgentPrompt = false
				m.focused = m.restoreTopModalOrListFocus()
				m.ensureActiveModalInputFocus()
			case AgentPromptNeverAsk:
				// User chose "don't ask again" - save preference
				filePath := m.agentPromptModal.FilePath()
				if m.workDir != "" {
					_ = agents.RecordDecline(m.workDir, true)
				}
				if dir := filepath.Dir(filePath); dir != "" && dir != "." && dir != m.workDir {
					_ = agents.RecordDecline(dir, true)
				}
				m.showAgentPrompt = false
				m.focused = m.restoreTopModalOrListFocus()
				m.ensureActiveModalInputFocus()
			}
			return m, tea.Batch(cmds...)
		}

		// 5) Handle cass session modal (bv-5bqh)
		if m.showCassModal {
			m.focused = focusCassModal
			if msg.String() == "?" || msg.String() == "f1" {
				m.openHelpFromFocus(focusCassModal)
				return m, nil
			}
			if m.effectiveTutorialKeyBindings().IsContextHelp(msg) {
				m.openContextTutorialFromFocus(focusCassModal)
				return m, nil
			}
			m.cassModal, cmd = m.cassModal.Update(msg)
			cmds = append(cmds, cmd)

			// Check for dismiss keys
			switch msg.String() {
			case "V", "esc", "enter", "q":
				m.showCassModal = false
				if m.hasOpenModalOverlay() {
					m.focused = m.restoreTopModalOrListFocus()
				} else if !isModalFocus(m.cassReturnFocus) {
					m.focused = m.validateViewFocus(m.cassReturnFocus)
					m.savedViewFocus = m.focused
				} else {
					m.focused = m.restoreTopModalOrListFocus()
					m.savedViewFocus = m.focused
				}
				m.ensureActiveModalInputFocus()
				return m, tea.Batch(cmds...)
			}
			return m, tea.Batch(cmds...)
		}

		// 6) Handle self-update modal (bv-182)
		if m.showUpdateModal {
			m.focused = focusUpdateModal
			if !m.updateModal.IsInProgress() {
				if msg.String() == "?" || msg.String() == "f1" {
					m.openHelpFromFocus(focusUpdateModal)
					return m, nil
				}
				if m.effectiveTutorialKeyBindings().IsContextHelp(msg) {
					m.openContextTutorialFromFocus(focusUpdateModal)
					return m, nil
				}
			}
			m.updateModal, cmd = m.updateModal.Update(msg)
			cmds = append(cmds, cmd)

			// Handle modal state changes
			switch msg.String() {
			case "esc", "q":
				if !m.updateModal.IsInProgress() {
					m.showUpdateModal = false
					m.focused = m.restoreTopModalOrListFocus()
					m.ensureActiveModalInputFocus()
					return m, tea.Batch(cmds...)
				}
			case "enter":
				if m.updateModal.IsComplete() || (m.updateModal.IsConfirming() && m.updateModal.IsCancelled()) {
					m.showUpdateModal = false
					m.focused = m.restoreTopModalOrListFocus()
					m.ensureActiveModalInputFocus()
					return m, tea.Batch(cmds...)
				}
			case "n", "N":
				if m.updateModal.IsConfirming() {
					m.showUpdateModal = false
					m.focused = m.restoreTopModalOrListFocus()
					m.ensureActiveModalInputFocus()
					return m, tea.Batch(cmds...)
				}
			}
			return m, tea.Batch(cmds...)
		}

		// 7) Label health detail modal (rendered when m.labelHealthDetail != nil)
		if m.showLabelHealthDetail {
			if m.labelHealthDetail == nil {
				m.showLabelHealthDetail = false
			} else {
				s := msg.String()
				if s == "?" || s == "f1" {
					m.openHelpFromFocus(m.focused)
					return m, nil
				}
				if m.effectiveTutorialKeyBindings().IsContextHelp(msg) {
					m.openContextTutorialFromFocus(m.focused)
					return m, nil
				}
				if s == "esc" || s == "q" || s == "enter" || s == "h" {
					m.showLabelHealthDetail = false
					m.labelHealthDetail = nil
					m.focused = m.restoreTopModalOrListFocus()
					m.ensureActiveModalInputFocus()
					return m, nil
				}
				if s == "d" {
					m.labelDrilldownLabel = m.labelHealthDetail.Label
					m.labelDrilldownIssues = m.filterIssuesByLabel(m.labelDrilldownLabel)
					m.showLabelDrilldown = true
					m.showLabelHealthDetail = false
					return m, nil
				}
				return m, nil
			}
		}

		// 8) Label graph analysis sub-view (bv-109, rendered when m.labelGraphAnalysisResult != nil)
		if m.showLabelGraphAnalysis {
			if m.labelGraphAnalysisResult == nil {
				m.showLabelGraphAnalysis = false
			} else {
				s := msg.String()
				if s == "?" || s == "f1" {
					m.openHelpFromFocus(m.focused)
					return m, nil
				}
				if m.effectiveTutorialKeyBindings().IsContextHelp(msg) {
					m.openContextTutorialFromFocus(m.focused)
					return m, nil
				}
				if s == "esc" || s == "q" || s == "g" {
					m.showLabelGraphAnalysis = false
					m.labelGraphAnalysisResult = nil
					m.focused = m.restoreTopModalOrListFocus()
					m.ensureActiveModalInputFocus()
					return m, nil
				}
				return m, nil
			}
		}

		// 9) Label drilldown modal (rendered when m.labelDrilldownLabel != "")
		if m.showLabelDrilldown {
			if m.labelDrilldownLabel == "" {
				m.showLabelDrilldown = false
				m.labelDrilldownIssues = nil
			} else {
				s := msg.String()
				if s == "?" || s == "f1" {
					m.openHelpFromFocus(m.focused)
					return m, nil
				}
				if m.effectiveTutorialKeyBindings().IsContextHelp(msg) {
					m.openContextTutorialFromFocus(m.focused)
					return m, nil
				}
				switch s {
				case "enter":
					m.setActiveRecipe(nil)
					m.currentFilter = "label:" + m.labelDrilldownLabel
					m.applyFilter()
					m.resetUnderlyingViewToMainList()
					m.focused = focusList
					m.showLabelDrilldown = false
					m.labelDrilldownLabel = ""
					m.labelDrilldownIssues = nil
					m.focused = m.restoreTopModalOrListFocus()
					m.ensureActiveModalInputFocus()
					return m, m.pendingSemanticFilterCmd()
				case "g":
					sg := analysis.ComputeLabelSubgraph(m.candidateScopedIssues(), m.labelDrilldownLabel)
					pr := analysis.ComputeLabelPageRank(sg)
					cp := analysis.ComputeLabelCriticalPath(sg)
					m.labelGraphAnalysisResult = &LabelGraphAnalysisResult{
						Label:        m.labelDrilldownLabel,
						Subgraph:     sg,
						PageRank:     pr,
						CriticalPath: cp,
					}
					m.showLabelGraphAnalysis = true
					return m, nil
				case "esc", "q", "d":
					m.showLabelDrilldown = false
					m.labelDrilldownLabel = ""
					m.labelDrilldownIssues = nil
					m.focused = m.restoreTopModalOrListFocus()
					m.ensureActiveModalInputFocus()
					return m, nil
				}
				return m, nil
			}
		}

		// 10) Alerts & Hygiene Suggestions panel modal (bv-168) — routed ABOVE focusAttention and all lower pickers/views
		if m.showAlertsPanel {
			activeAlerts := m.filteredModalAlerts()
			s := msg.String()
			if s == "?" || s == "f1" {
				m.openHelpFromFocus(m.focused)
				return m, nil
			}
			if m.effectiveTutorialKeyBindings().IsContextHelp(msg) {
				m.openContextTutorialFromFocus(m.focused)
				return m, nil
			}
			if s == "tab" || s == "shift+tab" {
				m.alertsTab = 1 - m.alertsTab
				if m.alertsTab == 1 {
					suggestions := m.filteredModalSuggestions()
					if m.suggestionsCursor >= len(suggestions) {
						m.suggestionsCursor = max(0, len(suggestions)-1)
					}
				} else if m.alertsCursor >= len(activeAlerts) {
					m.alertsCursor = max(0, len(activeAlerts)-1)
				}
				return m, nil
			}
			if m.alertsTab == 1 {
				suggestions := m.filteredModalSuggestions()
				if len(suggestions) == 0 {
					m.suggestionsCursor = 0
				} else if m.suggestionsCursor < 0 {
					m.suggestionsCursor = 0
				} else if m.suggestionsCursor >= len(suggestions) {
					m.suggestionsCursor = len(suggestions) - 1
				}
				switch s {
				case "f":
					m.cycleSuggestionsTypeFilter()
					return m, nil
				case "j", "down":
					if m.suggestionsCursor < len(suggestions)-1 {
						m.suggestionsCursor++
					}
					return m, nil
				case "k", "up":
					if m.suggestionsCursor > 0 {
						m.suggestionsCursor--
					}
					return m, nil
				case "enter":
					if m.suggestionsCursor >= 0 && m.suggestionsCursor < len(suggestions) {
						issueID := suggestions[m.suggestionsCursor].TargetBead
						if issueID != "" {
							m.revealRecipeIssue(issueID)
							m.selectListIssueByID(issueID)
							m.resetUnderlyingViewToMainList()
							m.focused = focusList
							if m.isSplitView {
								m.updateViewportContent()
							}
						}
					}
					m.showAlertsPanel = false
					m.focused = m.restoreTopModalOrListFocus()
					m.ensureActiveModalInputFocus()
					return m, m.pendingSemanticFilterCmd()
				case "c", "y":
					if m.suggestionsCursor >= 0 && m.suggestionsCursor < len(suggestions) {
						sg := suggestions[m.suggestionsCursor]
						cmdText := strings.TrimSpace(sg.ActionCommand)
						if cmdText != "" {
							if !m.canEmitSuggestionCommand(sg) {
								m.statusMsg = "Action command withheld on read-only, unrouted workspace, or provisional source"
								m.statusIsError = false
								return m, nil
							}
							m.clipboardRequestID++
							return m, copyToClipboardStatusCmd(cmdText, fmt.Sprintf("📋 Copied command for %s", sg.TargetBead), m.clipboardRequestID)
						}
						m.statusMsg = "No action command for this suggestion"
						m.statusIsError = false
					}
					return m, nil
				case "esc", "q", "!":
					m.showAlertsPanel = false
					m.focused = m.restoreTopModalOrListFocus()
					m.ensureActiveModalInputFocus()
					return m, nil
				}
				return m, nil
			}
			if len(activeAlerts) == 0 {
				m.alertsCursor = 0
			} else if m.alertsCursor < 0 {
				m.alertsCursor = 0
			} else if m.alertsCursor >= len(activeAlerts) {
				m.alertsCursor = len(activeAlerts) - 1
			}
			switch s {
			case "f":
				m.cycleAlertsSeverityFilter()
				return m, nil
			case "j", "down":
				if m.alertsCursor < len(activeAlerts)-1 {
					m.alertsCursor++
				}
				return m, nil
			case "k", "up":
				if m.alertsCursor > 0 {
					m.alertsCursor--
				}
				return m, nil
			case "enter":
				if m.alertsCursor >= 0 && m.alertsCursor < len(activeAlerts) {
					issueID := activeAlerts[m.alertsCursor].IssueID
					if issueID != "" {
						m.revealRecipeIssue(issueID)
						m.selectListIssueByID(issueID)
						m.resetUnderlyingViewToMainList()
						m.focused = focusList
						if m.isSplitView {
							m.updateViewportContent()
						}
					}
				}
				m.showAlertsPanel = false
				m.focused = m.restoreTopModalOrListFocus()
				m.ensureActiveModalInputFocus()
				return m, m.pendingSemanticFilterCmd()
			case "d":
				if m.alertsCursor >= 0 && m.alertsCursor < len(activeAlerts) {
					key := alertKey(activeAlerts[m.alertsCursor])
					m.dismissedAlerts[key] = true
					m.recomputeVisibleAlertCounts()
					remainingFiltered := len(m.filteredModalAlerts())
					remainingTotal := len(m.activeScopedAlerts())
					if m.alertsCursor >= remainingFiltered {
						m.alertsCursor = remainingFiltered - 1
					}
					if m.alertsCursor < 0 {
						m.alertsCursor = 0
					}
					if remainingTotal == 0 && len(m.alertsSkippedChecks) == 0 {
						if len(m.activeScopedSuggestions()) > 0 {
							m.alertsTab = 1
							m.suggestionsCursor = 0
						} else {
							m.showAlertsPanel = false
							m.focused = m.restoreTopModalOrListFocus()
							m.ensureActiveModalInputFocus()
						}
					}
					if m.isSplitView {
						m.updateViewportContent()
					}
				}
				return m, nil
			case "c", "y":
				if m.alertsCursor >= 0 && m.alertsCursor < len(activeAlerts) {
					al := activeAlerts[m.alertsCursor]
					if cmdStr, label, ok := m.alertCopyCommand(al); ok {
						m.clipboardRequestID++
						return m, copyToClipboardStatusCmd(cmdStr, label, m.clipboardRequestID)
					}
					if strings.TrimSpace(al.ActionCommand) != "" || strings.TrimSpace(al.SuggestedAction) != "" {
						m.statusMsg = "Alert command withheld on read-only, workspace, or provisional source"
					} else {
						m.statusMsg = "No suggested action for this alert"
					}
					m.statusIsError = false
				}
				return m, nil
			case "S":
				m.saveBaselineInteractive()
				return m, nil
			case "esc", "q", "!":
				m.showAlertsPanel = false
				m.focused = m.restoreTopModalOrListFocus()
				m.ensureActiveModalInputFocus()
				return m, nil
			}
			return m, nil
		}

		// 11) Time-travel revision prompt (gated on showTimeTravelPrompt so it can never wedge)
		if m.showTimeTravelPrompt {
			m.focused = focusTimeTravelInput
			if !m.timeTravelInput.Focused() {
				_ = m.timeTravelInput.Focus()
			}
			var inputCmd tea.Cmd
			m, inputCmd = m.handleTimeTravelInputKeys(msg)
			m.ensureActiveModalInputFocus()
			return m, tea.Batch(inputCmd, m.pendingSemanticFilterCmd())
		}

		// 12) Recipe picker overlay (rendered above RepoPicker and LabelPicker)
		if m.showRecipePicker {
			m.focused = focusRecipePicker
			if msg.String() == "?" || msg.String() == "f1" {
				m.openHelpFromFocus(focusRecipePicker)
				return m, nil
			}
			if m.effectiveTutorialKeyBindings().IsContextHelp(msg) {
				m.openContextTutorialFromFocus(focusRecipePicker)
				return m, nil
			}
			m = m.handleRecipePickerKeys(msg)
			m.ensureActiveModalInputFocus()
			return m, m.pendingSemanticFilterCmd()
		}

		// 13) Repo picker overlay (workspace mode, rendered above LabelPicker)
		if m.showRepoPicker {
			m.focused = focusRepoPicker
			if msg.String() == "?" || msg.String() == "f1" {
				m.openHelpFromFocus(focusRepoPicker)
				return m, nil
			}
			if m.effectiveTutorialKeyBindings().IsContextHelp(msg) {
				m.openContextTutorialFromFocus(focusRepoPicker)
				return m, nil
			}
			m = m.handleRepoPickerKeys(msg)
			m.ensureActiveModalInputFocus()
			return m, m.pendingSemanticFilterCmd()
		}

		// 14) Label picker overlay (gated on showLabelPicker so it can never wedge)
		if m.showLabelPicker {
			m.focused = focusLabelPicker
			if !m.labelPicker.input.Focused() {
				_ = m.labelPicker.Focus()
			}
			var inputCmd tea.Cmd
			m, inputCmd = m.handleLabelPickerKeys(msg)
			m.ensureActiveModalInputFocus()
			return m, tea.Batch(inputCmd, m.pendingSemanticFilterCmd())
		}

		// Normalize any orphaned modal focus if all modal overlays are closed.
		if isModalFocus(m.focused) {
			m.focused = m.restoreUnderlyingViewFocus()
		}

		if m.showVelocityComparison && m.focused != focusVelocityComparison {
			m.focused = focusVelocityComparison
		}

		// Attention view (bv-117): cursor navigation, drilldown, quick filters.
		// Unhandled keys (ctrl+c, ?, ;, view switches) fall through.
		if m.focused == focusAttention {
			if updated, cmd, handled := m.handleAttentionKeys(msg); handled {
				return updated, cmd
			}
		}

		// Handle help overlay toggle (? or F1)
		if ((msg.String() == "?" && !m.isTextInputActive()) || msg.String() == "f1") && m.list.FilterState() != list.Filtering {
			m.showHelp = !m.showHelp
			if m.showHelp {
				m.focusBeforeHelp = m.focused // Store current focus before switching to help
				m.focused = focusHelp
				m.helpScroll = 0 // Reset scroll position when opening help
			} else {
				m.focused = m.restoreFocusFromHelp()
			}
			return m, nil
		}

		// Handle CapsLock / tutorial toggle / context-sensitive tutorial trigger - bv-324s, bv-8y31
		if !m.isTextInputActive() {
			tb := m.effectiveTutorialKeyBindings()
			if IsCapsLock(msg) {
				tracker := m.ensureCapsLockTracker()
				if tb.DoubleTapEnable {
					if !tracker.IsPending() {
						m.contextBeforeTutorial = string(m.CurrentContext())
					}
					trigger, tickCmd := tracker.HandlePress()
					if trigger == TriggerContextHelp {
						ctx := m.contextBeforeTutorial
						if ctx == "" {
							ctx = string(m.CurrentContext())
						}
						m.openContextTutorialWithContext(m.focused, ctx)
						return m, nil
					}
					return m, tickCmd
				}
				m.openFullTutorialFromFocus(m.focused)
				return m, nil
			}
			if tb.IsDirectTutorial(msg) {
				if !m.showTutorial {
					m.contextBeforeTutorial = string(m.CurrentContext())
					m.openFullTutorialFromFocus(m.focused)
					if tb.DoubleTapEnable {
						_, tickCmd := m.ensureCapsLockTracker().HandlePress()
						return m, tickCmd
					}
				} else {
					m.closeTutorial()
				}
				return m, nil
			}
			if tb.IsContextHelp(msg) {
				if m.capsLockTracker != nil {
					m.capsLockTracker.Reset()
				}
				if m.showTutorial {
					m.closeTutorial()
					return m, nil
				}
				m.openContextTutorialFromFocus(m.focused)
				return m, nil
			}
		}

		// Force refresh (bv-4auz): Ctrl+R / F5 triggers an immediate reload.
		if (msg.String() == "ctrl+r" || msg.String() == "f5") && m.list.FilterState() != list.Filtering {
			now := time.Now()
			if !m.lastForceRefresh.IsZero() && now.Sub(m.lastForceRefresh) < time.Second {
				return m, nil
			}
			m.lastForceRefresh = now

			if m.pendingTrackerRefresh == nil &&
				(m.backgroundWorker == nil || m.backgroundWorker.State() == WorkerStopped) &&
				(m.beadsPath == "" || isHistoricalGitBeadsPath(m.beadsPath)) && m.watcher == nil && m.sourceReload == nil {
				if m.backgroundWorker != nil {
					m.backgroundWorker = nil
					m.syncInternalWatchedPath()
				}
				m.statusMsg = "Refresh unavailable"
				m.statusIsError = true
				return m, nil
			}

			m.statusMsg = "Refreshing…"
			m.statusIsError = false
			if reloadCmd := m.startSourceReload(); reloadCmd != nil {
				cmds = append(cmds, reloadCmd)
			}
			return m, tea.Batch(cmds...)
		}
		// Handle shortcuts sidebar toggle (; or F2) - bv-3qi5
		if ((msg.String() == ";" && !m.isTextInputActive()) || msg.String() == "f2") && m.list.FilterState() != list.Filtering {
			m.showShortcutsSidebar = !m.showShortcutsSidebar
			// Reflow the main panes for the new content width so the sidebar
			// reserves its own column instead of overflowing/wrapping into the
			// panes (#168). Without this the body stays sized to the full width
			// and the appended sidebar pushes lines past the terminal edge.
			m.applyContentSizing()
			if m.showShortcutsSidebar && !m.sidebarVisible() {
				// Too narrow to show it beside the body (GH #209); it appears
				// once the terminal is widened.
				m.statusMsg = fmt.Sprintf("Shortcuts sidebar needs a terminal at least %d columns wide (; to turn off)",
					m.shortcutsSidebar.Width()+shortcutsSidebarGap+minMainContentWidth)
				m.statusIsError = false
			} else if m.showShortcutsSidebar {
				m.shortcutsSidebar.ResetScroll()
				m.statusMsg = "Shortcuts sidebar: ; hide | ctrl+j/k scroll"
				m.statusIsError = false
			} else {
				m.statusMsg = ""
			}
			return m, nil
		}

		// Handle shortcuts sidebar scrolling (Ctrl+j/k and PgUp/PgDown when sidebar visible
		// and no active detail pane or text/picker prompt owns those keys) - bv-3qi5
		if m.canScrollShortcutsSidebar(msg.String()) {
			switch msg.String() {
			case "ctrl+j":
				m.shortcutsSidebar.ScrollDown()
				return m, nil
			case "ctrl+k":
				m.shortcutsSidebar.ScrollUp()
				return m, nil
			case "pgdown":
				m.shortcutsSidebar.ScrollPageDown()
				return m, nil
			case "pgup":
				m.shortcutsSidebar.ScrollPageUp()
				return m, nil
			}
		}

		// Hybrid search toggle/preset cycle (bv-xbar.6, #218)
		if m.focused == focusList || m.focused == focusTree {
			switch msg.String() {
			case "H":
				if m.list.FilterState() == list.Filtering {
					break
				}
				m.statusIsError = false
				m.semanticHybridEnabled = !m.semanticHybridEnabled
				if m.semanticSearch == nil {
					m.semanticHybridEnabled = false
					m.statusMsg = "Hybrid search unavailable"
					m.statusIsError = true
					return m, nil
				}
				m.syncSemanticHybridConfig(m.semanticHybridEnabled)
				if m.semanticHybridEnabled && !m.semanticSearchEnabled {
					m.semanticSearchEnabled = true
					m.list.Filter = m.semanticSearch.Filter
					if !m.semanticSearch.Snapshot().Ready {
						if indexCmd := m.startSemanticIndexBuild(); indexCmd != nil {
							cmds = append(cmds, indexCmd)
						}
					}
				}
				m.invalidateSemanticFilter()
				refiltered := m.clearSemanticScores()
				if !m.semanticHybridEnabled {
					m.semanticHybridBuilding = false
					m.semanticHybridBuildData = 0
					m.semanticHybridBuildGen++
				}
				if m.semanticHybridEnabled && !m.semanticHybridReady {
					m.statusMsg = "Hybrid search: computing metrics…"
					if hybridCmd := m.startSemanticHybridBuild(); hybridCmd != nil {
						cmds = append(cmds, hybridCmd)
					}
				} else if m.semanticHybridEnabled {
					m.statusMsg = fmt.Sprintf("Hybrid search enabled (%s)", m.semanticHybridLabel())
				} else {
					m.statusMsg = "Semantic search: text-only"
				}
				if m.semanticSearchEnabled && m.list.FilterState() != list.Unfiltered {
					currentTerm := m.list.FilterInput.Value()
					if !refiltered {
						filterState := m.list.FilterState()
						m.refilterListSynchronously(filterState, currentTerm, m.selectedListIssueID(true, currentTerm))
					}
					if currentTerm != "" && !m.semanticHybridBuilding {
						if filterCmd := m.startSemanticFilter(currentTerm); filterCmd != nil {
							cmds = append(cmds, filterCmd)
						}
					}
				}
				m.updateListDelegate()
				m.refreshTreeViewIfActive()
				return m, tea.Batch(cmds...)
			case "alt+h", "alt+H":
				m.statusIsError = false
				m.semanticHybridHasCustomWeights = false
				m.semanticHybridCustomWeights = search.Weights{}
				m.semanticHybridPreset = nextHybridPreset(m.semanticHybridPreset)
				if m.semanticSearch != nil {
					m.semanticSearch.SetHybridConfig(m.semanticHybridEnabled, m.semanticHybridPreset)
				}
				m.invalidateSemanticFilter()
				refiltered := m.clearSemanticScores()
				if m.semanticHybridEnabled {
					m.statusMsg = fmt.Sprintf("Hybrid preset: %s", m.semanticHybridPreset)
				} else {
					m.statusMsg = fmt.Sprintf("Hybrid preset set (%s)", m.semanticHybridPreset)
				}
				if m.semanticSearchEnabled && m.semanticHybridEnabled && m.list.FilterState() != list.Unfiltered {
					currentTerm := m.list.FilterInput.Value()
					if !refiltered {
						filterState := m.list.FilterState()
						m.refilterListSynchronously(filterState, currentTerm, m.selectedListIssueID(true, currentTerm))
					}
					if currentTerm != "" && !m.semanticHybridBuilding {
						if filterCmd := m.startSemanticFilter(currentTerm); filterCmd != nil {
							cmds = append(cmds, filterCmd)
						}
					}
				}
				m.updateListDelegate()
				m.refreshTreeViewIfActive()
				return m, tea.Batch(cmds...)
			}
		}

		// Semantic search toggle (bv-9gf.3, #218)
		if msg.String() == "ctrl+s" && (m.focused == focusList || m.focused == focusTree) {
			m.statusIsError = false
			m.semanticSearchEnabled = !m.semanticSearchEnabled
			if m.semanticSearchEnabled {
				if m.semanticSearch != nil {
					m.list.Filter = m.semanticSearch.Filter
					if !m.semanticSearch.Snapshot().Ready {
						m.statusMsg = "Semantic search: building index…"
						if indexCmd := m.startSemanticIndexBuild(); indexCmd != nil {
							cmds = append(cmds, indexCmd)
						}
					} else {
						m.statusMsg = "Semantic search enabled"
					}
				} else {
					m.semanticSearchEnabled = false
					m.list.Filter = list.DefaultFilter
					m.statusMsg = "Semantic search unavailable"
					m.statusIsError = true
				}
				if m.semanticHybridEnabled && !m.semanticHybridReady {
					if hybridCmd := m.startSemanticHybridBuild(); hybridCmd != nil {
						cmds = append(cmds, hybridCmd)
					}
				}
			} else {
				m.list.Filter = list.DefaultFilter
				m.statusMsg = "Fuzzy search enabled"
				m.invalidateSemanticFilter()
				m.semanticIndexBuilding = false
				m.semanticIndexBuildData = 0
				m.semanticIndexBuildGen++
				m.clearSemanticScores()
			}

			// Refresh the current list filter results immediately.
			prevState := m.list.FilterState()
			filterText := m.list.FilterInput.Value()
			if prevState != list.Unfiltered {
				selectedID := m.selectedListIssueID(true, filterText)
				m.refilterListSynchronously(prevState, filterText, selectedID)
			}

			m.updateListDelegate()
			m.refreshTreeViewIfActive()
			if pendingCmd := m.pendingSemanticFilterCmd(); pendingCmd != nil {
				cmds = append(cmds, pendingCmd)
			}
			return m, tea.Batch(cmds...)
		}

		// Search submodes must consume all keys before the global key block;
		// History file tree only intercepts its own navigation/selection keys so
		// global keys (?, ~, ;, q, V, O, etc.) continue to work normally.
		// Note: showTimeTravelPrompt and showLabelPicker are already routed in
		// the top-level modal Z-order block above.
		if m.focused == focusBoard && m.board.IsSearchMode() {
			if msg.String() == "ctrl+c" {
				return m, m.quitCommand()
			}
			m, cmd = m.handleBoardKeys(msg)
			return m, cmd
		}
		if m.focused == focusHistory && m.historyReportIsCurrent() && m.historyView.IsSearchActive() {
			var inputCmd tea.Cmd
			m, inputCmd = m.handleHistoryKeys(msg)
			return m, tea.Batch(inputCmd, m.pendingSemanticFilterCmd())
		}
		if m.focused == focusHistory && m.historyReportIsCurrent() && m.historyView.FileTreeHasFocus() && isHistoryFileTreeNavKey(msg.String()) {
			var inputCmd tea.Cmd
			m, inputCmd = m.handleHistoryKeys(msg)
			return m, tea.Batch(inputCmd, m.pendingSemanticFilterCmd())
		}

		// Handle keys when not filtering
		if m.focused == focusFlowMatrix && m.flowDetailID != "" {
			switch msg.String() {
			case "ctrl+c":
				return m, m.quitCommand()
			case "esc", "q", "f":
				m.flowDetailID = ""
				m.applyContentSizing()
			case "O":
				if editorCmd := m.openInEditor(); editorCmd != nil {
					return m, editorCmd
				}
				return m, nil
			case "V":
				return m, m.showCassSessionModal()
			case "C":
				return m, m.copyIssueToClipboard()
			case "y":
				return m, m.copyIssueIDByIDCmd(m.flowDetailID)
			case "Y":
				return m, m.copyFocusedIssueTrackerCommandCmd()
			case "!":
				m.toggleAlertsPanel()
				return m, nil
			case "g", "home":
				m.viewport.GotoTop()
			case "G", "end":
				m.viewport.GotoBottom()
			default:
				m.viewport, cmd = m.viewport.Update(msg)
			}
			return m, cmd
		}
		if m.list.FilterState() != list.Filtering {
			// ═══════════════════════════════════════════════════════════════
			// Truly global keys: ctrl+c, q, esc, tab, split-pane resize
			// These run regardless of which view has focus.
			// ═══════════════════════════════════════════════════════════════
			switch msg.String() {
			case "ctrl+c":
				return m, m.quitCommand()

			case "q":
				// q closes current view or quits if at top level
				if m.showDetails && !m.isSplitView {
					m.showDetails = false
					m.focused = focusList
					return m, nil
				}
				if m.focused == focusInsights {
					if m.insightsPanel.IsHeatmapActive() && m.insightsPanel.IsHeatmapDrillDown() {
						m.insightsPanel.HeatmapBack()
						return m, nil
					}
					m.exitInsightsView()
					return m, nil
				}
				if m.focused == focusFlowMatrix {
					if m.flowMatrix.showDrilldown {
						m.flowMatrix.showDrilldown = false
						return m, nil
					}
					m.focused = focusList
					return m, nil
				}
				if m.isGraphView {
					m.exitGraphView()
					m.focused = focusList
					return m, nil
				}
				if m.isBoardView {
					m.board.HideDetail()
					m.board.CancelSearch()
					m.board.CollapseExpanded()
					m.exitBoardView()
					m.focused = focusList
					return m, nil
				}
				if m.isActionableView {
					m.actionableView.ClearWhatIfBatch()
					m.isActionableView = false
					m.focused = focusList
					return m, nil
				}
				if m.isHistoryView {
					m.historyView.SetFileTreeFocus(false)
					m.exitHistoryView()
					m.focused = focusList
					return m, nil
				}
				if m.showLabelPicker {
					m.showLabelPicker = false
					m.focused = focusList
					return m, nil
				}
				if m.focused == focusVelocityComparison || m.showVelocityComparison {
					m.showVelocityComparison = false
					m.focused = focusLabelDashboard
					return m, nil
				}
				if m.focused == focusLabelDashboard {
					m.focused = focusList
					return m, nil
				}
				if m.focused == focusTree {
					m.exitTreeView()
					m.focused = focusList
					return m, nil
				}
				if m.focused == focusSprint {
					m.isSprintView = false
					m.focused = focusList
					m.syncListWhatIfBatch()
					return m, nil
				}
				return m, m.quitCommand()

			case "esc":
				// Escape closes modals and goes back
				if m.isTreeView && m.focused == focusDetail {
					if m.treeDetailsSplitActive() {
						m.focused = focusTree
					} else {
						m.treeDetailsEnabled = false
						m.tree.SetExternalDetailShown(false)
						m.focused = focusTree
						m.applyContentSizing()
					}
					return m, nil
				}
				if m.showDetails && !m.isSplitView {
					m.showDetails = false
					m.focused = focusList
					return m, nil
				}
				if m.focused == focusInsights {
					if m.insightsPanel.IsHeatmapActive() && m.insightsPanel.IsHeatmapDrillDown() {
						m.insightsPanel.HeatmapBack()
						return m, nil
					}
					if m.insightsPanel.focusedPanel == PanelCycles && m.insightsPanel.CycleCutPreflight() != nil {
						m.insightsPanel.SetCycleCutPreflight(nil)
						m.statusMsg = "Cycle-cut preflight cleared"
						m.statusIsError = false
						return m, nil
					}
					if m.hasListWhatIfBatch() {
						m.clearListWhatIfBatch()
						m.statusMsg = "Batch What-If cleared"
						m.statusIsError = false
						return m, nil
					}
					m.insightsPanel.SetCycleCutPreflight(nil)
					m.focused = focusList
					m.syncListWhatIfBatch()
					return m, nil
				}
				if m.focused == focusFlowMatrix {
					if m.flowMatrix.showDrilldown {
						m.flowMatrix.showDrilldown = false
						return m, nil
					}
					m.focused = focusList
					return m, nil
				}
				if m.isGraphView {
					if m.graphView.CheckDepActive() {
						isRemove := m.graphView.CheckDepResult() != nil && m.graphView.CheckDepResult().Operation == "remove"
						m.graphView.ClearCheckDep()
						if isRemove {
							m.statusMsg = "Check Remove Dep cleared"
						} else {
							m.statusMsg = "Check Add Dep cleared"
						}
						m.statusIsError = false
						return m, nil
					}
					if m.graphView.HasWhatIfBatch() {
						m.graphView.ClearWhatIfBatch()
						m.statusMsg = "Batch What-If cleared"
						m.statusIsError = false
						return m, nil
					}
					m.exitGraphView()
					m.focused = focusList
					return m, nil
				}
				if m.isBoardView {
					if m.board.IsSearchMode() {
						m.board.CancelSearch()
						return m, nil
					}
					if m.board.IsDetailShown() {
						m.board.HideDetail()
						return m, nil
					}
					if m.board.GetSearchQuery() != "" {
						m.board.ClearSearch()
						return m, nil
					}
					if m.board.HasExpandedCard() {
						m.board.CollapseExpanded()
						return m, nil
					}
					if m.board.HasWhatIfBatch() {
						m.board.ClearWhatIfBatch()
						m.statusMsg = "Batch What-If cleared"
						m.statusIsError = false
						return m, nil
					}
					m.exitBoardView()
					m.focused = focusList
					return m, nil
				}
				if m.isActionableView {
					if m.actionableView.HasWhatIfBatch() {
						m.actionableView.ClearWhatIfBatch()
						m.statusMsg = "Batch What-If cleared"
						m.statusIsError = false
						return m, nil
					}
					m.isActionableView = false
					m.focused = focusList
					return m, nil
				}
				if m.isHistoryView {
					if m.historyReportIsCurrent() && m.historyView.FileTreeHasFocus() {
						m, cmd = m.handleHistoryKeys(msg)
						return m, cmd
					}
					if m.historyReportIsCurrent() && m.historyView.IsHotspotsMode() {
						if strings.TrimSpace(m.historyView.SearchQuery()) != "" {
							m.historyView.CancelSearch()
							m.statusMsg = "🔍 Hotspot search cleared"
							m.statusIsError = false
							return m, nil
						}
						m.historyView.ToggleHotspotsMode()
						m.statusMsg = "◈ Returned to History mode"
						m.statusIsError = false
						return m, nil
					}
					if m.historyReportIsCurrent() && (m.historyView.SearchQuery() != "" || m.historyView.HasActiveFilters()) {
						m.historyView.ClearFilters()
						m.statusMsg = "🔍 History filters cleared"
						m.statusIsError = false
						return m, nil
					}
					m.exitHistoryView()
					m.focused = focusList
					return m, nil
				}
				// Close label picker if open (bv-126 fix)
				if m.showLabelPicker {
					m.showLabelPicker = false
					m.focused = focusList
					return m, nil
				}
				// Close velocity comparison sub-view back to label dashboard
				if m.focused == focusVelocityComparison || m.showVelocityComparison {
					m.showVelocityComparison = false
					m.focused = focusLabelDashboard
					return m, nil
				}
				// Close label dashboard if open
				if m.focused == focusLabelDashboard {
					m.focused = focusList
					return m, nil
				}
				// Exit tree view cleanly to list while preserving any active list filters;
				// first Esc clears an active Tree Batch What-If (matching Graph/Board/Actionable).
				if m.focused == focusTree {
					if m.tree.HasWhatIfBatch() {
						m.tree.ClearWhatIfBatch()
						m.statusMsg = "Batch What-If cleared"
						m.statusIsError = false
						return m, nil
					}
					m.exitTreeToFlatList()
					return m, nil
				}
				// Close the sprint dashboard if open (bv-161); the global esc
				// handler runs before the per-focus dispatch, so without this
				// branch esc in the dashboard fell through to quit-confirm.
				// First Esc clears any active Batch What-If (matching List/Graph/Board/Actionable/Tree).
				if m.focused == focusSprint {
					if m.hasListWhatIfBatch() {
						m.clearListWhatIfBatch()
						m.sprintViewText = m.renderSprintDashboardWithFocus(true)
						m.statusMsg = "Batch What-If cleared"
						m.statusIsError = false
						return m, nil
					}
					m.isSprintView = false
					m.focused = focusList
					m.syncListWhatIfBatch()
					return m, nil
				}
				// At main list - first ESC clears batch What-If, next clears filters, then quit confirm
				if m.hasListWhatIfBatch() {
					m.clearListWhatIfBatch()
					m.statusMsg = "Batch What-If cleared"
					m.statusIsError = false
					return m, nil
				}
				if m.hasActiveFilters() {
					m.clearAllFilters()
					return m, nil
				}
				// No filters active - show quit confirmation
				m.recordSavedViewFocus()
				m.showQuitConfirm = true
				m.focused = focusQuitConfirm
				return m, nil

			case "tab":
				if m.isTreeView && (m.focused == focusTree || m.focused == focusDetail) {
					if m.treeDetailsEnabled {
						if m.focused == focusTree {
							m.focused = focusDetail
							m.syncTreeSelectionToDetail(false)
						} else {
							m.focused = focusTree
						}
					}
					return m, nil
				}
				if m.isSplitView && !m.isBoardView && (m.focused == focusList || m.focused == focusDetail) {
					if m.focused == focusList {
						m.focused = focusDetail
					} else {
						m.focused = focusList
					}
				}

			case "<":
				// Shrink list pane (move divider left). In Insights the
				// divider sits before the detail panel, which grows (#214).
				if m.focused == focusInsights {
					m.insightsPanel.WidenDetailPanel()
				} else if m.isSplitView || m.treeDetailsSplitActive() {
					m.splitPaneRatio -= 0.05
					if m.splitPaneRatio < 0.2 {
						m.splitPaneRatio = 0.2
					}
					m.recalculateSplitPaneSizes()
				}

			case ">":
				// Expand list pane (move divider right); in Insights the
				// detail panel shrinks (#214).
				if m.focused == focusInsights {
					m.insightsPanel.NarrowDetailPanel()
				} else if m.isSplitView || m.treeDetailsSplitActive() {
					m.splitPaneRatio += 0.05
					if m.splitPaneRatio > 0.8 {
						m.splitPaneRatio = 0.8
					}
					m.recalculateSplitPaneSizes()
				}
			}

			// ═══════════════════════════════════════════════════════════════
			// Focus-specific key handling — runs BEFORE list-level view
			// toggles so that views like board/graph/tree/history receive
			// keys (h, l, g, f, etc.) for their own navigation first.
			//
			// Each case dispatches to its handler for keys the handler
			// actually uses, then falls through to the view-toggle block
			// for unhandled keys (like view-switch keys b/g/a/i/E/etc.)
			// so cross-view switching still works.
			// ═══════════════════════════════════════════════════════════════
			keyStr := msg.String()
			viewToggleHandled := false

			switch m.focused {
			case focusRecipePicker:
				m = m.handleRecipePickerKeys(msg)
				return m, m.pendingSemanticFilterCmd()

			case focusRepoPicker:
				m = m.handleRepoPickerKeys(msg)
				return m, m.pendingSemanticFilterCmd()

			case focusLabelPicker:
				m, cmd = m.handleLabelPickerKeys(msg)
				return m, tea.Batch(cmd, m.pendingSemanticFilterCmd())

			case focusInsights:
				// Insights uses h/l for panel nav — intercept those.
				// Let other view-toggle keys (b/a/E/f/etc.) fall through.
				switch keyStr {
				case "h", "l",
					"j", "k", "up", "down", "left", "right",
					"g", "home", "G", "end",
					"ctrl+d", "ctrl+u", "pgdown", "pgup",
					"ctrl+j", "ctrl+k", "tab", "shift+tab",
					"e", "x", "m", "H", "backspace", "enter", "esc":
					m = m.handleInsightsKeys(msg)
					viewToggleHandled = true
				case "y":
					cmds = append(cmds, m.copyIssueIDByIDCmd(m.insightsPanel.SelectedIssueID()))
					viewToggleHandled = true
				case "V":
					cmds = append(cmds, m.showCassSessionModal())
					viewToggleHandled = true
				case "X":
					m.handleInsightsCheckDepRemovalKey()
					viewToggleHandled = true
				case "W":
					if m.insightsPanel.IsHeatmapActive() && !m.insightsPanel.IsHeatmapDrillDown() {
						m.statusMsg = "Enter a heatmap cell first to select an issue for Batch What-If"
						m.statusIsError = false
					} else {
						selID := m.insightsPanel.SelectedIssueID()
						m.handleListWhatIfBatchToggle(m.resolveLiveIssue(selID, nil))
					}
					viewToggleHandled = true
				case "c":
					if m.insightsPanel.focusedPanel == PanelCycles {
						if preflight := m.insightsPanel.CycleCutPreflight(); preflight != nil {
							liveRes := m.evaluateGraphCheckDepRemoval(preflight.FromID, preflight.ToID, m.insightsPanel.issueMap)
							m.insightsPanel.SetCycleCutPreflight(liveRes)
							if liveRes.Command != "" {
								cmds = append(cmds, m.copyTextToClipboardCmd(liveRes.Command, "📋 Copied: "+liveRes.Command))
							} else {
								m.statusMsg = "No writable br/bd dep remove command available for this check"
								m.statusIsError = false
							}
						} else {
							m.statusMsg = "Press X on a cycle first to preflight a cycle-cut removal command"
							m.statusIsError = false
						}
						viewToggleHandled = true
					} else if m.insightsPanel.focusedPanel == PanelPriority {
						if cmdCopy := m.copyInsightsPriorityOrClaimCommandCmd(); cmdCopy != nil {
							cmds = append(cmds, cmdCopy)
						}
						viewToggleHandled = true
					}
				case "Y":
					var cmdCopy tea.Cmd
					if m.insightsPanel.focusedPanel == PanelPriority {
						cmdCopy = m.copyInsightsPriorityOrClaimCommandCmd()
					} else {
						cmdCopy = m.copyFocusedIssueTrackerCommandCmd()
					}
					if cmdCopy != nil {
						cmds = append(cmds, cmdCopy)
					}
					viewToggleHandled = true
				case "+", "-":
					if m.insightsPanel.focusedPanel == PanelPriority && (!m.insightsPanel.showHeatmap || m.insightsPanel.heatmapDrill) {
						action := "accept"
						if keyStr == "-" {
							action = "ignore"
						}
						m.recordTriageFeedback(action)
					} else {
						m.statusMsg = "Select an issue in Priority panel list or heatmap drilldown to record +/- feedback"
						m.statusIsError = false
					}
					viewToggleHandled = true
				}

			case focusBoard:
				// Board uses h/l for nav — intercept those.
				// "g" handled via gg-combo (bv-6fm0): gg jumps to top, single g -> graph.
				switch keyStr {
				case "g":
					// gg-combo logic (bv-6fm0)
					if m.pendingComboKey == "g" && m.pendingComboFocus == focusBoard && time.Since(m.pendingComboTime) < comboTimeout {
						// Second g within window: gg-combo (jump to top)
						m.board.MoveToTop()
						m.pendingComboKey = ""
						m.pendingComboTime = time.Time{}
						viewToggleHandled = true
					} else {
						// First g: start combo timer
						m.pendingComboKey = "g"
						m.pendingComboTime = time.Now()
						m.pendingComboFocus = focusBoard
						cmds = append(cmds, comboTickCmd("g"))
						viewToggleHandled = true
					}
				case "h", "l",
					"j", "k", "left", "right", "up", "down",
					"home", "end", "G", "ctrl+d", "ctrl+u", "pgdown", "pgup",
					"1", "2", "3", "4", "H", "L", "0", "$",
					"/", "n", "N", "y", "o", "c", "r", "s", "e", "d",
					"tab", "enter", "ctrl+j", "ctrl+k":
					// Cancel any pending combo when pressing other keys
					m.pendingComboKey = ""
					m, cmd = m.handleBoardKeys(msg)
					cmds = append(cmds, cmd)
					viewToggleHandled = true
				case "W":
					// Multi-issue Batch What-If simulation in Board view (W35-6)
					m.pendingComboKey = ""
					m.handleBoardWhatIfBatchKey()
					viewToggleHandled = true
				case "V":
					// Session preview for the focused board card (E4)
					cmds = append(cmds, m.showCassSessionModal())
					viewToggleHandled = true
				}

			case focusLabelDashboard:
				switch keyStr {
				case "j", "k", "up", "down", "g", "home", "G", "end", "ctrl+d", "ctrl+u", "pgdown", "pgup", "enter":
					if selectedLabel, cmd := m.labelDashboard.Update(msg); selectedLabel != "" {
						// Filter list by selected label and jump back to list view
						m.setActiveRecipe(nil)
						m.currentFilter = "label:" + selectedLabel
						m.applyFilter()
						m.focused = focusList
						return m, tea.Batch(cmd, m.pendingSemanticFilterCmd())
					}
					viewToggleHandled = true
				case "h":
					if len(m.labelDashboard.labels) > 0 {
						idx := m.labelDashboard.cursor
						if idx >= 0 && idx < len(m.labelDashboard.labels) {
							lh := m.labelDashboard.labels[idx]
							m.showLabelHealthDetail = true
							m.labelHealthDetail = &lh
							// Precompute cross-label flows, 4w trend, attention & blockage cascade
							m.populateLabelHealthDetailExtras(lh.Label)
							return m, nil
						}
					}
					viewToggleHandled = true
				case "d":
					if len(m.labelDashboard.labels) > 0 {
						idx := m.labelDashboard.cursor
						if idx >= 0 && idx < len(m.labelDashboard.labels) {
							lh := m.labelDashboard.labels[idx]
							m.labelDrilldownLabel = lh.Label
							m.labelDrilldownIssues = m.filterIssuesByLabel(lh.Label)
							m.showLabelDrilldown = true
							return m, nil
						}
					}
					viewToggleHandled = true
				case "v":
					// Open velocity comparison sub-view on 'v' (bv-125)
					m.velocityComparison.SetDataAt(m.candidateScopedIssues(), m.analysisReferenceTime().UTC())
					bodyHeight := m.height - 1
					if bodyHeight < 5 {
						bodyHeight = 5
					}
					m.velocityComparison.SetSize(m.mainContentWidth(), bodyHeight)
					m.showVelocityComparison = true
					m.focused = focusVelocityComparison
					return m, nil
				}

			case focusVelocityComparison:
				switch keyStr {
				case "j", "down":
					m.velocityComparison.MoveDown()
					viewToggleHandled = true
				case "k", "up":
					m.velocityComparison.MoveUp()
					viewToggleHandled = true
				case "g", "home":
					m.velocityComparison.MoveToTop()
					viewToggleHandled = true
				case "G", "end":
					m.velocityComparison.MoveToBottom()
					viewToggleHandled = true
				case "ctrl+d", "pgdown":
					m.velocityComparison.PageDown()
					viewToggleHandled = true
				case "ctrl+u", "pgup":
					m.velocityComparison.PageUp()
					viewToggleHandled = true
				case "enter":
					if selectedLabel := m.velocityComparison.SelectedLabel(); selectedLabel != "" {
						m.setActiveRecipe(nil)
						m.currentFilter = "label:" + selectedLabel
						m.applyFilter()
						m.focused = focusList
					} else {
						m.focused = focusLabelDashboard
					}
					m.showVelocityComparison = false
					return m, m.pendingSemanticFilterCmd()
				case "v":
					m.showVelocityComparison = false
					m.focused = focusLabelDashboard
					viewToggleHandled = true
				}

			case focusGraph:
				// Graph uses h/l for nav — intercept those.
				// Let other view-toggle keys (b/a/i/E/f/etc.) fall through.
				switch keyStr {
				case "h", "l",
					"j", "k", "left", "right", "up", "down",
					"home", "G", "end",
					"H", "L", "ctrl+d", "ctrl+u", "pgup", "pgdown",
					"J", "K", " ", "enter":
					m = m.handleGraphKeys(msg)
					viewToggleHandled = true
				case "W":
					m.handleGraphWhatIfBatchKey()
					viewToggleHandled = true
				case "D":
					m.handleGraphCheckDepKey()
					viewToggleHandled = true
				case "X":
					m.handleGraphCheckDepRemovalKey()
					viewToggleHandled = true
				case "c":
					if res := m.graphView.CheckDepResult(); res != nil {
						// P20A-2 / W33-2: Re-evaluate against live graph/read-only state before copying
						// so time-travel entry, background reloads, or authority degradation cannot copy stale commands.
						var liveRes *graphCheckDepResult
						if res.Operation == "remove" {
							liveRes = m.evaluateGraphCheckDepRemoval(res.FromID, res.ToID, m.graphView.issueMap)
						} else {
							liveRes = m.evaluateGraphCheckDep(res.FromID, res.ToID)
						}
						m.graphView.SetCheckDepResult(liveRes)
						if liveRes.Command != "" {
							cmds = append(cmds, m.copyTextToClipboardCmd(liveRes.Command, "📋 Copied: "+liveRes.Command))
						} else if res.Operation == "remove" {
							m.statusMsg = "No writable br/bd dep remove command available for this check"
							m.statusIsError = false
						} else {
							m.statusMsg = "No writable br/bd dep add command available for this check"
							m.statusIsError = false
						}
					} else if m.graphView.CheckDepActive() {
						m.statusMsg = "No writable br/bd dep add command available for this check"
						m.statusIsError = false
					} else if sel := m.graphView.SelectedIssue(); sel != nil {
						if cb := m.graphView.MatchingCycleBreak(sel.ID); cb != nil {
							remRes := m.evaluateGraphCheckDepRemoval(cb.EdgeFrom, cb.EdgeTo, m.graphView.issueMap)
							if remRes.Command != "" {
								detail := ""
								if remRes.CyclesBefore > 0 {
									switch {
									case remRes.CyclesTruncated && remRes.WouldBreakAllCycles:
										detail = fmt.Sprintf(" (capped: ≥%d → acyclic, +%d unblocked)", remRes.CyclesBefore, len(remRes.NewlyUnblocked))
									case remRes.CyclesTruncated && remRes.CyclesBroken > 0:
										detail = fmt.Sprintf(" (capped: ≥%d broken, +%d unblocked)", remRes.CyclesBroken, len(remRes.NewlyUnblocked))
									case remRes.CyclesTruncated:
										detail = fmt.Sprintf(" (capped, inconclusive, +%d unblocked)", len(remRes.NewlyUnblocked))
									case remRes.WouldBreakAllCycles:
										detail = fmt.Sprintf(" (breaks %d/%d → acyclic, +%d unblocked)", remRes.CyclesBroken, remRes.CyclesBefore, len(remRes.NewlyUnblocked))
									default:
										detail = fmt.Sprintf(" (breaks %d/%d cycles, +%d unblocked)", remRes.CyclesBroken, remRes.CyclesBefore, len(remRes.NewlyUnblocked))
									}
								}
								cmds = append(cmds, m.copyTextToClipboardCmd(remRes.Command, "📋 Copied cycle-cut: "+remRes.Command+detail))
							} else {
								m.statusMsg = "No writable br/bd dep remove command available for cycle cut"
								m.statusIsError = false
							}
						} else {
							m.statusMsg = "Press D to check add dep or X to preflight remove dep"
							m.statusIsError = false
						}
					} else {
						m.statusMsg = "Press D to check add dep or X to preflight remove dep"
						m.statusIsError = false
					}
					viewToggleHandled = true
				case "esc":
					if m.graphView.CheckDepActive() {
						isRemove := m.graphView.CheckDepResult() != nil && m.graphView.CheckDepResult().Operation == "remove"
						m.graphView.ClearCheckDep()
						if isRemove {
							m.statusMsg = "Check Remove Dep cleared"
						} else {
							m.statusMsg = "Check Add Dep cleared"
						}
						m.statusIsError = false
						viewToggleHandled = true
					} else if m.graphView.HasWhatIfBatch() {
						m.graphView.ClearWhatIfBatch()
						m.statusMsg = "Batch What-If cleared"
						m.statusIsError = false
						viewToggleHandled = true
					}
				case "y":
					var selectedID string
					if selected := m.graphView.SelectedIssue(); selected != nil {
						selectedID = selected.ID
					}
					cmds = append(cmds, m.copyIssueIDByIDCmd(selectedID))
					viewToggleHandled = true
				case "V":
					cmds = append(cmds, m.showCassSessionModal())
					viewToggleHandled = true
				}

			case focusTree:
				if m.timeTravelMode {
					m.tree.SetReadOnly(true)
				}
				// Tree presentation of the main issue list (#218):
				// - Keeps tree expand/collapse & Hierarchy/Blocking navigation (h/l/arrows/enter/space/X/Z/b/m)
				// - Shares main-list filtering (o/c/r/L/w/'), search (/), sorting (s/S), details (\, Tab),
				//   and issue actions (O/C/y/Y/x/W/V/+/-/t/T/n/N/!) without leaving tree presentation.
				// - "g" handled via gg-combo (bv-6fm0): gg jumps to top, single g -> graph.
				switch keyStr {
				case "g":
					// gg-combo logic (bv-6fm0)
					if m.pendingComboKey == "g" && m.pendingComboFocus == focusTree && time.Since(m.pendingComboTime) < comboTimeout {
						// Second g within window: gg-combo (jump to top)
						m.tree.JumpToTop()
						m.syncTreeSelectionToDetail(true)
						m.pendingComboKey = ""
						m.pendingComboTime = time.Time{}
						viewToggleHandled = true
					} else {
						// First g: start combo timer
						m.pendingComboKey = "g"
						m.pendingComboTime = time.Now()
						m.pendingComboFocus = focusTree
						cmds = append(cmds, comboTickCmd("g"))
						viewToggleHandled = true
					}
				case "h", "l",
					"j", "k", "left", "right", "up", "down",
					"home", "G", "end", "X", "Z", "E", "esc",
					"b", "m",
					"d", "\\", "|", "ctrl+j", "ctrl+k",
					"enter", " ", "tab",
					"ctrl+d", "ctrl+u", "pgup", "pgdown":
					// Cancel any pending combo when pressing other keys
					m.pendingComboKey = ""
					m = m.handleTreeKeys(msg)
					viewToggleHandled = true
				case "o", "c", "r", "s", "S", "n", "N":
					m.pendingComboKey = ""
					m, cmd = m.handleListKeys(msg)
					if cmd != nil {
						cmds = append(cmds, cmd)
					}
					viewToggleHandled = true
				case "L":
					// Label picker inside tree presentation (`l` stays expand/move-to-child)
					m.pendingComboKey = ""
					scopedIssues := m.candidateScopedIssues()
					if len(scopedIssues) > 0 {
						labelExtraction := analysis.ExtractLabels(scopedIssues)
						labelCounts := extractLabelCounts(labelExtraction.Stats)
						m.labelPicker.SetLabels(labelExtraction.Labels, labelCounts)
						m.labelPicker.Reset()
						m.labelPicker.SetSize(m.width, m.height-1)
						m.recordSavedViewFocus()
						m.showLabelPicker = true
						m.focused = m.restoreTopModalOrListFocus()
						focusCmd := m.beginEmbeddedTextInputSession(
							embeddedTextInputLabelPicker,
							m.labelPicker.Focus(),
						)
						cmds = append(cmds, focusCmd, m.pendingSemanticFilterCmd())
					}
					viewToggleHandled = true
				case "/":
					m.pendingComboKey = ""
					if m.recipeGroupingActive() {
						m.listDataGeneration++
						m.list.SetItems(append([]list.Item(nil), m.recipeListItems...))
						m.updateSemanticIDs(m.recipeListItems)
					}
					// Allow '/' to fall through to m.list.Update(msg) below.
				case "W":
					m.pendingComboKey = ""
					m.handleTreeWhatIfBatchKey()
					viewToggleHandled = true
				case "y":
					m.pendingComboKey = ""
					var selectedID string
					if selected := m.tree.SelectedIssue(); selected != nil {
						selectedID = selected.ID
					}
					cmds = append(cmds, m.copyIssueIDByIDCmd(selectedID))
					viewToggleHandled = true
				case "V":
					// Session preview for the focused tree node (E4)
					cmds = append(cmds, m.showCassSessionModal())
					viewToggleHandled = true
				}

			case focusActionable:
				// Actionable uses j/k/page/home/end/enter/W/y/V — no conflicts with view-toggles.
				switch keyStr {
				case "j", "k", "up", "down",
					"ctrl+d", "ctrl+u", "pgdown", "pgup",
					"home", "G", "end", "enter":
					m = m.handleActionableKeys(msg)
					viewToggleHandled = true
				case "W":
					m.handleActionableWhatIfBatchKey()
					viewToggleHandled = true
				case "esc":
					if m.actionableView.HasWhatIfBatch() {
						m.actionableView.ClearWhatIfBatch()
						m.statusMsg = "Batch What-If cleared"
						m.statusIsError = false
						viewToggleHandled = true
					}
				case "y":
					cmds = append(cmds, m.copyIssueIDByIDCmd(m.actionableView.SelectedIssueID()))
					viewToggleHandled = true
				case "V":
					cmds = append(cmds, m.showCassSessionModal())
					viewToggleHandled = true
				}

			case focusHistory:
				// History uses h/f/g for nav — intercept those.
				// Let other view-toggle keys (b/a/i/E/etc.) fall through.
				// In search or file-tree mode, all keys go to the handler.
				if !m.historyReportIsCurrent() {
					// Keep stale report state untouched so identity can be restored when
					// the current generation arrives, but never navigate or act on it.
					if keyStr != "h" {
						viewToggleHandled = true
					}
					break
				}
				if m.historyView.IsSearchActive() {
					m, cmd = m.handleHistoryKeys(msg)
					cmds = append(cmds, cmd)
					viewToggleHandled = true
				} else {
					switch keyStr {
					case "h", "f", "g", "t",
						"j", "k", "up", "down",
						"ctrl+d", "ctrl+u", "pgdown", "pgup",
						"home", "G", "end",
						"J", "K", "v", "tab", "enter",
						"y", "c", "F", "o", "/", "A",
						"O", "H", "W", "+", "-", "x":
						m, cmd = m.handleHistoryKeys(msg)
						cmds = append(cmds, cmd)
						viewToggleHandled = true
					case "V":
						// Session preview for the focused history row (E4)
						cmds = append(cmds, m.showCassSessionModal())
						viewToggleHandled = true
					}
				}

			case focusSprint:
				// Sprint uses P/esc/j/k/tab/shift+tab/n/p/ctrl+d/ctrl+u/pgdown/pgup/enter
				// plus bead action parity y/C/O/V/W.
				switch keyStr {
				case "P", "esc", "j", "k", "up", "down", "tab", "shift+tab", "n", "p", "ctrl+d", "ctrl+u", "pgdown", "pgup", "enter":
					m = m.handleSprintKeys(msg)
					viewToggleHandled = true
				case "y":
					if sel := m.selectedSprintIssue(); sel != nil {
						cmds = append(cmds, m.copyIssueIDByIDCmd(sel.ID))
					} else {
						m.statusMsg = "❌ No sprint bead selected"
						m.statusIsError = true
					}
					viewToggleHandled = true
				case "C":
					cmds = append(cmds, m.copyIssueToClipboard())
					viewToggleHandled = true
				case "Y":
					if cmdCopy := m.copyFocusedIssueTrackerCommandCmd(); cmdCopy != nil {
						cmds = append(cmds, cmdCopy)
					}
					viewToggleHandled = true
				case "O":
					if editorCmd := m.openInEditor(); editorCmd != nil {
						cmds = append(cmds, editorCmd)
					}
					viewToggleHandled = true
				case "V":
					cmds = append(cmds, m.showCassSessionModal())
					viewToggleHandled = true
				case "W":
					m.handleListWhatIfBatchToggle(m.selectedSprintIssue())
					m.sprintViewText = m.renderSprintDashboardWithFocus(true)
					viewToggleHandled = true
				}

			case focusFlowMatrix:
				// Flow matrix uses f/g for close/go-to-start — intercept those.
				// Let other view-toggle keys fall through.
				switch keyStr {
				case "f", "g", "u",
					"j", "k", "up", "down",
					"ctrl+d", "ctrl+u", "pgdown", "pgup",
					"G", "end", "home",
					"tab", "enter", "esc", "q":
					m = m.handleFlowMatrixKeys(msg)
					viewToggleHandled = true
				case "y":
					var selectedID string
					if m.flowMatrix.showDrilldown || m.flowMatrix.focusPanel == 1 {
						if selected := m.flowMatrix.SelectedDrilldownIssue(); selected != nil {
							selectedID = selected.ID
						}
					}
					cmds = append(cmds, m.copyIssueIDByIDCmd(selectedID))
					viewToggleHandled = true
				}

			case focusDetail:
				switch keyStr {
				case "V":
					return m, m.showCassSessionModal()
				case "C":
					return m, m.copyIssueToClipboard()
				case "y":
					return m, m.copyIssueIDByIDCmd(m.selectedIssueIDForEditor())
				case "Y":
					return m, m.copyFocusedIssueTrackerCommandCmd()
				case "W":
					if m.isTreeView {
						m.handleTreeWhatIfBatchKey()
					} else {
						m.handleListWhatIfBatchKey()
					}
					m.updateViewportContent()
					return m, nil
				case "B":
					m.jumpToDetailRootBlocker()
					return m, nil
				case "O":
					// Intercept "O" in detail view for editor dispatch (bv-134)
					if editorCmd := m.openInEditor(); editorCmd != nil {
						return m, editorCmd
					}
					return m, nil
				case "g", "home":
					m.viewport.GotoTop()
					return m, nil
				case "G", "end":
					m.viewport.GotoBottom()
					return m, nil
				case "j", "k", "up", "down",
					"ctrl+d", "ctrl+u", "pgdown", "pgup",
					" ", "space", "left", "right", "d", "u", "enter":
					m.viewport, cmd = m.viewport.Update(msg)
					cmds = append(cmds, cmd)
					return m, tea.Batch(cmds...)
				}
				// Let view-toggle / action keys (P, [, ], ', w, l, b, E, a, i, h, f, !, p, t, T, x, \)
				// fall through to the view-toggle block below; block list-only keys (s, S, o, c, r, /, n, N)
				// from mutating list state while detail pane is focused.
				switch keyStr {
				case "s", "S", "o", "c", "r", "/", "n", "N":
					return m, nil
				}

			case focusList:
				if group, ok := m.list.SelectedItem().(IssueGroupItem); ok && (keyStr == "enter" || keyStr == " ") {
					m.recipeCollapsed[group.Key] = !group.Collapsed
					m.setListItems(m.recipeListItems)
					for i, raw := range m.list.VisibleItems() {
						if header, ok := raw.(IssueGroupItem); ok && header.Key == group.Key {
							m.list.Select(i)
							break
						}
					}
					m.updateViewportContent()
					return m, nil
				}
				if keyStr == "/" && m.recipeGroupingActive() {
					// Search includes collapsed rows. The list filter and semantic
					// IDs must see the same header-free item order.
					m.listDataGeneration++
					m.list.SetItems(append([]list.Item(nil), m.recipeListItems...))
					m.updateSemanticIDs(m.recipeListItems)
				}
			}

			if viewToggleHandled {
				if len(cmds) > 0 {
					return m, tea.Batch(cmds...)
				}
				return m, nil
			}

			// ═══════════════════════════════════════════════════════════════
			// View toggle keys — reachable from focusList and also from
			// other views when the key isn't claimed by their handler
			// (enabling cross-view switching, e.g. 'g' from board -> graph).
			// ═══════════════════════════════════════════════════════════════
			switch msg.String() {
			case "b", "g", "a", "i", "E", "f", "[", "]":
				if !m.isSplitView {
					m.showDetails = false
				}
			case "h":
				if !m.isSplitView {
					m.showDetails = false
				}
			}
			switch msg.String() {
			case "b", "g", "a", "i", "E", "f", "P", "h", "t", "l":
				m.recipeGraphOwned = false
			}
			switch msg.String() {
			case "P":
				// Sprint dashboard (bv-161). Only the list and detail views
				// open it; other views leave P unbound so nothing they
				// document is shadowed.
				if m.focused == focusList || m.focused == focusDetail {
					return m.openSprintView()
				}
				return m, nil

			case "b":
				enteringBoard := !m.isBoardView
				m.exitInsightsView()
				m.exitGraphView()
				m.exitActionableView()
				m.exitTreeView()
				m.exitHistoryView()
				m.isSprintView = false
				m.showVelocityComparison = false
				if enteringBoard {
					m.isBoardView = true
					m.focused = focusBoard
					m.refreshBoardAndGraphForCurrentFilter()
				} else {
					m.exitBoardView()
					m.focused = focusList
				}
				return m, nil

			case "g":
				// Toggle graph view
				m.exitInsightsView()
				if m.isGraphView {
					m.exitGraphView()
				} else {
					m.isGraphView = true
				}
				m.exitBoardView()
				m.exitActionableView()
				m.exitTreeView()
				m.exitHistoryView()
				m.isSprintView = false
				m.showVelocityComparison = false
				if m.isGraphView {
					m.focused = focusGraph
					m.refreshBoardAndGraphForCurrentFilter()
				} else {
					m.focused = focusList
				}
				return m, nil

			case "a":
				// Toggle actionable view
				enteringActionable := !m.isActionableView
				m.exitInsightsView()
				m.exitGraphView()
				m.exitBoardView()
				m.exitTreeView()
				m.exitHistoryView()
				m.isSprintView = false
				m.showVelocityComparison = false
				if enteringActionable {
					m.isActionableView = true
					m.refreshActionableView()
					m.focused = focusActionable
				} else {
					m.exitActionableView()
					m.focused = focusList
				}
				return m, nil

			case "E":
				// Toggle collapsible tree presentation of the main issue panel (#218)
				if m.isTreeView || m.focused == focusTree {
					m.exitTreeToFlatList()
				} else {
					m.enterTreePresentation()
				}
				return m, nil

			case "i":
				if m.focused == focusInsights {
					m.exitInsightsView()
					m.focused = focusList
				} else {
					m.exitGraphView()
					m.exitBoardView()
					m.exitActionableView()
					m.exitTreeView()
					m.exitHistoryView()
					m.isSprintView = false
					m.showVelocityComparison = false
					m.focused = focusInsights
					m.rebuildInsightsPanel()
				}
				return m, nil

			case "p":
				// Toggle priority hints
				m.showPriorityHints = !m.showPriorityHints
				// Update delegate with new state
				m.updateListDelegate()
				// Show explanatory status message
				if m.showPriorityHints {
					count := len(m.activeScopePriorityHints())
					if count > 0 {
						m.statusMsg = fmt.Sprintf("Priority hints: ↑ increase ↓ decrease (%d suggestions)", count)
					} else {
						m.statusMsg = "Priority hints: No misalignments detected (analysis ongoing)"
					}
				} else {
					m.statusMsg = ""
				}
				return m, nil

			case "h":
				// Toggle history view
				m.exitInsightsView()
				m.exitGraphView()
				m.exitBoardView()
				m.exitActionableView()
				m.exitTreeView()
				m.isSprintView = false
				m.showVelocityComparison = false
				if m.isHistoryView {
					if m.historyLoadFailed && !m.historyLoading {
						return m, m.enterHistoryView()
					}
					m.exitHistoryView()
					m.focused = focusList
					return m, nil
				}
				return m, m.enterHistoryView()

			case "[", "f3":
				// Toggle label dashboard (phase 1: table view)
				if m.focused == focusLabelDashboard {
					m.focused = focusList
					m.statusMsg = ""
					return m, nil
				}
				m.exitInsightsView()
				m.exitGraphView()
				m.exitBoardView()
				m.exitActionableView()
				m.exitTreeView()
				m.exitHistoryView()
				m.isSprintView = false
				m.showVelocityComparison = false
				m.focused = focusLabelDashboard
				// Compute label health (fast; phase1 metrics only needed) with caching
				scopedIssues := m.repoScopedIssues()
				refNow := m.analysisReferenceTime().UTC()
				if !m.labelHealthCached {
					cfg := analysis.DefaultLabelHealthConfig()
					labelStats := m.analysis
					if m.workspaceMode && m.activeRepos != nil {
						_, labelStats, _ = m.activeScopeAnalysis()
					}
					m.labelHealthCache = analysis.ComputeAllLabelHealthWithScope(scopedIssues, cfg, refNow, labelStats, m.exportReadiness(), m.candidateIDs)
					m.labelHealthCached = true
				}
				m.labelDashboard.SetData(m.labelHealthCache.Labels)
				m.labelDashboard.SetExtras(m.buildLabelDashboardExtras(scopedIssues, refNow))
				m.labelDashboard.SetSize(m.mainContentWidth(), m.height-1)
				m.statusMsg = fmt.Sprintf("Labels: %d total • critical %d • warning %d", m.labelHealthCache.TotalLabels, m.labelHealthCache.CriticalCount, m.labelHealthCache.WarningCount)
				m.statusIsError = false
				return m, nil

			case "]", "f4":
				// Attention view (bv-117): ranked labels with a cursor
				m.exitInsightsView()
				m.exitGraphView()
				m.exitBoardView()
				m.exitActionableView()
				m.exitTreeView()
				m.exitHistoryView()
				m.isSprintView = false
				m.showVelocityComparison = false
				m.focused = focusAttention
				m.refreshAttentionView()
				m.statusMsg = fmt.Sprintf("Attention: %d labels ranked • j/k move • enter drilldown • 1-9 filter • ] close", m.attentionView.Len())
				m.statusIsError = false
				return m, nil

			case "f":
				// Flow matrix view (cross-label dependencies)
				scopedIssues := m.repoScopedIssues()
				cfg := analysis.DefaultLabelHealthConfig()
				flow := analysis.ComputeCrossLabelFlowWithScope(scopedIssues, cfg, m.candidateIDs)
				m.exitInsightsView()
				m.exitGraphView()
				m.exitBoardView()
				m.exitActionableView()
				m.exitTreeView()
				m.exitHistoryView()
				m.isSprintView = false
				m.showVelocityComparison = false
				m.focused = focusFlowMatrix
				m.flowDetailID = ""
				m.flowMatrix = NewFlowMatrixModel(m.theme)
				m.flowMatrix.SetScope(m.analysisReferenceTime(), m.exportReadiness(), m.candidateIDs)
				m.flowMatrix.SetData(&flow, scopedIssues)
				panelHeight := m.height - 2
				if panelHeight < 3 {
					panelHeight = 3
				}
				m.flowMatrix.SetSize(m.mainContentWidth(), panelHeight)
				return m, nil

			case "!":
				// Toggle alerts & hygiene suggestions panel globally (bv-168, W41-5)
				m.toggleAlertsPanel()
				return m, nil

			case "'":
				// Toggle recipe picker overlay
				m.showRecipePicker = !m.showRecipePicker
				if m.showRecipePicker {
					m.recordSavedViewFocus()
					m.recipePicker.SetSize(m.width, m.height-1)
				}
				m.focused = m.restoreTopModalOrListFocus()
				m.ensureActiveModalInputFocus()
				return m, nil

			case "w":
				// Toggle repo picker overlay (workspace mode)
				if !m.workspaceMode || len(m.availableRepos) == 0 {
					m.statusMsg = "Repo filter available only in workspace mode"
					m.statusIsError = false
					return m, nil
				}
				m.showRepoPicker = !m.showRepoPicker
				if m.showRepoPicker {
					m.recordSavedViewFocus()
					m.focusBeforeRepoPicker = m.focused
					m.repoPicker = NewRepoPickerModel(m.availableRepos, m.theme)
					m.repoPicker.SetActiveRepos(m.activeRepos)
					m.repoPicker.SetCrossRepoFlow(analysis.ComputeCrossRepoFlow(m.issues, m.candidateIDs))
					m.repoPicker.SetSize(m.width, m.height-1)
					m.focused = m.restoreTopModalOrListFocus()
				} else {
					m.focused = m.restoreFocusFromRepoPicker()
				}
				m.ensureActiveModalInputFocus()
				return m, nil

			case "x":
				// Export to Markdown file
				m.exportToMarkdown()
				return m, nil

			case "l":
				// Open label picker for quick filter (bv-126)
				scopedIssues := m.candidateScopedIssues()
				if len(scopedIssues) == 0 {
					return m, nil
				}
				// Update labels in case they changed
				labelExtraction := analysis.ExtractLabels(scopedIssues)
				labelCounts := extractLabelCounts(labelExtraction.Stats)
				m.labelPicker.SetLabels(labelExtraction.Labels, labelCounts)
				m.labelPicker.Reset()
				m.labelPicker.SetSize(m.width, m.height-1)
				m.recordSavedViewFocus()
				m.showLabelPicker = true
				m.focused = m.restoreTopModalOrListFocus()
				focusCmd := m.beginEmbeddedTextInputSession(
					embeddedTextInputLabelPicker,
					m.labelPicker.Focus(),
				)
				return m, tea.Batch(focusCmd, m.pendingSemanticFilterCmd())

			case "O":
				// Open in terminal editor (bv-134)
				if editorCmd := m.openInEditor(); editorCmd != nil {
					return m, editorCmd
				}
				return m, nil

			case "t":
				m, cmd = m.toggleTimeTravelPrompt()
				return m, cmd

			case "T":
				if m.timeTravelMode {
					m.exitTimeTravelMode()
				} else {
					m.enterTimeTravelMode("HEAD~5")
				}
				return m, nil

			case "C":
				return m, m.copyIssueToClipboard()

			case "Y":
				m.pendingComboKey = ""
				return m, m.copyFocusedIssueTrackerCommandCmd()

			case "V":
				return m, m.showCassSessionModal()

			case "U":
				return m, m.triggerSelfUpdateAction()

			case "y":
				issuePtr, errMsg := m.selectedIssueForActionWithReason()
				if issuePtr == nil {
					m.statusMsg = errMsg
					m.statusIsError = true
					return m, nil
				}
				return m, m.copyIssueIDByIDCmd(issuePtr.ID)

			case "\\", "|":
				if m.isTreeView && (m.focused == focusTree || m.focused == focusDetail) {
					m.toggleTreeDetails()
				} else if m.focused == focusList || m.focused == focusDetail {
					m.ToggleSplitView()
				}
				return m, nil

			case "+", "-":
				if m.focused == focusList || m.focused == focusDetail || m.focused == focusTree {
					action := "accept"
					if keyStr == "-" {
						action = "ignore"
					}
					m.recordTriageFeedback(action)
					return m, nil
				}
			}

			// Remaining list-level keys handled by handleListKeys ONLY when list has focus
			if m.focused == focusList {
				m, cmd = m.handleListKeys(msg)
				cmds = append(cmds, cmd)
			}
		}

	case tea.MouseMsg:
		// Handle mouse wheel scrolling in exact renderMainView overlay Z-order
		switch msg.Button {
		case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
			up := msg.Button == tea.MouseButtonWheelUp
			if m.showQuitConfirm {
				return m, nil
			}
			if m.showHelp {
				if up {
					m.helpScroll = max(0, m.helpScroll-3)
				} else {
					m.helpScroll = min(m.maxHelpScroll(), m.helpScroll+3)
				}
				return m, nil
			}
			if m.showTutorial {
				var tutorialCmd tea.Cmd
				m.tutorialModel, tutorialCmd = m.tutorialModel.Update(msg)
				return m, tutorialCmd
			}
			if m.showAgentPrompt {
				return m, nil
			}
			if m.showCassModal {
				var cassCmd tea.Cmd
				m.cassModal, cassCmd = m.cassModal.Update(msg)
				return m, cassCmd
			}
			if m.showUpdateModal {
				return m, nil
			}
			if (m.showLabelHealthDetail && m.labelHealthDetail != nil) ||
				(m.showLabelGraphAnalysis && m.labelGraphAnalysisResult != nil) ||
				(m.showLabelDrilldown && m.labelDrilldownLabel != "") {
				return m, nil
			}
			if m.showAlertsPanel {
				if m.alertsTab == 1 {
					suggestions := m.filteredModalSuggestions()
					if len(suggestions) == 0 {
						m.suggestionsCursor = 0
					} else {
						if m.suggestionsCursor < 0 {
							m.suggestionsCursor = 0
						} else if m.suggestionsCursor >= len(suggestions) {
							m.suggestionsCursor = len(suggestions) - 1
						}
						if up {
							if m.suggestionsCursor > 0 {
								m.suggestionsCursor--
							}
						} else if m.suggestionsCursor < len(suggestions)-1 {
							m.suggestionsCursor++
						}
					}
					return m, nil
				}
				alerts := m.filteredModalAlerts()
				if len(alerts) == 0 {
					m.alertsCursor = 0
				} else {
					if m.alertsCursor < 0 {
						m.alertsCursor = 0
					} else if m.alertsCursor >= len(alerts) {
						m.alertsCursor = len(alerts) - 1
					}
					if up {
						if m.alertsCursor > 0 {
							m.alertsCursor--
						}
					} else if m.alertsCursor < len(alerts)-1 {
						m.alertsCursor++
					}
				}
				return m, nil
			}
			if m.showTimeTravelPrompt {
				return m, nil
			}
			if m.showRecipePicker {
				if up {
					m.recipePicker.MoveUp()
				} else {
					m.recipePicker.MoveDown()
				}
				return m, nil
			}
			if m.showRepoPicker {
				if up {
					m.repoPicker.MoveUp()
				} else {
					m.repoPicker.MoveDown()
				}
				return m, nil
			}
			if m.showLabelPicker {
				if up {
					m.labelPicker.MoveUp()
				} else {
					m.labelPicker.MoveDown()
				}
				return m, nil
			}
			if m.snapshotInitPending && m.snapshot == nil {
				return m, nil
			}
			if m.showShortcutsSidebar && m.width > 0 && msg.X >= m.mainContentWidth() {
				if up {
					m.shortcutsSidebar.ScrollUp()
				} else {
					m.shortcutsSidebar.ScrollDown()
				}
				return m, nil
			}
			if up {
				switch m.focused {
				case focusList:
					cur := m.listIndexInBounds()
					if cur > 0 {
						cur--
					}
					if m.list.Index() != cur {
						m.selectListIndex(cur)
						if m.isSplitView {
							m.updateViewportContent()
						}
					}
				case focusDetail:
					m.viewport.ScrollUp(3)
				case focusInsights:
					m.insightsPanel.MoveUp()
				case focusAttention:
					m.attentionView.MoveUp()
				case focusLabelDashboard:
					m.labelDashboard.MoveUp()
				case focusBoard:
					m.board.MoveUp()
				case focusGraph:
					m.graphView.PageUp()
				case focusTree:
					m.tree.MoveUp()
				case focusActionable:
					m.actionableView.MoveUp()
				case focusHistory:
					if m.historyReportIsCurrent() {
						if m.historyView.FileTreeRendered() && m.historyView.FileTreeHasFocus() {
							m.historyView.MoveUpFileTree()
						} else if m.historyView.IsGitMode() {
							m.historyView.MoveUpGit()
						} else {
							m.historyView.MoveUp()
						}
					}
				case focusFlowMatrix:
					if m.flowDetailID != "" {
						m.viewport.ScrollUp(3)
					} else {
						m.flowMatrix.MoveUp()
					}
				case focusVelocityComparison:
					m.velocityComparison.MoveUp()
				case focusSprint:
					if len(m.sprints) > 1 && m.selectedSprint != nil {
						for i, s := range m.sprints {
							if s.ID == m.selectedSprint.ID && i > 0 {
								m.selectedSprint = &m.sprints[i-1]
								m.sprintScroll = 0
								m.sprintBeadCursor = 0
								m.sprintViewText = m.renderSprintDashboard()
								break
							}
						}
					}
				}
			} else {
				switch m.focused {
				case focusList:
					cur := m.listIndexInBounds()
					if cur < len(m.list.VisibleItems())-1 {
						cur++
					}
					if m.list.Index() != cur {
						m.selectListIndex(cur)
						if m.isSplitView {
							m.updateViewportContent()
						}
					}
				case focusDetail:
					m.viewport.ScrollDown(3)
				case focusInsights:
					m.insightsPanel.MoveDown()
				case focusAttention:
					m.attentionView.MoveDown()
				case focusLabelDashboard:
					m.labelDashboard.MoveDown()
				case focusBoard:
					m.board.MoveDown()
				case focusGraph:
					m.graphView.PageDown()
				case focusTree:
					m.tree.MoveDown()
				case focusActionable:
					m.actionableView.MoveDown()
				case focusHistory:
					if m.historyReportIsCurrent() {
						if m.historyView.FileTreeRendered() && m.historyView.FileTreeHasFocus() {
							m.historyView.MoveDownFileTree()
						} else if m.historyView.IsGitMode() {
							m.historyView.MoveDownGit()
						} else {
							m.historyView.MoveDown()
						}
					}
				case focusFlowMatrix:
					if m.flowDetailID != "" {
						m.viewport.ScrollDown(3)
					} else {
						m.flowMatrix.MoveDown()
					}
				case focusVelocityComparison:
					m.velocityComparison.MoveDown()
				case focusSprint:
					if len(m.sprints) > 1 && m.selectedSprint != nil {
						for i, s := range m.sprints {
							if s.ID == m.selectedSprint.ID && i < len(m.sprints)-1 {
								m.selectedSprint = &m.sprints[i+1]
								m.sprintScroll = 0
								m.sprintBeadCursor = 0
								m.sprintViewText = m.renderSprintDashboard()
								break
							}
						}
					}
				}
			}
			return m, nil

		case tea.MouseButtonLeft:
			// Left-click to focus a panel and select the row under the cursor
			// (bv-162). WithMouseCellMotion also delivers motion and release
			// events for the left button, so only act on a press.
			if msg.Action != tea.MouseActionPress {
				return m, nil
			}
			m = m.handleLeftClick(msg.X, msg.Y)
			return m, nil
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if msg.Width < SplitViewMinWidth {
			m.isSplitView = false
		} else if m.splitViewUserOverride {
			m.isSplitView = m.splitViewUserWant
			if m.isSplitView {
				m.showDetails = false
			}
		} else {
			m.isSplitView = msg.Width > SplitViewThreshold
		}
		m.syncTutorialSize()
		if !isModalFocus(m.focused) {
			m.focused = m.validateViewFocus(m.focused)
		}
		if m.savedViewFocus != 0 {
			m.savedViewFocus = m.validateViewFocus(m.savedViewFocus)
		}
		m.ready = true
		m.applyContentSizing() // also refreshes the pre-rendered sprint dashboard
		if m.isSplitView || (m.isTreeView && m.treeDetailsEnabled) {
			m.updateViewportContent()
		}
		if m.showHelp {
			m.helpScroll = min(m.helpScroll, m.maxHelpScroll())
		}
		m.recipePicker.SetSize(m.width, max(1, m.height-1))
		if m.showRepoPicker {
			m.repoPicker.SetSize(m.width, max(1, m.height-1))
		}
		m.labelPicker.SetSize(m.width, max(1, m.height-1))
		if m.showUpdateModal {
			m.updateModal.SetSize(m.width, m.height)
		}
		if m.showAgentPrompt {
			m.resizeAgentPromptModal()
		}
		if m.showCassModal {
			m.cassModal.SetSize(m.width, m.height)
		}
	}

	// Update list for navigation, but NOT for WindowSizeMsg
	// (we handle sizing ourselves to account for header/footer)
	// Only forward keyboard messages to list when list has focus (bv-hmkz fix),
	// OR when tree presentation is actively using the shared list search pipeline (#218).
	treeListSearchActive := m.focused == focusTree && (m.list.FilterState() == list.Filtering ||
		(func() bool {
			km, ok := msg.(tea.KeyMsg)
			return ok && km.String() == "/"
		})())
	if m.focused == focusList || treeListSearchActive {
		wasFiltering := m.list.FilterState() != list.Unfiltered
		if _, isWindowSize := msg.(tea.WindowSizeMsg); !isWindowSize {
			m.list, cmd = m.list.Update(msg)
		}
		if wasFiltering && m.list.FilterState() == list.Unfiltered && m.recipeGroupingActive() {
			m.setListItems(m.recipeListItems)
		}
		// A list command captures the items/filter state at the instant Update
		// creates it. Preserve those generations before semantic score cleanup or
		// another presentation refresh can replace the backing slice below.
		cmdSnapshot := m.snapshot
		cmdDataGeneration := m.listDataGeneration
		currentTerm := m.list.FilterInput.Value()
		if currentTerm != m.lastSearchTerm {
			m.lastSearchTerm = currentTerm
			m.listQueryGeneration++
			m.pendingFilterTerm = ""
			m.pendingSelectedID = ""
			m.invalidateSemanticFilter()
			if m.semanticSearchEnabled {
				m.clearSemanticScores()
			}
		}
		cmdQueryGeneration := m.listQueryGeneration
		cmdSelectedID := m.selectedListIssueID(m.list.FilterState() != list.Unfiltered, currentTerm)
		if cmd != nil {
			if m.list.FilterState() == list.Unfiltered {
				cmds = append(cmds, cmd)
			} else {
				if cmdDataGeneration == m.listDataGeneration && cmdQueryGeneration == m.listQueryGeneration {
					m.pendingFilterTerm = currentTerm
					m.pendingSelectedID = cmdSelectedID
				}
				if wrapped := waitForSnapshotListFilterCmd(
					cmdSnapshot,
					cmdDataGeneration,
					cmdQueryGeneration,
					currentTerm,
					cmdSelectedID,
					cmd,
				); wrapped != nil {
					cmds = append(cmds, wrapped)
				}
			}
		}
		if m.semanticSearchEnabled && m.semanticHybridEnabled && m.list.FilterState() != list.Unfiltered {
			if strings.TrimSpace(currentTerm) != "" {
				m.applySemanticScores(currentTerm)
			}
		}
		m.updateListDelegate()
		if treeListSearchActive {
			m.refreshTreeView()
		}
	}

	// Update viewport if list selection changed in split view
	if m.isSplitView && m.focused == focusList {
		m.updateViewportContent()
	}

	// Trigger async semantic computation if needed (debounced).
	if pendingCmd := m.pendingSemanticFilterCmd(); pendingCmd != nil {
		cmds = append(cmds, pendingCmd)
	}

	return m, tea.Batch(cmds...)
}

// handleBoardKeys handles keyboard input when the board is focused (bv-yg39)
func (m *Model) handleBoardKeys(msg tea.KeyMsg) (*Model, tea.Cmd) {
	var cmd tea.Cmd
	key := msg.String()

	// ═══════════════════════════════════════════════════════════════════════════
	// Search mode input handling (bv-yg39)
	// ═══════════════════════════════════════════════════════════════════════════
	if m.board.IsSearchMode() {
		switch msg.Type {
		case tea.KeyEsc:
			m.board.CancelSearch()
		case tea.KeyEnter:
			// Keep search results but exit search mode
			m.board.FinishSearch()
		case tea.KeyBackspace, tea.KeyDelete:
			m.board.BackspaceSearch()
		case tea.KeySpace:
			m.board.AppendSearchChar(' ')
		case tea.KeyRunes:
			for _, r := range msg.Runes {
				m.board.AppendSearchChar(r)
			}
		default:
			switch key {
			case "esc":
				m.board.CancelSearch()
			case "enter":
				m.board.FinishSearch()
			case "backspace":
				m.board.BackspaceSearch()
			case "space", " ":
				m.board.AppendSearchChar(' ')
			}
		}
		return m, nil
	}

	// ═══════════════════════════════════════════════════════════════════════════
	// Vim 'gg' combo handling (bv-yg39)
	// ═══════════════════════════════════════════════════════════════════════════
	if m.board.IsWaitingForG() {
		m.board.ClearWaitingForG()
		if key == "g" {
			m.board.MoveToTop()
			return m, nil
		}
		// Not a second 'g', fall through to normal handling
	}

	// ═══════════════════════════════════════════════════════════════════════════
	// Normal key handling (bv-yg39 enhanced)
	// ═══════════════════════════════════════════════════════════════════════════
	switch key {
	// Basic navigation (existing)
	case "h", "left":
		m.board.MoveLeft()
	case "l", "right":
		m.board.MoveRight()
	case "j", "down":
		m.board.MoveDown()
	case "k", "up":
		m.board.MoveUp()
	case "home":
		m.board.MoveToTop()
	case "G", "end":
		m.board.MoveToBottom()
	case "ctrl+d", "pgdown":
		m.board.PageDown(m.height / 3)
	case "ctrl+u", "pgup":
		m.board.PageUp(m.height / 3)

	// Column jumping (bv-yg39)
	case "1":
		m.board.JumpToColumn(ColOpen)
	case "2":
		m.board.JumpToColumn(ColInProgress)
	case "3":
		m.board.JumpToColumn(ColBlocked)
	case "4":
		m.board.JumpToColumn(ColClosed)
	case "H":
		m.board.JumpToFirstColumn()
	case "L":
		m.board.JumpToLastColumn()

	// Vim-style navigation (bv-yg39)
	// Note: "g" is handled via pendingComboKey mechanism in Update() for gg-combo (bv-6fm0)
	case "0":
		m.board.MoveToTop() // First item in column
	case "$":
		m.board.MoveToBottom() // Last item in column

	// Search (bv-yg39)
	case "/":
		m.board.StartSearch()

	// Search navigation when not in search mode (bv-yg39)
	case "n":
		if m.board.SearchMatchCount() > 0 {
			m.board.NextMatch()
		}
	case "N":
		if m.board.SearchMatchCount() > 0 {
			m.board.PrevMatch()
		}

	// Copy ID to clipboard (bv-yg39)
	case "y":
		if selected := m.board.SelectedIssue(); selected != nil {
			cmd = m.copyTextToClipboardCmd(
				selected.ID,
				fmt.Sprintf("📋 Copied %s to clipboard", selected.ID),
			)
		}

	// Global filter keys (bv-naov) - consistent with list view
	case "o":
		m.setActiveRecipe(nil)
		m.currentFilter = "open"
		m.applyFilter()
		m.statusMsg = "Filter: Open issues"
		m.statusIsError = false
	case "c":
		m.setActiveRecipe(nil)
		m.currentFilter = "closed"
		m.applyFilter()
		m.statusMsg = "Filter: Closed issues"
		m.statusIsError = false
	case "r":
		m.setActiveRecipe(nil)
		m.currentFilter = "ready"
		m.applyFilter()
		m.statusMsg = "Filter: Ready (no blockers)"
		m.statusIsError = false

	// Swimlane mode cycling (bv-wjs0)
	case "s":
		m.board.CycleSwimLaneMode()
		modeName := m.board.GetSwimLaneModeName()
		m.statusMsg = fmt.Sprintf("🔀 Swimlane: %s", modeName)
		m.statusIsError = false

	// Empty column visibility toggle (bv-tf6j)
	case "e":
		m.board.ToggleEmptyColumns()
		visMode := m.board.GetEmptyColumnVisibilityMode()
		hidden := m.board.HiddenColumnCount()
		if hidden > 0 {
			m.statusMsg = fmt.Sprintf("👁 Empty columns: %s (%d hidden)", visMode, hidden)
		} else {
			m.statusMsg = fmt.Sprintf("👁 Empty columns: %s", visMode)
		}
		m.statusIsError = false

	// Inline card expansion (bv-i3ii)
	case "d":
		m.board.ToggleExpand()
		if m.board.HasExpandedCard() {
			m.statusMsg = "📋 Card expanded (d=collapse, j/k=auto-collapse)"
		} else {
			m.statusMsg = "📋 Card collapsed"
		}
		m.statusIsError = false

	// Detail panel (bv-r6kh)
	case "tab":
		m.board.ToggleDetail()
	case "ctrl+j":
		if m.board.IsDetailShown() {
			m.board.DetailScrollDown(3)
		}
	case "ctrl+k":
		if m.board.IsDetailShown() {
			m.board.DetailScrollUp(3)
		}

	// Exit to detail view
	case "enter":
		if selected := m.board.SelectedIssue(); selected != nil {
			m.revealRecipeIssue(selected.ID)
			m.selectListIssueByID(selected.ID)
			m.exitBoardView()
			m.focused = focusList
			if m.isSplitView {
				m.focused = focusDetail
			} else {
				m.showDetails = true
				m.focused = focusDetail
				m.viewport.GotoTop()
			}
			m.syncListWhatIfBatch()
			m.updateViewportContent()
		}
	}
	return m, cmd
}

// handleGraphKeys handles keyboard input when the graph view is focused
func (m *Model) handleGraphKeys(msg tea.KeyMsg) *Model {
	switch msg.String() {
	case "h", "left":
		m.graphView.MoveLeft()
	case "l", "right":
		m.graphView.MoveRight()
	case "j", "down":
		m.graphView.MoveDown()
	case "k", "up":
		m.graphView.MoveUp()
	case "home":
		m.graphView.MoveToStart()
	case "G", "end":
		m.graphView.MoveToEnd()
	case "ctrl+d", "pgdown":
		m.graphView.PageDown()
	case "ctrl+u", "pgup":
		m.graphView.PageUp()
	case "H":
		m.graphView.ScrollLeft()
	case "L":
		m.graphView.ScrollRight()
	case "J":
		m.graphView.ScrollDown()
	case "K":
		m.graphView.ScrollUp()
	case " ":
		m.graphView.ToggleExpand()
	case "enter":
		if selected := m.graphView.SelectedIssue(); selected != nil {
			m.revealRecipeIssue(selected.ID)
			// Find and select in list
			m.selectListIssueByID(selected.ID)
			m.exitGraphView()
			m.focused = focusList
			if m.isSplitView {
				m.focused = focusDetail
			} else {
				m.showDetails = true
				m.focused = focusDetail
				m.viewport.GotoTop()
			}
			m.syncListWhatIfBatch()
			m.updateViewportContent()
		}
	}
	return m
}

func quoteTUIShellWord(word string) string {
	if word == "" {
		return "''"
	}
	safe := true
	for _, r := range word {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '_' || r == '.' || r == '/' || r == ':' || r == '@' || r == '+' || r == '-') {
			safe = false
			break
		}
	}
	if safe {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", "'\"'\"'") + "'"
}

// handleGraphCheckDepKey implements interactive 2-step Pre-Flight Dependency Validation
// ("Check Add Dep A → B") inside the TUI Graph View (W31-4).
func (m *Model) handleGraphCheckDepKey() {
	selected := m.graphView.SelectedIssue()
	if selected == nil {
		m.statusMsg = "❌ No issue selected in Graph view"
		m.statusIsError = true
		return
	}
	fromID := m.graphView.CheckDepFromID()
	// Start (or restart after a previous verdict) picking from the currently selected issue.
	if fromID == "" || m.graphView.CheckDepResult() != nil {
		m.graphView.StartCheckDep(selected.ID)
		m.statusMsg = fmt.Sprintf("🧪 Check Add Dep: %s → navigate to blocker target & press D (Esc to cancel)", selected.ID)
		m.statusIsError = false
		return
	}
	res := m.evaluateGraphCheckDep(fromID, selected.ID)
	m.graphView.SetCheckDepResult(res)
	switch {
	case res.WouldCycle:
		m.statusMsg = "⛔ " + res.Warning
		m.statusIsError = true
	case !res.CanAdd:
		m.statusMsg = "⚠ " + res.Warning
		m.statusIsError = true
	case res.AlreadyExists:
		m.statusMsg = "ℹ " + res.Warning
		m.statusIsError = false
	default:
		msg := fmt.Sprintf("✓ Safe: %s → %s", res.FromID, res.ToID)
		if res.WouldBlockActionable {
			msg += " (blocks ready work)"
		}
		if res.CrossRepo {
			msg += " (cross-repo)"
		}
		if res.Command != "" {
			msg += " • press c to copy: " + res.Command
		}
		m.statusMsg = msg
		m.statusIsError = false
	}
}

// evaluateGraphCheckDep validates adding blocking edge fromID -> toID against the FULL
// unfiltered issue graph (m.issues) so filtered-out intermediate nodes cannot hide multi-hop cycles.
func (m *Model) evaluateGraphCheckDep(fromID, toID string) *graphCheckDepResult {
	res := &graphCheckDepResult{FromID: fromID, ToID: toID}
	fullIssues := m.issues
	idxByID := make(map[string]int, len(fullIssues))
	for i := range fullIssues {
		idxByID[fullIssues[i].ID] = i
	}
	fromIdx, fromOK := idxByID[fromID]
	toIdx, toOK := idxByID[toID]
	if !fromOK || !toOK {
		var missing []string
		if !fromOK {
			missing = append(missing, fromID)
		}
		if !toOK && toID != fromID {
			missing = append(missing, toID)
		}
		res.Warning = fmt.Sprintf("Unknown issue ID(s): %s", strings.Join(missing, ", "))
		return res
	}
	fromIss := &fullIssues[fromIdx]
	toIss := &fullIssues[toIdx]
	fromRepo := strings.TrimSpace(fromIss.SourceRepo)
	toRepo := strings.TrimSpace(toIss.SourceRepo)
	res.CrossRepo = fromRepo != "" && toRepo != "" && !strings.EqualFold(fromRepo, toRepo)

	if fromID == toID {
		res.WouldCycle = true
		res.CyclePath = []string{fromID, toID}
		res.Warning = fmt.Sprintf("Self-dependency %s → %s would create a 1-node cycle", fromID, toID)
		return res
	}
	for _, dep := range fromIss.Dependencies {
		if dep != nil && dep.Type.IsBlocking() && dep.DependsOnID == toID {
			res.CanAdd = true
			res.AlreadyExists = true
			res.Warning = fmt.Sprintf("Blocking dependency %s → %s already exists", fromID, toID)
			return res
		}
	}

	var readiness *model.ReadinessIndex
	if m.analyzer != nil && m.analyzer.Readiness() != nil {
		readiness = m.analyzer.Readiness()
	} else {
		readiness = newTUIReadinessIndex(fullIssues)
	}
	refNow := m.analysisReferenceTime()
	parentChildren := make(map[string][]string)
	for i := range fullIssues {
		for _, dep := range fullIssues[i].Dependencies {
			if dep != nil && dep.Type == model.DepParentChild && dep.DependsOnID != "" {
				parentChildren[dep.DependsOnID] = append(parentChildren[dep.DependsOnID], fullIssues[i].ID)
			}
		}
	}
	hasReadySelfOrDescendant := func(rootID string) bool {
		if readiness.Ready(rootID, refNow) {
			return true
		}
		visited := map[string]bool{rootID: true}
		queue := append([]string(nil), parentChildren[rootID]...)
		for len(queue) > 0 {
			curr := queue[0]
			queue = queue[1:]
			if visited[curr] {
				continue
			}
			visited[curr] = true
			if idx, ok := idxByID[curr]; ok && (fullIssues[idx].Status.IsClosed() || fullIssues[idx].Status.IsTombstone()) {
				continue
			}
			if readiness.Ready(curr, refNow) {
				return true
			}
			queue = append(queue, parentChildren[curr]...)
		}
		return false
	}
	res.WouldBlockActionable = !fromIss.Status.IsClosed() &&
		!fromIss.Status.IsTombstone() &&
		!toIss.Status.IsClosed() &&
		!toIss.Status.IsTombstone() &&
		hasReadySelfOrDescendant(fromID)

	canAdd, cyclePath, warning := analysis.CheckDependencyAddition(fullIssues, fromID, toID)
	res.CanAdd = canAdd
	res.WouldCycle = !canAdd
	res.CyclePath = cyclePath
	res.Warning = warning
	if !canAdd {
		return res
	}

	// Gate br/bd dep add identically to --robot-check-dep (P17-8 / P18A-6 / P20A-3):
	// withhold in historical/time-travel/explicit-DB/provisional/incomplete-authority modes,
	// cross-repo workspace edges, read-only origins, missing workspace working directory,
	// mismatched tracker origins, or flag/control-char injection IDs.
	canEmitCmd := !m.timeTravelMode &&
		strings.TrimSpace(m.asOfRevision) == "" &&
		!m.isExplicitDB &&
		!m.sourceDegraded &&
		!m.authorityIncomplete &&
		!isHistoricalGitBeadsPath(m.beadsPath)
	if canEmitCmd && res.CrossRepo && m.workspaceMode {
		canEmitCmd = false
	}
	cmdFrom, cmdTo := fromID, toID
	trackerCLI := "br"
	if canEmitCmd && (fromIss.Origin != nil || toIss.Origin != nil) {
		o, pOrig := fromIss.Origin, toIss.Origin
		if o == nil || pOrig == nil ||
			strings.TrimSpace(o.ReadOnlyReason) != "" ||
			strings.TrimSpace(pOrig.ReadOnlyReason) != "" {
			canEmitCmd = false
		} else {
			sameTracker := o.Tracker == pOrig.Tracker &&
				o.Database == pOrig.Database &&
				o.WorkingDirectory == pOrig.WorkingDirectory &&
				o.TrackerDirectory == pOrig.TrackerDirectory &&
				o.Executable == pOrig.Executable
			if !sameTracker {
				canEmitCmd = false
			} else {
				if lid := strings.TrimSpace(o.LocalID); lid != "" {
					cmdFrom = lid
				}
				if lid := strings.TrimSpace(pOrig.LocalID); lid != "" {
					cmdTo = lid
				}
				if cmdFrom == cmdTo {
					canEmitCmd = false
				}
				if strings.EqualFold(strings.TrimSpace(o.Tracker), "bd") {
					trackerCLI = "bd"
				}
			}
		}
	} else if canEmitCmd && m.workspaceMode {
		// Workspace issues without verified Origin lack safe local ID + working directory.
		canEmitCmd = false
	}
	isSafeDepArg := func(s string) bool {
		if s == "" || strings.HasPrefix(s, "-") {
			return false
		}
		for _, r := range s {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				return false
			}
		}
		return true
	}
	if canEmitCmd && (!isSafeDepArg(cmdFrom) || !isSafeDepArg(cmdTo)) {
		canEmitCmd = false
	}
	if canEmitCmd && m.workspaceMode {
		if fromIss.Origin == nil || strings.TrimSpace(fromIss.Origin.WorkingDirectory) == "" {
			canEmitCmd = false
		}
	}
	if canEmitCmd {
		if m.workspaceMode {
			res.Command = fmt.Sprintf("cd -- %s && %s dep add %s %s",
				quoteTUIShellWord(fromIss.Origin.WorkingDirectory),
				trackerCLI,
				quoteTUIShellWord(cmdFrom),
				quoteTUIShellWord(cmdTo))
		} else {
			res.Command = fmt.Sprintf("%s dep add %s %s", trackerCLI, quoteTUIShellWord(cmdFrom), quoteTUIShellWord(cmdTo))
		}
	}
	return res
}

// evaluateGraphCycleCutCommand builds a live-verified br/bd dep remove command for
// a cycle-break suggestion, applying the exact same writability, origin, workspace,
// and injection guards as evaluateGraphCheckDep (W32-2).
func (m *Model) evaluateGraphCycleCutCommand(fromID, toID string) string {
	if fromID == "" || toID == "" {
		return ""
	}
	canEmitCmd := !m.timeTravelMode &&
		strings.TrimSpace(m.asOfRevision) == "" &&
		!m.isExplicitDB &&
		!m.sourceDegraded &&
		!m.authorityIncomplete &&
		!isHistoricalGitBeadsPath(m.beadsPath)
	if !canEmitCmd {
		return ""
	}
	fullIssues := m.issues
	if len(fullIssues) == 0 {
		fullIssues = m.graphView.issues
	}
	if len(fullIssues) == 0 && len(m.insightsPanel.issueMap) > 0 {
		ids := make([]string, 0, len(m.insightsPanel.issueMap))
		for id := range m.insightsPanel.issueMap {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		fullIssues = make([]model.Issue, 0, len(ids))
		for _, id := range ids {
			if iss := m.insightsPanel.issueMap[id]; iss != nil {
				fullIssues = append(fullIssues, *iss)
			}
		}
	}
	var fromIss, toIss *model.Issue
	for i := range fullIssues {
		if fullIssues[i].ID == fromID {
			fromIss = &fullIssues[i]
		}
		if fullIssues[i].ID == toID {
			toIss = &fullIssues[i]
		}
	}
	if fromIss == nil || toIss == nil {
		return ""
	}
	// Confirm the blocking dependency still exists live.
	edgeExists := false
	for _, dep := range fromIss.Dependencies {
		if dep != nil && dep.Type.IsBlocking() && dep.DependsOnID == toID {
			edgeExists = true
			break
		}
	}
	if !edgeExists {
		return ""
	}
	fromRepo := strings.TrimSpace(fromIss.SourceRepo)
	toRepo := strings.TrimSpace(toIss.SourceRepo)
	crossRepo := fromRepo != "" && toRepo != "" && !strings.EqualFold(fromRepo, toRepo)
	if crossRepo && m.workspaceMode {
		return ""
	}
	cmdFrom, cmdTo := fromID, toID
	trackerCLI := "br"
	if fromIss.Origin != nil || toIss.Origin != nil {
		o, pOrig := fromIss.Origin, toIss.Origin
		if o == nil || pOrig == nil ||
			strings.TrimSpace(o.ReadOnlyReason) != "" ||
			strings.TrimSpace(pOrig.ReadOnlyReason) != "" {
			return ""
		}
		sameTracker := o.Tracker == pOrig.Tracker &&
			o.Database == pOrig.Database &&
			o.WorkingDirectory == pOrig.WorkingDirectory &&
			o.TrackerDirectory == pOrig.TrackerDirectory &&
			o.Executable == pOrig.Executable
		if !sameTracker {
			return ""
		}
		if lid := strings.TrimSpace(o.LocalID); lid != "" {
			cmdFrom = lid
		}
		if lid := strings.TrimSpace(pOrig.LocalID); lid != "" {
			cmdTo = lid
		}
		if strings.EqualFold(strings.TrimSpace(o.Tracker), "bd") {
			trackerCLI = "bd"
		}
	} else if m.workspaceMode {
		return ""
	}
	isSafeDepArg := func(s string) bool {
		if s == "" || strings.HasPrefix(s, "-") {
			return false
		}
		for _, r := range s {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				return false
			}
		}
		return true
	}
	if !isSafeDepArg(cmdFrom) || !isSafeDepArg(cmdTo) {
		return ""
	}
	if m.workspaceMode {
		if fromIss.Origin == nil || strings.TrimSpace(fromIss.Origin.WorkingDirectory) == "" {
			return ""
		}
		return fmt.Sprintf("cd -- %s && %s dep remove %s %s",
			quoteTUIShellWord(fromIss.Origin.WorkingDirectory),
			trackerCLI,
			quoteTUIShellWord(cmdFrom),
			quoteTUIShellWord(cmdTo))
	}
	return fmt.Sprintf("%s dep remove %s %s", trackerCLI, quoteTUIShellWord(cmdFrom), quoteTUIShellWord(cmdTo))
}

// evaluateGraphCheckDepRemoval preflights removing blocking edge fromID -> toID against
// the full graph + pruned tombstone readiness stubs, scoping Cycles and NewlyUnblocked
// to visibleIssueMap (Graph View or Insights Panel) so hidden repos/filters never leak (W33-2 / P26-A1).
func (m *Model) evaluateGraphCheckDepRemoval(fromID, toID string, visibleIssueMap map[string]*model.Issue) *graphCheckDepResult {
	res := &graphCheckDepResult{
		Operation: "remove",
		FromID:    fromID,
		ToID:      toID,
	}
	fullIssues := m.issues
	if len(fullIssues) == 0 {
		fullIssues = m.graphView.issues
	}
	if len(fullIssues) == 0 && len(visibleIssueMap) > 0 {
		ids := make([]string, 0, len(visibleIssueMap))
		for id := range visibleIssueMap {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		fullIssues = make([]model.Issue, 0, len(ids))
		for _, id := range ids {
			if iss := visibleIssueMap[id]; iss != nil {
				fullIssues = append(fullIssues, *iss)
			}
		}
	}
	byID := make(map[string]model.Issue, len(fullIssues))
	for _, iss := range fullIssues {
		byID[iss.ID] = iss
	}
	fromIss, fromOK := byID[fromID]
	toIss, toOK := byID[toID]
	if !fromOK || !toOK {
		var missing []string
		if !fromOK {
			missing = append(missing, fromID)
		}
		if !toOK && toID != fromID {
			missing = append(missing, toID)
		}
		res.Warning = fmt.Sprintf("Unknown issue ID(s): %s", strings.Join(missing, ", "))
		return res
	}
	fromRepo := strings.TrimSpace(fromIss.SourceRepo)
	toRepo := strings.TrimSpace(toIss.SourceRepo)
	res.CrossRepo = fromRepo != "" && toRepo != "" && !strings.EqualFold(fromRepo, toRepo)

	remInput := fullIssues
	if readiness := m.exportReadiness(); readiness != nil {
		var resolvedStubs []model.Issue
		for _, rid := range readiness.ResolvedIDs() {
			if _, ok := byID[rid]; !ok {
				resolvedStubs = append(resolvedStubs, model.Issue{ID: rid, Status: model.StatusTombstone})
			}
		}
		if len(resolvedStubs) > 0 {
			remInput = make([]model.Issue, 0, len(fullIssues)+len(resolvedStubs))
			remInput = append(remInput, fullIssues...)
			remInput = append(remInput, resolvedStubs...)
		}
	}

	var scopeIDs map[string]bool
	if visibleIssueMap != nil {
		scopeIDs = make(map[string]bool, len(visibleIssueMap))
		for id := range visibleIssueMap {
			if m.candidateIDs == nil || m.candidateIDs[id] {
				scopeIDs[id] = true
			}
		}
	} else if m.candidateIDs != nil {
		scopeIDs = m.candidateIDs
	}

	rem := analysis.CheckDependencyRemovalWithScope(remInput, fromID, toID, scopeIDs, m.analysisReferenceTime())
	res.Exists = rem.Exists
	res.CanRemove = rem.Exists
	res.CyclesBefore = rem.CyclesBefore
	res.CyclesAfter = rem.CyclesAfter
	res.CyclesBroken = rem.CyclesBroken
	res.WouldBreakAllCycles = rem.WouldBreakAllCycles
	res.CyclesTruncated = rem.CyclesTruncated
	res.Warning = rem.Warning
	if rem.Exists {
		res.NewlyUnblocked = rem.NewlyUnblocked
		res.Command = m.evaluateGraphCycleCutCommand(fromID, toID)
	}
	return res
}

// handleGraphCheckDepRemovalKey preflights removing a recommended cycle cut (if selected
// node participates in a cycle) or cycles through removing visible outgoing blocking edges (W33-2).
func (m *Model) handleGraphCheckDepRemovalKey() {
	sel := m.graphView.SelectedIssue()
	if sel == nil {
		m.statusMsg = "Select an issue in Graph view to preflight dependency removal"
		m.statusIsError = false
		return
	}
	var fromID, toID string
	if cb := m.graphView.MatchingCycleBreak(sel.ID); cb != nil {
		fromID, toID = cb.EdgeFrom, cb.EdgeTo
	} else {
		targets := m.graphView.ActiveBlockingTargets(sel.ID)
		if len(targets) == 0 {
			m.graphView.ClearCheckDep()
			m.statusMsg = fmt.Sprintf("%s has no active outgoing blocking dependencies to remove", sel.ID)
			m.statusIsError = false
			return
		}
		fromID = sel.ID
		toID = targets[0]
		if cur := m.graphView.CheckDepResult(); cur != nil && cur.Operation == "remove" && cur.FromID == sel.ID && len(targets) > 1 {
			for i, t := range targets {
				if t == cur.ToID {
					toID = targets[(i+1)%len(targets)]
					break
				}
			}
		}
	}
	res := m.evaluateGraphCheckDepRemoval(fromID, toID, m.graphView.issueMap)
	m.graphView.SetCheckDepResult(res)
	if !res.Exists {
		m.statusMsg = fmt.Sprintf("⚠ %s", res.Warning)
		m.statusIsError = false
		return
	}
	msg := fmt.Sprintf("✂ Remove %s → %s", fromID, toID)
	if res.CyclesBefore > 0 {
		switch {
		case res.CyclesTruncated && res.WouldBreakAllCycles:
			msg += fmt.Sprintf(" • breaks ≥%d (capped) → acyclic", res.CyclesBefore)
		case res.CyclesTruncated && res.CyclesBroken > 0:
			msg += fmt.Sprintf(" • breaks ≥%d (capped)", res.CyclesBroken)
		case res.CyclesTruncated:
			msg += fmt.Sprintf(" • %d cycles (capped, inconclusive)", res.CyclesBefore)
		case res.WouldBreakAllCycles:
			msg += fmt.Sprintf(" • breaks %d/%d → acyclic", res.CyclesBroken, res.CyclesBefore)
		default:
			msg += fmt.Sprintf(" • breaks %d/%d cycles", res.CyclesBroken, res.CyclesBefore)
		}
	}
	if len(res.NewlyUnblocked) > 0 {
		msg += fmt.Sprintf(" • +%d unblocked", len(res.NewlyUnblocked))
	}
	if res.Command != "" {
		msg += " • c copy"
	}
	msg += " • Esc clear"
	m.statusMsg = msg
	m.statusIsError = false
}

// handleInsightsCheckDepRemovalKey preflights removing a recommended or member cycle edge
// directly from Insights PanelCycles, cycling through candidate edges on repeated presses (RC-C41 / P26-A8).
func (m *Model) handleInsightsCheckDepRemovalKey() {
	if m.insightsPanel.focusedPanel != PanelCycles {
		m.statusMsg = "Switch to Cycles panel to preflight cycle-cut dependency removal"
		m.statusIsError = false
		return
	}
	rawCycle := m.insightsPanel.SelectedCycle()
	if len(rawCycle) == 0 {
		m.insightsPanel.SetCycleCutPreflight(nil)
		m.statusMsg = "No cycle selected to preflight"
		m.statusIsError = false
		return
	}
	cycle := rawCycle
	if len(cycle) > 1 && cycle[0] == cycle[len(cycle)-1] {
		cycle = cycle[:len(cycle)-1]
	}
	nodeSet := make(map[string]bool, len(cycle))
	for _, id := range cycle {
		nodeSet[id] = true
	}

	// Build O(deg) blocking adjacency for nodes in this cycle so we never invoke
	// full Tarjan SCC recomputation per candidate edge (P26-A8).
	blockingOut := make(map[string]map[string]bool, len(cycle))
	registerDeps := func(iss *model.Issue) {
		if iss == nil || !nodeSet[iss.ID] {
			return
		}
		// Last-record-wins dedup matching loader/analysis semantics when duplicate IDs appear.
		delete(blockingOut, iss.ID)
		for _, dep := range iss.Dependencies {
			if dep == nil || !dep.Type.IsBlocking() || dep.DependsOnID == "" {
				continue
			}
			if !nodeSet[dep.DependsOnID] {
				continue
			}
			if blockingOut[iss.ID] == nil {
				blockingOut[iss.ID] = make(map[string]bool)
			}
			blockingOut[iss.ID][dep.DependsOnID] = true
		}
	}
	if len(m.issues) > 0 {
		for i := range m.issues {
			registerDeps(&m.issues[i])
		}
	} else {
		for _, iss := range m.insightsPanel.issueMap {
			registerDeps(iss)
		}
	}

	type edgePair struct {
		from string
		to   string
	}
	hasEdge := func(from, to string) bool {
		return from != "" && to != "" && blockingOut[from][to]
	}
	seen := make(map[edgePair]bool)
	validEdges := make([]edgePair, 0, len(cycle)+2)
	addValid := func(from, to string) bool {
		if !hasEdge(from, to) {
			return false
		}
		ep := edgePair{from: from, to: to}
		if seen[ep] {
			return false
		}
		seen[ep] = true
		validEdges = append(validEdges, ep)
		return true
	}

	// Prioritize recommended CycleBreak cuts touching this cycle.
	if m.insightsPanel.advancedInsights != nil && m.insightsPanel.advancedInsights.CycleBreak != nil {
		for _, s := range m.insightsPanel.advancedInsights.CycleBreak.Suggestions {
			if nodeSet[s.EdgeFrom] && nodeSet[s.EdgeTo] {
				addValid(s.EdgeFrom, s.EdgeTo)
			}
		}
	}
	// Prefer forward consecutive edges along the selected cycle; only fall back to
	// reverse orientation if zero forward edges exist (avoids admitting reverse chords).
	if len(cycle) == 1 {
		addValid(cycle[0], cycle[0])
	} else {
		forwardFound := false
		for i := 0; i < len(cycle); i++ {
			u := cycle[i]
			v := cycle[(i+1)%len(cycle)]
			if hasEdge(u, v) {
				forwardFound = true
				addValid(u, v)
			}
		}
		if !forwardFound {
			for i := 0; i < len(cycle); i++ {
				u := cycle[i]
				v := cycle[(i+1)%len(cycle)]
				addValid(v, u)
			}
		}
	}

	if len(validEdges) == 0 {
		m.insightsPanel.SetCycleCutPreflight(nil)
		m.statusMsg = "No removable blocking edge found for selected cycle"
		m.statusIsError = false
		return
	}

	chosenEdge := validEdges[0]
	if cur := m.insightsPanel.CycleCutPreflight(); cur != nil && len(validEdges) > 1 {
		for i, ep := range validEdges {
			if ep.from == cur.FromID && ep.to == cur.ToID {
				chosenEdge = validEdges[(i+1)%len(validEdges)]
				break
			}
		}
	}

	// Evaluate only the single chosen edge against the Insights panel's visible scope (P26-A1/A8).
	chosen := m.evaluateGraphCheckDepRemoval(chosenEdge.from, chosenEdge.to, m.insightsPanel.issueMap)
	if !chosen.Exists {
		m.insightsPanel.SetCycleCutPreflight(nil)
		m.statusMsg = "No removable blocking edge found for selected cycle"
		m.statusIsError = false
		return
	}
	m.insightsPanel.SetCycleCutPreflight(chosen)

	msg := fmt.Sprintf("✂ Remove %s → %s", chosen.FromID, chosen.ToID)
	if chosen.CyclesBefore > 0 {
		switch {
		case chosen.CyclesTruncated && chosen.WouldBreakAllCycles:
			msg += fmt.Sprintf(" • breaks ≥%d (capped) → acyclic", chosen.CyclesBefore)
		case chosen.CyclesTruncated && chosen.CyclesBroken > 0:
			msg += fmt.Sprintf(" • breaks ≥%d (capped)", chosen.CyclesBroken)
		case chosen.CyclesTruncated:
			msg += fmt.Sprintf(" • %d cycles (capped, inconclusive)", chosen.CyclesBefore)
		case chosen.WouldBreakAllCycles:
			msg += fmt.Sprintf(" • breaks %d/%d → acyclic", chosen.CyclesBroken, chosen.CyclesBefore)
		default:
			msg += fmt.Sprintf(" • breaks %d/%d cycles", chosen.CyclesBroken, chosen.CyclesBefore)
		}
	}
	if len(chosen.NewlyUnblocked) > 0 {
		msg += fmt.Sprintf(" • +%d unblocked", len(chosen.NewlyUnblocked))
	}
	if chosen.Command != "" {
		msg += " • c copy"
	} else {
		msg += " • command withheld"
	}
	m.statusMsg = msg
	m.statusIsError = false
}

// handleGraphWhatIfBatchKey toggles the selected graph node in multi-issue Batch What-If (W32-1).
func (m *Model) handleGraphWhatIfBatchKey() {
	sel := m.graphView.SelectedIssue()
	if sel == nil {
		m.statusMsg = "Select an issue in Graph view to toggle Batch What-If"
		m.statusIsError = false
		return
	}
	if isClosedLikeStatus(sel.Status) {
		m.statusMsg = fmt.Sprintf("%s is already closed — select an open issue for Batch What-If", sel.ID)
		m.statusIsError = false
		return
	}
	scopedAn, scopedStats, _ := m.activeScopeAnalysis()
	if scopedAn == nil {
		scopedAn = m.analyzer
	}
	if scopedStats == nil {
		scopedStats = m.analysis
	}
	alreadySelected := m.graphView.IsInWhatIfBatch(sel.ID)
	if !alreadySelected && scopedAn == nil {
		m.statusMsg = "Analysis unavailable for Batch What-If"
		m.statusIsError = false
		return
	}
	added := m.graphView.ToggleWhatIfBatch(sel.ID)
	batchIDs := m.graphView.WhatIfBatchIDs()
	if len(batchIDs) == 0 {
		m.graphView.SetWhatIfBatchResult(nil)
		m.statusMsg = "Batch What-If cleared"
		m.statusIsError = false
		return
	}
	if scopedAn == nil {
		m.graphView.SetWhatIfBatchResult(nil)
		m.statusMsg = "Analysis unavailable for Batch What-If"
		m.statusIsError = false
		return
	}
	res := scopedAn.ComputeWhatIfBatch(batchIDs, scopedStats)
	m.graphView.SetWhatIfBatchResult(res)
	verb := "Added"
	if !added {
		verb = "Removed"
	}
	if res != nil {
		extra := ""
		if res.SynergyUnblocks > 0 {
			extra = fmt.Sprintf(", ★ %d synergy", res.SynergyUnblocks)
		}
		m.statusMsg = fmt.Sprintf("⚡ Batch What-If (%d): %s %s → +%d direct (+%d total%s) • Esc clear",
			len(batchIDs), verb, sel.ID, res.Delta.DirectUnblocks, res.Delta.TransitiveUnblocks, extra)
	} else {
		m.statusMsg = fmt.Sprintf("⚡ Batch What-If (%d): %s %s", len(batchIDs), verb, sel.ID)
	}
	m.statusIsError = false
}

// handleActionableWhatIfBatchKey toggles the selected track item in multi-issue Batch What-If (W32-1).
func (m *Model) handleActionableWhatIfBatchKey() {
	id := m.actionableView.SelectedIssueID()
	if id == "" {
		m.statusMsg = "Select an actionable item to toggle Batch What-If"
		m.statusIsError = false
		return
	}
	scopedAn, scopedStats, _ := m.activeScopeAnalysis()
	if scopedAn == nil {
		scopedAn = m.analyzer
	}
	if scopedStats == nil {
		scopedStats = m.analysis
	}
	alreadySelected := m.actionableView.IsInWhatIfBatch(id)
	if !alreadySelected && scopedAn == nil {
		m.statusMsg = "Analysis unavailable for Batch What-If"
		m.statusIsError = false
		return
	}
	added := m.actionableView.ToggleWhatIfBatch(id)
	batchIDs := m.actionableView.WhatIfBatchIDs()
	if len(batchIDs) == 0 {
		m.actionableView.SetWhatIfBatchResult(nil)
		m.statusMsg = "Batch What-If cleared"
		m.statusIsError = false
		return
	}
	if scopedAn == nil {
		m.actionableView.SetWhatIfBatchResult(nil)
		m.statusMsg = "Analysis unavailable for Batch What-If"
		m.statusIsError = false
		return
	}
	res := scopedAn.ComputeWhatIfBatch(batchIDs, scopedStats)
	m.actionableView.SetWhatIfBatchResult(res)
	verb := "Added"
	if !added {
		verb = "Removed"
	}
	if res != nil {
		extra := ""
		if res.SynergyUnblocks > 0 {
			extra = fmt.Sprintf(", ★ %d synergy", res.SynergyUnblocks)
		}
		m.statusMsg = fmt.Sprintf("⚡ Batch What-If (%d): %s %s → +%d direct (+%d total%s) • Esc clear",
			len(batchIDs), verb, id, res.Delta.DirectUnblocks, res.Delta.TransitiveUnblocks, extra)
	} else {
		m.statusMsg = fmt.Sprintf("⚡ Batch What-If (%d): %s %s", len(batchIDs), verb, id)
	}
	m.statusIsError = false
}

// handleBoardWhatIfBatchKey toggles the selected Kanban card in multi-issue Batch What-If (W35-6).
func (m *Model) handleBoardWhatIfBatchKey() {
	sel := m.board.SelectedIssue()
	if sel == nil {
		m.statusMsg = "Select a card in Board view to toggle Batch What-If"
		m.statusIsError = false
		return
	}
	if isClosedLikeStatus(sel.Status) {
		m.statusMsg = fmt.Sprintf("%s is already closed — select an open issue for Batch What-If", sel.ID)
		m.statusIsError = false
		return
	}
	scopedAn, scopedStats, _ := m.activeScopeAnalysis()
	if scopedAn == nil {
		scopedAn = m.analyzer
	}
	if scopedStats == nil {
		scopedStats = m.analysis
	}
	alreadySelected := m.board.IsInWhatIfBatch(sel.ID)
	if !alreadySelected && scopedAn == nil {
		m.statusMsg = "Analysis unavailable for Batch What-If"
		m.statusIsError = false
		return
	}
	added := m.board.ToggleWhatIfBatch(sel.ID)
	batchIDs := m.board.WhatIfBatchIDs()
	if len(batchIDs) == 0 {
		m.board.SetWhatIfBatchResult(nil)
		m.statusMsg = "Batch What-If cleared"
		m.statusIsError = false
		return
	}
	if scopedAn == nil {
		m.board.SetWhatIfBatchResult(nil)
		m.statusMsg = "Analysis unavailable for Batch What-If"
		m.statusIsError = false
		return
	}
	res := scopedAn.ComputeWhatIfBatch(batchIDs, scopedStats)
	m.board.SetWhatIfBatchResult(res)
	verb := "Added"
	if !added {
		verb = "Removed"
	}
	if res != nil {
		extra := ""
		if res.SynergyUnblocks > 0 {
			extra = fmt.Sprintf(", ★ %d synergy", res.SynergyUnblocks)
		}
		m.statusMsg = fmt.Sprintf("⚡ Batch What-If (%d): %s %s → +%d direct (+%d total%s) • Esc clear",
			len(batchIDs), verb, sel.ID, res.Delta.DirectUnblocks, res.Delta.TransitiveUnblocks, extra)
	} else {
		m.statusMsg = fmt.Sprintf("⚡ Batch What-If (%d): %s %s", len(batchIDs), verb, sel.ID)
	}
	m.statusIsError = false
}

// handleTreeWhatIfBatchKey toggles the selected Tree node in multi-issue Batch What-If (W38-5).
func (m *Model) handleTreeWhatIfBatchKey() {
	sel := m.tree.SelectedIssue()
	if sel == nil {
		m.statusMsg = "Select an issue in Tree view to toggle Batch What-If"
		m.statusIsError = false
		return
	}
	if isClosedLikeStatus(sel.Status) {
		m.statusMsg = fmt.Sprintf("%s is already closed — select an open issue for Batch What-If", sel.ID)
		m.statusIsError = false
		return
	}
	scopedAn, scopedStats, _ := m.activeScopeAnalysis()
	if scopedAn == nil {
		scopedAn = m.analyzer
	}
	if scopedStats == nil {
		scopedStats = m.analysis
	}
	alreadySelected := m.tree.IsInWhatIfBatch(sel.ID)
	if !alreadySelected && scopedAn == nil {
		m.statusMsg = "Analysis unavailable for Batch What-If"
		m.statusIsError = false
		return
	}
	added := m.tree.ToggleWhatIfBatch(sel.ID)
	batchIDs := m.tree.WhatIfBatchIDs()
	if len(batchIDs) == 0 {
		m.tree.SetWhatIfBatchResult(nil)
		m.statusMsg = "Batch What-If cleared"
		m.statusIsError = false
		return
	}
	if scopedAn == nil {
		m.tree.SetWhatIfBatchResult(nil)
		m.statusMsg = "Analysis unavailable for Batch What-If"
		m.statusIsError = false
		return
	}
	res := scopedAn.ComputeWhatIfBatch(batchIDs, scopedStats)
	m.tree.SetWhatIfBatchResult(res)
	verb := "Added"
	if !added {
		verb = "Removed"
	}
	if res != nil {
		extra := ""
		if res.SynergyUnblocks > 0 {
			extra = fmt.Sprintf(", ★ %d synergy", res.SynergyUnblocks)
		}
		m.statusMsg = fmt.Sprintf("⚡ Batch What-If (%d): %s %s → +%d direct (+%d total%s) • Esc clear",
			len(batchIDs), verb, sel.ID, res.Delta.DirectUnblocks, res.Delta.TransitiveUnblocks, extra)
	} else {
		m.statusMsg = fmt.Sprintf("⚡ Batch What-If (%d): %s %s", len(batchIDs), verb, sel.ID)
	}
	m.statusIsError = false
}

func (m *Model) copyInsightsPriorityOrClaimCommandCmd() tea.Cmd {
	if m.insightsPanel.showHeatmap && !m.insightsPanel.heatmapDrill {
		m.statusMsg = "Press Enter on a heatmap cell first to select a specific issue"
		m.statusIsError = false
		return nil
	}
	selID := m.insightsPanel.SelectedIssueID()
	if selID == "" {
		m.statusMsg = "No issue selected in Priority panel"
		m.statusIsError = false
		return nil
	}
	return m.copyIssueTrackerCommandCmd(selID, true)
}

// copyFocusedIssueTrackerCommandCmd copies the verified live tracker command
// (Claim -> Priority Hint -> Show) for the currently selected issue in any TUI view (W40-2).
func (m *Model) copyFocusedIssueTrackerCommandCmd() tea.Cmd {
	if m.focused == focusInsights && m.insightsPanel.IsHeatmapActive() && !m.insightsPanel.heatmapDrill {
		m.statusMsg = "Press Enter on a heatmap cell first to select a specific issue"
		m.statusIsError = false
		return nil
	}
	iss := m.focusedIssueForSessions()
	if iss == nil || strings.TrimSpace(iss.ID) == "" {
		m.statusMsg = "No issue selected to copy tracker command"
		m.statusIsError = false
		return nil
	}
	return m.copyIssueTrackerCommandCmd(iss.ID, false)
}

func (m *Model) copyIssueTrackerCommandCmd(issueID string, preferPriority bool) tea.Cmd {
	if strings.TrimSpace(issueID) == "" {
		m.statusMsg = "No issue selected to copy tracker command"
		m.statusIsError = false
		return nil
	}
	isHistoricalOrStale := m.timeTravelMode ||
		strings.TrimSpace(m.asOfRevision) != "" ||
		strings.TrimSpace(m.sourceStaleReason) != "" ||
		isHistoricalGitBeadsPath(m.beadsPath)
	if isHistoricalOrStale {
		m.statusMsg = "Read-only/historical snapshot: tracker commands disabled"
		m.statusIsError = false
		return nil
	}
	iss := m.resolveLiveIssue(issueID, nil)
	if iss == nil {
		m.statusMsg = "Selected issue is not available"
		m.statusIsError = false
		return nil
	}
	if iss.Origin != nil && strings.Contains(strings.ToLower(iss.Origin.ReadOnlyReason), "historical") {
		m.statusMsg = "Read-only/historical snapshot: tracker commands disabled"
		m.statusIsError = false
		return nil
	}
	canMutate := m.sessionCommandsWritable() && !m.hasReadOnlyIssueOrigin(issueID)
	tryPriority := func() tea.Cmd {
		if !canMutate {
			return nil
		}
		if hint := m.activeScopePriorityHints()[issueID]; hint != nil && hint.SuggestedPriority != hint.CurrentPriority {
			if cmd, _ := iss.MutationAction(model.MutationSetPriority, nil, strconv.Itoa(hint.SuggestedPriority)); cmd != nil &&
				(!m.workspaceMode || strings.TrimSpace(cmd.WorkingDirectory) != "") {
				return m.copyTextToClipboardCmd(cmd.Shell, "📋 Copied: "+cmd.Shell)
			}
		}
		return nil
	}
	readiness := m.exportReadiness()
	claimable := canMutate && readiness != nil && readiness.Claimable(issueID, m.analysisReferenceTime())
	actions := iss.Actions(claimable)
	tryClaim := func() tea.Cmd {
		if !canMutate {
			return nil
		}
		if actions.Claim != nil && (!m.workspaceMode || strings.TrimSpace(actions.Claim.WorkingDirectory) != "") {
			return m.copyTextToClipboardCmd(actions.Claim.Shell, "📋 Copied: "+actions.Claim.Shell)
		}
		return nil
	}
	if preferPriority {
		if cmd := tryPriority(); cmd != nil {
			return cmd
		}
		if cmd := tryClaim(); cmd != nil {
			return cmd
		}
	} else {
		if cmd := tryClaim(); cmd != nil {
			return cmd
		}
		if cmd := tryPriority(); cmd != nil {
			return cmd
		}
	}
	if actions.Show != nil && (!m.workspaceMode || strings.TrimSpace(actions.Show.WorkingDirectory) != "") {
		return m.copyTextToClipboardCmd(actions.Show.Shell, "📋 Copied show command: "+actions.Show.Shell)
	}
	reason := strings.TrimSpace(actions.UnavailableReason)
	if reason == "" {
		reason = "source has no verified live tracker route"
	}
	m.statusMsg = "No verified tracker command available: " + reason
	m.statusIsError = false
	return nil
}

func (m *Model) toggleAlertsPanel() {
	if m.showAlertsPanel {
		m.showAlertsPanel = false
		m.focused = m.restoreTopModalOrListFocus()
		m.ensureActiveModalInputFocus()
		return
	}
	if len(m.activeScopedAlerts()) > 0 {
		m.recordSavedViewFocus()
		m.showAlertsPanel = true
		m.alertsTab = 0
		m.alertsCursor = 0
		m.alertsSeverityFilter = ""
		m.suggestionsTypeFilter = ""
	} else if len(m.activeScopedSuggestions()) > 0 {
		m.recordSavedViewFocus()
		m.showAlertsPanel = true
		m.alertsTab = 1
		m.suggestionsCursor = 0
		m.alertsSeverityFilter = ""
		m.suggestionsTypeFilter = ""
	} else if len(m.alertsSkippedChecks) > 0 {
		m.recordSavedViewFocus()
		m.showAlertsPanel = true
		m.alertsTab = 0
		m.alertsCursor = 0
		m.alertsSeverityFilter = ""
		m.suggestionsTypeFilter = ""
	} else {
		m.statusMsg = "No active alerts"
		m.statusIsError = false
	}
}

func (m *Model) hasListWhatIfBatch() bool {
	return len(m.listWhatIfBatchIDs) > 0
}

func (m *Model) clearListWhatIfBatch() {
	m.listWhatIfBatchIDs = nil
	m.listWhatIfBatchSet = nil
	m.listWhatIfBatchResult = nil
	m.insightsPanel.SetWhatIfBatch(nil, nil)
	m.updateListDelegate()
}

func (m *Model) syncListWhatIfBatch() {
	if len(m.listWhatIfBatchIDs) == 0 {
		return
	}
	scoped := m.candidateScopedIssues()
	present := make(map[string]bool, len(scoped))
	for _, iss := range scoped {
		present[iss.ID] = true
	}
	if !m.isSprintView && m.focused != focusInsights && m.currentFilter != "" && m.currentFilter != "all" {
		sourceItems := m.list.Items()
		if m.recipeGroupingActive() && len(m.recipeListItems) > 0 {
			sourceItems = m.recipeListItems
		}
		visiblePresent := make(map[string]bool, len(sourceItems))
		for _, raw := range sourceItems {
			if ii, ok := raw.(IssueItem); ok && present[ii.Issue.ID] {
				visiblePresent[ii.Issue.ID] = true
			}
		}
		present = visiblePresent
	}
	kept := make([]string, 0, len(m.listWhatIfBatchIDs))
	keptSet := make(map[string]bool, len(m.listWhatIfBatchIDs))
	for _, id := range m.listWhatIfBatchIDs {
		if present[id] && !keptSet[id] {
			kept = append(kept, id)
			keptSet[id] = true
		}
	}
	if len(kept) == 0 {
		m.clearListWhatIfBatch()
		return
	}
	m.listWhatIfBatchIDs = kept
	m.listWhatIfBatchSet = keptSet
	m.listWhatIfBatchResult = nil
	scopedAn, scopedStats, _ := m.activeScopeAnalysis()
	if scopedAn == nil {
		scopedAn = m.analyzer
	}
	if scopedStats == nil {
		scopedStats = m.analysis
	}
	if scopedAn != nil {
		m.listWhatIfBatchResult = scopedAn.ComputeWhatIfBatch(kept, scopedStats)
	}
	m.insightsPanel.SetWhatIfBatch(m.listWhatIfBatchSet, m.listWhatIfBatchResult)
	m.updateListDelegate()
}

func (m *Model) handleListWhatIfBatchKey() {
	sel, errMsg := m.selectedIssueForActionWithReason()
	if sel == nil {
		if errMsg != "" {
			m.statusMsg = errMsg
		} else {
			m.statusMsg = "No issue selected for Batch What-If"
		}
		m.statusIsError = false
		return
	}
	m.handleListWhatIfBatchToggle(sel)
}

func (m *Model) handleListWhatIfBatchToggle(sel *model.Issue) {
	if sel == nil {
		m.statusMsg = "No issue selected for Batch What-If"
		m.statusIsError = false
		return
	}
	scopedAn, scopedStats, _ := m.activeScopeAnalysis()
	if scopedAn == nil {
		scopedAn = m.analyzer
	}
	if scopedStats == nil {
		scopedStats = m.analysis
	}
	alreadySelected := m.listWhatIfBatchSet != nil && m.listWhatIfBatchSet[sel.ID]
	if !alreadySelected && scopedAn == nil {
		m.statusMsg = "Analysis unavailable for Batch What-If"
		m.statusIsError = false
		return
	}
	added := false
	if alreadySelected {
		nextIDs := make([]string, 0, len(m.listWhatIfBatchIDs))
		nextSet := make(map[string]bool, len(m.listWhatIfBatchIDs))
		for _, id := range m.listWhatIfBatchIDs {
			if id == sel.ID {
				continue
			}
			nextIDs = append(nextIDs, id)
			nextSet[id] = true
		}
		m.listWhatIfBatchIDs = nextIDs
		m.listWhatIfBatchSet = nextSet
	} else {
		added = true
		nextSet := make(map[string]bool, len(m.listWhatIfBatchSet)+1)
		for k, v := range m.listWhatIfBatchSet {
			nextSet[k] = v
		}
		nextSet[sel.ID] = true
		m.listWhatIfBatchIDs = append(append([]string(nil), m.listWhatIfBatchIDs...), sel.ID)
		m.listWhatIfBatchSet = nextSet
	}
	m.listWhatIfBatchResult = nil
	if len(m.listWhatIfBatchIDs) == 0 {
		m.clearListWhatIfBatch()
		m.statusMsg = "Batch What-If cleared"
		m.statusIsError = false
		return
	}
	if scopedAn == nil {
		m.insightsPanel.SetWhatIfBatch(m.listWhatIfBatchSet, nil)
		m.updateListDelegate()
		m.statusMsg = "Analysis unavailable for Batch What-If"
		m.statusIsError = false
		return
	}
	res := scopedAn.ComputeWhatIfBatch(m.listWhatIfBatchIDs, scopedStats)
	m.listWhatIfBatchResult = res
	m.insightsPanel.SetWhatIfBatch(m.listWhatIfBatchSet, m.listWhatIfBatchResult)
	m.updateListDelegate()
	verb := "Added"
	if !added {
		verb = "Removed"
	}
	if res != nil {
		extra := ""
		if res.SynergyUnblocks > 0 {
			extra = fmt.Sprintf(", ★ %d synergy", res.SynergyUnblocks)
		}
		m.statusMsg = fmt.Sprintf("⚡ Batch What-If (%d): %s %s → +%d direct (+%d total%s) • Esc clear",
			len(m.listWhatIfBatchIDs), verb, sel.ID, res.Delta.DirectUnblocks, res.Delta.TransitiveUnblocks, extra)
	} else {
		m.statusMsg = fmt.Sprintf("⚡ Batch What-If (%d): %s %s", len(m.listWhatIfBatchIDs), verb, sel.ID)
	}
	m.statusIsError = false
}

// handleTreeKeys handles keyboard input when tree view is focused (#218).
func (m *Model) handleTreeKeys(msg tea.KeyMsg) *Model {
	switch msg.String() {
	case "j", "down":
		m.tree.MoveDown()
		m.syncTreeSelectionToDetail(true)
	case "k", "up":
		m.tree.MoveUp()
		m.syncTreeSelectionToDetail(true)
	case "enter", " ":
		m.tree.ToggleExpand()
		m.syncTreeSelectionToDetail(false)
	case "h", "left":
		m.tree.CollapseOrJumpToParent()
		m.syncTreeSelectionToDetail(true)
	case "l", "right":
		m.tree.ExpandOrMoveToChild()
		m.syncTreeSelectionToDetail(true)
	case "home":
		m.tree.JumpToTop()
		m.syncTreeSelectionToDetail(true)
	case "G", "end":
		m.tree.JumpToBottom()
		m.syncTreeSelectionToDetail(true)
	case "X":
		m.tree.ExpandAll()
		m.syncTreeSelectionToDetail(false)
	case "Z":
		m.tree.CollapseAll()
		m.syncTreeSelectionToDetail(true)
	case "b", "m":
		m.tree.CycleMode()
		m.syncTreeSelectionToDetail(true)
		m.statusMsg = "🌳 Tree mode: " + m.tree.ModeName()
		m.statusIsError = false
	case "d", "\\", "|":
		m.toggleTreeDetails()
	case "ctrl+j":
		if m.treeDetailsEnabled {
			m.viewport.LineDown(3)
		} else if m.tree.IsDetailShown() {
			m.tree.DetailScrollDown(3)
		}
	case "ctrl+k":
		if m.treeDetailsEnabled {
			m.viewport.LineUp(3)
		} else if m.tree.IsDetailShown() {
			m.tree.DetailScrollUp(3)
		}
	case "ctrl+d", "pgdown":
		m.tree.PageDown()
		m.syncTreeSelectionToDetail(true)
	case "ctrl+u", "pgup":
		m.tree.PageUp()
		m.syncTreeSelectionToDetail(true)
	case "E":
		m.exitTreeToFlatList()
	case "esc":
		if m.tree.HasWhatIfBatch() {
			m.tree.ClearWhatIfBatch()
			m.statusMsg = "Batch What-If cleared"
			m.statusIsError = false
			return m
		}
		// Return to flat list presentation preserving active filters & selection.
		m.exitTreeToFlatList()
	case "tab":
		// When details are enabled, Tab switches focus between the tree and details.
		// When details are disabled, Tab must not enable them implicitly (#218).
		if m.treeDetailsEnabled {
			m.focused = focusDetail
			m.syncTreeSelectionToDetail(false)
		}
	}
	return m
}

// handleActionableKeys handles keyboard input when actionable view is focused
func (m *Model) handleActionableKeys(msg tea.KeyMsg) *Model {
	switch msg.String() {
	case "j", "down":
		m.actionableView.MoveDown()
	case "k", "up":
		m.actionableView.MoveUp()
	case "ctrl+d", "pgdown":
		m.actionableView.PageDown()
	case "ctrl+u", "pgup":
		m.actionableView.PageUp()
	case "home":
		m.actionableView.GoToStart()
	case "G", "end":
		m.actionableView.GoToEnd()
	case "enter":
		// Jump to selected issue in list view
		selectedID := m.actionableView.SelectedIssueID()
		if selectedID != "" {
			m.revealRecipeIssue(selectedID)
			m.selectListIssueByID(selectedID)
			m.exitActionableView()
			m.focused = focusList
			if m.isSplitView {
				m.focused = focusDetail
			} else {
				m.showDetails = true
				m.focused = focusDetail
				m.viewport.GotoTop()
			}
			m.syncListWhatIfBatch()
			m.updateViewportContent()
		}
	}
	return m
}

// handleHistoryKeys handles keyboard input when history view is focused. It
// returns commands produced by the embedded text input (notably clipboard
// paste commands) so the Bubble Tea runtime can execute them.
func (m *Model) handleHistoryKeys(msg tea.KeyMsg) (*Model, tea.Cmd) {
	// Handle search input when active (bv-nkrj)
	if m.historyView.IsSearchActive() {
		switch msg.String() {
		case "esc":
			m.historyView.CancelSearch()
			m.endEmbeddedTextInputSession(embeddedTextInputHistorySearch)
			m.statusMsg = "🔍 Search cancelled"
			m.statusIsError = false
			return m, nil
		case "enter":
			// Confirm search (blur input, keep current query/filter active)
			m.historyView.FinishSearch()
			m.endEmbeddedTextInputSession(embeddedTextInputHistorySearch)
			return m, nil
		case "tab":
			// Cycle scoped search mode (All -> Commit -> Author -> Bead -> SHA -> All)
			m.historyView.CycleSearchMode()
			m.statusMsg = fmt.Sprintf("🔍 Search mode: %s", m.historyView.GetSearchModeName())
			m.statusIsError = false
			return m, nil
		default:
			// Forward to search input
			inputCmd := m.updateHistorySearchInput(msg)
			return m, m.scopeEmbeddedTextInputCmd(embeddedTextInputHistorySearch, inputCmd)
		}
	}

	// Handle file tree navigation when file tree has focus (bv-190l)
	if m.historyView.FileTreeHasFocus() {
		switch msg.String() {
		case "j", "down":
			m.historyView.MoveDownFileTree()
			return m, nil
		case "k", "up":
			m.historyView.MoveUpFileTree()
			return m, nil
		case "ctrl+d", "pgdown":
			m.historyView.PageDown()
			return m, nil
		case "ctrl+u", "pgup":
			m.historyView.PageUp()
			return m, nil
		case "home":
			m.historyView.MoveToStartFileTree()
			return m, nil
		case "G", "end":
			m.historyView.MoveToEndFileTree()
			return m, nil
		case "enter":
			// Toggle filter on selected file or directory (bv-190l)
			node := m.historyView.SelectedFileNode()
			if node != nil {
				m.historyView.SelectFile()
				if filter := m.historyView.GetFileFilter(); filter != "" {
					m.statusMsg = fmt.Sprintf("📁 Filtering by: %s", filter)
				} else {
					m.statusMsg = "📁 File filter cleared"
				}
				m.statusIsError = false
			}
			return m, nil
		case "l", "right", " ":
			// Expand/collapse directory, or select file for filtering
			node := m.historyView.SelectedFileNode()
			if node != nil {
				if node.IsDir {
					m.historyView.ToggleExpandFile()
				} else {
					m.historyView.SelectFile()
					if filter := m.historyView.GetFileFilter(); filter != "" {
						m.statusMsg = fmt.Sprintf("📁 Filtering by: %s", filter)
					} else {
						m.statusMsg = "📁 File filter cleared"
					}
					m.statusIsError = false
				}
			}
			return m, nil
		case "h", "left":
			// Collapse directory
			m.historyView.CollapseFileNode()
			return m, nil
		case "backspace":
			if m.historyView.GetFileFilter() != "" {
				m.historyView.ClearFileFilter()
				m.statusMsg = "📁 File filter cleared"
				m.statusIsError = false
			} else {
				m.historyView.CollapseFileNode()
			}
			return m, nil
		case "esc":
			// If filter is active, clear it; otherwise close file tree panel
			if m.historyView.GetFileFilter() != "" {
				m.historyView.ClearFileFilter()
				m.statusMsg = "📁 File filter cleared"
			} else {
				m.historyView.ToggleFileTree()
				m.statusMsg = "📁 File tree hidden"
			}
			m.statusIsError = false
			return m, nil
		case "f", "F":
			m.historyView.ToggleFileTree()
			m.statusMsg = "📁 File tree hidden"
			m.statusIsError = false
			return m, nil
		case "tab":
			// Advance focus cleanly from file tree back to primary list pane
			m.historyView.SetFileTreeFocus(false)
			m.historyView.ResetMainFocus()
			return m, nil
		}
	}

	var cmd tea.Cmd
	switch msg.String() {
	case "/":
		// Start search (bv-nkrj)
		focusCmd := m.historyView.StartSearch()
		m.statusMsg = "🔍 Type to search commits, beads, authors..."
		m.statusIsError = false
		return m, m.beginEmbeddedTextInputSession(embeddedTextInputHistorySearch, focusCmd)
	case "v":
		// Toggle between Bead mode and Git mode (bv-tl3n)
		m.historyView.ToggleViewMode()
		if m.historyView.IsGitMode() {
			m.statusMsg = "🔀 Git Mode: commits on left, related beads on right"
		} else {
			m.statusMsg = "📦 Bead Mode: beads on left, commits on right"
		}
		m.statusIsError = false
	case "j", "down":
		if m.historyView.IsGitMode() {
			m.historyView.MoveDownGit()
		} else {
			m.historyView.MoveDown()
		}
	case "k", "up":
		if m.historyView.IsGitMode() {
			m.historyView.MoveUpGit()
		} else {
			m.historyView.MoveUp()
		}
	case "ctrl+d", "pgdown":
		m.historyView.PageDown()
	case "ctrl+u", "pgup":
		m.historyView.PageUp()
	case "home":
		if m.historyView.IsGitMode() {
			m.historyView.MoveToStartGit()
		} else {
			m.historyView.MoveToStart()
		}
	case "G", "end":
		if m.historyView.IsGitMode() {
			m.historyView.MoveToEndGit()
		} else {
			m.historyView.MoveToEnd()
		}
	case "J":
		if m.historyView.IsHotspotsMode() {
			m.historyView.NextHotspotBead()
			break
		}
		// In orphans mode: next probable bead; in git mode: next related bead; in bead mode: next commit
		if m.historyView.IsOrphansMode() {
			m.historyView.NextOrphanProbableBead()
		} else if m.historyView.IsGitMode() {
			m.historyView.NextRelatedBead()
		} else {
			m.historyView.NextCommit()
		}
	case "K":
		if m.historyView.IsHotspotsMode() {
			m.historyView.PrevHotspotBead()
			break
		}
		// In orphans mode: prev probable bead; in git mode: prev related bead; in bead mode: prev commit
		if m.historyView.IsOrphansMode() {
			m.historyView.PrevOrphanProbableBead()
		} else if m.historyView.IsGitMode() {
			m.historyView.PrevRelatedBead()
		} else {
			m.historyView.PrevCommit()
		}
	case "tab":
		if m.historyView.IsOrphansMode() || m.historyView.IsHotspotsMode() {
			break
		}
		// Cycle focus: list -> [timeline ->] [middle ->] detail -> file tree (if rendered) -> list (bv-190l)
		if m.historyView.FileTreeRendered() {
			if m.historyView.FileTreeHasFocus() {
				// File tree -> list
				m.historyView.SetFileTreeFocus(false)
				m.historyView.ResetMainFocus()
			} else if m.historyView.IsDetailFocused() {
				// Detail -> file tree
				m.historyView.SetFileTreeFocus(true)
			} else {
				// List -> [timeline ->] [middle ->] detail
				m.historyView.ToggleFocus()
			}
		} else {
			m.historyView.ToggleFocus()
		}
	case "enter":
		if m.historyView.IsHotspotsMode() {
			if path := m.historyView.ApplyHotspotFileFilter(); path != "" {
				m.statusMsg = fmt.Sprintf("🔥 Filtered History by hotspot file: %s (Esc to clear)", path)
				m.statusIsError = false
			}
			break
		}
		// Jump to selected bead in main list
		var selectedID string
		if m.historyView.IsOrphansMode() {
			if pb := m.historyView.SelectedOrphanProbableBead(); pb != nil {
				selectedID = pb.BeadID
			}
		} else if m.historyView.IsGitMode() {
			selectedID = m.historyView.SelectedRelatedBeadID()
		} else {
			selectedID = m.historyView.SelectedBeadID()
		}
		if selectedID != "" {
			m.cancelCausalityLoad()
			m.causalityRequestGen++
			m.revealRecipeIssue(selectedID)
			m.selectListIssueByID(selectedID)
			m.isHistoryView = false
			m.focused = focusList
			if m.isSplitView {
				m.focused = focusDetail
			} else {
				m.showDetails = true
				m.focused = focusDetail
				m.viewport.GotoTop()
			}
			m.syncListWhatIfBatch()
			m.updateViewportContent()
		}
	case "y":
		if m.historyView.IsHotspotsMode() {
			if hs := m.historyView.SelectedHotspot(); hs != nil && hs.FilePath != "" {
				cmd = m.copyTextToClipboardCmd(
					hs.FilePath,
					fmt.Sprintf("📋 Copied path: %s", hs.FilePath),
				)
			} else {
				m.statusMsg = "❌ No hotspot file selected"
				m.statusIsError = true
			}
			break
		}
		// Copy selected commit SHA to clipboard
		var sha, shortSHA string
		if m.historyView.IsOrphansMode() {
			if orph := m.historyView.SelectedOrphan(); orph != nil {
				sha = orph.SHA
				shortSHA = orph.ShortSHA
				if shortSHA == "" && len(sha) >= 7 {
					shortSHA = sha[:7]
				}
			}
		} else if m.historyView.IsGitMode() {
			if commit := m.historyView.SelectedGitCommit(); commit != nil {
				sha = commit.SHA
				shortSHA = commit.ShortSHA
			}
		} else {
			if commit := m.historyView.SelectedCommit(); commit != nil {
				sha = commit.SHA
				shortSHA = commit.ShortSHA
			}
		}
		if sha != "" {
			cmd = m.copyTextToClipboardCmd(
				sha,
				fmt.Sprintf("📋 Copied %s to clipboard", shortSHA),
			)
		} else {
			m.statusMsg = "❌ No commit selected"
			m.statusIsError = true
		}
	case "O":
		// Toggle Orphan Commits Audit mode (W29-3)
		m.historyView.ToggleOrphansMode()
		if m.historyView.IsOrphansMode() {
			m.statusMsg = fmt.Sprintf("◎ Orphans mode (%d suspicious commits) • j/k nav • J/K match • + confirm link • O back", m.historyView.OrphanCount())
		} else {
			m.statusMsg = "◈ Returned to History mode"
		}
		m.statusIsError = false
	case "H":
		// Toggle Code Hotspots & Co-Change leaderboard mode (W35-5)
		m.historyView.ToggleHotspotsMode()
		if m.historyView.IsHotspotsMode() {
			m.statusMsg = fmt.Sprintf("🔥 Hotspots mode (%d files) • j/k file • J/K bead • o open • Y cmd • Enter filter • g graph • H back", m.historyView.HotspotCount())
		} else {
			m.statusMsg = "◈ Returned to History mode"
		}
		m.statusIsError = false
	case "W":
		// Toggle Temporal Causality & Wait-Time Analysis panel (W30-2)
		if m.historyView.IsOrphansMode() || m.historyView.IsHotspotsMode() {
			m.statusMsg = "⏱ Causality requires Bead or Git history mode (press O/H to switch)"
			m.statusIsError = false
			break
		}
		var targetBeadID string
		if m.historyView.IsGitMode() {
			targetBeadID = m.historyView.SelectedRelatedBeadID()
		} else {
			targetBeadID = m.historyView.SelectedBeadID()
		}
		if targetBeadID == "" {
			m.statusMsg = "❌ No bead selected for causality analysis"
			m.statusIsError = true
			break
		}
		if m.historyView.ShowCausality() && m.historyView.GetCausality(targetBeadID) != nil {
			m.historyView.SetShowCausality(false)
			m.statusMsg = "⏱ Causality panel hidden (press W to inspect)"
			m.statusIsError = false
			break
		}
		if cached := m.historyView.GetCausality(targetBeadID); cached != nil {
			m.historyView.SetShowCausality(true)
			cov := "unknown"
			if cached.Insights != nil && strings.TrimSpace(cached.Insights.Coverage) != "" {
				cov = cached.Insights.Coverage
			}
			m.statusMsg = fmt.Sprintf("⏱ Causality for %s [%s] — press W to hide", targetBeadID, cov)
			m.statusIsError = false
			break
		}
		m.historyView.SetShowCausality(true)
		m.statusMsg = fmt.Sprintf("⏳ Computing causal wait timeline for %s…", targetBeadID)
		m.statusIsError = false
		cmd = m.loadCausalityForBeadCmd(targetBeadID)
	case "+":
		if m.historyView.IsHotspotsMode() {
			m.statusMsg = "🔥 Correlation feedback applies to Bead/Git/Orphans modes (press H to exit)"
			m.statusIsError = false
			break
		}
		cmd = m.recordCorrelationFeedback("confirm")
	case "-":
		if m.historyView.IsHotspotsMode() {
			m.statusMsg = "🔥 Correlation feedback applies to Bead/Git/Orphans modes (press H to exit)"
			m.statusIsError = false
			break
		}
		cmd = m.recordCorrelationFeedback("reject")
	case "x":
		if m.historyView.IsHotspotsMode() {
			m.statusMsg = "🔥 Correlation feedback applies to Bead/Git/Orphans modes (press H to exit)"
			m.statusIsError = false
			break
		}
		cmd = m.recordCorrelationFeedback("ignore")
	case "c":
		if m.historyView.IsOrphansMode() || m.historyView.IsHotspotsMode() {
			m.statusMsg = "🔍 Confidence filter applies to Bead/Git history modes (press O/H to switch)"
			m.statusIsError = false
			break
		}
		// Cycle confidence threshold (applies to both Bead Mode and Git Mode)
		m.historyView.CycleConfidence()
		conf := m.historyView.GetMinConfidence()
		if conf == 0 {
			m.statusMsg = "🔍 Showing all commits"
		} else {
			m.statusMsg = fmt.Sprintf("🔍 Confidence filter: ≥%.0f%%", conf*100)
		}
		m.statusIsError = false
	case "A":
		if m.historyView.IsHotspotsMode() {
			m.statusMsg = "🔥 Press Enter to filter commits for this hotspot file first"
			m.statusIsError = false
			break
		}
		// Toggle author filter for the currently selected commit/item
		var author string
		if m.historyView.IsOrphansMode() {
			if orph := m.historyView.SelectedOrphan(); orph != nil {
				author = strings.TrimSpace(orph.Author)
			}
		} else if m.historyView.IsGitMode() {
			if commit := m.historyView.SelectedGitCommit(); commit != nil {
				author = strings.TrimSpace(commit.Author)
			}
		} else {
			if commit := m.historyView.SelectedCommit(); commit != nil {
				author = strings.TrimSpace(commit.Author)
			}
		}
		curAuthor := m.historyView.GetAuthorFilter()
		if curAuthor != "" && (author == "" || strings.EqualFold(curAuthor, author)) {
			m.historyView.SetAuthorFilter("")
			m.statusMsg = "👤 Author filter cleared"
			m.statusIsError = false
		} else if author != "" {
			m.historyView.SetAuthorFilter(author)
			m.statusMsg = fmt.Sprintf("👤 Filtering by author: @%s", author)
			m.statusIsError = false
		} else {
			m.statusMsg = "❌ No commit selected"
			m.statusIsError = true
		}
	case "f", "F":
		// Toggle file tree panel (bv-190l); unavailable in Orphans/Hotspots mode (P16A-5 / W35-5).
		if m.historyView.IsOrphansMode() || m.historyView.IsHotspotsMode() {
			m.statusMsg = "📁 File tree is unavailable in Orphans/Hotspots mode (press O/H to exit)"
			m.statusIsError = false
			break
		}
		m.historyView.ToggleFileTree()
		if m.historyView.IsFileTreeVisible() {
			if m.historyView.FileTreeSuppressedForWidth() {
				m.statusMsg = "📁 File tree enabled (widen terminal ≥60 cols to display)"
			} else {
				m.historyView.SetFileTreeFocus(true)
				m.statusMsg = "📁 File tree: j/k navigate, l/h expand, Enter filter, Esc close"
			}
		} else {
			m.statusMsg = "📁 File tree hidden"
		}
		m.statusIsError = false
	case "t":
		// Toggle the timeline pane (bv-1x6o). It is on by default at
		// >= 150 columns; t overrides that for the session.
		if !m.historyView.TimelineAvailable() {
			m.statusMsg = "🕒 Timeline needs bead mode and ≥100 columns"
			m.statusIsError = true
			break
		}
		if m.historyView.ToggleTimeline() {
			m.statusMsg = "🕒 Timeline pane shown (t to hide)"
		} else {
			m.statusMsg = "🕒 Timeline pane hidden (t to show)"
		}
		m.statusIsError = false
	case "o":
		if m.historyView.IsHotspotsMode() {
			selectedID := m.historyView.SelectedHotspotBeadID()
			if selectedID != "" {
				m.revealRecipeIssue(selectedID)
				selected := m.selectListIssueByID(selectedID)
				if !selected && m.issueMap[selectedID] != nil && m.currentFilter != "all" {
					prevFilter := m.currentFilter
					m.SetFilter("all")
					if m.selectListIssueByID(selectedID) {
						selected = true
					} else {
						m.SetFilter(prevFilter)
					}
				}
				if !selected {
					m.statusMsg = fmt.Sprintf("⚠ Bead %s is hidden by active filter or not in current dataset", selectedID)
					m.statusIsError = true
					break
				}
				m.cancelCausalityLoad()
				m.causalityRequestGen++
				m.flowDetailID = ""
				m.isHistoryView = false
				if m.isSplitView {
					m.focused = focusDetail
				} else {
					m.showDetails = true
					m.focused = focusDetail
				}
				m.syncListWhatIfBatch()
				m.updateViewportContent()
				m.viewport.GotoTop()
				m.statusMsg = fmt.Sprintf("🔥 Opened hotspot bead: %s", selectedID)
				m.statusIsError = false
			} else {
				m.statusMsg = "❌ No linked bead for this hotspot"
				m.statusIsError = true
			}
			break
		}
		// Open commit in browser (bv-xf4p)
		var sha string
		if m.historyView.IsOrphansMode() {
			if orph := m.historyView.SelectedOrphan(); orph != nil {
				sha = orph.SHA
			}
		} else if m.historyView.IsGitMode() {
			if commit := m.historyView.SelectedGitCommit(); commit != nil {
				sha = commit.SHA
			}
		} else {
			if commit := m.historyView.SelectedCommit(); commit != nil {
				sha = commit.SHA
			}
		}
		if sha != "" {
			url := m.getCommitURL(sha)
			if url != "" {
				if err := openBrowserURL(url); err != nil {
					m.statusMsg = fmt.Sprintf("❌ Could not open browser: %v", err)
					m.statusIsError = true
				} else {
					// Safely truncate SHA for display (bv-xf4p fix)
					shortSHA := sha
					if len(sha) > 7 {
						shortSHA = sha[:7]
					}
					m.statusMsg = fmt.Sprintf("🌐 Opened %s in browser", shortSHA)
					m.statusIsError = false
				}
			} else {
				m.statusMsg = "❌ No git remote configured"
				m.statusIsError = true
			}
		} else {
			m.statusMsg = "❌ No commit selected"
			m.statusIsError = true
		}
	case "g":
		// Jump to graph view for selected bead (bv-xf4p)
		var selectedID string
		if m.historyView.IsHotspotsMode() {
			selectedID = m.historyView.SelectedHotspotPrimaryBeadID()
		} else if m.historyView.IsOrphansMode() {
			if pb := m.historyView.SelectedOrphanProbableBead(); pb != nil {
				selectedID = pb.BeadID
			}
		} else if m.historyView.IsGitMode() {
			selectedID = m.historyView.SelectedRelatedBeadID()
		} else {
			selectedID = m.historyView.SelectedBeadID()
		}
		if selectedID != "" {
			m.revealRecipeIssue(selectedID)
			// Find and select the bead in the main list
			m.selectListIssueByID(selectedID)
			// Switch to graph view focused on this bead
			m.cancelCausalityLoad()
			m.causalityRequestGen++
			m.isHistoryView = false
			m.isGraphView = true
			m.refreshBoardAndGraphForCurrentFilter()
			m.graphView.SelectByID(selectedID)
			m.focused = focusGraph
			m.statusMsg = fmt.Sprintf("📊 Graph view: %s", selectedID)
			m.statusIsError = false
		} else {
			m.statusMsg = "❌ No bead selected"
			m.statusIsError = true
		}
	case "h", "esc":
		// Exit history view
		m.cancelCausalityLoad()
		m.causalityRequestGen++
		m.isHistoryView = false
		m.focused = focusList
	}
	return m, cmd
}

func (m *Model) cancelCausalityLoad() {
	if m.causalityCancel != nil {
		m.causalityCancel()
		m.causalityCancel = nil
	}
	m.causalityLoadingBead = ""
}

func (m *Model) loadCausalityForBeadCmd(beadID string) tea.Cmd {
	m.cancelCausalityLoad()
	m.causalityRequestGen++
	reqGen := m.causalityRequestGen
	dataGen := m.semanticDataGeneration
	m.causalityLoadingBead = beadID

	ctx, cancel := context.WithCancel(context.Background())
	m.causalityCancel = cancel

	refNow := m.analysisReferenceTime().UTC()
	asOfRev := strings.TrimSpace(m.asOfRevision)

	// Capture repo root, beads path, local ID, and aliases synchronously before leaving the UI goroutine.
	repoDir := strings.TrimSpace(m.workDir)
	beadsPath := strings.TrimSpace(m.beadsPath)
	localID := beadID
	var aliases []string
	var targetSourceRepo string
	if iss := m.issueMap[beadID]; iss != nil {
		targetSourceRepo = normalizeRepoKey(iss.SourceRepo)
		if iss.Origin != nil {
			if lid := strings.TrimSpace(iss.Origin.LocalID); lid != "" {
				localID = lid
			}
			if wd := strings.TrimSpace(iss.Origin.WorkingDirectory); wd != "" {
				repoDir = wd
			} else if canDeriveWorkspaceFromTrackerOrigin(iss.Origin) {
				repoDir = filepath.Dir(strings.TrimSpace(iss.Origin.TrackerDirectory))
			}
			if td := strings.TrimSpace(iss.Origin.TrackerDirectory); td != "" {
				candIssues := filepath.Join(td, "issues.jsonl")
				candBeads := filepath.Join(td, "beads.jsonl")
				if _, err := os.Stat(candIssues); err == nil {
					beadsPath = candIssues
				} else if _, err := os.Stat(candBeads); err == nil {
					beadsPath = candBeads
				} else {
					beadsPath = candIssues
				}
			}
		}
	}
	blockerTitles := make(map[string]string, len(m.issues)*2)
	for _, iss := range m.issues {
		blockerTitles[iss.ID] = iss.Title
		if iss.Origin != nil && (!m.workspaceMode || targetSourceRepo == "" || normalizeRepoKey(iss.SourceRepo) == targetSourceRepo) {
			if lid := strings.TrimSpace(iss.Origin.LocalID); lid != "" {
				blockerTitles[lid] = iss.Title
			}
		}
	}
	if repoDir == "" {
		if m.historyFullReport != nil {
			if hist, ok := m.historyFullReport.Histories[beadID]; ok {
				for _, c := range hist.Commits {
					if d := m.resolveCommitRepoDir(c.SHA); d != "" {
						repoDir = d
						break
					}
				}
			}
		}
		if repoDir == "" {
			repoDir, _ = os.Getwd()
		}
	}
	if isHistoricalGitBeadsPath(beadsPath) {
		if _, relPath, ok := splitHistoricalGitBeadsPath(beadsPath); ok && relPath != "" && repoDir != "" {
			beadsPath = filepath.Join(repoDir, filepath.FromSlash(relPath))
		} else {
			beadsPath = ""
		}
	}
	if localID != "" && !strings.EqualFold(localID, beadID) {
		aliases = []string{beadID}
	}

	localBeads := make([]correlation.BeadInfo, 0, len(m.issues))
	for _, iss := range m.issues {
		if m.workspaceMode && targetSourceRepo != "" && normalizeRepoKey(iss.SourceRepo) != targetSourceRepo {
			continue
		}
		id := iss.ID
		if iss.Origin != nil && strings.TrimSpace(iss.Origin.LocalID) != "" {
			id = strings.TrimSpace(iss.Origin.LocalID)
		}
		localBeads = append(localBeads, correlation.BeadInfo{
			ID:     id,
			Title:  iss.Title,
			Status: string(iss.Status),
		})
	}

	// Capture fallback BeadHistory snapshot so causality still degrades gracefully
	// in non-git or synthetic-history environments (honoring Coverage/Limitations).
	var fallbackHist *correlation.BeadHistory
	if m.historyFullReport != nil {
		if h, ok := m.historyFullReport.Histories[beadID]; ok {
			hCopy := h
			fallbackHist = &hCopy
		}
	}

	return func() tea.Msg {
		if ctx.Err() != nil {
			return CausalityLoadedMsg{DataGeneration: dataGen, RequestGeneration: reqGen, BeadID: beadID, Error: ctx.Err()}
		}
		opts := correlation.CausalityOptions{
			IncludeCommits: true,
			BlockerTitles:  blockerTitles,
		}
		var res *correlation.CausalityResult
		var lastErr error
		if repoDir != "" {
			// P19-5: Resolve human/date --as-of revisions (e.g. "2026-10-01", "3 days ago")
			// against repoDir before forwarding to git log in Correlator.
			resolvedRev := asOfRev
			if resolvedRev != "" {
				beadsDirForRev := ""
				if beadsPath != "" {
					beadsDirForRev = filepath.Dir(beadsPath)
				}
				if beadsDirForRev != "" {
					if r, rErr := loader.NewGitLoaderWithBeadsDir(repoDir, beadsDirForRev).ResolveRevision(resolvedRev); rErr == nil && strings.TrimSpace(r) != "" {
						resolvedRev = strings.TrimSpace(r)
					} else if r, rErr := loader.NewGitLoader(repoDir).ResolveRevision(resolvedRev); rErr == nil && strings.TrimSpace(r) != "" {
						resolvedRev = strings.TrimSpace(r)
					}
				} else if r, rErr := loader.NewGitLoader(repoDir).ResolveRevision(resolvedRev); rErr == nil && strings.TrimSpace(r) != "" {
					resolvedRev = strings.TrimSpace(r)
				}
			}
			var corr *correlation.Correlator
			if beadsPath != "" {
				corr = correlation.NewCorrelator(repoDir, beadsPath)
			} else {
				corr = correlation.NewCorrelator(repoDir)
			}
			rep, err := corr.WithContext(ctx).GenerateReport(localBeads, correlation.CorrelatorOptions{
				Limit:             500,
				CausalityBeadID:   localID,
				TargetBeadAliases: aliases,
				Revision:          resolvedRev,
			})
			if err != nil {
				lastErr = err
			} else if rep != nil {
				res = rep.BuildCausalityChainAt(localID, opts, refNow)
				if res != nil && res.Chain != nil && beadID != "" {
					res.Chain.BeadID = beadID
				}
			}
		}
		if res == nil && fallbackHist != nil && ctx.Err() == nil {
			fbReport := &correlation.HistoryReport{
				Histories: map[string]correlation.BeadHistory{beadID: *fallbackHist},
			}
			res = fbReport.BuildCausalityChainAt(beadID, opts, refNow)
			if res != nil {
				lastErr = nil
			}
		}
		return CausalityLoadedMsg{
			DataGeneration:    dataGen,
			RequestGeneration: reqGen,
			BeadID:            beadID,
			Result:            res,
			Error:             lastErr,
		}
	}
}

func (m *Model) resolveCommitRepoDir(sha string) string {
	lowSHA := strings.ToLower(strings.TrimSpace(sha))
	repoPathForRepoKey := func(rk string) string {
		rk = normalizeRepoKey(rk)
		if rk == "" || !m.workspaceMode {
			return ""
		}
		for _, repo := range m.workspaceInfo.Repos {
			if (normalizeRepoKey(repo.Prefix) == rk || normalizeRepoKey(repo.Name) == rk) && strings.TrimSpace(repo.Path) != "" {
				return strings.TrimSpace(repo.Path)
			}
		}
		return ""
	}
	repoPathForIssue := func(iss *model.Issue) string {
		if iss == nil {
			return ""
		}
		if iss.Origin != nil && strings.TrimSpace(iss.Origin.WorkingDirectory) != "" {
			return strings.TrimSpace(iss.Origin.WorkingDirectory)
		}
		return repoPathForRepoKey(issueRepoKey(*iss))
	}
	repoPathForBeadID := func(beadID string) string {
		if beadID == "" {
			return ""
		}
		if dir := repoPathForIssue(m.issueMap[beadID]); dir != "" {
			return dir
		}
		if m.historyBeadRepoKeys != nil {
			if dir := repoPathForRepoKey(m.historyBeadRepoKeys[beadID]); dir != "" {
				return dir
			}
		}
		return repoPathForRepoKey(issueRepoKey(model.Issue{ID: beadID}))
	}
	beadHasMatchingCommit := func(rep *correlation.HistoryReport, beadID string) bool {
		if rep == nil || beadID == "" || lowSHA == "" {
			return false
		}
		hist, ok := rep.Histories[beadID]
		if !ok {
			return false
		}
		for _, cc := range hist.Commits {
			lowCommit := strings.ToLower(strings.TrimSpace(cc.SHA))
			lowShort := strings.ToLower(strings.TrimSpace(cc.ShortSHA))
			if lowCommit == lowSHA || lowShort == lowSHA || (lowCommit != "" && strings.HasPrefix(lowCommit, lowSHA)) {
				return true
			}
		}
		for _, ev := range hist.Events {
			lowEv := strings.ToLower(strings.TrimSpace(ev.CommitSHA))
			if lowEv == lowSHA || (lowEv != "" && strings.HasPrefix(lowEv, lowSHA)) {
				return true
			}
		}
		return false
	}

	var focusedBeadID string
	if m.isHistoryView || m.focused == focusHistory {
		if m.historyView.IsOrphansMode() {
			if pb := m.historyView.SelectedOrphanProbableBead(); pb != nil {
				focusedBeadID = pb.BeadID
			}
		} else if m.historyView.IsGitMode() {
			focusedBeadID = m.historyView.SelectedRelatedBeadID()
		} else {
			focusedBeadID = m.historyView.SelectedBeadID()
		}
	}
	if focusedBeadID == "" {
		if iss := m.focusedIssueForSessions(); iss != nil {
			focusedBeadID = iss.ID
		}
	}
	if lowSHA != "" && focusedBeadID != "" &&
		(beadHasMatchingCommit(m.historyFullReport, focusedBeadID) || beadHasMatchingCommit(m.historyView.report, focusedBeadID)) {
		if dir := repoPathForBeadID(focusedBeadID); dir != "" {
			return dir
		}
	}

	if lowSHA != "" && len(m.historyCommitRepoDirs) > 0 {
		if dir := strings.TrimSpace(m.historyCommitRepoDirs[lowSHA]); dir != "" {
			return dir
		}
		keys := make([]string, 0, len(m.historyCommitRepoDirs))
		for k := range m.historyCommitRepoDirs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if strings.HasPrefix(k, lowSHA) {
				if dir := strings.TrimSpace(m.historyCommitRepoDirs[k]); dir != "" {
					return dir
				}
			}
		}
	}

	if lowSHA != "" && m.historyView.report != nil {
		commitKeys := make([]string, 0, len(m.historyView.report.CommitIndex))
		for k := range m.historyView.report.CommitIndex {
			commitKeys = append(commitKeys, k)
		}
		sort.Strings(commitKeys)
		for _, commitKey := range commitKeys {
			lowKey := strings.ToLower(strings.TrimSpace(commitKey))
			if lowKey == lowSHA || strings.HasPrefix(lowKey, lowSHA) {
				for _, beadID := range m.historyView.report.CommitIndex[commitKey] {
					if dir := repoPathForBeadID(beadID); dir != "" {
						return dir
					}
				}
			}
		}
		beadKeys := make([]string, 0, len(m.historyView.report.Histories))
		for beadID := range m.historyView.report.Histories {
			beadKeys = append(beadKeys, beadID)
		}
		sort.Strings(beadKeys)
		for _, beadID := range beadKeys {
			hist := m.historyView.report.Histories[beadID]
			for _, cc := range hist.Commits {
				lowCommit := strings.ToLower(strings.TrimSpace(cc.SHA))
				lowShort := strings.ToLower(strings.TrimSpace(cc.ShortSHA))
				if lowCommit == lowSHA || lowShort == lowSHA || (lowCommit != "" && strings.HasPrefix(lowCommit, lowSHA)) {
					if dir := repoPathForBeadID(beadID); dir != "" {
						return dir
					}
				}
			}
		}
	}
	if focusedBeadID != "" {
		if dir := repoPathForBeadID(focusedBeadID); dir != "" {
			return dir
		}
	}
	return strings.TrimSpace(m.workDir)
}

// getCommitURL returns the GitHub/GitLab commit URL for a SHA (bv-xf4p)
func (m *Model) getCommitURL(sha string) string {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return ""
	}

	dir := m.resolveCommitRepoDir(sha)

	// Get git remote URL with bounded subprocess timeout and sanitized git env
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Env = loader.SanitizedGitEnv()
	cmd.Dir = dir
	output, err := cmd.Output()
	if err != nil {
		return ""
	}

	remoteURL := strings.TrimSpace(string(output))
	if remoteURL == "" {
		return ""
	}

	// Convert to web URL
	webURL := gitRemoteToWebURL(remoteURL)
	if webURL == "" {
		return ""
	}

	return webURL + "/commit/" + sha
}

// gitRemoteToWebURL converts a git remote URL to a web URL (bv-xf4p)
func gitRemoteToWebURL(remote string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return ""
	}

	// Handle SSH URLs: git@github.com:user/repo.git
	if strings.HasPrefix(remote, "git@") {
		// Remove git@ prefix and .git suffix
		remote = strings.TrimPrefix(remote, "git@")
		remote = strings.TrimSuffix(remote, ".git")
		// Replace : with /
		remote = strings.Replace(remote, ":", "/", 1)
		return normalizeGitRemoteWebURL("https://" + remote)
	}

	// Handle HTTPS URLs: https://github.com/user/repo.git
	if strings.HasPrefix(remote, "https://") || strings.HasPrefix(remote, "http://") ||
		strings.HasPrefix(remote, "ssh://") {
		return normalizeGitRemoteWebURL(remote)
	}

	return ""
}

func normalizeGitRemoteWebURL(remote string) string {
	u, err := url.Parse(remote)
	if err != nil || u.Host == "" {
		return ""
	}

	switch u.Scheme {
	case "https", "http":
		u.User = nil
	case "ssh":
		u.Scheme = "https"
		u.User = nil
		u.Host = u.Hostname()
	default:
		return ""
	}

	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), ".git")
	if u.Path == "" || u.Path == "/" {
		return ""
	}
	return u.String()
}

// openBrowserURL opens a URL in the default browser (bv-xf4p)
// Set BV_NO_BROWSER=1 to suppress browser opening (useful for tests).
func openBrowserURL(url string) error {
	// Skip browser opening in test mode or when explicitly disabled
	if env.NoBrowser.Get() != "" || env.TestMode.Get() != "" {
		return nil
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		return fmt.Errorf("unsupported platform: %s", runtime.GOOS)
	}
	return cmd.Start()
}

// refreshFlowMatrix installs current relationship data without losing navigation.
func (m *Model) refreshFlowMatrix() {
	scoped := m.repoScopedIssues()
	flow := analysis.ComputeCrossLabelFlowWithScope(scoped, analysis.DefaultLabelHealthConfig(), m.candidateIDs)
	m.flowMatrix.SetScope(m.analysisReferenceTime(), m.exportReadiness(), m.candidateIDs)
	m.flowMatrix.SetData(&flow, scoped)
	if m.flowDetailID != "" {
		iss := m.issueMap[m.flowDetailID]
		selected := m.flowMatrix.SelectedDrilldownIssue()
		keepDetail := iss != nil && m.isIssueIDInActiveScope(m.flowDetailID) && (selected != nil && selected.ID == m.flowDetailID)
		if !keepDetail && iss != nil && !iss.Status.IsClosed() && !iss.Status.IsTombstone() && m.isIssueIDInActiveScope(m.flowDetailID) {
			if top := m.flowMatrix.TopCascadeUnblockerIssue(); top != nil && top.ID == m.flowDetailID {
				keepDetail = true
			}
		}
		if !keepDetail {
			m.flowDetailID = ""
			m.applyContentSizing()
		} else {
			m.updateViewportContent()
		}
	}
}

// handleFlowMatrixKeys handles keyboard input when flow matrix view is focused.
func (m *Model) handleFlowMatrixKeys(msg tea.KeyMsg) *Model {
	switch msg.String() {
	case "f", "q", "esc":
		// If in drilldown mode, close drilldown first
		if m.flowMatrix.showDrilldown {
			m.flowMatrix.showDrilldown = false
			return m
		}
		// Close flow matrix view
		m.focused = focusList
	case "j", "down":
		m.flowMatrix.MoveDown()
	case "k", "up":
		m.flowMatrix.MoveUp()
	case "ctrl+d", "pgdown", "ctrl+u", "pgup":
		_ = m.flowMatrix.Update(msg)
	case "tab":
		m.flowMatrix.TogglePanel()
	case "enter":
		// Open drilldown or jump to issue
		if m.flowMatrix.showDrilldown || m.flowMatrix.focusPanel == 1 {
			// Inspect either endpoint without changing recipe/candidate selection.
			if selectedIssue := m.flowMatrix.SelectedDrilldownIssue(); selectedIssue != nil {
				m.flowDetailID = selectedIssue.ID
				m.applyContentSizing()
			}
		} else {
			// Open drilldown for selected label
			m.flowMatrix.OpenDrilldown()
		}
	case "u":
		if top := m.flowMatrix.SelectTopCascadeUnblocker(); top != nil {
			if sel := m.flowMatrix.SelectedDrilldownIssue(); sel != nil && sel.ID == top.ID {
				m.statusMsg = fmt.Sprintf("🔓 Top cascade unblocker: %s (Enter: inspect • Y: copy cmd)", top.ID)
				m.statusIsError = false
			} else {
				m.flowDetailID = top.ID
				m.applyContentSizing()
				m.statusMsg = fmt.Sprintf("🔓 Top cascade unblocker: %s (Y: copy cmd • Esc: back)", top.ID)
				m.statusIsError = false
			}
		} else {
			m.statusMsg = "No cascade unblock target for this label"
			m.statusIsError = false
		}
	case "G", "end":
		m.flowMatrix.GoToEnd()
	case "g", "home":
		m.flowMatrix.GoToStart()
	}
	return m
}

// handleRecipePickerKeys handles keyboard input when recipe picker is focused
func (m *Model) handleRecipePickerKeys(msg tea.KeyMsg) *Model {
	switch msg.String() {
	case "j", "down":
		m.recipePicker.MoveDown()
	case "k", "up":
		m.recipePicker.MoveUp()
	case "esc":
		m.showRecipePicker = false
		m.focused = m.restoreTopModalOrListFocus()
	case "enter":
		// Apply selected recipe
		if selected := m.recipePicker.SelectedRecipe(); selected != nil {
			m.showVelocityComparison = false
			m.setActiveRecipe(selected)
			m.applyRecipe(selected)
			if !m.isBoardView && !m.isGraphView && !m.isTreeView {
				m.exitInsightsView()
				m.exitActionableView()
				m.exitTreeView()
				m.exitHistoryView()
				m.isSprintView = false
				m.savedViewFocus = focusList
			}
		}
		m.showRecipePicker = false
		if m.isGraphView {
			m.savedViewFocus = focusGraph
		}
		m.focused = m.restoreTopModalOrListFocus()
	}
	return m
}

func (m *Model) restoreFocusFromRepoPicker() focus {
	if !m.showRepoPicker && m.hasOpenModalOverlay() {
		return m.restoreTopModalOrListFocus()
	}
	if isModalFocus(m.focusBeforeRepoPicker) || m.focusBeforeRepoPicker == focusList {
		return m.restoreUnderlyingViewFocus()
	}
	return m.validateViewFocus(m.focusBeforeRepoPicker)
}

func (m *Model) visibleListIssues() []model.Issue {
	source := m.list.VisibleItems()
	if m.list.FilterState() == list.Unfiltered && m.recipeGroupingActive() && len(m.recipeListItems) > 0 {
		source = m.recipeListItems
	}
	issues := make([]model.Issue, 0, len(source))
	for _, raw := range source {
		if ii, ok := raw.(IssueItem); ok {
			if live := m.resolveLiveIssue(ii.Issue.ID, nil); live != nil {
				issues = append(issues, *live)
			} else {
				issues = append(issues, ii.Issue)
			}
		}
	}
	return issues
}

func (m *Model) treeFilterSummary() string {
	var parts []string
	if m.activeRecipe != nil && m.activeRecipe.Name != "" {
		parts = append(parts, "recipe:"+m.activeRecipe.Name)
	} else if m.currentFilter != "" && m.currentFilter != "all" {
		parts = append(parts, m.currentFilter)
	}
	if m.workspaceMode && m.activeRepos != nil {
		parts = append(parts, fmt.Sprintf("repos:%d/%d", len(m.activeRepos), len(m.availableRepos)))
	}
	if m.list.FilterState() != list.Unfiltered {
		if term := strings.TrimSpace(m.list.FilterInput.Value()); term != "" {
			prefix := "search:"
			if m.semanticSearchEnabled {
				prefix = "semantic:"
			}
			parts = append(parts, prefix+term)
		}
	}
	if m.sortMode != SortDefault {
		parts = append(parts, "sort:"+m.sortMode.String())
	}
	return strings.Join(parts, " • ")
}

func (m *Model) treeDetailsSplitActive() bool {
	return m.isTreeView && m.treeDetailsEnabled && m.width >= SplitViewMinWidth
}

func (m *Model) syncTreeSelectionToDetail(resetScrollOnChange bool) {
	if !m.isTreeView {
		return
	}
	selID := ""
	if sel := m.tree.SelectedIssue(); sel != nil {
		selID = sel.ID
	}
	changed := selID != m.treeDetailIssueID
	m.treeDetailIssueID = selID
	if m.treeDetailsEnabled {
		m.updateViewportContent()
		if resetScrollOnChange && changed {
			m.viewport.GotoTop()
		}
	}
}

func (m *Model) enterTreePresentation() {
	prevSelectedID := m.selectedListIssueID(m.list.FilterState() != list.Unfiltered, m.list.FilterInput.Value())

	// Remember the flat list's exact details layout before switching to tree (#218).
	m.treeSavedFlatSplit = m.isSplitView
	m.treeSavedFlatSplitOverride = m.splitViewUserOverride
	m.treeSavedFlatSplitWant = m.splitViewUserWant
	m.treeSavedFlatShowDetails = m.showDetails
	m.treeHasSavedFlatLayout = true

	m.exitInsightsView()
	m.exitGraphView()
	m.exitBoardView()
	m.exitActionableView()
	m.exitHistoryView()
	m.isSprintView = false
	m.showVelocityComparison = false

	// Every transition from flat list to tree hides details unconditionally (#218).
	m.isTreeView = true
	m.treeDetailsEnabled = false
	m.showDetails = false
	m.treeDetailIssueID = ""
	m.tree.HideDetail()
	m.tree.SetExternalDetailShown(false)

	m.refreshTreeView()
	if prevSelectedID != "" {
		m.tree.SelectByID(prevSelectedID)
	}
	if sel := m.tree.SelectedIssue(); sel != nil {
		m.treeDetailIssueID = sel.ID
	}
	m.focused = focusTree
	m.applyContentSizing()
}

func (m *Model) exitTreeToFlatList() {
	prevSelectedID := ""
	if sel := m.tree.SelectedIssue(); sel != nil {
		prevSelectedID = sel.ID
	}

	m.isTreeView = false
	m.treeDetailsEnabled = false
	m.treeDetailIssueID = ""
	m.tree.ClearWhatIfBatch()
	m.tree.HideDetail()
	m.tree.SetExternalDetailShown(false)

	// Restore the flat list's previous details layout (#218).
	if m.treeHasSavedFlatLayout {
		m.splitViewUserOverride = m.treeSavedFlatSplitOverride
		m.splitViewUserWant = m.treeSavedFlatSplitWant
		if m.width < SplitViewMinWidth {
			m.isSplitView = false
		} else {
			m.isSplitView = m.treeSavedFlatSplit
		}
		m.showDetails = m.treeSavedFlatShowDetails && !m.isSplitView
		m.treeHasSavedFlatLayout = false
	}
	if m.showDetails && !m.isSplitView {
		m.focused = focusDetail
	} else {
		m.focused = focusList
	}
	if prevSelectedID != "" {
		m.revealRecipeIssue(prevSelectedID)
		m.selectVisibleListItemByID(prevSelectedID)
	}
	m.applyContentSizing()
	m.updateViewportContent()
}

func (m *Model) toggleTreeDetails() {
	if !m.isTreeView {
		return
	}
	m.treeDetailsEnabled = !m.treeDetailsEnabled
	m.tree.SetExternalDetailShown(m.treeDetailsEnabled)
	if m.treeDetailsEnabled {
		m.treeDetailIssueID = ""
		if sel := m.tree.SelectedIssue(); sel != nil {
			m.treeDetailIssueID = sel.ID
		}
		if m.width < SplitViewMinWidth {
			m.focused = focusDetail
			m.statusMsg = "🌳 Tree details shown (\\ hide • Tab switch pane)"
		} else {
			m.statusMsg = "🌳 Tree details shown (\\ hide • Tab switch pane • ctrl+j/k scroll)"
		}
		m.applyContentSizing()
		m.updateViewportContent()
		m.viewport.GotoTop()
	} else {
		if m.focused == focusDetail {
			m.focused = focusTree
		}
		m.statusMsg = "🌳 Tree details hidden"
		m.applyContentSizing()
	}
	m.statusIsError = false
}

func (m *Model) refreshTreeViewIfActive() {
	if m.isTreeView || m.focused == focusTree {
		m.refreshTreeView()
	}
}

func (m *Model) refreshTreeView() {
	if m.timeTravelMode {
		m.tree.SetReadOnly(true)
	}
	m.tree.SetWorkspaceMode(m.workspaceMode)
	m.tree.SetPriorityHints(m.activeScopePriorityHints(), m.showPriorityHints)
	scopeAn, scopeStats, scopeETA := m.activeScopeAnalysis()
	m.tree.SetTelemetry(scopeAn, scopeStats, scopeETA)
	m.tree.SetRiskByID(m.activeScopeRiskMap())
	m.tree.SetFilterSummary(m.treeFilterSummary(), len(m.issues))
	m.tree.SetExternalDetailShown(m.isTreeView && m.treeDetailsEnabled)

	// Build the tree from the exact same filtered/searched/sorted issue set as
	// the main list so flat and tree presentations always share one pipeline (#218).
	filteredActive := m.activeRecipe != nil ||
		(m.currentFilter != "" && m.currentFilter != "all") ||
		m.list.FilterState() != list.Unfiltered ||
		m.sortMode != SortDefault ||
		(m.workspaceMode && m.activeRepos != nil)
	if filteredActive || len(m.list.VisibleItems()) > 0 || len(m.issues) == 0 {
		m.tree.BuildFromOrderedIssues(m.visibleListIssues())
	} else if m.snapshot != nil {
		m.tree.BuildFromSnapshot(m.snapshot)
	} else {
		m.tree.BuildFromIssues(m.issues)
	}
	if m.tree.SyncWhatIfBatch() {
		if scopeAn == nil {
			scopeAn = m.analyzer
		}
		if scopeStats == nil {
			scopeStats = m.analysis
		}
		if scopeAn != nil {
			m.tree.SetWhatIfBatchResult(scopeAn.ComputeWhatIfBatch(m.tree.WhatIfBatchIDs(), scopeStats))
		} else {
			m.tree.SetWhatIfBatchResult(nil)
		}
	}
	if m.treeDetailsSplitActive() {
		m.applyContentSizing()
	} else {
		m.tree.SetSize(m.mainContentWidth(), max(m.height-1, 1))
	}
	if m.isTreeView && m.treeDetailsEnabled {
		m.syncTreeSelectionToDetail(true)
	}
}

func (m *Model) syncSecondaryViewsForRepoScope(targetFocus focus) {
	m.labelHealthCached = false
	m.labelDashboard.SetExtras(nil)
	m.attentionCached = false
	m.labelDrilldownCache = make(map[string][]model.Issue)
	m.syncListWhatIfBatch()
	m.updateListDelegate()

	if targetFocus == focusTree || m.isTreeView {
		m.refreshTreeView()
	}
	if m.isActionableView || targetFocus == focusActionable {
		m.refreshActionableView()
	}
	if targetFocus == focusInsights {
		m.rebuildInsightsPanel()
	}
	if targetFocus == focusFlowMatrix {
		m.refreshFlowMatrix()
	}
	if targetFocus == focusAttention {
		m.refreshAttentionView()
	}
	if targetFocus == focusLabelDashboard || targetFocus == focusVelocityComparison ||
		m.showLabelHealthDetail || m.showLabelDrilldown || m.showVelocityComparison {
		m.refreshLabelViews(targetFocus)
	}
	if m.isSprintView || targetFocus == focusSprint {
		m.sprintViewText = m.renderSprintDashboard()
	}
	if m.historyFullReport != nil && m.historyReportDataGeneration == m.semanticDataGeneration {
		m.historyView.SetReportAndIssues(m.scopeHistoryReportForActiveRepos(m.historyFullReport), m.issues)
		scopedOrphans, scopedRatio := m.scopeHistoryOrphansForActiveRepos(m.historyFullOrphans)
		m.historyView.SetOrphans(scopedOrphans, scopedRatio)
		m.syncHistoryCassSessions()
		if m.isSplitView || m.showDetails {
			m.updateViewportContent()
		}
	}
	if m.isBoardView || m.isGraphView {
		m.refreshBoardAndGraphForCurrentFilter()
	}
	m.recomputeVisibleAlertCounts()
	if m.showAlertsPanel {
		remainingAlerts := len(m.activeScopedAlerts())
		if remainingAlerts == 0 || m.alertsTab == 1 || m.suggestionsCacheLoaded {
			remainingSuggestions := len(m.activeScopedSuggestions())
			if remainingAlerts == 0 && remainingSuggestions == 0 {
				m.showAlertsPanel = false
				m.alertsCursor = 0
				m.suggestionsCursor = 0
			} else {
				if remainingAlerts == 0 {
					m.alertsCursor = 0
					if m.alertsTab == 0 {
						m.alertsTab = 1
					}
				} else if m.alertsCursor >= remainingAlerts {
					m.alertsCursor = remainingAlerts - 1
				}
				if remainingSuggestions == 0 {
					m.suggestionsCursor = 0
					if m.alertsTab == 1 {
						m.alertsTab = 0
					}
				} else if m.suggestionsCursor >= remainingSuggestions {
					m.suggestionsCursor = remainingSuggestions - 1
				}
			}
		} else {
			if m.alertsCursor >= remainingAlerts {
				m.alertsCursor = remainingAlerts - 1
			}
			m.suggestionsCursor = 0
		}
	}
}

// handleRepoPickerKeys handles keyboard input when repo picker is focused (workspace mode).
func (m *Model) handleRepoPickerKeys(msg tea.KeyMsg) *Model {
	switch msg.String() {
	case "j", "down":
		m.repoPicker.MoveDown()
	case "k", "up":
		m.repoPicker.MoveUp()
	case " ", "space":
		m.repoPicker.ToggleSelected()
	case "a":
		m.repoPicker.SelectAll()
	case "esc", "q":
		m.showRepoPicker = false
		m.focused = m.restoreFocusFromRepoPicker()
	case "enter":
		selected := m.repoPicker.SelectedRepos()

		// Normalize: nil means "all repos" (no filter). Also treat empty as "all" to avoid hiding everything.
		if len(selected) == 0 || len(selected) == len(m.availableRepos) {
			m.activeRepos = nil
			m.statusMsg = "Repo filter: all repos"
		} else {
			m.activeRepos = selected
			m.statusMsg = fmt.Sprintf("Repo filter: %s", formatRepoList(sortedRepoKeys(selected), 3))
		}
		repoStatus := m.statusMsg
		m.cancelCausalityLoad()
		m.causalityRequestGen++
		m.etaCtx = nil
		m.suggestionsCacheLoaded = false
		m.suggestionsCache = nil
		m.statusIsError = false

		// Apply filter to primary views and re-sync active secondary views
		m.showVelocityComparison = false
		if m.focusBeforeRepoPicker == focusVelocityComparison {
			m.focusBeforeRepoPicker = focusLabelDashboard
		}
		if m.savedViewFocus == focusVelocityComparison {
			m.savedViewFocus = focusLabelDashboard
		}
		if m.timeTravelMode {
			// P16A-10 / P17-3: Keep time-travel diff/modMap scoped to the newly active repo selection,
			// exiting time-travel cleanly if the new repo scope has no beads history at timeTravelSince.
			if strings.TrimSpace(m.timeTravelSince) != "" {
				if m.enterTimeTravelMode(m.timeTravelSince) {
					m.statusMsg = repoStatus + " • " + m.statusMsg
					m.statusIsError = false
				} else {
					errMsg := m.statusMsg
					m.exitTimeTravelMode()
					m.statusMsg = errMsg
					m.statusIsError = true
				}
			} else {
				m.exitTimeTravelMode()
				m.statusMsg = repoStatus + " • " + m.statusMsg
				m.statusIsError = false
			}
		} else if m.activeRecipe != nil {
			m.applyRecipe(m.activeRecipe)
		} else {
			m.applyFilter()
		}
		m.updateListDelegate()

		m.showRepoPicker = false
		restored := m.restoreFocusFromRepoPicker()
		m.syncSecondaryViewsForRepoScope(restored)
		m.focused = restored
	}
	return m
}

// handleLabelPickerKeys handles keyboard input when label picker is focused
// (bv-126) and preserves commands returned by its embedded text input.
func (m *Model) handleLabelPickerKeys(msg tea.KeyMsg) (*Model, tea.Cmd) {
	var inputCmd tea.Cmd
	switch msg.String() {
	case "esc":
		m.showLabelPicker = false
		m.labelPicker.Blur()
		m.endEmbeddedTextInputSession(embeddedTextInputLabelPicker)
		m.focused = m.restoreTopModalOrListFocus()
	// Only non-printable keys move the selection. The filter input is always
	// focused, so j and k, like every other printable key, are typed into the
	// query (#213; q was fixed the same way in #176).
	case "down", "ctrl+n":
		m.labelPicker.MoveDown()
	case "up", "ctrl+p":
		m.labelPicker.MoveUp()
	case "enter":
		if selected := m.labelPicker.SelectedLabel(); selected != "" {
			m.showVelocityComparison = false
			m.setActiveRecipe(nil)
			m.currentFilter = "label:" + selected
			m.applyFilter()
			m.statusMsg = fmt.Sprintf("Filtered by label: %s", selected)
			m.statusIsError = false
			if !m.isBoardView && !m.isGraphView && !m.isTreeView {
				m.exitInsightsView()
				m.exitActionableView()
				m.exitTreeView()
				m.exitHistoryView()
				m.isSprintView = false
				m.savedViewFocus = focusList
			}
		}
		m.showLabelPicker = false
		m.labelPicker.Blur()
		m.endEmbeddedTextInputSession(embeddedTextInputLabelPicker)
		m.focused = m.restoreTopModalOrListFocus()
	default:
		// Pass other keys to text input for fuzzy search
		inputCmd = m.labelPicker.UpdateInput(msg)
		inputCmd = m.scopeEmbeddedTextInputCmd(embeddedTextInputLabelPicker, inputCmd)
	}
	return m, inputCmd
}

// handleInsightsKeys handles keyboard input when insights panel is focused
func (m *Model) handleInsightsKeys(msg tea.KeyMsg) *Model {
	switch msg.String() {
	case "esc", "backspace":
		if m.insightsPanel.IsHeatmapActive() && m.insightsPanel.IsHeatmapDrillDown() {
			m.insightsPanel.HeatmapBack()
			return m
		}
		if msg.String() == "esc" {
			if m.insightsPanel.focusedPanel == PanelCycles && m.insightsPanel.CycleCutPreflight() != nil {
				m.insightsPanel.SetCycleCutPreflight(nil)
				m.statusMsg = "Cycle-cut preflight cleared"
				m.statusIsError = false
				return m
			}
			if m.hasListWhatIfBatch() {
				m.clearListWhatIfBatch()
				m.statusMsg = "Batch What-If cleared"
				m.statusIsError = false
				return m
			}
			m.insightsPanel.SetCycleCutPreflight(nil)
			m.focused = focusList
			m.syncListWhatIfBatch()
		}
	case "j", "down":
		if m.insightsPanel.IsHeatmapActive() {
			m.insightsPanel.HeatmapMoveDown()
		} else {
			m.insightsPanel.MoveDown()
		}
	case "k", "up":
		if m.insightsPanel.IsHeatmapActive() {
			m.insightsPanel.HeatmapMoveUp()
		} else {
			m.insightsPanel.MoveUp()
		}
	case "g", "home":
		m.insightsPanel.MoveToTop()
	case "G", "end":
		m.insightsPanel.MoveToBottom()
	case "ctrl+d", "pgdown":
		m.insightsPanel.PageDown()
	case "ctrl+u", "pgup":
		m.insightsPanel.PageUp()
	case "ctrl+j":
		// Scroll detail panel down
		m.insightsPanel.ScrollDetailDown()
	case "ctrl+k":
		// Scroll detail panel up
		m.insightsPanel.ScrollDetailUp()
	case "h", "left":
		if m.insightsPanel.IsHeatmapActive() && !m.insightsPanel.IsHeatmapDrillDown() {
			m.insightsPanel.HeatmapMoveLeft()
		} else {
			m.insightsPanel.PrevPanel()
		}
	case "shift+tab":
		m.insightsPanel.PrevPanel()
	case "l", "right":
		if m.insightsPanel.IsHeatmapActive() && !m.insightsPanel.IsHeatmapDrillDown() {
			m.insightsPanel.HeatmapMoveRight()
		} else {
			m.insightsPanel.NextPanel()
		}
	case "tab":
		m.insightsPanel.NextPanel()
	case "e":
		// Toggle explanations
		m.insightsPanel.ToggleExplanations()
	case "x":
		// Toggle calculation details
		m.insightsPanel.ToggleCalculation()
	case "m", "H":
		// Toggle heatmap view (bv-95, bv-t4yg) - "m" (footer) or "H" (heatmap header hint)
		m.insightsPanel.ToggleHeatmap()
	case "enter":
		if m.insightsPanel.IsHeatmapActive() && !m.insightsPanel.IsHeatmapDrillDown() {
			m.insightsPanel.HeatmapEnter()
			return m
		}
		// Jump to selected issue in list view
		selectedID := m.insightsPanel.SelectedIssueID()
		if selectedID != "" {
			m.insightsPanel.SetCycleCutPreflight(nil)
			m.revealRecipeIssue(selectedID)
			m.selectListIssueByID(selectedID)
			m.focused = focusList
			if m.isSplitView {
				m.focused = focusDetail
			} else {
				m.showDetails = true
				m.focused = focusDetail
				m.viewport.GotoTop()
			}
			m.syncListWhatIfBatch()
			m.updateViewportContent()
		}
	}
	return m
}

func (m *Model) toggleTimeTravelPrompt() (*Model, tea.Cmd) {
	if m.timeTravelMode {
		m.exitTimeTravelMode()
		return m, nil
	}
	// Show input prompt for revision. When invoked from list/detail,
	// cancel returns to list; when invoked from a secondary view
	// (Insights, Tree, FlowMatrix, Attention, LabelDashboard), Esc
	// cancels in place back to that view.
	if m.focused == focusList || m.focused == focusDetail {
		if !m.isSplitView {
			m.showDetails = false
		}
		m.savedViewFocus = focusList
	} else {
		m.recordSavedViewFocus()
	}
	m.showTimeTravelPrompt = true
	m.timeTravelInput.SetValue("")
	m.focused = m.restoreTopModalOrListFocus()
	cmd := m.beginEmbeddedTextInputSession(
		embeddedTextInputTimeTravel,
		m.timeTravelInput.Focus(),
	)
	return m, cmd
}

// handleListKeys handles keyboard input when the list is focused and returns
// any command needed by a newly focused embedded component.
func (m *Model) handleListKeys(msg tea.KeyMsg) (*Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg.String() {
	case "enter":
		if !m.isSplitView {
			m.showDetails = true
			m.focused = focusDetail
			m.viewport.GotoTop() // Reset scroll position for new issue
			m.updateViewportContent()
		}
	case "home":
		m.list.Select(0)
	case "G", "end":
		m.selectListIndex(len(m.list.VisibleItems()) - 1)
	case "ctrl+d":
		// Page down
		m.selectListIndex(m.listIndexInBounds() + m.height/3)
	case "ctrl+u":
		// Page up
		m.selectListIndex(m.listIndexInBounds() - m.height/3)
	case "o":
		m.setActiveRecipe(nil)
		m.currentFilter = "open"
		m.applyFilter()
	case "c":
		m.setActiveRecipe(nil)
		m.currentFilter = "closed"
		m.applyFilter()
	case "r":
		m.setActiveRecipe(nil)
		m.currentFilter = "ready"
		m.applyFilter()
	// Note: "a" is the actionable-view toggle handled in Update; filters are
	// cleared with esc (see the global esc handler / clearAllFilters).
	case "n", "N":
		// Time-travel: next / previous changed issue in list order.
		if m.timeTravelMode {
			m.jumpToChangedIssue(msg.String() == "n")
		}
	case "t":
		m, cmd = m.toggleTimeTravelPrompt()
	case "T":
		// Quick time-travel with default HEAD~5
		if m.timeTravelMode {
			m.exitTimeTravelMode()
		} else {
			m.enterTimeTravelMode("HEAD~5")
		}
	case "C":
		// Copy selected issue to clipboard
		cmd = m.copyIssueToClipboard()
	// Note: "O" (open in editor) is handled at the Update level for tea.Cmd support (bv-134)
	case "h":
		// Toggle history view
		if !m.isHistoryView {
			cmd = m.enterHistoryView()
		}
	case "S":
		// Apply triage recipe - sort by triage score (bv-151)
		if r := m.recipeLoader.Get("triage"); r != nil {
			m.setActiveRecipe(r)
			m.applyRecipe(r)
		}
	case "s":
		// Cycle sort mode (bv-3ita)
		m.cycleSortMode()
	case "V":
		// Show cass session preview modal (bv-5bqh)
		cmd = m.showCassSessionModal()
	case "U":
		// Show self-update modal or trigger active update check (bv-182)
		cmd = m.triggerSelfUpdateAction()
	case "y":
		// Copy ID to clipboard (consistent with board view - bv-yg39)
		cmd = m.copyIssueIDByIDCmd(m.selectedIssueIDForEditor())
	case "W":
		// Toggle selected issue in main-list Batch What-If (W39-4)
		m.handleListWhatIfBatchKey()
	}
	return m, cmd
}

// handleTimeTravelInputKeys handles keyboard input for the time-travel revision prompt
func (m *Model) handleTimeTravelInputKeys(msg tea.KeyMsg) (*Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg.String() {
	case "enter":
		// Submit the revision
		revision := strings.TrimSpace(m.timeTravelInput.Value())
		if revision == "" {
			revision = "HEAD~5" // Default if empty
		}
		m.showTimeTravelPrompt = false
		m.timeTravelInput.Blur()
		m.endEmbeddedTextInputSession(embeddedTextInputTimeTravel)
		m.enterTimeTravelMode(revision)
		if m.timeTravelMode && !m.isBoardView && !m.isGraphView && m.savedViewFocus != focusTree {
			m.exitActionableView()
			m.exitHistoryView()
			m.isSprintView = false
			m.showVelocityComparison = false
			m.savedViewFocus = focusList
		}
		m.focused = m.restoreTopModalOrListFocus()
	case "esc":
		// Cancel
		m.showTimeTravelPrompt = false
		m.timeTravelInput.Blur()
		m.endEmbeddedTextInputSession(embeddedTextInputTimeTravel)
		m.focused = m.restoreTopModalOrListFocus()
	default:
		// Update the textinput
		m.timeTravelInput, cmd = m.timeTravelInput.Update(msg)
		cmd = m.scopeEmbeddedTextInputCmd(embeddedTextInputTimeTravel, cmd)
	}
	return m, cmd
}

func isHistoryFileTreeNavKey(key string) bool {
	switch key {
	case "j", "down", "k", "up", "ctrl+d", "ctrl+u", "pgdown", "pgup", "home", "G", "end", "enter", "l", "right", " ", "left", "backspace", "tab":
		return true
	default:
		return false
	}
}

func isModalFocus(f focus) bool {
	switch f {
	case focusQuitConfirm, focusHelp, focusTutorial, focusAgentPrompt,
		focusCassModal, focusUpdateModal, focusTimeTravelInput,
		focusRecipePicker, focusRepoPicker, focusLabelPicker:
		return true
	default:
		return false
	}
}

func (m *Model) recordSavedViewFocus() {
	if !isModalFocus(m.focused) {
		m.savedViewFocus = m.focused
	}
}

func (m *Model) exitGraphView() {
	if m.isGraphView {
		m.graphView.ClearCheckDep()
		m.graphView.ClearWhatIfBatch()
	}
	m.isGraphView = false
}

func (m *Model) exitBoardView() {
	if m.isBoardView {
		m.board.ClearWhatIfBatch()
	}
	m.isBoardView = false
}

func (m *Model) exitInsightsView() {
	m.insightsPanel.SetCycleCutPreflight(nil)
	if m.focused == focusInsights {
		m.focused = focusList
		m.syncListWhatIfBatch()
	}
}

func (m *Model) exitActionableView() {
	if m.isActionableView {
		m.actionableView.ClearWhatIfBatch()
	}
	m.isActionableView = false
}

func (m *Model) exitTreeView() {
	m.isTreeView = false
	m.treeDetailsEnabled = false
	m.treeDetailIssueID = ""
	m.treeHasSavedFlatLayout = false
	m.tree.ClearWhatIfBatch()
	m.tree.HideDetail()
	m.tree.SetExternalDetailShown(false)
}

func (m *Model) exitHistoryView() {
	if m.isHistoryView {
		m.cancelCausalityLoad()
		m.causalityRequestGen++
	}
	m.isHistoryView = false
}

func (m *Model) resetUnderlyingViewToMainList() {
	hadFlowDetail := m.flowDetailID != ""
	m.flowDetailID = ""
	m.insightsPanel.SetCycleCutPreflight(nil)
	m.exitBoardView()
	m.exitGraphView()
	m.exitActionableView()
	m.exitTreeView()
	m.exitHistoryView()
	m.isSprintView = false
	m.showVelocityComparison = false
	if !m.isSplitView {
		m.showDetails = false
	}
	m.savedViewFocus = focusList
	if !isModalFocus(m.focusBeforeRepoPicker) {
		m.focusBeforeRepoPicker = focusList
	}
	if !isModalFocus(m.focusBeforeHelp) {
		m.focusBeforeHelp = focusList
	}
	if !isModalFocus(m.focusBeforeTutorial) {
		m.focusBeforeTutorial = focusList
	}
	if !isModalFocus(m.cassReturnFocus) {
		m.cassReturnFocus = focusList
	}
	if hadFlowDetail && m.width > 0 && m.height > 0 {
		m.applyContentSizing()
		if m.isSplitView {
			m.updateViewportContent()
		}
	}
}

func (m *Model) hasOpenModalOverlay() bool {
	return m.showQuitConfirm || m.showHelp || m.showTutorial ||
		m.showAgentPrompt || m.showCassModal || m.showUpdateModal ||
		m.showTimeTravelPrompt || m.showRecipePicker || m.showRepoPicker ||
		m.showLabelPicker
}

func (m *Model) ensureActiveModalInputFocus() {
	if m.focused == focusTimeTravelInput && m.showTimeTravelPrompt && !m.timeTravelInput.Focused() {
		_ = m.timeTravelInput.Focus()
	}
	if m.focused == focusLabelPicker && m.showLabelPicker && !m.labelPicker.input.Focused() {
		_ = m.labelPicker.Focus()
	}
}

func (m *Model) openHelpFromFocus(prior focus) {
	m.focusBeforeHelp = prior
	m.showHelp = true
	m.focused = focusHelp
	m.helpScroll = 0
}

func (m *Model) effectiveTutorialKeyBindings() TutorialKeyBindings {
	if !m.tutorialKeyBindingsLoaded && m.tutorialKeyBindings.DirectTutorial == "" && m.tutorialKeyBindings.ContextHelp == "" {
		return DefaultTutorialKeyBindings()
	}
	return m.tutorialKeyBindings
}

func (m *Model) ensureCapsLockTracker() *CapsLockTracker {
	if m.capsLockTracker == nil {
		m.capsLockTracker = NewCapsLockTracker()
	}
	return m.capsLockTracker
}

// SetTutorialKeyBindings configures tutorial and context-help trigger bindings.
func (m *Model) SetTutorialKeyBindings(bindings TutorialKeyBindings) {
	m.tutorialKeyBindings = bindings
	m.tutorialKeyBindingsLoaded = true
}

// TutorialKeyBindings returns the active tutorial and context-help trigger bindings.
func (m *Model) TutorialKeyBindings() TutorialKeyBindings {
	return m.effectiveTutorialKeyBindings()
}

func (m *Model) openFullTutorialFromFocus(prior focus) {
	if !m.showTutorial {
		if m.showHelp {
			m.focusBeforeTutorial = m.focusBeforeHelp
		} else {
			m.focusBeforeTutorial = prior
		}
	}
	m.showTutorial = true
	m.showHelp = false
	m.helpScroll = 0
	m.tutorialModel.SetContextMode(false)
	m.syncTutorialSize()
	m.tutorialModel.markCurrentPageViewed()
	m.focused = focusTutorial
}

func (m *Model) syncTutorialSize() {
	w, h := m.width, m.height
	m.tutorialModel.SetSize(w, h)
	if h > 0 {
		m.tutorialModel.SetBodyHeight(max(1, h-1))
	} else {
		m.tutorialModel.SetBodyHeight(0)
	}
}

func (m *Model) openContextTutorialWithContext(prior focus, ctx string) {
	if !m.showTutorial {
		if m.showHelp {
			m.focusBeforeTutorial = m.focusBeforeHelp
		} else {
			m.focusBeforeTutorial = prior
		}
	}
	m.showHelp = false
	m.helpScroll = 0
	m.showTutorial = true
	m.tutorialModel.SetContext(ctx)
	m.tutorialModel.SetContextMode(true)
	m.syncTutorialSize()
	m.tutorialModel.markCurrentPageViewed()
	m.focused = focusTutorial
}

func (m *Model) openContextTutorialFromFocus(prior focus) {
	m.openContextTutorialWithContext(prior, string(m.CurrentContext()))
}

func (m *Model) validateViewFocus(candidate focus) focus {
	if m.showVelocityComparison {
		return focusVelocityComparison
	}
	switch candidate {
	case focusVelocityComparison:
		if m.showVelocityComparison {
			return focusVelocityComparison
		}
	case focusAttention, focusInsights, focusFlowMatrix, focusTree, focusLabelDashboard:
		if !m.isGraphView && !m.isBoardView && !m.isActionableView && !m.isHistoryView && !m.isSprintView {
			return candidate
		}
	case focusDetail:
		if ((m.isTreeView && m.treeDetailsEnabled) || m.isSplitView || m.showDetails) &&
			!m.isGraphView && !m.isBoardView && !m.isActionableView && !m.isHistoryView && !m.isSprintView {
			return focusDetail
		}
	}
	if m.isGraphView {
		return focusGraph
	}
	if m.isBoardView {
		return focusBoard
	}
	if m.isActionableView {
		return focusActionable
	}
	if m.isHistoryView {
		return focusHistory
	}
	if m.isSprintView {
		return focusSprint
	}
	if m.isTreeView {
		return focusTree
	}
	if m.showDetails && !m.isSplitView {
		return focusDetail
	}
	return focusList
}

func (m *Model) restoreUnderlyingViewFocus() focus {
	candidate := m.focused
	if isModalFocus(candidate) {
		candidate = m.savedViewFocus
	}
	return m.validateViewFocus(candidate)
}

func (m *Model) restoreTopModalOrListFocus() focus {
	if m.showQuitConfirm {
		return focusQuitConfirm
	}
	if m.showHelp {
		return focusHelp
	}
	if m.showTutorial {
		return focusTutorial
	}
	if m.showAgentPrompt {
		return focusAgentPrompt
	}
	if m.showCassModal {
		return focusCassModal
	}
	if m.showUpdateModal {
		return focusUpdateModal
	}
	if m.showTimeTravelPrompt {
		return focusTimeTravelInput
	}
	if m.showRecipePicker {
		return focusRecipePicker
	}
	if m.showRepoPicker {
		return focusRepoPicker
	}
	if m.showLabelPicker {
		return focusLabelPicker
	}
	return m.restoreUnderlyingViewFocus()
}

// restoreFocusFromHelp returns the exact focus that opened the help overlay,
// respecting any active modal overlay and validating live view flags.
func (m *Model) restoreFocusFromHelp() focus {
	if m.showQuitConfirm {
		return focusQuitConfirm
	}
	if m.showTutorial {
		return focusTutorial
	}
	if m.showAgentPrompt {
		return focusAgentPrompt
	}
	if m.showCassModal {
		return focusCassModal
	}
	if m.showUpdateModal {
		return focusUpdateModal
	}
	if m.showTimeTravelPrompt {
		return focusTimeTravelInput
	}
	if m.showRecipePicker {
		return focusRecipePicker
	}
	if m.showRepoPicker {
		return focusRepoPicker
	}
	if m.showLabelPicker {
		return focusLabelPicker
	}
	if isModalFocus(m.focusBeforeHelp) {
		return m.restoreUnderlyingViewFocus()
	}
	return m.validateViewFocus(m.focusBeforeHelp)
}

// restoreFocusFromTutorial returns the focus that was active before the tutorial opened,
// respecting any active modal overlay and validating live view flags.
func (m *Model) restoreFocusFromTutorial() focus {
	if m.showQuitConfirm {
		return focusQuitConfirm
	}
	if m.showHelp {
		return focusHelp
	}
	if m.showAgentPrompt {
		return focusAgentPrompt
	}
	if m.showCassModal {
		return focusCassModal
	}
	if m.showUpdateModal {
		return focusUpdateModal
	}
	if m.showTimeTravelPrompt {
		return focusTimeTravelInput
	}
	if m.showRecipePicker {
		return focusRecipePicker
	}
	if m.showRepoPicker {
		return focusRepoPicker
	}
	if m.showLabelPicker {
		return focusLabelPicker
	}
	if isModalFocus(m.focusBeforeTutorial) {
		return m.restoreUnderlyingViewFocus()
	}
	return m.validateViewFocus(m.focusBeforeTutorial)
}

// effectiveUnderlyingFocus unwraps transient modal focuses so background/live reloads
// refresh the active underlying view cleanly.
func (m *Model) effectiveUnderlyingFocus() focus {
	if !isModalFocus(m.focused) {
		return m.validateViewFocus(m.focused)
	}
	f := m.focused
	for range 4 {
		switch f {
		case focusHelp:
			f = m.focusBeforeHelp
		case focusTutorial:
			f = m.focusBeforeTutorial
		case focusRepoPicker:
			f = m.focusBeforeRepoPicker
		case focusCassModal:
			f = m.cassReturnFocus
		default:
			if isModalFocus(f) {
				return m.restoreUnderlyingViewFocus()
			}
			return m.validateViewFocus(f)
		}
		if !isModalFocus(f) && f != focusList {
			return m.validateViewFocus(f)
		}
	}
	return m.restoreUnderlyingViewFocus()
}

// handleHelpKeys handles keyboard input when the help overlay is focused
func (m *Model) handleHelpKeys(msg tea.KeyMsg) *Model {
	maxScroll := m.maxHelpScroll()
	if m.helpScroll > maxScroll {
		m.helpScroll = maxScroll
	}
	if m.helpScroll < 0 {
		m.helpScroll = 0
	}
	switch msg.String() {
	case "j", "down":
		m.helpScroll = min(m.helpScroll+1, maxScroll)
	case "k", "up":
		if m.helpScroll > 0 {
			m.helpScroll--
		}
	case "ctrl+d", "pgdown":
		m.helpScroll = min(m.helpScroll+10, maxScroll)
	case "ctrl+u", "pgup":
		m.helpScroll = max(m.helpScroll-10, 0)
	case "home", "g":
		m.helpScroll = 0
	case "G", "end":
		m.helpScroll = maxScroll
	case "q", "esc", "?", "f1":
		// Close help overlay and restore previous focus
		m.showHelp = false
		m.helpScroll = 0
		m.focused = m.restoreFocusFromHelp()
	case " ": // Space opens interactive tutorial when enabled (bv-0trk, bv-8y31)
		if m.effectiveTutorialKeyBindings().HelpModalSpace {
			reopenedFromTutorial := m.focusBeforeHelp == focusTutorial && m.showTutorial
			if m.focusBeforeHelp != focusTutorial {
				m.focusBeforeTutorial = m.focusBeforeHelp
			}
			m.showHelp = false
			m.helpScroll = 0
			m.showTutorial = true
			if !reopenedFromTutorial {
				m.tutorialModel.SetContextMode(false)
				m.syncTutorialSize()
				m.tutorialModel.markCurrentPageViewed()
			}
			m.focused = focusTutorial
		} else {
			m.showHelp = false
			m.helpScroll = 0
			m.focused = m.restoreFocusFromHelp()
		}
	default:
		// Any other key dismisses help and restores previous focus
		m.showHelp = false
		m.helpScroll = 0
		m.focused = m.restoreFocusFromHelp()
	}
	return m
}

func (m *Model) renderLoadingScreen() string {
	frame := workerSpinnerFrames[0]
	if m.backgroundWorker != nil && m.backgroundWorker.State() == WorkerProcessing {
		frame = workerSpinnerFrames[m.workerSpinnerIdx%len(workerSpinnerFrames)]
	}

	spinnerStyle := lipgloss.NewStyle().Foreground(ColorInfo).Bold(true)
	titleStyle := lipgloss.NewStyle().Foreground(ColorText).Bold(true)
	subStyle := lipgloss.NewStyle().Foreground(ColorMuted)

	lines := []string{
		spinnerStyle.Render(frame),
		"",
		titleStyle.Render("Loading beads..."),
	}
	if m.beadsPath != "" {
		lines = append(lines, "", subStyle.Render(m.beadsPath))
	}

	content := lipgloss.JoinVertical(lipgloss.Center, lines...)
	return lipgloss.Place(m.width, m.height-1, lipgloss.Center, lipgloss.Center, content)
}

func (m *Model) View() string {
	if !m.ready {
		return "Initializing..."
	}

	body := m.renderBody()
	footer := m.renderFooter()

	// Ensure the final output fits exactly in the terminal height
	// This prevents the header from being pushed off the top
	finalStyle := lipgloss.NewStyle().
		Width(m.width).
		Height(m.height).
		MaxHeight(m.height)

	return finalStyle.Render(lipgloss.JoinVertical(lipgloss.Left, body, footer))
}

// renderBody renders everything above the footer: the active view or overlay,
// plus the shortcuts sidebar when it is visible. The result is always exactly
// m.width cells wide and m.height-1 rows tall (GH #209).
func (m *Model) renderBody() string {
	body, overlay := m.renderMainView()

	// Add shortcuts sidebar if enabled and there is room for it (bv-3qi5).
	if !overlay && m.sidebarVisible() {
		bodyWidth := m.mainContentWidth()
		bodyHeight := max(m.height-1, 1)
		// Update sidebar focus for registry-based bindings (bv-xl6g)
		m.shortcutsSidebar.SetFocus(m.focused)
		// The sidebar spans the full body height (border included), leaving
		// the last row for the footer.
		m.shortcutsSidebar.SetSize(m.shortcutsSidebar.Width(), bodyHeight)
		sidebar := m.shortcutsSidebar.View()
		// Hard-clamp the body to its reserved box before joining. Views are
		// laid out in bodyWidth, but some have minimum widths (e.g. fixed-width
		// columns) they cannot shrink below on a narrow terminal. An over-wide
		// or over-tall line must be clipped here rather than wrapped by the
		// final clamp in View(), which would interleave sidebar rows with body
		// rows and push the footer off-screen (GH #209). Padding to bodyWidth
		// keeps the sidebar pinned to the right edge.
		body = fitBlock(body, bodyWidth, bodyHeight)
		body = lipgloss.JoinHorizontal(lipgloss.Top, body, sidebar)
	}
	// Clip every body, with or without the sidebar, to the rows above the
	// footer. Views size themselves to fit, but one that draws a line too
	// many (or too wide) must be cut here: the final clamp in View() would
	// wrap wide lines and cut from the bottom, dropping the footer.
	return fitBlock(body, m.width, max(m.height-1, 1))
}

// renderMainView renders the active view, or the full-screen overlay covering
// it, without the shortcuts sidebar. overlay reports whether an overlay
// (modal, picker, prompt, help, tutorial, loading screen) was rendered: those
// replace the whole body at the full terminal width, and the sidebar, which
// lists shortcuts for the underlying view, is not appended to them.
func (m *Model) renderMainView() (body string, overlay bool) {
	// Width/height available to the main view. When the shortcuts sidebar is
	// visible, mainContentWidth() reserves its column so every view is laid out
	// into the remaining width rather than drawn full-width and then pushed past
	// the terminal edge by the appended sidebar (#168, GH #209).
	bodyWidth := m.mainContentWidth()
	bodyHeight := m.height - 1

	overlay = true

	// Quit confirmation overlay takes highest priority
	if m.showQuitConfirm {
		body = m.renderQuitConfirm()
	} else if m.showHelp {
		body = m.renderHelpOverlay()
	} else if m.showTutorial {
		// Interactive tutorial (bv-8y31) - full screen overlay sized to bodyHeight above footer
		body = m.tutorialModel.ViewForBodyHeight(max(1, bodyHeight))
	} else if m.showAgentPrompt {
		// AGENTS.md prompt modal (bv-i8dk)
		body = m.agentPromptModal.CenterModal(m.width, m.height-1)
	} else if m.showCassModal {
		// Cass session preview modal (bv-5bqh)
		body = m.cassModal.CenterModal(m.width, m.height-1)
	} else if m.showUpdateModal {
		// Self-update modal (bv-182)
		body = m.updateModal.CenterModal(m.width, m.height-1)
	} else if m.showLabelHealthDetail && m.labelHealthDetail != nil {
		body = m.renderLabelHealthDetail(*m.labelHealthDetail)
	} else if m.showLabelGraphAnalysis && m.labelGraphAnalysisResult != nil {
		body = m.renderLabelGraphAnalysis()
	} else if m.showLabelDrilldown && m.labelDrilldownLabel != "" {
		body = m.renderLabelDrilldown()
	} else if m.showAlertsPanel {
		body = m.renderAlertsPanel()
	} else if m.showTimeTravelPrompt {
		body = m.renderTimeTravelPrompt()
	} else if m.showRecipePicker {
		body = m.recipePicker.View()
	} else if m.showRepoPicker {
		body = m.repoPicker.View()
	} else if m.showLabelPicker {
		body = m.labelPicker.View()
	} else if m.snapshotInitPending && m.snapshot == nil {
		body = m.renderLoadingScreen()
	} else {
		overlay = false
		switch {
		case m.showVelocityComparison || m.focused == focusVelocityComparison:
			m.velocityComparison.SetSize(bodyWidth, bodyHeight)
			body = m.velocityComparison.View()
		case m.focused == focusAttention:
			m.attentionView.SetSize(bodyWidth, bodyHeight)
			body = m.attentionView.View()
		case m.focused == focusInsights:
			m.insightsPanel.SetSize(bodyWidth, bodyHeight)
			body = m.insightsPanel.View()
		case m.focused == focusFlowMatrix:
			m.flowMatrix.SetSize(bodyWidth, bodyHeight)
			if m.flowDetailID != "" {
				body = m.viewport.View()
			} else {
				body = m.flowMatrix.View()
			}
		case m.isTreeView || m.focused == focusTree:
			// Collapsible tree presentation of the main issue panel (#218).
			m.tree.SetWorkspaceMode(m.workspaceMode)
			scopeAn, scopeStats, scopeETA := m.activeScopeAnalysis()
			m.tree.SetPriorityHints(m.activeScopePriorityHints(), m.showPriorityHints)
			m.tree.SetTelemetry(scopeAn, scopeStats, scopeETA)
			m.tree.SetRiskByID(m.activeScopeRiskMap())
			m.tree.SetReferenceTime(m.analysisReferenceTime())
			m.tree.SetExternalDetailShown(m.isTreeView && m.treeDetailsEnabled)
			if m.treeDetailsSplitActive() {
				body = m.renderTreeSplitView(bodyWidth, bodyHeight)
			} else if m.isTreeView && m.treeDetailsEnabled && m.focused == focusDetail {
				body = m.viewport.View()
			} else {
				body = m.renderTreePane(bodyWidth, max(bodyHeight, 1))
			}
		case m.isGraphView:
			graphAn, _, graphETA := m.activeScopeAnalysis()
			m.graphView.SetAnalyzer(graphAn, m.analysisReferenceTime)
			m.graphView.SetETAContext(graphETA)
			m.graphView.SetPriorityHints(m.activeScopePriorityHints())
			body = m.graphView.View(bodyWidth, bodyHeight)
		case m.isBoardView:
			boardAn, boardStats, boardETA := m.activeScopeAnalysis()
			m.board.SetAnalyzer(boardAn)
			m.board.SetAnalysis(boardStats)
			m.board.SetETAContext(boardETA)
			m.board.SetPriorityHints(m.activeScopePriorityHints())
			m.board.SetRiskByID(m.activeScopeRiskMap())
			m.board.SetSize(bodyWidth, bodyHeight)
			body = m.board.View(bodyWidth, bodyHeight)
		case m.isActionableView:
			m.actionableView.SetSize(bodyWidth, m.height-2)
			body = m.actionableView.Render()
		case m.isHistoryView:
			if m.historyReportIsCurrent() {
				m.historyView.SetSize(bodyWidth, bodyHeight)
				body = m.historyView.View()
			} else {
				message := "Loading history…"
				if m.historyLoadFailed {
					message = "History unavailable; press h to retry"
				}
				body = lipgloss.Place(max(bodyWidth, 1), max(bodyHeight, 1), lipgloss.Center, lipgloss.Center, message)
			}
		case m.isSprintView:
			body = m.sprintViewText
		case m.focused == focusLabelDashboard:
			m.labelDashboard.SetSize(bodyWidth, bodyHeight)
			body = m.labelDashboard.View()
		case m.isSplitView:
			body = m.renderSplitView()
		default:
			// Mobile view
			if m.showDetails {
				body = m.viewport.View()
			} else {
				body = m.renderListWithHeader()
			}
		}
	}
	return body, overlay
}

// fitBlock clips a rendered block to at most width display cells per line and
// at most height lines, then pads it to exactly width x height cells. Clipping
// is ANSI-aware (escape sequences never count toward the width and are never
// split), so styled content keeps its colors.
func fitBlock(s string, width, height int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	for i, ln := range lines {
		if ansi.StringWidth(ln) > width {
			ln = ansi.Truncate(ln, width, "")
		}
		if pad := width - ansi.StringWidth(ln); pad > 0 {
			ln += strings.Repeat(" ", pad)
		}
		lines[i] = ln
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderQuitConfirm() string {
	t := m.theme

	boxStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Blocked).
		Padding(1, 3).
		Align(lipgloss.Center)

	titleStyle := t.Renderer.NewStyle().
		Foreground(t.Blocked).
		Bold(true)

	textStyle := t.Renderer.NewStyle().
		Foreground(t.Base.GetForeground())

	keyStyle := t.Renderer.NewStyle().
		Foreground(t.Primary).
		Bold(true)

	content := titleStyle.Render("Quit bv?") + "\n\n" +
		textStyle.Render("Press ") + keyStyle.Render("Esc") + textStyle.Render(" or ") + keyStyle.Render("Y") + textStyle.Render(" to quit\n") +
		textStyle.Render("Press any other key to cancel")

	box := boxStyle.Render(content)

	return lipgloss.Place(
		m.width,
		m.height-1,
		lipgloss.Center,
		lipgloss.Center,
		box,
	)
}

func (m *Model) renderListWithHeader() string {
	t := m.theme

	// Calculate dimensions based on actual list height set in sizing
	availableHeight := m.list.Height()
	if availableHeight == 0 {
		availableHeight = m.height - 3 // fallback
	}

	// Width available to this (single-column) body. When the shortcuts sidebar
	// is open it reserves its own column, so the header/page lines and the final
	// clamp below must shrink to the reserved width — otherwise the body is drawn
	// at the full terminal width and JoinHorizontal(body, sidebar) in View()
	// overflows past the terminal edge and wraps back into the panes (#168). The
	// list itself was already sized to mainContentWidth() in applyContentSizing.
	bodyWidth := m.mainContentWidth()

	// Render column header.
	//
	// Clamp to a single line (Height/MaxHeight 1): the header strings below are
	// ~65 columns wide, so on a narrow terminal (bodyWidth-2 < header width) they
	// would otherwise wrap to a 2nd line, misaligning columns AND shifting every
	// list row down by a line, which broke the click->row mapping in
	// handleLeftClick (bv-164). See listChromeLines().
	headerStyle := t.Renderer.NewStyle().
		Background(t.Primary).
		Foreground(lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#282A36"}).
		Bold(true).
		Width(bodyWidth - 2).
		Height(1).
		MaxHeight(1)

	header := headerStyle.Render(m.formatListHeader(bodyWidth-2, false))

	// Page info
	totalItems := len(m.list.VisibleItems())
	currentIdx := m.listIndexInBounds()
	itemsPerPage := availableHeight
	if itemsPerPage < 1 {
		itemsPerPage = 1
	}
	currentPage := (currentIdx / itemsPerPage) + 1
	totalPages := (totalItems + itemsPerPage - 1) / itemsPerPage
	if totalPages < 1 {
		totalPages = 1
	}
	startItem := 0
	endItem := 0
	if totalItems > 0 {
		startItem = (currentPage-1)*itemsPerPage + 1
		endItem = startItem + itemsPerPage - 1
		if endItem > totalItems {
			endItem = totalItems
		}
	}

	pageInfo := fmt.Sprintf(" Page %d of %d (items %d-%d of %d) ", currentPage, totalPages, startItem, endItem, totalItems)
	pageStyle := t.Renderer.NewStyle().
		Foreground(t.Secondary).
		Align(lipgloss.Right).
		Width(bodyWidth - 2)

	// Combine header with page info on the right
	headerLine := lipgloss.JoinHorizontal(lipgloss.Top,
		header,
	)

	// List view - just render it normally since bubbles handles scrolling
	listView := m.listViewInBounds()

	// Page indicator line
	pageLine := pageStyle.Render(pageInfo)

	// Combine all elements and force exact height
	// bodyHeight = m.height - 1 (1 for footer)
	bodyHeight := m.height - 1
	if bodyHeight < 3 {
		bodyHeight = 3
	}

	// Build content with explicit height constraint
	// Header (1) + List + PageLine (1) must fit in bodyHeight
	content := lipgloss.JoinVertical(lipgloss.Left, headerLine, listView, pageLine)

	// Force exact width/height to prevent overflow. Width is the reserved body
	// width (mainContentWidth) so the appended shortcuts sidebar fits within the
	// terminal rather than overflowing it (#168).
	return lipgloss.NewStyle().
		Width(bodyWidth).
		Height(bodyHeight).
		MaxHeight(bodyHeight).
		Render(content)
}

// ToggleSplitView manually toggles split-view layout and records the user override
// so subsequent WindowSizeMsg events preserve the choice across narrow-then-wide resizes.
func (m *Model) ToggleSplitView() {
	if m.width < SplitViewMinWidth {
		m.isSplitView = false
		m.statusMsg = "Split view requires terminal width ≥80 cols"
		m.statusIsError = false
		return
	}
	m.isSplitView = !m.isSplitView
	m.splitViewUserOverride = true
	m.splitViewUserWant = m.isSplitView
	if m.isSplitView {
		m.showDetails = false
		m.statusMsg = "Split view enabled"
	} else {
		if m.focused == focusDetail && !m.showDetails {
			m.focused = focusList
		}
		m.statusMsg = "Split view disabled"
	}
	m.statusIsError = false
	m.applyContentSizing()
	if m.isSplitView {
		m.updateViewportContent()
	}
}

func (m *Model) formatListHeader(width int, split bool) string {
	if width < 1 {
		width = 1
	}
	hasMetrics := len(recipeMetricNames(m.activeRecipe)) > 0
	if m.activeRecipe != nil && (len(m.activeRecipe.View.Columns) > 0 || hasMetrics) {
		cols := m.activeRecipe.View.Columns
		if len(cols) == 0 {
			cols = []string{"id", "title", "status", "priority"}
		}
		hasRepoCol := false
		for _, rawCol := range cols {
			if canonical, ok := recipe.CanonicalViewColumn(strings.TrimSpace(rawCol)); ok && canonical == "repo" {
				hasRepoCol = true
				break
			}
		}
		parts := make([]string, 0, len(cols)+2)
		if m.workspaceMode && !hasRepoCol {
			parts = append(parts, "REPO")
		}
		for _, rawCol := range cols {
			trimmed := strings.TrimSpace(rawCol)
			if trimmed == "" {
				continue
			}
			if canonical, ok := recipe.CanonicalViewColumn(trimmed); ok {
				trimmed = canonical
			}
			switch strings.ToLower(trimmed) {
			case "priority":
				parts = append(parts, "PRI")
			default:
				parts = append(parts, strings.ToUpper(trimmed))
			}
		}
		if hasMetrics {
			parts = append(parts, "METRICS")
		}
		return ansi.Truncate("  "+strings.Join(parts, " │ "), width, "")
	}

	var base string
	if split {
		if m.workspaceMode {
			base = "  REPO TYPE PRI STATUS      ID                 TITLE"
		} else {
			base = "  TYPE PRI STATUS      ID                     TITLE"
		}
	} else {
		if m.workspaceMode {
			base = "  REPO TYPE PRI STATUS      ID                               TITLE"
		} else {
			base = "  TYPE PRI STATUS      ID                                   TITLE"
		}
	}
	if hasMetrics {
		base += "   METRICS"
	}
	return ansi.Truncate(base, width, "")
}

func (m *Model) renderSplitView() string {
	t := m.theme

	var listStyle, detailStyle lipgloss.Style

	if m.focused == focusList {
		listStyle = FocusedPanelStyle
		detailStyle = PanelStyle
	} else {
		listStyle = PanelStyle
		detailStyle = FocusedPanelStyle
	}

	// m.list.Width() is the inner width (set in Update)
	listInnerWidth := m.list.Width()
	panelHeight := m.height - 1

	// Create header row for list.
	//
	// Clamp to a single line (Height/MaxHeight 1): the header string is ~51
	// columns wide, so on a narrow list pane (listInnerWidth < ~51) it would
	// otherwise wrap to a 2nd line. That wrap both misaligns the columns AND
	// shifts every list row down by a line, breaking the click->row mapping in
	// handleLeftClick (bv-164). Clamping keeps the chrome above the first row at
	// a constant height regardless of width; see listChromeLines().
	headerStyle := t.Renderer.NewStyle().
		Background(t.Primary).
		Foreground(lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#282A36"}).
		Bold(true).
		Width(listInnerWidth).
		Height(1).
		MaxHeight(1)

	header := headerStyle.Render(m.formatListHeader(listInnerWidth, true))

	// Page info for list
	totalItems := len(m.list.VisibleItems())
	currentIdx := m.listIndexInBounds()
	listHeight := m.list.Height()
	if listHeight == 0 {
		listHeight = panelHeight - 3 // fallback
	}
	if listHeight < 1 {
		listHeight = 1
	}
	currentPage := (currentIdx / listHeight) + 1
	totalPages := (totalItems + listHeight - 1) / listHeight
	if totalPages < 1 {
		totalPages = 1
	}
	startItem := 0
	endItem := 0
	if totalItems > 0 {
		startItem = (currentPage-1)*listHeight + 1
		endItem = startItem + listHeight - 1
		if endItem > totalItems {
			endItem = totalItems
		}
	}

	pageInfo := fmt.Sprintf("Page %d/%d (%d-%d of %d) ", currentPage, totalPages, startItem, endItem, totalItems)
	pageStyle := t.Renderer.NewStyle().
		Foreground(t.Secondary).
		Width(listInnerWidth).
		Align(lipgloss.Center)

	pageLine := pageStyle.Render(pageInfo)

	// Combine header + list + page indicator
	listContent := lipgloss.JoinVertical(lipgloss.Left, header, m.listViewInBounds(), pageLine)

	// List Panel Width: Inner + 2 (Padding). Border adds another 2.
	// Use MaxHeight to ensure content doesn't overflow
	listView := listStyle.
		Width(listInnerWidth + 2).
		Height(panelHeight).
		MaxHeight(panelHeight).
		Render(listContent)

	// Detail Panel Width: Inner + 2 (Padding). Border adds another 2.
	detailView := detailStyle.
		Width(m.viewport.Width + 2).
		Height(panelHeight).
		MaxHeight(panelHeight).
		Render(m.viewport.View())

	return lipgloss.JoinHorizontal(lipgloss.Top, listView, detailView)
}

func (m *Model) renderTreePane(width, height int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	if m.list.FilterState() == list.Filtering && height >= 2 {
		searchBar := m.list.FilterInput.View()
		if ansi.StringWidth(searchBar) > width {
			searchBar = ansi.Truncate(searchBar, width, "")
		}
		m.tree.SetSize(width, height-1)
		return lipgloss.JoinVertical(lipgloss.Left, searchBar, m.tree.View())
	}
	m.tree.SetSize(width, height)
	return m.tree.View()
}

func (m *Model) renderTreeSplitView(bodyWidth, bodyHeight int) string {
	var treeStyle, detailStyle lipgloss.Style
	if m.focused == focusTree {
		treeStyle = FocusedPanelStyle
		detailStyle = PanelStyle
	} else {
		treeStyle = PanelStyle
		detailStyle = FocusedPanelStyle
	}

	availWidth := bodyWidth - 8
	if availWidth < 10 {
		availWidth = 10
	}
	treeInnerWidth := int(float64(availWidth) * m.splitPaneRatio)
	detailInnerWidth := availWidth - treeInnerWidth
	if treeInnerWidth < 4 {
		treeInnerWidth = 4
	}
	if detailInnerWidth < 4 {
		detailInnerWidth = 4
	}
	panelHeight := bodyHeight
	if panelHeight < 4 {
		panelHeight = 4
	}
	treeInnerHeight := max(panelHeight-2, 1)

	treeContent := m.renderTreePane(treeInnerWidth, treeInnerHeight)
	treePanel := treeStyle.
		Width(treeInnerWidth + 2).
		Height(panelHeight).
		MaxHeight(panelHeight).
		Render(treeContent)

	detailPanel := detailStyle.
		Width(detailInnerWidth + 2).
		Height(panelHeight).
		MaxHeight(panelHeight).
		Render(m.viewport.View())

	return lipgloss.JoinHorizontal(lipgloss.Top, treePanel, detailPanel)
}

func (m *Model) maxHelpScroll() int {
	bodyLines, availLines := m.buildHelpBodyLines()
	return max(len(bodyLines)-availLines, 0)
}

func (m *Model) buildHelpBodyLines() (bodyLines []string, availLines int) {
	t := m.theme
	effWidth := m.width
	if effWidth <= 0 {
		effWidth = 80
	}
	effHeight := m.height
	if effHeight <= 0 {
		effHeight = 24
	}

	// Determine layout based on terminal width
	// 3 columns for wide (≥120), 2 columns for medium (≥80), 1 column for narrow
	numCols := 3
	if effWidth < 120 {
		numCols = 2
	}
	if effWidth < 80 {
		numCols = 1
	}

	// Calculate column width (accounting for gaps, panel borders, and outer padding)
	totalPadding := 8 // outer border (2) + outer padding (4) + panel border (2)
	if effWidth <= 64 {
		totalPadding = 6 // outer border (2) + narrow outer padding (2) + panel border (2)
	}
	gapWidth := 2 // gap between columns
	availableWidth := effWidth - totalPadding - (gapWidth * (numCols - 1))
	colWidth := availableWidth / numCols
	if colWidth < 28 {
		colWidth = 28
	}

	// Define color palette (Dracula-inspired gradient)
	colors := []lipgloss.AdaptiveColor{
		{Light: "#7D56F4", Dark: "#BD93F9"}, // Purple
		{Light: "#FF79C6", Dark: "#FF79C6"}, // Pink
		{Light: "#8BE9FD", Dark: "#8BE9FD"}, // Cyan
		{Light: "#50FA7B", Dark: "#50FA7B"}, // Green
		{Light: "#FFB86C", Dark: "#FFB86C"}, // Orange
		{Light: "#F1FA8C", Dark: "#F1FA8C"}, // Yellow
	}

	// Helper to render a section panel
	renderPanel := func(title string, icon string, colorIdx int, shortcuts []struct{ key, desc string }) string {
		color := colors[colorIdx%len(colors)]

		headerStyle := t.Renderer.NewStyle().
			Foreground(color).
			Bold(true).
			BorderStyle(lipgloss.Border{Bottom: "─"}).
			BorderBottom(true).
			BorderForeground(color).
			Width(max(colWidth-4, 12)).
			Padding(0, 1)

		keyStyle := t.Renderer.NewStyle().
			Foreground(color).
			Bold(true).
			Width(10)

		descStyle := t.Renderer.NewStyle().
			Foreground(t.Base.GetForeground()).
			Width(max(colWidth-16, 10))

		var content strings.Builder
		content.WriteString(headerStyle.Render(icon + " " + title))
		content.WriteString("\n")

		for _, s := range shortcuts {
			content.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, keyStyle.Render(s.key), descStyle.Render(s.desc)))
			content.WriteString("\n")
		}

		panelStyle := t.Renderer.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(color).
			Padding(0, 1).
			Width(colWidth)

		return panelStyle.Render(content.String())
	}

	// Build panels dynamically from GetKeyBindingDocs() so every view and
	// registered keybinding stays synchronized with pkg/ui/keybindings.go.
	type shortcutRow struct{ key, desc string }
	type categoryMeta struct {
		title    string
		icon     string
		colorIdx int
	}
	categoryOrder := []string{
		"Navigation", "Views", "Filters", "Actions", "Split View",
		"Board", "Graph", "Tree", "Actionable", "Insights",
		"History", "Flow", "Label", "Attention", "Velocity", "Sprint",
	}
	categoryMetaMap := map[string]categoryMeta{
		"Navigation": {title: "Navigation", icon: "🧭", colorIdx: 0},
		"Views":      {title: "Views", icon: "👁", colorIdx: 1},
		"Filters":    {title: "Filters & Sort", icon: "🔍", colorIdx: 3},
		"Actions":    {title: "Actions", icon: "⚡", colorIdx: 2},
		"Split View": {title: "Split View", icon: "◫", colorIdx: 4},
		"Board":      {title: "Board View", icon: "📋", colorIdx: 5},
		"Graph":      {title: "Graph View", icon: "📊", colorIdx: 4},
		"Tree":       {title: "Tree View", icon: "🌳", colorIdx: 3},
		"Actionable": {title: "Actionable", icon: "🚀", colorIdx: 1},
		"Insights":   {title: "Insights", icon: "💡", colorIdx: 5},
		"History":    {title: "History", icon: "📜", colorIdx: 0},
		"Flow":       {title: "Flow Matrix", icon: "🔀", colorIdx: 2},
		"Label":      {title: "Label Dashboard", icon: "🏷", colorIdx: 3},
		"Attention":  {title: "Attention View", icon: "🎯", colorIdx: 1},
		"Velocity":   {title: "Velocity View", icon: "📈", colorIdx: 4},
		"Sprint":     {title: "Sprint View", icon: "📅", colorIdx: 5},
	}

	grouped := make(map[string][]shortcutRow)
	seenInCat := make(map[string]map[string]bool)
	var extraCategories []string
	knownCat := make(map[string]bool, len(categoryOrder))
	for _, cat := range categoryOrder {
		knownCat[cat] = true
	}
	for _, doc := range GetKeyBindingDocs() {
		cat := doc.Category
		if cat == "" {
			cat = "Actions"
		}
		if !knownCat[cat] {
			knownCat[cat] = true
			extraCategories = append(extraCategories, cat)
		}
		if seenInCat[cat] == nil {
			seenInCat[cat] = make(map[string]bool)
		}
		dedupeKey := doc.Key + "\x00" + doc.Desc
		if seenInCat[cat][dedupeKey] {
			continue
		}
		seenInCat[cat][dedupeKey] = true
		grouped[cat] = append(grouped[cat], shortcutRow{key: doc.Key, desc: doc.Desc})
	}
	sort.Strings(extraCategories)
	allCategories := append(categoryOrder, extraCategories...)

	statusSection := []struct{ key, desc string }{
		{"◌ metrics", "Phase 2 metrics computing"},
		{"⚠ age", "Snapshot getting stale"},
		{"⚠ STALE", "Snapshot is stale"},
		{"✗ bg", "Background worker errors"},
		{"↻ recov", "Worker self-healed"},
		{"⚠ dead", "Worker unresponsive"},
		{"polling", "Live reload uses polling"},
	}

	var panels []string
	for idx, cat := range allCategories {
		rows := grouped[cat]
		if len(rows) == 0 {
			continue
		}
		// Compact consecutive synonym bindings within the same category (e.g., b/m
		// sharing the same description, or Tree's o/X/Z expand/collapse trio).
		var compact []struct{ key, desc string }
		for i := 0; i < len(rows); i++ {
			if cat == "Tree" && i+2 < len(rows) && rows[i].key == "o" && rows[i+1].key == "X" && rows[i+2].key == "Z" {
				compact = append(compact, struct{ key, desc string }{key: "o/X/Z", desc: "Expand/collapse all"})
				i += 2
				continue
			}
			if len(compact) > 0 && compact[len(compact)-1].desc == rows[i].desc && len(compact[len(compact)-1].key)+1+len(rows[i].key) <= 10 {
				compact[len(compact)-1].key += "/" + rows[i].key
				continue
			}
			compact = append(compact, struct{ key, desc string }{key: rows[i].key, desc: rows[i].desc})
		}
		meta, ok := categoryMetaMap[cat]
		if !ok {
			meta = categoryMeta{title: cat, icon: "•", colorIdx: idx}
		}
		panels = append(panels, renderPanel(meta.title, meta.icon, meta.colorIdx, compact))
	}
	panels = append(panels, renderPanel("Status", "🩺", 2, statusSection))

	// Arrange panels into columns
	var columns []string
	panelsPerCol := (len(panels) + numCols - 1) / numCols

	for col := 0; col < numCols; col++ {
		start := col * panelsPerCol
		end := start + panelsPerCol
		if end > len(panels) {
			end = len(panels)
		}
		if start >= len(panels) {
			break
		}

		colPanels := panels[start:end]
		columns = append(columns, lipgloss.JoinVertical(lipgloss.Left, colPanels...))
	}

	// Join columns horizontally
	body := lipgloss.JoinHorizontal(lipgloss.Top, columns...)
	bodyLines = strings.Split(body, "\n")

	viewportHeight := max(effHeight-1, 1)
	vertPad := 1
	if viewportHeight <= 14 {
		vertPad = 0
	}
	// Outer container chrome: border (2) + vertical padding (2*vertPad) + title bar (1) + spacer (1).
	outerChrome := 4 + 2*vertPad
	availNoIndicator := max(viewportHeight-outerChrome, 1)
	if len(bodyLines) > availNoIndicator {
		// Reserve 1 extra line for the scroll indicator footer inside the modal.
		availLines = max(viewportHeight-outerChrome-1, 1)
	} else {
		availLines = availNoIndicator
	}
	return bodyLines, availLines
}

func (m *Model) renderHelpOverlay() string {
	t := m.theme
	bodyLines, availLines := m.buildHelpBodyLines()
	maxScroll := max(len(bodyLines)-availLines, 0)
	if m.helpScroll > maxScroll {
		m.helpScroll = maxScroll
	}
	if m.helpScroll < 0 {
		m.helpScroll = 0
	}

	placeWidth := m.width
	if placeWidth <= 0 {
		placeWidth = 80
	}
	placeHeight := m.height - 1
	if placeHeight <= 0 {
		placeHeight = 23
	}

	vertPad := 1
	if placeHeight <= 14 {
		vertPad = 0
	}
	horizPad := 2
	if placeWidth <= 64 {
		horizPad = 1
	}
	maxInnerW := max(placeWidth-2-2*horizPad, 20)

	// Title bar (compact/clamped on narrow terminals so it never wraps or breaks box borders)
	titleStyle := t.Renderer.NewStyle().
		Foreground(t.Primary).
		Bold(true).
		Padding(0, 2)

	subtitleStyle := t.Renderer.NewStyle().
		Foreground(t.Secondary).
		Italic(true)

	title := titleStyle.Render("⌨️  Keyboard Shortcuts")
	subtitle := subtitleStyle.Render("Space: Tutorial │ ? or Esc to close")
	titleBar := lipgloss.JoinHorizontal(lipgloss.Center, title, "  ", subtitle)
	if lipgloss.Width(titleBar) > maxInnerW {
		compactTitle := t.Renderer.NewStyle().Foreground(t.Primary).Bold(true).Render("⌨️ Shortcuts")
		compactSub := subtitleStyle.Render("Space: Tutorial │ ?: Close")
		titleBar = lipgloss.JoinHorizontal(lipgloss.Center, compactTitle, " │ ", compactSub)
		if lipgloss.Width(titleBar) > maxInnerW {
			titleBar = ansi.Truncate(titleBar, maxInnerW, "…")
		}
	}

	visibleLines := bodyLines
	scrollIndicator := ""
	if len(bodyLines) > availLines {
		end := min(m.helpScroll+availLines, len(bodyLines))
		visibleLines = bodyLines[m.helpScroll:end]
		scrollIndicator = subtitleStyle.Render(
			fmt.Sprintf("↑/↓ j/k scroll • lines %d-%d of %d", m.helpScroll+1, end, len(bodyLines)),
		)
		if lipgloss.Width(scrollIndicator) > maxInnerW {
			scrollIndicator = ansi.Truncate(scrollIndicator, maxInnerW, "…")
		}
	}
	body := strings.Join(visibleLines, "\n")

	// Combine title, sliced body, and optional scroll indicator
	var content string
	if scrollIndicator != "" {
		content = lipgloss.JoinVertical(lipgloss.Center, titleBar, "", body, scrollIndicator)
	} else {
		content = lipgloss.JoinVertical(lipgloss.Center, titleBar, "", body)
	}

	// Outer container
	containerStyle := t.Renderer.NewStyle().
		Border(lipgloss.DoubleBorder()).
		BorderForeground(t.Primary).
		Padding(vertPad, horizPad)

	helpBox := containerStyle.Render(content)

	// Center in viewport
	return lipgloss.Place(
		placeWidth,
		placeHeight,
		lipgloss.Center,
		lipgloss.Center,
		helpBox,
	)
}

// renderClampedModal windows modal body lines to fit short/narrow terminals
// (such as 60x14) while always preserving the styled footer line inside the box.
func (m *Model) renderClampedModal(boxStyle lipgloss.Style, body, footer string) string {
	placeWidth := max(m.width, 1)
	placeHeight := max(m.height-1, 1)

	vertPad := 1
	horizPad := 2
	if placeHeight <= 14 {
		vertPad = 0
	}
	if placeWidth <= 64 {
		horizPad = 1
	}
	boxStyle = boxStyle.Padding(vertPad, horizPad)

	// Box chrome: border (2) + vertical padding (2*vertPad)
	maxInnerHeight := max(placeHeight-2-(2*vertPad), 2)
	maxInnerWidth := max(placeWidth-2-(2*horizPad), 16)

	rawLines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	clampedBody := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		clampedBody = append(clampedBody, ansi.Truncate(line, maxInnerWidth, "…"))
	}
	footerLine := ansi.Truncate(footer, maxInnerWidth, "…")

	// Reserve lines for footer (plus spacer when height allows).
	var finalLines []string
	if maxInnerHeight <= 2 {
		if len(clampedBody) > 0 {
			finalLines = append(finalLines, clampedBody[0])
		}
		finalLines = append(finalLines, footerLine)
	} else {
		bodyBudget := maxInnerHeight - 2 // spacer + footer
		if len(clampedBody) > bodyBudget {
			if bodyBudget >= 2 {
				finalLines = append(finalLines, clampedBody[:bodyBudget-1]...)
				finalLines = append(finalLines, m.theme.Renderer.NewStyle().Foreground(m.theme.Muted).Italic(true).Render("… (truncated)"))
			} else {
				finalLines = append(finalLines, clampedBody[:bodyBudget]...)
			}
		} else {
			finalLines = append(finalLines, clampedBody...)
		}
		finalLines = append(finalLines, "", footerLine)
	}

	content := boxStyle.Render(strings.Join(finalLines, "\n"))
	return lipgloss.Place(
		placeWidth,
		placeHeight,
		lipgloss.Center,
		lipgloss.Center,
		content,
	)
}

func (m *Model) renderLabelHealthDetail(lh analysis.LabelHealth) string {
	t := m.theme
	innerWidth := m.width - 10
	if innerWidth < 20 {
		innerWidth = 20
	}
	if innerWidth > 68 {
		innerWidth = 68
	}

	// 1. Define styles first so closures can capture them
	boxStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Primary).
		Padding(1, 2)

	labelStyle := t.Renderer.NewStyle().Foreground(t.Secondary).Bold(true)
	valStyle := t.Renderer.NewStyle().Foreground(t.Base.GetForeground())

	// 2. Define helper functions
	bar := func(score int) string {
		lvl := analysis.HealthLevelFromScore(score)
		fill := innerWidth * score / 100
		if fill < 0 {
			fill = 0
		}
		if fill > innerWidth {
			fill = innerWidth
		}
		filled := strings.Repeat("█", fill)
		blank := strings.Repeat("░", innerWidth-fill)
		style := t.Base
		switch lvl {
		case analysis.HealthLevelHealthy:
			style = style.Foreground(t.Open)
		case analysis.HealthLevelWarning:
			style = style.Foreground(t.Feature)
		default:
			style = style.Foreground(t.Blocked)
		}
		return style.Render(filled + blank)
	}

	flowList := func(title string, items []labelCount, arrow string) string {
		if len(items) == 0 {
			return ""
		}
		var b strings.Builder
		b.WriteString(labelStyle.Render(title))
		b.WriteString("\n")
		limit := len(items)
		if limit > 6 {
			limit = 6
		}
		for i := 0; i < limit; i++ {
			lc := items[i]
			line := fmt.Sprintf("  %s %-16s %3d", arrow, lc.Label, lc.Count)
			b.WriteString(valStyle.Render(line))
			b.WriteString("\n")
		}
		if len(items) > limit {
			b.WriteString(valStyle.Render(fmt.Sprintf("  … +%d more", len(items)-limit)))
			b.WriteString("\n")
		}
		return b.String()
	}

	// 3. Build content
	var sb strings.Builder
	sb.WriteString(t.Renderer.NewStyle().Foreground(t.Primary).Bold(true).MarginBottom(1).
		Render(fmt.Sprintf("Label Health: %s", lh.Label)))
	sb.WriteString("\n")

	sb.WriteString(labelStyle.Render("Overall: "))
	sb.WriteString(valStyle.Render(fmt.Sprintf("%d/100 (%s)", lh.Health, lh.HealthLevel)))
	sb.WriteString("\n")
	sb.WriteString(bar(lh.Health))
	sb.WriteString("\n\n")

	sb.WriteString(labelStyle.Render("Issues: "))
	sb.WriteString(valStyle.Render(fmt.Sprintf("%d total (%d open, %d blocked, %d closed)", lh.IssueCount, lh.OpenCount, lh.Blocked, lh.ClosedCount)))
	sb.WriteString("\n\n")

	sb.WriteString(labelStyle.Render("Velocity: "))
	sb.WriteString(valStyle.Render(fmt.Sprintf("%d/100 (7d=%d, 30d=%d, avg_close=%.1fd, trend=%s %.1f%%)", lh.Velocity.VelocityScore, lh.Velocity.ClosedLast7Days, lh.Velocity.ClosedLast30Days, lh.Velocity.AvgDaysToClose, lh.Velocity.TrendDirection, lh.Velocity.TrendPercent)))
	sb.WriteString("\n")
	sb.WriteString(bar(lh.Velocity.VelocityScore))
	if m.labelHealthDetailSparkline != "" || (m.labelHealthDetailAttention != nil && m.labelHealthDetailAttention.Rank > 0) {
		sb.WriteString("\n")
		var parts []string
		if m.labelHealthDetailSparkline != "" {
			trendText := m.labelHealthDetailSparkline
			if m.labelHealthDetailTrendSym != "" {
				trendText += " " + m.labelHealthDetailTrendSym
			}
			parts = append(parts, labelStyle.Render("4w Trend: ")+valStyle.Render(trendText))
		}
		if attn := m.labelHealthDetailAttention; attn != nil && attn.Rank > 0 {
			parts = append(parts, labelStyle.Render("Attention: ")+valStyle.Render(fmt.Sprintf("#%d (%.2f, norm %.2f)", attn.Rank, attn.AttentionScore, attn.NormalizedScore)))
		}
		sb.WriteString(strings.Join(parts, valStyle.Render("  •  ")))
	}
	sb.WriteString("\n\n")

	sb.WriteString(labelStyle.Render("Freshness: "))
	oldest := "n/a"
	if !lh.Freshness.OldestOpenIssue.IsZero() {
		oldest = lh.Freshness.OldestOpenIssue.Format("2006-01-02")
	}
	mostRecent := "n/a"
	if !lh.Freshness.MostRecentUpdate.IsZero() {
		mostRecent = lh.Freshness.MostRecentUpdate.Format("2006-01-02")
	}
	sb.WriteString(valStyle.Render(fmt.Sprintf("%d/100 (stale=%d, oldest_open=%s, most_recent=%s)", lh.Freshness.FreshnessScore, lh.Freshness.StaleCount, oldest, mostRecent)))
	sb.WriteString("\n")
	sb.WriteString(bar(lh.Freshness.FreshnessScore))
	sb.WriteString("\n\n")

	sb.WriteString(labelStyle.Render("Flow: "))
	sb.WriteString(valStyle.Render(fmt.Sprintf("%d/100 (in=%d from %v, out=%d to %v, external blocked=%d blocking=%d)", lh.Flow.FlowScore, lh.Flow.IncomingDeps, lh.Flow.IncomingLabels, lh.Flow.OutgoingDeps, lh.Flow.OutgoingLabels, lh.Flow.BlockedByExternal, lh.Flow.BlockingExternal)))
	sb.WriteString("\n")
	sb.WriteString(bar(lh.Flow.FlowScore))
	sb.WriteString("\n\n")

	// Blockage Cascade Tree (when this label has blocked work cascading downstream)
	if cascade := m.labelHealthDetailCascade; cascade != nil && (cascade.TotalImpact > 0 || len(cascade.CascadeLevels) > 0) {
		treeStr := strings.TrimSpace(cascade.FormatCascadeTree())
		if treeStr != "" {
			sb.WriteString(labelStyle.Render("Blockage Cascade:"))
			sb.WriteString("\n")
			treeLines := strings.Split(treeStr, "\n")
			maxCascadeLines := 8
			if m.height <= 32 {
				maxCascadeLines = 4
			}
			for idx, ln := range treeLines {
				if idx >= maxCascadeLines {
					sb.WriteString(valStyle.Render(fmt.Sprintf("  … (+%d more lines)", len(treeLines)-maxCascadeLines)))
					sb.WriteString("\n")
					break
				}
				sb.WriteString(valStyle.Render(ansi.Truncate(ln, innerWidth, "…")))
				sb.WriteString("\n")
			}
			sb.WriteString("\n")
		}
	}
	if len(m.labelHealthDetailTopUnblocks) > 0 {
		limit := min(3, len(m.labelHealthDetailTopUnblocks))
		parts := make([]string, 0, limit)
		for i := 0; i < limit; i++ {
			ub := m.labelHealthDetailTopUnblocks[i]
			parts = append(parts, fmt.Sprintf("%s (+%d)", ub.IssueID, ub.UnblocksCount))
		}
		sb.WriteString(labelStyle.Render("Unblock first: "))
		sb.WriteString(valStyle.Render(ansi.Truncate(strings.Join(parts, ", "), max(10, innerWidth-15), "…")))
		sb.WriteString("\n\n")
	}
	if len(m.labelHealthDetailCooccurrence) > 0 {
		limit := min(5, len(m.labelHealthDetailCooccurrence))
		parts := make([]string, 0, limit)
		for i := 0; i < limit; i++ {
			co := m.labelHealthDetailCooccurrence[i]
			parts = append(parts, fmt.Sprintf("%s (%d)", co.Label, co.Count))
		}
		sb.WriteString(labelStyle.Render("Co-occurs with: "))
		sb.WriteString(valStyle.Render(ansi.Truncate(strings.Join(parts, ", "), max(10, innerWidth-16), "…")))
		sb.WriteString("\n\n")
	}

	// Cross-Label Flow Table (incoming/outgoing dependencies)
	if len(m.labelHealthDetailFlow.Incoming) > 0 || len(m.labelHealthDetailFlow.Outgoing) > 0 {
		sb.WriteString(labelStyle.Render("Cross-label deps:"))
		sb.WriteString("\n")
		if m.height <= 36 {
			formatInlineFlow := func(prefix, arrow string, items []labelCount) string {
				if len(items) == 0 {
					return ""
				}
				limit := min(4, len(items))
				parts := make([]string, 0, limit+1)
				for i := 0; i < limit; i++ {
					parts = append(parts, fmt.Sprintf("%s %s (%d)", arrow, items[i].Label, items[i].Count))
				}
				if len(items) > limit {
					parts = append(parts, fmt.Sprintf("+%d more", len(items)-limit))
				}
				return labelStyle.Render("  "+prefix+": ") + valStyle.Render(ansi.Truncate(strings.Join(parts, ", "), max(10, innerWidth-len(prefix)-4), "…")) + "\n"
			}
			sb.WriteString(formatInlineFlow("In", "←", m.labelHealthDetailFlow.Incoming))
			sb.WriteString(formatInlineFlow("Out", "→", m.labelHealthDetailFlow.Outgoing))
			sb.WriteString("\n")
		} else {
			if in := flowList("  Incoming", m.labelHealthDetailFlow.Incoming, "←"); in != "" {
				sb.WriteString(in)
				sb.WriteString("\n")
			}
			if out := flowList("  Outgoing", m.labelHealthDetailFlow.Outgoing, "→"); out != "" {
				sb.WriteString(out)
				sb.WriteString("\n")
			}
		}
	}

	footer := t.Renderer.NewStyle().Foreground(t.Secondary).Italic(true).Render("Press Esc to close")
	return m.renderClampedModal(boxStyle, sb.String(), footer)
}

// renderLabelDrilldown shows a compact drilldown for the selected label
func (m *Model) renderLabelDrilldown() string {
	t := m.theme

	boxStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Primary).
		Padding(1, 2).
		Align(lipgloss.Left)

	titleStyle := t.Renderer.NewStyle().
		Foreground(t.Primary).
		Bold(true)

	labelStyle := t.Renderer.NewStyle().
		Foreground(t.Base.GetForeground()).
		Bold(true)

	valStyle := t.Renderer.NewStyle().
		Foreground(t.Base.GetForeground())

	// Locate cached health for this label (if available)
	var lh *analysis.LabelHealth
	for i := range m.labelHealthCache.Labels {
		if m.labelHealthCache.Labels[i].Label == m.labelDrilldownLabel {
			lh = &m.labelHealthCache.Labels[i]
			break
		}
	}

	issues := m.labelDrilldownIssues
	total := len(issues)
	open, blocked, inProgress, closed := 0, 0, 0, 0
	for _, is := range issues {
		if isClosedLikeStatus(is.Status) {
			closed++
			continue
		}
		switch is.Status {
		case model.StatusBlocked:
			blocked++
		case model.StatusInProgress:
			inProgress++
		default:
			open++
		}
	}

	// Top issues by PageRank (fallback to ID sort)
	type scored struct {
		issue model.Issue
		score float64
	}
	var scoredIssues []scored
	for _, is := range issues {
		scoredIssues = append(scoredIssues, scored{issue: is, score: m.analysis.GetPageRankScore(is.ID)})
	}
	sort.Slice(scoredIssues, func(i, j int) bool {
		if scoredIssues[i].score == scoredIssues[j].score {
			return scoredIssues[i].issue.ID < scoredIssues[j].issue.ID
		}
		return scoredIssues[i].score > scoredIssues[j].score
	})
	maxRows := m.height - 12
	if maxRows < 3 {
		maxRows = 3
	}
	if len(scoredIssues) > maxRows {
		scoredIssues = scoredIssues[:maxRows]
	}

	bar := func(score int) string {
		width := 20
		fill := int(float64(width) * float64(score) / 100.0)
		if fill < 0 {
			fill = 0
		}
		if fill > width {
			fill = width
		}
		filled := strings.Repeat("█", fill)
		blank := strings.Repeat("░", width-fill)
		style := t.Base
		if lh != nil {
			switch lh.HealthLevel {
			case analysis.HealthLevelHealthy:
				style = style.Foreground(t.Open)
			case analysis.HealthLevelWarning:
				style = style.Foreground(t.Feature)
			default:
				style = style.Foreground(t.Blocked)
			}
		}
		return style.Render(filled + blank)
	}

	var sb strings.Builder
	sb.WriteString(titleStyle.Render(fmt.Sprintf("Label Drilldown: %s", m.labelDrilldownLabel)))
	sb.WriteString("\n\n")

	if lh != nil {
		sb.WriteString(labelStyle.Render("Health: "))
		sb.WriteString(valStyle.Render(fmt.Sprintf("%d/100 (%s)", lh.Health, lh.HealthLevel)))
		sb.WriteString("\n")
		sb.WriteString(bar(lh.Health))
		sb.WriteString("\n\n")
	}

	sb.WriteString(labelStyle.Render("Issues: "))
	sb.WriteString(valStyle.Render(fmt.Sprintf("%d total (open %d, blocked %d, in-progress %d, closed %d)", total, open, blocked, inProgress, closed)))
	sb.WriteString("\n\n")

	if len(scoredIssues) > 0 {
		sb.WriteString(labelStyle.Render("Top issues by PageRank:"))
		sb.WriteString("\n")
		for _, si := range scoredIssues {
			line := fmt.Sprintf("  %s  %-10s  PR=%.3f  %s", getStatusIcon(si.issue.Status), si.issue.ID, si.score, si.issue.Title)
			sb.WriteString(valStyle.Render(line))
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}

	// Cross-label flows summary
	flow := m.getCrossFlowsForLabel(m.labelDrilldownLabel)
	if len(flow.Incoming) > 0 || len(flow.Outgoing) > 0 {
		sb.WriteString(labelStyle.Render("Cross-label deps:"))
		sb.WriteString("\n")
		renderFlowList := func(title string, items []labelCount, arrow string) {
			if len(items) == 0 {
				return
			}
			sb.WriteString(valStyle.Render(title))
			sb.WriteString("\n")
			limit := len(items)
			if limit > 5 {
				limit = 5
			}
			for i := 0; i < limit; i++ {
				lc := items[i]
				line := fmt.Sprintf("  %s %-14s %3d", arrow, lc.Label, lc.Count)
				sb.WriteString(valStyle.Render(line))
				sb.WriteString("\n")
			}
			if len(items) > limit {
				sb.WriteString(valStyle.Render(fmt.Sprintf("  … +%d more", len(items)-limit)))
				sb.WriteString("\n")
			}
		}
		renderFlowList("  Incoming", flow.Incoming, "←")
		renderFlowList("  Outgoing", flow.Outgoing, "→")
		sb.WriteString("\n")
	}

	footer := t.Renderer.NewStyle().Foreground(t.Secondary).Italic(true).Render("Press Esc to close • g for graph analysis")
	return m.renderClampedModal(boxStyle, sb.String(), footer)
}

// renderLabelGraphAnalysis shows label-specific graph metrics (bv-109)
func (m *Model) renderLabelGraphAnalysis() string {
	t := m.theme
	r := m.labelGraphAnalysisResult

	boxStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Primary).
		Padding(1, 2).
		Align(lipgloss.Left)

	titleStyle := t.Renderer.NewStyle().
		Foreground(t.Primary).
		Bold(true)

	labelStyle := t.Renderer.NewStyle().
		Foreground(t.Base.GetForeground()).
		Bold(true)

	valStyle := t.Renderer.NewStyle().
		Foreground(t.Base.GetForeground())

	subtextStyle := t.Renderer.NewStyle().
		Foreground(t.Subtext).
		Italic(true)

	var sb strings.Builder
	sb.WriteString(titleStyle.Render(fmt.Sprintf("Graph Analysis: %s", r.Label)))
	sb.WriteString("\n")
	sb.WriteString(subtextStyle.Render("PageRank & Critical Path computed on label subgraph"))
	sb.WriteString("\n\n")

	// Subgraph stats
	sb.WriteString(labelStyle.Render("Subgraph: "))
	sb.WriteString(valStyle.Render(fmt.Sprintf("%d issues (%d core, %d dependencies), %d edges",
		r.Subgraph.IssueCount, r.Subgraph.CoreCount,
		r.Subgraph.IssueCount-r.Subgraph.CoreCount, r.Subgraph.EdgeCount)))
	sb.WriteString("\n\n")

	// Critical Path section
	sb.WriteString(labelStyle.Render("🛤️  Critical Path"))
	if r.CriticalPath.HasCycle {
		sb.WriteString(valStyle.Render(" ⚠️  (cycle detected - path unreliable)"))
	}
	sb.WriteString("\n")
	if r.CriticalPath.PathLength == 0 {
		sb.WriteString(subtextStyle.Render("  No dependency chains found"))
	} else {
		sb.WriteString(valStyle.Render(fmt.Sprintf("  Length: %d issues (max height: %d)",
			r.CriticalPath.PathLength, r.CriticalPath.MaxHeight)))
		sb.WriteString("\n")

		// Show the path with titles
		maxRows := m.height - 20
		if maxRows < 3 {
			maxRows = 3
		}
		showCount := len(r.CriticalPath.Path)
		if showCount > maxRows {
			showCount = maxRows
		}

		for i := 0; i < showCount; i++ {
			issueID := r.CriticalPath.Path[i]
			title := r.CriticalPath.PathTitles[i]
			if title == "" {
				title = "(no title)"
			}
			arrow := "  →"
			if i == 0 {
				arrow = "  ●" // root
			}
			if i == len(r.CriticalPath.Path)-1 {
				arrow = "  ◆" // leaf
			}

			// Truncate title if needed
			maxTitleLen := m.width/2 - 20
			if maxTitleLen < 20 {
				maxTitleLen = 20
			}
			title = truncateRunesHelper(title, maxTitleLen, "…")

			height := r.CriticalPath.AllHeights[issueID]
			line := fmt.Sprintf("%s %-12s [h=%d] %s", arrow, issueID, height, title)
			sb.WriteString(valStyle.Render(line))
			sb.WriteString("\n")
		}
		if len(r.CriticalPath.Path) > showCount {
			sb.WriteString(subtextStyle.Render(fmt.Sprintf("  … +%d more in path", len(r.CriticalPath.Path)-showCount)))
			sb.WriteString("\n")
		}
	}
	sb.WriteString("\n")

	// PageRank section
	sb.WriteString(labelStyle.Render("📊 PageRank (Top Issues)"))
	sb.WriteString("\n")
	if len(r.PageRank.TopIssues) == 0 {
		sb.WriteString(subtextStyle.Render("  No issues to rank"))
	} else {
		maxPRRows := 8
		showPRCount := len(r.PageRank.TopIssues)
		if showPRCount > maxPRRows {
			showPRCount = maxPRRows
		}

		for i := 0; i < showPRCount; i++ {
			item := r.PageRank.TopIssues[i]
			title := ""
			statusIcon := "○"
			if iss, ok := r.Subgraph.IssueMap[item.ID]; ok {
				title = iss.Title
				statusIcon = getStatusIcon(iss.Status)
			}
			if title == "" {
				title = "(no title)"
			}

			// Truncate title if needed
			maxTitleLen := m.width/2 - 30
			if maxTitleLen < 15 {
				maxTitleLen = 15
			}
			title = truncateRunesHelper(title, maxTitleLen, "…")

			normalized := r.PageRank.Normalized[item.ID]
			line := fmt.Sprintf("  %s %-12s PR=%.4f (%.0f%%) %s",
				statusIcon, item.ID, item.Score, normalized*100, title)
			sb.WriteString(valStyle.Render(line))
			sb.WriteString("\n")
		}
		if len(r.PageRank.TopIssues) > showPRCount {
			sb.WriteString(subtextStyle.Render(fmt.Sprintf("  … +%d more ranked", len(r.PageRank.TopIssues)-showPRCount)))
			sb.WriteString("\n")
		}
	}

	footer := t.Renderer.NewStyle().Foreground(t.Secondary).Italic(true).Render("Press Esc/q/g to close")
	return m.renderClampedModal(boxStyle, sb.String(), footer)
}

func (m *Model) renderFooter() string {
	// ══════════════════════════════════════════════════════════════════════════
	// POLISHED FOOTER - Stripe-level status bar with visual hierarchy
	// ══════════════════════════════════════════════════════════════════════════

	// If there's a status message, show it prominently with polished styling
	statusMessage, statusError := m.statusMsg, m.statusIsError
	if statusMessage == "" && m.sourceStaleReason != "" {
		statusMessage, statusError = m.sourceStaleReason+"; Ctrl+R to retry", true
	}
	if statusMessage != "" {
		var msgStyle lipgloss.Style
		if statusError {
			msgStyle = lipgloss.NewStyle().
				Background(ColorPrioCriticalBg).
				Foreground(ColorPrioCritical).
				Bold(true).
				Padding(0, 2)
		} else {
			msgStyle = lipgloss.NewStyle().
				Background(ColorStatusOpenBg).
				Foreground(ColorSuccess).
				Bold(true).
				Padding(0, 2)
		}
		prefix := "✓ "
		if statusError {
			prefix = "✗ "
		}
		msgSection := msgStyle.Render(prefix + statusMessage)
		remaining := m.width - lipgloss.Width(msgSection)
		if remaining < 0 {
			remaining = 0
		}
		filler := lipgloss.NewStyle().Width(remaining).Render("")
		return ansi.Truncate(lipgloss.JoinHorizontal(lipgloss.Bottom, msgSection, filler), max(m.width, 1), "…")
	}

	// ─────────────────────────────────────────────────────────────────────────
	// FILTER BADGE - Current view/filter state + quick hint for label dashboard
	// ─────────────────────────────────────────────────────────────────────────
	var filterTxt string
	var filterIcon string
	if m.showVelocityComparison || m.focused == focusVelocityComparison {
		filterTxt = "VELOCITY: j/k select • enter filter • v/esc close"
		filterIcon = "📈"
	} else if m.focused == focusLabelDashboard {
		filterTxt = "LABELS: j/k nav • h detail • d drilldown • v velocity • enter filter"
		filterIcon = "🏷️"
	} else if m.showLabelGraphAnalysis && m.labelGraphAnalysisResult != nil {
		filterTxt = fmt.Sprintf("GRAPH %s: esc/q/g close", m.labelGraphAnalysisResult.Label)
		filterIcon = "📊"
	} else if m.showLabelDrilldown && m.labelDrilldownLabel != "" {
		filterTxt = fmt.Sprintf("LABEL %s: enter filter • g graph • esc/q/d close", m.labelDrilldownLabel)
		filterIcon = "🏷️"
	} else {
		switch m.currentFilter {
		case "all":
			filterTxt = "ALL"
			filterIcon = "📋"
		case "open":
			filterTxt = "OPEN"
			filterIcon = "📂"
		case "closed":
			filterTxt = "CLOSED"
			filterIcon = "✅"
		case "ready":
			filterTxt = "READY"
			filterIcon = "🚀"
		default:
			if strings.HasPrefix(m.currentFilter, "recipe:") {
				filterTxt = strings.ToUpper(m.currentFilter[7:])
				filterIcon = "📑"
			} else {
				filterTxt = m.currentFilter
				filterIcon = "🔍"
			}
		}
	}

	filterBadge := lipgloss.NewStyle().
		Background(ColorPrimary).
		Foreground(ColorText).
		Bold(true).
		Padding(0, 1).
		Render(fmt.Sprintf("%s %s", filterIcon, filterTxt))

	// Search mode badge when filtering
	searchBadge := ""
	if m.list.FilterState() != list.Unfiltered {
		mode := "fuzzy"
		if m.semanticSearchEnabled {
			backendSuffix := ""
			if !m.semanticSearchIdentity.IsZero() {
				backendSuffix = " [" + m.semanticSearchIdentity.Label() + "]"
			}
			if m.semanticQueryFailed {
				mode = "fuzzy (semantic error)"
			} else {
				mode = "semantic" + backendSuffix
				if m.semanticIndexBuilding {
					mode = "semantic (indexing)"
				}
				if m.semanticHybridEnabled {
					label := m.semanticHybridLabel()
					mode = fmt.Sprintf("hybrid/%s%s", label, backendSuffix)
					if m.semanticHybridBuilding {
						mode = fmt.Sprintf("hybrid/%s (metrics)", label)
					}
				}
			}
		}
		searchBadge = lipgloss.NewStyle().
			Background(ColorBgHighlight).
			Foreground(ColorSecondary).
			Padding(0, 1).
			Render(fmt.Sprintf("🔎 %s", mode))
	}

	// Sort badge - only show when not default (bv-3ita)
	sortBadge := ""
	if m.sortMode != SortDefault {
		sortBadge = lipgloss.NewStyle().
			Background(ColorBgHighlight).
			Foreground(ColorSecondary).
			Padding(0, 1).
			Render(fmt.Sprintf("↕ %s", m.sortMode.String()))
	}

	// labelHints are joined with " • " into labelHint. genericLabelHint marks
	// the default pair, the first thing dropped when the footer is too wide.
	labelHintStyle := lipgloss.NewStyle().
		Foreground(ColorFooterHint).
		Padding(0, 1)
	labelHints := []string{"l:labels", "h:history"}
	genericLabelHint := true

	// Board-specific hints (bv-yg39, bv-naov)
	if m.isBoardView {
		if m.board.IsSearchMode() {
			// Search mode active - show search hints
			matchInfo := ""
			if m.board.SearchMatchCount() > 0 {
				matchInfo = fmt.Sprintf(" [%d/%d]", m.board.SearchCursorPos(), m.board.SearchMatchCount())
			}
			labelHints = []string{fmt.Sprintf("/%s%s", m.board.SearchQuery(), matchInfo), "enter:done", "esc:cancel"}
			genericLabelHint = false
		} else if m.board.GetSearchQuery() != "" {
			matchInfo := " [0]"
			if m.board.SearchMatchCount() > 0 {
				matchInfo = fmt.Sprintf(" [%d/%d]", m.board.SearchCursorPos(), m.board.SearchMatchCount())
			}
			labelHints = []string{fmt.Sprintf("/%s%s", m.board.SearchQuery(), matchInfo), "n/N:match", "esc:clear"}
			genericLabelHint = false
		} else {
			// Normal board mode - show navigation hints with filter indicator (bv-naov)
			filterInfo := ""
			if m.currentFilter != "all" && m.currentFilter != "" {
				shown := m.board.TotalCount()
				total := len(m.issues)
				filterInfo = fmt.Sprintf("[%s:%d/%d] ", m.currentFilter, shown, total)
			}
			labelHints = []string{filterInfo + "1-4:col", "o/c/r:filter", "[:labels", "/:search", "?:help"}
			genericLabelHint = false
		}
	} else if m.focused == focusAttention {
		labelHints = []string{"j/k:move", "enter:drilldown", "1-9:filter", "]/esc:close"}
		genericLabelHint = false
	}
	labelHint := labelHintStyle.Render(strings.Join(labelHints, " • "))

	// ─────────────────────────────────────────────────────────────────────────
	// STATS SECTION - Issue counts with visual indicators
	// ─────────────────────────────────────────────────────────────────────────
	var statsSection string
	if m.timeTravelMode && m.timeTravelDiff != nil {
		d := m.timeTravelDiff.Summary
		timeTravelStyle := lipgloss.NewStyle().
			Background(ColorPrioHighBg).
			Foreground(ColorWarning).
			Padding(0, 1)
		summaryText := fmt.Sprintf("⏱ %s: +%d ✓%d ~%d ↺%d",
			m.timeTravelSince, d.IssuesAdded, d.IssuesClosed, d.IssuesModified, d.IssuesReopened)
		if m.width >= 100 {
			trend := d.HealthTrend
			if trend == "" {
				trend = "stable"
			}
			summaryText += fmt.Sprintf(" | Δdens:%+.2f Δcyc:%+d [%s]",
				m.timeTravelDensityDelta, m.timeTravelDiff.MetricDeltas.CycleCount, trend)
		}
		statsSection = timeTravelStyle.Render(summaryText)
	} else {
		// Polished stats with mini indicators
		statsStyle := lipgloss.NewStyle().
			Background(ColorBgHighlight).
			Foreground(ColorText).
			Padding(0, 1)

		openStyle := lipgloss.NewStyle().Foreground(ColorStatusOpen)
		readyStyle := lipgloss.NewStyle().Foreground(ColorSuccess)
		blockedStyle := lipgloss.NewStyle().Foreground(ColorWarning)
		closedStyle := lipgloss.NewStyle().Foreground(ColorMuted)

		openCount, readyCount, blockedCount, closedCount := m.footerCounts()
		statsContent := fmt.Sprintf("%s%d %s%d %s%d %s%d",
			openStyle.Render("○"),
			openCount,
			readyStyle.Render("◉"),
			readyCount,
			blockedStyle.Render("◈"),
			blockedCount,
			closedStyle.Render("●"),
			closedCount)
		statsSection = statsStyle.Render(statsContent)
	}

	// ─────────────────────────────────────────────────────────────────────────
	// FRESHNESS / WORKER BADGE - Staleness + errors + background worker activity (bv-h305)
	// ─────────────────────────────────────────────────────────────────────────
	workerSection := ""
	if m.backgroundWorker != nil {
		formatAge := func(d time.Duration) string {
			switch {
			case d < time.Second:
				return "<1s"
			case d < time.Minute:
				return fmt.Sprintf("%ds", int(d.Seconds()))
			case d < time.Hour:
				return fmt.Sprintf("%dm", int(d.Minutes()))
			case d < 24*time.Hour:
				return fmt.Sprintf("%dh", int(d.Hours()))
			default:
				return fmt.Sprintf("%dd", int(d.Hours()/24))
			}
		}

		var snapshotAge time.Duration
		hasSnapshotAge := false
		if m.snapshot != nil && !m.snapshot.CreatedAt.IsZero() {
			snapshotAge = time.Since(m.snapshot.CreatedAt)
			hasSnapshotAge = true
		}

		state := m.backgroundWorker.State()
		health := m.backgroundWorker.Health()
		lastErr := m.backgroundWorker.LastError()

		var style lipgloss.Style
		var text string
		switch {
		case health.Started && !health.Alive:
			style = lipgloss.NewStyle().
				Background(ColorPrioCriticalBg).
				Foreground(ColorPrioCritical).
				Bold(true).
				Padding(0, 1)
			text = "⚠ worker unresponsive"

		case state == WorkerProcessing && m.backgroundWorker.ProcessingDuration() >= 250*time.Millisecond:
			// Only show spinner after grace period to avoid flicker for quick dedup operations
			style = lipgloss.NewStyle().
				Background(ColorBgHighlight).
				Foreground(ColorInfo).
				Bold(true).
				Padding(0, 1)
			frame := workerSpinnerFrames[m.workerSpinnerIdx%len(workerSpinnerFrames)]
			text = fmt.Sprintf("%s refreshing", frame)

		case lastErr != nil && lastErr.Retries >= freshnessErrorRetries:
			style = lipgloss.NewStyle().
				Background(ColorPrioCriticalBg).
				Foreground(ColorPrioCritical).
				Bold(true).
				Padding(0, 1)
			text = fmt.Sprintf("✗ bg %s (%dx)", lastErr.Phase, lastErr.Retries)

		case lastErr != nil:
			style = lipgloss.NewStyle().
				Background(ColorBgHighlight).
				Foreground(ColorWarning).
				Bold(true).
				Padding(0, 1)
			text = fmt.Sprintf("⚠ bg %s (%s)", lastErr.Phase, formatAge(time.Since(lastErr.Time)))

		case hasSnapshotAge && snapshotAge >= freshnessStaleThreshold():
			style = lipgloss.NewStyle().
				Background(ColorBgHighlight).
				Foreground(ColorDanger).
				Bold(true).
				Padding(0, 1)
			text = fmt.Sprintf("⚠ STALE: %s ago", formatAge(snapshotAge))

		case hasSnapshotAge && snapshotAge >= freshnessWarnThreshold():
			style = lipgloss.NewStyle().
				Background(ColorBgHighlight).
				Foreground(ColorWarning).
				Padding(0, 1)
			text = fmt.Sprintf("⚠ %s ago", formatAge(snapshotAge))

		default:
			if health.RecoveryCount > 0 {
				style = lipgloss.NewStyle().
					Background(ColorBgHighlight).
					Foreground(ColorWarning).
					Padding(0, 1)
				text = fmt.Sprintf("↻ recovered x%d", health.RecoveryCount)
			} else {
				// Fresh: no indicator.
				text = ""
			}
		}

		if text != "" {
			workerSection = style.Render(text)
		}
	}

	// ─────────────────────────────────────────────────────────────────────────
	// PHASE 2 PROGRESS - show while metrics are still computing (bv-tspo)
	// ─────────────────────────────────────────────────────────────────────────
	phase2Section := ""
	if (m.snapshot != nil && !m.snapshot.IsPhase2Ready()) || (m.snapshot == nil && m.analysis != nil && !m.analysis.IsPhase2Ready()) {
		phase2Style := lipgloss.NewStyle().
			Background(ColorBgHighlight).
			Foreground(ColorInfo).
			Padding(0, 1)
		phase2Section = phase2Style.Render("◌ metrics…")
	}

	// ─────────────────────────────────────────────────────────────────────────
	// WATCHER MODE - show polling mode when fsnotify isn't reliable (bv-3zwy)
	// ─────────────────────────────────────────────────────────────────────────
	watcherSection := ""
	{
		var (
			polling      bool
			fsType       watcher.FilesystemType
			pollInterval time.Duration
		)

		switch {
		case m.backgroundWorker != nil:
			polling, fsType, pollInterval = m.backgroundWorker.WatcherInfo()
		case m.watcher != nil:
			polling = m.watcher.IsPolling()
			fsType = m.watcher.FilesystemType()
			pollInterval = m.watcher.PollInterval()
		case m.externalWatcherStatus != nil:
			st := m.externalWatcherStatus()
			polling, fsType, pollInterval = st.Polling, st.Filesystem, st.PollInterval
		}

		if polling {
			watcherStyle := lipgloss.NewStyle().
				Background(ColorBgHighlight).
				Foreground(ColorMuted).
				Padding(0, 1)
			label := "polling"
			if fsType != watcher.FSTypeUnknown && fsType != watcher.FSTypeLocal {
				label = fmt.Sprintf("polling %s", fsType.String())
			}
			if pollInterval > 0 {
				label = fmt.Sprintf("%s %s", label, pollInterval.String())
			}
			watcherSection = watcherStyle.Render(label)
		}
	}

	// ─────────────────────────────────────────────────────────────────────────
	// UPDATE BADGE - New version available
	// ─────────────────────────────────────────────────────────────────────────
	updateSection := ""
	if m.updateAvailable {
		updateStyle := lipgloss.NewStyle().
			Background(ColorTypeFeature).
			Foreground(ColorBg).
			Bold(true).
			Padding(0, 1)
		updateSection = updateStyle.Render(fmt.Sprintf("⭐ Update %s", m.updateTag))
	}

	// ─────────────────────────────────────────────────────────────────────────
	// LARGE DATASET WARNING - Tiered performance mode (bv-9thm)
	// ─────────────────────────────────────────────────────────────────────────
	datasetSection := ""
	if m.snapshot != nil && m.snapshot.LargeDatasetWarning != "" {
		bg := ColorPrioHighBg
		fg := ColorWarning
		if m.snapshot.DatasetTier == datasetTierHuge {
			bg = ColorPrioCriticalBg
			fg = ColorPrioCritical
		}
		datasetStyle := lipgloss.NewStyle().
			Background(bg).
			Foreground(fg).
			Bold(true).
			Padding(0, 1)
		datasetSection = datasetStyle.Render(m.snapshot.LargeDatasetWarning)
	}

	// ─────────────────────────────────────────────────────────────────────────
	// ALERTS BADGE - Project health alerts (bv-168)
	// ─────────────────────────────────────────────────────────────────────────
	alertsSection := ""
	// Count active (non-dismissed, in-scope) alerts
	activeAlerts := 0
	activeCritical := 0
	activeWarning := 0
	for _, a := range m.alerts {
		if (len(m.dismissedAlerts) == 0 || !m.dismissedAlerts[alertKey(a)]) && m.isAlertInActiveScope(a) {
			activeAlerts++
			switch a.Severity {
			case drift.SeverityCritical:
				activeCritical++
			case drift.SeverityWarning:
				activeWarning++
			}
		}
	}
	if activeAlerts > 0 {
		var alertStyle lipgloss.Style
		var alertIcon string
		if activeCritical > 0 {
			alertStyle = lipgloss.NewStyle().
				Background(ColorPrioCriticalBg).
				Foreground(ColorPrioCritical).
				Bold(true).
				Padding(0, 1)
			alertIcon = "⚠"
		} else if activeWarning > 0 {
			alertStyle = lipgloss.NewStyle().
				Background(ColorPrioHighBg).
				Foreground(ColorWarning).
				Bold(true).
				Padding(0, 1)
			alertIcon = "⚡"
		} else {
			alertStyle = lipgloss.NewStyle().
				Background(ColorBgHighlight).
				Foreground(ColorInfo).
				Padding(0, 1)
			alertIcon = "ℹ"
		}
		alertsSection = alertStyle.Render(fmt.Sprintf("%s %d alerts (!)", alertIcon, activeAlerts))
	}

	// ─────────────────────────────────────────────────────────────────────────
	// INSTANCE WARNING - Secondary instance indicator (bv-vrvn)
	// ─────────────────────────────────────────────────────────────────────────
	instanceSection := ""
	if m.instanceLock != nil && !m.instanceLock.IsFirstInstance() {
		instanceStyle := lipgloss.NewStyle().
			Background(ColorPrioHighBg).
			Foreground(ColorWarning).
			Bold(true).
			Padding(0, 1)
		if !m.instanceLock.SameHost() && m.instanceLock.HolderHostname() != "" {
			instanceSection = instanceStyle.Render(fmt.Sprintf("🔒%d@%s", m.instanceLock.HolderPID(), m.instanceLock.HolderHostname()))
		} else {
			instanceSection = instanceStyle.Render(fmt.Sprintf("⚠ PID %d", m.instanceLock.HolderPID()))
		}
	}

	// ─────────────────────────────────────────────────────────────────────────
	// SESSION INDICATOR - Cass coding sessions for selected bead (bv-y836)
	// ─────────────────────────────────────────────────────────────────────────
	sessionSection := ""
	if sessionCount := m.getCassSessionCount(); sessionCount > 0 {
		sessionStyle := lipgloss.NewStyle().
			Background(ColorBgHighlight).
			Foreground(ColorInfo).
			Padding(0, 1)
		countStr := fmt.Sprintf("%d", sessionCount)
		if sessionCount > 9 {
			countStr = "9+"
		}
		sessionSection = sessionStyle.Render(fmt.Sprintf("📎%s", countStr))
	}

	// ─────────────────────────────────────────────────────────────────────────
	// CASS HEALTH - startup detection result (E4); nothing when not installed
	// ─────────────────────────────────────────────────────────────────────────
	cassSection := ""
	switch m.cassStatus {
	case cass.StatusHealthy:
		cassSection = lipgloss.NewStyle().Background(ColorBgHighlight).Foreground(ColorInfo).Padding(0, 1).Render("🤖 cass")
	case cass.StatusNeedsIndex:
		cassSection = lipgloss.NewStyle().Background(ColorPrioHighBg).Foreground(ColorWarning).Padding(0, 1).Render("⚠ cass index")
	}

	// ─────────────────────────────────────────────────────────────────────────
	// WORKSPACE BADGE - Multi-repo mode indicator
	// ─────────────────────────────────────────────────────────────────────────
	workspaceSection := ""
	if m.workspaceMode && m.workspaceSummary != "" {
		workspaceStyle := lipgloss.NewStyle().
			Background(ThemeBg("#45B7D1")).
			Foreground(ColorBg).
			Bold(true).
			Padding(0, 1)
		workspaceSection = workspaceStyle.Render(fmt.Sprintf("📦 %s", m.workspaceSummary))
	}

	// ─────────────────────────────────────────────────────────────────────────
	// REPO FILTER BADGE - Active repo selection (workspace mode)
	// ─────────────────────────────────────────────────────────────────────────
	repoFilterSection := ""
	if m.workspaceMode && m.activeRepos != nil && len(m.activeRepos) > 0 {
		active := sortedRepoKeys(m.activeRepos)
		label := formatRepoList(active, 3)
		repoStyle := lipgloss.NewStyle().
			Background(ColorBgHighlight).
			Foreground(ColorInfo).
			Bold(true).
			Padding(0, 1)
		repoFilterSection = repoStyle.Render(fmt.Sprintf("🗂 %s", label))
	}

	// ─────────────────────────────────────────────────────────────────────────
	// KEYBOARD HINTS - Context-aware navigation help
	// ─────────────────────────────────────────────────────────────────────────
	keyStyle := lipgloss.NewStyle().
		Foreground(ColorFooterKey).
		Bold(true).
		Padding(0, 0)
	sepStyle := lipgloss.NewStyle().Foreground(ColorFooterSep)
	sep := sepStyle.Render(" │ ")

	var keyHints []string
	if m.showHelp {
		keyHints = append(keyHints, keyStyle.Render("j/k")+" scroll", keyStyle.Render("space")+" tutorial", keyStyle.Render("?/esc/q")+" close")
	} else if m.showTimeTravelPrompt {
		keyHints = append(keyHints, keyStyle.Render("⏎")+" compare", keyStyle.Render("esc")+" cancel")
	} else if m.showRecipePicker {
		keyHints = append(keyHints, keyStyle.Render("j/k")+" nav", keyStyle.Render("⏎")+" apply", keyStyle.Render("esc")+" cancel")
	} else if m.showRepoPicker {
		keyHints = append(keyHints, keyStyle.Render("j/k")+" nav", keyStyle.Render("space")+" toggle", keyStyle.Render("⏎")+" apply", keyStyle.Render("esc")+" cancel")
	} else if m.showLabelPicker {
		keyHints = append(keyHints, "type to filter", keyStyle.Render("↑/↓")+" nav", keyStyle.Render("⏎")+" apply", keyStyle.Render("esc")+" cancel")
	} else if m.focused == focusInsights {
		keyHints = append(keyHints, keyStyle.Render("h/l")+" panels", keyStyle.Render("e")+" explain", keyStyle.Render("⏎")+" jump", keyStyle.Render("?")+" help")
		keyHints = append(keyHints, keyStyle.Render("]")+" attention", keyStyle.Render("f")+" flow")
	} else if m.focused == focusFlowMatrix {
		keyHints = append(keyHints, keyStyle.Render("j/k")+" nav", keyStyle.Render("tab")+" panel", keyStyle.Render("⏎")+" drill", keyStyle.Render("esc")+" back", keyStyle.Render("f")+" close")
		if m.flowDetailID != "" {
			keyHints = []string{keyStyle.Render("j/k") + " scroll", keyStyle.Render("esc") + " relationships"}
		}
	} else if m.focused == focusTree {
		if m.list.FilterState() == list.Filtering {
			mode := "fuzzy"
			if m.semanticSearchEnabled {
				if m.semanticQueryFailed {
					mode = "fuzzy (err)"
				} else {
					mode = "semantic"
				}
			}
			keyHints = append(keyHints, "type to filter ("+mode+")", keyStyle.Render("⏎")+" apply", keyStyle.Render("esc")+" cancel")
		} else {
			keyHints = append(keyHints, keyStyle.Render("j/k")+" nav", keyStyle.Render("⏎")+" expand", keyStyle.Render("\\")+" details")
			if m.treeDetailsEnabled {
				keyHints = append(keyHints, keyStyle.Render("tab")+" focus")
			}
			keyHints = append(keyHints, keyStyle.Render("/")+" search", keyStyle.Render("b/m")+" mode", keyStyle.Render("E")+" list")
		}
	} else if m.isSprintView || m.focused == focusSprint {
		keyHints = append(keyHints, keyStyle.Render("j/k")+" sprint", keyStyle.Render("ctrl+d/u")+" scroll", keyStyle.Render("⏎")+" jump", keyStyle.Render("P/esc")+" close")
	} else if m.showVelocityComparison || m.focused == focusVelocityComparison {
		keyHints = append(keyHints, keyStyle.Render("j/k")+" nav", keyStyle.Render("⏎")+" filter", keyStyle.Render("[/esc")+" back")
	} else if m.focused == focusLabelDashboard {
		keyHints = append(keyHints, keyStyle.Render("j/k")+" nav", keyStyle.Render("⏎")+" filter", keyStyle.Render("h")+" health", keyStyle.Render("d")+" drill", keyStyle.Render("v")+" velocity", keyStyle.Render("[/esc")+" close")
	} else if m.focused == focusAttention {
		keyHints = append(keyHints, keyStyle.Render("1-9")+" filter label", keyStyle.Render("]/esc")+" close")
	} else if m.isGraphView {
		keyHints = append(keyHints, keyStyle.Render("hjkl")+" nav", keyStyle.Render("H/L")+" scroll", keyStyle.Render("⏎")+" view", keyStyle.Render("g")+" list")
	} else if m.isBoardView {
		keyHints = append(keyHints, keyStyle.Render("hjkl")+" nav", keyStyle.Render("G")+" bottom", keyStyle.Render("⏎")+" view", keyStyle.Render("b")+" list")
	} else if m.isActionableView {
		keyHints = append(keyHints, keyStyle.Render("j/k")+" nav", keyStyle.Render("⏎")+" view", keyStyle.Render("a")+" list", keyStyle.Render("?")+" help")
	} else if m.isHistoryView {
		keyHints = append(keyHints, keyStyle.Render("j/k")+" nav", keyStyle.Render("tab")+" focus", keyStyle.Render("⏎")+" jump", keyStyle.Render("h")+" close")
	} else if m.list.FilterState() == list.Filtering {
		mode := "fuzzy"
		if m.semanticSearchEnabled {
			if m.semanticQueryFailed {
				mode = "fuzzy (err)"
			} else {
				mode = "semantic"
				if !m.semanticSearchIdentity.IsZero() {
					mode = "semantic/" + m.semanticSearchIdentity.Label()
				}
				if m.semanticIndexBuilding {
					mode = "semantic (indexing)"
				}
			}
		}
		keyHints = append(keyHints, keyStyle.Render("esc")+" cancel", keyStyle.Render("ctrl+s")+" "+mode, keyStyle.Render("⏎")+" select")
		if m.semanticSearchEnabled {
			keyHints = append(keyHints, keyStyle.Render("alt+h")+" preset")
		}
	} else {
		if m.timeTravelMode {
			keyHints = append(keyHints, keyStyle.Render("t")+" exit diff", keyStyle.Render("C")+" copy", keyStyle.Render("abgi")+" views", keyStyle.Render("?")+" help")
		} else if m.isSplitView {
			keyHints = append(keyHints, keyStyle.Render("tab")+" focus", keyStyle.Render("C")+" copy", keyStyle.Render("x")+" export", keyStyle.Render("Ctrl+R")+" refresh", keyStyle.Render("?")+" help")
		} else if m.showDetails {
			keyHints = append(keyHints, keyStyle.Render("esc")+" back", keyStyle.Render("C")+" copy", keyStyle.Render("O")+" edit", keyStyle.Render("Ctrl+R")+" refresh", keyStyle.Render("?")+" help")
		} else {
			keyHints = append(keyHints, keyStyle.Render("⏎")+" details", keyStyle.Render("t")+" diff", keyStyle.Render("S")+" triage", keyStyle.Render("l")+" labels", keyStyle.Render("Ctrl+R")+" refresh", keyStyle.Render("?")+" help")
			if m.workspaceMode {
				keyHints = append(keyHints, keyStyle.Render("w")+" repos")
			}
		}
	}

	keysStyle := lipgloss.NewStyle().
		Foreground(ColorFooterHint).
		Padding(0, 1)
	keysSection := keysStyle.Render(strings.Join(keyHints, sep))

	// ─────────────────────────────────────────────────────────────────────────
	// COUNT BADGE - Total issues displayed
	// ─────────────────────────────────────────────────────────────────────────
	countBadge := lipgloss.NewStyle().
		Foreground(ColorFooterDim).
		Padding(0, 1).
		Render(fmt.Sprintf("%d issues", m.displayedIssueCount()))

	// ─────────────────────────────────────────────────────────────────────────
	// ASSEMBLE FOOTER with proper spacing
	// ─────────────────────────────────────────────────────────────────────────
	leftWidth := lipgloss.Width(filterBadge) + lipgloss.Width(statsSection)
	if phase2Section != "" {
		leftWidth += lipgloss.Width(phase2Section) + 1
	}
	if watcherSection != "" {
		leftWidth += lipgloss.Width(watcherSection) + 1
	}
	if workerSection != "" {
		leftWidth += lipgloss.Width(workerSection) + 1
	}
	if searchBadge != "" {
		leftWidth += lipgloss.Width(searchBadge) + 1
	}
	if sortBadge != "" {
		leftWidth += lipgloss.Width(sortBadge) + 1
	}
	if alertsSection != "" {
		leftWidth += lipgloss.Width(alertsSection) + 1
	}
	if instanceSection != "" {
		leftWidth += lipgloss.Width(instanceSection) + 1
	}
	if sessionSection != "" {
		leftWidth += lipgloss.Width(sessionSection) + 1
	}
	if cassSection != "" {
		leftWidth += lipgloss.Width(cassSection) + 1
	}
	if workspaceSection != "" {
		leftWidth += lipgloss.Width(workspaceSection) + 1
	}
	if repoFilterSection != "" {
		leftWidth += lipgloss.Width(repoFilterSection) + 1
	}
	if updateSection != "" {
		leftWidth += lipgloss.Width(updateSection) + 1
	}
	if datasetSection != "" {
		leftWidth += lipgloss.Width(datasetSection) + 1
	}
	// Fit the footer in the terminal width. When everything does not fit,
	// drop the least useful pieces whole rather than letting the final clamp
	// cut the line in the middle of a hint: the issue count, then the generic
	// label hint, then hints from the end of each list ("? help" last),
	// trimming the view's key hints to two before its label hints.
	fits := func() bool {
		return leftWidth+lipgloss.Width(labelHint)+lipgloss.Width(countBadge)+lipgloss.Width(keysSection)+1 <= m.width
	}
fitFooter:
	for !fits() {
		switch {
		case countBadge != "":
			countBadge = ""
		case genericLabelHint && len(labelHints) > 0:
			labelHints = nil
		case len(keyHints) > 2:
			keyHints = dropLastFooterHint(keyHints)
		case len(labelHints) > 2:
			labelHints = dropLastFooterHint(labelHints)
		case len(keyHints) > 0:
			keyHints = dropLastFooterHint(keyHints)
		case len(labelHints) > 0:
			labelHints = dropLastFooterHint(labelHints)
		default:
			break fitFooter
		}
		labelHint, keysSection = "", ""
		if len(labelHints) > 0 {
			labelHint = labelHintStyle.Render(strings.Join(labelHints, " • "))
		}
		if len(keyHints) > 0 {
			keysSection = keysStyle.Render(strings.Join(keyHints, sep))
		}
	}
	rightWidth := lipgloss.Width(countBadge) + lipgloss.Width(keysSection)

	remaining := m.width - leftWidth - lipgloss.Width(labelHint) - rightWidth - 1
	if remaining < 0 {
		remaining = 0
	}
	filler := lipgloss.NewStyle().Width(remaining).Render("")

	// Build the footer
	var parts []string
	parts = append(parts, filterBadge)
	if searchBadge != "" {
		parts = append(parts, searchBadge)
	}
	if sortBadge != "" {
		parts = append(parts, sortBadge)
	}
	if labelHint != "" {
		parts = append(parts, labelHint)
	}
	if alertsSection != "" {
		parts = append(parts, alertsSection)
	}
	if instanceSection != "" {
		parts = append(parts, instanceSection)
	}
	if sessionSection != "" {
		parts = append(parts, sessionSection)
	}
	if cassSection != "" {
		parts = append(parts, cassSection)
	}
	if workspaceSection != "" {
		parts = append(parts, workspaceSection)
	}
	if repoFilterSection != "" {
		parts = append(parts, repoFilterSection)
	}
	if updateSection != "" {
		parts = append(parts, updateSection)
	}
	if datasetSection != "" {
		parts = append(parts, datasetSection)
	}
	parts = append(parts, statsSection)
	if phase2Section != "" {
		parts = append(parts, phase2Section)
	}
	if watcherSection != "" {
		parts = append(parts, watcherSection)
	}
	if workerSection != "" {
		parts = append(parts, workerSection)
	}
	parts = append(parts, filler)
	if countBadge != "" {
		parts = append(parts, countBadge)
	}
	if keysSection != "" {
		parts = append(parts, keysSection)
	}

	// The status badges alone can still be wider than a very narrow
	// terminal; cut those with an ellipsis instead of wrapping.
	return ansi.Truncate(lipgloss.JoinHorizontal(lipgloss.Bottom, parts...), max(m.width, 1), "…")
}

// dropLastFooterHint removes the last footer hint, keeping the help hint
// ("? help" / "?:help") until it is the only hint left.
func dropLastFooterHint(hints []string) []string {
	for i := len(hints) - 1; i >= 0; i-- {
		plain := strings.TrimSpace(ansi.Strip(hints[i]))
		if len(hints) == 1 || (plain != "? help" && plain != "?:help") {
			out := make([]string, 0, len(hints)-1)
			out = append(out, hints[:i]...)
			return append(out, hints[i+1:]...)
		}
	}
	return hints[:len(hints)-1]
}

func nextHybridPreset(current search.PresetName) search.PresetName {
	presets := search.ListPresets()
	if len(presets) == 0 {
		return search.PresetDefault
	}
	for i, preset := range presets {
		if preset == current {
			return presets[(i+1)%len(presets)]
		}
	}
	return presets[0]
}

// getDiffStatus returns the diff status for an issue if time-travel mode is active
func (m *Model) getDiffStatus(id string) DiffStatus {
	if !m.timeTravelMode {
		return DiffStatusNone
	}
	if m.newIssueIDs[id] {
		return DiffStatusNew
	}
	if m.closedIssueIDs[id] {
		return DiffStatusClosed
	}
	if m.reopenedIssueIDs[id] {
		return DiffStatusReopened
	}
	if m.modifiedIssueIDs[id] {
		return DiffStatusModified
	}
	return DiffStatusNone
}

// jumpToChangedIssue selects the next (forward) or previous changed issue in
// the current list order while time-travel mode is active, wrapping around
// the ends. "Changed" means the issue is new, closed, or modified in the
// SnapshotDiff, i.e. exactly the rows the list marks.
func (m *Model) jumpToChangedIssue(forward bool) {
	items := m.list.VisibleItems()
	n := len(items)
	if n == 0 || m.timeTravelDiff == nil {
		m.statusMsg = "⏱ No changed issues in the current view"
		m.statusIsError = false
		return
	}
	cur := m.listIndexInBounds()
	for step := 1; step <= n; step++ {
		idx := (cur + step) % n
		if !forward {
			idx = ((cur-step)%n + n) % n
		}
		issueItem, ok := items[idx].(IssueItem)
		if !ok || m.getDiffStatus(issueItem.Issue.ID) == DiffStatusNone {
			continue
		}
		m.selectListIndex(idx)
		if m.isSplitView {
			m.updateViewportContent()
		}
		pos, total := 0, 0
		for i, it := range items {
			ii, ok := it.(IssueItem)
			if !ok || m.getDiffStatus(ii.Issue.ID) == DiffStatusNone {
				continue
			}
			total++
			if i == idx {
				pos = total
			}
		}
		m.statusMsg = fmt.Sprintf("⏱ Changed issue %d/%d: %s", pos, total, issueItem.Issue.ID)
		m.statusIsError = false
		return
	}
	m.statusMsg = "⏱ No changed issues in the current view"
	m.statusIsError = false
}

func (m *Model) displayedIssueCount() int {
	var items []list.Item
	if m.list.FilterState() != list.Unfiltered {
		items = m.list.VisibleItems()
	} else if m.recipeGroupingActive() && len(m.recipeListItems) > 0 {
		items = m.recipeListItems
	} else {
		items = m.list.Items()
	}
	count := 0
	for _, item := range items {
		if _, ok := item.(IssueItem); ok {
			count++
		}
	}
	return count
}

// hasActiveFilters returns true if any filter is currently applied
// (status filter, label filter, recipe filter, repo scope, or fuzzy search)
func (m *Model) hasActiveFilters() bool {
	if m.workspaceMode && m.activeRepos != nil {
		return true
	}
	// Check status/label/recipe filter
	if m.currentFilter != "all" {
		return true
	}
	// Check if fuzzy search filter is active
	if m.list.FilterState() == list.Filtering || m.list.FilterState() == list.FilterApplied {
		return true
	}
	return false
}

// clearAllFilters resets all filters to their default state
func (m *Model) clearAllFilters() {
	hadActiveRepos := m.workspaceMode && m.activeRepos != nil
	m.activeRepos = nil
	m.etaCtx = nil
	m.suggestionsCacheLoaded = false
	m.suggestionsCache = nil
	m.currentFilter = "all"
	m.setActiveRecipe(nil) // Clear any active recipe filter
	m.clearListFuzzyFilter()
	m.applyFilter()
	if hadActiveRepos {
		m.syncSecondaryViewsForRepoScope(m.focused)
	}
}

func (m *Model) setActiveRecipe(r *recipe.Recipe) {
	if r != nil {
		if err := r.Validate(); err != nil {
			m.statusMsg = "Recipe: " + err.Error()
			return
		}
	}
	if m.recipeGraphOwned && m.isGraphView {
		m.exitGraphView()
		if m.focused == focusGraph {
			m.focused = focusList
		}
		if m.savedViewFocus == focusGraph {
			m.savedViewFocus = focusList
		}
	}
	if r != nil || m.activeRecipe != nil {
		m.sortMode = SortDefault
	}
	m.activeRecipe = r
	m.activeRecipeIssueIDs = nil
	if r == nil {
		m.recipeListItems = nil
	}
	m.recipeGraphOwned = false
	m.recipeCollapsed = make(map[string]bool)
	if r != nil && r.View.ShowGraph {
		m.recipeGraphOwned = true
		m.exitInsightsView()
		m.exitBoardView()
		m.exitHistoryView()
		m.exitActionableView()
		m.exitTreeView()
		m.isGraphView = true
		m.isSprintView = false
		m.showVelocityComparison = false
		m.savedViewFocus = focusGraph
		m.focused = focusGraph
	}
	m.refreshRecipeMetrics()
	m.updateListDelegate()
	if m.analysis != nil && m.analyzer != nil {
		m.alerts, m.alertsSkippedChecks, m.alertsCritical, m.alertsWarning, m.alertsInfo = computeAlertsDetailedWithOptions(m.issues, m.analysis, m.analyzer, m.alertOptions())
		m.recomputeVisibleAlertCounts()
	}
	if m.backgroundWorker != nil {
		m.backgroundWorker.SetRecipe(r)
	}
}

func (m *Model) ensureActiveRecipeIssueIDs() map[string]bool {
	if m.activeRecipe == nil {
		return nil
	}
	if m.activeRecipeIssueIDs != nil {
		return m.activeRecipeIssueIDs
	}
	selected, err := applyRecipeToIssues(m.repoScopedIssues(), m.analyzer, m.analysis, m.triageScores, m.activeRecipe, m.analysisReferenceTime())
	if err != nil {
		m.statusMsg = "Recipe: " + err.Error()
		return nil
	}
	ids := make(map[string]bool, len(selected))
	for _, issue := range selected {
		ids[issue.ID] = true
	}
	m.activeRecipeIssueIDs = ids
	return ids
}

func (m *Model) recipeGroupingActive() bool {
	if m.activeRecipe == nil {
		return false
	}
	g := strings.ToLower(strings.TrimSpace(m.activeRecipe.View.GroupBy))
	return g != "" && g != "none"
}

func (m *Model) recipeGroupKey(issue model.Issue) string {
	switch strings.ToLower(strings.TrimSpace(m.activeRecipe.View.GroupBy)) {
	case "status":
		return string(issue.Status)
	case "priority":
		return fmt.Sprintf("P%d", issue.Priority)
	case "assignee":
		if a := strings.TrimSpace(issue.Assignee); a != "" {
			return "@" + a
		}
		return "unassigned"
	case "tag", "tags", "label", "labels":
		labels := append([]string(nil), issue.Labels...)
		sort.Strings(labels)
		if len(labels) > 0 {
			return labels[0]
		}
		return "untagged"
	case "repo", "source_repo":
		if repo := strings.TrimSpace(issue.SourceRepo); repo != "" {
			return repo
		}
		if repo := issueRepoKey(issue); repo != "" {
			return repo
		}
		return "unassigned-repo"
	}
	return ""
}

// Cross-view jumps must expose their issue even in a collapsed list group.
func (m *Model) revealRecipeIssue(id string) {
	if !m.recipeGroupingActive() {
		return
	}
	for _, raw := range m.recipeListItems {
		if item, ok := raw.(IssueItem); ok && item.Issue.ID == id {
			m.recipeCollapsed[m.recipeGroupKey(item.Issue)] = false
			// A filtered list shows recipe rows without group headers, so a
			// collapsed group hides nothing there. Leave the fuzzy filter to
			// selectListIssueByID, which clears it only when it hides the target
			// and regroups with this group expanded.
			if m.list.FilterState() == list.Unfiltered {
				m.setListItems(m.recipeListItems)
			}
			return
		}
	}
}

func (m *Model) groupRecipeItems(items []list.Item) []list.Item {
	if !m.recipeGroupingActive() {
		return items
	}
	if m.recipeCollapsed == nil {
		m.recipeCollapsed = make(map[string]bool)
	}
	groups := make(map[string][]list.Item)
	for _, raw := range items {
		item, ok := raw.(IssueItem)
		if !ok {
			continue
		}
		key := m.recipeGroupKey(item.Issue)
		groups[key] = append(groups[key], item)
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	grouped := make([]list.Item, 0, len(items)+len(keys))
	for _, key := range keys {
		collapsed, exists := m.recipeCollapsed[key]
		if !exists {
			collapsed = m.activeRecipe.View.Collapsed
			m.recipeCollapsed[key] = collapsed
		}
		grouped = append(grouped, IssueGroupItem{Key: key, Count: len(groups[key]), Collapsed: collapsed})
		if !collapsed {
			grouped = append(grouped, groups[key]...)
		}
	}
	return grouped
}

func (m *Model) refreshRecipeMetrics() {
	m.recipeMetricValues = make(map[string]map[string]float64)
	m.recipeBlockerCounts = nil
	if m.activeRecipe == nil {
		return
	}
	if m.analysis != nil {
		status := m.analysis.Status()
		states := map[string]string{
			"pagerank": status.PageRank.State, "betweenness": status.Betweenness.State,
			"impact": status.Critical.State, "eigenvector": status.Eigenvector.State,
			"hub": status.HITS.State, "authority": status.HITS.State,
			"slack": status.Slack.State, "kcore": status.KCore.State,
		}
		for _, name := range recipeMetricNames(m.activeRecipe) {
			if state, known := states[name]; known && state != "computed" && state != "approx" {
				continue
			}
			switch name {
			case "pagerank":
				m.recipeMetricValues[name] = m.analysis.PageRank()
			case "betweenness":
				values := m.analysis.Betweenness()
				if values == nil {
					values = make(map[string]float64)
				}
				// Gonum returns only non-zero entries. Once the metric is
				// computed, absent graph nodes have zero centrality.
				for _, issue := range m.issues {
					if _, exists := values[issue.ID]; !exists {
						values[issue.ID] = 0
					}
				}
				m.recipeMetricValues[name] = values
			case "impact":
				m.recipeMetricValues[name] = m.analysis.CriticalPathScore()
			case "eigenvector":
				m.recipeMetricValues[name] = m.analysis.Eigenvector()
			case "hub":
				m.recipeMetricValues[name] = m.analysis.Hubs()
			case "authority":
				m.recipeMetricValues[name] = m.analysis.Authorities()
			case "slack":
				m.recipeMetricValues[name] = m.analysis.Slack()
			case "triage":
				m.recipeMetricValues[name] = m.triageScores
			case "kcore":
				values := make(map[string]float64)
				kcores := m.analysis.ActiveCoreNumber()
				if len(kcores) == 0 {
					kcores = m.analysis.CoreNumber()
				}
				for id, value := range kcores {
					values[id] = float64(value)
				}
				m.recipeMetricValues[name] = values
			case "risk":
				now := m.analysisReferenceTime().UTC()
				readiness := m.exportReadiness()
				issueValMap := make(map[string]model.Issue, len(m.issues))
				for _, iss := range m.issues {
					issueValMap[iss.ID] = iss
				}
				weights := analysis.DefaultRiskWeights()
				values := make(map[string]float64, len(m.issues))
				for _, iss := range m.issues {
					if isGraphSortIneligible(iss) {
						continue
					}
					issCopy := iss
					sig := analysis.ComputeRiskSignalsWithReadiness(&issCopy, m.analysis, issueValMap, readiness, now, weights)
					values[iss.ID] = sig.CompositeRisk
				}
				m.recipeMetricValues[name] = values
			case "eta":
				if etaCtx := m.etaContext(); etaCtx != nil {
					values := make(map[string]float64, len(m.issues))
					for _, iss := range m.issues {
						if isGraphSortIneligible(iss) {
							continue
						}
						est := etaCtx.EstimateForIssue(iss, 1)
						if est.EstimatedDays > 0 && !est.ETADate.IsZero() {
							values[iss.ID] = est.EstimatedDays
						}
					}
					m.recipeMetricValues[name] = values
				}
			}
		}
	}
	for _, column := range m.activeRecipe.View.Columns {
		if canon, ok := recipe.CanonicalViewColumn(column); ok && canon == "blockers" && m.analyzer != nil {
			m.recipeBlockerCounts = make(map[string]int, len(m.issues))
			for _, issue := range m.issues {
				m.recipeBlockerCounts[issue.ID] = len(m.analyzer.Readiness().Blockers(issue.ID))
			}
			break
		}
	}
}

// analysisReferenceTime keeps readiness and recipe projections consistent with
// the snapshot's counts and triage, even if a deferral expires while it is shown.
// A newly loaded snapshot advances the reference instant with its analyzer, unless
// an explicit --as-of ReferenceNow was supplied at launch.
func (m *Model) analysisReferenceTime() time.Time {
	if !m.referenceNow.IsZero() {
		return m.referenceNow
	}
	if m.analyzer != nil {
		return m.analyzer.Now()
	}
	return time.Now()
}

func (m *Model) matchesCurrentFilter(issue model.Issue, now time.Time) bool {
	// Workspace repo filter (nil = all repos)
	if m.workspaceMode && m.activeRepos != nil {
		repoKey := issueRepoKey(issue)
		if repoKey != "" && !m.activeRepos[repoKey] {
			return false
		}
	}

	switch m.currentFilter {
	case "", "all":
		return true
	case "open":
		return !isClosedLikeStatus(issue.Status)
	case "closed":
		return isClosedLikeStatus(issue.Status)
	case "ready":
		return m.analyzer != nil && m.analyzer.IsCandidate(issue.ID) && m.analyzer.Readiness().Ready(issue.ID, now)
	default:
		if strings.HasPrefix(m.currentFilter, "recipe:") {
			if m.activeRecipe == nil {
				return false
			}
			ids := m.ensureActiveRecipeIssueIDs()
			return ids[issue.ID]
		}
		if strings.HasPrefix(m.currentFilter, "label:") {
			label := strings.TrimPrefix(m.currentFilter, "label:")
			for _, l := range issue.Labels {
				if l == label {
					return true
				}
			}
		}
		return false
	}
}

func (m *Model) filteredIssuesForActiveView() []model.Issue {
	filterNow := m.analysisReferenceTime()
	recipeFilterActive := m.activeRecipe != nil && strings.HasPrefix(m.currentFilter, "recipe:")
	if recipeFilterActive {
		candidates := m.repoScopedIssues()
		selected, err := applyRecipeToIssues(candidates, m.analyzer, m.analysis, m.triageScores, m.activeRecipe, filterNow)
		if err != nil {
			m.statusMsg = "Recipe: " + err.Error()
			return nil
		}
		ids := make(map[string]bool, len(selected))
		for _, issue := range selected {
			ids[issue.ID] = true
		}
		m.activeRecipeIssueIDs = ids
		if m.sortMode != SortDefault {
			m.sortIssuesByCurrentMode(selected)
		}
		return selected
	}
	filtered := make([]model.Issue, 0, len(m.issues))
	for _, issue := range m.issues {
		if m.matchesCurrentFilter(issue, filterNow) {
			filtered = append(filtered, issue)
		}
	}
	if m.sortMode != SortDefault {
		m.sortIssuesByCurrentMode(filtered)
	}
	return filtered
}

func (m *Model) refreshBoardAndGraphForCurrentFilter() {
	if !m.isBoardView && !m.isGraphView {
		return
	}

	filteredIssues := m.filteredIssuesForActiveView()
	recipeFilterActive := m.activeRecipe != nil && strings.HasPrefix(m.currentFilter, "recipe:")
	if m.isBoardView {
		m.syncBoardReadinessAndFullIssues()
		useSnapshot := m.sortMode == SortDefault && m.snapshot != nil && m.snapshot.BoardState != nil && (!m.workspaceMode || m.activeRepos == nil) && len(filteredIssues) == len(m.snapshot.Issues)
		if useSnapshot {
			if recipeFilterActive {
				useSnapshot = m.snapshot.RecipeName == m.activeRecipe.Name && m.snapshot.RecipeHash == recipeFingerprint(m.activeRecipe)
			} else {
				useSnapshot = m.currentFilter == "all" && m.snapshot.RecipeName == ""
			}
		}
		if useSnapshot {
			m.board.SetSnapshot(m.snapshot)
		} else {
			m.board.SetIssues(filteredIssues)
		}
	}

	if m.isGraphView {
		useSnapshot := m.sortMode == SortDefault && m.snapshot != nil && m.snapshot.GetGraphLayout() != nil && m.canReuseSnapshotInsights(m.snapshot) && (!m.workspaceMode || m.activeRepos == nil) && len(filteredIssues) == len(m.snapshot.Issues)
		if useSnapshot {
			if recipeFilterActive {
				useSnapshot = m.snapshot.RecipeName == m.activeRecipe.Name && m.snapshot.RecipeHash == recipeFingerprint(m.activeRecipe)
			} else {
				useSnapshot = m.currentFilter == "all" && m.snapshot.RecipeName == ""
			}
		}
		if useSnapshot {
			m.graphView.SetSnapshot(m.snapshot)
		} else {
			var filterIns analysis.Insights
			if m.analysis != nil {
				filterIns = m.generateModelInsights(m.analysis, len(filteredIssues))
			}
			m.graphView.SetIssues(filteredIssues, &filterIns)
		}
	}
}

func (m *Model) applyFilter() {
	if m.activeRecipe != nil && m.currentFilter != "recipe:"+m.activeRecipe.Name {
		m.setActiveRecipe(nil)
	}
	var filteredItems []list.Item
	var filteredIssues []model.Issue
	filterNow := m.analysisReferenceTime()

	for _, issue := range m.issues {
		if m.matchesCurrentFilter(issue, filterNow) {
			// Use pre-computed graph scores (avoid redundant calculation)
			item := IssueItem{
				Issue:      issue,
				DiffStatus: m.getDiffStatus(issue.ID),
				RepoPrefix: issueRepoKey(issue),
			}
			if m.analysis != nil {
				item.GraphScore = m.analysis.GetPageRankScore(issue.ID)
				item.Impact = m.analysis.GetCriticalPathScore(issue.ID)
			}
			// Add triage data (bv-151)
			item.TriageScore = m.triageScores[issue.ID]
			if reasons, exists := m.triageReasons[issue.ID]; exists {
				item.TriageReason = reasons.Primary
				item.TriageReasons = reasons.All
			}
			item.IsQuickWin = m.quickWinSet[issue.ID]
			item.IsBlocker = m.blockerSet[issue.ID]
			item.UnblocksCount = len(m.unblocksMap[issue.ID])
			filteredItems = append(filteredItems, item)
			filteredIssues = append(filteredIssues, issue)
		}
	}

	// Apply sort mode (bv-3ita)
	m.sortFilteredItems(filteredItems, filteredIssues)

	m.setListItems(filteredItems)
	m.syncBoardReadinessAndFullIssues()
	if m.sortMode == SortDefault && m.snapshot != nil && m.snapshot.RecipeName == "" && m.snapshot.BoardState != nil && m.currentFilter == "all" && (!m.workspaceMode || m.activeRepos == nil) && len(filteredIssues) == len(m.snapshot.Issues) {
		m.board.SetSnapshot(m.snapshot)
	} else {
		m.board.SetIssues(filteredIssues)
	}
	if m.sortMode == SortDefault && m.snapshot != nil && m.snapshot.RecipeName == "" && m.snapshot.GetGraphLayout() != nil && m.canReuseSnapshotInsights(m.snapshot) && m.currentFilter == "all" && (!m.workspaceMode || m.activeRepos == nil) && len(filteredIssues) == len(m.snapshot.Issues) {
		m.graphView.SetSnapshot(m.snapshot)
	} else {
		// Generate insights for graph view (for metric rankings and sorting)
		var filterIns analysis.Insights
		if m.analysis != nil {
			filterIns = m.generateModelInsights(m.analysis, len(filteredIssues))
		}
		m.graphView.SetIssues(filteredIssues, &filterIns)
	}
	if m.workspaceMode && m.activeRepos != nil {
		m.rebuildInsightsPanel()
	} else if m.analysis != nil {
		m.insightsPanel.SetInsights(m.generateModelInsights(m.analysis, len(m.issues)))
		m.insightsPanel.ClampSelections()
	}

	// Keep selection in bounds of visible items (GH #210)
	if visible := len(m.list.VisibleItems()); visible > 0 && m.list.Index() >= visible {
		m.selectListIndex(0)
	}
	m.syncListWhatIfBatch()
	m.updateListDelegate()
	m.refreshTreeViewIfActive()
	m.updateViewportContent()
}

func (m *Model) itemWithTriage(item IssueItem) IssueItem {
	id := item.Issue.ID
	item.TriageScore = m.triageScores[id]
	if reasons, exists := m.triageReasons[id]; exists {
		item.TriageReason = reasons.Primary
		item.TriageReasons = reasons.All
	} else {
		item.TriageReason = ""
		item.TriageReasons = nil
	}
	item.IsQuickWin = m.quickWinSet[id]
	item.IsBlocker = m.blockerSet[id]
	item.UnblocksCount = len(m.unblocksMap[id])
	return item
}

// refreshListItemsPhase2 updates visible items with Phase 2 scores and triage data
// without rebuilding the filtered set.
func (m *Model) refreshListItemsPhase2() {
	current := m.list.Items()
	if len(current) == 0 {
		return
	}
	if m.snapshot != nil && m.snapshot.IsPhase2Ready() && m.sortMode == SortDefault &&
		m.snapshotListGeneration != 0 && m.snapshotListGeneration == m.listDataGeneration &&
		m.list.FilterState() == list.Unfiltered && len(m.snapshot.listModelItems) == len(current) {
		// Every presentation mutation advances listDataGeneration. Only pristine
		// snapshot rows can use the detached, already boxed Phase2 replacements.
		selectedID := m.selectedListIssueID(false, "")
		m.installSnapshotListItems(m.snapshot)
		if index, ok := m.snapshot.listIndexByID[selectedID]; ok {
			m.list.Select(index)
		}
		if m.sortMode == SortRisk || len(m.issues) <= 250 {
			_ = m.activeScopeRiskMap()
		}
		m.updateListDelegate()
		m.updateViewportContent()
		return
	}
	items := append([]list.Item(nil), current...)

	selectedID := m.selectedListIssueID(m.list.FilterState() != list.Unfiltered, m.list.FilterInput.Value())
	for i := range items {
		item, ok := items[i].(IssueItem)
		if !ok {
			continue
		}
		issueID := item.Issue.ID
		if m.analysis != nil {
			item.GraphScore = m.analysis.GetPageRankScore(issueID)
			item.Impact = m.analysis.GetCriticalPathScore(issueID)
		}
		items[i] = m.itemWithTriage(item)
	}
	// P35-A1-3: Keep full m.recipeListItems (including collapsed groups) synced with Phase 2
	// GraphScore/Impact/triage across ALL sort modes so toggling a group never reverts to Phase 1.
	hasGroupedRecipe := m.recipeGroupingActive() && len(m.recipeListItems) > 0
	if hasGroupedRecipe {
		for idx := range m.recipeListItems {
			if ii, ok := m.recipeListItems[idx].(IssueItem); ok {
				if m.analysis != nil {
					ii.GraphScore = m.analysis.GetPageRankScore(ii.Issue.ID)
					ii.Impact = m.analysis.GetCriticalPathScore(ii.Issue.ID)
				}
				m.recipeListItems[idx] = m.itemWithTriage(ii)
			}
		}
	}
	resorted := false
	if m.sortMode == SortTriage || m.sortMode == SortUnblocks || m.sortMode == SortRisk || m.sortMode == SortETA {
		// Re-sort flat lists when Phase 2 updates triage/unblocks/risk/ETA scores.
		allIssueItems := !hasGroupedRecipe
		sourceSlice := items
		if hasGroupedRecipe {
			sourceSlice = m.recipeListItems
		}
		issuesForSort := make([]model.Issue, 0, len(sourceSlice))
		for _, it := range sourceSlice {
			if ii, ok := it.(IssueItem); ok {
				issuesForSort = append(issuesForSort, ii.Issue)
			} else {
				allIssueItems = false
			}
		}
		if allIssueItems && len(items) > 0 {
			m.sortFilteredItems(items, issuesForSort)
			resorted = true
		} else if len(issuesForSort) > 0 {
			// Grouped recipes compute Risk/ETA across ALL recipe items (expanded + collapsed).
			riskScores, etaDays := m.buildSortDerivedMaps(issuesForSort)
			stampTelemetry := func(slice []list.Item) {
				for idx := range slice {
					ii, ok := slice[idx].(IssueItem)
					if !ok {
						continue
					}
					if riskScores != nil {
						if score, ok := riskScores[ii.Issue.ID]; ok && score > 0 {
							ii.RiskScore = score
							ii.HasRisk = true
						} else {
							ii.RiskScore = 0
							ii.HasRisk = false
						}
					}
					if etaDays != nil {
						if days, ok := etaDays[ii.Issue.ID]; ok && days > 0 {
							ii.ETADays = days
							ii.HasETA = true
						} else {
							ii.ETADays = 0
							ii.HasETA = false
						}
					} else {
						ii.ETADays = 0
						ii.HasETA = false
					}
					slice[idx] = ii
				}
			}
			stampTelemetry(items)
			if hasGroupedRecipe {
				stampTelemetry(m.recipeListItems)
			}
		}
	}

	if resorted {
		m.setListItems(items)
		if m.list.FilterState() == list.Unfiltered {
			m.selectVisibleListItemByID(selectedID)
		}
	} else {
		m.replaceListPresentation(items, selectedID)
	}
	if m.sortMode == SortRisk || len(m.issues) <= 250 {
		_ = m.activeScopeRiskMap()
	}
	m.updateListDelegate()
	m.updateViewportContent()
}

// cycleSortMode cycles through available sort modes (bv-3ita)
func (m *Model) cycleSortMode() {
	m.sortMode = (m.sortMode + 1) % numSortModes
	if m.activeRecipe != nil {
		m.currentFilter = "recipe:" + m.activeRecipe.Name
		if m.sortMode == SortDefault {
			m.applyRecipe(m.activeRecipe)
			return
		}
		m.ensureActiveRecipeIssueIDs()
	}
	m.applyFilter() // Re-apply filter with new sort (also refreshes list delegate)
}

func isGraphSortIneligible(iss model.Issue) bool {
	return isClosedLikeStatus(iss.Status) || iss.IsTemplate || iss.Pinned || iss.Status == model.StatusPinned || iss.Ephemeral
}

func (m *Model) buildSortDerivedMaps(issues []model.Issue) (riskScores map[string]float64, etaDays map[string]float64) {
	if len(issues) == 0 {
		return nil, nil
	}
	switch m.sortMode {
	case SortRisk:
		riskMap := m.activeScopeRiskMap()
		if len(riskMap) == 0 {
			return nil, nil
		}
		riskScores = make(map[string]float64, len(issues))
		for _, iss := range issues {
			if isGraphSortIneligible(iss) {
				continue
			}
			if sig, ok := riskMap[iss.ID]; ok {
				riskScores[iss.ID] = sig.CompositeRisk
			}
		}
	case SortETA:
		etaCtx := m.etaContext()
		if etaCtx == nil {
			return nil, nil
		}
		etaDays = make(map[string]float64, len(issues))
		for _, iss := range issues {
			if isGraphSortIneligible(iss) {
				continue
			}
			est := etaCtx.EstimateForIssue(iss, 1)
			if est.EstimatedDays > 0 && !est.ETADate.IsZero() {
				etaDays[iss.ID] = est.EstimatedDays
			}
		}
	}
	return riskScores, etaDays
}

func (m *Model) compareIssuesWithSortMaps(a, b model.Issue, riskScores, etaDays map[string]float64) bool {
	if a.ID == b.ID {
		return false
	}
	switch m.sortMode {
	case SortCreatedAsc:
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
	case SortCreatedDesc:
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
	case SortPriority:
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
	case SortUpdated:
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
	case SortTriage:
		aInelig := isGraphSortIneligible(a)
		bInelig := isGraphSortIneligible(b)
		if aInelig != bInelig {
			return !aInelig
		}
		if !aInelig {
			aScore, aOK := m.triageScores[a.ID]
			bScore, bOK := m.triageScores[b.ID]
			if aOK != bOK {
				return aOK
			}
			if aScore != bScore {
				return aScore > bScore
			}
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
	case SortUnblocks:
		aClosed := isClosedLikeStatus(a.Status)
		bClosed := isClosedLikeStatus(b.Status)
		if aClosed != bClosed {
			return !aClosed
		}
		if !aClosed {
			aUb := len(m.unblocksMap[a.ID])
			bUb := len(m.unblocksMap[b.ID])
			if aUb != bUb {
				return aUb > bUb
			}
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
	case SortRisk:
		aScore, aOK := riskScores[a.ID]
		bScore, bOK := riskScores[b.ID]
		if aOK != bOK {
			return aOK
		}
		if aOK && aScore != bScore {
			return aScore > bScore
		}
		aClosed := isClosedLikeStatus(a.Status)
		bClosed := isClosedLikeStatus(b.Status)
		if aClosed != bClosed {
			return !aClosed
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
	case SortETA:
		aDays, aOK := etaDays[a.ID]
		bDays, bOK := etaDays[b.ID]
		if aOK != bOK {
			return aOK
		}
		if aOK && aDays != bDays {
			return aDays < bDays
		}
		aClosed := isClosedLikeStatus(a.Status)
		bClosed := isClosedLikeStatus(b.Status)
		if aClosed != bClosed {
			return !aClosed
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
	default:
		aClosed := isClosedLikeStatus(a.Status)
		bClosed := isClosedLikeStatus(b.Status)
		if aClosed != bClosed {
			return !aClosed
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
	}
	return a.ID < b.ID
}

func (m *Model) compareIssuesByCurrentSort(a, b model.Issue) bool {
	riskScores, etaDays := m.buildSortDerivedMaps([]model.Issue{a, b})
	return m.compareIssuesWithSortMaps(a, b, riskScores, etaDays)
}

func (m *Model) sortIssuesByCurrentMode(issues []model.Issue) {
	if len(issues) <= 1 {
		return
	}
	riskScores, etaDays := m.buildSortDerivedMaps(issues)
	sort.Slice(issues, func(i, j int) bool {
		return m.compareIssuesWithSortMaps(issues[i], issues[j], riskScores, etaDays)
	})
}

// sortFilteredItems sorts the filtered items based on current sortMode (bv-3ita)
func (m *Model) sortFilteredItems(items []list.Item, issues []model.Issue) {
	if len(items) == 0 {
		return
	}

	riskScores, etaDays := m.buildSortDerivedMaps(issues)

	// Sort indices to keep items and issues in sync
	indices := make([]int, len(items))
	for i := range indices {
		indices[i] = i
	}

	sort.Slice(indices, func(i, j int) bool {
		iItem := items[indices[i]].(IssueItem)
		jItem := items[indices[j]].(IssueItem)
		return m.compareIssuesWithSortMaps(iItem.Issue, jItem.Issue, riskScores, etaDays)
	})

	// Reorder items and issues based on sorted indices and stamp derived Risk/ETA telemetry
	sortedItems := make([]list.Item, len(items))
	sortedIssues := make([]model.Issue, len(issues))
	for newIdx, oldIdx := range indices {
		it := items[oldIdx]
		if ii, ok := it.(IssueItem); ok {
			if riskScores != nil {
				if score, ok := riskScores[ii.Issue.ID]; ok && score > 0 {
					ii.RiskScore = score
					ii.HasRisk = true
				} else {
					ii.RiskScore = 0
					ii.HasRisk = false
				}
			}
			if etaDays != nil {
				if days, ok := etaDays[ii.Issue.ID]; ok && days > 0 {
					ii.ETADays = days
					ii.HasETA = true
				} else {
					ii.ETADays = 0
					ii.HasETA = false
				}
			} else {
				ii.ETADays = 0
				ii.HasETA = false
			}
			it = ii
		}
		sortedItems[newIdx] = it
		sortedIssues[newIdx] = issues[oldIdx]
	}
	copy(items, sortedItems)
	copy(issues, sortedIssues)
}

// applyRecipe applies a recipe's filters and sort to the current view
func (m *Model) applyRecipe(r *recipe.Recipe) {
	if r == nil {
		return
	}
	if err := r.Validate(); err != nil {
		m.statusMsg = "Recipe: " + err.Error()
		return
	}
	m.activeRecipe = r
	m.refreshRecipeMetrics()
	m.updateListDelegate()

	candidates := m.repoScopedIssues()
	filteredIssues, err := applyRecipeToIssues(candidates, m.analyzer, m.analysis, m.triageScores, r, m.analysisReferenceTime())
	if err != nil {
		m.statusMsg = "Recipe: " + err.Error()
		return
	}
	recipeIDs := make(map[string]bool, len(filteredIssues))
	filteredItems := make([]list.Item, 0, len(filteredIssues))
	for _, issue := range filteredIssues {
		recipeIDs[issue.ID] = true
		item := IssueItem{Issue: issue, DiffStatus: m.getDiffStatus(issue.ID), RepoPrefix: issueRepoKey(issue)}
		if m.analysis != nil {
			item.GraphScore = m.analysis.GetPageRankScore(issue.ID)
			item.Impact = m.analysis.GetCriticalPathScore(issue.ID)
		}
		filteredItems = append(filteredItems, m.itemWithTriage(item))
	}
	m.activeRecipeIssueIDs = recipeIDs

	if m.sortMode != SortDefault {
		m.sortFilteredItems(filteredItems, filteredIssues)
	}

	m.setListItems(filteredItems)
	m.syncBoardReadinessAndFullIssues()
	m.board.SetIssues(filteredIssues)
	// Update filter indicator before computing recipe insights so closed-filter scoping matches.
	m.currentFilter = "recipe:" + r.Name

	// Generate insights for graph view (for metric rankings and sorting)
	var recipeIns analysis.Insights
	if m.analysis != nil {
		recipeIns = m.generateModelInsights(m.analysis, len(filteredIssues))
	}
	if m.workspaceMode && m.activeRepos != nil {
		m.rebuildInsightsPanel()
	} else if m.analysis != nil {
		m.insightsPanel.SetInsights(m.generateModelInsights(m.analysis, len(m.issues)))
		m.insightsPanel.ClampSelections()
	}
	m.graphView.SetIssues(filteredIssues, &recipeIns)

	// Keep selection in bounds
	if visible := len(m.list.VisibleItems()); visible > 0 && m.list.Index() >= visible {
		m.list.Select(0)
	}
	m.syncListWhatIfBatch()
	m.updateListDelegate()
	m.refreshTreeViewIfActive()
	m.updateViewportContent()
}

// shortcutsSidebarGap is the number of extra columns the rendered shortcuts
// sidebar occupies beyond its content Width(). The body is sized down by the
// sidebar's content width PLUS this gap so that JoinHorizontal(body, sidebar)
// never exceeds m.width — otherwise the terminal wraps the overflow back into
// the panes (bv-3qi5 / issue #168).
//
// The sidebar's View() wraps its content in a lipgloss box with
// Width(s.width) and a RoundedBorder(). In lipgloss, Width() sets the *content*
// width and the border is drawn *outside* it, so the rendered sidebar is
// s.width + 2 cells wide (one border column on each side). The reserved column
// must therefore include those 2 border columns, hence gap = 2. (The earlier
// value of 0 left the joined layout 2 cells over the terminal width, so the
// sidebar still overflowed by its right border on a real TTY.)
const shortcutsSidebarGap = 2

// minMainContentWidth is the narrowest main body the layout will produce. When
// the terminal is too narrow to fit the shortcuts sidebar next to a body at
// least this wide, the sidebar is not drawn (see sidebarVisible) instead of
// overflowing the terminal.
const minMainContentWidth = 20

// sidebarVisible reports whether the shortcuts sidebar is both toggled on and
// actually drawn: it is suppressed when the terminal is too narrow to leave
// minMainContentWidth columns for the main body next to it (GH #209).
func (m *Model) sidebarVisible() bool {
	return m.showShortcutsSidebar &&
		m.width-(m.shortcutsSidebar.Width()+shortcutsSidebarGap) >= minMainContentWidth
}

// mainContentWidth returns the width available to the main body: list/detail
// panes and every full-screen view (board, graph, insights, actionable,
// history, tree, attention, flow matrix, label dashboard, sprint). When the
// shortcuts sidebar is visible it reserves the sidebar's column so the body is
// laid out into the remaining width instead of being drawn full-width and then
// overflowing once the sidebar is appended (#168, GH #209).
//
// It never returns less than a small floor so downstream sizing math stays
// positive on very narrow terminals.
func (m *Model) mainContentWidth() int {
	w := m.width
	if m.sidebarVisible() {
		w -= m.shortcutsSidebar.Width() + shortcutsSidebarGap
	}
	if w < minMainContentWidth {
		w = minMainContentWidth
	}
	return w
}

// applyContentSizing (re)computes the list, viewport, renderer, and auxiliary
// panel dimensions from the current m.width / m.height / m.isSplitView and the
// current shortcuts-sidebar visibility. It is the single sizing path shared by
// the WindowSizeMsg handler and the sidebar toggle so that opening/closing the
// sidebar reflows the body immediately (without waiting for a terminal resize)
// and never leaves the panes sized for a width the sidebar then overflows (#168).
func (m *Model) applyContentSizing() {
	bodyHeight := m.height - 1 // keep 1 row for footer
	if bodyHeight < 5 {
		bodyHeight = 5
	}

	// Width available to the main body, reserving the shortcuts sidebar column
	// when it is open (#168) so the body never overflows once the sidebar is
	// appended in View().
	contentWidth := m.mainContentWidth()

	if m.effectiveUnderlyingFocus() == focusFlowMatrix && m.flowDetailID != "" {
		m.viewport = viewport.New(contentWidth, bodyHeight)
		m.viewportContent = ""
		m.renderer.SetWidthWithTheme(contentWidth, m.theme)
	} else if m.treeDetailsSplitActive() {
		availWidth := contentWidth - 8
		if availWidth < 10 {
			availWidth = 10
		}
		treeInnerWidth := int(float64(availWidth) * m.splitPaneRatio)
		detailInnerWidth := availWidth - treeInnerWidth
		listHeight := bodyHeight - 4
		if listHeight < 3 {
			listHeight = 3
		}
		m.list.SetSize(treeInnerWidth, listHeight)
		m.viewport = viewport.New(detailInnerWidth, bodyHeight-2)
		m.viewportContent = ""
		m.renderer.SetWidthWithTheme(detailInnerWidth, m.theme)
	} else if m.isSplitView && !m.isTreeView {
		// Calculate dimensions accounting for 2 panels with borders(2)+padding(2) = 4 overhead each
		// Total overhead = 8
		availWidth := contentWidth - 8
		if availWidth < 10 {
			availWidth = 10
		}

		// Use configurable split ratio (default 0.4, adjustable via [ and ])
		listInnerWidth := int(float64(availWidth) * m.splitPaneRatio)
		detailInnerWidth := availWidth - listInnerWidth

		// listHeight fits header (1) + page line (1) inside a panel with Border (2)
		listHeight := bodyHeight - 4
		if listHeight < 3 {
			listHeight = 3
		}

		m.list.SetSize(listInnerWidth, listHeight)
		m.viewport = viewport.New(detailInnerWidth, bodyHeight-2) // Account for border
		m.viewportContent = ""

		m.renderer.SetWidthWithTheme(detailInnerWidth, m.theme)
	} else {
		listHeight := bodyHeight - 2
		if listHeight < 3 {
			listHeight = 3
		}
		m.list.SetSize(contentWidth, listHeight)
		m.viewport = viewport.New(contentWidth, bodyHeight-1)
		m.viewportContent = ""

		// Update renderer for full width
		m.renderer.SetWidthWithTheme(contentWidth, m.theme)
	}

	m.updateListDelegate()

	// Resize the full-screen views too. View() appends the shortcuts sidebar to
	// them as well, so they must use the reserved content width, not m.width,
	// or the joined line overflows the terminal (GH #209). View() re-applies
	// these sizes on every render; doing it here keeps key handling that reads
	// the panel dimensions between renders (paging, cursor visibility) in step
	// with a resize or sidebar toggle.
	m.labelDashboard.SetSize(contentWidth, bodyHeight)
	m.velocityComparison.SetSize(contentWidth, bodyHeight)
	m.insightsPanel.SetSize(contentWidth, bodyHeight)
	m.attentionView.SetSize(contentWidth, bodyHeight)
	m.flowMatrix.SetSize(contentWidth, bodyHeight)
	if m.treeDetailsSplitActive() {
		availWidth := contentWidth - 8
		if availWidth < 10 {
			availWidth = 10
		}
		treeInnerWidth := int(float64(availWidth) * m.splitPaneRatio)
		m.tree.SetSize(max(treeInnerWidth, 4), max(bodyHeight-2, 1))
	} else {
		m.tree.SetSize(contentWidth, bodyHeight)
	}
	m.graphView.SetSize(contentWidth, bodyHeight)
	m.board.SetSize(contentWidth, bodyHeight)
	m.actionableView.SetSize(contentWidth, m.height-2)
	m.historyView.SetSize(contentWidth, bodyHeight)
	if m.isSprintView && m.selectedSprint != nil {
		// The sprint dashboard is pre-rendered at its width.
		m.sprintViewText = m.renderSprintDashboard()
	}
	m.updateViewportContent()
}

// recalculateSplitPaneSizes updates list and viewport dimensions after pane ratio changes
func (m *Model) recalculateSplitPaneSizes() {
	if !m.isSplitView && !m.treeDetailsSplitActive() {
		return
	}

	bodyHeight := m.height - 1
	if bodyHeight < 5 {
		bodyHeight = 5
	}

	// Calculate dimensions accounting for 2 panels with borders(2)+padding(2) = 4 overhead each.
	// Reserve the shortcuts sidebar column when it is open (#168) so the joined
	// body+sidebar fits the terminal.
	availWidth := m.mainContentWidth() - 8
	if availWidth < 10 {
		availWidth = 10
	}

	listInnerWidth := int(float64(availWidth) * m.splitPaneRatio)
	detailInnerWidth := availWidth - listInnerWidth

	listHeight := bodyHeight - 4
	if listHeight < 3 {
		listHeight = 3
	}

	m.list.SetSize(listInnerWidth, listHeight)
	if m.treeDetailsSplitActive() {
		m.tree.SetSize(max(listInnerWidth, 4), max(bodyHeight-2, 1))
	}
	m.viewport = viewport.New(detailInnerWidth, bodyHeight-2)
	m.viewportContent = ""
	m.renderer.SetWidthWithTheme(detailInnerWidth, m.theme)
	m.updateViewportContent()
}

// listChromeLines returns the number of non-row lines rendered above the first
// list row, in the currently-active layout. It is the single source of truth
// shared by the renderers' geometry and handleLeftClick's click->row mapping
// (bv-164), so the two can never drift.
//
// The lines accounted for, top to bottom, are:
//
//	+1  panel top border        — split view only (rounded-border panel; the
//	                              mobile/single-column view has no border).
//	+1  column header           — the "TYPE PRI STATUS ..." line that both
//	                              renderSplitView and renderListWithHeader draw
//	                              before m.list.View(). It is clamped to a single
//	                              line (MaxHeight(1)) so it cannot wrap on a
//	                              narrow pane and is therefore always exactly 1.
//	+1  list title/filter bar   — bubbles' list.View() always emits a leading
//	                              title/filter section when
//	                              showTitle || (showFilter && filteringEnabled).
//	                              This list sets ShowTitle(false) but keeps the
//	                              default ShowFilter(true) + FilteringEnabled(true)
//	                              (the "/" search input must stay available), so
//	                              the guard is true and a 1-line section is always
//	                              rendered — blank when not actively filtering,
//	                              the single-line FilterInput while typing — even
//	                              though titleView() returns "". JoinVertical
//	                              still renders it as one line.
//
// Mirroring bubbles' exact guard (list.go View): the filter-bar term is only
// added when that condition holds, so disabling filtering later would
// automatically drop it without touching this math.
func (m *Model) listChromeLines() int {
	lines := 1 // column header (clamped to 1 line; never wraps)
	if m.isSplitView {
		lines++ // top border of the rounded-border list panel
	}
	if m.list.ShowTitle() || (m.list.ShowFilter() && m.list.FilteringEnabled()) {
		lines++ // bubbles' always-present leading title/filter bar line
	}
	return lines
}

// handleLeftClick maps a left-click at terminal cell (x, y) to a focus change
// and/or row selection in the currently-rendered view (bv-162, bv-164).
//
// The mapping mirrors the geometry produced by View(). The number of non-row
// lines above the first list row is computed once by listChromeLines() so the
// click math and the renderers share a single source of truth:
//
//   - Split view (m.isSplitView): the list panel is drawn on the left wrapped
//     in a rounded-border panel of total width listInnerWidth+4 (1 border + 1
//     style-content padding column on each side, with the list rendered at
//     listInnerWidth). A click with x inside that span focuses the list; any
//     other x focuses the detail panel. Within the list panel the lines above
//     the first row are: the top border, the column header, and the list's
//     always-present title/filter bar (listChromeLines() == 3), so the clicked
//     row offset is y-listChromeLines() relative to the first row of the
//     current pagination page.
//
//   - Mobile / single-column list view (renderListWithHeader): no border, so
//     the lines above the first row are the column header and the filter bar
//     (listChromeLines() == 2).
//
// Both headers are clamped to one line, so the offset is constant across wide
// and narrow terminals (previously a narrow pane wrapped the header, shifting
// every row down by an extra line — the off-by-two part of bv-164).
//
// For the absolute item index we add the current page's starting offset
// (Paginator.Page * Paginator.PerPage), exactly the same slice start that
// list.populatedView() uses to render the page.
//
// Modes other than the list (board, tree, graph, insights, history, sprint,
// flow-matrix) are full-screen single panels with their own internal layout;
// they are already focused, so a click there is treated as a no-op rather than
// guessing at their internal geometry. The viewer stays read-only.
func (m *Model) handleLeftClick(x, y int) *Model {
	if m.snapshotInitPending && m.snapshot == nil {
		return m
	}
	if x < 0 || y < 0 || y >= m.height-1 || x >= m.mainContentWidth() {
		return m
	}
	// Ignore clicks while any overlay/modal is up: the main list isn't drawn,
	// so there is nothing meaningful to focus or select.
	if m.showQuitConfirm || m.showAgentPrompt || m.showCassModal ||
		m.showUpdateModal || m.showLabelHealthDetail || m.showLabelGraphAnalysis ||
		m.showLabelDrilldown || m.showAlertsPanel || m.showTimeTravelPrompt ||
		m.showRecipePicker || m.showRepoPicker || m.showLabelPicker ||
		m.showHelp || m.showTutorial {
		return m
	}

	// Full-screen single-panel views: nothing to re-focus (already focused),
	// and their internal layouts aren't inverted here. No-op, read-only.
	if m.focused == focusInsights || m.focused == focusFlowMatrix ||
		m.focused == focusTree || m.isGraphView || m.isBoardView ||
		m.isActionableView || m.isHistoryView || m.isSprintView ||
		m.focused == focusLabelDashboard || m.focused == focusAttention ||
		m.focused == focusVelocityComparison || m.showVelocityComparison {
		return m
	}

	// selectListRow selects the list item at rowOffset within the current page
	// and syncs the detail pane when in split view. Out-of-range clicks (e.g.
	// the page-indicator line or empty padding rows) are ignored.
	selectListRow := func(rowOffset int) {
		if rowOffset < 0 {
			return
		}
		total := len(m.list.VisibleItems())
		if total == 0 {
			return
		}
		perPage := m.list.Paginator.PerPage
		if perPage <= 0 {
			perPage = 1
		}
		page := m.listIndexInBounds() / perPage
		start := page * perPage
		idx := start + rowOffset
		if idx < 0 || idx >= total || idx >= start+perPage {
			return
		}
		m.selectListIndex(idx)
		if m.isSplitView {
			m.updateViewportContent()
		}
	}

	if m.isSplitView {
		// Total width of the bordered list panel: list rendered at
		// listInnerWidth, wrapped by a style of Width(listInnerWidth+2) plus a
		// 1-cell rounded border on each side => listInnerWidth+4 total.
		listPanelWidth := m.list.Width() + 4
		if x < listPanelWidth {
			m.focused = focusList
			// Lines above the first row: border + header + list filter bar.
			selectListRow(y - m.listChromeLines())
		} else {
			m.focused = focusDetail
		}
		return m
	}

	// Single-column mobile list view. Only meaningful when the list (not the
	// detail viewport) is showing.
	if !m.showDetails {
		m.focused = focusList
		// Lines above the first row: header + list filter bar (no border).
		selectListRow(y - m.listChromeLines())
	}
	return m
}

func (m *Model) setViewportContent(content string) {
	if content == m.viewportContent {
		return
	}
	m.viewport.SetContent(content)
	m.viewportContent = content
}

func (m *Model) updateViewportContent() {
	selectedItem := m.list.SelectedItem()
	if m.flowDetailID != "" && m.effectiveUnderlyingFocus() == focusFlowMatrix {
		issue := m.issueMap[m.flowDetailID]
		if issue == nil {
			m.setViewportContent("Issue no longer available")
			return
		}
		selectedItem = m.itemWithTriage(IssueItem{Issue: *issue})
	} else if m.isTreeView {
		sel := m.tree.SelectedIssue()
		if sel == nil {
			selectedItem = nil
		} else {
			resolved := m.resolveLiveIssue(sel.ID, sel)
			if resolved == nil {
				selectedItem = nil
			} else {
				item := IssueItem{
					Issue:      *resolved,
					DiffStatus: m.getDiffStatus(resolved.ID),
					RepoPrefix: issueRepoKey(*resolved),
				}
				if m.analysis != nil {
					item.GraphScore = m.analysis.GetPageRankScore(resolved.ID)
					item.Impact = m.analysis.GetCriticalPathScore(resolved.ID)
				}
				selectedItem = m.itemWithTriage(item)
			}
		}
	}
	if selectedItem == nil {
		if m.timeTravelMode && m.timeTravelDiff != nil {
			var emptySB strings.Builder
			m.appendTimeTravelOverviewMarkdown(&emptySB)
			if rendered, err := m.renderer.Render(emptySB.String()); err == nil {
				m.setViewportContent(rendered)
			} else {
				m.setViewportContent(emptySB.String())
			}
			return
		}
		m.setViewportContent("No issues selected")
		return
	}
	if group, ok := selectedItem.(IssueGroupItem); ok {
		m.setViewportContent(fmt.Sprintf("%s · %d issues\nPress Enter to expand or collapse this group.", group.Key, group.Count))
		return
	}

	// Safe type assertion
	issueItem, ok := selectedItem.(IssueItem)
	if !ok {
		m.setViewportContent("Error: invalid item type")
		return
	}
	item := issueItem.Issue

	var sb strings.Builder

	if m.updateAvailable {
		sb.WriteString(fmt.Sprintf("⭐ **Update Available:** [%s](%s)\n\n", m.updateTag, m.updateURL))
	}

	// Title Block
	sb.WriteString(fmt.Sprintf("# %s %s\n", GetTypeIconMD(string(item.IssueType)), item.Title))

	// Meta Table
	sb.WriteString("| ID | Status | Priority | Assignee | Created |\n|---|---|---|---|---|\n")
	sb.WriteString(fmt.Sprintf("| **%s** | **%s** | %s | @%s | %s |\n\n",
		item.ID,
		strings.ToUpper(string(item.Status)),
		GetPriorityIcon(item.Priority),
		item.Assignee,
		item.CreatedAt.Format("2006-01-02"),
	))
	if item.DueDate != nil {
		sb.WriteString(fmt.Sprintf("**Due:** %s\n\n", item.DueDate.Format("2006-01-02")))
	}
	if item.DeferUntil != nil {
		sb.WriteString(fmt.Sprintf("**Deferred Until:** %s\n\n", item.DeferUntil.Format("2006-01-02")))
	}
	if item.ExternalRef != nil && *item.ExternalRef != "" {
		sb.WriteString(fmt.Sprintf("**External Ref:** `%s`\n\n", *item.ExternalRef))
	}
	if strings.TrimSpace(item.SourceRepo) != "" {
		sb.WriteString(fmt.Sprintf("**Repo:** `%s`\n\n", strings.TrimSpace(item.SourceRepo)))
	}
	if item.EstimatedMinutes != nil && *item.EstimatedMinutes > 0 {
		sb.WriteString(fmt.Sprintf("**Estimate:** %s\n\n", formatEstimateDuration(*item.EstimatedMinutes)))
	}
	if strings.TrimSpace(item.CreatedBy) != "" {
		sb.WriteString(fmt.Sprintf("**Created By:** @%s\n\n", strings.TrimSpace(item.CreatedBy)))
	}
	if strings.TrimSpace(item.CloseReason) != "" {
		sb.WriteString(fmt.Sprintf("**Close Reason:** %s\n\n", strings.TrimSpace(item.CloseReason)))
	}

	// Labels (bv-f103 fix: display labels in detail view)
	if len(item.Labels) > 0 {
		sb.WriteString(fmt.Sprintf("**Labels:** %s\n\n", strings.Join(item.Labels, ", ")))
	}
	if !isClosedLikeStatus(item.Status) && !item.Status.IsTombstone() && !item.IsTemplate && !item.Pinned && item.Status != model.StatusPinned && !item.Ephemeral {
		if r := m.exportReadiness(); r != nil && r.IsNotReady(item.ID) {
			sb.WriteString("**Readiness:** `[not-ready]` _(excluded from claim recommendations by `BV_ROBOT_NOT_READY_LABELS`)_\n\n")
		}
	}

	// Live CASS session hint from existing debounced prefetch cache (Micro-Win A + P16A-12)
	if m.cassCorrelator != nil {
		if cached := m.cassCorrelator.GetCached(item.ID); cached != nil && len(cached.Results) > 0 {
			count := cached.ResultCount
			if count < len(cached.Results) {
				count = len(cached.Results)
			}
			sb.WriteString(fmt.Sprintf("**🤖 Agent Sessions:** %d correlated cass session(s) — press `V` to preview\n\n", count))
		}
	}

	// Time-Travel Field-Level Diff, Removed Issues, & Cycle Deltas (W29-1)
	if m.timeTravelMode && m.timeTravelDiff != nil {
		m.appendTimeTravelIssueDiffMarkdown(&sb, item.ID)
	}
	if names := recipeMetricNames(m.activeRecipe); len(names) > 0 {
		sb.WriteString("### Recipe Metrics\n\n")
		for _, name := range names {
			if value, ok := m.recipeMetricValues[name][item.ID]; ok {
				fmt.Fprintf(&sb, "- **%s:** %.5g\n", name, value)
			} else {
				fmt.Fprintf(&sb, "- **%s:** unavailable\n", name)
			}
		}
		if m.activeRecipe != nil && m.activeRecipe.View.ShowMetrics {
			prScore := m.analysis.GetPageRankScore(item.ID)
			bwScore := m.analysis.GetBetweennessScore(item.ID)
			cpDepth := m.analysis.GetCriticalPathScore(item.ID)
			activeBlk, _ := m.countIssueBlockers(item)
			unblocksCnt := m.countActiveDependents(item.ID)
			fmt.Fprintf(&sb, "- **PageRank:** %.4f\n", prScore)
			fmt.Fprintf(&sb, "- **Betweenness:** %.4f\n", bwScore)
			fmt.Fprintf(&sb, "- **Blockers / Unblocks:** %d active blockers • %d unblocks\n", activeBlk, unblocksCnt)
			fmt.Fprintf(&sb, "- **Critical Path Depth:** %.0f\n", cpDepth)
		}
		sb.WriteString("\n")
	}

	// Triage Insights (bv-151) + Priority Misalignment Reasoning & Risk Signals (W28-2)
	repoScoped := m.workspaceMode && m.activeRepos != nil
	var scopeAn *analysis.Analyzer
	var scopeStats *analysis.GraphStats
	var etaCtx *analysis.ETAContext
	var scopeWhatIf *analysis.WhatIfResult
	if !isClosedLikeStatus(item.Status) {
		scopeAn, scopeStats, etaCtx = m.activeScopeAnalysis()
		if scopeAn != nil && scopeStats != nil {
			scopeWhatIf = scopeAn.ComputeWhatIf(item.ID, scopeStats)
		}
	}

	containsHiddenRepoID := func(text string) bool {
		if !repoScoped || text == "" {
			return false
		}
		isIDChar := func(b byte) bool {
			return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' || b == '.'
		}
		for i := range m.issues {
			iss := &m.issues[i]
			if iss.ID == "" {
				continue
			}
			rk := issueRepoKey(*iss)
			if rk == "" || m.activeRepos[rk] {
				continue
			}
			start := 0
			for {
				idx := strings.Index(text[start:], iss.ID)
				if idx < 0 {
					break
				}
				abs := start + idx
				end := abs + len(iss.ID)
				leftOK := abs == 0 || !isIDChar(text[abs-1])
				rightOK := end == len(text) || !isIDChar(text[end])
				if leftOK && rightOK {
					return true
				}
				start = abs + 1
			}
		}
		return false
	}

	var detailPrioHint *analysis.PriorityRecommendation
	var detailPrioReasons []string
	var detailRisk analysis.RiskSignals
	hasDetailRisk := false
	if !isClosedLikeStatus(item.Status) {
		activeHints := m.activeScopePriorityHints()
		if h := activeHints[item.ID]; h != nil && h.SuggestedPriority != item.Priority {
			detailPrioHint = h
			for _, r := range h.Reasoning {
				if !containsHiddenRepoID(r) {
					detailPrioReasons = append(detailPrioReasons, r)
				}
			}
		}
		riskStats := m.analysis
		if repoScoped && scopeStats != nil {
			riskStats = scopeStats
		}
		if riskStats != nil {
			depMap := make(map[string]model.Issue, len(item.Dependencies)+1)
			depMap[item.ID] = item
			for _, dep := range item.Dependencies {
				if dep == nil || dep.DependsOnID == "" {
					continue
				}
				if blk := m.issueMap[dep.DependsOnID]; blk != nil {
					if repoScoped {
						if rk := issueRepoKey(*blk); rk != "" && !m.activeRepos[rk] {
							continue
						}
					}
					depMap[blk.ID] = *blk
				}
			}
			var readiness *model.ReadinessIndex
			if repoScoped && scopeAn != nil {
				readiness = scopeAn.Readiness()
			} else if m.analyzer != nil {
				readiness = m.analyzer.Readiness()
			}
			detailRisk = analysis.ComputeRiskSignalsWithReadiness(&item, riskStats, depMap, readiness, m.analysisReferenceTime(), analysis.DefaultRiskWeights())
			hasDetailRisk = detailRisk.CompositeRisk > 0.25 || detailRisk.CrossRepoRisk > 0 || detailRisk.FanVariance > 0.3 || detailRisk.ActivityChurn > 0.3
		}
	}

	triageUnblocksCount := issueItem.UnblocksCount
	triageIsBlocker := issueItem.IsBlocker
	triageReason := issueItem.TriageReason
	triageReasons := issueItem.TriageReasons
	if repoScoped {
		if scopeWhatIf != nil {
			triageUnblocksCount = scopeWhatIf.Delta.DirectUnblocks
		} else {
			triageUnblocksCount = 0
		}
		triageIsBlocker = issueItem.IsBlocker && triageUnblocksCount > 0

		isStaleUnblocksReason := func(r string) bool {
			return containsHiddenRepoID(r) || strings.Contains(r, "Unblocks ") || strings.Contains(r, "unblocks ")
		}
		var scopedUnblocksLine string
		if triageUnblocksCount > 0 && scopeWhatIf != nil && len(scopeWhatIf.Delta.UnblockedIssueIDs) > 0 {
			shown := scopeWhatIf.Delta.UnblockedIssueIDs
			if len(shown) > 3 {
				shown = shown[:3]
			}
			scopedUnblocksLine = fmt.Sprintf("🔓 Unblocks %d item(s): %s", triageUnblocksCount, strings.Join(shown, ", "))
		}
		filteredReasons := make([]string, 0, len(issueItem.TriageReasons))
		addedScopedUnblocks := false
		for _, r := range issueItem.TriageReasons {
			if isStaleUnblocksReason(r) {
				if scopedUnblocksLine != "" && !addedScopedUnblocks && (strings.Contains(r, "Unblocks ") || strings.Contains(r, "unblocks ")) {
					filteredReasons = append(filteredReasons, scopedUnblocksLine)
					addedScopedUnblocks = true
				}
				continue
			}
			filteredReasons = append(filteredReasons, r)
		}
		triageReasons = filteredReasons
		if isStaleUnblocksReason(triageReason) {
			if scopedUnblocksLine != "" && (strings.Contains(triageReason, "Unblocks ") || strings.Contains(triageReason, "unblocks ")) {
				triageReason = scopedUnblocksLine
			} else if len(triageReasons) > 0 {
				triageReason = triageReasons[0]
			} else {
				triageReason = ""
			}
		}
	}

	if issueItem.TriageScore > 0 || triageReason != "" || triageUnblocksCount > 0 || issueItem.IsQuickWin || triageIsBlocker || detailPrioHint != nil || hasDetailRisk {
		sb.WriteString("### 🎯 Triage Insights\n")

		// Score with visual indicator
		if issueItem.TriageScore > 0 {
			scoreIcon := "🔵"
			if issueItem.TriageScore >= 0.7 {
				scoreIcon = "🔴"
			} else if issueItem.TriageScore >= 0.4 {
				scoreIcon = "🟠"
			}
			sb.WriteString(fmt.Sprintf("- **Triage Score:** %s %.2f/1.00\n", scoreIcon, issueItem.TriageScore))
		}

		// Priority Misalignment Hint + Reasoning
		if detailPrioHint != nil {
			arrow := "↓"
			if detailPrioHint.Direction == "increase" {
				arrow = "↑"
			}
			reasonTxt := ""
			if len(detailPrioReasons) > 0 {
				reasonTxt = " — " + strings.Join(detailPrioReasons[:min(2, len(detailPrioReasons))], "; ")
			}
			sb.WriteString(fmt.Sprintf("- **Priority Hint:** %s Suggest **P%d → P%d** (%.0f%% conf)%s\n",
				arrow, detailPrioHint.CurrentPriority, detailPrioHint.SuggestedPriority, detailPrioHint.Confidence*100, reasonTxt))
		}

		// Operational Risk Signals Breakdown
		if hasDetailRisk {
			var subParts []string
			if detailRisk.FanVariance > 0 {
				subParts = append(subParts, fmt.Sprintf("fan %.0f%%", detailRisk.FanVariance*100))
			}
			if detailRisk.ActivityChurn > 0 {
				subParts = append(subParts, fmt.Sprintf("churn %.0f%%", detailRisk.ActivityChurn*100))
			}
			if detailRisk.CrossRepoRisk > 0 {
				subParts = append(subParts, fmt.Sprintf("cross-repo %.0f%%", detailRisk.CrossRepoRisk*100))
			}
			if detailRisk.StatusRisk > 0 {
				subParts = append(subParts, fmt.Sprintf("status %.0f%%", detailRisk.StatusRisk*100))
			}
			riskLine := fmt.Sprintf("- **⚠️ Risk Signals:** %.0f%%", detailRisk.CompositeRisk*100)
			if detailRisk.Explanation != "" {
				riskLine += " — " + detailRisk.Explanation
			}
			if len(subParts) > 0 {
				riskLine += " (" + strings.Join(subParts, " • ") + ")"
			}
			sb.WriteString(riskLine + "\n")
		}

		// Special flags
		if issueItem.IsQuickWin {
			sb.WriteString("- **⭐ Quick Win** — Low effort, high impact opportunity\n")
		}
		if triageIsBlocker {
			sb.WriteString("- **🔴 Critical Blocker** — Completing this unblocks significant downstream work\n")
		}

		// Unblocks count
		if triageUnblocksCount > 0 {
			sb.WriteString(fmt.Sprintf("- **🔓 Unblocks:** %d downstream items when completed\n", triageUnblocksCount))
		}

		// Primary reason
		if triageReason != "" {
			sb.WriteString(fmt.Sprintf("- **Primary Reason:** %s\n", triageReason))
		}

		// All reasons (if multiple)
		if len(triageReasons) > 1 {
			sb.WriteString("- **All Reasons:**\n")
			for _, reason := range triageReasons {
				sb.WriteString(fmt.Sprintf("  - %s\n", reason))
			}
		}

		// Adaptive triage feedback status
		if fb := m.feedbackSummary; fb != nil && fb.TotalEvents > 0 {
			state := fmt.Sprintf("collecting %d/%d", fb.TotalEvents, fb.MinSamples)
			if fb.Applied {
				state = "adaptive weights active"
			}
			sb.WriteString(fmt.Sprintf("- **Feedback Tuning:** %s (%d accepted / %d ignored • `+` accept / `-` ignore)\n",
				state, fb.AcceptedCount, fb.IgnoredCount))
		}

		sb.WriteString("\n")
	}

	// Search Scores (hybrid mode)
	if m.semanticSearchEnabled && m.semanticHybridEnabled && issueItem.SearchScoreSet && m.list.FilterState() != list.Unfiltered {
		sb.WriteString("### 🔎 Search Scores\n")
		sb.WriteString(fmt.Sprintf("- **Hybrid Score:** %.3f\n", issueItem.SearchScore))
		sb.WriteString(fmt.Sprintf("- **Text Score:** %.3f\n", issueItem.SearchTextScore))
		if len(issueItem.SearchComponents) > 0 {
			sb.WriteString("- **Components:**\n")
			order := []string{"pagerank", "status", "impact", "priority", "recency"}
			for _, key := range order {
				if val, ok := issueItem.SearchComponents[key]; ok {
					sb.WriteString(fmt.Sprintf("  - %s: %.3f\n", key, val))
				}
			}
		}
		sb.WriteString("\n")
	}

	// Graph Analysis (using thread-safe accessors, repo-scoped when workspace repo filter active)
	detailStats := m.analysis
	if repoScoped && scopeStats != nil {
		detailStats = scopeStats
	}
	pr := detailStats.GetPageRankScore(item.ID)
	bt := detailStats.GetBetweennessScore(item.ID)
	imp := detailStats.GetCriticalPathScore(item.ID)
	ev := detailStats.GetEigenvectorScore(item.ID)
	hub := detailStats.GetHubScore(item.ID)
	auth := detailStats.GetAuthorityScore(item.ID)

	sb.WriteString("### Graph Analysis\n")
	sb.WriteString(fmt.Sprintf("- **Impact Depth**: %.0f (downstream chain length)\n", imp))
	sb.WriteString(fmt.Sprintf("- **Centrality**: PR %.4f • BW %.4f • EV %.4f\n", pr, bt, ev))
	sb.WriteString(fmt.Sprintf("- **Flow Role**: Hub %.4f • Authority %.4f\n\n", hub, auth))

	// Description
	if item.Description != "" {
		sb.WriteString("### Description\n")
		sb.WriteString(item.Description + "\n\n")
	}

	// What-If Impact & ETA Forecast (open issues only, placed below Description so
	// primary issue prose remains above the fold on compact split-view terminals)
	if !isClosedLikeStatus(item.Status) {
		whatIf := scopeWhatIf
		var eta analysis.ETAEstimate
		hasETA := false
		if etaCtx != nil && !item.IsTemplate && !item.Pinned && item.Status != model.StatusPinned && !item.Ephemeral {
			eta = etaCtx.EstimateForIssue(item, 1)
			hasETA = eta.EstimatedDays > 0 && !eta.ETADate.IsZero()
		}
		hasWhatIf := whatIf != nil && (whatIf.Delta.DirectUnblocks > 0 || whatIf.Delta.TransitiveUnblocks > 0)
		if hasWhatIf || hasETA {
			sb.WriteString("### 🔮 What-If & Forecast\n")
			if hasWhatIf {
				unblockSummary := fmt.Sprintf("**+%d direct**", whatIf.Delta.DirectUnblocks)
				if whatIf.Delta.TransitiveUnblocks > whatIf.Delta.DirectUnblocks {
					unblockSummary += fmt.Sprintf(" (**+%d total** transitive)", whatIf.Delta.TransitiveUnblocks)
				}
				sb.WriteString(fmt.Sprintf("- **If Closed:** Unblocks %s", unblockSummary))
				if len(whatIf.Delta.UnblockedIssueIDs) > 0 {
					shown := whatIf.Delta.UnblockedIssueIDs
					if len(shown) > 5 {
						shown = shown[:5]
					}
					totalDirect := max(whatIf.Delta.DirectUnblocks, len(whatIf.Delta.UnblockedIssueIDs))
					extra := ""
					if totalDirect > len(shown) {
						extra = fmt.Sprintf(" (+%d more)", totalDirect-len(shown))
					}
					sb.WriteString(fmt.Sprintf(" → %s%s", strings.Join(shown, ", "), extra))
				}
				sb.WriteString("\n")
				if whatIf.Delta.EstimatedDaysSaved > 0 {
					sb.WriteString(fmt.Sprintf("- **Schedule Impact:** Est. %.1f days saved", whatIf.Delta.EstimatedDaysSaved))
					if whatIf.Delta.ParallelizationGain != nil && *whatIf.Delta.ParallelizationGain > 0 {
						sb.WriteString(fmt.Sprintf(" (+%d parallel tracks)", *whatIf.Delta.ParallelizationGain))
					}
					sb.WriteString("\n")
				}
			}
			if hasETA {
				confPct := int(eta.Confidence*100 + 0.5)
				sb.WriteString(fmt.Sprintf("- **ETA Forecast:** %s (~%.1fd • range %s–%s • %d%% confidence)\n",
					eta.ETADate.Format("2006-01-02"),
					eta.EstimatedDays,
					eta.ETADateLow.Format("Jan 2"),
					eta.ETADateHigh.Format("Jan 2"),
					confPct))
			}
			sb.WriteString("\n")
		}
	}

	// Structural Graph Metrics (Active K-Core, Active Schedule Slack, Active Cut Vertex) —
	// suppressed for closed/tombstoned issues and placed below Description so primary issue
	// prose remains above the fold on compact terminals.
	structStats := detailStats
	if structStats != nil && structStats.IsPhase2Ready() && !isClosedLikeStatus(item.Status) {
		structParts := make([]string, 0, 3)
		if coreMap := structStats.ActiveCoreNumber(); coreMap != nil {
			if kcore, ok := coreMap[item.ID]; ok && kcore > 0 {
				structParts = append(structParts, fmt.Sprintf("**K-Core:** `%d`", kcore))
			}
		}
		if len(structStats.Cycles()) == 0 {
			if slackMap := structStats.ActiveSlack(); slackMap != nil {
				if sl, ok := slackMap[item.ID]; ok {
					structParts = append(structParts, fmt.Sprintf("**Slack:** `%.1f`", sl))
				}
			}
		}
		for _, ap := range structStats.ActiveArticulationPoints() {
			if ap == item.ID {
				structParts = append(structParts, "**Cut Vertex:** ⚠ Articulation Point")
				break
			}
		}
		if len(structParts) > 0 {
			sb.WriteString("### 🧭 Structural Metrics\n")
			sb.WriteString("- " + strings.Join(structParts, " • ") + "\n\n")
		}
	}

	// Design Notes
	if item.Design != "" {
		sb.WriteString("### Design Notes\n")
		sb.WriteString(item.Design + "\n\n")
	}

	// Acceptance Criteria
	if item.AcceptanceCriteria != "" {
		sb.WriteString("### Acceptance Criteria\n")
		sb.WriteString(item.AcceptanceCriteria + "\n\n")
	}

	// Notes
	if item.Notes != "" {
		sb.WriteString("### Notes\n")
		sb.WriteString(item.Notes + "\n\n")
	}

	// Transitive Root-Blocker Chain ("Start Here") for blocked active issues
	if !isClosedLikeStatus(item.Status) && m.analyzer != nil {
		if chain := m.analyzer.GetBlockerChain(item.ID); chain != nil && chain.IsBlocked && (len(chain.RootBlockers) > 0 || chain.HasCycle) {
			blockerVisible := func(id string) bool {
				if m.workspaceMode && m.activeRepos != nil {
					iss, ok := m.issueMap[id]
					if !ok || iss == nil {
						return false
					}
					if rk := issueRepoKey(*iss); rk != "" && !m.activeRepos[rk] {
						return false
					}
				}
				if m.candidateIDs != nil {
					if _, ok := m.issueMap[id]; !ok {
						return false
					}
				}
				return true
			}
			visibleRoots := make([]analysis.BlockerChainEntry, 0, len(chain.RootBlockers))
			for _, rb := range chain.RootBlockers {
				if blockerVisible(rb.ID) {
					visibleRoots = append(visibleRoots, rb)
				}
			}
			hiddenRoots := len(chain.RootBlockers) - len(visibleRoots)
			visibleCycleIDs := make([]string, 0, len(chain.CycleIDs))
			for _, cid := range chain.CycleIDs {
				if blockerVisible(cid) {
					visibleCycleIDs = append(visibleCycleIDs, cid)
				}
			}
			if len(visibleRoots) > 0 || chain.HasCycle || hiddenRoots > 0 {
				if len(visibleRoots) > 0 && !(m.effectiveUnderlyingFocus() == focusFlowMatrix && m.flowDetailID != "") {
					sb.WriteString("### 🎯 Start Here: Root Blockers (press B to jump)\n")
				} else {
					sb.WriteString("### 🎯 Start Here: Root Blockers\n")
				}
				if chain.ChainLength > 0 {
					fmt.Fprintf(&sb, "- **Chain:** %d upstream blocker(s)\n", chain.ChainLength)
				}
				if chain.HasCycle {
					cycleHint := "dependency cycle detected"
					if len(visibleCycleIDs) > 0 {
						cycleHint = fmt.Sprintf("dependency cycle involving %s", strings.Join(visibleCycleIDs, ", "))
					}
					fmt.Fprintf(&sb, "- ⚠ **Warning:** %s\n", cycleHint)
				}
				maxRoots := 5
				shown := visibleRoots
				if len(shown) > maxRoots {
					shown = shown[:maxRoots]
				}
				for _, rb := range shown {
					actionTag := "withheld"
					switch {
					case rb.NotReady:
						actionTag = "not-ready"
					case rb.Actionable:
						actionTag = "actionable now"
					}
					depthTag := ""
					if rb.Depth > 1 {
						depthTag = fmt.Sprintf(", depth %d", rb.Depth)
					}
					if rb.Status == "missing" {
						fmt.Fprintf(&sb, "- ▶ **%s** (missing • %s%s) — %s\n",
							rb.ID, actionTag, depthTag, truncateRunesHelper(rb.Title, 48, "..."))
					} else {
						fmt.Fprintf(&sb, "- ▶ **%s** (P%d • %s • %s%s) — %s\n",
							rb.ID, rb.Priority, rb.Status, actionTag, depthTag, truncateRunesHelper(rb.Title, 48, "..."))
					}
				}
				if len(visibleRoots) > maxRoots {
					fmt.Fprintf(&sb, "- *…and %d more root blocker(s)*\n", len(visibleRoots)-maxRoots)
				}
				if hiddenRoots > 0 {
					fmt.Fprintf(&sb, "- *…and %d out-of-scope upstream blocker(s)*\n", hiddenRoots)
				}
				sb.WriteString("\n")
			}
		}
	}

	// Dependency Graph (Tree) + Active/Resolved Blocker Summary
	if len(item.Dependencies) > 0 {
		activeBlk, resolvedBlk := m.countIssueBlockers(item)
		if activeBlk+resolvedBlk > 0 {
			sb.WriteString(fmt.Sprintf("### Blocking Dependencies (%d active, %d resolved)\n", activeBlk, resolvedBlk))
			seenDep := make(map[string]bool, len(item.Dependencies))
			hiddenActive, hiddenResolved := 0, 0
			for _, dep := range item.Dependencies {
				if dep == nil || !dep.Type.IsBlocking() || dep.DependsOnID == "" || seenDep[dep.DependsOnID] {
					continue
				}
				seenDep[dep.DependsOnID] = true
				unsatisfied := m.isIssueBlockerUnsatisfied(item.ID, dep.DependsOnID)
				stateTag := "resolved"
				if unsatisfied {
					stateTag = "active"
				}
				blk := m.issueMap[dep.DependsOnID]
				if m.workspaceMode && m.activeRepos != nil {
					hidden := blk == nil
					if !hidden {
						if rk := issueRepoKey(*blk); rk != "" && !m.activeRepos[rk] {
							hidden = true
						}
					}
					if hidden {
						if unsatisfied {
							hiddenActive++
						} else {
							hiddenResolved++
						}
						continue
					}
				}
				if blk != nil {
					fmt.Fprintf(&sb, "- %s **%s** (%s) — *%s* (%s)\n",
						GetStatusIcon(string(blk.Status)), blk.ID, blk.Status, stateTag, truncateRunesHelper(blk.Title, 48, "..."))
				} else {
					fmt.Fprintf(&sb, "- ❓ **%s** — *%s*\n", dep.DependsOnID, stateTag)
				}
			}
			if hiddenActive+hiddenResolved > 0 {
				fmt.Fprintf(&sb, "- *…and %d out-of-scope blocker(s) (%d active, %d resolved)*\n",
					hiddenActive+hiddenResolved, hiddenActive, hiddenResolved)
			}
			sb.WriteString("\n")
		}
		treeMap := m.issueMap
		if m.candidateIDs != nil || (m.workspaceMode && m.activeRepos != nil) {
			repoScoped := m.workspaceMode && m.activeRepos != nil
			treeMap = make(map[string]*model.Issue, len(m.issueMap))
			for id, iss := range m.issueMap {
				if iss == nil {
					continue
				}
				if repoScoped {
					if rk := issueRepoKey(*iss); rk != "" && !m.activeRepos[rk] {
						continue
					}
				}
				if (repoScoped || id != item.ID) && len(iss.Dependencies) > 0 {
					cloned := *iss
					kept := make([]*model.Dependency, 0, len(iss.Dependencies))
					for _, dep := range iss.Dependencies {
						if dep == nil {
							continue
						}
						target, exists := m.issueMap[dep.DependsOnID]
						if !exists || target == nil {
							continue
						}
						if repoScoped {
							if rk := issueRepoKey(*target); rk != "" && !m.activeRepos[rk] {
								continue
							}
						}
						kept = append(kept, dep)
					}
					cloned.Dependencies = kept
					treeMap[id] = &cloned
				} else {
					treeMap[id] = iss
				}
			}
		}
		rootNode := BuildDependencyTree(item.ID, treeMap, 3) // Max depth 3
		treeStr := RenderDependencyTree(rootNode)
		// This generated tree is plain text. An unspecified language makes the
		// highlighter scan its lexer registry again on every selected issue.
		sb.WriteString("```text\n" + treeStr + "```\n\n")
	}

	// Per-Issue Alerts (W36-2: strictly scoped to active alerts matching this issue)
	if len(m.alerts) > 0 {
		var itemAlerts []drift.Alert
		for _, a := range m.activeScopedAlerts() {
			if a.IssueID == item.ID || a.RelatedIssueID == item.ID {
				itemAlerts = append(itemAlerts, a)
			}
		}
		if len(itemAlerts) > 0 {
			sb.WriteString(fmt.Sprintf("### 🔔 Alerts (%d)\n", len(itemAlerts)))
			limit := min(5, len(itemAlerts))
			for _, a := range itemAlerts[:limit] {
				sev := strings.ToUpper(string(a.Severity))
				if sev == "" {
					sev = "WARNING"
				}
				msg := strings.TrimSpace(a.Message)
				if msg == "" {
					msg = string(a.Type)
				}
				fmt.Fprintf(&sb, "- **[%s]** %s\n", sev, msg)
				if act := strings.TrimSpace(a.SuggestedAction); act != "" {
					fmt.Fprintf(&sb, "  - *Suggested:* %s\n", act)
				}
				if cmdStr, _, ok := m.alertCopyCommand(a); ok && strings.TrimSpace(a.ActionCommand) != "" && cmdStr == strings.TrimSpace(a.ActionCommand) {
					fmt.Fprintf(&sb, "  - %s\n", formatMarkdownInlineCodeSpan(cmdStr))
				}
			}
			if len(itemAlerts) > limit {
				fmt.Fprintf(&sb, "- *…and %d more alert(s) (press `!` for Alerts panel)*\n", len(itemAlerts)-limit)
			}
			sb.WriteString("\n")
		}
	}

	// Per-Issue Hygiene Suggestions (W36-2: lazy-cached, bounded on very large repos to avoid scroll stalls)
	if m.suggestionsCacheLoaded || len(m.issues) <= 500 {
		var itemSuggestions []analysis.Suggestion
		for _, sug := range m.activeScopedSuggestions() {
			if sug.TargetBead != item.ID && sug.RelatedBead != item.ID {
				continue
			}
			if !m.isIssueIDInActiveScope(sug.TargetBead) || (sug.RelatedBead != "" && !m.isIssueIDInActiveScope(sug.RelatedBead)) {
				continue
			}
			itemSuggestions = append(itemSuggestions, sug)
		}
		if len(itemSuggestions) > 0 {
			sb.WriteString(fmt.Sprintf("### 💡 Hygiene Suggestions (%d)\n", len(itemSuggestions)))
			limit := min(5, len(itemSuggestions))
			for _, sug := range itemSuggestions[:limit] {
				summary := strings.TrimSpace(sug.Summary)
				if summary == "" {
					summary = strings.TrimSpace(sug.Reason)
				}
				confTag := ""
				if sug.Confidence > 0 {
					confTag = fmt.Sprintf(" (%.0f%%)", sug.Confidence*100)
				}
				fmt.Fprintf(&sb, "- `%s`%s %s\n", sug.Type, confTag, summary)
				if sug.ActionCommand != "" && m.canEmitSuggestionCommand(sug) {
					fmt.Fprintf(&sb, "  - %s\n", formatMarkdownInlineCodeSpan(sug.ActionCommand))
				}
			}
			if len(itemSuggestions) > limit {
				fmt.Fprintf(&sb, "- *…and %d more suggestion(s) (press `!` → Tab for Suggestions)*\n", len(itemSuggestions)-limit)
			}
			sb.WriteString("\n")
		}
	}

	// Comments
	if len(item.Comments) > 0 {
		sb.WriteString(fmt.Sprintf("### Comments (%d)\n", len(item.Comments)))
		for _, comment := range item.Comments {
			if comment == nil {
				continue
			}
			sb.WriteString(fmt.Sprintf("> **%s** (%s)\n> \n> %s\n\n",
				comment.Author,
				FormatTimeRelAt(comment.CreatedAt, m.analysisReferenceTime()),
				strings.ReplaceAll(comment.Text, "\n", "\n> ")))
		}
	}

	// History Section (if current-generation history data is loaded)
	if m.historyReportIsCurrent() {
		historyMD := m.renderBeadHistoryMD(item.ID)
		if historyMD != "" {
			sb.WriteString(historyMD)
		}
	}

	rendered, err := m.renderer.Render(sb.String())
	if err != nil {
		m.setViewportContent(fmt.Sprintf("Error rendering markdown: %v", err))
	} else {
		m.setViewportContent(rendered)
	}
}

// canEmitMutationCommands reports whether this TUI session is backed by a live,
// authoritative single-repo tracker where emitting/copying direct br/bd mutation commands is safe.
func (m *Model) canEmitMutationCommands() bool {
	if m == nil {
		return false
	}
	return m.sessionCommandsWritable() && !m.workspaceMode
}

func (m *Model) sessionCommandsWritable() bool {
	if m == nil {
		return false
	}
	return !m.authorityIncomplete &&
		!m.timeTravelMode &&
		strings.TrimSpace(m.asOfRevision) == "" &&
		strings.TrimSpace(m.sourceStaleReason) == "" &&
		m.workspaceFailedCount == 0 &&
		!m.isExplicitDB &&
		!m.sourceDegraded &&
		!isHistoricalGitBeadsPath(m.beadsPath)
}

func (m *Model) hasReadOnlyIssueOrigin(issueIDs ...string) bool {
	if m == nil || len(issueIDs) == 0 {
		return false
	}
	for _, rawID := range issueIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if m.issueMap != nil {
			if iss, ok := m.issueMap[id]; ok && iss != nil && iss.Origin != nil && strings.TrimSpace(iss.Origin.ReadOnlyReason) != "" {
				return true
			}
			continue
		}
		for i := len(m.issues) - 1; i >= 0; i-- {
			if m.issues[i].ID == id {
				if m.issues[i].Origin != nil && strings.TrimSpace(m.issues[i].Origin.ReadOnlyReason) != "" {
					return true
				}
				break
			}
		}
	}
	return false
}

func (m *Model) canEmitMutationCommandForIssues(issueIDs ...string) bool {
	return m.canEmitMutationCommands() && !m.hasReadOnlyIssueOrigin(issueIDs...)
}

func (m *Model) canEmitSuggestionCommand(sug analysis.Suggestion) bool {
	if !m.sessionCommandsWritable() || strings.TrimSpace(sug.ActionCommand) == "" {
		return false
	}
	if m.hasReadOnlyIssueOrigin(sug.TargetBead, sug.RelatedBead) {
		return false
	}
	if m.workspaceMode {
		return sug.Action != nil && strings.TrimSpace(sug.Action.WorkingDirectory) != ""
	}
	return true
}

func (m *Model) hasHistoricalIssueOrigin(issueIDs ...string) bool {
	if m == nil || len(issueIDs) == 0 {
		return false
	}
	for _, rawID := range issueIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		var origin *model.IssueOrigin
		if m.issueMap != nil {
			if iss, ok := m.issueMap[id]; ok && iss != nil {
				origin = iss.Origin
			}
		} else {
			for i := len(m.issues) - 1; i >= 0; i-- {
				if m.issues[i].ID == id {
					origin = m.issues[i].Origin
					break
				}
			}
		}
		if origin != nil && strings.Contains(strings.ToLower(origin.ReadOnlyReason), "historical") {
			return true
		}
	}
	return false
}

// alertCopyCommand resolves the verified copyable command (or fallback prose
// remediation) for a drift alert in the Alerts panel, respecting historical,
// stale, authority, read-only, and workspace routing guards (W40-1, A38-P1-7).
func (m *Model) alertCopyCommand(al drift.Alert) (string, string, bool) {
	if cmd := strings.TrimSpace(al.ActionCommand); cmd != "" {
		if m.timeTravelMode || strings.TrimSpace(m.asOfRevision) != "" ||
			strings.TrimSpace(m.sourceStaleReason) != "" ||
			isHistoricalGitBeadsPath(m.beadsPath) ||
			m.hasHistoricalIssueOrigin(al.IssueID, al.RelatedIssueID) {
			return "", "", false
		}
		if m.workspaceMode && (al.Action == nil || strings.TrimSpace(al.Action.WorkingDirectory) == "") {
			return "", "", false
		}
		if drift.IsMutatingAlertType(al.Type) {
			if !m.sessionCommandsWritable() || m.hasReadOnlyIssueOrigin(al.IssueID, al.RelatedIssueID) {
				return "", "", false
			}
		}
		return cmd, "📋 Copied alert command", true
	}
	if action := strings.TrimSpace(al.SuggestedAction); action != "" {
		if m.canEmitMutationCommandForIssues(al.IssueID, al.RelatedIssueID) {
			return action, "📋 Copied suggested action", true
		}
	}
	return "", "", false
}

// renderBeadHistoryMD generates markdown for a bead's history (W36-2: includes event-only history, cycle time, and related work)
func (m *Model) renderBeadHistoryMD(beadID string) string {
	hist := m.historyView.GetHistoryForBead(beadID)
	if hist == nil {
		return ""
	}
	rawRelated := m.historyView.relatedBeadsFor(beadID)
	related := make([]correlation.RelatedWorkBead, 0, len(rawRelated))
	for _, rb := range rawRelated {
		if m.isIssueIDInActiveScope(rb.BeadID) {
			related = append(related, rb)
		}
	}
	hasCycleTime := hist.CycleTime != nil &&
		(hist.CycleTime.CreateToClaim != nil || hist.CycleTime.ClaimToClose != nil || hist.CycleTime.CreateToClose != nil)
	if len(hist.Events) == 0 && len(hist.Commits) == 0 && !hasCycleTime && len(related) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("### 📜 History\n\n")

	// Lifecycle milestones from events
	if len(hist.Events) > 0 {
		sb.WriteString("**Lifecycle:**\n")
		for _, event := range hist.Events {
			icon := getEventIcon(event.EventType)
			sb.WriteString(fmt.Sprintf("- %s **%s** %s by %s\n",
				icon,
				event.EventType,
				event.Timestamp.Format("Jan 02 15:04"),
				event.Author,
			))
		}
		sb.WriteString("\n")
	}

	// Cycle time metrics (when lifecycle timestamps span claim/close)
	if hist.CycleTime != nil {
		formatDur := func(d time.Duration) string {
			if d < time.Hour {
				return fmt.Sprintf("%.0fm", d.Minutes())
			}
			if d < 48*time.Hour {
				return fmt.Sprintf("%.1fh", d.Hours())
			}
			return fmt.Sprintf("%.1fd", d.Hours()/24)
		}
		var ctParts []string
		if hist.CycleTime.CreateToClaim != nil {
			ctParts = append(ctParts, "create→claim "+formatDur(*hist.CycleTime.CreateToClaim))
		}
		if hist.CycleTime.ClaimToClose != nil {
			ctParts = append(ctParts, "claim→close "+formatDur(*hist.CycleTime.ClaimToClose))
		}
		if hist.CycleTime.CreateToClose != nil {
			ctParts = append(ctParts, "total "+formatDur(*hist.CycleTime.CreateToClose))
		}
		if len(ctParts) > 0 {
			sb.WriteString("**Cycle Time:** " + strings.Join(ctParts, " • ") + "\n\n")
		}
	}

	// Correlated commits
	if len(hist.Commits) > 0 {
		sb.WriteString(fmt.Sprintf("**Related Commits (%d):**\n", len(hist.Commits)))
		for i, commit := range hist.Commits {
			if i >= 5 {
				sb.WriteString(fmt.Sprintf("  ... and %d more commits\n", len(hist.Commits)-5))
				break
			}

			// Confidence indicator
			confIcon := "🟢"
			if commit.Confidence < 0.5 {
				confIcon = "🟡"
			} else if commit.Confidence < 0.8 {
				confIcon = "🟠"
			}

			sb.WriteString(fmt.Sprintf("- %s **%.0f%%** `%s` %s\n",
				confIcon,
				commit.Confidence*100,
				commit.ShortSHA,
				truncateString(commit.Message, 40),
			))

			// Show files for high-confidence commits
			if commit.Confidence >= 0.8 && len(commit.Files) > 0 && len(commit.Files) <= 3 {
				for _, f := range commit.Files {
					sb.WriteString(fmt.Sprintf("  - `%s` (+%d, -%d)\n", f.Path, f.Insertions, f.Deletions))
				}
			}
		}
		sb.WriteString("\n")
	}

	// Related beads sharing files or commits (strictly scoped to visible issues)
	if len(related) > 0 {
		sb.WriteString("**Related Work (Shared Files / Commits):**\n")
		for _, rb := range related {
			title := strings.TrimSpace(rb.Title)
			if title == "" {
				if iss := m.issueMap[rb.BeadID]; iss != nil {
					title = iss.Title
				}
			}
			if title != "" {
				sb.WriteString(fmt.Sprintf("- **%s** (%d%%) — %s\n", rb.BeadID, rb.Relevance, truncateString(title, 48)))
			} else {
				sb.WriteString(fmt.Sprintf("- **%s** (%d%%)\n", rb.BeadID, rb.Relevance))
			}
		}
		sb.WriteString("\n")
	}

	sb.WriteString("*Press h for full history view*\n\n")
	return sb.String()
}

// getEventIcon returns an icon for bead event types
func getEventIcon(eventType correlation.EventType) string {
	switch eventType {
	case correlation.EventCreated:
		return "🟢"
	case correlation.EventClaimed:
		return "🔵"
	case correlation.EventClosed:
		return "⚫"
	case correlation.EventReopened:
		return "🟡"
	case correlation.EventModified:
		return "📝"
	default:
		return "•"
	}
}

// truncateString truncates a string to maxLen runes with ellipsis.
// Uses rune-based counting to safely handle UTF-8 multi-byte characters.
func truncateString(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return string(runes[:maxLen])
	}
	return string(runes[:maxLen-1]) + "…"
}

// GetTypeIconMD returns the emoji icon for an issue type (for markdown)
func GetTypeIconMD(t string) string {
	switch t {
	case "bug":
		return "🐛"
	case "feature":
		return "✨"
	case "task":
		return "📋"
	case "epic":
		return "🚀" // Use rocket instead of mountain - VS-16 variation selector causes width issues
	case "chore":
		return "🧹"
	default:
		return "•"
	}
}

// SetFilter sets the current filter and applies it (exposed for testing)
func (m *Model) SetFilter(f string) {
	m.currentFilter = f
	m.applyFilter()
}

// FilteredIssues returns the currently visible issues (exposed for testing)
func (m Model) FilteredIssues() []model.Issue {
	items := m.list.Items()
	issues := make([]model.Issue, 0, len(items))
	for _, item := range items {
		if issueItem, ok := item.(IssueItem); ok {
			issues = append(issues, issueItem.Issue)
		}
	}
	return issues
}

// EnableWorkspaceMode configures the model for workspace (multi-repo) view
func (m *Model) EnableWorkspaceMode(info WorkspaceInfo) {
	clonedInfo := info
	clonedInfo.RepoPrefixes = append([]string(nil), info.RepoPrefixes...)
	clonedInfo.Repos = append([]WorkspaceRepoTarget(nil), info.Repos...)
	m.workspaceInfo = clonedInfo
	m.workspaceMode = info.Enabled
	m.workspaceFailedCount = info.FailedCount
	m.suggestionsCacheLoaded = false
	m.suggestionsCache = nil
	prefixes := info.RepoPrefixes
	if len(prefixes) == 0 && len(info.Repos) > 0 {
		prefixes = make([]string, 0, len(info.Repos))
		for _, r := range info.Repos {
			if strings.TrimSpace(r.Prefix) != "" {
				prefixes = append(prefixes, r.Prefix)
			} else if strings.TrimSpace(r.Name) != "" {
				prefixes = append(prefixes, r.Name)
			}
		}
	}
	m.availableRepos = normalizeRepoPrefixes(prefixes)
	m.activeRepos = nil // nil means all repos are active

	if info.RepoCount > 0 {
		if info.FailedCount > 0 {
			m.workspaceSummary = fmt.Sprintf("%d/%d repos", info.RepoCount-info.FailedCount, info.RepoCount)
		} else {
			m.workspaceSummary = fmt.Sprintf("%d repos", info.RepoCount)
		}
	}

	// Update delegate to show repo badges and recompute workspace-scoped alerts
	m.updateListDelegate()
	if m.analysis != nil && m.analyzer != nil {
		m.alerts, m.alertsSkippedChecks, m.alertsCritical, m.alertsWarning, m.alertsInfo = computeAlertsDetailedWithOptions(m.issues, m.analysis, m.analyzer, m.alertOptions())
		m.recomputeVisibleAlertCounts()
	}
}

// IsWorkspaceMode returns whether workspace mode is active
func (m Model) IsWorkspaceMode() bool {
	return m.workspaceMode
}

// enterHistoryView shows the asynchronously maintained correlation view. It
// never performs a git walk on the Bubble Tea update goroutine; a failed or
// not-yet-started load is retried through the normal generation-fenced command.
func (m *Model) enterHistoryView() tea.Cmd {
	bodyHeight := m.height - 1
	if bodyHeight < 5 {
		bodyHeight = 5
	}
	m.syncHistoryCassSessions()
	m.historyView.SetSize(m.mainContentWidth(), bodyHeight)
	m.isHistoryView = true
	m.focused = focusHistory

	if m.historyReportIsCurrent() && !m.historyLoadFailed {
		m.statusMsg = fmt.Sprintf("Loaded history: %d beads with commits", m.historyView.report.Stats.BeadsWithCommits)
		m.statusIsError = false
		return nil
	}
	if m.historyLoading {
		m.statusMsg = "History is loading…"
		m.statusIsError = false
		return nil
	}
	if len(m.issues) == 0 {
		m.statusMsg = "No issue history available"
		m.statusIsError = false
		return nil
	}

	m.statusMsg = "Loading history…"
	m.statusIsError = false
	return m.startHistoryLoad()
}

func (m *Model) attachHistoryCassLookup() {
	if m == nil {
		return
	}
	m.historyView.SetCassLookup(func(beadID string) []cass.ScoredResult {
		if m == nil || m.cassCorrelator == nil || beadID == "" {
			return nil
		}
		if hint := m.cassCorrelator.GetCached(beadID); hint != nil && len(hint.Results) > 0 {
			return hint.Results
		}
		return nil
	})
}

func (m *Model) syncHistoryCassSessions() {
	if m == nil {
		return
	}
	m.attachHistoryCassLookup()
	if m.cassCorrelator == nil {
		return
	}
	for i := range m.issues {
		id := m.issues[i].ID
		if hint := m.cassCorrelator.GetCached(id); hint != nil && len(hint.Results) > 0 {
			m.historyView.SetSessionsForBead(id, hint.Results)
		}
	}
}

func (m *Model) historyReportIsCurrent() bool {
	return m != nil && m.historyView.report != nil &&
		m.historyReportDataGeneration == m.semanticDataGeneration
}

func hasAnyWorkspacePrefix(id string, knownPrefixes map[string]bool) bool {
	for prefix := range knownPrefixes {
		if prefix != "" && strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

func scopedGraphTotalsForSnapshot(issues []model.Issue, stats *analysis.GraphStats, candidateIDs map[string]bool) (int, int, float64) {
	if stats == nil {
		return 0, 0, 0
	}
	if candidateIDs == nil {
		return stats.NodeCount, stats.EdgeCount, stats.Density
	}
	present := make(map[string]bool, len(candidateIDs))
	for _, iss := range issues {
		if iss.ID != "" && candidateIDs[iss.ID] {
			present[iss.ID] = true
		}
	}
	nodeCount := len(present)
	edgeCount := 0
	for _, iss := range issues {
		if !present[iss.ID] {
			continue
		}
		seen := make(map[string]bool)
		for _, dep := range iss.Dependencies {
			if dep == nil || !dep.Type.IsBlocking() || dep.DependsOnID == iss.ID || seen[dep.DependsOnID] {
				continue
			}
			if present[dep.DependsOnID] {
				seen[dep.DependsOnID] = true
				edgeCount++
			}
		}
	}
	density := 0.0
	if nodeCount > 1 {
		density = float64(edgeCount) / float64(nodeCount*(nodeCount-1))
	}
	return nodeCount, edgeCount, density
}

func filterDiffCyclesForCandidates(cycles [][]string, candidateIDs map[string]bool) [][]string {
	if candidateIDs == nil {
		return cycles
	}
	out := make([][]string, 0, len(cycles))
	for _, cyc := range cycles {
		if len(cyc) == 0 {
			continue
		}
		allIn := true
		for _, id := range cyc {
			if !candidateIDs[id] {
				allIn = false
				break
			}
		}
		if allIn {
			out = append(out, cyc)
		}
	}
	return out
}

func newScopedTimeTravelSnapshot(issues []model.Issue, readiness *model.ReadinessIndex, candidateIDs map[string]bool, timestamp time.Time, refNow time.Time, revision string, forceFull ...bool) *analysis.Snapshot {
	if readiness == nil {
		readiness = newTUIReadinessIndex(issues)
	} else {
		readiness = applyTUINotReadyLabels(readiness)
	}
	evalNow := timestamp
	if evalNow.IsZero() {
		evalNow = refNow
	}
	analyzer := analysis.NewAnalyzer(issues)
	analyzer.SetReadinessScope(readiness, candidateIDs)
	if !evalNow.IsZero() {
		analyzer.SetNow(evalNow)
	}
	if len(forceFull) > 0 && forceFull[0] {
		fullCfg := analysis.FullAnalysisConfig()
		analyzer.SetConfig(&fullCfg)
	}
	stats := analyzer.Analyze()
	snapIssues := issues
	if candidateIDs != nil {
		snapIssues = make([]model.Issue, 0, len(candidateIDs))
		for _, issue := range issues {
			if candidateIDs[issue.ID] {
				snapIssues = append(snapIssues, issue)
			}
		}
		scopedNodes, scopedEdges, scopedDensity := scopedGraphTotalsForSnapshot(issues, &stats, candidateIDs)
		stats.NodeCount = scopedNodes
		stats.EdgeCount = scopedEdges
		stats.Density = scopedDensity
	}
	snap := &analysis.Snapshot{
		Timestamp: timestamp,
		Revision:  revision,
		Issues:    snapIssues,
		Stats:     &stats,
	}
	snap.ComputeScopedCounts(readiness, evalNow, analyzer.IsCandidate)
	return snap
}

func issueHasExactLabel(issue model.Issue, label string) bool {
	if label == "" {
		return true
	}
	for _, l := range issue.Labels {
		if l == label {
			return true
		}
	}
	return false
}

func issueMatchesRepoFilter(issue model.Issue, repoFilter string) bool {
	filter := strings.TrimSpace(repoFilter)
	if filter == "" {
		return true
	}
	filterLower := strings.ToLower(filter)
	needsFlexibleMatch := !strings.HasSuffix(filterLower, "-") &&
		!strings.HasSuffix(filterLower, ":") &&
		!strings.HasSuffix(filterLower, "_")
	idLower := strings.ToLower(issue.ID)
	if strings.HasPrefix(idLower, filterLower) {
		return true
	}
	if needsFlexibleMatch {
		if strings.HasPrefix(idLower, filterLower+"-") ||
			strings.HasPrefix(idLower, filterLower+":") ||
			strings.HasPrefix(idLower, filterLower+"_") {
			return true
		}
	}
	if issue.SourceRepo != "" && issue.SourceRepo != "." {
		if strings.HasPrefix(strings.ToLower(issue.SourceRepo), filterLower) {
			return true
		}
	}
	return false
}

func (m *Model) evaluateTimeTravelCandidates(
	issues []model.Issue,
	readiness *model.ReadinessIndex,
	evalNow time.Time,
	activeSourceRepos map[string]bool,
	retainClosedFrom map[string]bool,
) map[string]bool {
	var graphRootAllowed map[string]bool
	if rootID := strings.TrimSpace(m.scopeGraphRoot); rootID != "" {
		issueSet := make(map[string]bool, len(issues))
		children := make(map[string][]string, len(issues))
		for i := range issues {
			iss := &issues[i]
			issueSet[iss.ID] = true
			for _, dep := range iss.Dependencies {
				if dep != nil && (dep.Type.IsBlocking() || dep.Type == model.DepParentChild) {
					children[dep.DependsOnID] = append(children[dep.DependsOnID], iss.ID)
				}
			}
		}
		graphRootAllowed = make(map[string]bool)
		if issueSet[rootID] {
			graphRootAllowed[rootID] = true
			queue := []string{rootID}
			for len(queue) > 0 {
				curr := queue[0]
				queue = queue[1:]
				for _, childID := range children[curr] {
					if graphRootAllowed[childID] || !issueSet[childID] {
						continue
					}
					graphRootAllowed[childID] = true
					queue = append(queue, childID)
				}
			}
		}
	}
	scopedCandidates := make([]model.Issue, 0, len(issues))
	baseCandidateIDs := make(map[string]bool, len(issues))
	for i := range issues {
		iss := issues[i]
		if m.workspaceMode && m.activeRepos != nil {
			if rk := issueRepoKey(iss); rk != "" && !m.activeRepos[rk] && !activeSourceRepos[rk] {
				continue
			}
		}
		if m.scopeRepoFilter != "" && !issueMatchesRepoFilter(iss, m.scopeRepoFilter) {
			continue
		}
		if m.scopeLabelFilter != "" && !issueHasExactLabel(iss, m.scopeLabelFilter) {
			continue
		}
		if graphRootAllowed != nil && !graphRootAllowed[iss.ID] {
			continue
		}
		scopedCandidates = append(scopedCandidates, iss)
		baseCandidateIDs[iss.ID] = true
	}
	if m.activeRecipe == nil {
		return baseCandidateIDs
	}

	az := analysis.NewAnalyzer(issues)
	var azCands map[string]bool
	if (m.workspaceMode && m.activeRepos != nil) || m.scopeRepoFilter != "" || m.scopeLabelFilter != "" || graphRootAllowed != nil {
		azCands = baseCandidateIDs
	}
	az.SetReadinessScope(readiness, azCands)
	if !evalNow.IsZero() {
		az.SetNow(evalNow)
	}
	if w := feedbackWeightsForBeadsPath(m.beadsPath); w != nil {
		az.SetWeights(*w)
	}
	if m.forceFullAnalysis {
		fullCfg := analysis.FullAnalysisConfig()
		az.SetConfig(&fullCfg)
	}
	stats := az.Analyze()
	triageRes := analysis.ComputeTriageFromAnalyzer(az, &stats, issues, tuiTriageOptions(nil), az.Now())
	triageScores, _, _, _, _ := extractTriageMaps(triageRes)
	applied, err := applyRecipeToIssues(scopedCandidates, az, &stats, triageScores, m.activeRecipe, az.Now())
	if err != nil {
		return baseCandidateIDs
	}
	out := make(map[string]bool, len(applied))
	for _, iss := range applied {
		out[iss.ID] = true
	}
	if len(retainClosedFrom) > 0 {
		structuralFilters := m.activeRecipe.Filters
		structuralFilters.Status = nil
		structuralFilters.Actionable = nil
		structuralFilters.HasBlockers = nil
		structuralFilters.UpdatedAfter = ""
		structuralFilters.UpdatedBefore = ""
		structuralRecipe := recipe.Recipe{
			Name:    m.activeRecipe.Name,
			Filters: structuralFilters,
		}
		if structApplied, sErr := applyRecipeToIssues(scopedCandidates, az, &stats, triageScores, &structuralRecipe, az.Now()); sErr == nil {
			for _, iss := range structApplied {
				if retainClosedFrom[iss.ID] && isClosedLikeStatus(iss.Status) {
					out[iss.ID] = true
				}
			}
		}
	}
	return out
}

// enterTimeTravelMode loads historical data and computes diff
func (m *Model) enterTimeTravelMode(revision string) bool {
	workDir := strings.TrimSpace(m.workDir)
	if workDir == "" && !m.workspaceMode {
		var err error
		workDir, err = os.Getwd()
		if err != nil {
			m.statusMsg = "❌ Time-travel failed: cannot get working directory"
			m.statusIsError = true
			return false
		}
	}

	var (
		historicalIssues  []model.Issue
		histAuthIssues    []model.Issue
		resolvedFromRev   = revision
		fromTime          time.Time
		activeSourceRepos map[string]bool
	)

	if m.workspaceMode {
		type wsRepoTarget struct {
			name       string
			workDir    string
			beadsDir   string
			prefix     string
			sourceRepo string
		}
		canonDir := func(dir string) string {
			trimmed := strings.TrimSpace(dir)
			if trimmed == "" {
				return ""
			}
			clean := filepath.Clean(trimmed)
			if abs, err := filepath.Abs(clean); err == nil {
				if eval, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
					return filepath.Clean(eval)
				}
				return filepath.Clean(abs)
			}
			return clean
		}
		effectiveBeadsDir := func(repoWorkDir, beadsDir string) string {
			cWork := canonDir(repoWorkDir)
			trimmedBeads := strings.TrimSpace(beadsDir)
			if trimmedBeads == "" {
				if cWork == "" {
					return ""
				}
				return canonDir(filepath.Join(cWork, ".beads"))
			}
			if !filepath.IsAbs(trimmedBeads) && cWork != "" {
				return canonDir(filepath.Join(cWork, trimmedBeads))
			}
			return canonDir(trimmedBeads)
		}

		var targets []wsRepoTarget
		seenTargets := make(map[string]bool)
		seenDirKeys := make(map[string]bool)
		seenSourceRepos := make(map[string]bool)
		knownPrefixes := make(map[string]bool)

		// Seed configured workspace repositories first so repos with zero live issues
		// at HEAD or multi-hyphen prefixes (e.g. "my-leg-") are discovered accurately.
		for _, repo := range m.workspaceInfo.Repos {
			repoWorkDir := strings.TrimSpace(repo.Path)
			beadsDir := strings.TrimSpace(repo.BeadsDir)
			if repoWorkDir == "" && beadsDir != "" && filepath.IsAbs(beadsDir) {
				repoWorkDir = filepath.Dir(beadsDir)
			}
			if repoWorkDir == "" {
				repoWorkDir = workDir
			}
			if repoWorkDir == "" {
				continue
			}
			if beadsDir != "" && !filepath.IsAbs(beadsDir) {
				beadsDir = filepath.Join(repoWorkDir, beadsDir)
			}
			prefix := strings.TrimSpace(repo.Prefix)
			if prefix == "" {
				name := strings.TrimSpace(repo.Name)
				if name == "" {
					name = filepath.Base(repoWorkDir)
				}
				if name != "" {
					prefix = strings.ToLower(name) + "-"
				}
			}
			if prefix != "" {
				knownPrefixes[prefix] = true
			}
			sourceRepo := normalizeRepoKey(prefix)
			if sourceRepo == "" {
				sourceRepo = normalizeRepoKey(repo.Name)
			}
			dirKey := canonDir(repoWorkDir) + "\x00" + effectiveBeadsDir(repoWorkDir, beadsDir)
			key := dirKey + "\x00" + prefix
			if !seenTargets[key] {
				seenTargets[key] = true
				seenDirKeys[dirKey] = true
				if sourceRepo != "" {
					seenSourceRepos[sourceRepo] = true
				}
				targets = append(targets, wsRepoTarget{
					name:       strings.TrimSpace(repo.Name),
					workDir:    repoWorkDir,
					beadsDir:   beadsDir,
					prefix:     prefix,
					sourceRepo: sourceRepo,
				})
			}
		}

		for i := range m.issues {
			iss := &m.issues[i]
			repoWorkDir := ""
			beadsDir := ""
			prefix := ""
			if iss.Origin != nil {
				repoWorkDir = strings.TrimSpace(iss.Origin.WorkingDirectory)
				if repoWorkDir != "" {
					beadsDir = strings.TrimSpace(iss.Origin.TrackerDirectory)
				} else if canDeriveWorkspaceFromTrackerOrigin(iss.Origin) {
					beadsDir = strings.TrimSpace(iss.Origin.TrackerDirectory)
					repoWorkDir = filepath.Dir(filepath.Clean(beadsDir))
				}
				if iss.Origin.LocalID != "" && strings.HasSuffix(iss.ID, iss.Origin.LocalID) && len(iss.ID) > len(iss.Origin.LocalID) {
					prefix = iss.ID[:len(iss.ID)-len(iss.Origin.LocalID)]
				}
			}
			if prefix == "" {
				if rp := ExtractRepoPrefix(iss.ID); rp != "" && len(iss.ID) > len(rp) {
					prefix = iss.ID[:len(rp)+1]
				}
			}
			if prefix != "" {
				knownPrefixes[prefix] = true
			}
			if repoWorkDir == "" {
				repoWorkDir = workDir
			}
			if repoWorkDir == "" {
				continue
			}
			sourceRepo := strings.TrimSpace(iss.SourceRepo)
			if sourceRepo == "" {
				sourceRepo = normalizeRepoKey(prefix)
			}
			dirKey := canonDir(repoWorkDir) + "\x00" + effectiveBeadsDir(repoWorkDir, beadsDir)
			if seenDirKeys[dirKey] || (sourceRepo != "" && seenSourceRepos[sourceRepo]) {
				continue
			}
			key := dirKey + "\x00" + prefix
			if !seenTargets[key] {
				seenTargets[key] = true
				targets = append(targets, wsRepoTarget{
					workDir:    repoWorkDir,
					beadsDir:   beadsDir,
					prefix:     prefix,
					sourceRepo: sourceRepo,
				})
			}
		}

		targetMatchesRepoScope := func(target wsRepoTarget) bool {
			activeMatch := m.activeRepos == nil ||
				m.activeRepos[normalizeRepoKey(target.sourceRepo)] ||
				m.activeRepos[normalizeRepoKey(target.prefix)] ||
				m.activeRepos[normalizeRepoKey(target.name)]
			if !activeMatch {
				return false
			}
			if m.scopeRepoFilter == "" {
				return true
			}
			sampleID := ""
			if target.prefix != "" {
				sampleID = target.prefix + "1"
			}
			if issueMatchesRepoFilter(model.Issue{ID: sampleID, SourceRepo: target.sourceRepo}, m.scopeRepoFilter) {
				return true
			}
			if target.name != "" {
				return issueMatchesRepoFilter(model.Issue{SourceRepo: target.name}, m.scopeRepoFilter)
			}
			return false
		}

		if m.activeRepos != nil {
			activeSourceRepos = make(map[string]bool, len(targets))
			for _, target := range targets {
				if m.activeRepos[normalizeRepoKey(target.sourceRepo)] ||
					m.activeRepos[normalizeRepoKey(target.prefix)] ||
					m.activeRepos[normalizeRepoKey(target.name)] {
					if sk := normalizeRepoKey(target.sourceRepo); sk != "" {
						activeSourceRepos[sk] = true
					}
				}
			}
		}

		gitRepos := 0
		reposWithBeads := 0
		var firstSHA string
		for _, target := range targets {
			inRepoScope := targetMatchesRepoScope(target)
			var gl *loader.GitLoader
			if target.beadsDir != "" {
				gl = loader.NewGitLoaderWithBeadsDir(target.workDir, target.beadsDir)
			} else {
				gl = loader.NewGitLoader(target.workDir)
			}
			if _, err := gl.ResolveRevision("HEAD"); err != nil {
				continue
			}
			if inRepoScope {
				gitRepos++
			}
			hasBeads, err := gl.HasBeadsAtRevision(revision)
			if err != nil || !hasBeads {
				continue
			}
			report, err := gl.LoadAtWithReport(revision)
			if err != nil {
				if inRepoScope {
					m.statusMsg = fmt.Sprintf("❌ Time-travel failed: %v", err)
					m.statusIsError = true
					return false
				}
				continue
			}
			if inRepoScope {
				reposWithBeads++
				if firstSHA == "" && report.CommitSHA != "" {
					firstSHA = report.CommitSHA
				}
				if report.CommitTime.After(fromTime) {
					fromTime = report.CommitTime
				}
			}
			localRawIDs := make(map[string]bool, len(report.Issues)+len(report.TombstoneIDs))
			for _, rawIss := range report.Issues {
				localRawIDs[rawIss.ID] = true
			}
			for _, tid := range report.TombstoneIDs {
				localRawIDs[tid] = true
			}
			for _, rawIss := range report.Issues {
				cloned := rawIss.Clone()
				localID := cloned.ID
				if target.prefix != "" {
					cloned.ID = workspace.QualifyID(cloned.ID, target.prefix)
					for _, dep := range cloned.Dependencies {
						if dep == nil {
							continue
						}
						dep.IssueID = workspace.QualifyID(dep.IssueID, target.prefix)
						if localRawIDs[dep.DependsOnID] || !hasAnyWorkspacePrefix(dep.DependsOnID, knownPrefixes) {
							dep.DependsOnID = workspace.QualifyID(dep.DependsOnID, target.prefix)
						}
					}
				}
				if target.sourceRepo != "" {
					cloned.SourceRepo = target.sourceRepo
				}
				cloned.Origin = &model.IssueOrigin{
					LocalID:          localID,
					TrackerDirectory: target.beadsDir,
					WorkingDirectory: target.workDir,
					ReadOnlyReason:   "historical snapshot",
				}
				if inRepoScope {
					historicalIssues = append(historicalIssues, cloned)
				}
				histAuthIssues = append(histAuthIssues, cloned)
			}
			for _, tid := range report.TombstoneIDs {
				qid := tid
				if target.prefix != "" {
					qid = workspace.QualifyID(tid, target.prefix)
				}
				histAuthIssues = append(histAuthIssues, model.Issue{
					ID:         qid,
					Status:     model.StatusTombstone,
					SourceRepo: target.sourceRepo,
				})
			}
		}
		if gitRepos == 0 {
			m.statusMsg = "❌ Time-travel requires a git repository"
			m.statusIsError = true
			return false
		}
		if reposWithBeads == 0 {
			m.statusMsg = fmt.Sprintf("❌ No beads history at %s (try fewer commits back)", revision)
			m.statusIsError = true
			return false
		}
		if firstSHA != "" {
			resolvedFromRev = firstSHA
		}
	} else {
		trimmedBeadsPath := strings.TrimSpace(m.beadsPath)
		var gitLoader *loader.GitLoader
		if trimmedBeadsPath != "" && !isHistoricalGitBeadsPath(trimmedBeadsPath) {
			gitLoader = loader.NewGitLoaderWithBeadsDir(workDir, filepath.Dir(trimmedBeadsPath))
		} else if _, repoRelPath, ok := splitHistoricalGitBeadsPath(trimmedBeadsPath); ok && repoRelPath != "" && filepath.Dir(repoRelPath) != "." {
			gitLoader = loader.NewGitLoaderWithBeadsDir(workDir, filepath.Dir(repoRelPath))
		} else {
			gitLoader = loader.NewGitLoader(workDir)
		}

		// Check if we're in a git repo first
		if _, err := gitLoader.ResolveRevision("HEAD"); err != nil {
			m.statusMsg = "❌ Time-travel requires a git repository"
			m.statusIsError = true
			return false
		}

		// Check if beads files exist at the revision
		hasBeads, err := gitLoader.HasBeadsAtRevision(revision)
		if err != nil || !hasBeads {
			m.statusMsg = fmt.Sprintf("❌ No beads history at %s (try fewer commits back)", revision)
			m.statusIsError = true
			return false
		}

		// Load historical issues with commit timestamp and tombstones
		report, err := gitLoader.LoadAtWithReport(revision)
		if err != nil {
			m.statusMsg = fmt.Sprintf("❌ Time-travel failed: %v", err)
			m.statusIsError = true
			return false
		}
		historicalIssues = report.Issues
		histAuthIssues = make([]model.Issue, 0, len(report.Issues)+len(report.TombstoneIDs))
		histAuthIssues = append(histAuthIssues, report.Issues...)
		for _, tid := range report.TombstoneIDs {
			histAuthIssues = append(histAuthIssues, model.Issue{ID: tid, Status: model.StatusTombstone})
		}
		if report.CommitSHA != "" {
			resolvedFromRev = report.CommitSHA
		}
		fromTime = report.CommitTime
	}

	toTime := m.analysisReferenceTime()
	if fromTime.IsZero() {
		fromTime = toTime
	} else {
		fromTime = fromTime.UTC()
	}
	toRev := "HEAD"
	if m.asOfRevision != "" {
		toRev = m.asOfRevision
	}

	histReadiness := newTUIReadinessIndex(histAuthIssues)
	curReadiness := m.exportReadiness()

	hasDynamicScope := m.scopeLabelFilter != "" ||
		m.scopeRepoFilter != "" ||
		m.scopeGraphRoot != "" ||
		m.activeRecipe != nil ||
		(m.workspaceMode && m.activeRepos != nil)
	useStaticCandidates := m.candidateIDs != nil &&
		m.scopeLabelFilter == "" &&
		m.scopeRepoFilter == "" &&
		m.scopeGraphRoot == "" &&
		m.activeRecipe == nil
	hasScope := hasDynamicScope || useStaticCandidates

	var fromCandidates, toCandidates map[string]bool
	if useStaticCandidates {
		fromCandidates = make(map[string]bool)
		for i := range historicalIssues {
			iss := &historicalIssues[i]
			if m.workspaceMode && m.activeRepos != nil {
				if rk := issueRepoKey(*iss); rk != "" && !m.activeRepos[rk] && !activeSourceRepos[rk] {
					continue
				}
			}
			if !m.candidateIDs[iss.ID] {
				continue
			}
			fromCandidates[iss.ID] = true
		}
		toCandidates = make(map[string]bool)
		for i := range m.issues {
			iss := &m.issues[i]
			if m.workspaceMode && m.activeRepos != nil {
				if rk := issueRepoKey(*iss); rk != "" && !m.activeRepos[rk] && !activeSourceRepos[rk] {
					continue
				}
			}
			if !m.candidateIDs[iss.ID] {
				continue
			}
			toCandidates[iss.ID] = true
		}
	} else if hasDynamicScope {
		fromCandidates = m.evaluateTimeTravelCandidates(historicalIssues, histReadiness, fromTime, activeSourceRepos, nil)
		toCandidates = m.evaluateTimeTravelCandidates(m.issues, curReadiness, toTime, activeSourceRepos, fromCandidates)
	}

	// Create snapshots and compute diff with consistent authority, candidate scope, and reference timestamps
	fromSnapshot := newScopedTimeTravelSnapshot(historicalIssues, histReadiness, fromCandidates, fromTime, toTime, resolvedFromRev, m.forceFullAnalysis)
	toSnapshot := newScopedTimeTravelSnapshot(m.issues, curReadiness, toCandidates, toTime, toTime, toRev, m.forceFullAnalysis)
	diff := analysis.CompareSnapshots(fromSnapshot, toSnapshot)
	if hasScope {
		diff.NewCycles = filterDiffCyclesForCandidates(diff.NewCycles, toCandidates)
		if diff.NewCycles == nil {
			diff.NewCycles = [][]string{}
		}
		diff.ResolvedCycles = filterDiffCyclesForCandidates(diff.ResolvedCycles, fromCandidates)
		if diff.ResolvedCycles == nil {
			diff.ResolvedCycles = [][]string{}
		}
		fromCycles := len(filterDiffCyclesForCandidates(fromSnapshot.Stats.Cycles(), fromCandidates))
		toCycles := len(filterDiffCyclesForCandidates(toSnapshot.Stats.Cycles(), toCandidates))
		diff.MetricDeltas.CycleCount = toCycles - fromCycles
		diff.Summary.CyclesIntroduced = len(diff.NewCycles)
		diff.Summary.CyclesResolved = len(diff.ResolvedCycles)
	}

	// Build lookup sets for badges
	m.newIssueIDs = make(map[string]bool)
	for _, issue := range diff.NewIssues {
		m.newIssueIDs[issue.ID] = true
	}

	m.closedIssueIDs = make(map[string]bool)
	for _, issue := range diff.ClosedIssues {
		m.closedIssueIDs[issue.ID] = true
	}

	m.reopenedIssueIDs = make(map[string]bool)
	for _, issue := range diff.ReopenedIssues {
		m.reopenedIssueIDs[issue.ID] = true
	}

	m.modifiedIssueIDs = make(map[string]bool)
	m.timeTravelModMap = make(map[string]*analysis.ModifiedIssue, len(diff.ModifiedIssues))
	for i := range diff.ModifiedIssues {
		mod := diff.ModifiedIssues[i]
		m.modifiedIssueIDs[mod.IssueID] = true
		m.timeTravelModMap[mod.IssueID] = &mod
	}

	var densityDelta float64
	if fromSnapshot != nil && fromSnapshot.Stats != nil && toSnapshot != nil && toSnapshot.Stats != nil {
		densityDelta = toSnapshot.Stats.Density - fromSnapshot.Stats.Density
	}

	m.timeTravelMode = true
	m.timeTravelDiff = diff
	m.timeTravelSince = revision
	m.timeTravelDensityDelta = densityDelta
	m.tree.SetReadOnly(true)
	m.graphView.ClearCheckDep()
	m.insightsPanel.SetCycleCutPreflight(nil)

	// Success feedback with full summary counts and graph/health deltas
	healthTrend := diff.Summary.HealthTrend
	if healthTrend == "" {
		healthTrend = "stable"
	}
	m.statusMsg = fmt.Sprintf("⏱️ Time-travel: comparing with %s (+%d ✓%d ~%d ↺%d | Δdens:%+.2f Δcyc:%+d %s)",
		revision, diff.Summary.IssuesAdded, diff.Summary.IssuesClosed, diff.Summary.IssuesModified, diff.Summary.IssuesReopened,
		densityDelta, diff.MetricDeltas.CycleCount, healthTrend)
	m.statusIsError = false

	// Rebuild list items with diff info
	m.rebuildListWithDiffInfo()
	return true
}

// exitTimeTravelMode clears time-travel state
func (m *Model) exitTimeTravelMode() {
	m.timeTravelMode = false
	m.timeTravelDiff = nil
	m.timeTravelModMap = nil
	m.timeTravelSince = ""
	m.timeTravelDensityDelta = 0
	m.newIssueIDs = nil
	m.closedIssueIDs = nil
	m.reopenedIssueIDs = nil
	m.modifiedIssueIDs = nil
	m.tree.SetReadOnly(m.beadsPath == "" || isHistoricalGitBeadsPath(m.beadsPath))
	m.graphView.ClearCheckDep()
	m.insightsPanel.SetCycleCutPreflight(nil)

	// Feedback
	m.statusMsg = "⏱️ Time-travel mode disabled"
	m.statusIsError = false

	// Rebuild list without diff info
	m.rebuildListWithDiffInfo()
}

// rebuildListWithDiffInfo recreates list items with current diff state
func (m *Model) rebuildListWithDiffInfo() {
	if m.activeRecipe != nil {
		m.applyRecipe(m.activeRecipe)
	} else {
		m.applyFilter()
	}
}

// IsTimeTravelMode returns whether time-travel mode is active
func (m Model) IsTimeTravelMode() bool {
	return m.timeTravelMode
}

// TimeTravelDiff returns the current diff (nil if not in time-travel mode)
func (m Model) TimeTravelDiff() *analysis.SnapshotDiff {
	return m.timeTravelDiff
}

func formatTimeTravelCodeSpan(raw string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r", " "), "\n", " "))
	if clean == "" {
		return "_(none)_"
	}
	maxRun, curRun := 0, 0
	for i := 0; i < len(clean); i++ {
		if clean[i] == '`' {
			curRun++
			if curRun > maxRun {
				maxRun = curRun
			}
		} else {
			curRun = 0
		}
	}
	fence := strings.Repeat("`", maxRun+1)
	if strings.HasPrefix(clean, "`") || strings.HasSuffix(clean, "`") {
		return fence + " " + clean + " " + fence
	}
	return fence + clean + fence
}

func formatTimeTravelCycle(cyc []string) string {
	if len(cyc) == 0 {
		return ""
	}
	closed := cyc
	if len(cyc) > 1 && cyc[0] != cyc[len(cyc)-1] {
		closed = make([]string, len(cyc)+1)
		copy(closed, cyc)
		closed[len(cyc)] = cyc[0]
	}
	parts := make([]string, len(closed))
	for i, id := range closed {
		parts[i] = formatTimeTravelCodeSpan(id)
	}
	return strings.Join(parts, " → ")
}

// appendTimeTravelIssueDiffMarkdown renders field-level diffs, cycle deltas, and
// snapshot-wide removed/cycle summaries inside the Detail Pane when Time-Travel is active (W29-1).
func (m *Model) appendTimeTravelIssueDiffMarkdown(sb *strings.Builder, issueID string) {
	diff := m.timeTravelDiff
	if diff == nil {
		return
	}
	since := strings.TrimSpace(m.timeTravelSince)
	if since == "" {
		since = "baseline"
	}
	sinceSpan := formatTimeTravelCodeSpan(since)

	var statusLines []string
	if m.newIssueIDs[issueID] {
		statusLines = append(statusLines, "- **Transition:** 🆕 **NEW** since "+sinceSpan)
	}
	if m.closedIssueIDs[issueID] {
		statusLines = append(statusLines, "- **Transition:** ✅ **CLOSED** since "+sinceSpan)
	}
	if m.reopenedIssueIDs[issueID] {
		statusLines = append(statusLines, "- **Transition:** ↺ **REOPENED** since "+sinceSpan)
	}
	if mod := m.timeTravelModMap[issueID]; mod != nil && len(mod.Changes) > 0 {
		statusLines = append(statusLines, fmt.Sprintf("- **Modified Fields (%d):**", len(mod.Changes)))
		limit := min(10, len(mod.Changes))
		for i := 0; i < limit; i++ {
			ch := mod.Changes[i]
			statusLines = append(statusLines, fmt.Sprintf("  - **%s:** %s → %s", ch.Field, formatTimeTravelCodeSpan(ch.OldValue), formatTimeTravelCodeSpan(ch.NewValue)))
		}
		if len(mod.Changes) > limit {
			statusLines = append(statusLines, fmt.Sprintf("  - … (+%d more field changes)", len(mod.Changes)-limit))
		}
	}
	cycleContains := func(cyc []string, target string) bool {
		for _, id := range cyc {
			if id == target {
				return true
			}
		}
		return false
	}
	for _, cyc := range diff.NewCycles {
		if cycleContains(cyc, issueID) {
			statusLines = append(statusLines, fmt.Sprintf("- **⚠ Introduced Cycle:** %s", formatTimeTravelCycle(cyc)))
		}
	}
	for _, cyc := range diff.ResolvedCycles {
		if cycleContains(cyc, issueID) {
			statusLines = append(statusLines, fmt.Sprintf("- **✓ Resolved Cycle:** %s", formatTimeTravelCycle(cyc)))
		}
	}

	hasOverview := len(diff.RemovedIssues) > 0 || len(diff.NewCycles) > 0 || len(diff.ResolvedCycles) > 0
	if len(statusLines) == 0 && !hasOverview {
		return
	}
	sb.WriteString(fmt.Sprintf("### ⏱️ Changes Since %s\n", sinceSpan))
	for _, ln := range statusLines {
		sb.WriteString(ln + "\n")
	}
	if len(statusLines) == 0 {
		sb.WriteString("- _No direct field changes on this issue._\n")
	}
	m.appendTimeTravelOverviewLines(sb)
	sb.WriteString("\n")
}

func (m *Model) appendTimeTravelOverviewMarkdown(sb *strings.Builder) {
	since := strings.TrimSpace(m.timeTravelSince)
	if since == "" {
		since = "baseline"
	}
	sb.WriteString(fmt.Sprintf("### ⏱️ Time-Travel Summary Since %s\n", formatTimeTravelCodeSpan(since)))
	if m.timeTravelDiff != nil {
		s := m.timeTravelDiff.Summary
		sb.WriteString(fmt.Sprintf("- **Delta:** +%d added • ✓%d closed • ~%d modified • ↺%d reopened • −%d removed\n",
			s.IssuesAdded, s.IssuesClosed, s.IssuesModified, s.IssuesReopened, s.IssuesRemoved))
	}
	m.appendTimeTravelOverviewLines(sb)
	sb.WriteString("\n")
}

func (m *Model) appendTimeTravelOverviewLines(sb *strings.Builder) {
	diff := m.timeTravelDiff
	if diff == nil {
		return
	}
	if len(diff.RemovedIssues) > 0 {
		limit := min(5, len(diff.RemovedIssues))
		ids := make([]string, 0, limit)
		for i := 0; i < limit; i++ {
			ids = append(ids, formatTimeTravelCodeSpan(diff.RemovedIssues[i].ID))
		}
		extra := ""
		if len(diff.RemovedIssues) > limit {
			extra = fmt.Sprintf(" (+%d more)", len(diff.RemovedIssues)-limit)
		}
		sb.WriteString(fmt.Sprintf("- **Removed Issues (%d):** %s%s\n", len(diff.RemovedIssues), strings.Join(ids, ", "), extra))
	}
	if len(diff.NewCycles) > 0 {
		limit := min(3, len(diff.NewCycles))
		parts := make([]string, 0, limit)
		for i := 0; i < limit; i++ {
			parts = append(parts, formatTimeTravelCycle(diff.NewCycles[i]))
		}
		sb.WriteString(fmt.Sprintf("- **New Cycles (%d):** %s\n", len(diff.NewCycles), strings.Join(parts, "; ")))
	}
	if len(diff.ResolvedCycles) > 0 {
		limit := min(3, len(diff.ResolvedCycles))
		parts := make([]string, 0, limit)
		for i := 0; i < limit; i++ {
			parts = append(parts, formatTimeTravelCycle(diff.ResolvedCycles[i]))
		}
		sb.WriteString(fmt.Sprintf("- **Resolved Cycles (%d):** %s\n", len(diff.ResolvedCycles), strings.Join(parts, "; ")))
	}
}

func (m *Model) scopeHistoryOrphansForActiveRepos(orphans []correlation.OrphanCandidate) ([]correlation.OrphanCandidate, float64) {
	hasRepoScope := m.workspaceMode && m.activeRepos != nil
	hasCandScope := m.candidateIDs != nil
	if !hasRepoScope && !hasCandScope {
		if len(orphans) == 0 {
			return nil, m.historyOrphanRatio
		}
		return orphans, m.historyOrphanRatio
	}
	scopedRatio := m.historyOrphanRatio
	if hasRepoScope && len(m.historyOrphanRootStats) > 0 {
		var orphanSum, totalSum int
		for _, st := range m.historyOrphanRootStats {
			include := len(st.RepoKeys) == 0
			for _, rk := range st.RepoKeys {
				if m.activeRepos[rk] {
					include = true
					break
				}
			}
			if include {
				orphanSum += st.OrphanCount
				totalSum += st.TotalCommits
			}
		}
		if totalSum > 0 {
			scopedRatio = float64(orphanSum) / float64(totalSum)
		} else {
			scopedRatio = 0
		}
	}
	if len(orphans) == 0 {
		return nil, scopedRatio
	}
	isBeadInScope := func(id string) bool {
		if hasCandScope && !m.candidateIDs[id] {
			return false
		}
		if hasRepoScope {
			iss := m.issueMap[id]
			if iss == nil {
				return false
			}
			if rk := issueRepoKey(*iss); rk != "" && !m.activeRepos[rk] {
				return false
			}
		}
		return true
	}
	out := make([]correlation.OrphanCandidate, 0, len(orphans))
	for _, o := range orphans {
		if o.ExcludedByScope {
			continue
		}
		if hasRepoScope {
			if lowSHA := strings.ToLower(strings.TrimSpace(o.SHA)); lowSHA != "" && m.historyOrphanRepoKeys != nil {
				if rk := m.historyOrphanRepoKeys[lowSHA]; rk != "" && !m.activeRepos[rk] {
					continue
				}
			}
		}
		cloned := o
		if len(o.ProbableBeads) > 0 {
			kept := make([]correlation.ProbableBead, 0, len(o.ProbableBeads))
			for _, pb := range o.ProbableBeads {
				if isBeadInScope(pb.BeadID) {
					kept = append(kept, pb)
				}
			}
			if len(kept) == 0 {
				continue
			}
			cloned.ProbableBeads = kept
		}
		if len(o.Signals) > 0 {
			keptSignals := make([]correlation.OrphanSignalHit, 0, len(o.Signals))
			for _, sig := range o.Signals {
				if sig.BeadID != "" && !isBeadInScope(sig.BeadID) {
					continue
				}
				keptSignals = append(keptSignals, sig)
			}
			cloned.Signals = keptSignals
			if len(keptSignals) != len(o.Signals) {
				cloned.SuspicionScore = correlation.ComputeOrphanSuspicionScore(keptSignals)
				if cloned.SuspicionScore < 30 {
					continue
				}
			}
		}
		out = append(out, cloned)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SuspicionScore != out[j].SuspicionScore {
			return out[i].SuspicionScore > out[j].SuspicionScore
		}
		if !out[i].Timestamp.Equal(out[j].Timestamp) {
			return out[i].Timestamp.After(out[j].Timestamp)
		}
		return out[i].SHA < out[j].SHA
	})
	return out, scopedRatio
}

func (m *Model) baselineSaveBlockedReason() string {
	if m.timeTravelMode || strings.TrimSpace(m.asOfRevision) != "" || isHistoricalGitBeadsPath(m.beadsPath) {
		return "Baseline save disabled in historical/time-travel mode"
	}
	if strings.TrimSpace(env.NoSavedConfig.Get()) != "" {
		return "Baseline save disabled (BV_NO_SAVED_CONFIG)"
	}
	if !m.workspaceMode && m.isExplicitDB && filepath.Base(filepath.Dir(m.beadsPath)) != ".beads" {
		return "Baseline save disabled for standalone --db outside a .beads directory"
	}
	return ""
}

func (m *Model) baselineStatusSummary() string {
	if m == nil || m.analysis == nil || m.analyzer == nil {
		return ""
	}
	opts := m.alertOptions()
	resolvedDir := strings.TrimSpace(opts.ProjectDir)
	if resolvedDir == "" {
		resolvedDir, _ = os.Getwd()
	}
	if resolvedDir == "" {
		return ""
	}
	baselinePath := baseline.DefaultPath(resolvedDir)
	if !baseline.Exists(baselinePath) {
		if m.baselineSaveBlockedReason() != "" {
			return "Baseline: none (read-only)"
		}
		return "Baseline: none (press S to save)"
	}
	bl, err := baseline.Load(baselinePath)
	if err != nil || bl == nil {
		if m.baselineSaveBlockedReason() != "" {
			return "Baseline: unreadable (read-only)"
		}
		return "Baseline: unreadable (press S to overwrite)"
	}
	scopedNodes, _, _ := scopedGraphTotalsForSnapshot(m.issues, m.analysis, opts.CandidateIDs)
	curCycles := len(filterDiffCyclesForCandidates(m.analysis.Cycles(), opts.CandidateIDs))
	shaTag := ""
	if len(bl.CommitSHA) >= 7 {
		shaTag = " @ " + bl.CommitSHA[:7]
	}
	scopeNote := ""
	var curScope baseline.BaselineScope
	if opts.Scope != nil {
		curScope = *opts.Scope
	}
	if !bl.MatchesScope(curScope) {
		scopeNote = " [scope mismatch]"
	}
	return fmt.Sprintf("Baseline: %s%s (Δnodes %+d, Δcyc %+d)%s",
		bl.CreatedAt.UTC().Format("2006-01-02"),
		shaTag,
		scopedNodes-bl.Stats.NodeCount,
		curCycles-bl.Stats.CycleCount,
		scopeNote)
}

func (m *Model) alertsSkippedChecksSummary() string {
	if m == nil || len(m.alertsSkippedChecks) == 0 {
		return ""
	}
	parts := make([]string, 0, min(2, len(m.alertsSkippedChecks)))
	for i, sc := range m.alertsSkippedChecks {
		if i >= 2 {
			break
		}
		label := string(sc.Type)
		if label == "" {
			label = "baseline"
		}
		if r := strings.TrimSpace(sc.Reason); r != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", label, truncateString(r, 42)))
		} else {
			parts = append(parts, label)
		}
	}
	suffix := ""
	if len(m.alertsSkippedChecks) > 2 {
		suffix = fmt.Sprintf(" (+%d more)", len(m.alertsSkippedChecks)-2)
	}
	return "⚠ Skipped checks: " + strings.Join(parts, "; ") + suffix
}

func (m *Model) saveBaselineInteractive() {
	if reason := m.baselineSaveBlockedReason(); reason != "" {
		m.statusMsg = reason
		m.statusIsError = false
		return
	}
	if m.analyzer == nil || m.analysis == nil {
		m.statusMsg = "❌ Analysis not ready to save baseline"
		m.statusIsError = true
		return
	}
	if !m.analysis.IsPhase2Ready() {
		m.statusMsg = "⏳ Wait for Phase 2 graph analysis to finish before saving baseline"
		m.statusIsError = false
		return
	}
	opts := m.alertOptions()
	resolvedDir := strings.TrimSpace(opts.ProjectDir)
	if resolvedDir == "" {
		resolvedDir, _ = os.Getwd()
	}
	if resolvedDir == "" {
		m.statusMsg = "❌ Cannot determine project directory for baseline"
		m.statusIsError = true
		return
	}
	partition := m.analyzer.CountStatusPartition()
	openCount := 0
	for _, issue := range m.issues {
		if !m.analyzer.IsCandidate(issue.ID) {
			continue
		}
		if issue.Status == model.StatusOpen || issue.Status == model.StatusInProgress {
			openCount++
		}
	}
	cycles := filterDiffCyclesForCandidates(m.analysis.Cycles(), opts.CandidateIDs)
	scopedNodes, scopedEdges, scopedDensity := scopedGraphTotalsForSnapshot(m.issues, m.analysis, opts.CandidateIDs)
	curStats := baseline.GraphStats{
		NodeCount:       scopedNodes,
		EdgeCount:       scopedEdges,
		Density:         scopedDensity,
		OpenCount:       openCount,
		ClosedCount:     partition.Closed,
		BlockedCount:    partition.Blocked,
		CycleCount:      len(cycles),
		ActionableCount: partition.Actionable,
	}
	topMetrics := baseline.TopMetrics{
		PageRank:     buildScopedBaselineMetricItems(m.analysis.PageRank(), 10, opts.CandidateIDs),
		Betweenness:  buildScopedBaselineMetricItems(m.analysis.ActiveBetweenness(), 10, opts.CandidateIDs),
		CriticalPath: buildScopedBaselineMetricItems(m.analysis.CriticalPathScore(), 10, opts.CandidateIDs),
		Hubs:         buildScopedBaselineMetricItems(m.analysis.Hubs(), 10, opts.CandidateIDs),
		Authorities:  buildScopedBaselineMetricItems(m.analysis.Authorities(), 10, opts.CandidateIDs),
	}
	bl := baseline.NewForDir(resolvedDir, curStats, topMetrics, cycles, "Saved from TUI Alerts Panel")
	bl.Scope = opts.Scope
	savePath := baseline.DefaultPath(resolvedDir)
	if err := bl.Save(savePath); err != nil {
		m.statusMsg = fmt.Sprintf("❌ Failed to save baseline: %v", err)
		m.statusIsError = true
		return
	}
	m.alerts, m.alertsSkippedChecks, m.alertsCritical, m.alertsWarning, m.alertsInfo = computeAlertsDetailedWithOptions(m.issues, m.analysis, m.analyzer, opts)
	m.recomputeVisibleAlertCounts()
	activeAfter := len(m.activeScopedAlerts())
	if activeAfter == 0 {
		m.alertsCursor = 0
	} else if m.alertsCursor >= activeAfter {
		m.alertsCursor = activeAfter - 1
	}
	m.statusMsg = fmt.Sprintf("✓ Baseline saved (%d nodes, %d edges, %d cycles)", bl.Stats.NodeCount, bl.Stats.EdgeCount, bl.Stats.CycleCount)
	m.statusIsError = false
	if m.isSplitView {
		m.updateViewportContent()
	}
}

func (f focus) String() string {
	switch f {
	case focusList:
		return "list"
	case focusDetail:
		return "detail"
	case focusBoard:
		return "board"
	case focusGraph:
		return "graph"
	case focusTree:
		return "tree"
	case focusLabelDashboard:
		return "label_dashboard"
	case focusVelocityComparison:
		return "velocity_comparison"
	case focusInsights:
		return "insights"
	case focusActionable:
		return "actionable"
	case focusRecipePicker:
		return "recipe_picker"
	case focusRepoPicker:
		return "repo_picker"
	case focusHelp:
		return "help"
	case focusQuitConfirm:
		return "quit_confirm"
	case focusTimeTravelInput:
		return "time_travel_input"
	case focusHistory:
		return "history"
	case focusAttention:
		return "attention"
	case focusLabelPicker:
		return "label_picker"
	case focusSprint:
		return "sprint"
	case focusAgentPrompt:
		return "agent_prompt"
	case focusFlowMatrix:
		return "flow_matrix"
	case focusTutorial:
		return "tutorial"
	case focusCassModal:
		return "cass_modal"
	case focusUpdateModal:
		return "update_modal"
	default:
		return "unknown"
	}
}

// FocusState returns the current focus state as a string for testing (bv-5e5q).
// This enables testing focus transitions without exposing the internal focus type.
func (m Model) FocusState() string {
	return m.focused.String()
}

// IsBoardView returns true if the board view is active (bv-5e5q).
func (m Model) IsBoardView() bool {
	return m.isBoardView
}

// IsGraphView returns true if the graph view is active (bv-5e5q).
func (m Model) IsGraphView() bool {
	return m.isGraphView
}

// IsActionableView returns true if the actionable view is active (bv-5e5q).
func (m Model) IsActionableView() bool {
	return m.isActionableView
}

// IsHistoryView returns true if the history view is active (bv-5e5q).
func (m Model) IsHistoryView() bool {
	return m.isHistoryView
}

// exportIssuesForCurrentView returns the active filtered/recipe/search-scoped
// issue slice when any filter, recipe, repo scope, or search filter is active,
// falling back to m.issues when unfiltered.
func (m *Model) exportIssuesForCurrentView() []model.Issue {
	hasViewScope := m.list.FilterState() != list.Unfiltered ||
		m.activeRecipe != nil ||
		(m.currentFilter != "" && m.currentFilter != "all") ||
		(m.workspaceMode && m.activeRepos != nil) ||
		m.candidateIDs != nil ||
		m.sortMode != SortDefault
	if !hasViewScope {
		return m.issues
	}

	visible := m.list.VisibleItems()
	if m.list.FilterState() == list.Unfiltered && m.recipeGroupingActive() && len(m.recipeListItems) > 0 {
		visible = m.recipeListItems
	}
	out := make([]model.Issue, 0, len(visible))
	for _, item := range visible {
		if issueItem, ok := item.(IssueItem); ok {
			if m.candidateIDs != nil && !m.candidateIDs[issueItem.Issue.ID] {
				continue
			}
			out = append(out, issueItem.Issue)
		}
	}
	return out
}

func isPureMermaidNodeID(id string) bool {
	if id == "" || strings.HasPrefix(id, "n_") || strings.Contains(id, "--") || strings.HasSuffix(id, "-") {
		return false
	}
	first := id[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
		return false
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return false
		}
	}
	switch strings.ToLower(id) {
	case "end", "graph", "subgraph", "flowchart", "style", "classdef", "class", "click", "linkstyle", "direction":
		return false
	}
	return true
}

func fnv32aString(s string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func escapeMermaidLabel(id string) string {
	replaced := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", " ", "\r", " ").Replace(id)
	return replaced
}

func buildMermaidNodeRefs(issues []model.Issue) map[string]string {
	ids := make([]string, 0, len(issues))
	seen := make(map[string]bool, len(issues))
	for i := range issues {
		id := issues[i].ID
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	usedAliases := make(map[string]bool, len(ids))
	refs := make(map[string]string, len(ids))
	for _, id := range ids {
		if isPureMermaidNodeID(id) {
			usedAliases[id] = true
			refs[id] = id
		}
	}
	for _, id := range ids {
		if _, ok := refs[id]; ok {
			continue
		}
		var safe strings.Builder
		safe.Grow(len(id))
		for _, r := range id {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
				safe.WriteRune(r)
			} else {
				safe.WriteByte('_')
			}
		}
		base := safe.String()
		if base == "" {
			base = "node"
		}
		alias := fmt.Sprintf("n_%s_%08x", base, fnv32aString(id))
		for suffix := 2; usedAliases[alias]; suffix++ {
			alias = fmt.Sprintf("n_%s_%08x_%d", base, fnv32aString(id), suffix)
		}
		usedAliases[alias] = true
		refs[id] = fmt.Sprintf(`%s["%s"]`, alias, escapeMermaidLabel(id))
	}
	return refs
}

func (m *Model) exportReadiness() *model.ReadinessIndex {
	if m.analyzer != nil {
		if r := m.analyzer.Readiness(); r != nil {
			return applyTUINotReadyLabels(r)
		}
	}
	return newTUIReadinessIndex(m.issues)
}

func (m *Model) isExportAuthorityComplete(readiness *model.ReadinessIndex) bool {
	return readiness != nil &&
		!m.authorityIncomplete &&
		!m.timeTravelMode &&
		m.sourceStaleReason == "" &&
		m.workspaceFailedCount == 0
}

// exportToMarkdown exports active (or all) issues to a Markdown, HTML, CSV, JSON, or Mermaid file with auto-generated filename
func (m *Model) exportToMarkdown() {
	rootDir := strings.TrimSpace(m.workDir)
	if rootDir == "" {
		rootDir = "."
	}

	issuesToExport := m.exportIssuesForCurrentView()
	readiness := m.exportReadiness()
	authorityComplete := m.isExportAuthorityComplete(readiness)
	graphIssues := m.repoScopedIssues()
	generatedAt := m.analysisReferenceTime()
	graphStats := m.analysis
	if m.workspaceMode && m.activeRepos != nil {
		scopedAnalyzer := analysis.NewAnalyzer(graphIssues)
		scopedAnalyzer.SetNow(generatedAt)
		scopedSet := make(map[string]bool, len(graphIssues))
		for i := range graphIssues {
			scopedSet[graphIssues[i].ID] = true
		}
		candidates := scopedSet
		if m.candidateIDs != nil {
			filtered := make(map[string]bool, len(m.candidateIDs))
			for id, ok := range m.candidateIDs {
				if ok && scopedSet[id] {
					filtered[id] = true
				}
			}
			candidates = filtered
		}
		scopedAnalyzer.SetReadinessScope(readiness, candidates)
		if m.forceFullAnalysis {
			fullCfg := analysis.FullAnalysisConfig()
			scopedAnalyzer.SetConfig(&fullCfg)
		}
		stats := scopedAnalyzer.Analyze()
		graphStats = &stats
	}
	if graphStats != nil && !graphStats.IsPhase2Ready() {
		graphStats.WaitForPhase2()
	}
	dataHash := analysis.ComputeDataHash(issuesToExport)
	authorityHash := m.authorityHash
	if authorityHash == "" {
		authorityHash = analysis.ComputeDataHash(graphIssues)
	}
	sourcePath := strings.TrimSpace(m.beadsPath)

	if m.activeRecipe != nil {
		exportCfg := m.activeRecipe.Export
		exportCfg.Format = strings.ToLower(strings.TrimSpace(exportCfg.Format))
		if m.activeRecipe.Sort.Field != "" || m.activeRecipe.Sort.Direction != "" {
			rCopy := *m.activeRecipe
			if strings.TrimSpace(rCopy.Name) == "" {
				rCopy.Name = "export"
			}
			rCopy.Export = exportCfg
			if valErr := rCopy.Validate(); valErr != nil {
				m.statusMsg = fmt.Sprintf("❌ Export failed: %v", valErr)
				m.statusIsError = true
				return
			}
		}
		opts, optErr := export.ResolveReportOptions(exportCfg, export.ReportOverrides{})
		if optErr != nil {
			m.statusMsg = fmt.Sprintf("❌ Export failed: %v", optErr)
			m.statusIsError = true
			return
		}
		opts.Title = "Beads Project Report"
		opts.GeneratedAt = generatedAt
		opts.View = m.activeRecipe.View
		if opts.GroupBy == "" && strings.TrimSpace(m.activeRecipe.View.GroupBy) != "" {
			opts.GroupBy = strings.TrimSpace(m.activeRecipe.View.GroupBy)
		}
		if len(m.activeRecipe.Metrics) > 0 {
			opts.Metrics = append([]string(nil), m.activeRecipe.Metrics...)
		}
		opts.GraphStats = graphStats
		opts.Readiness = readiness
		opts.AuthorityComplete = authorityComplete
		opts.GraphIssues = graphIssues
		opts.DataHash = dataHash
		opts.AuthorityHash = authorityHash
		opts.SourcePath = sourcePath

		var outPath string
		exportDate := m.analysisReferenceTime().Format("2006-01-02")
		switch opts.Format {
		case "json":
			jsonFilename := fmt.Sprintf("beads_export_%s.json", exportDate)
			outPath = jsonFilename
			if strings.TrimSpace(m.workDir) != "" {
				outPath = filepath.Join(rootDir, jsonFilename)
			}
		case "mermaid":
			mmdFilename := fmt.Sprintf("beads_export_%s.mmd", exportDate)
			outPath = mmdFilename
			if strings.TrimSpace(m.workDir) != "" {
				outPath = filepath.Join(rootDir, mmdFilename)
			}
		case "html":
			htmlFilename := strings.TrimSuffix(m.generateExportFilename(), ".md") + ".html"
			outPath = htmlFilename
			if strings.TrimSpace(m.workDir) != "" {
				outPath = filepath.Join(rootDir, htmlFilename)
			}
		case "csv":
			csvFilename := strings.TrimSuffix(m.generateExportFilename(), ".md") + ".csv"
			outPath = csvFilename
			if strings.TrimSpace(m.workDir) != "" {
				outPath = filepath.Join(rootDir, csvFilename)
			}
		default:
			filename := m.generateExportFilename()
			outPath = filename
			if strings.TrimSpace(m.workDir) != "" {
				outPath = filepath.Join(rootDir, filename)
			}
		}

		reportBytes, err := export.GenerateReport(issuesToExport, graphIssues, opts)
		if err != nil {
			m.statusMsg = fmt.Sprintf("❌ Export failed: %v", err)
			m.statusIsError = true
			return
		}
		if opts.Format == "json" && len(reportBytes) > 0 && reportBytes[len(reportBytes)-1] != '\n' {
			reportBytes = append(reportBytes, '\n')
		}
		if err := export.SafeWriteOutput(outPath, reportBytes, 0o644); err != nil {
			m.statusMsg = fmt.Sprintf("❌ Export failed: %v", err)
			m.statusIsError = true
			return
		}
		m.statusMsg = fmt.Sprintf("✅ Exported %d issues to %s", len(issuesToExport), outPath)
		m.statusIsError = false
		return
	}

	// Generate smart filename: beads_report_<project>_YYYY-MM-DD.md
	filename := m.generateExportFilename()
	outPath := filename
	if strings.TrimSpace(m.workDir) != "" {
		outPath = filepath.Join(rootDir, filename)
	}

	defaultOpts, optErr := export.ResolveReportOptions(recipe.ExportConfig{}, export.ReportOverrides{})
	if optErr != nil {
		m.statusMsg = fmt.Sprintf("❌ Export failed: %v", optErr)
		m.statusIsError = true
		return
	}
	defaultOpts.Title = "Beads Project Report"
	defaultOpts.GeneratedAt = generatedAt
	defaultOpts.GraphStats = graphStats
	defaultOpts.Readiness = readiness
	defaultOpts.AuthorityComplete = authorityComplete
	defaultOpts.GraphIssues = graphIssues
	defaultOpts.DataHash = dataHash
	defaultOpts.AuthorityHash = authorityHash
	defaultOpts.SourcePath = sourcePath

	reportBytes, err := export.GenerateReport(issuesToExport, graphIssues, defaultOpts)
	if err != nil {
		m.statusMsg = fmt.Sprintf("❌ Export failed: %v", err)
		m.statusIsError = true
		return
	}

	if err := export.SafeWriteOutput(outPath, reportBytes, 0o644); err != nil {
		m.statusMsg = fmt.Sprintf("❌ Export failed: %v", err)
		m.statusIsError = true
		return
	}

	m.statusMsg = fmt.Sprintf("✅ Exported %d issues to %s", len(issuesToExport), outPath)
	m.statusIsError = false
}

// generateExportFilename creates a smart filename based on project and date
func (m *Model) generateExportFilename() string {
	// Resolve project name from m.workDir when available, falling back to CWD
	projectName := "beads"
	projectDir := strings.TrimSpace(m.workDir)
	if projectDir == "" {
		if cwd, err := os.Getwd(); err == nil {
			projectDir = cwd
		}
	}
	if projectDir != "" {
		projectName = filepath.Base(projectDir)
		// Sanitize: replace spaces and special chars with underscores
		projectName = strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
				return r
			}
			return '_'
		}, projectName)
	}

	// Format: beads_report_<project>_YYYY-MM-DD.md
	timestamp := m.analysisReferenceTime().Format("2006-01-02")
	return fmt.Sprintf("beads_report_%s_%s.md", projectName, timestamp)
}

// renderTimeTravelPrompt renders the time-travel revision input overlay
func (m *Model) renderTimeTravelPrompt() string {
	t := m.theme

	boxStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Primary).
		Padding(1, 3).
		Align(lipgloss.Center)

	titleStyle := t.Renderer.NewStyle().
		Foreground(t.Primary).
		Bold(true)

	subtitleStyle := t.Renderer.NewStyle().
		Foreground(t.Subtext).
		Italic(true)

	exampleStyle := t.Renderer.NewStyle().
		Foreground(t.Secondary)

	keyStyle := t.Renderer.NewStyle().
		Foreground(t.Primary).
		Bold(true)

	textStyle := t.Renderer.NewStyle().
		Foreground(t.Base.GetForeground())

	// Build content
	content := titleStyle.Render("⏱️  Time-Travel Mode") + "\n\n" +
		subtitleStyle.Render("Compare current state with a historical revision") + "\n\n" +
		m.timeTravelInput.View() + "\n\n" +
		exampleStyle.Render("Examples: HEAD~5, main, v1.0.0, 2024-01-01, abc123") + "\n\n" +
		textStyle.Render("Press ") + keyStyle.Render("Enter") + textStyle.Render(" to compare, ") +
		keyStyle.Render("Esc") + textStyle.Render(" to cancel")

	box := boxStyle.Render(content)

	return lipgloss.Place(
		m.width,
		m.height-1,
		lipgloss.Center,
		lipgloss.Center,
		box,
	)
}

func (m *Model) copyTextToClipboardCmd(text, success string) tea.Cmd {
	m.clipboardRequestID++
	return copyToClipboardStatusCmd(text, success, m.clipboardRequestID)
}

func (m *Model) copyIssueIDByIDCmd(issueID string) tea.Cmd {
	if issueID == "" {
		m.statusMsg = "❌ No issue selected"
		m.statusIsError = true
		return nil
	}
	return m.copyTextToClipboardCmd(
		issueID,
		fmt.Sprintf("📋 Copied %s to clipboard", issueID),
	)
}

// formatMarkdownInlineCodeSpan formats s as a CommonMark §6.1 inline code span
// preserving any backticks inside POSIX single-quoted shell commands (W41-4).
func formatMarkdownInlineCodeSpan(s string) string {
	clean := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
	maxRun := 0
	curRun := 0
	for i := 0; i < len(clean); i++ {
		if clean[i] == '`' {
			curRun++
			if curRun > maxRun {
				maxRun = curRun
			}
		} else {
			curRun = 0
		}
	}
	delim := strings.Repeat("`", maxRun+1)
	if clean == "" {
		return delim + delim
	}
	if clean[0] == '`' || clean[len(clean)-1] == '`' ||
		(clean[0] == ' ' && clean[len(clean)-1] == ' ' && strings.TrimSpace(clean) != "") {
		return delim + " " + clean + " " + delim
	}
	return delim + clean + delim
}

// copyIssueToClipboard formats the selected issue as Markdown and returns a
// bounded asynchronous clipboard command.
func (m *Model) copyIssueToClipboard() tea.Cmd {
	issuePtr, errMsg := m.selectedIssueForActionWithReason()
	if issuePtr == nil {
		m.statusMsg = errMsg
		m.statusIsError = true
		return nil
	}
	issue := *issuePtr

	// Format issue as Markdown
	var sb strings.Builder

	sb.WriteString(fmt.Sprintf("# %s %s\n\n", GetTypeIconMD(string(issue.IssueType)), issue.Title))
	sb.WriteString(fmt.Sprintf("**ID:** %s  \n", issue.ID))
	sb.WriteString(fmt.Sprintf("**Status:** %s  \n", strings.ToUpper(string(issue.Status))))
	sb.WriteString(fmt.Sprintf("**Priority:** P%d  \n", issue.Priority))
	if issue.Assignee != "" {
		sb.WriteString(fmt.Sprintf("**Assignee:** @%s  \n", issue.Assignee))
	}
	sb.WriteString(fmt.Sprintf("**Created:** %s  \n", issue.CreatedAt.Format("2006-01-02")))
	if issue.DueDate != nil {
		sb.WriteString(fmt.Sprintf("**Due:** %s  \n", issue.DueDate.Format("2006-01-02")))
	}
	if issue.DeferUntil != nil {
		sb.WriteString(fmt.Sprintf("**Deferred Until:** %s  \n", issue.DeferUntil.Format("2006-01-02")))
	}
	if issue.ExternalRef != nil && *issue.ExternalRef != "" {
		sb.WriteString(fmt.Sprintf("**External Ref:** %s  \n", *issue.ExternalRef))
	}

	if len(issue.Labels) > 0 {
		sb.WriteString(fmt.Sprintf("**Labels:** %s  \n", strings.Join(issue.Labels, ", ")))
	}

	if issue.Description != "" {
		sb.WriteString(fmt.Sprintf("\n## Description\n\n%s\n", issue.Description))
	}

	if issue.Design != "" {
		sb.WriteString(fmt.Sprintf("\n## Design\n\n%s\n", issue.Design))
	}

	if issue.AcceptanceCriteria != "" {
		sb.WriteString(fmt.Sprintf("\n## Acceptance Criteria\n\n%s\n", issue.AcceptanceCriteria))
	}

	if issue.Notes != "" {
		sb.WriteString(fmt.Sprintf("\n## Notes\n\n%s\n", issue.Notes))
	}

	// Dependencies
	if len(issue.Dependencies) > 0 {
		sb.WriteString("\n## Dependencies\n\n")
		for _, dep := range issue.Dependencies {
			if dep == nil {
				continue
			}
			sb.WriteString(fmt.Sprintf("- %s (%s)\n", dep.DependsOnID, dep.Type))
		}
	}

	// Comments
	if len(issue.Comments) > 0 {
		var commentLines []string
		for _, c := range issue.Comments {
			if c == nil || strings.TrimSpace(c.Text) == "" {
				continue
			}
			header := strings.TrimSpace(c.Author)
			if header == "" {
				header = "Comment"
			}
			if !c.CreatedAt.IsZero() {
				header += fmt.Sprintf(" (%s)", c.CreatedAt.Format("2006-01-02"))
			}
			commentLines = append(commentLines, fmt.Sprintf("- **%s:** %s", header, strings.TrimSpace(c.Text)))
		}
		if len(commentLines) > 0 {
			sb.WriteString("\n## Comments\n\n")
			for _, line := range commentLines {
				sb.WriteString(line + "\n")
			}
		}
	}

	return m.copyTextToClipboardCmd(
		sb.String(),
		fmt.Sprintf("📋 Copied %s to clipboard", issue.ID),
	)
}

// showCassSessionModal queues a lookup without running external processes in Update.
func canDeriveWorkspaceFromTrackerOrigin(origin *model.IssueOrigin) bool {
	if origin == nil {
		return false
	}
	td := strings.TrimSpace(origin.TrackerDirectory)
	if td == "" {
		return false
	}
	if strings.TrimSpace(origin.Tracker) != "" {
		return true
	}
	base := filepath.Base(filepath.Clean(td))
	return base == ".beads" || base == "_beads"
}

func (m *Model) showCassSessionModal() tea.Cmd {
	issuePtr := m.focusedIssueForSessions()
	if issuePtr == nil {
		m.statusMsg = "No issue selected"
		m.statusIsError = false
		return nil
	}
	issue := issuePtr.Clone()
	m.cancelCassLookup()
	if m.cassDetector == nil {
		m.cassDetector = cass.NewDetector()
	}
	budget := cassLookupBudget()
	if m.cassCorrelator == nil || m.cassWorkspace != m.workDir {
		// Each search may use the whole budget: a slow first search must not
		// be cut short by the searcher's own shorter default (#212).
		searcher := cass.NewSearcherWithOptions(m.cassDetector, cass.WithSearchTimeout(max(budget, cass.DefaultSearchTimeout)))
		m.cassCorrelator = cass.NewCorrelator(searcher, cass.NewCache(), m.workDir)
		m.cassWorkspace = m.workDir
	}
	m.attachHistoryCassLookup()
	ctx, cancel := context.WithCancel(context.Background())
	localID := ""
	issueWorkspace := ""
	if issue.Origin != nil {
		localID = strings.TrimSpace(issue.Origin.LocalID)
		issueWorkspace = strings.TrimSpace(issue.Origin.WorkingDirectory)
		if issueWorkspace == "" && canDeriveWorkspaceFromTrackerOrigin(issue.Origin) {
			issueWorkspace = strings.TrimSpace(cass.WorkspaceFromBeadsPath(filepath.Join(filepath.Clean(strings.TrimSpace(issue.Origin.TrackerDirectory)), "issues.jsonl")))
		}
	}
	if issueWorkspace == "" {
		issueWorkspace = strings.TrimSpace(m.workDir)
	}
	if issueWorkspace == "" {
		issueWorkspace = strings.TrimSpace(cass.WorkspaceFromBeadsPath(m.beadsPath))
	}
	request := &cassSessionRequest{
		cancel: cancel, beadID: issue.ID, localID: localID, issueWorkspace: issueWorkspace,
		focus:          m.focused,
		dataGeneration: m.semanticDataGeneration, workDir: m.workDir,
		status: "Looking up sessions for " + issue.ID + "… (V/Esc cancel)",
		budget: budget,
	}
	m.cassRequest = request
	m.statusMsg = request.status
	m.statusIsError = false
	detector, correlator := m.cassDetector, m.cassCorrelator
	return func() tea.Msg {
		defer cancel()
		msg := cassSessionsLoadedMsg{request: request}
		if ctx.Err() != nil {
			return msg
		}
		// Health has its own two-second bound; cancellation suppresses any
		// subsequent query even if the health probe was already running.
		msg.status = detector.Check()
		if ctx.Err() != nil || (msg.status != cass.StatusHealthy && msg.status != cass.StatusNeedsIndex) {
			return msg
		}
		searchCtx, searchCancel := context.WithTimeout(ctx, request.budget)
		defer searchCancel()
		msg.result = correlator.Correlate(searchCtx, &issue)
		return msg
	}
}

func (m *Model) cassLookupIsCurrent(request *cassSessionRequest) bool {
	if request == nil || request != m.cassRequest || request.focus != m.focused ||
		request.dataGeneration != m.semanticDataGeneration || request.workDir != m.workDir ||
		m.showQuitConfirm || m.showHelp || m.showTutorial || m.showAgentPrompt || m.showUpdateModal ||
		m.showAlertsPanel || m.showLabelHealthDetail || m.showLabelGraphAnalysis || m.showLabelDrilldown ||
		m.showTimeTravelPrompt || m.showRecipePicker || m.showRepoPicker || m.showLabelPicker ||
		(m.focused == focusList && m.list.FilterState() == list.Filtering) ||
		(m.focused == focusBoard && m.board.IsSearchMode()) ||
		(m.focused == focusHistory && (m.historyView.IsSearchActive() || m.historyView.FileTreeHasFocus())) {
		return false
	}
	issue := m.focusedIssueForSessions()
	return issue != nil && issue.ID == request.beadID
}

type cassPrefetchTickMsg struct {
	gen    uint64
	beadID string
}

type cassPrefetchDoneMsg struct {
	gen    uint64
	beadID string
	result cass.CorrelationResult
}

func (m *Model) ensureCassCorrelator() {
	if m.cassDetector == nil {
		m.cassDetector = cass.NewDetector()
	}
	if m.cassCorrelator == nil || m.cassWorkspace != m.workDir {
		budget := cassLookupBudget()
		searcher := cass.NewSearcherWithOptions(m.cassDetector, cass.WithSearchTimeout(max(budget, cass.DefaultSearchTimeout)))
		m.cassCorrelator = cass.NewCorrelator(searcher, cass.NewCache(), m.workDir)
		m.cassWorkspace = m.workDir
	}
	m.attachHistoryCassLookup()
}

func (m *Model) cassPrefetchBlocked() bool {
	if m.showQuitConfirm || m.showHelp || m.showTutorial || m.showAgentPrompt || m.showUpdateModal ||
		m.showAlertsPanel || m.showLabelHealthDetail || m.showLabelGraphAnalysis || m.showLabelDrilldown ||
		m.showTimeTravelPrompt || m.showRecipePicker || m.showRepoPicker || m.showLabelPicker || m.showCassModal {
		return true
	}
	switch m.focused {
	case focusList:
		return m.list.FilterState() == list.Filtering
	case focusDetail:
		return false
	case focusHistory:
		return m.historyView.IsSearchActive() || m.historyView.FileTreeHasFocus()
	default:
		return true
	}
}

func (m *Model) cancelCassPrefetch() {
	if m.cassPrefetchCancel != nil {
		m.cassPrefetchCancel()
		m.cassPrefetchCancel = nil
	}
	m.cassPrefetchGen++
	m.cassPrefetchLastID = ""
}

func (m *Model) scheduleCassPrefetch() tea.Cmd {
	if m.cassStatus != cass.StatusHealthy || m.cassRequest != nil || m.cassPrefetchBlocked() {
		return nil
	}
	issuePtr := m.focusedIssueForSessions()
	if issuePtr == nil || issuePtr.ID == "" {
		return nil
	}
	if m.cassCorrelator != nil && m.cassCorrelator.GetCached(issuePtr.ID) != nil {
		return nil
	}
	if m.cassPrefetchLastID == issuePtr.ID {
		return nil
	}
	if m.cassPrefetchCancel != nil {
		m.cassPrefetchCancel()
		m.cassPrefetchCancel = nil
	}
	m.cassPrefetchGen++
	gen := m.cassPrefetchGen
	beadID := issuePtr.ID
	m.cassPrefetchLastID = beadID
	return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg {
		return cassPrefetchTickMsg{gen: gen, beadID: beadID}
	})
}

func (m *Model) cancelCassLookup() {
	m.cancelCassPrefetch()
	if request := m.cassRequest; request != nil {
		request.cancel()
		if m.statusMsg == request.status {
			m.statusMsg = ""
		}
		m.cassRequest = nil
	}
}

// triggerSelfUpdateAction handles pressing 'U': when no update is cached yet
// and no rollback backup exists, it kicks off an active async release check
// instead of falsely claiming the current binary is the latest version.
func (m *Model) triggerSelfUpdateAction() tea.Cmd {
	canRollback := updater.CanRollback()
	if (!m.updateAvailable || m.updateTag == "") && !canRollback {
		m.statusMsg = "Checking for updates..."
		m.statusIsError = false
		return manualCheckUpdateCmd()
	}
	m.showSelfUpdateModal()
	return nil
}

// showSelfUpdateModal shows the self-update modal (bv-182)
func (m *Model) showSelfUpdateModal() {
	canRollback := updater.CanRollback()
	if (!m.updateAvailable || m.updateTag == "") && !canRollback {
		m.statusMsg = "No update available - you're running the latest version"
		m.statusIsError = false
		return
	}

	tag := m.updateTag
	url := m.updateURL
	if !m.updateAvailable {
		tag = ""
		url = ""
	}

	// Create and show the modal
	m.recordSavedViewFocus()
	m.updateModal = NewUpdateModal(tag, url, m.theme)
	m.updateModal.SetCanRollback(canRollback)
	m.updateModal.SetSize(m.width, m.height)
	m.showUpdateModal = true
	m.focused = m.restoreTopModalOrListFocus()
}

func (m *Model) refreshVisibleUpdateNotice() {
	if m.isSplitView || m.showDetails {
		m.updateViewportContent()
	}
}

// getCassSessionCount returns the cached session count for the selected bead (bv-y836)
// Returns 0 if no sessions found, cass not available, or no bead selected.
// This method only checks the cache - it never triggers new correlation requests.
func (m *Model) getCassSessionCount() int {
	if m.cassCorrelator == nil {
		return 0
	}

	issuePtr := m.focusedIssueForSessions()
	if issuePtr == nil {
		return 0
	}
	issueItem := IssueItem{Issue: *issuePtr}

	// Check the cache for this bead
	if hint := m.cassCorrelator.GetCached(issueItem.Issue.ID); hint != nil {
		if len(hint.Results) == 0 {
			return 0
		}
		return hint.ResultCount
	}
	return 0
}

func parseCommandLine(input string) ([]string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, nil
	}

	var args []string
	var current strings.Builder
	inSingle := false
	inDouble := false

	flush := func() {
		if current.Len() == 0 {
			return
		}
		args = append(args, current.String())
		current.Reset()
	}

	for i := 0; i < len(input); {
		ch := input[i]
		if inSingle {
			if ch == '\'' {
				inSingle = false
				i++
				continue
			}
			current.WriteByte(ch)
			i++
			continue
		}
		if inDouble {
			switch ch {
			case '"':
				inDouble = false
				i++
				continue
			case '\\':
				if i+1 >= len(input) {
					return nil, fmt.Errorf("unterminated escape")
				}
				next := input[i+1]
				// In double quotes, only treat \" and \\ as escapes; otherwise preserve backslash.
				if next == '"' || next == '\\' {
					current.WriteByte(next)
					i += 2
					continue
				}
				current.WriteByte('\\')
				i++
				continue
			default:
				current.WriteByte(ch)
				i++
				continue
			}
		}

		switch ch {
		case ' ', '\t', '\n', '\r':
			flush()
			i++
		case '\'':
			inSingle = true
			i++
		case '"':
			inDouble = true
			i++
		case '\\':
			if i+1 >= len(input) {
				return nil, fmt.Errorf("unterminated escape")
			}
			next := input[i+1]
			if next == ' ' || next == '\t' || next == '\n' || next == '\r' || next == '\\' || next == '"' || next == '\'' {
				current.WriteByte(next)
				i += 2
				continue
			}
			current.WriteByte('\\')
			i++
		default:
			current.WriteByte(ch)
			i++
		}
	}

	if inSingle {
		return nil, fmt.Errorf("unterminated single quote")
	}
	if inDouble {
		return nil, fmt.Errorf("unterminated double quote")
	}
	flush()
	return args, nil
}

type editorCommandKind int

const (
	editorCommandOK editorCommandKind = iota
	editorCommandEmpty
	editorCommandTerminal
	editorCommandForbidden
)

type allowlistedGUIEditorKind int

const (
	allowlistedGUIEditorUnknown allowlistedGUIEditorKind = iota
	allowlistedGUIEditorOpenText
	allowlistedGUIEditorXdgOpen
	allowlistedGUIEditorCode
	allowlistedGUIEditorCodeInsiders
	allowlistedGUIEditorCursor
	allowlistedGUIEditorGedit
	allowlistedGUIEditorKate
	allowlistedGUIEditorXed
	allowlistedGUIEditorNotepad
)

var terminalEditorExecutables = map[string]bool{
	"vim":     true,
	"vi":      true,
	"nvim":    true,
	"nano":    true,
	"emacs":   true,
	"pico":    true,
	"joe":     true,
	"ne":      true,
	"helix":   true,
	"hx":      true,
	"micro":   true,
	"kakoune": true,
	"kak":     true,
	"jed":     true,
	"mg":      true,
	"mcedit":  true,
}

var forbiddenEditorExecutables = map[string]bool{
	// Shells and command interpreters.
	"sh":         true,
	"bash":       true,
	"zsh":        true,
	"fish":       true,
	"cmd":        true,
	"powershell": true,
	"pwsh":       true,
}

func normalizeExecutableBase(executable string) string {
	executable = strings.TrimSpace(executable)
	if executable == "" {
		return ""
	}
	base := executable
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	base = strings.ToLower(base)
	return strings.TrimSuffix(base, ".exe")
}

func classifyEditorCommand(editorArgs []string) (string, editorCommandKind) {
	if len(editorArgs) == 0 {
		return "", editorCommandEmpty
	}
	base := normalizeExecutableBase(editorArgs[0])
	if base == "" {
		return "", editorCommandEmpty
	}
	if terminalEditorExecutables[base] {
		return base, editorCommandTerminal
	}
	if forbiddenEditorExecutables[base] {
		return base, editorCommandForbidden
	}
	return base, editorCommandOK
}

func allowlistedGUIEditorKindForBase(base string) allowlistedGUIEditorKind {
	switch base {
	case "open":
		return allowlistedGUIEditorOpenText
	case "xdg-open":
		return allowlistedGUIEditorXdgOpen
	case "code":
		return allowlistedGUIEditorCode
	case "code-insiders":
		return allowlistedGUIEditorCodeInsiders
	case "cursor":
		return allowlistedGUIEditorCursor
	case "gedit":
		return allowlistedGUIEditorGedit
	case "kate":
		return allowlistedGUIEditorKate
	case "xed":
		return allowlistedGUIEditorXed
	case "notepad":
		return allowlistedGUIEditorNotepad
	default:
		return allowlistedGUIEditorUnknown
	}
}

func allowlistedGUIEditorDisplayName(kind allowlistedGUIEditorKind) string {
	switch kind {
	case allowlistedGUIEditorOpenText:
		return "default text editor"
	case allowlistedGUIEditorXdgOpen:
		return "default app"
	case allowlistedGUIEditorCode:
		return "code"
	case allowlistedGUIEditorCodeInsiders:
		return "code-insiders"
	case allowlistedGUIEditorCursor:
		return "cursor"
	case allowlistedGUIEditorGedit:
		return "gedit"
	case allowlistedGUIEditorKate:
		return "kate"
	case allowlistedGUIEditorXed:
		return "xed"
	case allowlistedGUIEditorNotepad:
		return "notepad"
	default:
		return "editor"
	}
}

var allowGUIEditorLaunchInTest atomic.Bool

func isGUIFallbackSuppressed() bool {
	return env.TestMode.Get() != "" || env.NoBrowser.Get() != ""
}

func startAllowlistedGUIEditor(kind allowlistedGUIEditorKind, targetFile string) (allowlistedGUIEditorKind, error) {
	testAllowed := allowGUIEditorLaunchInTest.Load()
	if env.TestMode.Get() != "" && !testAllowed {
		return kind, fmt.Errorf("GUI editor launch suppressed in test mode")
	}
	if env.NoBrowser.Get() != "" && !testAllowed {
		switch kind {
		case allowlistedGUIEditorOpenText, allowlistedGUIEditorXdgOpen:
			return kind, fmt.Errorf("browser-capable opener %s suppressed when BV_NO_BROWSER is set", allowlistedGUIEditorDisplayName(kind))
		}
	}
	noDesktopFallback := isGUIFallbackSuppressed()
	switch kind {
	case allowlistedGUIEditorOpenText:
		return kind, exec.Command("open", "-t", targetFile).Start()
	case allowlistedGUIEditorXdgOpen:
		return kind, exec.Command("xdg-open", targetFile).Start()
	case allowlistedGUIEditorCode:
		if runtime.GOOS == "darwin" && !noDesktopFallback {
			// Prefer launching the app directly so we don't depend on the `code` CLI being installed in PATH.
			if err := exec.Command("open", "-a", "Visual Studio Code", targetFile).Start(); err == nil {
				return kind, nil
			}
		}
		if _, err := exec.LookPath("code"); err == nil {
			return kind, exec.Command("code", targetFile).Start()
		}
		if runtime.GOOS == "linux" && !noDesktopFallback {
			if _, err := exec.LookPath("xdg-open"); err == nil {
				return allowlistedGUIEditorXdgOpen, exec.Command("xdg-open", targetFile).Start()
			}
		}
		return kind, fmt.Errorf("code not found in PATH")
	case allowlistedGUIEditorCodeInsiders:
		if runtime.GOOS == "darwin" && !noDesktopFallback {
			// Prefer launching the app directly so we don't depend on the `code-insiders` CLI being installed in PATH.
			if err := exec.Command("open", "-a", "Visual Studio Code - Insiders", targetFile).Start(); err == nil {
				return kind, nil
			}
		}
		if _, err := exec.LookPath("code-insiders"); err == nil {
			return kind, exec.Command("code-insiders", targetFile).Start()
		}
		if runtime.GOOS == "linux" && !noDesktopFallback {
			if _, err := exec.LookPath("xdg-open"); err == nil {
				return allowlistedGUIEditorXdgOpen, exec.Command("xdg-open", targetFile).Start()
			}
		}
		return kind, fmt.Errorf("code-insiders not found in PATH")
	case allowlistedGUIEditorCursor:
		if runtime.GOOS == "darwin" && !noDesktopFallback {
			// Prefer launching the app directly so we don't depend on the `cursor` CLI being installed in PATH.
			if err := exec.Command("open", "-a", "Cursor", targetFile).Start(); err == nil {
				return kind, nil
			}
		}
		if _, err := exec.LookPath("cursor"); err == nil {
			return kind, exec.Command("cursor", targetFile).Start()
		}
		if runtime.GOOS == "linux" && !noDesktopFallback {
			if _, err := exec.LookPath("xdg-open"); err == nil {
				return allowlistedGUIEditorXdgOpen, exec.Command("xdg-open", targetFile).Start()
			}
		}
		return kind, fmt.Errorf("cursor not found in PATH")
	case allowlistedGUIEditorGedit:
		return kind, exec.Command("gedit", targetFile).Start()
	case allowlistedGUIEditorKate:
		return kind, exec.Command("kate", targetFile).Start()
	case allowlistedGUIEditorXed:
		return kind, exec.Command("xed", targetFile).Start()
	case allowlistedGUIEditorNotepad:
		return kind, exec.Command("notepad", targetFile).Start()
	default:
		return kind, fmt.Errorf("unsupported editor")
	}
}

// openInEditor opens the beads file in the user's preferred editor.
// For terminal editors (vim, helix, nano, etc.) it exports the focused issue as
// frontmatter markdown, suspends the TUI, launches the editor, and returns a
// tea.Cmd that will produce an editorExitMsg when the editor exits (bv-134).
// For GUI editors it launches them in the background as before.
// Uses m.beadsPath which respects issues.jsonl (canonical per beads upstream).
func (m *Model) openInEditor() tea.Cmd {
	if m.brUpdateInFlight {
		m.statusMsg = "⏳ Finish the current tracker update before editing another issue"
		m.statusIsError = false
		return nil
	}

	// Determine editor - prefer GUI editors that work in background
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}

	ignoredEditorBase := ""
	var requestedEditorKind allowlistedGUIEditorKind
	if editor != "" {
		editorArgs, err := parseCommandLine(editor)
		if err != nil {
			m.statusMsg = fmt.Sprintf("❌ Invalid $EDITOR/$VISUAL: %v", err)
			m.statusIsError = true
			return nil
		}

		editorBase, kind := classifyEditorCommand(editorArgs)
		switch kind {
		case editorCommandTerminal:
			// Smart dispatch: suspend TUI and launch terminal editor with issue markdown (bv-134)
			return m.launchTerminalEditor(editorArgs)
		case editorCommandForbidden:
			m.statusMsg = fmt.Sprintf("❌ Refusing to run %s as editor (shell/interpreter). Set $EDITOR to a GUI editor", editorBase)
			m.statusIsError = true
			return nil
		case editorCommandEmpty:
			m.statusMsg = "❌ Invalid $EDITOR/$VISUAL: empty command"
			m.statusIsError = true
			return nil
		default:
			requestedEditorKind = allowlistedGUIEditorKindForBase(editorBase)
			if requestedEditorKind == allowlistedGUIEditorUnknown {
				ignoredEditorBase = editorBase
				editor = ""
			}
		}
	}
	// GUI editors operate on a real text export, so require an explicit loaded
	// JSONL with the same verified writable source. Never discover a different
	// cwd project for historical/workspace views, or hand SQLite to a text editor.
	beadsFile, err := m.guiEditorPath()
	if err != nil {
		m.editorFailure(err.Error(), "")
		return nil
	}

	// If no editor set, try platform-specific GUI options (suppressed in test/no-browser mode)
	if editor == "" && requestedEditorKind == allowlistedGUIEditorUnknown && !isGUIFallbackSuppressed() {
		switch runtime.GOOS {
		case "darwin":
			requestedEditorKind = allowlistedGUIEditorOpenText
		case "windows":
			requestedEditorKind = allowlistedGUIEditorNotepad
		case "linux":
			// Try xdg-open first, then common GUI editors
			for _, tryEditor := range []string{"xdg-open", "code", "code-insiders", "cursor", "gedit", "kate", "xed"} {
				if _, err := exec.LookPath(tryEditor); err == nil {
					requestedEditorKind = allowlistedGUIEditorKindForBase(tryEditor)
					break
				}
			}
		}
	}

	if requestedEditorKind == allowlistedGUIEditorUnknown {
		m.statusMsg = "❌ No GUI editor found. Set $EDITOR to a GUI editor"
		m.statusIsError = true
		return nil
	}

	actualKind, err := startAllowlistedGUIEditor(requestedEditorKind, beadsFile)
	if err != nil {
		m.statusMsg = fmt.Sprintf("❌ Failed to open editor: %v", err)
		m.statusIsError = true
		return nil
	}
	requestedEditorKind = actualKind

	if ignoredEditorBase != "" {
		m.statusMsg = fmt.Sprintf("📝 Opened in %s (ignored $EDITOR=%s)", allowlistedGUIEditorDisplayName(requestedEditorKind), ignoredEditorBase)
	} else {
		m.statusMsg = fmt.Sprintf("📝 Opened in %s", allowlistedGUIEditorDisplayName(requestedEditorKind))
	}
	m.statusIsError = false
	return nil
}

func (m *Model) resolveLiveIssue(id string, fallback *model.Issue) *model.Issue {
	if id == "" && fallback != nil {
		id = fallback.ID
	}
	if id == "" {
		return nil
	}
	if m.issueMap != nil {
		if live := m.issueMap[id]; live != nil {
			return live
		}
	}
	for i := range m.issues {
		if m.issues[i].ID == id {
			iss := m.issues[i]
			return &iss
		}
	}
	if fallback != nil {
		cp := *fallback
		return &cp
	}
	return nil
}

// selectedIssueForActionWithReason resolves the currently focused issue across
// list (handling both IssueItem and IssueGroupItem), detail, board, graph,
// actionable, insights, flow matrix, tree, and history views.
func (m *Model) selectedIssueForActionWithReason() (*model.Issue, string) {
	if m.showLabelDrilldown {
		return nil, "❌ No issue selected in label drilldown"
	}
	switch m.focused {
	case focusBoard:
		sel := m.board.SelectedIssue()
		if sel == nil {
			return nil, "❌ No issue selected"
		}
		return m.resolveLiveIssue(sel.ID, sel), ""
	case focusGraph:
		sel := m.graphView.SelectedIssue()
		if sel == nil {
			return nil, "❌ No issue selected"
		}
		return m.resolveLiveIssue(sel.ID, sel), ""
	case focusActionable:
		id := m.actionableView.SelectedIssueID()
		if id == "" {
			return nil, "❌ No issue selected"
		}
		if iss := m.resolveLiveIssue(id, nil); iss != nil {
			return iss, ""
		}
		return nil, "❌ No issue selected"
	case focusInsights:
		id := m.insightsPanel.SelectedIssueID()
		if id == "" {
			return nil, "❌ No issue selected"
		}
		if iss := m.resolveLiveIssue(id, nil); iss != nil {
			return iss, ""
		}
		return nil, "❌ No issue selected"
	case focusFlowMatrix:
		if m.flowDetailID != "" {
			if iss := m.resolveLiveIssue(m.flowDetailID, nil); iss != nil {
				return iss, ""
			}
		}
		if sel := m.flowMatrix.SelectedDrilldownIssue(); sel != nil {
			return m.resolveLiveIssue(sel.ID, sel), ""
		}
		if len(m.flowMatrix.drilldownIssues) > 0 && m.flowMatrix.drilldownCursor >= 0 && m.flowMatrix.drilldownCursor < len(m.flowMatrix.drilldownIssues) {
			fallback := m.flowMatrix.drilldownIssues[m.flowMatrix.drilldownCursor]
			return m.resolveLiveIssue(fallback.ID, &fallback), ""
		}
		return nil, "❌ No issue selected"
	case focusTree:
		sel := m.tree.SelectedIssue()
		if sel == nil {
			return nil, "❌ No issue selected"
		}
		return m.resolveLiveIssue(sel.ID, sel), ""
	case focusSprint:
		sel := m.selectedSprintIssue()
		if sel == nil {
			return nil, "❌ No issue selected in sprint view"
		}
		return sel, ""
	case focusHistory:
		var id string
		if m.historyView.IsHotspotsMode() {
			id = m.historyView.SelectedHotspotPrimaryBeadID()
		} else if m.historyView.IsOrphansMode() {
			if pb := m.historyView.SelectedOrphanProbableBead(); pb != nil {
				id = pb.BeadID
			}
		} else if m.historyView.IsGitMode() {
			id = m.historyView.SelectedRelatedBeadID()
		} else {
			id = m.historyView.SelectedBeadID()
		}
		if id == "" {
			return nil, "❌ No issue selected"
		}
		if iss := m.resolveLiveIssue(id, nil); iss != nil {
			return iss, ""
		}
		return nil, "❌ No issue selected"
	case focusLabelDashboard:
		return nil, "❌ No issue selected in label dashboard"
	case focusAttention:
		return nil, "❌ No issue selected in attention view"
	case focusVelocityComparison:
		return nil, "❌ No issue selected in velocity view"
	case focusDetail:
		if m.flowDetailID != "" {
			if iss := m.resolveLiveIssue(m.flowDetailID, nil); iss != nil {
				return iss, ""
			}
		}
		if m.isTreeView {
			sel := m.tree.SelectedIssue()
			if sel == nil {
				return nil, "❌ No issue selected"
			}
			return m.resolveLiveIssue(sel.ID, sel), ""
		}
	}

	selectedItem := m.list.SelectedItem()
	if selectedItem == nil {
		return nil, "❌ No issue selected"
	}
	switch typed := selectedItem.(type) {
	case IssueItem:
		return m.resolveLiveIssue(typed.Issue.ID, &typed.Issue), ""
	case IssueGroupItem:
		visible := m.list.VisibleItems()
		for idx := m.listIndexInBounds() + 1; idx < len(visible); idx++ {
			if ii, ok := visible[idx].(IssueItem); ok {
				return m.resolveLiveIssue(ii.Issue.ID, &ii.Issue), ""
			}
			if _, isGroup := visible[idx].(IssueGroupItem); isGroup {
				break
			}
		}
		if m.activeRecipe != nil {
			for _, raw := range m.recipeListItems {
				if ii, ok := raw.(IssueItem); ok && m.recipeGroupKey(ii.Issue) == typed.Key {
					return m.resolveLiveIssue(ii.Issue.ID, &ii.Issue), ""
				}
			}
		}
		return nil, "❌ No issue selected"
	default:
		return nil, "❌ Invalid item type"
	}
}

func (m *Model) selectedIssueForAction() *model.Issue {
	iss, _ := m.selectedIssueForActionWithReason()
	return iss
}

func (m *Model) selectedIssueIDForEditor() string {
	if iss := m.selectedIssueForAction(); iss != nil {
		return iss.ID
	}
	return ""
}

// launchTerminalEditor exports the focused issue as frontmatter markdown, suspends
// the TUI, and launches the terminal editor. Returns a tea.Cmd for tea.ExecProcess (bv-134).
func (m *Model) launchTerminalEditor(editorArgs []string) tea.Cmd {
	// Get the currently focused issue across views
	selectedIssue, errMsg := m.selectedIssueForActionWithReason()
	if selectedIssue == nil {
		m.statusMsg = errMsg
		m.statusIsError = true
		return nil
	}
	issue := selectedIssue.Clone()
	if err := editorOriginError(issue.Origin); err != nil {
		m.editorFailure(err.Error(), "")
		return nil
	}
	if m.beadsPath == "" && m.sourceReload == nil {
		m.editorFailure("live source cannot be reloaded after editing", "")
		return nil
	}
	if len(editorArgs) == 0 {
		m.editorFailure("No terminal editor configured", "")
		return nil
	}
	session := &editorSession{issue: issue, sourcePath: m.beadsPath, sourceVersion: m.sourceVersion, reload: m.sourceReload}
	m.editorSession = session
	if err := m.validateEditorSession(session); err != nil {
		m.editorSession = nil
		m.editorFailure(err.Error(), "")
		return nil
	}

	// Export the issue as frontmatter markdown
	content := exportIssueFrontmatter(issue)

	// Write to a temp file
	tmpFile, err := os.CreateTemp("", "bv-edit-*.md")
	if err != nil {
		m.statusMsg = fmt.Sprintf("❌ Failed to create temp file: %v", err)
		m.statusIsError = true
		return nil
	}
	if _, err := tmpFile.WriteString(content); err != nil {
		tmpFile.Close()
		os.Remove(tmpFile.Name())
		m.statusMsg = fmt.Sprintf("❌ Failed to write temp file: %v", err)
		m.statusIsError = true
		return nil
	}
	if err := tmpFile.Close(); err != nil {
		m.editorFailure(fmt.Sprintf("Failed to close editor draft: %v", err), tmpFile.Name())
		return nil
	}

	// Build the editor command: editorArgs[0] is the binary, rest are flags, then the file
	cmdArgs := append(append([]string(nil), editorArgs[1:]...), tmpFile.Name())
	editorCmd := exec.Command(editorArgs[0], cmdArgs...)
	editorCmd.Stdin = os.Stdin
	editorCmd.Stdout = os.Stdout
	editorCmd.Stderr = os.Stderr

	issueID := issue.ID
	originalContent := content
	tmpPath := tmpFile.Name()

	m.statusMsg = fmt.Sprintf("📝 Opening %s in %s...", issue.ID, filepath.Base(editorArgs[0]))
	m.statusIsError = false

	return tea.ExecProcess(editorCmd, func(err error) tea.Msg {
		return editorExitMsg{
			issueID:  issueID,
			tmpFile:  tmpPath,
			original: originalContent,
			session:  session,
			err:      err,
		}
	})
}

func (m *Model) guiEditorPath() (string, error) {
	if m.beadsPath == "" || isHistoricalGitBeadsPath(m.beadsPath) || !strings.EqualFold(filepath.Ext(m.beadsPath), ".jsonl") {
		return "", fmt.Errorf("no live JSONL text source; use a terminal $EDITOR for a verified live issue (historical views are read-only)")
	}
	selected := m.selectedIssueForAction()
	if selected == nil {
		return "", fmt.Errorf("no issue selected with a verified live source")
	}
	current := m.issueMap[selected.ID]
	if current == nil {
		return "", fmt.Errorf("selected issue is no longer loaded")
	}
	if err := editorOriginError(current.Origin); err != nil {
		return "", err
	}
	if m.sourceStaleReason != "" {
		return "", fmt.Errorf("source needs a successful refresh before editing")
	}
	path, err := filepath.Abs(m.beadsPath)
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return "", fmt.Errorf("resolve live JSONL: %w", err)
	}
	if filepath.Dir(path) != current.Origin.TrackerDirectory {
		return "", fmt.Errorf("JSONL does not belong to the selected tracker; use a terminal $EDITOR")
	}
	if err := loader.RevalidateIssueOrigin(path, *current.Origin); err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("live JSONL is not a readable regular file")
	}
	return path, nil
}

// exportIssueFrontmatter renders an issue as a markdown document with YAML frontmatter.
// This format is used for terminal editor dispatch so users can edit fields inline (bv-134).
func exportIssueFrontmatter(issue model.Issue) string {
	var sb strings.Builder
	sb.WriteString("---\n")
	sb.WriteString(fmt.Sprintf("title: %s\n", yamlEscapeString(issue.Title)))
	sb.WriteString(fmt.Sprintf("priority: %d\n", issue.Priority))
	sb.WriteString(fmt.Sprintf("status: %s\n", yamlEscapeString(string(issue.Status))))
	if issue.Assignee != "" {
		sb.WriteString(fmt.Sprintf("assignee: %s\n", yamlEscapeString(issue.Assignee)))
	} else {
		sb.WriteString("assignee:\n")
	}
	sb.WriteString(fmt.Sprintf("type: %s\n", yamlEscapeString(string(issue.IssueType))))
	if len(issue.Labels) > 0 {
		escapedLabels := make([]string, len(issue.Labels))
		for i, l := range issue.Labels {
			escapedLabels[i] = yamlEscapeString(l)
		}
		sb.WriteString(fmt.Sprintf("# labels (read-only): [%s]\n", strings.Join(escapedLabels, ", ")))
	}
	sb.WriteString("---\n\n")
	if issue.Description != "" {
		sb.WriteString(issue.Description)
		sb.WriteString("\n")
	}
	return sb.String()
}

// yamlEscapeString escapes a string for safe inclusion in YAML frontmatter.
// Wraps in quotes if the string contains special YAML characters.
func yamlEscapeString(s string) string {
	if s == "" {
		return `""`
	}
	// If the string contains characters that need quoting in YAML
	if strings.ContainsAny(s, ":#{}[]|>&*!%@`,?\\\"'\n") ||
		strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") {
		// Use double-quoted YAML scalar with escaping
		escaped := strings.ReplaceAll(s, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		escaped = strings.ReplaceAll(escaped, "\n", `\n`)
		return `"` + escaped + `"`
	}
	return s
}

// parseIssueFrontmatter parses YAML frontmatter from a markdown document.
// Returns a map of field names to values for changed fields (bv-134).
func parseIssueFrontmatter(content string) map[string]string {
	fields := make(map[string]string)

	// Find frontmatter delimiters
	if !strings.HasPrefix(content, "---\n") {
		return fields
	}
	endIdx := strings.Index(content[4:], "\n---")
	if endIdx < 0 {
		return fields
	}
	frontmatter := content[4 : 4+endIdx]

	for _, line := range strings.Split(frontmatter, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		colonIdx := strings.Index(line, ":")
		if colonIdx < 0 {
			continue
		}
		key := strings.TrimSpace(line[:colonIdx])
		value := strings.TrimSpace(line[colonIdx+1:])
		// Strip surrounding quotes if present and unescape in a single pass
		// to correctly handle sequences like \\n (literal backslash + n).
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
			var unescaped strings.Builder
			unescaped.Grow(len(value))
			for i := 0; i < len(value); i++ {
				if value[i] == '\\' && i+1 < len(value) {
					switch value[i+1] {
					case '\\':
						unescaped.WriteByte('\\')
					case '"':
						unescaped.WriteByte('"')
					case 'n':
						unescaped.WriteByte('\n')
					default:
						unescaped.WriteByte(value[i+1])
					}
					i++ // skip the escaped character
				} else {
					unescaped.WriteByte(value[i])
				}
			}
			value = unescaped.String()
		}
		if key != "" {
			fields[key] = value
		}
	}
	return fields
}

// parseBodyFromFrontmatter extracts the body text after the closing --- frontmatter delimiter.
// Uses strings.TrimRight for trailing whitespace only, and strips at most two leading newlines
// (the blank line between --- and body) to preserve significant leading whitespace in the
// description (e.g., indented code blocks).
func parseBodyFromFrontmatter(content string) string {
	if !strings.HasPrefix(content, "---\n") {
		return content
	}
	endIdx := strings.Index(content[4:], "\n---")
	if endIdx < 0 {
		return ""
	}
	body := content[4+endIdx+4:] // skip past "\n---"
	// Strip the expected separator (1-2 newlines between closing --- and body)
	// but preserve any further leading whitespace that may be significant.
	body = strings.TrimLeft(body, "\n")
	body = strings.TrimRight(body, " \t\n\r")
	return body
}

// DisableInternalWatcher stops the Model's internal single-file watcher so an
// external multi-candidate watcher channel can manage all sibling sources
// across unlimited .jsonl <-> .db authority switches without duplicate or
// orphaned watchers.
func (m *Model) DisableInternalWatcher() {
	if m.watcher != nil {
		m.watcher.Stop()
		m.watcher = nil
	}
	m.syncInternalWatchedPath()
}

func (m *Model) syncInternalWatchedPath() {
	if m == nil || m.internalWatchedPath == nil {
		return
	}
	var p string
	if m.backgroundWorker != nil {
		p = m.backgroundWorker.beadsPath
	} else if m.watcher != nil {
		p = m.watcher.Path()
	}
	m.internalWatchedPath.Store(&p)
}

// InternalWatchedPath returns the filesystem path currently watched internally
// by the Model's BackgroundWorker or single-file Watcher, or "" if none.
// Safe for concurrent calls from source-reload goroutines.
func (m *Model) InternalWatchedPath() string {
	if m == nil || m.internalWatchedPath == nil {
		return ""
	}
	if ptr := m.internalWatchedPath.Load(); ptr != nil {
		return *ptr
	}
	return ""
}

// Stop cleans up resources (file watcher, instance lock, background worker, etc.)
// Should be called when the program exits
func (m *Model) cancelOwnedAnalysis() {
	if m == nil {
		return
	}
	if m.analysisCancel != nil {
		m.analysisCancel()
		m.analysisCancel = nil
	}
	m.ownedAnalysis = nil
}

func (m *Model) Stop() {
	ownedAnalysis := m.ownedAnalysis
	m.cancelOwnedAnalysis()
	if ownedAnalysis != nil {
		ownedAnalysis.WaitForPhase2()
	}
	m.cancelHistoryLoad()
	m.cancelCausalityLoad()
	m.cancelPhase2Preparation()
	m.cancelCassLookup()
	if m.editorCancel != nil {
		m.editorCancel()
		m.editorCancel = nil
	}
	if m.sourceReloadCancel != nil {
		m.sourceReloadCancel()
		m.sourceReloadCancel = nil
	}
	if m.bdRefreshCancel != nil {
		m.bdRefreshCancel()
		m.bdRefreshCancel = nil
	}
	if m.backgroundWorker != nil {
		m.backgroundWorker.Stop()
		m.backgroundWorker = nil
	}
	if m.watcher != nil {
		m.watcher.Stop()
		m.watcher = nil
	}
	m.syncInternalWatchedPath()
	if m.instanceLock != nil {
		m.instanceLock.Release()
	}
	if len(m.pooledIssues) > 0 {
		loader.ReturnIssuePtrsToPool(m.pooledIssues)
		m.pooledIssues = nil
	}
	if m.snapshot != nil && m.snapshot.hasPooledIssues() {
		m.snapshot.releasePooledIssues()
	}
}

// clearAttentionOverlay leaves the attention view (bv-117) and returns focus
// to the list. It is a no-op when the attention view is not active, so view
// switches can call it unconditionally.
func (m *Model) clearAttentionOverlay() {
	if m.focused == focusAttention {
		m.focused = focusList
	}
	if m.savedViewFocus == focusAttention {
		m.savedViewFocus = focusList
	}
}

// refreshAttentionView recomputes the label attention ranking for the current
// issue set and feeds the navigable attention view.
func (m *Model) refreshAttentionView() {
	cfg := analysis.DefaultLabelHealthConfig()
	m.attentionCache = analysis.ComputeLabelAttentionScoresWithScope(m.repoScopedIssues(), cfg, m.analysisReferenceTime().UTC(), m.exportReadiness(), m.candidateIDs)
	m.attentionCached = true
	m.attentionView.SetData(m.attentionCache)
	height := m.height - 1
	if height < 3 {
		height = 3
	}
	m.attentionView.SetSize(m.mainContentWidth(), height)
}

// refreshActionableView rebuilds the execution plan for the current issue set
// while preserving the selected issue ID and active Batch What-If selection when still present.
func (m *Model) refreshActionableView() {
	prevSelectedID := m.actionableView.SelectedIssueID()
	prevBatch := m.actionableView.WhatIfBatchIDs()
	scopedIssues := m.repoScopedIssues()
	analyzer := analysis.NewAnalyzer(scopedIssues)
	analyzer.SetNow(m.analysisReferenceTime())
	if m.analyzer != nil {
		candidates := m.candidateIDs
		if m.workspaceMode && m.activeRepos != nil {
			scopedSet := make(map[string]bool, len(scopedIssues))
			for i := range scopedIssues {
				scopedSet[scopedIssues[i].ID] = true
			}
			if candidates != nil {
				filtered := make(map[string]bool, len(candidates))
				for id, ok := range candidates {
					if ok && scopedSet[id] {
						filtered[id] = true
					}
				}
				candidates = filtered
			} else {
				candidates = scopedSet
			}
		}
		analyzer.SetReadinessScope(m.analyzer.Readiness(), candidates)
	}
	plan := analyzer.GetExecutionPlanWithOptions(tuiNotReadyLabels())
	m.actionableView = NewActionableModel(plan, m.theme)
	var scopedStats *analysis.GraphStats
	etaStats := m.analysis
	if m.workspaceMode && m.activeRepos != nil {
		if m.forceFullAnalysis {
			fullCfg := analysis.FullAnalysisConfig()
			analyzer.SetConfig(&fullCfg)
		}
		s := analyzer.Analyze()
		scopedStats = &s
		etaStats = scopedStats
	}
	if capSum := m.computeGlobalCapacitySummary(scopedIssues, scopedStats); capSum != nil && capSum.TotalMinutes > 0 {
		m.actionableView.SetCapacitySummary(fmt.Sprintf("1a %.1fd · 2a %.1fd · 4a %.1fd · %.0f%% par",
			capSum.Days1Agent, capSum.Days2Min, capSum.Days4Min, capSum.ParallelizablePct))
	}
	var etaCtx *analysis.ETAContext
	if scopedStats != nil {
		etaCtx = analysis.NewETAContext(m.candidateScopedIssues(), scopedStats, analyzer.Now())
	} else {
		etaCtx = m.etaContext()
	}
	issueByID := make(map[string]model.Issue, len(scopedIssues))
	for _, iss := range scopedIssues {
		issueByID[iss.ID] = iss
	}
	etaMap := make(map[string]string)
	whatIfMap := make(map[string]actionableWhatIf)
	for _, track := range plan.Tracks {
		for _, item := range track.Items {
			if etaCtx != nil {
				if iss, ok := issueByID[item.ID]; ok {
					eta := etaCtx.EstimateForIssue(iss, 1)
					if eta.EstimatedDays > 0 && !eta.ETADate.IsZero() {
						etaMap[item.ID] = fmt.Sprintf("~%.1fd", eta.EstimatedDays)
					}
				}
			}
			if len(item.UnblocksIDs) > 0 {
				if delta, err := analyzer.ComputeWhatIfDeltaFromStats(item.ID, etaStats); err == nil && delta != nil {
					whatIfMap[item.ID] = actionableWhatIf{
						DirectUnblocks:     delta.DirectUnblocks,
						TransitiveUnblocks: delta.TransitiveUnblocks,
						EstimatedDaysSaved: delta.EstimatedDaysSaved,
					}
				}
			}
		}
	}
	if len(etaMap) > 0 {
		m.actionableView.SetETAByID(etaMap)
	}
	if riskMap := m.activeScopeRiskMap(); len(riskMap) > 0 {
		m.actionableView.SetRiskByID(riskMap)
	}
	if len(whatIfMap) > 0 {
		m.actionableView.SetWhatIfByID(whatIfMap)
	}
	m.actionableView.SetSize(m.mainContentWidth(), m.height-2)
	if len(prevBatch) > 0 {
		planIDs := make(map[string]bool)
		for _, track := range plan.Tracks {
			for _, item := range track.Items {
				planIDs[item.ID] = true
			}
		}
		kept := make([]string, 0, len(prevBatch))
		for _, id := range prevBatch {
			if planIDs[id] {
				m.actionableView.ToggleWhatIfBatch(id)
				kept = append(kept, id)
			}
		}
		if len(kept) > 0 {
			m.actionableView.SetWhatIfBatchResult(analyzer.ComputeWhatIfBatch(kept, etaStats))
		}
	}
	if prevSelectedID != "" {
		_ = m.actionableView.SelectIssueByID(prevSelectedID)
	}
}

// buildLabelDashboardExtras computes scoped 4-week velocity sparklines and attention ranks
// for the Label Dashboard table (W28-5).
func (m *Model) buildLabelDashboardExtras(scopedIssues []model.Issue, refNow time.Time) map[string]labelDashboardExtra {
	extras := make(map[string]labelDashboardExtra)
	trendByLabel := make(map[string]string, len(m.labelHealthCache.Labels))
	for _, lh := range m.labelHealthCache.Labels {
		trendByLabel[lh.Label] = lh.Velocity.TrendDirection
	}
	velIssues := m.candidateScopedIssues()
	histVel := analysis.ComputeAllHistoricalVelocity(velIssues, 4, refNow)
	for _, lv := range histVel {
		var counts []int
		maxVal := 0
		for i := len(lv.WeeklyVelocity) - 1; i >= 0; i-- {
			c := lv.WeeklyVelocity[i].Closed
			counts = append(counts, c)
			if c > maxVal {
				maxVal = c
			}
		}
		sym := "→"
		switch trendByLabel[lv.Label] {
		case "improving", "accelerating":
			sym = "↗"
		case "declining", "decelerating":
			sym = "↘"
		case "erratic":
			sym = "~"
		}
		e := extras[lv.Label]
		e.Sparkline = buildSparkline(counts, maxVal)
		e.TrendSymbol = sym
		extras[lv.Label] = e
	}
	cfg := analysis.DefaultLabelHealthConfig()
	attn := analysis.ComputeLabelAttentionScoresWithScope(scopedIssues, cfg, refNow, m.exportReadiness(), m.candidateIDs)
	for _, a := range attn.Labels {
		e := extras[a.Label]
		e.AttentionRank = a.Rank
		e.AttentionScore = a.NormalizedScore
		extras[a.Label] = e
	}
	return extras
}

// populateLabelHealthDetailExtras computes cross-label flow, 4-week sparkline, attention rank,
// and blockage cascade tree for the selected label health detail modal (W28-5).
func (m *Model) populateLabelHealthDetailExtras(label string) {
	m.labelHealthDetailFlow = m.getCrossFlowsForLabel(label)
	m.labelHealthDetailSparkline = ""
	m.labelHealthDetailTrendSym = ""
	m.labelHealthDetailAttention = nil
	m.labelHealthDetailCascade = nil
	m.labelHealthDetailCooccurrence = nil
	m.labelHealthDetailTopUnblocks = nil

	scopedIssues := m.repoScopedIssues()
	refNow := m.analysisReferenceTime().UTC()
	cfg := analysis.DefaultLabelHealthConfig()
	velIssues := m.candidateScopedIssues()
	trendDir := ""
	if m.labelHealthDetail != nil && m.labelHealthDetail.Label == label {
		trendDir = m.labelHealthDetail.Velocity.TrendDirection
	}
	for _, lv := range analysis.ComputeAllHistoricalVelocity(velIssues, 4, refNow) {
		if lv.Label != label {
			continue
		}
		var counts []int
		maxVal := 0
		for i := len(lv.WeeklyVelocity) - 1; i >= 0; i-- {
			c := lv.WeeklyVelocity[i].Closed
			counts = append(counts, c)
			if c > maxVal {
				maxVal = c
			}
		}
		m.labelHealthDetailSparkline = buildSparkline(counts, maxVal)
		switch trendDir {
		case "improving", "accelerating":
			m.labelHealthDetailTrendSym = "↗"
		case "declining", "decelerating":
			m.labelHealthDetailTrendSym = "↘"
		case "erratic":
			m.labelHealthDetailTrendSym = "~"
		default:
			m.labelHealthDetailTrendSym = "→"
		}
		break
	}
	attn := analysis.ComputeLabelAttentionScoresWithScope(scopedIssues, cfg, refNow, m.exportReadiness(), m.candidateIDs)
	for i := range attn.Labels {
		if attn.Labels[i].Label == label {
			entry := attn.Labels[i]
			m.labelHealthDetailAttention = &entry
			break
		}
	}
	flow := analysis.ComputeCrossLabelFlowWithScope(scopedIssues, cfg, m.candidateIDs)
	cascades := analysis.ComputeBlockageCascadeAtWithScope(scopedIssues, flow, cfg, refNow, m.exportReadiness(), m.candidateIDs)
	visibleScoped := make(map[string]bool, len(velIssues))
	for _, iss := range velIssues {
		visibleScoped[iss.ID] = true
	}
	for i := range cascades.Cascades {
		if cascades.Cascades[i].SourceLabel == label {
			c := cascades.Cascades[i]
			m.labelHealthDetailCascade = &c
			for _, rec := range c.Recommendations {
				if m.candidateIDs == nil || visibleScoped[rec.IssueID] {
					m.labelHealthDetailTopUnblocks = append(m.labelHealthDetailTopUnblocks, rec)
				}
			}
			break
		}
	}
	if cooc := analysis.GetLabelCooccurrence(velIssues); len(cooc[label]) > 0 {
		items := make([]labelCount, 0, len(cooc[label]))
		for peer, cnt := range cooc[label] {
			if peer == label || cnt <= 0 {
				continue
			}
			items = append(items, labelCount{Label: peer, Count: cnt})
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].Count != items[j].Count {
				return items[i].Count > items[j].Count
			}
			return items[i].Label < items[j].Label
		})
		if len(items) > 5 {
			items = items[:5]
		}
		m.labelHealthDetailCooccurrence = items
	}
}

// refreshLabelViews refreshes active label dashboard, health detail, drilldown,
// and velocity comparison sub-views when underlying data or Phase 2 metrics update.
func (m *Model) refreshLabelViews(underlyingFocus focus) {
	needLabelHealth := underlyingFocus == focusLabelDashboard || m.showLabelHealthDetail || m.showLabelDrilldown
	needVelocity := m.showVelocityComparison || underlyingFocus == focusVelocityComparison
	if !needLabelHealth && !needVelocity {
		return
	}
	scopedIssues := m.repoScopedIssues()
	refNow := m.analysisReferenceTime().UTC()
	if needLabelHealth {
		cfg := analysis.DefaultLabelHealthConfig()
		labelStats := m.analysis
		if m.workspaceMode && m.activeRepos != nil {
			_, labelStats, _ = m.activeScopeAnalysis()
		}
		m.labelHealthCache = analysis.ComputeAllLabelHealthWithScope(scopedIssues, cfg, refNow, labelStats, m.exportReadiness(), m.candidateIDs)
		m.labelHealthCached = true
		m.labelDashboard.SetData(m.labelHealthCache.Labels)
		m.labelDashboard.SetExtras(m.buildLabelDashboardExtras(scopedIssues, refNow))
		m.labelDashboard.SetSize(m.mainContentWidth(), m.height-1)
	}
	if m.showLabelHealthDetail && m.labelHealthDetail != nil {
		target := m.labelHealthDetail.Label
		var updated *analysis.LabelHealth
		for i := range m.labelHealthCache.Labels {
			if m.labelHealthCache.Labels[i].Label == target {
				lh := m.labelHealthCache.Labels[i]
				updated = &lh
				break
			}
		}
		if updated != nil {
			m.labelHealthDetail = updated
			m.populateLabelHealthDetailExtras(target)
		} else {
			m.showLabelHealthDetail = false
			m.labelHealthDetail = nil
			m.labelHealthDetailSparkline = ""
			m.labelHealthDetailTrendSym = ""
			m.labelHealthDetailAttention = nil
			m.labelHealthDetailCascade = nil
		}
	}
	if m.showLabelDrilldown && m.labelDrilldownLabel != "" {
		m.labelDrilldownIssues = m.filterIssuesByLabel(m.labelDrilldownLabel)
		if m.showLabelGraphAnalysis {
			sg := analysis.ComputeLabelSubgraph(m.candidateScopedIssues(), m.labelDrilldownLabel)
			pr := analysis.ComputeLabelPageRank(sg)
			cp := analysis.ComputeLabelCriticalPath(sg)
			m.labelGraphAnalysisResult = &LabelGraphAnalysisResult{
				Label:        m.labelDrilldownLabel,
				Subgraph:     sg,
				PageRank:     pr,
				CriticalPath: cp,
			}
		}
	}
	if m.showVelocityComparison || underlyingFocus == focusVelocityComparison {
		m.velocityComparison.SetDataAt(m.candidateScopedIssues(), refNow)
		bodyHeight := m.height - 1
		if bodyHeight < 5 {
			bodyHeight = 5
		}
		m.velocityComparison.SetSize(m.mainContentWidth(), bodyHeight)
	}
}

// canScrollShortcutsSidebar reports whether the shortcuts sidebar (;) should
// intercept the given scroll key without stealing keys from active text inputs,
// pickers, overlays, or detail panes.
func (m *Model) canScrollShortcutsSidebar(key string) bool {
	if !m.sidebarVisible() {
		return false
	}
	if m.showHelp || m.showTutorial || m.showTimeTravelPrompt ||
		m.showLabelPicker || m.showRepoPicker || m.showRecipePicker ||
		m.showAgentPrompt || m.showCassModal || m.showUpdateModal || m.showAlertsPanel || m.showQuitConfirm {
		return false
	}
	if m.list.FilterState() == list.Filtering || m.isTextInputActive() || m.historyView.IsSearching() {
		return false
	}
	switch key {
	case "ctrl+j", "ctrl+k":
		if m.focused == focusBoard && m.board.IsDetailShown() {
			return false
		}
		if m.focused == focusTree && (m.treeDetailsEnabled || m.tree.IsDetailShown()) {
			return false
		}
		if m.focused == focusInsights && m.insightsPanel.showDetailPanel {
			return false
		}
		return true
	case "pgup", "pgdown":
		switch m.focused {
		case focusDetail, focusGraph, focusTree, focusActionable, focusFlowMatrix,
			focusInsights, focusAttention, focusLabelDashboard, focusVelocityComparison, focusHistory, focusSprint:
			return false
		case focusBoard:
			return !m.board.IsDetailShown() && len(m.board.columns[m.board.actualFocusedCol()]) <= 1
		case focusList:
			return m.list.Paginator.TotalPages <= 1
		default:
			return true
		}
	default:
		return false
	}
}

// isTextInputActive reports whether an embedded text input (list filter, time-travel
// prompt, label picker, board search, or history search) is currently capturing printable runes.
func (m *Model) isTextInputActive() bool {
	if m.list.FilterState() == list.Filtering {
		return true
	}
	if m.focused == focusTimeTravelInput {
		return true
	}
	if m.focused == focusLabelPicker && m.showLabelPicker {
		return true
	}
	if m.focused == focusBoard && m.board.IsSearchMode() {
		return true
	}
	if m.focused == focusHistory && m.historyReportIsCurrent() && m.historyView.IsSearchActive() {
		return true
	}
	return false
}

// closeTutorial persists tutorial progress, resets close state, and restores
// the focus active before the tutorial opened.
func (m *Model) closeTutorial() {
	m.showTutorial = false
	m.tutorialModel.SetContextMode(false)
	m.focused = m.restoreFocusFromTutorial()
	if err := m.tutorialModel.SaveProgress(); err != nil {
		debug.Log("tutorial: saving progress failed: %v", err)
	}
	m.tutorialModel.ResetClose()
}

// handleAttentionKeys handles keys while the attention view has focus:
// j/k/g/G move, Enter opens the label drilldown for the selected label,
// 1-9 apply a label filter to the list by rank, and ]/Esc/q close the view.
// Unhandled keys report handled=false so global bindings still work.
func (m *Model) handleAttentionKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	s := msg.String()
	switch {
	case s == "]" || s == "esc" || s == "q":
		m.clearAttentionOverlay()
		m.statusMsg = ""
		return m, nil, true
	case len(s) == 1 && s[0] >= '1' && s[0] <= '9':
		idx := int(s[0] - '1')
		label := m.attentionView.LabelAt(idx)
		if label == "" {
			return m, nil, true
		}
		m.setActiveRecipe(nil)
		m.currentFilter = "label:" + label
		m.applyFilter()
		m.statusMsg = fmt.Sprintf("Filtered to label %s (attention #%d)", label, idx+1)
		m.statusIsError = false
		return m, m.pendingSemanticFilterCmd(), true
	}
	label, handled := m.attentionView.Update(msg)
	if !handled {
		return m, nil, false
	}
	if label != "" {
		m.labelDrilldownLabel = label
		m.labelDrilldownIssues = m.filterIssuesByLabel(label)
		m.showLabelDrilldown = true
		m.statusMsg = fmt.Sprintf("Label %s: %d issues • esc closes", label, len(m.labelDrilldownIssues))
		m.statusIsError = false
	}
	return m, nil, true
}

// ════════════════════════════════════════════════════════════════════════════
// ALERTS PANEL (bv-168)
// ════════════════════════════════════════════════════════════════════════════

// computeAlerts calculates drift alerts for the current issues using the
// already-computed graph stats/analyzer, falling back to CWD for baseline lookup.
func computeAlerts(issues []model.Issue, stats *analysis.GraphStats, analyzer *analysis.Analyzer) ([]drift.Alert, int, int, int) {
	return computeAlertsForDir(issues, stats, analyzer, "")
}

type alertComputeOptions struct {
	ProjectDir     string
	BeadsPath      string
	CandidateIDs   map[string]bool
	Scope          *baseline.BaselineScope
	SkipSourceDiff bool
}

func (m *Model) alertOptions() alertComputeOptions {
	if m == nil {
		return alertComputeOptions{}
	}
	label := strings.TrimSpace(m.scopeLabelFilter)
	repo := strings.TrimSpace(m.scopeRepoFilter)
	recipeName := strings.TrimSpace(m.scopeRecipeFilter)
	graphRoot := strings.TrimSpace(m.scopeGraphRoot)
	var scope *baseline.BaselineScope
	if label != "" || repo != "" || recipeName != "" || graphRoot != "" || m.workspaceMode {
		scope = &baseline.BaselineScope{
			Label:     label,
			Repo:      repo,
			Recipe:    recipeName,
			GraphRoot: graphRoot,
			Workspace: m.workspaceMode,
		}
	}
	return alertComputeOptions{
		ProjectDir:     m.workDir,
		BeadsPath:      m.beadsPath,
		CandidateIDs:   m.candidateIDs,
		Scope:          scope,
		SkipSourceDiff: m.asOfRevision != "" || isHistoricalGitBeadsPath(m.beadsPath) || m.isExplicitDB || m.workspaceMode,
	}
}

func detectLocalSourceDiffsForUI(beadsPath, projectDir string) []datasource.SourceDiff {
	if beadsPath == "" || isHistoricalGitBeadsPath(beadsPath) {
		return nil
	}
	if _, explicitFile, _ := datasource.ExplicitBeadsDBSource(); explicitFile {
		return nil
	}
	beadsDir := filepath.Dir(beadsPath)
	if beadsDir == "" || beadsDir == "." || loader.IsBDWorkspace(beadsDir) {
		return nil
	}
	sources, err := datasource.DiscoverSources(datasource.DiscoveryOptions{
		BeadsDir:               beadsDir,
		RepoPath:               projectDir,
		ValidateAfterDiscovery: true,
		SkipWorktreeSources:    true,
	})
	if err != nil || len(sources) < 2 {
		return nil
	}
	diffOpts := datasource.DefaultDiffOptions()
	diffOpts.MaxDifferences = 0
	diffs, err := datasource.CheckAllSourcesConsistent(sources, diffOpts)
	if err != nil {
		return nil
	}
	return diffs
}

func buildScopedBaselineMetricItems(scores map[string]float64, limit int, candidateIDs map[string]bool) []baseline.MetricItem {
	if candidateIDs == nil {
		return buildBaselineMetricItems(scores, limit)
	}
	filtered := make(map[string]float64, len(candidateIDs))
	for id, val := range scores {
		if candidateIDs[id] {
			filtered[id] = val
		}
	}
	return buildBaselineMetricItems(filtered, limit)
}

// computeAlertsForDir calculates drift alerts for the current issues against
// <projectDir>/.bv/baseline.json (when present) and <projectDir>/.bv/drift.yaml,
// falling back to CWD only when projectDir is empty.
func computeAlertsForDir(issues []model.Issue, stats *analysis.GraphStats, analyzer *analysis.Analyzer, projectDir string) ([]drift.Alert, int, int, int) {
	return computeAlertsWithOptions(issues, stats, analyzer, alertComputeOptions{ProjectDir: projectDir})
}

func computeAlertsWithOptions(issues []model.Issue, stats *analysis.GraphStats, analyzer *analysis.Analyzer, opts alertComputeOptions) ([]drift.Alert, int, int, int) {
	alerts, _, critical, warning, info := computeAlertsDetailedWithOptions(issues, stats, analyzer, opts)
	return alerts, critical, warning, info
}

func computeAlertsDetailedWithOptions(issues []model.Issue, stats *analysis.GraphStats, analyzer *analysis.Analyzer, opts alertComputeOptions) ([]drift.Alert, []drift.SkippedCheck, int, int, int) {
	if len(issues) == 0 || stats == nil || analyzer == nil {
		return nil, nil, 0, 0, 0
	}

	resolvedDir := strings.TrimSpace(opts.ProjectDir)
	if resolvedDir == "" {
		resolvedDir, _ = os.Getwd()
	}
	driftConfig, err := drift.LoadConfig(resolvedDir)
	if err != nil {
		driftConfig = drift.DefaultConfig()
	}

	partition := analyzer.CountStatusPartition()
	openCount := 0
	for _, issue := range issues {
		if !analyzer.IsCandidate(issue.ID) {
			continue
		}
		if issue.Status == model.StatusOpen || issue.Status == model.StatusInProgress {
			openCount++
		}
	}
	cycles := filterDiffCyclesForCandidates(stats.Cycles(), opts.CandidateIDs)
	scopedNodes, scopedEdges, scopedDensity := scopedGraphTotalsForSnapshot(issues, stats, opts.CandidateIDs)
	curStats := baseline.GraphStats{
		NodeCount:       scopedNodes,
		EdgeCount:       scopedEdges,
		Density:         scopedDensity,
		OpenCount:       openCount,
		ClosedCount:     partition.Closed,
		BlockedCount:    partition.Blocked,
		CycleCount:      len(cycles),
		ActionableCount: partition.Actionable,
	}

	bl := &baseline.Baseline{Stats: curStats, Scope: opts.Scope}
	cur := &baseline.Baseline{Stats: curStats, Cycles: cycles, Scope: opts.Scope}
	if resolvedDir != "" {
		baselinePath := baseline.DefaultPath(resolvedDir)
		if baseline.Exists(baselinePath) {
			if loaded, loadErr := baseline.Load(baselinePath); loadErr == nil && loaded != nil {
				bl = loaded
				cur.TopMetrics = baseline.TopMetrics{
					PageRank:     buildScopedBaselineMetricItems(stats.PageRank(), 10, opts.CandidateIDs),
					Betweenness:  buildScopedBaselineMetricItems(stats.ActiveBetweenness(), 10, opts.CandidateIDs),
					CriticalPath: buildScopedBaselineMetricItems(stats.CriticalPathScore(), 10, opts.CandidateIDs),
					Hubs:         buildScopedBaselineMetricItems(stats.Hubs(), 10, opts.CandidateIDs),
					Authorities:  buildScopedBaselineMetricItems(stats.Authorities(), 10, opts.CandidateIDs),
				}
			}
		}
	}

	calc := drift.NewCalculator(bl, cur, driftConfig)
	calc.SetNow(analyzer.Now())
	calc.SetIssues(issues)
	calc.ReuseAnalyzer(analyzer)
	if !opts.SkipSourceDiff && opts.BeadsPath != "" {
		if diffs := detectLocalSourceDiffsForUI(opts.BeadsPath, resolvedDir); len(diffs) > 0 {
			calc.SetSourceDiffs(diffs)
		}
	}
	result := calc.Calculate()

	critical, warning, info := 0, 0, 0
	for _, a := range result.Alerts {
		switch a.Severity {
		case drift.SeverityCritical:
			critical++
		case drift.SeverityWarning:
			warning++
		case drift.SeverityInfo:
			info++
		}
	}

	return result.Alerts, result.SkippedChecks, critical, warning, info
}

func buildBaselineMetricItems(scores map[string]float64, limit int) []baseline.MetricItem {
	if len(scores) == 0 || limit <= 0 {
		return nil
	}
	items := make([]baseline.MetricItem, 0, len(scores))
	for id, val := range scores {
		items = append(items, baseline.MetricItem{ID: id, Value: val})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Value != items[j].Value {
			return items[i].Value > items[j].Value
		}
		return items[i].ID < items[j].ID
	})
	if len(items) > limit {
		items = items[:limit]
	}
	return items
}

// alertKey generates a unique key for an alert (for dismissal tracking)
func alertKey(a drift.Alert) string {
	if a.RelatedIssueID != "" {
		return fmt.Sprintf("%s:%s:%s:%s", a.Type, a.Severity, a.IssueID, a.RelatedIssueID)
	}
	return fmt.Sprintf("%s:%s:%s", a.Type, a.Severity, a.IssueID)
}

func (m *Model) isIssueIDInActiveScope(issueID string) bool {
	if issueID == "" {
		return true
	}
	if m.candidateIDs != nil && !m.candidateIDs[issueID] {
		return false
	}
	if m.workspaceMode && m.activeRepos != nil {
		repoKey := ""
		if m.issueMap != nil {
			if iss := m.issueMap[issueID]; iss != nil {
				repoKey = issueRepoKey(*iss)
			}
		}
		if repoKey == "" {
			repoKey = normalizeRepoKey(ExtractRepoPrefix(issueID))
		}
		if repoKey != "" && !m.activeRepos[repoKey] {
			return false
		}
	}
	return true
}

func (m *Model) isAlertInActiveScope(a drift.Alert) bool {
	if !m.isIssueIDInActiveScope(a.IssueID) {
		return false
	}
	if a.RelatedIssueID != "" && !m.isIssueIDInActiveScope(a.RelatedIssueID) {
		return false
	}
	return true
}

func (m *Model) recomputeVisibleAlertCounts() {
	if len(m.dismissedAlerts) == 0 && m.candidateIDs == nil && (!m.workspaceMode || m.activeRepos == nil) {
		critical, warning, info := 0, 0, 0
		for i := range m.alerts {
			switch m.alerts[i].Severity {
			case drift.SeverityCritical:
				critical++
			case drift.SeverityWarning:
				warning++
			case drift.SeverityInfo:
				info++
			}
		}
		m.alertsCritical = critical
		m.alertsWarning = warning
		m.alertsInfo = info
		return
	}
	critical, warning, info := 0, 0, 0
	for i := range m.alerts {
		a := m.alerts[i]
		if len(m.dismissedAlerts) > 0 && m.dismissedAlerts[alertKey(a)] {
			continue
		}
		if !m.isAlertInActiveScope(a) {
			continue
		}
		switch a.Severity {
		case drift.SeverityCritical:
			critical++
		case drift.SeverityWarning:
			warning++
		case drift.SeverityInfo:
			info++
		}
	}
	m.alertsCritical = critical
	m.alertsWarning = warning
	m.alertsInfo = info
}

func (m *Model) activeScopedAlerts() []drift.Alert {
	var visible []drift.Alert
	for _, a := range m.alerts {
		if len(m.dismissedAlerts) > 0 && m.dismissedAlerts[alertKey(a)] {
			continue
		}
		if !m.isAlertInActiveScope(a) {
			continue
		}
		visible = append(visible, a)
	}
	return visible
}

func (m *Model) filteredModalAlerts() []drift.Alert {
	all := m.activeScopedAlerts()
	if m.alertsSeverityFilter == "" {
		return all
	}
	filtered := make([]drift.Alert, 0, len(all))
	for _, a := range all {
		if strings.EqualFold(string(a.Severity), m.alertsSeverityFilter) {
			filtered = append(filtered, a)
		}
	}
	return filtered
}

func (m *Model) cycleAlertsSeverityFilter() {
	switch m.alertsSeverityFilter {
	case "":
		m.alertsSeverityFilter = string(drift.SeverityCritical)
	case string(drift.SeverityCritical):
		m.alertsSeverityFilter = string(drift.SeverityWarning)
	case string(drift.SeverityWarning):
		m.alertsSeverityFilter = string(drift.SeverityInfo)
	default:
		m.alertsSeverityFilter = ""
	}
	m.alertsCursor = 0
}

func matchesSuggestionTypeFilter(sgType analysis.SuggestionType, filter string) bool {
	switch filter {
	case "":
		return true
	case "cycle":
		return sgType == analysis.SuggestionCycleWarning
	case "duplicate":
		return sgType == analysis.SuggestionPotentialDuplicate
	case "dependency":
		return sgType == analysis.SuggestionMissingDependency
	case "label":
		return sgType == analysis.SuggestionLabelSuggestion
	case "stale":
		return sgType == analysis.SuggestionStaleCleanup
	default:
		return strings.EqualFold(string(sgType), filter)
	}
}

func (m *Model) filteredModalSuggestions() []analysis.Suggestion {
	all := m.activeScopedSuggestions()
	if m.suggestionsTypeFilter == "" {
		return all
	}
	filtered := make([]analysis.Suggestion, 0, len(all))
	for _, sg := range all {
		if matchesSuggestionTypeFilter(sg.Type, m.suggestionsTypeFilter) {
			filtered = append(filtered, sg)
		}
	}
	return filtered
}

func (m *Model) cycleSuggestionsTypeFilter() {
	switch m.suggestionsTypeFilter {
	case "":
		m.suggestionsTypeFilter = "cycle"
	case "cycle":
		m.suggestionsTypeFilter = "duplicate"
	case "duplicate":
		m.suggestionsTypeFilter = "dependency"
	case "dependency":
		m.suggestionsTypeFilter = "label"
	case "label":
		m.suggestionsTypeFilter = "stale"
	default:
		m.suggestionsTypeFilter = ""
	}
	m.suggestionsCursor = 0
}

// jumpToDetailRootBlocker navigates from the currently inspected blocked issue
// directly to its highest-priority actionable (or top visible) root blocker (W42-4).
func (m *Model) jumpToDetailRootBlocker() {
	sel, errMsg := m.selectedIssueForActionWithReason()
	if sel == nil {
		if errMsg != "" {
			m.statusMsg = errMsg
		} else {
			m.statusMsg = "❌ No issue selected"
		}
		m.statusIsError = false
		return
	}
	if isClosedLikeStatus(sel.Status) {
		m.statusMsg = fmt.Sprintf("✓ %s is already closed", sel.ID)
		m.statusIsError = false
		return
	}
	if m.analyzer == nil {
		m.statusMsg = "Analysis unavailable for blocker chain"
		m.statusIsError = false
		return
	}
	chain := m.analyzer.GetBlockerChain(sel.ID)
	if chain == nil || !chain.IsBlocked {
		m.statusMsg = fmt.Sprintf("✓ %s has no upstream blockers", sel.ID)
		m.statusIsError = false
		return
	}
	blockerVisible := func(id string) bool {
		iss, ok := m.issueMap[id]
		if !ok || iss == nil {
			return false
		}
		if m.workspaceMode && m.activeRepos != nil {
			if rk := issueRepoKey(*iss); rk != "" && !m.activeRepos[rk] {
				return false
			}
		}
		if m.candidateIDs != nil && !m.candidateIDs[id] {
			return false
		}
		return true
	}
	var visibleRoots []analysis.BlockerChainEntry
	for _, rb := range chain.RootBlockers {
		if blockerVisible(rb.ID) {
			visibleRoots = append(visibleRoots, rb)
		}
	}
	if len(visibleRoots) == 0 {
		if chain.HasCycle {
			m.statusMsg = fmt.Sprintf("⚠ %s is blocked by a dependency cycle (press i or g to break)", sel.ID)
		} else {
			m.statusMsg = fmt.Sprintf("⚠ Upstream blockers for %s are outside the active repo/filter scope", sel.ID)
		}
		m.statusIsError = false
		return
	}
	targetID := visibleRoots[0].ID
	readiness := m.analyzer.Readiness()
	now := m.analysisReferenceTime()
	for _, rb := range visibleRoots {
		iss := m.issueMap[rb.ID]
		if iss == nil || iss.IsTemplate || iss.Pinned || iss.Status == model.StatusPinned || iss.Ephemeral {
			continue
		}
		if readiness != nil && readiness.Claimable(rb.ID, now) {
			targetID = rb.ID
			break
		}
	}
	m.revealRecipeIssue(targetID)
	selected := m.selectListIssueByID(targetID)
	if !selected && m.currentFilter != "all" {
		prevFilter := m.currentFilter
		m.SetFilter("all")
		if m.selectListIssueByID(targetID) {
			selected = true
		} else {
			m.SetFilter(prevFilter)
		}
	}
	if !selected {
		m.statusMsg = fmt.Sprintf("⚠ Root blocker %s is hidden by active filter or search", targetID)
		m.statusIsError = false
		return
	}
	m.flowDetailID = ""
	m.syncListWhatIfBatch()
	m.updateViewportContent()
	m.viewport.GotoTop()
	m.statusMsg = fmt.Sprintf("🎯 Jumped to root blocker %s (from %s)", targetID, sel.ID)
	m.statusIsError = false
}

// activeScopedSuggestions lazily computes and caches hygiene suggestions
// (duplicates, missing dependencies, label recommendations, cycle warnings)
// for the current dataset generation and repo/candidate scope.
func (m *Model) activeScopedSuggestions() []analysis.Suggestion {
	scopeKey := m.etaScopeKey()
	if m.suggestionsCacheLoaded && m.suggestionsCacheGen == m.semanticDataGeneration && m.suggestionsCacheScope == scopeKey {
		return m.suggestionsCache
	}
	scoped := m.candidateScopedIssues()
	if len(scoped) == 0 {
		m.suggestionsCache = nil
		m.suggestionsCacheGen = m.semanticDataGeneration
		m.suggestionsCacheScope = scopeKey
		m.suggestionsCacheLoaded = true
		return nil
	}
	cfg := analysis.DefaultSuggestAllConfig()
	if len(scoped) < len(m.issues) || m.candidateIDs != nil {
		cand := make(map[string]bool, len(scoped))
		for _, iss := range scoped {
			cand[iss.ID] = true
		}
		cfg.CandidateIDs = cand
	}
	set := analysis.GenerateAllSuggestionsAt(m.issues, cfg, "", m.analysisReferenceTime())
	m.suggestionsCache = set.Suggestions
	m.suggestionsCacheGen = m.semanticDataGeneration
	m.suggestionsCacheScope = scopeKey
	m.suggestionsCacheLoaded = true
	return m.suggestionsCache
}

func (m *Model) footerCounts() (openCount, readyCount, blockedCount, closedCount int) {
	if !m.workspaceMode || m.activeRepos == nil {
		return m.countOpen, m.countReady, m.countBlocked, m.countClosed
	}
	var readiness *model.ReadinessIndex
	readyNow := m.analysisReferenceTime()
	if m.analyzer != nil {
		readiness = m.analyzer.Readiness()
	}
	for i := range m.issues {
		issue := &m.issues[i]
		if m.candidateIDs != nil && !m.candidateIDs[issue.ID] {
			continue
		}
		repoKey := issueRepoKey(*issue)
		if repoKey != "" && !m.activeRepos[repoKey] {
			continue
		}
		if isClosedLikeStatus(issue.Status) {
			closedCount++
			continue
		}
		openCount++
		if issue.Status == model.StatusBlocked {
			blockedCount++
		}
		if readiness != nil && (m.analyzer == nil || m.analyzer.IsCandidate(issue.ID)) && readiness.Ready(issue.ID, readyNow) {
			readyCount++
		}
	}
	return openCount, readyCount, blockedCount, closedCount
}

func wrappedAlertTextLines(s string, width int) int {
	if width <= 0 {
		return 1
	}
	wrapped := ansi.Wordwrap(s, width, "")
	parts := strings.Split(wrapped, "\n")
	lines := 0
	for _, part := range parts {
		w := lipgloss.Width(part)
		if w <= width {
			lines++
		} else {
			lines += (w + width - 1) / width
		}
	}
	if lines < 1 {
		return 1
	}
	return lines
}

func alertRenderedLineCount(a drift.Alert, selected bool, cmdDisplay string, innerWidth int) int {
	severityIcon := "ℹ"
	switch a.Severity {
	case drift.SeverityCritical:
		severityIcon = "⚠"
	case drift.SeverityWarning:
		severityIcon = "⚡"
	}
	cursor := "  "
	if selected {
		cursor = "▸ "
	}
	lines := wrappedAlertTextLines(fmt.Sprintf("%s%s %s", cursor, severityIcon, a.Message), innerWidth)
	if !selected {
		return lines
	}
	if a.IssueID != "" {
		lines += wrappedAlertTextLines(fmt.Sprintf("     Issue: %s (press Enter to jump)", a.IssueID), innerWidth)
	}
	if a.UnblocksCount > 0 {
		lines += wrappedAlertTextLines(fmt.Sprintf("     Unblocks %d items (priority sum: %d)", a.UnblocksCount, a.DownstreamPrioritySum), innerWidth)
	}
	if a.RelatedIssueID != "" {
		lines += wrappedAlertTextLines(fmt.Sprintf("     Related: %s", a.RelatedIssueID), innerWidth)
	}
	if a.SuggestedAction != "" {
		lines += wrappedAlertTextLines("     Suggested: "+a.SuggestedAction, innerWidth)
	}
	if cmdDisplay != "" {
		lines += wrappedAlertTextLines(ansi.Truncate("     Cmd (c to copy): "+cmdDisplay, innerWidth, "…"), innerWidth)
	}
	return lines
}

// renderAlertsPanel renders the tabbed Alerts & Hygiene Suggestions overlay panel
func (m *Model) renderAlertsPanel() string {
	t := m.theme

	boxWidth := max(24, min(80, m.width-4))
	maxBoxHeight := max(10, m.height-4)
	innerWidth := max(16, boxWidth-4)

	boxStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Primary).
		Padding(1, 2).
		Width(boxWidth).
		MaxHeight(maxBoxHeight)

	titleStyle := t.Renderer.NewStyle().
		Bold(true).
		Foreground(t.Primary)

	// Filter out dismissed and out-of-scope alerts (plus modal severity/type filter, W42-4)
	allAlerts := m.activeScopedAlerts()
	visibleAlerts := m.filteredModalAlerts()
	var allSuggestions []analysis.Suggestion
	var suggestions []analysis.Suggestion
	if m.alertsTab == 1 || m.suggestionsCacheLoaded {
		allSuggestions = m.activeScopedSuggestions()
		suggestions = m.filteredModalSuggestions()
	}

	// Gate footer copy hints strictly on whether the currently selected item can emit a command (P30-10 / P31-3).
	alertCur := 0
	if len(visibleAlerts) > 0 {
		alertCur = min(max(m.alertsCursor, 0), len(visibleAlerts)-1)
	}
	suggCur := 0
	if len(suggestions) > 0 {
		suggCur = min(max(m.suggestionsCursor, 0), len(suggestions)-1)
	}
	canCopySelected := false
	if m.alertsTab == 0 {
		if len(visibleAlerts) > 0 {
			al := visibleAlerts[alertCur]
			_, _, canCopySelected = m.alertCopyCommand(al)
		}
	} else if len(suggestions) > 0 {
		canCopySelected = m.canEmitSuggestionCommand(suggestions[suggCur])
	}
	footerText := "Tab • f: filter • j/k • Enter • d: dismiss • S: save • Esc: close"
	if canCopySelected {
		footerText = "Tab • f • j/k • Enter • c: copy • d: dismiss • S: save • Esc: close"
	}
	if m.alertsTab == 1 {
		if canCopySelected {
			footerText = "Tab • f: filter • j/k • Enter • c: copy cmd • Esc: close"
		} else {
			footerText = "Tab: alerts • f: filter • j/k • Enter: jump • Esc: close"
		}
	}

	var sb strings.Builder
	activeTabStyle := t.Renderer.NewStyle().Bold(true).Foreground(t.Primary)
	inactiveTabStyle := t.Renderer.NewStyle().Foreground(t.Muted)
	alertTabLabel := fmt.Sprintf("Alerts (%d)", len(allAlerts))
	if m.alertsSeverityFilter != "" {
		alertTabLabel = fmt.Sprintf("Alerts (%d/%d:%s)", len(visibleAlerts), len(allAlerts), m.alertsSeverityFilter)
	}
	suggTabLabel := "Suggestions"
	if m.suggestionsCacheLoaded || m.alertsTab == 1 {
		if m.suggestionsTypeFilter != "" {
			suggTabLabel = fmt.Sprintf("Suggestions (%d/%d:%s)", len(suggestions), len(allSuggestions), m.suggestionsTypeFilter)
		} else {
			suggTabLabel = fmt.Sprintf("Suggestions (%d)", len(allSuggestions))
		}
	}
	var headerRendered string
	if m.alertsTab == 1 {
		headerRendered = titleStyle.Render("🔔 Alerts Panel  " + inactiveTabStyle.Render(alertTabLabel) + "  │  " + activeTabStyle.Render("["+suggTabLabel+"]"))
	} else {
		headerRendered = titleStyle.Render("🔔 Alerts Panel  " + activeTabStyle.Render("["+alertTabLabel+"]") + "  │  " + inactiveTabStyle.Render(suggTabLabel))
	}
	headerPlain := ansi.Strip(headerRendered)
	compactFooter := "Tab • j/k • Esc: close"
	if lipgloss.Width(compactFooter) > innerWidth {
		compactFooter = "j/k • Esc: close"
	}
	if lipgloss.Width(compactFooter) > innerWidth {
		compactFooter = "Esc: close"
	}
	compactFooter = ansi.Truncate(compactFooter, innerWidth, "…")
	if lipgloss.Width(footerText) > innerWidth {
		if m.alertsTab == 0 {
			mid := "Tab • f: filter • j/k • d: dismiss • S • Esc: close"
			if canCopySelected {
				mid = "Tab • f • j/k • c: copy • d • S • Esc: close"
			}
			if lipgloss.Width(mid) <= innerWidth {
				footerText = mid
			} else {
				footerText = compactFooter
			}
		} else {
			mid := "Tab • f: filter • j/k • Enter • Esc: close"
			if canCopySelected {
				mid = "Tab • f • j/k • c: copy • Esc: close"
			}
			if lipgloss.Width(mid) <= innerWidth {
				footerText = mid
			} else {
				footerText = compactFooter
			}
		}
	}
	writeChrome := func(summaryPlain string, summaryStyle lipgloss.Style) (lineBudget int, footerSep string) {
		hdr := headerRendered
		hdrPlain := headerPlain
		sumPlain := summaryPlain
		hdrSep := "\n\n"
		sumSep := "\n\n"
		footerSep = "\n"
		calcChrome := func() int {
			hBlank := 1
			if hdrSep == "\n" {
				hBlank = 0
			}
			sBlank := 1
			if sumSep == "\n" {
				sBlank = 0
			}
			fBlank := 1
			if footerSep == "" {
				fBlank = 0
			}
			return 4 +
				(wrappedAlertTextLines(hdrPlain, innerWidth) + hBlank) +
				(wrappedAlertTextLines(sumPlain, innerWidth) + sBlank) +
				(fBlank + wrappedAlertTextLines(footerText, innerWidth))
		}
		chrome := calcChrome()
		if maxBoxHeight-chrome < 1 {
			hdrPlain = ansi.Truncate(strings.ReplaceAll(hdrPlain, "\n", " • "), innerWidth, "…")
			hdr = titleStyle.Render(hdrPlain)
			sumPlain = ansi.Truncate(strings.ReplaceAll(sumPlain, "\n", " • "), innerWidth, "…")
			footerText = compactFooter
			chrome = calcChrome()
		}
		if maxBoxHeight-chrome < 1 {
			hdrSep = "\n"
			sumSep = "\n"
			footerSep = ""
			chrome = calcChrome()
		}
		sb.WriteString(hdr)
		sb.WriteString(hdrSep)
		if sumPlain != "" {
			sb.WriteString(summaryStyle.Render(sumPlain))
			sb.WriteString(sumSep)
		}
		return max(1, maxBoxHeight-chrome), footerSep
	}

	writeEmptyState := func(msg string) string {
		msgLines := wrappedAlertTextLines(msg, innerWidth)
		fullHeight := 4 + wrappedAlertTextLines(headerPlain, innerWidth) + 2 + msgLines + 2 + wrappedAlertTextLines(footerText, innerWidth)
		if fullHeight <= maxBoxHeight {
			sb.WriteString(headerRendered)
			sb.WriteString("\n\n")
			sb.WriteString(t.Renderer.NewStyle().Foreground(ColorSuccess).Render(msg))
			sb.WriteString("\n\n")
			return "\n"
		}
		sb.WriteString(titleStyle.Render(ansi.Truncate(strings.ReplaceAll(headerPlain, "\n", " • "), innerWidth, "…")))
		sb.WriteString("\n")
		sb.WriteString(t.Renderer.NewStyle().Foreground(ColorSuccess).Render(ansi.Truncate(strings.ReplaceAll(msg, "\n", " • "), innerWidth, "…")))
		sb.WriteString("\n")
		footerText = compactFooter
		return ""
	}

	if m.alertsTab == 1 {
		footerSep := "\n"
		if len(suggestions) == 0 {
			emptySuggMsg := "✓ No hygiene suggestions"
			if m.suggestionsTypeFilter != "" {
				emptySuggMsg = fmt.Sprintf("✓ No %s suggestions (press f to cycle filter)", m.suggestionsTypeFilter)
			}
			footerSep = writeEmptyState(emptySuggMsg)
		} else {
			summaryStyle := t.Renderer.NewStyle().Foreground(t.Secondary)
			summaryText := fmt.Sprintf("%d hygiene suggestion(s)", len(suggestions))
			if m.suggestionsTypeFilter != "" {
				summaryText += fmt.Sprintf(" • Filter: %s (f to cycle)", m.suggestionsTypeFilter)
			}
			var lineBudget int
			lineBudget, footerSep = writeChrome(summaryText, summaryStyle)
			totalS := len(suggestions)
			cur := m.suggestionsCursor
			if cur < 0 {
				cur = 0
			}
			if cur >= totalS {
				cur = totalS - 1
			}

			sanitizeSuggText := func(s string) string {
				return strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s))
			}
			formatSuggLines := func(sg analysis.Suggestion, selected bool) (string, []string) {
				cursor := "  "
				if selected {
					cursor = "▸ "
				}
				confPct := int(sg.Confidence*100 + 0.5)
				prefix := fmt.Sprintf("%s[%s %d%%] ", cursor, sanitizeSuggText(string(sg.Type)), confPct)
				summaryClean := sanitizeSuggText(sg.Summary)
				prefixW := lipgloss.Width(prefix)
				availSummary := innerWidth - prefixW
				var mainLine string
				if availSummary >= 4 {
					mainLine = prefix + ansi.Truncate(summaryClean, availSummary, "…")
				} else {
					mainLine = ansi.Truncate(prefix+summaryClean, innerWidth, "…")
				}
				if !selected {
					return mainLine, nil
				}
				var details []string
				targetClean := sanitizeSuggText(sg.TargetBead)
				relatedClean := sanitizeSuggText(sg.RelatedBead)
				if targetClean != "" {
					targetLine := fmt.Sprintf("     Bead: %s", targetClean)
					if relatedClean != "" {
						targetLine += fmt.Sprintf(" ↔ %s", relatedClean)
					}
					details = append(details, ansi.Truncate(targetLine, innerWidth, "…"))
				}
				if reasonClean := sanitizeSuggText(sg.Reason); reasonClean != "" {
					details = append(details, ansi.Truncate("     "+reasonClean, innerWidth, "…"))
				}
				if cmdClean := sanitizeSuggText(sg.ActionCommand); cmdClean != "" && m.canEmitSuggestionCommand(sg) {
					details = append(details, ansi.Truncate("     Cmd (c to copy): "+cmdClean, innerWidth, "…"))
				}
				return mainLine, details
			}
			suggRenderedLineCount := func(sg analysis.Suggestion, selected bool) int {
				mainLine, details := formatSuggLines(sg, selected)
				n := wrappedAlertTextLines(mainLine, innerWidth)
				for _, dl := range details {
					n += wrappedAlertTextLines(dl, innerWidth)
				}
				return n
			}

			startIdx := cur
			endIdx := cur + 1
			usedLines := suggRenderedLineCount(suggestions[cur], true)
			totalWithIndicators := func(s, e, contentLines int) int {
				ind := 0
				if s > 0 {
					ind++
				}
				if e < totalS {
					ind++
				}
				return contentLines + ind
			}
			for {
				progressed := false
				if endIdx < totalS {
					h := suggRenderedLineCount(suggestions[endIdx], false)
					if totalWithIndicators(startIdx, endIdx+1, usedLines+h) <= lineBudget {
						usedLines += h
						endIdx++
						progressed = true
					}
				}
				if startIdx > 0 {
					h := suggRenderedLineCount(suggestions[startIdx-1], false)
					if totalWithIndicators(startIdx-1, endIdx, usedLines+h) <= lineBudget {
						usedLines += h
						startIdx--
						progressed = true
					}
				}
				if !progressed {
					break
				}
			}

			showTopInd := startIdx > 0
			showBotInd := endIdx < totalS
			indLines := 0
			if showTopInd {
				indLines++
			}
			if showBotInd {
				indLines++
			}
			// Never let scroll indicators starve the selected item or push footer past MaxHeight.
			if indLines > lineBudget-1 {
				if lineBudget <= 1 {
					showTopInd, showBotInd, indLines = false, false, 0
				} else if showTopInd && showBotInd && lineBudget == 2 {
					showTopInd = false
					indLines = 1
				}
			}
			if showTopInd {
				sb.WriteString(t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(fmt.Sprintf("  ↑ %d more", startIdx)))
				sb.WriteString("\n")
			}
			availSelectedLines := max(1, lineBudget-indLines)
			for i := startIdx; i < endIdx; i++ {
				sg := suggestions[i]
				selected := i == cur
				mainLine, details := formatSuggLines(sg, selected)
				if selected && len(details) > 0 {
					selLines := wrappedAlertTextLines(mainLine, innerWidth)
					for _, dl := range details {
						selLines += wrappedAlertTextLines(dl, innerWidth)
					}
					for len(details) > 0 && selLines > availSelectedLines {
						selLines -= wrappedAlertTextLines(details[len(details)-1], innerWidth)
						details = details[:len(details)-1]
					}
				}
				style := t.Renderer.NewStyle().Foreground(t.Secondary)
				if sg.Confidence >= analysis.ConfidenceThresholdHigh {
					style = t.Renderer.NewStyle().Foreground(t.Feature)
				}
				if selected {
					style = style.Bold(true).Foreground(t.Primary)
				}
				sb.WriteString(style.Render(mainLine))
				sb.WriteString("\n")
				if selected {
					targetClean := sanitizeSuggText(sg.TargetBead)
					for idxD, dl := range details {
						dStyle := t.Renderer.NewStyle().Foreground(t.Muted)
						if idxD == 0 && targetClean != "" {
							dStyle = dStyle.Italic(true)
						} else if strings.HasPrefix(dl, "     Cmd (c to copy):") {
							dStyle = t.Renderer.NewStyle().Foreground(t.Open)
						}
						sb.WriteString(dStyle.Render(dl))
						sb.WriteString("\n")
					}
				}
			}
			if showBotInd {
				sb.WriteString(t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(fmt.Sprintf("  ↓ %d more", totalS-endIdx)))
				sb.WriteString("\n")
			}
		}

		sb.WriteString(footerSep)
		sb.WriteString(t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(footerText))
		content := boxStyle.Render(sb.String())
		return lipgloss.Place(m.width, m.height-1, lipgloss.Center, lipgloss.Center, content)
	}

	alertFooterSep := "\n"
	baselineHint := m.baselineStatusSummary()
	skippedHint := m.alertsSkippedChecksSummary()
	if len(visibleAlerts) == 0 {
		emptyMsg := "✓ No active alerts"
		if m.alertsSeverityFilter != "" {
			emptyMsg = fmt.Sprintf("✓ No %s alerts (press f to cycle filter)", m.alertsSeverityFilter)
		}
		if baselineHint != "" {
			emptyMsg += "\n" + baselineHint
		}
		if skippedHint != "" {
			emptyMsg += "\n" + skippedHint
		}
		alertFooterSep = writeEmptyState(emptyMsg)
	} else {
		// Summary line computed dynamically from visibleAlerts
		critical, warning, info := 0, 0, 0
		for _, a := range visibleAlerts {
			switch a.Severity {
			case drift.SeverityCritical:
				critical++
			case drift.SeverityWarning:
				warning++
			case drift.SeverityInfo:
				info++
			}
		}
		summaryStyle := t.Renderer.NewStyle().Foreground(t.Secondary)
		summary := fmt.Sprintf("%d total", len(visibleAlerts))
		if m.alertsSeverityFilter != "" {
			summary += fmt.Sprintf(" • Filter: %s (f to cycle)", m.alertsSeverityFilter)
		}
		if critical > 0 {
			summary += fmt.Sprintf(" • %d critical", critical)
		}
		if warning > 0 {
			summary += fmt.Sprintf(" • %d warning", warning)
		}
		if info > 0 {
			summary += fmt.Sprintf(" • %d info", info)
		}
		if baselineHint != "" {
			summary += "\n" + baselineHint
		}
		if skippedHint != "" {
			summary += "\n" + skippedHint
		}
		var lineBudget int
		lineBudget, alertFooterSep = writeChrome(summary, summaryStyle)

		// Window alerts by rendered line height around m.alertsCursor so multi-line
		// alerts and expanded selected details never push cursor or footer past MaxHeight.
		totalAlerts := len(visibleAlerts)
		cursorIdx := m.alertsCursor
		if cursorIdx < 0 {
			cursorIdx = 0
		}
		if cursorIdx >= totalAlerts {
			cursorIdx = totalAlerts - 1
		}

		alertCmdDisplay := func(al drift.Alert) string {
			if cmd, _, ok := m.alertCopyCommand(al); ok && strings.TrimSpace(al.ActionCommand) != "" && cmd == strings.TrimSpace(al.ActionCommand) {
				return strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(cmd))
			}
			return ""
		}

		startIdx := cursorIdx
		endIdx := cursorIdx + 1
		usedLines := alertRenderedLineCount(visibleAlerts[cursorIdx], true, alertCmdDisplay(visibleAlerts[cursorIdx]), innerWidth)
		totalWithIndicators := func(s, e, contentLines int) int {
			ind := 0
			if s > 0 {
				ind++
			}
			if e < totalAlerts {
				ind++
			}
			return contentLines + ind
		}
		for {
			progressed := false
			if endIdx < totalAlerts {
				nextH := alertRenderedLineCount(visibleAlerts[endIdx], false, "", innerWidth)
				if totalWithIndicators(startIdx, endIdx+1, usedLines+nextH) <= lineBudget {
					usedLines += nextH
					endIdx++
					progressed = true
				}
			}
			if startIdx > 0 {
				prevH := alertRenderedLineCount(visibleAlerts[startIdx-1], false, "", innerWidth)
				if totalWithIndicators(startIdx-1, endIdx, usedLines+prevH) <= lineBudget {
					usedLines += prevH
					startIdx--
					progressed = true
				}
			}
			if !progressed {
				break
			}
		}

		showTopInd := startIdx > 0
		showBotInd := endIdx < totalAlerts
		indLines := 0
		if showTopInd {
			indLines++
		}
		if showBotInd {
			indLines++
		}
		// Never let scroll indicators starve the selected alert or push footer past MaxHeight.
		if indLines > lineBudget-1 {
			if lineBudget <= 1 {
				showTopInd, showBotInd, indLines = false, false, 0
			} else if showTopInd && showBotInd && lineBudget == 2 {
				showTopInd = false
				indLines = 1
			}
		}

		if showTopInd {
			sb.WriteString(t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(
				fmt.Sprintf("  ↑ %d more", startIdx)))
			sb.WriteString("\n")
		}

		// Render visible alert window
		availSelectedLines := max(1, lineBudget-indLines)
		for i := startIdx; i < endIdx; i++ {
			a := visibleAlerts[i]
			selected := i == cursorIdx

			// Severity indicator
			var severityStyle lipgloss.Style
			var severityIcon string
			switch a.Severity {
			case drift.SeverityCritical:
				severityStyle = t.Renderer.NewStyle().Foreground(t.Blocked).Bold(true)
				severityIcon = "⚠"
			case drift.SeverityWarning:
				severityStyle = t.Renderer.NewStyle().Foreground(t.Feature)
				severityIcon = "⚡"
			default:
				severityStyle = t.Renderer.NewStyle().Foreground(t.Secondary)
				severityIcon = "ℹ"
			}

			// Cursor indicator
			cursor := "  "
			if selected {
				cursor = "▸ "
			}

			cmdDisplay := ""
			if selected {
				cmdDisplay = alertCmdDisplay(a)
				if alertRenderedLineCount(a, true, cmdDisplay, innerWidth) > availSelectedLines {
					prefixW := lipgloss.Width(cursor + severityIcon + " ")
					a.Message = ansi.Truncate(strings.ReplaceAll(a.Message, "\n", " "), max(4, innerWidth-prefixW), "…")
					if a.SuggestedAction != "" && alertRenderedLineCount(a, true, cmdDisplay, innerWidth) > availSelectedLines {
						a.SuggestedAction = ansi.Truncate(strings.ReplaceAll(a.SuggestedAction, "\n", " "), max(4, innerWidth-16), "…")
					}
				}
			}

			// Alert line
			plainMain := fmt.Sprintf("%s%s %s", cursor, severityIcon, a.Message)
			line := plainMain
			if selected {
				line = t.Renderer.NewStyle().Bold(true).Render(line)
			}
			sb.WriteString(severityStyle.Render(line))
			sb.WriteString("\n")

			if selected {
				type alertDetailEntry struct {
					text  string
					style lipgloss.Style
				}
				var details []alertDetailEntry
				if a.IssueID != "" {
					details = append(details, alertDetailEntry{
						text:  fmt.Sprintf("     Issue: %s (press Enter to jump)", a.IssueID),
						style: t.Renderer.NewStyle().Foreground(t.Muted).Italic(true),
					})
				}
				if a.UnblocksCount > 0 {
					details = append(details, alertDetailEntry{
						text:  fmt.Sprintf("     Unblocks %d items (priority sum: %d)", a.UnblocksCount, a.DownstreamPrioritySum),
						style: t.Renderer.NewStyle().Foreground(t.Open),
					})
				}
				if a.RelatedIssueID != "" {
					details = append(details, alertDetailEntry{
						text:  fmt.Sprintf("     Related: %s", a.RelatedIssueID),
						style: t.Renderer.NewStyle().Foreground(t.Muted).Italic(true),
					})
				}
				if a.SuggestedAction != "" {
					details = append(details, alertDetailEntry{
						text:  "     Suggested: " + a.SuggestedAction,
						style: t.Renderer.NewStyle().Foreground(t.Secondary),
					})
				}
				if cmdDisplay != "" {
					details = append(details, alertDetailEntry{
						text:  ansi.Truncate("     Cmd (c to copy): "+cmdDisplay, innerWidth, "…"),
						style: t.Renderer.NewStyle().Foreground(t.Primary),
					})
				}
				selLines := wrappedAlertTextLines(plainMain, innerWidth)
				for _, d := range details {
					selLines += wrappedAlertTextLines(d.text, innerWidth)
				}
				for len(details) > 0 && selLines > availSelectedLines {
					selLines -= wrappedAlertTextLines(details[len(details)-1].text, innerWidth)
					details = details[:len(details)-1]
				}
				for _, d := range details {
					sb.WriteString(d.style.Render(d.text))
					sb.WriteString("\n")
				}
			}
		}

		if showBotInd {
			sb.WriteString(t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(
				fmt.Sprintf("  ↓ %d more", totalAlerts-endIdx)))
			sb.WriteString("\n")
		}
	}

	sb.WriteString(alertFooterSep)
	sb.WriteString(t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(footerText))

	content := boxStyle.Render(sb.String())

	return lipgloss.Place(
		m.width,
		m.height-1,
		lipgloss.Center,
		lipgloss.Center,
		content,
	)
}

// RenderDebugView renders a specific view for debugging purposes.
// This is used by --debug-render to capture TUI output without running interactively.
func (m *Model) RenderDebugView(viewName string, width, height int) string {
	if width <= 0 {
		width = 120
	}
	if height <= 0 {
		height = 40
	}
	m.width = width
	m.height = height
	m.ready = true
	m.snapshotInitPending = false
	m.insightsPanel.SetCycleCutPreflight(nil)
	m.exitBoardView()
	m.exitGraphView()
	m.exitHistoryView()
	m.exitActionableView()
	m.exitTreeView()
	m.isSprintView = false
	m.showVelocityComparison = false
	if width < SplitViewMinWidth {
		m.isSplitView = false
	} else if m.splitViewUserOverride {
		m.isSplitView = m.splitViewUserWant
	} else {
		m.isSplitView = width > SplitViewThreshold
	}

	if m.analysis != nil {
		m.analysis.WaitForPhase2()
		if m.analyzer != nil {
			triage := analysis.ComputeTriageFromAnalyzer(m.analyzer, m.analysis, m.issues, tuiTriageOptions(nil), m.analysisReferenceTime())
			m.triageScores, m.triageReasons, m.quickWinSet, m.blockerSet, m.unblocksMap = extractTriageMaps(triage)
			if len(m.priorityHints) == 0 {
				recs := m.analyzer.GenerateRecommendationsFromStats(m.analysis, analysis.DefaultThresholds())
				m.priorityHints = make(map[string]*analysis.PriorityRecommendation, len(recs))
				for i := range recs {
					rec := recs[i]
					m.priorityHints[rec.IssueID] = &rec
				}
			}
			m.updateListDelegate()
		}
		if m.activeRecipe != nil {
			m.applyRecipe(m.activeRecipe)
		} else if (m.currentFilter == "" || m.currentFilter == "all") && m.sortMode == SortDefault && (!m.workspaceMode || m.activeRepos == nil) {
			m.refreshListItemsPhase2()
		} else {
			m.applyFilter()
		}
		m.rebuildInsightsPanel()
	}
	m.applyContentSizing()
	m.updateViewportContent()

	bodyHeight := max(height-1, 1)
	switch strings.ToLower(strings.TrimSpace(viewName)) {
	case "list", "triage":
		m.focused = focusList
		m.applyContentSizing()
		m.updateViewportContent()
		if m.isSplitView {
			return m.renderSplitView()
		}
		return m.renderListWithHeader()
	case "insights":
		m.focused = focusInsights
		m.insightsPanel.SetSize(width, bodyHeight)
		m.rebuildInsightsPanel()
		return m.insightsPanel.View()
	case "board":
		m.isBoardView = true
		m.focused = focusBoard
		m.refreshBoardAndGraphForCurrentFilter()
		boardAn, boardStats, boardETA := m.activeScopeAnalysis()
		m.board.SetAnalyzer(boardAn)
		m.board.SetAnalysis(boardStats)
		m.board.SetETAContext(boardETA)
		m.board.SetPriorityHints(m.activeScopePriorityHints())
		m.board.SetRiskByID(m.activeScopeRiskMap())
		m.board.SetSize(width, bodyHeight)
		return m.board.View(width, bodyHeight)
	case "history":
		m.isHistoryView = true
		m.focused = focusHistory
		if !m.historyReportIsCurrent() {
			if cmd := m.startHistoryLoad(); cmd != nil {
				if msg := cmd(); msg != nil {
					_, _ = m.Update(msg)
				}
			}
		}
		m.historyView.SetSize(width, bodyHeight)
		return m.historyView.View()
	case "graph":
		m.isGraphView = true
		m.focused = focusGraph
		m.refreshBoardAndGraphForCurrentFilter()
		graphAn, _, graphETA := m.activeScopeAnalysis()
		m.graphView.SetAnalyzer(graphAn, m.analysisReferenceTime)
		m.graphView.SetETAContext(graphETA)
		m.graphView.SetPriorityHints(m.activeScopePriorityHints())
		m.graphView.SetSize(width, bodyHeight)
		return m.graphView.View(width, bodyHeight)
	case "tree":
		m.focused = focusTree
		m.refreshTreeView()
		m.tree.SetSize(width, bodyHeight)
		return m.tree.View()
	case "actionable":
		m.isActionableView = true
		m.focused = focusActionable
		m.refreshActionableView()
		m.actionableView.SetSize(width, max(height-2, 1))
		return m.actionableView.Render()
	case "sprint":
		m.isSprintView = true
		m.focused = focusSprint
		if len(m.sprints) == 0 && !m.sprintsLoadedFromDisk {
			m.reloadSprintsFromDisk(focusSprint)
		}
		m.sprintViewText = m.renderSprintDashboard()
		return m.sprintViewText
	case "flow":
		m.focused = focusFlowMatrix
		m.refreshFlowMatrix()
		m.flowMatrix.SetSize(width, max(height-2, 3))
		return m.flowMatrix.View()
	case "attention":
		m.focused = focusAttention
		m.refreshAttentionView()
		m.attentionView.SetSize(width, bodyHeight)
		return m.attentionView.View()
	case "labels":
		m.focused = focusLabelDashboard
		m.refreshLabelViews(focusLabelDashboard)
		m.labelDashboard.SetSize(width, bodyHeight)
		return m.labelDashboard.View()
	case "velocity":
		m.showVelocityComparison = true
		m.focused = focusVelocityComparison
		m.velocityComparison.SetDataAt(m.candidateScopedIssues(), m.analysisReferenceTime().UTC())
		m.velocityComparison.SetSize(width, bodyHeight)
		return m.velocityComparison.View()
	default:
		return "Unknown view: " + viewName
	}
}

func formatReloadDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

func (m *Model) isIssueBlockerUnsatisfied(issueID, blockerID string) bool {
	if blockerID == "" {
		return false
	}
	if blocker, ok := m.issueMap[blockerID]; ok && blocker != nil {
		return !isClosedLikeStatus(blocker.Status) && blocker.Status != model.StatusTombstone
	}
	if m.analyzer != nil {
		if r := m.analyzer.Readiness(); r != nil {
			if iss, ok := m.issueMap[issueID]; ok && iss != nil && (isClosedLikeStatus(iss.Status) || iss.Status == model.StatusTombstone) {
				return !slices.Contains(r.ResolvedIDs(), blockerID)
			}
			return slices.Contains(r.Blockers(issueID), blockerID)
		}
	}
	return true
}

func (m *Model) countIssueBlockers(issue model.Issue) (active int, resolved int) {
	seen := make(map[string]bool, len(issue.Dependencies))
	for _, dep := range issue.Dependencies {
		if dep == nil || !dep.Type.IsBlocking() || dep.DependsOnID == "" || seen[dep.DependsOnID] {
			continue
		}
		seen[dep.DependsOnID] = true
		if m.isIssueBlockerUnsatisfied(issue.ID, dep.DependsOnID) {
			active++
		} else {
			resolved++
		}
	}
	return active, resolved
}

func (m *Model) countActiveDependents(issueID string) int {
	if issueID == "" {
		return 0
	}
	count := 0
	for i := range m.issues {
		iss := &m.issues[i]
		if isClosedLikeStatus(iss.Status) || iss.Status == model.StatusTombstone {
			continue
		}
		for _, dep := range iss.Dependencies {
			if dep != nil && dep.Type.IsBlocking() && dep.DependsOnID == issueID {
				count++
				break
			}
		}
	}
	return count
}

// focusedIssueForSessions returns the issue the current view has selected:
// the board card, graph node, tree node, actionable item, insights item,
// history row (or related bead in git mode), or the list item (also used by
// the detail pane). nil when nothing is selected.
func (m *Model) focusedIssueForSessions() *model.Issue {
	if m.showLabelDrilldown {
		return nil
	}
	switch m.focused {
	case focusBoard:
		sel := m.board.SelectedIssue()
		if sel == nil {
			return nil
		}
		return m.resolveLiveIssue(sel.ID, sel)
	case focusGraph:
		sel := m.graphView.SelectedIssue()
		if sel == nil {
			return nil
		}
		return m.resolveLiveIssue(sel.ID, sel)
	case focusTree:
		sel := m.tree.SelectedIssue()
		if sel == nil {
			return nil
		}
		return m.resolveLiveIssue(sel.ID, sel)
	case focusActionable:
		id := m.actionableView.SelectedIssueID()
		if id == "" {
			return nil
		}
		return m.resolveLiveIssue(id, nil)
	case focusInsights:
		id := m.insightsPanel.SelectedIssueID()
		if id == "" {
			return nil
		}
		return m.resolveLiveIssue(id, nil)
	case focusFlowMatrix:
		if m.flowDetailID != "" {
			if iss := m.resolveLiveIssue(m.flowDetailID, nil); iss != nil {
				return iss
			}
		}
		if sel := m.flowMatrix.SelectedDrilldownIssue(); sel != nil {
			return m.resolveLiveIssue(sel.ID, sel)
		}
		return nil
	case focusHistory:
		var id string
		if m.historyView.IsHotspotsMode() {
			id = m.historyView.SelectedHotspotPrimaryBeadID()
		} else if m.historyView.IsOrphansMode() {
			if pb := m.historyView.SelectedOrphanProbableBead(); pb != nil {
				id = pb.BeadID
			}
		} else if m.historyView.IsGitMode() {
			id = m.historyView.SelectedRelatedBeadID()
		} else {
			id = m.historyView.SelectedBeadID()
		}
		if id == "" {
			return nil
		}
		return m.resolveLiveIssue(id, nil)
	case focusSprint:
		return m.selectedSprintIssue()
	case focusLabelDashboard, focusAttention, focusVelocityComparison:
		return nil
	case focusDetail:
		if m.flowDetailID != "" {
			if iss := m.resolveLiveIssue(m.flowDetailID, nil); iss != nil {
				return iss
			}
		}
	}
	selectedItem := m.list.SelectedItem()
	if selectedItem == nil {
		return nil
	}
	switch typed := selectedItem.(type) {
	case IssueItem:
		return m.resolveLiveIssue(typed.Issue.ID, &typed.Issue)
	case IssueGroupItem:
		return m.selectedIssueForAction()
	default:
		return nil
	}
}

// IsTutorialContextMode reports whether the tutorial overlay is currently open in context-filtered mode.
func (m *Model) IsTutorialContextMode() bool {
	return m.showTutorial && m.tutorialModel.IsContextMode()
}

// reloadSprintsFromDisk refreshes m.sprints and m.selectedSprint from sprints.jsonl when present,
// clearing stale disk-loaded sprints when sprints.jsonl is deleted or emptied while preserving
// purely in-memory sprints when no sprints.jsonl was ever loaded from disk.
func (m *Model) reloadSprintsFromDisk(underlyingFocus focus) {
	prevSprintID := ""
	if m.selectedSprint != nil {
		prevSprintID = m.selectedSprint.ID
	}
	sprintsReloaded := false
	trimmedBeadsPath := strings.TrimSpace(m.beadsPath)
	if trimmedBeadsPath != "" && !isHistoricalGitBeadsPath(trimmedBeadsPath) {
		sprintsPath := filepath.Join(filepath.Dir(trimmedBeadsPath), loader.SprintsFileName)
		if _, statErr := os.Stat(sprintsPath); statErr == nil {
			if loaded, err := loader.LoadSprintsFromFile(sprintsPath); err == nil {
				m.sprintsLoadedFromDisk = true
				if len(loaded) == 0 {
					m.sprints = nil
					m.selectedSprint = nil
					m.sprintScroll = 0
					m.sprintBeadCursor = 0
					if m.isSprintView || underlyingFocus == focusSprint {
						m.sprintViewText = m.renderSprintDashboard()
					}
				} else {
					m.sprints = loaded
				}
				sprintsReloaded = true
				if len(m.sprints) > 0 {
					found := false
					if m.selectedSprint != nil {
						for i := range m.sprints {
							if m.sprints[i].ID == m.selectedSprint.ID {
								m.selectedSprint = &m.sprints[i]
								found = true
								break
							}
						}
					}
					if !found {
						idx := activeSprintIndex(m.sprints, m.analysisReferenceTime())
						m.selectedSprint = &m.sprints[idx]
					}
					if m.selectedSprint == nil || m.selectedSprint.ID != prevSprintID {
						m.sprintScroll = 0
						m.sprintBeadCursor = 0
					}
					m.sprintViewText = m.renderSprintDashboard()
				}
			}
		} else if os.IsNotExist(statErr) && m.sprintsLoadedFromDisk {
			m.sprints = nil
			m.selectedSprint = nil
			m.sprintScroll = 0
			m.sprintBeadCursor = 0
			m.sprintsLoadedFromDisk = false
			sprintsReloaded = true
			if m.isSprintView || underlyingFocus == focusSprint {
				m.sprintViewText = m.renderSprintDashboard()
			}
		}
	}
	if !sprintsReloaded {
		if m.selectedSprint == nil && len(m.sprints) > 0 {
			idx := activeSprintIndex(m.sprints, m.analysisReferenceTime())
			m.selectedSprint = &m.sprints[idx]
			m.sprintScroll = 0
			m.sprintBeadCursor = 0
		}
		if m.selectedSprint != nil {
			m.sprintViewText = m.renderSprintDashboard()
		}
	}
}

func (m *Model) etaScopeKey() string {
	var b strings.Builder
	b.WriteString(m.scopeLabelFilter)
	b.WriteByte('\x00')
	b.WriteString(m.scopeRepoFilter)
	b.WriteByte('\x00')
	b.WriteString(m.scopeGraphRoot)
	b.WriteByte('\x00')
	if m.candidateIDs != nil {
		// Order-independent zero-alloc membership fingerprint (FNV-1a XOR + sum + count).
		var xorH, sumH uint64
		count := 0
		for id, ok := range m.candidateIDs {
			if !ok {
				continue
			}
			count++
			var h uint64 = 14695981039346656037
			for i := 0; i < len(id); i++ {
				h ^= uint64(id[i])
				h *= 1099511628211
			}
			xorH ^= h
			sumH += h
		}
		b.WriteString(strconv.Itoa(count))
		b.WriteByte(':')
		b.WriteString(strconv.FormatUint(xorH, 16))
		b.WriteByte(':')
		b.WriteString(strconv.FormatUint(sumH, 16))
	}
	b.WriteByte('\x00')
	if m.workspaceMode && m.activeRepos != nil {
		repos := sortedRepoKeys(m.activeRepos)
		b.WriteString(strings.Join(repos, ","))
	}
	return b.String()
}

// etaContext returns a lazily cached dataset-level ETAContext for
// m.candidateScopedIssues() so TUI Detail Pane and Graph View compute
// per-issue ETA forecasts in O(1+L) without rescanning all N issues on every
// cursor move, while invalidating on Phase 2 readiness, dataset reloads, and
// workspace/label/repo scope changes.
func (m *Model) etaContext() *analysis.ETAContext {
	scoped := m.candidateScopedIssues()
	if len(scoped) == 0 {
		return nil
	}
	phase2Ready := m.analysis != nil && m.analysis.IsPhase2Ready()
	scopeKey := m.etaScopeKey()
	now := m.analysisReferenceTime()
	nowBucket := now.Unix() / 60
	if !m.referenceNow.IsZero() || m.analyzer != nil {
		nowBucket = now.UnixNano()
	}
	if m.etaCtx != nil &&
		m.etaCtxStats == m.analysis &&
		m.etaCtxPhase2Ready == phase2Ready &&
		m.etaCtxDataGen == m.semanticDataGeneration &&
		m.etaCtxScopeKey == scopeKey &&
		m.etaCtxCount == len(scoped) &&
		m.etaCtxMinute == nowBucket {
		return m.etaCtx
	}
	m.etaCtx = analysis.NewETAContext(scoped, m.analysis, now)
	m.etaCtxStats = m.analysis
	m.etaCtxPhase2Ready = phase2Ready
	m.etaCtxDataGen = m.semanticDataGeneration
	m.etaCtxScopeKey = scopeKey
	m.etaCtxCount = len(scoped)
	m.etaCtxMinute = nowBucket
	return m.etaCtx
}

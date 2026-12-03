package ui

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/correlation"
	"github.com/Dicklesworthstone/beads_viewer/pkg/drift"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/Dicklesworthstone/beads_viewer/pkg/version"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestGraphKeysPanExpandAndPreserveScope(t *testing.T) {
	issues := []model.Issue{
		{ID: "A", Title: "Selected graph issue", Status: model.StatusOpen, Labels: []string{"keep"}, Dependencies: []*model.Dependency{{DependsOnID: "B", Type: model.DepBlocks}}},
		{ID: "B", Title: "Immediate blocker", Status: model.StatusOpen, Labels: []string{"keep"}, Dependencies: []*model.Dependency{{DependsOnID: "C", Type: model.DepBlocks}}},
		{ID: "C", Title: "Transitive blocker", Status: model.StatusOpen, Labels: []string{"keep"}, Dependencies: []*model.Dependency{{DependsOnID: "A", Type: model.DepBlocks}, {DependsOnID: "OUT", Type: model.DepBlocks}}},
		{ID: "OUT", Title: "Hidden title must stay hidden", Status: model.StatusOpen, Dependencies: []*model.Dependency{{DependsOnID: "SECRET", Type: model.DepBlocks}}},
	}
	m := NewModel(issues, nil, "")
	m.SetFilter("label:keep")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 100})
	m = updated.(*Model)
	press := func(key string) {
		t.Helper()
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
		m = updated.(*Model)
	}
	press("g")
	if !m.isGraphView || m.focused != focusGraph {
		t.Fatal("graph key did not enter actual graph view")
	}
	if !m.graphView.SelectByID("A") {
		t.Fatal("selected fixture issue missing")
	}
	before := ansi.Strip(m.View())
	if strings.Contains(before, "C → B") {
		t.Fatal("collapsed graph already contains transitive path")
	}
	press(" ")
	expanded := ansi.Strip(m.View())
	for _, edge := range []string{"B → A", "C → B", "A → C", "OUT → C (not in filter)"} {
		if !strings.Contains(expanded, edge) {
			t.Errorf("expansion did not render actual edge %q:\n%s", edge, expanded)
		}
	}
	for _, hidden := range []string{"Hidden title must stay hidden", "SECRET"} {
		if strings.Contains(expanded, hidden) {
			t.Errorf("expansion traversed hidden context %q", hidden)
		}
	}
	press(" ")
	if collapsed := ansi.Strip(m.View()); strings.Contains(collapsed, "C → B") {
		t.Fatal("collapse left transitive paths visible")
	}
	press(" ")
	press("j")
	press("k")
	if restored := ansi.Strip(m.View()); !strings.Contains(restored, "C → B") {
		t.Fatal("returning to a node lost its expansion")
	}
	updated, _ = m.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	m = updated.(*Model)
	initial := m.graphView.View(36, 14)
	press("L")
	panned := m.graphView.View(36, 14)
	if strings.Split(initial, "\n")[0] == strings.Split(panned, "\n")[0] {
		t.Fatal("Model L dispatch did not move graph content")
	}
	press("H")
	if got := m.graphView.View(36, 14); got != initial {
		t.Fatal("Model H dispatch did not restore graph content")
	}
	press("J")
	if got := m.graphView.View(36, 14); got == initial {
		t.Fatal("Model J dispatch did not reveal lower graph content")
	}
	press("K")
	if got := m.graphView.View(36, 14); got != initial {
		t.Fatal("Model K dispatch did not restore graph content")
	}
	press("enter")
	if m.isGraphView {
		t.Fatal("Enter no longer opens selected issue details")
	}
}

func TestGraphExpansionRevealsAllNeighborsAndReloads(t *testing.T) {
	issues := []model.Issue{{ID: "A", Status: model.StatusOpen}}
	for i := 1; i <= 8; i++ {
		id := fmt.Sprintf("B%d", i)
		issues[0].Dependencies = append(issues[0].Dependencies, &model.Dependency{DependsOnID: id, Type: model.DepBlocks})
		issues = append(issues, model.Issue{ID: id, Status: model.StatusOpen})
	}
	m := NewModel(issues, nil, "")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 150, Height: 100})
	m = updated.(*Model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("g")})
	m = updated.(*Model)
	m.graphView.SelectByID("A")
	pressSpace := func() {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeySpace})
		m = updated.(*Model)
	}
	if view := ansi.Strip(m.View()); strings.Contains(view, "B8 → A") {
		t.Fatal("collapsed graph already shows expanded edge list")
	}
	pressSpace()
	view := ansi.Strip(m.View())
	for i := 1; i <= 8; i++ {
		if edge := fmt.Sprintf("B%d → A", i); !strings.Contains(view, edge) {
			t.Errorf("expanded graph omitted neighbor beyond box limit: %s", edge)
		}
	}
	// Populate the canvas cache, then reload with a genuinely changed edge.
	issues[0].Dependencies = append(issues[0].Dependencies, &model.Dependency{DependsOnID: "B9", Type: model.DepBlocks})
	issues = append(issues, model.Issue{ID: "B9", Status: model.StatusOpen})
	m.graphView.SetIssues(issues, nil)
	if view = ansi.Strip(m.View()); !strings.Contains(view, "B9 → A") || !strings.Contains(view, "B8 → A") {
		t.Fatalf("reload lost expansion or retained stale canvas:\n%s", view)
	}
	pressSpace()
	if view = ansi.Strip(m.View()); strings.Contains(view, "B8 → A") || strings.Contains(view, "B9 → A") {
		t.Fatal("collapse retained expanded edges after reload")
	}
}

// Cover additional branches in Model.Update for quit/help/tab handling and update notices.
func TestUpdateHelpQuitAndTabFocus(t *testing.T) {
	issues := []model.Issue{
		{ID: "1", Title: "One", Status: model.StatusOpen},
	}
	m := NewModel(issues, nil, "")

	// Make model ready and split view
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = updated.(*Model)

	// Help toggle via ? then dismiss with another key
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	m = updated.(*Model)
	if !m.showHelp || m.focused != focusHelp {
		t.Fatalf("expected help overlay shown")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	m = updated.(*Model)
	if m.showHelp || m.focused != focusList {
		t.Fatalf("expected help overlay dismissed")
	}

	// Tab should flip focus in split view
	if m.focused != focusList {
		t.Fatalf("expected list focus before tab")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(*Model)
	if m.focused != focusDetail {
		t.Fatalf("expected detail focus after tab")
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(*Model)
	if m.focused != focusList {
		t.Fatalf("expected list focus after second tab")
	}

	// Escape should show quit confirm, 'y' should issue tea.Quit
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(*Model)
	if !m.showQuitConfirm {
		t.Fatalf("expected quit confirm after esc")
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if cmd == nil {
		t.Fatalf("expected quit command on confirm quit")
	}
}

func TestHelpRestoresExactUnderlyingFocus(t *testing.T) {
	tests := []struct {
		name  string
		focus focus
		setup func(*Model)
	}{
		{name: "list", focus: focusList},
		{name: "tree", focus: focusTree},
		{name: "split detail", focus: focusDetail, setup: func(m *Model) { m.isSplitView = true }},
		{name: "tutorial", focus: focusTutorial, setup: func(m *Model) { m.showTutorial = true }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewModel([]model.Issue{{ID: "1", Title: "One", Status: model.StatusOpen}}, nil, "")
			m.focused = tt.focus
			if tt.setup != nil {
				tt.setup(m)
			}

			updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
			m = updated.(*Model)
			if m.focused != focusHelp {
				t.Fatalf("focus after opening help=%v, want help", m.focused)
			}
			updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
			m = updated.(*Model)
			if m.focused != tt.focus {
				t.Fatalf("focus after closing help=%v, want %v", m.focused, tt.focus)
			}
		})
	}
}

func TestUpdateMsgSetsUpdateAvailable(t *testing.T) {
	m := NewModel([]model.Issue{{ID: "1", Title: "One", Status: model.StatusOpen}}, nil, "")
	updated, _ := m.Update(UpdateMsg{TagName: "v9.9.9", URL: "https://example"})
	m = updated.(*Model)
	if !m.updateAvailable || m.updateTag != "v9.9.9" {
		t.Fatalf("update flag not set")
	}
}

func TestUpdateMsgIgnoresCurrentVersion(t *testing.T) {
	m := NewModel([]model.Issue{{ID: "1", Title: "One", Status: model.StatusOpen}}, nil, "")
	updated, _ := m.Update(UpdateMsg{TagName: version.Version, URL: "https://example"})
	m = updated.(*Model)

	if m.updateAvailable || m.updateTag != "" || m.updateURL != "" {
		t.Fatalf("current-version update message should be ignored: available=%v tag=%q url=%q",
			m.updateAvailable, m.updateTag, m.updateURL)
	}
}

func TestUpdateMsgClearsStaleEqualVersionNotice(t *testing.T) {
	m := NewModel([]model.Issue{{ID: "1", Title: "One", Status: model.StatusOpen}}, nil, "")
	m.updateAvailable = true
	m.updateTag = "v9.9.9"
	m.updateURL = "https://example/old"

	updated, _ := m.Update(UpdateMsg{TagName: version.Version, URL: "https://example/current"})
	m = updated.(*Model)

	if m.updateAvailable || m.updateTag != "" || m.updateURL != "" {
		t.Fatalf("equal-version update message should clear stale notice: available=%v tag=%q url=%q",
			m.updateAvailable, m.updateTag, m.updateURL)
	}
}

func TestUpdateCompleteClearsNoticeOnlyAfterSuccess(t *testing.T) {
	tests := []struct {
		name      string
		success   bool
		version   string
		wantClear bool
	}{
		{name: "successful install", success: true, version: "v9.9.9", wantClear: true},
		{name: "failed install", success: false, version: "v9.9.9", wantClear: false},
		{name: "stale successful install", success: true, version: "v9.9.8", wantClear: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewModel([]model.Issue{{ID: "1", Title: "One", Status: model.StatusOpen}}, nil, "")
			m.updateAvailable = true
			m.updateTag = "v9.9.9"
			m.updateURL = "https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v9.9.9"

			updated, _ := m.Update(UpdateCompleteMsg{Success: tt.success, NewVersion: tt.version})
			m = updated.(*Model)

			if tt.wantClear {
				if m.updateAvailable || m.updateTag != "" || m.updateURL != "" {
					t.Fatalf("successful update left a repeatable notice: available=%v tag=%q url=%q",
						m.updateAvailable, m.updateTag, m.updateURL)
				}
				return
			}
			if !m.updateAvailable || m.updateTag != "v9.9.9" || m.updateURL == "" {
				t.Fatalf("failed update cleared the retry notice: available=%v tag=%q url=%q",
					m.updateAvailable, m.updateTag, m.updateURL)
			}
		})
	}
}

func TestUpdateStateRefreshesVisibleDetailNotice(t *testing.T) {
	m := NewModel([]model.Issue{{ID: "1", Title: "One", Status: model.StatusOpen}}, nil, "")
	m.isSplitView = true
	m.focused = focusDetail
	m.viewport.Width = 120
	m.viewport.Height = 40
	m.updateViewportContent()

	updated, _ := m.Update(UpdateMsg{
		TagName: "v9.9.9",
		URL:     "https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v9.9.9",
	})
	m = updated.(*Model)
	if view := m.viewport.View(); !strings.Contains(view, "v9.9.9") {
		t.Fatalf("visible detail pane did not refresh after update discovery: %q", view)
	}

	updated, _ = m.Update(UpdateCompleteMsg{Success: true, NewVersion: "v9.9.9"})
	m = updated.(*Model)
	if view := m.viewport.View(); strings.Contains(view, "v9.9.9") {
		t.Fatalf("visible detail pane retained completed update notice: %q", view)
	}
}

func TestUpdateModalTickIsForwardedByModel(t *testing.T) {
	m := NewModel([]model.Issue{{ID: "1", Title: "One", Status: model.StatusOpen}}, nil, "")
	m.showUpdateModal = true
	m.updateModal = NewUpdateModal("v9.9.9", "", m.theme)
	m.updateModal.state = UpdateStateDownloading
	m.updateModal.startTime = time.Now()
	m.focused = focusUpdateModal

	updated, cmd := m.Update(updateTickMsg{startedAt: m.updateModal.startTime})
	m = updated.(*Model)
	if cmd == nil {
		t.Fatal("parent model dropped the update modal's repaint tick")
	}
	if m.updateModal.state != UpdateStateDownloading {
		t.Fatalf("tick changed update state to %v", m.updateModal.state)
	}
}

func TestHistoryViewToggle(t *testing.T) {
	issues := []model.Issue{
		{ID: "bv-1", Title: "Test Issue", Status: model.StatusOpen},
	}
	m := NewModel(issues, nil, "")

	// Make model ready
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = updated.(*Model)

	// h should toggle history view on
	if m.isHistoryView {
		t.Fatalf("history view should be off initially")
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("h")})
	m = updated.(*Model)

	if !m.isHistoryView {
		t.Fatalf("expected history view to be on after h key")
	}
	if m.focused != focusHistory {
		t.Fatalf("expected focus to be on history, got %v", m.focused)
	}

	// h again should toggle off
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("h")})
	m = updated.(*Model)

	if m.isHistoryView {
		t.Fatalf("expected history view to be off after second h key")
	}
	if m.focused != focusList {
		t.Fatalf("expected focus to be back on list, got %v", m.focused)
	}
}

func TestHistoryViewKeys(t *testing.T) {
	issues := []model.Issue{
		{ID: "bv-1", Title: "Test Issue", Status: model.StatusOpen},
	}
	m := NewModel(issues, nil, "")

	// Make model ready
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = updated.(*Model)

	// Enter history view
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("h")})
	m = updated.(*Model)

	// Esc should close history view
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(*Model)

	if m.isHistoryView {
		t.Fatalf("expected history view to be closed after Esc")
	}

	// Re-enter and test 'c' key cycles confidence
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("h")})
	m = updated.(*Model)
	makeHistoryReportCurrent(m, createTestHistoryReport())

	initialConf := m.historyView.GetMinConfidence()
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	m = updated.(*Model)

	if m.historyView.GetMinConfidence() == initialConf {
		t.Fatalf("expected confidence to change after 'c' key")
	}
}

func TestForceRefreshUsesExistingBackgroundWorkerWaiter(t *testing.T) {
	worker, err := NewBackgroundWorker(WorkerConfig{})
	if err != nil {
		t.Fatalf("NewBackgroundWorker failed: %v", err)
	}
	defer worker.Stop()

	m := NewModel([]model.Issue{{ID: "1", Title: "One", Status: model.StatusOpen}}, nil, "")
	m.backgroundWorker = worker

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	m = updated.(*Model)
	if cmd != nil {
		t.Fatal("force refresh started an additional worker-channel waiter")
	}
	if m.statusMsg != "Refreshing…" || m.statusIsError {
		t.Fatalf("refresh status=%q error=%v", m.statusMsg, m.statusIsError)
	}
}

func TestForceRefreshAdvancesUnchangedSourceDeferralClock(t *testing.T) {
	t.Chdir(t.TempDir())
	beadsPath := filepath.Join(t.TempDir(), "issues.jsonl")
	content := []byte("{\"id\":\"ready\",\"title\":\"Ready\",\"status\":\"open\",\"priority\":1,\"issue_type\":\"task\"}\n" +
		"{\"id\":\"scheduled\",\"title\":\"Scheduled\",\"status\":\"open\",\"priority\":1,\"issue_type\":\"task\",\"defer_until\":\"2001-01-02T00:00:00Z\"}\n")
	if err := os.WriteFile(beadsPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	worker, err := NewBackgroundWorker(WorkerConfig{BeadsPath: beadsPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(worker.Stop)
	loaded := worker.buildSnapshot(true)
	if loaded == nil {
		t.Fatal("real source did not load")
	}
	loaded.Analysis.WaitForPhase2()
	t.Cleanup(loaded.releasePooledIssues)

	// Prepare an unpublished historical snapshot using the actual loaded rows.
	// Its file and load metadata match today's source, but its clock precedes
	// the deferral. No installed analyzer is mutated to simulate time passing.
	before := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	builder := NewSnapshotBuilder(cloneIssuesForAsync(loaded.Issues), loaded.Analyzer.Readiness())
	builder.analyzer.SetNow(before)
	previous := builder.Build()
	previous.Analysis.WaitForPhase2()
	previous.DataHash = analysis.ComputeDataHash(previous.Issues)
	previous.AuthorityHash = loaded.AuthorityHash
	previous.DatasetTier = loaded.DatasetTier
	previous.SourceIssueCountHint = loaded.SourceIssueCountHint
	if previous.DataHash != loaded.DataHash || previous.CountReady != 1 {
		t.Fatal("historical fixture did not preserve source identity and deferred readiness")
	}
	worker.mu.Lock()
	worker.snapshot = previous
	worker.lastHash = previous.DataHash
	worker.mu.Unlock()
	if result := worker.buildSnapshotResult(false); result.err != nil || result.snapshot != nil || !result.clearError {
		t.Fatalf("unchanged source did not exercise normal dedup: %#v", result)
	}

	m := NewModel(cloneIssuesForAsync(loaded.Issues), nil, beadsPath)
	t.Cleanup(m.Stop)
	m.backgroundWorker = worker
	m.currentFilter = "ready"
	m.Update(SnapshotReadyMsg{Snapshot: previous})
	if visible := m.FilteredIssues(); m.countReady != 1 || len(visible) != 1 || visible[0].ID != "ready" {
		t.Fatalf("retained snapshot clock disagrees with ready view: count=%d visible=%v", m.countReady, visible)
	}

	// Use the standing worker waiter and real key handler, without a watcher
	// event or a source edit. A missing Force flag would leave the waiter empty.
	received := make(chan tea.Msg, 1)
	go func() { received <- WaitForBackgroundWorkerMsgCmd(worker)() }()
	started := time.Now()
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	select {
	case msg := <-received:
		m.Update(msg)
	case <-time.After(5 * time.Second):
		t.Fatal("Ctrl+R did not deliver a fresh snapshot for unchanged source")
	}
	if m.snapshot == previous || m.snapshot == nil || m.snapshot.DataHash != previous.DataHash {
		t.Fatal("forced refresh did not replace the snapshot while preserving source identity")
	}
	if now := m.analyzer.Now(); now.Before(started) || now.After(time.Now()) {
		t.Fatalf("forced refresh did not capture its real load clock: %v", now)
	}
	checkReady := func(stage string) {
		t.Helper()
		visible := m.FilteredIssues()
		seen := make(map[string]bool, len(visible))
		for _, issue := range visible {
			seen[issue.ID] = true
		}
		if m.countReady != 2 || len(visible) != 2 || !seen["ready"] || !seen["scheduled"] {
			t.Fatalf("%s: refreshed readiness count=%d visible=%v", stage, m.countReady, visible)
		}
	}
	checkReady("snapshot delivery")
	cmd := m.preparePhase2Cmd()
	if cmd == nil {
		t.Fatal("fresh snapshot did not prepare Phase 2")
	}
	m.Update(cmd())
	checkReady("completed Phase 2")
	if m.snapshot.phase2Triage == nil || m.snapshot.phase2Triage.QuickRef.ActionableCount != 2 {
		t.Fatal("completed triage did not use the refreshed deferral clock")
	}
	unchanged, err := os.ReadFile(beadsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unchanged, content) {
		t.Fatal("forced refresh changed the issue source")
	}
}

func TestForceRefreshDetachesStoppedBackgroundWorker(t *testing.T) {
	worker, err := NewBackgroundWorker(WorkerConfig{})
	if err != nil {
		t.Fatalf("NewBackgroundWorker failed: %v", err)
	}
	worker.Stop()

	m := NewModel([]model.Issue{{ID: "1", Title: "One", Status: model.StatusOpen}}, nil, "")
	m.backgroundWorker = worker

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	m = updated.(*Model)
	if cmd != nil {
		t.Fatal("unavailable stopped-worker refresh unexpectedly scheduled work")
	}
	if m.backgroundWorker != nil {
		t.Fatal("stopped background worker remained installed")
	}
	if m.statusMsg != "Refresh unavailable" || !m.statusIsError {
		t.Fatalf("stopped-worker refresh status=%q error=%v", m.statusMsg, m.statusIsError)
	}
}

func TestWave42AndPass39TUIOperatorParity(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID: "ROOT-1", Title: "Actionable root blocker", Status: model.StatusOpen, Priority: 1,
			IssueType: model.TypeTask, CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: now,
		},
		{
			ID: "BLOCKED-1", Title: "Blocked downstream task", Status: model.StatusOpen, Priority: 1,
			IssueType: model.TypeTask, CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "BLOCKED-1", DependsOnID: "ROOT-1", Type: model.DepBlocks}},
		},
		{
			ID: "NR-1", Title: "Draft not-ready task", Status: model.StatusOpen, Priority: 2,
			IssueType: model.TypeTask, Labels: []string{"wip"}, CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now,
		},
		{
			ID: "EPH-1", Title: "Ephemeral scratch", Status: model.StatusOpen, Priority: 0,
			IssueType: model.TypeTask, Ephemeral: true, CreatedAt: now.Add(-90 * 24 * time.Hour), UpdatedAt: now.Add(-60 * 24 * time.Hour),
		},
	}

	m := NewModel(issues, nil, "")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 42})
	m = updated.(*Model)
	press := func(key string) {
		t.Helper()
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
		m = updated.(*Model)
	}

	// 1. A39-P1-5: NewModel initializes insightsPanel readiness; Ephemeral EPH-1 excluded from activeScopeRiskMap & Insights watchlist.
	if m.insightsPanel.readiness == nil {
		t.Fatal("A39-P1-5 expected insightsPanel readiness to be initialized")
	}
	if _, hasEph := m.activeScopeRiskMap()["EPH-1"]; hasEph {
		t.Fatal("A39-P2-9 Ephemeral EPH-1 must be excluded from activeScopeRiskMap")
	}

	// 2. W42-4: focusDetail W toggles Batch What-If, and B jumps directly to actionable root blocker ROOT-1!
	m.selectListIssueByID("BLOCKED-1")
	m.focused = focusDetail
	m.updateViewportContent()
	press("W")
	if !m.listWhatIfBatchSet["BLOCKED-1"] {
		t.Fatalf("W42-4 pressing W in focusDetail must toggle BLOCKED-1 in Batch What-If, got set=%v", m.listWhatIfBatchSet)
	}
	press("B")
	sel := m.selectedIssueForAction()
	if sel == nil || sel.ID != "ROOT-1" {
		t.Fatalf("W42-4 pressing B in focusDetail on BLOCKED-1 must jump to root blocker ROOT-1, got %+v (status=%q)", sel, m.statusMsg)
	}

	// 3. W42-4: Alerts & Hygiene modal (!) f filter cycles severity on Tab 0 and type on Tab 1;
	//    dismissing last item under active severity filter must NOT auto-close modal while unfiltered alerts remain!
	m.alerts = []drift.Alert{
		{Type: drift.AlertStaleIssue, Severity: drift.SeverityCritical, IssueID: "ROOT-1", Message: "Crit alert"},
		{Type: drift.AlertStaleIssue, Severity: drift.SeverityWarning, IssueID: "BLOCKED-1", Message: "Warn alert"},
	}
	m.suggestionsCache = []analysis.Suggestion{
		{Type: analysis.SuggestionCycleWarning, TargetBead: "ROOT-1", Summary: "Cycle warn"},
		{Type: analysis.SuggestionStaleCleanup, TargetBead: "BLOCKED-1", Summary: "Stale item"},
	}
	m.suggestionsCacheLoaded = true
	m.suggestionsCacheGen = m.semanticDataGeneration
	m.suggestionsCacheScope = m.etaScopeKey()
	m.recomputeVisibleAlertCounts()

	press("!")
	if !m.showAlertsPanel || m.alertsTab != 0 {
		t.Fatalf("expected Alerts panel open on Tab 0, show=%v tab=%d", m.showAlertsPanel, m.alertsTab)
	}
	press("f")
	if m.alertsSeverityFilter != string(drift.SeverityCritical) || len(m.filteredModalAlerts()) != 1 {
		t.Fatalf("W42-4 expected critical filter with 1 alert, filter=%q count=%d", m.alertsSeverityFilter, len(m.filteredModalAlerts()))
	}
	// Dismiss the only critical alert while a warning alert still exists -> modal MUST stay open!
	press("d")
	if !m.showAlertsPanel || len(m.filteredModalAlerts()) != 0 || len(m.activeScopedAlerts()) != 1 {
		t.Fatalf("W42-4 dismissing last filtered alert must keep modal open while unfiltered alerts exist: show=%v filtered=%d total=%d",
			m.showAlertsPanel, len(m.filteredModalAlerts()), len(m.activeScopedAlerts()))
	}
	// Cycle filter to warning -> sees the remaining warning alert!
	press("f")
	if m.alertsSeverityFilter != string(drift.SeverityWarning) || len(m.filteredModalAlerts()) != 1 {
		t.Fatalf("W42-4 expected warning filter with 1 alert, filter=%q count=%d", m.alertsSeverityFilter, len(m.filteredModalAlerts()))
	}
	// Switch to Tab 1 (Suggestions) and cycle type filter with f -> cycle!
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = updated.(*Model)
	if m.alertsTab != 1 {
		t.Fatalf("expected Tab to switch to suggestions tab 1, got %d", m.alertsTab)
	}
	press("f")
	if m.suggestionsTypeFilter != "cycle" || len(m.filteredModalSuggestions()) != 1 || m.filteredModalSuggestions()[0].Type != analysis.SuggestionCycleWarning {
		t.Fatalf("W42-4 expected cycle suggestion filter, filter=%q got=%+v", m.suggestionsTypeFilter, m.filteredModalSuggestions())
	}
	press("q")

	// 4. W42-4: History Hotspots (H) J/K open-bead selection + o jump directly to selected bead detail!
	histReport := &correlation.HistoryReport{
		Histories: map[string]correlation.BeadHistory{
			"ROOT-1": {
				BeadID: "ROOT-1", Title: "Actionable root blocker", Status: "open",
				Commits: []correlation.CorrelatedCommit{{SHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ShortSHA: "aaaaaaa", Files: []correlation.FileChange{{Path: "pkg/core.go", Action: "M"}}}},
			},
			"BLOCKED-1": {
				BeadID: "BLOCKED-1", Title: "Blocked downstream task", Status: "open",
				Commits: []correlation.CorrelatedCommit{{SHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ShortSHA: "bbbbbbb", Files: []correlation.FileChange{{Path: "pkg/core.go", Action: "M"}}}},
			},
		},
	}
	m.historyView.SetReportAndIssues(histReport, issues)
	m.historyReportDataGeneration = m.semanticDataGeneration
	m.isHistoryView = true
	m.focused = focusHistory
	press("H")
	if !m.historyView.IsHotspotsMode() {
		t.Fatal("W42-4 expected H to enter Hotspots mode")
	}
	firstID := m.historyView.SelectedHotspotBeadID()
	press("J")
	secondID := m.historyView.SelectedHotspotBeadID()
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatalf("W42-4 J in Hotspots mode must move selection between open beads: first=%q second=%q", firstID, secondID)
	}
	press("K")
	if backID := m.historyView.SelectedHotspotBeadID(); backID != firstID {
		t.Fatalf("W42-4 K in Hotspots mode must return to first open bead %q, got %q", firstID, backID)
	}
	press("J")
	press("o")
	if m.isHistoryView || m.focused != focusDetail {
		t.Fatalf("W42-4 pressing o in Hotspots mode must exit History into focusDetail, isHistory=%v focus=%v", m.isHistoryView, m.focused)
	}
	if jumped := m.selectedIssueForAction(); jumped == nil || jumped.ID != secondID {
		t.Fatalf("W42-4 pressing o in Hotspots mode must open selected bead %q, got %+v", secondID, jumped)
	}
}

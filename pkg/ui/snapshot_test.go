package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/Dicklesworthstone/beads_viewer/pkg/recipe"
	"github.com/Dicklesworthstone/beads_viewer/pkg/search"
	"github.com/Dicklesworthstone/beads_viewer/pkg/testutil"
)

func newPhase2ListReuseModel(t *testing.T, count int) *Model {
	t.Helper()
	now := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	issues := make([]model.Issue, count)
	for i := range issues {
		issues[i] = model.Issue{ID: fmt.Sprintf("row-%04d", i), Title: fmt.Sprintf("Row %04d", i), Status: model.StatusOpen, Priority: i % 3, CreatedAt: now, UpdatedAt: now}
	}
	m := NewModel(issues, nil, "")
	t.Cleanup(m.Stop)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 45})
	m.analysis.WaitForPhase2()
	builder := NewSnapshotBuilder(cloneIssuesForAsync(issues)).WithAnalysis(m.analysis)
	builder.analyzer.SetNow(now)
	m.Update(SnapshotReadyMsg{Snapshot: builder.Build()})
	return m
}

func TestPreparedPhase2PristineListPreservesSelectionAndFilterFence(t *testing.T) {
	m := newPhase2ListReuseModel(t, 8)
	source := m.snapshot
	m.list.Select(3)
	selected := m.selectedListIssueID(false, "")
	oldRows := m.list.Items()
	oldValues := append([]list.Item(nil), oldRows...)
	dataGeneration, queryGeneration := m.listDataGeneration, m.listQueryGeneration
	// This real asynchronous filter owns the old row slice. Its result must
	// remain harmless after Phase2 installs a different detached list.
	oldList := m.list
	oldList.SetFilterText("Row")
	filterCmd := waitForSnapshotListFilterCmd(source, dataGeneration, queryGeneration, "Row", selected, oldList.SetItems(oldRows))
	filterResult := make(chan tea.Msg, 1)
	go func() { filterResult <- filterCmd() }()
	completion := m.preparePhase2Cmd()().(Phase2ReadyMsg)
	m.Update(completion)
	if !reflect.DeepEqual(m.list.Items(), completion.prepared.listModelItems) {
		t.Fatal("completed default list differs from exact prepared issue/metric/triage rows")
	}
	if &m.list.Items()[0] == &oldRows[0] || &m.list.Items()[0] == &completion.prepared.listModelItems[0] || !reflect.DeepEqual(oldRows, oldValues) {
		t.Fatal("completion mutated or reused a slice owned by snapshot/filter readers")
	}
	if got := m.selectedListIssueID(false, ""); got != selected || m.listDataGeneration != dataGeneration+1 || m.listQueryGeneration != queryGeneration {
		t.Fatalf("completion changed selection or filter generations: selected=%s data=%d query=%d", got, m.listDataGeneration, m.listQueryGeneration)
	}
	stale := <-filterResult
	m.list.SetFilterText("Row")
	before := append([]list.Item(nil), m.list.VisibleItems()...)
	m.Update(stale)
	if !reflect.DeepEqual(m.list.VisibleItems(), before) || m.snapshot != completion.prepared {
		t.Fatal("old asynchronous filter replaced completed rows")
	}
}

func TestPreparedPhase2PreservesChangedListPresentation(t *testing.T) {
	for _, change := range []string{"search-and-diff", "reordered", "subset", "active-filter"} {
		t.Run(change, func(t *testing.T) {
			m := newPhase2ListReuseModel(t, 8)
			cmd := m.preparePhase2Cmd()
			items := append([]list.Item(nil), m.list.Items()...)
			switch change {
			case "search-and-diff":
				item := items[0].(IssueItem)
				item.SearchScore, item.SearchTextScore, item.SearchScoreSet = 0.83, 0.79, true
				item.SearchComponents = map[string]float64{"text": 0.79, "pagerank": 0.04}
				item.DiffStatus = DiffStatusModified
				items[0] = item
				m.replaceListPresentation(items, item.Issue.ID)
			case "reordered":
				for left, right := 0, len(items)-1; left < right; left, right = left+1, right-1 {
					items[left], items[right] = items[right], items[left]
				}
				m.setListItems(items)
			case "subset":
				m.setListItems(items[2:5])
			case "active-filter":
				m.list.SetFilterText("0003")
			}
			m.list.Select(0)
			selected := m.selectedListIssueID(m.list.FilterState() != list.Unfiltered, m.list.FilterInput.Value())
			before := append([]list.Item(nil), m.list.Items()...)
			completion := cmd().(Phase2ReadyMsg)
			m.Update(completion)
			want := make([]list.Item, len(before))
			for i, raw := range before {
				item := raw.(IssueItem)
				id := item.Issue.ID
				item.GraphScore = m.analysis.GetPageRankScore(id)
				item.Impact = m.analysis.GetCriticalPathScore(id)
				item.TriageScore = completion.prepared.TriageScores[id]
				reasons := completion.prepared.TriageReasons[id]
				item.TriageReason, item.TriageReasons = reasons.Primary, reasons.All
				item.IsQuickWin, item.IsBlocker = completion.prepared.QuickWinSet[id], completion.prepared.BlockerSet[id]
				item.UnblocksCount = len(completion.prepared.UnblocksMap[id])
				want[i] = item
			}
			if !reflect.DeepEqual(m.list.Items(), want) {
				t.Fatal("Phase2 discarded current membership/order/search/diff presentation")
			}
			if got := m.selectedListIssueID(m.list.FilterState() != list.Unfiltered, m.list.FilterInput.Value()); got != selected {
				t.Fatalf("Phase2 changed selected ID: got %s want %s", got, selected)
			}
			if change == "active-filter" && (m.list.FilterInput.Value() != "0003" || len(m.list.VisibleItems()) != 1) {
				t.Fatal("Phase2 lost the active filter and its actual match")
			}
		})
	}
}

func TestPreparedPhase2PreservesScopedList(t *testing.T) {
	for _, scope := range []string{"workspace", "candidate", "recipe"} {
		t.Run(scope, func(t *testing.T) {
			issues := recipePresentationIssues()
			issues[0].SourceRepo, issues[1].SourceRepo, issues[2].SourceRepo = "api", "web", "api"
			var readinessScope []ReadinessScope
			if scope == "candidate" {
				readinessScope = []ReadinessScope{{Authority: model.NewReadinessIndex(issues), CandidateIDs: map[string]bool{"view-1": true, "view-3": true}}}
			}
			m := NewModel(cloneIssuesForAsync(issues), nil, "", readinessScope...)
			t.Cleanup(m.Stop)
			builder := NewSnapshotBuilder(cloneIssuesForAsync(issues)).WithAnalysis(m.analysis)
			builder.analyzer.SetNow(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
			wantIDs := []string{"view-1", "view-3"}
			switch scope {
			case "workspace":
				m.workspaceMode = true
				m.activeRepos = map[string]bool{"api": true}
			case "candidate":
				m.SetFilter("ready")
				wantIDs = []string{"view-1"}
			case "recipe":
				r := &recipe.Recipe{Name: "api-items", Filters: recipe.FilterConfig{ExcludeTags: []string{"beta"}}}
				m.setActiveRecipe(r)
				builder.WithRecipe(r)
			}
			m.Update(SnapshotReadyMsg{Snapshot: builder.Build()})
			if !reflect.DeepEqual(performanceListIDs(m), wantIDs) {
				t.Fatalf("scope setup: IDs=%v want=%v", performanceListIDs(m), wantIDs)
			}
			m.list.Select(len(wantIDs) - 1)
			selected := m.selectedListIssueID(false, "")
			completion := m.preparePhase2Cmd()().(Phase2ReadyMsg)
			m.Update(completion)
			if !reflect.DeepEqual(performanceListIDs(m), wantIDs) || m.selectedListIssueID(false, "") != selected {
				t.Fatal("Phase2 replaced scoped membership, order or selection with full snapshot rows")
			}
			for _, raw := range m.list.Items() {
				item := raw.(IssueItem)
				if item.GraphScore != m.analysis.GetPageRankScore(item.Issue.ID) || item.TriageScore != completion.prepared.TriageScores[item.Issue.ID] {
					t.Fatalf("scoped row %s did not receive completed metrics/triage", item.Issue.ID)
				}
			}
		})
	}
}

func TestRawPhase2PristineListMatchesCompletedSnapshot(t *testing.T) {
	m := newPhase2ListReuseModel(t, 8)
	source := m.snapshot
	m.list.Select(3)
	selected := m.selectedListIssueID(false, "")
	generation := m.listDataGeneration
	message := WaitForPhase2Cmd(m.analysis)().(Phase2ReadyMsg)
	if message.prepared != nil {
		t.Fatal("raw completion control unexpectedly contains prepared data")
	}
	want := source.WithPhase2(message.Stats, message.Insights, m.issues, m.analyzer)
	m.Update(message)
	if m.snapshot == source || !m.snapshot.IsPhase2Ready() || !reflect.DeepEqual(m.list.Items(), want.listModelItems) {
		t.Fatal("valid raw completion failed to install current completed rows")
	}
	if m.selectedListIssueID(false, "") != selected || m.listDataGeneration != generation+1 {
		t.Fatal("valid raw completion changed selection or list generation semantics")
	}
}

func TestPreparedPhase2ListAvoidsReboxingEveryRow(t *testing.T) {
	m := newPhase2ListReuseModel(t, 1024)
	m.Update(m.preparePhase2Cmd()())
	want := append([]list.Item(nil), m.list.Items()...)
	selected := m.selectedListIssueID(false, "")
	allocations := testing.AllocsPerRun(1, func() { m.refreshListItemsPhase2() })
	if !reflect.DeepEqual(m.list.Items(), want) || m.selectedListIssueID(false, "") != selected {
		t.Fatal("allocation probe changed completed rows or selection")
	}
	// Reboxing each of1024 already prepared rows alone exceeds this bound.
	// The real refresh still copies its slice and updates the selected detail.
	if allocations >= 512 {
		t.Fatalf("pristine1024-row Phase2 refresh allocated %.0f times, want <512", allocations)
	}
	t.Logf("pristine1024-row Phase2 refresh allocations=%.0f", allocations)
}

func TestInitialPreparedPhase2InstallsCompletedTriage(t *testing.T) {
	now := time.Date(2001, 1, 2, 0, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{ID: "a", Title: "Dependent", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour), Dependencies: []*model.Dependency{{DependsOnID: "b", Type: model.DepBlocks}}},
		{ID: "b", Title: "Prerequisite", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour)},
		{ID: "c", Title: "Independent", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour)},
	}
	m := NewModel(cloneIssuesForAsync(issues), nil, "")
	t.Cleanup(m.Stop)
	if m.snapshot != nil {
		t.Fatal("initial lifecycle fixture unexpectedly already has a snapshot")
	}
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 60})
	if !m.selectVisibleListItemByID("b") {
		t.Fatal("startup list is missing the prerequisite issue")
	}
	m.analysis.WaitForPhase2()
	m.analyzer.SetNow(now)
	want := analysis.ComputeTriageFromAnalyzer(m.analyzer, m.analysis, m.issues, analysis.TriageOptions{}, now)
	msg, ok := m.preparePhase2Cmd()().(Phase2ReadyMsg)
	if !ok || msg.prepared == nil || msg.sourceSnapshot != nil {
		t.Fatal("initial production command did not create a prepared snapshot")
	}
	if !reflect.DeepEqual(msg.prepared.phase2Triage.Recommendations, want.Recommendations) {
		t.Fatal("off-loop preparation did not use the completed Stats and captured clock")
	}
	_, followup := m.Update(msg)
	t.Logf("clock=%s status=%+v source_nil=%v installed=%v cancelled=%v followup=%v", m.analyzer.Now(), m.analysis.Status(), msg.sourceSnapshot == nil, m.snapshot == msg.prepared, msg.preparationCtx.Err(), followup != nil)
	if m.snapshot != msg.prepared || !m.snapshot.IsPhase2Ready() {
		t.Error("accepted initial completion did not install its prepared snapshot")
	}
	if !reflect.DeepEqual(m.triageScores, msg.prepared.TriageScores) || !reflect.DeepEqual(m.triageReasons, msg.prepared.TriageReasons) {
		t.Errorf("initial completion kept startup triage: scores=%v want=%v reasons=%+v want=%+v", m.triageScores, msg.prepared.TriageScores, m.triageReasons, msg.prepared.TriageReasons)
	}
	for _, raw := range m.list.Items() {
		item := raw.(IssueItem)
		id := item.Issue.ID
		reasons := msg.prepared.TriageReasons[id]
		if item.TriageScore != msg.prepared.TriageScores[id] || item.TriageReason != reasons.Primary || !reflect.DeepEqual(item.TriageReasons, reasons.All) {
			t.Errorf("visible item %s retained startup triage: %+v", id, item)
		}
	}
	if got := m.selectedListIssueID(false, ""); got != "b" {
		t.Fatalf("initial completion changed selected issue: got %q want b", got)
	}
	m.viewport.Height = m.viewport.TotalLineCount()
	m.viewport.GotoTop()
	detail := ansi.Strip(m.viewport.View())
	if !strings.Contains(detail, fmt.Sprintf("%.2f/1.00", msg.prepared.TriageScores["b"])) ||
		!strings.Contains(detail, msg.prepared.TriageReasons["b"].Primary) || strings.Contains(detail, "No activity in") {
		t.Errorf("selected detail did not render the completed score and captured-clock reasons:\n%s", detail)
	}
}

func TestWithPhase2ListItemsContainCompletedResults(t *testing.T) {
	issues := recipePresentationIssues()
	builder := NewSnapshotBuilder(cloneIssuesForAsync(issues))
	builder.analyzer.SetNow(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC))
	source := builder.Build()
	source.Analysis.WaitForPhase2()
	before := deepCopyListItems(source.ListItems)
	completed := source.WithPhase2(source.Analysis, source.Analysis.GenerateInsights(len(issues)), source.Issues, source.Analyzer)
	if !reflect.DeepEqual(source.ListItems, before) {
		t.Fatal("completion mutated its source list items")
	}
	for i, item := range completed.ListItems {
		id := item.Issue.ID
		reasons := completed.TriageReasons[id]
		if item.GraphScore != completed.Analysis.GetPageRankScore(id) || item.Impact != completed.Analysis.GetCriticalPathScore(id) || item.TriageScore != completed.TriageScores[id] || item.TriageReason != reasons.Primary || !reflect.DeepEqual(item.TriageReasons, reasons.All) || item.IsQuickWin != completed.QuickWinSet[id] || item.IsBlocker != completed.BlockerSet[id] || item.UnblocksCount != len(completed.UnblocksMap[id]) {
			t.Errorf("prepared list item %s retains Phase1 metrics/triage: %+v", id, item)
		}
		if !reflect.DeepEqual(completed.listModelItems[i], item) || completed.listIndexByID[id] != i {
			t.Errorf("prepared list caches disagree for %s", id)
		}
	}
}

func TestPreparedPhase2PreservesResultsAndCurrentPresentation(t *testing.T) {
	issues := recipePresentationIssues()
	analyzer := analysis.NewAnalyzer(issues)
	stats := analyzer.Analyze()
	makeModel := func() *Model {
		builder := NewSnapshotBuilder(cloneIssuesForAsync(issues)).WithAnalysis(&stats)
		builder.analyzer.SetNow(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
		snapshot := builder.Build()
		m := NewModel(cloneIssuesForAsync(issues), nil, "")
		t.Cleanup(m.Stop)
		m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
		m.Update(SnapshotReadyMsg{Snapshot: snapshot})
		return m
	}
	legacy, prepared := makeModel(), makeModel()
	cmd := prepared.preparePhase2Cmd()
	// The user changes presentation after the command captured its inputs.
	r := &recipe.Recipe{Name: "current", Filters: recipe.FilterConfig{ExcludeTags: []string{"beta"}}, View: recipe.ViewConfig{Columns: []string{"title"}, TruncateTitle: 5}}
	for _, m := range []*Model{legacy, prepared} {
		m.setActiveRecipe(r)
		m.applyRecipe(r)
		m.list.Select(1)
	}
	selected := prepared.selectedListIssueID(false, "")
	legacy.Update(WaitForPhase2Cmd(&stats)())
	msg, ok := cmd().(Phase2ReadyMsg)
	if !ok || msg.prepared == nil {
		t.Fatal("production command did not prepare Phase2 results off the UI loop")
	}
	prepared.Update(msg)
	if got := prepared.selectedListIssueID(false, ""); got != selected {
		t.Fatalf("late preparation changed user selection: got %q want %q", got, selected)
	}
	if !reflect.DeepEqual(prepared.priorityHints, legacy.priorityHints) || !reflect.DeepEqual(performanceListIDs(prepared), performanceListIDs(legacy)) {
		t.Fatal("prepared Phase2 changed priority results or current recipe membership/order")
	}
	if !reflect.DeepEqual(prepared.snapshot.TriageScores, legacy.snapshot.TriageScores) ||
		!reflect.DeepEqual(prepared.snapshot.phase2Triage.Recommendations, legacy.snapshot.phase2Triage.Recommendations) ||
		!reflect.DeepEqual(prepared.snapshot.phase2Triage.QuickRef, legacy.snapshot.phase2Triage.QuickRef) {
		t.Fatal("prepared Phase2 changed exact triage scores, recommendations, or readiness")
	}
	if prepared.View() != legacy.View() {
		t.Fatal("prepared Phase2 changed the rendered current recipe/selection")
	}
}

func TestSnapshotBuilderAndPreparedPhase2UseSourceClock(t *testing.T) {
	now := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	deferred := now.Add(time.Hour)
	issues := []model.Issue{
		{ID: "ready", Title: "Ready", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now},
		{ID: "later", Title: "Later", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now, DeferUntil: &deferred},
	}
	builder := NewSnapshotBuilder(issues)
	builder.analyzer.SetNow(now)
	stats := builder.analyzer.Analyze()
	builder.WithAnalysis(&stats)
	started := time.Now()
	snapshot := builder.Build()
	if snapshot.CountReady != 1 {
		t.Fatalf("Phase1 ignored source clock: ready=%d triage=%v", snapshot.CountReady, snapshot.TriageScores)
	}
	if snapshot.CreatedAt.Before(started) || snapshot.CreatedAt.After(time.Now()) {
		t.Fatal("snapshot freshness timestamp must remain actual build time")
	}
	m := NewModel(cloneIssuesForAsync(issues), nil, "")
	t.Cleanup(m.Stop)
	m.candidateIDs = map[string]bool{"ready": true, "later": true}
	m.Update(SnapshotReadyMsg{Snapshot: snapshot})
	if !m.analyzer.Now().Equal(now) || m.countReady != 1 {
		t.Fatal("candidate-scoped reload discarded the source scoring clock")
	}
	wantTriage := analysis.ComputeTriageFromAnalyzer(m.analyzer, &stats, m.issues, analysis.TriageOptions{}, now)
	for _, rec := range wantTriage.Recommendations {
		if m.triageScores[rec.ID] != rec.Score {
			t.Fatalf("scoped Phase1 score ignored source clock: %s got %.17g want %.17g", rec.ID, m.triageScores[rec.ID], rec.Score)
		}
	}
	stale := m.preparePhase2Cmd()()
	if stale.(Phase2ReadyMsg).prepared.phase2Triage.QuickRef.ActionableCount != 1 {
		t.Fatal("Phase2 ignored source clock for deferred readiness")
	}
	// A changed scoring instant must not install a result for the old clock.
	m.analyzer.SetNow(deferred.Add(time.Second))
	_, retry := m.Update(stale)
	if retry == nil || m.snapshot != snapshot {
		t.Fatal("changed source clock installed stale preparation instead of scheduling current scoring")
	}
	msg, ok := retry().(Phase2ReadyMsg)
	if !ok || msg.prepared.phase2Triage.QuickRef.ActionableCount != 2 {
		t.Fatal("new scoring instant did not admit the now-ready deferred issue")
	}
	m.Update(msg)
	if m.snapshot.phase2Triage.QuickRef.ActionableCount != 2 {
		t.Fatal("current-clock completion did not install deferred issue triage")
	}
}

func TestPreparedPhase2RejectsChangedWeightsWithoutRenormalizing(t *testing.T) {
	m := newRecipePresentationModel(t, nil)
	m.Update(SnapshotReadyMsg{Snapshot: NewSnapshotBuilder(cloneIssuesForAsync(m.issues)).WithAnalysis(m.analysis).Build()})
	source := m.snapshot
	stale := m.preparePhase2Cmd()()
	weights := m.analyzer.Weights()
	weights.PageRank += 0.05
	weights.PriorityBoost -= 0.05
	m.analyzer.SetWeights(weights)
	weights = m.analyzer.Weights()
	_, retry := m.Update(stale)
	if m.snapshot != source || retry == nil {
		t.Fatal("changed weights installed stale preparation")
	}
	msg, ok := retry().(Phase2ReadyMsg)
	if !ok || msg.sourceWeights != weights {
		t.Fatal("retry did not capture current weights")
	}
	m.Update(msg)
	want := analysis.ComputeTriageFromAnalyzer(m.analyzer, m.analysis, m.issues, analysis.TriageOptions{}, m.analyzer.Now())
	if !reflect.DeepEqual(m.snapshot.phase2Triage.Recommendations, want.Recommendations) {
		t.Fatal("prepared triage changed exact source weights/components through a second normalization")
	}
}

func TestPreparedPhase2PreservesWorkerMetadataAndSinglePoolLease(t *testing.T) {
	issues := recipePresentationIssues()
	snapshot := NewSnapshotBuilder(cloneIssuesForAsync(issues)).Build()
	if snapshot.phase2Input == nil || snapshot.phase2Input.phase2Input != nil {
		t.Fatal("builder must retain one detached input, without a snapshot history chain")
	}
	// These fields are filled by the worker after Build has detached its inputs.
	snapshot.DataHash, snapshot.AuthorityHash = "source-data", "source-authority"
	snapshot.LoadWarningCount, snapshot.StaleWarning = 3, true
	releases := 0
	snapshot.pooledIssues = &pooledIssueLease{refs: []*model.Issue{{ID: "parser-owned"}}, release: func(refs []*model.Issue) { releases++ }}
	m := NewModel(cloneIssuesForAsync(issues), nil, "")
	t.Cleanup(m.Stop)
	m.Update(SnapshotReadyMsg{Snapshot: snapshot})
	msg := m.preparePhase2Cmd()().(Phase2ReadyMsg)
	if msg.prepared.DataHash != snapshot.DataHash || msg.prepared.AuthorityHash != snapshot.AuthorityHash ||
		msg.prepared.LoadWarningCount != 3 || !msg.prepared.StaleWarning {
		t.Fatal("preparation dropped worker metadata assigned after input detachment")
	}
	if msg.prepared.phase2Input != nil || msg.prepared.pooledIssues != snapshot.pooledIssues {
		t.Fatal("Phase2 retained an input history or changed parser ownership")
	}
	m.Update(msg)
	m.Stop()
	snapshot.releasePooledIssues()
	if releases != 1 {
		t.Fatalf("shared source/prepared lease released %d times, want exactly once", releases)
	}
}

func TestPreparedPhase2RejectsReplacedSourceAndShutdown(t *testing.T) {
	m := newRecipePresentationModel(t, nil)
	oldCmd := m.preparePhase2Cmd()
	oldMsg := oldCmd()
	changed := recipePresentationIssues()
	changed[0].Title = "NEW_SOURCE_TITLE"
	// Reuse the Stats pointer deliberately: source identity must still reject
	// completion for the previous snapshot, even when analysis is cached.
	next := NewSnapshotBuilder(changed).WithAnalysis(m.analysis).Build()
	m.Update(SnapshotReadyMsg{Snapshot: next, SnapshotVer: 1})
	before := m.snapshot
	m.Update(oldMsg)
	if m.snapshot != before || m.issueMap["view-1"].Title != "NEW_SOURCE_TITLE" {
		t.Fatal("old Phase2 completion installed stale source data")
	}
	pending := m.preparePhase2Cmd()
	m.Stop()
	if msg := pending(); msg != nil {
		t.Fatalf("shutdown preparation returned an installable result: %T", msg)
	}
}

func TestPreparedPhase2CapturesMutableIssueAndTreeInputs(t *testing.T) {
	issues, err := testutil.PerformanceIssues("realistic", 128, 20260904)
	if err != nil {
		t.Fatal(err)
	}
	m := NewModel(cloneIssuesForAsync(issues), nil, "")
	t.Cleanup(m.Stop)
	snapshot := NewSnapshotBuilder(cloneIssuesForAsync(issues)).Build()
	m.Update(SnapshotReadyMsg{Snapshot: snapshot})
	cmd := m.preparePhase2Cmd()
	want := snapshot.Issues[0].Description
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	for i := 0; i < 100; i++ {
		snapshot.Issues[0].Description = fmt.Sprintf("mutation %d", i)
		if len(snapshot.ListItems) > 0 {
			snapshot.ListItems[0].Issue.Labels[0] = fmt.Sprintf("changed-%d", i)
		}
		for _, node := range snapshot.TreeNodeMap {
			node.Expanded = !node.Expanded
		}
	}
	msg, ok := (<-result).(Phase2ReadyMsg)
	if !ok || msg.prepared == nil || msg.prepared.Issues[0].Description != want {
		t.Fatal("asynchronous preparation read mutable live issue data")
	}
}

func TestDataSnapshot_Empty(t *testing.T) {
	var s *DataSnapshot
	if !s.IsEmpty() {
		t.Error("nil snapshot should be empty")
	}

	s = &DataSnapshot{}
	if !s.IsEmpty() {
		t.Error("snapshot with no issues should be empty")
	}

	s = &DataSnapshot{Issues: []model.Issue{{ID: "test-1"}}}
	if s.IsEmpty() {
		t.Error("snapshot with issues should not be empty")
	}
}

func TestFreshnessThresholds_FromEnv(t *testing.T) {
	t.Setenv("BV_FRESHNESS_WARN_S", "15")
	t.Setenv("BV_FRESHNESS_STALE_S", "90")

	if got := freshnessWarnThreshold(); got != 15*time.Second {
		t.Errorf("freshnessWarnThreshold()=%v, want %v", got, 15*time.Second)
	}
	if got := freshnessStaleThreshold(); got != 90*time.Second {
		t.Errorf("freshnessStaleThreshold()=%v, want %v", got, 90*time.Second)
	}

	t.Setenv("BV_FRESHNESS_WARN_S", "-1")
	t.Setenv("BV_FRESHNESS_STALE_S", "nope")

	if got := freshnessWarnThreshold(); got != 30*time.Second {
		t.Errorf("freshnessWarnThreshold() invalid env=%v, want %v", got, 30*time.Second)
	}
	if got := freshnessStaleThreshold(); got != 2*time.Minute {
		t.Errorf("freshnessStaleThreshold() invalid env=%v, want %v", got, 2*time.Minute)
	}
}

func TestDataSnapshot_GetIssue(t *testing.T) {
	issue := model.Issue{ID: "test-1", Title: "Test Issue"}
	s := &DataSnapshot{
		Issues:   []model.Issue{issue},
		IssueMap: map[string]*model.Issue{"test-1": &issue},
	}

	got := s.GetIssue("test-1")
	if got == nil {
		t.Fatal("GetIssue returned nil for existing issue")
	}
	if got.Title != "Test Issue" {
		t.Errorf("GetIssue returned wrong issue: got %q, want %q", got.Title, "Test Issue")
	}

	got = s.GetIssue("nonexistent")
	if got != nil {
		t.Error("GetIssue should return nil for nonexistent issue")
	}

	// Test nil snapshot
	var nilS *DataSnapshot
	if nilS.GetIssue("test-1") != nil {
		t.Error("GetIssue on nil snapshot should return nil")
	}
}

func TestDataSnapshot_Age(t *testing.T) {
	now := time.Now()
	s := &DataSnapshot{CreatedAt: now.Add(-5 * time.Second)}

	age := s.Age()
	if age < 4*time.Second || age > 6*time.Second {
		t.Errorf("Age should be ~5s, got %v", age)
	}

	var nilS *DataSnapshot
	if nilS.Age() != 0 {
		t.Error("Age on nil snapshot should return 0")
	}
}

func TestSnapshotBuilder_Simple(t *testing.T) {
	issues := []model.Issue{
		{ID: "test-1", Title: "Issue 1", Status: model.StatusOpen, Priority: 1},
		{ID: "test-2", Title: "Issue 2", Status: model.StatusClosed, Priority: 2},
	}

	builder := NewSnapshotBuilder(issues)
	snapshot := builder.Build()

	if snapshot == nil {
		t.Fatal("Build returned nil snapshot")
	}

	if len(snapshot.Issues) != 2 {
		t.Errorf("Expected 2 issues, got %d", len(snapshot.Issues))
	}

	if snapshot.CountOpen != 1 {
		t.Errorf("Expected 1 open issue, got %d", snapshot.CountOpen)
	}

	if snapshot.CountClosed != 1 {
		t.Errorf("Expected 1 closed issue, got %d", snapshot.CountClosed)
	}

	if snapshot.CountReady != 1 {
		t.Errorf("Expected 1 ready issue, got %d", snapshot.CountReady)
	}

	if snapshot.IssueMap == nil {
		t.Error("IssueMap should not be nil")
	}

	if snapshot.GetIssue("test-1") == nil {
		t.Error("test-1 should be in IssueMap")
	}

	if snapshot.Analysis == nil {
		t.Error("Analysis should not be nil")
	}
	if snapshot.GetInsights().Stats != snapshot.Analysis {
		t.Error("Insights.Stats should reference Analysis")
	}

	if snapshot.CreatedAt.IsZero() {
		t.Error("CreatedAt should be set")
	}
}

func TestSnapshotBuilder_WithDependencies(t *testing.T) {
	issues := []model.Issue{
		{
			ID:     "test-1",
			Title:  "Blocker",
			Status: model.StatusOpen,
		},
		{
			ID:     "test-2",
			Title:  "Blocked",
			Status: model.StatusOpen,
			Dependencies: []*model.Dependency{
				{DependsOnID: "test-1", Type: model.DepBlocks},
			},
		},
		{
			ID:     "test-3",
			Title:  "Ready",
			Status: model.StatusOpen,
		},
	}

	builder := NewSnapshotBuilder(issues)
	snapshot := builder.Build()

	// test-1 and test-3 are ready (no blockers)
	// test-2 is blocked by test-1
	if snapshot.CountOpen != 3 {
		t.Errorf("Expected 3 open issues, got %d", snapshot.CountOpen)
	}

	// Only test-1 and test-3 should be counted as ready
	if snapshot.CountReady != 2 {
		t.Errorf("Expected 2 ready issues (test-1, test-3), got %d", snapshot.CountReady)
	}
}

func TestSnapshotBuilder_ReadyUsesExecutableStatusesAndDeferral(t *testing.T) {
	deferUntil := time.Now().Add(time.Hour)
	issues := []model.Issue{
		{ID: "ready", Title: "Ready", Status: model.StatusOpen},
		{ID: "active", Title: "Active", Status: model.StatusInProgress},
		{ID: "scheduled", Title: "Scheduled", Status: model.StatusOpen, DeferUntil: &deferUntil},
		{ID: "draft", Title: "Draft", Status: model.StatusDraft},
		{ID: "deferred", Title: "Deferred", Status: model.StatusDeferred},
		{ID: "blocked", Title: "Blocked", Status: model.StatusBlocked},
		{ID: "pinned", Title: "Pinned", Status: model.StatusPinned},
		{ID: "hooked", Title: "Hooked", Status: model.StatusHooked},
		{ID: "review", Title: "Review", Status: model.StatusReview},
	}

	snapshot := NewSnapshotBuilder(issues).Build()
	if snapshot.CountReady != 2 {
		t.Fatalf("CountReady = %d, want the executable open and in-progress issues", snapshot.CountReady)
	}
	if snapshot.CountBlocked != 1 {
		t.Fatalf("CountBlocked = %d, want 1", snapshot.CountBlocked)
	}

	m := Model{currentFilter: "ready", issueMap: snapshot.IssueMap, analyzer: snapshot.Analyzer}
	now := time.Now()
	for _, id := range []string{"ready", "active"} {
		if !m.matchesCurrentFilter(*snapshot.IssueMap[id], now) {
			t.Errorf("ready filter rejected executable issue %q", id)
		}
	}
	for _, id := range []string{"scheduled", "draft", "deferred", "blocked", "pinned", "hooked", "review"} {
		if m.matchesCurrentFilter(*snapshot.IssueMap[id], now) {
			t.Errorf("ready filter accepted non-executable issue %q", id)
		}
	}
}

func TestReadinessViews_PreserveDependencyAuthorityAcrossReload(t *testing.T) {
	deferUntil := time.Now().Add(time.Hour)
	issues := []model.Issue{
		{ID: "external-open", Status: model.StatusOpen, SourceRepo: "ops"},
		{ID: "external-closed", Status: model.StatusClosed, SourceRepo: "ops"},
		{ID: "parent-blocked", Status: model.StatusOpen, SourceRepo: "api", Dependencies: []*model.Dependency{{DependsOnID: "external-open", Type: model.DepBlocks}}},
		{ID: "child-blocked", Status: model.StatusOpen, SourceRepo: "api", Labels: []string{"child"}, Dependencies: []*model.Dependency{{DependsOnID: "parent-blocked", Type: model.DepParentChild}}},
		{ID: "parent-ready", Status: model.StatusOpen, SourceRepo: "api", Dependencies: []*model.Dependency{{DependsOnID: "external-closed", Type: model.DepBlocks}}},
		{ID: "child-ready", Status: model.StatusOpen, SourceRepo: "api", Labels: []string{"child"}, Dependencies: []*model.Dependency{{DependsOnID: "parent-ready", Type: model.DepParentChild}}},
		{ID: "child-missing-parent", Status: model.StatusOpen, SourceRepo: "api", Labels: []string{"child"}, Dependencies: []*model.Dependency{{DependsOnID: "absent-parent", Type: model.DepParentChild}}},
		{ID: "child-missing-blocker", Status: model.StatusOpen, SourceRepo: "api", Labels: []string{"child"}, Dependencies: []*model.Dependency{{DependsOnID: "absent-blocker", Type: model.DepBlocks}}},
		{ID: "child-scheduled", Status: model.StatusOpen, SourceRepo: "api", Labels: []string{"child"}, DeferUntil: &deferUntil},
		{ID: "child-draft", Status: model.StatusDraft, SourceRepo: "api", Labels: []string{"child"}},
		{ID: "active", Status: model.StatusInProgress, SourceRepo: "api"},
	}
	assertIDs := func(t *testing.T, got []model.Issue, want ...string) {
		t.Helper()
		gotIDs := make(map[string]bool, len(got))
		for _, issue := range got {
			gotIDs[issue.ID] = true
		}
		wantIDs := make(map[string]bool, len(want))
		for _, id := range want {
			wantIDs[id] = true
		}
		if !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Errorf("visible IDs = %v, want %v", gotIDs, wantIDs)
		}
	}
	actionable := true
	r := &recipe.Recipe{Name: "children", Filters: recipe.FilterConfig{Tags: []string{"child"}, Actionable: &actionable}}
	for _, view := range []string{"ready", "recipe"} {
		t.Run(view, func(t *testing.T) {
			m := NewModel(copyIssues(issues), nil, "")
			m.workspaceMode = true
			m.activeRepos = map[string]bool{"api": true}
			if m.countReady != 4 {
				t.Errorf("startup ready count = %d, want 4", m.countReady)
			}
			if view == "recipe" {
				m.activeRecipe = r
				m.applyRecipe(r)
				assertIDs(t, m.FilteredIssues(), "child-ready")
				assertIDs(t, m.filteredIssuesForActiveView(), "child-ready")
			} else {
				m.SetFilter("ready")
				assertIDs(t, m.FilteredIssues(), "parent-ready", "child-ready", "active")
			}

			builder := NewSnapshotBuilder(copyIssues(issues))
			if view == "recipe" {
				builder.WithRecipe(r)
			}
			snapshot := builder.Build()
			if snapshot.CountReady != 4 {
				t.Errorf("snapshot ready count = %d, want 4", snapshot.CountReady)
			}
			updated, _ := m.Update(SnapshotReadyMsg{Snapshot: snapshot})
			m = updated.(*Model)
			if view == "recipe" {
				assertIDs(t, m.FilteredIssues(), "child-ready")
			} else {
				assertIDs(t, m.FilteredIssues(), "parent-ready", "child-ready", "active")
			}

			// A closed blocker now permits one family, while a missing source
			// record makes the previously ready family's authority incomplete.
			var reloaded []model.Issue
			for _, issue := range copyIssues(issues) {
				if issue.ID == "external-closed" {
					continue
				}
				if issue.ID == "external-open" {
					issue.Status = model.StatusClosed
				}
				reloaded = append(reloaded, issue)
			}
			builder = NewSnapshotBuilder(reloaded)
			if view == "recipe" {
				builder.WithRecipe(r)
			}
			updated, _ = m.Update(SnapshotReadyMsg{Snapshot: builder.Build()})
			m = updated.(*Model)
			if m.countReady != 3 {
				t.Errorf("reloaded ready count = %d, want 3", m.countReady)
			}
			if view == "recipe" {
				assertIDs(t, m.FilteredIssues(), "child-blocked")
				assertIDs(t, m.filteredIssuesForActiveView(), "child-blocked")
			} else {
				assertIDs(t, m.FilteredIssues(), "parent-blocked", "child-blocked", "active")
			}
		})
	}
}

func TestSnapshotBuilder_TombstoneCounts(t *testing.T) {
	issues := []model.Issue{
		{ID: "open-1", Title: "Open", Status: model.StatusOpen},
		{ID: "closed-1", Title: "Closed", Status: model.StatusClosed},
		{ID: "tomb-1", Title: "Removed", Status: model.StatusTombstone},
		{
			ID:     "open-2",
			Title:  "Depends on tombstone",
			Status: model.StatusOpen,
			Dependencies: []*model.Dependency{
				{DependsOnID: "tomb-1", Type: model.DepBlocks},
			},
		},
		{
			ID:     "open-3",
			Title:  "Depends on open",
			Status: model.StatusOpen,
			Dependencies: []*model.Dependency{
				{DependsOnID: "open-1", Type: model.DepBlocks},
			},
		},
	}

	snapshot := NewSnapshotBuilder(issues).Build()
	if snapshot == nil {
		t.Fatal("Build returned nil snapshot")
	}

	if snapshot.CountOpen != 3 {
		t.Errorf("Expected 3 open issues (tombstone excluded), got %d", snapshot.CountOpen)
	}
	if snapshot.CountClosed != 1 {
		t.Errorf("Expected one visible closed issue, got %d", snapshot.CountClosed)
	}
	if len(snapshot.Issues) != 4 || snapshot.IssueMap["tomb-1"] != nil {
		t.Errorf("snapshot resurrected a deleted record: %v", snapshot.Issues)
	}
	if snapshot.CountReady != 2 {
		t.Errorf("Expected 2 ready issues (open-1, open-2), got %d", snapshot.CountReady)
	}
}

func TestDatasetTierForIssueCount_Boundaries(t *testing.T) {
	tests := []struct {
		count int
		want  datasetTier
	}{
		{0, datasetTierUnknown},
		{1, datasetTierSmall},
		{999, datasetTierSmall},
		{1000, datasetTierMedium},
		{4999, datasetTierMedium},
		{5000, datasetTierLarge},
		{19999, datasetTierLarge},
		{20000, datasetTierHuge},
	}

	for _, tc := range tests {
		if got := datasetTierForIssueCount(tc.count); got != tc.want {
			t.Errorf("datasetTierForIssueCount(%d)=%v, want %v", tc.count, got, tc.want)
		}
	}
}

func TestSnapshotBuilder_WithBuildConfig_PreparesInstallSurfacesForLargeTier(t *testing.T) {
	issues := []model.Issue{
		{ID: "test-1", Title: "Issue 1", Status: model.StatusOpen, Priority: 1},
		{ID: "test-2", Title: "Issue 2", Status: model.StatusClosed, Priority: 2},
	}

	snapshot := NewSnapshotBuilder(issues).
		WithBuildConfig(snapshotBuildConfigForTier(datasetTierLarge)).
		Build()
	if snapshot == nil {
		t.Fatal("Build returned nil snapshot")
	}
	if snapshot.Analysis == nil || snapshot.Analyzer == nil {
		t.Fatal("expected analysis/analyzer to be populated")
	}
	if len(snapshot.ListItems) != 2 {
		t.Fatalf("expected 2 list items, got %d", len(snapshot.ListItems))
	}
	if snapshot.TriageScores != nil || snapshot.TriageReasons != nil || snapshot.UnblocksMap != nil {
		t.Fatalf("expected triage precompute to be skipped")
	}
	if snapshot.TreeRoots != nil || snapshot.TreeNodeMap != nil {
		t.Fatalf("expected tree precompute to be skipped")
	}
	if snapshot.BoardState == nil || len(snapshot.BoardState.ByStatus[0])+len(snapshot.BoardState.ByStatus[3]) != 2 {
		t.Fatalf("large-tier snapshot did not prepare the board's open/closed rows")
	}
	if snapshot.GetGraphLayout() == nil || len(snapshot.GetGraphLayout().SortedIDs) != 2 {
		t.Fatalf("large-tier snapshot did not prepare both graph nodes")
	}
	if snapshot.GetInsights().Stats != snapshot.Analysis {
		t.Fatalf("expected Insights.Stats to reference Analysis")
	}
}

func TestSnapshotBuilder_WithAnalysis_PopulatesGraphScores(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "A", Title: "A", Status: model.StatusOpen, CreatedAt: now},
		{
			ID:     "B",
			Title:  "B",
			Status: model.StatusOpen,
			Dependencies: []*model.Dependency{
				{DependsOnID: "A", Type: model.DepBlocks},
			},
			CreatedAt: now.Add(-time.Hour),
		},
		{
			ID:     "C",
			Title:  "C",
			Status: model.StatusOpen,
			Dependencies: []*model.Dependency{
				{DependsOnID: "B", Type: model.DepBlocks},
			},
			CreatedAt: now.Add(-2 * time.Hour),
		},
	}

	analyzer := analysis.NewAnalyzer(copyIssues(issues))
	cfg := analysis.ConfigForSize(len(issues), 2)
	cfg.ComputePageRank = true
	cfg.ComputeCriticalPath = true
	cfg.ComputeBetweenness = false
	cfg.ComputeEigenvector = false
	cfg.ComputeHITS = false
	cfg.ComputeCycles = false
	statsValue := analyzer.AnalyzeWithConfig(cfg)

	snapshot := NewSnapshotBuilder(copyIssues(issues)).
		WithAnalysis(&statsValue).
		Build()
	if snapshot == nil {
		t.Fatal("Build returned nil snapshot")
	}
	if snapshot.Analysis == nil {
		t.Fatal("expected Analysis to be populated")
	}

	seenNonZero := false
	for _, item := range snapshot.ListItems {
		want := snapshot.Analysis.GetPageRankScore(item.Issue.ID)
		if want > 0 {
			seenNonZero = true
		}
		if item.GraphScore != want {
			t.Fatalf("GraphScore for %s=%v, want %v", item.Issue.ID, item.GraphScore, want)
		}
		if item.Impact != snapshot.Analysis.GetCriticalPathScore(item.Issue.ID) {
			t.Fatalf("Impact for %s=%v, want %v", item.Issue.ID, item.Impact, snapshot.Analysis.GetCriticalPathScore(item.Issue.ID))
		}
	}
	if !seenNonZero {
		t.Fatal("expected non-zero PageRank scores when Analysis is precomputed")
	}
}

func TestSnapshotBuilder_GraphLayout(t *testing.T) {
	issues := []model.Issue{
		{
			ID:     "A",
			Title:  "Depends on B",
			Status: model.StatusOpen,
			Dependencies: []*model.Dependency{
				{DependsOnID: "B", Type: model.DepBlocks},
			},
		},
		{ID: "B", Title: "Root", Status: model.StatusOpen},
	}

	snapshot := NewSnapshotBuilder(issues).Build()
	layout := snapshot.GetGraphLayout()
	if layout == nil {
		t.Fatal("expected GraphLayout to be computed")
	}

	if got := layout.Blockers["A"]; len(got) != 1 || got[0] != "B" {
		t.Fatalf("unexpected blockers for A: %#v", got)
	}
	if got := layout.Dependents["B"]; len(got) != 1 || got[0] != "A" {
		t.Fatalf("unexpected dependents for B: %#v", got)
	}

	if len(layout.SortedIDs) != len(issues) {
		t.Fatalf("expected %d sorted IDs, got %d", len(issues), len(layout.SortedIDs))
	}
}

func TestSnapshotBuilder_BoardState(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "open-1", Status: model.StatusOpen, Priority: 1, CreatedAt: now},
		{ID: "prog-1", Status: model.StatusInProgress, Priority: 2, CreatedAt: now},
		{ID: "blocked-1", Status: model.StatusBlocked, Priority: 3, CreatedAt: now},
		{ID: "closed-1", Status: model.StatusClosed, Priority: 4, CreatedAt: now},
	}

	snapshot := NewSnapshotBuilder(issues).Build()
	if snapshot.BoardState == nil {
		t.Fatal("expected BoardState to be computed")
	}

	cols := snapshot.BoardState.ByStatus
	if got := len(cols[ColOpen]); got != 1 {
		t.Fatalf("expected 1 open issue, got %d", got)
	}
	if got := len(cols[ColInProgress]); got != 1 {
		t.Fatalf("expected 1 in-progress issue, got %d", got)
	}
	if got := len(cols[ColBlocked]); got != 1 {
		t.Fatalf("expected 1 blocked issue, got %d", got)
	}
	if got := len(cols[ColClosed]); got != 1 {
		t.Fatalf("expected 1 closed issue, got %d", got)
	}
}

func TestSnapshotBuilder_TreeNodes(t *testing.T) {
	issues := []model.Issue{
		{ID: "epic", Title: "Epic", Status: model.StatusOpen, IssueType: model.TypeEpic},
		{
			ID:        "feature",
			Title:     "Feature",
			Status:    model.StatusOpen,
			IssueType: model.TypeFeature,
			Dependencies: []*model.Dependency{
				{DependsOnID: "epic", Type: model.DepParentChild},
			},
		},
		{
			ID:        "task",
			Title:     "Task",
			Status:    model.StatusOpen,
			IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{DependsOnID: "feature", Type: model.DepParentChild},
			},
		},
	}

	snapshot := NewSnapshotBuilder(issues).Build()
	if snapshot == nil {
		t.Fatal("Build returned nil snapshot")
	}
	if len(snapshot.TreeRoots) != 1 {
		t.Fatalf("expected 1 tree root, got %d", len(snapshot.TreeRoots))
	}
	if snapshot.TreeNodeMap == nil {
		t.Fatal("expected TreeNodeMap to be populated")
	}

	root := snapshot.TreeRoots[0]
	if root == nil || root.Issue == nil || root.Issue.ID != "epic" {
		t.Fatalf("expected epic root, got %#v", root)
	}
	if len(root.Children) != 1 || root.Children[0].Issue.ID != "feature" {
		t.Fatalf("expected epic -> feature, got %#v", root.Children)
	}
	if len(root.Children[0].Children) != 1 || root.Children[0].Children[0].Issue.ID != "task" {
		t.Fatalf("expected feature -> task, got %#v", root.Children[0].Children)
	}
	if snapshot.TreeNodeMap["task"] == nil {
		t.Fatal("expected TreeNodeMap to contain task")
	}
}

func TestSnapshotBuilder_ListItems(t *testing.T) {
	issues := []model.Issue{
		{ID: "test-1", Title: "Issue 1", Status: model.StatusOpen, Priority: 1},
	}

	builder := NewSnapshotBuilder(issues)
	snapshot := builder.Build()

	if len(snapshot.ListItems) != 1 {
		t.Fatalf("Expected 1 list item, got %d", len(snapshot.ListItems))
	}

	item := snapshot.ListItems[0]
	if item.Issue.ID != "test-1" {
		t.Errorf("List item has wrong ID: got %q, want %q", item.Issue.ID, "test-1")
	}
}

func TestSnapshotBuilder_WithRecipe_FiltersListItems(t *testing.T) {
	issues := []model.Issue{
		{ID: "open-1", Status: model.StatusOpen, Priority: 2},
		{ID: "closed-1", Status: model.StatusClosed, Priority: 1},
	}

	r := &recipe.Recipe{
		Name: "open-only",
		Filters: recipe.FilterConfig{
			Status: []string{"open"},
		},
	}

	snapshot := NewSnapshotBuilder(issues).WithRecipe(r).Build()
	if snapshot == nil {
		t.Fatal("Build returned nil snapshot")
	}
	if len(snapshot.ListItems) != 1 {
		t.Fatalf("Expected 1 list item, got %d", len(snapshot.ListItems))
	}
	if got := snapshot.ListItems[0].Issue.ID; got != "open-1" {
		t.Fatalf("Expected open-1, got %s", got)
	}
}

func TestSnapshotBuilder_IncrementalListClearsEphemeralFields(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "A", Title: "A", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now},
		{ID: "B", Title: "B", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(-time.Hour)},
	}

	prev := NewSnapshotBuilder(copyIssues(issues)).Build()
	if len(prev.ListItems) == 0 {
		t.Fatal("expected previous list items")
	}

	prev.ListItems[0].SearchScoreSet = true
	prev.ListItems[0].SearchScore = 0.9
	prev.ListItems[0].SearchComponents = map[string]float64{"signal": 1}
	prev.ListItems[0].DiffStatus = DiffStatusModified
	prev.ListItems[0].TriageScore = 0.5
	prev.ListItems[0].TriageReason = "reason"
	prev.ListItems[0].TriageReasons = []string{"reason"}
	prev.ListItems[0].IsQuickWin = true
	prev.ListItems[0].IsBlocker = true
	prev.ListItems[0].UnblocksCount = 2

	diffValue := analysis.ComputeIssueDiff(prev.Issues, issues)
	cfg := snapshotBuildConfigDefault()
	cfg.PrecomputeTriage = false

	next := NewSnapshotBuilder(copyIssues(issues)).
		WithBuildConfig(cfg).
		WithPreviousSnapshot(prev, &diffValue).
		Build()

	if !next.IncrementalListUsed {
		t.Fatal("expected incremental list path")
	}

	for _, item := range next.ListItems {
		if item.SearchScoreSet || item.SearchComponents != nil {
			t.Fatalf("expected search fields cleared, got %#v", item)
		}
		if item.DiffStatus != DiffStatusNone {
			t.Fatalf("expected DiffStatusNone, got %v", item.DiffStatus)
		}
		if item.TriageScore != 0 || item.TriageReason != "" || len(item.TriageReasons) != 0 {
			t.Fatalf("expected triage fields cleared, got %#v", item)
		}
		if item.IsQuickWin || item.IsBlocker || item.UnblocksCount != 0 {
			t.Fatalf("expected triage flags cleared, got %#v", item)
		}
	}
}

func TestSnapshotBuilder_IncrementalListMatchesFull(t *testing.T) {
	now := time.Now()
	issues := make([]model.Issue, 0, 10)
	for i := 0; i < 10; i++ {
		issues = append(issues, model.Issue{
			ID:        fmt.Sprintf("T-%02d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Status:    model.StatusOpen,
			Priority:  i,
			IssueType: model.TypeTask,
			CreatedAt: now.Add(-time.Duration(i) * time.Hour),
		})
	}

	prev := NewSnapshotBuilder(copyIssues(issues)).Build()
	updated := copyIssues(issues)
	updated[0].Title = "Issue 0 updated"

	diffValue := analysis.ComputeIssueDiff(prev.Issues, updated)
	cfg := snapshotBuildConfigDefault()
	cfg.PrecomputeTriage = false

	incremental := NewSnapshotBuilder(copyIssues(updated)).
		WithBuildConfig(cfg).
		WithPreviousSnapshot(prev, &diffValue).
		Build()
	full := NewSnapshotBuilder(copyIssues(updated)).
		WithBuildConfig(cfg).
		Build()

	if incremental.IssueDiff == nil {
		t.Fatal("expected IssueDiff to be set")
	}
	if got := incremental.IssueDiffStats.Total; got != len(updated) {
		t.Fatalf("IssueDiffStats.Total=%d, want %d", got, len(updated))
	}
	if got := incremental.IssueDiffStats.Changed; got != 1 {
		t.Fatalf("IssueDiffStats.Changed=%d, want 1", got)
	}

	if !reflect.DeepEqual(incremental.ListItems, full.ListItems) {
		if len(incremental.ListItems) != len(full.ListItems) {
			t.Fatalf("incremental list items differ from full rebuild: len=%d want %d", len(incremental.ListItems), len(full.ListItems))
		}
		for i := range incremental.ListItems {
			if !reflect.DeepEqual(incremental.ListItems[i], full.ListItems[i]) {
				t.Fatalf("incremental list items differ from full rebuild at index %d: incremental=%#v full=%#v", i, incremental.ListItems[i], full.ListItems[i])
			}
		}
		t.Fatalf("incremental list items differ from full rebuild")
	}
}

func TestBuildListItemsPreservesExactSourceAndMetrics(t *testing.T) {
	issues := []model.Issue{
		{ID: "API-A", Title: "First", Status: model.StatusOpen, SourceRepo: " Web- ", Labels: []string{"second", "first"},
			Comments:     []*model.Comment{{ID: "2", Text: "second"}, {ID: "1", Text: "first"}},
			Dependencies: []*model.Dependency{{DependsOnID: "missing", Type: model.DepBlocks}, nil}},
		{ID: "OPS-B", Title: "Second", Status: model.StatusClosed},
		{ID: "plain", Title: "No repository"},
	}
	before := copyIssues(issues)
	stats := analysis.NewGraphStatsForTest(
		map[string]float64{"API-A": 0.125, "OPS-B": 0.25}, nil, nil, nil, nil,
		map[string]float64{"API-A": 3, "OPS-B": 4}, nil, nil, nil, 0, nil,
	)
	for _, tc := range []struct {
		name  string
		stats *analysis.GraphStats
	}{
		{"without-stats", nil},
		{"with-stats", stats},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := []IssueItem{
				{Issue: issues[0], RepoPrefix: "web"},
				{Issue: issues[1], RepoPrefix: "ops"},
				{Issue: issues[2]},
			}
			if tc.stats != nil {
				want[0].GraphScore, want[0].Impact = 0.125, 3
				want[1].GraphScore, want[1].Impact = 0.25, 4
			}
			got := buildListItems(issues, tc.stats)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("list rows differ from exact expected state:\ngot=%#v\nwant=%#v", got, want)
			}
			got[0].Issue.Title = "Presentation copy"
			if !reflect.DeepEqual(issues, before) {
				t.Fatal("list build or row assignment mutated source issues")
			}
			if empty := buildListItems(nil, tc.stats); empty == nil || len(empty) != 0 {
				t.Fatalf("empty input must retain an empty non-nil row slice, got %#v", empty)
			}
		})
	}
}

func TestBuildListItemsIncrementalPreservesExactCurrentRows(t *testing.T) {
	issues := []model.Issue{
		{ID: "api-A", Title: "Unchanged", Status: model.StatusOpen, SourceRepo: "api", Labels: []string{"first", "second"},
			Comments:     []*model.Comment{{ID: "1", Text: "first"}, {ID: "2", Text: "second"}},
			Dependencies: []*model.Dependency{{DependsOnID: "web-B", Type: model.DepRelated}, {DependsOnID: "missing", Type: model.DepRelated}}},
		{ID: "web-B", Title: "Before", Status: model.StatusOpen, SourceRepo: "web"},
	}
	previous := &DataSnapshot{
		ListItems: []IssueItem{
			{Issue: issues[0], GraphScore: 0.125, Impact: 3, RepoPrefix: "api"},
			{Issue: issues[1], GraphScore: 0.25, Impact: 4, RepoPrefix: "web"},
		},
		listIndexByID: map[string]int{"api-A": 0, "web-B": 1},
	}
	for i := range previous.ListItems {
		item := &previous.ListItems[i]
		item.DiffStatus = DiffStatusModified
		item.SearchScore, item.SearchTextScore, item.SearchScoreSet = 0.9, 0.8, true
		item.SearchComponents = map[string]float64{"text": 0.8}
		item.TriageScore, item.TriageReason = 0.7, "previous reason"
		item.TriageReasons = []string{"previous reason"}
		item.IsQuickWin, item.IsBlocker, item.UnblocksCount = true, true, 2
	}
	before := deepCopyListItems(previous.ListItems)
	current := []model.Issue{issues[0].Clone(), issues[1].Clone()}
	current[0].Labels[0], current[0].Labels[1] = current[0].Labels[1], current[0].Labels[0]
	current[0].Comments[0], current[0].Comments[1] = current[0].Comments[1], current[0].Comments[0]
	current[0].Dependencies[0], current[0].Dependencies[1] = current[0].Dependencies[1], current[0].Dependencies[0]
	current[1].Title, current[1].SourceRepo = "After", "ops"
	diff := analysis.ComputeIssueDiff(issues, current)
	if !reflect.DeepEqual(diff.Unchanged, []string{"api-A"}) || !reflect.DeepEqual(diff.Modified, []string{"web-B"}) {
		t.Fatalf("fixture must exercise unchanged collection order and one modified row: %+v", diff)
	}
	stats := analysis.NewGraphStatsForTest(
		map[string]float64{"api-A": 0.5, "web-B": 0.75}, nil, nil, nil, nil,
		map[string]float64{"api-A": 7, "web-B": 8}, nil, nil, nil, 0, nil,
	)
	got := buildListItemsIncremental(current, stats, previous, &diff)
	// Unchanged rows retain their previous metrics; the modified row rebuilds
	// from current stats. Every row uses current source data and zero transient
	// presentation state, including scores that are not visible while inactive.
	want := []IssueItem{
		{Issue: current[0], GraphScore: 0.125, Impact: 3, RepoPrefix: "api"},
		{Issue: current[1], GraphScore: 0.75, Impact: 8, RepoPrefix: "ops"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("incremental rows differ from exact expected state:\ngot=%#v\nwant=%#v", got, want)
	}
	if !reflect.DeepEqual(previous.ListItems, before) {
		t.Fatal("incremental build mutated previous rows")
	}
	got[0].GraphScore = 99
	if !reflect.DeepEqual(previous.ListItems, before) {
		t.Fatal("incremental rows share the previous backing array")
	}
}

func TestSnapshotBuilder_IncrementalListFallsBackForTopologyChanges(t *testing.T) {
	base := make([]model.Issue, 10)
	for i := range base {
		base[i] = model.Issue{
			ID:        fmt.Sprintf("T-%02d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Status:    model.StatusOpen,
			Priority:  i,
			IssueType: model.TypeTask,
		}
	}
	cfg := snapshotBuildConfigDefault()
	cfg.PrecomputeTriage = false
	prev := NewSnapshotBuilder(copyIssues(base)).WithBuildConfig(cfg).Build()

	tests := []struct {
		name   string
		mutate func([]model.Issue) []model.Issue
	}{
		{
			name: "addition",
			mutate: func(issues []model.Issue) []model.Issue {
				return append(issues, model.Issue{ID: "T-10", Title: "Added", Status: model.StatusOpen, Priority: 10, IssueType: model.TypeTask})
			},
		},
		{
			name: "removal",
			mutate: func(issues []model.Issue) []model.Issue {
				return issues[:len(issues)-1]
			},
		},
		{
			name: "dependency change",
			mutate: func(issues []model.Issue) []model.Issue {
				issues[1].Dependencies = []*model.Dependency{{DependsOnID: issues[0].ID, Type: model.DepBlocks}}
				return issues
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			changed := tc.mutate(copyIssues(base))
			diff := analysis.ComputeIssueDiff(prev.Issues, changed)
			incremental := NewSnapshotBuilder(copyIssues(changed)).
				WithBuildConfig(cfg).
				WithPreviousSnapshot(prev, &diff).
				Build()
			full := NewSnapshotBuilder(copyIssues(changed)).WithBuildConfig(cfg).Build()

			if incremental.IncrementalListUsed {
				t.Fatal("expected full list rebuild")
			}
			if !reflect.DeepEqual(incremental.ListItems, full.ListItems) {
				t.Fatal("fallback list differs from full rebuild")
			}
		})
	}
}

func TestSnapshotBuilder_IncrementalListFallsBackForRecipeMembershipChange(t *testing.T) {
	issues := make([]model.Issue, 10)
	for i := range issues {
		status := model.StatusOpen
		if i == len(issues)-1 {
			status = model.StatusClosed
		}
		issues[i] = model.Issue{ID: fmt.Sprintf("T-%02d", i), Title: fmt.Sprintf("Issue %d", i), Status: status, Priority: i, IssueType: model.TypeTask}
	}
	r := &recipe.Recipe{Name: "open-only", Filters: recipe.FilterConfig{Status: []string{"open"}}}
	cfg := snapshotBuildConfigDefault()
	cfg.PrecomputeTriage = false
	prev := NewSnapshotBuilder(copyIssues(issues)).WithBuildConfig(cfg).WithRecipe(r).Build()

	changed := copyIssues(issues)
	changed[len(changed)-1].Status = model.StatusOpen
	diff := analysis.ComputeIssueDiff(prev.Issues, changed)
	incremental := NewSnapshotBuilder(copyIssues(changed)).
		WithBuildConfig(cfg).
		WithRecipe(r).
		WithPreviousSnapshot(prev, &diff).
		Build()
	full := NewSnapshotBuilder(copyIssues(changed)).WithBuildConfig(cfg).WithRecipe(r).Build()

	if incremental.IncrementalListUsed {
		t.Fatal("expected recipe membership change to use full list build")
	}
	if !reflect.DeepEqual(incremental.ListItems, full.ListItems) {
		t.Fatal("incremental recipe list differs from full rebuild")
	}
}

func TestSnapshotBuilder_IncrementalListThreshold(t *testing.T) {
	issues := make([]model.Issue, 10)
	for i := range issues {
		issues[i] = model.Issue{
			ID:        fmt.Sprintf("T-%02d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Status:    model.StatusOpen,
			Priority:  i,
			IssueType: model.TypeTask,
		}
	}
	cfg := snapshotBuildConfigDefault()
	cfg.PrecomputeTriage = false
	prev := NewSnapshotBuilder(copyIssues(issues)).WithBuildConfig(cfg).Build()

	for _, tc := range []struct {
		name            string
		changedCount    int
		wantIncremental bool
	}{
		{name: "exactly twenty percent", changedCount: 2, wantIncremental: true},
		{name: "over twenty percent", changedCount: 3, wantIncremental: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := copyIssues(issues)
			for i := 0; i < tc.changedCount; i++ {
				changed[i].Title += " updated"
			}
			diff := analysis.ComputeIssueDiff(prev.Issues, changed)
			got := NewSnapshotBuilder(copyIssues(changed)).
				WithBuildConfig(cfg).
				WithPreviousSnapshot(prev, &diff).
				Build()
			full := NewSnapshotBuilder(copyIssues(changed)).WithBuildConfig(cfg).Build()

			if got.IncrementalListUsed != tc.wantIncremental {
				t.Fatalf("IncrementalListUsed=%v, want %v", got.IncrementalListUsed, tc.wantIncremental)
			}
			if !reflect.DeepEqual(got.ListItems, full.ListItems) {
				t.Fatal("threshold-selected list differs from full rebuild")
			}
		})
	}
}

func TestSnapshotBuilder_IncrementalListFallsBackForRecipeHashChange(t *testing.T) {
	issues := make([]model.Issue, 10)
	for i := range issues {
		issues[i] = model.Issue{ID: fmt.Sprintf("T-%02d", i), Title: fmt.Sprintf("Issue %d", i), Status: model.StatusOpen, Priority: i}
	}
	beforeRecipe := &recipe.Recipe{Name: "same-name", Filters: recipe.FilterConfig{Status: []string{"open"}}}
	afterRecipe := &recipe.Recipe{Name: "same-name", Filters: recipe.FilterConfig{Priority: []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}}}
	prev := NewSnapshotBuilder(copyIssues(issues)).WithRecipe(beforeRecipe).Build()
	changed := copyIssues(issues)
	changed[0].Title += " updated"
	diff := analysis.ComputeIssueDiff(prev.Issues, changed)

	got := NewSnapshotBuilder(changed).
		WithRecipe(afterRecipe).
		WithPreviousSnapshot(prev, &diff).
		Build()
	if got.IncrementalListUsed {
		t.Fatal("expected changed recipe hash to force full list build")
	}
}

func TestSnapshotSwap_IncrementalListInstallsDetachedBuffer(t *testing.T) {
	issues := make([]model.Issue, 6)
	for i := range issues {
		issues[i] = model.Issue{
			ID:        fmt.Sprintf("item-%d", i),
			Title:     fmt.Sprintf("Item %d", i),
			Status:    model.StatusOpen,
			Priority:  i,
			IssueType: model.TypeTask,
		}
	}
	m := NewModel(copyIssues(issues), nil, "")
	first := NewSnapshotBuilder(copyIssues(issues)).Build()
	updated, _ := m.Update(SnapshotReadyMsg{Snapshot: first})
	m = updated.(*Model)

	before := m.list.Items()
	if len(before) == 0 {
		t.Fatal("expected populated list")
	}
	backing := &before[0]

	changed := copyIssues(issues)
	changed[1].Title = "Item 1 updated"
	diff := analysis.ComputeIssueDiff(first.Issues, changed)
	next := NewSnapshotBuilder(copyIssues(changed)).
		WithPreviousSnapshot(first, &diff).
		Build()
	if !next.IncrementalListUsed {
		t.Fatal("expected one of six same-order changes to use incremental list build")
	}

	// Simulate a graph-wide derived-field change on an issue that was not in
	// diff.Modified. The installer must copy the snapshot's complete row state,
	// not only the directly modified title.
	unchangedIndex := next.listIndexByID["item-2"]
	unchanged := next.listModelItems[unchangedIndex].(IssueItem)
	unchanged.TriageScore = 0.987
	unchanged.TriageReason = "derived state changed"
	unchanged.IsQuickWin = true
	unchanged.UnblocksCount = 4
	next.listModelItems[unchangedIndex] = unchanged
	next.ListItems[unchangedIndex] = unchanged

	updated, _ = m.Update(SnapshotReadyMsg{Snapshot: next})
	m = updated.(*Model)

	after := m.list.Items()
	if &after[0] == backing {
		t.Fatal("incremental snapshot reused a list buffer that an asynchronous filter may still be reading")
	}
	if !reflect.DeepEqual(after, next.listModelItems) {
		t.Fatalf("installed list rows differ from snapshot\n got: %#v\nwant: %#v", after, next.listModelItems)
	}
}

func TestSnapshotSwapRefiltersAndRestoresVisibleSelection(t *testing.T) {
	issues := []model.Issue{
		{ID: "one", Title: "Alpha one", Status: model.StatusOpen, IssueType: model.TypeTask},
		{ID: "two", Title: "Alpha two", Status: model.StatusOpen, IssueType: model.TypeTask},
		{ID: "three", Title: "Beta", Status: model.StatusOpen, IssueType: model.TypeTask},
	}
	m := NewModel(copyIssues(issues), nil, "")
	first := NewSnapshotBuilder(copyIssues(issues)).Build()
	first.Analysis = nil
	updated, _ := m.Update(SnapshotReadyMsg{Snapshot: first})
	m = updated.(*Model)

	m.list.SetFilterText("alpha")
	if got := len(m.list.VisibleItems()); got != 2 {
		t.Fatalf("initial visible item count=%d, want 2", got)
	}
	m.list.Select(1)
	if selected := m.list.SelectedItem().(IssueItem).Issue.ID; selected != "two" {
		t.Fatalf("initial selected ID=%q, want two", selected)
	}

	changed := copyIssues(issues)
	changed[0].Title = "Gamma one"
	changed[2].Title = "Alpha three"
	next := NewSnapshotBuilder(changed).Build()
	next.Analysis = nil
	updated, cmd := m.Update(SnapshotReadyMsg{Snapshot: next})
	m = updated.(*Model)
	if cmd == nil {
		t.Fatal("snapshot swap did not return active-filter refresh command")
	}
	if got := len(m.list.VisibleItems()); got != 0 {
		t.Fatalf("visible items before async refilter=%d, want 0", got)
	}

	raw := cmd()
	filterMsg, ok := raw.(snapshotListFilterMsg)
	if batch, isBatch := raw.(tea.BatchMsg); isBatch {
		// The snapshot also schedules history refresh work. Search backward so
		// this unit test executes only the list-refilter command, which is added
		// after the unrelated background commands.
		for i := len(batch) - 1; i >= 0 && !ok; i-- {
			filterMsg, ok = batch[i]().(snapshotListFilterMsg)
		}
	}
	if !ok {
		t.Fatalf("snapshot command returned %T without a list-filter message", raw)
	}
	updated, _ = m.Update(filterMsg)
	m = updated.(*Model)

	visible := m.list.VisibleItems()
	gotIDs := make([]string, len(visible))
	for i, raw := range visible {
		gotIDs[i] = raw.(IssueItem).Issue.ID
	}
	if want := []string{"two", "three"}; !reflect.DeepEqual(gotIDs, want) {
		t.Fatalf("visible IDs=%v, want %v", gotIDs, want)
	}
	if got := m.list.FilterInput.Value(); got != "alpha" {
		t.Fatalf("filter term=%q, want alpha", got)
	}
	if selected := m.list.SelectedItem().(IssueItem).Issue.ID; selected != "two" {
		t.Fatalf("selected ID after refilter=%q, want two", selected)
	}
}

func TestSnapshotListFilterFencePreservesNonFilterBatchCommands(t *testing.T) {
	issues := []model.Issue{
		{ID: "one", Title: "Alpha", Status: model.StatusOpen, IssueType: model.TypeTask},
		{ID: "two", Title: "Beta", Status: model.StatusOpen, IssueType: model.TypeTask},
	}
	m := NewModel(copyIssues(issues), nil, "")
	m.list.SetFilterText("alpha")
	filterCmd := m.list.SetItems(m.list.Items())
	if filterCmd == nil {
		t.Fatal("active filter SetItems returned no refilter command")
	}
	marker := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")}
	batched := tea.Batch(
		func() tea.Msg { return marker },
		filterCmd,
	)
	wrapped := waitForSnapshotListFilterCmd(nil, 3, 4, "alpha", "one", batched)
	raw := wrapped()
	rawBatch, ok := raw.(tea.BatchMsg)
	if !ok {
		t.Fatalf("wrapped command returned %T, want tea.BatchMsg", raw)
	}
	if len(rawBatch) != 2 {
		t.Fatalf("wrapped batch length=%d, want 2", len(rawBatch))
	}

	var sawMarker, sawFencedFilter bool
	for _, child := range rawBatch {
		msg := child()
		switch typed := msg.(type) {
		case tea.KeyMsg:
			sawMarker = typed.String() == marker.String()
		case snapshotListFilterMsg:
			sawFencedFilter = typed.dataGeneration == 3 &&
				typed.queryGeneration == 4 && typed.term == "alpha" &&
				typed.selectedID == "one" && typed.matches != nil
		}
	}
	if !sawMarker || !sawFencedFilter {
		t.Fatalf("batch delivery marker=%v fencedFilter=%v, want both", sawMarker, sawFencedFilter)
	}
}

func TestSnapshotSwapRejectsOutOfOrderVersionAndReleasesLease(t *testing.T) {
	cfg := snapshotBuildConfigDefault()
	cfg.SkipPhase2 = true

	olderIssues := []model.Issue{
		{ID: "issue-1", Title: "Older snapshot", Status: model.StatusOpen, IssueType: model.TypeTask},
	}
	newerIssues := []model.Issue{
		{ID: "issue-1", Title: "Newer snapshot", Status: model.StatusOpen, IssueType: model.TypeTask},
	}
	older := NewSnapshotBuilder(copyIssues(olderIssues)).WithBuildConfig(cfg).Build()
	newer := NewSnapshotBuilder(copyIssues(newerIssues)).WithBuildConfig(cfg).Build()

	staleReleases := 0
	older.pooledIssues = &pooledIssueLease{
		refs: []*model.Issue{{ID: "pooled-older"}},
		release: func([]*model.Issue) {
			staleReleases++
		},
	}

	m := NewModel(copyIssues(olderIssues), nil, "")
	updated, _ := m.Update(SnapshotReadyMsg{Snapshot: newer, SnapshotVer: 2})
	m = updated.(*Model)
	if m.snapshot != newer || m.lastAppliedSnapshotVer != 2 {
		t.Fatalf("newer snapshot was not installed: snapshot=%p want=%p version=%d", m.snapshot, newer, m.lastAppliedSnapshotVer)
	}

	updated, _ = m.Update(SnapshotReadyMsg{Snapshot: older, SnapshotVer: 1})
	m = updated.(*Model)
	if m.snapshot != newer {
		t.Fatalf("out-of-order snapshot replaced current snapshot: got=%p want=%p", m.snapshot, newer)
	}
	if m.lastAppliedSnapshotVer != 2 {
		t.Fatalf("last applied snapshot version=%d, want 2", m.lastAppliedSnapshotVer)
	}
	if got := m.issues[0].Title; got != "Newer snapshot" {
		t.Fatalf("model data rolled back to stale snapshot: title=%q", got)
	}
	if staleReleases != 1 || older.hasPooledIssues() {
		t.Fatalf("stale snapshot lease release count=%d active=%v, want 1/false", staleReleases, older.hasPooledIssues())
	}

	unversioned := NewSnapshotBuilder(copyIssues(olderIssues)).WithBuildConfig(cfg).Build()
	unversionedReleases := 0
	unversioned.pooledIssues = &pooledIssueLease{
		refs: []*model.Issue{{ID: "pooled-unversioned"}},
		release: func([]*model.Issue) {
			unversionedReleases++
		},
	}
	updated, _ = m.Update(SnapshotReadyMsg{Snapshot: unversioned})
	m = updated.(*Model)
	if m.snapshot != newer || m.lastAppliedSnapshotVer != 2 {
		t.Fatal("unversioned snapshot rolled back a versioned model")
	}
	if unversionedReleases != 1 || unversioned.hasPooledIssues() {
		t.Fatalf("unversioned stale lease release count=%d active=%v, want 1/false", unversionedReleases, unversioned.hasPooledIssues())
	}

	newer.phase2Ready = false
	updated, _ = m.Update(Phase2UpdateMsg{
		DataHash: newer.DataHash,
		Stats:    newer.Analysis,
		Snapshot: newer,
	})
	m = updated.(*Model)
	if newer.phase2Ready {
		t.Fatal("unversioned Phase 2 update bypassed the active snapshot version fence")
	}
	updated, _ = m.Update(Phase2UpdateMsg{
		DataHash:    newer.DataHash,
		Stats:       newer.Analysis,
		Snapshot:    newer,
		SnapshotVer: 2,
	})
	m = updated.(*Model)
	if !newer.phase2Ready {
		t.Fatal("matching versioned Phase 2 update was rejected")
	}
}

func TestSnapshotSwapRejectsPreRecoveryGenerationBeforeReplacementArrives(t *testing.T) {
	cfg := snapshotBuildConfigDefault()
	cfg.SkipPhase2 = true
	current := NewSnapshotBuilder([]model.Issue{{
		ID: "current", Title: "Current", Status: model.StatusOpen, IssueType: model.TypeTask,
	}}).WithBuildConfig(cfg).Build()
	current.Analysis = nil

	worker := &BackgroundWorker{generation: 1}
	m := NewModel(copyIssues(current.Issues), nil, "")
	m.backgroundWorker = worker
	updated, _ := m.Update(SnapshotReadyMsg{
		Snapshot:         current,
		SnapshotVer:      1,
		WorkerGeneration: 1,
	})
	m = updated.(*Model)
	if m.snapshot != current || m.lastWorkerGeneration != 1 {
		t.Fatalf("generation-1 snapshot was not accepted: snapshot=%p generation=%d", m.snapshot, m.lastWorkerGeneration)
	}

	// Recovery advances the worker before any generation-2 message reaches the
	// model. A queued generation-1 message with a newer snapshot version must
	// still be rejected against the worker's authoritative generation.
	worker.mu.Lock()
	worker.generation = 2
	worker.mu.Unlock()
	stale := NewSnapshotBuilder([]model.Issue{{
		ID: "stale", Title: "Stale", Status: model.StatusOpen, IssueType: model.TypeTask,
	}}).WithBuildConfig(cfg).Build()
	stale.Analysis = nil
	releases := 0
	stale.pooledIssues = &pooledIssueLease{
		refs: []*model.Issue{{ID: "pooled-stale"}},
		release: func([]*model.Issue) {
			releases++
		},
	}
	updated, waitCmd := m.Update(SnapshotReadyMsg{
		Snapshot:         stale,
		SnapshotVer:      2,
		WorkerGeneration: 1,
	})
	m = updated.(*Model)
	if waitCmd == nil {
		t.Fatal("stale generation rejection did not re-arm the worker wait command")
	}
	if m.snapshot != current || m.lastAppliedSnapshotVer != 1 || m.lastWorkerGeneration != 1 {
		t.Fatal("stale pre-recovery message changed the accepted snapshot fence")
	}
	if releases != 1 || stale.hasPooledIssues() {
		t.Fatalf("stale generation lease release count=%d active=%v, want 1/false", releases, stale.hasPooledIssues())
	}

	m.statusMsg = "current status"
	updated, waitCmd = m.Update(SnapshotErrorMsg{
		Err:              fmt.Errorf("stale generation error"),
		Recoverable:      true,
		WorkerGeneration: 1,
	})
	m = updated.(*Model)
	if waitCmd == nil {
		t.Fatal("stale generation error did not re-arm the worker wait command")
	}
	if m.statusMsg != "current status" || m.lastWorkerGeneration != 1 {
		t.Fatal("stale generation error changed current model state")
	}

	replacement := NewSnapshotBuilder([]model.Issue{{
		ID: "replacement", Title: "Replacement", Status: model.StatusOpen, IssueType: model.TypeTask,
	}}).WithBuildConfig(cfg).Build()
	updated, _ = m.Update(SnapshotReadyMsg{
		Snapshot:         replacement,
		SnapshotVer:      3,
		WorkerGeneration: 2,
	})
	m = updated.(*Model)
	if m.snapshot != replacement || m.lastWorkerGeneration != 2 || m.lastAppliedSnapshotVer != 3 {
		t.Fatal("current post-recovery snapshot was not accepted")
	}

	replacement.phase2Ready = false
	updated, waitCmd = m.Update(Phase2UpdateMsg{
		DataHash:         replacement.DataHash,
		Stats:            replacement.Analysis,
		Snapshot:         replacement,
		SnapshotVer:      3,
		WorkerGeneration: 1,
	})
	m = updated.(*Model)
	if waitCmd == nil {
		t.Fatal("stale generation Phase 2 update did not re-arm the worker wait command")
	}
	if replacement.phase2Ready {
		t.Fatal("stale generation Phase 2 update marked the current snapshot ready")
	}
	updated, _ = m.Update(Phase2UpdateMsg{
		DataHash:         replacement.DataHash,
		Stats:            replacement.Analysis,
		Snapshot:         replacement,
		SnapshotVer:      3,
		WorkerGeneration: 2,
	})
	m = updated.(*Model)
	if !replacement.phase2Ready {
		t.Fatal("current generation Phase 2 update was rejected")
	}
}

func TestPhase2UpdateRejectsSameHashFromDifferentStats(t *testing.T) {
	issues := []model.Issue{
		{ID: "root", Title: "Root", Status: model.StatusOpen, IssueType: model.TypeTask},
		{ID: "child", Title: "Child", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{DependsOnID: "root", Type: model.DepBlocks}}},
	}
	cfg := snapshotBuildConfigDefault()
	cfg.SkipPhase2 = true
	current := NewSnapshotBuilder(copyIssues(issues)).WithBuildConfig(cfg).Build()
	staleIssues := copyIssues(issues)
	staleIssues[1].Title = "Stale child"
	stale := NewSnapshotBuilder(staleIssues).WithBuildConfig(cfg).Build()
	// GraphStats may legitimately be shared by the analysis cache when only
	// non-graph content differs. Give the stale snapshot a distinct stats
	// identity so this test exercises the model's identity fence directly.
	// GraphStats embeds a mutex, so build a fresh instance instead of copying
	// the struct (which `go vet` copylocks rejects).
	stale.Analysis.WaitForPhase2()
	staleStats := analysis.NewAnalyzer(copyIssues(staleIssues)).AnalyzeAsync(context.Background())
	staleStats.WaitForPhase2()
	stale.Analysis = staleStats
	if current.Analysis == stale.Analysis {
		t.Fatal("expected snapshots to have distinct GraphStats pointers")
	}
	current.DataHash = "same-content-hash"
	stale.DataHash = current.DataHash
	current.phase2Ready = false

	m := NewModel(copyIssues(issues), nil, "")
	m.snapshot = current
	m.analysis = current.Analysis
	updated, _ := m.Update(Phase2UpdateMsg{DataHash: current.DataHash, Stats: stale.Analysis})
	m = updated.(*Model)
	if m.snapshot != current {
		t.Fatal("stale Phase 2 notification replaced the current snapshot")
	}
	if m.snapshot.phase2Ready {
		t.Fatal("same-hash Phase 2 notification with stale stats marked current snapshot ready")
	}

	updated, _ = m.Update(Phase2UpdateMsg{DataHash: current.DataHash, Stats: current.Analysis})
	m = updated.(*Model)
	if !m.snapshot.phase2Ready {
		t.Fatal("matching Phase 2 notification did not mark current snapshot ready")
	}
}

func TestSnapshotSwap_ReorderedListUsesFullBufferRefresh(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask},
		{ID: "b", Title: "B", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask},
	}
	m := NewModel(copyIssues(issues), nil, "")
	first := NewSnapshotBuilder(copyIssues(issues)).Build()
	updated, _ := m.Update(SnapshotReadyMsg{Snapshot: first})
	m = updated.(*Model)

	changed := copyIssues(issues)
	changed[1].Priority = 0
	diff := analysis.ComputeIssueDiff(first.Issues, changed)
	next := NewSnapshotBuilder(copyIssues(changed)).
		WithPreviousSnapshot(first, &diff).
		Build()
	if next.listOrderHash == first.listOrderHash {
		t.Fatal("expected list order fingerprint to change")
	}
	updated, _ = m.Update(SnapshotReadyMsg{Snapshot: next})
	m = updated.(*Model)

	firstItem := m.list.Items()[0].(IssueItem)
	if firstItem.Issue.ID != "b" {
		t.Fatalf("first item=%q, want reordered issue b", firstItem.Issue.ID)
	}
}

func TestSortIssuesByRecipe_PriorityAsc(t *testing.T) {
	issues := []model.Issue{
		{ID: "A", Priority: 2},
		{ID: "Z", Priority: 1},
	}

	r := &recipe.Recipe{Sort: recipe.SortConfig{Field: "priority", Direction: "asc"}}
	selected, err := applyRecipeToIssues(issues, nil, nil, nil, r, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	issues = selected

	if issues[0].ID != "Z" || issues[1].ID != "A" {
		t.Fatalf("expected Z then A, got %s then %s", issues[0].ID, issues[1].ID)
	}
}

func TestSortIssuesByRecipe_PriorityDesc_TieBreakByID(t *testing.T) {
	issues := []model.Issue{
		{ID: "B", Priority: 1},
		{ID: "A", Priority: 1},
	}

	r := &recipe.Recipe{Sort: recipe.SortConfig{Field: "priority", Direction: "desc"}}
	selected, err := applyRecipeToIssues(issues, nil, nil, nil, r, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	issues = selected

	if issues[0].ID != "A" || issues[1].ID != "B" {
		t.Fatalf("expected A then B, got %s then %s", issues[0].ID, issues[1].ID)
	}
}

func TestSnapshotBuilder_WithPrecomputedAnalysis(t *testing.T) {
	issues := []model.Issue{
		{ID: "test-1", Title: "Issue 1", Status: model.StatusOpen},
	}

	// Create a snapshot using the synchronous analysis
	builder := NewSnapshotBuilder(issues)
	snapshot := builder.Build()

	if snapshot.Analysis == nil {
		t.Error("Analysis should be computed")
	}
}

func TestSnapshotSwap_PreservesListSelectionByID(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask},
		{ID: "b", Title: "B", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask},
	}
	m := NewModel(issues, nil, "")
	m.currentFilter = "all"

	for i, raw := range m.list.Items() {
		item, ok := raw.(IssueItem)
		if ok && item.Issue.ID == "a" {
			m.list.Select(i)
			break
		}
	}
	if selected, ok := m.list.SelectedItem().(IssueItem); !ok || selected.Issue.ID != "a" {
		t.Fatalf("expected initial selection a, got %#v", m.list.SelectedItem())
	}

	updated := []model.Issue{
		{ID: "c", Title: "C", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask},
		issues[0],
		issues[1],
	}
	newM, _ := m.Update(SnapshotReadyMsg{Snapshot: NewSnapshotBuilder(updated).Build()})
	m = newM.(*Model)

	selected, ok := m.list.SelectedItem().(IssueItem)
	if !ok || selected.Issue.ID != "a" {
		t.Fatalf("expected list selection a after swap, got %#v", m.list.SelectedItem())
	}
}

func TestSnapshotSwap_SelectsRemainingIssueWhenSelectionRemoved(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask},
		{ID: "b", Title: "B", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask},
	}
	m := NewModel(issues, nil, "")
	m.currentFilter = "all"

	for i, raw := range m.list.Items() {
		item, ok := raw.(IssueItem)
		if ok && item.Issue.ID == "a" {
			m.list.Select(i)
			break
		}
	}

	remaining := []model.Issue{issues[1]}
	newM, _ := m.Update(SnapshotReadyMsg{Snapshot: NewSnapshotBuilder(remaining).Build()})
	m = newM.(*Model)

	selected, ok := m.list.SelectedItem().(IssueItem)
	if !ok || selected.Issue.ID != "b" {
		t.Fatalf("expected remaining issue b after selected issue removal, got %#v", m.list.SelectedItem())
	}
}

func TestSnapshotSwap_PreservesBoardSelectionByID(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "open-1", Title: "Open", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now.Add(-2 * time.Hour)},
		{ID: "prog-1", Title: "Prog 1", Status: model.StatusInProgress, Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(-2 * time.Hour)},
	}

	m := NewModel(issues, nil, "")
	newM, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("b")})
	m = newM.(*Model)

	if m.focused != focusBoard {
		t.Fatalf("expected focusBoard, got %v", m.focused)
	}

	// Select prog-1 in the in-progress column.
	m.board.MoveRight()
	if sel := m.board.SelectedIssue(); sel == nil || sel.ID != "prog-1" {
		t.Fatalf("expected board selection prog-1, got %#v", sel)
	}

	// Insert a new in-progress issue that sorts ahead of prog-1.
	updatedIssues := []model.Issue{
		{ID: "open-1", Title: "Open", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now.Add(-2 * time.Hour)},
		{ID: "prog-2", Title: "Prog 2", Status: model.StatusInProgress, Priority: 0, IssueType: model.TypeTask, CreatedAt: now.Add(-1 * time.Minute)},
		{ID: "prog-1", Title: "Prog 1", Status: model.StatusInProgress, Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(-2 * time.Hour)},
	}
	snapshot := NewSnapshotBuilder(updatedIssues).Build()

	newM, _ = m.Update(SnapshotReadyMsg{Snapshot: snapshot})
	m = newM.(*Model)

	if m.focused != focusBoard {
		t.Fatalf("expected focusBoard after swap, got %v", m.focused)
	}
	if sel := m.board.SelectedIssue(); sel == nil || sel.ID != "prog-1" {
		t.Fatalf("expected board selection prog-1 after swap, got %#v", sel)
	}
}

func TestSnapshotSwap_UsesSnapshotInsights(t *testing.T) {
	issues := []model.Issue{
		{ID: "test-1", Title: "Issue 1", Status: model.StatusOpen, Priority: 1},
	}

	m := NewModel(issues, nil, "")

	snapshot := NewSnapshotBuilder(issues).Build()
	snapshot.insights.Bottlenecks = []analysis.InsightItem{{ID: "sentinel", Value: 1}}

	newM, _ := m.Update(SnapshotReadyMsg{Snapshot: snapshot})
	m = newM.(*Model)

	if len(m.insightsPanel.insights.Bottlenecks) == 0 || m.insightsPanel.insights.Bottlenecks[0].ID != "sentinel" {
		t.Fatalf("expected insights to come from snapshot")
	}
}

func TestSnapshotSwap_InstallsPrecomputedSearchDocuments(t *testing.T) {
	issues := []model.Issue{
		{ID: "test-1", Title: "Issue 1", Status: model.StatusOpen, Priority: 1},
	}
	m := NewModel(issues, nil, "")
	m.currentFilter = "all"

	snapshot := NewSnapshotBuilder(issues).Build()
	const sentinel = "prepared off the UI thread"
	snapshot.semanticDocs["test-1"] = sentinel

	newM, _ := m.Update(SnapshotReadyMsg{Snapshot: snapshot})
	m = newM.(*Model)

	got := m.semanticSearch.Snapshot()
	if got.Docs["test-1"] != sentinel {
		t.Fatalf("expected precomputed search document, got %q", got.Docs["test-1"])
	}
}

func TestSnapshotBuilder_SearchDocumentsMatchFullRebuild(t *testing.T) {
	now := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	base := []model.Issue{
		{ID: "unchanged", Title: "Unchanged 日本語", Description: "Keep **Unicode** 👋", Status: model.StatusOpen, Labels: []string{"api"}},
		{ID: "title", Title: "Old title", Status: model.StatusOpen},
		{ID: "description", Description: "Old description", Status: model.StatusOpen},
		{ID: "labels", Labels: []string{"old", "labels"}, Status: model.StatusOpen,
			Comments:     []*model.Comment{{ID: "1", Text: "first"}, {ID: "2", Text: "second"}},
			Dependencies: []*model.Dependency{{DependsOnID: "title", Type: model.DepRelated}, {DependsOnID: "description", Type: model.DepRelated}}},
		{ID: "metadata", Status: model.StatusOpen, Priority: 1},
		{ID: "removed", Title: "Must disappear", Status: model.StatusClosed},
	}
	build := func(issues []model.Issue, prev *DataSnapshot, diff *analysis.IssueDiff, r *recipe.Recipe) *DataSnapshot {
		b := NewSnapshotBuilder(copyIssues(issues)).WithRecipe(r).WithPreviousSnapshot(prev, diff)
		b.analyzer.SetNow(now)
		s := b.Build()
		s.Analysis.WaitForPhase2()
		return s
	}
	for _, name := range []string{"text-and-metadata", "label-order-only", "added-removed-reordered", "recipe-membership", "missing-cached-document", "missing-previous-issue", "missing-diff", "duplicate-ids", "clock-only"} {
		t.Run(name, func(t *testing.T) {
			previousIssues, changed := copyIssues(base), copyIssues(base)
			var previousRecipe, currentRecipe *recipe.Recipe
			switch name {
			case "label-order-only":
				changed[3].Labels = []string{"labels", "old"}
				changed[3].Comments = []*model.Comment{base[3].Comments[1], base[3].Comments[0]}
				changed[3].Dependencies = []*model.Dependency{base[3].Dependencies[1], base[3].Dependencies[0]}
			case "text-and-metadata", "missing-diff":
				changed[1].Title = "New title\x00日本語"
				changed[2].Description = "New **description** 👋"
				changed[3].Labels = []string{"new", "labels"}
				changed[4].Priority, changed[4].Notes = 2, "Metadata also changed"
			case "added-removed-reordered":
				changed = append([]model.Issue{{ID: "added", Title: "New document", Status: model.StatusOpen}}, changed[:len(changed)-1]...)
				changed[1], changed[2] = changed[2], changed[1]
			case "recipe-membership":
				previousRecipe = &recipe.Recipe{Name: "open", Filters: recipe.FilterConfig{Status: []string{"open"}}}
				currentRecipe = &recipe.Recipe{Name: "closed", Filters: recipe.FilterConfig{Status: []string{"closed"}}}
			case "duplicate-ids":
				previousIssues = append(previousIssues, model.Issue{ID: "title", Title: "Old duplicate", Status: model.StatusOpen})
				changed = append(changed, model.Issue{ID: "title", Title: "Changed duplicate", Status: model.StatusOpen})
			}
			previous := build(previousIssues, nil, nil, previousRecipe)
			if name == "missing-cached-document" {
				delete(previous.semanticDocs, "unchanged")
			}
			if name == "missing-previous-issue" {
				delete(previous.IssueMap, "title")
				previous.semanticDocs["title"] = "Do not reuse a cache entry without its source issue"
			}
			diff := analysis.ComputeIssueDiff(previous.Issues, changed)
			if name == "label-order-only" && len(diff.Unchanged) != len(changed) {
				t.Fatal("collection-order fixture must exercise the canonical-unchanged path")
			}
			diffPtr := &diff
			if name == "missing-diff" {
				diffPtr = nil
			}
			if name == "clock-only" {
				now = now.Add(time.Hour)
			}
			next := build(changed, previous, diffPtr, currentRecipe)
			full := build(changed, nil, nil, currentRecipe)
			if !reflect.DeepEqual(next.semanticIDs, full.semanticIDs) || !reflect.DeepEqual(next.semanticDocs, full.semanticDocs) {
				t.Fatalf("incremental search documents differ from full rebuild: got=%q want=%q", next.semanticDocs, full.semanticDocs)
			}
			for i := range next.ListItems {
				if !reflect.DeepEqual(next.ListItems[i].Issue, full.ListItems[i].Issue) {
					t.Fatalf("list row %d retained stale source collection order", i)
				}
			}
			for _, item := range next.ListItems {
				// Duplicate IDs retain the full rebuild's existing last-row behavior.
				if !diff.HasDuplicateIDs && next.semanticDocs[item.Issue.ID] != search.IssueDocument(item.Issue) {
					t.Fatalf("document for %s does not match current source", item.Issue.ID)
				}
			}
			m := NewModel(copyIssues(changed), nil, "")
			t.Cleanup(m.Stop)
			m.currentFilter = "all"
			if currentRecipe != nil {
				m.setActiveRecipe(currentRecipe)
			}
			m.Update(SnapshotReadyMsg{Snapshot: next})
			if got := m.semanticSearch.Snapshot().Docs; !reflect.DeepEqual(got, full.semanticDocs) {
				t.Fatalf("installed search documents differ from full rebuild: got=%q want=%q", got, full.semanticDocs)
			}
			old := previous.semanticDocs["unchanged"]
			next.semanticDocs["unchanged"] = "independent map mutation"
			if previous.semanticDocs["unchanged"] != old {
				t.Fatal("new document map aliases previous snapshot")
			}
		})
	}
}

func TestSnapshotSwap_UsesSnapshotGraphLayoutWhenUnfiltered(t *testing.T) {
	issues := []model.Issue{
		{
			ID:     "A",
			Title:  "Depends on B",
			Status: model.StatusOpen,
			Dependencies: []*model.Dependency{
				{DependsOnID: "B", Type: model.DepBlocks},
			},
		},
		{ID: "B", Title: "Root", Status: model.StatusOpen},
	}

	m := NewModel(issues, nil, "")
	m.currentFilter = "all"

	snapshot := NewSnapshotBuilder(issues).Build()
	if snapshot.GetGraphLayout() == nil {
		t.Fatal("expected snapshot GraphLayout")
	}

	// Sentinel tweak: if the UI rebuilds graph relationships from issues (SetIssues),
	// blockers["A"] will be ["B"]. If it uses the snapshot layout (SetSnapshot),
	// it will preserve this sentinel.
	snapshot.graphLayout.Blockers["A"] = []string{"SENTINEL"}

	newM, _ := m.Update(SnapshotReadyMsg{Snapshot: snapshot})
	m = newM.(*Model)

	if got := m.graphView.SelectedIssue(); got == nil {
		t.Fatal("expected graph view to have a selection")
	}
	if got := m.graphView.blockers["A"]; len(got) != 1 || got[0] != "SENTINEL" {
		t.Fatalf("expected graph view to use snapshot GraphLayout, got blockers[A]=%#v", got)
	}
}

func TestSnapshotGraphCriticalChain(t *testing.T) {
	tests := []struct {
		name   string
		issues []model.Issue
		path   map[string]bool
		next   map[string]string
	}{
		{
			name: "longest chain with lexical tie",
			issues: []model.Issue{
				{ID: "leaf", Dependencies: []*model.Dependency{{DependsOnID: "right", Type: model.DepBlocks}, {DependsOnID: "left", Type: model.DepBlocks}}},
				{ID: "right", Dependencies: []*model.Dependency{{DependsOnID: "root", Type: model.DepBlocks}}},
				{ID: "isolated"},
				{ID: "left", Dependencies: []*model.Dependency{{DependsOnID: "root", Type: model.DepBlocks}}},
				{ID: "root"},
			},
			path: map[string]bool{"root": true, "left": true, "leaf": true},
			next: map[string]string{"root": "left", "left": "leaf"},
		},
		{
			name: "hidden endpoints and nonblocking edges",
			issues: []model.Issue{
				{ID: "b", Dependencies: []*model.Dependency{{DependsOnID: "a", Type: model.DepBlocks}}},
				{ID: "a", Dependencies: []*model.Dependency{{DependsOnID: "hidden", Type: model.DepBlocks}}},
				{ID: "c", Dependencies: []*model.Dependency{nil, {DependsOnID: "b", Type: model.DepRelated}}},
			},
			path: map[string]bool{"a": true, "b": true},
			next: map[string]string{"a": "b"},
		},
		{
			name: "cycle has no invented chain",
			issues: []model.Issue{
				{ID: "a", Dependencies: []*model.Dependency{{DependsOnID: "b", Type: model.DepBlocks}}},
				{ID: "b", Dependencies: []*model.Dependency{{DependsOnID: "a", Type: model.DepBlocks}}},
				{ID: "isolated"},
			},
		},
		{name: "empty"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, reverse := range []bool{false, true} {
				issues := cloneIssuesForAsync(tc.issues)
				if reverse {
					for i, j := 0, len(issues)-1; i < j; i, j = i+1, j-1 {
						issues[i], issues[j] = issues[j], issues[i]
					}
				}
				snapshot := NewSnapshotBuilder(issues).Build()
				snapshot.Analysis.WaitForPhase2()
				completed := snapshot.WithPhase2(snapshot.Analysis, snapshot.Analysis.GenerateInsights(len(issues)), snapshot.Issues, snapshot.Analyzer)
				for _, state := range []*DataSnapshot{snapshot, completed} {
					layout := state.GetGraphLayout()
					if layout == nil || !reflect.DeepEqual(layout.CriticalPath, tc.path) || !reflect.DeepEqual(layout.CriticalNext, tc.next) {
						t.Fatalf("reverse=%v: prepared chain got %#v, want path=%v next=%v", reverse, layout, tc.path, tc.next)
					}
					graph := GraphModel{}
					graph.SetSnapshot(state)
					if !reflect.DeepEqual(graph.criticalPath, tc.path) || !reflect.DeepEqual(graph.criticalNext, tc.next) {
						t.Fatalf("reverse=%v: delivered chain path=%v next=%v, want %v / %v", reverse, graph.criticalPath, graph.criticalNext, tc.path, tc.next)
					}
				}
			}
		})
	}
}

func TestGraphSnapshotInstallReusesPreparedChain(t *testing.T) {
	// A long real chain must remain usable without allocating traversal maps on
	// either snapshot delivery or Phase 2 delivery. The full timing gate covers
	// the complete handlers; this check isolates the work that regressed there.
	issues := make([]model.Issue, 1000)
	for i := range issues {
		issues[i] = model.Issue{ID: fmt.Sprintf("chain-%04d", i), Status: model.StatusOpen}
		if i > 0 {
			issues[i].Dependencies = []*model.Dependency{{DependsOnID: issues[i-1].ID, Type: model.DepBlocks}}
		}
	}
	snapshot := NewSnapshotBuilder(issues).Build()
	snapshot.Analysis.WaitForPhase2()
	completed := snapshot.WithPhase2(snapshot.Analysis, snapshot.Analysis.GenerateInsights(len(issues)), snapshot.Issues, snapshot.Analyzer)
	graph := GraphModel{}
	for _, state := range []*DataSnapshot{snapshot, completed} {
		graph.SetSnapshot(state)
		if len(graph.criticalPath) != len(issues) || len(graph.criticalNext) != len(issues)-1 || graph.criticalNext[issues[0].ID] != issues[1].ID {
			t.Fatalf("delivery lost the real chain: nodes=%d edges=%d", len(graph.criticalPath), len(graph.criticalNext))
		}
		if !graph.SelectByID(issues[500].ID) {
			t.Fatal("chain midpoint is not navigable")
		}
		if allocations := testing.AllocsPerRun(10, func() { graph.SetSnapshot(state) }); allocations != 0 {
			t.Fatalf("installing prepared graph allocated %g times; graph traversal belongs in snapshot construction", allocations)
		}
		if selected := graph.SelectedIssue(); selected == nil || selected.ID != issues[500].ID {
			t.Fatalf("snapshot install lost midpoint selection: %v", selected)
		}
	}
}

func TestPhase2ReadyMsg_DoesNotRebuildGraphViewWhenSnapshotHasLayout(t *testing.T) {
	issues := []model.Issue{
		{
			ID:     "A",
			Title:  "Depends on B",
			Status: model.StatusOpen,
			Dependencies: []*model.Dependency{
				{DependsOnID: "B", Type: model.DepBlocks},
			},
		},
		{ID: "B", Title: "Root", Status: model.StatusOpen},
	}

	m := NewModel(issues, nil, "")
	m.currentFilter = "all"

	snapshot := NewSnapshotBuilder(issues).Build()
	snapshot.graphLayout.Blockers["A"] = []string{"SENTINEL"}

	newM, _ := m.Update(SnapshotReadyMsg{Snapshot: snapshot})
	m = newM.(*Model)

	// Simulate Phase 2 completion message; Stats identity must match m.analysis.
	ins := m.analysis.GenerateInsights(len(m.issues))
	newM, _ = m.Update(Phase2ReadyMsg{Stats: m.analysis, Insights: ins})
	m = newM.(*Model)

	if got := m.graphView.blockers["A"]; len(got) != 1 || got[0] != "SENTINEL" {
		t.Fatalf("expected Phase2ReadyMsg to preserve snapshot GraphLayout, got blockers[A]=%#v", got)
	}
}

func TestSnapshotSwap_PreservesInsightsNavigationState(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now.Add(-2 * time.Hour)},
		{ID: "b", Title: "B", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(-1 * time.Hour)},
	}

	m := NewModel(issues, nil, "")
	newM, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	m = newM.(*Model)

	if m.focused != focusInsights {
		t.Fatalf("expected focusInsights, got %v", m.focused)
	}

	// Simulate user navigating within the insights dashboard.
	m.insightsPanel.focusedPanel = PanelCycles

	updated := append([]model.Issue(nil), issues...)
	updated[0].Title = "A (updated)"
	snapshot := NewSnapshotBuilder(updated).Build()

	newM, _ = m.Update(SnapshotReadyMsg{Snapshot: snapshot})
	m = newM.(*Model)

	if m.focused != focusInsights {
		t.Fatalf("expected focusInsights after swap, got %v", m.focused)
	}
	if m.insightsPanel.focusedPanel != PanelCycles {
		t.Fatalf("expected focusedPanel preserved (%v), got %v", PanelCycles, m.insightsPanel.focusedPanel)
	}
}

func TestSnapshotSwap_RebuildsTreeWhenFocusedAndPreservesSelection(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{
			ID:        "parent",
			Title:     "Parent",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			CreatedAt: now.Add(-3 * time.Hour),
		},
		{
			ID:        "child",
			Title:     "Child",
			Status:    model.StatusOpen,
			Priority:  2,
			IssueType: model.TypeTask,
			CreatedAt: now.Add(-2 * time.Hour),
			Dependencies: []*model.Dependency{
				{DependsOnID: "parent", Type: model.DepParentChild},
			},
		},
	}

	m := NewModel(issues, nil, "")
	t.Cleanup(m.Stop)

	// Isolate persistent tree state from the repo's .beads.
	beadsDir := filepath.Join(t.TempDir(), ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatalf("mkdir beads: %v", err)
	}
	m.tree.SetBeadsDir(beadsDir)

	// Enter tree view and select the child.
	newM, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("E")})
	m = newM.(*Model)
	if !m.treeList || m.focused != focusList {
		t.Fatalf("expected tree list, got tree=%v focused=%v", m.treeList, m.focused)
	}
	// The contextual child-navigation alias must survive the snapshot swap.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("l"), Alt: true})
	selected := m.tree.SelectedIssue()
	if selected == nil || selected.ID != "child" {
		t.Fatalf("tree Alt+l did not select child before reload: %#v", selected)
	}
	selectedID := selected.ID
	newM, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	m = newM.(*Model)
	if m.focused != focusHelp || m.focusBeforeHelp != focusList || !m.treeList {
		t.Fatalf("expected help over tree, got focus=%v underlying=%v", m.focused, m.focusBeforeHelp)
	}

	// New snapshot keeps the selected issue but adds another sibling.
	updated := []model.Issue{
		issues[0],
		issues[1],
		{
			ID:        "child-2",
			Title:     "Child 2",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			CreatedAt: now.Add(-1 * time.Hour),
			Dependencies: []*model.Dependency{
				{DependsOnID: "parent", Type: model.DepParentChild},
			},
		},
	}
	snapshot := NewSnapshotBuilder(updated).Build()

	newM, _ = m.Update(SnapshotReadyMsg{Snapshot: snapshot})
	m = newM.(*Model)
	if m.focused != focusHelp {
		t.Fatalf("expected help to remain open after swap, got %v", m.focused)
	}
	if sel := m.tree.SelectedIssue(); sel == nil || sel.ID != selectedID {
		t.Fatalf("expected tree selection preserved (%s), got %#v", selectedID, sel)
	}
	newM, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = newM.(*Model)
	if !m.treeList || m.focused != focusList {
		t.Fatalf("expected tree list after closing help, got tree=%v focused=%v", m.treeList, m.focused)
	}
}

// TestWithPhase2_ReturnsNewPointer verifies that WithPhase2 returns a new snapshot pointer.
func TestWithPhase2_ReturnsNewPointer(t *testing.T) {
	issues := []model.Issue{
		{ID: "A", Title: "Issue A", Status: model.StatusOpen, IssueType: model.TypeTask},
		{ID: "B", Title: "Issue B", Status: model.StatusOpen, IssueType: model.TypeTask},
	}

	cfg := snapshotBuildConfigDefault()
	cfg.SkipPhase2 = true // Ensure Phase2Ready starts as false
	original := NewSnapshotBuilder(issues).WithBuildConfig(cfg).Build()

	if original.IsPhase2Ready() {
		t.Skip("Phase2 completed before Build() returned; cannot test Phase2Ready transition")
	}

	// Create analyzer and compute Phase 2
	analyzer := analysis.NewAnalyzer(issues)
	stats := analyzer.AnalyzeAsync(nil)
	stats.WaitForPhase2()
	ins := stats.GenerateInsights(len(issues))

	newSnapshot := original.WithPhase2(stats, ins, issues, analyzer)

	if newSnapshot == original {
		t.Error("WithPhase2 should return a new snapshot pointer")
	}
	if !newSnapshot.IsPhase2Ready() {
		t.Error("new snapshot should have Phase2Ready=true")
	}
}

// TestWithPhase2_DetachesMutableIssueState verifies that Phase 2 snapshots do not
// alias the original snapshot's mutable issue backing structures.
func TestWithPhase2_DetachesMutableIssueState(t *testing.T) {
	issues := []model.Issue{
		{
			ID:        "A",
			Title:     "Issue A",
			Status:    model.StatusOpen,
			IssueType: model.TypeTask,
			Labels:    []string{"original"},
			Dependencies: []*model.Dependency{
				{DependsOnID: "B", Type: model.DepRelated},
			},
		},
		{ID: "B", Title: "Issue B", Status: model.StatusOpen, IssueType: model.TypeTask},
	}

	cfg := snapshotBuildConfigDefault()
	original := NewSnapshotBuilder(issues).WithBuildConfig(cfg).Build()

	analyzer := analysis.NewAnalyzer(issues)
	stats := analyzer.AnalyzeAsync(nil)
	stats.WaitForPhase2()
	ins := stats.GenerateInsights(len(issues))

	newSnapshot := original.WithPhase2(stats, ins, issues, analyzer)

	if &original.Issues[0] == &newSnapshot.Issues[0] {
		t.Error("WithPhase2 should clone Issues to keep the new snapshot detached")
	}
	if got := newSnapshot.IssueMap["A"]; got == nil {
		t.Fatal("new snapshot issue map should contain cloned issues")
	} else if got != &newSnapshot.Issues[0] && got != &newSnapshot.Issues[1] {
		t.Fatal("new snapshot issue map should point into the cloned issue slice")
	}
	if original.IssueMap != nil && newSnapshot.IssueMap != nil && original.IssueMap["A"] == newSnapshot.IssueMap["A"] {
		t.Error("WithPhase2 should rebuild IssueMap to avoid stale pointers into the old slice")
	}

	original.IssueMap["A"].Title = "mutated old snapshot"
	if got := newSnapshot.IssueMap["A"].Title; got == "mutated old snapshot" {
		t.Error("mutating the old snapshot should not affect the cloned Phase 2 snapshot")
	}

	findListItem := func(items []IssueItem, id string) *IssueItem {
		for i := range items {
			if items[i].Issue.ID == id {
				return &items[i]
			}
		}
		return nil
	}
	oldItem := findListItem(original.ListItems, "A")
	newItem := findListItem(newSnapshot.ListItems, "A")
	if oldItem == nil || newItem == nil {
		t.Fatal("expected A in both snapshots' list items")
	}
	oldItem.Issue.Labels[0] = "mutated old list item"
	oldItem.Issue.Dependencies[0].DependsOnID = "mutated-old-dependency"
	if got := newItem.Issue.Labels[0]; got != "original" {
		t.Errorf("new list item label = %q, want detached original value", got)
	}
	if got := newItem.Issue.Dependencies[0].DependsOnID; got != "B" {
		t.Errorf("new list item dependency = %q, want detached original value", got)
	}

	findViewIssue := func(view []model.Issue, id string) *model.Issue {
		for i := range view {
			if view[i].ID == id {
				return &view[i]
			}
		}
		return nil
	}
	oldView := findViewIssue(original.ViewIssues, "A")
	newView := findViewIssue(newSnapshot.ViewIssues, "A")
	if oldView == nil || newView == nil {
		t.Fatal("expected A in both snapshots' view issues")
	}
	oldView.Labels[0] = "mutated old view"
	if got := newView.Labels[0]; got != "original" {
		t.Errorf("new view issue label = %q, want detached original value", got)
	}
}

// TestWithPhase2_NilSnapshot verifies that WithPhase2 handles nil receiver gracefully.
func TestWithPhase2_NilSnapshot(t *testing.T) {
	var s *DataSnapshot
	result := s.WithPhase2(nil, analysis.Insights{}, nil, nil)
	if result != nil {
		t.Error("WithPhase2 on nil should return nil")
	}
}

// TestWithPhase2_ConcurrentReadSafe verifies no race conditions when reading old snapshot
// while WithPhase2 creates a new one.
func TestWithPhase2_ConcurrentReadSafe(t *testing.T) {
	issues := []model.Issue{
		{ID: "A", Title: "Issue A", Status: model.StatusOpen, IssueType: model.TypeTask},
		{ID: "B", Title: "Issue B", Status: model.StatusOpen, IssueType: model.TypeTask},
	}

	cfg := snapshotBuildConfigDefault()
	original := NewSnapshotBuilder(issues).WithBuildConfig(cfg).Build()

	analyzer := analysis.NewAnalyzer(issues)
	stats := analyzer.AnalyzeAsync(nil)
	stats.WaitForPhase2()
	ins := stats.GenerateInsights(len(issues))

	var wg sync.WaitGroup
	wg.Add(2)

	readerErr := make(chan error, 1)
	initialReady := original.IsPhase2Ready()
	var updated *DataSnapshot

	// Reader goroutine - read from original concurrently and verify immutability
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			if original.IsPhase2Ready() != initialReady {
				readerErr <- fmt.Errorf("original snapshot Phase2Ready mutated concurrently from %v", initialReady)
				return
			}
			if len(original.Issues) != 2 || len(original.IssueMap) != 2 {
				readerErr <- fmt.Errorf("original snapshot corrupted: issues=%d map=%d", len(original.Issues), len(original.IssueMap))
				return
			}
		}
		readerErr <- nil
	}()

	// Writer goroutine - create new snapshot
	go func() {
		defer wg.Done()
		updated = original.WithPhase2(stats, ins, issues, analyzer)
	}()

	wg.Wait()
	if err := <-readerErr; err != nil {
		t.Fatal(err)
	}
	if updated == nil || !updated.IsPhase2Ready() || len(updated.Issues) != 2 {
		t.Fatalf("WithPhase2 returned invalid snapshot: %+v", updated)
	}
	if original.IsPhase2Ready() != initialReady {
		t.Errorf("original snapshot Phase2Ready mutated from %v to %v", initialReady, original.IsPhase2Ready())
	}
}

// TestWithPhase2_TriagePopulation verifies triage data is populated in new snapshot.
func TestWithPhase2_TriagePopulation(t *testing.T) {
	issues := []model.Issue{
		{ID: "A", Title: "Issue A", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1},
		{ID: "B", Title: "Issue B", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 2,
			Dependencies: []*model.Dependency{{DependsOnID: "A", Type: model.DepBlocks}}},
		{ID: "C", Title: "Issue C", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 3},
		{ID: "D", Title: "Issue D", Status: model.StatusOpen, IssueType: model.TypeTask},
	}

	cfg := snapshotBuildConfigDefault()
	original := NewSnapshotBuilder(issues).WithBuildConfig(cfg).Build()

	analyzer := analysis.NewAnalyzer(issues)
	stats := analyzer.AnalyzeAsync(nil)
	stats.WaitForPhase2()
	ins := stats.GenerateInsights(len(issues))

	newSnapshot := original.WithPhase2(stats, ins, issues, analyzer)
	if newSnapshot == nil {
		t.Fatal("WithPhase2 returned nil snapshot")
	}
	if len(newSnapshot.TriageScores) != len(issues) {
		t.Errorf("expected TriageScores for all %d issues, got %d (%v)", len(issues), len(newSnapshot.TriageScores), newSnapshot.TriageScores)
	}
	if !newSnapshot.BlockerSet["A"] {
		t.Errorf("expected A to be marked in BlockerSet, got %v", newSnapshot.BlockerSet)
	}
	if got := newSnapshot.UnblocksMap["A"]; len(got) != 1 || got[0] != "B" {
		t.Errorf("expected UnblocksMap[A] == [B], got %v", got)
	}
}

// TestWithPhase2_TreeDeepCopy verifies that tree structures are deep copied,
// so mutations to one snapshot's tree don't affect another.
func TestWithPhase2_TreeDeepCopy(t *testing.T) {
	issues := []model.Issue{
		{ID: "root", Title: "Root", Status: model.StatusOpen, IssueType: model.TypeEpic},
		{ID: "child", Title: "Child", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{DependsOnID: "root", Type: model.DepBlocks}}},
	}

	cfg := snapshotBuildConfigDefault()
	original := NewSnapshotBuilder(issues).WithBuildConfig(cfg).Build()

	// Skip if tree wasn't built
	if len(original.TreeRoots) == 0 || len(original.TreeNodeMap) == 0 {
		t.Skip("Snapshot builder didn't populate tree structures")
	}

	// Capture original tree state
	originalRootExpanded := original.TreeRoots[0].Expanded
	originalRootPtr := original.TreeRoots[0]

	analyzer := analysis.NewAnalyzer(issues)
	stats := analyzer.AnalyzeAsync(nil)
	stats.WaitForPhase2()
	ins := stats.GenerateInsights(len(issues))

	newSnapshot := original.WithPhase2(stats, ins, issues, analyzer)

	// Verify deep copy - pointers should be different
	if len(newSnapshot.TreeRoots) == 0 {
		t.Fatal("New snapshot has no TreeRoots")
	}
	if newSnapshot.TreeRoots[0] == originalRootPtr {
		t.Error("TreeRoots[0] should be a different pointer after deep copy")
	}

	// Verify mutation isolation - toggle Expanded on new snapshot
	newSnapshot.TreeRoots[0].Expanded = !newSnapshot.TreeRoots[0].Expanded

	// Original should be unchanged
	if original.TreeRoots[0].Expanded != originalRootExpanded {
		t.Error("Mutating new snapshot's tree affected original snapshot")
	}

	// Verify TreeNodeMap is also deep copied
	for id, origNode := range original.TreeNodeMap {
		newNode, ok := newSnapshot.TreeNodeMap[id]
		if !ok {
			t.Errorf("TreeNodeMap missing key %q in new snapshot", id)
			continue
		}
		if newNode == origNode {
			t.Errorf("TreeNodeMap[%q] should be a different pointer after deep copy", id)
		}
		if newNode.Issue == origNode.Issue {
			t.Errorf("TreeNodeMap[%q] should rebind Issue pointers to cloned snapshot issues", id)
		}
	}
}

func TestWithPhase2_PreservesTreeOccurrences(t *testing.T) {
	issue := func(id string, parents ...string) model.Issue {
		result := model.Issue{ID: id, Title: id, Status: model.StatusOpen, IssueType: model.TypeTask}
		for _, parent := range parents {
			result.Dependencies = append(result.Dependencies, &model.Dependency{
				IssueID: id, DependsOnID: parent, Type: model.DepParentChild,
			})
		}
		return result
	}
	for _, tc := range []struct {
		name   string
		issues []model.Issue
		paths  []string
	}{
		{
			name:   "terminal cycle occurrence",
			issues: []model.Issue{issue("root"), issue("a", "root", "b"), issue("b", "a")},
			paths:  []string{"root", "root/a", "root/a/b", "root/a/b/a"},
		},
		{
			name:   "diamond shared child",
			issues: []model.Issue{issue("root"), issue("a", "root"), issue("b", "root"), issue("child", "a", "b")},
			paths:  []string{"root", "root/a", "root/a/child", "root/b", "root/b/child"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := NewSnapshotBuilder(tc.issues).Build()
			original.Analysis.WaitForPhase2()
			updated := original.WithPhase2(original.Analysis, original.Analysis.GenerateInsights(len(tc.issues)), original.Issues, original.Analyzer)
			collect := func(snapshot *DataSnapshot) map[string]*IssueTreeNode {
				t.Helper()
				paths := make(map[string]*IssueTreeNode)
				seen := make(map[*IssueTreeNode]bool)
				var visit func(*IssueTreeNode, *IssueTreeNode, string, int)
				visit = func(node, parent *IssueTreeNode, prefix string, depth int) {
					t.Helper()
					if node == nil || node.Issue == nil || seen[node] {
						t.Fatalf("invalid or repeated node pointer beneath %q", prefix)
					}
					seen[node] = true
					path := prefix + node.Issue.ID
					if node.Parent != parent || node.Depth != depth {
						t.Fatalf("incorrect parent or depth at %s", path)
					}
					paths[path] = node
					for _, child := range node.Children {
						visit(child, node, path+"/", depth+1)
					}
				}
				for _, root := range snapshot.TreeRoots {
					visit(root, nil, "", 0)
				}
				if len(paths) != len(tc.paths) {
					t.Fatalf("tree paths = %v, want %v", paths, tc.paths)
				}
				for _, path := range tc.paths {
					if paths[path] == nil {
						t.Fatalf("missing tree occurrence %s", path)
					}
				}
				return paths
			}
			originalNodes, updatedNodes := collect(original), collect(updated)
			for path, oldNode := range originalNodes {
				newNode := updatedNodes[path]
				if newNode == oldNode || newNode.Issue == oldNode.Issue || newNode.Issue != updated.IssueMap[oldNode.Issue.ID] {
					t.Fatalf("occurrence %s was not detached and rebound", path)
				}
				if newNode.Expanded != oldNode.Expanded {
					t.Fatalf("copy changed expansion at %s", path)
				}
				if original.TreeNodeMap[oldNode.Issue.ID] == oldNode && updated.TreeNodeMap[oldNode.Issue.ID] != newNode {
					t.Fatalf("copy changed ID-map occurrence for %s", oldNode.Issue.ID)
				}
				oldExpanded := oldNode.Expanded
				newNode.Expanded = !newNode.Expanded
				if oldNode.Expanded != oldExpanded {
					t.Fatalf("expansion mutation leaked to source at %s", path)
				}
				if len(newNode.Children) > 0 {
					oldChild, newChild := oldNode.Children[0], newNode.Children[0]
					newNode.Children[0] = nil
					if oldNode.Children[0] != oldChild {
						t.Fatalf("child-slice mutation leaked to source at %s", path)
					}
					newNode.Children[0] = newChild
				}
			}
			tree := NewTreeModel(newTreeTestTheme())
			tree.SetBeadsDir(t.TempDir())
			tree.BuildFromSnapshot(updated)
			tree.ExpandAll()
			if tree.NodeCount() != len(tc.paths) {
				t.Fatalf("snapshot consumer shows %d occurrences, want %d", tree.NodeCount(), len(tc.paths))
			}
			for _, iss := range tc.issues {
				if !tree.SelectByID(iss.ID) || tree.SelectedIssue().ID != iss.ID {
					t.Fatalf("snapshot issue %s is not inspectable", iss.ID)
				}
			}
		})
	}
}

func TestNewModel_RecipeLoaderWorkDirAndWarnings(t *testing.T) {
	otherCWD := t.TempDir()
	t.Chdir(otherCWD)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// 1. Valid custom recipe in <projectDir>/.bv/recipes.yaml is loaded even when CWD != projectDir.
	projectDir := t.TempDir()
	beadsDir := filepath.Join(projectDir, ".beads")
	if err := os.MkdirAll(filepath.Join(projectDir, ".bv"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	beadsPath := filepath.Join(beadsDir, "issues.jsonl")
	if err := os.WriteFile(beadsPath, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	validRecipesYAML := "recipes:\n  custom-subdir-view:\n    description: Loaded from workDir\n    filters:\n      status: [open]\n"
	if err := os.WriteFile(filepath.Join(projectDir, ".bv", "recipes.yaml"), []byte(validRecipesYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	issues := []model.Issue{{ID: "R-1", Title: "Recipe test", Status: model.StatusOpen, Priority: 1}}
	m := NewModel(issues, nil, beadsPath)
	t.Cleanup(m.Stop)
	if m.recipeLoader == nil || m.recipeLoader.Get("custom-subdir-view") == nil {
		t.Fatalf("expected recipeLoader to load custom-subdir-view from %s/.bv/recipes.yaml", projectDir)
	}
	if m.statusIsError {
		t.Fatalf("expected no error status for valid recipes.yaml, got %q", m.statusMsg)
	}

	// 2. Invalid YAML in <projectDir>/.bv/recipes.yaml surfaces a non-fatal warning in statusMsg.
	badProjectDir := t.TempDir()
	badBeadsDir := filepath.Join(badProjectDir, ".beads")
	if err := os.MkdirAll(filepath.Join(badProjectDir, ".bv"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(badBeadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	badBeadsPath := filepath.Join(badBeadsDir, "issues.jsonl")
	if err := os.WriteFile(badBeadsPath, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badProjectDir, ".bv", "recipes.yaml"), []byte("recipes:\n  broken: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mBad := NewModel(issues, nil, badBeadsPath)
	t.Cleanup(mBad.Stop)
	if !mBad.statusIsError || !strings.Contains(strings.ToLower(mBad.statusMsg), "recipe") {
		t.Fatalf("expected non-fatal recipe warning in statusMsg, got statusIsError=%v statusMsg=%q", mBad.statusIsError, mBad.statusMsg)
	}
}

func TestSnapshotBuilder_AppliesFeedbackWeightsFromBeadsPath(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID:        "FRESH-P0",
			Title:     "Fresh high priority issue",
			Status:    model.StatusOpen,
			Priority:  0,
			CreatedAt: now.Add(-1 * time.Hour),
			UpdatedAt: now.Add(-1 * time.Hour),
		},
		{
			ID:        "STALE-P3",
			Title:     "Stale lower priority issue",
			Status:    model.StatusOpen,
			Priority:  3,
			CreatedAt: now.Add(-35 * 24 * time.Hour),
			UpdatedAt: now.Add(-35 * 24 * time.Hour),
		},
	}

	projectDir := t.TempDir()
	beadsDir := filepath.Join(projectDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	beadsPath := filepath.Join(beadsDir, "issues.jsonl")
	if err := os.WriteFile(beadsPath, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}

	// Use deterministic Phase-1 build config for Build() comparisons so async
	// Phase-2 goroutines cannot race under heavy -race load; Phase 2 is tested
	// explicitly via WithPhase2 below.

	// Baseline snapshot before feedback.json exists.
	baseBuilder := NewSnapshotBuilder(cloneIssuesForAsync(issues)).WithBeadsPath(beadsPath)
	baseBuilder.cfg.SkipPhase2 = true
	baseBuilder.analyzer.SetNow(now)
	baseSnap := baseBuilder.Build()

	// Persist >= MinFeedbackSamples events boosting Staleness (2.0x) and reducing PriorityBoost (0.5x).
	fb := analysis.DefaultFeedbackData()
	for i := 0; i < analysis.MinFeedbackSamples; i++ {
		fb.Events = append(fb.Events, analysis.FeedbackEvent{
			IssueID:   "STALE-P3",
			Action:    "accept",
			Score:     0.6,
			Timestamp: now,
		})
	}
	fb.Adjustments = []analysis.WeightAdjustment{
		{Name: "Staleness", Adjustment: 2.0, Samples: analysis.MinFeedbackSamples, LastUpdated: now},
		{Name: "PriorityBoost", Adjustment: 0.5, Samples: analysis.MinFeedbackSamples, LastUpdated: now},
	}
	if err := fb.Save(beadsDir); err != nil {
		t.Fatalf("save feedback: %v", err)
	}

	tunedBuilder := NewSnapshotBuilder(cloneIssuesForAsync(issues)).WithBeadsPath(beadsPath)
	tunedBuilder.cfg.SkipPhase2 = true
	tunedBuilder.analyzer.SetNow(now)
	tunedSnap := tunedBuilder.Build()

	fbWeights := fb.Weights()
	explicitBuilder := NewSnapshotBuilder(cloneIssuesForAsync(issues)).WithWeights(&fbWeights)
	explicitBuilder.cfg.SkipPhase2 = true
	explicitBuilder.analyzer.SetNow(now)
	explicitSnap := explicitBuilder.Build()

	if tunedSnap.TriageScores["STALE-P3"] <= baseSnap.TriageScores["STALE-P3"] {
		t.Fatalf("expected feedback weights in Build() to boost STALE-P3 score: before=%f after=%f",
			baseSnap.TriageScores["STALE-P3"], tunedSnap.TriageScores["STALE-P3"])
	}
	for _, id := range []string{"FRESH-P0", "STALE-P3"} {
		if tunedSnap.TriageScores[id] != explicitSnap.TriageScores[id] {
			t.Fatalf("expected WithBeadsPath(%s) score %f to match explicit fb.Weights() score %f",
				id, tunedSnap.TriageScores[id], explicitSnap.TriageScores[id])
		}
	}

	// Verify WithPhase2 also preserves beadsPath and applies feedback weights.
	az := analysis.NewAnalyzer(cloneIssuesForAsync(issues))
	az.SetNow(now)
	phase2Stats := az.AnalyzeAsync(nil)
	phase2Stats.WaitForPhase2()

	phase2Insights := phase2Stats.GenerateInsights(len(issues))
	phase2Tuned := tunedSnap.WithPhase2(phase2Stats, phase2Insights, cloneIssuesForAsync(issues), az)

	azDefault := analysis.NewAnalyzer(cloneIssuesForAsync(issues))
	azDefault.SetNow(now)
	noPathBuilder := NewSnapshotBuilder(cloneIssuesForAsync(issues))
	noPathBuilder.cfg.SkipPhase2 = true
	noPathBuilder.analyzer.SetNow(now)
	phase2Default := noPathBuilder.Build().WithPhase2(phase2Stats, phase2Insights, cloneIssuesForAsync(issues), azDefault)
	if phase2Tuned.TriageScores["STALE-P3"] <= phase2Default.TriageScores["STALE-P3"] {
		t.Fatalf("expected WithPhase2() to retain beadsPath feedback weights: default=%f tuned=%f",
			phase2Default.TriageScores["STALE-P3"], phase2Tuned.TriageScores["STALE-P3"])
	}
}

func TestGitHistoricalBeadsPathIsolationAndQuitCancel(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	t.Setenv("BV_BACKGROUND_MODE", "1")
	t.Setenv("BV_NO_SAVED_CONFIG", "")

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{ID: "FRESH-P0", Title: "Fresh P0", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour)},
		{ID: "STALE-P3", Title: "Stale P3", Status: model.StatusOpen, Priority: 3, IssueType: model.TypeTask, CreatedAt: now.Add(-40 * 24 * time.Hour), UpdatedAt: now.Add(-40 * 24 * time.Hour)},
	}

	// Plant feedback.json in BOTH cwd ("./feedback.json", which filepath.Dir("git:HEAD~1")=="." would hit!)
	// AND cwd/.beads ("./.beads/feedback.json", which projectDir fallback would hit!), plus AGENTS.md in cwd.
	beadsDir := filepath.Join(cwd, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	liveBeadsPath := filepath.Join(beadsDir, "issues.jsonl")
	if err := os.WriteFile(liveBeadsPath, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "AGENTS.md"), []byte("# Unmodified AGENTS.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fb := analysis.DefaultFeedbackData()
	for i := 0; i < analysis.MinFeedbackSamples; i++ {
		fb.Events = append(fb.Events, analysis.FeedbackEvent{IssueID: "STALE-P3", Action: "accept", Score: 0.7, Timestamp: now})
	}
	fb.Adjustments = []analysis.WeightAdjustment{
		{Name: "Staleness", Adjustment: 4.0, Samples: analysis.MinFeedbackSamples, LastUpdated: now},
		{Name: "PriorityBoost", Adjustment: 0.2, Samples: analysis.MinFeedbackSamples, LastUpdated: now},
	}
	if err := fb.Save(cwd); err != nil {
		t.Fatalf("save cwd feedback.json: %v", err)
	}
	if err := fb.Save(beadsDir); err != nil {
		t.Fatalf("save .beads/feedback.json: %v", err)
	}

	// Planted negative control: live beadsPath DOES read .beads/feedback.json and dispatches CheckAgentFileCmd.
	mLive := NewModel(cloneIssuesForAsync(issues), nil, liveBeadsPath, ReadinessScope{ReferenceNow: now})
	t.Cleanup(mLive.Stop)
	if mLive.analyzer.Weights() == analysis.DefaultWeights() {
		t.Fatal("negative control failed: live beadsPath did not apply planted .beads/feedback.json weights")
	}

	// Positive observable: "git:HEAD~1" has no watcher/worker/lock, tree read-only, no CWD feedback read, no CheckAgentFileCmd.
	mGit := NewModel(cloneIssuesForAsync(issues), nil, "git:HEAD~1", ReadinessScope{ReferenceNow: now})
	t.Cleanup(mGit.Stop)
	if mGit.watcher != nil || mGit.backgroundWorker != nil || mGit.instanceLock != nil {
		t.Fatalf("expected git:HEAD~1 to skip watcher/worker/lock, got watcher=%v worker=%v lock=%v",
			mGit.watcher != nil, mGit.backgroundWorker != nil, mGit.instanceLock != nil)
	}
	if !mGit.tree.readOnly || mGit.tree.beadsDir != "" {
		t.Fatalf("expected git:HEAD~1 tree readOnly=true beadsDir=\"\", got readOnly=%v beadsDir=%q",
			mGit.tree.readOnly, mGit.tree.beadsDir)
	}
	if mGit.analyzer.Weights() != analysis.DefaultWeights() {
		t.Fatalf("git:HEAD~1 read ambient CWD feedback.json: got weights %+v, want default %+v",
			mGit.analyzer.Weights(), analysis.DefaultWeights())
	}

	// SnapshotBuilder + DataSnapshot.WithPhase2 with "git:HEAD~1" also ignore CWD feedback.json.
	gitBuilder := NewSnapshotBuilder(cloneIssuesForAsync(issues)).WithBeadsPath("git:HEAD~1")
	gitBuilder.cfg.SkipPhase2 = true
	gitBuilder.analyzer.SetNow(now)
	gitSnap := gitBuilder.Build()
	if gitBuilder.resolvedBeadsDir() != "" || gitSnap.resolvedBeadsDir() != "" {
		t.Fatalf("expected empty resolvedBeadsDir for git:HEAD~1, got builder=%q snap=%q",
			gitBuilder.resolvedBeadsDir(), gitSnap.resolvedBeadsDir())
	}
	if gitBuilder.analyzer.Weights() != analysis.DefaultWeights() {
		t.Fatalf("SnapshotBuilder(git:HEAD~1) applied CWD feedback weights: %+v", gitBuilder.analyzer.Weights())
	}
	azGit := analysis.NewAnalyzer(cloneIssuesForAsync(issues))
	azGit.SetNow(now)
	p2Stats := azGit.AnalyzeAsync(nil)
	p2Stats.WaitForPhase2()
	_ = gitSnap.WithPhase2(p2Stats, p2Stats.GenerateInsights(len(issues)), cloneIssuesForAsync(issues), azGit)
	if azGit.Weights() != analysis.DefaultWeights() {
		t.Fatalf("DataSnapshot.WithPhase2(git:HEAD~1) applied CWD feedback weights: %+v", azGit.Weights())
	}

	// Init() must not dispatch AgentFileCheckMsg for "git:HEAD~1".
	var collectMsgs func(tea.Cmd) []tea.Msg
	collectMsgs = func(cmd tea.Cmd) []tea.Msg {
		if cmd == nil {
			return nil
		}
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			var out []tea.Msg
			for _, sub := range batch {
				out = append(out, collectMsgs(sub)...)
			}
			return out
		}
		return []tea.Msg{msg}
	}
	for _, msg := range collectMsgs(mGit.Init()) {
		if _, ok := msg.(AgentFileCheckMsg); ok {
			t.Fatal("Init() dispatched CheckAgentFileCmd for historical git:HEAD~1 beadsPath")
		}
	}

	// Enter + exit time-travel must keep tree read-only for "git:HEAD~1" and write zero tree-state.json files.
	mGit.timeTravelMode = true
	mGit.tree.SetReadOnly(true)
	mGit.exitTimeTravelMode()
	if !mGit.tree.readOnly {
		t.Fatal("exitTimeTravelMode cleared tree.readOnly on git:HEAD~1 model")
	}
	u, _ := mGit.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("E")})
	mGit = u.(*Model)
	u, _ = mGit.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("X")})
	mGit = u.(*Model)
	for _, candidateState := range []string{
		filepath.Join(cwd, "tree-state.json"),
		filepath.Join(beadsDir, "tree-state.json"),
	} {
		if _, err := os.Stat(candidateState); !os.IsNotExist(err) {
			t.Fatalf("git:HEAD~1 tree wrote %s (stat err=%v)", candidateState, err)
		}
	}

	// TriggerSourceReload without sourceReload returns nil on git:HEAD~1, and Ctrl+R reports "Refresh unavailable".
	if cmd := mGit.TriggerSourceReload(); cmd != nil {
		t.Fatal("expected nil TriggerSourceReload command on git:HEAD~1 without sourceReload callback")
	}
	mGit.lastForceRefresh = time.Time{}
	uRefresh, _ := mGit.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	mGit = uRefresh.(*Model)
	if !mGit.statusIsError || mGit.statusMsg != "Refresh unavailable" {
		t.Fatalf("expected Ctrl+R on git:HEAD~1 to set statusMsg=\"Refresh unavailable\" (statusIsError=true), got msg=%q err=%v",
			mGit.statusMsg, mGit.statusIsError)
	}

	// gitRevisionFromBeadsPath strips optional :<repo-rel-path> while preserving revspec @{...} selectors,
	// and guiEditorPath rejects "git:HEAD~1:.beads/issues.jsonl" despite the .jsonl suffix.
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"git:HEAD~1:.beads/issues.jsonl", "HEAD~1"},
		{"git:HEAD@{2026-01-01}", "HEAD@{2026-01-01}"},
		{"git:HEAD@{1}", "HEAD@{1}"},
		{"git:HEAD@{2026-01-01 12:00:00}:.beads/issues.jsonl", "HEAD@{2026-01-01 12:00:00}"},
	} {
		if got := gitRevisionFromBeadsPath(tc.in); got != tc.want {
			t.Fatalf("gitRevisionFromBeadsPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	mGitQualified := NewModel(cloneIssuesForAsync(issues), nil, "git:HEAD~1:.beads/issues.jsonl", ReadinessScope{ReferenceNow: now})
	t.Cleanup(mGitQualified.Stop)
	if mGitQualified.asOfRevision != "HEAD~1" {
		t.Fatalf("expected asOfRevision=\"HEAD~1\" for git:HEAD~1:.beads/issues.jsonl, got %q", mGitQualified.asOfRevision)
	}
	if gotPath, gErr := mGitQualified.guiEditorPath(); gotPath != "" || gErr == nil || !strings.Contains(gErr.Error(), "no live JSONL text source") {
		t.Fatalf("expected guiEditorPath to reject git:HEAD~1:.beads/issues.jsonl as historical, got path=%q err=%v", gotPath, gErr)
	}

	// Transitioning a live-watcher model via SourceReloadResult{SourcePath: "git:HEAD~2"} stops watcher,
	// releases instanceLock, clears stale disk sprints, sets asOfRevision="HEAD~2", and marks tree read-only.
	sprintsRaw := `{"id":"sp-live","name":"Live Disk Sprint","start_date":"2026-06-01T00:00:00Z","end_date":"2026-06-30T00:00:00Z","bead_ids":["FRESH-P0"]}` + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "sprints.jsonl"), []byte(sprintsRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BV_BACKGROUND_MODE", "0")
	mLiveReload := NewModel(cloneIssuesForAsync(issues), nil, liveBeadsPath, ReadinessScope{ReferenceNow: now})
	t.Cleanup(mLiveReload.Stop)
	mLiveReload.reloadSprintsFromDisk(focusList)
	if mLiveReload.watcher == nil || mLiveReload.tree.readOnly || mLiveReload.instanceLock == nil || len(mLiveReload.sprints) != 1 || mLiveReload.selectedSprint == nil || mLiveReload.sprintViewText == "" {
		t.Fatalf("precondition: expected live watcher, writable tree, instanceLock, and disk sprint; got watcher=%v readOnly=%v lock=%v sprints=%d selected=%v textLen=%d",
			mLiveReload.watcher != nil, mLiveReload.tree.readOnly, mLiveReload.instanceLock != nil, len(mLiveReload.sprints), mLiveReload.selectedSprint != nil, len(mLiveReload.sprintViewText))
	}
	// Planted negative control for Ctrl+R: live model enters "Refreshing…" (not "Refresh unavailable").
	mLiveReload.lastForceRefresh = time.Time{}
	uLiveRefresh, _ := mLiveReload.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	mLiveReload = uLiveRefresh.(*Model)
	if mLiveReload.statusIsError || mLiveReload.statusMsg != "Refreshing…" {
		t.Fatalf("negative control failed: expected live Ctrl+R statusMsg=\"Refreshing…\", got msg=%q err=%v",
			mLiveReload.statusMsg, mLiveReload.statusIsError)
	}
	mLiveReload.SetSourceReload(func(context.Context) (SourceReloadResult, error) {
		return SourceReloadResult{
			Issues:        cloneIssuesForAsync(issues),
			SourcePath:    "git:HEAD~2",
			SprintsLoaded: false,
		}, nil
	})
	reloadCmd := mLiveReload.TriggerSourceReload()
	if reloadCmd == nil {
		t.Fatal("expected non-nil sourceReloadCmd")
	}
	uLive, _ := mLiveReload.Update(reloadCmd())
	mLiveReload = uLive.(*Model)
	if !mLiveReload.tree.readOnly || mLiveReload.tree.beadsDir != "" || mLiveReload.watcher != nil {
		t.Fatalf("SourceReloadResult->git:HEAD~2 left tree/watcher live: readOnly=%v beadsDir=%q watcher=%v",
			mLiveReload.tree.readOnly, mLiveReload.tree.beadsDir, mLiveReload.watcher != nil)
	}
	if mLiveReload.instanceLock != nil {
		t.Fatal("SourceReloadResult->git:HEAD~2 did not release/nil instanceLock")
	}
	if len(mLiveReload.sprints) != 0 || mLiveReload.selectedSprint != nil || mLiveReload.sprintViewText != "" {
		t.Fatalf("SourceReloadResult->git:HEAD~2 kept stale disk sprints: sprints=%d selected=%v text=%q",
			len(mLiveReload.sprints), mLiveReload.selectedSprint, mLiveReload.sprintViewText)
	}
	if mLiveReload.asOfRevision != "HEAD~2" {
		t.Fatalf("SourceReloadResult->git:HEAD~2 asOfRevision = %q, want \"HEAD~2\"", mLiveReload.asOfRevision)
	}

	// quitCommand cancels ownedAnalysis.
	if mGit.ownedAnalysis == nil || mGit.analysisCancel == nil {
		t.Fatalf("precondition: expected ownedAnalysis and analysisCancel on mGit")
	}
	_ = mGit.quitCommand()
	if mGit.ownedAnalysis != nil || mGit.analysisCancel != nil {
		t.Fatalf("quitCommand did not cancel ownedAnalysis: owned=%v cancel=%v", mGit.ownedAnalysis != nil, mGit.analysisCancel != nil)
	}
}

func TestSnapshotBuilderCandidateCountsSkipPhase2AndPinnedSnapshotReadyMsg(t *testing.T) {
	refNow := time.Date(2025, 1, 15, 12, 0, 0, 0, time.UTC)
	defer2025 := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC) // future at refNow (2025-01), past at wall-clock (2026+)

	// 1. Candidate-filtered counts on SnapshotBuilder.Build:
	// Non-candidate open blocker EXT-OPEN blocks CAND-DEP (so CAND-DEP is NOT Ready even though EXT-OPEN is outside candidateIDs!).
	scopedIssues := []model.Issue{
		{ID: "EXT-OPEN", Title: "External open blocker", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask, CreatedAt: refNow, UpdatedAt: refNow},
		{ID: "EXT-BLOCKED", Title: "External blocked", Status: model.StatusBlocked, Priority: 1, IssueType: model.TypeTask, CreatedAt: refNow, UpdatedAt: refNow},
		{ID: "EXT-CLOSED", Title: "External closed", Status: model.StatusClosed, Priority: 2, IssueType: model.TypeTask, CreatedAt: refNow, UpdatedAt: refNow},
		{ID: "CAND-READY", Title: "Candidate ready", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: refNow, UpdatedAt: refNow},
		{
			ID: "CAND-DEP", Title: "Candidate blocked by external", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: refNow, UpdatedAt: refNow,
			Dependencies: []*model.Dependency{{IssueID: "CAND-DEP", DependsOnID: "EXT-OPEN", Type: model.DepBlocks}},
		},
		{ID: "CAND-BLK-STATUS", Title: "Candidate status blocked", Status: model.StatusBlocked, Priority: 2, IssueType: model.TypeTask, CreatedAt: refNow, UpdatedAt: refNow},
		{ID: "CAND-CLOSED", Title: "Candidate closed", Status: model.StatusClosed, Priority: 2, IssueType: model.TypeTask, CreatedAt: refNow, UpdatedAt: refNow},
	}
	auth := model.NewReadinessIndex(scopedIssues)
	cands := map[string]bool{
		"CAND-READY":      true,
		"CAND-DEP":        true,
		"CAND-BLK-STATUS": true,
		"CAND-CLOSED":     true,
	}

	sbScoped := NewSnapshotBuilder(cloneIssuesForAsync(scopedIssues), auth)
	sbScoped.cfg.SkipPhase2 = true
	sbScoped.analyzer.SetNow(refNow)
	sbScoped.analyzer.SetReadinessScope(auth, cands)
	snapScoped := sbScoped.Build()
	// Candidates: 3 open (CAND-READY, CAND-DEP, CAND-BLK-STATUS), 1 ready (CAND-READY; CAND-DEP is blocked by EXT-OPEN and CAND-BLK-STATUS is blocked), 1 status-blocked, 1 closed.
	if snapScoped.CountOpen != 3 || snapScoped.CountReady != 1 || snapScoped.CountBlocked != 1 || snapScoped.CountClosed != 1 {
		t.Fatalf("scoped SnapshotBuilder counts = (open=%d ready=%d blocked=%d closed=%d), want (3, 1, 1, 1)",
			snapScoped.CountOpen, snapScoped.CountReady, snapScoped.CountBlocked, snapScoped.CountClosed)
	}

	// Planted negative control: unscoped SnapshotBuilder includes EXT-* issues in counts (open=5, ready=2, blocked=2, closed=2).
	sbUnscoped := NewSnapshotBuilder(cloneIssuesForAsync(scopedIssues), auth)
	sbUnscoped.cfg.SkipPhase2 = true
	sbUnscoped.analyzer.SetNow(refNow)
	snapUnscoped := sbUnscoped.Build()
	if snapUnscoped.CountOpen != 5 || snapUnscoped.CountReady != 2 || snapUnscoped.CountBlocked != 2 || snapUnscoped.CountClosed != 2 {
		t.Fatalf("unscoped SnapshotBuilder counts = (open=%d ready=%d blocked=%d closed=%d), want (5, 2, 2, 2)",
			snapUnscoped.CountOpen, snapUnscoped.CountReady, snapUnscoped.CountBlocked, snapUnscoped.CountClosed)
	}

	// 2. SkipPhase2 disables KCore, Articulation, and Slack (vs full build positive control where B is an articulation point).
	chain := []model.Issue{
		{ID: "A", Title: "Root", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask},
		{ID: "B", Title: "Bridge", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Dependencies: []*model.Dependency{{IssueID: "B", DependsOnID: "A", Type: model.DepBlocks}}},
		{ID: "C", Title: "Leaf", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Dependencies: []*model.Dependency{{IssueID: "C", DependsOnID: "B", Type: model.DepBlocks}}},
	}
	skipCfg := snapshotBuildConfigDefault()
	skipCfg.SkipPhase2 = true
	snapSkip := NewSnapshotBuilder(cloneIssuesForAsync(chain)).WithBuildConfig(skipCfg).Build()
	snapSkip.Analysis.WaitForPhase2()
	if len(snapSkip.Analysis.CoreNumber()) != 0 || len(snapSkip.Analysis.ArticulationPoints()) != 0 || len(snapSkip.Analysis.Slack()) != 0 {
		t.Fatalf("SkipPhase2 computed KCore/Articulation/Slack: kcore=%v art=%v slack=%v",
			snapSkip.Analysis.CoreNumber(), snapSkip.Analysis.ArticulationPoints(), snapSkip.Analysis.Slack())
	}

	// Planted control: full build computes non-empty KCore, ArticulationPoints (containing B), and Slack.
	snapFull := NewSnapshotBuilder(cloneIssuesForAsync(chain)).Build()
	snapFull.Analysis.WaitForPhase2()
	if len(snapFull.Analysis.CoreNumber()) == 0 || len(snapFull.Analysis.ArticulationPoints()) == 0 || len(snapFull.Analysis.Slack()) == 0 {
		t.Fatalf("full build failed to populate KCore/Articulation/Slack: kcore=%v art=%v slack=%v",
			snapFull.Analysis.CoreNumber(), snapFull.Analysis.ArticulationPoints(), snapFull.Analysis.Slack())
	}

	// 3. SnapshotReadyMsg with non-zero Model.referenceNow bypasses fastDefaultView so list items & ready counts use referenceNow.
	deferredAt2025 := []model.Issue{
		{
			ID: "DEF-2025", Title: "Deferred in early 2025", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask,
			DeferUntil: &defer2025, CreatedAt: refNow.Add(-6 * time.Hour), UpdatedAt: refNow.Add(-time.Hour),
		},
	}
	// Build snapshot at wall-clock time (2026+), where defer2025 is in the past and staleness is saturated at 30+ days.
	wallBuilder := NewSnapshotBuilder(cloneIssuesForAsync(deferredAt2025))
	wallBuilder.cfg.SkipPhase2 = true
	wallSnap := wallBuilder.Build()
	wallSnapScore := wallSnap.TriageScores["DEF-2025"]
	if wallSnapScore <= 0 || wallSnap.CountReady != 1 {
		t.Fatalf("precondition: expected wall-clock snapshot TriageScore > 0 and CountReady == 1, got score=%f ready=%d",
			wallSnapScore, wallSnap.CountReady)
	}

	mPinned := NewModel(cloneIssuesForAsync(deferredAt2025), nil, "", ReadinessScope{ReferenceNow: refNow})
	t.Cleanup(mPinned.Stop)
	uPinned, _ := mPinned.Update(SnapshotReadyMsg{Snapshot: wallSnap})
	mPinned = uPinned.(*Model)
	pinnedItem := mPinned.list.Items()[0].(IssueItem)
	if mPinned.countReady != 0 || pinnedItem.TriageScore >= wallSnapScore {
		t.Fatalf("expected non-zero ReferenceNow to bypass fastDefaultView (countReady=0, score < wallSnap %f), got ready=%d score=%f",
			wallSnapScore, mPinned.countReady, pinnedItem.TriageScore)
	}

	// Planted negative control: wall-clock Model (zero ReferenceNow) takes fastDefaultView and retains wallSnap's exact TriageScore & CountReady.
	mWall := NewModel(cloneIssuesForAsync(deferredAt2025), nil, "")
	t.Cleanup(mWall.Stop)
	uWall, _ := mWall.Update(SnapshotReadyMsg{Snapshot: wallSnap})
	mWall = uWall.(*Model)
	wallItem := mWall.list.Items()[0].(IssueItem)
	if mWall.countReady != 1 || wallItem.TriageScore != wallSnapScore {
		t.Fatalf("negative control failed: zero ReferenceNow model did not take fastDefaultView (ready=%d score=%f want=%f)",
			mWall.countReady, wallItem.TriageScore, wallSnapScore)
	}
}

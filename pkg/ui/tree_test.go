package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/correlation"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func newTreeTestTheme() Theme {
	return DefaultTheme(lipgloss.NewRenderer(nil))
}

func newTreeListTestModel(t *testing.T, width int) *Model {
	t.Helper()
	t.Setenv("BV_NO_SAVED_CONFIG", "1")
	issues := []model.Issue{
		{ID: "epic", Title: "Parent epic", Status: model.StatusOpen, IssueType: model.TypeEpic, Priority: 0, Description: "epic-description"},
		{ID: "alpha", Title: "Alpha searchneedle", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 2, Labels: []string{"api"},
			Description:  "alpha-description\n\n" + strings.Repeat("Long description paragraph.\n\n", 70),
			Dependencies: []*model.Dependency{{IssueID: "alpha", DependsOnID: "epic", Type: model.DepParentChild}}},
		{ID: "beta", Title: "Beta task", Status: model.StatusClosed, IssueType: model.TypeTask, Priority: 1, Labels: []string{"ui"},
			Description: "beta-description", Dependencies: []*model.Dependency{{IssueID: "beta", DependsOnID: "epic", Type: model.DepParentChild}}},
	}
	m := NewModel(issues, nil, "")
	t.Cleanup(func() { m.Stop() })
	m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
	return m
}

func assertTreeListMembership(t *testing.T, m *Model) {
	t.Helper()
	items := m.list.VisibleItems()
	if m.list.FilterState() == list.Unfiltered && m.recipeGroupingActive() {
		items = m.recipeListItems
	}
	ids := make(map[string]bool)
	for _, raw := range items {
		if item, ok := raw.(IssueItem); ok {
			ids[item.Issue.ID] = true
		}
	}
	if len(m.tree.issueMap) != len(ids) {
		t.Fatalf("tree has %d issues, list has %d", len(m.tree.issueMap), len(ids))
	}
	for id := range ids {
		if m.tree.issueMap[id] == nil {
			t.Fatalf("list issue %s is missing from tree", id)
		}
	}
}

func TestTreeListIsMainListAndHidesDetailsOnEveryEntry(t *testing.T) {
	m := newTreeListTestModel(t, 160)
	m.selectVisibleListItemByID("alpha")
	if !m.isSplitView {
		t.Fatal("positive control should start in the normal split list")
	}
	for range 2 {
		m.Update(keyMsg("E"))
		if !m.treeList || m.focused != focusList || m.isSplitView || m.showDetails ||
			m.tree.GetSelectedID() != "alpha" {
			t.Fatal("E must change the main list renderer, hide details, and preserve selection")
		}
		m.Update(keyMsg("tab"))
		if m.focused != focusDetail || !m.isSplitView || !m.treeDetailsEnabled {
			t.Fatal("the legacy Tree Tab command must open hidden details")
		}
		m.Update(keyMsg("\\")) // Hide again; backslash remains an independent toggle.
		m.Update(keyMsg("\\"))
		if !m.isSplitView || !strings.Contains(m.viewportContent, "alpha-description") {
			t.Fatal("backslash must show the selected tree issue in normal split details")
		}
		m.Update(keyMsg("tab"))
		m.Update(keyMsg("j"))
		if m.focused != focusDetail || m.viewport.YOffset == 0 || m.tree.GetSelectedID() != "alpha" {
			t.Fatal("details should scroll independently through the normal detail handler")
		}
		m.Update(keyMsg("E"))
		if m.treeList || !m.isSplitView || m.selectedListIssueID(false, "") != "alpha" {
			t.Fatal("returning to flat list must restore its split layout and selection")
		}
	}
}

func TestTreeListAltKeysAreContextual(t *testing.T) {
	m := newTreeListTestModel(t, 160)
	m.Update(keyMsg("E"))
	m.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	if m.tree.issueMap["epic"].Expanded || m.treeDetailsEnabled {
		t.Fatal("Tree Alt+Enter must collapse the branch, not open details")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'l'}})
	if !m.tree.issueMap["epic"].Expanded || m.showLabelPicker {
		t.Fatal("Tree Alt+l must expand the branch, not open labels")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'l'}})
	childID := m.tree.GetSelectedID()
	if childID == "epic" {
		t.Fatal("Tree Alt+l must navigate into an expanded branch")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'h'}})
	if m.tree.GetSelectedID() != "epic" || m.isHistoryView {
		t.Fatal("Tree Alt+h must navigate to parent, not History")
	}
	m.Update(keyMsg("Z"))
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'o'}})
	if !m.tree.issueMap["epic"].Expanded || m.currentFilter != "all" {
		t.Fatal("Tree Alt+o must expand all, not change the open filter")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'b'}})
	if m.tree.Mode() != TreeModeBlocking || m.isBoardView {
		t.Fatal("Tree Alt+b must cycle relationships, not open Board")
	}
	m.Update(keyMsg("m"))
	if m.tree.Mode() != TreeModeHierarchy {
		t.Fatal("Tree m alias must retain relationship switching")
	}
	m.Update(keyMsg("esc"))
	if m.treeList || m.focused != focusList || m.showQuitConfirm {
		t.Fatal("Tree Esc must return to the flat list")
	}
	m.Update(keyMsg("l"))
	if !m.showLabelPicker {
		t.Fatal("flat l must still open labels")
	}
}

func TestTreeListTabAndSharedActionsKeepTheirKeys(t *testing.T) {
	for _, width := range []int{80, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			m := newTreeListTestModel(t, width)
			m.Update(keyMsg("E"))
			m.Update(keyMsg("tab"))
			if !m.treeDetailsEnabled || m.focused != focusDetail ||
				m.isSplitView != (width == 160) || m.showDetails != (width == 80) ||
				!strings.Contains(m.viewportContent, "epic-description") {
				t.Fatal("Tree Tab must open responsive details for the selected row")
			}
			m.Update(keyMsg("tab"))
			if m.focused != focusList || m.showDetails {
				t.Fatal("Tab from details must return to the tree")
			}
			m.Update(keyMsg("o"))
			if m.currentFilter != "open" {
				t.Fatal("Tree o must retain the shared open filter")
			}
			m.Update(keyMsg("l"))
			if !m.showLabelPicker {
				t.Fatal("Tree l must retain shared labels")
			}
			m.Update(keyMsg("esc"))
			m.Update(keyMsg("b"))
			if !m.isBoardView || m.focused != focusBoard {
				t.Fatal("Tree b must open Board")
			}
			m.Update(keyMsg("esc"))
			priorPreset := m.semanticHybridPreset
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'p'}})
			preset := m.semanticHybridPreset
			if preset == priorPreset {
				t.Fatal("Tree Alt+p must preserve access to hybrid presets")
			}
			m.Update(keyMsg("E")) // Restore flat list; its Alt+h keeps the preset action.
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'h'}})
			if m.semanticHybridPreset == preset || m.isHistoryView {
				t.Fatal("flat Alt+h must remain the hybrid preset command")
			}
			m.Update(keyMsg("E"))
			m.Update(keyMsg("h"))
			if !m.isHistoryView || m.focused != focusHistory {
				t.Fatal("Tree h must open History")
			}
		})
	}
}

func TestTreeListAltGAndSharedGraphKey(t *testing.T) {
	m := newTreeListTestModel(t, 160)
	m.Update(keyMsg("E"))
	first := m.tree.GetSelectedID()
	m.Update(keyMsg("G"))
	if m.tree.GetSelectedID() == first {
		t.Fatal("positive control must navigate away from first row")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'g'}})
	if m.isGraphView || m.tree.GetSelectedID() != first {
		t.Fatal("Tree Alt+g must jump to start without opening Graph")
	}
	m.Update(comboTickMsg{key: "g"})
	if m.isGraphView {
		t.Fatal("Alt+g must not start a pending graph combo")
	}
	m.Update(keyMsg("?"))
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'b'}})
	m.Update(keyMsg("esc"))
	if m.tree.Mode() != TreeModeHierarchy {
		t.Fatal("help must own input before the Tree Alt bindings")
	}
	m.Update(keyMsg("g"))
	if !m.isGraphView {
		t.Fatal("plain g must still open Graph immediately")
	}
}

func TestTreeListAltKeysDoNotStealSearchInput(t *testing.T) {
	m := newTreeListTestModel(t, 160)
	m.Update(keyMsg("E"))
	m.Update(keyMsg("/"))
	for _, key := range "hlobg" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{key}})
	}
	if m.list.FilterInput.Value() != "hlobg" || m.list.FilterState() != list.Filtering {
		t.Fatal("Tree navigation must not steal ordinary search text")
	}
	preset := m.semanticHybridPreset
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'h'}})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'b'}})
	if m.tree.Mode() != TreeModeHierarchy || m.semanticHybridPreset != preset || m.isBoardView || m.isHistoryView {
		t.Fatal("Tree Alt keys must not execute navigation or preset actions during search input")
	}
	m.Update(keyMsg("enter"))
	if !m.treeList || m.treeDetailsEnabled || m.isGraphView {
		t.Fatal("Enter while filtering must accept search rather than opening details")
	}
}

func TestTreeListAltNavigationRequiresTreePaneFocus(t *testing.T) {
	for _, width := range []int{80, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			m := newTreeListTestModel(t, width)
			m.Update(keyMsg("E"))
			m.Update(keyMsg("enter"))
			if m.focused != focusDetail {
				t.Fatal("positive control must focus issue details")
			}
			selected, expanded, mode := m.tree.GetSelectedID(), m.tree.issueMap["epic"].Expanded, m.tree.Mode()
			for _, key := range []rune{'h', 'l', 'o', 'b', 'g'} {
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{key}})
			}
			m.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
			if m.focused != focusDetail || m.tree.GetSelectedID() != selected ||
				m.tree.issueMap["epic"].Expanded != expanded || m.tree.Mode() != mode {
				t.Fatal("Tree Alt bindings must not navigate or mutate branches from details")
			}
			m.Update(keyMsg("E"))
			if m.treeList {
				t.Fatal("positive control must restore the flat list")
			}
			for _, key := range []rune{'l', 'o', 'b', 'g'} {
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{key}})
			}
			m.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
			if m.treeList || m.tree.GetSelectedID() != selected || m.tree.Mode() != mode {
				t.Fatal("Tree Alt bindings must not enable or change the tree from the flat presentation")
			}
		})
	}
}

func TestTreeListPageKeysOwnNavigationWithSidebar(t *testing.T) {
	m := newTreeListTestModel(t, 160)
	m.Update(keyMsg("E"))
	m.Update(keyMsg(";"))
	if !m.sidebarVisible() {
		t.Fatal("positive control must show the shortcuts sidebar")
	}
	first := m.tree.GetSelectedID()
	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.tree.GetSelectedID() == first || m.shortcutsSidebar.scrollOffset != 0 {
		t.Fatal("Tree PageDown must navigate rows, not scroll the sidebar")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if m.tree.GetSelectedID() != first || m.shortcutsSidebar.scrollOffset != 0 {
		t.Fatal("Tree PageUp must navigate back without scrolling the sidebar")
	}
}

func TestTreeListRestoresFlatFullScreenDetails(t *testing.T) {
	m := newTreeListTestModel(t, 80)
	m.selectVisibleListItemByID("alpha")
	m.Update(keyMsg("enter"))
	if !m.showDetails || m.focused != focusDetail {
		t.Fatal("positive control must have full-screen flat-list details")
	}
	m.Update(keyMsg("E"))
	if !m.treeList || m.showDetails || m.isSplitView || m.focused != focusList {
		t.Fatal("entering the tree must hide even previously full-screen details")
	}
	m.Update(keyMsg("E"))
	if m.treeList || !m.showDetails || m.focused != focusDetail ||
		!strings.Contains(m.viewportContent, "alpha-description") {
		t.Fatal("returning must restore the flat list's full-screen details and selected issue")
	}
}

func TestTreeListCrossViewDetailsPolicy(t *testing.T) {
	views := []struct {
		name  string
		enter func(*Model) string
	}{
		{"board", func(m *Model) string {
			m.Update(keyMsg("b"))
			return m.board.SelectedIssue().ID
		}},
		{"actionable", func(m *Model) string {
			m.Update(keyMsg("a"))
			return m.actionableView.SelectedIssueID()
		}},
		{"graph", func(m *Model) string {
			m.Update(keyMsg("g"))
			return m.graphView.SelectedIssue().ID
		}},
		{"insights", func(m *Model) string {
			m.Update(keyMsg("i"))
			return m.insightsPanel.SelectedIssueID()
		}},
		{"history", func(m *Model) string {
			makeHistoryReportCurrent(m, &correlation.HistoryReport{
				Histories: map[string]correlation.BeadHistory{
					"alpha": {
						BeadID: "alpha", Title: "Alpha searchneedle", Status: "open",
						Commits: []correlation.CorrelatedCommit{{SHA: "1234567", Confidence: 1}},
					},
				},
			})
			m.Update(keyMsg("h"))
			return m.historyView.SelectedBeadID()
		}},
		{"sprint", func(m *Model) string {
			m.SetSprints([]model.Sprint{{ID: "sprint", BeadIDs: []string{"alpha"}}})
			m.isSprintView, m.focused = true, focusSprint
			return "alpha"
		}},
	}
	for _, width := range []int{80, 160} {
		for _, tree := range []bool{false, true} {
			for _, view := range views {
				t.Run(fmt.Sprintf("%s/width=%d/tree=%v", view.name, width, tree), func(t *testing.T) {
					m := newTreeListTestModel(t, width)
					if tree {
						m.Update(keyMsg("E"))
					}
					target := view.enter(m)
					if target == "" {
						t.Fatal("positive control: secondary view must select an issue")
					}
					m.Update(keyMsg("enter"))
					if m.focused != focusDetail || m.treeList != tree ||
						m.isSplitView != (width == 160) || m.showDetails != (width == 80) ||
						m.selectedIssueIDForEditor() != target ||
						!strings.Contains(m.viewportContent, target+"-description") {
						t.Fatalf("cross-view jump must open current issue with responsive details: focus=%v split=%v full=%v target=%q selected=%q",
							m.focused, m.isSplitView, m.showDetails, target, m.selectedIssueIDForEditor())
					}
					if tree {
						if !m.treeDetailsEnabled {
							t.Fatal("opening tree details must enable Tab navigation")
						}
						m.Update(keyMsg("tab"))
						if m.focused != focusList || (width == 80 && m.showDetails) ||
							m.tree.GetSelectedID() != target {
							t.Fatal("Tab must return from details to the same tree selection")
						}
					}
				})
			}
		}
	}
}

func TestTreeListFilteringPreservesHiddenBranchState(t *testing.T) {
	for _, mode := range []TreeViewMode{TreeModeHierarchy, TreeModeBlocking} {
		for _, action := range []string{" ", "left", "Z", "X"} {
			t.Run(fmt.Sprintf("mode=%d/action=%q", mode, action), func(t *testing.T) {
				t.Setenv("BV_NO_SAVED_CONFIG", "1")
				depType := model.DepParentChild
				if mode == TreeModeBlocking {
					depType = model.DepBlocks
				}
				issues := []model.Issue{
					{ID: "a", Title: "branch-a", Status: model.StatusOpen},
					{ID: "a-child", Title: "branch-a child", Status: model.StatusOpen,
						Dependencies: []*model.Dependency{{IssueID: "a-child", DependsOnID: "a", Type: depType}}},
					{ID: "b", Title: "branch-b", Status: model.StatusOpen},
					{ID: "b-child", Title: "branch-b child", Status: model.StatusOpen,
						Dependencies: []*model.Dependency{{IssueID: "b-child", DependsOnID: "b", Type: depType}}},
				}
				m := NewModel(issues, nil, "")
				t.Cleanup(func() { m.Stop() })
				m.tree.SetBeadsDir(t.TempDir())
				t.Setenv("BV_NO_SAVED_CONFIG", "")
				m.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
				m.Update(keyMsg("E"))
				if mode == TreeModeBlocking {
					m.Update(keyMsg("m"))
				}
				m.selectVisibleListItemByID("a")
				m.Update(nil)
				m.Update(keyMsg(" "))
				if m.tree.issueMap["a"].Expanded {
					t.Fatal("positive control must collapse branch a")
				}
				m.list.SetFilterText("branch-b")
				m.Update(nil)
				if m.tree.issueMap["a"] != nil {
					t.Fatal("positive control: branch a must be absent during filtering")
				}
				m.selectVisibleListItemByID("b")
				m.Update(nil)
				if action == "X" {
					// Return b to its default after an explicit collapse; the old
					// override must be removed without erasing hidden a's override.
					m.Update(keyMsg("Z"))
				}
				m.Update(keyMsg(action))
				wantBExpanded := action == "X"
				if mode == TreeModeHierarchy {
					if _, err := os.ReadFile(TreeStatePath(m.tree.beadsDir)); err != nil {
						t.Fatalf("positive control: hierarchy state must be persisted: %v", err)
					}
					reloaded := NewTreeModel(newTreeTestTheme())
					reloaded.SetBeadsDir(m.tree.beadsDir)
					reloaded.Build(issues)
					if reloaded.issueMap["a"].Expanded || reloaded.issueMap["b"].Expanded != wantBExpanded {
						t.Fatal("persisted state must retain hidden branches and update visible branches")
					}
				}
				m.list.ResetFilter()
				m.Update(nil)
				if m.tree.issueMap["a"].Expanded || m.tree.issueMap["b"].Expanded != wantBExpanded {
					t.Fatal("clearing search must retain both hidden and visible branch state")
				}
			})
		}
	}
}

func TestTreeListSharesFiltersSearchAndSort(t *testing.T) {
	m := newTreeListTestModel(t, 160)
	m.Update(keyMsg("E"))
	for _, filterKey := range []string{"c", "o", "r"} {
		m.Update(keyMsg(filterKey))
		if !m.treeList || m.focused != focusList {
			t.Fatalf("filter %s left tree presentation", filterKey)
		}
		assertTreeListMembership(t, m)
	}
	m.SetFilter("all")
	m.Update(keyMsg("s"))
	assertTreeListMembership(t, m)
	// Shared sorting orders roots and siblings, not the structural parent link.
	order := make(map[string]int)
	for i, raw := range m.list.VisibleItems() {
		if item, ok := raw.(IssueItem); ok {
			order[item.Issue.ID] = i
		}
	}
	children := m.tree.issueMap["epic"].Children
	if len(children) != 2 || order[children[0].Issue.ID] > order[children[1].Issue.ID] {
		t.Fatal("tree siblings did not follow main list sorting")
	}
	m.Update(keyMsg("/"))
	if m.list.FilterState() != list.Filtering {
		t.Fatal("the normal list search must remain accessible")
	}
	// Complete the real bubbles filter synchronously, as programmatic shared
	// filters do; tree projection must use its matches, not its own search.
	m.list.SetFilterText("searchneedle")
	m.Update(nil)
	assertTreeListMembership(t, m)
	if len(m.tree.issueMap) != 1 || m.tree.GetSelectedID() != "alpha" ||
		m.tree.roots[0].Issue.ID != "alpha" {
		t.Fatal("a filtered-out parent must not reappear; the matching child becomes a root")
	}
	m.Update(keyMsg("E"))
	if m.list.FilterInput.Value() != "searchneedle" || len(m.list.VisibleItems()) != 1 {
		t.Fatal("switching presentation lost the shared search query")
	}
	m.Update(keyMsg("E"))
	m.Update(keyMsg("m"))
	assertTreeListMembership(t, m)
	if m.tree.Mode() != TreeModeBlocking {
		t.Fatal("m must select blocking-chain rendering without losing isolated matches")
	}
}

func TestTreeListKeepsCommonActionsAndNavigation(t *testing.T) {
	m := newTreeListTestModel(t, 160)
	m.Update(keyMsg("E"))
	m.Update(keyMsg(" "))
	if m.tree.issueMap["epic"].Expanded {
		t.Fatal("Space must collapse the selected branch")
	}
	m.Update(keyMsg("right"))
	m.Update(keyMsg("j"))
	selected := m.tree.GetSelectedID()
	if selected == "epic" || m.selectedIssueIDForEditor() != selected ||
		m.selectedIssueForAction().ID != selected {
		t.Fatal("common issue actions must use the selected tree row")
	}
	m.Update(keyMsg("W"))
	if !m.listWhatIfBatchSet[selected] {
		t.Fatal("the normal list batch action must remain available")
	}
	m.Update(keyMsg("l"))
	if !m.showLabelPicker {
		t.Fatal("Tree l must retain the common label-filter command")
	}
	m.Update(keyMsg("esc"))
	if m.focused != focusList || !m.treeList {
		t.Fatal("closing a picker must return to the same tree presentation")
	}
}

func TestTreeListNarrowDetailsAndResize(t *testing.T) {
	m := newTreeListTestModel(t, 80)
	m.Update(keyMsg("E"))
	m.tree.SelectByID("alpha")
	m.Update(keyMsg("\\"))
	if m.focused != focusDetail || !m.showDetails {
		t.Fatal("backslash must show full-screen details on narrow terminals")
	}
	m.Update(keyMsg("tab"))
	if m.focused != focusList || m.showDetails || m.tree.GetSelectedID() != "alpha" {
		t.Fatal("Tab should return to the same tree")
	}
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
	if !m.isSplitView || !m.treeList || m.tree.GetSelectedID() != "alpha" {
		t.Fatal("resize must retain enabled details and tree selection")
	}
	m.Update(keyMsg("\\"))
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 30})
	if m.isSplitView || m.showDetails {
		t.Fatal("resize must not implicitly re-enable hidden tree details")
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(keyMsg("tab"))
	m.Update(keyMsg("esc"))
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
	if m.isSplitView || m.showDetails || m.treeDetailsEnabled {
		t.Fatal("closing full-screen details must not leave a latent enable on resize")
	}
	m.Update(keyMsg("\\"))
	if !m.isSplitView {
		t.Fatal("the first backslash after closing details should show them")
	}
}

func TestTreeListReloadSelectionAndEmptyDetails(t *testing.T) {
	m := newTreeListTestModel(t, 160)
	m.Update(keyMsg("E"))
	m.tree.SelectByID("alpha")
	m.Update(keyMsg("\\"))
	changed := cloneIssuesForAsync(m.issues)
	for i := range changed {
		if changed[i].ID == "alpha" {
			changed[i].Description = "fresh-description-marker"
		}
	}
	m.Update(SnapshotReadyMsg{Snapshot: NewSnapshotBuilder(changed).WithSkipSourceDiff(true).Build()})
	if !m.treeList || m.tree.GetSelectedID() != "alpha" ||
		!strings.Contains(m.viewportContent, "fresh-description-marker") {
		t.Fatal("snapshot reload must update the selected tree issue's details")
	}
	m.Update(SnapshotReadyMsg{Snapshot: NewSnapshotBuilder(nil).WithSkipSourceDiff(true).Build()})
	if m.tree.SelectedIssue() != nil || strings.Contains(m.viewportContent, "fresh-description-marker") ||
		!strings.Contains(m.viewportContent, "No issues selected") {
		t.Fatal("an empty snapshot must not retain stale details or selection")
	}
}

func TestTreeListExplicitJumpAndIsolatedModeSelection(t *testing.T) {
	t.Setenv("BV_NO_SAVED_CONFIG", "1")
	m := NewModel([]model.Issue{
		{ID: "root", Title: "Root", Status: model.StatusOpen, Priority: 0, Description: "root-description"},
		{ID: "blocked", Title: "searchneedle", Status: model.StatusOpen, Priority: 1,
			Dependencies: []*model.Dependency{{IssueID: "blocked", DependsOnID: "root", Type: model.DepBlocks}}},
		{ID: "isolated", Title: "Isolated", Status: model.StatusOpen, Priority: 2},
	}, nil, "")
	t.Cleanup(func() { m.Stop() })
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
	m.Update(keyMsg("E"))
	m.list.SetFilterText("searchneedle")
	m.Update(nil)
	m.Update(keyMsg("\\"))
	m.Update(keyMsg("tab"))
	m.Update(keyMsg("B"))
	if m.tree.GetSelectedID() != "root" || m.selectedIssueIDForEditor() != "root" ||
		!strings.Contains(m.viewportContent, "root-description") {
		t.Fatal("an explicit root-blocker jump must outrank preserving the former filtered tree selection")
	}
	m.Update(keyMsg("tab"))
	m.selectVisibleListItemByID("isolated")
	m.Update(nil)
	m.Update(keyMsg("m"))
	if m.tree.Mode() != TreeModeBlocking || m.tree.GetSelectedID() != "isolated" {
		t.Fatal("changing relationship mode must retain a still-matching isolated selection")
	}
	assertTreeListMembership(t, m)
}

func TestTreeListTabRefreshesNarrowDetailsAfterNavigation(t *testing.T) {
	m := newTreeListTestModel(t, 80)
	m.Update(keyMsg("E"))
	m.Update(keyMsg("\\"))
	m.Update(keyMsg("tab"))
	m.Update(keyMsg("j"))
	selected := m.tree.GetSelectedID()
	if selected == "epic" {
		t.Fatal("positive control must navigate to a different issue")
	}
	m.Update(keyMsg("tab"))
	if !m.showDetails || m.focused != focusDetail ||
		!strings.Contains(m.viewportContent, selected+"-description") {
		t.Fatal("Tab must render the current tree selection, not the previously opened details")
	}
}

func TestTreeListTabPreservesDetailScroll(t *testing.T) {
	for _, width := range []int{80, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			m := newTreeListTestModel(t, width)
			m.selectVisibleListItemByID("alpha")
			m.Update(keyMsg("E"))
			m.Update(keyMsg("tab"))
			m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
			offset := m.viewport.YOffset
			if offset == 0 {
				t.Fatal("positive control must scroll long issue details")
			}
			m.Update(keyMsg("tab"))
			m.Update(keyMsg("tab"))
			if m.focused != focusDetail || m.viewport.YOffset != offset {
				t.Fatalf("Tab back to the same details must preserve scroll: got %d, want %d", m.viewport.YOffset, offset)
			}
			m.Update(keyMsg("tab"))
			m.Update(keyMsg("home"))
			m.Update(keyMsg("tab"))
			if m.viewport.YOffset != 0 || !strings.Contains(m.viewportContent, "epic-description") {
				t.Fatal("Tab to a newly selected issue must show its details from the top")
			}
		})
	}
}

func TestTreeListPreservesEnrichedSearchItem(t *testing.T) {
	m := newTreeListTestModel(t, 160)
	m.Update(keyMsg("E"))
	m.list.SetFilterText("searchneedle")
	m.Update(nil)
	items := append([]list.Item(nil), m.list.Items()...)
	for i, raw := range items {
		item := raw.(IssueItem)
		if item.Issue.ID == "alpha" {
			item.SearchScoreSet = true
			item.SearchScore, item.SearchTextScore = 0.83, 0.71
			item.SearchComponents = map[string]float64{"priority": 0.52}
			items[i] = item
		}
	}
	m.replaceListPresentation(items, "alpha")
	m.semanticSearchEnabled, m.semanticHybridEnabled = true, true
	m.syncTreeList()
	m.updateViewportContent()
	item := m.selectedIssueListItem().(IssueItem)
	if !item.SearchScoreSet || item.SearchScore != 0.83 || item.SearchTextScore != 0.71 ||
		item.SearchComponents["priority"] != 0.52 {
		t.Fatal("tree selection must preserve the main list's enriched IssueItem")
	}
	for _, text := range []string{"Search Scores", "0.830", "0.710", "priority", "0.520"} {
		if !strings.Contains(ansi.Strip(m.viewportContent), text) {
			t.Fatalf("tree details lost shared search field %q:\n%s", text, ansi.Strip(m.viewportContent))
		}
	}
}

func TestTreeListResizeUnderHelpPreservesDetailsFocus(t *testing.T) {
	m := newTreeListTestModel(t, 80)
	m.Update(keyMsg("E"))
	m.Update(keyMsg("\\"))
	selected := m.tree.GetSelectedID()
	m.Update(keyMsg("?"))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 32})
	m.Update(keyMsg("esc"))
	if !m.treeList || m.focused != focusDetail || !m.showDetails ||
		m.tree.GetSelectedID() != selected {
		t.Fatal("resizing below help must restore the underlying tree detail pane")
	}
}

func TestTreeListDetailsTogglePreservesScrolledFilteredTree(t *testing.T) {
	m := newTreeListTestModel(t, 160)
	extras := cloneIssuesForAsync(m.issues)
	for i := 0; i < 50; i++ {
		extras = append(extras, model.Issue{ID: fmt.Sprintf("extra-%02d", i), Title: "Extra matching task", Status: model.StatusOpen})
	}
	m.Update(SnapshotReadyMsg{Snapshot: NewSnapshotBuilder(extras).WithSkipSourceDiff(true).Build()})
	m.list.SetFilterText("Extra")
	m.Update(nil)
	m.Update(keyMsg("E"))
	m.tree.SelectByID("extra-35")
	offset := m.tree.GetViewportOffset()
	for range 4 {
		m.Update(keyMsg("\\"))
		m.View()
		if m.tree.GetSelectedID() != "extra-35" || m.tree.GetViewportOffset() != offset {
			t.Fatal("details toggle must preserve selection and scroll even in a filtered tree")
		}
	}
}

// TestTreeBuildEmpty verifies Build() handles empty issues slice
func TestTreeBuildEmpty(t *testing.T) {
	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(nil)

	if !tree.IsBuilt() {
		t.Error("expected tree to be marked as built")
	}
	if tree.RootCount() != 0 {
		t.Errorf("expected 0 roots, got %d", tree.RootCount())
	}
	if tree.NodeCount() != 0 {
		t.Errorf("expected 0 nodes, got %d", tree.NodeCount())
	}
}

// TestTreeBuildNoHierarchy verifies all issues become roots when no parent-child deps
func TestTreeBuildNoHierarchy(t *testing.T) {
	issues := []model.Issue{
		{ID: "bv-1", Title: "Task 1", Priority: 1, IssueType: model.TypeTask},
		{ID: "bv-2", Title: "Task 2", Priority: 2, IssueType: model.TypeTask},
		{ID: "bv-3", Title: "Task 3", Priority: 0, IssueType: model.TypeBug},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)

	if tree.RootCount() != 3 {
		t.Errorf("expected 3 roots (no hierarchy), got %d", tree.RootCount())
	}
	if tree.NodeCount() != 3 {
		t.Errorf("expected 3 visible nodes, got %d", tree.NodeCount())
	}
}

// TestTreeBuildParentChild verifies proper nesting with parent-child deps
func TestTreeBuildParentChild(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "epic-1", Title: "Epic", Priority: 1, IssueType: model.TypeEpic, CreatedAt: now},
		{
			ID: "task-1", Title: "Task under Epic", Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(time.Hour),
			Dependencies: []*model.Dependency{
				{IssueID: "task-1", DependsOnID: "epic-1", Type: model.DepParentChild},
			},
		},
		{
			ID: "subtask-1", Title: "Subtask", Priority: 3, IssueType: model.TypeTask, CreatedAt: now.Add(2 * time.Hour),
			Dependencies: []*model.Dependency{
				{IssueID: "subtask-1", DependsOnID: "task-1", Type: model.DepParentChild},
			},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)

	// Should have 1 root (epic-1)
	if tree.RootCount() != 1 {
		t.Errorf("expected 1 root, got %d", tree.RootCount())
	}

	// With depth < 2 auto-expand, all 3 should be visible
	if tree.NodeCount() != 3 {
		t.Errorf("expected 3 visible nodes (auto-expanded), got %d", tree.NodeCount())
	}

	// Verify hierarchy structure
	root := tree.roots[0]
	if root.Issue.ID != "epic-1" {
		t.Errorf("expected root to be epic-1, got %s", root.Issue.ID)
	}
	if len(root.Children) != 1 {
		t.Errorf("expected epic to have 1 child, got %d", len(root.Children))
	}
	if root.Children[0].Issue.ID != "task-1" {
		t.Errorf("expected child to be task-1, got %s", root.Children[0].Issue.ID)
	}
	if len(root.Children[0].Children) != 1 {
		t.Errorf("expected task to have 1 child, got %d", len(root.Children[0].Children))
	}
	if root.Children[0].Children[0].Issue.ID != "subtask-1" {
		t.Errorf("expected grandchild to be subtask-1, got %s", root.Children[0].Children[0].Issue.ID)
	}
}

// TestTreeBuildOrphanParent verifies issues with non-existent parent become roots
func TestTreeBuildOrphanParent(t *testing.T) {
	issues := []model.Issue{
		{ID: "root-1", Title: "Root", Priority: 1, IssueType: model.TypeTask},
		{
			ID: "orphan-1", Title: "Orphan with missing parent", Priority: 2, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "orphan-1", DependsOnID: "nonexistent-parent", Type: model.DepParentChild},
			},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)

	// orphan-1 declares a parent that doesn't exist in the issue set.
	// Rather than disappearing from the tree entirely (bad UX), orphan-1
	// should be treated as a root - its parent reference is dangling.

	if tree.RootCount() != 2 {
		t.Errorf("expected 2 roots (orphan with missing parent becomes root), got %d", tree.RootCount())
	}
	// Both issues should be visible as roots
	if tree.NodeCount() != 2 {
		t.Errorf("expected 2 visible nodes, got %d", tree.NodeCount())
	}
}

// TestTreeBuildCycleDetection verifies cycles are handled gracefully
func TestTreeBuildCycleDetection(t *testing.T) {
	// Create a cycle: A -> B -> A (A is parent of B, B is parent of A)
	// This shouldn't cause infinite recursion
	issues := []model.Issue{
		{
			ID: "cycle-a", Title: "Cycle A", Priority: 1, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "cycle-a", DependsOnID: "cycle-b", Type: model.DepParentChild},
			},
		},
		{
			ID: "cycle-b", Title: "Cycle B", Priority: 1, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "cycle-b", DependsOnID: "cycle-a", Type: model.DepParentChild},
			},
		},
	}

	// This should not hang or panic
	tree := NewTreeModel(newTreeTestTheme())
	tree.SetBeadsDir(t.TempDir())
	tree.Build(issues)

	if !tree.IsBuilt() {
		t.Error("expected tree to be built despite cycle")
	}
	if tree.RootCount() != 1 {
		t.Fatalf("expected a display root for the cycle, got %d", tree.RootCount())
	}
	tree.ExpandAll()
	visible := make(map[string]bool)
	for _, node := range tree.flatList {
		visible[node.Issue.ID] = true
	}
	if !visible["cycle-a"] || !visible["cycle-b"] {
		t.Fatalf("cycle members disappeared: %v", visible)
	}
}

func TestTreeBuildRootlessComponents(t *testing.T) {
	issue := func(id string, parents ...string) model.Issue {
		result := model.Issue{ID: id, Title: id, IssueType: model.TypeTask}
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
		roots  []string
	}{
		{"self parent", []model.Issue{issue("self", "self")}, []string{"self"}},
		{"descendant before cycle", []model.Issue{issue("a-child", "b"), issue("b", "c"), issue("c", "b")}, []string{"b"}},
		{"multiple cycle parents", []model.Issue{issue("a-child", "missing", "c", "b"), issue("b", "c"), issue("c", "b")}, []string{"b"}},
		{"mixed components", []model.Issue{issue("root"), issue("child", "root"), issue("orphan", "missing"), issue("b", "c"), issue("c", "b"), issue("self", "self")}, []string{"root", "orphan", "b", "self"}},
		{"reachable cycle", []model.Issue{issue("root"), issue("b", "c", "root"), issue("c", "b")}, []string{"root"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, reverse := range []bool{false, true} {
				issues := append([]model.Issue(nil), tc.issues...)
				if reverse {
					for i, j := 0, len(issues)-1; i < j; i, j = i+1, j-1 {
						issues[i], issues[j] = issues[j], issues[i]
					}
					for i := range issues {
						deps := append([]*model.Dependency(nil), issues[i].Dependencies...)
						for j, k := 0, len(deps)-1; j < k; j, k = j+1, k-1 {
							deps[j], deps[k] = deps[k], deps[j]
						}
						issues[i].Dependencies = deps
					}
				}
				before, err := json.Marshal(issues)
				if err != nil {
					t.Fatal(err)
				}
				for _, snapshot := range []bool{false, true} {
					tree := NewTreeModel(newTreeTestTheme())
					tree.SetBeadsDir(t.TempDir())
					tree.SetSize(100, 40)
					if snapshot {
						roots, nodes := buildIssueTreeNodes(issues)
						roots, nodes = deepCopyTree(roots, nodes, nil)
						tree.BuildFromSnapshot(&DataSnapshot{Issues: issues, TreeRoots: roots, TreeNodeMap: nodes, DataHash: "cycle-fixture"})
					} else {
						tree.Build(issues)
					}
					if tree.RootCount() != len(tc.roots) {
						t.Fatalf("reverse=%v snapshot=%v: roots=%d, want %v", reverse, snapshot, tree.RootCount(), tc.roots)
					}
					roots := make(map[string]bool)
					for _, node := range tree.roots {
						roots[node.Issue.ID] = true
					}
					for _, id := range tc.roots {
						if !roots[id] {
							t.Fatalf("missing root %s: %v", id, roots)
						}
					}
					for repeat := 0; repeat < 2; repeat++ {
						tree.ExpandAll()
						visible := make(map[string]bool)
						for _, node := range tree.flatList {
							visible[node.Issue.ID] = true
						}
						for _, iss := range issues {
							if !visible[iss.ID] {
								t.Fatalf("reverse=%v snapshot=%v: issue %s disappeared", reverse, snapshot, iss.ID)
							}
						}
						view := tree.View()
						for _, iss := range issues {
							if !strings.Contains(view, iss.ID) {
								t.Fatalf("expanded view omits %s", iss.ID)
							}
						}
						if tree.NodeCount() > 3*len(issues) {
							t.Fatalf("cycle traversal grew unexpectedly: %d nodes", tree.NodeCount())
						}
						tree.CollapseAll()
						if tree.NodeCount() != len(tc.roots) {
							t.Fatalf("collapsed tree contains %d nodes", tree.NodeCount())
						}
					}
				}
				after, err := json.Marshal(issues)
				if err != nil || string(before) != string(after) {
					t.Fatalf("tree changed source issues: %v", err)
				}
			}
		})
	}
}

// TestTreeBuildChildSorting verifies children are sorted by priority, type, date
func TestTreeBuildChildSorting(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "parent", Title: "Parent", Priority: 1, IssueType: model.TypeEpic, CreatedAt: now},
		{
			ID: "child-p2-task", Title: "P2 Task", Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "child-p2-task", DependsOnID: "parent", Type: model.DepParentChild}},
		},
		{
			ID: "child-p1-bug", Title: "P1 Bug", Priority: 1, IssueType: model.TypeBug, CreatedAt: now.Add(2 * time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "child-p1-bug", DependsOnID: "parent", Type: model.DepParentChild}},
		},
		{
			ID: "child-p1-task", Title: "P1 Task", Priority: 1, IssueType: model.TypeTask, CreatedAt: now.Add(3 * time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "child-p1-task", DependsOnID: "parent", Type: model.DepParentChild}},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)

	if tree.RootCount() != 1 {
		t.Fatalf("expected 1 root, got %d", tree.RootCount())
	}

	children := tree.roots[0].Children
	if len(children) != 3 {
		t.Fatalf("expected 3 children, got %d", len(children))
	}

	// Expected order: P1 Task (priority 1, task before bug), P1 Bug, P2 Task
	expectedOrder := []string{"child-p1-task", "child-p1-bug", "child-p2-task"}
	for i, expected := range expectedOrder {
		if children[i].Issue.ID != expected {
			t.Errorf("child[%d]: expected %s, got %s", i, expected, children[i].Issue.ID)
		}
	}
}

// TestTreeBuildBlockingDepsIgnored verifies blocking deps don't create hierarchy
func TestTreeBuildBlockingDepsIgnored(t *testing.T) {
	issues := []model.Issue{
		{ID: "blocker", Title: "Blocker", Priority: 1, IssueType: model.TypeTask},
		{
			ID: "blocked", Title: "Blocked task", Priority: 2, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "blocked", DependsOnID: "blocker", Type: model.DepBlocks},
			},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)

	// Blocking deps shouldn't create hierarchy - both should be roots
	if tree.RootCount() != 2 {
		t.Errorf("expected 2 roots (blocking deps ignored), got %d", tree.RootCount())
	}
}

// TestTreeBuildRelatedDepsIgnored verifies related deps don't create hierarchy
func TestTreeBuildRelatedDepsIgnored(t *testing.T) {
	issues := []model.Issue{
		{ID: "main", Title: "Main task", Priority: 1, IssueType: model.TypeTask},
		{
			ID: "related", Title: "Related task", Priority: 2, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "related", DependsOnID: "main", Type: model.DepRelated},
			},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)

	// Related deps shouldn't create hierarchy - both should be roots
	if tree.RootCount() != 2 {
		t.Errorf("expected 2 roots (related deps ignored), got %d", tree.RootCount())
	}
}

// TestTreeNavigation verifies cursor movement through the tree
func TestTreeNavigation(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "root-1", Title: "Root 1", Priority: 1, IssueType: model.TypeEpic, CreatedAt: now},
		{
			ID: "child-1", Title: "Child 1", Priority: 1, IssueType: model.TypeTask, CreatedAt: now.Add(time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "child-1", DependsOnID: "root-1", Type: model.DepParentChild}},
		},
		{ID: "root-2", Title: "Root 2", Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(2 * time.Hour)},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)

	// Initial selection should be first node (root-1)
	if sel := tree.SelectedIssue(); sel == nil || sel.ID != "root-1" {
		t.Errorf("expected initial selection root-1, got %v", sel)
	}

	// Move down to child-1 (auto-expanded)
	tree.MoveDown()
	if sel := tree.SelectedIssue(); sel == nil || sel.ID != "child-1" {
		t.Errorf("expected selection child-1 after MoveDown, got %v", sel)
	}

	// Move down to root-2
	tree.MoveDown()
	if sel := tree.SelectedIssue(); sel == nil || sel.ID != "root-2" {
		t.Errorf("expected selection root-2 after second MoveDown, got %v", sel)
	}

	// Move up back to child-1
	tree.MoveUp()
	if sel := tree.SelectedIssue(); sel == nil || sel.ID != "child-1" {
		t.Errorf("expected selection child-1 after MoveUp, got %v", sel)
	}

	// Jump to bottom
	tree.JumpToBottom()
	if sel := tree.SelectedIssue(); sel == nil || sel.ID != "root-2" {
		t.Errorf("expected selection root-2 after JumpToBottom, got %v", sel)
	}

	// Jump to top
	tree.JumpToTop()
	if sel := tree.SelectedIssue(); sel == nil || sel.ID != "root-1" {
		t.Errorf("expected selection root-1 after JumpToTop, got %v", sel)
	}
}

// TestTreeExpandCollapse verifies expand/collapse functionality
func TestTreeExpandCollapse(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "root", Title: "Root", Priority: 1, IssueType: model.TypeEpic, CreatedAt: now},
		{
			ID: "child", Title: "Child", Priority: 1, IssueType: model.TypeTask, CreatedAt: now.Add(time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "child", DependsOnID: "root", Type: model.DepParentChild}},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.SetBeadsDir(t.TempDir())
	tree.Build(issues)

	// Initially auto-expanded (depth < 2)
	if tree.NodeCount() != 2 {
		t.Errorf("expected 2 visible nodes (auto-expanded), got %d", tree.NodeCount())
	}

	// Collapse root
	tree.ToggleExpand() // cursor is on root
	if tree.NodeCount() != 1 {
		t.Errorf("expected 1 visible node after collapse, got %d", tree.NodeCount())
	}

	// Expand root
	tree.ToggleExpand()
	if tree.NodeCount() != 2 {
		t.Errorf("expected 2 visible nodes after expand, got %d", tree.NodeCount())
	}

	// Collapse all
	tree.CollapseAll()
	if tree.NodeCount() != 1 {
		t.Errorf("expected 1 visible node after CollapseAll, got %d", tree.NodeCount())
	}

	// Expand all
	tree.ExpandAll()
	if tree.NodeCount() != 2 {
		t.Errorf("expected 2 visible nodes after ExpandAll, got %d", tree.NodeCount())
	}
}

// TestTreeIssueMap verifies the issueMap lookup is populated
func TestTreeIssueMap(t *testing.T) {
	issues := []model.Issue{
		{ID: "test-1", Title: "Test 1", Priority: 1, IssueType: model.TypeTask},
		{ID: "test-2", Title: "Test 2", Priority: 2, IssueType: model.TypeTask},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)

	// Verify issueMap contains all nodes
	if len(tree.issueMap) != 2 {
		t.Errorf("expected issueMap to have 2 entries, got %d", len(tree.issueMap))
	}

	if _, ok := tree.issueMap["test-1"]; !ok {
		t.Error("expected test-1 in issueMap")
	}
	if _, ok := tree.issueMap["test-2"]; !ok {
		t.Error("expected test-2 in issueMap")
	}
}

// TestIssueTypeOrder verifies the ordering of issue types
func TestIssueTypeOrder(t *testing.T) {
	tests := []struct {
		issueType model.IssueType
		expected  int
	}{
		{model.TypeEpic, 0},
		{model.TypeFeature, 1},
		{model.TypeTask, 2},
		{model.TypeBug, 3},
		{model.TypeChore, 4},
		{"unknown", 5},
	}

	for _, tt := range tests {
		got := issueTypeOrder(tt.issueType)
		if got != tt.expected {
			t.Errorf("issueTypeOrder(%s) = %d, want %d", tt.issueType, got, tt.expected)
		}
	}
}

// TestTreeViewEmpty verifies View() output for empty tree
func TestTreeViewEmpty(t *testing.T) {
	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(nil)
	tree.SetSize(80, 20)

	view := tree.View()
	if !strings.Contains(view, "No issues to display") {
		t.Errorf("expected empty state message, got:\n%s", view)
	}
	if !strings.Contains(view, "Press E to return") {
		t.Errorf("expected return hint in empty state, got:\n%s", view)
	}
}

// TestTreeViewRendering verifies View() renders tree structure correctly
func TestTreeViewRendering(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "epic-1", Title: "Epic Issue", Priority: 1, IssueType: model.TypeEpic, Status: model.StatusOpen, CreatedAt: now},
		{
			ID: "task-1", Title: "Task under Epic", Priority: 2, IssueType: model.TypeTask, Status: model.StatusInProgress, CreatedAt: now.Add(time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "task-1", DependsOnID: "epic-1", Type: model.DepParentChild}},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)
	tree.SetSize(100, 30)

	view := tree.View()

	// Should contain both issue IDs
	if !strings.Contains(view, "epic-1") {
		t.Errorf("expected epic-1 in view, got:\n%s", view)
	}
	if !strings.Contains(view, "task-1") {
		t.Errorf("expected task-1 in view, got:\n%s", view)
	}

	// Should contain titles
	if !strings.Contains(view, "Epic Issue") {
		t.Errorf("expected 'Epic Issue' in view, got:\n%s", view)
	}

	// Should contain tree characters (for child node)
	if !strings.Contains(view, "└") && !strings.Contains(view, "├") {
		t.Errorf("expected tree branch characters in view, got:\n%s", view)
	}

	// Should contain expand/collapse indicators
	if !strings.Contains(view, "▾") && !strings.Contains(view, "▸") && !strings.Contains(view, "•") {
		t.Errorf("expected expand/collapse indicators in view, got:\n%s", view)
	}
}

// TestTreeViewIndicators verifies expand/collapse indicators
func TestTreeViewIndicators(t *testing.T) {
	tree := NewTreeModel(newTreeTestTheme())

	// Test leaf node indicator
	leafNode := &IssueTreeNode{
		Issue:    &model.Issue{ID: "leaf"},
		Children: nil,
	}
	if got := tree.getExpandIndicator(leafNode); got != "•" {
		t.Errorf("leaf indicator = %q, want %q", got, "•")
	}

	// Test expanded node indicator
	expandedNode := &IssueTreeNode{
		Issue:    &model.Issue{ID: "expanded"},
		Children: []*IssueTreeNode{{Issue: &model.Issue{ID: "child"}}},
		Expanded: true,
	}
	if got := tree.getExpandIndicator(expandedNode); got != "▾" {
		t.Errorf("expanded indicator = %q, want %q", got, "▾")
	}

	// Test collapsed node indicator
	collapsedNode := &IssueTreeNode{
		Issue:    &model.Issue{ID: "collapsed"},
		Children: []*IssueTreeNode{{Issue: &model.Issue{ID: "child"}}},
		Expanded: false,
	}
	if got := tree.getExpandIndicator(collapsedNode); got != "▸" {
		t.Errorf("collapsed indicator = %q, want %q", got, "▸")
	}
}

// TestTreeTruncateTitle verifies title truncation
func TestTreeTruncateTitle(t *testing.T) {
	tree := NewTreeModel(newTreeTestTheme())

	tests := []struct {
		title  string
		maxLen int
		want   string
	}{
		{"Short", 20, "Short"},
		{"This is a very long title that should be truncated", 20, "This is a very long…"},
		{"ABC", 3, "..."},
		{"A", 10, "A"},
	}

	for _, tt := range tests {
		got := tree.truncateTitle(tt.title, tt.maxLen)
		if got != tt.want {
			t.Errorf("truncateTitle(%q, %d) = %q, want %q", tt.title, tt.maxLen, got, tt.want)
		}
	}
}

// TestTreeJumpToParent verifies JumpToParent navigation
func TestTreeJumpToParent(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "root", Title: "Root", Priority: 1, IssueType: model.TypeEpic, CreatedAt: now},
		{
			ID: "child", Title: "Child", Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "child", DependsOnID: "root", Type: model.DepParentChild}},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)

	// Move to child
	tree.MoveDown()
	if tree.GetSelectedID() != "child" {
		t.Fatalf("expected child selected, got %s", tree.GetSelectedID())
	}

	// Jump to parent
	tree.JumpToParent()
	if tree.GetSelectedID() != "root" {
		t.Errorf("expected root after JumpToParent, got %s", tree.GetSelectedID())
	}

	// Jump to parent at root should do nothing
	tree.JumpToParent()
	if tree.GetSelectedID() != "root" {
		t.Errorf("expected root to stay selected, got %s", tree.GetSelectedID())
	}
}

// TestTreeExpandOrMoveToChild verifies → key behavior
func TestTreeExpandOrMoveToChild(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "root", Title: "Root", Priority: 1, IssueType: model.TypeEpic, CreatedAt: now},
		{
			ID: "child", Title: "Child", Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "child", DependsOnID: "root", Type: model.DepParentChild}},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.SetBeadsDir(t.TempDir())
	tree.Build(issues)

	// Root is initially expanded (auto-expand depth < 2)
	// ExpandOrMoveToChild should move to first child
	tree.ExpandOrMoveToChild()
	if tree.GetSelectedID() != "child" {
		t.Errorf("expected child after ExpandOrMoveToChild on expanded node, got %s", tree.GetSelectedID())
	}

	// Go back to root
	tree.JumpToTop()

	// Collapse root first
	tree.ToggleExpand()
	if tree.NodeCount() != 1 {
		t.Fatalf("expected 1 node after collapse, got %d", tree.NodeCount())
	}

	// Now ExpandOrMoveToChild should expand
	tree.ExpandOrMoveToChild()
	if tree.NodeCount() != 2 {
		t.Errorf("expected 2 nodes after expand, got %d", tree.NodeCount())
	}
	// Cursor should still be on root
	if tree.GetSelectedID() != "root" {
		t.Errorf("expected cursor on root after expand, got %s", tree.GetSelectedID())
	}
}

// TestTreeCollapseOrJumpToParent verifies ← key behavior
func TestTreeCollapseOrJumpToParent(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		{ID: "root", Title: "Root", Priority: 1, IssueType: model.TypeEpic, CreatedAt: now},
		{
			ID: "child", Title: "Child", Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "child", DependsOnID: "root", Type: model.DepParentChild}},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.SetBeadsDir(t.TempDir())
	tree.Build(issues)

	// Root is expanded - CollapseOrJumpToParent should collapse
	tree.CollapseOrJumpToParent()
	if tree.NodeCount() != 1 {
		t.Errorf("expected 1 node after collapse, got %d", tree.NodeCount())
	}

	// Now root is collapsed - CollapseOrJumpToParent should do nothing (already at root)
	tree.CollapseOrJumpToParent()
	if tree.GetSelectedID() != "root" {
		t.Errorf("expected cursor on root, got %s", tree.GetSelectedID())
	}

	// Expand and move to child
	tree.ExpandOrMoveToChild() // expand
	tree.ExpandOrMoveToChild() // move to child
	if tree.GetSelectedID() != "child" {
		t.Fatalf("expected child selected, got %s", tree.GetSelectedID())
	}

	// CollapseOrJumpToParent on leaf should jump to parent
	tree.CollapseOrJumpToParent()
	if tree.GetSelectedID() != "root" {
		t.Errorf("expected root after jump to parent from leaf, got %s", tree.GetSelectedID())
	}
}

// TestTreePageNavigation verifies PageUp/PageDown
func TestTreePageNavigation(t *testing.T) {
	// Create many issues for pagination testing
	var issues []model.Issue
	for i := 0; i < 20; i++ {
		issues = append(issues, model.Issue{
			ID:        fmt.Sprintf("issue-%d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Priority:  2,
			IssueType: model.TypeTask,
		})
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)
	tree.SetSize(80, 10) // Height of 10 -> page size of 5

	// PageDown
	tree.PageDown()
	if tree.cursor != 5 {
		t.Errorf("expected cursor at 5 after PageDown, got %d", tree.cursor)
	}

	// PageDown again
	tree.PageDown()
	if tree.cursor != 10 {
		t.Errorf("expected cursor at 10 after 2nd PageDown, got %d", tree.cursor)
	}

	// PageUp
	tree.PageUp()
	if tree.cursor != 5 {
		t.Errorf("expected cursor at 5 after PageUp, got %d", tree.cursor)
	}

	// Jump to bottom and PageDown should stay at end
	tree.JumpToBottom()
	tree.PageDown()
	if tree.cursor != 19 {
		t.Errorf("expected cursor at 19 (end), got %d", tree.cursor)
	}
}

// TestTreeSelectByID verifies cursor preservation by ID
func TestTreeSelectByID(t *testing.T) {
	issues := []model.Issue{
		{ID: "first", Title: "First", Priority: 1, IssueType: model.TypeTask},
		{ID: "second", Title: "Second", Priority: 2, IssueType: model.TypeTask},
		{ID: "third", Title: "Third", Priority: 3, IssueType: model.TypeTask},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.Build(issues)

	// Select middle issue
	if !tree.SelectByID("second") {
		t.Fatal("SelectByID failed to find 'second'")
	}
	if tree.GetSelectedID() != "second" {
		t.Errorf("expected 'second' selected, got %s", tree.GetSelectedID())
	}

	// Try to select non-existent
	if tree.SelectByID("nonexistent") {
		t.Error("SelectByID should return false for non-existent ID")
	}
	// Cursor should remain unchanged
	if tree.GetSelectedID() != "second" {
		t.Errorf("cursor should not change after failed SelectByID, got %s", tree.GetSelectedID())
	}
}

// =============================================================================
// TreeState persistence tests (bv-zv7p)
// =============================================================================

func TestDefaultTreeState(t *testing.T) {
	state := DefaultTreeState()

	if state.Version != TreeStateVersion {
		t.Errorf("expected version %d, got %d", TreeStateVersion, state.Version)
	}
	if state.Expanded == nil {
		t.Error("Expanded map should not be nil")
	}
	if len(state.Expanded) != 0 {
		t.Errorf("expected empty Expanded map, got %d entries", len(state.Expanded))
	}
}

func TestTreeStatePath(t *testing.T) {
	tests := []struct {
		name     string
		beadsDir string
		want     string
	}{
		{
			name:     "default empty beads dir",
			beadsDir: "",
			want:     ".beads/tree-state.json",
		},
		{
			name:     "custom beads dir",
			beadsDir: "/path/to/beads",
			want:     "/path/to/beads/tree-state.json",
		},
		{
			name:     "relative beads dir",
			beadsDir: "custom/.beads",
			want:     "custom/.beads/tree-state.json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TreeStatePath(tt.beadsDir)
			if got != tt.want {
				t.Errorf("TreeStatePath(%q) = %q, want %q", tt.beadsDir, got, tt.want)
			}
		})
	}
}

func TestTreeStateVersion(t *testing.T) {
	// Ensure version constant is reasonable
	if TreeStateVersion < 1 {
		t.Errorf("TreeStateVersion should be >= 1, got %d", TreeStateVersion)
	}
}

// =============================================================================
// visibleRange tests (bv-r4ng)
// =============================================================================

func TestVisibleRange(t *testing.T) {
	// With 1 header line and 1 scroll-indicator footer line when scrolling is needed,
	// height=10 reserves 8 node rows when nodeCount > 9, and 9 node rows when nodeCount <= 9.
	// Default height=20 reserves 18 node rows when scrolling is needed.
	tests := []struct {
		name      string
		nodeCount int
		height    int
		offset    int
		wantStart int
		wantEnd   int
	}{
		{"empty tree", 0, 10, 0, 0, 0},
		{"fewer nodes than viewport", 5, 10, 0, 0, 5},
		{"exact fit under header", 9, 10, 0, 0, 9},
		{"ten nodes triggers scroll footer", 10, 10, 0, 0, 8},
		{"offset at start", 100, 10, 0, 0, 8},
		{"offset in middle", 100, 10, 45, 45, 53},
		{"offset near end", 100, 10, 92, 92, 100},
		{"offset past end clamps", 100, 10, 95, 92, 100},
		{"zero height uses default 20 (18 node rows)", 100, 0, 0, 0, 18},
		{"negative height uses default 20 (18 node rows)", 100, -5, 0, 0, 18},
		{"single node", 1, 10, 0, 0, 1},
		{"negative offset clamps to start", 100, 10, -5, 0, 8},
		{"negative offset small list", 5, 10, -5, 0, 5},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create tree model with test nodes
			tree := NewTreeModel(testTheme())
			tree.height = tt.height
			tree.viewportOffset = tt.offset

			// Create fake flat list with the specified number of nodes
			tree.flatList = make([]*IssueTreeNode, tt.nodeCount)
			for i := 0; i < tt.nodeCount; i++ {
				tree.flatList[i] = &IssueTreeNode{
					Issue: &model.Issue{ID: fmt.Sprintf("test-%d", i)},
				}
			}

			gotStart, gotEnd := tree.visibleRange()

			if gotStart != tt.wantStart {
				t.Errorf("visibleRange() start = %d, want %d", gotStart, tt.wantStart)
			}
			if gotEnd != tt.wantEnd {
				t.Errorf("visibleRange() end = %d, want %d", gotEnd, tt.wantEnd)
			}

			// Verify the range is valid
			if gotEnd < gotStart {
				t.Errorf("visibleRange() end (%d) < start (%d)", gotEnd, gotStart)
			}
			if gotStart < 0 {
				t.Errorf("visibleRange() start (%d) is negative", gotStart)
			}
			if gotEnd > tt.nodeCount {
				t.Errorf("visibleRange() end (%d) exceeds node count (%d)", gotEnd, tt.nodeCount)
			}
		})
	}
}

func TestVisibleRangePerformance(t *testing.T) {
	// Verify O(1) behavior - should complete quickly regardless of tree size
	tree := NewTreeModel(testTheme())
	tree.height = 20

	// Large tree (height 20 -> 1 header + 18 nodes + 1 footer)
	tree.flatList = make([]*IssueTreeNode, 100000)
	tree.viewportOffset = 50000

	// Should complete instantly (O(1))
	start, end := tree.visibleRange()

	if start != 50000 || end != 50018 {
		t.Errorf("visibleRange() = (%d, %d), want (50000, 50018)", start, end)
	}
}

// =============================================================================
// saveState tests (bv-19vz)
// =============================================================================

// TestSaveState tests the saveState method
func TestSaveState(t *testing.T) {
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	// Create temp directory for test
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")

	// Create a tree with test data
	issues := []model.Issue{
		{ID: "root-1", Title: "Root 1", Status: model.StatusOpen, IssueType: model.TypeEpic},
		{ID: "child-1", Title: "Child 1", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "child-1", DependsOnID: "root-1", Type: model.DepParentChild}}},
		{ID: "grandchild-1", Title: "Grandchild 1", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "grandchild-1", DependsOnID: "child-1", Type: model.DepParentChild}}},
	}

	theme := DefaultTheme(lipgloss.NewRenderer(nil))
	tree := NewTreeModel(theme)
	tree.SetBeadsDir(beadsDir)
	tree.Build(issues)

	// Initially, root-1 (depth=0) and child-1 (depth=1) are expanded by default
	// grandchild-1 (depth=2) is collapsed by default

	// Collapse child-1 (non-default state)
	for i, node := range tree.flatList {
		if node.Issue != nil && node.Issue.ID == "child-1" {
			tree.cursor = i
			break
		}
	}
	tree.ToggleExpand() // This should save state

	// Verify the file was created
	statePath := filepath.Join(beadsDir, "tree-state.json")
	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatalf("Failed to stat state file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("State file permissions = %04o, want 0600", perm)
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("Failed to read state file: %v", err)
	}

	// Parse and verify content
	var state TreeState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatalf("Failed to parse state file: %v", err)
	}

	if state.Version != TreeStateVersion {
		t.Errorf("State version = %d, want %d", state.Version, TreeStateVersion)
	}

	// child-1 at depth=1 was expanded by default (depth < 2), now collapsed
	// So it should be in the Expanded map as false
	if expanded, ok := state.Expanded["child-1"]; !ok || expanded {
		t.Errorf("Expected child-1 to be in Expanded map as false, got %v (ok=%v)", expanded, ok)
	}
}

// TestSaveStateOnlyNonDefault verifies that only non-default states are saved
func TestSaveStateOnlyNonDefault(t *testing.T) {
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")

	// Create deep tree
	issues := []model.Issue{
		{ID: "root", Title: "Root", Status: model.StatusOpen, IssueType: model.TypeEpic},
		{ID: "d1", Title: "Depth 1", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "d1", DependsOnID: "root", Type: model.DepParentChild}}},
		{ID: "d2", Title: "Depth 2", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "d2", DependsOnID: "d1", Type: model.DepParentChild}}},
		{ID: "d3", Title: "Depth 3", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "d3", DependsOnID: "d2", Type: model.DepParentChild}}},
	}

	theme := DefaultTheme(lipgloss.NewRenderer(nil))
	tree := NewTreeModel(theme)
	tree.SetBeadsDir(beadsDir)
	tree.Build(issues)

	// Default state:
	// - root (depth=0): expanded
	// - d1 (depth=1): expanded
	// - d2 (depth=2): collapsed
	// - d3 (depth=3): collapsed

	// Expand all - this makes d2 and d3 non-default (expanded when default is collapsed)
	tree.ExpandAll()

	// Read state
	statePath := filepath.Join(beadsDir, "tree-state.json")
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("Failed to read state file: %v", err)
	}

	var state TreeState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatalf("Failed to parse state file: %v", err)
	}

	// root and d1 should NOT be in the map (they're in default expanded state)
	if _, ok := state.Expanded["root"]; ok {
		t.Error("root should not be in Expanded map (already default expanded)")
	}
	if _, ok := state.Expanded["d1"]; ok {
		t.Error("d1 should not be in Expanded map (already default expanded)")
	}

	// d2 and d3 SHOULD be in the map as true (expanded is non-default for depth >= 2)
	if expanded, ok := state.Expanded["d2"]; !ok || !expanded {
		t.Errorf("d2 should be in Expanded map as true, got %v (ok=%v)", expanded, ok)
	}
	if expanded, ok := state.Expanded["d3"]; !ok || !expanded {
		t.Errorf("d3 should be in Expanded map as true, got %v (ok=%v)", expanded, ok)
	}

	// Now collapse all
	tree.CollapseAll()

	// Read state again
	data, err = os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("Failed to read state file after collapse: %v", err)
	}

	// Re-initialize state to ensure clean unmarshal
	state = TreeState{}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatalf("Failed to parse state file after collapse: %v", err)
	}

	// root and d1 should be in the map as false (collapsed is non-default for depth < 2)
	if expanded, ok := state.Expanded["root"]; !ok || expanded {
		t.Errorf("root should be in Expanded map as false after CollapseAll, got %v (ok=%v)", expanded, ok)
	}
	if expanded, ok := state.Expanded["d1"]; !ok || expanded {
		t.Errorf("d1 should be in Expanded map as false after CollapseAll, got %v (ok=%v)", expanded, ok)
	}

	// d2 and d3 should NOT be in the map (collapsed is default for depth >= 2)
	if _, ok := state.Expanded["d2"]; ok {
		t.Error("d2 should not be in Expanded map after CollapseAll (collapsed is default)")
	}
	if _, ok := state.Expanded["d3"]; ok {
		t.Error("d3 should not be in Expanded map after CollapseAll (collapsed is default)")
	}
}

func TestWriteTreeStateFileCleansTempOnReplaceFailure(t *testing.T) {
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0755); err != nil {
		t.Fatalf("Failed to create beads dir: %v", err)
	}

	statePath := filepath.Join(beadsDir, "tree-state.json")
	if err := os.MkdirAll(statePath, 0755); err != nil {
		t.Fatalf("Failed to create destination directory: %v", err)
	}

	err := writeTreeStateFile(statePath, []byte(`{"version":1,"expanded":{}}`))
	if err == nil {
		t.Fatal("Expected writeTreeStateFile to fail when destination is a directory")
	}

	matches, err := filepath.Glob(filepath.Join(beadsDir, "tree-state.json.tmp-*"))
	if err != nil {
		t.Fatalf("Glob temporary state files: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("Expected failed save to clean temporary state files, found %v", matches)
	}
}

// TestSetBeadsDir tests the SetBeadsDir method
func TestSetBeadsDir(t *testing.T) {
	theme := DefaultTheme(lipgloss.NewRenderer(nil))
	tree := NewTreeModel(theme)

	// Default should be empty
	if tree.beadsDir != "" {
		t.Errorf("Expected empty beadsDir initially, got %q", tree.beadsDir)
	}

	// Set custom directory
	tree.SetBeadsDir("/custom/path")
	if tree.beadsDir != "/custom/path" {
		t.Errorf("Expected beadsDir to be /custom/path, got %q", tree.beadsDir)
	}
}

func TestSaveState_GatedByNoSavedConfigAndReadOnly(t *testing.T) {
	issues := []model.Issue{
		{ID: "root-1", Title: "Root 1", Status: model.StatusOpen, IssueType: model.TypeEpic},
		{ID: "child-1", Title: "Child 1", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "child-1", DependsOnID: "root-1", Type: model.DepParentChild}}},
	}

	t.Run("BV_NO_SAVED_CONFIG skips saveState", func(t *testing.T) {
		t.Setenv("BV_NO_SAVED_CONFIG", "1")
		beadsDir := filepath.Join(t.TempDir(), ".beads")
		theme := DefaultTheme(lipgloss.NewRenderer(nil))
		tree := NewTreeModel(theme)
		tree.SetBeadsDir(beadsDir)
		tree.Build(issues)
		tree.CollapseAll()

		statePath := filepath.Join(beadsDir, "tree-state.json")
		if _, err := os.Stat(statePath); !os.IsNotExist(err) {
			t.Fatalf("expected no tree-state.json when BV_NO_SAVED_CONFIG=1, stat err=%v", err)
		}
	})

	t.Run("readOnly skips saveState", func(t *testing.T) {
		beadsDir := filepath.Join(t.TempDir(), ".beads")
		theme := DefaultTheme(lipgloss.NewRenderer(nil))
		tree := NewTreeModel(theme)
		tree.SetBeadsDir(beadsDir)
		tree.SetReadOnly(true)
		tree.Build(issues)
		tree.CollapseAll()

		statePath := filepath.Join(beadsDir, "tree-state.json")
		if _, err := os.Stat(statePath); !os.IsNotExist(err) {
			t.Fatalf("expected no tree-state.json when tree.IsReadOnly(), stat err=%v", err)
		}
	})
}

// =============================================================================
// loadState tests (bv-afcm)
// =============================================================================

// TestLoadState tests that loadState correctly restores expand/collapse state
func TestLoadState(t *testing.T) {
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0755); err != nil {
		t.Fatalf("Failed to create beads dir: %v", err)
	}

	// Create a state file that makes child-1 collapsed (non-default for depth 1)
	// and grandchild-1 expanded (non-default for depth 2)
	state := TreeState{
		Version: TreeStateVersion,
		Expanded: map[string]bool{
			"child-1":      false, // collapsed (non-default for depth 1)
			"grandchild-1": true,  // expanded (non-default for depth 2)
		},
	}
	data, _ := json.MarshalIndent(state, "", "  ")
	statePath := filepath.Join(beadsDir, "tree-state.json")
	if err := os.WriteFile(statePath, data, 0644); err != nil {
		t.Fatalf("Failed to write state file: %v", err)
	}

	// Create issues
	issues := []model.Issue{
		{ID: "root-1", Title: "Root 1", Status: model.StatusOpen, IssueType: model.TypeEpic},
		{ID: "child-1", Title: "Child 1", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "child-1", DependsOnID: "root-1", Type: model.DepParentChild}}},
		{ID: "grandchild-1", Title: "Grandchild 1", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "grandchild-1", DependsOnID: "child-1", Type: model.DepParentChild}}},
	}

	// Build tree with beadsDir set
	theme := DefaultTheme(lipgloss.NewRenderer(nil))
	tree := NewTreeModel(theme)
	tree.SetBeadsDir(beadsDir)
	tree.Build(issues)

	// Verify state was loaded correctly
	child1 := tree.issueMap["child-1"]
	if child1 == nil {
		t.Fatal("child-1 not found in issueMap")
	}
	if child1.Expanded {
		t.Error("Expected child-1 to be collapsed (from state file)")
	}

	grandchild1 := tree.issueMap["grandchild-1"]
	if grandchild1 == nil {
		t.Fatal("grandchild-1 not found in issueMap")
	}
	if !grandchild1.Expanded {
		t.Error("Expected grandchild-1 to be expanded (from state file)")
	}

	// root-1 should still be expanded (default for depth 0, no override in state)
	root1 := tree.issueMap["root-1"]
	if root1 == nil {
		t.Fatal("root-1 not found in issueMap")
	}
	if !root1.Expanded {
		t.Error("Expected root-1 to be expanded (default behavior)")
	}
}

// TestLoadStateNoFile tests that missing state file uses defaults
func TestLoadStateNoFile(t *testing.T) {
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	// Intentionally NOT creating state file

	issues := []model.Issue{
		{ID: "root", Title: "Root", Status: model.StatusOpen, IssueType: model.TypeEpic},
		{ID: "child", Title: "Child", Status: model.StatusOpen, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "child", DependsOnID: "root", Type: model.DepParentChild}}},
	}

	theme := DefaultTheme(lipgloss.NewRenderer(nil))
	tree := NewTreeModel(theme)
	tree.SetBeadsDir(beadsDir)
	tree.Build(issues)

	// Should use defaults without error
	if !tree.IsBuilt() {
		t.Error("Tree should be built even without state file")
	}

	// Default: root (depth 0) and child (depth 1) should be expanded
	if !tree.issueMap["root"].Expanded {
		t.Error("Expected root to be expanded (default for depth 0)")
	}
	if !tree.issueMap["child"].Expanded {
		t.Error("Expected child to be expanded (default for depth 1)")
	}
}

// TestLoadStateCorrupted tests that corrupted state file uses defaults
func TestLoadStateCorrupted(t *testing.T) {
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0755); err != nil {
		t.Fatalf("Failed to create beads dir: %v", err)
	}

	// Write invalid JSON
	statePath := filepath.Join(beadsDir, "tree-state.json")
	if err := os.WriteFile(statePath, []byte("not valid json {"), 0644); err != nil {
		t.Fatalf("Failed to write corrupted state file: %v", err)
	}

	issues := []model.Issue{
		{ID: "root", Title: "Root", Status: model.StatusOpen, IssueType: model.TypeEpic},
	}

	theme := DefaultTheme(lipgloss.NewRenderer(nil))
	tree := NewTreeModel(theme)
	tree.SetBeadsDir(beadsDir)

	// Should not panic
	tree.Build(issues)

	// Should use defaults
	if !tree.IsBuilt() {
		t.Error("Tree should be built despite corrupted state file")
	}
	if !tree.issueMap["root"].Expanded {
		t.Error("Expected root to be expanded (default) after corrupted state file")
	}
}

func TestLoadStateUnsupportedVersion(t *testing.T) {
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0755); err != nil {
		t.Fatalf("Failed to create beads dir: %v", err)
	}

	state := TreeState{
		Version: TreeStateVersion + 1,
		Expanded: map[string]bool{
			"root": false,
		},
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatalf("Failed to marshal state: %v", err)
	}
	statePath := filepath.Join(beadsDir, "tree-state.json")
	if err := os.WriteFile(statePath, data, 0644); err != nil {
		t.Fatalf("Failed to write state file: %v", err)
	}

	issues := []model.Issue{
		{ID: "root", Title: "Root", Status: model.StatusOpen, IssueType: model.TypeEpic},
	}

	theme := DefaultTheme(lipgloss.NewRenderer(nil))
	tree := NewTreeModel(theme)
	tree.SetBeadsDir(beadsDir)
	tree.Build(issues)

	if !tree.issueMap["root"].Expanded {
		t.Error("Expected unsupported state version to be ignored")
	}
}

// TestLoadStateStaleIDs tests that stale IDs in state file are ignored
func TestLoadStateStaleIDs(t *testing.T) {
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0755); err != nil {
		t.Fatalf("Failed to create beads dir: %v", err)
	}

	// Create state file with IDs that don't exist
	state := TreeState{
		Version: TreeStateVersion,
		Expanded: map[string]bool{
			"nonexistent-1": true,
			"nonexistent-2": false,
			"root":          false, // This one exists
		},
	}
	data, _ := json.MarshalIndent(state, "", "  ")
	statePath := filepath.Join(beadsDir, "tree-state.json")
	if err := os.WriteFile(statePath, data, 0644); err != nil {
		t.Fatalf("Failed to write state file: %v", err)
	}

	issues := []model.Issue{
		{ID: "root", Title: "Root", Status: model.StatusOpen, IssueType: model.TypeEpic},
	}

	theme := DefaultTheme(lipgloss.NewRenderer(nil))
	tree := NewTreeModel(theme)
	tree.SetBeadsDir(beadsDir)
	tree.Build(issues)

	// Should not panic, should build successfully
	if !tree.IsBuilt() {
		t.Error("Tree should be built despite stale IDs in state file")
	}

	// The existing ID should have its state applied
	if tree.issueMap["root"].Expanded {
		t.Error("Expected root to be collapsed (from state file)")
	}
}

// =============================================================================
// ensureCursorVisible tests (bv-lnc4)
// =============================================================================

// TestEnsureCursorVisible verifies the cursor-follows-viewport behavior
func TestEnsureCursorVisible(t *testing.T) {
	// For height=10 with 100 nodes: 1 header + 8 visible nodes + 1 footer => visibleCount=8.
	// For height=0 (default 20) with 100 nodes: visibleCount=18.
	tests := []struct {
		name          string
		nodeCount     int
		height        int
		initialCursor int
		initialOffset int
		wantOffset    int
	}{
		{"cursor at start, offset at start", 100, 10, 0, 0, 0},
		{"cursor in visible range", 100, 10, 5, 0, 0},
		{"cursor below viewport - scroll down", 100, 10, 15, 0, 8},
		{"cursor above viewport - scroll up", 100, 10, 0, 10, 0},
		{"cursor at viewport bottom edge", 100, 10, 7, 0, 0},
		{"cursor just past viewport bottom", 100, 10, 8, 0, 1},
		{"cursor at end of list", 100, 10, 99, 0, 92},
		{"offset already correct", 100, 10, 50, 45, 45},
		{"empty list", 0, 10, 0, 0, 0},
		{"single node", 1, 10, 0, 0, 0},
		{"fewer nodes than viewport", 5, 10, 3, 0, 0},
		{"zero height uses default 20 (18 node rows)", 100, 0, 25, 0, 8},
		{"large cursor with max offset clamping", 100, 10, 95, 0, 88},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree := NewTreeModel(testTheme())
			tree.height = tt.height
			tree.cursor = tt.initialCursor
			tree.viewportOffset = tt.initialOffset

			// Create fake flat list
			tree.flatList = make([]*IssueTreeNode, tt.nodeCount)
			for i := 0; i < tt.nodeCount; i++ {
				tree.flatList[i] = &IssueTreeNode{
					Issue: &model.Issue{ID: fmt.Sprintf("test-%d", i)},
				}
			}

			tree.ensureCursorVisible()

			if tree.viewportOffset != tt.wantOffset {
				t.Errorf("ensureCursorVisible() offset = %d, want %d", tree.viewportOffset, tt.wantOffset)
			}

			if tt.nodeCount > 0 {
				_, visibleCount, _ := tree.treeViewportLayout()
				if tt.nodeCount > visibleCount && (tree.cursor < tree.viewportOffset || tree.cursor >= tree.viewportOffset+visibleCount) {
					t.Errorf("cursor %d not visible with offset %d and visibleCount %d",
						tree.cursor, tree.viewportOffset, visibleCount)
				}
			}
		})
	}
}

// TestEnsureCursorVisibleNegativeOffset tests clamping of negative offset
func TestEnsureCursorVisibleNegativeOffset(t *testing.T) {
	tree := NewTreeModel(testTheme())
	tree.height = 10
	tree.cursor = 0
	tree.viewportOffset = -5 // Invalid negative offset

	tree.flatList = make([]*IssueTreeNode, 100)
	for i := 0; i < 100; i++ {
		tree.flatList[i] = &IssueTreeNode{
			Issue: &model.Issue{ID: fmt.Sprintf("test-%d", i)},
		}
	}

	tree.ensureCursorVisible()

	if tree.viewportOffset < 0 {
		t.Errorf("viewportOffset should be >= 0, got %d", tree.viewportOffset)
	}
}

// TestNavigationCallsEnsureCursorVisible verifies navigation methods maintain visibility
func TestNavigationCallsEnsureCursorVisible(t *testing.T) {
	// Create many issues for testing scroll
	var issues []model.Issue
	for i := 0; i < 50; i++ {
		issues = append(issues, model.Issue{
			ID:        fmt.Sprintf("issue-%d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Priority:  2,
			IssueType: model.TypeTask,
		})
	}

	tree := NewTreeModel(testTheme())
	tree.Build(issues)
	tree.SetSize(80, 10) // Viewport of 10 lines

	// Test MoveDown past viewport
	for i := 0; i < 15; i++ {
		tree.MoveDown()
	}
	// Cursor at 15, viewport should have scrolled
	if tree.cursor != 15 {
		t.Errorf("cursor should be 15, got %d", tree.cursor)
	}
	if tree.viewportOffset == 0 {
		t.Error("viewportOffset should have scrolled down")
	}
	// Cursor should be visible
	if tree.cursor < tree.viewportOffset || tree.cursor >= tree.viewportOffset+10 {
		t.Errorf("cursor %d not visible with offset %d", tree.cursor, tree.viewportOffset)
	}

	// Test JumpToBottom
	tree.JumpToBottom()
	if tree.cursor != 49 {
		t.Errorf("cursor should be 49 after JumpToBottom, got %d", tree.cursor)
	}
	// Cursor should still be visible
	if tree.cursor < tree.viewportOffset || tree.cursor >= tree.viewportOffset+10 {
		t.Errorf("cursor %d not visible after JumpToBottom with offset %d", tree.cursor, tree.viewportOffset)
	}

	// Test JumpToTop
	tree.JumpToTop()
	if tree.cursor != 0 {
		t.Errorf("cursor should be 0 after JumpToTop, got %d", tree.cursor)
	}
	if tree.viewportOffset != 0 {
		t.Errorf("viewportOffset should be 0 after JumpToTop, got %d", tree.viewportOffset)
	}

	// Test PageDown
	tree.PageDown()
	// Cursor should be visible
	if tree.cursor < tree.viewportOffset || tree.cursor >= tree.viewportOffset+10 {
		t.Errorf("cursor %d not visible after PageDown with offset %d", tree.cursor, tree.viewportOffset)
	}
}

// TestGetViewportOffset tests the accessor method
func TestGetViewportOffset(t *testing.T) {
	tree := NewTreeModel(testTheme())
	tree.viewportOffset = 42

	if got := tree.GetViewportOffset(); got != 42 {
		t.Errorf("GetViewportOffset() = %d, want 42", got)
	}
}

// =============================================================================
// Windowed rendering tests (bv-db02)
// =============================================================================

// TestViewRendersOnlyVisible verifies that View() only renders visible nodes
func TestViewRendersOnlyVisible(t *testing.T) {
	// Create many issues for testing
	var issues []model.Issue
	for i := 0; i < 100; i++ {
		issues = append(issues, model.Issue{
			ID:        fmt.Sprintf("issue-%02d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Priority:  2,
			IssueType: model.TypeTask,
		})
	}

	tree := NewTreeModel(testTheme())
	tree.Build(issues)
	tree.SetSize(80, 10) // Viewport of 10 lines

	// Scroll to middle
	tree.viewportOffset = 50

	output := tree.View()
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")

	// Must NEVER exceed t.height (10): 1 header + 8 content lines + 1 position indicator = 10 lines.
	if len(lines) != 10 {
		t.Errorf("expected 10 lines (1 header + 8 content + 1 indicator, <= height=10), got %d:\n%s", len(lines), output)
	}

	// Should contain node 50's content (issue-50)
	if !strings.Contains(output, "issue-50") {
		t.Error("first visible node (issue-50) not rendered")
	}

	// Should contain node 57's content (last visible in 8-node window)
	if !strings.Contains(output, "issue-57") {
		t.Error("last visible node (issue-57) not rendered")
	}

	// Should NOT contain node 0's content
	if strings.Contains(output, "issue-00") {
		t.Error("non-visible node (issue-00) incorrectly rendered")
	}

	// Should NOT contain node 49's content (just before viewport)
	if strings.Contains(output, "issue-49") {
		t.Error("non-visible node (issue-49) incorrectly rendered")
	}

	// Should NOT contain node 58's content (just after 8-node viewport)
	if strings.Contains(output, "issue-58") {
		t.Error("non-visible node (issue-58) incorrectly rendered")
	}
}

// TestViewRendersSmallTree verifies small trees still work correctly
func TestViewRendersSmallTree(t *testing.T) {
	issues := []model.Issue{
		{ID: "issue-1", Title: "Issue 1", Priority: 1, IssueType: model.TypeTask},
		{ID: "issue-2", Title: "Issue 2", Priority: 2, IssueType: model.TypeTask},
		{ID: "issue-3", Title: "Issue 3", Priority: 3, IssueType: model.TypeTask},
	}

	tree := NewTreeModel(testTheme())
	tree.Build(issues)
	tree.SetSize(80, 20) // Viewport larger than tree

	output := tree.View()

	// Should contain all 3 issues
	if !strings.Contains(output, "issue-1") {
		t.Error("issue-1 not rendered")
	}
	if !strings.Contains(output, "issue-2") {
		t.Error("issue-2 not rendered")
	}
	if !strings.Contains(output, "issue-3") {
		t.Error("issue-3 not rendered")
	}
}

// TestViewSelectionHighlightWithOffset verifies selection works with offset
func TestViewSelectionHighlightWithOffset(t *testing.T) {
	// Create issues
	var issues []model.Issue
	for i := 0; i < 50; i++ {
		issues = append(issues, model.Issue{
			ID:        fmt.Sprintf("issue-%02d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Priority:  2,
			IssueType: model.TypeTask,
		})
	}

	tree := NewTreeModel(testTheme())
	tree.Build(issues)
	tree.SetSize(80, 10)

	// Move cursor to position 25 and ensure it's visible
	tree.cursor = 25
	tree.ensureCursorVisible()

	output := tree.View()

	// The selected issue should be in the output
	if !strings.Contains(output, "issue-25") {
		t.Error("selected issue (issue-25) not in output")
	}

	// Cursor should be visible
	if tree.cursor < tree.viewportOffset || tree.cursor >= tree.viewportOffset+10 {
		t.Errorf("cursor %d not visible with offset %d", tree.cursor, tree.viewportOffset)
	}
}

// TestViewAtEndOfList verifies rendering at the end of a long list
func TestViewAtEndOfList(t *testing.T) {
	var issues []model.Issue
	for i := 0; i < 100; i++ {
		issues = append(issues, model.Issue{
			ID:        fmt.Sprintf("issue-%02d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Priority:  2,
			IssueType: model.TypeTask,
		})
	}

	tree := NewTreeModel(testTheme())
	tree.Build(issues)
	tree.SetSize(80, 10)

	// Jump to bottom
	tree.JumpToBottom()

	output := tree.View()

	// Should contain the last issue
	if !strings.Contains(output, "issue-99") {
		t.Error("last issue (issue-99) not rendered")
	}

	// Should contain issue-92 (8 items from the end: 92..99)
	if !strings.Contains(output, "issue-92") {
		t.Error("issue-92 not rendered")
	}

	// Should NOT contain issue-91
	if strings.Contains(output, "issue-91") {
		t.Error("issue-91 incorrectly rendered")
	}
}

// =============================================================================
// Position indicator tests (bv-2nax)
// =============================================================================

// TestPositionIndicatorShown verifies indicator appears for large trees
func TestPositionIndicatorShown(t *testing.T) {
	var issues []model.Issue
	for i := 0; i < 100; i++ {
		issues = append(issues, model.Issue{
			ID:        fmt.Sprintf("issue-%02d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Priority:  2,
			IssueType: model.TypeTask,
		})
	}

	tree := NewTreeModel(testTheme())
	tree.Build(issues)
	tree.SetSize(80, 10) // Viewport of 10 (1 header + 8 nodes + 1 indicator), 100 nodes

	output := tree.View()

	// Should contain position indicator "[1-8 of 100]"
	if !strings.Contains(output, "[1-8 of 100]") {
		t.Errorf("position indicator not found in output, got:\n%s", output)
	}
}

// TestPositionIndicatorMiddle verifies indicator at middle of list
func TestPositionIndicatorMiddle(t *testing.T) {
	var issues []model.Issue
	for i := 0; i < 100; i++ {
		issues = append(issues, model.Issue{
			ID:        fmt.Sprintf("issue-%02d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Priority:  2,
			IssueType: model.TypeTask,
		})
	}

	tree := NewTreeModel(testTheme())
	tree.Build(issues)
	tree.SetSize(80, 10)

	// Move cursor to 50 and scroll
	tree.cursor = 50
	tree.ensureCursorVisible()

	output := tree.View()

	// Should contain updated position indicator
	// The offset should be adjusted so cursor 50 is visible
	if !strings.Contains(output, " of 100]") {
		t.Errorf("position indicator with 'of 100' not found, got:\n%s", output)
	}
}

// TestPositionIndicatorNotShownSmallTree verifies no indicator for small trees
func TestPositionIndicatorNotShownSmallTree(t *testing.T) {
	issues := []model.Issue{
		{ID: "issue-1", Title: "Issue 1", Priority: 1, IssueType: model.TypeTask},
		{ID: "issue-2", Title: "Issue 2", Priority: 2, IssueType: model.TypeTask},
		{ID: "issue-3", Title: "Issue 3", Priority: 3, IssueType: model.TypeTask},
	}

	tree := NewTreeModel(testTheme())
	tree.Build(issues)
	tree.SetSize(80, 20) // Viewport larger than tree

	output := tree.View()

	// Should NOT contain position indicator (all nodes fit)
	if strings.Contains(output, " of ") {
		t.Errorf("position indicator should not show for small tree, got:\n%s", output)
	}
}

// TestPositionIndicatorAtEnd verifies indicator at end of list
func TestPositionIndicatorAtEnd(t *testing.T) {
	var issues []model.Issue
	for i := 0; i < 100; i++ {
		issues = append(issues, model.Issue{
			ID:        fmt.Sprintf("issue-%02d", i),
			Title:     fmt.Sprintf("Issue %d", i),
			Priority:  2,
			IssueType: model.TypeTask,
		})
	}

	tree := NewTreeModel(testTheme())
	tree.Build(issues)
	tree.SetSize(80, 10)

	// Jump to bottom
	tree.JumpToBottom()

	output := tree.View()

	// Should contain "[93-100 of 100]"
	if !strings.Contains(output, "[93-100 of 100]") {
		t.Errorf("position indicator at end not found, got:\n%s", output)
	}
}

// TestTreeModeBlockingHierarchyCyclesAndViewport verifies TreeModeBlocking builds
// blocker->dependent chains, breaks pure cycles deterministically without dropping nodes,
// keeps View() within height, and scrolls off-screen targets via SelectByID (bv-apal.52).
func TestTreeModeBlockingHierarchyCyclesAndViewport(t *testing.T) {
	issues := []model.Issue{
		{ID: "BLK-ROOT", Title: "Root Blocker", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask},
		{
			ID: "BLK-MID", Title: "Mid Dependent", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "BLK-MID", DependsOnID: "BLK-ROOT", Type: model.DepBlocks}},
		},
		{
			ID: "BLK-LEAF", Title: "Leaf Dependent", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "BLK-LEAF", DependsOnID: "BLK-MID", Type: model.DepBlocks}},
		},
		// Disconnected pure 2-node blocking cycle: CYC-A <-> CYC-B
		{
			ID: "CYC-A", Title: "Cycle A", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeBug,
			Dependencies: []*model.Dependency{{IssueID: "CYC-A", DependsOnID: "CYC-B", Type: model.DepBlocks}},
		},
		{
			ID: "CYC-B", Title: "Cycle B", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeBug,
			Dependencies: []*model.Dependency{{IssueID: "CYC-B", DependsOnID: "CYC-A", Type: model.DepBlocks}},
		},
		// Unrelated standalone issue without blocking edges
		{ID: "SOLO-1", Title: "Standalone Task", Status: model.StatusOpen, Priority: 3, IssueType: model.TypeTask},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.SetSize(100, 12)
	tree.Build(issues)

	// In Hierarchy mode with zero parent-child edges, header hints Blocking Tree mode.
	hierOut := tree.View()
	if !strings.Contains(hierOut, "[Hierarchy]") || !strings.Contains(hierOut, "m: Blocking Tree") {
		t.Fatalf("expected Hierarchy header badge and Blocking Tree hint when no parent-child deps exist, got:\n%s", hierOut)
	}

	// Switch to Blocking Chain mode via CycleMode.
	tree.CycleMode()
	if tree.Mode() != TreeModeBlocking {
		t.Fatalf("expected TreeModeBlocking after CycleMode, got %v", tree.Mode())
	}

	blkOut := tree.View()
	if !strings.Contains(blkOut, "[Blocking Chain]") {
		t.Fatalf("expected [Blocking Chain] mode badge, got:\n%s", blkOut)
	}
	if strings.Contains(blkOut, "SOLO-1") {
		t.Fatalf("expected non-blocking standalone issue SOLO-1 excluded from Blocking Chain roots, got:\n%s", blkOut)
	}
	for _, wantID := range []string{"BLK-ROOT", "BLK-MID", "BLK-LEAF", "CYC-A", "CYC-B"} {
		if !strings.Contains(blkOut, wantID) {
			t.Fatalf("expected %s visible in Blocking Chain tree (including cycle fallback), got:\n%s", wantID, blkOut)
		}
	}

	// Verify View() height never exceeds configured height even with many nodes + scroll footer.
	var many []model.Issue
	many = append(many, model.Issue{ID: "R-00", Title: "Root", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeEpic})
	for i := 1; i <= 30; i++ {
		many = append(many, model.Issue{
			ID:       fmt.Sprintf("D-%02d", i),
			Title:    fmt.Sprintf("Dep %d", i),
			Status:   model.StatusOpen,
			Priority: 1,
			Dependencies: []*model.Dependency{
				{IssueID: fmt.Sprintf("D-%02d", i), DependsOnID: "R-00", Type: model.DepBlocks},
			},
		})
	}
	tree.SetSize(90, 10)
	tree.Build(many)
	outTall := tree.View()
	if lines := strings.Split(outTall, "\n"); len(lines) > 10 {
		t.Fatalf("expected TreeModel.View() <= 10 lines, got %d lines:\n%s", len(lines), outTall)
	}

	// SelectByID must scroll off-screen target into the visible viewport.
	if !tree.SelectByID("D-28") {
		t.Fatal("expected SelectByID(D-28) to succeed")
	}
	outSelected := tree.View()
	if !strings.Contains(outSelected, "D-28") {
		t.Fatalf("expected SelectByID(D-28) to scroll D-28 into viewport, got:\n%s", outSelected)
	}
}

func countAllTreeNodes(nodes []*IssueTreeNode) int {
	total := 0
	for _, n := range nodes {
		if n == nil {
			continue
		}
		total++
		total += countAllTreeNodes(n.Children)
	}
	return total
}

func TestTreeModeBlockingWaveDAGLinearBoundAndPerformance(t *testing.T) {
	// 15 layers x 4 beads = 60 issues, 14 * 16 = 224 blocking edges (plus duplicate parallel edges).
	// Unpruned path enumeration would allocate 4^15 > 10^9 nodes; DAG subtree deduplication bounds this to O(V + E).
	const (
		layers = 15
		width  = 4
	)
	issues := make([]model.Issue, 0, layers*width)
	for layer := 0; layer < layers; layer++ {
		for col := 0; col < width; col++ {
			id := fmt.Sprintf("W%02d-B%d", layer, col)
			iss := model.Issue{
				ID:        id,
				Title:     fmt.Sprintf("Wave %d Bead %d", layer, col),
				Status:    model.StatusOpen,
				Priority:  1,
				IssueType: model.TypeTask,
			}
			if layer > 0 {
				for prevCol := 0; prevCol < width; prevCol++ {
					blockerID := fmt.Sprintf("W%02d-B%d", layer-1, prevCol)
					iss.Dependencies = append(iss.Dependencies, &model.Dependency{
						IssueID:     id,
						DependsOnID: blockerID,
						Type:        model.DepBlocks,
					})
					// Add duplicate parallel blocking edge on wave 0 -> wave 1 to verify deduplication.
					if layer == 1 && prevCol == 0 {
						iss.Dependencies = append(iss.Dependencies, &model.Dependency{
							IssueID:     id,
							DependsOnID: blockerID,
							Type:        model.DepBlocks,
						})
					}
				}
			}
			issues = append(issues, iss)
		}
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.SetSize(120, 40)
	tree.Build(issues)

	start := time.Now()
	tree.SetMode(TreeModeBlocking)
	elapsed := time.Since(start)
	if elapsed >= 100*time.Millisecond {
		t.Fatalf("SetMode(TreeModeBlocking) on 15x4 wave DAG took %v, want < 100ms", elapsed)
	}

	totalNodes := countAllTreeNodes(tree.roots)
	if totalNodes > 350 {
		t.Fatalf("expected O(V+E) bounded node count <= 350, got %d", totalNodes)
	}
	if len(tree.roots) != width {
		t.Fatalf("expected %d wave-0 roots, got %d", width, len(tree.roots))
	}
	// Parallel blocking edge W00-B0 -> W01-B* must be deduplicated to exactly 4 children.
	if got := len(tree.roots[0].Children); got != width {
		t.Fatalf("expected parallel blocking edges deduplicated to %d children on W00-B0, got %d", width, got)
	}

	// Every issue in issueMap must point to its primary expanded node (never overwritten by SharedRef leaf copy).
	for layer := 0; layer < layers-1; layer++ {
		for col := 0; col < width; col++ {
			id := fmt.Sprintf("W%02d-B%d", layer, col)
			primary := tree.issueMap[id]
			if primary == nil {
				t.Fatalf("missing %s in tree.issueMap", id)
			}
			if primary.SharedRef || len(primary.Children) != width {
				t.Fatalf("expected primary node for %s with %d children and SharedRef=false, got children=%d SharedRef=%v",
					id, width, len(primary.Children), primary.SharedRef)
			}
		}
	}

	// Second root W00-B1 must still visibly list wave-1 children as SharedRef leaf nodes ("↪").
	secondRoot := tree.roots[1]
	if len(secondRoot.Children) != width {
		t.Fatalf("expected W00-B1 to retain %d visible downstream children, got %d", width, len(secondRoot.Children))
	}
	for _, ch := range secondRoot.Children {
		if !ch.SharedRef || len(ch.Children) != 0 {
			t.Fatalf("expected shared DAG child %s under W00-B1 to be leaf SharedRef=true, got SharedRef=%v children=%d",
				ch.Issue.ID, ch.SharedRef, len(ch.Children))
		}
	}

	tree.ExpandAll()
	rendered := tree.View()
	if !strings.Contains(rendered, "↪") {
		t.Fatalf("expected shared DAG reference indicator '↪' in rendered Blocking view, got:\n%s", rendered)
	}
}

func TestTreeModeBlockingPreservesHierarchyStateAndDiskFile(t *testing.T) {
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	beadsDir := filepath.Join(t.TempDir(), ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(beadsDir, "tree-state.json")

	issues := []model.Issue{
		{ID: "EPIC-1", Title: "Epic One", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeEpic},
		{
			ID: "TASK-1", Title: "Task One", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "TASK-1", DependsOnID: "EPIC-1", Type: model.DepParentChild},
			},
		},
		{
			ID: "SUB-1", Title: "Subtask One", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "SUB-1", DependsOnID: "TASK-1", Type: model.DepParentChild},
				{IssueID: "SUB-1", DependsOnID: "EPIC-2", Type: model.DepBlocks},
			},
		},
		{
			ID: "EPIC-2", Title: "Epic Two Blocker", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeEpic,
		},
		{
			ID: "TASK-2", Title: "Task Two", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "TASK-2", DependsOnID: "EPIC-2", Type: model.DepParentChild},
				{IssueID: "TASK-2", DependsOnID: "EPIC-1", Type: model.DepBlocks},
			},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.SetBeadsDir(beadsDir)
	tree.SetSize(100, 30)
	tree.Build(issues)

	// Customize Hierarchy expand state: collapse EPIC-1, keep EPIC-2 expanded.
	if !tree.SelectByID("EPIC-1") {
		t.Fatal("expected SelectByID(EPIC-1) in Hierarchy mode")
	}
	tree.ToggleExpand() // collapses EPIC-1 and persists .beads/tree-state.json
	if tree.issueMap["EPIC-1"].Expanded {
		t.Fatal("expected EPIC-1 collapsed in Hierarchy mode")
	}
	if !tree.issueMap["EPIC-2"].Expanded {
		t.Fatal("expected EPIC-2 expanded in Hierarchy mode")
	}

	wantDiskBytes, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("expected Hierarchy tree-state.json written at %s: %v", statePath, err)
	}

	// Switch to Blocking mode and perform destructive expand/collapse mutations.
	tree.SetMode(TreeModeBlocking)
	tree.CollapseAll()
	tree.ExpandAll()
	tree.CollapseAll()
	if tree.SelectByID("EPIC-1") {
		tree.ToggleExpand()
	}

	// Disk file MUST remain byte-for-byte identical during TreeModeBlocking mutations.
	gotDiskDuringBlocking, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("expected tree-state.json still readable: %v", err)
	}
	if string(gotDiskDuringBlocking) != string(wantDiskBytes) {
		t.Fatalf("TreeModeBlocking corrupted .beads/tree-state.json!\ngot:\n%s\nwant:\n%s",
			string(gotDiskDuringBlocking), string(wantDiskBytes))
	}

	// Switch back to Hierarchy mode: EPIC-1 must still be collapsed and EPIC-2 expanded!
	tree.SetMode(TreeModeHierarchy)
	if tree.issueMap["EPIC-1"].Expanded {
		t.Fatal("expected EPIC-1 to remain collapsed after returning from Blocking -> Hierarchy")
	}
	if !tree.issueMap["EPIC-2"].Expanded {
		t.Fatal("expected EPIC-2 to remain expanded after returning from Blocking -> Hierarchy")
	}
	if !tree.issueMap["TASK-1"].Expanded {
		t.Fatal("expected TASK-1 depth-1 default expanded preserved after Blocking CollapseAll")
	}

	gotDiskAfterReturn, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotDiskAfterReturn) != string(wantDiskBytes) {
		t.Fatalf("returning to Hierarchy altered .beads/tree-state.json:\ngot:\n%s\nwant:\n%s",
			string(gotDiskAfterReturn), string(wantDiskBytes))
	}
}

func TestTreeModeBlockingBFSMinimumDepthSharedRefJumpAndCollapsedSelect(t *testing.T) {
	// Deep P0 chain R1 -> D1 -> D2 -> D3 -> D4 -> A -> B -> C (A at depth 5 behind default-collapsed D2)
	// AND shallow P2 root P2 -> A -> B -> C (A at depth 1 under P2).
	// Raw DFS from P0 R1 would claim A -> B -> C at depth 5 and hide it under collapsed D2;
	// minimum-depth BFS must make P2 -> A -> B -> C the primary expanded subtree!
	issues := []model.Issue{
		{ID: "R1", Title: "Deep Root P0", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeEpic},
		{
			ID: "D1", Title: "Deep 1", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "D1", DependsOnID: "R1", Type: model.DepBlocks}},
		},
		{
			ID: "D2", Title: "Deep 2 Default Collapsed", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "D2", DependsOnID: "D1", Type: model.DepBlocks}},
		},
		{
			ID: "D3", Title: "Deep 3", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "D3", DependsOnID: "D2", Type: model.DepBlocks}},
		},
		{
			ID: "D4", Title: "Deep 4", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "D4", DependsOnID: "D3", Type: model.DepBlocks}},
		},
		{ID: "P2", Title: "Shallow Root P2", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeEpic},
		{
			ID: "A", Title: "Shared Subtree Head", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "A", DependsOnID: "D4", Type: model.DepBlocks},
				{IssueID: "A", DependsOnID: "P2", Type: model.DepBlocks},
			},
		},
		{
			ID: "B", Title: "Shared Mid", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "B", DependsOnID: "A", Type: model.DepBlocks}},
		},
		{
			ID: "C", Title: "Shared Leaf", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "C", DependsOnID: "B", Type: model.DepBlocks}},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.SetSize(110, 30)
	tree.SetMode(TreeModeBlocking)
	tree.Build(issues)

	// 1) P2 -> A -> B -> C is the primary subtree at depth 1..3, so A and B are visible immediately in flatList.
	primaryA := tree.issueMap["A"]
	if primaryA == nil || primaryA.SharedRef || primaryA.Parent == nil || primaryA.Parent.Issue.ID != "P2" || primaryA.Depth != 1 {
		t.Fatalf("expected primary A at depth 1 under P2, got %+v", primaryA)
	}
	visibleIDs := make(map[string]bool, len(tree.flatList))
	for _, n := range tree.flatList {
		if n != nil && n.Issue != nil && !n.SharedRef {
			visibleIDs[n.Issue.ID] = true
		}
	}
	if !visibleIDs["A"] || !visibleIDs["B"] {
		t.Fatalf("expected shallow primary A and B immediately visible in flatList without expanding D2, got %v", visibleIDs)
	}

	// Verify depth-5 occurrence under D4 is SharedRef=true with no children.
	nodeD4 := tree.issueMap["D4"]
	if nodeD4 == nil || len(nodeD4.Children) != 1 || !nodeD4.Children[0].SharedRef || len(nodeD4.Children[0].Children) != 0 {
		t.Fatalf("expected D4 -> A at depth 5 to be leaf SharedRef=true, got %+v", nodeD4)
	}

	// 2) Expand R1 chain so depth-5 SharedRef A is visible, collapse P2 so primary A is hidden,
	// then press Enter (ToggleExpand) and l (ExpandOrMoveToChild) on SharedRef A -> jumps to primary A!
	tree.ExpandAll()
	nodeP2 := tree.issueMap["P2"]
	nodeP2.Expanded = false
	tree.rebuildFlatList()

	findSharedA := func() int {
		for idx, n := range tree.flatList {
			if n != nil && n.SharedRef && n.Issue != nil && n.Issue.ID == "A" {
				return idx
			}
		}
		return -1
	}

	sharedIdx := findSharedA()
	if sharedIdx < 0 {
		t.Fatal("expected depth-5 SharedRef A visible after ExpandAll")
	}
	tree.cursor = sharedIdx
	tree.ToggleExpand()
	if sel := tree.SelectedNode(); sel == nil || sel.SharedRef || sel.Issue.ID != "A" || sel.Parent != nodeP2 || !nodeP2.Expanded {
		t.Fatalf("ToggleExpand on SharedRef A should expand P2 and jump to primary A, got %+v (P2.Expanded=%v)", sel, nodeP2.Expanded)
	}

	// Repeat with Collapse P2 + ExpandOrMoveToChild ('l' / '→').
	nodeP2.Expanded = false
	tree.rebuildFlatList()
	sharedIdx = findSharedA()
	if sharedIdx < 0 {
		t.Fatal("expected depth-5 SharedRef A visible for ExpandOrMoveToChild test")
	}
	tree.cursor = sharedIdx
	tree.ExpandOrMoveToChild()
	if sel := tree.SelectedNode(); sel == nil || sel.SharedRef || sel.Issue.ID != "A" || sel.Parent != nodeP2 || !nodeP2.Expanded {
		t.Fatalf("ExpandOrMoveToChild on SharedRef A should expand P2 and jump to primary A, got %+v", sel)
	}

	// 3) CollapseAll hides C behind collapsed P2 -> A -> B; SelectByID("C") must reveal and focus C.
	tree.CollapseAll()
	if !tree.SelectByID("C") {
		t.Fatal("expected SelectByID(C) to succeed even when ancestors P2, A, B are collapsed")
	}
	if sel := tree.SelectedNode(); sel == nil || sel.SharedRef || sel.Issue.ID != "C" {
		t.Fatalf("expected SelectByID(C) to focus primary C, got %+v", sel)
	}
	if !tree.issueMap["P2"].Expanded || !tree.issueMap["A"].Expanded || !tree.issueMap["B"].Expanded {
		t.Fatal("expected SelectByID(C) to expand collapsed ancestors P2, A, and B")
	}
}

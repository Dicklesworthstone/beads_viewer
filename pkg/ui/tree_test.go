package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func newTreeTestTheme() Theme {
	return DefaultTheme(lipgloss.NewRenderer(nil))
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
	if !strings.Contains(hierOut, "[Hierarchy]") || !strings.Contains(hierOut, "Blocking Tree mode") {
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

func TestTreeDetailPaneToggleCursorScrollAndResponsiveLayout(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	longDesc := strings.Builder{}
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&longDesc, "Detail paragraph line %02d for root epic verification.\n\n", i)
	}
	issues := []model.Issue{
		{
			ID:          "EPIC-1",
			Title:       "Root Epic Alpha",
			Description: longDesc.String(),
			Status:      model.StatusOpen,
			Priority:    1,
			IssueType:   model.TypeEpic,
			Assignee:    "alice",
			Labels:      []string{"backend", "core"},
			CreatedAt:   now.Add(-48 * time.Hour),
			UpdatedAt:   now.Add(-2 * time.Hour),
		},
		{
			ID:          "TASK-2",
			Title:       "Child Task Beta",
			Description: "Child task specific body text.",
			Status:      model.StatusInProgress,
			Priority:    2,
			IssueType:   model.TypeTask,
			Assignee:    "bob",
			Labels:      []string{"ui"},
			CreatedAt:   now.Add(-24 * time.Hour),
			UpdatedAt:   now.Add(-1 * time.Hour),
			Dependencies: []*model.Dependency{
				{IssueID: "TASK-2", DependsOnID: "EPIC-1", Type: model.DepParentChild},
			},
		},
	}

	tree := NewTreeModel(newTreeTestTheme())
	tree.SetReferenceTime(now)
	tree.SetSize(120, 30)
	tree.Build(issues)

	// Default is hidden (preserves classic full-width tree rendering).
	if tree.IsDetailShown() {
		t.Fatal("expected tree details pane hidden by default")
	}
	defaultView := ansi.Strip(tree.View())
	if strings.Contains(defaultView, "DETAILS") || strings.Contains(defaultView, "Detail paragraph line 01") {
		t.Fatalf("default tree view should not render details pane:\n%s", defaultView)
	}

	// Toggle on at wide size -> side-by-side split showing EPIC-1 details.
	tree.ToggleDetail()
	if !tree.IsDetailShown() {
		t.Fatal("expected tree details pane shown after ToggleDetail")
	}
	mode, _, _, _, _ := tree.detailLayout()
	if mode != treeDetailSideBySide {
		t.Fatalf("expected side-by-side detail layout at 120x30, got %v", mode)
	}
	wideOut := tree.View()
	widePlain := ansi.Strip(wideOut)
	if !strings.Contains(widePlain, "DETAILS") || !strings.Contains(widePlain, "Detail paragraph line 01") || !strings.Contains(widePlain, "EPIC-1") {
		t.Fatalf("expected wide tree view to show EPIC-1 details:\n%s", widePlain)
	}
	if !strings.Contains(widePlain, "Subtree:") || !strings.Contains(widePlain, "@alice") {
		t.Fatalf("expected subtree rollup and assignee in tree details:\n%s", widePlain)
	}
	if gotH := len(strings.Split(wideOut, "\n")); gotH > 30 {
		t.Fatalf("wide split height %d exceeded 30", gotH)
	}
	for i, ln := range strings.Split(wideOut, "\n") {
		if w := ansi.StringWidth(ln); w > 120 {
			t.Fatalf("wide split line %d width %d exceeded 120: %q", i, w, ansi.Strip(ln))
		}
	}

	// Scroll details down and verify offset advances, then scroll back up.
	tree.DetailScrollDown(6)
	if tree.DetailYOffset() <= 0 {
		t.Fatalf("expected DetailScrollDown to advance YOffset, got %d", tree.DetailYOffset())
	}
	scrolledY := tree.DetailYOffset()
	tree.DetailScrollUp(3)
	if tree.DetailYOffset() >= scrolledY {
		t.Fatalf("expected DetailScrollUp to decrease YOffset from %d, got %d", scrolledY, tree.DetailYOffset())
	}

	// Moving cursor to child updates displayed details and resets detail scroll to top.
	tree.MoveDown()
	if gotID := tree.GetSelectedID(); gotID != "TASK-2" {
		t.Fatalf("expected cursor on TASK-2, got %q", gotID)
	}
	childPlain := ansi.Strip(tree.View())
	if !strings.Contains(childPlain, "Child task specific body text.") || !strings.Contains(childPlain, "Parent:") {
		t.Fatalf("expected details pane to update to TASK-2 with parent context:\n%s", childPlain)
	}
	if strings.Contains(childPlain, "Detail paragraph line 01") {
		t.Fatalf("stale EPIC-1 description remained after moving to TASK-2:\n%s", childPlain)
	}
	if tree.DetailYOffset() != 0 {
		t.Fatalf("expected detail scroll reset to 0 on selection change, got %d", tree.DetailYOffset())
	}

	// Reload with updated description must invalidate detail cache (no stale content).
	updatedIssues := append([]model.Issue(nil), issues...)
	updatedIssues[1].Description = "Reloaded child description after refresh."
	tree.BuildFromIssues(updatedIssues)
	reloadedPlain := ansi.Strip(tree.View())
	if !strings.Contains(reloadedPlain, "Reloaded child description after refresh.") || strings.Contains(reloadedPlain, "Child task specific body text.") {
		t.Fatalf("expected BuildFromIssues to refresh details content:\n%s", reloadedPlain)
	}

	// Responsive fallback checks across wide, stacked narrow, and ultra-narrow/short sizes.
	sizeCases := []struct {
		name     string
		w, h     int
		wantMode treeDetailLayoutMode
	}{
		{"ultra_wide", 220, 60, treeDetailSideBySide},
		{"min_wide", 100, 30, treeDetailSideBySide},
		{"narrow_stacked_80x24", 80, 24, treeDetailStacked},
		{"narrow_stacked_60x20", 60, 20, treeDetailStacked},
		{"too_narrow_35x20", 35, 20, treeDetailHidden},
		{"too_short_80x12", 80, 12, treeDetailHidden},
	}
	for _, tc := range sizeCases {
		t.Run(tc.name, func(t *testing.T) {
			tree.SetSize(tc.w, tc.h)
			gotMode, _, _, _, _ := tree.detailLayout()
			if gotMode != tc.wantMode {
				t.Fatalf("size %dx%d: detailLayout mode=%v, want %v", tc.w, tc.h, gotMode, tc.wantMode)
			}
			out := tree.View()
			lines := strings.Split(out, "\n")
			if len(lines) > tc.h {
				t.Fatalf("size %dx%d: rendered %d lines, want <= %d", tc.w, tc.h, len(lines), tc.h)
			}
			for i, ln := range lines {
				if w := ansi.StringWidth(ln); w > tc.w {
					t.Fatalf("size %dx%d: line %d width %d > %d: %q", tc.w, tc.h, i, w, tc.w, ansi.Strip(ln))
				}
			}
			plain := ansi.Strip(out)
			if tc.wantMode == treeDetailHidden {
				if strings.Contains(plain, "DETAILS") {
					t.Fatalf("size %dx%d: auto-hidden narrow view should not render DETAILS box:\n%s", tc.w, tc.h, plain)
				}
			} else {
				if !strings.Contains(plain, "DETAILS") || !strings.Contains(plain, "TASK-2") || !strings.Contains(plain, "Child Task Beta") {
					t.Fatalf("size %dx%d: expected DETAILS box with current issue header:\n%s", tc.w, tc.h, plain)
				}
				if tc.wantMode == treeDetailSideBySide && !strings.Contains(plain, "Reloaded child description") {
					t.Fatalf("size %dx%d: expected side-by-side DETAILS box to show description:\n%s", tc.w, tc.h, plain)
				}
				if tc.wantMode == treeDetailStacked {
					tree.DetailScrollDown(10)
					scrolledPlain := ansi.Strip(tree.View())
					if !strings.Contains(scrolledPlain, "Reloaded child description") {
						t.Fatalf("size %dx%d: expected scrolling stacked DETAILS box to reveal description:\n%s", tc.w, tc.h, scrolledPlain)
					}
					tree.DetailScrollUp(10)
				}
			}
		})
	}

	// Toggle off restores full-width tree without details.
	tree.SetSize(120, 30)
	tree.ToggleDetail()
	if tree.IsDetailShown() {
		t.Fatal("expected second ToggleDetail to hide details pane")
	}
	if strings.Contains(ansi.Strip(tree.View()), "DETAILS") {
		t.Fatal("DETAILS box still rendered after hiding")
	}
}

func TestModelTreeDetailPaneKeysAndDecoupledListState(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	longDesc := strings.Repeat("Long tree issue description line for ctrl+j/k scrolling.\n\n", 25)
	issues := []model.Issue{
		{
			ID:          "T-ROOT",
			Title:       "Tree Root Issue",
			Description: longDesc,
			Status:      model.StatusOpen,
			Priority:    1,
			IssueType:   model.TypeEpic,
			CreatedAt:   now.Add(-48 * time.Hour),
			UpdatedAt:   now.Add(-2 * time.Hour),
		},
		{
			ID:          "T-CHILD",
			Title:       "Tree Child Issue",
			Description: "Unique child detail content marker.",
			Status:      model.StatusOpen,
			Priority:    2,
			IssueType:   model.TypeTask,
			CreatedAt:   now.Add(-24 * time.Hour),
			UpdatedAt:   now.Add(-1 * time.Hour),
			Dependencies: []*model.Dependency{
				{IssueID: "T-CHILD", DependsOnID: "T-ROOT", Type: model.DepParentChild},
			},
		},
	}

	m := NewModel(issues, nil, "")
	u, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
	m = u.(*Model)

	// Record main flat-list split state before entering Tree View.
	origSplit := m.isSplitView
	origFilter := m.currentFilter

	// Enter Tree View via 'E' -> details ALWAYS start hidden even when flat split view was on (#218).
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("E")})
	m = u.(*Model)
	if m.focused != focusTree || !m.isTreeView {
		t.Fatalf("expected focusTree + isTreeView after 'E', got focused=%v isTreeView=%v", m.focused, m.isTreeView)
	}
	if m.treeDetailsEnabled || m.tree.IsDetailShown() {
		t.Fatal("expected tree details hidden on entering Tree presentation")
	}

	// Tab with details disabled must NOT implicitly enable details (#218).
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = u.(*Model)
	if m.focused != focusTree || m.treeDetailsEnabled {
		t.Fatalf("expected Tab with details disabled to be a no-op, got focused=%v details=%v", m.focused, m.treeDetailsEnabled)
	}

	// Footer advertises \ details alongside expand/mode/list.
	footerPlain := ansi.Strip(m.renderFooter())
	if !strings.Contains(footerPlain, "details") || !strings.Contains(footerPlain, "expand") {
		t.Fatalf("expected tree footer to include details and expand hints, got: %q", footerPlain)
	}

	// Toggle details with 'd' (or '\') while staying in focusTree on wide terminal.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	m = u.(*Model)
	if m.focused != focusTree || !m.treeDetailsEnabled {
		t.Fatalf("expected 'd' to open details inside focusTree, got focused=%v details=%v", m.focused, m.treeDetailsEnabled)
	}
	viewWithRoot := ansi.Strip(m.View())
	if !strings.Contains(viewWithRoot, "Long tree issue description line") {
		t.Fatalf("expected Tree split render to include T-ROOT details:\n%s", viewWithRoot)
	}

	// ctrl+j / ctrl+k scrolls tree details viewport even when shortcuts sidebar is open.
	m.showShortcutsSidebar = true
	if m.canScrollShortcutsSidebar("ctrl+j") || m.canScrollShortcutsSidebar("ctrl+k") {
		t.Fatal("shortcuts sidebar must not steal ctrl+j/ctrl+k when tree details pane is open")
	}
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlJ})
	m = u.(*Model)
	if m.viewport.YOffset <= 0 {
		t.Fatalf("expected ctrl+j to scroll tree details down, got YOffset=%d", m.viewport.YOffset)
	}
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	m = u.(*Model)
	if m.viewport.YOffset != 0 {
		t.Fatalf("expected ctrl+k to scroll tree details back to 0, got YOffset=%d", m.viewport.YOffset)
	}
	m.showShortcutsSidebar = false

	// When details are enabled, Tab switches focus between focusTree and focusDetail without leaving tree.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = u.(*Model)
	if !m.isTreeView || m.focused != focusDetail {
		t.Fatalf("expected Tab with details enabled to focus detail pane inside tree, got isTreeView=%v focused=%v", m.isTreeView, m.focused)
	}
	// Details scroll independently when focused.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	m = u.(*Model)
	if m.viewport.YOffset <= 0 || m.tree.GetSelectedID() != "T-ROOT" {
		t.Fatalf("expected j in focusDetail to scroll details independently (y=%d, sel=%q)", m.viewport.YOffset, m.tree.GetSelectedID())
	}
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = u.(*Model)
	if !m.isTreeView || m.focused != focusTree {
		t.Fatalf("expected second Tab to return focus to focusTree, got isTreeView=%v focused=%v", m.isTreeView, m.focused)
	}

	// Navigate down with 'j' -> details follow cursor to T-CHILD while staying in focusTree.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	m = u.(*Model)
	if m.focused != focusTree || m.tree.GetSelectedID() != "T-CHILD" {
		t.Fatalf("expected cursor on T-CHILD in focusTree, got focused=%v id=%q", m.focused, m.tree.GetSelectedID())
	}
	viewWithChild := ansi.Strip(m.View())
	if !strings.Contains(viewWithChild, "Unique child detail content marker.") {
		t.Fatalf("expected details pane to follow cursor to T-CHILD:\n%s", viewWithChild)
	}

	// Toggle off with '\' and back on with '\' (zero collision with flat-list split state).
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("\\")})
	m = u.(*Model)
	if m.focused != focusTree || m.treeDetailsEnabled {
		t.Fatalf("expected '\\' to hide tree details inside focusTree, got focused=%v details=%v", m.focused, m.treeDetailsEnabled)
	}
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("\\")})
	m = u.(*Model)
	if m.focused != focusTree || !m.treeDetailsEnabled {
		t.Fatalf("expected second '\\' to reopen tree details inside focusTree, got focused=%v details=%v", m.focused, m.treeDetailsEnabled)
	}

	// Exiting Tree presentation via 'E' hides tree details and restores flat list layout & selection.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("E")})
	m = u.(*Model)
	if m.focused != focusList || m.isTreeView || m.treeDetailsEnabled {
		t.Fatalf("expected 'E' to exit to focusList and hide tree details, got focused=%v isTree=%v details=%v", m.focused, m.isTreeView, m.treeDetailsEnabled)
	}
	if m.isSplitView != origSplit || m.currentFilter != origFilter {
		t.Fatalf("flat list state mutated after tree details session: split=%v (want %v) filter=%q (want %q)",
			m.isSplitView, origSplit, m.currentFilter, origFilter)
	}

	// Re-entering Tree via 'E' starts with details hidden again; Tab stays a no-op until details are enabled.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("E")})
	m = u.(*Model)
	if m.focused != focusTree || m.treeDetailsEnabled {
		t.Fatalf("expected clean tree-only re-entry, got focused=%v details=%v", m.focused, m.treeDetailsEnabled)
	}
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = u.(*Model)
	if m.focused != focusTree || m.treeDetailsEnabled {
		t.Fatalf("expected Tab to remain no-op when details hidden, got focused=%v details=%v", m.focused, m.treeDetailsEnabled)
	}

	// Verify keybindings registry documents unified Tree keys cleanly.
	for _, key := range []string{"d", "\\", "ctrl+j", "ctrl+k", "tab", "o", "c", "r", "L", "/", "s", "S"} {
		if !m.keyRegistry.HasBinding(focusTree, key) {
			t.Errorf("expected keyRegistry to document focusTree binding %q", key)
		}
	}
}

// TestTreeMainListPresentationUnification verifies all #218 acceptance criteria:
// shared filtering/search/sorting, flat<->tree state & selection preservation,
// missing-parent root promotion, Hierarchy + Blocking Chain modes, narrow full-screen
// details, resize visibility, actions, and reload removal without stale details.
func TestTreeMainListPresentationUnification(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID: "EPIC-CLOSED", Title: "Closed Parent Epic", Status: model.StatusClosed,
			Priority: 0, IssueType: model.TypeEpic, SourceRepo: "repo-a",
			Labels: []string{"backend"}, CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: now.Add(-48 * time.Hour),
			Description: "Closed parent epic details",
		},
		{
			ID: "TASK-OPEN-LOW", Title: "Open Child Low Priority", Status: model.StatusOpen,
			Priority: 3, IssueType: model.TypeTask, SourceRepo: "repo-a",
			Labels: []string{"backend"}, CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now.Add(-1 * time.Hour),
			Description: "Low priority open child details",
			Dependencies: []*model.Dependency{
				{IssueID: "TASK-OPEN-LOW", DependsOnID: "EPIC-CLOSED", Type: model.DepParentChild},
			},
		},
		{
			ID: "TASK-OPEN-HIGH", Title: "Open Child High Priority", Status: model.StatusOpen,
			Priority: 1, IssueType: model.TypeTask, SourceRepo: "repo-a",
			Labels: []string{"frontend"}, CreatedAt: now.Add(-12 * time.Hour), UpdatedAt: now.Add(-10 * time.Hour),
			Description: "High priority open child details",
			Dependencies: []*model.Dependency{
				{IssueID: "TASK-OPEN-HIGH", DependsOnID: "EPIC-CLOSED", Type: model.DepParentChild},
				{IssueID: "TASK-OPEN-HIGH", DependsOnID: "TASK-OPEN-LOW", Type: model.DepBlocks},
			},
		},
		{
			ID: "TASK-OTHER-REPO", Title: "Separate Repo Task", Status: model.StatusOpen,
			Priority: 2, IssueType: model.TypeTask, SourceRepo: "repo-b",
			Labels: []string{"backend"}, CreatedAt: now.Add(-6 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour),
			Description: "Other repo details",
		},
	}

	m := NewModel(issues, nil, "")
	defer m.Stop()
	u, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 34})
	m = u.(*Model)

	// 1. Flat -> Tree hides details unconditionally even when flat split view is active;
	// selection transfers from flat list to tree.
	if !m.isSplitView {
		t.Fatal("expected flat list split view enabled at 140 cols")
	}
	m.selectVisibleListItemByID("TASK-OPEN-HIGH")
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("E")})
	m = u.(*Model)
	if !m.isTreeView || m.focused != focusTree || m.treeDetailsEnabled {
		t.Fatalf("expected tree presentation with details hidden, got isTree=%v focused=%v details=%v",
			m.isTreeView, m.focused, m.treeDetailsEnabled)
	}
	if got := m.tree.GetSelectedID(); got != "TASK-OPEN-HIGH" {
		t.Fatalf("expected selection preserved across flat->tree, got %q", got)
	}

	// 2. Filter open ('o') without leaving tree: closed parent EPIC-CLOSED must NOT reappear;
	// its matching children become roots!
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	m = u.(*Model)
	if !m.isTreeView || m.focused != focusTree || m.currentFilter != "open" {
		t.Fatalf("expected 'o' filter inside tree, got isTree=%v focused=%v filter=%q",
			m.isTreeView, m.focused, m.currentFilter)
	}
	if _, found := m.tree.issueMap["EPIC-CLOSED"]; found {
		t.Fatal("filtered-out closed parent must not reappear in tree")
	}
	if _, found := m.tree.issueMap["TASK-OPEN-HIGH"]; !found {
		t.Fatal("matching child TASK-OPEN-HIGH must appear as a root when parent is filtered out")
	}
	if len(m.tree.roots) != 3 {
		t.Fatalf("expected 3 open root issues (matching flat list), got %d", len(m.tree.roots))
	}
	// Flat and tree must contain the exact same matching issue ID set.
	if len(m.visibleListIssues()) != len(m.tree.issueMap) {
		t.Fatalf("flat count (%d) != tree count (%d)", len(m.visibleListIssues()), len(m.tree.issueMap))
	}

	// 3. Ready filter ('r') excludes blocked TASK-OPEN-HIGH without leaving tree.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	m = u.(*Model)
	if !m.isTreeView || m.focused != focusTree || m.currentFilter != "ready" {
		t.Fatalf("expected 'r' filter inside tree, got isTree=%v focused=%v filter=%q",
			m.isTreeView, m.focused, m.currentFilter)
	}
	if _, blockedStillPresent := m.tree.issueMap["TASK-OPEN-HIGH"]; blockedStillPresent {
		t.Fatal("blocked issue must be excluded under ready filter in tree")
	}

	// 4. Label picker ('L') filters by label without leaving tree.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("L")})
	m = u.(*Model)
	if !m.showLabelPicker {
		t.Fatal("expected 'L' in tree to open label picker")
	}
	// Pick first label and press Enter -> stays in focusTree!
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = u.(*Model)
	if m.showLabelPicker || !m.isTreeView || m.focused != focusTree || !strings.HasPrefix(m.currentFilter, "label:") {
		t.Fatalf("expected label filter applied inside tree, got picker=%v isTree=%v focused=%v filter=%q",
			m.showLabelPicker, m.isTreeView, m.focused, m.currentFilter)
	}

	// 5. Reset to open filter and verify shared sort ('s') orders roots/siblings without breaking hierarchy.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	m = u.(*Model)
	// Cycle sort mode until SortUpdated so TASK-OPEN-LOW (most recently updated) comes before TASK-OPEN-HIGH.
	for range 12 {
		if m.sortMode == SortUpdated {
			break
		}
		u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
		m = u.(*Model)
	}
	if m.sortMode != SortUpdated {
		t.Fatalf("failed to cycle to SortUpdated in tree, got %v", m.sortMode)
	}
	if len(m.tree.roots) < 2 || m.tree.roots[0].Issue.ID != "TASK-OPEN-LOW" {
		t.Fatalf("expected SortUpdated root order to put most-recently-updated TASK-OPEN-LOW first, got %v",
			m.tree.roots[0].Issue.ID)
	}

	// 6. Blocking Chain mode ('b') works on the same filtered/sorted set.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("b")})
	m = u.(*Model)
	if m.tree.Mode() != TreeModeBlocking || !m.isTreeView || m.focused != focusTree {
		t.Fatalf("expected Blocking Chain mode in tree, got mode=%v isTree=%v focused=%v",
			m.tree.Mode(), m.isTreeView, m.focused)
	}
	if len(m.tree.roots) == 0 || m.tree.roots[0].Issue.ID != "TASK-OPEN-LOW" {
		t.Fatalf("expected TASK-OPEN-LOW as blocking root in Blocking Chain mode, got roots=%d", len(m.tree.roots))
	}
	// Toggle back to Hierarchy mode.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	m = u.(*Model)
	if m.tree.Mode() != TreeModeHierarchy {
		t.Fatalf("expected Hierarchy mode after 'm', got %v", m.tree.Mode())
	}

	// 7. Shared search ('/') filters tree live and clears cleanly.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	m = u.(*Model)
	if m.list.FilterState() != list.Filtering {
		t.Fatalf("expected '/' in tree to enter list.Filtering, got %v", m.list.FilterState())
	}
	m.refilterListSynchronously(list.FilterApplied, "Separate Repo", "")
	if len(m.tree.issueMap) != 1 || m.tree.issueMap["TASK-OTHER-REPO"] == nil {
		t.Fatalf("expected shared search to narrow tree to TASK-OTHER-REPO, got %d nodes", len(m.tree.issueMap))
	}
	// Empty search result renders clear active filter/search empty state.
	m.refilterListSynchronously(list.FilterApplied, "zzzz-no-such-issue", "")
	emptyView := ansi.Strip(m.View())
	if !strings.Contains(emptyView, "No issues match") {
		t.Fatalf("expected clear empty-result message in tree view:\n%s", emptyView)
	}
	m.clearListFuzzyFilter()
	m.applyFilter()

	// 8. Details toggle on narrow terminal shows full-screen details, scrolls independently,
	// preserves tree expansion & scroll position, Tab switches focus, and reload removal clears stale details!
	u, _ = m.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
	m = u.(*Model)
	m.tree.SelectByID("TASK-OTHER-REPO")
	origOffset := m.tree.viewportOffset
	origExpanded := m.tree.collectExpandOverrides()
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("\\")})
	m = u.(*Model)
	if !m.treeDetailsEnabled || m.focused != focusDetail {
		t.Fatalf("expected narrow '\\' to enable full-screen details and focusDetail, got details=%v focused=%v",
			m.treeDetailsEnabled, m.focused)
	}
	narrowDetailView := ansi.Strip(m.View())
	if !strings.Contains(narrowDetailView, "Separate Repo Task") || !strings.Contains(narrowDetailView, "TASK-OTHER-REPO") {
		t.Fatalf("expected narrow full-screen details for TASK-OTHER-REPO:\n%s", narrowDetailView)
	}
	// Scroll full-screen details to bottom -> description appears independently of tree scroll.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")})
	m = u.(*Model)
	if !strings.Contains(ansi.Strip(m.viewport.View()), "Other repo details") {
		t.Fatalf("expected scrolled narrow full-screen details to include description:\n%s", ansi.Strip(m.viewport.View()))
	}
	if m.tree.viewportOffset != origOffset || len(m.tree.collectExpandOverrides()) != len(origExpanded) {
		t.Fatalf("reading/toggling details mutated tree scroll (%d vs %d) or expansion", m.tree.viewportOffset, origOffset)
	}
	// Tab switches back to tree on narrow terminal while keeping details enabled.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = u.(*Model)
	if m.focused != focusTree || !m.treeDetailsEnabled {
		t.Fatalf("expected Tab on narrow terminal to switch to focusTree keeping details enabled, got focused=%v details=%v",
			m.focused, m.treeDetailsEnabled)
	}

	// 9. Existing issue actions (Batch What-If 'W', copy ID 'y') operate on the selected tree issue.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("W")})
	m = u.(*Model)
	if !m.tree.IsInWhatIfBatch("TASK-OTHER-REPO") {
		t.Fatal("expected 'W' in tree presentation to toggle selected issue into Batch What-If")
	}
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("W")})
	m = u.(*Model)

	// 10. Simulate reload removing the selected issue TASK-OTHER-REPO: details must NOT stay stale!
	kept := make([]model.Issue, 0, len(m.issues))
	for _, iss := range m.issues {
		if iss.ID != "TASK-OTHER-REPO" {
			kept = append(kept, iss)
		}
	}
	m.issues = kept
	m.issueMap = make(map[string]*model.Issue, len(m.issues))
	for i := range m.issues {
		m.issueMap[m.issues[i].ID] = &m.issues[i]
	}
	m.applyFilter()
	if strings.Contains(ansi.Strip(m.viewportContent), "TASK-OTHER-REPO") || strings.Contains(ansi.Strip(m.viewport.View()), "Other repo details") {
		t.Fatalf("stale details persisted after selected issue was removed on reload (selected=%q):\n%s",
			m.tree.GetSelectedID(), ansi.Strip(m.viewport.View()))
	}

	// 11. Workspace repo scope filter ('w') works inside tree presentation without leaving tree.
	m.workspaceMode = true
	m.availableRepos = []string{"repo-a", "repo-b"}
	m.activeRepos = map[string]bool{"repo-a": true}
	m.syncSecondaryViewsForRepoScope(m.focused)
	if !m.isTreeView || m.focused != focusTree {
		t.Fatalf("expected repo scope sync to preserve tree presentation, got isTree=%v focused=%v", m.isTreeView, m.focused)
	}
	for id := range m.tree.issueMap {
		if m.issueMap[id].SourceRepo != "repo-a" {
			t.Fatalf("repo filter leaked non-repo-a issue %q into tree", id)
		}
	}
	m.activeRepos = nil
	m.workspaceMode = false
	m.applyFilter()

	// 11b. Semantic/hybrid search toggles (ctrl+s / H) work while focused on tree without leaving tree.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = u.(*Model)
	if !m.isTreeView || m.focused != focusTree {
		t.Fatalf("expected ctrl+s to keep tree presentation active, got isTree=%v focused=%v", m.isTreeView, m.focused)
	}
	if m.semanticSearch != nil && !m.semanticSearchEnabled {
		t.Fatalf("expected ctrl+s in tree presentation to toggle semantic search on (status=%q)", m.statusMsg)
	}
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("H")})
	m = u.(*Model)
	if !m.isTreeView || m.focused != focusTree {
		t.Fatalf("expected 'H' to keep tree presentation active, got isTree=%v focused=%v", m.isTreeView, m.focused)
	}
	if m.semanticSearch != nil && !m.semanticHybridEnabled {
		t.Fatalf("expected 'H' in tree presentation to toggle hybrid search on (status=%q)", m.statusMsg)
	}
	// Toggle semantic search back off cleanly.
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = u.(*Model)

	// 12. Switch back to flat list with 'E' at wide size -> restores original split layout and preserves filter/sort.
	prevViewportWidth := m.viewport.Width
	u, _ = m.Update(tea.WindowSizeMsg{Width: 140, Height: 34})
	m = u.(*Model)
	if m.treeDetailsEnabled && m.viewport.Width == prevViewportWidth && prevViewportWidth != 0 {
		t.Fatalf("expected wide resize with tree details enabled to resize viewport (still %d)", m.viewport.Width)
	}
	if m.tree.GetSelectedID() == "" {
		t.Fatal("expected tree selection to remain valid and visible after resize")
	}
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("E")})
	m = u.(*Model)
	if m.isTreeView || m.focused != focusList || !m.isSplitView {
		t.Fatalf("expected 'E' to restore flat split view, got isTree=%v focused=%v isSplitView=%v",
			m.isTreeView, m.focused, m.isSplitView)
	}
	if m.currentFilter != "open" || m.sortMode != SortUpdated {
		t.Fatalf("expected filter/sort preserved when returning to flat list, got filter=%q sort=%v",
			m.currentFilter, m.sortMode)
	}
}

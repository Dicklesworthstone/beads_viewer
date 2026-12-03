package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
)

func TestComputeTriage_Empty(t *testing.T) {
	triage := ComputeTriage(nil)

	if triage.Meta.Version != "1.0.0" {
		t.Errorf("expected version 1.0.0, got %s", triage.Meta.Version)
	}
	if triage.QuickRef.OpenCount != 0 {
		t.Errorf("expected 0 open count, got %d", triage.QuickRef.OpenCount)
	}
	if len(triage.Recommendations) != 0 {
		t.Errorf("expected 0 recommendations, got %d", len(triage.Recommendations))
	}
}

func TestComputeTriage_BasicIssues(t *testing.T) {
	issues := []model.Issue{
		{
			ID:        "test-1",
			Title:     "First issue",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			UpdatedAt: time.Now().Add(-24 * time.Hour),
		},
		{
			ID:        "test-2",
			Title:     "Second issue",
			Status:    model.StatusOpen,
			Priority:  2,
			IssueType: model.TypeBug,
			UpdatedAt: time.Now().Add(-48 * time.Hour),
		},
		{
			ID:        "test-3",
			Title:     "Closed issue",
			Status:    model.StatusClosed,
			Priority:  1,
			IssueType: model.TypeTask,
		},
	}

	triage := ComputeTriage(issues)

	// Check counts
	if triage.QuickRef.OpenCount != 2 {
		t.Errorf("expected 2 open, got %d", triage.QuickRef.OpenCount)
	}
	if triage.ProjectHealth.Counts.Closed != 1 {
		t.Errorf("expected 1 closed, got %d", triage.ProjectHealth.Counts.Closed)
	}
	if triage.ProjectHealth.Counts.Total != 3 {
		t.Errorf("expected 3 total, got %d", triage.ProjectHealth.Counts.Total)
	}

	// Should have recommendations for open issues
	if len(triage.Recommendations) == 0 {
		t.Error("expected at least one recommendation")
	}

	// Pure graph data does not identify an executable live tracker route.
	if triage.Commands.ListReady != "" {
		t.Errorf("unexpected unbound tracker command: %s", triage.Commands.ListReady)
	}
}

func TestComputeTriageRecommendationLabelsJSON(t *testing.T) {
	for _, tc := range []struct {
		name   string
		labels []string
	}{
		{name: "nil"},
		{name: "empty", labels: []string{}},
		{name: "populated", labels: []string{"backend", "machine readable"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := ComputeTriage([]model.Issue{{
				ID: "labels-1", Title: "Label JSON contract", Status: model.StatusOpen,
				Priority: 1, IssueType: model.TypeTask, Labels: tc.labels,
			}})
			if len(result.Recommendations) != 1 {
				t.Fatalf("expected one recommendation, got %d", len(result.Recommendations))
			}
			encoded, err := json.Marshal(result.Recommendations[0])
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &fields); err != nil {
				t.Fatal(err)
			}
			var labels []string
			if err := json.Unmarshal(fields["labels"], &labels); err != nil {
				t.Fatalf("labels is not a JSON array: %s: %v", fields["labels"], err)
			}
			if labels == nil || len(labels) != len(tc.labels) {
				t.Fatalf("expected labels array %v, got %s", tc.labels, fields["labels"])
			}
			for i, want := range tc.labels {
				if labels[i] != want {
					t.Fatalf("label %d: want %q, got %q", i, want, labels[i])
				}
			}
		})
	}
}

// TestComputeTriage_CountSemantics pins the strict count semantics from
// issue #165 on a mixed-status fixture: open_count/blocked_count must equal
// the canonical by_status counts, the legacy aggregates live on
// not_closed/not_actionable, and the partition invariant
// not_closed == actionable + not_actionable holds.
func TestComputeTriage_CountSemantics(t *testing.T) {
	now := time.Now()
	issues := []model.Issue{
		// 2 strictly open: one actionable, one dependency-blocked.
		{ID: "open-1", Title: "Open actionable", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, UpdatedAt: now},
		{ID: "open-2", Title: "Open but dep-blocked", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, UpdatedAt: now,
			Dependencies: []*model.Dependency{{DependsOnID: "open-1", Type: model.DepBlocks}}},
		// 1 in_progress.
		{ID: "wip-1", Title: "In progress", Status: model.StatusInProgress, Priority: 1, IssueType: model.TypeBug, UpdatedAt: now},
		// 1 status-blocked (also dependency-blocked).
		{ID: "blk-1", Title: "Status blocked", Status: model.StatusBlocked, Priority: 2, IssueType: model.TypeTask, UpdatedAt: now,
			Dependencies: []*model.Dependency{{DependsOnID: "open-1", Type: model.DepBlocks}}},
		// 1 deferred.
		{ID: "def-1", Title: "Deferred", Status: model.StatusDeferred, Priority: 3, IssueType: model.TypeTask, UpdatedAt: now},
		// The remaining recognized live statuses also belong to not_closed.
		{ID: "draft-1", Title: "Draft", Status: model.StatusDraft, Priority: 3, IssueType: model.TypeTask, UpdatedAt: now},
		{ID: "pinned-1", Title: "Pinned", Status: model.StatusPinned, Priority: 3, IssueType: model.TypeTask, UpdatedAt: now},
		{ID: "hooked-1", Title: "Hooked", Status: model.StatusHooked, Priority: 3, IssueType: model.TypeTask, UpdatedAt: now},
		{ID: "review-1", Title: "Review", Status: model.StatusReview, Priority: 3, IssueType: model.TypeTask, UpdatedAt: now},
		// 1 closed + 1 tombstone (both closed-like).
		{ID: "done-1", Title: "Closed", Status: model.StatusClosed, Priority: 1, IssueType: model.TypeTask, UpdatedAt: now},
		{ID: "ghost-1", Title: "Tombstone", Status: model.StatusTombstone, Priority: 1, IssueType: model.TypeTask, UpdatedAt: now},
	}

	triage := ComputeTriage(issues)
	counts := triage.ProjectHealth.Counts
	qr := triage.QuickRef

	// Strict status counts must mirror by_status exactly.
	if counts.Open != counts.ByStatus["open"] {
		t.Errorf("counts.open=%d must equal by_status.open=%d", counts.Open, counts.ByStatus["open"])
	}
	if counts.Blocked != counts.ByStatus["blocked"] {
		t.Errorf("counts.blocked=%d must equal by_status.blocked=%d", counts.Blocked, counts.ByStatus["blocked"])
	}
	if qr.OpenCount != counts.ByStatus["open"] {
		t.Errorf("quick_ref.open_count=%d must equal by_status.open=%d", qr.OpenCount, counts.ByStatus["open"])
	}
	if qr.BlockedCount != counts.ByStatus["blocked"] {
		t.Errorf("quick_ref.blocked_count=%d must equal by_status.blocked=%d", qr.BlockedCount, counts.ByStatus["blocked"])
	}

	// Absolute expectations for this fixture.
	if counts.Open != 2 {
		t.Errorf("expected 2 strictly open, got %d", counts.Open)
	}
	if counts.Blocked != 1 {
		t.Errorf("expected 1 status-blocked, got %d", counts.Blocked)
	}
	if counts.Closed != 2 {
		t.Errorf("expected 2 closed-like (closed+tombstone), got %d", counts.Closed)
	}
	if counts.NotClosed != 9 {
		t.Errorf("expected 9 not closed, got %d", counts.NotClosed)
	}
	// Legacy aggregates survive under the new names: not_closed is the old
	// "open" (every status except closed/tombstone) and dependency_blocked
	// is the old "blocked" (non-closed && !actionable).
	if counts.NotClosed != counts.Total-counts.Closed {
		t.Errorf("not_closed=%d must equal total-closed=%d", counts.NotClosed, counts.Total-counts.Closed)
	}

	// Partition invariant: not_closed == actionable + not_actionable.
	if counts.NotClosed != counts.Actionable+counts.DependencyBlocked {
		t.Errorf("partition invariant violated: not_closed=%d, actionable=%d, dependency_blocked=%d",
			counts.NotClosed, counts.Actionable, counts.DependencyBlocked)
	}
	if qr.NotClosedCount != qr.ActionableCount+qr.NotActionableCount {
		t.Errorf("quick_ref partition invariant violated: not_closed_count=%d, actionable_count=%d, not_actionable_count=%d",
			qr.NotClosedCount, qr.ActionableCount, qr.NotActionableCount)
	}

	// QuickRef mirrors HealthCounts.
	if qr.NotClosedCount != counts.NotClosed {
		t.Errorf("quick_ref.not_closed_count=%d must equal counts.not_closed=%d", qr.NotClosedCount, counts.NotClosed)
	}
	if qr.NotActionableCount != counts.DependencyBlocked {
		t.Errorf("quick_ref.not_actionable_count=%d must equal counts.dependency_blocked=%d", qr.NotActionableCount, counts.DependencyBlocked)
	}
	if qr.InProgressCount != counts.ByStatus["in_progress"] {
		t.Errorf("quick_ref.in_progress_count=%d must equal by_status.in_progress=%d", qr.InProgressCount, counts.ByStatus["in_progress"])
	}
}

func TestComputeTriage_IgnoresTombstoneIssues(t *testing.T) {
	issues := []model.Issue{
		{
			ID:        "ghost",
			Title:     "Deleted issue",
			Status:    model.StatusTombstone,
			Priority:  0,
			IssueType: model.TypeTask,
		},
		{
			ID:        "live",
			Title:     "Depends on ghost",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			UpdatedAt: time.Now().Add(-24 * time.Hour),
			Dependencies: []*model.Dependency{
				{DependsOnID: "ghost", Type: model.DepBlocks},
			},
		},
	}

	triage := ComputeTriage(issues)

	if triage.QuickRef.OpenCount != 1 {
		t.Errorf("expected 1 open (tombstones excluded), got %d", triage.QuickRef.OpenCount)
	}
	if triage.QuickRef.ActionableCount != 1 {
		t.Errorf("expected 1 actionable (tombstone blockers ignored), got %d", triage.QuickRef.ActionableCount)
	}
	if triage.QuickRef.BlockedCount != 0 {
		t.Errorf("expected 0 blocked (tombstone blockers ignored), got %d", triage.QuickRef.BlockedCount)
	}
	if triage.QuickRef.NotActionableCount != 0 {
		t.Errorf("expected 0 not actionable (tombstone blockers ignored), got %d", triage.QuickRef.NotActionableCount)
	}

	for _, rec := range triage.Recommendations {
		if rec.ID == "ghost" {
			t.Fatalf("tombstone issue should never be recommended")
		}
	}
	for _, pick := range triage.QuickRef.TopPicks {
		if pick.ID == "ghost" {
			t.Fatalf("tombstone issue should never appear in top_picks")
		}
	}
	for _, b := range triage.BlockersToClear {
		if b.ID == "ghost" {
			t.Fatalf("tombstone issue should never appear in blockers_to_clear")
		}
	}
}

func TestComputeTriage_WithDependencies(t *testing.T) {
	issues := []model.Issue{
		{
			ID:        "blocker",
			Title:     "Blocker issue",
			Status:    model.StatusOpen,
			Priority:  0,
			IssueType: model.TypeTask,
			UpdatedAt: time.Now(),
		},
		{
			ID:        "blocked",
			Title:     "Blocked issue",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			UpdatedAt: time.Now(),
			Dependencies: []*model.Dependency{
				{DependsOnID: "blocker", Type: model.DepBlocks},
			},
		},
	}

	triage := ComputeTriage(issues)

	// One should be dependency-blocked (not actionable). Both issues have
	// status "open", so the strict blocked_count stays 0 (#165).
	if triage.QuickRef.NotActionableCount != 1 {
		t.Errorf("expected 1 not actionable, got %d", triage.QuickRef.NotActionableCount)
	}
	if triage.QuickRef.BlockedCount != 0 {
		t.Errorf("expected 0 status-blocked, got %d", triage.QuickRef.BlockedCount)
	}
	if triage.QuickRef.ActionableCount != 1 {
		t.Errorf("expected 1 actionable, got %d", triage.QuickRef.ActionableCount)
	}

	// Blocker should appear in blockers_to_clear
	found := false
	for _, b := range triage.BlockersToClear {
		if b.ID == "blocker" && b.UnblocksCount == 1 {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected blocker to appear in blockers_to_clear")
	}
}

func TestComputeTriage_TopPicks(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 2, UpdatedAt: time.Now()},
		{ID: "b", Title: "B", Status: model.StatusOpen, Priority: 1, UpdatedAt: time.Now()},
		{ID: "c", Title: "C", Status: model.StatusOpen, Priority: 0, UpdatedAt: time.Now()},
		{ID: "d", Title: "D", Status: model.StatusOpen, Priority: 3, UpdatedAt: time.Now()},
	}

	triage := ComputeTriage(issues)

	// Should have top picks
	if len(triage.QuickRef.TopPicks) == 0 {
		t.Error("expected top picks")
	}
	if len(triage.QuickRef.TopPicks) > 3 {
		t.Errorf("expected max 3 top picks, got %d", len(triage.QuickRef.TopPicks))
	}
}

func TestClaimableRecommendationRejectsCommandUnsafeID(t *testing.T) {
	rec := Recommendation{
		ID:     "--help",
		Status: string(model.StatusOpen),
		Type:   string(model.TypeTask),
	}
	if isClaimableRecommendation(rec, time.Time{}, nil, nil) {
		t.Fatal("option-shaped bead ID was exposed as a claimable recommendation")
	}
	commands := buildCommands(model.Issue{ID: rec.ID}.Actions(false))
	if commands.ClaimTop != "" || commands.ShowTop != "" {
		t.Fatalf("unsafe bead ID leaked into commands: %+v", commands)
	}
}

func TestComputeTriageWithOptions(t *testing.T) {
	issues := make([]model.Issue, 20)
	for i := 0; i < 20; i++ {
		issues[i] = model.Issue{
			ID:        string(rune('a' + i)),
			Title:     "Issue " + string(rune('A'+i)),
			Status:    model.StatusOpen,
			Priority:  i % 4,
			UpdatedAt: time.Now().Add(-time.Duration(i) * 24 * time.Hour),
		}
	}

	opts := TriageOptions{
		TopN:      5,
		QuickWinN: 3,
		BlockerN:  2,
	}

	triage := ComputeTriageWithOptions(issues, opts)

	if len(triage.Recommendations) > 5 {
		t.Errorf("expected max 5 recommendations, got %d", len(triage.Recommendations))
	}
	if len(triage.QuickWins) > 3 {
		t.Errorf("expected max 3 quick wins, got %d", len(triage.QuickWins))
	}
}

func TestTriageRecommendation_Action(t *testing.T) {
	// Issue in progress for a long time should suggest review
	issues := []model.Issue{
		{
			ID:        "stale-wip",
			Title:     "Stale work in progress",
			Status:    model.StatusInProgress,
			Priority:  1,
			UpdatedAt: time.Now().Add(-20 * 24 * time.Hour), // 20 days old
		},
	}

	triage := ComputeTriage(issues)

	if len(triage.Recommendations) == 0 {
		t.Fatal("expected recommendations")
	}

	rec := triage.Recommendations[0]
	expectedAction := "Check if this is stuck and needs help"
	if rec.Action != expectedAction {
		t.Errorf("expected action '%s' for stale in_progress, got %s", expectedAction, rec.Action)
	}
}

func TestTriageHealthCounts(t *testing.T) {
	issues := []model.Issue{
		{ID: "1", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeBug},
		{ID: "2", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeBug},
		{ID: "3", Status: model.StatusInProgress, Priority: 1, IssueType: model.TypeTask},
		{ID: "4", Status: model.StatusClosed, Priority: 2, IssueType: model.TypeFeature},
		{ID: "5", Status: model.StatusBlocked, Priority: 2, IssueType: model.TypeTask},
	}

	triage := ComputeTriage(issues)
	counts := triage.ProjectHealth.Counts

	if counts.ByType["bug"] != 2 {
		t.Errorf("expected 2 bugs, got %d", counts.ByType["bug"])
	}
	if counts.ByType["task"] != 2 {
		t.Errorf("expected 2 tasks, got %d", counts.ByType["task"])
	}
	if counts.ByPriority[1] != 2 {
		t.Errorf("expected 2 P1, got %d", counts.ByPriority[1])
	}
}

func TestTriageGraphHealth(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Status: model.StatusOpen},
		{ID: "b", Status: model.StatusOpen, Dependencies: []*model.Dependency{{DependsOnID: "a", Type: model.DepBlocks}}},
		{ID: "c", Status: model.StatusOpen, Dependencies: []*model.Dependency{{DependsOnID: "b", Type: model.DepBlocks}}},
	}

	triage := ComputeTriage(issues)
	graph := triage.ProjectHealth.Graph

	if graph.NodeCount != 3 {
		t.Errorf("expected 3 nodes, got %d", graph.NodeCount)
	}
	if graph.EdgeCount != 2 {
		t.Errorf("expected 2 edges, got %d", graph.EdgeCount)
	}
	if graph.HasCycles {
		t.Error("expected no cycles")
	}
}

func TestTriageWithCycles(t *testing.T) {
	// Create a cycle: a -> b -> a
	issues := []model.Issue{
		{ID: "a", Status: model.StatusOpen, Dependencies: []*model.Dependency{{DependsOnID: "b", Type: model.DepBlocks}}},
		{ID: "b", Status: model.StatusOpen, Dependencies: []*model.Dependency{{DependsOnID: "a", Type: model.DepBlocks}}},
	}

	opts := TriageOptions{WaitForPhase2: true}
	triage := ComputeTriageWithOptions(issues, opts)
	graph := triage.ProjectHealth.Graph

	if !graph.HasCycles {
		t.Error("expected cycles to be detected")
	}
	if graph.CycleCount == 0 {
		t.Error("expected cycle count > 0")
	}
}

func TestProjectVelocityComputed(t *testing.T) {
	now := time.Date(2025, 12, 16, 0, 0, 0, 0, time.UTC)
	closed := now.Add(-3 * 24 * time.Hour)
	issues := []model.Issue{
		{ID: "A", Status: model.StatusClosed, CreatedAt: now.Add(-10 * 24 * time.Hour), ClosedAt: &closed},
		{ID: "B", Status: model.StatusOpen},
	}
	triage := ComputeTriageWithOptionsAndTime(issues, TriageOptions{}, now)
	if triage.ProjectHealth.Velocity == nil {
		t.Fatalf("expected velocity data")
	}
	v := triage.ProjectHealth.Velocity
	if v.ClosedLast7Days != 1 || len(v.Weekly) == 0 {
		t.Fatalf("unexpected velocity %+v", v)
	}
	if v.AvgDaysToClose <= 0 {
		t.Fatalf("expected avg days to close > 0, got %.2f", v.AvgDaysToClose)
	}
}

func TestComputeProjectVelocity_BoundaryInclusivity(t *testing.T) {
	now := time.Date(2025, 12, 16, 0, 0, 0, 0, time.UTC)
	weekAgo := now.Add(-7 * 24 * time.Hour)
	monthAgo := now.Add(-30 * 24 * time.Hour)

	issues := []model.Issue{
		{ID: "week-boundary", Status: model.StatusClosed, CreatedAt: weekAgo.Add(-24 * time.Hour), ClosedAt: &weekAgo},
		{ID: "month-boundary", Status: model.StatusClosed, CreatedAt: monthAgo.Add(-24 * time.Hour), ClosedAt: &monthAgo},
	}

	v := ComputeProjectVelocity(issues, now, 4)
	if v == nil {
		t.Fatal("expected velocity, got nil")
	}
	if v.ClosedLast7Days != 1 {
		t.Fatalf("ClosedLast7Days: expected 1, got %d", v.ClosedLast7Days)
	}
	if v.ClosedLast30Days != 2 {
		t.Fatalf("ClosedLast30Days: expected 2, got %d", v.ClosedLast30Days)
	}
}

func TestTriageEmptyCommands(t *testing.T) {
	// When there are no open issues, commands should be gracefully handled
	issues := []model.Issue{
		{ID: "closed-1", Status: model.StatusClosed},
	}

	triage := ComputeTriage(issues)

	if triage.Commands.ClaimTop != "" {
		t.Errorf("unexpected ClaimTop fallback: %q", triage.Commands.ClaimTop)
	}
}

func TestTriageNoRecommendationsCommands(t *testing.T) {
	// Empty project
	triage := ComputeTriage(nil)

	// Empty input has no verified repository for tracker inspection.
	if triage.Commands.ListReady != "" {
		t.Errorf("unexpected unbound tracker command: %s", triage.Commands.ListReady)
	}
	if triage.Commands.ClaimTop != "" {
		t.Errorf("unexpected ClaimTop fallback: %q", triage.Commands.ClaimTop)
	}
}

func TestComputeTriage_ParentBlockedChildNotTopPickOrClaim(t *testing.T) {
	now := time.Date(2026, 4, 22, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID:        "blocker",
			Title:     "Root blocker",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			UpdatedAt: now,
		},
		{
			ID:        "parent",
			Title:     "Blocked parent",
			Status:    model.StatusOpen,
			Priority:  0,
			IssueType: model.TypeTask,
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{DependsOnID: "blocker", Type: model.DepBlocks},
			},
		},
		{
			ID:        "child",
			Title:     "High-priority child",
			Status:    model.StatusOpen,
			Priority:  0,
			IssueType: model.TypeTask,
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{DependsOnID: "parent", Type: model.DepParentChild},
			},
		},
	}

	triage := ComputeTriageWithOptionsAndTime(issues, TriageOptions{WaitForPhase2: true}, now)

	if triage.QuickRef.ActionableCount != 1 {
		t.Fatalf("expected only the root blocker to be actionable, got %d", triage.QuickRef.ActionableCount)
	}
	// Parent and child are dependency-blocked but their status is "open",
	// so they count under not_actionable_count, not the strict
	// blocked_count (#165).
	if triage.QuickRef.NotActionableCount != 2 {
		t.Fatalf("expected parent and child not actionable, got %d", triage.QuickRef.NotActionableCount)
	}
	if triage.QuickRef.BlockedCount != 0 {
		t.Fatalf("expected 0 status-blocked, got %d", triage.QuickRef.BlockedCount)
	}

	for _, pick := range triage.QuickRef.TopPicks {
		if pick.ID == "parent" || pick.ID == "child" {
			t.Fatalf("blocked issue %q must not appear in top picks", pick.ID)
		}
	}
	if len(triage.QuickRef.TopPicks) == 0 || triage.QuickRef.TopPicks[0].ID != "blocker" {
		t.Fatalf("expected blocker to be the top actionable pick, got %+v", triage.QuickRef.TopPicks)
	}

	// Graph readiness alone cannot manufacture a live tracker route.
	expectedClaim := ""
	if triage.Commands.ClaimTop != expectedClaim {
		t.Fatalf("expected claim_top %q, got %q", expectedClaim, triage.Commands.ClaimTop)
	}

	var childRec *Recommendation
	var parentRec *Recommendation
	for i := range triage.Recommendations {
		switch triage.Recommendations[i].ID {
		case "child":
			childRec = &triage.Recommendations[i]
		case "parent":
			parentRec = &triage.Recommendations[i]
		}
	}
	if childRec == nil {
		t.Fatal("expected child recommendation to remain visible with blocked_by context")
	}
	if len(childRec.BlockedBy) != 1 || childRec.BlockedBy[0] != "parent" {
		t.Fatalf("expected child blocked_by parent, got %v", childRec.BlockedBy)
	}
	if parentRec == nil {
		t.Fatal("expected parent recommendation to remain visible with blocked_by context")
	}
	if len(parentRec.BlockedBy) != 1 || parentRec.BlockedBy[0] != "blocker" {
		t.Fatalf("expected parent blocked_by blocker, got %v", parentRec.BlockedBy)
	}
}

// TestComputeTriage_ParentChildOpenParentDoesNotBlockChild verifies that
// when a child has ONLY a parent-child rollup edge to an OPEN, UNBLOCKED
// parent, the child is treated as ready work — not as "blocked by parent".
// This matches `br ready`'s semantics (beads_rust's
// compute_blocked_issues_map_impl excludes parent-child from direct blocker
// edges; an open parent only propagates blocking down to its descendants
// when the parent ITSELF is transitively blocked).
//
// History:
//
//   - bv-96 / a010545 added an aggressive rule that treated every open
//     parent-child parent as a claim blocker; this test originally asserted
//     that the child must not appear in top picks while the parent was
//     open, encoding that aggressive behavior.
//   - beads_viewer#158 reported this as the inverse of `br ready` — a
//     standalone open parent (rollup container) never gates its child's
//     readiness, and the inverted advice ("Work on parent first to unblock
//     child") was actively misleading agents.
//
// The transitive-blocked case (parent has a real `blocks` predecessor) is
// covered by TestComputeTriage_ParentBlockedChildNotTopPickOrClaim.
func TestComputeTriage_ParentChildOpenParentDoesNotBlockChild(t *testing.T) {
	now := time.Date(2026, 4, 22, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID:        "parent",
			Title:     "Parent issue",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			UpdatedAt: now,
		},
		{
			ID:        "child",
			Title:     "Higher-priority child",
			Status:    model.StatusOpen,
			Priority:  0,
			IssueType: model.TypeTask,
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{DependsOnID: "parent", Type: model.DepParentChild},
			},
		},
	}

	triage := ComputeTriageWithOptionsAndTime(issues, TriageOptions{WaitForPhase2: true}, now)

	// Both parent and child are actionable: the parent has no edges at all,
	// and the child's only edge is a rollup that never gates it.
	if triage.QuickRef.ActionableCount != 2 {
		t.Fatalf("expected both parent and child actionable, got %d", triage.QuickRef.ActionableCount)
	}
	if triage.QuickRef.BlockedCount != 0 {
		t.Fatalf("expected zero blocked issues, got %d", triage.QuickRef.BlockedCount)
	}
	if triage.QuickRef.NotActionableCount != 0 {
		t.Fatalf("expected zero not-actionable issues, got %d", triage.QuickRef.NotActionableCount)
	}

	var childRec *Recommendation
	for i := range triage.Recommendations {
		if triage.Recommendations[i].ID == "child" {
			childRec = &triage.Recommendations[i]
			break
		}
	}
	if childRec == nil {
		t.Fatal("expected child recommendation to be present")
	}
	if len(childRec.BlockedBy) != 0 {
		t.Fatalf("child.BlockedBy = %v, want empty (parent-child to open parent is not a blocker)", childRec.BlockedBy)
	}
}

func TestTriageInProgressAction(t *testing.T) {
	// Test the different staleness thresholds for in_progress items
	tests := []struct {
		name           string
		daysOld        int
		expectedAction string
	}{
		{"fresh in_progress", 5, "Continue work on this issue"},            // < 7 days - in_progress gets "Continue"
		{"moderate in_progress", 12, "Continue work on this issue"},        // 7-14 days - in_progress gets "Continue"
		{"stale in_progress", 20, "Check if this is stuck and needs help"}, // > 14 days - check if stuck
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issues := []model.Issue{
				{
					ID:        "wip",
					Title:     tt.name,
					Status:    model.StatusInProgress,
					Priority:  1,
					UpdatedAt: time.Now().Add(-time.Duration(tt.daysOld) * 24 * time.Hour),
				},
			}

			triage := ComputeTriage(issues)
			if len(triage.Recommendations) == 0 {
				t.Fatal("expected recommendations")
			}

			rec := triage.Recommendations[0]
			if rec.Action != tt.expectedAction {
				t.Errorf("expected action %q, got %q (staleness: %.2f)",
					tt.expectedAction, rec.Action, rec.Breakdown.StalenessNorm)
			}
		})
	}
}

// ============================================================================
// Tests for bv-147 Triage Scoring
// ============================================================================

func TestComputeTriageScores_Empty(t *testing.T) {
	scores := ComputeTriageScores(nil)
	if scores != nil {
		t.Errorf("expected nil for empty issues, got %d scores", len(scores))
	}
}

func TestComputeTriageScores_BasicIssues(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "High priority", Status: model.StatusOpen, Priority: 0, UpdatedAt: time.Now()},
		{ID: "b", Title: "Medium priority", Status: model.StatusOpen, Priority: 2, UpdatedAt: time.Now()},
		{ID: "c", Title: "Low priority", Status: model.StatusOpen, Priority: 4, UpdatedAt: time.Now()},
	}

	scores := ComputeTriageScores(issues)

	if len(scores) != 3 {
		t.Errorf("expected 3 scores, got %d", len(scores))
	}

	// Should be sorted by triage score descending
	for i := 0; i < len(scores)-1; i++ {
		if scores[i].TriageScore < scores[i+1].TriageScore {
			t.Errorf("scores not sorted descending: %f < %f", scores[i].TriageScore, scores[i+1].TriageScore)
		}
	}

	// Check factors applied includes base and quick_win (no unblock for isolated issues)
	for _, score := range scores {
		hasBase := false
		for _, f := range score.FactorsApplied {
			if f == "base" {
				hasBase = true
			}
		}
		if !hasBase {
			t.Errorf("score for %s missing 'base' factor", score.IssueID)
		}
	}
}

func TestComputeTriageScores_WithUnblocks(t *testing.T) {
	// Create a chain: blocker -> blocked
	issues := []model.Issue{
		{ID: "blocker", Title: "Blocker", Status: model.StatusOpen, Priority: 1, UpdatedAt: time.Now()},
		{
			ID:        "blocked",
			Title:     "Blocked",
			Status:    model.StatusOpen,
			Priority:  0,
			UpdatedAt: time.Now(),
			Dependencies: []*model.Dependency{
				{DependsOnID: "blocker", Type: model.DepBlocks},
			},
		},
	}

	scores := ComputeTriageScores(issues)

	// Find the blocker score
	var blockerScore *TriageScore
	for i := range scores {
		if scores[i].IssueID == "blocker" {
			blockerScore = &scores[i]
			break
		}
	}

	if blockerScore == nil {
		t.Fatal("blocker score not found")
	}

	// Blocker should have unblock boost
	if blockerScore.TriageFactors.UnblockBoost <= 0 {
		t.Errorf("blocker should have positive unblock boost, got %f", blockerScore.TriageFactors.UnblockBoost)
	}

	// Check unblock is in factors applied
	hasUnblock := false
	for _, f := range blockerScore.FactorsApplied {
		if f == "unblock" {
			hasUnblock = true
		}
	}
	if !hasUnblock {
		t.Error("blocker should have 'unblock' in factors applied")
	}
}

func TestComputeTriageScores_QuickWin(t *testing.T) {
	// Issue with no blockers should get quick win boost
	issues := []model.Issue{
		{ID: "easy", Title: "Easy win", Status: model.StatusOpen, Priority: 2, UpdatedAt: time.Now()},
	}

	scores := ComputeTriageScores(issues)

	if len(scores) != 1 {
		t.Fatalf("expected 1 score, got %d", len(scores))
	}

	// Should have quick_win factor
	hasQuickWin := false
	for _, f := range scores[0].FactorsApplied {
		if f == "quick_win" {
			hasQuickWin = true
		}
	}
	if !hasQuickWin {
		t.Error("isolated issue should have 'quick_win' in factors applied")
	}
}

func TestComputeTriageScores_PendingFactors(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "Test", Status: model.StatusOpen, Priority: 1, UpdatedAt: time.Now()},
	}

	scores := ComputeTriageScores(issues)

	if len(scores) != 1 {
		t.Fatalf("expected 1 score, got %d", len(scores))
	}

	// Should have pending factors for features not yet enabled
	expectedPending := []string{"label_health", "claim_penalty", "attention_score"}
	for _, expected := range expectedPending {
		found := false
		for _, p := range scores[0].FactorsPending {
			if p == expected {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected '%s' in factors pending", expected)
		}
	}
}

func TestComputeTriageScoresWithOptions_CustomWeights(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "Test", Status: model.StatusOpen, Priority: 1, UpdatedAt: time.Now()},
	}

	opts := TriageScoringOptions{
		BaseScoreWeight:    0.5,
		UnblockBoostWeight: 0.25,
		QuickWinWeight:     0.25,
		UnblockThreshold:   3,
		QuickWinMaxDepth:   1,
	}

	scores := ComputeTriageScoresWithOptions(issues, opts)

	if len(scores) != 1 {
		t.Fatalf("expected 1 score, got %d", len(scores))
	}

	// Triage score should be different from base score (due to quick win)
	if scores[0].TriageScore == scores[0].BaseScore {
		t.Error("triage score should differ from base score when quick_win applied")
	}
}

func TestGetBlockerDepth_NoBlockers(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "No blockers", Status: model.StatusOpen},
	}
	analyzer := NewAnalyzer(issues)

	depth := analyzer.GetBlockerDepth("a")
	if depth != 0 {
		t.Errorf("expected depth 0 for issue with no blockers, got %d", depth)
	}
}

func TestGetBlockerDepth_OneLevel(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "Blocker", Status: model.StatusOpen},
		{
			ID:           "b",
			Title:        "Blocked",
			Status:       model.StatusOpen,
			Dependencies: []*model.Dependency{{DependsOnID: "a", Type: model.DepBlocks}},
		},
	}
	analyzer := NewAnalyzer(issues)

	depth := analyzer.GetBlockerDepth("b")
	if depth != 1 {
		t.Errorf("expected depth 1 for issue blocked by one, got %d", depth)
	}
}

func TestGetBlockerDepth_Cycle(t *testing.T) {
	issues := []model.Issue{
		{
			ID:           "a",
			Title:        "A",
			Status:       model.StatusOpen,
			Dependencies: []*model.Dependency{{DependsOnID: "b", Type: model.DepBlocks}},
		},
		{
			ID:           "b",
			Title:        "B",
			Status:       model.StatusOpen,
			Dependencies: []*model.Dependency{{DependsOnID: "a", Type: model.DepBlocks}},
		},
	}
	analyzer := NewAnalyzer(issues)

	depth := analyzer.GetBlockerDepth("a")
	if depth != -1 {
		t.Errorf("expected depth -1 for cyclic dependency, got %d", depth)
	}
}

func TestGetTopTriageScores(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Status: model.StatusOpen, Priority: 0, UpdatedAt: time.Now()},
		{ID: "b", Status: model.StatusOpen, Priority: 1, UpdatedAt: time.Now()},
		{ID: "c", Status: model.StatusOpen, Priority: 2, UpdatedAt: time.Now()},
		{ID: "d", Status: model.StatusOpen, Priority: 3, UpdatedAt: time.Now()},
		{ID: "e", Status: model.StatusOpen, Priority: 4, UpdatedAt: time.Now()},
	}

	top3 := GetTopTriageScores(issues, 3)

	if len(top3) != 3 {
		t.Errorf("expected 3 top scores, got %d", len(top3))
	}

	// Request more than available
	top10 := GetTopTriageScores(issues, 10)
	if len(top10) != 5 {
		t.Errorf("expected 5 scores when requesting 10 from 5, got %d", len(top10))
	}

	if got := GetTopTriageScores(issues, -1); len(got) != 0 {
		t.Errorf("expected no scores for a negative limit, got %d", len(got))
	}
}

func TestDefaultTriageScoringOptions(t *testing.T) {
	opts := DefaultTriageScoringOptions()

	// Weights should sum to 1.0
	totalWeight := opts.BaseScoreWeight + opts.UnblockBoostWeight + opts.QuickWinWeight
	if totalWeight != 1.0 {
		t.Errorf("weights should sum to 1.0, got %f", totalWeight)
	}

	// MVP mode: all optional features off
	if opts.EnableLabelHealth || opts.EnableClaimPenalty || opts.EnableAttentionScore {
		t.Error("MVP mode should have all optional features disabled")
	}
}

// ============================================================================
// Tests for bv-148 Reason Generation
// ============================================================================

func TestGenerateTriageReasons_EmptyContext(t *testing.T) {
	ctx := TriageReasonContext{}
	reasons := GenerateTriageReasons(ctx)

	if reasons.Primary == "" {
		t.Error("expected non-empty primary reason")
	}
	if len(reasons.All) == 0 {
		t.Error("expected at least one reason")
	}
	if reasons.ActionHint == "" {
		t.Error("expected non-empty action hint")
	}
}

func TestGenerateTriageReasonsAcceptsExplicitZeroEpoch(t *testing.T) {
	deferUntil := time.Time{}.Add(time.Hour)
	reasons := GenerateTriageReasons(TriageReasonContext{
		Issue:  &model.Issue{ID: "future", Status: model.StatusOpen, DeferUntil: &deferUntil},
		Now:    time.Time{},
		HasNow: true,
	})
	if !strings.Contains(reasons.ActionHint, "Deferred until") {
		t.Fatalf("zero-epoch action hint=%q, want deferred", reasons.ActionHint)
	}
}

func TestGenerateTriageReasons_UnblockCascade(t *testing.T) {
	ctx := TriageReasonContext{
		Issue: &model.Issue{
			Status: model.StatusOpen,
		},
		UnblocksIDs: []string{"bv-1", "bv-2", "bv-3", "bv-4", "bv-5"},
	}
	reasons := GenerateTriageReasons(ctx)

	// Should have unblock cascade as primary (>=3 unblocks)
	if reasons.Primary == "" {
		t.Error("expected primary reason for unblock cascade")
	}
	if len(reasons.All) < 2 {
		t.Errorf("expected at least 2 reasons (unblock + unclaimed), got %d", len(reasons.All))
	}

	// Check that primary contains unblock info
	foundUnblock := false
	for _, r := range reasons.All {
		if contains(r, "unblocks") || contains(r, "Unblocks") {
			foundUnblock = true
			break
		}
	}
	if !foundUnblock {
		t.Error("expected a reason about unblocking")
	}
}

func TestGenerateTriageReasons_LabelHealth(t *testing.T) {
	issue := &model.Issue{
		ID:     "test-1",
		Labels: []string{"backend", "database"},
	}
	ctx := TriageReasonContext{
		Issue: issue,
		LabelHealth: map[string]int{
			"backend":  45, // Below threshold
			"frontend": 80, // Above threshold
		},
	}
	reasons := GenerateTriageReasons(ctx)

	// Should have label attention reason for backend (health < 60)
	foundLabelReason := false
	for _, r := range reasons.All {
		if contains(r, "backend") && contains(r, "attention") {
			foundLabelReason = true
			break
		}
	}
	if !foundLabelReason {
		t.Error("expected reason about label 'backend' needing attention")
	}
}

func TestGenerateTriageReasons_Staleness(t *testing.T) {
	ctx := TriageReasonContext{
		DaysSinceUpdate: 15,
	}
	reasons := GenerateTriageReasons(ctx)

	// Should have staleness reason
	foundStale := false
	for _, r := range reasons.All {
		if contains(r, "15 days") || contains(r, "activity") {
			foundStale = true
			break
		}
	}
	if !foundStale {
		t.Error("expected reason about staleness")
	}
}

func TestGenerateTriageReasons_QuickWin(t *testing.T) {
	ctx := TriageReasonContext{
		IsQuickWin: true,
	}
	reasons := GenerateTriageReasons(ctx)

	// Should have quick win reason
	foundQuickWin := false
	for _, r := range reasons.All {
		if contains(r, "Low effort") || contains(r, "quick win") {
			foundQuickWin = true
			break
		}
	}
	if !foundQuickWin {
		t.Error("expected reason about quick win")
	}

	// Action hint should mention quick win
	if !contains(reasons.ActionHint, "Quick win") {
		t.Errorf("expected action hint to mention quick win, got: %s", reasons.ActionHint)
	}
}

func TestGenerateTriageReasons_ClaimStatus(t *testing.T) {
	// Unclaimed — requires positive evidence the issue is Open (#149 fix).
	ctx := TriageReasonContext{
		Issue: &model.Issue{
			Status: model.StatusOpen,
		},
		ClaimedByAgent: "",
	}
	reasons := GenerateTriageReasons(ctx)

	foundUnclaimed := false
	for _, r := range reasons.All {
		if contains(r, "unclaimed") {
			foundUnclaimed = true
			break
		}
	}
	if !foundUnclaimed {
		t.Error("expected reason about being unclaimed on Open issue")
	}

	// Open + claimed
	ctx2 := TriageReasonContext{
		Issue: &model.Issue{
			Status: model.StatusOpen,
		},
		ClaimedByAgent: "OtherAgent",
	}
	reasons2 := GenerateTriageReasons(ctx2)

	foundClaimed := false
	for _, r := range reasons2.All {
		if contains(r, "OtherAgent") {
			foundClaimed = true
			break
		}
	}
	if !foundClaimed {
		t.Error("expected reason about being claimed by OtherAgent")
	}

	// Nil-issue defensive contract (#149): with no issue record we must
	// stay silent on claim status rather than guess "unclaimed". The
	// previous behavior happily emitted the unclaimed hint with no
	// context, which (under stale snapshot conditions) was the most
	// plausible source of the IN_PROGRESS + "currently unclaimed"
	// contradiction the user reported.
	ctxNil := TriageReasonContext{ClaimedByAgent: ""}
	reasonsNil := GenerateTriageReasons(ctxNil)
	for _, r := range reasonsNil.All {
		if contains(r, "unclaimed") {
			t.Fatalf("nil-issue context must not emit unclaimed hint; got: %v", reasonsNil.All)
		}
	}

	// Custom non-enum status: the #149 fix tightens the unclaimed hint
	// to require positive Open, but the "Status is X - not ready to
	// claim" message must still fire for any non-empty unrecognized
	// status. Silencing it would be a regression for projects that
	// use custom Status values like "in_review" or "needs_approval".
	ctxCustom := TriageReasonContext{
		Issue: &model.Issue{
			Status: model.Status("needs_approval"),
		},
	}
	reasonsCustom := GenerateTriageReasons(ctxCustom)
	foundStatusMessage := false
	for _, r := range reasonsCustom.All {
		if contains(r, "needs_approval") {
			foundStatusMessage = true
			break
		}
	}
	if !foundStatusMessage {
		t.Fatalf(
			"custom Status value must surface as \"Status is needs_approval\" reason; got: %v",
			reasonsCustom.All,
		)
	}
	for _, r := range reasonsCustom.All {
		if contains(r, "unclaimed") {
			t.Fatalf("custom-status issue must not be described as unclaimed; got: %v", reasonsCustom.All)
		}
	}

	// In progress should not be described as unclaimed.
	ctx3 := TriageReasonContext{
		Issue: &model.Issue{
			Status: model.StatusInProgress,
		},
	}
	reasons3 := GenerateTriageReasons(ctx3)
	for _, r := range reasons3.All {
		if contains(r, "unclaimed") {
			t.Fatalf("did not expect in-progress issue to be described as unclaimed; reasons=%v", reasons3.All)
		}
	}

	foundInProgress := false
	for _, r := range reasons3.All {
		if contains(r, "In progress") {
			foundInProgress = true
			break
		}
	}
	if !foundInProgress {
		t.Fatalf("expected in-progress reason, got: %v", reasons3.All)
	}

	// Blocked and assigned should never be described as unclaimed/available.
	ctx4 := TriageReasonContext{
		Issue: &model.Issue{
			Status: model.StatusBlocked,
		},
		ClaimedByAgent: "CoralBeaver",
	}
	reasons4 := GenerateTriageReasons(ctx4)
	for _, r := range reasons4.All {
		if contains(r, "unclaimed") || contains(r, "available for work") {
			t.Fatalf("did not expect blocked assigned issue to be described as claimable; reasons=%v", reasons4.All)
		}
	}
	if !contains(reasons4.ActionHint, "CoralBeaver") {
		t.Fatalf("expected action hint to point at assignee/blocker resolution, got %q", reasons4.ActionHint)
	}
}

func TestGenerateTriageReasons_BlockedBy(t *testing.T) {
	ctx := TriageReasonContext{
		BlockedByIDs: []string{"bv-10", "bv-11"},
	}
	reasons := GenerateTriageReasons(ctx)

	foundBlocked := false
	for _, r := range reasons.All {
		if contains(r, "Blocked by") {
			foundBlocked = true
			break
		}
	}
	if !foundBlocked {
		t.Error("expected reason about being blocked")
	}

	// Action hint should mention working on blocker
	if !contains(reasons.ActionHint, "bv-10") {
		t.Errorf("expected action hint to mention first blocker, got: %s", reasons.ActionHint)
	}
}

func TestGenerateTriageReasons_HighPriority(t *testing.T) {
	ctx := TriageReasonContext{
		Issue: &model.Issue{
			ID:       "test-1",
			Priority: 0,
		},
	}
	reasons := GenerateTriageReasons(ctx)

	foundPriority := false
	for _, r := range reasons.All {
		if contains(r, "P0") || contains(r, "High priority") {
			foundPriority = true
			break
		}
	}
	if !foundPriority {
		t.Error("expected reason about high priority")
	}
}

func TestGenerateTriageReasons_GraphMetrics(t *testing.T) {
	ctx := TriageReasonContext{
		TriageScore: &TriageScore{
			Breakdown: ScoreBreakdown{
				PageRankNorm:    0.5, // Above 0.3 threshold
				BetweennessNorm: 0.7, // Above 0.5 threshold
			},
		},
	}
	reasons := GenerateTriageReasons(ctx)

	foundBottleneck := false
	foundCentrality := false
	for _, r := range reasons.All {
		if contains(r, "bottleneck") {
			foundBottleneck = true
		}
		if contains(r, "centrality") || contains(r, "PageRank") {
			foundCentrality = true
		}
	}
	if !foundBottleneck {
		t.Error("expected reason about being a bottleneck")
	}
	if !foundCentrality {
		t.Error("expected reason about high centrality")
	}
}

func TestFormatUnblockList_Empty(t *testing.T) {
	result := formatUnblockList(nil)
	if result != "" {
		t.Errorf("expected empty string for nil, got %q", result)
	}
}

func TestFormatUnblockList_Short(t *testing.T) {
	result := formatUnblockList([]string{"bv-1", "bv-2"})
	if result != "bv-1, bv-2" {
		t.Errorf("expected 'bv-1, bv-2', got %q", result)
	}
}

func TestFormatUnblockList_Long(t *testing.T) {
	result := formatUnblockList([]string{"bv-1", "bv-2", "bv-3", "bv-4", "bv-5"})
	if !contains(result, "+3 more") {
		t.Errorf("expected '+3 more' in result, got %q", result)
	}
}

func TestGenerateTriageReasonsForScore(t *testing.T) {
	issues := []model.Issue{
		{
			ID:        "blocker",
			Title:     "Blocker",
			Status:    model.StatusOpen,
			Priority:  1,
			UpdatedAt: time.Now().Add(-10 * 24 * time.Hour), // 10 days old
		},
		{
			ID:        "blocked",
			Title:     "Blocked",
			Status:    model.StatusOpen,
			Priority:  2,
			UpdatedAt: time.Now(),
			Dependencies: []*model.Dependency{
				{DependsOnID: "blocker", Type: model.DepBlocks},
			},
		},
	}

	analyzer := NewAnalyzer(issues)
	triageCtx := NewTriageContext(analyzer)

	// Get triage scores
	scores := ComputeTriageScores(issues)

	// Find blocker score
	var blockerScore TriageScore
	for _, s := range scores {
		if s.IssueID == "blocker" {
			blockerScore = s
			break
		}
	}

	reasons := GenerateTriageReasonsForScore(blockerScore, triageCtx)

	// Should have reasons
	if len(reasons.All) == 0 {
		t.Error("expected at least one reason")
	}
	if reasons.Primary == "" {
		t.Error("expected non-empty primary reason")
	}
	if reasons.ActionHint == "" {
		t.Error("expected non-empty action hint")
	}
}

func TestEnhanceRecommendationWithTriageReasons(t *testing.T) {
	rec := &Recommendation{
		ID:      "test-1",
		Title:   "Test",
		Reasons: []string{"old reason"},
	}

	triageReasons := TriageReasons{
		Primary:    "🎯 Primary reason",
		All:        []string{"🎯 Primary reason", "📊 Secondary reason"},
		ActionHint: "Do this",
	}

	EnhanceRecommendationWithTriageReasons(rec, triageReasons)

	if len(rec.Reasons) != 2 {
		t.Errorf("expected 2 reasons after enhancement, got %d", len(rec.Reasons))
	}
	if rec.Reasons[0] != "🎯 Primary reason" {
		t.Errorf("expected first reason to be primary, got %s", rec.Reasons[0])
	}
}

func TestEnhanceRecommendationWithTriageReasons_NilRec(t *testing.T) {
	// Should not panic
	EnhanceRecommendationWithTriageReasons(nil, TriageReasons{})
}

// Helper function for tests
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 ||
		(len(s) > 0 && len(substr) > 0 && findSubstring(s, substr)))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// ============================================================================
// Tests for bv-87 Track/Label-aware Recommendation Grouping
// ============================================================================

func TestTriageGroupByTrack_Empty(t *testing.T) {
	opts := TriageOptions{GroupByTrack: true}
	triage := ComputeTriageWithOptions(nil, opts)

	if len(triage.RecommendationsByTrack) > 0 {
		t.Errorf("expected empty track groups for nil issues, got %d", len(triage.RecommendationsByTrack))
	}
}

func TestTriageGroupByTrack_SingleTrack(t *testing.T) {
	// All issues in one connected component
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 0, UpdatedAt: time.Now()},
		{
			ID:           "b",
			Title:        "B",
			Status:       model.StatusOpen,
			Priority:     1,
			UpdatedAt:    time.Now(),
			Dependencies: []*model.Dependency{{DependsOnID: "a", Type: model.DepBlocks}},
		},
	}

	opts := TriageOptions{GroupByTrack: true}
	triage := ComputeTriageWithOptions(issues, opts)

	if len(triage.RecommendationsByTrack) == 0 {
		t.Fatal("expected at least one track group")
	}

	// All recommendations should be in one track (connected component)
	totalRecs := 0
	for _, g := range triage.RecommendationsByTrack {
		totalRecs += len(g.Recommendations)
		hasClaimableRec := false
		for _, rec := range g.Recommendations {
			if isClaimableRecommendation(rec, time.Time{}, nil, nil) {
				hasClaimableRec = true
				break
			}
		}
		if hasClaimableRec && g.TopPick == nil {
			t.Errorf("track %s missing top pick", g.TrackID)
		}
	}

	// At least one actionable issue should be in recommendations
	if totalRecs == 0 {
		t.Error("expected recommendations in track groups")
	}
}

func TestTriageGroupByTrack_MultipleTracks(t *testing.T) {
	// Two disconnected components
	issues := []model.Issue{
		{ID: "a1", Title: "A1", Status: model.StatusOpen, Priority: 0, UpdatedAt: time.Now()},
		{
			ID:           "a2",
			Title:        "A2",
			Status:       model.StatusOpen,
			Priority:     1,
			UpdatedAt:    time.Now(),
			Dependencies: []*model.Dependency{{DependsOnID: "a1", Type: model.DepBlocks}},
		},
		{ID: "b1", Title: "B1", Status: model.StatusOpen, Priority: 0, UpdatedAt: time.Now()},
		{
			ID:           "b2",
			Title:        "B2",
			Status:       model.StatusOpen,
			Priority:     1,
			UpdatedAt:    time.Now(),
			Dependencies: []*model.Dependency{{DependsOnID: "b1", Type: model.DepBlocks}},
		},
	}

	opts := TriageOptions{GroupByTrack: true}
	triage := ComputeTriageWithOptions(issues, opts)

	// Should have at least 2 tracks (two disconnected components)
	if len(triage.RecommendationsByTrack) < 2 {
		t.Errorf("expected at least 2 track groups for disconnected issues, got %d", len(triage.RecommendationsByTrack))
	}
}

func TestTriageGroupByLabel_Empty(t *testing.T) {
	opts := TriageOptions{GroupByLabel: true}
	triage := ComputeTriageWithOptions(nil, opts)

	if len(triage.RecommendationsByLabel) > 0 {
		t.Errorf("expected empty label groups for nil issues, got %d", len(triage.RecommendationsByLabel))
	}
}

func TestTriageGroupByLabel_SingleLabel(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 0, Labels: []string{"api"}, UpdatedAt: time.Now()},
		{ID: "b", Title: "B", Status: model.StatusOpen, Priority: 1, Labels: []string{"api"}, UpdatedAt: time.Now()},
	}

	opts := TriageOptions{GroupByLabel: true}
	triage := ComputeTriageWithOptions(issues, opts)

	// Should have one label group for "api"
	foundAPI := false
	for _, g := range triage.RecommendationsByLabel {
		if g.Label == "api" {
			foundAPI = true
			if len(g.Recommendations) != 2 {
				t.Errorf("expected 2 recommendations for 'api' label, got %d", len(g.Recommendations))
			}
			if g.TopPick == nil {
				t.Error("api label group missing top pick")
			}
		}
	}
	if !foundAPI {
		t.Error("expected 'api' label group")
	}
}

func TestTriageGroupByLabel_MultipleLabels(t *testing.T) {
	// Note: The label grouping uses only the PRIMARY label (first label)
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 0, Labels: []string{"api"}, UpdatedAt: time.Now()},
		{ID: "b", Title: "B", Status: model.StatusOpen, Priority: 1, Labels: []string{"frontend"}, UpdatedAt: time.Now()},
		{ID: "c", Title: "C", Status: model.StatusOpen, Priority: 2, Labels: []string{"database"}, UpdatedAt: time.Now()},
	}

	opts := TriageOptions{GroupByLabel: true}
	triage := ComputeTriageWithOptions(issues, opts)

	// Should have 3 label groups (api, frontend, database) - each uses primary label
	labels := make(map[string]bool)
	for _, g := range triage.RecommendationsByLabel {
		labels[g.Label] = true
	}

	if !labels["api"] {
		t.Error("expected 'api' label group")
	}
	if !labels["frontend"] {
		t.Error("expected 'frontend' label group")
	}
	if !labels["database"] {
		t.Error("expected 'database' label group")
	}
}

func TestTriageGroupByLabel_UnlabeledIssues(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 0, Labels: []string{}, UpdatedAt: time.Now()},
		{ID: "b", Title: "B", Status: model.StatusOpen, Priority: 1, Labels: []string{"api"}, UpdatedAt: time.Now()},
	}

	opts := TriageOptions{GroupByLabel: true}
	triage := ComputeTriageWithOptions(issues, opts)

	// Should have an "unlabeled" group
	foundUnlabeled := false
	for _, g := range triage.RecommendationsByLabel {
		if g.Label == "unlabeled" {
			foundUnlabeled = true
			break
		}
	}
	if !foundUnlabeled {
		t.Error("expected 'unlabeled' group for issues without labels")
	}
}

func TestTriageGroupByTrackAndLabel_Both(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 0, Labels: []string{"api"}, UpdatedAt: time.Now()},
		{ID: "b", Title: "B", Status: model.StatusOpen, Priority: 1, Labels: []string{"frontend"}, UpdatedAt: time.Now()},
	}

	opts := TriageOptions{GroupByTrack: true, GroupByLabel: true}
	triage := ComputeTriageWithOptions(issues, opts)

	// Both should be populated
	if len(triage.RecommendationsByTrack) == 0 {
		t.Error("expected track groups when GroupByTrack is true")
	}
	if len(triage.RecommendationsByLabel) == 0 {
		t.Error("expected label groups when GroupByLabel is true")
	}
}

func TestTriageGroupByTrack_TopPickHasHighestScore(t *testing.T) {
	issues := []model.Issue{
		{ID: "low", Title: "Low priority", Status: model.StatusOpen, Priority: 4, UpdatedAt: time.Now()},
		{ID: "high", Title: "High priority", Status: model.StatusOpen, Priority: 0, UpdatedAt: time.Now()},
	}

	opts := TriageOptions{GroupByTrack: true}
	triage := ComputeTriageWithOptions(issues, opts)

	for _, g := range triage.RecommendationsByTrack {
		if g.TopPick == nil || len(g.Recommendations) == 0 {
			continue
		}
		// Top pick should have the highest score in the group
		for _, rec := range g.Recommendations {
			if !isClaimableRecommendation(rec, time.Time{}, nil, nil) {
				continue
			}
			if rec.Score > g.TopPick.Score {
				t.Errorf("track %s: recommendation %s has higher score (%.4f) than top pick %s (%.4f)",
					g.TrackID, rec.ID, rec.Score, g.TopPick.ID, g.TopPick.Score)
			}
		}
	}
}

// ============================================================================
// Tests for bv-runn.11 ComputeTriageFromAnalyzer
// ============================================================================

func TestComputeTriageFromAnalyzer_EquivalentToStandard(t *testing.T) {
	// Fixed time for determinism
	now := time.Date(2025, 12, 16, 12, 0, 0, 0, time.UTC)

	issues := []model.Issue{
		{ID: "blocker", Title: "Blocker", Status: model.StatusOpen, Priority: 0, UpdatedAt: now},
		{ID: "blocked1", Title: "Blocked 1", Status: model.StatusOpen, Priority: 1, UpdatedAt: now, Dependencies: []*model.Dependency{
			{DependsOnID: "blocker", Type: model.DepBlocks},
		}},
		{ID: "blocked2", Title: "Blocked 2", Status: model.StatusOpen, Priority: 2, UpdatedAt: now, Dependencies: []*model.Dependency{
			{DependsOnID: "blocker", Type: model.DepBlocks},
		}},
		{ID: "standalone", Title: "Standalone", Status: model.StatusOpen, Priority: 2, UpdatedAt: now},
	}

	opts := TriageOptions{TopN: 5, QuickWinN: 3, BlockerN: 3}

	// Method 1: Standard entrypoint
	standard := ComputeTriageWithOptionsAndTime(issues, opts, now)

	// Method 2: Using ComputeTriageFromAnalyzer with pre-built analyzer
	analyzer := NewAnalyzer(issues)
	stats := analyzer.AnalyzeAsync(context.Background())
	reused := ComputeTriageFromAnalyzer(analyzer, stats, issues, opts, now)

	// Verify outputs are equivalent (comparing key fields)
	if standard.QuickRef.OpenCount != reused.QuickRef.OpenCount {
		t.Errorf("OpenCount mismatch: standard=%d, reused=%d", standard.QuickRef.OpenCount, reused.QuickRef.OpenCount)
	}
	if standard.QuickRef.ActionableCount != reused.QuickRef.ActionableCount {
		t.Errorf("ActionableCount mismatch: standard=%d, reused=%d", standard.QuickRef.ActionableCount, reused.QuickRef.ActionableCount)
	}
	if standard.QuickRef.BlockedCount != reused.QuickRef.BlockedCount {
		t.Errorf("BlockedCount mismatch: standard=%d, reused=%d", standard.QuickRef.BlockedCount, reused.QuickRef.BlockedCount)
	}
	if len(standard.Recommendations) != len(reused.Recommendations) {
		t.Errorf("Recommendations count mismatch: standard=%d, reused=%d", len(standard.Recommendations), len(reused.Recommendations))
	}
	// Check recommendation order
	for i := range standard.Recommendations {
		if i >= len(reused.Recommendations) {
			break
		}
		if standard.Recommendations[i].ID != reused.Recommendations[i].ID {
			t.Errorf("Recommendation %d ID mismatch: standard=%s, reused=%s", i, standard.Recommendations[i].ID, reused.Recommendations[i].ID)
		}
	}
	if len(standard.BlockersToClear) != len(reused.BlockersToClear) {
		t.Errorf("BlockersToClear count mismatch: standard=%d, reused=%d", len(standard.BlockersToClear), len(reused.BlockersToClear))
	}
}

func TestComputeTriageFromAnalyzer_WithPhase2(t *testing.T) {
	now := time.Date(2025, 12, 16, 12, 0, 0, 0, time.UTC)

	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen, Priority: 0, UpdatedAt: now},
		{ID: "b", Title: "B", Status: model.StatusOpen, Priority: 1, UpdatedAt: now, Dependencies: []*model.Dependency{
			{DependsOnID: "a", Type: model.DepBlocks},
		}},
	}

	// Create analyzer and wait for Phase 2
	analyzer := NewAnalyzer(issues)
	stats := analyzer.AnalyzeAsync(context.Background())
	stats.WaitForPhase2()

	opts := TriageOptions{TopN: 3}
	triage := ComputeTriageFromAnalyzer(analyzer, stats, issues, opts, now)

	// Should have Phase 2 ready
	if !triage.Meta.Phase2Ready {
		t.Error("expected Phase2Ready=true after waiting for Phase 2")
	}

	// Should have recommendations
	if len(triage.Recommendations) == 0 {
		t.Error("expected recommendations")
	}
}

func TestComputeTriageFromAnalyzer_Empty(t *testing.T) {
	now := time.Date(2025, 12, 16, 12, 0, 0, 0, time.UTC)

	analyzer := NewAnalyzer(nil)
	stats := analyzer.AnalyzeAsync(context.Background())
	stats.WaitForPhase2()

	triage := ComputeTriageFromAnalyzer(analyzer, stats, nil, TriageOptions{}, now)

	if triage.QuickRef.OpenCount != 0 {
		t.Errorf("expected 0 open count, got %d", triage.QuickRef.OpenCount)
	}
	if len(triage.Recommendations) != 0 {
		t.Errorf("expected 0 recommendations, got %d", len(triage.Recommendations))
	}
}

// TestBuildTopPicks_FiltersBlockedItems verifies that blocked items are excluded from TopPicks.
// This is critical for --robot-next which should only return actionable items.
// Fixes: https://github.com/Dicklesworthstone/beads_viewer/issues/53
func TestBuildTopPicks_FiltersBlockedItems(t *testing.T) {
	recommendations := []Recommendation{
		{
			ID:          "blocked-high-score",
			Title:       "Blocked but high score",
			Status:      string(model.StatusOpen),
			Score:       100.0,
			BlockedBy:   []string{"blocker-1"},
			UnblocksIDs: []string{},
		},
		{
			ID:          "actionable-1",
			Title:       "Actionable item 1",
			Status:      string(model.StatusOpen),
			Score:       80.0,
			BlockedBy:   nil, // Not blocked
			UnblocksIDs: []string{"downstream-1"},
		},
		{
			ID:          "blocked-medium-score",
			Title:       "Another blocked item",
			Status:      string(model.StatusOpen),
			Score:       70.0,
			BlockedBy:   []string{"blocker-2", "blocker-3"},
			UnblocksIDs: []string{},
		},
		{
			ID:          "actionable-2",
			Title:       "Actionable item 2",
			Status:      string(model.StatusOpen),
			Score:       60.0,
			BlockedBy:   []string{}, // Empty slice = not blocked
			UnblocksIDs: []string{},
		},
		{
			ID:          "actionable-3",
			Title:       "Actionable item 3",
			Status:      string(model.StatusOpen),
			Score:       50.0,
			BlockedBy:   nil,
			UnblocksIDs: []string{"downstream-2", "downstream-3"},
		},
	}

	// Test with limit of 3
	picks := buildTopPicks(recommendations, 3, time.Time{}, nil, nil)

	// Should have exactly 3 picks (all actionable items)
	if len(picks) != 3 {
		t.Errorf("expected 3 picks, got %d", len(picks))
	}

	// Verify blocked items are excluded
	for _, pick := range picks {
		if pick.ID == "blocked-high-score" || pick.ID == "blocked-medium-score" {
			t.Errorf("blocked item %q should not be in TopPicks", pick.ID)
		}
	}

	// Verify actionable items are included in order
	expectedIDs := []string{"actionable-1", "actionable-2", "actionable-3"}
	for i, expected := range expectedIDs {
		if picks[i].ID != expected {
			t.Errorf("picks[%d].ID = %q, want %q", i, picks[i].ID, expected)
		}
	}

	// Verify unblocks count is correct
	if picks[0].Unblocks != 1 {
		t.Errorf("picks[0].Unblocks = %d, want 1", picks[0].Unblocks)
	}
	if picks[2].Unblocks != 2 {
		t.Errorf("picks[2].Unblocks = %d, want 2", picks[2].Unblocks)
	}
}

// TestComputeTriage_TopPicksReachActionableBeyondTopN is a regression
// test for issue #146 / PR #147: when the top opts.TopN scored
// recommendations are all blocked, top_picks must still surface
// actionable work from further down the scored set, not return empty.
// Pre-fix the buildRecommendations call truncated to opts.TopN before
// buildTopPicks ran its blocked-filter, so a workload of "8 blocked
// urgent bugs + 1 ready low-priority task" caused `bv --robot-next`
// to report no work.
func TestComputeTriage_TopPicksReachActionableBeyondTopN(t *testing.T) {
	now := time.Date(2026, 4, 26, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID:        "ready-low-impact",
			Title:     "Ready low impact",
			Status:    model.StatusOpen,
			Priority:  4,
			IssueType: model.TypeTask,
			UpdatedAt: now,
		},
	}
	for i := 0; i < 8; i++ {
		blockedID := "blocked-urgent-" + string(rune('a'+i))
		gateID := "zz-gate-" + string(rune('a'+i))
		issues = append(issues,
			model.Issue{
				ID:        blockedID,
				Title:     "Blocked urgent bug",
				Status:    model.StatusOpen,
				Priority:  0,
				IssueType: model.TypeBug,
				Labels:    []string{"urgent"},
				UpdatedAt: now.Add(-30 * 24 * time.Hour),
				Dependencies: []*model.Dependency{
					{IssueID: blockedID, DependsOnID: gateID, Type: model.DepBlocks},
				},
			},
			model.Issue{
				ID:        gateID,
				Title:     "Gate",
				Status:    model.StatusOpen,
				Priority:  4,
				IssueType: model.TypeTask,
				UpdatedAt: now,
			},
		)
	}

	analyzer := NewAnalyzer(issues)
	stats := analyzer.AnalyzeAsync(context.Background())
	stats.WaitForPhase2()

	// TopN=3 — the top 3 scored items are all the blocked-urgent
	// bugs. Pre-fix, top_picks would be empty because buildTopPicks
	// filtered them out and never saw the actionable item further
	// down the list.
	triage := ComputeTriageFromAnalyzer(analyzer, stats, issues, TriageOptions{TopN: 3}, now)
	if len(triage.Recommendations) != 3 {
		t.Fatalf("recommendations should still be capped at TopN=3, got %d", len(triage.Recommendations))
	}
	if len(triage.QuickRef.TopPicks) == 0 {
		t.Fatal("top picks must surface actionable work that lies past the capped recommendations slice")
	}
	for _, pick := range triage.QuickRef.TopPicks {
		if blockers := analyzer.GetOpenBlockers(pick.ID); len(blockers) > 0 {
			t.Fatalf("top pick %q is blocked by %v — buildTopPicks must filter blockers", pick.ID, blockers)
		}
	}
}

func TestComputeTriage_BlockedAssignedHighPriorityNotClaimTarget(t *testing.T) {
	now := time.Date(2026, 5, 5, 15, 30, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID:        "blocked-owned",
			Title:     "Blocked owned but important",
			Status:    model.StatusBlocked,
			Assignee:  "CoralBeaver",
			Priority:  0,
			IssueType: model.TypeBug,
			UpdatedAt: now,
		},
		{
			ID:        "ready-open",
			Title:     "Ready open work",
			Status:    model.StatusOpen,
			Priority:  4,
			IssueType: model.TypeTask,
			UpdatedAt: now,
		},
	}

	triage := ComputeTriageWithOptionsAndTime(issues, TriageOptions{WaitForPhase2: true}, now)
	if len(triage.QuickRef.TopPicks) == 0 {
		t.Fatal("expected a claimable top pick")
	}
	if triage.QuickRef.TopPicks[0].ID != "ready-open" {
		t.Fatalf("expected robot top pick to skip blocked assigned work and choose ready-open, got %q", triage.QuickRef.TopPicks[0].ID)
	}

	var blockedRec *Recommendation
	for i := range triage.Recommendations {
		if triage.Recommendations[i].ID == "blocked-owned" {
			blockedRec = &triage.Recommendations[i]
			break
		}
	}
	if blockedRec == nil {
		t.Fatal("expected blocked-owned to remain present as an important recommendation")
	}
	if blockedRec.Action == "Start work on this issue" {
		t.Fatalf("blocked assigned work must not get a start-work action: %#v", blockedRec)
	}
	for _, reason := range blockedRec.Reasons {
		if contains(reason, "unclaimed") || contains(reason, "available for work") {
			t.Fatalf("blocked assigned work must not be described as unclaimed/available: %v", blockedRec.Reasons)
		}
	}
}

// TestBuildTopPicks_LimitRespected verifies the limit is respected when filtering.
func TestBuildTopPicks_LimitRespected(t *testing.T) {
	recommendations := []Recommendation{
		{ID: "a1", Title: "Actionable 1", Status: string(model.StatusOpen), Score: 100.0},
		{ID: "a2", Title: "Actionable 2", Status: string(model.StatusOpen), Score: 90.0},
		{ID: "a3", Title: "Actionable 3", Status: string(model.StatusOpen), Score: 80.0},
		{ID: "a4", Title: "Actionable 4", Status: string(model.StatusOpen), Score: 70.0},
		{ID: "a5", Title: "Actionable 5", Status: string(model.StatusOpen), Score: 60.0},
	}

	// Limit of 2
	picks := buildTopPicks(recommendations, 2, time.Time{}, nil, nil)
	if len(picks) != 2 {
		t.Errorf("expected 2 picks with limit=2, got %d", len(picks))
	}

	// Should be the top 2 by score order
	if picks[0].ID != "a1" || picks[1].ID != "a2" {
		t.Errorf("expected picks [a1, a2], got [%s, %s]", picks[0].ID, picks[1].ID)
	}
}

// TestBuildTopPicks_AllBlocked verifies empty result when all items are blocked.
func TestBuildTopPicks_AllBlocked(t *testing.T) {
	recommendations := []Recommendation{
		{ID: "b1", Title: "Blocked 1", Status: string(model.StatusOpen), Score: 100.0, BlockedBy: []string{"x"}},
		{ID: "b2", Title: "Blocked 2", Status: string(model.StatusOpen), Score: 90.0, BlockedBy: []string{"y"}},
	}

	picks := buildTopPicks(recommendations, 10, time.Time{}, nil, nil)
	if len(picks) != 0 {
		t.Errorf("expected 0 picks when all are blocked, got %d", len(picks))
	}
}

func TestBuildTopPicks_SkipsBlockedStatusAndAssigned(t *testing.T) {
	recommendations := []Recommendation{
		{
			ID:       "blocked-status",
			Title:    "Blocked status",
			Status:   string(model.StatusBlocked),
			Assignee: "CoralBeaver",
			Score:    100.0,
		},
		{
			ID:       "assigned-open",
			Title:    "Assigned open",
			Status:   string(model.StatusOpen),
			Assignee: "MistyBay",
			Score:    90.0,
		},
		{
			ID:     "open-epic",
			Title:  "Open epic wrapper",
			Type:   string(model.TypeEpic),
			Status: string(model.StatusOpen),
			Score:  80.0,
		},
		{
			ID:     "ready-open",
			Title:  "Ready open",
			Type:   string(model.TypeTask),
			Status: string(model.StatusOpen),
			Score:  10.0,
		},
	}

	picks := buildTopPicks(recommendations, 3, time.Time{}, nil, nil)
	if len(picks) != 1 {
		t.Fatalf("expected only the claimable open issue, got %d picks: %#v", len(picks), picks)
	}
	if picks[0].ID != "ready-open" {
		t.Fatalf("expected ready-open top pick, got %q", picks[0].ID)
	}
}

// TestComputeTriage_NotReadyLabelExcludedFromTopPicks covers issue #173: an
// open, unblocked, non-epic leaf carrying a configured not-ready label must not
// be the claimable top pick, while behavior is unchanged when no labels are
// configured.
func TestComputeTriage_NotReadyLabelExcludedFromTopPicks(t *testing.T) {
	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID:        "RAW-1",
			Title:     "Raw reopened leaf (not ready)",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			Labels:    []string{"needs-polish"},
			UpdatedAt: now,
		},
		{
			ID:        "READY-1",
			Title:     "Ready leaf",
			Status:    model.StatusOpen,
			Priority:  4,
			IssueType: model.TypeTask,
			UpdatedAt: now,
		},
	}

	// Default (no not-ready labels): RAW-1 is the higher-priority top pick.
	base := ComputeTriageWithOptionsAndTime(issues, TriageOptions{WaitForPhase2: true}, now)
	if len(base.QuickRef.TopPicks) == 0 || base.QuickRef.TopPicks[0].ID != "RAW-1" {
		t.Fatalf("default: expected RAW-1 as top pick, got %#v", base.QuickRef.TopPicks)
	}

	// With needs-polish configured (case-insensitive): RAW-1 is excluded.
	got := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		WaitForPhase2:  true,
		NotReadyLabels: []string{"NEEDS-POLISH"},
	}, now)
	if len(got.QuickRef.TopPicks) == 0 {
		t.Fatalf("expected READY-1 top pick, got none")
	}
	if got.QuickRef.TopPicks[0].ID != "READY-1" {
		t.Fatalf("expected READY-1 top pick after excluding needs-polish, got %q", got.QuickRef.TopPicks[0].ID)
	}
	for _, pick := range got.QuickRef.TopPicks {
		if pick.ID == "RAW-1" {
			t.Fatalf("RAW-1 (needs-polish) must not appear in claimable top picks")
		}
	}
}

// TestComputeTriage_ParentWithOpenChildrenNotTopPick covers issue #17 parity:
// a non-epic parent with an OPEN child must not be the claimable top pick (the
// epic-type gate alone misses non-epic parents). It remains actionable in the
// count (beads_viewer#158 contract) and re-becomes claimable once its child
// closes.
func TestComputeTriage_ParentWithOpenChildrenNotTopPick(t *testing.T) {
	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	parent := model.Issue{
		ID:        "PARENT-1",
		Title:     "Non-epic parent",
		Status:    model.StatusOpen,
		Priority:  1,
		IssueType: model.TypeTask,
		UpdatedAt: now,
	}
	child := model.Issue{
		ID:        "PARENT-1.1",
		Title:     "Open child",
		Status:    model.StatusOpen,
		Priority:  2,
		IssueType: model.TypeTask,
		UpdatedAt: now,
		Dependencies: []*model.Dependency{
			{DependsOnID: "PARENT-1", Type: model.DepParentChild},
		},
	}

	openChild := ComputeTriageWithOptionsAndTime([]model.Issue{parent, child}, TriageOptions{WaitForPhase2: true}, now)
	// Both remain in the actionable count (rollup edge doesn't gate readiness).
	if openChild.QuickRef.ActionableCount != 2 {
		t.Fatalf("expected both parent and child actionable, got %d", openChild.QuickRef.ActionableCount)
	}
	if len(openChild.QuickRef.TopPicks) == 0 || openChild.QuickRef.TopPicks[0].ID != "PARENT-1.1" {
		t.Fatalf("expected child PARENT-1.1 as claimable top pick, got %#v", openChild.QuickRef.TopPicks)
	}
	for _, pick := range openChild.QuickRef.TopPicks {
		if pick.ID == "PARENT-1" {
			t.Fatalf("parent with open children must not be a claimable top pick")
		}
	}

	// Close the child: the parent becomes claimable again.
	child.Status = model.StatusClosed
	closedChild := ComputeTriageWithOptionsAndTime([]model.Issue{parent, child}, TriageOptions{WaitForPhase2: true}, now)
	if len(closedChild.QuickRef.TopPicks) == 0 || closedChild.QuickRef.TopPicks[0].ID != "PARENT-1" {
		t.Fatalf("expected PARENT-1 claimable after child closed, got %#v", closedChild.QuickRef.TopPicks)
	}
}

// bv-140: Tests for extractDescendantSubgraph and RootIssueID triage scoping

func TestExtractDescendantSubgraph_Basic(t *testing.T) {
	issues := []model.Issue{
		{ID: "epic-1", Title: "Epic", Status: model.StatusOpen},
		{ID: "task-a", Title: "Task A", Status: model.StatusOpen,
			Dependencies: []*model.Dependency{{IssueID: "task-a", DependsOnID: "epic-1", Type: model.DepBlocks}}},
		{ID: "task-b", Title: "Task B", Status: model.StatusOpen,
			Dependencies: []*model.Dependency{{IssueID: "task-b", DependsOnID: "task-a", Type: model.DepBlocks}}},
		{ID: "unrelated", Title: "Unrelated", Status: model.StatusOpen},
	}

	result := extractDescendantSubgraph(issues, "epic-1")
	if len(result) != 3 {
		t.Fatalf("expected 3 issues (epic-1 + task-a + task-b), got %d", len(result))
	}

	ids := make(map[string]bool)
	for _, iss := range result {
		ids[iss.ID] = true
	}
	for _, expected := range []string{"epic-1", "task-a", "task-b"} {
		if !ids[expected] {
			t.Errorf("expected %s in subgraph, not found", expected)
		}
	}
	if ids["unrelated"] {
		t.Errorf("unrelated issue should not be in subgraph")
	}
}

func TestExtractDescendantSubgraph_RootOnly(t *testing.T) {
	issues := []model.Issue{
		{ID: "solo", Title: "Solo Issue", Status: model.StatusOpen},
		{ID: "other", Title: "Other Issue", Status: model.StatusOpen},
	}
	result := extractDescendantSubgraph(issues, "solo")
	if len(result) != 1 || result[0].ID != "solo" {
		t.Errorf("expected only the root issue, got %d issues", len(result))
	}
}

func TestExtractDescendantSubgraph_NonexistentRoot(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Title: "A", Status: model.StatusOpen},
	}
	result := extractDescendantSubgraph(issues, "nonexistent")
	if result != nil {
		t.Errorf("expected nil for nonexistent root, got %d issues", len(result))
	}
}

func TestComputeTriageWithOptions_RootIssueID(t *testing.T) {
	issues := []model.Issue{
		{ID: "epic-1", Title: "Epic", Status: model.StatusOpen},
		{ID: "task-a", Title: "Task A", Status: model.StatusOpen,
			Dependencies: []*model.Dependency{{IssueID: "task-a", DependsOnID: "epic-1", Type: model.DepBlocks}}},
		{ID: "task-b", Title: "Task B", Status: model.StatusOpen,
			Dependencies: []*model.Dependency{{IssueID: "task-b", DependsOnID: "task-a", Type: model.DepBlocks}}},
		{ID: "unrelated", Title: "Unrelated", Status: model.StatusOpen},
	}

	// Without scoping: all 4 issues counted
	fullTriage := ComputeTriageWithOptions(issues, TriageOptions{})
	if fullTriage.ProjectHealth.Counts.Total != 4 {
		t.Errorf("expected 4 total issues without scoping, got %d", fullTriage.ProjectHealth.Counts.Total)
	}

	// With scoping to epic-1: only 3 issues (epic-1 + task-a + task-b)
	scopedTriage := ComputeTriageWithOptions(issues, TriageOptions{RootIssueID: "epic-1"})
	if scopedTriage.ProjectHealth.Counts.Total != 3 {
		t.Errorf("expected 3 total issues with RootIssueID=epic-1, got %d", scopedTriage.ProjectHealth.Counts.Total)
	}
}

// Issue #199: a bead parked in a non-open status (deferred/draft/blocked/...)
// must never be surfaced as work to start. It is excluded from the actionable
// set, from quick_wins and from every top pick, and its recommendation keeps
// the "wait" action instead of the quick-win override — mirroring `br ready`,
// which only surfaces status=open.
func TestComputeTriage_ParkedStatusNeverAPick(t *testing.T) {
	now := time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)
	for _, status := range []model.Status{model.StatusDeferred, model.StatusDraft, model.StatusBlocked, model.Status("custom-parked")} {
		t.Run(string(status), func(t *testing.T) {
			issues := []model.Issue{
				// P0 blocker with fan-out: would win every ranking if it were open.
				{ID: "bd-def1", Title: "Parked P0 blocker", Status: status, Priority: 0, IssueType: model.TypeTask, Labels: []string{"lane"}, UpdatedAt: now},
				{ID: "bd-dep1", Title: "Downstream A", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, Labels: []string{"lane"}, UpdatedAt: now,
					Dependencies: []*model.Dependency{{IssueID: "bd-dep1", DependsOnID: "bd-def1", Type: model.DepBlocks}}},
				{ID: "bd-dep2", Title: "Downstream B", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, Labels: []string{"lane"}, UpdatedAt: now,
					Dependencies: []*model.Dependency{{IssueID: "bd-dep2", DependsOnID: "bd-def1", Type: model.DepBlocks}}},
				{ID: "bd-ready1", Title: "Only claimable leaf", Status: model.StatusOpen, Priority: 3, IssueType: model.TypeTask, Labels: []string{"lane"}, UpdatedAt: now},
			}

			got := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
				WaitForPhase2: true,
				GroupByTrack:  true,
				GroupByLabel:  true,
			}, now)

			// Counts match `br ready`: exactly one ready bead.
			if got.QuickRef.ActionableCount != 1 {
				t.Fatalf("actionable_count = %d, want 1", got.QuickRef.ActionableCount)
			}
			if got.QuickRef.NotActionableCount != 3 {
				t.Fatalf("not_actionable_count = %d, want 3", got.QuickRef.NotActionableCount)
			}
			if got.QuickRef.NotClosedCount != got.QuickRef.ActionableCount+got.QuickRef.NotActionableCount {
				t.Fatalf("partition invariant broken: %+v", got.QuickRef)
			}

			// top_picks / --robot-next: only the open leaf.
			if len(got.QuickRef.TopPicks) != 1 || got.QuickRef.TopPicks[0].ID != "bd-ready1" {
				t.Fatalf("top_picks = %#v, want [bd-ready1]", got.QuickRef.TopPicks)
			}

			// quick_wins: the parked bead is absent and every entry carries status.
			for _, qw := range got.QuickWins {
				if qw.ID == "bd-def1" {
					t.Fatalf("parked bead leaked into quick_wins: %#v", got.QuickWins)
				}
				if qw.Status != string(model.StatusOpen) {
					t.Fatalf("quick_wins entry %s has status %q, want open", qw.ID, qw.Status)
				}
			}
			if len(got.QuickWins) != 1 || got.QuickWins[0].ID != "bd-ready1" {
				t.Fatalf("quick_wins = %#v, want [bd-ready1]", got.QuickWins)
			}

			// recommendations: still listed for planning, but never labelled a
			// quick win to start, and machine-readably non-claimable.
			var parked *Recommendation
			for i := range got.Recommendations {
				rec := &got.Recommendations[i]
				if rec.ID == "bd-def1" {
					parked = rec
				}
				if rec.Claimable != (rec.ID == "bd-ready1") {
					t.Fatalf("claimable for %s = %v, want %v", rec.ID, rec.Claimable, rec.ID == "bd-ready1")
				}
			}
			if parked == nil {
				t.Fatalf("parked bead missing from recommendations: %#v", got.Recommendations)
			}
			if strings.Contains(parked.Action, "Quick win") || strings.Contains(parked.Action, "Start work") {
				t.Fatalf("parked bead action = %q, want a wait/resolve hint", parked.Action)
			}

			// Grouped top picks never surface it either.
			for _, group := range got.RecommendationsByTrack {
				if group.TopPick != nil && group.TopPick.ID == "bd-def1" {
					t.Fatalf("parked bead leaked into track top pick: %#v", group)
				}
			}
			for _, group := range got.RecommendationsByLabel {
				if group.TopPick != nil && group.TopPick.ID == "bd-def1" {
					t.Fatalf("parked bead leaked into label top pick: %#v", group)
				}
			}
		})
	}
}

// Issue #199 (#191 variant): an open bead with a future defer_until is
// already withheld from top_picks; it must be withheld from quick_wins too.
func TestComputeTriage_FutureDeferUntilExcludedFromQuickWins(t *testing.T) {
	now := time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)
	future := now.Add(30 * 24 * time.Hour)
	issues := []model.Issue{
		{ID: "bd-def1", Title: "Scheduled for later", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask, DeferUntil: &future, UpdatedAt: now},
		{ID: "bd-dep1", Title: "Downstream A", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "bd-dep1", DependsOnID: "bd-def1", Type: model.DepBlocks}}},
		{ID: "bd-ready1", Title: "Only claimable leaf", Status: model.StatusOpen, Priority: 3, IssueType: model.TypeTask, UpdatedAt: now},
	}

	got := ComputeTriageWithOptionsAndTime(issues, TriageOptions{WaitForPhase2: true}, now)
	if len(got.QuickWins) != 1 || got.QuickWins[0].ID != "bd-ready1" {
		t.Fatalf("quick_wins = %#v, want [bd-ready1]", got.QuickWins)
	}
	if got.QuickRef.ActionableCount != 1 {
		t.Fatalf("actionable_count = %d, want 1", got.QuickRef.ActionableCount)
	}
}

// Issue #199: the quick-win action override must not clobber the status wait
// hint for a parked bead, nor the resolve hint for a blocked-status bead.
func TestGenerateTriageReasons_QuickWinKeepsParkedStatusHint(t *testing.T) {
	cases := map[model.Status]string{
		model.StatusDeferred: "Wait for status deferred to become open before claiming",
		model.StatusDraft:    "Wait for status draft to become open before claiming",
		model.StatusBlocked:  "Resolve blocked status before claiming this issue",
	}
	for status, want := range cases {
		reasons := GenerateTriageReasons(TriageReasonContext{
			Issue:       &model.Issue{ID: "x", Status: status},
			IsQuickWin:  true,
			UnblocksIDs: []string{"a", "b"},
		})
		if reasons.ActionHint != want {
			t.Errorf("status %s: action = %q, want %q", status, reasons.ActionHint, want)
		}
	}

	// An open bead still gets the quick-win hint.
	open := GenerateTriageReasons(TriageReasonContext{
		Issue:      &model.Issue{ID: "x", Status: model.StatusOpen},
		IsQuickWin: true,
	})
	if open.ActionHint != "Quick win - start here for fast progress" {
		t.Errorf("open: action = %q, want quick-win hint", open.ActionHint)
	}
}

func TestComputeTriage_ContainerEpicExcludedFromDefaultRecommendations(t *testing.T) {
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID:        "bv-umbrella",
			Title:     "Container epic with open child",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeEpic,
			UpdatedAt: now,
		},
		{
			ID:        "bv-umbrella.1",
			Title:     "Ready leaf child",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "bv-umbrella.1", DependsOnID: "bv-umbrella", Type: model.DepParentChild},
			},
		},
		{
			ID:        "bv-leaf-epic",
			Title:     "Childless open epic",
			Status:    model.StatusOpen,
			Priority:  2,
			IssueType: model.TypeEpic,
			UpdatedAt: now,
		},
	}

	readyDefault := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		WaitForPhase2:  true,
		ActionableOnly: true,
	}, now)

	seenDefault := make(map[string]Recommendation)
	for _, rec := range readyDefault.Recommendations {
		seenDefault[rec.ID] = rec
	}
	if _, found := seenDefault["bv-umbrella"]; found {
		t.Fatalf("container epic with open child must be excluded from default ActionableOnly recommendations: %+v", readyDefault.Recommendations)
	}
	if _, found := seenDefault["bv-umbrella.1"]; !found {
		t.Fatalf("ready leaf child missing from default recommendations: %+v", readyDefault.Recommendations)
	}
	if _, found := seenDefault["bv-leaf-epic"]; !found {
		t.Fatalf("childless open epic should still be permitted in default recommendations: %+v", readyDefault.Recommendations)
	}

	withInactive := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		WaitForPhase2:  true,
		ActionableOnly: false,
	}, now)
	var umbrella *Recommendation
	for i := range withInactive.Recommendations {
		if withInactive.Recommendations[i].ID == "bv-umbrella" {
			umbrella = &withInactive.Recommendations[i]
			break
		}
	}
	if umbrella == nil {
		t.Fatalf("expected container epic in --robot-include-inactive recommendations: %+v", withInactive.Recommendations)
	}
	if umbrella.Claimable {
		t.Fatalf("container epic must have Claimable=false")
	}
	if umbrella.Action != "Coordinate open child tasks" {
		t.Fatalf("container epic Action = %q, want %q", umbrella.Action, "Coordinate open child tasks")
	}
}

func TestComputeTriage_TriageConfigDetectsCyclesAndPopulatesAlerts(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	staleTime := now.Add(-40 * 24 * time.Hour)
	abandonedTime := now.Add(-20 * 24 * time.Hour)

	issues := []model.Issue{
		{
			ID:        "cyc-1",
			Title:     "Cycle node 1",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			CreatedAt: now,
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "cyc-1", DependsOnID: "cyc-2", Type: model.DepBlocks},
			},
		},
		{
			ID:        "cyc-2",
			Title:     "Cycle node 2",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			CreatedAt: now,
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "cyc-2", DependsOnID: "cyc-1", Type: model.DepBlocks},
			},
		},
		{
			ID:        "stale-open",
			Title:     "Stale open task",
			Status:    model.StatusOpen,
			Priority:  2,
			IssueType: model.TypeTask,
			CreatedAt: staleTime,
			UpdatedAt: staleTime,
		},
		{
			ID:        "abandoned-wip",
			Title:     "Abandoned claim",
			Status:    model.StatusInProgress,
			Assignee:  "agent-alpha",
			Priority:  1,
			IssueType: model.TypeTask,
			CreatedAt: abandonedTime,
			UpdatedAt: abandonedTime,
		},
	}

	// Prior 4 weeks had 8 real closures (2/wk avg) and last 7d has 0 closures -> velocity_drop.
	for i := 0; i < 8; i++ {
		closedAt := now.Add(-time.Duration(10+i*2) * 24 * time.Hour)
		createdAt := closedAt.Add(-2 * 24 * time.Hour)
		issues = append(issues, model.Issue{
			ID:        fmt.Sprintf("closed-%d", i),
			Title:     fmt.Sprintf("Closed historical %d", i),
			Status:    model.StatusClosed,
			Priority:  2,
			IssueType: model.TypeTask,
			CreatedAt: createdAt,
			UpdatedAt: closedAt,
			ClosedAt:  &closedAt,
		})
	}

	triage := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		UseFastConfig:  true,
		WaitForPhase2:  true,
		ActionableOnly: true,
	}, now)

	if !triage.ProjectHealth.Graph.HasCycles || triage.ProjectHealth.Graph.CycleCount != 1 {
		t.Fatalf("expected UseFastConfig triage to detect 1 cycle; got has_cycles=%v cycle_count=%d",
			triage.ProjectHealth.Graph.HasCycles, triage.ProjectHealth.Graph.CycleCount)
	}

	seenTypes := make(map[string]string)
	for _, a := range triage.Alerts {
		seenTypes[a.Type] = a.Severity
	}
	for wantType, wantSeverity := range map[string]string{
		"cycle":           "critical",
		"stale":           "warning",
		"abandoned_claim": "warning",
		"velocity_drop":   "warning",
	} {
		if gotSeverity, ok := seenTypes[wantType]; !ok || gotSeverity != wantSeverity {
			t.Fatalf("missing or wrong severity for alert %q: got=%q (present=%v), alerts=%+v",
				wantType, gotSeverity, ok, triage.Alerts)
		}
	}
}

func TestComputeTriage_ForceFullAnalysisLabelHealthAndGroupSlicing(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	veryOld := now.Add(-60 * 24 * time.Hour)

	// Make label "fragile" unhealthy (< 60) via stale + blocked peers, while "ready-1" is actionable.
	issues := []model.Issue{
		{
			ID:        "ready-1",
			Title:     "Ready fragile task",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			Labels:    []string{"fragile"},
			CreatedAt: veryOld,
			UpdatedAt: veryOld,
		},
		{
			ID:        "blocked-1",
			Title:     "Blocked fragile peer 1",
			Status:    model.StatusBlocked,
			Priority:  1,
			IssueType: model.TypeTask,
			Labels:    []string{"fragile"},
			CreatedAt: veryOld,
			UpdatedAt: veryOld,
			Dependencies: []*model.Dependency{
				{IssueID: "blocked-1", DependsOnID: "ready-1", Type: model.DepBlocks},
			},
		},
		{
			ID:        "blocked-2",
			Title:     "Blocked fragile peer 2",
			Status:    model.StatusBlocked,
			Priority:  1,
			IssueType: model.TypeTask,
			Labels:    []string{"fragile"},
			CreatedAt: veryOld,
			UpdatedAt: veryOld,
			Dependencies: []*model.Dependency{
				{IssueID: "blocked-2", DependsOnID: "ready-1", Type: model.DepBlocks},
			},
		},
		{
			ID:        "ready-2",
			Title:     "Second independent track",
			Status:    model.StatusOpen,
			Priority:  2,
			IssueType: model.TypeTask,
			Labels:    []string{"healthy-track"},
			CreatedAt: now,
			UpdatedAt: now,
		},
	}

	triage := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		TopN:              1,
		GroupByTrack:      true,
		GroupByLabel:      true,
		WaitForPhase2:     true,
		ActionableOnly:    true,
		ForceFullAnalysis: true,
	}, now)

	if len(triage.Recommendations) != 1 {
		t.Fatalf("Recommendations len = %d, want 1 (TopN=1)", len(triage.Recommendations))
	}
	// Groupings must cover all actionable recommendations before TopN truncation.
	if len(triage.RecommendationsByTrack) != 1 || len(triage.RecommendationsByTrack[0].Recommendations) != 2 {
		t.Fatalf("RecommendationsByTrack = %+v, want 1 track containing both actionable recommendations even when TopN=1", triage.RecommendationsByTrack)
	}
	if len(triage.RecommendationsByLabel) < 2 {
		t.Fatalf("RecommendationsByLabel len = %d, want >= 2 label groups even when TopN=1", len(triage.RecommendationsByLabel))
	}

	foundLabelReason := false
	for _, reason := range triage.Recommendations[0].Reasons {
		if strings.Contains(reason, "Label 'fragile' needs attention") {
			foundLabelReason = true
			break
		}
	}
	if !foundLabelReason {
		t.Fatalf("expected LabelHealth attention reason on ready-1, got reasons: %v", triage.Recommendations[0].Reasons)
	}

	// All-closed graph with ForceFullAnalysis=true must still run Phase 2 instead of skipping.
	closedAt := now.Add(-time.Hour)
	allClosed := []model.Issue{
		{ID: "c-1", Title: "Closed 1", Status: model.StatusClosed, ClosedAt: &closedAt, UpdatedAt: closedAt},
		{ID: "c-2", Title: "Closed 2", Status: model.StatusClosed, ClosedAt: &closedAt, UpdatedAt: closedAt,
			Dependencies: []*model.Dependency{{IssueID: "c-2", DependsOnID: "c-1", Type: model.DepBlocks}}},
	}
	closedTriage := ComputeTriageWithOptionsAndTime(allClosed, TriageOptions{
		WaitForPhase2:     true,
		ForceFullAnalysis: true,
	}, now)
	if closedTriage.Status.PageRank.State == "skipped" {
		t.Fatalf("ForceFullAnalysis=true must not skip PageRank on all-closed graph: %+v", closedTriage.Status.PageRank)
	}
}

func TestComputeWhatIf_RespectsCandidateScope(t *testing.T) {
	issues := []model.Issue{
		{ID: "api-1", Title: "Root", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask},
		{ID: "api-2", Title: "Blocked child", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "api-2", DependsOnID: "api-1", Type: model.DepBlocks}}},
	}

	an := NewAnalyzer(issues)
	stats := an.Analyze()
	full := an.ComputeWhatIf("api-1", &stats)
	if full == nil {
		t.Fatalf("ComputeWhatIf(api-1) returned nil")
	}
	if full.Delta.DirectUnblocks != 1 || len(full.Delta.UnblockedIssueIDs) != 1 || full.Delta.UnblockedIssueIDs[0] != "api-2" {
		t.Fatalf("unexpected full what-if delta: %+v", full.Delta)
	}
	if missing := an.ComputeWhatIf("does-not-exist", &stats); missing != nil {
		t.Fatalf("expected nil for missing issue, got %+v", missing)
	}

	scoped := NewAnalyzer(issues)
	scoped.SetReadinessScope(model.NewReadinessIndex(issues), map[string]bool{"api-1": true})
	scopedStats := scoped.Analyze()
	scopedRes := scoped.ComputeWhatIf("api-1", &scopedStats)
	if scopedRes == nil {
		t.Fatalf("scoped ComputeWhatIf(api-1) returned nil")
	}
	for _, id := range scopedRes.Delta.UnblockedIssueIDs {
		if id == "api-2" {
			t.Fatalf("out-of-scope issue api-2 leaked into UnblockedIssueIDs: %+v", scopedRes.Delta)
		}
	}
	if outOfScope := scoped.ComputeWhatIf("api-2", &scopedStats); outOfScope != nil {
		t.Fatalf("expected nil when querying non-candidate api-2, got %+v", outOfScope)
	}
}

func TestComputeTriageFromAnalyzer_UngroupedMatchesFullMaterializationOracle(t *testing.T) {
	now := time.Date(2026, 9, 4, 15, 0, 0, 0, time.UTC)
	future := now.Add(4 * time.Hour)
	past := now.Add(-48 * time.Hour)
	statuses := []model.Status{
		model.StatusOpen,
		model.StatusInProgress,
		model.StatusBlocked,
		model.StatusDeferred,
		model.StatusClosed,
	}
	types := []model.IssueType{
		model.TypeTask,
		model.TypeBug,
		model.TypeFeature,
		model.TypeEpic,
	}
	depTypes := []model.DependencyType{
		model.DepBlocks,
		model.DepParentChild,
		model.DepRelated,
	}
	labelPool := []string{"backend", "frontend", "wip", "security", "perf"}

	rng := rand.New(rand.NewSource(20261113))
	for trial := 0; trial < 40; trial++ {
		n := 18 + rng.Intn(15)
		issues := make([]model.Issue, n)
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("bd-%02d", i)
			st := statuses[rng.Intn(len(statuses))]
			iss := model.Issue{
				ID:        id,
				Title:     fmt.Sprintf("Issue %d", i),
				Status:    st,
				Priority:  rng.Intn(5),
				IssueType: types[rng.Intn(len(types))],
				CreatedAt: past.Add(-time.Duration(i) * time.Hour),
				UpdatedAt: past.Add(time.Duration(rng.Intn(24)) * time.Hour),
			}
			if st == model.StatusClosed {
				closedAt := past
				iss.ClosedAt = &closedAt
			}
			if rng.Intn(5) == 0 {
				iss.Assignee = "agent-1"
			}
			if rng.Intn(6) == 0 {
				iss.DeferUntil = &future
			}
			for l := 0; l < rng.Intn(3); l++ {
				iss.Labels = append(iss.Labels, labelPool[rng.Intn(len(labelPool))])
			}
			for d := 0; d < rng.Intn(4); d++ {
				target := rng.Intn(n)
				if target == i {
					continue
				}
				iss.Dependencies = append(iss.Dependencies, &model.Dependency{
					IssueID:     id,
					DependsOnID: fmt.Sprintf("bd-%02d", target),
					Type:        depTypes[rng.Intn(len(depTypes))],
				})
			}
			issues[i] = iss
		}

		readiness := model.NewReadinessIndex(issues)
		an := NewAnalyzer(issues)
		an.SetReadinessScope(readiness, nil)
		an.SetNow(now)
		stats := an.AnalyzeAsync(context.Background())
		stats.WaitForPhase2()

		for _, actionableOnly := range []bool{false, true} {
			for _, topN := range []int{1, 3, 10, 50} {
				fastOpts := TriageOptions{
					Readiness:      readiness,
					TopN:           topN,
					QuickWinN:      5,
					BlockerN:       5,
					WaitForPhase2:  true,
					ActionableOnly: actionableOnly,
					NotReadyLabels: []string{"wip"},
				}
				fullOpts := fastOpts
				fullOpts.GroupByLabel = true

				got := ComputeTriageFromAnalyzer(an, stats, issues, fastOpts, now)
				want := ComputeTriageFromAnalyzer(an, stats, issues, fullOpts, now)
				// Clear the grouped field and elapsed wall-clock timer before structural comparison.
				want.RecommendationsByLabel = nil
				got.Meta.ComputeTimeMs = 0
				want.Meta.ComputeTimeMs = 0

				if !reflect.DeepEqual(got, want) {
					t.Fatalf("trial=%d actionableOnly=%v topN=%d ungrouped triage diverged from full-materialization oracle:\ngot:  %+v\nwant: %+v",
						trial, actionableOnly, topN, got, want)
				}
			}
		}
	}
}

func TestComputeTriageScoresWithOptions_Phase2To4Factors(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	staleTime := now.Add(-45 * 24 * time.Hour)
	freshTime := now.Add(-1 * time.Hour)
	closedRecent := now.Add(-2 * 24 * time.Hour)

	issues := []model.Issue{
		{
			ID:        "unhealthy-unclaimed",
			Title:     "Unhealthy label work",
			Status:    model.StatusOpen,
			Priority:  1,
			Labels:    []string{"bottleneck"},
			CreatedAt: staleTime,
			UpdatedAt: staleTime,
		},
		{
			ID:        "healthy-unclaimed",
			Title:     "Healthy label work",
			Status:    model.StatusOpen,
			Priority:  1,
			Labels:    []string{"smooth"},
			CreatedAt: freshTime,
			UpdatedAt: freshTime,
		},
		{
			ID:        "healthy-closed-1",
			Title:     "Recent close",
			Status:    model.StatusClosed,
			Priority:  1,
			Labels:    []string{"smooth"},
			CreatedAt: freshTime.Add(-24 * time.Hour),
			UpdatedAt: closedRecent,
			ClosedAt:  &closedRecent,
		},
		{
			ID:        "claimed-other",
			Title:     "Claimed by Bob",
			Status:    model.StatusOpen,
			Priority:  1,
			Assignee:  "bob",
			Labels:    []string{"bottleneck"},
			CreatedAt: staleTime,
			UpdatedAt: staleTime,
		},
		{
			ID:        "claimed-self",
			Title:     "Claimed by Alice",
			Status:    model.StatusOpen,
			Priority:  1,
			Assignee:  "alice",
			Labels:    []string{"bottleneck"},
			CreatedAt: staleTime,
			UpdatedAt: staleTime,
		},
	}

	an := NewAnalyzer(issues)
	an.SetNow(now)
	stats := an.Analyze()

	opts := ProductionTriageScoringOptions()
	opts.ClaimedByAgent = "alice"
	scores := ComputeTriageScoresFromAnalyzer(an, &stats, opts, now)

	byID := make(map[string]TriageScore, len(scores))
	for _, s := range scores {
		byID[s.IssueID] = s
	}

	unhealthy := byID["unhealthy-unclaimed"]
	healthy := byID["healthy-unclaimed"]
	claimedOther := byID["claimed-other"]
	claimedSelf := byID["claimed-self"]

	if len(unhealthy.FactorsPending) != 0 {
		t.Fatalf("expected zero FactorsPending when Phase 2-4 enabled, got %v", unhealthy.FactorsPending)
	}
	if unhealthy.TriageFactors.LabelHealth <= healthy.TriageFactors.LabelHealth {
		t.Fatalf("expected unhealthy label boost (%f) > healthy label boost (%f)",
			unhealthy.TriageFactors.LabelHealth, healthy.TriageFactors.LabelHealth)
	}
	if unhealthy.TriageFactors.AttentionScore <= healthy.TriageFactors.AttentionScore {
		t.Fatalf("expected bottleneck attention boost (%f) > smooth attention boost (%f)",
			unhealthy.TriageFactors.AttentionScore, healthy.TriageFactors.AttentionScore)
	}
	if claimedOther.TriageFactors.ClaimPenalty <= 0 {
		t.Fatalf("expected positive ClaimPenalty on issue claimed by bob, got %f", claimedOther.TriageFactors.ClaimPenalty)
	}
	if claimedOther.TriageScore >= claimedSelf.TriageScore*0.2 {
		t.Fatalf("expected claimedOther score (%f) to be penalized relative to claimedSelf (%f)",
			claimedOther.TriageScore, claimedSelf.TriageScore)
	}
	if claimedSelf.TriageFactors.ClaimPenalty != 0 {
		t.Fatalf("expected zero ClaimPenalty for calling agent alice, got %f", claimedSelf.TriageFactors.ClaimPenalty)
	}

	// Verify production ComputeTriageWithOptionsAndTime wires ClaimedByAgent & Phase 2-4 factors
	prodRes := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		WaitForPhase2:  true,
		ClaimedByAgent: "alice",
	}, now)
	recScore := make(map[string]float64)
	for _, r := range prodRes.Recommendations {
		recScore[r.ID] = r.Score
	}
	if recScore["claimed-other"] >= recScore["claimed-self"]*0.2 {
		t.Fatalf("expected production triage to penalize claimed-other (%f) vs claimed-self (%f)",
			recScore["claimed-other"], recScore["claimed-self"])
	}
}

func TestTriage_WithholdsPinnedEphemeralTemplateAndBoundsScore(t *testing.T) {
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	stale := now.Add(-45 * 24 * time.Hour)

	issues := []model.Issue{
		{ID: "PINNED-1", Title: "Pinned reference doc", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 0, Pinned: true, Labels: []string{"ops"}, CreatedAt: stale, UpdatedAt: stale},
		{ID: "EPHEM-1", Title: "Ephemeral wisp", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 0, Ephemeral: true, Labels: []string{"ops"}, CreatedAt: stale, UpdatedAt: stale},
		{ID: "TMPL-1", Title: "Issue template", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 0, IsTemplate: true, Labels: []string{"ops"}, CreatedAt: stale, UpdatedAt: stale},
		{ID: "READY-HUB", Title: "Actionable hub", Status: model.StatusOpen, IssueType: model.TypeBug, Priority: 0, Labels: []string{"ops"}, CreatedAt: stale, UpdatedAt: stale},
		{ID: "CLAIM-WS", Title: "Whitespace claimed", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 0, Assignee: "  alice  ", Labels: []string{"ops"}, CreatedAt: stale, UpdatedAt: stale},
	}
	for i := 0; i < 6; i++ {
		depID := fmt.Sprintf("DOWN-%d", i)
		issues = append(issues, model.Issue{
			ID:        depID,
			Title:     "Downstream item",
			Status:    model.StatusOpen,
			IssueType: model.TypeTask,
			Priority:  1,
			Labels:    []string{"ops"},
			CreatedAt: stale,
			UpdatedAt: stale,
			Dependencies: []*model.Dependency{
				{IssueID: depID, DependsOnID: "READY-HUB", Type: model.DepBlocks},
			},
		})
	}

	res := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		TopN:           20,
		WaitForPhase2:  true,
		ClaimedByAgent: " alice ",
	}, now)

	withheldIDs := map[string]bool{"PINNED-1": true, "EPHEM-1": true, "TMPL-1": true}
	for _, pick := range res.QuickRef.TopPicks {
		if withheldIDs[pick.ID] {
			t.Fatalf("withheld issue %s leaked into TopPicks: %+v", pick.ID, res.QuickRef.TopPicks)
		}
		if pick.Score < 0.0 || pick.Score > 1.0 {
			t.Fatalf("TopPick %s score %f out of [0, 1]", pick.ID, pick.Score)
		}
	}
	for _, qw := range res.QuickWins {
		if withheldIDs[qw.ID] {
			t.Fatalf("withheld issue %s leaked into QuickWins: %+v", qw.ID, res.QuickWins)
		}
	}

	recByID := make(map[string]Recommendation, len(res.Recommendations))
	for _, r := range res.Recommendations {
		recByID[r.ID] = r
		if r.Score < 0.0 || r.Score > 1.0 {
			t.Fatalf("Recommendation %s score %f exceeded [0.0, 1.0]", r.ID, r.Score)
		}
	}
	for id := range withheldIDs {
		r, ok := recByID[id]
		if !ok {
			t.Fatalf("expected %s in unscoped Recommendations", id)
		}
		if r.Claimable {
			t.Fatalf("expected %s Claimable=false, got true", id)
		}
		if r.Action == "Start work on this issue" || strings.Contains(r.Action, "start here") {
			t.Fatalf("expected non-claimable Action for %s, got %q", id, r.Action)
		}
		for _, reason := range r.Reasons {
			if strings.Contains(reason, "available for work") {
				t.Fatalf("withheld issue %s emitted claimable reason %q", id, reason)
			}
		}
	}

	// Whitespace-padded ClaimedByAgent == Assignee should NOT suffer foreign-agent penalty
	an := NewAnalyzer(issues)
	an.SetNow(now)
	stats := an.Analyze()
	scoreOpts := ProductionTriageScoringOptions()
	scoreOpts.ClaimedByAgent = "alice"
	scores := ComputeTriageScoresFromAnalyzer(an, &stats, scoreOpts, now)
	for _, s := range scores {
		if s.TriageScore < 0.0 || s.TriageScore > 1.0 {
			t.Fatalf("TriageScore for %s out of [0, 1]: %f", s.IssueID, s.TriageScore)
		}
		if s.IssueID == "CLAIM-WS" && s.TriageFactors.ClaimPenalty != 0 {
			t.Fatalf("expected zero ClaimPenalty when trimmed Assignee matches trimmed ClaimedByAgent, got %f", s.TriageFactors.ClaimPenalty)
		}
	}

	// Grouped + ActionableOnly must completely exclude withheld issues and never pick them as track/label TopPick
	grouped := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		TopN:           20,
		GroupByTrack:   true,
		GroupByLabel:   true,
		ActionableOnly: true,
		WaitForPhase2:  true,
	}, now)
	for _, r := range grouped.Recommendations {
		if withheldIDs[r.ID] {
			t.Fatalf("withheld issue %s leaked into ActionableOnly Recommendations", r.ID)
		}
	}
	for _, g := range grouped.RecommendationsByTrack {
		if g.TopPick != nil && withheldIDs[g.TopPick.ID] {
			t.Fatalf("withheld issue %s became track TopPick", g.TopPick.ID)
		}
	}
	for _, g := range grouped.RecommendationsByLabel {
		if g.TopPick != nil && withheldIDs[g.TopPick.ID] {
			t.Fatalf("withheld issue %s became label TopPick", g.TopPick.ID)
		}
	}
}

func TestGenerateTriageReasons_WithheldAndDeferredNeverEmitContradictoryHints(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	future := now.Add(7 * 24 * time.Hour)

	cases := []struct {
		name           string
		issue          model.Issue
		daysSinceUpd   int
		wantActionHint string
	}{
		{
			name:           "pinned open quick-win candidate",
			issue:          model.Issue{ID: "PIN-OPEN", Status: model.StatusOpen, Pinned: true, Priority: 0},
			daysSinceUpd:   2,
			wantActionHint: "Pinned issue - do not claim",
		},
		{
			name:           "pinned stale in_progress (>14d)",
			issue:          model.Issue{ID: "PIN-STALE", Status: model.StatusInProgress, Pinned: true, Priority: 1},
			daysSinceUpd:   21,
			wantActionHint: "Pinned issue - do not claim",
		},
		{
			name:           "pinned active in_progress (>7d)",
			issue:          model.Issue{ID: "PIN-ACTIVE", Status: model.StatusInProgress, Pinned: true, Priority: 1},
			daysSinceUpd:   10,
			wantActionHint: "Pinned issue - do not claim",
		},
		{
			name:           "template open quick-win candidate",
			issue:          model.Issue{ID: "TMPL-OPEN", Status: model.StatusOpen, IsTemplate: true, Priority: 1},
			daysSinceUpd:   1,
			wantActionHint: "Template issue - do not claim",
		},
		{
			name:           "ephemeral open quick-win candidate",
			issue:          model.Issue{ID: "EPH-OPEN", Status: model.StatusOpen, Ephemeral: true, Priority: 1},
			daysSinceUpd:   1,
			wantActionHint: "Ephemeral issue - do not claim",
		},
		{
			name:           "tombstone quick-win candidate",
			issue:          model.Issue{ID: "TOMB-1", Status: model.StatusTombstone, Priority: 1},
			daysSinceUpd:   1,
			wantActionHint: "Wait for status tombstone to become open before claiming",
		},
		{
			name:           "future-deferred open quick-win candidate",
			issue:          model.Issue{ID: "DEF-OPEN", Status: model.StatusOpen, DeferUntil: &future, Priority: 0},
			daysSinceUpd:   2,
			wantActionHint: "Deferred until " + future.UTC().Format(time.RFC3339) + " - do not claim before then",
		},
		{
			name:           "future-deferred stale in_progress (>14d)",
			issue:          model.Issue{ID: "DEF-STALE", Status: model.StatusInProgress, DeferUntil: &future, Priority: 0},
			daysSinceUpd:   30,
			wantActionHint: "Deferred until " + future.UTC().Format(time.RFC3339) + " - do not claim before then",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			iss := tc.issue
			reasons := GenerateTriageReasons(TriageReasonContext{
				Issue:           &iss,
				IsQuickWin:      true,
				UnblocksIDs:     []string{"DOWN-1", "DOWN-2"},
				DaysSinceUpdate: tc.daysSinceUpd,
				Now:             now,
				HasNow:          true,
			})
			if reasons.ActionHint != tc.wantActionHint {
				t.Fatalf("ActionHint = %q, want %q", reasons.ActionHint, tc.wantActionHint)
			}
			for _, r := range append([]string{reasons.Primary}, reasons.All...) {
				if strings.Contains(r, "good starting point") || strings.Contains(r, "Quick win") {
					t.Fatalf("withheld/deferred bead emitted quick-win reason %q in %+v", r, reasons)
				}
			}
		})
	}

	// Also verify QuickWinBoost is zero in ComputeTriageScoresFromAnalyzer for withheld/deferred beads
	scoreIssues := []model.Issue{
		{ID: "PIN-1", Title: "Pinned", Status: model.StatusOpen, Pinned: true, Priority: 0, UpdatedAt: now},
		{ID: "DEF-1", Title: "Deferred", Status: model.StatusOpen, DeferUntil: &future, Priority: 0, UpdatedAt: now},
		{ID: "READY-1", Title: "Ready", Status: model.StatusOpen, Priority: 0, UpdatedAt: now},
	}
	an := NewAnalyzer(scoreIssues)
	an.SetNow(now)
	st := an.Analyze()
	scores := ComputeTriageScoresFromAnalyzer(an, &st, ProductionTriageScoringOptions(), now)
	for _, sc := range scores {
		if (sc.IssueID == "PIN-1" || sc.IssueID == "DEF-1") && sc.TriageFactors.QuickWinBoost != 0 {
			t.Fatalf("expected QuickWinBoost=0 for %s, got %f", sc.IssueID, sc.TriageFactors.QuickWinBoost)
		}
		if sc.IssueID == "READY-1" && sc.TriageFactors.QuickWinBoost <= 0 {
			t.Fatalf("expected positive QuickWinBoost for READY-1, got %f", sc.TriageFactors.QuickWinBoost)
		}
	}
}

func TestParkedStatuses_ZeroQuickWinBoostAndNoGoodStartingPointReason(t *testing.T) {
	now := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	parkedStatuses := []model.Status{
		model.StatusBlocked,
		model.StatusDeferred,
		model.StatusDraft,
		model.StatusPinned,
		model.StatusHooked,
		model.StatusReview,
		model.StatusInProgress,
		model.Status("custom-parked"),
	}

	issues := []model.Issue{
		{
			ID:        "OPEN-QW",
			Title:     "Open quick-win control",
			Status:    model.StatusOpen,
			Priority:  0,
			IssueType: model.TypeTask,
			UpdatedAt: now,
		},
		{
			ID:        "DOWN-OPEN",
			Title:     "Downstream of OPEN-QW",
			Status:    model.StatusOpen,
			Priority:  2,
			IssueType: model.TypeTask,
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "DOWN-OPEN", DependsOnID: "OPEN-QW", Type: model.DepBlocks},
			},
		},
	}

	parkedIDs := make(map[string]model.Status, len(parkedStatuses))
	for i, st := range parkedStatuses {
		id := fmt.Sprintf("PARKED-%d", i)
		downID := fmt.Sprintf("DOWN-PARKED-%d", i)
		parkedIDs[id] = st
		issues = append(issues,
			model.Issue{
				ID:        id,
				Title:     "Parked candidate " + string(st),
				Status:    st,
				Priority:  0,
				IssueType: model.TypeTask,
				UpdatedAt: now,
			},
			model.Issue{
				ID:        downID,
				Title:     "Downstream of " + id,
				Status:    model.StatusOpen,
				Priority:  2,
				IssueType: model.TypeTask,
				UpdatedAt: now,
				Dependencies: []*model.Dependency{
					{IssueID: downID, DependsOnID: id, Type: model.DepBlocks},
				},
			},
		)

		// Direct GenerateTriageReasons check with IsQuickWin=true
		iss := issues[len(issues)-2]
		reasons := GenerateTriageReasons(TriageReasonContext{
			Issue:       &iss,
			IsQuickWin:  true,
			UnblocksIDs: []string{downID},
			Now:         now,
			HasNow:      true,
		})
		for _, text := range append([]string{reasons.Primary, reasons.ActionHint}, reasons.All...) {
			if strings.Contains(text, "good starting point") || strings.Contains(text, "Quick win") {
				t.Fatalf("status %q emitted quick-win reason/hint %q in %+v", st, text, reasons)
			}
		}
	}

	an := NewAnalyzer(issues)
	an.SetNow(now)
	st := an.Analyze()
	scores := ComputeTriageScoresFromAnalyzer(an, &st, ProductionTriageScoringOptions(), now)
	seenOpenBoost := false
	for _, sc := range scores {
		if status, isParked := parkedIDs[sc.IssueID]; isParked {
			if sc.TriageFactors.QuickWinBoost != 0 {
				t.Fatalf("parked status %q (%s) got non-zero QuickWinBoost = %f", status, sc.IssueID, sc.TriageFactors.QuickWinBoost)
			}
		}
		if sc.IssueID == "OPEN-QW" {
			seenOpenBoost = sc.TriageFactors.QuickWinBoost > 0
		}
	}
	if !seenOpenBoost {
		t.Fatal("expected control OPEN-QW to receive positive QuickWinBoost")
	}

	triage := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		WaitForPhase2:  true,
		ActionableOnly: false,
		TopN:           len(issues),
	}, now)
	for _, rec := range triage.Recommendations {
		if status, isParked := parkedIDs[rec.ID]; isParked {
			for _, r := range append([]string{rec.Action}, rec.Reasons...) {
				if strings.Contains(r, "good starting point") || strings.Contains(r, "Quick win") {
					t.Fatalf("parked recommendation %s (%q) leaked quick-win text %q", rec.ID, status, r)
				}
			}
		}
	}
}

func TestComputeStalenessAndAbandonedClaim_SkipParkedBeads(t *testing.T) {
	now := time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC)
	ancient := now.Add(-45 * 24 * time.Hour)
	future := now.Add(7 * 24 * time.Hour)
	past := now.Add(-2 * 24 * time.Hour)

	parkedOnly := []model.Issue{
		{ID: "DEF-STATUS", Status: model.StatusDeferred, UpdatedAt: ancient, CreatedAt: ancient},
		{ID: "PIN-STATUS", Status: model.StatusPinned, UpdatedAt: ancient, CreatedAt: ancient},
		{ID: "PIN-FLAG", Status: model.StatusInProgress, Pinned: true, UpdatedAt: ancient, CreatedAt: ancient},
		{ID: "TMPL-1", Status: model.StatusInProgress, IsTemplate: true, UpdatedAt: ancient, CreatedAt: ancient},
		{ID: "EPH-1", Status: model.StatusInProgress, Ephemeral: true, UpdatedAt: ancient, CreatedAt: ancient},
		{ID: "DEF-UNTIL", Status: model.StatusInProgress, DeferUntil: &future, UpdatedAt: ancient, CreatedAt: ancient},
	}

	st := ComputeStaleness(nil, parkedOnly, now)
	if st != nil {
		t.Fatalf("expected nil staleness for parked issues, got %+v", st)
	}
	alerts := buildTriageAlerts(nil, parkedOnly, nil, st, nil, now)
	for _, a := range alerts {
		if a.Type == "stale" || a.Type == "abandoned_claim" {
			t.Fatalf("parked beads emitted %s alert: %+v", a.Type, a)
		}
	}

	withExpiredDefer := append(parkedOnly,
		model.Issue{
			ID:         "UNPARKED-CLAIM",
			Status:     model.StatusInProgress,
			Assignee:   "alice",
			DeferUntil: &past,
			UpdatedAt:  ancient,
			CreatedAt:  ancient,
		},
		model.Issue{
			ID:        "UNASSIGNED-IP",
			Status:    model.StatusInProgress,
			Assignee:  "",
			UpdatedAt: ancient,
			CreatedAt: ancient,
		},
	)
	stActive := ComputeStaleness(nil, withExpiredDefer, now)
	if stActive.StaleCount != 2 {
		t.Fatalf("expected StaleCount=2 for UNPARKED-CLAIM + UNASSIGNED-IP, got %+v", stActive)
	}
	activeAlerts := buildTriageAlerts(nil, withExpiredDefer, nil, stActive, nil, now)
	foundAbandoned := false
	for _, a := range activeAlerts {
		if a.Type == "abandoned_claim" {
			if len(a.IssueIDs) != 1 || a.IssueIDs[0] != "UNPARKED-CLAIM" {
				t.Fatalf("expected abandoned_claim solely for assigned UNPARKED-CLAIM (excluding UNASSIGNED-IP), got %+v", a)
			}
			foundAbandoned = true
		}
	}
	if !foundAbandoned {
		t.Fatalf("expected abandoned_claim alert solely for UNPARKED-CLAIM, got %+v", activeAlerts)
	}

	// Regression (RC-C35): ComputeProjectVelocity must reject non-nil zero *ClosedAt with zero UpdatedAt,
	// and must not leak Estimated=true when a nil-ClosedAt issue has a future UpdatedAt (> now).
	zeroClosed := time.Time{}
	validClosed := now.Add(-2 * 24 * time.Hour)
	vel := ComputeProjectVelocity([]model.Issue{
		{ID: "V-VALID", Status: model.StatusClosed, ClosedAt: &validClosed},
		{ID: "V-ZERO", Status: model.StatusClosed, ClosedAt: &zeroClosed},
		{ID: "V-FUTURE-UPD", Status: model.StatusClosed, ClosedAt: nil, UpdatedAt: now.Add(48 * time.Hour)},
	}, now, 8)
	if vel.ClosedLast7Days != 1 || vel.ClosedLast30Days != 1 || vel.Estimated {
		t.Fatalf("ComputeProjectVelocity = %+v, want ClosedLast7=1 ClosedLast30=1 Estimated=false", vel)
	}
}

func TestScopedInsightsAndTriageHealth_FilterNonCandidateCycles(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

	// Case 1: 1-hop non-candidate neighbor cycle (back-1 <-> back-2) blocks candidate front-1.
	// Scoped to frontend candidates: pure non-candidate cycle must NOT leak into scoped insights or ProjectHealth.Graph.
	neighborCycleOnly := []model.Issue{
		{
			ID:        "front-1",
			Title:     "Frontend task",
			Status:    model.StatusOpen,
			Priority:  1,
			Labels:    []string{"frontend"},
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "front-1", DependsOnID: "back-1", Type: model.DepBlocks},
			},
		},
		{
			ID:        "back-1",
			Title:     "Backend cycle A",
			Status:    model.StatusOpen,
			Priority:  1,
			Labels:    []string{"backend"},
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "back-1", DependsOnID: "back-2", Type: model.DepBlocks},
			},
		},
		{
			ID:        "back-2",
			Title:     "Backend cycle B",
			Status:    model.StatusOpen,
			Priority:  1,
			Labels:    []string{"backend"},
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "back-2", DependsOnID: "back-1", Type: model.DepBlocks},
			},
		},
	}

	candidates := map[string]bool{"front-1": true}
	readiness := model.NewReadinessIndex(neighborCycleOnly)

	anScoped := NewAnalyzer(neighborCycleOnly)
	anScoped.SetReadinessScope(readiness, candidates)
	stats := anScoped.AnalyzeAsync(context.Background())
	stats.WaitForPhase2()

	unscopedInsights := stats.GenerateInsights(10)
	if len(unscopedInsights.Cycles) != 1 {
		t.Fatalf("expected unscoped GenerateInsights to retain 1 cycle, got %v", unscopedInsights.Cycles)
	}
	scopedInsights := anScoped.GenerateScopedInsights(stats, 10, false)
	if len(scopedInsights.Cycles) != 0 {
		t.Fatalf("expected GenerateScopedInsights to exclude non-candidate cycle, got %v", scopedInsights.Cycles)
	}

	unscopedTriage := ComputeTriageWithOptionsAndTime(neighborCycleOnly, TriageOptions{WaitForPhase2: true}, now)
	if !unscopedTriage.ProjectHealth.Graph.HasCycles || unscopedTriage.ProjectHealth.Graph.CycleCount != 1 {
		t.Fatalf("expected unscoped triage GraphHealth to report 1 cycle, got %+v", unscopedTriage.ProjectHealth.Graph)
	}

	scopedTriage := ComputeTriageFromAnalyzer(anScoped, stats, neighborCycleOnly, TriageOptions{
		WaitForPhase2: true,
		CandidateIDs:  candidates,
		Readiness:     readiness,
	}, now)
	if scopedTriage.ProjectHealth.Graph.HasCycles {
		t.Fatalf("expected scoped triage GraphHealth.HasCycles=false for pure non-candidate cycle, got %+v", scopedTriage.ProjectHealth.Graph)
	}
	if scopedTriage.ProjectHealth.Graph.CycleCount != 0 {
		t.Fatalf("expected scoped triage GraphHealth.CycleCount=0, got %+v", scopedTriage.ProjectHealth.Graph)
	}

	// Case 2 (positive control): add a candidate-touching cycle (front-2 <-> back-3).
	withCandidateCycle := append(model.CloneIssues(neighborCycleOnly),
		model.Issue{
			ID:        "front-2",
			Title:     "Frontend in cross-label cycle",
			Status:    model.StatusOpen,
			Priority:  1,
			Labels:    []string{"frontend"},
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "front-2", DependsOnID: "back-3", Type: model.DepBlocks},
			},
		},
		model.Issue{
			ID:        "back-3",
			Title:     "Backend in cross-label cycle",
			Status:    model.StatusOpen,
			Priority:  1,
			Labels:    []string{"backend"},
			UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "back-3", DependsOnID: "front-2", Type: model.DepBlocks},
			},
		},
	)
	candidatesBoth := map[string]bool{"front-1": true, "front-2": true}
	readinessBoth := model.NewReadinessIndex(withCandidateCycle)
	anBoth := NewAnalyzer(withCandidateCycle)
	anBoth.SetReadinessScope(readinessBoth, candidatesBoth)
	statsBoth := anBoth.AnalyzeAsync(context.Background())
	statsBoth.WaitForPhase2()

	scopedBothInsights := anBoth.GenerateScopedInsights(statsBoth, 10, false)
	if len(scopedBothInsights.Cycles) != 1 {
		t.Fatalf("expected 1 candidate-touching cycle in scoped insights, got %v", scopedBothInsights.Cycles)
	}
	scopedBothTriage := ComputeTriageFromAnalyzer(anBoth, statsBoth, withCandidateCycle, TriageOptions{
		WaitForPhase2: true,
		CandidateIDs:  candidatesBoth,
		Readiness:     readinessBoth,
	}, now)
	if !scopedBothTriage.ProjectHealth.Graph.HasCycles || scopedBothTriage.ProjectHealth.Graph.CycleCount != 1 {
		t.Fatalf("expected scoped triage GraphHealth to report exactly 1 candidate-touching cycle, got %+v", scopedBothTriage.ProjectHealth.Graph)
	}
}

func TestComputeTriageWithOptions_UnblockScopePreservesDownstreamUnblocks(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID:        "BUG-1",
			Title:     "Actionable blocker bug",
			Status:    model.StatusOpen,
			IssueType: model.TypeBug,
			Priority:  1,
			CreatedAt: now.Add(-48 * time.Hour),
			UpdatedAt: now.Add(-2 * time.Hour),
		},
		{
			ID:        "BUG-SOLO",
			Title:     "Standalone actionable bug",
			Status:    model.StatusOpen,
			IssueType: model.TypeBug,
			Priority:  1,
			CreatedAt: now.Add(-48 * time.Hour),
			UpdatedAt: now.Add(-2 * time.Hour),
		},
		{
			ID:        "DOWN-1",
			Title:     "Blocked downstream bug 1",
			Status:    model.StatusOpen,
			IssueType: model.TypeBug,
			Priority:  1,
			CreatedAt: now.Add(-24 * time.Hour),
			UpdatedAt: now.Add(-1 * time.Hour),
			Dependencies: []*model.Dependency{
				{IssueID: "DOWN-1", DependsOnID: "BUG-1", Type: model.DepBlocks},
			},
		},
		{
			ID:        "DOWN-2",
			Title:     "Blocked downstream bug 2",
			Status:    model.StatusOpen,
			IssueType: model.TypeBug,
			Priority:  1,
			CreatedAt: now.Add(-24 * time.Hour),
			UpdatedAt: now.Add(-1 * time.Hour),
			Dependencies: []*model.Dependency{
				{IssueID: "DOWN-2", DependsOnID: "BUG-1", Type: model.DepBlocks},
			},
		},
		{
			ID:        "OUT-OF-RECIPE",
			Title:     "Downstream chore outside recipe filter",
			Status:    model.StatusOpen,
			IssueType: model.TypeChore,
			Priority:  2,
			CreatedAt: now.Add(-24 * time.Hour),
			UpdatedAt: now.Add(-1 * time.Hour),
			Dependencies: []*model.Dependency{
				{IssueID: "OUT-OF-RECIPE", DependsOnID: "BUG-1", Type: model.DepBlocks},
			},
		},
	}

	candidates := map[string]bool{
		"BUG-1":    true,
		"BUG-SOLO": true,
	}
	unblockScope := map[string]bool{
		"BUG-1":    true,
		"BUG-SOLO": true,
		"DOWN-1":   true,
		"DOWN-2":   true,
	}

	triage := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		WaitForPhase2: true,
		CandidateIDs:  candidates,
		UnblockIDs:    unblockScope,
		Readiness:     model.NewReadinessIndex(issues),
	}, now)

	if len(triage.Recommendations) != 2 {
		t.Fatalf("expected exactly 2 recommendations (BUG-1 and BUG-SOLO), got %d: %+v", len(triage.Recommendations), triage.Recommendations)
	}
	for _, rec := range triage.Recommendations {
		if rec.ID != "BUG-1" && rec.ID != "BUG-SOLO" {
			t.Fatalf("non-candidate %s leaked into Recommendations: %+v", rec.ID, triage.Recommendations)
		}
	}
	if triage.Recommendations[0].ID != "BUG-1" || triage.Recommendations[1].ID != "BUG-SOLO" {
		t.Fatalf("expected BUG-1 ranked above BUG-SOLO, got [%s, %s]", triage.Recommendations[0].ID, triage.Recommendations[1].ID)
	}
	wantUnblocks := []string{"DOWN-1", "DOWN-2"}
	if !reflect.DeepEqual(triage.Recommendations[0].UnblocksIDs, wantUnblocks) {
		t.Fatalf("BUG-1.UnblocksIDs = %v, want %v", triage.Recommendations[0].UnblocksIDs, wantUnblocks)
	}

	// Verify Analyzer WhatIf simulation also honors UnblockScope while keeping top-level candidate eligibility on CandidateIDs.
	an := NewAnalyzer(issues)
	an.SetNow(now)
	an.SetReadinessScope(model.NewReadinessIndex(issues), candidates)
	an.SetUnblockScope(unblockScope)
	stats := an.Analyze()
	if nonCand := an.ComputeWhatIf("DOWN-1", &stats); nonCand != nil {
		t.Fatalf("expected ComputeWhatIf(DOWN-1) == nil when excluded from CandidateIDs, got %+v", nonCand)
	}
	bug1WhatIf := an.ComputeWhatIf("BUG-1", &stats)
	if bug1WhatIf == nil {
		t.Fatal("expected non-nil ComputeWhatIf(BUG-1)")
	}
	if bug1WhatIf.Delta.DirectUnblocks != 2 || !reflect.DeepEqual(bug1WhatIf.Delta.UnblockedIssueIDs, wantUnblocks) {
		t.Fatalf("BUG-1 WhatIf delta = %+v, want DirectUnblocks=2 UnblockedIssueIDs=%v", bug1WhatIf.Delta, wantUnblocks)
	}
}

func TestComputeTriageFromAnalyzer_VelocityIssuesConsistentWithAlerts(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	openIssue := model.Issue{
		ID:        "OPEN-1",
		Title:     "Active actionable work",
		Status:    model.StatusOpen,
		IssueType: model.TypeTask,
		Priority:  1,
		CreatedAt: now.Add(-48 * time.Hour),
		UpdatedAt: now.Add(-2 * time.Hour),
	}

	allIssues := []model.Issue{openIssue}
	// Add 12 issues closed in prior 4 weeks (10..24 days ago -> avg 3.0/wk) and 0 closed in last 7 days.
	for i := 0; i < 12; i++ {
		closedAt := now.AddDate(0, 0, -(10 + i))
		createdAt := closedAt.Add(-24 * time.Hour)
		allIssues = append(allIssues, model.Issue{
			ID:        fmt.Sprintf("CLOSED-%02d", i+1),
			Title:     fmt.Sprintf("Historical closed %d", i+1),
			Status:    model.StatusClosed,
			IssueType: model.TypeTask,
			Priority:  2,
			CreatedAt: createdAt,
			UpdatedAt: closedAt,
			ClosedAt:  &closedAt,
		})
	}

	candidates := map[string]bool{"OPEN-1": true}
	readiness := model.NewReadinessIndex(allIssues)
	an := NewAnalyzer(allIssues)
	an.SetNow(now)
	an.SetReadinessScope(readiness, candidates)
	stats := an.AnalyzeAsync(context.Background())
	stats.WaitForPhase2()

	// Without VelocityIssues, candidateIssues contains only OPEN-1 -> 0 historical closures, no velocity_drop alert.
	withoutVel := ComputeTriageFromAnalyzer(an, stats, allIssues, TriageOptions{
		WaitForPhase2: true,
		CandidateIDs:  candidates,
		Readiness:     readiness,
	}, now)
	if withoutVel.ProjectHealth.Velocity != nil && withoutVel.ProjectHealth.Velocity.ClosedLast30Days != 0 {
		t.Fatalf("expected 0 candidate closures without VelocityIssues, got %+v", withoutVel.ProjectHealth.Velocity)
	}

	// With VelocityIssues, ProjectHealth.Velocity and Alerts see the identical dataset in one pass.
	withVel := ComputeTriageFromAnalyzer(an, stats, allIssues, TriageOptions{
		WaitForPhase2:  true,
		CandidateIDs:   candidates,
		VelocityIssues: allIssues,
		Readiness:      readiness,
	}, now)
	if withVel.ProjectHealth.Velocity == nil {
		t.Fatal("expected non-nil ProjectHealth.Velocity")
	}
	if withVel.ProjectHealth.Velocity.ClosedLast30Days != 12 || withVel.ProjectHealth.Velocity.ClosedLast7Days != 0 {
		t.Fatalf("unexpected ProjectHealth.Velocity: %+v", withVel.ProjectHealth.Velocity)
	}

	foundVelocityAlert := false
	for _, alert := range withVel.Alerts {
		if alert.Type == "velocity_drop" {
			foundVelocityAlert = true
			if !strings.Contains(alert.Message, "(0)") || !strings.Contains(alert.Message, "(3.0/wk)") {
				t.Fatalf("unexpected velocity_drop message: %q", alert.Message)
			}
		}
	}
	if !foundVelocityAlert {
		t.Fatalf("expected velocity_drop alert when VelocityIssues shows 3.0/wk -> 0/wk drop, got alerts=%+v", withVel.Alerts)
	}
}

func TestTriageResult_ExposesAllScoresAndUnblocksMap(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	var allIssues []model.Issue
	candidates := make(map[string]bool)

	for i := 1; i <= 12; i++ {
		id := fmt.Sprintf("CAND-%02d", i)
		prio := 2
		if i <= 3 {
			prio = 0 // Ensure CAND-01..CAND-03 dominate TopN=3
		} else if i == 11 || i == 12 {
			prio = 4 // Force CAND-12 below TopN=3 while still unblocking CAND-11
		}
		allIssues = append(allIssues, model.Issue{
			ID:        id,
			Title:     fmt.Sprintf("Candidate %02d", i),
			Status:    model.StatusOpen,
			IssueType: model.TypeTask,
			Priority:  prio,
			CreatedAt: now.Add(-24 * time.Hour),
			UpdatedAt: now.Add(-time.Hour),
		})
		candidates[id] = true
	}
	// CAND-04 and CAND-05 depend on CAND-01; CAND-06 and CAND-07 depend on CAND-02;
	// CAND-08 and CAND-09 depend on CAND-03; CAND-11 depends on low-priority CAND-12.
	allIssues[3].Dependencies = []*model.Dependency{{IssueID: "CAND-04", DependsOnID: "CAND-01", Type: model.DepBlocks}}
	allIssues[4].Dependencies = []*model.Dependency{{IssueID: "CAND-05", DependsOnID: "CAND-01", Type: model.DepBlocks}}
	allIssues[5].Dependencies = []*model.Dependency{{IssueID: "CAND-06", DependsOnID: "CAND-02", Type: model.DepBlocks}}
	allIssues[6].Dependencies = []*model.Dependency{{IssueID: "CAND-07", DependsOnID: "CAND-02", Type: model.DepBlocks}}
	allIssues[7].Dependencies = []*model.Dependency{{IssueID: "CAND-08", DependsOnID: "CAND-03", Type: model.DepBlocks}}
	allIssues[8].Dependencies = []*model.Dependency{{IssueID: "CAND-09", DependsOnID: "CAND-03", Type: model.DepBlocks}}
	allIssues[10].Dependencies = []*model.Dependency{{IssueID: "CAND-11", DependsOnID: "CAND-12", Type: model.DepBlocks}}

	// Negative control 1: closed candidate must not enter AllScores or UnblocksMap.
	closedAt := now.Add(-2 * time.Hour)
	allIssues = append(allIssues, model.Issue{
		ID:        "CAND-CLOSED",
		Title:     "Closed candidate",
		Status:    model.StatusClosed,
		IssueType: model.TypeTask,
		Priority:  0,
		CreatedAt: now.Add(-48 * time.Hour),
		UpdatedAt: closedAt,
		ClosedAt:  &closedAt,
	})
	candidates["CAND-CLOSED"] = true

	// Negative control 2: out-of-scope issues (including one blocked by CAND-01) must not leak.
	allIssues = append(allIssues,
		model.Issue{
			ID:        "EXT-01",
			Title:     "External root",
			Status:    model.StatusOpen,
			IssueType: model.TypeTask,
			Priority:  0,
			CreatedAt: now.Add(-24 * time.Hour),
			UpdatedAt: now.Add(-time.Hour),
		},
		model.Issue{
			ID:        "EXT-02",
			Title:     "External dependent",
			Status:    model.StatusOpen,
			IssueType: model.TypeTask,
			Priority:  0,
			CreatedAt: now.Add(-24 * time.Hour),
			UpdatedAt: now.Add(-time.Hour),
			Dependencies: []*model.Dependency{
				{IssueID: "EXT-02", DependsOnID: "EXT-01", Type: model.DepBlocks},
				{IssueID: "EXT-02", DependsOnID: "CAND-01", Type: model.DepBlocks},
			},
		},
	)

	readiness := model.NewReadinessIndex(allIssues)
	an := NewAnalyzer(allIssues)
	an.SetNow(now)
	an.SetReadinessScope(readiness, candidates)
	stats := an.AnalyzeAsync(context.Background())
	stats.WaitForPhase2()

	res := ComputeTriageFromAnalyzer(an, stats, allIssues, TriageOptions{
		TopN:          3,
		WaitForPhase2: true,
		CandidateIDs:  candidates,
		Readiness:     readiness,
	}, now)

	if len(res.Recommendations) != 3 {
		t.Fatalf("Recommendations len = %d, want TopN=3", len(res.Recommendations))
	}
	if len(res.AllScores) != 12 {
		t.Fatalf("AllScores len = %d, want all 12 active candidates", len(res.AllScores))
	}
	if _, ok := res.AllScores["CAND-12"]; !ok {
		t.Fatalf("expected truncated low-priority CAND-12 in AllScores, got %v", res.AllScores)
	}
	for _, rec := range res.Recommendations {
		if rec.ID == "CAND-12" {
			t.Fatalf("expected CAND-12 to fall outside TopN=3 Recommendations")
		}
	}
	if got := res.UnblocksMap["CAND-01"]; !reflect.DeepEqual(got, []string{"CAND-04", "CAND-05"}) {
		t.Fatalf("UnblocksMap[CAND-01] = %v, want [CAND-04 CAND-05]", got)
	}
	if got := res.UnblocksMap["CAND-12"]; !reflect.DeepEqual(got, []string{"CAND-11"}) {
		t.Fatalf("UnblocksMap[CAND-12] = %v, want [CAND-11] even past TopN", got)
	}

	// Defensive copy check: mutating UnblocksMap must not mutate Recommendations.
	res.UnblocksMap["CAND-01"][0] = "MUTATED"
	for _, rec := range res.Recommendations {
		if rec.ID == "CAND-01" && !reflect.DeepEqual(rec.UnblocksIDs, []string{"CAND-04", "CAND-05"}) {
			t.Fatalf("mutating UnblocksMap aliased Recommendation.UnblocksIDs: %v", rec.UnblocksIDs)
		}
	}

	// Negative controls: closed candidate and out-of-scope issues excluded.
	for _, excluded := range []string{"CAND-CLOSED", "EXT-01", "EXT-02"} {
		if _, ok := res.AllScores[excluded]; ok {
			t.Fatalf("unexpected %s in AllScores", excluded)
		}
		if _, ok := res.UnblocksMap[excluded]; ok {
			t.Fatalf("unexpected %s in UnblocksMap", excluded)
		}
	}

	// JSON wire check: AllScores and UnblocksMap must never serialize onto --robot-triage output.
	wireBytes, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal(TriageResult): %v", err)
	}
	wire := string(wireBytes)
	for _, forbidden := range []string{"AllScores", "all_scores", "UnblocksMap", "unblocks_map"} {
		if strings.Contains(wire, forbidden) {
			t.Fatalf("JSON wire leaked internal field %q: %s", forbidden, wire)
		}
	}
}

func TestScopedGraphTotals_InducedSubgraph(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	closedAt := now.Add(-3 * time.Hour)

	// 6 total nodes, 6 unique blocking edges (unscoped density = 6 / 30 = 0.2).
	// Scoped candidates {C1, C2, C3, C4}: 4 nodes, 2 induced blocking edges C2->C1 and C3->C2
	// (induced density = 2 / 12 = 0.166666..., rounded to 0.1667 in GraphHealth).
	issues := []model.Issue{
		{
			ID: "C1", Title: "Candidate root", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1,
			CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now.Add(-time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "C1", DependsOnID: "X1", Type: model.DepBlocks}},
		},
		{
			ID: "C2", Title: "Candidate mid", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1,
			CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now.Add(-time.Hour),
			Dependencies: []*model.Dependency{
				{IssueID: "C2", DependsOnID: "C1", Type: model.DepBlocks},
				{IssueID: "C2", DependsOnID: "C1", Type: model.DepBlocks}, // duplicate edge must dedup
			},
		},
		{
			ID: "C3", Title: "Candidate leaf", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 2,
			CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now.Add(-time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "C3", DependsOnID: "C2", Type: model.DepBlocks}},
		},
		{
			ID: "C4", Title: "Candidate closed", Status: model.StatusClosed, IssueType: model.TypeTask, Priority: 2,
			CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: closedAt, ClosedAt: &closedAt,
		},
		{
			ID: "X1", Title: "External 1", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1,
			CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now.Add(-time.Hour),
			Dependencies: []*model.Dependency{{IssueID: "X1", DependsOnID: "C2", Type: model.DepBlocks}},
		},
		{
			ID: "X2", Title: "External 2", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1,
			CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now.Add(-time.Hour),
			Dependencies: []*model.Dependency{
				{IssueID: "X2", DependsOnID: "X1", Type: model.DepBlocks},
				{IssueID: "X2", DependsOnID: "C3", Type: model.DepBlocks},
			},
		},
	}

	// Negative control 1: unscoped analyzer reports full 6-node, 6-edge totals.
	unscoped := NewAnalyzer(issues)
	unscoped.SetNow(now)
	if unscoped.HasScope() {
		t.Fatal("expected HasScope() == false on unscoped analyzer")
	}
	unscopedStats := unscoped.AnalyzeAsync(context.Background())
	unscopedStats.WaitForPhase2()
	if n, e, d := unscoped.ScopedGraphTotals(unscopedStats); n != 6 || e != 6 || d < 0.1999 || d > 0.2001 {
		t.Fatalf("unscoped ScopedGraphTotals = (%d, %d, %.6f), want (6, 6, 0.2)", n, e, d)
	}

	candidates := map[string]bool{"C1": true, "C2": true, "C3": true, "C4": true}
	readiness := model.NewReadinessIndex(issues)
	scoped := NewAnalyzer(issues)
	scoped.SetNow(now)
	scoped.SetReadinessScope(readiness, candidates)
	if !scoped.HasScope() {
		t.Fatal("expected HasScope() == true on candidate-scoped analyzer")
	}
	scopedStats := scoped.AnalyzeAsync(context.Background())
	scopedStats.WaitForPhase2()

	wantDensity := 2.0 / 12.0
	for _, s := range []*GraphStats{scopedStats, nil} {
		n, e, d := scoped.ScopedGraphTotals(s)
		if n != 4 || e != 2 || d < wantDensity-1e-9 || d > wantDensity+1e-9 {
			t.Fatalf("scoped ScopedGraphTotals(stats=%v) = (%d, %d, %.9f), want (4, 2, %.9f)", s != nil, n, e, d, wantDensity)
		}
	}

	triage := ComputeTriageFromAnalyzer(scoped, scopedStats, issues, TriageOptions{
		WaitForPhase2: true,
		CandidateIDs:  candidates,
		Readiness:     readiness,
	}, now)
	if triage.Meta.IssueCount != 4 {
		t.Fatalf("TriageResult.Meta.IssueCount = %d, want scoped count 4 (not full corpus 6)", triage.Meta.IssueCount)
	}
	if triage.ProjectHealth.Graph.NodeCount != 4 || triage.ProjectHealth.Graph.EdgeCount != 2 {
		t.Fatalf("ProjectHealth.Graph = %+v, want NodeCount=4 EdgeCount=2", triage.ProjectHealth.Graph)
	}
	if triage.ProjectHealth.Graph.Density < wantDensity-1e-9 || triage.ProjectHealth.Graph.Density > wantDensity+1e-9 {
		t.Fatalf("ProjectHealth.Graph.Density = %v, want %v (not unscoped 0.2)", triage.ProjectHealth.Graph.Density, wantDensity)
	}

	ins := scoped.GenerateScopedInsights(scopedStats, 10, true)
	if ins.ClusterDensity < wantDensity-1e-9 || ins.ClusterDensity > wantDensity+1e-9 {
		t.Fatalf("GenerateScopedInsights.ClusterDensity = %.9f, want %.9f", ins.ClusterDensity, wantDensity)
	}

	// ParallelGain on >5000 PreRecipeIssues with narrow candidate scope must run on the scoped
	// active subgraph rather than bailing out at parallelGainMaxIssues (5000).
	// D-ROOT unblocks two independent branches (D-LEFT and D-RIGHT), raising parallel tracks 1 -> 2 (gain +1).
	largeIssues := make([]model.Issue, 0, parallelGainMaxIssues+5)
	largeIssues = append(largeIssues,
		model.Issue{ID: "D-ROOT", Title: "Fanout root", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 0},
		model.Issue{
			ID: "D-LEFT", Title: "Branch left", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1,
			Dependencies: []*model.Dependency{{IssueID: "D-LEFT", DependsOnID: "D-ROOT", Type: model.DepBlocks}},
		},
		model.Issue{
			ID: "D-RIGHT", Title: "Branch right", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1,
			Dependencies: []*model.Dependency{{IssueID: "D-RIGHT", DependsOnID: "D-ROOT", Type: model.DepBlocks}},
		},
	)
	for i := 0; i < parallelGainMaxIssues+1; i++ {
		largeIssues = append(largeIssues, model.Issue{
			ID:        fmt.Sprintf("NOISE-%04d", i),
			Title:     "Out-of-scope open issue",
			Status:    model.StatusOpen,
			IssueType: model.TypeTask,
			Priority:  3,
		})
	}

	// Negative control 2: unscoped >5000-open-issue analyzer skips ParallelGain at parallelGainMaxIssues.
	unscopedLarge := NewAnalyzer(largeIssues)
	unscopedAdv := unscopedLarge.GenerateAdvancedInsights(DefaultAdvancedInsightsConfig())
	if unscopedAdv.ParallelGain == nil || unscopedAdv.ParallelGain.Status.State != "skipped" || !strings.Contains(unscopedAdv.ParallelGain.Status.Reason, "exceeds") {
		t.Fatalf("expected unscoped >5000 graph to skip ParallelGain, got %+v", unscopedAdv.ParallelGain)
	}

	fanoutScope := map[string]bool{"D-ROOT": true, "D-LEFT": true, "D-RIGHT": true}
	scopedLarge := NewAnalyzer(largeIssues)
	scopedLarge.SetReadinessScope(model.NewReadinessIndex(largeIssues), fanoutScope)
	scopedAdv := scopedLarge.GenerateAdvancedInsights(DefaultAdvancedInsightsConfig())
	if scopedAdv.ParallelGain == nil || scopedAdv.ParallelGain.Status.State != "computed" {
		t.Fatalf("expected scoped 3-candidate subgraph on >5000-issue corpus to compute ParallelGain, got %+v", scopedAdv.ParallelGain)
	}
	foundRoot := false
	for _, item := range scopedAdv.ParallelGain.Metrics {
		if strings.HasPrefix(item.ID, "NOISE-") {
			t.Fatalf("out-of-scope issue leaked into ParallelGain.Metrics: %+v", item)
		}
		if item.ID == "D-ROOT" && item.Gain == 1 {
			foundRoot = true
		}
	}
	if !foundRoot {
		t.Fatalf("expected D-ROOT with Gain=1 in scoped ParallelGain.Metrics, got %+v", scopedAdv.ParallelGain.Metrics)
	}
}

func TestComputeTriage_GroupedSlicesNonNilWhenEmpty(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	closedAt := now.Add(-time.Hour)
	closedOnly := []model.Issue{
		{
			ID: "c-1", Title: "Already done", Status: model.StatusClosed,
			Priority: 1, IssueType: model.TypeTask, CreatedAt: closedAt, UpdatedAt: closedAt, ClosedAt: &closedAt,
		},
	}

	for _, tc := range []struct {
		name   string
		issues []model.Issue
	}{
		{name: "empty_corpus", issues: nil},
		{name: "all_closed_corpus", issues: closedOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grouped := ComputeTriageWithOptionsAndTime(tc.issues, TriageOptions{
				WaitForPhase2: true,
				GroupByTrack:  true,
				GroupByLabel:  true,
			}, now)
			if grouped.RecommendationsByTrack == nil || len(grouped.RecommendationsByTrack) != 0 {
				t.Fatalf("GroupByTrack=true: RecommendationsByTrack = %#v, want non-nil empty slice", grouped.RecommendationsByTrack)
			}
			if grouped.RecommendationsByLabel == nil || len(grouped.RecommendationsByLabel) != 0 {
				t.Fatalf("GroupByLabel=true: RecommendationsByLabel = %#v, want non-nil empty slice", grouped.RecommendationsByLabel)
			}

			// Planted negative control: when GroupByTrack/GroupByLabel are false, slices stay nil.
			ungrouped := ComputeTriageWithOptionsAndTime(tc.issues, TriageOptions{
				WaitForPhase2: true,
			}, now)
			if ungrouped.RecommendationsByTrack != nil {
				t.Fatalf("GroupByTrack=false: RecommendationsByTrack = %#v, want nil", ungrouped.RecommendationsByTrack)
			}
			if ungrouped.RecommendationsByLabel != nil {
				t.Fatalf("GroupByLabel=false: RecommendationsByLabel = %#v, want nil", ungrouped.RecommendationsByLabel)
			}
		})
	}
}

func TestBuildUnblocksMap_ParentChildAndDualEdgePropagation(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{ID: "ROOT", Title: "Root blocker", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 0, CreatedAt: now, UpdatedAt: now},
		{
			ID: "P", Title: "Blocked parent epic", Status: model.StatusOpen, IssueType: model.TypeEpic, Priority: 1, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "P", DependsOnID: "ROOT", Type: model.DepBlocks},
			},
		},
		{
			ID: "CHILD-1", Title: "Dual-edge child", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "CHILD-1", DependsOnID: "P", Type: model.DepParentChild},
				{IssueID: "CHILD-1", DependsOnID: "ROOT", Type: model.DepBlocks},
			},
		},
		{ID: "READY-EPIC", Title: "Already ready epic", Status: model.StatusOpen, IssueType: model.TypeEpic, Priority: 2, CreatedAt: now, UpdatedAt: now},
		{
			ID: "READY-CHILD", Title: "Already ready child", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 2, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "READY-CHILD", DependsOnID: "READY-EPIC", Type: model.DepParentChild},
			},
		},
	}
	for i := 2; i <= 5; i++ {
		id := fmt.Sprintf("CHILD-%d", i)
		issues = append(issues, model.Issue{
			ID: id, Title: id, Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 2, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: id, DependsOnID: "P", Type: model.DepParentChild},
			},
		})
	}

	res := ComputeTriageWithOptionsAndTime(issues, TriageOptions{WaitForPhase2: true}, now)
	wantRoot := []string{"CHILD-1", "CHILD-2", "CHILD-3", "CHILD-4", "CHILD-5", "P"}
	if !reflect.DeepEqual(res.UnblocksMap["ROOT"], wantRoot) {
		t.Fatalf("UnblocksMap[ROOT] = %v, want %v", res.UnblocksMap["ROOT"], wantRoot)
	}
	if len(res.BlockersToClear) == 0 || res.BlockersToClear[0].ID != "ROOT" || res.BlockersToClear[0].UnblocksCount != 6 {
		t.Fatalf("BlockersToClear = %+v, want ROOT leading with UnblocksCount=6", res.BlockersToClear)
	}

	// Planted negative controls:
	// 1. Blocked epic P cannot unblock dual-edge CHILD-1 while ROOT remains open.
	for _, u := range res.UnblocksMap["P"] {
		if u == "CHILD-1" {
			t.Fatalf("blocked epic P falsely credited with unblocking dual-edge CHILD-1: %v", res.UnblocksMap["P"])
		}
	}
	// 2. Closing an already-ready epic READY-EPIC must report 0 unblocks for READY-CHILD.
	if got := res.UnblocksMap["READY-EPIC"]; len(got) != 0 {
		t.Fatalf("UnblocksMap[READY-EPIC] = %v, want nil/empty", got)
	}
}

func TestExtractDescendantSubgraph_IgnoresAssociativeLinks(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{ID: "ROOT", Title: "Root", Status: model.StatusOpen, IssueType: model.TypeEpic, Priority: 1, CreatedAt: now, UpdatedAt: now},
		{
			ID: "BLK-1", Title: "Blocked child", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "BLK-1", DependsOnID: "ROOT", Type: model.DepBlocks}},
		},
		{
			ID: "PC-1", Title: "Hierarchy descendant", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 2, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "PC-1", DependsOnID: "BLK-1", Type: model.DepParentChild}},
		},
		{
			ID: "COND-1", Title: "Conditional blocker descendant", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 2, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "COND-1", DependsOnID: "ROOT", Type: model.DepConditionalBlocks}},
		},
		// Planted negative controls: associative DepRelated and DepDiscoveredFrom must not leak into --graph-root.
		{
			ID: "REL-LEAK", Title: "Associative related", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 0, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "REL-LEAK", DependsOnID: "ROOT", Type: model.DepRelated}},
		},
		{
			ID: "DISC-LEAK", Title: "Discovered-from note", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 0, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "DISC-LEAK", DependsOnID: "BLK-1", Type: model.DepDiscoveredFrom}},
		},
	}

	sub := extractDescendantSubgraph(issues, "ROOT")
	gotIDs := make([]string, len(sub))
	for i, iss := range sub {
		gotIDs[i] = iss.ID
	}
	wantIDs := []string{"ROOT", "BLK-1", "PC-1", "COND-1"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("extractDescendantSubgraph(ROOT) = %v, want %v (associative edges leaked)", gotIDs, wantIDs)
	}

	res := ComputeTriageWithOptionsAndTime(issues, TriageOptions{
		WaitForPhase2: true,
		RootIssueID:   "ROOT",
	}, now)
	for _, rec := range res.Recommendations {
		if rec.ID == "REL-LEAK" || rec.ID == "DISC-LEAK" {
			t.Fatalf("RootIssueID=ROOT triage leaked associative node %s: %+v", rec.ID, res.Recommendations)
		}
	}
}

func TestBuildUnblocksMap_RetainsFutureDeferredBlockerWithholdingDeferredSuccessor(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	future := now.Add(24 * time.Hour)
	closedAt := now.Add(-time.Hour)
	issues := []model.Issue{
		{ID: "DEF-BLOCKER", Title: "Snoozed blocker", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1, DeferUntil: &future, CreatedAt: now, UpdatedAt: now},
		{
			ID: "WAITING", Title: "Non-deferred dependent", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "WAITING", DependsOnID: "DEF-BLOCKER", Type: model.DepBlocks}},
		},
		{ID: "OPEN-BLOCKER", Title: "Ready blocker", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 2, CreatedAt: now, UpdatedAt: now},
		{
			ID: "DEF-SUCCESSOR", Title: "Deferred dependent", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 2, DeferUntil: &future, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "DEF-SUCCESSOR", DependsOnID: "OPEN-BLOCKER", Type: model.DepBlocks}},
		},
		{ID: "CLOSED-BLOCKER", Title: "Already closed", Status: model.StatusClosed, IssueType: model.TypeTask, Priority: 2, CreatedAt: closedAt, UpdatedAt: closedAt, ClosedAt: &closedAt},
	}

	an := NewAnalyzer(issues)
	an.SetNow(now)
	res := ComputeTriageWithOptionsAndTime(issues, TriageOptions{WaitForPhase2: true}, now)

	// Positive observable: future-deferred blocker retains UnblocksMap["DEF-BLOCKER"] == ["WAITING"], matching Analyzer.ComputeUnblocks!
	want := []string{"WAITING"}
	if !reflect.DeepEqual(an.ComputeUnblocks("DEF-BLOCKER"), want) {
		t.Fatalf("Analyzer.ComputeUnblocks(DEF-BLOCKER) = %v, want %v", an.ComputeUnblocks("DEF-BLOCKER"), want)
	}
	if !reflect.DeepEqual(res.UnblocksMap["DEF-BLOCKER"], want) {
		t.Fatalf("UnblocksMap[DEF-BLOCKER] = %v, want %v", res.UnblocksMap["DEF-BLOCKER"], want)
	}

	// Planted negative controls: deferred successor stays withheld, and closed blocker stays omitted.
	if got := res.UnblocksMap["OPEN-BLOCKER"]; len(got) != 0 {
		t.Fatalf("UnblocksMap[OPEN-BLOCKER] = %v, want empty (deferred successor must stay withheld)", got)
	}
	if _, exists := res.UnblocksMap["CLOSED-BLOCKER"]; exists {
		t.Fatalf("closed blocker must not appear in UnblocksMap: %v", res.UnblocksMap)
	}
}

func TestPass39TriageUnionedNotReadyLabelsAndEphemeralCrossRepoExclusion(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID: "api-1", Title: "API draft blocker", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1,
			SourceRepo: "api", Labels: []string{"draft"}, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "api-2", Title: "API wip blocker", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1,
			SourceRepo: "api", Labels: []string{"wip"}, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "api-eph", Title: "API ephemeral scratch", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 0,
			SourceRepo: "api", Ephemeral: true, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "web-1", Title: "Web consumer", Status: model.StatusOpen, IssueType: model.TypeTask, Priority: 1,
			SourceRepo: "web", CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{
				{IssueID: "web-1", DependsOnID: "api-1", Type: model.DepBlocks},
				{IssueID: "web-1", DependsOnID: "api-2", Type: model.DepBlocks},
				{IssueID: "web-1", DependsOnID: "api-eph", Type: model.DepBlocks},
			},
		},
	}

	// Pre-configure Readiness with "draft", and pass opts.NotReadyLabels = ["wip"]:
	// A39-P2-6 requires UNIONING both sets without clobbering "draft"!
	an := NewAnalyzer(issues)
	an.SetNow(now)
	stats := an.Analyze()
	res := ComputeTriageFromAnalyzer(an, &stats, issues, TriageOptions{
		WaitForPhase2:  true,
		Readiness:      model.NewReadinessIndex(issues).WithNotReadyLabels([]string{"draft"}),
		NotReadyLabels: []string{"wip"},
	}, now)
	if res.ProjectHealth.CrossRepoFlow == nil {
		t.Fatalf("expected CrossRepoFlow in ProjectHealth, got %+v", res.ProjectHealth)
	}
	flow := res.ProjectHealth.CrossRepoFlow
	byID := make(map[string]RepoHandoffBlocker, len(flow.TopHandoffBlockers))
	for _, b := range flow.TopHandoffBlockers {
		byID[b.IssueID] = b
	}
	if _, leaked := byID["api-eph"]; leaked {
		t.Fatalf("A39-P2-9 Ephemeral api-eph leaked into CrossRepoFlow.TopHandoffBlockers: %+v", flow.TopHandoffBlockers)
	}
	if b1, ok := byID["api-1"]; !ok || !b1.NotReady || b1.Claimable {
		t.Fatalf("A39-P2-6 api-1 (readiness 'draft') must stay NotReady=true Claimable=false: %+v", b1)
	}
	if b2, ok := byID["api-2"]; !ok || !b2.NotReady || b2.Claimable {
		t.Fatalf("A39-P2-6 api-2 (opts 'wip') must be unioned as NotReady=true Claimable=false: %+v", b2)
	}
}

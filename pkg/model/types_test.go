package model

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestReadinessResolvedIDs(t *testing.T) {
	var absent *ReadinessIndex
	if len(absent.ResolvedIDs()) != 0 {
		t.Fatal("nil readiness returned resolved IDs")
	}
	index := NewReadinessIndex([]Issue{
		{ID: "z-closed", Status: StatusClosed},
		{ID: "a-deleted", Status: StatusTombstone},
		{ID: "custom", Status: "qa-review"},
		{ID: "open", Status: StatusOpen},
	})
	want := []string{"a-deleted", "z-closed"}
	got := index.ResolvedIDs()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolved IDs = %v, want %v", got, want)
	}
	got[0] = "changed"
	if !reflect.DeepEqual(index.ResolvedIDs(), want) {
		t.Fatal("caller changed readiness data through result")
	}
}

func TestIssueActionsPreserveLiteralArguments(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("literal POSIX shell test requires sh")
	}
	dir := filepath.Join(t.TempDir(), "tracker ' with $ spaces")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	recorder := filepath.Join(dir, "record argv.sh")
	if err := os.WriteFile(recorder, []byte("#!/bin/sh\nprintf '%s\\000' \"$PWD\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	issue := Issue{ID: "display-prefix-original", Origin: &IssueOrigin{
		LocalID: "id'$(touch MUST_NOT_EXIST);`false`", WorkingDirectory: dir,
		TrackerDirectory: filepath.Join(dir, ".beads"), Database: filepath.Join(dir, ".beads", "custom ' db"),
		Tracker: "br", Executable: recorder, SupportsClaim: true,
	}}
	actions := issue.Actions(true)
	labelCommand, reason := issue.MutationAction(MutationAddLabel, nil, "--force'$(touch MUST_NOT_EXIST);`false`")
	if reason != "" {
		t.Fatal(reason)
	}
	for name, command := range map[string]*IssueCommand{"show": actions.Show, "claim": actions.Claim, "label": labelCommand} {
		t.Run(name, func(t *testing.T) {
			if command == nil {
				t.Fatal("missing verified command")
			}
			if command.WorkingDirectory != dir {
				t.Fatal("typed command lost its working directory")
			}
			cmd := exec.Command(sh, "-c", command.Shell)
			cmd.Dir = t.TempDir()
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("literal recorder: %v: %s", err, out)
			}
			got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
			want := append([]string{dir}, command.Argv[5:]...)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("shell argv differs: got%q want%q; command=%s", got, want, command.Shell)
			}
			if got[len(got)-1] != issue.Origin.LocalID {
				t.Fatal("display namespace was used as the mutation ID")
			}
		})
	}
	if _, err := os.Stat(filepath.Join(dir, "MUST_NOT_EXIST")); !os.IsNotExist(err) {
		t.Fatalf("shell substitution executed: %v", err)
	}
	cloned := issue.Clone()
	cloned.Origin.LocalID = "changed"
	if issue.Origin.LocalID == "changed" {
		t.Fatal("clone shares mutable origin")
	}
	for _, mutate := range []func(*Issue){
		func(i *Issue) { i.Origin = nil },
		func(i *Issue) { i.Origin.SupportsClaim = false },
		func(i *Issue) { i.Origin.ReadOnlyReason = "partial source" },
	} {
		copy := issue.Clone()
		mutate(&copy)
		if copy.Actions(true).Claim != nil {
			t.Fatal("unverified or read-only origin emitted a mutation")
		}
	}
	if issue.Actions(false).Claim != nil {
		t.Fatal("unready issue emitted a mutation")
	}
}

func TestMutationActionRequiresSameLiveTracker(t *testing.T) {
	// Synthetic origin tests the pure argv builder; live tracker and loader
	// behavior are exercised separately in tests/e2e.
	issue := Issue{ID: "api-display-a", Origin: &IssueOrigin{LocalID: "a", Tracker: "br", Executable: "/tools/br",
		WorkingDirectory: "/repo", TrackerDirectory: "/repo/.beads", Database: "/repo/.beads/custom.db"}}
	peer := issue.Clone()
	peer.ID, peer.Origin.LocalID = "api-display-b", "b"
	for _, kind := range []MutationKind{MutationAddDependency, MutationRelate, MutationRemoveDependency} {
		cmd, reason := issue.MutationAction(kind, &peer, "")
		if cmd == nil || reason != "" {
			t.Fatalf("same live tracker %s: %v %s", kind, cmd, reason)
		}
		if got := cmd.Argv[len(cmd.Argv)-3:]; !reflect.DeepEqual(got, []string{"--", "a", "b"}) {
			t.Fatalf("display IDs leaked into %s: %q", kind, got)
		}
		if strings.Contains(cmd.Shell, "--no-auto-flush") {
			t.Fatal("mutation disabled tracker export")
		}
	}
	for name, mutate := range map[string]func(*Issue){
		"absent":     func(p *Issue) { p.Origin = nil },
		"database":   func(p *Issue) { p.Origin.Database = "/elsewhere/beads.db" },
		"directory":  func(p *Issue) { p.Origin.WorkingDirectory = "/elsewhere" },
		"tracker":    func(p *Issue) { p.Origin.Tracker = "bd" },
		"executable": func(p *Issue) { p.Origin.Executable = "/tools/other-br" },
		"partial":    func(p *Issue) { p.Origin.ReadOnlyReason = "incomplete source" },
		"self":       func(p *Issue) { p.Origin.LocalID = "a" },
	} {
		t.Run(name, func(t *testing.T) {
			other := peer.Clone()
			mutate(&other)
			if cmd, reason := issue.MutationAction(MutationAddDependency, &other, ""); cmd != nil || reason == "" {
				t.Fatalf("unbound peer accepted: %v %s", cmd, reason)
			}
		})
	}
	for _, kind := range []MutationKind{MutationAddLabel, "arbitrary-command"} {
		if cmd, reason := issue.MutationAction(kind, nil, ""); cmd != nil || reason == "" {
			t.Fatalf("empty label/unknown operation accepted: %v %s", cmd, reason)
		}
	}
	issue.Origin.ReadOnlyReason = "historical source"
	if cmd, reason := issue.MutationAction(MutationAddLabel, nil, "backend"); cmd != nil || reason != "historical source" {
		t.Fatalf("read-only route accepted: %v %s", cmd, reason)
	}
}

func TestIssueOriginCannotBeImported(t *testing.T) {
	var issue Issue
	if err := json.Unmarshal([]byte(`{"id":"a","origin":{"LocalID":"other","Executable":"br","SupportsClaim":true}}`), &issue); err != nil {
		t.Fatal(err)
	}
	if issue.Origin != nil || issue.Actions(true).Claim != nil {
		t.Fatal("serialized issue manufactured a live action route")
	}
}

// A recursive oracle deliberately differs from the production topological
// propagation. It checks small arbitrary graphs and simulated completions.
func TestReadinessAgainstDependencyOracle(t *testing.T) {
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	statuses := []Status{StatusOpen, StatusInProgress, StatusClosed, StatusTombstone, StatusDeferred, StatusBlocked, StatusDraft}
	edgeTypes := []DependencyType{DepBlocks, DepParentChild, DepRelated, ""}
	random := rand.New(rand.NewSource(7042))
	for sample := 0; sample < 128; sample++ {
		issues := make([]Issue, 8)
		byID := make(map[string]Issue)
		for i := range issues {
			issue := Issue{ID: fmt.Sprintf("n%d", i), Status: statuses[random.Intn(len(statuses))], IssueType: TypeTask}
			if random.Intn(5) == 0 {
				issue.Assignee = "owner"
			}
			if random.Intn(5) == 0 {
				issue.IssueType = TypeEpic
			}
			if random.Intn(4) == 0 {
				issue.DeferUntil = &future
			}
			for edge := 0; edge < random.Intn(4); edge++ {
				issue.Dependencies = append(issue.Dependencies, &Dependency{DependsOnID: fmt.Sprintf("n%d", random.Intn(10)), Type: edgeTypes[random.Intn(len(edgeTypes))]})
			}
			issues[i], byID[issue.ID] = issue, issue
		}
		index := NewReadinessIndex(issues)
		completed := map[string]bool{"n0": true, "n2": true}
		for _, completion := range []map[string]bool{nil, completed} {
			var satisfied func(string, map[string]bool) bool
			satisfied = func(id string, ancestors map[string]bool) bool {
				if completion[id] {
					return true
				}
				issue, exists := byID[id]
				if !exists || ancestors[id] {
					return false
				}
				if issue.Status == StatusClosed || issue.Status == StatusTombstone {
					return true
				}
				path := make(map[string]bool, len(ancestors)+1)
				for id := range ancestors {
					path[id] = true
				}
				path[id] = true
				for _, dep := range issue.Dependencies {
					if completion[dep.DependsOnID] {
						continue
					}
					if dep.Type == DepBlocks || dep.Type == "" {
						blocker, exists := byID[dep.DependsOnID]
						if !exists || blocker.Status != StatusClosed && blocker.Status != StatusTombstone {
							return false
						}
					} else if dep.Type == DepParentChild && !satisfied(dep.DependsOnID, path) {
						return false
					}
				}
				return true
			}
			for _, issue := range issues {
				want := !completion[issue.ID] && (issue.Status == StatusOpen || issue.Status == StatusInProgress) &&
					(issue.DeferUntil == nil || !issue.DeferUntil.After(now)) && satisfied(issue.ID, nil)
				if got := index.ReadyAfter(issue.ID, now, completion); got != want {
					t.Fatalf("sample=%d id=%s completed=%v ready=%v want=%v graph=%+v", sample, issue.ID, completion, got, want, issues)
				}
				if completion != nil {
					continue
				}
				hasChildren := false
				for _, child := range issues {
					if child.Status == StatusClosed || child.Status == StatusTombstone {
						continue
					}
					for _, dep := range child.Dependencies {
						if dep.Type == DepParentChild && dep.DependsOnID == issue.ID {
							hasChildren = true
						}
					}
				}
				wantClaim := want && issue.Status == StatusOpen && issue.Assignee == "" && issue.IssueType != TypeEpic && !hasChildren
				if got := index.Claimable(issue.ID, now); got != wantClaim {
					t.Fatalf("sample=%d id=%s claimable=%v want=%v", sample, issue.ID, got, wantClaim)
				}
			}
		}
		// Loading the same snapshot in reverse order must not affect authority.
		for i, j := 0, len(issues)-1; i < j; i, j = i+1, j-1 {
			issues[i], issues[j] = issues[j], issues[i]
		}
		reversed := NewReadinessIndex(issues)
		for _, issue := range issues {
			if index.DependencyState(issue.ID) != reversed.DependencyState(issue.ID) {
				t.Fatalf("order changed %s state", issue.ID)
			}
		}
	}
}

func TestReadinessDeepParentsAndClockBoundary(t *testing.T) {
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	issues := []Issue{{ID: "blocker", Status: StatusOpen}, {ID: "p0", Status: StatusOpen, Dependencies: []*Dependency{{DependsOnID: "blocker", Type: DepBlocks}}}}
	for depth := 1; depth <= 10000; depth++ {
		issues = append(issues, Issue{ID: fmt.Sprintf("p%d", depth), Status: StatusOpen, Dependencies: []*Dependency{{DependsOnID: fmt.Sprintf("p%d", depth-1), Type: DepParentChild}}})
	}
	index := NewReadinessIndex(issues)
	for _, id := range []string{"p49", "p50", "p51", "p10000"} {
		if index.Ready(id, now) {
			t.Fatalf("blocked ancestor lost at %s", id)
		}
		if !index.ReadyAfter(id, now, map[string]bool{"blocker": true}) {
			t.Fatalf("completion did not unblock %s", id)
		}
	}
	issue := Issue{ID: "ready", Status: StatusOpen, IssueType: TypeTask, DeferUntil: &now}
	index = NewReadinessIndex([]Issue{issue})
	if index.Ready(issue.ID, now.Add(-time.Nanosecond)) || !index.Claimable(issue.ID, now) {
		t.Fatal("deferral boundary is not inclusive")
	}
	issue.Status = StatusClosed
	if !index.Claimable("ready", now) {
		t.Fatal("caller mutation changed owned readiness snapshot")
	}
	for _, edgeType := range []DependencyType{DepBlocks, DepParentChild} {
		index := NewReadinessIndex([]Issue{{ID: "child", Status: StatusOpen, Dependencies: []*Dependency{{DependsOnID: "missing", Type: edgeType}}}})
		if index.ReadyAfter("child", now, map[string]bool{"missing": true}) {
			t.Fatalf("simulated completion fabricated authority for missing %s reference", edgeType)
		}
	}
}

func TestReadinessOwnsMutableDecisionInputs(t *testing.T) {
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	deferred := now.Add(time.Hour)
	issues := []Issue{
		{ID: "gate", Status: StatusOpen, IssueType: TypeTask},
		{ID: "parent", Status: StatusOpen, IssueType: TypeTask, Dependencies: []*Dependency{nil, {DependsOnID: "gate", Type: DepBlocks}}},
		{ID: "child", Status: StatusOpen, IssueType: TypeTask, Dependencies: []*Dependency{{DependsOnID: "parent", Type: DepParentChild}}},
		{ID: "deferred", Status: StatusOpen, IssueType: TypeTask, DeferUntil: &deferred},
		{ID: "assigned", Status: StatusOpen, IssueType: TypeTask, Assignee: "owner"},
		{ID: "epic", Status: StatusOpen, IssueType: TypeEpic},
	}
	index := NewReadinessIndex(issues)
	verify := func() {
		t.Helper()
		for _, tc := range []struct {
			id        string
			ready     bool
			claimable bool
		}{
			{"gate", true, true}, {"parent", false, false}, {"child", false, false},
			{"deferred", false, false}, {"assigned", true, false}, {"epic", true, false},
		} {
			if index.Ready(tc.id, now) != tc.ready || index.Claimable(tc.id, now) != tc.claimable {
				t.Fatalf("readiness changed for %s: ready=%v claimable=%v", tc.id, index.Ready(tc.id, now), index.Claimable(tc.id, now))
			}
		}
		if got := index.Blockers("parent"); len(got) != 1 || got[0] != "gate" {
			t.Fatalf("parent blockers changed: %v", got)
		}
		if got := index.Blockers("child"); len(got) != 1 || got[0] != "parent" {
			t.Fatalf("inherited blockers changed: %v", got)
		}
		if !index.ReadyAfter("child", now, map[string]bool{"gate": true}) ||
			!index.HasOpenChildren("parent") || !index.Claimable("deferred", now.Add(time.Hour)) {
			t.Fatal("completion, parent, or deferral boundary changed")
		}
	}
	verify()
	// Mutate the caller's values, pointed-to timestamp, dependency objects and
	// slices. A readiness snapshot must retain every original decision.
	issues[0].Status = StatusClosed
	issues[1].Dependencies[1].DependsOnID = "missing"
	issues[1].Dependencies[1].Type = DepRelated
	issues[2].Dependencies[0] = &Dependency{DependsOnID: "missing", Type: DepBlocks}
	issues[2].Dependencies = append(issues[2].Dependencies, &Dependency{DependsOnID: "other", Type: DepParentChild})
	deferred = now.Add(-time.Hour)
	issues[4].Assignee = ""
	issues[5].IssueType = TypeTask
	verify()
}

func TestStatus_Normalize(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status Status
		want   Status
	}{
		{"open", "\tOPEN\u00a0", StatusOpen},
		{"in progress", " In_Progress ", StatusInProgress},
		{"blocked", " BLOCKED ", StatusBlocked},
		{"deferred", " Deferred ", StatusDeferred},
		{"draft", " DRAFT ", StatusDraft},
		{"pinned", " Pinned ", StatusPinned},
		{"hooked", " HOOKED ", StatusHooked},
		{"review", " Review ", StatusReview},
		{"closed", " CLOSED ", StatusClosed},
		{"tombstone", "\u202fTombStone\u3000", StatusTombstone},
		{"custom", " QA-Review ", "QA-Review"},
		{"custom internal spaces", " Awaiting  QA ", "Awaiting  QA"},
		{"custom unicode", "\u00a0Révision\u3000", "Révision"},
		{"custom built-in prefix", "TombStone Review", "TombStone Review"},
		{"empty", "", ""},
		{"blank", "\u00a0\t\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.status.Normalize(); got != tc.want {
				t.Errorf("Normalize(%q) = %q, want %q", tc.status, got, tc.want)
			}
		})
	}
}

func TestStatus_IsValid(t *testing.T) {
	tests := []struct {
		name   string
		status Status
		want   bool
	}{
		{"Open", StatusOpen, true},
		{"InProgress", StatusInProgress, true},
		{"Blocked", StatusBlocked, true},
		{"Deferred", StatusDeferred, true},
		{"Pinned", StatusPinned, true},
		{"Hooked", StatusHooked, true},
		{"Review", StatusReview, true},
		{"Closed", StatusClosed, true},
		{"Tombstone", StatusTombstone, true},
		{"Custom", "qa-review", true},
		{"HistoricalCustom", "invalid", true},
		{"Whitespace", " \t", false},
		{"Empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.status.IsValid(); got != tt.want {
				t.Errorf("Status.IsValid() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStatus_IsClosed(t *testing.T) {
	tests := []struct {
		name   string
		status Status
		want   bool
	}{
		{"Open", StatusOpen, false},
		{"InProgress", StatusInProgress, false},
		{"Blocked", StatusBlocked, false},
		{"Closed", StatusClosed, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.status.IsClosed(); got != tt.want {
				t.Errorf("Status.IsClosed() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStatus_IsOpen(t *testing.T) {
	tests := []struct {
		name   string
		status Status
		want   bool
	}{
		{"Open", StatusOpen, true},
		{"InProgress", StatusInProgress, true},
		{"Blocked", StatusBlocked, false},
		{"Closed", StatusClosed, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.status.IsOpen(); got != tt.want {
				t.Errorf("Status.IsOpen() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIssueType_IsValid(t *testing.T) {
	tests := []struct {
		name      string
		issueType IssueType
		want      bool
	}{
		{"Bug", TypeBug, true},
		{"Feature", TypeFeature, true},
		{"Task", TypeTask, true},
		{"Epic", TypeEpic, true},
		{"Chore", TypeChore, true},
		// Any non-empty type is valid (extensibility for Beads ecosystem)
		{"CustomType", "custom", true},
		// Gastown orchestration types (steveyegge/beads)
		{"GastownRole", "role", true},
		{"GastownAgent", "agent", true},
		{"GastownMolecule", "molecule", true},
		// Only empty is invalid
		{"Empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.issueType.IsValid(); got != tt.want {
				t.Errorf("IssueType.IsValid() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIssueType_IsKnownType(t *testing.T) {
	tests := []struct {
		name      string
		issueType IssueType
		want      bool
	}{
		{"Bug", TypeBug, true},
		{"Feature", TypeFeature, true},
		{"Task", TypeTask, true},
		{"Epic", TypeEpic, true},
		{"Chore", TypeChore, true},
		{"Custom", "custom", false},
		{"GastownRole", "role", false},
		{"Empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.issueType.IsKnownType(); got != tt.want {
				t.Errorf("IssueType.IsKnownType() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDependencyType_IsValid(t *testing.T) {
	tests := []struct {
		name    string
		depType DependencyType
		want    bool
	}{
		{"Blocks", DepBlocks, true},
		{"Related", DepRelated, true},
		{"ParentChild", DepParentChild, true},
		{"DiscoveredFrom", DepDiscoveredFrom, true},
		{"ConditionalBlocks", DepConditionalBlocks, true},
		{"WaitsFor", DepWaitsFor, true},
		{"RelatesTo", "relates-to", true},
		{"Custom", "causes", true},
		{"Whitespace", " \t", false},
		{"Empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.depType.IsValid(); got != tt.want {
				t.Errorf("DependencyType.IsValid() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDependencyType_IsBlocking(t *testing.T) {
	tests := []struct {
		name    string
		depType DependencyType
		want    bool
	}{
		{"Blocks", DepBlocks, true},
		{"ConditionalBlocks", DepConditionalBlocks, true},
		{"WaitsFor", DepWaitsFor, true},
		{"Related", DepRelated, false},
		{"RelatesTo", "relates-to", false},
		{"Custom", "team-reference", false},
		{"ParentChild", DepParentChild, false},
		{"Legacy (Empty)", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.depType.IsBlocking(); got != tt.want {
				t.Errorf("DependencyType.IsBlocking() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIssue_Struct(t *testing.T) {
	// This test verifies that we can construct an Issue with valid data
	now := time.Now()
	issue := &Issue{
		ID:          "TEST-123",
		Title:       "Test Issue",
		Description: "This is a test issue",
		Status:      StatusOpen,
		Priority:    1, // lower is higher priority
		IssueType:   TypeTask,
		CreatedAt:   now,
		UpdatedAt:   now,
		Labels:      []string{"test", "unit"},
	}

	if issue.ID != "TEST-123" {
		t.Errorf("Issue ID mismatch: got %s, want TEST-123", issue.ID)
	}
	if !issue.Status.IsValid() {
		t.Errorf("Issue Status should be valid")
	}
	if !issue.IssueType.IsValid() {
		t.Errorf("Issue Type should be valid")
	}

	// UpdatedAt should never be before CreatedAt in valid data
	if issue.UpdatedAt.Before(issue.CreatedAt) {
		t.Errorf("UpdatedAt should be >= CreatedAt")
	}
}

func TestDependency_Struct(t *testing.T) {
	now := time.Now()
	dep := &Dependency{
		IssueID:     "A",
		DependsOnID: "B",
		Type:        DepBlocks,
		CreatedAt:   now,
		CreatedBy:   "user",
	}

	if dep.IssueID != "A" {
		t.Errorf("IssueID mismatch")
	}
	if !dep.Type.IsValid() {
		t.Errorf("Dependency type should be valid")
	}
	if !dep.Type.IsBlocking() {
		t.Errorf("DepBlocks should be blocking")
	}
}

func TestDependency_UnmarshalJSON_TargetAliases(t *testing.T) {
	tests := []struct {
		name string
		json string
		want string
	}{
		{
			name: "canonical depends_on_id",
			json: `{"issue_id":"A","depends_on_id":"B","type":"blocks"}`,
			want: "B",
		},
		{
			name: "legacy depends_on",
			json: `{"issue_id":"A","depends_on":"C","type":"blocks"}`,
			want: "C",
		},
		{
			name: "legacy target_id",
			json: `{"issue_id":"A","target_id":"D","type":"blocks"}`,
			want: "D",
		},
		{
			name: "canonical wins over aliases",
			json: `{"issue_id":"A","depends_on_id":"B","depends_on":"C","target_id":"D","type":"blocks"}`,
			want: "B",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var dep Dependency
			if err := json.Unmarshal([]byte(tt.json), &dep); err != nil {
				t.Fatalf("UnmarshalJSON: %v", err)
			}
			if dep.DependsOnID != tt.want {
				t.Fatalf("DependsOnID = %q, want %q", dep.DependsOnID, tt.want)
			}
			if dep.Type != DepBlocks {
				t.Fatalf("Type = %q, want %q", dep.Type, DepBlocks)
			}
		})
	}
}

// unmarshalDependencyStd is the exact pre-optimization implementation. Keep it
// in the test as an executable specification: Dependency.UnmarshalJSON may use
// a faster valid-input decoder, but its values, error behavior, and receiver
// atomicity must remain indistinguishable from encoding/json.
func unmarshalDependencyStd(data []byte, d *Dependency) error {
	type rawDependency struct {
		IssueID     string         `json:"issue_id"`
		DependsOnID string         `json:"depends_on_id"`
		DependsOn   string         `json:"depends_on"`
		TargetID    string         `json:"target_id"`
		Type        DependencyType `json:"type"`
		CreatedAt   time.Time      `json:"created_at"`
		CreatedBy   string         `json:"created_by"`
	}
	var raw rawDependency
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	d.IssueID = raw.IssueID
	d.DependsOnID = raw.DependsOnID
	if d.DependsOnID == "" {
		d.DependsOnID = raw.DependsOn
	}
	if d.DependsOnID == "" {
		d.DependsOnID = raw.TargetID
	}
	d.Type = raw.Type
	d.CreatedAt = raw.CreatedAt
	d.CreatedBy = raw.CreatedBy
	return nil
}

func TestDependency_UnmarshalJSON_MatchesStandardLibrary(t *testing.T) {
	invalidUTF8 := append(
		[]byte(`{"issue_id":"`),
		append([]byte{0xff}, []byte(`","depends_on_id":"B"}`)...)...,
	)
	cases := []struct {
		name string
		data []byte
	}{
		{name: "canonical full", data: []byte(`{"issue_id":"A","depends_on_id":"B","type":"blocks","created_at":"2026-08-24T12:34:56.123456789-04:00","created_by":"agent"}`)},
		{name: "legacy depends_on", data: []byte(`{"issue_id":"A","depends_on":"C","type":"related"}`)},
		{name: "legacy target_id", data: []byte(`{"issue_id":"A","target_id":"D","type":"parent-child"}`)},
		{name: "canonical wins aliases", data: []byte(`{"depends_on_id":"B","depends_on":"C","target_id":"D"}`)},
		{name: "empty canonical falls through", data: []byte(`{"depends_on_id":"","depends_on":"C","target_id":"D"}`)},
		{name: "empty canonical and legacy fall through", data: []byte(`{"depends_on_id":"","depends_on":"","target_id":"D"}`)},
		{name: "duplicate canonical last wins", data: []byte(`{"depends_on_id":"first","depends_on_id":"last"}`)},
		{name: "case folded duplicate last wins", data: []byte(`{"depends_on_id":"exact","DEPENDS_ON_ID":"folded"}`)},
		{name: "case folded then exact last wins", data: []byte(`{"DEPENDS_ON_ID":"folded","depends_on_id":"exact"}`)},
		{name: "escaped key", data: []byte(`{"\u0069ssue_id":"escaped","depends_on_id":"B"}`)},
		{name: "unknown fields", data: []byte(`{"issue_id":"A","depends_on_id":"B","unknown":{"nested":[1,true,null]},"other":"ignored"}`)},
		{name: "missing fields", data: []byte(`{}`)},
		{name: "explicit null fields", data: []byte(`{"issue_id":null,"depends_on_id":null,"type":null,"created_at":null}`)},
		{name: "top level null", data: []byte(`null`)},
		{name: "surrogate replacement", data: []byte(`{"issue_id":"\ud800","depends_on_id":"B"}`)},
		{name: "unicode", data: []byte(`{"issue_id":"café-東京","depends_on_id":"β"}`)},
		{name: "surrounding whitespace", data: []byte(" \n\t{\"issue_id\":\"A\",\"depends_on_id\":\"B\"}\r\n")},
		{name: "wrong issue id type", data: []byte(`{"issue_id":7,"depends_on_id":"B"}`)},
		{name: "wrong dependency type", data: []byte(`{"depends_on_id":{"id":"B"}}`)},
		{name: "wrong alias type", data: []byte(`{"depends_on":false}`)},
		{name: "invalid timestamp", data: []byte(`{"created_at":"not-a-time"}`)},
		{name: "numeric timestamp", data: []byte(`{"created_at":123}`)},
		{name: "duplicate later type error", data: []byte(`{"issue_id":"A","issue_id":9}`)},
		{name: "top level array", data: []byte(`[]`)},
		{name: "top level string", data: []byte(`"dependency"`)},
		{name: "malformed object", data: []byte(`{"issue_id":"A"`)},
		{name: "malformed unknown field", data: []byte(`{"unknown":{"nested":]}`)},
		{name: "trailing junk", data: []byte(`{"issue_id":"A"} trailing`)},
		{name: "invalid utf8", data: invalidUTF8},
	}

	seed := Dependency{
		IssueID:     "seed-issue",
		DependsOnID: "seed-target",
		Type:        DepDiscoveredFrom,
		CreatedAt:   time.Date(2001, time.February, 3, 4, 5, 6, 7, time.UTC),
		CreatedBy:   "seed-author",
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := seed
			want := seed
			gotErr := got.UnmarshalJSON(tc.data)
			wantErr := unmarshalDependencyStd(tc.data, &want)

			if !reflect.DeepEqual(got, want) {
				t.Fatalf("receiver mismatch:\n candidate=%#v\n stdlib=%#v", got, want)
			}
			if (gotErr == nil) != (wantErr == nil) {
				t.Fatalf("error presence mismatch: candidate=%v stdlib=%v", gotErr, wantErr)
			}
			if gotErr != nil && (reflect.TypeOf(gotErr) != reflect.TypeOf(wantErr) || gotErr.Error() != wantErr.Error()) {
				t.Fatalf("error mismatch:\n candidate=(%T) %q\n stdlib=(%T) %q", gotErr, gotErr.Error(), wantErr, wantErr.Error())
			}
		})
	}
}

func TestComment_Struct(t *testing.T) {
	now := time.Now()
	comment := &Comment{
		ID:        "1",
		IssueID:   "A",
		Author:    "user",
		Text:      "hello",
		CreatedAt: now,
	}

	if comment.IssueID != "A" {
		t.Errorf("IssueID mismatch")
	}
	if comment.Text != "hello" {
		t.Errorf("Text mismatch")
	}
}

// Regression test for issue #145: beads v1.0+ writes Comment.ID as a
// UUIDv7 string. Earlier versions wrote it as an integer; both shapes
// must round-trip through json.Unmarshal so existing JSONL files keep
// loading after the schema change.
func TestComment_UnmarshalJSON_AcceptsStringAndNumberIDs(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		wantID string
	}{
		{
			name:   "uuidv7 string id (beads v1.0+)",
			raw:    `{"id":"019d9b8d-e35f-7ce4-9714-d304b1eb90b0","issue_id":"X","author":"a","text":"t","created_at":"2026-04-17T13:07:41Z"}`,
			wantID: "019d9b8d-e35f-7ce4-9714-d304b1eb90b0",
		},
		{
			name:   "integer id (legacy beads)",
			raw:    `{"id":42,"issue_id":"X","author":"a","text":"t","created_at":"2026-04-17T13:07:41Z"}`,
			wantID: "42",
		},
		{
			name:   "missing id",
			raw:    `{"issue_id":"X","author":"a","text":"t","created_at":"2026-04-17T13:07:41Z"}`,
			wantID: "",
		},
		{
			name:   "null id",
			raw:    `{"id":null,"issue_id":"X","author":"a","text":"t","created_at":"2026-04-17T13:07:41Z"}`,
			wantID: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var c Comment
			if err := json.Unmarshal([]byte(tc.raw), &c); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if c.ID != tc.wantID {
				t.Fatalf("ID: want %q, got %q", tc.wantID, c.ID)
			}
			if c.IssueID != "X" || c.Author != "a" || c.Text != "t" {
				t.Fatalf("non-ID fields not populated: %+v", c)
			}
		})
	}
}

func TestIssue_Validate(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name    string
		issue   Issue
		wantErr bool
	}{
		{
			name: "Valid",
			issue: Issue{
				ID:        "TEST-1",
				Title:     "Valid Issue",
				Status:    StatusOpen,
				IssueType: TypeBug,
				CreatedAt: now,
				UpdatedAt: now,
			},
			wantErr: false,
		},
		{
			name: "Empty ID",
			issue: Issue{
				ID:        "",
				Title:     "Valid Issue",
				Status:    StatusOpen,
				IssueType: TypeBug,
			},
			wantErr: true,
		},
		{
			name: "Empty Title",
			issue: Issue{
				ID:        "TEST-1",
				Title:     "",
				Status:    StatusOpen,
				IssueType: TypeBug,
			},
			wantErr: true,
		},
		{
			name: "Empty Status",
			issue: Issue{
				ID:        "TEST-1",
				Title:     "Valid Issue",
				Status:    "",
				IssueType: TypeBug,
			},
			wantErr: true,
		},
		{
			name: "Empty Type",
			issue: Issue{
				ID:        "TEST-1",
				Title:     "Valid Issue",
				Status:    StatusOpen,
				IssueType: "", // Only empty type is invalid
			},
			wantErr: true,
		},
		{
			name: "Custom Type Allowed",
			issue: Issue{
				ID:        "TEST-1",
				Title:     "Valid Issue",
				Status:    StatusOpen,
				IssueType: "gastown-role", // Non-standard types are now valid
			},
			wantErr: false,
		},
		{
			name: "UpdatedAt Before CreatedAt",
			issue: Issue{
				ID:        "TEST-1",
				Title:     "Valid Issue",
				Status:    StatusOpen,
				IssueType: TypeBug,
				CreatedAt: now,
				UpdatedAt: now.Add(-1 * time.Hour),
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.issue.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Issue.Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestForecast_Validate(t *testing.T) {
	now := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		forecast Forecast
		wantErr  bool
	}{
		{
			name: "Valid",
			forecast: Forecast{
				BeadID:     "bv-123",
				ETADate:    now.Add(24 * time.Hour),
				Confidence: 0.7,
			},
			wantErr: false,
		},
		{
			name: "Empty BeadID",
			forecast: Forecast{
				BeadID:     "",
				ETADate:    now.Add(24 * time.Hour),
				Confidence: 0.7,
			},
			wantErr: true,
		},
		{
			name: "Zero ETADate",
			forecast: Forecast{
				BeadID:     "bv-123",
				ETADate:    time.Time{},
				Confidence: 0.7,
			},
			wantErr: true,
		},
		{
			name: "Confidence Out Of Range",
			forecast: Forecast{
				BeadID:     "bv-123",
				ETADate:    now.Add(24 * time.Hour),
				Confidence: 1.5,
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.forecast.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Forecast.Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestForecast_JSON(t *testing.T) {
	eta := time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC)
	created := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)

	f := Forecast{
		BeadID:     "bv-123",
		ETADate:    eta,
		Confidence: 0.42,
		Factors:    []string{"label=backend"},
		CreatedAt:  created,
	}

	data, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}

	var roundTrip Forecast
	if err := json.Unmarshal(data, &roundTrip); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}

	if roundTrip.BeadID != f.BeadID {
		t.Errorf("BeadID mismatch: got %q, want %q", roundTrip.BeadID, f.BeadID)
	}
	if !roundTrip.ETADate.Equal(f.ETADate) {
		t.Errorf("ETADate mismatch: got %v, want %v", roundTrip.ETADate, f.ETADate)
	}
	if roundTrip.Confidence != f.Confidence {
		t.Errorf("Confidence mismatch: got %v, want %v", roundTrip.Confidence, f.Confidence)
	}
	if len(roundTrip.Factors) != 1 || roundTrip.Factors[0] != "label=backend" {
		t.Errorf("Factors mismatch: got %#v", roundTrip.Factors)
	}
	if !roundTrip.CreatedAt.Equal(f.CreatedAt) {
		t.Errorf("CreatedAt mismatch: got %v, want %v", roundTrip.CreatedAt, f.CreatedAt)
	}

	empty := Forecast{
		BeadID:     "bv-123",
		ETADate:    eta,
		Confidence: 0.42,
	}
	emptyJSON, err := json.Marshal(empty)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	if strings.Contains(string(emptyJSON), "factors") {
		t.Errorf("Expected factors to be omitted when empty: %s", emptyJSON)
	}
	// Note: time.Time with omitempty doesn't omit zero values in Go's JSON encoder.
	// This is a Go limitation - struct types are never considered "empty" for omitempty.
}

func TestBurndownPoint_Validate(t *testing.T) {
	d := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		point   BurndownPoint
		wantErr bool
	}{
		{
			name: "Valid",
			point: BurndownPoint{
				Date:      d,
				Remaining: 10,
				Completed: 5,
			},
			wantErr: false,
		},
		{
			name: "Zero Date",
			point: BurndownPoint{
				Date:      time.Time{},
				Remaining: 10,
				Completed: 5,
			},
			wantErr: true,
		},
		{
			name: "Negative Remaining",
			point: BurndownPoint{
				Date:      d,
				Remaining: -1,
				Completed: 0,
			},
			wantErr: true,
		},
		{
			name: "Negative Completed",
			point: BurndownPoint{
				Date:      d,
				Remaining: 0,
				Completed: -1,
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.point.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("BurndownPoint.Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestBurndownPoint_JSON(t *testing.T) {
	p := BurndownPoint{
		Date:      time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC),
		Remaining: 10,
		Completed: 5,
	}

	data, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}

	var roundTrip BurndownPoint
	if err := json.Unmarshal(data, &roundTrip); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}

	if !roundTrip.Date.Equal(p.Date) || roundTrip.Remaining != p.Remaining || roundTrip.Completed != p.Completed {
		t.Errorf("Round-trip mismatch: got %#v, want %#v", roundTrip, p)
	}
}

// Additional Sprint/Forecast type tests (bv-nnsc)

func TestSprint_Struct(t *testing.T) {
	now := time.Now()
	later := now.AddDate(0, 0, 14)

	sprint := Sprint{
		ID:             "sprint-1",
		Name:           "Test Sprint",
		StartDate:      now,
		EndDate:        later,
		BeadIDs:        []string{"bv-1", "bv-2", "bv-3"},
		VelocityTarget: 25.5,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	if sprint.ID != "sprint-1" {
		t.Errorf("Sprint ID mismatch: got %s", sprint.ID)
	}
	if len(sprint.BeadIDs) != 3 {
		t.Errorf("BeadIDs length mismatch: got %d, want 3", len(sprint.BeadIDs))
	}
	if sprint.VelocityTarget != 25.5 {
		t.Errorf("VelocityTarget mismatch: got %f", sprint.VelocityTarget)
	}
}

func TestForecast_Struct(t *testing.T) {
	now := time.Now()
	eta := now.AddDate(0, 0, 5)

	forecast := Forecast{
		BeadID:     "bv-123",
		ETADate:    eta,
		Confidence: 0.75,
		Factors:    []string{"estimate: explicit (120m)", "type: task×1.0"},
		CreatedAt:  now,
	}

	if forecast.BeadID != "bv-123" {
		t.Errorf("BeadID mismatch: got %s", forecast.BeadID)
	}
	if forecast.Confidence != 0.75 {
		t.Errorf("Confidence mismatch: got %f", forecast.Confidence)
	}
	if len(forecast.Factors) != 2 {
		t.Errorf("Factors length mismatch: got %d, want 2", len(forecast.Factors))
	}
	if !forecast.ETADate.Equal(eta) {
		t.Errorf("ETADate mismatch: got %v, want %v", forecast.ETADate, eta)
	}
}

func TestBurndownPoint_Struct(t *testing.T) {
	now := time.Now()

	point := BurndownPoint{
		Date:      now,
		Remaining: 15,
		Completed: 10,
	}

	if point.Remaining != 15 {
		t.Errorf("Remaining mismatch: got %d", point.Remaining)
	}
	if point.Completed != 10 {
		t.Errorf("Completed mismatch: got %d", point.Completed)
	}
	if !point.Date.Equal(now) {
		t.Errorf("Date mismatch")
	}
}

func TestIssue_Clone(t *testing.T) {
	now := time.Now()
	closedAt := now.Add(-1 * time.Hour)
	estimatedMinutes := 60
	externalRef := "JIRA-123"
	compactedAt := now.Add(-2 * time.Hour)
	compactedAtCommit := "abc123"

	original := Issue{
		ID:                "TEST-1",
		Title:             "Test Issue",
		Description:       "Description",
		Status:            StatusOpen,
		Priority:          1,
		IssueType:         TypeBug,
		Assignee:          "user",
		EstimatedMinutes:  &estimatedMinutes,
		CreatedAt:         now,
		UpdatedAt:         now,
		ClosedAt:          &closedAt,
		ExternalRef:       &externalRef,
		CompactedAt:       &compactedAt,
		CompactedAtCommit: &compactedAtCommit,
		Labels:            []string{"bug", "critical"},
		Dependencies: []*Dependency{
			{IssueID: "TEST-1", DependsOnID: "TEST-2", Type: DepBlocks},
		},
		Comments: []*Comment{
			{ID: "1", IssueID: "TEST-1", Author: "user", Text: "comment"},
		},
	}

	clone := original.Clone()

	// Verify basic field equality
	if clone.ID != original.ID {
		t.Errorf("ID mismatch")
	}
	if clone.Title != original.Title {
		t.Errorf("Title mismatch")
	}

	// Verify pointer fields are deep copied
	if clone.EstimatedMinutes == original.EstimatedMinutes {
		t.Errorf("EstimatedMinutes should be a new pointer")
	}
	if *clone.EstimatedMinutes != *original.EstimatedMinutes {
		t.Errorf("EstimatedMinutes value mismatch")
	}

	if clone.ClosedAt == original.ClosedAt {
		t.Errorf("ClosedAt should be a new pointer")
	}
	if !clone.ClosedAt.Equal(*original.ClosedAt) {
		t.Errorf("ClosedAt value mismatch")
	}

	// Verify slice fields are deep copied
	if &clone.Labels == &original.Labels {
		t.Errorf("Labels should be a new slice")
	}
	if len(clone.Labels) != len(original.Labels) {
		t.Errorf("Labels length mismatch")
	}

	// Verify modifying clone doesn't affect original
	*clone.EstimatedMinutes = 120
	if *original.EstimatedMinutes != 60 {
		t.Errorf("Modifying clone affected original EstimatedMinutes")
	}

	clone.Labels[0] = "modified"
	if original.Labels[0] != "bug" {
		t.Errorf("Modifying clone affected original Labels")
	}

	// Verify Dependencies are deep copied
	if len(clone.Dependencies) != 1 {
		t.Errorf("Dependencies length mismatch")
	}
	if clone.Dependencies[0] == original.Dependencies[0] {
		t.Errorf("Dependencies[0] should be a new pointer")
	}

	// Verify Comments are deep copied
	if len(clone.Comments) != 1 {
		t.Errorf("Comments length mismatch")
	}
	if clone.Comments[0] == original.Comments[0] {
		t.Errorf("Comments[0] should be a new pointer")
	}
}

func TestIssue_Clone_NilFields(t *testing.T) {
	original := Issue{
		ID:        "TEST-1",
		Title:     "Test",
		Status:    StatusOpen,
		IssueType: TypeTask,
	}

	clone := original.Clone()

	if clone.EstimatedMinutes != nil {
		t.Errorf("EstimatedMinutes should be nil")
	}
	if clone.ClosedAt != nil {
		t.Errorf("ClosedAt should be nil")
	}
	if clone.Labels != nil {
		t.Errorf("Labels should be nil")
	}
	if clone.Dependencies != nil {
		t.Errorf("Dependencies should be nil")
	}
	if clone.Comments != nil {
		t.Errorf("Comments should be nil")
	}
}

func TestCloneIssues_DeepCopyParityAndSliceIsolation(t *testing.T) {
	if CloneIssues(nil) != nil {
		t.Fatal("CloneIssues(nil) must return nil")
	}
	empty := CloneIssues([]Issue{})
	if empty == nil || len(empty) != 0 {
		t.Fatalf("CloneIssues([]Issue{}) must return non-nil empty slice, got %#v", empty)
	}

	now := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	est1, est2 := 45, 90
	ext1, commit1 := "ext-1", "deadbeef"
	due := now.Add(24 * time.Hour)
	deferAt := now.Add(2 * time.Hour)
	closedAt := now.Add(-time.Hour)
	compactedAt := now.Add(-30 * time.Minute)

	issues := []Issue{
		{
			ID:                "i-1",
			Title:             "Full issue",
			Status:            StatusOpen,
			IssueType:         TypeTask,
			EstimatedMinutes:  &est1,
			ClosedAt:          &closedAt,
			DueDate:           &due,
			DeferUntil:        &deferAt,
			ExternalRef:       &ext1,
			CompactedAt:       &compactedAt,
			CompactedAtCommit: &commit1,
			Labels:            []string{"alpha", "beta"},
			Dependencies: []*Dependency{
				nil,
				{IssueID: "i-1", DependsOnID: "i-2", Type: DepBlocks, CreatedAt: now},
			},
			Comments: []*Comment{
				nil,
				{ID: "c-1", IssueID: "i-1", Author: "bot", Text: "hello", CreatedAt: now},
			},
			Origin: &IssueOrigin{
				LocalID:          "i-1",
				WorkingDirectory: "/repo",
				TrackerDirectory: "/repo/.beads",
				Database:         "/repo/.beads/beads.db",
				Tracker:          "br",
				Executable:       "/usr/bin/br",
				SupportsClaim:    true,
			},
		},
		{
			ID:               "i-2",
			Title:            "Empty non-nil slices",
			Status:           StatusOpen,
			IssueType:        TypeBug,
			EstimatedMinutes: &est2,
			Labels:           []string{},
			Dependencies:     []*Dependency{},
			Comments:         []*Comment{},
		},
		{
			ID:        "i-3",
			Title:     "Nil slices",
			Status:    StatusClosed,
			IssueType: TypeChore,
		},
	}

	clones := CloneIssues(issues)
	if len(clones) != len(issues) {
		t.Fatalf("len(clones) = %d, want %d", len(clones), len(issues))
	}
	for i := range issues {
		want := issues[i].Clone()
		if !reflect.DeepEqual(clones[i], want) {
			t.Fatalf("clones[%d] != issues[%d].Clone()\ngot:  %#v\nwant: %#v", i, i, clones[i], want)
		}
	}
	if clones[1].Labels == nil || clones[1].Dependencies == nil || clones[1].Comments == nil {
		t.Fatal("CloneIssues lost empty non-nil slice distinction")
	}
	if clones[2].Labels != nil || clones[2].Dependencies != nil || clones[2].Comments != nil {
		t.Fatal("CloneIssues turned nil slices into non-nil slices")
	}

	// Appending to or mutating clones[0] must not bleed into issues[0] or clones[1].
	clones[0].Labels = append(clones[0].Labels, "gamma")
	clones[0].Dependencies[1].DependsOnID = "mutated"
	clones[0].Dependencies = append(clones[0].Dependencies, &Dependency{DependsOnID: "extra"})
	clones[0].Comments[1].Text = "mutated"
	clones[0].Origin.LocalID = "mutated"
	*clones[0].EstimatedMinutes = 999

	if issues[0].Dependencies[1].DependsOnID != "i-2" || *issues[0].EstimatedMinutes != 45 || issues[0].Origin.LocalID != "i-1" {
		t.Fatal("mutating CloneIssues result mutated source slice")
	}
	if len(clones[1].Labels) != 0 || len(clones[1].Dependencies) != 0 || *clones[1].EstimatedMinutes != 90 {
		t.Fatal("appending/mutating clones[0] bled into adjacent clones[1] slab")
	}
}

func TestReadinessAfterSingle_MatchesReadyAfterOracle(t *testing.T) {
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	statuses := []Status{StatusOpen, StatusInProgress, StatusClosed, StatusTombstone, StatusDeferred, StatusBlocked}
	edgeTypes := []DependencyType{DepBlocks, DepConditionalBlocks, DepWaitsFor, DepParentChild, DepRelated, ""}
	rng := rand.New(rand.NewSource(99173))

	for trial := 0; trial < 128; trial++ {
		issues := make([]Issue, 10)
		for i := range issues {
			id := fmt.Sprintf("r-%d", i)
			if i == 9 && trial%3 == 0 {
				// Exercise duplicate-ID last-record-wins parity.
				id = "r-0"
			}
			iss := Issue{
				ID:        id,
				Status:    statuses[rng.Intn(len(statuses))],
				IssueType: TypeTask,
			}
			if rng.Intn(4) == 0 {
				iss.DeferUntil = &future
			}
			for e := 0; e < rng.Intn(5); e++ {
				iss.Dependencies = append(iss.Dependencies, &Dependency{
					IssueID:     id,
					DependsOnID: fmt.Sprintf("r-%d", rng.Intn(12)), // includes missing r-10, r-11
					Type:        edgeTypes[rng.Intn(len(edgeTypes))],
				})
			}
			issues[i] = iss
		}

		idx := NewReadinessIndex(issues)
		candidates := []string{"", "r-0", "r-1", "r-2", "r-5", "r-10", "missing"}
		for q := 0; q < 12; q++ {
			qid := fmt.Sprintf("r-%d", q)
			blockers := idx.Blockers(qid)
			if idx.DependencyState(qid) == DependenciesSatisfied && len(blockers) != 0 {
				t.Fatalf("trial=%d qid=%s satisfied state returned blockers=%v", trial, qid, blockers)
			}
			for k := 1; k < len(blockers); k++ {
				if blockers[k-1] >= blockers[k] {
					t.Fatalf("trial=%d qid=%s blockers not strictly sorted/unique: %v", trial, qid, blockers)
				}
			}
			for _, cand := range candidates {
				var m map[string]bool
				if cand != "" {
					m = map[string]bool{cand: true}
				}
				got := idx.ReadyAfterSingle(qid, now, cand)
				want := idx.ReadyAfter(qid, now, m)
				if got != want {
					t.Fatalf("trial=%d qid=%s cand=%q ReadyAfterSingle=%v != ReadyAfter=%v", trial, qid, cand, got, want)
				}
			}
		}
	}
}

func TestIssue_IsParkedForStalenessAt(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	future := now.Add(24 * time.Hour)
	past := now.Add(-24 * time.Hour)

	tests := []struct {
		name  string
		issue Issue
		now   time.Time
		want  bool
	}{
		{"open active", Issue{ID: "1", Status: StatusOpen}, now, false},
		{"in_progress active", Issue{ID: "2", Status: StatusInProgress}, now, false},
		{"blocked active", Issue{ID: "3", Status: StatusBlocked}, now, false},
		{"draft active", Issue{ID: "4", Status: StatusDraft}, now, false},
		{"closed", Issue{ID: "5", Status: StatusClosed}, now, true},
		{"tombstone", Issue{ID: "6", Status: StatusTombstone}, now, true},
		{"status deferred", Issue{ID: "7", Status: StatusDeferred}, now, true},
		{"status pinned", Issue{ID: "8", Status: StatusPinned}, now, true},
		{"unnormalized deferred", Issue{ID: "9", Status: " Deferred "}, now, true},
		{"pinned bool", Issue{ID: "10", Status: StatusOpen, Pinned: true}, now, true},
		{"is_template", Issue{ID: "11", Status: StatusOpen, IsTemplate: true}, now, true},
		{"ephemeral", Issue{ID: "12", Status: StatusOpen, Ephemeral: true}, now, true},
		{"future defer_until", Issue{ID: "13", Status: StatusOpen, DeferUntil: &future}, now, true},
		{"past defer_until", Issue{ID: "14", Status: StatusOpen, DeferUntil: &past}, now, false},
		{"future defer_until with zero now", Issue{ID: "15", Status: StatusOpen, DeferUntil: &future}, time.Time{}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.issue.IsParkedForStalenessAt(tt.now); got != tt.want {
				t.Fatalf("IsParkedForStalenessAt() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSprint_IsActiveAt(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	validSprint := &Sprint{
		ID:        "sp-1",
		Name:      "Wave 12 Sprint",
		StartDate: start,
		EndDate:   end,
	}
	nyLoc := time.FixedZone("EST", -5*3600)

	var nilSprint *Sprint
	if nilSprint.IsActiveAt(start) {
		t.Fatal("nil *Sprint must not be active")
	}

	tests := []struct {
		name   string
		sprint *Sprint
		now    time.Time
		want   bool
	}{
		{"zero StartDate", &Sprint{EndDate: end}, start, false},
		{"zero EndDate", &Sprint{StartDate: start}, start, false},
		{"1ns before StartDate", validSprint, start.Add(-time.Nanosecond), false},
		{"exact StartDate UTC", validSprint, start, true},
		{"exact StartDate non-UTC zone", validSprint, start.In(nyLoc), true},
		{"midpoint", validSprint, start.Add(7 * 24 * time.Hour), true},
		{"exact EndDate", validSprint, end, true},
		{"1ns after EndDate", validSprint, end.Add(time.Nanosecond), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.sprint.IsActiveAt(tc.now); got != tc.want {
				t.Fatalf("IsActiveAt(%v) = %v, want %v", tc.now, got, tc.want)
			}
		})
	}
}

func TestNewReadinessIndexFromMap_ParityOverrideAndEmpty(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

	// Nil and empty map edge cases (including extra with empty ID).
	for _, tc := range []struct {
		name   string
		issues map[string]Issue
		extra  *Issue
	}{
		{"nil_map_nil_extra", nil, nil},
		{"empty_map_nil_extra", map[string]Issue{}, nil},
		{"nil_map_empty_extra_id", nil, &Issue{ID: "", Status: StatusOpen}},
		{"empty_map_empty_extra_id", map[string]Issue{}, &Issue{ID: "", Status: StatusClosed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idx := NewReadinessIndexFromMap(tc.issues, tc.extra)
			if len(idx.ResolvedIDs()) != 0 || idx.Ready("A", now) || idx.Ready("", now) {
				t.Fatalf("expected empty readiness index for %s", tc.name)
			}
		})
	}
	// Non-empty map with empty extra.ID must ignore extra without adding "" to ResolvedIDs or Ready.
	nonEmptyWithBlankExtra := NewReadinessIndexFromMap(
		map[string]Issue{"A": {ID: "A", Status: StatusOpen}},
		&Issue{ID: "", Status: StatusClosed},
	)
	if !nonEmptyWithBlankExtra.Ready("A", now) || len(nonEmptyWithBlankExtra.ResolvedIDs()) != 0 {
		t.Fatalf("empty extra.ID polluted non-empty map index: ready(A)=%v resolved=%v",
			nonEmptyWithBlankExtra.Ready("A", now), nonEmptyWithBlankExtra.ResolvedIDs())
	}

	// Positive observable vs planted negative control for extra overriding stale map entry.
	staleMap := map[string]Issue{
		"BLOCKER": {ID: "BLOCKER", Status: StatusOpen},
		"TARGET": {
			ID:     "TARGET",
			Status: StatusOpen,
			Dependencies: []*Dependency{
				{IssueID: "TARGET", DependsOnID: "BLOCKER", Type: DepBlocks},
			},
		},
	}

	// Planted negative control: without extra override, stale map keeps TARGET unsatisfied/unready.
	negIdx := NewReadinessIndexFromMap(staleMap, nil)
	if negIdx.Ready("TARGET", now) || negIdx.DependencyState("TARGET") != DependenciesUnsatisfied {
		t.Fatalf("negative control failed: expected stale TARGET unsatisfied, got state=%q ready=%v",
			negIdx.DependencyState("TARGET"), negIdx.Ready("TARGET", now))
	}

	// Positive observable: extra with same ID overrides stale map entry (drops blocker).
	overrideUnblocked := Issue{ID: "TARGET", Status: StatusOpen}
	posIdx := NewReadinessIndexFromMap(staleMap, &overrideUnblocked)
	if !posIdx.Ready("TARGET", now) || posIdx.DependencyState("TARGET") != DependenciesSatisfied {
		t.Fatalf("positive override failed: expected TARGET satisfied/ready, got state=%q ready=%v",
			posIdx.DependencyState("TARGET"), posIdx.Ready("TARGET", now))
	}

	// Reverse override: map has TARGET unblocked, extra overrides TARGET with open blocker.
	unblockedMap := map[string]Issue{
		"BLOCKER": {ID: "BLOCKER", Status: StatusOpen},
		"TARGET":  {ID: "TARGET", Status: StatusOpen},
	}
	overrideBlocked := staleMap["TARGET"]
	revIdx := NewReadinessIndexFromMap(unblockedMap, &overrideBlocked)
	if revIdx.Ready("TARGET", now) || revIdx.DependencyState("TARGET") != DependenciesUnsatisfied {
		t.Fatalf("reverse override failed: expected TARGET unsatisfied, got state=%q ready=%v",
			revIdx.DependencyState("TARGET"), revIdx.Ready("TARGET", now))
	}

	// 128-graph randomized parity test comparing NewReadinessIndexFromMap vs NewReadinessIndex.
	rng := rand.New(rand.NewSource(20261118))
	statuses := []Status{StatusOpen, StatusInProgress, StatusBlocked, StatusClosed, StatusTombstone, StatusDeferred, StatusPinned}
	types := []IssueType{TypeTask, TypeBug, TypeFeature, TypeEpic}
	depTypes := []DependencyType{DepBlocks, DepParentChild, DepRelated}

	randomIssue := func(id string, nodePool int) Issue {
		iss := Issue{
			ID:         id,
			Status:     statuses[rng.Intn(len(statuses))],
			IssueType:  types[rng.Intn(len(types))],
			Ephemeral:  rng.Intn(6) == 0,
			Pinned:     rng.Intn(6) == 0,
			IsTemplate: rng.Intn(6) == 0,
		}
		if rng.Intn(3) == 0 {
			iss.Assignee = "agent-1"
		}
		switch rng.Intn(4) {
		case 0:
			past := now.Add(-time.Duration(rng.Intn(48)+1) * time.Hour)
			iss.DeferUntil = &past
		case 1:
			future := now.Add(time.Duration(rng.Intn(48)+1) * time.Hour)
			iss.DeferUntil = &future
		}
		depCount := rng.Intn(5)
		for d := 0; d < depCount; d++ {
			if rng.Intn(8) == 0 {
				iss.Dependencies = append(iss.Dependencies, nil)
				continue
			}
			target := fmt.Sprintf("n-%02d", rng.Intn(nodePool+3))
			iss.Dependencies = append(iss.Dependencies, &Dependency{
				IssueID:     id,
				DependsOnID: target,
				Type:        depTypes[rng.Intn(len(depTypes))],
			})
		}
		return iss
	}

	for trial := 0; trial < 128; trial++ {
		n := rng.Intn(24)
		issueMap := make(map[string]Issue, n)
		sliceIssues := make([]Issue, 0, n+1)
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("n-%02d", i)
			iss := randomIssue(id, n)
			issueMap[id] = iss
			sliceIssues = append(sliceIssues, iss)
		}

		var extra *Issue
		switch rng.Intn(3) {
		case 1: // Extra absent from map
			ex := randomIssue(fmt.Sprintf("n-%02d", n), n+1)
			extra = &ex
			sliceIssues = append(sliceIssues, ex)
		case 2: // Extra overrides existing map entry (or adds if n==0)
			targetIdx := 0
			if n > 0 {
				targetIdx = rng.Intn(n)
			}
			ex := randomIssue(fmt.Sprintf("n-%02d", targetIdx), n+1)
			extra = &ex
			sliceIssues = append(sliceIssues, ex) // NewReadinessIndex uses last-row-wins
		}

		fromMap := NewReadinessIndexFromMap(issueMap, extra)
		fromSlice := NewReadinessIndex(sliceIssues)

		if !reflect.DeepEqual(fromMap.ResolvedIDs(), fromSlice.ResolvedIDs()) {
			t.Fatalf("trial=%d ResolvedIDs mismatch: map=%v slice=%v", trial, fromMap.ResolvedIDs(), fromSlice.ResolvedIDs())
		}

		for q := 0; q <= n+2; q++ {
			qid := fmt.Sprintf("n-%02d", q)
			if fromMap.Ready(qid, now) != fromSlice.Ready(qid, now) {
				t.Fatalf("trial=%d qid=%s Ready mismatch: map=%v slice=%v", trial, qid, fromMap.Ready(qid, now), fromSlice.Ready(qid, now))
			}
			if fromMap.Claimable(qid, now) != fromSlice.Claimable(qid, now) {
				t.Fatalf("trial=%d qid=%s Claimable mismatch", trial, qid)
			}
			if fromMap.DependencyState(qid) != fromSlice.DependencyState(qid) {
				t.Fatalf("trial=%d qid=%s DependencyState mismatch: map=%q slice=%q", trial, qid, fromMap.DependencyState(qid), fromSlice.DependencyState(qid))
			}
			if !reflect.DeepEqual(fromMap.Blockers(qid), fromSlice.Blockers(qid)) {
				t.Fatalf("trial=%d qid=%s Blockers mismatch: map=%v slice=%v", trial, qid, fromMap.Blockers(qid), fromSlice.Blockers(qid))
			}
			cand := fmt.Sprintf("n-%02d", q%max(1, n+1))
			if fromMap.ReadyAfterSingle(qid, now, cand) != fromSlice.ReadyAfterSingle(qid, now, cand) {
				t.Fatalf("trial=%d qid=%s cand=%s ReadyAfterSingle mismatch", trial, qid, cand)
			}
			completed := map[string]bool{cand: true, "n-00": true}
			if fromMap.ReadyAfter(qid, now, completed) != fromSlice.ReadyAfter(qid, now, completed) {
				t.Fatalf("trial=%d qid=%s ReadyAfter mismatch", trial, qid)
			}
		}
	}
}

func TestIssue_MutationAction_SetPriority(t *testing.T) {
	liveOrigin := &IssueOrigin{
		LocalID:          "local-7",
		WorkingDirectory: "/repo",
		TrackerDirectory: "/repo/.beads",
		Database:         "/repo/.beads/beads.db",
		Tracker:          "br",
		Executable:       "/usr/bin/br",
		SupportsClaim:    true,
	}
	iss := Issue{ID: "api-local-7", Title: "Priority target", Status: StatusOpen, Priority: 2, Origin: liveOrigin}

	for _, prio := range []string{"0", "1", "2", "3", "4"} {
		cmd, reason := iss.MutationAction(MutationSetPriority, nil, prio)
		if cmd == nil || reason != "" {
			t.Fatalf("expected valid MutationSetPriority for %q, got cmd=%+v reason=%q", prio, cmd, reason)
		}
		wantFlag := "--priority=" + prio
		if !strings.Contains(cmd.Shell, wantFlag) || !strings.Contains(cmd.Shell, "local-7") || strings.Contains(cmd.Shell, "api-local-7") {
			t.Fatalf("unexpected shell command for priority %q: %q", prio, cmd.Shell)
		}
	}

	for _, bad := range []string{"", "-1", "5", "10", "high", "P1"} {
		cmd, reason := iss.MutationAction(MutationSetPriority, nil, bad)
		if cmd != nil || reason == "" {
			t.Fatalf("expected MutationSetPriority to reject %q, got cmd=%+v reason=%q", bad, cmd, reason)
		}
	}

	roOrigin := *liveOrigin
	roOrigin.ReadOnlyReason = "historical snapshot is read-only"
	roIss := Issue{ID: "api-local-7", Status: StatusOpen, Origin: &roOrigin}
	if cmd, reason := roIss.MutationAction(MutationSetPriority, nil, "1"); cmd != nil || !strings.Contains(reason, "read-only") {
		t.Fatalf("expected read-only origin rejection, got cmd=%+v reason=%q", cmd, reason)
	}

	noOriginIss := Issue{ID: "api-local-7", Status: StatusOpen}
	if cmd, reason := noOriginIss.MutationAction(MutationSetPriority, nil, "1"); cmd != nil || reason == "" {
		t.Fatalf("expected missing origin rejection, got cmd=%+v reason=%q", cmd, reason)
	}
}

func TestReadinessIndex_WithNotReadyLabels(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	issues := []Issue{
		{ID: "NR-1", Title: "Needs spec work", Status: StatusOpen, Priority: 1, Labels: []string{"Backend", "Needs-Spec"}},
		{ID: "NR-2", Title: "Draft work", Status: StatusOpen, Priority: 2, Labels: []string{"draft"}},
		{ID: "OK-1", Title: "Ready work", Status: StatusOpen, Priority: 1, Labels: []string{"backend"}},
		{
			ID:       "BLK-1",
			Title:    "Blocked on NR-1",
			Status:   StatusOpen,
			Priority: 1,
			Dependencies: []*Dependency{
				{IssueID: "BLK-1", DependsOnID: "NR-1", Type: DepBlocks},
			},
		},
	}
	issueMap := make(map[string]Issue, len(issues))
	for i := range issues {
		issueMap[issues[i].ID] = issues[i]
	}

	for _, tc := range []struct {
		name string
		base *ReadinessIndex
	}{
		{name: "from_slice", base: NewReadinessIndex(issues)},
		{name: "from_map", base: NewReadinessIndexFromMap(issueMap, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Base index has no not-ready labels configured: NR-1 and NR-2 are both Ready and Claimable.
			if !tc.base.Ready("NR-1", now) || !tc.base.Claimable("NR-1", now) || tc.base.IsNotReady("NR-1") {
				t.Fatalf("base index expected NR-1 ready+claimable, got ready=%v claimable=%v notReady=%v",
					tc.base.Ready("NR-1", now), tc.base.Claimable("NR-1", now), tc.base.IsNotReady("NR-1"))
			}

			// Shallow copy with case-insensitive/trimmed not-ready labels.
			scoped := tc.base.WithNotReadyLabels([]string{"  needs-spec ", "DRAFT"})

			// Original base must remain unmutated (concurrency safety).
			if !tc.base.Claimable("NR-1", now) || tc.base.IsNotReady("NR-1") {
				t.Fatalf("WithNotReadyLabels mutated original base ReadinessIndex")
			}

			// Not-ready issues stay Ready() (dependency topology faithful) while Claimable() becomes false.
			for _, id := range []string{"NR-1", "NR-2"} {
				if !scoped.Ready(id, now) {
					t.Fatalf("%s: expected Ready()==true under not-ready label", id)
				}
				if scoped.Claimable(id, now) {
					t.Fatalf("%s: expected Claimable()==false under not-ready label", id)
				}
				if !scoped.IsNotReady(id) {
					t.Fatalf("%s: expected IsNotReady()==true", id)
				}
			}

			// Unlabeled/other-labeled open issue stays both Ready and Claimable.
			if !scoped.Ready("OK-1", now) || !scoped.Claimable("OK-1", now) || scoped.IsNotReady("OK-1") {
				t.Fatalf("OK-1: expected ready=true claimable=true notReady=false")
			}

			// Dependency-blocked issue remains non-ready and non-claimable.
			if scoped.Ready("BLK-1", now) || scoped.Claimable("BLK-1", now) || scoped.IsNotReady("BLK-1") {
				t.Fatalf("BLK-1: expected ready=false claimable=false notReady=false")
			}

			// Clearing with empty slice restores claimability.
			cleared := scoped.WithNotReadyLabels(nil)
			if !cleared.Claimable("NR-1", now) || cleared.IsNotReady("NR-1") {
				t.Fatalf("WithNotReadyLabels(nil) failed to clear not-ready labels")
			}
		})
	}
}

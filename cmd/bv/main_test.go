package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/internal/datasource"
	"github.com/Dicklesworthstone/beads_viewer/pkg/agents"
	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/correlation"
	"github.com/Dicklesworthstone/beads_viewer/pkg/export"
	"github.com/Dicklesworthstone/beads_viewer/pkg/loader"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/Dicklesworthstone/beads_viewer/pkg/recipe"
	"github.com/Dicklesworthstone/beads_viewer/pkg/ui"
	flag "github.com/spf13/pflag"
)

func runCommandWithTimeout(t *testing.T, dir, exe string, args ...string) (string, string, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "BV_NO_BROWSER=1", "BV_TEST_MODE=1")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("command %v timed out\nstdout:\n%s\nstderr:\n%s", args, stdout.String(), stderr.String())
	}

	return stdout.String(), stderr.String(), err
}

func runCommandWithEnv(t *testing.T, dir string, extraEnv []string, exe string, args ...string) (string, string, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "BV_NO_BROWSER=1", "BV_TEST_MODE=1"), extraEnv...)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("command %v timed out\nstdout:\n%s\nstderr:\n%s", args, stdout.String(), stderr.String())
	}

	return stdout.String(), stderr.String(), err
}

// A merged side branch that touched the tracker makes the first N commits in
// topological order a different set from the first N in date order, which is
// the window the extractor reads. Every retained commit must still be ranked;
// before the fix the export failed with "timeline commit ... missing from
// source history" and shipped no history.json.
func TestHistoryExportRanksRetainedCommitsAfterMergedSideBranch(t *testing.T) {
	repo := t.TempDir()
	t.Chdir(repo)
	t.Setenv("BV_NO_CACHE", "1")
	t.Setenv("BEADS_DIR", "")
	t.Setenv("BEADS_DB", "")
	previousLimit := timeTravelCommitLimit
	timeTravelCommitLimit = 3
	t.Cleanup(func() { timeTravelCommitLimit = previousLimit })

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	git := func(hour int, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		at := start.Add(time.Duration(hour) * time.Hour).Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid", "GIT_AUTHOR_DATE="+at, "GIT_COMMITTER_DATE="+at)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	line := func(id string) string {
		return fmt.Sprintf("{\"id\":%q,\"title\":\"Issue %s\",\"status\":\"open\",\"priority\":2,\"issue_type\":\"task\",\"created_at\":%q,\"updated_at\":%q}\n", id, id, start.Format(time.RFC3339), start.Format(time.RFC3339))
	}
	record := func(hour int, message string, ids ...string) string {
		t.Helper()
		var data strings.Builder
		for _, id := range ids {
			data.WriteString(line(id))
		}
		if err := os.WriteFile(".beads/issues.jsonl", []byte(data.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		git(hour, "add", ".beads/issues.jsonl")
		git(hour, "commit", "-m", message)
		return git(hour, "rev-parse", "HEAD")
	}

	git(0, "init", "-b", "main")
	if err := os.Mkdir(".beads", 0o755); err != nil {
		t.Fatal(err)
	}
	record(0, "base", "bv-base")
	// The side branch is older than the main-line work, so date order puts it
	// after main, while topological order lists it first.
	git(0, "checkout", "-b", "side")
	record(1, "side 1", "bv-base", "bv-s1")
	record(2, "side 2", "bv-base", "bv-s1", "bv-s2")
	record(3, "side 3", "bv-base", "bv-s1", "bv-s2", "bv-s3")
	git(3, "checkout", "main")
	m1 := record(10, "main 1", "bv-base", "bv-m1")
	m2 := record(11, "main 2", "bv-base", "bv-m1", "bv-m2")
	git(20, "merge", "--no-ff", "--no-commit", "-X", "ours", "side")
	record(20, "merge side", "bv-base", "bv-m1", "bv-m2", "bv-s1", "bv-s2", "bv-s3")

	// Precondition: a bounded topological walk really does omit main-line
	// commits that the date-ordered window keeps.
	bounded := git(20, "log", "--format=%H", "--topo-order", "--follow", "-n", strconv.Itoa(timeTravelCommitLimit), "HEAD", "--", ".beads/issues.jsonl")
	if strings.Contains(bounded, m1) || strings.Contains(bounded, m2) {
		t.Fatalf("fixture no longer separates the two walks; bounded topological walk:\n%s", bounded)
	}

	issues := []model.Issue{{ID: "bv-base"}, {ID: "bv-m1"}, {ID: "bv-m2"}, {ID: "bv-s1"}, {ID: "bv-s2"}, {ID: "bv-s3"}}
	history, err := generateHistoryForExport(issues)
	if err != nil {
		t.Fatalf("history export failed after merging a side branch: %v", err)
	}
	position := map[string]int{}
	for i, commit := range history.Commits {
		position[commit.SHA] = i
	}
	for sha, id := range map[string]string{m1: "bv-m1", m2: "bv-m2"} {
		i, ok := position[sha]
		if !ok {
			t.Fatalf("retained commit %s (%s) missing from timeline: %#v", sha, id, history.Commits)
		}
		if got := history.Commits[i].BeadsAdded; !reflect.DeepEqual(got, []string{id}) {
			t.Fatalf("commit %s added %v, want [%s]", sha, got, id)
		}
	}
	if position[m1] >= position[m2] {
		t.Fatalf("timeline replays main 2 before its parent main 1: %#v", history.Commits)
	}
}

// The tracker is renamed on main while an older side branch still edits the
// old name, and that branch is merged afterwards. The extractor's date-ordered
// --follow walk reaches the rename first and keeps the side commit; a
// --follow walk in topological order lists the side branch while still on the
// new name and drops it, so ranking by a path walk failed with "timeline
// commit ... missing from source history".
func TestHistoryExportRanksRenamedTrackerSideBranch(t *testing.T) {
	repo := t.TempDir()
	t.Chdir(repo)
	t.Setenv("BV_NO_CACHE", "1")
	t.Setenv("BEADS_DIR", "")
	t.Setenv("BEADS_DB", "")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	git := func(hour int, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		at := start.Add(time.Duration(hour) * time.Hour).Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid", "GIT_AUTHOR_DATE="+at, "GIT_COMMITTER_DATE="+at)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name string, ids ...string) {
		t.Helper()
		var data strings.Builder
		for _, id := range ids {
			fmt.Fprintf(&data, "{\"id\":%q,\"title\":\"Issue %s\",\"status\":\"open\",\"priority\":2,\"issue_type\":\"task\",\"created_at\":%q,\"updated_at\":%q}\n", id, id, start.Format(time.RFC3339), start.Format(time.RFC3339))
		}
		if err := os.WriteFile(name, []byte(data.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(0, "init", "-b", "main")
	if err := os.Mkdir(".beads", 0o755); err != nil {
		t.Fatal(err)
	}
	write(".beads/beads.jsonl", "bv-a")
	git(0, "add", "-A")
	git(0, "commit", "-m", "base")
	write(".beads/beads.jsonl", "bv-a", "bv-b")
	git(1, "commit", "-am", "main old name")
	mainOld := git(1, "rev-parse", "HEAD")
	git(1, "checkout", "-b", "side")
	write(".beads/beads.jsonl", "bv-a", "bv-b", "bv-s")
	git(2, "commit", "-am", "side old name")
	side := git(2, "rev-parse", "HEAD")
	git(2, "checkout", "main")
	git(3, "mv", ".beads/beads.jsonl", ".beads/issues.jsonl")
	git(3, "commit", "-m", "rename tracker")
	write(".beads/issues.jsonl", "bv-a", "bv-b", "bv-c")
	git(4, "commit", "-am", "main new name")
	mainNew := git(4, "rev-parse", "HEAD")
	git(7, "merge", "--no-commit", "-X", "ours", "side")
	write(".beads/issues.jsonl", "bv-a", "bv-b", "bv-s", "bv-c")
	git(7, "add", "-A")
	git(7, "commit", "-m", "merge side")

	issues := []model.Issue{{ID: "bv-a"}, {ID: "bv-b"}, {ID: "bv-c"}, {ID: "bv-s"}}
	history, err := generateHistoryForExport(issues)
	if err != nil {
		t.Fatalf("history export failed after merging a side branch that edited the old tracker name: %v", err)
	}
	position := map[string]int{}
	for i, commit := range history.Commits {
		position[commit.SHA] = i
	}
	for sha, id := range map[string]string{mainOld: "bv-b", side: "bv-s", mainNew: "bv-c"} {
		i, ok := position[sha]
		if !ok {
			t.Fatalf("commit %s (adds %s) missing from timeline: %#v", sha, id, history.Commits)
		}
		if got := history.Commits[i].BeadsAdded; !reflect.DeepEqual(got, []string{id}) {
			t.Fatalf("commit %s added %v, want [%s]", sha, got, id)
		}
	}
	if position[mainOld] >= position[side] || position[mainOld] >= position[mainNew] {
		t.Fatalf("timeline replays a commit before its parent: %#v", history.Commits)
	}
}

func TestHistoryExportUsesRecordedLifecycle(t *testing.T) {
	repo := t.TempDir()
	t.Chdir(repo)
	t.Setenv("BV_NO_CACHE", "1")
	t.Setenv("BEADS_DIR", "")
	t.Setenv("BEADS_DB", "")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	git := func(hour int, args ...string) string {
		t.Helper()
		// The retained_window subtest makes 500 commits. With automatic
		// maintenance on, git 2.54 runs it mid-sequence and a later commit
		// fails with "fatal: unable to read <object>"; the fixture never needs it.
		cmd := exec.Command("git", append([]string{"-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
		cmd.Dir = repo
		// Distinct commits can share Git's one-second timestamp resolution.
		at := start.Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid", "GIT_AUTHOR_DATE="+at, "GIT_COMMITTER_DATE="+at)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(0, "init", "-b", "main")
	if err := os.Mkdir(".beads", 0o755); err != nil {
		t.Fatal(err)
	}
	var want []TimeTravelCommit
	for hour, status := range []string{"open", "closed", "closed", "open", "absent", "open"} {
		at := start.Add(time.Duration(hour) * time.Hour).Format(time.RFC3339)
		data := fmt.Sprintf("{\"id\":\"bv-a\",\"title\":\"Target revision %d\",\"status\":%q,\"priority\":2,\"issue_type\":\"task\",\"created_at\":%q,\"updated_at\":%q}\n", hour, status, start.Format(time.RFC3339), at)
		if status == "absent" {
			data = ""
		}
		data += fmt.Sprintf("{\"id\":\"bv-z\",\"title\":\"Already closed\",\"status\":\"closed\",\"priority\":2,\"issue_type\":\"task\",\"created_at\":%q,\"updated_at\":%q}\n", start.Format(time.RFC3339), start.Format(time.RFC3339))
		if err := os.WriteFile(".beads/beads.jsonl", []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		git(hour, "add", ".beads/beads.jsonl")
		message := fmt.Sprintf("record lifecycle %d", hour)
		git(hour, "commit", "-m", message)
		commit := TimeTravelCommit{SHA: git(hour, "rev-parse", "HEAD"), Date: start.Format(time.RFC3339), Message: message}
		switch hour {
		case 0:
			commit.BeadsAdded = []string{"bv-a", "bv-z"}
			commit.BeadsClosed = []string{"bv-z"}
		case 1:
			commit.BeadsClosed = []string{"bv-a"}
		case 3, 5:
			commit.BeadsAdded = []string{"bv-a"}
		case 4:
			commit.BeadsRemoved = []string{"bv-a"}
		}
		want = append(want, commit)
	}
	if err := os.Rename(".beads/beads.jsonl", ".beads/issues.jsonl"); err != nil {
		t.Fatal(err)
	}
	git(4, "add", ".beads")
	git(4, "commit", "-m", "rename issue source")
	// A correlated code-only commit is not an observed lifecycle transition.
	if err := os.WriteFile("feature.go", []byte("package fixture\nconst Ready = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(4, "add", "feature.go")
	git(4, "commit", "-m", "bv-a: follow-up code work")
	issues := []model.Issue{{ID: "bv-a", Title: "Target revision 3", Status: model.StatusOpen}, {ID: "bv-z", Title: "Already closed", Status: model.StatusClosed}}
	if err := os.WriteFile(".beads/sprints.jsonl", []byte("{\"id\":\"sprint-1\",\"name\":\"Recorded sprint\",\"start_date\":\"2026-01-01T00:00:00Z\",\"end_date\":\"2026-01-08T00:00:00Z\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for run := 0; run < 2; run++ {
		history, err := generateHistoryForExport(issues)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(history.Commits, want) {
			t.Fatalf("run %d: lifecycle timeline mismatch\n got: %#v\nwant: %#v", run, history.Commits, want)
		}
		if len(history.InitialBeads) != 0 {
			t.Fatalf("creation inside the retained window must not seed earlier visibility: %v", history.InitialBeads)
		}
		if len(history.Sprints) != 1 || history.Sprints[0].ID != "sprint-1" || !history.Sprints[0].StartDate.Equal(start) {
			t.Fatalf("timeline sprint definitions: %#v", history.Sprints)
		}
	}
	t.Run("retained_window", func(t *testing.T) {
		// Push creation outside the real 500-source-commit window. The target
		// is open at its boundary but closed now; current status is no baseline.
		for i := 0; i <= 500; i++ {
			status := "open"
			if i == 500 {
				status = "closed"
			}
			data := fmt.Sprintf("{\"id\":\"bv-a\",\"title\":\"Target %d\",\"status\":%q}\n{\"id\":\"bv-z\",\"title\":\"Closed %d\",\"status\":\"closed\"}\n", i, status, i)
			if i >= 499 {
				data += "{\"id\":\"bv-new\",\"title\":\"Created inside window\",\"status\":\"open\"}\n"
			}
			if err := os.WriteFile(".beads/issues.jsonl", []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
			git(i, "add", ".beads/issues.jsonl")
			git(i, "commit", "-m", fmt.Sprintf("retained record %d", i))
		}
		history, err := generateHistoryForExport([]model.Issue{
			{ID: "bv-a", Status: model.StatusClosed}, {ID: "bv-z", Status: model.StatusClosed},
			{ID: "bv-new", Status: model.StatusOpen}, {ID: "bv-unknown", Status: model.StatusOpen},
		})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(history)
		if err != nil {
			t.Fatal(err)
		}
		var exported struct {
			InitialBeads []string `json:"initial_beads"`
		}
		if err := json.Unmarshal(data, &exported); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(exported.InitialBeads, []string{"bv-a"}) {
			t.Fatalf("observed unresolved baseline: got %v, want only bv-a (not closed, newly created, or unknown records)", exported.InitialBeads)
		}
		if len(history.Commits) != 500 || history.Commits[0].Message != "retained record 1" || !reflect.DeepEqual(history.Commits[499].BeadsClosed, []string{"bv-a"}) {
			t.Fatalf("retained window or final closure incorrect: %#v", history)
		}
	})
}

func TestFilterByRepo_CaseInsensitiveAndFlexibleSeparators(t *testing.T) {
	issues := []model.Issue{
		{ID: "api-AUTH-1", SourceRepo: "services/api"},
		{ID: "web:UI-2", SourceRepo: "apps/web"},
		{ID: "lib_UTIL_3", SourceRepo: "libs/util"},
		{ID: "misc-4", SourceRepo: "misc"},
	}

	tests := []struct {
		filter   string
		expected int
	}{
		{"API", 1},      // case-insensitive, matches api-
		{"web", 1},      // flexible with ':' separator
		{"lib", 1},      // flexible with '_' separator
		{"missing", 0},  // no match
		{"misc-", 1},    // exact prefix
		{"services", 1}, // matches SourceRepo when ID lacks prefix
	}

	for _, tt := range tests {
		got := filterByRepo(issues, tt.filter)
		if len(got) != tt.expected {
			t.Errorf("filterByRepo(%q) = %d issues, want %d", tt.filter, len(got), tt.expected)
		}
	}
}

func TestRobotFlagsOutputJSON(t *testing.T) {
	tmpDir := t.TempDir()
	beads := `{"id":"A","title":"Root","status":"open","priority":1,"issue_type":"task"}
{"id":"B","title":"Blocked","status":"blocked","priority":2,"issue_type":"task","dependencies":[{"depends_on_id":"A","type":"blocks"}]}`

	if err := os.WriteFile(filepath.Join(tmpDir, ".beads.jsonl"), []byte(beads), 0644); err != nil {
		t.Fatalf("write beads: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, ".beads"), 0755); err != nil {
		t.Fatalf("mkdir .beads: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, ".beads", "beads.jsonl"), []byte(beads), 0644); err != nil {
		t.Fatalf("write beads dir: %v", err)
	}

	// Build a temporary bv binary using the repo module
	bin := filepath.Join(tmpDir, "bv")
	build := exec.Command("go", "build", "-C", repoRoot(t), "-o", bin, "./cmd/bv")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("failed to build bv: %v\n%s", err, out)
	}

	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = tmpDir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("command %v failed: %v\n%s", args, err, out)
		}
		return out
	}

	for _, flag := range [][]string{
		{"--robot-plan"},
		{"--robot-insights"},
		{"--robot-priority"},
		{"--robot-recipes"},
		{"--robot-capabilities"},
		{"--robot-docs", "commands"},
		{"--robot-next"},
		{"--robot-triage"},
		{"--robot-label-health"},
		{"--robot-label-flow"},
		{"--robot-label-attention"},
		{"--robot-capacity"},
	} {
		out := run(flag...)
		if !json.Valid(out) {
			t.Fatalf("%v did not return valid JSON: %s", flag, string(out))
		}
	}
}

func TestRobotCPUProfileFinalizedBeforeExit(t *testing.T) {
	tmpDir := t.TempDir()
	writeTestBeadsFixture(t, tmpDir)
	exe := buildTestBinary(t)

	t.Run("successful registry command", func(t *testing.T) {
		profilePath := filepath.Join(t.TempDir(), "cpu.pprof")
		stdout, stderr, err := runCommandWithTimeout(
			t,
			tmpDir,
			exe,
			"--cpu-profile", profilePath,
			"--robot-insights",
			"--format=json",
		)
		if err != nil {
			t.Fatalf("profiled robot command failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		if !json.Valid([]byte(stdout)) {
			t.Fatalf("profiled robot command returned invalid JSON: %s", stdout)
		}

		profileInfo, err := os.Stat(profilePath)
		if err != nil {
			t.Fatalf("stat CPU profile: %v", err)
		}
		if profileInfo.Size() == 0 {
			t.Fatal("CPU profile is empty; profiling was not finalized before process exit")
		}

		pprofCmd := exec.Command("go", "tool", "pprof", "-top", exe, profilePath)
		pprofOutput, err := pprofCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("read CPU profile with go tool pprof: %v\n%s", err, pprofOutput)
		}
		if !bytes.Contains(pprofOutput, []byte("Type: cpu")) {
			t.Fatalf("go tool pprof did not identify a CPU profile:\n%s", pprofOutput)
		}
	})

	t.Run("invalid destination fails before success output", func(t *testing.T) {
		profileDir := t.TempDir()
		stdout, stderr, err := runCommandWithTimeout(
			t,
			tmpDir,
			exe,
			"--cpu-profile", profileDir,
			"--robot-insights",
			"--format=json",
		)
		if err == nil {
			t.Fatalf("invalid CPU profile destination unexpectedly succeeded\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
		}
		if stdout != "" {
			t.Fatalf("invalid CPU profile destination emitted success output:\n%s", stdout)
		}
		if !strings.Contains(stderr, "Could not create CPU profile") {
			t.Fatalf("missing CPU profile creation error\nstderr:\n%s", stderr)
		}
	})
}

func TestCLIFlagCompatibility(t *testing.T) {
	tmpDir := t.TempDir()
	writeTestBeadsFixture(t, tmpDir)

	exe := buildTestBinary(t)

	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(exe, args...)
		cmd.Dir = tmpDir
		cmd.Env = append(os.Environ(), "BV_NO_BROWSER=1", "BV_TEST_MODE=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("command %v failed: %v\n%s", args, err, out)
		}
		return string(out)
	}

	t.Run("double-dash robot flag", func(t *testing.T) {
		out := run("--robot-next", "--format", "json")
		if !json.Valid([]byte(out)) {
			t.Fatalf("expected JSON output for long flags, got %q", out)
		}
	})

	t.Run("single-dash compatibility", func(t *testing.T) {
		out := run("-robot-next", "-format", "json")
		if !json.Valid([]byte(out)) {
			t.Fatalf("expected JSON output for single-dash long flags, got %q", out)
		}
	})

	t.Run("short aliases", func(t *testing.T) {
		out := run("--robot-insights", "-l", "backend", "-f", "json")
		if !json.Valid([]byte(out)) {
			t.Fatalf("expected JSON output for short aliases, got %q", out)
		}
	})

	t.Run("grouped help output", func(t *testing.T) {
		out := run("--help")
		for _, snippet := range []string{
			"General Flags:",
			"Search & Filters:",
			"Robot & Planning Flags:",
			"Export & Reporting:",
			"Agent File Management:",
			"--robot-capabilities",
			"-f, --format",
			"-l, --label",
			"-r, --recipe",
		} {
			if !strings.Contains(out, snippet) {
				t.Fatalf("help output missing %q:\n%s", snippet, out)
			}
		}
	})

	t.Run("version flag", func(t *testing.T) {
		out := strings.TrimSpace(run("--version"))
		if !strings.HasPrefix(out, "bv ") {
			t.Fatalf("expected version output, got %q", out)
		}
	})
}

func TestUnknownFlagErrorSuggestsNearestFlag(t *testing.T) {
	exe := buildTestBinary(t)

	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "robot flag typo",
			args: []string{"--robot-triag", "--json"},
			want: []string{
				"unknown flag: --robot-triag",
				"Did you mean `bv --robot-triage --json`?",
				"bv --robot-help",
			},
		},
		{
			name: "value flag typo preserves and quotes value",
			args: []string{"--robot-graph", "--graph-rooot=A>B"},
			want: []string{
				"unknown flag: --graph-rooot",
				"Did you mean `bv --robot-graph '--graph-root=A>B'`?",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, err := runCommandWithTimeout(t, t.TempDir(), exe, tt.args...)
			if err == nil {
				t.Fatalf("expected unknown flag to fail\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout for unknown flag, got:\n%s", stdout)
			}
			for _, want := range tt.want {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr missing %q\nstderr:\n%s", want, stderr)
				}
			}
			if strings.Count(stderr, "unknown flag: --") != 1 {
				t.Fatalf("expected unknown flag error once, got:\n%s", stderr)
			}
		})
	}
}

func TestResolvePagesSource_RespectsExplicitBeadsDBFile(t *testing.T) {
	beadsDir := t.TempDir()
	selectedPath := filepath.Join(beadsDir, "selected.jsonl")
	defaultPath := filepath.Join(beadsDir, "beads.jsonl")

	writeIssueJSONL(t, selectedPath, "SELECTED-1")
	writeIssueJSONL(t, defaultPath, "DEFAULT-1")
	t.Setenv(loader.BeadsDBEnvVar, selectedPath)

	source, err := resolvePagesSource(&export.WizardConfig{}, "")
	if err != nil {
		t.Fatalf("resolvePagesSource: %v", err)
	}
	if len(source.Issues) != 1 {
		t.Fatalf("issue count = %d, want 1", len(source.Issues))
	}
	requireString(t, source.Issues[0].ID, "SELECTED-1")
	requireString(t, source.SourcePath, selectedPath)
}

func TestResolvePagesSource_ReadinessRetainsTombstonesAndParentGates(t *testing.T) {
	t.Setenv("BEADS_DB", "")
	path := filepath.Join(t.TempDir(), "issues.jsonl")
	data := `{"id":"ready","title":"Resolved tombstone","status":"open","issue_type":"task","dependencies":[{"issue_id":"ready","depends_on_id":"deleted","type":"blocks"}]}
{"id":"deleted","title":"Deleted","status":"tombstone","issue_type":"task"}
{"id":"child","title":"Inherited gate","status":"open","issue_type":"task","dependencies":[{"issue_id":"child","depends_on_id":"parent","type":"parent-child"}]}
{"id":"parent","title":"Parent","status":"open","issue_type":"epic","dependencies":[{"issue_id":"parent","depends_on_id":"missing","type":"blocks"}]}
`
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	source, err := resolvePagesSource(&export.WizardConfig{SourcePath: path}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(source.Issues) != 3 || source.Readiness == nil {
		t.Fatalf("wizard source must retain three visible issues and full readiness: %+v", source)
	}
	now := time.Date(2026, 9, 9, 0, 0, 0, 0, time.UTC)
	if !source.Readiness.Ready("ready", now) || source.Readiness.Ready("child", now) || source.Readiness.DependencyState("child") != model.DependenciesUnknown {
		t.Fatal("wizard source lost resolved or inherited prerequisite state")
	}
}

func TestResolvePagesSource_RespectsSavedSourcePath(t *testing.T) {
	beadsDir := t.TempDir()
	selectedPath := filepath.Join(beadsDir, "selected.jsonl")
	defaultPath := filepath.Join(beadsDir, "beads.jsonl")

	writeIssueJSONL(t, selectedPath, "SAVED-1")
	writeIssueJSONL(t, defaultPath, "DEFAULT-1")

	source, err := resolvePagesSource(&export.WizardConfig{SourcePath: selectedPath}, "")
	if err != nil {
		t.Fatalf("resolvePagesSource: %v", err)
	}
	if len(source.Issues) != 1 {
		t.Fatalf("issue count = %d, want 1", len(source.Issues))
	}
	requireString(t, source.Issues[0].ID, "SAVED-1")
	requireString(t, source.SourcePath, selectedPath)
}

func TestResolvePagesSource_ExplicitBeadsDBOverridesSavedSourcePath(t *testing.T) {
	beadsDir := t.TempDir()
	savedPath := filepath.Join(beadsDir, "saved.jsonl")
	explicitPath := filepath.Join(beadsDir, "explicit.jsonl")

	writeIssueJSONL(t, savedPath, "SAVED-1")
	writeIssueJSONL(t, explicitPath, "EXPLICIT-1")
	t.Setenv(loader.BeadsDBEnvVar, explicitPath)

	source, err := resolvePagesSource(&export.WizardConfig{SourcePath: savedPath}, "")
	if err != nil {
		t.Fatalf("resolvePagesSource: %v", err)
	}
	if len(source.Issues) != 1 {
		t.Fatalf("issue count = %d, want 1", len(source.Issues))
	}
	requireString(t, source.Issues[0].ID, "EXPLICIT-1")
	requireString(t, source.SourcePath, explicitPath)
}

func TestUnknownCommandErrorSuggestsNearestCommand(t *testing.T) {
	exe := buildTestBinary(t)

	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "canonical robot command typo",
			args: []string{"robot-triag", "--json"},
			want: []string{
				`unknown command "robot-triag" for "bv"`,
				"Did you mean `bv robot-triage --json`?",
				"Canonical flag form: `bv --robot-triage --format json`.",
				"bv robot-capabilities --json",
			},
		},
		{
			name: "canonical value command typo preserves args",
			args: []string{"robot-relatd", "A", "--json"},
			want: []string{
				`unknown command "robot-relatd" for "bv"`,
				"Did you mean `bv robot-related A --json`?",
				"Canonical flag form: `bv --robot-related A --format json`.",
			},
		},
		{
			name: "canonical value command typo quotes shell metacharacters",
			args: []string{"robot-relatd", "A>B", "--json"},
			want: []string{
				`unknown command "robot-relatd" for "bv"`,
				"Did you mean `bv robot-related 'A>B' --json`?",
				"Canonical flag form: `bv --robot-related 'A>B' --format json`.",
			},
		},
		{
			name: "agent alias typo preserves args",
			args: []string{"schem", "triage", "--json"},
			want: []string{
				`unknown command "schem" for "bv"`,
				"Did you mean `bv schema triage --json`?",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, err := runCommandWithTimeout(t, t.TempDir(), exe, tt.args...)
			if err == nil {
				t.Fatalf("expected unknown command to fail\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout for unknown command, got:\n%s", stdout)
			}
			for _, want := range tt.want {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr missing %q\nstderr:\n%s", want, stderr)
				}
			}
			if strings.Count(stderr, `unknown command "`) != 1 {
				t.Fatalf("expected unknown command error once, got:\n%s", stderr)
			}
		})
	}
}

func TestMissingFlagArgumentErrorSuggestsValueShape(t *testing.T) {
	exe := buildTestBinary(t)

	stdout, stderr, err := runCommandWithTimeout(t, t.TempDir(), exe, "--name")
	if err == nil {
		t.Fatalf("expected missing flag argument to fail\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout for missing flag argument, got:\n%s", stdout)
	}
	for _, want := range []string{"flag needs an argument: --label", "Use --label VALUE."} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr missing %q\nstderr:\n%s", want, stderr)
		}
	}
}

func TestRobotNowHonorsSourceDateEpoch(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "1234567890")
	requireString(t, robotNow().Format(time.RFC3339), "2009-02-13T23:31:30Z")
	requireString(t, NewRobotEnvelope("hash").GeneratedAt, "2009-02-13T23:31:30Z")
}

func TestAgentIntentArgRewrite(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "json defaults to triage",
			args: []string{"--json"},
			want: []string{"--robot-triage", "--format", "json"},
		},
		{
			name: "json false still avoids tui",
			args: []string{"--json=false"},
			want: []string{"--robot-triage", "--format=json"},
		},
		{
			name: "toon defaults to triage",
			args: []string{"--toon"},
			want: []string{"--robot-triage", "--format", "toon"},
		},
		{
			name: "toon false keeps structured output without forcing toon",
			args: []string{"--toon=false"},
			want: []string{"--robot-triage", "--format=json"},
		},
		{
			name: "output toon defaults to triage",
			args: []string{"--output=toon"},
			want: []string{"--robot-triage", "--format=toon"},
		},
		{
			name: "triage subcommand",
			args: []string{"triage", "--json", "--name", "backend", "--limit", "3"},
			want: []string{"--robot-triage", "--format", "json", "--label", "backend", "--robot-max-results", "3"},
		},
		{
			name: "canonical robot command name",
			args: []string{"robot-triage", "--json"},
			want: []string{"--robot-triage", "--format", "json"},
		},
		{
			name: "canonical robot help with json becomes docs",
			args: []string{"robot-help", "--json"},
			want: []string{"--robot-docs", "guide", "--format", "json"},
		},
		{
			name: "canonical grouped triage command name",
			args: []string{"robot-triage-by-track", "--json", "--limit=2"},
			want: []string{"--robot-triage-by-track", "--format", "json", "--robot-max-results=2"},
		},
		{
			name: "schema subcommand",
			args: []string{"schema", "triage", "--json"},
			want: []string{"--robot-schema", "--schema-command", "robot-triage", "--format", "json"},
		},
		{
			name: "canonical schema command name",
			args: []string{"robot-schema", "triage", "--json"},
			want: []string{"--robot-schema", "--schema-command", "robot-triage", "--format", "json"},
		},
		{
			name: "schema accepts output alias before command",
			args: []string{"schema", "--json", "triage"},
			want: []string{"--robot-schema", "--schema-command", "robot-triage", "--format", "json"},
		},
		{
			name: "schema normalizes mixed case command name",
			args: []string{"schema", "Robot-Triage", "--json"},
			want: []string{"--robot-schema", "--schema-command", "robot-triage", "--format", "json"},
		},
		{
			name: "search subcommand",
			args: []string{"search", "login", "oauth", "--json", "--limit=5"},
			want: []string{"--search", "login oauth", "--robot-search", "--format", "json", "--search-limit=5"},
		},
		{
			name: "search accepts limit before query",
			args: []string{"search", "--limit", "5", "login", "oauth", "--json"},
			want: []string{"--search", "login oauth", "--robot-search", "--search-limit", "5", "--format", "json"},
		},
		{
			name: "search accepts output alias between query terms",
			args: []string{"search", "login", "--json", "oauth"},
			want: []string{"--search", "login oauth", "--robot-search", "--format", "json"},
		},
		{
			name: "canonical search command name",
			args: []string{"robot-search", "login", "oauth", "--json", "--limit", "5"},
			want: []string{"--search", "login oauth", "--robot-search", "--format", "json", "--search-limit", "5"},
		},
		{
			name: "graph format positional",
			args: []string{"graph", "mermaid", "--output", "json"},
			want: []string{"--robot-graph", "--graph-format", "mermaid", "--format", "json"},
		},
		{
			name: "canonical graph command name",
			args: []string{"robot-graph", "mermaid", "--json"},
			want: []string{"--robot-graph", "--graph-format", "mermaid", "--format", "json"},
		},
		{
			name: "graph accepts output alias before format",
			args: []string{"graph", "--json", "mermaid"},
			want: []string{"--robot-graph", "--graph-format", "mermaid", "--format", "json"},
		},
		{
			name: "related accepts output alias before target",
			args: []string{"related", "--json", "bv-123"},
			want: []string{"--robot-related", "bv-123", "--format", "json"},
		},
		{
			name: "canonical value command name",
			args: []string{"robot-related", "bv-123", "--json", "--limit=2"},
			want: []string{"--robot-related", "bv-123", "--format", "json", "--related-max-results=2"},
		},
		{
			name: "missing value command keeps required flag after output alias",
			args: []string{"robot-related", "--json"},
			want: []string{"--format", "json", "--robot-related"},
		},
		{
			name: "missing value command keeps required flag after native options",
			args: []string{"robot-confirm-correlation", "--correlation-by", "agent", "--json"},
			want: []string{"--correlation-by", "agent", "--format", "json", "--robot-confirm-correlation"},
		},
		{
			name: "canonical diff command name",
			args: []string{"robot-diff", "HEAD~1", "--json"},
			want: []string{"--robot-diff", "--diff-since", "HEAD~1", "--format", "json"},
		},
		{
			name: "canonical drift command name includes required check",
			args: []string{"robot-drift", "--json"},
			want: []string{"--check-drift", "--robot-drift", "--format", "json"},
		},
		{
			name: "docs accepts output alias before topic",
			args: []string{"docs", "--json", "guide"},
			want: []string{"--robot-docs", "guide", "--format", "json"},
		},
		{
			name: "canonical docs command name",
			args: []string{"robot-docs", "guide", "--json"},
			want: []string{"--robot-docs", "guide", "--format", "json"},
		},
		{
			name: "upgrade maps to --update",
			args: []string{"upgrade"},
			want: []string{"--update"},
		},
		{
			name: "upgrade --yes skips confirmation",
			args: []string{"upgrade", "--yes"},
			want: []string{"--update", "--yes"},
		},
		{
			name: "upgrade -y short flag skips confirmation",
			args: []string{"upgrade", "-y"},
			want: []string{"--update", "--yes"},
		},
		{
			name: "upgrade --check maps to --check-update",
			args: []string{"upgrade", "--check"},
			want: []string{"--check-update"},
		},
		{
			name: "upgrade check bare word maps to --check-update",
			args: []string{"upgrade", "check"},
			want: []string{"--check-update"},
		},
		{
			name: "upgrade --dry-run maps to --update-dry-run",
			args: []string{"upgrade", "--dry-run"},
			want: []string{"--update-dry-run"},
		},
		{
			name: "update dry-run stays non-robot with structured-output alias",
			args: []string{"--update-dry-run", "--json"},
			want: []string{"--update-dry-run", "--format", "json"},
		},
		{
			name: "upgrade --rollback maps to --rollback",
			args: []string{"upgrade", "--rollback"},
			want: []string{"--rollback"},
		},
		{
			name: "self-update alias maps to --update",
			args: []string{"self-update"},
			want: []string{"--update"},
		},
		{
			name: "upgrade passes through unknown flags for cobra to report",
			args: []string{"upgrade", "--bogus"},
			want: []string{"--update", "--bogus"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requireArgs(t, rewriteAgentIntentArgs(tt.args), tt.want)
		})
	}
}

func TestReadUpdateConfirmation(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		want      bool
		wantError bool
	}{
		{name: "blank line accepts default", input: "\n", want: true},
		{name: "yes accepts", input: " YES \n", want: true},
		{name: "single y at EOF accepts", input: "y", want: true},
		{name: "no cancels", input: "n\n", want: false},
		{name: "arbitrary response cancels", input: "later\n", want: false},
		{name: "empty EOF fails closed", input: "", wantError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readUpdateConfirmation(strings.NewReader(tt.input))
			if (err != nil) != tt.wantError {
				t.Fatalf("readUpdateConfirmation error = %v, wantError %v", err, tt.wantError)
			}
			if got != tt.want {
				t.Fatalf("readUpdateConfirmation = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAgentIntentValueCommandMissingTargetFailsBeforeTUI(t *testing.T) {
	exe := buildTestBinary(t)

	stdout, stderr, err := runCommandWithTimeout(t, t.TempDir(), exe, "robot-related", "--json")
	if err == nil {
		t.Fatalf("expected missing value command to fail\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout for missing value command, got:\n%s", stdout)
	}
	for _, want := range []string{
		"flag needs an argument: --robot-related",
		"Use --robot-related VALUE.",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr missing %q\nstderr:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "could not open a new TTY") {
		t.Fatalf("missing value command fell through to the TUI:\n%s", stderr)
	}
}

func TestAgentIntentAliasesOutputJSON(t *testing.T) {
	tmpDir := t.TempDir()
	beads := `{"id":"A","title":"Root","status":"open","priority":1,"issue_type":"task","labels":["backend"]}
{"id":"B","title":"Blocked","status":"blocked","priority":2,"issue_type":"task","dependencies":[{"depends_on_id":"A","type":"blocks"}]}`
	if err := os.MkdirAll(filepath.Join(tmpDir, ".beads"), 0755); err != nil {
		t.Fatalf("mkdir .beads: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, ".beads", "beads.jsonl"), []byte(beads), 0644); err != nil {
		t.Fatalf("write beads dir: %v", err)
	}

	exe := buildTestBinary(t)
	for _, args := range [][]string{
		{"--json"},
		{"--robot-help", "--json"},
		{"--robot-help", "--format", "json"},
		{"robot-help", "--json"},
		{"robot-triage", "--json"},
		{"triage", "--json"},
		{"robot-capabilities", "--json"},
		{"capabilities", "--json"},
		{"robot-docs", "guide", "--json"},
		{"docs", "guide", "--json"},
		{"docs", "--json", "guide"},
		{"robot-schema", "triage", "--json"},
		{"schema", "triage", "--json"},
		{"schema", "--json", "triage"},
		{"schema", "Robot-Triage", "--json"},
		{"robot-graph", "mermaid", "--json"},
		{"graph", "--json", "mermaid"},
		{"--name", "backend", "--json"},
		{"--json=false"},
		{"--toon=false"},
	} {
		stdout, stderr, err := runCommandWithTimeout(t, tmpDir, exe, args...)
		if err != nil {
			t.Fatalf("%v failed: %v\nstdout:\n%s\nstderr:\n%s", args, err, stdout, stderr)
		}
		if !json.Valid([]byte(stdout)) {
			t.Fatalf("%v did not return valid JSON\nstdout:\n%s\nstderr:\n%s", args, stdout, stderr)
		}
	}
}

func TestEnumFlagErrorSuggestsNearestValue(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.String("graph-format", "json", "")
	if err := fs.Set("graph-format", "jsno"); err != nil {
		t.Fatalf("set graph-format: %v", err)
	}

	err := validateEnumFlags(fs, []enumFlagRule{{name: "graph-format", allowed: []string{"json", "dot", "mermaid"}}})
	if err == nil {
		t.Fatal("expected invalid enum error")
	}
	if !strings.Contains(err.Error(), `did you mean "json"?`) {
		t.Fatalf("missing did-you-mean hint: %v", err)
	}
}

func TestRobotCapabilitiesManifest(t *testing.T) {
	capabilities := generateRobotCapabilities()
	if capabilities["tool"] != "bv" {
		t.Fatalf("tool = %v, want bv", capabilities["tool"])
	}
	if capabilities["contract_version"] != robotContractVersion {
		t.Fatalf("contract_version = %v, want %s", capabilities["contract_version"], robotContractVersion)
	}
	commands, ok := capabilities["commands"].([]map[string]interface{})
	if !ok {
		t.Fatalf("commands has unexpected type %T", capabilities["commands"])
	}
	seen := map[string]map[string]interface{}{}
	for _, command := range commands {
		name, _ := command["name"].(string)
		seen[name] = command
	}
	for name := range primaryRobotFlagNames() {
		if seen[name] == nil {
			t.Fatalf("capabilities missing command %q", name)
		}
	}
	requireString(t, seen["robot-help"]["preferred_invocation"].(string), "bv robot-help --json")
	requireString(t, seen["robot-triage"]["preferred_invocation"].(string), "bv robot-triage --json")
	requireContainsString(t, seen["robot-triage"]["accepted_invocations"].([]string), "bv --robot-triage --format json")
	requireContainsString(t, seen["robot-related"]["accepted_invocations"].([]string), "bv robot-related ISSUE_ID --json")
	if seen["robot-related"]["needs_git"] != true {
		t.Fatalf("robot-related needs_git = %v, want true", seen["robot-related"]["needs_git"])
	}
	if seen["robot-correlation-stats"]["needs_git"] != false {
		t.Fatalf("robot-correlation-stats needs_git = %v, want false", seen["robot-correlation-stats"]["needs_git"])
	}
	if seen["robot-sprint-show"]["preferred_invocation"] != "bv robot-sprint-show SPRINT_ID --json" {
		t.Fatalf("robot-sprint-show preferred_invocation = %v, want SPRINT_ID example", seen["robot-sprint-show"]["preferred_invocation"])
	}
	if seen["robot-sprint-show"]["needs_sprint"] != true {
		t.Fatalf("robot-sprint-show needs_sprint = %v, want true", seen["robot-sprint-show"]["needs_sprint"])
	}
	if seen["robot-drift"]["needs_baseline"] != true {
		t.Fatalf("robot-drift needs_baseline = %v, want true", seen["robot-drift"]["needs_baseline"])
	}
	if seen["robot-confirm-correlation"]["mutates_state"] != true {
		t.Fatalf("robot-confirm-correlation mutates_state = %v, want true", seen["robot-confirm-correlation"]["mutates_state"])
	}
	if seen["robot-reject-correlation"]["mutates_state"] != true {
		t.Fatalf("robot-reject-correlation mutates_state = %v, want true", seen["robot-reject-correlation"]["mutates_state"])
	}
	if seen["robot-ignore-correlation"]["mutates_state"] != true {
		t.Fatalf("robot-ignore-correlation mutates_state = %v, want true", seen["robot-ignore-correlation"]["mutates_state"])
	}
	if seen["robot-explain-correlation"]["mutates_state"] != false {
		t.Fatalf("robot-explain-correlation mutates_state = %v, want false", seen["robot-explain-correlation"]["mutates_state"])
	}
	requireContainsString(t, seen["robot-forecast"]["params"].([]string), "--forecast-sprint SPRINT_ID")
	requireString(t, seen["robot-confirm-correlation"]["preferred_invocation"].(string), "bv robot-confirm-correlation deadbeef:ISSUE_ID --correlation-by agent --json")
	requireString(t, seen["robot-search"]["preferred_invocation"].(string), `bv robot-search "login oauth" --json`)
	requireContainsString(t, seen["robot-search"]["accepted_invocations"].([]string), `bv --search "login oauth" --robot-search --format json`)
	requireString(t, seen["robot-diff"]["preferred_invocation"].(string), "bv robot-diff HEAD~1 --json")
	requireContainsString(t, seen["robot-diff"]["accepted_invocations"].([]string), "bv --robot-diff --diff-since HEAD~1 --format json")
	for _, command := range commands {
		for _, key := range []string{"flag", "preferred_invocation"} {
			value, _ := command[key].(string)
			if strings.ContainsAny(value, "<>") {
				t.Fatalf("%s for %s contains shell redirection placeholder: %q", key, command["name"], value)
			}
		}
		for _, value := range command["accepted_invocations"].([]string) {
			if strings.ContainsAny(value, "<>") {
				t.Fatalf("accepted invocation for %s contains shell redirection placeholder: %q", command["name"], value)
			}
		}
		if params, ok := command["params"].([]string); ok {
			for _, value := range params {
				if strings.ContainsAny(value, "<>") {
					t.Fatalf("param for %s contains shell redirection placeholder: %q", command["name"], value)
				}
			}
		}
	}
	if _, ok := capabilities["environment_variables"].(map[string]string); !ok {
		t.Fatalf("environment_variables has unexpected type %T", capabilities["environment_variables"])
	}
	if _, ok := capabilities["exit_codes"].(map[string]string); !ok {
		t.Fatalf("exit_codes has unexpected type %T", capabilities["exit_codes"])
	}
}

func TestRobotDocsUnknownTopicSuggestsNearestTopic(t *testing.T) {
	docs := generateRobotDocs("guied")
	if docs["did_you_mean"] != "guide" {
		t.Fatalf("did_you_mean = %v, want guide; docs=%v", docs["did_you_mean"], docs)
	}
	if action, _ := docs["suggested_action"].(string); !strings.Contains(action, "bv --robot-docs guide") {
		t.Fatalf("suggested_action missing exact command: %v", docs["suggested_action"])
	}
}

func TestRobotDocsPreferSafeAgentCommandExamples(t *testing.T) {
	guideDocs := generateRobotDocs("guide")
	guide, ok := guideDocs["guide"].(map[string]interface{})
	if !ok {
		t.Fatalf("guide has unexpected type %T", guideDocs["guide"])
	}
	quickstart, ok := guide["quickstart"].([]string)
	if !ok {
		t.Fatalf("quickstart has unexpected type %T", guide["quickstart"])
	}
	requireContainsString(t, quickstart, "bv robot-triage --json           # Full triage with recommendations")
	requireContainsString(t, quickstart, "bv robot-capabilities --json     # Machine-readable command manifest")
	dataSource, ok := guide["data_source"].(string)
	if !ok {
		t.Fatalf("data_source has unexpected type %T", guide["data_source"])
	}
	if !strings.Contains(dataSource, ".beads/beads.jsonl") || !strings.Contains(dataSource, ".beads/issues.jsonl") {
		t.Fatalf("data_source should mention both canonical and compatibility JSONL paths, got %q", dataSource)
	}

	exampleDocs := generateRobotDocs("examples")
	examples, ok := exampleDocs["examples"].([]map[string]string)
	if !ok {
		t.Fatalf("examples has unexpected type %T", exampleDocs["examples"])
	}
	commands := make([]string, 0, len(examples))
	for _, example := range examples {
		command := example["command"]
		commands = append(commands, command)
		if strings.Contains(command, "| sh") {
			t.Fatalf("robot docs example auto-executes shell output: %s", command)
		}
	}
	requireContainsString(t, commands, "bv robot-next --json | jq -r '.claim_command'")
	requireContainsString(t, commands, `bv robot-search "authentication" --json`)
	requireContainsString(t, commands, "BV_OUTPUT_FORMAT=toon bv robot-triage")
	for _, command := range commands {
		if strings.Contains(command, "BV_OUTPUT_FORMAT=toon") && strings.Contains(command, "--json") {
			t.Fatalf("env default example is overridden by --json: %s", command)
		}
	}
}

func TestRobotSchemaCoversDocumentedRobotCommands(t *testing.T) {
	schemas := generateRobotSchemas()
	for name := range robotCommandDocs() {
		if _, ok := schemas.Commands[name]; !ok {
			t.Fatalf("schema missing documented command %q", name)
		}
	}
	for _, name := range []string{"robot-capabilities", "robot-related", "robot-file-hotspots", "robot-impact"} {
		if _, ok := schemas.Commands[name]; !ok {
			t.Fatalf("schema missing %q", name)
		}
	}
}

func TestRobotCapabilitiesSchemaDocumentsCommandMetadata(t *testing.T) {
	schemas := generateRobotSchemas()
	schema := schemas.Commands["robot-capabilities"]
	properties, ok := schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-capabilities properties has unexpected type %T", schema["properties"])
	}
	if properties["commands"] == nil {
		t.Fatalf("robot-capabilities schema missing commands property")
	}

	commandsProp, ok := properties["commands"].(map[string]interface{})
	if !ok {
		t.Fatalf("commands property has unexpected type %T", properties["commands"])
	}
	items, ok := commandsProp["items"].(map[string]interface{})
	if !ok {
		t.Fatalf("commands items has unexpected type %T", commandsProp["items"])
	}
	commandProperties, ok := items["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("command properties has unexpected type %T", items["properties"])
	}
	for _, name := range []string{"preferred_invocation", "accepted_invocations", "needs_git", "needs_sprint", "needs_baseline", "mutates_state"} {
		if commandProperties[name] == nil {
			t.Fatalf("robot-capabilities command schema missing %q", name)
		}
	}
}

func TestRobotSchemaCommandSchemaMatchesHandlerOutputs(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-schema")
	for _, name := range []string{"schema_version", "generated_at", "envelope", "commands", "command", "schema"} {
		if properties[name] == nil {
			t.Fatalf("robot-schema schema missing property %q", name)
		}
	}
	for _, stale := range []string{"output_format", "version"} {
		if properties[stale] != nil {
			t.Fatalf("robot-schema schema still exposes stale generic property %q", stale)
		}
	}
	if schemas.Commands["robot-schema"]["oneOf"] == nil {
		t.Fatalf("robot-schema schema should distinguish full and single-command outputs")
	}
}

func TestRobotDocsSchemaMatchesTopicOutputs(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-docs")
	for _, name := range []string{
		"generated_at",
		"output_format",
		"version",
		"topic",
		"guide",
		"commands",
		"examples",
		"environment_variables",
		"exit_codes",
		"error",
		"available_topics",
		"did_you_mean",
		"suggested_action",
	} {
		if properties[name] == nil {
			t.Fatalf("robot-docs schema missing property %q", name)
		}
	}
	if properties["data_hash"] != nil {
		t.Fatalf("robot-docs schema still exposes stale generic data_hash property")
	}
}

func TestRobotHelpSchemaMatchesStructuredHelpAlias(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-help")
	for _, name := range []string{"generated_at", "output_format", "version", "topic", "guide"} {
		if properties[name] == nil {
			t.Fatalf("robot-help schema missing property %q", name)
		}
	}
	for _, stale := range []string{"data_hash", "commands", "examples", "environment_variables", "exit_codes"} {
		if properties[stale] != nil {
			t.Fatalf("robot-help schema still exposes stale or unrelated property %q", stale)
		}
	}
}

func TestRobotSearchSchemaMatchesHandlerOutput(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-search")
	for _, name := range []string{
		"generated_at", "data_hash", "output_format", "version",
		"query", "provider", "model", "dim", "index_path", "index",
		"loaded", "limit", "mode", "preset", "weights", "results", "usage_hints",
	} {
		if properties[name] == nil {
			t.Fatalf("robot-search schema missing top-level property %q", name)
		}
	}

	resultsProp, ok := properties["results"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-search results has unexpected type %T", properties["results"])
	}
	resultProps := requireNestedSchemaProperties(t, resultsProp["items"], "robot-search result item")
	for _, name := range []string{"issue_id", "score", "text_score", "title", "component_scores"} {
		if resultProps[name] == nil {
			t.Fatalf("robot-search result schema missing %q", name)
		}
	}
}

func TestRobotHistorySchemaMatchesHandlerOutput(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-history")
	for _, name := range []string{
		"generated_at", "data_hash", "output_format", "version",
		"git_range", "latest_commit_sha", "stats", "histories", "commit_index",
	} {
		if properties[name] == nil {
			t.Fatalf("robot-history schema missing top-level property %q", name)
		}
	}
}

func TestRobotCorrelationStatsSchemaMatchesHandlerOutput(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-correlation-stats")
	for _, name := range []string{
		"generated_at", "output_format", "version",
		"total_feedback", "confirmed", "rejected", "ignored",
		"accuracy_rate", "avg_confirm_conf", "avg_reject_conf",
	} {
		if properties[name] == nil {
			t.Fatalf("robot-correlation-stats schema missing top-level property %q", name)
		}
	}
	if properties["data_hash"] != nil {
		t.Fatalf("robot-correlation-stats schema should not expose issue data_hash")
	}

	docs := robotCommandDocs()
	requireContainsString(t, docs["robot-correlation-stats"].KeyFields, "total_feedback")
	requireContainsString(t, docs["robot-correlation-stats"].KeyFields, "accuracy_rate")
	staleFields := map[string]struct{}{"total": {}, "by_user": {}}
	for _, field := range docs["robot-correlation-stats"].KeyFields {
		if _, ok := staleFields[field]; ok {
			t.Fatalf("robot-correlation-stats key fields still contain stale field %q", field)
		}
	}
}

func TestRobotCorrelationStatsOutputIncludesEnvelope(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()
	writeTestBeadsFixture(t, tmpDir)

	out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-correlation-stats")
	if err != nil {
		t.Fatalf("robot-correlation-stats failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("robot-correlation-stats JSON: %v\n%s", err, out)
	}
	for _, name := range []string{"generated_at", "output_format", "version", "total_feedback", "confirmed", "rejected", "ignored"} {
		if payload[name] == nil {
			t.Fatalf("robot-correlation-stats output missing %q: %#v", name, payload)
		}
	}
	if payload["data_hash"] != nil {
		t.Fatalf("robot-correlation-stats output should not include data_hash: %#v", payload)
	}
}

func TestRobotOrphansSchemaMatchesHandlerOutput(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-orphans")
	for _, name := range []string{
		"generated_at", "data_hash", "output_format", "version",
		"git_range", "stats", "candidates", "by_bead",
	} {
		if properties[name] == nil {
			t.Fatalf("robot-orphans schema missing top-level property %q", name)
		}
	}

	statsProps := requireNestedSchemaProperties(t, properties["stats"], "robot-orphans stats")
	for _, name := range []string{
		"total_commits", "correlated_count", "orphan_count",
		"candidate_count", "orphan_ratio", "avg_suspicion_score",
	} {
		if statsProps[name] == nil {
			t.Fatalf("robot-orphans stats schema missing %q", name)
		}
	}

	candidatesProp, ok := properties["candidates"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-orphans candidates has unexpected type %T", properties["candidates"])
	}
	candidateTypes, ok := candidatesProp["type"].([]string)
	if ok {
		t.Fatalf("robot-orphans candidates should not be nullable: %#v", candidateTypes)
	}
	candidateType, ok := candidatesProp["type"].(string)
	if !ok {
		t.Fatalf("robot-orphans candidates type has unexpected type %T", candidatesProp["type"])
	}
	requireString(t, candidateType, "array")

	candidateProps := requireNestedSchemaProperties(t, candidatesProp["items"], "robot-orphans candidate")
	for _, name := range []string{
		"sha", "short_sha", "message", "author", "author_email", "timestamp",
		"files", "suspicion_score", "probable_beads", "signals",
	} {
		if candidateProps[name] == nil {
			t.Fatalf("robot-orphans candidate schema missing %q", name)
		}
	}

	probableBeadsProp, ok := candidateProps["probable_beads"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-orphans probable_beads has unexpected type %T", candidateProps["probable_beads"])
	}
	probableBeadProps := requireNestedSchemaProperties(t, probableBeadsProp["items"], "robot-orphans probable bead")
	for _, name := range []string{"bead_id", "bead_title", "bead_status", "confidence", "reasons"} {
		if probableBeadProps[name] == nil {
			t.Fatalf("robot-orphans probable bead schema missing %q", name)
		}
	}

	signalsProp, ok := candidateProps["signals"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-orphans signals has unexpected type %T", candidateProps["signals"])
	}
	signalProps := requireNestedSchemaProperties(t, signalsProp["items"], "robot-orphans signal")
	for _, name := range []string{"signal", "details", "weight"} {
		if signalProps[name] == nil {
			t.Fatalf("robot-orphans signal schema missing %q", name)
		}
	}

	byBeadProp, ok := properties["by_bead"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-orphans by_bead has unexpected type %T", properties["by_bead"])
	}
	byBeadValues, ok := byBeadProp["additionalProperties"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-orphans by_bead values have unexpected type %T", byBeadProp["additionalProperties"])
	}
	byBeadTypes, ok := byBeadValues["type"].([]string)
	if ok {
		t.Fatalf("robot-orphans by_bead values should not be nullable: %#v", byBeadTypes)
	}
	byBeadType, ok := byBeadValues["type"].(string)
	if !ok {
		t.Fatalf("robot-orphans by_bead value type has unexpected type %T", byBeadValues["type"])
	}
	requireString(t, byBeadType, "array")

	docs := robotCommandDocs()
	requireContainsString(t, docs["robot-orphans"].KeyFields, "stats.candidate_count")
	requireContainsString(t, docs["robot-orphans"].KeyFields, "candidates[].probable_beads")
	requireContainsString(t, docs["robot-orphans"].KeyFields, "by_bead")
}

func TestRobotFileWorkflowSchemasMatchHandlerOutputs(t *testing.T) {
	schemas := generateRobotSchemas()
	tests := []struct {
		command          string
		topLevelFields   []string
		arrayField       string
		arrayItemFields  []string
		nestedObjectName string
		nestedFields     []string
	}{
		{
			command:         "robot-file-beads",
			topLevelFields:  []string{"file_path", "total_beads", "open_beads", "closed_beads"},
			arrayField:      "open_beads",
			arrayItemFields: []string{"bead_id", "title", "status", "commit_shas", "last_touch", "total_changes"},
		},
		{
			command:          "robot-file-hotspots",
			topLevelFields:   []string{"hotspots", "stats"},
			arrayField:       "hotspots",
			arrayItemFields:  []string{"file_path", "total_beads", "open_beads", "closed_beads"},
			nestedObjectName: "stats",
			nestedFields:     []string{"total_files", "total_bead_links", "files_with_multiple_beads"},
		},
		{
			command:         "robot-file-relations",
			topLevelFields:  []string{"file_path", "total_commits", "threshold", "related_files"},
			arrayField:      "related_files",
			arrayItemFields: []string{"file_path", "co_change_count", "total_commits", "correlation", "sample_commits"},
		},
		{
			command:         "robot-impact",
			topLevelFields:  []string{"files", "risk_level", "risk_score", "summary", "warnings", "affected_beads"},
			arrayField:      "affected_beads",
			arrayItemFields: []string{"bead_id", "title", "status", "overlap_files", "overlap_count", "last_activity", "relevance", "total_changes"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.command, func(t *testing.T) {
			properties := requireRobotSchemaProperties(t, schemas, tc.command)
			for _, name := range []string{"generated_at", "data_hash", "output_format", "version"} {
				if properties[name] == nil {
					t.Fatalf("%s schema missing envelope property %q", tc.command, name)
				}
			}
			for _, name := range tc.topLevelFields {
				if properties[name] == nil {
					t.Fatalf("%s schema missing top-level property %q", tc.command, name)
				}
			}
			arrayProp, ok := properties[tc.arrayField].(map[string]interface{})
			if !ok {
				t.Fatalf("%s %s has unexpected type %T", tc.command, tc.arrayField, properties[tc.arrayField])
			}
			arrayTypes, ok := arrayProp["type"].([]string)
			if !ok {
				t.Fatalf("%s %s type has unexpected type %T", tc.command, tc.arrayField, arrayProp["type"])
			}
			requireContainsString(t, arrayTypes, "array")
			requireContainsString(t, arrayTypes, "null")
			itemProps := requireNestedSchemaProperties(t, arrayProp["items"], tc.command+" "+tc.arrayField+" item")
			for _, name := range tc.arrayItemFields {
				if itemProps[name] == nil {
					t.Fatalf("%s %s item schema missing %q", tc.command, tc.arrayField, name)
				}
			}
			if tc.nestedObjectName != "" {
				nestedProps := requireNestedSchemaProperties(t, properties[tc.nestedObjectName], tc.command+" "+tc.nestedObjectName)
				for _, name := range tc.nestedFields {
					if nestedProps[name] == nil {
						t.Fatalf("%s nested %s schema missing %q", tc.command, tc.nestedObjectName, name)
					}
				}
			}
		})
	}
}

func TestRobotFileWorkflowDocsExposeLiveJSONPaths(t *testing.T) {
	docs := robotCommandDocs()
	expectations := map[string][]string{
		"robot-file-beads":     {"file_path", "total_beads", "open_beads", "closed_beads"},
		"robot-file-hotspots":  {"hotspots", "stats.total_files"},
		"robot-file-relations": {"file_path", "total_commits", "threshold", "related_files"},
		"robot-impact":         {"files", "risk_level", "risk_score", "affected_beads"},
	}
	for command, fields := range expectations {
		for _, field := range fields {
			requireContainsString(t, docs[command].KeyFields, field)
		}
	}
}

func TestRobotRelationshipWorkflowSchemasMatchHandlerOutputs(t *testing.T) {
	schemas := generateRobotSchemas()

	relatedProps := requireRobotSchemaProperties(t, schemas, "robot-related")
	for _, name := range []string{
		"generated_at", "data_hash", "output_format", "version",
		"target_bead_id", "target_title", "file_overlap", "commit_overlap",
		"dependency_cluster", "concurrent", "total_related",
	} {
		if relatedProps[name] == nil {
			t.Fatalf("robot-related schema missing top-level property %q", name)
		}
	}
	fileOverlapProp, ok := relatedProps["file_overlap"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-related file_overlap has unexpected type %T", relatedProps["file_overlap"])
	}
	relatedItemProps := requireNestedSchemaProperties(t, fileOverlapProp["items"], "robot-related item")
	for _, name := range []string{"bead_id", "title", "status", "relation_type", "relevance", "reason", "shared_files", "shared_commits"} {
		if relatedItemProps[name] == nil {
			t.Fatalf("robot-related item schema missing %q", name)
		}
	}

	blockerProps := requireRobotSchemaProperties(t, schemas, "robot-blocker-chain")
	for _, name := range []string{"generated_at", "data_hash", "output_format", "version", "result"} {
		if blockerProps[name] == nil {
			t.Fatalf("robot-blocker-chain schema missing top-level property %q", name)
		}
	}
	blockerResultProps := requireNestedSchemaProperties(t, blockerProps["result"], "robot-blocker-chain result")
	for _, name := range []string{"target_id", "target_title", "is_blocked", "chain_length", "root_blockers", "chain", "has_cycle", "cycle_ids"} {
		if blockerResultProps[name] == nil {
			t.Fatalf("robot-blocker-chain result schema missing %q", name)
		}
	}
	chainProp, ok := blockerResultProps["chain"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-blocker-chain chain has unexpected type %T", blockerResultProps["chain"])
	}
	blockerEntryProps := requireNestedSchemaProperties(t, chainProp["items"], "robot-blocker-chain entry")
	for _, name := range []string{"id", "title", "status", "priority", "depth", "is_root", "actionable", "blocks_count"} {
		if blockerEntryProps[name] == nil {
			t.Fatalf("robot-blocker-chain entry schema missing %q", name)
		}
	}

	whatIfProps := requireRobotSchemaProperties(t, schemas, "robot-whatif")
	for _, name := range []string{"generated_at", "data_hash", "output_format", "version", "result"} {
		if whatIfProps[name] == nil {
			t.Fatalf("robot-whatif schema missing top-level property %q", name)
		}
	}
	whatIfResultProps := requireNestedSchemaProperties(t, whatIfProps["result"], "robot-whatif result")
	for _, name := range []string{"issue_id", "title", "status", "priority", "delta"} {
		if whatIfResultProps[name] == nil {
			t.Fatalf("robot-whatif result schema missing %q", name)
		}
	}
	whatIfDeltaProps := requireNestedSchemaProperties(t, whatIfResultProps["delta"], "robot-whatif delta")
	for _, name := range []string{"direct_unblocks", "transitive_unblocks", "blocked_reduction", "depth_reduction", "unblocked_issue_ids", "parallelization_gain", "explanation"} {
		if whatIfDeltaProps[name] == nil {
			t.Fatalf("robot-whatif delta schema missing %q", name)
		}
	}

	networkProps := requireRobotSchemaProperties(t, schemas, "robot-impact-network")
	for _, name := range []string{
		"generated_at", "data_hash", "output_format", "version",
		"bead_id", "depth", "network", "stats", "top_clusters", "top_connected",
	} {
		if networkProps[name] == nil {
			t.Fatalf("robot-impact-network schema missing top-level property %q", name)
		}
	}
	networkStatsProps := requireNestedSchemaProperties(t, networkProps["stats"], "robot-impact-network stats")
	for _, name := range []string{"total_nodes", "total_edges", "cluster_count", "avg_degree", "max_degree", "density", "isolated_nodes", "largest_cluster", "bulk_commits_skipped"} {
		if networkStatsProps[name] == nil {
			t.Fatalf("robot-impact-network stats schema missing %q", name)
		}
	}
	topConnectedProp, ok := networkProps["top_connected"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-impact-network top_connected has unexpected type %T", networkProps["top_connected"])
	}
	nodeProps := requireNestedSchemaProperties(t, topConnectedProp["items"], "robot-impact-network node")
	for _, name := range []string{"bead_id", "title", "status", "priority", "last_activity", "degree", "cluster_id", "commit_count", "file_count", "connectivity"} {
		if nodeProps[name] == nil {
			t.Fatalf("robot-impact-network node schema missing %q", name)
		}
	}

	causalityProps := requireRobotSchemaProperties(t, schemas, "robot-causality")
	for _, name := range []string{"generated_at", "data_hash", "output_format", "version", "chain", "insights"} {
		if causalityProps[name] == nil {
			t.Fatalf("robot-causality schema missing top-level property %q", name)
		}
	}
	causalChainProps := requireNestedSchemaProperties(t, causalityProps["chain"], "robot-causality chain")
	for _, name := range []string{"bead_id", "title", "status", "events", "edge_count", "start_time", "end_time", "total_time", "is_complete", "links", "duration_known", "time_basis"} {
		if causalChainProps[name] == nil {
			t.Fatalf("robot-causality chain schema missing %q", name)
		}
	}
	causalInsightsProps := requireNestedSchemaProperties(t, causalityProps["insights"], "robot-causality insights")
	for _, name := range []string{"total_duration", "blocked_duration", "active_duration", "blocked_percentage", "blocked_periods", "critical_path", "summary", "recommendations", "coverage", "limitations", "blocked_duration_known", "explicit_blocked_duration", "dependency_wait_duration", "critical_path_duration"} {
		if causalInsightsProps[name] == nil {
			t.Fatalf("robot-causality insights schema missing %q", name)
		}
	}
}

func TestRobotCausalityCommittedWaitAndUnknownSchema(t *testing.T) {
	exe := buildTestBinary(t)
	start := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC)
	t.Setenv("SOURCE_DATE_EPOCH", strconv.FormatInt(start.Add(12*time.Hour).Unix(), 10))
	for _, tc := range []struct {
		name       string
		hours      []int
		statuses   []string
		dependency bool
		missing    bool
		want       any
	}{
		{"known six hours scoped blocker", []int{0, 2, 8, 10}, []string{"open", "blocked", "open", "closed"}, true, false, float64(6 * time.Hour)},
		{"known zero", []int{0, 10}, []string{"open", "closed"}, false, false, float64(0)},
		{"unknown missing blocker", []int{0, 2}, []string{"open", "open"}, true, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			git := func(at time.Time, args ...string) string {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir = repo
				cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid", "GIT_AUTHOR_DATE="+at.Format(time.RFC3339), "GIT_COMMITTER_DATE="+at.Format(time.RFC3339))
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			git(start, "init", "-b", "main")
			if err := os.Mkdir(filepath.Join(repo, ".beads"), 0o755); err != nil {
				t.Fatal(err)
			}
			var blockedSHA, anchorSHA string
			for i, hour := range tc.hours {
				at := start.Add(time.Duration(hour) * time.Hour)
				deps := "[]"
				if tc.dependency && hour >= 2 {
					deps = `[{"depends_on_id":"B","type":"blocks"}]`
				}
				data := fmt.Sprintf("{\"id\":\"A\",\"title\":\"Scoped target\",\"status\":%q,\"priority\":2,\"issue_type\":\"task\",\"created_at\":%q,\"updated_at\":%q,\"labels\":[\"backend\"],\"dependencies\":%s}\n", tc.statuses[i], start.Format(time.RFC3339), at.Format(time.RFC3339), deps)
				if !tc.missing {
					status := "open"
					if hour >= 8 {
						status = "closed"
					}
					data += fmt.Sprintf("{\"id\":\"B\",\"title\":\"Outside selected label\",\"status\":%q,\"priority\":2,\"issue_type\":\"task\",\"created_at\":%q,\"updated_at\":%q,\"labels\":[\"external\"]}\n", status, start.Format(time.RFC3339), at.Format(time.RFC3339))
				}
				if err := os.WriteFile(filepath.Join(repo, ".beads", "issues.jsonl"), []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
				git(at, "add", ".beads/issues.jsonl")
				git(at, "commit", "-m", fmt.Sprintf("snapshot %d", i))
				if tc.want == float64(6*time.Hour) && hour == 2 {
					blockedSHA = git(at, "rev-parse", "HEAD")
					git(start.Add(3*time.Hour), "commit", "--allow-empty", "-m", "A: code-only anchor")
					anchorSHA = git(at, "rev-parse", "HEAD")
				}
			}
			out, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-causality", "A", "--label", "backend")
			if err != nil {
				t.Fatalf("actual causal CLI: %v\nstdout:%s\nstderr:%s", err, out, stderr)
			}
			var payload struct {
				Chain    map[string]any `json:"chain"`
				Insights map[string]any `json:"insights"`
			}
			if err := json.Unmarshal([]byte(out), &payload); err != nil {
				t.Fatalf("invalid output: %v\n%s\n%s", err, out, stderr)
			}
			if got := payload.Insights["blocked_duration"]; got != tc.want {
				t.Fatalf("blocked_duration=%v expected%v\n%s\n%s", got, tc.want, out, stderr)
			}
			if payload.Insights["blocked_duration_known"] != (tc.want != nil) {
				t.Fatalf("measurement availability disagrees: %s", out)
			}
			if payload.Chain["bead_id"] != "A" {
				t.Fatalf("target scope changed: %s", out)
			}
			props := requireNestedSchemaProperties(t, robotCausalInsightsSchema(), "causal insights")
			for _, field := range []string{"blocked_duration", "explicit_blocked_duration", "dependency_wait_duration"} {
				definition := props[field].(map[string]interface{})
				if !reflect.DeepEqual(definition["type"], []string{"integer", "null"}) {
					t.Fatalf("schema rejects actual null/known duration for%s: %v", field, definition)
				}
			}
			if blockedSHA != "" {
				for _, window := range [][]string{{"--history-limit", "2"}, {"--history-since", "2025-01-15T03:30:00Z"}} {
					t.Run(window[0], func(t *testing.T) {
						args := append([]string{"--robot-causality", "A", "--label", "backend"}, window...)
						out, stderr, err := runCommandWithTimeout(t, repo, exe, args...)
						if err != nil {
							t.Fatalf("bounded causal CLI %v: %v\n%s\n%s", args, err, out, stderr)
						}
						var got correlation.CausalityResult
						if err := json.Unmarshal([]byte(out), &got); err != nil {
							t.Fatal(err)
						}
						if got.Insights.BlockedDurationKnown || got.Insights.Coverage != "partial" || !strings.Contains(out, `"blocked_duration":null`) || strings.Contains(out, blockedSHA) {
							t.Fatalf("truncated history claimed complete measurement or included excluded commit:\n%s", out)
						}
					})
				}
				t.Run("invalid since rejected", func(t *testing.T) {
					out, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-causality", "A", "--history-since", "invalid-date")
					if err == nil || !strings.Contains(stderr, "parsing --history-since") || strings.Contains(out, `"chain"`) {
						t.Fatalf("invalid history bound accepted or misdiagnosed: %v\n%s\n%s", err, out, stderr)
					}
				})
				checkRevision := func(t *testing.T, sha string, hours int, wantBlocked time.Duration) string {
					t.Helper()
					out, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-causality", "A", "--label", "backend", "--as-of", sha)
					if err != nil {
						t.Fatalf("revision-bound causal CLI: %v\n%s\n%s", err, out, stderr)
					}
					var got correlation.CausalityResult
					if err := json.Unmarshal([]byte(out), &got); err != nil {
						t.Fatal(err)
					}
					end := start.Add(time.Duration(hours) * time.Hour)
					if !got.Chain.EndTime.Equal(end) || !got.Insights.BlockedDurationKnown || got.Insights.BlockedDuration != wantBlocked || got.Insights.Coverage != "complete" {
						t.Fatalf("wrong revision measurement, want end%s wait%s:\n%s", end, wantBlocked, out)
					}
					for _, event := range got.Chain.Events {
						if event.Timestamp.After(end) || event.Type == correlation.CausalClosed {
							t.Fatalf("future lifecycle leaked into %s: %+v\n%s", sha, event, out)
						}
					}
					if strings.Contains(out, `"unsupported":["as_of"]`) {
						t.Fatalf("implemented as-of still declared unsupported:\n%s", out)
					}
					return out
				}
				t.Run("revision cold and warm", func(t *testing.T) {
					cold := checkRevision(t, blockedSHA, 2, 0)
					warm := checkRevision(t, blockedSHA, 2, 0)
					if cold != warm {
						t.Fatalf("revision cache changed exact output:\ncold%s\nwarm%s", cold, warm)
					}
				})
				t.Run("code-only revision extends observed ongoing wait", func(t *testing.T) {
					checkRevision(t, anchorSHA, 3, time.Hour)
				})
				t.Run("current cache remains distinct", func(t *testing.T) {
					again, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-causality", "A", "--label", "backend")
					if err != nil || again != out {
						t.Fatalf("historical query contaminated current result: %v\n%s\n%s", err, again, stderr)
					}
				})
				t.Run("backdated descendant excluded by ancestry", func(t *testing.T) {
					path := filepath.Join(repo, ".beads", "issues.jsonl")
					data, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					data = bytes.ReplaceAll(data, []byte("Scoped target"), []byte("Future target edit"))
					if err := os.WriteFile(path, data, 0o644); err != nil {
						t.Fatal(err)
					}
					git(start.Add(time.Hour), "add", ".beads/issues.jsonl")
					git(start.Add(time.Hour), "commit", "-m", "A: backdated future descendant")
					future := git(start, "rev-parse", "HEAD")
					bounded := checkRevision(t, blockedSHA, 2, 0)
					if strings.Contains(bounded, future) || strings.Contains(bounded, "Future target edit") {
						t.Fatalf("backdated descendant leaked:\n%s", bounded)
					}
				})
			}
		})
	}
}

func TestRobotCausalityUsesHistoricalSourcePath(t *testing.T) {
	exe := buildTestBinary(t)
	repo := t.TempDir()
	start := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC)
	t.Setenv("SOURCE_DATE_EPOCH", strconv.FormatInt(start.Add(12*time.Hour).Unix(), 10))
	git := func(hour int, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		at := start.Add(time.Duration(hour) * time.Hour).Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid", "GIT_AUTHOR_DATE="+at, "GIT_COMMITTER_DATE="+at)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(0, "init", "-b", "main")
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.Mkdir(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var historicalSHA string
	for _, step := range []struct {
		hour         int
		file, status string
	}{{0, "beads.jsonl", "open"}, {2, "beads.jsonl", "blocked"}, {8, "issues.jsonl", "closed"}} {
		data := fmt.Sprintf("{\"id\":\"A\",\"title\":\"Historical target\",\"status\":%q,\"priority\":2,\"issue_type\":\"task\",\"created_at\":%q,\"updated_at\":%q}\n", step.status, start.Format(time.RFC3339), start.Add(time.Duration(step.hour)*time.Hour).Format(time.RFC3339))
		if err := os.WriteFile(filepath.Join(beadsDir, step.file), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		git(step.hour, "add", ".beads/"+step.file)
		git(step.hour, "commit", "-m", step.status)
		if step.hour == 2 {
			historicalSHA = git(2, "rev-parse", "HEAD")
		}
	}
	var firstOutput string
	for _, live := range []bool{true, false} {
		t.Run(fmt.Sprintf("live_directory_%v", live), func(t *testing.T) {
			if !live {
				// Preserve the fixture bytes while proving the query requires no live source.
				if err := os.Rename(beadsDir, filepath.Join(repo, "preserved-live-beads")); err != nil {
					t.Fatal(err)
				}
			}
			out, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-causality", "A", "--as-of", historicalSHA)
			if err != nil {
				t.Fatalf("historical path CLI: %v\n%s\n%s", err, out, stderr)
			}
			var got struct {
				correlation.CausalityResult
				SourceAuthority RobotSourceAuthority `json:"source_authority"`
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			if len(got.SourceAuthority.Sources) != 1 || got.SourceAuthority.Sources[0].SourcePath != ".beads/beads.jsonl@"+historicalSHA || got.Chain.Status != "blocked" || got.Insights.Coverage != "complete" || !got.Insights.BlockedDurationKnown || got.Insights.BlockedDuration != 0 || !got.Chain.EndTime.Equal(start.Add(2*time.Hour)) || len(got.Chain.Events) < 2 {
				t.Fatalf("historical authority and causal consumer disagree:\n%s\n%s", out, stderr)
			}
			if live {
				firstOutput = out
			} else if firstOutput != out {
				t.Fatalf("live file presence changed historical result:\n%s\n%s", firstOutput, out)
			}
		})
	}
}

func TestRobotCorrelationHandlersRespectAsOfAndSQLiteWorkspace(t *testing.T) {
	exe := buildTestBinary(t)
	repo := t.TempDir()
	start := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC)
	t.Setenv("SOURCE_DATE_EPOCH", strconv.FormatInt(start.Add(12*time.Hour).Unix(), 10))
	git := func(hour int, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		at := start.Add(time.Duration(hour) * time.Hour).Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid", "GIT_AUTHOR_DATE="+at, "GIT_COMMITTER_DATE="+at)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(0, "init", "-b", "main")
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.Mkdir(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeStep := func(hour int, beadsFile, status, codeLine, commitMsg string) {
		data := fmt.Sprintf("{\"id\":\"A\",\"title\":\"Historical target\",\"status\":%q,\"priority\":2,\"issue_type\":\"task\",\"created_at\":%q,\"updated_at\":%q}\n", status, start.Format(time.RFC3339), start.Add(time.Duration(hour)*time.Hour).Format(time.RFC3339))
		if err := os.WriteFile(filepath.Join(beadsDir, beadsFile), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "svc.go"), []byte("package main\n"+codeLine+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git(hour, "add", ".beads/"+beadsFile, "svc.go")
		git(hour, "commit", "-m", commitMsg)
	}

	writeStep(0, "beads.jsonl", "open", "// A: initial", "A: initial open")
	writeStep(2, "beads.jsonl", "in_progress", "// A: historical fix", "A: historical blocked fix")
	historicalSHA := git(2, "rev-parse", "HEAD")

	// Hour 8 adds a future commit touching svc.go and an unrelated orphan file.
	if err := os.WriteFile(filepath.Join(repo, "orphan.go"), []byte("package main\n// future orphan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(8, "add", "orphan.go")
	writeStep(8, "issues.jsonl", "closed", "// A: future close", "unrelated future change and close")
	futureSHA := git(8, "rev-parse", "HEAD")

	for _, live := range []bool{true, false} {
		t.Run(fmt.Sprintf("live_directory_%v", live), func(t *testing.T) {
			preservedDir := filepath.Join(repo, "preserved-live-beads")
			if !live {
				if err := os.Rename(beadsDir, preservedDir); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					_ = os.Rename(preservedDir, beadsDir)
				})
			}

			histOut, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-history", "--as-of", historicalSHA)
			if err != nil {
				t.Fatalf("robot-history --as-of failed: %v\n%s\n%s", err, histOut, stderr)
			}
			if !strings.Contains(histOut, "historical blocked fix") {
				t.Fatalf("robot-history --as-of missing historical commit:\n%s", histOut)
			}
			if strings.Contains(histOut, "unrelated future change") || strings.Contains(histOut, futureSHA) {
				t.Fatalf("robot-history --as-of leaked future commit:\n%s", histOut)
			}

			orphansOut, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-orphans", "--as-of", historicalSHA)
			if err != nil {
				t.Fatalf("robot-orphans --as-of failed: %v\n%s\n%s", err, orphansOut, stderr)
			}
			if strings.Contains(orphansOut, "orphan.go") || strings.Contains(orphansOut, futureSHA) {
				t.Fatalf("robot-orphans --as-of leaked future orphan commit:\n%s", orphansOut)
			}

			fileBeadsOut, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-file-beads", "svc.go", "--as-of", historicalSHA)
			if err != nil {
				t.Fatalf("robot-file-beads --as-of failed: %v\n%s\n%s", err, fileBeadsOut, stderr)
			}
			if strings.Contains(fileBeadsOut, "unrelated future change") || strings.Contains(fileBeadsOut, futureSHA) {
				t.Fatalf("robot-file-beads --as-of leaked future commit:\n%s", fileBeadsOut)
			}

			if live {
				explainOut, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-explain-correlation", historicalSHA+":A", "--as-of", historicalSHA)
				if err != nil {
					t.Fatalf("robot-explain-correlation --as-of failed: %v\n%s\n%s", err, explainOut, stderr)
				}
				if !strings.Contains(explainOut, historicalSHA) || !strings.Contains(explainOut, `"bead_id":"A"`) {
					t.Fatalf("robot-explain-correlation --as-of missing expected explanation:\n%s", explainOut)
				}
			}
		})
	}

	t.Run("sqlite_only_working_tree", func(t *testing.T) {
		if err := os.Remove(filepath.Join(beadsDir, "beads.jsonl")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(beadsDir, "issues.jsonl")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(beadsDir, "metadata.json"), []byte(`{"database":"beads.db"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := correlation.ValidateRepository(repo); err != nil {
			t.Fatalf("ValidateRepository rejected SQLite-backed workspace: %v", err)
		}
		_, resolved, err := resolveCorrelationBeadsPath(repo)
		if err != nil {
			t.Fatalf("resolveCorrelationBeadsPath failed in SQLite-backed workspace: %v", err)
		}
		if filepath.Base(resolved) != "issues.jsonl" {
			t.Fatalf("expected issues.jsonl from git HEAD fallback, got %q", resolved)
		}
		explainOut, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-explain-correlation", historicalSHA+":A", "--as-of", historicalSHA)
		if err != nil {
			t.Fatalf("robot-explain-correlation --as-of in SQLite-only workspace failed: %v\n%s\n%s", err, explainOut, stderr)
		}
		if !strings.Contains(explainOut, historicalSHA) {
			t.Fatalf("robot-explain-correlation --as-of in SQLite-only workspace missing commit SHA:\n%s", explainOut)
		}
	})
}

func TestRobotRelationshipWorkflowDocsExposeLiveJSONPaths(t *testing.T) {
	docs := robotCommandDocs()
	expectations := map[string][]string{
		"robot-related":        {"target_bead_id", "total_related", "file_overlap"},
		"robot-blocker-chain":  {"result.target_id", "result.root_blockers", "result.chain"},
		"robot-whatif":         {"result.issue_id", "result.delta.direct_unblocks", "result.delta.transitive_unblocks", "result.delta.unblocked_issue_ids"},
		"robot-check-dep":      {"all_safe", "checked_count", "cycle_count", "results"},
		"robot-impact-network": {"network.nodes", "stats.total_nodes", "top_connected"},
		"robot-causality":      {"chain.events", "insights.summary", "insights.recommendations"},
	}
	for command, fields := range expectations {
		for _, field := range fields {
			requireContainsString(t, docs[command].KeyFields, field)
		}
	}
}

func TestRobotGroupedTriageSchemasMatchHandlerOutput(t *testing.T) {
	schemas := generateRobotSchemas()
	for _, tc := range []struct {
		command       string
		groupProperty string
		groupFields   []string
	}{
		{
			command:       "robot-triage-by-track",
			groupProperty: "recommendations_by_track",
			groupFields:   []string{"track_id", "reason", "recommendations", "top_pick", "claim_command", "total_unblocks"},
		},
		{
			command:       "robot-triage-by-label",
			groupProperty: "recommendations_by_label",
			groupFields:   []string{"label", "recommendations", "top_pick", "claim_command", "total_unblocks"},
		},
	} {
		t.Run(tc.command, func(t *testing.T) {
			properties := requireRobotSchemaProperties(t, schemas, tc.command)
			for _, name := range []string{"generated_at", "data_hash", "output_format", "version", "triage", "usage_hints"} {
				if properties[name] == nil {
					t.Fatalf("%s schema missing top-level property %q", tc.command, name)
				}
			}

			triageSchema, ok := properties["triage"].(map[string]interface{})
			if !ok {
				t.Fatalf("%s triage has unexpected type %T", tc.command, properties["triage"])
			}
			if required, ok := triageSchema["required"].([]string); ok {
				for _, name := range required {
					if strings.Compare(name, tc.groupProperty) == 0 {
						t.Fatalf("%s should document optional grouped property %q without requiring it", tc.command, tc.groupProperty)
					}
				}
			}

			triageProps := requireNestedSchemaProperties(t, triageSchema, tc.command+" triage")
			groupProp, ok := triageProps[tc.groupProperty].(map[string]interface{})
			if !ok {
				t.Fatalf("%s triage missing grouped property %q", tc.command, tc.groupProperty)
			}
			groupProps := requireNestedSchemaProperties(t, groupProp["items"], tc.command+" group item")
			for _, name := range tc.groupFields {
				if groupProps[name] == nil {
					t.Fatalf("%s group schema missing %q", tc.command, name)
				}
			}
		})
	}
}

func TestRobotGroupedTriageDocsUseLiveJSONPaths(t *testing.T) {
	docs := robotCommandDocs()
	requireContainsString(t, docs["robot-triage-by-track"].KeyFields, "triage.recommendations_by_track[].top_pick")
	requireContainsString(t, docs["robot-triage-by-label"].KeyFields, "triage.recommendations_by_label[].claim_command")
	for _, stale := range []string{"tracks[].", "labels[]."} {
		for name, doc := range docs {
			for _, field := range doc.KeyFields {
				if strings.Contains(field, stale) {
					t.Fatalf("%s key field still uses stale grouped path %q", name, field)
				}
			}
		}
	}
}

func TestRobotDiffSchemaMatchesHandlerEnvelope(t *testing.T) {
	schemas := generateRobotSchemas()
	schema := schemas.Commands["robot-diff"]
	properties, ok := schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-diff properties has unexpected type %T", schema["properties"])
	}
	for _, name := range []string{"resolved_revision", "from_data_hash", "to_data_hash", "diff"} {
		if properties[name] == nil {
			t.Fatalf("robot-diff schema missing top-level property %q", name)
		}
	}
	for _, stale := range []string{"since", "since_commit", "new", "closed", "modified", "cycles"} {
		if properties[stale] != nil {
			t.Fatalf("robot-diff schema still exposes stale top-level property %q", stale)
		}
	}

	diffProp, ok := properties["diff"].(map[string]interface{})
	if !ok {
		t.Fatalf("diff property has unexpected type %T", properties["diff"])
	}
	diffProperties, ok := diffProp["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("diff nested properties has unexpected type %T", diffProp["properties"])
	}
	for _, name := range []string{"new_issues", "closed_issues", "removed_issues", "modified_issues", "metric_deltas", "summary"} {
		if diffProperties[name] == nil {
			t.Fatalf("robot-diff nested schema missing %q", name)
		}
	}
}

func TestRobotForecastSchemaMatchesHandlerEnvelope(t *testing.T) {
	schemas := generateRobotSchemas()
	schema := schemas.Commands["robot-forecast"]
	properties, ok := schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-forecast properties has unexpected type %T", schema["properties"])
	}
	for _, name := range []string{"agents", "filters", "forecast_count", "forecasts", "summary", "output_format", "version"} {
		if properties[name] == nil {
			t.Fatalf("robot-forecast schema missing top-level property %q", name)
		}
	}
	if properties["methodology"] != nil {
		t.Fatalf("robot-forecast schema still exposes stale methodology property")
	}

	summaryProp, ok := properties["summary"].(map[string]interface{})
	if !ok {
		t.Fatalf("summary property has unexpected type %T", properties["summary"])
	}
	summaryProperties, ok := summaryProp["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("summary nested properties has unexpected type %T", summaryProp["properties"])
	}
	for _, name := range []string{"total_minutes", "total_days", "avg_confidence", "earliest_eta", "latest_eta"} {
		if summaryProperties[name] == nil {
			t.Fatalf("robot-forecast summary schema missing %q", name)
		}
	}
}

func TestRobotBurndownSchemaMatchesHandlerEnvelope(t *testing.T) {
	schemas := generateRobotSchemas()
	schema := schemas.Commands["robot-burndown"]
	properties, ok := schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-burndown properties has unexpected type %T", schema["properties"])
	}
	for _, name := range []string{
		"output_format", "version", "sprint_name", "start_date", "end_date",
		"total_days", "elapsed_days", "remaining_days",
		"total_issues", "completed_issues", "remaining_issues",
		"ideal_burn_rate", "actual_burn_rate", "projected_complete",
		"on_track", "daily_points", "ideal_line", "at_risk",
	} {
		if properties[name] == nil {
			t.Fatalf("robot-burndown schema missing top-level property %q", name)
		}
	}
	for _, stale := range []string{"burndown"} {
		if properties[stale] != nil {
			t.Fatalf("robot-burndown schema still exposes stale top-level property %q", stale)
		}
	}

	// Verify live BurndownOutput JSON keys match schema properties 1-to-1
	sampleOut := BurndownOutput{
		RobotEnvelope: NewRobotEnvelope("abc123"),
		SprintID:      "sprint-1",
		SprintName:    "Sprint 1",
		StartDate:     time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		EndDate:       time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC),
		DailyPoints:   []model.BurndownPoint{},
		IdealLine:     []model.BurndownPoint{},
		AtRisk:        []analysis.AtRiskItem{},
	}
	rawSample, err := json.Marshal(sampleOut)
	if err != nil {
		t.Fatalf("marshal sample BurndownOutput: %v", err)
	}
	var decodedSample map[string]interface{}
	if err := json.Unmarshal(rawSample, &decodedSample); err != nil {
		t.Fatalf("unmarshal sample BurndownOutput: %v", err)
	}
	for key := range decodedSample {
		if properties[key] == nil {
			t.Fatalf("BurndownOutput emits %q which is missing from robot-burndown schema properties", key)
		}
	}

	dailyPoints, ok := properties["daily_points"].(map[string]interface{})
	if !ok {
		t.Fatalf("daily_points property has unexpected type %T", properties["daily_points"])
	}
	items, ok := dailyPoints["items"].(map[string]interface{})
	if !ok {
		t.Fatalf("daily_points items has unexpected type %T", dailyPoints["items"])
	}
	pointProperties, ok := items["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("daily_points item properties has unexpected type %T", items["properties"])
	}
	for _, name := range []string{"date", "remaining", "completed"} {
		if pointProperties[name] == nil {
			t.Fatalf("robot-burndown point schema missing %q", name)
		}
	}
}

func TestRobotGraphSchemaMatchesExportResult(t *testing.T) {
	schemas := generateRobotSchemas()
	schema := schemas.Commands["robot-graph"]
	properties, ok := schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-graph properties has unexpected type %T", schema["properties"])
	}
	for _, name := range []string{"generated_at", "data_hash", "output_format", "version", "format", "graph", "nodes", "edges", "filters_applied", "explanation", "adjacency"} {
		if properties[name] == nil {
			t.Fatalf("robot-graph schema missing top-level property %q", name)
		}
	}
	if properties["stats"] != nil {
		t.Fatalf("robot-graph schema still exposes stale top-level property %q", "stats")
	}

	// Verify live handler output matches schema top-level keys (with RobotEnvelope).
	var buf bytes.Buffer
	reg := newRobotRegistry()
	graphFlag := true
	jsonFmt := "json"
	registerPhaseTwoRobotHandlers(&reg, phaseTwoRobotHandlerConfig{
		RobotGraphFlag: &graphFlag,
		GraphFormat:    &jsonFmt,
	})
	handled, err := reg.DispatchFlag("robot-graph", RobotContext{
		Issues:   []model.Issue{{ID: "bv-1", Title: "Root", Status: model.StatusOpen}},
		DataHash: "hash1",
		Stdout:   &buf,
		Encoder:  json.NewEncoder(&buf),
	})
	if err != nil || !handled {
		t.Fatalf("dispatch robot-graph failed: handled=%v err=%v", handled, err)
	}
	var live map[string]any
	if err := json.Unmarshal(buf.Bytes(), &live); err != nil {
		t.Fatalf("unmarshal live robot-graph output: %v", err)
	}
	for _, req := range []string{"generated_at", "data_hash", "output_format", "version", "format", "nodes", "edges", "explanation"} {
		if _, ok := live[req]; !ok {
			t.Fatalf("live robot-graph output missing required schema key %q: %v", req, live)
		}
	}
	if _, hasStats := live["stats"]; hasStats {
		t.Fatalf("live robot-graph output unexpectedly exposed stats: %v", live)
	}

	explanation, ok := properties["explanation"].(map[string]interface{})
	if !ok {
		t.Fatalf("explanation property has unexpected type %T", properties["explanation"])
	}
	explanationProperties, ok := explanation["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("explanation nested properties has unexpected type %T", explanation["properties"])
	}
	for _, name := range []string{"what", "how_to_render", "when_to_use"} {
		if explanationProperties[name] == nil {
			t.Fatalf("robot-graph explanation schema missing %q", name)
		}
	}
}

func TestRobotSuggestSchemaMatchesOutputShape(t *testing.T) {
	schemas := generateRobotSchemas()
	schema := schemas.Commands["robot-suggest"]
	properties, ok := schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-suggest properties has unexpected type %T", schema["properties"])
	}
	for _, name := range []string{"filters", "suggestions", "usage_hints"} {
		if properties[name] == nil {
			t.Fatalf("robot-suggest schema missing top-level property %q", name)
		}
	}
	if properties["counts"] != nil {
		t.Fatalf("robot-suggest schema still exposes stale counts property")
	}

	suggestionsProp, ok := properties["suggestions"].(map[string]interface{})
	if !ok {
		t.Fatalf("suggestions property has unexpected type %T", properties["suggestions"])
	}
	if typeName, ok := suggestionsProp["type"].(string); !ok || strings.Compare(typeName, "object") != 0 {
		t.Fatalf("suggestions property type = %v; want object", suggestionsProp["type"])
	}
	suggestionSetProperties, ok := suggestionsProp["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("suggestion set properties has unexpected type %T", suggestionsProp["properties"])
	}
	for _, name := range []string{"suggestions", "generated_at", "data_hash", "stats"} {
		if suggestionSetProperties[name] == nil {
			t.Fatalf("robot-suggest nested suggestion set missing %q", name)
		}
	}

	stats, ok := suggestionSetProperties["stats"].(map[string]interface{})
	if !ok {
		t.Fatalf("stats property has unexpected type %T", suggestionSetProperties["stats"])
	}
	statsProperties, ok := stats["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("stats nested properties has unexpected type %T", stats["properties"])
	}
	for _, name := range []string{"total", "by_type", "by_confidence", "high_confidence_count", "actionable_count"} {
		if statsProperties[name] == nil {
			t.Fatalf("robot-suggest stats schema missing %q", name)
		}
	}
}

func TestRobotLabelSchemasMatchHandlerOutputs(t *testing.T) {
	schemas := generateRobotSchemas()

	healthProps := requireRobotSchemaProperties(t, schemas, "robot-label-health")
	for _, name := range []string{"generated_at", "data_hash", "output_format", "version", "analysis_config", "results", "usage_hints"} {
		if healthProps[name] == nil {
			t.Fatalf("robot-label-health schema missing top-level property %q", name)
		}
	}
	healthResultProps := requireNestedSchemaProperties(t, healthProps["results"], "robot-label-health results")
	for _, name := range []string{"total_labels", "healthy_count", "warning_count", "critical_count", "labels", "summaries", "attention_needed"} {
		if healthResultProps[name] == nil {
			t.Fatalf("robot-label-health results schema missing %q", name)
		}
	}

	flowProps := requireRobotSchemaProperties(t, schemas, "robot-label-flow")
	for _, name := range []string{"generated_at", "data_hash", "output_format", "version", "flow", "blockage_cascade", "analysis_config", "usage_hints"} {
		if flowProps[name] == nil {
			t.Fatalf("robot-label-flow schema missing top-level property %q", name)
		}
	}

	// Verify live handler outputs actually emit generated_at, data_hash, output_format, version.
	sampleIssues := []model.Issue{{ID: "bv-1", Title: "API", Status: model.StatusOpen, Labels: []string{"api"}}}
	for _, tc := range []struct {
		name string
		run  func(ctx RobotContext) error
	}{
		{"robot-label-health", func(ctx RobotContext) error { return handleRobotLabelHealth(ctx, phaseThreeRobotHandlerConfig{}) }},
		{"robot-label-flow", func(ctx RobotContext) error { return handleRobotLabelFlow(ctx, phaseThreeRobotHandlerConfig{}) }},
		{"robot-label-attention", func(ctx RobotContext) error { return handleRobotLabelAttention(ctx, phaseThreeRobotHandlerConfig{}) }},
	} {
		var buf bytes.Buffer
		if err := tc.run(RobotContext{
			Issues:   sampleIssues,
			DataHash: "hash1",
			Stdout:   &buf,
			Encoder:  json.NewEncoder(&buf),
		}); err != nil {
			t.Fatalf("%s handler failed: %v", tc.name, err)
		}
		var live map[string]any
		if err := json.Unmarshal(buf.Bytes(), &live); err != nil {
			t.Fatalf("unmarshal %s output: %v", tc.name, err)
		}
		for _, envKey := range []string{"generated_at", "data_hash", "output_format", "version"} {
			if _, ok := live[envKey]; !ok {
				t.Fatalf("%s live output missing %q: %v", tc.name, envKey, live)
			}
		}
	}
	flowNestedProps := requireNestedSchemaProperties(t, flowProps["flow"], "robot-label-flow flow")
	for _, name := range []string{"labels", "flow_matrix", "dependencies", "critical_paths", "bottleneck_labels", "total_cross_label_deps"} {
		if flowNestedProps[name] == nil {
			t.Fatalf("robot-label-flow nested schema missing %q", name)
		}
	}

	attentionProps := requireRobotSchemaProperties(t, schemas, "robot-label-attention")
	for _, name := range []string{"generated_at", "data_hash", "output_format", "version", "limit", "total_labels", "labels", "usage_hints"} {
		if attentionProps[name] == nil {
			t.Fatalf("robot-label-attention schema missing top-level property %q", name)
		}
	}
	labelsProp, ok := attentionProps["labels"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-label-attention labels has unexpected type %T", attentionProps["labels"])
	}
	labelItemProps := requireNestedSchemaProperties(t, labelsProp["items"], "robot-label-attention label item")
	for _, name := range []string{"rank", "label", "attention_score", "normalized_score", "reason", "open_count", "blocked_count", "stale_count", "pagerank_sum", "velocity_factor"} {
		if labelItemProps[name] == nil {
			t.Fatalf("robot-label-attention label schema missing %q", name)
		}
	}
}

func TestRobotPrioritySchemaMatchesHandlerOutput(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-priority")
	for _, name := range []string{
		"analysis_config", "status", "recommendations", "field_descriptions",
		"filters", "summary", "usage_hints",
	} {
		if properties[name] == nil {
			t.Fatalf("robot-priority schema missing top-level property %q", name)
		}
	}

	filters := requireNestedSchemaProperties(t, properties["filters"], "robot-priority filters")
	for _, name := range []string{"min_confidence", "max_results", "by_label", "by_assignee"} {
		if filters[name] == nil {
			t.Fatalf("robot-priority filters schema missing %q", name)
		}
	}

	summary := requireNestedSchemaProperties(t, properties["summary"], "robot-priority summary")
	for _, name := range []string{"total_issues", "recommendations", "high_confidence"} {
		if summary[name] == nil {
			t.Fatalf("robot-priority summary schema missing %q", name)
		}
	}
}

func TestRobotAlertsSchemaMatchesHandlerOutput(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-alerts")
	for _, name := range []string{"output_format", "version", "alerts", "summary", "usage_hints"} {
		if properties[name] == nil {
			t.Fatalf("robot-alerts schema missing top-level property %q", name)
		}
	}

	alertsProp, ok := properties["alerts"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-alerts alerts has unexpected type %T", properties["alerts"])
	}
	alertItemProps := requireNestedSchemaProperties(t, alertsProp["items"], "robot-alerts alert item")
	for _, name := range []string{"type", "severity", "message", "baseline_value", "current_value", "delta", "detected_at"} {
		if alertItemProps[name] == nil {
			t.Fatalf("robot-alerts alert schema missing %q", name)
		}
	}

	summary := requireNestedSchemaProperties(t, properties["summary"], "robot-alerts summary")
	for _, name := range []string{"total", "critical", "warning", "info"} {
		if summary[name] == nil {
			t.Fatalf("robot-alerts summary schema missing %q", name)
		}
	}
}

func TestRobotRecipesSchemaMatchesHandlerOutput(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-recipes")
	for _, name := range []string{"generated_at", "output_format", "version", "recipes"} {
		if properties[name] == nil {
			t.Fatalf("robot-recipes schema missing top-level property %q", name)
		}
	}
	if properties["data_hash"] != nil {
		t.Fatalf("robot-recipes schema should not require issue data_hash")
	}

	recipesProp, ok := properties["recipes"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-recipes recipes has unexpected type %T", properties["recipes"])
	}
	recipeProps := requireNestedSchemaProperties(t, recipesProp["items"], "robot-recipes recipe item")
	for _, name := range []string{"name", "description", "source"} {
		if recipeProps[name] == nil {
			t.Fatalf("robot-recipes recipe schema missing %q", name)
		}
	}
}

func TestRobotRecipesOutputIncludesEnvelope(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()

	out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-recipes")
	if err != nil {
		t.Fatalf("robot-recipes failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("robot-recipes JSON: %v\n%s", err, out)
	}
	for _, name := range []string{"generated_at", "output_format", "version", "recipes"} {
		if payload[name] == nil {
			t.Fatalf("robot-recipes output missing %q: %#v", name, payload)
		}
	}
	if _, ok := payload["recipes"].([]any); !ok {
		t.Fatalf("robot-recipes recipes has unexpected type %T", payload["recipes"])
	}
}

func TestRobotMetricsSchemaMatchesHandlerOutput(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-metrics")
	for _, name := range []string{"generated_at", "data_hash", "output_format", "version", "timing", "cache", "memory"} {
		if properties[name] == nil {
			t.Fatalf("robot-metrics schema missing top-level property %q", name)
		}
	}

	memoryProps := requireNestedSchemaProperties(t, properties["memory"], "robot-metrics memory")
	for _, name := range []string{"heap_alloc_mb", "heap_sys_mb", "heap_objects_k", "gc_cycles", "gc_pause_ms", "goroutine_count"} {
		if memoryProps[name] == nil {
			t.Fatalf("robot-metrics memory schema missing %q", name)
		}
	}

	timingProp, ok := properties["timing"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-metrics timing has unexpected type %T", properties["timing"])
	}
	timingProps := requireNestedSchemaProperties(t, timingProp["items"], "robot-metrics timing item")
	for _, name := range []string{"name", "count", "total_ms", "avg_ms", "max_ms", "min_ms"} {
		if timingProps[name] == nil {
			t.Fatalf("robot-metrics timing schema missing %q", name)
		}
	}

	cacheProp, ok := properties["cache"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-metrics cache has unexpected type %T", properties["cache"])
	}
	cacheProps := requireNestedSchemaProperties(t, cacheProp["items"], "robot-metrics cache item")
	for _, name := range []string{"name", "hits", "misses", "total", "hit_rate"} {
		if cacheProps[name] == nil {
			t.Fatalf("robot-metrics cache schema missing %q", name)
		}
	}
}

func TestRobotMetricsOutputIncludesEnvelope(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()
	writeTestBeadsFixture(t, tmpDir)

	out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-metrics")
	if err != nil {
		t.Fatalf("robot-metrics failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("robot-metrics JSON: %v\n%s", err, out)
	}
	for _, name := range []string{"generated_at", "data_hash", "output_format", "version", "memory"} {
		if payload[name] == nil {
			t.Fatalf("robot-metrics output missing %q: %#v", name, payload)
		}
	}
	if _, ok := payload["memory"].(map[string]any); !ok {
		t.Fatalf("robot-metrics memory has unexpected type %T", payload["memory"])
	}
}

func TestRobotSprintSchemasMatchHandlerOutputs(t *testing.T) {
	schemas := generateRobotSchemas()

	listProps := requireRobotSchemaProperties(t, schemas, "robot-sprint-list")
	for _, name := range []string{"output_format", "version", "sprint_count", "sprints"} {
		if listProps[name] == nil {
			t.Fatalf("robot-sprint-list schema missing top-level property %q", name)
		}
	}
	sprintsProp, ok := listProps["sprints"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-sprint-list sprints has unexpected type %T", listProps["sprints"])
	}
	sprintItemProps := requireNestedSchemaProperties(t, sprintsProp["items"], "robot-sprint-list sprint item")
	for _, name := range []string{"id", "name", "start_date", "end_date", "bead_ids", "velocity_target"} {
		if sprintItemProps[name] == nil {
			t.Fatalf("robot-sprint-list sprint schema missing %q", name)
		}
	}

	showProps := requireRobotSchemaProperties(t, schemas, "robot-sprint-show")
	for _, name := range []string{"output_format", "version", "sprint"} {
		if showProps[name] == nil {
			t.Fatalf("robot-sprint-show schema missing top-level property %q", name)
		}
	}
	showSprintProps := requireNestedSchemaProperties(t, showProps["sprint"], "robot-sprint-show sprint")
	for _, name := range []string{"id", "name", "start_date", "end_date", "bead_ids", "velocity_target"} {
		if showSprintProps[name] == nil {
			t.Fatalf("robot-sprint-show sprint schema missing %q", name)
		}
	}
}

func TestRobotCapacitySchemaMatchesHandlerOutput(t *testing.T) {
	schemas := generateRobotSchemas()
	properties := requireRobotSchemaProperties(t, schemas, "robot-capacity")
	for _, name := range []string{
		"output_format", "version", "agents", "label", "open_issue_count",
		"total_minutes", "total_days", "serial_minutes", "parallel_minutes",
		"parallelizable_pct", "estimated_days", "critical_path_length",
		"critical_path", "actionable_count", "actionable", "bottlenecks",
	} {
		if properties[name] == nil {
			t.Fatalf("robot-capacity schema missing top-level property %q", name)
		}
	}

	bottlenecksProp, ok := properties["bottlenecks"].(map[string]interface{})
	if !ok {
		t.Fatalf("robot-capacity bottlenecks has unexpected type %T", properties["bottlenecks"])
	}
	bottleneckProps := requireNestedSchemaProperties(t, bottlenecksProp["items"], "robot-capacity bottleneck item")
	for _, name := range []string{"id", "title", "blocks_count", "blocks"} {
		if bottleneckProps[name] == nil {
			t.Fatalf("robot-capacity bottleneck schema missing %q", name)
		}
	}
}

func requireRobotSchemaProperties(t *testing.T, schemas RobotSchemas, command string) map[string]interface{} {
	t.Helper()
	schema := schemas.Commands[command]
	properties, ok := schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("%s properties has unexpected type %T", command, schema["properties"])
	}
	return properties
}

func requireNestedSchemaProperties(t *testing.T, schema interface{}, name string) map[string]interface{} {
	t.Helper()
	schemaMap, ok := schema.(map[string]interface{})
	if !ok {
		t.Fatalf("%s schema has unexpected type %T", name, schema)
	}
	properties, ok := schemaMap["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("%s properties has unexpected type %T", name, schemaMap["properties"])
	}
	return properties
}

func TestModifierFlagValidation(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()

	tests := []struct {
		name         string
		args         []string
		wantMessages []string
	}{
		{
			name: "robot diff requires diff since",
			args: []string{"--robot-diff"},
			wantMessages: []string{
				"Error: --robot-diff requires --diff-since",
				"Try one of:",
				"`bv robot-diff HEAD~1 --json`",
				"`bv --robot-diff --diff-since HEAD~1 --format json`",
			},
		},
		{
			name: "robot search requires search query",
			args: []string{"robot-search", "--json"},
			wantMessages: []string{
				"Error: --robot-search requires --search",
				"Try one of:",
				"`bv robot-search \"login oauth\" --json`",
				"`bv --search \"login oauth\" --robot-search --format json`",
			},
		},
		{
			name: "graph format requires graph command",
			args: []string{"--graph-format", "mermaid"},
			wantMessages: []string{
				"Error: --graph-format requires --robot-graph",
				"Try: `bv robot-graph mermaid --json`.",
			},
		},
		{
			name: "robot drift requires check drift",
			args: []string{"--robot-drift"},
			wantMessages: []string{
				"Error: --robot-drift requires --check-drift",
				"Try: `bv --check-drift --robot-drift --format json`.",
			},
		},
		{
			name: "schema command requires robot schema",
			args: []string{"--schema-command", "robot-triage"},
			wantMessages: []string{
				"Error: --schema-command requires --robot-schema",
				"Try: `bv robot-schema triage --json`.",
			},
		},
		{
			name: "watch export requires export pages",
			args: []string{"--watch-export"},
			wantMessages: []string{
				"Error: --watch-export requires --export-pages",
				"Try: `bv --export-pages ./bv-pages --watch-export`.",
			},
		},
		{
			name: "history since requires history mode",
			args: []string{"--history-since", "30 days ago"},
			wantMessages: []string{
				"Error: --history-since requires one of --robot-history, --bead-history, --robot-causality or --robot-commit",
				"Try: `bv robot-history --history-since \"30 days ago\" --json`.",
			},
		},
		{
			name: "capacity agents requires robot capacity",
			args: []string{"--agents", "3"},
			wantMessages: []string{
				"Error: --agents requires --robot-capacity",
				"Try: `bv robot-capacity --agents 3 --json`.",
			},
		},
		{
			// #211: the label filter points at --label for other commands.
			name: "robot by label requires robot priority",
			args: []string{"--robot-by-label", "backend"},
			wantMessages: []string{
				"Error: --robot-by-label requires --robot-priority",
				"Try one of:",
				"`bv robot-priority --robot-by-label backend --json`",
				"`bv robot-triage --label backend --json`",
			},
		},
		{
			// #211: the assignee hint must show the assignee flag, not the label flag.
			name: "robot by assignee requires robot priority",
			args: []string{"--robot-by-assignee", "alice"},
			wantMessages: []string{
				"Error: --robot-by-assignee requires --robot-priority",
				"Try: `bv robot-priority --robot-by-assignee alice --json`.",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, err := runCommandWithTimeout(t, tmpDir, exe, tt.args...)
			if err == nil {
				t.Fatalf("expected %v to fail, got success\nstdout:\n%s\nstderr:\n%s", tt.args, stdout, stderr)
			}

			exitErr, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("expected ExitError for %v, got %T", tt.args, err)
			}
			if exitErr.ExitCode() != 1 {
				t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", exitErr.ExitCode(), stdout, stderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout for %v, got:\n%s", tt.args, stdout)
			}
			for _, want := range tt.wantMessages {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr missing %q\nfull stderr:\n%s", want, stderr)
				}
			}
		})
	}
}

// mustApplyRecipe runs the CLI's single recipe entry point (applyRecipe, which
// wires analyzer/triage metrics into recipe.Apply) and fails the test on error.
func mustApplyRecipe(t *testing.T, issues []model.Issue, r *recipe.Recipe) []model.Issue {
	t.Helper()
	got, err := applyRecipe(issues, r)
	if err != nil {
		t.Fatalf("applyRecipe: %v", err)
	}
	return got
}

// The per-filter and per-sort-field semantics are covered in pkg/recipe
// (apply_test.go); this proves the CLI path routes every FilterConfig field,
// the sort chain and view.max_items through that one engine.
func TestApplyRecipe_FiltersSortAndLimitThroughSharedEngine(t *testing.T) {
	// Own the relative-date clock instead of inheriting a packaging epoch.
	now := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	t.Setenv("SOURCE_DATE_EPOCH", strconv.FormatInt(now.Unix(), 10))
	issues := []model.Issue{
		{ID: "A", Title: "Root", Status: model.StatusOpen, Priority: 2, CreatedAt: now, UpdatedAt: now},
		{ID: "B", Title: "Blocked by A", Status: model.StatusOpen, Priority: 0, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
			Dependencies: []*model.Dependency{{DependsOnID: "A", Type: model.DepBlocks}}},
		{ID: "C", Title: "Login endpoint", Status: model.StatusClosed, Priority: 1, Labels: []string{"backend", "p0"},
			CreatedAt: now.Add(-72 * time.Hour), UpdatedAt: now.Add(-72 * time.Hour)},
	}

	r := &recipe.Recipe{Filters: recipe.FilterConfig{Actionable: ptrBool(true)}}
	// Closed records are not ready work, even without an explicit status filter.
	requireIssueIDs(t, mustApplyRecipe(t, issues, r), "A")
	r = &recipe.Recipe{Filters: recipe.FilterConfig{Status: []string{"open"}, HasBlockers: ptrBool(true)}}
	requireIssueIDs(t, mustApplyRecipe(t, issues, r), "B")
	r = &recipe.Recipe{Filters: recipe.FilterConfig{Priority: []int{1, 2}, TitleContains: "login", Tags: []string{"BACKEND"}, IDPrefix: "C"}}
	requireIssueIDs(t, mustApplyRecipe(t, issues, r), "C")
	r = &recipe.Recipe{Filters: recipe.FilterConfig{CreatedBefore: "1d", UpdatedBefore: "1d"}}
	requireIssueIDs(t, mustApplyRecipe(t, issues, r), "C")
	r = &recipe.Recipe{Filters: recipe.FilterConfig{CreatedAfter: "1d", UpdatedAfter: "1d", ExcludeTags: []string{"P0"}}}
	requireIssueIDs(t, mustApplyRecipe(t, issues, r), "A", "B")

	// Sort chain and max_items go through the same call.
	r = &recipe.Recipe{Sort: recipe.SortConfig{Field: "priority", Secondary: &recipe.SortConfig{Field: "id"}}, View: recipe.ViewConfig{MaxItems: 2}}
	requireIssueIDs(t, mustApplyRecipe(t, issues, r), "B", "C")
	r = &recipe.Recipe{Sort: recipe.SortConfig{Field: "created"}} // dates default newest-first
	requireIssueIDs(t, mustApplyRecipe(t, issues, r), "A", "B", "C")

	// The caller's slice is never reordered or truncated.
	requireIssueIDs(t, issues, "A", "B", "C")

	// A nil recipe passes issues through untouched.
	if got, err := applyRecipe(issues, nil); err != nil || len(got) != len(issues) {
		t.Fatalf("applyRecipe(nil) = %d issues, %v", len(got), err)
	}

	// A malformed time filter is an error naming the field, never a silently skipped filter.
	r = &recipe.Recipe{Name: "bad", Filters: recipe.FilterConfig{UpdatedAfter: "whenever"}}
	if _, err := applyRecipe(issues, r); err == nil || !strings.Contains(err.Error(), "filters.updated_after") {
		t.Fatalf("applyRecipe(bad) error = %v, want filters.updated_after named", err)
	}
}

// Metric sorts need real scores: applyRecipe must run the analyzer for
// pagerank/betweenness and compute triage scores for triage, on the same
// issue set the robot handlers see.
func TestApplyRecipe_MetricSortsUseAnalyzerAndTriage(t *testing.T) {
	blocks := func(on string) []*model.Dependency {
		return []*model.Dependency{{DependsOnID: on, Type: model.DepBlocks}}
	}
	// root blocks mid blocks leaf; solo is independent; done is closed.
	issues := []model.Issue{
		{ID: "leaf", Title: "Leaf", Status: model.StatusOpen, Priority: 1, Dependencies: blocks("mid")},
		{ID: "solo", Title: "Solo", Status: model.StatusOpen, Priority: 0},
		{ID: "root", Title: "Root", Status: model.StatusOpen, Priority: 3},
		{ID: "mid", Title: "Mid", Status: model.StatusOpen, Priority: 2, Dependencies: blocks("root")},
		{ID: "done", Title: "Done", Status: model.StatusClosed, Priority: 0},
	}

	stats := analysis.NewAnalyzer(issues).AnalyzeAsync(context.Background())
	stats.WaitForPhase2()
	if stats.GetPageRankScore("root") <= stats.GetPageRankScore("leaf") {
		t.Fatalf("fixture has no PageRank gradient: root=%v leaf=%v", stats.GetPageRankScore("root"), stats.GetPageRankScore("leaf"))
	}

	r := &recipe.Recipe{
		Name:    "pagerank-desc",
		Filters: recipe.FilterConfig{Status: []string{"open"}},
		Sort:    recipe.SortConfig{Field: "pagerank", Direction: "desc", Secondary: &recipe.SortConfig{Field: "priority"}},
	}
	got := mustApplyRecipe(t, issues, r)
	if len(got) != 4 || got[0].ID != "root" {
		t.Fatalf("pagerank order = %v, want root first and the closed issue gone", issueIDs(got))
	}
	for i := 1; i < len(got); i++ {
		prev, cur := stats.GetPageRankScore(got[i-1].ID), stats.GetPageRankScore(got[i].ID)
		if prev < cur {
			t.Fatalf("not in descending PageRank order at %d: %v", i, issueIDs(got))
		}
		if prev == cur && got[i-1].Priority > got[i].Priority {
			t.Fatalf("secondary priority sort not applied on PageRank tie: %v", issueIDs(got))
		}
	}

	// mid is the only node on the root->leaf path, so it has the top betweenness;
	// the rest tie at 0 and fall through to natural ID order.
	r = &recipe.Recipe{Name: "bottleneck", Filters: recipe.FilterConfig{Status: []string{"open"}}, Sort: recipe.SortConfig{Field: "betweenness"}}
	requireIssueIDs(t, mustApplyRecipe(t, issues, r), "mid", "leaf", "root", "solo")

	// Triage order equals the analysis package's own triage ranking.
	open := issues[:4]
	var want []string
	for _, ts := range analysis.ComputeTriageScores(open) {
		want = append(want, ts.IssueID)
	}
	if len(want) != 4 {
		t.Fatalf("ComputeTriageScores returned %d scores for 4 open issues", len(want))
	}
	r = &recipe.Recipe{Name: "triage-desc", Sort: recipe.SortConfig{Field: "triage"}}
	requireIssueIDs(t, mustApplyRecipe(t, open, r), want...)
}

func issueIDs(issues []model.Issue) []string {
	ids := make([]string, 0, len(issues))
	for _, issue := range issues {
		ids = append(ids, issue.ID)
	}
	return ids
}

func TestScopeLoadedIssuesKeepsFullSourceMetricContext(t *testing.T) {
	issues := []model.Issue{
		{ID: "a", Status: model.StatusOpen, SourceRepo: "selected", Labels: []string{"focus"}},
		{ID: "z", Status: model.StatusOpen, SourceRepo: "selected", Labels: []string{"focus"}},
		{ID: "outside", Status: model.StatusOpen, SourceRepo: "other", Dependencies: []*model.Dependency{
			{IssueID: "outside", DependsOnID: "z", Type: model.DepBlocks},
		}},
	}
	r := &recipe.Recipe{Name: "impact", Sort: recipe.SortConfig{Field: "pagerank"}, View: recipe.ViewConfig{MaxItems: 1}}
	ctx := RobotContext{Issues: issues, Repo: "selected", LabelScope: "focus", Readiness: model.NewReadinessIndex(issues)}
	got, err := scopeLoadedIssues(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	// With the hidden dependent dropped before ranking, a and z tie and the
	// ID tie-break incorrectly keeps a. Real full-source PageRank keeps z.
	requireIssueIDs(t, got.Issues, "z")
	if got.DataHash != analysis.ComputeDataHash(issues[:2]) || got.DataHashMatchesIssues {
		t.Fatalf("scope lost its pre-recipe hash: %+v", got)
	}
	if got.LabelContext == nil || got.LabelContext.Label != "focus" {
		t.Fatal("missing label context")
	}
	requireIssueIDs(t, ctx.Issues, "a", "z", "outside")
	// Reuse the prior dispatch context with a newly loaded source. Old
	// candidate membership and label health must not survive an empty scope.
	got.Issues = issues[2:]
	got.Readiness = model.NewReadinessIndex(got.Issues)
	got.DataHash = ""
	empty, err := scopeLoadedIssues(got, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Issues) != 0 || len(empty.CandidateIDs) != 0 || empty.LabelContext != nil {
		t.Fatalf("empty reload retained old scope: %+v", empty)
	}
}

func TestWorkspaceUIReloadPreservesScopeAndRefreshesAuthority(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, ".bv", "workspace.yaml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	writeConfig := func(webPath string) {
		t.Helper()
		config := fmt.Sprintf("repos:\n  - path: api\n    prefix: api-\n  - path: %s\n    prefix: web-\n", webPath)
		if err := os.WriteFile(configPath, []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeIssues := func(repo string, issues []model.Issue, corrupt bool) {
		t.Helper()
		path := filepath.Join(root, repo, ".beads", "issues.jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		var data bytes.Buffer
		for _, issue := range issues {
			if issue.IssueType == "" {
				issue.IssueType = model.TypeTask
			}
			if err := json.NewEncoder(&data).Encode(issue); err != nil {
				t.Fatal(err)
			}
		}
		if corrupt {
			data.WriteString("{invalid\n")
		}
		if err := os.WriteFile(path, data.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	api := []model.Issue{
		{ID: "blocked", Title: "External prerequisite", Status: model.StatusOpen, Labels: []string{"focus"},
			Dependencies: []*model.Dependency{{IssueID: "blocked", DependsOnID: "web-gate", Type: model.DepBlocks}}},
		{ID: "ready", Title: "Resolved prerequisites", Status: model.StatusOpen, Labels: []string{"focus"},
			Dependencies: []*model.Dependency{
				{IssueID: "ready", DependsOnID: "gone", Type: model.DepBlocks},
				{IssueID: "ready", DependsOnID: "context", Type: model.DepBlocks},
			}},
		{ID: "context", Title: "Label neighbor", Status: model.StatusClosed},
		{ID: "outside", Title: "Outside label scope", Status: model.StatusOpen},
		{ID: "gone", Title: "Deleted prerequisite", Status: model.StatusTombstone},
	}
	web := []model.Issue{{ID: "gate", Title: "Hidden repository prerequisite", Status: model.StatusOpen}}
	writeConfig("web")
	writeIssues("api", api, false)
	writeIssues("web", web, false)
	// Process-wide selectors must not override an explicitly configured source.
	t.Setenv("BEADS_DIR", filepath.Join(root, "unrelated", ".beads"))
	t.Setenv("BEADS_DB", filepath.Join(root, "unrelated", "beads.db"))
	reload := func() ui.SourceReloadResult {
		t.Helper()
		got, err := reloadWorkspaceForUI(context.Background(), configPath, "focus", "api")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := reload()
	if len(got.Issues) != 3 || !reflect.DeepEqual(got.CandidateIDs, map[string]bool{"api-blocked": true, "api-ready": true}) {
		t.Fatalf("CLI repo/label scope or label context changed on reload: %+v", got)
	}
	for _, issue := range got.Issues {
		if issue.SourceRepo != "api" || issue.Origin == nil || issue.Origin.LocalID != strings.TrimPrefix(issue.ID, "api-") {
			t.Fatalf("reload lost source-local identity: %+v", issue)
		}
	}
	if got.Authority.Ready("api-blocked", time.Now()) || !got.Authority.Ready("api-ready", time.Now()) {
		t.Fatal("filtered reload lost hidden cross-repository blockers or resolved tombstones")
	}
	if got.Workspace == nil || !got.Workspace.Enabled || got.Workspace.RepoCount != 2 || got.Workspace.FailedCount != 0 || got.Workspace.TotalIssues != 5 {
		t.Fatalf("workspace summary differs from full source: %+v", got.Workspace)
	}
	web[0].Status = model.StatusClosed
	writeIssues("web", web, false)
	got = reload()
	if !got.Authority.Ready("api-blocked", time.Now()) {
		t.Fatal("refresh retained the old state of a hidden repository prerequisite")
	}
	api[1].Labels = nil
	api = append(api, model.Issue{ID: "new", Title: "New selected issue", Status: model.StatusOpen, Labels: []string{"focus"}})
	writeIssues("api", api, false)
	got = reload()
	if !reflect.DeepEqual(got.CandidateIDs, map[string]bool{"api-blocked": true, "api-new": true}) {
		t.Fatalf("reload retained stale label membership: %+v", got.CandidateIDs)
	}
	writeConfig("missing")
	got = reload()
	if got.Workspace.FailedCount != 1 || len(got.Warnings) == 0 || got.Authority.DependencyState("api-blocked") != model.DependenciesUnknown {
		t.Fatalf("partial reload concealed missing authority: %+v", got)
	}
	for _, issue := range got.Issues {
		if issue.Origin == nil || issue.Origin.ReadOnlyReason != "source authority is incomplete or stale" {
			t.Fatalf("partial workspace retained writable source authority: %+v", issue.Origin)
		}
	}
	writeConfig("web")
	writeIssues("api", api, true)
	got = reload()
	if len(got.Warnings) == 0 || got.Workspace.FailedCount != 0 || len(got.Issues) == 0 {
		t.Fatalf("parse loss did not preserve useful data and diagnostics: %+v", got)
	}
	for _, issue := range got.Issues {
		if issue.Origin.ReadOnlyReason != "source authority is incomplete or stale" {
			t.Fatal("parse loss retained writable source authority")
		}
	}
	writeIssues("api", api, false)
	empty, err := reloadWorkspaceForUI(context.Background(), configPath, "no-such-label", "api")
	if err != nil || len(empty.Issues) != 0 || empty.CandidateIDs == nil || len(empty.CandidateIDs) != 0 || empty.Authority == nil {
		t.Fatalf("successful empty selection was confused with a failed source: %+v, %v", empty, err)
	}
	if err := os.WriteFile(configPath, []byte("repos:\n  - path: nonexistent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	failed, err := reloadWorkspaceForUI(context.Background(), configPath, "focus", "api")
	if err == nil || failed.Issues != nil || failed.Authority != nil || failed.Workspace != nil {
		t.Fatalf("failed workspace reload claimed to be a fresh empty source: %+v, %v", failed, err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	failed, err = reloadWorkspaceForUI(cancelled, configPath, "focus", "api")
	if err != context.Canceled || failed.Authority != nil || failed.Issues != nil {
		t.Fatalf("cancelled reload returned source authority: %+v, %v", failed, err)
	}
}

func TestFormatCycle(t *testing.T) {
	requireString(t, formatCycle(nil), "(empty)")
	c := []string{"X", "Y", "Z"}
	want := "X → Y → Z → X"
	requireString(t, formatCycle(c), want)
}

func ptrBool(b bool) *bool { return &b }

func requireIssueIDs(t *testing.T, issues []model.Issue, want ...string) {
	t.Helper()
	if len(issues) != len(want) {
		t.Fatalf("issue count = %d, want %d; issues=%#v", len(issues), len(want), issues)
	}
	for i := range want {
		if strings.Compare(issues[i].ID, want[i]) != 0 {
			t.Fatalf("issue[%d].ID = %q, want %q; issues=%#v", i, issues[i].ID, want[i], issues)
		}
	}
}

func requireString(t *testing.T, got, want string) {
	t.Helper()
	if strings.Compare(got, want) != 0 {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func requireContainsString(t *testing.T, got []string, want string) {
	t.Helper()
	for _, value := range got {
		if strings.Compare(value, want) == 0 {
			return
		}
	}
	t.Fatalf("%#v does not contain %q", got, want)
}

func requireArgs(t *testing.T, got, want []string) {
	t.Helper()
	gotJoined := strings.Join(got, "\x00")
	wantJoined := strings.Join(want, "\x00")
	if strings.Compare(gotJoined, wantJoined) != 0 {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
}

func writeTestBeadsFixture(t *testing.T, dir string) {
	t.Helper()

	beads := `{"id":"A","title":"Root","status":"open","priority":1,"issue_type":"task","labels":["backend"]}
{"id":"B","title":"Blocked","status":"blocked","priority":2,"issue_type":"task","labels":["backend"],"dependencies":[{"depends_on_id":"A","type":"blocks"}]}
{"id":"C","title":"UI","status":"open","priority":2,"issue_type":"task","labels":["frontend"]}`

	if err := os.WriteFile(filepath.Join(dir, ".beads.jsonl"), []byte(beads), 0o644); err != nil {
		t.Fatalf("write beads file: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".beads"), 0o755); err != nil {
		t.Fatalf("mkdir .beads: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".beads", "beads.jsonl"), []byte(beads), 0o644); err != nil {
		t.Fatalf("write beads dir: %v", err)
	}
}

func writeIssueJSONL(t *testing.T, path, id string) {
	t.Helper()
	content := `{"id":"` + id + `","title":"` + id + `","status":"open","issue_type":"task"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write issue JSONL: %v", err)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not find go.mod above %s", dir)
		}
		dir = parent
	}
}

func TestIssuesFingerprintDetectsContentChangesOrderIndependently(t *testing.T) {
	t1 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC)
	base := []model.Issue{
		{ID: "A", Status: model.StatusOpen, UpdatedAt: t1},
		{ID: "B", Status: model.StatusInProgress, UpdatedAt: t1},
	}
	// Reordering the same content must not change the fingerprint (#159).
	reordered := []model.Issue{base[1], base[0]}
	if issuesFingerprint(base) != issuesFingerprint(reordered) {
		t.Fatalf("fingerprint must be order-independent")
	}
	// A status change must change the fingerprint.
	statusChanged := []model.Issue{
		{ID: "A", Status: model.StatusClosed, UpdatedAt: t1},
		{ID: "B", Status: model.StatusInProgress, UpdatedAt: t1},
	}
	if issuesFingerprint(base) == issuesFingerprint(statusChanged) {
		t.Fatalf("fingerprint must change when an issue's status changes")
	}
	// An updated_at change must change the fingerprint.
	timeChanged := []model.Issue{
		{ID: "A", Status: model.StatusOpen, UpdatedAt: t2},
		{ID: "B", Status: model.StatusInProgress, UpdatedAt: t1},
	}
	if issuesFingerprint(base) == issuesFingerprint(timeChanged) {
		t.Fatalf("fingerprint must change when an issue's updated_at changes")
	}
	// A title change with NO updated_at bump must still change the fingerprint —
	// the previous id/status/updated_at-only fingerprint missed this (#159).
	titleChanged := []model.Issue{
		{ID: "A", Title: "renamed", Status: model.StatusOpen, UpdatedAt: t1},
		{ID: "B", Status: model.StatusInProgress, UpdatedAt: t1},
	}
	if issuesFingerprint(base) == issuesFingerprint(titleChanged) {
		t.Fatalf("fingerprint must change when a title changes without an updated_at bump")
	}
	// A dependency change with no updated_at bump must also be detected.
	depChanged := []model.Issue{
		{ID: "A", Status: model.StatusOpen, UpdatedAt: t1,
			Dependencies: []*model.Dependency{{DependsOnID: "B", Type: model.DepBlocks}}},
		{ID: "B", Status: model.StatusInProgress, UpdatedAt: t1},
	}
	if issuesFingerprint(base) == issuesFingerprint(depChanged) {
		t.Fatalf("fingerprint must change when a dependency changes without an updated_at bump")
	}
	// Metadata can move an identical issue set to another live tracker, or
	// revoke writable authority, without changing serialized issue content.
	withOrigin := []model.Issue{{ID: "A", Status: model.StatusOpen, Origin: &model.IssueOrigin{
		LocalID: "local-A", Database: "/tracker/first.db", Tracker: "br", SupportsClaim: true,
	}}}
	copyOrigin := withOrigin[0].Clone()
	if issuesFingerprint(withOrigin) != issuesFingerprint([]model.Issue{copyOrigin}) {
		t.Fatal("equivalent origin values must not depend on pointer identity")
	}
	copyOrigin.Origin.Database = "/tracker/second.db"
	if issuesFingerprint(withOrigin) == issuesFingerprint([]model.Issue{copyOrigin}) {
		t.Fatal("fingerprint must change when identical issues acquire a different tracker route")
	}
	copyOrigin = withOrigin[0].Clone()
	copyOrigin.Origin.ReadOnlyReason = "source authority is incomplete or stale"
	if issuesFingerprint(withOrigin) == issuesFingerprint([]model.Issue{copyOrigin}) {
		t.Fatal("fingerprint must change when a source becomes read-only")
	}
	copyOrigin = withOrigin[0].Clone()
	copyOrigin.Origin.SupportsClaim = false
	if issuesFingerprint(withOrigin) == issuesFingerprint([]model.Issue{copyOrigin}) {
		t.Fatal("fingerprint must change when installed tracker claim support changes")
	}
	copyOrigin.Origin = nil
	if issuesFingerprint(withOrigin) == issuesFingerprint([]model.Issue{copyOrigin}) {
		t.Fatal("fingerprint must change when a live tracker route disappears")
	}
}

func TestRobotRegistry_TotalContract(t *testing.T) {
	configured := configuredPrimaryRobotFlagNames()
	primary := primaryRobotFlagNames()
	docs := robotCommandDocs()
	schemas := generateRobotSchemas()
	ttyCanonical := agents.CanonicalRobotFlagNames()

	if !reflect.DeepEqual(configured, ttyCanonical) {
		t.Fatalf("agents.CanonicalRobotFlagNames() drifted from RobotRegistry.PrimaryRobotFlagNames():\ngot  %v\nwant %v", ttyCanonical, configured)
	}

	for name := range primary {
		if _, ok := docs[name]; !ok {
			t.Errorf("primary robot command %q missing from robotCommandDocs()", name)
		}
		if schemas.Commands[name] == nil {
			t.Errorf("primary robot command %q missing from RobotSchemas.Commands", name)
		}
	}
	for name := range docs {
		if !primary[name] {
			t.Errorf("documented robot command %q missing from primaryRobotFlagNames()", name)
		}
		if schemas.Commands[name] == nil {
			t.Errorf("documented robot command %q missing from RobotSchemas.Commands", name)
		}
	}
	for _, mustHave := range []string{
		"robot-triage",
		"robot-plan",
		"robot-priority",
		"robot-insights",
		"robot-alerts",
		"robot-drift",
		"robot-capacity",
		"bead-history",
		"robot-explain-correlation",
		"robot-confirm-correlation",
		"robot-reject-correlation",
		"robot-ignore-correlation",
		"robot-correlation-stats",
		"robot-commit",
		"robot-cass",
	} {
		if !primary[mustHave] {
			t.Errorf("must-have command %q missing from primaryRobotFlagNames()", mustHave)
		}
		if _, ok := docs[mustHave]; !ok {
			t.Errorf("must-have command %q missing from robotCommandDocs()", mustHave)
		}
		if schemas.Commands[mustHave] == nil {
			t.Errorf("must-have command %q missing from RobotSchemas.Commands", mustHave)
		}
	}

	// Live round-trip CLI schema conformance across all 44 registered primary
	// robot commands against a seeded git + beads + sprint + baseline workspace.
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	srcDir := filepath.Join(tmpDir, "src")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = tmpDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init", "-b", "main")
	issuesJSONL := strings.Join([]string{
		`{"id":"bv-1","title":"Auth login pipeline","description":"Implement OAuth2 login flow","status":"open","priority":1,"issue_type":"task","labels":["auth"],"estimated_minutes":60,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"bv-2","title":"Session refresh handler","description":"Depends on bv-1","status":"open","priority":2,"issue_type":"task","labels":["auth"],"estimated_minutes":45,"dependencies":[{"issue_id":"bv-2","depends_on_id":"bv-1","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"bv-3","title":"Initial bootstrap","status":"closed","priority":2,"issue_type":"task","labels":["infra"],"estimated_minutes":30,"created_at":"2025-12-28T00:00:00Z","updated_at":"2025-12-29T00:00:00Z","closed_at":"2025-12-29T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	sprintJSONL := `{"id":"sprint-1","name":"Sprint 1","start_date":"2026-01-01T00:00:00Z","end_date":"2026-01-08T00:00:00Z","bead_ids":["bv-1","bv-2"]}` + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "sprints.jsonl"), []byte(sprintJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "app.go"), []byte("package src\nfunc App() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "chore: initial repo seed")

	if err := os.WriteFile(filepath.Join(srcDir, "app.go"), []byte("package src\nfunc App() { Auth() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "lib.go"), []byte("package src\nfunc Auth() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "feat(auth): implement bv-1 OAuth login")
	headSHA := runGit("rev-parse", "HEAD")

	t.Setenv("SOURCE_DATE_EPOCH", "1767312000") // 2026-01-02T00:00:00Z

	if out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--save-baseline", "contract-baseline"); err != nil {
		t.Fatalf("--save-baseline failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr)
	}

	schemaStdout, schemaStderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-schema")
	if err != nil {
		t.Fatalf("--robot-schema failed: %v\nstdout:\n%s\nstderr:\n%s", err, schemaStdout, schemaStderr)
	}
	var liveSchemas struct {
		Envelope map[string]any            `json:"envelope"`
		Commands map[string]map[string]any `json:"commands"`
	}
	if err := json.Unmarshal([]byte(schemaStdout), &liveSchemas); err != nil {
		t.Fatalf("unmarshal live --robot-schema failed: %v", err)
	}

	invocations := map[string][]string{
		"robot-help":                {"--robot-help", "--format", "json"},
		"robot-capabilities":        {"--robot-capabilities"},
		"robot-docs":                {"--robot-docs", "guide"},
		"robot-schema":              {"--robot-schema"},
		"robot-recipes":             {"--robot-recipes"},
		"robot-metrics":             {"--robot-metrics"},
		"robot-plan":                {"--robot-plan"},
		"robot-priority":            {"--robot-priority"},
		"robot-alerts":              {"--robot-alerts"},
		"robot-drift":               {"--robot-drift", "--check-drift"},
		"robot-suggest":             {"--robot-suggest"},
		"robot-burndown":            {"--robot-burndown", "sprint-1"},
		"robot-forecast":            {"--robot-forecast", "all"},
		"robot-sprint-list":         {"--robot-sprint-list"},
		"robot-graph":               {"--robot-graph"},
		"robot-search":              {"--robot-search", "--search", "auth"},
		"robot-diff":                {"--robot-diff", "--diff-since", "HEAD~1"},
		"robot-insights":            {"--robot-insights"},
		"robot-next":                {"--robot-next"},
		"robot-triage":              {"--robot-triage"},
		"robot-triage-by-track":     {"--robot-triage-by-track"},
		"robot-triage-by-label":     {"--robot-triage-by-label"},
		"robot-history":             {"--robot-history"},
		"bead-history":              {"--bead-history", "bv-1"},
		"robot-correlation-stats":   {"--robot-correlation-stats"},
		"robot-explain-correlation": {"--robot-explain-correlation", headSHA + ":bv-1"},
		"robot-confirm-correlation": {"--robot-confirm-correlation", headSHA + ":bv-1"},
		"robot-reject-correlation":  {"--robot-reject-correlation", headSHA + ":bv-1"},
		"robot-ignore-correlation":  {"--robot-ignore-correlation", headSHA + ":bv-1"},
		"robot-label-health":        {"--robot-label-health"},
		"robot-label-flow":          {"--robot-label-flow"},
		"robot-label-attention":     {"--robot-label-attention"},
		"robot-orphans":             {"--robot-orphans"},
		"robot-file-beads":          {"--robot-file-beads", "src/app.go"},
		"robot-commit":              {"--robot-commit", headSHA},
		"robot-file-hotspots":       {"--robot-file-hotspots"},
		"robot-impact":              {"--robot-impact", "src/app.go"},
		"robot-file-relations":      {"--robot-file-relations", "src/app.go"},
		"robot-related":             {"--robot-related", "bv-1"},
		"robot-blocker-chain":       {"--robot-blocker-chain", "bv-2"},
		"robot-whatif":              {"--robot-whatif", "bv-1"},
		"robot-check-dep":           {"--robot-check-dep", "bv-1:bv-2,remove:bv-2:bv-1"},
		"robot-cass":                {"--robot-cass", "bv-1"},
		"robot-impact-network":      {"--robot-impact-network", "bv-1"},
		"robot-causality":           {"--robot-causality", "bv-1"},
		"robot-sprint-show":         {"--robot-sprint-show", "sprint-1"},
		"robot-capacity":            {"--robot-capacity"},
	}

	sortedNames := append([]string(nil), configured...)
	sort.Strings(sortedNames)
	for _, cmdName := range sortedNames {
		args, ok := invocations[cmdName]
		if !ok {
			t.Fatalf("TestRobotRegistry_TotalContract missing live CLI invocation for registered command %q", cmdName)
		}
		cmdSchema := liveSchemas.Commands[cmdName]
		if cmdSchema == nil {
			t.Fatalf("live --robot-schema missing command %q", cmdName)
		}
		out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, args...)
		if err != nil {
			t.Fatalf("live invocation %v (%s) failed: %v\nstdout:\n%s\nstderr:\n%s", args, cmdName, err, out, stderr)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("live invocation %v (%s) did not emit valid JSON object: %v\nstdout:\n%s", args, cmdName, err, out)
		}
		validateJSONObjectAgainstSchema(t, cmdName, payload, cmdSchema, cmdSchema)

		// Dimension 1 (RC-C37): Verify every documented KeyField actually exists in live JSON output
		// (for fields that are conditionally omitempty on read-only/empty-cluster fixtures, verify the
		// schema declares them or their read-only diagnostic equivalent exists in live output).
		if doc, ok := docs[cmdName]; ok {
			for _, kf := range doc.KeyFields {
				if liveJSONHasKeyField(payload, kf) {
					continue
				}
				// Conditionally omitted fields in read-only JSONL or 0-cluster fixtures:
				// still verify they are genuinely declared in the command's JSON Schema (never fabricated names!).
				switch {
				case kf == "by_bead" || kf == "skipped_checks" || kf == "top_clusters" || kf == "cross_repo_flow":
					if !schemaDeclaresKeyField(cmdSchema, kf) {
						t.Errorf("%s: omitempty KeyField %q neither in live output nor declared in schema", cmdName, kf)
					}
				case cmdName == "robot-next" && payload["diagnostic_top_pick"] != nil &&
					(kf == "id" || kf == "title" || kf == "score" || kf == "reasons" || kf == "unblocks" || kf == "claim_command" || kf == "show_command"):
					if !schemaDeclaresKeyField(cmdSchema, kf) {
						t.Errorf("%s: KeyField %q missing from schema", cmdName, kf)
					}
				case (cmdName == "robot-triage-by-track" || cmdName == "robot-triage-by-label") &&
					strings.HasSuffix(kf, ".claim_command"):
					if !schemaDeclaresKeyField(cmdSchema, kf) {
						t.Errorf("%s: KeyField %q missing from schema", cmdName, kf)
					}
				default:
					t.Errorf("%s: documented KeyField %q not found in live output (top keys=%v)", cmdName, kf, sortedMapKeys(payload))
				}
			}

			// Dimension 2 (RC-C37): Verify every documented Param flag is a real registered
			// flag in live `--help` and is permitted by cliModifierFlagRules(true) for cmdName.
			// Checked via verifyRobotDocParamsAgainstLiveFlags below.
		}
	}

	// Dimension 2 & Exhaustive Flag Classification (RC-C37):
	// Parse EVERY real registered flag from live `exe --help` and enforce:
	// (a) Every doc.Params entry across all 46 commands is a real registered flag AND
	//     when governed by cliModifierFlagRules(true), cmdName (or its group peer) is allowed;
	// (b) Every flag in cliPrimaryRobotCommandGroups() & cliModifierFlagRules(true) exists in --help;
	// (c) Every registered primary robot command is classified in cliPrimaryRobotCommandGroups();
	// (d) Every live --help flag is classified (primary command, modifier rule, or global option).
	cliHelpOut, cliHelpErr, _ := runCommandWithTimeout(t, tmpDir, exe, "--help")
	helpText := cliHelpOut + "\n" + cliHelpErr
	registeredFlags := make(map[string]bool)
	longFlagRe := regexp.MustCompile(`^  (?:-[A-Za-z0-9], |    )--([a-z0-9][a-z0-9-]*)`)
	for _, line := range strings.Split(helpText, "\n") {
		if m := longFlagRe.FindStringSubmatch(line); len(m) == 2 {
			registeredFlags[m[1]] = true
		}
	}
	if len(registeredFlags) < 80 {
		t.Fatalf("expected >=80 registered flags parsed from live --help, got %d\n%s", len(registeredFlags), helpText)
	}

	modRules := cliModifierFlagRules(true)
	modRuleMap := make(map[string]map[string]bool, len(modRules))
	for _, r := range modRules {
		if !registeredFlags[r.modifier] {
			t.Errorf("cliModifierFlagRules references unregistered flag --%s", r.modifier)
		}
		req := make(map[string]bool, len(r.requires))
		for _, p := range r.requires {
			req[p] = true
		}
		modRuleMap[r.modifier] = req
	}

	primaryGroups := cliPrimaryRobotCommandGroups()
	classifiedPrimary := make(map[string]bool)
	peerGroup := make(map[string][]string)
	for _, g := range primaryGroups {
		for _, f := range g.flags {
			if !registeredFlags[f] {
				t.Errorf("cliPrimaryRobotCommandGroups references unregistered flag --%s", f)
			}
			classifiedPrimary[f] = true
			peerGroup[f] = g.flags
		}
	}
	for cmdName := range primary {
		if !classifiedPrimary[cmdName] {
			t.Errorf("registered robot command --%s is missing from cliPrimaryRobotCommandGroups()", cmdName)
		}
	}

	validateDocParam := func(cmdName, rawParam string) error {
		tok := strings.Fields(rawParam)[0]
		if !strings.HasPrefix(tok, "--") {
			return fmt.Errorf("%s: documented Param %q does not start with --", cmdName, rawParam)
		}
		flagName := strings.TrimPrefix(tok, "--")
		if eq := strings.IndexByte(flagName, '='); eq >= 0 {
			flagName = flagName[:eq]
		}
		if !registeredFlags[flagName] {
			return fmt.Errorf("%s: documented Param --%s is not a registered CLI flag in --help", cmdName, flagName)
		}
		if req, governed := modRuleMap[flagName]; governed {
			allowed := req[cmdName]
			if !allowed {
				for _, peer := range peerGroup[cmdName] {
					if req[peer] {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				var allowedList []string
				for k := range req {
					allowedList = append(allowedList, k)
				}
				sort.Strings(allowedList)
				return fmt.Errorf("%s: documented Param --%s is rejected by cliModifierFlagRules for %s (requires one of %v)", cmdName, flagName, cmdName, allowedList)
			}
		}
		return nil
	}

	for cmdName, doc := range docs {
		for _, rawParam := range doc.Params {
			if err := validateDocParam(cmdName, rawParam); err != nil {
				t.Error(err)
			}
		}
	}
	// Planted negative controls proving Dimension 2 validator is non-vacuous:
	if err := validateDocParam("robot-triage", "--bogus-nonexistent-flag"); err == nil {
		t.Fatal("planted negative control failed: validateDocParam accepted --bogus-nonexistent-flag")
	}
	if err := validateDocParam("robot-next", "--graph-format"); err == nil {
		t.Fatal("planted negative control failed: validateDocParam accepted --graph-format on robot-next")
	}

	// Exhaustive flag classification: every flag in --help must be in primaryGroups, modRules, or knownGlobalFlags.
	knownGlobalFlags := map[string]bool{
		"as-of": true, "background-mode": true, "cpu-profile": true, "db": true, "emit-script": true, "force-full-analysis": true,
		"format": true, "help": true, "id-pattern": true, "label": true, "no-background-mode": true, "no-cache": true,
		"no-hooks": true, "no-live-reload": true, "no-saved-config": true, "profile-startup": true,
		"recipe": true, "repo": true, "stats": true, "theme": true, "workspace": true, "yes": true,
	}
	for flagName := range registeredFlags {
		if !classifiedPrimary[flagName] && modRuleMap[flagName] == nil && !knownGlobalFlags[flagName] {
			t.Errorf("registered CLI flag --%s is unclassified (missing from primaryRobotCommandGroups, modifierRules, and knownGlobalFlags)", flagName)
		}
	}

	// Dimension 3 (RC-C37): Verify key Params are present in live `--robot-docs commands` output.
	docsOut, docsErr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-docs", "commands")
	if err != nil {
		t.Fatalf("--robot-docs commands failed: %v\nstderr=%s", err, docsErr)
	}
	var liveDocs struct {
		Commands map[string]struct {
			KeyFields []string `json:"key_fields"`
			Params    []string `json:"params"`
		} `json:"commands"`
	}
	if err := json.Unmarshal([]byte(docsOut), &liveDocs); err != nil {
		t.Fatalf("unmarshal --robot-docs commands: %v", err)
	}
	for cmdName, wantParams := range map[string][]string{
		"robot-priority":        {"--robot-by-assignee"},
		"robot-drift":           {"--severity", "--alert-type", "--alert-label", "--robot-max-results"},
		"robot-triage":          {"--robot-not-ready-labels", "--robot-history-timeout-ms"},
		"robot-triage-by-track": {"--robot-not-ready-labels", "--robot-history-timeout-ms"},
		"robot-triage-by-label": {"--robot-not-ready-labels", "--robot-history-timeout-ms"},
		"robot-next":            {"--robot-not-ready-labels", "--robot-history-timeout-ms"},
	} {
		joined := strings.Join(liveDocs.Commands[cmdName].Params, " ")
		for _, want := range wantParams {
			if !strings.Contains(joined, want) {
				t.Errorf("--robot-docs commands[%q].params missing %s (got %v)", cmdName, want, liveDocs.Commands[cmdName].Params)
			}
		}
	}

	// Dimension 4 (RC-C37): Verify live --robot-help output has no --version leak under
	// "All robot commands:", includes --graph-root in scope intro, and lists --robot-not-ready-labels
	// and --robot-history-timeout-ms under Modifiers.
	helpOut, helpErr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-help")
	if err != nil {
		t.Fatalf("--robot-help failed: %v\nstderr=%s", err, helpErr)
	}
	if !strings.Contains(helpOut, "--graph-root") {
		t.Errorf("--robot-help intro missing --graph-root scope documentation")
	}
	allCmdsIdx := strings.Index(helpOut, "All robot commands:")
	modsIdx := strings.Index(helpOut, "Modifiers (combine with a command above):")
	if allCmdsIdx < 0 || modsIdx <= allCmdsIdx {
		t.Fatalf("--robot-help missing expected command/modifier sections:\n%s", helpOut)
	}
	allCmdsSection := helpOut[allCmdsIdx:modsIdx]
	if strings.Contains(allCmdsSection, "--version") {
		t.Errorf("--robot-help leaked --version under 'All robot commands:' section")
	}
	modsSection := helpOut[modsIdx:]
	for _, wantMod := range []string{"--robot-not-ready-labels", "--robot-history-timeout-ms"} {
		if !strings.Contains(modsSection, wantMod) {
			t.Errorf("--robot-help Modifiers section missing %s", wantMod)
		}
	}
}

func schemaDeclaresKeyField(schema map[string]any, fieldPath string) bool {
	parts := strings.Split(fieldPath, ".")
	cur := schema
	for _, rawPart := range parts {
		isSlice := strings.HasSuffix(rawPart, "[]")
		key := strings.TrimSuffix(rawPart, "[]")
		props, _ := cur["properties"].(map[string]any)
		if props == nil {
			return false
		}
		next, ok := props[key].(map[string]any)
		if !ok {
			return false
		}
		if isSlice {
			if items, ok := next["items"].(map[string]any); ok {
				cur = items
			} else {
				return true
			}
		} else {
			cur = next
		}
	}
	return true
}

func liveJSONHasKeyField(root any, fieldPath string) bool {
	parts := strings.Split(fieldPath, ".")
	return liveJSONHasKeyParts(root, parts)
}

func liveJSONHasKeyParts(cur any, parts []string) bool {
	for i, rawPart := range parts {
		isSlice := strings.HasSuffix(rawPart, "[]")
		key := strings.TrimSuffix(rawPart, "[]")
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		val, exists := m[key]
		if !exists {
			return false
		}
		if isSlice {
			arr, ok := val.([]any)
			if !ok {
				return false
			}
			if len(arr) == 0 {
				return true
			}
			rem := parts[i+1:]
			if len(rem) == 0 {
				return true
			}
			for _, elem := range arr {
				if liveJSONHasKeyParts(elem, rem) {
					return true
				}
			}
			return false
		}
		cur = val
	}
	return true
}

func validateJSONObjectAgainstSchema(t *testing.T, path string, obj map[string]any, schema map[string]any, rootSchema map[string]any) {
	t.Helper()
	if reqSlice, ok := schema["required"].([]any); ok {
		for _, r := range reqSlice {
			reqKey, _ := r.(string)
			if _, exists := obj[reqKey]; !exists {
				t.Errorf("%s: missing required property %q in live output (keys=%v)", path, reqKey, sortedMapKeys(obj))
			}
		}
	}
	if oneOfSlice, ok := schema["oneOf"].([]any); ok && len(oneOfSlice) > 0 {
		matchedBranch := false
		for _, rawBranch := range oneOfSlice {
			branch, _ := rawBranch.(map[string]any)
			reqSlice, _ := branch["required"].([]any)
			allPresent := true
			for _, r := range reqSlice {
				reqKey, _ := r.(string)
				if _, exists := obj[reqKey]; !exists {
					allPresent = false
					break
				}
			}
			if allPresent {
				matchedBranch = true
				break
			}
		}
		if !matchedBranch {
			t.Errorf("%s: live output satisfied none of oneOf branches (keys=%v)", path, sortedMapKeys(obj))
		}
	}
	props, _ := schema["properties"].(map[string]any)
	if addl, ok := schema["additionalProperties"].(bool); ok && !addl && props != nil {
		for k := range obj {
			if _, declared := props[k]; !declared {
				t.Errorf("%s: undeclared property %q when additionalProperties=false", path, k)
			}
		}
	}
	for k, val := range obj {
		propSchema, ok := props[k].(map[string]any)
		if !ok {
			continue
		}
		validateJSONValueAgainstSchema(t, path+"."+k, val, propSchema, rootSchema)
	}
}

func validateJSONValueAgainstSchema(t *testing.T, path string, val any, schema map[string]any, rootSchema map[string]any) {
	t.Helper()
	if ref, ok := schema["$ref"].(string); ok && strings.HasPrefix(ref, "#/$defs/") {
		defName := strings.TrimPrefix(ref, "#/$defs/")
		if defs, ok := rootSchema["$defs"].(map[string]any); ok {
			if target, ok := defs[defName].(map[string]any); ok {
				schema = target
			}
		}
	}
	if constVal, hasConst := schema["const"]; hasConst {
		if !reflect.DeepEqual(val, constVal) {
			t.Errorf("%s: expected const %v, got %v", path, constVal, val)
		}
	}
	if enumSlice, ok := schema["enum"].([]any); ok && val != nil {
		matched := false
		for _, item := range enumSlice {
			if reflect.DeepEqual(val, item) {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("%s: value %v not in enum %v", path, val, enumSlice)
		}
	}

	var allowedTypes []string
	switch rawType := schema["type"].(type) {
	case string:
		allowedTypes = []string{rawType}
	case []any:
		for _, item := range rawType {
			if s, ok := item.(string); ok {
				allowedTypes = append(allowedTypes, s)
			}
		}
	}
	if len(allowedTypes) > 0 {
		actualType := jsonSchemaValueType(val)
		typeOK := false
		for _, want := range allowedTypes {
			if want == actualType || (want == "number" && actualType == "integer") {
				typeOK = true
				break
			}
		}
		if !typeOK {
			t.Errorf("%s: expected JSON type %v, got %s (%#v)", path, allowedTypes, actualType, val)
			return
		}
	}

	switch typed := val.(type) {
	case map[string]any:
		validateJSONObjectAgainstSchema(t, path, typed, schema, rootSchema)
	case []any:
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for idx, elem := range typed {
				validateJSONValueAgainstSchema(t, fmt.Sprintf("%s[%d]", path, idx), elem, itemSchema, rootSchema)
			}
		}
	}
}

func jsonSchemaValueType(v any) string {
	if v == nil {
		return "null"
	}
	switch n := v.(type) {
	case bool:
		return "boolean"
	case string:
		return "string"
	case float64:
		if float64(int64(n)) == n {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestRobotDriftRevivesIssueLevelAlertsAndTriageMaxResults(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	initialJSONL := `{"id":"bv-1","title":"Root authentication refactor","description":"Refactor OAuth2 token validation across handlers","status":"open","priority":3,"issue_type":"task","created_at":"2025-11-01T00:00:00Z","updated_at":"2025-11-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(initialJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--save-baseline", "initial"); err != nil {
		t.Fatalf("--save-baseline failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr)
	}

	evolvedJSONL := strings.Join([]string{
		`{"id":"bv-1","title":"Root authentication refactor","description":"Refactor OAuth2 token validation across handlers","status":"open","priority":4,"issue_type":"task","created_at":"2025-10-01T00:00:00Z","updated_at":"2025-10-01T00:00:00Z"}`,
		`{"id":"bv-2","title":"Root authentication refactor","description":"Refactor OAuth2 token validation across handlers","status":"open","priority":2,"issue_type":"task","created_at":"2026-01-10T00:00:00Z","updated_at":"2026-01-10T00:00:00Z"}`,
		`{"id":"bv-3","title":"Dependent A","status":"open","priority":0,"issue_type":"task","dependencies":[{"issue_id":"bv-3","depends_on_id":"bv-1","type":"blocks"}],"created_at":"2026-01-10T00:00:00Z","updated_at":"2026-01-10T00:00:00Z"}`,
		`{"id":"bv-4","title":"Dependent B","status":"open","priority":0,"issue_type":"task","dependencies":[{"issue_id":"bv-4","depends_on_id":"bv-1","type":"blocks"}],"created_at":"2026-01-10T00:00:00Z","updated_at":"2026-01-10T00:00:00Z"}`,
		`{"id":"bv-5","title":"Dependent C","status":"open","priority":0,"issue_type":"task","dependencies":[{"issue_id":"bv-5","depends_on_id":"bv-1","type":"blocks"}],"created_at":"2026-01-10T00:00:00Z","updated_at":"2026-01-10T00:00:00Z"}`,
		`{"id":"bv-6","title":"Independent Ready 1","status":"open","priority":1,"issue_type":"task","created_at":"2026-01-10T00:00:00Z","updated_at":"2026-01-10T00:00:00Z"}`,
		`{"id":"bv-7","title":"Independent Ready 2","status":"open","priority":2,"issue_type":"task","created_at":"2026-01-10T00:00:00Z","updated_at":"2026-01-10T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(evolvedJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	driftOut, driftStderr, driftErr := runCommandWithTimeout(t, tmpDir, exe, "--robot-drift", "--check-drift")
	if driftErr == nil {
		t.Fatalf("expected non-zero drift exit code when warnings/criticals fire; stdout:\n%s", driftOut)
	}
	var driftPayload map[string]any
	if err := json.Unmarshal([]byte(driftOut), &driftPayload); err != nil {
		t.Fatalf("--robot-drift JSON decode failed: %v\nstdout:\n%s\nstderr:\n%s", err, driftOut, driftStderr)
	}
	for _, field := range []string{"generated_at", "data_hash", "has_drift", "exit_code", "summary", "alerts"} {
		if driftPayload[field] == nil {
			t.Fatalf("--robot-drift missing field %q: %#v", field, driftPayload)
		}
	}
	alertsSlice, _ := driftPayload["alerts"].([]any)
	foundIssueLevelAlert := false
	for _, raw := range alertsSlice {
		m, _ := raw.(map[string]any)
		typ, _ := m["type"].(string)
		if typ == "potential_duplicate" || typ == "high_impact_unblock" || typ == "stale_issue" || typ == "priority_mismatch" {
			foundIssueLevelAlert = true
			break
		}
	}
	if !foundIssueLevelAlert {
		t.Fatalf("expected revived issue-level alert in --robot-drift output, got alerts=%#v", alertsSlice)
	}

	triageOut, triageStderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-triage", "--robot-max-results", "2")
	if err != nil {
		t.Fatalf("--robot-triage --robot-max-results 2 failed: %v\nstdout:\n%s\nstderr:\n%s", err, triageOut, triageStderr)
	}
	var triagePayload struct {
		Triage struct {
			QuickRef struct {
				TopPicks []any `json:"top_picks"`
			} `json:"quick_ref"`
			Recommendations []any `json:"recommendations"`
		} `json:"triage"`
	}
	if err := json.Unmarshal([]byte(triageOut), &triagePayload); err != nil {
		t.Fatalf("unmarshaling triage output: %v", err)
	}
	if len(triagePayload.Triage.Recommendations) > 2 || len(triagePayload.Triage.QuickRef.TopPicks) > 2 {
		t.Fatalf("--robot-max-results 2 not honored: recs=%d top_picks=%d",
			len(triagePayload.Triage.Recommendations), len(triagePayload.Triage.QuickRef.TopPicks))
	}
}

func TestAgentsCLIMutatesUnderBVRobotAndSupportsDryRun(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()
	writeTestBeadsFixture(t, tmpDir)

	runRobotEnv := func(args ...string) (string, string, error) {
		t.Helper()
		cmd := exec.Command(exe, args...)
		cmd.Dir = tmpDir
		cmd.Env = append(os.Environ(), "BV_ROBOT=1", "BV_NO_BROWSER=1", "BV_TEST_MODE=1")
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}

	dryOut, dryErrStr, err := runRobotEnv("--agents-add", "--agents-dry-run")
	if err != nil {
		t.Fatalf("BV_ROBOT=1 --agents-add --agents-dry-run failed: %v\nstdout:\n%s\nstderr:\n%s", err, dryOut, dryErrStr)
	}
	if _, statErr := os.Stat(filepath.Join(tmpDir, "AGENTS.md")); !os.IsNotExist(statErr) {
		t.Fatalf("--agents-dry-run unexpectedly created AGENTS.md: %v", statErr)
	}

	addOut, addErrStr, err := runRobotEnv("--agents-add")
	if err != nil {
		t.Fatalf("BV_ROBOT=1 --agents-add failed: %v\nstdout:\n%s\nstderr:\n%s", err, addOut, addErrStr)
	}
	content, err := os.ReadFile(filepath.Join(tmpDir, "AGENTS.md"))
	if err != nil {
		t.Fatalf("AGENTS.md was not written under BV_ROBOT=1 --agents-add: %v", err)
	}
	if !agents.ContainsBlurb(string(content)) {
		t.Fatalf("AGENTS.md missing agent blurb after --agents-add:\n%s", string(content))
	}
	var receipt map[string]any
	if err := json.Unmarshal([]byte(addOut), &receipt); err != nil {
		t.Fatalf("expected JSON receipt from BV_ROBOT=1 --agents-add, got: %v\n%s", err, addOut)
	}
	if receipt["action"] != "add" || receipt["modified"] != true {
		t.Fatalf("unexpected --agents-add receipt: %#v", receipt)
	}

	remOut, remErrStr, err := runRobotEnv("--agents-remove")
	if err != nil {
		t.Fatalf("BV_ROBOT=1 --agents-remove failed: %v\nstdout:\n%s\nstderr:\n%s", err, remOut, remErrStr)
	}
	afterRemove, err := os.ReadFile(filepath.Join(tmpDir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if agents.ContainsBlurb(string(afterRemove)) {
		t.Fatalf("AGENTS.md still contains blurb after BV_ROBOT=1 --agents-remove")
	}
}

func TestBeadHistoryAndCorrelationActionEnvelopes(t *testing.T) {
	exe := buildTestBinary(t)
	repo := t.TempDir()
	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.invalid",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.invalid",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	gitRun("init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(repo, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	issueLine := `{"id":"bv-h1","title":"History envelope test","status":"in_progress","priority":1,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".beads", "issues.jsonl"), []byte(issueLine), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "handler.go"), []byte("package sample\nfunc Run() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun("add", ".beads/issues.jsonl", "handler.go")
	gitRun("commit", "-m", "Fixes bv-h1: wire envelope")
	sha := gitRun("rev-parse", "HEAD")

	// 1. --bead-history emits RobotEnvelope + history
	bhOut, bhErr, err := runCommandWithTimeout(t, repo, exe, "--bead-history", "bv-h1")
	if err != nil {
		t.Fatalf("--bead-history failed: %v\nstdout:\n%s\nstderr:\n%s", err, bhOut, bhErr)
	}
	var bhPayload map[string]any
	if err := json.Unmarshal([]byte(bhOut), &bhPayload); err != nil {
		t.Fatalf("--bead-history JSON decode failed: %v\n%s", err, bhOut)
	}
	for _, f := range []string{"generated_at", "data_hash", "histories", "stats", "commit_index"} {
		if bhPayload[f] == nil {
			t.Fatalf("--bead-history missing %q: %#v", f, bhPayload)
		}
	}

	// 2. --robot-explain-correlation, --robot-confirm-correlation, --robot-reject-correlation emit RobotEnvelope
	pairArg := sha[:8] + ":bv-h1"
	for _, flagName := range []string{"--robot-explain-correlation", "--robot-confirm-correlation", "--robot-reject-correlation", "--robot-ignore-correlation"} {
		out, stderr, err := runCommandWithTimeout(t, repo, exe, flagName, pairArg)
		if err != nil {
			t.Fatalf("%s failed: %v\nstdout:\n%s\nstderr:\n%s", flagName, err, out, stderr)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("%s JSON decode failed: %v\n%s", flagName, err, out)
		}
		for _, envKey := range []string{"generated_at", "data_hash", "version"} {
			if payload[envKey] == nil {
				t.Fatalf("%s output missing RobotEnvelope key %q: %#v", flagName, envKey, payload)
			}
		}
	}
}

func TestSubdirectoryProjectContextParity(t *testing.T) {
	exe := buildTestBinary(t)
	repo := t.TempDir()
	nestedDir := filepath.Join(repo, "cmd", "subpkg")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".bv"), 0o755); err != nil {
		t.Fatal(err)
	}

	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=SubdirTest",
			"GIT_AUTHOR_EMAIL=subdir@example.invalid",
			"GIT_COMMITTER_NAME=SubdirTest",
			"GIT_COMMITTER_EMAIL=subdir@example.invalid",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	gitRun("init", "-b", "main")
	nowStr := time.Now().UTC().Format(time.RFC3339)
	commit1JSONL := fmt.Sprintf(`{"id":"bv-sub-1","title":"Initial issue","status":"open","priority":2,"issue_type":"task","created_at":%q,"updated_at":%q}`+"\n", nowStr, nowStr)
	if err := os.WriteFile(filepath.Join(repo, ".beads", "issues.jsonl"), []byte(commit1JSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun("add", ".beads/issues.jsonl")
	gitRun("commit", "-m", "initial tracker snapshot")

	commit2JSONL := commit1JSONL + fmt.Sprintf(`{"id":"bv-sub-2","title":"Second issue","status":"open","priority":1,"issue_type":"task","created_at":%q,"updated_at":%q}`+"\n", nowStr, nowStr)
	if err := os.WriteFile(filepath.Join(repo, ".beads", "issues.jsonl"), []byte(commit2JSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun("add", ".beads/issues.jsonl")
	gitRun("commit", "-m", "second tracker snapshot")

	// Configure .bv/hooks.yaml and save baseline at repo root.
	hooksYAML := "hooks:\n  post-export:\n    - command: \"echo ok\"\n"
	if err := os.WriteFile(filepath.Join(repo, ".bv", "hooks.yaml"), []byte(hooksYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, stderr, err := runCommandWithTimeout(t, repo, exe, "--save-baseline", "root baseline"); err != nil {
		t.Fatalf("--save-baseline failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr)
	}

	// 1. --as-of HEAD~1 from nestedDir must match repo root (returning 1 issue, not failing git show).
	rootAsOf, _, err := runCommandWithTimeout(t, repo, exe, "--as-of", "HEAD~1", "--robot-triage")
	if err != nil {
		t.Fatalf("root --as-of HEAD~1 failed: %v", err)
	}
	subAsOf, subStderr, err := runCommandWithTimeout(t, nestedDir, exe, "--as-of", "HEAD~1", "--robot-triage")
	if err != nil {
		t.Fatalf("nested --as-of HEAD~1 failed: %v\nstdout:\n%s\nstderr:\n%s", err, subAsOf, subStderr)
	}
	var rootTriage, subTriage map[string]any
	if err := json.Unmarshal([]byte(rootAsOf), &rootTriage); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(subAsOf), &subTriage); err != nil {
		t.Fatal(err)
	}
	if rootTriage["data_hash"] != subTriage["data_hash"] {
		t.Fatalf("subdirectory --as-of data_hash %v != root data_hash %v", subTriage["data_hash"], rootTriage["data_hash"])
	}

	// 2. --robot-drift --check-drift from nestedDir must locate <repo>/.bv/baseline.json cleanly.
	driftOut, driftErrStr, err := runCommandWithTimeout(t, nestedDir, exe, "--robot-drift", "--check-drift")
	if err != nil {
		t.Fatalf("nested --robot-drift --check-drift failed: %v\nstdout:\n%s\nstderr:\n%s", err, driftOut, driftErrStr)
	}

	// 3. --hooks-info from nestedDir must locate <repo>/.bv/hooks.yaml.
	hooksOut, hooksErrStr, err := runCommandWithTimeout(t, nestedDir, exe, "--hooks-info")
	if err != nil {
		t.Fatalf("nested --hooks-info failed: %v\nstdout:\n%s\nstderr:\n%s", err, hooksOut, hooksErrStr)
	}
	if !strings.Contains(hooksOut, "echo ok") {
		t.Fatalf("nested --hooks-info did not inspect root .bv/hooks.yaml:\n%s", hooksOut)
	}

	// 4. Standalone --workspace config outside .bv/ must resolve relative repo paths against config's parent dir.
	wsHolder := t.TempDir()
	wsConfigPath := filepath.Join(wsHolder, "standalone-ws.yaml")
	relRepo, err := filepath.Rel(wsHolder, repo)
	if err != nil {
		t.Fatal(err)
	}
	wsYAML := fmt.Sprintf("repos:\n  - name: mainrepo\n    path: %s\n    prefix: mr-\n", relRepo)
	if err := os.WriteFile(wsConfigPath, []byte(wsYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	wsOut, wsErrStr, err := runCommandWithTimeout(t, nestedDir, exe, "--workspace", wsConfigPath, "--robot-plan")
	if err != nil {
		t.Fatalf("standalone --workspace failed from nestedDir: %v\nstdout:\n%s\nstderr:\n%s", err, wsOut, wsErrStr)
	}
	if !strings.Contains(wsOut, "mr-bv-sub-1") {
		t.Fatalf("expected prefixed workspace issue mr-bv-sub-1 in output:\n%s", wsOut)
	}
}

func TestBriefOutputsRefuseSymlinkTargets(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()
	writeTestBeadsFixture(t, tmpDir)

	victim := filepath.Join(tmpDir, "victim.txt")
	if err := os.WriteFile(victim, []byte("DO NOT OVERWRITE"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkBrief := filepath.Join(tmpDir, "brief-link.md")
	if err := os.Symlink(victim, symlinkBrief); err != nil {
		t.Fatal(err)
	}

	if out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--priority-brief", symlinkBrief); err == nil {
		t.Fatalf("expected --priority-brief to refuse symlink target; stdout:\n%s\nstderr:\n%s", out, stderr)
	}
	victimBytes, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(victimBytes) != "DO NOT OVERWRITE" {
		t.Fatalf("symlink victim was modified: %q", string(victimBytes))
	}

	victimDir := filepath.Join(tmpDir, "victim-dir")
	if err := os.MkdirAll(victimDir, 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkDir := filepath.Join(tmpDir, "bundle-link")
	if err := os.Symlink(victimDir, symlinkDir); err != nil {
		t.Fatal(err)
	}
	if out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--agent-brief", symlinkDir); err == nil {
		t.Fatalf("expected --agent-brief to refuse symlink directory; stdout:\n%s\nstderr:\n%s", out, stderr)
	}
}

func TestRobotWhatIfAndWave6CLIWiring(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "")
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()

	// Initialize a tiny git repo so baseline/pages git_hash stamping is exercised against real git.
	for _, gitArgs := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "Test User"},
		{"config", "user.email", "test@example.invalid"},
		{"config", "commit.gpgsign", "false"},
	} {
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = tmpDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", gitArgs, err, out)
		}
	}

	beadsDir := filepath.Join(tmpDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	issuesContent := strings.Join([]string{
		`{"id":"root-1","title":"Unblock backend","status":"open","priority":1,"issue_type":"task","labels":["core"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-01T00:00:00Z"}`,
		`{"id":"back-1","title":"Backend API","status":"open","priority":1,"issue_type":"task","labels":["backend"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-01T00:00:00Z","dependencies":[{"issue_id":"back-1","depends_on_id":"root-1","type":"blocks"}]}`,
		`{"id":"track-2","title":"Independent frontend","status":"open","priority":2,"issue_type":"task","labels":["frontend"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-01T00:00:00Z"}`,
		`{"id":"done-1","title":"Closed task","status":"closed","priority":2,"issue_type":"task","created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-02T00:00:00Z","closed_at":"2026-10-02T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(issuesContent), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, gitArgs := range [][]string{
		{"add", ".beads/issues.jsonl"},
		{"commit", "-m", "seed issues"},
	} {
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = tmpDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", gitArgs, err, out)
		}
	}
	revOut, err := exec.Command("git", "-C", tmpDir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	headSHA := strings.TrimSpace(string(revOut))

	// 1. --robot-whatif and `bv whatif <id> --json` intent alias
	stdout, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "whatif", "root-1", "--json")
	if err != nil {
		t.Fatalf("bv whatif root-1 --json failed: %v\nstderr: %s", err, stderr)
	}
	var whatIfResp struct {
		Result struct {
			IssueID string `json:"issue_id"`
			Delta   struct {
				DirectUnblocks    int      `json:"direct_unblocks"`
				UnblockedIssueIDs []string `json:"unblocked_issue_ids"`
			} `json:"delta"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &whatIfResp); err != nil {
		t.Fatalf("unmarshal robot-whatif: %v\nstdout: %s", err, stdout)
	}
	if whatIfResp.Result.IssueID != "root-1" || whatIfResp.Result.Delta.DirectUnblocks != 1 ||
		len(whatIfResp.Result.Delta.UnblockedIssueIDs) != 1 || whatIfResp.Result.Delta.UnblockedIssueIDs[0] != "back-1" {
		t.Fatalf("unexpected robot-whatif output: %s", stdout)
	}

	// Closed issue -> 0 unblocks; missing issue -> exit 1.
	closedOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-whatif", "done-1")
	if err != nil {
		t.Fatalf("--robot-whatif done-1 failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(closedOut, `"direct_unblocks": 0`) && !strings.Contains(closedOut, `"direct_unblocks":0`) {
		t.Fatalf("expected 0 direct_unblocks for closed issue, got: %s", closedOut)
	}
	if _, missingStderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-whatif", "missing-999"); err == nil || !strings.Contains(missingStderr, "Issue not found: missing-999") {
		t.Fatalf("expected exit 1 + Issue not found for missing issue; err=%v stderr=%s", err, missingStderr)
	}

	// 2. --robot-triage-by-track / --robot-triage-by-label --robot-max-results 1 --brief preserves full group recommendations across all actionable items
	briefOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-triage-by-track", "--robot-max-results", "1", "--brief")
	if err != nil {
		t.Fatalf("--robot-triage-by-track --brief failed: %v\nstderr: %s", err, stderr)
	}
	var briefPayload struct {
		Recommendations        []json.RawMessage `json:"recommendations"`
		RecommendationsByTrack []struct {
			TrackID         string            `json:"track_id"`
			Recommendations []json.RawMessage `json:"recommendations"`
		} `json:"recommendations_by_track"`
	}
	if err := json.Unmarshal([]byte(briefOut), &briefPayload); err != nil {
		t.Fatalf("unmarshal brief triage: %v\n%s", err, briefOut)
	}
	if len(briefPayload.Recommendations) != 1 || len(briefPayload.RecommendationsByTrack) != 1 || len(briefPayload.RecommendationsByTrack[0].Recommendations) != 2 {
		t.Fatalf("expected 1 top recommendation and 1 track containing both actionable items in brief output, got recs=%d tracks=%d\n%s",
			len(briefPayload.Recommendations), len(briefPayload.RecommendationsByTrack), briefOut)
	}

	briefLabelOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-triage-by-label", "--robot-max-results", "1", "--brief")
	if err != nil {
		t.Fatalf("--robot-triage-by-label --brief failed: %v\nstderr: %s", err, stderr)
	}
	var briefLabelPayload struct {
		Recommendations        []json.RawMessage `json:"recommendations"`
		RecommendationsByLabel []json.RawMessage `json:"recommendations_by_label"`
	}
	if err := json.Unmarshal([]byte(briefLabelOut), &briefLabelPayload); err != nil {
		t.Fatalf("unmarshal brief label triage: %v\n%s", err, briefLabelOut)
	}
	if len(briefLabelPayload.Recommendations) != 1 || len(briefLabelPayload.RecommendationsByLabel) != 2 {
		t.Fatalf("expected 1 top recommendation and 2 label groups in brief output, got recs=%d labels=%d\n%s",
			len(briefLabelPayload.Recommendations), len(briefLabelPayload.RecommendationsByLabel), briefLabelOut)
	}

	// 3. Feedback mutual exclusion + subdirectory invocation + structured format output
	subDir := filepath.Join(tmpDir, "nested", "subdir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, fbStderr, err := runCommandWithTimeout(t, subDir, exe, "--feedback-accept", "root-1", "--feedback-ignore", "track-2"); err == nil || !strings.Contains(fbStderr, "cannot be used together") {
		t.Fatalf("expected mutual exclusion error for simultaneous --feedback-accept and --feedback-ignore; err=%v stderr=%s", err, fbStderr)
	}
	fbOut, stderr, err := runCommandWithTimeout(t, subDir, exe, "--feedback-accept", "root-1", "--format", "json")
	if err != nil {
		t.Fatalf("--feedback-accept from subdir failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(fbOut, `"action"`) || !strings.Contains(fbOut, `"accept"`) || !strings.Contains(fbOut, `"generated_at"`) {
		t.Fatalf("expected structured RobotEnvelope JSON from --feedback-accept --format json, got:\n%s", fbOut)
	}

	// 4. --save-baseline from subdir captures git commit SHA from projectDir
	if _, stderr, err := runCommandWithTimeout(t, subDir, exe, "--save-baseline", "from-subdir"); err != nil {
		t.Fatalf("--save-baseline from subdir failed: %v\nstderr: %s", err, stderr)
	}
	baselineBytes, err := os.ReadFile(filepath.Join(tmpDir, ".bv", "baseline.json"))
	if err != nil {
		t.Fatalf("read baseline.json: %v", err)
	}
	if !strings.Contains(string(baselineBytes), headSHA) {
		t.Fatalf("baseline.json missing git commit %s when saved from subdir:\n%s", headSHA, baselineBytes)
	}

	// 5. --export-pages --pages-title --pages-subtitle stamps git_hash, renders subtitle, and reports readiness-blocked count in README.md
	pagesOut := filepath.Join(tmpDir, "pages-out")
	if _, stderr, err := runCommandWithTimeout(t, subDir, exe, "--export-pages", pagesOut, "--pages-title", "Wave 6 Title", "--pages-subtitle", "Sprint <Alpha> & Co"); err != nil {
		t.Fatalf("--export-pages failed: %v\nstderr: %s", err, stderr)
	}
	indexHTML, err := os.ReadFile(filepath.Join(pagesOut, "index.html"))
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	if !strings.Contains(string(indexHTML), "Wave 6 Title") || !strings.Contains(string(indexHTML), "Sprint &lt;Alpha&gt; &amp; Co") {
		t.Fatalf("exported index.html missing title or escaped subtitle:\n%s", indexHTML[:min(2000, len(indexHTML))])
	}
	metaBytes, err := os.ReadFile(filepath.Join(pagesOut, "data", "meta.json"))
	if err != nil {
		t.Fatalf("read data/meta.json: %v", err)
	}
	if !strings.Contains(string(metaBytes), headSHA) {
		t.Fatalf("exported data/meta.json missing git_hash %s:\n%s", headSHA, metaBytes)
	}
	readmeBytes, err := os.ReadFile(filepath.Join(pagesOut, "README.md"))
	if err != nil {
		t.Fatalf("read exported README.md: %v", err)
	}
	if !strings.Contains(string(readmeBytes), "**1** blocked") {
		t.Fatalf("exported README.md should report 1 readiness-blocked issue (back-1), got:\n%s", readmeBytes)
	}

	// 6. --export-graph --label backend preserves 1-hop cross-label blocker edge (root-1 -> back-1)
	graphHTMLPath := filepath.Join(tmpDir, "backend-graph.html")
	graphStdout, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--export-graph", graphHTMLPath, "--label", "backend")
	if err != nil {
		t.Fatalf("--export-graph --label backend failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(graphStdout, "1 edges") {
		t.Fatalf("expected --export-graph --label backend to preserve 1-hop blocker edge, got stdout: %s", graphStdout)
	}

	// 7. Live --robot-schema & --robot-docs parity for --brief grouped triage and triage.alerts
	schemaOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-schema")
	if err != nil {
		t.Fatalf("--robot-schema failed: %v\nstderr: %s", err, stderr)
	}
	var liveSchemas struct {
		Envelope struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"envelope"`
		Commands map[string]struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
			OneOf      []struct {
				Required []string `json:"required"`
			} `json:"oneOf"`
		} `json:"commands"`
	}
	if err := json.Unmarshal([]byte(schemaOut), &liveSchemas); err != nil {
		t.Fatalf("unmarshal --robot-schema: %v", err)
	}
	var triageProp struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(liveSchemas.Commands["robot-triage"].Properties["triage"], &triageProp); err != nil {
		t.Fatalf("unmarshal robot-triage.properties.triage: %v", err)
	}
	if _, ok := triageProp.Properties["alerts"]; !ok {
		t.Fatalf("robot-triage schema missing triage.properties.alerts")
	}

	briefPlainOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-triage", "--brief")
	if err != nil {
		t.Fatalf("--robot-triage --brief failed: %v\nstderr: %s", err, stderr)
	}
	for cmdName, rawPayload := range map[string]string{
		"robot-triage":          briefPlainOut,
		"robot-triage-by-track": briefOut,
		"robot-triage-by-label": briefLabelOut,
	} {
		cmdSchema, ok := liveSchemas.Commands[cmdName]
		if !ok {
			t.Fatalf("missing schema for %s", cmdName)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(rawPayload), &obj); err != nil {
			t.Fatalf("unmarshal %s payload: %v", cmdName, err)
		}
		for k := range obj {
			_, inCmd := cmdSchema.Properties[k]
			_, inEnv := liveSchemas.Envelope.Properties[k]
			if !inCmd && !inEnv {
				t.Fatalf("%s --brief emitted undeclared top-level key %q (absent from both command properties and envelope.properties)", cmdName, k)
			}
		}
		if len(cmdSchema.OneOf) == 0 {
			t.Fatalf("%s schema missing oneOf branch for --brief", cmdName)
		}
		matchedBranch := false
		for _, branch := range cmdSchema.OneOf {
			allPresent := true
			for _, req := range branch.Required {
				if _, present := obj[req]; !present {
					allPresent = false
					break
				}
			}
			if allPresent {
				matchedBranch = true
				break
			}
		}
		if !matchedBranch {
			t.Fatalf("%s --brief payload failed all oneOf required branches: %+v", cmdName, cmdSchema.OneOf)
		}
	}

	docsOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-docs", "commands")
	if err != nil {
		t.Fatalf("--robot-docs commands failed: %v\nstderr: %s", err, stderr)
	}
	for _, want := range []string{"--brief", "--robot-max-results"} {
		if strings.Count(docsOut, want) < 3 {
			t.Fatalf("expected --robot-docs commands to document %s on robot-triage and both grouped variants:\n%s", want, docsOut)
		}
	}

	// 8. Git-commit History staleness parity across --robot-triage, --priority-brief, --agent-brief, --export-pages, and --emit-script:
	// All open issues have JSONL updated_at 2026-10-01 (>14d old), so a fresh git commit referencing them must suppress false stale alerts everywhere.
	if err := os.WriteFile(filepath.Join(tmpDir, "work.txt"), []byte("active work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, gitArgs := range [][]string{
		{"add", "work.txt"},
		{"commit", "-m", "feat: fresh progress on root-1, back-1, and track-2"},
	} {
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = tmpDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", gitArgs, err, out)
		}
	}

	triageWithCommitOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-triage")
	if err != nil {
		t.Fatalf("--robot-triage after commit failed: %v\nstderr: %s", err, stderr)
	}
	if strings.Contains(triageWithCommitOut, `"type": "stale"`) || strings.Contains(triageWithCommitOut, `"type":"stale"`) {
		t.Fatalf("expected git commit to suppress stale alert in --robot-triage:\n%s", triageWithCommitOut)
	}

	prioBriefFile := filepath.Join(tmpDir, "prio-brief.md")
	if _, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--priority-brief", prioBriefFile); err != nil {
		t.Fatalf("--priority-brief failed: %v\nstderr: %s", err, stderr)
	}
	prioBriefBytes, err := os.ReadFile(prioBriefFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(prioBriefBytes), "**stale**") {
		t.Fatalf("--priority-brief emitted false stale alert despite fresh git commit:\n%s", prioBriefBytes)
	}

	agentBriefDir := filepath.Join(tmpDir, "agent-brief-out")
	if _, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--agent-brief", agentBriefDir); err != nil {
		t.Fatalf("--agent-brief failed: %v\nstderr: %s", err, stderr)
	}
	agentBriefMD, err := os.ReadFile(filepath.Join(agentBriefDir, "brief.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(agentBriefMD), "**stale**") {
		t.Fatalf("--agent-brief brief.md emitted false stale alert despite fresh git commit:\n%s", agentBriefMD)
	}
	agentTriageJSON, err := os.ReadFile(filepath.Join(agentBriefDir, "triage.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(agentTriageJSON), `"type": "stale"`) || !strings.Contains(string(agentTriageJSON), `"history_status": "ok"`) {
		t.Fatalf("--agent-brief triage.json missing git history staleness parity:\n%s", agentTriageJSON)
	}

	pagesOut2 := filepath.Join(tmpDir, "pages-out-no-tt")
	if _, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--export-pages", pagesOut2, "--pages-include-history=false"); err != nil {
		t.Fatalf("--export-pages (no history bundle) failed: %v\nstderr: %s", err, stderr)
	}
	pagesTriageJSON, err := os.ReadFile(filepath.Join(pagesOut2, "data", "triage.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pagesTriage struct {
		Alerts []struct {
			Type string `json:"type"`
		} `json:"alerts"`
		Meta struct {
			HistoryStatus string `json:"history_status"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(pagesTriageJSON, &pagesTriage); err != nil {
		t.Fatalf("unmarshal --export-pages data/triage.json: %v\n%s", err, pagesTriageJSON)
	}
	hasStaleAlert := false
	for _, a := range pagesTriage.Alerts {
		if a.Type == "stale" {
			hasStaleAlert = true
			break
		}
	}
	if hasStaleAlert || pagesTriage.Meta.HistoryStatus != "ok" {
		t.Fatalf("--export-pages data/triage.json emitted false stale alert or missing history_status=ok despite fresh git commit:\n%s", pagesTriageJSON)
	}

	if scriptOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--emit-script"); err != nil || !strings.Contains(scriptOut, "root-1") {
		t.Fatalf("--emit-script after commit failed: err=%v stderr=%s out=%s", err, stderr, scriptOut)
	}
}

func TestWave8CLIRobotHooksWorkspaceAndScopingParity(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "")
	exe := buildTestBinary(t)

	// 1. Single-repo fixture: search-weights auto-hybrid, transitive cross-label blocker chain,
	// externally-gated capacity chain + case-insensitive --capacity-label, no-baseline cycle alerts,
	// canonical --suggest-type + scoping + --robot-max-results, --agents-reset, hooks, and export-pages non-blocking deps.
	repoDir := t.TempDir()
	beadsDir := filepath.Join(repoDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	singleJSONL := strings.Join([]string{
		`{"id":"ops-root","title":"Ops root blocker","status":"open","priority":1,"issue_type":"task","labels":["ops"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z"}`,
		`{"id":"web-mid","title":"Frontend middle blocker","status":"open","priority":1,"issue_type":"task","labels":["frontend"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z","dependencies":[{"issue_id":"web-mid","depends_on_id":"ops-root","type":"blocks"}]}`,
		`{"id":"api-leaf","title":"Backend leaf task oauth login","status":"open","priority":1,"issue_type":"task","labels":["Backend"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z","dependencies":[{"issue_id":"api-leaf","depends_on_id":"web-mid","type":"blocks"}]}`,
		`{"id":"api-leaf-2","title":"Backend downstream task oauth login","status":"open","priority":2,"issue_type":"task","labels":["Backend"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z","dependencies":[{"issue_id":"api-leaf-2","depends_on_id":"api-leaf","type":"blocks"},{"issue_id":"api-leaf-2","depends_on_id":"ops-root","type":"related"}]}`,
		`{"id":"api-ready-1","title":"Ready backend item 1","status":"open","priority":1,"issue_type":"task","labels":["Backend"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z"}`,
		`{"id":"api-ready-2","title":"Ready backend item 2","status":"open","priority":2,"issue_type":"task","labels":["Backend"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z"}`,
		`{"id":"cyc-1","title":"Cycle node 1","status":"open","priority":2,"issue_type":"task","labels":["cyc"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z","dependencies":[{"issue_id":"cyc-1","depends_on_id":"cyc-2","type":"blocks"}]}`,
		`{"id":"cyc-2","title":"Cycle node 2","status":"open","priority":2,"issue_type":"task","labels":["cyc"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z","dependencies":[{"issue_id":"cyc-2","depends_on_id":"cyc-1","type":"blocks"}]}`,
		`{"id":"gone-tomb","title":"Deleted tombstone","status":"tombstone","priority":3,"issue_type":"task","labels":["Backend"],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z"}`,
	}, "\n") + "\n"
	issuesFile := filepath.Join(beadsDir, "issues.jsonl")
	if err := os.WriteFile(issuesFile, []byte(singleJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1a. --search-weights auto-promotes hybrid mode; explicit --search-mode text fails cleanly.
	fullWeights := `{"text":0.4,"pagerank":0.2,"status":0.15,"impact":0.1,"priority":0.1,"recency":0.05}`
	searchOut, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--search", "oauth login", "--search-weights", fullWeights, "--robot-search")
	if err != nil {
		t.Fatalf("--search-weights auto-hybrid failed: %v\nstderr: %s", err, stderr)
	}
	var searchPayload struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal([]byte(searchOut), &searchPayload); err != nil || searchPayload.Mode != "hybrid" {
		t.Fatalf("expected --search-weights to auto-promote hybrid mode, got err=%v payload=%+v\nraw=%s", err, searchPayload, searchOut)
	}
	if _, _, err := runCommandWithTimeout(t, repoDir, exe, "--search", "oauth", "--search-mode", "text", "--search-weights", fullWeights, "--robot-search"); err == nil {
		t.Fatal("expected --search-mode text with --search-weights to fail")
	}

	// 1b. Transitive cross-label --robot-blocker-chain reaches ops-root even when scoped to --label Backend.
	chainOut, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--robot-blocker-chain", "api-leaf", "--label", "Backend")
	if err != nil {
		t.Fatalf("--robot-blocker-chain failed: %v\nstderr: %s", err, stderr)
	}
	var chainPayload struct {
		Result struct {
			IsBlocked    bool `json:"is_blocked"`
			RootBlockers []struct {
				ID string `json:"id"`
			} `json:"root_blockers"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(chainOut), &chainPayload); err != nil {
		t.Fatalf("decode blocker chain: %v\n%s", err, chainOut)
	}
	if !chainPayload.Result.IsBlocked || len(chainPayload.Result.RootBlockers) != 1 || chainPayload.Result.RootBlockers[0].ID != "ops-root" {
		t.Fatalf("expected transitive root blocker ops-root under --label Backend, got %+v", chainPayload.Result)
	}

	// 1c. --robot-capacity case-insensitive --capacity-label + externally-gated serial chain.
	// Create an isolated gated label chain (gated-1 -> gated-2, where gated-1 is blocked by ops-root).
	gatedJSONL := singleJSONL + strings.Join([]string{
		`{"id":"gated-1","title":"Gated 1","status":"open","priority":1,"issue_type":"task","labels":["GatedTeam"],"estimated_minutes":60,"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z","dependencies":[{"issue_id":"gated-1","depends_on_id":"ops-root","type":"blocks"}]}`,
		`{"id":"gated-2","title":"Gated 2","status":"open","priority":2,"issue_type":"task","labels":["GatedTeam"],"estimated_minutes":60,"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-11-10T00:00:00Z","dependencies":[{"issue_id":"gated-2","depends_on_id":"gated-1","type":"blocks"}]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(issuesFile, []byte(gatedJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	capOut, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--robot-capacity", "--capacity-label", "gatedteam")
	if err != nil {
		t.Fatalf("--robot-capacity failed: %v\nstderr: %s", err, stderr)
	}
	var capPayload struct {
		OpenIssueCount  int      `json:"open_issue_count"`
		ActionableCount int      `json:"actionable_count"`
		SerialMinutes   int      `json:"serial_minutes"`
		CriticalPath    []string `json:"critical_path"`
	}
	if err := json.Unmarshal([]byte(capOut), &capPayload); err != nil {
		t.Fatalf("decode capacity: %v\n%s", err, capOut)
	}
	if capPayload.OpenIssueCount != 2 || capPayload.ActionableCount != 0 || capPayload.SerialMinutes <= 0 || len(capPayload.CriticalPath) != 2 {
		t.Fatalf("expected case-insensitive gatedteam capacity with non-zero 2-hop serial chain, got %+v", capPayload)
	}

	// 1d. --robot-alerts without baseline emits new_cycle on cyc-1<->cyc-2 (capped by --robot-max-results 1),
	// suppresses out-of-scope cycles under --label Backend, and suppresses baseline cycles after --save-baseline.
	alertsOut, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--robot-alerts", "--robot-max-results", "1")
	if err != nil {
		t.Fatalf("--robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	var alertsPayload struct {
		Alerts []struct {
			Type string `json:"type"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal([]byte(alertsOut), &alertsPayload); err != nil || len(alertsPayload.Alerts) != 1 || alertsPayload.Alerts[0].Type != "new_cycle" {
		t.Fatalf("expected 1 new_cycle alert without baseline under --robot-max-results 1, got err=%v payload=%+v\nraw=%s", err, alertsPayload, alertsOut)
	}
	scopedAlertsOut, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--robot-alerts", "--alert-type=new_cycle", "--label", "Backend")
	if err != nil {
		t.Fatalf("scoped --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	var scopedAlertsPayload struct {
		Alerts []struct {
			Type string `json:"type"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal([]byte(scopedAlertsOut), &scopedAlertsPayload); err != nil || len(scopedAlertsPayload.Alerts) != 0 {
		t.Fatalf("expected 0 new_cycle alerts under --label Backend, got err=%v payload=%+v", err, scopedAlertsPayload)
	}
	if _, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--save-baseline", "initial"); err != nil {
		t.Fatalf("--save-baseline failed: %v\nstderr: %s", err, stderr)
	}
	postBLAlertsOut, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--robot-alerts", "--alert-type=new_cycle")
	if err != nil {
		t.Fatalf("post-baseline --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	var postBLAlertsPayload struct {
		Alerts []struct {
			Type string `json:"type"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal([]byte(postBLAlertsOut), &postBLAlertsPayload); err != nil || len(postBLAlertsPayload.Alerts) != 0 {
		t.Fatalf("expected 0 new_cycle alerts after saving baseline, got err=%v payload=%+v", err, postBLAlertsPayload)
	}

	// 1e. --robot-suggest canonical type + --label scoping + --robot-max-results.
	sugOut, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--robot-suggest", "--suggest-type", "cycle_warning", "--label", "Backend")
	if err != nil {
		t.Fatalf("--robot-suggest failed: %v\nstderr: %s", err, stderr)
	}
	if strings.Contains(sugOut, `"cyc-1"`) {
		t.Fatalf("--robot-suggest --label Backend leaked out-of-scope cyc-1:\n%s", sugOut)
	}
	sugCycOut, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--robot-suggest", "--suggest-type", "cycle_warning", "--label", "cyc", "--robot-max-results", "1")
	if err != nil || !strings.Contains(sugCycOut, `"cyc-1"`) {
		t.Fatalf("expected cycle_warning for cyc-1 under --label cyc: err=%v stderr=%s out=%s", err, stderr, sugCycOut)
	}

	// 1f. --robot-plan --robot-max-results caps total items across tracks.
	planOut, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--robot-plan", "--robot-max-results", "2")
	if err != nil {
		t.Fatalf("--robot-plan failed: %v\nstderr: %s", err, stderr)
	}
	var planPayload struct {
		Plan struct {
			Tracks []struct {
				Items []json.RawMessage `json:"items"`
			} `json:"tracks"`
		} `json:"plan"`
	}
	if err := json.Unmarshal([]byte(planOut), &planPayload); err != nil {
		t.Fatalf("decode plan: %v", err)
	}
	totalPlanItems := 0
	for _, tr := range planPayload.Plan.Tracks {
		totalPlanItems += len(tr.Items)
	}
	if totalPlanItems != 2 {
		t.Fatalf("expected --robot-plan --robot-max-results 2 to cap items at 2, got %d", totalPlanItems)
	}

	// 1g. --agents-reset clears declined preference.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	if err := agents.RecordDecline(repoDir, true); err != nil {
		t.Fatalf("RecordDecline: %v", err)
	}
	if agents.ShouldPromptForAgentFile(repoDir) {
		t.Fatal("expected ShouldPromptForAgentFile=false after RecordDecline")
	}
	if _, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--agents-reset"); err != nil {
		t.Fatalf("--agents-reset failed: %v\nstderr: %s", err, stderr)
	}
	if !agents.ShouldPromptForAgentFile(repoDir) {
		t.Fatal("expected --agents-reset to clear saved preference so ShouldPromptForAgentFile=true")
	}

	// 1h. reloadSingleRepoForUI preserves --label scoping and readiness across reloads.
	loadedRes, err := reloadSingleRepoForUI(context.Background(), datasource.DataSource{Type: datasource.SourceTypeJSONLLocal, Path: issuesFile}, "Backend", "")
	if err != nil {
		t.Fatalf("reloadSingleRepoForUI: %v", err)
	}
	if !loadedRes.CandidateIDs["api-leaf"] || loadedRes.CandidateIDs["ops-root"] {
		t.Fatalf("reloadSingleRepoForUI CandidateIDs mismatch: %v", loadedRes.CandidateIDs)
	}
	if loadedRes.Authority == nil || loadedRes.Authority.Ready("api-leaf", time.Now()) {
		t.Fatalf("reloadSingleRepoForUI lost full-source readiness gate on api-leaf")
	}

	// 1i. --agent-brief insights.json + helpers.md jq parity, --export-pages non-blocking deps + tombstone exclusion, and hooks enforcement.
	briefDir := filepath.Join(repoDir, "brief-bundle")
	if _, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--agent-brief", briefDir); err != nil {
		t.Fatalf("--agent-brief failed: %v\nstderr: %s", err, stderr)
	}
	insightsBytes, err := os.ReadFile(filepath.Join(briefDir, "insights.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, wantKey := range []string{`"full_stats"`, `"pagerank"`, `"Velocity"`, `"Bottlenecks"`} {
		if !strings.Contains(string(insightsBytes), wantKey) {
			t.Fatalf("agent-brief insights.json missing %s:\n%s", wantKey, insightsBytes)
		}
	}
	helpersBytes, err := os.ReadFile(filepath.Join(briefDir, "helpers.md"))
	if err != nil || strings.Contains(string(helpersBytes), ".top_pagerank") {
		t.Fatalf("helpers.md still contains broken .top_pagerank query: err=%v\n%s", err, helpersBytes)
	}

	pagesDir := filepath.Join(repoDir, "pages-bundle")
	if _, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--export-pages", pagesDir, "--pages-include-closed=false", "--pages-include-history=false"); err != nil {
		t.Fatalf("--export-pages failed: %v\nstderr: %s", err, stderr)
	}
	exportDB, err := sql.Open("sqlite", filepath.Join(pagesDir, "beads.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer exportDB.Close()
	var tombCount, relatedCount int
	if err := exportDB.QueryRow(`SELECT COUNT(*) FROM issues WHERE id = 'gone-tomb'`).Scan(&tombCount); err != nil || tombCount != 0 {
		t.Fatalf("tombstone leaked into beads.sqlite3 when --pages-include-closed=false: count=%d err=%v", tombCount, err)
	}
	if err := exportDB.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE issue_id = 'api-leaf-2' AND depends_on_id = 'ops-root' AND type = 'related'`).Scan(&relatedCount); err != nil || relatedCount != 1 {
		t.Fatalf("non-blocking 'related' dependency stripped from beads.sqlite3: count=%d err=%v", relatedCount, err)
	}

	if runtime.GOOS != "windows" {
		bvCfgDir := filepath.Join(repoDir, ".bv")
		if err := os.MkdirAll(bvCfgDir, 0o755); err != nil {
			t.Fatal(err)
		}
		hookLog := filepath.Join(repoDir, "hook.log")
		hooksYAML := fmt.Sprintf("hooks:\n  pre-export:\n    - command: \"printf 'pre:%%s\\n' \\\"$BV_EXPORT_FORMAT\\\" >> %s\"\n      on_error: fail\n  post-export:\n    - command: \"printf 'post:%%s\\n' \\\"$BV_EXPORT_PATH\\\" >> %s\"\n", hookLog, hookLog)
		if err := os.WriteFile(filepath.Join(bvCfgDir, "hooks.yaml"), []byte(hooksYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		hookDigest := func(dir string, extraArgs ...string) string {
			args := append(append([]string{}, extraArgs...), "--hooks-info")
			out, hStderr, hErr := runCommandWithTimeout(t, dir, exe, args...)
			if hErr != nil {
				t.Fatalf("--hooks-info failed: %v\nstderr: %s", hErr, hStderr)
			}
			var info struct {
				Digest string           `json:"digest"`
				Hooks  map[string][]any `json:"hooks"`
			}
			if err := json.Unmarshal([]byte(out), &info); err != nil || info.Digest == "" {
				t.Fatalf("decode --hooks-info: err=%v out=%s", err, out)
			}
			return info.Digest
		}
		digest1 := hookDigest(repoDir)
		graphFile := filepath.Join(repoDir, "g.dot")
		if _, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--export-graph", graphFile, "--trust-hooks", digest1); err != nil {
			t.Fatalf("--export-graph --trust-hooks failed: %v\nstderr: %s", err, stderr)
		}
		pbFile := filepath.Join(repoDir, "pb.md")
		if _, stderr, err := runCommandWithTimeout(t, repoDir, exe, "--priority-brief", pbFile, "--trust-hooks", digest1); err != nil {
			t.Fatalf("--priority-brief --trust-hooks failed: %v\nstderr: %s", err, stderr)
		}
		logged, err := os.ReadFile(hookLog)
		if err != nil || !strings.Contains(string(logged), "pre:dot") || !strings.Contains(string(logged), "pre:markdown") || !strings.Contains(string(logged), "post:"+pbFile) {
			t.Fatalf("expected pre/post hooks to run for --export-graph and --priority-brief, got err=%v log=%q", err, string(logged))
		}

		// Failing pre-export hook must abort --agent-brief BEFORE creating the output directory.
		failHooksYAML := "hooks:\n  pre-export:\n    - command: \"exit 1\"\n      on_error: fail\n"
		if err := os.WriteFile(filepath.Join(bvCfgDir, "hooks.yaml"), []byte(failHooksYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		digestFail := hookDigest(repoDir)
		abortedBriefDir := filepath.Join(repoDir, "aborted-brief")
		if _, _, err := runCommandWithTimeout(t, repoDir, exe, "--agent-brief", abortedBriefDir, "--trust-hooks", digestFail); err == nil {
			t.Fatal("expected failing pre-export hook to abort --agent-brief")
		}
		if _, statErr := os.Stat(abortedBriefDir); !os.IsNotExist(statErr) {
			t.Fatalf("failing pre-export hook created %s prematurely", abortedBriefDir)
		}
	}

	// 2. Multi-repo --workspace git correlation end-to-end (history, bead-history, file-beads, orphans, feedback, stats, export-pages history.json, hooks-info).
	wsRoot := t.TempDir()
	initGitRepo := func(dir, prefix, localID, codeFile, commitMsg string) string {
		if err := os.MkdirAll(filepath.Join(dir, ".beads"), 0o755); err != nil {
			t.Fatal(err)
		}
		runGit := func(args ...string) string {
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@example.com",
				"GIT_COMMITTER_NAME=Alice", "GIT_COMMITTER_EMAIL=alice@example.com",
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
			}
			return strings.TrimSpace(string(out))
		}
		runGit("init", "-q", "-b", "main")
		issueLine := fmt.Sprintf(`{"id":"%s","title":"%s feature","status":"in_progress","priority":1,"issue_type":"feature","assignee":"Alice","created_at":"2026-11-01T00:00:00Z","updated_at":"2026-11-02T00:00:00Z"}`+"\n", localID, prefix)
		if err := os.WriteFile(filepath.Join(dir, ".beads", "issues.jsonl"), []byte(issueLine), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", ".beads/issues.jsonl")
		runGit("commit", "-q", "-m", "track "+localID)
		if err := os.WriteFile(filepath.Join(dir, codeFile), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", codeFile)
		runGit("commit", "-q", "-m", commitMsg)
		return runGit("rev-parse", "HEAD")
	}

	apiSHA := initGitRepo(filepath.Join(wsRoot, "api"), "API", "101", "handler.go", "feat: implement 101 handler")
	_ = initGitRepo(filepath.Join(wsRoot, "web"), "WEB", "202", "ui.tsx", "feat: implement 202 view")

	wsBvDir := filepath.Join(wsRoot, ".bv")
	if err := os.MkdirAll(wsBvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wsConfig := filepath.Join(wsBvDir, "workspace.yaml")
	wsYAML := "name: multi\nrepos:\n  - name: api\n    path: api\n    prefix: api-\n  - name: web\n    path: web\n    prefix: web-\ndiscovery:\n  enabled: false\n"
	if err := os.WriteFile(wsConfig, []byte(wsYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsBvDir, "hooks.yaml"), []byte("hooks:\n  pre-export:\n    - command: \"true\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// --hooks-info --workspace resolves workspace .bv/hooks.yaml even when run from an empty CWD.
	emptyCWD := t.TempDir()
	hooksInfoOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--hooks-info")
	var wsHookInfo struct {
		Digest string           `json:"digest"`
		Hooks  map[string][]any `json:"hooks"`
	}
	if err != nil || json.Unmarshal([]byte(hooksInfoOut), &wsHookInfo) != nil || wsHookInfo.Digest == "" || len(wsHookInfo.Hooks["pre-export"]) != 1 {
		t.Fatalf("--hooks-info --workspace failed to load workspace hooks: err=%v stderr=%s out=%s", err, stderr, hooksInfoOut)
	}

	wsHistOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-history")
	if err != nil {
		t.Fatalf("--workspace --robot-history failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(wsHistOut, `"api-101"`) || !strings.Contains(wsHistOut, `"web-202"`) {
		t.Fatalf("expected both api-101 and web-202 in --workspace --robot-history:\n%s", wsHistOut)
	}

	// --robot-history --min-confidence 0.99 recomputes TotalCommits / MethodDistribution cleanly.
	wsHighConfOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-history", "--min-confidence", "0.99")
	if err != nil {
		t.Fatalf("--workspace --robot-history --min-confidence failed: %v\nstderr: %s", err, stderr)
	}
	var highConfPayload struct {
		Stats correlation.HistoryStats `json:"stats"`
	}
	if err := json.Unmarshal([]byte(wsHighConfOut), &highConfPayload); err != nil {
		t.Fatalf("decode high-conf history: %v", err)
	}
	if highConfPayload.Stats.BeadsWithCommits == 0 && highConfPayload.Stats.TotalCommits != 0 {
		t.Fatalf("TotalCommits not recomputed after --min-confidence filter: %+v", highConfPayload.Stats)
	}

	// --workspace --robot-file-beads works for both qualified api/handler.go and bare handler.go.
	for _, q := range []string{"api/handler.go", "handler.go"} {
		fbOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-file-beads", q)
		if err != nil || !strings.Contains(fbOut, `"api-101"`) {
			t.Fatalf("--workspace --robot-file-beads %s failed: err=%v stderr=%s out=%s", q, err, stderr, fbOut)
		}
	}

	// --workspace --robot-confirm-correlation + --robot-explain-correlation + --robot-correlation-stats.
	if _, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-confirm-correlation", apiSHA+":api-101", "--correlation-reason", "verified in test"); err != nil {
		t.Fatalf("--workspace --robot-confirm-correlation failed: %v\nstderr: %s", err, stderr)
	}
	expOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-explain-correlation", apiSHA+":api-101")
	if err != nil || !strings.Contains(expOut, "confirmed by feedback") {
		t.Fatalf("--workspace --robot-explain-correlation missing stored feedback: err=%v stderr=%s out=%s", err, stderr, expOut)
	}
	statsOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-correlation-stats")
	if err != nil || !strings.Contains(statsOut, `"confirmed": 1`) && !strings.Contains(statsOut, `"confirmed":1`) {
		t.Fatalf("--workspace --robot-correlation-stats missing confirmed count: err=%v stderr=%s out=%s", err, stderr, statsOut)
	}

	// --workspace --export-pages produces non-empty data/history.json!
	wsPagesDir := filepath.Join(wsRoot, "ws-pages")
	if _, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--export-pages", wsPagesDir, "--trust-hooks", wsHookInfo.Digest); err != nil {
		t.Fatalf("--workspace --export-pages failed: %v\nstderr: %s", err, stderr)
	}
	wsHistJSON, err := os.ReadFile(filepath.Join(wsPagesDir, "data", "history.json"))
	if err != nil || !strings.Contains(string(wsHistJSON), `"commits"`) || !strings.Contains(string(wsHistJSON), `"api-101"`) || !strings.Contains(string(wsHistJSON), `"web-202"`) {
		t.Fatalf("expected --workspace --export-pages to emit populated data/history.json with both member repos, got err=%v body=%s", err, string(wsHistJSON))
	}

	// --workspace glob --robot-file-beads "*.go" and bare --robot-impact handler.go resolve prefixed files.
	globFBOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-file-beads", "*.go")
	if err != nil || !strings.Contains(globFBOut, `"api-101"`) {
		t.Fatalf("--workspace --robot-file-beads *.go failed: err=%v stderr=%s out=%s", err, stderr, globFBOut)
	}
	impactOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-impact", "handler.go")
	if err != nil || !strings.Contains(impactOut, `"api-101"`) {
		t.Fatalf("--workspace --robot-impact handler.go failed: err=%v stderr=%s out=%s", err, stderr, impactOut)
	}

	// --workspace sprint commands aggregate member sprints, qualify bead IDs, and disambiguate colliding sprint IDs.
	apiSprint := `{"id":"sprint-1","name":"Sprint 1","start_date":"2026-11-01T00:00:00Z","end_date":"2026-11-30T00:00:00Z","bead_ids":["101"]}` + "\n"
	webSprint := `{"id":"sprint-1","name":"Sprint 1","start_date":"2026-11-01T00:00:00Z","end_date":"2026-11-30T00:00:00Z","bead_ids":["202"]}` + "\n" +
		`{"id":"web-only","name":"Web Unique","start_date":"2026-11-01T00:00:00Z","end_date":"2026-11-30T00:00:00Z","bead_ids":["202"]}` + "\n"
	if err := os.WriteFile(filepath.Join(wsRoot, "api", ".beads", "sprints.jsonl"), []byte(apiSprint), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, "web", ".beads", "sprints.jsonl"), []byte(webSprint), 0o644); err != nil {
		t.Fatal(err)
	}
	wsSprintsOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-sprint-list")
	if err != nil || !strings.Contains(wsSprintsOut, `"api:sprint-1"`) || !strings.Contains(wsSprintsOut, `"web:sprint-1"`) || !strings.Contains(wsSprintsOut, `"api-101"`) || !strings.Contains(wsSprintsOut, `"web-202"`) {
		t.Fatalf("--workspace --robot-sprint-list failed to aggregate/qualify sprints: err=%v stderr=%s out=%s", err, stderr, wsSprintsOut)
	}
	wsSprintShowOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-sprint-show", "api:sprint-1")
	if err != nil || !strings.Contains(wsSprintShowOut, `"api-101"`) {
		t.Fatalf("--workspace --robot-sprint-show api:sprint-1 failed: err=%v stderr=%s out=%s", err, stderr, wsSprintShowOut)
	}
	wsUniqueSprintOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-sprint-show", "web-only")
	if err != nil || !strings.Contains(wsUniqueSprintOut, `"web-202"`) {
		t.Fatalf("--workspace --robot-sprint-show web-only failed: err=%v stderr=%s out=%s", err, stderr, wsUniqueSprintOut)
	}

	// 3. Round 1 adversarial regressions:
	//    - Pinned open P0 is withheld from --robot-next and alters data_hash vs unpinned
	//    - --robot-alerts without .bv/baseline.json emits new_cycle
	//    - --robot-diff --diff-since counts dependency-blocked open issues
	//    - --limit works in flag-mode for --robot-search, --robot-history, and --emit-script
	advDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(advDir, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	runAdvGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = advDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@example.com",
			"GIT_COMMITTER_NAME=Alice", "GIT_COMMITTER_EMAIL=alice@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, advDir, err, out)
		}
	}
	runAdvGit("init", "-q", "-b", "main")
	baseJSONL := strings.Join([]string{
		`{"id":"pin-0","title":"Pinned P0 charter","status":"open","priority":0,"issue_type":"task","pinned":false,"created_at":"2026-11-01T00:00:00Z","updated_at":"2026-11-02T00:00:00Z"}`,
		`{"id":"work-2","title":"Claimable P2 feature","status":"open","priority":2,"issue_type":"task","created_at":"2026-11-01T00:00:00Z","updated_at":"2026-11-02T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(advDir, ".beads", "issues.jsonl"), []byte(baseJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	runAdvGit("add", ".beads/issues.jsonl")
	runAdvGit("commit", "-q", "-m", "initial unpinned")

	unpinnedNextOut, stderr, err := runCommandWithTimeout(t, advDir, exe, "--robot-next")
	if err != nil {
		t.Fatalf("unpinned --robot-next failed: %v\nstderr: %s", err, stderr)
	}
	var unpinnedNext robotNextOutput
	if err := json.Unmarshal([]byte(unpinnedNextOut), &unpinnedNext); err != nil || unpinnedNext.DiagnosticTopPick == nil || unpinnedNext.DiagnosticTopPick.ID != "pin-0" {
		t.Fatalf("expected unpinned P0 to win --robot-next diagnostic_top_pick, got %+v (err=%v)\nraw=%s", unpinnedNext, err, unpinnedNextOut)
	}

	pinnedAndCycleJSONL := strings.Join([]string{
		`{"id":"pin-0","title":"Pinned P0 charter","status":"open","priority":0,"issue_type":"task","pinned":true,"created_at":"2026-11-01T00:00:00Z","updated_at":"2026-11-02T00:00:00Z"}`,
		`{"id":"work-2","title":"Claimable P2 feature","status":"open","priority":2,"issue_type":"task","created_at":"2026-11-01T00:00:00Z","updated_at":"2026-11-02T00:00:00Z"}`,
		`{"id":"dep-blocked","title":"Blocked by work-2","status":"open","priority":1,"issue_type":"task","created_at":"2026-11-01T00:00:00Z","updated_at":"2026-11-02T00:00:00Z","dependencies":[{"issue_id":"dep-blocked","depends_on_id":"work-2","type":"blocks"}]}`,
		`{"id":"cyc-1","title":"Cycle A","status":"open","priority":1,"issue_type":"bug","created_at":"2026-11-01T00:00:00Z","updated_at":"2026-11-02T00:00:00Z","dependencies":[{"issue_id":"cyc-1","depends_on_id":"cyc-2","type":"blocks"}]}`,
		`{"id":"cyc-2","title":"Cycle B","status":"open","priority":1,"issue_type":"bug","created_at":"2026-11-01T00:00:00Z","updated_at":"2026-11-02T00:00:00Z","dependencies":[{"issue_id":"cyc-2","depends_on_id":"cyc-1","type":"blocks"}]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(advDir, ".beads", "issues.jsonl"), []byte(pinnedAndCycleJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	// Verify pinned:true flips data_hash and withholds pin-0 from --robot-next + robotNextClaimablePick:
	twoRowPinned := strings.Replace(baseJSONL, `"pinned":false`, `"pinned":true`, 1)
	hashDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(hashDir, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hashDir, ".beads", "issues.jsonl"), []byte(twoRowPinned), 0o644); err != nil {
		t.Fatal(err)
	}
	pinnedTwoRowOut, stderr, err := runCommandWithTimeout(t, hashDir, exe, "--robot-next")
	if err != nil {
		t.Fatalf("pinned 2-row --robot-next failed: %v\nstderr: %s", err, stderr)
	}
	var pinnedTwoRow robotNextOutput
	if err := json.Unmarshal([]byte(pinnedTwoRowOut), &pinnedTwoRow); err != nil {
		t.Fatalf("decode pinned 2-row --robot-next: %v", err)
	}
	if pinnedTwoRow.DiagnosticTopPick == nil || pinnedTwoRow.DiagnosticTopPick.ID != "work-2" {
		t.Fatalf("expected pinned P0 to be withheld so work-2 is recommended by --robot-next, got %+v\nraw: %s", pinnedTwoRow, pinnedTwoRowOut)
	}
	if pinnedTwoRow.DataHash == unpinnedNext.DataHash {
		t.Fatalf("expected pinned:true to change data_hash vs pinned:false, both were %s", pinnedTwoRow.DataHash)
	}
	directIssues := []model.Issue{
		{ID: "pin-1", Status: model.StatusOpen, IssueType: model.TypeTask, Pinned: true},
		{ID: "eph-1", Status: model.StatusOpen, IssueType: model.TypeTask, Ephemeral: true},
		{ID: "tpl-1", Status: model.StatusOpen, IssueType: model.TypeTask, IsTemplate: true},
		{ID: "ok-1", Status: model.StatusOpen, IssueType: model.TypeTask},
	}
	directPick, _, _, ok := robotNextClaimablePick([]analysis.TopPick{{ID: "pin-1"}, {ID: "eph-1"}, {ID: "tpl-1"}, {ID: "ok-1"}}, directIssues, nil, time.Now())
	if !ok || directPick.ID != "ok-1" {
		t.Fatalf("expected robotNextClaimablePick to reject pinned/ephemeral/template picks and select ok-1, got ok=%v pick=%+v", ok, directPick)
	}

	// --robot-alerts without .bv/baseline.json emits new_cycle for cyc-1 <-> cyc-2.
	alertsNoBLOut, stderr, err := runCommandWithTimeout(t, advDir, exe, "--robot-alerts", "--alert-type=new_cycle")
	if err != nil {
		t.Fatalf("--robot-alerts without baseline failed: %v\nstderr: %s", err, stderr)
	}
	var alertsNoBLPayload struct {
		Alerts []struct {
			Type string `json:"type"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal([]byte(alertsNoBLOut), &alertsNoBLPayload); err != nil || len(alertsNoBLPayload.Alerts) != 1 || alertsNoBLPayload.Alerts[0].Type != "new_cycle" {
		t.Fatalf("expected --robot-alerts without baseline to emit 1 new_cycle alert, got err=%v payload=%+v out=%s", err, alertsNoBLPayload, alertsNoBLOut)
	}

	// --robot-diff --diff-since HEAD~0 vs working tree counts dependency-blocked open issues (dep-blocked + cyc-1 + cyc-2 = 3).
	diffOut, stderr, err := runCommandWithTimeout(t, advDir, exe, "--robot-diff", "--diff-since", "HEAD")
	if err != nil {
		t.Fatalf("--robot-diff --diff-since HEAD failed: %v\nstderr: %s", err, stderr)
	}
	var diffPayload struct {
		Diff struct {
			MetricDeltas struct {
				BlockedIssues int `json:"blocked_issues"`
			} `json:"metric_deltas"`
		} `json:"diff"`
	}
	if err := json.Unmarshal([]byte(diffOut), &diffPayload); err != nil || diffPayload.Diff.MetricDeltas.BlockedIssues < 1 {
		t.Fatalf("expected --robot-diff --diff-since HEAD to count dependency-blocked open issues (>0), got err=%v payload=%+v raw=%s", err, diffPayload, diffOut)
	}

	// Flag-mode --limit alias works on --robot-search, --robot-history, and --emit-script.
	searchLimOut, stderr, err := runCommandWithTimeout(t, advDir, exe, "--robot-search", "--search", "Cycle", "--limit", "1")
	if err != nil || !strings.Contains(searchLimOut, `"limit": 1`) && !strings.Contains(searchLimOut, `"limit":1`) {
		t.Fatalf("flag-mode --robot-search --limit 1 failed: err=%v stderr=%s out=%s", err, stderr, searchLimOut)
	}
	histLimOut, stderr, err := runCommandWithTimeout(t, advDir, exe, "--robot-history", "--limit", "1")
	if err != nil || !strings.Contains(histLimOut, `"limit": 1`) && !strings.Contains(histLimOut, `"limit":1`) {
		t.Fatalf("flag-mode --robot-history --limit 1 failed: err=%v stderr=%s out=%s", err, stderr, histLimOut)
	}
	scriptLimOut, stderr, err := runCommandWithTimeout(t, advDir, exe, "--emit-script", "--limit", "1")
	if err != nil || !strings.Contains(scriptLimOut, "# Top 1 recommendations") {
		t.Fatalf("flag-mode --emit-script --limit 1 failed: err=%v stderr=%s out=%s", err, stderr, scriptLimOut)
	}

	// 5. Round 2 parity: all 6 --limit CLI/subcommand forms succeed with exit 0.
	if err := os.WriteFile(filepath.Join(advDir, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runAdvGit("add", "app.go", ".beads/issues.jsonl")
	runAdvGit("commit", "-q", "-m", "feat: touch app.go for work-2")
	for _, limArgs := range [][]string{
		{"next", "--limit", "1", "--json"},
		{"causality", "work-2", "--limit", "5"},
		{"impact", "app.go", "--limit", "5"},
		{"impact-network", "work-2", "--limit", "5"},
		{"--robot-impact", "app.go", "--limit", "5"},
		{"--robot-impact-network", "work-2", "--limit", "5"},
	} {
		if limOut, limErrStr, limErr := runCommandWithTimeout(t, advDir, exe, limArgs...); limErr != nil {
			t.Fatalf("args %v failed: err=%v stderr=%s out=%s", limArgs, limErr, limErrStr, limOut)
		}
	}
	// Nonexistent bead ID that appears in a commit message ("feat") must still fail --robot-causality cleanly.
	if _, featErrStr, featErr := runCommandWithTimeout(t, advDir, exe, "--robot-causality", "feat"); featErr == nil || !strings.Contains(featErrStr, "Bead not found") {
		t.Fatalf("expected nonexistent word 'feat' to fail --robot-causality with Bead not found, got err=%v stderr=%s", featErr, featErrStr)
	}

	// 6. --robot-suggest --suggest-type stale exits 1 with explicit guidance instead of a silent empty result.
	if _, staleErrStr, staleErr := runCommandWithTimeout(t, advDir, exe, "--robot-suggest", "--suggest-type", "stale"); staleErr == nil || !strings.Contains(staleErrStr, "--robot-alerts --alert-type=stale_issue") {
		t.Fatalf("expected --suggest-type stale to exit 1 with alert-type hint, got err=%v stderr=%s", staleErr, staleErrStr)
	}

	// 7. Deleted & tombstoned beads remain queryable in --bead-history and --robot-causality (single-repo & workspace).
	tombLine := `{"id":"101","title":"Legacy auth","status":"tombstone","priority":2,"issue_type":"task"}` + "\n"
	if err := os.WriteFile(filepath.Join(wsRoot, "api", ".beads", "issues.jsonl"), []byte(tombLine), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, gitArgs := range [][]string{
		{"-C", filepath.Join(wsRoot, "api"), "add", ".beads/issues.jsonl"},
		{"-C", filepath.Join(wsRoot, "api"), "commit", "-q", "-m", "tombstone 101"},
	} {
		cmd := exec.Command("git", gitArgs...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@example.com",
			"GIT_COMMITTER_NAME=Alice", "GIT_COMMITTER_EMAIL=alice@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", gitArgs, err, out)
		}
	}
	// Single-repo tombstoned 101
	srHistOut, stderr, err := runCommandWithTimeout(t, filepath.Join(wsRoot, "api"), exe, "--bead-history", "101", "--robot-history")
	if err != nil || !strings.Contains(srHistOut, `"101"`) || !strings.Contains(srHistOut, `"Legacy auth"`) {
		t.Fatalf("single-repo tombstoned --bead-history 101 failed: err=%v stderr=%s out=%s", err, stderr, srHistOut)
	}
	srCausOut, stderr, err := runCommandWithTimeout(t, filepath.Join(wsRoot, "api"), exe, "--robot-causality", "101")
	if err != nil || !strings.Contains(srCausOut, `"101"`) {
		t.Fatalf("single-repo tombstoned --robot-causality 101 failed: err=%v stderr=%s out=%s", err, stderr, srCausOut)
	}
	// Workspace tombstoned api-101
	wsTombHistOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--bead-history", "api-101", "--robot-history")
	if err != nil || !strings.Contains(wsTombHistOut, `"api-101"`) || !strings.Contains(wsTombHistOut, `"Legacy auth"`) {
		t.Fatalf("workspace tombstoned --bead-history api-101 failed: err=%v stderr=%s out=%s", err, stderr, wsTombHistOut)
	}
	wsTombCausOut, stderr, err := runCommandWithTimeout(t, emptyCWD, exe, "--workspace", wsConfig, "--robot-causality", "api-101")
	if err != nil || !strings.Contains(wsTombCausOut, `"api-101"`) {
		t.Fatalf("workspace tombstoned --robot-causality api-101 failed: err=%v stderr=%s out=%s", err, stderr, wsTombCausOut)
	}

	// 8. Multi-.beads monorepo workspace correlation, orphans, and root-repo/--repo sprint scoping (Config A & Config B).
	monoDir := t.TempDir()
	runGitMono := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = monoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGitMono("init", "-q")
	for _, dir := range []string{
		filepath.Join(monoDir, ".beads"),
		filepath.Join(monoDir, "services", "api", ".beads"),
		filepath.Join(monoDir, "services", "web", ".beads"),
		filepath.Join(monoDir, ".bv"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sprintStart := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	sprintEnd := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	if err := os.WriteFile(filepath.Join(monoDir, ".beads", "issues.jsonl"), []byte(`{"id":"1","title":"Root issue","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoDir, ".beads", "sprints.jsonl"), []byte(fmt.Sprintf(`{"id":"s1","name":"Sprint 1","start_date":%q,"end_date":%q,"bead_ids":["1"]}`+"\n", sprintStart, sprintEnd)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoDir, "services", "api", ".beads", "issues.jsonl"), []byte(
		`{"id":"1","title":"API auth","status":"in_progress","priority":1,"issue_type":"task"}`+"\n"+
			`{"id":"2","title":"API rate limit","status":"open","priority":2,"issue_type":"task"}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoDir, "services", "api", ".beads", "sprints.jsonl"), []byte(fmt.Sprintf(`{"id":"s1","name":"Sprint 1","start_date":%q,"end_date":%q,"bead_ids":["1"]}`+"\n", sprintStart, sprintEnd)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoDir, "services", "web", ".beads", "issues.jsonl"), []byte(`{"id":"1","title":"Web shell","status":"in_progress","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoDir, "services", "api", "srv.go"), []byte("package api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoDir, "services", "web", "app.tsx"), []byte("export const x = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitMono("add", ".")
	runGitMono("commit", "-q", "-m", "initial monorepo stores and code")

	// Expand api sprint s1 scope to add bead "2" so --robot-burndown exercises computeSprintScopeChangesForContext.
	if err := os.WriteFile(filepath.Join(monoDir, "services", "api", ".beads", "sprints.jsonl"), []byte(fmt.Sprintf(`{"id":"s1","name":"Sprint 1","start_date":%q,"end_date":%q,"bead_ids":["1","2"]}`+"\n", sprintStart, sprintEnd)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoDir, "services", "web", "orphan.tsx"), []byte("export const y = 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitMono("add", ".")
	runGitMono("commit", "-q", "-m", "fix: unlinked web tweak and api sprint scope update")

	// Also commit a root .beads/sprints.jsonl change paired with services/web/orphan.tsx
	// to verify --repo root --robot-orphans ignores tracker files when scoping code commits ([BUG R4-2C]).
	if err := os.WriteFile(filepath.Join(monoDir, ".beads", "sprints.jsonl"), []byte(fmt.Sprintf(`{"id":"s1","name":"Sprint 1 v2","start_date":%q,"end_date":%q,"bead_ids":["1"]}`+"\n", sprintStart, sprintEnd)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoDir, "services", "web", "orphan.tsx"), []byte("export const y = 3;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitMono("add", ".beads/sprints.jsonl", "services/web/orphan.tsx")
	runGitMono("commit", "-q", "-m", "fix: web orphan tweak alongside root sprint metadata")

	wsCfgA := filepath.Join(monoDir, ".bv", "ws-a.yaml")
	wsYAMLA := "name: mono-a\nrepos:\n  - name: root\n    path: .\n    prefix: root-\n  - name: api\n    path: .\n    beads_path: services/api/.beads\n    prefix: api-\n  - name: web\n    path: .\n    beads_path: services/web/.beads\n    prefix: web-\ndiscovery:\n  enabled: false\n"
	if err := os.WriteFile(wsCfgA, []byte(wsYAMLA), 0o644); err != nil {
		t.Fatal(err)
	}
	wsCfgB := filepath.Join(monoDir, ".bv", "ws-b.yaml")
	wsYAMLB := "name: mono-b\nrepos:\n  - name: root\n    path: .\n    prefix: root-\n  - name: api\n    path: services/api\n    prefix: api-\n  - name: web\n    path: services/web\n    prefix: web-\ndiscovery:\n  enabled: false\n"
	if err := os.WriteFile(wsCfgB, []byte(wsYAMLB), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, cfgPath := range []string{wsCfgA, wsCfgB} {
		mHistOut, stderr, err := runCommandWithTimeout(t, monoDir, exe, "--workspace", cfgPath, "--robot-history")
		if err != nil || !strings.Contains(mHistOut, `"api-1"`) || !strings.Contains(mHistOut, `"web-1"`) {
			t.Fatalf("monorepo (%s) --robot-history failed: err=%v stderr=%s out=%s", filepath.Base(cfgPath), err, stderr, mHistOut)
		}
		mOrphOut, stderr, err := runCommandWithTimeout(t, monoDir, exe, "--workspace", cfgPath, "--robot-orphans")
		if err != nil || !strings.Contains(mOrphOut, `"stats"`) {
			t.Fatalf("monorepo (%s) --robot-orphans failed: err=%v stderr=%s out=%s", filepath.Base(cfgPath), err, stderr, mOrphOut)
		}
		// [BUG R4-2C]: --repo root and --repo api must NOT be contaminated by web code commits that also touched .beads/sprints.jsonl or services/api/.beads/sprints.jsonl.
		rootOrphOut, stderr, err := runCommandWithTimeout(t, monoDir, exe, "--workspace", cfgPath, "--repo", "root", "--robot-orphans", "--orphans-min-score", "0")
		if err != nil || strings.Contains(rootOrphOut, "orphan.tsx") {
			t.Fatalf("monorepo (%s) --repo root --robot-orphans leaked web orphan.tsx: err=%v stderr=%s out=%s", filepath.Base(cfgPath), err, stderr, rootOrphOut)
		}
		var rootOrphRep correlation.OrphanReport
		if err := json.Unmarshal([]byte(rootOrphOut), &rootOrphRep); err != nil || rootOrphRep.Stats.TotalCommits != 0 || rootOrphRep.Stats.OrphanCount != 0 {
			t.Fatalf("monorepo (%s) --repo root --robot-orphans expected TotalCommits=0 OrphanCount=0, got err=%v stats=%+v", filepath.Base(cfgPath), err, rootOrphRep.Stats)
		}
		apiOrphOut, stderr, err := runCommandWithTimeout(t, monoDir, exe, "--workspace", cfgPath, "--repo", "api", "--robot-orphans", "--orphans-min-score", "0")
		if err != nil || strings.Contains(apiOrphOut, "orphan.tsx") {
			t.Fatalf("monorepo (%s) --repo api --robot-orphans leaked web orphan.tsx: err=%v stderr=%s out=%s", filepath.Base(cfgPath), err, stderr, apiOrphOut)
		}
		// Root-repo sprint BeadIDs qualified ("root-1") and colliding sprint IDs disambiguated ("root:s1", "api:s1").
		spListOut, stderr, err := runCommandWithTimeout(t, monoDir, exe, "--workspace", cfgPath, "--robot-sprint-list")
		if err != nil || !strings.Contains(spListOut, `"root-1"`) || !strings.Contains(spListOut, `"root:s1"`) || !strings.Contains(spListOut, `"api:s1"`) {
			t.Fatalf("monorepo (%s) --robot-sprint-list root qualification/disambiguation failed: err=%v stderr=%s out=%s", filepath.Base(cfgPath), err, stderr, spListOut)
		}
		// --repo api scopes sprints to api ONLY (no root-1).
		spApiOut, stderr, err := runCommandWithTimeout(t, monoDir, exe, "--workspace", cfgPath, "--repo", "api", "--robot-sprint-list")
		if err != nil || strings.Contains(spApiOut, `"root-1"`) || !strings.Contains(spApiOut, `"api-1"`) {
			t.Fatalf("monorepo (%s) --repo api --robot-sprint-list failed to scope sprints: err=%v stderr=%s out=%s", filepath.Base(cfgPath), err, stderr, spApiOut)
		}
		// --robot-burndown api:s1 emits qualified ScopeChanges ("api-2").
		burnOut, stderr, err := runCommandWithTimeout(t, monoDir, exe, "--workspace", cfgPath, "--robot-burndown", "api:s1")
		if err != nil || !strings.Contains(burnOut, `"api-2"`) {
			t.Fatalf("monorepo (%s) --robot-burndown api:s1 missing qualified scope change api-2: err=%v stderr=%s out=%s", filepath.Base(cfgPath), err, stderr, burnOut)
		}
	}

	// 9. Round 3 CLI/workspace/scoping regressions:
	//    - Single-repo BEADS_DIR=<custom-tracker> without <repo>/.beads on --robot-history, --robot-orphans, --export-pages, --export-graph
	//    - newScopedSnapshotForCLI / --robot-diff ActionableCount > 0 and parked/deferred excluded from BlockedCount
	//    - Config-A monorepo without root .beads: feedback store routing, --repo scoping on history/orphans/stats,
	//      qualified explicit alias matching ("feat(api-1)"), colliding bd-1 subtree disambiguation, deleted native "api-99",
	//      and --export-pages history.json generation.
	runWithEnv := func(dir string, extraEnv []string, args ...string) (string, string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(), "BV_NO_BROWSER=1", "BV_TEST_MODE=1"), extraEnv...)
		var stdout, stderrBuf bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderrBuf
		runErr := cmd.Run()
		if ctx.Err() == context.DeadlineExceeded {
			t.Fatalf("command %v timed out\nstdout:\n%s\nstderr:\n%s", args, stdout.String(), stderrBuf.String())
		}
		return stdout.String(), stderrBuf.String(), runErr
	}

	// 9a. Single-repo custom BEADS_DIR (no .beads directory at repo root)
	customRepo := t.TempDir()
	runGitCustom := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = customRepo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Custom", "GIT_AUTHOR_EMAIL=custom@example.com",
			"GIT_COMMITTER_NAME=Custom", "GIT_COMMITTER_EMAIL=custom@example.com",
		)
		out, gitErr := cmd.CombinedOutput()
		if gitErr != nil {
			t.Fatalf("git %v: %v\n%s", args, gitErr, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGitCustom("init", "-q", "-b", "main")
	customTrackerDir := filepath.Join(customRepo, "custom-tracker")
	if err := os.MkdirAll(customTrackerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customTrackerDir, "issues.jsonl"), []byte(`{"id":"cust-1","title":"Custom tracker task","status":"in_progress","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCustom("add", "custom-tracker/issues.jsonl")
	runGitCustom("commit", "-q", "-m", "track cust-1 in custom-tracker")
	if err := os.WriteFile(filepath.Join(customRepo, "svc.go"), []byte("package svc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCustom("add", "svc.go")
	runGitCustom("commit", "-q", "-m", "feat(cust-1): implement svc")
	if err := os.WriteFile(filepath.Join(customRepo, "orphan.go"), []byte("package svc\nvar orphan = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCustom("add", "orphan.go")
	runGitCustom("commit", "-q", "-m", "chore: unlinked orphan tweak")

	customEnv := []string{"BEADS_DIR=" + customTrackerDir}
	custHistOut, stderr, err := runWithEnv(customRepo, customEnv, "--robot-history")
	if err != nil || !strings.Contains(custHistOut, `"cust-1"`) || !strings.Contains(custHistOut, `"svc.go"`) || strings.Contains(custHistOut, `"custom-tracker/issues.jsonl"`) {
		t.Fatalf("BEADS_DIR --robot-history failed or leaked tracker file: err=%v stderr=%s out=%s", err, stderr, custHistOut)
	}
	custOrphOut, stderr, err := runWithEnv(customRepo, customEnv, "--robot-orphans", "--orphans-min-score", "0")
	if err != nil {
		t.Fatalf("BEADS_DIR --robot-orphans failed: err=%v stderr=%s", err, stderr)
	}
	var custOrphPayload correlation.OrphanReport
	if err := json.Unmarshal([]byte(custOrphOut), &custOrphPayload); err != nil || custOrphPayload.Stats.OrphanCount != 1 || custOrphPayload.Stats.BeadsOnlyCommits < 1 {
		t.Fatalf("expected BEADS_DIR --robot-orphans OrphanCount=1 and BeadsOnlyCommits>=1, got err=%v stats=%+v raw=%s", err, custOrphPayload.Stats, custOrphOut)
	}
	custPagesDir := filepath.Join(customRepo, "pages-out")
	if _, stderr, err := runWithEnv(customRepo, customEnv, "--export-pages", custPagesDir); err != nil {
		t.Fatalf("BEADS_DIR --export-pages failed: %v\nstderr: %s", err, stderr)
	}
	if custPagesHist, readErr := os.ReadFile(filepath.Join(custPagesDir, "data", "history.json")); readErr != nil || !strings.Contains(string(custPagesHist), `"cust-1"`) {
		t.Fatalf("expected BEADS_DIR --export-pages data/history.json to contain cust-1, err=%v body=%s", readErr, string(custPagesHist))
	}
	custGraphHTML := filepath.Join(customRepo, "graph-out.html")
	if _, stderr, err := runWithEnv(customRepo, customEnv, "--export-graph", custGraphHTML); err != nil {
		t.Fatalf("BEADS_DIR --export-graph html failed: %v\nstderr: %s", err, stderr)
	}

	// 9b. newScopedSnapshotForCLI & --robot-diff ActionableCount / BlockedCount accuracy
	futureDefer := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	snapIssues := []model.Issue{
		{ID: "act-1", Title: "Actionable", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask},
		{ID: "park-pin", Title: "Pinned open", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Pinned: true},
		{ID: "park-def", Title: "Deferred status", Status: model.StatusDeferred, Priority: 1, IssueType: model.TypeTask},
		{ID: "fut-def", Title: "Future defer_until", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, DeferUntil: &futureDefer},
		{
			ID: "blk-1", Title: "Dependency blocked", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "blk-1", DependsOnID: "act-1", Type: model.DepBlocks}},
		},
	}
	refSnapTime := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	scopedSnap := newScopedSnapshotForCLI(snapIssues, nil, nil, refSnapTime, "HEAD", false)
	refSnap := analysis.NewSnapshotAt(snapIssues, refSnapTime, "HEAD")
	if scopedSnap.ActionableCount != 1 || scopedSnap.BlockedCount != 1 || scopedSnap.OpenCount != 5 {
		t.Fatalf("expected newScopedSnapshotForCLI ActionableCount=1, BlockedCount=1, OpenCount=5; got actionable=%d blocked=%d open=%d",
			scopedSnap.ActionableCount, scopedSnap.BlockedCount, scopedSnap.OpenCount)
	}
	if scopedSnap.ActionableCount != refSnap.ActionableCount || scopedSnap.BlockedCount != refSnap.BlockedCount || scopedSnap.OpenCount != refSnap.OpenCount || scopedSnap.ClosedCount != refSnap.ClosedCount {
		t.Fatalf("newScopedSnapshotForCLI count mismatch vs NewSnapshotAt: scoped=%+v ref=%+v", scopedSnap, refSnap)
	}

	// 9c. Config-A monorepo WITHOUT root .beads
	monoNoRoot := t.TempDir()
	monoClock := time.Date(2026, 11, 14, 1, 0, 0, 0, time.UTC)
	runGitNoRoot := func(args ...string) string {
		t.Helper()
		monoClock = monoClock.Add(time.Minute)
		ts := monoClock.Format(time.RFC3339)
		cmd := exec.Command("git", args...)
		cmd.Dir = monoNoRoot
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Mono", "GIT_AUTHOR_EMAIL=mono@example.com",
			"GIT_COMMITTER_NAME=Mono", "GIT_COMMITTER_EMAIL=mono@example.com",
			"GIT_AUTHOR_DATE="+ts, "GIT_COMMITTER_DATE="+ts,
		)
		out, gitErr := cmd.CombinedOutput()
		if gitErr != nil {
			t.Fatalf("git %v: %v\n%s", args, gitErr, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGitNoRoot("init", "-q", "-b", "main")
	for _, d := range []string{
		filepath.Join(monoNoRoot, "services", "api", ".beads"),
		filepath.Join(monoNoRoot, "services", "web", ".beads"),
		filepath.Join(monoNoRoot, ".bv"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	apiJSONLInitial := strings.Join([]string{
		`{"id":"1","title":"API unprefixed","status":"in_progress","priority":1,"issue_type":"task"}`,
		`{"id":"bd-1","title":"API colliding","status":"in_progress","priority":1,"issue_type":"task"}`,
		`{"id":"api-99","title":"Natively prefixed deleted later","status":"open","priority":2,"issue_type":"task"}`,
	}, "\n") + "\n"
	webJSONLInitial := strings.Join([]string{
		`{"id":"1","title":"Web unprefixed","status":"in_progress","priority":1,"issue_type":"task"}`,
		`{"id":"bd-1","title":"Web colliding","status":"in_progress","priority":1,"issue_type":"task"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(monoNoRoot, "services", "api", ".beads", "issues.jsonl"), []byte(apiJSONLInitial), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoNoRoot, "services", "web", ".beads", "issues.jsonl"), []byte(webJSONLInitial), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitNoRoot("add", ".")
	runGitNoRoot("commit", "-q", "-m", "init config-a stores without root .beads")

	if err := os.WriteFile(filepath.Join(monoNoRoot, "services", "api", "auth.go"), []byte("package api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitNoRoot("add", "services/api/auth.go")
	runGitNoRoot("commit", "-q", "-m", "feat(api-1): implement qualified explicit match")
	shaQualExplicit := runGitNoRoot("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(monoNoRoot, "services", "api", "bd.go"), []byte("package api\nvar bd = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitNoRoot("add", "services/api/bd.go")
	runGitNoRoot("commit", "-q", "-m", "fix(bd-1): fix api colliding bead")
	shaSubtreeDisambig := runGitNoRoot("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(monoNoRoot, "services", "api", "legacy.go"), []byte("package api\nvar leg = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitNoRoot("add", "services/api/legacy.go")
	runGitNoRoot("commit", "-q", "-m", "feat(api-99): touch before delete")
	shaApi99 := runGitNoRoot("rev-parse", "HEAD")

	// Delete api-99 from services/api/.beads/issues.jsonl
	apiJSONLAfterDelete := strings.Join([]string{
		`{"id":"1","title":"API unprefixed","status":"in_progress","priority":1,"issue_type":"task"}`,
		`{"id":"bd-1","title":"API colliding","status":"in_progress","priority":1,"issue_type":"task"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(monoNoRoot, "services", "api", ".beads", "issues.jsonl"), []byte(apiJSONLAfterDelete), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitNoRoot("add", "services/api/.beads/issues.jsonl")
	runGitNoRoot("commit", "-q", "-m", "remove api-99 from active tracker")

	if err := os.WriteFile(filepath.Join(monoNoRoot, "services", "web", "unlinked.tsx"), []byte("export const unlinked = true;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitNoRoot("add", "services/web/unlinked.tsx")
	runGitNoRoot("commit", "-q", "-m", "fix: web unlinked tweak")

	wsNoRootCfg := filepath.Join(monoNoRoot, ".bv", "ws-noroot.yaml")
	wsNoRootYAML := "name: mono-noroot\nrepos:\n  - name: api\n    path: .\n    beads_path: services/api/.beads\n    prefix: api-\n  - name: web\n    path: .\n    beads_path: services/web/.beads\n    prefix: web-\ndiscovery:\n  enabled: false\n"
	if err := os.WriteFile(wsNoRootCfg, []byte(wsNoRootYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	nrHistOut, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--robot-history")
	if err != nil {
		t.Fatalf("mono-noroot --robot-history failed: %v\nstderr: %s", err, stderr)
	}
	var nrReport correlation.HistoryReport
	if err := json.Unmarshal([]byte(nrHistOut), &nrReport); err != nil {
		t.Fatalf("decode mono-noroot --robot-history: %v", err)
	}
	if len(nrReport.Histories["api-1"].Commits) != 1 || nrReport.Histories["api-1"].Commits[0].SHA != shaQualExplicit {
		t.Fatalf("expected feat(api-1) to explicitly match api-1 (%s), got %+v", shaQualExplicit, nrReport.Histories["api-1"].Commits)
	}
	if len(nrReport.Histories["api-bd-1"].Commits) != 1 || nrReport.Histories["api-bd-1"].Commits[0].SHA != shaSubtreeDisambig {
		t.Fatalf("expected fix(bd-1) in services/api/bd.go to match api-bd-1 (%s), got %+v", shaSubtreeDisambig, nrReport.Histories["api-bd-1"].Commits)
	}
	if len(nrReport.Histories["web-bd-1"].Commits) != 0 {
		t.Fatalf("expected fix(bd-1) in services/api/bd.go NOT to contaminate web-bd-1, got %+v", nrReport.Histories["web-bd-1"].Commits)
	}

	// --repo api scopes --robot-history and --robot-orphans cleanly.
	nrApiHistOut, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--repo", "api", "--robot-history")
	if err != nil || !strings.Contains(nrApiHistOut, `"api-1"`) || strings.Contains(nrApiHistOut, `"web-1"`) || strings.Contains(nrApiHistOut, `"web-bd-1"`) {
		t.Fatalf("mono-noroot --repo api --robot-history failed scoping: err=%v stderr=%s out=%s", err, stderr, nrApiHistOut)
	}
	nrApiOrphOut, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--repo", "api", "--robot-orphans", "--orphans-min-score", "0")
	if err != nil || strings.Contains(nrApiOrphOut, "unlinked.tsx") {
		t.Fatalf("mono-noroot --repo api --robot-orphans leaked web orphan unlinked.tsx: err=%v stderr=%s out=%s", err, stderr, nrApiOrphOut)
	}
	nrWebOrphOut, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--repo", "web", "--robot-orphans", "--orphans-min-score", "0")
	if err != nil || !strings.Contains(nrWebOrphOut, "unlinked.tsx") || strings.Contains(nrWebOrphOut, "legacy.go") {
		t.Fatalf("mono-noroot --repo web --robot-orphans missed web orphan unlinked.tsx or leaked api legacy.go: err=%v stderr=%s out=%s", err, stderr, nrWebOrphOut)
	}
	var nrWebOrphPayload correlation.OrphanReport
	if err := json.Unmarshal([]byte(nrWebOrphOut), &nrWebOrphPayload); err != nil || nrWebOrphPayload.Stats.OrphanCount != 1 {
		t.Fatalf("expected --repo web --robot-orphans OrphanCount=1, got err=%v stats=%+v", err, nrWebOrphPayload.Stats)
	}

	// Config-A feedback routes to services/api/.beads/feedback.json (without creating root .beads) and respects --repo on stats.
	if _, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--robot-confirm-correlation", shaQualExplicit+":api-1", "--correlation-reason", "config-a check"); err != nil {
		t.Fatalf("mono-noroot --robot-confirm-correlation failed: %v\nstderr: %s", err, stderr)
	}
	if _, statErr := os.Stat(filepath.Join(monoNoRoot, "services", "api", ".beads", correlation.FeedbackFileName)); statErr != nil {
		t.Fatalf("expected %s at services/api/.beads/%s: %v", correlation.FeedbackFileName, correlation.FeedbackFileName, statErr)
	}
	if _, rootBeadsErr := os.Stat(filepath.Join(monoNoRoot, ".beads")); !os.IsNotExist(rootBeadsErr) {
		t.Fatalf("expected no root .beads directory to be created in Config-A workspace, got err=%v", rootBeadsErr)
	}
	nrExpOut, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--robot-explain-correlation", shaQualExplicit+":api-1")
	if err != nil || !strings.Contains(nrExpOut, "confirmed by feedback") {
		t.Fatalf("mono-noroot --robot-explain-correlation missing stored feedback: err=%v stderr=%s out=%s", err, stderr, nrExpOut)
	}
	nrApiStats, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--repo", "api", "--robot-correlation-stats")
	if err != nil || (!strings.Contains(nrApiStats, `"confirmed": 1`) && !strings.Contains(nrApiStats, `"confirmed":1`)) {
		t.Fatalf("mono-noroot --repo api --robot-correlation-stats missing confirmed=1: err=%v stderr=%s out=%s", err, stderr, nrApiStats)
	}
	nrWebStats, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--repo", "web", "--robot-correlation-stats")
	if err != nil || (!strings.Contains(nrWebStats, `"confirmed": 0`) && !strings.Contains(nrWebStats, `"confirmed":0`)) {
		t.Fatalf("mono-noroot --repo web --robot-correlation-stats leaked api feedback: err=%v stderr=%s out=%s", err, stderr, nrWebStats)
	}

	// Deleted natively-prefixed api-99 resolves on --bead-history and --robot-causality.
	del99Hist, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--bead-history", "api-99", "--robot-history")
	if err != nil || !strings.Contains(del99Hist, `"Natively prefixed deleted later"`) || !strings.Contains(del99Hist, shaApi99) {
		t.Fatalf("deleted native api-99 --bead-history failed: err=%v stderr=%s out=%s", err, stderr, del99Hist)
	}
	del99Caus, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--robot-causality", "api-99")
	if err != nil || !strings.Contains(del99Caus, `"api-99"`) {
		t.Fatalf("deleted native api-99 --robot-causality failed: err=%v stderr=%s out=%s", err, stderr, del99Caus)
	}

	// Config-A --export-pages without root .beads generates data/history.json!
	nrPagesDir := filepath.Join(monoNoRoot, "pages-noroot")
	if _, stderr, err := runWithEnv(monoNoRoot, nil, "--workspace", wsNoRootCfg, "--export-pages", nrPagesDir); err != nil {
		t.Fatalf("mono-noroot --export-pages failed: %v\nstderr: %s", err, stderr)
	}
	if nrPagesHist, readErr := os.ReadFile(filepath.Join(nrPagesDir, "data", "history.json")); readErr != nil || !strings.Contains(string(nrPagesHist), `"api-1"`) {
		t.Fatalf("mono-noroot --export-pages missing data/history.json or api-1: err=%v body=%s", readErr, string(nrPagesHist))
	}

	// 9d. [BUG R4-2A] BV_CACHE_DIR `--label` -> unscoped `--robot-history` must not poison Layer-2 head_artifact_cache.
	cacheIsoRepo := t.TempDir()
	runGitCacheIso := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = cacheIsoRepo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Cache", "GIT_AUTHOR_EMAIL=cache@example.com",
			"GIT_COMMITTER_NAME=Cache", "GIT_COMMITTER_EMAIL=cache@example.com",
		)
		if out, gitErr := cmd.CombinedOutput(); gitErr != nil {
			t.Fatalf("git %v: %v\n%s", args, gitErr, out)
		}
	}
	runGitCacheIso("init", "-q", "-b", "main")
	if err := os.MkdirAll(filepath.Join(cacheIsoRepo, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	cacheIsoJSONL := strings.Join([]string{
		`{"id":"fe-1","title":"Frontend item","status":"open","priority":1,"issue_type":"task","labels":["frontend"]}`,
		`{"id":"bv-b9c8","title":"Backend hash item","status":"open","priority":1,"issue_type":"task","labels":["backend"]}`,
		`{"id":"42","title":"Numeric item","status":"open","priority":2,"issue_type":"task","labels":["backend"]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(cacheIsoRepo, ".beads", "issues.jsonl"), []byte(cacheIsoJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCacheIso("add", ".beads/issues.jsonl")
	runGitCacheIso("commit", "-q", "-m", "seed cache isolation beads")
	if err := os.WriteFile(filepath.Join(cacheIsoRepo, "fe.ts"), []byte("export const fe = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCacheIso("add", "fe.ts")
	runGitCacheIso("commit", "-q", "-m", "feat(fe-1): add frontend widget")
	if err := os.WriteFile(filepath.Join(cacheIsoRepo, "be.go"), []byte("package be\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCacheIso("add", "be.go")
	runGitCacheIso("commit", "-q", "-m", "fix(bv-b9c8): resolve backend hash bead")
	if err := os.WriteFile(filepath.Join(cacheIsoRepo, "num.go"), []byte("package be\nvar n = 42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCacheIso("add", "num.go")
	runGitCacheIso("commit", "-q", "-m", "feat [42]: implement numeric bead")

	sharedCacheEnv := []string{"BV_CACHE_DIR=" + t.TempDir()}
	narrowOut, stderr, err := runWithEnv(cacheIsoRepo, sharedCacheEnv, "--label", "frontend", "--history-limit", "5", "--robot-history")
	if err != nil || !strings.Contains(narrowOut, `"fe-1"`) {
		t.Fatalf("narrow --label frontend --robot-history failed: err=%v stderr=%s out=%s", err, stderr, narrowOut)
	}
	broadOut, stderr, err := runWithEnv(cacheIsoRepo, sharedCacheEnv, "--history-limit", "5", "--robot-history")
	if err != nil {
		t.Fatalf("broad --robot-history failed: err=%v stderr=%s", err, stderr)
	}
	var broadHist correlation.HistoryReport
	if err := json.Unmarshal([]byte(broadOut), &broadHist); err != nil {
		t.Fatalf("decode broad --robot-history: %v", err)
	}
	if len(broadHist.Histories["bv-b9c8"].Commits) != 1 || len(broadHist.Histories["42"].Commits) != 1 {
		t.Fatalf("Layer-2 head_artifact_cache poisoned broad --robot-history after --label frontend: bv-b9c8=%+v 42=%+v",
			broadHist.Histories["bv-b9c8"].Commits, broadHist.Histories["42"].Commits)
	}
}

// TestMain isolates HOME and XDG_CONFIG_HOME for every cmd/bv test (and the
// bv binaries they exec, which inherit the environment) so nothing can write
// into the real ~/.config/bv (H3). The teardown fails the package if the real
// directory changed during the run.
func TestMain(m *testing.M) {
	realConfig, _ := os.UserConfigDir()
	before := fingerprintConfigDir(realConfig)

	tmp, err := os.MkdirTemp("", "bv-cmd-test-home-")
	if err != nil {
		panic("creating isolated HOME: " + err.Error())
	}
	os.Setenv("HOME", tmp)
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	os.Setenv("BV_NO_BROWSER", "1")

	// RCH can execute as a different uid from the copied checkout's owner.
	// Trust only this checkout in the disposable HOME so nested builds retain
	// VCS stamping without depending on the worker's real Git configuration.
	repoDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		panic("resolving test checkout: " + err.Error())
	}
	repoDir, err = filepath.EvalSymlinks(repoDir)
	if err != nil {
		panic("resolving test checkout symlinks: " + err.Error())
	}
	gitConfig := exec.Command("git", "config", "--file", filepath.Join(tmp, ".gitconfig"), "--add", "safe.directory", repoDir)
	if out, err := gitConfig.CombinedOutput(); err != nil {
		panic(fmt.Sprintf("configuring isolated checkout trust: %v\n%s", err, out))
	}

	code := m.Run()

	if after := fingerprintConfigDir(realConfig); before != after {
		fmt.Fprintf(os.Stderr, "cmd/bv tests modified the real config dir %s:\nbefore: %s\nafter:  %s\n", realConfig, before, after)
		if code == 0 {
			code = 1
		}
	}
	os.RemoveAll(tmp)
	os.Exit(code)
}

func fingerprintConfigDir(configDir string) string {
	if configDir == "" {
		return ""
	}
	var out string
	_ = filepath.Walk(filepath.Join(configDir, "bv"), func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		out += fmt.Sprintf("%s:%d;", path, info.Size())
		return nil
	})
	return out
}

func TestRobotCommitLookupAndScoping(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	srcDir := filepath.Join(tmpDir, "src")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = tmpDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init", "-b", "main")
	issuesJSONL := strings.Join([]string{
		`{"id":"bv-1","title":"Auth login pipeline","status":"open","priority":1,"issue_type":"task","labels":["auth"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"bv-2","title":"Billing webhook handler","status":"open","priority":2,"issue_type":"task","labels":["billing"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "orphan.go"), []byte("package src\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "chore: unrelated bootstrap commit")
	orphanSHA := runGit("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(srcDir, "auth.go"), []byte("package src\nfunc Login() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "feat: implement bv-1 and bv-2 flows")
	linkedSHA := runGit("rev-parse", "HEAD")

	// 1. Linked commit lookup via agent intent alias `bv commit HEAD --json`
	out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "commit", "HEAD", "--json")
	if err != nil {
		t.Fatalf("bv commit HEAD --json failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr)
	}
	var linked struct {
		CommitSHA    string `json:"commit_sha"`
		IsOrphan     bool   `json:"is_orphan"`
		Author       string `json:"author"`
		RelatedBeads []struct {
			BeadID string `json:"bead_id"`
		} `json:"related_beads"`
	}
	if err := json.Unmarshal([]byte(out), &linked); err != nil {
		t.Fatalf("unmarshal commit lookup: %v\n%s", err, out)
	}
	if linked.CommitSHA != linkedSHA {
		t.Fatalf("commit_sha = %q, want %q", linked.CommitSHA, linkedSHA)
	}
	if linked.IsOrphan {
		t.Fatalf("expected linked commit is_orphan=false, got true")
	}
	if len(linked.RelatedBeads) != 2 {
		t.Fatalf("related_beads len = %d, want 2: %+v", len(linked.RelatedBeads), linked.RelatedBeads)
	}

	// 2. --label auth and --robot-max-results 1 scope/cap related_beads
	scopedOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-commit", linkedSHA[:8], "--label", "auth")
	if err != nil {
		t.Fatalf("--robot-commit --label auth failed: %v\nstderr:\n%s", err, stderr)
	}
	var scoped struct {
		IsOrphan     bool `json:"is_orphan"`
		RelatedBeads []struct {
			BeadID string `json:"bead_id"`
		} `json:"related_beads"`
	}
	if err := json.Unmarshal([]byte(scopedOut), &scoped); err != nil {
		t.Fatalf("unmarshal scoped commit lookup: %v", err)
	}
	if len(scoped.RelatedBeads) != 1 || scoped.RelatedBeads[0].BeadID != "bv-1" || scoped.IsOrphan {
		t.Fatalf("unexpected --label auth related_beads: %+v", scoped)
	}

	// 3. Orphan commit returns commit metadata from git and is_orphan=true
	orphanOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-commit", orphanSHA)
	if err != nil {
		t.Fatalf("--robot-commit orphan failed: %v\nstderr:\n%s", err, stderr)
	}
	var orphanRes struct {
		CommitSHA string `json:"commit_sha"`
		Message   string `json:"message"`
		IsOrphan  bool   `json:"is_orphan"`
	}
	if err := json.Unmarshal([]byte(orphanOut), &orphanRes); err != nil {
		t.Fatalf("unmarshal orphan commit lookup: %v", err)
	}
	if !orphanRes.IsOrphan || orphanRes.CommitSHA != orphanSHA || !strings.Contains(orphanRes.Message, "bootstrap") {
		t.Fatalf("unexpected orphan commit result: %+v", orphanRes)
	}

	// 4. Commit outside --history-limit 1 still correlates via 1-commit fallback,
	//    .beads/-only sync commit reports is_orphan=false & beads_only=true,
	//    --label mismatch preserves is_orphan=false with filtered_out_count > 0,
	//    and genuine code orphan rescues probable_beads.
	syncIssuesJSONL := strings.Join([]string{
		`{"id":"bv-1","title":"Auth login pipeline","status":"in_progress","priority":1,"issue_type":"task","labels":["auth"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-03T00:00:00Z"}`,
		`{"id":"bv-2","title":"Billing webhook handler","status":"open","priority":2,"issue_type":"task","labels":["billing"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-03T00:00:00Z"}`,
		`{"id":"bv-tomb","title":"Deleted legacy task","status":"tombstone","priority":3,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-03T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(syncIssuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".beads/issues.jsonl")
	runGit("commit", "-m", "chore: sync beads tracker")
	beadsOnlySHA := runGit("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(srcDir, "tomb.go"), []byte("package src\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "chore(bv-tomb): archive legacy tombstoned flow")
	tombSHA := runGit("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(srcDir, "auth.go"), []byte("package src\nfunc Login() { /* auth login pipeline v2 */ }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "src/auth.go")
	runGit("commit", "-m", "fix auth login pipeline session handling")
	rescuedOrphanSHA := runGit("rev-parse", "HEAD")

	// 4a. linkedSHA is older than --history-limit 1, yet still resolves bv-1 & bv-2!
	outsideOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-commit", linkedSHA, "--history-limit", "1")
	if err != nil {
		t.Fatalf("--robot-commit outside --history-limit 1 failed: %v\nstderr:\n%s", err, stderr)
	}
	var outsideRes struct {
		IsOrphan     bool `json:"is_orphan"`
		RelatedBeads []struct {
			BeadID string `json:"bead_id"`
		} `json:"related_beads"`
	}
	if err := json.Unmarshal([]byte(outsideOut), &outsideRes); err != nil {
		t.Fatalf("unmarshal outside-window commit lookup: %v", err)
	}
	if outsideRes.IsOrphan || len(outsideRes.RelatedBeads) != 2 {
		t.Fatalf("expected outside-window linked commit to retain 2 related_beads & is_orphan=false, got %+v", outsideRes)
	}

	// 4b. --label unmatched preserves is_orphan=false and records filtered_out_count=2
	mismatchOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-commit", linkedSHA, "--label", "nonexistent")
	if err != nil {
		t.Fatalf("--robot-commit --label nonexistent failed: %v\nstderr:\n%s", err, stderr)
	}
	var mismatchRes struct {
		IsOrphan         bool  `json:"is_orphan"`
		FilteredOutCount int   `json:"filtered_out_count"`
		RelatedBeads     []any `json:"related_beads"`
	}
	if err := json.Unmarshal([]byte(mismatchOut), &mismatchRes); err != nil {
		t.Fatalf("unmarshal label-mismatch commit lookup: %v", err)
	}
	if mismatchRes.IsOrphan || mismatchRes.FilteredOutCount != 2 || len(mismatchRes.RelatedBeads) != 0 {
		t.Fatalf("expected is_orphan=false, filtered_out_count=2 on label mismatch, got %+v", mismatchRes)
	}

	// 4c. .beads/-only sync commit is NOT an orphan (beads_only=true, is_orphan=false)
	beadsOnlyOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-commit", beadsOnlySHA)
	if err != nil {
		t.Fatalf("--robot-commit beads-only failed: %v\nstderr:\n%s", err, stderr)
	}
	var beadsOnlyRes struct {
		IsOrphan  bool `json:"is_orphan"`
		BeadsOnly bool `json:"beads_only"`
	}
	if err := json.Unmarshal([]byte(beadsOnlyOut), &beadsOnlyRes); err != nil {
		t.Fatalf("unmarshal beads-only commit lookup: %v", err)
	}
	if beadsOnlyRes.IsOrphan || !beadsOnlyRes.BeadsOnly {
		t.Fatalf("expected beads-only commit to report is_orphan=false & beads_only=true, got %+v", beadsOnlyRes)
	}

	// 4d. Commit referencing a tombstoned bead is NOT misclassified as an orphan
	tombOut, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--robot-commit", tombSHA)
	if err != nil {
		t.Fatalf("--robot-commit tombstoned bead failed: %v\nstderr:\n%s", err, stderr)
	}
	var tombRes struct {
		IsOrphan     bool `json:"is_orphan"`
		RelatedBeads []struct {
			BeadID string `json:"bead_id"`
		} `json:"related_beads"`
	}
	if err := json.Unmarshal([]byte(tombOut), &tombRes); err != nil {
		t.Fatalf("unmarshal tombstoned commit lookup: %v", err)
	}
	if tombRes.IsOrphan || len(tombRes.RelatedBeads) != 1 || tombRes.RelatedBeads[0].BeadID != "bv-tomb" {
		t.Fatalf("expected tombstoned bead commit to correlate to bv-tomb with is_orphan=false, got %+v", tombRes)
	}

	// 4e. Genuine code orphan touching auth.go rescues probable_beads (bv-1) and BV_ROBOT=1 bv commit <sha> works without --json
	rescueCmd := exec.Command(exe, "commit", rescuedOrphanSHA)
	rescueCmd.Dir = tmpDir
	rescueCmd.Env = append(os.Environ(), "BV_ROBOT=1", "BV_NO_BROWSER=1", "BV_TEST_MODE=1")
	rescueBytes, err := rescueCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("BV_ROBOT=1 bv commit failed: %v\n%s", err, string(rescueBytes))
	}
	var rescueRes struct {
		IsOrphan         bool `json:"is_orphan"`
		OrphanCandidates []struct {
			BeadID string `json:"bead_id"`
		} `json:"orphan_candidates"`
	}
	if err := json.Unmarshal(rescueBytes, &rescueRes); err != nil {
		t.Fatalf("unmarshal BV_ROBOT=1 commit lookup: %v\n%s", err, string(rescueBytes))
	}
	if !rescueRes.IsOrphan || len(rescueRes.OrphanCandidates) == 0 || rescueRes.OrphanCandidates[0].BeadID != "bv-1" {
		t.Fatalf("expected orphan rescue to suggest bv-1, got %+v", rescueRes)
	}

	// 5. Unknown commit exits non-zero with clear stderr
	if _, badStderr, badErr := runCommandWithTimeout(t, tmpDir, exe, "--robot-commit", "deadbeefdeadbeef"); badErr == nil || !strings.Contains(badStderr, "Commit not found") {
		t.Fatalf("expected Commit not found error, got err=%v stderr=%q", badErr, badStderr)
	}
}

func TestInitDriftBootstrapAndOverwriteGuard(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()
	writeTestBeadsFixture(t, tmpDir)

	// --json alias works with --init-drift without being hijacked into --robot-triage
	out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--init-drift", "--json")
	if err != nil {
		t.Fatalf("--init-drift --format json failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr)
	}
	var created map[string]any
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("unmarshal --init-drift json: %v\n%s", err, out)
	}
	if created["action"] != "init_drift" || created["overwritten"] != false {
		t.Fatalf("unexpected --init-drift payload: %#v", created)
	}
	driftPath := filepath.Join(tmpDir, ".bv", "drift.yaml")
	if _, statErr := os.Stat(driftPath); statErr != nil {
		t.Fatalf("expected %s to exist: %v", driftPath, statErr)
	}

	// Refuses to overwrite without --yes
	if _, dupStderr, dupErr := runCommandWithTimeout(t, tmpDir, exe, "--init-drift"); dupErr == nil || !strings.Contains(dupStderr, "--yes") {
		t.Fatalf("expected overwrite refusal without --yes, got err=%v stderr=%q", dupErr, dupStderr)
	}

	// Overwrites cleanly with --yes
	out2, stderr2, err2 := runCommandWithTimeout(t, tmpDir, exe, "--init-drift", "--yes", "--format", "json")
	if err2 != nil {
		t.Fatalf("--init-drift --yes failed: %v\nstdout:\n%s\nstderr:\n%s", err2, out2, stderr2)
	}
	var overwritten map[string]any
	if err := json.Unmarshal([]byte(out2), &overwritten); err != nil {
		t.Fatalf("unmarshal --init-drift --yes json: %v\n%s", err, out2)
	}
	if overwritten["overwritten"] != true {
		t.Fatalf("expected overwritten=true, got %#v", overwritten)
	}

	// Rejects --init-drift combined with --as-of
	if _, asOfStderr, asOfErr := runCommandWithTimeout(t, tmpDir, exe, "--init-drift", "--yes", "--as-of", "HEAD"); asOfErr == nil || !strings.Contains(asOfStderr, "--init-drift cannot be combined with --as-of") {
		t.Fatalf("expected --init-drift --as-of rejection, got err=%v stderr=%q", asOfErr, asOfStderr)
	}
}

func TestDiffSinceHistoricalTombstoneAndCommitTime(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runGitAt := func(ts string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = tmpDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
			"GIT_AUTHOR_DATE="+ts,
			"GIT_COMMITTER_DATE="+ts,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGitAt("2026-02-01T12:00:00Z", "init", "-b", "main")
	// At HEAD~1: bv-tomb is a tombstone; bv-open depends on bv-tomb so it is ALREADY actionable!
	histJSONL := strings.Join([]string{
		`{"id":"bv-tomb","title":"Deleted blocker","status":"tombstone","priority":2,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"bv-open","title":"Ready task","status":"open","priority":1,"issue_type":"task","dependencies":[{"issue_id":"bv-open","depends_on_id":"bv-tomb","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(histJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt("2026-02-01T12:00:00Z", "add", ".")
	runGitAt("2026-02-01T12:00:00Z", "commit", "-m", "chore: historical state")

	// At HEAD: add one new open issue; bv-open remains actionable (not newly unblocked)
	currJSONL := histJSONL + `{"id":"bv-new","title":"New task","status":"open","priority":2,"issue_type":"task","created_at":"2026-02-02T00:00:00Z","updated_at":"2026-02-02T00:00:00Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(currJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt("2026-02-02T12:00:00Z", "add", ".")
	runGitAt("2026-02-02T12:00:00Z", "commit", "-m", "feat: add bv-new")

	out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--diff-since", "HEAD~1", "--robot-diff")
	if err != nil {
		t.Fatalf("--diff-since HEAD~1 --robot-diff failed: %v\nstderr:\n%s", err, stderr)
	}
	var diffPayload struct {
		Diff struct {
			FromTimestamp string `json:"from_timestamp"`
			MetricDeltas  struct {
				BlockedIssues int `json:"blocked_issues"`
			} `json:"metric_deltas"`
		} `json:"diff"`
	}
	if err := json.Unmarshal([]byte(out), &diffPayload); err != nil {
		t.Fatalf("unmarshal --robot-diff: %v\n%s", err, out)
	}
	if strings.HasPrefix(diffPayload.Diff.FromTimestamp, "0001-01-01") || !strings.HasPrefix(diffPayload.Diff.FromTimestamp, "2026-02-01") {
		t.Fatalf("expected historical commit timestamp 2026-02-01..., got %q", diffPayload.Diff.FromTimestamp)
	}
	if diffPayload.Diff.MetricDeltas.BlockedIssues != 0 {
		t.Fatalf("expected blocked_issues delta = 0 (tombstone blocker was already cleared at HEAD~1), got %d", diffPayload.Diff.MetricDeltas.BlockedIssues)
	}
}

func TestExportMdHonorsExplicitExportFormatAndPriorityBriefMaxResults(t *testing.T) {
	exe := buildTestBinary(t)
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	issuesJSONL := strings.Join([]string{
		`{"id":"bv-1","title":"First ready item","status":"open","priority":1,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"bv-2","title":"Second ready item","status":"open","priority":2,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	jsonExportPath := filepath.Join(tmpDir, "report.json")
	if out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--export-md", jsonExportPath, "--export-format", "json"); err != nil {
		t.Fatalf("--export-md --export-format json failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr)
	}
	rawJSON, err := os.ReadFile(jsonExportPath)
	if err != nil {
		t.Fatal(err)
	}
	var exported map[string]any
	if err := json.Unmarshal(rawJSON, &exported); err != nil {
		t.Fatalf("expected --export-md --export-format json to emit valid JSON, got error %v:\n%s", err, string(rawJSON))
	}

	briefPath := filepath.Join(tmpDir, "brief.md")
	if out, stderr, err := runCommandWithTimeout(t, tmpDir, exe, "--priority-brief", briefPath, "--robot-max-results", "1"); err != nil {
		t.Fatalf("--priority-brief --robot-max-results 1 failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr)
	}
	rawBrief, err := os.ReadFile(briefPath)
	if err != nil {
		t.Fatal(err)
	}
	briefStr := string(rawBrief)
	if !strings.Contains(briefStr, "bv-1") {
		t.Fatalf("expected brief to include top recommendation bv-1:\n%s", briefStr)
	}
	if strings.Contains(briefStr, "Second ready item") {
		t.Fatalf("expected --robot-max-results 1 to cap priority brief recommendations, got:\n%s", briefStr)
	}
}

func TestRobotAlertsSourceInconsistencyAndScopedLabelReadiness(t *testing.T) {
	exe := buildTestBinary(t)
	// The fixtures were last updated on 2026-11-14, and drift's default stale rule warns at
	// 14 days and goes critical at 30. On the wall clock, stale_issue alerts join the drift
	// result from 2026-11-28 and turn critical on 2026-12-14, which changes --robot-drift's
	// exit code from 2 to 1. Pin the robot clock six days after the fixtures so the exit
	// code comes from the source_inconsistency warning alone.
	t.Setenv("SOURCE_DATE_EPOCH", strconv.FormatInt(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC).Unix(), 10))

	// 1. Live SQLite vs JSONL source_inconsistency in --robot-alerts and --check-drift --robot-drift
	driftDir := t.TempDir()
	beadsDir := filepath.Join(driftDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonlContent := strings.Join([]string{
		`{"id":"bv-1","title":"Backend API","status":"open","priority":1,"issue_type":"task","labels":["backend"],"created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-14T00:00:00Z"}`,
		`{"id":"bv-2","title":"UI Widget","status":"open","priority":2,"issue_type":"task","labels":["frontend"],"created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-14T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(jsonlContent), 0o644); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(beadsDir, "beads.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE TABLE issues (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			description TEXT,
			status TEXT NOT NULL,
			priority INTEGER DEFAULT 3,
			issue_type TEXT DEFAULT 'task',
			tombstone INTEGER DEFAULT 0
		);
		CREATE TABLE labels (
			issue_id TEXT NOT NULL,
			label TEXT NOT NULL
		);
		INSERT INTO issues (id, title, status, priority, issue_type) VALUES
			('bv-1', 'Backend API', 'closed', 1, 'task'),
			('bv-2', 'UI Widget', 'in_progress', 4, 'task');
		INSERT INTO labels (issue_id, label) VALUES
			('bv-1', 'backend'),
			('bv-2', 'frontend');
	`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}

	alertsOut, stderr, err := runCommandWithTimeout(t, driftDir, exe, "--robot-alerts", "--alert-type", "source_inconsistency", "--label", "backend")
	if err != nil {
		t.Fatalf("--robot-alerts --alert-type source_inconsistency failed: %v\nstderr: %s", err, stderr)
	}
	var alertsPayload struct {
		Alerts []struct {
			Type    string `json:"type"`
			IssueID string `json:"issue_id"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal([]byte(alertsOut), &alertsPayload); err != nil {
		t.Fatalf("decode source_inconsistency alerts: %v\n%s", err, alertsOut)
	}
	if len(alertsPayload.Alerts) == 0 {
		t.Fatalf("expected source_inconsistency alert for bv-1, got none:\n%s", alertsOut)
	}
	for _, a := range alertsPayload.Alerts {
		if a.Type != "source_inconsistency" || a.IssueID != "bv-1" {
			t.Fatalf("expected only scoped bv-1 source_inconsistency alerts under --label backend, got %+v", a)
		}
	}

	// 1b. Secondary-only presence alert (bv-99 in SQLite only), source_drift_max_alerts: 0 (unlimited),
	//     --save-baseline + --robot-drift + --check-drift (exit code 2), and Dolt .beads/dolt suppression.
	db2, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db2.Exec(`
		INSERT INTO issues (id, title, status, priority, issue_type) VALUES ('bv-99', 'Unflushed DB item', 'open', 1, 'task');
		INSERT INTO labels (issue_id, label) VALUES ('bv-99', 'dbonly');
	`)
	_ = db2.Close()
	if err != nil {
		t.Fatal(err)
	}
	// Ensure JSONL mtime is newer so loader loads JSONL as primary while SQLite remains secondary
	dbMtime := time.Date(2026, 11, 14, 1, 0, 0, 0, time.UTC)
	jsonlMtime := time.Date(2026, 11, 14, 2, 0, 0, 0, time.UTC)
	_ = os.Chtimes(dbPath, dbMtime, dbMtime)
	_ = os.Chtimes(filepath.Join(beadsDir, "issues.jsonl"), jsonlMtime, jsonlMtime)
	if err := os.MkdirAll(filepath.Join(driftDir, ".bv"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(driftDir, ".bv", "drift.yaml"), []byte("source_drift_alert: true\nsource_drift_max_alerts: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, sbStderr, sbErr := runCommandWithTimeout(t, driftDir, exe, "--save-baseline", "init"); sbErr != nil {
		t.Fatalf("--save-baseline failed: %v\nstderr: %s", sbErr, sbStderr)
	}
	unscopedAlertsOut, stderr, err := runCommandWithTimeout(t, driftDir, exe, "--robot-alerts", "--alert-type", "source_inconsistency")
	if err != nil {
		t.Fatalf("unscoped --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(unscopedAlertsOut, `"bv-99"`) {
		t.Fatalf("expected unscoped --robot-alerts to retain secondary-only bv-99 presence alert:\n%s", unscopedAlertsOut)
	}
	scopedDBOnlyOut, stderr, err := runCommandWithTimeout(t, driftDir, exe, "--robot-alerts", "--alert-type", "source_inconsistency", "--label", "dbonly")
	if err != nil {
		t.Fatalf("scoped --label dbonly --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(scopedDBOnlyOut, `"bv-99"`) {
		t.Fatalf("expected --label dbonly --robot-alerts to include secondary-only bv-99:\n%s", scopedDBOnlyOut)
	}
	driftCmd := exec.Command(exe, "--check-drift", "--robot-drift")
	driftCmd.Dir = driftDir
	driftCmd.Env = append(os.Environ(), "BV_NO_BROWSER=1", "BV_TEST_MODE=1")
	driftJSONOut, driftJSONErr := driftCmd.Output()
	var exitErr *exec.ExitError
	if !errors.As(driftJSONErr, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("expected --robot-drift exit code 2 for warning source_inconsistency, got err=%v\n%s", driftJSONErr, string(driftJSONOut))
	}
	if !strings.Contains(string(driftJSONOut), `"source_inconsistency"`) || !strings.Contains(string(driftJSONOut), `"bv-99"`) {
		t.Fatalf("expected --robot-drift output to include source_inconsistency & bv-99:\n%s", string(driftJSONOut))
	}
	checkDriftCmd := exec.Command(exe, "--check-drift")
	checkDriftCmd.Dir = driftDir
	checkDriftCmd.Env = append(os.Environ(), "BV_NO_BROWSER=1", "BV_TEST_MODE=1")
	checkOut, checkErr := checkDriftCmd.CombinedOutput()
	if !errors.As(checkErr, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("expected --check-drift exit code 2 for warning source_inconsistency, got err=%v\n%s", checkErr, string(checkOut))
	}

	// Dolt workspace (.beads/dolt + metadata.json backend=dolt) ignores retired beads.db.
	// Isolate PATH so a host-installed bd CLI is not invoked against the synthetic empty .beads/dolt directory.
	if err := os.MkdirAll(filepath.Join(beadsDir, "dolt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(beadsDir, "metadata.json"), []byte(`{"backend":"dolt"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doltAlertsOut, stderr, err := runCommandWithEnv(t, driftDir, []string{"PATH=" + t.TempDir()}, exe, "--robot-alerts", "--alert-type", "source_inconsistency")
	if err != nil {
		t.Fatalf("dolt --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	if strings.Contains(doltAlertsOut, `"source_inconsistency"`) {
		t.Fatalf("expected 0 source_inconsistency alerts in Dolt workspace, got:\n%s", doltAlertsOut)
	}

	// 2. Scoped --robot-label-health, --robot-label-flow, --robot-label-attention, and hybrid --robot-search preserve external readiness
	labelDir := t.TempDir()
	labelBeads := filepath.Join(labelDir, ".beads")
	if err := os.MkdirAll(labelBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	labelJSONL := strings.Join([]string{
		`{"id":"infra-1","title":"Infra cluster","status":"open","priority":1,"issue_type":"task","labels":["infra"],"created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-14T00:00:00Z"}`,
		`{"id":"fe-1","title":"Frontend login","status":"open","priority":1,"issue_type":"task","labels":["frontend"],"dependencies":[{"issue_id":"fe-1","depends_on_id":"infra-1","type":"blocks"}],"created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-14T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(labelBeads, "issues.jsonl"), []byte(labelJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	lhOut, stderr, err := runCommandWithTimeout(t, labelDir, exe, "--robot-label-health", "--label", "frontend")
	if err != nil {
		t.Fatalf("--robot-label-health --label frontend failed: %v\nstderr: %s", err, stderr)
	}
	var lhPayload struct {
		Results struct {
			Labels []struct {
				Label   string `json:"label"`
				Blocked int    `json:"blocked_count"`
			} `json:"labels"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(lhOut), &lhPayload); err != nil {
		t.Fatalf("decode label health: %v\n%s", err, lhOut)
	}
	if len(lhPayload.Results.Labels) != 1 || lhPayload.Results.Labels[0].Label != "frontend" || lhPayload.Results.Labels[0].Blocked != 1 {
		t.Fatalf("expected only scoped 'frontend' with Blocked=1, got %+v", lhPayload.Results.Labels)
	}

	lfOut, stderr, err := runCommandWithTimeout(t, labelDir, exe, "--robot-label-flow", "--label", "frontend")
	if err != nil {
		t.Fatalf("--robot-label-flow --label frontend failed: %v\nstderr: %s", err, stderr)
	}
	var lfPayload struct {
		Flow struct {
			Labels       []string `json:"labels"`
			Dependencies []struct {
				FromLabel  string `json:"from_label"`
				ToLabel    string `json:"to_label"`
				IssueCount int    `json:"issue_count"`
			} `json:"dependencies"`
		} `json:"flow"`
		BlockageCascade struct {
			TotalBlocked int `json:"total_blocked"`
		} `json:"blockage_cascade"`
	}
	if err := json.Unmarshal([]byte(lfOut), &lfPayload); err != nil {
		t.Fatalf("decode label flow: %v\n%s", err, lfOut)
	}
	if len(lfPayload.Flow.Dependencies) != 1 || lfPayload.Flow.Dependencies[0].FromLabel != "infra" || lfPayload.Flow.Dependencies[0].ToLabel != "frontend" || lfPayload.Flow.Dependencies[0].IssueCount != 1 || lfPayload.BlockageCascade.TotalBlocked != 1 {
		t.Fatalf("expected scoped label flow edge infra->frontend (count=1) with TotalBlocked=1, got %+v", lfPayload)
	}

	laOut, stderr, err := runCommandWithTimeout(t, labelDir, exe, "--robot-label-attention", "--label", "infra")
	if err != nil {
		t.Fatalf("--robot-label-attention --label infra failed: %v\nstderr: %s", err, stderr)
	}
	var laPayload struct {
		Labels []struct {
			Label        string `json:"label"`
			BlockedCount int    `json:"blocked_count"`
		} `json:"labels"`
	}
	if err := json.Unmarshal([]byte(laOut), &laPayload); err != nil {
		t.Fatalf("decode label attention: %v\n%s", err, laOut)
	}
	if len(laPayload.Labels) != 1 || laPayload.Labels[0].Label != "infra" || laPayload.Labels[0].BlockedCount != 1 {
		t.Fatalf("expected scoped label attention ['infra'] with cross-label BlockedCount=1, got %+v", laPayload.Labels)
	}

	// Hybrid --robot-search under --label frontend preserves external blocker readiness (fe-1 blocked by infra-1 => status score 0.5, not 1.0)
	hsOut, stderr, err := runCommandWithTimeout(t, labelDir, exe, "--search", "login", "--search-mode", "hybrid", "--robot-search", "--label", "frontend")
	if err != nil {
		t.Fatalf("--robot-search --label frontend failed: %v\nstderr: %s", err, stderr)
	}
	var hsPayload struct {
		Results []struct {
			IssueID         string             `json:"issue_id"`
			ComponentScores map[string]float64 `json:"component_scores"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(hsOut), &hsPayload); err != nil {
		t.Fatalf("decode hybrid search: %v\n%s", err, hsOut)
	}
	if len(hsPayload.Results) != 1 || hsPayload.Results[0].IssueID != "fe-1" || hsPayload.Results[0].ComponentScores["status"] != 0.5 {
		t.Fatalf("expected hybrid search under --label frontend to score externally-blocked fe-1 status=0.5, got %+v", hsPayload.Results)
	}
}

func TestWave10Round2RecipeScopingAndWorkspaceCommitCorrelation(t *testing.T) {
	exe := buildTestBinary(t)

	// 1. Standalone --recipe actionable scopes out closed issues from source_inconsistency,
	// and secondary-only issues evaluate readiness against full primary+tombstone graph context.
	recDir := t.TempDir()
	recBeads := filepath.Join(recDir, ".beads")
	if err := os.MkdirAll(recBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	recDBPath := filepath.Join(recBeads, "beads.db")
	db, err := sql.Open("sqlite", recDBPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE TABLE issues (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			description TEXT DEFAULT '',
			status TEXT NOT NULL,
			priority INTEGER NOT NULL,
			issue_type TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);
		CREATE TABLE labels (issue_id TEXT NOT NULL, label TEXT NOT NULL);
		CREATE TABLE dependencies (issue_id TEXT NOT NULL, depends_on_id TEXT NOT NULL, type TEXT NOT NULL);
		INSERT INTO issues (id, title, status, priority, issue_type, created_at, updated_at) VALUES
			('CLOSED-1', 'Closed blocker', 'closed', 1, 'task', '2026-11-10T00:00:00Z', '2026-11-15T00:00:00Z'),
			('CORE-1', 'Core backend', 'open', 1, 'task', '2026-11-10T00:00:00Z', '2026-11-15T00:00:00Z'),
			('SEC-READY', 'Secondary ready issue', 'open', 1, 'task', '2026-11-10T00:00:00Z', '2026-11-15T00:00:00Z');
		INSERT INTO labels (issue_id, label) VALUES ('CLOSED-1', 'infra'), ('CORE-1', 'backend'), ('SEC-READY', 'backend');
		INSERT INTO dependencies (issue_id, depends_on_id, type) VALUES ('SEC-READY', 'CLOSED-1', 'blocks');
	`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	recJSONLPath := filepath.Join(recBeads, "issues.jsonl")
	recJSONL := strings.Join([]string{
		`{"id":"CLOSED-1","title":"Closed blocker","status":"closed","priority":1,"issue_type":"task","labels":["infra"],"created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-15T00:00:00Z"}`,
		`{"id":"CORE-1","title":"Core backend","status":"open","priority":1,"issue_type":"task","labels":["backend"],"created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-15T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(recJSONLPath, []byte(recJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	newTime := oldTime.Add(2 * time.Minute)
	_ = os.Chtimes(recDBPath, oldTime, oldTime)
	_ = os.Chtimes(recJSONLPath, newTime, newTime)

	actOut, stderr, err := runCommandWithTimeout(t, recDir, exe, "--label", "backend", "--recipe", "actionable", "--robot-alerts", "--alert-type", "source_inconsistency")
	if err != nil {
		t.Fatalf("actionable --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(actOut, `"SEC-READY"`) {
		t.Fatalf("expected SEC-READY (blocked only by closed CLOSED-1) in actionable alerts:\n%s", actOut)
	}
	blkOut, stderr, err := runCommandWithTimeout(t, recDir, exe, "--label", "backend", "--recipe", "blocked", "--robot-alerts", "--alert-type", "source_inconsistency")
	if err != nil {
		t.Fatalf("blocked --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	if strings.Contains(blkOut, `"SEC-READY"`) {
		t.Fatalf("expected SEC-READY excluded from blocked alerts:\n%s", blkOut)
	}

	// Standalone --recipe actionable must NOT leak source_inconsistency on CLOSED-1
	if err := os.WriteFile(recJSONLPath, []byte(strings.Join([]string{
		`{"id":"CLOSED-1","title":"Closed blocker","status":"open","priority":1,"issue_type":"task","labels":["infra"],"created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-14T00:00:00Z"}`,
		`{"id":"CORE-1","title":"Core backend","status":"open","priority":1,"issue_type":"task","labels":["backend"],"created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-15T00:00:00Z"}`,
	}, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(recJSONLPath, oldTime, oldTime)
	_ = os.Chtimes(recDBPath, newTime, newTime)
	standaloneActOut, stderr, err := runCommandWithTimeout(t, recDir, exe, "--recipe", "actionable", "--robot-alerts", "--alert-type", "source_inconsistency")
	if err != nil {
		t.Fatalf("standalone --recipe actionable --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	if strings.Contains(standaloneActOut, `"CLOSED-1"`) {
		t.Fatalf("standalone --recipe actionable leaked CLOSED-1 source_inconsistency:\n%s", standaloneActOut)
	}

	// 2. Multi-repo --workspace --robot-commit with --history-limit 1, tombstones, file overlap, and temporal_author
	wsRoot := t.TempDir()
	repoA := filepath.Join(wsRoot, "repo-a")
	repoB := filepath.Join(wsRoot, "repo-b")
	if err := os.MkdirAll(filepath.Join(repoA, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoB, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitEnvAt := func(ts string) []string {
		return append(os.Environ(),
			"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@example.com",
			"GIT_COMMITTER_NAME=Alice", "GIT_COMMITTER_EMAIL=alice@example.com",
			"GIT_AUTHOR_DATE="+ts, "GIT_COMMITTER_DATE="+ts,
		)
	}
	runGitAt := func(dir, ts string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = gitEnvAt(ts)
		out, gErr := cmd.CombinedOutput()
		if gErr != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, gErr, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runGitAt(repoA, "2026-11-15T00:50:00Z", "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoA, ".beads", "issues.jsonl"), []byte(
		`{"id":"A-1","title":"Alpha feature","status":"open","priority":1,"issue_type":"task","labels":["core"],"created_at":"2026-11-15T00:50:00Z","updated_at":"2026-11-15T00:50:00Z"}`+"\n"+
			`{"id":"GONE-1","title":"Tombstoned bead","status":"tombstone","priority":2,"issue_type":"task","created_at":"2026-11-15T00:50:00Z","updated_at":"2026-11-15T00:50:00Z"}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoA, "alpha.go"), []byte("package alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(repoA, "2026-11-15T00:50:00Z", "add", ".")
	runGitAt(repoA, "2026-11-15T00:50:00Z", "commit", "-m", "seed repo-a")

	// Claim A-1 -> EventClaimed
	if err := os.WriteFile(filepath.Join(repoA, ".beads", "issues.jsonl"), []byte(
		`{"id":"A-1","title":"Alpha feature","status":"in_progress","assignee":"Alice","priority":1,"issue_type":"task","labels":["core"],"created_at":"2026-11-15T00:50:00Z","updated_at":"2026-11-15T01:00:00Z"}`+"\n"+
			`{"id":"GONE-1","title":"Tombstoned bead","status":"tombstone","priority":2,"issue_type":"task","created_at":"2026-11-15T00:50:00Z","updated_at":"2026-11-15T00:50:00Z"}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(repoA, "2026-11-15T01:00:00Z", "add", ".beads/issues.jsonl")
	runGitAt(repoA, "2026-11-15T01:00:00Z", "commit", "-m", "claim A-1")

	// Explicit commit for A-1 touching alpha.go
	if err := os.WriteFile(filepath.Join(repoA, "alpha.go"), []byte("package alpha\n// A-1 impl\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(repoA, "2026-11-15T01:05:00Z", "add", "alpha.go")
	runGitAt(repoA, "2026-11-15T01:05:00Z", "commit", "-m", "Implement A-1")
	explicitSHA := runGitAt(repoA, "2026-11-15T01:05:00Z", "rev-parse", "HEAD")

	// Temporal commit touching alpha.go with no explicit ID
	if err := os.WriteFile(filepath.Join(repoA, "alpha.go"), []byte("package alpha\n// temporal polish\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(repoA, "2026-11-15T01:10:00Z", "add", "alpha.go")
	runGitAt(repoA, "2026-11-15T01:10:00Z", "commit", "-m", "Polish edge case")
	temporalSHA := runGitAt(repoA, "2026-11-15T01:10:00Z", "rev-parse", "HEAD")

	// Commit referencing tombstoned GONE-1
	if err := os.WriteFile(filepath.Join(repoA, "gone.go"), []byte("package alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(repoA, "2026-11-15T01:12:00Z", "add", "gone.go")
	runGitAt(repoA, "2026-11-15T01:12:00Z", "commit", "-m", "Clean up GONE-1")
	tombCommitSHA := runGitAt(repoA, "2026-11-15T01:12:00Z", "rev-parse", "HEAD")

	// Close A-1 -> EventClosed
	if err := os.WriteFile(filepath.Join(repoA, ".beads", "issues.jsonl"), []byte(
		`{"id":"A-1","title":"Alpha feature","status":"closed","assignee":"Alice","priority":1,"issue_type":"task","labels":["core"],"created_at":"2026-11-15T00:50:00Z","updated_at":"2026-11-15T01:15:00Z","closed_at":"2026-11-15T01:15:00Z"}`+"\n"+
			`{"id":"GONE-1","title":"Tombstoned bead","status":"tombstone","priority":2,"issue_type":"task","created_at":"2026-11-15T00:50:00Z","updated_at":"2026-11-15T00:50:00Z"}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(repoA, "2026-11-15T01:15:00Z", "add", ".beads/issues.jsonl")
	runGitAt(repoA, "2026-11-15T01:15:00Z", "commit", "-m", "close A-1")

	// Post-close orphan commit touching alpha.go by Bob -> triggers file-overlap OrphanCandidate for alpha-A-1
	if err := os.WriteFile(filepath.Join(repoA, "alpha.go"), []byte("package alpha\n// bob orphan edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bobCmd := exec.Command("git", "add", "alpha.go")
	bobCmd.Dir = repoA
	if out, err := bobCmd.CombinedOutput(); err != nil {
		t.Fatalf("bob git add: %v\n%s", err, string(out))
	}
	bobCommit := exec.Command("git", "commit", "-m", "Hotfix tweak in alpha")
	bobCommit.Dir = repoA
	bobCommit.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Bob", "GIT_AUTHOR_EMAIL=bob@example.com",
		"GIT_COMMITTER_NAME=Bob", "GIT_COMMITTER_EMAIL=bob@example.com",
		"GIT_AUTHOR_DATE=2026-11-15T01:20:00Z", "GIT_COMMITTER_DATE=2026-11-15T01:20:00Z",
	)
	if out, err := bobCommit.CombinedOutput(); err != nil {
		t.Fatalf("bob git commit: %v\n%s", err, string(out))
	}
	orphanFileOverlapSHA := runGitAt(repoA, "2026-11-15T01:20:00Z", "rev-parse", "HEAD")

	// Sibling repo-b with independent git history
	runGitAt(repoB, "2026-11-15T01:00:00Z", "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoB, ".beads", "issues.jsonl"), []byte(
		`{"id":"B-1","title":"Beta task","status":"open","priority":1,"issue_type":"task","labels":["other"],"created_at":"2026-11-15T01:00:00Z","updated_at":"2026-11-15T01:00:00Z"}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(repoB, "2026-11-15T01:00:00Z", "add", ".")
	runGitAt(repoB, "2026-11-15T01:00:00Z", "commit", "-m", "init repo-b")

	wsYAML := filepath.Join(wsRoot, "workspace.yaml")
	if err := os.WriteFile(wsYAML, []byte(fmt.Sprintf("repos:\n  - name: alpha\n    path: %s\n    prefix: alpha-\n  - name: beta\n    path: %s\n    prefix: beta-\n", repoA, repoB)), 0o644); err != nil {
		t.Fatal(err)
	}

	// D2.1: workspace --history-limit 1 on older explicitSHA in repo-a succeeds without sibling repo-b error
	wsExpOut, stderr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsYAML, "--robot-commit", explicitSHA, "--history-limit", "1")
	if err != nil {
		t.Fatalf("workspace --robot-commit explicitSHA --history-limit 1 failed: %v\nstderr: %s", err, stderr)
	}
	assertCommitJSON := func(raw string, label string) map[string]any {
		t.Helper()
		var payload map[string]any
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			t.Fatalf("%s: invalid JSON: %v\nraw: %s", label, err, raw)
		}
		return payload
	}
	wsExp := assertCommitJSON(wsExpOut, "wsExpOut")
	if wsExp["is_orphan"] == true || !strings.Contains(wsExpOut, `"alpha-A-1"`) {
		t.Fatalf("expected explicitSHA correlated to alpha-A-1 under --history-limit 1:\n%s", wsExpOut)
	}

	// D3: temporal_author commit outside --history-limit 1 correlates cleanly in both single-repo and workspace modes
	singleTempOut, stderr, err := runCommandWithTimeout(t, repoA, exe, "--robot-commit", temporalSHA, "--history-limit", "1")
	if err != nil {
		t.Fatalf("single-repo --robot-commit temporalSHA --history-limit 1 failed: %v\nstderr: %s", err, stderr)
	}
	singleTemp := assertCommitJSON(singleTempOut, "singleTempOut")
	if singleTemp["is_orphan"] == true || !strings.Contains(singleTempOut, `"A-1"`) {
		t.Fatalf("expected temporalSHA correlated to A-1 under --history-limit 1:\n%s", singleTempOut)
	}

	// D2.3: workspace tombstoned bead GONE-1 correlates to alpha-GONE-1 (not orphan)
	wsTombOut, stderr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsYAML, "--robot-commit", tombCommitSHA)
	if err != nil {
		t.Fatalf("workspace --robot-commit tombCommitSHA failed: %v\nstderr: %s", err, stderr)
	}
	wsTomb := assertCommitJSON(wsTombOut, "wsTombOut")
	if wsTomb["is_orphan"] == true || !strings.Contains(wsTombOut, `"alpha-GONE-1"`) {
		t.Fatalf("expected tombCommitSHA correlated to tombstoned alpha-GONE-1:\n%s", wsTombOut)
	}

	// D2.2 + D4: workspace OrphanDetector rescues alpha-A-1 via unprefixed alpha.go file overlap,
	// and --label other clears orphan_candidate completely so out-of-scope signals do not leak.
	wsOrphanOut, stderr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsYAML, "--robot-commit", orphanFileOverlapSHA)
	if err != nil {
		t.Fatalf("workspace --robot-commit orphanFileOverlapSHA failed: %v\nstderr: %s", err, stderr)
	}
	wsOrphan := assertCommitJSON(wsOrphanOut, "wsOrphanOut")
	if wsOrphan["is_orphan"] != true || !strings.Contains(wsOrphanOut, `"alpha-A-1"`) {
		t.Fatalf("expected workspace orphan rescue to match alpha-A-1 via alpha.go overlap:\n%s", wsOrphanOut)
	}
	wsOrphanScopedOut, stderr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsYAML, "--label", "other", "--robot-commit", orphanFileOverlapSHA)
	if err != nil {
		t.Fatalf("scoped workspace --robot-commit orphanFileOverlapSHA failed: %v\nstderr: %s", err, stderr)
	}
	wsOrphanScoped := assertCommitJSON(wsOrphanScopedOut, "wsOrphanScopedOut")
	if wsOrphanScoped["orphan_candidate"] != nil || strings.Contains(wsOrphanScopedOut, `"alpha-A-1"`) {
		t.Fatalf("expected out-of-scope orphan_candidate cleared under --label other:\n%s", wsOrphanScopedOut)
	}
}

func TestWave10Round3WorkspaceRecipeDepsMaxItemsAndSideBranchCommit(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "bv-wave10-r3")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	buildCmd := exec.Command("go", "build", "-o", exe, ".")
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOTOOLCHAIN=local")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}

	// 1. R3-A1: Workspace missing-issue dependency qualification (alpha-SEC-READY blocked only by closed alpha-CLOSED-1)
	wsRoot := t.TempDir()
	repoAlpha := filepath.Join(wsRoot, "alpha")
	alphaBeads := filepath.Join(repoAlpha, ".beads")
	if err := os.MkdirAll(alphaBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	alphaDB := filepath.Join(alphaBeads, "beads.db")
	db, err := sql.Open("sqlite", alphaDB)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE TABLE issues (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			description TEXT DEFAULT '',
			status TEXT NOT NULL,
			priority INTEGER NOT NULL,
			issue_type TEXT NOT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);
		CREATE TABLE labels (issue_id TEXT NOT NULL, label TEXT NOT NULL);
		CREATE TABLE dependencies (issue_id TEXT NOT NULL, depends_on_id TEXT NOT NULL, type TEXT NOT NULL);
		INSERT INTO issues (id, title, status, priority, issue_type, created_at, updated_at) VALUES
			('CLOSED-1', 'Closed blocker', 'closed', 1, 'task', '2026-11-10T00:00:00Z', '2026-11-15T00:00:00Z'),
			('SEC-READY', 'Secondary ready issue', 'open', 1, 'task', '2026-11-10T00:00:00Z', '2026-11-15T00:00:00Z');
		INSERT INTO dependencies (issue_id, depends_on_id, type) VALUES ('SEC-READY', 'CLOSED-1', 'blocks');
	`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	alphaJSONL := filepath.Join(alphaBeads, "issues.jsonl")
	if err := os.WriteFile(alphaJSONL, []byte(`{"id":"CLOSED-1","title":"Closed blocker","status":"closed","priority":1,"issue_type":"task","created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-15T00:00:00Z"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	newTime := oldTime.Add(2 * time.Minute)
	_ = os.Chtimes(alphaDB, oldTime, oldTime)
	_ = os.Chtimes(alphaJSONL, newTime, newTime)
	wsYAML := filepath.Join(wsRoot, "workspace.yaml")
	if err := os.WriteFile(wsYAML, []byte("name: test-ws\nrepos:\n  - name: alpha\n    path: alpha\n    prefix: Alpha-\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wsActOut, stderr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsYAML, "--recipe", "actionable", "--robot-alerts", "--alert-type", "source_inconsistency")
	if err != nil {
		t.Fatalf("workspace actionable --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(wsActOut, `"Alpha-SEC-READY"`) {
		t.Fatalf("expected Alpha-SEC-READY in workspace actionable alerts:\n%s", wsActOut)
	}
	wsBlkOut, stderr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsYAML, "--recipe", "blocked", "--robot-alerts", "--alert-type", "source_inconsistency")
	if err != nil {
		t.Fatalf("workspace blocked --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	if strings.Contains(wsBlkOut, `"Alpha-SEC-READY"`) {
		t.Fatalf("expected Alpha-SEC-READY excluded from workspace blocked alerts:\n%s", wsBlkOut)
	}

	// 2. R3-A2: Primary MissingInB issues excluded by --recipe high-impact max_items=20 must not be re-admitted
	maxDir := t.TempDir()
	maxBeads := filepath.Join(maxDir, ".beads")
	maxBV := filepath.Join(maxDir, ".bv")
	if err := os.MkdirAll(maxBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(maxBV, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(maxBV, "drift.yaml"), []byte("source_drift_alert: true\nsource_drift_max_alerts: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var jsonlLines []string
	for i := 1; i <= 25; i++ {
		prio := 1
		if i > 20 {
			prio = 4
		}
		jsonlLines = append(jsonlLines, fmt.Sprintf(`{"id":"OPEN-%02d","title":"Open %02d","status":"open","priority":%d,"issue_type":"task","created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-15T00:00:00Z"}`, i, i, prio))
	}
	maxJSONL := filepath.Join(maxBeads, "issues.jsonl")
	if err := os.WriteFile(maxJSONL, []byte(strings.Join(jsonlLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	maxDB := filepath.Join(maxBeads, "beads.db")
	db2, err := sql.Open("sqlite", maxDB)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db2.Exec(`
		CREATE TABLE issues (id TEXT PRIMARY KEY, title TEXT NOT NULL, status TEXT NOT NULL, priority INTEGER NOT NULL, issue_type TEXT NOT NULL, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL);
		INSERT INTO issues (id, title, status, priority, issue_type, created_at, updated_at) VALUES ('OPEN-01', 'Open 01', 'open', 1, 'task', '2026-11-10T00:00:00Z', '2026-11-15T00:00:00Z');
	`)
	_ = db2.Close()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(maxDB, oldTime, oldTime)
	_ = os.Chtimes(maxJSONL, newTime, newTime)
	hiOut, stderr, err := runCommandWithTimeout(t, maxDir, exe, "--recipe", "high-impact", "--robot-alerts", "--alert-type", "source_inconsistency")
	if err != nil {
		t.Fatalf("high-impact --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	for _, excludedID := range []string{`"OPEN-21"`, `"OPEN-22"`, `"OPEN-23"`, `"OPEN-24"`, `"OPEN-25"`} {
		if strings.Contains(hiOut, excludedID) {
			t.Fatalf("high-impact max_items=20 leaked excluded P4 primary issue %s:\n%s", excludedID, hiOut)
		}
	}

	// 3. R3-B1a: reloadSingleRepoForUIWithDegraded preserves AuthorityIncomplete and read-only Origin
	degradedRes, err := reloadSingleRepoForUIWithDegraded(
		context.Background(),
		datasource.DataSource{Type: datasource.SourceTypeJSONLLocal, Path: maxJSONL},
		true,
		"",
		"",
	)
	if err != nil {
		t.Fatalf("reloadSingleRepoForUIWithDegraded: %v", err)
	}
	if !degradedRes.AuthorityIncomplete {
		t.Fatalf("expected AuthorityIncomplete=true when sourceDegraded=true")
	}
	for _, iss := range degradedRes.Issues {
		if iss.Origin != nil && iss.Origin.ReadOnlyReason == "" {
			t.Fatalf("expected Origin.ReadOnlyReason set on degraded reload for %s", iss.ID)
		}
	}

	// 4. R3-D2 + R3-D4: Side-branch co-commit under --history-limit 2, --as-of future commit exclusion, and scoped orphan signal isolation
	gitDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(gitDir, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitAt := func(ts string, author string, email string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = gitDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME="+author,
			"GIT_AUTHOR_EMAIL="+email,
			"GIT_COMMITTER_NAME="+author,
			"GIT_COMMITTER_EMAIL="+email,
			"GIT_AUTHOR_DATE="+ts,
			"GIT_COMMITTER_DATE="+ts,
		)
		out, gErr := cmd.CombinedOutput()
		if gErr != nil {
			t.Fatalf("git %v failed: %v\n%s", args, gErr, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGitAt("2026-11-15T01:00:00Z", "Alice", "alice@example.com", "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(gitDir, ".beads", "issues.jsonl"), []byte(strings.Join([]string{
		`{"id":"BV-SIDE","title":"Side work","status":"open","priority":1,"issue_type":"task","labels":["backend"],"created_at":"2026-11-15T01:00:00Z","updated_at":"2026-11-15T01:00:00Z"}`,
		`{"id":"OUT-1","title":"Frontend work","status":"closed","priority":1,"issue_type":"task","labels":["frontend"],"created_at":"2026-11-15T01:00:00Z","updated_at":"2026-11-15T01:00:00Z"}`,
	}, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "shared.go"), []byte("package main\n// v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt("2026-11-15T01:00:00Z", "Alice", "alice@example.com", "add", ".")
	runGitAt("2026-11-15T01:00:00Z", "Alice", "alice@example.com", "commit", "-m", "BV-SIDE OUT-1 initial")
	baseSHA := runGitAt("2026-11-15T01:00:00Z", "Alice", "alice@example.com", "rev-parse", "HEAD")

	runGitAt("2026-11-15T02:00:00Z", "Alice", "alice@example.com", "checkout", "-b", "feature-x")
	if err := os.WriteFile(filepath.Join(gitDir, ".beads", "issues.jsonl"), []byte(strings.Join([]string{
		`{"id":"BV-SIDE","title":"Side work","status":"closed","priority":1,"issue_type":"task","labels":["backend"],"created_at":"2026-11-15T01:00:00Z","updated_at":"2026-11-15T02:00:00Z"}`,
		`{"id":"OUT-1","title":"Frontend work","status":"closed","priority":1,"issue_type":"task","labels":["frontend"],"created_at":"2026-11-15T01:00:00Z","updated_at":"2026-11-15T01:00:00Z"}`,
	}, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "feature.go"), []byte("package main\nfunc side() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt("2026-11-15T02:00:00Z", "Alice", "alice@example.com", "add", ".")
	runGitAt("2026-11-15T02:00:00Z", "Alice", "alice@example.com", "commit", "-m", "implement side feature")
	sideSHA := runGitAt("2026-11-15T02:00:00Z", "Alice", "alice@example.com", "rev-parse", "HEAD")

	runGitAt("2026-11-15T03:00:00Z", "Alice", "alice@example.com", "checkout", "main")
	if err := os.WriteFile(filepath.Join(gitDir, "shared.go"), []byte("package main\n// v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt("2026-11-15T03:00:00Z", "Bob", "bob@example.com", "add", "shared.go")
	runGitAt("2026-11-15T03:00:00Z", "Bob", "bob@example.com", "commit", "-m", "hotfix shared logic")
	mixedOrphanSHA := runGitAt("2026-11-15T03:00:00Z", "Bob", "bob@example.com", "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(gitDir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt("2026-11-15T04:00:00Z", "Alice", "alice@example.com", "add", "main.go")
	runGitAt("2026-11-15T04:00:00Z", "Alice", "alice@example.com", "commit", "-m", "BV-SIDE future main step")
	futureSHA := runGitAt("2026-11-15T04:00:00Z", "Alice", "alice@example.com", "rev-parse", "HEAD")

	sideTruncOut, stderr, err := runCommandWithTimeout(t, gitDir, exe, "--history-limit", "2", "--robot-commit", sideSHA)
	if err != nil {
		t.Fatalf("side-branch --history-limit 2 --robot-commit failed: %v\nstderr: %s", err, stderr)
	}
	var sidePayload map[string]any
	if err := json.Unmarshal([]byte(sideTruncOut), &sidePayload); err != nil {
		t.Fatalf("unmarshal sideTruncOut: %v", err)
	}
	if sidePayload["is_orphan"] == true || !strings.Contains(sideTruncOut, `"BV-SIDE"`) {
		t.Fatalf("expected side-branch co-commit correlated to BV-SIDE under --history-limit 2:\n%s", sideTruncOut)
	}

	asOfFutureOut, stderr, err := runCommandWithTimeout(t, gitDir, exe, "--as-of", baseSHA, "--robot-commit", futureSHA)
	if err != nil {
		t.Fatalf("--as-of baseSHA --robot-commit futureSHA failed: %v\nstderr: %s", err, stderr)
	}
	var asOfPayload map[string]any
	if err := json.Unmarshal([]byte(asOfFutureOut), &asOfPayload); err != nil {
		t.Fatalf("unmarshal asOfFutureOut: %v", err)
	}
	if related, _ := asOfPayload["related_beads"].([]any); len(related) != 0 || asOfPayload["is_orphan"] == true {
		t.Fatalf("expected future commit excluded under --as-of baseSHA:\n%s", asOfFutureOut)
	}

	mixedScopedOut, stderr, err := runCommandWithTimeout(t, gitDir, exe, "--label", "backend", "--robot-commit", mixedOrphanSHA)
	if err != nil {
		t.Fatalf("--label backend --robot-commit mixedOrphanSHA failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(mixedScopedOut, `"BV-SIDE"`) || strings.Contains(mixedScopedOut, `"OUT-1"`) {
		t.Fatalf("expected --label backend orphan signals to include BV-SIDE and exclude OUT-1:\n%s", mixedScopedOut)
	}
}

func TestWave12RobotContractsAndScoping(t *testing.T) {
	// 1. Schema completeness checks (pure unit, instant)
	schemas := generateRobotSchemas()
	envProps, _ := schemas.Envelope["properties"].(map[string]any)
	saSchema, _ := envProps["source_authority"].(map[string]any)
	saProps, _ := saSchema["properties"].(map[string]any)
	for _, field := range []string{
		"loaded", "failed", "disabled", "valid", "errors", "skipped",
		"read_errors", "visible", "tombstones", "warning_count", "error",
	} {
		if saProps[field] == nil {
			t.Fatalf("envelope.source_authority schema missing %q", field)
		}
	}
	for _, cmdName := range []string{
		"robot-triage", "robot-next", "robot-insights", "robot-plan",
		"robot-priority", "robot-diff", "robot-recipes", "robot-suggest",
		"robot-metrics", "robot-alerts", "robot-drift", "robot-forecast",
		"robot-burndown", "robot-sprint-list", "robot-commit",
	} {
		props := requireRobotSchemaProperties(t, schemas, cmdName)
		for _, field := range []string{"output_format", "version"} {
			if props[field] == nil {
				t.Fatalf("command %q schema missing %q", cmdName, field)
			}
		}
	}
	corrStatsProps := requireRobotSchemaProperties(t, schemas, "robot-correlation-stats")
	for _, field := range []string{"source_path", "source_kind", "scope", "source_authority", "authority_hash", "scope_hash"} {
		if corrStatsProps[field] == nil {
			t.Fatalf("robot-correlation-stats schema missing envelope property %q", field)
		}
	}
	if corrStatsProps["data_hash"] != nil {
		t.Fatalf("robot-correlation-stats schema must not expose data_hash")
	}
	orphansProps := requireRobotSchemaProperties(t, schemas, "robot-orphans")
	for _, field := range []string{"window", "usage_hints"} {
		if orphansProps[field] == nil {
			t.Fatalf("robot-orphans schema missing %q", field)
		}
	}
	orphanStatsProps := requireNestedSchemaProperties(t, orphansProps["stats"], "robot-orphans stats")
	if orphanStatsProps["beads_only_commits"] == nil {
		t.Fatalf("robot-orphans stats schema missing beads_only_commits")
	}

	exe := buildTestBinary(t)

	// 2. --as-of historical reference clock + zero .bvvi disk pollution + scoped .bvvi paths
	histRepo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(histRepo, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	runHistGit := func(ts string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = histRepo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Dev",
			"GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev",
			"GIT_COMMITTER_EMAIL=dev@example.com",
			"GIT_AUTHOR_DATE="+ts,
			"GIT_COMMITTER_DATE="+ts,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runHistGit("2024-01-10T12:00:00Z", "init", "-b", "main")
	histJSONL := strings.Join([]string{
		`{"id":"READY-1","title":"Historical ready task","status":"open","priority":1,"issue_type":"task","labels":["core"],"estimated_minutes":60,"created_at":"2024-01-09T12:00:00Z","updated_at":"2024-01-09T12:00:00Z"}`,
		`{"id":"DEF-1","title":"Future deferred at C1","status":"open","priority":0,"issue_type":"task","labels":["core"],"defer_until":"2024-06-01T00:00:00Z","created_at":"2024-01-09T12:00:00Z","updated_at":"2024-01-09T12:00:00Z"}`,
		`{"id":"DONE-1","title":"Recently closed at C1","status":"closed","priority":1,"issue_type":"task","labels":["core"],"estimated_minutes":120,"created_at":"2024-01-05T12:00:00Z","updated_at":"2024-01-08T12:00:00Z","closed_at":"2024-01-08T12:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(histRepo, ".beads", "issues.jsonl"), []byte(histJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	sprintsJSONL := `{"id":"sprint-1","name":"Jan 2024 Sprint","start_date":"2024-01-01T00:00:00Z","end_date":"2024-01-20T00:00:00Z","bead_ids":["READY-1"]}` + "\n"
	if err := os.WriteFile(filepath.Join(histRepo, ".beads", "sprints.jsonl"), []byte(sprintsJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	runHistGit("2024-01-10T12:00:00Z", "add", ".")
	runHistGit("2024-01-10T12:00:00Z", "commit", "-m", "snapshot C1")
	c1SHA := runHistGit("2024-01-10T12:00:00Z", "rev-parse", "HEAD")

	triageAtC1, stderr, err := runCommandWithTimeout(t, histRepo, exe, "--as-of", c1SHA, "--robot-triage")
	if err != nil {
		t.Fatalf("--as-of C1 --robot-triage failed: %v\nstderr: %s", err, stderr)
	}
	var triageC1Payload struct {
		Triage struct {
			Recommendations []struct {
				ID string `json:"id"`
			} `json:"recommendations"`
		} `json:"triage"`
	}
	if err := json.Unmarshal([]byte(triageAtC1), &triageC1Payload); err != nil {
		t.Fatalf("unmarshal triageAtC1: %v\n%s", err, triageAtC1)
	}
	foundReady1 := false
	for _, rec := range triageC1Payload.Triage.Recommendations {
		if rec.ID == "DEF-1" {
			t.Fatalf("expected DEF-1 deferred at historical commit clock 2024-01-10:\n%s", triageAtC1)
		}
		if rec.ID == "READY-1" {
			foundReady1 = true
		}
	}
	if !foundReady1 {
		t.Fatalf("expected READY-1 recommended at C1:\n%s", triageAtC1)
	}

	alertsAtC1, stderr, err := runCommandWithTimeout(t, histRepo, exe, "--as-of", c1SHA, "--robot-alerts")
	if err != nil {
		t.Fatalf("--as-of C1 --robot-alerts failed: %v\nstderr: %s", err, stderr)
	}
	if strings.Contains(alertsAtC1, `"stale_issue"`) {
		t.Fatalf("expected zero stale_issue alerts at historical commit clock 2024-01-10:\n%s", alertsAtC1)
	}

	searchAtC1, stderr, err := runCommandWithTimeout(t, histRepo, exe, "--as-of", c1SHA, "--search", "Historical ready", "--robot-search")
	if err != nil {
		t.Fatalf("--as-of C1 --robot-search failed: %v\nstderr: %s", err, stderr)
	}
	var searchC1Payload struct {
		IndexPath string `json:"index_path"`
		Loaded    bool   `json:"loaded"`
	}
	if err := json.Unmarshal([]byte(searchAtC1), &searchC1Payload); err != nil {
		t.Fatalf("unmarshal searchAtC1: %v", err)
	}
	if !strings.HasPrefix(filepath.Base(searchC1Payload.IndexPath), "historical-") {
		t.Fatalf("expected dedicated historical-* index_path for --as-of search, got %q", searchC1Payload.IndexPath)
	}
	if searchC1Payload.Loaded {
		t.Fatalf("expected cold historical cache on first --as-of search, got Loaded=true")
	}
	searchAtC1Cached, stderr, err := runCommandWithTimeout(t, histRepo, exe, "--as-of", c1SHA, "--search", "Historical ready", "--robot-search")
	if err != nil {
		t.Fatalf("second --as-of C1 --robot-search failed: %v\nstderr: %s", err, stderr)
	}
	var searchC1CachedPayload struct {
		IndexPath string `json:"index_path"`
		Loaded    bool   `json:"loaded"`
	}
	if err := json.Unmarshal([]byte(searchAtC1Cached), &searchC1CachedPayload); err != nil {
		t.Fatalf("unmarshal searchAtC1Cached: %v", err)
	}
	if !searchC1CachedPayload.Loaded || searchC1CachedPayload.IndexPath != searchC1Payload.IndexPath {
		t.Fatalf("expected second --as-of search to reuse historical cache %q, got %+v", searchC1Payload.IndexPath, searchC1CachedPayload)
	}
	if entries, rErr := os.ReadDir(filepath.Join(histRepo, ".bv", "semantic")); rErr == nil {
		for _, ent := range entries {
			if !strings.HasPrefix(ent.Name(), "historical-") {
				t.Fatalf("expected live semantic index to remain untouched during --as-of search, found %q", ent.Name())
			}
		}
	}

	// Custom --db search index path isolation
	altJSONLPath := filepath.Join(t.TempDir(), "alt-issues.jsonl")
	if err := os.WriteFile(altJSONLPath, []byte(histJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	dbSearchOut, stderr, err := runCommandWithTimeout(t, histRepo, exe, "--db", altJSONLPath, "--search", "Historical", "--robot-search")
	if err != nil {
		t.Fatalf("--db --robot-search failed: %v\nstderr: %s", err, stderr)
	}
	var dbSearchPayload struct {
		IndexPath string `json:"index_path"`
	}
	if err := json.Unmarshal([]byte(dbSearchOut), &dbSearchPayload); err != nil {
		t.Fatalf("unmarshal dbSearchOut: %v", err)
	}
	if filepath.Base(dbSearchPayload.IndexPath) == "issues.bvvi" {
		t.Fatalf("expected --db search to use scoped .bvvi filename, got %q", dbSearchPayload.IndexPath)
	}

	// Sprint/forecast unsupported scope reporting under --as-of
	sprintListAsOf, stderr, err := runCommandWithTimeout(t, histRepo, exe, "--as-of", c1SHA, "--robot-sprint-list")
	if err != nil {
		t.Fatalf("--as-of --robot-sprint-list failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(sprintListAsOf, `"as_of"`) || !strings.Contains(sprintListAsOf, `"unsupported"`) {
		t.Fatalf("expected robot-sprint-list under --as-of to report unsupported as_of:\n%s", sprintListAsOf)
	}
	forecastSprintAsOf, stderr, err := runCommandWithTimeout(t, histRepo, exe, "--as-of", c1SHA, "--forecast-sprint", "sprint-1", "--robot-forecast", "all")
	if err != nil {
		t.Fatalf("--as-of --forecast-sprint --robot-forecast failed: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(forecastSprintAsOf, `"as_of"`) || !strings.Contains(forecastSprintAsOf, `"unsupported"`) {
		t.Fatalf("expected robot-forecast --forecast-sprint under --as-of to report unsupported as_of:\n%s", forecastSprintAsOf)
	}

	// 3. --recipe actionable preserves Velocity without leaking excluded closed IDs,
	//    --robot-metrics populates timing/cache, --brief compacts grouped recs, and BV_THEME=invalid stays silent on robot stderr
	now := time.Now().UTC()
	recentClosed := now.Add(-48 * time.Hour).Format(time.RFC3339)
	recentCreated := now.Add(-96 * time.Hour).Format(time.RFC3339)
	liveDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(liveDir, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	liveJSONL := strings.Join([]string{
		fmt.Sprintf(`{"id":"ACT-1","title":"Actionable backend item","status":"open","priority":1,"issue_type":"task","labels":["backend"],"estimated_minutes":60,"created_at":%q,"updated_at":%q}`, recentCreated, recentClosed),
		fmt.Sprintf(`{"id":"CLOSED-SECRET-99","title":"Closed item for velocity","status":"closed","priority":1,"issue_type":"task","labels":["backend"],"estimated_minutes":180,"created_at":%q,"updated_at":%q,"closed_at":%q}`, recentCreated, recentClosed, recentClosed),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(liveDir, ".beads", "issues.jsonl"), []byte(liveJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	recTriageOut, stderr, err := runCommandWithEnv(t, liveDir, []string{"BV_THEME=invalid-theme-xyz"}, exe, "--recipe", "actionable", "--robot-triage")
	if err != nil {
		t.Fatalf("--recipe actionable --robot-triage failed: %v\nstderr: %s", err, stderr)
	}
	if strings.TrimSpace(stderr) != "" {
		t.Fatalf("expected zero stderr for BV_THEME=invalid in robot mode, got: %q", stderr)
	}
	if strings.Contains(recTriageOut, "CLOSED-SECRET-99") {
		t.Fatalf("--recipe actionable leaked excluded closed ID CLOSED-SECRET-99:\n%s", recTriageOut)
	}
	var recTriagePayload struct {
		Triage struct {
			ProjectHealth struct {
				Velocity struct {
					ClosedLast7Days int `json:"closed_last_7_days"`
				} `json:"velocity"`
			} `json:"project_health"`
		} `json:"triage"`
	}
	if err := json.Unmarshal([]byte(recTriageOut), &recTriagePayload); err != nil {
		t.Fatalf("unmarshal recTriageOut: %v", err)
	}
	if recTriagePayload.Triage.ProjectHealth.Velocity.ClosedLast7Days < 1 {
		t.Fatalf("expected velocity closed_last_7_days >= 1 under --recipe actionable, got %d", recTriagePayload.Triage.ProjectHealth.Velocity.ClosedLast7Days)
	}

	recCapOut, stderr, err := runCommandWithTimeout(t, liveDir, exe, "--recipe", "actionable", "--robot-capacity")
	if err != nil {
		t.Fatalf("--recipe actionable --robot-capacity failed: %v\nstderr: %s", err, stderr)
	}
	if strings.Contains(recCapOut, "CLOSED-SECRET-99") {
		t.Fatalf("--recipe actionable --robot-capacity leaked CLOSED-SECRET-99:\n%s", recCapOut)
	}
	var recCapPayload struct {
		VelocityMinutesPerDay float64 `json:"velocity_minutes_per_day"`
	}
	if err := json.Unmarshal([]byte(recCapOut), &recCapPayload); err != nil {
		t.Fatalf("unmarshal recCapOut: %v", err)
	}
	if recCapPayload.VelocityMinutesPerDay <= 0 {
		t.Fatalf("expected positive velocity_minutes_per_day under --recipe actionable, got %v", recCapPayload.VelocityMinutesPerDay)
	}

	metricsOut, stderr, err := runCommandWithTimeout(t, liveDir, exe, "--robot-metrics")
	if err != nil {
		t.Fatalf("--robot-metrics failed: %v\nstderr: %s", err, stderr)
	}
	var metricsPayload struct {
		Timing []map[string]any `json:"timing"`
		Cache  []map[string]any `json:"cache"`
	}
	if err := json.Unmarshal([]byte(metricsOut), &metricsPayload); err != nil {
		t.Fatalf("unmarshal metricsOut: %v", err)
	}
	if len(metricsPayload.Timing) == 0 || len(metricsPayload.Cache) == 0 {
		t.Fatalf("expected non-empty timing (%d) and cache (%d) in --robot-metrics:\n%s", len(metricsPayload.Timing), len(metricsPayload.Cache), metricsOut)
	}

	briefTrackOut, stderr, err := runCommandWithTimeout(t, liveDir, exe, "--robot-triage-by-track", "--brief")
	if err != nil {
		t.Fatalf("--robot-triage-by-track --brief failed: %v\nstderr: %s", err, stderr)
	}
	if strings.Contains(briefTrackOut, `"breakdown"`) {
		t.Fatalf("expected --robot-triage-by-track --brief to omit full recommendation breakdown:\n%s", briefTrackOut)
	}

	// 4. --agents-check --format json without --robot-* + preference persistence on --agents-add / --agents-remove
	agentsDir := t.TempDir()
	isoHome := t.TempDir()
	isoXDG := filepath.Join(isoHome, ".config")
	agentsEnv := []string{
		"HOME=" + isoHome,
		"XDG_CONFIG_HOME=" + isoXDG,
		"BV_NO_SAVED_CONFIG=",
	}
	checkFmtOut, stderr, err := runCommandWithEnv(t, agentsDir, agentsEnv, exe, "--agents-check", "--format", "json")
	if err != nil {
		t.Fatalf("--agents-check --format json failed: %v\nstderr: %s", err, stderr)
	}
	var checkFmtPayload map[string]any
	if err := json.Unmarshal([]byte(checkFmtOut), &checkFmtPayload); err != nil {
		t.Fatalf("expected JSON from --agents-check --format json, got:\n%s\nerr: %v", checkFmtOut, err)
	}
	if checkFmtPayload["action"] != "check" {
		t.Fatalf("expected action=check, got %#v", checkFmtPayload)
	}

	if _, stderr, err := runCommandWithEnv(t, agentsDir, agentsEnv, exe, "--agents-add", "--agents-force", "--format", "json"); err != nil {
		t.Fatalf("--agents-add --agents-force --format json failed: %v\nstderr: %s", err, stderr)
	}
	t.Setenv("HOME", isoHome)
	t.Setenv("XDG_CONFIG_HOME", isoXDG)
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	prefAfterAdd, err := agents.LoadAgentPromptPreference(agentsDir)
	if err != nil || prefAfterAdd == nil || prefAfterAdd.BlurbVersionAdded != agents.BlurbVersion {
		t.Fatalf("expected BlurbVersionAdded=%d after --agents-add, got pref=%+v err=%v", agents.BlurbVersion, prefAfterAdd, err)
	}
	if _, stderr, err := runCommandWithEnv(t, agentsDir, agentsEnv, exe, "--agents-remove", "--agents-force", "--format", "json"); err != nil {
		t.Fatalf("--agents-remove --agents-force --format json failed: %v\nstderr: %s", err, stderr)
	}
	prefAfterRemove, err := agents.LoadAgentPromptPreference(agentsDir)
	if err != nil || prefAfterRemove == nil || !prefAfterRemove.DontAskAgain {
		t.Fatalf("expected DontAskAgain=true after --agents-remove, got pref=%+v err=%v", prefAfterRemove, err)
	}

	// 5. --export-group-by status & --export-format html with recipe metrics
	groupedMDPath := filepath.Join(histRepo, "grouped.md")
	if _, stderr, err := runCommandWithTimeout(t, histRepo, exe, "--export-md", groupedMDPath, "--export-group-by", "status", "--no-hooks"); err != nil {
		t.Fatalf("--export-md --export-group-by status failed: %v\nstderr: %s", err, stderr)
	}
	groupedMDBytes, err := os.ReadFile(groupedMDPath)
	if err != nil {
		t.Fatal(err)
	}
	groupedMD := string(groupedMDBytes)
	if !strings.Contains(groupedMD, "## Group: 🟢 open (2)") || !strings.Contains(groupedMD, "## Group: ⚫ closed (1)") {
		t.Fatalf("expected --export-group-by status headings in grouped.md:\n%s", groupedMD)
	}

	if err := os.MkdirAll(filepath.Join(histRepo, ".bv"), 0o755); err != nil {
		t.Fatal(err)
	}
	customRecipeYAML := `recipes:
  metrics-html:
    description: Custom HTML metrics report
    filters:
      status: [open]
    metrics: [pagerank, betweenness, impact, kcore, slack]
    view:
      columns: [id, title, priority, status]
      show_metrics: true
`
	if err := os.WriteFile(filepath.Join(histRepo, ".bv", "recipes.yaml"), []byte(customRecipeYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	htmlReportPath := filepath.Join(histRepo, "report.html")
	if _, stderr, err := runCommandWithTimeout(t, histRepo, exe, "--recipe", "metrics-html", "--export", htmlReportPath, "--export-format", "html", "--no-hooks"); err != nil {
		t.Fatalf("--recipe metrics-html --export --export-format html failed: %v\nstderr: %s", err, stderr)
	}
	htmlReportBytes, err := os.ReadFile(htmlReportPath)
	if err != nil {
		t.Fatal(err)
	}
	htmlReport := string(htmlReportBytes)
	if !strings.Contains(strings.ToLower(htmlReport), "<html") || !strings.Contains(htmlReport, "<th>PageRank</th>") || !strings.Contains(htmlReport, "<th>Betweenness</th>") || !strings.Contains(htmlReport, "<th>Critical Path</th>") || !strings.Contains(htmlReport, "<th>K-Core</th>") || !strings.Contains(htmlReport, "<th>Slack</th>") {
		t.Fatalf("expected HTML report with PageRank/Betweenness/Critical Path/K-Core/Slack headers from metrics-html recipe:\n%s", htmlReport)
	}

	// 6. reloadSingleRepoAutoDiscoverForUI switches to a fresher valid sibling SQLite beads.db
	siblingDir := t.TempDir()
	siblingBeads := filepath.Join(siblingDir, ".beads")
	if err := os.MkdirAll(siblingBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	siblingJSONL := filepath.Join(siblingBeads, "issues.jsonl")
	if err := os.WriteFile(siblingJSONL, []byte(`{"id":"J-1","title":"From JSONL","status":"open","priority":1,"issue_type":"task","created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-10T00:00:00Z"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	olderT := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	newerT := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	_ = os.Chtimes(siblingJSONL, olderT, olderT)

	siblingDBPath := filepath.Join(siblingBeads, "beads.db")
	sibDB, err := sql.Open("sqlite", siblingDBPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = sibDB.Exec(`
		CREATE TABLE issues (id TEXT PRIMARY KEY, title TEXT NOT NULL, status TEXT NOT NULL, priority INTEGER NOT NULL, issue_type TEXT NOT NULL, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL);
		INSERT INTO issues (id, title, status, priority, issue_type, created_at, updated_at) VALUES ('DB-1', 'From Fresher SQLite', 'open', 1, 'task', '2026-11-10T00:00:00Z', '2026-11-15T00:00:00Z');
	`)
	_ = sibDB.Close()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(siblingDBPath, newerT, newerT)

	autoReloaded, err := reloadSingleRepoAutoDiscoverForUI(
		context.Background(),
		siblingDir,
		datasource.DataSource{Type: datasource.SourceTypeJSONLLocal, Path: siblingJSONL},
		false,
		"",
		"",
	)
	if err != nil {
		t.Fatalf("reloadSingleRepoAutoDiscoverForUI failed: %v", err)
	}
	if len(autoReloaded.Issues) != 1 || autoReloaded.Issues[0].ID != "DB-1" {
		t.Fatalf("expected reloadSingleRepoAutoDiscoverForUI to pick fresher sibling SQLite DB-1, got %+v", autoReloaded.Issues)
	}
	if autoReloaded.SourcePath != siblingDBPath {
		t.Fatalf("expected SourcePath=%q, got %q", siblingDBPath, autoReloaded.SourcePath)
	}
}

func TestWave13Round1AuditRemediations_CLI(t *testing.T) {
	// 1. [D-3] CLI normalization edge cases: separate-token value flags whose values match
	// primary non-robot names, --search/--diff-since with --json, negated bool flags, and single-dash -robot-plan / -agents=add.
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{
			args: []string{"--label", "export", "--json"},
			want: []string{"--robot-triage", "--label", "export", "--format", "json"},
		},
		{
			args: []string{"--recipe", "stats", "--json"},
			want: []string{"--robot-triage", "--recipe", "stats", "--format", "json"},
		},
		{
			args: []string{"--as-of", "baseline-info", "--json"},
			want: []string{"--robot-triage", "--as-of", "baseline-info", "--format", "json"},
		},
		{
			args: []string{"--search", "version", "--json"},
			want: []string{"--robot-search", "--search", "version", "--format", "json"},
		},
		{
			args: []string{"--diff-since", "HEAD~1", "--json"},
			want: []string{"--robot-diff", "--diff-since", "HEAD~1", "--format", "json"},
		},
		{
			args: []string{"--robot-triage=false", "--json"},
			want: []string{"--robot-triage", "--format", "json"},
		},
	} {
		got := rewriteAgentIntentArgs(tc.args)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("rewriteAgentIntentArgs(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}

	if hasNonRobotPrimaryArg([]string{"--export-include-graph=false", "triage"}) {
		t.Fatal("expected --export-include-graph=false NOT to be treated as a primary non-robot command")
	}

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.String("agents", "", "")
	fs.Bool("agents-add", false, "")
	fs.Bool("agents-force", false, "")
	fs.Bool("robot-plan", false, "")
	singleDashPlan := rewriteSingleDashLongFlags([]string{"-robot-plan", "--json"}, fs)
	normalizedPlan := rewriteSingleDashLongFlags(rewriteAgentIntentArgs(singleDashPlan), fs)
	wantPlan := []string{"--robot-plan", "--format", "json"}
	if !reflect.DeepEqual(normalizedPlan, wantPlan) {
		t.Fatalf("single-dash -robot-plan --json normalization = %v, want %v", normalizedPlan, wantPlan)
	}
	singleDash := rewriteSingleDashLongFlags([]string{"-agents-add", "-agents-force"}, fs)
	normalizedAgents := rewriteSingleDashLongFlags(rewriteAgentIntentArgs(singleDash), fs)
	wantAgents := []string{"--agents-add", "--agents-force"}
	if !reflect.DeepEqual(normalizedAgents, wantAgents) {
		t.Fatalf("single-dash -agents-add -agents-force normalization = %v, want %v", normalizedAgents, wantAgents)
	}

	// 2. [D-5] & [B-1] reloadSingleRepoAutoDiscoverForUI is silent on stderr even when JSONL contains malformed lines.
	noisyDir := t.TempDir()
	noisyBeads := filepath.Join(noisyDir, ".beads")
	if err := os.MkdirAll(noisyBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	noisyJSONL := filepath.Join(noisyBeads, "issues.jsonl")
	noisyContent := strings.Join([]string{
		`{"id":"OK-1","title":"Valid issue","status":"open","priority":1,"issue_type":"task","created_at":"2026-11-10T00:00:00Z","updated_at":"2026-11-10T00:00:00Z"}`,
		`{malformed json line`,
	}, "\n") + "\n"
	if err := os.WriteFile(noisyJSONL, []byte(noisyContent), 0o644); err != nil {
		t.Fatal(err)
	}

	origStderr := os.Stderr
	rPipe, wPipe, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatal(pipeErr)
	}
	os.Stderr = wPipe
	silentReload, reloadErr := reloadSingleRepoAutoDiscoverForUI(context.Background(), noisyDir, datasource.DataSource{}, false, "", "")
	_ = wPipe.Close()
	os.Stderr = origStderr
	var capturedStderr bytes.Buffer
	_, _ = capturedStderr.ReadFrom(rPipe)
	_ = rPipe.Close()

	if reloadErr != nil {
		t.Fatalf("silent reload failed: %v", reloadErr)
	}
	if capturedStderr.Len() != 0 {
		t.Fatalf("expected 0 stderr bytes during TUI reload, got %q", capturedStderr.String())
	}
	if silentReload.SourcePath != noisyJSONL {
		t.Fatalf("expected SourcePath=%q, got %q", noisyJSONL, silentReload.SourcePath)
	}
	if !silentReload.AuthorityIncomplete {
		t.Fatal("expected AuthorityIncomplete=true when malformed JSONL line dropped")
	}

	// 3. [D-7] & [D-10] --export-group-by validation, HTML grouping, and --as-of ReferenceNow() without SOURCE_DATE_EPOCH.
	bin := buildTestBinary(t)
	gitDir := t.TempDir()
	runGit := func(envExtra []string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = gitDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		cmd.Env = append(cmd.Env, envExtra...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGit(nil, "init", "-b", "main")
	gitBeads := filepath.Join(gitDir, ".beads")
	if err := os.MkdirAll(gitBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIssues := strings.Join([]string{
		`{"id":"HIST-1","title":"Historical bug","status":"open","priority":1,"issue_type":"bug","created_at":"2026-05-25T00:00:00Z","updated_at":"2026-05-31T00:00:00Z"}`,
		`{"id":"HIST-2","title":"Historical task","status":"open","priority":2,"issue_type":"task","created_at":"2026-05-25T00:00:00Z","updated_at":"2026-05-31T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(gitBeads, "issues.jsonl"), []byte(gitIssues), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	histDate := []string{"GIT_AUTHOR_DATE=2026-06-01T12:00:00Z", "GIT_COMMITTER_DATE=2026-06-01T12:00:00Z"}
	runGit(histDate, "add", ".")
	runGit(histDate, "commit", "-m", "HIST-1: initial commit")
	oldSHA := runGit(nil, "rev-parse", "HEAD")

	cleanEnv := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "SOURCE_DATE_EPOCH=") {
			continue
		}
		cleanEnv = append(cleanEnv, kv)
	}
	cleanEnv = append(cleanEnv, "BV_NO_SAVED_CONFIG=1", "BV_TEST_MODE=1", "BV_NO_BROWSER=1")

	// Invalid --export-group-by rejected before loading
	badGroupCmd := exec.Command(bin, "--export", filepath.Join(gitDir, "bad.md"), "--export-group-by=bogus")
	badGroupCmd.Dir = gitDir
	badGroupCmd.Env = cleanEnv
	badGroupOut, badGroupErr := badGroupCmd.CombinedOutput()
	if badGroupErr == nil || !strings.Contains(string(badGroupOut), "invalid --export-group-by") {
		t.Fatalf("expected invalid --export-group-by rejection, err=%v out=%s", badGroupErr, string(badGroupOut))
	}

	// HTML report with --export-group-by=type and --as-of stamps historical CommitTime and renders grouped sections
	htmlOutPath := filepath.Join(gitDir, "grouped.html")
	htmlCmd := exec.Command(bin, "--export", htmlOutPath, "--export-format=html", "--export-group-by=type", "--as-of", oldSHA)
	htmlCmd.Dir = gitDir
	htmlCmd.Env = cleanEnv
	if out, err := htmlCmd.CombinedOutput(); err != nil {
		t.Fatalf("grouped html export failed: %v\n%s", err, string(out))
	}
	htmlBytes, err := os.ReadFile(htmlOutPath)
	if err != nil {
		t.Fatal(err)
	}
	htmlText := string(htmlBytes)
	if !strings.Contains(htmlText, `class="issue-group"`) ||
		!strings.Contains(htmlText, `data-group="bug"`) ||
		!strings.Contains(htmlText, `data-group="task"`) ||
		!strings.Contains(htmlText, "01 Jun 2026") {
		t.Fatalf("expected grouped HTML sections and 01 Jun 2026 historical RFC1123 timestamp, got:\n%s", htmlText)
	}

	// --emit-script --as-of stamps historical CommitTime header without SOURCE_DATE_EPOCH
	emitCmd := exec.Command(bin, "--emit-script", "--as-of", oldSHA)
	emitCmd.Dir = gitDir
	emitCmd.Env = cleanEnv
	emitBytes, err := emitCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("emit-script --as-of failed: %v\n%s", err, string(emitBytes))
	}
	if !strings.Contains(string(emitBytes), "2026-06-01T12:00:00Z") {
		t.Fatalf("expected emit-script --as-of header to use historical 2026-06-01T12:00:00Z, got:\n%s", string(emitBytes))
	}

	// --robot-history --as-of <oldSHA> --history-since=2d evaluates relative time against 2026-06-01T12:00:00Z (not wall clock!)
	histCmd := exec.Command(bin, "--robot-history", "--as-of", oldSHA, "--history-since=2d")
	histCmd.Dir = gitDir
	histCmd.Env = cleanEnv
	histBytes, err := histCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("robot-history --as-of --history-since=2d failed: %v\n%s", err, string(histBytes))
	}
	if !strings.Contains(string(histBytes), oldSHA[:7]) {
		t.Fatalf("expected robot-history --as-of --history-since=2d to include commit %s relative to CommitTime, got:\n%s", oldSHA[:7], string(histBytes))
	}

	// [R2-A1] Corrupt sibling beads.db must mark source_authority degraded (claim_safe=false)
	// and never emit a claim_command targeting the corrupt beads.db in single-repo, --db, or --workspace modes.
	corruptRepo := filepath.Join(t.TempDir(), "corrupt-sibling")
	corruptBeads := filepath.Join(corruptRepo, ".beads")
	if err := os.MkdirAll(corruptBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corruptBeads, "metadata.json"), []byte(`{"database":"beads.db","jsonl_export":"issues.jsonl","backend":"sqlite"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	corruptDB := filepath.Join(corruptBeads, "beads.db")
	if err := os.WriteFile(corruptDB, []byte("not a valid sqlite database"), 0o644); err != nil {
		t.Fatal(err)
	}
	corruptJSONL := filepath.Join(corruptBeads, "issues.jsonl")
	if err := os.WriteFile(corruptJSONL, []byte(`{"id":"CS-1","title":"Open task","status":"open","priority":1,"issue_type":"task","created_at":"2026-08-01T00:00:00Z","updated_at":"2026-08-02T00:00:00Z"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(corruptDB, t0, t0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(corruptJSONL, t0.Add(5*time.Minute), t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}

	wsPath := filepath.Join(corruptRepo, "ws.yaml")
	wsYAML := fmt.Sprintf("name: test-ws\nrepos:\n  - name: main\n    path: %q\n    prefix: cs-\n", corruptRepo)
	if err := os.WriteFile(wsPath, []byte(wsYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, argv := range [][]string{
		{"--robot-next"},
		{"--db", corruptJSONL, "--robot-next"},
		{"--workspace", wsPath, "--robot-next"},
	} {
		cmd := exec.Command(bin, argv...)
		cmd.Dir = corruptRepo
		cmd.Env = cleanEnv
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("bv %v failed: %v", argv, err)
		}
		var payload map[string]any
		if err := json.Unmarshal(out, &payload); err != nil {
			t.Fatalf("bv %v invalid JSON: %v\n%s", argv, err, string(out))
		}
		sa, _ := payload["source_authority"].(map[string]any)
		if sa == nil || sa["claim_safe"] != false || sa["state"] != "partial" || sa["readiness"] != "provisional" {
			t.Fatalf("bv %v expected claim_safe=false state=partial readiness=provisional, got %+v", argv, sa)
		}
		sources, _ := sa["sources"].([]any)
		if len(sources) == 0 {
			t.Fatalf("bv %v expected non-empty source_authority.sources, got %+v", argv, sa)
		}
		src0, _ := sources[0].(map[string]any)
		if src0["stale"] != true {
			t.Fatalf("bv %v expected source_authority.sources[0].stale=true, got %+v", argv, src0)
		}
		claimCmd, _ := payload["claim_command"].(string)
		if strings.Contains(claimCmd, "beads.db") {
			t.Fatalf("bv %v leaked corrupt beads.db into claim_command: %q", argv, claimCmd)
		}
	}

	// [R2-D1] All boolean forms of --json=<bool> and --toon=<bool> (1/0/yes/no/on/off) rewrite cleanly
	// without launching the TUI, --toon=<neg> overrides BV_OUTPUT_FORMAT=toon back to JSON, and
	// value-taking flags (--label --json) never consume --json as a structured-output alias.
	for _, aliasFlag := range []string{"--json=0", "--json=no", "--toon=0", "--toon=off"} {
		aliasCmd := exec.Command(bin, aliasFlag)
		aliasCmd.Dir = gitDir
		aliasCmd.Env = append(append([]string(nil), cleanEnv...), "BV_OUTPUT_FORMAT=toon")
		aliasOut, err := aliasCmd.Output()
		if err != nil {
			t.Fatalf("bv %s failed: %v", aliasFlag, err)
		}
		var aliasObj map[string]any
		if err := json.Unmarshal(aliasOut, &aliasObj); err != nil || aliasObj["data_hash"] == nil {
			t.Fatalf("expected bv %s to emit valid robot triage JSON, got: %s", aliasFlag, string(aliasOut))
		}
	}
	if got := rewriteAgentIntentArgs([]string{"--label", "--json"}); len(got) != 2 || got[0] != "--label" || got[1] != "--json" {
		t.Fatalf("expected --label --json to preserve label value untouched, got %v", got)
	}
	toonOverrideCmd := exec.Command(bin, "--robot-next", "--toon=0")
	toonOverrideCmd.Dir = gitDir
	toonOverrideCmd.Env = append(append([]string(nil), cleanEnv...), "BV_OUTPUT_FORMAT=toon")
	toonOverrideOut, err := toonOverrideCmd.Output()
	if err != nil {
		t.Fatalf("bv --robot-next --toon=0 failed: %v", err)
	}
	var nextObj map[string]any
	if err := json.Unmarshal(toonOverrideOut, &nextObj); err != nil {
		t.Fatalf("expected --robot-next --toon=0 to override BV_OUTPUT_FORMAT=toon to valid JSON, got: %s", string(toonOverrideOut))
	}
}

func TestResolvePagesSource_NeverCrawlsHomeOrUnrelatedReposOnEmptyProject(t *testing.T) {
	if isSuspiciousIssueCount(0, 0) {
		t.Fatal("expected 0 issues with expected=0 (brand-new repo) not to be marked suspicious")
	}
	if !isSuspiciousIssueCount(0, 10) {
		t.Fatal("expected 0 issues when expected=10 to be marked suspicious")
	}

	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("BEADS_DB", "")
	t.Setenv("BEADS_DIR", "")

	unrelatedRepo := filepath.Join(fakeHome, "other-secret-project")
	unrelatedBeads := filepath.Join(unrelatedRepo, ".beads")
	if err := os.MkdirAll(unrelatedBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	var secretLines []string
	for i := 1; i <= 12; i++ {
		secretLines = append(secretLines, fmt.Sprintf(`{"id":"SECRET-%d","title":"Confidential issue %d","status":"open","issue_type":"task","priority":1}`, i, i))
	}
	secretPath := filepath.Join(unrelatedBeads, "issues.jsonl")
	if err := os.WriteFile(secretPath, []byte(strings.Join(secretLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	activeRepo := t.TempDir()
	activeBeads := filepath.Join(activeRepo, ".beads")
	if err := os.MkdirAll(activeBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	activeJSONL := filepath.Join(activeBeads, "issues.jsonl")
	if err := os.WriteFile(activeJSONL, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}

	staleCrossRepoCfg := &export.WizardConfig{
		RepoName:       "other-secret-project",
		SourcePath:     secretPath,
		SourceBeadsDir: unrelatedBeads,
		SourceRepoRoot: unrelatedRepo,
		LastIssueCount: 12,
	}
	src, err := resolvePagesSource(staleCrossRepoCfg, activeJSONL)
	if err != nil {
		t.Fatalf("resolvePagesSource failed on empty active project: %v", err)
	}
	if len(src.Issues) != 0 {
		t.Fatalf("expected 0 issues from empty active project, leaked %d issues from %s", len(src.Issues), src.SourcePath)
	}
	if filepath.Clean(src.BeadsDir) != filepath.Clean(activeBeads) {
		t.Fatalf("expected active beads dir %s, got %s", activeBeads, src.BeadsDir)
	}
}

func TestWave14TrackD_ScopingCapacityIgnoreAndPrivacyRegressions(t *testing.T) {
	// 1. User config honors XDG_CONFIG_HOME and BV_NO_SAVED_CONFIG=1.
	xdgDir := t.TempDir()
	bvCfgDir := filepath.Join(xdgDir, "bv")
	if err := os.MkdirAll(bvCfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bvCfgDir, "config.yaml"), []byte("theme: light\nexperimental:\n  background_mode: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", xdgDir)
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	if th, ok := loadThemeFromUserConfig(); !ok || th != "light" {
		t.Fatalf("expected XDG config theme=light, got (%q, %v)", th, ok)
	}
	if bg, ok := loadBackgroundModeFromUserConfig(); !ok || !bg {
		t.Fatalf("expected XDG config background_mode=true, got (%v, %v)", bg, ok)
	}
	t.Setenv("BV_NO_SAVED_CONFIG", "1")
	if th, ok := loadThemeFromUserConfig(); ok || th != "" {
		t.Fatalf("BV_NO_SAVED_CONFIG=1 must suppress theme config read, got (%q, %v)", th, ok)
	}
	if bg, ok := loadBackgroundModeFromUserConfig(); ok || bg {
		t.Fatalf("BV_NO_SAVED_CONFIG=1 must suppress background_mode config read, got (%v, %v)", bg, ok)
	}
	t.Setenv("BV_NO_SAVED_CONFIG", "")

	exe := buildTestBinary(t)
	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	srcDir := filepath.Join(repo, "src")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=tester@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")

	// Seed 2-hop heavy chain (h1->h2: 180+180=360m) vs 3-hop light chain (l1->l2->l3: 15+15+15=45m)
	// plus cross-label dependency (l1 depends on x1 in label "infra") plus template/pinned items.
	seedIssues := strings.Join([]string{
		`{"id":"x1","title":"Infra blocker","status":"open","priority":1,"issue_type":"task","labels":["infra"],"estimated_minutes":30,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"h1","title":"Heavy root","status":"open","priority":1,"issue_type":"task","assignee":"alice","labels":["core"],"estimated_minutes":180,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"h2","title":"Heavy leaf","status":"open","priority":2,"issue_type":"task","labels":["core"],"estimated_minutes":180,"dependencies":[{"issue_id":"h2","depends_on_id":"h1","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"l1","title":"Light root","status":"open","priority":2,"issue_type":"task","labels":["core"],"estimated_minutes":15,"dependencies":[{"issue_id":"l1","depends_on_id":"x1","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"l2","title":"Light mid","status":"open","priority":2,"issue_type":"task","labels":["core"],"estimated_minutes":15,"dependencies":[{"issue_id":"l2","depends_on_id":"l1","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"l3","title":"Light leaf","status":"open","priority":2,"issue_type":"task","labels":["core"],"estimated_minutes":15,"dependencies":[{"issue_id":"l3","depends_on_id":"l2","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"tmpl-1","title":"Template item","status":"open","priority":1,"issue_type":"task","is_template":true,"labels":["core"],"estimated_minutes":999,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(seedIssues), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "core.go"), []byte("package src\nfunc Core() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "chore: seed repo")

	if err := os.WriteFile(filepath.Join(srcDir, "core.go"), []byte("package src\nfunc Core() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "feat(core): implement h1 core pipeline")
	headSHA := runGit("rev-parse", "HEAD")

	// 2. --robot-capacity uses weighted longest chain (serial_minutes == critical_path_minutes == 360) and excludes template items.
	capOut, capErr, err := runCommandWithTimeout(t, repo, exe, "--robot-capacity", "--label", "core")
	if err != nil {
		t.Fatalf("--robot-capacity failed: %v\nstderr=%s", err, capErr)
	}
	var capPayload struct {
		OpenIssueCount      int      `json:"open_issue_count"`
		SerialMinutes       int      `json:"serial_minutes"`
		CriticalPathMinutes int      `json:"critical_path_minutes"`
		CriticalPath        []string `json:"critical_path"`
	}
	if err := json.Unmarshal([]byte(capOut), &capPayload); err != nil {
		t.Fatalf("unmarshal capacity: %v\n%s", err, capOut)
	}
	if capPayload.OpenIssueCount != 5 {
		t.Fatalf("expected 5 non-template open issues in core label, got %d", capPayload.OpenIssueCount)
	}
	if capPayload.SerialMinutes != capPayload.CriticalPathMinutes || capPayload.CriticalPathMinutes < 360 {
		t.Fatalf("expected weighted serial_minutes == critical_path_minutes >= 360, got serial=%d cp=%d path=%v",
			capPayload.SerialMinutes, capPayload.CriticalPathMinutes, capPayload.CriticalPath)
	}
	if len(capPayload.CriticalPath) != 2 || capPayload.CriticalPath[0] != "h1" || capPayload.CriticalPath[1] != "h2" {
		t.Fatalf("expected weighted critical_path=[h1 h2] to beat 3-hop light chain, got %v", capPayload.CriticalPath)
	}

	// 3. --robot-insights --label core excludes 1-hop prerequisite x1 from candidate rankings while keeping x1 in full_stats dependency context.
	insOut, insErr, err := runCommandWithTimeout(t, repo, exe, "--robot-insights", "--label", "core")
	if err != nil {
		t.Fatalf("--robot-insights --label core failed: %v\nstderr=%s", err, insErr)
	}
	var insPayload struct {
		Bottlenecks []struct {
			ID string `json:"ID"`
		} `json:"Bottlenecks"`
		Keystones []struct {
			ID string `json:"ID"`
		} `json:"Keystones"`
		TopWhatIfs []struct {
			IssueID string `json:"issue_id"`
		} `json:"top_what_ifs"`
		FullStats struct {
			PageRank map[string]float64 `json:"pagerank"`
		} `json:"full_stats"`
	}
	if err := json.Unmarshal([]byte(insOut), &insPayload); err != nil {
		t.Fatalf("unmarshal insights: %v", err)
	}
	for _, b := range insPayload.Bottlenecks {
		if b.ID == "x1" {
			t.Fatalf("expected Bottlenecks to exclude non-candidate x1, got %+v", insPayload.Bottlenecks)
		}
	}
	for _, k := range insPayload.Keystones {
		if k.ID == "x1" {
			t.Fatalf("expected Keystones to exclude non-candidate x1, got %+v", insPayload.Keystones)
		}
	}
	for _, w := range insPayload.TopWhatIfs {
		if w.IssueID == "x1" {
			t.Fatalf("expected top_what_ifs to exclude non-candidate x1, got %+v", insPayload.TopWhatIfs)
		}
	}
	if insPayload.FullStats.PageRank["x1"] <= 0 {
		t.Fatalf("expected full_stats.pagerank to preserve 1-hop prerequisite x1 context, got %v", insPayload.FullStats.PageRank)
	}

	// 4. --robot-next --label core has 0 claimable picks (h1 assigned to alice, others blocked), emits diagnostic_top_pick.
	nextOut, nextErr, err := runCommandWithTimeout(t, repo, exe, "--robot-next", "--label", "core")
	if err != nil {
		t.Fatalf("--robot-next --label core failed: %v\nstderr=%s", err, nextErr)
	}
	var nextPayload map[string]any
	if err := json.Unmarshal([]byte(nextOut), &nextPayload); err != nil {
		t.Fatalf("unmarshal robot-next: %v", err)
	}
	if nextPayload["diagnostic_top_pick"] == nil {
		t.Fatalf("expected diagnostic_top_pick when all candidates are non-claimable, got: %s", nextOut)
	}

	// 5. --search --as-of HEAD~1 uses dedicated historical-* index_path (never creating live index-*.bvvi) and caps with --robot-max-results.
	semDir := filepath.Join(repo, ".bv", "semantic")
	searchOut, searchErr, err := runCommandWithTimeout(t, repo, exe, "--search", "Heavy", "--as-of", "HEAD~1", "--robot-search", "--robot-max-results", "1")
	if err != nil {
		t.Fatalf("--search --as-of failed: %v\nstderr=%s", err, searchErr)
	}
	if entries, statErr := os.ReadDir(semDir); statErr == nil {
		for _, ent := range entries {
			if !strings.HasPrefix(ent.Name(), "historical-") {
				t.Fatalf("expected --as-of search never to create live semantic index file, found %q", ent.Name())
			}
		}
	}
	var searchPayload struct {
		IndexPath string `json:"index_path"`
		Limit     int    `json:"limit"`
		Results   []any  `json:"results"`
	}
	if err := json.Unmarshal([]byte(searchOut), &searchPayload); err != nil {
		t.Fatalf("unmarshal search: %v", err)
	}
	if !strings.HasPrefix(filepath.Base(searchPayload.IndexPath), "historical-") {
		t.Fatalf("expected historical-* index_path, got %q", searchPayload.IndexPath)
	}
	if searchPayload.Limit != 1 || len(searchPayload.Results) != 1 {
		t.Fatalf("expected --robot-max-results=1 to cap --robot-search, got limit=%d len=%d", searchPayload.Limit, len(searchPayload.Results))
	}

	// 6. --diff-since HEAD --robot-diff --label core produces symmetric from_data_hash == to_data_hash.
	diffOut, diffErr, err := runCommandWithTimeout(t, repo, exe, "--diff-since", "HEAD", "--robot-diff", "--label", "core")
	if err != nil {
		t.Fatalf("--diff-since HEAD --robot-diff --label core failed: %v\nstderr=%s", err, diffErr)
	}
	var diffPayload map[string]any
	if err := json.Unmarshal([]byte(diffOut), &diffPayload); err != nil {
		t.Fatalf("unmarshal diff: %v", err)
	}
	if diffPayload["from_data_hash"] != diffPayload["to_data_hash"] {
		t.Fatalf("expected symmetric from_data_hash == to_data_hash at HEAD under --label, got from=%v to=%v",
			diffPayload["from_data_hash"], diffPayload["to_data_hash"])
	}

	// 7. --robot-ignore-correlation records ignored status without accuracy penalty and refuses --as-of.
	if _, _, asOfIgnoreErr := runCommandWithTimeout(t, repo, exe, "--robot-ignore-correlation", headSHA+":h1", "--as-of", "HEAD~1"); asOfIgnoreErr == nil {
		t.Fatal("expected --robot-ignore-correlation with --as-of to be rejected")
	}
	igOut, igErr, err := runCommandWithTimeout(t, repo, exe, "--robot-ignore-correlation", headSHA+":h1", "--correlation-reason", "automated formatting")
	if err != nil {
		t.Fatalf("--robot-ignore-correlation failed: %v\nstderr=%s", err, igErr)
	}
	var igPayload map[string]any
	if err := json.Unmarshal([]byte(igOut), &igPayload); err != nil || igPayload["status"] != "ignored" {
		t.Fatalf("expected status=ignored from --robot-ignore-correlation, got: %s", igOut)
	}

	// 8. Agent intent subcommands: version --json, orphans --json, schema bead-history --json.
	verOut, verErr, err := runCommandWithTimeout(t, repo, exe, "version", "--json")
	if err != nil {
		t.Fatalf("bv version --json failed: %v\nstderr=%s", err, verErr)
	}
	var verPayload map[string]any
	if err := json.Unmarshal([]byte(verOut), &verPayload); err != nil || verPayload["tool"] != "bv" {
		t.Fatalf("expected JSON from bv version --json, got: %s", verOut)
	}
	if _, schemaErr, err := runCommandWithTimeout(t, repo, exe, "schema", "bead-history", "--json"); err != nil {
		t.Fatalf("bv schema bead-history --json failed: %v\nstderr=%s", err, schemaErr)
	}

	// 9. TUI --as-of + --search-mode/--search-preset launch wiring (positive + invalid negative control).
	dbgOut, dbgErr, err := runCommandWithTimeout(t, repo, exe, "--as-of", "HEAD", "--search-mode", "hybrid", "--search-preset", "impact-first", "--debug-render", "board")
	if err != nil {
		t.Fatalf("TUI --as-of HEAD --search-mode hybrid --debug-render board failed: %v\nstderr=%s", err, dbgErr)
	}
	if !strings.Contains(dbgOut, "h1") {
		t.Fatalf("expected rendered TUI board output to contain h1, got:\n%s", dbgOut)
	}
	if _, _, badSearchErr := runCommandWithTimeout(t, repo, exe, "--search-mode", "bogus-mode", "--debug-render", "board"); badSearchErr == nil {
		t.Fatal("expected invalid --search-mode on TUI launch to fail closed")
	}
	if _, modErr, badModErr := runCommandWithTimeout(t, repo, exe, "--robot-triage", "--search-mode", "hybrid"); badModErr == nil || !strings.Contains(modErr, "--search-mode requires --search") {
		t.Fatalf("expected --robot-triage --search-mode hybrid to fail with --search-mode requires --search, got err=%v stderr=%s", badModErr, modErr)
	}
}

func TestWave15Round1_AuditRemediations(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "")
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	exe := buildTestBinary(t)

	// [D-2]: XDG_CONFIG_HOME strict isolation (never falls through to $HOME/.config/bv/config.yaml).
	home := t.TempDir()
	xdg := t.TempDir()
	homeCfgDir := filepath.Join(home, ".config", "bv")
	if err := os.MkdirAll(homeCfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeCfgDir, "config.yaml"), []byte("theme: light\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if v, ok := loadThemeFromUserConfig(); ok || v != "" {
		t.Fatalf("expected strict XDG_CONFIG_HOME isolation when %s/bv/config.yaml is absent, got (%q, %v)", xdg, v, ok)
	}
	t.Setenv("XDG_CONFIG_HOME", "")

	// [D-2] + [D-3] + [D-6] + [D-7]: Historical commit clock under SOURCE_DATE_EPOCH,
	// hybrid --search --as-of .WithNow(referenceTime), scoped insights.Stats, and synthesizeTargetHistories block.
	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitAt := func(dir, dateISO string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(sanitizedGitEnvForCLI(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
			"GIT_AUTHOR_DATE="+dateISO, "GIT_COMMITTER_DATE="+dateISO,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGitAt(repo, "2025-01-15T12:00:00Z", "init")
	seedJSONL := strings.Join([]string{
		`{"id":"x1","title":"External prereq","status":"open","priority":1,"issue_type":"task","labels":["ext"],"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-10T00:00:00Z"}`,
		`{"id":"c1","title":"Deferred core auth","status":"open","priority":1,"issue_type":"task","labels":["core"],"defer_until":"2025-02-01T00:00:00Z","dependencies":[{"issue_id":"c1","depends_on_id":"x1","type":"blocks"}],"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-10T00:00:00Z"}`,
		`{"id":"c2","title":"Ready core item","status":"open","priority":2,"issue_type":"task","labels":["core"],"dependencies":[{"issue_id":"c2","depends_on_id":"c1","type":"blocks"}],"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-10T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(seedJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "ext.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(repo, "2025-01-15T12:00:00Z", "add", ".")
	runGitAt(repo, "2025-01-15T12:00:00Z", "commit", "-m", "feat: touch x1 and c1")
	c1SHA := runGitAt(repo, "2025-01-15T12:00:00Z", "rev-parse", "HEAD")

	// [D-2] + [D-3] + [R2-D1]: Without SOURCE_DATE_EPOCH, --as-of c1SHA uses historical commit clock 2025-01-15T12:00:00Z
	// and scores c1 (defer_until 2025-02-01) as deferred (status=0.2, not open=1.0). When SOURCE_DATE_EPOCH is set,
	// SOURCE_DATE_EPOCH takes precedence for reproducibility (TestRobotSearchHistoricalCache) while still honoring .WithNow(referenceTime).
	t.Setenv("SOURCE_DATE_EPOCH", "")
	hsOut, hsErr, err := runCommandWithTimeout(t, repo, exe, "--search", "Deferred core auth", "--search-mode", "hybrid", "--as-of", c1SHA, "--robot-search")
	if err != nil {
		t.Fatalf("hybrid --search --as-of failed: %v\nstderr=%s", err, hsErr)
	}
	var hsPayload struct {
		RankingTime string `json:"ranking_time"`
		Results     []struct {
			IssueID         string             `json:"issue_id"`
			ComponentScores map[string]float64 `json:"component_scores"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(hsOut), &hsPayload); err != nil {
		t.Fatalf("unmarshal hybrid search: %v\n%s", err, hsOut)
	}
	if hsPayload.RankingTime != "2025-01-15T12:00:00Z" {
		t.Fatalf("expected ranking_time=2025-01-15T12:00:00Z from commit clock when SOURCE_DATE_EPOCH is unset, got %q", hsPayload.RankingTime)
	}
	foundDeferred := false
	for _, r := range hsPayload.Results {
		if r.IssueID == "c1" {
			foundDeferred = true
			if r.ComponentScores["status"] != 0.2 {
				t.Fatalf("expected c1 hybrid status score 0.2 (deferred at 2025-01-15), got %v", r.ComponentScores)
			}
		}
	}
	if !foundDeferred {
		t.Fatalf("expected c1 in hybrid search results: %+v", hsPayload.Results)
	}
	t.Setenv("SOURCE_DATE_EPOCH", "1736985600") // 2025-01-16T00:00:00Z overrides commit clock
	hsEpochOut, hsEpochErr, err := runCommandWithTimeout(t, repo, exe, "--search", "Deferred core auth", "--search-mode", "hybrid", "--as-of", c1SHA, "--robot-search")
	t.Setenv("SOURCE_DATE_EPOCH", "")
	if err != nil {
		t.Fatalf("hybrid --search --as-of with SOURCE_DATE_EPOCH failed: %v\nstderr=%s", err, hsEpochErr)
	}
	if err := json.Unmarshal([]byte(hsEpochOut), &hsPayload); err != nil {
		t.Fatalf("unmarshal epoch hybrid search: %v", err)
	}
	if hsPayload.RankingTime != "2025-01-16T00:00:00Z" {
		t.Fatalf("expected SOURCE_DATE_EPOCH override ranking_time=2025-01-16T00:00:00Z, got %q", hsPayload.RankingTime)
	}

	// [D-6]: --robot-insights --label core scopes Stats.{NodeCount,EdgeCount,Density} to match ClusterDensity (2 nodes, 1 edge => 0.5).
	insOut, insErr, err := runCommandWithTimeout(t, repo, exe, "--robot-insights", "--label", "core")
	if err != nil {
		t.Fatalf("--robot-insights --label core failed: %v\nstderr=%s", err, insErr)
	}
	var insStats struct {
		ClusterDensity float64 `json:"ClusterDensity"`
		Stats          struct {
			NodeCount int     `json:"NodeCount"`
			EdgeCount int     `json:"EdgeCount"`
			Density   float64 `json:"Density"`
		} `json:"Stats"`
	}
	if err := json.Unmarshal([]byte(insOut), &insStats); err != nil {
		t.Fatalf("unmarshal insights stats: %v", err)
	}
	if insStats.Stats.NodeCount != 2 || insStats.Stats.EdgeCount != 1 || insStats.Stats.Density != insStats.ClusterDensity {
		t.Fatalf("expected scoped Stats (2 nodes, 1 edge, density=%v), got %+v", insStats.ClusterDensity, insStats.Stats)
	}

	// [D-7]: Out-of-scope x1 must NOT be resurrected via synthesizeTargetHistories or mutate feedback under --label core.
	bhOut, bhErr, err := runCommandWithTimeout(t, repo, exe, "--bead-history", "x1", "--label", "core")
	if err != nil {
		t.Fatalf("--bead-history x1 --label core failed: %v\nstderr=%s", err, bhErr)
	}
	if strings.Contains(bhOut, `"x1"`) {
		t.Fatalf("expected --bead-history x1 --label core not to leak out-of-scope x1:\n%s", bhOut)
	}
	for _, argv := range [][]string{
		{"--robot-causality", "x1", "--label", "core"},
		{"--robot-explain-correlation", c1SHA + ":x1", "--label", "core"},
		{"--robot-confirm-correlation", c1SHA + ":x1", "--label", "core"},
		{"--robot-blocker-chain", "x1", "--label", "core"},
	} {
		if _, _, scopeErr := runCommandWithTimeout(t, repo, exe, argv...); scopeErr == nil {
			t.Fatalf("expected %v to reject out-of-scope x1", argv)
		}
	}
	if _, statErr := os.Stat(filepath.Join(beadsDir, "correlation_feedback.jsonl")); statErr == nil {
		t.Fatal("expected correlation_feedback.jsonl not to be created by rejected out-of-scope feedback command")
	}

	// [D-5]: Child submodule .beads is never crawled when parent repo issue count drops, and BEADS_DB directory is honored.
	subBeads := filepath.Join(repo, "submod", ".beads")
	if err := os.MkdirAll(subBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	var subLines []string
	for i := 0; i < 20; i++ {
		subLines = append(subLines, fmt.Sprintf(`{"id":"sub-%d","title":"Sub %d","status":"open","priority":2,"issue_type":"task"}`, i, i))
	}
	if err := os.WriteFile(filepath.Join(subBeads, "issues.jsonl"), []byte(strings.Join(subLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wizCfg := &export.WizardConfig{RepoName: "submod", LastIssueCount: 20}
	srcResolved, err := resolvePagesSource(wizCfg, filepath.Join(beadsDir, "issues.jsonl"))
	if err != nil {
		t.Fatalf("resolvePagesSource failed: %v", err)
	}
	if filepath.Clean(srcResolved.BeadsDir) != filepath.Clean(beadsDir) {
		t.Fatalf("resolvePagesSource crawled into child submodule %q instead of staying on %q", srcResolved.BeadsDir, beadsDir)
	}
	t.Setenv("BEADS_DB", subBeads)
	dbDirResolved, err := resolvePagesSource(&export.WizardConfig{SourcePath: filepath.Join(beadsDir, "issues.jsonl")}, filepath.Join(beadsDir, "issues.jsonl"))
	t.Setenv("BEADS_DB", "")
	if err != nil {
		t.Fatalf("resolvePagesSource with BEADS_DB dir failed: %v", err)
	}
	if filepath.Clean(dbDirResolved.BeadsDir) != filepath.Clean(subBeads) {
		t.Fatalf("expected BEADS_DB directory %q to win over saved config, got %q", subBeads, dbDirResolved.BeadsDir)
	}

	// [D-8]: Disconnected cycle + self-loop + 35-stage diamond DAG completes in O(V+E) with serial_minutes == critical_path_minutes.
	capDir := t.TempDir()
	capBeads := filepath.Join(capDir, ".beads")
	if err := os.MkdirAll(capBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	var capLines []string
	capLines = append(capLines,
		`{"id":"root-tiny","title":"Tiny root","status":"open","priority":2,"issue_type":"task","estimated_minutes":15}`,
		`{"id":"self-1","title":"Self loop","status":"open","priority":2,"issue_type":"task","estimated_minutes":30,"dependencies":[{"issue_id":"self-1","depends_on_id":"self-1","type":"blocks"}]}`,
		`{"id":"cyc-1","title":"Cycle A","status":"open","priority":1,"issue_type":"task","estimated_minutes":300,"dependencies":[{"issue_id":"cyc-1","depends_on_id":"cyc-2","type":"blocks"}]}`,
		`{"id":"cyc-2","title":"Cycle B","status":"open","priority":1,"issue_type":"task","estimated_minutes":300,"dependencies":[{"issue_id":"cyc-2","depends_on_id":"cyc-1","type":"blocks"}]}`,
		`{"id":"d-0","title":"Diamond 0","status":"open","priority":2,"issue_type":"task","estimated_minutes":5}`,
	)
	for i := 0; i < 35; i++ {
		prev := fmt.Sprintf("d-%d", i)
		a := fmt.Sprintf("da-%d", i)
		b := fmt.Sprintf("db-%d", i)
		next := fmt.Sprintf("d-%d", i+1)
		capLines = append(capLines,
			fmt.Sprintf(`{"id":%q,"title":"DA","status":"open","priority":2,"issue_type":"task","estimated_minutes":5,"dependencies":[{"issue_id":%q,"depends_on_id":%q,"type":"blocks"}]}`, a, a, prev),
			fmt.Sprintf(`{"id":%q,"title":"DB","status":"open","priority":2,"issue_type":"task","estimated_minutes":5,"dependencies":[{"issue_id":%q,"depends_on_id":%q,"type":"blocks"}]}`, b, b, prev),
			fmt.Sprintf(`{"id":%q,"title":"DN","status":"open","priority":2,"issue_type":"task","estimated_minutes":5,"dependencies":[{"issue_id":%q,"depends_on_id":%q,"type":"blocks"},{"issue_id":%q,"depends_on_id":%q,"type":"blocks"}]}`, next, next, a, next, b),
		)
	}
	if err := os.WriteFile(filepath.Join(capBeads, "issues.jsonl"), []byte(strings.Join(capLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	capOut, capErr, err := runCommandWithTimeout(t, capDir, exe, "--robot-capacity")
	if err != nil {
		t.Fatalf("--robot-capacity on diamond+cycle failed: %v\nstderr=%s", err, capErr)
	}
	var capRes struct {
		SerialMinutes       int      `json:"serial_minutes"`
		CriticalPathMinutes int      `json:"critical_path_minutes"`
		CriticalPath        []string `json:"critical_path"`
	}
	if err := json.Unmarshal([]byte(capOut), &capRes); err != nil {
		t.Fatalf("unmarshal capacity: %v", err)
	}
	if capRes.SerialMinutes != capRes.CriticalPathMinutes || capRes.CriticalPathMinutes < 600 {
		t.Fatalf("expected serial_minutes == critical_path_minutes >= 600 (disconnected cycle), got serial=%d cp=%d path=%v",
			capRes.SerialMinutes, capRes.CriticalPathMinutes, capRes.CriticalPath)
	}

	// [D-9]: Shared-.git monorepo workspace --diff-since resolves explicit sub-repo beads_path.
	mono := t.TempDir()
	apiBeads := filepath.Join(mono, "services", "api", ".beads")
	webBeads := filepath.Join(mono, "services", "web", ".beads")
	wsDir := filepath.Join(mono, ".bv")
	for _, d := range []string{apiBeads, webBeads, wsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wsYAML := "repos:\n  - name: api\n    path: .\n    beads_path: services/api/.beads\n    prefix: api-\n  - name: web\n    path: .\n    beads_path: services/web/.beads\n    prefix: web-\n"
	wsFile := filepath.Join(wsDir, "workspace.yaml")
	if err := os.WriteFile(wsFile, []byte(wsYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(apiBeads, "issues.jsonl"), []byte(`{"id":"1","title":"API v1","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webBeads, "issues.jsonl"), []byte(`{"id":"1","title":"Web v1","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(mono, "2025-03-01T00:00:00Z", "init")
	runGitAt(mono, "2025-03-01T00:00:00Z", "add", ".")
	runGitAt(mono, "2025-03-01T00:00:00Z", "commit", "-m", "chore: initial monorepo")
	if err := os.WriteFile(filepath.Join(webBeads, "issues.jsonl"), []byte(
		`{"id":"1","title":"Web v1","status":"open","priority":1,"issue_type":"task"}`+"\n"+
			`{"id":"2","title":"Web v2","status":"open","priority":2,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(mono, "2025-03-02T00:00:00Z", "add", ".")
	runGitAt(mono, "2025-03-02T00:00:00Z", "commit", "-m", "feat(web): add web-2")

	monoDiffOut, monoDiffErr, err := runCommandWithTimeout(t, mono, exe, "--workspace", wsFile, "--diff-since", "HEAD~1", "--robot-diff")
	if err != nil {
		t.Fatalf("monorepo workspace --diff-since failed: %v\nstderr=%s", err, monoDiffErr)
	}
	var monoDiff struct {
		Diff struct {
			NewIssues []struct {
				ID string `json:"id"`
			} `json:"new_issues"`
		} `json:"diff"`
	}
	if err := json.Unmarshal([]byte(monoDiffOut), &monoDiff); err != nil {
		t.Fatalf("unmarshal monorepo diff: %v", err)
	}
	if len(monoDiff.Diff.NewIssues) != 1 || monoDiff.Diff.NewIssues[0].ID != "web-2" {
		t.Fatalf("expected sole new issue web-2 in monorepo workspace diff, got %+v\nraw=%s", monoDiff.Diff.NewIssues, monoDiffOut)
	}

	// [R2-D3]: Deleted/tombstoned historical beads remain inspectable under --workspace --repo api
	// (matching repo) while still rejected under --repo web (non-matching repo) or --label.
	delWS := t.TempDir()
	delApi := filepath.Join(delWS, "api")
	delWeb := filepath.Join(delWS, "web")
	for _, d := range []string{filepath.Join(delApi, ".beads"), filepath.Join(delWeb, ".beads"), filepath.Join(delWS, ".bv")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	delWSFile := filepath.Join(delWS, ".bv", "workspace.yaml")
	if err := os.WriteFile(delWSFile, []byte("repos:\n  - name: api\n    path: api\n    prefix: api-\n  - name: web\n    path: web\n    prefix: web-\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(delApi, "2025-04-01T00:00:00Z", "init")
	if err := os.WriteFile(filepath.Join(delApi, ".beads", "issues.jsonl"), []byte(`{"id":"DEL-1","title":"Deleted API bead","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(delApi, "svc.go"), []byte("package api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(delApi, "2025-04-01T00:00:00Z", "add", ".")
	runGitAt(delApi, "2025-04-01T00:00:00Z", "commit", "-m", "feat: implement DEL-1")
	delCommitSHA := runGitAt(delApi, "2025-04-01T00:00:00Z", "rev-parse", "HEAD")
	// Delete DEL-1 from live issues.jsonl in api, keep LIVE-1 open.
	if err := os.WriteFile(filepath.Join(delApi, ".beads", "issues.jsonl"), []byte(`{"id":"LIVE-1","title":"Live API bead","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(delApi, "2025-04-02T00:00:00Z", "add", ".")
	runGitAt(delApi, "2025-04-02T00:00:00Z", "commit", "-m", "chore: prune DEL-1")

	runGitAt(delWeb, "2025-04-01T00:00:00Z", "init")
	if err := os.WriteFile(filepath.Join(delWeb, ".beads", "issues.jsonl"), []byte(`{"id":"W-1","title":"Web bead","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(delWeb, "2025-04-01T00:00:00Z", "add", ".")
	runGitAt(delWeb, "2025-04-01T00:00:00Z", "commit", "-m", "chore: init web")

	// Positive: --repo api preserves deleted api-DEL-1 across --bead-history, --robot-causality, and --robot-explain-correlation!
	delHistOut, delHistErr, err := runCommandWithTimeout(t, delWS, exe, "--workspace", delWSFile, "--repo", "api", "--bead-history", "api-DEL-1")
	if err != nil || !strings.Contains(delHistOut, `"api-DEL-1"`) {
		t.Fatalf("expected --repo api --bead-history api-DEL-1 to return history, err=%v stderr=%s out=%s", err, delHistErr, delHistOut)
	}
	if _, causErr, err := runCommandWithTimeout(t, delWS, exe, "--workspace", delWSFile, "--repo", "api", "--robot-causality", "api-DEL-1"); err != nil {
		t.Fatalf("expected --repo api --robot-causality api-DEL-1 to succeed, err=%v stderr=%s", err, causErr)
	}
	if _, expErr, err := runCommandWithTimeout(t, delWS, exe, "--workspace", delWSFile, "--repo", "api", "--robot-explain-correlation", delCommitSHA+":api-DEL-1"); err != nil {
		t.Fatalf("expected --repo api --robot-explain-correlation api-DEL-1 to succeed, err=%v stderr=%s", err, expErr)
	}
	// Negative: --repo web rejects api-DEL-1!
	if _, _, wrongRepoErr := runCommandWithTimeout(t, delWS, exe, "--workspace", delWSFile, "--repo", "web", "--robot-causality", "api-DEL-1"); wrongRepoErr == nil {
		t.Fatal("expected --repo web --robot-causality api-DEL-1 to fail closed")
	}
}

func TestWave16_TrackD_CLIRobotScopingWorkspaceAsOfAndHooks(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "")
	exe := buildTestBinary(t)

	runCmdWithEnv := func(dir string, extraEnv []string, args ...string) (string, string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(), "BV_NO_BROWSER=1", "BV_TEST_MODE=1"), extraEnv...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}

	runGitAt := func(dir, isoDate string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Alice",
			"GIT_AUTHOR_EMAIL=alice@example.com",
			"GIT_COMMITTER_NAME=Alice",
			"GIT_COMMITTER_EMAIL=alice@example.com",
			"GIT_AUTHOR_DATE="+isoDate,
			"GIT_COMMITTER_DATE="+isoDate,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	// 1. --robot-insights --label & --export-pages --label do not leak 1-hop unlabeled neighbors,
	//    while preserving full-source Readiness.
	labelRepo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(labelRepo, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	labelJSONL := strings.Join([]string{
		`{"id":"IN-1","title":"Core auth flow","status":"open","priority":1,"issue_type":"task","labels":["core"],"dependencies":[{"issue_id":"IN-1","depends_on_id":"EXT-1","type":"blocks"}]}`,
		`{"id":"EXT-1","title":"External infra gate","status":"open","priority":1,"issue_type":"task","labels":["infra"]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(labelRepo, ".beads", "issues.jsonl"), []byte(labelJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	insOut, insErr, err := runCommandWithTimeout(t, labelRepo, exe, "--robot-insights", "--label", "core")
	if err != nil {
		t.Fatalf("--robot-insights --label core failed: %v\nstderr=%s", err, insErr)
	}
	var insPayload struct {
		Bottlenecks []struct {
			ID string `json:"ID"`
		} `json:"Bottlenecks"`
		TopWhatIfs []struct {
			IssueID string `json:"issue_id"`
		} `json:"top_what_ifs"`
		FullStats struct {
			PageRank map[string]float64 `json:"pagerank"`
		} `json:"full_stats"`
	}
	if err := json.Unmarshal([]byte(insOut), &insPayload); err != nil {
		t.Fatalf("decode insights: %v\n%s", err, insOut)
	}
	for _, b := range insPayload.Bottlenecks {
		if b.ID == "EXT-1" {
			t.Fatalf("expected --robot-insights --label core Bottlenecks to exclude non-candidate EXT-1: %+v", insPayload.Bottlenecks)
		}
	}
	for _, w := range insPayload.TopWhatIfs {
		if w.IssueID == "EXT-1" {
			t.Fatalf("expected --robot-insights --label core top_what_ifs to exclude non-candidate EXT-1: %+v", insPayload.TopWhatIfs)
		}
	}
	if insPayload.FullStats.PageRank["EXT-1"] <= 0 || insPayload.FullStats.PageRank["IN-1"] <= 0 {
		t.Fatalf("expected --robot-insights --label core full_stats.pagerank to retain 1-hop context EXT-1 and IN-1: %+v", insPayload.FullStats.PageRank)
	}
	// Under --recipe, full_stats.pagerank is filtered strictly to recipe candidates (excluding EXT-1).
	recipeFilterFile := filepath.Join(labelRepo, "core-only.yaml")
	if err := os.WriteFile(recipeFilterFile, []byte("name: core-only\nfilters:\n  tags: [core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	insRecOut, insRecErr, err := runCommandWithTimeout(t, labelRepo, exe, "--robot-insights", "--label", "core", "--recipe", recipeFilterFile)
	if err != nil {
		t.Fatalf("--robot-insights --label core --recipe failed: %v\nstderr=%s", err, insRecErr)
	}
	var insRecPayload struct {
		FullStats struct {
			PageRank map[string]float64 `json:"pagerank"`
		} `json:"full_stats"`
	}
	if err := json.Unmarshal([]byte(insRecOut), &insRecPayload); err != nil {
		t.Fatalf("decode recipe insights: %v\n%s", err, insRecOut)
	}
	if _, leaked := insRecPayload.FullStats.PageRank["EXT-1"]; leaked {
		t.Fatalf("expected --robot-insights --label core --recipe to exclude EXT-1 from full_stats.pagerank: %+v", insRecPayload.FullStats.PageRank)
	}

	// Real --export-pages --label core verification: beads.sqlite3 issues table contains ONLY IN-1 (not EXT-1),
	// while readiness/triage preserves cross-label blocker EXT-1 so IN-1 is blocked (not falsely claimable)!
	pagesDir := filepath.Join(labelRepo, "pages-core")
	if _, epErr, err := runCmdWithEnv(labelRepo, nil, "--export-pages", pagesDir, "--label", "core"); err != nil {
		t.Fatalf("--export-pages --label core failed: %v\nstderr=%s", err, epErr)
	}
	pagesDB, err := sql.Open("sqlite", filepath.Join(pagesDir, "beads.sqlite3"))
	if err != nil {
		t.Fatalf("open exported beads.sqlite3: %v", err)
	}
	defer pagesDB.Close()
	rows, err := pagesDB.Query(`SELECT id FROM issues ORDER BY id`)
	if err != nil {
		t.Fatalf("query exported issues: %v", err)
	}
	var exportedIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		exportedIDs = append(exportedIDs, id)
	}
	_ = rows.Close()
	if !reflect.DeepEqual(exportedIDs, []string{"IN-1"}) {
		t.Fatalf("expected --export-pages --label core beads.sqlite3 issues == [IN-1], got %v", exportedIDs)
	}
	triageBundleRaw, err := os.ReadFile(filepath.Join(pagesDir, "data", "triage.json"))
	if err != nil {
		t.Fatal(err)
	}
	var exportedTriage struct {
		QuickRef struct {
			ActionableCount       int `json:"actionable_count"`
			ReadinessBlockedCount int `json:"readiness_blocked_count"`
		} `json:"quick_ref"`
		Recommendations []struct {
			ID string `json:"id"`
		} `json:"recommendations"`
	}
	if err := json.Unmarshal(triageBundleRaw, &exportedTriage); err != nil {
		t.Fatalf("unmarshal exported triage.json: %v", err)
	}
	if exportedTriage.QuickRef.ReadinessBlockedCount != 1 || exportedTriage.QuickRef.ActionableCount != 0 || len(exportedTriage.Recommendations) != 0 {
		t.Fatalf("expected --export-pages --label core to keep IN-1 blocked by cross-label EXT-1 (readiness_blocked_count=1, actionable_count=0, recs=0), got %+v", exportedTriage)
	}

	// Pre-export hook ordering & extensionless --export-graph svg format/path contract:
	if err := os.MkdirAll(filepath.Join(labelRepo, ".bv"), 0o755); err != nil {
		t.Fatal(err)
	}
	inspectHooksDigest := func(dir string) string {
		t.Helper()
		out, herr, err := runCmdWithEnv(dir, nil, "--hooks-info")
		if err != nil {
			t.Fatalf("--hooks-info failed: %v\nstderr=%s\nout=%s", err, herr, out)
		}
		var info struct {
			Digest string `json:"digest"`
		}
		if err := json.Unmarshal([]byte(out), &info); err != nil || info.Digest == "" {
			t.Fatalf("parse --hooks-info digest: err=%v out=%s", err, out)
		}
		return info.Digest
	}
	failMarker := filepath.Join(labelRepo, "pre-hook-ran.txt")
	failHooksYAML := []byte(fmt.Sprintf("hooks:\n  pre-export:\n    - command: \"printf ran > %s; exit 1\"\n      on_error: fail\n", failMarker))
	if err := os.WriteFile(filepath.Join(labelRepo, ".bv", "hooks.yaml"), failHooksYAML, 0o644); err != nil {
		t.Fatal(err)
	}
	failDigest := inspectHooksDigest(labelRepo)
	blockedBriefPath := filepath.Join(labelRepo, "should-not-exist-brief.md")
	if _, preStderr, preErr := runCmdWithEnv(labelRepo, nil, "--priority-brief", blockedBriefPath, "--trust-hooks", failDigest); preErr == nil || !strings.Contains(preStderr, "pre-export hook failed") {
		t.Fatalf("expected failing pre-export hook to execute and abort --priority-brief: err=%v stderr=%s", preErr, preStderr)
	}
	if _, statErr := os.Stat(failMarker); statErr != nil {
		t.Fatalf("expected pre-export hook marker %s to exist, statErr=%v", failMarker, statErr)
	}
	if _, statErr := os.Stat(blockedBriefPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected failing pre-export hook to prevent writing %s, statErr=%v", blockedBriefPath, statErr)
	}
	blockedAgentDir := filepath.Join(labelRepo, "should-not-exist-bundle")
	if _, preStderr, preErr := runCmdWithEnv(labelRepo, nil, "--agent-brief", blockedAgentDir, "--trust-hooks", failDigest); preErr == nil || !strings.Contains(preStderr, "pre-export hook failed") {
		t.Fatalf("expected failing pre-export hook to execute and abort --agent-brief: err=%v stderr=%s", preErr, preStderr)
	}
	if _, statErr := os.Stat(blockedAgentDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected failing pre-export hook to prevent creating %s, statErr=%v", blockedAgentDir, statErr)
	}
	hookLogPath := filepath.Join(labelRepo, "hook-env.txt")
	okHooksYAML := []byte(fmt.Sprintf("hooks:\n  post-export:\n    - command: \"printf '%%s|%%s' \\\"$BV_EXPORT_FORMAT\\\" \\\"$BV_EXPORT_PATH\\\" > %s\"\n      on_error: fail\n", hookLogPath))
	if err := os.WriteFile(filepath.Join(labelRepo, ".bv", "hooks.yaml"), okHooksYAML, 0o644); err != nil {
		t.Fatal(err)
	}
	okDigest := inspectHooksDigest(labelRepo)
	extlessGraphBase := filepath.Join(labelRepo, "extless-graph")
	if _, egHookErr, err := runCmdWithEnv(labelRepo, nil, "--export-graph", extlessGraphBase, "--trust-hooks", okDigest); err != nil {
		t.Fatalf("extensionless --export-graph with post-export hook failed: %v\nstderr=%s", err, egHookErr)
	}
	hookEnvBytes, err := os.ReadFile(hookLogPath)
	if err != nil {
		t.Fatal(err)
	}
	wantHookRecord := "svg|" + extlessGraphBase + ".svg"
	if string(hookEnvBytes) != wantHookRecord {
		t.Fatalf("expected extensionless --export-graph hook env %q, got %q", wantHookRecord, string(hookEnvBytes))
	}
	// Replace hooks.yaml with empty hooks map for subsequent labelRepo runs
	if err := os.WriteFile(filepath.Join(labelRepo, ".bv", "hooks.yaml"), []byte("hooks: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// --export --export-include-actions=false vs =true (positive & negative controls on both JSON & Markdown)
	jsonNoActions := filepath.Join(labelRepo, "no-actions.json")
	if _, expErr, err := runCommandWithTimeout(t, labelRepo, exe, "--export", jsonNoActions, "--export-format", "json", "--export-include-actions=false"); err != nil {
		t.Fatalf("--export json --export-include-actions=false failed: %v\nstderr=%s", err, expErr)
	}
	noActionsBytes, err := os.ReadFile(jsonNoActions)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(noActionsBytes), `"unavailable_reason"`) || strings.Contains(string(noActionsBytes), `"show"`) {
		t.Fatalf("expected --export-include-actions=false to omit actions details in JSON:\n%s", string(noActionsBytes))
	}
	jsonWithActions := filepath.Join(labelRepo, "with-actions.json")
	if _, expErr, err := runCommandWithTimeout(t, labelRepo, exe, "--export", jsonWithActions, "--export-format", "json", "--export-include-actions=true"); err != nil {
		t.Fatalf("--export json --export-include-actions=true failed: %v\nstderr=%s", err, expErr)
	}
	withActionsBytes, err := os.ReadFile(jsonWithActions)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(withActionsBytes), `"unavailable_reason"`) {
		t.Fatalf("expected --export-include-actions=true to populate actions in JSON:\n%s", string(withActionsBytes))
	}

	// Structured --search --json + BV_ROBOT=1 --version + human --robot-help contract:
	srchOut, srchErr, err := runCommandWithTimeout(t, labelRepo, exe, "--search", "auth", "--json", "--label", "core")
	if err != nil {
		t.Fatalf("--search --json failed: %v\nstderr=%s", err, srchErr)
	}
	var srchPayload map[string]any
	if err := json.Unmarshal([]byte(srchOut), &srchPayload); err != nil || srchPayload["query"] != "auth" {
		t.Fatalf("expected JSON search output for --search --json, err=%v payload=%+v\nraw=%s", err, srchPayload, srchOut)
	}

	verCmd := exec.Command(exe, "--version")
	verCmd.Dir = labelRepo
	verCmd.Env = append(os.Environ(), "BV_ROBOT=1", "BV_NO_BROWSER=1", "BV_TEST_MODE=1")
	verOut, err := verCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("BV_ROBOT=1 --version failed: %v\n%s", err, string(verOut))
	}
	var verPayload map[string]any
	if err := json.Unmarshal(verOut, &verPayload); err != nil || verPayload["tool"] != "bv" {
		t.Fatalf("expected structured JSON from BV_ROBOT=1 --version, got err=%v raw=%s", err, string(verOut))
	}
	helpOut, helpErr, err := runCommandWithTimeout(t, labelRepo, exe, "--robot-help")
	if err != nil || strings.HasPrefix(strings.TrimSpace(helpOut), "{") {
		t.Fatalf("expected human text from bare --robot-help, err=%v stderr=%s out=%s", err, helpErr, helpOut)
	}

	// 2. --limit / --robot-max-results across list commands + bv impact --limit + --robot-drift --severity + --baseline-info --json + --save-baseline --as-of guard
	gitRepo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(gitRepo, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitAt(gitRepo, "2025-05-01T00:00:00Z", "init")
	v1Issues := strings.Join([]string{
		`{"id":"B-1","title":"Service alpha","status":"open","priority":1,"issue_type":"task","labels":["api"]}`,
		`{"id":"B-2","title":"Service beta","status":"open","priority":2,"issue_type":"task","labels":["web"]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(gitRepo, ".beads", "issues.jsonl"), []byte(v1Issues), 0o644); err != nil {
		t.Fatal(err)
	}
	sprintsJSONL := strings.Join([]string{
		`{"id":"sp-1","name":"Sprint 1","start_date":"2025-05-01T00:00:00Z","end_date":"2025-05-14T00:00:00Z","bead_ids":["B-1"]}`,
		`{"id":"sp-2","name":"Sprint 2","start_date":"2025-05-15T00:00:00Z","end_date":"2025-05-28T00:00:00Z","bead_ids":["B-2"]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(gitRepo, ".beads", "sprints.jsonl"), []byte(sprintsJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitRepo, "svc.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(gitRepo, "2025-05-01T00:00:00Z", "add", ".")
	runGitAt(gitRepo, "2025-05-01T00:00:00Z", "commit", "-m", "feat: implement B-1 and B-2 in svc.go")
	firstCommit := runGitAt(gitRepo, "2025-05-01T00:00:00Z", "rev-parse", "HEAD")

	// Add 3 unrelated commits so --history-limit 1 would miss firstCommit while --robot-max-results 1 finds it and caps affected_beads to 1!
	for i := 1; i <= 3; i++ {
		if err := os.WriteFile(filepath.Join(gitRepo, fmt.Sprintf("doc%d.md", i)), []byte("# doc\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitAt(gitRepo, fmt.Sprintf("2025-05-0%dT00:00:00Z", i+1), "add", ".")
		runGitAt(gitRepo, fmt.Sprintf("2025-05-0%dT00:00:00Z", i+1), "commit", "-m", fmt.Sprintf("docs: note %d", i))
	}

	// Guard: --save-baseline --as-of must fail closed without writing .bv/baseline.json
	if _, _, sbAsOfErr := runCommandWithTimeout(t, gitRepo, exe, "--save-baseline", "bad", "--as-of", firstCommit); sbAsOfErr == nil {
		t.Fatal("expected --save-baseline --as-of to fail closed")
	}
	// Guard: --robot-confirm-correlation --as-of must fail closed cleanly (no panic, no feedback file)
	if _, corrAsOfStderr, corrAsOfErr := runCommandWithTimeout(t, gitRepo, exe, "--robot-confirm-correlation", firstCommit+":B-1", "--as-of", firstCommit); corrAsOfErr == nil || strings.Contains(corrAsOfStderr, "panic:") {
		t.Fatalf("expected --robot-confirm-correlation --as-of to fail closed without panic: err=%v stderr=%s", corrAsOfErr, corrAsOfStderr)
	}
	// BV_OUTPUT_FORMAT="" (empty string) must NOT trigger structured JSON mode, whereas BV_OUTPUT_FORMAT=json MUST!
	emptyFmtOut, emptyFmtErr, emptyExitErr := runCmdWithEnv(gitRepo, []string{"BV_OUTPUT_FORMAT="}, "--check-drift")
	if emptyExitErr == nil || strings.HasPrefix(strings.TrimSpace(emptyFmtOut), "{") || !strings.Contains(emptyFmtErr, "No baseline found") {
		t.Fatalf("expected BV_OUTPUT_FORMAT='' --check-drift without baseline to emit human stderr error (not JSON), out=%q stderr=%q err=%v", emptyFmtOut, emptyFmtErr, emptyExitErr)
	}
	jsonFmtOut, jsonFmtErr, err := runCmdWithEnv(gitRepo, []string{"BV_OUTPUT_FORMAT=json"}, "--baseline-info")
	if err != nil || !strings.HasPrefix(strings.TrimSpace(jsonFmtOut), "{") {
		t.Fatalf("expected BV_OUTPUT_FORMAT=json --baseline-info to emit JSON, err=%v stderr=%s out=%s", err, jsonFmtErr, jsonFmtOut)
	}
	// --baseline-info --json before saving -> exists: false
	biBeforeOut, biBeforeErr, err := runCommandWithTimeout(t, gitRepo, exe, "--baseline-info", "--json")
	if err != nil {
		t.Fatalf("--baseline-info --json before save failed: %v\nstderr=%s", err, biBeforeErr)
	}
	if !strings.Contains(biBeforeOut, `"exists": false`) && !strings.Contains(biBeforeOut, `"exists":false`) {
		t.Fatalf("expected exists=false before baseline save, got:\n%s", biBeforeOut)
	}
	cpuProfPath := filepath.Join(gitRepo, "save-baseline.pprof")
	if _, sbErr, err := runCommandWithTimeout(t, gitRepo, exe, "--save-baseline", "initial", "--cpu-profile", cpuProfPath); err != nil {
		t.Fatalf("--save-baseline --cpu-profile failed: %v\nstderr=%s", err, sbErr)
	}
	if profInfo, statErr := os.Stat(cpuProfPath); statErr != nil || profInfo.Size() == 0 {
		t.Fatalf("expected non-empty pprof file flushed on --save-baseline exit: info=%+v err=%v", profInfo, statErr)
	}
	// Verify newly fixed exitCLI paths (--priority-brief and --emit-script) also flush non-empty --cpu-profile files!
	briefProfPath := filepath.Join(gitRepo, "priority-brief.pprof")
	briefOutFile := filepath.Join(gitRepo, "brief-prof.md")
	if _, bpErr, err := runCommandWithTimeout(t, gitRepo, exe, "--priority-brief", briefOutFile, "--cpu-profile", briefProfPath); err != nil {
		t.Fatalf("--priority-brief --cpu-profile failed: %v\nstderr=%s", err, bpErr)
	}
	if profInfo, statErr := os.Stat(briefProfPath); statErr != nil || profInfo.Size() == 0 {
		t.Fatalf("expected non-empty pprof file flushed on --priority-brief exit: info=%+v err=%v", profInfo, statErr)
	}
	emitProfPath := filepath.Join(gitRepo, "emit-script.pprof")
	if _, esErr, err := runCommandWithTimeout(t, gitRepo, exe, "--emit-script", "--cpu-profile", emitProfPath); err != nil {
		t.Fatalf("--emit-script --cpu-profile failed: %v\nstderr=%s", err, esErr)
	}
	if profInfo, statErr := os.Stat(emitProfPath); statErr != nil || profInfo.Size() == 0 {
		t.Fatalf("expected non-empty pprof file flushed on --emit-script exit: info=%+v err=%v", profInfo, statErr)
	}
	biAfterOut, biAfterErr, err := runCommandWithTimeout(t, gitRepo, exe, "--baseline-info", "--json")
	if err != nil || (!strings.Contains(biAfterOut, `"exists": true`) && !strings.Contains(biAfterOut, `"exists":true`)) {
		t.Fatalf("expected exists=true from --baseline-info --json after save, err=%v stderr=%s out=%s", err, biAfterErr, biAfterOut)
	}
	// Baseline.Scope mismatch skip: unscoped baseline checked under --label api records baseline_scope_mismatch
	mismatchDriftOut, mismatchDriftErr, err := runCommandWithTimeout(t, gitRepo, exe, "--check-drift", "--robot-drift", "--label", "api")
	if err != nil {
		t.Fatalf("--check-drift --robot-drift --label api failed: %v\nstderr=%s\nout=%s", err, mismatchDriftErr, mismatchDriftOut)
	}
	if !strings.Contains(mismatchDriftOut, `"baseline_scope_mismatch"`) || strings.Contains(mismatchDriftOut, `"node_count_change"`) {
		t.Fatalf("expected baseline_scope_mismatch skip without false node_count_change on scoped drift vs unscoped baseline:\n%s", mismatchDriftOut)
	}
	// Saving baseline WITH --label api records Scope and matches cleanly under --label api!
	if _, sbScopedErr, err := runCommandWithTimeout(t, gitRepo, exe, "--save-baseline", "api-scoped", "--label", "api"); err != nil {
		t.Fatalf("scoped --save-baseline --label api failed: %v\nstderr=%s", err, sbScopedErr)
	}
	matchDriftOut, matchDriftErr, err := runCommandWithTimeout(t, gitRepo, exe, "--check-drift", "--robot-drift", "--label", "api")
	if err != nil || strings.Contains(matchDriftOut, `"baseline_scope_mismatch"`) {
		t.Fatalf("expected matching --label api baseline not to report baseline_scope_mismatch, err=%v stderr=%s out=%s", err, matchDriftErr, matchDriftOut)
	}
	// --export-graph html --as-of <firstCommit> honors historical ExportedAt & GitHash in auto-generated filename,
	// while explicit SOURCE_DATE_EPOCH=315532800 overrides the date stamp to 1980_01_01!
	if _, egErr, err := runCommandWithTimeout(t, gitRepo, exe, "--export-graph", "html", "--as-of", firstCommit); err != nil {
		t.Fatalf("--export-graph html --as-of failed: %v\nstderr=%s", err, egErr)
	}
	shortFirst := firstCommit
	if len(shortFirst) > 8 {
		shortFirst = shortFirst[:8]
	}
	matches, _ := filepath.Glob(filepath.Join(gitRepo, "*2025_05_01*"+shortFirst+"*.html"))
	if len(matches) == 0 {
		t.Fatalf("expected --export-graph html --as-of filename to embed 2025_05_01 and %s", shortFirst)
	}
	if _, egEpochErr, err := runCmdWithEnv(gitRepo, []string{"SOURCE_DATE_EPOCH=315532800"}, "--export-graph", "html", "--as-of", firstCommit); err != nil {
		t.Fatalf("SOURCE_DATE_EPOCH=315532800 --export-graph html --as-of failed: %v\nstderr=%s", err, egEpochErr)
	}
	epochMatches, _ := filepath.Glob(filepath.Join(gitRepo, "*1980_01_01*"+shortFirst+"*.html"))
	if len(epochMatches) == 0 {
		t.Fatalf("expected SOURCE_DATE_EPOCH=315532800 --export-graph html --as-of filename to embed 1980_01_01 and %s", shortFirst)
	}

	// [D-4] --as-of must NOT apply live working-tree .beads/correlation_feedback.json rejections!
	if _, rejErr, err := runCommandWithTimeout(t, gitRepo, exe, "--robot-reject-correlation", firstCommit+":B-1"); err != nil {
		t.Fatalf("--robot-reject-correlation failed: %v\nstderr=%s", err, rejErr)
	}
	liveStatsOut, _, err := runCommandWithTimeout(t, gitRepo, exe, "--robot-correlation-stats")
	if err != nil || (!strings.Contains(liveStatsOut, `"total_feedback": 1`) && !strings.Contains(liveStatsOut, `"total_feedback":1`)) {
		t.Fatalf("expected live --robot-correlation-stats to reflect 1 feedback entry, err=%v out=%s", err, liveStatsOut)
	}
	asOfStatsOut, asOfStatsErr, err := runCommandWithTimeout(t, gitRepo, exe, "--robot-correlation-stats", "--as-of", firstCommit)
	if err != nil || (!strings.Contains(asOfStatsOut, `"total_feedback": 0`) && !strings.Contains(asOfStatsOut, `"total_feedback":0`)) {
		t.Fatalf("expected --robot-correlation-stats --as-of to ignore live correlation_feedback.json (total_feedback=0), err=%v stderr=%s out=%s", err, asOfStatsErr, asOfStatsOut)
	}
	asOfBeadHistOut, asOfBeadHistErr, err := runCommandWithTimeout(t, gitRepo, exe, "--bead-history", "B-1", "--as-of", firstCommit)
	if err != nil || !strings.Contains(asOfBeadHistOut, firstCommit) {
		t.Fatalf("expected --bead-history B-1 --as-of to retain %s despite live rejection, err=%v stderr=%s out=%s", firstCommit, err, asOfBeadHistErr, asOfBeadHistOut)
	}

	// [A-1] Scoped baseline mismatch must NOT emit false CRITICAL new_cycle alerts (exit 1) when baseline was saved under a different --label scope!
	cycRepo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cycRepo, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	cycJSONL := strings.Join([]string{
		`{"id":"API-1","title":"API clean","status":"open","priority":1,"issue_type":"task","labels":["api"]}`,
		`{"id":"WEB-1","title":"Web cyc A","status":"open","priority":1,"issue_type":"task","labels":["web"],"dependencies":[{"issue_id":"WEB-1","depends_on_id":"WEB-2","type":"blocks"}]}`,
		`{"id":"WEB-2","title":"Web cyc B","status":"open","priority":1,"issue_type":"task","labels":["web"],"dependencies":[{"issue_id":"WEB-2","depends_on_id":"WEB-1","type":"blocks"}]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(cycRepo, ".beads", "issues.jsonl"), []byte(cycJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	// Save baseline under --label api (0 cycles in baseline), then check drift under --label web (mismatched scope!):
	// must skip baseline checkCycles (no false CRITICAL new_cycle exit=1!), emitting only baseline_scope_mismatch.
	if _, _, err := runCommandWithTimeout(t, cycRepo, exe, "--save-baseline", "api-only", "--label", "api"); err != nil {
		t.Fatal(err)
	}
	cycMismatchOut, cycMismatchErr, err := runCommandWithTimeout(t, cycRepo, exe, "--check-drift", "--robot-drift", "--label", "web")
	if err != nil || strings.Contains(cycMismatchOut, `"new_cycle"`) || !strings.Contains(cycMismatchOut, `"baseline_scope_mismatch"`) {
		t.Fatalf("expected mismatched-scope --check-drift --label web not to emit false CRITICAL new_cycle (exit 1): err=%v stderr=%s out=%s", err, cycMismatchErr, cycMismatchOut)
	}
	// --robot-burndown sp-2 locates sp-2 cleanly, and rejects inapplicable --robot-max-results
	if _, bdErr, err := runCommandWithTimeout(t, gitRepo, exe, "--robot-burndown", "sp-2"); err != nil {
		t.Fatalf("expected --robot-burndown sp-2 to locate sp-2: err=%v stderr=%s", err, bdErr)
	}
	if _, _, badModErr := runCommandWithTimeout(t, gitRepo, exe, "--robot-burndown", "sp-2", "--robot-max-results", "1"); badModErr == nil {
		t.Fatal("expected --robot-burndown --robot-max-results to be rejected by modifierRules")
	}
	// bv capacity --limit 1 --json & --robot-label-flow --robot-max-results 1
	if capOut, capErr, err := runCommandWithTimeout(t, gitRepo, exe, "capacity", "--limit", "1", "--json"); err != nil || !strings.Contains(capOut, `"actionable"`) {
		t.Fatalf("bv capacity --limit 1 --json failed: err=%v stderr=%s out=%s", err, capErr, capOut)
	}
	if lfOut, lfErr, err := runCommandWithTimeout(t, gitRepo, exe, "--robot-label-flow", "--robot-max-results", "1"); err != nil || !strings.Contains(lfOut, `"flow"`) {
		t.Fatalf("--robot-label-flow --robot-max-results 1 failed: err=%v stderr=%s out=%s", err, lfErr, lfOut)
	}

	// List --limit aliases: recipes, sprints, labels, hotspots, impact
	recOut, recErr, err := runCommandWithTimeout(t, gitRepo, exe, "recipes", "--limit", "2", "--json")
	if err != nil {
		t.Fatalf("bv recipes --limit 2 failed: %v\nstderr=%s", err, recErr)
	}
	var recResp struct {
		Recipes []any `json:"recipes"`
	}
	if err := json.Unmarshal([]byte(recOut), &recResp); err != nil || len(recResp.Recipes) != 2 {
		t.Fatalf("expected 2 recipes from --limit 2, got len=%d err=%v raw=%s", len(recResp.Recipes), err, recOut)
	}

	spOut, spErr, err := runCommandWithTimeout(t, gitRepo, exe, "sprints", "--limit", "1", "--json")
	if err != nil {
		t.Fatalf("bv sprints --limit 1 failed: %v\nstderr=%s", err, spErr)
	}
	var spResp struct {
		Sprints []any `json:"sprints"`
	}
	if err := json.Unmarshal([]byte(spOut), &spResp); err != nil || len(spResp.Sprints) != 1 {
		t.Fatalf("expected 1 sprint from --limit 1, got len=%d err=%v raw=%s", len(spResp.Sprints), err, spOut)
	}

	lblOut, lblErr, err := runCommandWithTimeout(t, gitRepo, exe, "labels", "--limit", "1", "--json")
	if err != nil {
		t.Fatalf("bv labels --limit 1 failed: %v\nstderr=%s", err, lblErr)
	}
	var lblResp struct {
		Results struct {
			Labels          []any    `json:"labels"`
			AttentionNeeded []string `json:"attention_needed"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(lblOut), &lblResp); err != nil || len(lblResp.Results.Labels) != 1 || len(lblResp.Results.AttentionNeeded) > 1 {
		t.Fatalf("expected 1 label and <=1 attention_needed from bv labels --limit 1, got labels=%d attention=%d err=%v raw=%s", len(lblResp.Results.Labels), len(lblResp.Results.AttentionNeeded), err, lblOut)
	}

	impOut, impErr, err := runCommandWithTimeout(t, gitRepo, exe, "impact", "svc.go", "--limit", "1", "--json")
	if err != nil {
		t.Fatalf("bv impact svc.go --limit 1 failed: %v\nstderr=%s", err, impErr)
	}
	var impResp struct {
		AffectedBeads []any `json:"affected_beads"`
	}
	if err := json.Unmarshal([]byte(impOut), &impResp); err != nil || len(impResp.AffectedBeads) != 1 {
		t.Fatalf("expected 1 affected bead from bv impact svc.go --limit 1 (not history truncation to 0!), got len=%d err=%v raw=%s", len(impResp.AffectedBeads), err, impOut)
	}

	// 3. --as-of correlation when working-tree .beads/ is absent (renamed away in a later commit)
	oldBeadsBackup := filepath.Join(gitRepo, "archived_beads")
	if err := os.Rename(filepath.Join(gitRepo, ".beads"), oldBeadsBackup); err != nil {
		t.Fatal(err)
	}
	runGitAt(gitRepo, "2025-05-06T00:00:00Z", "add", "-A")
	runGitAt(gitRepo, "2025-05-06T00:00:00Z", "commit", "-m", "chore: archive beads dir")

	if _, causErr, err := runCommandWithTimeout(t, gitRepo, exe, "--robot-causality", "B-1", "--as-of", firstCommit); err != nil {
		t.Fatalf("expected --robot-causality --as-of to succeed without live .beads/, err=%v stderr=%s", err, causErr)
	}
	if _, expErr, err := runCommandWithTimeout(t, gitRepo, exe, "--robot-explain-correlation", firstCommit+":B-1", "--as-of", firstCommit); err != nil {
		t.Fatalf("expected --robot-explain-correlation --as-of to succeed without live .beads/, err=%v stderr=%s", err, expErr)
	}

	// 4. --workspace + --as-of (auto-discovery, discovery.enabled, cross-repo readiness under --repo, & multi-repo correlation)
	wsRoot := t.TempDir()
	wsApi := filepath.Join(wsRoot, "api")
	wsWeb := filepath.Join(wsRoot, "web")
	for _, d := range []string{filepath.Join(wsApi, ".beads"), filepath.Join(wsWeb, ".beads"), filepath.Join(wsRoot, ".bv")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wsCfgPath := filepath.Join(wsRoot, ".bv", "workspace.yaml")
	if err := os.WriteFile(wsCfgPath, []byte("discovery:\n  enabled: true\n  patterns: [\"*\"]\n  max_depth: 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(wsApi, "2025-06-01T00:00:00Z", "init")
	// At v1, api-1 is ready, while api-blocked depends on cross-repo open web-1!
	apiV1JSONL := strings.Join([]string{
		`{"id":"1","title":"API v1","status":"open","priority":1,"issue_type":"task"}`,
		`{"id":"blocked","title":"API blocked by web-1","status":"open","priority":0,"issue_type":"task","dependencies":[{"issue_id":"blocked","depends_on_id":"web-1","type":"blocks"}]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(wsApi, ".beads", "issues.jsonl"), []byte(apiV1JSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsApi, "handler.go"), []byte("package api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(wsApi, "2025-06-01T00:00:00Z", "add", ".")
	runGitAt(wsApi, "2025-06-01T00:00:00Z", "commit", "-m", "feat: init api 1")
	apiV1SHA := runGitAt(wsApi, "2025-06-01T00:00:00Z", "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(wsApi, ".beads", "issues.jsonl"), []byte(`{"id":"1","title":"API v1","status":"closed","priority":1,"issue_type":"task"}`+"\n"+`{"id":"2","title":"API v2","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(wsApi, "2025-06-02T00:00:00Z", "add", ".")
	runGitAt(wsApi, "2025-06-02T00:00:00Z", "commit", "-m", "api v2")

	runGitAt(wsWeb, "2025-06-01T00:00:00Z", "init")
	if err := os.WriteFile(filepath.Join(wsWeb, ".beads", "issues.jsonl"), []byte(`{"id":"1","title":"Web v1","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsWeb, "app.js"), []byte("console.log('web');\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(wsWeb, "2025-06-01T00:00:00Z", "add", ".")
	runGitAt(wsWeb, "2025-06-01T00:00:00Z", "commit", "-m", "feat: init web 1")
	if err := os.WriteFile(filepath.Join(wsWeb, ".beads", "issues.jsonl"), []byte(`{"id":"1","title":"Web v1","status":"open","priority":1,"issue_type":"task"}`+"\n"+`{"id":"2","title":"Web v2","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(wsWeb, "2025-06-02T00:00:00Z", "add", ".")
	runGitAt(wsWeb, "2025-06-02T00:00:00Z", "commit", "-m", "web v2")

	// Auto-discovered .bv/workspace.yaml (without --workspace!) + discovery.enabled: true + --as-of HEAD~1 in wsRoot!
	wsAsOfOut, wsAsOfErr, err := runCommandWithTimeout(t, wsRoot, exe, "--as-of", "HEAD~1", "--robot-triage")
	if err != nil {
		t.Fatalf("auto-discovered workspace --as-of HEAD~1 failed: %v\nstderr=%s", err, wsAsOfErr)
	}
	if !strings.Contains(wsAsOfOut, `"api-1"`) || !strings.Contains(wsAsOfOut, `"web-1"`) || strings.Contains(wsAsOfOut, `"api-2"`) || strings.Contains(wsAsOfOut, `"web-2"`) {
		t.Fatalf("expected workspace --as-of HEAD~1 to contain api-1 & web-1 and exclude api-2/web-2:\n%s", wsAsOfOut)
	}
	// Cross-repo readiness under --workspace --as-of HEAD~1 --repo api:
	// api-blocked depends on open web-1, so actionable --robot-triage --repo api MUST recommend api-1 and NOT api-blocked!
	wsScopedAsOfOut, wsScopedAsOfErr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsCfgPath, "--as-of", "HEAD~1", "--repo", "api", "--robot-triage")
	if err != nil {
		t.Fatalf("--workspace --as-of HEAD~1 --repo api --robot-triage failed: %v\nstderr=%s", err, wsScopedAsOfErr)
	}
	if !strings.Contains(wsScopedAsOfOut, `"api-1"`) || strings.Contains(wsScopedAsOfOut, `"api-blocked"`) || strings.Contains(wsScopedAsOfOut, `"web-1"`) {
		t.Fatalf("expected --workspace --as-of HEAD~1 --repo api to recommend api-1 while keeping api-blocked blocked by cross-repo web-1:\n%s", wsScopedAsOfOut)
	}
	// Multi-repo --workspace --as-of HEAD~1 correlation commands (--robot-history, --bead-history, --robot-commit, --robot-orphans):
	wsHistOut, wsHistErr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsCfgPath, "--as-of", "HEAD~1", "--robot-history")
	if err != nil || !strings.Contains(wsHistOut, `"api-1"`) || !strings.Contains(wsHistOut, `"web-1"`) || strings.Contains(wsHistOut, `"api-2"`) {
		t.Fatalf("expected --workspace --as-of HEAD~1 --robot-history to succeed across both repos with v1 histories, err=%v stderr=%s out=%s", err, wsHistErr, wsHistOut)
	}
	if _, wsCommitErr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsCfgPath, "--as-of", "HEAD~1", "--robot-commit", apiV1SHA); err != nil {
		t.Fatalf("expected --workspace --as-of HEAD~1 --robot-commit <apiV1SHA> to succeed, err=%v stderr=%s", err, wsCommitErr)
	}
	if _, wsOrphErr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsCfgPath, "--as-of", "HEAD~1", "--robot-orphans"); err != nil {
		t.Fatalf("expected --workspace --as-of HEAD~1 --robot-orphans to succeed, err=%v stderr=%s", err, wsOrphErr)
	}

	// --workspace --diff-since <apiV1SHA> --repo api succeeds (whereas without --repo api it fails on web)!
	wsRepoDiffOut, wsRepoDiffErr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsCfgPath, "--diff-since", apiV1SHA, "--repo", "api", "--robot-diff")
	if err != nil || !strings.Contains(wsRepoDiffOut, `"api-2"`) {
		t.Fatalf("expected --workspace --diff-since <apiSHA> --repo api to succeed with api-2, err=%v stderr=%s out=%s", err, wsRepoDiffErr, wsRepoDiffOut)
	}
	if _, _, unscopedErr := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsCfgPath, "--diff-since", apiV1SHA, "--robot-diff"); unscopedErr == nil {
		t.Fatal("expected unscoped --workspace --diff-since <api-only-SHA> to fail resolving SHA in web repo")
	}
}

func TestWave18_TrackD_RobotCassExclusivityDBIsolationGraphRootWorkspaceFeedbackBurndownAndExportGraph(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "")
	exe := buildTestBinary(t)

	// 1. --robot-cass & `bv cass <id> --json` intent alias with mock cass binary + missing-bead negative control.
	cassProj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cassProj, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	cassJSONL := strings.Join([]string{
		`{"id":"bv-42","title":"OAuth token refresh deadlock","status":"open","priority":1,"issue_type":"bug","labels":["auth"],"created_at":"2026-01-10T00:00:00Z","updated_at":"2026-01-10T00:00:00Z"}`,
		`{"id":"bv-99","title":"UI polish","status":"open","priority":2,"issue_type":"task","labels":["ui"],"created_at":"2026-01-10T00:00:00Z","updated_at":"2026-01-10T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(cassProj, ".beads", "issues.jsonl"), []byte(cassJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeBinDir := t.TempDir()
	fakeCassPath := filepath.Join(fakeBinDir, "cass")
	fakeSessionPath := filepath.Join(cassProj, "sessions", "session with spaces.jsonl")
	fakeCassScript := fmt.Sprintf(`#!/usr/bin/env bash
if [ "$1" = "health" ]; then
  exit 0
fi
	if [ "$1" = "search" ]; then
  cat <<'JSON'
{"hits":[{"source_path":%q,"line_number":17,"agent":"claude","title":"Debugging bv-42 OAuth refresh","score":9.5,"content":"Fixed bv-42 deadlock in refresh handler","created_at":1768046400000,"match_type":"exact","workspace":%q}],"total_matches":1,"hits_clamped":false,"budget":{"timed_out":false}}
JSON
  exit 0
fi
exit 1
`, fakeSessionPath, cassProj)
	if err := os.WriteFile(fakeCassPath, []byte(fakeCassScript), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+origPath)
	cassOut, cassStderr, err := runCommandWithTimeout(t, cassProj, exe, "cass", "bv-42", "--json")
	if err != nil {
		t.Fatalf("bv cass bv-42 --json failed: %v\nstderr=%s", err, cassStderr)
	}
	var cassPayload struct {
		BeadID     string `json:"bead_id"`
		CassStatus string `json:"cass_status"`
		Available  bool   `json:"available"`
		Strategy   string `json:"strategy"`
		TotalFound int    `json:"total_found"`
		Sessions   []struct {
			SourcePath    string  `json:"source_path"`
			LineNumber    int     `json:"line_number"`
			Agent         string  `json:"agent"`
			FinalScore    float64 `json:"final_score"`
			ViewCommand   string  `json:"view_command"`
			ExpandCommand string  `json:"expand_command"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(cassOut), &cassPayload); err != nil {
		t.Fatalf("unmarshal --robot-cass: %v\nout=%s", err, cassOut)
	}
	if cassPayload.BeadID != "bv-42" || cassPayload.CassStatus != "healthy" || !cassPayload.Available || cassPayload.Strategy != "id_mention" || len(cassPayload.Sessions) != 1 {
		t.Fatalf("unexpected --robot-cass payload: %+v\nraw=%s", cassPayload, cassOut)
	}
	if !strings.Contains(cassPayload.Sessions[0].ViewCommand, `'`) || !strings.Contains(cassPayload.Sessions[0].ExpandCommand, "-n 17 -C 3 --json") {
		t.Fatalf("expected shell-quoted view/expand commands, got view=%q expand=%q", cassPayload.Sessions[0].ViewCommand, cassPayload.Sessions[0].ExpandCommand)
	}
	// Planted negative: out-of-scope --label ui must reject bv-42, and missing cass on PATH reports not_installed cleanly.
	if _, scopedCassErr, err := runCommandWithTimeout(t, cassProj, exe, "--robot-cass", "bv-42", "--label", "ui"); err == nil || !strings.Contains(scopedCassErr, "Bead not found: bv-42") {
		t.Fatalf("expected --robot-cass bv-42 --label ui to fail with Bead not found, err=%v stderr=%s", err, scopedCassErr)
	}
	t.Setenv("PATH", t.TempDir())
	noCassOut, noCassStderr, err := runCommandWithTimeout(t, cassProj, exe, "--robot-cass", "bv-42")
	t.Setenv("PATH", origPath)
	if err != nil {
		t.Fatalf("--robot-cass without cass installed failed: %v\nstderr=%s", err, noCassStderr)
	}
	if !strings.Contains(noCassOut, `"cass_status":"not_installed"`) || !strings.Contains(noCassOut, `"available":false`) {
		t.Fatalf("expected not_installed status when cass absent:\n%s", noCassOut)
	}

	// 2. Primary command exclusivity across non-robot flags (no silent --robot-triage hijack!).
	for _, collisionArgs := range [][]string{
		{"--search", "oauth", "--robot-triage"},
		{"--check-drift", "--robot-triage"},
		{"--diff-since", "HEAD~1", "--robot-triage"},
		{"--save-baseline", "snap", "--robot-triage"},
		{"--hooks-info", "--robot-triage"},
		{"--feedback-show", "--robot-triage"},
		{"--export-pages", filepath.Join(t.TempDir(), "out"), "--robot-triage"},
	} {
		if _, colStderr, colErr := runCommandWithTimeout(t, cassProj, exe, collisionArgs...); colErr == nil || !strings.Contains(colStderr, "multiple primary robot commands specified") {
			t.Fatalf("expected %v to fail primary exclusivity check, err=%v stderr=%s", collisionArgs, colErr, colStderr)
		}
	}
	// Companion pair --search + --robot-search MUST still succeed!
	if _, searchErr, err := runCommandWithTimeout(t, cassProj, exe, "--search", "OAuth", "--robot-search"); err != nil {
		t.Fatalf("expected companion --search --robot-search to succeed, err=%v stderr=%s", err, searchErr)
	}

	// 3. Explicit --db / BEADS_DIR must NEVER fall back to ancestor .bv/workspace.yaml on missing path!
	wsParent := t.TempDir()
	wsMember := filepath.Join(wsParent, "member")
	wsSubdir := filepath.Join(wsParent, "nested", "empty")
	if err := os.MkdirAll(filepath.Join(wsParent, ".bv"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wsMember, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wsSubdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsMember, ".beads", "issues.jsonl"), []byte(cassJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	wsCfg := "name: testws\nrepos:\n  - name: api\n    path: member\n    prefix: api-\n"
	wsCfgFile := filepath.Join(wsParent, ".bv", "workspace.yaml")
	if err := os.WriteFile(wsCfgFile, []byte(wsCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, stderr, dbErr := runCommandWithTimeout(t, wsSubdir, exe, "--db", filepath.Join(wsSubdir, "missing.jsonl"), "--robot-next"); dbErr == nil {
		t.Fatalf("SECURITY/ISOLATION BUG: --db missing.jsonl fell back to ancestor workspace instead of failing!\nstdout=%s\nstderr=%s", out, stderr)
	}

	// 4. Workspace --feedback-accept / --feedback-show / --feedback-reset + loadRobotFeedbackForContext!
	if _, fbErr, err := runCommandWithTimeout(t, wsParent, exe, "--workspace", wsCfgFile, "--feedback-accept", "api-bv-42"); err != nil {
		t.Fatalf("workspace --feedback-accept failed: %v\nstderr=%s", err, fbErr)
	}
	wsFbShowOut, wsFbShowErr, err := runCommandWithTimeout(t, wsParent, exe, "--workspace", wsCfgFile, "--feedback-show")
	if err != nil || !strings.Contains(wsFbShowOut, `"accepted_count": 1`) {
		t.Fatalf("workspace --feedback-show failed to report accepted_count=1: err=%v stderr=%s out=%s", err, wsFbShowErr, wsFbShowOut)
	}
	wsFbDiskBytes, err := os.ReadFile(filepath.Join(wsParent, ".bv", "feedback.json"))
	if err != nil || !strings.Contains(string(wsFbDiskBytes), `"api-bv-42"`) {
		t.Fatalf("expected .bv/feedback.json on disk to record api-bv-42, err=%v raw=%s", err, string(wsFbDiskBytes))
	}
	wsTriageFbOut, wsTriageFbErr, err := runCommandWithTimeout(t, wsParent, exe, "--workspace", wsCfgFile, "--robot-triage")
	if err != nil || !strings.Contains(wsTriageFbOut, `"feedback":`) {
		t.Fatalf("expected workspace --robot-triage to surface persisted .bv/feedback.json, err=%v stderr=%s out=%s", err, wsTriageFbErr, wsTriageFbOut)
	}
	if _, fbResetErr, err := runCommandWithTimeout(t, wsParent, exe, "--workspace", wsCfgFile, "--feedback-reset"); err != nil {
		t.Fatalf("workspace --feedback-reset failed: %v\nstderr=%s", err, fbResetErr)
	}
	wsFbResetOut, _, err := runCommandWithTimeout(t, wsParent, exe, "--workspace", wsCfgFile, "--feedback-show")
	if err != nil || !strings.Contains(wsFbResetOut, `"accepted_count": 0`) {
		t.Fatalf("expected workspace --feedback-show after reset to report accepted_count=0: err=%v out=%s", err, wsFbResetOut)
	}

	// 5. --graph-root envelope (scope.graph_root, distinct scope_hash & data_hash, non-blocking edge exclusion, and missing-ID error).
	rootProj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootProj, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	rootJSONL := strings.Join([]string{
		`{"id":"epic-A","title":"Epic A","status":"open","priority":1,"issue_type":"epic","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
		`{"id":"child-A","title":"Child A","status":"open","priority":1,"issue_type":"task","dependencies":[{"issue_id":"child-A","depends_on_id":"epic-A","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
		`{"id":"related-X","title":"Related associative task","status":"open","priority":0,"issue_type":"bug","dependencies":[{"issue_id":"related-X","depends_on_id":"epic-A","type":"related"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
		`{"id":"epic-B","title":"Epic B","status":"open","priority":2,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(rootProj, ".beads", "issues.jsonl"), []byte(rootJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	fullTriageRaw, _, err := runCommandWithTimeout(t, rootProj, exe, "--robot-triage")
	if err != nil {
		t.Fatal(err)
	}
	rootATriageRaw, rootAErr, err := runCommandWithTimeout(t, rootProj, exe, "--robot-triage", "--graph-root", "epic-A")
	if err != nil {
		t.Fatalf("--robot-triage --graph-root epic-A failed: %v\nstderr=%s", err, rootAErr)
	}
	var fullEnv, rootAEnv struct {
		DataHash  string `json:"data_hash"`
		ScopeHash string `json:"scope_hash"`
		Scope     *struct {
			GraphRoot string `json:"graph_root"`
		} `json:"scope"`
	}
	_ = json.Unmarshal([]byte(fullTriageRaw), &fullEnv)
	_ = json.Unmarshal([]byte(rootATriageRaw), &rootAEnv)
	if rootAEnv.Scope == nil || rootAEnv.Scope.GraphRoot != "epic-A" || rootAEnv.ScopeHash == fullEnv.ScopeHash || rootAEnv.DataHash == fullEnv.DataHash {
		t.Fatalf("expected distinct scope.graph_root/scope_hash/data_hash, full=%+v rootA=%+v", fullEnv, rootAEnv)
	}
	if strings.Contains(rootATriageRaw, `"related-X"`) {
		t.Fatalf("non-blocking related-X leaked into --graph-root epic-A triage:\n%s", rootATriageRaw)
	}
	if _, missingRootErr, err := runCommandWithTimeout(t, rootProj, exe, "--robot-triage", "--graph-root", "typo-999"); err == nil || !strings.Contains(missingRootErr, "Root issue not found: typo-999") {
		t.Fatalf("expected --graph-root typo-999 to fail with Root issue not found, err=%v stderr=%s", err, missingRootErr)
	}

	// 6. Monorepo subdirectory --robot-burndown scope_changes + Bare `bv --export-graph` & `bv --export-graph --graph-title ...`!
	monoGit := t.TempDir()
	monoPkg := filepath.Join(monoGit, "services", "api")
	if err := os.MkdirAll(filepath.Join(monoPkg, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = monoGit
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, gErr := cmd.CombinedOutput(); gErr != nil {
			t.Fatalf("git %v: %v\n%s", args, gErr, out)
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(monoPkg, ".beads", "issues.jsonl"), []byte(
		`{"id":"m-1","title":"Task 1","status":"open","priority":1,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`+"\n"+
			`{"id":"m-2","title":"Task 2","status":"open","priority":1,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(monoPkg, ".beads", "sprints.jsonl"), []byte(
		`{"id":"sp-1","name":"Sprint 1","start_date":"2026-01-01T00:00:00Z","end_date":"2026-01-20T00:00:00Z","bead_ids":["m-1"]}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	cmd1 := exec.Command("git", "commit", "-m", "init sprint")
	cmd1.Dir = monoGit
	cmd1.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_AUTHOR_DATE=2026-01-02T12:00:00Z", "GIT_COMMITTER_DATE=2026-01-02T12:00:00Z",
	)
	if out, gErr := cmd1.CombinedOutput(); gErr != nil {
		t.Fatalf("commit 1: %v\n%s", gErr, out)
	}
	if err := os.WriteFile(filepath.Join(monoPkg, ".beads", "sprints.jsonl"), []byte(
		`{"id":"sp-1","name":"Sprint 1","start_date":"2026-01-01T00:00:00Z","end_date":"2026-01-20T00:00:00Z","bead_ids":["m-1","m-2"]}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	cmd2 := exec.Command("git", "commit", "-m", "add m-2 to sprint")
	cmd2.Dir = monoGit
	cmd2.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_AUTHOR_DATE=2026-01-05T12:00:00Z", "GIT_COMMITTER_DATE=2026-01-05T12:00:00Z",
	)
	if out, gErr := cmd2.CombinedOutput(); gErr != nil {
		t.Fatalf("commit 2: %v\n%s", gErr, out)
	}
	t.Setenv("SOURCE_DATE_EPOCH", "1768003200") // 2026-01-10T00:00:00Z
	bdOut, bdStderr, err := runCommandWithTimeout(t, monoPkg, exe, "--robot-burndown", "sp-1")
	t.Setenv("SOURCE_DATE_EPOCH", "")
	if err != nil {
		t.Fatalf("monorepo --robot-burndown failed: %v\nstderr=%s", err, bdStderr)
	}
	if !strings.Contains(bdOut, `"scope_changes":[`) || !strings.Contains(bdOut, `"m-2"`) {
		t.Fatalf("expected monorepo subdirectory --robot-burndown to detect scope_changes for m-2:\n%s", bdOut)
	}

	// Bare --export-graph & --export-graph --graph-title "Custom Title"
	egOut, egStderr, err := runCommandWithTimeout(t, monoPkg, exe, "--export-graph", "--graph-title", "Custom Sprint Graph")
	if err != nil {
		t.Fatalf("bare --export-graph --graph-title failed: %v\nout=%s\nstderr=%s", err, egOut, egStderr)
	}
	matches, _ := filepath.Glob(filepath.Join(monoPkg, "*graph*.html"))
	if len(matches) == 0 {
		t.Fatalf("expected bare --export-graph --graph-title to write auto-named HTML file in %s, out=%s", monoPkg, egOut)
	}

	// 7. --export-md with --robot-not-ready-labels withholds --claim on gated open beads while keeping ready beads claimable.
	notReadyProj := t.TempDir()
	notReadyBeadsDir := filepath.Join(notReadyProj, ".beads")
	if err := os.MkdirAll(notReadyBeadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeBrPath := filepath.Join(fakeBinDir, "br")
	if err := os.WriteFile(fakeBrPath, []byte("#!/usr/bin/env bash\necho \"--db --json --no-auto-import --no-auto-flush --claim\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+origPath)
	if err := os.WriteFile(filepath.Join(notReadyBeadsDir, "metadata.json"), []byte(`{"database":"beads.db","jsonl_export":"issues.jsonl"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	notReadyJSONL := strings.Join([]string{
		`{"id":"nr-wip","title":"Draft spec","status":"open","priority":0,"issue_type":"task","labels":["wip"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
		`{"id":"nr-ready","title":"Ready task","status":"open","priority":1,"issue_type":"task","labels":["ready"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(notReadyBeadsDir, "issues.jsonl"), []byte(notReadyJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	nrDB, err := sql.Open("sqlite", filepath.Join(notReadyBeadsDir, "beads.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nrDB.Exec(`
		CREATE TABLE issues (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			description TEXT,
			status TEXT NOT NULL,
			priority INTEGER DEFAULT 3,
			issue_type TEXT DEFAULT 'task',
			tombstone INTEGER DEFAULT 0
		);
		CREATE TABLE labels (
			issue_id TEXT NOT NULL,
			label TEXT NOT NULL
		);
		INSERT INTO issues (id, title, status, priority, issue_type) VALUES
			('nr-wip', 'Draft spec', 'open', 0, 'task'),
			('nr-ready', 'Ready task', 'open', 1, 'task');
		INSERT INTO labels (issue_id, label) VALUES
			('nr-wip', 'wip'),
			('nr-ready', 'ready');
	`); err != nil {
		_ = nrDB.Close()
		t.Fatal(err)
	}
	_ = nrDB.Close()
	mdPath := filepath.Join(notReadyProj, "status.md")
	if _, mdErr, err := runCommandWithTimeout(t, notReadyProj, exe, "--export-md", mdPath, "--robot-not-ready-labels", "wip"); err != nil {
		t.Fatalf("--export-md --robot-not-ready-labels wip failed: %v\nstderr=%s", err, mdErr)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	mdContent := string(mdBytes)
	if strings.Contains(mdContent, "'--claim' '--' 'nr-wip'") {
		t.Fatalf("not-ready wip bead must not receive --claim in exported Markdown:\n%s", mdContent)
	}
	if !strings.Contains(mdContent, "'show' '--json' '--' 'nr-wip'") || !strings.Contains(mdContent, "'--claim' '--' 'nr-ready'") {
		t.Fatalf("expected nr-wip show and nr-ready --claim in exported Markdown:\n%s", mdContent)
	}

	// 8. Pre-built hybrid WASM in <proj>/.bv/wasm/hybrid sets has_hybrid_wasm=true and strips wasm-pack dotfiles (.gitignore).
	hybridDir := filepath.Join(notReadyProj, ".bv", "wasm", "hybrid")
	if err := os.MkdirAll(hybridDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hybridDir, "bv_hybrid_scorer.js"), []byte("export default function init() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hybridDir, "bv_hybrid_scorer_bg.wasm"), []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hybridDir, ".gitignore"), []byte("*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pagesDir := filepath.Join(notReadyProj, "pages-out")
	if _, pgErr, err := runCommandWithTimeout(t, notReadyProj, exe, "--export-pages", pagesDir); err != nil {
		t.Fatalf("--export-pages with pre-built .bv/wasm/hybrid failed: %v\nstderr=%s", err, pgErr)
	}
	metaBytes, err := os.ReadFile(filepath.Join(pagesDir, "data", "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(metaBytes), `"has_hybrid_wasm": true`) && !strings.Contains(string(metaBytes), `"has_hybrid_wasm":true`) {
		t.Fatalf("expected meta.json to report has_hybrid_wasm=true:\n%s", string(metaBytes))
	}
	if _, err := os.Stat(filepath.Join(pagesDir, "wasm", "bv_hybrid_scorer_bg.wasm")); err != nil {
		t.Fatalf("expected wasm/bv_hybrid_scorer_bg.wasm in bundle: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pagesDir, "wasm", ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("wasm-pack .gitignore must not be copied into bundle wasm/ directory, err=%v", err)
	}
}

func TestWave19_TrackD_AuditRemediations(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "")
	t.Setenv("BV_NO_SAVED_CONFIG", "")
	exe := buildTestBinary(t)
	origPath := os.Getenv("PATH")

	// [R1-D4] & [R1-D3]: agentIntentCommandNames includes cass/sessions and cassLookupBudget clamps bounds safely.
	intentNames := agentIntentCommandNames()
	hasCassIntent, hasSessionsIntent := false, false
	for _, n := range intentNames {
		if n == "cass" {
			hasCassIntent = true
		}
		if n == "sessions" {
			hasSessionsIntent = true
		}
	}
	if !hasCassIntent || !hasSessionsIntent {
		t.Fatalf("expected agentIntentCommandNames to contain cass and sessions, got %v", intentNames)
	}
	t.Setenv("BV_CASS_SEARCH_TIMEOUT_MS", "0")
	if got := cassLookupBudget(); got != 3000*time.Millisecond {
		t.Fatalf("cassLookupBudget(0) = %v, want 3s", got)
	}
	t.Setenv("BV_CASS_SEARCH_TIMEOUT_MS", "25")
	if got := cassLookupBudget(); got != 100*time.Millisecond {
		t.Fatalf("cassLookupBudget(25) = %v, want 100ms", got)
	}
	t.Setenv("BV_CASS_SEARCH_TIMEOUT_MS", "999999999")
	if got := cassLookupBudget(); got != 3600000*time.Millisecond {
		t.Fatalf("cassLookupBudget(overflow) = %v, want 1h cap", got)
	}
	t.Setenv("BV_CASS_SEARCH_TIMEOUT_MS", "")

	// Fixture project for CLI validation checks.
	projDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projDir, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	fixtureJSONL := strings.Join([]string{
		`{"id":"api-1","title":"API root blocker","status":"open","priority":1,"issue_type":"task","labels":["api"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
		`{"id":"web-2","title":"Web dependent neighbor","status":"open","priority":2,"issue_type":"task","labels":["web"],"dependencies":[{"issue_id":"web-2","depends_on_id":"api-1","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
		`{"id":"solo-3","title":"Independent task","status":"open","priority":2,"issue_type":"task","labels":["api"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projDir, ".beads", "issues.jsonl"), []byte(fixtureJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	// [R1-D1], [R1-D7], [R1-D8], [R1-D10]: Empty/whitespace primary string flags and newly separated exclusive groups fail fast (exit 1).
	for _, badArgs := range [][]string{
		{"--robot-cass", ""},
		{"--robot-cass", "   "},
		{"cass", "", "--json"},
		{"--robot-whatif", ""},
		{"--bead-history", ""},
		{"history", "", "--json"},
		{"--robot-history", "--bead-history", ""},
		{"--search", ""},
		{"--search", "   "},
		{"--robot-search", "--search", "   "},
		{"--search", "", "--robot-triage"},
		{"--robot-file-beads", ""},
		{"--robot-impact", " , "},
		{"--robot-file-relations", ""},
		{"--robot-sprint-show", ""},
		{"--robot-burndown", ""},
		{"--robot-forecast", ""},
		{"--feedback-accept", ""},
		{"--export-md", ""},
		{"--db", "", "--robot-triage"},
		{"--version", "--robot-triage"},
		{"--feedback-reset", "--feedback-show"},
		{"--export", filepath.Join(projDir, "a.md"), "--export-md", filepath.Join(projDir, "b.md")},
		{"--agents-add", "--agents-remove"},
		{"--agents-dry-run", "--robot-triage"},
		{"--debug-render", "triage", "--robot-triage"},
		{"--robot-cass", "", "--robot-triage"},
	} {
		if out, errStr, err := runCommandWithTimeout(t, projDir, exe, badArgs...); err == nil {
			t.Fatalf("expected %v to fail closed, succeeded with stdout=%s stderr=%s", badArgs, out, errStr)
		}
	}

	// [R1-D5] & [R1-D6]: --robot-graph / --robot-triage --graph-root missing or 1-hop cross-label neighbor fails exit 1; valid --graph-root updates data_hash.
	if _, stderr, err := runCommandWithTimeout(t, projDir, exe, "--robot-graph", "--graph-root", "missing-999"); err == nil || !strings.Contains(stderr, "Root issue not found: missing-999") {
		t.Fatalf("expected --robot-graph --graph-root missing-999 to fail with Root issue not found, err=%v stderr=%s", err, stderr)
	}
	if _, stderr, err := runCommandWithTimeout(t, projDir, exe, "--robot-graph", "--label", "api", "--graph-root", "web-2"); err == nil || !strings.Contains(stderr, "Root issue not found: web-2") {
		t.Fatalf("expected 1-hop cross-label neighbor web-2 to be rejected as --graph-root under --label api, err=%v stderr=%s", err, stderr)
	}
	if _, stderr, err := runCommandWithTimeout(t, projDir, exe, "--robot-triage", "--label", "api", "--graph-root", "web-2"); err == nil || !strings.Contains(stderr, "Root issue not found: web-2") {
		t.Fatalf("expected 1-hop cross-label neighbor web-2 to be rejected as triage --graph-root under --label api, err=%v stderr=%s", err, stderr)
	}
	fullGraphOut, _, err := runCommandWithTimeout(t, projDir, exe, "--robot-graph")
	if err != nil {
		t.Fatal(err)
	}
	soloGraphOut, soloGraphErr, err := runCommandWithTimeout(t, projDir, exe, "--robot-graph", "--graph-root", "solo-3")
	if err != nil {
		t.Fatalf("--robot-graph --graph-root solo-3 failed: %v\nstderr=%s", err, soloGraphErr)
	}
	var fullG, soloG struct {
		DataHash  string `json:"data_hash"`
		ScopeHash string `json:"scope_hash"`
		Nodes     int    `json:"nodes"`
	}
	_ = json.Unmarshal([]byte(fullGraphOut), &fullG)
	_ = json.Unmarshal([]byte(soloGraphOut), &soloG)
	if soloG.Nodes != 1 || soloG.DataHash == "" || soloG.DataHash == fullG.DataHash || soloG.ScopeHash == fullG.ScopeHash {
		t.Fatalf("expected --robot-graph --graph-root solo-3 to emit 1 node and distinct subgraph data_hash/scope_hash, full=%+v solo=%+v", fullG, soloG)
	}
	// [R2-D4]: --robot-graph --recipe actionable --graph-root api-1 must NOT leak blocked web-2; --graph-root web-2 fails closed;
	// --robot-triage --recipe actionable --graph-root <closed> fails closed, while --graph-root <open-epic-all-blocked> exits 0 with 0 recs!
	actGraphOut, actGraphErr, err := runCommandWithTimeout(t, projDir, exe, "--robot-graph", "--recipe", "actionable", "--graph-root", "api-1")
	if err != nil {
		t.Fatalf("--robot-graph --recipe actionable --graph-root api-1 failed: %v\nstderr=%s", err, actGraphErr)
	}
	if strings.Contains(actGraphOut, `"web-2"`) || !strings.Contains(actGraphOut, `"api-1"`) {
		t.Fatalf("--robot-graph --recipe actionable --graph-root api-1 leaked blocked web-2:\n%s", actGraphOut)
	}
	if _, stderr, err := runCommandWithTimeout(t, projDir, exe, "--robot-graph", "--recipe", "actionable", "--graph-root", "web-2"); err == nil || !strings.Contains(stderr, "Root issue not found: web-2") {
		t.Fatalf("expected --robot-graph --recipe actionable --graph-root web-2 to fail closed, err=%v stderr=%s", err, stderr)
	}
	allBlockedProj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(allBlockedProj, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	allBlockedJSONL := strings.Join([]string{
		`{"id":"blk-prereq","title":"Deferred Prerequisite","status":"open","priority":1,"issue_type":"task","defer_until":"2099-01-01T00:00:00Z","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
		`{"id":"open-epic","title":"Open Epic","status":"open","priority":1,"issue_type":"epic","dependencies":[{"issue_id":"open-epic","depends_on_id":"blk-prereq","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
		`{"id":"blk-child","title":"Blocked Child","status":"open","priority":1,"issue_type":"task","dependencies":[{"issue_id":"blk-child","depends_on_id":"open-epic","type":"parent-child"},{"issue_id":"blk-child","depends_on_id":"open-epic","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
		`{"id":"closed-leaf","title":"Closed Leaf","status":"closed","priority":2,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","closed_at":"2026-01-02T00:00:00Z"}`,
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(allBlockedProj, ".beads", "issues.jsonl"), []byte(allBlockedJSONL), 0o644)
	if _, stderr, err := runCommandWithTimeout(t, allBlockedProj, exe, "--robot-triage", "--recipe", "actionable", "--graph-root", "closed-leaf"); err == nil || !strings.Contains(stderr, "Root issue not found: closed-leaf") {
		t.Fatalf("expected closed-leaf --graph-root under --recipe actionable to fail closed, err=%v stderr=%s", err, stderr)
	}
	epicAllBlkOut, epicAllBlkErr, err := runCommandWithTimeout(t, allBlockedProj, exe, "--robot-triage", "--recipe", "actionable", "--graph-root", "open-epic")
	if err != nil {
		t.Fatalf("expected open-epic with all blocked children under --recipe actionable --graph-root to succeed with 0 recs, err=%v stderr=%s", err, epicAllBlkErr)
	}
	if !strings.Contains(epicAllBlkOut, `"recommendations":[]`) && !strings.Contains(epicAllBlkOut, `"recommendations": []`) {
		t.Fatalf("expected empty recommendations on all-blocked open-epic, got:\n%s", epicAllBlkOut)
	}

	// [R1-D12]: `--export-graph="" --recipe actionable` normalizes *exportGraph before recipeForScope so blocked web-2 is excluded from exported graph nodes (2 nodes, not 3).
	egOut, egErr, err := runCommandWithTimeout(t, projDir, exe, "--export-graph=", "--recipe", "actionable")
	if err != nil {
		t.Fatalf("--export-graph= --recipe actionable failed: %v\nstderr=%s", err, egErr)
	}
	if !strings.Contains(egOut, "(2 nodes,") {
		t.Fatalf("expected --export-graph= --recipe actionable to export 2 actionable nodes, got stdout=%s", egOut)
	}
	htmlMatches, _ := filepath.Glob(filepath.Join(projDir, "*graph*.html"))
	if len(htmlMatches) != 1 {
		t.Fatalf("expected 1 exported HTML graph file, got %v", htmlMatches)
	}
	htmlBytes, err := os.ReadFile(htmlMatches[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(htmlBytes), `"id":"web-2"`) || !strings.Contains(string(htmlBytes), `"id":"api-1"`) {
		t.Fatalf("expected --export-graph= --recipe actionable to exclude blocked node id web-2 and retain id api-1")
	}

	// [R1-D2]: --robot-cass --as-of + --robot-max-results 5 under SOURCE_DATE_EPOCH=315532800 rejects post-cutoff & undated Strategy 1 hits,
	// falls through to Strategy 2 without --days, and returns 5 ranked historical hits.
	cassGit := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cassGit, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	runCassGit := func(envExtra []string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = cassGit
		cmd.Env = append(append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com",
		), envExtra...)
		out, gErr := cmd.CombinedOutput()
		if gErr != nil {
			t.Fatalf("git %v: %v\n%s", args, gErr, out)
		}
		return strings.TrimSpace(string(out))
	}
	runCassGit(nil, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(cassGit, ".beads", "issues.jsonl"), []byte(
		`{"id":"bv-hist","title":"OAuth token refresh","status":"open","priority":1,"issue_type":"task","created_at":"2026-05-01T00:00:00Z","updated_at":"2026-05-01T00:00:00Z"}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	runCassGit(nil, "add", ".")
	runCassGit([]string{"GIT_AUTHOR_DATE=2026-05-10T12:00:00Z", "GIT_COMMITTER_DATE=2026-05-10T12:00:00Z"}, "commit", "-m", "snap 1")
	snap1SHA := runCassGit(nil, "rev-parse", "HEAD")

	snapTime := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	futureIDMs := snapTime.Add(36 * time.Hour).UnixMilli()
	futureKwMs := snapTime.Add(24 * time.Hour).UnixMilli()
	fakeCassDir := t.TempDir()
	fakeCassScript := fmt.Sprintf(`#!/usr/bin/env bash
if [ "${1:-}" = "health" ]; then
  exit 0
fi
for arg in "$@"; do
  if [ "$arg" = "--days" ]; then
    echo "unexpected --days flag in historical cutoff mode" >&2
    exit 2
  fi
done
query="${2:-}"
case "$query" in
  \"*\")
    cat <<'EOF'
{"hits":[
  {"source_path":"/s/future-id.jsonl","line_number":1,"agent":"claude","title":"Future","score":9.0,"content":"fixed bv-hist","created_at":%d,"workspace":%q},
  {"source_path":"/s/undated-id.jsonl","line_number":2,"agent":"claude","title":"Undated","score":9.0,"content":"fixed bv-hist","workspace":%q}
],"total_matches":2}
EOF
    ;;
  *)
    cat <<'EOF'
{"hits":[
  {"source_path":"/s/kw-future.jsonl","line_number":1,"agent":"claude","title":"OAuth","score":9.0,"content":"oauth token refresh","created_at":%d,"workspace":%q},
  {"source_path":"/s/kw-undated.jsonl","line_number":2,"agent":"claude","title":"OAuth","score":9.0,"content":"oauth token refresh","workspace":%q},
  {"source_path":"/s/kw-1.jsonl","line_number":11,"agent":"claude","title":"OAuth 1","score":9.0,"content":"oauth token refresh","created_at":%d,"workspace":%q},
  {"source_path":"/s/kw-2.jsonl","line_number":12,"agent":"claude","title":"OAuth 2","score":8.0,"content":"oauth token refresh","created_at":%d,"workspace":%q},
  {"source_path":"/s/kw-3.jsonl","line_number":13,"agent":"claude","title":"OAuth 3","score":7.0,"content":"oauth token refresh","created_at":%d,"workspace":%q},
  {"source_path":"/s/kw-4.jsonl","line_number":14,"agent":"claude","title":"OAuth 4","score":6.0,"content":"oauth token refresh","created_at":%d,"workspace":%q},
  {"source_path":"/s/kw-5.jsonl","line_number":15,"agent":"claude","title":"OAuth 5","score":5.0,"content":"oauth token refresh","created_at":%d,"workspace":%q},
  {"source_path":"/s/kw-6.jsonl","line_number":16,"agent":"claude","title":"OAuth 6","score":4.0,"content":"oauth token refresh","created_at":%d,"workspace":%q}
],"total_matches":8}
EOF
    ;;
esac
`,
		futureIDMs, cassGit, cassGit,
		futureKwMs, cassGit, cassGit,
		snapTime.Add(-24*time.Hour).UnixMilli(), cassGit,
		snapTime.Add(-25*time.Hour).UnixMilli(), cassGit,
		snapTime.Add(-26*time.Hour).UnixMilli(), cassGit,
		snapTime.Add(-27*time.Hour).UnixMilli(), cassGit,
		snapTime.Add(-28*time.Hour).UnixMilli(), cassGit,
		snapTime.Add(-29*time.Hour).UnixMilli(), cassGit,
	)
	if err := os.WriteFile(filepath.Join(fakeCassDir, "cass"), []byte(fakeCassScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeCassDir+string(os.PathListSeparator)+origPath)
	t.Setenv("SOURCE_DATE_EPOCH", "315532800") // 1980-01-01: must NOT clobber 2026 AsOfCommitTime cutoff!
	cassAsOfOut, cassAsOfErr, err := runCommandWithTimeout(t, cassGit, exe, "--robot-cass", "bv-hist", "--as-of", snap1SHA, "--robot-max-results", "5")
	t.Setenv("SOURCE_DATE_EPOCH", "")
	t.Setenv("PATH", origPath)
	if err != nil {
		t.Fatalf("--robot-cass --as-of --robot-max-results 5 failed: %v\nstderr=%s", err, cassAsOfErr)
	}
	var cassAsOfPayload struct {
		Strategy   string             `json:"strategy"`
		TotalFound int                `json:"total_found"`
		Sessions   []robotCassSession `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(cassAsOfOut), &cassAsOfPayload); err != nil {
		t.Fatalf("unmarshal cass --as-of output: %v\nraw=%s", err, cassAsOfOut)
	}
	if cassAsOfPayload.Strategy != "keywords" || len(cassAsOfPayload.Sessions) != 5 || cassAsOfPayload.TotalFound != 6 {
		t.Fatalf("expected keywords strategy with 5 sessions and total_found=6, got %+v", cassAsOfPayload)
	}
	for _, s := range cassAsOfPayload.Sessions {
		if strings.Contains(s.SourcePath, "future") || strings.Contains(s.SourcePath, "undated") {
			t.Fatalf("post-cutoff or undated session leaked into --as-of output: %+v", s)
		}
	}

	// [R1-D9] & [R1-D10]: External BEADS_DIR outside git repo must NOT leak host git repo's .beads/sprints.jsonl history into --robot-burndown.
	hostGit := t.TempDir()
	if err := os.MkdirAll(filepath.Join(hostGit, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	runHostGit := func(envExtra []string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = hostGit
		cmd.Env = append(append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com",
		), envExtra...)
		if out, gErr := cmd.CombinedOutput(); gErr != nil {
			t.Fatalf("git %v: %v\n%s", args, gErr, out)
		}
	}
	runHostGit(nil, "init", "-b", "main")
	_ = os.WriteFile(filepath.Join(hostGit, ".beads", "issues.jsonl"), []byte(`{"id":"h-1","title":"Host","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(hostGit, ".beads", "sprints.jsonl"), []byte(`{"id":"sp-shared","name":"Host Sprint","start_date":"2026-01-01T00:00:00Z","end_date":"2026-01-20T00:00:00Z","bead_ids":[]}`+"\n"), 0o644)
	runHostGit(nil, "add", ".")
	runHostGit([]string{"GIT_AUTHOR_DATE=2026-01-02T12:00:00Z", "GIT_COMMITTER_DATE=2026-01-02T12:00:00Z"}, "commit", "-m", "c1")
	_ = os.WriteFile(filepath.Join(hostGit, ".beads", "sprints.jsonl"), []byte(`{"id":"sp-shared","name":"Host Sprint","start_date":"2026-01-01T00:00:00Z","end_date":"2026-01-20T00:00:00Z","bead_ids":["h-1"]}`+"\n"), 0o644)
	runHostGit(nil, "add", ".")
	runHostGit([]string{"GIT_AUTHOR_DATE=2026-01-05T12:00:00Z", "GIT_COMMITTER_DATE=2026-01-05T12:00:00Z"}, "commit", "-m", "c2")

	extBeads := filepath.Join(t.TempDir(), ".beads")
	if err := os.MkdirAll(extBeads, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(extBeads, "issues.jsonl"), []byte(`{"id":"h-1","title":"External","status":"open","priority":1,"issue_type":"task"}`+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(extBeads, "sprints.jsonl"), []byte(`{"id":"sp-shared","name":"External Sprint","start_date":"2026-01-01T00:00:00Z","end_date":"2026-01-20T00:00:00Z","bead_ids":["h-1"]}`+"\n"), 0o644)
	t.Setenv("BEADS_DIR", extBeads)
	t.Setenv("SOURCE_DATE_EPOCH", "1768003200")
	extBdOut, extBdErr, err := runCommandWithTimeout(t, hostGit, exe, "--robot-burndown", "sp-shared")
	t.Setenv("SOURCE_DATE_EPOCH", "")
	t.Setenv("BEADS_DIR", "")
	if err != nil {
		t.Fatalf("BEADS_DIR external --robot-burndown failed: %v\nstderr=%s", err, extBdErr)
	}
	if strings.Contains(extBdOut, `"scope_changes"`) {
		t.Fatalf("host git repo .beads/sprints.jsonl scope_changes leaked into external BEADS_DIR burndown:\n%s", extBdOut)
	}

	// [R1-D11]: Workspace feedback >= 5 samples writes .git/info/exclude (EnsureBVIgnored) and activates feedback under `--recipe triage --robot-triage`.
	wsRoot := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BV_NO_GITIGNORE", "")
	wsRepo := filepath.Join(wsRoot, "packages", "svc")
	if err := os.MkdirAll(filepath.Join(wsRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wsRepo, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wsRoot, ".bv"), 0o755); err != nil {
		t.Fatal(err)
	}
	var wsIssuesLines []string
	for i := 1; i <= 5; i++ {
		wsIssuesLines = append(wsIssuesLines, fmt.Sprintf(
			`{"id":"bv-%d","title":"Task %d","status":"open","priority":1,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
			i, i,
		))
	}
	if err := os.WriteFile(filepath.Join(wsRepo, ".beads", "issues.jsonl"), []byte(strings.Join(wsIssuesLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wsCfg := filepath.Join(wsRoot, ".bv", "workspace.yaml")
	if err := os.WriteFile(wsCfg, []byte("name: test\nrepos:\n  - name: svc\n    path: packages/svc\n    prefix: svc-\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		if _, fbErr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsCfg, "--feedback-accept", fmt.Sprintf("svc-bv-%d", i)); err != nil {
			t.Fatalf("--feedback-accept %d failed: %v\nstderr=%s", i, err, fbErr)
		}
	}
	if excludeBytes, gErr := os.ReadFile(filepath.Join(wsRoot, ".git", "info", "exclude")); gErr != nil || !strings.Contains(string(excludeBytes), ".bv/") {
		t.Fatalf("expected EnsureBVIgnored to add .bv/ to workspace .git/info/exclude, err=%v content=%q", gErr, string(excludeBytes))
	}
	wsRecipeTriageOut, wsRecipeTriageErr, err := runCommandWithTimeout(t, wsRoot, exe, "--workspace", wsCfg, "--recipe", "triage", "--robot-triage")
	if err != nil {
		t.Fatalf("--workspace --recipe triage --robot-triage failed: %v\nstderr=%s", err, wsRecipeTriageErr)
	}
	if !strings.Contains(wsRecipeTriageOut, `"applied":true`) && !strings.Contains(wsRecipeTriageOut, `"applied": true`) {
		t.Fatalf("expected >=5 workspace feedback samples to activate feedback (applied=true) under --recipe triage:\n%s", wsRecipeTriageOut)
	}

	// [R1-D13]: --export-pages --no-hooks suppresses .bv/wasm/hybrid; invalid BV_HYBRID_WASM_DIR fails closed; copyWasmAssets strips .d.ts and rejects symlinks.
	wasmProj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wasmProj, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wasmProj, ".beads", "issues.jsonl"), []byte(fixtureJSONL), 0o644)
	wasmDropIn := filepath.Join(wasmProj, ".bv", "wasm", "hybrid")
	if err := os.MkdirAll(wasmDropIn, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wasmDropIn, "bv_hybrid_scorer.js"), []byte("export default function init() {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wasmDropIn, "bv_hybrid_scorer_bg.wasm"), []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}, 0o644)
	_ = os.WriteFile(filepath.Join(wasmDropIn, "bv_hybrid_scorer.d.ts"), []byte("export function init(): void;\n"), 0o644)

	// Without --no-hooks: copies only .js and .wasm (not .d.ts) and sets has_hybrid_wasm=true.
	withHooksOut := filepath.Join(wasmProj, "pages-hooks")
	if _, pgErr, err := runCommandWithTimeout(t, wasmProj, exe, "--export-pages", withHooksOut); err != nil {
		t.Fatalf("--export-pages failed: %v\nstderr=%s", err, pgErr)
	}
	if _, err := os.Stat(filepath.Join(withHooksOut, "wasm", "bv_hybrid_scorer.d.ts")); !os.IsNotExist(err) {
		t.Fatalf("expected .d.ts to be excluded from bundle wasm/, err=%v", err)
	}
	// With --no-hooks: suppresses .bv/wasm/hybrid!
	noHooksOut := filepath.Join(wasmProj, "pages-no-hooks")
	if _, pgErr, err := runCommandWithTimeout(t, wasmProj, exe, "--export-pages", noHooksOut, "--no-hooks"); err != nil {
		t.Fatalf("--export-pages --no-hooks failed: %v\nstderr=%s", err, pgErr)
	}
	noHooksMeta, err := os.ReadFile(filepath.Join(noHooksOut, "data", "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(noHooksMeta), `"has_hybrid_wasm": false`) && !strings.Contains(string(noHooksMeta), `"has_hybrid_wasm":false`) {
		t.Fatalf("expected --no-hooks to suppress .bv/wasm/hybrid (has_hybrid_wasm=false), got:\n%s", string(noHooksMeta))
	}
	if _, err := os.Stat(filepath.Join(noHooksOut, "wasm")); !os.IsNotExist(err) {
		t.Fatalf("expected --no-hooks output directory to contain no wasm/ subdir, err=%v", err)
	}
	// Explicit missing BV_HYBRID_WASM_DIR fails closed.
	t.Setenv("BV_HYBRID_WASM_DIR", filepath.Join(wasmProj, "missing-wasm-dir"))
	_, missingWasmErr, err := runCommandWithTimeout(t, wasmProj, exe, "--export-pages", filepath.Join(wasmProj, "pages-bad-env"))
	t.Setenv("BV_HYBRID_WASM_DIR", "")
	if err == nil || !strings.Contains(missingWasmErr, "BV_HYBRID_WASM_DIR") {
		t.Fatalf("expected missing BV_HYBRID_WASM_DIR to fail closed, err=%v stderr=%s", err, missingWasmErr)
	}
}

func TestRC36_OrphanConfirmFeedbackLoopAndDriftAlertLabelsE2E(t *testing.T) {
	t.Setenv("BV_CACHE_DIR", t.TempDir())
	exe := buildTestBinary(t)
	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitAt := func(dateISO, authorName, authorEmail string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(sanitizedGitEnvForCLI(),
			"GIT_AUTHOR_NAME="+authorName, "GIT_AUTHOR_EMAIL="+authorEmail,
			"GIT_COMMITTER_NAME="+authorName, "GIT_COMMITTER_EMAIL="+authorEmail,
			"GIT_AUTHOR_DATE="+dateISO, "GIT_COMMITTER_DATE="+dateISO,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGitAt("2026-01-01T10:00:00Z", "Tester", "tester@example.com", "init", "-b", "main")

	seedIssues := strings.Join([]string{
		`{"id":"bv-a1","title":"Implement OAuth login flow for backend API","status":"open","priority":1,"issue_type":"task","labels":["dup-tag","auth"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"bv-a2","title":"Implement OAuth login flow for backend API","status":"open","priority":1,"issue_type":"task","labels":["auth","secondary"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"bv-b2","title":"Refactor cache eviction policy","status":"open","priority":2,"issue_type":"task","labels":["cache"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(seedIssues), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt("2026-01-01T10:00:00Z", "Tester", "tester@example.com", "add", ".")
	runGitAt("2026-01-01T10:00:00Z", "Tester", "tester@example.com", "commit", "-m", "chore: seed beads")

	// Claim bv-a1 (open -> in_progress) so the subsequent unlinked code commit
	// falls strictly inside bv-a1's active window and scores >= default --orphans-min-score (30).
	claimedIssues := strings.Replace(seedIssues, `"id":"bv-a1","title":"Implement OAuth login flow for backend API","status":"open"`, `"id":"bv-a1","title":"Implement OAuth login flow for backend API","status":"in_progress"`, 1)
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(claimedIssues), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt("2026-01-01T11:00:00Z", "Tester", "tester@example.com", "add", ".")
	runGitAt("2026-01-01T11:00:00Z", "Tester", "tester@example.com", "commit", "-m", "chore: claim bv-a1")

	// Unlinked orphan commit by a different author during bv-a1's active window
	// (avoids temporal_author linking while scoring timing=30 >= default --orphans-min-score).
	if err := os.WriteFile(filepath.Join(repo, "oauth.go"), []byte("package main\nfunc Login() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt("2026-01-01T12:00:00Z", "OrphanDev", "orphan@example.com", "add", "oauth.go")
	runGitAt("2026-01-01T12:00:00Z", "OrphanDev", "orphan@example.com", "commit", "-m", "refactor helper without bead id")
	orphanSHA := runGitAt("2026-01-01T12:00:00Z", "OrphanDev", "orphan@example.com", "rev-parse", "HEAD")

	// Second unlinked commit by a different author to test Reject negative control.
	if err := os.WriteFile(filepath.Join(repo, "other.go"), []byte("package main\nfunc Other() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt("2026-01-01T13:00:00Z", "OtherDev", "other@example.com", "add", "other.go")
	runGitAt("2026-01-01T13:00:00Z", "OtherDev", "other@example.com", "commit", "-m", "unrelated cleanup commit")
	otherSHA := runGitAt("2026-01-01T13:00:00Z", "OtherDev", "other@example.com", "rev-parse", "HEAD")

	// 1. --robot-orphans detects orphanSHA before confirmation.
	orphBeforeOut, orphBeforeErr, err := runCommandWithTimeout(t, repo, exe, "--robot-orphans")
	if err != nil {
		t.Fatalf("--robot-orphans (before) failed: %v\nstderr=%s", err, orphBeforeErr)
	}
	if !strings.Contains(orphBeforeOut, orphanSHA[:7]) {
		t.Fatalf("expected --robot-orphans before confirm to include %s, got:\n%s", orphanSHA[:7], orphBeforeOut)
	}

	// 2. --robot-confirm-correlation links real unlinked orphanSHA (short prefix) to bv-a1.
	confirmOut, confirmErr, err := runCommandWithTimeout(t, repo, exe, "--robot-confirm-correlation", orphanSHA[:8]+":bv-a1", "--correlation-reason", "confirmed orphan")
	if err != nil {
		t.Fatalf("--robot-confirm-correlation on orphan failed: %v\nstderr=%s\nstdout=%s", err, confirmErr, confirmOut)
	}
	var confirmResp struct {
		Status string `json:"status"`
		Commit string `json:"commit"`
		Bead   string `json:"bead"`
	}
	if err := json.Unmarshal([]byte(confirmOut), &confirmResp); err != nil {
		t.Fatalf("unmarshal confirm response: %v\n%s", err, confirmOut)
	}
	if confirmResp.Status != "confirmed" || confirmResp.Commit != orphanSHA || confirmResp.Bead != "bv-a1" {
		t.Fatalf("unexpected confirm response: %+v", confirmResp)
	}

	// 3. Confirmed orphan now appears in --robot-history --bead-history bv-a1 with confidence 1.0 and confirmed=true.
	histOut, histErr, err := runCommandWithTimeout(t, repo, exe, "--robot-history", "--bead-history", "bv-a1")
	if err != nil {
		t.Fatalf("--robot-history --bead-history bv-a1 failed: %v\nstderr=%s", err, histErr)
	}
	var histResp struct {
		Histories map[string]struct {
			Commits []struct {
				SHA        string  `json:"sha"`
				Confidence float64 `json:"confidence"`
				Confirmed  bool    `json:"confirmed"`
			} `json:"commits"`
		} `json:"histories"`
	}
	if err := json.Unmarshal([]byte(histOut), &histResp); err != nil {
		t.Fatalf("unmarshal history: %v\n%s", err, histOut)
	}
	foundInHistory := false
	for _, c := range histResp.Histories["bv-a1"].Commits {
		if c.SHA == orphanSHA && c.Confidence == 1.0 && c.Confirmed {
			foundInHistory = true
		}
	}
	if !foundInHistory {
		t.Fatalf("expected confirmed orphan %s (confidence=1.0, confirmed=true) in bv-a1 history, got:\n%s", orphanSHA, histOut)
	}

	// 4. --robot-commit resolves the confirmed orphan SHA to bv-a1.
	commitOut, commitErr, err := runCommandWithTimeout(t, repo, exe, "--robot-commit", orphanSHA[:8])
	if err != nil {
		t.Fatalf("--robot-commit failed: %v\nstderr=%s", err, commitErr)
	}
	if !strings.Contains(commitOut, "bv-a1") {
		t.Fatalf("expected --robot-commit %s to report bv-a1, got:\n%s", orphanSHA[:8], commitOut)
	}

	// 5. --robot-orphans no longer lists orphanSHA after confirmation.
	orphAfterOut, orphAfterErr, err := runCommandWithTimeout(t, repo, exe, "--robot-orphans")
	if err != nil {
		t.Fatalf("--robot-orphans (after) failed: %v\nstderr=%s", err, orphAfterErr)
	}
	if strings.Contains(orphAfterOut, orphanSHA) || strings.Contains(orphAfterOut, orphanSHA[:7]) {
		t.Fatalf("expected confirmed orphan %s to be removed from --robot-orphans, got:\n%s", orphanSHA, orphAfterOut)
	}

	// 6. Negative controls: nonexistent SHA, nonexistent bead, and Reject on unlinked commit MUST fail closed.
	if _, _, badSHAErr := runCommandWithTimeout(t, repo, exe, "--robot-confirm-correlation", "deadbeefdeadbeef:bv-a1"); badSHAErr == nil {
		t.Fatal("expected nonexistent commit SHA to fail --robot-confirm-correlation")
	}
	if _, _, badBeadErr := runCommandWithTimeout(t, repo, exe, "--robot-confirm-correlation", orphanSHA[:8]+":bv-does-not-exist"); badBeadErr == nil {
		t.Fatal("expected nonexistent bead ID to fail --robot-confirm-correlation")
	}
	if _, _, unlinkedRejectErr := runCommandWithTimeout(t, repo, exe, "--robot-reject-correlation", otherSHA[:8]+":bv-b2"); unlinkedRejectErr == nil {
		t.Fatal("expected --robot-reject-correlation on unlinked commit to fail")
	}

	// 7. --robot-alerts --alert-label dup-tag filters AlertPotentialDuplicate and ensures non-empty suggested_action.
	alertsOut, alertsErr, err := runCommandWithTimeout(t, repo, exe, "--robot-alerts", "--alert-label", "dup-tag")
	if err != nil {
		t.Fatalf("--robot-alerts --alert-label dup-tag failed: %v\nstderr=%s", err, alertsErr)
	}
	var alertsResp struct {
		Alerts []struct {
			Type            string   `json:"type"`
			Labels          []string `json:"labels"`
			SuggestedAction string   `json:"suggested_action"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal([]byte(alertsOut), &alertsResp); err != nil {
		t.Fatalf("unmarshal alerts: %v\n%s", err, alertsOut)
	}
	foundDup := false
	for _, a := range alertsResp.Alerts {
		if strings.TrimSpace(a.SuggestedAction) == "" {
			t.Fatalf("alert %+v missing suggested_action", a)
		}
		if a.Type == "potential_duplicate" {
			foundDup = true
		}
	}
	if !foundDup {
		t.Fatalf("expected potential_duplicate alert matching --alert-label dup-tag, got:\n%s", alertsOut)
	}
}

func TestRC37_CLIExclusivityOptionalFlagsWasmBoolAndExportInactiveE2E(t *testing.T) {
	t.Setenv("BV_CACHE_DIR", t.TempDir())
	exe := buildTestBinary(t)

	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	issuesJSONL := strings.Join([]string{
		`{"id":"bv-1","title":"Open primary","status":"open","priority":1,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"bv-2","title":"Dependent task","status":"open","priority":2,"issue_type":"task","dependencies":[{"issue_id":"bv-2","depends_on_id":"bv-1","type":"blocks"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`,
		`{"id":"bv-3","title":"Closed archive","status":"closed","priority":3,"issue_type":"task","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","closed_at":"2026-01-02T00:00:00Z"}`,
	}, "\n") + "\n"
	jsonlPath := filepath.Join(beadsDir, "issues.jsonl")
	if err := os.WriteFile(jsonlPath, []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	wsPath := filepath.Join(repo, "ws.yaml")
	if err := os.WriteFile(wsPath, []byte("name: test\nrepos:\n  - name: main\n    path: .\n    prefix: m-\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Primary exclusivity: --profile-startup, --generate-docs, --db + --workspace, --emit-script + grouped triage fail fast.
	for _, args := range [][]string{
		{"--profile-startup", "--robot-next"},
		{"--generate-docs", "--robot-triage"},
		{"--db", jsonlPath, "--workspace", wsPath, "--robot-next"},
		{"--emit-script", "--robot-triage-by-track"},
		{"--emit-script", "--robot-triage-by-label"},
	} {
		if _, _, err := runCommandWithTimeout(t, repo, exe, args...); err == nil {
			t.Fatalf("expected conflicting flags %v to fail fast, but exited 0", args)
		}
	}

	// 2. --emit-script --version=false succeeds (uses isFlagActive, not f.Changed).
	if out, stderr, err := runCommandWithTimeout(t, repo, exe, "--emit-script", "--version=false"); err != nil || !strings.Contains(out, "#!/usr/bin/env bash") {
		t.Fatalf("--emit-script --version=false failed: err=%v stderr=%s out=%s", err, stderr, out)
	}

	// 3. Bare optional-value flags --save-baseline and --robot-impact-network succeed without "flag needs an argument".
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--save-baseline"); err != nil {
		t.Fatalf("bare --save-baseline failed: %v\nstderr=%s", err, stderr)
	}
	// Init git repo so --robot-impact-network can run cleanly.
	gitCmd := exec.Command("git", "init", "-b", "main")
	gitCmd.Dir = repo
	if out, gErr := gitCmd.CombinedOutput(); gErr != nil {
		t.Fatalf("git init: %v\n%s", gErr, out)
	}
	for _, gArgs := range [][]string{{"add", ".beads/issues.jsonl"}, {"commit", "-m", "seed bv-1"}} {
		c := exec.Command("git", gArgs...)
		c.Dir = repo
		c.Env = append(sanitizedGitEnvForCLI(),
			"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@e.com",
			"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@e.com",
		)
		if out, gErr := c.CombinedOutput(); gErr != nil {
			t.Fatalf("git %v: %v\n%s", gArgs, gErr, out)
		}
	}
	if out, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-impact-network"); err != nil || !strings.Contains(out, `"network"`) {
		t.Fatalf("bare --robot-impact-network failed: %v\nstderr=%s\nout=%s", err, stderr, out)
	}

	// 4. BV_BUILD_HYBRID_WASM=0 and =false skip wasm-pack cleanly (even when PATH has no wasm-pack).
	for _, falsy := range []string{"0", "false"} {
		pagesOut := filepath.Join(repo, "pages-wasm-"+falsy)
		cmd := exec.Command(exe, "--export-pages", pagesOut)
		cmd.Dir = repo
		cmd.Env = []string{
			"HOME=" + t.TempDir(),
			"PATH=/nonexistent-empty-bin",
			"BV_NO_BROWSER=1",
			"BV_TEST_MODE=1",
			"BV_BUILD_HYBRID_WASM=" + falsy,
			"BV_CACHE_DIR=" + t.TempDir(),
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("BV_BUILD_HYBRID_WASM=%s should skip wasm-pack cleanly, got err=%v out=%s", falsy, err, string(out))
		}
	}

	// 5. --profile-startup --profile-json reports actual data_path (not empty) and Total >= BuildGraph.
	profOut, profErr, err := runCommandWithTimeout(t, repo, exe, "--profile-startup", "--profile-json", "--db", jsonlPath)
	if err != nil {
		t.Fatalf("--profile-startup --profile-json failed: %v\nstderr=%s", err, profErr)
	}
	var profResp struct {
		DataPath string `json:"data_path"`
		Profile  struct {
			NodeCount  int   `json:"node_count"`
			EdgeCount  int   `json:"edge_count"`
			BuildGraph int64 `json:"build_graph"`
			Total      int64 `json:"total"`
		} `json:"profile"`
	}
	if err := json.Unmarshal([]byte(profOut), &profResp); err != nil {
		t.Fatalf("unmarshal profile JSON: %v\n%s", err, profOut)
	}
	if profResp.DataPath != jsonlPath || profResp.Profile.NodeCount != 3 || profResp.Profile.EdgeCount != 1 || profResp.Profile.Total <= 0 || profResp.Profile.Total < profResp.Profile.BuildGraph {
		t.Fatalf("unexpected profile response: %+v (want data_path=%s, nodes=3, edges=1, total>=build_graph>0)", profResp, jsonlPath)
	}

	// 6. --export --robot-include-inactive succeeds; fatal write error goes to stderr (not stdout).
	expPath := filepath.Join(repo, "report.md")
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export", expPath, "--robot-include-inactive"); err != nil {
		t.Fatalf("--export --robot-include-inactive failed: %v\nstderr=%s", err, stderr)
	}
	badExpDir := filepath.Join(repo, "dir-not-file")
	if err := os.MkdirAll(badExpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	badOut, badErr, badWriteErr := runCommandWithTimeout(t, repo, exe, "--export", badExpDir)
	if badWriteErr == nil {
		t.Fatal("expected --export to directory path to fail")
	}
	if !strings.Contains(badErr, "Error exporting:") || strings.Contains(badOut, "Error exporting:") {
		t.Fatalf("expected --export fatal error on stderr only; stdout=%q stderr=%q", badOut, badErr)
	}

	// 7. --robot-next omits scripts/br_retry.sh when that file does not exist in repo.
	nextOut, nextErr, err := runCommandWithTimeout(t, repo, exe, "--robot-next")
	if err != nil {
		t.Fatalf("--robot-next failed: %v\nstderr=%s", err, nextErr)
	}
	if strings.Contains(nextOut, "scripts/br_retry.sh") {
		t.Fatalf("--robot-next referenced nonexistent scripts/br_retry.sh:\n%s", nextOut)
	}

	// 8. TOON_DEFAULT_FORMAT=toon honors StructuredOutput on --version.
	t.Setenv("TOON_DEFAULT_FORMAT", "toon")
	verOut, verErr, err := runCommandWithTimeout(t, repo, exe, "--version")
	t.Setenv("TOON_DEFAULT_FORMAT", "")
	if err != nil {
		t.Fatalf("TOON_DEFAULT_FORMAT=toon --version failed: %v\nstderr=%s", err, verErr)
	}
	if !strings.Contains(verOut, "output_format") || !strings.Contains(verOut, "tool") {
		t.Fatalf("expected structured TOON output for TOON_DEFAULT_FORMAT=toon --version, got: %q", verOut)
	}

	// 9. Unit checks for rewriteUpgradeIntent conflicts and rewriteRobotValueIntent flag skipping.
	if got := rewriteUpgradeIntent([]string{"--check", "--rollback"}); len(got) != 2 || got[0] != "--check-update" || got[1] != "--rollback" {
		t.Fatalf("rewriteUpgradeIntent conflict = %v, want [--check-update --rollback]", got)
	}
	if got := rewriteRobotValueIntent([]string{"--label", "auth", "bv-1"}, "whatif", "", "--robot-whatif", ""); len(got) != 4 || got[0] != "--robot-whatif" || got[1] != "bv-1" {
		t.Fatalf("rewriteRobotValueIntent skipped flags = %v, want [--robot-whatif bv-1 --label auth]", got)
	}

	// 10. Invalid --graph-root fails cleanly on --robot-triage, --robot-next, and --robot-graph.
	for _, cmdFlag := range []string{"--robot-triage", "--robot-next", "--robot-graph"} {
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, cmdFlag, "--graph-root", "bv-does-not-exist"); err == nil || !strings.Contains(stderr, "Root issue not found") {
			t.Fatalf("%s --graph-root bv-does-not-exist: err=%v stderr=%s, want Root issue not found", cmdFlag, err, stderr)
		}
	}
}

func TestWave23_TUIExternalWatcherSetDynamicSyncAndStatus(t *testing.T) {
	dir := t.TempDir()
	fileA := filepath.Join(dir, "a.jsonl")
	fileB := filepath.Join(dir, "b.jsonl")
	if err := os.WriteFile(fileA, []byte("{\"id\":\"A-1\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("{\"id\":\"B-1\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("BV_FORCE_POLLING", "1")
	t.Setenv("BV_POLL_INTERVAL", "150ms")

	set := newTUIExternalWatcherSet()
	defer set.Stop()

	// Pass 5 #3: ChangeCh() stays non-nil even before any watcher is synced so dynamic Sync() later delivers events.
	if set.HasWatchers() {
		t.Fatal("expected HasWatchers()==false before initial Sync")
	}
	ch := set.ChangeCh()
	if ch == nil {
		t.Fatal("expected non-nil ChangeCh even before watchers are synced")
	}

	// Initial Sync watches fileA (skipping fileB).
	set.Sync([]string{fileA, fileB}, fileB)
	if !set.HasWatchers() {
		t.Fatal("expected HasWatchers()==true after watching fileA")
	}
	st := set.Status()
	if !st.Polling || st.PollInterval != 150*time.Millisecond {
		t.Fatalf("unexpected external watcher status: %+v", st)
	}

	// Dynamic Sync swaps fileA out for fileB; modifying fileB triggers ChangeCh.
	set.Sync([]string{fileB}, "")
	if err := os.WriteFile(fileB, []byte("{\"id\":\"B-1\"}\n{\"id\":\"B-2\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dynamic Sync fileB change notification")
	}

	// Idempotent Stop cleans up all watchers.
	set.Stop()
	set.Stop()
	if got := set.Status(); got.Polling {
		t.Fatalf("expected stopped watcher set to report Polling=false, got %+v", got)
	}
}

func TestAttachDriftAlertsToTriage_MergesFullDriftAlertsIntoStaticExport(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	staleTime := now.AddDate(0, 0, -45)
	projectDir := t.TempDir()
	issues := []model.Issue{
		{
			ID: "BLK-ROOT", Title: "Root blocker", Status: model.StatusOpen, Priority: 3,
			IssueType: model.TypeTask, CreatedAt: staleTime, UpdatedAt: staleTime,
		},
		{
			ID: "DEP-1", Title: "Critical dependent 1", Status: model.StatusOpen, Priority: 0,
			IssueType: model.TypeBug, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "DEP-1", DependsOnID: "BLK-ROOT", Type: model.DepBlocks}},
		},
		{
			ID: "DEP-2", Title: "Critical dependent 2", Status: model.StatusOpen, Priority: 0,
			IssueType: model.TypeBug, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "DEP-2", DependsOnID: "BLK-ROOT", Type: model.DepBlocks}},
		},
		{
			ID: "DEP-3", Title: "Critical dependent 3", Status: model.StatusOpen, Priority: 1,
			IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "DEP-3", DependsOnID: "BLK-ROOT", Type: model.DepBlocks}},
		},
	}

	an := analysis.NewAnalyzer(issues)
	an.SetNow(now)
	stats := an.AnalyzeWithConfig(analysis.FullAnalysisConfig())
	triage := analysis.ComputeTriageWithOptionsAndTime(issues, analysis.TriageOptions{WaitForPhase2: true}, now)
	ctx := RobotContext{
		ProjectDir: projectDir,
		WorkDir:    projectDir,
		Issues:     issues,
		Readiness:  model.NewReadinessIndex(issues),
		EnvRobot:   true,
	}

	attachDriftAlertsToTriage(&triage, ctx, an, &stats, issues, false)

	seenTypes := make(map[string]bool)
	for _, a := range triage.Alerts {
		seenTypes[a.Type] = true
	}
	if !seenTypes["stale_issue"] {
		t.Fatalf("expected drift stale_issue alert merged into triage.Alerts, got %+v", triage.Alerts)
	}
	if !seenTypes["blocking_cascade"] && !seenTypes["high_impact_unblock"] {
		t.Fatalf("expected drift blocking_cascade or high_impact_unblock alert merged into triage.Alerts, got %+v", triage.Alerts)
	}

	// Idempotent deduplication: calling attachDriftAlertsToTriage twice must not duplicate alerts.
	countBefore := len(triage.Alerts)
	attachDriftAlertsToTriage(&triage, ctx, an, &stats, issues, false)
	if len(triage.Alerts) != countBefore {
		t.Fatalf("attachDriftAlertsToTriage duplicated alerts on second call: before=%d after=%d", countBefore, len(triage.Alerts))
	}

	// Distinct pairwise potential_duplicate alerts sharing IssueID (A->B and A->C) must BOTH be preserved.
	dupIssues := []model.Issue{
		{ID: "DUP-A", Title: "Fix OAuth login callback timeout error in production", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeBug, CreatedAt: now, UpdatedAt: now},
		{ID: "DUP-B", Title: "Fix OAuth login callback timeout error in production", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeBug, CreatedAt: now, UpdatedAt: now},
		{ID: "DUP-C", Title: "Fix OAuth login callback timeout error in production", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeBug, CreatedAt: now, UpdatedAt: now},
	}
	dupTriage := analysis.TriageResult{}
	dupCtx := RobotContext{
		ProjectDir: projectDir,
		WorkDir:    projectDir,
		Issues:     dupIssues,
		Readiness:  model.NewReadinessIndex(dupIssues),
		EnvRobot:   true,
	}
	attachDriftAlertsToTriage(&dupTriage, dupCtx, nil, nil, dupIssues, true)
	dupCount := 0
	for _, a := range dupTriage.Alerts {
		if a.Type == "potential_duplicate" && a.IssueID == "DUP-A" {
			dupCount++
		}
	}
	if dupCount < 2 {
		t.Fatalf("expected >=2 distinct potential_duplicate alerts for DUP-A (vs DUP-B and DUP-C), got %d: %+v", dupCount, dupTriage.Alerts)
	}

	// Built-in summary abandoned_claim listing multiple IssueIDs must deduplicate every ID
	// in IssueIDs against per-issue drift abandoned_claim alerts (not only IssueID).
	abandonedTime := now.AddDate(0, 0, -21)
	abIssues := []model.Issue{
		{ID: "AB-1", Title: "Abandoned one", Status: model.StatusInProgress, Priority: 1, Assignee: "alice", CreatedAt: abandonedTime, UpdatedAt: abandonedTime},
		{ID: "AB-2", Title: "Abandoned two", Status: model.StatusInProgress, Priority: 1, Assignee: "bob", CreatedAt: abandonedTime, UpdatedAt: abandonedTime},
	}
	abTriage := analysis.TriageResult{
		Alerts: []analysis.Alert{
			{
				Type:     "abandoned_claim",
				Severity: "warning",
				Message:  "2 in-progress issues have no activity for 14+ days",
				IssueID:  "AB-1",
				IssueIDs: []string{"AB-1", "AB-2"},
			},
		},
	}
	abCtx := RobotContext{
		ProjectDir: projectDir,
		WorkDir:    projectDir,
		Issues:     abIssues,
		Readiness:  model.NewReadinessIndex(abIssues),
		EnvRobot:   true,
	}
	attachDriftAlertsToTriage(&abTriage, abCtx, nil, nil, abIssues, true)
	abandonedCount := 0
	for _, a := range abTriage.Alerts {
		if a.Type == "abandoned_claim" {
			abandonedCount++
		}
	}
	if abandonedCount != 1 {
		t.Fatalf("expected IssueIDs deduplication to suppress duplicate per-issue abandoned_claim for AB-2, got %d alerts: %+v", abandonedCount, abTriage.Alerts)
	}
}

func TestExportPages_SprintsAndSuggestionsArtifactsAndMetaGating(t *testing.T) {
	exe := buildTestBinary(t)

	// Case 1: Workspace WITH .beads/sprints.jsonl AND duplicate-title issues (triggers hygiene suggestions).
	projWith := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projWith, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	issuesWith := strings.Join([]string{
		`{"id":"SP-1","title":"Fix OAuth login callback timeout failure in production","status":"open","priority":1,"issue_type":"bug","estimated_minutes":120,"created_at":"2026-10-01T12:00:00Z","updated_at":"2026-10-05T12:00:00Z"}`,
		`{"id":"SP-2","title":"Fix OAuth login callback timeout failure in production","status":"open","priority":1,"issue_type":"bug","estimated_minutes":180,"created_at":"2026-10-01T12:00:00Z","updated_at":"2026-10-05T12:00:00Z"}`,
		`{"id":"SP-3","title":"Shipped database index migration","status":"closed","priority":2,"issue_type":"task","closed_at":"2026-10-03T12:00:00Z","created_at":"2026-10-01T12:00:00Z","updated_at":"2026-10-03T12:00:00Z"}`,
	}, "\n") + "\n"
	sprintsJSONL := `{"id":"sprint-42","name":"Sprint 42","start_date":"2026-10-01T00:00:00Z","end_date":"2026-10-14T23:59:59Z","bead_ids":["SP-1","SP-2","SP-3"]}` + "\n"
	if err := os.WriteFile(filepath.Join(projWith, ".beads", "issues.jsonl"), []byte(issuesWith), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projWith, ".beads", "sprints.jsonl"), []byte(sprintsJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	outWith := filepath.Join(t.TempDir(), "bundle-with")
	t.Setenv("SOURCE_DATE_EPOCH", "1791201600") // 2026-10-05T12:00:00Z
	_, stderrWith, err := runCommandWithTimeout(t, projWith, exe, "--export-pages", outWith, "--pages-title", "Sprints & Hygiene")
	t.Setenv("SOURCE_DATE_EPOCH", "")
	if err != nil {
		t.Fatalf("--export-pages (with sprints/suggestions) failed: %v\nstderr=%s", err, stderrWith)
	}

	metaRaw, err := os.ReadFile(filepath.Join(outWith, "data", "meta.json"))
	if err != nil {
		t.Fatalf("read meta.json: %v", err)
	}
	var metaDoc struct {
		HasSprints     bool `json:"has_sprints"`
		HasSuggestions bool `json:"has_suggestions"`
	}
	if err := json.Unmarshal(metaRaw, &metaDoc); err != nil {
		t.Fatalf("unmarshal meta.json: %v", err)
	}
	if !metaDoc.HasSprints || !metaDoc.HasSuggestions {
		t.Fatalf("expected has_sprints=true and has_suggestions=true in meta.json, got %+v (%s)", metaDoc, string(metaRaw))
	}

	sprintsRaw, err := os.ReadFile(filepath.Join(outWith, "data", "sprints.json"))
	if err != nil {
		t.Fatalf("expected data/sprints.json to be written: %v", err)
	}
	var sprintsDoc struct {
		ActiveSprintID string `json:"active_sprint_id"`
		SprintCount    int    `json:"sprint_count"`
		Sprints        []struct {
			ID       string `json:"id"`
			Burndown struct {
				TotalIssues     int               `json:"total_issues"`
				CompletedIssues int               `json:"completed_issues"`
				DailyPoints     []json.RawMessage `json:"daily_points"`
				IdealLine       []json.RawMessage `json:"ideal_line"`
			} `json:"burndown"`
			Capacity *struct {
				TotalMinutes int     `json:"total_minutes"`
				Days1Agent   float64 `json:"days_1_agent"`
			} `json:"capacity"`
		} `json:"sprints"`
	}
	if err := json.Unmarshal(sprintsRaw, &sprintsDoc); err != nil {
		t.Fatalf("unmarshal sprints.json: %v\n%s", err, string(sprintsRaw))
	}
	if sprintsDoc.SprintCount != 1 || sprintsDoc.ActiveSprintID != "sprint-42" || len(sprintsDoc.Sprints) != 1 {
		t.Fatalf("unexpected sprints.json payload: %+v", sprintsDoc)
	}
	sp := sprintsDoc.Sprints[0]
	if sp.Burndown.TotalIssues != 3 || sp.Burndown.CompletedIssues != 1 || len(sp.Burndown.IdealLine) == 0 || len(sp.Burndown.DailyPoints) == 0 {
		t.Fatalf("expected snake_case burndown fields populated in sprints.json, got %+v\nraw=%s", sp.Burndown, string(sprintsRaw))
	}
	// With Phase 2 GraphStats wired (depth=1 -> 1.1x complexity), 120m + 180m = 132m + 198m = 330m (matching TUI & --robot-capacity).
	if sp.Capacity == nil || sp.Capacity.TotalMinutes != 330 || sp.Capacity.Days1Agent <= 0 {
		t.Fatalf("expected Phase-2 depth-adjusted Graham capacity bounds (330m), got %+v", sp.Capacity)
	}

	sugRaw, err := os.ReadFile(filepath.Join(outWith, "data", "suggestions.json"))
	if err != nil {
		t.Fatalf("expected data/suggestions.json to be written: %v", err)
	}
	if !strings.Contains(string(sugRaw), `"potential_duplicate"`) {
		t.Fatalf("expected data/suggestions.json to contain potential_duplicate suggestion:\n%s", string(sugRaw))
	}

	swRaw, err := os.ReadFile(filepath.Join(outWith, "coi-serviceworker.js"))
	if err != nil {
		t.Fatalf("read coi-serviceworker.js: %v", err)
	}
	if !strings.Contains(string(swRaw), "data/sprints.json") || !strings.Contains(string(swRaw), "data/suggestions.json") {
		t.Fatalf("expected coi-serviceworker.js OFFLINE_ASSETS to cache data/sprints.json and data/suggestions.json")
	}

	// Case 2: Minimal workspace WITHOUT sprints and WITHOUT hygiene triggers -> flags false and files absent.
	projWithout := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projWithout, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projWithout, ".beads", "issues.jsonl"),
		[]byte(`{"id":"SOLO-1","title":"Standalone clean item","status":"open","priority":2,"issue_type":"task","created_at":"2026-10-01T12:00:00Z","updated_at":"2026-10-05T12:00:00Z"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outWithout := filepath.Join(t.TempDir(), "bundle-without")
	if _, stderrWithout, err := runCommandWithTimeout(t, projWithout, exe, "--export-pages", outWithout, "--pages-title", "Clean Minimal"); err != nil {
		t.Fatalf("--export-pages (minimal) failed: %v\nstderr=%s", err, stderrWithout)
	}
	metaWithoutRaw, err := os.ReadFile(filepath.Join(outWithout, "data", "meta.json"))
	if err != nil {
		t.Fatalf("read minimal meta.json: %v", err)
	}
	var metaWithout struct {
		HasSprints     bool `json:"has_sprints"`
		HasSuggestions bool `json:"has_suggestions"`
	}
	if err := json.Unmarshal(metaWithoutRaw, &metaWithout); err != nil {
		t.Fatalf("unmarshal minimal meta.json: %v", err)
	}
	if metaWithout.HasSprints || metaWithout.HasSuggestions {
		t.Fatalf("expected minimal export has_sprints=false and has_suggestions=false, got %+v", metaWithout)
	}
	if _, err := os.Stat(filepath.Join(outWithout, "data", "sprints.json")); !os.IsNotExist(err) {
		t.Fatalf("expected no data/sprints.json on minimal export, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(outWithout, "data", "suggestions.json")); !os.IsNotExist(err) {
		t.Fatalf("expected no data/suggestions.json on minimal export, err=%v", err)
	}

	// Case 3: Sprint whose beads are ALL filtered out (--pages-include-closed=false) must NOT emit ghost sprints.json.
	projClosedSprint := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projClosedSprint, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projClosedSprint, ".beads", "issues.jsonl"),
		[]byte(`{"id":"OPEN-1","title":"Unrelated open item","status":"open","priority":2,"issue_type":"task","created_at":"2026-10-01T12:00:00Z","updated_at":"2026-10-05T12:00:00Z"}`+"\n"+
			`{"id":"DONE-SP","title":"Finished sprint bead","status":"closed","priority":1,"issue_type":"task","closed_at":"2026-10-04T12:00:00Z","created_at":"2026-10-01T12:00:00Z","updated_at":"2026-10-04T12:00:00Z"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projClosedSprint, ".beads", "sprints.jsonl"),
		[]byte(`{"id":"sp-closed","name":"Closed Sprint","start_date":"2026-10-01T00:00:00Z","end_date":"2026-10-10T00:00:00Z","bead_ids":["DONE-SP"]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outClosedFiltered := filepath.Join(t.TempDir(), "bundle-filtered-sprints")
	if _, stderrFilt, err := runCommandWithTimeout(t, projClosedSprint, exe, "--export-pages", outClosedFiltered, "--pages-include-closed=false"); err != nil {
		t.Fatalf("--export-pages (--pages-include-closed=false) failed: %v\nstderr=%s", err, stderrFilt)
	}
	metaFiltRaw, err := os.ReadFile(filepath.Join(outClosedFiltered, "data", "meta.json"))
	if err != nil {
		t.Fatalf("read filtered meta.json: %v", err)
	}
	var metaFilt struct {
		HasSprints bool `json:"has_sprints"`
	}
	if err := json.Unmarshal(metaFiltRaw, &metaFilt); err != nil {
		t.Fatalf("unmarshal filtered meta.json: %v", err)
	}
	if metaFilt.HasSprints {
		t.Fatalf("expected filtered-out sprint export has_sprints=false, got %s", string(metaFiltRaw))
	}
	if _, err := os.Stat(filepath.Join(outClosedFiltered, "data", "sprints.json")); !os.IsNotExist(err) {
		t.Fatalf("expected no ghost data/sprints.json when all sprint beads are filtered out, err=%v", err)
	}
}

func TestWave26_ExportPages_Labels_Forecast_ETA_HistoryScope_AndSprintCapacity(t *testing.T) {
	exe := buildTestBinary(t)

	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	issuesJSONL := strings.Join([]string{
		`{"id":"W26-ROOT","title":"Core auth foundation","status":"open","priority":3,"issue_type":"feature","labels":["backend","auth"],"estimated_minutes":120,"created_at":"2026-09-01T12:00:00Z","updated_at":"2026-09-02T12:00:00Z"}`,
		`{"id":"W26-MID","title":"Session middleware","status":"open","priority":1,"issue_type":"task","labels":["backend"],"estimated_minutes":90,"dependencies":[{"issue_id":"W26-MID","depends_on_id":"W26-ROOT","type":"blocks"}],"created_at":"2026-09-02T12:00:00Z","updated_at":"2026-10-10T12:00:00Z"}`,
		`{"id":"W26-UI","title":"Login screen polish","status":"open","priority":1,"issue_type":"feature","labels":["frontend"],"estimated_minutes":60,"dependencies":[{"issue_id":"W26-UI","depends_on_id":"W26-MID","type":"blocks"}],"created_at":"2026-09-03T12:00:00Z","updated_at":"2026-10-12T12:00:00Z"}`,
		`{"id":"W26-CLOSED","title":"Closed migration work","status":"closed","priority":2,"issue_type":"task","labels":["backend","legacy-only"],"estimated_minutes":180,"created_at":"2026-09-25T12:00:00Z","updated_at":"2026-10-11T12:00:00Z","closed_at":"2026-10-11T12:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(proj, ".beads", "issues.jsonl"), []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	sprintJSONL := `{"id":"sp-w26","name":"Wave 26 Sprint","start_date":"2026-10-01T00:00:00Z","end_date":"2026-10-20T00:00:00Z","bead_ids":["W26-ROOT","W26-MID","W26-CLOSED"]}` + "\n"
	if err := os.WriteFile(filepath.Join(proj, ".beads", "sprints.jsonl"), []byte(sprintJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	// Initialize a small git repo with commits referencing both open and closed beads (tests A9-1 history scoping).
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = proj
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("add", ".")
	runGit("commit", "-m", "feat(W26-ROOT): seed open bead")
	if err := os.WriteFile(filepath.Join(proj, "closed.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "closed.txt")
	runGit("commit", "-m", "fix(W26-CLOSED): finish closed bead")

	// Export with --pages-include-closed=false and --pages-include-history=true.
	outOpen := filepath.Join(t.TempDir(), "bundle-open")
	if _, stderrOut, err := runCommandWithTimeout(t, proj, exe,
		"--export-pages", outOpen,
		"--pages-include-closed=false",
		"--pages-include-history=true",
		"--pages-title", "Wave 26 Open",
	); err != nil {
		t.Fatalf("--export-pages failed: %v\nstderr=%s", err, stderrOut)
	}

	// Verify meta.json records has_labels=true, has_forecast=true, has_sprints=true, has_history=true.
	metaRaw, err := os.ReadFile(filepath.Join(outOpen, "data", "meta.json"))
	if err != nil {
		t.Fatalf("read meta.json: %v", err)
	}
	var meta struct {
		HasSprints  bool `json:"has_sprints"`
		HasHistory  bool `json:"has_history"`
		HasLabels   bool `json:"has_labels"`
		HasForecast bool `json:"has_forecast"`
	}
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		t.Fatalf("unmarshal meta.json: %v", err)
	}
	if !meta.HasLabels || !meta.HasForecast || !meta.HasSprints || !meta.HasHistory {
		t.Fatalf("expected all optional export flags true, got %+v (%s)", meta, string(metaRaw))
	}

	// A9-1: history.json must NOT leak excluded closed bead W26-CLOSED.
	histRaw, err := os.ReadFile(filepath.Join(outOpen, "data", "history.json"))
	if err != nil {
		t.Fatalf("read history.json: %v", err)
	}
	var histDoc struct {
		Histories map[string]json.RawMessage `json:"histories"`
	}
	if err := json.Unmarshal(histRaw, &histDoc); err != nil {
		t.Fatalf("unmarshal history.json: %v", err)
	}
	if _, leaked := histDoc.Histories["W26-CLOSED"]; leaked {
		t.Fatalf("A9-1 regression: excluded closed bead W26-CLOSED leaked into data/history.json")
	}

	// Gap W26-2: labels.json must include backend/frontend/auth, preserve cross-label flow backend->frontend,
	// and omit closed-only label "legacy-only" so every clickable label resolves in #/issues.
	labelsRaw, err := os.ReadFile(filepath.Join(outOpen, "data", "labels.json"))
	if err != nil {
		t.Fatalf("read labels.json: %v", err)
	}
	var labelsDoc struct {
		TotalLabels int `json:"total_labels"`
		Labels      []struct {
			Label            string `json:"label"`
			ClosedLast30Days int    `json:"closed_last_30_days"`
		} `json:"labels"`
		Flow struct {
			TotalCrossLabelDeps int `json:"total_cross_label_deps"`
		} `json:"flow"`
	}
	if err := json.Unmarshal(labelsRaw, &labelsDoc); err != nil {
		t.Fatalf("unmarshal labels.json: %v", err)
	}
	foundBackend, foundLegacyOnly := false, false
	for _, l := range labelsDoc.Labels {
		if l.Label == "backend" {
			foundBackend = true
		}
		if l.Label == "legacy-only" {
			foundLegacyOnly = true
		}
	}
	if !foundBackend || foundLegacyOnly {
		t.Fatalf("labels.json scoping error: foundBackend=%v foundLegacyOnly=%v labels=%+v", foundBackend, foundLegacyOnly, labelsDoc.Labels)
	}
	if labelsDoc.Flow.TotalCrossLabelDeps < 1 {
		t.Fatalf("expected cross-label flow deps >= 1 (backend -> frontend), got %+v", labelsDoc.Flow)
	}

	// Gap W26-4: forecast.json must emit global_capacity even without sprints, and SQLite issue_overview_mv must carry eta_days/eta_date.
	forecastRaw, err := os.ReadFile(filepath.Join(outOpen, "data", "forecast.json"))
	if err != nil {
		t.Fatalf("read forecast.json: %v", err)
	}
	var forecastDoc struct {
		GlobalCapacity *struct {
			OpenCount           int     `json:"open_count"`
			TotalMinutes        int     `json:"total_minutes"`
			CriticalPathMinutes int     `json:"critical_path_minutes"`
			Days1Agent          float64 `json:"days_1_agent"`
		} `json:"global_capacity"`
	}
	if err := json.Unmarshal(forecastRaw, &forecastDoc); err != nil {
		t.Fatalf("unmarshal forecast.json: %v", err)
	}
	if forecastDoc.GlobalCapacity == nil || forecastDoc.GlobalCapacity.OpenCount != 3 || forecastDoc.GlobalCapacity.Days1Agent <= 0 {
		t.Fatalf("unexpected global_capacity in forecast.json: %+v", forecastDoc.GlobalCapacity)
	}

	// A9-2: compare sprint capacity under --pages-include-closed=false vs --pages-include-closed=true -> identical Days1Agent.
	outAll := filepath.Join(t.TempDir(), "bundle-all")
	if _, stderrAll, err := runCommandWithTimeout(t, proj, exe, "--export-pages", outAll, "--pages-include-closed=true"); err != nil {
		t.Fatalf("--export-pages (all) failed: %v\nstderr=%s", err, stderrAll)
	}
	readSprintDays := func(bundleDir string) float64 {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(bundleDir, "data", "sprints.json"))
		if err != nil {
			t.Fatalf("read sprints.json in %s: %v", bundleDir, err)
		}
		var doc struct {
			Sprints []struct {
				Capacity *struct {
					Days1Agent float64 `json:"days_1_agent"`
				} `json:"capacity"`
			} `json:"sprints"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Sprints) == 0 || doc.Sprints[0].Capacity == nil {
			t.Fatalf("invalid sprints.json in %s: %v", bundleDir, err)
		}
		return doc.Sprints[0].Capacity.Days1Agent
	}
	daysOpenOnly := readSprintDays(outOpen)
	daysAll := readSprintDays(outAll)
	if math.Abs(daysOpenOnly-daysAll) > 1e-6 {
		t.Fatalf("A9-2 regression: --pages-include-closed=false sprint Days1Agent=%.4f drifted from full export %.4f", daysOpenOnly, daysAll)
	}

	// Verify SQLite issue_overview_mv has non-null eta_days/eta_date for open issues and NULL for closed issues.
	db, err := sql.Open("sqlite", filepath.Join(outAll, "beads.sqlite3"))
	if err != nil {
		t.Fatalf("open beads.sqlite3: %v", err)
	}
	defer db.Close()
	var openETADays sql.NullFloat64
	var openETADate sql.NullString
	if err := db.QueryRow(`SELECT eta_days, eta_date FROM issue_overview_mv WHERE id = 'W26-ROOT'`).Scan(&openETADays, &openETADate); err != nil {
		t.Fatalf("query open issue ETA: %v", err)
	}
	if !openETADays.Valid || openETADays.Float64 <= 0 || !openETADate.Valid || openETADate.String == "" {
		t.Fatalf("expected valid ETA for open W26-ROOT, got days=%+v date=%+v", openETADays, openETADate)
	}
	var closedETADays sql.NullFloat64
	if err := db.QueryRow(`SELECT eta_days FROM issue_overview_mv WHERE id = 'W26-CLOSED'`).Scan(&closedETADays); err != nil {
		t.Fatalf("query closed issue ETA: %v", err)
	}
	if closedETADays.Valid {
		t.Fatalf("expected NULL eta_days for closed W26-CLOSED, got %+v", closedETADays)
	}
}

func TestWave26_DriftAlertsParity_PriorityBrief_AgentBrief_AndExportGraph(t *testing.T) {
	exe := buildTestBinary(t)
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Very stale open issue triggers pkg/drift stale_issue alert cleanly.
	issuesJSONL := strings.Join([]string{
		`{"id":"DRIFT-1","title":"Very stale foundation task","status":"open","priority":1,"issue_type":"task","labels":["core"],"created_at":"2024-01-01T00:00:00Z","updated_at":"2024-01-02T00:00:00Z"}`,
		`{"id":"DRIFT-2","title":"Downstream task","status":"open","priority":2,"issue_type":"task","labels":["ui"],"dependencies":[{"issue_id":"DRIFT-2","depends_on_id":"DRIFT-1","type":"blocks"}],"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-01T00:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(proj, ".beads", "issues.jsonl"), []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. --agent-brief must include pkg/drift alerts AND track/label groupings in triage.json.
	briefDir := filepath.Join(t.TempDir(), "agent-brief")
	if _, stderrOut, err := runCommandWithTimeout(t, proj, exe, "--agent-brief", briefDir); err != nil {
		t.Fatalf("--agent-brief failed: %v\nstderr=%s", err, stderrOut)
	}
	triageRaw, err := os.ReadFile(filepath.Join(briefDir, "triage.json"))
	if err != nil {
		t.Fatalf("read agent-brief triage.json: %v", err)
	}
	var briefTriage struct {
		Alerts []struct {
			Type    string `json:"type"`
			IssueID string `json:"issue_id"`
		} `json:"alerts"`
		RecommendationsByTrack []json.RawMessage `json:"recommendations_by_track"`
		RecommendationsByLabel []json.RawMessage `json:"recommendations_by_label"`
	}
	if err := json.Unmarshal(triageRaw, &briefTriage); err != nil {
		t.Fatalf("unmarshal agent-brief triage.json: %v", err)
	}
	hasStaleAlert := false
	for _, a := range briefTriage.Alerts {
		if a.Type == "stale_issue" && a.IssueID == "DRIFT-1" {
			hasStaleAlert = true
			break
		}
	}
	if !hasStaleAlert {
		t.Fatalf("Gap W26-1 regression: --agent-brief triage.json missing pkg/drift stale_issue alert for DRIFT-1: %+v", briefTriage.Alerts)
	}
	if len(briefTriage.RecommendationsByTrack) == 0 || len(briefTriage.RecommendationsByLabel) == 0 {
		t.Fatalf("Gap W26-1 regression: --agent-brief triage.json missing track/label groupings: tracks=%d labels=%d",
			len(briefTriage.RecommendationsByTrack), len(briefTriage.RecommendationsByLabel))
	}

	// 2. --export-graph *.html must include pkg/drift stale_issue alert in DATA.triage.alerts.
	htmlPath := filepath.Join(t.TempDir(), "drift_graph.html")
	if _, stderrOut, err := runCommandWithTimeout(t, proj, exe, "--export-graph", htmlPath); err != nil {
		t.Fatalf("--export-graph html failed: %v\nstderr=%s", err, stderrOut)
	}
	htmlBytes, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatalf("read exported html: %v", err)
	}
	if !strings.Contains(string(htmlBytes), `"type":"stale_issue"`) || !strings.Contains(string(htmlBytes), `"DRIFT-1"`) {
		t.Fatalf("Gap W26-1 regression: --export-graph HTML missing pkg/drift stale_issue alert for DRIFT-1")
	}

	// 3. --priority-brief must succeed and carry pkg/drift alerts under "## ⚠️ Alerts" (non-tautological).
	mdPath := filepath.Join(t.TempDir(), "priority_brief.md")
	if _, stderrOut, err := runCommandWithTimeout(t, proj, exe, "--priority-brief", mdPath); err != nil {
		t.Fatalf("--priority-brief failed: %v\nstderr=%s", err, stderrOut)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read priority_brief.md: %v", err)
	}
	mdStr := string(mdBytes)
	if !strings.Contains(mdStr, "## ⚠️ Alerts") || (!strings.Contains(mdStr, "stale_issue") && !strings.Contains(mdStr, `stale\_issue`)) || (!strings.Contains(mdStr, "DRIFT-1") && !strings.Contains(mdStr, `DRIFT\-1`)) {
		t.Fatalf("Gap W26-1 regression: --priority-brief missing pkg/drift Alerts section / stale_issue for DRIFT-1:\n%s", mdStr)
	}
}

func TestWave27_Pass11ExportFixes_Hotspots_Cascades_And_ExecutiveBriefs(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	est := 60
	closedRecent := now.Add(-2 * 24 * time.Hour)

	// 1. A11-3 + A11-4 + A11-10 + W27-4:
	// - Excluded issue IDs must NOT leak into data/labels.json flow.dependencies.
	// - FlowScore/Health stay consistent with filtered deps.
	// - WeeklyClosed sparkline & Cascades are populated cleanly.
	// - Templates & pinned issues are excluded from forecast/sprint Graham capacity bounds.
	allIssues := []model.Issue{
		{ID: "L-DB-ROOT", Title: "DB root blocked", Status: model.StatusBlocked, Priority: 0, IssueType: model.TypeTask, Labels: []string{"db"}, EstimatedMinutes: &est, CreatedAt: now.Add(-14 * 24 * time.Hour), UpdatedAt: now},
		{ID: "L-BE-1", Title: "Backend root", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask, Labels: []string{"backend"}, EstimatedMinutes: &est, CreatedAt: now.Add(-14 * 24 * time.Hour), UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "L-BE-1", DependsOnID: "L-DB-ROOT", Type: model.DepBlocks}}},
		{ID: "L-FE-1", Title: "Frontend blocked by backend", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Labels: []string{"frontend"}, EstimatedMinutes: &est, CreatedAt: now.Add(-14 * 24 * time.Hour), UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "L-FE-1", DependsOnID: "L-BE-1", Type: model.DepBlocks}}},
		{ID: "L-FE-HIDDEN", Title: "Excluded frontend issue", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, Labels: []string{"frontend"}, EstimatedMinutes: &est, CreatedAt: now.Add(-14 * 24 * time.Hour), UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "L-FE-HIDDEN", DependsOnID: "L-BE-1", Type: model.DepBlocks}}},
		{ID: "L-BE-DONE", Title: "Closed backend item", Status: model.StatusClosed, Priority: 2, IssueType: model.TypeTask, Labels: []string{"backend"}, EstimatedMinutes: &est, CreatedAt: now.Add(-10 * 24 * time.Hour), UpdatedAt: closedRecent, ClosedAt: &closedRecent},
		{ID: "L-TMPL", Title: "Template issue", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, IsTemplate: true, EstimatedMinutes: &est, CreatedAt: now, UpdatedAt: now},
		{ID: "L-PIN", Title: "Pinned issue", Status: model.StatusPinned, Priority: 2, IssueType: model.TypeTask, Pinned: true, EstimatedMinutes: &est, CreatedAt: now, UpdatedAt: now},
	}
	exportIssues := []model.Issue{allIssues[0], allIssues[1], allIssues[2], allIssues[5], allIssues[6]} // omits L-FE-HIDDEN & L-BE-DONE
	candIDs := map[string]bool{"L-DB-ROOT": true, "L-BE-1": true, "L-FE-1": true, "L-TMPL": true, "L-PIN": true}
	ctx := RobotContext{
		Issues:                 exportIssues,
		FullIssues:             allIssues,
		PreRecipeIssues:        allIssues,
		RecipeVelocityIssues:   allIssues,
		HasRecipeVelocityScope: true,
		CandidateIDs:           candIDs,
		Readiness:              model.NewReadinessIndex(allIssues),
		AsOfCommitTime:         now,
	}

	rawLabels, labelCount, err := buildExportLabelsPayload(ctx, exportIssues, nil, "hash-w27", now)
	if err != nil || labelCount < 3 {
		t.Fatalf("buildExportLabelsPayload failed: count=%d err=%v", labelCount, err)
	}
	if strings.Contains(string(rawLabels), "L-FE-HIDDEN") {
		t.Fatalf("A11-3 regression: data/labels.json leaked excluded issue ID L-FE-HIDDEN:\n%s", string(rawLabels))
	}
	var parsedLabels struct {
		Labels []struct {
			Label        string `json:"label"`
			WeeklyClosed []int  `json:"weekly_closed"`
			Flow         struct {
				IncomingDeps      int `json:"incoming_deps"`
				BlockedByExternal int `json:"blocked_by_external"`
				BlockingExternal  int `json:"blocking_external"`
				FlowScore         int `json:"flow_score"`
			} `json:"flow"`
		} `json:"labels"`
		Flow struct {
			FlowMatrix          [][]int `json:"flow_matrix"`
			TotalCrossLabelDeps int     `json:"total_cross_label_deps"`
		} `json:"flow"`
		Cascades []struct {
			SourceLabel    string   `json:"source_label"`
			AffectedLabels []string `json:"affected_labels"`
			TotalImpact    int      `json:"total_impact"`
		} `json:"cascades"`
	}
	if err := json.Unmarshal(rawLabels, &parsedLabels); err != nil {
		t.Fatalf("unmarshal labels payload: %v", err)
	}
	if parsedLabels.Flow.TotalCrossLabelDeps != 2 {
		t.Fatalf("A11-3 regression: expected 2 scoped cross-label deps (db->backend, backend->frontend), got %d", parsedLabels.Flow.TotalCrossLabelDeps)
	}
	if len(parsedLabels.Flow.FlowMatrix) != 3 {
		t.Fatalf("A12-1 regression: expected 3x3 FlowMatrix in data/labels.json, got %+v", parsedLabels.Flow.FlowMatrix)
	}
	foundDBCascade := false
	for _, cas := range parsedLabels.Cascades {
		if cas.SourceLabel == "db" && cas.TotalImpact > 0 {
			hasBE, hasFE := false, false
			for _, lbl := range cas.AffectedLabels {
				if lbl == "backend" {
					hasBE = true
				}
				if lbl == "frontend" {
					hasFE = true
				}
			}
			if hasBE && hasFE {
				foundDBCascade = true
				break
			}
		}
	}
	if !foundDBCascade {
		t.Fatalf("A12-1 regression: expected db -> [backend, frontend] blockage cascade in data/labels.json, got %+v", parsedLabels.Cascades)
	}
	foundBackendSpark := false
	for _, lbl := range parsedLabels.Labels {
		if lbl.Label == "backend" && len(lbl.WeeklyClosed) == 4 && lbl.WeeklyClosed[3] == 1 {
			foundBackendSpark = true
		}
		if lbl.Label == "frontend" && (lbl.Flow.IncomingDeps != 1 || lbl.Flow.BlockedByExternal != 1 || lbl.Flow.FlowScore != 95) {
			t.Fatalf("A11-3 regression: frontend Flow metrics inconsistent: %+v", lbl.Flow)
		}
	}
	if !foundBackendSpark {
		t.Fatalf("W27-4 regression: expected backend chronological 4-week sparkline ending with 1 closure (from VelocityIssues), got %+v", parsedLabels.Labels)
	}

	// Forecast payload excludes L-TMPL and L-PIN from global_capacity.open_count (L-DB-ROOT, L-BE-1, L-FE-1 = 3).
	rawForecast, _, err := buildExportForecastPayload(ctx, exportIssues, nil, "hash-w27", false, now)
	if err != nil {
		t.Fatalf("buildExportForecastPayload: %v", err)
	}
	var parsedForecast struct {
		GlobalCapacity struct {
			OpenCount    int `json:"open_count"`
			TotalMinutes int `json:"total_minutes"`
		} `json:"global_capacity"`
	}
	if err := json.Unmarshal(rawForecast, &parsedForecast); err != nil {
		t.Fatalf("unmarshal forecast payload: %v", err)
	}
	if parsedForecast.GlobalCapacity.OpenCount != 3 || parsedForecast.GlobalCapacity.TotalMinutes <= 0 || parsedForecast.GlobalCapacity.TotalMinutes >= 300 {
		t.Fatalf("A11-4 regression: forecast global_capacity included template/pinned issues: %+v (want open_count=3, total_minutes<300)", parsedForecast.GlobalCapacity)
	}
	// A13-1 + A14-10: positive control proving default buildExportForecastPayload (includeInactive=false)
	// suppresses misaligned blocked issues in priority_recommendations while includeInactive=true surfaces them.
	est60 := 60
	inactForecastIssues := []model.Issue{
		{ID: "F-ROOT", Title: "Root", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, EstimatedMinutes: &est60, CreatedAt: now, UpdatedAt: now},
		{ID: "F-BLK-HUB", Title: "Blocked hub P4", Status: model.StatusOpen, Priority: 4, IssueType: model.TypeTask, EstimatedMinutes: &est60, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "F-BLK-HUB", DependsOnID: "F-ROOT", Type: model.DepBlocks}}},
		{ID: "F-L1", Title: "P0 leaf 1", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeBug, EstimatedMinutes: &est60, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "F-L1", DependsOnID: "F-BLK-HUB", Type: model.DepBlocks}}},
		{ID: "F-L2", Title: "P0 leaf 2", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeBug, EstimatedMinutes: &est60, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "F-L2", DependsOnID: "F-BLK-HUB", Type: model.DepBlocks}}},
		{ID: "F-L3", Title: "P0 leaf 3", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeBug, EstimatedMinutes: &est60, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "F-L3", DependsOnID: "F-BLK-HUB", Type: model.DepBlocks}}},
		{ID: "F-L4", Title: "P0 leaf 4", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeBug, EstimatedMinutes: &est60, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "F-L4", DependsOnID: "F-BLK-HUB", Type: model.DepBlocks}}},
	}
	inactForecastCtx := RobotContext{
		Issues:     inactForecastIssues,
		FullIssues: inactForecastIssues,
		Readiness:  model.NewReadinessIndex(inactForecastIssues),
	}
	rawFDefault, _, err := buildExportForecastPayload(inactForecastCtx, inactForecastIssues, nil, "hash-a13-def", false, now)
	if err != nil {
		t.Fatalf("buildExportForecastPayload(default): %v", err)
	}
	rawFInact, _, err := buildExportForecastPayload(inactForecastCtx, inactForecastIssues, nil, "hash-a13-inact", true, now)
	if err != nil {
		t.Fatalf("buildExportForecastPayload(includeInactive=true): %v", err)
	}
	var parsedFDefault, parsedFInact struct {
		PriorityRecommendations []analysis.PriorityRecommendation `json:"priority_recommendations"`
	}
	if err := json.Unmarshal(rawFDefault, &parsedFDefault); err != nil {
		t.Fatalf("unmarshal default recs: %v", err)
	}
	if err := json.Unmarshal(rawFInact, &parsedFInact); err != nil {
		t.Fatalf("unmarshal inactive recs: %v", err)
	}
	for _, r := range parsedFDefault.PriorityRecommendations {
		if r.IssueID == "F-BLK-HUB" {
			t.Fatalf("A13-1 regression: default forecast.json leaked blocked F-BLK-HUB in priority_recommendations")
		}
	}
	foundBlkHubInact := false
	for _, r := range parsedFInact.PriorityRecommendations {
		if r.IssueID == "F-BLK-HUB" {
			foundBlkHubInact = true
		}
	}
	if !foundBlkHubInact {
		t.Fatalf("A13-1 positive control failed: includeInactive=true must surface misaligned blocked F-BLK-HUB, got %+v", parsedFInact.PriorityRecommendations)
	}

	// A13-12: populatePriorityBriefExecutiveData with a 6-node cycle and maxResults=1 + CandidateIDs
	// must raise CycleBreakLimit >= totalEdges (6) so an in-scope edge ranked 5th/6th is still returned.
	sixCycleIssues := []model.Issue{
		{ID: "C-A", Title: "A", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now, Dependencies: []*model.Dependency{{IssueID: "C-A", DependsOnID: "C-B", Type: model.DepBlocks}}},
		{ID: "C-B", Title: "B", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now, Dependencies: []*model.Dependency{{IssueID: "C-B", DependsOnID: "C-C", Type: model.DepBlocks}}},
		{ID: "C-C", Title: "C", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now, Dependencies: []*model.Dependency{{IssueID: "C-C", DependsOnID: "C-D", Type: model.DepBlocks}}},
		{ID: "C-D", Title: "D", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now, Dependencies: []*model.Dependency{{IssueID: "C-D", DependsOnID: "C-E", Type: model.DepBlocks}}},
		{ID: "C-E", Title: "E", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now, Dependencies: []*model.Dependency{{IssueID: "C-E", DependsOnID: "C-F", Type: model.DepBlocks}}},
		{ID: "C-F", Title: "F", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now, Dependencies: []*model.Dependency{{IssueID: "C-F", DependsOnID: "C-A", Type: model.DepBlocks}}},
	}
	sixCfg := export.DefaultPriorityBriefConfig()
	populatePriorityBriefExecutiveData(&sixCfg, RobotContext{
		Issues:       sixCycleIssues,
		FullIssues:   sixCycleIssues,
		CandidateIDs: map[string]bool{"C-E": true, "C-F": true},
		Readiness:    model.NewReadinessIndex(sixCycleIssues),
	}, "", nil, nil, false, true, 1, now)
	if len(sixCfg.CycleBreaks) != 1 || sixCfg.CycleBreaks[0].EdgeFrom != "C-E" || sixCfg.CycleBreaks[0].EdgeTo != "C-F" {
		t.Fatalf("A13-12 regression: 6-node cycle with maxResults=1 & CandidateIDs={C-E,C-F} missed in-scope edge: %+v", sixCfg.CycleBreaks)
	}

	// 2. W27-1 + W27-5 CLI E2E: real temp git repo with shared-file hotspot + cycle ->
	//    --priority-brief, --agent-brief, --export-md, and generateHistoryForExportContext.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	proj := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = proj
		cmd.Env = append(sanitizedGitEnvForCLI(),
			"GIT_AUTHOR_DATE=2026-11-20T10:00:00Z",
			"GIT_COMMITTER_DATE=2026-11-20T10:00:00Z",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")
	if err := os.MkdirAll(filepath.Join(proj, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proj, "pkg", "core"), 0o755); err != nil {
		t.Fatal(err)
	}
	repoIssues := strings.Join([]string{
		`{"id":"HS-1","title":"Auth core","status":"open","priority":0,"issue_type":"task","estimated_minutes":60,"created_at":"2026-11-18T10:00:00Z","updated_at":"2026-11-20T10:00:00Z"}`,
		`{"id":"HS-2","title":"Auth middleware","status":"open","priority":1,"issue_type":"task","estimated_minutes":60,"dependencies":[{"issue_id":"HS-2","depends_on_id":"HS-1","type":"blocks"}],"created_at":"2026-11-18T10:00:00Z","updated_at":"2026-11-20T10:00:00Z"}`,
		`{"id":"CYC-1","title":"Cycle one","status":"open","priority":1,"issue_type":"bug","estimated_minutes":60,"dependencies":[{"issue_id":"CYC-1","depends_on_id":"CYC-2","type":"blocks"}],"created_at":"2026-11-18T10:00:00Z","updated_at":"2026-11-20T10:00:00Z"}`,
		`{"id":"CYC-2","title":"Cycle two","status":"open","priority":1,"issue_type":"bug","estimated_minutes":60,"dependencies":[{"issue_id":"CYC-2","depends_on_id":"CYC-1","type":"blocks"}],"created_at":"2026-11-18T10:00:00Z","updated_at":"2026-11-20T10:00:00Z"}`,
		`{"id":"HS-CLOSED","title":"Completed billing feature","status":"closed","closed_at":"2026-11-19T10:00:00Z","priority":2,"issue_type":"task","estimated_minutes":60,"created_at":"2026-11-18T10:00:00Z","updated_at":"2026-11-19T10:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(proj, ".beads", "issues.jsonl"), []byte(repoIssues), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "pkg", "core", "shared.go"), []byte("package core\nconst V = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "pkg", "core", "companion.go"), []byte("package core\nconst C = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "feat: implement HS-1 core auth")
	if err := os.WriteFile(filepath.Join(proj, "pkg", "core", "closed_only.go"), []byte("package core\nconst Done = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "pkg/core/closed_only.go")
	runGit("commit", "-m", "feat: complete HS-CLOSED billing feature")
	if err := os.WriteFile(filepath.Join(proj, "pkg", "core", "shared.go"), []byte("package core\nconst V = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "pkg", "core", "companion.go"), []byte("package core\nconst C = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "pkg/core/shared.go", "pkg/core/companion.go")
	runGit("commit", "-m", "feat: wire HS-2 auth middleware")
	// Unlinked commit touching shared.go with action verb to exercise OrphanDetector in history.json (W28-4)
	if err := os.WriteFile(filepath.Join(proj, "pkg", "core", "shared.go"), []byte("package core\nconst V = 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "pkg/core/shared.go")
	runGit("commit", "-m", "fix: patch token check #42")

	loaded, err := loader.LoadIssuesFromFile(filepath.Join(proj, ".beads", "issues.jsonl"))
	if err != nil {
		t.Fatalf("load repo issues: %v", err)
	}
	hist, err := generateHistoryForExportContext(RobotContext{
		Issues:          loaded,
		ProjectDir:      proj,
		AsOfCommitTime:  now,
		SourceAuthority: &RobotSourceAuthority{State: "complete", ClaimSafe: true},
	})
	if err != nil {
		t.Fatalf("generateHistoryForExportContext: %v", err)
	}
	foundHotspot := false
	foundCoChanged := false
	for _, hs := range hist.FileHotspots {
		if hs.Path == "pkg/core/shared.go" && hs.OpenBeads == 2 && hs.TotalBeads >= 2 {
			foundHotspot = true
			for _, cf := range hs.CoChanged {
				if cf == "pkg/core/companion.go" {
					foundCoChanged = true
				}
			}
			break
		}
	}
	if !foundHotspot {
		t.Fatalf("W27-1 regression: history.json missing pkg/core/shared.go hotspot with 2 open beads: %+v", hist.FileHotspots)
	}
	if !foundCoChanged {
		t.Fatalf("W28-4 regression: history.json shared.go hotspot missing co_changed companion.go: %+v", hist.FileHotspots)
	}
	if len(hist.Clusters) == 0 || len(hist.Clusters[0].BeadIDs) < 2 {
		t.Fatalf("W28-4 regression: history.json missing multi-bead ImpactNetwork cluster: %+v", hist.Clusters)
	}
	if len(hist.Orphans) == 0 || hist.Orphans[0].ConfirmCommand == "" {
		t.Fatalf("W28-4 regression: history.json missing scoped OrphanDetector candidate with confirm_command: %+v", hist.Orphans)
	}
	// A14-5 / B14-1: Excluding closed beads (--pages-include-closed=false) must NOT falsely flag HS-CLOSED's commit as an orphan!
	var openOnly []model.Issue
	for _, iss := range loaded {
		if iss.Status != model.StatusClosed {
			openOnly = append(openOnly, iss)
		}
	}
	histOpenOnly, err := generateHistoryForExportContext(RobotContext{
		Issues:         openOnly,
		FullIssues:     loaded,
		ProjectDir:     proj,
		AsOfCommitTime: now,
	})
	if err != nil {
		t.Fatalf("generateHistoryForExportContext(openOnly): %v", err)
	}
	for _, orph := range histOpenOnly.Orphans {
		if strings.Contains(orph.Message, "HS-CLOSED") {
			t.Fatalf("A14-5/B14-1 regression: closed-bead commit falsely flagged as orphan when closed beads excluded: %+v", orph)
		}
	}
	// B14-2: --as-of / non-ClaimSafe exports must suppress ConfirmCommand.
	histAsOf, err := generateHistoryForExportContext(RobotContext{
		Issues:         loaded,
		FullIssues:     loaded,
		ProjectDir:     proj,
		AsOf:           "HEAD",
		AsOfCommitTime: now,
	})
	if err != nil {
		t.Fatalf("generateHistoryForExportContext(asOf): %v", err)
	}
	for _, orph := range histAsOf.Orphans {
		if orph.ConfirmCommand != "" {
			t.Fatalf("B14-2 regression: --as-of export must suppress ConfirmCommand, got %q", orph.ConfirmCommand)
		}
	}
	if h1 := hist.Histories["HS-1"]; h1 == nil || len(h1.Related) == 0 || h1.Related[0].BeadID != "HS-2" {
		t.Fatalf("W27-1 regression: history.json HS-1 missing Related link to HS-2: %+v", h1)
	}

	// CLI W27-5 + A13-3 + A13-14 + W28-6: --priority-brief (default & --robot-include-inactive),
	// --agent-brief rich bundle, --export-md (--export-include-graph=false!), and --robot-graph JSON metrics.
	exe := buildTestBinary(t)
	briefPath := filepath.Join(t.TempDir(), "exec_brief.md")
	if _, stderrOut, err := runCommandWithTimeout(t, proj, exe, "--priority-brief", briefPath); err != nil {
		t.Fatalf("--priority-brief failed: %v\nstderr=%s", err, stderrOut)
	}
	briefBytes, err := os.ReadFile(briefPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## ⚡ Global Backlog Capacity (Graham Bounds)", "## ↻ Cycle Break Suggestions"} {
		if !strings.Contains(string(briefBytes), want) {
			t.Fatalf("W27-5 regression: --priority-brief missing %q:\n%s", want, string(briefBytes))
		}
	}
	// Blocked issue HS-2 must never appear as a primary brief row (**HS-2**) without --robot-include-inactive.
	if strings.Contains(string(briefBytes), "**HS-2**") {
		t.Fatalf("W27-5 regression: default --priority-brief leaked blocked HS-2 as primary row:\n%s", string(briefBytes))
	}
	// A13-14 positive control: --priority-brief --robot-include-inactive DOES include blocked HS-2 diagnostics.
	inactBriefPath := filepath.Join(t.TempDir(), "exec_brief_inact.md")
	if _, stderrOut, err := runCommandWithTimeout(t, proj, exe, "--priority-brief", inactBriefPath, "--robot-include-inactive"); err != nil {
		t.Fatalf("--priority-brief --robot-include-inactive failed: %v\nstderr=%s", err, stderrOut)
	}
	inactBriefBytes, err := os.ReadFile(inactBriefPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(inactBriefBytes), "**HS-2**") {
		t.Fatalf("A13-14 positive control failed: --priority-brief --robot-include-inactive should surface blocked HS-2:\n%s", string(inactBriefBytes))
	}

	// W28-6: --agent-brief bundle writes executive brief.md + forecast.json + updated meta.json + helpers.md.
	agentDir := filepath.Join(t.TempDir(), "agent-brief-w28")
	if _, stderrOut, err := runCommandWithTimeout(t, proj, exe, "--agent-brief", agentDir); err != nil {
		t.Fatalf("--agent-brief failed: %v\nstderr=%s", err, stderrOut)
	}
	agentBriefMD, err := os.ReadFile(filepath.Join(agentDir, "brief.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agentBriefMD), "## ⚡ Global Backlog Capacity (Graham Bounds)") || !strings.Contains(string(agentBriefMD), "## ↻ Cycle Break Suggestions") {
		t.Fatalf("A13-14/W28-6 regression: --agent-brief brief.md missing executive sections:\n%s", string(agentBriefMD))
	}
	if _, err := os.Stat(filepath.Join(agentDir, "forecast.json")); err != nil {
		t.Fatalf("W28-6 regression: --agent-brief missing forecast.json: %v", err)
	}
	metaBytes, err := os.ReadFile(filepath.Join(agentDir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(metaBytes), `"forecast.json"`) {
		t.Fatalf("W28-6 regression: --agent-brief meta.json missing forecast.json in files list:\n%s", string(metaBytes))
	}
	// A14-6: helpers.md jq queries must use exact JSON field names (blocked_count, total_impact, remaining_issues).
	helpersBytes, err := os.ReadFile(filepath.Join(agentDir, "helpers.md"))
	if err != nil {
		t.Fatal(err)
	}
	helpersStr := string(helpersBytes)
	for _, want := range []string{"blocked_count", "total_impact", ".burndown.remaining_issues"} {
		if !strings.Contains(helpersStr, want) {
			t.Fatalf("A14-6 regression: --agent-brief helpers.md missing exact JSON field %q:\n%s", want, helpersStr)
		}
	}
	for _, bad := range []string{"total_blocked", ".burndown.remaining}"} {
		if strings.Contains(helpersStr, bad) {
			t.Fatalf("A14-6 regression: --agent-brief helpers.md contains nonexistent JSON field %q:\n%s", bad, helpersStr)
		}
	}

	// A13-3: --export-md --export-include-graph=false MUST still emit ETA Forecast & Start Here (Root Blockers).
	mdOutPath := filepath.Join(t.TempDir(), "exec_report_nograph.md")
	if _, stderrOut, err := runCommandWithTimeout(t, proj, exe, "--export-md", mdOutPath, "--export-include-graph=false"); err != nil {
		t.Fatalf("--export-md --export-include-graph=false failed: %v\nstderr=%s", err, stderrOut)
	}
	mdOutBytes, err := os.ReadFile(mdOutPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| **ETA Forecast** |", "| **Start Here (Root Blockers)** | `HS-1` (P0) |"} {
		if !strings.Contains(string(mdOutBytes), want) {
			t.Fatalf("A13-3 regression: --export-md --export-include-graph=false missing %q:\n%s", want, string(mdOutBytes))
		}
	}

	// W28-6: --robot-graph --graph-format json emits enriched actionable & structural fields on nodes.
	graphJSONOut, stderrOut, err := runCommandWithTimeout(t, proj, exe, "--robot-graph", "--graph-format=json")
	if err != nil {
		t.Fatalf("--robot-graph --graph-format=json failed: %v\nstderr=%s", err, stderrOut)
	}
	var parsedGraph struct {
		Adjacency struct {
			Nodes []struct {
				ID         string `json:"id"`
				Actionable *bool  `json:"actionable"`
			} `json:"nodes"`
		} `json:"adjacency"`
	}
	if err := json.Unmarshal([]byte(graphJSONOut), &parsedGraph); err != nil {
		t.Fatalf("unmarshal --robot-graph json: %v\n%s", err, graphJSONOut)
	}
	actMap := map[string]bool{}
	for _, n := range parsedGraph.Adjacency.Nodes {
		if n.Actionable == nil {
			t.Fatalf("W28-6 regression: --robot-graph node %s missing actionable flag", n.ID)
		}
		actMap[n.ID] = *n.Actionable
	}
	if !actMap["HS-1"] || actMap["HS-2"] {
		t.Fatalf("W28-6 regression: expected HS-1 actionable=true, HS-2 actionable=false, got %+v", actMap)
	}
}

func TestWave29_Pass15AndGapClosures_CLI(t *testing.T) {
	exe := buildTestBinary(t)
	proj := t.TempDir()
	beadsDir := filepath.Join(proj, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatalf("mkdir .beads: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	closedAt := now.Add(-24 * time.Hour)
	est := 120
	issues := []model.Issue{
		{ID: "W29-A", Title: "Core Auth Service", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask, SourceRepo: "api", EstimatedMinutes: &est, Labels: []string{"auth"}, CreatedAt: now.Add(-72 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour)},
		{ID: "W29-B", Title: "Web Login Handler", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeFeature, SourceRepo: "web", EstimatedMinutes: &est, Labels: []string{"web"}, CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour), Dependencies: []*model.Dependency{{IssueID: "W29-B", DependsOnID: "W29-A", Type: model.DepBlocks}}},
		{ID: "W29-C", Title: "Audit Log Sink", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, SourceRepo: "api", EstimatedMinutes: &est, Labels: []string{"auth"}, CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now.Add(-1 * time.Hour)},
		{ID: "W29-DUP", Title: "Core Auth Service", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, SourceRepo: "api", CreatedAt: now.Add(-20 * time.Hour), UpdatedAt: now.Add(-1 * time.Hour)},
		{ID: "W29-DONE", Title: "Bootstrap Repo", Status: model.StatusClosed, Priority: 1, IssueType: model.TypeChore, SourceRepo: "api", CreatedAt: now.Add(-96 * time.Hour), UpdatedAt: closedAt, ClosedAt: &closedAt},
	}
	var buf strings.Builder
	for _, iss := range issues {
		raw, err := json.Marshal(iss)
		if err != nil {
			t.Fatalf("marshal %s: %v", iss.ID, err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(buf.String()), 0o644); err != nil {
		t.Fatalf("write issues.jsonl: %v", err)
	}

	// Initialize a real git repo with 1 commit so --as-of and --pages-include-history work.
	runGit := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = proj
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(proj, "auth.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write auth.go: %v", err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "feat(W29-A): initialize auth service")

	// 1. W29-5 & P17-8: --robot-check-dep safe edge, direct cycle, sequential compound cycle, self-loop, missing ID, already_exists, cross_repo, Origin writability, and --as-of command suppression.
	t.Run("W29-5_RobotCheckDep", func(t *testing.T) {
		// On a bare JSONL-only directory (no metadata.json / live tracker DB), P17-8 withholds br dep add.
		roOut, stderr, err := runCommandWithTimeout(t, proj, exe, "--robot-check-dep", "W29-C:W29-B")
		if err != nil {
			t.Fatalf("--robot-check-dep (JSONL-only) failed: %v\nstderr=%s", err, stderr)
		}
		var roResp struct {
			Results []struct {
				CanAdd  bool   `json:"can_add"`
				Command string `json:"command"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(roOut), &roResp); err != nil {
			t.Fatalf("unmarshal roResp: %v\n%s", err, roOut)
		}
		if len(roResp.Results) != 1 || !roResp.Results[0].CanAdd || roResp.Results[0].Command != "" {
			t.Fatalf("P17-8 regression: expected JSONL-only read-only dir to withhold command, got %+v", roResp.Results)
		}

		// With a live tracker metadata.json + beads.db + br executable, safe edge emits br dep add.
		liveProj := t.TempDir()
		liveBeads := filepath.Join(liveProj, ".beads")
		if err := os.MkdirAll(liveBeads, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(liveBeads, "metadata.json"), []byte(`{"database":"beads.db","jsonl_export":"issues.jsonl"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(liveBeads, "issues.jsonl"), []byte(buf.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		liveDB, err := sql.Open("sqlite", filepath.Join(liveBeads, "beads.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := liveDB.Exec(`
			CREATE TABLE issues (id TEXT PRIMARY KEY, title TEXT NOT NULL, description TEXT, status TEXT NOT NULL, priority INTEGER DEFAULT 3, issue_type TEXT DEFAULT 'task', source_repo TEXT, tombstone INTEGER DEFAULT 0);
			CREATE TABLE dependencies (issue_id TEXT NOT NULL, depends_on_id TEXT NOT NULL, type TEXT NOT NULL);
			INSERT INTO issues (id, title, status, priority, issue_type, source_repo) VALUES
				('W29-A', 'Core Auth Service', 'open', 0, 'task', 'api'),
				('W29-B', 'Web Login Handler', 'open', 1, 'feature', 'web'),
				('W29-C', 'Audit Log Sink', 'open', 2, 'task', 'api'),
				('W29-DUP', 'Core Auth Service', 'open', 1, 'task', 'api'),
				('W29-DONE', 'Bootstrap Repo', 'closed', 1, 'chore', 'api');
			INSERT INTO dependencies (issue_id, depends_on_id, type) VALUES ('W29-B', 'W29-A', 'blocks');
		`); err != nil {
			_ = liveDB.Close()
			t.Fatal(err)
		}
		_ = liveDB.Close()
		fakeBin := t.TempDir()
		if err := os.WriteFile(filepath.Join(fakeBin, "br"), []byte("#!/usr/bin/env bash\necho \"--db --json --no-auto-import --no-auto-flush --claim\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

		// Safe edge: W29-C -> W29-B (blocks actionable W29-C, cross-repo metadata within single live tracker, safe no cycle)
		out, stderr, err := runCommandWithTimeout(t, liveProj, exe, "--robot-check-dep", "W29-C:W29-B")
		if err != nil {
			t.Fatalf("--robot-check-dep safe edge failed: %v\nstderr=%s", err, stderr)
		}
		var safeResp struct {
			AllSafe      bool `json:"all_safe"`
			CheckedCount int  `json:"checked_count"`
			CycleCount   int  `json:"cycle_count"`
			Results      []struct {
				From                 string   `json:"from_id"`
				To                   string   `json:"to_id"`
				CanAdd               bool     `json:"can_add"`
				WouldCycle           bool     `json:"would_cycle"`
				WouldBlockActionable bool     `json:"would_block_actionable"`
				CrossRepo            bool     `json:"cross_repo"`
				Command              string   `json:"command"`
				CyclePath            []string `json:"cycle_path"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(out), &safeResp); err != nil {
			t.Fatalf("unmarshal safeResp: %v\n%s", err, out)
		}
		if !safeResp.AllSafe || safeResp.CheckedCount != 1 || safeResp.CycleCount != 0 || len(safeResp.Results) != 1 {
			t.Fatalf("unexpected safeResp summary: %+v", safeResp)
		}
		r0 := safeResp.Results[0]
		if r0.From != "W29-C" || r0.To != "W29-B" || !r0.CanAdd || r0.WouldCycle || !r0.WouldBlockActionable || !r0.CrossRepo || !strings.Contains(r0.Command, "br dep add") {
			t.Fatalf("unexpected safeResp[0]: %+v", r0)
		}

		// Direct cycle + sequential compound cycle + already_exists + self-loop + missing ID in one batch!
		// Existing edge: W29-B -> W29-A. Adding W29-A:W29-C is safe; then W29-C:W29-B creates compound cycle W29-A->W29-C->W29-B->W29-A!
		batchOut, stderr, err := runCommandWithTimeout(t, proj, exe, "--robot-check-dep", "W29-A:W29-C,W29-C:W29-B,W29-B:W29-A,W29-A:W29-A,W29-A:NO-SUCH-ID")
		if err != nil {
			t.Fatalf("--robot-check-dep batch failed: %v\nstderr=%s", err, stderr)
		}
		var batchResp struct {
			AllSafe      bool `json:"all_safe"`
			CheckedCount int  `json:"checked_count"`
			CycleCount   int  `json:"cycle_count"`
			Results      []struct {
				From          string   `json:"from_id"`
				To            string   `json:"to_id"`
				CanAdd        bool     `json:"can_add"`
				WouldCycle    bool     `json:"would_cycle"`
				AlreadyExists bool     `json:"already_exists"`
				MissingIDs    []string `json:"missing_ids"`
				CyclePath     []string `json:"cycle_path"`
				Command       string   `json:"command"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(batchOut), &batchResp); err != nil {
			t.Fatalf("unmarshal batchResp: %v\n%s", err, batchOut)
		}
		if batchResp.AllSafe || batchResp.CheckedCount != 5 || batchResp.CycleCount < 2 || len(batchResp.Results) != 5 {
			t.Fatalf("unexpected batchResp summary: %+v", batchResp)
		}
		if !batchResp.Results[0].CanAdd || batchResp.Results[0].WouldCycle {
			t.Fatalf("step 0 W29-A:W29-C should be safe: %+v", batchResp.Results[0])
		}
		if batchResp.Results[1].CanAdd || !batchResp.Results[1].WouldCycle || len(batchResp.Results[1].CyclePath) < 3 {
			t.Fatalf("step 1 W29-C:W29-B should catch compound cycle after step 0: %+v", batchResp.Results[1])
		}
		if !batchResp.Results[2].AlreadyExists || batchResp.Results[2].Command != "" {
			t.Fatalf("step 2 W29-B:W29-A should detect already_exists and omit command: %+v", batchResp.Results[2])
		}
		if batchResp.Results[3].CanAdd || !batchResp.Results[3].WouldCycle {
			t.Fatalf("step 3 W29-A:W29-A self-loop must fail cycle check: %+v", batchResp.Results[3])
		}
		if batchResp.Results[4].CanAdd || len(batchResp.Results[4].MissingIDs) != 1 || batchResp.Results[4].MissingIDs[0] != "NO-SUCH-ID" {
			t.Fatalf("step 4 missing ID check failed: %+v", batchResp.Results[4])
		}

		// Historical --as-of mode must suppress live mutation command.
		histOut, stderr, err := runCommandWithTimeout(t, proj, exe, "--robot-check-dep", "W29-C:W29-B", "--as-of", "HEAD")
		if err != nil {
			t.Fatalf("--robot-check-dep --as-of failed: %v\nstderr=%s", err, stderr)
		}
		if strings.Contains(histOut, `"command"`) {
			t.Fatalf("W29-5 regression: --as-of must suppress command field:\n%s", histOut)
		}

		// P16A-3: Sequential readiness updates across batch edges (W29-C:W29-B blocks W29-C, so second edge
		// W29-C:W29-DUP and duplicate W29-C:W29-B must NOT report would_block_actionable: true).
		seqOut, stderr, err := runCommandWithTimeout(t, proj, exe, "--robot-check-dep", "W29-C:W29-B,W29-C:W29-DUP,W29-C:W29-B")
		if err != nil {
			t.Fatalf("P16A-3 sequential check-dep failed: %v\nstderr=%s", err, stderr)
		}
		var seqResp struct {
			Results []struct {
				AlreadyExists        bool `json:"already_exists"`
				WouldBlockActionable bool `json:"would_block_actionable"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(seqOut), &seqResp); err != nil || len(seqResp.Results) != 3 {
			t.Fatalf("P16A-3 unmarshal failed: err=%v out=%s", err, seqOut)
		}
		if !seqResp.Results[0].WouldBlockActionable || seqResp.Results[1].WouldBlockActionable ||
			!seqResp.Results[2].AlreadyExists || seqResp.Results[2].WouldBlockActionable {
			t.Fatalf("P16A-3 regression: stale sequential readiness or already_exists contradiction: %+v", seqResp.Results)
		}

		// P16A-2: Scoped --label auth --robot-check-dep must STILL validate cycles against full graph
		// even when intermediate node W29-B lacks label "auth"!
		// Existing: W29-B(web) -> W29-A(auth). Check W29-A:W29-B under --label auth -> MUST detect cycle!
		lblOut, stderr, err := runCommandWithTimeout(t, proj, exe, "--label", "auth", "--robot-check-dep", "W29-A:W29-B")
		if err != nil {
			t.Fatalf("P16A-2 --label check-dep failed: %v\nstderr=%s", err, stderr)
		}
		var lblResp struct {
			AllSafe    bool `json:"all_safe"`
			CycleCount int  `json:"cycle_count"`
			Results    []struct {
				CanAdd     bool `json:"can_add"`
				WouldCycle bool `json:"would_cycle"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(lblOut), &lblResp); err != nil || len(lblResp.Results) != 1 {
			t.Fatalf("P16A-2 unmarshal failed: err=%v out=%s", err, lblOut)
		}
		if lblResp.AllSafe || lblResp.CycleCount != 1 || lblResp.Results[0].CanAdd || !lblResp.Results[0].WouldCycle {
			t.Fatalf("P16A-2 regression: --label auth missed cycle through non-auth intermediate W29-B: %+v", lblResp)
		}

		// P16A-9: Ergonomic subcommand alias `bv check-dep` is registered in agentIntentCommandNames and rewrites to --robot-check-dep.
		requireContainsString(t, agentIntentCommandNames(), "check-dep")
		rewritten := rewriteAgentIntentArgs([]string{"check-dep", "W29-C:W29-B"})
		if len(rewritten) < 2 || rewritten[0] != "--robot-check-dep" || rewritten[1] != "W29-C:W29-B" {
			t.Fatalf("P16A-9 regression: `bv check-dep` intent rewrite unexpected: args=%v", rewritten)
		}
	})

	// 2. W29-2 + A15-3 + A15-9: --agent-brief emits plan.json, drift.json, history.json (with --pages-include-history),
	// accurate meta.json files list, null-safe helpers.md jq recipes, and strips suggestions actions on --as-of!
	t.Run("W29-2_A15-3_A15-9_AgentBriefCompanions", func(t *testing.T) {
		briefDir := filepath.Join(t.TempDir(), "brief")
		out, stderr, err := runCommandWithTimeout(t, proj, exe, "--agent-brief", briefDir, "--pages-include-history")
		if err != nil {
			t.Fatalf("--agent-brief failed: %v\nstdout=%s\nstderr=%s", err, out, stderr)
		}
		for _, reqFile := range []string{"triage.json", "insights.json", "brief.md", "helpers.md", "plan.json", "drift.json", "history.json", "meta.json"} {
			if _, statErr := os.Stat(filepath.Join(briefDir, reqFile)); statErr != nil {
				t.Fatalf("W29-2 regression: --agent-brief missing %s: %v", reqFile, statErr)
			}
		}
		metaBytes, err := os.ReadFile(filepath.Join(briefDir, "meta.json"))
		if err != nil {
			t.Fatalf("read meta.json: %v", err)
		}
		var metaObj struct {
			Files []string `json:"files"`
		}
		if err := json.Unmarshal(metaBytes, &metaObj); err != nil {
			t.Fatalf("unmarshal meta.json: %v", err)
		}
		for _, want := range []string{"plan.json", "drift.json", "history.json", "meta.json"} {
			requireContainsString(t, metaObj.Files, want)
		}
		helpersBytes, err := os.ReadFile(filepath.Join(briefDir, "helpers.md"))
		if err != nil {
			t.Fatalf("read helpers.md: %v", err)
		}
		helpersStr := string(helpersBytes)
		for _, want := range []string{"(.plan.tracks // [])[]", "(.alerts // [])[]", "(.suggestions // [])[]", "(.file_hotspots // [])[:5]"} {
			if !strings.Contains(helpersStr, want) {
				t.Fatalf("A15-9/W29-2 regression: helpers.md missing null-safe jq recipe %q", want)
			}
		}

		// A15-3: Historical --as-of buildExportSuggestionsPayload strips ActionCommand and sets command=robot-suggest.
		histBriefDir := filepath.Join(t.TempDir(), "brief-asof")
		if _, stderr, err := runCommandWithTimeout(t, proj, exe, "--agent-brief", histBriefDir, "--as-of", "HEAD"); err != nil {
			t.Fatalf("--agent-brief --as-of failed: %v\nstderr=%s", err, stderr)
		}
		if suggBytes, readErr := os.ReadFile(filepath.Join(histBriefDir, "suggestions.json")); readErr == nil {
			var suggDoc struct {
				Stats struct {
					ActionableCount int `json:"actionable_count"`
				} `json:"stats"`
				Suggestions []struct {
					ActionCommand string         `json:"action_command"`
					Metadata      map[string]any `json:"metadata"`
				} `json:"suggestions"`
			}
			if err := json.Unmarshal(suggBytes, &suggDoc); err != nil {
				t.Fatalf("A15-3 unmarshal --as-of suggestions.json: %v\n%s", err, string(suggBytes))
			}
			if suggDoc.Stats.ActionableCount != 0 || len(suggDoc.Suggestions) == 0 {
				t.Fatalf("A15-3 regression: --as-of suggestions.json actionable_count=%d len=%d:\n%s", suggDoc.Stats.ActionableCount, len(suggDoc.Suggestions), string(suggBytes))
			}
			for _, s := range suggDoc.Suggestions {
				if s.ActionCommand != "" {
					t.Fatalf("A15-3 regression: --as-of suggestions.json leaked live action_command=%q:\n%s", s.ActionCommand, string(suggBytes))
				}
				if reason, _ := s.Metadata["action_unavailable_reason"].(string); reason == "" {
					t.Fatalf("A15-3 regression: --as-of suggestions.json missing action_unavailable_reason:\n%s", string(suggBytes))
				}
			}
		} else {
			t.Fatalf("A15-3 regression: expected --agent-brief --as-of to write suggestions.json: %v", readErr)
		}
	})

	// 3. W29-4 CLI HTML Report Parity: --export report.html --export-format html receives ETAContext & Analyzer.
	t.Run("W29-4_CLI_HTMLReportParity", func(t *testing.T) {
		htmlPath := filepath.Join(t.TempDir(), "report.html")
		_, stderr, err := runCommandWithTimeout(t, proj, exe, "--export", htmlPath, "--export-format", "html")
		if err != nil {
			t.Fatalf("--export report.html failed: %v\nstderr=%s", err, stderr)
		}
		raw, err := os.ReadFile(htmlPath)
		if err != nil {
			t.Fatalf("read report.html: %v", err)
		}
		htmlStr := string(raw)
		if !strings.Contains(htmlStr, "<th>ETA Forecast</th>") {
			t.Fatalf("W29-4 CLI regression: exported HTML report missing ETA Forecast row")
		}
		if !strings.Contains(htmlStr, "<th>Start Here (Root Blockers)</th>") {
			t.Fatalf("W29-4 CLI regression: exported HTML report missing Start Here (Root Blockers) row")
		}
	})

	// 4. A15-8: Symlinked project directory still resolves orphanStoreDirs cleanly (relative path match).
	t.Run("A15-8_SymlinkedOrphanStoreDirs", func(t *testing.T) {
		linkProj := filepath.Join(t.TempDir(), "proj_link")
		if err := os.Symlink(proj, linkProj); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		_, stderr, err := runCommandWithTimeout(t, linkProj, exe, "--robot-orphans")
		if err != nil {
			t.Fatalf("A15-8 regression: --robot-orphans in symlinked git root failed: %v\nstderr=%s", err, stderr)
		}
	})
}

func TestWave30_Pass17AndLabelAndExportIntelligence(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	// 1. P17-4 & P17-8: --robot-check-dep parent-child descendant readiness + Origin writability/tracker/LocalID gating.
	t.Run("P17-4_And_P17-8_CheckDepDescendantsAndOriginAuthority", func(t *testing.T) {
		future := now.Add(7 * 24 * time.Hour)
		issues := []model.Issue{
			// Deferred parent (NOT itself ready) with an open ready child via DepParentChild.
			{ID: "api-EPIC", Title: "Deferred container", Status: model.StatusDeferred, DeferUntil: &future, Priority: 1, IssueType: model.TypeEpic, SourceRepo: "api",
				Origin: &model.IssueOrigin{LocalID: "EPIC", Tracker: "br", WorkingDirectory: "/ws/api", TrackerDirectory: "/ws/api/.beads", Database: "/ws/api/.beads/beads.db"}},
			{ID: "api-CHILD", Title: "Ready child task", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, SourceRepo: "api",
				Dependencies: []*model.Dependency{{IssueID: "api-CHILD", DependsOnID: "api-EPIC", Type: model.DepParentChild}},
				Origin:       &model.IssueOrigin{LocalID: "CHILD", Tracker: "br", WorkingDirectory: "/ws/api", TrackerDirectory: "/ws/api/.beads", Database: "/ws/api/.beads/beads.db"}},
			{ID: "api-BLK", Title: "Open blocker", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, SourceRepo: "api",
				Origin: &model.IssueOrigin{LocalID: "BLK", Tracker: "br", WorkingDirectory: "/ws/api", TrackerDirectory: "/ws/api/.beads", Database: "/ws/api/.beads/beads.db"}},
			{ID: "api-RO", Title: "Read-only issue", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, SourceRepo: "api",
				Origin: &model.IssueOrigin{LocalID: "RO", Tracker: "br", WorkingDirectory: "/ws/api", TrackerDirectory: "/ws/api/.beads", Database: "/ws/api/.beads/beads.db", ReadOnlyReason: "stale snapshot"}},
			{ID: "web-OTHER", Title: "Other repo issue", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, SourceRepo: "web",
				Origin: &model.IssueOrigin{LocalID: "OTHER", Tracker: "br", WorkingDirectory: "/ws/web", TrackerDirectory: "/ws/web/.beads", Database: "/ws/web/.beads/beads.db"}},
		}

		runCheck := func(spec string) struct {
			Results []robotCheckDepEdgeResult `json:"results"`
		} {
			var buf bytes.Buffer
			ctx := RobotContext{
				Issues:          issues,
				FullIssues:      issues,
				SourceKind:      "workspace",
				SourceAuthority: &RobotSourceAuthority{ClaimSafe: true},
				Readiness:       model.NewReadinessIndex(issues),
				Stdout:          &buf,
				AsOfCommitTime:  now,
			}
			flagVal := spec
			if err := handleRobotCheckDep(ctx, phaseThreeRobotHandlerConfig{RobotCheckDepFlag: &flagVal}); err != nil {
				t.Fatalf("handleRobotCheckDep(%q): %v", spec, err)
			}
			var out struct {
				Results []robotCheckDepEdgeResult `json:"results"`
			}
			if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
				t.Fatalf("unmarshal check-dep(%q): %v", spec, err)
			}
			return out
		}

		// P17-4 + P17-8: api-EPIC -> api-BLK must mark would_block_actionable=true (via ready child api-CHILD)
		// and emit workspace-scoped local-ID command (NOT qualified api-EPIC/api-BLK).
		r1 := runCheck("api-EPIC:api-BLK")
		if len(r1.Results) != 1 || !r1.Results[0].CanAdd || !r1.Results[0].WouldBlockActionable {
			t.Fatalf("P17-4 regression: expected would_block_actionable=true for container with ready child, got %+v", r1.Results)
		}
		if !strings.Contains(r1.Results[0].Command, "cd -- /ws/api && br dep add EPIC BLK") {
			t.Fatalf("P17-8 regression: expected local-ID workspace command, got %q", r1.Results[0].Command)
		}

		// P17-8: ReadOnlyReason suppresses command.
		rRO := runCheck("api-RO:api-BLK")
		if len(rRO.Results) != 1 || rRO.Results[0].Command != "" {
			t.Fatalf("P17-8 regression: read-only endpoint emitted command %q", rRO.Results[0].Command)
		}

		// P17-8: Cross-repo / different tracker suppresses command.
		rCross := runCheck("api-CHILD:web-OTHER")
		if len(rCross.Results) != 1 || !rCross.Results[0].CrossRepo || rCross.Results[0].Command != "" {
			t.Fatalf("P17-8 regression: cross-repo endpoints emitted command=%q cross=%v", rCross.Results[0].Command, rCross.Results[0].CrossRepo)
		}
	})

	// 2. P17-6: Empty scoped export (0 visible issues while FullIssues non-empty) never leaks probable_bead_id.
	t.Run("P17-6_EmptyScopedHistoryExportNoLeak", func(t *testing.T) {
		proj := t.TempDir()
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = proj
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
				"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		runGit("init")
		beadsDir := filepath.Join(proj, ".beads")
		if err := os.MkdirAll(beadsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		beadsFile := filepath.Join(beadsDir, "issues.jsonl")
		if err := os.WriteFile(beadsFile, []byte(`{"id":"LEAK-1","title":"Secret auth token fix","status":"open","priority":1,"issue_type":"bug","labels":["secret"],"created_at":"2026-11-18T10:00:00Z","updated_at":"2026-11-18T10:00:00Z"}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", ".beads/issues.jsonl")
		runGit("commit", "-m", "init beads")
		if err := os.WriteFile(filepath.Join(proj, "auth.go"), []byte("package main\n// token fix\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", "auth.go")
		runGit("commit", "-m", "fix secret auth token handling")

		full := []model.Issue{{ID: "LEAK-1", Title: "Secret auth token fix", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeBug, Labels: []string{"secret"}, CreatedAt: now, UpdatedAt: now}}
		hist, err := generateHistoryForExportContext(RobotContext{
			Issues:          nil, // Empty filtered result!
			FullIssues:      full,
			LabelScope:      "nonexistent-label",
			ProjectDir:      proj,
			WorkDir:         proj,
			SourcePath:      beadsFile,
			SourceAuthority: &RobotSourceAuthority{ClaimSafe: true},
			AsOfCommitTime:  now,
		})
		if err != nil {
			t.Fatalf("generateHistoryForExportContext: %v", err)
		}
		for _, o := range hist.Orphans {
			if o.ProbableBeadID != "" || o.ConfirmCommand != "" {
				t.Fatalf("P17-6 regression: empty-scope history.json leaked out-of-scope probable_bead_id/confirm_command: %+v", o)
			}
		}
		if len(hist.Histories) != 0 {
			t.Fatalf("P17-6 regression: empty-scope history.json leaked histories: %+v", hist.Histories)
		}
	})

	// 3. W30-5: --robot-label-health co-occurrence & --label subgraph keystones + data/labels.json TopUnblocks & CooccurringLabels.
	t.Run("W30-5_LabelCooccurrenceSubgraphAndTopUnblocks", func(t *testing.T) {
		issues := []model.Issue{
			{ID: "L-1", Title: "DB schema lock", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Labels: []string{"db", "backend"}, CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: now},
			{ID: "L-2", Title: "API endpoint", Status: model.StatusBlocked, Priority: 1, IssueType: model.TypeTask, Labels: []string{"backend", "api"}, CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: now,
				Dependencies: []*model.Dependency{{IssueID: "L-2", DependsOnID: "L-1", Type: model.DepBlocks}}},
			{ID: "L-3", Title: "UI screen", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeFeature, Labels: []string{"frontend", "api"}, CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: now,
				Dependencies: []*model.Dependency{{IssueID: "L-3", DependsOnID: "L-2", Type: model.DepBlocks}}},
		}

		// (a) --robot-label-health --label backend emits cooccurrence + subgraph_pagerank + subgraph_critical_path.
		var buf bytes.Buffer
		ctx := RobotContext{
			Issues:         issues,
			FullIssues:     issues,
			LabelScope:     "backend",
			Readiness:      model.NewReadinessIndex(issues),
			Stdout:         &buf,
			AsOfCommitTime: now,
		}
		if err := handleRobotLabelHealth(ctx, phaseThreeRobotHandlerConfig{}); err != nil {
			t.Fatalf("handleRobotLabelHealth: %v", err)
		}
		var lhResp struct {
			Cooccurrence         map[string]map[string]int         `json:"cooccurrence"`
			SubgraphPageRank     *analysis.LabelPageRankResult     `json:"subgraph_pagerank"`
			SubgraphCriticalPath *analysis.LabelCriticalPathResult `json:"subgraph_critical_path"`
		}
		if err := json.Unmarshal(buf.Bytes(), &lhResp); err != nil {
			t.Fatalf("unmarshal label-health: %v", err)
		}
		if lhResp.Cooccurrence["backend"]["db"] != 1 || lhResp.Cooccurrence["backend"]["api"] != 1 {
			t.Fatalf("W30-5 regression: unexpected backend cooccurrence: %+v", lhResp.Cooccurrence)
		}
		if lhResp.SubgraphPageRank == nil || lhResp.SubgraphPageRank.Label != "backend" || len(lhResp.SubgraphPageRank.TopIssues) == 0 {
			t.Fatalf("W30-5 regression: missing subgraph_pagerank for --label backend: %+v", lhResp.SubgraphPageRank)
		}
		if lhResp.SubgraphCriticalPath == nil || lhResp.SubgraphCriticalPath.PathLength < 2 {
			t.Fatalf("W30-5 regression: missing subgraph_critical_path for --label backend: %+v", lhResp.SubgraphCriticalPath)
		}

		// (b) data/labels.json exposes scoped top_unblocks, cooccurring_labels, and top_core_issue_id.
		raw, _, err := buildExportLabelsPayload(RobotContext{
			Issues:         issues,
			FullIssues:     issues,
			Readiness:      model.NewReadinessIndex(issues),
			AsOfCommitTime: now,
		}, issues, nil, "", now)
		if err != nil {
			t.Fatalf("buildExportLabelsPayload: %v", err)
		}
		var doc exportLabelsDocument
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal labels.json: %v", err)
		}
		if len(doc.TopUnblocks) == 0 {
			t.Fatalf("W30-5 regression: labels.json missing top_unblocks: %+v", doc)
		}
		foundCooc, foundCore := false, false
		for _, lbl := range doc.Labels {
			if lbl.Label == "backend" {
				if len(lbl.CooccurringLabels) > 0 {
					foundCooc = true
				}
				if lbl.TopCoreIssueID != "" {
					foundCore = true
				}
			}
		}
		if !foundCooc || !foundCore {
			t.Fatalf("W30-5 regression: labels.json backend entry missing cooccurring_labels=%v or top_core_issue_id=%v", foundCooc, foundCore)
		}
	})
}

func TestPass18_CLIRegressions(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	t.Run("P18A-5_CheckDepClosedIntermediateParentStopsPropagation", func(t *testing.T) {
		issues := []model.Issue{
			{ID: "BLK", Title: "Existing blocker", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask},
			{ID: "GP", Title: "Grandparent", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeEpic,
				Dependencies: []*model.Dependency{{IssueID: "GP", DependsOnID: "BLK", Type: model.DepBlocks}}},
			{ID: "MID", Title: "Closed parent", Status: model.StatusClosed, Priority: 1, IssueType: model.TypeTask,
				Dependencies: []*model.Dependency{{IssueID: "MID", DependsOnID: "GP", Type: model.DepParentChild}}},
			{ID: "LEAF", Title: "Ready leaf under closed parent", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
				Dependencies: []*model.Dependency{{IssueID: "LEAF", DependsOnID: "MID", Type: model.DepParentChild}}},
			{ID: "TGT", Title: "New blocker target", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask},
		}
		var buf bytes.Buffer
		ctx := RobotContext{
			Issues:         issues,
			FullIssues:     issues,
			Readiness:      model.NewReadinessIndex(issues),
			Stdout:         &buf,
			AsOfCommitTime: now,
		}
		spec := "GP:TGT"
		if err := handleRobotCheckDep(ctx, phaseThreeRobotHandlerConfig{RobotCheckDepFlag: &spec}); err != nil {
			t.Fatalf("handleRobotCheckDep: %v", err)
		}
		var resp struct {
			Results []robotCheckDepEdgeResult `json:"results"`
		}
		if err := json.Unmarshal(buf.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal check-dep: %v", err)
		}
		if len(resp.Results) != 1 || resp.Results[0].WouldBlockActionable {
			t.Fatalf("P18A-5 regression: closed intermediate parent MID must stop parent-child readiness propagation, got %+v", resp.Results)
		}
	})

	t.Run("P18A-6_CheckDepStrictOriginEqualityAndCrossRepoGuard", func(t *testing.T) {
		issues := []model.Issue{
			{
				ID: "ws-a-1", Title: "A1", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, SourceRepo: "repoA",
				Origin: &model.IssueOrigin{Tracker: "br", Database: "/tmp/a.db", WorkingDirectory: "/tmp/a", TrackerDirectory: "/tmp/a/.beads", Executable: "/usr/bin/br", LocalID: "a-1"},
			},
			{
				ID: "ws-a-2", Title: "A2 mismatched exe", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, SourceRepo: "repoA",
				Origin: &model.IssueOrigin{Tracker: "br", Database: "/tmp/a.db", WorkingDirectory: "/tmp/a", TrackerDirectory: "/tmp/a/.beads", Executable: "/opt/other/br", LocalID: "a-2"},
			},
			{
				ID: "ws-b-1", Title: "B1 cross repo", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, SourceRepo: "repoB",
				Origin: &model.IssueOrigin{Tracker: "br", Database: "/tmp/a.db", WorkingDirectory: "/tmp/a", TrackerDirectory: "/tmp/a/.beads", Executable: "/usr/bin/br", LocalID: "b-1"},
			},
			{
				ID: "ws-a-3", Title: "A3 same tracker positive control", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, SourceRepo: "repoA",
				Origin: &model.IssueOrigin{Tracker: "br", Database: "/tmp/a.db", WorkingDirectory: "/tmp/a", TrackerDirectory: "/tmp/a/.beads", Executable: "/usr/bin/br", LocalID: "a-3"},
			},
		}
		var buf bytes.Buffer
		ctx := RobotContext{
			SourceKind:      "workspace",
			SourceAuthority: &RobotSourceAuthority{ClaimSafe: true},
			Issues:          issues,
			FullIssues:      issues,
			Readiness:       model.NewReadinessIndex(issues),
			Stdout:          &buf,
			AsOfCommitTime:  now,
		}
		spec := "ws-a-1:ws-a-2,ws-a-1:ws-b-1,ws-a-1:ws-a-3"
		if err := handleRobotCheckDep(ctx, phaseThreeRobotHandlerConfig{RobotCheckDepFlag: &spec}); err != nil {
			t.Fatalf("handleRobotCheckDep: %v", err)
		}
		var resp struct {
			Results []robotCheckDepEdgeResult `json:"results"`
		}
		if err := json.Unmarshal(buf.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal check-dep: %v", err)
		}
		if len(resp.Results) != 3 {
			t.Fatalf("expected 3 results, got %d", len(resp.Results))
		}
		if resp.Results[0].Command != "" {
			t.Fatalf("P18A-6 regression: mismatched Origin.Executable emitted command %q", resp.Results[0].Command)
		}
		if resp.Results[1].Command != "" || !resp.Results[1].CrossRepo {
			t.Fatalf("P18A-6 regression: cross-repo workspace edge emitted command or missed cross_repo: %+v", resp.Results[1])
		}
		wantPosCmd := "cd -- /tmp/a && br dep add a-1 a-3"
		if resp.Results[2].Command != wantPosCmd {
			t.Fatalf("P19-8 positive control failed: expected %q, got %q", wantPosCmd, resp.Results[2].Command)
		}
	})

	t.Run("P18A-14_LabelHealthMaxResultsCapsCooccurrenceAndSubgraphTopIssues", func(t *testing.T) {
		issues := []model.Issue{
			{ID: "LH-1", Title: "One", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Labels: []string{"backend", "api", "db"}, CreatedAt: now, UpdatedAt: now},
			{ID: "LH-2", Title: "Two", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Labels: []string{"backend", "db"}, CreatedAt: now, UpdatedAt: now,
				Dependencies: []*model.Dependency{{IssueID: "LH-2", DependsOnID: "LH-1", Type: model.DepBlocks}}},
			{ID: "LH-3", Title: "Three", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Labels: []string{"frontend", "ui"}, CreatedAt: now, UpdatedAt: now},
		}
		maxOne := 1
		// Unscoped with max-results=1
		var buf bytes.Buffer
		ctx := RobotContext{
			Issues:         issues,
			FullIssues:     issues,
			Readiness:      model.NewReadinessIndex(issues),
			Stdout:         &buf,
			AsOfCommitTime: now,
		}
		if err := handleRobotLabelHealth(ctx, phaseThreeRobotHandlerConfig{RobotMaxResults: &maxOne}); err != nil {
			t.Fatalf("handleRobotLabelHealth(unscoped): %v", err)
		}
		var unscoped struct {
			Cooccurrence map[string]map[string]int `json:"cooccurrence"`
		}
		if err := json.Unmarshal(buf.Bytes(), &unscoped); err != nil {
			t.Fatalf("unmarshal unscoped: %v", err)
		}
		if len(unscoped.Cooccurrence) > 1 {
			t.Fatalf("P18A-14 regression: unscoped cooccurrence exceeded --robot-max-results=1: %+v", unscoped.Cooccurrence)
		}
		for lbl, peers := range unscoped.Cooccurrence {
			if _, self := peers[lbl]; self {
				t.Fatalf("P18A-14 regression: self-pair %q present in cooccurrence: %+v", lbl, peers)
			}
		}

		// Scoped --label backend with max-results=1
		buf.Reset()
		ctx.LabelScope = "backend"
		if err := handleRobotLabelHealth(ctx, phaseThreeRobotHandlerConfig{RobotMaxResults: &maxOne}); err != nil {
			t.Fatalf("handleRobotLabelHealth(scoped): %v", err)
		}
		var scoped struct {
			SubgraphPageRank *analysis.LabelPageRankResult `json:"subgraph_pagerank"`
		}
		if err := json.Unmarshal(buf.Bytes(), &scoped); err != nil {
			t.Fatalf("unmarshal scoped: %v", err)
		}
		if scoped.SubgraphPageRank == nil || len(scoped.SubgraphPageRank.TopIssues) > 1 {
			t.Fatalf("P18A-14 regression: subgraph_pagerank.top_issues exceeded --robot-max-results=1: %+v", scoped.SubgraphPageRank)
		}
	})
}

func TestWave31_CLIRegressions(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	old := now.Add(-20 * 24 * time.Hour)

	t.Run("P19-2_LabelHealthSubgraphRetains1HopCrossLabelNeighborUnderCandidateScope", func(t *testing.T) {
		issues := []model.Issue{
			{ID: "BE-CORE", Title: "Backend core", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Labels: []string{"backend"}, CreatedAt: old, UpdatedAt: old,
				Dependencies: []*model.Dependency{{IssueID: "BE-CORE", DependsOnID: "DB-EXT", Type: model.DepBlocks}}},
			{ID: "BE-OUT", Title: "Backend out-of-candidate", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, Labels: []string{"backend"}, CreatedAt: old, UpdatedAt: old},
			{ID: "DB-EXT", Title: "External DB dependency", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Labels: []string{"database"}, CreatedAt: old, UpdatedAt: old},
		}
		var buf bytes.Buffer
		ctx := RobotContext{
			Issues:         issues,
			FullIssues:     issues,
			CandidateIDs:   map[string]bool{"BE-CORE": true},
			LabelScope:     "backend",
			Readiness:      model.NewReadinessIndex(issues),
			Stdout:         &buf,
			AsOfCommitTime: now,
		}
		if err := handleRobotLabelHealth(ctx, phaseThreeRobotHandlerConfig{}); err != nil {
			t.Fatalf("handleRobotLabelHealth: %v", err)
		}
		var resp struct {
			SubgraphPageRank *analysis.LabelPageRankResult `json:"subgraph_pagerank"`
		}
		if err := json.Unmarshal(buf.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal label-health: %v", err)
		}
		if resp.SubgraphPageRank == nil || resp.SubgraphPageRank.IssueCount != 2 {
			t.Fatalf("P19-2 regression: expected 2 subgraph nodes (BE-CORE + 1-hop context DB-EXT, excluding BE-OUT), got %+v", resp.SubgraphPageRank)
		}
		if _, leaked := resp.SubgraphPageRank.Scores["BE-OUT"]; leaked {
			t.Fatalf("P19-2 regression: non-candidate backend issue BE-OUT leaked into subgraph scores: %+v", resp.SubgraphPageRank.Scores)
		}
		if _, hasNeighbor := resp.SubgraphPageRank.Scores["DB-EXT"]; !hasNeighbor {
			t.Fatalf("P19-2 regression: 1-hop cross-label neighbor DB-EXT dropped from subgraph: %+v", resp.SubgraphPageRank.Scores)
		}
	})

	t.Run("W31-2_RobotWhatIfBatchAndSingleParity", func(t *testing.T) {
		issues := []model.Issue{
			{ID: "W-A", Title: "Root A", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: old, UpdatedAt: old},
			{ID: "W-B", Title: "Root B", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: old, UpdatedAt: old},
			{ID: "W-D", Title: "Diamond", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: old, UpdatedAt: old,
				Dependencies: []*model.Dependency{
					{IssueID: "W-D", DependsOnID: "W-A", Type: model.DepBlocks},
					{IssueID: "W-D", DependsOnID: "W-B", Type: model.DepBlocks},
				}},
			{ID: "W-E", Title: "Cascade", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: old, UpdatedAt: old,
				Dependencies: []*model.Dependency{{IssueID: "W-E", DependsOnID: "W-D", Type: model.DepBlocks}}},
		}

		// Multi-ID batch returns batch_result with synergy_unblocks=1.
		var buf bytes.Buffer
		spec := "W-A,W-B"
		ctx := RobotContext{
			Issues:         issues,
			FullIssues:     issues,
			Readiness:      model.NewReadinessIndex(issues),
			Stdout:         &buf,
			AsOfCommitTime: now,
		}
		if err := handleRobotWhatIf(ctx, phaseThreeRobotHandlerConfig{RobotWhatIfFlag: &spec}); err != nil {
			t.Fatalf("handleRobotWhatIf(batch): %v", err)
		}
		var batchResp struct {
			BatchResult *analysis.WhatIfBatchResult `json:"batch_result"`
			Result      *analysis.WhatIfResult      `json:"result"`
		}
		if err := json.Unmarshal(buf.Bytes(), &batchResp); err != nil {
			t.Fatalf("unmarshal batch what-if: %v", err)
		}
		if batchResp.BatchResult == nil || batchResp.Result != nil {
			t.Fatalf("W31-2: expected batch_result (and nil single result), got %+v", batchResp)
		}
		if batchResp.BatchResult.SynergyUnblocks != 1 || batchResp.BatchResult.Delta.DirectUnblocks != 1 || batchResp.BatchResult.Delta.TransitiveUnblocks != 2 {
			t.Fatalf("W31-2: unexpected diamond batch_result: %+v", batchResp.BatchResult)
		}

		// Single-ID still emits legacy result field unchanged.
		buf.Reset()
		singleSpec := "W-A"
		if err := handleRobotWhatIf(ctx, phaseThreeRobotHandlerConfig{RobotWhatIfFlag: &singleSpec}); err != nil {
			t.Fatalf("handleRobotWhatIf(single): %v", err)
		}
		var singleResp struct {
			BatchResult *analysis.WhatIfBatchResult `json:"batch_result"`
			Result      *analysis.WhatIfResult      `json:"result"`
		}
		if err := json.Unmarshal(buf.Bytes(), &singleResp); err != nil {
			t.Fatalf("unmarshal single what-if: %v", err)
		}
		if singleResp.Result == nil || singleResp.BatchResult != nil || singleResp.Result.IssueID != "W-A" {
			t.Fatalf("W31-2: single-ID payload regression: %+v", singleResp)
		}

		// Missing ID in batch returns error.
		buf.Reset()
		badSpec := "W-A,DOES-NOT-EXIST"
		if err := handleRobotWhatIf(ctx, phaseThreeRobotHandlerConfig{RobotWhatIfFlag: &badSpec}); err == nil {
			t.Fatalf("W31-2: expected error for missing ID in batch what-if")
		}
	})

	t.Run("W31-3_RobotInsightsHighRiskScopedAndCapped", func(t *testing.T) {
		issues := []model.Issue{
			{ID: "RK-1", Title: "Stale blocked hub", Status: model.StatusBlocked, Priority: 1, IssueType: model.TypeTask, SourceRepo: "api", CreatedAt: old, UpdatedAt: old,
				Dependencies: []*model.Dependency{{IssueID: "RK-1", DependsOnID: "RK-DEP", Type: model.DepBlocks}}},
			{ID: "RK-2", Title: "Secondary active", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, SourceRepo: "web", CreatedAt: old, UpdatedAt: old,
				Dependencies: []*model.Dependency{{IssueID: "RK-2", DependsOnID: "RK-1", Type: model.DepBlocks}}},
			{ID: "RK-DEP", Title: "Cross-repo dep", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, SourceRepo: "db", CreatedAt: old, UpdatedAt: old},
			{ID: "RK-CLOSED", Title: "Closed issue", Status: model.StatusClosed, Priority: 1, IssueType: model.TypeTask, CreatedAt: old, UpdatedAt: old},
		}
		ctx := RobotContext{
			Issues:         issues,
			FullIssues:     issues,
			CandidateIDs:   map[string]bool{"RK-1": true, "RK-2": true, "RK-CLOSED": true},
			Readiness:      model.NewReadinessIndex(issues),
			AsOfCommitTime: now,
		}
		payload, err := buildRobotInsightsPayload(ctx, false, true, 1)
		if err != nil {
			t.Fatalf("buildRobotInsightsPayload: %v", err)
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var resp struct {
			HighRisk []struct {
				IssueID       string  `json:"issue_id"`
				CompositeRisk float64 `json:"composite_risk"`
			} `json:"high_risk"`
			FullStats struct {
				RiskScore map[string]float64 `json:"risk_score"`
			} `json:"full_stats"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("unmarshal insights: %v", err)
		}
		if len(resp.HighRisk) != 1 {
			t.Fatalf("W31-3: expected high_risk capped to maxResults=1, got %+v", resp.HighRisk)
		}
		if resp.HighRisk[0].CompositeRisk <= 0 {
			t.Fatalf("W31-3: expected positive composite_risk, got %+v", resp.HighRisk[0])
		}
		if _, leakedClosed := resp.FullStats.RiskScore["RK-CLOSED"]; leakedClosed {
			t.Fatalf("W31-3: closed issue RK-CLOSED leaked into full_stats.risk_score: %+v", resp.FullStats.RiskScore)
		}
		if _, leakedOut := resp.FullStats.RiskScore["RK-DEP"]; leakedOut {
			t.Fatalf("W31-3: out-of-candidate RK-DEP leaked into full_stats.risk_score: %+v", resp.FullStats.RiskScore)
		}
	})

	t.Run("W31-5_RobotPlanClaimableNotReadyAndProvenActions", func(t *testing.T) {
		issues := []model.Issue{
			{ID: "PL-READY", Title: "Ready", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: old, UpdatedAt: old,
				Origin: &model.IssueOrigin{Tracker: "br", Database: "/tmp/repo/.beads/beads.db", Executable: "/usr/bin/br", WorkingDirectory: "/tmp/repo", TrackerDirectory: "/tmp/repo/.beads", LocalID: "PL-READY", SupportsClaim: true}},
			{ID: "PL-SPEC", Title: "Needs spec", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Labels: []string{"needs-spec"}, CreatedAt: old, UpdatedAt: old,
				Origin: &model.IssueOrigin{Tracker: "br", Database: "/tmp/repo/.beads/beads.db", Executable: "/usr/bin/br", WorkingDirectory: "/tmp/repo", TrackerDirectory: "/tmp/repo/.beads", LocalID: "PL-SPEC", SupportsClaim: true}},
		}
		notReady := "needs-spec"
		planFlag := true
		reg := &RobotRegistry{}
		registerPhaseTwoRobotHandlers(reg, phaseTwoRobotHandlerConfig{
			RobotPlanFlag:  &planFlag,
			NotReadyLabels: &notReady,
		})

		// 1. Proven source: PL-READY has Claim action, PL-SPEC is not_ready with no Claim action.
		var buf bytes.Buffer
		ctx := RobotContext{
			Issues:          issues,
			FullIssues:      issues,
			Readiness:       model.NewReadinessIndex(issues),
			SourceAuthority: &RobotSourceAuthority{ClaimSafe: true},
			Stdout:          &buf,
			AsOfCommitTime:  now,
		}
		if handled, err := reg.DispatchFlag("robot-plan", ctx); !handled || err != nil {
			t.Fatalf("dispatch robot-plan (proven): handled=%v err=%v", handled, err)
		}
		var resp struct {
			Plan analysis.ExecutionPlan `json:"plan"`
		}
		if err := json.Unmarshal(buf.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal robot-plan: %v", err)
		}
		byID := make(map[string]analysis.PlanItem)
		for _, tr := range resp.Plan.Tracks {
			for _, it := range tr.Items {
				byID[it.ID] = it
			}
		}
		if it := byID["PL-READY"]; !it.Claimable || it.Actions == nil || it.Actions.Claim == nil {
			t.Fatalf("W31-5: proven PL-READY missing claimable/actions.claim: %+v", it)
		}
		if it := byID["PL-SPEC"]; it.Claimable || !it.NotReady || it.Actions == nil || it.Actions.Claim != nil || it.Actions.UnavailableReason != "marked not-ready by label" {
			t.Fatalf("W31-5/P20A-5: PL-SPEC should be not_ready with nil claim action and UnavailableReason='marked not-ready by label': %+v (actions=%+v)", it, it.Actions)
		}

		// 2. Provisional source: PL-READY must have claimable=false and actions.claim=nil.
		buf.Reset()
		ctx.SourceAuthority = &RobotSourceAuthority{ClaimSafe: false}
		if handled, err := reg.DispatchFlag("robot-plan", ctx); !handled || err != nil {
			t.Fatalf("dispatch robot-plan (provisional): handled=%v err=%v", handled, err)
		}
		resp = struct {
			Plan analysis.ExecutionPlan `json:"plan"`
		}{}
		if err := json.Unmarshal(buf.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal provisional robot-plan: %v", err)
		}
		for _, tr := range resp.Plan.Tracks {
			for _, it := range tr.Items {
				if it.Claimable || (it.Actions != nil && it.Actions.Claim != nil) {
					t.Fatalf("W31-5: provisional robot-plan leaked claim action on %s: %+v", it.ID, it)
				}
			}
		}
	})

	t.Run("W31-1_And_W31-6_EndToEndExportFeedbackAndComposableDiffSince", func(t *testing.T) {
		exe := buildTestBinary(t)
		repo := t.TempDir()
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Tester",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Tester",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, out)
			}
		}
		runGit("init", "-b", "main")
		if err := os.MkdirAll(filepath.Join(repo, ".beads"), 0o755); err != nil {
			t.Fatal(err)
		}
		v1 := strings.Join([]string{
			`{"id":"W31-1","title":"Initial baseline task","status":"open","priority":2,"issue_type":"task","created_at":"2026-10-01T12:00:00Z","updated_at":"2026-10-01T12:00:00Z"}`,
			`{"id":"W31-2","title":"Soon closed bug","status":"open","priority":1,"issue_type":"bug","created_at":"2026-10-01T12:00:00Z","updated_at":"2026-10-01T12:00:00Z"}`,
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(repo, ".beads", "issues.jsonl"), []byte(v1), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", ".")
		runGit("commit", "-m", "v1 baseline")

		v2 := strings.Join([]string{
			`{"id":"W31-1","title":"Initial baseline task","status":"open","priority":0,"issue_type":"task","created_at":"2026-10-01T12:00:00Z","updated_at":"2026-11-20T12:00:00Z"}`,
			`{"id":"W31-2","title":"Soon closed bug","status":"closed","priority":1,"issue_type":"bug","created_at":"2026-10-01T12:00:00Z","updated_at":"2026-11-20T12:00:00Z","closed_at":"2026-11-20T12:00:00Z"}`,
			`{"id":"W31-3","title":"Added feature","status":"open","priority":1,"issue_type":"feature","created_at":"2026-11-20T12:00:00Z","updated_at":"2026-11-20T12:00:00Z"}`,
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(repo, ".beads", "issues.jsonl"), []byte(v2), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", ".")
		runGit("commit", "-m", "v2 changes")

		// W31-1: Write custom feedback.json with heavy priority_boost weight and verify --export triage score changes.
		outDir := t.TempDir()
		recNoFB := filepath.Join(outDir, "triage-rec.yaml")
		recYAML := "name: triage-col\nmetrics: [triage]\nview:\n  columns: [id, title]\n  show_metrics: true\n"
		if err := os.WriteFile(recNoFB, []byte(recYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		csvBefore := filepath.Join(outDir, "before.csv")
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export", csvBefore, "--export-format", "csv", "--export-include-graph=false", "--recipe", recNoFB); err != nil {
			t.Fatalf("--export before feedback failed: %v\n%s", err, stderr)
		}
		fb := analysis.DefaultFeedbackData()
		for i := 0; i < analysis.MinFeedbackSamples; i++ {
			fb.Events = append(fb.Events, analysis.FeedbackEvent{
				IssueID:   "W31-1",
				Action:    "accept",
				Timestamp: now,
				Score:     0.8,
			})
		}
		for i := range fb.Adjustments {
			if fb.Adjustments[i].Name == "PriorityBoost" {
				fb.Adjustments[i].Adjustment = 2.0
				fb.Adjustments[i].Samples = analysis.MinFeedbackSamples
			} else if fb.Adjustments[i].Name == "Staleness" {
				fb.Adjustments[i].Adjustment = 0.5
				fb.Adjustments[i].Samples = analysis.MinFeedbackSamples
			}
		}
		fb.Stats.TotalAccepted = analysis.MinFeedbackSamples
		if err := fb.Save(filepath.Join(repo, ".beads")); err != nil {
			t.Fatalf("save feedback: %v", err)
		}
		csvAfter := filepath.Join(outDir, "after.csv")
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export", csvAfter, "--export-format", "csv", "--export-include-graph=false", "--recipe", recNoFB); err != nil {
			t.Fatalf("--export after feedback failed: %v\n%s", err, stderr)
		}
		bBefore, _ := os.ReadFile(csvBefore)
		bAfter, _ := os.ReadFile(csvAfter)
		if string(bBefore) == string(bAfter) {
			t.Fatalf("W31-1 regression: --export ignored .beads/feedback.json weights (CSV identical):\n%s", bBefore)
		}

		// W31-6a: --export-md + --diff-since HEAD~1
		mdPath := filepath.Join(outDir, "report.md")
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export-md", mdPath, "--diff-since", "HEAD~1"); err != nil {
			t.Fatalf("--export-md --diff-since HEAD~1 failed: %v\n%s", err, stderr)
		}
		mdContent, _ := os.ReadFile(mdPath)
		if !strings.Contains(string(mdContent), "## Changes Since `HEAD~1`") || !strings.Contains(string(mdContent), "`W31-3`") || !strings.Contains(string(mdContent), "`W31-2`") {
			t.Fatalf("W31-6 --export-md missing diff section:\n%s", mdContent)
		}

		// W31-6b: --priority-brief + --diff-since HEAD~1
		briefPath := filepath.Join(outDir, "brief.md")
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--priority-brief", briefPath, "--diff-since", "HEAD~1"); err != nil {
			t.Fatalf("--priority-brief --diff-since HEAD~1 failed: %v\n%s", err, stderr)
		}
		briefContent, _ := os.ReadFile(briefPath)
		if !strings.Contains(string(briefContent), "## Changes Since `HEAD~1`") || !strings.Contains(string(briefContent), "`W31-3`") {
			t.Fatalf("W31-6 --priority-brief missing diff section:\n%s", briefContent)
		}

		// W31-6c + P20A-6: --agent-brief + --diff-since HEAD~1 + --robot-max-results 1 writes diff.json, lists it in meta.json, embeds in brief.md, and caps plan.json!
		agentDir := filepath.Join(outDir, "agent-bundle")
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--agent-brief", agentDir, "--diff-since", "HEAD~1", "--robot-max-results", "1"); err != nil {
			t.Fatalf("--agent-brief --diff-since HEAD~1 failed: %v\n%s", err, stderr)
		}
		agentDiffRaw, err := os.ReadFile(filepath.Join(agentDir, "diff.json"))
		if err != nil {
			t.Fatalf("W31-6 --agent-brief missing diff.json: %v", err)
		}
		var agentDiffDoc struct {
			DiffSince string                 `json:"diff_since"`
			Diff      *analysis.SnapshotDiff `json:"diff"`
		}
		if err := json.Unmarshal(agentDiffRaw, &agentDiffDoc); err != nil || agentDiffDoc.Diff == nil || agentDiffDoc.Diff.Summary.IssuesAdded != 1 || agentDiffDoc.Diff.Summary.IssuesClosed != 1 {
			t.Fatalf("W31-6 --agent-brief invalid diff.json (err=%v): %s", err, agentDiffRaw)
		}
		agentMetaRaw, _ := os.ReadFile(filepath.Join(agentDir, "meta.json"))
		if !strings.Contains(string(agentMetaRaw), `"diff.json"`) {
			t.Fatalf("W31-6 --agent-brief meta.json did not record diff.json:\n%s", agentMetaRaw)
		}
		agentPlanRaw, _ := os.ReadFile(filepath.Join(agentDir, "plan.json"))
		if !strings.Contains(string(agentPlanRaw), `"claimable"`) {
			t.Fatalf("W31-5 --agent-brief plan.json missing claimable field:\n%s", agentPlanRaw)
		}
		var agentPlanDoc struct {
			Plan analysis.ExecutionPlan `json:"plan"`
		}
		if err := json.Unmarshal(agentPlanRaw, &agentPlanDoc); err != nil {
			t.Fatalf("unmarshal agent plan.json: %v", err)
		}
		planItemsTotal := 0
		for _, tr := range agentPlanDoc.Plan.Tracks {
			planItemsTotal += len(tr.Items)
		}
		if planItemsTotal > 1 {
			t.Fatalf("P20A-6 regression: --agent-brief --robot-max-results 1 emitted %d plan items (want <=1): %s", planItemsTotal, agentPlanRaw)
		}

		// P20A-7: --export with unsupported format (csv) + --diff-since must fail fast with a clear error (not silently drop diff).
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export", filepath.Join(outDir, "bad.csv"), "--export-format", "csv", "--export-include-graph=false", "--diff-since", "HEAD~1"); err == nil || !strings.Contains(stderr, "--diff-since is only supported with markdown, html, or json") {
			t.Fatalf("P20A-7 regression: --export csv --diff-since should fail clearly, err=%v stderr=%s", err, stderr)
		}

		// W31-6d: --export-pages + --diff-since HEAD~1 writes data/diff.json and sets meta.has_diff=true
		pagesDir := filepath.Join(outDir, "pages-diff")
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export-pages", pagesDir, "--diff-since", "HEAD~1"); err != nil {
			t.Fatalf("--export-pages --diff-since HEAD~1 failed: %v\n%s", err, stderr)
		}
		pagesMetaRaw, err := os.ReadFile(filepath.Join(pagesDir, "data", "meta.json"))
		var pagesMeta struct {
			HasDiff bool `json:"has_diff"`
		}
		if err != nil || json.Unmarshal(pagesMetaRaw, &pagesMeta) != nil || !pagesMeta.HasDiff {
			t.Fatalf("W31-6 --export-pages data/meta.json missing has_diff=true (err=%v):\n%s", err, pagesMetaRaw)
		}
		if _, err := os.Stat(filepath.Join(pagesDir, "data", "diff.json")); err != nil {
			t.Fatalf("W31-6 --export-pages missing data/diff.json: %v", err)
		}

		// Negative controls: --robot-diff + --export-md AND --diff-since + --robot-triage MUST still be rejected!
		for _, badArgs := range [][]string{
			{"--robot-diff", "--diff-since", "HEAD~1", "--export-md", filepath.Join(outDir, "bad.md")},
			{"--diff-since", "HEAD~1", "--robot-triage"},
		} {
			if _, stderr, err := runCommandWithTimeout(t, repo, exe, badArgs...); err == nil || !strings.Contains(stderr, "multiple primary robot commands specified") {
				t.Fatalf("W31-6 negative control %v should be rejected, err=%v stderr=%s", badArgs, err, stderr)
			}
		}
	})
}

func TestWave32_CLICrossSurfaceParity(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping CLI subprocess test in short mode")
	}
	exe := buildTestBinary(t)

	t.Run("W32-2_And_P21-4_CheckDepRemovalPreflightAndFlagInjectionGuard", func(t *testing.T) {
		proj := t.TempDir()
		beadsDir := filepath.Join(proj, ".beads")
		if err := os.MkdirAll(beadsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		lines := strings.Join([]string{
			`{"id":"C-A","title":"Cycle A","status":"open","priority":1,"issue_type":"task","dependencies":[{"issue_id":"C-A","depends_on_id":"C-B","type":"blocks"}]}`,
			`{"id":"C-B","title":"Cycle B","status":"open","priority":1,"issue_type":"task","dependencies":[{"issue_id":"C-B","depends_on_id":"C-C","type":"blocks"}]}`,
			`{"id":"C-C","title":"Cycle C","status":"open","priority":1,"issue_type":"task","dependencies":[{"issue_id":"C-C","depends_on_id":"C-A","type":"blocks"}]}`,
			`{"id":"-flag-id","title":"Leading dash","status":"open","priority":2,"issue_type":"task"}`,
			`{"id":"OK-1","title":"Safe node","status":"open","priority":2,"issue_type":"task"}`,
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(lines), 0o644); err != nil {
			t.Fatal(err)
		}

		// Positive removal preflight: remove:C-C:C-A breaks the cycle and unblocks C-C!
		out, stderr, err := runCommandWithTimeout(t, proj, exe, "--robot-check-dep", "remove:C-C:C-A")
		if err != nil {
			t.Fatalf("--robot-check-dep remove failed: %v\nstderr=%s", err, stderr)
		}
		var doc struct {
			AllSafe bool                      `json:"all_safe"`
			Results []robotCheckDepEdgeResult `json:"results"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("unmarshal check-dep remove: %v\n%s", err, out)
		}
		if !doc.AllSafe || len(doc.Results) != 1 {
			t.Fatalf("expected all_safe=true with 1 result, got %+v", doc)
		}
		r := doc.Results[0]
		if r.Operation != "remove" || r.CanRemove == nil || !*r.CanRemove || r.Exists == nil || !*r.Exists ||
			r.CyclesBefore == nil || *r.CyclesBefore != 1 || r.CyclesAfter == nil || *r.CyclesAfter != 0 ||
			r.CyclesBroken == nil || *r.CyclesBroken != 1 || r.WouldBreakAllCycles == nil || !*r.WouldBreakAllCycles {
			t.Fatalf("W32-2 remove preflight mismatch: %+v", r)
		}
		if !strings.Contains(strings.Join(r.NewlyUnblocked, ","), "C-C") {
			t.Fatalf("W32-2 expected C-C newly unblocked, got %+v", r.NewlyUnblocked)
		}

		// Negative removal control: non-existent edge must set exists=false & all_safe=false.
		missOut, stderr, err := runCommandWithTimeout(t, proj, exe, "--robot-check-dep", "remove:OK-1:C-A")
		if err != nil {
			t.Fatalf("--robot-check-dep remove missing edge failed: %v\nstderr=%s", err, stderr)
		}
		var missDoc struct {
			AllSafe bool                      `json:"all_safe"`
			Results []robotCheckDepEdgeResult `json:"results"`
		}
		if err := json.Unmarshal([]byte(missOut), &missDoc); err != nil {
			t.Fatal(err)
		}
		if missDoc.AllSafe || len(missDoc.Results) != 1 || missDoc.Results[0].Exists == nil || *missDoc.Results[0].Exists || missDoc.Results[0].Command != "" {
			t.Fatalf("W32-2 missing removal negative control failed: %+v", missDoc)
		}

		// P21-4: leading-'-' ID must NEVER emit a shell command even when claims are proven!
		var buf bytes.Buffer
		ctx := RobotContext{
			FullIssues: []model.Issue{
				{ID: "-flag-id", Title: "Leading dash", Status: model.StatusOpen},
				{ID: "OK-1", Title: "Safe node", Status: model.StatusOpen},
			},
			Issues: []model.Issue{
				{ID: "-flag-id", Title: "Leading dash", Status: model.StatusOpen},
				{ID: "OK-1", Title: "Safe node", Status: model.StatusOpen},
			},
			SourceAuthority: &RobotSourceAuthority{ClaimSafe: true},
			Stdout:          &buf,
		}
		spec := "-flag-id:OK-1,OK-1:C-X"
		ctx.FullIssues = append(ctx.FullIssues, model.Issue{ID: "C-X", Title: "Target", Status: model.StatusOpen})
		ctx.Issues = ctx.FullIssues
		if err := handleRobotCheckDep(ctx, phaseThreeRobotHandlerConfig{RobotCheckDepFlag: &spec}); err != nil {
			t.Fatalf("handleRobotCheckDep: %v", err)
		}
		var injDoc struct {
			Results []robotCheckDepEdgeResult `json:"results"`
		}
		if err := json.Unmarshal(buf.Bytes(), &injDoc); err != nil {
			t.Fatal(err)
		}
		if len(injDoc.Results) != 2 || injDoc.Results[0].Command != "" || injDoc.Results[1].Command != "br dep add OK-1 C-X" {
			t.Fatalf("P21-4 regression: leading-dash command not withheld or valid control missing: %+v", injDoc.Results)
		}

		// P22A-3 + P22A-7:
		// 1) Pruned tombstone in ctx.Readiness.ResolvedIDs() must stay satisfied during remove: preflight so newly_unblocked includes B!
		// 2) 2-part spec "remove:OK-1" (where fromID == "remove") must parse as ADD, not malformed remove!
		var p22Buf bytes.Buffer
		tombReadiness := model.NewReadinessIndex([]model.Issue{
			{ID: "TOMB-1", Status: model.StatusTombstone},
			{ID: "B", Title: "Blocked by C and pruned TOMB-1", Status: model.StatusOpen, Dependencies: []*model.Dependency{
				{IssueID: "B", DependsOnID: "C", Type: model.DepBlocks},
				{IssueID: "B", DependsOnID: "TOMB-1", Type: model.DepBlocks},
			}},
			{ID: "C", Title: "Cycle blocker", Status: model.StatusOpen, Dependencies: []*model.Dependency{
				{IssueID: "C", DependsOnID: "B", Type: model.DepBlocks},
			}},
			{ID: "remove", Title: "Issue literally named remove", Status: model.StatusOpen},
			{ID: "OK-1", Title: "Safe target", Status: model.StatusOpen},
		})
		// FullIssues intentionally omits TOMB-1 (simulating loader pruning tombstones).
		p22Issues := []model.Issue{
			{ID: "B", Title: "Blocked by C and pruned TOMB-1", Status: model.StatusOpen, Dependencies: []*model.Dependency{
				{IssueID: "B", DependsOnID: "C", Type: model.DepBlocks},
				{IssueID: "B", DependsOnID: "TOMB-1", Type: model.DepBlocks},
			}},
			{ID: "C", Title: "Cycle blocker", Status: model.StatusOpen, Dependencies: []*model.Dependency{
				{IssueID: "C", DependsOnID: "B", Type: model.DepBlocks},
			}},
			{ID: "remove", Title: "Issue literally named remove", Status: model.StatusOpen},
			{ID: "OK-1", Title: "Safe target", Status: model.StatusOpen},
		}
		p22Spec := "remove:B:C,remove:OK-1"
		p22Ctx := RobotContext{
			FullIssues:      p22Issues,
			Issues:          p22Issues,
			Readiness:       tombReadiness,
			SourceAuthority: &RobotSourceAuthority{ClaimSafe: true},
			Stdout:          &p22Buf,
		}
		if err := handleRobotCheckDep(p22Ctx, phaseThreeRobotHandlerConfig{RobotCheckDepFlag: &p22Spec}); err != nil {
			t.Fatalf("P22A-3/P22A-7 handleRobotCheckDep failed: %v", err)
		}
		var p22Doc struct {
			Results []robotCheckDepEdgeResult `json:"results"`
		}
		if err := json.Unmarshal(p22Buf.Bytes(), &p22Doc); err != nil {
			t.Fatal(err)
		}
		if len(p22Doc.Results) != 2 {
			t.Fatalf("expected 2 results, got %+v", p22Doc.Results)
		}
		if p22Doc.Results[0].Operation != "remove" || !strings.Contains(strings.Join(p22Doc.Results[0].NewlyUnblocked, ","), "B") {
			t.Fatalf("P22A-3 regression: pruned tombstone blocked newly_unblocked detection for B: %+v", p22Doc.Results[0])
		}
		if p22Doc.Results[1].Operation != "" || !p22Doc.Results[1].CanAdd || p22Doc.Results[1].FromID != "remove" || p22Doc.Results[1].ToID != "OK-1" {
			t.Fatalf("P22A-7 regression: 2-part spec remove:OK-1 failed to parse as add: %+v", p22Doc.Results[1])
		}
	})

	t.Run("P21-5_W32-3_W32-4_W32-6_GitDiffGraphDriftAndCrossRepo", func(t *testing.T) {
		repo := t.TempDir()
		beadsDir := filepath.Join(repo, ".beads")
		if err := os.MkdirAll(beadsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, out)
			}
		}
		runGit("init", "-b", "main")
		runGit("config", "user.email", "test@example.com")
		runGit("config", "user.name", "Test")

		v1 := strings.Join([]string{
			`{"id":"api-1","title":"Auth API","status":"open","priority":1,"issue_type":"task","source_repo":"api","created_at":"2026-11-01T12:00:00Z","updated_at":"2026-11-01T12:00:00Z"}`,
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(v1), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", ".beads/issues.jsonl")
		runGit("commit", "-m", "v1")

		v2 := strings.Join([]string{
			`{"id":"api-1","title":"Auth API","status":"open","priority":0,"issue_type":"task","source_repo":"api","created_at":"2026-11-01T12:00:00Z","updated_at":"2026-11-20T12:00:00Z"}`,
			`{"id":"web-1","title":"Login UI","status":"open","priority":1,"issue_type":"feature","source_repo":"web","created_at":"2026-11-20T12:00:00Z","updated_at":"2026-11-20T12:00:00Z","dependencies":[{"issue_id":"web-1","depends_on_id":"api-1","type":"blocks"}]}`,
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(v2), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", ".beads/issues.jsonl")
		runGit("commit", "-m", "v2")

		outDir := t.TempDir()

		// P21-5: --agent-brief --diff-since invalid-ref must fail atomically WITHOUT creating partial dir/files!
		badAgentDir := filepath.Join(outDir, "bad-agent-brief")
		if _, _, err := runCommandWithTimeout(t, repo, exe, "--agent-brief", badAgentDir, "--diff-since", "nonexistent-ref-xyz"); err == nil {
			t.Fatalf("P21-5 expected error for invalid --diff-since ref")
		}
		if _, statErr := os.Stat(badAgentDir); !os.IsNotExist(statErr) {
			t.Fatalf("P21-5 regression: invalid --diff-since created partial --agent-brief directory %s", badAgentDir)
		}

		// W32-3: --export-graph diff.html --diff-since HEAD~1 embeds diff_summary & diff_status!
		diffGraph := filepath.Join(outDir, "diff.html")
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export-graph", diffGraph, "--diff-since", "HEAD~1"); err != nil {
			t.Fatalf("W32-3 --export-graph --diff-since failed: %v\n%s", err, stderr)
		}
		graphRaw, err := os.ReadFile(diffGraph)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(graphRaw), `"diff_summary"`) || !strings.Contains(string(graphRaw), `"diff_status":"added"`) {
			t.Fatalf("W32-3 standalone HTML missing diff_summary/diff_status")
		}

		// W32-4: Without baseline -> meta.json omits has_drift & no data/drift.json; WITH baseline -> has_drift=true & data/drift.json written!
		pagesNoDrift := filepath.Join(outDir, "pages-no-drift")
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export-pages", pagesNoDrift); err != nil {
			t.Fatalf("--export-pages (no baseline) failed: %v\n%s", err, stderr)
		}
		noDriftMeta, _ := os.ReadFile(filepath.Join(pagesNoDrift, "data", "meta.json"))
		var noDriftMetaDoc struct {
			HasDrift bool `json:"has_drift"`
		}
		if err := json.Unmarshal(noDriftMeta, &noDriftMetaDoc); err != nil || noDriftMetaDoc.HasDrift {
			t.Fatalf("W32-4 negative control: meta.json set has_drift=true (or invalid JSON %v) without baseline:\n%s", err, noDriftMeta)
		}
		if _, err := os.Stat(filepath.Join(pagesNoDrift, "data", "drift.json")); !os.IsNotExist(err) {
			t.Fatalf("W32-4 negative control: data/drift.json written without baseline")
		}

		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--save-baseline", "wave32 baseline"); err != nil {
			t.Fatalf("--save-baseline failed: %v\n%s", err, stderr)
		}
		pagesWithDrift := filepath.Join(outDir, "pages-with-drift")
		if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export-pages", pagesWithDrift); err != nil {
			t.Fatalf("--export-pages (with baseline) failed: %v\n%s", err, stderr)
		}
		withDriftMeta, err := os.ReadFile(filepath.Join(pagesWithDrift, "data", "meta.json"))
		var withDriftMetaDoc struct {
			HasDrift bool `json:"has_drift"`
		}
		if err != nil || json.Unmarshal(withDriftMeta, &withDriftMetaDoc) != nil || !withDriftMetaDoc.HasDrift {
			t.Fatalf("W32-4 expected meta.json has_drift=true with baseline (err=%v):\n%s", err, withDriftMeta)
		}
		driftJSONRaw, err := os.ReadFile(filepath.Join(pagesWithDrift, "data", "drift.json"))
		if err != nil {
			t.Fatalf("W32-4 expected data/drift.json when baseline exists: %v", err)
		}
		// P22B-1: drift.json summary must be clean single-line text (never multi-line ASCII banner).
		var driftPayload struct {
			Summary string `json:"summary"`
		}
		if err := json.Unmarshal(driftJSONRaw, &driftPayload); err != nil {
			t.Fatalf("unmarshal data/drift.json: %v", err)
		}
		if strings.Contains(driftPayload.Summary, "\n") || strings.Contains(driftPayload.Summary, "====") {
			t.Fatalf("P22B-1 regression: data/drift.json summary contains multi-line banner: %q", driftPayload.Summary)
		}

		// P22A-8: Corrupt .bv/baseline.json must NOT emit data/drift.json or set has_drift=true!
		corruptRepo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(corruptRepo, ".beads"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(corruptRepo, ".bv"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(corruptRepo, ".beads", "issues.jsonl"), []byte(v2), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(corruptRepo, ".bv", "baseline.json"), []byte("{not valid json"), 0o644); err != nil {
			t.Fatal(err)
		}
		pagesCorruptDrift := filepath.Join(outDir, "pages-corrupt-drift")
		if _, stderr, err := runCommandWithTimeout(t, corruptRepo, exe, "--export-pages", pagesCorruptDrift); err != nil {
			t.Fatalf("--export-pages (corrupt baseline) failed: %v\n%s", err, stderr)
		}
		corruptMeta, err := os.ReadFile(filepath.Join(pagesCorruptDrift, "data", "meta.json"))
		var corruptMetaDoc struct {
			HasDrift bool `json:"has_drift"`
		}
		if err != nil || json.Unmarshal(corruptMeta, &corruptMetaDoc) != nil || corruptMetaDoc.HasDrift {
			t.Fatalf("P22A-8 regression: corrupt baseline.json set has_drift=true (or invalid JSON %v):\n%s", err, corruptMeta)
		}
		if _, err := os.Stat(filepath.Join(pagesCorruptDrift, "data", "drift.json")); !os.IsNotExist(err) {
			t.Fatalf("P22A-8 regression: corrupt baseline.json wrote data/drift.json")
		}

		// P22A-7: --robot-schema --schema-command robot-insights includes cross_repo_flow property!
		schemaOut, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-schema", "--schema-command", "robot-insights")
		if err != nil {
			t.Fatalf("--robot-schema robot-insights failed: %v\n%s", err, stderr)
		}
		if !strings.Contains(schemaOut, `"cross_repo_flow"`) {
			t.Fatalf("P22A-7 regression: robot-insights schema missing cross_repo_flow:\n%s", schemaOut)
		}

		// W32-6: Multi-repo --robot-insights & --robot-triage emit cross_repo_flow!
		insOut, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-insights")
		if err != nil {
			t.Fatalf("--robot-insights failed: %v\n%s", err, stderr)
		}
		var insDoc struct {
			CrossRepoFlow *analysis.CrossRepoFlow `json:"cross_repo_flow"`
		}
		if err := json.Unmarshal([]byte(insOut), &insDoc); err != nil {
			t.Fatalf("unmarshal --robot-insights: %v", err)
		}
		if insDoc.CrossRepoFlow == nil || insDoc.CrossRepoFlow.TotalCrossRepoDeps != 1 ||
			len(insDoc.CrossRepoFlow.Dependencies) != 1 || insDoc.CrossRepoFlow.Dependencies[0].FromRepo != "api" || insDoc.CrossRepoFlow.Dependencies[0].ToRepo != "web" {
			t.Fatalf("W32-6 --robot-insights cross_repo_flow mismatch: %+v", insDoc.CrossRepoFlow)
		}
		triOut, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-triage")
		if err != nil {
			t.Fatalf("--robot-triage failed: %v\n%s", err, stderr)
		}
		var triDoc struct {
			Triage struct {
				ProjectHealth struct {
					CrossRepoFlow *analysis.CrossRepoFlow `json:"cross_repo_flow"`
				} `json:"project_health"`
			} `json:"triage"`
		}
		if err := json.Unmarshal([]byte(triOut), &triDoc); err != nil {
			t.Fatalf("unmarshal --robot-triage: %v", err)
		}
		if triDoc.Triage.ProjectHealth.CrossRepoFlow == nil || len(triDoc.Triage.ProjectHealth.CrossRepoFlow.TopHandoffBlockers) != 1 ||
			triDoc.Triage.ProjectHealth.CrossRepoFlow.TopHandoffBlockers[0].IssueID != "api-1" {
			t.Fatalf("W32-6 --robot-triage project_health.cross_repo_flow mismatch: %+v", triDoc.Triage.ProjectHealth.CrossRepoFlow)
		}
	})
}

func TestWave33_CLI_CompanionPruning_DiffValidation_And_ExecutiveParity(t *testing.T) {
	exe := buildTestBinary(t)

	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	v1 := `{"id":"api-1","title":"Auth API","status":"open","priority":1,"issue_type":"task","source_repo":"api","labels":["api"],"created_at":"2026-11-01T12:00:00Z","updated_at":"2026-11-01T12:00:00Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".beads/issues.jsonl")
	runGit("commit", "-m", "v1")

	now := time.Now().UTC()
	sprintStart := now.Add(-48 * time.Hour).Format(time.RFC3339)
	sprintEnd := now.Add(5 * 24 * time.Hour).Format(time.RFC3339)
	v2 := strings.Join([]string{
		`{"id":"infra-1","title":"DB Schema","status":"open","priority":0,"issue_type":"task","source_repo":"api","labels":["infra"],"created_at":"2026-11-01T12:00:00Z","updated_at":"2026-11-20T12:00:00Z"}`,
		`{"id":"api-1","title":"Auth API","status":"open","priority":0,"issue_type":"task","source_repo":"api","labels":["api"],"created_at":"2026-11-01T12:00:00Z","updated_at":"2026-11-20T12:00:00Z","dependencies":[{"issue_id":"api-1","depends_on_id":"infra-1","type":"blocks"}]}`,
		`{"id":"web-1","title":"Login UI","status":"open","priority":1,"issue_type":"feature","source_repo":"web","labels":["web"],"created_at":"2026-11-20T12:00:00Z","updated_at":"2026-11-20T12:00:00Z","dependencies":[{"issue_id":"web-1","depends_on_id":"api-1","type":"blocks"}]}`,
		`{"id":"api-done","title":"Done task","status":"closed","priority":2,"issue_type":"task","source_repo":"api","labels":["api"],"created_at":"2026-11-01T12:00:00Z","updated_at":"2026-11-20T12:00:00Z","closed_at":"2026-11-20T12:00:00Z"}`,
	}, "\n") + "\n"
	sprints := fmt.Sprintf(`{"id":"sp-w33","name":"Wave 33 Sprint","start_date":%q,"end_date":%q,"bead_ids":["api-1","web-1","api-done"]}`+"\n", sprintStart, sprintEnd)
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(v2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(beadsDir, "sprints.jsonl"), []byte(sprints), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".beads/issues.jsonl", ".beads/sprints.jsonl")
	runGit("commit", "-m", "v2")

	outDir := t.TempDir()

	// P23-3: --export-graph --diff-since rejected cleanly on non-HTML (.svg) and invalid ref fails cleanly.
	_, svgErrOut, svgErr := runCommandWithTimeout(t, repo, exe, "--export-graph", filepath.Join(outDir, "graph.svg"), "--diff-since", "HEAD~1")
	if svgErr == nil || !strings.Contains(svgErrOut, "HTML") {
		t.Fatalf("P23-3 expected non-HTML --export-graph --diff-since error mentioning HTML, got err=%v stderr=%q", svgErr, svgErrOut)
	}
	if _, _, badRefErr := runCommandWithTimeout(t, repo, exe, "--export-graph", filepath.Join(outDir, "bad.html"), "--diff-since", "nonexistent-ref-w33"); badRefErr == nil {
		t.Fatalf("P23-3 expected invalid --diff-since ref to fail on --export-graph")
	}

	// Save baseline so W33-1 pruning + W33-4 executive drift both fire.
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--save-baseline", "w33 baseline"); err != nil {
		t.Fatalf("--save-baseline failed: %v\n%s", err, stderr)
	}

	// W33-1: Re-exporting --export-pages into the same directory without --diff-since / without baseline
	// MUST prune stale data/diff.json and data/drift.json from disk AND coi-serviceworker.js OFFLINE_ASSETS!
	pagesDir := filepath.Join(outDir, "pages-prune")
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export-pages", pagesDir, "--diff-since", "HEAD~1"); err != nil {
		t.Fatalf("--export-pages pass 1 failed: %v\n%s", err, stderr)
	}
	for _, rel := range []string{"data/diff.json", "data/drift.json"} {
		if _, err := os.Stat(filepath.Join(pagesDir, rel)); err != nil {
			t.Fatalf("W33-1 precondition missing %s: %v", rel, err)
		}
	}
	swBefore, _ := os.ReadFile(filepath.Join(pagesDir, "coi-serviceworker.js"))
	if !strings.Contains(string(swBefore), `"data/diff.json"`) || !strings.Contains(string(swBefore), `"data/drift.json"`) {
		t.Fatalf("W33-1 precondition: sw1 missing diff.json or drift.json")
	}

	// W33-4: Verify --export-md, --export html, and --priority-brief emit Active Sprint, Baseline Drift, Cross-Repo Flow, and Label Cascades!
	mdPath := filepath.Join(outDir, "report.md")
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export-md", mdPath); err != nil {
		t.Fatalf("--export-md failed: %v\n%s", err, stderr)
	}
	mdRaw, _ := os.ReadFile(mdPath)
	for _, want := range []string{"### Active Sprint Progress", "Wave 33 Sprint", "### Baseline Drift", "### Cross-Repo Dependency Flow", "### Cross-Label Blockage Cascades"} {
		if !strings.Contains(string(mdRaw), want) {
			t.Fatalf("W33-4 --export-md missing %q:\n%s", want, string(mdRaw))
		}
	}

	htmlPath := filepath.Join(outDir, "report.html")
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export", htmlPath, "--export-format", "html"); err != nil {
		t.Fatalf("--export html failed: %v\n%s", err, stderr)
	}
	htmlRaw, _ := os.ReadFile(htmlPath)
	for _, want := range []string{"<h3>Active Sprint Progress</h3>", "Wave 33 Sprint", "<h3>Baseline Drift</h3>", "<h3>Cross-Repo Dependency Flow</h3>", "<h3>Cross-Label Blockage Cascades</h3>"} {
		if !strings.Contains(string(htmlRaw), want) {
			t.Fatalf("W33-4 --export html missing %q", want)
		}
	}

	briefPath := filepath.Join(outDir, "brief.md")
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--priority-brief", briefPath); err != nil {
		t.Fatalf("--priority-brief failed: %v\n%s", err, stderr)
	}
	briefRaw, _ := os.ReadFile(briefPath)
	for _, want := range []string{"## 🏃 Active Sprint Progress", "Wave 33 Sprint", "## 📉 Baseline Drift", "## 🔀 Cross-Repo Dependency Flow", "## 🏷️ Cross-Label Blockage Cascades"} {
		if !strings.Contains(string(briefRaw), want) {
			t.Fatalf("W33-4 --priority-brief missing %q:\n%s", want, string(briefRaw))
		}
	}

	// W33-4 + P24A-1 + P24A-2: Verify repo-scoped --export-md --repo api NEVER leaks hidden "web" label into
	// Cross-Label Blockage Cascades AND reports Partial (skipped checks) for unscoped saved baseline!
	scopedMDPath := filepath.Join(outDir, "scoped-api.md")
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export-md", scopedMDPath, "--repo", "api"); err != nil {
		t.Fatalf("P24A-1/2 --export-md --repo api failed: %v\n%s", err, stderr)
	}
	scopedMDRaw, _ := os.ReadFile(scopedMDPath)
	if strings.Contains(string(scopedMDRaw), "Cross-Label Blockage Cascades") && strings.Contains(string(scopedMDRaw), "`web`") {
		t.Fatalf("P24A-1 regression: --export-md --repo api leaked hidden web label into Cross-Label Blockage Cascades:\n%s", string(scopedMDRaw))
	}
	if !strings.Contains(string(scopedMDRaw), "skipped") || strings.Contains(string(scopedMDRaw), "Clean (no drift)") {
		t.Fatalf("P24A-2 regression: --export-md --repo api reported Clean instead of skipped checks for unscoped baseline:\n%s", string(scopedMDRaw))
	}

	// Now remove the temp repo's baseline file and re-export --export-pages WITHOUT --diff-since -> stale companions pruned!
	if err := os.Remove(filepath.Join(repo, ".bv", "baseline.json")); err != nil {
		t.Fatalf("remove temp baseline: %v", err)
	}
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export-pages", pagesDir); err != nil {
		t.Fatalf("--export-pages pass 2 failed: %v\n%s", err, stderr)
	}
	for _, rel := range []string{"data/diff.json", "data/drift.json"} {
		if _, err := os.Stat(filepath.Join(pagesDir, rel)); !os.IsNotExist(err) {
			t.Fatalf("W33-1 regression: stale %s was NOT pruned on re-export", rel)
		}
	}
	swAfter, _ := os.ReadFile(filepath.Join(pagesDir, "coi-serviceworker.js"))
	if strings.Contains(string(swAfter), `"data/diff.json"`) || strings.Contains(string(swAfter), `"data/drift.json"`) {
		t.Fatalf("W33-1 regression: stale diff.json/drift.json still in coi-serviceworker.js OFFLINE_ASSETS")
	}

	// W33-1: --agent-brief re-export without --diff-since prunes stale diff.json!
	agentDir := filepath.Join(outDir, "agent-prune")
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--agent-brief", agentDir, "--diff-since", "HEAD~1"); err != nil {
		t.Fatalf("--agent-brief pass 1 failed: %v\n%s", err, stderr)
	}
	if _, err := os.Stat(filepath.Join(agentDir, "diff.json")); err != nil {
		t.Fatalf("W33-1 agent-brief pass 1 missing diff.json: %v", err)
	}
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--agent-brief", agentDir); err != nil {
		t.Fatalf("--agent-brief pass 2 failed: %v\n%s", err, stderr)
	}
	if _, err := os.Stat(filepath.Join(agentDir, "diff.json")); !os.IsNotExist(err) {
		t.Fatalf("W33-1 regression: stale agent-brief diff.json was NOT pruned on re-export")
	}
}

// TestMetamorphic_MR12_HistoryCatalogLosslessAndDeterministic proves RC-C42 / MR-12:
//  1. Shared commit metadata (`commit_catalog`) and related bead metadata (`bead_catalog`)
//     hydrate losslessly field-for-field to the exact un-deduplicated records.
//  2. Legacy flat `history.json` payloads without `commit_catalog` or `bead_catalog` hydrate
//     to the exact same records.
//  3. Compact catalog serialization shrinks `data/history.json` materially vs flat indented JSON
//     and stays bit-identical across repeated `SOURCE_DATE_EPOCH` exports.
//  4. Live repository `--export-pages` obeys the WS-25 size caps (`history_json < 1.2 MB`,
//     `labels_json <= 650 KB`, `bundle_total <= 23.0 MB`) with zero lost commit/related metadata.
func TestMetamorphic_MR12_HistoryCatalogLosslessAndDeterministic(t *testing.T) {
	exe := buildTestBinary(t)

	// Part 1: Synthetic multi-bead overlapping-commit & related-work repository.
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=MR12 Author",
			"GIT_AUTHOR_EMAIL=mr12@example.com",
			"GIT_COMMITTER_NAME=MR12 Author",
			"GIT_COMMITTER_EMAIL=mr12@example.com",
			"GIT_AUTHOR_DATE=2026-11-20T12:00:00Z",
			"GIT_COMMITTER_DATE=2026-11-20T12:00:00Z",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(repo, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	issues := strings.Join([]string{
		`{"id":"MR12-1","title":"Shared auth session middleware refactor with extended descriptive title","status":"open","priority":1,"issue_type":"task","created_at":"2026-11-19T10:00:00Z","updated_at":"2026-11-20T12:00:00Z"}`,
		`{"id":"MR12-2","title":"Shared auth token verifier cleanup with extended descriptive title","status":"open","priority":1,"issue_type":"task","created_at":"2026-11-19T10:00:00Z","updated_at":"2026-11-20T12:00:00Z"}`,
		`{"id":"MR12-3","title":"Shared auth audit logging hardening with extended descriptive title","status":"in_progress","priority":2,"issue_type":"task","created_at":"2026-11-19T10:00:00Z","updated_at":"2026-11-20T12:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".beads", "issues.jsonl"), []byte(issues), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "auth.go"), []byte("package auth\nfunc Verify() bool { return true }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "feat(MR12-1, MR12-2, MR12-3): wire shared auth middleware and token verifier")
	if err := os.WriteFile(filepath.Join(repo, "auth.go"), []byte("package auth\nfunc Verify() bool { return true }\nfunc Audit() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "auth.go")
	runGit("commit", "-m", "fix(MR12-1, MR12-2, MR12-3): tighten shared auth audit checks")

	t.Run("synthetic_lossless_and_deterministic", func(t *testing.T) {
		t.Setenv("SOURCE_DATE_EPOCH", "1764000000")
		out1 := filepath.Join(t.TempDir(), "pages-1")
		out2 := filepath.Join(t.TempDir(), "pages-2")
		for _, outDir := range []string{out1, out2} {
			if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--export-pages", outDir, "--no-hooks"); err != nil {
				t.Fatalf("--export-pages %s failed: %v\n%s", outDir, err, stderr)
			}
		}
		for _, rel := range []string{"data/history.json", "data/meta.json", "data/triage.json", "data/graph_layout.json", "coi-serviceworker.js"} {
			b1, err1 := os.ReadFile(filepath.Join(out1, rel))
			b2, err2 := os.ReadFile(filepath.Join(out2, rel))
			if err1 != nil || err2 != nil {
				t.Fatalf("read %s: err1=%v err2=%v", rel, err1, err2)
			}
			if !bytes.Equal(b1, b2) {
				t.Fatalf("MR-12 determinism violation: %s differed across repeated SOURCE_DATE_EPOCH exports", rel)
			}
		}

		histRaw, err := os.ReadFile(filepath.Join(out1, "data", "history.json"))
		if err != nil {
			t.Fatalf("read synthetic data/history.json: %v", err)
		}
		if bytes.Contains(histRaw, []byte("\n  ")) {
			t.Fatalf("MR-12 regression: data/history.json still contains 2-space pretty indentation")
		}
		var hist TimeTravelHistory
		if err := json.Unmarshal(histRaw, &hist); err != nil {
			t.Fatalf("unmarshal synthetic data/history.json: %v", err)
		}
		if len(hist.CommitCatalog) == 0 {
			t.Fatalf("MR-12 regression: expected non-empty commit_catalog in data/history.json")
		}
		if len(hist.BeadCatalog) == 0 {
			t.Fatalf("MR-12 regression: expected non-empty bead_catalog in data/history.json")
		}

		// Build equivalent legacy flat payload (no catalogs) and assert:
		// (a) compact catalog JSON is strictly smaller than flat pretty JSON;
		// (b) HydrateBeadCommits/HydrateBeadRelated yield field-for-field equality on BOTH forms.
		flat := hist
		flat.CommitCatalog = nil
		flat.BeadCatalog = nil
		flat.Histories = make(map[string]*TimeTravelBeadHistory, len(hist.Histories))
		for beadID, bh := range hist.Histories {
			hydCommits := hist.HydrateBeadCommits(beadID)
			hydRelated := hist.HydrateBeadRelated(beadID)
			if len(hydCommits) != len(bh.Commits) {
				t.Fatalf("bead %s commit count mismatch: %d vs %d", beadID, len(hydCommits), len(bh.Commits))
			}
			for i, c := range hydCommits {
				if c.SHA == "" || c.ShortSHA == "" || c.Message == "" || c.Author == "" || c.Timestamp == "" {
					t.Fatalf("bead %s commit[%d] failed lossless hydration: %+v", beadID, i, c)
				}
				// Raw deduplicated entry must omit catalog-identical fields.
				rawC := bh.Commits[i]
				if rawC.Message != "" || rawC.Author != "" || rawC.Timestamp != "" || rawC.ShortSHA != "" {
					t.Fatalf("bead %s commit[%d] did not deduplicate shared metadata into commit_catalog: %+v", beadID, i, rawC)
				}
			}
			for i, r := range hydRelated {
				if r.BeadID == "" || r.Title == "" || r.Status == "" {
					t.Fatalf("bead %s related[%d] failed lossless hydration: %+v", beadID, i, r)
				}
				rawR := bh.Related[i]
				if rawR.Title != "" || rawR.Status != "" {
					t.Fatalf("bead %s related[%d] did not deduplicate shared metadata into bead_catalog: %+v", beadID, i, rawR)
				}
			}
			flat.Histories[beadID] = &TimeTravelBeadHistory{
				Commits: hydCommits,
				Related: hydRelated,
			}
		}
		flatPretty, err := json.MarshalIndent(&flat, "", "  ")
		if err != nil {
			t.Fatalf("marshal flat history: %v", err)
		}
		if len(histRaw) >= len(flatPretty) {
			t.Fatalf("MR-12 regression: compact deduplicated history.json (%d B) did not shrink below flat indented (%d B)", len(histRaw), len(flatPretty))
		}
		// Legacy flat payload round-trip through JSON must hydrate identically.
		var legacyDecoded TimeTravelHistory
		if err := json.Unmarshal(flatPretty, &legacyDecoded); err != nil {
			t.Fatalf("unmarshal legacy flat history: %v", err)
		}
		for beadID := range hist.Histories {
			if !reflect.DeepEqual(hist.HydrateBeadCommits(beadID), legacyDecoded.HydrateBeadCommits(beadID)) {
				t.Fatalf("MR-12 mismatch on commits for %s:\ncatalog=%+v\nlegacy=%+v", beadID, hist.HydrateBeadCommits(beadID), legacyDecoded.HydrateBeadCommits(beadID))
			}
			if !reflect.DeepEqual(hist.HydrateBeadRelated(beadID), legacyDecoded.HydrateBeadRelated(beadID)) {
				t.Fatalf("MR-12 mismatch on related for %s:\ncatalog=%+v\nlegacy=%+v", beadID, hist.HydrateBeadRelated(beadID), legacyDecoded.HydrateBeadRelated(beadID))
			}
		}
	})

	// Part 2: Verify live repository export obeys WS-25 size caps and losslessly hydrates all exported beads.
	t.Run("live_repo_size_caps_and_hydration", func(t *testing.T) {
		if testing.Short() {
			t.Skip("skipping live repository export size check in -short mode")
		}
		repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			t.Fatalf("resolve repo root: %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(repoRoot, ".git")); statErr != nil {
			t.Skipf("live repo .git unavailable: %v", statErr)
		}
		if _, statErr := os.Stat(filepath.Join(repoRoot, ".beads", "issues.jsonl")); statErr != nil {
			t.Skipf("live repo .beads/issues.jsonl unavailable: %v", statErr)
		}
		liveOut := filepath.Join(t.TempDir(), "live-pages")
		liveCtx, liveCancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer liveCancel()
		liveCmd := exec.CommandContext(liveCtx, exe, "--export-pages", liveOut, "--no-hooks")
		liveCmd.Dir = repoRoot
		if liveCombined, err := liveCmd.CombinedOutput(); err != nil {
			t.Fatalf("live repo --export-pages failed: %v\n%s", err, string(liveCombined))
		}
		var liveTotal int64
		if err := filepath.Walk(liveOut, func(_ string, info os.FileInfo, walkErr error) error {
			if walkErr == nil && !info.IsDir() {
				liveTotal += info.Size()
			}
			return walkErr
		}); err != nil {
			t.Fatalf("walk live bundle: %v", err)
		}
		liveHistRaw, err := os.ReadFile(filepath.Join(liveOut, "data", "history.json"))
		if err != nil {
			t.Fatalf("read live history.json: %v", err)
		}
		liveLabelsRaw, err := os.ReadFile(filepath.Join(liveOut, "data", "labels.json"))
		if err != nil {
			t.Fatalf("read live labels.json: %v", err)
		}
		if len(liveHistRaw) >= 1_200_000 {
			t.Fatalf("MR-12 live size cap violated: history.json = %d B (want < 1,200,000 B)", len(liveHistRaw))
		}
		if len(liveLabelsRaw) > 650_000 {
			t.Fatalf("MR-12 live size cap violated: labels.json = %d B (want <= 650,000 B)", len(liveLabelsRaw))
		}
		if liveTotal > 23_000_000 {
			t.Fatalf("MR-12 live size cap violated: bundle_total = %d B (want <= 23,000,000 B)", liveTotal)
		}
		var liveHist TimeTravelHistory
		if err := json.Unmarshal(liveHistRaw, &liveHist); err != nil {
			t.Fatalf("unmarshal live history.json: %v", err)
		}
		if len(liveHist.Histories) < 500 || len(liveHist.CommitCatalog) == 0 || len(liveHist.BeadCatalog) == 0 {
			t.Fatalf("live history.json unexpected shape: histories=%d commit_catalog=%d bead_catalog=%d",
				len(liveHist.Histories), len(liveHist.CommitCatalog), len(liveHist.BeadCatalog))
		}
		for beadID := range liveHist.Histories {
			for _, c := range liveHist.HydrateBeadCommits(beadID) {
				if c.SHA == "" || c.ShortSHA == "" {
					t.Fatalf("live bead %s commit hydration missing sha/short_sha: %+v", beadID, c)
				}
			}
			for _, r := range liveHist.HydrateBeadRelated(beadID) {
				if r.BeadID == "" || r.Title == "" || r.Status == "" {
					t.Fatalf("live bead %s related hydration missing bead_id/title/status: %+v", beadID, r)
				}
			}
		}
	})
}

// TestRobotCommandDocs_RC_C43_CheckDepRemovalAndInsightsKeyFields guards the in-process
// robotCommandDocs registry against losing removal key_fields on robot-check-dep or
// high_risk/cross_repo_flow on robot-insights.
func TestRobotCommandDocs_RC_C43_CheckDepRemovalAndInsightsKeyFields(t *testing.T) {
	docs := robotCommandDocs()
	cd, ok := docs["robot-check-dep"]
	if !ok {
		t.Fatal("robotCommandDocs missing robot-check-dep")
	}
	if !strings.Contains(cd.Flag, "remove:") {
		t.Fatalf("robot-check-dep Flag %q missing remove: syntax", cd.Flag)
	}
	cdSet := make(map[string]bool, len(cd.KeyFields))
	for _, f := range cd.KeyFields {
		cdSet[f] = true
	}
	for _, want := range []string{
		"results[].operation",
		"results[].can_remove",
		"results[].exists",
		"results[].cycles_before",
		"results[].cycles_after",
		"results[].cycles_broken",
		"results[].would_break_all_cycles",
		"results[].newly_unblocked",
	} {
		if !cdSet[want] {
			t.Fatalf("robot-check-dep KeyFields missing %q: %v", want, cd.KeyFields)
		}
	}
	ins, ok := docs["robot-insights"]
	if !ok {
		t.Fatal("robotCommandDocs missing robot-insights")
	}
	inSet := make(map[string]bool, len(ins.KeyFields))
	for _, f := range ins.KeyFields {
		inSet[f] = true
	}
	for _, want := range []string{"high_risk", "cross_repo_flow"} {
		if !inSet[want] {
			t.Fatalf("robot-insights KeyFields missing %q: %v", want, ins.KeyFields)
		}
	}
}

func TestPass26_Wave35_CheckDepTruncatedAgentBriefCompactAndCatalogSeeding(t *testing.T) {
	// 1. P26-A5: HydrateBeadCommit derives ShortSHA for <7-char SHAs matching viewer.js.
	var h TimeTravelHistory
	shortHyd := h.HydrateBeadCommit(TimeTravelBeadCommit{SHA: "abc12"})
	if shortHyd.ShortSHA != "abc12" {
		t.Fatalf("P26-A5 HydrateBeadCommit short SHA = %q, want %q", shortHyd.ShortSHA, "abc12")
	}

	// 2. P26-A10: generateJQHelpers includes commit_catalog & bead_catalog hydration snippets.
	helpers := generateJQHelpers()
	if !strings.Contains(helpers, "commit_catalog") || !strings.Contains(helpers, "bead_catalog") {
		t.Fatalf("P26-A10 generateJQHelpers missing commit_catalog/bead_catalog hydration recipes")
	}

	// 3. W35-3: --robot-check-dep emits cycles_truncated=true on K6 clique and schema advertises it.
	schema := robotCheckDepOutputSchema()
	props := schema["properties"].(map[string]interface{})["results"].(map[string]interface{})["items"].(map[string]interface{})["properties"].(map[string]interface{})
	if _, ok := props["cycles_truncated"]; !ok {
		t.Fatalf("W35-3 robotCheckDepOutputSchema missing cycles_truncated property")
	}

	exe := buildTestBinary(t)
	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var lines []string
	// 102 disjoint 2-cycles (>100 maxCycles cap) so Tarjan SCC enumeration genuinely truncates.
	for i := 0; i < 102; i++ {
		a := fmt.Sprintf("C%03d-A", i)
		b := fmt.Sprintf("C%03d-B", i)
		lines = append(lines,
			fmt.Sprintf(`{"id":%q,"title":"Node %s","status":"open","priority":1,"issue_type":"task","created_at":"2026-11-25T10:00:00Z","updated_at":"2026-11-25T10:00:00Z","dependencies":[{"issue_id":%q,"depends_on_id":%q,"type":"blocks"}]}`, a, a, a, b),
			fmt.Sprintf(`{"id":%q,"title":"Node %s","status":"open","priority":1,"issue_type":"task","created_at":"2026-11-25T10:00:00Z","updated_at":"2026-11-25T10:00:00Z","dependencies":[{"issue_id":%q,"depends_on_id":%q,"type":"blocks"}]}`, b, b, b, a),
		)
	}
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runCommandWithTimeout(t, repo, exe, "--robot-check-dep", "remove:C000-A:C000-B")
	if err != nil {
		t.Fatalf("--robot-check-dep remove:C000-A:C000-B failed: %v\n%s", err, stderr)
	}
	var out struct {
		Results []struct {
			CyclesTruncated *bool  `json:"cycles_truncated"`
			Warning         string `json:"warning"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("decode check-dep output: %v\n%s", err, stdout)
	}
	if len(out.Results) != 1 || out.Results[0].CyclesTruncated == nil || !*out.Results[0].CyclesTruncated {
		t.Fatalf("W35-3 expected cycles_truncated=true in --robot-check-dep output, got %+v", out.Results)
	}
	if !strings.Contains(strings.ToLower(out.Results[0].Warning), "inconclusive") {
		t.Fatalf("W35-3 expected inconclusive truncation warning, got %q", out.Results[0].Warning)
	}

	// 4. P26-A10: --agent-brief --pages-include-history writes compact history.json (no pretty indentation).
	runGit := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = repo
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if b, gErr := c.CombinedOutput(); gErr != nil {
			t.Fatalf("git %v failed: %v\n%s", args, gErr, string(b))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nfunc Run() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "feat(C000-A, C000-B): seed app")
	briefDir := filepath.Join(t.TempDir(), "brief")
	if _, stderr, err := runCommandWithTimeout(t, repo, exe, "--agent-brief", briefDir, "--pages-include-history", "--no-hooks"); err != nil {
		t.Fatalf("--agent-brief failed: %v\n%s", err, stderr)
	}
	briefHist, err := os.ReadFile(filepath.Join(briefDir, "history.json"))
	if err != nil {
		t.Fatalf("read agent-brief history.json: %v", err)
	}
	if bytes.Contains(briefHist, []byte("\n  ")) {
		t.Fatalf("P26-A10 --agent-brief history.json still contains pretty 2-space indentation")
	}
}

func TestWave36_GlobalGraphRootAndPagesHistoryTimeout(t *testing.T) {
	// 1. W36-1: cliModifierFlagRules(true) allows --robot-history-timeout-ms with --pages.
	hasRule := func(isNonTUI bool, modifier, primary string) bool {
		for _, r := range cliModifierFlagRules(isNonTUI) {
			if r.modifier == modifier {
				if primary == "" {
					return true
				}
				for _, p := range r.requires {
					if p == primary {
						return true
					}
				}
				return false
			}
		}
		return false
	}
	if !hasRule(true, "robot-history-timeout-ms", "pages") {
		t.Fatalf("W36-1 expected cliModifierFlagRules(true) to allow --robot-history-timeout-ms with --pages")
	}
	// W36-5: --graph-root allowed for all scoped non-TUI commands AND unrestricted in TUI mode (isNonTUI=false).
	for _, primary := range []string{"robot-plan", "robot-insights", "robot-forecast", "robot-capacity", "export-md", "agent-brief"} {
		if !hasRule(true, "graph-root", primary) {
			t.Fatalf("W36-5 expected cliModifierFlagRules(true) to allow --graph-root with --%s", primary)
		}
	}
	if hasRule(false, "graph-root", "") {
		t.Fatalf("W36-5 expected TUI mode (isNonTUI=false) not to reject --graph-root")
	}

	// 2. W36-5 + W36-4 E2E binary proof: epic-A subgraph vs external blocker EXT-1 and unrelated UNREL-1.
	exe := buildTestBinary(t)
	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	issuesJSONL := strings.Join([]string{
		`{"id":"EXT-1","title":"External prerequisite","status":"open","priority":1,"issue_type":"task","created_at":"2026-11-25T10:00:00Z","updated_at":"2026-11-25T10:00:00Z"}`,
		`{"id":"EPIC-A","title":"Auth epic root","status":"open","priority":1,"issue_type":"epic","created_at":"2026-11-25T10:00:00Z","updated_at":"2026-11-25T10:00:00Z"}`,
		`{"id":"A-1","title":"Auth core task","status":"open","priority":1,"issue_type":"task","created_at":"2026-11-25T10:00:00Z","updated_at":"2026-11-25T10:00:00Z","dependencies":[{"issue_id":"A-1","depends_on_id":"EPIC-A","type":"parent-child"}]}`,
		`{"id":"A-2","title":"Auth blocked by A-1 and EXT-1","status":"open","priority":2,"issue_type":"task","created_at":"2026-11-25T10:00:00Z","updated_at":"2026-11-25T10:00:00Z","dependencies":[{"issue_id":"A-2","depends_on_id":"A-1","type":"blocks"},{"issue_id":"A-2","depends_on_id":"EXT-1","type":"blocks"}]}`,
		`{"id":"A-3","title":"Auth leaf unblocked by A-1","status":"open","priority":2,"issue_type":"task","created_at":"2026-11-25T10:00:00Z","updated_at":"2026-11-25T10:00:00Z","dependencies":[{"issue_id":"A-3","depends_on_id":"A-1","type":"blocks"}]}`,
		`{"id":"UNREL-1","title":"Unrelated billing task","status":"open","priority":0,"issue_type":"task","created_at":"2026-11-25T10:00:00Z","updated_at":"2026-11-25T10:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	// Unknown --graph-root must fail closed with "Root issue not found".
	_, unknownStderr, unknownErr := runCommandWithTimeout(t, repo, exe, "--robot-plan", "--graph-root", "NO-SUCH-ROOT")
	if unknownErr == nil || !strings.Contains(unknownStderr, "Root issue not found") {
		t.Fatalf("W36-5 expected fail-closed Root issue not found for unknown root, err=%v stderr=%q", unknownErr, unknownStderr)
	}

	// --robot-plan --graph-root EPIC-A excludes UNREL-1 and EXT-1 from plan while keeping A-2 blocked by EXT-1!
	planOut, planErrStr, err := runCommandWithTimeout(t, repo, exe, "--robot-plan", "--graph-root", "EPIC-A")
	if err != nil {
		t.Fatalf("--robot-plan --graph-root EPIC-A failed: %v\n%s", err, planErrStr)
	}
	if strings.Contains(planOut, "UNREL-1") {
		t.Fatalf("W36-5 --robot-plan --graph-root EPIC-A leaked UNREL-1:\n%s", planOut)
	}
	if !strings.Contains(planOut, "EPIC-A") || !strings.Contains(planOut, "A-1") {
		t.Fatalf("W36-5 --robot-plan --graph-root EPIC-A missing expected subgraph issues:\n%s", planOut)
	}

	// --robot-insights --graph-root EPIC-A scopes metrics to EPIC-A descendants.
	insOut, insErrStr, err := runCommandWithTimeout(t, repo, exe, "--robot-insights", "--graph-root", "EPIC-A")
	if err != nil {
		t.Fatalf("--robot-insights --graph-root EPIC-A failed: %v\n%s", err, insErrStr)
	}
	if strings.Contains(insOut, "UNREL-1") {
		t.Fatalf("W36-5 --robot-insights --graph-root EPIC-A leaked UNREL-1:\n%s", insOut)
	}

	// --robot-forecast all --graph-root EPIC-A excludes UNREL-1 and EXT-1.
	fcOut, fcErrStr, err := runCommandWithTimeout(t, repo, exe, "--robot-forecast", "all", "--graph-root", "EPIC-A")
	if err != nil {
		t.Fatalf("--robot-forecast all --graph-root EPIC-A failed: %v\n%s", err, fcErrStr)
	}
	if strings.Contains(fcOut, "UNREL-1") || strings.Contains(fcOut, "EXT-1") {
		t.Fatalf("W36-5 --robot-forecast --graph-root EPIC-A leaked outside issues:\n%s", fcOut)
	}
	if !strings.Contains(fcOut, "A-1") {
		t.Fatalf("W36-5 --robot-forecast --graph-root EPIC-A missing A-1:\n%s", fcOut)
	}

	// --export-md --graph-root EPIC-A excludes UNREL-1 and includes W36-4 Structural Unlock Plan.
	mdPath := filepath.Join(t.TempDir(), "epic_a.md")
	if _, mdErrStr, err := runCommandWithTimeout(t, repo, exe, "--export-md", mdPath, "--graph-root", "EPIC-A", "--no-hooks"); err != nil {
		t.Fatalf("--export-md --graph-root EPIC-A failed: %v\n%s", err, mdErrStr)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read exported md: %v", err)
	}
	mdStr := string(mdBytes)
	if strings.Contains(mdStr, "UNREL-1") {
		t.Fatalf("W36-5 --export-md --graph-root EPIC-A leaked UNREL-1:\n%s", mdStr)
	}
	if !strings.Contains(mdStr, "Top-K Unlock Sequence") {
		t.Fatalf("W36-4 --export-md missing Top-K Unlock Sequence:\n%s", mdStr)
	}

	// --agent-brief --graph-root EPIC-A populates brief.md with Structural Unlock Plan + Parallel Execution Tracks without UNREL-1.
	briefDir := filepath.Join(t.TempDir(), "epic_a_brief")
	if _, bErrStr, err := runCommandWithTimeout(t, repo, exe, "--agent-brief", briefDir, "--graph-root", "EPIC-A", "--no-hooks"); err != nil {
		t.Fatalf("--agent-brief --graph-root EPIC-A failed: %v\n%s", err, bErrStr)
	}
	briefBytes, err := os.ReadFile(filepath.Join(briefDir, "brief.md"))
	if err != nil {
		t.Fatalf("read brief.md: %v", err)
	}
	briefStr := string(briefBytes)
	if strings.Contains(briefStr, "UNREL-1") {
		t.Fatalf("W36-5 --agent-brief --graph-root EPIC-A leaked UNREL-1:\n%s", briefStr)
	}
	for _, want := range []string{"## 🔓 Structural Unlock Plan", "## 🛤️ Parallel Execution Tracks"} {
		if !strings.Contains(briefStr, want) {
			t.Fatalf("W36-4 --agent-brief brief.md missing %q:\n%s", want, briefStr)
		}
	}

	// --debug-render list --graph-root EPIC-A excludes UNREL-1.
	dbgOut, dbgErrStr, err := runCommandWithTimeout(t, repo, exe, "--debug-render", "list", "--graph-root", "EPIC-A")
	if err != nil {
		t.Fatalf("--debug-render list --graph-root EPIC-A failed: %v\n%s", err, dbgErrStr)
	}
	if strings.Contains(dbgOut, "UNREL-1") {
		t.Fatalf("W36-5 --debug-render list --graph-root EPIC-A leaked UNREL-1:\n%s", dbgOut)
	}

	// P28-A2: --graph-root + --recipe (with MaxItems) must NOT starve on higher-priority out-of-epic issues
	// and must NOT leak out-of-epic issues into --robot-insights!
	bvDir := filepath.Join(repo, ".bv")
	if err := os.MkdirAll(bvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	recipesYAML := "recipes:\n  top1:\n    description: Top 1 by priority\n    sort:\n      field: priority\n      direction: asc\n    view:\n      max_items: 1\n"
	if err := os.WriteFile(filepath.Join(bvDir, "recipes.yaml"), []byte(recipesYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	// UNREL-1 is P0 (higher priority than EPIC-A P1); without P28-A2, MaxItems:1 would pick UNREL-1 and return 0 items!
	recPlanOut, recPlanErr, err := runCommandWithTimeout(t, repo, exe, "--robot-plan", "--graph-root", "EPIC-A", "--recipe", "top1")
	if err != nil {
		t.Fatalf("P28-A2 --robot-plan --graph-root EPIC-A --recipe top1 failed: %v\n%s", err, recPlanErr)
	}
	if strings.Contains(recPlanOut, "UNREL-1") || strings.Contains(recPlanOut, "EXT-1") {
		t.Fatalf("P28-A2 --robot-plan --graph-root + --recipe leaked out-of-epic issues:\n%s", recPlanOut)
	}
	if !strings.Contains(recPlanOut, "EPIC-A") && !strings.Contains(recPlanOut, "A-1") {
		t.Fatalf("P28-A2 --recipe top1 (MaxItems:1) starved under --graph-root EPIC-A:\n%s", recPlanOut)
	}

	// P28-A4: --save-baseline and --check-drift accept --graph-root and preserve BaselineScope.GraphRoot!
	if _, blErr, err := runCommandWithTimeout(t, repo, exe, "--save-baseline", "epic-a-base", "--graph-root", "EPIC-A"); err != nil {
		t.Fatalf("P28-A4 --save-baseline --graph-root EPIC-A failed: %v\n%s", err, blErr)
	}
	driftOut, driftErr, err := runCommandWithTimeout(t, repo, exe, "--check-drift", "--robot-drift", "--graph-root", "EPIC-A")
	if err != nil {
		t.Fatalf("P28-A4 --check-drift --robot-drift --graph-root EPIC-A failed: %v\n%s", err, driftErr)
	}
	if strings.Contains(driftOut, "scope does not match") {
		t.Fatalf("P28-A4 --check-drift --graph-root EPIC-A reported scope mismatch against its own baseline:\n%s", driftOut)
	}

	// P28-A1: --diff-since + --graph-root scopes historical snapshot (and gracefully handles root absent in base commit!).
	runGit := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = repo
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if b, gErr := c.CombinedOutput(); gErr != nil {
			t.Fatalf("git %v failed: %v\n%s", args, gErr, string(b))
		}
	}
	runGit("init", "-b", "main")
	// Commit 1: only UNREL-1 and EXT-1 existed (EPIC-A not created yet!)
	baseJSONL := strings.Join([]string{
		`{"id":"EXT-1","title":"External prerequisite","status":"open","priority":1,"issue_type":"task","created_at":"2026-11-24T10:00:00Z","updated_at":"2026-11-24T10:00:00Z"}`,
		`{"id":"UNREL-1","title":"Unrelated billing task","status":"open","priority":0,"issue_type":"task","created_at":"2026-11-24T10:00:00Z","updated_at":"2026-11-24T10:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(baseJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".beads/issues.jsonl")
	runGit("commit", "-m", "base without EPIC-A")
	// Commit 2: add EPIC-A subgraph
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".beads/issues.jsonl")
	runGit("commit", "-m", "add EPIC-A subgraph")

	diffOut, diffErr, err := runCommandWithTimeout(t, repo, exe, "--diff-since", "HEAD~1", "--robot-diff", "--graph-root", "EPIC-A")
	if err != nil {
		t.Fatalf("P28-A1 --diff-since HEAD~1 --robot-diff --graph-root EPIC-A failed: %v\n%s", err, diffErr)
	}
	if strings.Contains(diffOut, "UNREL-1") {
		t.Fatalf("P28-A1 --diff-since --graph-root EPIC-A leaked UNREL-1:\n%s", diffOut)
	}
	var parsedDiff struct {
		FromDataHash string `json:"from_data_hash"`
		Diff         struct {
			NewIssues []struct {
				ID string `json:"id"`
			} `json:"new_issues"`
			RemovedIssues []struct {
				ID string `json:"id"`
			} `json:"removed_issues"`
			Summary struct {
				IssuesAdded   int `json:"issues_added"`
				IssuesRemoved int `json:"issues_removed"`
			} `json:"summary"`
		} `json:"diff"`
	}
	if err := json.Unmarshal([]byte(diffOut), &parsedDiff); err != nil {
		t.Fatalf("P28-A1 decode diff JSON: %v\n%s", err, diffOut)
	}
	if parsedDiff.FromDataHash != "empty" || parsedDiff.Diff.Summary.IssuesRemoved != 0 || len(parsedDiff.Diff.RemovedIssues) != 0 {
		t.Fatalf("P28-A1 expected empty historical subgraph and 0 removed issues, got %+v", parsedDiff)
	}
	gotNewIDs := make(map[string]bool, len(parsedDiff.Diff.NewIssues))
	for _, ni := range parsedDiff.Diff.NewIssues {
		gotNewIDs[ni.ID] = true
	}
	if len(gotNewIDs) != 4 || !gotNewIDs["EPIC-A"] || !gotNewIDs["A-1"] || !gotNewIDs["A-2"] || !gotNewIDs["A-3"] || gotNewIDs["EXT-1"] || gotNewIDs["UNREL-1"] {
		t.Fatalf("P28-A1 expected exact new_issues {EPIC-A, A-1, A-2, A-3}, got %+v", gotNewIDs)
	}
}

func TestPass29_And_Wave37_CLI(t *testing.T) {
	exe := buildTestBinary(t)
	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	bvDir := filepath.Join(repo, ".bv")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bvDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Pin deterministic clock via SOURCE_DATE_EPOCH so stale detection (>14d), ETA, & active sprint never flake across wall-clock days.
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	t.Setenv("SOURCE_DATE_EPOCH", fmt.Sprintf("%d", now.Unix()))
	staleAt := now.Add(-45 * 24 * time.Hour).Format(time.RFC3339)
	recentAt := now.Add(-2 * 24 * time.Hour).Format(time.RFC3339)
	sprintStart := now.Add(-5 * 24 * time.Hour).Format(time.RFC3339)
	sprintEnd := now.Add(9 * 24 * time.Hour).Format(time.RFC3339)

	issuesJSONL := strings.Join([]string{
		fmt.Sprintf(`{"id":"EPIC-A","title":"Auth epic root","status":"open","priority":1,"issue_type":"epic","labels":["auth"],"created_at":%q,"updated_at":%q}`, staleAt, recentAt),
		fmt.Sprintf(`{"id":"A-1","title":"Auth token core service","status":"open","priority":1,"issue_type":"task","labels":["auth"],"estimated_minutes":120,"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"A-1","depends_on_id":"EPIC-A","type":"parent-child"}]}`, staleAt, staleAt),
		fmt.Sprintf(`{"id":"A-2","title":"Auth callback bug fix","status":"open","priority":1,"issue_type":"bug","labels":["auth","wip"],"estimated_minutes":180,"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"A-2","depends_on_id":"A-1","type":"blocks"}]}`, recentAt, recentAt),
		fmt.Sprintf(`{"id":"A-3","title":"Auth audit logging leaf","status":"open","priority":2,"issue_type":"task","labels":["auth"],"estimated_minutes":60,"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"A-3","depends_on_id":"A-2","type":"blocks"}]}`, recentAt, recentAt),
		fmt.Sprintf(`{"id":"A-CLOSED","title":"Auth legacy migration","status":"closed","priority":2,"issue_type":"task","labels":["auth"],"created_at":%q,"updated_at":%q,"closed_at":%q,"dependencies":[{"issue_id":"A-CLOSED","depends_on_id":"EPIC-A","type":"parent-child"}]}`, staleAt, recentAt, recentAt),
		fmt.Sprintf(`{"id":"UNREL-1","title":"Unrelated billing task","status":"open","priority":0,"issue_type":"task","labels":["billing"],"estimated_minutes":60,"created_at":%q,"updated_at":%q}`, recentAt, recentAt),
		fmt.Sprintf(`{"id":"UNREL-2","title":"Unrelated ledger task","status":"open","priority":0,"issue_type":"task","labels":["billing"],"estimated_minutes":60,"created_at":%q,"updated_at":%q}`, recentAt, recentAt),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	sprintsJSONL := fmt.Sprintf(`{"id":"sprint-37","name":"Sprint 37 Auth","start_date":%q,"end_date":%q,"bead_ids":["A-1","A-2","A-3","A-CLOSED"]}`+"\n", sprintStart, sprintEnd)
	if err := os.WriteFile(filepath.Join(beadsDir, "sprints.jsonl"), []byte(sprintsJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	recipesYAML := `recipes:
  top1:
    description: Top 1 by priority
    sort:
      field: priority
      direction: asc
    view:
      max_items: 1
  closed-only:
    description: Closed issues only
    filters:
      status: [closed]
  bugs-only:
    description: Bugs only
    filters:
      type: [bug]
`
	if err := os.WriteFile(filepath.Join(bvDir, "recipes.yaml"), []byte(recipesYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// P29-2: --graph-root EPIC-A + status:[closed] / type:[bug] must NOT zero out matching descendants,
	// while [R2-D4] closed-leaf root + actionable stays fail-closed (0 actionable)!
	closedIns, closedErr, err := runCommandWithTimeout(t, repo, exe, "--robot-insights", "--graph-root", "EPIC-A", "--recipe", "closed-only")
	if err != nil {
		t.Fatalf("P29-2 --robot-insights --graph-root EPIC-A --recipe closed-only failed: %v\n%s", err, closedErr)
	}
	if !strings.Contains(closedIns, "A-CLOSED") || strings.Contains(closedIns, "UNREL-1") {
		t.Fatalf("P29-2 closed-only recipe under --graph-root EPIC-A expected A-CLOSED without UNREL-1:\n%s", closedIns)
	}
	bugsIns, bugsErr, err := runCommandWithTimeout(t, repo, exe, "--robot-insights", "--graph-root", "EPIC-A", "--recipe", "bugs-only")
	if err != nil {
		t.Fatalf("P29-2 --robot-insights --graph-root EPIC-A --recipe bugs-only failed: %v\n%s", err, bugsErr)
	}
	if !strings.Contains(bugsIns, "A-2") || strings.Contains(bugsIns, "UNREL-1") {
		t.Fatalf("P29-2 bugs-only recipe under --graph-root EPIC-A expected A-2 without UNREL-1:\n%s", bugsIns)
	}
	_, leafErr, err := runCommandWithTimeout(t, repo, exe, "--robot-plan", "--graph-root", "A-CLOSED", "--recipe", "actionable")
	if err == nil || !strings.Contains(leafErr, "Root issue not found") {
		t.Fatalf("P29-2 [R2-D4] closed-leaf under actionable must fail closed with Root issue not found, err=%v stderr=%q", err, leafErr)
	}

	// P29-3: --robot-triage, --robot-next, and --robot-graph with --graph-root EPIC-A --recipe top1 must NOT starve on P0 UNREL-1!
	for _, flagName := range []string{"--robot-triage", "--robot-next", "--robot-graph"} {
		out, errStr, err := runCommandWithTimeout(t, repo, exe, flagName, "--graph-root", "EPIC-A", "--recipe", "top1")
		if err != nil {
			t.Fatalf("P29-3 %s --graph-root EPIC-A --recipe top1 failed: %v\n%s", flagName, err, errStr)
		}
		if strings.Contains(out, "UNREL-1") || strings.Contains(out, "UNREL-2") {
			t.Fatalf("P29-3 %s --graph-root EPIC-A --recipe top1 leaked UNREL:\n%s", flagName, out)
		}
		if !strings.Contains(out, "A-1") && !strings.Contains(out, "EPIC-A") {
			t.Fatalf("P29-3 %s --graph-root EPIC-A --recipe top1 starved (expected EPIC-A/A-1):\n%s", flagName, out)
		}
	}

	// P29-4: --robot-check-dep fails closed when endpoints are outside active --graph-root scope!
	chkOut, chkErr, err := runCommandWithTimeout(t, repo, exe, "--robot-check-dep", "UNREL-1:UNREL-2", "--graph-root", "EPIC-A")
	if err != nil {
		t.Fatalf("P29-4 --robot-check-dep out-of-scope failed unexpectedly: %v\n%s", err, chkErr)
	}
	var parsedChk struct {
		AllSafe bool `json:"all_safe"`
		Results []struct {
			CanAdd    bool   `json:"can_add"`
			CanRemove bool   `json:"can_remove"`
			Exists    bool   `json:"exists"`
			Command   string `json:"command"`
			Warning   string `json:"warning"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(chkOut), &parsedChk); err != nil {
		t.Fatalf("P29-4 decode check-dep JSON: %v\n%s", err, chkOut)
	}
	if parsedChk.AllSafe || len(parsedChk.Results) != 1 {
		t.Fatalf("P29-4 expected all_safe=false and 1 result, got %+v", parsedChk)
	}
	r0 := parsedChk.Results[0]
	if r0.CanAdd || r0.CanRemove || r0.Exists || r0.Command != "" || !strings.Contains(strings.ToLower(r0.Warning), "outside active scope") {
		t.Fatalf("P29-4 expected fail-closed out-of-scope check-dep result, got %+v", r0)
	}

	// P29-6: --bead-history accepts --graph-root without modifier rejection.
	_, bhErr, _ := runCommandWithTimeout(t, repo, exe, "--bead-history", "A-1", "--graph-root", "EPIC-A")
	if strings.Contains(bhErr, "cannot be used with") || strings.Contains(bhErr, "unknown flag") {
		t.Fatalf("P29-6 --bead-history should accept --graph-root, got stderr: %s", bhErr)
	}

	// W37-1: --robot-triage attaches proactive drift alerts (stale A-1), while --brief stays lean.
	triageOut, triageErr, err := runCommandWithTimeout(t, repo, exe, "--robot-triage", "--graph-root", "EPIC-A")
	if err != nil {
		t.Fatalf("W37-1 --robot-triage failed: %v\n%s", err, triageErr)
	}
	var parsedTriage struct {
		Triage struct {
			Alerts []struct {
				Type    string `json:"type"`
				IssueID string `json:"issue_id"`
			} `json:"alerts"`
		} `json:"triage"`
	}
	if err := json.Unmarshal([]byte(triageOut), &parsedTriage); err != nil {
		t.Fatalf("W37-1 decode triage JSON: %v\n%s", err, triageOut)
	}
	foundStaleA1 := false
	for _, al := range parsedTriage.Triage.Alerts {
		if al.IssueID == "A-1" && al.Type == "stale_issue" {
			foundStaleA1 = true
			break
		}
	}
	if !foundStaleA1 {
		t.Fatalf("W37-1 expected --robot-triage to attach stale_issue alert for A-1, got alerts=%+v", parsedTriage.Triage.Alerts)
	}
	briefOut, briefErr, err := runCommandWithTimeout(t, repo, exe, "--robot-triage", "--brief", "--graph-root", "EPIC-A")
	if err != nil {
		t.Fatalf("W37-1 --robot-triage --brief failed: %v\n%s", err, briefErr)
	}
	var parsedBriefTriage struct {
		Triage struct {
			Alerts []json.RawMessage `json:"alerts"`
		} `json:"triage"`
	}
	if err := json.Unmarshal([]byte(briefOut), &parsedBriefTriage); err != nil {
		t.Fatalf("W37-1 decode brief triage: %v\n%s", err, briefOut)
	}
	if len(parsedBriefTriage.Triage.Alerts) != 0 {
		t.Fatalf("W37-1 --robot-triage --brief should omit drift alerts, got %d", len(parsedBriefTriage.Triage.Alerts))
	}

	// W37-2: --robot-search emits rich operational metadata and honors --robot-not-ready-labels.
	srchOut, srchErr, err := runCommandWithTimeout(t, repo, exe, "--search", "auth", "--robot-search", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W37-2 --robot-search failed: %v\n%s", err, srchErr)
	}
	var parsedSearch struct {
		Results []struct {
			IssueID      string              `json:"issue_id"`
			Status       string              `json:"status"`
			Priority     int                 `json:"priority"`
			IssueType    string              `json:"issue_type"`
			Labels       []string            `json:"labels"`
			IsActionable bool                `json:"is_actionable"`
			Claimable    bool                `json:"claimable"`
			NotReady     bool                `json:"not_ready"`
			Actions      *model.IssueActions `json:"actions"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(srchOut), &parsedSearch); err != nil {
		t.Fatalf("W37-2 decode search JSON: %v\n%s", err, srchOut)
	}
	bySearchID := make(map[string]int, len(parsedSearch.Results))
	for idx, r := range parsedSearch.Results {
		bySearchID[r.IssueID] = idx
	}
	idxA1, okA1 := bySearchID["A-1"]
	idxA2, okA2 := bySearchID["A-2"]
	idxEpic, okEpic := bySearchID["EPIC-A"]
	if !okA1 || !okA2 || !okEpic {
		t.Fatalf("W37-2 expected A-1, A-2, EPIC-A in search results, got %+v", parsedSearch.Results)
	}
	if parsedSearch.Results[idxA1].Status != "open" || parsedSearch.Results[idxA1].IssueType != "task" || !parsedSearch.Results[idxA1].IsActionable || parsedSearch.Results[idxA1].NotReady {
		t.Fatalf("W37-2 unexpected metadata for A-1: %+v", parsedSearch.Results[idxA1])
	}
	if !parsedSearch.Results[idxA2].NotReady || parsedSearch.Results[idxA2].Claimable || parsedSearch.Results[idxA2].IssueType != "bug" {
		t.Fatalf("W37-2 expected A-2 (wip) to be not_ready=true, claimable=false, issue_type=bug: %+v", parsedSearch.Results[idxA2])
	}
	if parsedSearch.Results[idxEpic].Claimable || parsedSearch.Results[idxEpic].IssueType != "epic" {
		t.Fatalf("W37-2 expected EPIC-A to be non-claimable epic: %+v", parsedSearch.Results[idxEpic])
	}

	// W37-3: --robot-burndown emits Graham multi-agent capacity bounds.
	bdOut, bdErr, err := runCommandWithTimeout(t, repo, exe, "--robot-burndown", "sprint-37")
	if err != nil {
		t.Fatalf("W37-3 --robot-burndown failed: %v\n%s", err, bdErr)
	}
	var parsedBD struct {
		Capacity *analysis.PlanCapacity `json:"capacity"`
	}
	if err := json.Unmarshal([]byte(bdOut), &parsedBD); err != nil {
		t.Fatalf("W37-3 decode burndown JSON: %v\n%s", err, bdOut)
	}
	if parsedBD.Capacity == nil || parsedBD.Capacity.OpenCount != 3 || parsedBD.Capacity.TotalMinutes <= 0 || parsedBD.Capacity.CriticalPathMinutes <= 0 || parsedBD.Capacity.Days1Agent <= 0 {
		t.Fatalf("W37-3 expected populated Graham capacity bounds in --robot-burndown, got %+v", parsedBD.Capacity)
	}
	if parsedBD.Capacity.Days2AgentsMin > parsedBD.Capacity.Days1Agent || parsedBD.Capacity.Days4AgentsMin > parsedBD.Capacity.Days2AgentsMin {
		t.Fatalf("W37-3 Graham bounds violated monotonicity: %+v", parsedBD.Capacity)
	}

	// W37-4: --robot-plan AND --agent-brief plan.json emit plan.capacity + per-item ETA/Risk/WhatIf.
	planOut, planErr, err := runCommandWithTimeout(t, repo, exe, "--robot-plan", "--graph-root", "EPIC-A")
	if err != nil {
		t.Fatalf("W37-4 --robot-plan failed: %v\n%s", err, planErr)
	}
	briefDir := filepath.Join(repo, "brief-w37")
	if _, abErr, err := runCommandWithTimeout(t, repo, exe, "--agent-brief", briefDir, "--graph-root", "EPIC-A"); err != nil {
		t.Fatalf("W37-4 --agent-brief failed: %v\n%s", err, abErr)
	}
	briefPlanBytes, err := os.ReadFile(filepath.Join(briefDir, "plan.json"))
	if err != nil {
		t.Fatalf("W37-4 read agent-brief plan.json: %v", err)
	}
	decodedPlans := make(map[string]analysis.ExecutionPlan, 2)
	a1ETABySource := make(map[string]float64, 2)
	for label, raw := range map[string]string{"robot-plan": planOut, "agent-brief plan.json": string(briefPlanBytes)} {
		var parsedPlan struct {
			Plan analysis.ExecutionPlan `json:"plan"`
		}
		if err := json.Unmarshal([]byte(raw), &parsedPlan); err != nil {
			t.Fatalf("W37-4 decode %s: %v\n%s", label, err, raw)
		}
		if parsedPlan.Plan.Capacity == nil || parsedPlan.Plan.Capacity.OpenCount < 3 || parsedPlan.Plan.Capacity.Days1Agent <= 0 {
			t.Fatalf("W37-4 %s missing valid plan.capacity: %+v", label, parsedPlan.Plan.Capacity)
		}
		decodedPlans[label] = parsedPlan.Plan
		foundA1 := false
		for _, tr := range parsedPlan.Plan.Tracks {
			for _, it := range tr.Items {
				if it.ID == "A-1" {
					foundA1 = true
					if it.ETADays == nil || *it.ETADays <= 0 || it.ETADate == "" || it.ETAConfidence == nil || *it.ETAConfidence <= 0 {
						t.Fatalf("W37-4 %s A-1 missing ETA fields: %+v", label, it)
					}
					if it.TransitiveUnblocks < 2 || it.EstimatedDaysSaved <= 0 {
						t.Fatalf("W37-4 %s A-1 expected transitive_unblocks>=2 and estimated_days_saved>0, got %+v", label, it)
					}
					a1ETABySource[label] = *it.ETADays
				}
			}
		}
		if !foundA1 {
			t.Fatalf("W37-4 %s missing A-1 in tracks: %+v", label, parsedPlan.Plan.Tracks)
		}
	}
	// P30-6: Verify exact numeric parity between --robot-plan and --agent-brief plan.json (ComputeCriticalPath parity).
	rpCap := decodedPlans["robot-plan"].Capacity
	abCap := decodedPlans["agent-brief plan.json"].Capacity
	if rpCap.TotalMinutes != abCap.TotalMinutes || rpCap.CriticalPathMinutes != abCap.CriticalPathMinutes || rpCap.Days1Agent != abCap.Days1Agent || a1ETABySource["robot-plan"] != a1ETABySource["agent-brief plan.json"] {
		t.Fatalf("P30-6 parity mismatch between --robot-plan and --agent-brief plan.json: rpCap=%+v abCap=%+v a1ETA=%+v", rpCap, abCap, a1ETABySource)
	}
}

func TestPass31_And_Wave38_CLI(t *testing.T) {
	exe := buildTestBinary(t)
	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	bvDir := filepath.Join(repo, ".bv")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "pkg", "billing"), 0o755); err != nil {
		t.Fatal(err)
	}

	gitRunAt := func(when time.Time, authorName, authorEmail string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		ts := when.UTC().Format(time.RFC3339)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME="+authorName,
			"GIT_AUTHOR_EMAIL="+authorEmail,
			"GIT_COMMITTER_NAME="+authorName,
			"GIT_COMMITTER_EMAIL="+authorEmail,
			"GIT_AUTHOR_DATE="+ts,
			"GIT_COMMITTER_DATE="+ts,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	t1 := now.Add(-96 * time.Hour)
	t2 := now.Add(-72 * time.Hour)
	t3 := now.Add(-48 * time.Hour)
	t4 := now.Add(-24 * time.Hour)
	sprintStart := now.Add(-120 * time.Hour).Format(time.RFC3339)
	sprintEnd := now.Add(192 * time.Hour).Format(time.RFC3339)

	gitRunAt(t1, "Dev", "dev@example.com", "init", "-b", "main")

	writeIssues := func(lifecycleStatus string, closedAt *time.Time) {
		t.Helper()
		lcClosed := ""
		if closedAt != nil {
			lcClosed = fmt.Sprintf(`,"closed_at":%q`, closedAt.UTC().Format(time.RFC3339))
		}
		lines := []string{
			fmt.Sprintf(`{"id":"AAA-ROOT-P0","title":"Auth root blocker","status":"open","priority":0,"issue_type":"task","labels":["auth"],"estimated_minutes":60,"created_at":%q,"updated_at":%q}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"ROOT-CHILD-P2","title":"Auth child task","status":"open","priority":1,"issue_type":"task","labels":["auth"],"estimated_minutes":120,"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"ROOT-CHILD-P2","depends_on_id":"AAA-ROOT-P0","type":"blocks"}]}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"ROOT-LEAF-P3","title":"Auth leaf task","status":"open","priority":3,"issue_type":"task","labels":["auth"],"estimated_minutes":180,"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"ROOT-LEAF-P3","depends_on_id":"ROOT-CHILD-P2","type":"blocks"}]}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"BRIDGE-NONAUTH","title":"Billing bridge","status":"open","priority":2,"issue_type":"task","labels":["billing"],"estimated_minutes":60,"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"BRIDGE-NONAUTH","depends_on_id":"AAA-ROOT-P0","type":"blocks"}]}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"AUTH-VIA-BRIDGE","title":"Auth behind billing bridge","status":"open","priority":2,"issue_type":"task","labels":["auth"],"estimated_minutes":60,"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"AUTH-VIA-BRIDGE","depends_on_id":"BRIDGE-NONAUTH","type":"blocks"}]}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"UNREL-P0","title":"Unrelated billing hotfix","status":"open","priority":0,"issue_type":"task","labels":["billing"],"estimated_minutes":60,"created_at":%q,"updated_at":%q}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"PAR-1","title":"Parallel auth work 1","status":"open","priority":1,"issue_type":"task","labels":["auth"],"estimated_minutes":120,"created_at":%q,"updated_at":%q}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"PAR-2","title":"Parallel auth work 2","status":"open","priority":1,"issue_type":"task","labels":["auth"],"estimated_minutes":120,"created_at":%q,"updated_at":%q}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"PRIO-MIS","title":"Misaligned critical bottleneck","status":"open","priority":4,"issue_type":"task","labels":["auth"],"estimated_minutes":60,"created_at":%q,"updated_at":%q}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"PRIO-D1","title":"Downstream urgent 1","status":"open","priority":0,"issue_type":"task","labels":["auth"],"estimated_minutes":60,"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"PRIO-D1","depends_on_id":"PRIO-MIS","type":"blocks"}]}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"PRIO-D2","title":"Downstream urgent 2","status":"open","priority":0,"issue_type":"task","labels":["auth"],"estimated_minutes":60,"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"PRIO-D2","depends_on_id":"PRIO-MIS","type":"blocks"}]}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"PRIO-D3","title":"Downstream urgent 3","status":"open","priority":0,"issue_type":"task","labels":["auth"],"estimated_minutes":60,"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"PRIO-D3","depends_on_id":"PRIO-MIS","type":"blocks"}]}`, t1.Format(time.RFC3339), t1.Format(time.RFC3339)),
			fmt.Sprintf(`{"id":"LIFECYCLE-1","title":"Lifecycle tracked bead","status":%q,"priority":2,"issue_type":"task","labels":["auth"],"estimated_minutes":60,"created_at":%q,"updated_at":%q%s}`, lifecycleStatus, t1.Format(time.RFC3339), t3.Format(time.RFC3339), lcClosed),
		}
		if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Commit 1: Initial issues + Sprint 38 with 2 beads.
	writeIssues("open", nil)
	sprintV1 := fmt.Sprintf(`{"id":"sprint-38","name":"Sprint 38 Wave","start_date":%q,"end_date":%q,"bead_ids":["AAA-ROOT-P0","ROOT-CHILD-P2"]}`+"\n", sprintStart, sprintEnd)
	if err := os.WriteFile(filepath.Join(beadsDir, "sprints.jsonl"), []byte(sprintV1), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunAt(t1, "Dev", "dev@example.com", "add", ".beads/issues.jsonl", ".beads/sprints.jsonl")
	gitRunAt(t1, "Dev", "dev@example.com", "commit", "-m", "chore: seed sprint-38 and issues")

	// Commit 2a: Claim LIFECYCLE-1 (auth) by Dev (separate from billing commit!).
	writeIssues("in_progress", nil)
	gitRunAt(t2, "Dev", "dev@example.com", "add", ".beads/issues.jsonl")
	gitRunAt(t2, "Dev", "dev@example.com", "commit", "-m", "chore: claim LIFECYCLE-1")

	// Commit 2b: Explicit billing commit for UNREL-P0 touching pkg/billing/core.go by SecretDev.
	if err := os.WriteFile(filepath.Join(repo, "pkg", "billing", "core.go"), []byte("package billing\nfunc Charge() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunAt(t2.Add(time.Hour), "SecretDev", "secret@example.com", "add", "pkg/billing/core.go")
	gitRunAt(t2.Add(time.Hour), "SecretDev", "secret@example.com", "commit", "-m", "feat(UNREL-P0): billing charge core")

	// Commit 3: Close LIFECYCLE-1 + add ROOT-LEAF-P3 (auth) and UNREL-P0 (billing) mid-sprint to sprints.jsonl (with duplicate ROOT-P0 entry for A#8 dedup test).
	writeIssues("closed", &t3)
	sprintV2 := fmt.Sprintf(`{"id":"sprint-38","name":"Sprint 38 Wave","start_date":%q,"end_date":%q,"bead_ids":["AAA-ROOT-P0","AAA-ROOT-P0","ROOT-CHILD-P2","ROOT-LEAF-P3","UNREL-P0"]}`+"\n", sprintStart, sprintEnd)
	if err := os.WriteFile(filepath.Join(beadsDir, "sprints.jsonl"), []byte(sprintV2), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunAt(t3, "Dev", "dev@example.com", "add", ".beads/issues.jsonl", ".beads/sprints.jsonl")
	gitRunAt(t3, "Dev", "dev@example.com", "commit", "-m", "chore: close LIFECYCLE-1 and expand sprint-38")

	// Commit 4: Orphan commit touching pkg/billing/core.go by SecretDev (matches ONLY out-of-scope UNREL-P0).
	if err := os.WriteFile(filepath.Join(repo, "pkg", "billing", "core.go"), []byte("package billing\nfunc Charge() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunAt(t4, "SecretDev", "secret@example.com", "add", "pkg/billing/core.go")
	gitRunAt(t4, "SecretDev", "secret@example.com", "commit", "-m", "refactor billing helper rounding")

	// Commit 4b (P32 A#1/A#2): Mixed-scope orphan commit touching auth & billing files (re-scored lower under --label auth)
	// plus Commit 4c touching ONLY auth files by Dev (higher scoped score -> must win --robot-max-results 1!).
	if err := os.MkdirAll(filepath.Join(repo, "pkg", "auth"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "auth", "token.go"), []byte("package auth\nfunc Sign() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunAt(t2.Add(2*time.Hour), "Dev", "dev@example.com", "add", "pkg/auth/token.go")
	gitRunAt(t2.Add(2*time.Hour), "Dev", "dev@example.com", "commit", "-m", "feat(AAA-ROOT-P0): auth token signer")

	if err := os.WriteFile(filepath.Join(repo, "pkg", "billing", "core.go"), []byte("package billing\nfunc Charge() int { return 3 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "auth", "token.go"), []byte("package auth\nfunc Sign() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunAt(t4.Add(time.Hour), "SecretDev", "secret@example.com", "add", "pkg/billing/core.go", "pkg/auth/token.go")
	gitRunAt(t4.Add(time.Hour), "SecretDev", "secret@example.com", "commit", "-m", "fix mixed helper for auth and billing")

	if err := os.WriteFile(filepath.Join(repo, "pkg", "auth", "token.go"), []byte("package auth\nfunc Sign() int { return 3 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunAt(t4.Add(2*time.Hour), "Dev", "dev@example.com", "add", "pkg/auth/token.go")
	gitRunAt(t4.Add(2*time.Hour), "Dev", "dev@example.com", "commit", "-m", "fix: strengthen auth signer validation")

	// Plant .beads/feedback.json with 6 events so W38-1 emits effective_weights.
	fb := analysis.DefaultFeedbackData()
	for i := 0; i < 6; i++ {
		if err := fb.RecordFeedback(fmt.Sprintf("FB-%d", i), "accept", 0.85, analysis.ScoreBreakdown{
			PageRank: 0.22, PageRankNorm: 0.9,
			Betweenness: 0.20, BetweennessNorm: 0.8,
			BlockerRatio: 0.13, BlockerRatioNorm: 0.7,
		}); err != nil {
			t.Fatalf("record feedback %d: %v", i, err)
		}
	}
	if err := fb.Save(beadsDir); err != nil {
		t.Fatalf("save feedback.json: %v", err)
	}

	// Plant .bv/recipes.yaml with top2 cap for P31-6.
	recipesYAML := `recipes:
  top2:
    description: Top 2 by priority
    sort:
      field: priority
      direction: asc
    view:
      max_items: 2
`
	if err := os.WriteFile(filepath.Join(bvDir, "recipes.yaml"), []byte(recipesYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// Wire authoritative live SQLite beads.db + metadata.json + fake br executable for W38-7.
	if err := os.WriteFile(filepath.Join(beadsDir, "metadata.json"), []byte(`{"database":"beads.db","jsonl_export":"issues.jsonl"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	liveDB, err := sql.Open("sqlite", filepath.Join(beadsDir, "beads.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := liveDB.Exec(`
		CREATE TABLE issues (id TEXT PRIMARY KEY, title TEXT NOT NULL, description TEXT, status TEXT NOT NULL, priority INTEGER DEFAULT 3, issue_type TEXT DEFAULT 'task', estimated_minutes INTEGER, created_at TEXT, updated_at TEXT, closed_at TEXT, tombstone INTEGER DEFAULT 0);
		CREATE TABLE labels (issue_id TEXT NOT NULL, label TEXT NOT NULL);
		CREATE TABLE dependencies (issue_id TEXT NOT NULL, depends_on_id TEXT NOT NULL, type TEXT NOT NULL);
	`); err != nil {
		_ = liveDB.Close()
		t.Fatal(err)
	}
	loadedIssues, err := loader.LoadIssuesFromFile(filepath.Join(beadsDir, "issues.jsonl"))
	if err != nil {
		_ = liveDB.Close()
		t.Fatal(err)
	}
	for _, iss := range loadedIssues {
		var est interface{}
		if iss.EstimatedMinutes != nil {
			est = *iss.EstimatedMinutes
		}
		var cl interface{}
		if iss.ClosedAt != nil {
			cl = iss.ClosedAt.UTC().Format(time.RFC3339)
		}
		if _, err := liveDB.Exec(
			`INSERT INTO issues (id, title, description, status, priority, issue_type, estimated_minutes, created_at, updated_at, closed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			iss.ID, iss.Title, iss.Description, string(iss.Status), iss.Priority, string(iss.IssueType), est,
			iss.CreatedAt.UTC().Format(time.RFC3339), iss.UpdatedAt.UTC().Format(time.RFC3339), cl,
		); err != nil {
			_ = liveDB.Close()
			t.Fatal(err)
		}
		for _, lbl := range iss.Labels {
			if _, err := liveDB.Exec(`INSERT INTO labels (issue_id, label) VALUES (?, ?)`, iss.ID, lbl); err != nil {
				_ = liveDB.Close()
				t.Fatal(err)
			}
		}
		for _, dep := range iss.Dependencies {
			if dep == nil {
				continue
			}
			if _, err := liveDB.Exec(`INSERT INTO dependencies (issue_id, depends_on_id, type) VALUES (?, ?, ?)`, dep.IssueID, dep.DependsOnID, string(dep.Type)); err != nil {
				_ = liveDB.Close()
				t.Fatal(err)
			}
		}
	}
	_ = liveDB.Close()

	fakeBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeBin, "br"), []byte("#!/usr/bin/env bash\necho \"--db --json --no-auto-import --no-auto-flush --claim\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// P31-4: Unscoped --robot-orphans flags the billing orphan commit against UNREL-P0,
	// while --label auth strips UNREL-P0's signals and recomputes suspicion_score (zero UNREL-P0 leakage).
	unscopedOrphOut, unscopedOrphErr, err := runCommandWithTimeout(t, repo, exe, "--robot-orphans", "--orphans-min-score", "10")
	if err != nil {
		t.Fatalf("P31-4 unscoped --robot-orphans failed: %v\n%s", err, unscopedOrphErr)
	}
	if !strings.Contains(unscopedOrphOut, "UNREL-P0") {
		t.Fatalf("P31-4 negative control expected unscoped --robot-orphans to match UNREL-P0:\n%s", unscopedOrphOut)
	}
	scopedOrphOut, scopedOrphErr, err := runCommandWithTimeout(t, repo, exe, "--robot-orphans", "--label", "auth", "--orphans-min-score", "10")
	if err != nil {
		t.Fatalf("P31-4 scoped --robot-orphans failed: %v\n%s", err, scopedOrphErr)
	}
	if strings.Contains(scopedOrphOut, "UNREL-P0") {
		t.Fatalf("P31-4 --robot-orphans --label auth leaked out-of-scope UNREL-P0 signal or candidate:\n%s", scopedOrphOut)
	}
	// P32 A#1: Scoped --robot-orphans re-sorts after score recomputation and applies --robot-max-results AFTER sorting.
	var parsedScopedOrph struct {
		Candidates []correlation.OrphanCandidate `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(scopedOrphOut), &parsedScopedOrph); err != nil {
		t.Fatalf("P32 A#1 decode scoped orphans: %v", err)
	}
	for i := 1; i < len(parsedScopedOrph.Candidates); i++ {
		if parsedScopedOrph.Candidates[i].SuspicionScore > parsedScopedOrph.Candidates[i-1].SuspicionScore {
			t.Fatalf("P32 A#1 scoped orphans not sorted by post-scope SuspicionScore desc: %+v", parsedScopedOrph.Candidates)
		}
	}
	max1OrphOut, max1OrphErr, err := runCommandWithTimeout(t, repo, exe, "--robot-orphans", "--label", "auth", "--orphans-min-score", "10", "--robot-max-results", "1")
	if err != nil {
		t.Fatalf("P32 A#1 --robot-orphans --robot-max-results 1 failed: %v\n%s", err, max1OrphErr)
	}
	var parsedMax1Orph struct {
		Candidates []correlation.OrphanCandidate `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(max1OrphOut), &parsedMax1Orph); err != nil || len(parsedMax1Orph.Candidates) != 1 {
		t.Fatalf("P32 A#1 decode max-results=1 orphans: err=%v len=%d out=%s", err, len(parsedMax1Orph.Candidates), max1OrphOut)
	}
	if len(parsedScopedOrph.Candidates) > 0 && parsedMax1Orph.Candidates[0].SHA != parsedScopedOrph.Candidates[0].SHA {
		t.Fatalf("P32 A#1 --robot-max-results 1 returned %s instead of top post-scope orphan %s", parsedMax1Orph.Candidates[0].SHA, parsedScopedOrph.Candidates[0].SHA)
	}

	// P31-6: --robot-graph --graph-root AAA-ROOT-P0 --recipe top2 must NOT starve neighbors even when AAA-ROOT-P0 survives global cap;
	// adding --label auth must NOT traverse through BRIDGE-NONAUTH to AUTH-VIA-BRIDGE.
	grOut, grErr, err := runCommandWithTimeout(t, repo, exe, "--robot-graph", "--graph-root", "AAA-ROOT-P0", "--recipe", "top2")
	if err != nil {
		t.Fatalf("P31-6 --robot-graph --graph-root --recipe top2 failed: %v\n%s", err, grErr)
	}
	if !strings.Contains(grOut, "AAA-ROOT-P0") || !strings.Contains(grOut, "ROOT-CHILD-P2") || strings.Contains(grOut, "UNREL-P0") {
		t.Fatalf("P31-6 expected AAA-ROOT-P0 + ROOT-CHILD-P2 without UNREL-P0:\n%s", grOut)
	}
	grLblOut, grLblErr, err := runCommandWithTimeout(t, repo, exe, "--robot-graph", "--label", "auth", "--graph-root", "AAA-ROOT-P0", "--recipe", "top2")
	if err != nil {
		t.Fatalf("P31-6 --robot-graph --label auth --graph-root --recipe top2 failed: %v\n%s", err, grLblErr)
	}
	if !strings.Contains(grLblOut, "AAA-ROOT-P0") || !strings.Contains(grLblOut, "ROOT-CHILD-P2") {
		t.Fatalf("P31-6 --label auth expected AAA-ROOT-P0 + ROOT-CHILD-P2:\n%s", grLblOut)
	}
	if strings.Contains(grLblOut, "BRIDGE-NONAUTH") || strings.Contains(grLblOut, "AUTH-VIA-BRIDGE") {
		t.Fatalf("P31-6 --label auth traversed non-auth bridge:\n%s", grLblOut)
	}
	// P32 A#3: Connectivity-preserving frontier cap on ROOT-LEAF-P3 (P3) -> ROOT-CHILD-P2 (P1) -> AAA-ROOT-P0 (P0)
	// under top2 must keep connected [ROOT-CHILD-P2, ROOT-LEAF-P3] instead of severing AAA-ROOT-P0 and returning 1 node!
	grLeafOut, grLeafErr, err := runCommandWithTimeout(t, repo, exe, "--robot-graph", "--label", "auth", "--graph-root", "ROOT-LEAF-P3", "--recipe", "top2")
	if err != nil {
		t.Fatalf("P32 A#3 --robot-graph --graph-root ROOT-LEAF-P3 --recipe top2 failed: %v\n%s", err, grLeafErr)
	}
	if !strings.Contains(grLeafOut, "ROOT-LEAF-P3") || !strings.Contains(grLeafOut, "ROOT-CHILD-P2") || strings.Contains(grLeafOut, `"nodes":1`) {
		t.Fatalf("P32 A#3 expected connectivity-preserving 2-node subgraph [ROOT-CHILD-P2, ROOT-LEAF-P3]:\n%s", grLeafOut)
	}

	// W38-1 & W38-7: --robot-priority emits feedback.effective_weights AND verified MutationSetPriority action on PRIO-MIS;
	// --as-of HEAD withholds action_command with action_unavailable_reason.
	prioOut, prioErr, err := runCommandWithTimeout(t, repo, exe, "--robot-priority")
	if err != nil {
		t.Fatalf("W38-1/W38-7 --robot-priority failed: %v\n%s", err, prioErr)
	}
	var parsedPrio struct {
		Feedback        *analysis.FeedbackJSON            `json:"feedback"`
		Recommendations []analysis.PriorityRecommendation `json:"recommendations"`
	}
	if err := json.Unmarshal([]byte(prioOut), &parsedPrio); err != nil {
		t.Fatalf("W38-1/W38-7 decode --robot-priority: %v\n%s", err, prioOut)
	}
	if parsedPrio.Feedback == nil || parsedPrio.Feedback.AcceptedCount != 6 || len(parsedPrio.Feedback.EffectiveWeights) == 0 {
		t.Fatalf("W38-1 expected feedback.effective_weights in --robot-priority, got %+v", parsedPrio.Feedback)
	}
	foundPrioAction := false
	for _, rec := range parsedPrio.Recommendations {
		if rec.IssueID == "PRIO-MIS" && rec.SuggestedPriority != rec.CurrentPriority {
			if rec.Action == nil || !strings.Contains(rec.ActionCommand, "--priority=") || !strings.Contains(rec.ActionCommand, "PRIO-MIS") {
				t.Fatalf("W38-7 expected verified MutationSetPriority on PRIO-MIS, got %+v", rec)
			}
			foundPrioAction = true
		}
	}
	if !foundPrioAction {
		t.Fatalf("W38-7 expected priority recommendation with action on PRIO-MIS, got %+v", parsedPrio.Recommendations)
	}
	prioAsOfOut, prioAsOfErr, err := runCommandWithTimeout(t, repo, exe, "--robot-priority", "--as-of", "HEAD")
	if err != nil {
		t.Fatalf("W38-7 --robot-priority --as-of HEAD failed: %v\n%s", err, prioAsOfErr)
	}
	var parsedPrioAsOf struct {
		Recommendations []analysis.PriorityRecommendation `json:"recommendations"`
	}
	if err := json.Unmarshal([]byte(prioAsOfOut), &parsedPrioAsOf); err != nil {
		t.Fatalf("W38-7 decode --as-of --robot-priority: %v\n%s", err, prioAsOfOut)
	}
	for _, rec := range parsedPrioAsOf.Recommendations {
		if rec.Action != nil || rec.ActionCommand != "" {
			t.Fatalf("W38-7 --as-of HEAD leaked live action_command on %s: %+v", rec.IssueID, rec)
		}
		if rec.SuggestedPriority != rec.CurrentPriority && rec.ActionUnavailableReason == "" {
			t.Fatalf("W38-7 --as-of HEAD missing action_unavailable_reason on %s: %+v", rec.IssueID, rec)
		}
	}

	// W38-2: --robot-forecast all --forecast-agents 1 vs 4 emits Graham bounds + monotonic reduction, and schema includes graham_min_days.
	fc1Out, fc1Err, err := runCommandWithTimeout(t, repo, exe, "--robot-forecast", "all", "--forecast-agents", "1")
	if err != nil {
		t.Fatalf("W38-2 --robot-forecast all (1a) failed: %v\n%s", err, fc1Err)
	}
	fc4Out, fc4Err, err := runCommandWithTimeout(t, repo, exe, "--robot-forecast", "all", "--forecast-agents", "4")
	if err != nil {
		t.Fatalf("W38-2 --robot-forecast all (4a) failed: %v\n%s", err, fc4Err)
	}
	type forecastResp struct {
		Summary *struct {
			TotalMinutes        int      `json:"total_minutes"`
			CriticalPathMinutes int      `json:"critical_path_minutes"`
			CriticalPathIDs     []string `json:"critical_path_ids"`
			ParallelizablePct   *float64 `json:"parallelizable_pct"`
			GrahamMinDays       float64  `json:"graham_min_days"`
			GrahamMaxDays       float64  `json:"graham_max_days"`
			EstimatedDays       float64  `json:"estimated_days"`
		} `json:"summary"`
	}
	var fc1, fc4 forecastResp
	if err := json.Unmarshal([]byte(fc1Out), &fc1); err != nil || json.Unmarshal([]byte(fc4Out), &fc4) != nil {
		t.Fatalf("W38-2 decode forecast JSON failed: 1a=%s 4a=%s", fc1Out, fc4Out)
	}
	if fc1.Summary == nil || fc4.Summary == nil || fc1.Summary.CriticalPathMinutes <= 0 || fc1.Summary.GrahamMinDays <= 0 || fc4.Summary.GrahamMinDays <= 0 || fc1.Summary.ParallelizablePct == nil {
		t.Fatalf("W38-2 expected Graham capacity bounds in --robot-forecast summary: 1a=%+v 4a=%+v", fc1.Summary, fc4.Summary)
	}
	if fc4.Summary.GrahamMaxDays < fc4.Summary.GrahamMinDays || fc4.Summary.EstimatedDays >= fc1.Summary.EstimatedDays {
		t.Fatalf("W38-2 Graham bounds non-monotonic or did not strictly improve 1a->4a on parallel fixture: 1a=%+v 4a=%+v", fc1.Summary, fc4.Summary)
	}
	schemaOut, schemaErr, err := runCommandWithTimeout(t, repo, exe, "--robot-schema", "--schema-command", "robot-forecast")
	if err != nil || !strings.Contains(schemaOut, "graham_min_days") {
		t.Fatalf("W38-2 robot-forecast schema missing graham_min_days: err=%v stderr=%s out=%s", err, schemaErr, schemaOut)
	}

	// W38-4: --robot-sprint-show sprint-38 --label auth emits enriched scoped summary, capacity, scope_changes, and beads.
	ssOut, ssErr, err := runCommandWithTimeout(t, repo, exe, "--robot-sprint-show", "sprint-38", "--label", "auth")
	if err != nil {
		t.Fatalf("W38-4 --robot-sprint-show failed: %v\n%s", err, ssErr)
	}
	if strings.Contains(ssOut, "UNREL-P0") {
		t.Fatalf("W38-4 --robot-sprint-show --label auth leaked out-of-scope UNREL-P0:\n%s", ssOut)
	}
	var parsedSS struct {
		Status   string      `json:"status"`
		IsActive bool        `json:"is_active"`
		Scope    *RobotScope `json:"scope"`
		Summary  struct {
			TotalIssues int `json:"total_issues"`
		} `json:"summary"`
		Capacity     *analysis.PlanCapacity `json:"capacity"`
		ScopeChanges []ScopeChangeEvent     `json:"scope_changes"`
		Beads        []exportSprintBead     `json:"beads"`
	}
	if err := json.Unmarshal([]byte(ssOut), &parsedSS); err != nil {
		t.Fatalf("W38-4 decode --robot-sprint-show: %v\n%s", err, ssOut)
	}
	if parsedSS.Status != "active" || !parsedSS.IsActive || parsedSS.Summary.TotalIssues != 3 || parsedSS.Capacity == nil || len(parsedSS.Beads) != 3 {
		t.Fatalf("W38-4 unexpected --robot-sprint-show payload: %+v", parsedSS)
	}
	foundScopedChange := false
	for _, ch := range parsedSS.ScopeChanges {
		if ch.IssueID == "ROOT-LEAF-P3" && ch.Action == "added" {
			foundScopedChange = true
		}
	}
	if !foundScopedChange {
		t.Fatalf("W38-4 expected ROOT-LEAF-P3 in scoped scope_changes, got %+v", parsedSS.ScopeChanges)
	}
	if parsedSS.Scope != nil {
		for _, unsup := range parsedSS.Scope.Unsupported {
			if unsup == "label" || unsup == "recipe" || unsup == "graph_root" {
				t.Fatalf("W38-4 robot-sprint-show must support %s, got unsupported=%v", unsup, parsedSS.Scope.Unsupported)
			}
		}
	}

	// W38-1, W38-3, W38-6, W38-7 across --export-pages and --agent-brief (scoped to --label auth).
	pagesDir := filepath.Join(repo, "pages-w38")
	if _, pErr, err := runCommandWithTimeout(t, repo, exe, "--export-pages", pagesDir, "--label", "auth", "--pages-include-history", "--no-hooks"); err != nil {
		t.Fatalf("Wave 38 --export-pages failed: %v\n%s", err, pErr)
	}
	briefDir := filepath.Join(repo, "brief-w38")
	if _, bErr, err := runCommandWithTimeout(t, repo, exe, "--agent-brief", briefDir, "--label", "auth", "--pages-include-history"); err != nil {
		t.Fatalf("Wave 38 --agent-brief failed: %v\n%s", err, bErr)
	}

	// W38-1: Feedback weights present in both pages data/triage.json and brief triage.json.
	for _, p := range []string{filepath.Join(pagesDir, "data", "triage.json"), filepath.Join(briefDir, "triage.json")} {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("W38-1 read %s: %v", p, err)
		}
		var tr struct {
			Feedback *analysis.FeedbackJSON `json:"feedback"`
		}
		if err := json.Unmarshal(raw, &tr); err != nil || tr.Feedback == nil || len(tr.Feedback.EffectiveWeights) == 0 {
			t.Fatalf("W38-1 expected feedback.effective_weights in %s, err=%v fb=%+v", p, err, tr.Feedback)
		}
	}

	// W38-3: Mid-sprint scope_changes + ideal_line parity with --robot-burndown across pages & brief sprints.json.
	bdOut, bdErr, err := runCommandWithTimeout(t, repo, exe, "--robot-burndown", "sprint-38", "--label", "auth")
	if err != nil {
		t.Fatalf("W38-3 --robot-burndown failed: %v\n%s", err, bdErr)
	}
	var robotBD struct {
		IdealLine []model.BurndownPoint `json:"ideal_line"`
	}
	if err := json.Unmarshal([]byte(bdOut), &robotBD); err != nil {
		t.Fatalf("W38-3 decode --robot-burndown: %v\n%s", err, bdOut)
	}
	for _, p := range []string{filepath.Join(pagesDir, "data", "sprints.json"), filepath.Join(briefDir, "sprints.json")} {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("W38-3 read %s: %v", p, err)
		}
		if strings.Contains(string(raw), "UNREL-P0") {
			t.Fatalf("W38-3 %s leaked out-of-scope UNREL-P0:\n%s", p, string(raw))
		}
		var spPayload exportSprintsDocument
		if err := json.Unmarshal(raw, &spPayload); err != nil || len(spPayload.Sprints) != 1 {
			t.Fatalf("W38-3 decode %s failed: err=%v len=%d", p, err, len(spPayload.Sprints))
		}
		sp0 := spPayload.Sprints[0]
		hasLeafChange := false
		for _, ch := range sp0.ScopeChanges {
			if ch.IssueID == "ROOT-LEAF-P3" && ch.Action == "added" {
				hasLeafChange = true
			}
		}
		if !hasLeafChange {
			t.Fatalf("W38-3 %s missing ROOT-LEAF-P3 scope_changes: %+v", p, sp0.ScopeChanges)
		}
		if len(sp0.Burndown.IdealLine) != len(robotBD.IdealLine) {
			t.Fatalf("W38-3 %s ideal_line length mismatch vs --robot-burndown: %d vs %d", p, len(sp0.Burndown.IdealLine), len(robotBD.IdealLine))
		}
		for i := range robotBD.IdealLine {
			if sp0.Burndown.IdealLine[i].Remaining != robotBD.IdealLine[i].Remaining {
				t.Fatalf("W38-3 %s ideal_line[%d] remaining=%d != robot-burndown %d", p, i, sp0.Burndown.IdealLine[i].Remaining, robotBD.IdealLine[i].Remaining)
			}
		}
	}

	// W38-6: Compact lifecycle milestones & cycle_time in both pages data/history.json and brief history.json.
	for _, p := range []string{filepath.Join(pagesDir, "data", "history.json"), filepath.Join(briefDir, "history.json")} {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("W38-6 read %s: %v", p, err)
		}
		var th TimeTravelHistory
		if err := json.Unmarshal(raw, &th); err != nil {
			t.Fatalf("W38-6 decode %s: %v", p, err)
		}
		lc := th.Histories["LIFECYCLE-1"]
		if lc == nil || lc.CycleTime == nil || lc.CycleTime.CreateToClaimHours == nil || lc.CycleTime.ClaimToCloseHours == nil || lc.CycleTime.TotalHours == nil {
			t.Fatalf("W38-6 %s missing LIFECYCLE-1 cycle_time: %+v", p, lc)
		}
		if *lc.CycleTime.CreateToClaimHours <= 0 || *lc.CycleTime.ClaimToCloseHours <= 0 || *lc.CycleTime.TotalHours <= 0 {
			t.Fatalf("W38-6 %s expected positive cycle_time hours, got %+v", p, lc.CycleTime)
		}
		if lc.Milestones == nil || lc.Milestones.Created == "" || lc.Milestones.Claimed == "" || lc.Milestones.Closed == "" {
			t.Fatalf("W38-6 %s missing LIFECYCLE-1 compact milestones: %+v", p, lc.Milestones)
		}
	}

	// W38-7: data/forecast.json in Static Pages export carries verified action_command on PRIO-MIS.
	fcPagesRaw, err := os.ReadFile(filepath.Join(pagesDir, "data", "forecast.json"))
	if err != nil {
		t.Fatalf("W38-7 read data/forecast.json: %v", err)
	}
	var fcPages struct {
		PriorityRecommendations []analysis.PriorityRecommendation `json:"priority_recommendations"`
	}
	if err := json.Unmarshal(fcPagesRaw, &fcPages); err != nil {
		t.Fatalf("W38-7 decode data/forecast.json: %v", err)
	}
	foundPagesPrioAction := false
	for _, rec := range fcPages.PriorityRecommendations {
		if rec.IssueID == "PRIO-MIS" && strings.Contains(rec.ActionCommand, "--priority=") && strings.Contains(rec.ActionCommand, "PRIO-MIS") {
			foundPagesPrioAction = true
		}
	}
	if !foundPagesPrioAction {
		t.Fatalf("W38-7 data/forecast.json missing verified action_command for PRIO-MIS: %+v", fcPages.PriorityRecommendations)
	}
}

func TestPass33_And_Wave39_CLI(t *testing.T) {
	exe := buildTestBinary(t)
	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bvDir := filepath.Join(repo, ".bv")
	if err := os.MkdirAll(bvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bvDir, "recipes.yaml"), []byte("recipes:\n  top4:\n    description: top 4 by id asc\n    sort:\n      field: id\n      direction: asc\n    view:\n      max_items: 4\n  top6:\n    description: top 6 by id asc\n    sort:\n      field: id\n      direction: asc\n    view:\n      max_items: 6\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	sprintStart := now.Add(-48 * time.Hour).Format(time.RFC3339)
	sprintEnd := now.Add(96 * time.Hour).Format(time.RFC3339)
	created := now.Add(-72 * time.Hour).Format(time.RFC3339)

	// Cross-edge graph for P33-3:
	//   ROOT-X <-> A-NODE (d=1), ROOT-X <-> Z-NODE (d=1), A-NODE <-> D-NODE (d=2),
	//   Z-NODE <-> F-NODE (d=2), D-NODE <-> F-NODE (d=3 via D!)
	// Sorted by ID asc: A-NODE, D-NODE, F-NODE, ROOT-X, Z-NODE.
	// Without depth enforcement during expansion, top4 would pick {ROOT-X, A-NODE, D-NODE, F-NODE(d=3 via D)}
	// and then drop F-NODE downstream (leaving only 3 nodes instead of 4!).
	// Plus W39-2 not-ready blocker chain: BLK-TARGET -> NR-ROOT (label: needs-spec)
	// Plus W39-3 priority misalignment: PRIO-MIS (P4 blocking 3 high-priority dependents)
	// Plus W39-5 sprint with duplicate bead_ids + out-of-scope bead.
	issuesJSONL := strings.Join([]string{
		fmt.Sprintf(`{"id":"A-NODE","title":"Node A","status":"open","priority":2,"issue_type":"task","labels":["graph"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"A-NODE","depends_on_id":"ROOT-X","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"D-NODE","title":"Node D","status":"open","priority":2,"issue_type":"task","labels":["graph"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"D-NODE","depends_on_id":"A-NODE","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"F-NODE","title":"Node F","status":"open","priority":2,"issue_type":"task","labels":["graph"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"F-NODE","depends_on_id":"D-NODE","type":"blocks"},{"issue_id":"F-NODE","depends_on_id":"Z-NODE","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"ROOT-X","title":"Graph Root","status":"open","priority":2,"issue_type":"task","labels":["graph"],"created_at":%q,"updated_at":%q}`, created, created),
		fmt.Sprintf(`{"id":"Z-NODE","title":"Node Z","status":"open","priority":2,"issue_type":"task","labels":["graph"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"Z-NODE","depends_on_id":"ROOT-X","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"NR-ROOT","title":"Spec Needed Root","status":"open","priority":1,"issue_type":"task","labels":["auth","needs-spec"],"created_at":%q,"updated_at":%q}`, created, created),
		fmt.Sprintf(`{"id":"BLK-TARGET","title":"Blocked Auth Target","status":"open","priority":1,"issue_type":"task","labels":["auth"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"BLK-TARGET","depends_on_id":"NR-ROOT","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"AUTH-DONE","title":"Auth Done","status":"closed","priority":1,"issue_type":"task","labels":["auth"],"created_at":%q,"updated_at":%q,"closed_at":%q}`, created, created, created),
		fmt.Sprintf(`{"id":"OUT-SPRINT","title":"Unrelated Billing","status":"open","priority":0,"issue_type":"bug","labels":["billing"],"created_at":%q,"updated_at":%q}`, created, created),
		fmt.Sprintf(`{"id":"PRIO-MIS","title":"Misaligned Hub","status":"open","priority":4,"issue_type":"task","labels":["prio"],"created_at":%q,"updated_at":%q}`, created, created),
		fmt.Sprintf(`{"id":"PRIO-D1","title":"Prio Dep 1","status":"open","priority":0,"issue_type":"bug","labels":["prio"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"PRIO-D1","depends_on_id":"PRIO-MIS","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"PRIO-D2","title":"Prio Dep 2","status":"open","priority":0,"issue_type":"bug","labels":["prio"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"PRIO-D2","depends_on_id":"PRIO-MIS","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"PRIO-D3","title":"Prio Dep 3","status":"open","priority":0,"issue_type":"bug","labels":["prio"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"PRIO-D3","depends_on_id":"PRIO-MIS","type":"blocks"}]}`, created, created),
		// P34-A4 depth-3 relaxation counterexample: ROOT-R <-> A-R (d=1), ROOT-R <-> Z-R (d=1),
		// A-R <-> B-R (d=2), B-R <-> C-R (d=3 via B), Z-R <-> C-R (d=2 via Z!), C-R <-> D-R (d=3 via Z-C!).
		// ID rank order: A-R < B-R < C-R < D-R < ROOT-R < Z-R.
		fmt.Sprintf(`{"id":"A-R","title":"Relax A","status":"open","priority":2,"issue_type":"task","labels":["relax"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"A-R","depends_on_id":"ROOT-R","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"B-R","title":"Relax B","status":"open","priority":2,"issue_type":"task","labels":["relax"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"B-R","depends_on_id":"A-R","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"C-R","title":"Relax C","status":"open","priority":2,"issue_type":"task","labels":["relax"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"C-R","depends_on_id":"B-R","type":"blocks"},{"issue_id":"C-R","depends_on_id":"Z-R","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"D-R","title":"Relax D","status":"open","priority":2,"issue_type":"task","labels":["relax"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"D-R","depends_on_id":"C-R","type":"blocks"}]}`, created, created),
		fmt.Sprintf(`{"id":"ROOT-R","title":"Relax Root","status":"open","priority":2,"issue_type":"task","labels":["relax"],"created_at":%q,"updated_at":%q}`, created, created),
		fmt.Sprintf(`{"id":"Z-R","title":"Relax Z","status":"open","priority":2,"issue_type":"task","labels":["relax"],"created_at":%q,"updated_at":%q,"dependencies":[{"issue_id":"Z-R","depends_on_id":"ROOT-R","type":"blocks"}]}`, created, created),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	sprintsJSONL := strings.Join([]string{
		fmt.Sprintf(`{"id":"sprint-39","name":"Sprint 39","start_date":%q,"end_date":%q,"bead_ids":["NR-ROOT","BLK-TARGET","BLK-TARGET","AUTH-DONE","OUT-SPRINT"]}`, sprintStart, sprintEnd),
		`{"id":"sprint-unsched","name":"Backlog Sprint","bead_ids":["NR-ROOT"]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "sprints.jsonl"), []byte(sprintsJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	// Build matching SQLite beads.db + metadata.json + git commit so live routes & --as-of HEAD both work.
	if err := os.WriteFile(filepath.Join(beadsDir, "metadata.json"), []byte(`{"database":"beads.db","jsonl_export":"issues.jsonl"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	liveDB, err := sql.Open("sqlite", filepath.Join(beadsDir, "beads.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := liveDB.Exec(`
		CREATE TABLE issues (id TEXT PRIMARY KEY, title TEXT NOT NULL, description TEXT, status TEXT NOT NULL, priority INTEGER DEFAULT 3, issue_type TEXT DEFAULT 'task', estimated_minutes INTEGER, created_at TEXT, updated_at TEXT, closed_at TEXT, tombstone INTEGER DEFAULT 0);
		CREATE TABLE labels (issue_id TEXT NOT NULL, label TEXT NOT NULL);
		CREATE TABLE dependencies (issue_id TEXT NOT NULL, depends_on_id TEXT NOT NULL, type TEXT NOT NULL);
	`); err != nil {
		_ = liveDB.Close()
		t.Fatal(err)
	}
	loadedIssues, err := loader.LoadIssuesFromFile(filepath.Join(beadsDir, "issues.jsonl"))
	if err != nil {
		_ = liveDB.Close()
		t.Fatal(err)
	}
	for _, iss := range loadedIssues {
		var cl interface{}
		if iss.ClosedAt != nil {
			cl = iss.ClosedAt.UTC().Format(time.RFC3339)
		}
		if _, err := liveDB.Exec(
			`INSERT INTO issues (id, title, description, status, priority, issue_type, created_at, updated_at, closed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			iss.ID, iss.Title, iss.Description, string(iss.Status), iss.Priority, string(iss.IssueType),
			iss.CreatedAt.UTC().Format(time.RFC3339), iss.UpdatedAt.UTC().Format(time.RFC3339), cl,
		); err != nil {
			_ = liveDB.Close()
			t.Fatal(err)
		}
		for _, lbl := range iss.Labels {
			if _, err := liveDB.Exec(`INSERT INTO labels (issue_id, label) VALUES (?, ?)`, iss.ID, lbl); err != nil {
				_ = liveDB.Close()
				t.Fatal(err)
			}
		}
		for _, dep := range iss.Dependencies {
			if _, err := liveDB.Exec(`INSERT INTO dependencies (issue_id, depends_on_id, type) VALUES (?, ?, ?)`, dep.IssueID, dep.DependsOnID, string(dep.Type)); err != nil {
				_ = liveDB.Close()
				t.Fatal(err)
			}
		}
	}
	_ = liveDB.Close()

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("add", ".beads/issues.jsonl", ".beads/sprints.jsonl")
	runGit("commit", "-m", "initial fixture")

	fakeBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeBin, "br"), []byte("#!/usr/bin/env bash\necho \"--db --json --no-auto-import --no-auto-flush --claim\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// P33-3: --robot-graph --graph-root ROOT-X --graph-depth 2 --recipe top4 returns all 4 depth<=2 nodes (never 3!).
	grOut, grErr, err := runCommandWithTimeout(t, repo, exe, "--robot-graph", "--label", "graph", "--graph-root", "ROOT-X", "--graph-depth", "2", "--recipe", "top4")
	if err != nil {
		t.Fatalf("P33-3 --robot-graph failed: %v\n%s", err, grErr)
	}
	var grResp struct {
		Nodes     int `json:"nodes"`
		Adjacency struct {
			Nodes []struct {
				ID string `json:"id"`
			} `json:"nodes"`
		} `json:"adjacency"`
	}
	if err := json.Unmarshal([]byte(grOut), &grResp); err != nil {
		t.Fatalf("P33-3 decode --robot-graph: %v\n%s", err, grOut)
	}
	if grResp.Nodes != 4 || len(grResp.Adjacency.Nodes) != 4 {
		t.Fatalf("P33-3 expected 4 depth<=2 nodes under --recipe top4, got count=%d adj=%+v", grResp.Nodes, grResp.Adjacency.Nodes)
	}

	// P34-A4: Depth relaxation on already-selected node C-R (d=3 via B-R -> relaxes to d=2 via Z-R) must unlock D-R (d=3).
	grRelaxOut, grRelaxErr, err := runCommandWithTimeout(t, repo, exe, "--robot-graph", "--label", "relax", "--graph-root", "ROOT-R", "--graph-depth", "3", "--recipe", "top6")
	if err != nil {
		t.Fatalf("P34-A4 --robot-graph depth-3 relaxation failed: %v\n%s", err, grRelaxErr)
	}
	if !strings.Contains(grRelaxOut, `"nodes":6`) || !strings.Contains(grRelaxOut, `"D-R"`) {
		t.Fatalf("P34-A4 expected all 6 depth<=3 nodes including D-R after selectedDepth relaxation:\n%s", grRelaxOut)
	}

	// W39-2 + P34-A5: --robot-blocker-chain honors --robot-not-ready-labels and emits explicit "claimable":false in raw JSON.
	bcNR, bcNRErr, err := runCommandWithTimeout(t, repo, exe, "--robot-blocker-chain", "BLK-TARGET", "--robot-not-ready-labels", "needs-spec")
	if err != nil {
		t.Fatalf("W39-2 --robot-blocker-chain with not-ready label failed: %v\n%s", err, bcNRErr)
	}
	if !strings.Contains(bcNR, `"claimable":false`) || !strings.Contains(bcNR, `"not_ready":true`) {
		t.Fatalf("P34-A5 expected explicit \"claimable\":false and \"not_ready\":true in raw JSON:\n%s", bcNR)
	}
	var parsedBC struct {
		Result struct {
			RootBlockers []struct {
				ID         string `json:"id"`
				Actionable bool   `json:"actionable"`
				Claimable  bool   `json:"claimable"`
				NotReady   bool   `json:"not_ready"`
			} `json:"root_blockers"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(bcNR), &parsedBC); err != nil {
		t.Fatalf("W39-2 decode --robot-blocker-chain: %v\n%s", err, bcNR)
	}
	if len(parsedBC.Result.RootBlockers) != 1 || parsedBC.Result.RootBlockers[0].ID != "NR-ROOT" ||
		!parsedBC.Result.RootBlockers[0].Actionable || parsedBC.Result.RootBlockers[0].Claimable || !parsedBC.Result.RootBlockers[0].NotReady {
		t.Fatalf("W39-2 expected NR-ROOT actionable=true claimable=false not_ready=true, got %+v", parsedBC.Result.RootBlockers)
	}
	bcLive, bcLiveErr, err := runCommandWithTimeout(t, repo, exe, "--robot-blocker-chain", "BLK-TARGET")
	if err != nil {
		t.Fatalf("W39-2 --robot-blocker-chain without not-ready label failed: %v\n%s", err, bcLiveErr)
	}
	var parsedBCLive struct {
		Result struct {
			RootBlockers []struct {
				ID         string `json:"id"`
				Actionable bool   `json:"actionable"`
				Claimable  bool   `json:"claimable"`
				NotReady   bool   `json:"not_ready"`
			} `json:"root_blockers"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(bcLive), &parsedBCLive); err != nil {
		t.Fatalf("W39-2 decode live --robot-blocker-chain: %v\n%s", err, bcLive)
	}
	if len(parsedBCLive.Result.RootBlockers) != 1 || !parsedBCLive.Result.RootBlockers[0].Claimable || parsedBCLive.Result.RootBlockers[0].NotReady {
		t.Fatalf("W39-2 without not-ready label expected NR-ROOT claimable=true not_ready=false, got %+v", parsedBCLive.Result.RootBlockers)
	}

	// W39-3: --priority-brief emits verified --priority= Command column on live tracker, omits it on --as-of HEAD.
	briefLivePath := filepath.Join(t.TempDir(), "brief_live.md")
	if _, briefErr, err := runCommandWithTimeout(t, repo, exe, "--priority-brief", briefLivePath); err != nil {
		t.Fatalf("W39-3 --priority-brief live failed: %v\n%s", err, briefErr)
	}
	briefLiveRaw, err := os.ReadFile(briefLivePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(briefLiveRaw), "| Command |") || !strings.Contains(string(briefLiveRaw), "--priority=") {
		t.Fatalf("W39-3 live --priority-brief missing verified priority Command column:\n%s", string(briefLiveRaw))
	}
	briefAsOfPath := filepath.Join(t.TempDir(), "brief_asof.md")
	if _, briefErr, err := runCommandWithTimeout(t, repo, exe, "--priority-brief", briefAsOfPath, "--as-of", "HEAD"); err != nil {
		t.Fatalf("W39-3 --priority-brief --as-of HEAD failed: %v\n%s", err, briefErr)
	}
	briefAsOfRaw, err := os.ReadFile(briefAsOfPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(briefAsOfRaw), "| Command |") || strings.Contains(string(briefAsOfRaw), "--priority=") {
		t.Fatalf("W39-3 --as-of HEAD --priority-brief leaked mutation command:\n%s", string(briefAsOfRaw))
	}

	// W39-5 + P33-4: --robot-sprint-list --label auth honors CandidateIDs scope, deduplicates bead_ids,
	// emits summary progress fields, and schemas match for robot-sprint-list & robot-sprint-show.
	slOut, slErr, err := runCommandWithTimeout(t, repo, exe, "--robot-sprint-list", "--label", "auth")
	if err != nil {
		t.Fatalf("W39-5 --robot-sprint-list --label auth failed: %v\n%s", err, slErr)
	}
	if strings.Contains(slOut, "OUT-SPRINT") {
		t.Fatalf("W39-5 --robot-sprint-list --label auth leaked OUT-SPRINT:\n%s", slOut)
	}
	var parsedSL struct {
		SprintCount int `json:"sprint_count"`
		Sprints     []struct {
			ID              string   `json:"id"`
			BeadIDs         []string `json:"bead_ids"`
			Status          string   `json:"status"`
			IsActive        bool     `json:"is_active"`
			TotalIssues     int      `json:"total_issues"`
			CompletedIssues int      `json:"completed_issues"`
			RemainingIssues int      `json:"remaining_issues"`
			PercentComplete float64  `json:"percent_complete"`
		} `json:"sprints"`
	}
	if err := json.Unmarshal([]byte(slOut), &parsedSL); err != nil {
		t.Fatalf("W39-5 decode --robot-sprint-list: %v\n%s", err, slOut)
	}
	if parsedSL.SprintCount != 2 || len(parsedSL.Sprints) != 2 {
		t.Fatalf("W39-5 expected 2 sprints (active + unscheduled), got %+v", parsedSL)
	}
	sp := parsedSL.Sprints[0]
	if sp.Status != "active" || !sp.IsActive || len(sp.BeadIDs) != 3 || sp.TotalIssues != 3 || sp.CompletedIssues != 1 || sp.RemainingIssues != 2 {
		t.Fatalf("W39-5 unexpected enriched scoped sprint summary: %+v", sp)
	}
	spUnsched := parsedSL.Sprints[1]
	if spUnsched.ID != "sprint-unsched" || spUnsched.Status != "unscheduled" || spUnsched.IsActive {
		t.Fatalf("P34-A11 expected undated sprint to have status=\"unscheduled\" is_active=false, got %+v", spUnsched)
	}
	for _, sc := range []struct {
		cmd  string
		want string
	}{
		{cmd: "robot-sprint-list", want: "percent_complete"},
		{cmd: "robot-sprint-list", want: `"created_at"`},
		{cmd: "robot-sprint-show", want: `"signals"`},
		{cmd: "robot-blocker-chain", want: `"claimable"`},
		{cmd: "robot-blocker-chain", want: `"not_ready"`},
	} {
		scOut, scErr, err := runCommandWithTimeout(t, repo, exe, "--robot-schema", "--schema-command", sc.cmd)
		if err != nil || !strings.Contains(scOut, sc.want) {
			t.Fatalf("schema %s missing %q: err=%v stderr=%s out=%s", sc.cmd, sc.want, err, scErr, scOut)
		}
	}

	// W39-1 + P34-B1: --export-pages writes tracker_cli="br" into BOTH data/meta.json AND SQLite export_meta,
	// and --export-graph HTML emits tracker_cli="br".
	pagesDir := filepath.Join(t.TempDir(), "pages_w39")
	if _, pErr, err := runCommandWithTimeout(t, repo, exe, "--export-pages", pagesDir); err != nil {
		t.Fatalf("W39-1 --export-pages failed: %v\n%s", err, pErr)
	}
	metaRaw, err := os.ReadFile(filepath.Join(pagesDir, "data", "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var metaDoc struct {
		TrackerCLI string `json:"tracker_cli"`
	}
	if err := json.Unmarshal(metaRaw, &metaDoc); err != nil || metaDoc.TrackerCLI != "br" {
		t.Fatalf("W39-1 expected meta.json tracker_cli=\"br\", got err=%v meta=%s", err, string(metaRaw))
	}
	expDB, err := sql.Open("sqlite", filepath.Join(pagesDir, "beads.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer expDB.Close()
	var sqliteTrackerCLI string
	if err := expDB.QueryRow(`SELECT value FROM export_meta WHERE key = 'tracker_cli'`).Scan(&sqliteTrackerCLI); err != nil || sqliteTrackerCLI != "br" {
		t.Fatalf("P34-B1 expected SQLite export_meta tracker_cli=\"br\", got %q err=%v", sqliteTrackerCLI, err)
	}
	graphPath := filepath.Join(t.TempDir(), "graph_w39.html")
	if _, gErr, err := runCommandWithTimeout(t, repo, exe, "--export-graph", graphPath); err != nil {
		t.Fatalf("W39-1 --export-graph failed: %v\n%s", err, gErr)
	}
	graphHTML, err := os.ReadFile(graphPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(graphHTML), `"tracker_cli":"br"`) {
		t.Fatalf("W39-1 standalone graph HTML missing \"tracker_cli\":\"br\"")
	}
}

func TestPass35_And_Wave40_CLI(t *testing.T) {
	exe := buildTestBinary(t)
	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	staleDate := now.AddDate(0, 0, -45).Format(time.RFC3339)
	recentDate := now.AddDate(0, 0, -1).Format(time.RFC3339)
	startDate := now.AddDate(0, 0, -3).Format(time.RFC3339)
	endDate := now.AddDate(0, 0, 7).Format(time.RFC3339)

	issuesJSONL := strings.Join([]string{
		fmt.Sprintf(`{"id":"BLK-NR","title":"Unblocker with wip label","status":"open","priority":4,"issue_type":"task","labels":["wip","core"],"estimated_minutes":120,"created_at":%q,"updated_at":%q}`, staleDate, staleDate),
		fmt.Sprintf(`{"id":"DEP-1","title":"Downstream alpha","status":"open","priority":0,"issue_type":"task","labels":["core"],"dependencies":[{"issue_id":"DEP-1","depends_on_id":"BLK-NR","type":"blocks"}],"created_at":%q,"updated_at":%q}`, recentDate, recentDate),
		fmt.Sprintf(`{"id":"DEP-2","title":"Downstream beta","status":"open","priority":0,"issue_type":"task","labels":["core"],"dependencies":[{"issue_id":"DEP-2","depends_on_id":"BLK-NR","type":"blocks"}],"created_at":%q,"updated_at":%q}`, recentDate, recentDate),
		fmt.Sprintf(`{"id":"DEP-3","title":"Downstream gamma","status":"open","priority":0,"issue_type":"task","labels":["core"],"dependencies":[{"issue_id":"DEP-3","depends_on_id":"BLK-NR","type":"blocks"}],"created_at":%q,"updated_at":%q}`, recentDate, recentDate),
		fmt.Sprintf(`{"id":"CYC-1","title":"Cycle node one","status":"open","priority":2,"issue_type":"task","labels":["core"],"dependencies":[{"issue_id":"CYC-1","depends_on_id":"CYC-2","type":"blocks"}],"created_at":%q,"updated_at":%q}`, recentDate, recentDate),
		fmt.Sprintf(`{"id":"CYC-2","title":"Cycle node two","status":"open","priority":2,"issue_type":"task","labels":["core"],"dependencies":[{"issue_id":"CYC-2","depends_on_id":"CYC-1","type":"blocks"}],"created_at":%q,"updated_at":%q}`, recentDate, recentDate),
		fmt.Sprintf(`{"id":"READY-1","title":"Ready standalone sprint bead","status":"open","priority":1,"issue_type":"task","labels":["core"],"estimated_minutes":60,"created_at":%q,"updated_at":%q}`, recentDate, recentDate),
		fmt.Sprintf(`{"id":"CLOSED-NR","title":"Closed bead with wip label","status":"closed","priority":2,"issue_type":"task","labels":["wip","core"],"created_at":%q,"updated_at":%q,"closed_at":%q}`, staleDate, recentDate, recentDate),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(issuesJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	sprintsJSONL := fmt.Sprintf(`{"id":"sp-active","name":"Active Sprint","start_date":%q,"end_date":%q,"bead_ids":["READY-1","BLK-NR","DEP-1"]}`+"\n"+`{"id":"sp-undated","name":"Undated Sprint","bead_ids":["READY-1"]}`+"\n", startDate, endDate)
	if err := os.WriteFile(filepath.Join(beadsDir, "sprints.jsonl"), []byte(sprintsJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	// Authoritative SQLite .beads/beads.db + metadata.json matching issues.jsonl.
	if err := os.WriteFile(filepath.Join(beadsDir, "metadata.json"), []byte(`{"database":"beads.db","jsonl_export":"issues.jsonl"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	liveDB, err := sql.Open("sqlite", filepath.Join(beadsDir, "beads.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := liveDB.Exec(`
		CREATE TABLE issues (id TEXT PRIMARY KEY, title TEXT, description TEXT, status TEXT, priority INTEGER, issue_type TEXT, estimated_minutes INTEGER, created_at TEXT, updated_at TEXT, closed_at TEXT);
		CREATE TABLE labels (issue_id TEXT NOT NULL, label TEXT NOT NULL);
		CREATE TABLE dependencies (issue_id TEXT NOT NULL, depends_on_id TEXT NOT NULL, type TEXT NOT NULL);
	`); err != nil {
		_ = liveDB.Close()
		t.Fatal(err)
	}
	loadedIssues, err := loader.LoadIssuesFromFile(filepath.Join(beadsDir, "issues.jsonl"))
	if err != nil {
		_ = liveDB.Close()
		t.Fatal(err)
	}
	for _, iss := range loadedIssues {
		var est interface{}
		if iss.EstimatedMinutes != nil {
			est = *iss.EstimatedMinutes
		}
		if _, err := liveDB.Exec(
			`INSERT INTO issues (id, title, description, status, priority, issue_type, estimated_minutes, created_at, updated_at, closed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)`,
			iss.ID, iss.Title, iss.Description, string(iss.Status), iss.Priority, string(iss.IssueType), est,
			iss.CreatedAt.UTC().Format(time.RFC3339), iss.UpdatedAt.UTC().Format(time.RFC3339),
		); err != nil {
			_ = liveDB.Close()
			t.Fatal(err)
		}
		for _, lbl := range iss.Labels {
			if _, err := liveDB.Exec(`INSERT INTO labels (issue_id, label) VALUES (?, ?)`, iss.ID, lbl); err != nil {
				_ = liveDB.Close()
				t.Fatal(err)
			}
		}
		for _, dep := range iss.Dependencies {
			if _, err := liveDB.Exec(`INSERT INTO dependencies (issue_id, depends_on_id, type) VALUES (?, ?, ?)`, dep.IssueID, dep.DependsOnID, string(dep.Type)); err != nil {
				_ = liveDB.Close()
				t.Fatal(err)
			}
		}
	}
	_ = liveDB.Close()

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".beads/issues.jsonl", ".beads/sprints.jsonl", "app.go")
	runGit("commit", "-m", "feat: implement app without bead reference")

	fakeBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeBin, "br"), []byte("#!/usr/bin/env bash\necho \"--db --json --no-auto-import --no-auto-flush --claim\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// 1. P35-A1-1 + W40-4: --robot-blocker-chain emits actions live, withholds claim on --robot-not-ready-labels wip,
	//    and clears claimable=false + actions=nil on --as-of HEAD.
	bcLive, bcErr, err := runCommandWithTimeout(t, repo, exe, "--robot-blocker-chain", "DEP-1")
	if err != nil {
		t.Fatalf("--robot-blocker-chain live failed: %v\n%s", err, bcErr)
	}
	if !strings.Contains(bcLive, `"claim":{`) || !strings.Contains(bcLive, `--claim`) {
		t.Fatalf("W40-4 live --robot-blocker-chain missing verified claim action:\n%s", bcLive)
	}
	bcNR, bcNRErr, err := runCommandWithTimeout(t, repo, exe, "--robot-blocker-chain", "DEP-1", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("--robot-blocker-chain --robot-not-ready-labels failed: %v\n%s", err, bcNRErr)
	}
	if strings.Contains(bcNR, `--claim`) || !strings.Contains(bcNR, `"not_ready":true`) || !strings.Contains(bcNR, `"show":{`) {
		t.Fatalf("W40-4 --robot-blocker-chain wip expected not_ready=true, show kept, claim withheld:\n%s", bcNR)
	}
	bcHist, bcHistErr, err := runCommandWithTimeout(t, repo, exe, "--robot-blocker-chain", "DEP-1", "--as-of", "HEAD")
	if err != nil {
		t.Fatalf("P35-A1-1 --robot-blocker-chain --as-of HEAD failed: %v\n%s", err, bcHistErr)
	}
	if strings.Contains(bcHist, `"claimable":true`) || strings.Contains(bcHist, `"actions":`) {
		t.Fatalf("P35-A1-1 --robot-blocker-chain --as-of HEAD must set claimable=false and omit actions:\n%s", bcHist)
	}

	// 2. P35-A1-4: Empty scope --robot-orphans returns 0 commits / 0 orphans / 0 ratio.
	orpOut, orpErr, err := runCommandWithTimeout(t, repo, exe, "--robot-orphans", "--label", "nonexistent-scope")
	if err != nil {
		t.Fatalf("P35-A1-4 --robot-orphans empty scope failed: %v\n%s", err, orpErr)
	}
	var orpResp struct {
		Stats struct {
			TotalCommits int     `json:"total_commits"`
			OrphanCount  int     `json:"orphan_count"`
			OrphanRatio  float64 `json:"orphan_ratio"`
		} `json:"stats"`
		Candidates []interface{} `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(orpOut), &orpResp); err != nil {
		t.Fatalf("decode --robot-orphans: %v\n%s", err, orpOut)
	}
	if orpResp.Stats.TotalCommits != 0 || orpResp.Stats.OrphanCount != 0 || orpResp.Stats.OrphanRatio != 0 || len(orpResp.Candidates) != 0 {
		t.Fatalf("P35-A1-4 empty scope --robot-orphans expected all zeros, got %+v", orpResp)
	}

	// 3. W40-1: --robot-alerts & --robot-triage emit verified action_command live (honoring --robot-not-ready-labels wip),
	//    and strip all alert actions on --as-of HEAD.
	alLive, alErr, err := runCommandWithTimeout(t, repo, exe, "--robot-alerts")
	if err != nil {
		t.Fatalf("W40-1 --robot-alerts live failed: %v\n%s", err, alErr)
	}
	if !strings.Contains(alLive, `"action_command"`) || !strings.Contains(alLive, `'--claim'`) || !strings.Contains(alLive, `'show' '--json'`) {
		t.Fatalf("W40-1 live --robot-alerts missing verified action_command:\n%s", alLive)
	}
	alNR, alNRErr, err := runCommandWithTimeout(t, repo, exe, "--robot-alerts", "--alert-type", "blocking_cascade", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W40-1 --robot-alerts --robot-not-ready-labels failed: %v\n%s", err, alNRErr)
	}
	if strings.Contains(alNR, `'--claim'`) {
		t.Fatalf("W40-1 --robot-alerts --robot-not-ready-labels wip leaked --claim on BLK-NR:\n%s", alNR)
	}
	alHist, alHistErr, err := runCommandWithTimeout(t, repo, exe, "--robot-alerts", "--as-of", "HEAD")
	if err != nil {
		t.Fatalf("W40-1 --robot-alerts --as-of HEAD failed: %v\n%s", err, alHistErr)
	}
	if strings.Contains(alHist, `"action_command"`) {
		t.Fatalf("W40-1 --robot-alerts --as-of HEAD leaked action_command:\n%s", alHist)
	}

	// 4. W40-4 + Pass 36: --robot-whatif (single, batch, --as-of HEAD), --robot-sprint-show (flag & env fallback),
	//    --robot-capacity (--robot-max-results 1 invariant claimable_count <= actionable_count), and closed-issue not_ready=false.
	wiSingle, wiSErr, err := runCommandWithTimeout(t, repo, exe, "--robot-whatif", "READY-1")
	if err != nil {
		t.Fatalf("W40-4 --robot-whatif single failed: %v\n%s", err, wiSErr)
	}
	if !strings.Contains(wiSingle, `'--claim' '--' 'READY-1'`) {
		t.Fatalf("W40-4 --robot-whatif single missing verified claim action:\n%s", wiSingle)
	}
	wiHist, wiHErr, err := runCommandWithTimeout(t, repo, exe, "--robot-whatif", "READY-1", "--as-of", "HEAD")
	if err != nil {
		t.Fatalf("W40-4 --robot-whatif --as-of HEAD failed: %v\n%s", err, wiHErr)
	}
	if strings.Contains(wiHist, `"actions":`) || strings.Contains(wiHist, `"claimable":true`) {
		t.Fatalf("W40-4 --robot-whatif --as-of HEAD leaked actions or claimable=true:\n%s", wiHist)
	}
	wiOut, wiErr, err := runCommandWithTimeout(t, repo, exe, "--robot-whatif", "BLK-NR,READY-1", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W40-4 --robot-whatif batch failed: %v\n%s", err, wiErr)
	}
	if !strings.Contains(wiOut, `"not_ready":true`) || !strings.Contains(wiOut, `'--claim' '--' 'READY-1'`) || strings.Contains(wiOut, `'--claim' '--' 'BLK-NR'`) {
		t.Fatalf("W40-4 --robot-whatif batch expected READY-1 claim + BLK-NR not_ready without claim:\n%s", wiOut)
	}
	bcClosedNR, bcClErr, err := runCommandWithTimeout(t, repo, exe, "--robot-blocker-chain", "CLOSED-NR", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("A36-P2-5 --robot-blocker-chain CLOSED-NR failed: %v\n%s", err, bcClErr)
	}
	if strings.Contains(bcClosedNR, `"not_ready":true`) {
		t.Fatalf("A36-P2-5 closed issue carrying wip label must not emit not_ready=true:\n%s", bcClosedNR)
	}
	spOut, spErr, err := runCommandWithTimeout(t, repo, exe, "--robot-sprint-show", "sp-active", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W40-4 --robot-sprint-show failed: %v\n%s", err, spErr)
	}
	if !strings.Contains(spOut, `"not_ready":true`) || !strings.Contains(spOut, `'--claim' '--' 'READY-1'`) || strings.Contains(spOut, `'--claim' '--' 'BLK-NR'`) {
		t.Fatalf("W40-4 --robot-sprint-show expected READY-1 claim & BLK-NR not_ready:\n%s", spOut)
	}
	t.Setenv("BV_ROBOT_NOT_READY_LABELS", "wip")
	spEnvOut, spEnvErr, err := runCommandWithTimeout(t, repo, exe, "--robot-sprint-show", "sp-active")
	if err != nil {
		t.Fatalf("W40-4 --robot-sprint-show via BV_ROBOT_NOT_READY_LABELS failed: %v\n%s", err, spEnvErr)
	}
	if !strings.Contains(spEnvOut, `"not_ready":true`) || strings.Contains(spEnvOut, `'--claim' '--' 'BLK-NR'`) {
		t.Fatalf("W40-4 --robot-sprint-show must honor BV_ROBOT_NOT_READY_LABELS:\n%s", spEnvOut)
	}
	t.Setenv("BV_ROBOT_NOT_READY_LABELS", "")
	capOut, capErr, err := runCommandWithTimeout(t, repo, exe, "--robot-capacity", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W40-4 --robot-capacity failed: %v\n%s", err, capErr)
	}
	if !strings.Contains(capOut, `"claimable_count"`) || !strings.Contains(capOut, `"not_ready":true`) || strings.Contains(capOut, `'--claim' '--' 'BLK-NR'`) {
		t.Fatalf("W40-4 --robot-capacity expected claimable_count & BLK-NR not_ready without claim:\n%s", capOut)
	}
	capMaxOut, capMaxErr, err := runCommandWithTimeout(t, repo, exe, "--robot-capacity", "--robot-max-results", "1")
	if err != nil {
		t.Fatalf("A36-P1-3 --robot-capacity --robot-max-results 1 failed: %v\n%s", err, capMaxErr)
	}
	var capMaxResp struct {
		ActionableCount int      `json:"actionable_count"`
		ClaimableCount  int      `json:"claimable_count"`
		Actionable      []string `json:"actionable"`
	}
	if err := json.Unmarshal([]byte(capMaxOut), &capMaxResp); err != nil {
		t.Fatalf("decode --robot-capacity: %v\n%s", err, capMaxOut)
	}
	if capMaxResp.ClaimableCount > capMaxResp.ActionableCount || len(capMaxResp.Actionable) != 1 {
		t.Fatalf("A36-P1-3 --robot-capacity --robot-max-results 1 violated claimable_count <= actionable_count: %+v", capMaxResp)
	}

	// 5. W40-6: --robot-insights cycle_break.suggestions[].action_command live vs --as-of HEAD + --priority-brief & --export-md Command columns.
	insLive, insErr, err := runCommandWithTimeout(t, repo, exe, "--robot-insights")
	if err != nil {
		t.Fatalf("W40-6 --robot-insights live failed: %v\n%s", err, insErr)
	}
	if !strings.Contains(insLive, `'dep' 'remove' '--json' '--' 'CYC-`) {
		t.Fatalf("W40-6 live --robot-insights missing cycle_break dep remove action_command:\n%s", insLive)
	}
	insHist, insHistErr, err := runCommandWithTimeout(t, repo, exe, "--robot-insights", "--as-of", "HEAD")
	if err != nil {
		t.Fatalf("W40-6 --robot-insights --as-of HEAD failed: %v\n%s", err, insHistErr)
	}
	if strings.Contains(insHist, `'dep' 'remove' '--json' '--' 'CYC-`) {
		t.Fatalf("W40-6 --robot-insights --as-of HEAD leaked cycle_break action_command:\n%s", insHist)
	}
	briefPath := filepath.Join(t.TempDir(), "brief_w40.md")
	if _, bErr, err := runCommandWithTimeout(t, repo, exe, "--priority-brief", briefPath); err != nil {
		t.Fatalf("W40-6 --priority-brief failed: %v\n%s", err, bErr)
	}
	briefRaw, _ := os.ReadFile(briefPath)
	if !strings.Contains(string(briefRaw), `'dep' 'remove' '--json' '--' 'CYC-`) {
		t.Fatalf("W40-6 --priority-brief missing Cycle Break Command column:\n%s", string(briefRaw))
	}
	mdPath := filepath.Join(t.TempDir(), "report_w40.md")
	if _, mErr, err := runCommandWithTimeout(t, repo, exe, "--export-md", mdPath); err != nil {
		t.Fatalf("W40-6 --export-md failed: %v\n%s", err, mErr)
	}
	mdRaw, _ := os.ReadFile(mdPath)
	if !strings.Contains(string(mdRaw), `'dep' 'remove' '--json' '--' 'CYC-`) {
		t.Fatalf("W40-6 --export-md missing Cycle Break Command column:\n%s", string(mdRaw))
	}

	// 6. P35-A2-1 + W40-4: --export-pages data/sprints.json emits status="unscheduled" for undated sprint
	//    and enriched claimable/not_ready/actions on sprint beads.
	pagesDir := filepath.Join(t.TempDir(), "pages_w40")
	if _, pErr, err := runCommandWithTimeout(t, repo, exe, "--export-pages", pagesDir, "--robot-not-ready-labels", "wip"); err != nil {
		t.Fatalf("W40-4 --export-pages failed: %v\n%s", err, pErr)
	}
	sprintsRaw, err := os.ReadFile(filepath.Join(pagesDir, "data", "sprints.json"))
	if err != nil {
		t.Fatal(err)
	}
	sprintsJSON := string(sprintsRaw)
	if !strings.Contains(sprintsJSON, `"status":"unscheduled"`) || !strings.Contains(sprintsJSON, `"not_ready":true`) ||
		!strings.Contains(sprintsJSON, `'--claim' '--' 'READY-1'`) || strings.Contains(sprintsJSON, `'--claim' '--' 'BLK-NR'`) {
		t.Fatalf("P35-A2-1/W40-4 data/sprints.json missing unscheduled status or enriched sprint bead actions / leaked BLK-NR claim:\n%s", sprintsJSON)
	}

	// 6b. Provisional/partial source authority (claim_safe=false despite valid metadata/origin) withholds
	//     mutating alert/capacity commands while keeping read-only show alerts!
	//     Include 3 valid extra rows so 1 corrupt line stays under the 10% loader abort threshold (1/12 = 8.3%).
	partialJSONL := issuesJSONL +
		fmt.Sprintf(`{"id":"FILL-1","title":"Fill 1","status":"closed","priority":3,"issue_type":"task","created_at":%q,"updated_at":%q,"closed_at":%q}`+"\n", staleDate, recentDate, recentDate) +
		fmt.Sprintf(`{"id":"FILL-2","title":"Fill 2","status":"closed","priority":3,"issue_type":"task","created_at":%q,"updated_at":%q,"closed_at":%q}`+"\n", staleDate, recentDate, recentDate) +
		fmt.Sprintf(`{"id":"FILL-3","title":"Fill 3","status":"closed","priority":3,"issue_type":"task","created_at":%q,"updated_at":%q,"closed_at":%q}`+"\n", staleDate, recentDate, recentDate) +
		"{corrupt-jsonl-line\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(partialJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	provAlerts, provAErr, err := runCommandWithTimeout(t, repo, exe, "--db", filepath.Join(beadsDir, "issues.jsonl"), "--robot-alerts")
	if err != nil {
		t.Fatalf("W40-1 provisional --robot-alerts failed: %v\n%s", err, provAErr)
	}
	if !strings.Contains(provAlerts, `"claim_safe":false`) {
		t.Fatalf("W40-1 expected claim_safe=false on partial JSONL source:\n%s", provAlerts)
	}
	if strings.Contains(provAlerts, `'--claim'`) || strings.Contains(provAlerts, `'--priority=`) {
		t.Fatalf("W40-1 provisional --db issues.jsonl leaked mutating alert command:\n%s", provAlerts)
	}
	if !strings.Contains(provAlerts, `'show' '--json'`) {
		t.Fatalf("W40-1 provisional live --db issues.jsonl should keep read-only show alert command:\n%s", provAlerts)
	}
	provCap, provCErr, err := runCommandWithTimeout(t, repo, exe, "--db", filepath.Join(beadsDir, "issues.jsonl"), "--robot-capacity")
	if err != nil {
		t.Fatalf("W40-4 provisional --robot-capacity failed: %v\n%s", err, provCErr)
	}
	if !strings.Contains(provCap, `"claim_safe":false`) || strings.Contains(provCap, `'--claim'`) {
		t.Fatalf("W40-4 provisional --db issues.jsonl expected claim_safe=false without --claim:\n%s", provCap)
	}

	// 7. Schema parity for all updated commands.
	for _, sc := range []struct {
		cmd  string
		want string
	}{
		{cmd: "robot-alerts", want: `"action_command"`},
		{cmd: "robot-blocker-chain", want: `"actions"`},
		{cmd: "robot-whatif", want: `"claimable"`},
		{cmd: "robot-sprint-show", want: `"eta_days"`},
		{cmd: "robot-capacity", want: `"claimable_count"`},
	} {
		scOut, scErr, err := runCommandWithTimeout(t, repo, exe, "--robot-schema", "--schema-command", sc.cmd)
		if err != nil || !strings.Contains(scOut, sc.want) {
			t.Fatalf("W40 schema %s missing %q: err=%v stderr=%s", sc.cmd, sc.want, err, scErr)
		}
	}
}

func TestPass37AndWave41_CLIReadinessActionsAndExports(t *testing.T) {
	exe := buildTestBinary(t)
	repo := t.TempDir()
	beadsDir := filepath.Join(repo, ".beads")
	if err := os.MkdirAll(beadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	staleTime := now.AddDate(0, 0, -25).Format(time.RFC3339)
	recentTime := now.Add(-2 * time.Hour).Format(time.RFC3339)
	sprintStart := now.AddDate(0, 0, -3).Format(time.RFC3339)
	sprintEnd := now.AddDate(0, 0, 7).Format(time.RFC3339)

	// Commit 1: READY-1 open, BLK-NR open with wip + backend, DEP-1 blocked on READY-1 & BLK-NR (initially status=blocked),
	// EPH-1 ephemeral with wip, TPL-1 template with wip, CLOSED-1 closed.
	jsonl1 := strings.Join([]string{
		fmt.Sprintf(`{"id":"READY-1","title":"Core auth root","status":"open","priority":1,"issue_type":"task","labels":["backend"],"estimated_minutes":60,"created_at":"%s","updated_at":"%s"}`, staleTime, staleTime),
		fmt.Sprintf(`{"id":"BLK-NR","title":"Draft API schema","status":"open","priority":1,"issue_type":"task","labels":["backend","wip"],"estimated_minutes":60,"created_at":"%s","updated_at":"%s"}`, recentTime, recentTime),
		fmt.Sprintf(`{"id":"DEP-1","title":"Frontend login form","status":"blocked","priority":1,"issue_type":"task","labels":["frontend"],"estimated_minutes":60,"dependencies":[{"issue_id":"DEP-1","depends_on_id":"READY-1","type":"blocks"},{"issue_id":"DEP-1","depends_on_id":"BLK-NR","type":"blocks"}],"created_at":"%s","updated_at":"%s"}`, staleTime, staleTime),
		fmt.Sprintf(`{"id":"DEP-2","title":"Frontend profile","status":"open","priority":2,"issue_type":"task","labels":["frontend"],"estimated_minutes":60,"dependencies":[{"issue_id":"DEP-2","depends_on_id":"READY-1","type":"blocks"}],"created_at":"%s","updated_at":"%s"}`, recentTime, recentTime),
		fmt.Sprintf(`{"id":"EPH-1","title":"Ephemeral scratch","status":"open","priority":3,"issue_type":"task","ephemeral":true,"labels":["wip"],"created_at":"%s","updated_at":"%s"}`, recentTime, recentTime),
		fmt.Sprintf(`{"id":"TPL-1","title":"Template card","status":"open","priority":3,"issue_type":"task","is_template":true,"labels":["wip"],"created_at":"%s","updated_at":"%s"}`, recentTime, recentTime),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(jsonl1), 0o644); err != nil {
		t.Fatal(err)
	}
	sprintsJSONL := fmt.Sprintf(`{"id":"sp-w41","name":"Wave 41 Sprint","start_date":"%s","end_date":"%s","bead_ids":["READY-1","BLK-NR","DEP-1","EPH-1"]}`+"\n", sprintStart, sprintEnd)
	if err := os.WriteFile(filepath.Join(beadsDir, "sprints.jsonl"), []byte(sprintsJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	runGitAt := func(when time.Time, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		ts := when.UTC().Format(time.RFC3339)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
			"GIT_AUTHOR_DATE="+ts,
			"GIT_COMMITTER_DATE="+ts,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGitAt(now.Add(-48*time.Hour), "init")
	if err := os.WriteFile(filepath.Join(repo, "auth.go"), []byte("package app\nfunc Auth() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(now.Add(-48*time.Hour), "add", ".beads/issues.jsonl", ".beads/sprints.jsonl", "auth.go")
	runGitAt(now.Add(-48*time.Hour), "commit", "-m", "feat(READY-1): seed auth and sprint")
	linkedSHA := runGitAt(now.Add(-48*time.Hour), "rev-parse", "HEAD")

	// Commit 2 (24h later): DEP-1 transitions blocked -> open (producing blocked_hours & blocked_transitions in history.json!)
	// and touches auth.go referencing DEP-1 & READY-1.
	jsonl2 := strings.Replace(jsonl1, `"id":"DEP-1","title":"Frontend login form","status":"blocked"`, `"id":"DEP-1","title":"Frontend login form","status":"open"`, 1)
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(jsonl2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "auth.go"), []byte("package app\nfunc Auth() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(now.Add(-24*time.Hour), "add", ".beads/issues.jsonl", "auth.go")
	runGitAt(now.Add(-24*time.Hour), "commit", "-m", "fix(DEP-1): wire login to READY-1")

	// Commit 3: unlinked code commit touching auth.go (creates an orphan candidate with probable bead READY-1/DEP-1).
	if err := os.WriteFile(filepath.Join(repo, "auth.go"), []byte("package app\nfunc Auth() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitAt(now.Add(-2*time.Hour), "add", "auth.go")
	runGitAt(now.Add(-2*time.Hour), "commit", "-m", "fix: tweak auth token retry")
	orphanSHA := runGitAt(now.Add(-2*time.Hour), "rev-parse", "HEAD")

	// Create matching authoritative SQLite beads.db + metadata.json (ClaimSafe=true).
	if err := os.WriteFile(filepath.Join(beadsDir, "metadata.json"), []byte(`{"database":"beads.db","jsonl_export":"issues.jsonl"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	loadedIssues, err := loader.LoadIssuesFromFile(filepath.Join(beadsDir, "issues.jsonl"))
	if err != nil {
		t.Fatalf("LoadIssuesFromFile: %v", err)
	}
	liveDB, err := sql.Open("sqlite", filepath.Join(beadsDir, "beads.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = liveDB.Exec(`
		CREATE TABLE issues (id TEXT PRIMARY KEY, title TEXT, description TEXT, status TEXT, priority INTEGER, issue_type TEXT, estimated_minutes INTEGER, is_template INTEGER DEFAULT 0, ephemeral INTEGER DEFAULT 0, created_at TEXT, updated_at TEXT, closed_at TEXT);
		CREATE TABLE labels (issue_id TEXT, label TEXT);
		CREATE TABLE dependencies (issue_id TEXT, depends_on_id TEXT, type TEXT);
	`)
	if err != nil {
		_ = liveDB.Close()
		t.Fatal(err)
	}
	for _, iss := range loadedIssues {
		var est any
		if iss.EstimatedMinutes != nil {
			est = *iss.EstimatedMinutes
		}
		isTpl, isEph := 0, 0
		if iss.IsTemplate {
			isTpl = 1
		}
		if iss.Ephemeral {
			isEph = 1
		}
		if _, err := liveDB.Exec(
			`INSERT INTO issues (id, title, description, status, priority, issue_type, estimated_minutes, is_template, ephemeral, created_at, updated_at, closed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)`,
			iss.ID, iss.Title, iss.Description, string(iss.Status), iss.Priority, string(iss.IssueType), est, isTpl, isEph,
			iss.CreatedAt.UTC().Format(time.RFC3339), iss.UpdatedAt.UTC().Format(time.RFC3339),
		); err != nil {
			_ = liveDB.Close()
			t.Fatal(err)
		}
		for _, lbl := range iss.Labels {
			if _, err := liveDB.Exec(`INSERT INTO labels (issue_id, label) VALUES (?, ?)`, iss.ID, lbl); err != nil {
				_ = liveDB.Close()
				t.Fatal(err)
			}
		}
		for _, dep := range iss.Dependencies {
			if _, err := liveDB.Exec(`INSERT INTO dependencies (issue_id, depends_on_id, type) VALUES (?, ?, ?)`, dep.IssueID, dep.DependsOnID, string(dep.Type)); err != nil {
				_ = liveDB.Close()
				t.Fatal(err)
			}
		}
	}
	_ = liveDB.Close()

	fakeBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeBin, "br"), []byte("#!/usr/bin/env bash\necho \"--db --json --no-auto-import --no-auto-flush --claim\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// 1. A37-P2-2: --robot-plan --as-of HEAD clears claimable=false & actions=nil.
	planHist, planHErr, err := runCommandWithTimeout(t, repo, exe, "--robot-plan", "--as-of", "HEAD")
	if err != nil {
		t.Fatalf("A37-P2-2 --robot-plan --as-of HEAD failed: %v\n%s", err, planHErr)
	}
	if strings.Contains(planHist, `"claimable":true`) || strings.Contains(planHist, `"actions":{`) {
		t.Fatalf("A37-P2-2 --robot-plan --as-of HEAD leaked claimable=true or actions:\n%s", planHist)
	}

	// 2. A37-P2-1: --robot-whatif on template/ephemeral with --robot-not-ready-labels wip never sets not_ready=true.
	wiWithheld, wiWErr, err := runCommandWithTimeout(t, repo, exe, "--robot-whatif", "TPL-1,EPH-1,BLK-NR", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("A37-P2-1 --robot-whatif failed: %v\n%s", err, wiWErr)
	}
	var wiBatchDoc struct {
		BatchResult struct {
			Issues []struct {
				IssueID  string `json:"issue_id"`
				NotReady bool   `json:"not_ready"`
			} `json:"issues"`
		} `json:"batch_result"`
	}
	if err := json.Unmarshal([]byte(wiWithheld), &wiBatchDoc); err != nil {
		t.Fatalf("decode whatif batch: %v", err)
	}
	if len(wiBatchDoc.BatchResult.Issues) != 3 {
		t.Fatalf("A37-P2-1 expected 3 issues in whatif batch, got %d: %+v", len(wiBatchDoc.BatchResult.Issues), wiBatchDoc.BatchResult.Issues)
	}
	for _, it := range wiBatchDoc.BatchResult.Issues {
		if (it.IssueID == "TPL-1" || it.IssueID == "EPH-1") && it.NotReady {
			t.Fatalf("A37-P2-1 withheld issue %s must not emit not_ready=true", it.IssueID)
		}
		if it.IssueID == "BLK-NR" && !it.NotReady {
			t.Fatalf("A37-P2-1 expected BLK-NR not_ready=true")
		}
	}

	// 3. W41-2: --robot-forecast all honors --robot-not-ready-labels wip & attaches verified actions; --as-of strips actions.
	fcOut, fcErr, err := runCommandWithTimeout(t, repo, exe, "--robot-forecast", "all", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W41-2 --robot-forecast all failed: %v\n%s", err, fcErr)
	}
	var fcDoc struct {
		Forecasts []struct {
			IssueID   string              `json:"issue_id"`
			Status    string              `json:"status"`
			Priority  *int                `json:"priority"`
			Claimable bool                `json:"claimable"`
			NotReady  bool                `json:"not_ready"`
			Actions   *model.IssueActions `json:"actions"`
		} `json:"forecasts"`
	}
	if err := json.Unmarshal([]byte(fcOut), &fcDoc); err != nil {
		t.Fatalf("decode forecast: %v", err)
	}
	seenReadyFC, seenNRFC := false, false
	for _, f := range fcDoc.Forecasts {
		if f.IssueID == "EPH-1" {
			t.Fatalf("A37-P1-3 --robot-forecast all must exclude ephemeral EPH-1 without --robot-include-inactive")
		}
		if f.IssueID == "READY-1" {
			seenReadyFC = true
			if !f.Claimable || f.NotReady || f.Status != "open" || f.Priority == nil || *f.Priority != 1 || f.Actions == nil || f.Actions.Claim == nil {
				t.Fatalf("W41-2 forecast READY-1 mismatch: %+v", f)
			}
		}
		if f.IssueID == "BLK-NR" {
			seenNRFC = true
			if f.Claimable || !f.NotReady || f.Actions == nil || f.Actions.Claim != nil || f.Actions.Show == nil {
				t.Fatalf("W41-2 forecast BLK-NR mismatch: %+v", f)
			}
		}
	}
	if !seenReadyFC || !seenNRFC {
		t.Fatalf("W41-2 forecast missing READY-1 or BLK-NR: %+v", fcDoc.Forecasts)
	}
	fcHist, fcHErr, err := runCommandWithTimeout(t, repo, exe, "--robot-forecast", "all", "--as-of", "HEAD")
	if err != nil {
		t.Fatalf("W41-2 --robot-forecast --as-of HEAD failed: %v\n%s", err, fcHErr)
	}
	if strings.Contains(fcHist, `"claimable":true`) || strings.Contains(fcHist, `"actions":{`) {
		t.Fatalf("W41-2 historical --robot-forecast leaked claimable or actions:\n%s", fcHist)
	}

	// 4. W41-2: --robot-insights, --robot-label-flow, --robot-burndown emit claimable/not_ready/actions & honor --robot-not-ready-labels.
	insOut, insErr, err := runCommandWithTimeout(t, repo, exe, "--robot-insights", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W41-2 --robot-insights failed: %v\n%s", err, insErr)
	}
	if !strings.Contains(insOut, `"top_what_ifs"`) || !strings.Contains(insOut, `--claim`) || !strings.Contains(insOut, `"not_ready":true`) {
		t.Fatalf("W41-2 --robot-insights missing verified actions/not_ready:\n%s", insOut)
	}
	lfOut, lfErr, err := runCommandWithTimeout(t, repo, exe, "--robot-label-flow", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W41-2 --robot-label-flow failed: %v\n%s", err, lfErr)
	}
	if !strings.Contains(lfOut, `"top_unblocks"`) || !strings.Contains(lfOut, `--claim`) {
		t.Fatalf("W41-2 --robot-label-flow missing verified actions on top_unblocks:\n%s", lfOut)
	}
	bdOut, bdErr, err := runCommandWithTimeout(t, repo, exe, "--robot-burndown", "sp-w41", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W41-2 --robot-burndown failed: %v\n%s", err, bdErr)
	}
	if !strings.Contains(bdOut, `"at_risk"`) || !strings.Contains(bdOut, `"actions":{`) {
		t.Fatalf("W41-2 --robot-burndown missing verified actions on at_risk:\n%s", bdOut)
	}

	// 5. W41-2 & A39-P1-1 & W42-2: Correlation commands (--robot-orphans, --robot-commit, --robot-file-beads, --robot-impact, --robot-related, --robot-file-hotspots, --robot-impact-network, --robot-causality).
	orphOut, orphErr, err := runCommandWithTimeout(t, repo, exe, "--robot-orphans", "--orphans-min-score", "1")
	if err != nil {
		t.Fatalf("W41-2 --robot-orphans failed: %v\n%s", err, orphErr)
	}
	if !strings.Contains(orphOut, `"confirm_command":"bv --robot-confirm-correlation`) {
		t.Fatalf("W41-2 --robot-orphans missing confirm_command:\n%s", orphOut)
	}
	if strings.Contains(orphOut, `"reject_command"`) {
		t.Fatalf("A39-P1-1 unlinked --robot-orphans must NOT emit reject_command (fails closed on unlinked commits):\n%s", orphOut)
	}
	orphHist, orphHErr, err := runCommandWithTimeout(t, repo, exe, "--robot-orphans", "--orphans-min-score", "1", "--as-of", "HEAD")
	if err != nil {
		t.Fatalf("W41-2 --robot-orphans --as-of HEAD failed: %v\n%s", err, orphHErr)
	}
	if strings.Contains(orphHist, `"confirm_command"`) || strings.Contains(orphHist, `"reject_command"`) {
		t.Fatalf("W41-2 historical --robot-orphans leaked confirm/reject commands:\n%s", orphHist)
	}
	commitLinked, clErr, err := runCommandWithTimeout(t, repo, exe, "--robot-commit", linkedSHA, "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W41-2 --robot-commit (linked) failed: %v\n%s", err, clErr)
	}
	if !strings.Contains(commitLinked, `"actions":{`) || !strings.Contains(commitLinked, `--claim`) ||
		!strings.Contains(commitLinked, `"reject_command":"bv --robot-reject-correlation`) ||
		!strings.Contains(commitLinked, `"ignore_command":"bv --robot-ignore-correlation`) {
		t.Fatalf("W41-2/W42-2 --robot-commit (linked) missing verified actions or reject/ignore commands:\n%s", commitLinked)
	}
	commitOrphan, coErr, err := runCommandWithTimeout(t, repo, exe, "--robot-commit", orphanSHA)
	if err != nil {
		t.Fatalf("W41-2 --robot-commit (orphan) failed: %v\n%s", err, coErr)
	}
	if !strings.Contains(commitOrphan, `"orphan_candidates":[{`) || !strings.Contains(commitOrphan, `"confirm_command":"bv --robot-confirm-correlation`) || strings.Contains(commitOrphan, `"reject_command"`) {
		t.Fatalf("W41-2/A39-P1-1 --robot-commit (orphan) expected orphan_candidates with confirm_command and no reject_command:\n%s", commitOrphan)
	}
	// W42-2: Verify linked ignore_command & orphan confirm_command ACTUALLY execute cleanly (run in a copy or ignore/confirm check after read-only queries below).
	fbOut, fbErr, err := runCommandWithTimeout(t, repo, exe, "--robot-file-beads", "auth.go", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W41-2 --robot-file-beads failed: %v\n%s", err, fbErr)
	}
	if !strings.Contains(fbOut, `"actions":{`) || !strings.Contains(fbOut, `--claim`) {
		t.Fatalf("W41-2 --robot-file-beads missing verified actions:\n%s", fbOut)
	}
	impOut, impErr, err := runCommandWithTimeout(t, repo, exe, "--robot-impact", "auth.go", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W41-2 --robot-impact failed: %v\n%s", err, impErr)
	}
	if !strings.Contains(impOut, `"actions":{`) || !strings.Contains(impOut, `--claim`) {
		t.Fatalf("W41-2 --robot-impact missing verified actions:\n%s", impOut)
	}
	relOut, relErr, err := runCommandWithTimeout(t, repo, exe, "--robot-related", "DEP-1", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W41-2 --robot-related failed: %v\n%s", err, relErr)
	}
	if !strings.Contains(relOut, `"actions":{`) || !strings.Contains(relOut, `--claim`) {
		t.Fatalf("W41-2 --robot-related missing verified actions:\n%s", relOut)
	}

	// W42-2: Remaining robot CLI parity (--robot-triage --brief, --robot-file-hotspots, --robot-graph, --robot-impact-network, --robot-causality, --robot-diff) + W42-1 --export-graph suggestions!
	briefTriOut, briefTriErr, err := runCommandWithTimeout(t, repo, exe, "--robot-triage", "--brief", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W42-2 --robot-triage --brief failed: %v\n%s", err, briefTriErr)
	}
	if !strings.Contains(briefTriOut, `"claimable":true`) || !strings.Contains(briefTriOut, `"priority":`) || !strings.Contains(briefTriOut, `"type":`) {
		t.Fatalf("W42-2 --robot-triage --brief missing priority/type/claimable fields:\n%s", briefTriOut)
	}
	hsOut, hsErr, err := runCommandWithTimeout(t, repo, exe, "--robot-file-hotspots")
	if err != nil {
		t.Fatalf("W42-2 --robot-file-hotspots failed: %v\n%s", err, hsErr)
	}
	if !strings.Contains(hsOut, `"open_bead_ids":["`) {
		t.Fatalf("W42-2 --robot-file-hotspots missing open_bead_ids:\n%s", hsOut)
	}
	rgOut, rgErr, err := runCommandWithTimeout(t, repo, exe, "--robot-graph", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W42-2 --robot-graph failed: %v\n%s", err, rgErr)
	}
	if !strings.Contains(rgOut, `"claimable":true`) || !strings.Contains(rgOut, `"not_ready":true`) || !strings.Contains(rgOut, `"actions":{`) {
		t.Fatalf("W42-2 --robot-graph missing claimable/not_ready/actions:\n%s", rgOut)
	}
	netOut, netErr, err := runCommandWithTimeout(t, repo, exe, "--robot-impact-network", "all", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W42-2 --robot-impact-network failed: %v\n%s", err, netErr)
	}
	if !strings.Contains(netOut, `"actions":{`) || !strings.Contains(netOut, `--claim`) {
		t.Fatalf("W42-2 --robot-impact-network missing verified actions:\n%s", netOut)
	}
	causOut, causErr, err := runCommandWithTimeout(t, repo, exe, "--robot-causality", "READY-1", "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W42-2 --robot-causality failed: %v\n%s", err, causErr)
	}
	if !strings.Contains(causOut, `"claimable":true`) || !strings.Contains(causOut, `"actions":{`) || !strings.Contains(causOut, `--claim`) {
		t.Fatalf("W42-2 --robot-causality missing claimable/actions:\n%s", causOut)
	}
	diffOut, diffErr, err := runCommandWithTimeout(t, repo, exe, "--robot-diff", "--diff-since", linkedSHA, "--robot-not-ready-labels", "wip")
	if err != nil {
		t.Fatalf("W42-2 --robot-diff failed: %v\n%s", err, diffErr)
	}
	if !strings.Contains(diffOut, `"issue_actions":{`) || !strings.Contains(diffOut, `"actions":{`) {
		t.Fatalf("W42-2 --robot-diff missing issue_actions/actions:\n%s", diffOut)
	}
	egPath := filepath.Join(t.TempDir(), "graph-w42.html")
	if _, egErr, err := runCommandWithTimeout(t, repo, exe, "--export-graph", egPath, "--robot-not-ready-labels", "wip"); err != nil {
		t.Fatalf("W42-1 --export-graph failed: %v\n%s", err, egErr)
	}
	egBytes, err := os.ReadFile(egPath)
	if err != nil {
		t.Fatalf("read exported graph HTML: %v", err)
	}
	egHTML := string(egBytes)
	if !strings.Contains(egHTML, `data-tab="hygiene"`) || !strings.Contains(egHTML, `"is_claimable":false`) || !strings.Contains(egHTML, `value="not_ready"`) {
		t.Fatalf("W42-1/B39-P1-3 --export-graph missing hygiene tab, explicit is_claimable:false, or not_ready filter")
	}

	// A38-P2-15 & W42-2 & A40-5: Historical --as-of HEAD negative checks across all enriched commands!
	for _, hCase := range [][]string{
		{"--robot-triage", "--as-of", "HEAD"},
		{"--robot-triage", "--brief", "--as-of", "HEAD"},
		{"--robot-next", "--as-of", "HEAD"},
		{"--robot-graph", "--as-of", "HEAD"},
		{"--robot-insights", "--as-of", "HEAD"},
		{"--robot-label-flow", "--as-of", "HEAD"},
		{"--robot-burndown", "sp-w41", "--as-of", "HEAD"},
		{"--robot-commit", linkedSHA, "--as-of", "HEAD"},
		{"--robot-file-beads", "auth.go", "--as-of", "HEAD"},
		{"--robot-impact", "auth.go", "--as-of", "HEAD"},
		{"--robot-related", "DEP-1", "--as-of", "HEAD"},
		{"--robot-impact-network", "all", "--as-of", "HEAD"},
		{"--robot-causality", "READY-1", "--as-of", "HEAD"},
		{"--robot-diff", "--diff-since", linkedSHA, "--as-of", "HEAD"},
	} {
		hOut, hErr, err := runCommandWithTimeout(t, repo, exe, hCase...)
		if err != nil {
			t.Fatalf("A38-P2-15/W42-2 historical %v failed: %v\n%s", hCase, err, hErr)
		}
		isTriageCmd := len(hCase) > 0 && hCase[0] == "--robot-triage"
		leakedActions := strings.Contains(hOut, `"claim":{`) || strings.Contains(hOut, `"show":{`) ||
			(!isTriageCmd && strings.Contains(hOut, `"actions":{`))
		if strings.Contains(hOut, `"claimable":true`) || leakedActions || strings.Contains(hOut, `"confirm_command"`) || strings.Contains(hOut, `"reject_command"`) || strings.Contains(hOut, `"ignore_command"`) {
			t.Fatalf("A38-P2-15/W42-2 historical %v leaked claimable/actions/correlation commands:\n%s", hCase, hOut)
		}
		if isTriageCmd && !strings.Contains(hOut, `"historical snapshot is read-only"`) {
			t.Fatalf("A39-P2-8 historical %v expected explicit historical snapshot is read-only unavailable_reason:\n%s", hCase, hOut)
		}
	}

	// 6. W41-4 + A38-P1-2 + A38-P1-3: --priority-brief emits Recommendation Command column + real [not-ready] badge;
	// --export-md WITHOUT .bv/baseline.json emits ### Proactive Alerts with alert command and [not-ready],
	// and --export-include-actions=false strips alert commands.
	briefPath := filepath.Join(t.TempDir(), "brief.md")
	if _, bErr, err := runCommandWithTimeout(t, repo, exe, "--priority-brief", briefPath, "--robot-not-ready-labels", "wip"); err != nil {
		t.Fatalf("W41-4 --priority-brief failed: %v\n%s", err, bErr)
	}
	briefBytes, err := os.ReadFile(briefPath)
	if err != nil {
		t.Fatal(err)
	}
	briefStr := string(briefBytes)
	if !strings.Contains(briefStr, "| Top Reason | Command |") || !strings.Contains(briefStr, `--claim`) || !strings.Contains(briefStr, "`[not-ready]`") {
		t.Fatalf("W41-4/A38-P1-3 --priority-brief missing Recommendation Command column or real [not-ready] badge:\n%s", briefStr)
	}
	mdPath := filepath.Join(t.TempDir(), "report.md")
	if _, mErr, err := runCommandWithTimeout(t, repo, exe, "--export-md", mdPath, "--robot-not-ready-labels", "wip"); err != nil {
		t.Fatalf("W41-4 --export-md failed: %v\n%s", err, mErr)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	mdStr := string(mdBytes)
	if !strings.Contains(mdStr, "### Proactive Alerts") || !strings.Contains(mdStr, "[not-ready]") {
		t.Fatalf("W41-4 --export-md without baseline missing Proactive Alerts or [not-ready]:\n%s", mdStr)
	}
	mdNoActPath := filepath.Join(t.TempDir(), "report_no_actions.md")
	if _, mErr, err := runCommandWithTimeout(t, repo, exe, "--export-md", mdNoActPath, "--export-include-actions=false", "--robot-not-ready-labels", "wip"); err != nil {
		t.Fatalf("A38-P1-2 --export-md --export-include-actions=false failed: %v\n%s", err, mErr)
	}
	mdNoActBytes, err := os.ReadFile(mdNoActPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mdNoActBytes), `'show' '--json'`) || strings.Contains(string(mdNoActBytes), `'--claim'`) {
		t.Fatalf("A38-P1-2 --export-md --export-include-actions=false leaked alert command:\n%s", string(mdNoActBytes))
	}

	// 7. W41-6: --export-pages --pages-include-history emits blocked_hours & blocked_transitions in history.json.
	pagesDir := filepath.Join(t.TempDir(), "pages")
	if _, pErr, err := runCommandWithTimeout(t, repo, exe, "--export-pages", pagesDir, "--pages-include-history", "--robot-not-ready-labels", "wip"); err != nil {
		t.Fatalf("W41-6 --export-pages --pages-include-history failed: %v\n%s", err, pErr)
	}
	histBytes, err := os.ReadFile(filepath.Join(pagesDir, "data", "history.json"))
	if err != nil {
		t.Fatalf("read exported history.json: %v", err)
	}
	var histDoc TimeTravelHistory
	if err := json.Unmarshal(histBytes, &histDoc); err != nil {
		t.Fatalf("unmarshal history.json: %v", err)
	}
	depHist := histDoc.Histories["DEP-1"]
	if depHist == nil || depHist.CycleTime == nil || depHist.CycleTime.BlockedTransitions < 1 || depHist.CycleTime.BlockedHours == nil || *depHist.CycleTime.BlockedHours <= 0 {
		t.Fatalf("W41-6 expected DEP-1 blocked_hours > 0 and blocked_transitions >= 1 in history.json, got %+v", depHist)
	}

	// 8. Schema parity for all newly enriched commands.
	for _, sc := range []struct {
		cmd  string
		want string
	}{
		{cmd: "robot-triage", want: `"top_handoff_blockers"`},
		{cmd: "robot-triage", want: `"staleness"`},
		{cmd: "robot-triage", want: `"bottleneck_repos"`},
		{cmd: "robot-triage", want: `"not_ready"`},
		{cmd: "robot-forecast", want: `"actions"`},
		{cmd: "robot-graph", want: `"in_cycle"`},
		{cmd: "robot-graph", want: `"claimable"`},
		{cmd: "robot-diff", want: `"issue_actions"`},
		{cmd: "robot-insights", want: `"top_handoff_blockers"`},
		{cmd: "robot-insights", want: `"not_ready"`},
		{cmd: "robot-label-flow", want: `"claimable"`},
		{cmd: "robot-burndown", want: `"actions"`},
		{cmd: "robot-orphans", want: `"confirm_command"`},
		{cmd: "robot-commit", want: `"reject_command"`},
		{cmd: "robot-commit", want: `"ignore_command"`},
		{cmd: "robot-file-hotspots", want: `"open_bead_ids"`},
		{cmd: "robot-file-hotspots", want: `"co_changed"`},
		{cmd: "robot-file-beads", want: `"actions"`},
		{cmd: "robot-impact", want: `"actions"`},
		{cmd: "robot-related", want: `"actions"`},
		{cmd: "robot-impact-network", want: `"actions"`},
		{cmd: "robot-causality", want: `"actions"`},
	} {
		scOut, scErr, err := runCommandWithTimeout(t, repo, exe, "--robot-schema", "--schema-command", sc.cmd)
		if err != nil || !strings.Contains(scOut, sc.want) {
			t.Fatalf("W41-2/W42-2 schema %s missing %q: err=%v stderr=%s", sc.cmd, sc.want, err, scErr)
		}
		if sc.cmd == "robot-orphans" && strings.Contains(scOut, `"reject_command"`) {
			t.Fatalf("A39-P1-1 robot-orphans schema must not advertise reject_command:\n%s", scOut)
		}
	}

	// 8b. A39-P1-1 & W42-2: Execute emitted orphan confirm_command AND linked commit ignore_command live!
	if _, cfErr, err := runCommandWithTimeout(t, repo, exe, "--robot-confirm-correlation", orphanSHA+":READY-1"); err != nil {
		t.Fatalf("A39-P1-1 executing orphan confirm_command failed: %v\n%s", err, cfErr)
	}
	if _, igErr, err := runCommandWithTimeout(t, repo, exe, "--robot-ignore-correlation", linkedSHA+":READY-1"); err != nil {
		t.Fatalf("W42-2 executing linked commit ignore_command failed: %v\n%s", err, igErr)
	}

	// 9. Provisional/partial .beads/issues.jsonl (1 corrupt line out of 11 < 10% abort threshold -> claim_safe=false
	//    while preserving metadata.json/beads.db origin) must withhold --claim on --robot-forecast while keeping show.
	partialJSONL := jsonl2 +
		fmt.Sprintf(`{"id":"FILL-1","title":"Fill 1","status":"closed","priority":3,"issue_type":"task","created_at":%q,"updated_at":%q,"closed_at":%q}`+"\n", staleTime, recentTime, recentTime) +
		fmt.Sprintf(`{"id":"FILL-2","title":"Fill 2","status":"closed","priority":3,"issue_type":"task","created_at":%q,"updated_at":%q,"closed_at":%q}`+"\n", staleTime, recentTime, recentTime) +
		fmt.Sprintf(`{"id":"FILL-3","title":"Fill 3","status":"closed","priority":3,"issue_type":"task","created_at":%q,"updated_at":%q,"closed_at":%q}`+"\n", staleTime, recentTime, recentTime) +
		fmt.Sprintf(`{"id":"FILL-4","title":"Fill 4","status":"closed","priority":3,"issue_type":"task","created_at":%q,"updated_at":%q,"closed_at":%q}`+"\n", staleTime, recentTime, recentTime) +
		"{corrupt-jsonl-line\n"
	if err := os.WriteFile(filepath.Join(beadsDir, "issues.jsonl"), []byte(partialJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	provFC, pfcErr, err := runCommandWithTimeout(t, repo, exe, "--db", filepath.Join(beadsDir, "issues.jsonl"), "--robot-forecast", "all")
	if err != nil {
		t.Fatalf("W41-2 provisional --robot-forecast failed: %v\n%s", err, pfcErr)
	}
	if !strings.Contains(provFC, `"claim_safe":false`) || strings.Contains(provFC, `'--claim'`) || !strings.Contains(provFC, `'show' '--json'`) {
		t.Fatalf("W41-2 provisional --robot-forecast must withhold --claim while keeping show:\n%s", provFC)
	}
}

func TestPass39BlockedHistoryStateMachineEdgeCases(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(2 * time.Hour)
	t2 := t1.Add(3 * time.Hour)
	events := []correlation.BeadEvent{
		{EventType: correlation.EventCreated, Timestamp: t0, After: &correlation.HistoricalIssueState{Status: "open"}},
		// Enter blocked with zero timestamp first, then a second blocked edit at t1 — must NOT double-count transitions!
		{EventType: correlation.EventModified, Timestamp: time.Time{}, After: &correlation.HistoricalIssueState{Status: "blocked"}},
		{EventType: correlation.EventModified, Timestamp: t1, After: &correlation.HistoricalIssueState{Status: "blocked"}},
		// Claim at t2 using non-nil After with empty Status -> must fall back to EventType (in_progress)!
		{EventType: correlation.EventClaimed, Timestamp: t2, After: &correlation.HistoricalIssueState{Status: ""}},
		{EventType: correlation.EventClosed, Timestamp: t2.Add(time.Hour), After: &correlation.HistoricalIssueState{Status: "closed"}},
	}
	bh, bt := computeBlockedCycleTime(events, "closed", t2.Add(2*time.Hour))
	if bt != 1 {
		t.Fatalf("A39-P1-4 expected BlockedTransitions=1 (no double-count on zero-ts blocked edit), got %d", bt)
	}
	if bh == nil || *bh < 2.9 || *bh > 3.1 {
		t.Fatalf("A39-P1-4 expected BlockedHours≈3.0h (t1->t2 via empty After.Status fallback), got %v", bh)
	}
}

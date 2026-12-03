package export

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/loader"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
)

func TestGenerateInteractiveGraphFilename(t *testing.T) {
	name := GenerateInteractiveGraphFilename("my-project")

	if !strings.HasPrefix(name, "my-project_graph_export__as_of__") {
		t.Errorf("Expected prefix 'my-project_graph_export__as_of__', got: %s", name)
	}
	if !strings.HasSuffix(name, ".html") {
		t.Errorf("Expected .html suffix, got: %s", name)
	}
	if !strings.Contains(name, "__git_head_hash__") {
		t.Errorf("Expected git hash section, got: %s", name)
	}
}

func TestGenerateInteractiveGraphFilename_SpecialChars(t *testing.T) {
	name := GenerateInteractiveGraphFilename("my project/path")

	if strings.Contains(name, " ") {
		t.Errorf("Spaces should be replaced with underscores, got: %s", name)
	}
	if strings.Contains(name, "/") && !strings.HasSuffix(name, ".html") {
		t.Errorf("Slashes should be replaced with underscores, got: %s", name)
	}
	if !strings.HasPrefix(name, "my_project_path_graph_export") {
		t.Errorf("Expected sanitized name prefix, got: %s", name)
	}
}

func TestGenerateInteractiveGraphHTML_EmptyIssues(t *testing.T) {
	opts := InteractiveGraphOptions{
		Issues: []model.Issue{},
	}

	_, err := GenerateInteractiveGraphHTML(opts)
	if err == nil {
		t.Error("Expected error for empty issues")
	}
	if !strings.Contains(err.Error(), "no issues") {
		t.Errorf("Expected 'no issues' error, got: %v", err)
	}
}

func TestGenerateInteractiveGraphHTML_Basic(t *testing.T) {
	tmpDir := t.TempDir()
	issues := []model.Issue{
		{ID: "bv-1", Title: "First Issue", Status: model.StatusOpen, Priority: 1},
		{ID: "bv-2", Title: "Second Issue", Status: model.StatusInProgress, Priority: 2,
			Dependencies: []*model.Dependency{
				{IssueID: "bv-2", DependsOnID: "bv-1", Type: model.DepBlocks},
			},
		},
	}

	opts := InteractiveGraphOptions{
		Issues:      issues,
		Title:       "Test Graph",
		DataHash:    "test-hash",
		Path:        tmpDir + "/test_graph.html",
		ProjectName: "test-project",
	}

	path, err := GenerateInteractiveGraphHTML(opts)
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML failed: %v", err)
	}

	if path == "" {
		t.Error("Expected non-empty path")
	}
}

func TestGenerateInteractiveGraphHTML_ContextMenuCopyActions(t *testing.T) {
	tmpDir := t.TempDir()
	path, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues: []model.Issue{
			{
				ID:          "bv-1",
				Title:       "First Issue",
				Description: "Raw issue description",
				Status:      model.StatusOpen,
				Priority:    1,
			},
		},
		Path: tmpDir + "/copy-actions.html",
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML failed: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated graph: %v", err)
	}
	html := string(data)

	required := []string{
		`id="ctx-copy">📋 Copy ID`,
		`id="ctx-copy-description">📝 Copy description`,
		"const value = contextNode ? contextNode.id : '';",
		"const value = contextNode ? contextNode.description : '';",
		"Permission policies can reject the modern API",
		"document.execCommand('copy')",
		"showToast('No ' + fieldName.toLowerCase() + ' to copy')",
		"showToast('Copy failed')",
	}
	for _, want := range required {
		if !strings.Contains(html, want) {
			t.Fatalf("generated graph missing copy-action guard %q", want)
		}
	}
}

func TestGenerateInteractiveGraphHTML_EscapesDynamicHTML(t *testing.T) {
	tmpDir := t.TempDir()
	issues := []model.Issue{
		{
			ID:                 `bv-1" data-x="bad`,
			Title:              `<img src=x onerror=alert(1)>`,
			Description:        `[bad link](javascript:alert(1)) <img src=x onerror=alert(1)>`,
			Design:             `<script>alert(1)</script>`,
			AcceptanceCriteria: `accept <svg onload=alert(1)>`,
			Notes:              `note <iframe srcdoc="<script>alert(1)</script>"></iframe>`,
			Status:             model.StatusOpen,
			Priority:           1,
			Labels:             []string{`<label onclick=alert(1)>`},
			Assignee:           `<b>mallory</b>`,
		},
	}

	path, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues:      issues,
		Title:       "Escaping Graph",
		Path:        tmpDir + "/escaping.html",
		ProjectName: "escaping",
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML failed: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated graph: %v", err)
	}
	html := string(data)

	required := []string{
		"const XHTML_NS = 'http://www.w3.org/1999/xhtml';",
		"const ALLOWED_MARKDOWN_TAGS = new Set([",
		"const DROP_SUBTREE_TAGS = new Set([",
		"function escapeHTML(value)",
		"function sanitizeHTMLFragment(root)",
		"function renderSafeMarkdownFragment(value)",
		"document.getElementById(prefix + 'description-content').replaceChildren(renderSafeMarkdownFragment(node.description))",
		"document.getElementById(prefix + 'design-content').replaceChildren(renderSafeMarkdownFragment(node.design))",
		"document.getElementById(prefix + 'acceptance-content').replaceChildren(renderSafeMarkdownFragment(node.acceptance_criteria))",
		"document.getElementById(prefix + 'notes-content').replaceChildren(renderSafeMarkdownFragment(node.notes))",
		"el.namespaceURI !== XHTML_NS || DROP_SUBTREE_TAGS.has(tag)",
		"document.createTreeWalker(root, NodeFilter.SHOW_COMMENT)",
		"escapeHTML(n.title)",
		"highlightMatches(f.substring(start, end), query)",
		"safeClassToken(n.status)",
	}
	for _, want := range required {
		if !strings.Contains(html, want) {
			t.Fatalf("generated graph missing safety guard %q", want)
		}
	}

	forbidden := []string{
		"function renderSafeMarkdown(value)",
		"description-content').innerHTML =",
		"design-content').innerHTML =",
		"acceptance-content').innerHTML =",
		"notes-content').innerHTML =",
		"return template.innerHTML",
		"marked.parse(node.description)",
		"marked.parse(node.design)",
		"marked.parse(node.acceptance_criteria)",
		"marked.parse(node.notes)",
		"new RegExp(q, 'gi')",
		"<img src=x onerror=alert(1)>",
	}
	for _, bad := range forbidden {
		if strings.Contains(html, bad) {
			t.Fatalf("generated graph contains unsafe pattern %q", bad)
		}
	}
}

func TestGenerateInteractiveGraphHTML_UnifiedFiltersPathFinderRecentAndActiveBlockers(t *testing.T) {
	tmpDir := t.TempDir()
	issues := []model.Issue{
		{
			ID:        "bv-open",
			Title:     "Actionable despite non-blocking and resolved deps",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "bv-open", DependsOnID: "bv-epic", Type: model.DepParentChild},
				{IssueID: "bv-open", DependsOnID: "bv-rel", Type: model.DepRelated},
				{IssueID: "bv-open", DependsOnID: "bv-disc", Type: model.DepDiscoveredFrom},
				{IssueID: "bv-open", DependsOnID: "bv-closed", Type: model.DepBlocks},
				{IssueID: "bv-open", DependsOnID: "bv-tomb", Type: model.DepBlocks},
			},
		},
		{
			ID:        "bv-blocked",
			Title:     "Actively blocked by bv-open",
			Status:    model.StatusOpen,
			Priority:  2,
			IssueType: model.TypeFeature,
			Dependencies: []*model.Dependency{
				{IssueID: "bv-blocked", DependsOnID: "bv-open", Type: model.DepBlocks},
			},
		},
		{
			ID:        "bv-missing-dep",
			Title:     "Blocked by missing prerequisite",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "bv-missing-dep", DependsOnID: "ghost-prereq", Type: model.DepBlocks},
			},
		},
		{ID: "bv-epic", Title: "Parent Epic", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeEpic},
		{ID: "bv-rel", Title: "Related Issue", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask},
		{ID: "bv-disc", Title: "Discovered Origin", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeBug},
		{ID: "bv-closed", Title: "Closed Prereq", Status: model.StatusClosed, Priority: 2, IssueType: model.TypeTask},
		{ID: "bv-tomb", Title: "Tombstoned Prereq", Status: model.StatusTombstone, Priority: 3, IssueType: model.TypeTask},
	}

	stats := analysis.NewAnalyzer(issues).Analyze()
	stats.WaitForPhase2()

	path, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues:      issues,
		Stats:       &stats,
		Title:       "Standalone Graph Wiring",
		Path:        tmpDir + "/standalone.html",
		ProjectName: "standalone",
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML failed: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", path, err)
	}
	html := string(raw)

	if count := strings.Count(html, "function applyFilters()"); count != 1 {
		t.Fatalf("expected exactly 1 unified applyFilters() definition, got %d", count)
	}

	for _, want := range []string{
		"addToRecent(node);",
		"if (pathFinderMode)",
		"const path = bfsPath(startId, d.id);",
		"priorityFilter = 'all';",
		"labelFilter = 'all';",
		"document.getElementById('filter-priority').value = 'all';",
		"document.getElementById('filter-label').value = 'all';",
		"document.getElementById('recent-panel').classList.remove('visible');",
		"document.getElementById('btn-recent').classList.remove('active');",
		"function computeNodeColor(n)",
		"isActiveNodeStatus(node.status) && node.slack === 0",
		"Graph.nodeColor(computeNodeColor).linkColor(Graph.linkColor()).linkWidth(Graph.linkWidth());",
		"isBlockingLinkType(l.type) && (!targetNode || isActiveNodeStatus(targetNode.status))",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("standalone interactive HTML missing expected wiring %q", want)
		}
	}

	const prefix = "\nconst DATA = "
	start := strings.Index(html, prefix)
	if start < 0 {
		t.Fatalf("could not locate embedded DATA payload")
	}
	jsonPart := html[start+len(prefix):]
	end := strings.Index(jsonPart, ";\nconst STATUS_COLORS")
	if end < 0 {
		t.Fatalf("could not locate end of embedded DATA payload")
	}

	var payload struct {
		Nodes []graphNode `json:"nodes"`
		Links []graphLink `json:"links"`
	}
	if err := json.Unmarshal([]byte(jsonPart[:end]), &payload); err != nil {
		t.Fatalf("Unmarshal embedded DATA JSON: %v", err)
	}

	nodeMap := make(map[string]graphNode, len(payload.Nodes))
	for _, n := range payload.Nodes {
		nodeMap[n.ID] = n
	}

	if got := nodeMap["bv-open"].BlockedBy; len(got) != 0 {
		t.Fatalf("bv-open BlockedBy = %v, want empty (non-blocking, closed, and tombstone deps excluded)", got)
	}
	if got := nodeMap["bv-open"].Blocks; len(got) != 1 || got[0] != "bv-blocked" {
		t.Fatalf("bv-open Blocks = %v, want [bv-blocked]", got)
	}
	if got := nodeMap["bv-blocked"].BlockedBy; len(got) != 1 || got[0] != "bv-open" {
		t.Fatalf("bv-blocked BlockedBy = %v, want [bv-open]", got)
	}
	if got := nodeMap["bv-missing-dep"].BlockedBy; len(got) != 1 || got[0] != "ghost-prereq" {
		t.Fatalf("bv-missing-dep BlockedBy = %v, want [ghost-prereq] (missing blocker target counts as unsatisfied)", got)
	}
	for _, id := range []string{"bv-closed", "bv-tomb", "bv-epic", "bv-rel", "bv-disc"} {
		if got := nodeMap[id].Blocks; len(got) != 0 {
			t.Fatalf("%s Blocks = %v, want empty", id, got)
		}
	}
	for _, l := range payload.Links {
		if l.Type != string(model.DepBlocks) && l.Critical {
			t.Fatalf("non-blocking link %+v should never be marked critical", l)
		}
		if (l.Target == "bv-closed" || l.Target == "bv-tomb") && l.Critical {
			t.Fatalf("resolved link %+v should never be marked critical", l)
		}
	}
}

func TestGenerateInteractiveGraphHTML_CyclicSlackSafetyDagErrorMarkdownAndMetrics(t *testing.T) {
	tmpDir := t.TempDir()

	cyclicIssues := []model.Issue{
		{
			ID:          "cyc-a",
			Title:       "Cycle A",
			Description: "> Quote\n\nInline `a < b && c != \"x\"`",
			Status:      model.StatusOpen,
			Priority:    0,
			IssueType:   model.TypeBug,
			Dependencies: []*model.Dependency{
				{IssueID: "cyc-a", DependsOnID: "cyc-b", Type: model.DepBlocks},
			},
		},
		{
			ID:        "cyc-b",
			Title:     "Cycle B",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "cyc-b", DependsOnID: "cyc-a", Type: model.DepBlocks},
			},
		},
		{
			ID:        "cyc-leaf",
			Title:     "Downstream of cycle",
			Status:    model.StatusOpen,
			Priority:  2,
			IssueType: model.TypeFeature,
			Dependencies: []*model.Dependency{
				{IssueID: "cyc-leaf", DependsOnID: "cyc-a", Type: model.DepBlocks},
			},
		},
	}
	cyclicStats := analysis.NewAnalyzer(cyclicIssues).AnalyzeWithConfig(analysis.FullAnalysisConfig())
	if len(cyclicStats.Cycles()) == 0 {
		t.Fatalf("expected cyclic fixture to report at least 1 cycle")
	}

	cyclicPath, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues:      cyclicIssues,
		Stats:       &cyclicStats,
		Title:       "Cyclic Graph Safety",
		Path:        tmpDir + "/cyclic.html",
		ProjectName: "cyclic",
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML(cyclic) failed: %v", err)
	}
	rawCyclic, err := os.ReadFile(cyclicPath)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", cyclicPath, err)
	}
	html := string(rawCyclic)

	for _, want := range []string{
		".onDagError(() => handleDagCycleError())",
		"Cannot apply DAG layout: dependency cycle detected",
		"localStorage.removeItem('bv-graph-layout')",
		"addMetric('Slack', node.slack_available === false ? (DATA.has_cycles ? 'N/A (cycle)' : 'N/A') : fmt(node.slack, 1))",
		"slackEl.textContent = node.slack_available === false ? (DATA.has_cycles ? 'N/A (cycle)' : 'N/A') : fmtSide(node.slack, 1);",
		"slackEl.className = 'metric-value' + (node.slack_available !== false && isActiveNodeStatus(node.status) && node.slack === 0 ? ' highlight' : '');",
		"template.innerHTML = marked.parse(raw);",
		"sanitizeHTMLFragment(template.content);",
		"frag.appendChild(template.content);",
		`.split(/\r?\n/)[0]`,
		"document.body.classList.contains('light-mode') ? '#1a1a2e' : '#e8e8f0'",
		"node.core_number",
		"node.eigenvector",
		"node.hub",
		"node.authority",
		"node.last_author",
		"node.commit_count",
		"DATA.git_range",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("cyclic interactive HTML missing expected guard/wiring %q", want)
		}
	}
	for _, bad := range []string{
		"marked.parse(escapeHTML(",
		`.split('\\n')[0]`,
	} {
		if strings.Contains(html, bad) {
			t.Fatalf("cyclic interactive HTML contains regressed pattern %q", bad)
		}
	}

	const prefix = "\nconst DATA = "
	start := strings.Index(html, prefix)
	end := strings.Index(html[start+len(prefix):], ";\nconst STATUS_COLORS")
	if start < 0 || end < 0 {
		t.Fatalf("could not extract embedded DATA JSON")
	}
	var cyclicPayload struct {
		SlackAvailable bool        `json:"slack_available"`
		HasCycles      bool        `json:"has_cycles"`
		Nodes          []graphNode `json:"nodes"`
		Links          []graphLink `json:"links"`
	}
	if err := json.Unmarshal([]byte(html[start+len(prefix):start+len(prefix)+end]), &cyclicPayload); err != nil {
		t.Fatalf("Unmarshal cyclic DATA JSON: %v", err)
	}
	if cyclicPayload.SlackAvailable {
		t.Fatalf("expected slack_available=false on cyclic graph")
	}
	if !cyclicPayload.HasCycles {
		t.Fatalf("expected has_cycles=true on cyclic graph")
	}
	for _, n := range cyclicPayload.Nodes {
		if n.SlackAvailable {
			t.Fatalf("expected node %s slack_available=false on cyclic graph", n.ID)
		}
	}
	for _, l := range cyclicPayload.Links {
		if l.Critical {
			t.Fatalf("expected zero critical links on cyclic graph, got %+v", l)
		}
	}

	// Acyclic graph positive control: critical path nodes & link ARE marked critical with slack_available=true.
	acyclicIssues := []model.Issue{
		{ID: "dag-root", Title: "Root", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask},
		{
			ID:        "dag-leaf",
			Title:     "Leaf",
			Status:    model.StatusOpen,
			Priority:  1,
			IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{
				{IssueID: "dag-leaf", DependsOnID: "dag-root", Type: model.DepBlocks},
			},
		},
	}
	acyclicStats := analysis.NewAnalyzer(acyclicIssues).AnalyzeWithConfig(analysis.FullAnalysisConfig())
	acyclicPath, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues: acyclicIssues,
		Stats:  &acyclicStats,
		Path:   tmpDir + "/acyclic.html",
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML(acyclic) failed: %v", err)
	}
	rawAcyclic, err := os.ReadFile(acyclicPath)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", acyclicPath, err)
	}
	aHTML := string(rawAcyclic)
	aStart := strings.Index(aHTML, prefix)
	aEnd := strings.Index(aHTML[aStart+len(prefix):], ";\nconst STATUS_COLORS")
	var acyclicPayload struct {
		SlackAvailable bool        `json:"slack_available"`
		Nodes          []graphNode `json:"nodes"`
		Links          []graphLink `json:"links"`
	}
	if err := json.Unmarshal([]byte(aHTML[aStart+len(prefix):aStart+len(prefix)+aEnd]), &acyclicPayload); err != nil {
		t.Fatalf("Unmarshal acyclic DATA JSON: %v", err)
	}
	if !acyclicPayload.SlackAvailable {
		t.Fatalf("expected slack_available=true on acyclic graph")
	}
	for _, n := range acyclicPayload.Nodes {
		if !n.SlackAvailable {
			t.Fatalf("expected node %s slack_available=true on acyclic graph", n.ID)
		}
	}
	if len(acyclicPayload.Links) != 1 || !acyclicPayload.Links[0].Critical {
		t.Fatalf("expected critical link on 2-node DAG chain, got %+v", acyclicPayload.Links)
	}

	// Closed node on an acyclic graph must have slack_available=false (never false critical-path slack=0).
	acyclicWithClosed := append(append([]model.Issue{}, acyclicIssues...), model.Issue{
		ID:        "dag-closed",
		Title:     "Closed historical task",
		Status:    model.StatusClosed,
		Priority:  2,
		IssueType: model.TypeTask,
	})
	closedStats := analysis.NewAnalyzer(acyclicWithClosed).AnalyzeWithConfig(analysis.FullAnalysisConfig())
	closedPath, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues: acyclicWithClosed,
		Stats:  &closedStats,
		Path:   tmpDir + "/acyclic_closed.html",
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML(acyclicWithClosed) failed: %v", err)
	}
	rawClosed, err := os.ReadFile(closedPath)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", closedPath, err)
	}
	cHTML := string(rawClosed)
	cStart := strings.Index(cHTML, prefix)
	cEnd := strings.Index(cHTML[cStart+len(prefix):], ";\nconst STATUS_COLORS")
	var closedPayload struct {
		SlackAvailable bool        `json:"slack_available"`
		HasCycles      bool        `json:"has_cycles"`
		Nodes          []graphNode `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(cHTML[cStart+len(prefix):cStart+len(prefix)+cEnd]), &closedPayload); err != nil {
		t.Fatalf("Unmarshal acyclicWithClosed DATA JSON: %v", err)
	}
	if !closedPayload.SlackAvailable || closedPayload.HasCycles {
		t.Fatalf("expected slack_available=true and has_cycles=false, got %+v", closedPayload)
	}
	for _, n := range closedPayload.Nodes {
		if n.ID == "dag-closed" && n.SlackAvailable {
			t.Fatalf("expected closed node dag-closed to have slack_available=false")
		}
		if n.ID != "dag-closed" && !n.SlackAvailable {
			t.Fatalf("expected active node %s to have slack_available=true", n.ID)
		}
	}
}

func TestGenerateInteractiveGraphFilenameWithOpts_ExplicitAndGitWorkDirControls(t *testing.T) {
	exportAt := time.Date(2026, 9, 4, 12, 30, 0, 0, time.UTC)

	// 1. Explicit exportedAt + explicit gitHash ignores workDir git state completely.
	explicitName := GenerateInteractiveGraphFilenameWithOpts("my repo/sub", exportAt, t.TempDir(), "  cafe987  ")
	wantExplicit := "my_repo_sub_graph_export__as_of__2026_09_04__12_30__git_head_hash__cafe987.html"
	if explicitName != wantExplicit {
		t.Fatalf("explicit filename = %q, want %q", explicitName, wantExplicit)
	}

	// 1b. 40-char full SHA-1 GitHash (as passed by cmd/bv) truncates to 8 hex chars.
	fullHashName := GenerateInteractiveGraphFilenameWithOpts("demo", exportAt, t.TempDir(), "0123456789abcdef0123456789abcdef01234567")
	wantFullHash := "demo_graph_export__as_of__2026_09_04__12_30__git_head_hash__01234567.html"
	if fullHashName != wantFullHash {
		t.Fatalf("40-char gitHash filename = %q, want %q", fullHashName, wantFullHash)
	}

	// 1c. Ref/branch-like gitHash with slashes, backslashes, and spaces sanitizes cleanly.
	branchName := GenerateInteractiveGraphFilenameWithOpts("demo\\sub", exportAt, t.TempDir(), "feature/branch name\\rev")
	wantBranch := "demo_sub_graph_export__as_of__2026_09_04__12_30__git_head_hash__feature_branch_name_rev.html"
	if branchName != wantBranch {
		t.Fatalf("sanitized gitHash filename = %q, want %q", branchName, wantBranch)
	}

	// 2. Empty gitHash in a non-git temp directory must fall back to "nogit" (never leaking CWD repo hash!).
	noGitDir := t.TempDir()
	noGitName := GenerateInteractiveGraphFilenameWithOpts("demo", exportAt, noGitDir, "")
	wantNoGit := "demo_graph_export__as_of__2026_09_04__12_30__git_head_hash__nogit.html"
	if noGitName != wantNoGit {
		t.Fatalf("non-git workDir filename = %q, want %q", noGitName, wantNoGit)
	}

	// 3. Empty gitHash in an initialized temp git repo resolves that repo's short HEAD hash.
	if _, err := exec.LookPath("git"); err == nil {
		gitDir := t.TempDir()
		runGit := func(args ...string) string {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = gitDir
			cmd.Env = append(loader.SanitizedGitEnv(),
				"GIT_AUTHOR_NAME=Test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test",
				"GIT_COMMITTER_EMAIL=test@example.com",
				"GIT_AUTHOR_DATE=2026-09-04T12:00:00Z",
				"GIT_COMMITTER_DATE=2026-09-04T12:00:00Z",
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
			return strings.TrimSpace(string(out))
		}
		runGit("init", "-q")
		if err := os.WriteFile(filepath.Join(gitDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		runGit("add", "README.md")
		runGit("commit", "-q", "-m", "init")
		expectedShort := runGit("rev-parse", "--short", "HEAD")

		resolvedName := GenerateInteractiveGraphFilenameWithOpts("demo", exportAt, gitDir, "")
		wantResolved := "demo_graph_export__as_of__2026_09_04__12_30__git_head_hash__" + expectedShort + ".html"
		if resolvedName != wantResolved {
			t.Fatalf("git workDir filename = %q, want %q", resolvedName, wantResolved)
		}
	}
}

func TestGenerateInteractiveGraphHTML_ExternalReadinessWithheldFlagsAndClosedArticulation(t *testing.T) {
	exportAt := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	closedAt := exportAt

	// Full workspace contains external open blocker and external closed blocker omitted from the exported slice.
	fullWorkspace := []model.Issue{
		{ID: "ext-open-blocker", Title: "External Open Blocker", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask},
		{ID: "ext-closed-blocker", Title: "External Closed Blocker", Status: model.StatusClosed, ClosedAt: &closedAt, Priority: 1, IssueType: model.TypeTask},
		{
			ID: "slice-blocked-ext", Title: "Blocked By Omitted Open Issue", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "slice-blocked-ext", DependsOnID: "ext-open-blocker", Type: model.DepBlocks}},
		},
		{
			ID: "slice-ready-ext", Title: "Ready Because Omitted Blocker Closed", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "slice-ready-ext", DependsOnID: "ext-closed-blocker", Type: model.DepBlocks}},
		},
		{ID: "slice-ephemeral", Title: "Ephemeral Wisp", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Ephemeral: true},
		{ID: "slice-pinned", Title: "Pinned Notice", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Pinned: true},
		{ID: "slice-template", Title: "Issue Template", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, IsTemplate: true},
		// Active cut-vertex chain: open-leaf -> open-cut -> open-root
		{ID: "open-root", Title: "Open Root", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask},
		{
			ID: "open-cut", Title: "Active Cut Vertex", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "open-cut", DependsOnID: "open-root", Type: model.DepBlocks}},
		},
		{
			ID: "open-leaf", Title: "Active Leaf", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "open-leaf", DependsOnID: "open-cut", Type: model.DepBlocks}},
		},
		// Historical closed cut vertex bridging open-root to closed-wing
		{
			ID: "closed-cut", Title: "Closed Historical Cut Vertex", Status: model.StatusClosed, ClosedAt: &closedAt, Priority: 2, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "closed-cut", DependsOnID: "open-root", Type: model.DepBlocks}},
		},
		{
			ID: "closed-wing", Title: "Closed Historical Wing", Status: model.StatusClosed, ClosedAt: &closedAt, Priority: 3, IssueType: model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "closed-wing", DependsOnID: "closed-cut", Type: model.DepBlocks}},
		},
	}

	fullReadiness := model.NewReadinessIndex(fullWorkspace)
	slice := fullWorkspace[2:] // Omit ext-open-blocker and ext-closed-blocker from the rendered slice.
	sliceStats := analysis.NewAnalyzer(slice).AnalyzeWithConfig(analysis.FullAnalysisConfig())

	outPath, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues:     slice,
		Stats:      &sliceStats,
		Readiness:  fullReadiness,
		ExportedAt: exportAt,
		Path:       filepath.Join(t.TempDir(), "slice.html"),
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML failed: %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	html := string(raw)

	const prefix = "\nconst DATA = "
	start := strings.Index(html, prefix)
	end := strings.Index(html[start+len(prefix):], ";\nconst STATUS_COLORS")
	if start < 0 || end < 0 {
		t.Fatalf("failed to locate embedded DATA JSON")
	}
	var payload struct {
		Nodes []graphNode `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(html[start+len(prefix):start+len(prefix)+end]), &payload); err != nil {
		t.Fatalf("Unmarshal DATA JSON: %v", err)
	}
	byID := make(map[string]graphNode, len(payload.Nodes))
	for _, n := range payload.Nodes {
		byID[n.ID] = n
	}

	// Authoritative Readiness positive & negative controls on omitted external blockers:
	if byID["slice-blocked-ext"].IsActionable || len(byID["slice-blocked-ext"].BlockedBy) != 1 || byID["slice-blocked-ext"].BlockedBy[0] != "ext-open-blocker" {
		t.Fatalf("slice-blocked-ext = %+v, want IsActionable=false BlockedBy=[ext-open-blocker]", byID["slice-blocked-ext"])
	}
	if !byID["slice-ready-ext"].IsActionable || len(byID["slice-ready-ext"].BlockedBy) != 0 {
		t.Fatalf("slice-ready-ext = %+v, want IsActionable=true BlockedBy=[] via authoritative Readiness", byID["slice-ready-ext"])
	}

	// Ephemeral, pinned, and template flags are withheld from readiness while open-root is actionable:
	for _, withheldID := range []string{"slice-ephemeral", "slice-pinned", "slice-template"} {
		if byID[withheldID].IsActionable {
			t.Fatalf("%s IsActionable = true, want false (withheld)", withheldID)
		}
	}
	if !byID["slice-ephemeral"].Ephemeral || !byID["slice-pinned"].Pinned || !byID["slice-template"].IsTemplate {
		t.Fatalf("expected ephemeral/pinned/is_template flags serialized in graphNode JSON")
	}
	if !byID["open-root"].IsActionable {
		t.Fatalf("open-root positive control IsActionable = false, want true")
	}

	// Active cut vertex vs closed historical cut vertex + active PageRankRank:
	if !byID["open-cut"].IsArticulation || byID["open-cut"].Betweenness <= 0 || byID["open-cut"].PageRankRank <= 0 {
		t.Fatalf("open-cut = %+v, want IsArticulation=true, Betweenness > 0, and active PageRankRank > 0", byID["open-cut"])
	}
	if byID["closed-cut"].IsArticulation || byID["closed-cut"].Betweenness != 0 || byID["closed-cut"].CoreNumber != 0 || byID["closed-cut"].BetweennessRank != 0 || byID["closed-cut"].PageRankRank != 0 {
		t.Fatalf("closed-cut = %+v, want IsArticulation=false Betweenness=0 CoreNumber=0 BetweennessRank=0 PageRankRank=0", byID["closed-cut"])
	}
	// Verify active PageRankRank starts at #1 among active issues without gaps from closed nodes.
	hasRankOne := false
	for id, node := range byID {
		if node.Status == "closed" || node.Status == "tombstone" {
			if node.PageRankRank != 0 {
				t.Fatalf("resolved node %s has PageRankRank=%d, want 0", id, node.PageRankRank)
			}
			continue
		}
		if node.PageRankRank == 1 {
			hasRankOne = true
		}
	}
	if !hasRankOne {
		t.Fatalf("expected top active issue to receive PageRankRank == 1 even when closed hubs exist")
	}
}

func TestGenerateInteractiveGraphHTML_SourceRepoSerializedAndFilterable(t *testing.T) {
	issues := []model.Issue{
		{ID: "api-1", Title: "API auth", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, SourceRepo: "api"},
		{ID: "web-1", Title: "Web UI", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeFeature, SourceRepo: "web"},
	}
	stats := analysis.NewAnalyzer(issues).AnalyzeWithConfig(analysis.FullAnalysisConfig())
	outPath := filepath.Join(t.TempDir(), "multi_repo.html")
	written, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues: issues,
		Stats:  &stats,
		Path:   outPath,
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML failed: %v", err)
	}
	raw, err := os.ReadFile(written)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	html := string(raw)
	if !strings.Contains(html, `id="filter-repo"`) {
		t.Fatalf("standalone interactive graph HTML missing #filter-repo control")
	}
	const prefix = "const DATA = "
	start := strings.Index(html, prefix)
	if start < 0 {
		t.Fatalf("missing DATA payload in standalone HTML")
	}
	end := strings.Index(html[start+len(prefix):], ";\nconst STATUS_COLORS")
	if end < 0 {
		t.Fatalf("missing STATUS_COLORS terminator in standalone HTML")
	}
	var payload struct {
		Nodes []graphNode `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(html[start+len(prefix):start+len(prefix)+end]), &payload); err != nil {
		t.Fatalf("Unmarshal DATA JSON: %v", err)
	}
	repos := make(map[string]string, len(payload.Nodes))
	for _, n := range payload.Nodes {
		repos[n.ID] = n.SourceRepo
	}
	if repos["api-1"] != "api" || repos["web-1"] != "web" {
		t.Fatalf("graphNode.SourceRepo mismatch: %+v", repos)
	}
}

func TestGenerateInteractiveGraphHTML_CyclesWhatIfTriageTabsAndMetadata(t *testing.T) {
	est := 90
	closedAt := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{
			ID:               "C-1",
			Title:            "Cycle Alpha",
			Status:           model.StatusOpen,
			Priority:         0,
			IssueType:        model.TypeBug,
			EstimatedMinutes: &est,
			CreatedBy:        "alice",
			Dependencies:     []*model.Dependency{{IssueID: "C-1", DependsOnID: "C-2", Type: model.DepBlocks}},
		},
		{
			ID:           "C-2",
			Title:        "Cycle Beta",
			Status:       model.StatusOpen,
			Priority:     1,
			IssueType:    model.TypeTask,
			Dependencies: []*model.Dependency{{IssueID: "C-2", DependsOnID: "C-1", Type: model.DepBlocks}},
		},
		{
			ID:          "DONE-1",
			Title:       "Shipped Foundation",
			Status:      model.StatusClosed,
			Priority:    2,
			IssueType:   model.TypeChore,
			ClosedAt:    &closedAt,
			CloseReason: "Completed and verified in CI",
		},
	}
	stats := analysis.NewAnalyzer(issues).AnalyzeWithConfig(analysis.FullAnalysisConfig())
	triageData := analysis.ComputeTriage(issues)
	triageData.Alerts = append(triageData.Alerts, analysis.Alert{
		Type:     "cycle_detected",
		Severity: "critical",
		Message:  "Active 2-node cycle",
		IssueID:  "C-1",
	})
	outPath := filepath.Join(t.TempDir(), "interactive_parity.html")
	written, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues: issues,
		Stats:  &stats,
		Triage: &triageData,
		Path:   outPath,
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML failed: %v", err)
	}
	raw, err := os.ReadFile(written)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	html := string(raw)

	// Guard against unescaped % in fmt.Sprintf templates.
	if strings.Contains(html, "%!(") {
		t.Fatalf("rendered standalone HTML contains Go fmt.Sprintf formatting error marker %%!(")
	}
	// Strict CSP forbids inline event attributes.
	if strings.Contains(html, "onclick=") {
		t.Fatalf("rendered standalone HTML contains CSP-violating inline onclick= attribute")
	}
	for _, marker := range []string{
		`id="btn-cycles"`,
		`id="cycle-banner"`,
		`id="ctx-whatif"`,
		`id="btn-detail-whatif"`,
		`id="whatif-banner"`,
		`id="triage-tabs"`,
		`function simulateWhatIfClose(`,
		`function handleDagCycleError(`,
	} {
		if !strings.Contains(html, marker) {
			t.Errorf("standalone interactive HTML missing required marker %q", marker)
		}
	}

	const prefix = "const DATA = "
	start := strings.Index(html, prefix)
	if start < 0 {
		t.Fatalf("missing DATA payload")
	}
	end := strings.Index(html[start+len(prefix):], ";\nconst STATUS_COLORS")
	if end < 0 {
		t.Fatalf("missing STATUS_COLORS terminator")
	}
	var payload struct {
		Nodes       []graphNode `json:"nodes"`
		Cycles      [][]string  `json:"cycles"`
		CycleBreaks []struct {
			From         string `json:"from"`
			To           string `json:"to"`
			CyclesBroken int    `json:"cycles_broken"`
		} `json:"cycle_breaks"`
	}
	if err := json.Unmarshal([]byte(html[start+len(prefix):start+len(prefix)+end]), &payload); err != nil {
		t.Fatalf("Unmarshal DATA JSON: %v", err)
	}
	if len(payload.Cycles) == 0 {
		t.Fatalf("expected DATA.cycles to include C-1 <-> C-2 cycle, got empty")
	}
	if len(payload.Cycles[0]) != 2 {
		t.Fatalf("expected open 2-node cycle [C-1, C-2] without duplicated closing node, got %v", payload.Cycles[0])
	}
	if len(payload.CycleBreaks) == 0 {
		t.Fatalf("expected DATA.cycle_breaks to be non-empty for cyclic graph")
	}
	for _, cb := range payload.CycleBreaks {
		if cb.From == cb.To {
			t.Fatalf("DATA.cycle_breaks emitted phantom self-loop edge %s -> %s for 2-node cycle: %+v", cb.From, cb.To, payload.CycleBreaks)
		}
	}
	byID := make(map[string]graphNode, len(payload.Nodes))
	for _, n := range payload.Nodes {
		byID[n.ID] = n
	}
	if byID["C-1"].EstimatedMinutes == nil || *byID["C-1"].EstimatedMinutes != 90 || byID["C-1"].CreatedBy != "alice" {
		t.Fatalf("C-1 metadata mismatch: est=%v created_by=%q", byID["C-1"].EstimatedMinutes, byID["C-1"].CreatedBy)
	}
	if byID["DONE-1"].CloseReason != "Completed and verified in CI" {
		t.Fatalf("DONE-1 close_reason mismatch: %q", byID["DONE-1"].CloseReason)
	}
	if byID["C-1"].ETADays == nil || *byID["C-1"].ETADays <= 0 || byID["C-1"].ETADate == "" {
		t.Fatalf("Gap W26-4 regression: expected active node C-1 to carry ETA forecast, got days=%v date=%q", byID["C-1"].ETADays, byID["C-1"].ETADate)
	}
	if byID["DONE-1"].ETADays != nil || byID["DONE-1"].ETADate != "" || byID["DONE-1"].SuggestedPriority != nil {
		t.Fatalf("Gap W26-4 regression: closed node DONE-1 must not carry ETA or priority hint: %+v", byID["DONE-1"])
	}
	for _, w26Marker := range []string{
		`function buildStandaloneWhatIfModel()`,
		`function createStandaloneDepsEvaluator(`,
		`function computeStandaloneRootBlockers(`,
		`id="docked-root-blockers"`,
		`id="hover-root-blockers"`,
		`ETA Forecast`,
		`Priority Hint`,
	} {
		if !strings.Contains(html, w26Marker) {
			t.Errorf("Wave 26 standalone HTML missing required marker %q", w26Marker)
		}
	}
}

func TestWave29_W29_4_InteractiveGraphRiskAndCollateralCycleBreaks(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	closedAt := now.Add(-12 * time.Hour)
	// Build a 2-node cycle A <-> B where B also has 2 external active dependents D1, D2
	// (so breaking A->B has higher collateral than breaking B->A).
	issues := []model.Issue{
		{ID: "A", Title: "Cycle node A", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, SourceRepo: "api", CreatedAt: now.Add(-20 * 24 * time.Hour), UpdatedAt: now.Add(-15 * 24 * time.Hour), Dependencies: []*model.Dependency{{IssueID: "A", DependsOnID: "B", Type: model.DepBlocks}}},
		{ID: "B", Title: "Cycle hub B", Status: model.StatusInProgress, Priority: 0, IssueType: model.TypeBug, SourceRepo: "web", CreatedAt: now.Add(-20 * 24 * time.Hour), UpdatedAt: now.Add(-14 * 24 * time.Hour), Dependencies: []*model.Dependency{{IssueID: "B", DependsOnID: "A", Type: model.DepBlocks}}},
		{ID: "D1", Title: "Dependent 1 on B", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, SourceRepo: "web", CreatedAt: now.Add(-5 * 24 * time.Hour), UpdatedAt: now, Dependencies: []*model.Dependency{{IssueID: "D1", DependsOnID: "B", Type: model.DepBlocks}}},
		{ID: "D2", Title: "Dependent 2 on B", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, SourceRepo: "web", CreatedAt: now.Add(-5 * 24 * time.Hour), UpdatedAt: now, Dependencies: []*model.Dependency{{IssueID: "D2", DependsOnID: "B", Type: model.DepBlocks}}},
		{ID: "TMPL", Title: "Template", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, IsTemplate: true, CreatedAt: now, UpdatedAt: now},
		{ID: "DONE", Title: "Closed", Status: model.StatusClosed, Priority: 2, IssueType: model.TypeTask, CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: closedAt, ClosedAt: &closedAt},
	}
	an := analysis.NewAnalyzer(issues)
	an.SetNow(now)
	stats := an.AnalyzeWithConfig(analysis.FullAnalysisConfig())
	written, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues:     issues,
		Stats:      &stats,
		Readiness:  an.Readiness(),
		ExportedAt: now,
		Path:       filepath.Join(t.TempDir(), "w29_risk_graph.html"),
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML: %v", err)
	}
	raw, err := os.ReadFile(written)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	html := string(raw)
	if !strings.Contains(html, `<option value="risk">Size: Risk</option>`) {
		t.Fatalf("W29-4 regression: standalone HTML missing Size: Risk option")
	}

	const prefix = "const DATA = "
	start := strings.Index(html, prefix)
	end := strings.Index(html[start+len(prefix):], ";\nconst STATUS_COLORS")
	var payload struct {
		Nodes       []graphNode `json:"nodes"`
		CycleBreaks []struct {
			From         string `json:"from"`
			To           string `json:"to"`
			CyclesBroken int    `json:"cycles_broken"`
			Collateral   *int   `json:"collateral"`
			Rationale    string `json:"rationale"`
		} `json:"cycle_breaks"`
	}
	if err := json.Unmarshal([]byte(html[start+len(prefix):start+len(prefix)+end]), &payload); err != nil {
		t.Fatalf("Unmarshal DATA: %v", err)
	}
	byID := make(map[string]graphNode, len(payload.Nodes))
	for _, n := range payload.Nodes {
		byID[n.ID] = n
	}
	if byID["B"].RiskScore <= 0.25 || byID["B"].RiskExplanation == "" {
		t.Fatalf("W29-4 regression: active high-risk node B missing risk_score/explanation: %+v", byID["B"])
	}
	if byID["TMPL"].RiskScore != 0 || byID["DONE"].RiskScore != 0 {
		t.Fatalf("W29-4 regression: template/closed nodes must suppress risk_score: TMPL=%+v DONE=%+v", byID["TMPL"], byID["DONE"])
	}
	if len(payload.CycleBreaks) < 2 {
		t.Fatalf("W29-4 regression: expected collateral-aware cycle_breaks for both cycle edges, got %+v", payload.CycleBreaks)
	}
	// P16B-1: Top break MUST minimize collateral (B->A impacts 1 active dependent vs A->B impacting 3: A, D1, D2).
	top := payload.CycleBreaks[0]
	if top.From != "B" || top.To != "A" || top.Collateral == nil || *top.Collateral != 1 || top.Rationale == "" {
		t.Fatalf("P16B-1 regression: expected lowest-collateral top break B->A (collateral=1), got %+v (all=%+v)", top, payload.CycleBreaks)
	}
	colByEdge := make(map[string]int, len(payload.CycleBreaks))
	for _, cb := range payload.CycleBreaks {
		if cb.Collateral == nil || cb.Rationale == "" {
			t.Fatalf("W29-4 regression: cycle_breaks missing collateral/rationale: %+v", cb)
		}
		colByEdge[cb.From+"->"+cb.To] = *cb.Collateral
	}
	if colByEdge["A->B"] <= colByEdge["B->A"] {
		t.Fatalf("W29-4 regression: expected collateral(A->B) > collateral(B->A), got %+v", colByEdge)
	}
}

func TestWave30_W30_4_StandaloneGraphCheckAddDep(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	issues := []model.Issue{
		{ID: "A", Title: "Root", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now},
		{ID: "B", Title: "Blocked by A", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "B", DependsOnID: "A", Type: model.DepBlocks}}},
	}
	an := analysis.NewAnalyzer(issues)
	an.SetNow(now)
	stats := an.Analyze()
	written, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues:     issues,
		Stats:      &stats,
		Readiness:  an.Readiness(),
		ExportedAt: now,
		Title:      "Wave 30 Check Dep",
		Path:       filepath.Join(t.TempDir(), "w30_checkdep_graph.html"),
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML: %v", err)
	}
	raw, err := os.ReadFile(written)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	html := string(raw)
	if strings.Contains(html, "%!(") {
		t.Fatalf("W30-4 regression: unescaped fmt.Sprintf artifact found in standalone graph HTML")
	}
	for _, want := range []string{`id="ctx-checkdep"`, `id="checkdep-banner"`, `id="btn-checkdep-copy"`, `function checkStandaloneDep(`, `window.bvCheckStandaloneDep = checkStandaloneDep`} {
		if !strings.Contains(html, want) {
			t.Fatalf("W30-4 regression: standalone graph HTML missing %q", want)
		}
	}
}

func TestWave36_StandaloneGraphAdvancedInsightsAndStructuralTab(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	allIssues := []model.Issue{
		{ID: "V-1", Title: "Visible root", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now},
		{ID: "V-2", Title: "Visible mid", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "V-2", DependsOnID: "V-1", Type: model.DepBlocks}}},
		{ID: "V-3", Title: "Visible leaf", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "V-3", DependsOnID: "V-2", Type: model.DepBlocks}}},
		{ID: "H-1", Title: "Hidden root", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now},
		{ID: "H-2", Title: "Hidden leaf", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "H-2", DependsOnID: "H-1", Type: model.DepBlocks}}},
	}
	an := analysis.NewAnalyzer(allIssues)
	an.SetNow(now)
	stats := an.Analyze()
	visible := allIssues[:3]
	written, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues:     visible,
		Stats:      &stats,
		Readiness:  an.Readiness(),
		ExportedAt: now,
		Title:      "Wave 36 Structural Graph",
		Path:       filepath.Join(t.TempDir(), "w36_structural_graph.html"),
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML: %v", err)
	}
	raw, err := os.ReadFile(written)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	html := string(raw)
	if strings.Contains(html, "%!(") {
		t.Fatalf("W36-4 standalone graph HTML contains unescaped fmt.Sprintf artifact")
	}
	if !strings.Contains(html, `data-tab="structural"`) {
		t.Fatalf("W36-4 standalone graph HTML missing Structural triage tab")
	}
	prefix := "const DATA = "
	start := strings.Index(html, prefix)
	if start < 0 {
		t.Fatalf("DATA payload marker missing")
	}
	end := strings.Index(html[start+len(prefix):], ";\n")
	if end < 0 {
		t.Fatalf("DATA payload terminator missing")
	}
	payloadJSON := html[start+len(prefix) : start+len(prefix)+end]
	if strings.Contains(payloadJSON, "H-1") || strings.Contains(payloadJSON, "H-2") {
		t.Fatalf("W36-4 standalone graph DATA leaked hidden IDs: %s", payloadJSON)
	}
	var payload struct {
		AdvancedInsights *struct {
			TopKSet *struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			} `json:"top_k_set"`
			KPaths *struct {
				Paths []struct {
					IssueIDs []string `json:"issue_ids"`
				} `json:"paths"`
			} `json:"k_paths"`
		} `json:"advanced_insights"`
	}
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		t.Fatalf("Unmarshal DATA: %v", err)
	}
	if payload.AdvancedInsights == nil || payload.AdvancedInsights.TopKSet == nil || len(payload.AdvancedInsights.TopKSet.Items) == 0 {
		t.Fatalf("W36-4 expected non-empty DATA.advanced_insights.top_k_set, got %+v", payload.AdvancedInsights)
	}
	if payload.AdvancedInsights.KPaths == nil || len(payload.AdvancedInsights.KPaths.Paths) == 0 || len(payload.AdvancedInsights.KPaths.Paths[0].IssueIDs) < 2 {
		t.Fatalf("W36-4 expected non-empty DATA.advanced_insights.k_paths with issue_ids, got %+v", payload.AdvancedInsights)
	}

	// P28-A9: When CandidateIDs excludes 1-hop neighbor V-1 (present in opts.Issues as context),
	// advanced_insights must NEVER leak V-1 into top_k_set.unblocks, parallel_cut, or k_paths.
	scopedWritten, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues:       visible,
		Stats:        &stats,
		Readiness:    an.Readiness(),
		CandidateIDs: map[string]bool{"V-2": true, "V-3": true},
		ExportedAt:   now,
		Title:        "Wave 36 Candidate Scoped",
		Path:         filepath.Join(t.TempDir(), "w36_cand_scoped.html"),
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML(scoped): %v", err)
	}
	scopedRaw, err := os.ReadFile(scopedWritten)
	if err != nil {
		t.Fatalf("ReadFile(scoped): %v", err)
	}
	scopedHTML := string(scopedRaw)
	sStart := strings.Index(scopedHTML, prefix)
	sEnd := strings.Index(scopedHTML[sStart+len(prefix):], ";\n")
	var scopedPayload struct {
		AdvancedInsights json.RawMessage `json:"advanced_insights"`
	}
	if err := json.Unmarshal([]byte(scopedHTML[sStart+len(prefix):sStart+len(prefix)+sEnd]), &scopedPayload); err != nil {
		t.Fatalf("Unmarshal scoped DATA: %v", err)
	}
	if strings.Contains(string(scopedPayload.AdvancedInsights), `"V-1"`) {
		t.Fatalf("P28-A9 regression: CandidateIDs-scoped advanced_insights leaked 1-hop non-candidate V-1: %s", string(scopedPayload.AdvancedInsights))
	}
}

func TestWave39_1_ExportTrackerCLIResolution(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	bdOrigin := &model.IssueOrigin{Tracker: "bd", LocalID: "BD-1", WorkingDirectory: "/repo", Executable: "/usr/bin/bd"}
	brOrigin := &model.IssueOrigin{Tracker: "br", LocalID: "BR-1", WorkingDirectory: "/repo", Executable: "/usr/bin/br"}

	// Helper cases for resolveExportTrackerCLI & resolveExportTrackerCLIPtrs
	if got := resolveExportTrackerCLI([]model.Issue{{ID: "BD-1", Origin: bdOrigin}}); got != "bd" {
		t.Fatalf("expected bd, got %q", got)
	}
	if got := resolveExportTrackerCLI([]model.Issue{{ID: "BR-1", Origin: brOrigin}}); got != "br" {
		t.Fatalf("expected br, got %q", got)
	}
	if got := resolveExportTrackerCLI([]model.Issue{{ID: "BD-1", Origin: bdOrigin}, {ID: "BR-1", Origin: brOrigin}}); got != "" {
		t.Fatalf("expected empty tracker_cli for mixed br+bd corpus, got %q", got)
	}
	if got := resolveExportTrackerCLI([]model.Issue{{ID: "NO-ORIGIN"}}); got != "" {
		t.Fatalf("expected empty tracker_cli when origins are nil, got %q", got)
	}
	if got := resolveExportTrackerCLI([]model.Issue{{ID: "BR-1", Origin: brOrigin}, {ID: "NO-ORIGIN"}}); got != "" {
		t.Fatalf("P34-A13 expected empty tracker_cli for mixed verified+unverified corpus, got %q", got)
	}
	if got := resolveExportTrackerCLIPtrs([]*model.Issue{{ID: "BD-1", Origin: bdOrigin}, nil}); got != "bd" {
		t.Fatalf("expected bd for pointer slice with nil element, got %q", got)
	}

	// End-to-end Standalone HTML DATA.tracker_cli check for bd corpus.
	bdIssues := []model.Issue{
		{ID: "BD-1", Title: "Dolt issue", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask, Origin: bdOrigin},
	}
	an := analysis.NewAnalyzer(bdIssues)
	stats := an.Analyze()
	outPath, err := GenerateInteractiveGraphHTML(InteractiveGraphOptions{
		Issues:     bdIssues,
		Stats:      &stats,
		Readiness:  an.Readiness(),
		ExportedAt: now,
		Title:      "Wave 39 BD Tracker CLI",
		Path:       filepath.Join(t.TempDir(), "bd_graph.html"),
	})
	if err != nil {
		t.Fatalf("GenerateInteractiveGraphHTML(bd): %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	html := string(raw)
	prefix := "const DATA = "
	start := strings.Index(html, prefix)
	end := strings.Index(html[start+len(prefix):], ";\n")
	var payload struct {
		TrackerCLI string `json:"tracker_cli"`
	}
	if err := json.Unmarshal([]byte(html[start+len(prefix):start+len(prefix)+end]), &payload); err != nil {
		t.Fatalf("unmarshal DATA: %v", err)
	}
	if payload.TrackerCLI != "bd" {
		t.Fatalf("W39-1 expected DATA.tracker_cli=\"bd\", got %q", payload.TrackerCLI)
	}
}

func TestWave40_StandaloneGraphNodeActionsPriorityAndNotReady(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	mkOrigin := func(localID string) *model.IssueOrigin {
		return &model.IssueOrigin{
			Tracker:          "br",
			Database:         "/repo/.beads/beads.db",
			Executable:       "/usr/local/bin/br",
			WorkingDirectory: "/repo",
			TrackerDirectory: "/repo/.beads",
			LocalID:          localID,
			SupportsClaim:    true,
		}
	}
	issues := []model.Issue{
		{ID: "OK-1", Title: "Ready core hub", Status: model.StatusOpen, Priority: 4, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now, Origin: mkOrigin("OK-1")},
		{ID: "NR-1", Title: "Not ready task", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, Labels: []string{"wip"}, CreatedAt: now, UpdatedAt: now, Origin: mkOrigin("NR-1")},
		{ID: "TPL-1", Title: "Template task with wip", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask, IsTemplate: true, Labels: []string{"wip"}, CreatedAt: now, UpdatedAt: now, Origin: mkOrigin("TPL-1")},
		{ID: "D-1", Title: "Dep 1", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "D-1", DependsOnID: "OK-1", Type: model.DepBlocks}}, Origin: mkOrigin("D-1")},
		{ID: "D-2", Title: "Dep 2", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "D-2", DependsOnID: "OK-1", Type: model.DepBlocks}}, Origin: mkOrigin("D-2")},
		{ID: "D-3", Title: "Dep 3", Status: model.StatusOpen, Priority: 0, IssueType: model.TypeTask, CreatedAt: now, UpdatedAt: now,
			Dependencies: []*model.Dependency{{IssueID: "D-3", DependsOnID: "OK-1", Type: model.DepBlocks}}, Origin: mkOrigin("D-3")},
	}
	readiness := model.NewReadinessIndex(issues).WithNotReadyLabels([]string{"wip"})
	an := analysis.NewAnalyzer(issues)
	an.SetNow(now)
	an.SetReadinessScope(readiness, nil)
	stats := an.Analyze()

	extractNodes := func(t *testing.T, opts InteractiveGraphOptions) map[string]graphNode {
		t.Helper()
		outPath, err := GenerateInteractiveGraphHTML(opts)
		if err != nil {
			t.Fatalf("GenerateInteractiveGraphHTML: %v", err)
		}
		raw, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatal(err)
		}
		html := string(raw)
		prefix := "const DATA = "
		start := strings.Index(html, prefix)
		end := strings.Index(html[start+len(prefix):], ";\n")
		var payload struct {
			Nodes []graphNode `json:"nodes"`
		}
		if err := json.Unmarshal([]byte(html[start+len(prefix):start+len(prefix)+end]), &payload); err != nil {
			t.Fatalf("unmarshal DATA: %v", err)
		}
		byID := make(map[string]graphNode, len(payload.Nodes))
		for _, n := range payload.Nodes {
			byID[n.ID] = n
		}
		return byID
	}

	// 1. Live authoritative export: OK-1 gets Claim+Show+PriorityActionCommand; NR-1 gets not_ready=true, Show, NO Claim; TPL-1 gets not_ready=false.
	liveNodes := extractNodes(t, InteractiveGraphOptions{
		Issues:     issues,
		Stats:      &stats,
		Readiness:  readiness,
		ExportedAt: now,
		Title:      "Wave 40 Live Graph",
		Path:       filepath.Join(t.TempDir(), "live.html"),
	})
	okNode := liveNodes["OK-1"]
	if !okNode.IsClaimable || okNode.NotReady || okNode.Actions == nil || okNode.Actions.Claim == nil || okNode.Actions.Show == nil {
		t.Fatalf("W40-3 expected OK-1 claimable with Claim & Show actions, got %+v", okNode)
	}
	if okNode.SuggestedPriority == nil || !strings.Contains(okNode.PriorityActionCommand, "--priority=") {
		t.Fatalf("W40-3 expected OK-1 SuggestedPriority != nil and PriorityActionCommand with --priority=, got %+v", okNode)
	}
	nrNode := liveNodes["NR-1"]
	if !nrNode.NotReady || nrNode.IsClaimable || nrNode.Actions == nil || nrNode.Actions.Claim != nil || nrNode.Actions.Show == nil {
		t.Fatalf("W40-3 expected NR-1 not_ready=true, is_claimable=false, Claim=nil, Show!=nil, got %+v", nrNode)
	}
	if liveNodes["TPL-1"].NotReady {
		t.Fatalf("A36-P2-10 template issue must not emit not_ready=true, got %+v", liveNodes["TPL-1"])
	}

	// 2. Historical export (--as-of): strips all node actions and priority_action_command.
	histNodes := extractNodes(t, InteractiveGraphOptions{
		Issues:        issues,
		Stats:         &stats,
		Readiness:     readiness,
		ExportedAt:    now,
		Title:         "Wave 40 Hist Graph",
		Path:          filepath.Join(t.TempDir(), "hist.html"),
		RobotEnvelope: map[string]json.RawMessage{"as_of": json.RawMessage(`"HEAD"`)},
	})
	if histNodes["OK-1"].IsClaimable || histNodes["OK-1"].Actions != nil || histNodes["OK-1"].PriorityActionCommand != "" {
		t.Fatalf("W40-3 historical graph leaked node actions/priority cmd: %+v", histNodes["OK-1"])
	}

	// 3. Provisional export (claim_safe=false): strips Claim & PriorityActionCommand while keeping Show.
	provNodes := extractNodes(t, InteractiveGraphOptions{
		Issues:        issues,
		Stats:         &stats,
		Readiness:     readiness,
		ExportedAt:    now,
		Title:         "Wave 40 Prov Graph",
		Path:          filepath.Join(t.TempDir(), "prov.html"),
		RobotEnvelope: map[string]json.RawMessage{"source_authority": json.RawMessage(`{"state":"provisional_jsonl","claim_safe":false}`)},
	})
	if provNodes["OK-1"].IsClaimable || provNodes["OK-1"].PriorityActionCommand != "" ||
		provNodes["OK-1"].Actions == nil || provNodes["OK-1"].Actions.Claim != nil || provNodes["OK-1"].Actions.Show == nil {
		t.Fatalf("W40-3 provisional graph expected Claim & Priority withheld with Show kept, got %+v", provNodes["OK-1"])
	}

	// 4. A36-P2-11: RobotEnvelope omitting source_authority must fail closed (no Claim / PriorityActionCommand, Show kept).
	missingAuthNodes := extractNodes(t, InteractiveGraphOptions{
		Issues:        issues,
		Stats:         &stats,
		Readiness:     readiness,
		ExportedAt:    now,
		Title:         "Wave 40 Missing Authority Graph",
		Path:          filepath.Join(t.TempDir(), "missing_auth.html"),
		RobotEnvelope: map[string]json.RawMessage{"data_hash": json.RawMessage(`"abc123"`)},
	})
	if missingAuthNodes["OK-1"].IsClaimable || missingAuthNodes["OK-1"].PriorityActionCommand != "" ||
		missingAuthNodes["OK-1"].Actions == nil || missingAuthNodes["OK-1"].Actions.Claim != nil || missingAuthNodes["OK-1"].Actions.Show == nil {
		t.Fatalf("A36-P2-11 RobotEnvelope omitting source_authority must fail closed, got %+v", missingAuthNodes["OK-1"])
	}
}

func TestPass37AndWave41_StandaloneCycleBreaksAndGuards(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	mkOrigin := func(localID, wd string) *model.IssueOrigin {
		return &model.IssueOrigin{
			Tracker:          "br",
			Database:         filepath.Join(wd, ".beads", "beads.db"),
			Executable:       "/usr/local/bin/br",
			WorkingDirectory: wd,
			TrackerDirectory: filepath.Join(wd, ".beads"),
			LocalID:          localID,
			SupportsClaim:    true,
		}
	}

	// Graph with a same-repo cycle (api-1 <-> api-2), a cross-repo cycle (api-x <-> web-x), and an ephemeral issue.
	issues := []model.Issue{
		{
			ID: "api-1", Title: "API cycle A", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
			SourceRepo: "api", CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now, Origin: mkOrigin("1", "/ws/api"),
			Dependencies: []*model.Dependency{{IssueID: "api-1", DependsOnID: "api-2", Type: model.DepBlocks}},
		},
		{
			ID: "api-2", Title: "API cycle B", Status: model.StatusOpen, Priority: 1, IssueType: model.TypeTask,
			SourceRepo: "api", CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now, Origin: mkOrigin("2", "/ws/api"),
			Dependencies: []*model.Dependency{{IssueID: "api-2", DependsOnID: "api-1", Type: model.DepBlocks}},
		},
		{
			ID: "api-x", Title: "Cross API", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask,
			SourceRepo: "api", CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now, Origin: mkOrigin("x", "/ws/api"),
			Dependencies: []*model.Dependency{{IssueID: "api-x", DependsOnID: "web-x", Type: model.DepBlocks}},
		},
		{
			ID: "web-x", Title: "Cross Web", Status: model.StatusOpen, Priority: 2, IssueType: model.TypeTask,
			SourceRepo: "web", CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now, Origin: mkOrigin("x", "/ws/web"),
			Dependencies: []*model.Dependency{{IssueID: "web-x", DependsOnID: "api-x", Type: model.DepBlocks}},
		},
		{
			ID: "EPH-1", Title: "Ephemeral", Status: model.StatusOpen, Priority: 4, IssueType: model.TypeTask,
			Ephemeral: true, SourceRepo: "api", CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now, Origin: mkOrigin("e1", "/ws/api"),
		},
	}
	an := analysis.NewAnalyzer(issues)
	an.SetNow(now)
	fullCfg := analysis.FullAnalysisConfig()
	an.SetConfig(&fullCfg)
	stats := an.Analyze()
	triage := analysis.ComputeTriageFromAnalyzer(an, &stats, issues, analysis.TriageOptions{WaitForPhase2: true}, now)
	triage.Alerts = append(triage.Alerts,
		analysis.Alert{Type: "blocking_cascade", Severity: "warning", Message: "Cascade", ActionCommand: "br update --json --claim -- api-1"},
		analysis.Alert{Type: "stale_issue", Severity: "info", Message: "Stale", ActionCommand: "br show --json -- api-1"},
	)

	extractGraphJSON := func(t *testing.T, opts InteractiveGraphOptions) map[string]any {
		t.Helper()
		outPath, err := GenerateInteractiveGraphHTML(opts)
		if err != nil {
			t.Fatalf("GenerateInteractiveGraphHTML: %v", err)
		}
		raw, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		const marker = "const DATA = "
		idx := strings.Index(string(raw), marker)
		if idx < 0 {
			t.Fatalf("missing DATA marker")
		}
		rest := string(raw)[idx+len(marker):]
		end := strings.Index(rest, ";\n")
		if end < 0 {
			t.Fatalf("missing DATA terminator")
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(rest[:end]), &out); err != nil {
			t.Fatalf("unmarshal DATA: %v", err)
		}
		return out
	}

	// 1. Live export: same-repo workspace cycle edge gets verified routed action_command, cross-repo edge is withheld, ephemeral has no ETA/Risk/Priority.
	liveData := extractGraphJSON(t, InteractiveGraphOptions{
		Issues:        issues,
		Stats:         &stats,
		Triage:        &triage,
		ExportedAt:    now,
		Title:         "W41 Live Cycles",
		Path:          filepath.Join(t.TempDir(), "live.html"),
		RobotEnvelope: map[string]json.RawMessage{"source_kind": json.RawMessage(`"workspace"`), "source_authority": json.RawMessage(`{"state":"authoritative_sqlite","claim_safe":true}`)},
	})
	rawBreaks, _ := liveData["cycle_breaks"].([]any)
	foundSameRepoCmd := false
	for _, item := range rawBreaks {
		m, _ := item.(map[string]any)
		from, _ := m["from"].(string)
		to, _ := m["to"].(string)
		cmd, _ := m["action_command"].(string)
		if (from == "api-1" && to == "api-2") || (from == "api-2" && to == "api-1") {
			if strings.Contains(cmd, "cd --") && strings.Contains(cmd, "/ws/api") && strings.Contains(cmd, "dep") && strings.Contains(cmd, "remove") {
				foundSameRepoCmd = true
			}
		}
		if (from == "api-x" && to == "web-x") || (from == "web-x" && to == "api-x") {
			if cmd != "" {
				t.Fatalf("W41-3 cross-repo cycle edge %s->%s must withhold action_command, got %q", from, to, cmd)
			}
		}
	}
	if !foundSameRepoCmd {
		t.Fatalf("W41-3 expected verified routed action_command on same-repo workspace cycle api-1<->api-2, got %+v", rawBreaks)
	}
	for _, rawNode := range liveData["nodes"].([]any) {
		nm, _ := rawNode.(map[string]any)
		if nm["id"] == "EPH-1" {
			if nm["eta_days"] != nil || nm["risk_score"] != nil || nm["suggested_priority"] != nil {
				t.Fatalf("A37-P1-3 Ephemeral node EPH-1 leaked intel fields: %+v", nm)
			}
		}
	}

	// 2. B37-P1-2: RobotEnvelope omitting source_authority sets claims_proven=false, scrubs triage mutating alerts & cycle_breaks action_command, keeps read-only stale_issue alert command.
	missingAuthData := extractGraphJSON(t, InteractiveGraphOptions{
		Issues:        issues,
		Stats:         &stats,
		Triage:        &triage,
		ExportedAt:    now,
		Title:         "B37 Missing Auth",
		Path:          filepath.Join(t.TempDir(), "missing_auth.html"),
		RobotEnvelope: map[string]json.RawMessage{"data_hash": json.RawMessage(`"abc"`)},
	})
	if missingAuthData["claims_proven"] != false {
		t.Fatalf("B37-P1-2 expected claims_proven=false when RobotEnvelope omits source_authority, got %v", missingAuthData["claims_proven"])
	}
	for _, item := range missingAuthData["cycle_breaks"].([]any) {
		m, _ := item.(map[string]any)
		if cmd, _ := m["action_command"].(string); cmd != "" {
			t.Fatalf("W41-3 unproven export leaked cycle_break action_command: %q", cmd)
		}
	}
	triageMap, _ := missingAuthData["triage"].(map[string]any)
	seenCascade, seenStale := false, false
	for _, alRaw := range triageMap["alerts"].([]any) {
		al, _ := alRaw.(map[string]any)
		cmd, _ := al["action_command"].(string)
		switch al["type"] {
		case "blocking_cascade":
			seenCascade = true
			if cmd != "" {
				t.Fatalf("B37-P1-2 unproven export leaked mutating blocking_cascade alert command: %+v", al)
			}
		case "stale_issue":
			seenStale = true
			if cmd == "" {
				t.Fatalf("B37-P1-2 unproven live export should keep read-only stale_issue show command: %+v", al)
			}
		}
	}
	if !seenCascade || !seenStale {
		t.Fatalf("B37-P1-2 expected both blocking_cascade and stale_issue alerts in triageMap, got cascade=%v stale=%v", seenCascade, seenStale)
	}

	// 3. Historical (--as-of): scrubs cycle_breaks action_command AND all triage Show/alert commands.
	histData := extractGraphJSON(t, InteractiveGraphOptions{
		Issues:        issues,
		Stats:         &stats,
		Triage:        &triage,
		ExportedAt:    now,
		Title:         "B37 Hist",
		Path:          filepath.Join(t.TempDir(), "hist.html"),
		RobotEnvelope: map[string]json.RawMessage{"as_of": json.RawMessage(`"HEAD~1"`)},
	})
	for _, item := range histData["cycle_breaks"].([]any) {
		m, _ := item.(map[string]any)
		if cmd, _ := m["action_command"].(string); cmd != "" {
			t.Fatalf("W41-3 historical export leaked cycle_break action_command: %q", cmd)
		}
	}
	histTriage, _ := histData["triage"].(map[string]any)
	for _, alRaw := range histTriage["alerts"].([]any) {
		al, _ := alRaw.(map[string]any)
		if cmd, _ := al["action_command"].(string); cmd != "" {
			t.Fatalf("B37-P1-2 historical export leaked alert action_command: %+v", al)
		}
	}

	// W42-1 & B39-P1-3: Explicit is_claimable:false on non-claimable nodes, suggestions payload gating,
	// and rendered HTML includes Hygiene tab + readiness/structural #filter-status options.
	suggs := []analysis.Suggestion{
		{
			Type:          analysis.SuggestionCycleWarning,
			TargetBead:    "A",
			Summary:       "Break cycle A -> B",
			Reason:        "Cycle blocks progress",
			Confidence:    0.9,
			ActionCommand: "br dep remove A B",
		},
	}
	livePath := filepath.Join(t.TempDir(), "w42-live.html")
	liveW42 := extractGraphJSON(t, InteractiveGraphOptions{
		Issues:        issues,
		Stats:         &stats,
		Triage:        &triage,
		Suggestions:   suggs,
		ExportedAt:    now,
		Title:         "W42 Live",
		Path:          livePath,
		RobotEnvelope: map[string]json.RawMessage{"source_authority": json.RawMessage(`{"state":"authoritative_sqlite","claim_safe":true}`)},
	})
	liveHTMLBytes, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatal(err)
	}
	liveHTML := string(liveHTMLBytes)
	for _, want := range []string{`data-tab="hygiene"`, `value="claimable"`, `value="not_ready"`, `value="high_risk"`, `value="articulation"`, `value="in_cycle"`} {
		if !strings.Contains(liveHTML, want) {
			t.Fatalf("W42-1 standalone HTML missing %q", want)
		}
	}
	nodesRaw, _ := liveW42["nodes"].([]any)
	foundExplicitFalse := false
	for _, nr := range nodesRaw {
		nm, _ := nr.(map[string]any)
		if val, exists := nm["is_claimable"]; exists && val == false {
			foundExplicitFalse = true
		}
	}
	if !foundExplicitFalse {
		t.Fatalf("B39-P1-3 expected explicit is_claimable:false on blocked cycle nodes, got %+v", nodesRaw)
	}
	liveSuggs, _ := liveW42["suggestions"].([]any)
	if len(liveSuggs) != 1 || liveSuggs[0].(map[string]any)["action_command"] != "br dep remove A B" {
		t.Fatalf("W42-1 expected live standalone suggestions with action_command, got %+v", liveSuggs)
	}
	unprovenW42 := extractGraphJSON(t, InteractiveGraphOptions{
		Issues:        issues,
		Stats:         &stats,
		Triage:        &triage,
		Suggestions:   suggs,
		ExportedAt:    now,
		Title:         "W42 Unproven",
		Path:          filepath.Join(t.TempDir(), "w42-unproven.html"),
		RobotEnvelope: map[string]json.RawMessage{"source_authority": json.RawMessage(`{"state":"provisional_jsonl","claim_safe":false}`)},
	})
	unprovenSuggs, _ := unprovenW42["suggestions"].([]any)
	if len(unprovenSuggs) != 1 {
		t.Fatalf("W42-1 expected unproven standalone suggestions present, got %+v", unprovenSuggs)
	}
	if cmd, _ := unprovenSuggs[0].(map[string]any)["action_command"].(string); cmd != "" {
		t.Fatalf("W42-1 unproven standalone suggestions must strip mutating action_command, got %q", cmd)
	}
}

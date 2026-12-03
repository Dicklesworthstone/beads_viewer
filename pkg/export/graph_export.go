package export

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
)

// GraphExportFormat specifies the output format for graph export.
type GraphExportFormat string

const (
	GraphFormatJSON    GraphExportFormat = "json"
	GraphFormatDOT     GraphExportFormat = "dot"
	GraphFormatMermaid GraphExportFormat = "mermaid"
)

// GraphExportConfig configures graph export behavior.
type GraphExportConfig struct {
	Format             GraphExportFormat     // Output format (json, dot, mermaid)
	Label              string                // Filter to specific label
	Root               string                // Subgraph from specific root
	Depth              int                   // Max depth for subgraph (0 = unlimited)
	DataHash           string                // Hash of input data for provenance
	Readiness          *model.ReadinessIndex // Optional full-source readiness index (falls back to issues when nil)
	ReferenceNow       time.Time             // Optional reference instant for deterministic readiness/actionable flags
	SuppressActionable bool                  // Omit per-node actionable/claimable readiness flags when source authority is provisional
	Historical         bool                  // True for historical --as-of snapshots (suppresses live actions and claimability)
}

// GraphExportResult contains the exported graph and metadata.
type GraphExportResult struct {
	Format         string            `json:"format"`
	Graph          string            `json:"graph,omitempty"`
	Nodes          int               `json:"nodes"`
	Edges          int               `json:"edges"`
	FiltersApplied map[string]string `json:"filters_applied,omitempty"`
	Explanation    GraphExplanation  `json:"explanation"`
	DataHash       string            `json:"data_hash,omitempty"`
	Adjacency      *AdjacencyGraph   `json:"adjacency,omitempty"`
}

// GraphExplanation provides context for AI agents.
type GraphExplanation struct {
	What        string `json:"what"`
	HowToRender string `json:"how_to_render,omitempty"`
	WhenToUse   string `json:"when_to_use"`
}

// AdjacencyGraph is the JSON adjacency list representation.
type AdjacencyGraph struct {
	Nodes []AdjacencyNode `json:"nodes"`
	Edges []AdjacencyEdge `json:"edges"`
}

// AdjacencyNode represents a node in the adjacency graph.
type AdjacencyNode struct {
	ID             string              `json:"id"`
	Title          string              `json:"title"`
	Status         string              `json:"status"`
	Priority       int                 `json:"priority"`
	Labels         []string            `json:"labels,omitempty"`
	SourceRepo     string              `json:"source_repo,omitempty"`
	PageRank       float64             `json:"pagerank,omitempty"`
	Betweenness    float64             `json:"betweenness,omitempty"`
	CriticalPath   float64             `json:"critical_path,omitempty"`
	Slack          *float64            `json:"slack,omitempty"`
	CoreNumber     int                 `json:"kcore,omitempty"`
	IsArticulation bool                `json:"is_articulation,omitempty"`
	InCycle        bool                `json:"in_cycle,omitempty"`
	Actionable     *bool               `json:"actionable,omitempty"`
	Claimable      *bool               `json:"claimable,omitempty"`
	NotReady       bool                `json:"not_ready,omitempty"`
	Actions        *model.IssueActions `json:"actions,omitempty"`
}

// AdjacencyEdge represents an edge in the adjacency graph.
type AdjacencyEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Type string `json:"type"` // source dependency type: "blocks", "related", "parent-child", or "discovered-from"
}

// ExportGraph exports the dependency graph in the specified format.
func ExportGraph(issues []model.Issue, stats *analysis.GraphStats, config GraphExportConfig) (*GraphExportResult, error) {
	// Filter issues if needed
	filteredIssues := filterIssues(issues, config)

	if len(filteredIssues) == 0 {
		return &GraphExportResult{
			Format: string(config.Format),
			Nodes:  0,
			Edges:  0,
			Explanation: GraphExplanation{
				What:      "Empty graph - no issues match the filter criteria",
				WhenToUse: "Adjust filter parameters to include more issues",
			},
		}, nil
	}

	// Build issue ID set for edge filtering
	issueIDs := make(map[string]bool, len(filteredIssues))
	for _, i := range filteredIssues {
		issueIDs[i.ID] = true
	}

	// Count edges
	edgeCount := 0
	for _, i := range filteredIssues {
		for _, dep := range i.Dependencies {
			if dep != nil && issueIDs[dep.DependsOnID] {
				edgeCount++
			}
		}
	}

	// Build filters applied
	filtersApplied := make(map[string]string)
	if config.Label != "" {
		filtersApplied["label"] = config.Label
	}
	if config.Root != "" {
		filtersApplied["root"] = config.Root
	}
	if config.Depth > 0 {
		filtersApplied["depth"] = fmt.Sprintf("%d", config.Depth)
	}

	result := &GraphExportResult{
		Format:         string(config.Format),
		Nodes:          len(filteredIssues),
		Edges:          edgeCount,
		FiltersApplied: filtersApplied,
		DataHash:       config.DataHash,
	}

	readiness := config.Readiness
	if readiness == nil {
		readiness = model.NewReadinessIndex(issues)
	}

	switch config.Format {
	case GraphFormatDOT:
		graph := generateDOTWithReadiness(filteredIssues, issueIDs, stats, readiness)
		result.Graph = graph
		result.Explanation = GraphExplanation{
			What:        "Dependency graph in Graphviz DOT format",
			HowToRender: "Save to file.dot, run: dot -Tpng file.dot -o graph.png",
			WhenToUse:   "When you need a visual overview of dependencies for documentation or debugging",
		}

	case GraphFormatMermaid:
		graph := GenerateMermaidGraph(filteredIssues, issueIDs, MermaidConfig{
			ShowNoDependenciesNode: false,
			Readiness:              readiness,
		})
		result.Graph = graph
		result.Explanation = GraphExplanation{
			What:        "Dependency graph in Mermaid diagram format",
			HowToRender: "Paste into any Markdown renderer that supports Mermaid, or use mermaid.live",
			WhenToUse:   "When you need an embeddable diagram for documentation or GitHub issues",
		}

	case GraphFormatJSON:
		fallthrough
	default:
		result.Format = "json"
		refNow := config.ReferenceNow
		if refNow.IsZero() {
			refNow = time.Now()
		}
		adjacency := generateAdjacency(filteredIssues, issueIDs, stats, readiness, refNow, config.SuppressActionable, config.Historical)
		result.Adjacency = adjacency
		result.Explanation = GraphExplanation{
			What:      "Dependency graph as JSON adjacency list",
			WhenToUse: "When you need programmatic access to the graph structure",
		}
	}

	return result, nil
}

// filterIssues applies label and root filters to the issue list.
func filterIssues(issues []model.Issue, config GraphExportConfig) []model.Issue {
	// Filter by label first
	filtered := issues
	if config.Label != "" {
		var labeled []model.Issue
		for _, i := range issues {
			for _, l := range i.Labels {
				if strings.EqualFold(l, config.Label) {
					labeled = append(labeled, i)
					break
				}
			}
		}
		filtered = labeled
	}

	// Filter by root (subgraph from root)
	if config.Root != "" {
		filtered = extractSubgraph(filtered, config.Root, config.Depth)
	}

	return filtered
}

// extractSubgraph extracts a subgraph starting from a root node.
func extractSubgraph(issues []model.Issue, rootID string, maxDepth int) []model.Issue {
	// Build issue map
	issueMap := make(map[string]model.Issue, len(issues))
	for _, i := range issues {
		issueMap[i.ID] = i
	}

	// Build reverse dependency map so focused exports include both sides of the
	// root: the prerequisites it depends on and the downstream issues it unblocks.
	dependentsByID := make(map[string][]string, len(issues))
	for _, issue := range issues {
		for _, dep := range issue.Dependencies {
			if dep == nil {
				continue
			}
			if _, ok := issueMap[dep.DependsOnID]; !ok {
				continue
			}
			dependentsByID[dep.DependsOnID] = append(dependentsByID[dep.DependsOnID], issue.ID)
		}
	}

	// BFS to find nodes reachable in either dependency direction.
	visited := make(map[string]bool)
	queue := []struct {
		id    string
		depth int
	}{{rootID, 0}}

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]

		if visited[curr.id] {
			continue
		}
		if maxDepth > 0 && curr.depth > maxDepth {
			continue
		}
		visited[curr.id] = true

		issue, ok := issueMap[curr.id]
		if !ok {
			continue
		}

		// Add dependencies to queue
		for _, dep := range issue.Dependencies {
			if dep != nil && !visited[dep.DependsOnID] {
				queue = append(queue, struct {
					id    string
					depth int
				}{dep.DependsOnID, curr.depth + 1})
			}
		}
		for _, dependentID := range dependentsByID[curr.id] {
			if !visited[dependentID] {
				queue = append(queue, struct {
					id    string
					depth int
				}{dependentID, curr.depth + 1})
			}
		}
	}

	// Collect visited issues
	var result []model.Issue
	for _, i := range issues {
		if visited[i.ID] {
			result = append(result, i)
		}
	}
	return result
}

// generateDOT creates a Graphviz DOT format graph.
func generateDOT(issues []model.Issue, issueIDs map[string]bool, stats *analysis.GraphStats) string {
	return generateDOTWithReadiness(issues, issueIDs, stats, nil)
}

func generateDOTWithReadiness(issues []model.Issue, issueIDs map[string]bool, stats *analysis.GraphStats, readiness *model.ReadinessIndex) string {
	if readiness == nil {
		readiness = model.NewReadinessIndex(issues)
	}
	var sb strings.Builder

	sb.WriteString("digraph G {\n")
	sb.WriteString("    rankdir=LR;\n")
	sb.WriteString("    node [shape=box, fontname=\"Helvetica\", fontsize=10];\n")
	sb.WriteString("    edge [fontname=\"Helvetica\", fontsize=8];\n")
	sb.WriteString("\n")

	// Get PageRank for node sizing
	var pageRank map[string]float64
	if stats != nil {
		pageRank = stats.PageRank()
	}

	// Sort issues for deterministic output
	sortedIssues := make([]model.Issue, len(issues))
	copy(sortedIssues, issues)
	sort.Slice(sortedIssues, func(i, j int) bool {
		return sortedIssues[i].ID < sortedIssues[j].ID
	})

	// Nodes
	for _, i := range sortedIssues {
		// Truncate title first (runes) to avoid splitting UTF-8 sequences
		rawTitle := truncateRunes(i.Title, 30)

		title := escapeDOTString(rawTitle)
		escapedID := escapeDOTString(i.ID)

		// Status color (dependency-blocked active issues render with blocked red)
		depBlocked := !isClosedLikeStatus(i.Status) &&
			(i.Status == model.StatusOpen || i.Status == model.StatusInProgress || i.Status == "") &&
			len(readiness.Blockers(i.ID)) > 0
		color := dotStatusColor(i.Status)
		if depBlocked {
			color = "#FFCDD2"
		}

		// Label with ID, title, priority
		label := fmt.Sprintf("%s\\n%s\\nP%d %s", escapedID, title, i.Priority, i.Status)

		// PageRank affects penwidth
		penwidth := 1.0
		if pageRank != nil {
			if pr, ok := pageRank[i.ID]; ok && pr > 0 {
				penwidth = 1.0 + pr*3.0 // Scale for visibility
			}
		}

		sb.WriteString(fmt.Sprintf("    \"%s\" [label=\"%s\", fillcolor=\"%s\", style=filled, penwidth=%.1f];\n",
			sanitizeDOTID(i.ID), label, color, penwidth))
	}

	sb.WriteString("\n")

	// Edges
	for _, i := range sortedIssues {
		// Sort dependencies for deterministic output
		deps := make([]*model.Dependency, len(i.Dependencies))
		copy(deps, i.Dependencies)
		sort.Slice(deps, func(a, b int) bool {
			if deps[a] == nil {
				return false
			}
			if deps[b] == nil {
				return true
			}
			return deps[a].DependsOnID < deps[b].DependsOnID
		})

		for _, dep := range deps {
			if dep == nil || !issueIDs[dep.DependsOnID] {
				continue
			}

			style := "dashed"
			color := "#999999"
			if dep.Type.IsBlocking() {
				style = "bold"
				color = "#E53935" // Red for blocking
			}

			sb.WriteString(fmt.Sprintf("    \"%s\" -> \"%s\" [style=%s, color=\"%s\"];\n",
				sanitizeDOTID(i.ID), sanitizeDOTID(dep.DependsOnID), style, color))
		}
	}

	sb.WriteString("}\n")
	return sb.String()
}

// dotStatusColor returns a DOT-compatible color for a status.
func dotStatusColor(status model.Status) string {
	switch {
	case isClosedLikeStatus(status):
		return "#CFD8DC" // Light gray
	case status == model.StatusOpen || status == "":
		return "#C8E6C9" // Light green
	case status == model.StatusInProgress:
		return "#BBDEFB" // Light blue
	case status == model.StatusBlocked:
		return "#FFCDD2" // Light red
	case status == model.StatusDeferred:
		return "#FFE0B2" // Soft amber
	case status == model.StatusPinned:
		return "#E1BEE7" // Soft lavender
	case status == model.StatusHooked:
		return "#F8BBD0" // Soft pink
	case status == model.StatusReview:
		return "#FFF9C4" // Soft yellow
	default:
		return "#E2E8F0" // Slate custom status
	}
}

// sanitizeDOTID ensures an ID is valid for DOT format.
func sanitizeDOTID(id string) string {
	return escapeDOTString(id)
}

func escapeDOTString(s string) string {
	// DOT string literals need backslashes and quotes escaped; normalize newlines.
	replacer := strings.NewReplacer(
		"\\", "\\\\",
		"\"", "\\\"",
		"\n", " ",
		"\r", " ",
	)
	return replacer.Replace(s)
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}

// generateMermaid creates a Mermaid diagram format graph.
func generateMermaid(issues []model.Issue, issueIDs map[string]bool) string {
	return GenerateMermaidGraph(issues, issueIDs, MermaidConfig{
		ShowNoDependenciesNode: false,
	})
}

// generateAdjacency creates a JSON adjacency list representation enriched with
// active-subgraph structural metrics and readiness state.
func generateAdjacency(issues []model.Issue, issueIDs map[string]bool, stats *analysis.GraphStats, readiness *model.ReadinessIndex, refNow time.Time, suppressActionable bool, historical bool) *AdjacencyGraph {
	var pageRank, betweenness, criticalPath, slack map[string]float64
	var coreNumber map[string]int
	var artSet map[string]bool
	var cycleSet map[string]bool
	hasCycles := false
	if stats != nil {
		pageRank = stats.PageRank()
		betweenness = stats.ActiveBetweenness()
		criticalPath = stats.ActiveCriticalPathScore()
		cycles := stats.Cycles()
		hasCycles = len(cycles) > 0
		if hasCycles {
			cycleSet = make(map[string]bool)
			for _, cyc := range cycles {
				for _, id := range cyc {
					cycleSet[id] = true
				}
			}
		} else {
			slack = stats.ActiveSlack()
		}
		coreNumber = stats.ActiveCoreNumber()
		if aps := stats.ActiveArticulationPoints(); len(aps) > 0 {
			artSet = make(map[string]bool, len(aps))
			for _, id := range aps {
				artSet[id] = true
			}
		}
	}
	effectiveSuppress := suppressActionable || historical

	// Sort issues for deterministic output
	sortedIssues := make([]model.Issue, len(issues))
	copy(sortedIssues, issues)
	sort.Slice(sortedIssues, func(i, j int) bool {
		return sortedIssues[i].ID < sortedIssues[j].ID
	})

	// Build nodes
	nodes := make([]AdjacencyNode, 0, len(sortedIssues))
	for _, i := range sortedIssues {
		active := i.Status != model.StatusClosed && i.Status != model.StatusTombstone
		node := AdjacencyNode{
			ID:         i.ID,
			Title:      i.Title,
			Status:     string(i.Status),
			Priority:   i.Priority,
			Labels:     i.Labels,
			SourceRepo: strings.TrimSpace(i.SourceRepo),
		}
		if pageRank != nil {
			if pr, ok := pageRank[i.ID]; ok {
				node.PageRank = pr
			}
		}
		if active {
			if criticalPath != nil {
				if cp, ok := criticalPath[i.ID]; ok {
					node.CriticalPath = cp
				}
			}
			if betweenness != nil {
				if bw, ok := betweenness[i.ID]; ok {
					node.Betweenness = bw
				}
			}
			if slack != nil {
				if sl, ok := slack[i.ID]; ok {
					slVal := sl
					node.Slack = &slVal
				}
			}
			if coreNumber != nil {
				if kc, ok := coreNumber[i.ID]; ok {
					node.CoreNumber = kc
				}
			}
			if artSet != nil && artSet[i.ID] {
				node.IsArticulation = true
			}
			if cycleSet != nil && cycleSet[i.ID] {
				node.InCycle = true
			}
		}
		if readiness != nil {
			if active && !i.IsTemplate && !i.Pinned && i.Status != model.StatusPinned && !i.Ephemeral && readiness.IsNotReady(i.ID) {
				node.NotReady = true
			}
			if !effectiveSuppress {
				act := readiness.Ready(i.ID, refNow)
				node.Actionable = &act
				claimable := active && readiness.Claimable(i.ID, refNow)
				node.Claimable = &claimable
			}
		}
		if !historical && i.Origin != nil {
			claimAllowed := !effectiveSuppress && node.Claimable != nil && *node.Claimable
			acts := i.Actions(claimAllowed)
			if effectiveSuppress {
				acts.Claim = nil
			}
			if acts.Claim != nil || acts.Show != nil {
				node.Actions = &acts
			}
		}
		nodes = append(nodes, node)
	}

	// Build edges
	var edges []AdjacencyEdge
	for _, i := range sortedIssues {
		// Sort dependencies
		deps := make([]*model.Dependency, len(i.Dependencies))
		copy(deps, i.Dependencies)
		sort.Slice(deps, func(a, b int) bool {
			if deps[a] == nil {
				return false
			}
			if deps[b] == nil {
				return true
			}
			return deps[a].DependsOnID < deps[b].DependsOnID
		})

		for _, dep := range deps {
			if dep == nil || !issueIDs[dep.DependsOnID] {
				continue
			}

			// Preserve the source dependency type so structural audits can
			// distinguish parent-child / discovered-from from true `related`
			// edges. An empty/unset Type is the legacy default for a blocking
			// edge (see DependencyType.IsBlocking), so normalize it to "blocks".
			edgeType := string(dep.Type)
			if edgeType == "" {
				edgeType = string(model.DepBlocks)
			}

			edges = append(edges, AdjacencyEdge{
				From: i.ID,
				To:   dep.DependsOnID,
				Type: edgeType,
			})
		}
	}

	return &AdjacencyGraph{
		Nodes: nodes,
		Edges: edges,
	}
}

// GraphExportResultJSON returns the result as JSON bytes.
func (r *GraphExportResult) JSON() ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}

// Package correlation provides impact network analysis for bead relationships.
package correlation

import (
	"sort"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
)

// NetworkEdgeType categorizes the types of connections between beads.
type NetworkEdgeType string

const (
	// EdgeSharedCommit indicates beads are linked via a common commit
	EdgeSharedCommit NetworkEdgeType = "shared_commit"
	// EdgeSharedFile indicates beads touched the same file
	EdgeSharedFile NetworkEdgeType = "shared_file"
	// EdgeDependency indicates an explicit blocking/dependency relationship
	EdgeDependency NetworkEdgeType = "dependency"
)

// NetworkEdge represents a connection between two beads.
type NetworkEdge struct {
	FromBead string          `json:"from_bead"`
	ToBead   string          `json:"to_bead"`
	EdgeType NetworkEdgeType `json:"edge_type"`
	Weight   int             `json:"weight"`  // Number of shared commits/files
	Details  []string        `json:"details"` // Sample commit SHAs or file paths
}

// networkEdgeKey is the lossless internal identity of a typed edge. Bead IDs
// are opaque strings and may themselves contain punctuation such as ':', so
// delimiter-joined keys cannot be parsed safely.
type networkEdgeKey struct {
	fromBead string
	toBead   string
	edgeType NetworkEdgeType
}

// networkPair is the identity of an unordered relationship between two beads.
// Typed edges remain distinct in ImpactNetwork.Edges, while simple-graph
// metrics (degree, density, and connectivity) count each pair only once.
type networkPair struct {
	first  string
	second string
}

func makeNetworkEdgeKey(beadA, beadB string, edgeType NetworkEdgeType) networkEdgeKey {
	if beadA > beadB {
		beadA, beadB = beadB, beadA
	}
	return networkEdgeKey{fromBead: beadA, toBead: beadB, edgeType: edgeType}
}

func makeNetworkPair(beadA, beadB string) networkPair {
	if beadA > beadB {
		beadA, beadB = beadB, beadA
	}
	return networkPair{first: beadA, second: beadB}
}

// NetworkNode represents a bead in the impact network.
type NetworkNode struct {
	BeadID       string              `json:"bead_id"`
	Title        string              `json:"title"`
	Status       string              `json:"status"`
	Priority     int                 `json:"priority"`
	Claimable    bool                `json:"claimable"`
	NotReady     bool                `json:"not_ready,omitempty"`
	Actions      *model.IssueActions `json:"actions,omitempty"`
	LastActivity time.Time           `json:"last_activity"`
	Degree       int                 `json:"degree"`       // Number of connections
	ClusterID    int                 `json:"cluster_id"`   // Cluster membership (-1 if none)
	CommitCount  int                 `json:"commit_count"` // Number of associated commits
	FileCount    int                 `json:"file_count"`   // Number of touched files
	Connectivity float64             `json:"connectivity"` // Ratio of edges to potential edges in cluster
}

// BeadCluster represents a group of tightly connected beads.
type BeadCluster struct {
	ClusterID            int      `json:"cluster_id"`
	BeadIDs              []string `json:"bead_ids"`
	Label                string   `json:"label"`                 // Auto-generated or user-provided label
	InternalEdges        int      `json:"internal_edges"`        // Edges within cluster
	ExternalEdges        int      `json:"external_edges"`        // Edges to other clusters
	InternalConnectivity float64  `json:"internal_connectivity"` // internal_edges / max_possible
	CentralBead          string   `json:"central_bead"`          // Bead with highest degree in cluster
	SharedFiles          []string `json:"shared_files"`          // Common files across cluster beads
	TotalCommits         int      `json:"total_commits"`         // Sum of commits across cluster
}

// ImpactNetwork represents the full network graph of bead relationships.
type ImpactNetwork struct {
	GeneratedAt time.Time               `json:"generated_at"`
	DataHash    string                  `json:"data_hash"`
	Nodes       map[string]*NetworkNode `json:"nodes"`
	Edges       []NetworkEdge           `json:"edges"`
	Clusters    []BeadCluster           `json:"clusters"`
	Stats       NetworkStats            `json:"stats"`
}

// NetworkStats provides aggregate statistics about the network.
type NetworkStats struct {
	TotalNodes     int     `json:"total_nodes"`
	TotalEdges     int     `json:"total_edges"`
	ClusterCount   int     `json:"cluster_count"`
	AvgDegree      float64 `json:"avg_degree"`
	MaxDegree      int     `json:"max_degree"`
	Density        float64 `json:"density"`         // edges / max_possible_edges
	IsolatedNodes  int     `json:"isolated_nodes"`  // Nodes with no connections
	LargestCluster int     `json:"largest_cluster"` // Size of largest cluster
	// BulkCommitsSkipped counts commits correlated with more than
	// bulkCommitBeadLimit beads; they add no shared-commit or shared-file edges.
	BulkCommitsSkipped int `json:"bulk_commits_skipped,omitempty"`
}

// bulkCommitBeadLimit is the most beads one commit may be correlated with and
// still link them to each other. A commit correlated with more, such as a
// tracker cleanup that rewrites hundreds of rows next to a small code change,
// says nothing about which of those beads belong together, while pairing all n
// of them costs n(n-1)/2 edges per edge type: about 1.3 million each for one
// 1,612-bead commit, which held the TUI for most of a minute (#224). Such a
// commit therefore adds no shared-commit edges, and the files it touched add no
// shared-file edges for beads that touched them only through it.
const bulkCommitBeadLimit = 64

// NetworkBuilder constructs an impact network from correlation data.
type NetworkBuilder struct {
	report      *HistoryReport
	fileIndex   *FileBeadIndex
	beadFiles   map[string]map[string]bool // beadID -> set of file paths
	beadCommits map[string]map[string]bool // beadID -> set of commit SHAs
	issues      []model.Issue
	issueIndex  map[string]model.Issue
}

// NewNetworkBuilder creates a new network builder from a history report.
func NewNetworkBuilder(report *HistoryReport) *NetworkBuilder {
	return NewNetworkBuilderWithIssues(report, nil)
}

// NewNetworkBuilderWithIssues creates a new network builder from a history report and issues.
func NewNetworkBuilderWithIssues(report *HistoryReport, issues []model.Issue) *NetworkBuilder {
	nb := &NetworkBuilder{
		report:      report,
		beadFiles:   make(map[string]map[string]bool),
		beadCommits: make(map[string]map[string]bool),
		issues:      issues,
	}

	if report != nil {
		nb.fileIndex = BuildFileIndex(report)
		nb.buildBeadMaps()
	}
	if len(issues) > 0 {
		nb.issueIndex = make(map[string]model.Issue, len(issues))
		for _, issue := range issues {
			if issue.ID == "" {
				continue
			}
			nb.issueIndex[issue.ID] = issue
		}
	}

	return nb
}

// buildBeadMaps creates reverse indexes from beads to their files/commits.
func (nb *NetworkBuilder) buildBeadMaps() {
	if nb.report == nil {
		return
	}

	for beadID, history := range nb.report.Histories {
		nb.beadFiles[beadID] = make(map[string]bool)
		nb.beadCommits[beadID] = make(map[string]bool)

		for _, commit := range history.Commits {
			nb.beadCommits[beadID][commit.SHA] = true
			for _, file := range commit.Files {
				nb.beadFiles[beadID][normalizePath(file.Path)] = true
			}
		}
	}
}

// Build constructs the full impact network.
func (nb *NetworkBuilder) Build() *ImpactNetwork {
	return nb.BuildAt(time.Now())
}

// BuildAt constructs the full impact network at a caller-owned reference
// instant. The instant is metadata only; graph contents come from the report.
// The zero instant is valid and is preserved.
func (nb *NetworkBuilder) BuildAt(now time.Time) *ImpactNetwork {
	network := &ImpactNetwork{
		GeneratedAt: now,
		Nodes:       make(map[string]*NetworkNode),
		Edges:       []NetworkEdge{},
		Clusters:    []BeadCluster{},
	}

	if nb.report == nil {
		return network
	}

	network.DataHash = nb.report.DataHash

	// Build nodes
	for beadID, history := range nb.report.Histories {
		// Get priority from somewhere (default to 2 if not available)
		priority := 2 // Default medium priority
		if issue, ok := nb.issueIndex[beadID]; ok {
			priority = issue.Priority
		}

		node := &NetworkNode{
			BeadID:      beadID,
			Title:       history.Title,
			Status:      history.Status,
			Priority:    priority,
			Degree:      0,
			ClusterID:   -1,
			CommitCount: len(history.Commits),
			FileCount:   len(nb.beadFiles[beadID]),
		}

		node.LastActivity = latestHistoryActivity(history)

		network.Nodes[beadID] = node
	}

	bulk := nb.bulkCommits(network)

	// Build edges from shared commits
	nb.addSharedCommitEdges(network, bulk)

	// Build edges from shared files
	nb.addSharedFileEdges(network, bulk)

	// Build edges from explicit blocking dependencies
	nb.addDependencyEdges(network)
	sort.Slice(network.Edges, func(i, j int) bool {
		if network.Edges[i].FromBead != network.Edges[j].FromBead {
			return network.Edges[i].FromBead < network.Edges[j].FromBead
		}
		if network.Edges[i].ToBead != network.Edges[j].ToBead {
			return network.Edges[i].ToBead < network.Edges[j].ToBead
		}
		return network.Edges[i].EdgeType < network.Edges[j].EdgeType
	})

	nb.recomputeNodeDegrees(network)

	// Detect clusters using connected components with edge weight threshold
	nb.detectClusters(network)

	// Calculate statistics
	nb.calculateStats(network)
	network.Stats.BulkCommitsSkipped = len(bulk)

	return network
}

// bulkCommits returns the commits correlated with more than
// bulkCommitBeadLimit distinct beads of the network, counting a bead whether
// its history lists the commit or the report's commit index does.
func (nb *NetworkBuilder) bulkCommits(network *ImpactNetwork) map[string]struct{} {
	members := make(map[string]map[string]struct{})
	add := func(sha, beadID string) {
		if _, ok := network.Nodes[beadID]; !ok {
			return
		}
		set := members[sha]
		if set == nil {
			set = make(map[string]struct{})
			members[sha] = set
		}
		set[beadID] = struct{}{}
	}
	for beadID, commits := range nb.beadCommits {
		for sha := range commits {
			add(sha, beadID)
		}
	}
	for sha, beadIDs := range nb.report.CommitIndex {
		for _, beadID := range beadIDs {
			add(sha, beadID)
		}
	}

	bulk := make(map[string]struct{})
	for sha, set := range members {
		if len(set) > bulkCommitBeadLimit {
			bulk[sha] = struct{}{}
		}
	}
	return bulk
}

// recomputeNodeDegrees resets and recounts every node's simple-graph Degree
// and Connectivity from the final edge list, deduplicating parallel typed edges
// between the same pair of beads via makeNetworkPair.
func (nb *NetworkBuilder) recomputeNodeDegrees(network *ImpactNetwork) {
	if network == nil {
		return
	}
	for _, node := range network.Nodes {
		node.Degree = 0
		node.Connectivity = 0
	}
	seenPairs := make(map[networkPair]struct{}, len(network.Edges))
	for _, edge := range network.Edges {
		if edge.FromBead == edge.ToBead {
			continue
		}
		nodeA, okA := network.Nodes[edge.FromBead]
		nodeB, okB := network.Nodes[edge.ToBead]
		if !okA || !okB {
			continue
		}
		pair := makeNetworkPair(edge.FromBead, edge.ToBead)
		if _, exists := seenPairs[pair]; exists {
			continue
		}
		seenPairs[pair] = struct{}{}
		nodeA.Degree++
		nodeB.Degree++
	}

	totalNodes := len(network.Nodes)
	if totalNodes > 1 {
		denom := float64(totalNodes - 1)
		for _, node := range network.Nodes {
			conn := float64(node.Degree) / denom
			if conn < 0 {
				conn = 0
			} else if conn > 1 {
				conn = 1
			}
			node.Connectivity = conn
		}
	}
}

func latestHistoryActivity(history BeadHistory) time.Time {
	var latest time.Time
	consider := func(timestamp time.Time) {
		if timestamp.After(latest) {
			latest = timestamp
		}
	}
	for _, milestone := range []*BeadEvent{
		history.Milestones.Created,
		history.Milestones.Claimed,
		history.Milestones.Closed,
		history.Milestones.Reopened,
	} {
		if milestone != nil {
			consider(milestone.Timestamp)
		}
	}
	for _, event := range history.Events {
		consider(event.Timestamp)
	}
	for _, commit := range history.Commits {
		consider(commit.Timestamp)
	}
	return latest
}

// addSharedCommitEdges adds edges for beads that share commits other than the
// bulk ones.
func (nb *NetworkBuilder) addSharedCommitEdges(network *ImpactNetwork, bulk map[string]struct{}) {
	// Build commit -> beads index
	commitToBeads := make(map[string][]string)
	for sha, beadIDs := range nb.report.CommitIndex {
		commitToBeads[sha] = beadIDs
	}

	// Track edges we've already added (to avoid duplicates)
	edgeSet := make(map[networkEdgeKey]struct{})
	edgeWeights := make(map[networkEdgeKey]int)
	edgeDetails := make(map[networkEdgeKey][]string)

	for sha, beadIDs := range commitToBeads {
		if len(beadIDs) < 2 {
			continue
		}
		if _, skip := bulk[sha]; skip {
			continue
		}

		// A malformed or hand-built CommitIndex may repeat a bead ID. Normalize
		// each membership list so a commit contributes once per distinct pair.
		uniqueBeads := uniqueSortedStrings(beadIDs)
		for i := 0; i < len(uniqueBeads); i++ {
			if _, ok := network.Nodes[uniqueBeads[i]]; !ok {
				continue
			}
			for j := i + 1; j < len(uniqueBeads); j++ {
				if _, ok := network.Nodes[uniqueBeads[j]]; !ok {
					continue
				}
				key := makeNetworkEdgeKey(uniqueBeads[i], uniqueBeads[j], EdgeSharedCommit)

				edgeWeights[key]++
				edgeSet[key] = struct{}{}
				edgeDetails[key] = append(edgeDetails[key], shortSHA(sha))
			}
		}
	}

	// Convert to edge list
	for _, key := range sortedNetworkEdgeKeys(edgeSet) {
		details := append([]string(nil), edgeDetails[key]...)
		sort.Strings(details)
		details = limitStrings(details, 5)
		network.Edges = append(network.Edges, NetworkEdge{
			FromBead: key.fromBead,
			ToBead:   key.toBead,
			EdgeType: key.edgeType,
			Weight:   edgeWeights[key],
			Details:  details,
		})
	}
}

// addSharedFileEdges adds edges for beads that touch the same files. A bead
// that touched a file only through bulk commits does not count for it.
func (nb *NetworkBuilder) addSharedFileEdges(network *ImpactNetwork, bulk map[string]struct{}) {
	// Track edges we've already added (to avoid duplicates and combine with commit edges)
	edgeSet := make(map[networkEdgeKey]struct{})
	edgeWeights := make(map[networkEdgeKey]int)
	edgeDetails := make(map[networkEdgeKey][]string)

	// For each file, find all beads that touched it
	for filePath, refs := range nb.fileIndex.FileToBeads {
		if len(bulk) > 0 {
			refs = refsOutsideBulkCommits(refs, bulk)
		}
		if len(refs) < 2 {
			continue
		}

		// Create edges between all pairs of beads touching this file
		for i := 0; i < len(refs); i++ {
			for j := i + 1; j < len(refs); j++ {
				if refs[i].BeadID == refs[j].BeadID {
					continue
				}
				key := makeNetworkEdgeKey(refs[i].BeadID, refs[j].BeadID, EdgeSharedFile)

				edgeWeights[key]++
				edgeSet[key] = struct{}{}
				edgeDetails[key] = append(edgeDetails[key], filePath)
			}
		}
	}

	// Convert to edge list
	for _, key := range sortedNetworkEdgeKeys(edgeSet) {
		details := append([]string(nil), edgeDetails[key]...)
		sort.Strings(details)
		details = limitStrings(details, 5)
		network.Edges = append(network.Edges, NetworkEdge{
			FromBead: key.fromBead,
			ToBead:   key.toBead,
			EdgeType: key.edgeType,
			Weight:   edgeWeights[key],
			Details:  details,
		})
	}
}

// refsOutsideBulkCommits returns, in order, the references that reach their
// file through at least one commit that is not bulk. A reference that carries
// no commit SHA is kept, since nothing ties it to a bulk commit. The input
// slice is shared with the file index and is not modified.
func refsOutsideBulkCommits(refs []BeadReference, bulk map[string]struct{}) []BeadReference {
	kept := make([]BeadReference, 0, len(refs))
	for _, ref := range refs {
		if len(ref.CommitSHAs) == 0 {
			kept = append(kept, ref)
			continue
		}
		for _, sha := range ref.CommitSHAs {
			if _, isBulk := bulk[sha]; !isBulk {
				kept = append(kept, ref)
				break
			}
		}
	}
	return kept
}

// addDependencyEdges adds edges for explicit blocking dependencies.
func (nb *NetworkBuilder) addDependencyEdges(network *ImpactNetwork) {
	if nb == nil || len(nb.issues) == 0 || network == nil {
		return
	}

	edgeSet := make(map[networkEdgeKey]struct{})
	edgeWeights := make(map[networkEdgeKey]int)
	edgeDetails := make(map[networkEdgeKey][]string)

	for _, issue := range nb.issues {
		fromID := issue.ID
		if fromID == "" {
			continue
		}
		if _, ok := network.Nodes[fromID]; !ok {
			continue
		}
		for _, dep := range issue.Dependencies {
			if dep == nil || !dep.Type.IsBlocking() {
				continue
			}
			toID := dep.DependsOnID
			if toID == "" || toID == fromID {
				continue
			}
			if _, ok := network.Nodes[toID]; !ok {
				continue
			}

			key := makeNetworkEdgeKey(fromID, toID, EdgeDependency)

			edgeWeights[key]++
			edgeSet[key] = struct{}{}
			edgeDetails[key] = append(edgeDetails[key], fromID+" -> "+toID)
		}
	}

	for _, key := range sortedNetworkEdgeKeys(edgeSet) {
		details := append([]string(nil), edgeDetails[key]...)
		sort.Strings(details)
		details = limitStrings(details, 5)
		network.Edges = append(network.Edges, NetworkEdge{
			FromBead: key.fromBead,
			ToBead:   key.toBead,
			EdgeType: key.edgeType,
			Weight:   edgeWeights[key],
			Details:  details,
		})
	}
}

func sortedNetworkEdgeKeys(edgeSet map[networkEdgeKey]struct{}) []networkEdgeKey {
	keys := make([]networkEdgeKey, 0, len(edgeSet))
	for key := range edgeSet {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].fromBead != keys[j].fromBead {
			return keys[i].fromBead < keys[j].fromBead
		}
		if keys[i].toBead != keys[j].toBead {
			return keys[i].toBead < keys[j].toBead
		}
		return keys[i].edgeType < keys[j].edgeType
	})
	return keys
}

func uniqueSortedStrings(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			set[value] = struct{}{}
		}
	}
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

// detectClusters uses connected components to find clusters of related beads.
// Considers strong shared-file/commit edges (weight >= minWeight) as well as
// explicit blocking dependency edges (EdgeDependency).
func (nb *NetworkBuilder) detectClusters(network *ImpactNetwork) {
	const minWeight = 2 // Minimum shared-file/commit edge weight for clustering

	// Build adjacency list with strong edges and explicit blocking dependencies
	adj := make(map[string][]string)
	for _, edge := range network.Edges {
		if edge.Weight >= minWeight || (edge.EdgeType == EdgeDependency && edge.Weight > 0) {
			adj[edge.FromBead] = append(adj[edge.FromBead], edge.ToBead)
			adj[edge.ToBead] = append(adj[edge.ToBead], edge.FromBead)
		}
	}

	// Find connected components using DFS
	visited := make(map[string]bool)
	clusterID := 0

	nodeIDs := make([]string, 0, len(network.Nodes))
	for beadID := range network.Nodes {
		nodeIDs = append(nodeIDs, beadID)
	}
	sort.Strings(nodeIDs)
	for beadID := range adj {
		sort.Strings(adj[beadID])
	}
	for _, beadID := range nodeIDs {
		if visited[beadID] {
			continue
		}
		if len(adj[beadID]) == 0 {
			// Isolated node - no strong connections
			continue
		}

		// DFS to find all nodes in this component
		component := []string{}
		stack := []string{beadID}

		for len(stack) > 0 {
			current := stack[len(stack)-1]
			stack = stack[:len(stack)-1]

			if visited[current] {
				continue
			}
			visited[current] = true
			component = append(component, current)

			for _, neighbor := range adj[current] {
				if !visited[neighbor] {
					stack = append(stack, neighbor)
				}
			}
		}

		// Only create cluster if it has multiple beads
		if len(component) >= 2 {
			sort.Strings(component)
			cluster := nb.buildCluster(clusterID, component, network)
			network.Clusters = append(network.Clusters, cluster)

			// Update node cluster IDs
			for _, bid := range component {
				if node, ok := network.Nodes[bid]; ok {
					node.ClusterID = clusterID
				}
			}

			clusterID++
		}
	}

	// Sort clusters by size (largest first)
	sort.Slice(network.Clusters, func(i, j int) bool {
		if len(network.Clusters[i].BeadIDs) != len(network.Clusters[j].BeadIDs) {
			return len(network.Clusters[i].BeadIDs) > len(network.Clusters[j].BeadIDs)
		}
		return network.Clusters[i].BeadIDs[0] < network.Clusters[j].BeadIDs[0]
	})

	// Re-number cluster IDs after sorting
	for i := range network.Clusters {
		oldID := network.Clusters[i].ClusterID
		network.Clusters[i].ClusterID = i
		for _, bid := range network.Clusters[i].BeadIDs {
			if node, ok := network.Nodes[bid]; ok && node.ClusterID == oldID {
				node.ClusterID = i
			}
		}
	}
}

// buildCluster creates a cluster from a set of bead IDs.
func (nb *NetworkBuilder) buildCluster(id int, beadIDs []string, network *ImpactNetwork) BeadCluster {
	cluster := BeadCluster{
		ClusterID:   id,
		BeadIDs:     beadIDs,
		SharedFiles: []string{},
	}

	// Create set of cluster beads for quick lookup
	clusterSet := make(map[string]bool)
	for _, bid := range beadIDs {
		clusterSet[bid] = true
	}

	// Count internal and external edges, tracking unique undirected internal pairs
	internalPairs := make(map[networkPair]struct{})
	internalNeighborSets := make(map[string]map[string]struct{}, len(beadIDs))
	for _, edge := range network.Edges {
		fromIn := clusterSet[edge.FromBead]
		toIn := clusterSet[edge.ToBead]

		if fromIn && toIn {
			cluster.InternalEdges++
			if edge.FromBead != edge.ToBead {
				internalPairs[makeNetworkPair(edge.FromBead, edge.ToBead)] = struct{}{}
				if internalNeighborSets[edge.FromBead] == nil {
					internalNeighborSets[edge.FromBead] = make(map[string]struct{})
				}
				if internalNeighborSets[edge.ToBead] == nil {
					internalNeighborSets[edge.ToBead] = make(map[string]struct{})
				}
				internalNeighborSets[edge.FromBead][edge.ToBead] = struct{}{}
				internalNeighborSets[edge.ToBead][edge.FromBead] = struct{}{}
			}
		} else if fromIn || toIn {
			cluster.ExternalEdges++
		}
	}

	// Calculate internal connectivity using unique undirected pairs (<= 1.0)
	n := len(beadIDs)
	potentialEdges := n * (n - 1) / 2
	if potentialEdges > 0 {
		cluster.InternalConnectivity = float64(len(internalPairs)) / float64(potentialEdges)
		if cluster.InternalConnectivity > 1.0 {
			cluster.InternalConnectivity = 1.0
		}
	}

	// Find central bead (highest unique neighbor degree within cluster)
	maxDegree := -1
	for _, bid := range beadIDs {
		if node, ok := network.Nodes[bid]; ok {
			internalDegree := len(internalNeighborSets[bid])
			if internalDegree > maxDegree || (internalDegree == maxDegree && (cluster.CentralBead == "" || bid < cluster.CentralBead)) {
				maxDegree = internalDegree
				cluster.CentralBead = bid
			}
			cluster.TotalCommits += node.CommitCount
		}
	}

	// Find shared files (files touched by multiple beads in cluster)
	fileCount := make(map[string]int)
	for _, bid := range beadIDs {
		for file := range nb.beadFiles[bid] {
			fileCount[file]++
		}
	}

	for file, count := range fileCount {
		if count >= 2 { // File touched by at least 2 beads in cluster
			cluster.SharedFiles = append(cluster.SharedFiles, file)
		}
	}
	sort.Strings(cluster.SharedFiles)

	// Generate label from common path prefix or central bead title
	cluster.Label = nb.generateClusterLabelForCluster(cluster.CentralBead, beadIDs, cluster.SharedFiles)

	return cluster
}

// generateClusterLabel creates a descriptive label for a cluster.
func (nb *NetworkBuilder) generateClusterLabel(beadIDs []string, sharedFiles []string) string {
	return nb.generateClusterLabelForCluster("", beadIDs, sharedFiles)
}

func (nb *NetworkBuilder) generateClusterLabelForCluster(centralBead string, beadIDs []string, sharedFiles []string) string {
	// Try to find common path prefix from shared files
	if len(sharedFiles) > 0 {
		prefix := commonPathPrefix(sharedFiles)
		if prefix != "" && len(prefix) > 2 {
			// Clean up trailing slashes
			if prefix[len(prefix)-1] == '/' {
				prefix = prefix[:len(prefix)-1]
			}
			return prefix
		}
	}

	// Fall back to central bead's title (or first bead's title), truncated
	fallbackID := centralBead
	if fallbackID == "" && len(beadIDs) > 0 {
		fallbackID = beadIDs[0]
	}
	if fallbackID != "" {
		if history, ok := nb.report.Histories[fallbackID]; ok {
			title := history.Title
			if len([]rune(title)) > 30 {
				title = string([]rune(title)[:27]) + "..."
			}
			return title
		}
	}

	return "cluster"
}

// commonPathPrefix finds the common directory prefix of a set of file paths.
func commonPathPrefix(files []string) string {
	if len(files) == 0 {
		return ""
	}
	if len(files) == 1 {
		// Return directory portion
		for i := len(files[0]) - 1; i >= 0; i-- {
			if files[0][i] == '/' {
				return files[0][:i+1]
			}
		}
		return ""
	}

	// Start with the directory portion of the first file
	prefix := ""
	for i := len(files[0]) - 1; i >= 0; i-- {
		if files[0][i] == '/' {
			prefix = files[0][:i+1]
			break
		}
	}

	if prefix == "" {
		return ""
	}

	for _, file := range files[1:] {
		for len(prefix) > 0 && !hasPrefix(file, prefix) {
			// Shorten prefix to previous directory boundary (excluding trailing /)
			// First, strip the trailing slash if present
			searchPrefix := prefix
			if len(searchPrefix) > 0 && searchPrefix[len(searchPrefix)-1] == '/' {
				searchPrefix = searchPrefix[:len(searchPrefix)-1]
			}
			// Find the previous slash
			found := false
			for i := len(searchPrefix) - 1; i >= 0; i-- {
				if searchPrefix[i] == '/' {
					prefix = searchPrefix[:i+1]
					found = true
					break
				}
			}
			if !found {
				prefix = ""
			}
		}
	}

	return prefix
}

// hasPrefix checks if str has the given prefix.
func hasPrefix(str, prefix string) bool {
	if len(prefix) > len(str) {
		return false
	}
	return str[:len(prefix)] == prefix
}

// calculateStats computes aggregate statistics for the network.
func (nb *NetworkBuilder) calculateStats(network *ImpactNetwork) {
	stats := &network.Stats
	stats.TotalNodes = len(network.Nodes)
	stats.TotalEdges = len(network.Edges)
	stats.ClusterCount = len(network.Clusters)

	// Calculate degree statistics
	totalDegree := 0
	for _, node := range network.Nodes {
		totalDegree += node.Degree
		if node.Degree > stats.MaxDegree {
			stats.MaxDegree = node.Degree
		}
		if node.Degree == 0 {
			stats.IsolatedNodes++
		}
	}

	if stats.TotalNodes > 0 {
		stats.AvgDegree = float64(totalDegree) / float64(stats.TotalNodes)
	}

	// Calculate density (unique undirected pairs / max_possible_edges, <= 1.0)
	if stats.TotalNodes > 1 {
		uniquePairs := make(map[networkPair]struct{}, len(network.Edges))
		for _, edge := range network.Edges {
			if edge.FromBead == edge.ToBead {
				continue
			}
			_, okA := network.Nodes[edge.FromBead]
			_, okB := network.Nodes[edge.ToBead]
			if okA && okB {
				uniquePairs[makeNetworkPair(edge.FromBead, edge.ToBead)] = struct{}{}
			}
		}
		maxEdges := stats.TotalNodes * (stats.TotalNodes - 1) / 2
		stats.Density = float64(len(uniquePairs)) / float64(maxEdges)
		if stats.Density > 1.0 {
			stats.Density = 1.0
		}
	}

	// Find largest cluster
	for _, cluster := range network.Clusters {
		if len(cluster.BeadIDs) > stats.LargestCluster {
			stats.LargestCluster = len(cluster.BeadIDs)
		}
	}
}

// GetSubNetwork returns a subnetwork centered on a specific bead with given depth.
func (network *ImpactNetwork) GetSubNetwork(beadID string, depth int) *ImpactNetwork {
	if depth < 1 {
		depth = 1
	}
	if depth > 3 {
		depth = 3 // Cap depth to avoid huge subnetworks
	}

	// BFS to find all beads within depth
	visited := make(map[string]bool)
	queue := []struct {
		bead  string
		level int
	}{{beadID, 0}}

	beadSet := make(map[string]bool)

	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]

		if visited[current.bead] {
			continue
		}
		visited[current.bead] = true
		beadSet[current.bead] = true

		if current.level >= depth {
			continue
		}

		// Find neighbors
		for _, edge := range network.Edges {
			if edge.FromBead == current.bead && !visited[edge.ToBead] {
				queue = append(queue, struct {
					bead  string
					level int
				}{edge.ToBead, current.level + 1})
			}
			if edge.ToBead == current.bead && !visited[edge.FromBead] {
				queue = append(queue, struct {
					bead  string
					level int
				}{edge.FromBead, current.level + 1})
			}
		}
	}

	// Build subnetwork
	subNetwork := &ImpactNetwork{
		GeneratedAt: network.GeneratedAt,
		DataHash:    network.DataHash,
		Nodes:       make(map[string]*NetworkNode),
		Edges:       []NetworkEdge{},
		Clusters:    []BeadCluster{},
	}

	// Copy relevant nodes
	for bid := range beadSet {
		if node, ok := network.Nodes[bid]; ok {
			nodeCopy := *node
			subNetwork.Nodes[bid] = &nodeCopy
		}
	}

	// Copy relevant edges
	for _, edge := range network.Edges {
		if beadSet[edge.FromBead] && beadSet[edge.ToBead] {
			subNetwork.Edges = append(subNetwork.Edges, edge)
		}
	}

	// Recalculate simple-graph degrees, connectivity, and stats for subnetwork
	nb := &NetworkBuilder{report: nil}
	nb.recomputeNodeDegrees(subNetwork)
	nb.calculateStats(subNetwork)
	// The copied edges were built without the bulk commits; say so here too.
	subNetwork.Stats.BulkCommitsSkipped = network.Stats.BulkCommitsSkipped

	return subNetwork
}

// ImpactNetworkResult is the robot command output structure.
type ImpactNetworkResult struct {
	GeneratedAt  time.Time      `json:"generated_at"`
	DataHash     string         `json:"data_hash"`
	BeadID       string         `json:"bead_id,omitempty"` // Set if queried for specific bead
	Depth        int            `json:"depth,omitempty"`   // Set if using subnetwork
	Network      *ImpactNetwork `json:"network,omitempty"` // Full or sub network
	Stats        NetworkStats   `json:"stats"`
	TopClusters  []BeadCluster  `json:"top_clusters,omitempty"`  // Top 5 clusters
	TopConnected []NetworkNode  `json:"top_connected,omitempty"` // Top 10 most connected beads
}

// ToResult converts the network to a robot command result.
func (network *ImpactNetwork) ToResult(beadID string, depth int) *ImpactNetworkResult {
	result := &ImpactNetworkResult{
		GeneratedAt: network.GeneratedAt,
		DataHash:    network.DataHash,
		BeadID:      beadID,
		Depth:       depth,
		Stats:       network.Stats,
	}

	// If specific bead requested, return subnetwork
	if beadID != "" {
		result.Network = network.GetSubNetwork(beadID, depth)
		result.Stats = result.Network.Stats
	} else {
		result.Network = network
	}

	// Top 5 clusters (always from full network for context)
	clusterLimit := 5
	if len(network.Clusters) < clusterLimit {
		clusterLimit = len(network.Clusters)
	}
	result.TopClusters = network.Clusters[:clusterLimit]

	// Top 10 most connected beads (from subnetwork if beadID specified, else full network)
	sourceNodes := network.Nodes
	if beadID != "" && result.Network != nil {
		sourceNodes = result.Network.Nodes
	}
	nodes := make([]NetworkNode, 0, len(sourceNodes))
	for _, node := range sourceNodes {
		nodes = append(nodes, *node)
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Degree != nodes[j].Degree {
			return nodes[i].Degree > nodes[j].Degree
		}
		return nodes[i].BeadID < nodes[j].BeadID
	})

	nodeLimit := 10
	if len(nodes) < nodeLimit {
		nodeLimit = len(nodes)
	}
	result.TopConnected = nodes[:nodeLimit]

	return result
}

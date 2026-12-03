// Package ui provides the history view for displaying bead-to-commit correlations.
package ui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/cass"
	"github.com/Dicklesworthstone/beads_viewer/pkg/correlation"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// historyFocus tracks which pane has focus in the history view
type historyFocus int

const (
	historyFocusList     historyFocus = iota // Left pane (beads or commits)
	historyFocusTimeline                     // Timeline pane for 4-pane layout
	historyFocusMiddle                       // Middle pane for 3/4-pane layout (bv-xrfh)
	historyFocusDetail                       // Right pane (details)
)

// historyLayout tracks the responsive layout mode (bv-xrfh)
type historyLayout int

const (
	layoutNarrow   historyLayout = iota // < 100 cols: two-pane optimized
	layoutStandard                      // 100-150 cols: three-pane standard
	layoutWide                          // > 150 cols: three-pane with timeline
)

// Layout breakpoints (bv-xrfh)
const (
	layoutBreakpointStandard = 100 // Width to switch to 3-pane
	layoutBreakpointWide     = 150 // Width to switch to wide mode
)

// historyViewMode tracks bead-centric vs git-centric view (bv-tl3n)
type historyViewMode int

const (
	historyModeBead     historyViewMode = iota // Default: beads on left, commits for selected bead
	historyModeGit                             // Git mode: commits on left, related beads for selected commit
	historyModeOrphans                         // Orphans mode: suspicious unlinked commits with probable beads (W29-3)
	historyModeHotspots                        // Hotspots mode: ranked code hotspots & co-change intelligence (W35-5)
)

// CommitListEntry represents a commit in git-centric mode (bv-tl3n)
type CommitListEntry struct {
	SHA       string
	ShortSHA  string
	Message   string
	Author    string
	Timestamp string
	FileCount int
	BeadIDs   []string // Beads related to this commit
}

// historySearchMode tracks what type of search is active (bv-nkrj)
type historySearchMode int

const (
	searchModeOff    historySearchMode = iota // No search active
	searchModeAll                             // Search across all fields
	searchModeCommit                          // Search commit messages only
	searchModeSHA                             // Search by SHA prefix
	searchModeBead                            // Search bead ID/title
	searchModeAuthor                          // Search by author
)

// TimelineEntryType categorizes timeline entries (bv-1x6o)
type timelineEntryType int

const (
	timelineEntryEvent   timelineEntryType = iota // Lifecycle event (created, claimed, closed)
	timelineEntryCommit                           // Code commit
	timelineEntrySession                          // Cass coding session (bv-pr1l)
)

// TimelineEntry represents a single entry in the timeline visualization (bv-1x6o)
type TimelineEntry struct {
	Timestamp  time.Time
	EntryType  timelineEntryType
	Label      string  // Event type name or commit SHA
	Detail     string  // Full message or event detail
	Confidence float64 // For commits: correlation confidence (0-1)
	EventType  string  // For events: "created", "claimed", "closed", etc.

	// Session fields (bv-pr1l)
	SessionAgent        string  // For sessions: "claude", "cursor", etc.
	SessionMessageCount int     // For sessions: number of messages in session
	SessionPath         string  // For sessions: path to session file
	SessionScore        float64 // For sessions: correlation score
}

// FileTreeNode represents a node in the file tree (bv-190l)
type FileTreeNode struct {
	Name        string          // File or directory name
	Path        string          // Full path
	IsDir       bool            // True if directory
	Children    []*FileTreeNode // Child nodes (for directories)
	ChangeCount int             // Number of commits touching this path
	Expanded    bool            // True if directory is expanded
	Level       int             // Nesting depth for indentation
}

// HistoryModel represents the TUI view for bead history and code correlations
type HistoryModel struct {
	// Data
	report    *correlation.HistoryReport
	histories []correlation.BeadHistory // Filtered and sorted list
	beadIDs   []string                  // Sorted bead IDs for navigation

	// Navigation state
	selectedBead   int // Index into beadIDs
	selectedCommit int // Index into selected bead's commits
	scrollOffset   int // For scrolling the bead list
	focused        historyFocus

	// Git-centric mode state (bv-tl3n)
	viewMode            historyViewMode
	commitList          []CommitListEntry // Filtered commits sorted by recency
	totalCommitCount    int               // True unfiltered unique commit count across report
	selectedGitCommit   int               // Index into commitList
	selectedRelatedBead int               // Index into selected commit's BeadIDs
	gitScrollOffset     int               // For scrolling the commit list

	// Three-pane middle panel scroll state (bv-xrfh)
	middleScrollOffset int // Scroll offset for middle pane content

	// Timeline panel state (bv-1x6o)
	timelineScrollOffset int // Scroll offset for timeline panel

	// Filters
	authorFilter  string  // Filter by author (empty = all)
	minConfidence float64 // Minimum confidence threshold (0-1)

	// Search state (bv-nkrj)
	searchInput     textinput.Model   // Text input for search query
	searchMode      historySearchMode // Current search mode
	searchActive    bool              // Whether search input is focused
	lastSearchQuery string            // Cache for detecting query changes
	filteredCommits []CommitListEntry // Filtered commit list for git mode

	// Display state
	width  int
	height int
	theme  Theme

	// Expanded state tracking
	expandedBeads map[string]bool // Track which beads have commits expanded

	// File tree state (bv-190l)
	showFileTree        bool                                     // Whether file tree panel is visible
	fileTree            []*FileTreeNode                          // Root-level nodes of the file tree
	flatFileList        []*FileTreeNode                          // Flattened visible nodes for navigation
	selectedFileIdx     int                                      // Index in flatFileList
	fileTreeScroll      int                                      // Scroll offset for file tree
	fileFilter          string                                   // Current file filter (empty = no filter)
	fileTreeFocus       bool                                     // True when file tree has focus
	fileLookup          *correlation.FileLookup                  // Prebuilt file-to-bead reverse index for hotspots & related work
	hotspots            []correlation.FileHotspot                // Ranked code hotspots for Hotspots leaderboard mode (W35-5)
	selectedHotspot     int                                      // Selected index in filteredHotspots()
	selectedHotspotBead int                                      // Selected linked bead cursor within the selected hotspot (W42-4)
	hotspotScrollOffset int                                      // Scroll offset in Hotspots mode
	hotspotOpenCounts   map[string]int                           // Normalized file path -> active bead count
	hotspotTotalCounts  map[string]int                           // Normalized file path -> total bead count
	relatedCache        map[string][]correlation.RelatedWorkBead // Memoized related beads per bead ID
	clusterPeersByBead  map[string][]string                      // ImpactNetwork cluster peers per bead ID (W29-3)

	// Orphan commits audit mode state (W29-3)
	orphans               []correlation.OrphanCandidate
	orphanRatio           float64
	selectedOrphan        int
	orphanScrollOffset    int
	selectedOrphanProbIdx int
	prevNonOrphanMode     historyViewMode

	// Temporal causality & wait-time analysis state (W30-2)
	causalityCache map[string]*correlation.CausalityResult
	showCausality  bool

	// Cass session integration state (bv-pr1l)
	sessionCache map[string][]cass.ScoredResult // Cached sessions per bead ID
	cassLookup   func(string) []cass.ScoredResult

	// View mode transition state (bv-kvlx)
	modeChangedAt time.Time // Timestamp of last mode toggle for transition animation

	// Timeline pane override (bv-1x6o). The pane is shown by default at
	// >= layoutBreakpointWide columns; pressing t pins it on or off.
	timelinePinned  bool // true once the user toggled explicitly
	timelineVisible bool // the pinned value; ignored until timelinePinned

	// Optional reference clock for relative/timeline timestamps (e.g. --as-of).
	referenceNow time.Time
	// Optional active issues for dependency-aware cluster peer detection (W37-6).
	issues []model.Issue
}

// SetIssues attaches current scoped issues so cluster peer detection includes
// dependency links (matching --robot-impact-network and Static Pages history.json).
func (h *HistoryModel) SetIssues(issues []model.Issue) {
	if len(issues) == 0 {
		h.issues = nil
	} else {
		h.issues = append([]model.Issue(nil), issues...)
	}
	if h.report != nil {
		h.refreshFileIntelligence()
	}
}

// SetReportAndIssues atomically updates both scoped issues and the history report
// so refreshFileIntelligence runs once per refresh rather than twice (P30-11).
func (h *HistoryModel) SetReportAndIssues(report *correlation.HistoryReport, issues []model.Issue) {
	if len(issues) == 0 {
		h.issues = nil
	} else {
		h.issues = append([]model.Issue(nil), issues...)
	}
	h.SetReport(report)
}

// SetReferenceTime sets an optional reference clock for relative/timeline timestamps (e.g. --as-of).
func (h *HistoryModel) SetReferenceTime(now time.Time) {
	if !h.referenceNow.Equal(now) {
		h.referenceNow = now
		h.relatedCache = nil
		h.causalityCache = nil
	}
}

func (h *HistoryModel) refreshFileIntelligence() {
	h.relatedCache = nil
	h.clusterPeersByBead = nil
	h.causalityCache = nil
	if h.report == nil || len(h.report.Histories) == 0 {
		h.fileLookup = nil
		h.hotspots = nil
		h.selectedHotspot = 0
		h.selectedHotspotBead = 0
		h.hotspotScrollOffset = 0
		h.hotspotOpenCounts = nil
		h.hotspotTotalCounts = nil
		return
	}
	h.fileLookup = correlation.NewFileLookup(h.report)
	hotspots := h.fileLookup.GetHotspots(0)
	sort.Slice(hotspots, func(i, j int) bool {
		if hotspots[i].OpenBeads != hotspots[j].OpenBeads {
			return hotspots[i].OpenBeads > hotspots[j].OpenBeads
		}
		if hotspots[i].TotalBeads != hotspots[j].TotalBeads {
			return hotspots[i].TotalBeads > hotspots[j].TotalBeads
		}
		return hotspots[i].FilePath < hotspots[j].FilePath
	})
	h.hotspots = hotspots
	h.clampHotspotSelection()
	h.hotspotOpenCounts = make(map[string]int, len(hotspots))
	h.hotspotTotalCounts = make(map[string]int, len(hotspots))
	for _, hs := range hotspots {
		cleanPath := strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(hs.FilePath, "\\", "/"), "./"), "/")
		h.hotspotOpenCounts[cleanPath] = hs.OpenBeads
		h.hotspotTotalCounts[cleanPath] = hs.TotalBeads
	}
	var netBuilder *correlation.NetworkBuilder
	if len(h.issues) > 0 {
		netBuilder = correlation.NewNetworkBuilderWithIssues(h.report, h.issues)
	} else {
		netBuilder = correlation.NewNetworkBuilder(h.report)
	}
	if net := netBuilder.BuildAt(h.effectiveNow()); net != nil && len(net.Clusters) > 0 {
		peersByBead := make(map[string][]string)
		for _, cl := range net.Clusters {
			if len(cl.BeadIDs) < 2 {
				continue
			}
			for _, id := range cl.BeadIDs {
				var peers []string
				for _, other := range cl.BeadIDs {
					if other != id {
						peers = append(peers, other)
					}
				}
				if len(peers) > 0 {
					peersByBead[id] = peers
				}
			}
		}
		if len(peersByBead) > 0 {
			h.clusterPeersByBead = peersByBead
		}
	}
}

// SetOrphans stores detected suspicious unlinked commits for Orphans Audit mode (W29-3).
func (h *HistoryModel) SetOrphans(orphans []correlation.OrphanCandidate, ratio float64) {
	h.orphans = append([]correlation.OrphanCandidate(nil), orphans...)
	h.orphanRatio = ratio
	h.clampOrphanSelection()
}

// orphansVisibleRows returns the exact number of list rows rendered in the Orphans left pane (P16A-8).
func (h *HistoryModel) orphansVisibleRows(panelHeight int) int {
	return max(1, panelHeight-5)
}

// filteredOrphans returns orphans filtered by active searchInput and authorFilter (P16A-8).
func (h *HistoryModel) filteredOrphans() []correlation.OrphanCandidate {
	if len(h.orphans) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(h.searchInput.Value()))
	af := strings.TrimSpace(h.authorFilter)
	if q == "" && af == "" {
		return h.orphans
	}
	out := make([]correlation.OrphanCandidate, 0, len(h.orphans))
	for _, o := range h.orphans {
		if af != "" && !strings.EqualFold(strings.TrimSpace(o.Author), af) {
			continue
		}
		if q != "" {
			matched := strings.Contains(strings.ToLower(o.SHA), q) ||
				strings.Contains(strings.ToLower(o.ShortSHA), q) ||
				strings.Contains(strings.ToLower(o.Message), q) ||
				strings.Contains(strings.ToLower(o.Author), q)
			if !matched {
				for _, f := range o.Files {
					if strings.Contains(strings.ToLower(f), q) {
						matched = true
						break
					}
				}
			}
			if !matched {
				for _, pb := range o.ProbableBeads {
					if strings.Contains(strings.ToLower(pb.BeadID), q) || strings.Contains(strings.ToLower(pb.BeadTitle), q) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, o)
	}
	return out
}

func (h *HistoryModel) clampOrphanSelection() {
	list := h.filteredOrphans()
	if len(list) == 0 {
		h.selectedOrphan = 0
		h.orphanScrollOffset = 0
		h.selectedOrphanProbIdx = 0
		return
	}
	if h.selectedOrphan < 0 {
		h.selectedOrphan = 0
	}
	if h.selectedOrphan >= len(list) {
		h.selectedOrphan = len(list) - 1
	}
	if h.orphanScrollOffset > h.selectedOrphan {
		h.orphanScrollOffset = h.selectedOrphan
	}
	vis := h.orphansVisibleRows(h.currentPanelHeight())
	if h.selectedOrphan >= h.orphanScrollOffset+vis {
		h.orphanScrollOffset = h.selectedOrphan - vis + 1
	}
	if h.orphanScrollOffset < 0 {
		h.orphanScrollOffset = 0
	}
	h.clampSelectedOrphanProb()
}

// IsOrphansMode returns true when History View is in Orphans Audit mode.
func (h *HistoryModel) IsOrphansMode() bool {
	return h.viewMode == historyModeOrphans
}

// ToggleOrphansMode switches between Orphans Audit mode and the previous Bead/Git mode.
func (h *HistoryModel) ToggleOrphansMode() {
	if h.viewMode == historyModeOrphans {
		if h.prevNonOrphanMode == historyModeGit {
			h.viewMode = historyModeGit
		} else {
			h.viewMode = historyModeBead
		}
		h.applySearchFilter()
	} else {
		if h.viewMode == historyModeBead || h.viewMode == historyModeGit {
			h.prevNonOrphanMode = h.viewMode
		}
		h.viewMode = historyModeOrphans
		h.fileTreeFocus = false
		h.clampOrphanSelection()
	}
	h.modeChangedAt = time.Now()
}

// IsHotspotsMode returns true when History View is in Code Hotspots & Co-Change mode (W35-5).
func (h *HistoryModel) IsHotspotsMode() bool {
	return h.viewMode == historyModeHotspots
}

// HotspotCount returns the total number of indexed code hotspot files.
func (h *HistoryModel) HotspotCount() int {
	return len(h.hotspots)
}

func (h *HistoryModel) hotspotsVisibleRows(panelHeight int) int {
	return max(1, panelHeight-4)
}

func (h *HistoryModel) filteredHotspots() []correlation.FileHotspot {
	if len(h.hotspots) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(h.searchInput.Value()))
	if q == "" {
		return h.hotspots
	}
	out := make([]correlation.FileHotspot, 0, len(h.hotspots))
	for _, hs := range h.hotspots {
		if strings.Contains(strings.ToLower(hs.FilePath), q) {
			out = append(out, hs)
		}
	}
	return out
}

func (h *HistoryModel) clampHotspotSelection() {
	list := h.filteredHotspots()
	if len(list) == 0 {
		h.selectedHotspot = 0
		h.selectedHotspotBead = 0
		h.hotspotScrollOffset = 0
		return
	}
	if h.selectedHotspot < 0 {
		h.selectedHotspot = 0
	}
	if h.selectedHotspot >= len(list) {
		h.selectedHotspot = len(list) - 1
	}
	if h.hotspotScrollOffset > h.selectedHotspot {
		h.hotspotScrollOffset = h.selectedHotspot
	}
	vis := h.hotspotsVisibleRows(h.currentPanelHeight())
	if h.selectedHotspot >= h.hotspotScrollOffset+vis {
		h.hotspotScrollOffset = h.selectedHotspot - vis + 1
	}
	if h.hotspotScrollOffset < 0 {
		h.hotspotScrollOffset = 0
	}
	h.clampHotspotBeadSelection()
}

func (h *HistoryModel) hotspotSelectableBeads() (beads []correlation.BeadReference, isOpen bool) {
	hs := h.SelectedHotspot()
	if hs == nil || h.fileLookup == nil {
		return nil, false
	}
	res := h.fileLookup.LookupByFile(hs.FilePath)
	if res == nil {
		return nil, false
	}
	if len(res.OpenBeads) > 0 {
		return res.OpenBeads, true
	}
	if len(res.ClosedBeads) > 0 {
		return res.ClosedBeads, false
	}
	return nil, false
}

func (h *HistoryModel) clampHotspotBeadSelection() {
	beads, _ := h.hotspotSelectableBeads()
	if len(beads) == 0 || h.selectedHotspotBead < 0 {
		h.selectedHotspotBead = 0
		return
	}
	if h.selectedHotspotBead >= len(beads) {
		h.selectedHotspotBead = len(beads) - 1
	}
}

// NextHotspotBead advances the selected linked bead cursor for the active hotspot file (W42-4).
func (h *HistoryModel) NextHotspotBead() {
	beads, _ := h.hotspotSelectableBeads()
	if len(beads) == 0 {
		h.selectedHotspotBead = 0
		return
	}
	if h.selectedHotspotBead < 0 {
		h.selectedHotspotBead = 0
	}
	if h.selectedHotspotBead < len(beads)-1 {
		h.selectedHotspotBead++
	} else {
		h.selectedHotspotBead = len(beads) - 1
	}
}

// PrevHotspotBead moves the selected linked bead cursor up for the active hotspot file (W42-4).
func (h *HistoryModel) PrevHotspotBead() {
	beads, _ := h.hotspotSelectableBeads()
	if len(beads) == 0 {
		h.selectedHotspotBead = 0
		return
	}
	if h.selectedHotspotBead >= len(beads) {
		h.selectedHotspotBead = len(beads) - 1
	}
	if h.selectedHotspotBead > 0 {
		h.selectedHotspotBead--
	} else {
		h.selectedHotspotBead = 0
	}
}

// SelectedHotspotBeadID returns the currently selected open (or fallback closed) bead for the active hotspot (W42-4).
func (h *HistoryModel) SelectedHotspotBeadID() string {
	beads, _ := h.hotspotSelectableBeads()
	if len(beads) == 0 {
		return ""
	}
	idx := h.selectedHotspotBead
	if idx < 0 {
		idx = 0
	}
	if idx >= len(beads) {
		idx = len(beads) - 1
	}
	return beads[idx].BeadID
}

// ToggleHotspotsMode switches between Code Hotspots mode and the previous Bead/Git mode (W35-5).
func (h *HistoryModel) ToggleHotspotsMode() {
	if h.viewMode == historyModeHotspots {
		if h.prevNonOrphanMode == historyModeGit {
			h.viewMode = historyModeGit
		} else {
			h.viewMode = historyModeBead
		}
		h.applySearchFilter()
	} else {
		if h.viewMode == historyModeBead || h.viewMode == historyModeGit {
			h.prevNonOrphanMode = h.viewMode
		}
		h.viewMode = historyModeHotspots
		h.fileTreeFocus = false
		h.selectedHotspotBead = 0
		h.clampHotspotSelection()
	}
	h.modeChangedAt = time.Now()
}

// SelectedHotspot returns the currently highlighted code hotspot file, or nil.
func (h *HistoryModel) SelectedHotspot() *correlation.FileHotspot {
	list := h.filteredHotspots()
	if len(list) == 0 || h.selectedHotspot < 0 || h.selectedHotspot >= len(list) {
		return nil
	}
	hs := list[h.selectedHotspot]
	return &hs
}

// SelectedHotspotPrimaryBeadID returns the currently selected open (or recent closed) bead linked to the selected hotspot.
func (h *HistoryModel) SelectedHotspotPrimaryBeadID() string {
	return h.SelectedHotspotBeadID()
}

// ApplyHotspotFileFilter filters History Bead view to the currently selected hotspot file and returns its path.
func (h *HistoryModel) ApplyHotspotFileFilter() string {
	hs := h.SelectedHotspot()
	if hs == nil || hs.FilePath == "" {
		return ""
	}
	h.fileFilter = hs.FilePath
	h.viewMode = historyModeBead
	// Clear any filename search query typed while browsing Hotspots so Bead mode
	// doesn't immediately filter to 0 matches (Pass 2 Audit #4).
	h.searchActive = false
	h.searchInput.Blur()
	h.searchInput.SetValue("")
	h.searchMode = searchModeOff
	h.lastSearchQuery = ""
	h.selectedBead = 0
	h.selectedCommit = 0
	h.scrollOffset = 0
	h.applySearchFilter()
	h.clampMainFocusToPaneCount()
	h.modeChangedAt = time.Now()
	return hs.FilePath
}

// OrphanCount returns the number of suspicious unlinked orphan commits loaded.
func (h *HistoryModel) OrphanCount() int {
	return len(h.orphans)
}

// SelectedOrphan returns the currently highlighted orphan commit, or nil.
func (h *HistoryModel) SelectedOrphan() *correlation.OrphanCandidate {
	list := h.filteredOrphans()
	if len(list) == 0 {
		return nil
	}
	idx := h.selectedOrphan
	if idx < 0 || idx >= len(list) {
		return nil
	}
	o := list[idx]
	return &o
}

// SelectedOrphanProbableBead returns the currently highlighted probable bead for the selected orphan.
func (h *HistoryModel) SelectedOrphanProbableBead() *correlation.ProbableBead {
	orph := h.SelectedOrphan()
	if orph == nil || len(orph.ProbableBeads) == 0 {
		return nil
	}
	idx := h.selectedOrphanProbIdx
	if idx < 0 || idx >= len(orph.ProbableBeads) {
		idx = 0
	}
	return &orph.ProbableBeads[idx]
}

// NextOrphanProbableBead advances the probable bead cursor for the selected orphan.
func (h *HistoryModel) NextOrphanProbableBead() {
	orph := h.SelectedOrphan()
	if orph == nil || len(orph.ProbableBeads) <= 1 {
		return
	}
	if h.selectedOrphanProbIdx < len(orph.ProbableBeads)-1 {
		h.selectedOrphanProbIdx++
	}
}

// PrevOrphanProbableBead moves the probable bead cursor up for the selected orphan.
func (h *HistoryModel) PrevOrphanProbableBead() {
	if h.selectedOrphanProbIdx > 0 {
		h.selectedOrphanProbIdx--
	}
}

func (h *HistoryModel) clampSelectedOrphanProb() {
	orph := h.SelectedOrphan()
	if orph == nil || len(orph.ProbableBeads) == 0 {
		h.selectedOrphanProbIdx = 0
		return
	}
	if h.selectedOrphanProbIdx < 0 {
		h.selectedOrphanProbIdx = 0
	}
	if h.selectedOrphanProbIdx >= len(orph.ProbableBeads) {
		h.selectedOrphanProbIdx = len(orph.ProbableBeads) - 1
	}
}

func (h *HistoryModel) relatedBeadsFor(beadID string) []correlation.RelatedWorkBead {
	if h.report == nil || beadID == "" {
		return nil
	}
	if cached, ok := h.relatedCache[beadID]; ok {
		return cached
	}
	if h.fileLookup == nil {
		h.refreshFileIntelligence()
	}
	res := h.report.FindRelatedWorkAt(beadID, correlation.RelatedWorkOptions{
		MinRelevance:  20,
		MaxResults:    4,
		IncludeClosed: true,
		FileLookup:    h.fileLookup,
	}, h.effectiveNow())
	if res == nil {
		return nil
	}
	byID := make(map[string]correlation.RelatedWorkBead)
	add := func(items []correlation.RelatedWorkBead) {
		for _, item := range items {
			if item.BeadID == "" || item.BeadID == beadID {
				continue
			}
			if prev, ok := byID[item.BeadID]; !ok || item.Relevance > prev.Relevance {
				byID[item.BeadID] = item
			}
		}
	}
	add(res.CommitOverlap)
	add(res.FileOverlap)
	out := make([]correlation.RelatedWorkBead, 0, len(byID))
	for _, item := range byID {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Relevance != out[j].Relevance {
			return out[i].Relevance > out[j].Relevance
		}
		return out[i].BeadID < out[j].BeadID
	})
	if len(out) > 3 {
		out = out[:3]
	}
	if h.relatedCache == nil {
		h.relatedCache = make(map[string][]correlation.RelatedWorkBead)
	}
	h.relatedCache[beadID] = out
	return out
}

func (h *HistoryModel) effectiveNow() time.Time {
	if !h.referenceNow.IsZero() {
		return h.referenceNow
	}
	return time.Now()
}

// TimelineAvailable reports whether the timeline pane can be shown at all:
// bead mode (git mode has no per-bead timeline) at a width that fits three
// or more panes.
func (h *HistoryModel) TimelineAvailable() bool {
	return h.viewMode == historyModeBead && h.determineLayout() != layoutNarrow
}

// TimelineVisible reports whether the timeline pane is currently shown: the
// explicit toggle wins, otherwise the width rule applies.
func (h *HistoryModel) TimelineVisible() bool {
	if !h.TimelineAvailable() {
		return false
	}
	if h.timelinePinned {
		return h.timelineVisible
	}
	return h.determineLayout() == layoutWide
}

// ToggleTimeline flips the timeline pane and returns the new visibility.
// When the pane is unavailable it stays hidden and false is returned.
func (h *HistoryModel) ToggleTimeline() bool {
	if !h.TimelineAvailable() {
		return false
	}
	h.timelineVisible = !h.TimelineVisible()
	h.timelinePinned = true
	if !h.timelineVisible && h.focused == historyFocusTimeline {
		h.focused = historyFocusList
	}
	return h.timelineVisible
}

// NewHistoryModel creates a new history view from a correlation report
func NewHistoryModel(report *correlation.HistoryReport, theme Theme) HistoryModel {
	// Initialize search input (bv-nkrj)
	ti := textinput.New()
	ti.Placeholder = "Search commits, beads, authors..."
	ti.CharLimit = 100
	ti.Width = 40

	h := HistoryModel{
		report:        report,
		theme:         theme,
		focused:       historyFocusList,
		minConfidence: 0.0, // Show all by default
		expandedBeads: make(map[string]bool),
		searchInput:   ti,
		searchMode:    searchModeOff,
		sessionCache:  make(map[string][]cass.ScoredResult), // bv-pr1l
	}
	h.refreshFileIntelligence()
	h.rebuildFilteredList()
	return h
}

// SetReport updates the history data
func (h *HistoryModel) SetReport(report *correlation.HistoryReport) {
	selectedBeadID := h.SelectedBeadID()
	selectedBeadCommitSHA := ""
	if selected := h.SelectedCommit(); selected != nil {
		selectedBeadCommitSHA = selected.SHA
	}
	selectedGitSHA := ""
	selectedRelatedBead := ""
	if selected := h.SelectedGitCommit(); selected != nil {
		selectedGitSHA = selected.SHA
		selectedRelatedBead = h.SelectedRelatedBeadID()
	}
	expandedPaths := make(map[string]bool)
	var rememberExpansion func([]*FileTreeNode)
	rememberExpansion = func(nodes []*FileTreeNode) {
		for _, node := range nodes {
			if node.Expanded {
				expandedPaths[node.Path] = true
			}
			rememberExpansion(node.Children)
		}
	}
	rememberExpansion(h.fileTree)
	hadFileTree := h.fileTree != nil
	selectedFilePath := ""
	if h.selectedFileIdx >= 0 && h.selectedFileIdx < len(h.flatFileList) {
		selectedFilePath = h.flatFileList[h.selectedFileIdx].Path
	}

	h.report = report
	if report == nil {
		h.issues = nil
		h.orphans = nil
		h.orphanRatio = 0
		h.selectedOrphan = 0
		h.orphanScrollOffset = 0
		h.selectedOrphanProbIdx = 0
	}
	h.refreshFileIntelligence()
	// Keep the user's query, search focus, filters, and view mode while applying
	// the refreshed report. Rebuilding only the base bead list would silently
	// drop an active query and leave git-mode results tied to the old report.
	h.applySearchFilter()
	if h.viewMode == historyModeBead {
		h.selectedBead = 0
		h.selectedCommit = 0
		for i, beadID := range h.beadIDs {
			if beadID != selectedBeadID {
				continue
			}
			h.selectedBead = i
			for j := range h.histories[i].Commits {
				if h.histories[i].Commits[j].SHA == selectedBeadCommitSHA {
					h.selectedCommit = j
					break
				}
			}
			break
		}
		h.ensureBeadVisible()
		if h.selectedBead < len(h.histories) {
			h.ensureMiddleScrollVisible(h.selectedCommit, len(h.histories[h.selectedBead].Commits))
		} else {
			h.middleScrollOffset = 0
		}
	} else {
		commits := h.GetFilteredCommitList()
		h.selectedGitCommit = 0
		h.selectedRelatedBead = 0
		for i := range commits {
			if commits[i].SHA != selectedGitSHA {
				continue
			}
			h.selectedGitCommit = i
			for j, beadID := range commits[i].BeadIDs {
				if beadID == selectedRelatedBead {
					h.selectedRelatedBead = j
					break
				}
			}
			break
		}
		h.ensureGitCommitVisible()
		if h.selectedGitCommit < len(commits) {
			h.ensureMiddleScrollVisible(h.selectedRelatedBead, len(commits[h.selectedGitCommit].BeadIDs))
		} else {
			h.middleScrollOffset = 0
		}
	}
	// Timeline rows are derived from the whole report and do not have a stable
	// row identity across refreshes. Reset rather than retaining an invalid old
	// offset that can display impossible percentages or require many keypresses.
	h.timelineScrollOffset = 0
	if h.showFileTree || hadFileTree {
		h.buildFileTree()
		var restoreExpansion func([]*FileTreeNode)
		restoreExpansion = func(nodes []*FileTreeNode) {
			for _, node := range nodes {
				node.Expanded = expandedPaths[node.Path]
				restoreExpansion(node.Children)
			}
		}
		restoreExpansion(h.fileTree)
		h.rebuildFlatFileList()
		h.selectedFileIdx = 0
		for i, node := range h.flatFileList {
			if node.Path == selectedFilePath {
				h.selectedFileIdx = i
				break
			}
		}
		if len(h.flatFileList) == 0 {
			h.fileTreeScroll = 0
		} else if h.fileTreeScroll >= len(h.flatFileList) {
			h.fileTreeScroll = len(h.flatFileList) - 1
		}
	}
}

// SetSessionsForBead stores correlated sessions for a bead in the cache (bv-pr1l)
// This is called when sessions are loaded asynchronously from the main model.
func (h *HistoryModel) SetSessionsForBead(beadID string, sessions []cass.ScoredResult) {
	if h.sessionCache == nil {
		h.sessionCache = make(map[string][]cass.ScoredResult)
	}
	h.sessionCache[beadID] = sessions
}

// HasSessionsForBead returns true if sessions are cached or available via lookup for the given bead (bv-pr1l)
func (h *HistoryModel) HasSessionsForBead(beadID string) bool {
	if h.sessionCache != nil {
		if _, ok := h.sessionCache[beadID]; ok {
			return true
		}
	}
	if h.cassLookup != nil {
		return len(h.cassLookup(beadID)) > 0
	}
	return false
}

// GetSessionsForBead returns cached or looked-up sessions for a bead (bv-pr1l)
func (h *HistoryModel) GetSessionsForBead(beadID string) []cass.ScoredResult {
	if h.sessionCache != nil {
		if sessions, ok := h.sessionCache[beadID]; ok {
			return sessions
		}
	}
	if h.cassLookup != nil {
		return h.cassLookup(beadID)
	}
	return nil
}

// SetCassLookup attaches an optional lookup callback for correlated cass sessions.
func (h *HistoryModel) SetCassLookup(fn func(string) []cass.ScoredResult) {
	h.cassLookup = fn
}

func (h *HistoryModel) sessionCountForBead(beadID string) int {
	return len(h.GetSessionsForBead(beadID))
}

func (h *HistoryModel) sessionCountForCommit(commit CommitListEntry) int {
	total := 0
	seen := make(map[string]bool, len(commit.BeadIDs))
	for _, beadID := range commit.BeadIDs {
		if seen[beadID] {
			continue
		}
		seen[beadID] = true
		total += h.sessionCountForBead(beadID)
	}
	return total
}

// SetCausality stores a computed CausalityResult for beadID (W30-2).
func (h *HistoryModel) SetCausality(beadID string, res *correlation.CausalityResult) {
	if beadID == "" {
		return
	}
	if h.causalityCache == nil {
		h.causalityCache = make(map[string]*correlation.CausalityResult)
	}
	if res == nil {
		delete(h.causalityCache, beadID)
		return
	}
	h.causalityCache[beadID] = res
}

// GetCausality returns the cached CausalityResult for beadID, if computed.
func (h *HistoryModel) GetCausality(beadID string) *correlation.CausalityResult {
	if h.causalityCache == nil {
		return nil
	}
	return h.causalityCache[beadID]
}

// SetShowCausality toggles visibility of the inline Causality & Wait Analysis block.
func (h *HistoryModel) SetShowCausality(show bool) {
	h.showCausality = show
}

// ShowCausality reports whether the Causality & Wait Analysis block is visible.
func (h *HistoryModel) ShowCausality() bool {
	return h.showCausality
}

func formatCausalDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	hours := d.Hours()
	if hours < 24 {
		return fmt.Sprintf("%.1fh", hours)
	}
	return fmt.Sprintf("%.1fd", hours/24)
}

func (h *HistoryModel) renderCausalitySection(beadID string, innerWidth int) []string {
	t := h.theme
	maxW := max(16, innerWidth)
	hdrStyle := t.Renderer.NewStyle().Foreground(t.InProgress).Bold(true)
	bodyStyle := t.Renderer.NewStyle().Foreground(t.Base.GetForeground())
	mutedStyle := t.Renderer.NewStyle().Foreground(t.Muted).Italic(true)

	res := h.GetCausality(beadID)
	if res == nil || res.Insights == nil {
		return []string{
			hdrStyle.Render("⏱ CAUSALITY & WAIT"),
			mutedStyle.Render(truncateRunesHelper("Press W to compute wait & blocker timeline for "+beadID, maxW, "…")),
		}
	}
	ins := res.Insights
	cov := strings.TrimSpace(ins.Coverage)
	if cov == "" {
		cov = "unknown"
	}
	lines := []string{
		hdrStyle.Render(truncateRunesHelper(fmt.Sprintf("⏱ CAUSALITY & WAIT [%s]", cov), maxW, "…")),
	}
	var metrics []string
	if ins.DurationKnown {
		metrics = append(metrics, "Total: "+formatCausalDuration(ins.TotalDuration))
	}
	if ins.BlockedDurationKnown {
		if ins.DurationKnown && ins.TotalDuration > 0 {
			metrics = append(metrics, fmt.Sprintf("Blocked: %s (%.0f%%)", formatCausalDuration(ins.BlockedDuration), ins.BlockedPercentage))
		} else {
			metrics = append(metrics, "Blocked: "+formatCausalDuration(ins.BlockedDuration))
		}
	}
	if ins.ExplicitDurationKnown && ins.ExplicitBlockedDuration > 0 {
		metrics = append(metrics, "Explicit: "+formatCausalDuration(ins.ExplicitBlockedDuration))
	}
	if ins.DependencyDurationKnown && ins.DependencyWaitDuration > 0 {
		metrics = append(metrics, "Dep-Wait: "+formatCausalDuration(ins.DependencyWaitDuration))
	}
	if len(metrics) > 0 {
		lines = append(lines, bodyStyle.Render(truncateRunesHelper(strings.Join(metrics, " • "), maxW, "…")))
	} else {
		lines = append(lines, mutedStyle.Render(truncateRunesHelper("Chronology only (duration unknown)", maxW, "…")))
	}
	if ins.LongestGap != nil && *ins.LongestGap > 0 {
		gapText := "Longest gap: " + formatCausalDuration(*ins.LongestGap)
		if desc := strings.TrimSpace(ins.LongestGapDesc); desc != "" {
			gapText += " (" + desc + ")"
		}
		lines = append(lines, bodyStyle.Render(truncateRunesHelper(gapText, maxW, "…")))
	}
	if len(ins.Recommendations) > 0 && strings.TrimSpace(ins.Recommendations[0]) != "" {
		lines = append(lines, bodyStyle.Render(truncateRunesHelper("Hint: "+strings.TrimSpace(ins.Recommendations[0]), maxW, "…")))
	}
	if len(ins.Limitations) > 0 && strings.TrimSpace(ins.Limitations[0]) != "" {
		lines = append(lines, mutedStyle.Render(truncateRunesHelper("Note: "+strings.TrimSpace(ins.Limitations[0]), maxW, "…")))
	}
	return lines
}

// ClearSessionCache clears all cached sessions (bv-pr1l)
func (h *HistoryModel) ClearSessionCache() {
	h.sessionCache = make(map[string][]cass.ScoredResult)
}

// rebuildFilteredList rebuilds the filtered and sorted list of histories
func (h *HistoryModel) rebuildFilteredList() {
	// Capture current selection
	var selectedID string
	if h.selectedBead < len(h.beadIDs) {
		selectedID = h.beadIDs[h.selectedBead]
	}

	h.histories = nil
	h.beadIDs = nil

	if h.report == nil {
		return
	}

	// Filter and collect histories
	for beadID, history := range h.report.Histories {
		// Skip beads with no commits
		if len(history.Commits) == 0 {
			continue
		}

		// Apply author filter strictly to per-bead commits (matching Git mode)
		if h.authorFilter != "" {
			wantAuthor := strings.ToLower(h.authorFilter)
			var matched []correlation.CorrelatedCommit
			for _, c := range history.Commits {
				if strings.Contains(strings.ToLower(c.Author), wantAuthor) ||
					strings.Contains(strings.ToLower(c.AuthorEmail), wantAuthor) {
					matched = append(matched, c)
				}
			}
			if len(matched) == 0 {
				continue
			}
			history.Commits = matched
		}

		// Apply confidence filter - keep only commits meeting threshold
		if h.minConfidence > 0 {
			var filtered []correlation.CorrelatedCommit
			for _, c := range history.Commits {
				if c.Confidence >= h.minConfidence {
					filtered = append(filtered, c)
				}
			}
			if len(filtered) == 0 {
				continue
			}
			history.Commits = filtered
		}

		// Apply file filter (bv-190l) - keep only commits touching the filtered path
		if h.fileFilter != "" {
			var filtered []correlation.CorrelatedCommit
			for _, c := range history.Commits {
				for _, file := range c.Files {
					// Match if file path equals filter or starts with filter (directory match)
					if file.Path == h.fileFilter || strings.HasPrefix(file.Path, h.fileFilter+"/") {
						filtered = append(filtered, c)
						break
					}
				}
			}
			if len(filtered) == 0 {
				continue
			}
			history.Commits = filtered
		}

		h.histories = append(h.histories, history)
		h.beadIDs = append(h.beadIDs, beadID)
	}

	// Sort by most commits first
	sort.Slice(h.histories, func(i, j int) bool {
		if len(h.histories[i].Commits) != len(h.histories[j].Commits) {
			return len(h.histories[i].Commits) > len(h.histories[j].Commits)
		}
		return h.histories[i].BeadID < h.histories[j].BeadID
	})

	// Rebuild beadIDs to match sorted order
	h.beadIDs = make([]string, len(h.histories))
	for i, hist := range h.histories {
		h.beadIDs[i] = hist.BeadID
	}

	// Restore selection if possible
	found := false
	if selectedID != "" {
		for i, id := range h.beadIDs {
			if id == selectedID {
				h.selectedBead = i
				found = true
				break
			}
		}
	}

	if found {
		// Clamp selected commit as commit list might have shrunk
		numCommits := len(h.histories[h.selectedBead].Commits)
		if h.selectedCommit >= numCommits {
			if numCommits > 0 {
				h.selectedCommit = numCommits - 1
			} else {
				h.selectedCommit = 0
			}
		}
	} else {
		// Reset selection if out of bounds or lost
		h.selectedBead = 0
		h.selectedCommit = 0
	}
}

const (
	fileTreeMinWidth           = 60
	fileTreeFullLayoutMinWidth = 90
)

// SetSize updates the view dimensions
func (h *HistoryModel) SetSize(width, height int) {
	h.width = width
	h.height = height

	// Release file tree focus if terminal shrinks below minimum file-tree width
	if width > 0 && width < fileTreeMinWidth && h.fileTreeFocus {
		h.fileTreeFocus = false
	}

	// Adjust focus if pane is lost due to resize
	h.clampMainFocusToPaneCount()
}

func (h *HistoryModel) clampMainFocusToPaneCount() {
	panes := h.paneCount()
	if panes < 4 && h.focused == historyFocusTimeline {
		h.focused = historyFocusList
	}
	if panes < 3 && h.focused == historyFocusMiddle {
		h.focused = historyFocusList
	}
}

// SetAuthorFilter sets the author filter and rebuilds the list
func (h *HistoryModel) SetAuthorFilter(author string) {
	h.authorFilter = author
	h.applySearchFilter()
	if h.viewMode == historyModeGit && strings.TrimSpace(h.searchInput.Value()) == "" {
		if h.selectedGitCommit >= len(h.commitList) {
			h.selectedGitCommit = 0
			h.selectedRelatedBead = 0
		}
		h.gitScrollOffset = 0
	}
}

// GetAuthorFilter returns the active author filter ("" when unfiltered).
func (h *HistoryModel) GetAuthorFilter() string {
	return h.authorFilter
}

func (h *HistoryModel) refreshAfterFilterChange() {
	h.applySearchFilter()
	commits := h.GetFilteredCommitList()
	if len(commits) == 0 {
		h.selectedGitCommit = 0
		h.selectedRelatedBead = 0
		h.gitScrollOffset = 0
	} else if h.selectedGitCommit >= len(commits) {
		h.selectedGitCommit = len(commits) - 1
		h.selectedRelatedBead = 0
		if h.gitScrollOffset > h.selectedGitCommit {
			h.gitScrollOffset = 0
		}
	}
}

// SetMinConfidence sets the minimum confidence threshold and rebuilds the list
func (h *HistoryModel) SetMinConfidence(conf float64) {
	h.minConfidence = conf
	h.refreshAfterFilterChange()
}

// File tree methods (bv-190l)

// buildFileTree constructs a tree from all files in the history report
func (h *HistoryModel) buildFileTree() {
	if h.report == nil {
		h.fileTree = nil
		h.flatFileList = nil
		return
	}

	// Count correlated commit appearances per file and ancestor directory path.
	// A commit that touches multiple files in the same directory should increment
	// that directory once, not once per file.
	fileChanges := make(map[string]int)
	for _, hist := range h.report.Histories {
		for _, commit := range hist.Commits {
			pathsInCommit := make(map[string]struct{})
			for _, file := range commit.Files {
				for _, path := range fileTreePathPrefixes(file.Path) {
					pathsInCommit[path] = struct{}{}
				}
			}
			for path := range pathsInCommit {
				fileChanges[path]++
			}
		}
	}

	// Build tree structure
	root := make(map[string]*FileTreeNode)

	for path, count := range fileChanges {
		parts := strings.Split(path, "/")

		// Create/update nodes for each part of the path
		for i := range parts {
			isLast := i == len(parts)-1
			fullPath := strings.Join(parts[:i+1], "/")
			name := parts[i]

			if _, exists := root[fullPath]; !exists {
				root[fullPath] = &FileTreeNode{
					Name:        name,
					Path:        fullPath,
					IsDir:       !isLast,
					ChangeCount: 0,
					Expanded:    false,
					Level:       i,
				}
			} else if !isLast {
				root[fullPath].IsDir = true
			}

			if isLast {
				root[fullPath].ChangeCount = count
			}
		}
	}

	// Link children to parents
	for path, node := range root {
		if node.Level == 0 {
			continue
		}
		parentPath := strings.Join(strings.Split(path, "/")[:node.Level], "/")
		if parent, exists := root[parentPath]; exists {
			parent.Children = append(parent.Children, node)
		}
	}

	// Extract root level nodes
	h.fileTree = nil
	for _, node := range root {
		if node.Level == 0 {
			h.sortTreeNode(node)
			h.fileTree = append(h.fileTree, node)
		}
	}

	// Sort root level
	sort.Slice(h.fileTree, func(i, j int) bool {
		if h.fileTree[i].IsDir != h.fileTree[j].IsDir {
			return h.fileTree[i].IsDir
		}
		return h.fileTree[i].Name < h.fileTree[j].Name
	})

	h.rebuildFlatFileList()
}

func fileTreePathPrefixes(path string) []string {
	path = strings.Trim(path, "/")
	if path == "" {
		return nil
	}

	parts := strings.Split(path, "/")
	nonEmptyParts := parts[:0]
	for _, part := range parts {
		if part != "" {
			nonEmptyParts = append(nonEmptyParts, part)
		}
	}
	if len(nonEmptyParts) == 0 {
		return nil
	}

	prefixes := make([]string, 0, len(nonEmptyParts))
	for i := range nonEmptyParts {
		prefixes = append(prefixes, strings.Join(nonEmptyParts[:i+1], "/"))
	}
	return prefixes
}

// sortTreeNode recursively sorts a tree node's children
func (h *HistoryModel) sortTreeNode(node *FileTreeNode) {
	if node.Children == nil {
		return
	}
	for _, child := range node.Children {
		h.sortTreeNode(child)
	}
	sort.Slice(node.Children, func(i, j int) bool {
		if node.Children[i].IsDir != node.Children[j].IsDir {
			return node.Children[i].IsDir
		}
		return node.Children[i].Name < node.Children[j].Name
	})
}

// rebuildFlatFileList creates a flat list of visible nodes for navigation
func (h *HistoryModel) rebuildFlatFileList() {
	h.flatFileList = nil
	for _, node := range h.fileTree {
		h.addToFlatList(node)
	}
}

// addToFlatList recursively adds nodes to the flat list
func (h *HistoryModel) addToFlatList(node *FileTreeNode) {
	h.flatFileList = append(h.flatFileList, node)
	if node.IsDir && node.Expanded {
		for _, child := range node.Children {
			h.addToFlatList(child)
		}
	}
}

// ToggleFileTree toggles the file tree panel visibility
func (h *HistoryModel) ToggleFileTree() {
	h.showFileTree = !h.showFileTree
	if !h.showFileTree {
		h.fileTreeFocus = false
	} else if h.fileTree == nil {
		h.buildFileTree()
	}
	h.clampMainFocusToPaneCount()
}

// IsFileTreeVisible returns whether the file tree panel is visible
func (h *HistoryModel) IsFileTreeVisible() bool {
	return h.showFileTree
}

// FileTreeRendered returns whether the file tree panel is currently rendered
// (toggled on, not in Orphans mode, and terminal width is wide enough, or width is not yet initialized).
func (h *HistoryModel) FileTreeRendered() bool {
	if h.viewMode == historyModeOrphans || h.viewMode == historyModeHotspots {
		return false
	}
	return h.showFileTree && (h.width == 0 || h.width >= fileTreeMinWidth)
}

// FileTreeSuppressedForWidth returns true when the file tree is toggled on
// but hidden because the terminal width is below fileTreeMinWidth.
func (h *HistoryModel) FileTreeSuppressedForWidth() bool {
	return h.showFileTree && h.width > 0 && h.width < fileTreeMinWidth
}

// FileTreeHasFocus returns whether the file tree has focus
func (h *HistoryModel) FileTreeHasFocus() bool {
	return h.fileTreeFocus && h.FileTreeRendered()
}

// SetFileTreeFocus sets the file tree focus state
func (h *HistoryModel) SetFileTreeFocus(focus bool) {
	if focus && h.FileTreeSuppressedForWidth() {
		h.fileTreeFocus = false
		return
	}
	h.fileTreeFocus = focus
}

// MoveUpFileTree moves selection up in the file tree
func (h *HistoryModel) MoveUpFileTree() {
	if h.selectedFileIdx > 0 {
		h.selectedFileIdx--
	}
}

// MoveDownFileTree moves selection down in the file tree
func (h *HistoryModel) MoveDownFileTree() {
	if h.selectedFileIdx < len(h.flatFileList)-1 {
		h.selectedFileIdx++
	}
}

// MoveToStartFileTree jumps to the first visible node in the file tree
func (h *HistoryModel) MoveToStartFileTree() {
	if len(h.flatFileList) > 0 {
		h.selectedFileIdx = 0
	}
}

// MoveToEndFileTree jumps to the last visible node in the file tree
func (h *HistoryModel) MoveToEndFileTree() {
	if len(h.flatFileList) > 0 {
		h.selectedFileIdx = len(h.flatFileList) - 1
	}
}

// ToggleExpandFile expands or collapses the selected directory
func (h *HistoryModel) ToggleExpandFile() {
	if h.selectedFileIdx >= len(h.flatFileList) {
		return
	}
	node := h.flatFileList[h.selectedFileIdx]
	if node.IsDir {
		node.Expanded = !node.Expanded
		h.rebuildFlatFileList()
	}
}

// SelectFile sets the file filter to the selected file or directory
func (h *HistoryModel) SelectFile() {
	if h.selectedFileIdx >= len(h.flatFileList) {
		return
	}
	node := h.flatFileList[h.selectedFileIdx]
	if h.fileFilter == node.Path {
		h.fileFilter = ""
	} else {
		h.fileFilter = node.Path
	}
	h.refreshAfterFilterChange()
}

// ClearFileFilter clears the file filter
func (h *HistoryModel) ClearFileFilter() {
	h.fileFilter = ""
	h.refreshAfterFilterChange()
}

// GetFileFilter returns the current file filter
func (h *HistoryModel) GetFileFilter() string {
	return h.fileFilter
}

// SelectedFileName returns the name of the selected file/directory
func (h *HistoryModel) SelectedFileName() string {
	if h.selectedFileIdx >= len(h.flatFileList) {
		return ""
	}
	return h.flatFileList[h.selectedFileIdx].Name
}

// SelectedFileNode returns the currently selected file tree node
func (h *HistoryModel) SelectedFileNode() *FileTreeNode {
	if h.selectedFileIdx >= len(h.flatFileList) {
		return nil
	}
	return h.flatFileList[h.selectedFileIdx]
}

// CollapseFileNode collapses the selected node if it's an expanded directory
func (h *HistoryModel) CollapseFileNode() {
	if h.selectedFileIdx >= len(h.flatFileList) {
		return
	}
	node := h.flatFileList[h.selectedFileIdx]
	if node.IsDir && node.Expanded {
		node.Expanded = false
		h.rebuildFlatFileList()
	}
}

// Navigation methods

// MoveUp moves selection up in the current focus pane
func (h *HistoryModel) MoveUp() {
	if h.viewMode == historyModeHotspots {
		if h.selectedHotspot > 0 {
			h.selectedHotspot--
			h.selectedHotspotBead = 0
			if h.selectedHotspot < h.hotspotScrollOffset {
				h.hotspotScrollOffset = h.selectedHotspot
			}
		}
		return
	}
	if h.viewMode == historyModeOrphans {
		if h.selectedOrphan > 0 {
			h.selectedOrphan--
			h.selectedOrphanProbIdx = 0
			if h.selectedOrphan < h.orphanScrollOffset {
				h.orphanScrollOffset = h.selectedOrphan
			}
		}
		return
	}
	if h.focused == historyFocusList {
		if h.selectedBead > 0 {
			h.selectedBead--
			h.selectedCommit = 0
			h.middleScrollOffset = 0 // Reset middle scroll when changing bead (bv-xrfh)
			h.ensureBeadVisible()
		}
	} else if h.focused == historyFocusTimeline {
		if h.timelineScrollOffset > 0 {
			h.timelineScrollOffset--
		}
	} else {
		// In middle or detail pane, move to previous commit
		if h.selectedCommit > 0 {
			h.selectedCommit--
			// Update middle pane scroll if in three-pane layout (bv-xrfh)
			if h.focused == historyFocusMiddle && h.selectedBead < len(h.histories) {
				h.ensureMiddleScrollVisible(h.selectedCommit, len(h.histories[h.selectedBead].Commits))
			}
		}
	}
}

// MoveDown moves selection down in the current focus pane
func (h *HistoryModel) MoveDown() {
	if h.viewMode == historyModeHotspots {
		list := h.filteredHotspots()
		if h.selectedHotspot < len(list)-1 {
			h.selectedHotspot++
			h.selectedHotspotBead = 0
			vis := h.hotspotsVisibleRows(h.currentPanelHeight())
			if h.selectedHotspot >= h.hotspotScrollOffset+vis {
				h.hotspotScrollOffset = h.selectedHotspot - vis + 1
			}
		}
		return
	}
	if h.viewMode == historyModeOrphans {
		list := h.filteredOrphans()
		if h.selectedOrphan < len(list)-1 {
			h.selectedOrphan++
			h.selectedOrphanProbIdx = 0
			vis := h.orphansVisibleRows(h.currentPanelHeight())
			if h.selectedOrphan >= h.orphanScrollOffset+vis {
				h.orphanScrollOffset = h.selectedOrphan - vis + 1
			}
		}
		return
	}
	if h.focused == historyFocusList {
		if h.selectedBead < len(h.histories)-1 {
			h.selectedBead++
			h.selectedCommit = 0
			h.middleScrollOffset = 0 // Reset middle scroll when changing bead (bv-xrfh)
			h.ensureBeadVisible()
		}
	} else if h.focused == historyFocusTimeline {
		if h.report != nil && h.selectedBead < len(h.beadIDs) {
			beadID := h.beadIDs[h.selectedBead]
			if hist, ok := h.report.Histories[beadID]; ok {
				entries := h.buildTimeline(hist)
				_, _, maxScroll := timelineWindow(entries, hist.CycleTime != nil, h.currentTimelineWidth(), h.currentPanelHeight(), h.timelineScrollOffset)
				if h.timelineScrollOffset < maxScroll {
					h.timelineScrollOffset++
				}
			}
		}
	} else {
		// In middle or detail pane, move to next commit
		if h.selectedBead < len(h.histories) {
			commits := h.histories[h.selectedBead].Commits
			if h.selectedCommit < len(commits)-1 {
				h.selectedCommit++
				// Update middle pane scroll if in three-pane layout (bv-xrfh)
				if h.focused == historyFocusMiddle {
					h.ensureMiddleScrollVisible(h.selectedCommit, len(commits))
				}
			}
		}
	}
}

// MoveToStart jumps to the first item in the currently focused pane
func (h *HistoryModel) MoveToStart() {
	if h.viewMode == historyModeHotspots {
		if len(h.filteredHotspots()) > 0 {
			h.selectedHotspot = 0
			h.selectedHotspotBead = 0
			h.hotspotScrollOffset = 0
		}
		return
	}
	if h.viewMode == historyModeOrphans {
		if len(h.filteredOrphans()) > 0 {
			h.selectedOrphan = 0
			h.orphanScrollOffset = 0
			h.selectedOrphanProbIdx = 0
		}
		return
	}
	if h.focused == historyFocusList {
		if len(h.histories) > 0 {
			h.selectedBead = 0
			h.selectedCommit = 0
			h.middleScrollOffset = 0
			h.ensureBeadVisible()
		}
	} else if h.focused == historyFocusTimeline {
		h.timelineScrollOffset = 0
	} else {
		if h.selectedBead < len(h.histories) && len(h.histories[h.selectedBead].Commits) > 0 {
			h.selectedCommit = 0
			if h.focused == historyFocusMiddle {
				h.ensureMiddleScrollVisible(h.selectedCommit, len(h.histories[h.selectedBead].Commits))
			}
		}
	}
}

// MoveToEnd jumps to the last item in the currently focused pane
func (h *HistoryModel) MoveToEnd() {
	if h.viewMode == historyModeHotspots {
		list := h.filteredHotspots()
		if len(list) > 0 {
			h.selectedHotspot = len(list) - 1
			h.selectedHotspotBead = 0
			vis := h.hotspotsVisibleRows(h.currentPanelHeight())
			if h.selectedHotspot >= vis {
				h.hotspotScrollOffset = h.selectedHotspot - vis + 1
			} else {
				h.hotspotScrollOffset = 0
			}
		}
		return
	}
	if h.viewMode == historyModeOrphans {
		list := h.filteredOrphans()
		if len(list) > 0 {
			h.selectedOrphan = len(list) - 1
			h.selectedOrphanProbIdx = 0
			vis := h.orphansVisibleRows(h.currentPanelHeight())
			if h.selectedOrphan >= vis {
				h.orphanScrollOffset = h.selectedOrphan - vis + 1
			} else {
				h.orphanScrollOffset = 0
			}
		}
		return
	}
	if h.focused == historyFocusList {
		if len(h.histories) > 0 {
			h.selectedBead = len(h.histories) - 1
			h.selectedCommit = 0
			h.middleScrollOffset = 0
			h.ensureBeadVisible()
		}
	} else if h.focused == historyFocusTimeline {
		if h.report != nil && h.selectedBead < len(h.beadIDs) {
			beadID := h.beadIDs[h.selectedBead]
			if hist, ok := h.report.Histories[beadID]; ok {
				entries := h.buildTimeline(hist)
				_, _, maxScroll := timelineWindow(entries, hist.CycleTime != nil, h.currentTimelineWidth(), h.currentPanelHeight(), h.timelineScrollOffset)
				h.timelineScrollOffset = maxScroll
			}
		}
	} else {
		if h.selectedBead < len(h.histories) {
			commits := h.histories[h.selectedBead].Commits
			if len(commits) > 0 {
				h.selectedCommit = len(commits) - 1
				if h.focused == historyFocusMiddle {
					h.ensureMiddleScrollVisible(h.selectedCommit, len(commits))
				}
			}
		}
	}
}

func (h *HistoryModel) pageStep() int {
	step := h.listHeight() / 2
	if step < 3 {
		step = 5
	}
	return step
}

// PageDown moves selection down by half a page in the active History mode/pane.
func (h *HistoryModel) PageDown() {
	step := h.pageStep()
	if h.FileTreeRendered() && h.FileTreeHasFocus() {
		for i := 0; i < step; i++ {
			h.MoveDownFileTree()
		}
		return
	}
	if h.IsGitMode() {
		for i := 0; i < step; i++ {
			h.MoveDownGit()
		}
		return
	}
	for i := 0; i < step; i++ {
		h.MoveDown()
	}
}

// PageUp moves selection up by half a page in the active History mode/pane.
func (h *HistoryModel) PageUp() {
	step := h.pageStep()
	if h.FileTreeRendered() && h.FileTreeHasFocus() {
		for i := 0; i < step; i++ {
			h.MoveUpFileTree()
		}
		return
	}
	if h.IsGitMode() {
		for i := 0; i < step; i++ {
			h.MoveUpGit()
		}
		return
	}
	for i := 0; i < step; i++ {
		h.MoveUp()
	}
}

// ToggleFocus cycles through panes based on current layout (bv-xrfh)
func (h *HistoryModel) ToggleFocus() {
	panes := h.paneCount()
	if panes == 4 {
		// Four-pane: List -> Timeline -> Middle -> Detail -> List
		switch h.focused {
		case historyFocusList:
			h.focused = historyFocusTimeline
		case historyFocusTimeline:
			h.focused = historyFocusMiddle
		case historyFocusMiddle:
			h.focused = historyFocusDetail
		default:
			h.focused = historyFocusList
		}
	} else if panes == 3 {
		// Three-pane: List -> Middle -> Detail -> List
		switch h.focused {
		case historyFocusList:
			h.focused = historyFocusMiddle
		case historyFocusMiddle:
			h.focused = historyFocusDetail
		default:
			h.focused = historyFocusList
		}
	} else {
		// Two-pane: List <-> Detail
		if h.focused == historyFocusList {
			h.focused = historyFocusDetail
		} else {
			h.focused = historyFocusList
		}
	}
}

// mainPaneFocused reports whether main pane p currently owns visual/input focus.
// When the file tree panel is open and focused, no main pane shows an active border.
func (h *HistoryModel) mainPaneFocused(p historyFocus) bool {
	return !h.FileTreeHasFocus() && h.focused == p
}

// ResetMainFocus resets main pane focus back to the primary list pane.
func (h *HistoryModel) ResetMainFocus() {
	h.focused = historyFocusList
}

// IsListFocused returns true if the primary list pane has focus.
func (h *HistoryModel) IsListFocused() bool {
	return h.mainPaneFocused(historyFocusList)
}

// IsDetailFocused returns true if the detail pane has focus (bv-190l)
func (h *HistoryModel) IsDetailFocused() bool {
	return h.mainPaneFocused(historyFocusDetail)
}

// NextCommit moves to the next commit within the selected bead (J key)
func (h *HistoryModel) NextCommit() {
	if h.selectedBead >= len(h.histories) {
		return
	}
	commits := h.histories[h.selectedBead].Commits
	if h.selectedCommit < len(commits)-1 {
		h.selectedCommit++
		h.ensureMiddleScrollVisible(h.selectedCommit, len(commits))
	}
}

// PrevCommit moves to the previous commit within the selected bead (K key)
func (h *HistoryModel) PrevCommit() {
	if h.selectedCommit > 0 {
		h.selectedCommit--
		commitCount := 0
		if h.selectedBead < len(h.histories) {
			commitCount = len(h.histories[h.selectedBead].Commits)
		}
		h.ensureMiddleScrollVisible(h.selectedCommit, commitCount)
	}
}

// CycleConfidence cycles through common confidence thresholds (0, 0.5, 0.75, 0.9)
func (h *HistoryModel) CycleConfidence() {
	thresholds := []float64{0, 0.5, 0.75, 0.9}
	// Find current threshold index
	currentIdx := 0
	for i, t := range thresholds {
		if h.minConfidence >= t-0.01 && h.minConfidence <= t+0.01 {
			currentIdx = i
			break
		}
	}
	// Move to next threshold (wrap around)
	nextIdx := (currentIdx + 1) % len(thresholds)
	h.SetMinConfidence(thresholds[nextIdx])
}

// GetMinConfidence returns the current minimum confidence threshold
func (h *HistoryModel) GetMinConfidence() float64 {
	return h.minConfidence
}

// ToggleExpand expands/collapses the commits for the selected bead
func (h *HistoryModel) ToggleExpand() {
	if h.selectedBead < len(h.beadIDs) {
		beadID := h.beadIDs[h.selectedBead]
		h.expandedBeads[beadID] = !h.expandedBeads[beadID]
	}
}

// Search and Filter methods (bv-nkrj)

// StartSearch activates the search input while preserving any previously selected search mode.
func (h *HistoryModel) StartSearch() tea.Cmd {
	h.searchActive = true
	if h.searchMode == searchModeOff {
		h.searchMode = searchModeAll
	}
	h.updateSearchPlaceholder()
	return h.searchInput.Focus()
}

// StartSearchWithMode activates search with a specific mode
func (h *HistoryModel) StartSearchWithMode(mode historySearchMode) tea.Cmd {
	h.searchActive = true
	h.searchMode = mode
	cmd := h.searchInput.Focus()
	h.updateSearchPlaceholder()
	return cmd
}

// CycleSearchMode cycles the scoped history search mode in order
// All -> Commit -> Author -> Bead -> SHA -> All while preserving the current
// search query, updating the input placeholder, and re-applying the filter.
func (h *HistoryModel) CycleSearchMode() {
	switch h.searchMode {
	case searchModeAll:
		h.searchMode = searchModeCommit
	case searchModeCommit:
		h.searchMode = searchModeAuthor
	case searchModeAuthor:
		h.searchMode = searchModeBead
	case searchModeBead:
		h.searchMode = searchModeSHA
	case searchModeSHA:
		h.searchMode = searchModeAll
	default:
		h.searchMode = searchModeAll
	}
	h.updateSearchPlaceholder()
	h.applySearchFilter()
}

func (h *HistoryModel) updateSearchPlaceholder() {
	switch h.searchMode {
	case searchModeCommit:
		h.searchInput.Placeholder = "Search commit messages..."
	case searchModeSHA:
		h.searchInput.Placeholder = "Enter SHA prefix..."
	case searchModeBead:
		h.searchInput.Placeholder = "Search bead ID or title..."
	case searchModeAuthor:
		h.searchInput.Placeholder = "Search by author..."
	default:
		h.searchInput.Placeholder = "Search commits, beads, authors..."
	}
}

// CancelSearch cancels the search and clears the query
func (h *HistoryModel) CancelSearch() {
	h.searchActive = false
	h.searchInput.Blur()
	h.searchInput.SetValue("")
	h.searchMode = searchModeOff
	h.lastSearchQuery = ""
	h.applySearchFilter()
}

// FinishSearch exits active search input while preserving the current query and filter.
func (h *HistoryModel) FinishSearch() {
	h.searchActive = false
	h.searchInput.Blur()
}

// ClearSearch clears the search query but keeps search mode active
func (h *HistoryModel) ClearSearch() {
	h.searchInput.SetValue("")
	h.lastSearchQuery = ""
	h.applySearchFilter()
}

// IsSearchActive returns whether search input is active
func (h *HistoryModel) IsSearchActive() bool {
	return h.searchActive
}

// IsSearching returns whether search input is active.
func (h *HistoryModel) IsSearching() bool {
	return h.searchActive
}

// SearchQuery returns the current search query
func (h *HistoryModel) SearchQuery() string {
	return h.searchInput.Value()
}

// UpdateSearchInput updates the search input model (call from Update) and
// returns any follow-up command, such as an asynchronous clipboard paste.
func (h *HistoryModel) UpdateSearchInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	h.searchInput, cmd = h.searchInput.Update(msg)

	// Check if query changed and apply filter
	currentQuery := h.searchInput.Value()
	if currentQuery != h.lastSearchQuery {
		h.lastSearchQuery = currentQuery
		h.applySearchFilter()
	}
	return cmd
}

// applySearchFilter filters the data based on current search query
func (h *HistoryModel) applySearchFilter() {
	// Always rebuild base filtered list first (applies author/confidence filters)
	// This ensures we always filter from the complete set, not an already-filtered list
	// (bv-nkrj fix: backspacing to relax filter now works correctly)
	h.rebuildFilteredList()
	if h.viewMode == historyModeGit {
		h.buildCommitList()
	}
	if h.viewMode == historyModeOrphans {
		h.clampOrphanSelection()
	}
	if h.viewMode == historyModeHotspots {
		h.clampHotspotSelection()
	}

	query := strings.TrimSpace(h.searchInput.Value())
	if query == "" {
		h.filteredCommits = nil // Use full commitList in git mode
		return
	}

	// Apply search filter on top of base filters
	if h.viewMode == historyModeGit {
		h.filterCommitList(query)
	} else {
		h.filterBeadList(query)
	}
}

// filterCommitList filters commits in git mode based on search query
func (h *HistoryModel) filterCommitList(query string) {
	if len(h.commitList) == 0 {
		// A non-empty query with no source commits is still an active filter.
		// Keep a non-nil empty slice so GetFilteredCommitList does not interpret
		// this as the sentinel for "no filter" if commits are installed later.
		h.filteredCommits = []CommitListEntry{}
		return
	}

	query = strings.ToLower(query)
	// nil means "no active query" throughout HistoryModel. Start with a
	// non-nil empty result so a valid query that matches nothing cannot fall
	// through to the complete commit list.
	filtered := make([]CommitListEntry, 0)

	for _, commit := range h.commitList {
		if h.commitMatchesQuery(commit, query) {
			filtered = append(filtered, commit)
		}
	}

	h.filteredCommits = filtered
	// Reset selection if out of bounds
	if h.selectedGitCommit >= len(filtered) {
		h.selectedGitCommit = 0
		h.selectedRelatedBead = 0
	}
	h.gitScrollOffset = 0
}

// commitMatchesQuery checks if a commit matches the search query
func (h *HistoryModel) commitMatchesQuery(commit CommitListEntry, query string) bool {
	switch h.searchMode {
	case searchModeSHA:
		return strings.HasPrefix(strings.ToLower(commit.SHA), query) ||
			strings.HasPrefix(strings.ToLower(commit.ShortSHA), query)
	case searchModeCommit:
		return strings.Contains(strings.ToLower(commit.Message), query)
	case searchModeAuthor:
		return strings.Contains(strings.ToLower(commit.Author), query)
	case searchModeBead:
		for _, beadID := range commit.BeadIDs {
			if strings.Contains(strings.ToLower(beadID), query) {
				return true
			}
			// Also check bead title if available
			if h.report != nil {
				if hist, ok := h.report.Histories[beadID]; ok {
					if strings.Contains(strings.ToLower(hist.Title), query) {
						return true
					}
				}
			}
		}
		return false
	default: // searchModeAll - search across all fields
		if strings.HasPrefix(strings.ToLower(commit.SHA), query) ||
			strings.HasPrefix(strings.ToLower(commit.ShortSHA), query) {
			return true
		}
		if strings.Contains(strings.ToLower(commit.Message), query) {
			return true
		}
		if strings.Contains(strings.ToLower(commit.Author), query) {
			return true
		}
		for _, beadID := range commit.BeadIDs {
			if strings.Contains(strings.ToLower(beadID), query) {
				return true
			}
		}
		return false
	}
}

// filterBeadList filters beads in bead mode based on search query
func (h *HistoryModel) filterBeadList(query string) {
	if h.report == nil {
		return
	}

	query = strings.ToLower(query)
	var filteredHistories []correlation.BeadHistory
	var filteredIDs []string

	for i, beadID := range h.beadIDs {
		if i < len(h.histories) {
			hist := h.histories[i]
			if h.beadMatchesQuery(beadID, hist, query) {
				filteredHistories = append(filteredHistories, hist)
				filteredIDs = append(filteredIDs, beadID)
			}
		}
	}

	h.histories = filteredHistories
	h.beadIDs = filteredIDs

	// Reset selection if out of bounds
	if h.selectedBead >= len(h.beadIDs) {
		h.selectedBead = 0
		h.selectedCommit = 0
	}
	h.scrollOffset = 0
}

// beadMatchesQuery checks if a bead matches the search query
func (h *HistoryModel) beadMatchesQuery(beadID string, hist correlation.BeadHistory, query string) bool {
	switch h.searchMode {
	case searchModeBead:
		return strings.Contains(strings.ToLower(beadID), query) ||
			strings.Contains(strings.ToLower(hist.Title), query)
	case searchModeCommit:
		for _, commit := range hist.Commits {
			if strings.Contains(strings.ToLower(commit.Message), query) {
				return true
			}
		}
		return false
	case searchModeSHA:
		for _, commit := range hist.Commits {
			if strings.HasPrefix(strings.ToLower(commit.SHA), query) ||
				strings.HasPrefix(strings.ToLower(commit.ShortSHA), query) {
				return true
			}
		}
		return false
	case searchModeAuthor:
		for _, commit := range hist.Commits {
			if strings.Contains(strings.ToLower(commit.Author), query) {
				return true
			}
		}
		return false
	default: // searchModeAll
		// Check bead ID and title
		if strings.Contains(strings.ToLower(beadID), query) ||
			strings.Contains(strings.ToLower(hist.Title), query) {
			return true
		}
		// Check commits
		for _, commit := range hist.Commits {
			if strings.Contains(strings.ToLower(commit.Message), query) ||
				strings.Contains(strings.ToLower(commit.Author), query) ||
				strings.HasPrefix(strings.ToLower(commit.ShortSHA), query) {
				return true
			}
		}
		return false
	}
}

// GetFilteredCommitList returns the filtered commit list for git mode
func (h *HistoryModel) GetFilteredCommitList() []CommitListEntry {
	if h.filteredCommits != nil {
		return h.filteredCommits
	}
	return h.commitList
}

// GetSearchModeName returns a human-readable name for the current search mode
func (h *HistoryModel) GetSearchModeName() string {
	switch h.searchMode {
	case searchModeCommit:
		return "msg"
	case searchModeSHA:
		return "sha"
	case searchModeBead:
		return "bead"
	case searchModeAuthor:
		return "author"
	default:
		return "all"
	}
}

// Git-Centric View Mode methods (bv-tl3n)

// ToggleViewMode switches between Bead mode and Git mode
func (h *HistoryModel) ToggleViewMode() {
	// Track mode change time for transition animation (bv-kvlx)
	h.modeChangedAt = time.Now()

	if h.viewMode == historyModeBead {
		h.viewMode = historyModeGit
		h.buildCommitList()
		h.selectedGitCommit = 0
		h.selectedRelatedBead = 0
		h.gitScrollOffset = 0
	} else {
		h.viewMode = historyModeBead
		h.selectedBead = 0
		h.selectedCommit = 0
		h.scrollOffset = 0
	}
	// Re-apply preserved search query after mode changes, even after the input
	// has been submitted and blurred.
	if strings.TrimSpace(h.searchInput.Value()) != "" {
		h.applySearchFilter()
	}
	// Clamp main focus when switching between Bead mode (up to 4 panes with
	// timeline) and Git mode (2 or 3 panes, no timeline) so focus never stays
	// stranded on an invisible pane.
	h.clampMainFocusToPaneCount()
}

// IsGitMode returns true if in git-centric view mode
func (h *HistoryModel) IsGitMode() bool {
	return h.viewMode == historyModeGit
}

// buildCommitList constructs the sorted commit list for git mode
func (h *HistoryModel) buildCommitList() {
	if h.report == nil {
		h.commitList = nil
		h.totalCommitCount = 0
		return
	}

	unfilteredSHAs := make(map[string]struct{})
	entryIndexBySHA := make(map[string]int)
	beadIDsBySHA := make(map[string]map[string]struct{})
	var entries []CommitListEntry

	// Collect all commits from all bead histories
	for beadID, hist := range h.report.Histories {
		for _, commit := range hist.Commits {
			unfilteredSHAs[commit.SHA] = struct{}{}
			if h.authorFilter != "" {
				if !strings.Contains(strings.ToLower(commit.Author), strings.ToLower(h.authorFilter)) &&
					!strings.Contains(strings.ToLower(commit.AuthorEmail), strings.ToLower(h.authorFilter)) {
					continue
				}
			}
			if h.minConfidence > 0 && commit.Confidence < h.minConfidence {
				continue
			}
			if h.fileFilter != "" {
				fileMatched := false
				for _, file := range commit.Files {
					if file.Path == h.fileFilter || strings.HasPrefix(file.Path, h.fileFilter+"/") {
						fileMatched = true
						break
					}
				}
				if !fileMatched {
					continue
				}
			}
			if entryIndex, ok := entryIndexBySHA[commit.SHA]; ok {
				if _, ok := beadIDsBySHA[commit.SHA][beadID]; !ok {
					beadIDsBySHA[commit.SHA][beadID] = struct{}{}
					entries[entryIndex].BeadIDs = append(entries[entryIndex].BeadIDs, beadID)
				}
				continue
			}

			entryIndexBySHA[commit.SHA] = len(entries)
			beadIDsBySHA[commit.SHA] = map[string]struct{}{beadID: {}}

			entries = append(entries, CommitListEntry{
				SHA:       commit.SHA,
				ShortSHA:  commit.ShortSHA,
				Message:   commit.Message,
				Author:    commit.Author,
				Timestamp: commit.Timestamp.Format("2006-01-02 15:04"),
				FileCount: len(commit.Files),
				BeadIDs:   []string{beadID},
			})
		}
	}

	h.totalCommitCount = len(unfilteredSHAs)
	for i := range entries {
		sort.Strings(entries[i].BeadIDs)
	}

	// Sort by timestamp descending (most recent first)
	// Note: We parse from formatted string since we stored it that way
	sort.Slice(entries, func(i, j int) bool {
		timestampOrder := strings.Compare(entries[i].Timestamp, entries[j].Timestamp)
		if timestampOrder == 0 {
			// Deterministic fallback for commits in same minute
			return entries[i].SHA > entries[j].SHA
		}
		return timestampOrder > 0
	})

	h.commitList = entries
}

// MoveUpGit moves selection up in git mode
func (h *HistoryModel) MoveUpGit() {
	if h.focused == historyFocusList {
		if h.selectedGitCommit > 0 {
			h.selectedGitCommit--
			h.selectedRelatedBead = 0
			h.middleScrollOffset = 0 // Reset middle scroll when changing commit (bv-xrfh)
			h.ensureGitCommitVisible()
		}
	} else {
		// In middle or detail pane, move to previous related bead
		if h.selectedRelatedBead > 0 {
			h.selectedRelatedBead--
			// Update middle pane scroll if in three-pane layout (bv-xrfh)
			if h.focused == historyFocusMiddle {
				commit := h.SelectedGitCommit()
				if commit != nil {
					h.ensureMiddleScrollVisible(h.selectedRelatedBead, len(commit.BeadIDs))
				}
			}
		}
	}
}

// MoveDownGit moves selection down in git mode
func (h *HistoryModel) MoveDownGit() {
	commits := h.GetFilteredCommitList() // Use filtered list (bv-nkrj)
	if h.focused == historyFocusList {
		if h.selectedGitCommit < len(commits)-1 {
			h.selectedGitCommit++
			h.selectedRelatedBead = 0
			h.middleScrollOffset = 0 // Reset middle scroll when changing commit (bv-xrfh)
			h.ensureGitCommitVisible()
		}
	} else {
		// In middle or detail pane, move to next related bead
		if h.selectedGitCommit < len(commits) {
			beadCount := len(commits[h.selectedGitCommit].BeadIDs)
			if h.selectedRelatedBead < beadCount-1 {
				h.selectedRelatedBead++
				// Update middle pane scroll if in three-pane layout (bv-xrfh)
				if h.focused == historyFocusMiddle {
					h.ensureMiddleScrollVisible(h.selectedRelatedBead, beadCount)
				}
			}
		}
	}
}

// MoveToStartGit jumps to the first item in the currently focused git-mode pane
func (h *HistoryModel) MoveToStartGit() {
	commits := h.GetFilteredCommitList()
	if h.focused == historyFocusList {
		if len(commits) > 0 {
			h.selectedGitCommit = 0
			h.selectedRelatedBead = 0
			h.middleScrollOffset = 0
			h.ensureGitCommitVisible()
		}
	} else if h.selectedGitCommit < len(commits) && len(commits[h.selectedGitCommit].BeadIDs) > 0 {
		h.selectedRelatedBead = 0
		if h.focused == historyFocusMiddle {
			h.ensureMiddleScrollVisible(h.selectedRelatedBead, len(commits[h.selectedGitCommit].BeadIDs))
		}
	}
}

// MoveToEndGit jumps to the last item in the currently focused git-mode pane
func (h *HistoryModel) MoveToEndGit() {
	commits := h.GetFilteredCommitList()
	if h.focused == historyFocusList {
		if len(commits) > 0 {
			h.selectedGitCommit = len(commits) - 1
			h.selectedRelatedBead = 0
			h.middleScrollOffset = 0
			h.ensureGitCommitVisible()
		}
	} else if h.selectedGitCommit < len(commits) {
		beadCount := len(commits[h.selectedGitCommit].BeadIDs)
		if beadCount > 0 {
			h.selectedRelatedBead = beadCount - 1
			if h.focused == historyFocusMiddle {
				h.ensureMiddleScrollVisible(h.selectedRelatedBead, beadCount)
			}
		}
	}
}

// NextRelatedBead moves to the next related bead in git mode (J key)
func (h *HistoryModel) NextRelatedBead() {
	commits := h.GetFilteredCommitList() // Use filtered list (bv-nkrj)
	if h.selectedGitCommit >= len(commits) {
		return
	}
	beadCount := len(commits[h.selectedGitCommit].BeadIDs)
	if h.selectedRelatedBead < beadCount-1 {
		h.selectedRelatedBead++
		h.ensureMiddleScrollVisible(h.selectedRelatedBead, beadCount)
	}
}

// PrevRelatedBead moves to the previous related bead in git mode (K key)
func (h *HistoryModel) PrevRelatedBead() {
	if h.selectedRelatedBead > 0 {
		h.selectedRelatedBead--
		commits := h.GetFilteredCommitList()
		beadCount := 0
		if h.selectedGitCommit < len(commits) {
			beadCount = len(commits[h.selectedGitCommit].BeadIDs)
		}
		h.ensureMiddleScrollVisible(h.selectedRelatedBead, beadCount)
	}
}

// SelectedGitCommit returns the selected commit in git mode
func (h *HistoryModel) SelectedGitCommit() *CommitListEntry {
	commits := h.GetFilteredCommitList() // Use filtered list (bv-nkrj)
	if h.selectedGitCommit < len(commits) {
		return &commits[h.selectedGitCommit]
	}
	return nil
}

// SelectedRelatedBeadID returns the currently selected related bead ID in git mode
func (h *HistoryModel) SelectedRelatedBeadID() string {
	commit := h.SelectedGitCommit()
	if commit != nil && h.selectedRelatedBead < len(commit.BeadIDs) {
		return commit.BeadIDs[h.selectedRelatedBead]
	}
	return ""
}

// ensureGitCommitVisible adjusts scroll offset to keep selected commit visible
func (h *HistoryModel) ensureGitCommitVisible() {
	visibleItems := h.listHeight()
	if visibleItems < 1 {
		visibleItems = 1
	}

	if h.selectedGitCommit < h.gitScrollOffset {
		h.gitScrollOffset = h.selectedGitCommit
	} else if h.selectedGitCommit >= h.gitScrollOffset+visibleItems {
		h.gitScrollOffset = h.selectedGitCommit - visibleItems + 1
	}
}

// ensureBeadVisible adjusts scroll offset to keep selected bead visible
func (h *HistoryModel) ensureBeadVisible() {
	visibleItems := h.listHeight()
	if visibleItems < 1 {
		visibleItems = 1
	}

	if h.selectedBead < h.scrollOffset {
		h.scrollOffset = h.selectedBead
	} else if h.selectedBead >= h.scrollOffset+visibleItems {
		h.scrollOffset = h.selectedBead - visibleItems + 1
	}
}

// panelHeightForHeader computes the panel height below a rendered header so the
// combined header + bordered panels never exceed h.height.
func (h *HistoryModel) panelHeightForHeader(header string) int {
	headerLines := lipgloss.Height(header)
	if headerLines < 1 {
		headerLines = 1
	}
	panelHeight := h.height - headerLines
	if panelHeight < 5 {
		panelHeight = 5
	}
	return panelHeight
}

func (h *HistoryModel) currentPanelHeight() int {
	return h.panelHeightForHeader(h.renderHeader())
}

// ensureMiddleScrollVisible adjusts middle pane scroll offset (bv-xrfh)
func (h *HistoryModel) ensureMiddleScrollVisible(selectedIdx, itemCount int) {
	// Match middle pane's actual rendered item rows (panelHeight - 5)
	visibleItems := h.currentPanelHeight() - 5
	if visibleItems < 1 {
		visibleItems = 1
	}

	if selectedIdx < h.middleScrollOffset {
		h.middleScrollOffset = selectedIdx
	} else if selectedIdx >= h.middleScrollOffset+visibleItems {
		h.middleScrollOffset = selectedIdx - visibleItems + 1
	}

	// Clamp to valid range
	maxScroll := itemCount - visibleItems
	if maxScroll < 0 {
		maxScroll = 0
	}
	if h.middleScrollOffset > maxScroll {
		h.middleScrollOffset = maxScroll
	}
}

// listHeight returns the number of visible items in the bordered list panel.
func (h *HistoryModel) listHeight() int {
	visibleItems := h.currentPanelHeight() - 5
	if visibleItems < 1 {
		visibleItems = 1
	}
	return visibleItems
}

// SelectedBeadID returns the currently selected bead ID
func (h *HistoryModel) SelectedBeadID() string {
	if h.selectedBead < len(h.beadIDs) {
		return h.beadIDs[h.selectedBead]
	}
	return ""
}

// SelectedHistory returns the currently selected bead history
func (h *HistoryModel) SelectedHistory() *correlation.BeadHistory {
	if h.selectedBead < len(h.histories) {
		return &h.histories[h.selectedBead]
	}
	return nil
}

// SelectedCommit returns the currently selected commit
func (h *HistoryModel) SelectedCommit() *correlation.CorrelatedCommit {
	hist := h.SelectedHistory()
	if hist != nil && h.selectedCommit < len(hist.Commits) {
		return &hist.Commits[h.selectedCommit]
	}
	return nil
}

// GetHistoryForBead returns the history for a specific bead ID
func (h *HistoryModel) GetHistoryForBead(beadID string) *correlation.BeadHistory {
	if h.report == nil {
		return nil
	}
	hist, ok := h.report.Histories[beadID]
	if !ok {
		return nil
	}
	return &hist
}

// HasReport returns true if history data is loaded
func (h *HistoryModel) HasReport() bool {
	return h.report != nil
}

// determineLayout returns the appropriate layout based on terminal width (bv-xrfh)
func (h *HistoryModel) determineLayout() historyLayout {
	if h.width < layoutBreakpointStandard {
		return layoutNarrow
	} else if h.width < layoutBreakpointWide {
		return layoutStandard
	}
	return layoutWide
}

// paneCount returns the number of visible main panes for the current layout (bv-xrfh).
// When the file tree panel is rendered alongside the main panes, this matches
// the exact main pane count produced by renderWithFileTree / renderMainPanesForWidth.
func (h *HistoryModel) paneCount() int {
	if h.FileTreeRendered() {
		totalW := h.width
		if totalW <= 0 {
			totalW = 120
		}
		if totalW < fileTreeFullLayoutMinWidth {
			return 2
		}
		treeWidth := max(24, int(float64(totalW)*0.22))
		availWidth := totalW - treeWidth
		if availWidth < layoutBreakpointStandard {
			return 2
		}
		if h.TimelineVisible() && availWidth >= 120 {
			return 4
		}
		return 3
	}

	layout := h.determineLayout()
	if h.TimelineVisible() {
		return 4
	}
	switch layout {
	case layoutNarrow:
		return 2
	case layoutStandard, layoutWide:
		return 3
	default:
		return 2
	}
}

func (h *HistoryModel) reportHasAnyCommits() bool {
	if h.report == nil {
		return false
	}
	for _, hist := range h.report.Histories {
		if len(hist.Commits) > 0 {
			return true
		}
	}
	return false
}

// HasActiveFilters reports whether any History search or filter (file, confidence, author, query) is active.
func (h *HistoryModel) HasActiveFilters() bool {
	return h.hasActiveFilters()
}

// ClearFilters clears all active History search queries and filters (file, confidence, author).
func (h *HistoryModel) ClearFilters() {
	h.fileFilter = ""
	h.minConfidence = 0
	h.authorFilter = ""
	h.searchActive = false
	h.searchInput.Blur()
	h.searchInput.SetValue("")
	h.searchMode = searchModeOff
	h.lastSearchQuery = ""
	h.refreshAfterFilterChange()
}

func (h *HistoryModel) hasActiveFilters() bool {
	return h.fileFilter != "" ||
		h.minConfidence > 0 ||
		h.authorFilter != "" ||
		strings.TrimSpace(h.searchInput.Value()) != ""
}

// View renders the history view
func (h *HistoryModel) View() string {
	if h.report == nil && len(h.orphans) == 0 {
		return h.renderEmpty("No history data loaded")
	}
	if h.viewMode == historyModeOrphans {
		return h.renderOrphansView()
	}
	if h.viewMode == historyModeHotspots {
		return h.renderHotspotsView()
	}
	if h.report == nil {
		return h.renderEmpty("No history data loaded")
	}

	// Only fall back to full-screen empty state when no filter/file-tree is active
	// (or when the underlying report itself has zero correlated commits).
	if !h.reportHasAnyCommits() || (!h.showFileTree && !h.hasActiveFilters()) {
		if h.viewMode == historyModeGit {
			if len(h.commitList) == 0 {
				return h.renderEmpty("No commits with bead correlations found")
			}
		} else {
			if len(h.histories) == 0 {
				return h.renderEmpty("No beads with commit correlations found")
			}
		}
	}

	if h.FileTreeRendered() {
		return h.renderWithFileTree()
	}

	// Dispatch to layout-specific renderer (bv-xrfh)
	layout := h.determineLayout()
	switch layout {
	case layoutStandard, layoutWide:
		return h.renderThreePaneView()
	default:
		return h.renderTwoPaneView()
	}
}

// renderWithFileTree renders the left-hand file tree panel alongside the main history panes (bv-190l).
func (h *HistoryModel) renderWithFileTree() string {
	totalW := h.width
	if totalW <= 0 {
		totalW = 120
	}
	header := h.renderHeader()
	panelHeight := h.panelHeightForHeader(header)

	// Compact 2-pane layout (file tree + focused main pane) for 60..89 cols
	if totalW < fileTreeFullLayoutMinWidth {
		treeWidth := max(22, int(float64(totalW)*0.40))
		mainWidth := max(20, totalW-treeWidth)
		if treeWidth+mainWidth > totalW {
			treeWidth = totalW / 2
			mainWidth = totalW - treeWidth
		}
		filePanel := h.renderFileTreePanel(treeWidth, panelHeight)
		var mainPanel string
		if h.viewMode == historyModeGit {
			if h.focused == historyFocusDetail {
				mainPanel = h.renderGitDetailPanel(mainWidth, panelHeight)
			} else {
				mainPanel = h.renderGitCommitListPanel(mainWidth, panelHeight)
			}
		} else {
			if h.focused == historyFocusDetail {
				mainPanel = h.renderDetailPanel(mainWidth, panelHeight)
			} else {
				mainPanel = h.renderListPanel(mainWidth, panelHeight)
			}
		}
		panels := lipgloss.JoinHorizontal(lipgloss.Top, filePanel, mainPanel)
		return lipgloss.JoinVertical(lipgloss.Left, header, panels)
	}

	// Full layout (>= 90 cols): left file tree + 2/3/4 main panes in remaining width
	treeWidth := max(24, int(float64(totalW)*0.22))
	remWidth := totalW - treeWidth
	filePanel := h.renderFileTreePanel(treeWidth, panelHeight)
	mainPanes := h.renderMainPanesForWidth(remWidth, panelHeight)
	panels := lipgloss.JoinHorizontal(lipgloss.Top, filePanel, mainPanes)
	return lipgloss.JoinVertical(lipgloss.Left, header, panels)
}

func (h *HistoryModel) renderMainPanesForWidth(availWidth, panelHeight int) string {
	if availWidth < layoutBreakpointStandard {
		listWidth := int(float64(availWidth) * 0.45)
		detailWidth := availWidth - listWidth
		if h.viewMode == historyModeGit {
			return lipgloss.JoinHorizontal(lipgloss.Top,
				h.renderGitCommitListPanel(listWidth, panelHeight),
				h.renderGitDetailPanel(detailWidth, panelHeight),
			)
		}
		return lipgloss.JoinHorizontal(lipgloss.Top,
			h.renderListPanel(listWidth, panelHeight),
			h.renderDetailPanel(detailWidth, panelHeight),
		)
	}

	if h.TimelineVisible() && availWidth >= 120 {
		listWidth := int(float64(availWidth) * 0.20)
		timelineWidth := int(float64(availWidth) * 0.22)
		middleWidth := int(float64(availWidth) * 0.25)
		detailWidth := availWidth - listWidth - timelineWidth - middleWidth
		return lipgloss.JoinHorizontal(lipgloss.Top,
			h.renderListPanel(listWidth, panelHeight),
			h.renderTimelinePanel(timelineWidth, panelHeight),
			h.renderCommitMiddlePanel(middleWidth, panelHeight),
			h.renderDetailPanel(detailWidth, panelHeight),
		)
	}

	var listWidth, middleWidth, detailWidth int
	if availWidth >= layoutBreakpointWide {
		listWidth = int(float64(availWidth) * 0.25)
		middleWidth = int(float64(availWidth) * 0.30)
		detailWidth = availWidth - listWidth - middleWidth
	} else {
		listWidth = int(float64(availWidth) * 0.30)
		middleWidth = int(float64(availWidth) * 0.35)
		detailWidth = availWidth - listWidth - middleWidth
	}

	if h.viewMode == historyModeGit {
		return lipgloss.JoinHorizontal(lipgloss.Top,
			h.renderGitCommitListPanel(listWidth, panelHeight),
			h.renderGitBeadListPanel(middleWidth, panelHeight),
			h.renderGitDetailPanel(detailWidth, panelHeight),
		)
	}
	return lipgloss.JoinHorizontal(lipgloss.Top,
		h.renderListPanel(listWidth, panelHeight),
		h.renderCommitMiddlePanel(middleWidth, panelHeight),
		h.renderDetailPanel(detailWidth, panelHeight),
	)
}

// renderTwoPaneView renders the narrow two-pane layout (bv-xrfh)
func (h *HistoryModel) renderTwoPaneView() string {
	// Calculate panel widths (45% list, 55% detail for narrow)
	listWidth := int(float64(h.width) * 0.45)
	detailWidth := h.width - listWidth

	// Render header
	header := h.renderHeader()
	panelHeight := h.panelHeightForHeader(header)

	// Render panels based on view mode (bv-tl3n)
	var listPanel, detailPanel string
	if h.viewMode == historyModeGit {
		listPanel = h.renderGitCommitListPanel(listWidth, panelHeight)
		detailPanel = h.renderGitDetailPanel(detailWidth, panelHeight)
	} else {
		listPanel = h.renderListPanel(listWidth, panelHeight)
		detailPanel = h.renderDetailPanel(detailWidth, panelHeight)
	}

	// Combine panels
	panels := lipgloss.JoinHorizontal(lipgloss.Top, listPanel, detailPanel)

	return lipgloss.JoinVertical(lipgloss.Left, header, panels)
}

// renderThreePaneView renders the three-pane layout for wider terminals (bv-xrfh)
// In wide mode (>150 cols), adds a fourth timeline pane (bv-1x6o)
func (h *HistoryModel) renderThreePaneView() string {
	layout := h.determineLayout()

	// Render header
	header := h.renderHeader()
	panelHeight := h.panelHeightForHeader(header)

	// Four panes with the timeline (bv-1x6o): default in wide layout, or
	// pinned on with t in the standard layout.
	if h.TimelineVisible() {
		// Wide bead mode: 20% beads | 22% timeline | 25% commits | 33% details
		listWidth := int(float64(h.width) * 0.20)
		timelineWidth := int(float64(h.width) * 0.22)
		middleWidth := int(float64(h.width) * 0.25)
		detailWidth := h.width - listWidth - timelineWidth - middleWidth

		listPanel := h.renderListPanel(listWidth, panelHeight)
		timelinePanel := h.renderTimelinePanel(timelineWidth, panelHeight)
		middlePanel := h.renderCommitMiddlePanel(middleWidth, panelHeight)
		detailPanel := h.renderDetailPanel(detailWidth, panelHeight)

		panels := lipgloss.JoinHorizontal(lipgloss.Top, listPanel, timelinePanel, middlePanel, detailPanel)
		return lipgloss.JoinVertical(lipgloss.Left, header, panels)
	}

	// Standard 3-pane layout (also used for git mode in wide)
	var listWidth, middleWidth, detailWidth int
	if layout == layoutWide {
		// Wide git mode: 25% | 30% | 45%
		listWidth = int(float64(h.width) * 0.25)
		middleWidth = int(float64(h.width) * 0.30)
		detailWidth = h.width - listWidth - middleWidth
	} else {
		// Standard: 30% | 35% | 35%
		listWidth = int(float64(h.width) * 0.30)
		middleWidth = int(float64(h.width) * 0.35)
		detailWidth = h.width - listWidth - middleWidth
	}

	// Render panels based on view mode
	var listPanel, middlePanel, detailPanel string

	if h.viewMode == historyModeGit {
		// Git mode: commits on left, related beads in middle, detail on right
		listPanel = h.renderGitCommitListPanel(listWidth, panelHeight)
		middlePanel = h.renderGitBeadListPanel(middleWidth, panelHeight)
		detailPanel = h.renderGitDetailPanel(detailWidth, panelHeight)
	} else {
		// Bead mode: beads on left, commits in middle, detail on right
		listPanel = h.renderListPanel(listWidth, panelHeight)
		middlePanel = h.renderCommitMiddlePanel(middleWidth, panelHeight)
		detailPanel = h.renderDetailPanel(detailWidth, panelHeight)
	}

	// Combine panels
	panels := lipgloss.JoinHorizontal(lipgloss.Top, listPanel, middlePanel, detailPanel)

	return lipgloss.JoinVertical(lipgloss.Left, header, panels)
}

// buildTimeline creates timeline entries from a bead's history (bv-1x6o)
func (h *HistoryModel) buildTimeline(hist correlation.BeadHistory) []TimelineEntry {
	var entries []TimelineEntry

	// Add lifecycle events from milestones (more reliable than Events slice)
	if hist.Milestones.Created != nil {
		entries = append(entries, TimelineEntry{
			Timestamp: hist.Milestones.Created.Timestamp,
			EntryType: timelineEntryEvent,
			Label:     "○ Created",
			Detail:    hist.Title,
			EventType: "created",
		})
	}
	if hist.Milestones.Claimed != nil {
		entries = append(entries, TimelineEntry{
			Timestamp: hist.Milestones.Claimed.Timestamp,
			EntryType: timelineEntryEvent,
			Label:     "● Claimed",
			Detail:    fmt.Sprintf("by %s", hist.Milestones.Claimed.Author),
			EventType: "claimed",
		})
	}
	if hist.Milestones.Reopened != nil {
		entries = append(entries, TimelineEntry{
			Timestamp: hist.Milestones.Reopened.Timestamp,
			EntryType: timelineEntryEvent,
			Label:     "↻ Reopened",
			Detail:    "",
			EventType: "reopened",
		})
	}
	if hist.Milestones.Closed != nil {
		entries = append(entries, TimelineEntry{
			Timestamp: hist.Milestones.Closed.Timestamp,
			EntryType: timelineEntryEvent,
			Label:     "✓ Closed",
			Detail:    "",
			EventType: "closed",
		})
	}

	// Add commits
	for _, commit := range hist.Commits {
		entries = append(entries, TimelineEntry{
			Timestamp:  commit.Timestamp,
			EntryType:  timelineEntryCommit,
			Label:      commit.ShortSHA,
			Detail:     commit.Message,
			Confidence: commit.Confidence,
		})
	}

	// Add sessions from cache or lookup callback if available (bv-pr1l)
	if sessions := h.GetSessionsForBead(hist.BeadID); len(sessions) > 0 {
		for _, session := range sessions {
			entries = append(entries, TimelineEntry{
				Timestamp:           session.Timestamp,
				EntryType:           timelineEntrySession,
				Label:               fmt.Sprintf("📎 %s session", capitalizeFirst(session.Agent)),
				Detail:              session.Title,
				SessionAgent:        session.Agent,
				SessionMessageCount: 0, // Message count not available from SearchResult
				SessionPath:         session.SourcePath,
				SessionScore:        session.FinalScore,
			})
		}
	}

	// Sort chronologically, with commits before sessions on timestamp ties
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Timestamp.Equal(entries[j].Timestamp) {
			// On ties: events first, then commits, then sessions
			return entries[i].EntryType < entries[j].EntryType
		}
		return entries[i].Timestamp.Before(entries[j].Timestamp)
	})

	return entries
}

// capitalizeFirst capitalizes the first letter of a string (bv-pr1l)
func capitalizeFirst(s string) string {
	if s == "" {
		return s
	}
	runes := []rune(s)
	runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
	return string(runes)
}

// formatTimelineTimestamp formats a timestamp for the timeline (bv-1x6o)
func (h *HistoryModel) formatTimelineTimestamp(t time.Time) string {
	now := h.effectiveNow()
	diff := now.Sub(t)

	switch {
	case diff < 24*time.Hour:
		return t.Format("3:04 PM")
	case diff < 7*24*time.Hour:
		return t.Format("Mon 3PM")
	case diff < 365*24*time.Hour:
		return t.Format("Jan 2")
	default:
		return t.Format("Jan '06")
	}
}

// renderTimelinePanel renders the timeline visualization panel (bv-1x6o)
func (h *HistoryModel) renderTimelinePanel(width, height int) string {
	t := h.theme
	r := t.Renderer

	// Panel border style
	borderColor := t.Border
	if h.mainPaneFocused(historyFocusTimeline) {
		borderColor = t.Primary
	}
	panelStyle := r.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width - 2).
		Height(height - 2)

	// Title style
	titleStyle := r.NewStyle().
		Bold(true).
		Foreground(t.Primary).
		Width(width - 4).
		Align(lipgloss.Center)

	// Get selected bead
	if len(h.beadIDs) == 0 || h.selectedBead >= len(h.beadIDs) {
		content := titleStyle.Render("TIMELINE") + "\n\n" +
			r.NewStyle().Foreground(t.Secondary).Render("Select a bead to view timeline")
		return panelStyle.Render(content)
	}

	beadID := h.beadIDs[h.selectedBead]
	hist, ok := h.report.Histories[beadID]
	if !ok {
		content := titleStyle.Render("TIMELINE") + "\n\n" +
			r.NewStyle().Foreground(t.Secondary).Render("No history data")
		return panelStyle.Render(content)
	}

	// Build timeline entries
	entries := h.buildTimeline(hist)

	var b strings.Builder
	b.WriteString(titleStyle.Render("TIMELINE: " + beadID))
	b.WriteString("\n")

	if len(entries) == 0 {
		b.WriteString("\n")
		b.WriteString(r.NewStyle().Foreground(t.Secondary).Render("No events recorded"))
	} else {
		startIdx, endIdx, maxScroll := timelineWindow(entries, hist.CycleTime != nil, width, height, h.timelineScrollOffset)
		needsScrollIndicator := maxScroll > 0 || startIdx > 0 || endIdx < len(entries)

		// Timeline line style
		lineColor := t.Border

		for i := startIdx; i < endIdx; i++ {
			entry := entries[i]
			b.WriteString("\n")

			// Timestamp on left
			timestamp := h.formatTimelineTimestamp(entry.Timestamp)
			timestampStyle := r.NewStyle().
				Foreground(t.Subtext).
				Width(8).
				Align(lipgloss.Right)
			b.WriteString(timestampStyle.Render(timestamp))

			// Vertical line
			b.WriteString(r.NewStyle().Foreground(lineColor).Render(" ┃ "))

			// Entry content
			switch entry.EntryType {
			case timelineEntryEvent:
				// Event marker with appropriate color
				var eventColor lipgloss.TerminalColor
				switch entry.EventType {
				case "created":
					eventColor = t.Secondary
				case "claimed":
					eventColor = t.InProgress
				case "closed":
					eventColor = t.Closed
				case "reopened":
					eventColor = t.Open
				default:
					eventColor = t.Secondary
				}
				eventStyle := r.NewStyle().Foreground(eventColor).Bold(true)
				b.WriteString(eventStyle.Render(entry.Label))
				if entry.Detail != "" {
					b.WriteString(" ")
					detailStyle := r.NewStyle().Foreground(t.Subtext)
					// Truncate detail if needed
					maxDetail := width - 22
					detail := truncateRunesHelper(entry.Detail, maxDetail, "...")
					b.WriteString(detailStyle.Render(detail))
				}

			case timelineEntryCommit:
				// Commit with confidence coloring
				var confColor lipgloss.TerminalColor
				if entry.Confidence >= 0.8 {
					confColor = t.Closed // Green for high confidence
				} else if entry.Confidence >= 0.5 {
					confColor = t.InProgress // Yellow for medium
				} else {
					confColor = t.Subtext // Gray for low
				}
				shaStyle := r.NewStyle().Foreground(confColor).Bold(true)
				b.WriteString("├─ ")
				b.WriteString(shaStyle.Render(entry.Label))
				b.WriteString(" ")

				// Confidence percentage
				confPct := int(entry.Confidence * 100)
				confStyle := r.NewStyle().Foreground(confColor)
				b.WriteString(confStyle.Render(fmt.Sprintf("%d%%", confPct)))

				// Truncate message (UTF-8 safe using runewidth)
				maxMsg := width - 28
				msg := strings.Split(entry.Detail, "\n")[0] // First line only
				msg = truncateRunesHelper(msg, maxMsg, "...")
				if msg != "" {
					b.WriteString("\n")
					b.WriteString(timestampStyle.Render(""))
					b.WriteString(r.NewStyle().Foreground(lineColor).Render(" ┃   "))
					msgStyle := r.NewStyle().Foreground(t.Subtext).Italic(true)
					b.WriteString(msgStyle.Render(msg))
				}

			case timelineEntrySession:
				// Session entry with score-based coloring (bv-pr1l)
				var sessionColor lipgloss.TerminalColor
				if entry.SessionScore >= 80 {
					sessionColor = t.Primary // High relevance - primary color
				} else if entry.SessionScore >= 50 {
					sessionColor = t.InProgress // Medium relevance
				} else {
					sessionColor = t.Subtext // Lower relevance
				}
				sessionStyle := r.NewStyle().Foreground(sessionColor).Bold(true)
				b.WriteString(sessionStyle.Render(entry.Label))

				// Show detail (session title) if available
				if entry.Detail != "" {
					b.WriteString("\n")
					b.WriteString(timestampStyle.Render(""))
					b.WriteString(r.NewStyle().Foreground(lineColor).Render(" ┃   "))
					// Truncate title if needed
					maxTitle := width - 16
					title := truncateRunesHelper(entry.Detail, maxTitle, "...")
					titleStyle := r.NewStyle().Foreground(t.Subtext).Italic(true)
					b.WriteString(titleStyle.Render(title))
				}
			}
		}

		// Scroll indicator if needed
		if needsScrollIndicator {
			b.WriteString("\n")
			scrollInfo := fmt.Sprintf("↕ %d-%d of %d", startIdx+1, endIdx, len(entries))
			scrollStyle := r.NewStyle().Foreground(t.Subtext).Italic(true)
			// Pad for timestamp column alignment
			b.WriteString(r.NewStyle().Width(8).Render(""))
			b.WriteString(r.NewStyle().Foreground(lineColor).Render(" ┃ "))
			b.WriteString(scrollStyle.Render(scrollInfo))
		}
	}

	// Add cycle time summary at bottom if available
	if hist.CycleTime != nil {
		b.WriteString("\n")
		b.WriteString(r.NewStyle().Foreground(t.Border).Render(strings.Repeat("─", max(width-6, 0))))
		b.WriteString("\n")

		summaryStyle := r.NewStyle().Foreground(t.Subtext)
		if hist.CycleTime.CreateToClose != nil {
			b.WriteString(summaryStyle.Render(fmt.Sprintf("Cycle: %s", formatDuration(*hist.CycleTime.CreateToClose))))
		}
		if len(hist.Commits) > 0 {
			avgConf := 0.0
			for _, c := range hist.Commits {
				avgConf += c.Confidence
			}
			avgConf /= float64(len(hist.Commits))
			b.WriteString(summaryStyle.Render(fmt.Sprintf(" │ %d commits (avg %d%%)", len(hist.Commits), int(avgConf*100))))
		}
	}

	return panelStyle.Render(clampHistoryPanelContent(strings.Split(b.String(), "\n"), width-2, height-2))
}

func (h *HistoryModel) currentTimelineWidth() int {
	availWidth := h.width
	if h.showFileTree && availWidth >= 90 {
		availWidth -= max(24, int(float64(availWidth)*0.22))
	}
	return int(float64(availWidth) * 0.22)
}

func timelineEntryHeight(entry TimelineEntry, panelWidth int) int {
	switch entry.EntryType {
	case timelineEntryCommit:
		if panelWidth > 28 && strings.TrimSpace(strings.Split(entry.Detail, "\n")[0]) != "" {
			return 2
		}
		return 1
	case timelineEntrySession:
		if panelWidth > 16 && entry.Detail != "" {
			return 2
		}
		return 1
	default:
		return 1
	}
}

func timelineWindow(entries []TimelineEntry, hasCycleSummary bool, panelWidth, panelHeight, scrollOffset int) (startIdx, endIdx, maxScroll int) {
	if len(entries) == 0 {
		return 0, 0, 0
	}
	innerHeight := panelHeight - 2
	fixedLines := 2 // title + blank line
	if hasCycleSummary {
		fixedLines += 2 // separator + summary line
	}
	availLines := innerHeight - fixedLines
	if availLines < 2 {
		availLines = 2
	}

	totalLines := 0
	for _, entry := range entries {
		totalLines += timelineEntryHeight(entry, panelWidth)
	}
	if totalLines <= availLines {
		return 0, len(entries), 0
	}

	budget := availLines - 1 // reserve 1 line for ↕ scroll indicator
	if budget < 2 {
		budget = 2
	}

	tailLines := 0
	maxScroll = len(entries) - 1
	for i := len(entries) - 1; i >= 0; i-- {
		h := timelineEntryHeight(entries[i], panelWidth)
		if tailLines+h > budget && tailLines > 0 {
			break
		}
		tailLines += h
		maxScroll = i
	}

	startIdx = scrollOffset
	if startIdx > maxScroll {
		startIdx = maxScroll
	}
	if startIdx < 0 {
		startIdx = 0
	}

	used := 0
	endIdx = startIdx
	for endIdx < len(entries) {
		h := timelineEntryHeight(entries[endIdx], panelWidth)
		if used+h > budget && endIdx > startIdx {
			break
		}
		used += h
		endIdx++
	}
	return startIdx, endIdx, maxScroll
}

// formatDuration formats a duration in a human-readable way (bv-1x6o)
func formatDuration(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	days := int(d.Hours() / 24)
	if days == 1 {
		return "1d"
	}
	return fmt.Sprintf("%dd", days)
}

// renderCompactTimeline generates a single-line timeline visualization (bv-1x6o)
// Example: ○──●──├──├──├──✓  5d cycle, 3 commits
func (h *HistoryModel) renderCompactTimeline(hist correlation.BeadHistory, maxWidth int) string {
	t := h.theme
	r := t.Renderer

	var markers []string
	var startTime, endTime time.Time

	// Add event markers
	if hist.Milestones.Created != nil {
		markers = append(markers, "○")
		startTime = hist.Milestones.Created.Timestamp
	}
	if hist.Milestones.Claimed != nil {
		markers = append(markers, "●")
		if startTime.IsZero() {
			startTime = hist.Milestones.Claimed.Timestamp
		}
	}

	// Add commit markers (limited to avoid overflow)
	commitCount := len(hist.Commits)
	maxCommitMarkers := 5
	if commitCount > maxCommitMarkers {
		// Show first few + ellipsis indicator
		for i := 0; i < maxCommitMarkers-1; i++ {
			markers = append(markers, "├")
		}
		markers = append(markers, "…")
	} else {
		for i := 0; i < commitCount; i++ {
			markers = append(markers, "├")
		}
	}

	// Add close marker
	if hist.Milestones.Closed != nil {
		markers = append(markers, "✓")
		endTime = hist.Milestones.Closed.Timestamp
	}

	if len(markers) == 0 {
		return r.NewStyle().Foreground(t.Subtext).Render("(no timeline data)")
	}

	// Build the timeline string
	timeline := strings.Join(markers, "──")

	// Add summary info
	var summary []string
	if hist.CycleTime != nil && hist.CycleTime.CreateToClose != nil {
		summary = append(summary, formatDuration(*hist.CycleTime.CreateToClose)+" cycle")
	}
	if commitCount > 0 {
		if commitCount == 1 {
			summary = append(summary, "1 commit")
		} else {
			summary = append(summary, fmt.Sprintf("%d commits", commitCount))
		}
	}

	result := timeline
	if len(summary) > 0 {
		result += "  " + strings.Join(summary, ", ")
	}

	// Add date range if we have both
	if !startTime.IsZero() && !endTime.IsZero() {
		dateRange := fmt.Sprintf("%s ─ %s",
			startTime.Format("Jan 2"),
			endTime.Format("Jan 2"))
		// Only add date range if we have room
		if len(result)+len(dateRange)+4 < maxWidth {
			result += "\n" + r.NewStyle().Foreground(t.Subtext).Render(dateRange)
		}
	}

	// Truncate if needed (UTF-8 safe using runewidth)
	result = truncateRunesHelper(result, maxWidth, "...")

	return result
}

// renderEmpty renders an empty state message
func (h *HistoryModel) renderEmpty(msg string) string {
	t := h.theme
	style := t.Renderer.NewStyle().
		Width(h.width).
		Height(h.height).
		Align(lipgloss.Center, lipgloss.Center).
		Foreground(t.Secondary)

	return style.Render(msg + "\n\nPress h to close")
}

// renderHeader renders the filter bar, statistics, and title (bv-y5sx)
func (h *HistoryModel) renderHeader() string {
	t := h.theme

	titleStyle := t.Renderer.NewStyle().
		Bold(true).
		Foreground(t.Primary).
		Padding(0, 1)

	// Show view mode indicator with icons (bv-tl3n, bv-kvlx)
	// Icons: ◉ for git-centric (commits), ◈ for bead-centric (beads)
	var modeIcon, modeLabel string
	switch h.viewMode {
	case historyModeGit:
		modeIcon = "◉"
		modeLabel = "Git"
	case historyModeOrphans:
		modeIcon = "◎"
		modeLabel = "Orphans"
	case historyModeHotspots:
		modeIcon = "🔥"
		modeLabel = "Hotspots"
	default:
		modeIcon = "◈"
		modeLabel = "Beads"
	}

	// Check for transition flash effect (bv-kvlx)
	// Show highlight for 150ms after mode toggle.
	// Note: Since Bubble Tea only re-renders on Update, the flash shows during the
	// render immediately after toggle, and clears on subsequent renders. If no user
	// input occurs, the flash persists until next action - this is acceptable TUI behavior.
	isTransitioning := !h.modeChangedAt.IsZero() && time.Since(h.modeChangedAt) <= 150*time.Millisecond

	modeStyle := t.Renderer.NewStyle().
		Bold(true).
		Padding(0, 1)

	if isTransitioning {
		// Flash effect: bright background with contrasting text
		modeStyle = modeStyle.
			Background(t.Primary).
			Foreground(lipgloss.AdaptiveColor{Light: "#ffffff", Dark: "#1a1a2e"})
	} else {
		// Normal mode: just colored text
		modeStyle = modeStyle.Foreground(t.InProgress)
	}

	modeIndicator := fmt.Sprintf("%s %s", modeIcon, modeLabel)
	title := titleStyle.Render("HISTORY") + modeStyle.Render(modeIndicator)

	// Search input or close hint (bv-nkrj)
	var rightContent string
	if h.searchActive {
		// Show search input
		searchStyle := t.Renderer.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Primary).
			Padding(0, 1)

		modeLabel := t.Renderer.NewStyle().
			Foreground(t.Secondary).
			Render(fmt.Sprintf("[%s] ", h.GetSearchModeName()))

		inputView := h.searchInput.View()
		searchBox := searchStyle.Render(modeLabel + inputView)

		escHint := t.Renderer.NewStyle().
			Foreground(t.Muted).
			Padding(0, 1).
			Render("[Esc] cancel")

		rightContent = searchBox + escHint
	} else {
		// Show close hint and search hint
		rightContent = t.Renderer.NewStyle().
			Foreground(t.Muted).
			Padding(0, 1).
			Render("[/] search  [h] close")
	}

	// Combine title line with spacing and clamp all header rows to h.width so
	// lipgloss.JoinVertical never widens the entire view past narrow widths (e.g. 60 cols).
	maxW := h.width
	if maxW < 1 {
		maxW = 1
	}
	clampLine := func(s string) string {
		if ansi.StringWidth(s) > maxW {
			return ansi.Truncate(s, maxW, "…")
		}
		return s
	}
	titleLineSpacerWidth := maxW - lipgloss.Width(title) - lipgloss.Width(rightContent)
	if titleLineSpacerWidth < 1 {
		titleLineSpacerWidth = 1
	}
	titleLineSpacer := strings.Repeat(" ", titleLineSpacerWidth)
	titleLine := clampLine(lipgloss.JoinHorizontal(lipgloss.Top, title, titleLineSpacer, rightContent))

	// Build stats line (bv-y5sx)
	statsLine := clampLine(h.renderStatsLine())

	// Build filter status line (bv-y5sx)
	filterLine := clampLine(h.renderFilterLine())

	// Add separator line
	separatorWidth := maxW
	separator := t.Renderer.NewStyle().
		Foreground(t.Muted).
		Width(maxW).
		Render(strings.Repeat("─", separatorWidth))

	return lipgloss.JoinVertical(lipgloss.Left, titleLine, statsLine, filterLine, separator)
}

// renderStatsLine renders the statistics badges line (bv-y5sx)
func (h *HistoryModel) renderStatsLine() string {
	if h.report == nil {
		return ""
	}

	t := h.theme
	stats := h.report.Stats

	// Badge style - subtle background with contrasting text
	badgeStyle := t.Renderer.NewStyle().
		Foreground(t.Secondary).
		Padding(0, 1)

	// Value style - highlighted
	valueStyle := t.Renderer.NewStyle().
		Foreground(t.Primary).
		Bold(true)

	// Build stats badges
	var badges []string

	// Beads with commits
	beadsBadge := badgeStyle.Render(valueStyle.Render(fmt.Sprintf("%d", stats.BeadsWithCommits)) + " beads")
	badges = append(badges, beadsBadge)

	// Total commits
	commitsBadge := badgeStyle.Render(valueStyle.Render(fmt.Sprintf("%d", stats.TotalCommits)) + " commits")
	badges = append(badges, commitsBadge)

	// Unique authors
	authorsBadge := badgeStyle.Render(valueStyle.Render(fmt.Sprintf("%d", stats.UniqueAuthors)) + " authors")
	badges = append(badges, authorsBadge)

	// Average cycle time (if available)
	if stats.AvgCycleTimeDays != nil {
		cycleStr := formatCycleTime(*stats.AvgCycleTimeDays)
		cycleBadge := badgeStyle.Render("⌀ " + valueStyle.Render(cycleStr) + " cycle")
		badges = append(badges, cycleBadge)
	}

	// Commits per bead
	if stats.AvgCommitsPerBead > 0 {
		cpdBadge := badgeStyle.Render(valueStyle.Render(fmt.Sprintf("%.1f", stats.AvgCommitsPerBead)) + " commits/bead")
		badges = append(badges, cpdBadge)
	}

	// Feedback applied stats (W29-3)
	if fb := stats.FeedbackApplied; fb != nil && (fb.Confirmed > 0 || fb.Rejected > 0 || fb.Ignored > 0) {
		var fbParts []string
		if fb.Confirmed > 0 {
			fbParts = append(fbParts, fmt.Sprintf("✓%d", fb.Confirmed))
		}
		if fb.Rejected > 0 {
			fbParts = append(fbParts, fmt.Sprintf("✕%d", fb.Rejected))
		}
		if fb.Ignored > 0 {
			fbParts = append(fbParts, fmt.Sprintf("⊘%d", fb.Ignored))
		}
		fbBadge := badgeStyle.Render(valueStyle.Render(strings.Join(fbParts, "/")) + " feedback")
		badges = append(badges, fbBadge)
	}

	// Orphan commits count (W29-3)
	if len(h.orphans) > 0 {
		orphBadge := badgeStyle.Render(valueStyle.Render(fmt.Sprintf("%d", len(h.orphans))) + fmt.Sprintf(" orphans (%.0f%%)", h.orphanRatio*100))
		badges = append(badges, orphBadge)
	}

	// Join with bullet separator
	separator := t.Renderer.NewStyle().Foreground(t.Muted).Render(" • ")
	return strings.Join(badges, separator)
}

// renderFilterLine renders the current filter status (bv-y5sx)
func (h *HistoryModel) renderFilterLine() string {
	t := h.theme

	filterStyle := t.Renderer.NewStyle().
		Foreground(t.Muted).
		Italic(true).
		Padding(0, 1)

	activeFilterStyle := t.Renderer.NewStyle().
		Foreground(t.Secondary).
		Padding(0, 1)

	var parts []string

	// Build active filters list
	var activeFilters []string
	if h.viewMode != historyModeHotspots && h.authorFilter != "" {
		activeFilters = append(activeFilters, fmt.Sprintf("@%s", h.authorFilter))
	}
	if h.viewMode != historyModeOrphans && h.viewMode != historyModeHotspots && h.minConfidence > 0 {
		activeFilters = append(activeFilters, fmt.Sprintf("≥%.0f%% conf", h.minConfidence*100))
	}
	if query := strings.TrimSpace(h.searchInput.Value()); query != "" {
		activeFilters = append(activeFilters, fmt.Sprintf("\"%s\"", query))
	}

	// Show file filter chip when active (bv-190l)
	if h.viewMode != historyModeOrphans && h.viewMode != historyModeHotspots {
		if h.fileFilter != "" {
			parts = append(parts, activeFilterStyle.Render("File: "+h.fileFilter))
		}
		if h.FileTreeSuppressedForWidth() {
			parts = append(parts, filterStyle.Render("[File tree hidden: widen ≥60 cols]"))
		}
	}

	// Show filter status
	if len(activeFilters) > 0 {
		parts = append(parts, activeFilterStyle.Render("Filter: "+strings.Join(activeFilters, ", ")))
	}

	// Show count based on mode
	if h.viewMode == historyModeHotspots {
		filtered := h.filteredHotspots()
		totalHotspots := len(h.hotspots)
		if len(filtered) != totalHotspots {
			parts = append(parts, filterStyle.Render(fmt.Sprintf("Showing %d/%d hotspot files", len(filtered), totalHotspots)))
		} else {
			parts = append(parts, filterStyle.Render(fmt.Sprintf("Showing all %d hotspot files", totalHotspots)))
		}
	} else if h.viewMode == historyModeOrphans {
		filtered := h.filteredOrphans()
		totalOrphans := len(h.orphans)
		if len(filtered) != totalOrphans {
			parts = append(parts, filterStyle.Render(fmt.Sprintf("Showing %d/%d orphan commits", len(filtered), totalOrphans)))
		} else {
			parts = append(parts, filterStyle.Render(fmt.Sprintf("Showing all %d orphan commits", totalOrphans)))
		}
	} else if h.viewMode == historyModeGit {
		commits := h.GetFilteredCommitList()
		totalCommits := h.totalCommitCount
		if totalCommits < len(h.commitList) {
			totalCommits = len(h.commitList)
		}
		if len(commits) != totalCommits {
			parts = append(parts, filterStyle.Render(fmt.Sprintf("Showing %d/%d commits", len(commits), totalCommits)))
		} else {
			parts = append(parts, filterStyle.Render(fmt.Sprintf("Showing all %d commits", totalCommits)))
		}
	} else {
		totalBeads := 0
		if h.report != nil {
			for _, hist := range h.report.Histories {
				if len(hist.Commits) > 0 {
					totalBeads++
				}
			}
		}
		if len(h.histories) != totalBeads {
			parts = append(parts, filterStyle.Render(fmt.Sprintf("Showing %d/%d beads with commits", len(h.histories), totalBeads)))
		} else {
			parts = append(parts, filterStyle.Render(fmt.Sprintf("Showing all %d beads with commits", len(h.histories))))
		}
	}

	return strings.Join(parts, "  │  ")
}

// formatCycleTime formats cycle time in days to a human-readable string
func formatCycleTime(days float64) string {
	if days < 1 {
		hours := days * 24
		if hours < 1 {
			return fmt.Sprintf("%.0fm", hours*60)
		}
		return fmt.Sprintf("%.1fh", hours)
	}
	if days < 7 {
		return fmt.Sprintf("%.1fd", days)
	}
	weeks := days / 7
	return fmt.Sprintf("%.1fw", weeks)
}

func clampHistoryPanelContent(lines []string, innerWidth, innerHeight int) string {
	if innerWidth < 1 {
		innerWidth = 1
	}
	if innerHeight < 1 {
		innerHeight = 1
	}
	clamped := make([]string, 0, innerHeight)
	for _, line := range lines {
		for _, sub := range strings.Split(line, "\n") {
			if lipgloss.Width(sub) > innerWidth {
				sub = ansi.Truncate(sub, innerWidth, "…")
			}
			clamped = append(clamped, sub)
			if len(clamped) >= innerHeight {
				break
			}
		}
		if len(clamped) >= innerHeight {
			break
		}
	}
	for len(clamped) < innerHeight {
		clamped = append(clamped, "")
	}
	return strings.Join(clamped, "\n")
}

// renderListPanel renders the left panel with bead list
func (h *HistoryModel) renderListPanel(width, height int) string {
	t := h.theme

	// Panel border style based on focus
	borderColor := t.Muted
	if h.mainPaneFocused(historyFocusList) {
		borderColor = t.Primary
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width - 2). // Account for border
		Height(height - 2)

	// Column header
	headerStyle := t.Renderer.NewStyle().
		Bold(true).
		Foreground(t.Primary).
		Width(width - 4)
	header := headerStyle.Render("BEADS WITH HISTORY")

	// Build list content
	var lines []string
	lines = append(lines, header)
	sepWidth := width - 4
	if sepWidth < 1 {
		sepWidth = 1
	}
	lines = append(lines, strings.Repeat("─", sepWidth))

	visibleItems := height - 5 // Account for header, separator, border
	if visibleItems < 1 {
		visibleItems = 1
	}

	for i := h.scrollOffset; i < len(h.histories) && i < h.scrollOffset+visibleItems; i++ {
		hist := h.histories[i]
		line := h.renderBeadLine(i, hist, width-4)
		lines = append(lines, line)
	}

	// Pad with empty lines if needed
	for len(lines) < height-2 {
		lines = append(lines, "")
	}

	content := clampHistoryPanelContent(lines, width-2, height-2)
	return panelStyle.Render(content)
}

// renderBeadLine renders a single bead in the list
func (h *HistoryModel) renderBeadLine(idx int, hist correlation.BeadHistory, width int) string {
	t := h.theme

	selected := idx == h.selectedBead

	// Indicator
	indicator := "  "
	if selected {
		indicator = "▸ "
	}

	// Status icon
	statusIcon := "○"
	switch hist.Status {
	case "closed":
		statusIcon = "✓"
	case "in_progress":
		statusIcon = "●"
	}

	// Commit count
	commitCount := fmt.Sprintf("%d commits", len(hist.Commits))

	// Event count badge (bv-7k8p) - shows lifecycle events if any
	eventBadge := ""
	if len(hist.Events) > 0 {
		eventBadge = renderCompactEventBadge(len(hist.Events), t)
	}

	// Cass session indicator badge (bv-pr1l)
	sessionBadge := ""
	if sessionCount := h.sessionCountForBead(hist.BeadID); sessionCount > 0 {
		sessionBadge = t.Renderer.NewStyle().Foreground(t.InProgress).Render(fmt.Sprintf("🤖%d", sessionCount))
	}

	// Calculate space for badges
	badgeWidth := 0
	if eventBadge != "" {
		badgeWidth += lipgloss.Width(eventBadge) + 1
	}
	if sessionBadge != "" {
		badgeWidth += lipgloss.Width(sessionBadge) + 1
	}

	// Truncate title (accounting for idStyle Width(12))
	maxTitleLen := width - 12 - lipgloss.Width(indicator) - lipgloss.Width(statusIcon) - lipgloss.Width(commitCount) - badgeWidth - 3
	if maxTitleLen < 4 {
		maxTitleLen = 4
	}
	title := truncateRunesHelper(hist.Title, maxTitleLen, "…")

	// Build line
	idStyle := t.Renderer.NewStyle().Foreground(t.Secondary).Width(12)
	titleStyle := t.Renderer.NewStyle().Width(maxTitleLen)
	countStyle := t.Renderer.NewStyle().Foreground(t.Muted).Align(lipgloss.Right)

	if selected && h.mainPaneFocused(historyFocusList) {
		idStyle = idStyle.Bold(true).Foreground(t.Primary)
		titleStyle = titleStyle.Bold(true)
	}

	// Include event and session badges if present
	countPart := countStyle.Render(commitCount)
	if eventBadge != "" {
		countPart = countPart + " " + eventBadge
	}
	if sessionBadge != "" {
		countPart = countPart + " " + sessionBadge
	}

	line := fmt.Sprintf("%s%s %s %s %s",
		indicator,
		statusIcon,
		idStyle.Render(hist.BeadID),
		titleStyle.Render(title),
		countPart,
	)

	return line
}

// renderFileTreePanel renders the file tree panel (bv-190l)
func (h *HistoryModel) renderFileTreePanel(width, height int) string {
	t := h.theme

	// Panel border style based on focus
	borderColor := t.Muted
	if h.FileTreeHasFocus() {
		borderColor = t.Primary
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width - 2).
		Height(height - 2)

	// Header with filter indicator
	headerText := "FILES"
	if h.fileFilter != "" {
		headerText = fmt.Sprintf("FILES [%s]", truncate(h.fileFilter, 15))
	}
	headerStyle := t.Renderer.NewStyle().
		Bold(true).
		Foreground(t.Primary).
		Width(width - 4)
	header := headerStyle.Render(headerText)

	var lines []string
	lines = append(lines, header)
	sepWidth := width - 4
	if sepWidth < 1 {
		sepWidth = 1
	}
	lines = append(lines, strings.Repeat("─", sepWidth))

	// Build flat file list if needed
	if len(h.flatFileList) == 0 && len(h.fileTree) > 0 {
		h.rebuildFlatFileList()
	}

	// Compute optional file intelligence footer (blast-radius impact + co-changed files, W28-1)
	var intelLines []string
	if h.fileLookup != nil && height >= 12 {
		if sel := h.SelectedFileNode(); sel != nil && !sel.IsDir && sel.Path != "" {
			innerW := max(10, width-4)
			if impact := h.fileLookup.ImpactAnalysisAt([]string{sel.Path}, h.effectiveNow()); impact != nil && len(impact.AffectedBeads) > 0 {
				riskColor := t.Open
				switch strings.ToLower(impact.RiskLevel) {
				case "high", "critical":
					riskColor = t.Blocked
				case "medium":
					riskColor = t.Feature
				}
				riskBadge := t.Renderer.NewStyle().Foreground(riskColor).Bold(true).Render(strings.ToUpper(impact.RiskLevel))
				openCnt, recentClosedCnt := 0, 0
				ids := make([]string, 0, min(3, len(impact.AffectedBeads)))
				for i, ab := range impact.AffectedBeads {
					st := strings.ToLower(strings.TrimSpace(ab.Status))
					if st == "closed" || st == "tombstone" {
						recentClosedCnt++
					} else {
						openCnt++
					}
					if i < 3 {
						ids = append(ids, ab.BeadID)
					}
				}
				more := ""
				if len(impact.AffectedBeads) > len(ids) {
					more = fmt.Sprintf(" +%d", len(impact.AffectedBeads)-len(ids))
				}
				countSummary := fmt.Sprintf("%d affected", len(impact.AffectedBeads))
				switch {
				case openCnt > 0 && recentClosedCnt > 0:
					countSummary = fmt.Sprintf("%d open, %d recent", openCnt, recentClosedCnt)
				case openCnt > 0:
					countSummary = fmt.Sprintf("%d open", openCnt)
				case recentClosedCnt > 0:
					countSummary = fmt.Sprintf("%d recent", recentClosedCnt)
				}
				riskLine := fmt.Sprintf("Blast: %s (%s: %s%s)", riskBadge, countSummary, strings.Join(ids, ", "), more)
				intelLines = append(intelLines, ansi.Truncate(riskLine, innerW, "…"))
			}
			if co := h.fileLookup.GetRelatedFiles(sel.Path, 0.3, 3); co != nil && len(co.RelatedFiles) > 0 {
				var relParts []string
				for _, rf := range co.RelatedFiles {
					relParts = append(relParts, fmt.Sprintf("%s %.0f%%", filepath.Base(rf.FilePath), rf.Correlation*100))
				}
				coLine := t.Renderer.NewStyle().Foreground(t.Secondary).Render("Co-change: " + strings.Join(relParts, ", "))
				intelLines = append(intelLines, ansi.Truncate(coLine, innerW, "…"))
			}
		}
	}

	footerReserve := 0
	if len(intelLines) > 0 {
		footerReserve = len(intelLines) + 1 // separator + intel lines
	}
	visibleItems := height - 5 - footerReserve
	if visibleItems < 1 {
		visibleItems = 1
		intelLines = nil
	}

	// Adjust scroll to keep selection visible
	if h.selectedFileIdx < h.fileTreeScroll {
		h.fileTreeScroll = h.selectedFileIdx
	}
	if h.selectedFileIdx >= h.fileTreeScroll+visibleItems {
		h.fileTreeScroll = h.selectedFileIdx - visibleItems + 1
	}

	for i := h.fileTreeScroll; i < len(h.flatFileList) && i < h.fileTreeScroll+visibleItems; i++ {
		node := h.flatFileList[i]
		line := h.renderFileTreeLine(i, node, width-4)
		lines = append(lines, line)
	}

	if len(intelLines) > 0 {
		lines = append(lines, strings.Repeat("─", sepWidth))
		lines = append(lines, intelLines...)
	}

	// Pad with empty lines
	content := clampHistoryPanelContent(lines, width-2, height-2)
	return panelStyle.Render(content)
}

// renderFileTreeLine renders a single file tree node (bv-190l)
func (h *HistoryModel) renderFileTreeLine(idx int, node *FileTreeNode, width int) string {
	t := h.theme

	selected := idx == h.selectedFileIdx
	isFiltered := node.Path == h.fileFilter

	// Indentation
	indent := strings.Repeat("  ", node.Level)

	// Indicator
	indicator := "  "
	if selected && h.fileTreeFocus {
		indicator = "▸ "
	}

	// Expand/collapse icon for directories
	icon := "  "
	if node.IsDir {
		if node.Expanded {
			icon = "▼ "
		} else {
			icon = "▶ "
		}
	} else {
		icon = "  "
	}

	// Change count + hotspot contention indicator
	countStr := fmt.Sprintf("(%d)", node.ChangeCount)
	hotspotTag := ""
	hotspotStyled := ""
	if !node.IsDir {
		cleanPath := strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(node.Path, "\\", "/"), "./"), "/")
		openCnt := h.hotspotOpenCounts[cleanPath]
		totalCnt := h.hotspotTotalCounts[cleanPath]
		if openCnt >= 2 {
			hotspotTag = fmt.Sprintf(" 🔥%d", openCnt)
			hotspotStyled = t.Renderer.NewStyle().Foreground(t.Blocked).Bold(true).Render(hotspotTag)
		} else if totalCnt >= 2 {
			hotspotTag = fmt.Sprintf(" ·%db", totalCnt)
			hotspotStyled = t.Renderer.NewStyle().Foreground(t.Feature).Render(hotspotTag)
		}
	}

	// Calculate max name length
	maxNameLen := width - len(indent) - lipgloss.Width(indicator) - lipgloss.Width(icon) - len(countStr) - lipgloss.Width(hotspotTag) - 2
	if maxNameLen < 5 {
		maxNameLen = 5
	}

	name := truncateRunesHelper(node.Name, maxNameLen, "…")

	// Styling
	nameStyle := t.Renderer.NewStyle()
	countStyle := t.Renderer.NewStyle().Foreground(t.Muted)

	if node.IsDir {
		nameStyle = nameStyle.Foreground(t.Secondary)
	}
	if isFiltered {
		nameStyle = nameStyle.Bold(true).Foreground(t.Closed) // Green for active filter
	}
	if selected && h.fileTreeFocus {
		nameStyle = nameStyle.Bold(true)
		if !isFiltered {
			nameStyle = nameStyle.Foreground(t.Primary)
		}
	}

	line := fmt.Sprintf("%s%s%s%s %s%s",
		indent,
		indicator,
		icon,
		nameStyle.Render(name),
		countStyle.Render(countStr),
		hotspotStyled,
	)

	return line
}

// renderDetailPanel renders the right panel with commit details (bv-9fk1 enhanced)
func (h *HistoryModel) renderDetailPanel(width, height int) string {
	t := h.theme

	// Panel border style based on focus
	borderColor := t.Muted
	if h.mainPaneFocused(historyFocusDetail) {
		borderColor = t.Primary
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width - 2).
		Height(height - 2)

	hist := h.SelectedHistory()
	if hist == nil {
		return panelStyle.Render("No bead selected")
	}

	// Header
	headerStyle := t.Renderer.NewStyle().
		Bold(true).
		Foreground(t.Primary)
	header := headerStyle.Render("COMMIT DETAILS")

	// Bead info with status indicator
	statusIcon := "○"
	switch hist.Status {
	case "closed":
		statusIcon = "✓"
	case "in_progress":
		statusIcon = "●"
	}
	beadInfo := fmt.Sprintf("%s %s: %s", statusIcon, hist.BeadID, hist.Title)
	if width > 10 {
		beadInfo = truncateRunesHelper(beadInfo, width-6, "…")
	} else {
		beadInfo = truncateRunesHelper(beadInfo, 5, "…")
	}
	beadInfoStyle := t.Renderer.NewStyle().Foreground(t.Secondary)

	var lines []string
	lines = append(lines, header)
	lines = append(lines, beadInfoStyle.Render(beadInfo))
	if sessionCount := h.sessionCountForBead(hist.BeadID); sessionCount > 0 {
		sessionInfo := fmt.Sprintf("🤖 %d cass session(s) — press V to preview", sessionCount)
		if width > 10 {
			sessionInfo = truncateRunesHelper(sessionInfo, width-6, "…")
		}
		lines = append(lines, t.Renderer.NewStyle().Foreground(t.InProgress).Render(sessionInfo))
	}
	if related := h.relatedBeadsFor(hist.BeadID); len(related) > 0 {
		parts := make([]string, 0, len(related))
		for _, r := range related {
			parts = append(parts, fmt.Sprintf("%s (%d%%)", r.BeadID, r.Relevance))
		}
		relInfo := "🔗 Related: " + strings.Join(parts, ", ")
		if width > 10 {
			relInfo = truncateRunesHelper(relInfo, width-6, "…")
		}
		lines = append(lines, t.Renderer.NewStyle().Foreground(t.Feature).Render(relInfo))
	}
	if peers := h.clusterPeersByBead[hist.BeadID]; len(peers) > 0 {
		shown := peers
		extra := ""
		if len(shown) > 3 {
			extra = fmt.Sprintf(" +%d", len(shown)-3)
			shown = shown[:3]
		}
		clusterInfo := "🕸 Cluster: " + strings.Join(shown, ", ") + extra
		if width > 10 {
			clusterInfo = truncateRunesHelper(clusterInfo, width-6, "…")
		}
		lines = append(lines, t.Renderer.NewStyle().Foreground(t.Feature).Render(clusterInfo))
	}
	detailSepWidth := width - 4
	if detailSepWidth < 1 {
		detailSepWidth = 1
	}
	lines = append(lines, strings.Repeat("─", detailSepWidth))

	// === TEMPORAL CAUSALITY & WAIT ANALYSIS SECTION (W30-2) ===
	if h.showCausality {
		lines = append(lines, h.renderCausalitySection(hist.BeadID, width-4)...)
		lines = append(lines, strings.Repeat("─", detailSepWidth))
	}

	// === LIFECYCLE EVENTS SECTION (bv-7k8p) ===
	// Show compact timeline of lifecycle events if available
	if len(hist.Events) > 0 {
		// Limit events section to ~4 lines to leave room for commits
		maxEventLines := 5
		eventLines := h.renderEventsSection(hist.Events, width-4, maxEventLines)
		lines = append(lines, eventLines...)
		lines = append(lines, "") // Spacer before commits
	}

	// Calculate aggregate stats for footer (bv-9fk1)
	var totalFiles, totalAdd, totalDel int
	var totalConf float64
	uniqueFiles := make(map[string]bool)
	for _, commit := range hist.Commits {
		totalConf += commit.Confidence
		for _, f := range commit.Files {
			uniqueFiles[f.Path] = true
			totalAdd += f.Insertions
			totalDel += f.Deletions
		}
	}
	totalFiles = len(uniqueFiles)
	avgConf := 0.0
	if len(hist.Commits) > 0 {
		avgConf = totalConf / float64(len(hist.Commits))
	}

	// Reserve space for footer (3 lines: separator + stats + hint)
	footerHeight := 3
	maxBodyLines := height - 2 - footerHeight
	if maxBodyLines < 1 {
		maxBodyLines = 1
	}
	availCommitLines := maxBodyLines - len(lines)
	if availCommitLines < 4 {
		availCommitLines = 4
	}

	// Render commits windowed around h.selectedCommit so J/K scrolling reveals later commits
	if len(hist.Commits) > 0 {
		selIdx := h.selectedCommit
		if selIdx < 0 {
			selIdx = 0
		} else if selIdx >= len(hist.Commits) {
			selIdx = len(hist.Commits) - 1
		}

		renderedCommits := make([][]string, len(hist.Commits))
		for i, commit := range hist.Commits {
			isSelected := i == selIdx && h.mainPaneFocused(historyFocusDetail)
			renderedCommits[i] = h.renderCommitDetail(commit, width-4, isSelected)
		}

		startIdx := 0
		for startIdx < selIdx {
			used := 0
			if startIdx > 0 {
				used++
			}
			if selIdx < len(hist.Commits)-1 {
				used++
			}
			for i := startIdx; i <= selIdx; i++ {
				if i > startIdx {
					used++
				}
				used += len(renderedCommits[i])
			}
			if used <= availCommitLines {
				break
			}
			startIdx++
		}

		endIdx := selIdx
		for endIdx+1 < len(hist.Commits) {
			candEnd := endIdx + 1
			used := 0
			if startIdx > 0 {
				used++
			}
			if candEnd < len(hist.Commits)-1 {
				used++
			}
			for i := startIdx; i <= candEnd; i++ {
				if i > startIdx {
					used++
				}
				used += len(renderedCommits[i])
			}
			if used > availCommitLines {
				break
			}
			endIdx = candEnd
		}

		scrollIndicatorStyle := t.Renderer.NewStyle().Foreground(t.Muted).Italic(true)
		if startIdx > 0 {
			lines = append(lines, scrollIndicatorStyle.Render(fmt.Sprintf("↑ %d earlier commit(s)", startIdx)))
		}
		for i := startIdx; i <= endIdx; i++ {
			lines = append(lines, renderedCommits[i]...)
			if i < endIdx {
				lines = append(lines, "") // Spacer between commits
			}
		}
		if rem := len(hist.Commits) - 1 - endIdx; rem > 0 {
			lines = append(lines, scrollIndicatorStyle.Render(fmt.Sprintf("↓ %d more commit(s)", rem)))
		}
	}

	// Pad content to push footer to bottom
	for len(lines) < maxBodyLines {
		lines = append(lines, "")
	}

	// Truncate content if too long (before adding footer)
	if len(lines) > maxBodyLines {
		lines = lines[:maxBodyLines]
	}

	// === STATS FOOTER (bv-9fk1) ===
	lines = append(lines, strings.Repeat("─", detailSepWidth))

	// Stats line
	statsStyle := t.Renderer.NewStyle().Foreground(t.Muted)
	confStyle := t.Renderer.NewStyle()
	switch {
	case avgConf >= 0.8:
		confStyle = confStyle.Foreground(t.Open)
	case avgConf >= 0.5:
		confStyle = confStyle.Foreground(t.Secondary)
	default:
		confStyle = confStyle.Foreground(t.Muted)
	}

	var statsItems []string
	statsItems = append(statsItems, fmt.Sprintf("%d commits", len(hist.Commits)))
	statsItems = append(statsItems, fmt.Sprintf("%d files", totalFiles))
	if totalAdd > 0 || totalDel > 0 {
		addStr := t.Renderer.NewStyle().Foreground(t.Open).Render(fmt.Sprintf("+%d", totalAdd))
		delStr := t.Renderer.NewStyle().Foreground(t.Closed).Render(fmt.Sprintf("-%d", totalDel))
		statsItems = append(statsItems, addStr+"/"+delStr)
	}
	statsItems = append(statsItems, confStyle.Render(fmt.Sprintf("%.0f%% avg", avgConf*100)))

	statsLine := statsStyle.Render(strings.Join(statsItems, " • "))
	lines = append(lines, statsLine)

	// Navigation hint (bv-xf4p: added o and g keys; W28-1: added +/-/x correlation feedback)
	hintStyle := t.Renderer.NewStyle().Foreground(ColorFooterHint).Italic(true)
	lines = append(lines, hintStyle.Render("J/K:nav  +/-:confirm/reject  x:ignore  y:copy  o:open  g:graph"))

	content := clampHistoryPanelContent(lines, width-2, height-2)
	return panelStyle.Render(content)
}

// renderCommitDetail renders details for a single commit (bv-9fk1 enhanced)
func (h *HistoryModel) renderCommitDetail(commit correlation.CorrelatedCommit, width int, selected bool) []string {
	t := h.theme
	var lines []string

	// Selection indicator
	indicator := "  "
	if selected {
		indicator = "▸ "
	}

	// === COMMIT HEADER ===
	// Type icon + SHA + relative time
	typeIcon := commitTypeIndicator(commit.Message)
	if typeIcon != "" {
		typeIcon += " "
	}

	shaStyle := t.Renderer.NewStyle().Foreground(t.Primary)
	if selected {
		shaStyle = shaStyle.Bold(true)
	}

	relTime := relativeTimeAt(commit.Timestamp, h.effectiveNow())
	relTimeStyle := t.Renderer.NewStyle().Foreground(t.Muted).Italic(true)

	// Header line: [indicator] [icon] SHA (relative time)
	headerLine := fmt.Sprintf("%s%s%s %s",
		indicator,
		typeIcon,
		shaStyle.Render(commit.ShortSHA),
		relTimeStyle.Render("("+relTime+")"),
	)
	lines = append(lines, headerLine)

	// === AUTHOR LINE ===
	// [Initials] Author Name • absolute date
	initials := authorInitials(commit.Author)
	initialsStyle := t.Renderer.NewStyle().
		Foreground(t.Base.GetForeground()).
		Background(t.Muted).
		Padding(0, 1).
		Bold(true)
	authorStyle := t.Renderer.NewStyle().Foreground(t.Secondary)
	dateStr := commit.Timestamp.Format("2006-01-02 15:04")

	authorLine := fmt.Sprintf("    %s %s • %s",
		initialsStyle.Render(initials),
		authorStyle.Render(commit.Author),
		dateStr,
	)
	// Use lipgloss.Width for accurate visual width (handles ANSI escape codes)
	if width > 10 && lipgloss.Width(authorLine) > width-2 {
		// Truncate author name if needed
		maxAuthor := width - 30
		if maxAuthor < 10 {
			maxAuthor = 10
		}
		authorName := truncateRunesHelper(commit.Author, maxAuthor, "…")
		authorLine = fmt.Sprintf("    %s %s • %s",
			initialsStyle.Render(initials),
			authorStyle.Render(authorName),
			dateStr,
		)
	}
	lines = append(lines, authorLine)

	// === MESSAGE ===
	// Parse conventional commit for better display
	cc := parseConventionalCommit(commit.Message)

	if cc.IsConventional {
		// Show type badge + subject
		typeBadgeStyle := t.Renderer.NewStyle().
			Foreground(t.Primary).
			Bold(true)
		var scopeStr string
		if cc.Scope != "" {
			scopeStr = "(" + cc.Scope + ")"
		}
		breakingStr := ""
		if cc.Breaking {
			breakingStr = t.Renderer.NewStyle().Foreground(t.Closed).Bold(true).Render("!")
		}
		typeLine := fmt.Sprintf("    %s%s%s: %s",
			typeBadgeStyle.Render(cc.Type),
			scopeStr,
			breakingStr,
			truncate(cc.Subject, width-len(cc.Type)-len(scopeStr)-10),
		)
		lines = append(lines, typeLine)
	} else {
		// Non-conventional: just show the message
		msgLine := fmt.Sprintf("    %s", truncate(cc.Subject, width-6))
		lines = append(lines, msgLine)
	}

	// === CONFIDENCE & METHOD ===
	confStyle := t.Renderer.NewStyle()
	switch {
	case commit.Confidence >= 0.8:
		confStyle = confStyle.Foreground(t.Open) // Green
	case commit.Confidence >= 0.5:
		confStyle = confStyle.Foreground(t.Secondary) // Yellow/neutral
	default:
		confStyle = confStyle.Foreground(t.Muted) // Gray
	}

	methodStr := methodLabel(commit.Method)
	confirmedBadge := ""
	if commit.Confirmed {
		confirmedBadge = " " + t.Renderer.NewStyle().Foreground(t.Open).Bold(true).Render("✓ confirmed")
	}
	confLine := fmt.Sprintf("    %s %s%s",
		confStyle.Render(fmt.Sprintf("%.0f%% confidence", commit.Confidence*100)),
		t.Renderer.NewStyle().Foreground(t.Muted).Render(methodStr),
		confirmedBadge,
	)
	lines = append(lines, confLine)

	// === CORRELATION SIGNAL EXPLANATION (W29-3) ===
	if exp := correlation.NewScorer().BuildExplanation(commit, commit.BeadID); len(exp.Signals) > 0 {
		sigParts := make([]string, 0, min(4, len(exp.Signals)))
		for i, sig := range exp.Signals {
			if i >= 4 {
				break
			}
			sign := "+"
			if sig.Weight < 0 {
				sign = ""
			}
			sigParts = append(sigParts, fmt.Sprintf("%s%d %s", sign, sig.Weight, sig.Type))
		}
		sigText := "    Signals: " + strings.Join(sigParts, " • ")
		if width > 10 {
			sigText = truncateRunesHelper(sigText, width-4, "…")
		}
		lines = append(lines, t.Renderer.NewStyle().Foreground(t.Muted).Render(sigText))
	}

	// === FILE CHANGES ===
	if len(commit.Files) > 0 {
		// File summary header
		var totalAdd, totalDel int
		for _, f := range commit.Files {
			totalAdd += f.Insertions
			totalDel += f.Deletions
		}

		fileSummary := fmt.Sprintf("    %d file(s)",
			len(commit.Files),
		)
		if totalAdd > 0 || totalDel > 0 {
			addStyle := t.Renderer.NewStyle().Foreground(t.Open)
			delStyle := t.Renderer.NewStyle().Foreground(t.Closed)
			fileSummary += fmt.Sprintf(" %s %s",
				addStyle.Render(fmt.Sprintf("+%d", totalAdd)),
				delStyle.Render(fmt.Sprintf("-%d", totalDel)),
			)
		}
		lines = append(lines, fileSummary)

		// Group files by directory and show (max 5 files)
		groups := groupFilesByDirectory(commit.Files)
		fileCount := 0
		maxFiles := 5

		for _, group := range groups {
			if fileCount >= maxFiles {
				moreCount := len(commit.Files) - fileCount
				moreStyle := t.Renderer.NewStyle().Foreground(t.Muted).Italic(true)
				lines = append(lines, moreStyle.Render(fmt.Sprintf("      +%d more files...", moreCount)))
				break
			}

			for _, f := range group.Files {
				if fileCount >= maxFiles {
					break
				}

				// Get just filename from path
				filename := f.Path
				lastSlash := strings.LastIndex(f.Path, "/")
				if lastSlash >= 0 && lastSlash < len(f.Path)-1 {
					filename = f.Path[lastSlash+1:]
				}

				// Action icon and color
				actionIcon := fileActionIcon(f.Action)
				actionColor := fileActionColor(f.Action, t)
				actionStyle := t.Renderer.NewStyle().Foreground(actionColor)

				// +/- stats if available
				statsStr := ""
				if f.Insertions > 0 || f.Deletions > 0 {
					addStr := t.Renderer.NewStyle().Foreground(t.Open).Render(fmt.Sprintf("+%d", f.Insertions))
					delStr := t.Renderer.NewStyle().Foreground(t.Closed).Render(fmt.Sprintf("-%d", f.Deletions))
					statsStr = fmt.Sprintf(" %s/%s", addStr, delStr)
				}

				fileLine := fmt.Sprintf("      %s %s%s",
					actionStyle.Render(actionIcon),
					truncate(filename, width-15),
					statsStr,
				)
				lines = append(lines, fileLine)
				fileCount++
			}
		}
	}

	return lines
}

// Helper functions

func methodLabel(method correlation.CorrelationMethod) string {
	switch method {
	case correlation.MethodCoCommitted:
		return "(co-committed)"
	case correlation.MethodExplicitID:
		return "(explicit ID)"
	case correlation.MethodTemporalAuthor:
		return "(temporal)"
	default:
		return ""
	}
}

// Commit detail enhancement helpers (bv-9fk1)

// authorInitials extracts initials from an author name (e.g., "John Doe" -> "JD")
func authorInitials(name string) string {
	if name == "" {
		return "??"
	}
	parts := strings.Fields(name)
	if len(parts) == 0 {
		return "??"
	}
	if len(parts) == 1 {
		// Single name - take first two runes (Unicode-safe)
		runes := []rune(parts[0])
		if len(runes) >= 2 {
			return strings.ToUpper(string(runes[:2]))
		}
		return strings.ToUpper(string(runes))
	}
	// Multi-part name - first rune of first and last parts
	first := string([]rune(parts[0])[0])
	last := string([]rune(parts[len(parts)-1])[0])
	return strings.ToUpper(first + last)
}

// relativeTime formats a time as a relative string (e.g., "2d ago", "3h ago")
func relativeTime(t time.Time) string {
	return relativeTimeAt(t, time.Now())
}

func relativeTimeAt(t, now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	diff := now.Sub(t)

	if diff < 0 {
		return "in future"
	}

	switch {
	case diff < time.Minute:
		return "just now"
	case diff < time.Hour:
		mins := int(diff.Minutes())
		return fmt.Sprintf("%dm ago", mins)
	case diff < 24*time.Hour:
		hours := int(diff.Hours())
		return fmt.Sprintf("%dh ago", hours)
	case diff < 7*24*time.Hour:
		days := int(diff.Hours() / 24)
		return fmt.Sprintf("%dd ago", days)
	case diff < 30*24*time.Hour:
		weeks := int(diff.Hours() / 24 / 7)
		return fmt.Sprintf("%dw ago", weeks)
	case diff < 365*24*time.Hour:
		months := int(diff.Hours() / 24 / 30)
		return fmt.Sprintf("%dmo ago", months)
	default:
		years := int(diff.Hours() / 24 / 365)
		return fmt.Sprintf("%dy ago", years)
	}
}

// conventionalCommit holds parsed conventional commit info
type conventionalCommit struct {
	Type           string // feat, fix, docs, etc.
	Scope          string // optional scope in parentheses
	Breaking       bool   // has ! after type/scope
	Subject        string // the description after the colon
	Body           string // everything after first line
	IsConventional bool   // true if successfully parsed
}

// parseConventionalCommit parses a conventional commit message
func parseConventionalCommit(msg string) conventionalCommit {
	result := conventionalCommit{IsConventional: false}

	lines := strings.SplitN(msg, "\n", 2)
	firstLine := strings.TrimSpace(lines[0])
	if len(lines) > 1 {
		result.Body = strings.TrimSpace(lines[1])
	}

	// Match pattern: type(scope)!: description or type!: description or type: description
	// Common types: feat, fix, docs, style, refactor, perf, test, build, ci, chore, revert
	patterns := []string{
		"feat", "fix", "docs", "style", "refactor", "perf", "test",
		"build", "ci", "chore", "revert", "wip",
	}

	for _, prefix := range patterns {
		if strings.HasPrefix(strings.ToLower(firstLine), prefix) {
			rest := firstLine[len(prefix):]

			// Check for scope
			if strings.HasPrefix(rest, "(") {
				endParen := strings.Index(rest, ")")
				if endParen > 0 {
					result.Scope = rest[1:endParen]
					rest = rest[endParen+1:]
				}
			}

			// Check for breaking change indicator
			if strings.HasPrefix(rest, "!") {
				result.Breaking = true
				rest = rest[1:]
			}

			// Check for colon
			if strings.HasPrefix(rest, ":") {
				result.Type = prefix
				result.Subject = strings.TrimSpace(rest[1:])
				result.IsConventional = true
				return result
			}
		}
	}

	// Not conventional - use whole first line as subject
	result.Subject = firstLine
	return result
}

// commitTypeIndicator returns an icon/badge for commit type
func commitTypeIndicator(msg string) string {
	lowerMsg := strings.ToLower(msg)

	// Check for merge commit
	if strings.HasPrefix(lowerMsg, "merge ") {
		return "⊕" // merge symbol
	}

	// Check for revert
	if strings.HasPrefix(lowerMsg, "revert ") {
		return "↩" // revert symbol
	}

	// Check conventional commit type
	cc := parseConventionalCommit(msg)
	if cc.IsConventional {
		switch cc.Type {
		case "feat":
			return "✨" // sparkles for feature
		case "fix":
			return "🐛" // bug for fix
		case "docs":
			return "📝" // docs
		case "refactor":
			return "♻" // refactor
		case "perf":
			return "⚡" // performance
		case "test":
			return "🧪" // test
		case "chore":
			return "🔧" // chore
		case "ci":
			return "🔄" // CI
		case "build":
			return "📦" // build
		case "style":
			return "💄" // style
		}
	}

	return "" // no special indicator
}

// filesByDirectory groups files by their parent directory
type fileGroup struct {
	Dir   string
	Files []correlation.FileChange
}

func groupFilesByDirectory(files []correlation.FileChange) []fileGroup {
	dirMap := make(map[string][]correlation.FileChange)
	var dirOrder []string

	for _, f := range files {
		dir := "."
		lastSlash := strings.LastIndex(f.Path, "/")
		if lastSlash >= 0 {
			dir = f.Path[:lastSlash]
		}

		if _, exists := dirMap[dir]; !exists {
			dirOrder = append(dirOrder, dir)
		}
		dirMap[dir] = append(dirMap[dir], f)
	}

	var groups []fileGroup
	for _, dir := range dirOrder {
		groups = append(groups, fileGroup{
			Dir:   dir,
			Files: dirMap[dir],
		})
	}
	return groups
}

// fileActionColor returns the appropriate theme color for a file action
func fileActionColor(action string, t Theme) lipgloss.TerminalColor {
	switch action {
	case "A":
		return t.Open // green for added
	case "D":
		return t.Closed // red for deleted
	case "M":
		return t.InProgress // yellow/orange for modified
	case "R":
		return t.Secondary // neutral for renamed
	default:
		return t.Muted
	}
}

// fileActionIcon returns an icon for file action
func fileActionIcon(action string) string {
	switch action {
	case "A":
		return "+"
	case "D":
		return "-"
	case "M":
		return "~"
	case "R":
		return "→"
	default:
		return "?"
	}
}

// === Lifecycle Event Helpers (bv-7k8p) ===

// eventTypeIcon returns an icon for a lifecycle event type
func eventTypeIcon(et correlation.EventType) string {
	switch et {
	case correlation.EventCreated:
		return "🆕"
	case correlation.EventClaimed:
		return "👤"
	case correlation.EventClosed:
		return "✓"
	case correlation.EventReopened:
		return "↺"
	case correlation.EventModified:
		return "✎"
	default:
		return "•"
	}
}

// eventTypeColor returns the appropriate theme color for an event type
func eventTypeColor(et correlation.EventType, t Theme) lipgloss.TerminalColor {
	switch et {
	case correlation.EventCreated:
		return t.Primary // new items get primary highlight
	case correlation.EventClaimed:
		return t.InProgress // claimed = in progress
	case correlation.EventClosed:
		return t.Open // closed = success/green
	case correlation.EventReopened:
		return t.Secondary // reopened = warning
	case correlation.EventModified:
		return t.Muted // modifications are low-key
	default:
		return t.Muted
	}
}

// eventTypeLabel returns a human-readable label for an event type
func eventTypeLabel(et correlation.EventType) string {
	switch et {
	case correlation.EventCreated:
		return "Created"
	case correlation.EventClaimed:
		return "Claimed"
	case correlation.EventClosed:
		return "Closed"
	case correlation.EventReopened:
		return "Reopened"
	case correlation.EventModified:
		return "Modified"
	default:
		return string(et)
	}
}

// renderEventsSection renders a compact timeline of lifecycle events (bv-7k8p)
// Returns at most maxLines lines total (header + events + optional "more" line)
func (h *HistoryModel) renderEventsSection(events []correlation.BeadEvent, width int, maxLines int) []string {
	if len(events) == 0 {
		return nil
	}

	t := h.theme
	var lines []string

	// Section header (takes 1 line)
	headerStyle := t.Renderer.NewStyle().
		Foreground(t.Secondary).
		Bold(true)
	lines = append(lines, headerStyle.Render(fmt.Sprintf("LIFECYCLE (%d)", len(events))))

	// Timeline style
	timeStyle := t.Renderer.NewStyle().Foreground(t.Muted).Width(8)
	authorStyle := t.Renderer.NewStyle().Foreground(t.Secondary)

	// Calculate how many events we can show:
	// - 1 line for header
	// - If more events exist than we can show, reserve 1 line for "+N more"
	// - Remaining lines are for events
	availableForEvents := maxLines - 1 // subtract header
	needsMoreLine := len(events) > availableForEvents
	if needsMoreLine {
		availableForEvents-- // reserve line for "+N more"
	}

	// Show most recent events first (reverse chronological for timeline)
	displayed := 0
	for i := len(events) - 1; i >= 0 && displayed < availableForEvents; i-- {
		event := events[i]

		// Event icon with color
		icon := eventTypeIcon(event.EventType)
		iconColor := eventTypeColor(event.EventType, t)
		iconStyle := t.Renderer.NewStyle().Foreground(iconColor)
		coloredIcon := iconStyle.Render(icon)

		// Relative time
		timeStr := relativeTimeAt(event.Timestamp, h.effectiveNow())
		if len(timeStr) > 7 {
			timeStr = timeStr[:7]
		}

		// Author initials
		initials := authorInitials(event.Author)

		// Build event line: "│ ✓ 2d ago JD"
		// Use unicode box drawing for timeline
		connector := "│"
		if i == 0 {
			connector = "└" // Last event (first chronologically)
		}

		eventLine := fmt.Sprintf("%s %s %s %s",
			connector,
			coloredIcon,
			timeStyle.Render(timeStr),
			authorStyle.Render(initials),
		)

		// Truncate if needed
		if lipgloss.Width(eventLine) > width-2 {
			// Simplified version without author
			eventLine = fmt.Sprintf("%s %s %s",
				connector,
				coloredIcon,
				timeStyle.Render(timeStr),
			)
		}

		lines = append(lines, eventLine)
		displayed++
	}

	// Show "+N more" if we couldn't display all events
	if needsMoreLine {
		remaining := len(events) - displayed
		moreStyle := t.Renderer.NewStyle().Foreground(t.Muted).Italic(true)
		lines = append(lines, moreStyle.Render(fmt.Sprintf("  +%d more", remaining)))
	}

	return lines
}

// renderCompactEventBadge renders a compact event count badge for list items (bv-7k8p)
func renderCompactEventBadge(eventCount int, t Theme) string {
	if eventCount == 0 {
		return ""
	}

	badgeStyle := t.Renderer.NewStyle().
		Foreground(t.Secondary)

	return badgeStyle.Render(fmt.Sprintf("⚡%d", eventCount))
}

// Git Mode rendering functions (bv-tl3n)

// renderGitCommitListPanel renders the left panel with commit list in git mode
func (h *HistoryModel) renderGitCommitListPanel(width, height int) string {
	t := h.theme

	// Panel border style based on focus
	borderColor := t.Muted
	if h.mainPaneFocused(historyFocusList) {
		borderColor = t.Primary
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width - 2).
		Height(height - 2)

	// Column header
	headerStyle := t.Renderer.NewStyle().
		Bold(true).
		Foreground(t.Primary).
		Width(width - 4)
	header := headerStyle.Render("COMMITS")

	// Build list content
	var lines []string
	lines = append(lines, header)
	sepWidth := width - 4
	if sepWidth < 1 {
		sepWidth = 1
	}
	lines = append(lines, strings.Repeat("─", sepWidth))

	visibleItems := height - 5
	if visibleItems < 1 {
		visibleItems = 1
	}

	// Use filtered list if search is active (bv-nkrj)
	commits := h.GetFilteredCommitList()
	for i := h.gitScrollOffset; i < len(commits) && i < h.gitScrollOffset+visibleItems; i++ {
		commit := commits[i]
		line := h.renderGitCommitLine(i, commit, width-4)
		lines = append(lines, line)
	}

	// Pad with empty lines if needed
	for len(lines) < height-2 {
		lines = append(lines, "")
	}

	content := clampHistoryPanelContent(lines, width-2, height-2)
	return panelStyle.Render(content)
}

// renderGitCommitLine renders a single commit in git mode list
func (h *HistoryModel) renderGitCommitLine(idx int, commit CommitListEntry, width int) string {
	t := h.theme

	selected := idx == h.selectedGitCommit

	// Indicator
	indicator := "  "
	if selected {
		indicator = "▸ "
	}

	// Bead count badge
	beadCount := fmt.Sprintf("[%d]", len(commit.BeadIDs))
	sessionBadge := ""
	sessionBadgeWidth := 0
	if sessionCount := h.sessionCountForCommit(commit); sessionCount > 0 {
		sessionBadge = t.Renderer.NewStyle().Foreground(t.InProgress).Render(fmt.Sprintf("🤖%d", sessionCount))
		sessionBadgeWidth = lipgloss.Width(sessionBadge) + 1
	}

	// Truncate message
	maxMsgLen := width - len(indicator) - len(commit.ShortSHA) - len(beadCount) - sessionBadgeWidth - 6
	if maxMsgLen < 10 {
		maxMsgLen = 10
	}
	msg := truncateRunesHelper(commit.Message, maxMsgLen, "…")

	// Build line
	shaStyle := t.Renderer.NewStyle().Foreground(t.Primary)
	msgStyle := t.Renderer.NewStyle()
	countStyle := t.Renderer.NewStyle().Foreground(t.Secondary)

	if selected && h.mainPaneFocused(historyFocusList) {
		shaStyle = shaStyle.Bold(true)
		msgStyle = msgStyle.Bold(true)
	}

	line := fmt.Sprintf("%s%s %s %s",
		indicator,
		shaStyle.Render(commit.ShortSHA),
		msgStyle.Render(msg),
		countStyle.Render(beadCount),
	)
	if sessionBadge != "" {
		line += " " + sessionBadge
	}

	return line
}

// renderGitDetailPanel renders the right panel with related beads and commit details in git mode
func (h *HistoryModel) renderGitDetailPanel(width, height int) string {
	t := h.theme

	// Panel border style based on focus
	borderColor := t.Muted
	if h.mainPaneFocused(historyFocusDetail) {
		borderColor = t.Primary
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width - 2).
		Height(height - 2)

	commit := h.SelectedGitCommit()
	if commit == nil {
		return panelStyle.Render("No commit selected")
	}

	var lines []string

	// Header: Related Beads
	headerStyle := t.Renderer.NewStyle().
		Bold(true).
		Foreground(t.Primary)
	lines = append(lines, headerStyle.Render("RELATED BEADS"))

	detailSepWidth := width - 4
	if detailSepWidth < 1 {
		detailSepWidth = 1
	}
	lines = append(lines, strings.Repeat("─", detailSepWidth))

	// Reserve space for footer hint (bv-xf4p)
	footerHeight := 2
	contentHeight := height - 2 - footerHeight
	if contentHeight < 1 {
		contentHeight = 1 // Minimum content height to avoid negative slicing
	}

	// Window related beads around h.selectedRelatedBead so J/K reveals later beads
	// while keeping COMMIT DETAILS (and optional CAUSALITY & WAIT) visible below.
	totalBeads := len(commit.BeadIDs)
	reservedDetailLines := 12
	if h.showCausality {
		reservedDetailLines = 18
	}
	maxBeadBudget := contentHeight - reservedDetailLines
	if maxBeadBudget < 3 {
		maxBeadBudget = 3
	}
	startBead := 0
	endBead := totalBeads
	if totalBeads > maxBeadBudget {
		selBead := h.selectedRelatedBead
		if selBead < 0 {
			selBead = 0
		} else if selBead >= totalBeads {
			selBead = totalBeads - 1
		}
		if selBead < maxBeadBudget-1 {
			startBead = 0
			endBead = maxBeadBudget - 1
		} else if selBead >= totalBeads-(maxBeadBudget-1) {
			endBead = totalBeads
			startBead = totalBeads - (maxBeadBudget - 1)
			if startBead < 0 {
				startBead = 0
			}
		} else {
			itemSlots := maxBeadBudget - 2
			if itemSlots < 1 {
				itemSlots = 1
			}
			startBead = selBead - itemSlots/2
			endBead = startBead + itemSlots
		}
	}

	scrollIndicatorStyle := t.Renderer.NewStyle().Foreground(t.Muted).Italic(true)
	if startBead > 0 {
		lines = append(lines, scrollIndicatorStyle.Render(fmt.Sprintf("↑ %d earlier bead(s)", startBead)))
	}

	// List related beads in window
	for i := startBead; i < endBead; i++ {
		beadID := commit.BeadIDs[i]
		isSelected := i == h.selectedRelatedBead && h.mainPaneFocused(historyFocusDetail)

		indicator := "  "
		if isSelected {
			indicator = "▸ "
		}

		// Get bead info from report
		beadStyle := t.Renderer.NewStyle()
		statusIcon := "○"
		title := beadID

		if h.report != nil {
			if hist, ok := h.report.Histories[beadID]; ok {
				title = hist.Title
				switch hist.Status {
				case "closed":
					statusIcon = "✓"
				case "in_progress":
					statusIcon = "●"
				}
			}
		}

		if isSelected {
			beadStyle = beadStyle.Bold(true).Foreground(t.Primary)
		}

		sessionBadge := ""
		sessionBadgeWidth := 0
		if sc := h.sessionCountForBead(beadID); sc > 0 {
			sessionBadge = t.Renderer.NewStyle().Foreground(t.InProgress).Render(fmt.Sprintf("🤖%d", sc))
			sessionBadgeWidth = lipgloss.Width(sessionBadge) + 1
		}

		// Truncate title
		maxLen := width - 8 - len(beadID) - sessionBadgeWidth
		if maxLen < 10 {
			maxLen = 10
		}
		title = truncateRunesHelper(title, maxLen, "…")

		beadLine := fmt.Sprintf("%s%s %s %s", indicator, statusIcon, beadID, beadStyle.Render(title))
		if sessionBadge != "" {
			beadLine += " " + sessionBadge
		}
		lines = append(lines, beadLine)
	}

	if rem := totalBeads - endBead; rem > 0 {
		lines = append(lines, scrollIndicatorStyle.Render(fmt.Sprintf("↓ %d more bead(s)", rem)))
	}

	// Render Causality & Wait section in Git mode when toggled (W30-2 / P18A-2)
	if h.showCausality {
		if selBeadID := h.SelectedRelatedBeadID(); selBeadID != "" {
			lines = append(lines, "")
			lines = append(lines, strings.Repeat("─", detailSepWidth))
			lines = append(lines, h.renderCausalitySection(selBeadID, detailSepWidth)...)
		}
	}

	// Add separator before commit details
	lines = append(lines, "")
	lines = append(lines, strings.Repeat("─", detailSepWidth))
	lines = append(lines, headerStyle.Render("COMMIT DETAILS"))
	lines = append(lines, strings.Repeat("─", detailSepWidth))

	// Commit details
	shaLine := fmt.Sprintf("SHA: %s", commit.SHA)
	if width > 10 && len(shaLine) > width-6 {
		shaLine = shaLine[:width-7] + "…"
	}
	lines = append(lines, t.Renderer.NewStyle().Foreground(t.Primary).Render(shaLine))

	authorLine := truncateRunesHelper(fmt.Sprintf("Author: %s", commit.Author), width-6, "…")
	lines = append(lines, t.Renderer.NewStyle().Foreground(t.Secondary).Render(authorLine))

	dateLine := fmt.Sprintf("Date: %s", commit.Timestamp)
	lines = append(lines, t.Renderer.NewStyle().Foreground(t.Muted).Render(dateLine))

	filesLine := fmt.Sprintf("Files: %d changed", commit.FileCount)
	lines = append(lines, t.Renderer.NewStyle().Foreground(t.Muted).Render(filesLine))

	// Message
	lines = append(lines, "")
	msgStyle := t.Renderer.NewStyle().Foreground(t.Base.GetForeground())
	msgLines := strings.Split(commit.Message, "\n")
	for _, ml := range msgLines {
		ml = truncateRunesHelper(ml, width-6, "…")
		lines = append(lines, msgStyle.Render(ml))
	}

	// Pad with empty lines
	for len(lines) < contentHeight {
		lines = append(lines, "")
	}

	// Truncate if too many lines
	if len(lines) > contentHeight {
		lines = lines[:contentHeight]
	}

	// Add footer hint (bv-xf4p, W28-1, W30-2)
	lines = append(lines, strings.Repeat("─", detailSepWidth))
	hintStyle := t.Renderer.NewStyle().Foreground(ColorFooterHint).Italic(true)
	lines = append(lines, hintStyle.Render("J/K:bead  +/-:confirm/reject  x:ignore  W:causality  O:orphans  y:copy  o:open  g:graph"))

	content := clampHistoryPanelContent(lines, width-2, height-2)
	return panelStyle.Render(content)
}

// renderOrphansView renders the two-pane Orphan Commits Audit view (W29-3).
func (h *HistoryModel) renderOrphansView() string {
	t := h.theme
	totalW := h.width
	if totalW <= 0 {
		totalW = 120
	}
	header := h.renderHeader()
	panelHeight := h.panelHeightForHeader(header)

	visibleOrphans := h.filteredOrphans()
	if len(h.orphans) == 0 {
		emptyBox := t.Renderer.NewStyle().
			Width(totalW).
			Height(panelHeight).
			Align(lipgloss.Center, lipgloss.Center).
			Foreground(t.Open).
			Render("✓ No suspicious unlinked orphan commits detected\n\nPress O to return to History view")
		return lipgloss.JoinVertical(lipgloss.Left, header, emptyBox)
	}
	if len(visibleOrphans) == 0 {
		emptyBox := t.Renderer.NewStyle().
			Width(totalW).
			Height(panelHeight).
			Align(lipgloss.Center, lipgloss.Center).
			Foreground(t.Muted).
			Render("No orphan commits match current search/author filter\n\nPress / or A to adjust filter, or O to return to History view")
		return lipgloss.JoinVertical(lipgloss.Left, header, emptyBox)
	}

	leftWidth := max(26, int(float64(totalW)*0.44))
	rightWidth := max(26, totalW-leftWidth)
	if leftWidth+rightWidth > totalW {
		leftWidth = totalW / 2
		rightWidth = totalW - leftWidth
	}

	// Left pane: suspicious unlinked commits
	leftStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Primary).
		Width(leftWidth - 2).
		Height(panelHeight - 2)
	var leftLines []string
	listTitle := fmt.Sprintf("ORPHAN COMMITS (%d)", len(visibleOrphans))
	if len(visibleOrphans) != len(h.orphans) {
		listTitle = fmt.Sprintf("ORPHAN COMMITS (%d/%d)", len(visibleOrphans), len(h.orphans))
	}
	leftLines = append(leftLines, t.Renderer.NewStyle().Bold(true).Foreground(t.Primary).Render(listTitle))
	leftLines = append(leftLines, t.Renderer.NewStyle().Foreground(t.Muted).Render(strings.Repeat("─", max(4, leftWidth-4))))
	visRows := h.orphansVisibleRows(panelHeight)
	h.clampOrphanSelection()
	start := h.orphanScrollOffset
	if start < 0 {
		start = 0
	}
	if start >= len(visibleOrphans) {
		start = max(0, len(visibleOrphans)-1)
	}
	end := min(len(visibleOrphans), start+visRows)
	for i := start; i < end; i++ {
		o := visibleOrphans[i]
		cursor := "  "
		rowStyle := t.Renderer.NewStyle().Foreground(t.Secondary)
		if i == h.selectedOrphan {
			cursor = "▸ "
			rowStyle = t.Renderer.NewStyle().Foreground(t.Primary).Bold(true)
		}
		shortSHA := o.ShortSHA
		if shortSHA == "" && len(o.SHA) >= 7 {
			shortSHA = o.SHA[:7]
		}
		probTag := ""
		if len(o.ProbableBeads) > 0 {
			probTag = " → " + o.ProbableBeads[0].BeadID
		}
		row := fmt.Sprintf("%s[%2d] %s %s%s", cursor, o.SuspicionScore, shortSHA, strings.TrimSpace(o.Message), probTag)
		leftLines = append(leftLines, rowStyle.Render(ansi.Truncate(row, max(8, leftWidth-4), "…")))
	}
	leftPanel := leftStyle.Render(clampHistoryPanelContent(leftLines, leftWidth-2, panelHeight-2))

	// Right pane: selected orphan detail + probable bead candidates (+ to confirm)
	rightStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Muted).
		Width(rightWidth - 2).
		Height(panelHeight - 2)
	var rightLines []string
	if orph := h.SelectedOrphan(); orph != nil {
		shortSHA := orph.ShortSHA
		if shortSHA == "" && len(orph.SHA) >= 7 {
			shortSHA = orph.SHA[:7]
		}
		rightLines = append(rightLines, t.Renderer.NewStyle().Bold(true).Foreground(t.Primary).Render("ORPHAN COMMIT DETAIL"))
		rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Secondary).Render(
			ansi.Truncate(fmt.Sprintf("%s  •  Suspicion %d/100  •  @%s", shortSHA, orph.SuspicionScore, orph.Author), max(10, rightWidth-4), "…")))
		rightLines = append(rightLines, ansi.Truncate(strings.TrimSpace(orph.Message), max(10, rightWidth-4), "…"))
		rightLines = append(rightLines, "")
		if len(orph.Files) > 0 {
			rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Render(fmt.Sprintf("Files (%d):", len(orph.Files))))
			for i, f := range orph.Files {
				if i >= 4 {
					rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(fmt.Sprintf("  +%d more", len(orph.Files)-4)))
					break
				}
				rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Secondary).Render(ansi.Truncate("  "+f, max(10, rightWidth-4), "…")))
			}
			rightLines = append(rightLines, "")
		}
		if len(orph.ProbableBeads) > 0 {
			rightLines = append(rightLines, t.Renderer.NewStyle().Bold(true).Foreground(t.Open).Render("Probable Bead Matches (J/K select • + confirm):"))
			const maxVisibleProb = 5
			probStart := 0
			if h.selectedOrphanProbIdx >= maxVisibleProb {
				probStart = h.selectedOrphanProbIdx - maxVisibleProb + 1
			}
			probEnd := min(len(orph.ProbableBeads), probStart+maxVisibleProb)
			if probStart > 0 {
				rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(fmt.Sprintf("  ↑ %d earlier", probStart)))
			}
			for i := probStart; i < probEnd; i++ {
				pb := orph.ProbableBeads[i]
				mark := "  "
				st := t.Renderer.NewStyle().Foreground(t.Secondary)
				if i == h.selectedOrphanProbIdx {
					mark = "▸ "
					st = t.Renderer.NewStyle().Foreground(t.Open).Bold(true)
				}
				line := fmt.Sprintf("%s%s (%d%%) — %s", mark, pb.BeadID, pb.Confidence, pb.BeadTitle)
				rightLines = append(rightLines, st.Render(ansi.Truncate(line, max(10, rightWidth-4), "…")))
			}
			if probEnd < len(orph.ProbableBeads) {
				rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(fmt.Sprintf("  ↓ +%d more", len(orph.ProbableBeads)-probEnd)))
			}
		} else {
			rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render("No probable bead matches found for this commit"))
		}
	}
	rightLines = append(rightLines, strings.Repeat("─", max(4, rightWidth-4)))
	rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(ColorFooterHint).Italic(true).Render(
		ansi.Truncate("j/k:orphan  J/K:match  +:confirm link  Enter:open bead  y:copy  O:back", max(10, rightWidth-4), "…")))
	rightPanel := rightStyle.Render(clampHistoryPanelContent(rightLines, rightWidth-2, panelHeight-2))

	body := lipgloss.JoinHorizontal(lipgloss.Top, leftPanel, rightPanel)
	return lipgloss.JoinVertical(lipgloss.Left, header, body)
}

// renderCommitMiddlePanel renders commits for selected bead in middle pane (bv-xrfh)
func (h *HistoryModel) renderCommitMiddlePanel(width, height int) string {
	t := h.theme

	borderColor := t.Muted
	if h.mainPaneFocused(historyFocusMiddle) {
		borderColor = t.Primary
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width - 2).
		Height(height - 2)

	hist := h.SelectedHistory()
	if hist == nil {
		return panelStyle.Render("Select a bead to view commits")
	}

	var lines []string
	headerStyle := t.Renderer.NewStyle().Bold(true).Foreground(t.Primary).Width(width - 4)
	lines = append(lines, headerStyle.Render("COMMITS"))

	sepWidth := width - 4
	if sepWidth < 1 {
		sepWidth = 1
	}
	lines = append(lines, strings.Repeat("─", sepWidth))

	visibleItems := height - 5
	if visibleItems < 1 {
		visibleItems = 1
	}

	// Use scroll offset for middle pane (bv-xrfh fix)
	totalCommits := len(hist.Commits)
	startIdx := h.middleScrollOffset
	if startIdx >= totalCommits {
		startIdx = 0
	}
	endIdx := startIdx + visibleItems
	if endIdx > totalCommits {
		endIdx = totalCommits
	}

	for i := startIdx; i < endIdx; i++ {
		commit := hist.Commits[i]
		isSelected := i == h.selectedCommit && h.mainPaneFocused(historyFocusMiddle)

		indicator := "  "
		if isSelected {
			indicator = "▸ "
		}

		shaStyle := t.Renderer.NewStyle().Foreground(t.Primary)
		if isSelected {
			shaStyle = shaStyle.Bold(true)
		}

		maxMsgLen := width - len(commit.ShortSHA) - 8
		if maxMsgLen < 10 {
			maxMsgLen = 10
		}
		firstLineMsg := strings.Split(commit.Message, "\n")[0]
		msg := truncateRunesHelper(firstLineMsg, maxMsgLen, "…")

		line := fmt.Sprintf("%s%s %s", indicator, shaStyle.Render(commit.ShortSHA), msg)
		lines = append(lines, line)
	}

	// Add scroll indicator if needed (bv-xrfh)
	if totalCommits > visibleItems {
		scrollInfo := t.Renderer.NewStyle().Foreground(t.Muted).Italic(true)
		scrollPct := 0
		maxScroll := totalCommits - visibleItems
		if maxScroll > 0 {
			scrollPct = h.middleScrollOffset * 100 / maxScroll
		}
		lines = append(lines, scrollInfo.Render(fmt.Sprintf("↕ %d/%d (%d%%)", endIdx, totalCommits, scrollPct)))
	}

	for len(lines) < height-2 {
		lines = append(lines, "")
	}

	content := clampHistoryPanelContent(lines, width-2, height-2)
	return panelStyle.Render(content)
}

// renderGitBeadListPanel renders related beads for selected commit in middle pane (bv-xrfh)
func (h *HistoryModel) renderGitBeadListPanel(width, height int) string {
	t := h.theme

	borderColor := t.Muted
	if h.mainPaneFocused(historyFocusMiddle) {
		borderColor = t.Primary
	}

	panelStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(width - 2).
		Height(height - 2)

	commit := h.SelectedGitCommit()
	if commit == nil {
		return panelStyle.Render("Select a commit to view beads")
	}

	var lines []string
	headerStyle := t.Renderer.NewStyle().Bold(true).Foreground(t.Primary).Width(width - 4)
	lines = append(lines, headerStyle.Render("RELATED BEADS"))

	sepWidth := width - 4
	if sepWidth < 1 {
		sepWidth = 1
	}
	lines = append(lines, strings.Repeat("─", sepWidth))

	visibleItems := height - 5
	if visibleItems < 1 {
		visibleItems = 1
	}

	// Use scroll offset for middle pane (bv-xrfh fix)
	totalBeads := len(commit.BeadIDs)
	startIdx := h.middleScrollOffset
	if startIdx >= totalBeads {
		startIdx = 0
	}
	endIdx := startIdx + visibleItems
	if endIdx > totalBeads {
		endIdx = totalBeads
	}

	for i := startIdx; i < endIdx; i++ {
		beadID := commit.BeadIDs[i]
		isSelected := i == h.selectedRelatedBead && h.mainPaneFocused(historyFocusMiddle)

		indicator := "  "
		if isSelected {
			indicator = "▸ "
		}

		beadStyle := t.Renderer.NewStyle()
		statusIcon := "○"
		title := beadID

		if h.report != nil {
			if hist, ok := h.report.Histories[beadID]; ok {
				title = hist.Title
				switch hist.Status {
				case "closed":
					statusIcon = "✓"
				case "in_progress":
					statusIcon = "●"
				}
			}
		}

		if isSelected {
			beadStyle = beadStyle.Bold(true).Foreground(t.Primary)
		}

		sessionBadge := ""
		sessionBadgeWidth := 0
		if sc := h.sessionCountForBead(beadID); sc > 0 {
			sessionBadge = t.Renderer.NewStyle().Foreground(t.InProgress).Render(fmt.Sprintf("🤖%d", sc))
			sessionBadgeWidth = lipgloss.Width(sessionBadge) + 1
		}

		maxLen := width - 12 - sessionBadgeWidth
		if maxLen < 10 {
			maxLen = 10
		}
		title = truncateRunesHelper(title, maxLen, "…")

		beadLine := fmt.Sprintf("%s%s %s", indicator, statusIcon, beadStyle.Render(title))
		if sessionBadge != "" {
			beadLine += " " + sessionBadge
		}
		lines = append(lines, beadLine)
	}

	// Add scroll indicator if needed (bv-xrfh)
	if totalBeads > visibleItems {
		scrollInfo := t.Renderer.NewStyle().Foreground(t.Muted).Italic(true)
		scrollPct := 0
		maxScroll := totalBeads - visibleItems
		if maxScroll > 0 {
			scrollPct = h.middleScrollOffset * 100 / maxScroll
		}
		lines = append(lines, scrollInfo.Render(fmt.Sprintf("↕ %d/%d (%d%%)", endIdx, totalBeads, scrollPct)))
	}

	content := clampHistoryPanelContent(lines, width-2, height-2)
	return panelStyle.Render(content)
}

// renderHotspotsView renders the two-pane Code Hotspots & Co-Change Leaderboard view (W35-5).
func (h *HistoryModel) renderHotspotsView() string {
	t := h.theme
	totalW := h.width
	if totalW <= 0 {
		totalW = 120
	}
	header := h.renderHeader()
	panelHeight := h.panelHeightForHeader(header)

	visible := h.filteredHotspots()
	if len(h.hotspots) == 0 {
		emptyBox := t.Renderer.NewStyle().
			Width(totalW).
			Height(panelHeight).
			Align(lipgloss.Center, lipgloss.Center).
			Foreground(t.Muted).
			Render("No correlated file hotspots indexed yet\n\nPress H to return to History view")
		return lipgloss.JoinVertical(lipgloss.Left, header, emptyBox)
	}
	if len(visible) == 0 {
		emptyBox := t.Renderer.NewStyle().
			Width(totalW).
			Height(panelHeight).
			Align(lipgloss.Center, lipgloss.Center).
			Foreground(t.Muted).
			Render("No hotspot files match current search filter\n\nPress / to adjust search or H to return to History view")
		return lipgloss.JoinVertical(lipgloss.Left, header, emptyBox)
	}

	leftWidth := max(26, int(float64(totalW)*0.48))
	rightWidth := max(26, totalW-leftWidth)
	if leftWidth+rightWidth > totalW {
		leftWidth = totalW / 2
		rightWidth = totalW - leftWidth
	}

	// Left pane: ranked hotspot files
	leftStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Primary).
		Width(leftWidth - 2).
		Height(panelHeight - 2)
	var leftLines []string
	listTitle := fmt.Sprintf("CODE HOTSPOTS (%d)", len(visible))
	if len(visible) != len(h.hotspots) {
		listTitle = fmt.Sprintf("CODE HOTSPOTS (%d/%d)", len(visible), len(h.hotspots))
	}
	leftLines = append(leftLines, t.Renderer.NewStyle().Bold(true).Foreground(t.Primary).Render(listTitle))
	leftLines = append(leftLines, t.Renderer.NewStyle().Foreground(t.Muted).Render(strings.Repeat("─", max(4, leftWidth-4))))
	visRows := h.hotspotsVisibleRows(panelHeight)
	h.clampHotspotSelection()
	start := h.hotspotScrollOffset
	if start < 0 {
		start = 0
	}
	if start >= len(visible) {
		start = max(0, len(visible)-1)
	}
	end := min(len(visible), start+visRows)
	for i := start; i < end; i++ {
		hs := visible[i]
		cursor := "  "
		rowStyle := t.Renderer.NewStyle().Foreground(t.Secondary)
		if i == h.selectedHotspot {
			cursor = "▸ "
			rowStyle = t.Renderer.NewStyle().Foreground(t.Primary).Bold(true)
		}
		badge := fmt.Sprintf("[%d/%d]", hs.OpenBeads, hs.TotalBeads)
		row := fmt.Sprintf("%s%-7s %s", cursor, badge, hs.FilePath)
		leftLines = append(leftLines, rowStyle.Render(ansi.Truncate(row, max(8, leftWidth-4), "…")))
	}
	leftPanel := leftStyle.Render(clampHistoryPanelContent(leftLines, leftWidth-2, panelHeight-2))

	// Right pane: hotspot detail, blast-radius impact, co-changed files, and linked beads
	rightStyle := t.Renderer.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.Muted).
		Width(rightWidth - 2).
		Height(panelHeight - 2)
	var rightLines []string
	if hs := h.SelectedHotspot(); hs != nil {
		innerW := max(10, rightWidth-4)
		rightLines = append(rightLines, t.Renderer.NewStyle().Bold(true).Foreground(t.Primary).Render("HOTSPOT & CO-CHANGE DETAIL"))
		rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Secondary).Bold(true).Render(ansi.Truncate(hs.FilePath, innerW, "…")))
		rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Render(
			ansi.Truncate(fmt.Sprintf("Open: %d  •  Closed: %d  •  Total: %d beads  •  J/K bead • o open • Y cmd • Enter filter", hs.OpenBeads, hs.ClosedBeads, hs.TotalBeads), innerW, "…")))
		rightLines = append(rightLines, "")

		if h.fileLookup != nil {
			if impact := h.fileLookup.ImpactAnalysisAt([]string{hs.FilePath}, h.effectiveNow()); impact != nil && len(impact.AffectedBeads) > 0 {
				riskColor := t.Open
				switch strings.ToLower(impact.RiskLevel) {
				case "high", "critical":
					riskColor = t.Blocked
				case "medium":
					riskColor = t.Feature
				}
				badge := t.Renderer.NewStyle().Foreground(riskColor).Bold(true).Render(strings.ToUpper(impact.RiskLevel))
				rightLines = append(rightLines, ansi.Truncate(fmt.Sprintf("Blast Radius: %s (%d affected beads)", badge, len(impact.AffectedBeads)), innerW, "…"))
				rightLines = append(rightLines, "")
			}

			if co := h.fileLookup.GetRelatedFiles(hs.FilePath, 0.3, 6); co != nil && len(co.RelatedFiles) > 0 {
				rightLines = append(rightLines, t.Renderer.NewStyle().Bold(true).Foreground(t.InProgress).Render(fmt.Sprintf("Co-Changed Files (%d):", len(co.RelatedFiles))))
				for _, rf := range co.RelatedFiles {
					line := fmt.Sprintf("  • %s  (%.0f%% • %d shared)", rf.FilePath, rf.Correlation*100, rf.CoChangeCount)
					rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Secondary).Render(ansi.Truncate(line, innerW, "…")))
				}
				rightLines = append(rightLines, "")
			} else {
				rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render("Co-Changed Files: none ≥30% correlation"))
				rightLines = append(rightLines, "")
			}

			if lookup := h.fileLookup.LookupByFile(hs.FilePath); lookup != nil {
				selStyle := t.Renderer.NewStyle().Foreground(t.Primary).Bold(true)
				if len(lookup.OpenBeads) > 0 {
					rightLines = append(rightLines, t.Renderer.NewStyle().Bold(true).Foreground(t.Open).Render(fmt.Sprintf("Open Beads (%d)  [J/K select • o open • Y cmd]:", len(lookup.OpenBeads))))
					cur := h.selectedHotspotBead
					if cur < 0 {
						cur = 0
					}
					if cur >= len(lookup.OpenBeads) {
						cur = len(lookup.OpenBeads) - 1
					}
					maxShow := 6
					winStart := 0
					if cur >= maxShow {
						winStart = cur - maxShow + 1
					}
					winEnd := min(len(lookup.OpenBeads), winStart+maxShow)
					if winStart > 0 {
						rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(fmt.Sprintf("  ↑ %d earlier open", winStart)))
					}
					for i := winStart; i < winEnd; i++ {
						ref := lookup.OpenBeads[i]
						if i == cur {
							rightLines = append(rightLines, selStyle.Render(ansi.Truncate(fmt.Sprintf("▸ ○ %s — %s", ref.BeadID, ref.Title), innerW, "…")))
						} else {
							rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Secondary).Render(ansi.Truncate(fmt.Sprintf("  ○ %s — %s", ref.BeadID, ref.Title), innerW, "…")))
						}
					}
					if winEnd < len(lookup.OpenBeads) {
						rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(fmt.Sprintf("  +%d more open", len(lookup.OpenBeads)-winEnd)))
					}
					rightLines = append(rightLines, "")
				}
				if len(lookup.ClosedBeads) > 0 {
					selectInClosed := len(lookup.OpenBeads) == 0
					closedHdr := fmt.Sprintf("Recent Closed Beads (%d):", len(lookup.ClosedBeads))
					if selectInClosed {
						closedHdr = fmt.Sprintf("Recent Closed Beads (%d)  [J/K select • o open • Y cmd]:", len(lookup.ClosedBeads))
					}
					rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Render(closedHdr))
					cur := h.selectedHotspotBead
					if cur < 0 {
						cur = 0
					}
					if cur >= len(lookup.ClosedBeads) {
						cur = len(lookup.ClosedBeads) - 1
					}
					maxShow := 4
					winStart := 0
					if selectInClosed && cur >= maxShow {
						winStart = cur - maxShow + 1
					}
					winEnd := min(len(lookup.ClosedBeads), winStart+maxShow)
					if selectInClosed && winStart > 0 {
						rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(fmt.Sprintf("  ↑ %d earlier closed", winStart)))
					}
					for i := winStart; i < winEnd; i++ {
						ref := lookup.ClosedBeads[i]
						if selectInClosed && i == cur {
							rightLines = append(rightLines, selStyle.Render(ansi.Truncate(fmt.Sprintf("▸ ✓ %s — %s", ref.BeadID, ref.Title), innerW, "…")))
						} else {
							rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Render(ansi.Truncate(fmt.Sprintf("  ✓ %s — %s", ref.BeadID, ref.Title), innerW, "…")))
						}
					}
					if winEnd < len(lookup.ClosedBeads) {
						rightLines = append(rightLines, t.Renderer.NewStyle().Foreground(t.Muted).Italic(true).Render(fmt.Sprintf("  +%d more closed", len(lookup.ClosedBeads)-winEnd)))
					}
				}
			}
		}
	}
	rightPanel := rightStyle.Render(clampHistoryPanelContent(rightLines, rightWidth-2, panelHeight-2))

	body := lipgloss.JoinHorizontal(lipgloss.Top, leftPanel, rightPanel)
	return lipgloss.JoinVertical(lipgloss.Left, header, body)
}

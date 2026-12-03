package ui

import (
	"sort"
	"strings"
	"sync"
)

// KeyBinding documents one key for one focus context. Bindings feed the
// shortcuts sidebar, the help overlay, and --robot-help; they do not dispatch.
// Runtime dispatch is Model.Update and the per-view handlers (handleListKeys,
// handleBoardKeys, handleTreeKeys, ...), and the tests in keybindings_test.go
// drive those handlers directly for every documented key.
type KeyBinding struct {
	Focus    focus  // Which view/focus context this binding applies to
	Key      string // Key string (e.g., "j", "ctrl+d", "enter")
	Desc     string // Human-readable description for help display
	Category string // Grouping category (e.g., "Navigation", "Actions")
}

// KeyRegistry is the per-focus index of documented key bindings.
type KeyRegistry struct {
	mu       sync.RWMutex
	bindings map[focus][]KeyBinding // focus -> ordered bindings (for help)
}

// NewKeyRegistry creates an empty key registry ready to accept bindings.
func NewKeyRegistry() *KeyRegistry {
	return &KeyRegistry{
		bindings: make(map[focus][]KeyBinding),
	}
}

// RegisterBinding adds a single key binding to the registry.
// If the same key is registered twice for the same focus, the later
// registration replaces the earlier one.
func (r *KeyRegistry) RegisterBinding(b KeyBinding) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Track binding for help generation (replace if exists)
	existingBindings := r.bindings[b.Focus]
	found := false
	for i, existing := range existingBindings {
		if existing.Key == b.Key {
			existingBindings[i] = b
			found = true
			break
		}
	}
	if !found {
		r.bindings[b.Focus] = append(r.bindings[b.Focus], b)
	}
}

// AllBindingsForFocus returns all registered bindings for a specific focus,
// sorted by category then by key. Returns an empty slice if no bindings exist.
func (r *KeyRegistry) AllBindingsForFocus(f focus) []KeyBinding {
	r.mu.RLock()
	bindings := r.bindings[f]
	if len(bindings) == 0 {
		r.mu.RUnlock()
		return []KeyBinding{}
	}

	// Return a sorted copy to avoid exposing internal state
	result := make([]KeyBinding, len(bindings))
	copy(result, bindings)
	r.mu.RUnlock()

	sort.Slice(result, func(i, j int) bool {
		if result[i].Category != result[j].Category {
			return result[i].Category < result[j].Category
		}
		return result[i].Key < result[j].Key
	})

	return result
}

// AllBindings returns all registered bindings across all focus contexts,
// sorted by focus, then category, then key.
func (r *KeyRegistry) AllBindings() []KeyBinding {
	r.mu.RLock()
	if len(r.bindings) == 0 {
		r.mu.RUnlock()
		return []KeyBinding{}
	}

	var result []KeyBinding
	for _, bindings := range r.bindings {
		result = append(result, bindings...)
	}
	r.mu.RUnlock()

	sort.Slice(result, func(i, j int) bool {
		if result[i].Focus != result[j].Focus {
			return result[i].Focus < result[j].Focus
		}
		if result[i].Category != result[j].Category {
			return result[i].Category < result[j].Category
		}
		return result[i].Key < result[j].Key
	})

	return result
}

// HasBinding reports whether a binding is documented for the focus and key.
func (r *KeyRegistry) HasBinding(f focus, key string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, b := range r.bindings[f] {
		if b.Key == key {
			return true
		}
	}
	return false
}

// registerKeyBindings populates the KeyRegistry from GetKeyBindingDocs so the
// shortcuts sidebar and help surfaces show exactly the documented keys for
// the focused view. Called from NewModel.
func (m *Model) registerKeyBindings() {
	if m == nil || m.keyRegistry == nil {
		return
	}

	for _, doc := range GetKeyBindingDocs() {
		for _, f := range focusesForBindingDoc(doc) {
			m.keyRegistry.RegisterBinding(KeyBinding{
				Focus:    f,
				Key:      doc.Key,
				Desc:     doc.Desc,
				Category: doc.Category,
			})
			if f == focusList {
				// Tree is still list focus at runtime. Its help context inherits
				// shared actions, then the Tree docs below override collisions.
				m.keyRegistry.RegisterBinding(KeyBinding{
					Focus: focusTree, Key: doc.Key, Desc: doc.Desc, Category: doc.Category,
				})
			}
		}
	}
}

func focusesForBindingDoc(doc KeyBindingDoc) []focus {
	var focuses []focus
	seen := make(map[focus]struct{})

	addFocus := func(f focus) {
		if _, ok := seen[f]; ok {
			return
		}
		seen[f] = struct{}{}
		focuses = append(focuses, f)
	}

	for _, raw := range strings.Split(doc.Context, ",") {
		switch strings.TrimSpace(raw) {
		case "all":
			for _, f := range allDocumentedFocuses() {
				addFocus(f)
			}
		case "list":
			addFocus(focusList)
		case "detail":
			addFocus(focusDetail)
		case "board":
			addFocus(focusBoard)
		case "graph":
			addFocus(focusGraph)
		case "insights":
			addFocus(focusInsights)
		case "history":
			addFocus(focusHistory)
		case "actionable":
			addFocus(focusActionable)
		case "label", "label-dashboard":
			addFocus(focusLabelDashboard)
		case "tree":
			addFocus(focusTree)
		case "flow", "flow-matrix":
			addFocus(focusFlowMatrix)
		case "sprint":
			addFocus(focusSprint)
		case "attention":
			addFocus(focusAttention)
		case "velocity", "velocity-comparison":
			addFocus(focusVelocityComparison)
		}
	}

	return focuses
}

func allDocumentedFocuses() []focus {
	return []focus{
		focusList,
		focusDetail,
		focusBoard,
		focusGraph,
		focusInsights,
		focusHistory,
		focusActionable,
		focusLabelDashboard,
		focusTree,
		focusFlowMatrix,
		focusSprint,
		focusAttention,
		focusVelocityComparison,
	}
}

// KeyBindingDoc represents a key binding for documentation purposes (bv-xl6g).
type KeyBindingDoc struct {
	Key      string
	Desc     string
	Category string
	Context  string // Which view(s) this applies to
}

// GetKeyBindingDocs returns all key bindings for documentation/robot-help (bv-xl6g).
// This is separate from the registry to allow documentation even before handlers
// are registered (bv-3bsx migration).
func GetKeyBindingDocs() []KeyBindingDoc {
	// Authoritative keybinding documentation - update when bindings change
	return []KeyBindingDoc{
		// Global Navigation & Help
		{"j", "Move down", "Navigation", "all"},
		{"k", "Move up", "Navigation", "all"},
		{"G", "Go to end", "Navigation", "list,detail,board,graph,insights,tree,actionable,history,flow,attention,label,velocity"},
		{"home", "Go to start", "Navigation", "list,detail,board,graph,insights,tree,actionable,history,flow,attention,label,velocity"},
		// Only Board uses gg; the main list (including Tree) opens Graph on g.
		{"gg", "Go to start", "Navigation", "board"},
		{"ctrl+d", "Page down", "Navigation", "list,detail,board,graph,insights,tree,actionable,history,flow,attention,label,velocity,sprint"},
		{"ctrl+u", "Page up", "Navigation", "list,detail,board,graph,insights,tree,actionable,history,flow,attention,label,velocity,sprint"},
		{"enter", "Open details", "Navigation", "list,detail,board,graph,insights,actionable,history"},
		{"esc", "Back/close (list: clear filters)", "Navigation", "all"},
		{"q", "Quit / close view", "Navigation", "all"},
		{"ctrl+r", "Refresh issues from disk", "Actions", "all"},
		{"f5", "Refresh issues from disk", "Actions", "all"},

		// View Switching & Help Surfaces
		{"a", "Actionable view", "Views", "list,detail"},
		{"b", "Board view", "Views", "list,detail"},
		{"g", "Graph view", "Views", "list"},
		{"g", "Go to top", "Navigation", "detail"},
		{"h", "History view", "Views", "list,detail"},
		{"i", "Insights panel", "Views", "list,detail"},
		{"E", "Toggle flat list / tree presentation", "Views", "list,detail"},
		{"f", "Flow matrix (cross-label dependencies)", "Views", "list,detail"},
		{"P", "Sprint dashboard", "Views", "list,detail"},
		{"[", "Label dashboard", "Views", "list,detail"},
		{"]", "Attention view", "Views", "list,detail"},
		{"!", "Alerts & hygiene suggestions panel (Tab switches)", "Views", "list,detail,board,graph,insights,tree,actionable,sprint,flow"},
		{"w", "Repo picker (workspace mode)", "Views", "list"},
		{"?", "Help overlay", "Views", "all"},
		{"`", "Interactive tutorial", "Views", "all"},
		{"~", "Context-sensitive help", "Views", "all"},
		{";", "Shortcuts sidebar", "Views", "all"},
		{"p", "Priority hints", "Views", "list,detail"},

		// Filters & Search
		{"o", "Open issues only", "Filters", "list"},
		{"c", "Closed issues only", "Filters", "list"},
		{"r", "Ready (unblocked)", "Filters", "list"},
		{"l", "Label picker", "Filters", "list"},
		{"/", "Search/filter", "Filters", "list"},
		{"ctrl+s", "Toggle semantic search", "Filters", "list"},
		{"H", "Toggle hybrid search ranking", "Filters", "list"},
		{"alt+h", "Cycle hybrid search preset", "Filters", "list"},
		{"s", "Cycle sort mode", "Filters", "list"},
		{"S", "Sort by triage score (triage recipe)", "Filters", "list"},

		// Actions
		{"t", "Time travel (custom revision)", "Actions", "list,detail"},
		{"T", "Time travel (HEAD~5)", "Actions", "list,detail"},
		{"n", "Next changed issue (time travel)", "Actions", "list"},
		{"N", "Previous changed issue (time travel)", "Actions", "list"},
		{"x", "Export to markdown", "Actions", "list,detail"},
		{"y", "Copy issue ID", "Actions", "list,detail,board,graph,insights,tree,actionable,flow,sprint"},
		{"Y", "Copy verified tracker command (claim/priority/show)", "Actions", "list,detail,board,graph,insights,tree,actionable,flow,history,sprint"},
		{"+", "Accept triage recommendation (tune weights)", "Actions", "list,detail,insights"},
		{"-", "Ignore triage recommendation (tune weights)", "Actions", "list,detail,insights"},
		{"C", "Copy full issue", "Actions", "list,detail,board,graph,insights,tree,actionable,flow,history,sprint"},
		{"O", "Open in $EDITOR", "Actions", "list,detail,board,graph,tree,actionable,insights,flow,sprint"},
		{"'", "Recipe picker", "Actions", "list"},
		{"U", "Self-update check", "Actions", "list"},
		{"V", "Cass sessions", "Actions", "list,detail,board,graph,insights,tree,actionable,flow,history,sprint"},
		{"W", "Toggle issue in batch What-If", "Actions", "list,detail,sprint"},
		{"B", "Jump to root blocker", "Actions", "detail"},
		{"\\", "Toggle split view", "Views", "list,detail"},
		{"tab", "Switch split pane focus", "Split View", "list,detail"},
		{"<", "Narrow list pane", "Split View", "list,detail"},
		{">", "Widen list pane", "Split View", "list,detail"},

		// Graph View (g)
		{"hjkl", "Navigate graph", "Graph", "graph"},
		{"H", "Scroll left", "Graph", "graph"},
		{"L", "Scroll right", "Graph", "graph"},
		{"J/K", "Scroll graph vertically", "Graph", "graph"},
		{"space", "Expand/collapse dependency paths", "Graph", "graph"},
		{"W", "Toggle issue in batch What-If", "Graph", "graph"},
		{"D", "Check add dependency (A → B)", "Graph", "graph"},
		{"X", "Preflight remove dep / cycle cut", "Graph", "graph"},
		{"c", "Copy checked dep / cycle-cut command", "Graph", "graph"},
		{"PgUp", "Page nodes (prev 10)", "Graph", "graph"},
		{"PgDn", "Page nodes (next 10)", "Graph", "graph"},

		// Board View (b)
		{"h", "Previous column", "Board", "board"},
		{"l", "Next column", "Board", "board"},
		{"H", "First column", "Board", "board"},
		{"0", "First item in column", "Board", "board"},
		{"L", "Last column", "Board", "board"},
		{"$", "Last item in column", "Board", "board"},
		{"1-4", "Jump to column 1-4", "Board", "board"},
		{"/", "Search cards", "Board", "board"},
		{"n", "Next search match", "Board", "board"},
		{"N", "Previous search match", "Board", "board"},
		{"o", "Open cards filter", "Board", "board"},
		{"c", "Closed cards filter", "Board", "board"},
		{"r", "Ready cards filter", "Board", "board"},
		{"s", "Cycle swimlane mode", "Board", "board"},
		{"e", "Toggle empty columns", "Board", "board"},
		{"d", "Expand/collapse card inline", "Board", "board"},
		{"W", "Toggle issue in batch What-If", "Board", "board"},
		{"tab", "Toggle detail", "Board", "board"},
		{"ctrl+j", "Scroll detail down", "Board", "board"},
		{"ctrl+k", "Scroll detail up", "Board", "board"},

		// Contextual Tree keys override the inherited list documentation.
		{"alt+enter", "Expand/collapse node (tree)", "Tree", "tree"},
		{"space", "Expand/collapse node (tree)", "Tree", "tree"},
		{"alt+h", "Collapse node or go to parent (tree)", "Tree", "tree"},
		{"left", "Collapse node or go to parent (tree)", "Tree", "tree"},
		{"alt+l", "Expand node or go to child (tree)", "Tree", "tree"},
		{"right", "Expand node or go to child (tree)", "Tree", "tree"},
		{"alt+o", "Expand all nodes (tree)", "Tree", "tree"},
		{"X", "Expand all nodes (tree)", "Tree", "tree"},
		{"Z", "Collapse all nodes (tree)", "Tree", "tree"},
		{"alt+b", "Toggle hierarchy / blocking chains (tree)", "Tree", "tree"},
		{"m", "Toggle hierarchy / blocking chains (tree)", "Tree", "tree"},
		{"alt+g", "Go to start (tree)", "Tree", "tree"},
		{"tab", "Open/focus issue details", "Tree", "tree"},
		{"\\", "Show/hide issue details", "Tree", "tree"},
		{"esc", "Clear batch / return to flat list", "Tree", "tree"},
		{"q", "Return to flat list", "Tree", "tree"},
		{"PgUp", "Page up (tree)", "Tree", "tree"},
		{"PgDn", "Page down (tree)", "Tree", "tree"},
		{"alt+p", "Cycle hybrid search preset", "Filters", "tree"},

		// Actionable View (a)
		{"W", "Toggle issue in batch What-If", "Actionable", "actionable"},
		{"PgUp", "Page up", "Actionable", "actionable"},
		{"PgDn", "Page down", "Actionable", "actionable"},
		{"a", "Close actionable view", "Actionable", "actionable"},

		// Insights View (i)
		{"g", "Go to top", "Insights", "insights"},
		{"h", "Previous panel", "Insights", "insights"},
		{"l", "Next panel", "Insights", "insights"},
		{"tab", "Next panel", "Insights", "insights"},
		{"shift+tab", "Previous panel", "Insights", "insights"},
		{"ctrl+j", "Scroll detail down", "Insights", "insights"},
		{"ctrl+k", "Scroll detail up", "Insights", "insights"},
		{"e", "Toggle explanations", "Insights", "insights"},
		{"x", "Calculation proof", "Insights", "insights"},
		{"m", "Heatmap toggle", "Insights", "insights"},
		{"H", "Heatmap toggle", "Insights", "insights"},
		{"<", "Widen detail panel", "Insights", "insights"},
		{">", "Narrow detail panel", "Insights", "insights"},
		{"X", "Preflight cycle-cut removal", "Insights", "insights"},
		{"W", "Toggle issue in batch What-If", "Insights", "insights"},
		{"c", "Copy cycle-cut / priority / claim command", "Insights", "insights"},

		// History View (h)
		{"g", "Jump to graph view", "History", "history"},
		{"v", "Toggle git/bead mode", "History", "history"},
		{"/", "Search history", "History", "history"},
		{"A", "Filter by commit author", "History", "history"},
		{"c", "Cycle confidence filter", "History", "history"},
		{"tab", "Toggle focus", "History", "history"},
		{"t", "Toggle timeline pane", "History", "history"},
		{"f", "Toggle file tree", "History", "history"},
		{"J", "Detail scroll down / next hotspot bead", "History", "history"},
		{"K", "Detail scroll up / prev hotspot bead", "History", "history"},
		{"y", "Copy commit SHA / hotspot path", "History", "history"},
		{"+", "Confirm commit correlation", "History", "history"},
		{"-", "Reject commit correlation", "History", "history"},
		{"x", "Ignore commit correlation", "History", "history"},
		{"O", "Toggle orphan commits audit", "History", "history"},
		{"H", "Toggle code hotspots & co-change view", "History", "history"},
		{"W", "Toggle causality & wait analysis", "History", "history"},
		{"o", "Open commit in browser / hotspot bead", "History", "history"},
		{"h", "Close history view", "History", "history"},

		// Flow Matrix (f)
		{"g", "Go to top", "Flow", "flow"},
		{"tab", "Switch matrix/list panel", "Flow", "flow"},
		{"u", "Select top cascade unblocker", "Flow", "flow"},
		{"enter", "Label drilldown / issue detail", "Flow", "flow"},
		{"f", "Back / close flow matrix", "Flow", "flow"},

		// Attention View (])
		{"g", "Go to top", "Attention", "attention"},
		{"enter", "Label drilldown", "Attention", "attention"},
		{"1-9", "Filter list by rank", "Attention", "attention"},
		{"]", "Close attention view", "Attention", "attention"},

		// Label Dashboard ([)
		{"g", "Go to top", "Label", "label"},
		{"enter", "Filter list by label", "Label", "label"},
		{"h", "Label health detail", "Label", "label"},
		{"d", "Label drilldown", "Label", "label"},
		{"v", "Velocity comparison", "Label", "label"},
		{"[", "Close label dashboard", "Label", "label"},

		// Velocity Comparison (v in Label Dashboard)
		{"g", "Go to top", "Velocity", "velocity"},
		{"j", "Next label row", "Velocity", "velocity"},
		{"k", "Previous label row", "Velocity", "velocity"},
		{"enter", "Filter list by label", "Velocity", "velocity"},
		{"v", "Return to label dashboard", "Velocity", "velocity"},

		// Sprint Dashboard (P)
		{"P", "Close sprint dashboard", "Sprint", "sprint"},
		{"j", "Next sprint", "Sprint", "sprint"},
		{"k", "Previous sprint", "Sprint", "sprint"},
		{"tab", "Next sprint bead", "Sprint", "sprint"},
		{"shift+tab", "Previous sprint bead", "Sprint", "sprint"},
		{"n", "Next sprint bead", "Sprint", "sprint"},
		{"p", "Previous sprint bead", "Sprint", "sprint"},
		{"enter", "Jump to selected sprint bead", "Sprint", "sprint"},
	}
}

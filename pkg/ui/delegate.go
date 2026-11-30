package ui

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/Dicklesworthstone/beads_viewer/pkg/recipe"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// IssueDelegate renders issue items in the list
type IssueDelegate struct {
	Theme             Theme
	ShowPriorityHints bool
	PriorityHints     map[string]*analysis.PriorityRecommendation
	WorkspaceMode     bool // When true, shows repo prefix badges
	ShowSearchScores  bool // Show semantic/hybrid score badge when search is active
	Columns           []string
	TruncateTitle     int
	MetricNames       []string
	MetricValues      map[string]map[string]float64
	BlockerCounts     map[string]int
	ReferenceNow      time.Time
	SortMode          SortMode                        // Active list sort mode (drives Risk/ETA badge visibility)
	RiskByID          map[string]analysis.RiskSignals // Scoped operational risk signals for active issues
	WhatIfBatchSet    map[string]bool                 // Issue IDs selected in main-list Batch What-If
	Readiness         *model.ReadinessIndex           // Readiness index for [not-ready] label indicator (W40-5)
}

// IssueGroupItem is a navigable header in the existing issue list. It carries
// no issue identity; opening it toggles its rows instead of opening a detail.
type IssueGroupItem struct {
	Key       string
	Count     int
	Collapsed bool
}

func (i IssueGroupItem) FilterValue() string { return "" }

func (d IssueDelegate) Height() int {
	return 1
}

func (d IssueDelegate) Spacing() int {
	return 0
}

func (d IssueDelegate) Update(msg tea.Msg, m *list.Model) tea.Cmd {
	return nil
}

func (d IssueDelegate) Render(w io.Writer, m list.Model, index int, listItem list.Item) {
	if group, ok := listItem.(IssueGroupItem); ok {
		marker := "▾"
		if group.Collapsed {
			marker = "▸"
		}
		row := fmt.Sprintf("%s %s (%d) · Enter to toggle", marker, group.Key, group.Count)
		fmt.Fprint(w, d.styleRow(row, max(1, m.Width()-1), index == m.Index()))
		return
	}
	i, ok := listItem.(IssueItem)
	if !ok {
		return
	}
	if len(d.Columns) > 0 || len(d.MetricNames) > 0 {
		d.renderConfiguredRow(w, m, index, i)
		return
	}

	t := d.Theme
	width := m.Width()
	if width <= 0 {
		width = 80
	}
	// Reduce width by 1 to prevent terminal wrapping on the exact edge
	width = width - 1

	isSelected := index == m.Index()

	// ══════════════════════════════════════════════════════════════════════════
	// POLISHED ROW LAYOUT - Stripe-level visual hierarchy
	// Layout: [sel] [type] [prio-badge] [status-badge] [ID] [title...] [meta]
	// ══════════════════════════════════════════════════════════════════════════

	// Get all the data
	icon, iconColor := t.GetTypeIcon(string(i.Issue.IssueType))
	idStr := i.Issue.ID
	title := i.Issue.Title
	ageStr := FormatTimeRel(i.Issue.CreatedAt)
	if !d.ReferenceNow.IsZero() {
		ageStr = FormatTimeRelAt(i.Issue.CreatedAt, d.ReferenceNow)
	}
	commentCount := len(i.Issue.Comments)

	// Measure actual icon display width (emojis vary: 1-2 cells)
	iconDisplayWidth := lipgloss.Width(icon)

	// Calculate widths for right-side columns (fixed)
	rightWidth := 0
	var rightParts []string

	// Show Age and Comments only if we have reasonable width
	if width > 60 {
		// Age - with subtle styling (using pre-computed style)
		rightParts = append(rightParts, t.MutedText.Render(fmt.Sprintf("%8s", ageStr)))
		rightWidth += 9

		// Comments with icon - use lipgloss.Width for accurate emoji measurement
		if commentCount > 0 {
			commentStr := fmt.Sprintf("💬%d", commentCount)
			rightParts = append(rightParts, t.InfoText.Render(commentStr))
			rightWidth += lipgloss.Width(commentStr) + 1 // +1 for spacing
		} else {
			rightParts = append(rightParts, "   ")
			rightWidth += 3
		}
	}

	// Sparkline (Graph Score) - visualization of importance
	if width > 120 {
		spark := RenderSparkline(i.GraphScore, 5)
		sparkColor := GetHeatmapColor(i.GraphScore, t)
		sparkStyle := t.Renderer.NewStyle().Foreground(sparkColor)
		rightParts = append(rightParts, sparkStyle.Render(spark))
		rightWidth += 6 // 5 + 1 spacing
	}

	// Assignee (if present and we have room)
	if width > 100 && i.Issue.Assignee != "" {
		assignee := truncateRunesHelper(i.Issue.Assignee, 12, "…")
		rightParts = append(rightParts, t.SecondaryText.Render(fmt.Sprintf("@%-12s", assignee)))
		rightWidth += 14
	}

	// Labels (if present and we have room) - render as mini tags
	if width > 140 && len(i.Issue.Labels) > 0 {
		labelStr := truncateRunesHelper(strings.Join(i.Issue.Labels, ","), 20, "…")
		labelStyle := t.Renderer.NewStyle().
			Foreground(ColorPrimary).
			Background(ColorBgSubtle).
			Padding(0, 1)
		rightParts = append(rightParts, labelStyle.Render(labelStr))
		rightWidth += lipgloss.Width(labelStyle.Render(labelStr)) + 1
	}

	// Left side fixed columns with polished badges
	// [selector 2] [whatif 0-4] [repo-badge 0-6] [icon 1-2] [prio-badge 3] [hint 1-2] [status-badge 6] [id dynamic] [space]
	// Use measured iconDisplayWidth instead of hardcoded value for proper alignment
	leftFixedWidth := 2 + iconDisplayWidth + 1 // selector(2) + icon(measured) + space(1)

	// Batch What-If badge (W39-4)
	var whatIfBadge string
	if d.WhatIfBatchSet != nil && d.WhatIfBatchSet[i.Issue.ID] {
		whatIfBadge = t.PrimaryBold.Render("[W]")
		leftFixedWidth += lipgloss.Width(whatIfBadge) + 1
	}

	// Repo badge width (workspace mode)
	var repoBadge string
	if d.WorkspaceMode && i.RepoPrefix != "" {
		// Create a compact repo badge like [API] or [WEB]
		repoBadge = RenderRepoBadge(i.RepoPrefix)
		leftFixedWidth += lipgloss.Width(repoBadge) + 1
	}

	// Priority badge (polished)
	prioBadge := RenderPriorityBadge(i.Issue.Priority)
	prioBadgeWidth := lipgloss.Width(prioBadge)
	leftFixedWidth += prioBadgeWidth + 1

	// Priority hint indicator
	if d.ShowPriorityHints {
		leftFixedWidth += 2
	}

	// Triage indicator width (bv-151) - use lipgloss.Width for accurate emoji measurement
	if i.IsQuickWin {
		leftFixedWidth += lipgloss.Width("⭐") + 1 // emoji + space
	} else if i.IsBlocker && i.UnblocksCount > 0 {
		leftFixedWidth += lipgloss.Width(fmt.Sprintf("🔓%d", i.UnblocksCount)) + 1 // emoji+count + space
	} else if i.UnblocksCount > 0 {
		leftFixedWidth += lipgloss.Width(fmt.Sprintf("↪%d", i.UnblocksCount)) + 1 // arrow+count + space
	}

	// Status badge (polished)
	statusBadge := RenderStatusBadge(string(i.Issue.Status))
	statusBadgeWidth := lipgloss.Width(statusBadge)
	leftFixedWidth += statusBadgeWidth + 1

	// Search score badge (semantic/hybrid)
	var searchBadge string
	if d.ShowSearchScores && i.SearchScoreSet {
		scoreStr := fmt.Sprintf("%.2f", i.SearchScore)
		searchBadge = t.InfoBold.Render(fmt.Sprintf("[%s]", scoreStr))
		leftFixedWidth += lipgloss.Width(searchBadge) + 1
	}

	// ID width - use actual visual width, but cap reasonably
	idWidth := lipgloss.Width(idStr)
	if idWidth > 35 {
		idWidth = 35
		idStr = truncateRunesHelper(idStr, 35, "…")
	}
	leftFixedWidth += idWidth + 1

	// Diff badge width adjustment
	if badge := i.DiffStatus.Badge(); badge != "" {
		leftFixedWidth += lipgloss.Width(badge) + 1
	}

	// P35-A2-3 / W40-5: Operational Risk, ETA, and [not-ready] telemetry badges for active issues,
	// added only when title budget remains >= 10 columns so narrow rows never clip.
	if width >= 72 && !isClosedLikeStatus(i.Issue.Status) {
		var telemetryParts []string
		if !i.Issue.IsTemplate && !i.Issue.Pinned && i.Issue.Status != model.StatusPinned && !i.Issue.Ephemeral &&
			d.Readiness != nil && d.Readiness.IsNotReady(i.Issue.ID) {
			nrStr := "[not-ready]"
			badgeW := lipgloss.Width(nrStr) + 1
			if width-leftFixedWidth-rightWidth-badgeW-2 >= 10 {
				telemetryParts = append(telemetryParts, t.MutedText.Render(nrStr))
				rightWidth += badgeW
			}
		}
		riskScore := 0.0
		hasRisk := false
		if d.RiskByID != nil {
			if sig, ok := d.RiskByID[i.Issue.ID]; ok && sig.CompositeRisk > 0 {
				riskScore = sig.CompositeRisk
				hasRisk = true
			}
		} else if i.HasRisk && i.RiskScore > 0 {
			riskScore = i.RiskScore
			hasRisk = true
		}
		if hasRisk && (d.SortMode == SortRisk || riskScore >= 0.45) {
			pct := int(riskScore*100 + 0.5)
			if pct > 100 {
				pct = 100
			} else if pct < 0 {
				pct = 0
			}
			riskStr := fmt.Sprintf("⚠%d%%", pct)
			badgeW := lipgloss.Width(riskStr) + 1
			if width-leftFixedWidth-rightWidth-badgeW-2 >= 10 {
				var riskStyled string
				switch {
				case riskScore >= 0.65:
					riskStyled = t.Renderer.NewStyle().Foreground(ColorDanger).Bold(true).Render(riskStr)
				case riskScore >= 0.45:
					riskStyled = t.Renderer.NewStyle().Foreground(ColorWarning).Bold(true).Render(riskStr)
				default:
					riskStyled = t.MutedText.Render(riskStr)
				}
				telemetryParts = append(telemetryParts, riskStyled)
				rightWidth += badgeW
			}
		}
		if d.SortMode == SortETA && i.HasETA && i.ETADays > 0 {
			etaStr := fmt.Sprintf("~%.1fd", i.ETADays)
			badgeW := lipgloss.Width(etaStr) + 1
			if width-leftFixedWidth-rightWidth-badgeW-2 >= 10 {
				telemetryParts = append(telemetryParts, t.InfoText.Render(etaStr))
				rightWidth += badgeW
			}
		}
		if len(telemetryParts) > 0 {
			rightParts = append(telemetryParts, rightParts...)
		}
	}

	// Title gets everything in between
	titleWidth := width - leftFixedWidth - rightWidth - 2
	if titleWidth < 5 {
		titleWidth = 5
	}
	if d.TruncateTitle > 0 {
		titleWidth = min(titleWidth, d.TruncateTitle)
	}

	// Truncate title if needed
	title = truncateRunesHelper(title, titleWidth, "…")

	// Pad title to fill space
	currentWidth := lipgloss.Width(title)
	if currentWidth < titleWidth {
		title = title + strings.Repeat(" ", titleWidth-currentWidth)
	}

	// ══════════════════════════════════════════════════════════════════════════
	// BUILD THE ROW
	// ══════════════════════════════════════════════════════════════════════════
	var leftSide strings.Builder

	// Selection indicator with accent color (using pre-computed style)
	if isSelected {
		leftSide.WriteString(t.PrimaryBold.Render("▸ "))
	} else {
		leftSide.WriteString("  ")
	}

	// Batch What-If indicator (W39-4)
	if whatIfBadge != "" {
		leftSide.WriteString(whatIfBadge)
		leftSide.WriteString(" ")
	}

	// Repo badge (workspace mode)
	if repoBadge != "" {
		leftSide.WriteString(repoBadge)
		leftSide.WriteString(" ")
	}

	// Type icon with color
	leftSide.WriteString(t.Renderer.NewStyle().Foreground(iconColor).Render(icon))
	leftSide.WriteString(" ")

	// Priority badge (polished)
	leftSide.WriteString(prioBadge)
	leftSide.WriteString(" ")

	// Priority hint indicator (↑/↓) - using pre-computed styles
	if d.ShowPriorityHints && d.PriorityHints != nil {
		if hint, ok := d.PriorityHints[i.Issue.ID]; ok {
			if hint.Direction == "increase" {
				leftSide.WriteString(t.PriorityUpArrow.Render("↑"))
			} else if hint.Direction == "decrease" {
				leftSide.WriteString(t.PriorityDownArrow.Render("↓"))
			}
		} else {
			leftSide.WriteString(" ")
		}
		leftSide.WriteString(" ")
	}

	// Triage indicators (bv-151): Quick win ⭐ and Unblocks count 🔓 - using pre-computed styles
	triageIndicator := ""
	if i.IsQuickWin {
		triageIndicator = t.TriageStar.Render("⭐")
	} else if i.IsBlocker && i.UnblocksCount > 0 {
		triageIndicator = t.TriageUnblocks.Render(fmt.Sprintf("🔓%d", i.UnblocksCount))
	} else if i.UnblocksCount > 0 {
		triageIndicator = t.TriageUnblocksAlt.Render(fmt.Sprintf("↪%d", i.UnblocksCount))
	}
	if triageIndicator != "" {
		leftSide.WriteString(triageIndicator)
		leftSide.WriteString(" ")
	}

	// Status badge (polished)
	leftSide.WriteString(statusBadge)
	leftSide.WriteString(" ")

	// Search score badge (optional)
	if searchBadge != "" {
		leftSide.WriteString(searchBadge)
		leftSide.WriteString(" ")
	}

	// ID with secondary styling (using pre-computed style base)
	idStyle := t.SecondaryText
	if isSelected {
		idStyle = idStyle.Bold(true)
	}
	leftSide.WriteString(idStyle.Render(idStr))
	leftSide.WriteString(" ")

	// Diff badge (time-travel mode)
	if badge := i.DiffStatus.Badge(); badge != "" {
		leftSide.WriteString(badge)
		leftSide.WriteString(" ")
	}

	// Title with emphasis when selected
	titleStyle := t.Renderer.NewStyle()
	if isSelected {
		titleStyle = titleStyle.Foreground(t.Primary).Bold(true)
	} else {
		titleStyle = titleStyle.Foreground(lipgloss.AdaptiveColor{Light: "#333333", Dark: "#E8E8E8"})
	}
	leftSide.WriteString(titleStyle.Render(title))

	// Right side
	rightSide := strings.Join(rightParts, " ")

	// Combine: left + padding + right
	leftLen := lipgloss.Width(leftSide.String())
	rightLen := lipgloss.Width(rightSide)
	padding := width - leftLen - rightLen
	if padding < 0 {
		padding = 0
	}

	// Construct the row string
	row := leftSide.String() + strings.Repeat(" ", padding) + rightSide

	// Apply row background for selection and clamp width
	rowStyle := t.Renderer.NewStyle().Width(width).MaxWidth(width)
	if isSelected {
		row = rowStyle.Background(t.Highlight).Render(row)
	} else {
		row = rowStyle.Render(row)
	}

	fmt.Fprint(w, row)
}

func (d IssueDelegate) styleRow(row string, width int, selected bool) string {
	style := d.Theme.Renderer.NewStyle().Width(width).MaxWidth(width)
	if selected {
		style = style.Background(d.Theme.Highlight).Bold(true)
	}
	return style.Render(ansi.Truncate(row, width, "…"))
}

// Configured columns share the normal delegate, selection and width handling.
// All metric/dependency values are prepared once when data changes.
func (d IssueDelegate) renderConfiguredRow(w io.Writer, m list.Model, index int, item IssueItem) {
	width := max(1, m.Width()-1)
	columns := d.Columns
	if len(columns) == 0 {
		columns = []string{"id", "title", "status", "priority"}
	}
	values := make([]string, len(columns))
	date := func(t time.Time) string {
		if t.IsZero() {
			return "—"
		}
		return t.Format("2006-01-02")
	}
	var priorityArrow string
	if d.ShowPriorityHints && d.PriorityHints != nil {
		if hint, ok := d.PriorityHints[item.Issue.ID]; ok {
			switch hint.Direction {
			case "increase":
				priorityArrow = "↑"
			case "decrease":
				priorityArrow = "↓"
			}
		}
	}
	hasRepoColumn := false
	for _, rawColumn := range columns {
		if canonical, ok := recipe.CanonicalViewColumn(rawColumn); ok && canonical == "repo" {
			hasRepoColumn = true
			break
		}
	}
	fixedWidth := 2
	repoCell := ""
	if d.WorkspaceMode && !hasRepoColumn {
		trimmedRepo := strings.TrimSpace(item.RepoPrefix)
		if trimmedRepo != "" {
			repoCell = fmt.Sprintf("[%s]", strings.ToUpper(trimmedRepo))
		} else {
			repoCell = "    "
		}
		fixedWidth += lipgloss.Width(repoCell) + 3
	}
	titleIndex := -1
	hasPriorityColumn := false
	for n, rawColumn := range columns {
		column := rawColumn
		if canonical, ok := recipe.CanonicalViewColumn(rawColumn); ok {
			column = canonical
		}
		switch column {
		case "id":
			values[n] = item.Issue.ID
		case "title":
			titleIndex = n
		case "status":
			values[n] = string(item.Issue.Status)
		case "priority":
			hasPriorityColumn = true
			values[n] = fmt.Sprintf("P%d%s", item.Issue.Priority, priorityArrow)
		case "assignee":
			if item.Issue.Assignee != "" {
				values[n] = "@" + item.Issue.Assignee
			} else {
				values[n] = "—"
			}
		case "created":
			values[n] = date(item.Issue.CreatedAt)
		case "updated":
			values[n] = date(item.Issue.UpdatedAt)
		case "tags":
			values[n] = strings.Join(item.Issue.Labels, ",")
		case "blockers":
			values[n] = fmt.Sprintf("blockers:%d", d.BlockerCounts[item.Issue.ID])
		case "repo":
			repoVal := strings.TrimSpace(item.Issue.SourceRepo)
			if repoVal == "" {
				repoVal = strings.TrimSpace(item.RepoPrefix)
			}
			if repoVal != "" {
				values[n] = repoVal
			} else {
				values[n] = "—"
			}
		}
		if column != "title" {
			values[n] = ansi.Truncate(values[n], max(4, width/3), "…")
			fixedWidth += lipgloss.Width(values[n])
		}
	}
	var inlineBadges []string
	if d.WhatIfBatchSet != nil && d.WhatIfBatchSet[item.Issue.ID] {
		inlineBadges = append(inlineBadges, "[W]")
	}
	if !hasPriorityColumn && priorityArrow != "" {
		inlineBadges = append(inlineBadges, priorityArrow)
	}
	if item.IsQuickWin {
		inlineBadges = append(inlineBadges, "⭐")
	} else if item.IsBlocker && item.UnblocksCount > 0 {
		inlineBadges = append(inlineBadges, fmt.Sprintf("🔓%d", item.UnblocksCount))
	} else if item.UnblocksCount > 0 {
		inlineBadges = append(inlineBadges, fmt.Sprintf("↪%d", item.UnblocksCount))
	}
	if d.ShowSearchScores && item.SearchScoreSet {
		inlineBadges = append(inlineBadges, fmt.Sprintf("[%.2f]", item.SearchScore))
	}
	if diffBadge := item.DiffStatus.Badge(); diffBadge != "" {
		inlineBadges = append(inlineBadges, diffBadge)
	}
	var optionalTelemetryBadges []string
	if width >= 72 && !isClosedLikeStatus(item.Issue.Status) {
		if !item.Issue.IsTemplate && !item.Issue.Pinned && item.Issue.Status != model.StatusPinned && !item.Issue.Ephemeral &&
			d.Readiness != nil && d.Readiness.IsNotReady(item.Issue.ID) {
			optionalTelemetryBadges = append(optionalTelemetryBadges, "[not-ready]")
		}
		riskScore := 0.0
		hasRisk := false
		if d.RiskByID != nil {
			if sig, ok := d.RiskByID[item.Issue.ID]; ok && sig.CompositeRisk > 0 {
				riskScore = sig.CompositeRisk
				hasRisk = true
			}
		} else if item.HasRisk && item.RiskScore > 0 {
			riskScore = item.RiskScore
			hasRisk = true
		}
		if hasRisk && (d.SortMode == SortRisk || riskScore >= 0.45) {
			pct := int(riskScore*100 + 0.5)
			if pct > 100 {
				pct = 100
			} else if pct < 0 {
				pct = 0
			}
			optionalTelemetryBadges = append(optionalTelemetryBadges, fmt.Sprintf("⚠%d%%", pct))
		}
		if d.SortMode == SortETA && item.HasETA && item.ETADays > 0 {
			optionalTelemetryBadges = append(optionalTelemetryBadges, fmt.Sprintf("~%.1fd", item.ETADays))
		}
	}
	var metrics []string
	for _, name := range d.MetricNames {
		value, available := d.MetricValues[name][item.Issue.ID]
		text := name + ":—"
		if available {
			text = fmt.Sprintf("%s:%.3g", name, value)
		}
		metrics = append(metrics, text)
	}
	// P35-A2-3: Only attach Risk/ETA inline badges in configured rows when title budget remains >= 10 cells.
	if len(optionalTelemetryBadges) > 0 {
		baseAvail := max(1, width-fixedWidth-(len(columns)-1)*3)
		if len(metrics) > 0 {
			baseAvail = max(min(8, baseAvail), baseAvail-(lipgloss.Width(strings.Join(metrics, " "))+3))
		}
		usedBadgeW := 0
		if len(inlineBadges) > 0 {
			usedBadgeW = lipgloss.Width(strings.Join(inlineBadges, " ")) + 1
		}
		for _, tb := range optionalTelemetryBadges {
			addW := lipgloss.Width(tb) + 1
			if baseAvail-usedBadgeW-addW >= 10 {
				inlineBadges = append(inlineBadges, tb)
				usedBadgeW += addW
			}
		}
	}
	badgePrefix := ""
	if len(inlineBadges) > 0 {
		badgePrefix = strings.Join(inlineBadges, " ")
	}
	if titleIndex >= 0 {
		available := max(1, width-fixedWidth-(len(columns)-1)*3)
		// Always reserve right-side space for inline metrics so metrics never collide with or get clipped by titles.
		if len(metrics) > 0 {
			metricReserve := lipgloss.Width(strings.Join(metrics, " ")) + 3
			minTitle := min(8, available)
			available = max(minTitle, available-metricReserve)
		}
		if badgePrefix != "" {
			badgeReserve := lipgloss.Width(badgePrefix) + 1
			available = max(4, available-badgeReserve)
		}
		if d.TruncateTitle > 0 {
			available = min(available, d.TruncateTitle)
		}
		truncatedTitle := ansi.Truncate(item.Issue.Title, available, "…")
		if badgePrefix != "" {
			values[titleIndex] = badgePrefix + " " + truncatedTitle
		} else {
			values[titleIndex] = truncatedTitle
		}
	} else if badgePrefix != "" && len(values) > 0 {
		lastIdx := len(values) - 1
		values[lastIdx] = values[lastIdx] + " " + badgePrefix
	}
	prefix := "  "
	if index == m.Index() {
		prefix = "▸ "
	}
	cells := values
	if d.WorkspaceMode && !hasRepoColumn {
		cells = append([]string{repoCell}, values...)
	}
	row := prefix + strings.Join(cells, " │ ")
	if len(metrics) > 0 {
		row += " │ " + strings.Join(metrics, " ")
	}
	fmt.Fprint(w, d.styleRow(row, width, index == m.Index()))
}

func recipeMetricNames(r *recipe.Recipe) []string {
	if r == nil {
		return nil
	}
	if len(r.Metrics) > 0 {
		return append([]string(nil), r.Metrics...)
	}
	if r.View.ShowMetrics {
		return []string{"pagerank", "impact", "triage"}
	}
	return nil
}

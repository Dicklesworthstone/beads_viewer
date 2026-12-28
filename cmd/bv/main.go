package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/pprof"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	json "github.com/goccy/go-json"
	"github.com/spf13/cobra"
	flag "github.com/spf13/pflag"

	toon "github.com/Dicklesworthstone/toon-go"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"github.com/Dicklesworthstone/beads_viewer/internal/datasource"
	"github.com/Dicklesworthstone/beads_viewer/internal/docgen"
	"github.com/Dicklesworthstone/beads_viewer/internal/env"
	"github.com/Dicklesworthstone/beads_viewer/pkg/agents"
	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/baseline"
	"github.com/Dicklesworthstone/beads_viewer/pkg/correlation"
	"github.com/Dicklesworthstone/beads_viewer/pkg/drift"
	"github.com/Dicklesworthstone/beads_viewer/pkg/export"
	"github.com/Dicklesworthstone/beads_viewer/pkg/hooks"
	"github.com/Dicklesworthstone/beads_viewer/pkg/loader"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
	"github.com/Dicklesworthstone/beads_viewer/pkg/recipe"
	"github.com/Dicklesworthstone/beads_viewer/pkg/search"
	"github.com/Dicklesworthstone/beads_viewer/pkg/ui"
	"github.com/Dicklesworthstone/beads_viewer/pkg/updater"
	"github.com/Dicklesworthstone/beads_viewer/pkg/version"
	"github.com/Dicklesworthstone/beads_viewer/pkg/watcher"
	"github.com/Dicklesworthstone/beads_viewer/pkg/workspace"

	tea "github.com/charmbracelet/bubbletea"
)

type modifierFlagRule struct {
	modifier string
	requires []string
}

type enumFlagRule struct {
	name    string
	allowed []string
}

type primaryCommandGroup struct {
	flags []string
}

func validateModifierFlags(flags *flag.FlagSet, rules []modifierFlagRule) error {
	for _, rule := range rules {
		if !flags.Changed(rule.modifier) {
			continue
		}
		if hasActiveRequiredFlag(flags, rule.requires...) {
			continue
		}

		return fmt.Errorf("--%s requires %s%s", rule.modifier, formatRequiredFlags(rule.requires), formatModifierRecoveryExamples(rule.modifier))
	}

	return nil
}

func formatModifierRecoveryExamples(modifier string) string {
	examples := modifierRecoveryExamples(modifier)
	if len(examples) == 0 {
		return ""
	}
	if len(examples) == 1 {
		return "\nTry: `" + examples[0] + "`."
	}

	var b strings.Builder
	b.WriteString("\nTry one of:")
	for _, example := range examples {
		b.WriteString("\n  `")
		b.WriteString(example)
		b.WriteString("`")
	}
	return b.String()
}

func modifierRecoveryExamples(modifier string) []string {
	switch modifier {
	case "robot-search", "search-limit", "search-min-score", "search-mode", "search-preset", "search-weights":
		return []string{
			`bv robot-search "login oauth" --json`,
			`bv --search "login oauth" --robot-search --format json`,
		}
	case "robot-diff":
		return []string{
			"bv robot-diff HEAD~1 --json",
			"bv --robot-diff --diff-since HEAD~1 --format json",
		}
	case "schema-command":
		return []string{"bv robot-schema triage --json"}
	case "graph-format", "graph-depth":
		return []string{"bv robot-graph mermaid --json"}
	case "graph-root":
		return []string{"bv robot-graph json --graph-root A --json"}
	case "severity", "alert-type", "alert-label":
		return []string{"bv robot-alerts --severity critical --json"}
	case "robot-drift":
		return []string{"bv --check-drift --robot-drift --format json"}
	case "history-since", "history-limit", "min-confidence":
		return []string{"bv robot-history --history-since \"30 days ago\" --json"}
	case "robot-history-timeout-ms":
		return []string{"bv robot-triage --robot-history-timeout-ms 10000 --json"}
	case "brief":
		return []string{"bv robot-triage --brief --json"}
	case "correlation-by", "correlation-reason":
		return []string{"bv robot-confirm-correlation deadbeef:A --correlation-by agent --json"}
	case "orphans-min-score":
		return []string{"bv robot-orphans --orphans-min-score 30 --json"}
	case "file-beads-limit":
		return []string{"bv robot-file-beads README.md --file-beads-limit 10 --json"}
	case "hotspots-limit":
		return []string{"bv robot-file-hotspots --hotspots-limit 10 --json"}
	case "relations-threshold", "relations-limit":
		return []string{"bv robot-file-relations README.md --relations-limit 10 --json"}
	case "related-min-relevance", "related-max-results", "related-include-closed":
		return []string{"bv robot-related A --related-max-results 5 --json"}
	case "network-depth":
		return []string{"bv robot-impact-network A --network-depth 2 --json"}
	case "forecast-label", "forecast-sprint", "forecast-agents":
		return []string{"bv robot-forecast all --forecast-agents 3 --json"}
	case "agents", "capacity-label":
		return []string{"bv robot-capacity --agents 3 --json"}
	case "robot-by-label":
		// Other robot commands are scoped by label with --label, which is
		// easy to miss when --robot-by-label reads like the general filter.
		return []string{
			"bv robot-priority --robot-by-label backend --json",
			"bv robot-triage --label backend --json",
		}
	case "robot-by-assignee":
		return []string{"bv robot-priority --robot-by-assignee alice --json"}
	case "script-limit", "script-format":
		return []string{"bv --emit-script --script-limit 5"}
	case "pages-title", "pages-include-closed", "pages-include-history":
		return []string{`bv --export-pages ./bv-pages --pages-title "Nightly Build"`}
	case "no-live-reload":
		return []string{"bv --preview-pages ./bv-pages --no-live-reload"}
	case "watch-export":
		return []string{"bv --export-pages ./bv-pages --watch-export"}
	case "debug-width", "debug-height":
		return []string{"bv --debug-render triage --debug-width 120 --debug-height 40"}
	default:
		return nil
	}
}

func validateEnumFlags(flags *flag.FlagSet, rules []enumFlagRule) error {
	for _, rule := range rules {
		if !flags.Changed(rule.name) {
			continue
		}

		value, err := flags.GetString(rule.name)
		if err != nil {
			return fmt.Errorf("reading --%s: %w", rule.name, err)
		}

		normalized := strings.ToLower(strings.TrimSpace(value))
		if normalized == "" {
			return fmt.Errorf("invalid --%s %q (expected one of %s)", rule.name, value, joinAllowedValues(rule.allowed))
		}

		valid := false
		for _, allowed := range rule.allowed {
			if normalized == allowed {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("invalid --%s %q (expected one of %s)%s", rule.name, value, joinAllowedValues(rule.allowed), formatDidYouMean(normalized, rule.allowed))
		}
	}

	return nil
}

func isDiffComposableExportActive(flags *flag.FlagSet) bool {
	for _, name := range []string{"export", "export-md", "export-graph", "export-pages", "pages", "priority-brief", "agent-brief"} {
		if isFlagActive(flags, name) || (primaryStringCommandFlags[name] && flags.Changed(name)) {
			return true
		}
	}
	return false
}

func validateExclusivePrimaryCommands(flags *flag.FlagSet, groups []primaryCommandGroup) error {
	activeGroups := make([]string, 0, len(groups))
	for _, group := range groups {
		active := activePrimaryFlags(flags, group.flags)
		if len(active) == 0 {
			continue
		}
		// Allow --diff-since (without --robot-diff) to compose as a changelog
		// modifier on export and brief targets while keeping --diff-since
		// mutually exclusive with other primary commands (e.g. --robot-triage).
		if len(active) == 1 && active[0] == "--diff-since" && isDiffComposableExportActive(flags) {
			continue
		}
		activeGroups = append(activeGroups, strings.Join(active, ", "))
	}

	if len(activeGroups) <= 1 {
		return nil
	}

	return fmt.Errorf("multiple primary robot commands specified: %s", strings.Join(activeGroups, " | "))
}

func activePrimaryFlags(flags *flag.FlagSet, names []string) []string {
	active := make([]string, 0, len(names))
	for _, name := range names {
		if isFlagActive(flags, name) || (primaryStringCommandFlags[name] && flags.Changed(name)) {
			active = append(active, "--"+name)
		}
	}
	return active
}

func joinAllowedValues(values []string) string {
	return strings.Join(values, ", ")
}

func formatDidYouMean(value string, allowed []string) string {
	if suggestion := suggestClosest(value, allowed); suggestion != "" {
		return fmt.Sprintf("; did you mean %q?", suggestion)
	}
	return ""
}

func suggestClosest(value string, allowed []string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || len(allowed) == 0 {
		return ""
	}

	best := ""
	bestDist := maxSuggestionDistance(value)
	for _, candidate := range allowed {
		normalized := strings.ToLower(strings.TrimSpace(candidate))
		if normalized == "" {
			continue
		}
		dist := levenshteinDistance(value, normalized)
		if dist <= bestDist && (best == "" || dist < bestDist || normalized < strings.ToLower(best)) {
			best = candidate
			bestDist = dist
		}
	}
	return best
}

func maxSuggestionDistance(value string) int {
	switch n := len(value); {
	case n <= 4:
		return 2
	case n <= 10:
		return 3
	default:
		return 4
	}
}

func levenshteinDistance(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return len(b)
	}
	if b == "" {
		return len(a)
	}

	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			cur[j] = minInt(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

func minInt(first int, rest ...int) int {
	min := first
	for _, v := range rest {
		if v < min {
			min = v
		}
	}
	return min
}

func hasActiveRequiredFlag(flags *flag.FlagSet, names ...string) bool {
	for _, name := range names {
		if isFlagActive(flags, name) {
			return true
		}
	}
	return false
}

var primaryStringCommandFlags = map[string]bool{
	"export-graph":              true,
	"robot-docs":                true,
	"robot-burndown":            true,
	"robot-forecast":            true,
	"bead-history":              true,
	"robot-explain-correlation": true,
	"robot-confirm-correlation": true,
	"robot-reject-correlation":  true,
	"robot-ignore-correlation":  true,
	"robot-file-beads":          true,
	"robot-commit":              true,
	"robot-impact":              true,
	"robot-file-relations":      true,
	"robot-related":             true,
	"robot-blocker-chain":       true,
	"robot-whatif":              true,
	"robot-check-dep":           true,
	"robot-cass":                true,
	"robot-impact-network":      true,
	"robot-causality":           true,
	"robot-sprint-show":         true,
	"diff-since":                true,
	"search":                    true,
	"save-baseline":             true,
	"feedback-accept":           true,
	"feedback-ignore":           true,
	"export":                    true,
	"export-md":                 true,
	"export-pages":              true,
	"preview-pages":             true,
	"priority-brief":            true,
	"agent-brief":               true,
	"debug-render":              true,
}

// optionalValueStringFlags maps string flags that may be passed bare (without
// an explicit value) to their canonical default value. Shared between
// isFlagActive and normalizeOptionalValueCLIFlags so bare forms never fail
// pflag parsing with "flag needs an argument".
var optionalValueStringFlags = map[string]string{
	"export-graph":         "html",
	"save-baseline":        "",
	"robot-impact-network": "all",
}

func canonicalOptionalValueStringFlag(name string) (string, string, bool) {
	for flagName, defaultVal := range optionalValueStringFlags {
		if strings.EqualFold(name, flagName) {
			return flagName, defaultVal, true
		}
	}
	return "", "", false
}

func isFlagActive(flags *flag.FlagSet, name string) bool {
	f := flags.Lookup(name)
	if f == nil {
		return false
	}

	switch f.Value.Type() {
	case "bool":
		v, err := flags.GetBool(name)
		return err == nil && v
	case "string":
		if _, isOptional := optionalValueStringFlags[name]; isOptional && flags.Changed(name) {
			return true
		}
		v, err := flags.GetString(name)
		return err == nil && strings.TrimSpace(v) != ""
	default:
		return flags.Changed(name)
	}
}

func formatRequiredFlags(names []string) string {
	if len(names) == 0 {
		return "another flag"
	}
	if len(names) == 1 {
		return "--" + names[0]
	}

	var parts []string
	for _, name := range names {
		parts = append(parts, "--"+name)
	}
	return "one of " + strings.Join(parts[:len(parts)-1], ", ") + " or " + parts[len(parts)-1]
}

func newRootCommand(run func() error) *cobra.Command {
	cmd := &cobra.Command{
		Use:                   "bv",
		Short:                 "A TUI viewer for beads issue tracker.",
		Args:                  cobra.NoArgs,
		SilenceErrors:         true,
		SilenceUsage:          true,
		DisableFlagsInUseLine: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return run()
		},
	}

	cmd.Flags().SortFlags = false
	cmd.Flags().AddFlagSet(flag.CommandLine)
	cmd.SetUsageFunc(func(cmd *cobra.Command) error {
		printRootHelp(cmd)
		return nil
	})
	cmd.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		printRootHelp(cmd)
	})
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return enrichFlagParseError(err, cmd.Flags(), nil)
	})

	return cmd
}

func normalizeOptionalValueCLIFlags(args []string) []string {
	rewritten := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rewritten = append(rewritten, args[i:]...)
			break
		}
		name, _, hasEq, _, ok := parseCLIFlagToken(arg)
		if ok && !hasEq {
			if canonical, defaultVal, isOptional := canonicalOptionalValueStringFlag(name); isOptional {
				if i+1 >= len(args) || args[i+1] == "--" || strings.HasPrefix(args[i+1], "-") {
					rewritten = append(rewritten, "--"+canonical+"="+defaultVal)
					continue
				}
			}
		}
		rewritten = append(rewritten, arg)
		if ok && !hasEq && flagTakesSeparateValue(name) && i+1 < len(args) {
			i++
			rewritten = append(rewritten, args[i])
		}
	}
	return rewritten
}

func rewriteSingleDashLongFlags(args []string, flags *flag.FlagSet) []string {
	rewritten := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rewritten = append(rewritten, args[i:]...)
			break
		}
		name, _, hasEq, isDoubleDash, ok := parseCLIFlagToken(arg)
		if !ok {
			rewritten = append(rewritten, arg)
			continue
		}
		outArg := arg
		if !isDoubleDash && len(name) > 1 && flags != nil && flags.Lookup(name) != nil {
			outArg = "-" + arg
		}
		rewritten = append(rewritten, outArg)
		if !hasEq && flagTakesSeparateValue(name) && i+1 < len(args) {
			i++
			rewritten = append(rewritten, args[i])
		}
	}
	return rewritten
}

func rewriteAgentIntentArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}

	if rewritten, ok := rewriteAgentIntentCommand(args); ok {
		return rewritten
	}

	rewritten := rewriteAgentIntentFlagAliases(args, inferAgentFlagContext(args))
	if containsAgentStructuredOutputAlias(args) && !hasPrimaryRobotArg(rewritten) && !hasNonRobotPrimaryArg(rewritten) {
		defaultRobotFlag := defaultStructuredRobotFlagForArgs(rewritten)
		filtered := make([]string, 0, len(rewritten)+1)
		filtered = append(filtered, defaultRobotFlag)
		for i := 0; i < len(rewritten); i++ {
			arg := rewritten[i]
			if arg == "--" {
				filtered = append(filtered, rewritten[i:]...)
				break
			}
			if name, eqVal, hasEq, _, ok := parseCLIFlagToken(arg); ok {
				if !hasEq && flagTakesSeparateValue(name) {
					filtered = append(filtered, arg)
					if i+1 < len(rewritten) {
						i++
						filtered = append(filtered, rewritten[i])
					}
					continue
				}
				if hasEq && strings.EqualFold("--"+name, defaultRobotFlag) && isNegatedBoolFlagValue(eqVal) {
					continue
				}
			}
			filtered = append(filtered, arg)
		}
		return filtered
	}
	return rewritten
}

func defaultStructuredRobotFlagForArgs(args []string) string {
	for i := 0; i < len(args); i++ {
		raw := args[i]
		if raw == "--" {
			break
		}
		name, eqVal, hasEq, _, ok := parseCLIFlagToken(raw)
		if !ok {
			continue
		}
		takesVal := flagTakesSeparateValue(name)
		val := eqVal
		if !hasEq && takesVal && i+1 < len(args) {
			i++
			val = args[i]
		}
		switch strings.ToLower(name) {
		case "search":
			if strings.TrimSpace(val) != "" {
				return "--robot-search"
			}
		case "diff-since":
			if strings.TrimSpace(val) != "" {
				return "--robot-diff"
			}
		}
	}
	return "--robot-triage"
}

func inferAgentFlagContext(args []string) string {
	hasEmitScript := false
	hasTriage := false
	detected := ""
	for i := 0; i < len(args); i++ {
		raw := args[i]
		if raw == "--" {
			break
		}
		name, eqVal, hasEq, _, ok := parseCLIFlagToken(raw)
		if !ok {
			continue
		}
		takesVal := flagTakesSeparateValue(name)
		if !takesVal && hasEq && isNegatedBoolFlagValue(eqVal) {
			continue
		}
		switch strings.ToLower(name) {
		case "emit-script":
			hasEmitScript = true
		case "robot-triage", "robot-triage-by-track", "robot-triage-by-label":
			hasTriage = true
		case "robot-next":
			detected = "next"
		case "search", "robot-search":
			detected = "search"
		case "robot-history", "bead-history":
			detected = "history"
		case "robot-causality":
			detected = "causality"
		case "robot-impact":
			detected = "impact"
		case "robot-impact-network":
			detected = "impact-network"
		case "robot-label-attention":
			detected = "label-attention"
		case "robot-file-beads":
			detected = "file-beads"
		case "robot-commit":
			detected = "commit"
		case "robot-cass":
			detected = "cass"
		case "robot-file-hotspots":
			detected = "file-hotspots"
		case "robot-related":
			detected = "related"
		case "robot-file-relations":
			detected = "file-relations"
		}
		if !hasEq && takesVal && i+1 < len(args) {
			i++
		}
	}
	if hasEmitScript && !hasTriage {
		return "emit-script"
	}
	return detected
}

func rewriteAgentIntentCommand(args []string) ([]string, bool) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return nil, false
	}

	command := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]
	if rewritten, ok := rewriteCanonicalRobotCommandIntent(command, rest); ok {
		return rewritten, true
	}
	switch command {
	case "triage", "recommend", "recommendations":
		return append([]string{"--robot-triage"}, rewriteAgentIntentFlagAliases(rest, "triage")...), true
	case "next", "pick":
		return append([]string{"--robot-next"}, rewriteAgentIntentFlagAliases(rest, "next")...), true
	case "plan":
		return append([]string{"--robot-plan"}, rewriteAgentIntentFlagAliases(rest, "plan")...), true
	case "insights", "insight", "analysis", "analyze":
		return append([]string{"--robot-insights"}, rewriteAgentIntentFlagAliases(rest, "insights")...), true
	case "priority", "priorities":
		return append([]string{"--robot-priority"}, rewriteAgentIntentFlagAliases(rest, "priority")...), true
	case "alerts":
		return append([]string{"--robot-alerts"}, rewriteAgentIntentFlagAliases(rest, "alerts")...), true
	case "suggest", "suggestions":
		return append([]string{"--robot-suggest"}, rewriteAgentIntentFlagAliases(rest, "suggest")...), true
	case "recipes":
		return append([]string{"--robot-recipes"}, rewriteAgentIntentFlagAliases(rest, "recipes")...), true
	case "metrics":
		return append([]string{"--robot-metrics"}, rewriteAgentIntentFlagAliases(rest, "metrics")...), true
	case "capabilities", "capability", "manifest":
		return append([]string{"--robot-capabilities"}, rewriteAgentIntentFlagAliases(rest, "capabilities")...), true
	case "docs", "doc":
		return rewriteRobotDocsIntent(rest), true
	case "schema", "schemas":
		return rewriteRobotSchemaIntent(rest), true
	case "search", "find":
		return rewriteRobotSearchIntent(rest), true
	case "graph":
		return rewriteRobotGraphIntent(rest), true
	case "diff", "changes":
		return rewriteRobotValueIntent(rest, "diff", "--robot-diff", "--diff-since", ""), true
	case "history":
		return rewriteRobotValueIntent(rest, "history", "--robot-history", "--bead-history", ""), true
	case "labels", "label-health":
		return append([]string{"--robot-label-health"}, rewriteAgentIntentFlagAliases(rest, "label-health")...), true
	case "label-flow":
		return append([]string{"--robot-label-flow"}, rewriteAgentIntentFlagAliases(rest, "label-flow")...), true
	case "label-attention":
		return append([]string{"--robot-label-attention"}, rewriteAgentIntentFlagAliases(rest, "label-attention")...), true
	case "hotspots", "file-hotspots":
		return append([]string{"--robot-file-hotspots"}, rewriteAgentIntentFlagAliases(rest, "file-hotspots")...), true
	case "orphans":
		return append([]string{"--robot-orphans"}, rewriteAgentIntentFlagAliases(rest, "orphans")...), true
	case "drift":
		return append([]string{"--check-drift", "--robot-drift"}, rewriteAgentIntentFlagAliases(rest, "drift")...), true
	case "version":
		return append([]string{"--version"}, rewriteAgentIntentFlagAliases(rest, "version")...), true
	case "file-beads":
		return rewriteRobotValueIntent(rest, "file-beads", "", "--robot-file-beads", ""), true
	case "commit":
		return rewriteRobotValueIntent(rest, "commit", "", "--robot-commit", ""), true
	case "file-relations":
		return rewriteRobotValueIntent(rest, "file-relations", "", "--robot-file-relations", ""), true
	case "impact":
		return rewriteRobotValueIntent(rest, "impact", "", "--robot-impact", ""), true
	case "related":
		return rewriteRobotValueIntent(rest, "related", "", "--robot-related", ""), true
	case "blockers", "blocker-chain":
		return rewriteRobotValueIntent(rest, "blocker-chain", "", "--robot-blocker-chain", ""), true
	case "whatif", "what-if":
		return rewriteRobotValueIntent(rest, "whatif", "", "--robot-whatif", ""), true
	case "cass", "sessions":
		return rewriteRobotValueIntent(rest, "cass", "", "--robot-cass", ""), true
	case "impact-network":
		return rewriteRobotValueIntent(rest, "impact-network", "", "--robot-impact-network", "all"), true
	case "causality":
		return rewriteRobotValueIntent(rest, "causality", "", "--robot-causality", ""), true
	case "sprints", "sprint-list":
		return append([]string{"--robot-sprint-list"}, rewriteAgentIntentFlagAliases(rest, "sprint-list")...), true
	case "sprint", "sprint-show":
		return rewriteRobotValueIntent(rest, "sprint-show", "", "--robot-sprint-show", ""), true
	case "forecast":
		return rewriteRobotValueIntent(rest, "forecast", "", "--robot-forecast", "all"), true
	case "capacity":
		return append([]string{"--robot-capacity"}, rewriteAgentIntentFlagAliases(rest, "capacity")...), true
	case "burndown":
		return rewriteRobotValueIntent(rest, "burndown", "", "--robot-burndown", "current"), true
	case "upgrade", "self-update", "selfupdate":
		return rewriteUpgradeIntent(rest), true
	default:
		return nil, false
	}
}

// rewriteUpgradeIntent maps the ergonomic `bv upgrade` subcommand (mirroring
// `br upgrade` and `cass upgrade`) onto bv's existing self-update flags. The
// pure translation keeps the network-facing update machinery in pkg/updater
// while giving agents and humans a discoverable, sibling-consistent verb.
//
//	bv upgrade                -> --update
//	bv upgrade --yes/-y       -> --update --yes
//	bv upgrade --check        -> --check-update   (is a newer version available?)
//	bv upgrade --dry-run      -> --update-dry-run (what would be downloaded/verified)
//	bv upgrade --rollback     -> --rollback       (restore the previous binary)
//
// Bare-word aliases (check/dry-run/rollback/yes/force) are accepted too so the
// command reads naturally either way. Unrecognized tokens are passed through so
// cobra reports genuine typos instead of silently ignoring them.
func rewriteUpgradeIntent(rest []string) []string {
	var modes []string
	seenMode := make(map[string]bool)
	addMode := func(flagName string) {
		if !seenMode[flagName] {
			seenMode[flagName] = true
			modes = append(modes, flagName)
		}
	}
	yes := false
	passthrough := make([]string, 0, len(rest))
	for _, arg := range rest {
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "check", "--check", "check-update", "--check-update":
			addMode("--check-update")
		case "dry-run", "--dry-run", "dryrun", "--dryrun":
			addMode("--update-dry-run")
		case "rollback", "--rollback":
			addMode("--rollback")
		case "yes", "--yes", "-y", "force", "--force":
			yes = true
		default:
			passthrough = append(passthrough, arg)
		}
	}

	var out []string
	if len(modes) > 0 {
		// Emit every requested mode flag so conflicting combinations like
		// `bv upgrade --check --rollback` fail fast via primary exclusivity.
		out = append(out, modes...)
	} else {
		out = []string{"--update"}
		if yes {
			out = append(out, "--yes")
		}
	}
	return append(out, passthrough...)
}

func rewriteCanonicalRobotCommandIntent(command string, rest []string) ([]string, bool) {
	switch command {
	case "robot-help":
		if containsAgentStructuredOutputAlias(rest) {
			return rewriteRobotDocsIntent(append([]string{"guide"}, rest...)), true
		}
		return append([]string{"--robot-help"}, rewriteAgentIntentFlagAliases(rest, "help")...), true
	case "robot-triage", "robot-triage-by-track", "robot-triage-by-label", "robot-next", "robot-plan", "robot-insights", "robot-priority", "robot-alerts", "robot-suggest", "robot-recipes", "robot-metrics", "robot-label-health", "robot-label-flow", "robot-label-attention", "robot-file-hotspots", "robot-sprint-list", "robot-capacity", "robot-capabilities", "robot-orphans", "robot-correlation-stats":
		context := strings.TrimPrefix(command, "robot-")
		return append([]string{"--" + command}, rewriteAgentIntentFlagAliases(rest, context)...), true
	case "robot-docs":
		return rewriteRobotDocsIntent(rest), true
	case "robot-schema":
		return rewriteRobotSchemaIntent(rest), true
	case "robot-search":
		return rewriteRobotSearchIntent(rest), true
	case "robot-graph":
		return rewriteRobotGraphIntent(rest), true
	case "robot-diff":
		return rewriteRobotValueIntent(rest, "diff", "--robot-diff", "--diff-since", ""), true
	case "robot-history":
		return rewriteRobotValueIntent(rest, "history", "--robot-history", "--bead-history", ""), true
	case "bead-history":
		return rewriteRobotValueIntent(rest, "history", "", "--bead-history", ""), true
	case "robot-explain-correlation":
		return rewriteRobotValueIntent(rest, "correlation", "", "--robot-explain-correlation", ""), true
	case "robot-confirm-correlation":
		return rewriteRobotValueIntent(rest, "correlation", "", "--robot-confirm-correlation", ""), true
	case "robot-reject-correlation":
		return rewriteRobotValueIntent(rest, "correlation", "", "--robot-reject-correlation", ""), true
	case "robot-ignore-correlation":
		return rewriteRobotValueIntent(rest, "correlation", "", "--robot-ignore-correlation", ""), true
	case "robot-file-beads":
		return rewriteRobotValueIntent(rest, "file-beads", "", "--robot-file-beads", ""), true
	case "robot-commit":
		return rewriteRobotValueIntent(rest, "commit", "", "--robot-commit", ""), true
	case "robot-file-relations":
		return rewriteRobotValueIntent(rest, "file-relations", "", "--robot-file-relations", ""), true
	case "robot-impact":
		return rewriteRobotValueIntent(rest, "impact", "", "--robot-impact", ""), true
	case "robot-related":
		return rewriteRobotValueIntent(rest, "related", "", "--robot-related", ""), true
	case "robot-blocker-chain":
		return rewriteRobotValueIntent(rest, "blocker-chain", "", "--robot-blocker-chain", ""), true
	case "robot-whatif":
		return rewriteRobotValueIntent(rest, "whatif", "", "--robot-whatif", ""), true
	case "robot-check-dep", "check-dep":
		return rewriteRobotValueIntent(rest, "check-dep", "", "--robot-check-dep", ""), true
	case "robot-cass":
		return rewriteRobotValueIntent(rest, "cass", "", "--robot-cass", ""), true
	case "robot-impact-network":
		return rewriteRobotValueIntent(rest, "impact-network", "", "--robot-impact-network", "all"), true
	case "robot-causality":
		return rewriteRobotValueIntent(rest, "causality", "", "--robot-causality", ""), true
	case "robot-sprint-show":
		return rewriteRobotValueIntent(rest, "sprint-show", "", "--robot-sprint-show", ""), true
	case "robot-forecast":
		return rewriteRobotValueIntent(rest, "forecast", "", "--robot-forecast", "all"), true
	case "robot-burndown":
		return rewriteRobotValueIntent(rest, "burndown", "", "--robot-burndown", "current"), true
	case "robot-drift":
		return append([]string{"--check-drift", "--robot-drift"}, rewriteAgentIntentFlagAliases(rest, "drift")...), true
	default:
		return nil, false
	}
}

func rewriteRobotDocsIntent(rest []string) []string {
	prefix, rest := consumeLeadingAgentIntentFlagAliases(rest, "docs")
	out := []string{"--robot-docs"}
	topic := "guide"
	if len(rest) > 0 && isPositionalValue(rest[0]) {
		topic = rest[0]
		rest = rest[1:]
	}
	out = append(out, topic)
	out = append(out, prefix...)
	return append(out, rewriteAgentIntentFlagAliases(rest, "docs")...)
}

func rewriteRobotSchemaIntent(rest []string) []string {
	prefix, rest := consumeLeadingAgentIntentFlagAliases(rest, "schema")
	out := []string{"--robot-schema"}
	if len(rest) > 0 && isPositionalValue(rest[0]) {
		out = append(out, "--schema-command", normalizeRobotCommandName(rest[0]))
		rest = rest[1:]
	}
	out = append(out, prefix...)
	return append(out, rewriteAgentIntentFlagAliases(rest, "schema")...)
}

func rewriteRobotSearchIntent(rest []string) []string {
	prefix := make([]string, 0, len(rest))
	queryParts := make([]string, 0, len(rest))
	for len(rest) > 0 {
		if isPositionalValue(rest[0]) {
			queryParts = append(queryParts, rest[0])
			rest = rest[1:]
			continue
		}
		aliases, remaining := consumeLeadingAgentIntentFlagAliases(rest, "search")
		if len(remaining) == len(rest) {
			break
		}
		prefix = append(prefix, aliases...)
		rest = remaining
	}

	out := []string{"--robot-search"}
	if len(queryParts) > 0 {
		out = append([]string{"--search", strings.Join(queryParts, " ")}, out...)
	}
	out = append(out, prefix...)
	return append(out, rewriteAgentIntentFlagAliases(rest, "search")...)
}

func rewriteRobotGraphIntent(rest []string) []string {
	prefix, rest := consumeLeadingAgentIntentFlagAliases(rest, "graph")
	out := []string{"--robot-graph"}
	if len(rest) > 0 && isGraphFormat(rest[0]) {
		out = append(out, "--graph-format", strings.ToLower(rest[0]))
		rest = rest[1:]
	}
	out = append(out, prefix...)
	return append(out, rewriteAgentIntentFlagAliases(rest, "graph")...)
}

func rewriteRobotValueIntent(rest []string, context, boolFlag, valueFlag, defaultValue string) []string {
	prefix, rest := consumeLeadingAgentIntentFlagAliases(rest, context)
	out := make([]string, 0, len(rest)+3)
	if boolFlag != "" {
		out = append(out, boolFlag)
	}
	// Scan past intervening general flags (including value-taking flags such as
	// `--label backend` or `--format json`) to locate the first positional target.
	targetIdx := -1
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") {
			targetIdx = i
			break
		}
		if arg == "--output" || arg == "-o" || arg == "--limit" {
			i++
			continue
		}
		if name, _, hasEq, _, ok := parseCLIFlagToken(arg); ok && !hasEq && flagTakesSeparateValue(name) {
			i++
		}
	}
	if targetIdx >= 0 {
		target := rest[targetIdx]
		remaining := make([]string, 0, len(rest)-1)
		remaining = append(remaining, rest[:targetIdx]...)
		remaining = append(remaining, rest[targetIdx+1:]...)
		out = append(out, valueFlag, target)
		rest = remaining
	} else if defaultValue != "" {
		out = append(out, valueFlag, defaultValue)
	} else if valueFlag != "" && boolFlag == "" {
		out = append(out, prefix...)
		out = append(out, rewriteAgentIntentFlagAliases(rest, context)...)
		return append(out, valueFlag)
	}
	out = append(out, prefix...)
	return append(out, rewriteAgentIntentFlagAliases(rest, context)...)
}

func consumeLeadingAgentIntentFlagAliases(args []string, context string) ([]string, []string) {
	rewritten := make([]string, 0, len(args))
	rest := args
	for len(rest) > 0 {
		arg := rest[0]
		if tokens, ok := rewriteStructuredOutputBoolAliasTokens(arg); ok {
			rewritten = append(rewritten, tokens...)
			rest = rest[1:]
			continue
		}
		switch arg {
		case "--output", "-o":
			if len(rest) >= 2 && isRobotOutputFormat(rest[1]) {
				rewritten = append(rewritten, "--format", strings.ToLower(rest[1]))
				rest = rest[2:]
				continue
			}
			return rewritten, rest
		case "--limit":
			if len(rest) >= 2 {
				rewritten = append(rewritten, limitFlagForAgentContext(context), rest[1])
				rest = rest[2:]
				continue
			}
			return rewritten, rest
		default:
			if alias, ok := rewriteLeadingAgentIntentEqualsAlias(arg, context); ok {
				rewritten = append(rewritten, alias)
				rest = rest[1:]
				continue
			}
			return rewritten, rest
		}
	}
	return rewritten, rest
}

func rewriteAgentIntentFlagAliases(args []string, context string) []string {
	rewritten := make([]string, 0, len(args)+2)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rewritten = append(rewritten, args[i:]...)
			break
		}
		if tokens, ok := rewriteStructuredOutputBoolAliasTokens(arg); ok {
			rewritten = append(rewritten, tokens...)
			continue
		}
		switch arg {
		case "--output", "-o":
			if i+1 < len(args) && isRobotOutputFormat(args[i+1]) {
				rewritten = append(rewritten, "--format", strings.ToLower(args[i+1]))
				i++
			} else {
				rewritten = append(rewritten, arg)
				if i+1 < len(args) {
					i++
					rewritten = append(rewritten, args[i])
				}
			}
		case "--name":
			rewritten = append(rewritten, "--label")
			if i+1 < len(args) {
				i++
				rewritten = append(rewritten, args[i])
			}
		case "--limit":
			rewritten = append(rewritten, limitFlagForAgentContext(context))
			if i+1 < len(args) {
				i++
				rewritten = append(rewritten, args[i])
			}
		default:
			if name, _, hasEq, _, ok := parseCLIFlagToken(arg); ok && !hasEq && flagTakesSeparateValue(name) {
				rewritten = append(rewritten, arg)
				if i+1 < len(args) {
					i++
					rewritten = append(rewritten, args[i])
				}
				continue
			}
			rewritten = append(rewritten, rewriteAgentIntentEqualsArg(arg, context))
		}
	}
	return rewritten
}

func rewriteAgentIntentEqualsArg(arg, context string) string {
	if alias, ok := rewriteAgentIntentEqualsAlias(arg, context); ok {
		return alias
	}
	return arg
}

func rewriteAgentIntentEqualsAlias(arg, context string) (string, bool) {
	if alias, ok := rewriteLeadingAgentIntentEqualsAlias(arg, context); ok {
		return alias, true
	}
	switch {
	case strings.HasPrefix(arg, "--name="):
		return "--label=" + strings.TrimPrefix(arg, "--name="), true
	}
	return "", false
}

func rewriteLeadingAgentIntentEqualsAlias(arg, context string) (string, bool) {
	switch {
	case strings.HasPrefix(arg, "--output="):
		value := strings.TrimPrefix(arg, "--output=")
		if isRobotOutputFormat(value) {
			return "--format=" + strings.ToLower(value), true
		}
	case strings.HasPrefix(arg, "-o="):
		value := strings.TrimPrefix(arg, "-o=")
		if isRobotOutputFormat(value) {
			return "--format=" + strings.ToLower(value), true
		}
	case strings.HasPrefix(arg, "--limit="):
		return limitFlagForAgentContext(context) + "=" + strings.TrimPrefix(arg, "--limit="), true
	}
	return "", false
}

func limitFlagForAgentContext(context string) string {
	switch context {
	case "search":
		return "--search-limit"
	case "label-attention":
		return "--attention-limit"
	case "file-beads":
		return "--file-beads-limit"
	case "file-hotspots":
		return "--hotspots-limit"
	case "history", "causality":
		return "--history-limit"
	case "related":
		return "--related-max-results"
	case "file-relations":
		return "--relations-limit"
	case "emit-script":
		return "--script-limit"
	default:
		return "--robot-max-results"
	}
}

func normalizeRobotCommandName(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || value == "bead-history" || strings.HasPrefix(value, "robot-") {
		return value
	}
	return "robot-" + value
}

var knownValueTakingCLIFlags = map[string]bool{
	"cpu-profile":               true,
	"db":                        true,
	"export-md":                 true,
	"export":                    true,
	"export-format":             true,
	"export-group-by":           true,
	"export-template":           true,
	"robot-docs":                true,
	"format":                    true,
	"f":                         true,
	"output":                    true,
	"o":                         true,
	"robot-not-ready-labels":    true,
	"attention-limit":           true,
	"schema-command":            true,
	"suggest-type":              true,
	"suggest-confidence":        true,
	"suggest-bead":              true,
	"graph-format":              true,
	"graph-root":                true,
	"graph-depth":               true,
	"export-graph":              true,
	"graph-preset":              true,
	"graph-title":               true,
	"robot-min-confidence":      true,
	"robot-max-results":         true,
	"robot-by-label":            true,
	"robot-by-assignee":         true,
	"label":                     true,
	"l":                         true,
	"name":                      true,
	"limit":                     true,
	"severity":                  true,
	"alert-type":                true,
	"alert-label":               true,
	"recipe":                    true,
	"r":                         true,
	"search":                    true,
	"search-limit":              true,
	"search-min-score":          true,
	"search-mode":               true,
	"search-preset":             true,
	"search-weights":            true,
	"diff-since":                true,
	"as-of":                     true,
	"trust-hooks":               true,
	"hook-env":                  true,
	"workspace":                 true,
	"repo":                      true,
	"save-baseline":             true,
	"bead-history":              true,
	"history-since":             true,
	"history-limit":             true,
	"robot-history-timeout-ms":  true,
	"min-confidence":            true,
	"id-pattern":                true,
	"robot-explain-correlation": true,
	"robot-confirm-correlation": true,
	"robot-reject-correlation":  true,
	"robot-ignore-correlation":  true,
	"correlation-by":            true,
	"correlation-reason":        true,
	"orphans-min-score":         true,
	"robot-file-beads":          true,
	"robot-commit":              true,
	"file-beads-limit":          true,
	"hotspots-limit":            true,
	"robot-impact":              true,
	"robot-file-relations":      true,
	"relations-threshold":       true,
	"relations-limit":           true,
	"robot-related":             true,
	"related-min-relevance":     true,
	"related-max-results":       true,
	"robot-blocker-chain":       true,
	"robot-whatif":              true,
	"robot-check-dep":           true,
	"robot-cass":                true,
	"robot-impact-network":      true,
	"network-depth":             true,
	"robot-causality":           true,
	"robot-sprint-show":         true,
	"robot-forecast":            true,
	"forecast-label":            true,
	"forecast-sprint":           true,
	"forecast-agents":           true,
	"agents":                    true,
	"capacity-label":            true,
	"robot-burndown":            true,
	"script-limit":              true,
	"script-format":             true,
	"feedback-accept":           true,
	"feedback-ignore":           true,
	"priority-brief":            true,
	"agent-brief":               true,
	"export-pages":              true,
	"pages-title":               true,
	"pages-subtitle":            true,
	"preview-pages":             true,
	"debug-render":              true,
	"debug-width":               true,
	"debug-height":              true,
	"theme":                     true,
}

func parseCLIFlagToken(arg string) (name string, eqVal string, hasEq bool, isDoubleDash bool, ok bool) {
	if len(arg) < 2 || arg == "--" || !strings.HasPrefix(arg, "-") {
		return "", "", false, false, false
	}
	raw := arg[1:]
	if strings.HasPrefix(arg, "--") {
		isDoubleDash = true
		raw = arg[2:]
	}
	if eq := strings.IndexByte(raw, '='); eq >= 0 {
		name = raw[:eq]
		eqVal = raw[eq+1:]
		hasEq = true
	} else {
		name = raw
	}
	if name == "" {
		return "", "", false, false, false
	}
	return name, eqVal, hasEq, isDoubleDash, true
}

func isNegatedBoolFlagValue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "false", "0", "no", "off":
		return true
	default:
		return false
	}
}

func flagTakesSeparateValue(name string) bool {
	if knownValueTakingCLIFlags[strings.ToLower(name)] {
		return true
	}
	if flag.CommandLine != nil {
		if f := flag.CommandLine.Lookup(name); f != nil {
			return f.NoOptDefVal == ""
		}
		if len(name) == 1 {
			if f := flag.CommandLine.ShorthandLookup(name); f != nil {
				return f.NoOptDefVal == ""
			}
		}
	}
	return false
}

func isPositiveBoolFlagValue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes", "on":
		return true
	default:
		return false
	}
}

func rewriteStructuredOutputBoolAliasTokens(arg string) ([]string, bool) {
	name, eqVal, hasEq, _, parsed := parseCLIFlagToken(arg)
	if !parsed {
		return nil, false
	}
	lowerName := strings.ToLower(name)
	if lowerName != "json" && lowerName != "toon" {
		return nil, false
	}
	if !hasEq {
		return []string{"--format", lowerName}, true
	}
	if isPositiveBoolFlagValue(eqVal) {
		return []string{"--format=" + lowerName}, true
	}
	if isNegatedBoolFlagValue(eqVal) {
		// Both --json=<neg> and --toon=<neg> preserve non-interactive JSON output
		// (avoiding the TUI and overriding BV_OUTPUT_FORMAT=toon back to json).
		return []string{"--format=json"}, true
	}
	return nil, false
}

func containsAgentStructuredOutputAlias(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if _, ok := rewriteStructuredOutputBoolAliasTokens(arg); ok {
			return true
		}
		if strings.EqualFold(arg, "--output=json") || strings.EqualFold(arg, "-o=json") || strings.EqualFold(arg, "--output=toon") || strings.EqualFold(arg, "-o=toon") {
			return true
		}
		if (arg == "--output" || arg == "-o") && i+1 < len(args) {
			if isRobotOutputFormat(args[i+1]) {
				return true
			}
			i++
			continue
		}
		if name, _, hasEq, _, ok := parseCLIFlagToken(arg); ok && !hasEq && flagTakesSeparateValue(name) && i+1 < len(args) {
			i++
		}
	}
	return false
}

func hasPrimaryRobotArg(args []string) bool {
	primaryFlags := primaryRobotFlagNames()
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		name, eqVal, hasEq, isDoubleDash, ok := parseCLIFlagToken(arg)
		if !ok {
			continue
		}
		takesVal := flagTakesSeparateValue(name)
		if _, isPrimary := primaryFlags[name]; isPrimary && (isDoubleDash || len(name) > 1) {
			if !takesVal && hasEq && isNegatedBoolFlagValue(eqVal) {
				continue
			}
			return true
		}
		if !hasEq && takesVal && i+1 < len(args) {
			i++
		}
	}
	return false
}

func hasNonRobotPrimaryArg(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		name, eqVal, hasEq, isDoubleDash, ok := parseCLIFlagToken(arg)
		if !ok {
			continue
		}
		if !isDoubleDash && name == "h" {
			if !hasEq || !isNegatedBoolFlagValue(eqVal) {
				return true
			}
			continue
		}
		takesVal := flagTakesSeparateValue(name)
		if isDoubleDash || len(name) > 1 {
			switch name {
			case "version", "help", "generate-docs", "check-update", "update", "update-dry-run", "rollback",
				"pages", "export-pages", "preview-pages", "export", "export-md", "export-graph", "hooks-info",
				"priority-brief", "agent-brief", "emit-script", "debug-render", "profile-startup",
				"init-drift", "save-baseline", "baseline-info", "check-drift",
				"agents-add", "agents-update", "agents-remove", "agents-check", "agents-reset", "agents-dry-run", "agents-force",
				"feedback-accept", "feedback-ignore", "feedback-reset", "feedback-show":
				if !takesVal && hasEq && isNegatedBoolFlagValue(eqVal) {
					continue
				}
				return true
			}
		}
		if !hasEq && takesVal && i+1 < len(args) {
			i++
		}
	}
	return false
}

func readUpdateConfirmation(input io.Reader) (bool, error) {
	response, err := bufio.NewReader(input).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read update confirmation: %w", err)
	}

	response = strings.ToLower(strings.TrimSpace(response))
	if response == "" {
		if errors.Is(err, io.EOF) {
			return false, fmt.Errorf("no update confirmation received")
		}
		return true, nil
	}
	return response == "y" || response == "yes", nil
}

func agentIntentCommandNames() []string {
	names := []string{
		"triage",
		"recommend",
		"recommendations",
		"next",
		"pick",
		"plan",
		"insights",
		"insight",
		"analysis",
		"analyze",
		"priority",
		"priorities",
		"alerts",
		"suggest",
		"suggestions",
		"recipes",
		"metrics",
		"capabilities",
		"capability",
		"manifest",
		"docs",
		"doc",
		"schema",
		"schemas",
		"search",
		"find",
		"graph",
		"diff",
		"changes",
		"history",
		"labels",
		"label-health",
		"label-flow",
		"label-attention",
		"hotspots",
		"file-hotspots",
		"file-beads",
		"file-relations",
		"impact",
		"related",
		"blockers",
		"blocker-chain",
		"whatif",
		"what-if",
		"check-dep",
		"cass",
		"sessions",
		"impact-network",
		"causality",
		"sprints",
		"sprint-list",
		"sprint",
		"sprint-show",
		"forecast",
		"capacity",
		"burndown",
		"commit",
		"drift",
		"orphans",
		"version",
		"upgrade",
		"self-update",
		"selfupdate",
	}
	for name := range primaryRobotFlagNames() {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func primaryRobotFlagNames() map[string]bool {
	names := configuredPrimaryRobotFlagNames()
	m := make(map[string]bool, len(names))
	for _, name := range names {
		m[name] = true
	}
	return m
}

func isPositionalValue(arg string) bool {
	return arg != "" && !strings.HasPrefix(arg, "-")
}

func isRobotOutputFormat(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "json", "toon":
		return true
	default:
		return false
	}
}

func isGraphFormat(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "json", "dot", "mermaid":
		return true
	default:
		return false
	}
}

func robotNow() time.Time {
	if value := strings.TrimSpace(env.SourceDateEpoch.Get()); value != "" {
		if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
			return time.Unix(seconds, 0).UTC()
		}
	}
	return time.Now().UTC()
}

func sourceDateEpochActive() bool {
	value := strings.TrimSpace(env.SourceDateEpoch.Get())
	if value == "" {
		return false
	}
	_, err := strconv.ParseInt(value, 10, 64)
	return err == nil
}

func stabilizeRobotTriageForPinnedClock(triage *analysis.TriageResult) {
	if sourceDateEpochActive() {
		triage.Meta.ComputeTimeMs = 0
		triage.Status = stabilizeRobotMetricStatusForPinnedClock(triage.Status)
	}
}

func stabilizeRobotMetricStatusForPinnedClock(status analysis.MetricStatus) analysis.MetricStatus {
	if !sourceDateEpochActive() {
		return status
	}
	status.PageRank.Elapsed = 0
	status.Betweenness.Elapsed = 0
	status.Eigenvector.Elapsed = 0
	status.HITS.Elapsed = 0
	status.Critical.Elapsed = 0
	status.Cycles.Elapsed = 0
	status.KCore.Elapsed = 0
	status.Articulation.Elapsed = 0
	status.Slack.Elapsed = 0
	return status
}

func enrichCommandParseError(err error, args []string) error {
	if err == nil {
		return nil
	}

	name, ok := unknownCommandName(err.Error())
	if !ok {
		return err
	}

	lookupName, tail := splitUnknownCommandIntent(name, args)
	suggestion := suggestClosest(lookupName, agentIntentCommandNames())
	if suggestion == "" {
		return err
	}

	suggestedCommand := joinCommandWords(append([]string{"bv", suggestion}, tail...))
	if strings.HasPrefix(suggestion, "robot-") {
		canonicalTail := rewriteAgentIntentFlagAliases(tail, strings.TrimPrefix(suggestion, "robot-"))
		canonicalCommand := joinCommandWords(append([]string{"bv", "--" + suggestion}, canonicalTail...))
		return fmt.Errorf("%w\nDid you mean `%s`?\nCanonical flag form: `%s`.\nRun `bv robot-capabilities --json` for the machine-readable command inventory.", err, suggestedCommand, canonicalCommand)
	}
	return fmt.Errorf("%w\nDid you mean `%s`?\nRun `bv robot-capabilities --json` for the machine-readable command inventory.", err, suggestedCommand)
}

func splitUnknownCommandIntent(name string, args []string) (string, []string) {
	fields := strings.Fields(name)
	if len(fields) == 0 {
		return name, nil
	}

	lookupName := fields[0]
	tail := append([]string{}, fields[1:]...)
	if len(args) > 0 {
		if args[0] == name || args[0] == lookupName {
			tail = append(tail, args[1:]...)
		}
	}
	return lookupName, tail
}

func joinCommandWords(words []string) string {
	quoted := make([]string, 0, len(words))
	for _, word := range words {
		quoted = append(quoted, shellQuoteWord(word))
	}
	return strings.Join(quoted, " ")
}

func shellQuoteWord(word string) string {
	if word == "" {
		return "''"
	}
	if strings.IndexFunc(word, func(r rune) bool {
		return !(r == '-' || r == '_' || r == '=' || r == '/' || r == '.' || r == ':' || r == ',' || (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'))
	}) < 0 {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", "'\\''") + "'"
}

func enrichFlagParseError(err error, flags *flag.FlagSet, args []string) error {
	if err != nil {
		if name, ok := missingFlagArgumentName(err.Error()); ok {
			return fmt.Errorf("%w\nUse --%s VALUE. Run `bv --help` for all flags or `bv --robot-help` for agent-focused docs.", err, name)
		}

		name, ok := unknownLongFlagName(err.Error())
		if !ok {
			return err
		}

		var candidates []string
		flags.VisitAll(func(f *flag.Flag) {
			if !f.Hidden {
				candidates = append(candidates, f.Name)
			}
		})
		if suggestion := suggestClosest(name, candidates); suggestion != "" {
			correctedCommand := correctedUnknownFlagCommand(args, name, suggestion)
			if correctedCommand == "" {
				return fmt.Errorf("%w\nDid you mean --%s?\nRun `bv --help` for all flags or `bv --robot-help` for agent-focused docs.", err, suggestion)
			}
			return fmt.Errorf("%w\nDid you mean `%s`?\nRun `bv --help` for all flags or `bv --robot-help` for agent-focused docs.", err, correctedCommand)
		}

		return err
	}

	return nil
}

func correctedUnknownFlagCommand(args []string, unknown, suggestion string) string {
	if suggestion == "" {
		return ""
	}

	target := "--" + unknown
	replacement := "--" + suggestion
	correctedArgs := make([]string, 0, len(args)+1)
	replaced := false
	for _, arg := range args {
		switch {
		case arg == target:
			correctedArgs = append(correctedArgs, replacement)
			replaced = true
		case strings.HasPrefix(arg, target+"="):
			correctedArgs = append(correctedArgs, replacement+strings.TrimPrefix(arg, target))
			replaced = true
		default:
			correctedArgs = append(correctedArgs, arg)
		}
	}
	if !replaced {
		correctedArgs = append(correctedArgs, replacement)
	}
	return joinCommandWords(append([]string{"bv"}, correctedArgs...))
}

func unknownCommandName(message string) (string, bool) {
	const prefix = "unknown command \""
	idx := strings.Index(message, prefix)
	if idx < 0 {
		return "", false
	}

	rest := message[idx+len(prefix):]
	end := strings.IndexRune(rest, '"')
	if end <= 0 {
		return "", false
	}
	return strings.TrimSpace(rest[:end]), true
}

func missingFlagArgumentName(message string) (string, bool) {
	const prefix = "flag needs an argument: --"
	idx := strings.Index(message, prefix)
	if idx < 0 {
		return "", false
	}

	name := strings.TrimSpace(message[idx+len(prefix):])
	if name == "" {
		return "", false
	}
	return name, true
}

func unknownLongFlagName(message string) (string, bool) {
	const prefix = "unknown flag: --"
	idx := strings.Index(message, prefix)
	if idx < 0 {
		return "", false
	}

	rest := message[idx+len(prefix):]
	end := len(rest)
	for i, r := range rest {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			end = i
			break
		}
	}
	name := strings.TrimSpace(rest[:end])
	if name == "" {
		return "", false
	}
	return name, true
}

func printRootHelp(cmd *cobra.Command) {
	out := cmd.OutOrStdout()
	allFlags := cmd.Flags()
	seen := make(map[string]bool)

	fmt.Fprintln(out, "Usage: bv [flags]")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "A TUI viewer for beads issue tracker.")
	fmt.Fprintln(out)

	for _, section := range docgen.DefaultFlagSections() {
		names := collectFlagNames(allFlags, seen, section.Match)
		printFlagSection(out, allFlags, section.Title, names)
		markFlagNamesSeen(seen, names)
	}

	otherNames := collectFlagNames(allFlags, seen, func(string) bool { return true })
	printFlagSection(out, allFlags, "Other Flags", otherNames)

	fmt.Fprintln(out, "Run `bv --robot-help` for detailed AI/robot command documentation.")
}

func collectFlagNames(flags *flag.FlagSet, seen map[string]bool, match func(string) bool) []string {
	var names []string
	flags.VisitAll(func(f *flag.Flag) {
		if f.Hidden || seen[f.Name] || !match(f.Name) {
			return
		}
		names = append(names, f.Name)
	})
	return names
}

func markFlagNamesSeen(seen map[string]bool, names []string) {
	for _, name := range names {
		seen[name] = true
	}
}

func printFlagSection(out io.Writer, allFlags *flag.FlagSet, title string, names []string) {
	if len(names) == 0 {
		return
	}

	sectionFlags := flag.NewFlagSet(title, flag.ContinueOnError)
	sectionFlags.SortFlags = false
	sectionFlags.SetOutput(io.Discard)

	for _, name := range names {
		if f := allFlags.Lookup(name); f != nil {
			sectionFlags.AddFlag(f)
		}
	}

	fmt.Fprintf(out, "%s:\n", title)
	fmt.Fprint(out, sectionFlags.FlagUsagesWrapped(100))
	fmt.Fprintln(out)
}

// issuesFingerprint returns an order-independent fingerprint of the issue set
// that changes whenever anything the exported site renders changes. It folds in
// the canonical per-issue content + dependency hashes — the same signal the
// analysis cache uses for change detection — so it catches title/body/label/
// priority/dependency edits, not just an updated_at bump. The --watch-export
// loop uses it to skip a full re-export when a file change didn't actually
// change any issue content (#159). Transient origin values are included because
// tracker metadata can change exported copy actions without changing issue rows.
func issuesFingerprint(issues []model.Issue) string {
	keys := make([]string, len(issues))
	for i, iss := range issues {
		fp := analysis.ComputeIssueFingerprint(iss)
		// IssueOrigin contains only strings and a boolean, so it always has a
		// deterministic JSON encoding. It remains excluded from issue/source
		// serialization and cannot confer live authority when reimported.
		origin, _ := json.Marshal(iss.Origin)
		keys[i] = fp.ID + "\x1f" + fp.ContentHash + "\x1f" + fp.DependencyHash + "\x1f" + string(origin)
	}
	sort.Strings(keys)
	h := fnv.New64a()
	for _, k := range keys {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
	}
	return strconv.FormatUint(h.Sum64(), 16)
}

func main() {
	flag.CommandLine.SortFlags = false

	cpuProfile := flag.String("cpu-profile", "", "Write CPU profile to file")
	generateDocs := flag.Bool("generate-docs", false, "Generate documentation markdown and JSON artifacts")
	dbPath := flag.String("db", "", "Path to beads database file or .beads directory (overrides BEADS_DB and BEADS_DIR env vars)")
	versionFlag := flag.Bool("version", false, "Show version")
	// Update flags (bv-182)
	updateFlag := flag.Bool("update", false, "Update bv to the latest version")
	checkUpdateFlag := flag.Bool("check-update", false, "Check if a new version is available")
	rollbackFlag := flag.Bool("rollback", false, "Rollback to the previous version (from backup)")
	updateDryRunFlag := flag.Bool("update-dry-run", false, "Show what an update would do without installing (use via 'bv upgrade --dry-run')")
	yesFlag := flag.Bool("yes", false, "Skip confirmation prompts (use with --update)")
	exportFile := flag.String("export-md", "", "Export issues to a Markdown file (e.g., report.md)")
	exportReport := flag.String("export", "", "Export a report using recipe defaults or explicit export options")
	exportFormat := flag.String("export-format", "", "Report format: markdown, html, json, csv or mermaid")
	exportGroupBy := flag.String("export-group-by", "", "Group exported issues by: status, priority, type, assignee, label, repo, or none (overrides recipe view.group_by)")
	exportIncludeGraph := flag.Bool("export-include-graph", true, "Include dependency context in the report (explicit false overrides recipe)")
	exportIncludeActions := flag.Bool("export-include-actions", true, "Include recommended action plan in Markdown/HTML reports (explicit false overrides recipe)")
	exportTemplate := flag.String("export-template", "", "Explicitly authorize a Markdown template path; explicit empty disables a recipe template")
	robotHelp := flag.Bool("robot-help", false, "Show AI agent help")
	robotCapabilities := flag.Bool("robot-capabilities", false, "Output machine-readable command capabilities for AI agents")
	robotDocs := flag.String("robot-docs", "", "Machine-readable JSON docs for AI agents. Topics: guide, commands, examples, env, exit-codes, all")
	outputFormat := flag.StringP("format", "f", "", "Structured output format for --robot-* commands: json or toon (env: BV_OUTPUT_FORMAT, TOON_DEFAULT_FORMAT)")
	toonStats := flag.Bool("stats", false, "Show JSON vs TOON token estimates on stderr (env: TOON_STATS=1)")
	robotInsights := flag.Bool("robot-insights", false, "Output graph analysis and insights as JSON for AI agents")
	robotPlan := flag.Bool("robot-plan", false, "Output dependency-respecting execution plan as JSON for AI agents")
	robotPriority := flag.Bool("robot-priority", false, "Output priority recommendations as JSON for AI agents")
	robotTriage := flag.Bool("robot-triage", false, "Output unified triage as JSON (the mega-command for AI agents)")
	robotTriageByTrack := flag.Bool("robot-triage-by-track", false, "Group triage recommendations by execution track (bv-87)")
	robotTriageByLabel := flag.Bool("robot-triage-by-label", false, "Group triage recommendations by label (bv-87)")
	robotNext := flag.Bool("robot-next", false, "Output only the top pick recommendation as JSON (minimal triage)")
	robotTriageBrief := flag.Bool("brief", false, "Compact --robot-triage output: only decision-relevant fields (id, title, status, assignee, blockers, unblocks) (#183)")
	robotIncludeInactive := flag.Bool("robot-include-inactive", false, "Include parked, blocked, and container-epic diagnostics in triage, priority, insights, script, and export outputs; never enables claims")
	robotNotReadyLabels := flag.String("robot-not-ready-labels", "", "Comma-separated labels marking a bead not-ready: excluded from claimable --robot-next/--robot-triage top picks (env: BV_ROBOT_NOT_READY_LABELS; #173)")
	robotDiff := flag.Bool("robot-diff", false, "Output diff as JSON (use with --diff-since)")
	robotRecipes := flag.Bool("robot-recipes", false, "Output available recipes as JSON for AI agents")
	robotLabelHealth := flag.Bool("robot-label-health", false, "Output label health metrics as JSON for AI agents")
	robotLabelFlow := flag.Bool("robot-label-flow", false, "Output cross-label dependency flow as JSON for AI agents")
	robotLabelAttention := flag.Bool("robot-label-attention", false, "Output attention-ranked labels as JSON for AI agents")
	attentionLimit := flag.Int("attention-limit", 5, "Limit number of labels in --robot-label-attention output")
	robotAlerts := flag.Bool("robot-alerts", false, "Output alerts (drift + proactive) as JSON for AI agents")
	robotMetrics := flag.Bool("robot-metrics", false, "Output performance metrics (timing, cache, memory) as JSON")
	// JSON Schema for robot outputs (bd-2kxo)
	robotSchema := flag.Bool("robot-schema", false, "Output JSON Schema definitions for all robot commands")
	schemaCommand := flag.String("schema-command", "", "Output schema for specific command only (e.g., robot-triage)")
	// Smart suggestions (bv-180)
	robotSuggest := flag.Bool("robot-suggest", false, "Output smart suggestions (duplicates, dependencies, labels, cycles) as JSON")
	suggestType := flag.String("suggest-type", "", "Filter suggestions by type: duplicate, dependency, label, cycle")
	suggestConfidence := flag.Float64("suggest-confidence", 0.0, "Minimum confidence for suggestions (0.0-1.0)")
	suggestBead := flag.String("suggest-bead", "", "Filter suggestions for specific bead ID")
	// Graph export (bv-136)
	robotGraph := flag.Bool("robot-graph", false, "Output dependency graph as JSON/DOT/Mermaid for AI agents")
	graphFormat := flag.String("graph-format", "json", "Graph output format: json, dot, mermaid")
	graphRoot := flag.String("graph-root", "", "Scope to descendant subgraph from a specific root/epic issue ID (or neighborhood with --robot-graph/--graph-depth)")
	graphDepth := flag.Int("graph-depth", 0, "Max depth for subgraph (0 = unlimited)")
	// Graph snapshot export (bv-94)
	exportGraph := flag.String("export-graph", "", "Export graph: .html for interactive, .png/.svg for static (auto-names if empty)")
	graphPreset := flag.String("graph-preset", "compact", "Graph layout preset: compact (default) or roomy")
	graphTitle := flag.String("graph-title", "", "Title for graph export (default: project name)")
	// Robot output filters (bv-84)
	robotMinConf := flag.Float64("robot-min-confidence", 0.0, "Filter --robot-priority recommendations by minimum confidence (0.0-1.0)")
	robotMaxResults := flag.Int("robot-max-results", 0, "Limit robot output count (0 = use defaults)")
	robotByLabel := flag.String("robot-by-label", "", "Filter --robot-priority recommendations by label (case-insensitive match); use --label to scope other robot commands")
	robotByAssignee := flag.String("robot-by-assignee", "", "Filter --robot-priority recommendations by assignee (exact match)")
	// Label subgraph scoping (bv-122)
	labelScope := flag.StringP("label", "l", "", "Scope analysis to label's subgraph (applies to every --robot-* command that loads issues, e.g. --robot-insights, --robot-plan, --robot-priority, --robot-orphans)")
	alertSeverity := flag.String("severity", "", "Filter robot alerts by severity (info|warning|critical)")
	alertType := flag.String("alert-type", "", "Filter robot alerts by alert type (e.g., stale_issue)")
	alertLabel := flag.String("alert-label", "", "Filter robot alerts by label match")
	recipeName := flag.StringP("recipe", "r", "", "Apply a recipe by name (e.g., triage, actionable, high-impact) or by .yaml/.yml file path (e.g., .beads/recipes/sprint.yaml)")
	semanticQuery := flag.String("search", "", "Hashed keyword search query (builds/updates index on first run)")
	robotSearch := flag.Bool("robot-search", false, "Output keyword or hybrid search results as JSON for AI agents (use with --search)")
	searchLimit := flag.Int("search-limit", 10, "Max results for --search/--robot-search")
	searchMinScore := flag.String("search-min-score", "", "Minimum text similarity before hybrid ranking (-1..1); exact IDs also obey this threshold")
	searchMode := flag.String("search-mode", "", "Search ranking mode: text or hybrid (default: BV_SEARCH_MODE or text)")
	searchPreset := flag.String("search-preset", "", "Hybrid preset name (default: BV_SEARCH_PRESET or default)")
	searchWeights := flag.String("search-weights", "", "Hybrid weights JSON (overrides preset; keys: text,pagerank,status,impact,priority,recency)")
	diffSince := flag.String("diff-since", "", "Show changes since historical point (commit SHA, branch, tag, or date; composable with --export, --export-md, --export-graph, --export-pages, --pages, --priority-brief, --agent-brief)")
	asOf := flag.String("as-of", "", "View state at point in time (commit SHA, branch, tag, or date)")
	noCache := flag.Bool("no-cache", false, "Bypass disk cache for robot triage (also: BV_NO_CACHE=1)")
	forceFullAnalysis := flag.Bool("force-full-analysis", false, "Compute all metrics regardless of graph size (may be slow for large graphs)")
	profileStartup := flag.Bool("profile-startup", false, "Output detailed startup timing profile for diagnostics")
	profileJSON := flag.Bool("profile-json", false, "Output profile in JSON format (use with --profile-startup)")
	noHooks := flag.Bool("no-hooks", false, "Skip running hooks during export")
	hooksInfo := flag.Bool("hooks-info", false, "Inspect project hooks and their approval digest as JSON without executing them")
	trustHooks := flag.String("trust-hooks", "", "Approve the exact digest from --hooks-info for this export invocation")
	hookEnv := flag.StringArray("hook-env", nil, "Grant an approved hook an additional parent environment variable by exact name (repeatable; never NAME=value)")
	workspaceConfig := flag.String("workspace", "", "Load issues from workspace config file (.bv/workspace.yaml)")
	repoFilter := flag.String("repo", "", "Filter issues by repository prefix (e.g., 'api-' or 'api')")
	saveBaseline := flag.String("save-baseline", "", "Save current metrics as baseline with optional description")
	baselineInfo := flag.Bool("baseline-info", false, "Show information about the current baseline")
	checkDrift := flag.Bool("check-drift", false, "Check for drift from baseline (exit codes: 0=OK, 1=critical, 2=warning)")
	initDrift := flag.Bool("init-drift", false, "Create default .bv/drift.yaml configuration file (use --yes to overwrite)")
	robotDriftCheck := flag.Bool("robot-drift", false, "Output drift check as JSON (use with --check-drift)")
	robotHistory := flag.Bool("robot-history", false, "Output bead-to-commit correlations as JSON")
	beadHistory := flag.String("bead-history", "", "Show history for specific bead ID")
	historySince := flag.String("history-since", "", "Limit history to commits after this date/ref (e.g., '30 days ago', '2024-01-01')")
	historyLimit := flag.Int("history-limit", 500, "Max commits to analyze (0 = unlimited)")
	robotHistoryTimeoutMs := flag.Int("robot-history-timeout-ms", -1, "Budget in ms for the git-history prologue of robot triage (0 = unbounded; default 10000, env BV_ROBOT_HISTORY_TIMEOUT_MS)")
	minConfidence := flag.Float64("min-confidence", 0.0, "Filter correlations by minimum confidence (0.0-1.0)")
	idPatterns := flag.StringArray("id-pattern", nil, "Custom bead ID regex for commit-message matching, e.g. 'bh-[a-z0-9]{5}' (repeatable; capture group 1 is the ID, else the whole match) (#188)")
	// Correlation audit flags (bv-e1u6)
	robotExplainCorrelation := flag.String("robot-explain-correlation", "", "Explain why a commit is linked to a bead (format: SHA:beadID)")
	robotConfirmCorrelation := flag.String("robot-confirm-correlation", "", "Confirm a correlation is correct (format: SHA:beadID)")
	robotRejectCorrelation := flag.String("robot-reject-correlation", "", "Reject an incorrect correlation (format: SHA:beadID)")
	robotIgnoreCorrelation := flag.String("robot-ignore-correlation", "", "Mark a correlation as ignored without accuracy penalty (format: SHA:beadID)")
	correlationFeedbackBy := flag.String("correlation-by", "", "Agent/user identifier for correlation feedback")
	correlationFeedbackReason := flag.String("correlation-reason", "", "Reason for correlation feedback")
	robotCorrelationStats := flag.Bool("robot-correlation-stats", false, "Output correlation feedback statistics as JSON")
	// Orphan commit detection flags (bv-jdop)
	robotOrphans := flag.Bool("robot-orphans", false, "Output orphan commit candidates (commits that should be linked but aren't) as JSON")
	orphansMinScore := flag.Int("orphans-min-score", 30, "Minimum suspicion score for orphan candidates (0-100)")
	// File-bead index flags (bv-hmib)
	robotFileBeads := flag.String("robot-file-beads", "", "Output beads that touched a file path, directory prefix, or glob pattern as JSON")
	robotCommit := flag.String("robot-commit", "", "Output beads correlated with a git commit SHA or revision as JSON")
	fileBeadsLimit := flag.Int("file-beads-limit", 20, "Max closed beads to show (use with --robot-file-beads)")
	fileHotspots := flag.Bool("robot-file-hotspots", false, "Output files touched by most beads as JSON")
	hotspotsLimit := flag.Int("hotspots-limit", 10, "Max hotspots to show (use with --robot-file-hotspots)")
	// Impact analysis flag (bv-19pq)
	robotImpact := flag.String("robot-impact", "", "Analyze impact of modifying files (comma-separated paths)")
	// Co-change detection flag (bv-7a2f)
	robotFileRelations := flag.String("robot-file-relations", "", "Output files that frequently co-change with the given file path")
	relationsThreshold := flag.Float64("relations-threshold", 0.5, "Minimum correlation threshold (0.0-1.0) for related files")
	relationsLimit := flag.Int("relations-limit", 10, "Max related files to show")
	// Related work discovery flag (bv-jtdl)
	robotRelatedWork := flag.String("robot-related", "", "Output beads related to a specific bead ID as JSON")
	// Accepts EITHER int 0-100 (percent) OR float 0.0-1.0 (fraction). The
	// sibling --relations-threshold uses fraction; this dual form removes the
	// silent-failure trap when an agent or user reaches for the wrong unit.
	relatedMinRelevanceFlag, flagErr := newPercentOrFraction("related-min-relevance", 20)
	if flagErr != nil {
		fmt.Fprintf(os.Stderr, "internal flag setup error: %v\n", flagErr)
		os.Exit(1)
	}
	flag.Var(relatedMinRelevanceFlag, "related-min-relevance", "Minimum relevance score for related work (int 0-100 percent OR float 0.0-1.0 fraction)")
	relatedMaxResults := flag.Int("related-max-results", 10, "Max results per category for related work")
	relatedIncludeClosed := flag.Bool("related-include-closed", false, "Include closed beads in related work results")
	// Blocker chain analysis flag (bv-nlo0)
	robotBlockerChain := flag.String("robot-blocker-chain", "", "Output full blocker chain analysis for issue ID as JSON")
	// What-if impact simulation flag (bv-apal.36)
	robotWhatIf := flag.String("robot-whatif", "", "Simulate completing one or more comma-separated issue IDs and output downstream unblock impact (and joint synergy for batches) as JSON")
	// Pre-flight dependency cycle & readiness impact validator (W29-5)
	robotCheckDep := flag.String("robot-check-dep", "", "Validate proposed blocking dependency additions (fromID:toID) or removals (remove:fromID:toID) for cycles and readiness impact")
	// Coding agent session search correlation flag (bv-apal.88)
	robotCass := flag.String("robot-cass", "", "Output correlated coding-agent sessions (cass) for bead ID as JSON")
	// Impact network graph flag (bv-48kr)
	robotImpactNetwork := flag.String("robot-impact-network", "", "Output bead impact network as JSON (empty for full, or bead ID for subnetwork)")
	networkDepth := flag.Int("network-depth", 2, "Depth of subnetwork when querying specific bead (1-3)")
	// Temporal causality analysis flag (bv-j74w)
	robotCausality := flag.String("robot-causality", "", "Output causal chain analysis for bead ID as JSON")
	// Sprint flags (bv-156)
	robotSprintList := flag.Bool("robot-sprint-list", false, "Output sprints as JSON")
	robotSprintShow := flag.String("robot-sprint-show", "", "Output specific sprint details as JSON")
	// Forecast flags (bv-158)
	robotForecast := flag.String("robot-forecast", "", "Output ETA forecast for bead ID, or 'all' for all open issues")
	forecastLabel := flag.String("forecast-label", "", "Filter forecast by label")
	forecastSprint := flag.String("forecast-sprint", "", "Filter forecast by sprint ID")
	forecastAgents := flag.Int("forecast-agents", 1, "Number of parallel agents for capacity calculation")
	// Capacity simulation flags (bv-160)
	robotCapacity := flag.Bool("robot-capacity", false, "Output capacity simulation and completion projection as JSON")
	capacityAgents := flag.Int("agents", 1, "Number of parallel agents for capacity simulation")
	capacityLabel := flag.String("capacity-label", "", "Filter capacity simulation by label")
	// Burndown flags (bv-159)
	robotBurndown := flag.String("robot-burndown", "", "Output burndown data for sprint ID, or 'current' for active sprint")
	// Action script emission flags (bv-89)
	emitScript := flag.Bool("emit-script", false, "Emit shell script for top-N recommendations (agent workflows)")
	scriptLimit := flag.Int("script-limit", 5, "Limit number of items in emitted script (use with --emit-script)")
	scriptFormat := flag.String("script-format", "bash", "Script format: bash, fish, or zsh (use with --emit-script)")
	// Feedback loop flags (bv-90)
	feedbackAccept := flag.String("feedback-accept", "", "Record accept feedback for issue ID (tunes recommendation weights)")
	feedbackIgnore := flag.String("feedback-ignore", "", "Record ignore feedback for issue ID (tunes recommendation weights)")
	feedbackReset := flag.Bool("feedback-reset", false, "Reset all feedback data to defaults")
	feedbackShow := flag.Bool("feedback-show", false, "Show current feedback status and weight adjustments")
	// Priority brief export (bv-96)
	priorityBrief := flag.String("priority-brief", "", "Export priority brief to Markdown file (e.g., brief.md)")
	// Agent brief bundle (bv-131)
	agentBrief := flag.String("agent-brief", "", "Export agent brief bundle to directory (includes triage.json, insights.json, brief.md, helpers.md, meta.json)")
	// Static pages export flags (bv-73f)
	exportPages := flag.String("export-pages", "", "Export static site to directory (e.g., ./bv-pages)")
	pagesTitle := flag.String("pages-title", "", "Custom title for static site")
	pagesSubtitle := flag.String("pages-subtitle", "", "Custom subtitle for static site")
	pagesIncludeClosed := flag.Bool("pages-include-closed", true, "Include closed issues in export (default: true)")
	pagesIncludeHistory := flag.Bool("pages-include-history", true, "Include git history for time-travel (default: true)")
	previewPages := flag.String("preview-pages", "", "Preview existing static site bundle")
	previewNoLiveReload := flag.Bool("no-live-reload", false, "Disable live-reload in preview mode")
	watchExport := flag.Bool("watch-export", false, "Watch for beads changes and auto-regenerate export (use with --export-pages)")
	pagesWizard := flag.Bool("pages", false, "Launch interactive Pages deployment wizard")
	// Debug rendering flag (for diagnosing TUI issues)
	debugRender := flag.String("debug-render", "", "Render a TUI view to stdout and exit (views: triage, list, insights, board, history, graph, tree, actionable, sprint, flow, attention, labels, velocity)")
	debugWidth := flag.Int("debug-width", 180, "Width for debug render")
	debugHeight := flag.Int("debug-height", 50, "Height for debug render")
	// Explicit light/dark palette selection for terminals where background
	// auto-detection fails, e.g. over SSH or inside tmux (bv-128)
	themeFlag := flag.String("theme", "", "Color theme: light, dark, or auto (default: detect terminal background)")
	// Experimental background snapshot worker (bv-o11l)
	backgroundMode := flag.Bool("background-mode", false, "Enable experimental background snapshot loading (TUI only)")
	noBackgroundMode := flag.Bool("no-background-mode", false, "Disable experimental background snapshot loading (TUI only)")
	// Agent blurb management (bv-105)
	agentsAdd := flag.Bool("agents-add", false, "Add beads workflow instructions to AGENTS.md (creates file if needed)")
	agentsRemove := flag.Bool("agents-remove", false, "Remove beads workflow instructions from AGENTS.md")
	agentsUpdate := flag.Bool("agents-update", false, "Update beads workflow instructions to latest version")
	agentsCheck := flag.Bool("agents-check", false, "Check AGENTS.md blurb status (default if no --agents-* action)")
	agentsReset := flag.Bool("agents-reset", false, "Clear saved AGENTS.md prompt preference")
	agentsDryRun := flag.Bool("agents-dry-run", false, "Show what would happen without executing (use with --agents-*)")
	agentsForce := flag.Bool("agents-force", false, "Skip confirmation prompts (use with --agents-*)")
	var recipeLoader *recipe.Loader
	phaseOneRobotRegistry := newRobotRegistry()
	registerPhaseOneRobotHandlers(&phaseOneRobotRegistry, phaseOneRobotHandlerConfig{
		RobotHelpFlag:         robotHelp,
		RobotCapabilitiesFlag: robotCapabilities,
		RobotSchemaFlag:       robotSchema,
		RobotRecipesFlag:      robotRecipes,
		RobotMetricsFlag:      robotMetrics,
		RobotDocsFlag:         robotDocs,
		VersionFlag:           versionFlag,
		SchemaCommand:         schemaCommand,
		RobotMaxResults:       robotMaxResults,
		RecipeLoader: func() *recipe.Loader {
			return recipeLoader
		},
		StructuredOutput: func() bool {
			return flag.CommandLine.Changed("format") ||
				strings.TrimSpace(env.OutputFormat.Get()) != "" ||
				strings.TrimSpace(env.ToonDefaultFormat.Get()) != ""
		},
	})
	phaseTwoRobotRegistry := newRobotRegistry()
	registerPhaseTwoRobotHandlers(&phaseTwoRobotRegistry, phaseTwoRobotHandlerConfig{
		RobotPlanFlag:       robotPlan,
		RobotPriorityFlag:   robotPriority,
		RobotAlertsFlag:     robotAlerts,
		RobotSuggestFlag:    robotSuggest,
		RobotBurndownFlag:   robotBurndown,
		RobotForecastFlag:   robotForecast,
		RobotSprintListFlag: robotSprintList,
		RobotGraphFlag:      robotGraph,
		RobotSearchFlag:     robotSearch,
		RobotDiffFlag:       robotDiff,
		ForceFullAnalysis:   forceFullAnalysis,
		IncludeInactive:     robotIncludeInactive,
		RobotDriftFlag:      robotDriftCheck,
		CheckDriftFlag:      checkDrift,
		GraphFormat:         graphFormat,
		GraphRoot:           graphRoot,
		GraphDepth:          graphDepth,
		AlertSeverity:       alertSeverity,
		AlertType:           alertType,
		AlertLabel:          alertLabel,
		SuggestType:         suggestType,
		SuggestConfidence:   suggestConfidence,
		SuggestBead:         suggestBead,
		RobotMinConf:        robotMinConf,
		RobotMaxResults:     robotMaxResults,
		RobotByLabel:        robotByLabel,
		RobotByAssignee:     robotByAssignee,
		ForecastLabel:       forecastLabel,
		ForecastSprint:      forecastSprint,
		ForecastAgents:      forecastAgents,
		NotReadyLabels:      robotNotReadyLabels,
	})
	phaseThreeRobotRegistry := newRobotRegistry()
	registerPhaseThreeRobotHandlers(&phaseThreeRobotRegistry, phaseThreeRobotHandlerConfig{
		RobotInsightsFlag:       robotInsights,
		RobotTriageFlag:         robotTriage,
		RobotTriageByTrackFlag:  robotTriageByTrack,
		RobotTriageByLabelFlag:  robotTriageByLabel,
		RobotNextFlag:           robotNext,
		RobotTriageBriefFlag:    robotTriageBrief,
		IncludeInactive:         robotIncludeInactive,
		RobotMaxResults:         robotMaxResults,
		RobotHistoryFlag:        robotHistory,
		GraphRoot:               graphRoot,
		BeadHistoryFlag:         beadHistory,
		RobotExplainCorrFlag:    robotExplainCorrelation,
		RobotConfirmCorrFlag:    robotConfirmCorrelation,
		RobotRejectCorrFlag:     robotRejectCorrelation,
		RobotIgnoreCorrFlag:     robotIgnoreCorrelation,
		RobotCorrStatsFlag:      robotCorrelationStats,
		CorrelationFeedbackBy:   correlationFeedbackBy,
		CorrelationReason:       correlationFeedbackReason,
		RobotLabelHealthFlag:    robotLabelHealth,
		RobotLabelFlowFlag:      robotLabelFlow,
		RobotLabelAttentionFlag: robotLabelAttention,
		RobotOrphansFlag:        robotOrphans,
		OrphansMinScore:         orphansMinScore,
		RobotFileBeadsFlag:      robotFileBeads,
		RobotCommitFlag:         robotCommit,
		FileBeadsLimit:          fileBeadsLimit,
		RobotFileHotspotsFlag:   fileHotspots,
		HotspotsLimit:           hotspotsLimit,
		RobotImpactFlag:         robotImpact,
		RobotFileRelationsFlag:  robotFileRelations,
		RobotRelatedFlag:        robotRelatedWork,
		RobotBlockerChainFlag:   robotBlockerChain,
		RobotWhatIfFlag:         robotWhatIf,
		RobotCheckDepFlag:       robotCheckDep,
		RobotCassFlag:           robotCass,
		RobotImpactNetworkFlag:  robotImpactNetwork,
		RobotCausalityFlag:      robotCausality,
		RobotSprintShowFlag:     robotSprintShow,
		RobotCapacityFlag:       robotCapacity,
		ForceFullAnalysis:       forceFullAnalysis,
		HistoryLimit:            historyLimit,
		HistoryTimeoutMs:        robotHistoryTimeoutMs,
		HistorySince:            historySince,
		MinConfidence:           minConfidence,
		RobotMinConf:            robotMinConf,
		AttentionLimit:          attentionLimit,
		RelationsThreshold:      relationsThreshold,
		RelationsLimit:          relationsLimit,
		RelatedMinRelevance:     &relatedMinRelevanceFlag.val,
		RelatedMaxResults:       relatedMaxResults,
		RelatedIncludeClosed:    relatedIncludeClosed,
		NetworkDepth:            networkDepth,
		CapacityAgents:          capacityAgents,
		CapacityLabel:           capacityLabel,
		NotReadyLabels:          robotNotReadyLabels,
	})
	phaseOneRobotRegistry.SetFlagSet(flag.CommandLine)
	phaseTwoRobotRegistry.SetFlagSet(flag.CommandLine)
	phaseThreeRobotRegistry.SetFlagSet(flag.CommandLine)
	robotModifierRegistry := newRobotRegistry()
	for _, mod := range []RobotCommand{
		{Name: "format", FlagName: "format", FlagPtr: outputFormat, IsModifier: true, Description: "Structured output format for robot commands (json|toon)"},
		{Name: "brief", FlagName: "brief", FlagPtr: robotTriageBrief, IsModifier: true, Description: "Emit compact decision-only triage payload (with --robot-triage)"},
		{Name: "robot-include-inactive", FlagName: "robot-include-inactive", FlagPtr: robotIncludeInactive, IsModifier: true, Description: "Include non-actionable or historical issues in diagnostics"},
		{Name: "robot-max-results", FlagName: "robot-max-results", FlagPtr: robotMaxResults, IsModifier: true, Description: "Cap items returned by list-producing robot commands"},
		{Name: "robot-min-confidence", FlagName: "robot-min-confidence", FlagPtr: robotMinConf, IsModifier: true, Description: "Filter robot recommendations or correlations by minimum confidence (0.0-1.0)"},
		{Name: "robot-by-label", FlagName: "robot-by-label", FlagPtr: robotByLabel, IsModifier: true, Description: "Filter --robot-priority recommendations by label"},
		{Name: "robot-by-assignee", FlagName: "robot-by-assignee", FlagPtr: robotByAssignee, IsModifier: true, Description: "Filter --robot-priority recommendations by assignee"},
		{Name: "robot-not-ready-labels", FlagName: "robot-not-ready-labels", FlagPtr: robotNotReadyLabels, IsModifier: true, Description: "Comma-separated labels withheld from robot-next/triage claimable recommendations"},
		{Name: "robot-history-timeout-ms", FlagName: "robot-history-timeout-ms", FlagPtr: robotHistoryTimeoutMs, IsModifier: true, Description: "Time budget (ms) for git history correlation in triage/next/export (0 = unbounded)"},
		{Name: "schema-command", FlagName: "schema-command", FlagPtr: schemaCommand, IsModifier: true, Description: "Output JSON Schema for a single robot command (with --robot-schema)"},
	} {
		robotModifierRegistry.Register(mod)
	}
	rootCmd := newRootCommand(func() error {
		// Register custom bead ID patterns (--id-pattern, #188) before any
		// correlation work runs, so every message-based ID matcher (explicit
		// matching, orphan detection) recognizes non-default ID formats like
		// beadhive's bh-8g6cj.
		if len(*idPatterns) > 0 {
			compiled := make([]*regexp.Regexp, 0, len(*idPatterns))
			for _, p := range *idPatterns {
				re, err := regexp.Compile(p)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Invalid --id-pattern %q: %v\n", p, err)
					os.Exit(2)
				}
				compiled = append(compiled, re)
			}
			correlation.SetCustomIDPatterns(compiled)
		}

		isNonTUICLIInvocation := env.Robot.Bool() || hasPrimaryRobotArg(os.Args[1:])
		if !isNonTUICLIInvocation {
			for _, nonTUIFlag := range []string{
				"version", "help", "check-update", "update", "update-dry-run", "rollback",
				"pages", "export-pages", "preview-pages", "export", "export-md", "export-graph", "hooks-info",
				"priority-brief", "agent-brief", "emit-script", "profile-startup", "generate-docs", "diff-since",
				"init-drift", "save-baseline", "baseline-info", "check-drift",
				"agents-add", "agents-update", "agents-remove", "agents-check", "agents-reset", "agents-dry-run", "agents-force",
				"feedback-accept", "feedback-ignore", "feedback-reset", "feedback-show",
			} {
				if f := flag.CommandLine.Lookup(nonTUIFlag); f != nil && f.Changed {
					isNonTUICLIInvocation = true
					break
				}
			}
		}

		modifierRules := cliModifierFlagRules(isNonTUICLIInvocation)
		enumRules := []enumFlagRule{
			{name: "graph-format", allowed: []string{"json", "dot", "mermaid"}},
			{name: "script-format", allowed: []string{"bash", "fish", "zsh"}},
			{name: "export-group-by", allowed: []string{"status", "priority", "type", "issue_type", "assignee", "label", "labels", "tag", "tags", "repo", "source_repo", "none"}},
		}
		primaryRobotCommandGroups := cliPrimaryRobotCommandGroups()
		if err := validateModifierFlags(flag.CommandLine, modifierRules); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		if err := validateEnumFlags(flag.CommandLine, enumRules); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		if err := validateExclusivePrimaryCommands(flag.CommandLine, primaryRobotCommandGroups); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		for _, reqStrFlag := range []string{
			"feedback-accept", "feedback-ignore", "export", "export-md",
			"export-pages", "preview-pages", "priority-brief", "agent-brief",
			"debug-render", "diff-since", "search", "bead-history",
		} {
			if flag.CommandLine.Changed(reqStrFlag) {
				val, _ := flag.CommandLine.GetString(reqStrFlag)
				if strings.TrimSpace(val) == "" {
					fmt.Fprintf(os.Stderr, "Error: --%s requires a non-empty value\n", reqStrFlag)
					os.Exit(1)
				}
			}
		}
		if flag.CommandLine.Changed("export-graph") && strings.TrimSpace(*exportGraph) == "" {
			*exportGraph = "html"
		}
		if *emitScript {
			for _, group := range primaryRobotCommandGroups {
				for _, name := range group.flags {
					if name == "robot-triage" {
						continue
					}
					if isFlagActive(flag.CommandLine, name) {
						fmt.Fprintf(os.Stderr, "Error: --emit-script cannot be combined with --%s (use standalone or with --robot-triage)\n", name)
						os.Exit(1)
					}
				}
			}
		}

		if *generateDocs {
			if err := docgen.Generate(docgen.GenerateOptions{
				FlagSet:  flag.CommandLine,
				Sections: docgen.DefaultFlagSections(),
			}); err != nil {
				return fmt.Errorf("generating docs: %w", err)
			}
			return nil
		}

		if *watchExport && *asOf != "" {
			fmt.Fprintln(os.Stderr, "Error: --watch-export cannot be combined with --as-of; omit --watch-export to export a fixed historical snapshot.")
			os.Exit(1)
		}

		// Apply --db flag early so all downstream commands (including --hooks-info,
		// --baseline-info, and recipe resolution) respect it.
		// Priority: --db flag > BEADS_DB env > BEADS_DIR env > auto-discovery.
		if flag.CommandLine.Changed("db") && strings.TrimSpace(*dbPath) == "" {
			fmt.Fprintln(os.Stderr, "Error: --db requires a non-empty path")
			os.Exit(1)
		}
		if strings.TrimSpace(*dbPath) != "" && strings.TrimSpace(*workspaceConfig) != "" {
			fmt.Fprintln(os.Stderr, "Error: --db and --workspace are mutually exclusive; choose a single database/file or a multi-repo workspace config.")
			os.Exit(1)
		}
		if strings.TrimSpace(*dbPath) != "" {
			absDB, err := filepath.Abs(strings.TrimSpace(*dbPath))
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error resolving --db path: %v\n", err)
				os.Exit(1)
			}
			os.Setenv(loader.BeadsDBEnvVar, absDB)
		}

		// Inspection is deliberately independent of issue loading and never
		// expands YAML values against the invoking user's environment.
		if *hooksInfo {
			var hookDir string
			if *workspaceConfig != "" {
				hookDir = workspace.ResolveWorkspaceBaseDir(*workspaceConfig)
			} else if foundWS := discoverWorkspaceConfig(); foundWS != "" {
				hookDir = workspace.ResolveWorkspaceBaseDir(foundWS)
			} else {
				var dirErr error
				hookDir, dirErr = resolveCLIProjectDir()
				if dirErr != nil {
					return fmt.Errorf("getting project directory: %w", dirErr)
				}
			}
			hookLoader := hooks.NewLoader(hooks.WithProjectDir(hookDir))
			if err := hookLoader.Load(); err != nil {
				return fmt.Errorf("inspecting hooks: %w", err)
			}
			inspection, err := hookLoader.Inspect()
			if err != nil {
				return err
			}
			encoder := json.NewEncoder(os.Stdout)
			encoder.SetIndent("", "  ")
			return encoder.Encode(inspection)
		}
		hookOptions := hooks.ExecutionOptions{TrustDigest: *trustHooks, AllowEnv: *hookEnv}

		// CPU profiling support
		var stopCPUProfile func()
		if *cpuProfile != "" {
			f, err := os.Create(*cpuProfile)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Could not create CPU profile: %v\n", err)
				os.Exit(1)
			}
			if err := pprof.StartCPUProfile(f); err != nil {
				_ = f.Close()
				fmt.Fprintf(os.Stderr, "Could not start CPU profile: %v\n", err)
				os.Exit(1)
			}
			profileActive := true
			stopCPUProfile = func() {
				if !profileActive {
					return
				}
				pprof.StopCPUProfile()
				profileActive = false
				if err := f.Close(); err != nil {
					fmt.Fprintf(os.Stderr, "Could not close CPU profile: %v\n", err)
				}
			}
			defer stopCPUProfile()
		}

		// Apply --no-cache flag: set BV_NO_CACHE=1 so disk cache is bypassed.
		if *noCache {
			os.Setenv("BV_NO_CACHE", "1")
		}

		// Ensure static export flags are retained even when build tags strip features in some environments.
		_ = exportPages
		_ = pagesTitle
		_ = pagesIncludeClosed
		_ = pagesIncludeHistory
		_ = previewPages
		_ = previewNoLiveReload
		_ = pagesWizard
		_ = watchExport
		_ = debugRender
		_ = debugWidth
		_ = debugHeight
		_ = robotForecast
		_ = forecastLabel
		_ = forecastSprint
		_ = forecastAgents
		_ = robotCapacity
		_ = capacityAgents
		_ = capacityLabel
		_ = labelScope
		_ = agentBrief

		exitCLI := func(code int) {
			if stopCPUProfile != nil {
				stopCPUProfile()
			}
			os.Exit(code)
		}

		explicitEnvRobot := env.Robot.Bool()
		envRobot := explicitEnvRobot
		stdoutIsTTY := term.IsTerminal(int(os.Stdout.Fd()))
		structuredFormatRequested := flag.CommandLine.Changed("format") ||
			strings.TrimSpace(env.OutputFormat.Get()) != "" ||
			strings.TrimSpace(env.ToonDefaultFormat.Get()) != ""

		primaryRobotRegistries := []*RobotRegistry{&phaseOneRobotRegistry, &phaseTwoRobotRegistry, &phaseThreeRobotRegistry}
		isDiffExportComposition := *diffSince != "" && !*robotDiff && isDiffComposableExportActive(flag.CommandLine)
		robotMode := envRobot ||
			anyRobotModeActive(primaryRobotRegistries...) ||
			// When stdout is non-TTY, standalone --diff-since auto-enables JSON output. Mark this
			// as robot mode early so parsers keep stdout JSON clean.
			(*diffSince != "" && !isDiffExportComposition && !stdoutIsTTY) ||
			(structuredFormatRequested && ((*diffSince != "" && !isDiffExportComposition) || flag.CommandLine.Changed("search") || *checkDrift || *baselineInfo || *initDrift ||
				*agentsAdd || *agentsRemove || *agentsUpdate || *agentsCheck || *agentsReset || *agentsDryRun || *agentsForce ||
				*feedbackAccept != "" || *feedbackIgnore != "" || *feedbackReset || *feedbackShow))

		// Mark robot mode for downstream packages (e.g., parsers) to keep stdout JSON clean.
		if robotMode && !envRobot {
			_ = os.Setenv("BV_ROBOT", "1")
			envRobot = true
		}

		// Resolve and pin the color theme only in human/TUI/debug-render mode so
		// an invalid BV_THEME env var or user config never writes warnings to
		// stderr during pure robot invocations. Precedence:
		// --theme > BV_THEME > ~/.config/bv/config.yaml > auto-detect. (bv-128)
		if !envRobot {
			ui.SetThemeOverride(effectiveThemePreference(*themeFlag, flag.CommandLine.Changed("theme"), os.Stderr))
		}

		// Structured output format for --robot-* commands.
		robotOutputFormat = resolveRobotOutputFormat(*outputFormat)
		robotToonEncodeOptions = resolveToonEncodeOptionsFromEnv()
		robotShowToonStats = *toonStats || strings.TrimSpace(env.ToonStats.Get()) == "1"
		if robotOutputFormat != "json" && robotOutputFormat != "toon" {
			fmt.Fprintf(os.Stderr, "Invalid --format %q (expected json|toon)\n", robotOutputFormat)
			exitCLI(2)
		}
		// TOON encoding shells out to the `tru` binary. Downgrade here rather than
		// inside the encoder so the payload's own output_format field does not
		// claim "toon" while the bytes on stdout are JSON.
		if robotOutputFormat == "toon" && !toon.Available() {
			fmt.Fprintln(os.Stderr, "warning: tru not available; falling back to JSON")
			robotOutputFormat = "json"
		}

		// --robot-help lists every registered command from these registries.
		robotHelpRegistries = []*RobotRegistry{&phaseOneRobotRegistry, &phaseTwoRobotRegistry, &phaseThreeRobotRegistry, &robotModifierRegistry}
		robotDispatchContext := RobotContext{
			Stdout:             os.Stdout,
			Stderr:             os.Stderr,
			Encoder:            newRobotEncoder(os.Stdout),
			FinalizeBeforeExit: stopCPUProfile,
			EnvRobot:           explicitEnvRobot,
		}
		dispatchRobotFlagOrExit(&phaseOneRobotRegistry, "robot-help", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseOneRobotRegistry, "version", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseOneRobotRegistry, "robot-capabilities", robotDispatchContext)

		// Handle --check-update (bv-182)
		if *checkUpdateFlag {
			available, newVersion, releaseURL, err := updater.CheckUpdateAvailable()
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error checking for updates: %v\n", err)
				exitCLI(1)
			}
			if available {
				fmt.Printf("New version available: %s (current: %s)\n", newVersion, version.Version)
				fmt.Printf("Release: %s\n", releaseURL)
				fmt.Println("\nRun 'bv --update' to update automatically")
			} else {
				fmt.Printf("bv is up to date (version %s)\n", version.Version)
			}
			exitCLI(0)
		}

		// Handle --update-dry-run (bv upgrade --dry-run): report exactly what an
		// update would fetch/verify/install without touching the running binary.
		if *updateDryRunFlag {
			release, err := updater.GetLatestRelease()
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error fetching release info: %v\n", err)
				exitCLI(1)
			}

			newVersion := release.TagName
			newer, err := updater.CheckNewerThanCurrent(newVersion)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Cannot compare release versions: %v\n", err)
				exitCLI(1)
			}
			if !newer {
				fmt.Printf("bv is already up to date (version %s)\n", version.Version)
				exitCLI(0)
			}
			if err := updater.ValidateReleaseForUpdate(release); err != nil {
				fmt.Fprintf(os.Stderr, "Latest release cannot be installed automatically: %v\n", err)
				exitCLI(1)
			}

			asset := release.FindPlatformAsset()
			expectedDigest, err := updater.VerifyReleaseAssetChecksumEntry(release, asset.Name)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Latest release checksum verification failed: %v\n", err)
				exitCLI(1)
			}
			fmt.Printf("[dry-run] Would update bv from %s to %s\n", version.Version, newVersion)
			fmt.Printf("[dry-run] Would download %s (%d bytes) for %s/%s\n",
				asset.Name, asset.Size, runtime.GOOS, runtime.GOARCH)
			fmt.Printf("[dry-run] From: %s\n", asset.BrowserDownloadURL)
			fmt.Printf("[dry-run] Verified SHA-256 checksum via %s: %s\n", release.FindChecksumAsset().Name, expectedDigest)
			fmt.Println("[dry-run] No changes made. Run 'bv upgrade' to apply.")
			exitCLI(0)
		}

		// Handle --update (bv-182)
		if *updateFlag {
			release, err := updater.GetLatestRelease()
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error fetching release info: %v\n", err)
				exitCLI(1)
			}

			newVersion := release.TagName
			newer, err := updater.CheckNewerThanCurrent(newVersion)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Cannot compare release versions: %v\n", err)
				exitCLI(1)
			}
			if !newer {
				fmt.Printf("bv is already up to date (version %s)\n", version.Version)
				exitCLI(0)
			}
			if err := updater.ValidateReleaseForUpdate(release); err != nil {
				fmt.Fprintf(os.Stderr, "Latest release cannot be installed automatically: %v\n", err)
				exitCLI(1)
			}

			// Confirm unless --yes is provided
			if !*yesFlag {
				fmt.Printf("Update bv from %s to %s? [Y/n]: ", version.Version, newVersion)
				confirmed, err := readUpdateConfirmation(os.Stdin)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Cannot read update confirmation: %v\n", err)
					exitCLI(1)
				}
				if !confirmed {
					fmt.Println("Update cancelled")
					exitCLI(0)
				}
			}

			result, err := updater.PerformUpdate(release, os.Stdout)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Update failed: %v\n", err)
				if result != nil && result.BackupPath != "" {
					fmt.Fprintf(os.Stderr, "Backup preserved at: %s\n", result.BackupPath)
				}
				exitCLI(1)
			}

			fmt.Println(result.Message)
			if result.BackupPath != "" {
				fmt.Printf("Backup saved to: %s\n", result.BackupPath)
				fmt.Println("Run 'bv --rollback' to restore if needed")
			}
			exitCLI(0)
		}

		// Handle --rollback (bv-182)
		if *rollbackFlag {
			if err := updater.Rollback(); err != nil {
				fmt.Fprintf(os.Stderr, "Rollback failed: %v\n", err)
				exitCLI(1)
			}
			exitCLI(0)
		}

		// Handle --agents-* commands (bv-105)
		agentsActionCount := 0
		for _, act := range []bool{*agentsAdd, *agentsRemove, *agentsUpdate, *agentsCheck, *agentsReset} {
			if act {
				agentsActionCount++
			}
		}
		if agentsActionCount > 1 {
			fmt.Fprintln(os.Stderr, "Error: specify at most one --agents-* action (--agents-add, --agents-remove, --agents-update, --agents-check, or --agents-reset)")
			exitCLI(1)
		}
		agentsAnyAction := agentsActionCount > 0
		agentsAnyFlag := agentsAnyAction || *agentsDryRun || *agentsForce
		if agentsAnyFlag {
			agentsRobotMode := robotMode || structuredFormatRequested
			workDir, err := os.Getwd()
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error getting working directory: %v\n", err)
				exitCLI(1)
			}

			// Default to check mode when no explicit action
			isCheck := !*agentsAdd && !*agentsRemove && !*agentsUpdate && !*agentsReset

			detection := agents.DetectAgentFileInParents(workDir, 3)

			emitAgentsRobot := func(payload map[string]interface{}, exitCode int) {
				encoder := newRobotEncoder(os.Stdout)
				if err := encoder.Encode(payload); err != nil {
					fmt.Fprintf(os.Stderr, "Error encoding agents output: %v\n", err)
					exitCLI(1)
				}
				exitCLI(exitCode)
			}

			if *agentsReset {
				prefDir := workDir
				if detection.Found() {
					prefDir = filepath.Dir(detection.FilePath)
				}
				if *agentsDryRun {
					if agentsRobotMode {
						emitAgentsRobot(map[string]interface{}{
							"action":   "reset",
							"dry_run":  true,
							"work_dir": prefDir,
						}, 0)
					}
					fmt.Printf("[dry-run] Would clear AGENTS.md prompt preference for %s\n", prefDir)
					exitCLI(0)
				}
				if agents.SavedConfigDisabled() {
					if agentsRobotMode {
						emitAgentsRobot(map[string]interface{}{
							"action":         "reset",
							"cleared":        false,
							"skipped_reason": "BV_NO_SAVED_CONFIG",
							"work_dir":       prefDir,
						}, 0)
					}
					fmt.Printf("Skipped clearing AGENTS.md prompt preference for %s (BV_NO_SAVED_CONFIG is set)\n", prefDir)
					exitCLI(0)
				}
				if err := agents.ClearPreference(prefDir); err != nil {
					if agentsRobotMode {
						emitAgentsRobot(map[string]interface{}{
							"action":   "reset",
							"error":    err.Error(),
							"work_dir": prefDir,
						}, 1)
					}
					fmt.Fprintf(os.Stderr, "Error clearing AGENTS.md prompt preference: %v\n", err)
					exitCLI(1)
				}
				if prefDir != workDir {
					_ = agents.ClearPreference(workDir)
				}
				if agentsRobotMode {
					emitAgentsRobot(map[string]interface{}{
						"action":   "reset",
						"cleared":  true,
						"work_dir": prefDir,
					}, 0)
				}
				fmt.Printf("✓ Cleared AGENTS.md prompt preference for %s\n", prefDir)
				exitCLI(0)
			}

			if isCheck || *agentsCheck {
				if agentsRobotMode {
					result := map[string]interface{}{
						"action":                "check",
						"found":                 detection.Found(),
						"file_path":             detection.FilePath,
						"file_type":             detection.FileType,
						"has_blurb":             detection.HasBlurb,
						"has_legacy_blurb":      detection.HasLegacyBlurb,
						"blurb_version":         detection.BlurbVersion,
						"blurb_count":           detection.BlurbCount,
						"blurb_structure_error": detection.BlurbStructureError,
						"has_malformed_blurb":   detection.HasMalformedBlurb(),
						"has_duplicate_blurbs":  detection.HasDuplicateBlurbs(),
						"has_future_blurb":      detection.HasFutureBlurb(),
						"current_version":       agents.BlurbVersion,
						"needs_blurb":           detection.Found() && detection.NeedsBlurb(),
						"needs_upgrade":         detection.NeedsUpgrade(),
					}
					emitAgentsRobot(result, 0)
				}
				// Check mode: report status
				if !detection.Found() {
					fmt.Printf("No agent file found (searched up to 3 parent directories from %s)\n", workDir)
					fmt.Println("Run 'bv --agents-add' to create AGENTS.md with beads workflow instructions.")
					exitCLI(0)
				}
				if detection.HasMalformedBlurb() {
					fmt.Printf("Found %s at %s with malformed bv blurb markers: %s\n",
						detection.FileType, detection.FilePath, detection.BlurbStructureError)
					fmt.Println("Repair the marker structure before adding, updating, or removing the blurb.")
					exitCLI(1)
				}
				if detection.HasFutureBlurb() {
					fmt.Printf("Found %s at %s with bv blurb v%d, newer than this bv binary (v%d)\n",
						detection.FileType, detection.FilePath, detection.BlurbVersion, agents.BlurbVersion)
					fmt.Println("Use a matching or newer bv binary; this version will not modify the blurb.")
					exitCLI(1)
				}
				if detection.HasDuplicateBlurbs() {
					fmt.Printf("Found %s at %s with %d versioned blurbs — needs normalization\n",
						detection.FileType, detection.FilePath, detection.BlurbCount)
					fmt.Println("Run 'bv --agents-update' to consolidate them into one current blurb.")
					exitCLI(0)
				}
				if detection.HasLegacyBlurb {
					fmt.Printf("Found %s at %s (legacy blurb — needs upgrade)\n", detection.FileType, detection.FilePath)
					fmt.Println("Run 'bv --agents-update' to upgrade to the current format.")
					exitCLI(0)
				}
				if detection.HasBlurb && detection.BlurbVersion < agents.BlurbVersion {
					fmt.Printf("Found %s at %s (blurb v%d, current v%d — needs update)\n",
						detection.FileType, detection.FilePath, detection.BlurbVersion, agents.BlurbVersion)
					fmt.Println("Run 'bv --agents-update' to update to the latest version.")
					exitCLI(0)
				}
				if detection.HasBlurb {
					fmt.Printf("Found %s at %s (blurb v%d — up to date)\n",
						detection.FileType, detection.FilePath, detection.BlurbVersion)
					exitCLI(0)
				}
				// File exists but no blurb
				fmt.Printf("Found %s at %s (no beads workflow instructions)\n", detection.FileType, detection.FilePath)
				fmt.Println("Run 'bv --agents-add' to add beads workflow instructions.")
				exitCLI(0)
			}

			if *agentsAdd {
				if detection.Found() && detection.HasMalformedBlurb() {
					fmt.Fprintf(os.Stderr, "%s has malformed bv blurb markers: %s\n", detection.FilePath, detection.BlurbStructureError)
					exitCLI(1)
				}
				if detection.Found() && detection.HasFutureBlurb() {
					fmt.Fprintf(os.Stderr, "%s contains bv blurb v%d, newer than this bv binary (v%d); refusing to modify it.\n",
						detection.FilePath, detection.BlurbVersion, agents.BlurbVersion)
					exitCLI(1)
				}
				if detection.Found() && detection.NeedsUpgrade() {
					errOut := os.Stdout
					if agentsRobotMode {
						errOut = os.Stderr
					}
					fmt.Fprintln(errOut, "Existing blurb found but it needs update or normalization. Use --agents-update instead.")
					exitCLI(1)
				}
				if detection.Found() && detection.HasBlurb && detection.BlurbVersion >= agents.BlurbVersion {
					prefDir := filepath.Dir(detection.FilePath)
					_ = agents.RecordAccept(prefDir)
					if prefDir != workDir {
						_ = agents.RecordAccept(workDir)
					}
					if agentsRobotMode {
						emitAgentsRobot(map[string]interface{}{
							"action":           "add",
							"file_path":        detection.FilePath,
							"previous_version": detection.BlurbVersion,
							"new_version":      detection.BlurbVersion,
							"modified":         false,
							"created":          false,
							"dry_run":          *agentsDryRun,
						}, 0)
					}
					fmt.Printf("%s already has current blurb (v%d) — no action needed.\n", detection.FilePath, detection.BlurbVersion)
					exitCLI(0)
				}

				targetPath := detection.FilePath
				creating := false
				if !detection.Found() {
					targetPath = agents.GetPreferredAgentFilePath(workDir)
					creating = true
				}

				if *agentsDryRun {
					if agentsRobotMode {
						emitAgentsRobot(map[string]interface{}{
							"action":           "add",
							"file_path":        targetPath,
							"previous_version": detection.BlurbVersion,
							"new_version":      agents.BlurbVersion,
							"modified":         false,
							"would_modify":     true,
							"created":          false,
							"would_create":     creating,
							"dry_run":          true,
						}, 0)
					}
					if creating {
						fmt.Printf("[dry-run] Would create %s with beads workflow instructions.\n", targetPath)
					} else {
						fmt.Printf("[dry-run] Would append beads workflow instructions to %s.\n", targetPath)
					}
					exitCLI(0)
				}

				if !*agentsForce && !agentsRobotMode {
					action := "Append blurb to"
					if creating {
						action = "Create"
					}
					fmt.Printf("%s %s? [Y/n]: ", action, targetPath)
					reader := bufio.NewReader(os.Stdin)
					response, _ := reader.ReadString('\n')
					response = strings.ToLower(strings.TrimSpace(response))
					if response != "" && response != "y" && response != "yes" {
						fmt.Println("Cancelled.")
						exitCLI(0)
					}
				}

				if creating {
					if err := agents.CreateAgentFile(targetPath); err != nil {
						fmt.Fprintf(os.Stderr, "Error creating agent file: %v\n", err)
						exitCLI(1)
					}
					if !agentsRobotMode {
						fmt.Printf("Created %s with beads workflow instructions.\n", targetPath)
					}
				} else {
					if err := agents.AppendBlurbToFile(targetPath); err != nil {
						fmt.Fprintf(os.Stderr, "Error appending blurb: %v\n", err)
						exitCLI(1)
					}
					if !agentsRobotMode {
						fmt.Printf("Appended beads workflow instructions to %s.\n", targetPath)
					}
				}

				ok, verifyErr := agents.VerifyBlurbPresent(targetPath)
				if verifyErr != nil {
					fmt.Fprintf(os.Stderr, "Warning: verification failed: %v\n", verifyErr)
					exitCLI(1)
				}
				if !ok {
					fmt.Fprintf(os.Stderr, "Warning: verification failed — blurb may not have been written correctly.\n")
					exitCLI(1)
				}
				prefDir := filepath.Dir(targetPath)
				_ = agents.RecordAccept(prefDir)
				if prefDir != workDir {
					_ = agents.RecordAccept(workDir)
				}
				if agentsRobotMode {
					emitAgentsRobot(map[string]interface{}{
						"action":           "add",
						"file_path":        targetPath,
						"previous_version": detection.BlurbVersion,
						"new_version":      agents.BlurbVersion,
						"modified":         true,
						"created":          creating,
						"dry_run":          false,
					}, 0)
				}
				exitCLI(0)
			}

			if *agentsUpdate {
				if !detection.Found() {
					errOut := os.Stdout
					if agentsRobotMode {
						errOut = os.Stderr
					}
					fmt.Fprintln(errOut, "No agent file found. Use --agents-add to create one.")
					exitCLI(1)
				}
				if detection.HasMalformedBlurb() {
					fmt.Fprintf(os.Stderr, "%s has malformed bv blurb markers: %s\n", detection.FilePath, detection.BlurbStructureError)
					exitCLI(1)
				}
				if detection.HasFutureBlurb() {
					fmt.Fprintf(os.Stderr, "%s contains bv blurb v%d, newer than this bv binary (v%d); refusing to downgrade it.\n",
						detection.FilePath, detection.BlurbVersion, agents.BlurbVersion)
					exitCLI(1)
				}
				if !detection.HasBlurb && !detection.HasLegacyBlurb {
					errOut := os.Stdout
					if agentsRobotMode {
						errOut = os.Stderr
					}
					fmt.Fprintf(errOut, "%s has no blurb to update. Use --agents-add to add one.\n", detection.FilePath)
					exitCLI(1)
				}
				if !detection.NeedsUpgrade() {
					prefDir := filepath.Dir(detection.FilePath)
					_ = agents.RecordAccept(prefDir)
					if prefDir != workDir {
						_ = agents.RecordAccept(workDir)
					}
					if agentsRobotMode {
						emitAgentsRobot(map[string]interface{}{
							"action":           "update",
							"file_path":        detection.FilePath,
							"previous_version": detection.BlurbVersion,
							"new_version":      detection.BlurbVersion,
							"modified":         false,
							"dry_run":          *agentsDryRun,
						}, 0)
					}
					fmt.Printf("%s already has current blurb (v%d) — no update needed.\n", detection.FilePath, detection.BlurbVersion)
					exitCLI(0)
				}

				if *agentsDryRun {
					if agentsRobotMode {
						emitAgentsRobot(map[string]interface{}{
							"action":           "update",
							"file_path":        detection.FilePath,
							"previous_version": detection.BlurbVersion,
							"new_version":      agents.BlurbVersion,
							"modified":         false,
							"would_modify":     true,
							"dry_run":          true,
						}, 0)
					}
					if detection.HasDuplicateBlurbs() {
						fmt.Printf("[dry-run] Would consolidate %d versioned blurbs into v%d in %s.\n",
							detection.BlurbCount, agents.BlurbVersion, detection.FilePath)
					} else if detection.HasLegacyBlurb {
						fmt.Printf("[dry-run] Would upgrade legacy blurb to v%d in %s.\n", agents.BlurbVersion, detection.FilePath)
					} else {
						fmt.Printf("[dry-run] Would update blurb from v%d to v%d in %s.\n",
							detection.BlurbVersion, agents.BlurbVersion, detection.FilePath)
					}
					exitCLI(0)
				}

				if !*agentsForce && !agentsRobotMode {
					fmt.Printf("Update blurb in %s? [Y/n]: ", detection.FilePath)
					reader := bufio.NewReader(os.Stdin)
					response, _ := reader.ReadString('\n')
					response = strings.ToLower(strings.TrimSpace(response))
					if response != "" && response != "y" && response != "yes" {
						fmt.Println("Cancelled.")
						exitCLI(0)
					}
				}

				if err := agents.UpdateBlurbInFile(detection.FilePath); err != nil {
					fmt.Fprintf(os.Stderr, "Error updating blurb: %v\n", err)
					exitCLI(1)
				}
				if !agentsRobotMode {
					fmt.Printf("Updated blurb to v%d in %s.\n", agents.BlurbVersion, detection.FilePath)
				}

				ok, verifyErr := agents.VerifyBlurbPresent(detection.FilePath)
				if verifyErr != nil {
					fmt.Fprintf(os.Stderr, "Warning: verification failed: %v\n", verifyErr)
					exitCLI(1)
				}
				if !ok {
					fmt.Fprintf(os.Stderr, "Warning: verification failed — blurb may not have been written correctly.\n")
					exitCLI(1)
				}
				prefDir := filepath.Dir(detection.FilePath)
				_ = agents.RecordAccept(prefDir)
				if prefDir != workDir {
					_ = agents.RecordAccept(workDir)
				}
				if agentsRobotMode {
					emitAgentsRobot(map[string]interface{}{
						"action":           "update",
						"file_path":        detection.FilePath,
						"previous_version": detection.BlurbVersion,
						"new_version":      agents.BlurbVersion,
						"modified":         true,
						"dry_run":          false,
					}, 0)
				}
				exitCLI(0)
			}

			if *agentsRemove {
				if !detection.Found() {
					if agentsRobotMode {
						emitAgentsRobot(map[string]interface{}{
							"action":           "remove",
							"file_path":        "",
							"previous_version": 0,
							"new_version":      0,
							"modified":         false,
							"dry_run":          *agentsDryRun,
						}, 0)
					}
					fmt.Println("No agent file found — nothing to remove.")
					exitCLI(0)
				}
				if detection.HasMalformedBlurb() {
					fmt.Fprintf(os.Stderr, "%s has malformed bv blurb markers: %s\n", detection.FilePath, detection.BlurbStructureError)
					exitCLI(1)
				}
				if detection.HasFutureBlurb() {
					fmt.Fprintf(os.Stderr, "%s contains bv blurb v%d, newer than this bv binary (v%d); refusing to remove it.\n",
						detection.FilePath, detection.BlurbVersion, agents.BlurbVersion)
					exitCLI(1)
				}
				if !detection.HasBlurb && !detection.HasLegacyBlurb {
					if agentsRobotMode {
						emitAgentsRobot(map[string]interface{}{
							"action":           "remove",
							"file_path":        detection.FilePath,
							"previous_version": 0,
							"new_version":      0,
							"modified":         false,
							"dry_run":          *agentsDryRun,
						}, 0)
					}
					fmt.Printf("%s has no blurb — nothing to remove.\n", detection.FilePath)
					exitCLI(0)
				}

				if *agentsDryRun {
					if agentsRobotMode {
						emitAgentsRobot(map[string]interface{}{
							"action":           "remove",
							"file_path":        detection.FilePath,
							"previous_version": detection.BlurbVersion,
							"new_version":      0,
							"modified":         false,
							"would_modify":     true,
							"dry_run":          true,
						}, 0)
					}
					fmt.Printf("[dry-run] Would remove blurb from %s.\n", detection.FilePath)
					exitCLI(0)
				}

				if !*agentsForce && !agentsRobotMode {
					fmt.Printf("Remove blurb from %s? [Y/n]: ", detection.FilePath)
					reader := bufio.NewReader(os.Stdin)
					response, _ := reader.ReadString('\n')
					response = strings.ToLower(strings.TrimSpace(response))
					if response != "" && response != "y" && response != "yes" {
						fmt.Println("Cancelled.")
						exitCLI(0)
					}
				}

				if err := agents.RemoveBlurbFromFile(detection.FilePath); err != nil {
					fmt.Fprintf(os.Stderr, "Error removing blurb: %v\n", err)
					exitCLI(1)
				}
				prefDir := filepath.Dir(detection.FilePath)
				_ = agents.RecordDecline(prefDir, true)
				if prefDir != workDir {
					_ = agents.RecordDecline(workDir, true)
				}
				if agentsRobotMode {
					emitAgentsRobot(map[string]interface{}{
						"action":           "remove",
						"file_path":        detection.FilePath,
						"previous_version": detection.BlurbVersion,
						"new_version":      0,
						"modified":         true,
						"dry_run":          false,
					}, 0)
				}
				fmt.Printf("Removed blurb from %s.\n", detection.FilePath)
				exitCLI(0)
			}
		}

		// Resolve canonical project directory (handles nested subdirectory invocations)
		projectDir, err := resolveCLIProjectDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error getting project directory: %v\n", err)
			exitCLI(1)
		}

		// Workspace auto-discovery (I2): without --workspace, when no .beads
		// directory is reachable from the working directory (or BEADS_DIR /
		// BEADS_DB), a .bv/workspace.yaml here or in any parent directory
		// selects workspace mode for the TUI, early project helpers, and every
		// robot command (including historical --as-of).
		if *workspaceConfig == "" {
			if found := discoverWorkspaceConfig(); found != "" {
				*workspaceConfig = found
				if !envRobot {
					fmt.Fprintf(os.Stderr, "No .beads directory found; using workspace %s\n", found)
				}
			}
		}
		if *workspaceConfig != "" {
			if wsRoot := workspace.ResolveWorkspaceBaseDir(*workspaceConfig); wsRoot != "" {
				projectDir = wsRoot
			}
		}

		// Handle --init-drift (bootstrap default .bv/drift.yaml)
		if *initDrift {
			if *asOf != "" {
				fmt.Fprintln(os.Stderr, "Error: --init-drift cannot be combined with --as-of")
				exitCLI(1)
			}
			cfgPath := filepath.Join(projectDir, ".bv", "drift.yaml")
			existed := drift.ConfigExists(projectDir)
			if existed && !*yesFlag {
				fmt.Fprintf(os.Stderr, "Error: drift configuration already exists at %s (pass --yes to overwrite)\n", cfgPath)
				exitCLI(1)
			}
			if err := drift.SaveConfig(projectDir, drift.DefaultConfig()); err != nil {
				fmt.Fprintf(os.Stderr, "Error writing drift configuration: %v\n", err)
				exitCLI(1)
			}
			_ = loader.EnsureBVIgnored(projectDir)
			if envRobot || structuredFormatRequested {
				wrapped, encErr := withEnvelope(NewRobotEnvelope(""), map[string]interface{}{
					"action":      "init_drift",
					"path":        cfgPath,
					"overwritten": existed,
				})
				if encErr != nil {
					fmt.Fprintf(os.Stderr, "Error encoding init-drift envelope: %v\n", encErr)
					exitCLI(1)
				}
				if encErr := newRobotEncoder(os.Stdout).Encode(wrapped); encErr != nil {
					fmt.Fprintf(os.Stderr, "Error encoding init-drift output: %v\n", encErr)
					exitCLI(1)
				}
				exitCLI(0)
			}
			fmt.Printf("Created drift configuration at %s\n", cfgPath)
			exitCLI(0)
		}

		// Handle feedback commands (bv-90, bv-apal.36)
		if *feedbackAccept != "" || *feedbackIgnore != "" || *feedbackReset || *feedbackShow {
			feedbackActionCount := 0
			for _, fbActive := range []bool{*feedbackAccept != "", *feedbackIgnore != "", *feedbackReset, *feedbackShow} {
				if fbActive {
					feedbackActionCount++
				}
			}
			if feedbackActionCount > 1 {
				fmt.Fprintln(os.Stderr, "Error: feedback flags (--feedback-accept, --feedback-ignore, --feedback-reset, --feedback-show) cannot be used together")
				exitCLI(1)
			}
			if *asOf != "" && (*feedbackAccept != "" || *feedbackIgnore != "" || *feedbackReset) {
				fmt.Fprintln(os.Stderr, "Error: feedback mutation flags cannot be combined with --as-of")
				exitCLI(1)
			}

			feedbackRobotMode := envRobot || structuredFormatRequested
			emitFeedbackRobot := func(dataHash string, payload interface{}) {
				wrapped, encErr := withEnvelope(NewRobotEnvelope(dataHash), payload)
				if encErr != nil {
					fmt.Fprintf(os.Stderr, "Error encoding feedback envelope: %v\n", encErr)
					exitCLI(1)
				}
				encoder := newRobotEncoder(os.Stdout)
				if encErr := encoder.Encode(wrapped); encErr != nil {
					fmt.Fprintf(os.Stderr, "Error encoding feedback output: %v\n", encErr)
					exitCLI(1)
				}
				exitCLI(0)
			}

			var feedbackStoreDir string
			if *workspaceConfig != "" {
				feedbackStoreDir = workspaceFeedbackDirForContext(RobotContext{
					SourcePath: *workspaceConfig,
					SourceKind: "workspace",
					ProjectDir: projectDir,
				})
				if feedbackStoreDir == "" {
					fmt.Fprintln(os.Stderr, "Error resolving workspace feedback directory")
					exitCLI(1)
				}
				if *feedbackAccept != "" || *feedbackIgnore != "" || *feedbackReset {
					if err := os.MkdirAll(feedbackStoreDir, 0755); err != nil {
						fmt.Fprintf(os.Stderr, "Error creating workspace feedback directory: %v\n", err)
						exitCLI(1)
					}
					_ = loader.EnsureBVIgnored(filepath.Dir(feedbackStoreDir))
				}
			} else {
				var err error
				feedbackStoreDir, err = loader.GetBeadsDir(projectDir)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Error getting beads directory: %v\n", err)
					exitCLI(1)
				}
			}

			feedback, err := analysis.LoadFeedback(feedbackStoreDir)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error loading feedback: %v\n", err)
				exitCLI(1)
			}

			if *feedbackReset {
				feedback.Reset()
				if err := feedback.Save(feedbackStoreDir); err != nil {
					fmt.Fprintf(os.Stderr, "Error saving feedback: %v\n", err)
					exitCLI(1)
				}
				if feedbackRobotMode {
					emitFeedbackRobot("", map[string]interface{}{
						"action":   "reset",
						"feedback": feedback.ToJSON(),
					})
				}
				fmt.Println("Feedback data reset to defaults.")
				exitCLI(0)
			}

			if *feedbackShow {
				if feedbackRobotMode {
					emitFeedbackRobot("", feedback.ToJSON())
				}
				feedbackJSON := feedback.ToJSON()
				data, _ := json.MarshalIndent(feedbackJSON, "", "  ")
				fmt.Println(string(data))
				exitCLI(0)
			}

			// For accept/ignore, compute the issue's score breakdown at robotNow()
			if *feedbackAccept != "" || *feedbackIgnore != "" {
				issueID := strings.TrimSpace(*feedbackAccept)
				action := "accept"
				if *feedbackIgnore != "" {
					issueID = strings.TrimSpace(*feedbackIgnore)
					action = "ignore"
				}

				var (
					issues          []model.Issue
					authorityIssues []model.Issue
				)
				if *workspaceConfig != "" {
					wsIssues, wsResults, wsErr := workspace.LoadAllFromConfig(context.Background(), *workspaceConfig)
					if wsErr != nil {
						fmt.Fprintf(os.Stderr, "Error loading workspace: %v\n", wsErr)
						exitCLI(1)
					}
					issues = wsIssues
					authorityIssues = append(authorityIssues, wsIssues...)
					for _, res := range wsResults {
						if res.Error == nil {
							for _, id := range res.TombstoneIDs {
								authorityIssues = append(authorityIssues, model.Issue{ID: id, Status: model.StatusTombstone})
							}
						}
					}
				} else {
					loaded, loadErr := datasource.LoadIssues(projectDir)
					if loadErr != nil {
						fmt.Fprintf(os.Stderr, "Error loading issues: %v\n", loadErr)
						exitCLI(1)
					}
					issues = loaded.Issues
					authorityIssues = make([]model.Issue, 0, len(issues)+len(loaded.Report.TombstoneIDs))
					authorityIssues = append(authorityIssues, issues...)
					for _, id := range loaded.Report.TombstoneIDs {
						authorityIssues = append(authorityIssues, model.Issue{ID: id, Status: model.StatusTombstone})
					}
				}

				var foundIssue *model.Issue
				for i := range issues {
					if issues[i].ID == issueID {
						foundIssue = &issues[i]
						break
					}
				}
				if foundIssue == nil && *workspaceConfig != "" {
					var uniqueLocal *model.Issue
					for i := range issues {
						if issues[i].Origin != nil && strings.TrimSpace(issues[i].Origin.LocalID) == issueID {
							if uniqueLocal != nil {
								uniqueLocal = nil
								break
							}
							uniqueLocal = &issues[i]
						}
					}
					if uniqueLocal != nil {
						foundIssue = uniqueLocal
						issueID = foundIssue.ID
					}
				}

				if foundIssue == nil {
					fmt.Fprintf(os.Stderr, "Issue not found: %s\n", issueID)
					exitCLI(1)
				}

				an := analysis.NewAnalyzer(issues)
				an.SetNow(robotNow())
				an.SetReadinessScope(model.NewReadinessIndex(authorityIssues), nil)
				if feedback.Applies() {
					an.SetWeights(feedback.Weights())
				}
				if *forceFullAnalysis {
					fullCfg := analysis.FullAnalysisConfig()
					an.SetConfig(&fullCfg)
				}
				scores := an.ComputeImpactScores()

				var score float64
				var breakdown analysis.ScoreBreakdown
				for _, s := range scores {
					if s.IssueID == issueID {
						score = s.Score
						breakdown = s.Breakdown
						break
					}
				}

				if err := feedback.RecordFeedback(issueID, action, score, breakdown); err != nil {
					fmt.Fprintf(os.Stderr, "Error recording feedback: %v\n", err)
					exitCLI(1)
				}

				if err := feedback.Save(feedbackStoreDir); err != nil {
					fmt.Fprintf(os.Stderr, "Error saving feedback: %v\n", err)
					exitCLI(1)
				}

				if feedbackRobotMode {
					emitFeedbackRobot(analysis.ComputeDataHash(issues), map[string]interface{}{
						"action":   action,
						"issue_id": issueID,
						"score":    score,
						"feedback": feedback.ToJSON(),
					})
				}

				fmt.Printf("Recorded %s feedback for %s (score: %.3f)\n", action, issueID, score)
				fmt.Println(feedback.Summary())
				exitCLI(0)
			}
		}

		// Load recipes (needed for both --robot-recipes and --recipe)
		recipeLoader = recipe.NewLoader(recipe.WithProjectDir(projectDir))
		if loadErr := recipeLoader.Load(); loadErr != nil {
			if !envRobot {
				fmt.Fprintf(os.Stderr, "Warning: Error loading recipes: %v\n", loadErr)
			}
			recipeLoader = recipe.NewLoader(recipe.WithProjectDir(projectDir))
		}

		// Handle --robot-recipes (before loading issues)
		dispatchRobotFlagOrExit(&phaseOneRobotRegistry, "robot-recipes", robotDispatchContext)

		// Handle --robot-schema (bd-2kxo)
		dispatchRobotFlagOrExit(&phaseOneRobotRegistry, "robot-schema", robotDispatchContext)

		// Machine-readable robot docs (bd-2v50)
		dispatchRobotFlagOrExit(&phaseOneRobotRegistry, "robot-docs", robotDispatchContext)

		baselinePath := baseline.DefaultPath(projectDir)
		robotDispatchContext.WorkDir = projectDir
		robotDispatchContext.ProjectDir = projectDir
		robotDispatchContext.BaselinePath = baselinePath
		robotDispatchContext.HistoryLimit = *historyLimit
		robotDispatchContext.EnvRobot = envRobot

		// Handle --baseline-info
		if *baselineInfo {
			structuredBaselineInfo := envRobot || structuredFormatRequested
			if !baseline.Exists(baselinePath) {
				if structuredBaselineInfo {
					payload := map[string]interface{}{
						"generated_at":  robotNow().Format(time.RFC3339),
						"output_format": robotOutputFormat,
						"version":       version.Version,
						"exists":        false,
						"path":          baselinePath,
					}
					if err := robotDispatchContext.EncoderOrDefault().Encode(payload); err != nil {
						fmt.Fprintf(os.Stderr, "Error encoding baseline info: %v\n", err)
						exitCLI(1)
					}
					exitCLI(0)
				}
				fmt.Println("No baseline found.")
				fmt.Println("Create one with: bv --save-baseline \"description\"")
				exitCLI(0)
			}
			bl, err := baseline.Load(baselinePath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error loading baseline: %v\n", err)
				exitCLI(1)
			}
			if structuredBaselineInfo {
				payload, envErr := withEnvelope(RobotEnvelope{
					GeneratedAt:  robotNow().Format(time.RFC3339),
					OutputFormat: robotOutputFormat,
					Version:      version.Version,
					SourcePath:   baselinePath,
					SourceKind:   "baseline",
				}, bl)
				if envErr != nil {
					fmt.Fprintf(os.Stderr, "Error encoding baseline info: %v\n", envErr)
					exitCLI(1)
				}
				payload["exists"] = json.RawMessage("true")
				if err := robotDispatchContext.EncoderOrDefault().Encode(payload); err != nil {
					fmt.Fprintf(os.Stderr, "Error encoding baseline info: %v\n", err)
					exitCLI(1)
				}
				exitCLI(0)
			}
			fmt.Print(bl.Summary())
			exitCLI(0)
		}

		// Resolve the recipe if provided (before loading issues): a loaded name,
		// or a .yaml/.yml path parsed as a single recipe file.
		var activeRecipe *recipe.Recipe
		if *recipeName != "" {
			resolved, err := recipeLoader.Resolve(*recipeName)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				// A project recipe file that failed to parse explains an unknown name.
				for _, warning := range recipeLoader.Warnings() {
					fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
				}
				var unknown *recipe.UnknownRecipeError
				if errors.As(err, &unknown) {
					fmt.Fprintln(os.Stderr, "\nAvailable recipes:")
					for _, name := range unknown.Available {
						description := ""
						if r := recipeLoader.Get(name); r != nil {
							description = r.Description
						}
						fmt.Fprintf(os.Stderr, "  %-15s %s\n", name, description)
					}
					fmt.Fprintln(os.Stderr, "\nA path ending in .yaml or .yml loads one recipe file, e.g. --recipe .beads/recipes/sprint.yaml")
				}
				exitCLI(1)
			}
			activeRecipe = resolved
		}

		// Load issues from current directory or workspace (with timing for profile)
		loadStart := time.Now()
		var issues []model.Issue
		var historicalWorkspaceAuthIssues []model.Issue
		var beadsPath string
		var workspaceInfo *workspace.LoadSummary
		var asOfResolved string // Resolved commit SHA when using --as-of (for robot output metadata)
		var asOfCommitTime time.Time
		var sourceTombstoneIDs []string
		var singleSourceLoad datasource.LoadResult
		var sourceAuthority *RobotSourceAuthority
		var unfilteredDataHash string // Reusable only when the source hash covers exactly issues.

		if *asOf != "" {
			if *workspaceConfig != "" {
				wsIssues, wsAuthIssues, wsSources, wsTombstones, wsSummary, wsRev, wsTime, wsErr := loadWorkspaceHistoricalAsOf(*workspaceConfig, *asOf, *repoFilter)
				sourceAuthority = newRobotSourceAuthority(wsSources)
				robotDispatchContext.SourcePath, robotDispatchContext.SourceKind = *workspaceConfig, "workspace"
				robotDispatchContext.SourceAuthority = sourceAuthority
				if wsErr != nil {
					sourceAuthority.ClaimSafe, sourceAuthority.Readiness = false, "provisional"
					if sourceAuthority.Loaded > 0 {
						sourceAuthority.State = "partial"
					}
					if envRobot {
						writeRobotLoadFailure(robotDispatchContext, wsErr)
					}
					fmt.Fprintf(os.Stderr, "Error loading workspace issues at %s: %v\n", *asOf, wsErr)
					exitCLI(1)
				}
				issues = wsIssues
				historicalWorkspaceAuthIssues = wsAuthIssues
				sourceTombstoneIDs = wsTombstones
				workspaceInfo = wsSummary
				if len(sourceTombstoneIDs) == 0 {
					unfilteredDataHash = analysis.ComputeDataHash(issues)
				}
				asOfResolved = wsRev
				asOfCommitTime = wsTime
				beadsPath = ""
				if !envRobot {
					if asOfResolved != "" {
						fmt.Fprintf(os.Stderr, "Loaded %d workspace issues from %s (%s)\n", len(issues), *asOf, asOfResolved[:min(7, len(asOfResolved))])
					} else {
						fmt.Fprintf(os.Stderr, "Loaded %d workspace issues from %s\n", len(issues), *asOf)
					}
				}
			} else {
				gitLoader := loader.NewGitLoader(projectDir)
				historical, err := gitLoader.LoadAtWithReport(*asOf)
				historicalSource := RobotSourceReport{SourcePath: historical.SourcePath, SourceKind: "git", Status: "loaded",
					DataHash: sourceIssuesHash(historical.Issues, historical.TombstoneIDs), Valid: historical.ParseStats.Valid,
					Errors: historical.ParseStats.Errors, Skipped: historical.ParseStats.Skipped, Visible: len(historical.Issues),
					Tombstones: len(historical.TombstoneIDs), Warnings: historical.Warnings, WarningCount: historical.ParseStats.Errors}
				if historical.CommitSHA != "" {
					historicalSource.SourcePath += "@" + historical.CommitSHA
				}
				if err != nil {
					historicalSource.Status, historicalSource.Error = "failed", err.Error()
					robotDispatchContext.SourceAuthority = newRobotSourceAuthority([]RobotSourceReport{historicalSource})
					if envRobot {
						writeRobotLoadFailure(robotDispatchContext, err)
					}
					fmt.Fprintf(os.Stderr, "Error loading issues at %s: %v\n", *asOf, err)
					exitCLI(1)
				}
				sourceAuthority = newRobotSourceAuthority([]RobotSourceReport{historicalSource})
				issues = historical.Issues
				sourceTombstoneIDs = historical.TombstoneIDs
				if len(sourceTombstoneIDs) == 0 {
					unfilteredDataHash = historicalSource.DataHash
				}
				asOfResolved = historical.CommitSHA
				asOfCommitTime = historical.CommitTime
				// No live reload for historical view
				beadsPath = ""
				if !envRobot {
					if asOfResolved != "" {
						fmt.Fprintf(os.Stderr, "Loaded %d issues from %s (%s)\n", len(issues), *asOf, asOfResolved[:min(7, len(asOfResolved))])
					} else {
						fmt.Fprintf(os.Stderr, "Loaded %d issues from %s\n", len(issues), *asOf)
					}
				}
			}
		} else if *workspaceConfig != "" {
			// Load from workspace configuration
			loadedIssues, results, err := workspace.LoadAllFromConfig(context.Background(), *workspaceConfig)
			sourceAuthority = robotWorkspaceAuthority(results)
			if err != nil {
				robotDispatchContext.SourcePath, robotDispatchContext.SourceKind = *workspaceConfig, "workspace"
				sourceAuthority.ClaimSafe, sourceAuthority.Readiness = false, "provisional"
				if sourceAuthority.Loaded > 0 {
					sourceAuthority.State = "partial"
				}
				sourceAuthority.Error = boundedSourceMessage(err.Error())
				robotDispatchContext.SourceAuthority = sourceAuthority
				if envRobot {
					writeRobotLoadFailure(robotDispatchContext, err)
				}
				fmt.Fprintf(os.Stderr, "Error loading workspace: %v\n", err)
				exitCLI(1)
			}
			issues = loadedIssues
			for _, result := range results {
				if result.Error == nil {
					sourceTombstoneIDs = append(sourceTombstoneIDs, result.TombstoneIDs...)
				}
			}
			summary := workspace.Summarize(results)
			workspaceInfo = &summary

			// Print workspace loading summary
			if summary.FailedRepos > 0 {
				if !envRobot {
					fmt.Fprintf(os.Stderr, "Warning: %d repos failed to load\n", summary.FailedRepos)
					for _, name := range summary.FailedRepoNames {
						fmt.Fprintf(os.Stderr, "  - %s\n", name)
					}
				}
			}
			// The workspace reload callback below reloads all configured sources;
			// no single-file watcher can represent this aggregate authority.
			beadsPath = ""

			// Automatically ensure .bv/ is git-ignored at the workspace root
			// (prefers .git/info/exclude; opt out with BV_NO_GITIGNORE=1).
			workspaceRoot := workspace.ResolveWorkspaceBaseDir(*workspaceConfig)
			projectDir = workspaceRoot
			baselinePath = baseline.DefaultPath(projectDir)
			robotDispatchContext.WorkDir = projectDir
			robotDispatchContext.ProjectDir = projectDir
			robotDispatchContext.BaselinePath = baselinePath
			_ = loader.EnsureBVIgnored(workspaceRoot)
		} else {
			// Load from single repo (original behavior)
			var err error
			singleSourceLoad, err = datasource.LoadIssues("")
			issues = singleSourceLoad.Issues
			source := robotSourceFromLoad(singleSourceLoad, err)
			sourceAuthority = newRobotSourceAuthority([]RobotSourceReport{source})
			if err != nil {
				robotDispatchContext.SourceAuthority = sourceAuthority
				if envRobot {
					writeRobotLoadFailure(robotDispatchContext, err)
				}
				fmt.Fprintf(os.Stderr, "Error loading beads: %v\n", err)
				fmt.Fprintln(os.Stderr, "Make sure you are in a project initialized with 'br init'.")
				exitCLI(1)
			}
			sourceTombstoneIDs = singleSourceLoad.Report.TombstoneIDs
			if len(sourceTombstoneIDs) == 0 {
				unfilteredDataHash = source.DataHash
			}
			// Bind live reload to the source that actually loaded. Rediscovery
			// could select a fresher candidate that validation already rejected.
			beadsPath = singleSourceLoad.Source.Path
			if beadsDir, bErr := loader.GetBeadsDir(""); bErr == nil && beadsDir != "" {
				if resolvedRoot := loader.ProjectRootFromBeadsDir(beadsDir); resolvedRoot != "" {
					projectDir = resolvedRoot
					baselinePath = baseline.DefaultPath(projectDir)
					robotDispatchContext.WorkDir = projectDir
					robotDispatchContext.ProjectDir = projectDir
					robotDispatchContext.BaselinePath = baselinePath
				}
			}

			// Automatically ensure .bv/ is git-ignored to prevent polluting git
			// with search indexes, baselines, and other bv-specific files.
			// Prefers .git/info/exclude over the committed .gitignore; skipped
			// outside git repos and when BV_NO_GITIGNORE=1 is set.
			// This is done silently and only in single-repo mode.
			_ = loader.EnsureBVIgnored(projectDir)
		}
		loadDuration := time.Since(loadStart)
		if sourceAuthority == nil || !sourceAuthority.ClaimSafe {
			for i := range issues {
				if issues[i].Origin != nil {
					issues[i].Origin.ReadOnlyReason = "source authority is incomplete or stale"
				}
			}
		}
		// Capture dependency truth before any display filters remove records.
		var authorityIssues []model.Issue
		if len(historicalWorkspaceAuthIssues) > 0 {
			authorityIssues = historicalWorkspaceAuthIssues
		} else {
			authorityIssues = make([]model.Issue, 0, len(issues)+len(sourceTombstoneIDs))
			authorityIssues = append(authorityIssues, issues...)
			for _, id := range sourceTombstoneIDs {
				authorityIssues = append(authorityIssues, model.Issue{ID: id, Status: model.StatusTombstone})
			}
		}
		readiness := model.NewReadinessIndex(authorityIssues)
		if nrLabels := resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: robotNotReadyLabels}); len(nrLabels) > 0 {
			readiness = readiness.WithNotReadyLabels(nrLabels)
		}
		issuesForSearch := issues
		robotDispatchContext.Issues = issues
		robotDispatchContext.TombstoneIDs = sourceTombstoneIDs
		robotDispatchContext.SourceAuthority = sourceAuthority
		robotDispatchContext.Readiness = readiness
		robotDispatchContext.DataHash = unfilteredDataHash
		robotDispatchContext.AsOf = *asOf
		robotDispatchContext.AsOfCommit = asOfResolved
		robotDispatchContext.AsOfCommitTime = asOfCommitTime
		robotDispatchContext.ForecastSprint = *forecastSprint
		robotDispatchContext.LabelScope = *labelScope
		robotDispatchContext.Recipe = *recipeName
		robotDispatchContext.Repo = *repoFilter
		if !*robotGraph {
			robotDispatchContext.GraphRoot = strings.TrimSpace(*graphRoot)
		}
		robotDispatchContext.ForceFullAnalysis = *forceFullAnalysis
		// Name the source BEFORE scopeLoadedIssues so recipeMetricsForContext
		// (including workspace triage feedback loading) sees SourceKind and SourcePath.
		switch {
		case *workspaceConfig != "":
			robotDispatchContext.SourceKind = "workspace"
			robotDispatchContext.SourcePath = *workspaceConfig
		case *asOf != "":
			robotDispatchContext.SourceKind = "git"
			robotDispatchContext.SourcePath = fmt.Sprintf(".beads@%s", *asOf)
		default:
			if src := singleSourceLoad.Source; src.Path != "" {
				robotDispatchContext.SourcePath = src.Path
				robotDispatchContext.SourceKind = string(src.Type)
			}
		}
		// The TUI retains source rows for its recipe picker. Robot and export
		// consumers apply the recipe before producing their output.
		recipeForScope := activeRecipe
		if !(envRobot || *exportFile != "" || *exportReport != "" || *exportPages != "" || *pagesWizard || *exportGraph != "" ||
			*priorityBrief != "" || *agentBrief != "" || *emitScript || flag.CommandLine.Changed("search") ||
			*checkDrift || flag.CommandLine.Changed("save-baseline") || *diffSince != "") {
			recipeForScope = nil
		}
		scopedContext, scopeErr := scopeLoadedIssues(robotDispatchContext, recipeForScope)
		if scopeErr != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", scopeErr)
			exitCLI(1)
		}
		robotDispatchContext = scopedContext
		issues = scopedContext.Issues
		candidateIDs := scopedContext.CandidateIDs
		dataHash := scopedContext.DataHash
		if *labelScope != "" && len(candidateIDs) == 0 && !envRobot {
			fmt.Fprintf(os.Stderr, "Warning: No issues found with label %q\n", *labelScope)
		}

		// Handle semantic search CLI (bv-9gf.3)
		if flag.CommandLine.Changed("search") {
			if !*robotSearch && (envRobot || structuredFormatRequested) {
				*robotSearch = true
			}
			minScore, err := parseSearchMinScore(*searchMinScore)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				exitCLI(2)
			}
			eligibleIDs := make(map[string]bool, len(issues))
			selectedIssues := make([]model.Issue, 0, len(issues))
			for _, issue := range issues {
				if candidateIDs == nil || candidateIDs[issue.ID] {
					eligibleIDs[issue.ID] = true
					selectedIssues = append(selectedIssues, issue)
				}
			}
			embedCfg := search.EmbeddingConfigFromEnv()
			searchCfg, err := resolveSearchConfig(*searchMode, *searchPreset, *searchWeights)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				exitCLI(1)
			}

			searchScopeKey := ""
			switch {
			case *asOf != "" || asOfResolved != "":
				// Scoped below to a dedicated historical-* .bvvi file so live index-*.bvvi is never touched.
			case *workspaceConfig != "":
				absWS := *workspaceConfig
				if resolvedWS, absErr := filepath.Abs(absWS); absErr == nil {
					absWS = resolvedWS
				}
				searchScopeKey = "workspace:" + filepath.Clean(absWS)
			case *dbPath != "" || strings.TrimSpace(env.BeadsDB.Get()) != "" || strings.TrimSpace(env.BeadsDir.Get()) != "":
				absSrc := robotDispatchContext.SourcePath
				if absSrc == "" {
					absSrc = *dbPath
				}
				if absSrc == "" {
					absSrc = strings.TrimSpace(env.BeadsDB.Get())
				}
				if absSrc == "" {
					absSrc = strings.TrimSpace(env.BeadsDir.Get())
				}
				if resolvedSrc, absErr := filepath.Abs(absSrc); absErr == nil {
					absSrc = resolvedSrc
				}
				searchScopeKey = "db:" + filepath.Clean(absSrc)
			}

			skipDiskIndex := env.NoCache.Bool()
			indexPath := search.IndexPathForScope(projectDir, embedCfg, searchScopeKey)
			if asOfResolved != "" {
				indexPath = filepath.Join(filepath.Dir(indexPath), "historical-"+asOfResolved+"-"+filepath.Base(indexPath))
			} else if *asOf != "" {
				scopedHist := search.IndexPathForScope(projectDir, embedCfg, "historical:"+*asOf)
				indexPath = filepath.Join(filepath.Dir(scopedHist), "historical-"+filepath.Base(scopedHist))
			}

			docs := search.DocumentsFromIssues(issuesForSearch)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			session, err := search.OpenAndSyncSemanticIndex(ctx, embedCfg, indexPath, skipDiskIndex, docs, 64)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				exitCLI(1)
			}
			embedder := session.Embedder
			embedIdentity := session.Identity
			idx := session.Index
			loaded := session.Loaded
			syncStats := session.Stats
			indexPath = session.IndexPath

			if !*robotSearch && !loaded && !skipDiskIndex {
				fmt.Fprintf(os.Stderr, "Building semantic index (%d issues, %s)...\n", len(docs), embedIdentity.String())
			}
			if !skipDiskIndex && (!loaded || syncStats.Changed()) {
				if err := idx.Save(indexPath); err != nil {
					if *asOf != "" || asOfResolved != "" {
						// Read-only historical repo fallback: keep in-memory index without failing search.
						indexPath = ""
					} else {
						fmt.Fprintf(os.Stderr, "Error saving semantic index: %v\n", err)
						exitCLI(1)
					}
				}
			}

			qvecs, err := embedder.Embed(ctx, []string{*semanticQuery})
			if err != nil || len(qvecs) != 1 {
				if err == nil {
					err = fmt.Errorf("embedder returned %d vectors for query", len(qvecs))
				}
				fmt.Fprintf(os.Stderr, "Error embedding query: %v\n", err)
				exitCLI(1)
			}

			limit := *searchLimit
			if !flag.CommandLine.Changed("search-limit") && *robotMaxResults > 0 {
				limit = *robotMaxResults
			}
			if limit <= 0 {
				limit = 10
			}
			fetchLimit := limit
			if searchCfg.Mode == search.SearchModeHybrid {
				fetchLimit = search.HybridCandidateLimit(limit, len(selectedIssues), *semanticQuery)
			}
			var lexicalBoosts map[string]float64
			if search.IsShortQuery(*semanticQuery) {
				lexicalBoosts = make(map[string]float64)
				for id, doc := range docs {
					if !eligibleIDs[id] {
						continue
					}
					if boost := search.ShortQueryLexicalBoost(*semanticQuery, doc); boost > 0 {
						lexicalBoosts[id] = boost
					}
				}
			}
			results, err := idx.SearchTopKWithOptions(qvecs[0], fetchLimit, search.VectorSearchOptions{
				Eligible: eligibleIDs, ExactID: *semanticQuery, MinScore: minScore, ScoreBoosts: lexicalBoosts,
			})
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error searching index: %v\n", err)
				exitCLI(1)
			}
			exactID := ""
			for _, result := range results {
				if result.ExactIDMatch {
					exactID = result.IssueID
					break
				}
			}
			results = promoteExactSearchResult(exactID, results)
			if searchCfg.Mode != search.SearchModeHybrid && len(results) > limit {
				results = results[:limit]
			}

			issueByID := make(map[string]model.Issue, len(issuesForSearch))
			for _, iss := range issuesForSearch {
				issueByID[iss.ID] = iss
			}
			titleByID := make(map[string]string, len(issuesForSearch))
			for _, iss := range issuesForSearch {
				titleByID[iss.ID] = iss.Title
			}

			var hybridResults []search.HybridScore
			var resolvedPreset search.PresetName
			var resolvedWeights *search.Weights
			var rankingTime *time.Time
			if searchCfg.Mode == search.SearchModeHybrid {
				weights, presetName, err := resolveSearchWeights(searchCfg)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Error: %v\n", err)
					exitCLI(1)
				}
				weights = weights.Normalize()
				weights = search.AdjustWeightsForQuery(weights, *semanticQuery)
				resolvedPreset = presetName
				resolvedWeights = &weights

				referenceTime := robotDispatchContext.ReferenceNow()
				rankingTime = &referenceTime
				metricsLoader := search.NewAnalyzerMetricsLoaderWithReadiness(issuesForSearch, readiness).
					WithCache(analysis.GetGlobalCache()).
					WithNow(referenceTime)
				if *forceFullAnalysis {
					fullCfg := analysis.FullAnalysisConfig()
					metricsLoader = metricsLoader.WithConfig(&fullCfg)
				}
				cache := search.NewMetricsCache(metricsLoader)
				if err := cache.Refresh(); err != nil {
					fmt.Fprintf(os.Stderr, "Error computing hybrid metrics: %v\n", err)
					exitCLI(1)
				}

				scorer := search.NewHybridScorerAt(weights, cache, referenceTime)
				hybridResults, err = buildHybridScores(results, scorer)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Error scoring hybrid results: %v\n", err)
					exitCLI(1)
				}
				hybridResults = promoteExactHybridResult(exactID, hybridResults)
				if len(hybridResults) > limit {
					hybridResults = hybridResults[:limit]
				}
			}

			if *robotSearch {
				out := robotSearchOutput{
					RobotEnvelope: robotDispatchContext.Envelope(),
					IndexDataHash: analysis.ComputeDataHash(issuesForSearch),
					CandidateHash: analysis.ComputeDataHash(selectedIssues),
					RankingTime:   rankingTime,
					MinScore:      minScore,
					Query:         *semanticQuery,
					Provider:      embedIdentity.Provider,
					Model:         embedIdentity.Model,
					Dim:           embedIdentity.Dim,
					Preprocessing: embedIdentity.Preprocessing,
					IndexPath:     indexPath,
					Index:         syncStats,
					Loaded:        loaded,
					Limit:         limit,
					Mode:          searchCfg.Mode,
				}
				if searchCfg.Mode == search.SearchModeHybrid {
					out.Preset = resolvedPreset
					out.Weights = resolvedWeights
				}
				out.RankingHash, err = searchRankingHash(out)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Error: %v\n", err)
					exitCLI(1)
				}
				out.Results = make([]robotSearchResult, 0, max(len(results), len(hybridResults)))
				searchNow := robotDispatchContext.ReferenceNow()
				searchClaimsProven := robotDispatchContext.claimsProven()
				searchNotReadyLabels := resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: robotNotReadyLabels})
				var searchParentsWithOpenChildren map[string]bool
				if searchAn := robotDispatchContext.GraphAnalyzer(); searchAn != nil {
					searchParentsWithOpenChildren = searchAn.ParentsWithOpenChildren()
				}
				hasAnyNotReadyLabel := func(labels, targets []string) bool {
					if len(labels) == 0 || len(targets) == 0 {
						return false
					}
					for _, lbl := range labels {
						nl := strings.ToLower(strings.TrimSpace(lbl))
						if nl == "" {
							continue
						}
						for _, t := range targets {
							if nl == strings.ToLower(strings.TrimSpace(t)) {
								return true
							}
						}
					}
					return false
				}
				buildSearchResult := func(id string, score, textScore float64, comp map[string]float64) robotSearchResult {
					res := robotSearchResult{
						IssueID:         id,
						Score:           score,
						TextScore:       textScore,
						Title:           titleByID[id],
						ComponentScores: comp,
					}
					if iss, ok := issueByID[id]; ok {
						res.Status = string(iss.Status)
						res.Priority = iss.Priority
						res.IssueType = string(iss.IssueType)
						if len(iss.Labels) > 0 {
							res.Labels = append([]string(nil), iss.Labels...)
						}
						res.Assignee = iss.Assignee
						res.SourceRepo = iss.SourceRepo
						res.NotReady = hasAnyNotReadyLabel(iss.Labels, searchNotReadyLabels)
						if readiness != nil {
							res.IsActionable = readiness.Ready(id, searchNow)
							res.Claimable = searchClaimsProven &&
								!res.NotReady &&
								iss.IssueType != model.TypeEpic &&
								strings.TrimSpace(iss.Assignee) == "" &&
								!searchParentsWithOpenChildren[id] &&
								readiness.Claimable(id, searchNow)
						}
						var act model.IssueActions
						if !searchClaimsProven {
							res.Claimable = false
							act = iss.Actions(false)
							act.Claim = nil
							act.UnavailableReason = "source authority is incomplete or stale"
						} else {
							act = iss.Actions(res.Claimable)
							if res.NotReady && (act.UnavailableReason == "" || act.UnavailableReason == "snapshot does not establish claim readiness") {
								act.UnavailableReason = "marked not-ready by label"
							}
						}
						if act.Show != nil || act.Claim != nil || act.UnavailableReason != "" {
							res.Actions = &act
						}
					}
					return res
				}
				if searchCfg.Mode == search.SearchModeHybrid {
					for _, r := range hybridResults {
						out.Results = append(out.Results, buildSearchResult(r.IssueID, r.FinalScore, r.TextScore, r.ComponentScores))
					}
					out.UsageHints = []string{
						"jq '.results[] | {id: .issue_id, status: .status, priority: .priority, score: .score, claimable: .claimable}' - Extract scored metadata",
						"jq '.results[] | select(.claimable) | {id: .issue_id, claim: .actions.claim}' - Claimable search hits",
						"jq '.results[] | {id: .issue_id, components: .component_scores}' - Hybrid breakdown",
						"jq '.index' - Index update stats (added/updated/removed/embedded)",
					}
				} else {
					for _, r := range results {
						out.Results = append(out.Results, buildSearchResult(r.IssueID, r.Score, 0, nil))
					}
					out.UsageHints = []string{
						"jq '.results[] | {id: .issue_id, status: .status, priority: .priority, score: .score, title: .title}' - Extract results",
						"jq '.results[] | select(.claimable) | {id: .issue_id, claim: .actions.claim}' - Claimable search hits",
						"jq '.index' - Index update stats (added/updated/removed/embedded)",
					}
				}

				searchDispatchContext := robotDispatchContext
				searchDispatchContext.SearchOutput = &out
				dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-search", searchDispatchContext)
			}

			// Human-readable output
			fmt.Fprintf(os.Stderr, "Backend: %s\n", embedIdentity.String())
			if indexPath != "" && (!loaded || syncStats.Changed()) {
				fmt.Fprintf(os.Stderr, "Index: +%d ~%d -%d (%d total) → %s\n", syncStats.Added, syncStats.Updated, syncStats.Removed, idx.Size(), indexPath)
			}
			if searchCfg.Mode == search.SearchModeHybrid {
				for _, r := range hybridResults {
					fmt.Printf("%.4f\t%s\t%s\n", r.FinalScore, r.IssueID, titleByID[r.IssueID])
				}
			} else {
				for _, r := range results {
					fmt.Printf("%.4f\t%s\t%s\n", r.Score, r.IssueID, titleByID[r.IssueID])
				}
			}
			exitCLI(0)
		}

		// Handle --pages wizard (bv-10g)
		if *pagesWizard {
			if err := runPagesWizard(beadsPath, robotDispatchContext, activeRecipe, *robotIncludeInactive, *forceFullAnalysis, *robotNotReadyLabels, *noHooks, hookOptions, *diffSince, *workspaceConfig, *repoFilter, *labelScope, *recipeName, asOfResolved, *robotHistoryTimeoutMs); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				exitCLI(1)
			}
			exitCLI(0)
		}

		// Handle --preview-pages (before export since it doesn't need analysis)
		if *previewPages != "" {
			if err := runPreviewServer(*previewPages, !*previewNoLiveReload); err != nil {
				fmt.Fprintf(os.Stderr, "Error starting preview server: %v\n", err)
				exitCLI(1)
			}
			exitCLI(0)
		}

		// Handle --export-pages (bv-73f) with optional --watch-export (bv-55)
		if *exportPages != "" {
			// Define export function for reuse in watch mode
			exportCount := 0
			doExport := func(exportContext RobotContext) error {
				allIssues := exportContext.Issues
				if exportContext.CandidateIDs != nil {
					scopedAll := make([]model.Issue, 0, len(exportContext.CandidateIDs))
					for _, issue := range exportContext.Issues {
						if exportContext.CandidateIDs[issue.ID] {
							scopedAll = append(scopedAll, issue)
						}
					}
					allIssues = scopedAll
				}
				exportCount++
				if exportCount > 1 {
					fmt.Printf("\n[%s] Re-exporting (change #%d)...\n", time.Now().Format("15:04:05"), exportCount-1)
				} else {
					fmt.Println("Exporting static site...")
				}
				fmt.Printf("  → Loading %d issues\n", len(allIssues))

				// Filter closed and tombstone issues if not requested
				exportIssues := allIssues
				if !*pagesIncludeClosed {
					var openIssues []model.Issue
					for _, issue := range allIssues {
						if !issue.Status.IsClosed() && !issue.Status.IsTombstone() {
							openIssues = append(openIssues, issue)
						}
					}
					exportIssues = openIssues
					fmt.Printf("  → Filtering to %d open issues\n", len(exportIssues))
				}

				// Each watch iteration reloads and verifies the same user-supplied
				// digest before executing either phase or writing the bundle.
				exportNow := exportContext.ReferenceNow()
				pagesExecutor, err := hooks.RunHooks(projectDir, hooks.ExportContext{
					ExportPath:   *exportPages,
					ExportFormat: "html",
					IssueCount:   len(exportIssues),
					Timestamp:    exportNow,
				}, *noHooks, hookOptions)
				if err != nil {
					return err
				}
				if pagesExecutor != nil {
					pagesExecutor.SetLogger(func(msg string) {
						fmt.Printf("  → %s\n", msg)
					})
					if err := pagesExecutor.RunPreExport(); err != nil {
						return fmt.Errorf("pre-export hook failed: %w", err)
					}
				}
				bundle, err := export.OpenBundle(*exportPages)
				if err != nil {
					return fmt.Errorf("open export directory: %w", err)
				}
				defer bundle.Close()

				// Build graph and compute stats
				fmt.Println("  → Running graph analysis...")
				analyzer := analysis.NewAnalyzer(exportIssues)
				analyzer.SetNow(exportNow)
				analyzer.SetReadinessScope(exportContext.Readiness, exportContext.CandidateIDs)
				if exportContext.RecipeUnblockIDs != nil {
					analyzer.SetUnblockScope(exportContext.RecipeUnblockIDs)
				}
				var stats *analysis.GraphStats
				if *forceFullAnalysis {
					fullCfg := analysis.FullAnalysisConfig()
					analyzer.SetConfig(&fullCfg)
					stats = analyzer.AnalyzeAsyncWithConfig(context.Background(), fullCfg)
				} else {
					stats = analyzer.AnalyzeAsync(context.Background())
				}
				stats.WaitForPhase2()

				// Compute triage (using bounded git history for staleness parity with --robot-triage)
				fmt.Println("  → Generating triage data...")
				triageHistory, triageHistoryStatus := loadTriageHistoryForContext(exportContext, phaseThreeRobotHandlerConfig{
					HistoryLimit:     historyLimit,
					HistoryTimeoutMs: robotHistoryTimeoutMs,
				})
				exportFeedbackData, exportFeedbackWeights := loadRobotFeedbackForContext(exportContext)
				triageInputIssues := exportIssues
				triageCandidates := exportContext.CandidateIDs
				if (exportContext.ActiveRecipe != nil || exportContext.CandidateIDs != nil) && len(exportIssues) > 0 {
					triageInputIssues = exportContext.GraphIssues()
					triageCandidates = make(map[string]bool, len(exportIssues))
					for _, iss := range exportIssues {
						if exportContext.CandidateIDs == nil || exportContext.CandidateIDs[iss.ID] {
							triageCandidates[iss.ID] = true
						}
					}
				}
				triage := analysis.ComputeTriageWithOptionsAndTime(triageInputIssues, analysis.TriageOptions{
					WaitForPhase2:     true,
					ActionableOnly:    !*robotIncludeInactive,
					Readiness:         exportContext.Readiness,
					CandidateIDs:      triageCandidates,
					UnblockIDs:        exportContext.RecipeUnblockIDs,
					VelocityIssues:    exportContext.VelocityIssues(),
					History:           triageHistory,
					GroupByTrack:      true,
					GroupByLabel:      true,
					ForceFullAnalysis: *forceFullAnalysis,
					NotReadyLabels:    resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: robotNotReadyLabels}),
					Weights:           exportFeedbackWeights,
				}, exportNow)
				triage.Meta.HistoryStatus = triageHistoryStatus
				gateTriageForContext(&triage, exportContext)
				exportContext.ForceFullAnalysis = *forceFullAnalysis
				fullAnalyzer, fullStats := resolveExportFullGraphStats(exportContext, exportIssues, analyzer, stats, *forceFullAnalysis)
				var pagesDriftResult *drift.Result
				if !*pagesIncludeClosed || exportContext.ActiveRecipe != nil || exportContext.CandidateIDs != nil {
					pagesDriftResult = attachDriftAlertsToTriage(&triage, exportContext, fullAnalyzer, fullStats, exportContext.GraphIssues(), *forceFullAnalysis)
				} else {
					pagesDriftResult = attachDriftAlertsToTriage(&triage, exportContext, analyzer, stats, exportIssues, *forceFullAnalysis)
				}

				// Extract all dependencies (blocking + non-blocking such as parent-child, related, discovered-from)
				var deps []*model.Dependency
				for i := range exportIssues {
					issue := &exportIssues[i]
					for _, dep := range issue.Dependencies {
						if dep == nil {
							continue
						}
						deps = append(deps, &model.Dependency{
							IssueID:     issue.ID,
							DependsOnID: dep.DependsOnID,
							Type:        dep.Type,
							CreatedAt:   dep.CreatedAt,
							CreatedBy:   dep.CreatedBy,
						})
					}
				}

				// Create exporter
				issuePointers := make([]*model.Issue, len(exportIssues))
				for i := range exportIssues {
					issuePointers[i] = &exportIssues[i]
				}
				exporter := export.NewSQLiteExporter(issuePointers, deps, stats, &triage)
				exporter.Config.Readiness = exportContext.Readiness
				exporter.Config.ReadinessAt = exportNow
				envelope, err := withEnvelope(exportContext.Envelope(), struct{}{})
				if err != nil {
					return fmt.Errorf("encoding export source authority: %w", err)
				}
				exporter.Config.RobotEnvelope = envelope
				if exportFeedbackData != nil && len(exportFeedbackData.Events) > 0 {
					fb := exportFeedbackData.ToJSON()
					exporter.Config.Feedback = &fb
				}
				if *pagesTitle != "" {
					exporter.Config.Title = *pagesTitle
				}
				if exportContext.AsOfCommit != "" {
					exporter.SetGitHash(exportContext.AsOfCommit)
				} else if commit, _, _ := baseline.GetGitInfo(projectDir); commit != "" {
					exporter.SetGitHash(commit)
				}

				// Precompute optional sprints, hygiene suggestions, labels intelligence, & history artifacts before ExportBundle
				// so beads.sqlite3 and data/meta.json accurately record has_sprints / has_suggestions / has_labels / has_history
				// (preventing 404 fetches in static bundles when absent).
				sprintsJSON, sprintCount, sprintsErr := buildExportSprintsPayload(exportContext, projectDir, exportIssues, fullStats, exportNow)
				if sprintsErr != nil {
					fmt.Printf("  → Warning: failed to build sprints data: %v\n", sprintsErr)
				}
				suggestionsJSON, suggestionCount, suggestionsErr := buildExportSuggestionsPayload(exportContext, exportIssues, exportContext.DataHash, exportNow)
				if suggestionsErr != nil {
					fmt.Printf("  → Warning: failed to build hygiene suggestions: %v\n", suggestionsErr)
				}
				labelsJSON, labelCount, labelsErr := buildExportLabelsPayload(exportContext, exportIssues, fullStats, exportContext.DataHash, exportNow)
				if labelsErr != nil {
					fmt.Printf("  → Warning: failed to build label intelligence: %v\n", labelsErr)
				}
				forecastJSON, forecastETACtx, forecastErr := buildExportForecastPayload(exportContext, exportIssues, fullStats, exportContext.DataHash, *robotIncludeInactive, exportNow)
				if forecastErr != nil {
					fmt.Printf("  → Warning: failed to build forecast data: %v\n", forecastErr)
				}
				var historyJSON []byte
				var historyCommitCount int
				if *pagesIncludeHistory {
					fmt.Println("  → Generating time-travel history data...")
					historyCtx := exportContext
					if len(historyCtx.FullIssues) == 0 {
						historyCtx.FullIssues = exportContext.GraphIssues()
					}
					historyCtx.Issues = exportIssues
					if historyReport, err := generateHistoryForExportContext(historyCtx); err == nil && historyReport != nil {
						if encoded, mErr := json.Marshal(historyReport); mErr == nil {
							historyJSON = encoded
							historyCommitCount = len(historyReport.Commits)
						}
					} else if err != nil {
						fmt.Printf("  → Warning: failed to generate history: %v\n", err)
					}
				}
				var diffJSON []byte
				if *diffSince != "" {
					fmt.Printf("  → Computing changelog diff since %s...\n", *diffSince)
					diffRes, diffErr := computeScopedDiffForCLI(exportContext, *diffSince, projectDir, *workspaceConfig, *repoFilter, *labelScope, *recipeName, exportContext.ActiveRecipe, exportContext.AsOfCommit, *forceFullAnalysis)
					if diffErr != nil {
						return fmt.Errorf("computing diff since %s: %w", *diffSince, diffErr)
					}
					encoded, mErr := buildExportDiffPayload(exportContext, *diffSince, diffRes)
					if mErr != nil {
						return fmt.Errorf("encoding diff data: %w", mErr)
					}
					diffJSON = encoded
				}
				driftJSON := buildExportDriftPayload(exportContext, pagesDriftResult)
				exporter.Config.ETAContext = forecastETACtx

				// Prepare optional WASM scorer assets and optional data/*.json companions BEFORE
				// ExportBundle so beads.sqlite3 and data/meta.json accurately record has_* flags
				// matching what actually landed on disk (P24A-5).
				if err := prepareBundleWasmAssets(bundle, projectDir, *noHooks); err != nil {
					return fmt.Errorf("preparing hybrid wasm assets: %w", err)
				}
				exporter.Config.HasSprints = writeOrPruneBundleCompanion(bundle, "data/sprints.json", sprintCount > 0 && len(sprintsJSON) > 0, sprintsJSON, fmt.Sprintf("sprints.json (%d sprints)", sprintCount), "  → ")
				exporter.Config.HasSuggestions = writeOrPruneBundleCompanion(bundle, "data/suggestions.json", suggestionCount > 0 && len(suggestionsJSON) > 0, suggestionsJSON, fmt.Sprintf("suggestions.json (%d suggestions)", suggestionCount), "  → ")
				exporter.Config.HasLabels = writeOrPruneBundleCompanion(bundle, "data/labels.json", labelCount > 0 && len(labelsJSON) > 0, labelsJSON, fmt.Sprintf("labels.json (%d labels)", labelCount), "  → ")
				exporter.Config.HasForecast = writeOrPruneBundleCompanion(bundle, "data/forecast.json", len(forecastJSON) > 0, forecastJSON, "forecast.json", "  → ")
				exporter.Config.HasHistory = writeOrPruneBundleCompanion(bundle, "data/history.json", len(historyJSON) > 0, historyJSON, fmt.Sprintf("history.json (%d commits)", historyCommitCount), "  → ")
				exporter.Config.HasDiff = writeOrPruneBundleCompanion(bundle, "data/diff.json", len(diffJSON) > 0, diffJSON, fmt.Sprintf("diff.json (since %s)", *diffSince), "  → ")
				driftAlertCount := 0
				if pagesDriftResult != nil {
					driftAlertCount = len(pagesDriftResult.Alerts)
				}
				exporter.Config.HasDrift = writeOrPruneBundleCompanion(bundle, "data/drift.json", len(driftJSON) > 0, driftJSON, fmt.Sprintf("drift.json (%d alerts)", driftAlertCount), "  → ")

				// Export SQLite database
				fmt.Println("  → Writing database and JSON files...")
				if err := exporter.ExportBundle(bundle); err != nil {
					return fmt.Errorf("exporting: %w", err)
				}

				// Generate README.md with project stats (useful for GitHub Pages deployment)
				fmt.Println("  → Generating README.md...")
				if err := generateREADME(bundle, *pagesTitle, "", exportIssues, &triage, stats); err != nil {
					fmt.Printf("  → Warning: failed to generate README: %v\n", err)
				}

				// Bind the offline viewer to the completed data, including history.
				fmt.Println("  → Copying viewer assets...")
				if err := copyViewerAssetsWithSubtitle(bundle, *pagesTitle, *pagesSubtitle, projectDir, *noHooks); err != nil {
					return fmt.Errorf("copying assets: %w", err)
				}
				// Windows holds the directory against renames while open. Release
				// it before approved hooks may move the completed bundle.
				if err := bundle.Close(); err != nil {
					return fmt.Errorf("close export directory: %w", err)
				}

				// Run post-export hooks (bv-qjc.3)
				if pagesExecutor != nil {
					fmt.Println("  → Running post-export hooks...")
					// RunPostExport only returns an error for a hook declared
					// on_error: fail; the bundle is already written, so report the
					// summary and then honour the policy with a failure.
					postErr := pagesExecutor.RunPostExport()

					if len(pagesExecutor.Results()) > 0 {
						fmt.Println("")
						fmt.Println(pagesExecutor.Summary())
					}
					if postErr != nil {
						return fmt.Errorf("post-export hook failed (bundle already written): %w", postErr)
					}
				}

				fmt.Printf("✓ Export complete [%s]\n", time.Now().Format("15:04:05"))
				return nil
			}

			// Initial export
			if err := doExport(robotDispatchContext); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				exitCLI(1)
			}

			// Watch mode (bv-55): monitor .beads/ for changes and auto-regenerate
			if *watchExport {
				fmt.Println("")
				fmt.Println("Watch mode enabled. Monitoring for changes...")

				// Bind watchers to the same load results used by the export. A
				// second discovery pass loses defaults, discovered repositories and
				// redirected worktree trackers, and can watch a stale local copy.
				watchers := make(map[string]*watcher.Watcher)
				mergedChangeCh := make(chan struct{}, 1)
				notifyChange := func() {
					select {
					case mergedChangeCh <- struct{}{}:
					default:
					}
				}
				lastSourcePath := beadsPath
				var watchedWorkspaceConfig []byte
				observedWorkspacePaths := make(map[string][]string)
				syncWatchers := func(ctx RobotContext) (bool, error) {
					var paths []string
					if *workspaceConfig != "" {
						paths = append(paths, *workspaceConfig)
						if data, err := os.ReadFile(*workspaceConfig); err == nil && !bytes.Equal(data, watchedWorkspaceConfig) {
							// Explicit configuration changes define a new discovery
							// scope; paths from the old scope can be released.
							observedWorkspacePaths = make(map[string][]string)
							watchedWorkspaceConfig = data
						}
						if ctx.SourceAuthority != nil {
							for _, source := range ctx.SourceAuthority.Sources {
								if source.Status == "disabled" {
									delete(observedWorkspacePaths, source.RepoPath)
									continue
								}
								sourcePaths := append([]string(nil), source.WatchPaths...)
								if source.Status == "loaded" {
									sourcePaths = append(sourcePaths, source.SourcePath)
								}
								observedWorkspacePaths[source.RepoPath] = sourcePaths
							}
						}
						// Discovery can omit a repository while its issue file or
						// redirect is unavailable. Retain its recovery listeners,
						// never its old rows or authority, until configuration changes.
						for _, sourcePaths := range observedWorkspacePaths {
							paths = append(paths, sourcePaths...)
						}
					} else {
						if ctx.SourcePath != "" {
							lastSourcePath = ctx.SourcePath
						}
						if lastSourcePath != "" {
							paths = append(paths, lastSourcePath)
						}
						if ctx.SourceAuthority != nil {
							for _, source := range ctx.SourceAuthority.Sources {
								paths = append(paths, source.WatchPaths...)
								if source.SourcePath != "" {
									paths = append(paths, source.SourcePath)
								}
							}
						}
					}
					wanted := make(map[string]bool, len(paths))
					for _, path := range paths {
						if path == "" {
							continue
						}
						absolute, err := filepath.Abs(path)
						if err != nil {
							return false, err
						}
						wanted[absolute] = true
					}
					var ordered []string
					for path := range wanted {
						ordered = append(ordered, path)
					}
					sort.Strings(ordered)
					changed := false
					for _, path := range ordered {
						if watchers[path] != nil {
							continue
						}
						w, err := watcher.NewWatcher(path,
							watcher.WithDebounceDuration(500*time.Millisecond),
							watcher.WithOnChange(notifyChange),
							watcher.WithOnError(func(err error) {
								fmt.Printf("  → Watch error: %v\n", err)
								// Unreadable or removed sources change authority too.
								notifyChange()
							}),
						)
						if err != nil {
							return changed, fmt.Errorf("create watcher for %s: %w", path, err)
						}
						if err := w.Start(); err != nil {
							return changed, fmt.Errorf("start watcher for %s: %w", path, err)
						}
						watchers[path] = w
						changed = true
						fmt.Printf("  → Watching: %s\n", path)
					}
					for path, w := range watchers {
						if !wanted[path] {
							w.Stop()
							delete(watchers, path)
							changed = true
						}
					}
					return changed, nil
				}

				// Cleanup all watchers on exit
				defer func() {
					for _, w := range watchers {
						w.Stop()
					}
				}()
				if _, err := syncWatchers(robotDispatchContext); err != nil {
					fmt.Fprintf(os.Stderr, "Error: %v\n", err)
					exitCLI(1)
				}
				fmt.Println("  → Press Ctrl+C to stop")
				fmt.Println("")
				fmt.Println("To preview with auto-refresh, run in another terminal:")
				fmt.Printf("  bv --preview-pages %s\n", *exportPages)

				// Set up signal handling for graceful shutdown
				sigCh := make(chan os.Signal, 1)
				signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
				defer signal.Stop(sigCh)

				// Coalescing watch loop (#159): collapse bursts of file changes
				// into a single export, rate-limit with adaptive backoff, and skip
				// re-exporting when issue content is unchanged. Previously every
				// file write triggered a full site + git-history regeneration,
				// pinning a CPU under an active author.
				reload := func() (RobotContext, error) {
					reloaded := robotDispatchContext
					var tombstoneIDs []string
					var loadErr error
					if *workspaceConfig != "" {
						iss, results, err := workspace.LoadAllFromConfig(context.Background(), *workspaceConfig)
						loadErr = err
						reloaded.Issues, reloaded.SourceAuthority = iss, robotWorkspaceAuthority(results)
						if err != nil {
							reloaded.SourceAuthority.ClaimSafe, reloaded.SourceAuthority.Readiness = false, "provisional"
							if reloaded.SourceAuthority.Loaded > 0 {
								reloaded.SourceAuthority.State = "partial"
							}
							reloaded.SourceAuthority.Error = boundedSourceMessage(err.Error())
						}
						for _, result := range results {
							tombstoneIDs = append(tombstoneIDs, result.TombstoneIDs...)
						}
					} else {
						loaded, err := datasource.LoadIssues(projectDir)
						loadErr = err
						reloaded.Issues = loaded.Issues
						reloaded.SourcePath, reloaded.SourceKind = loaded.Source.Path, string(loaded.Source.Type)
						reloaded.SourceAuthority = newRobotSourceAuthority([]RobotSourceReport{robotSourceFromLoad(loaded, err)})
						tombstoneIDs = loaded.Report.TombstoneIDs
					}
					reloaded.TombstoneIDs = tombstoneIDs
					reloaded.Readiness = model.NewReadinessIndex(issuesWithTombstones(reloaded.Issues, tombstoneIDs))
					if nrLabels := resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: robotNotReadyLabels}); len(nrLabels) > 0 {
						reloaded.Readiness = reloaded.Readiness.WithNotReadyLabels(nrLabels)
					}
					// The previous hash and candidate IDs describe the old source.
					// Scope the fresh rows with the same pipeline as startup below.
					reloaded.DataHash = ""
					return reloaded, loadErr
				}

				const (
					watchSettleMin = 500 * time.Millisecond
					watchSettleMax = 30 * time.Second
				)
				// Seed the fingerprint from the initial export above so the first
				// file change doesn't redundantly re-export identical content.
				settle := watchSettleMin
				lastHash := issuesFingerprint(issues)
				lastAuthorityHash := robotAuthorityHash(robotDispatchContext.SourceAuthority)
				var settleTimer *time.Timer
				var settleC <-chan time.Time
				armSettle := func() {
					if settleTimer == nil {
						settleTimer = time.NewTimer(settle)
						settleC = settleTimer.C
						return
					}
					if !settleTimer.Stop() {
						select {
						case <-settleTimer.C:
						default:
						}
					}
					settleTimer.Reset(settle)
					settleC = settleTimer.C
				}
				// Recheck once after watchers attach: a source may have changed
				// while the initial bundle was being written, before events were
				// observable. The content/authority hashes skip an unchanged export.
				armSettle()

				for {
					select {
					case <-mergedChangeCh:
						// (Re)arm the settle timer; further changes within the
						// quiet window coalesce into the same export.
						armSettle()
					case <-settleC:
						settleC = nil
						freshContext, err := reload()
						if err != nil {
							fmt.Printf("  → Error reloading issues: %v\n", err)
						}
						watchSetChanged, watchErr := syncWatchers(freshContext)
						if watchErr != nil {
							fmt.Printf("  → Watch setup error: %v\n", watchErr)
						}
						if watchSetChanged {
							// Recheck after attaching a new route so a write between
							// loading its data and starting its watcher is not lost.
							armSettle()
						}
						freshContext, err = scopeLoadedIssues(freshContext, activeRecipe)
						if err != nil {
							fmt.Printf("  → Error applying export scope: %v\n", err)
							continue
						}
						// Skip the (expensive) export when nothing meaningful
						// changed — a file can be rewritten with identical content.
						h := issuesFingerprint(freshContext.Issues)
						authorityHash := robotAuthorityHash(freshContext.SourceAuthority)
						if h == lastHash && authorityHash == lastAuthorityHash {
							settle = watchSettleMin
							continue
						}
						start := time.Now()
						if err := doExport(freshContext); err != nil {
							fmt.Printf("  → Export error: %v\n", err)
							continue
						}
						lastHash = h
						lastAuthorityHash = authorityHash
						// Adaptive backoff: widen the coalescing window to ~2× the
						// export cost (capped) so sustained churn can't thrash the
						// CPU; cheap exports stay near the floor for responsiveness.
						settle = 2 * time.Since(start)
						if settle < watchSettleMin {
							settle = watchSettleMin
						}
						if settle > watchSettleMax {
							settle = watchSettleMax
						}
					case <-sigCh:
						fmt.Println("\nStopping watch mode...")
						exitCLI(0)
					}
				}
			}

			fmt.Println("")
			fmt.Printf("✓ Static site exported to: %s\n", *exportPages)
			fmt.Println("")
			fmt.Println("To preview locally:")
			fmt.Printf("  bv --preview-pages %s\n", *exportPages)
			fmt.Println("")
			fmt.Println("Or open in browser:")
			fmt.Printf("  open %s/index.html\n", *exportPages)
			exitCLI(0)
		}

		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-label-health", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-label-flow", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-label-attention", robotDispatchContext)

		// Handle --robot-label-health
		// Handle --robot-label-flow (can be used stand-alone to avoid full health computation)
		// Handle --robot-label-attention (bv-121)
		// Handle --robot-graph (bv-136)
		dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-graph", robotDispatchContext)

		// Handle --export-graph (bv-94) - PNG/SVG/HTML export
		if *exportGraph != "" || flag.CommandLine.Changed("export-graph") {
			if strings.TrimSpace(*exportGraph) == "" {
				*exportGraph = "html"
			}
			// scopeLoadedIssues already selected --label with 1-hop dependency
			// context and CandidateIDs; re-filtering by label here would erase
			// boundary blocker edges.
			exportIssues := issues

			if len(exportIssues) == 0 || (robotDispatchContext.CandidateIDs != nil && len(robotDispatchContext.CandidateIDs) == 0) {
				fmt.Fprintf(os.Stderr, "No issues to export (check filters)\n")
				exitCLI(1)
			}

			// Get project name from canonical project directory
			projectName := "project"
			if projectDir != "" {
				projectName = filepath.Base(projectDir)
			}

			graphFormatName := strings.TrimPrefix(strings.ToLower(filepath.Ext(*exportGraph)), ".")
			graphExportNow := robotDispatchContext.ReferenceNow()
			shortGraphHash := strings.TrimSpace(asOfResolved)
			if len(shortGraphHash) > 8 {
				shortGraphHash = shortGraphHash[:8]
			}
			resolvedGraphExportPath := *exportGraph
			if *exportGraph == "html" || *exportGraph == "interactive" {
				graphFormatName = "html"
				resolvedGraphExportPath = export.GenerateInteractiveGraphFilenameWithOpts(projectName, graphExportNow, projectDir, shortGraphHash)
			} else if graphFormatName == "" {
				graphFormatName = "svg"
				resolvedGraphExportPath = *exportGraph + ".svg"
			}
			// P23-3: Validate --diff-since target format and precompute diff BEFORE running pre-export hooks
			// so invalid refs or unsupported static snapshot formats (.svg/.png) fail cleanly without side effects.
			var graphDiff *analysis.SnapshotDiff
			if *diffSince != "" {
				if graphFormatName != "html" {
					fmt.Fprintf(os.Stderr, "Error: --diff-since is only supported for interactive HTML --export-graph targets (.html), not %q\n", graphFormatName)
					exitCLI(1)
				}
				diffRes, diffErr := computeScopedDiffForCLI(robotDispatchContext, *diffSince, projectDir, *workspaceConfig, *repoFilter, *labelScope, *recipeName, recipeForScope, asOfResolved, *forceFullAnalysis)
				if diffErr != nil {
					fmt.Fprintf(os.Stderr, "Error computing diff since %s: %v\n", *diffSince, diffErr)
					exitCLI(1)
				}
				graphDiff = diffRes.Diff
			}
			graphHookExecutor, hookErr := hooks.RunHooks(projectDir, hooks.ExportContext{
				ExportPath:   resolvedGraphExportPath,
				ExportFormat: graphFormatName,
				IssueCount:   len(exportIssues),
				Timestamp:    graphExportNow,
			}, *noHooks, hookOptions)
			if hookErr != nil {
				return hookErr
			}
			if graphHookExecutor != nil {
				graphHookExecutor.SetLogger(func(msg string) {
					fmt.Printf("  → %s\n", msg)
				})
				if err := graphHookExecutor.RunPreExport(); err != nil {
					return fmt.Errorf("pre-export hook failed: %w", err)
				}
			}
			runGraphPostHooks := func(writtenPath string) {
				if graphHookExecutor == nil {
					return
				}
				postErr := graphHookExecutor.RunPostExport()
				if len(graphHookExecutor.Results()) > 0 {
					fmt.Println(graphHookExecutor.Summary())
				}
				if postErr != nil {
					fmt.Fprintf(os.Stderr, "Error: %v (export written to %s)\n", postErr, writtenPath)
					exitCLI(1)
				}
			}

			analyzer := analysis.NewAnalyzer(exportIssues)
			analyzer.SetNow(graphExportNow)
			analyzer.SetReadinessScope(robotDispatchContext.Readiness, robotDispatchContext.CandidateIDs)
			if robotDispatchContext.RecipeUnblockIDs != nil {
				analyzer.SetUnblockScope(robotDispatchContext.RecipeUnblockIDs)
			}
			if *forceFullAnalysis {
				cfg := analysis.FullAnalysisConfig()
				analyzer.SetConfig(&cfg)
			}
			stats := analyzer.Analyze()

			// Check if HTML export requested (interactive graph)
			if strings.HasSuffix(strings.ToLower(*exportGraph), ".html") || *exportGraph == "html" || *exportGraph == "interactive" {
				title := *graphTitle
				if title == "" {
					title = projectName
				}

				var historyReport *correlation.HistoryReport
				graphBeadsDir := ""
				if projectDir != "" {
					graphBeadsDir, _ = loader.GetBeadsDir(projectDir)
				}
				if (projectDir != "" && correlation.ValidateRepositoryWithBeadsDir(projectDir, graphBeadsDir) == nil) || robotDispatchContext.SourceKind == "workspace" {
					correlation.SetDiskCacheEnabled(true)
					historyCtx := robotDispatchContext
					historyCtx.Issues = exportIssues
					graphHistLimit := timeTravelCommitLimit
					if *historyLimit > 0 {
						graphHistLimit = *historyLimit
					}
					if report, err := generateCorrelationReportForContext(historyCtx, projectDir, correlation.CorrelatorOptions{Limit: graphHistLimit, Revision: robotDispatchContext.AsOfCommit}); err == nil {
						historyReport = report
					}
				}

				// Compute triage for the graph export
				_, graphFeedbackWeights := loadRobotFeedbackForContext(robotDispatchContext)
				triageOpts := analysis.TriageOptions{
					WaitForPhase2:     true,
					ActionableOnly:    !*robotIncludeInactive,
					Readiness:         robotDispatchContext.Readiness,
					CandidateIDs:      robotDispatchContext.CandidateIDs,
					UnblockIDs:        robotDispatchContext.RecipeUnblockIDs,
					VelocityIssues:    robotDispatchContext.VelocityIssues(),
					History:           historyReport,
					ForceFullAnalysis: *forceFullAnalysis,
					NotReadyLabels:    resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: robotNotReadyLabels}),
					Weights:           graphFeedbackWeights,
				}
				triage := analysis.ComputeTriageWithOptionsAndTime(robotDispatchContext.GraphIssues(), triageOpts, graphExportNow)
				gateTriageForContext(&triage, robotDispatchContext)
				if robotDispatchContext.ActiveRecipe == nil && robotDispatchContext.CandidateIDs == nil {
					attachDriftAlertsToTriage(&triage, robotDispatchContext, analyzer, &stats, exportIssues, *forceFullAnalysis)
				} else {
					attachDriftAlertsToTriage(&triage, robotDispatchContext, nil, nil, robotDispatchContext.GraphIssues(), *forceFullAnalysis)
				}
				envelope, err := withEnvelope(robotDispatchContext.Envelope(), struct{}{})
				if err != nil {
					fmt.Fprintf(os.Stderr, "Error encoding graph source authority: %v\n", err)
					exitCLI(1)
				}

				// W42-1: Compute scoped hygiene suggestions for standalone interactive graph HTML.
				var graphSuggestions []analysis.Suggestion
				if len(exportIssues) > 0 {
					visGraphIDs := make(map[string]bool, len(exportIssues))
					for _, iss := range exportIssues {
						visGraphIDs[iss.ID] = true
					}
					sugCfg := analysis.DefaultSuggestAllConfig()
					sugCfg.MinConfidence = 0.6
					sugCfg.MaxSuggestions = 20
					sugCfg.CandidateIDs = visGraphIDs
					if sugSet := analysis.GenerateAllSuggestionsAt(robotDispatchContext.GraphIssues(), sugCfg, dataHash, graphExportNow); len(sugSet.Suggestions) > 0 {
						stripSug := !robotDispatchContext.claimsProven() || robotDispatchContext.AsOf != "" || robotDispatchContext.AsOfCommit != ""
						for _, sug := range sugSet.Suggestions {
							if !visGraphIDs[sug.TargetBead] || (sug.RelatedBead != "" && !visGraphIDs[sug.RelatedBead]) {
								continue
							}
							if stripSug {
								sug = sug.WithAction(nil)
							}
							graphSuggestions = append(graphSuggestions, sug)
						}
					}
				}

				opts := export.InteractiveGraphOptions{
					Issues:            exportIssues,
					VelocityIssues:    robotDispatchContext.VelocityIssues(),
					Stats:             &stats,
					Readiness:         robotDispatchContext.Readiness,
					CandidateIDs:      robotDispatchContext.CandidateIDs,
					UnblockIDs:        robotDispatchContext.RecipeUnblockIDs,
					Weights:           graphFeedbackWeights,
					IncludeInactive:   *robotIncludeInactive,
					ForceFullAnalysis: *forceFullAnalysis,
					Triage:            &triage,
					Suggestions:       graphSuggestions,
					History:           historyReport,
					Diff:              graphDiff,
					DiffSince:         *diffSince,
					Title:             title,
					DataHash:          dataHash,
					Path:              resolvedGraphExportPath,
					ProjectName:       projectName,
					ExportedAt:        graphExportNow,
					GitHash:           asOfResolved,
					WorkDir:           projectDir,
					RobotEnvelope:     envelope,
				}
				outputPath, err := export.GenerateInteractiveGraphHTML(opts)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Error exporting interactive graph: %v\n", err)
					exitCLI(1)
				}
				runGraphPostHooks(outputPath)
				fmt.Printf("✓ Interactive graph exported to %s (%d nodes, %d edges)\n", outputPath, len(exportIssues), stats.EdgeCount)
				exitCLI(0)
			}

			// Static PNG/SVG export (use .html for better interactive graphs)
			opts := export.GraphSnapshotOptions{
				Path:      resolvedGraphExportPath,
				Title:     *graphTitle,
				Preset:    *graphPreset,
				Issues:    exportIssues,
				Stats:     &stats,
				Readiness: robotDispatchContext.Readiness,
				DataHash:  dataHash,
			}

			err := export.SaveGraphSnapshot(opts)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error exporting graph snapshot: %v\n", err)
				exitCLI(1)
			}
			runGraphPostHooks(resolvedGraphExportPath)

			fmt.Printf("✓ Graph exported to %s (%d nodes) - tip: use .html for interactive graphs\n", resolvedGraphExportPath, len(exportIssues))
			exitCLI(0)
		}

		// Handle --robot-alerts (drift + proactive)
		dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-alerts", robotDispatchContext)

		// Handle --robot-suggest (bv-180)
		dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-suggest", robotDispatchContext)

		// Handle --profile-startup
		if *profileStartup {
			profileSourcePath := robotDispatchContext.SourcePath
			if profileSourcePath == "" {
				profileSourcePath = beadsPath
			}
			if err := runProfileStartupWithSource(issues, profileSourcePath, loadDuration, *profileJSON, *forceFullAnalysis); err != nil {
				fmt.Fprintf(os.Stderr, "Error encoding profile: %v\n", err)
				exitCLI(1)
			}
			exitCLI(0)
		}

		// Handle --save-baseline
		if flag.CommandLine.Changed("save-baseline") {
			if *asOf != "" {
				fmt.Fprintln(os.Stderr, "Error: --save-baseline cannot be combined with --as-of (historical snapshots are read-only)")
				exitCLI(1)
			}
			baselineIssues := robotDispatchContext.GraphIssues()
			analyzer := robotDispatchContext.GraphAnalyzer()
			if *forceFullAnalysis {
				cfg := analysis.FullAnalysisConfig()
				analyzer.SetConfig(&cfg)
			}
			stats := analyzer.Analyze()

			// Compute dependency-aware status counts from candidate issues
			partition := analyzer.CountStatusPartition()
			openCount := 0
			for _, issue := range baselineIssues {
				if !analyzer.IsCandidate(issue.ID) {
					continue
				}
				if issue.Status == model.StatusOpen || issue.Status == model.StatusInProgress {
					openCount++
				}
			}

			// Get cycles (method returns a copy)
			cycles := filterCyclesForCandidates(stats.Cycles(), robotDispatchContext.CandidateIDs)
			scopedNodes, scopedEdges, scopedDensity := scopedGraphTotalsForCLI(baselineIssues, &stats, robotDispatchContext.CandidateIDs)

			// Build GraphStats from analysis
			graphStats := baseline.GraphStats{
				NodeCount:       scopedNodes,
				EdgeCount:       scopedEdges,
				Density:         scopedDensity,
				OpenCount:       openCount,
				ClosedCount:     partition.Closed,
				BlockedCount:    partition.Blocked,
				CycleCount:      len(cycles),
				ActionableCount: partition.Actionable,
			}

			// Build TopMetrics from analysis (top 10 for each)
			// Methods return copies of the maps
			topMetrics := baseline.TopMetrics{
				PageRank:     buildScopedMetricItems(stats.PageRank(), 10, robotDispatchContext.CandidateIDs),
				Betweenness:  buildScopedMetricItems(stats.ActiveBetweenness(), 10, robotDispatchContext.CandidateIDs),
				CriticalPath: buildScopedMetricItems(stats.CriticalPathScore(), 10, robotDispatchContext.CandidateIDs),
				Hubs:         buildScopedMetricItems(stats.Hubs(), 10, robotDispatchContext.CandidateIDs),
				Authorities:  buildScopedMetricItems(stats.Authorities(), 10, robotDispatchContext.CandidateIDs),
			}

			bl := baseline.NewForDir(projectDir, graphStats, topMetrics, cycles, *saveBaseline)
			bl.Scope = baselineScopeForContext(robotDispatchContext)

			if err := bl.Save(baselinePath); err != nil {
				fmt.Fprintf(os.Stderr, "Error saving baseline: %v\n", err)
				exitCLI(1)
			}

			fmt.Printf("Baseline saved to %s\n", baselinePath)
			fmt.Print(bl.Summary())
			exitCLI(0)
		}

		// Handle --check-drift
		if *checkDrift {
			if *robotDriftCheck || envRobot || flag.CommandLine.Changed("format") || structuredFormatRequested {
				*robotDriftCheck = true
				dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-drift", robotDispatchContext)
			}
			if !baseline.Exists(baselinePath) {
				fmt.Fprintln(os.Stderr, "Error: No baseline found.")
				fmt.Fprintln(os.Stderr, "Create one with: bv --save-baseline \"description\"")
				exitCLI(1)
			}

			bl, err := baseline.Load(baselinePath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error loading baseline: %v\n", err)
				exitCLI(1)
			}

			// Run analysis on current issues. Use one captured instant throughout
			// the snapshot and drift calculation so SOURCE_DATE_EPOCH controls
			// nested scoring values as well as the output envelope.
			driftNow := robotDispatchContext.ReferenceNow()
			driftIssues := robotDispatchContext.GraphIssues()
			analyzer := robotDispatchContext.GraphAnalyzer()
			analyzer.SetNow(driftNow)
			if *forceFullAnalysis {
				cfg := analysis.FullAnalysisConfig()
				analyzer.SetConfig(&cfg)
			}
			stats := analyzer.Analyze()

			partition := analyzer.CountStatusPartition()
			openCount := 0
			for _, issue := range driftIssues {
				if !analyzer.IsCandidate(issue.ID) {
					continue
				}
				if issue.Status == model.StatusOpen || issue.Status == model.StatusInProgress {
					openCount++
				}
			}
			cycles := filterCyclesForCandidates(stats.Cycles(), robotDispatchContext.CandidateIDs)
			scopedNodes, scopedEdges, scopedDensity := scopedGraphTotalsForCLI(driftIssues, &stats, robotDispatchContext.CandidateIDs)

			// Build current snapshot as baseline for comparison
			currentStats := baseline.GraphStats{
				NodeCount:       scopedNodes,
				EdgeCount:       scopedEdges,
				Density:         scopedDensity,
				OpenCount:       openCount,
				ClosedCount:     partition.Closed,
				BlockedCount:    partition.Blocked,
				CycleCount:      len(cycles),
				ActionableCount: partition.Actionable,
			}
			currentMetrics := baseline.TopMetrics{
				PageRank:     buildScopedMetricItems(stats.PageRank(), 10, robotDispatchContext.CandidateIDs),
				Betweenness:  buildScopedMetricItems(stats.ActiveBetweenness(), 10, robotDispatchContext.CandidateIDs),
				CriticalPath: buildScopedMetricItems(stats.CriticalPathScore(), 10, robotDispatchContext.CandidateIDs),
				Hubs:         buildScopedMetricItems(stats.Hubs(), 10, robotDispatchContext.CandidateIDs),
				Authorities:  buildScopedMetricItems(stats.Authorities(), 10, robotDispatchContext.CandidateIDs),
			}
			current := baseline.NewForDir(projectDir, currentStats, currentMetrics, cycles, "current")
			current.Scope = baselineScopeForContext(robotDispatchContext)

			// Load drift config and run calculator
			driftConfig, err := drift.LoadConfig(projectDir)
			if err != nil {
				if !envRobot {
					fmt.Fprintf(os.Stderr, "Warning: Error loading drift config: %v\n", err)
				}
				driftConfig = drift.DefaultConfig()
			}

			calc := drift.NewCalculator(bl, current, driftConfig)
			calc.SetNow(driftNow)
			calc.SetIssues(driftIssues)
			_ = calc.ReuseAnalyzer(analyzer)
			attachSourceDiffsForContext(calc, robotDispatchContext, driftConfig.SourceDriftMaxAlerts)
			result := calc.Calculate()
			if !baselineMatchesContext(bl, robotDispatchContext) {
				result.SkippedChecks = append(result.SkippedChecks, drift.SkippedCheck{
					Type:   drift.AlertType("baseline_scope_mismatch"),
					Reason: "saved baseline scope does not match active CLI scope; aggregate baseline deltas skipped",
				})
			}
			if strings.TrimSpace(*alertSeverity) != "" || strings.TrimSpace(*alertType) != "" || strings.TrimSpace(*alertLabel) != "" || *robotMaxResults > 0 {
				filtered := result.Alerts[:0]
				for _, alert := range result.Alerts {
					if strings.TrimSpace(*alertSeverity) != "" && string(alert.Severity) != strings.TrimSpace(*alertSeverity) {
						continue
					}
					if strings.TrimSpace(*alertType) != "" && string(alert.Type) != strings.TrimSpace(*alertType) {
						continue
					}
					if strings.TrimSpace(*alertLabel) != "" {
						want := strings.ToLower(strings.TrimSpace(*alertLabel))
						found := false
						for _, label := range alert.Labels {
							if strings.ToLower(label) == want {
								found = true
								break
							}
						}
						if !found && alert.Label != "" && strings.ToLower(alert.Label) == want {
							found = true
						}
						if !found {
							for _, detail := range alert.Details {
								if strings.Contains(strings.ToLower(detail), want) {
									found = true
									break
								}
							}
						}
						if !found {
							continue
						}
					}
					filtered = append(filtered, alert)
				}
				if *robotMaxResults > 0 && len(filtered) > *robotMaxResults {
					filtered = filtered[:*robotMaxResults]
				}
				result.Alerts = filtered
				result.CriticalCount, result.WarningCount, result.InfoCount = 0, 0, 0
				for _, a := range filtered {
					switch a.Severity {
					case drift.SeverityCritical:
						result.CriticalCount++
					case drift.SeverityWarning:
						result.WarningCount++
					case drift.SeverityInfo:
						result.InfoCount++
					}
				}
				result.HasDrift = result.CriticalCount > 0 || result.WarningCount > 0
			}

			// Human-readable output
			fmt.Print(result.Summary())

			exitCLI(result.ExitCode())
		}

		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-insights", robotDispatchContext)

		dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-plan", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-priority", robotDispatchContext)

		// Handle --emit-script flag (bv-89, bv-apal.23): runs before robot-triage
		// dispatch so both `bv --emit-script` and `bv --robot-triage --emit-script`
		// emit the executable shell script instead of exiting early with JSON.
		if *emitScript {
			_, scriptFeedbackWeights := loadRobotFeedbackForContext(robotDispatchContext)
			scriptHistory, scriptHistoryStatus := loadTriageHistoryForContext(robotDispatchContext, phaseThreeRobotHandlerConfig{
				HistoryLimit:     historyLimit,
				HistoryTimeoutMs: robotHistoryTimeoutMs,
			})
			scriptNow := robotDispatchContext.ReferenceNow()
			triage := analysis.ComputeTriageWithOptionsAndTime(robotDispatchContext.GraphIssues(), analysis.TriageOptions{
				WaitForPhase2:     true,
				ActionableOnly:    !*robotIncludeInactive,
				Readiness:         readiness,
				CandidateIDs:      candidateIDs,
				UnblockIDs:        robotDispatchContext.RecipeUnblockIDs,
				VelocityIssues:    robotDispatchContext.VelocityIssues(),
				History:           scriptHistory,
				ForceFullAnalysis: *forceFullAnalysis,
				NotReadyLabels:    resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: robotNotReadyLabels}),
				Weights:           scriptFeedbackWeights,
			}, scriptNow)
			triage.Meta.HistoryStatus = scriptHistoryStatus
			gateTriageForContext(&triage, robotDispatchContext)

			// Determine script limit
			limit := *scriptLimit
			if !flag.CommandLine.Changed("script-limit") && *robotMaxResults > 0 {
				limit = *robotMaxResults
			}
			if limit <= 0 {
				limit = 5
			}

			// Collect top recommendations
			recs := triage.Recommendations
			if len(recs) > limit {
				recs = recs[:limit]
			}

			// Build script header with hash/config
			var sb strings.Builder
			switch *scriptFormat {
			case "fish":
				sb.WriteString("#!/usr/bin/env fish\n")
			case "zsh":
				sb.WriteString("#!/usr/bin/env zsh\n")
			default:
				sb.WriteString("#!/usr/bin/env bash\n")
				sb.WriteString("set -euo pipefail\n")
			}

			sb.WriteString(fmt.Sprintf("# Generated by bv --emit-script at %s\n", scriptNow.Format(time.RFC3339)))
			sb.WriteString(fmt.Sprintf("# Data hash: %s\n", dataHash))
			authorityJSON, err := json.Marshal(sourceAuthority)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error encoding script source authority: %v\n", err)
				exitCLI(1)
			}
			sb.WriteString(fmt.Sprintf("# Source authority: %s\n", authorityJSON))
			if *robotIncludeInactive {
				sb.WriteString(fmt.Sprintf("# Top %d recommendations from %d items (including inactive diagnostics)\n", len(recs), len(triage.Recommendations)))
			} else {
				sb.WriteString(fmt.Sprintf("# Top %d recommendations from %d actionable items\n", len(recs), len(triage.Recommendations)))
			}
			sb.WriteString("#\n")
			sb.WriteString("# Usage: source this script or run it directly\n")
			sb.WriteString("# Commands show recommendations; claim comments appear only for proven candidates\n")
			sb.WriteString("#\n\n")

			if len(recs) == 0 {
				sb.WriteString("echo 'No actionable recommendations available'\n")
				sb.WriteString("exit 0\n")
			} else {
				// Generate commands for each recommendation
				for i, rec := range recs {
					sb.WriteString(fmt.Sprintf("# %d. %s (score: %.3f)\n", i+1, strings.NewReplacer("\n", " ", "\r", " ").Replace(rec.ID+": "+rec.Title), rec.Score))
					if len(rec.Reasons) > 0 {
						sb.WriteString(fmt.Sprintf("#    Reason: %s\n", strings.NewReplacer("\n", " ", "\r", " ").Replace(rec.Reasons[0])))
					}
					if len(rec.UnblocksIDs) > 0 {
						sb.WriteString(fmt.Sprintf("#    Unblocks: %d downstream items\n", len(rec.UnblocksIDs)))
					}
					if !rec.Claimable {
						sb.WriteString(fmt.Sprintf("#    Inactive / non-claimable: %s\n", strings.NewReplacer("\n", " ", "\r", " ").Replace(rec.Action)))
					}

					// Claim command
					if rec.Claimable && rec.Actions.Claim != nil {
						sb.WriteString("# To claim: " + strings.ReplaceAll(rec.Actions.Claim.Shell, "\n", "\n# ") + "\n")
					}
					// Show command (commented out for inactive items so running the script focuses on ready work unless inspected)
					if rec.Actions.Show != nil {
						if rec.Claimable {
							sb.WriteString(rec.Actions.Show.Shell + "\n")
						} else {
							sb.WriteString("# " + strings.ReplaceAll(rec.Actions.Show.Shell, "\n", "\n# ") + "\n")
						}
					} else {
						sb.WriteString("# No verified live tracker route\n")
					}
					sb.WriteString("\n")
				}

				// Add summary section
				sb.WriteString("# === Quick Actions ===\n")
				sb.WriteString("# To claim the top pick:\n")
				for _, rec := range recs {
					if rec.Claimable && rec.Actions.Claim != nil {
						sb.WriteString("# " + strings.ReplaceAll(rec.Actions.Claim.Shell, "\n", "\n# ") + "\n")
						break
					}
				}
				sb.WriteString("#\n")
				sb.WriteString("# To claim all listed items (uncomment to enable):\n")
				for _, rec := range recs {
					if rec.Claimable && rec.Actions.Claim != nil {
						sb.WriteString("# " + strings.ReplaceAll(rec.Actions.Claim.Shell, "\n", "\n# ") + "\n")
					}
				}
			}

			fmt.Print(sb.String())
			exitCLI(0)
		}

		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-next", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-triage", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-triage-by-track", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-triage-by-label", robotDispatchContext)

		// Handle --priority-brief flag (bv-96)
		if *priorityBrief != "" {
			briefNow := robotDispatchContext.ReferenceNow()
			briefHookExecutor, hookErr := hooks.RunHooks(projectDir, hooks.ExportContext{
				ExportPath:   *priorityBrief,
				ExportFormat: "markdown",
				IssueCount:   len(issues),
				Timestamp:    briefNow,
			}, *noHooks, hookOptions)
			if hookErr != nil {
				return hookErr
			}
			if briefHookExecutor != nil {
				briefHookExecutor.SetLogger(func(msg string) {
					fmt.Printf("  → %s\n", msg)
				})
				if err := briefHookExecutor.RunPreExport(); err != nil {
					return fmt.Errorf("pre-export hook failed: %w", err)
				}
			}
			fmt.Printf("Generating priority brief to %s...\n", *priorityBrief)
			_, briefFeedbackWeights := loadRobotFeedbackForContext(robotDispatchContext)
			briefHistory, briefHistoryStatus := loadTriageHistoryForContext(robotDispatchContext, phaseThreeRobotHandlerConfig{
				HistoryLimit:     historyLimit,
				HistoryTimeoutMs: robotHistoryTimeoutMs,
			})
			triage := analysis.ComputeTriageWithOptionsAndTime(robotDispatchContext.GraphIssues(), analysis.TriageOptions{
				WaitForPhase2:     true,
				ActionableOnly:    !*robotIncludeInactive,
				Readiness:         readiness,
				CandidateIDs:      candidateIDs,
				UnblockIDs:        robotDispatchContext.RecipeUnblockIDs,
				VelocityIssues:    robotDispatchContext.VelocityIssues(),
				History:           briefHistory,
				ForceFullAnalysis: *forceFullAnalysis,
				NotReadyLabels:    resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: robotNotReadyLabels}),
				Weights:           briefFeedbackWeights,
			}, briefNow)
			triage.Meta.HistoryStatus = briefHistoryStatus
			gateTriageForContext(&triage, robotDispatchContext)
			briefDriftResult := attachDriftAlertsToTriage(&triage, robotDispatchContext, nil, nil, robotDispatchContext.GraphIssues(), *forceFullAnalysis)

			// Marshal triage to JSON for the export function
			triageJSON, err := json.Marshal(triage)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error marshaling triage data: %v\n", err)
				exitCLI(1)
			}

			// Generate the brief
			config := export.DefaultPriorityBriefConfig()
			config.DataHash = dataHash
			if *robotMaxResults > 0 {
				config.MaxRecommendations = *robotMaxResults
				if *robotMaxResults < config.MaxQuickWins {
					config.MaxQuickWins = *robotMaxResults
				}
				if *robotMaxResults < config.MaxBlockers {
					config.MaxBlockers = *robotMaxResults
				}
			}
			populatePriorityBriefExecutiveData(&config, robotDispatchContext, projectDir, briefDriftResult, briefFeedbackWeights, *robotIncludeInactive, *forceFullAnalysis, *robotMaxResults, briefNow)
			if *diffSince != "" {
				diffRes, diffErr := computeScopedDiffForCLI(robotDispatchContext, *diffSince, projectDir, *workspaceConfig, *repoFilter, *labelScope, *recipeName, recipeForScope, asOfResolved, *forceFullAnalysis)
				if diffErr != nil {
					fmt.Fprintf(os.Stderr, "Error computing diff since %s: %v\n", *diffSince, diffErr)
					exitCLI(1)
				}
				config.Diff = diffRes.Diff
				config.DiffSince = *diffSince
			}
			brief, err := export.GeneratePriorityBriefFromTriageJSON(triageJSON, config)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error generating priority brief: %v\n", err)
				exitCLI(1)
			}
			if !robotDispatchContext.claimsProven() {
				brief = "> Readiness is provisional because source data is incomplete or stale. Restore the affected sources before claiming work.\n\n" + brief
			}

			// Write to file safely via os.Root confinement
			if err := export.SafeWriteOutput(*priorityBrief, []byte(brief), 0644); err != nil {
				fmt.Fprintf(os.Stderr, "Error writing priority brief: %v\n", err)
				exitCLI(1)
			}
			if briefHookExecutor != nil {
				postErr := briefHookExecutor.RunPostExport()
				if len(briefHookExecutor.Results()) > 0 {
					fmt.Println(briefHookExecutor.Summary())
				}
				if postErr != nil {
					fmt.Fprintf(os.Stderr, "Error: %v (export written to %s)\n", postErr, *priorityBrief)
					exitCLI(1)
				}
			}

			fmt.Printf("Done! Priority brief saved to %s\n", *priorityBrief)
			exitCLI(0)
		}

		// Handle --agent-brief flag (bv-131)
		if *agentBrief != "" {
			if st, lErr := os.Lstat(filepath.Clean(*agentBrief)); lErr == nil && st.Mode()&os.ModeSymlink != 0 {
				fmt.Fprintf(os.Stderr, "Error creating directory: refusing symlink output directory %s\n", *agentBrief)
				exitCLI(1)
			}
			agentBriefNow := robotDispatchContext.ReferenceNow()
			agentHookExecutor, hookErr := hooks.RunHooks(projectDir, hooks.ExportContext{
				ExportPath:   *agentBrief,
				ExportFormat: "bundle",
				IssueCount:   len(issues),
				Timestamp:    agentBriefNow,
			}, *noHooks, hookOptions)
			if hookErr != nil {
				return hookErr
			}
			if agentHookExecutor != nil {
				agentHookExecutor.SetLogger(func(msg string) {
					fmt.Printf("  → %s\n", msg)
				})
				if err := agentHookExecutor.RunPreExport(); err != nil {
					return fmt.Errorf("pre-export hook failed: %w", err)
				}
			}
			// P21-5: Validate and precompute --diff-since BEFORE creating the output directory
			// or writing any partial files so invalid refs fail atomically.
			var agentDiffRes *cliScopedDiffResult
			var agentDiffJSON []byte
			if *diffSince != "" {
				var diffErr error
				agentDiffRes, diffErr = computeScopedDiffForCLI(robotDispatchContext, *diffSince, projectDir, *workspaceConfig, *repoFilter, *labelScope, *recipeName, recipeForScope, asOfResolved, *forceFullAnalysis)
				if diffErr != nil {
					fmt.Fprintf(os.Stderr, "Error computing diff since %s: %v\n", *diffSince, diffErr)
					exitCLI(1)
				}
				encodedDiff, dErr := buildExportDiffPayload(robotDispatchContext, *diffSince, agentDiffRes)
				if dErr != nil {
					fmt.Fprintf(os.Stderr, "Error encoding diff since %s: %v\n", *diffSince, dErr)
					exitCLI(1)
				}
				agentDiffJSON = encodedDiff
			}
			fmt.Printf("Generating agent brief bundle to %s/...\n", *agentBrief)

			// Create output directory
			if err := os.MkdirAll(*agentBrief, 0755); err != nil {
				fmt.Fprintf(os.Stderr, "Error creating directory: %v\n", err)
				exitCLI(1)
			}

			// Generate triage data
			agentFeedbackData, agentFeedbackWeights := loadRobotFeedbackForContext(robotDispatchContext)
			agentHistory, agentHistoryStatus := loadTriageHistoryForContext(robotDispatchContext, phaseThreeRobotHandlerConfig{
				HistoryLimit:     historyLimit,
				HistoryTimeoutMs: robotHistoryTimeoutMs,
			})
			triage := analysis.ComputeTriageWithOptionsAndTime(robotDispatchContext.GraphIssues(), analysis.TriageOptions{
				WaitForPhase2:     true,
				ActionableOnly:    !*robotIncludeInactive,
				Readiness:         readiness,
				CandidateIDs:      candidateIDs,
				UnblockIDs:        robotDispatchContext.RecipeUnblockIDs,
				VelocityIssues:    robotDispatchContext.VelocityIssues(),
				History:           agentHistory,
				GroupByTrack:      true,
				GroupByLabel:      true,
				ForceFullAnalysis: *forceFullAnalysis,
				NotReadyLabels:    resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: robotNotReadyLabels}),
				Weights:           agentFeedbackWeights,
			}, agentBriefNow)
			triage.Meta.HistoryStatus = agentHistoryStatus
			gateTriageForContext(&triage, robotDispatchContext)
			agentExportCtx := robotDispatchContext
			agentExportCtx.ForceFullAnalysis = *forceFullAnalysis
			agentAn := agentExportCtx.GraphAnalyzer()
			var agentFullStats *analysis.GraphStats
			if agentAn != nil {
				if agentFeedbackWeights != nil {
					agentAn.SetWeights(*agentFeedbackWeights)
				}
				if *forceFullAnalysis {
					fullCfg := analysis.FullAnalysisConfig()
					agentAn.SetConfig(&fullCfg)
				}
				s := agentAn.Analyze()
				agentFullStats = &s
			}
			agentDriftResult := attachDriftAlertsToTriage(&triage, agentExportCtx, agentAn, agentFullStats, agentExportCtx.GraphIssues(), *forceFullAnalysis)
			var triageWithFeedback any = triage
			if agentFeedbackData != nil && len(agentFeedbackData.Events) > 0 {
				fb := agentFeedbackData.ToJSON()
				triageWithFeedback = struct {
					analysis.TriageResult
					Feedback *analysis.FeedbackJSON `json:"feedback,omitempty"`
				}{
					TriageResult: triage,
					Feedback:     &fb,
				}
			}
			triagePayload, err := withEnvelope(robotDispatchContext.Envelope(), triageWithFeedback)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error encoding triage authority: %v\n", err)
				exitCLI(1)
			}
			triageJSON, err := json.MarshalIndent(triagePayload, "", "  ")
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error marshaling triage: %v\n", err)
				exitCLI(1)
			}
			if err := export.SafeWriteOutput(filepath.Join(*agentBrief, "triage.json"), triageJSON, 0644); err != nil {
				fmt.Fprintf(os.Stderr, "Error writing triage.json: %v\n", err)
				exitCLI(1)
			}
			fmt.Println("  → triage.json")

			// Generate insights (matching --robot-insights scoping, velocity, and full_stats)
			insightsPayload, err := buildRobotInsightsPayload(robotDispatchContext, *robotIncludeInactive, *forceFullAnalysis, *robotMaxResults)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error generating insights: %v\n", err)
				exitCLI(1)
			}
			insightsJSON, err := json.MarshalIndent(insightsPayload, "", "  ")
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error marshaling insights: %v\n", err)
				exitCLI(1)
			}
			if err := export.SafeWriteOutput(filepath.Join(*agentBrief, "insights.json"), insightsJSON, 0644); err != nil {
				fmt.Fprintf(os.Stderr, "Error writing insights.json: %v\n", err)
				exitCLI(1)
			}
			fmt.Println("  → insights.json")

			// Generate priority brief
			config := export.DefaultPriorityBriefConfig()
			config.DataHash = dataHash
			if *robotMaxResults > 0 {
				config.MaxRecommendations = *robotMaxResults
				if config.MaxQuickWins > *robotMaxResults {
					config.MaxQuickWins = *robotMaxResults
				}
				if config.MaxBlockers > *robotMaxResults {
					config.MaxBlockers = *robotMaxResults
				}
			}
			// Compute optional analytical companions (plan, drift, suggestions, labels, forecast, sprints, history)
			// BEFORE rendering brief.md so brief.md includes parallel tracks & code hotspots without duplicate work (W36-4).
			bundleFiles := []string{"triage.json", "insights.json", "brief.md", "helpers.md"}
			agentScopedIssues := issues
			if candidateIDs != nil {
				agentScopedIssues = make([]model.Issue, 0, len(candidateIDs))
				for _, iss := range issues {
					if candidateIDs[iss.ID] {
						agentScopedIssues = append(agentScopedIssues, iss)
					}
				}
			}
			var agentPlanTracks []export.PriorityBriefTrackSummary
			var agentPlanJSON []byte
			var agentPlanTrackCount int
			if agentAn != nil {
				planNotReady := resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: robotNotReadyLabels})
				plan := agentAn.GetExecutionPlanWithOptions(planNotReady)
				annotatePlanItemsWithActions(&plan, agentExportCtx.GraphIssues(), agentExportCtx.claimsProven(), agentExportCtx.AsOf != "" || agentExportCtx.AsOfCommit != "")
				if *robotMaxResults > 0 {
					capExecutionPlanTracks(&plan, *robotMaxResults)
				}
				enrichExecutionPlan(&plan, agentExportCtx, agentAn, agentFullStats, agentExportCtx.GraphIssues())
				agentPlanTrackCount = len(plan.Tracks)
				for _, tr := range plan.Tracks {
					if len(agentPlanTracks) >= 5 {
						break
					}
					summary := export.PriorityBriefTrackSummary{
						TrackID:   tr.TrackID,
						ItemCount: len(tr.Items),
						Reason:    tr.Reason,
					}
					if len(tr.Items) > 0 {
						summary.TopIssueID = tr.Items[0].ID
						summary.TopIssueTitle = tr.Items[0].Title
					}
					agentPlanTracks = append(agentPlanTracks, summary)
				}
				planCtx := agentExportCtx
				planCtx.Command = "robot-plan"
				planEnvelope := struct {
					RobotEnvelope
					Plan analysis.ExecutionPlan `json:"plan"`
				}{
					RobotEnvelope: planCtx.EnvelopeWithHash(dataHash),
					Plan:          plan,
				}
				if pj, pErr := json.MarshalIndent(planEnvelope, "", "  "); pErr == nil && len(pj) > 0 {
					agentPlanJSON = pj
				}
			}
			var agentHistRep *TimeTravelHistory
			if *pagesIncludeHistory {
				agentHistCtx := agentExportCtx
				if len(agentHistCtx.FullIssues) == 0 {
					agentHistCtx.FullIssues = agentExportCtx.GraphIssues()
				}
				agentHistCtx.Issues = agentScopedIssues
				if histRep, hErr := generateHistoryForExportContext(agentHistCtx); hErr == nil && histRep != nil {
					agentHistRep = histRep
				}
			}

			populatePriorityBriefExecutiveData(&config, robotDispatchContext, projectDir, agentDriftResult, agentFeedbackWeights, *robotIncludeInactive, *forceFullAnalysis, *robotMaxResults, agentBriefNow)
			config.ExecutionTracks = agentPlanTracks
			if agentHistRep != nil {
				config.OrphanCommitCount = len(agentHistRep.Orphans)
				hotspotLimit := 5
				if *robotMaxResults > 0 {
					hotspotLimit = *robotMaxResults
				}
				for _, fh := range agentHistRep.FileHotspots {
					if fh.TotalBeads < 2 {
						continue
					}
					config.FileHotspots = append(config.FileHotspots, export.PriorityBriefHotspotSummary{
						Path:       fh.Path,
						TotalBeads: fh.TotalBeads,
						OpenBeads:  fh.OpenBeads,
					})
					if len(config.FileHotspots) >= hotspotLimit {
						break
					}
				}
			}
			if agentDiffRes != nil {
				config.Diff = agentDiffRes.Diff
				config.DiffSince = *diffSince
			}
			brief, err := export.GeneratePriorityBriefFromTriageJSON(triageJSON, config)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error generating brief: %v\n", err)
				exitCLI(1)
			}
			if !robotDispatchContext.claimsProven() {
				brief = "> Readiness is provisional; inspect source_authority in triage.json before claiming work.\n\n" + brief
			}
			if err := export.SafeWriteOutput(filepath.Join(*agentBrief, "brief.md"), []byte(brief), 0644); err != nil {
				fmt.Fprintf(os.Stderr, "Error writing brief.md: %v\n", err)
				exitCLI(1)
			}
			fmt.Println("  → brief.md")

			// Generate jq helpers
			helpers := generateJQHelpers()
			if err := export.SafeWriteOutput(filepath.Join(*agentBrief, "helpers.md"), []byte(helpers), 0644); err != nil {
				fmt.Fprintf(os.Stderr, "Error writing helpers.md: %v\n", err)
				exitCLI(1)
			}
			fmt.Println("  → helpers.md")

			if len(agentPlanJSON) > 0 {
				if wErr := export.SafeWriteOutput(filepath.Join(*agentBrief, "plan.json"), agentPlanJSON, 0644); wErr == nil {
					bundleFiles = append(bundleFiles, "plan.json")
					fmt.Printf("  → plan.json (%d tracks)\n", agentPlanTrackCount)
				}
			}
			wroteDrift := false
			if agentDriftResult != nil {
				driftCtx := agentExportCtx
				driftCtx.Command = "robot-drift"
				if wrappedDrift, dErr := withEnvelope(driftCtx.EnvelopeWithHash(dataHash), agentDriftResult); dErr == nil {
					if driftJSON, mErr := json.MarshalIndent(wrappedDrift, "", "  "); mErr == nil && len(driftJSON) > 0 {
						if wErr := export.SafeWriteOutput(filepath.Join(*agentBrief, "drift.json"), driftJSON, 0644); wErr == nil {
							bundleFiles = append(bundleFiles, "drift.json")
							fmt.Printf("  → drift.json (%d alerts)\n", len(agentDriftResult.Alerts))
							wroteDrift = true
						}
					}
				}
			}
			if !wroteDrift {
				pruneManagedDirFile(*agentBrief, "drift.json")
			}
			wroteSuggestions := false
			if suggJSON, suggCnt, sErr := buildExportSuggestionsPayload(agentExportCtx, agentScopedIssues, dataHash, agentBriefNow); sErr == nil && suggCnt > 0 && len(suggJSON) > 0 {
				if wErr := export.SafeWriteOutput(filepath.Join(*agentBrief, "suggestions.json"), suggJSON, 0644); wErr == nil {
					bundleFiles = append(bundleFiles, "suggestions.json")
					fmt.Printf("  → suggestions.json (%d suggestions)\n", suggCnt)
					wroteSuggestions = true
				}
			}
			if !wroteSuggestions {
				pruneManagedDirFile(*agentBrief, "suggestions.json")
			}
			wroteLabels := false
			if lblJSON, lblCnt, lErr := buildExportLabelsPayload(agentExportCtx, agentScopedIssues, agentFullStats, dataHash, agentBriefNow); lErr == nil && lblCnt > 0 && len(lblJSON) > 0 {
				if wErr := export.SafeWriteOutput(filepath.Join(*agentBrief, "labels.json"), lblJSON, 0644); wErr == nil {
					bundleFiles = append(bundleFiles, "labels.json")
					fmt.Printf("  → labels.json (%d labels)\n", lblCnt)
					wroteLabels = true
				}
			}
			if !wroteLabels {
				pruneManagedDirFile(*agentBrief, "labels.json")
			}
			wroteForecast := false
			if fcJSON, _, fErr := buildExportForecastPayload(agentExportCtx, agentScopedIssues, agentFullStats, dataHash, *robotIncludeInactive, agentBriefNow); fErr == nil && len(fcJSON) > 0 {
				if wErr := export.SafeWriteOutput(filepath.Join(*agentBrief, "forecast.json"), fcJSON, 0644); wErr == nil {
					bundleFiles = append(bundleFiles, "forecast.json")
					fmt.Println("  → forecast.json")
					wroteForecast = true
				}
			}
			if !wroteForecast {
				pruneManagedDirFile(*agentBrief, "forecast.json")
			}
			wroteSprints := false
			if spJSON, spCnt, spErr := buildExportSprintsPayload(agentExportCtx, projectDir, agentScopedIssues, agentFullStats, agentBriefNow); spErr == nil && spCnt > 0 && len(spJSON) > 0 {
				if wErr := export.SafeWriteOutput(filepath.Join(*agentBrief, "sprints.json"), spJSON, 0644); wErr == nil {
					bundleFiles = append(bundleFiles, "sprints.json")
					fmt.Printf("  → sprints.json (%d sprints)\n", spCnt)
					wroteSprints = true
				}
			}
			if !wroteSprints {
				pruneManagedDirFile(*agentBrief, "sprints.json")
			}
			wroteHistory := false
			if agentHistRep != nil {
				if histJSON, mErr := json.Marshal(agentHistRep); mErr == nil && len(histJSON) > 0 {
					if wErr := export.SafeWriteOutput(filepath.Join(*agentBrief, "history.json"), histJSON, 0644); wErr == nil {
						bundleFiles = append(bundleFiles, "history.json")
						fmt.Printf("  → history.json (%d commits)\n", len(agentHistRep.Commits))
						wroteHistory = true
					}
				}
			}
			if !wroteHistory {
				pruneManagedDirFile(*agentBrief, "history.json")
			}
			if agentDiffRes != nil && len(agentDiffJSON) > 0 {
				if wErr := export.SafeWriteOutput(filepath.Join(*agentBrief, "diff.json"), agentDiffJSON, 0644); wErr != nil {
					fmt.Fprintf(os.Stderr, "Error writing diff.json: %v\n", wErr)
					exitCLI(1)
				}
				bundleFiles = append(bundleFiles, "diff.json")
				fmt.Printf("  → diff.json (since %s)\n", *diffSince)
			} else {
				pruneManagedDirFile(*agentBrief, "diff.json")
			}
			bundleFiles = append(bundleFiles, "meta.json")

			// Generate meta.json with hash and config
			scopedIssueCount := len(issues)
			if candidateIDs != nil {
				scopedIssueCount = len(candidateIDs)
			}
			meta := struct {
				RobotEnvelope
				IssueCount int      `json:"issue_count"`
				Files      []string `json:"files"`
			}{
				RobotEnvelope: robotDispatchContext.Envelope(),
				IssueCount:    scopedIssueCount,
				Files:         bundleFiles,
			}
			metaJSON, _ := json.MarshalIndent(meta, "", "  ")
			if err := export.SafeWriteOutput(filepath.Join(*agentBrief, "meta.json"), metaJSON, 0644); err != nil {
				fmt.Fprintf(os.Stderr, "Error writing meta.json: %v\n", err)
				exitCLI(1)
			}
			fmt.Println("  → meta.json")

			if agentHookExecutor != nil {
				postErr := agentHookExecutor.RunPostExport()
				if len(agentHookExecutor.Results()) > 0 {
					fmt.Println(agentHookExecutor.Summary())
				}
				if postErr != nil {
					fmt.Fprintf(os.Stderr, "Error: %v (export written to %s)\n", postErr, *agentBrief)
					exitCLI(1)
				}
			}

			fmt.Printf("\nDone! Agent brief bundle saved to %s/\n", *agentBrief)
			exitCLI(0)
		}

		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-history", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "bead-history", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-correlation-stats", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-explain-correlation", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-confirm-correlation", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-reject-correlation", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-ignore-correlation", robotDispatchContext)

		// Handle correlation audit commands (bv-e1u6)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-orphans", robotDispatchContext)

		// Handle --robot-orphans flag (bv-jdop)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-file-beads", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-commit", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-file-hotspots", robotDispatchContext)

		// Handle --robot-file-beads and --robot-file-hotspots flags (bv-hmib)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-impact", robotDispatchContext)

		// Handle --robot-impact flag (bv-19pq)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-file-relations", robotDispatchContext)

		// Handle --robot-file-relations flag (bv-7a2f)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-related", robotDispatchContext)

		// Handle --robot-related flag (bv-jtdl)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-blocker-chain", robotDispatchContext)

		// Handle --robot-whatif flag (bv-apal.36)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-whatif", robotDispatchContext)

		// Handle --robot-check-dep flag (W29-5)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-check-dep", robotDispatchContext)
		// Handle --robot-cass flag (bv-apal.88)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-cass", robotDispatchContext)

		// Handle --robot-blocker-chain flag (bv-nlo0)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-impact-network", robotDispatchContext)

		// Handle --robot-impact-network flag (bv-48kr)
		// Use "all" for full network or a bead ID for subnetwork
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-causality", robotDispatchContext)

		// Handle --robot-causality flag (bv-j74w)
		dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-sprint-list", robotDispatchContext)
		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-sprint-show", robotDispatchContext)

		// Handle --robot-burndown flag (bv-159)
		dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-burndown", robotDispatchContext)

		// Handle --robot-forecast flag (bv-158)
		dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-forecast", robotDispatchContext)

		dispatchRobotFlagOrExit(&phaseThreeRobotRegistry, "robot-capacity", robotDispatchContext)

		// Handle --robot-capacity flag (bv-160)
		// Handle --robot-metrics flag (bv-84tp)
		dispatchRobotFlagOrExit(&phaseOneRobotRegistry, "robot-metrics", robotDispatchContext)

		// Handle standalone --diff-since / --robot-diff flag
		// (When composed with --export / --export-md, defer to the report export block below.)
		if *diffSince != "" && *exportFile == "" && *exportReport == "" {
			// Auto-enable robot diff for non-interactive/agent/structured contexts
			if !*robotDiff && (envRobot || !stdoutIsTTY || flag.CommandLine.Changed("format") || structuredFormatRequested) {
				*robotDiff = true
			}

			diffRes, diffErr := computeScopedDiffForCLI(robotDispatchContext, *diffSince, projectDir, *workspaceConfig, *repoFilter, *labelScope, *recipeName, recipeForScope, asOfResolved, *forceFullAnalysis)
			if diffErr != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", diffErr)
				exitCLI(1)
			}

			if *robotDiff {
				diffDispatchContext := robotDispatchContext
				diffDispatchContext.Diff = diffRes.Diff
				diffDispatchContext.DiffHistoricalIssues = diffRes.HistoricalIssues
				diffDispatchContext.DiffFromDataHash = diffRes.FromDataHash
				diffDispatchContext.DiffResolvedRevision = diffRes.FromRevision
				dispatchRobotFlagOrExit(&phaseTwoRobotRegistry, "robot-diff", diffDispatchContext)
			} else {
				// Human-readable output
				printDiffSummary(diffRes.Diff, *diffSince)
			}
			exitCLI(0)
		}

		hasTUISearchOverrides := *searchMode != "" || *searchPreset != "" || *searchWeights != "" ||
			strings.TrimSpace(env.SearchMode.Get()) != "" ||
			strings.TrimSpace(env.SearchPreset.Get()) != "" ||
			strings.TrimSpace(env.SearchWeights.Get()) != ""
		var tuiSearchCfg search.SearchConfig
		if hasTUISearchOverrides && *exportFile == "" && *exportReport == "" {
			var searchCfgErr error
			tuiSearchCfg, searchCfgErr = resolveSearchConfig(*searchMode, *searchPreset, *searchWeights)
			if searchCfgErr != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", searchCfgErr)
				exitCLI(1)
			}
		}

		// Handle --as-of flag for TUI mode (robot commands already handled above with historical data)
		if *asOf != "" && *exportFile == "" && *exportReport == "" {
			if len(issues) == 0 {
				fmt.Printf("No issues found at %s.\n", *asOf)
				return nil
			}

			// Launch TUI with historical issues (already loaded, no live reload)
			m := ui.NewModel(issues, activeRecipe, "", ui.ReadinessScope{
				Authority:           readiness,
				CandidateIDs:        candidateIDs,
				LabelFilter:         strings.TrimSpace(*labelScope),
				RepoFilter:          strings.TrimSpace(*repoFilter),
				GraphRoot:           strings.TrimSpace(*graphRoot),
				AuthorityIncomplete: true,
				ReferenceNow:        robotDispatchContext.ReferenceNow(),
				ForceFullAnalysis:   *forceFullAnalysis,
			})
			if projectDir != "" {
				m.SetWorkDir(projectDir)
			}
			if workspaceInfo != nil {
				m.EnableWorkspaceMode(ui.WorkspaceInfo{
					Enabled:      true,
					RepoCount:    workspaceInfo.TotalRepos,
					FailedCount:  workspaceInfo.FailedRepos,
					TotalIssues:  workspaceInfo.TotalIssues,
					RepoPrefixes: workspaceInfo.RepoPrefixes,
					Repos:        uiWorkspaceReposFromAuthority(sourceAuthority),
				})
			}
			rev := asOfResolved
			if workspaceInfo != nil || rev == "" {
				rev = *asOf
			}
			m.SetAsOfRevision(rev)
			if sprints, sprintErr := loadSprintsForContext(robotDispatchContext, projectDir); sprintErr == nil {
				m.SetSprints(sprints)
			}
			if hasTUISearchOverrides {
				m.SetSearchConfig(tuiSearchCfg)
			}
			defer m.Stop()
			if *debugRender != "" {
				output := m.RenderDebugView(*debugRender, *debugWidth, *debugHeight)
				fmt.Println(output)
				exitCLI(0)
			}
			if err := runTUIProgram(m, nil); err != nil {
				fmt.Printf("Error running beads viewer: %v\n", err)
				exitCLI(1)
			}
			return nil
		}

		if *exportFile != "" || *exportReport != "" {
			if *exportFile != "" && *exportReport != "" {
				return fmt.Errorf("--export and --export-md specify conflicting output paths")
			}
			reportPath := *exportReport
			var defaults recipe.ExportConfig
			if activeRecipe != nil {
				defaults = activeRecipe.Export
			}
			overrides := export.ReportOverrides{}
			if flag.CommandLine.Changed("export-format") {
				overrides.Format = exportFormat
			}
			if flag.CommandLine.Changed("export-include-graph") {
				overrides.IncludeGraph = exportIncludeGraph
			}
			if flag.CommandLine.Changed("export-include-actions") {
				overrides.IncludeActions = exportIncludeActions
			}
			if flag.CommandLine.Changed("export-template") {
				overrides.Template = exportTemplate
			}
			if flag.CommandLine.Changed("export-group-by") {
				overrides.GroupBy = exportGroupBy
			}
			if *exportFile != "" {
				reportPath = *exportFile
				if !flag.CommandLine.Changed("export-format") {
					markdown := "markdown"
					overrides.Format = &markdown
				}
			}
			options, err := export.ResolveReportOptions(defaults, overrides)
			if err != nil {
				return err
			}
			if *diffSince != "" {
				if options.Template != "" {
					return fmt.Errorf("--diff-since cannot be combined with custom --export-template; omit --diff-since or use built-in markdown, html, or json format")
				}
				if options.Format != "markdown" && options.Format != "html" && options.Format != "json" {
					return fmt.Errorf("--diff-since is only supported with markdown, html, or json export formats (got %q)", options.Format)
				}
			}
			if activeRecipe != nil {
				options.View = activeRecipe.View
				if len(activeRecipe.Metrics) > 0 {
					options.Metrics = append([]string(nil), activeRecipe.Metrics...)
				}
			}
			options.GeneratedAt = robotDispatchContext.ReferenceNow()
			options.Readiness = readiness
			options.AuthorityComplete = robotDispatchContext.claimsProven() && *asOf == ""
			reportIssues := issues
			if candidateIDs != nil {
				reportIssues = make([]model.Issue, 0, len(issues))
				for _, issue := range issues {
					if candidateIDs[issue.ID] {
						reportIssues = append(reportIssues, issue)
					}
				}
			}

			// Authorization errors and pre-export hooks run BEFORE graph analysis
			// and template rendering so unapproved hooks fail fast and pre-export
			// steps execute before output generation.
			executor, err := hooks.RunHooks(projectDir, hooks.ExportContext{
				ExportPath:   reportPath,
				ExportFormat: options.Format,
				IssueCount:   len(reportIssues),
				Timestamp:    options.GeneratedAt,
			}, *noHooks, hookOptions)
			if err != nil {
				return err
			}
			if executor != nil {
				executor.SetLogger(func(msg string) {
					fmt.Printf("  → %s\n", msg)
				})
				if err := executor.RunPreExport(); err != nil {
					return fmt.Errorf("pre-export hook failed: %w", err)
				}
			}

			needsReportStats := options.IncludeGraph || len(options.Metrics) > 0 || options.View.ShowMetrics
			if !needsReportStats {
				for _, col := range options.View.Columns {
					switch strings.ToLower(strings.TrimSpace(col)) {
					case "pagerank", "page_rank", "pr", "betweenness", "bw", "eigenvector", "eigen",
						"hubs", "hub", "authorities", "authority", "auth",
						"critical_path", "critical_path_score", "criticalpath", "critical",
						"in_degree", "indegree", "out_degree", "outdegree",
						"slack", "kcore", "core_number", "k_core", "impact", "triage", "triage_score",
						"risk", "risk_score", "eta", "eta_days":
						needsReportStats = true
					}
				}
			}
			graphIssuesForReport := robotDispatchContext.GraphIssues()
			if len(graphIssuesForReport) == 0 {
				graphIssuesForReport = issuesForSearch
			}
			if (needsReportStats || options.Format == "markdown" || options.Format == "html" || options.Format == "json") && len(graphIssuesForReport) > 0 {
				reportAnalyzer := analysis.NewAnalyzer(graphIssuesForReport)
				reportAnalyzer.SetNow(options.GeneratedAt)
				reportAnalyzer.SetReadinessScope(readiness, candidateIDs)
				if _, fbWeights := loadRobotFeedbackForContext(robotDispatchContext); fbWeights != nil {
					reportAnalyzer.SetWeights(*fbWeights)
				}
				if robotDispatchContext.RecipeUnblockIDs != nil {
					reportAnalyzer.SetUnblockScope(robotDispatchContext.RecipeUnblockIDs)
				}
				if needsReportStats {
					if *forceFullAnalysis {
						fullCfg := analysis.FullAnalysisConfig()
						reportAnalyzer.SetConfig(&fullCfg)
						stats := reportAnalyzer.AnalyzeAsyncWithConfig(context.Background(), fullCfg)
						stats.WaitForPhase2()
						options.GraphStats = stats
					} else {
						stats := reportAnalyzer.AnalyzeAsync(context.Background())
						stats.WaitForPhase2()
						options.GraphStats = stats
					}
				}
				options.Analyzer = reportAnalyzer
				visIDs := make(map[string]bool, len(reportIssues))
				for _, iss := range reportIssues {
					visIDs[iss.ID] = true
				}
				options.VisibleIDs = visIDs
				velIssues := robotDispatchContext.VelocityIssues()
				if len(velIssues) == 0 {
					velIssues = graphIssuesForReport
				}
				etaStats := options.GraphStats
				if etaStats == nil || len(graphIssuesForReport) < len(velIssues) {
					_, fullStats := resolveExportFullGraphStats(robotDispatchContext, graphIssuesForReport, reportAnalyzer, options.GraphStats, *forceFullAnalysis)
					if fullStats != nil {
						etaStats = fullStats
					} else if etaStats == nil {
						if *forceFullAnalysis {
							fullCfg := analysis.FullAnalysisConfig()
							reportAnalyzer.SetConfig(&fullCfg)
						}
						s := reportAnalyzer.Analyze()
						etaStats = &s
					}
				}
				if options.GraphStats == nil && (options.Format == "markdown" || options.Format == "html" || options.Format == "json") {
					options.GraphStats = etaStats
				}
				options.ETAContext = analysis.NewETAContext(velIssues, etaStats, options.GeneratedAt.UTC())
				if options.Format == "markdown" || options.Format == "html" || options.Format == "json" {
					openReportIssues := make([]model.Issue, 0, len(reportIssues))
					for _, iss := range reportIssues {
						if !iss.Status.IsClosed() && !iss.Status.IsTombstone() && !iss.IsTemplate && !iss.Pinned && iss.Status != model.StatusPinned && !iss.Ephemeral {
							openReportIssues = append(openReportIssues, iss)
						}
					}
					if len(openReportIssues) > 0 && etaStats != nil {
						g1 := analysis.ComputeGrahamBounds(openReportIssues, velIssues, etaStats, 1, options.GeneratedAt.UTC())
						if g1.TotalMinutes > 0 {
							g2 := analysis.ComputeGrahamBounds(openReportIssues, velIssues, etaStats, 2, options.GeneratedAt.UTC())
							g4 := analysis.ComputeGrahamBounds(openReportIssues, velIssues, etaStats, 4, options.GeneratedAt.UTC())
							parPct := float64(max(0, g1.TotalMinutes-g1.CriticalPathMinutes)) / float64(g1.TotalMinutes) * 100.0
							var critIDs []string
							for _, id := range g1.CriticalPathIDs {
								if visIDs[id] {
									critIDs = append(critIDs, id)
								}
							}
							options.GlobalCapacity = &export.PriorityBriefCapacity{
								OpenCount:           len(openReportIssues),
								TotalMinutes:        g1.TotalMinutes,
								CriticalPathMinutes: g1.CriticalPathMinutes,
								ParallelizablePct:   parPct,
								Days1Agent:          g1.GrahamMinDays,
								Days2AgentsMin:      g2.GrahamMinDays,
								Days2AgentsMax:      g2.GrahamMaxDays,
								Days4AgentsMin:      g4.GrahamMinDays,
								Days4AgentsMax:      g4.GrahamMaxDays,
								CriticalPathIDs:     critIDs,
							}
						}
					}
					sugCfg := analysis.DefaultSuggestAllConfig()
					sugCfg.MinConfidence = 0.6
					sugCfg.MaxSuggestions = 20
					sugCfg.CandidateIDs = visIDs
					if sugSet := analysis.GenerateAllSuggestionsAt(graphIssuesForReport, sugCfg, robotDispatchContext.DataHash, options.GeneratedAt.UTC()); len(sugSet.Suggestions) > 0 {
						stripSugActions := !robotDispatchContext.claimsProven() || robotDispatchContext.AsOf != "" || robotDispatchContext.AsOfCommit != ""
						for _, sug := range sugSet.Suggestions {
							if visIDs[sug.TargetBead] && (sug.RelatedBead == "" || visIDs[sug.RelatedBead]) {
								if stripSugActions {
									sug = sug.WithAction(nil)
								}
								options.Suggestions = append(options.Suggestions, sug)
								if len(options.Suggestions) >= 5 {
									break
								}
							}
						}
					}
					// W33-4 + W41-4: Scoped Cross-Repo Flow, Active Sprint Burndown, Baseline Drift / Proactive Alerts, and Cross-Label Cascades.
					options.CrossRepoFlow = analysis.ComputeCrossRepoFlow(reportIssues, visIDs)
					options.ActiveSprint = buildReportActiveSprintSummary(robotDispatchContext, projectDir, reportIssues, options.GeneratedAt.UTC())
					options.LabelCascades = computeScopedLabelCascades(graphIssuesForReport, options.Readiness, robotDispatchContext.CandidateIDs, visIDs, options.GeneratedAt.UTC(), 5)
					driftAn, driftStats := resolveExportFullGraphStats(robotDispatchContext, reportIssues, reportAnalyzer, etaStats, *forceFullAnalysis)
					if driftRes, scopeMismatchSkipped, dErr := computeDriftResultForContext(robotDispatchContext, driftAn, driftStats, robotDispatchContext.GraphIssues()); dErr == nil && driftRes != nil {
						if scopeMismatchSkipped {
							driftRes.SkippedChecks = append(driftRes.SkippedChecks, drift.SkippedCheck{
								Type:   drift.AlertType("baseline_scope_mismatch"),
								Reason: "saved baseline scope does not match active CLI scope; aggregate baseline deltas skipped",
							})
						}
						options.BaselineDrift = buildReportBaselineDriftSummary(robotDispatchContext, driftRes, visIDs, true)
					}
				}
			}
			envelope := robotDispatchContext.Envelope()
			options.SourceAuthority = envelope.SourceAuthority
			options.AuthorityHash = envelope.AuthorityHash
			options.DataHash = envelope.DataHash
			options.SourcePath = envelope.SourcePath
			options.SourceKind = envelope.SourceKind
			options.AsOf = envelope.AsOf
			options.AsOfCommit = envelope.AsOfCommit
			options.NotReadyLabels = resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: robotNotReadyLabels})
			options.IncludeInactive = *robotIncludeInactive
			if *diffSince != "" {
				diffRes, diffErr := computeScopedDiffForCLI(robotDispatchContext, *diffSince, projectDir, *workspaceConfig, *repoFilter, *labelScope, *recipeName, recipeForScope, asOfResolved, *forceFullAnalysis)
				if diffErr != nil {
					fmt.Fprintf(os.Stderr, "Error computing diff since %s: %v\n", *diffSince, diffErr)
					exitCLI(1)
				}
				options.Diff = diffRes.Diff
				options.DiffSince = *diffSince
			}
			content, err := export.GenerateReport(reportIssues, issuesForSearch, options)
			if err != nil {
				return fmt.Errorf("rendering report: %w", err)
			}
			fmt.Printf("Exporting %d issues to %s...\n", len(reportIssues), reportPath)

			// Perform the export
			if err := export.WriteReportFile(reportPath, content); err != nil {
				fmt.Fprintf(os.Stderr, "Error exporting: %v\n", err)
				exitCLI(1)
			}

			// Run post-export hooks. RunPostExport only returns an error for a
			// hook declared on_error: fail; the export file has already been
			// written, so honour the policy with a non-zero exit after the summary.
			if executor != nil {
				postErr := executor.RunPostExport()

				// Print hook summary if any hooks ran
				if len(executor.Results()) > 0 {
					fmt.Println(executor.Summary())
				}
				if postErr != nil {
					fmt.Fprintf(os.Stderr, "Error: %v (export written to %s)\n", postErr, reportPath)
					exitCLI(1)
				}
			}

			fmt.Println("Done!")
			exitCLI(0)
		}

		if len(issues) == 0 {
			fmt.Println("No issues found. Create some with 'br create'!")
			exitCLI(0)
		}

		// Keep the scoped source rows available to the recipe picker. NewModel
		// applies recipe membership, ordering and limits to its presentation.

		// Background mode rollout (bv-o11l):
		// - CLI flags override env var
		// - env var overrides user config file
		if *backgroundMode && *noBackgroundMode {
			fmt.Fprintln(os.Stderr, "Error: --background-mode and --no-background-mode are mutually exclusive")
			exitCLI(2)
		}
		if *backgroundMode {
			_ = os.Setenv("BV_BACKGROUND_MODE", "1")
		} else if *noBackgroundMode {
			_ = os.Setenv("BV_BACKGROUND_MODE", "0")
		} else if v, ok := env.BackgroundMode.Lookup(); ok && strings.TrimSpace(v) != "" {
			// Respect explicit user env var.
		} else if enabled, ok := loadBackgroundModeFromUserConfig(); ok {
			if enabled {
				_ = os.Setenv("BV_BACKGROUND_MODE", "1")
			} else {
				_ = os.Setenv("BV_BACKGROUND_MODE", "0")
			}
		}

		// Scoped single-repo sessions (--label / --repo / --graph-root) use sourceReload to
		// recompute CLI CandidateIDs and full-source Readiness on every file change.
		if workspaceInfo == nil && (*labelScope != "" || *repoFilter != "" || strings.TrimSpace(*graphRoot) != "") {
			_ = os.Setenv("BV_BACKGROUND_MODE", "0")
		}

		boundSourceDegraded := workspaceInfo == nil && *asOf == "" &&
			(singleSourceLoad.Report.Stale || len(singleSourceLoad.Report.AuthorityWarnings) > 0 ||
				(!robotDispatchContext.claimsProven() && singleSourceLoad.Report.Errors == 0 && singleSourceLoad.Report.ReadErrors == 0))
		explicitDBPinned := *dbPath != "" || strings.TrimSpace(env.BeadsDB.Get()) != ""

		var liveTUIReferenceNow time.Time
		if sourceDateEpochActive() || *asOf != "" {
			liveTUIReferenceNow = robotDispatchContext.ReferenceNow()
		}

		// Initial Model with live reload support
		m := ui.NewModel(issues, activeRecipe, beadsPath, ui.ReadinessScope{
			Authority:           readiness,
			CandidateIDs:        candidateIDs,
			LabelFilter:         strings.TrimSpace(*labelScope),
			RepoFilter:          strings.TrimSpace(*repoFilter),
			GraphRoot:           strings.TrimSpace(*graphRoot),
			AuthorityIncomplete: !robotDispatchContext.claimsProven() || *asOf != "",
			SourceDegraded:      boundSourceDegraded,
			ExplicitDB:          explicitDBPinned,
			ReferenceNow:        liveTUIReferenceNow,
			ForceFullAnalysis:   *forceFullAnalysis,
		})
		if projectDir != "" {
			m.SetWorkDir(projectDir)
		}
		if *asOf != "" {
			rev := asOfResolved
			if workspaceInfo != nil || rev == "" {
				rev = *asOf
			}
			m.SetAsOfRevision(rev)
		}
		if hasTUISearchOverrides {
			m.SetSearchConfig(tuiSearchCfg)
		}
		defer m.Stop() // Clean up file watcher

		var externalReloadCh <-chan struct{}
		stopExternalWatchers := func() {}
		defer func() { stopExternalWatchers() }()

		// Enable workspace mode if loading from workspace config
		if workspaceInfo != nil {
			m.EnableWorkspaceMode(ui.WorkspaceInfo{
				Enabled:      true,
				RepoCount:    workspaceInfo.TotalRepos,
				FailedCount:  workspaceInfo.FailedRepos,
				TotalIssues:  workspaceInfo.TotalIssues,
				RepoPrefixes: workspaceInfo.RepoPrefixes,
				Repos:        uiWorkspaceReposFromAuthority(sourceAuthority),
			})
			if sprints, sprintErr := loadSprintsForContext(robotDispatchContext, projectDir); sprintErr == nil {
				m.SetSprints(sprints)
			}
			reloadPath, pathErr := filepath.Abs(*workspaceConfig)
			reloadLabel, reloadRepo, reloadGraphRoot := *labelScope, *repoFilter, strings.TrimSpace(*graphRoot)
			wsWatchers := newTUIExternalWatcherSet()
			wsWatchers.Sync(tuiWorkspaceWatchPaths(robotDispatchContext, *workspaceConfig), "")
			externalReloadCh, stopExternalWatchers = wsWatchers.ChangeCh(), wsWatchers.Stop
			m.SetExternalWatcherStatusProvider(wsWatchers.Status)
			m.SetSourceReload(func(ctx context.Context) (ui.SourceReloadResult, error) {
				if pathErr != nil {
					return ui.SourceReloadResult{}, fmt.Errorf("resolve workspace reload path: %w", pathErr)
				}
				res, watchPaths, err := reloadWorkspaceForUIWithPaths(ctx, reloadPath, reloadLabel, reloadRepo, reloadGraphRoot)
				if err == nil && len(watchPaths) > 0 {
					wsWatchers.Sync(watchPaths, "")
				}
				return res, err
			})
		} else if beadsPath != "" {
			boundSource := singleSourceLoad.Source
			reloadLabel, reloadRepo, reloadGraphRoot := *labelScope, *repoFilter, strings.TrimSpace(*graphRoot)
			bgModeVal := strings.ToLower(strings.TrimSpace(env.BackgroundMode.Get()))
			bgEnabled := bgModeVal == "1" || bgModeVal == "true" || bgModeVal == "yes" || bgModeVal == "on"
			if !explicitDBPinned && !bgEnabled {
				reloadDir := projectDir
				extWatchers := newTUIExternalWatcherSet()
				var syncMu sync.Mutex
				m.SetSourceReload(func(ctx context.Context) (ui.SourceReloadResult, error) {
					res, err := reloadSingleRepoAutoDiscoverForUI(ctx, reloadDir, boundSource, boundSourceDegraded, reloadLabel, reloadRepo, reloadGraphRoot)
					if err == nil && res.SourcePath != "" {
						syncMu.Lock()
						extWatchers.Sync(tuiSingleRepoSiblingWatchPaths(robotDispatchContext, res.SourcePath), m.InternalWatchedPath())
						syncMu.Unlock()
					}
					return res, err
				})
				if *labelScope == "" && *repoFilter == "" && reloadGraphRoot == "" {
					m.SetBackgroundAutoPromote(true)
				}
				syncMu.Lock()
				extWatchers.Sync(tuiSingleRepoSiblingWatchPaths(robotDispatchContext, beadsPath), "")
				hasWatchers := extWatchers.HasWatchers()
				syncMu.Unlock()
				if hasWatchers {
					externalReloadCh, stopExternalWatchers = extWatchers.ChangeCh(), extWatchers.Stop
					m.DisableInternalWatcher()
					m.SetExternalWatcherStatusProvider(extWatchers.Status)
				} else {
					extWatchers.Stop()
				}
			} else {
				watchPaths := []string{filepath.Join(filepath.Dir(beadsPath), loader.SprintsFileName)}
				skipPath := ""
				extWatchers := newTUIExternalWatcherSet()
				if *labelScope != "" || *repoFilter != "" || reloadGraphRoot != "" {
					// Explicit --db + scoped filter (background mode is disabled for scoped sessions above).
					m.SetSourceReload(func(ctx context.Context) (ui.SourceReloadResult, error) {
						return reloadSingleRepoForUIWithDegraded(ctx, boundSource, boundSourceDegraded, reloadLabel, reloadRepo, reloadGraphRoot)
					})
				} else if bgEnabled && !explicitDBPinned {
					// BackgroundWorker watches beadsPath itself; attach auto-discovery loader so
					// sibling SQLite/JSONL changes trigger a real freshest-source reload and
					// dynamically sync sibling watchers on every reload against the live internal watcher.
					reloadDir := projectDir
					var syncMu sync.Mutex
					m.SetBackgroundSourceReload(func(ctx context.Context) (ui.SourceReloadResult, error) {
						res, err := reloadSingleRepoAutoDiscoverForUI(ctx, reloadDir, boundSource, boundSourceDegraded, reloadLabel, reloadRepo, reloadGraphRoot)
						if err == nil && res.SourcePath != "" {
							syncMu.Lock()
							extWatchers.Sync(tuiSingleRepoSiblingWatchPaths(robotDispatchContext, res.SourcePath), m.InternalWatchedPath())
							syncMu.Unlock()
						}
						return res, err
					})
					watchPaths = tuiSingleRepoSiblingWatchPaths(robotDispatchContext, beadsPath)
					skipPath = m.InternalWatchedPath()
				}
				extWatchers.Sync(watchPaths, skipPath)
				if extWatchers.HasWatchers() || (bgEnabled && !explicitDBPinned) {
					externalReloadCh, stopExternalWatchers = extWatchers.ChangeCh(), extWatchers.Stop
					m.SetExternalWatcherStatusProvider(extWatchers.Status)
				} else {
					extWatchers.Stop()
				}
			}
		}

		// Debug render mode - output a view to file and exit
		if *debugRender != "" {
			output := m.RenderDebugView(*debugRender, *debugWidth, *debugHeight)
			fmt.Println(output)
			exitCLI(0)
		}

		// Run Program
		if err := runTUIProgram(m, externalReloadCh); err != nil {
			fmt.Printf("Error running beads viewer: %v\n", err)
			exitCLI(1)
		}

		return nil
	})
	originalArgs := append([]string{}, os.Args[1:]...)
	rootCmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return enrichFlagParseError(err, cmd.Flags(), originalArgs)
	})
	singleDashNormalized := rewriteSingleDashLongFlags(normalizeOptionalValueCLIFlags(originalArgs), rootCmd.Flags())
	normalizedArgs := normalizeOptionalValueCLIFlags(rewriteAgentIntentArgs(singleDashNormalized))
	rootCmd.SetArgs(rewriteSingleDashLongFlags(normalizedArgs, rootCmd.Flags()))

	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, enrichCommandParseError(err, originalArgs))
		os.Exit(1)
	}
}

func runTUIProgram(m *ui.Model, externalReloadCh <-chan struct{}) error {
	p := tea.NewProgram(
		m,
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
		tea.WithoutSignalHandler(),
	)

	runDone := make(chan struct{})
	defer close(runDone)

	if externalReloadCh != nil {
		go func() {
			for {
				select {
				case <-runDone:
					return
				case _, ok := <-externalReloadCh:
					if !ok {
						return
					}
					p.Send(ui.FileChangedMsg{})
				}
			}
		}()
	}

	// Graceful shutdown on SIGINT/SIGTERM (bv-bzt8).
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case <-runDone:
			return
		case <-sigCh:
		}

		p.Quit()

		select {
		case <-runDone:
			return
		case <-sigCh:
		case <-time.After(5 * time.Second):
		}

		p.Kill()
	}()

	// Optional auto-quit for automated tests: set BV_TUI_AUTOCLOSE_MS.
	if v := env.TUIAutocloseMS.Get(); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms > 0 {
			go func() {
				timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
				defer timer.Stop()

				select {
				case <-runDone:
					return
				case <-timer.C:
				}

				p.Quit()

				select {
				case <-runDone:
					return
				case <-time.After(2 * time.Second):
				}

				p.Kill()
			}()
		}
	}

	_, err := p.Run()
	if err != nil {
		if errors.Is(err, tea.ErrProgramKilled) || errors.Is(err, tea.ErrInterrupted) {
			return nil
		}
	}
	return err
}

// countEdges counts blocking dependencies for config sizing
func countEdges(issues []model.Issue) int {
	count := 0
	for _, issue := range issues {
		for _, dep := range issue.Dependencies {
			if dep != nil && dep.Type.IsBlocking() {
				count++
			}
		}
	}
	return count
}

// canonicalTheme maps user input to one of the recognized theme names
// ("light", "dark", "auto"), ignoring case and surrounding whitespace.
// Anything unrecognized (including empty) yields "".
func canonicalTheme(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "light":
		return "light"
	case "dark":
		return "dark"
	case "auto":
		return "auto"
	}
	return ""
}

// effectiveThemePreference resolves the color-theme preference with the
// precedence: --theme flag > BV_THEME env var > `theme:` key in
// ~/.config/bv/config.yaml > "" (auto-detect). An explicitly passed but
// unrecognized --theme value warns on warnTo and resolves to "auto" — the flag
// level is honored rather than silently falling through to a lower-precedence
// source the user did not intend. (bv-128)
func effectiveThemePreference(flagVal string, flagSet bool, warnTo io.Writer) string {
	if flagSet {
		if v := canonicalTheme(flagVal); v != "" {
			return v
		}
		if warnTo != nil {
			fmt.Fprintf(warnTo, "Warning: unknown --theme value %q (expected light, dark, or auto); using auto-detection\n", flagVal)
		}
		return "auto"
	}
	if v := canonicalTheme(env.Theme.Get()); v != "" {
		return v
	}
	if raw, ok := loadThemeFromUserConfig(); ok {
		if v := canonicalTheme(raw); v != "" {
			return v
		}
	}
	return ""
}

// loadThemeFromUserConfig reads the top-level `theme:` key from
// ~/.config/bv/config.yaml, returning (value, true) when present and
// non-empty. Value validation is canonicalTheme's job. (bv-128)
func readUserConfigYAML() ([]byte, bool) {
	if strings.TrimSpace(env.NoSavedConfig.Get()) != "" {
		return nil, false
	}
	if xdg := strings.TrimSpace(env.Get("XDG_CONFIG_HOME")); xdg != "" {
		data, err := os.ReadFile(filepath.Join(xdg, "bv", "config.yaml"))
		if err != nil {
			return nil, false
		}
		return data, true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(home, ".config", "bv", "config.yaml"))
	if err != nil {
		return nil, false
	}
	return data, true
}

func loadThemeFromUserConfig() (string, bool) {
	data, ok := readUserConfigYAML()
	if !ok {
		return "", false
	}

	var cfg struct {
		Theme string `yaml:"theme"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return "", false
	}
	theme := strings.TrimSpace(cfg.Theme)
	if theme == "" {
		return "", false
	}
	return theme, true
}

func loadBackgroundModeFromUserConfig() (bool, bool) {
	data, ok := readUserConfigYAML()
	if !ok {
		return false, false
	}

	var cfg struct {
		Experimental struct {
			BackgroundMode *bool `yaml:"background_mode"`
		} `yaml:"experimental"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return false, false
	}
	if cfg.Experimental.BackgroundMode == nil {
		return false, false
	}
	return *cfg.Experimental.BackgroundMode, true
}

// printDiffSummary prints a human-readable diff summary
func printDiffSummary(diff *analysis.SnapshotDiff, since string) {
	fmt.Printf("Changes since %s\n", since)
	fmt.Println("=" + repeatChar('=', len("Changes since "+since)))
	fmt.Println()

	// Health trend
	trendEmoji := "→"
	switch diff.Summary.HealthTrend {
	case "improving":
		trendEmoji = "↑"
	case "degrading":
		trendEmoji = "↓"
	}
	fmt.Printf("Health Trend: %s %s\n\n", trendEmoji, diff.Summary.HealthTrend)

	// Summary counts
	fmt.Println("Summary:")
	if diff.Summary.IssuesAdded > 0 {
		fmt.Printf("  + %d new issues\n", diff.Summary.IssuesAdded)
	}
	if diff.Summary.IssuesClosed > 0 {
		fmt.Printf("  ✓ %d issues closed\n", diff.Summary.IssuesClosed)
	}
	if diff.Summary.IssuesRemoved > 0 {
		fmt.Printf("  - %d issues removed\n", diff.Summary.IssuesRemoved)
	}
	if diff.Summary.IssuesReopened > 0 {
		fmt.Printf("  ↺ %d issues reopened\n", diff.Summary.IssuesReopened)
	}
	if diff.Summary.IssuesModified > 0 {
		fmt.Printf("  ~ %d issues modified\n", diff.Summary.IssuesModified)
	}
	if diff.Summary.CyclesIntroduced > 0 {
		fmt.Printf("  ⚠ %d new cycles introduced\n", diff.Summary.CyclesIntroduced)
	}
	if diff.Summary.CyclesResolved > 0 {
		fmt.Printf("  ✓ %d cycles resolved\n", diff.Summary.CyclesResolved)
	}
	fmt.Println()

	// New issues
	if len(diff.NewIssues) > 0 {
		fmt.Println("New Issues:")
		for _, issue := range diff.NewIssues {
			fmt.Printf("  + [%s] %s (P%d)\n", issue.ID, issue.Title, issue.Priority)
		}
		fmt.Println()
	}

	// Closed issues
	if len(diff.ClosedIssues) > 0 {
		fmt.Println("Closed Issues:")
		for _, issue := range diff.ClosedIssues {
			fmt.Printf("  ✓ [%s] %s\n", issue.ID, issue.Title)
		}
		fmt.Println()
	}

	// Reopened issues
	if len(diff.ReopenedIssues) > 0 {
		fmt.Println("Reopened Issues:")
		for _, issue := range diff.ReopenedIssues {
			fmt.Printf("  ↺ [%s] %s\n", issue.ID, issue.Title)
		}
		fmt.Println()
	}

	// Modified issues (show first 10)
	if len(diff.ModifiedIssues) > 0 {
		fmt.Println("Modified Issues:")
		shown := 0
		for _, mod := range diff.ModifiedIssues {
			if shown >= 10 {
				fmt.Printf("  ... and %d more\n", len(diff.ModifiedIssues)-10)
				break
			}
			fmt.Printf("  ~ [%s] %s\n", mod.IssueID, mod.Title)
			for _, change := range mod.Changes {
				fmt.Printf("      %s: %s → %s\n", change.Field, change.OldValue, change.NewValue)
			}
			shown++
		}
		fmt.Println()
	}

	// New cycles
	if len(diff.NewCycles) > 0 {
		fmt.Println("⚠ New Circular Dependencies:")
		for _, cycle := range diff.NewCycles {
			fmt.Printf("  %s\n", formatCycle(cycle))
		}
		fmt.Println()
	}

	// Metric deltas
	fmt.Println("Metric Changes:")
	if diff.MetricDeltas.TotalIssues != 0 {
		fmt.Printf("  Total issues: %+d\n", diff.MetricDeltas.TotalIssues)
	}
	if diff.MetricDeltas.OpenIssues != 0 {
		fmt.Printf("  Open issues: %+d\n", diff.MetricDeltas.OpenIssues)
	}
	if diff.MetricDeltas.BlockedIssues != 0 {
		fmt.Printf("  Blocked issues: %+d\n", diff.MetricDeltas.BlockedIssues)
	}
	if diff.MetricDeltas.CycleCount != 0 {
		fmt.Printf("  Cycles: %+d\n", diff.MetricDeltas.CycleCount)
	}
}

// repeatChar creates a string of n repeated characters
func repeatChar(c rune, n int) string {
	result := make([]rune, n)
	for i := range result {
		result[i] = c
	}
	return string(result)
}

// formatCycle formats a cycle for display
func formatCycle(cycle []string) string {
	if len(cycle) == 0 {
		return "(empty)"
	}
	result := cycle[0]
	for i := 1; i < len(cycle); i++ {
		result += " → " + cycle[i]
	}
	result += " → " + cycle[0]
	return result
}

// scopeLoadedIssues applies display filters to a newly loaded source. Startup
// and watched exports share this path so every reload recomputes candidates,
// recipe membership and label context against the current dependency authority.
// ctx.Readiness must describe the full source, including tombstones; ctx.DataHash
// may seed its unfiltered hash only when it describes exactly ctx.Issues.
func recipeStatusListAllowsNonClosed(statuses []string) bool {
	for _, st := range statuses {
		s := model.Status(strings.ToLower(strings.TrimSpace(st)))
		if !s.IsClosed() && !s.IsTombstone() {
			return true
		}
	}
	return false
}

func scopeLoadedIssues(ctx RobotContext, r *recipe.Recipe) (RobotContext, error) {
	fullSource := ctx.Issues
	ctx.FullIssues = fullSource
	ctx.PreRecipeIssues = nil
	ctx.ActiveRecipe = r
	ctx.CandidateIDs = nil
	ctx.RecipeUnblockIDs = nil
	ctx.RecipeVelocityIssues = nil
	ctx.HasRecipeVelocityScope = false
	ctx.LabelContext = nil
	if ctx.Repo != "" {
		ctx.Issues = filterByRepo(ctx.Issues, ctx.Repo)
		ctx.CandidateIDs = make(map[string]bool, len(ctx.Issues))
		for _, issue := range ctx.Issues {
			ctx.CandidateIDs[issue.ID] = true
		}
	}
	// Robot data hashes cover the repo-filtered source before label/recipe
	// selection. Preserve reuse of the loader's hash for an unscoped source.
	if ctx.DataHash == "" || ctx.Repo != "" {
		ctx.DataHash = analysis.ComputeDataHash(ctx.Issues)
	}
	ctx.DataHashMatchesIssues = true
	if ctx.LabelScope != "" {
		sg := analysis.ComputeLabelSubgraph(ctx.Issues, ctx.LabelScope)
		ctx.CandidateIDs = make(map[string]bool, len(sg.CoreIssues))
		coreVelocity := make([]model.Issue, 0, len(sg.CoreIssues))
		for _, id := range sg.CoreIssues {
			ctx.CandidateIDs[id] = true
			if issue, ok := sg.IssueMap[id]; ok {
				coreVelocity = append(coreVelocity, issue)
			}
		}
		ctx.RecipeVelocityIssues = coreVelocity
		ctx.HasRecipeVelocityScope = true
		// Label neighbors remain analysis context, not work candidates. An
		// unmatched label is an empty selection with its source envelope intact.
		ctx.Issues = make([]model.Issue, 0, len(sg.AllIssues))
		for _, id := range sg.AllIssues {
			if issue, ok := sg.IssueMap[id]; ok {
				ctx.Issues = append(ctx.Issues, issue)
			}
		}
		ctx.DataHashMatchesIssues = false
	}
	// W36-5 / P28-A2: Extract --graph-root descendant subgraph BEFORE recipe.Apply so
	// ctx.PreRecipeIssues is strictly scoped to the subgraph (preventing repo-wide leaks
	// in ctx.GraphIssues()) and recipe View.MaxItems cannot be starved by out-of-epic issues.
	if rootID := strings.TrimSpace(ctx.GraphRoot); rootID != "" {
		rootSource := ctx.GraphRootSourceIssues()
		subgraphIssues, found := extractScopedGraphRootIssues(ctx, rootSource, rootID)
		if !found {
			return RobotContext{}, fmt.Errorf("Root issue not found: %s", rootID)
		}
		subSet := make(map[string]bool, len(subgraphIssues))
		for _, iss := range subgraphIssues {
			subSet[iss.ID] = true
		}
		if ctx.CandidateIDs == nil {
			ctx.CandidateIDs = subSet
		} else {
			intersected := make(map[string]bool, len(subSet))
			for id := range subSet {
				if ctx.CandidateIDs[id] {
					intersected[id] = true
				}
			}
			ctx.CandidateIDs = intersected
		}
		ctx.Issues = subgraphIssues
		ctx.RecipeVelocityIssues = filterVelocityIssuesToSubgraph(ctx.VelocityIssues(), subgraphIssues, rootID)
		ctx.HasRecipeVelocityScope = true
		ctx.DataHash = analysis.ComputeDataHash(subgraphIssues)
		ctx.DataHashMatchesIssues = false
	}
	ctx.PreRecipeIssues = append([]model.Issue(nil), ctx.Issues...)
	if r != nil {
		metrics := recipeMetricsForContext(ctx, fullSource, r)
		metrics.Readiness = ctx.Readiness
		recipeIssues := ctx.Issues
		if ctx.CandidateIDs != nil {
			recipeIssues = make([]model.Issue, 0, len(ctx.CandidateIDs))
			for _, issue := range ctx.Issues {
				if ctx.CandidateIDs[issue.ID] {
					recipeIssues = append(recipeIssues, issue)
				}
			}
		}
		applied, err := recipe.Apply(recipeIssues, metrics, r, ctx.ReferenceNow())
		if err != nil {
			return RobotContext{}, fmt.Errorf("recipe %s: %w", r.Name, err)
		}
		nextCandidates := make(map[string]bool, len(applied))
		for _, iss := range applied {
			if ctx.CandidateIDs == nil || ctx.CandidateIDs[iss.ID] {
				nextCandidates[iss.ID] = true
			}
		}
		unblockRecipe := recipe.Recipe{
			Name: r.Name,
			Filters: recipe.FilterConfig{
				Type:        r.Filters.Type,
				Assignee:    r.Filters.Assignee,
				Repo:        r.Filters.Repo,
				Tags:        r.Filters.Tags,
				ExcludeTags: r.Filters.ExcludeTags,
				IDPrefix:    r.Filters.IDPrefix,
			},
		}
		unblockIssues, uErr := recipe.Apply(recipeIssues, recipe.Metrics{}, &unblockRecipe, ctx.ReferenceNow())
		if uErr != nil {
			unblockIssues = recipeIssues
		}
		unblockIDs := make(map[string]bool, len(nextCandidates))
		allowsNonClosed := len(r.Filters.Status) == 0 || recipeStatusListAllowsNonClosed(r.Filters.Status)
		if allowsNonClosed {
			for _, iss := range unblockIssues {
				if iss.Status.IsClosed() || iss.Status.IsTombstone() {
					continue
				}
				unblockIDs[iss.ID] = true
			}
		}
		for id := range nextCandidates {
			unblockIDs[id] = true
		}
		// Preserve fail-closed [R2-D4] semantics while supporting status:closed (release-cut/closed)
		// and domain-filtered (type/tags/assignee/id_prefix) recipes on epic roots whenever either
		// descendants matched (len(nextCandidates) > 0), rootID is in unblockIDs, or rootID matches
		// the recipe's status+domain scope (P29-2).
		if rootID := strings.TrimSpace(ctx.GraphRoot); rootID != "" && len(nextCandidates) == 0 && !unblockIDs[rootID] {
			rootScopeRecipe := recipe.Recipe{
				Name: r.Name,
				Filters: recipe.FilterConfig{
					Status:      r.Filters.Status,
					Type:        r.Filters.Type,
					Assignee:    r.Filters.Assignee,
					Repo:        r.Filters.Repo,
					Tags:        r.Filters.Tags,
					ExcludeTags: r.Filters.ExcludeTags,
					IDPrefix:    r.Filters.IDPrefix,
				},
			}
			rootMatched := false
			if matched, mErr := recipe.Apply(recipeIssues, recipe.Metrics{}, &rootScopeRecipe, ctx.ReferenceNow()); mErr == nil {
				for _, iss := range matched {
					if iss.ID == rootID {
						rootMatched = true
						break
					}
				}
			}
			if !rootMatched {
				return RobotContext{}, fmt.Errorf("Root issue not found: %s", rootID)
			}
		}

		velFilters := r.Filters
		velFilters.Status = nil
		velFilters.Actionable = nil
		velFilters.HasBlockers = nil
		velFilters.UpdatedAfter = ""
		velFilters.UpdatedBefore = ""
		velRecipe := recipe.Recipe{
			Name:    r.Name,
			Filters: velFilters,
		}
		velIssues, vErr := recipe.Apply(recipeIssues, recipe.Metrics{}, &velRecipe, ctx.ReferenceNow())
		if vErr != nil {
			velIssues = recipeIssues
		}

		ctx.CandidateIDs = nextCandidates
		ctx.RecipeUnblockIDs = unblockIDs
		ctx.RecipeVelocityIssues = velIssues
		ctx.HasRecipeVelocityScope = true
		ctx.Issues = applied
		ctx.DataHashMatchesIssues = false
	}
	// Label health describes the final intersection, including an empty one,
	// while retaining external cross-label neighbor edges and full readiness.
	if ctx.LabelScope != "" {
		labelBaseIssues := fullSource
		if ctx.Repo != "" {
			labelBaseIssues = filterByRepo(fullSource, ctx.Repo)
		}
		allHealth := analysis.ComputeAllLabelHealthWithScope(labelBaseIssues, analysis.DefaultLabelHealthConfig(), ctx.ReferenceNow(), nil, ctx.Readiness, ctx.CandidateIDs)
		for i := range allHealth.Labels {
			if allHealth.Labels[i].Label == ctx.LabelScope {
				ctx.LabelContext = &allHealth.Labels[i]
				break
			}
		}
	}
	return ctx, nil
}

// reloadWorkspaceForUI repeats startup source loading and CLI scoping without
// printing into the terminal while Bubble Tea is rendering. The recipe remains
// a UI selection, so its picker can still reach all rows in the CLI scope.
func reloadWorkspaceForUI(ctx context.Context, configPath, label, repo string) (ui.SourceReloadResult, error) {
	res, _, err := reloadWorkspaceForUIWithPaths(ctx, configPath, label, repo)
	return res, err
}

func reloadWorkspaceForUIWithPaths(ctx context.Context, configPath, label, repo string, graphRoot ...string) (ui.SourceReloadResult, []string, error) {
	if err := ctx.Err(); err != nil {
		return ui.SourceReloadResult{}, nil, err
	}
	config, err := workspace.LoadConfig(configPath)
	if err != nil {
		return ui.SourceReloadResult{}, nil, fmt.Errorf("reload workspace config: %w", err)
	}
	aggregate := workspace.NewAggregateLoader(config, workspace.ResolveWorkspaceBaseDir(configPath))
	aggregate.SetLogger(nil)
	issues, results, err := aggregate.LoadAll(ctx)
	if err != nil {
		return ui.SourceReloadResult{}, nil, fmt.Errorf("reload workspace: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return ui.SourceReloadResult{}, nil, err
	}
	authority := robotWorkspaceAuthority(results)
	watchPaths := tuiWorkspaceWatchPaths(RobotContext{SourceAuthority: authority}, configPath)
	var warnings, tombstoneIDs []string
	for _, source := range authority.Sources {
		if source.Error != "" {
			warnings = append(warnings, boundedSourceMessage(source.Name+": "+source.Error))
		}
		for _, warning := range source.Warnings {
			warnings = append(warnings, boundedSourceMessage(source.Name+": "+warning))
		}
	}
	if !authority.ClaimSafe {
		for i := range issues {
			if issues[i].Origin != nil {
				issues[i].Origin.ReadOnlyReason = "source authority is incomplete or stale"
			}
		}
	}
	for _, result := range results {
		if result.Error == nil {
			tombstoneIDs = append(tombstoneIDs, result.TombstoneIDs...)
		}
	}
	rootScope := ""
	if len(graphRoot) > 0 {
		rootScope = strings.TrimSpace(graphRoot[0])
	}
	readiness := model.NewReadinessIndex(issuesWithTombstones(issues, tombstoneIDs))
	scoped, err := scopeLoadedIssues(RobotContext{
		Issues: issues, Readiness: readiness, LabelScope: label, Repo: repo, GraphRoot: rootScope,
	}, nil)
	if err != nil {
		return ui.SourceReloadResult{}, watchPaths, err
	}
	if err := ctx.Err(); err != nil {
		return ui.SourceReloadResult{}, watchPaths, err
	}
	summary := workspace.Summarize(results)
	sprints, sprintErr := loadSprintsForContext(RobotContext{
		Issues:          issues,
		FullIssues:      issues,
		Readiness:       readiness,
		LabelScope:      label,
		Repo:            repo,
		SourceKind:      "workspace",
		SourceAuthority: authority,
	}, workspace.ResolveWorkspaceBaseDir(configPath))
	return ui.SourceReloadResult{
		Issues:              scoped.Issues,
		Authority:           readiness,
		CandidateIDs:        scoped.CandidateIDs,
		LabelFilter:         strings.TrimSpace(label),
		RepoFilter:          strings.TrimSpace(repo),
		Warnings:            warnings,
		Sprints:             sprints,
		SprintsLoaded:       sprintErr == nil,
		AuthorityIncomplete: !authority.ClaimSafe,
		Workspace: &ui.WorkspaceInfo{
			Enabled:      true,
			RepoCount:    summary.TotalRepos,
			FailedCount:  summary.FailedRepos,
			TotalIssues:  summary.TotalIssues,
			RepoPrefixes: summary.RepoPrefixes,
			Repos:        uiWorkspaceReposFromAuthority(authority),
		},
	}, watchPaths, nil
}

func uiWorkspaceReposFromAuthority(authority *RobotSourceAuthority) []ui.WorkspaceRepoTarget {
	if authority == nil || len(authority.Sources) == 0 {
		return nil
	}
	repos := make([]ui.WorkspaceRepoTarget, 0, len(authority.Sources))
	for _, src := range authority.Sources {
		if src.Status == "disabled" || src.Status == "failed" {
			continue
		}
		repoPath := strings.TrimSpace(src.RepoRoot)
		beadsDir := resolveSourceBeadsDir(src)
		if repoPath == "" && beadsDir != "" {
			repoPath = filepath.Dir(beadsDir)
		}
		if repoPath == "" {
			repoPath = strings.TrimSpace(src.RepoPath)
		}
		repos = append(repos, ui.WorkspaceRepoTarget{
			Name:     src.Name,
			Path:     repoPath,
			BeadsDir: beadsDir,
			Prefix:   src.RepoPrefix,
			Revision: strings.TrimSpace(src.AsOfCommit),
		})
	}
	return repos
}

func summarizeWorkspaceSources(sources []RobotSourceReport) *workspace.LoadSummary {
	summary := &workspace.LoadSummary{
		TotalRepos: len(sources),
	}
	for _, src := range sources {
		switch src.Status {
		case "disabled":
			summary.DisabledRepos++
		case "failed":
			summary.FailedRepos++
			summary.FailedRepoNames = append(summary.FailedRepoNames, src.Name)
		default:
			summary.SuccessfulRepos++
			summary.TotalIssues += src.Visible
			if src.RepoPrefix != "" {
				summary.RepoPrefixes = append(summary.RepoPrefixes, src.RepoPrefix)
			}
		}
	}
	return summary
}

func newScopedSnapshotForCLI(issues []model.Issue, readiness *model.ReadinessIndex, candidateIDs map[string]bool, timestamp time.Time, revision string, forceFullAnalysis bool) *analysis.Snapshot {
	if readiness == nil {
		readiness = model.NewReadinessIndex(issues)
	}
	analyzer := analysis.NewAnalyzer(issues)
	analyzer.SetReadinessScope(readiness, candidateIDs)
	refTime := timestamp
	if refTime.IsZero() {
		refTime = robotNow()
	}
	analyzer.SetNow(refTime)
	if forceFullAnalysis {
		fullCfg := analysis.FullAnalysisConfig()
		analyzer.SetConfig(&fullCfg)
	}
	stats := analyzer.Analyze()
	snapIssues := issues
	if candidateIDs != nil {
		snapIssues = make([]model.Issue, 0, len(candidateIDs))
		for _, issue := range issues {
			if candidateIDs[issue.ID] {
				snapIssues = append(snapIssues, issue)
			}
		}
		scopedNodes, scopedEdges, scopedDensity := scopedGraphTotalsForCLI(issues, &stats, candidateIDs)
		stats.NodeCount = scopedNodes
		stats.EdgeCount = scopedEdges
		stats.Density = scopedDensity
	}
	snap := &analysis.Snapshot{
		Timestamp: timestamp,
		Revision:  revision,
		Issues:    snapIssues,
		Stats:     &stats,
	}
	snap.ComputeScopedCounts(readiness, refTime, analyzer.IsCandidate)
	return snap
}

func loadWorkspaceHistoricalAsOf(configPath, ref, repoFilter string) ([]model.Issue, []model.Issue, []RobotSourceReport, []string, *workspace.LoadSummary, string, time.Time, error) {
	wsCfg, err := workspace.LoadConfig(configPath)
	if err != nil {
		return nil, nil, nil, nil, nil, "", time.Time{}, fmt.Errorf("loading workspace config: %w", err)
	}
	baseDir := workspace.ResolveWorkspaceBaseDir(configPath)
	agg := workspace.NewAggregateLoader(wsCfg, baseDir)
	agg.SetLogger(nil)
	repos, err := agg.ResolvedRepos()
	if err != nil {
		return nil, nil, nil, nil, nil, "", time.Time{}, fmt.Errorf("resolving workspace repositories: %w", err)
	}
	knownPrefixes := make(map[string]bool, len(repos))
	var seedSources []RobotSourceReport
	enabledCount := 0
	for _, repo := range repos {
		prefix := repo.GetPrefix()
		if !repo.IsEnabled() {
			seedSources = append(seedSources, RobotSourceReport{
				Name:       repo.GetName(),
				RepoPath:   repo.Path,
				RepoPrefix: prefix,
				Status:     "disabled",
			})
			continue
		}
		enabledCount++
		if prefix != "" {
			knownPrefixes[prefix] = true
		}
		repoRoot := repo.Path
		if !filepath.IsAbs(repoRoot) {
			repoRoot = filepath.Join(baseDir, repoRoot)
		}
		repoRoot = filepath.Clean(repoRoot)
		beadsTarget := repo.GetBeadsPath()
		if !filepath.IsAbs(beadsTarget) {
			beadsTarget = filepath.Join(repoRoot, beadsTarget)
		}
		beadsTarget = filepath.Clean(beadsTarget)
		beadsDir, _ := loader.ResolveBeadsDir(beadsTarget)
		if beadsDir == "" {
			beadsDir = beadsTarget
		}
		sourceRepo := strings.ToLower(strings.TrimRight(strings.TrimSpace(prefix), "-:_"))
		if sourceRepo == "" {
			sourceRepo = strings.ToLower(strings.TrimSpace(repo.GetName()))
		}
		seedSources = append(seedSources, RobotSourceReport{
			Name:       repo.GetName(),
			RepoPath:   repo.Path,
			RepoRoot:   repoRoot,
			RepoPrefix: prefix,
			SourceRepo: sourceRepo,
			SourcePath: filepath.Join(beadsDir, "issues.jsonl"),
			SourceKind: "git",
			Status:     "loaded",
		})
	}
	if enabledCount == 0 {
		return nil, nil, seedSources, nil, summarizeWorkspaceSources(seedSources), "", time.Time{}, fmt.Errorf("no enabled repositories in workspace")
	}
	seedAuth := newRobotSourceAuthority(seedSources)
	allIssues, authIssues, resolvedSources, tombstones, firstRev, latestTime, histErr := loadWorkspaceHistoricalFromAuthority(seedAuth, knownPrefixes, ref, repoFilter)
	return allIssues, authIssues, resolvedSources, tombstones, summarizeWorkspaceSources(resolvedSources), firstRev, latestTime, histErr
}

func loadWorkspaceHistoricalDiffSource(ctx RobotContext, ref string) ([]model.Issue, []model.Issue, string, time.Time, error) {
	if ctx.SourceAuthority == nil || len(ctx.SourceAuthority.Sources) == 0 {
		return nil, nil, "", time.Time{}, fmt.Errorf("no workspace sources available")
	}
	knownPrefixes := make(map[string]bool, len(ctx.SourceAuthority.Sources))
	for _, s := range ctx.SourceAuthority.Sources {
		if s.RepoPrefix != "" {
			knownPrefixes[s.RepoPrefix] = true
		}
	}
	allIssues, authIssues, _, _, firstRev, latestTime, err := loadWorkspaceHistoricalFromAuthority(ctx.SourceAuthority, knownPrefixes, ref, ctx.Repo)
	return allIssues, authIssues, firstRev, latestTime, err
}

func loadWorkspaceHistoricalFromAuthority(authority *RobotSourceAuthority, knownPrefixes map[string]bool, ref, repoFilter string) ([]model.Issue, []model.Issue, []RobotSourceReport, []string, string, time.Time, error) {
	if authority == nil || len(authority.Sources) == 0 {
		return nil, nil, nil, nil, "", time.Time{}, fmt.Errorf("no workspace sources available")
	}
	hasRepoFilter := strings.TrimSpace(repoFilter) != ""
	var (
		allIssues          []model.Issue
		authIssues         []model.Issue
		resolvedSources    []RobotSourceReport
		tombstoneIDs       []string
		firstRev           string
		latestTime         time.Time
		loadedRepos        int
		matchedLoadedRepos int
	)
	issueSource := make(map[string]string)
	for _, src := range authority.Sources {
		if src.Status == "disabled" {
			resolvedSources = append(resolvedSources, src)
			continue
		}
		matchesFilter := !hasRepoFilter || sourceMatchesRepoFilter(src, repoFilter)
		beadsDir := resolveSourceBeadsDir(src)
		repoPath := strings.TrimSpace(src.RepoRoot)
		if repoPath == "" && beadsDir != "" {
			repoPath = filepath.Dir(beadsDir)
		}
		if repoPath == "" {
			continue
		}
		var gl *loader.GitLoader
		if beadsDir != "" {
			gl = loader.NewGitLoaderWithBeadsDir(repoPath, beadsDir)
		} else {
			gl = loader.NewGitLoader(repoPath)
		}
		hist, err := gl.LoadAtWithReport(ref)
		histSrc := src
		histSrc.SourceKind = "git"
		if hist.SourcePath != "" {
			if filepath.IsAbs(hist.SourcePath) {
				histSrc.SourcePath = filepath.Clean(hist.SourcePath)
			} else if beadsDir != "" {
				histSrc.SourcePath = filepath.Join(beadsDir, filepath.Base(hist.SourcePath))
			} else {
				histSrc.SourcePath = filepath.Join(repoPath, filepath.FromSlash(hist.SourcePath))
			}
		}
		if hist.CommitSHA != "" {
			histSrc.AsOfCommit = hist.CommitSHA
			histSrc.SourcePath += "@" + hist.CommitSHA
		}
		if err != nil {
			repoName := src.Name
			if repoName == "" {
				repoName = repoPath
			}
			histSrc.Status = "failed"
			histSrc.Error = err.Error()
			resolvedSources = append(resolvedSources, histSrc)
			if matchesFilter {
				return nil, nil, resolvedSources, nil, "", time.Time{}, fmt.Errorf("resolving %s in workspace repo %s: %w", ref, repoName, err)
			}
			continue
		}
		histSrc.Status = "loaded"
		histSrc.Error = ""
		histSrc.DataHash = sourceIssuesHash(hist.Issues, hist.TombstoneIDs)
		histSrc.Valid = hist.ParseStats.Valid
		histSrc.Errors = hist.ParseStats.Errors
		histSrc.Skipped = hist.ParseStats.Skipped
		histSrc.Visible = len(hist.Issues)
		histSrc.Tombstones = len(hist.TombstoneIDs)
		histSrc.Warnings = hist.Warnings
		histSrc.WarningCount = hist.ParseStats.Errors
		resolvedSources = append(resolvedSources, histSrc)
		loadedRepos++
		if matchesFilter {
			matchedLoadedRepos++
			if firstRev == "" && hist.CommitSHA != "" {
				firstRev = hist.CommitSHA
			}
			if hist.CommitTime.After(latestTime) {
				latestTime = hist.CommitTime
			}
		}
		repoIdentity := src.Name
		if repoIdentity == "" {
			repoIdentity = repoPath
		}
		prefix := src.RepoPrefix
		localRawIDs := make(map[string]bool, len(hist.Issues)+len(hist.TombstoneIDs))
		for _, iss := range hist.Issues {
			localRawIDs[iss.ID] = true
		}
		for _, tid := range hist.TombstoneIDs {
			localRawIDs[tid] = true
		}
		for _, iss := range hist.Issues {
			cloned := iss.Clone()
			localID := cloned.ID
			if prefix != "" {
				cloned.ID = workspace.QualifyID(cloned.ID, prefix)
				for _, dep := range cloned.Dependencies {
					if dep == nil {
						continue
					}
					dep.IssueID = workspace.QualifyID(dep.IssueID, prefix)
					if localRawIDs[dep.DependsOnID] || !hasAnyRepoPrefix(dep.DependsOnID, knownPrefixes) {
						dep.DependsOnID = workspace.QualifyID(dep.DependsOnID, prefix)
					}
				}
			}
			if prev, dup := issueSource[cloned.ID]; dup && prev != repoIdentity {
				return nil, nil, resolvedSources, nil, "", time.Time{}, fmt.Errorf("workspace namespacing produced duplicate issue ID %q (%s and %s)", cloned.ID, prev, repoIdentity)
			}
			issueSource[cloned.ID] = repoIdentity
			if src.SourceRepo != "" {
				cloned.SourceRepo = src.SourceRepo
			}
			cloned.Origin = &model.IssueOrigin{
				LocalID:          localID,
				TrackerDirectory: beadsDir,
				WorkingDirectory: repoPath,
				ReadOnlyReason:   "historical snapshot",
			}
			allIssues = append(allIssues, cloned)
			authIssues = append(authIssues, cloned)
		}
		for _, tid := range hist.TombstoneIDs {
			qid := tid
			if prefix != "" {
				qid = workspace.QualifyID(tid, prefix)
			}
			if prev, dup := issueSource[qid]; dup && prev != repoIdentity {
				return nil, nil, resolvedSources, nil, "", time.Time{}, fmt.Errorf("workspace namespacing produced duplicate tombstone ID %q (%s and %s)", qid, prev, repoIdentity)
			}
			issueSource[qid] = repoIdentity
			tombstoneIDs = append(tombstoneIDs, qid)
			authIssues = append(authIssues, model.Issue{ID: qid, Status: model.StatusTombstone, SourceRepo: src.SourceRepo})
		}
	}
	if loadedRepos == 0 || (hasRepoFilter && matchedLoadedRepos == 0) {
		return nil, nil, resolvedSources, nil, "", time.Time{}, fmt.Errorf("no workspace repositories resolved %s", ref)
	}
	if firstRev == "" {
		for _, src := range resolvedSources {
			if src.AsOfCommit != "" {
				firstRev = src.AsOfCommit
				break
			}
		}
	}
	if firstRev == "" {
		firstRev = ref
	}
	return allIssues, authIssues, resolvedSources, tombstoneIDs, firstRev, latestTime, nil
}

func reloadSingleRepoAutoDiscoverForUI(ctx context.Context, projectDir string, fallbackSource datasource.DataSource, fallbackDegraded bool, label, repo string, graphRoot ...string) (ui.SourceReloadResult, error) {
	if err := ctx.Err(); err != nil {
		return ui.SourceReloadResult{}, err
	}
	loaded, err := datasource.LoadIssuesSilent(projectDir)
	if err != nil {
		if fallbackSource.Path != "" {
			return reloadSingleRepoForUIWithDegraded(ctx, fallbackSource, fallbackDegraded, label, repo, graphRoot...)
		}
		return ui.SourceReloadResult{}, fmt.Errorf("reload beads source: %w", err)
	}
	degraded := loaded.Report.Stale || len(loaded.Report.AuthorityWarnings) > 0
	return buildSingleRepoReloadResult(ctx, loaded, degraded, label, repo, graphRoot...)
}

func tuiWorkspaceWatchPaths(ctx RobotContext, workspaceConfigPath string) []string {
	var paths []string
	if workspaceConfigPath != "" {
		paths = append(paths, workspaceConfigPath)
	}
	if ctx.SourceAuthority != nil {
		for _, source := range ctx.SourceAuthority.Sources {
			if source.Status == "disabled" {
				continue
			}
			paths = append(paths, source.WatchPaths...)
			if source.Status == "loaded" && source.SourcePath != "" {
				paths = append(paths, source.SourcePath)
			}
			if beadsDir := resolveSourceBeadsDir(source); beadsDir != "" {
				paths = append(paths, filepath.Join(beadsDir, loader.SprintsFileName))
			}
		}
	}
	return paths
}

func tuiSingleRepoSiblingWatchPaths(ctx RobotContext, primaryPath string) []string {
	var paths []string
	if ctx.SourceAuthority != nil {
		for _, source := range ctx.SourceAuthority.Sources {
			paths = append(paths, source.WatchPaths...)
		}
	}
	if primaryPath != "" {
		beadsDir := filepath.Dir(primaryPath)
		paths = append(paths,
			primaryPath,
			filepath.Join(beadsDir, "beads.db"),
			filepath.Join(beadsDir, "issues.jsonl"),
			filepath.Join(beadsDir, "beads.jsonl"),
			filepath.Join(beadsDir, loader.SprintsFileName),
		)
	}
	return paths
}

type tuiExternalWatcherSet struct {
	mu       sync.Mutex
	stopped  bool
	changeCh chan struct{}
	watchers map[string]*watcher.Watcher
}

func newTUIExternalWatcherSet() *tuiExternalWatcherSet {
	return &tuiExternalWatcherSet{
		changeCh: make(chan struct{}, 1),
		watchers: make(map[string]*watcher.Watcher),
	}
}

func (s *tuiExternalWatcherSet) notify() {
	select {
	case s.changeCh <- struct{}{}:
	default:
	}
}

func (s *tuiExternalWatcherSet) HasWatchers() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.stopped && len(s.watchers) > 0
}

func (s *tuiExternalWatcherSet) ChangeCh() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil
	}
	return s.changeCh
}

func (s *tuiExternalWatcherSet) Sync(paths []string, skipPath string) {
	var skipAbs string
	if skipPath != "" {
		if abs, err := filepath.Abs(skipPath); err == nil {
			skipAbs = abs
		}
	}
	wanted := make(map[string]bool, len(paths))
	var ordered []string
	for _, raw := range paths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			continue
		}
		if skipAbs != "" && abs == skipAbs {
			continue
		}
		if !wanted[abs] {
			wanted[abs] = true
			ordered = append(ordered, abs)
		}
	}
	sort.Strings(ordered)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	for _, path := range ordered {
		if s.watchers[path] != nil {
			continue
		}
		w, err := watcher.NewWatcher(path,
			watcher.WithDebounceDuration(200*time.Millisecond),
			watcher.WithOnChange(s.notify),
			watcher.WithOnError(func(error) { s.notify() }),
		)
		if err != nil {
			continue
		}
		if err := w.Start(); err != nil {
			continue
		}
		s.watchers[path] = w
	}
	for path, w := range s.watchers {
		if !wanted[path] {
			w.Stop()
			delete(s.watchers, path)
		}
	}
}

func (s *tuiExternalWatcherSet) Status() ui.ExternalWatcherStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st ui.ExternalWatcherStatus
	for _, w := range s.watchers {
		if !w.IsPolling() {
			continue
		}
		st.Polling = true
		fsType := w.FilesystemType()
		if fsType != watcher.FSTypeUnknown && fsType != watcher.FSTypeLocal && (st.Filesystem == watcher.FSTypeUnknown || st.Filesystem == watcher.FSTypeLocal) {
			st.Filesystem = fsType
		}
		if iv := w.PollInterval(); iv > 0 && (st.PollInterval == 0 || iv < st.PollInterval) {
			st.PollInterval = iv
		}
	}
	return st
}

func (s *tuiExternalWatcherSet) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	watchers := make([]*watcher.Watcher, 0, len(s.watchers))
	for path, w := range s.watchers {
		watchers = append(watchers, w)
		delete(s.watchers, path)
	}
	s.mu.Unlock()
	for _, w := range watchers {
		w.Stop()
	}
}

func startExternalTUIWatchers(paths []string, skipPath string) (<-chan struct{}, func()) {
	set := newTUIExternalWatcherSet()
	set.Sync(paths, skipPath)
	if !set.HasWatchers() {
		set.Stop()
		return nil, func() {}
	}
	return set.ChangeCh(), set.Stop
}

func reloadSingleRepoForUI(ctx context.Context, source datasource.DataSource, label, repo string) (ui.SourceReloadResult, error) {
	return reloadSingleRepoForUIWithDegraded(ctx, source, false, label, repo)
}

func reloadSingleRepoForUIWithDegraded(ctx context.Context, source datasource.DataSource, sourceDegraded bool, label, repo string, graphRoot ...string) (ui.SourceReloadResult, error) {
	if err := ctx.Err(); err != nil {
		return ui.SourceReloadResult{}, err
	}
	if source.Type == datasource.SourceTypeSQLite {
		if err := datasource.ValidateSource(&source); err != nil {
			return ui.SourceReloadResult{}, fmt.Errorf("reload beads source: %w", err)
		}
	}
	loaded, err := datasource.LoadFromSourceSilent(source)
	if err != nil {
		return ui.SourceReloadResult{}, fmt.Errorf("reload beads source: %w", err)
	}
	return buildSingleRepoReloadResult(ctx, loaded, sourceDegraded, label, repo, graphRoot...)
}

func buildSingleRepoReloadResult(ctx context.Context, loaded datasource.LoadResult, sourceDegraded bool, label, repo string, graphRoot ...string) (ui.SourceReloadResult, error) {
	if err := ctx.Err(); err != nil {
		return ui.SourceReloadResult{}, err
	}
	authority := newRobotSourceAuthority([]RobotSourceReport{robotSourceFromLoad(loaded, nil)})
	var warnings []string
	for _, src := range authority.Sources {
		if src.Error != "" {
			warnings = append(warnings, boundedSourceMessage(src.Error))
		}
		for _, w := range src.Warnings {
			warnings = append(warnings, boundedSourceMessage(w))
		}
	}
	claimSafe := authority.ClaimSafe && !sourceDegraded
	if !claimSafe {
		for i := range loaded.Issues {
			if loaded.Issues[i].Origin != nil && loaded.Issues[i].Origin.ReadOnlyReason == "" {
				loaded.Issues[i].Origin.ReadOnlyReason = "source authority is incomplete or stale"
			}
		}
	}
	rootScope := ""
	if len(graphRoot) > 0 {
		rootScope = strings.TrimSpace(graphRoot[0])
	}
	readiness := model.NewReadinessIndex(issuesWithTombstones(loaded.Issues, loaded.Report.TombstoneIDs))
	scoped, err := scopeLoadedIssues(RobotContext{
		Issues: loaded.Issues, Readiness: readiness, LabelScope: label, Repo: repo, GraphRoot: rootScope,
	}, nil)
	if err != nil {
		return ui.SourceReloadResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ui.SourceReloadResult{}, err
	}
	return ui.SourceReloadResult{
		Issues:              scoped.Issues,
		Authority:           readiness,
		CandidateIDs:        scoped.CandidateIDs,
		LabelFilter:         strings.TrimSpace(label),
		RepoFilter:          strings.TrimSpace(repo),
		Warnings:            warnings,
		AuthorityIncomplete: !claimSafe,
		SourcePath:          loaded.Source.Path,
		SourceDegraded:      sourceDegraded,
	}, nil
}

// applyRecipe is the CLI's entry point into the shared recipe engine
// (recipe.Apply): it narrows and orders issues with r, computing graph metrics
// and triage scores only when r's sort chain reads them. The result is a new
// slice; the caller's issues are untouched.
func applyRecipe(issues []model.Issue, r *recipe.Recipe) ([]model.Issue, error) {
	if r == nil {
		return issues, nil
	}
	return recipe.Apply(issues, recipeMetrics(issues, r), r, robotNow())
}

// recipeMetrics computes only the metric sources r needs. Scores are taken
// over every issue handed in, so a blocker hidden by the recipe's filters still
// feeds the PageRank/betweenness of what remains, exactly as the TUI's stats do.
func recipeMetrics(issues []model.Issue, r *recipe.Recipe) recipe.Metrics {
	return recipeMetricsForContext(RobotContext{Readiness: model.NewReadinessIndex(issues)}, issues, r)
}

func recipeMetricsForContext(ctx RobotContext, issues []model.Issue, r *recipe.Recipe) recipe.Metrics {
	var metrics recipe.Metrics
	if r == nil {
		return metrics
	}
	needsGraph := r.NeedsGraphMetrics()
	needsTriage := r.NeedsTriageScores()
	needsRisk := r.NeedsRiskScores()
	needsETA := r.NeedsETAScores()
	needsSlack := r.NeedsSlackScores()
	needsKCore := r.NeedsKCoreScores()
	if !needsGraph && !needsTriage && !needsRisk && !needsETA && !needsSlack && !needsKCore {
		return metrics
	}
	now := ctx.ReferenceNow()
	analyzer := analysis.NewAnalyzer(issues)
	analyzer.SetNow(now)
	if ctx.Readiness != nil {
		analyzer.SetReadinessScope(ctx.Readiness, nil)
	}
	if _, w := loadRobotFeedbackForContext(ctx); w != nil {
		analyzer.SetWeights(*w)
	}
	var stats *analysis.GraphStats
	if ctx.ForceFullAnalysis {
		fullCfg := analysis.FullAnalysisConfig()
		analyzer.SetConfig(&fullCfg)
		stats = analyzer.AnalyzeAsyncWithConfig(context.Background(), fullCfg)
	} else {
		stats = analyzer.AnalyzeAsync(context.Background())
	}
	stats.WaitForPhase2()
	if needsGraph {
		metrics.Graph = stats
	}
	if needsSlack {
		metrics.Slack = stats.Slack()
	}
	if needsKCore {
		if activeCore := stats.ActiveCoreNumber(); len(activeCore) > 0 {
			metrics.KCore = activeCore
		} else {
			metrics.KCore = stats.CoreNumber()
		}
	}
	if needsTriage {
		scores := analysis.ComputeTriageScoresFromAnalyzer(analyzer, stats, analysis.ProductionTriageScoringOptions(), now)
		metrics.Triage = make(map[string]float64, len(scores))
		for _, score := range scores {
			metrics.Triage[score.IssueID] = score.TriageScore
		}
	}
	if needsRisk {
		issueMap := make(map[string]model.Issue, len(issues))
		for _, iss := range issues {
			issueMap[iss.ID] = iss
		}
		riskMap := analysis.ComputeAllRiskSignalsWithReadiness(issueMap, stats, analyzer.Readiness(), now)
		metrics.Risk = make(map[string]float64, len(riskMap))
		for id, sig := range riskMap {
			metrics.Risk[id] = sig.CompositeRisk
		}
	}
	if needsETA {
		etaCtx := analysis.NewETAContext(issues, stats, now)
		metrics.ETA = make(map[string]float64, len(issues))
		for _, iss := range issues {
			if iss.Status.IsClosed() || iss.Status.IsTombstone() || iss.IsTemplate || iss.Pinned || iss.Status == model.StatusPinned || iss.Ephemeral {
				continue
			}
			est := etaCtx.EstimateForIssue(iss, 1)
			if est.IssueID != "" {
				metrics.ETA[iss.ID] = est.EstimatedDays
			}
		}
	}
	return metrics
}

// runProfileStartup runs profiled startup analysis and outputs results
func runProfileStartup(issues []model.Issue, loadDuration time.Duration, jsonOutput bool, forceFullAnalysis bool) error {
	return runProfileStartupWithSource(issues, "", loadDuration, jsonOutput, forceFullAnalysis)
}

func runProfileStartupWithSource(issues []model.Issue, sourcePath string, loadDuration time.Duration, jsonOutput bool, forceFullAnalysis bool) error {
	dataPath := strings.TrimSpace(sourcePath)
	if dataPath == "" {
		// Fallback when invoked without an explicit loaded source path
		beadsDir, _ := loader.GetBeadsDir("")
		dataPath, _ = loader.FindJSONLPath(beadsDir)
		if dataPath == "" {
			dataPath = beadsDir
		}
	}

	// Time analyzer construction
	buildStart := time.Now()
	analyzer := analysis.NewAnalyzer(issues)
	buildDuration := time.Since(buildStart)

	// Select config using blocking edge count (matching GraphStats/Analyze)
	var config analysis.AnalysisConfig
	if forceFullAnalysis {
		config = analysis.FullAnalysisConfig()
	} else {
		nodeCount := len(issues)
		edgeCount := 0
		for _, issue := range issues {
			for _, dep := range issue.Dependencies {
				if dep != nil && dep.Type.IsBlocking() {
					edgeCount++
				}
			}
		}
		config = analysis.ConfigForSize(nodeCount, edgeCount)
	}

	// Run profiled analysis
	_, profile := analyzer.AnalyzeWithProfile(config)

	// Add build duration to profile and total so Total reflects full startup analysis
	profile.BuildGraph = buildDuration
	profile.Total += buildDuration

	// Calculate total including load
	totalWithLoad := loadDuration + profile.Total

	if jsonOutput {
		// JSON output
		output := struct {
			GeneratedAt     string                   `json:"generated_at"`
			DataPath        string                   `json:"data_path"`
			LoadJSONL       string                   `json:"load_jsonl"`
			Profile         *analysis.StartupProfile `json:"profile"`
			TotalWithLoad   string                   `json:"total_with_load"`
			Recommendations []string                 `json:"recommendations"`
		}{
			GeneratedAt:     robotNow().Format(time.RFC3339),
			DataPath:        dataPath,
			LoadJSONL:       loadDuration.String(),
			Profile:         profile,
			TotalWithLoad:   totalWithLoad.String(),
			Recommendations: generateProfileRecommendations(profile, loadDuration, totalWithLoad),
		}

		encoder := newRobotEncoder(os.Stdout)
		if err := encoder.Encode(output); err != nil {
			return err
		}
	} else {
		// Human-readable output
		printProfileReport(profile, loadDuration, totalWithLoad)
	}
	return nil
}

// printProfileReport outputs a human-readable startup profile
func printProfileReport(profile *analysis.StartupProfile, loadDuration, totalWithLoad time.Duration) {
	fmt.Println("Startup Profile")
	fmt.Println("===============")
	fmt.Printf("Data: %d issues, %d dependencies, density=%.4f\n\n",
		profile.NodeCount, profile.EdgeCount, profile.Density)

	// Phase 1
	fmt.Println("Phase 1 (blocking):")
	fmt.Printf("  Load JSONL:      %v\n", formatDuration(loadDuration))
	fmt.Printf("  Build graph:     %v\n", formatDuration(profile.BuildGraph))
	fmt.Printf("  Degree:          %v\n", formatDuration(profile.Degree))
	fmt.Printf("  TopoSort:        %v\n", formatDuration(profile.TopoSort))
	fmt.Printf("  Total Phase 1:   %v\n\n", formatDuration(loadDuration+profile.BuildGraph+profile.Phase1))

	// Phase 2
	fmt.Println("Phase 2 (async in normal mode, sync for profiling):")
	printMetricLine("PageRank", profile.PageRank, profile.PageRankTO, profile.Config.ComputePageRank)
	printMetricLine("Betweenness", profile.Betweenness, profile.BetweennessTO, profile.Config.ComputeBetweenness)
	printMetricLine("Eigenvector", profile.Eigenvector, false, profile.Config.ComputeEigenvector)
	printMetricLine("HITS", profile.HITS, profile.HITSTO, profile.Config.ComputeHITS)
	printMetricLine("Critical Path", profile.CriticalPath, false, profile.Config.ComputeCriticalPath)
	printCyclesLine(profile)
	fmt.Printf("  Total Phase 2:   %v\n\n", formatDuration(profile.Phase2))

	// Total
	fmt.Printf("Total startup:     %v\n\n", formatDuration(totalWithLoad))

	// Configuration used
	fmt.Println("Configuration:")
	fmt.Printf("  Size tier: %s\n", getSizeTier(profile.NodeCount))
	skipped := profile.Config.SkippedMetrics()
	if len(skipped) > 0 {
		var names []string
		for _, s := range skipped {
			names = append(names, s.Name)
		}
		fmt.Printf("  Skipped metrics: %s\n", strings.Join(names, ", "))
	} else {
		fmt.Println("  All metrics computed")
	}
	fmt.Println()

	// Recommendations
	recommendations := generateProfileRecommendations(profile, loadDuration, totalWithLoad)
	if len(recommendations) > 0 {
		fmt.Println("Recommendations:")
		for _, rec := range recommendations {
			fmt.Printf("  %s\n", rec)
		}
	}
}

// printMetricLine prints a single metric timing line
func printMetricLine(name string, duration time.Duration, timedOut, computed bool) {
	if !computed {
		fmt.Printf("  %-14s [Skipped]\n", name+":")
		return
	}
	suffix := ""
	if timedOut {
		suffix = " (TIMEOUT)"
	}
	fmt.Printf("  %-14s %v%s\n", name+":", formatDuration(duration), suffix)
}

// printCyclesLine prints the cycles metric line with count
func printCyclesLine(profile *analysis.StartupProfile) {
	if !profile.Config.ComputeCycles {
		fmt.Printf("  %-14s [Skipped]\n", "Cycles:")
		return
	}
	suffix := ""
	if profile.CyclesTO {
		suffix = " (TIMEOUT)"
	} else if profile.CycleCount > 0 {
		suffix = fmt.Sprintf(" (found: %d)", profile.CycleCount)
	} else {
		suffix = " (none)"
	}
	fmt.Printf("  %-14s %v%s\n", "Cycles:", formatDuration(profile.Cycles), suffix)
}

// formatDuration formats a duration for display, right-aligned
func formatDuration(d time.Duration) string {
	if d < time.Millisecond {
		return fmt.Sprintf("%6.2fms", float64(d.Microseconds())/1000)
	}
	return fmt.Sprintf("%6dms", d.Milliseconds())
}

// getSizeTier returns the size tier name based on node count
func getSizeTier(nodeCount int) string {
	switch {
	case nodeCount < 100:
		return "Small (<100 issues)"
	case nodeCount < 500:
		return "Medium (100-500 issues)"
	case nodeCount < 2000:
		return "Large (500-2000 issues)"
	default:
		return "XL (>2000 issues)"
	}
}

// generateProfileRecommendations generates actionable recommendations based on profile
func generateProfileRecommendations(profile *analysis.StartupProfile, loadDuration, totalWithLoad time.Duration) []string {
	var recs []string

	// Check overall startup time
	if totalWithLoad < 500*time.Millisecond {
		recs = append(recs, "✓ Startup within acceptable range (<500ms)")
	} else if totalWithLoad < 1*time.Second {
		recs = append(recs, "✓ Startup acceptable (<1s)")
	} else if totalWithLoad < 2*time.Second {
		// Check if full analysis is being used (no skipped metrics on a large graph)
		if len(profile.Config.SkippedMetrics()) == 0 && profile.NodeCount >= 500 {
			recs = append(recs, "⚠ Startup is slow (1-2s) - if using --force-full-analysis, consider removing it")
		} else {
			recs = append(recs, "⚠ Startup is slow (1-2s)")
		}
	} else {
		recs = append(recs, "⚠ Startup is very slow (>2s) - optimization recommended")
	}

	// Check for timeouts
	if profile.PageRankTO {
		recs = append(recs, "⚠ PageRank timed out - graph may be too large or dense")
	}
	if profile.BetweennessTO {
		recs = append(recs, "⚠ Betweenness timed out - this is expected for large graphs (>500 nodes)")
	}
	if profile.HITSTO {
		recs = append(recs, "⚠ HITS timed out - graph may have convergence issues")
	}
	if profile.CyclesTO {
		recs = append(recs, "⚠ Cycle detection timed out - graph may have many overlapping cycles")
	}

	// Check which metric is taking longest
	if profile.Config.ComputeBetweenness && profile.Betweenness > 0 {
		phase2NoZero := profile.Phase2
		if phase2NoZero > 0 {
			betweennessPercent := float64(profile.Betweenness) / float64(phase2NoZero) * 100
			if betweennessPercent > 50 {
				recs = append(recs, fmt.Sprintf("⚠ Betweenness taking %.0f%% of Phase 2 time - consider skipping for large graphs", betweennessPercent))
			}
		}
	}

	// Check for cycles
	if profile.CycleCount > 0 {
		recs = append(recs, fmt.Sprintf("⚠ Found %d circular dependencies - resolve to improve graph health", profile.CycleCount))
	}

	return recs
}

// filterByRepo filters issues to only include those from a specific repository.
// The filter matches issue IDs that start with the given prefix.
// If the prefix doesn't end with a separator character, it normalizes by checking
// common patterns (prefix-, prefix:, etc.).
func filterByRepo(issues []model.Issue, repoFilter string) []model.Issue {
	if repoFilter == "" {
		return issues
	}

	// Normalize the filter - ensure it's a proper prefix
	filter := repoFilter
	filterLower := strings.ToLower(filter)
	// If filter doesn't end with common separators, try matching as-is or with separators
	needsFlexibleMatch := !strings.HasSuffix(filter, "-") &&
		!strings.HasSuffix(filter, ":") &&
		!strings.HasSuffix(filter, "_")

	var result []model.Issue
	for _, issue := range issues {
		idLower := strings.ToLower(issue.ID)

		// Check if issue ID starts with the filter (case-insensitive)
		if strings.HasPrefix(idLower, filterLower) {
			result = append(result, issue)
			continue
		}

		// If flexible matching is needed, try with common separators
		if needsFlexibleMatch {
			if strings.HasPrefix(idLower, filterLower+"-") ||
				strings.HasPrefix(idLower, filterLower+":") ||
				strings.HasPrefix(idLower, filterLower+"_") {
				result = append(result, issue)
				continue
			}
		}

		// Also check SourceRepo field if set (case-insensitive)
		if issue.SourceRepo != "" && issue.SourceRepo != "." {
			sourceRepoLower := strings.ToLower(issue.SourceRepo)
			if strings.HasPrefix(sourceRepoLower, filterLower) {
				result = append(result, issue)
			}
		}
	}

	return result
}

// buildMetricItems converts a metrics map to a sorted slice of MetricItems
func buildMetricItems(metrics map[string]float64, limit int) []baseline.MetricItem {
	return buildScopedMetricItems(metrics, limit, nil)
}

// buildScopedMetricItems converts a metrics map to a deterministically sorted
// slice of MetricItems, optionally restricting entries to candidateIDs.
func buildScopedMetricItems(metrics map[string]float64, limit int, candidateIDs map[string]bool) []baseline.MetricItem {
	if len(metrics) == 0 {
		return nil
	}

	items := make([]baseline.MetricItem, 0, len(metrics))
	for id, value := range metrics {
		if candidateIDs != nil && !candidateIDs[id] {
			continue
		}
		items = append(items, baseline.MetricItem{ID: id, Value: value})
	}
	if len(items) == 0 {
		return nil
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Value != items[j].Value {
			return items[i].Value > items[j].Value
		}
		return items[i].ID < items[j].ID
	})

	if len(items) > limit {
		items = items[:limit]
	}

	return items
}

// buildAttentionReason creates a human-readable reason for attention score
func buildAttentionReason(score analysis.LabelAttentionScore) string {
	var parts []string

	// High PageRank
	if score.PageRankSum > 0.5 {
		parts = append(parts, "High PageRank")
	}

	// Blocked issues
	if score.BlockedCount > 0 {
		parts = append(parts, fmt.Sprintf("%d blocked", score.BlockedCount))
	}

	// Stale issues
	if score.StaleCount > 0 {
		parts = append(parts, fmt.Sprintf("%d stale", score.StaleCount))
	}

	// Low velocity (VelocityFactor = ClosedLast30Days + 1, so 1.0 means zero closures)
	if score.VelocityFactor <= 1.0 {
		parts = append(parts, "low velocity")
	}

	// If no specific reasons, note the open count
	if len(parts) == 0 {
		return fmt.Sprintf("%d open issues", score.OpenCount)
	}

	return strings.Join(parts, ", ")
}

// ============================================================================
// Static Pages Export Helpers (bv-73f)
// ============================================================================

// copyViewerAssetsWithSubtitle copies embedded viewer HTML/JS/CSS assets and
// applies optional title and subtitle customization to index.html.
func copyViewerAssetsWithSubtitle(bundle *export.Bundle, title, subtitle, projectDir string, noHooks bool) error {
	// Prepare optional hybrid WASM assets before CopyEmbeddedAssetsWithSubtitle
	// binds coi-serviceworker.js's OFFLINE_ASSETS manifest.
	if err := prepareBundleWasmAssets(bundle, projectDir, noHooks); err != nil {
		return err
	}
	return bundle.CopyEmbeddedAssetsWithSubtitle(title, subtitle)
}

// prepareBundleWasmAssets populates wasm/ in bundle before SQLite/JSON metadata
// export runs so ExportBundle records has_hybrid_wasm accurately. Subsequent
// calls on the same *export.Bundle (for example from copyViewerAssetsWithSubtitle)
// are idempotent no-ops.
func prepareBundleWasmAssets(bundle *export.Bundle, projectDir string, noHooks bool) error {
	if bundle == nil || bundle.HybridWasmPrepared() || bundle.HybridWasmEvaluated() {
		return nil
	}
	bundle.MarkHybridWasmEvaluated()

	// 1. Explicit BV_HYBRID_WASM_DIR: fail closed if configured directory is missing or incomplete.
	if explicitDir := strings.TrimSpace(env.HybridWasmDir.Get()); explicitDir != "" {
		jsInfo, jsErr := os.Lstat(filepath.Join(explicitDir, "bv_hybrid_scorer.js"))
		bgInfo, bgErr := os.Lstat(filepath.Join(explicitDir, "bv_hybrid_scorer_bg.wasm"))
		if jsErr != nil || !jsInfo.Mode().IsRegular() || bgErr != nil || !bgInfo.Mode().IsRegular() {
			return fmt.Errorf("BV_HYBRID_WASM_DIR %q does not contain regular files bv_hybrid_scorer.js and bv_hybrid_scorer_bg.wasm", explicitDir)
		}
		if err := copyWasmAssets(explicitDir, bundle, "wasm"); err != nil {
			return fmt.Errorf("copy wasm from BV_HYBRID_WASM_DIR: %w", err)
		}
		bundle.MarkHybridWasmPrepared()
		return nil
	}

	// 2. Explicit BV_BUILD_HYBRID_WASM: build fresh from Rust source before consulting cached .bv/wasm/hybrid.
	if env.BuildHybridWasm.Bool() {
		return maybeBuildHybridWasmAssets(bundle)
	}

	// 3. Project/CWD .bv/wasm/hybrid (suppressed under --no-hooks) and dev viewer_assets/wasm fallback.
	var candidateDirs []string
	seen := make(map[string]bool)
	addCandidate := func(dir string) {
		if strings.TrimSpace(dir) == "" {
			return
		}
		clean := filepath.Clean(dir)
		if !seen[clean] {
			seen[clean] = true
			candidateDirs = append(candidateDirs, clean)
		}
	}
	if !noHooks {
		addLocalHybridDir := func(root string) {
			if strings.TrimSpace(root) == "" {
				return
			}
			// Reject symlinked .bv / .bv/wasm / .bv/wasm/hybrid components so an
			// untrusted repository cannot symlink out of the checkout to exfiltrate
			// arbitrary host JS/WASM files into exported Pages bundles.
			for _, rel := range []string{".bv", filepath.Join(".bv", "wasm"), filepath.Join(".bv", "wasm", "hybrid")} {
				info, lerr := os.Lstat(filepath.Join(root, rel))
				if lerr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
					return
				}
			}
			addCandidate(filepath.Join(root, ".bv", "wasm", "hybrid"))
		}
		addLocalHybridDir(projectDir)
		if cwd, err := os.Getwd(); err == nil && cwd != "" {
			addLocalHybridDir(cwd)
		}
	}
	for _, wasmSrc := range candidateDirs {
		jsInfo, jsErr := os.Lstat(filepath.Join(wasmSrc, "bv_hybrid_scorer.js"))
		bgInfo, bgErr := os.Lstat(filepath.Join(wasmSrc, "bv_hybrid_scorer_bg.wasm"))
		if jsErr == nil && jsInfo.Mode().IsRegular() && bgErr == nil && bgInfo.Mode().IsRegular() {
			if err := copyWasmAssets(wasmSrc, bundle, "wasm"); err != nil {
				return fmt.Errorf("copy wasm: %w", err)
			}
			bundle.MarkHybridWasmPrepared()
			break
		}
	}
	return nil
}

// maybeBuildHybridWasmAssets builds the optional hybrid search scorer with
// wasm-pack when BV_BUILD_HYBRID_WASM is set, publishing the artifacts into
// wasm/ through the held bundle directory. The Rust source lives next
// to the viewer assets in a source checkout (pkg/export/wasm_scorer); the
// embedded assets of a released binary do not carry it, so the checkout must
// be reachable from the working directory.
func maybeBuildHybridWasmAssets(bundle *export.Bundle) error {
	if !env.BuildHybridWasm.Bool() || bundle == nil {
		return nil
	}
	if bundle.HybridWasmPrepared() {
		return nil
	}

	wasmPackPath, err := exec.LookPath("wasm-pack")
	if err != nil {
		return fmt.Errorf("BV_BUILD_HYBRID_WASM is set but wasm-pack was not found in PATH")
	}

	assetsDir := findViewerAssetsDir()
	if assetsDir == "" {
		return fmt.Errorf("BV_BUILD_HYBRID_WASM is set but the source checkout (pkg/export/wasm_scorer) is not reachable from %s", mustGetwd())
	}
	wasmSrc := filepath.Join(assetsDir, "..", "wasm_scorer")
	info, err := os.Stat(wasmSrc)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("hybrid wasm source directory not found at %s", wasmSrc)
	}

	// Stage the build artifacts privately, then publish only browser runtime
	// files through the confined writer (skipping wasm-pack's .gitignore,
	// package.json, and README metadata).
	outDir, err := os.MkdirTemp("", "bv-hybrid-wasm-*")
	if err != nil {
		return fmt.Errorf("create hybrid wasm staging directory: %w", err)
	}
	defer os.RemoveAll(outDir)
	cmd := exec.Command(wasmPackPath, "build", "--release", "--target", "web", "--out-dir", outDir)
	cmd.Dir = wasmSrc
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build hybrid wasm: %w", err)
	}
	if err := copyWasmAssets(outDir, bundle, "wasm"); err != nil {
		return err
	}
	bundle.MarkHybridWasmPrepared()
	return nil
}

// copyWasmAssets copies only the allowlisted regular browser runtime artifacts
// (bv_hybrid_scorer.js and bv_hybrid_scorer_bg.wasm) into dstName inside bundle,
// rejecting symlinks, subdirectories, extra files (.d.ts/arbitrary JS), and
// invalid WASM headers.
func copyWasmAssets(src string, bundle *export.Bundle, dstName string) error {
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !srcInfo.IsDir() {
		return fmt.Errorf("wasm asset source %q is not a directory", src)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	copiedJS := false
	copiedWasm := false
	var dirCreated bool
	for _, entry := range entries {
		entryName := entry.Name()
		srcPath := filepath.Join(src, entryName)
		info, lstatErr := os.Lstat(srcPath)
		if lstatErr != nil {
			return lstatErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink in wasm asset directory: %s", srcPath)
		}
		if entryName != "bv_hybrid_scorer.js" && entryName != "bv_hybrid_scorer_bg.wasm" {
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("wasm runtime artifact %s is not a regular file", srcPath)
		}
		const maxWasmArtifactBytes = 32 << 20 // 32 MiB ceiling
		if info.Size() > maxWasmArtifactBytes {
			return fmt.Errorf("wasm runtime artifact %s exceeds maximum size (%d bytes)", srcPath, maxWasmArtifactBytes)
		}
		f, openErr := os.Open(srcPath)
		if openErr != nil {
			return openErr
		}
		fInfo, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			return statErr
		}
		if !fInfo.Mode().IsRegular() || !os.SameFile(info, fInfo) {
			_ = f.Close()
			return fmt.Errorf("wasm runtime artifact %s changed during open", srcPath)
		}
		data, readErr := io.ReadAll(io.LimitReader(f, maxWasmArtifactBytes+1))
		_ = f.Close()
		if readErr != nil {
			return readErr
		}
		if len(data) > maxWasmArtifactBytes {
			return fmt.Errorf("wasm runtime artifact %s exceeds maximum size (%d bytes)", srcPath, maxWasmArtifactBytes)
		}
		if entryName == "bv_hybrid_scorer_bg.wasm" {
			if len(data) < 8 || data[0] != 0x00 || data[1] != 0x61 || data[2] != 0x73 || data[3] != 0x6d {
				return fmt.Errorf("invalid WASM binary header in %s", srcPath)
			}
			copiedWasm = true
		} else {
			if len(strings.TrimSpace(string(data))) == 0 {
				return fmt.Errorf("empty JS glue file %s", srcPath)
			}
			copiedJS = true
		}
		if !dirCreated {
			if err := bundle.MkdirAll(dstName, 0755); err != nil {
				return err
			}
			dirCreated = true
		}
		if err := bundle.WriteFile(filepath.Join(dstName, entryName), data, 0644); err != nil {
			return err
		}
	}
	if !copiedJS || !copiedWasm {
		return os.ErrNotExist
	}
	return nil
}

// findViewerAssetsDir locates the viewer assets directory.
func findViewerAssetsDir() string {
	// Try relative to current working directory (development)
	candidates := []string{
		"pkg/export/viewer_assets",
		"../pkg/export/viewer_assets",
		"../../pkg/export/viewer_assets",
	}

	// Try relative to executable
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "pkg/export/viewer_assets"),
			filepath.Join(exeDir, "../pkg/export/viewer_assets"),
			filepath.Join(exeDir, "../../pkg/export/viewer_assets"),
		)
	}

	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}

	return ""
}

// copyFile copies a single file.
func copyFile(src string, bundle *export.Bundle, name string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	return bundle.CopyFile(name, srcFile, 0666)
}

// generateREADME creates a README.md file for the GitHub Pages repository.
// It includes actionable insights, graph analysis, and a direct link to the live site.
func generateREADME(bundle *export.Bundle, title, pagesURL string, issues []model.Issue, triage *analysis.TriageResult, stats *analysis.GraphStats) error {
	var b strings.Builder

	// Title
	if title == "" {
		title = "Project Dashboard"
	}
	b.WriteString(fmt.Sprintf("# %s\n\n", title))

	// Prominent live link - THE MOST IMPORTANT THING
	if pagesURL != "" {
		b.WriteString(fmt.Sprintf("## 🔗 [View Live Dashboard](%s)\n\n", pagesURL))
	}

	// Executive summary - not boring counts, but actionable intelligence
	if triage != nil {
		health := triage.ProjectHealth.Counts

		// Quick status line
		completionPct := float64(0)
		if health.Total > 0 {
			completionPct = float64(health.Closed) / float64(health.Total) * 100
		}

		blockedCount := triage.QuickRef.ReadinessBlockedCount
		if blockedCount == 0 && health.Blocked > 0 {
			blockedCount = health.Blocked
		}

		b.WriteString("## 📊 Executive Summary\n\n")
		b.WriteString(fmt.Sprintf("**%d** total issues | **%.0f%%** complete | **%d** ready to work | **%d** blocked\n\n",
			health.Total, completionPct, health.Actionable, blockedCount))

		// Health assessment
		if blockedCount > 0 && health.Actionable > 0 {
			blockRatio := float64(blockedCount) / float64(health.Actionable)
			if blockRatio > 1.0 {
				b.WriteString("⚠️ **Health Warning:** More issues are blocked than actionable. Focus on clearing blockers.\n\n")
			}
		}
	}

	// TOP RECOMMENDATIONS - the actual useful content
	if triage != nil && len(triage.QuickRef.TopPicks) > 0 {
		b.WriteString("## 🎯 Top Priorities\n\n")
		b.WriteString("The graph analysis identified these as the highest-impact items to work on:\n\n")

		for i, pick := range triage.QuickRef.TopPicks {
			b.WriteString(fmt.Sprintf("### %d. %s\n", i+1, pick.Title))
			b.WriteString(fmt.Sprintf("**ID:** `%s` | **Impact Score:** %.2f", pick.ID, pick.Score))
			if pick.Unblocks > 0 {
				b.WriteString(fmt.Sprintf(" | **Unblocks:** %d issues", pick.Unblocks))
			}
			b.WriteString("\n\n")

			if len(pick.Reasons) > 0 {
				b.WriteString("**Why this matters:**\n")
				for _, reason := range pick.Reasons {
					b.WriteString(fmt.Sprintf("- %s\n", reason))
				}
				b.WriteString("\n")
			}
		}
	}

	// CRITICAL BLOCKERS - what's holding everything up
	if triage != nil && len(triage.BlockersToClear) > 0 {
		b.WriteString("## 🚧 Critical Bottlenecks\n\n")
		b.WriteString("These issues are blocking the most downstream work. Clearing them has outsized impact:\n\n")

		maxBlockers := 5
		if len(triage.BlockersToClear) < maxBlockers {
			maxBlockers = len(triage.BlockersToClear)
		}

		b.WriteString("| Issue | Title | Unblocks | Status |\n")
		b.WriteString("|-------|-------|----------|--------|\n")
		for i := 0; i < maxBlockers; i++ {
			blocker := triage.BlockersToClear[i]
			status := "Ready"
			if !blocker.Actionable {
				status = fmt.Sprintf("Blocked by %d", len(blocker.BlockedBy))
			}
			// Escape title to prevent markdown table breakage
			safeTitle := escapeMarkdownTableCell(truncateTitle(blocker.Title, 40))
			b.WriteString(fmt.Sprintf("| `%s` | %s | **%d** issues | %s |\n",
				blocker.ID, safeTitle, blocker.UnblocksCount, status))
		}
		if len(triage.BlockersToClear) > 5 {
			b.WriteString(fmt.Sprintf("\n*+%d more bottlenecks in the dashboard*\n", len(triage.BlockersToClear)-5))
		}
		b.WriteString("\n")
	}

	// CYCLES - these are BUGS in the project structure!
	// Cache cycles since Cycles() does a deep copy each call
	var cycles [][]string
	if stats != nil {
		cycles = stats.Cycles()
	}
	if len(cycles) > 0 {
		b.WriteString("## 🔴 Dependency Cycles Detected!\n\n")
		b.WriteString("**These are structural bugs** that make completion impossible. Fix immediately:\n\n")

		maxCycles := 3
		if len(cycles) < maxCycles {
			maxCycles = len(cycles)
		}
		for i := 0; i < maxCycles; i++ {
			cycle := cycles[i]
			b.WriteString(fmt.Sprintf("- `%s`\n", strings.Join(cycle, "` → `")))
		}
		if len(cycles) > 3 {
			b.WriteString(fmt.Sprintf("\n*+%d more cycles - see dashboard for details*\n", len(cycles)-3))
		}
		b.WriteString("\n")
	}

	// ALERTS - important warnings
	if triage != nil && len(triage.Alerts) > 0 {
		hasCritical := false
		hasWarning := false
		for _, alert := range triage.Alerts {
			if alert.Severity == "critical" {
				hasCritical = true
			} else if alert.Severity == "warning" {
				hasWarning = true
			}
		}

		if hasCritical || hasWarning {
			b.WriteString("## ⚠️ Alerts\n\n")
			for _, alert := range triage.Alerts {
				if alert.Severity == "critical" || alert.Severity == "warning" {
					icon := "🟡"
					if alert.Severity == "critical" {
						icon = "🔴"
					}
					b.WriteString(fmt.Sprintf("- %s **%s**: %s\n", icon, alert.Type, alert.Message))
				}
			}
			b.WriteString("\n")
		}
	}

	// GRAPH ANALYSIS INSIGHTS - what the analysis tells us
	if stats != nil && stats.NodeCount > 0 {
		b.WriteString("## 📈 Graph Analysis\n\n")

		// Density interpretation
		densityHealth := "🟢 Healthy"
		densityDesc := "Issues are well-isolated and can be parallelized"
		if stats.Density > 0.15 {
			densityHealth = "🔴 High Coupling"
			densityDesc = "Many inter-dependencies; changes cascade widely"
		} else if stats.Density > 0.05 {
			densityHealth = "🟡 Moderate"
			densityDesc = "Normal coupling for a complex project"
		}

		b.WriteString(fmt.Sprintf("- **Dependency Density:** %.3f (%s) — %s\n", stats.Density, densityHealth, densityDesc))
		b.WriteString(fmt.Sprintf("- **Graph Size:** %d issues with %d dependencies\n", stats.NodeCount, stats.EdgeCount))

		// Use cached cycles variable (already fetched above)
		if len(cycles) > 0 {
			b.WriteString(fmt.Sprintf("- **Cycles:** %d circular dependencies detected (must fix!)\n", len(cycles)))
		} else if stats.EdgeCount > 0 {
			b.WriteString("- **Cycles:** None detected ✓\n")
		}
		b.WriteString("\n")
	}

	// QUICK WINS - low effort, high impact
	if triage != nil && len(triage.QuickWins) > 0 {
		b.WriteString("## 🏃 Quick Wins\n\n")
		b.WriteString("Low-effort items that clear the path forward:\n\n")

		maxWins := 5
		if len(triage.QuickWins) < maxWins {
			maxWins = len(triage.QuickWins)
		}
		for i := 0; i < maxWins; i++ {
			qw := triage.QuickWins[i]
			unblockText := ""
			if len(qw.UnblocksIDs) > 0 {
				unblockText = fmt.Sprintf(" (unblocks %d)", len(qw.UnblocksIDs))
			}
			b.WriteString(fmt.Sprintf("- **%s**: %s%s\n", qw.ID, qw.Title, unblockText))
			if qw.Reason != "" {
				b.WriteString(fmt.Sprintf("  - *%s*\n", qw.Reason))
			}
		}
		if len(triage.QuickWins) > 5 {
			b.WriteString(fmt.Sprintf("\n*+%d more quick wins in the dashboard*\n", len(triage.QuickWins)-5))
		}
		b.WriteString("\n")
	}

	// SUMMARY STATS - compact reference at the end
	if triage != nil {
		health := triage.ProjectHealth.Counts
		b.WriteString("## 📋 Status Summary\n\n")

		// Priority breakdown inline
		if len(health.ByPriority) > 0 {
			var prioItems []string
			priorities := []int{0, 1, 2, 3, 4}
			for _, p := range priorities {
				if count, ok := health.ByPriority[p]; ok && count > 0 {
					prioItems = append(prioItems, fmt.Sprintf("P%d: %d", p, count))
				}
			}
			if len(prioItems) > 0 {
				b.WriteString(fmt.Sprintf("**By Priority:** %s\n\n", strings.Join(prioItems, " | ")))
			}
		}

		// Type breakdown inline
		if len(health.ByType) > 0 {
			var typeItems []string
			for t, count := range health.ByType {
				if count > 0 {
					typeItems = append(typeItems, fmt.Sprintf("%s: %d", t, count))
				}
			}
			if len(typeItems) > 0 {
				sort.Strings(typeItems)
				b.WriteString(fmt.Sprintf("**By Type:** %s\n\n", strings.Join(typeItems, " | ")))
			}
		}
	}

	// Footer with timestamp and links
	b.WriteString("---\n\n")
	b.WriteString(fmt.Sprintf("*Generated %s by [bv](https://github.com/Dicklesworthstone/beads_viewer)*\n\n", robotNow().Format("Jan 2, 2006 at 3:04 PM MST")))

	if pagesURL != "" {
		b.WriteString(fmt.Sprintf("**[Open Interactive Dashboard](%s)** for full details, dependency graph, search, and time-travel.\n", pagesURL))
	}

	// Write to file
	return bundle.WriteFile("README.md", []byte(b.String()), 0644)
}

// truncateTitle truncates a title to maxLen runes, adding ellipsis if needed.
// It safely handles UTF-8 and ensures maxLen is reasonable.
func truncateTitle(title string, maxLen int) string {
	if maxLen < 4 {
		maxLen = 4 // Minimum sensible length: "X..."
	}
	runes := []rune(title)
	if len(runes) <= maxLen {
		return title
	}
	return string(runes[:maxLen-3]) + "..."
}

// escapeMarkdownTableCell escapes characters that would break markdown table formatting
func escapeMarkdownTableCell(s string) string {
	// Replace pipe characters and newlines that break tables
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

// runPreviewServer starts a local HTTP server to preview the static site.
func runPreviewServer(dir string, liveReload bool) error {
	cfg := export.DefaultPreviewConfig()
	cfg.BundlePath = dir
	cfg.LiveReload = liveReload
	return export.StartPreviewWithConfig(cfg)
}

// runPagesWizard runs the interactive deployment wizard (bv-10g).
func runPagesWizard(beadsPath string, dispatchCtx RobotContext, activeRecipe *recipe.Recipe, includeInactive, forceFullAnalysis bool, notReadyLabels string, noHooks bool, hookOptions hooks.ExecutionOptions, diffSinceSpec, workspaceConfigPath, repoFilterSpec, labelScopeSpec, recipeNameSpec, asOfResolved string, historyTimeoutMs int) error {
	wizard := export.NewWizard(beadsPath)

	// Run interactive wizard to collect configuration
	_, err := wizard.Run()
	if err != nil {
		return err
	}

	config := wizard.GetConfig()

	var source pagesSource
	if dispatchCtx.SourceKind == "workspace" || dispatchCtx.AsOf != "" {
		baseIssues := dispatchCtx.FullIssues
		if len(baseIssues) == 0 {
			baseIssues = dispatchCtx.Issues
		}
		reason := "workspace configuration"
		if dispatchCtx.AsOf != "" {
			reason = "historical --as-of snapshot"
		}
		source = pagesSource{
			Issues:          baseIssues,
			RepoRoot:        dispatchCtx.ProjectDir,
			SourcePath:      dispatchCtx.SourcePath,
			Reason:          reason,
			SourceKind:      dispatchCtx.SourceKind,
			SourceAuthority: dispatchCtx.SourceAuthority,
			Readiness:       dispatchCtx.Readiness,
		}
	} else {
		// Resolve the actual source of issues for this deployment.
		source, err = resolvePagesSource(config, beadsPath)
		if err != nil {
			return err
		}
	}
	if nrLabels := resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: &notReadyLabels}); len(nrLabels) > 0 && source.Readiness != nil {
		source.Readiness = source.Readiness.WithNotReadyLabels(nrLabels)
	}

	scopedSourceCtx := RobotContext{
		Issues:            source.Issues,
		TombstoneIDs:      dispatchCtx.TombstoneIDs,
		Readiness:         source.Readiness,
		SourceAuthority:   source.SourceAuthority,
		SourcePath:        source.SourcePath,
		SourceKind:        source.SourceKind,
		BaselinePath:      dispatchCtx.BaselinePath,
		AsOf:              dispatchCtx.AsOf,
		AsOfCommit:        dispatchCtx.AsOfCommit,
		AsOfCommitTime:    dispatchCtx.AsOfCommitTime,
		LabelScope:        dispatchCtx.LabelScope,
		Recipe:            dispatchCtx.Recipe,
		Repo:              dispatchCtx.Repo,
		GraphRoot:         dispatchCtx.GraphRoot,
		ForceFullAnalysis: forceFullAnalysis,
		HistoryLimit:      dispatchCtx.HistoryLimit,
	}
	scopedSourceCtx, err = scopeLoadedIssues(scopedSourceCtx, activeRecipe)
	if err != nil {
		return err
	}
	issues := scopedSourceCtx.Issues
	if scopedSourceCtx.CandidateIDs != nil {
		scopedIssues := make([]model.Issue, 0, len(scopedSourceCtx.CandidateIDs))
		for _, issue := range scopedSourceCtx.Issues {
			if scopedSourceCtx.CandidateIDs[issue.ID] {
				scopedIssues = append(scopedIssues, issue)
			}
		}
		issues = scopedIssues
	}

	// Filter issues based on config
	exportIssues := issues
	if !config.IncludeClosed {
		var openIssues []model.Issue
		for _, issue := range issues {
			if !issue.Status.IsClosed() && !issue.Status.IsTombstone() {
				openIssues = append(openIssues, issue)
			}
		}
		exportIssues = openIssues
	}

	wizardProjectDir := source.RepoRoot
	if wizardProjectDir == "" && source.BeadsDir != "" {
		wizardProjectDir = filepath.Dir(source.BeadsDir)
	}
	if wizardProjectDir == "" {
		wizardProjectDir = dispatchCtx.ProjectDir
	}

	// Create temp directory for bundle
	bundlePath := config.OutputPath
	if bundlePath == "" {
		tmpDir, err := os.MkdirTemp("", "bv-pages-*")
		if err != nil {
			return fmt.Errorf("failed to create temp directory: %w", err)
		}
		bundlePath = tmpDir
	}

	wizardNow := scopedSourceCtx.ReferenceNow()
	pagesExecutor, err := hooks.RunHooks(wizardProjectDir, hooks.ExportContext{
		ExportPath:   bundlePath,
		ExportFormat: "html",
		IssueCount:   len(exportIssues),
		Timestamp:    wizardNow,
	}, noHooks, hookOptions)
	if err != nil {
		return err
	}
	if pagesExecutor != nil {
		pagesExecutor.SetLogger(func(msg string) {
			fmt.Printf("  -> %s\n", msg)
		})
		if err := pagesExecutor.RunPreExport(); err != nil {
			return fmt.Errorf("pre-export hook failed: %w", err)
		}
	}

	// Hold the selected directory across every bundle write.
	bundle, err := export.OpenBundle(bundlePath)
	if err != nil {
		return fmt.Errorf("failed to open output directory: %w", err)
	}
	defer bundle.Close()

	// Perform export
	wizard.PerformExport(bundlePath)

	if source.BeadsDir != "" {
		fmt.Printf("  -> Using beads source: %s (%s)\n", source.BeadsDir, source.Reason)
	} else if source.SourcePath != "" {
		fmt.Printf("  -> Using source: %s (%s)\n", source.SourcePath, source.Reason)
	}

	fmt.Println("Exporting static site...")
	fmt.Printf("  -> Loading %d issues\n", len(exportIssues))

	// Build graph and compute stats
	fmt.Println("  -> Running graph analysis...")
	analyzer := analysis.NewAnalyzer(exportIssues)
	analyzer.SetNow(wizardNow)
	analyzer.SetReadinessScope(source.Readiness, scopedSourceCtx.CandidateIDs)
	if scopedSourceCtx.RecipeUnblockIDs != nil {
		analyzer.SetUnblockScope(scopedSourceCtx.RecipeUnblockIDs)
	}
	var stats *analysis.GraphStats
	if forceFullAnalysis {
		fullCfg := analysis.FullAnalysisConfig()
		analyzer.SetConfig(&fullCfg)
		stats = analyzer.AnalyzeAsyncWithConfig(context.Background(), fullCfg)
	} else {
		stats = analyzer.AnalyzeAsync(context.Background())
	}
	stats.WaitForPhase2()

	// Compute triage
	fmt.Println("  -> Generating triage data...")
	driftCtx := scopedSourceCtx
	driftCtx.ProjectDir = wizardProjectDir
	driftCtx.WorkDir = wizardProjectDir
	if wizardProjectDir != "" && wizardProjectDir != dispatchCtx.ProjectDir &&
		driftCtx.BaselinePath == baseline.DefaultPath(dispatchCtx.ProjectDir) {
		driftCtx.BaselinePath = baseline.DefaultPath(wizardProjectDir)
	}
	driftCtx.ForceFullAnalysis = forceFullAnalysis
	if driftCtx.DataHash == "" {
		driftCtx.DataHash = analysis.ComputeDataHash(source.Issues)
	}
	exportContext := driftCtx
	exportContext.Issues = exportIssues
	wizardFeedbackData, wizardFeedbackWeights := loadRobotFeedbackForContext(exportContext)
	var wizardHistLimit *int
	if exportContext.HistoryLimit > 0 {
		hl := exportContext.HistoryLimit
		wizardHistLimit = &hl
	}
	var wizardHistTimeout *int
	if historyTimeoutMs >= 0 {
		ht := historyTimeoutMs
		wizardHistTimeout = &ht
	}
	wizardTriageHistory, wizardHistoryStatus := loadTriageHistoryForContext(exportContext, phaseThreeRobotHandlerConfig{
		HistoryLimit:     wizardHistLimit,
		HistoryTimeoutMs: wizardHistTimeout,
	})
	wizardTriageInput := exportIssues
	wizardTriageCandidates := scopedSourceCtx.CandidateIDs
	if (scopedSourceCtx.ActiveRecipe != nil || scopedSourceCtx.CandidateIDs != nil) && len(exportIssues) > 0 {
		wizardTriageInput = scopedSourceCtx.GraphIssues()
		wizardTriageCandidates = make(map[string]bool, len(exportIssues))
		for _, iss := range exportIssues {
			if scopedSourceCtx.CandidateIDs == nil || scopedSourceCtx.CandidateIDs[iss.ID] {
				wizardTriageCandidates[iss.ID] = true
			}
		}
	}
	triage := analysis.ComputeTriageWithOptionsAndTime(wizardTriageInput, analysis.TriageOptions{
		WaitForPhase2:     true,
		ActionableOnly:    !includeInactive,
		Readiness:         source.Readiness,
		CandidateIDs:      wizardTriageCandidates,
		UnblockIDs:        scopedSourceCtx.RecipeUnblockIDs,
		VelocityIssues:    scopedSourceCtx.VelocityIssues(),
		History:           wizardTriageHistory,
		GroupByTrack:      true,
		GroupByLabel:      true,
		ForceFullAnalysis: forceFullAnalysis,
		NotReadyLabels:    resolveNotReadyLabels(phaseThreeRobotHandlerConfig{NotReadyLabels: &notReadyLabels}),
		Weights:           wizardFeedbackWeights,
	}, wizardNow)
	triage.Meta.HistoryStatus = wizardHistoryStatus
	gateTriageForContext(&triage, exportContext)
	wizardFullAnalyzer, wizardFullStats := resolveExportFullGraphStats(driftCtx, exportIssues, analyzer, stats, forceFullAnalysis)
	var wizardDriftResult *drift.Result
	if !config.IncludeClosed || driftCtx.ActiveRecipe != nil || driftCtx.CandidateIDs != nil {
		wizardDriftResult = attachDriftAlertsToTriage(&triage, driftCtx, wizardFullAnalyzer, wizardFullStats, driftCtx.GraphIssues(), forceFullAnalysis)
	} else {
		wizardDriftResult = attachDriftAlertsToTriage(&triage, driftCtx, analyzer, stats, exportIssues, forceFullAnalysis)
	}

	// Extract all dependencies (blocking + non-blocking such as parent-child, related, discovered-from)
	var deps []*model.Dependency
	for i := range exportIssues {
		issue := &exportIssues[i]
		for _, dep := range issue.Dependencies {
			if dep == nil {
				continue
			}
			deps = append(deps, &model.Dependency{
				IssueID:     issue.ID,
				DependsOnID: dep.DependsOnID,
				Type:        dep.Type,
				CreatedAt:   dep.CreatedAt,
				CreatedBy:   dep.CreatedBy,
			})
		}
	}

	// Create exporter
	issuePointers := make([]*model.Issue, len(exportIssues))
	for i := range exportIssues {
		issuePointers[i] = &exportIssues[i]
	}
	exporter := export.NewSQLiteExporter(issuePointers, deps, stats, &triage)
	exporter.Config.Readiness = source.Readiness
	exporter.Config.ReadinessAt = wizardNow
	envelope, err := withEnvelope(exportContext.Envelope(), struct{}{})
	if err != nil {
		return fmt.Errorf("encoding export source authority: %w", err)
	}
	exporter.Config.RobotEnvelope = envelope
	if wizardFeedbackData != nil && len(wizardFeedbackData.Events) > 0 {
		fb := wizardFeedbackData.ToJSON()
		exporter.Config.Feedback = &fb
	}
	if config.Title != "" {
		exporter.Config.Title = config.Title
	}
	if exportContext.AsOfCommit != "" {
		exporter.SetGitHash(exportContext.AsOfCommit)
	} else if wizardProjectDir != "" {
		if commit, _, _ := baseline.GetGitInfo(wizardProjectDir); commit != "" {
			exporter.SetGitHash(commit)
		}
	}

	// Precompute optional sprints, hygiene suggestions, labels intelligence, & history artifacts before ExportBundle
	// so beads.sqlite3 and data/meta.json accurately record has_sprints / has_suggestions / has_labels / has_history.
	wizardSprintsJSON, wizardSprintCount, wizardSprintsErr := buildExportSprintsPayload(driftCtx, wizardProjectDir, exportIssues, wizardFullStats, wizardNow)
	if wizardSprintsErr != nil {
		fmt.Printf("  -> Warning: failed to build sprints data: %v\n", wizardSprintsErr)
	}
	wizardSuggestionsJSON, wizardSuggestionCount, wizardSuggestionsErr := buildExportSuggestionsPayload(driftCtx, exportIssues, driftCtx.DataHash, wizardNow)
	if wizardSuggestionsErr != nil {
		fmt.Printf("  -> Warning: failed to build hygiene suggestions: %v\n", wizardSuggestionsErr)
	}
	wizardLabelsJSON, wizardLabelCount, wizardLabelsErr := buildExportLabelsPayload(driftCtx, exportIssues, wizardFullStats, driftCtx.DataHash, wizardNow)
	if wizardLabelsErr != nil {
		fmt.Printf("  -> Warning: failed to build label intelligence: %v\n", wizardLabelsErr)
	}
	wizardForecastJSON, wizardETACtx, wizardForecastErr := buildExportForecastPayload(driftCtx, exportIssues, wizardFullStats, driftCtx.DataHash, includeInactive, wizardNow)
	if wizardForecastErr != nil {
		fmt.Printf("  -> Warning: failed to build forecast data: %v\n", wizardForecastErr)
	}
	var wizardHistoryJSON []byte
	var wizardHistoryCommitCount int
	if config.IncludeHistory {
		fmt.Println("  -> Generating time-travel history data...")
		wizardHistoryCtx := driftCtx
		if len(wizardHistoryCtx.FullIssues) == 0 {
			wizardHistoryCtx.FullIssues = driftCtx.GraphIssues()
		}
		wizardHistoryCtx.Issues = exportIssues
		if historyReport, err := generateHistoryForExportContext(wizardHistoryCtx); err == nil && historyReport != nil {
			if encoded, mErr := json.Marshal(historyReport); mErr == nil {
				wizardHistoryJSON = encoded
				wizardHistoryCommitCount = len(historyReport.Commits)
			}
		} else if err != nil {
			fmt.Printf("  -> Warning: failed to generate history: %v\n", err)
		}
	}
	var wizardDiffJSON []byte
	if strings.TrimSpace(diffSinceSpec) != "" {
		fmt.Printf("  -> Computing changelog diff since %s...\n", diffSinceSpec)
		// P24A-4: Pass unstripped driftCtx (retaining closed issues even when !config.IncludeClosed)
		// so newly closed issues are reported as closed_issues rather than removed_issues.
		diffAsOf := asOfResolved
		if diffAsOf == "" {
			diffAsOf = driftCtx.AsOfCommit
		}
		diffRes, diffErr := computeScopedDiffForCLI(driftCtx, diffSinceSpec, wizardProjectDir, workspaceConfigPath, repoFilterSpec, labelScopeSpec, recipeNameSpec, driftCtx.ActiveRecipe, diffAsOf, forceFullAnalysis)
		if diffErr != nil {
			return fmt.Errorf("computing diff since %s: %w", diffSinceSpec, diffErr)
		}
		encoded, mErr := buildExportDiffPayload(driftCtx, diffSinceSpec, diffRes)
		if mErr != nil {
			return fmt.Errorf("encoding diff data: %w", mErr)
		}
		wizardDiffJSON = encoded
	}
	wizardDriftJSON := buildExportDriftPayload(driftCtx, wizardDriftResult)
	exporter.Config.ETAContext = wizardETACtx

	// Prepare optional WASM scorer assets and optional data/*.json companions BEFORE
	// ExportBundle so beads.sqlite3 and data/meta.json accurately record has_* flags (P24A-5).
	if err := prepareBundleWasmAssets(bundle, wizardProjectDir, noHooks); err != nil {
		return fmt.Errorf("preparing hybrid wasm assets: %w", err)
	}
	exporter.Config.HasSprints = writeOrPruneBundleCompanion(bundle, "data/sprints.json", wizardSprintCount > 0 && len(wizardSprintsJSON) > 0, wizardSprintsJSON, fmt.Sprintf("sprints.json (%d sprints)", wizardSprintCount), "  -> ")
	exporter.Config.HasSuggestions = writeOrPruneBundleCompanion(bundle, "data/suggestions.json", wizardSuggestionCount > 0 && len(wizardSuggestionsJSON) > 0, wizardSuggestionsJSON, fmt.Sprintf("suggestions.json (%d suggestions)", wizardSuggestionCount), "  -> ")
	exporter.Config.HasLabels = writeOrPruneBundleCompanion(bundle, "data/labels.json", wizardLabelCount > 0 && len(wizardLabelsJSON) > 0, wizardLabelsJSON, fmt.Sprintf("labels.json (%d labels)", wizardLabelCount), "  -> ")
	exporter.Config.HasForecast = writeOrPruneBundleCompanion(bundle, "data/forecast.json", len(wizardForecastJSON) > 0, wizardForecastJSON, "forecast.json", "  -> ")
	exporter.Config.HasHistory = writeOrPruneBundleCompanion(bundle, "data/history.json", len(wizardHistoryJSON) > 0, wizardHistoryJSON, fmt.Sprintf("history.json (%d commits)", wizardHistoryCommitCount), "  -> ")
	exporter.Config.HasDiff = writeOrPruneBundleCompanion(bundle, "data/diff.json", len(wizardDiffJSON) > 0, wizardDiffJSON, fmt.Sprintf("diff.json (since %s)", diffSinceSpec), "  -> ")
	wizardDriftAlertCount := 0
	if wizardDriftResult != nil {
		wizardDriftAlertCount = len(wizardDriftResult.Alerts)
	}
	exporter.Config.HasDrift = writeOrPruneBundleCompanion(bundle, "data/drift.json", len(wizardDriftJSON) > 0, wizardDriftJSON, fmt.Sprintf("drift.json (%d alerts)", wizardDriftAlertCount), "  -> ")

	// Export SQLite database
	fmt.Println("  -> Writing database and JSON files...")
	if err := exporter.ExportBundle(bundle); err != nil {
		return fmt.Errorf("export failed: %w", err)
	}

	// Generate README.md with project stats (for GitHub Pages)
	if config.DeployTarget == "github" {
		fmt.Println("  -> Generating README.md...")
		// Compute the GitHub Pages URL from username and repo name
		pagesURL := ""
		if ghStatus, err := export.CheckGHStatus(); err == nil && ghStatus.Authenticated && ghStatus.Username != "" {
			repoName := config.RepoName
			// Handle repo names that already include owner (e.g., "owner/repo")
			if strings.Contains(repoName, "/") {
				parts := strings.Split(repoName, "/")
				// Validate we have both owner and repo parts
				if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
					pagesURL = fmt.Sprintf("https://%s.github.io/%s/", parts[0], parts[1])
				}
			}
			// Fallback to username + repo name if no valid owner/repo format
			if pagesURL == "" && repoName != "" {
				// Strip any leading/trailing slashes from repo name
				cleanRepo := strings.Trim(repoName, "/")
				if cleanRepo != "" {
					pagesURL = fmt.Sprintf("https://%s.github.io/%s/", ghStatus.Username, cleanRepo)
				}
			}
		}
		if err := generateREADME(bundle, config.Title, pagesURL, exportIssues, &triage, stats); err != nil {
			fmt.Printf("  -> Warning: failed to generate README: %v\n", err)
		}
	}

	// Bind the offline viewer after all database/history data has been published.
	fmt.Println("  -> Copying viewer assets...")
	if err := copyViewerAssetsWithSubtitle(bundle, config.Title, config.Subtitle, wizardProjectDir, noHooks); err != nil {
		return fmt.Errorf("failed to copy assets: %w", err)
	}
	if err := bundle.Close(); err != nil {
		return fmt.Errorf("close export directory: %w", err)
	}
	if pagesExecutor != nil {
		postErr := pagesExecutor.RunPostExport()
		if len(pagesExecutor.Results()) > 0 {
			fmt.Println("")
			fmt.Println(pagesExecutor.Summary())
		}
		if postErr != nil {
			return fmt.Errorf("post-export hook failed (bundle already written): %w", postErr)
		}
	}

	fmt.Printf("  -> Bundle created: %s\n", bundlePath)
	fmt.Println("")

	// Persist source metadata and last-export info for reliable updates.
	if source.BeadsDir != "" {
		config.SourceBeadsDir = source.BeadsDir
	}
	if source.RepoRoot != "" {
		config.SourceRepoRoot = source.RepoRoot
	}
	config.SourcePath = source.SourcePath
	config.LastIssueCount = len(exportIssues)
	config.LastDataHash = analysis.ComputeDataHash(exportIssues)
	saveWizardConfig := func() error {
		if dispatchCtx.AsOf != "" {
			return nil
		}
		if err := export.SaveWizardConfig(config); err != nil {
			return fmt.Errorf("save pages wizard configuration: %w", err)
		}
		return nil
	}

	// Offer preview and deploy (for GitHub and Cloudflare)
	if config.DeployTarget == "github" || config.DeployTarget == "cloudflare" {
		action, err := wizard.OfferPreview()
		if err != nil {
			return err
		}

		if action == "cancel" {
			// User cancelled after preview - do not persist deploy config so future runs stay fresh
			fmt.Println("Deployment cancelled. Bundle available at:", bundlePath)
			result := &export.WizardResult{
				BundlePath:   bundlePath,
				DeployTarget: "local",
			}
			wizard.PrintSuccess(result)
		} else {
			// Perform deployment with issue count for verification
			result, err := wizard.PerformDeployWithIssueCount(len(exportIssues))
			if err != nil {
				return err
			}

			if err := saveWizardConfig(); err != nil {
				return err
			}
			wizard.PrintSuccess(result)
		}
	} else {
		// Local export - just show success
		result := &export.WizardResult{
			BundlePath:   bundlePath,
			DeployTarget: "local",
		}
		if err := saveWizardConfig(); err != nil {
			return err
		}
		wizard.PrintSuccess(result)
	}

	return nil
}

type pagesSource struct {
	Issues          []model.Issue
	BeadsDir        string
	RepoRoot        string
	SourcePath      string
	Reason          string
	SourceKind      string
	SourceAuthority *RobotSourceAuthority
	Readiness       *model.ReadinessIndex
}

type pagesSourceCandidate struct {
	BeadsDir string
	Reason   string
}

func resolvePagesSource(config *export.WizardConfig, beadsPath string) (pagesSource, error) {
	var candidates []pagesSourceCandidate
	seen := map[string]bool{}
	var lastErr error

	if source, ok, err := datasource.ExplicitBeadsDBSource(); err != nil {
		return pagesSource{}, err
	} else if ok {
		src, err := loadPagesSourceFromDataSource(source, "explicit BEADS_DB file")
		if err != nil {
			return pagesSource{}, err
		}
		return src, nil
	}
	if explicitBeadsDir := strings.TrimSpace(env.BeadsDir.Get()); explicitBeadsDir != "" || strings.TrimSpace(env.BeadsDB.Get()) != "" {
		resolvedDir, err := loader.GetBeadsDir("")
		if err != nil {
			return pagesSource{}, err
		}
		loaded, err := loadIssuesFromBeadsDir(resolvedDir)
		if err != nil {
			return pagesSource{}, err
		}
		reason := "explicit BEADS_DIR"
		if explicitBeadsDir == "" {
			reason = "explicit BEADS_DB directory"
		}
		return pagesSource{
			Issues:          loaded.Issues,
			BeadsDir:        resolvedDir,
			RepoRoot:        filepath.Dir(resolvedDir),
			Reason:          reason,
			SourcePath:      loaded.Source.Path,
			SourceKind:      string(loaded.Source.Type),
			SourceAuthority: newRobotSourceAuthority([]RobotSourceReport{robotSourceFromLoad(loaded, nil)}),
			Readiness:       model.NewReadinessIndex(issuesWithTombstones(loaded.Issues, loaded.Report.TombstoneIDs)),
		}, nil
	}

	activeRepoRoot := pagesRepoRootFromBeadsPath(beadsPath)
	configMatchesActiveRepo := func(candidatePath string) bool {
		if activeRepoRoot == "" || candidatePath == "" {
			return true
		}
		absCand, absErr := filepath.Abs(candidatePath)
		if absErr != nil {
			return false
		}
		absCand = filepath.Clean(absCand)
		return absCand == activeRepoRoot || strings.HasPrefix(absCand, activeRepoRoot+string(os.PathSeparator))
	}

	if config.SourcePath != "" && configMatchesActiveRepo(config.SourcePath) {
		lowerPath := strings.ToLower(strings.TrimSpace(config.SourcePath))
		if strings.HasSuffix(lowerPath, ".yaml") || strings.HasSuffix(lowerPath, ".yml") {
			src, err := loadPagesSourceFromWorkspace(config.SourcePath, "saved workspace config")
			if err == nil {
				return src, nil
			}
			lastErr = err
		} else {
			src, ok, err := loadPagesSourceFromFile(config.SourcePath, "saved source file")
			if err != nil {
				lastErr = err
			} else if ok {
				return src, nil
			}
		}
	}

	addCandidate := func(dir, reason string) {
		if dir == "" {
			return
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		if seen[dir] {
			return
		}
		seen[dir] = true
		candidates = append(candidates, pagesSourceCandidate{BeadsDir: dir, Reason: reason})
	}

	if config.SourceBeadsDir != "" && configMatchesActiveRepo(config.SourceBeadsDir) {
		addCandidate(config.SourceBeadsDir, "saved source")
	}
	if config.SourceRepoRoot != "" && configMatchesActiveRepo(config.SourceRepoRoot) {
		addCandidate(filepath.Join(config.SourceRepoRoot, ".beads"), "saved repo root")
	}
	if beadsPath != "" {
		addCandidate(filepath.Dir(beadsPath), "current beads path")
	}
	if dir, err := loader.GetBeadsDir(""); err == nil {
		addCandidate(dir, "current repo")
	}

	for _, cand := range candidates {
		if info, err := os.Stat(cand.BeadsDir); err != nil || !info.IsDir() {
			continue
		}
		loaded, err := loadIssuesFromBeadsDir(cand.BeadsDir)
		if err != nil {
			lastErr = err
			continue
		}
		src := pagesSource{
			Issues:     loaded.Issues,
			BeadsDir:   cand.BeadsDir,
			RepoRoot:   filepath.Dir(cand.BeadsDir),
			Reason:     cand.Reason,
			SourcePath: loaded.Source.Path, SourceKind: string(loaded.Source.Type),
			SourceAuthority: newRobotSourceAuthority([]RobotSourceReport{robotSourceFromLoad(loaded, nil)}),
			Readiness:       model.NewReadinessIndex(issuesWithTombstones(loaded.Issues, loaded.Report.TombstoneIDs)),
		}

		// If the issue count looks wildly off, try to auto-detect a better source.
		if isSuspiciousIssueCount(len(loaded.Issues), config.LastIssueCount) {
			if improved, ok := findBetterPagesSource(config, src, beadsPath); ok {
				return improved, nil
			}
		}
		return src, nil
	}

	if wsPath := discoverWorkspaceConfig(); wsPath != "" {
		if src, err := loadPagesSourceFromWorkspace(wsPath, "discovered workspace"); err == nil {
			return src, nil
		} else if lastErr == nil {
			lastErr = err
		}
	}

	if lastErr != nil {
		return pagesSource{}, lastErr
	}
	return pagesSource{}, fmt.Errorf("no valid beads source found for pages export")
}

func loadPagesSourceFromWorkspace(configPath, reason string) (pagesSource, error) {
	loadedIssues, results, err := workspace.LoadAllFromConfig(context.Background(), configPath)
	authority := robotWorkspaceAuthority(results)
	if err != nil {
		return pagesSource{}, err
	}
	var tombstones []string
	for _, res := range results {
		if res.Error == nil {
			tombstones = append(tombstones, res.TombstoneIDs...)
		}
	}
	absPath := configPath
	if abs, absErr := filepath.Abs(configPath); absErr == nil {
		absPath = abs
	}
	return pagesSource{
		Issues:          loadedIssues,
		RepoRoot:        workspace.ResolveWorkspaceBaseDir(absPath),
		SourcePath:      absPath,
		Reason:          reason,
		SourceKind:      "workspace",
		SourceAuthority: authority,
		Readiness:       model.NewReadinessIndex(issuesWithTombstones(loadedIssues, tombstones)),
	}, nil
}

func loadPagesSourceFromFile(path, reason string) (pagesSource, bool, error) {
	source, ok, err := datasource.SourceFromFile(path)
	if err != nil || !ok {
		return pagesSource{}, ok, err
	}
	src, err := loadPagesSourceFromDataSource(source, reason)
	return src, true, err
}

func loadPagesSourceFromDataSource(source datasource.DataSource, reason string) (pagesSource, error) {
	loaded, err := datasource.LoadFromSource(source)
	if err != nil {
		return pagesSource{}, err
	}
	sourcePath := source.Path
	if abs, err := filepath.Abs(sourcePath); err == nil {
		sourcePath = abs
	}
	beadsDir := filepath.Dir(sourcePath)
	return pagesSource{
		Issues:          loaded.Issues,
		BeadsDir:        beadsDir,
		RepoRoot:        filepath.Dir(beadsDir),
		SourcePath:      sourcePath,
		Reason:          reason,
		SourceKind:      string(loaded.Source.Type),
		SourceAuthority: newRobotSourceAuthority([]RobotSourceReport{robotSourceFromLoad(loaded, nil)}),
		Readiness:       model.NewReadinessIndex(issuesWithTombstones(loaded.Issues, loaded.Report.TombstoneIDs)),
	}, nil
}

func isSuspiciousIssueCount(current, expected int) bool {
	if expected <= 0 {
		return false
	}
	if current == 0 {
		return true
	}
	threshold := expected / 5
	if threshold < 5 {
		threshold = 5
	}
	return current < threshold
}

func pagesRepoRootFromBeadsPath(beadsPath string) string {
	if beadsPath == "" {
		return ""
	}
	absBeads, err := filepath.Abs(beadsPath)
	if err != nil {
		return ""
	}
	absBeads = filepath.Clean(absBeads)
	if info, statErr := os.Stat(absBeads); statErr == nil && info.IsDir() {
		if filepath.Base(absBeads) == ".beads" {
			return filepath.Dir(absBeads)
		}
		return absBeads
	}
	parent := filepath.Dir(absBeads)
	if filepath.Base(parent) == ".beads" {
		return filepath.Dir(parent)
	}
	return parent
}

// findBetterPagesSource checks only explicit same-repository .beads candidates
// when beadsPath was omitted (never crawling cwd, $HOME, /dp, or child subtrees).
func findBetterPagesSource(config *export.WizardConfig, current pagesSource, beadsPath string) (pagesSource, bool) {
	if beadsPath != "" || config == nil || config.SourceRepoRoot == "" {
		return pagesSource{}, false
	}
	expected := config.LastIssueCount
	if expected <= 0 {
		return pagesSource{}, false
	}
	candidateDir := filepath.Clean(filepath.Join(config.SourceRepoRoot, ".beads"))
	if candidateDir == filepath.Clean(current.BeadsDir) {
		return pagesSource{}, false
	}
	if info, err := os.Stat(candidateDir); err != nil || !info.IsDir() {
		return pagesSource{}, false
	}
	count, err := countIssuesInBeadsDir(candidateDir)
	if err != nil || count == 0 {
		return pagesSource{}, false
	}
	currentDiff := absInt(len(current.Issues) - expected)
	if absInt(count-expected) >= currentDiff {
		return pagesSource{}, false
	}
	loaded, err := loadIssuesFromBeadsDir(candidateDir)
	if err != nil {
		return pagesSource{}, false
	}
	return pagesSource{
		Issues:     loaded.Issues,
		BeadsDir:   candidateDir,
		RepoRoot:   filepath.Dir(candidateDir),
		Reason:     "saved repo .beads source",
		SourcePath: loaded.Source.Path, SourceKind: string(loaded.Source.Type),
		SourceAuthority: newRobotSourceAuthority([]RobotSourceReport{robotSourceFromLoad(loaded, nil)}),
		Readiness:       model.NewReadinessIndex(issuesWithTombstones(loaded.Issues, loaded.Report.TombstoneIDs)),
	}, true
}

func countIssuesInBeadsDir(beadsDir string) (int, error) {
	if path, typ := metadataPreferredSource(beadsDir); path != "" {
		info, err := os.Stat(path)
		if err == nil {
			priority := datasource.PriorityJSONLLocal
			if typ == datasource.SourceTypeSQLite {
				priority = datasource.PrioritySQLite
			}
			source := datasource.DataSource{
				Type:     typ,
				Path:     path,
				Priority: priority,
				ModTime:  info.ModTime(),
				Size:     info.Size(),
			}
			if err := datasource.ValidateSource(&source); err == nil {
				return source.IssueCount, nil
			}
		}
	}

	sources, err := datasource.DiscoverSources(datasource.DiscoveryOptions{
		BeadsDir:               beadsDir,
		ValidateAfterDiscovery: true,
		IncludeInvalid:         false,
	})
	if err != nil {
		return 0, err
	}
	if len(sources) == 0 {
		return 0, fmt.Errorf("no sources in %s", beadsDir)
	}
	result, err := datasource.SelectBestSourceDetailed(sources, datasource.DefaultSelectionOptions())
	if err != nil {
		return 0, err
	}
	return result.Selected.IssueCount, nil
}

type beadsMetadata struct {
	Backend     string `json:"backend"`
	Database    string `json:"database"`
	JSONLExport string `json:"jsonl_export"`
}

func metadataPreferredSource(beadsDir string) (string, datasource.SourceType) {
	var meta beadsMetadata
	if !datasource.ReadMetadataJSON(beadsDir, &meta) {
		return "", ""
	}
	backend := strings.ToLower(strings.TrimSpace(meta.Backend))
	if backend == "" || backend == "sqlite" {
		if path, ok := datasource.ResolveMetadataPathWithinDir(beadsDir, meta.Database); ok {
			return path, datasource.SourceTypeSQLite
		}
	}
	if path, ok := datasource.ResolveMetadataPathWithinDir(beadsDir, meta.JSONLExport); ok {
		return path, datasource.SourceTypeJSONLLocal
	}
	return "", ""
}

func loadIssuesFromBeadsDir(beadsDir string) (datasource.LoadResult, error) {
	resolved, err := loader.ResolveBeadsDir(beadsDir)
	if err != nil {
		return datasource.LoadResult{}, err
	}
	beadsDir = resolved
	if loader.IsBDWorkspace(beadsDir) {
		return datasource.LoadIssuesFromDir(beadsDir)
	}
	var preferredErr error
	if path, typ := metadataPreferredSource(beadsDir); path != "" {
		loaded, err := datasource.LoadFromSource(datasource.DataSource{Type: typ, Path: path})
		if err == nil {
			return loaded, nil
		}
		preferredErr = err
	}
	loaded, err := datasource.LoadIssuesFromDir(beadsDir)
	if preferredErr != nil {
		loaded.Report.Stale = true
		loaded.Report.AuthorityWarnings = append(loaded.Report.AuthorityWarnings, fmt.Sprintf("preferred export source failed: %v", preferredErr))
	}
	return loaded, err
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// BurndownOutput represents the JSON output for --robot-burndown (bv-159)
type BurndownOutput struct {
	RobotEnvelope
	SprintID          string                `json:"sprint_id"`
	SprintName        string                `json:"sprint_name"`
	StartDate         time.Time             `json:"start_date"`
	EndDate           time.Time             `json:"end_date"`
	TotalDays         int                   `json:"total_days"`
	ElapsedDays       int                   `json:"elapsed_days"`
	RemainingDays     int                   `json:"remaining_days"`
	TotalIssues       int                   `json:"total_issues"`
	CompletedIssues   int                   `json:"completed_issues"`
	RemainingIssues   int                   `json:"remaining_issues"`
	IdealBurnRate     float64               `json:"ideal_burn_rate"`
	ActualBurnRate    float64               `json:"actual_burn_rate"`
	ProjectedComplete *time.Time            `json:"projected_complete,omitempty"`
	OnTrack           bool                  `json:"on_track"`
	DailyPoints       []model.BurndownPoint `json:"daily_points"`
	IdealLine         []model.BurndownPoint `json:"ideal_line"`
	ScopeChanges      []ScopeChangeEvent    `json:"scope_changes,omitempty"`
	// AtRisk lists sprint beads flagged by analysis.DetectAtRisk (blocked too
	// long, no activity, critical blocked, blockers not closing).
	AtRisk []analysis.AtRiskItem `json:"at_risk"`
	// Capacity holds Graham multi-agent parallel scheduling bounds for open sprint beads (W37-3).
	Capacity *analysis.PlanCapacity `json:"capacity,omitempty"`
}

// ScopeChangeEvent represents when issues were added/removed from sprint
type ScopeChangeEvent struct {
	Date       time.Time `json:"date"`
	IssueID    string    `json:"issue_id"`
	IssueTitle string    `json:"issue_title"`
	Action     string    `json:"action"` // "added" or "removed"
}

type sprintSnapshot struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	BeadIDs []string `json:"bead_ids,omitempty"`
}

type scopeCommit struct {
	sha       string
	timestamp time.Time
	order     int // stable ordering when timestamps are tied (git dates are second-granularity)
	events    []ScopeChangeEvent
}

func resolveSprintPathForRel(sprintsFile string) string {
	abs := sprintsFile
	if a, err := filepath.Abs(sprintsFile); err == nil {
		abs = a
	}
	if resolved, evalErr := filepath.EvalSymlinks(abs); evalErr == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	dir := filepath.Dir(abs)
	if resolvedDir, dirErr := filepath.EvalSymlinks(dir); dirErr == nil && resolvedDir != "" {
		return filepath.Clean(filepath.Join(resolvedDir, filepath.Base(abs)))
	}
	return filepath.Clean(abs)
}

func computeSprintScopeChanges(repoPath string, sprint *model.Sprint, issueMap map[string]model.Issue, now time.Time) ([]ScopeChangeEvent, error) {
	if sprint == nil || sprint.ID == "" {
		return nil, nil
	}
	sprintsFile := filepath.Join(repoPath, ".beads", loader.SprintsFileName)
	if beadsDir, err := loader.GetBeadsDir(repoPath); err == nil && strings.TrimSpace(beadsDir) != "" {
		if !filepath.IsAbs(beadsDir) {
			beadsDir = filepath.Join(repoPath, beadsDir)
		}
		sprintsFile = filepath.Join(beadsDir, loader.SprintsFileName)
	} else if abs, absErr := filepath.Abs(sprintsFile); absErr == nil {
		sprintsFile = abs
	}
	if gitRoot, rootErr := findEnclosingGitRoot(filepath.Dir(sprintsFile)); rootErr == nil && gitRoot != "" {
		resolvedSprint := resolveSprintPathForRel(sprintsFile)
		if rel, relErr := filepath.Rel(gitRoot, resolvedSprint); relErr == nil && rel != "" && rel != "." && !strings.HasPrefix(rel, "..") {
			return computeSprintScopeChangesAtPath(
				gitRoot,
				rel,
				sprint.ID,
				sprint,
				issueMap,
				now,
				nil,
			)
		}
	}
	return nil, nil
}

func computeSprintScopeChangesAtPath(
	gitRoot string,
	sprintsRelPath string,
	rawSprintID string,
	sprint *model.Sprint,
	issueMap map[string]model.Issue,
	now time.Time,
	qualifyID func(string) string,
) ([]ScopeChangeEvent, error) {
	if sprint == nil || rawSprintID == "" || strings.TrimSpace(sprintsRelPath) == "" {
		return nil, nil
	}
	if sprint.StartDate.IsZero() || sprint.EndDate.IsZero() {
		return nil, nil
	}
	if _, err := os.Stat(filepath.Join(gitRoot, ".git")); err != nil {
		// Not a git repository (common for ad-hoc exports/tests); scope changes are optional.
		return nil, nil
	}

	// Bound the history window to the sprint to keep this fast.
	since := sprint.StartDate.AddDate(0, 0, -1)
	until := sprint.EndDate
	if until.After(now) {
		until = now
	}

	relSlash := filepath.ToSlash(sprintsRelPath)
	args := []string{
		"--no-replace-objects",
		"-c", "color.ui=false",
		"log",
		"-p",
		"-U0",
		"--format=%H%x00%cI",
		fmt.Sprintf("--since=%s", since.Format(time.RFC3339)),
		fmt.Sprintf("--until=%s", until.Format(time.RFC3339)),
		"--",
		relSlash,
	}

	cmd := exec.Command("git", args...)
	cmd.Dir = gitRoot
	cmd.Env = sanitizedGitEnvForCLI()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("git log %s: %w: %s", relSlash, err, bytes.TrimSpace(out))
	}

	var commits []scopeCommit
	var currentTS time.Time
	var currentSHA string
	var haveCommit bool
	var oldSnap, newSnap sprintSnapshot
	var haveOld, haveNew bool

	processCommit := func() {
		if !haveCommit {
			return
		}

		if haveOld && haveNew && oldSnap.ID == rawSprintID && newSnap.ID == rawSprintID {
			added := setDifference(newSnap.BeadIDs, oldSnap.BeadIDs)
			removed := setDifference(oldSnap.BeadIDs, newSnap.BeadIDs)
			if len(added) == 0 && len(removed) == 0 {
				return
			}
			if qualifyID != nil {
				for i, id := range added {
					added[i] = qualifyID(id)
				}
				for i, id := range removed {
					removed[i] = qualifyID(id)
				}
			}

			sort.Strings(added)
			sort.Strings(removed)

			events := make([]ScopeChangeEvent, 0, len(added)+len(removed))
			for _, id := range removed {
				title := ""
				if iss, ok := issueMap[id]; ok {
					title = iss.Title
				}
				events = append(events, ScopeChangeEvent{
					Date:       currentTS.UTC(),
					IssueID:    id,
					IssueTitle: title,
					Action:     "removed",
				})
			}
			for _, id := range added {
				title := ""
				if iss, ok := issueMap[id]; ok {
					title = iss.Title
				}
				events = append(events, ScopeChangeEvent{
					Date:       currentTS.UTC(),
					IssueID:    id,
					IssueTitle: title,
					Action:     "added",
				})
			}

			commits = append(commits, scopeCommit{
				sha:       currentSHA,
				timestamp: currentTS.UTC(),
				order:     len(commits),
				events:    events,
			})
		}
	}

	scanner := bufio.NewScanner(bytes.NewReader(out))
	// Sprints JSONL lines can contain large bead ID lists; allow a generous buffer.
	const maxCapacity = 10 * 1024 * 1024 // 10MB
	scanner.Buffer(make([]byte, 64*1024), maxCapacity)
	for scanner.Scan() {
		line := scanner.Text()

		sha, ts, ok := parseGitHeaderLine(line)
		if ok {
			processCommit()

			currentTS = ts
			currentSHA = sha
			haveCommit = true
			oldSnap, newSnap = sprintSnapshot{}, sprintSnapshot{}
			haveOld, haveNew = false, false
			continue
		}

		if !haveCommit {
			continue
		}

		if strings.HasPrefix(line, "-{") {
			if snap, ok := parseSprintJSONLine(strings.TrimPrefix(line, "-")); ok && snap.ID == rawSprintID {
				oldSnap = snap
				haveOld = true
			}
			continue
		}
		if strings.HasPrefix(line, "+{") {
			if snap, ok := parseSprintJSONLine(strings.TrimPrefix(line, "+")); ok && snap.ID == rawSprintID {
				newSnap = snap
				haveNew = true
			}
			continue
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	processCommit()

	if len(commits) == 0 {
		return nil, nil
	}

	// Ensure stable chronological output regardless of git log ordering nuances.
	sort.Slice(commits, func(i, j int) bool {
		if !commits[i].timestamp.Equal(commits[j].timestamp) {
			return commits[i].timestamp.Before(commits[j].timestamp)
		}
		// When commit timestamps are identical (common in tests), preserve the
		// original git log order reversed into chronological order.
		return commits[i].order > commits[j].order
	})

	var scopeChanges []ScopeChangeEvent
	for _, c := range commits {
		scopeChanges = append(scopeChanges, c.events...)
	}

	return scopeChanges, nil
}

func parseGitHeaderLine(line string) (sha string, ts time.Time, ok bool) {
	parts := strings.SplitN(line, "\x00", 2)
	if len(parts) != 2 {
		return "", time.Time{}, false
	}
	if len(parts[0]) != 40 {
		return "", time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(parts[1]))
	if err != nil {
		return "", time.Time{}, false
	}
	return parts[0], parsed, true
}

func parseSprintJSONLine(line string) (sprintSnapshot, bool) {
	var snap sprintSnapshot
	if err := json.Unmarshal([]byte(line), &snap); err != nil {
		return sprintSnapshot{}, false
	}
	if snap.ID == "" {
		return sprintSnapshot{}, false
	}
	return snap, true
}

func setDifference(a, b []string) []string {
	if len(a) == 0 {
		return nil
	}
	mb := make(map[string]bool, len(b))
	for _, v := range b {
		mb[v] = true
	}
	var out []string
	for _, v := range a {
		if v == "" {
			continue
		}
		if !mb[v] {
			out = append(out, v)
		}
	}
	return out
}

// calculateBurndownAt is a deterministic variant of calculateBurndown for testing.
func calculateBurndownAt(sprint *model.Sprint, issues []model.Issue, now time.Time) BurndownOutput {
	return calculateBurndownAtWithThresholds(sprint, issues, nil, now, analysis.DefaultAtRiskThresholds())
}

// calculateBurndownAtWithThresholds computes sprint burndown using explicit at-risk thresholds.
func calculateBurndownAtWithThresholds(sprint *model.Sprint, issues []model.Issue, readiness *model.ReadinessIndex, now time.Time, thresholds analysis.AtRiskThresholds) BurndownOutput {
	// Build issue map for sprint beads
	issueMap := make(map[string]model.Issue, len(issues))
	for _, iss := range issues {
		issueMap[iss.ID] = iss
	}

	// Collect sprint issues (deduplicating duplicate bead IDs in sprints.jsonl)
	seenBead := make(map[string]bool, len(sprint.BeadIDs))
	dedupedIDs := make([]string, 0, len(sprint.BeadIDs))
	var sprintIssues []model.Issue
	for _, beadID := range sprint.BeadIDs {
		if seenBead[beadID] {
			continue
		}
		seenBead[beadID] = true
		dedupedIDs = append(dedupedIDs, beadID)
		if iss, ok := issueMap[beadID]; ok {
			sprintIssues = append(sprintIssues, iss)
		}
	}
	dedupedSprint := *sprint
	dedupedSprint.BeadIDs = dedupedIDs

	bd := analysis.ComputeSprintBurndown(&dedupedSprint, sprintIssues, now)
	return BurndownOutput{
		SprintID:          dedupedSprint.ID,
		SprintName:        dedupedSprint.Name,
		StartDate:         dedupedSprint.StartDate,
		EndDate:           dedupedSprint.EndDate,
		TotalDays:         bd.TotalDays,
		ElapsedDays:       bd.ElapsedDays,
		RemainingDays:     bd.RemainingDays,
		TotalIssues:       bd.TotalIssues,
		CompletedIssues:   bd.CompletedIssues,
		RemainingIssues:   bd.RemainingIssues,
		IdealBurnRate:     bd.IdealBurnRate,
		ActualBurnRate:    bd.ActualBurnRate,
		ProjectedComplete: bd.ProjectedComplete,
		OnTrack:           bd.OnTrack,
		DailyPoints:       bd.DailyPoints,
		IdealLine:         bd.IdealLine,
		ScopeChanges:      nil,
		AtRisk:            analysis.DetectAtRiskWithReadiness(issues, &dedupedSprint, readiness, now, thresholds),
	}
}

// generateIdealLineScoped is generateIdealLine made scope-aware: at each
// scope-change date the remaining count moves by the added/removed beads and
// the ideal trajectory re-linearizes from that day's remaining count to zero at
// the sprint end, so a mid-sprint addition shows as a slope change instead of a
// misleading "behind schedule" gap. Without events it equals generateIdealLine.
func generateIdealLineScoped(sprint *model.Sprint, totalIssues int, events []ScopeChangeEvent) []model.BurndownPoint {
	if len(events) == 0 {
		return generateIdealLine(sprint, totalIssues)
	}
	if sprint.StartDate.IsZero() || sprint.EndDate.IsZero() {
		return nil
	}
	totalDays := int(sprint.EndDate.Sub(sprint.StartDate).Hours()/24) + 1
	if totalDays <= 0 {
		return nil
	}
	dayOf := func(t time.Time) int {
		return int(t.Sub(sprint.StartDate).Hours() / 24)
	}
	// Net scope change per sprint day; events before the start count as part
	// of the initial scope, events after the end are ignored.
	delta := make(map[int]int)
	initial := totalIssues
	for _, ev := range events {
		change := 0
		switch ev.Action {
		case "added":
			change = 1
		case "removed":
			change = -1
		}
		d := dayOf(ev.Date)
		switch {
		case d <= 0:
			// Already part of the starting scope: nothing to replay.
		case d > totalDays:
			// After the sprint window: not part of the plan.
		default:
			delta[d] += change
			initial -= change
		}
	}
	if initial < 0 {
		initial = 0
	}

	// Each segment burns linearly from segRemaining at segStart to zero at the
	// sprint end, using the same truncating arithmetic as generateIdealLine so
	// a sprint whose events all fall outside the window yields the identical
	// line.
	var points []model.BurndownPoint
	segStart := 0
	segRemaining := initial
	idealAt := func(day int) int {
		daysLeft := totalDays - segStart
		if daysLeft <= 0 {
			return segRemaining
		}
		burnPerDay := float64(segRemaining) / float64(daysLeft)
		rem := segRemaining - int(float64(day-segStart)*burnPerDay)
		if rem < 0 {
			rem = 0
		}
		return rem
	}
	for i := 0; i <= totalDays; i++ {
		if d, ok := delta[i]; ok && d != 0 && i > 0 {
			segRemaining = idealAt(i) + d
			if segRemaining < 0 {
				segRemaining = 0
			}
			segStart = i
		}
		rem := idealAt(i)
		points = append(points, model.BurndownPoint{
			Date:      sprint.StartDate.AddDate(0, 0, i),
			Remaining: rem,
			Completed: totalIssues - rem,
		})
	}
	return points
}

// generateDailyBurndown creates actual burndown points based on issue closure dates
func generateDailyBurndown(sprint *model.Sprint, issues []model.Issue, now time.Time) []model.BurndownPoint {
	return analysis.GenerateDailyBurndown(sprint, issues, now)
}

// generateIdealLine creates the ideal burndown line
func generateIdealLine(sprint *model.Sprint, totalIssues int) []model.BurndownPoint {
	return analysis.GenerateIdealBurndownLine(sprint, totalIssues)
}

// generateJQHelpers creates a markdown document with jq snippets for agent brief
func generateJQHelpers() string {
	return `# jq Helper Snippets

Quick reference for extracting data from the agent brief JSON files.

## triage.json

### Top Picks
` + "```bash" + `
# Get top 3 recommendations
jq '.quick_ref.top_picks[:3]' triage.json

# Get IDs of top picks
jq '.quick_ref.top_picks[].id' triage.json

# Get top pick with highest unblocks
jq '.quick_ref.top_picks | max_by(.unblocks)' triage.json
` + "```" + `

### Recommendations
` + "```bash" + `
# List all recommendations with scores
jq '.recommendations[] | {id, score, action}' triage.json

# Filter high-score items (score > 0.15)
jq '.recommendations[] | select(.score > 0.15)' triage.json

# Get breakdown metrics
jq '.recommendations[] | {id, pr: .breakdown.pagerank_norm, bw: .breakdown.betweenness_norm}' triage.json
` + "```" + `

### Quick Wins
` + "```bash" + `
# List quick wins
jq '.quick_wins[] | {id, title, reason}' triage.json

# Count quick wins
jq '.quick_wins | length' triage.json
` + "```" + `

### Blockers
` + "```bash" + `
# Get actionable blockers
jq '.blockers_to_clear[] | select(.actionable)' triage.json

# Sort by unblocks count
jq '.blockers_to_clear | sort_by(-.unblocks_count)' triage.json
` + "```" + `

## insights.json

### Graph Metrics
` + "```bash" + `
# Top PageRank issues
jq '.full_stats.pagerank | to_entries | sort_by(-.value)[:5]' insights.json

# Top betweenness bottlenecks
jq '.Bottlenecks[:5]' insights.json

# Find hub issues (strong dependency aggregators)
jq '.Hubs[:3]' insights.json
` + "```" + `

### Project Health
` + "```bash" + `
# Get velocity metrics
jq '.Velocity' insights.json

# List critical-path keystones
jq '.Keystones[:5]' insights.json

# Top operational risk issues (churn, fan variance, cross-repo, stale blocked)
jq '(.high_risk // [])[:5] | map({issue_id, composite_risk, explanation})' insights.json
` + "```" + `

## Additional Analytical Files (emitted when applicable)
` + "```bash" + `
# Parallel execution tracks for multi-agent dispatch
jq '(.plan.tracks // [])[] | {track: .track_id, items: [.items[].id]}' plan.json

# Full drift & baseline alerts with suggested actions
jq '(.alerts // [])[] | {severity, type, issue_id, message, suggested_action}' drift.json

# Hygiene suggestions (duplicates, missing deps, cycle breaks)
jq '(.suggestions // [])[] | {type, confidence, target_bead, action_command}' suggestions.json

# Label health, 4-week velocity & blockage cascades
jq '(.labels // [])[] | {label, health, health_level, blocked_count, trend: .trend_direction}' labels.json
jq '(.cascades // [])[] | {source: .source_label, blocked_count, total_impact, affected: .affected_labels}' labels.json

# Global Graham capacity bounds & priority misalignment alerts
jq '.global_capacity' forecast.json
jq '(.priority_recommendations // [])[] | {id: .issue_id, from: .current_priority, to: .suggested_priority, conf: .confidence}' forecast.json

# Active sprints & burndown
jq '(.sprints // [])[] | {id, name, on_track: .burndown.on_track, remaining: .burndown.remaining_issues}' sprints.json

# Code hotspots, suspicious orphan commits & hydrated per-bead history (with --pages-include-history)
jq '(.file_hotspots // [])[:5] | .[] | {path, open_beads, co_changed}' history.json
jq '(.orphans // [])[] | {short_sha, suspicion_score, probable_bead_id, confirm_command}' history.json
# Hydrate compact commit_catalog / bead_catalog entries for a specific bead ID
jq --arg id "bv-123" '. as $h | ($h.histories[$id].commits // []) | map(($h.commit_catalog[.sha] // {}) + .)' history.json
jq --arg id "bv-123" '. as $h | ($h.histories[$id].related // []) | map(($h.bead_catalog[.bead_id] // {}) + .)' history.json

# Snapshot changelog since a git ref (with --diff-since <ref>)
jq '{since: .diff_since, from: .resolved_revision, summary: .diff.summary, added: [.diff.new_issues[].id], closed: [.diff.closed_issues[].id]}' diff.json
` + "```" + `

## Combining Files
` + "```bash" + `
# Cross-reference top picks with insights
jq -s '.[0].quick_ref.top_picks[0].id as $id | .[1].full_stats.pagerank[$id] // 0' triage.json insights.json

# Export summary to CSV
jq -r '.recommendations[] | [.id, .score, .action] | @csv' triage.json
` + "```" + `
`
}

// TimeTravelCatalogCommit stores deduplicated git commit metadata once per SHA in
// TimeTravelHistory.CommitCatalog so per-bead Histories entries do not repeat
// short_sha, message, author, and timestamp across correlated beads.
type TimeTravelCatalogCommit struct {
	ShortSHA  string `json:"short_sha,omitempty"`
	Message   string `json:"message,omitempty"`
	Author    string `json:"author,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
}

// TimeTravelBeadCommit is a compact per-bead correlated commit record attached
// to history.json for Issue Detail Modal display. When CommitCatalog is present,
// shared commit metadata (short_sha, message, author, timestamp) is stored once
// in CommitCatalog[sha] and omitted here unless overriding the catalog entry.
type TimeTravelBeadCommit struct {
	SHA        string  `json:"sha"`
	ShortSHA   string  `json:"short_sha,omitempty"`
	Message    string  `json:"message,omitempty"`
	Author     string  `json:"author,omitempty"`
	Timestamp  string  `json:"timestamp,omitempty"`
	Method     string  `json:"method,omitempty"`
	Confidence float64 `json:"confidence,omitempty"`
}

// TimeTravelCatalogBead stores deduplicated bead title/status metadata once per bead ID
// in TimeTravelHistory.BeadCatalog so per-bead Histories[].Related entries avoid repeating
// long titles and statuses across correlated beads.
type TimeTravelCatalogBead struct {
	Title  string `json:"title,omitempty"`
	Status string `json:"status,omitempty"`
}

// TimeTravelRelatedBead is a compact related-work link (file/commit overlap) attached
// to a bead's history record in history.json for Issue Detail Modal display. When
// BeadCatalog is present, title and status are stored once in BeadCatalog[bead_id]
// and omitted here unless overriding the catalog entry.
type TimeTravelRelatedBead struct {
	BeadID        string   `json:"bead_id"`
	Title         string   `json:"title,omitempty"`
	Status        string   `json:"status,omitempty"`
	RelationType  string   `json:"relation_type"`
	Relevance     int      `json:"relevance"`
	SharedFiles   []string `json:"shared_files,omitempty"`
	SharedCommits int      `json:"shared_commits,omitempty"`
}

// TimeTravelFileHotspot summarizes a high-contention file touched by multiple exported beads.
type TimeTravelFileHotspot struct {
	Path        string   `json:"path"`
	TotalBeads  int      `json:"total_beads"`
	OpenBeads   int      `json:"open_beads"`
	ClosedBeads int      `json:"closed_beads"`
	OpenBeadIDs []string `json:"open_bead_ids,omitempty"`
	CoChanged   []string `json:"co_changed,omitempty"`
}

// TimeTravelCluster summarizes a tightly coupled group of beads detected via ImpactNetwork.
type TimeTravelCluster struct {
	ClusterID     int      `json:"cluster_id"`
	Label         string   `json:"label"`
	CentralBead   string   `json:"central_bead,omitempty"`
	BeadIDs       []string `json:"bead_ids"`
	InternalEdges int      `json:"internal_edges"`
	Connectivity  float64  `json:"connectivity"`
	SharedFiles   []string `json:"shared_files,omitempty"`
}

// TimeTravelOrphan summarizes a suspicious unlinked commit detected via OrphanDetector.
type TimeTravelOrphan struct {
	SHA                string `json:"sha"`
	ShortSHA           string `json:"short_sha"`
	Message            string `json:"message"`
	Author             string `json:"author,omitempty"`
	Timestamp          string `json:"timestamp,omitempty"`
	SuspicionScore     int    `json:"suspicion_score"`
	ProbableBeadID     string `json:"probable_bead_id,omitempty"`
	ProbableBeadTitle  string `json:"probable_bead_title,omitempty"`
	ProbableConfidence int    `json:"probable_confidence,omitempty"`
	ConfirmCommand     string `json:"confirm_command,omitempty"`
}

// computeBlockedCycleTime computes explicit blocked-status wait duration and transition
// count in git parent->child event order (resilient to zero timestamps and empty After.Status).
func computeBlockedCycleTime(events []correlation.BeadEvent, currentStatus string, relNow time.Time) (blockedHours *float64, blockedTransitions int) {
	if len(events) == 0 {
		return nil, 0
	}
	var blockedSince *time.Time
	inBlocked := false
	var totalBlocked time.Duration
	measuredIntervals := 0
	for _, ev := range events {
		afterStatus := ""
		if ev.After != nil {
			afterStatus = strings.ToLower(strings.TrimSpace(ev.After.Status))
		}
		if afterStatus == "" {
			switch ev.EventType {
			case correlation.EventClosed, correlation.EventDeleted:
				afterStatus = "closed"
			case correlation.EventClaimed:
				afterStatus = "in_progress"
			case correlation.EventReopened:
				afterStatus = "open"
			}
		}
		if afterStatus == "blocked" {
			if !inBlocked {
				inBlocked = true
				blockedTransitions++
			}
			if blockedSince == nil && !ev.Timestamp.IsZero() {
				ts := ev.Timestamp
				blockedSince = &ts
			}
		} else if afterStatus != "" && inBlocked {
			if blockedSince != nil && !ev.Timestamp.IsZero() && ev.Timestamp.After(*blockedSince) {
				totalBlocked += ev.Timestamp.Sub(*blockedSince)
				measuredIntervals++
			}
			inBlocked = false
			blockedSince = nil
		}
	}
	if inBlocked && blockedSince != nil && strings.EqualFold(strings.TrimSpace(currentStatus), "blocked") && relNow.After(*blockedSince) {
		totalBlocked += relNow.Sub(*blockedSince)
		measuredIntervals++
	}
	if blockedTransitions > 0 || totalBlocked > 0 {
		if totalBlocked > 0 || measuredIntervals > 0 {
			h := math.Round(totalBlocked.Hours()*100) / 100
			blockedHours = &h
		}
	}
	return blockedHours, blockedTransitions
}

// TimeTravelCycleTime holds per-bead lead/cycle-time durations in hours for history.json (W38-6, W41-6).
type TimeTravelCycleTime struct {
	CreateToClaimHours *float64 `json:"create_to_claim_hours,omitempty"`
	ClaimToCloseHours  *float64 `json:"claim_to_close_hours,omitempty"`
	TotalHours         *float64 `json:"total_hours,omitempty"`
	BlockedHours       *float64 `json:"blocked_hours,omitempty"`
	BlockedTransitions int      `json:"blocked_transitions,omitempty"`
}

// TimeTravelMilestones captures canonical lifecycle milestone dates (YYYY-MM-DD UTC) for one bead in history.json (W38-6).
type TimeTravelMilestones struct {
	Created  string `json:"created,omitempty"`
	Claimed  string `json:"claimed,omitempty"`
	Closed   string `json:"closed,omitempty"`
	Reopened string `json:"reopened,omitempty"`
}

// TimeTravelBeadHistory holds correlated commits, lifecycle telemetry, and related work for one bead in history.json.
type TimeTravelBeadHistory struct {
	Commits    []TimeTravelBeadCommit  `json:"commits,omitempty"`
	Related    []TimeTravelRelatedBead `json:"related,omitempty"`
	CycleTime  *TimeTravelCycleTime    `json:"cycle_time,omitempty"`
	Milestones *TimeTravelMilestones   `json:"milestones,omitempty"`
}

// TimeTravelHistory represents the history data format for time-travel animation (bv-z38b)
type TimeTravelHistory struct {
	GeneratedAt string             `json:"generated_at"`
	Commits     []TimeTravelCommit `json:"commits"`
	// InitialBeads were observed unresolved before their first retained event.
	InitialBeads  []string                           `json:"initial_beads,omitempty"`
	Sprints       []model.Sprint                     `json:"sprints,omitempty"`
	CommitCatalog map[string]TimeTravelCatalogCommit `json:"commit_catalog,omitempty"`
	BeadCatalog   map[string]TimeTravelCatalogBead   `json:"bead_catalog,omitempty"`
	Histories     map[string]*TimeTravelBeadHistory  `json:"histories,omitempty"`
	FileHotspots  []TimeTravelFileHotspot            `json:"file_hotspots,omitempty"`
	Clusters      []TimeTravelCluster                `json:"clusters,omitempty"`
	Orphans       []TimeTravelOrphan                 `json:"orphans,omitempty"`
	OrphanRatio   float64                            `json:"orphan_ratio,omitempty"`
}

// HydrateBeadCommit resolves shared commit metadata from CommitCatalog while
// preserving any per-entry overrides and legacy flat payloads without CommitCatalog.
func (h *TimeTravelHistory) HydrateBeadCommit(c TimeTravelBeadCommit) TimeTravelBeadCommit {
	out := c
	if h != nil && c.SHA != "" && len(h.CommitCatalog) > 0 {
		if cat, ok := h.CommitCatalog[c.SHA]; ok {
			if out.ShortSHA == "" {
				out.ShortSHA = cat.ShortSHA
			}
			if out.Message == "" {
				out.Message = cat.Message
			}
			if out.Author == "" {
				out.Author = cat.Author
			}
			if out.Timestamp == "" {
				out.Timestamp = cat.Timestamp
			}
		}
	}
	if out.ShortSHA == "" && out.SHA != "" {
		if len(out.SHA) >= 7 {
			out.ShortSHA = out.SHA[:7]
		} else {
			out.ShortSHA = out.SHA
		}
	}
	return out
}

// HydrateBeadCommits returns the hydrated commit slice for beadID.
func (h *TimeTravelHistory) HydrateBeadCommits(beadID string) []TimeTravelBeadCommit {
	if h == nil || beadID == "" {
		return nil
	}
	bh := h.Histories[beadID]
	if bh == nil || len(bh.Commits) == 0 {
		return nil
	}
	out := make([]TimeTravelBeadCommit, len(bh.Commits))
	for i, c := range bh.Commits {
		out[i] = h.HydrateBeadCommit(c)
	}
	return out
}

// HydrateRelatedBead resolves shared title/status metadata from BeadCatalog while
// preserving any per-entry overrides and legacy flat payloads without BeadCatalog.
func (h *TimeTravelHistory) HydrateRelatedBead(r TimeTravelRelatedBead) TimeTravelRelatedBead {
	out := r
	if h != nil && r.BeadID != "" && len(h.BeadCatalog) > 0 {
		if cat, ok := h.BeadCatalog[r.BeadID]; ok {
			if out.Title == "" {
				out.Title = cat.Title
			}
			if out.Status == "" {
				out.Status = cat.Status
			}
		}
	}
	return out
}

// HydrateBeadRelated returns the hydrated related-work slice for beadID.
func (h *TimeTravelHistory) HydrateBeadRelated(beadID string) []TimeTravelRelatedBead {
	if h == nil || beadID == "" {
		return nil
	}
	bh := h.Histories[beadID]
	if bh == nil || len(bh.Related) == 0 {
		return nil
	}
	out := make([]TimeTravelRelatedBead, len(bh.Related))
	for i, r := range bh.Related {
		out[i] = h.HydrateRelatedBead(r)
	}
	return out
}

// TimeTravelCommit represents a single commit in the time-travel history
type TimeTravelCommit struct {
	SHA          string   `json:"sha"`
	Date         string   `json:"date"`
	Message      string   `json:"message,omitempty"`
	BeadsAdded   []string `json:"beads_added,omitempty"`
	BeadsClosed  []string `json:"beads_closed,omitempty"`
	BeadsRemoved []string `json:"beads_removed,omitempty"`
}

// timeTravelCommitLimit bounds how many tracker commits the time-travel
// history reads. It is a variable only so tests can use a small window.
var timeTravelCommitLimit = 500

// generateHistoryForExport creates time-travel history data from git history
func generateHistoryForExport(issues []model.Issue) (*TimeTravelHistory, error) {
	return generateHistoryForExportContext(RobotContext{Issues: issues})
}

func generateHistoryForExportContext(ctx RobotContext) (*TimeTravelHistory, error) {
	issues := ctx.Issues
	correlation.SetDiskCacheEnabled(true)

	commitLimit := timeTravelCommitLimit
	if ctx.HistoryLimit > 0 {
		commitLimit = ctx.HistoryLimit
	}

	type repoRootOrderTarget struct {
		root string
		rev  string
	}
	var (
		report               *correlation.HistoryReport
		singleRepoCorrelator *correlation.Correlator
		repoRoots            []repoRootOrderTarget
		err                  error
	)
	if ctx.SourceKind == "workspace" && ctx.SourceAuthority != nil {
		report, err = generateWorkspaceCorrelationReport(ctx, correlation.CorrelatorOptions{
			Limit:    commitLimit,
			Revision: ctx.AsOfCommit,
		}, false)
		if err != nil {
			return nil, err
		}
		sources, _ := resolveWorkspaceCorrelationSources(ctx)
		seenRoots := make(map[string]bool)
		for _, ws := range sources {
			if ctx.Repo != "" && !sourceMatchesRepoFilter(ws.source, ctx.Repo) {
				continue
			}
			cleanRoot := filepath.Clean(ws.repoRoot)
			if cleanRoot != "" && !seenRoots[cleanRoot] {
				seenRoots[cleanRoot] = true
				rev := workspaceSourceRevision(ctx, ws.source, ctx.AsOfCommit)
				if rev == "" {
					rev = "HEAD"
				}
				repoRoots = append(repoRoots, repoRootOrderTarget{root: cleanRoot, rev: rev})
			}
		}
		if len(repoRoots) == 0 {
			return nil, fmt.Errorf("no git repositories available in workspace")
		}
	} else {
		repoDir := ctx.ProjectDir
		if repoDir == "" {
			repoDir, err = resolveCLIProjectDir()
			if err != nil {
				return nil, err
			}
		}
		exportBeadsDir, _ := loader.GetBeadsDir(repoDir)
		if err := correlation.ValidateRepositoryWithBeadsDir(repoDir, exportBeadsDir); err != nil {
			return nil, err
		}
		beadsDir, fallbackBeadsPath, err := resolveCorrelationBeadsPath(repoDir)
		if err != nil && ctx.AsOf == "" {
			return nil, err
		}
		beadsPath, ctxPathErr := resolveCorrelationBeadsPathForContext(ctx, repoDir)
		if ctxPathErr != nil || beadsPath == "" {
			beadsPath = fallbackBeadsPath
		}
		if beadsPath == "" && err != nil {
			return nil, err
		}
		beadInfos := make([]correlation.BeadInfo, len(issues))
		for i, issue := range issues {
			beadInfos[i] = correlation.BeadInfo{
				ID:     issue.ID,
				Title:  issue.Title,
				Status: string(issue.Status),
			}
		}
		correlator := correlation.NewCorrelator(repoDir, beadsPath)
		if ctx.AsOf == "" && beadsDir != "" {
			feedbackStore := correlation.NewFeedbackStore(beadsDir)
			if err := feedbackStore.Load(); err != nil {
				return nil, fmt.Errorf("loading correlation feedback: %w", err)
			}
			correlator = correlator.WithFeedbackStore(feedbackStore)
		}
		singleRepoCorrelator = correlator
		report, err = correlator.GenerateReportCached(beadInfos, correlation.CorrelatorOptions{
			Limit:    commitLimit,
			Revision: ctx.AsOfCommit,
		})
		if err != nil {
			return nil, err
		}
		rev := "HEAD"
		if ctx.AsOfCommit != "" {
			rev = ctx.AsOfCommit
		}
		repoRoots = []repoRootOrderTarget{{root: repoDir, rev: rev}}
	}

	// Timeline visibility follows observed issue records, not inferred code
	// correlations or today's status. A closed issue can be reopened, and an
	// ordinary edit to a closed record must not make it visible again.
	commitMap := make(map[string]*TimeTravelCommit)

	for beadID, history := range report.Histories {
		for _, event := range history.Events {
			if event.CommitSHA == "" || event.Timestamp.IsZero() {
				continue
			}
			ttCommit, exists := commitMap[event.CommitSHA]
			if !exists {
				ttCommit = &TimeTravelCommit{
					SHA:     event.CommitSHA,
					Date:    event.Timestamp.Format(time.RFC3339),
					Message: event.CommitMsg,
				}
				commitMap[event.CommitSHA] = ttCommit
			}

			switch event.EventType {
			case correlation.EventCreated, correlation.EventReopened:
				ttCommit.BeadsAdded = append(ttCommit.BeadsAdded, beadID)
				if event.After != nil && (strings.EqualFold(strings.TrimSpace(event.After.Status), "closed") || strings.EqualFold(strings.TrimSpace(event.After.Status), "tombstone")) {
					ttCommit.BeadsClosed = append(ttCommit.BeadsClosed, beadID)
				}
			case correlation.EventClosed:
				ttCommit.BeadsClosed = append(ttCommit.BeadsClosed, beadID)
			case correlation.EventDeleted:
				ttCommit.BeadsRemoved = append(ttCommit.BeadsRemoved, beadID)
			}
		}
	}

	var commits []TimeTravelCommit
	for _, commit := range commitMap {
		if len(commit.BeadsAdded) > 0 {
			sort.Strings(commit.BeadsAdded)
			commit.BeadsAdded = slices.Compact(commit.BeadsAdded)
		}
		if len(commit.BeadsClosed) > 0 {
			sort.Strings(commit.BeadsClosed)
			commit.BeadsClosed = slices.Compact(commit.BeadsClosed)
		}
		if len(commit.BeadsRemoved) > 0 {
			sort.Strings(commit.BeadsRemoved)
			commit.BeadsRemoved = slices.Compact(commit.BeadsRemoved)
		}
		commits = append(commits, *commit)
	}

	type commitRank struct {
		repoIndex int
		rank      int
	}
	order := make(map[string]commitRank)
	for repoIdx, target := range repoRoots {
		orderCmd := exec.Command("git", "--no-replace-objects", "log", "--format=%H", "--topo-order", target.rev)
		orderCmd.Dir = target.root
		orderCmd.Env = sanitizedGitEnvForCLI()
		orderOutput, err := orderCmd.Output()
		if err != nil {
			if len(repoRoots) == 1 {
				return nil, fmt.Errorf("ordering timeline commits: %w", err)
			}
			continue
		}
		for i, sha := range strings.Fields(string(orderOutput)) {
			if _, exists := order[sha]; !exists {
				order[sha] = commitRank{repoIndex: repoIdx, rank: -i}
			}
		}
	}
	for _, commit := range commits {
		if _, ok := order[commit.SHA]; !ok {
			return nil, fmt.Errorf("timeline commit %s missing from source history", commit.SHA)
		}
	}
	sort.Slice(commits, func(i, j int) bool {
		ri, rj := order[commits[i].SHA], order[commits[j].SHA]
		if ri.repoIndex == rj.repoIndex {
			return ri.rank < rj.rank
		}
		if commits[i].Date != commits[j].Date {
			return commits[i].Date < commits[j].Date
		}
		return commits[i].SHA < commits[j].SHA
	})

	var initialBeads []string
	for beadID, history := range report.Histories {
		var first *correlation.BeadEvent
		for i := range history.Events {
			event := &history.Events[i]
			if _, ok := commitMap[event.CommitSHA]; !ok {
				continue
			}
			if first == nil || order[event.CommitSHA].rank < order[first.CommitSHA].rank {
				first = event
			}
		}
		if first == nil || !first.TransitionObserved || first.Before == nil {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(first.Before.Status))
		if status != "" && status != "closed" && status != "tombstone" {
			initialBeads = append(initialBeads, beadID)
		}
	}
	sort.Strings(initialBeads)

	sprintWorkDir := ctx.ProjectDir
	if sprintWorkDir == "" && len(repoRoots) > 0 {
		sprintWorkDir = repoRoots[0].root
	}
	sprints, sErr := loadSprintsForContext(ctx, sprintWorkDir)
	if sErr != nil && len(repoRoots) <= 1 {
		return nil, fmt.Errorf("loading timeline sprints: %w", sErr)
	}
	sort.Slice(sprints, func(i, j int) bool {
		if !sprints[i].StartDate.Equal(sprints[j].StartDate) {
			return sprints[i].StartDate.Before(sprints[j].StartDate)
		}
		return sprints[i].ID < sprints[j].ID
	})

	exportedIDSet := make(map[string]bool, len(issues))
	for _, iss := range issues {
		if ctx.CandidateIDs != nil && !ctx.CandidateIDs[iss.ID] {
			continue
		}
		exportedIDSet[iss.ID] = true
	}
	// P17-6: Enforce exported scope even when a filter/recipe matches 0 issues.
	enforceScope := len(exportedIDSet) > 0 ||
		ctx.CandidateIDs != nil ||
		strings.TrimSpace(ctx.LabelScope) != "" ||
		strings.TrimSpace(ctx.Repo) != "" ||
		ctx.ActiveRecipe != nil ||
		len(ctx.FullIssues) > len(issues)

	scopedHistories := make(map[string]correlation.BeadHistory, len(report.Histories))
	for beadID, history := range report.Histories {
		if enforceScope && !exportedIDSet[beadID] {
			continue
		}
		scopedHistories[beadID] = history
	}
	scopedReport := &correlation.HistoryReport{
		Histories:   scopedHistories,
		CommitIndex: report.CommitIndex,
	}
	fileLookup := correlation.NewFileLookup(scopedReport)
	rawHotspots := fileLookup.GetHotspots(0)
	sort.Slice(rawHotspots, func(i, j int) bool {
		if rawHotspots[i].OpenBeads != rawHotspots[j].OpenBeads {
			return rawHotspots[i].OpenBeads > rawHotspots[j].OpenBeads
		}
		if rawHotspots[i].TotalBeads != rawHotspots[j].TotalBeads {
			return rawHotspots[i].TotalBeads > rawHotspots[j].TotalBeads
		}
		return rawHotspots[i].FilePath < rawHotspots[j].FilePath
	})
	var fileHotspots []TimeTravelFileHotspot
	for _, hs := range rawHotspots {
		if hs.TotalBeads < 2 {
			continue
		}
		var openIDs []string
		if lookup := fileLookup.LookupByFile(hs.FilePath); lookup != nil {
			for _, ref := range lookup.OpenBeads {
				if enforceScope && !exportedIDSet[ref.BeadID] {
					continue
				}
				openIDs = append(openIDs, ref.BeadID)
			}
			sort.Strings(openIDs)
			if len(openIDs) > 6 {
				openIDs = openIDs[:6]
			}
		}
		var coChanged []string
		if co := fileLookup.GetRelatedFiles(hs.FilePath, 0.3, 3); co != nil {
			for _, rf := range co.RelatedFiles {
				if strings.TrimSpace(rf.FilePath) != "" {
					coChanged = append(coChanged, rf.FilePath)
				}
			}
		}
		fileHotspots = append(fileHotspots, TimeTravelFileHotspot{
			Path:        hs.FilePath,
			TotalBeads:  hs.TotalBeads,
			OpenBeads:   hs.OpenBeads,
			ClosedBeads: hs.ClosedBeads,
			OpenBeadIDs: openIDs,
			CoChanged:   coChanged,
		})
		if len(fileHotspots) >= 15 {
			break
		}
	}

	relNow := ctx.ReferenceNow()

	// Build scoped ImpactNetwork clusters (W28-4)
	var exportClusters []TimeTravelCluster
	if len(scopedHistories) >= 2 {
		if net := correlation.NewNetworkBuilderWithIssues(scopedReport, issues).BuildAt(relNow); net != nil && len(net.Clusters) > 0 {
			for _, cl := range net.Clusters {
				var scopedIDs []string
				for _, bid := range cl.BeadIDs {
					if !enforceScope || exportedIDSet[bid] {
						scopedIDs = append(scopedIDs, bid)
					}
				}
				if len(scopedIDs) < 2 {
					continue
				}
				sort.Strings(scopedIDs)
				central := cl.CentralBead
				if enforceScope && !exportedIDSet[central] {
					central = scopedIDs[0]
				}
				sharedFiles := append([]string(nil), cl.SharedFiles...)
				sort.Strings(sharedFiles)
				if len(sharedFiles) > 5 {
					sharedFiles = sharedFiles[:5]
				}
				exportClusters = append(exportClusters, TimeTravelCluster{
					ClusterID:     cl.ClusterID,
					Label:         cl.Label,
					CentralBead:   central,
					BeadIDs:       scopedIDs,
					InternalEdges: cl.InternalEdges,
					Connectivity:  cl.InternalConnectivity,
					SharedFiles:   sharedFiles,
				})
			}
			sort.Slice(exportClusters, func(i, j int) bool {
				if len(exportClusters[i].BeadIDs) != len(exportClusters[j].BeadIDs) {
					return len(exportClusters[i].BeadIDs) > len(exportClusters[j].BeadIDs)
				}
				if exportClusters[i].InternalEdges != exportClusters[j].InternalEdges {
					return exportClusters[i].InternalEdges > exportClusters[j].InternalEdges
				}
				return exportClusters[i].CentralBead < exportClusters[j].CentralBead
			})
			if len(exportClusters) > 8 {
				exportClusters = exportClusters[:8]
			}
		}
	}

	// Detect suspicious unlinked commits (OrphanDetector, W28-4), strictly scoped to exportedIDSet.
	var exportOrphans []TimeTravelOrphan
	var orphanRatio float64
	var rawOrphanReport *correlation.OrphanReport
	if ctx.SourceKind == "workspace" && ctx.SourceAuthority != nil {
		if rep, oErr := detectWorkspaceOrphans(ctx, commitLimit); oErr == nil && rep != nil {
			rawOrphanReport = rep
		}
	} else if len(repoRoots) > 0 && repoRoots[0].root != "" {
		orphanGitRoot := repoRoots[0].root
		if gitRoot, grErr := correlation.FindGitRoot(orphanGitRoot); grErr == nil && gitRoot != "" {
			orphanGitRoot = gitRoot
		}
		canonOrphanPath := func(p string) string {
			p = strings.TrimSpace(p)
			if p == "" {
				return ""
			}
			if abs, aErr := filepath.Abs(p); aErr == nil {
				p = abs
			}
			if eval, eErr := filepath.EvalSymlinks(p); eErr == nil && eval != "" {
				p = eval
			}
			return filepath.Clean(p)
		}
		canonGitRoot := canonOrphanPath(orphanGitRoot)
		var orphanStoreDirs []string
		workDir := ctx.ProjectDir
		if workDir == "" {
			workDir = repoRoots[0].root
		}
		if resolvedBP, bpErr := resolveCorrelationBeadsPathForContext(ctx, workDir); bpErr == nil && resolvedBP != "" {
			storeDir := filepath.Clean(filepath.Dir(resolvedBP))
			if !filepath.IsAbs(storeDir) {
				storeDir = filepath.Clean(filepath.Join(workDir, storeDir))
			}
			canonStoreDir := canonOrphanPath(storeDir)
			if rel, relErr := filepath.Rel(canonGitRoot, canonStoreDir); relErr == nil && rel != "." && rel != "" && !strings.HasPrefix(rel, "..") {
				orphanStoreDirs = append(orphanStoreDirs, filepath.ToSlash(rel))
			}
		}
		orphanBaseReport := report
		fullIssues := ctx.FullIssues
		if len(fullIssues) == 0 {
			fullIssues = ctx.GraphIssues()
		}
		if singleRepoCorrelator != nil && len(fullIssues) > len(issues) {
			fullBeadInfos := make([]correlation.BeadInfo, len(fullIssues))
			for i, issue := range fullIssues {
				fullBeadInfos[i] = correlation.BeadInfo{
					ID:     issue.ID,
					Title:  issue.Title,
					Status: string(issue.Status),
				}
			}
			if fullRep, fErr := singleRepoCorrelator.GenerateReportCached(fullBeadInfos, correlation.CorrelatorOptions{
				Limit:    commitLimit,
				Revision: ctx.AsOfCommit,
			}); fErr == nil && fullRep != nil {
				orphanBaseReport = fullRep
			}
		}
		if enforceScope && len(exportedIDSet) == 0 {
			// P35-A1-4: Explicit scope matching 0 issues emits 0 orphans and 0 orphan ratio.
			rawOrphanReport = &correlation.OrphanReport{
				GeneratedAt: relNow,
				Candidates:  []correlation.OrphanCandidate{},
				ByBead:      map[string][]string{},
			}
		} else {
			orphanDetector := correlation.NewOrphanDetectorAt(orphanBaseReport, orphanGitRoot, relNow).
				WithStoreDirs(orphanStoreDirs...)
			if enforceScope {
				orphanDetector.WithScopeFilter(exportedIDSet)
			}
			if rep, oErr := orphanDetector.
				DetectOrphans(correlation.ExtractOptions{Limit: commitLimit, Revision: ctx.AsOfCommit}); oErr == nil && rep != nil {
				rawOrphanReport = rep
			}
		}
	}
	if rawOrphanReport != nil {
		orphanRatio = rawOrphanReport.Stats.OrphanRatio
		candidates := make([]correlation.OrphanCandidate, 0, len(rawOrphanReport.Candidates))
		for _, cand := range rawOrphanReport.Candidates {
			if cand.SuspicionScore < 30 {
				continue
			}
			candidates = append(candidates, cand)
		}
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].SuspicionScore != candidates[j].SuspicionScore {
				return candidates[i].SuspicionScore > candidates[j].SuspicionScore
			}
			if !candidates[i].Timestamp.Equal(candidates[j].Timestamp) {
				return candidates[i].Timestamp.After(candidates[j].Timestamp)
			}
			return candidates[i].SHA < candidates[j].SHA
		})
		for _, cand := range candidates {
			item := TimeTravelOrphan{
				SHA:            cand.SHA,
				ShortSHA:       cand.ShortSHA,
				Message:        cand.Message,
				Author:         cand.Author,
				SuspicionScore: cand.SuspicionScore,
			}
			if item.ShortSHA == "" && len(item.SHA) >= 7 {
				item.ShortSHA = item.SHA[:7]
			}
			if !cand.Timestamp.IsZero() {
				item.Timestamp = cand.Timestamp.UTC().Format(time.RFC3339)
			}
			for _, pb := range cand.ProbableBeads {
				if enforceScope && !exportedIDSet[pb.BeadID] {
					continue
				}
				item.ProbableBeadID = pb.BeadID
				item.ProbableBeadTitle = pb.BeadTitle
				item.ProbableConfidence = pb.Confidence
				wsPrefix, wsOK := formatCorrelationWorkspacePrefix(ctx)
				canConfirm := ctx.AsOf == "" && ctx.AsOfCommit == "" && ctx.claimsProven() && wsOK
				if canConfirm && isSafeDepCLIArg(item.SHA) && isSafeDepCLIArg(pb.BeadID) {
					item.ConfirmCommand = fmt.Sprintf("bv %s--robot-confirm-correlation %s", wsPrefix, shellQuoteWord(item.SHA+":"+pb.BeadID))
				}
				break
			}
			exportOrphans = append(exportOrphans, item)
			if len(exportOrphans) >= 10 {
				break
			}
		}
	}
	relOpts := correlation.RelatedWorkOptions{
		MinRelevance:  20,
		MaxResults:    5,
		IncludeClosed: true,
		FileLookup:    fileLookup,
	}

	beadHistories := make(map[string]*TimeTravelBeadHistory)
	commitCatalog := make(map[string]TimeTravelCatalogCommit)
	beadCatalog := make(map[string]TimeTravelCatalogBead)
	rawCommitsByBead := make(map[string][]TimeTravelBeadCommit, len(scopedHistories))
	rawRelatedByBead := make(map[string][]TimeTravelRelatedBead, len(scopedHistories))
	scopedBeadIDs := make([]string, 0, len(scopedHistories))
	for beadID := range scopedHistories {
		scopedBeadIDs = append(scopedBeadIDs, beadID)
	}
	sort.Strings(scopedBeadIDs)

	// Pass 1: Collect retained per-bead commits & related items in deterministic sorted
	// bead order and seed commitCatalog / beadCatalog with the first non-empty canonical
	// metadata observed for each SHA / bead ID (P26-A5).
	for _, beadID := range scopedBeadIDs {
		history := scopedHistories[beadID]
		seenSHA := make(map[string]bool)
		var list []TimeTravelBeadCommit
		for _, c := range history.Commits {
			if c.SHA == "" || seenSHA[c.SHA] {
				continue
			}
			seenSHA[c.SHA] = true
			short := c.ShortSHA
			if short == "" {
				if len(c.SHA) >= 7 {
					short = c.SHA[:7]
				} else {
					short = c.SHA
				}
			}
			ts := ""
			if !c.Timestamp.IsZero() {
				ts = c.Timestamp.UTC().Format(time.RFC3339)
			}
			list = append(list, TimeTravelBeadCommit{
				SHA:        c.SHA,
				ShortSHA:   short,
				Message:    c.Message,
				Author:     c.Author,
				Timestamp:  ts,
				Method:     string(c.Method),
				Confidence: c.Confidence,
			})
		}
		for _, ev := range history.Events {
			if ev.CommitSHA == "" || seenSHA[ev.CommitSHA] {
				continue
			}
			seenSHA[ev.CommitSHA] = true
			short := ev.CommitSHA
			if len(short) > 7 {
				short = short[:7]
			}
			ts := ""
			if !ev.Timestamp.IsZero() {
				ts = ev.Timestamp.UTC().Format(time.RFC3339)
			}
			list = append(list, TimeTravelBeadCommit{
				SHA:        ev.CommitSHA,
				ShortSHA:   short,
				Message:    ev.CommitMsg,
				Author:     ev.Author,
				Timestamp:  ts,
				Method:     "lifecycle:" + string(ev.EventType),
				Confidence: 1.0,
			})
		}
		if len(list) > 0 {
			sort.Slice(list, func(i, j int) bool {
				if list[i].Timestamp != list[j].Timestamp {
					return list[i].Timestamp > list[j].Timestamp
				}
				return list[i].SHA < list[j].SHA
			})
			if len(list) > 20 {
				list = list[:20]
			}
			for _, item := range list {
				cat := commitCatalog[item.SHA]
				if cat.ShortSHA == "" && item.ShortSHA != "" {
					cat.ShortSHA = item.ShortSHA
				}
				if cat.Message == "" && item.Message != "" {
					cat.Message = item.Message
				}
				if cat.Author == "" && item.Author != "" {
					cat.Author = item.Author
				}
				if cat.Timestamp == "" && item.Timestamp != "" {
					cat.Timestamp = item.Timestamp
				}
				commitCatalog[item.SHA] = cat
			}
			rawCommitsByBead[beadID] = list
		}

		var related []TimeTravelRelatedBead
		if len(history.Commits) > 0 {
			if relRes := scopedReport.FindRelatedWorkAt(beadID, relOpts, relNow); relRes != nil {
				byID := make(map[string]TimeTravelRelatedBead)
				addRel := func(items []correlation.RelatedWorkBead) {
					for _, rb := range items {
						if rb.BeadID == "" || rb.BeadID == beadID {
							continue
						}
						if len(exportedIDSet) > 0 && !exportedIDSet[rb.BeadID] {
							continue
						}
						files := rb.SharedFiles
						if len(files) > 3 {
							files = files[:3]
						}
						cand := TimeTravelRelatedBead{
							BeadID:        rb.BeadID,
							Title:         rb.Title,
							Status:        rb.Status,
							RelationType:  string(rb.RelationType),
							Relevance:     rb.Relevance,
							SharedFiles:   files,
							SharedCommits: len(rb.SharedCommits),
						}
						if existing, ok := byID[rb.BeadID]; !ok || cand.Relevance > existing.Relevance {
							if ok && len(cand.SharedFiles) == 0 && len(existing.SharedFiles) > 0 {
								cand.SharedFiles = existing.SharedFiles
							}
							if ok && cand.SharedCommits == 0 && existing.SharedCommits > 0 {
								cand.SharedCommits = existing.SharedCommits
							}
							byID[rb.BeadID] = cand
						}
					}
				}
				addRel(relRes.CommitOverlap)
				addRel(relRes.FileOverlap)
				for _, item := range byID {
					related = append(related, item)
				}
				sort.Slice(related, func(i, j int) bool {
					if related[i].Relevance != related[j].Relevance {
						return related[i].Relevance > related[j].Relevance
					}
					return related[i].BeadID < related[j].BeadID
				})
				if len(related) > 5 {
					related = related[:5]
				}
				for _, item := range related {
					cat := beadCatalog[item.BeadID]
					if cat.Title == "" && item.Title != "" {
						cat.Title = item.Title
					}
					if cat.Status == "" && item.Status != "" {
						cat.Status = item.Status
					}
					beadCatalog[item.BeadID] = cat
				}
				rawRelatedByBead[beadID] = related
			}
		}
	}

	// Pass 2: Compact per-bead records against finalized canonical catalogs while
	// preserving any non-empty per-entry overrides.
	for _, beadID := range scopedBeadIDs {
		rawCommits := rawCommitsByBead[beadID]
		var compactCommits []TimeTravelBeadCommit
		if len(rawCommits) > 0 {
			compactCommits = make([]TimeTravelBeadCommit, 0, len(rawCommits))
			for _, item := range rawCommits {
				entry := TimeTravelBeadCommit{
					SHA:        item.SHA,
					Method:     item.Method,
					Confidence: item.Confidence,
				}
				cat := commitCatalog[item.SHA]
				if item.ShortSHA != "" && item.ShortSHA != cat.ShortSHA {
					entry.ShortSHA = item.ShortSHA
				}
				if item.Message != "" && item.Message != cat.Message {
					entry.Message = item.Message
				}
				if item.Author != "" && item.Author != cat.Author {
					entry.Author = item.Author
				}
				if item.Timestamp != "" && item.Timestamp != cat.Timestamp {
					entry.Timestamp = item.Timestamp
				}
				compactCommits = append(compactCommits, entry)
			}
		}

		rawRelated := rawRelatedByBead[beadID]
		var compactRelated []TimeTravelRelatedBead
		if len(rawRelated) > 0 {
			compactRelated = make([]TimeTravelRelatedBead, 0, len(rawRelated))
			for _, item := range rawRelated {
				entry := TimeTravelRelatedBead{
					BeadID:        item.BeadID,
					RelationType:  item.RelationType,
					Relevance:     item.Relevance,
					SharedFiles:   item.SharedFiles,
					SharedCommits: item.SharedCommits,
				}
				cat := beadCatalog[item.BeadID]
				if item.Title != "" && item.Title != cat.Title {
					entry.Title = item.Title
				}
				if item.Status != "" && item.Status != cat.Status {
					entry.Status = item.Status
				}
				compactRelated = append(compactRelated, entry)
			}
		}

		var cycleTime *TimeTravelCycleTime
		if history, ok := scopedHistories[beadID]; ok {
			var ct TimeTravelCycleTime
			hasCT := false
			if history.CycleTime != nil {
				if history.CycleTime.CreateToClaim != nil && *history.CycleTime.CreateToClaim >= 0 {
					h := math.Round(history.CycleTime.CreateToClaim.Hours()*100) / 100
					ct.CreateToClaimHours = &h
					hasCT = true
				}
				if history.CycleTime.ClaimToClose != nil && *history.CycleTime.ClaimToClose >= 0 {
					h := math.Round(history.CycleTime.ClaimToClose.Hours()*100) / 100
					ct.ClaimToCloseHours = &h
					hasCT = true
				}
				if history.CycleTime.CreateToClose != nil && *history.CycleTime.CreateToClose >= 0 {
					h := math.Round(history.CycleTime.CreateToClose.Hours()*100) / 100
					ct.TotalHours = &h
					hasCT = true
				}
			}
			// W41-6 / A38-P2-12 / A39-P1-4: Compute explicit blocked-status wait duration & transition count in O(events)
			// preserving git parent->child commit order (resilient to commit clock skew, zero timestamps, and empty After.Status).
			if bh, bt := computeBlockedCycleTime(history.Events, history.Status, relNow); bt > 0 || bh != nil {
				ct.BlockedHours = bh
				ct.BlockedTransitions = bt
				hasCT = true
			}
			if hasCT {
				cycleTime = &ct
			}
		}
		var milestones *TimeTravelMilestones
		if history, ok := scopedHistories[beadID]; ok {
			var ms TimeTravelMilestones
			fmtDate := func(ev *correlation.BeadEvent) string {
				if ev == nil || ev.Timestamp.IsZero() {
					return ""
				}
				return ev.Timestamp.UTC().Format("2006-01-02")
			}
			ms.Created = fmtDate(history.Milestones.Created)
			ms.Claimed = fmtDate(history.Milestones.Claimed)
			ms.Closed = fmtDate(history.Milestones.Closed)
			ms.Reopened = fmtDate(history.Milestones.Reopened)
			if ms.Created == "" && ms.Claimed == "" && ms.Closed == "" && ms.Reopened == "" && len(history.Events) > 0 {
				for _, ev := range history.Events {
					if ev.Timestamp.IsZero() {
						continue
					}
					day := ev.Timestamp.UTC().Format("2006-01-02")
					switch ev.EventType {
					case correlation.EventCreated:
						if ms.Created == "" {
							ms.Created = day
						}
					case correlation.EventClaimed:
						if ms.Claimed == "" {
							ms.Claimed = day
						}
					case correlation.EventClosed:
						ms.Closed = day
					case correlation.EventReopened:
						ms.Reopened = day
					}
				}
			}
			if ms.Created != "" || ms.Claimed != "" || ms.Closed != "" || ms.Reopened != "" {
				milestones = &ms
			}
		}

		hasPostCreateMilestone := milestones != nil && (milestones.Claimed != "" || milestones.Closed != "" || milestones.Reopened != "")
		if len(compactCommits) > 0 || len(compactRelated) > 0 || cycleTime != nil || hasPostCreateMilestone {
			beadHistories[beadID] = &TimeTravelBeadHistory{
				Commits:    compactCommits,
				Related:    compactRelated,
				CycleTime:  cycleTime,
				Milestones: milestones,
			}
		}
	}

	if len(commitCatalog) == 0 {
		commitCatalog = nil
	}
	if len(beadCatalog) == 0 {
		beadCatalog = nil
	}

	return &TimeTravelHistory{
		GeneratedAt:   robotNow().Format(time.RFC3339),
		Commits:       commits,
		InitialBeads:  initialBeads,
		Sprints:       sprints,
		CommitCatalog: commitCatalog,
		BeadCatalog:   beadCatalog,
		Histories:     beadHistories,
		FileHotspots:  fileHotspots,
		Clusters:      exportClusters,
		Orphans:       exportOrphans,
		OrphanRatio:   orphanRatio,
	}, nil
}

var robotOutputFormat = "json"
var robotToonEncodeOptions = toon.DefaultEncodeOptions()
var robotShowToonStats bool

const robotContractVersion = "1.0.0"

// RobotEnvelope is the standard envelope for all robot command outputs.
// All robot outputs MUST include these fields for consistency.
type RobotEnvelope struct {
	GeneratedAt     string                `json:"generated_at"`            // RFC3339 timestamp
	DataHash        string                `json:"data_hash"`               // Fingerprint of source data
	OutputFormat    string                `json:"output_format,omitempty"` // "json" or "toon"
	Version         string                `json:"version,omitempty"`       // bv version (e.g., "1.0.0")
	SourcePath      string                `json:"source_path,omitempty"`   // File (or "<file>@<rev>") the issue set was loaded from
	SourceKind      string                `json:"source_kind,omitempty"`   // jsonl | sqlite | git | workspace | bd
	AsOf            string                `json:"as_of,omitempty"`         // --as-of ref, when time-travelling
	AsOfCommit      string                `json:"as_of_commit,omitempty"`  // Resolved SHA for --as-of
	Scope           *RobotScope           `json:"scope,omitempty"`         // Active --label/--recipe/--repo scoping and what this command could not honour
	LoadStats       *RobotLoadStats       `json:"load_stats,omitempty"`    // Present when records were dropped during load (#190)
	SourceAuthority *RobotSourceAuthority `json:"source_authority,omitempty"`
	AuthorityHash   string                `json:"authority_hash,omitempty"`
	ScopeHash       string                `json:"scope_hash,omitempty"`
}

// RobotSourceReport describes one configured source before view projection.
// Valid includes tombstones; Errors counts dropped issue rows, while ReadErrors
// counts unreadable related data such as dependency edges.
type RobotSourceReport struct {
	Name         string   `json:"name,omitempty"`
	RepoPath     string   `json:"repo_path,omitempty"`
	SourcePath   string   `json:"source_path,omitempty"`
	SourceKind   string   `json:"source_kind"`
	Status       string   `json:"status"`
	DataHash     string   `json:"data_hash,omitempty"`
	Valid        int      `json:"valid"`
	Errors       int      `json:"errors"`
	Skipped      int      `json:"skipped"`
	ReadErrors   int      `json:"read_errors"`
	Visible      int      `json:"visible"`
	Tombstones   int      `json:"tombstones"`
	Stale        bool     `json:"stale"`
	WarningCount int      `json:"warning_count"`
	Warnings     []string `json:"warnings,omitempty"`
	Error        string   `json:"error,omitempty"`
	WatchPaths   []string `json:"-"`
	RepoRoot     string   `json:"-"`
	RepoPrefix   string   `json:"-"`
	SourceRepo   string   `json:"-"`
	AsOfCommit   string   `json:"-"`
}

// RobotSourceAuthority keeps exploratory output useful while distinguishing
// proven readiness from calculations over incomplete or stale source data.
type RobotSourceAuthority struct {
	State        string              `json:"state"`
	ClaimSafe    bool                `json:"claim_safe"`
	Readiness    string              `json:"readiness"`
	Loaded       int                 `json:"loaded"`
	Failed       int                 `json:"failed"`
	Disabled     int                 `json:"disabled"`
	Valid        int                 `json:"valid"`
	Errors       int                 `json:"errors"`
	Skipped      int                 `json:"skipped"`
	ReadErrors   int                 `json:"read_errors"`
	Visible      int                 `json:"visible"`
	Tombstones   int                 `json:"tombstones"`
	WarningCount int                 `json:"warning_count"`
	Sources      []RobotSourceReport `json:"sources"`
	Error        string              `json:"error,omitempty"`
}

func boundedSourceMessage(message string) string {
	const maxRunes = 1024
	runes := []rune(message)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return message
}

func newRobotSourceAuthority(sources []RobotSourceReport) *RobotSourceAuthority {
	authority := &RobotSourceAuthority{State: "complete", ClaimSafe: true, Readiness: "proven", Sources: append([]RobotSourceReport(nil), sources...)}
	for i := range authority.Sources {
		source := &authority.Sources[i]
		if source.SourceKind == "" {
			source.SourceKind = "unknown"
		}
		warnings := source.Warnings
		if len(warnings) > 10 {
			warnings = warnings[:10]
		}
		source.Warnings = make([]string, len(warnings))
		for j, warning := range warnings {
			source.Warnings[j] = boundedSourceMessage(warning)
		}
		source.Error = boundedSourceMessage(source.Error)
		switch source.Status {
		case "disabled":
			authority.Disabled++
			continue
		case "loaded":
			authority.Loaded++
		default:
			authority.Failed++
			authority.ClaimSafe = false
		}
		authority.Valid += source.Valid
		authority.Errors += source.Errors
		authority.Skipped += source.Skipped
		authority.ReadErrors += source.ReadErrors
		authority.Visible += source.Visible
		authority.Tombstones += source.Tombstones
		authority.WarningCount += source.WarningCount
		if source.Errors > 0 || source.ReadErrors > 0 || source.Stale {
			authority.ClaimSafe = false
		}
	}
	sort.SliceStable(authority.Sources, func(i, j int) bool {
		a, b := authority.Sources[i], authority.Sources[j]
		if a.RepoPath != b.RepoPath {
			return a.RepoPath < b.RepoPath
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.SourcePath < b.SourcePath
	})
	if authority.Loaded == 0 {
		authority.State, authority.ClaimSafe = "unknown", false
	} else if !authority.ClaimSafe {
		authority.State = "partial"
	}
	if !authority.ClaimSafe {
		authority.Readiness = "provisional"
	}
	return authority
}

func issuesWithTombstones(issues []model.Issue, tombstoneIDs []string) []model.Issue {
	all := append([]model.Issue(nil), issues...)
	seen := make(map[string]bool, len(all))
	for _, issue := range all {
		seen[issue.ID] = true
	}
	for _, id := range tombstoneIDs {
		if !seen[id] {
			all = append(all, model.Issue{ID: id, Status: model.StatusTombstone})
		}
	}
	return all
}

func sourceIssuesHash(issues []model.Issue, tombstoneIDs []string) string {
	return analysis.ComputeDataHash(issuesWithTombstones(issues, tombstoneIDs))
}

func robotSourceFromLoad(loaded datasource.LoadResult, loadErr error) RobotSourceReport {
	report := loaded.Report
	source := RobotSourceReport{SourcePath: loaded.Source.Path, SourceKind: string(loaded.Source.Type), Status: "loaded",
		DataHash: sourceIssuesHash(loaded.Issues, report.TombstoneIDs), Valid: report.Valid, Errors: report.Errors,
		Skipped: report.Skipped, ReadErrors: report.ReadErrors, Visible: len(loaded.Issues), Tombstones: len(report.TombstoneIDs),
		Stale: report.Stale, WarningCount: report.WarningCount + len(report.AuthorityWarnings),
		Warnings: append(append([]string(nil), report.AuthorityWarnings...), report.Warnings...)}
	if source.SourcePath == "" {
		source.SourcePath = report.Path
	}
	if loadErr != nil {
		source.Status, source.Error = "failed", loadErr.Error()
	}
	return source
}

func robotWorkspaceAuthority(results []workspace.LoadResult) *RobotSourceAuthority {
	sources := make([]RobotSourceReport, 0, len(results))
	for _, result := range results {
		sourceKind := result.SourceKind
		if sourceKind == "" {
			sourceKind = "jsonl"
		}
		sourceRepo := strings.ToLower(strings.TrimRight(strings.TrimSpace(result.Prefix), "-:_"))
		source := RobotSourceReport{Name: result.RepoName, RepoPath: result.RepoPath, RepoRoot: result.RepoRoot,
			RepoPrefix: result.Prefix, SourceRepo: sourceRepo,
			SourcePath: result.SourcePath, SourceKind: sourceKind, Status: "loaded",
			WatchPaths: append([]string(nil), result.WatchPaths...),
			DataHash:   sourceIssuesHash(result.Issues, result.TombstoneIDs), Valid: result.ParseStats.Valid, Errors: result.ParseStats.Errors,
			Skipped: result.ParseStats.Skipped, ReadErrors: result.ReadErrors, Visible: len(result.Issues), Tombstones: len(result.TombstoneIDs),
			Stale: len(result.AuthorityWarnings) > 0, WarningCount: result.WarningCount,
			Warnings: append(append([]string(nil), result.AuthorityWarnings...), result.ParseWarnings...)}
		if result.Disabled {
			source.Status = "disabled"
		}
		if result.Error != nil {
			source.Status, source.Error = "failed", result.Error.Error()
		}
		sources = append(sources, source)
	}
	return newRobotSourceAuthority(sources)
}

func robotAuthorityHash(authority *RobotSourceAuthority) string {
	if authority == nil {
		return ""
	}
	raw, err := json.Marshal(authority)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func robotScopeHash(label, recipeName, repo, graphRoot, dataHash string, ids []string) string {
	raw, err := json.Marshal(struct {
		Label, Recipe, Repo, GraphRoot, DataHash string
		IDs                                      []string
	}{label, recipeName, repo, graphRoot, dataHash, ids})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func writeRobotLoadFailure(ctx RobotContext, loadErr error) {
	output := struct {
		RobotEnvelope
		Actionable bool   `json:"actionable"`
		Error      string `json:"error"`
	}{RobotEnvelope: ctx.Envelope(), Error: loadErr.Error()}
	if err := ctx.EncoderOrDefault().Encode(output); err != nil {
		fmt.Fprintf(os.Stderr, "Error encoding source failure: %v\n", err)
	}
}

// RobotScope reports the scoping flags in effect for a robot payload so a
// consumer can tell a scoped answer from a whole-project one, and lists the
// flags the command could not honour (for example sprint definitions are read
// from disk, so --as-of does not apply to them) instead of silently ignoring
// them.
type RobotScope struct {
	Label       string   `json:"label,omitempty"`
	Recipe      string   `json:"recipe,omitempty"`
	Repo        string   `json:"repo,omitempty"`
	GraphRoot   string   `json:"graph_root,omitempty"`
	Unsupported []string `json:"unsupported,omitempty"`
}

// RobotLoadStats surfaces per-line parse accounting for the JSONL source that
// backed this output. It is emitted only when errors > 0 — i.e. when one or
// more issue records were dropped during load (malformed JSON or failed
// validation such as updated_at < created_at) — so agents can distinguish
// "issue absent from data" from "issue silently dropped by the loader" (#190).
// Robot stderr stays clean; the accounting lives here in the JSON contract.
type RobotLoadStats struct {
	SourcePath string   `json:"source_path,omitempty"` // JSONL file the stats describe
	Valid      int      `json:"valid"`                 // Issue lines that parsed and validated
	Errors     int      `json:"errors"`                // Issue lines dropped (malformed JSON or failed validation)
	Skipped    int      `json:"skipped"`               // Recognized non-issue `_type` records
	Warnings   []string `json:"warnings,omitempty"`    // Per-line skip reasons (capped)
}

// RobotMeta contains optional timing and computation metadata.
// Commands that perform async/phased analysis should include this.
type RobotMeta struct {
	Phase2Ready bool              `json:"phase2_ready,omitempty"` // True if all async metrics computed
	Timings     map[string]string `json:"timings,omitempty"`      // Per-metric timing info
	CacheHit    bool              `json:"cache_hit,omitempty"`    // True if results from cache
	IssueCount  int               `json:"issue_count,omitempty"`  // Number of issues analyzed
}

// NewRobotEnvelope creates a standard envelope for robot output.
// When the backing JSONL load dropped records (malformed JSON or failed
// validation), the envelope carries a load_stats block so the drop is visible
// in every robot surface instead of the records simply not existing (#190).
func NewRobotEnvelope(dataHash string) RobotEnvelope {
	env := RobotEnvelope{
		GeneratedAt:  robotNow().Format(time.RFC3339),
		DataHash:     dataHash,
		OutputFormat: robotOutputFormat,
		Version:      version.Version,
	}
	return env
}

// robotLoadStats preserves the compact load_stats field for consumers that
// inspect dropped issue records. Its counts come from this snapshot's source
// authority, including workspace sources, rather than a global last load.
func robotLoadStats(authority *RobotSourceAuthority) *RobotLoadStats {
	if authority == nil || authority.Errors == 0 {
		return nil
	}
	stats := &RobotLoadStats{Valid: authority.Valid, Errors: authority.Errors, Skipped: authority.Skipped}
	if len(authority.Sources) == 1 {
		stats.SourcePath = authority.Sources[0].SourcePath
	}
	for _, source := range authority.Sources {
		for _, warning := range source.Warnings {
			if len(stats.Warnings) < 10 {
				stats.Warnings = append(stats.Warnings, warning)
			}
		}
	}
	return stats
}

type robotEncoder interface {
	Encode(v any) error
}

type toonRobotEncoder struct {
	w io.Writer
}

func (e *toonRobotEncoder) Encode(v any) error {
	if !toon.Available() {
		fmt.Fprintln(os.Stderr, "warning: tru not available; falling back to JSON")
		return newJSONRobotEncoder(e.w).Encode(v)
	}

	out, err := toon.EncodeWithOptions(v, robotToonEncodeOptions)
	if err != nil {
		return err
	}

	// json.Encoder.Encode always terminates with a newline; match that behavior for TOON.
	out = strings.TrimRight(out, "\n")

	if robotShowToonStats {
		if jsonBytes, jerr := json.Marshal(v); jerr == nil {
			jsonTokens := estimateTokens(string(jsonBytes))
			toonTokens := estimateTokens(out)
			// Signed: negative means TOON is the larger encoding for this
			// payload (common for nested outputs such as --robot-triage).
			savings := 0
			if jsonTokens > 0 {
				savings = int((1.0 - (float64(toonTokens) / float64(jsonTokens))) * 100.0)
			}
			switch {
			case savings > 0:
				fmt.Fprintf(os.Stderr, "[stats] JSON≈%d tok, TOON≈%d tok (TOON %d%% smaller)\n", jsonTokens, toonTokens, savings)
			case savings < 0:
				fmt.Fprintf(os.Stderr, "[stats] JSON≈%d tok, TOON≈%d tok (TOON %d%% larger; JSON is the smaller encoding for this payload)\n", jsonTokens, toonTokens, -savings)
			default:
				fmt.Fprintf(os.Stderr, "[stats] JSON≈%d tok, TOON≈%d tok (same size)\n", jsonTokens, toonTokens)
			}
		}
	}

	_, err = io.WriteString(e.w, out+"\n")
	return err
}

// newJSONRobotEncoder creates a JSON encoder for robot mode output.
// By default, output is compact (no indentation) for performance.
// Set BV_PRETTY_JSON=1 to enable pretty-printing for human readability.
func newJSONRobotEncoder(w io.Writer) *json.Encoder {
	encoder := json.NewEncoder(w)
	if env.PrettyJSON.Bool() {
		encoder.SetIndent("", "  ")
	}
	return encoder
}

// newRobotEncoder creates an encoder for robot mode output.
//
// Default output is JSON. Use `--format toon` (or BV_OUTPUT_FORMAT/TOON_DEFAULT_FORMAT)
// to emit TOON. TOON is not uniformly smaller: tests/artifacts/perf/toon_vs_json.md
// measures it ~7% smaller than JSON for the wide --robot-graph payload and 9-15%
// larger for nested ones, so callers should check --stats for their own payload.
func newRobotEncoder(w io.Writer) robotEncoder {
	if robotOutputFormat == "toon" {
		return &toonRobotEncoder{w: w}
	}
	return newJSONRobotEncoder(w)
}

func resolveRobotOutputFormat(cli string) string {
	format := strings.TrimSpace(cli)
	if format == "" {
		format = strings.TrimSpace(env.OutputFormat.Get())
	}
	if format == "" {
		format = strings.TrimSpace(env.ToonDefaultFormat.Get())
	}
	if format == "" {
		format = "json"
	}
	return strings.ToLower(format)
}

func resolveToonEncodeOptionsFromEnv() toon.EncodeOptions {
	opts := toon.DefaultEncodeOptions()

	if v := strings.TrimSpace(env.ToonKeyFolding.Get()); v != "" {
		opts.KeyFolding = v
	}
	if v := strings.TrimSpace(env.ToonIndent.Get()); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			// Be conservative; tru supports 0..=16 but clamp to avoid surprising output.
			if n < 0 {
				n = 0
			}
			if n > 16 {
				n = 16
			}
			opts.Indent = n
		}
	}

	return opts
}

func estimateTokens(s string) int {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0
	}
	// Coarse heuristic; good enough for comparing JSON vs TOON output size.
	return (len(trimmed) + 3) / 4
}

type robotCommandDoc struct {
	Flag          string   `json:"flag"`
	Description   string   `json:"description"`
	KeyFields     []string `json:"key_fields,omitempty"`
	Params        []string `json:"params,omitempty"`
	NeedsIssues   bool     `json:"needs_issues"`
	NeedsGit      bool     `json:"needs_git"`
	NeedsSprint   bool     `json:"needs_sprint"`
	NeedsBaseline bool     `json:"needs_baseline"`
	MutatesState  bool     `json:"mutates_state"`
}

func robotDocsTopics() []string {
	return []string{"guide", "commands", "examples", "env", "exit-codes", "all"}
}

func robotEnvVars() map[string]string {
	registered := env.All()
	vars := make(map[string]string, len(registered))
	for _, v := range registered {
		desc := strings.ReplaceAll(v.Description, "`", "")
		if v.Default != "" {
			cleanDefault := strings.ReplaceAll(v.Default, "`", "")
			desc = fmt.Sprintf("%s (default: %s)", strings.TrimSuffix(desc, "."), cleanDefault)
		}
		vars[v.Name] = desc
	}
	return vars
}

func robotExitCodes() map[string]string {
	return map[string]string{
		"0": "Success",
		"1": "Error (general failure, drift critical)",
		"2": "Invalid arguments or drift warning",
	}
}

func robotCommandDocs() map[string]robotCommandDoc {
	return map[string]robotCommandDoc{
		"robot-help": {
			Flag:        "--robot-help",
			Description: "Agent-focused command help. Use robot-docs guide for structured JSON documentation.",
			NeedsIssues: false,
		},
		"robot-triage": {
			Flag: "--robot-triage", Description: "Unified triage: top picks, recommendations, quick wins, blockers, project health, velocity.",
			KeyFields:   []string{"triage.quick_ref.top_picks", "triage.recommendations", "triage.quick_wins", "triage.blockers_to_clear", "triage.project_health"},
			Params:      []string{"--graph-root <id>", "--robot-include-inactive", "--robot-max-results <n>", "--brief", "--robot-not-ready-labels <csv>", "--robot-history-timeout-ms <ms>"},
			NeedsIssues: true,
		},
		"robot-next": {
			Flag: "--robot-next", Description: "Single top recommendation with claim/show commands.",
			KeyFields:   []string{"id", "title", "score", "reasons", "unblocks", "claim_command", "show_command"},
			Params:      []string{"--graph-root <id>", "--robot-not-ready-labels <csv>", "--robot-history-timeout-ms <ms>"},
			NeedsIssues: true,
		},
		"robot-plan": {
			Flag: "--robot-plan", Description: "Dependency-respecting execution plan with parallel tracks.",
			KeyFields:   []string{"plan.tracks", "plan.total_actionable", "plan.total_blocked", "plan.summary"},
			Params:      []string{"--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
		},
		"robot-insights": {
			Flag: "--robot-insights", Description: "Deep graph analysis: PageRank, betweenness, HITS, eigenvector, k-core, cycle detection, operational risk, and cross-repo handoffs.",
			KeyFields:   []string{"full_stats", "Bottlenecks", "Keystones", "Influencers", "Hubs", "Authorities", "Cores", "Articulation", "Slack", "Cycles", "Velocity", "top_what_ifs", "high_risk", "cross_repo_flow"},
			Params:      []string{"--robot-include-inactive", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
		},
		"robot-priority": {
			Flag: "--robot-priority", Description: "Priority misalignment detection: items whose graph importance differs from assigned priority, with learned feedback weights and verified mutation commands.",
			KeyFields:   []string{"recommendations", "summary", "filters", "field_descriptions"},
			Params:      []string{"--robot-min-confidence 0.0-1.0", "--robot-max-results <n>", "--robot-by-label <label>", "--robot-by-assignee <user>", "--robot-include-inactive"},
			NeedsIssues: true,
		},
		"robot-triage-by-track": {
			Flag: "--robot-triage-by-track", Description: "Triage grouped by independent parallel execution tracks.",
			KeyFields:   []string{"triage.recommendations_by_track[].track_id", "triage.recommendations_by_track[].top_pick", "triage.recommendations_by_track[].claim_command"},
			Params:      []string{"--graph-root <id>", "--robot-max-results <n>", "--brief", "--robot-include-inactive", "--robot-not-ready-labels <csv>", "--robot-history-timeout-ms <ms>"},
			NeedsIssues: true,
		},
		"robot-triage-by-label": {
			Flag: "--robot-triage-by-label", Description: "Triage grouped by label for area-focused agents.",
			KeyFields:   []string{"triage.recommendations_by_label[].label", "triage.recommendations_by_label[].top_pick", "triage.recommendations_by_label[].claim_command"},
			Params:      []string{"--graph-root <id>", "--robot-max-results <n>", "--brief", "--robot-include-inactive", "--robot-not-ready-labels <csv>", "--robot-history-timeout-ms <ms>"},
			NeedsIssues: true,
		},
		"robot-alerts": {
			Flag: "--robot-alerts", Description: "Stale issues, blocking cascades, priority mismatches.",
			KeyFields:   []string{"alerts", "summary", "usage_hints"},
			Params:      []string{"--severity info|warning|critical", "--alert-type <type>", "--alert-label <label>", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
		},
		"robot-suggest": {
			Flag: "--robot-suggest", Description: "Smart suggestions: potential duplicates, missing dependencies, label assignments, cycle warnings.",
			KeyFields:   []string{"filters", "suggestions.suggestions", "suggestions.stats", "usage_hints"},
			Params:      []string{"--suggest-type duplicate|dependency|label|cycle", "--suggest-confidence 0.0-1.0", "--suggest-bead <id>"},
			NeedsIssues: true,
		},
		"robot-capabilities": {
			Flag:        "--robot-capabilities",
			Description: "Machine-readable capability manifest: version, contract, commands, env vars, exit codes, and output formats.",
			KeyFields:   []string{"tool", "version", "contract_version", "commands", "environment_variables", "exit_codes"},
			NeedsIssues: false,
		},
		"robot-recipes": {
			Flag:        "--robot-recipes",
			Description: "Recipe names, descriptions, and usage hints for pre-filtering work.",
			KeyFields:   []string{"recipes"},
			NeedsIssues: false,
		},
		"robot-schema": {
			Flag: "--robot-schema", Description: "JSON Schema definitions for all robot command outputs.",
			KeyFields:   []string{"schema_version", "envelope", "commands"},
			Params:      []string{"--schema-command <cmd>"},
			NeedsIssues: false,
		},
		"robot-docs": {
			Flag: "--robot-docs <topic>", Description: "Machine-readable JSON documentation. Topics: guide, commands, examples, env, exit-codes, all.",
			NeedsIssues: false,
		},
		"robot-history": {
			Flag: "--robot-history", Description: "Bead-to-commit correlations from git history.",
			KeyFields:   []string{"git_range", "stats", "histories", "commit_index"},
			Params:      []string{"--bead-history <id>", "--history-since <date>", "--history-limit <n>", "--min-confidence 0.0-1.0"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"bead-history": {
			Flag: "--bead-history <id>", Description: "Bead-to-commit correlation history scoped to a single bead.",
			KeyFields:   []string{"git_range", "stats", "histories", "commit_index"},
			Params:      []string{"--history-since <date>", "--history-limit <n>", "--min-confidence 0.0-1.0"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-diff": {
			Flag: "--robot-diff", Description: "Changes since a historical point (commit, branch, tag, or date).",
			Params:      []string{"--diff-since <ref>", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-correlation-stats": {
			Flag:        "--robot-correlation-stats",
			Description: "Summary counts for saved correlation feedback.",
			KeyFields:   []string{"total_feedback", "confirmed", "rejected", "ignored", "accuracy_rate"},
			NeedsIssues: false,
		},
		"robot-explain-correlation": {
			Flag:        "--robot-explain-correlation <sha:bead>",
			Description: "Explain why a commit is linked to a bead.",
			KeyFields:   []string{"commit_sha", "bead_id", "confidence", "level", "method", "summary", "signals", "recommendation"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-confirm-correlation": {
			Flag:         "--robot-confirm-correlation <sha:bead>",
			Description:  "Record positive feedback for a commit-to-bead correlation.",
			Params:       []string{"--correlation-by agent", "--correlation-reason verified"},
			NeedsIssues:  true,
			NeedsGit:     true,
			MutatesState: true,
		},
		"robot-reject-correlation": {
			Flag:         "--robot-reject-correlation <sha:bead>",
			Description:  "Record negative feedback for a commit-to-bead correlation.",
			Params:       []string{"--correlation-by agent", "--correlation-reason unrelated"},
			NeedsIssues:  true,
			NeedsGit:     true,
			MutatesState: true,
		},
		"robot-ignore-correlation": {
			Flag:         "--robot-ignore-correlation <sha:bead>",
			Description:  "Mark a commit-to-bead correlation as ignored without accuracy penalty.",
			Params:       []string{"--correlation-by agent", "--correlation-reason neutral"},
			NeedsIssues:  true,
			NeedsGit:     true,
			MutatesState: true,
		},
		"robot-search": {
			Flag: "--robot-search", Description: "Hashed keyword or graph-weighted hybrid search over issue text.",
			Params:      []string{"--search <query>", "--search-limit <n>", "--search-min-score SCORE", "--search-mode text|hybrid", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
		},
		"robot-label-health": {
			Flag:        "--robot-label-health",
			Description: "Per-label health metrics: open/closed counts, velocity, staleness.",
			NeedsIssues: true,
		},
		"robot-label-flow": {
			Flag:        "--robot-label-flow",
			Description: "Cross-label dependency flow and transitive blockage cascade analysis.",
			KeyFields:   []string{"flow", "blockage_cascade", "analysis_config", "usage_hints"},
			Params:      []string{"--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
		},
		"robot-label-attention": {
			Flag:        "--robot-label-attention",
			Description: "Attention-ranked labels requiring focus.",
			Params:      []string{"--attention-limit <n>"},
			NeedsIssues: true,
		},
		"robot-graph": {
			Flag: "--robot-graph", Description: "Dependency graph export in JSON, DOT, or Mermaid format.",
			Params:      []string{"--graph-format json|dot|mermaid", "--graph-root <id>", "--graph-depth <n>", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
		},
		"robot-metrics": {
			Flag:        "--robot-metrics",
			Description: "Performance metrics: timing, cache hit rates, memory usage.",
			NeedsIssues: true,
		},
		"robot-orphans": {
			Flag: "--robot-orphans", Description: "Orphan commit candidates that should be linked to beads.",
			KeyFields:   []string{"git_range", "stats.candidate_count", "candidates", "candidates[].probable_beads", "by_bead"},
			Params:      []string{"--orphans-min-score 0-100", "--label <label>"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-file-beads": {
			Flag: "--robot-file-beads <path>", Description: "Beads that touched a specific file path, directory prefix, or glob pattern.",
			KeyFields:   []string{"file_path", "total_beads", "open_beads", "closed_beads"},
			Params:      []string{"--file-beads-limit <n>", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-commit": {
			Flag: "--robot-commit <ref>", Description: "Beads correlated with a specific git commit SHA or revision.",
			KeyFields:   []string{"commit_sha", "short_sha", "message", "author", "timestamp", "related_beads", "is_orphan"},
			Params:      []string{"--history-since <date>", "--history-limit <n>", "--min-confidence 0.0-1.0", "--robot-max-results <n>", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-file-hotspots": {
			Flag: "--robot-file-hotspots", Description: "Files touched by the most beads.",
			KeyFields:   []string{"hotspots", "stats.total_files", "stats.total_bead_links", "stats.files_with_multiple_beads"},
			Params:      []string{"--hotspots-limit <n>"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-file-relations": {
			Flag: "--robot-file-relations <path>", Description: "Files that frequently co-change with a given file.",
			KeyFields:   []string{"file_path", "total_commits", "threshold", "related_files"},
			Params:      []string{"--relations-threshold 0.0-1.0", "--relations-limit <n>"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-related": {
			Flag: "--robot-related <id>", Description: "Beads related to a specific bead ID.",
			KeyFields:   []string{"target_bead_id", "total_related", "file_overlap", "commit_overlap", "dependency_cluster", "concurrent"},
			Params:      []string{"--related-min-relevance 0-100 or 0.0-1.0", "--related-max-results <n>", "--related-include-closed", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-blocker-chain": {
			Flag:        "--robot-blocker-chain <id>",
			Description: "Full blocker chain analysis for an issue.",
			KeyFields:   []string{"result.target_id", "result.is_blocked", "result.root_blockers", "result.chain", "result.has_cycle"},
			Params:      []string{"--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
		},
		"robot-whatif": {
			Flag:        "--robot-whatif <id>",
			Description: "Simulate completing one or more comma-separated issues and report direct/transitive downstream unblocks (single result or batch_result with synergy).",
			KeyFields:   []string{"result.issue_id", "result.delta.direct_unblocks", "result.delta.transitive_unblocks", "result.delta.blocked_reduction", "result.delta.parallelization_gain", "result.delta.unblocked_issue_ids"},
			Params:      []string{"--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
		},
		"robot-check-dep": {
			Flag:        "--robot-check-dep [remove:]FROM_ID:TO_ID[,...]",
			Description: "Pre-flight validator for proposed blocking dependency edge additions or removals (remove:FROM_ID:TO_ID): checks cycles, readiness impact, cross-repo links, and on removals reports operation, can_remove, exists, cycles_before, cycles_after, cycles_broken, would_break_all_cycles, and newly_unblocked.",
			KeyFields:   []string{"all_safe", "checked_count", "cycle_count", "results", "results[].operation", "results[].from_id", "results[].to_id", "results[].can_add", "results[].can_remove", "results[].exists", "results[].would_cycle", "results[].would_block_actionable", "results[].cycles_before", "results[].cycles_after", "results[].cycles_broken", "results[].would_break_all_cycles", "results[].newly_unblocked"},
			NeedsIssues: true,
		},
		"robot-cass": {
			Flag:        "--robot-cass <id>",
			Description: "Correlated coding-agent sessions (cass) for a specific bead ID.",
			KeyFields:   []string{"bead_id", "cass_status", "available", "strategy", "keywords", "total_found", "sessions"},
			Params:      []string{"--robot-max-results <n>"},
			NeedsIssues: true,
		},
		"robot-impact-network": {
			Flag: "--robot-impact-network [<id>|all]", Description: "Impact network graph (full or subnetwork for a bead).",
			KeyFields:   []string{"network.nodes", "network.edges", "stats.total_nodes", "top_clusters", "top_connected"},
			Params:      []string{"--network-depth 1-3", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-causality": {
			Flag:        "--robot-causality <id>",
			Description: "Causal chain analysis for a bead.",
			KeyFields:   []string{"chain.bead_id", "chain.events", "insights.summary", "insights.critical_path", "insights.recommendations"},
			Params:      []string{"--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
		"robot-sprint-list": {
			Flag:        "--robot-sprint-list",
			NeedsSprint: true,
			Description: "List all sprints as JSON with computed status, completion progress, on-track flag, and at-risk count.",
			KeyFields:   []string{"sprint_count", "sprints"},
			NeedsIssues: true,
		},
		"robot-sprint-show": {
			Flag:        "--robot-sprint-show <id>",
			Description: "Show enriched details, burndown summary, at-risk items, Graham capacity, mid-sprint scope changes, and bead breakdown for a specific sprint.",
			KeyFields:   []string{"sprint", "status", "is_active", "summary", "at_risk", "beads"},
			Params:      []string{"--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
			NeedsSprint: true,
		},
		"robot-forecast": {
			Flag: "--robot-forecast <id|all>", Description: "ETA predictions for bead completion.",
			Params:      []string{"--forecast-label <label>", "--forecast-sprint <id>", "--forecast-agents <n>", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
		},
		"robot-capacity": {
			Flag: "--robot-capacity", Description: "Capacity simulation and completion projections.",
			Params:      []string{"--agents <n>", "--capacity-label <label>", "--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
		},
		"robot-burndown": {
			Flag:        "--robot-burndown <sprint|current>",
			Description: "Sprint burndown data.",
			Params:      []string{"--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
			NeedsSprint: true,
		},
		"robot-drift": {
			Flag:          "--robot-drift",
			Description:   "Drift detection from saved baseline.",
			KeyFields:     []string{"has_drift", "exit_code", "summary", "alerts", "skipped_checks", "baseline"},
			Params:        []string{"--check-drift", "--severity info|warning|critical", "--alert-type <type>", "--alert-label <label>", "--robot-not-ready-labels <csv>", "--robot-max-results <n>"},
			NeedsIssues:   true,
			NeedsBaseline: true,
		},
		"robot-impact": {
			Flag:        "--robot-impact <path[,path...]>",
			Description: "Analyze bead impact for files that may be modified.",
			KeyFields:   []string{"files", "risk_level", "risk_score", "warnings", "affected_beads"},
			Params:      []string{"--robot-not-ready-labels <csv>"},
			NeedsIssues: true,
			NeedsGit:    true,
		},
	}
}

func generateRobotCapabilities() map[string]interface{} {
	docs := robotCommandDocs()
	names := make([]string, 0, len(docs))
	for name := range docs {
		names = append(names, name)
	}
	sort.Strings(names)

	commands := make([]map[string]interface{}, 0, len(names))
	for _, name := range names {
		doc := docs[name]
		entry := map[string]interface{}{
			"name":                 name,
			"flag":                 robotFlagExampleFormForCommand(name, doc.Flag),
			"description":          doc.Description,
			"preferred_invocation": preferredRobotInvocation(name, doc),
			"accepted_invocations": acceptedRobotInvocations(name, doc),
			"needs_issues":         doc.NeedsIssues,
			"needs_git":            doc.NeedsGit,
			"needs_sprint":         doc.NeedsSprint,
			"needs_baseline":       doc.NeedsBaseline,
			"mutates_state":        doc.MutatesState,
		}
		if len(doc.KeyFields) > 0 {
			entry["key_fields"] = doc.KeyFields
		}
		if len(doc.Params) > 0 {
			entry["params"] = robotExampleFormsForCommand(name, doc.Params)
		}
		commands = append(commands, entry)
	}

	return map[string]interface{}{
		"generated_at":          robotNow().Format(time.RFC3339),
		"tool":                  "bv",
		"version":               version.Version,
		"contract_version":      robotContractVersion,
		"default_robot_command": "bv --robot-triage",
		"output_formats":        []string{"json", "toon"},
		"commands":              commands,
		"docs_topics":           robotDocsTopics(),
		"schema_command":        "bv --robot-schema",
		"agent_intent_aliases":  agentIntentAliasDocs(),
		"environment_variables": robotEnvVars(),
		"exit_codes":            robotExitCodes(),
		"stream_contract": map[string]string{
			"stdout": "Structured robot data only for robot commands.",
			"stderr": "Diagnostics, warnings, and actionable errors.",
		},
	}
}

func preferredRobotInvocation(commandName string, doc robotCommandDoc) string {
	if invocation := preferredRobotInvocationOverride(commandName); invocation != "" {
		return invocation
	}
	return "bv " + commandName + robotCommandArgumentSuffix(commandName, doc) + " --json"
}

func acceptedRobotInvocations(commandName string, doc robotCommandDoc) []string {
	if invocations := acceptedRobotInvocationOverrides(commandName); len(invocations) > 0 {
		return invocations
	}
	return []string{
		"bv " + robotFlagExampleFormForCommand(commandName, doc.Flag) + " --format json",
		preferredRobotInvocation(commandName, doc),
	}
}

func preferredRobotInvocationOverride(commandName string) string {
	switch commandName {
	case "robot-help":
		return "bv robot-help --json"
	case "robot-search":
		return `bv robot-search "login oauth" --json`
	case "robot-diff":
		return "bv robot-diff HEAD~1 --json"
	case "robot-history":
		return "bv robot-history --history-limit 20 --json"
	case "bead-history":
		return "bv --bead-history ISSUE_ID --format json"
	case "robot-alerts":
		return "bv robot-alerts --severity critical --json"
	case "robot-suggest":
		return "bv robot-suggest --suggest-type duplicate --json"
	case "robot-label-attention":
		return "bv robot-label-attention --attention-limit 5 --json"
	case "robot-graph":
		return "bv robot-graph mermaid --json"
	case "robot-orphans":
		return "bv robot-orphans --orphans-min-score 30 --json"
	case "robot-explain-correlation":
		return "bv robot-explain-correlation deadbeef:ISSUE_ID --json"
	case "robot-confirm-correlation":
		return "bv robot-confirm-correlation deadbeef:ISSUE_ID --correlation-by agent --json"
	case "robot-reject-correlation":
		return "bv robot-reject-correlation deadbeef:ISSUE_ID --correlation-by agent --json"
	case "robot-ignore-correlation":
		return "bv robot-ignore-correlation deadbeef:ISSUE_ID --correlation-by agent --json"
	case "robot-file-beads":
		return "bv robot-file-beads README.md --json"
	case "robot-commit":
		return "bv robot-commit HEAD --json"
	case "robot-file-relations":
		return "bv robot-file-relations README.md --json"
	case "robot-related":
		return "bv robot-related ISSUE_ID --json"
	case "robot-blocker-chain":
		return "bv robot-blocker-chain ISSUE_ID --json"
	case "robot-whatif":
		return "bv robot-whatif ISSUE_ID --json"
	case "robot-check-dep":
		return "bv robot-check-dep FROM_ID:TO_ID --json"
	case "robot-cass":
		return "bv robot-cass ISSUE_ID --json"
	case "robot-causality":
		return "bv robot-causality ISSUE_ID --json"
	case "robot-forecast":
		return "bv robot-forecast all --json"
	case "robot-burndown":
		return "bv robot-burndown current --json"
	case "robot-drift":
		return "bv --check-drift --robot-drift --format json"
	case "robot-impact":
		return "bv robot-impact README.md --json"
	default:
		return ""
	}
}

func acceptedRobotInvocationOverrides(commandName string) []string {
	switch commandName {
	case "robot-help":
		return []string{
			"bv robot-help --json",
			"bv robot-docs guide --json",
		}
	case "robot-search":
		return []string{
			`bv --search "login oauth" --robot-search --format json`,
			`bv robot-search "login oauth" --json`,
			`bv search "login oauth" --json`,
		}
	case "robot-diff":
		return []string{
			"bv --robot-diff --diff-since HEAD~1 --format json",
			"bv robot-diff HEAD~1 --json",
		}
	case "robot-drift":
		return []string{
			"bv --check-drift --robot-drift --format json",
			"bv robot-drift --json",
		}
	case "bead-history":
		return []string{
			"bv --bead-history ISSUE_ID --format json",
			"bv bead-history ISSUE_ID --json",
		}
	default:
		return nil
	}
}

func robotCommandArgumentSuffix(commandName string, doc robotCommandDoc) string {
	parts := strings.Fields(robotFlagExampleFormForCommand(commandName, doc.Flag))
	if len(parts) <= 1 {
		return ""
	}
	return " " + strings.Join(parts[1:], " ")
}

func robotExampleFormsForCommand(commandName string, values []string) []string {
	examples := make([]string, 0, len(values))
	for _, value := range values {
		examples = append(examples, robotFlagExampleFormForCommand(commandName, value))
	}
	return examples
}

func robotCommandDocsForAgentOutput() map[string]robotCommandDoc {
	raw := robotCommandDocs()
	docs := make(map[string]robotCommandDoc, len(raw))
	for name, doc := range raw {
		doc.Flag = robotFlagExampleFormForCommand(name, doc.Flag)
		if len(doc.Params) > 0 {
			doc.Params = robotExampleFormsForCommand(name, doc.Params)
		}
		docs[name] = doc
	}
	return docs
}

func robotFlagExampleFormForCommand(commandName, flag string) string {
	switch commandName {
	case "robot-sprint-show":
		flag = strings.ReplaceAll(flag, "<id>", "SPRINT_ID")
	case "robot-burndown":
		flag = strings.ReplaceAll(flag, "<sprint|current>", "current")
	case "robot-forecast":
		flag = strings.ReplaceAll(flag, "--forecast-sprint <id>", "--forecast-sprint SPRINT_ID")
	}
	return robotFlagExampleForm(flag)
}

func robotFlagExampleForm(flag string) string {
	replacements := []struct {
		old string
		new string
	}{
		{"[<id>|all]", "all"},
		{"<path[,path...]>", "README.md"},
		{"<sprint|current>", "current"},
		{"<sha:bead>", "deadbeef:ISSUE_ID"},
		{"<id|all>", "all"},
		{"<query>", `"login oauth"`},
		{"<topic>", "guide"},
		{"<cmd>", "robot-triage"},
		{"<date>", `"30 days ago"`},
		{"<label>", "backend"},
		{"<path>", "README.md"},
		{"<type>", "critical"},
		{"<ref>", "HEAD~1"},
		{"<id>", "ISSUE_ID"},
		{"<n>", "10"},
		{"<csv>", "waiting,needs-spec"},
		{"<ms>", "10000"},
		{"<user>", "alice"},
	}
	for _, replacement := range replacements {
		flag = strings.ReplaceAll(flag, replacement.old, replacement.new)
	}
	return flag
}

func agentIntentAliasDocs() []map[string]string {
	return []map[string]string{
		{"agent_instinct": "bv --json", "canonical": "bv --robot-triage --format json"},
		{"agent_instinct": "bv robot-triage --json", "canonical": "bv --robot-triage --format json"},
		{"agent_instinct": "bv triage --json", "canonical": "bv --robot-triage --format json"},
		{"agent_instinct": "bv next --json", "canonical": "bv --robot-next --format json"},
		{"agent_instinct": "bv plan --json", "canonical": "bv --robot-plan --format json"},
		{"agent_instinct": "bv insights --json", "canonical": "bv --robot-insights --format json"},
		{"agent_instinct": "bv robot-capabilities --json", "canonical": "bv --robot-capabilities --format json"},
		{"agent_instinct": "bv capabilities --json", "canonical": "bv --robot-capabilities --format json"},
		{"agent_instinct": "bv robot-docs guide --json", "canonical": "bv --robot-docs guide --format json"},
		{"agent_instinct": "bv docs guide --json", "canonical": "bv --robot-docs guide --format json"},
		{"agent_instinct": "bv robot-schema triage --json", "canonical": "bv --robot-schema --schema-command robot-triage --format json"},
		{"agent_instinct": "bv schema triage --json", "canonical": "bv --robot-schema --schema-command robot-triage --format json"},
		{"agent_instinct": "bv robot-search login oauth --json --limit 5", "canonical": "bv --search 'login oauth' --robot-search --format json --search-limit 5"},
		{"agent_instinct": "bv search login oauth --json --limit 5", "canonical": "bv --search 'login oauth' --robot-search --format json --search-limit 5"},
		{"agent_instinct": "bv robot-graph mermaid --json", "canonical": "bv --robot-graph --graph-format mermaid --format json"},
		{"agent_instinct": "bv graph mermaid --json", "canonical": "bv --robot-graph --graph-format mermaid --format json"},
		{"agent_instinct": "bv robot-related bv-123 --json", "canonical": "bv --robot-related bv-123 --format json"},
		{"agent_instinct": "bv commit HEAD --json", "canonical": "bv --robot-commit HEAD --format json"},
		{"agent_instinct": "bv cass bv-123 --json", "canonical": "bv --robot-cass bv-123 --format json"},
		{"agent_instinct": "bv --name backend --json", "canonical": "bv --label backend --robot-triage --format json"},
	}
}

// generateRobotDocs returns machine-readable documentation for AI agents (bd-2v50).
// Topics: guide, commands, examples, env, exit-codes, all.
func generateRobotDocs(topic string) map[string]interface{} {
	now := robotNow().Format(time.RFC3339)
	result := map[string]interface{}{
		"generated_at":  now,
		"output_format": robotOutputFormat,
		"version":       version.Version,
		"topic":         topic,
	}

	guide := map[string]interface{}{
		"description": "bv (Beads Viewer) provides structural analysis of the beads issue tracker DAG. It is the primary interface for AI agents to understand project state, plan work, and discover high-impact tasks.",
		"quickstart": []string{
			"bv robot-triage --json           # Full triage with recommendations",
			"bv robot-next --json             # Single top pick plus claim/show commands",
			"bv robot-plan --json             # Dependency-respecting execution plan",
			"bv robot-insights --json         # Deep graph analysis (PageRank, betweenness, etc.)",
			"bv robot-triage-by-track --json  # Parallel work streams for multi-agent coordination",
			"bv robot-capabilities --json     # Machine-readable command manifest",
			"bv robot-schema --json           # JSON Schema definitions for all commands",
			"bv triage --json                 # Short alias for robot-triage",
			"bv capabilities --json           # Short alias for robot-capabilities",
		},
		"data_source": ".beads/beads.db (WAL SQLite), .beads/issues.jsonl, .beads/beads.jsonl, or BEADS_DB plus git history (correlations)",
		"output_modes": map[string]string{
			"json": "Default structured output",
			"toon": "Tabular notation; measured smaller than JSON only for wide payloads such as --robot-graph (~7%), and 9-15% larger for nested ones (--robot-triage, --robot-plan, --robot-insights, --robot-label-health). See tests/artifacts/perf/toon_vs_json.md and check --stats before adopting it.",
		},
		"agent_intent_aliases": agentIntentAliasDocs(),
	}

	commands := robotCommandDocsForAgentOutput()

	examples := []map[string]string{
		{"description": "Get top 3 picks for immediate work", "command": "bv robot-triage --json | jq '.triage.quick_ref.top_picks[:3]'"},
		{"description": "Inspect the claim command for the top recommendation", "command": "bv robot-next --json | jq -r '.claim_command'"},
		{"description": "Find high-impact blockers to clear", "command": "bv robot-triage --json | jq '.triage.blockers_to_clear | map(.id)'"},
		{"description": "Get bug-only recommendations", "command": "bv robot-triage --json | jq '.triage.recommendations[] | select(.type == \"bug\")'"},
		{"description": "Multi-agent: top pick per parallel track", "command": "bv robot-triage-by-track --json | jq '.triage.recommendations_by_track[].top_pick'"},
		{"description": "Find beads related to a specific file", "command": "bv robot-file-beads README.md --json"},
		{"description": "Find beads correlated with a specific commit", "command": "bv robot-commit HEAD --json"},
		{"description": "Search for issues by keyword", "command": `bv robot-search "authentication" --json`},
		{"description": "Get TOON output for a wide payload (measured ~7% smaller than JSON)", "command": "bv robot-graph --toon"},
		{"description": "Use env for default format", "command": "BV_OUTPUT_FORMAT=toon bv robot-triage"},
		{"description": "Compare JSON and TOON size for this payload (TOON can be larger)", "command": "TOON_STATS=1 bv robot-triage --toon"},
	}

	envVars := robotEnvVars()
	exitCodes := robotExitCodes()

	switch topic {
	case "guide":
		result["guide"] = guide
	case "commands":
		result["commands"] = commands
	case "examples":
		result["examples"] = examples
	case "env":
		result["environment_variables"] = envVars
	case "exit-codes":
		result["exit_codes"] = exitCodes
	case "all":
		result["guide"] = guide
		result["commands"] = commands
		result["examples"] = examples
		result["environment_variables"] = envVars
		result["exit_codes"] = exitCodes
	default:
		result["error"] = "Unknown topic: " + topic
		topics := robotDocsTopics()
		result["available_topics"] = topics
		if suggestion := suggestClosest(topic, topics); suggestion != "" {
			result["did_you_mean"] = suggestion
			result["suggested_action"] = "Run `bv --robot-docs " + suggestion + "`"
		} else {
			result["suggested_action"] = "Run `bv --robot-docs guide` or `bv --robot-docs all`"
		}
	}

	return result
}

// RobotSchemas holds JSON Schema definitions for all robot commands
type RobotSchemas struct {
	SchemaVersion string                            `json:"schema_version"`
	GeneratedAt   string                            `json:"generated_at"`
	Envelope      map[string]interface{}            `json:"envelope"`
	Commands      map[string]map[string]interface{} `json:"commands"`
}

// generateRobotSchemas creates JSON Schema definitions for robot command outputs
func generateRobotSchemas() RobotSchemas {
	now := robotNow().Format(time.RFC3339)

	// Common envelope schema (present in all robot outputs)
	envelope := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"generated_at": map[string]interface{}{
				"type":        "string",
				"format":      "date-time",
				"description": "ISO 8601 timestamp when output was generated",
			},
			"data_hash": map[string]interface{}{
				"type":        "string",
				"description": "Fingerprint of source beads.jsonl for cache validation",
			},
			"output_format": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"json", "toon"},
				"description": "Output format used (json or toon)",
			},
			"version": map[string]interface{}{
				"type":        "string",
				"description": "bv version that generated this output",
			},
			"source_path": map[string]interface{}{
				"type":        "string",
				"description": "File the issue set was loaded from (or '<beads>@<rev>' for --as-of, or the workspace config path)",
			},
			"source_kind": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"jsonl_local", "jsonl_worktree", "sqlite", "git", "workspace"},
				"description": "Kind of source behind source_path",
			},
			"as_of": map[string]interface{}{
				"type":        "string",
				"description": "The --as-of ref when time-travelling",
			},
			"as_of_commit": map[string]interface{}{
				"type":        "string",
				"description": "Resolved commit SHA for --as-of",
			},
			"scope": map[string]interface{}{
				"type":        "object",
				"description": "Active --label/--recipe/--repo scoping; 'unsupported' lists scoping flags this command could not honour (for example as_of for commands that read sprint files or live git history)",
				"properties": map[string]interface{}{
					"label":       map[string]interface{}{"type": "string"},
					"recipe":      map[string]interface{}{"type": "string"},
					"repo":        map[string]interface{}{"type": "string"},
					"graph_root":  map[string]interface{}{"type": "string"},
					"unsupported": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				},
			},
			"load_stats": map[string]interface{}{
				"type":        "object",
				"description": "Present only when records were dropped during load (#190)",
			},
			"authority_hash": map[string]interface{}{"type": "string", "description": "Fingerprint of source identities, source data, and completeness diagnostics before view projection"},
			"scope_hash":     map[string]interface{}{"type": "string", "description": "Fingerprint of selected candidates and active scope, distinct from source authority"},
			"source_authority": map[string]interface{}{
				"type": "object", "description": "Per-source accounting; readiness is provisional and claim_safe is false when any required source is failed, incomplete, stale, or unknown",
				"properties": map[string]interface{}{
					"state":         map[string]interface{}{"type": "string", "enum": []string{"complete", "partial", "unknown"}},
					"claim_safe":    map[string]interface{}{"type": "boolean"},
					"readiness":     map[string]interface{}{"type": "string", "enum": []string{"proven", "provisional"}},
					"loaded":        map[string]interface{}{"type": "integer"},
					"failed":        map[string]interface{}{"type": "integer"},
					"disabled":      map[string]interface{}{"type": "integer"},
					"valid":         map[string]interface{}{"type": "integer"},
					"errors":        map[string]interface{}{"type": "integer"},
					"skipped":       map[string]interface{}{"type": "integer"},
					"read_errors":   map[string]interface{}{"type": "integer"},
					"visible":       map[string]interface{}{"type": "integer"},
					"tombstones":    map[string]interface{}{"type": "integer"},
					"warning_count": map[string]interface{}{"type": "integer"},
					"sources":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "object"}},
					"error":         map[string]interface{}{"type": "string"},
				},
				"required": []string{"state", "claim_safe", "readiness", "sources"},
			},
		},
		"required": []string{"generated_at", "data_hash"},
	}

	commands := map[string]map[string]interface{}{
		"bead-history":       robotHistoryOutputSchema(),
		"robot-capabilities": robotCapabilitiesSchema(),
		"robot-docs":         robotDocsOutputSchema(),
		"robot-help":         robotHelpOutputSchema(),
		"robot-history":      robotHistoryOutputSchema(),
		"robot-schema":       robotSchemaOutputSchema(),
		"robot-search":       robotSearchOutputSchema(),
		"robot-triage": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Triage Output",
			"description": "Unified triage recommendations with quick picks, blockers, and project health (or compact --brief view)",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":     map[string]interface{}{"type": "string"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"brief":         map[string]interface{}{"type": "boolean"},
				"quick_ref": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"open_count":               map[string]interface{}{"type": "integer"},
						"actionable_count":         map[string]interface{}{"type": "integer"},
						"blocked_count":            map[string]interface{}{"type": "integer"},
						"readiness_blocked_count":  map[string]interface{}{"type": "integer"},
						"deferred_or_parked_count": map[string]interface{}{"type": "integer"},
						"in_progress_count":        map[string]interface{}{"type": "integer"},
						"not_closed_count":         map[string]interface{}{"type": "integer"},
						"not_actionable_count":     map[string]interface{}{"type": "integer"},
						"top_picks": map[string]interface{}{
							"type":  "array",
							"items": map[string]interface{}{"$ref": "#/$defs/top_pick"},
						},
					},
				},
				"recommendations": map[string]interface{}{
					"type":  "array",
					"items": map[string]interface{}{"$ref": "#/$defs/brief_recommendation"},
				},
				"recommendations_by_track": map[string]interface{}{
					"type":  "array",
					"items": robotTrackRecommendationGroupSchema(),
				},
				"recommendations_by_label": map[string]interface{}{
					"type":  "array",
					"items": robotLabelRecommendationGroupSchema(),
				},
				"quick_wins":        map[string]interface{}{"type": "array"},
				"blockers_to_clear": map[string]interface{}{"type": "array"},
				"triage": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"meta": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"version":      map[string]interface{}{"type": "string"},
								"generated_at": map[string]interface{}{"type": "string"},
								"phase2_ready": map[string]interface{}{"type": "boolean"},
								"issue_count":  map[string]interface{}{"type": "integer"},
								"history_status": map[string]interface{}{
									"type":        "string",
									"enum":        []string{"ok", "error", "timeout", "skipped"},
									"description": "Outcome of the git-history correlation prologue; omitted when history was not attempted (#166)",
								},
							},
						},
						"status": map[string]interface{}{"type": "object"},
						"quick_ref": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"open_count":               map[string]interface{}{"type": "integer", "description": "Strict count of issues with status == open (equals project_health.counts.by_status.open)"},
								"actionable_count":         map[string]interface{}{"type": "integer", "description": "Issues ready to work on: status open or in_progress, no open blocking dependencies, no future defer_until (parked statuses such as blocked/deferred/draft are excluded, matching br ready)"},
								"blocked_count":            map[string]interface{}{"type": "integer", "description": "Strict count of issues with status == blocked (equals project_health.counts.by_status.blocked)"},
								"readiness_blocked_count":  map[string]interface{}{"type": "integer", "description": "Open/in_progress issues blocked by open blocking dependencies without future defer_until (equals plan.total_blocked, baseline.stats.blocked_count, and drift.blocked_count)"},
								"deferred_or_parked_count": map[string]interface{}{"type": "integer", "description": "Non-closed issues parked by status (blocked/deferred/draft/pinned/hooked/review) or scheduler-deferred by a future defer_until (equals plan.total_deferred_or_parked)"},
								"in_progress_count":        map[string]interface{}{"type": "integer", "description": "Strict count of issues with status == in_progress"},
								"not_closed_count":         map[string]interface{}{"type": "integer", "description": "All non-closed issues (open+in_progress+blocked+deferred); equals actionable_count + not_actionable_count"},
								"not_actionable_count":     map[string]interface{}{"type": "integer", "description": "Non-closed issues that are not actionable: equals readiness_blocked_count + deferred_or_parked_count"},
								"top_picks": map[string]interface{}{
									"type":  "array",
									"items": map[string]interface{}{"$ref": "#/$defs/top_pick"},
								},
							},
						},
						"recommendations": map[string]interface{}{
							"type":  "array",
							"items": map[string]interface{}{"$ref": "#/$defs/recommendation"},
						},
						"recommendations_by_track": map[string]interface{}{
							"type":  "array",
							"items": robotTrackRecommendationGroupSchema(),
						},
						"recommendations_by_label": map[string]interface{}{
							"type":  "array",
							"items": robotLabelRecommendationGroupSchema(),
						},
						"quick_wins":        map[string]interface{}{"type": "array"},
						"blockers_to_clear": map[string]interface{}{"type": "array"},
						"project_health": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"counts":          map[string]interface{}{"type": "object"},
								"graph":           map[string]interface{}{"type": "object"},
								"velocity":        map[string]interface{}{"type": "object"},
								"staleness":       map[string]interface{}{"type": "object"},
								"cross_repo_flow": crossRepoFlowSchema(),
							},
						},
						"alerts":   map[string]interface{}{"type": "array"},
						"commands": map[string]interface{}{"type": "object"},
					},
				},
				"feedback":    map[string]interface{}{"type": "object"},
				"usage_hints": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			},
			"oneOf": []map[string]interface{}{
				{"required": []string{"generated_at", "data_hash", "output_format", "version", "triage"}},
				{"required": []string{"generated_at", "data_hash", "output_format", "version", "brief", "quick_ref", "recommendations"}},
			},
			"$defs": map[string]interface{}{
				"top_pick": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"id":       map[string]interface{}{"type": "string"},
						"title":    map[string]interface{}{"type": "string"},
						"score":    map[string]interface{}{"type": "number"},
						"reasons":  map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"unblocks": map[string]interface{}{"type": "integer"},
						"actions":  issueActionsSchema(),
					},
					"required": []string{"id", "title", "score"},
				},
				"recommendation": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"id":           map[string]interface{}{"type": "string"},
						"title":        map[string]interface{}{"type": "string"},
						"type":         map[string]interface{}{"type": "string"},
						"status":       map[string]interface{}{"type": "string"},
						"assignee":     map[string]interface{}{"type": "string"},
						"priority":     map[string]interface{}{"type": "integer"},
						"labels":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"score":        map[string]interface{}{"type": "number"},
						"breakdown":    map[string]interface{}{"type": "object"},
						"action":       map[string]interface{}{"type": "string"},
						"reasons":      map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"unblocks_ids": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"blocked_by":   map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"claimable":    map[string]interface{}{"type": "boolean"},
						"not_ready":    map[string]interface{}{"type": "boolean"},
						"actions":      issueActionsSchema(),
					},
					"required": []string{"id", "title", "score"},
				},
				"brief_recommendation": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"id":         map[string]interface{}{"type": "string"},
						"title":      map[string]interface{}{"type": "string"},
						"type":       map[string]interface{}{"type": "string"},
						"status":     map[string]interface{}{"type": "string"},
						"priority":   map[string]interface{}{"type": "integer"},
						"assignee":   map[string]interface{}{"type": "string"},
						"score":      map[string]interface{}{"type": "number"},
						"claimable":  map[string]interface{}{"type": "boolean"},
						"not_ready":  map[string]interface{}{"type": "boolean"},
						"unblocks":   map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"blocked_by": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"actions":    issueActionsSchema(),
					},
					"required": []string{"id", "title", "score"},
				},
			},
		},
		"robot-next": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Next Output",
			"description": "A verified live claim route when actionable, otherwise diagnostics without a claim command",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":        map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":           map[string]interface{}{"type": "string"},
				"output_format":       map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":             map[string]interface{}{"type": "string"},
				"id":                  map[string]interface{}{"type": "string"},
				"title":               map[string]interface{}{"type": "string"},
				"score":               map[string]interface{}{"type": "number"},
				"reasons":             map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"unblocks":            map[string]interface{}{"type": "integer"},
				"claim_command":       map[string]interface{}{"type": "string"},
				"show_command":        map[string]interface{}{"type": "string"},
				"actionable":          map[string]interface{}{"type": "boolean"},
				"phase2_ready":        map[string]interface{}{"type": "boolean"},
				"status":              map[string]interface{}{"type": "object"},
				"message":             map[string]interface{}{"type": "string"},
				"actions":             issueActionsSchema(),
				"diagnostic_top_pick": map[string]interface{}{"type": "object"},
				"degraded":            map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "object"}},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "actionable", "phase2_ready", "status"},
			"if":       map[string]interface{}{"properties": map[string]interface{}{"actionable": map[string]interface{}{"const": true}}},
			"then": map[string]interface{}{
				"required": []string{"id", "title", "score", "claim_command", "show_command", "actions"},
				"properties": map[string]interface{}{
					"actions": map[string]interface{}{"required": []string{"claim", "show"}},
				},
			},
			"else": map[string]interface{}{
				"properties": map[string]interface{}{
					"claim_command": false,
					"actions":       map[string]interface{}{"properties": map[string]interface{}{"claim": false}},
					"diagnostic_top_pick": map[string]interface{}{
						"properties": map[string]interface{}{
							"actions": map[string]interface{}{"properties": map[string]interface{}{"claim": false}},
						},
					},
				},
			},
		},
		"robot-triage-by-track": robotGroupedTriageOutputSchema(
			"Robot Triage By Track Output",
			"Triage recommendations grouped by independent parallel execution tracks",
			"recommendations_by_track",
			robotTrackRecommendationGroupSchema(),
		),
		"robot-triage-by-label": robotGroupedTriageOutputSchema(
			"Robot Triage By Label Output",
			"Triage recommendations grouped by label for area-focused agents",
			"recommendations_by_label",
			robotLabelRecommendationGroupSchema(),
		),
		"robot-plan": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Plan Output",
			"description": "Dependency-respecting execution plan with parallel tracks",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":    map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":       map[string]interface{}{"type": "string"},
				"output_format":   map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":         map[string]interface{}{"type": "string"},
				"analysis_config": map[string]interface{}{"type": "object"},
				"status":          map[string]interface{}{"type": "object"},
				"label_scope":     map[string]interface{}{"type": "string"},
				"label_context":   map[string]interface{}{"type": "object"},
				"plan": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"tracks": map[string]interface{}{
							"type": "array",
							"items": map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"track_id": map[string]interface{}{"type": "string"},
									"items": map[string]interface{}{
										"type": "array",
										"items": map[string]interface{}{
											"type": "object",
											"properties": map[string]interface{}{
												"id":                   map[string]interface{}{"type": "string"},
												"title":                map[string]interface{}{"type": "string"},
												"priority":             map[string]interface{}{"type": "integer"},
												"status":               map[string]interface{}{"type": "string"},
												"assignee":             map[string]interface{}{"type": "string"},
												"claimable":            map[string]interface{}{"type": "boolean"},
												"not_ready":            map[string]interface{}{"type": "boolean"},
												"unblocks":             map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
												"transitive_unblocks":  map[string]interface{}{"type": "integer"},
												"estimated_days_saved": map[string]interface{}{"type": "number"},
												"eta_days":             map[string]interface{}{"type": "number"},
												"eta_date":             map[string]interface{}{"type": "string", "format": "date-time"},
												"eta_confidence":       map[string]interface{}{"type": "number"},
												"risk_score":           map[string]interface{}{"type": "number"},
												"risk_explanation":     map[string]interface{}{"type": "string"},
												"actions":              map[string]interface{}{"type": "object"},
											},
											"required": []string{"id", "title", "priority", "status", "claimable", "unblocks"},
										},
									},
									"reason": map[string]interface{}{"type": "string"},
								},
								"required": []string{"track_id", "items", "reason"},
							},
						},
						"total_actionable":         map[string]interface{}{"type": "integer"},
						"total_blocked":            map[string]interface{}{"type": "integer"},
						"total_deferred_or_parked": map[string]interface{}{"type": "integer"},
						"total_in_progress":        map[string]interface{}{"type": "integer"},
						"capacity":                 robotPlanCapacitySchema(),
						"summary":                  map[string]interface{}{"type": "object"},
					},
					"required": []string{"tracks", "total_actionable", "total_blocked", "summary"},
				},
				"usage_hints": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "analysis_config", "status", "plan", "usage_hints"},
		},
		"robot-insights": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Insights Output",
			"description": "Full graph analysis metrics including PageRank, betweenness, HITS, cycles",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":    map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":       map[string]interface{}{"type": "string"},
				"output_format":   map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":         map[string]interface{}{"type": "string"},
				"analysis_config": map[string]interface{}{"type": "object"},
				"status":          map[string]interface{}{"type": "object"},
				"label_scope":     map[string]interface{}{"type": "string"},
				"label_context":   map[string]interface{}{"type": "object"},
				"full_stats":      map[string]interface{}{"type": "object"},
				"Stats":           map[string]interface{}{"type": []string{"object", "null"}},
				"ClusterDensity":  map[string]interface{}{"type": "number"},
				"Cycles":          robotNullableArraySchema(map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}}),
				"Keystones":       robotNullableArraySchema(map[string]interface{}{"type": "object"}),
				"Bottlenecks":     robotNullableArraySchema(map[string]interface{}{"type": "object"}),
				"Influencers":     robotNullableArraySchema(map[string]interface{}{"type": "object"}),
				"Hubs":            robotNullableArraySchema(map[string]interface{}{"type": "object"}),
				"Authorities":     robotNullableArraySchema(map[string]interface{}{"type": "object"}),
				"Orphans":         robotNullableArraySchema(map[string]interface{}{"type": "string"}),
				"Cores":           robotNullableArraySchema(map[string]interface{}{"type": "object"}),
				"Articulation":    robotNullableArraySchema(map[string]interface{}{"type": "string"}),
				"Slack":           robotNullableArraySchema(map[string]interface{}{"type": "object"}),
				"Velocity":        map[string]interface{}{"type": []string{"object", "null"}},
				"top_what_ifs": map[string]interface{}{
					"type": "array",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"issue_id":  map[string]interface{}{"type": "string"},
							"title":     map[string]interface{}{"type": "string"},
							"claimable": map[string]interface{}{"type": "boolean"},
							"not_ready": map[string]interface{}{"type": "boolean"},
							"actions":   issueActionsSchema(),
							"delta":     map[string]interface{}{"type": "object"},
						},
					},
				},
				"high_risk": map[string]interface{}{
					"type": "array",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"issue_id":       map[string]interface{}{"type": "string"},
							"title":          map[string]interface{}{"type": "string"},
							"status":         map[string]interface{}{"type": "string"},
							"claimable":      map[string]interface{}{"type": "boolean"},
							"not_ready":      map[string]interface{}{"type": "boolean"},
							"actions":        issueActionsSchema(),
							"composite_risk": map[string]interface{}{"type": "number"},
							"explanation":    map[string]interface{}{"type": "string"},
						},
					},
				},
				"advanced_insights": map[string]interface{}{"type": "object"},
				"cross_repo_flow":   crossRepoFlowSchema(),
				"usage_hints":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "analysis_config", "status", "full_stats", "usage_hints"},
		},
		"robot-priority": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Priority Output",
			"description": "Priority misalignment detection with recommendations",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":    map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":       map[string]interface{}{"type": "string"},
				"output_format":   map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":         map[string]interface{}{"type": "string"},
				"as_of":           map[string]interface{}{"type": "string"},
				"as_of_commit":    map[string]interface{}{"type": "string"},
				"analysis_config": map[string]interface{}{"type": "object"},
				"status":          map[string]interface{}{"type": "object"},
				"label_scope":     map[string]interface{}{"type": "string"},
				"label_context":   map[string]interface{}{"type": "object"},
				"feedback":        map[string]interface{}{"type": "object"},
				"recommendations": map[string]interface{}{
					"type": "array",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"issue_id":                  map[string]interface{}{"type": "string"},
							"title":                     map[string]interface{}{"type": "string"},
							"labels":                    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
							"current_priority":          map[string]interface{}{"type": "integer"},
							"suggested_priority":        map[string]interface{}{"type": "integer"},
							"impact_score":              map[string]interface{}{"type": "number"},
							"confidence":                map[string]interface{}{"type": "number"},
							"direction":                 map[string]interface{}{"type": "string", "enum": []string{"increase", "decrease", "none"}},
							"reasoning":                 map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
							"what_if":                   map[string]interface{}{"type": "object"},
							"action":                    map[string]interface{}{"type": "object"},
							"action_command":            map[string]interface{}{"type": "string"},
							"action_unavailable_reason": map[string]interface{}{"type": "string"},
							"explanation":               map[string]interface{}{"type": "object"},
						},
						"required": []string{"issue_id", "title", "labels", "current_priority", "suggested_priority", "impact_score", "confidence", "direction", "reasoning"},
					},
				},
				"field_descriptions": map[string]interface{}{
					"type":                 "object",
					"additionalProperties": map[string]interface{}{"type": "string"},
				},
				"filters": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"min_confidence": map[string]interface{}{"type": "number"},
						"max_results":    map[string]interface{}{"type": "integer"},
						"by_label":       map[string]interface{}{"type": "string"},
						"by_assignee":    map[string]interface{}{"type": "string"},
					},
				},
				"summary": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"total_issues":    map[string]interface{}{"type": "integer"},
						"recommendations": map[string]interface{}{"type": "integer"},
						"high_confidence": map[string]interface{}{"type": "integer"},
					},
				},
				"usage_hints": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "analysis_config", "status", "recommendations", "field_descriptions", "filters", "summary", "usage_hints"},
		},
		"robot-graph": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Graph Output",
			"description": "Dependency graph in JSON/DOT/Mermaid format",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":     map[string]interface{}{"type": "string"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"format":        map[string]interface{}{"type": "string", "enum": []string{"json", "dot", "mermaid"}},
				"graph":         map[string]interface{}{"type": "string"},
				"nodes":         map[string]interface{}{"type": "integer"},
				"edges":         map[string]interface{}{"type": "integer"},
				"filters_applied": map[string]interface{}{
					"type":                 "object",
					"additionalProperties": map[string]interface{}{"type": "string"},
				},
				"explanation": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"what":          map[string]interface{}{"type": "string"},
						"how_to_render": map[string]interface{}{"type": "string"},
						"when_to_use":   map[string]interface{}{"type": "string"},
					},
					"required": []string{"what", "when_to_use"},
				},
				"adjacency": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"nodes": map[string]interface{}{
							"type": "array",
							"items": map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"id":              map[string]interface{}{"type": "string"},
									"title":           map[string]interface{}{"type": "string"},
									"status":          map[string]interface{}{"type": "string"},
									"priority":        map[string]interface{}{"type": "integer"},
									"labels":          map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
									"source_repo":     map[string]interface{}{"type": "string"},
									"pagerank":        map[string]interface{}{"type": "number"},
									"betweenness":     map[string]interface{}{"type": "number"},
									"critical_path":   map[string]interface{}{"type": "number"},
									"slack":           map[string]interface{}{"type": "number"},
									"kcore":           map[string]interface{}{"type": "integer"},
									"is_articulation": map[string]interface{}{"type": "boolean"},
									"in_cycle":        map[string]interface{}{"type": "boolean"},
									"actionable":      map[string]interface{}{"type": "boolean"},
									"claimable":       map[string]interface{}{"type": "boolean"},
									"not_ready":       map[string]interface{}{"type": "boolean"},
									"actions":         issueActionsSchema(),
								},
								"required": []string{"id", "title", "status", "priority"},
							},
						},
						"edges": map[string]interface{}{"type": "array"},
					},
				},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "format", "nodes", "edges", "explanation"},
		},
		"robot-diff": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Diff Output",
			"description": "Changes since a historical point (commit, branch, date)",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":      map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":         map[string]interface{}{"type": "string"},
				"output_format":     map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":           map[string]interface{}{"type": "string"},
				"resolved_revision": map[string]interface{}{"type": "string"},
				"as_of":             map[string]interface{}{"type": "string"},
				"as_of_commit":      map[string]interface{}{"type": "string"},
				"from_data_hash":    map[string]interface{}{"type": "string"},
				"to_data_hash":      map[string]interface{}{"type": "string"},
				"diff": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"from_timestamp":  map[string]interface{}{"type": "string", "format": "date-time"},
						"to_timestamp":    map[string]interface{}{"type": "string", "format": "date-time"},
						"from_revision":   map[string]interface{}{"type": "string"},
						"to_revision":     map[string]interface{}{"type": "string"},
						"new_issues":      map[string]interface{}{"type": "array"},
						"closed_issues":   map[string]interface{}{"type": "array"},
						"removed_issues":  map[string]interface{}{"type": "array"},
						"reopened_issues": map[string]interface{}{"type": "array"},
						"modified_issues": map[string]interface{}{
							"type": "array",
							"items": map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"issue_id":  map[string]interface{}{"type": "string"},
									"title":     map[string]interface{}{"type": "string"},
									"status":    map[string]interface{}{"type": "string"},
									"claimable": map[string]interface{}{"type": "boolean"},
									"not_ready": map[string]interface{}{"type": "boolean"},
									"actions":   issueActionsSchema(),
									"changes":   map[string]interface{}{"type": "array"},
								},
							},
						},
						"new_cycles":      map[string]interface{}{"type": "array"},
						"resolved_cycles": map[string]interface{}{"type": "array"},
						"metric_deltas":   map[string]interface{}{"type": "object"},
						"summary":         map[string]interface{}{"type": "object"},
						"issue_actions": map[string]interface{}{
							"type": "object",
							"additionalProperties": map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"status":    map[string]interface{}{"type": "string"},
									"claimable": map[string]interface{}{"type": "boolean"},
									"not_ready": map[string]interface{}{"type": "boolean"},
									"actions":   issueActionsSchema(),
								},
							},
						},
					},
				},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "resolved_revision", "from_data_hash", "to_data_hash", "diff"},
		},
		"robot-alerts": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Alerts Output",
			"description": "Stale issues, blocking cascades, priority mismatches",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":     map[string]interface{}{"type": "string"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"alerts": map[string]interface{}{
					"type":  "array",
					"items": alertSchema(),
				},
				"summary":        alertSummarySchema(),
				"skipped_checks": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "object"}},
				"usage_hints":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "alerts", "summary", "usage_hints"},
		},
		"robot-drift": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Drift Output",
			"description": "Drift detection from saved baseline with proactive issue-level alerts",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":     map[string]interface{}{"type": "string"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"has_drift":     map[string]interface{}{"type": "boolean"},
				"exit_code":     map[string]interface{}{"type": "integer"},
				"summary":       alertSummarySchema(),
				"alerts": map[string]interface{}{
					"type":  "array",
					"items": alertSchema(),
				},
				"skipped_checks": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "object"}},
				"baseline": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"created_at": map[string]interface{}{"type": "string", "format": "date-time"},
						"commit_sha": map[string]interface{}{"type": "string"},
					},
					"required": []string{"created_at"},
				},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "has_drift", "exit_code", "summary", "alerts", "baseline"},
		},
		"robot-recipes": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Recipes Output",
			"description": "Recipe names, descriptions, and sources for pre-filtering work",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"recipes": map[string]interface{}{
					"type":  "array",
					"items": recipeSummarySchema(),
				},
			},
			"required": []string{"generated_at", "output_format", "version", "recipes"},
		},
		"robot-correlation-stats":   robotCorrelationStatsOutputSchema(),
		"robot-explain-correlation": robotExplainCorrelationOutputSchema(),
		"robot-confirm-correlation": robotCorrelationFeedbackOutputSchema("Robot Confirm Correlation Output", "Confirmation receipt for a commit-to-bead correlation", "confirmed"),
		"robot-reject-correlation":  robotCorrelationFeedbackOutputSchema("Robot Reject Correlation Output", "Rejection receipt for a commit-to-bead correlation", "rejected"),
		"robot-ignore-correlation":  robotCorrelationFeedbackOutputSchema("Robot Ignore Correlation Output", "Ignore receipt for a commit-to-bead correlation", "ignored"),
		"robot-file-beads":          robotFileBeadsOutputSchema(),
		"robot-commit":              robotCommitOutputSchema(),
		"robot-file-hotspots":       robotFileHotspotsOutputSchema(),
		"robot-file-relations":      robotFileRelationsOutputSchema(),
		"robot-impact":              robotImpactOutputSchema(),
		"robot-related":             robotRelatedOutputSchema(),
		"robot-blocker-chain":       robotBlockerChainOutputSchema(),
		"robot-whatif":              robotWhatIfOutputSchema(),
		"robot-check-dep":           robotCheckDepOutputSchema(),
		"robot-cass":                robotCassOutputSchema(),
		"robot-impact-network":      robotImpactNetworkOutputSchema(),
		"robot-causality":           robotCausalityOutputSchema(),
		"robot-orphans":             robotOrphansOutputSchema(),
		"robot-metrics": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Metrics Output",
			"description": "Performance metrics: timing, cache hit rates, and memory usage",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":     map[string]interface{}{"type": "string"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"timing": map[string]interface{}{
					"type":  "array",
					"items": timingMetricSchema(),
				},
				"cache": map[string]interface{}{
					"type":  "array",
					"items": cacheMetricSchema(),
				},
				"memory": memoryMetricSchema(),
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "memory"},
		},
		"robot-suggest": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Suggest Output",
			"description": "Smart suggestions for duplicates, dependencies, labels, cycle breaks",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":     map[string]interface{}{"type": "string"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"filters": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"type":           map[string]interface{}{"type": "string"},
						"min_confidence": map[string]interface{}{"type": "number"},
						"bead_id":        map[string]interface{}{"type": "string"},
					},
				},
				"suggestions": suggestionSetSchema(),
				"usage_hints": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "filters", "suggestions", "usage_hints"},
		},
		"robot-label-health": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Label Health Output",
			"description": "Per-label health metrics with analysis config, co-occurrence, optional label subgraph keystones, and usage hints",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":    map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":       map[string]interface{}{"type": "string"},
				"output_format":   map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":         map[string]interface{}{"type": "string"},
				"analysis_config": labelHealthConfigSchema(),
				"results":         labelAnalysisResultSchema(),
				"cooccurrence": map[string]interface{}{
					"type": "object",
					"additionalProperties": map[string]interface{}{
						"type":                 "object",
						"additionalProperties": map[string]interface{}{"type": "integer"},
					},
				},
				"subgraph_pagerank":      map[string]interface{}{"type": "object"},
				"subgraph_critical_path": map[string]interface{}{"type": "object"},
				"usage_hints":            map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "analysis_config", "results", "usage_hints"},
		},
		"robot-label-flow": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Label Flow Output",
			"description": "Cross-label dependency flow and transitive blockage cascade analysis with analysis config and usage hints",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":     map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":        map[string]interface{}{"type": "string"},
				"output_format":    map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":          map[string]interface{}{"type": "string"},
				"flow":             crossLabelFlowSchema(),
				"blockage_cascade": blockageCascadeSchema(),
				"analysis_config":  labelHealthConfigSchema(),
				"usage_hints":      map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "flow", "blockage_cascade", "analysis_config", "usage_hints"},
		},
		"robot-label-attention": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Label Attention Output",
			"description": "Attention-ranked labels requiring focus",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":     map[string]interface{}{"type": "string"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"limit":         map[string]interface{}{"type": "integer"},
				"total_labels":  map[string]interface{}{"type": "integer"},
				"labels": map[string]interface{}{
					"type":  "array",
					"items": labelAttentionItemSchema(),
				},
				"usage_hints": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "limit", "total_labels", "labels", "usage_hints"},
		},
		"robot-sprint-list": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Sprint List Output",
			"description": "All configured sprints with the standard robot envelope",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":     map[string]interface{}{"type": "string"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"sprint_count":  map[string]interface{}{"type": "integer"},
				"sprints": map[string]interface{}{
					"type": "array",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"id":               map[string]interface{}{"type": "string"},
							"name":             map[string]interface{}{"type": "string"},
							"start_date":       map[string]interface{}{"type": "string", "format": "date-time"},
							"end_date":         map[string]interface{}{"type": "string", "format": "date-time"},
							"bead_ids":         map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
							"velocity_target":  map[string]interface{}{"type": "number"},
							"created_at":       map[string]interface{}{"type": "string", "format": "date-time"},
							"updated_at":       map[string]interface{}{"type": "string", "format": "date-time"},
							"status":           map[string]interface{}{"type": "string", "enum": []string{"active", "upcoming", "completed", "unscheduled"}},
							"is_active":        map[string]interface{}{"type": "boolean"},
							"total_issues":     map[string]interface{}{"type": "integer"},
							"completed_issues": map[string]interface{}{"type": "integer"},
							"remaining_issues": map[string]interface{}{"type": "integer"},
							"percent_complete": map[string]interface{}{"type": "number"},
							"on_track":         map[string]interface{}{"type": "boolean"},
							"at_risk_count":    map[string]interface{}{"type": "integer"},
						},
						"required": []string{"id", "name", "status", "is_active", "total_issues", "completed_issues", "remaining_issues", "percent_complete", "on_track", "at_risk_count"},
					},
				},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "sprint_count", "sprints"},
		},
		"robot-sprint-show": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Sprint Show Output",
			"description": "A single configured sprint enriched with burndown summary, at-risk items, Graham capacity, scope changes, and per-bead state",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":     map[string]interface{}{"type": "string"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"sprint":        sprintSchema(),
				"status":        map[string]interface{}{"type": "string", "enum": []string{"active", "upcoming", "completed", "unscheduled"}},
				"is_active":     map[string]interface{}{"type": "boolean"},
				"summary": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"total_days":         map[string]interface{}{"type": "integer"},
						"elapsed_days":       map[string]interface{}{"type": "integer"},
						"remaining_days":     map[string]interface{}{"type": "integer"},
						"total_issues":       map[string]interface{}{"type": "integer"},
						"completed_issues":   map[string]interface{}{"type": "integer"},
						"remaining_issues":   map[string]interface{}{"type": "integer"},
						"percent_complete":   map[string]interface{}{"type": "number"},
						"ideal_burn_rate":    map[string]interface{}{"type": "number"},
						"actual_burn_rate":   map[string]interface{}{"type": "number"},
						"projected_complete": map[string]interface{}{"type": "string", "format": "date-time"},
						"on_track":           map[string]interface{}{"type": "boolean"},
					},
				},
				"at_risk": map[string]interface{}{
					"type": []string{"array", "null"},
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"id":        map[string]interface{}{"type": "string"},
							"title":     map[string]interface{}{"type": "string"},
							"status":    map[string]interface{}{"type": "string"},
							"priority":  map[string]interface{}{"type": "integer"},
							"claimable": map[string]interface{}{"type": "boolean"},
							"not_ready": map[string]interface{}{"type": "boolean"},
							"actions":   issueActionsSchema(),
							"signals": map[string]interface{}{
								"type":  "array",
								"items": map[string]interface{}{"type": "string"},
							},
							"since":  map[string]interface{}{"type": "string", "format": "date-time"},
							"detail": map[string]interface{}{"type": "string"},
						},
						"required": []string{"id", "status", "priority", "signals", "since", "detail"},
					},
				},
				"capacity": robotPlanCapacitySchema(),
				"scope_changes": map[string]interface{}{
					"type": "array",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"date":        map[string]interface{}{"type": "string", "format": "date-time"},
							"action":      map[string]interface{}{"type": "string", "enum": []string{"added", "removed"}},
							"issue_id":    map[string]interface{}{"type": "string"},
							"issue_title": map[string]interface{}{"type": "string"},
						},
					},
				},
				"beads": map[string]interface{}{
					"type": "array",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"id":                map[string]interface{}{"type": "string"},
							"title":             map[string]interface{}{"type": "string"},
							"status":            map[string]interface{}{"type": "string"},
							"priority":          map[string]interface{}{"type": "integer"},
							"issue_type":        map[string]interface{}{"type": "string"},
							"assignee":          map[string]interface{}{"type": "string"},
							"estimated_minutes": map[string]interface{}{"type": "integer"},
							"is_blocked":        map[string]interface{}{"type": "boolean"},
							"claimable":         map[string]interface{}{"type": "boolean"},
							"not_ready":         map[string]interface{}{"type": "boolean"},
							"eta_days":          map[string]interface{}{"type": "number"},
							"risk_score":        map[string]interface{}{"type": "number"},
							"actions":           issueActionsSchema(),
						},
					},
				},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "sprint", "status", "is_active", "summary", "at_risk", "beads"},
		},
		"robot-capacity": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Capacity Output",
			"description": "Capacity simulation and dependency-aware completion projection",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":             map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":                map[string]interface{}{"type": "string"},
				"output_format":            map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":                  map[string]interface{}{"type": "string"},
				"agents":                   map[string]interface{}{"type": "integer"},
				"label":                    map[string]interface{}{"type": "string"},
				"open_issue_count":         map[string]interface{}{"type": "integer"},
				"total_minutes":            map[string]interface{}{"type": "integer"},
				"total_days":               map[string]interface{}{"type": "number"},
				"serial_minutes":           map[string]interface{}{"type": "integer"},
				"parallel_minutes":         map[string]interface{}{"type": "integer"},
				"parallelizable_pct":       map[string]interface{}{"type": "number"},
				"estimated_days":           map[string]interface{}{"type": "number"},
				"critical_path_minutes":    map[string]interface{}{"type": "integer"},
				"velocity_minutes_per_day": map[string]interface{}{"type": "number"},
				"graham_min_days":          map[string]interface{}{"type": "number"},
				"graham_max_days":          map[string]interface{}{"type": "number"},
				"critical_path_length":     map[string]interface{}{"type": "integer"},
				"critical_path":            map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"actionable_count":         map[string]interface{}{"type": "integer"},
				"claimable_count":          map[string]interface{}{"type": "integer"},
				"actionable":               map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"bottlenecks":              map[string]interface{}{"type": "array", "items": capacityBottleneckSchema()},
			},
			"required": []string{
				"generated_at", "data_hash", "output_format", "version", "agents",
				"open_issue_count", "total_minutes", "total_days", "serial_minutes",
				"parallel_minutes", "parallelizable_pct", "estimated_days",
				"critical_path_minutes", "velocity_minutes_per_day", "graham_min_days", "graham_max_days",
				"critical_path_length", "critical_path", "actionable_count", "actionable",
			},
		},
		"robot-burndown": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Burndown Output",
			"description": "Sprint burndown data with issue counts, burn rates, daily points, and optional scope changes",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":       map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":          map[string]interface{}{"type": "string"},
				"output_format":      map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":            map[string]interface{}{"type": "string"},
				"sprint_id":          map[string]interface{}{"type": "string"},
				"sprint_name":        map[string]interface{}{"type": "string"},
				"start_date":         map[string]interface{}{"type": "string", "format": "date-time"},
				"end_date":           map[string]interface{}{"type": "string", "format": "date-time"},
				"total_days":         map[string]interface{}{"type": "integer"},
				"elapsed_days":       map[string]interface{}{"type": "integer"},
				"remaining_days":     map[string]interface{}{"type": "integer"},
				"total_issues":       map[string]interface{}{"type": "integer"},
				"completed_issues":   map[string]interface{}{"type": "integer"},
				"remaining_issues":   map[string]interface{}{"type": "integer"},
				"ideal_burn_rate":    map[string]interface{}{"type": "number"},
				"actual_burn_rate":   map[string]interface{}{"type": "number"},
				"projected_complete": map[string]interface{}{"type": "string", "format": "date-time"},
				"on_track":           map[string]interface{}{"type": "boolean"},
				"daily_points": map[string]interface{}{
					"type":  []string{"array", "null"},
					"items": burndownPointSchema(),
				},
				"ideal_line": map[string]interface{}{
					"type":  []string{"array", "null"},
					"items": burndownPointSchema(),
				},
				"scope_changes": map[string]interface{}{
					"type": []string{"array", "null"},
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"date":        map[string]interface{}{"type": "string", "format": "date-time"},
							"issue_id":    map[string]interface{}{"type": "string"},
							"issue_title": map[string]interface{}{"type": "string"},
							"action":      map[string]interface{}{"type": "string", "enum": []string{"added", "removed"}},
						},
					},
				},
				"at_risk": map[string]interface{}{
					"type": []string{"array", "null"},
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"id":        map[string]interface{}{"type": "string"},
							"title":     map[string]interface{}{"type": "string"},
							"status":    map[string]interface{}{"type": "string"},
							"priority":  map[string]interface{}{"type": "integer"},
							"claimable": map[string]interface{}{"type": "boolean"},
							"not_ready": map[string]interface{}{"type": "boolean"},
							"actions":   issueActionsSchema(),
							"signals": map[string]interface{}{
								"type":  "array",
								"items": map[string]interface{}{"type": "string"},
							},
							"since":  map[string]interface{}{"type": "string", "format": "date-time"},
							"detail": map[string]interface{}{"type": "string"},
						},
						"required": []string{"id", "status", "priority", "signals", "since", "detail"},
					},
				},
				"capacity": robotPlanCapacitySchema(),
			},
			"required": []string{
				"generated_at", "data_hash", "output_format", "version",
				"sprint_id", "sprint_name", "start_date", "end_date",
				"total_days", "elapsed_days", "remaining_days",
				"total_issues", "completed_issues", "remaining_issues",
				"ideal_burn_rate", "actual_burn_rate", "on_track",
				"daily_points", "ideal_line", "at_risk",
			},
		},
		"robot-forecast": {
			"$schema":     "https://json-schema.org/draft/2020-12/schema",
			"title":       "Robot Forecast Output",
			"description": "ETA predictions with dependency-aware scheduling",
			"type":        "object",
			"properties": map[string]interface{}{
				"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
				"data_hash":     map[string]interface{}{"type": "string"},
				"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
				"version":       map[string]interface{}{"type": "string"},
				"agents":        map[string]interface{}{"type": "integer"},
				"filters": map[string]interface{}{
					"type":                 "object",
					"additionalProperties": map[string]interface{}{"type": "string"},
				},
				"forecast_count": map[string]interface{}{"type": "integer"},
				"forecasts": map[string]interface{}{
					"type": "array",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"issue_id":                 map[string]interface{}{"type": "string"},
							"status":                   map[string]interface{}{"type": "string"},
							"priority":                 map[string]interface{}{"type": "integer"},
							"claimable":                map[string]interface{}{"type": "boolean"},
							"not_ready":                map[string]interface{}{"type": "boolean"},
							"actions":                  issueActionsSchema(),
							"estimated_minutes":        map[string]interface{}{"type": "integer"},
							"estimated_days":           map[string]interface{}{"type": "number"},
							"eta_date":                 map[string]interface{}{"type": "string", "format": "date-time"},
							"eta_date_low":             map[string]interface{}{"type": "string", "format": "date-time"},
							"eta_date_high":            map[string]interface{}{"type": "string", "format": "date-time"},
							"confidence":               map[string]interface{}{"type": "number"},
							"velocity_minutes_per_day": map[string]interface{}{"type": "number"},
							"agents":                   map[string]interface{}{"type": "integer"},
							"factors":                  map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						},
					},
				},
				"summary": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"total_minutes":            map[string]interface{}{"type": "integer"},
						"total_days":               map[string]interface{}{"type": "number"},
						"critical_path_minutes":    map[string]interface{}{"type": "integer"},
						"critical_path_ids":        map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"velocity_minutes_per_day": map[string]interface{}{"type": "number"},
						"parallelizable_pct":       map[string]interface{}{"type": "number"},
						"graham_min_days":          map[string]interface{}{"type": "number"},
						"graham_max_days":          map[string]interface{}{"type": "number"},
						"estimated_days":           map[string]interface{}{"type": "number"},
						"avg_confidence":           map[string]interface{}{"type": "number"},
						"earliest_eta":             map[string]interface{}{"type": "string", "format": "date-time"},
						"latest_eta":               map[string]interface{}{"type": "string", "format": "date-time"},
					},
				},
			},
			"required": []string{"generated_at", "data_hash", "output_format", "version", "agents", "forecast_count", "forecasts"},
		},
	}
	for name, doc := range robotCommandDocs() {
		if _, ok := commands[name]; !ok {
			commands[name] = genericRobotCommandSchema(name, doc)
		}
	}

	return RobotSchemas{
		SchemaVersion: robotContractVersion,
		GeneratedAt:   now,
		Envelope:      envelope,
		Commands:      commands,
	}
}

func burndownPointSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"date":      map[string]interface{}{"type": "string", "format": "date-time"},
			"remaining": map[string]interface{}{"type": "integer"},
			"completed": map[string]interface{}{"type": "integer"},
		},
		"required": []string{"date", "remaining", "completed"},
	}
}

func robotPlanCapacitySchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"open_count":            map[string]interface{}{"type": "integer"},
			"total_minutes":         map[string]interface{}{"type": "integer"},
			"critical_path_minutes": map[string]interface{}{"type": "integer"},
			"parallelizable_pct":    map[string]interface{}{"type": "number"},
			"days_1_agent":          map[string]interface{}{"type": "number"},
			"days_2_agents_min":     map[string]interface{}{"type": "number"},
			"days_2_agents_max":     map[string]interface{}{"type": "number"},
			"days_4_agents_min":     map[string]interface{}{"type": "number"},
			"days_4_agents_max":     map[string]interface{}{"type": "number"},
			"critical_path_ids":     map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
		},
		"required": []string{
			"open_count", "total_minutes", "critical_path_minutes",
			"parallelizable_pct", "days_1_agent",
			"days_2_agents_min", "days_2_agents_max",
			"days_4_agents_min", "days_4_agents_max",
		},
	}
}

func suggestionSetSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"suggestions": map[string]interface{}{
				"type":  "array",
				"items": suggestionSchema(),
			},
			"generated_at": map[string]interface{}{"type": "string", "format": "date-time"},
			"data_hash":    map[string]interface{}{"type": "string"},
			"stats":        suggestionStatsSchema(),
		},
		"required": []string{"suggestions", "generated_at", "stats"},
	}
}

func issueCommandSchema() map[string]interface{} {
	return map[string]interface{}{
		"type":        "object",
		"description": "Literal argv with an explicit working directory and equivalent POSIX shell command",
		"properties": map[string]interface{}{
			"working_directory": map[string]interface{}{"type": "string", "minLength": 1},
			"argv":              map[string]interface{}{"type": "array", "minItems": 1, "items": map[string]interface{}{"type": "string"}},
			"shell":             map[string]interface{}{"type": "string", "minLength": 1},
		},
		"required": []string{"working_directory", "argv", "shell"},
	}
}

func issueActionsSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"working_directory":  map[string]interface{}{"type": "string"},
			"local_id":           map[string]interface{}{"type": "string"},
			"tracker":            map[string]interface{}{"type": "string", "enum": []string{"br", "bd"}},
			"show":               issueCommandSchema(),
			"claim":              issueCommandSchema(),
			"unavailable_reason": map[string]interface{}{"type": "string"},
		},
	}
}

func crossRepoFlowSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": []string{"object", "null"},
		"properties": map[string]interface{}{
			"repos":                 map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"total_cross_repo_deps": map[string]interface{}{"type": "integer"},
			"bottleneck_repos":      map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"dependencies": map[string]interface{}{
				"type": "array",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"from_repo":   map[string]interface{}{"type": "string"},
						"to_repo":     map[string]interface{}{"type": "string"},
						"issue_count": map[string]interface{}{"type": "integer"},
						"issue_ids":   map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"blocker_ids": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
					},
				},
			},
			"top_handoff_blockers": map[string]interface{}{
				"type": "array",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"issue_id":      map[string]interface{}{"type": "string"},
						"title":         map[string]interface{}{"type": "string"},
						"source_repo":   map[string]interface{}{"type": "string"},
						"blocked_repos": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"blocked_count": map[string]interface{}{"type": "integer"},
						"blocked_ids":   map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"claimable":     map[string]interface{}{"type": "boolean"},
						"not_ready":     map[string]interface{}{"type": "boolean"},
						"actions":       issueActionsSchema(),
					},
				},
			},
		},
	}
}

func suggestionSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"type":           map[string]interface{}{"type": "string"},
			"target_bead":    map[string]interface{}{"type": "string"},
			"related_bead":   map[string]interface{}{"type": "string"},
			"summary":        map[string]interface{}{"type": "string"},
			"reason":         map[string]interface{}{"type": "string"},
			"confidence":     map[string]interface{}{"type": "number"},
			"action_command": map[string]interface{}{"type": "string"},
			"action":         issueCommandSchema(),
			"generated_at":   map[string]interface{}{"type": "string", "format": "date-time"},
			"metadata":       map[string]interface{}{"type": "object", "additionalProperties": true},
		},
		"required": []string{"type", "target_bead", "summary", "reason", "confidence", "generated_at"},
	}
}

func suggestionStatsSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"total":                 map[string]interface{}{"type": "integer"},
			"by_type":               map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "integer"}},
			"by_confidence":         map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "integer"}},
			"high_confidence_count": map[string]interface{}{"type": "integer"},
			"actionable_count":      map[string]interface{}{"type": "integer"},
		},
		"required": []string{"total", "by_type", "by_confidence", "high_confidence_count", "actionable_count"},
	}
}

func labelHealthConfigSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"stale_threshold_days":  map[string]interface{}{"type": "integer"},
			"velocity_weight":       map[string]interface{}{"type": "number"},
			"freshness_weight":      map[string]interface{}{"type": "number"},
			"flow_weight":           map[string]interface{}{"type": "number"},
			"criticality_weight":    map[string]interface{}{"type": "number"},
			"min_issues_for_health": map[string]interface{}{"type": "integer"},
			"include_closed_in_flow": map[string]interface{}{
				"type": "boolean",
			},
		},
	}
}

func labelAnalysisResultSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"generated_at":     map[string]interface{}{"type": "string", "format": "date-time"},
			"total_labels":     map[string]interface{}{"type": "integer"},
			"healthy_count":    map[string]interface{}{"type": "integer"},
			"warning_count":    map[string]interface{}{"type": "integer"},
			"critical_count":   map[string]interface{}{"type": "integer"},
			"labels":           map[string]interface{}{"type": "array"},
			"summaries":        map[string]interface{}{"type": "array"},
			"cross_label_flow": crossLabelFlowSchema(),
			"attention_needed": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
		},
		"required": []string{"generated_at", "total_labels", "healthy_count", "warning_count", "critical_count", "labels", "summaries", "attention_needed"},
	}
}

func crossLabelFlowSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"labels":                 map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"flow_matrix":            map[string]interface{}{"type": "array"},
			"dependencies":           map[string]interface{}{"type": "array"},
			"critical_paths":         map[string]interface{}{"type": "array"},
			"bottleneck_labels":      map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"total_cross_label_deps": map[string]interface{}{"type": "integer"},
		},
		"required": []string{"labels", "flow_matrix", "dependencies", "critical_paths", "bottleneck_labels", "total_cross_label_deps"},
	}
}

func blockageCascadeSchema() map[string]interface{} {
	unblockRec := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"issue_id":       map[string]interface{}{"type": "string"},
			"issue_title":    map[string]interface{}{"type": "string"},
			"label":          map[string]interface{}{"type": "string"},
			"unblocks_count": map[string]interface{}{"type": "integer"},
			"cascade_depth":  map[string]interface{}{"type": "integer"},
			"reason":         map[string]interface{}{"type": "string"},
			"claimable":      map[string]interface{}{"type": "boolean"},
			"not_ready":      map[string]interface{}{"type": "boolean"},
			"actions":        issueActionsSchema(),
		},
		"required": []string{"issue_id", "label", "unblocks_count", "cascade_depth", "reason"},
	}
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
			"total_blocked": map[string]interface{}{"type": "integer"},
			"cascades": map[string]interface{}{
				"type": "array",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"source_label":    map[string]interface{}{"type": "string"},
						"blocked_count":   map[string]interface{}{"type": "integer"},
						"cascade_levels":  map[string]interface{}{"type": "array"},
						"total_impact":    map[string]interface{}{"type": "integer"},
						"affected_labels": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"recommendations": map[string]interface{}{"type": "array", "items": unblockRec},
					},
					"required": []string{"source_label", "blocked_count", "cascade_levels", "total_impact", "affected_labels", "recommendations"},
				},
			},
			"top_unblocks":   map[string]interface{}{"type": "array", "items": unblockRec},
			"critical_chain": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
		},
		"required": []string{"generated_at", "total_blocked", "cascades", "top_unblocks", "critical_chain"},
	}
}

func labelAttentionItemSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"rank":             map[string]interface{}{"type": "integer"},
			"label":            map[string]interface{}{"type": "string"},
			"attention_score":  map[string]interface{}{"type": "number"},
			"normalized_score": map[string]interface{}{"type": "number"},
			"reason":           map[string]interface{}{"type": "string"},
			"open_count":       map[string]interface{}{"type": "integer"},
			"blocked_count":    map[string]interface{}{"type": "integer"},
			"stale_count":      map[string]interface{}{"type": "integer"},
			"pagerank_sum":     map[string]interface{}{"type": "number"},
			"velocity_factor":  map[string]interface{}{"type": "number"},
		},
		"required": []string{"rank", "label", "attention_score", "normalized_score", "reason", "open_count", "blocked_count", "stale_count", "pagerank_sum", "velocity_factor"},
	}
}

func alertSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"type":                      map[string]interface{}{"type": "string"},
			"severity":                  map[string]interface{}{"type": "string", "enum": []string{"critical", "warning", "info"}},
			"message":                   map[string]interface{}{"type": "string"},
			"baseline_value":            map[string]interface{}{"type": "number"},
			"current_value":             map[string]interface{}{"type": "number"},
			"delta":                     map[string]interface{}{"type": "number"},
			"details":                   map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"issue_id":                  map[string]interface{}{"type": "string"},
			"related_issue_id":          map[string]interface{}{"type": "string"},
			"label":                     map[string]interface{}{"type": "string"},
			"labels":                    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"suggested_action":          map[string]interface{}{"type": "string"},
			"action":                    issueCommandSchema(),
			"action_command":            map[string]interface{}{"type": "string"},
			"action_unavailable_reason": map[string]interface{}{"type": "string"},
			"detected_at":               map[string]interface{}{"type": "string", "format": "date-time"},
			"unblocks_count":            map[string]interface{}{"type": "integer"},
			"downstream_priority_sum":   map[string]interface{}{"type": "integer"},
		},
		"required": []string{"type", "severity", "message"},
	}
}

func alertSummarySchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"total":    map[string]interface{}{"type": "integer"},
			"critical": map[string]interface{}{"type": "integer"},
			"warning":  map[string]interface{}{"type": "integer"},
			"info":     map[string]interface{}{"type": "integer"},
		},
		"required": []string{"total", "critical", "warning", "info"},
	}
}

func recipeSummarySchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"name":        map[string]interface{}{"type": "string"},
			"description": map[string]interface{}{"type": "string"},
			"source":      map[string]interface{}{"type": "string", "enum": []string{recipe.SourceBuiltin, recipe.SourceUser, recipe.SourceProject, recipe.SourceProjectFile}},
			"path":        map[string]interface{}{"type": "string", "description": "Defining file for project-file recipes"},
		},
		"required": []string{"name", "description", "source"},
	}
}

func timingMetricSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"name":     map[string]interface{}{"type": "string"},
			"count":    map[string]interface{}{"type": "integer"},
			"total_ms": map[string]interface{}{"type": "number"},
			"avg_ms":   map[string]interface{}{"type": "number"},
			"max_ms":   map[string]interface{}{"type": "number"},
			"min_ms":   map[string]interface{}{"type": "number"},
		},
		"required": []string{"name", "count", "total_ms", "avg_ms", "max_ms"},
	}
}

func cacheMetricSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"name":     map[string]interface{}{"type": "string"},
			"hits":     map[string]interface{}{"type": "integer"},
			"misses":   map[string]interface{}{"type": "integer"},
			"total":    map[string]interface{}{"type": "integer"},
			"hit_rate": map[string]interface{}{"type": "number"},
		},
		"required": []string{"name", "hits", "misses", "total", "hit_rate"},
	}
}

func memoryMetricSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"heap_alloc_mb":   map[string]interface{}{"type": "number"},
			"heap_sys_mb":     map[string]interface{}{"type": "number"},
			"heap_objects_k":  map[string]interface{}{"type": "number"},
			"gc_cycles":       map[string]interface{}{"type": "integer"},
			"gc_pause_ms":     map[string]interface{}{"type": "number"},
			"goroutine_count": map[string]interface{}{"type": "integer"},
		},
		"required": []string{"heap_alloc_mb", "heap_sys_mb", "heap_objects_k", "gc_cycles", "gc_pause_ms", "goroutine_count"},
	}
}

func sprintSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"id":              map[string]interface{}{"type": "string"},
			"name":            map[string]interface{}{"type": "string"},
			"start_date":      map[string]interface{}{"type": "string", "format": "date-time"},
			"end_date":        map[string]interface{}{"type": "string", "format": "date-time"},
			"bead_ids":        map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"velocity_target": map[string]interface{}{"type": "number"},
			"created_at":      map[string]interface{}{"type": "string", "format": "date-time"},
			"updated_at":      map[string]interface{}{"type": "string", "format": "date-time"},
		},
		"required": []string{"id", "name"},
	}
}

func capacityBottleneckSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"id":           map[string]interface{}{"type": "string"},
			"title":        map[string]interface{}{"type": "string"},
			"blocks_count": map[string]interface{}{"type": "integer"},
			"blocks":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"claimable":    map[string]interface{}{"type": "boolean"},
			"not_ready":    map[string]interface{}{"type": "boolean"},
			"actions":      issueActionsSchema(),
		},
		"required": []string{"id", "title", "blocks_count"},
	}
}

func robotCapabilitiesSchema() map[string]interface{} {
	commandProperties := map[string]interface{}{
		"name":                 map[string]interface{}{"type": "string"},
		"flag":                 map[string]interface{}{"type": "string"},
		"description":          map[string]interface{}{"type": "string"},
		"preferred_invocation": map[string]interface{}{"type": "string"},
		"accepted_invocations": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
		"needs_issues":         map[string]interface{}{"type": "boolean"},
		"needs_git":            map[string]interface{}{"type": "boolean"},
		"needs_sprint":         map[string]interface{}{"type": "boolean"},
		"needs_baseline":       map[string]interface{}{"type": "boolean"},
		"mutates_state":        map[string]interface{}{"type": "boolean"},
		"key_fields":           map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
		"params":               map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
	}

	return map[string]interface{}{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"title":       "Robot Capabilities Output",
		"description": "Machine-readable command manifest for agent command discovery.",
		"type":        "object",
		"properties": map[string]interface{}{
			"generated_at":          map[string]interface{}{"type": "string", "format": "date-time"},
			"tool":                  map[string]interface{}{"type": "string"},
			"version":               map[string]interface{}{"type": "string"},
			"contract_version":      map[string]interface{}{"type": "string"},
			"default_robot_command": map[string]interface{}{"type": "string"},
			"output_formats":        map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"commands": map[string]interface{}{
				"type": "array",
				"items": map[string]interface{}{
					"type":                 "object",
					"properties":           commandProperties,
					"required":             []string{"name", "flag", "description", "preferred_invocation", "accepted_invocations", "needs_issues", "needs_git", "needs_sprint", "needs_baseline", "mutates_state"},
					"additionalProperties": true,
				},
			},
			"docs_topics":           map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"schema_command":        map[string]interface{}{"type": "string"},
			"agent_intent_aliases":  map[string]interface{}{"type": "array"},
			"environment_variables": map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "string"}},
			"exit_codes":            map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "string"}},
			"stream_contract":       map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "string"}},
		},
		"required": []string{"generated_at", "tool", "version", "contract_version", "commands", "environment_variables", "exit_codes"},
	}
}

func robotSchemaOutputSchema() map[string]interface{} {
	return map[string]interface{}{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"title":       "Robot Schema Output",
		"description": "JSON Schema definitions for all robot commands, or one command when --schema-command is set",
		"type":        "object",
		"properties": map[string]interface{}{
			"schema_version": map[string]interface{}{"type": "string"},
			"generated_at":   map[string]interface{}{"type": "string", "format": "date-time"},
			"envelope":       map[string]interface{}{"type": "object"},
			"commands": map[string]interface{}{
				"type":                 "object",
				"additionalProperties": map[string]interface{}{"type": "object"},
			},
			"command": map[string]interface{}{"type": "string"},
			"schema":  map[string]interface{}{"type": "object"},
		},
		"required": []string{"schema_version", "generated_at"},
		"oneOf": []map[string]interface{}{
			{"required": []string{"schema_version", "generated_at", "envelope", "commands"}},
			{"required": []string{"schema_version", "generated_at", "command", "schema"}},
		},
		"additionalProperties": false,
	}
}

func robotDocsOutputSchema() map[string]interface{} {
	stringMapSchema := map[string]interface{}{
		"type":                 "object",
		"additionalProperties": map[string]interface{}{"type": "string"},
	}

	return map[string]interface{}{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"title":       "Robot Docs Output",
		"description": "Machine-readable documentation for one robot docs topic, or an unknown-topic diagnostic",
		"type":        "object",
		"properties": map[string]interface{}{
			"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
			"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
			"version":       map[string]interface{}{"type": "string"},
			"topic":         map[string]interface{}{"type": "string"},
			"guide":         map[string]interface{}{"type": "object"},
			"commands": map[string]interface{}{
				"type":                 "object",
				"additionalProperties": map[string]interface{}{"type": "object"},
			},
			"examples": map[string]interface{}{
				"type":  "array",
				"items": map[string]interface{}{"type": "object"},
			},
			"environment_variables": stringMapSchema,
			"exit_codes":            stringMapSchema,
			"error":                 map[string]interface{}{"type": "string"},
			"available_topics": map[string]interface{}{
				"type":  "array",
				"items": map[string]interface{}{"type": "string"},
			},
			"did_you_mean":     map[string]interface{}{"type": "string"},
			"suggested_action": map[string]interface{}{"type": "string"},
		},
		"required":             []string{"generated_at", "output_format", "version", "topic"},
		"additionalProperties": false,
	}
}

func robotHelpOutputSchema() map[string]interface{} {
	return map[string]interface{}{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"title":       "Robot Help Output",
		"description": "Machine-readable guide output emitted by the agent-friendly `bv robot-help --json` invocation",
		"type":        "object",
		"properties": map[string]interface{}{
			"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
			"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
			"version":       map[string]interface{}{"type": "string"},
			"topic":         map[string]interface{}{"type": "string", "const": "guide"},
			"guide":         map[string]interface{}{"type": "object"},
		},
		"required":             []string{"generated_at", "output_format", "version", "topic", "guide"},
		"additionalProperties": false,
	}
}

func robotSearchOutputSchema() map[string]interface{} {
	return map[string]interface{}{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"title":       "Robot Search Output",
		"description": "Semantic or hybrid issue search results with index metadata and usage hints",
		"type":        "object",
		"properties": map[string]interface{}{
			"index_data_hash": map[string]interface{}{"type": "string", "description": "Hash of the complete indexed issue corpus before candidate filters"},
			"candidate_hash":  map[string]interface{}{"type": "string", "description": "Hash of issues eligible for this search before score filtering"},
			"ranking_hash":    map[string]interface{}{"type": "string", "description": "Hash of corpus, candidates, scope, query, and effective ranking configuration"},
			"ranking_time":    map[string]interface{}{"type": "string", "format": "date-time", "description": "Pinned reference time used by hybrid recency scoring"},
			"min_score":       map[string]interface{}{"type": "number", "minimum": -1, "maximum": 1, "description": "Inclusive minimum raw text similarity, before lexical boost or hybrid ranking"},
			"generated_at":    map[string]interface{}{"type": "string", "format": "date-time"},
			"data_hash":       map[string]interface{}{"type": "string"},
			"output_format":   map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
			"version":         map[string]interface{}{"type": "string"},
			"query":           map[string]interface{}{"type": "string"},
			"provider":        map[string]interface{}{"type": "string"},
			"model":           map[string]interface{}{"type": "string"},
			"dim":             map[string]interface{}{"type": "integer"},
			"index_path":      map[string]interface{}{"type": "string"},
			"index":           map[string]interface{}{"type": "object"},
			"loaded":          map[string]interface{}{"type": "boolean"},
			"limit":           map[string]interface{}{"type": "integer"},
			"mode":            map[string]interface{}{"type": "string", "enum": []string{"text", "hybrid"}},
			"preset":          map[string]interface{}{"type": "string"},
			"weights":         map[string]interface{}{"type": "object"},
			"results": map[string]interface{}{
				"type": "array",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"issue_id":         map[string]interface{}{"type": "string"},
						"score":            map[string]interface{}{"type": "number"},
						"text_score":       map[string]interface{}{"type": "number"},
						"title":            map[string]interface{}{"type": "string"},
						"status":           map[string]interface{}{"type": "string"},
						"priority":         map[string]interface{}{"type": "integer"},
						"issue_type":       map[string]interface{}{"type": "string"},
						"labels":           map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						"assignee":         map[string]interface{}{"type": "string"},
						"source_repo":      map[string]interface{}{"type": "string"},
						"is_actionable":    map[string]interface{}{"type": "boolean"},
						"claimable":        map[string]interface{}{"type": "boolean"},
						"not_ready":        map[string]interface{}{"type": "boolean"},
						"actions":          map[string]interface{}{"type": "object"},
						"component_scores": map[string]interface{}{"type": "object"},
					},
				},
			},
			"usage_hints": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
		},
		"required": []string{"generated_at", "data_hash", "output_format", "version", "index_data_hash", "candidate_hash", "ranking_hash", "query", "provider", "dim", "index_path", "index", "loaded", "limit", "mode", "results"},
	}
}

func robotCorrelationStatsOutputSchema() map[string]interface{} {
	return map[string]interface{}{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"title":       "Robot Correlation Stats Output",
		"description": "Summary counts and confidence aggregates for saved correlation feedback",
		"type":        "object",
		"properties": map[string]interface{}{
			"generated_at":     map[string]interface{}{"type": "string", "format": "date-time"},
			"output_format":    map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
			"version":          map[string]interface{}{"type": "string"},
			"source_path":      map[string]interface{}{"type": "string"},
			"source_kind":      map[string]interface{}{"type": "string"},
			"as_of":            map[string]interface{}{"type": "string"},
			"as_of_commit":     map[string]interface{}{"type": "string"},
			"scope":            map[string]interface{}{"type": "object"},
			"load_stats":       map[string]interface{}{"type": "object"},
			"source_authority": map[string]interface{}{"type": "object"},
			"authority_hash":   map[string]interface{}{"type": "string"},
			"scope_hash":       map[string]interface{}{"type": "string"},
			"total_feedback":   map[string]interface{}{"type": "integer"},
			"confirmed":        map[string]interface{}{"type": "integer"},
			"rejected":         map[string]interface{}{"type": "integer"},
			"ignored":          map[string]interface{}{"type": "integer"},
			"accuracy_rate":    map[string]interface{}{"type": "number"},
			"avg_confirm_conf": map[string]interface{}{"type": "number"},
			"avg_reject_conf":  map[string]interface{}{"type": "number"},
		},
		"required": []string{
			"generated_at", "output_format", "version", "total_feedback", "confirmed",
			"rejected", "ignored", "accuracy_rate", "avg_confirm_conf", "avg_reject_conf",
		},
	}
}

func robotExplainCorrelationOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot Explain Correlation Output", "Detailed explanation for why a commit is linked to a bead", map[string]interface{}{
		"commit_sha":     map[string]interface{}{"type": "string"},
		"bead_id":        map[string]interface{}{"type": "string"},
		"confidence":     map[string]interface{}{"type": "number"},
		"level":          map[string]interface{}{"type": "string"},
		"method":         map[string]interface{}{"type": "string"},
		"summary":        map[string]interface{}{"type": "string"},
		"signals":        map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "object"}},
		"recommendation": map[string]interface{}{"type": "string"},
		"feedback":       map[string]interface{}{"type": "object"},
	}, []string{"generated_at", "data_hash", "output_format", "version", "commit_sha", "bead_id", "confidence", "method"})
}

func robotCorrelationFeedbackOutputSchema(title, description string, statusEnum ...string) map[string]interface{} {
	if len(statusEnum) == 0 {
		statusEnum = []string{"confirmed", "rejected", "ignored"}
	}
	return robotFileCommandOutputSchema(title, description, map[string]interface{}{
		"status":    map[string]interface{}{"type": "string", "enum": statusEnum},
		"commit":    map[string]interface{}{"type": "string"},
		"bead":      map[string]interface{}{"type": "string"},
		"by":        map[string]interface{}{"type": "string"},
		"reason":    map[string]interface{}{"type": "string"},
		"orig_conf": map[string]interface{}{"type": "number"},
	}, []string{"generated_at", "data_hash", "output_format", "version", "status", "commit", "bead", "by", "orig_conf"})
}

func robotOrphansOutputSchema() map[string]interface{} {
	return map[string]interface{}{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"title":       "Robot Orphans Output",
		"description": "Orphan commit candidates that should be linked to beads",
		"type":        "object",
		"properties": map[string]interface{}{
			"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
			"data_hash":     map[string]interface{}{"type": "string"},
			"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
			"version":       map[string]interface{}{"type": "string"},
			"git_range":     map[string]interface{}{"type": "string"},
			"window":        map[string]interface{}{"type": []string{"object", "null"}},
			"stats":         robotOrphanStatsSchema(),
			"candidates":    map[string]interface{}{"type": "array", "items": robotOrphanCandidateSchema()},
			"by_bead": map[string]interface{}{
				"type": "object",
				"additionalProperties": map[string]interface{}{
					"type":  "array",
					"items": map[string]interface{}{"type": "string"},
				},
			},
			"usage_hints": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
		},
		"required": []string{"generated_at", "data_hash", "output_format", "version", "git_range", "stats", "candidates"},
	}
}

func robotOrphanStatsSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"total_commits":       map[string]interface{}{"type": "integer"},
			"beads_only_commits":  map[string]interface{}{"type": "integer"},
			"correlated_count":    map[string]interface{}{"type": "integer"},
			"orphan_count":        map[string]interface{}{"type": "integer"},
			"candidate_count":     map[string]interface{}{"type": "integer"},
			"orphan_ratio":        map[string]interface{}{"type": "number"},
			"avg_suspicion_score": map[string]interface{}{"type": "number"},
		},
	}
}

func robotOrphanCandidateSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"sha":             map[string]interface{}{"type": "string"},
			"short_sha":       map[string]interface{}{"type": "string"},
			"message":         map[string]interface{}{"type": "string"},
			"author":          map[string]interface{}{"type": "string"},
			"author_email":    map[string]interface{}{"type": "string"},
			"timestamp":       map[string]interface{}{"type": "string", "format": "date-time"},
			"files":           robotNullableArraySchema(map[string]interface{}{"type": "string"}),
			"suspicion_score": map[string]interface{}{"type": "integer"},
			"probable_beads":  map[string]interface{}{"type": "array", "items": robotProbableBeadSchema()},
			"signals":         map[string]interface{}{"type": "array", "items": robotOrphanSignalSchema()},
		},
	}
}

func robotProbableBeadSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"bead_id":         map[string]interface{}{"type": "string"},
			"bead_title":      map[string]interface{}{"type": "string"},
			"bead_status":     map[string]interface{}{"type": "string"},
			"confidence":      map[string]interface{}{"type": "integer"},
			"reasons":         map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"confirm_command": map[string]interface{}{"type": "string"},
		},
	}
}

func robotOrphanSignalSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"signal":  map[string]interface{}{"type": "string"},
			"details": map[string]interface{}{"type": "string"},
			"weight":  map[string]interface{}{"type": "integer"},
		},
	}
}

func robotFileBeadsOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot File Beads Output", "Beads that touched a specific file path", map[string]interface{}{
		"file_path":    map[string]interface{}{"type": "string"},
		"total_beads":  map[string]interface{}{"type": "integer"},
		"open_beads":   robotNullableArraySchema(robotBeadReferenceSchema()),
		"closed_beads": robotNullableArraySchema(robotBeadReferenceSchema()),
	}, []string{"generated_at", "data_hash", "output_format", "version", "file_path", "total_beads", "open_beads", "closed_beads"})
}

func robotCommitOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot Commit Output", "Beads correlated with a specific git commit SHA or revision", map[string]interface{}{
		"commit_sha":   map[string]interface{}{"type": "string"},
		"short_sha":    map[string]interface{}{"type": "string"},
		"message":      map[string]interface{}{"type": "string"},
		"author":       map[string]interface{}{"type": "string"},
		"author_email": map[string]interface{}{"type": "string"},
		"timestamp":    map[string]interface{}{"type": "string", "format": "date-time"},
		"related_beads": robotNullableArraySchema(map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"bead_id":        map[string]interface{}{"type": "string"},
				"bead_title":     map[string]interface{}{"type": "string"},
				"bead_status":    map[string]interface{}{"type": "string"},
				"claimable":      map[string]interface{}{"type": "boolean"},
				"not_ready":      map[string]interface{}{"type": "boolean"},
				"actions":        issueActionsSchema(),
				"method":         map[string]interface{}{"type": "string"},
				"confidence":     map[string]interface{}{"type": "number"},
				"reason":         map[string]interface{}{"type": "string"},
				"reject_command": map[string]interface{}{"type": "string"},
				"ignore_command": map[string]interface{}{"type": "string"},
			},
			"required": []string{"bead_id", "bead_title", "bead_status", "method", "confidence", "reason"},
		}),
		"is_orphan":          map[string]interface{}{"type": "boolean"},
		"beads_only":         map[string]interface{}{"type": "boolean"},
		"filtered_out_count": map[string]interface{}{"type": "integer"},
		"orphan_candidate": map[string]interface{}{
			"anyOf": []map[string]interface{}{
				robotOrphanCandidateSchema(),
				{"type": "null"},
			},
		},
		"orphan_candidates": robotNullableArraySchema(robotProbableBeadSchema()),
	}, []string{"generated_at", "data_hash", "output_format", "version", "commit_sha", "short_sha", "message", "author", "author_email", "timestamp", "related_beads", "is_orphan"})
}

func robotFileHotspotsOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot File Hotspots Output", "Files touched by the most beads", map[string]interface{}{
		"hotspots": robotNullableArraySchema(robotFileHotspotSchema()),
		"stats":    robotFileIndexStatsSchema(),
	}, []string{"generated_at", "data_hash", "output_format", "version", "hotspots", "stats"})
}

func robotFileRelationsOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot File Relations Output", "Files that frequently co-change with a given file", map[string]interface{}{
		"file_path":     map[string]interface{}{"type": "string"},
		"total_commits": map[string]interface{}{"type": "integer"},
		"threshold":     map[string]interface{}{"type": "number"},
		"related_files": robotNullableArraySchema(robotCoChangeEntrySchema()),
	}, []string{"generated_at", "data_hash", "output_format", "version", "file_path", "total_commits", "threshold", "related_files"})
}

func robotImpactOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot Impact Output", "Bead impact analysis for files that may be modified", map[string]interface{}{
		"files":          robotNullableArraySchema(map[string]interface{}{"type": "string"}),
		"risk_level":     map[string]interface{}{"type": "string"},
		"risk_score":     map[string]interface{}{"type": "number"},
		"summary":        map[string]interface{}{"type": "string"},
		"warnings":       robotNullableArraySchema(map[string]interface{}{"type": "string"}),
		"affected_beads": robotNullableArraySchema(robotAffectedBeadSchema()),
	}, []string{"generated_at", "data_hash", "output_format", "version", "files", "risk_level", "risk_score", "summary", "warnings", "affected_beads"})
}

func robotRelatedOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot Related Output", "Beads related to a specific bead ID", map[string]interface{}{
		"target_bead_id":     map[string]interface{}{"type": "string"},
		"target_title":       map[string]interface{}{"type": "string"},
		"file_overlap":       map[string]interface{}{"type": "array", "items": robotRelatedWorkBeadSchema()},
		"commit_overlap":     map[string]interface{}{"type": "array", "items": robotRelatedWorkBeadSchema()},
		"dependency_cluster": map[string]interface{}{"type": "array", "items": robotRelatedWorkBeadSchema()},
		"concurrent":         map[string]interface{}{"type": "array", "items": robotRelatedWorkBeadSchema()},
		"total_related":      map[string]interface{}{"type": "integer"},
	}, []string{"generated_at", "data_hash", "output_format", "version", "target_bead_id", "target_title", "file_overlap", "commit_overlap", "dependency_cluster", "concurrent", "total_related"})
}

func robotRelatedWorkBeadSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"bead_id":        map[string]interface{}{"type": "string"},
			"title":          map[string]interface{}{"type": "string"},
			"status":         map[string]interface{}{"type": "string"},
			"claimable":      map[string]interface{}{"type": "boolean"},
			"not_ready":      map[string]interface{}{"type": "boolean"},
			"actions":        issueActionsSchema(),
			"relation_type":  map[string]interface{}{"type": "string"},
			"relevance":      map[string]interface{}{"type": "integer"},
			"reason":         map[string]interface{}{"type": "string"},
			"shared_files":   robotNullableArraySchema(map[string]interface{}{"type": "string"}),
			"shared_commits": robotNullableArraySchema(map[string]interface{}{"type": "string"}),
		},
	}
}

func robotBlockerChainOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot Blocker Chain Output", "Full blocker chain analysis for an issue", map[string]interface{}{
		"result": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"target_id":     map[string]interface{}{"type": "string"},
				"target_title":  map[string]interface{}{"type": "string"},
				"is_blocked":    map[string]interface{}{"type": "boolean"},
				"chain_length":  map[string]interface{}{"type": "integer"},
				"root_blockers": map[string]interface{}{"type": "array", "items": robotBlockerChainEntrySchema()},
				"chain":         map[string]interface{}{"type": "array", "items": robotBlockerChainEntrySchema()},
				"has_cycle":     map[string]interface{}{"type": "boolean"},
				"cycle_ids":     robotNullableArraySchema(map[string]interface{}{"type": "string"}),
			},
		},
	}, []string{"generated_at", "data_hash", "output_format", "version", "result"})
}

func robotBlockerChainEntrySchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"id":           map[string]interface{}{"type": "string"},
			"title":        map[string]interface{}{"type": "string"},
			"status":       map[string]interface{}{"type": "string"},
			"priority":     map[string]interface{}{"type": "integer"},
			"depth":        map[string]interface{}{"type": "integer"},
			"is_root":      map[string]interface{}{"type": "boolean"},
			"actionable":   map[string]interface{}{"type": "boolean"},
			"claimable":    map[string]interface{}{"type": "boolean"},
			"not_ready":    map[string]interface{}{"type": "boolean"},
			"blocks_count": map[string]interface{}{"type": "integer"},
			"actions":      issueActionsSchema(),
		},
	}
}

func robotWhatIfOutputSchema() map[string]interface{} {
	schema := robotFileCommandOutputSchema("Robot What-If Output", "Simulated downstream unblock impact of completing one or more comma-separated issues", map[string]interface{}{
		"result": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"issue_id":  map[string]interface{}{"type": "string"},
				"title":     map[string]interface{}{"type": "string"},
				"status":    map[string]interface{}{"type": "string"},
				"priority":  map[string]interface{}{"type": "integer"},
				"claimable": map[string]interface{}{"type": "boolean"},
				"not_ready": map[string]interface{}{"type": "boolean"},
				"actions":   issueActionsSchema(),
				"delta":     whatIfDeltaSchema(),
			},
			"required": []string{"issue_id", "title", "status", "priority", "delta"},
		},
		"batch_result": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"issue_ids": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"issues": map[string]interface{}{
					"type": "array",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"issue_id":       map[string]interface{}{"type": "string"},
							"title":          map[string]interface{}{"type": "string"},
							"status":         map[string]interface{}{"type": "string"},
							"priority":       map[string]interface{}{"type": "integer"},
							"already_closed": map[string]interface{}{"type": "boolean"},
							"claimable":      map[string]interface{}{"type": "boolean"},
							"not_ready":      map[string]interface{}{"type": "boolean"},
							"actions":        issueActionsSchema(),
						},
					},
				},
				"missing_ids":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"active_count":      map[string]interface{}{"type": "integer"},
				"synergy_unblocks":  map[string]interface{}{"type": "integer"},
				"synergy_issue_ids": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"delta":             whatIfDeltaSchema(),
			},
			"required": []string{"issue_ids", "issues", "active_count", "synergy_unblocks", "delta"},
		},
		"usage_hints": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
	}, []string{"generated_at", "data_hash", "output_format", "version"})
	schema["anyOf"] = []map[string]interface{}{
		{"required": []string{"result"}},
		{"required": []string{"batch_result"}},
	}
	return schema
}

func robotCheckDepOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot Check Dep Output", "Pre-flight cycle, readiness, and cross-repo validation for proposed blocking dependencies", map[string]interface{}{
		"all_safe":      map[string]interface{}{"type": "boolean"},
		"checked_count": map[string]interface{}{"type": "integer"},
		"cycle_count":   map[string]interface{}{"type": "integer"},
		"results": map[string]interface{}{
			"type": "array",
			"items": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"operation":              map[string]interface{}{"type": "string", "enum": []string{"add", "remove"}},
					"from_id":                map[string]interface{}{"type": "string"},
					"to_id":                  map[string]interface{}{"type": "string"},
					"can_add":                map[string]interface{}{"type": "boolean"},
					"can_remove":             map[string]interface{}{"type": "boolean"},
					"exists":                 map[string]interface{}{"type": "boolean"},
					"already_exists":         map[string]interface{}{"type": "boolean"},
					"would_cycle":            map[string]interface{}{"type": "boolean"},
					"cycle_path":             map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
					"cycles_before":          map[string]interface{}{"type": "integer"},
					"cycles_after":           map[string]interface{}{"type": "integer"},
					"cycles_broken":          map[string]interface{}{"type": "integer"},
					"would_break_all_cycles": map[string]interface{}{"type": "boolean"},
					"cycles_truncated":       map[string]interface{}{"type": "boolean"},
					"newly_unblocked":        map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
					"would_block_actionable": map[string]interface{}{"type": "boolean"},
					"cross_repo":             map[string]interface{}{"type": "boolean"},
					"missing_ids":            map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
					"warning":                map[string]interface{}{"type": "string"},
					"command":                map[string]interface{}{"type": "string"},
				},
				"required": []string{"from_id", "to_id", "can_add", "already_exists", "would_cycle", "would_block_actionable", "cross_repo"},
			},
		},
	}, []string{"generated_at", "data_hash", "output_format", "version", "all_safe", "checked_count", "cycle_count", "results"})
}

func robotCassOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot Cass Output", "Correlated coding-agent sessions (cass) for a bead", map[string]interface{}{
		"bead_id":     map[string]interface{}{"type": "string"},
		"bead_title":  map[string]interface{}{"type": "string"},
		"cass_status": map[string]interface{}{"type": "string", "enum": []string{"healthy", "needs_indexing", "not_installed", "unknown"}},
		"available":   map[string]interface{}{"type": "boolean"},
		"strategy":    map[string]interface{}{"type": "string"},
		"keywords":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
		"total_found": map[string]interface{}{"type": "integer"},
		"timed_out":   map[string]interface{}{"type": "boolean"},
		"diagnostic":  map[string]interface{}{"type": "string"},
		"sessions": map[string]interface{}{
			"type": "array",
			"items": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"source_path":    map[string]interface{}{"type": "string"},
					"line_number":    map[string]interface{}{"type": "integer"},
					"agent":          map[string]interface{}{"type": "string"},
					"title":          map[string]interface{}{"type": "string"},
					"snippet":        map[string]interface{}{"type": "string"},
					"timestamp":      map[string]interface{}{"type": "string"},
					"workspace":      map[string]interface{}{"type": "string"},
					"match_type":     map[string]interface{}{"type": "string"},
					"base_score":     map[string]interface{}{"type": "number"},
					"final_score":    map[string]interface{}{"type": "number"},
					"strategy":       map[string]interface{}{"type": "string"},
					"keywords":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
					"view_command":   map[string]interface{}{"type": "string"},
					"expand_command": map[string]interface{}{"type": "string"},
				},
				"required": []string{"source_path", "line_number", "agent", "title", "snippet", "timestamp", "base_score", "final_score", "strategy"},
			},
		},
		"usage_hints": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
	}, []string{"generated_at", "data_hash", "output_format", "version", "bead_id", "bead_title", "cass_status", "available", "strategy", "keywords", "total_found", "timed_out", "sessions", "usage_hints"})
}

func whatIfDeltaSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"direct_unblocks":      map[string]interface{}{"type": "integer"},
			"transitive_unblocks":  map[string]interface{}{"type": "integer"},
			"blocked_reduction":    map[string]interface{}{"type": "integer"},
			"depth_reduction":      map[string]interface{}{"type": "number"},
			"estimated_days_saved": map[string]interface{}{"type": "number"},
			"unblocked_issue_ids":  robotNullableArraySchema(map[string]interface{}{"type": "string"}),
			"parallelization_gain": map[string]interface{}{"type": []string{"integer", "null"}},
			"explanation":          map[string]interface{}{"type": "string"},
		},
		"required": []string{"direct_unblocks", "transitive_unblocks", "blocked_reduction", "depth_reduction", "explanation"},
	}
}

func robotImpactNetworkOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot Impact Network Output", "Impact network graph for all beads or one bead subnetwork", map[string]interface{}{
		"bead_id":       map[string]interface{}{"type": "string"},
		"depth":         map[string]interface{}{"type": "integer"},
		"network":       robotImpactNetworkSchema(),
		"stats":         robotNetworkStatsSchema(),
		"top_clusters":  robotNullableArraySchema(robotBeadClusterSchema()),
		"top_connected": robotNullableArraySchema(robotNetworkNodeSchema()),
	}, []string{"generated_at", "data_hash", "output_format", "version", "depth", "network", "stats"})
}

func robotImpactNetworkSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"generated_at": map[string]interface{}{"type": "string", "format": "date-time"},
			"data_hash":    map[string]interface{}{"type": "string"},
			"nodes": map[string]interface{}{
				"type":                 "object",
				"additionalProperties": robotNetworkNodeSchema(),
			},
			"edges":    robotNullableArraySchema(robotNetworkEdgeSchema()),
			"clusters": robotNullableArraySchema(robotBeadClusterSchema()),
			"stats":    robotNetworkStatsSchema(),
		},
	}
}

func robotNetworkNodeSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"bead_id":       map[string]interface{}{"type": "string"},
			"title":         map[string]interface{}{"type": "string"},
			"status":        map[string]interface{}{"type": "string"},
			"priority":      map[string]interface{}{"type": "integer"},
			"claimable":     map[string]interface{}{"type": "boolean"},
			"not_ready":     map[string]interface{}{"type": "boolean"},
			"actions":       issueActionsSchema(),
			"last_activity": map[string]interface{}{"type": "string", "format": "date-time"},
			"degree":        map[string]interface{}{"type": "integer"},
			"cluster_id":    map[string]interface{}{"type": "integer"},
			"commit_count":  map[string]interface{}{"type": "integer"},
			"file_count":    map[string]interface{}{"type": "integer"},
			"connectivity":  map[string]interface{}{"type": "number"},
		},
	}
}

func robotNetworkEdgeSchema() map[string]interface{} {
	return map[string]interface{}{
		"type":                 "object",
		"additionalProperties": true,
	}
}

func robotBeadClusterSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"cluster_id":            map[string]interface{}{"type": "integer"},
			"bead_ids":              map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"label":                 map[string]interface{}{"type": "string"},
			"internal_edges":        map[string]interface{}{"type": "integer"},
			"external_edges":        map[string]interface{}{"type": "integer"},
			"internal_connectivity": map[string]interface{}{"type": "number"},
			"central_bead":          map[string]interface{}{"type": "string"},
			"shared_files":          map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
			"total_commits":         map[string]interface{}{"type": "integer"},
		},
	}
}

func robotNetworkStatsSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"total_nodes":     map[string]interface{}{"type": "integer"},
			"total_edges":     map[string]interface{}{"type": "integer"},
			"cluster_count":   map[string]interface{}{"type": "integer"},
			"avg_degree":      map[string]interface{}{"type": "number"},
			"max_degree":      map[string]interface{}{"type": "integer"},
			"density":         map[string]interface{}{"type": "number"},
			"isolated_nodes":  map[string]interface{}{"type": "integer"},
			"largest_cluster": map[string]interface{}{"type": "integer"},
			"bulk_commits_skipped": map[string]interface{}{
				"type":        "integer",
				"description": "Commits correlated with more than 64 beads, which add no shared-commit or shared-file edges; omitted when zero",
			},
		},
	}
}

func robotCausalityOutputSchema() map[string]interface{} {
	return robotFileCommandOutputSchema("Robot Causality Output", "Causal chain analysis for a bead", map[string]interface{}{
		"chain":    robotCausalChainSchema(),
		"insights": robotCausalInsightsSchema(),
	}, []string{"generated_at", "data_hash", "output_format", "version", "chain", "insights"})
}

func robotCausalChainSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"bead_id":         map[string]interface{}{"type": "string"},
			"title":           map[string]interface{}{"type": "string"},
			"status":          map[string]interface{}{"type": "string"},
			"claimable":       map[string]interface{}{"type": "boolean"},
			"not_ready":       map[string]interface{}{"type": "boolean"},
			"actions":         issueActionsSchema(),
			"events":          map[string]interface{}{"type": "array", "items": robotCausalEventSchema()},
			"edge_count":      map[string]interface{}{"type": "integer"},
			"start_time":      map[string]interface{}{"type": "string", "format": "date-time"},
			"end_time":        map[string]interface{}{"type": "string", "format": "date-time"},
			"total_time":      map[string]interface{}{"type": []string{"integer", "null"}},
			"is_complete":     map[string]interface{}{"type": "boolean"},
			"duration_known":  map[string]interface{}{"type": "boolean"},
			"time_basis":      map[string]interface{}{"type": "string"},
			"related_commits": robotNullableArraySchema(map[string]interface{}{"type": "object"}),
			"links": robotNullableArraySchema(map[string]interface{}{
				"type": "object", "required": []string{"from", "to", "kind", "evidence", "duration"},
				"properties": map[string]interface{}{
					"from": map[string]interface{}{"type": "integer"}, "to": map[string]interface{}{"type": "integer"},
					"kind":     map[string]interface{}{"type": "string", "enum": []string{"dependency_transition", "observed_wait", "ongoing_wait"}},
					"evidence": map[string]interface{}{"type": "string"}, "duration": map[string]interface{}{"type": "integer", "minimum": 0},
				},
			}),
		},
	}
}

func robotCausalEventSchema() map[string]interface{} {
	state := map[string]interface{}{"type": []string{"object", "null"}, "properties": map[string]interface{}{
		"id": map[string]interface{}{"type": "string"}, "title": map[string]interface{}{"type": "string"}, "status": map[string]interface{}{"type": "string"},
		"dependencies": robotNullableArraySchema(map[string]interface{}{"type": "object", "properties": map[string]interface{}{"depends_on_id": map[string]interface{}{"type": "string"}, "type": map[string]interface{}{"type": "string"}}}),
	}}
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"id":                  map[string]interface{}{"type": "integer"},
			"type":                map[string]interface{}{"type": "string"},
			"timestamp":           map[string]interface{}{"type": "string", "format": "date-time"},
			"description":         map[string]interface{}{"type": "string"},
			"commit_sha":          map[string]interface{}{"type": "string"},
			"blocker_id":          map[string]interface{}{"type": "string"},
			"caused_by_id":        map[string]interface{}{"type": "integer"},
			"enables_ids":         robotNullableArraySchema(map[string]interface{}{"type": "integer"}),
			"duration_next":       map[string]interface{}{"type": "integer"},
			"source_bead_id":      map[string]interface{}{"type": "string"},
			"transition_observed": map[string]interface{}{"type": "boolean"},
			"committed_at":        map[string]interface{}{"type": "string", "format": "date-time"},
			"before":              state,
			"after":               state,
		},
	}
}

func robotCausalInsightsSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"total_duration":               map[string]interface{}{"type": []string{"integer", "null"}},
			"blocked_duration":             map[string]interface{}{"type": []string{"integer", "null"}},
			"active_duration":              map[string]interface{}{"type": []string{"integer", "null"}},
			"blocked_percentage":           map[string]interface{}{"type": []string{"number", "null"}},
			"blocked_periods":              robotNullableArraySchema(robotBlockedPeriodSchema()),
			"critical_path":                robotNullableArraySchema(map[string]interface{}{"type": "integer"}),
			"critical_path_desc":           map[string]interface{}{"type": "string"},
			"commit_count":                 map[string]interface{}{"type": "integer"},
			"avg_time_between":             map[string]interface{}{"type": []string{"integer", "null"}},
			"longest_gap":                  map[string]interface{}{"type": []string{"integer", "null"}},
			"longest_gap_desc":             map[string]interface{}{"type": "string"},
			"estimated_without":            map[string]interface{}{"type": "null"},
			"summary":                      map[string]interface{}{"type": "string"},
			"recommendations":              robotNullableArraySchema(map[string]interface{}{"type": "string"}),
			"coverage":                     map[string]interface{}{"type": "string", "enum": []string{"complete", "partial", "inconsistent", "unavailable"}},
			"limitations":                  robotNullableArraySchema(map[string]interface{}{"type": "string"}),
			"duration_known":               map[string]interface{}{"type": "boolean"},
			"blocked_duration_known":       map[string]interface{}{"type": "boolean"},
			"explicit_duration_known":      map[string]interface{}{"type": "boolean"},
			"dependency_duration_known":    map[string]interface{}{"type": "boolean"},
			"explicit_blocked_duration":    map[string]interface{}{"type": []string{"integer", "null"}},
			"dependency_wait_duration":     map[string]interface{}{"type": []string{"integer", "null"}},
			"explicit_blocked_periods":     robotNullableArraySchema(robotBlockedPeriodSchema()),
			"dependency_wait_periods":      robotNullableArraySchema(robotBlockedPeriodSchema()),
			"critical_path_duration":       map[string]interface{}{"type": []string{"integer", "null"}, "minimum": 0},
			"critical_path_duration_known": map[string]interface{}{"type": "boolean"},
		},
	}
}

func robotBlockedPeriodSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"start_time":     map[string]interface{}{"type": "string", "format": "date-time"},
			"end_time":       map[string]interface{}{"type": "string", "format": "date-time"},
			"duration":       map[string]interface{}{"type": "integer"},
			"blocker_id":     map[string]interface{}{"type": "string"},
			"blocker_ids":    robotNullableArraySchema(map[string]interface{}{"type": "string"}),
			"kind":           map[string]interface{}{"type": "string", "enum": []string{"union", "explicit_status", "dependency"}},
			"ongoing":        map[string]interface{}{"type": "boolean"},
			"start_observed": map[string]interface{}{"type": "boolean"},
		},
	}
}

func robotNullableArraySchema(items map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"type":  []string{"array", "null"},
		"items": items,
	}
}

func robotFileCommandOutputSchema(title, description string, commandProperties map[string]interface{}, required []string) map[string]interface{} {
	properties := map[string]interface{}{
		"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
		"data_hash":     map[string]interface{}{"type": "string"},
		"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
		"version":       map[string]interface{}{"type": "string"},
	}
	for name, schema := range commandProperties {
		properties[name] = schema
	}
	return map[string]interface{}{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"title":       title,
		"description": description,
		"type":        "object",
		"properties":  properties,
		"required":    required,
	}
}

func robotBeadReferenceSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"bead_id":       map[string]interface{}{"type": "string"},
			"title":         map[string]interface{}{"type": "string"},
			"status":        map[string]interface{}{"type": "string"},
			"claimable":     map[string]interface{}{"type": "boolean"},
			"not_ready":     map[string]interface{}{"type": "boolean"},
			"actions":       issueActionsSchema(),
			"commit_shas":   robotNullableArraySchema(map[string]interface{}{"type": "string"}),
			"last_touch":    map[string]interface{}{"type": "string", "format": "date-time"},
			"total_changes": map[string]interface{}{"type": "integer"},
		},
	}
}

func robotFileHotspotSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"file_path":     map[string]interface{}{"type": "string"},
			"total_beads":   map[string]interface{}{"type": "integer"},
			"open_beads":    map[string]interface{}{"type": "integer"},
			"closed_beads":  map[string]interface{}{"type": "integer"},
			"open_bead_ids": robotNullableArraySchema(map[string]interface{}{"type": "string"}),
			"co_changed":    robotNullableArraySchema(map[string]interface{}{"type": "string"}),
		},
	}
}

func robotFileIndexStatsSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"total_files":               map[string]interface{}{"type": "integer"},
			"total_bead_links":          map[string]interface{}{"type": "integer"},
			"files_with_multiple_beads": map[string]interface{}{"type": "integer"},
		},
	}
}

func robotCoChangeEntrySchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"file_path":       map[string]interface{}{"type": "string"},
			"co_change_count": map[string]interface{}{"type": "integer"},
			"total_commits":   map[string]interface{}{"type": "integer"},
			"correlation":     map[string]interface{}{"type": "number"},
			"sample_commits":  robotNullableArraySchema(map[string]interface{}{"type": "string"}),
		},
	}
}

func robotAffectedBeadSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"bead_id":       map[string]interface{}{"type": "string"},
			"title":         map[string]interface{}{"type": "string"},
			"status":        map[string]interface{}{"type": "string"},
			"claimable":     map[string]interface{}{"type": "boolean"},
			"not_ready":     map[string]interface{}{"type": "boolean"},
			"actions":       issueActionsSchema(),
			"overlap_files": robotNullableArraySchema(map[string]interface{}{"type": "string"}),
			"overlap_count": map[string]interface{}{"type": "integer"},
			"last_activity": map[string]interface{}{"type": "string", "format": "date-time"},
			"relevance":     map[string]interface{}{"type": "number"},
			"total_changes": map[string]interface{}{"type": "integer"},
		},
	}
}

func robotGroupedTriageOutputSchema(title, description, groupProperty string, groupItemSchema map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"title":       title,
		"description": description,
		"type":        "object",
		"properties": map[string]interface{}{
			"generated_at":  map[string]interface{}{"type": "string", "format": "date-time"},
			"data_hash":     map[string]interface{}{"type": "string"},
			"output_format": map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
			"version":       map[string]interface{}{"type": "string"},
			"as_of":         map[string]interface{}{"type": "string"},
			"as_of_commit":  map[string]interface{}{"type": "string"},
			"brief":         map[string]interface{}{"type": "boolean"},
			"quick_ref":     map[string]interface{}{"type": "object"},
			"recommendations": map[string]interface{}{
				"type": "array",
			},
			groupProperty: map[string]interface{}{
				"type":  "array",
				"items": groupItemSchema,
			},
			"quick_wins":        map[string]interface{}{"type": "array"},
			"blockers_to_clear": map[string]interface{}{"type": "array"},
			"triage": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"meta":              map[string]interface{}{"type": "object"},
					"status":            map[string]interface{}{"type": "object"},
					"quick_ref":         map[string]interface{}{"type": "object"},
					"recommendations":   map[string]interface{}{"type": "array"},
					"quick_wins":        map[string]interface{}{"type": "array"},
					"blockers_to_clear": map[string]interface{}{"type": "array"},
					"project_health":    map[string]interface{}{"type": "object"},
					"alerts":            map[string]interface{}{"type": "array"},
					"commands":          map[string]interface{}{"type": "object"},
					groupProperty: map[string]interface{}{
						"type":  "array",
						"items": groupItemSchema,
					},
				},
				"required": []string{"meta", "quick_ref", "recommendations"},
			},
			"feedback":    map[string]interface{}{"type": "object"},
			"usage_hints": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
		},
		"oneOf": []map[string]interface{}{
			{"required": []string{"generated_at", "data_hash", "output_format", "version", "triage", "usage_hints"}},
			{"required": []string{"generated_at", "data_hash", "output_format", "version", "brief", "quick_ref", "recommendations"}},
		},
	}
}

func robotTrackRecommendationGroupSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"track_id":        map[string]interface{}{"type": "string"},
			"reason":          map[string]interface{}{"type": "string"},
			"recommendations": map[string]interface{}{"type": "array"},
			"top_pick":        map[string]interface{}{"type": "object"},
			"claim_command":   map[string]interface{}{"type": "string"},
			"total_unblocks":  map[string]interface{}{"type": "integer"},
		},
		"required": []string{"track_id", "reason", "recommendations", "total_unblocks"},
	}
}

func robotLabelRecommendationGroupSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"label":           map[string]interface{}{"type": "string"},
			"recommendations": map[string]interface{}{"type": "array"},
			"top_pick":        map[string]interface{}{"type": "object"},
			"claim_command":   map[string]interface{}{"type": "string"},
			"total_unblocks":  map[string]interface{}{"type": "integer"},
		},
		"required": []string{"label", "recommendations", "total_unblocks"},
	}
}

func robotHistoryOutputSchema() map[string]interface{} {
	return map[string]interface{}{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"title":       "Robot History Output",
		"description": "Bead-to-commit correlation history report with aggregate stats and reverse commit index",
		"type":        "object",
		"properties": map[string]interface{}{
			"generated_at":      map[string]interface{}{"type": "string", "format": "date-time"},
			"data_hash":         map[string]interface{}{"type": "string"},
			"output_format":     map[string]interface{}{"type": "string", "enum": []string{"json", "toon"}},
			"version":           map[string]interface{}{"type": "string"},
			"git_range":         map[string]interface{}{"type": "string"},
			"latest_commit_sha": map[string]interface{}{"type": "string"},
			"window":            map[string]interface{}{"type": []string{"object", "null"}},
			"stats":             map[string]interface{}{"type": "object"},
			"histories":         map[string]interface{}{"type": "object"},
			"commit_index":      map[string]interface{}{"type": "object"},
		},
		"required": []string{"generated_at", "data_hash", "output_format", "version", "git_range", "stats", "histories", "commit_index"},
	}
}

func genericRobotCommandSchema(name string, doc robotCommandDoc) map[string]interface{} {
	properties := map[string]interface{}{
		"generated_at": map[string]interface{}{"type": "string", "format": "date-time"},
		"data_hash":    map[string]interface{}{"type": "string"},
		"output_format": map[string]interface{}{
			"type": "string",
			"enum": []string{"json", "toon"},
		},
		"version": map[string]interface{}{"type": "string"},
	}
	if !doc.NeedsIssues {
		delete(properties, "data_hash")
	}

	return map[string]interface{}{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"title":                titleCaseRobotCommand(name) + " Output",
		"description":          doc.Description,
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": true,
	}
}

// cliModifierFlagRules returns the authoritative modifier-to-primary-command
// validation table used by main() and verified by TestRobotRegistry_TotalContract.
func cliModifierFlagRules(isNonTUICLIInvocation bool) []modifierFlagRule {
	modifierRules := []modifierFlagRule{
		{modifier: "trust-hooks", requires: []string{"export", "export-md", "export-pages", "export-graph", "priority-brief", "agent-brief", "pages"}},
		{modifier: "hook-env", requires: []string{"export", "export-md", "export-pages", "export-graph", "priority-brief", "agent-brief", "pages"}},
		{modifier: "export-format", requires: []string{"export", "export-md"}},
		{modifier: "export-group-by", requires: []string{"export", "export-md"}},
		{modifier: "export-include-graph", requires: []string{"export", "export-md"}},
		{modifier: "export-include-actions", requires: []string{"export", "export-md"}},
		{modifier: "export-template", requires: []string{"export", "export-md"}},
		{modifier: "robot-diff", requires: []string{"diff-since"}},
		{modifier: "robot-search", requires: []string{"search"}},
		{modifier: "search-limit", requires: []string{"search"}},
		{modifier: "search-min-score", requires: []string{"search"}},
		{modifier: "attention-limit", requires: []string{"robot-label-attention"}},
		{modifier: "schema-command", requires: []string{"robot-schema"}},
		{modifier: "suggest-type", requires: []string{"robot-suggest"}},
		{modifier: "suggest-confidence", requires: []string{"robot-suggest"}},
		{modifier: "suggest-bead", requires: []string{"robot-suggest"}},
		{modifier: "graph-format", requires: []string{"robot-graph"}},
		{modifier: "graph-depth", requires: []string{"robot-graph"}},
		{modifier: "graph-preset", requires: []string{"export-graph"}},
		{modifier: "graph-title", requires: []string{"export-graph"}},
		{modifier: "severity", requires: []string{"robot-alerts", "robot-drift", "check-drift"}},
		{modifier: "alert-type", requires: []string{"robot-alerts", "robot-drift", "check-drift"}},
		{modifier: "alert-label", requires: []string{"robot-alerts", "robot-drift", "check-drift"}},
		{modifier: "profile-json", requires: []string{"profile-startup"}},
		{modifier: "robot-drift", requires: []string{"check-drift"}},
		{modifier: "history-since", requires: []string{"robot-history", "bead-history", "robot-causality", "robot-commit"}},
		{modifier: "history-limit", requires: []string{
			"robot-history", "bead-history", "robot-causality", "robot-commit",
			"robot-triage", "robot-triage-by-track", "robot-triage-by-label", "robot-next",
			"robot-orphans", "robot-file-beads", "robot-file-hotspots", "robot-impact",
			"robot-file-relations", "robot-related", "robot-impact-network",
			"export-pages", "pages", "export-graph", "emit-script", "priority-brief", "agent-brief",
		}},
		{modifier: "brief", requires: []string{"robot-triage", "robot-triage-by-track", "robot-triage-by-label"}},
		{modifier: "robot-include-inactive", requires: []string{
			"robot-triage", "robot-triage-by-track", "robot-triage-by-label",
			"robot-priority", "robot-insights", "robot-forecast", "robot-capacity",
			"emit-script", "agent-brief", "priority-brief",
			"export", "export-md", "export-pages", "pages", "export-graph",
		}},
		{modifier: "robot-max-results", requires: []string{
			"robot-triage", "robot-triage-by-track", "robot-triage-by-label", "robot-next",
			"robot-priority", "robot-insights", "robot-plan",
			"robot-alerts", "robot-drift", "check-drift", "robot-suggest", "robot-orphans", "robot-commit",
			"robot-sprint-list", "robot-label-health", "robot-label-flow", "robot-label-attention", "robot-recipes",
			"robot-file-beads", "robot-file-hotspots", "robot-file-relations", "robot-related",
			"robot-impact", "robot-impact-network", "robot-history", "bead-history", "robot-cass",
			"robot-forecast", "robot-capacity", "search", "robot-search",
			"emit-script", "priority-brief", "agent-brief",
		}},
		{modifier: "robot-min-confidence", requires: []string{
			"robot-priority", "robot-suggest", "robot-history", "bead-history", "robot-commit",
		}},
		{modifier: "robot-history-timeout-ms", requires: []string{
			"robot-triage", "robot-triage-by-track", "robot-triage-by-label", "robot-next",
			"export-pages", "pages", "emit-script", "priority-brief", "agent-brief",
		}},
		{modifier: "robot-not-ready-labels", requires: []string{
			"robot-triage", "robot-triage-by-track", "robot-triage-by-label", "robot-next", "robot-plan",
			"robot-insights", "robot-label-flow", "robot-forecast", "robot-burndown", "robot-graph", "robot-diff", "diff-since",
			"robot-alerts", "robot-drift", "check-drift", "robot-blocker-chain", "robot-whatif", "robot-sprint-show", "robot-capacity",
			"robot-commit", "robot-file-beads", "robot-impact", "robot-related", "robot-impact-network", "robot-causality",
			"search", "robot-search",
			"emit-script", "priority-brief", "agent-brief", "export", "export-md", "export-pages", "pages", "export-graph",
		}},
		{modifier: "min-confidence", requires: []string{"robot-history", "bead-history", "robot-commit"}},
		{modifier: "correlation-by", requires: []string{"robot-confirm-correlation", "robot-reject-correlation", "robot-ignore-correlation"}},
		{modifier: "correlation-reason", requires: []string{"robot-confirm-correlation", "robot-reject-correlation", "robot-ignore-correlation"}},
		{modifier: "orphans-min-score", requires: []string{"robot-orphans"}},
		{modifier: "file-beads-limit", requires: []string{"robot-file-beads"}},
		{modifier: "hotspots-limit", requires: []string{"robot-file-hotspots"}},
		{modifier: "relations-threshold", requires: []string{"robot-file-relations"}},
		{modifier: "relations-limit", requires: []string{"robot-file-relations"}},
		{modifier: "related-min-relevance", requires: []string{"robot-related"}},
		{modifier: "related-max-results", requires: []string{"robot-related"}},
		{modifier: "related-include-closed", requires: []string{"robot-related"}},
		{modifier: "network-depth", requires: []string{"robot-impact-network"}},
		{modifier: "forecast-label", requires: []string{"robot-forecast"}},
		{modifier: "forecast-sprint", requires: []string{"robot-forecast"}},
		{modifier: "forecast-agents", requires: []string{"robot-forecast"}},
		{modifier: "agents", requires: []string{"robot-capacity"}},
		{modifier: "capacity-label", requires: []string{"robot-capacity"}},
		{modifier: "robot-by-label", requires: []string{"robot-priority"}},
		{modifier: "robot-by-assignee", requires: []string{"robot-priority"}},
		{modifier: "script-limit", requires: []string{"emit-script"}},
		{modifier: "script-format", requires: []string{"emit-script"}},
		{modifier: "pages-title", requires: []string{"export-pages"}},
		{modifier: "pages-subtitle", requires: []string{"export-pages"}},
		{modifier: "pages-include-closed", requires: []string{"export-pages"}},
		{modifier: "pages-include-history", requires: []string{"export-pages", "agent-brief"}},
		{modifier: "no-live-reload", requires: []string{"preview-pages"}},
		{modifier: "watch-export", requires: []string{"export-pages"}},
		{modifier: "debug-width", requires: []string{"debug-render"}},
		{modifier: "debug-height", requires: []string{"debug-render"}},
	}
	if isNonTUICLIInvocation {
		modifierRules = append(modifierRules,
			modifierFlagRule{modifier: "graph-root", requires: []string{
				"robot-graph", "robot-triage", "robot-triage-by-track", "robot-triage-by-label", "robot-next",
				"robot-plan", "robot-insights", "robot-priority", "robot-forecast", "robot-capacity", "robot-burndown", "robot-sprint-list", "robot-sprint-show",
				"robot-alerts", "robot-suggest", "robot-label-health", "robot-label-flow", "robot-label-attention",
				"robot-blocker-chain", "robot-whatif", "robot-check-dep",
				"robot-history", "bead-history", "robot-orphans", "robot-file-hotspots",
				"robot-file-beads", "robot-file-relations", "robot-related", "robot-commit",
				"robot-impact", "robot-impact-network", "robot-causality", "robot-explain-correlation", "robot-cass",
				"save-baseline", "check-drift", "robot-drift", "diff-since", "robot-diff",
				"search", "robot-search",
				"export", "export-md", "export-graph", "export-pages", "pages",
				"priority-brief", "agent-brief", "emit-script", "debug-render",
			}},
			modifierFlagRule{modifier: "search-mode", requires: []string{"search"}},
			modifierFlagRule{modifier: "search-preset", requires: []string{"search"}},
			modifierFlagRule{modifier: "search-weights", requires: []string{"search"}},
		)
	}
	return modifierRules
}

// cliPrimaryRobotCommandGroups returns the authoritative mutually exclusive primary
// command groups used by main() and verified by TestRobotRegistry_TotalContract.
func cliPrimaryRobotCommandGroups() []primaryCommandGroup {
	return []primaryCommandGroup{
		{flags: []string{"robot-help"}},
		{flags: []string{"robot-capabilities"}},
		{flags: []string{"robot-docs"}},
		{flags: []string{"robot-insights"}},
		{flags: []string{"robot-plan"}},
		{flags: []string{"robot-priority"}},
		{flags: []string{"robot-next"}},
		{flags: []string{"robot-triage", "robot-triage-by-track", "robot-triage-by-label"}},
		{flags: []string{"robot-diff", "diff-since"}},
		{flags: []string{"robot-recipes"}},
		{flags: []string{"robot-label-health"}},
		{flags: []string{"robot-label-flow"}},
		{flags: []string{"robot-label-attention"}},
		{flags: []string{"robot-alerts"}},
		{flags: []string{"robot-metrics"}},
		{flags: []string{"robot-schema"}},
		{flags: []string{"robot-suggest"}},
		{flags: []string{"robot-graph"}},
		{flags: []string{"robot-search", "search"}},
		{flags: []string{"robot-drift", "check-drift"}},
		{flags: []string{"robot-history", "bead-history"}},
		{flags: []string{"robot-explain-correlation"}},
		{flags: []string{"robot-confirm-correlation"}},
		{flags: []string{"robot-reject-correlation"}},
		{flags: []string{"robot-ignore-correlation"}},
		{flags: []string{"robot-correlation-stats"}},
		{flags: []string{"robot-orphans"}},
		{flags: []string{"robot-file-beads"}},
		{flags: []string{"robot-commit"}},
		{flags: []string{"robot-file-hotspots"}},
		{flags: []string{"robot-impact"}},
		{flags: []string{"robot-file-relations"}},
		{flags: []string{"robot-related"}},
		{flags: []string{"robot-blocker-chain"}},
		{flags: []string{"robot-whatif"}},
		{flags: []string{"robot-check-dep"}},
		{flags: []string{"robot-cass"}},
		{flags: []string{"robot-impact-network"}},
		{flags: []string{"robot-causality"}},
		{flags: []string{"robot-sprint-list"}},
		{flags: []string{"robot-sprint-show"}},
		{flags: []string{"robot-forecast"}},
		{flags: []string{"robot-burndown"}},
		{flags: []string{"robot-capacity"}},
		{flags: []string{"version"}},
		{flags: []string{"check-update"}},
		{flags: []string{"update"}},
		{flags: []string{"update-dry-run"}},
		{flags: []string{"rollback"}},
		{flags: []string{"debug-render"}},
		{flags: []string{"init-drift"}},
		{flags: []string{"save-baseline"}},
		{flags: []string{"baseline-info"}},
		{flags: []string{"hooks-info"}},
		{flags: []string{"feedback-accept", "feedback-ignore", "feedback-reset", "feedback-show"}},
		{flags: []string{"agents-add", "agents-remove", "agents-update", "agents-check", "agents-reset", "agents-dry-run", "agents-force"}},
		{flags: []string{"export"}},
		{flags: []string{"export-md"}},
		{flags: []string{"export-pages"}},
		{flags: []string{"pages"}},
		{flags: []string{"preview-pages"}},
		{flags: []string{"export-graph"}},
		{flags: []string{"priority-brief"}},
		{flags: []string{"agent-brief"}},
		{flags: []string{"profile-startup"}},
		{flags: []string{"generate-docs"}},
	}
}

func titleCaseRobotCommand(name string) string {
	parts := strings.Split(strings.ReplaceAll(name, "-", " "), " ")
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	return strings.Join(parts, " ")
}

// discoverWorkspaceConfig returns the nearest .bv/workspace.yaml (searching
// upward from the working directory) when no .beads directory is reachable,
// and "" otherwise. A present .beads always wins so a nested single repo
// inside a workspace keeps its own view unless --workspace is passed.
func discoverWorkspaceConfig() string {
	if strings.TrimSpace(env.BeadsDB.Get()) != "" || strings.TrimSpace(env.BeadsDir.Get()) != "" {
		return ""
	}
	beadsDir, err := loader.GetBeadsDir("")
	if err == nil {
		if info, statErr := os.Stat(beadsDir); statErr == nil && info.IsDir() {
			return ""
		}
	}
	found, err := workspace.FindWorkspaceConfig("")
	if err != nil {
		return ""
	}
	return found
}

// resolveCLIProjectDir returns the canonical project root directory (parent of
// the active .beads directory when reachable from CWD or BEADS_DIR/BEADS_DB),
// falling back to os.Getwd() when no .beads directory is active.
func resolveCLIProjectDir() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if root, _, rootErr := loader.ResolveProjectRoot(wd); rootErr == nil && root != "" {
		return root, nil
	}
	return wd, nil
}

// mustGetwd returns the working directory or "." when it cannot be read; it
// only feeds error messages.
func mustGetwd() string {
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

type exportSprintBead struct {
	ID               string              `json:"id"`
	Title            string              `json:"title"`
	Status           string              `json:"status"`
	Priority         int                 `json:"priority"`
	IssueType        string              `json:"issue_type"`
	Assignee         string              `json:"assignee,omitempty"`
	EstimatedMinutes *int                `json:"estimated_minutes,omitempty"`
	IsBlocked        bool                `json:"is_blocked"`
	Claimable        bool                `json:"claimable"`
	NotReady         bool                `json:"not_ready,omitempty"`
	ETADays          *float64            `json:"eta_days,omitempty"`
	RiskScore        float64             `json:"risk_score,omitempty"`
	Actions          *model.IssueActions `json:"actions,omitempty"`
}

type exportSprintCapacity struct {
	TotalMinutes        int     `json:"total_minutes"`
	CriticalPathMinutes int     `json:"critical_path_minutes"`
	Days1Agent          float64 `json:"days_1_agent"`
	Days2AgentsMin      float64 `json:"days_2_agents_min"`
	Days2AgentsMax      float64 `json:"days_2_agents_max"`
	Days4AgentsMin      float64 `json:"days_4_agents_min"`
	Days4AgentsMax      float64 `json:"days_4_agents_max"`
}

type exportSprintEntry struct {
	ID           string                  `json:"id"`
	Name         string                  `json:"name"`
	StartDate    time.Time               `json:"start_date"`
	EndDate      time.Time               `json:"end_date"`
	Status       string                  `json:"status"`
	IsActive     bool                    `json:"is_active"`
	Burndown     analysis.SprintBurndown `json:"burndown"`
	ScopeChanges []ScopeChangeEvent      `json:"scope_changes,omitempty"`
	AtRisk       []analysis.AtRiskItem   `json:"at_risk"`
	Capacity     *exportSprintCapacity   `json:"capacity,omitempty"`
	Beads        []exportSprintBead      `json:"beads"`
}

type exportSprintsDocument struct {
	GeneratedAt    time.Time           `json:"generated_at"`
	ActiveSprintID string              `json:"active_sprint_id,omitempty"`
	SprintCount    int                 `json:"sprint_count"`
	Sprints        []exportSprintEntry `json:"sprints"`
}

type cliScopedDiffResult struct {
	Diff             *analysis.SnapshotDiff
	HistoricalIssues []model.Issue
	FromDataHash     string
	FromRevision     string
	ToRevision       string
}

func computeScopedDiffForCLI(
	ctx RobotContext,
	diffSinceSpec string,
	projectDir string,
	workspaceConfig string,
	repoFilter string,
	labelScope string,
	recipeName string,
	recipeForScope *recipe.Recipe,
	asOfResolved string,
	forceFullAnalysis bool,
) (*cliScopedDiffResult, error) {
	var (
		historicalIssues   []model.Issue
		histAuthoritySlice []model.Issue
		revision           string
		histCommitTime     time.Time
	)
	if workspaceConfig != "" && ctx.SourceAuthority != nil {
		wsHistIssues, wsAuthIssues, wsRev, wsTime, wsErr := loadWorkspaceHistoricalDiffSource(ctx, diffSinceSpec)
		if wsErr != nil {
			return nil, fmt.Errorf("loading workspace issues at %s: %w", diffSinceSpec, wsErr)
		}
		historicalIssues = wsHistIssues
		histAuthoritySlice = wsAuthIssues
		revision = wsRev
		histCommitTime = wsTime
	} else {
		gitLoader := loader.NewGitLoader(projectDir)
		histReport, err := gitLoader.LoadAtWithReport(diffSinceSpec)
		if err != nil {
			return nil, fmt.Errorf("loading issues at %s: %w", diffSinceSpec, err)
		}
		historicalIssues = histReport.Issues
		histAuthoritySlice = make([]model.Issue, 0, len(historicalIssues)+len(histReport.TombstoneIDs))
		histAuthoritySlice = append(histAuthoritySlice, historicalIssues...)
		for _, id := range histReport.TombstoneIDs {
			histAuthoritySlice = append(histAuthoritySlice, model.Issue{ID: id, Status: model.StatusTombstone})
		}
		revision = histReport.CommitSHA
		if revision == "" {
			revision, err = gitLoader.ResolveRevision(diffSinceSpec)
			if err != nil {
				revision = diffSinceSpec
			}
		}
		histCommitTime = histReport.CommitTime
	}
	histBaseCtx := RobotContext{
		Issues:            historicalIssues,
		Readiness:         model.NewReadinessIndex(histAuthoritySlice),
		AsOf:              diffSinceSpec,
		AsOfCommit:        revision,
		AsOfCommitTime:    histCommitTime,
		Repo:              repoFilter,
		LabelScope:        labelScope,
		GraphRoot:         ctx.GraphRoot,
		Recipe:            recipeName,
		ForceFullAnalysis: forceFullAnalysis,
	}
	historicalCtx, scopeErr := scopeLoadedIssues(histBaseCtx, recipeForScope)
	if scopeErr != nil {
		// If --graph-root did not exist (or was out of scope) at diffSinceSpec, treat the
		// historical subgraph as empty so current epic issues report cleanly as NewIssues.
		if strings.TrimSpace(ctx.GraphRoot) != "" && strings.Contains(scopeErr.Error(), "Root issue not found") {
			historicalCtx = histBaseCtx
			historicalCtx.FullIssues = historicalIssues
			historicalCtx.Issues = nil
			historicalCtx.CandidateIDs = map[string]bool{}
			scopeErr = nil
		} else {
			return nil, scopeErr
		}
	}

	fromTime := histCommitTime.UTC()
	if fromTime.IsZero() {
		fromTime = historicalCtx.ReferenceNow()
	}
	fromSnapshot := newScopedSnapshotForCLI(historicalCtx.GraphIssues(), historicalCtx.Readiness, historicalCtx.CandidateIDs, fromTime, revision, forceFullAnalysis)
	toRev := "HEAD"
	if asOfResolved != "" {
		toRev = asOfResolved
	}
	toSnapshot := newScopedSnapshotForCLI(ctx.GraphIssues(), ctx.Readiness, ctx.CandidateIDs, ctx.ReferenceNow(), toRev, forceFullAnalysis)

	diff := analysis.CompareSnapshots(fromSnapshot, toSnapshot)
	if historicalCtx.CandidateIDs != nil || ctx.CandidateIDs != nil {
		if ctx.CandidateIDs != nil {
			diff.NewCycles = filterCyclesForCandidates(diff.NewCycles, ctx.CandidateIDs)
			if diff.NewCycles == nil {
				diff.NewCycles = [][]string{}
			}
		}
		if historicalCtx.CandidateIDs != nil {
			diff.ResolvedCycles = filterCyclesForCandidates(diff.ResolvedCycles, historicalCtx.CandidateIDs)
			if diff.ResolvedCycles == nil {
				diff.ResolvedCycles = [][]string{}
			}
		}
		fromCycles := len(filterCyclesForCandidates(fromSnapshot.Stats.Cycles(), historicalCtx.CandidateIDs))
		toCycles := len(filterCyclesForCandidates(toSnapshot.Stats.Cycles(), ctx.CandidateIDs))
		diff.MetricDeltas.CycleCount = toCycles - fromCycles
		diff.Summary.CyclesIntroduced = len(diff.NewCycles)
		diff.Summary.CyclesResolved = len(diff.ResolvedCycles)
	}
	return &cliScopedDiffResult{
		Diff:             diff,
		HistoricalIssues: fromSnapshot.Issues,
		FromDataHash:     historicalCtx.DataHash,
		FromRevision:     revision,
		ToRevision:       toRev,
	}, nil
}

// writeOrPruneBundleCompanion writes relPath into bundle when present && len(payload) > 0,
// or removes any stale previously exported copy when !present (or write fails) so re-exports
// and --watch-export never leave contradictory optional JSON files in coi-serviceworker.js OFFLINE_ASSETS (W33-1).
// Returns true iff the companion file was written and is genuinely present on disk (P24A-5).
func writeOrPruneBundleCompanion(bundle *export.Bundle, relPath string, present bool, payload []byte, successMsg, prefix string) bool {
	if present && len(payload) > 0 {
		if err := bundle.WriteFile(relPath, payload, 0644); err != nil {
			fmt.Printf("%sWarning: failed to write %s: %v\n", prefix, filepath.Base(relPath), err)
			_ = bundle.RemoveManagedFile(relPath)
			return false
		}
		if successMsg != "" {
			fmt.Printf("%s%s\n", prefix, successMsg)
		}
		return true
	}
	if err := bundle.RemoveManagedFile(relPath); err != nil {
		fmt.Printf("%sWarning: failed to prune stale %s: %v\n", prefix, filepath.Base(relPath), err)
	}
	return false
}

// pruneManagedDirFile removes a single allowlisted stale optional artifact inside dir
// via os.OpenRoot with Lstat regular-file verification (never deleting symlinks or dirs) (W33-1).
func pruneManagedDirFile(dir, name string) {
	if dir == "" || !filepath.IsLocal(name) {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	_ = root.Remove(name)
}

// buildExportDriftPayload serializes baseline drift results + saved baseline metadata for
// static-site bundles (data/drift.json). Returns nil when no saved baseline file exists so
// projects without a baseline never emit unnecessary drift artifacts or trigger 404 fetches (W32-4).
func buildExportDriftPayload(ctx RobotContext, res *drift.Result) []byte {
	if res == nil {
		return nil
	}
	baselinePath, err := ctx.BaselinePathOrDefault()
	if err != nil || baselinePath == "" || !baseline.Exists(baselinePath) {
		return nil
	}
	bl, loadErr := baseline.Load(baselinePath)
	if loadErr != nil || bl == nil {
		return nil
	}
	blCommit := bl.CommitSHA
	blCreatedAt := ""
	if !bl.CreatedAt.IsZero() {
		blCreatedAt = bl.CreatedAt.UTC().Format(time.RFC3339)
	}
	blDesc := bl.Description
	summaryLine := "No baseline drift detected"
	if len(res.Alerts) > 0 {
		parts := make([]string, 0, 3)
		if res.CriticalCount > 0 {
			parts = append(parts, fmt.Sprintf("%d critical", res.CriticalCount))
		}
		if res.WarningCount > 0 {
			parts = append(parts, fmt.Sprintf("%d warning", res.WarningCount))
		}
		if res.InfoCount > 0 {
			parts = append(parts, fmt.Sprintf("%d info", res.InfoCount))
		}
		if len(parts) > 0 {
			summaryLine = fmt.Sprintf("%d drift alert(s) (%s)", len(res.Alerts), strings.Join(parts, ", "))
		} else {
			summaryLine = fmt.Sprintf("%d drift alert(s) detected", len(res.Alerts))
		}
	} else if res.HasDrift {
		summaryLine = "Baseline drift detected"
	}
	driftCtx := ctx
	driftCtx.Command = "robot-drift"
	payload := struct {
		RobotEnvelope
		*drift.Result
		BaselineCommit      string `json:"baseline_commit,omitempty"`
		BaselineCreatedAt   string `json:"baseline_created_at,omitempty"`
		BaselineDescription string `json:"baseline_description,omitempty"`
		Summary             string `json:"summary,omitempty"`
	}{
		RobotEnvelope:       driftCtx.Envelope(),
		Result:              res,
		BaselineCommit:      blCommit,
		BaselineCreatedAt:   blCreatedAt,
		BaselineDescription: blDesc,
		Summary:             summaryLine,
	}
	encoded, mErr := json.Marshal(payload)
	if mErr != nil || len(encoded) == 0 {
		return nil
	}
	return encoded
}

func buildExportDiffPayload(ctx RobotContext, diffSinceSpec string, res *cliScopedDiffResult) ([]byte, error) {
	if res == nil || res.Diff == nil {
		return nil, nil
	}
	diffCopy := *res.Diff
	diffCopy.ToTimestamp = ctx.ReferenceNow()
	fromDataHash := res.FromDataHash
	if fromDataHash == "" {
		fromDataHash = analysis.ComputeDataHash(res.HistoricalIssues)
	}
	diffCtx := ctx
	diffCtx.Command = "robot-diff"
	payload := struct {
		RobotEnvelope
		DiffSince        string                 `json:"diff_since,omitempty"`
		ResolvedRevision string                 `json:"resolved_revision"`
		FromRevision     string                 `json:"from_revision,omitempty"`
		ToRevision       string                 `json:"to_revision,omitempty"`
		FromDataHash     string                 `json:"from_data_hash"`
		ToDataHash       string                 `json:"to_data_hash"`
		Diff             *analysis.SnapshotDiff `json:"diff"`
	}{
		RobotEnvelope:    diffCtx.EnvelopeWithHash(ctx.DataHash),
		DiffSince:        diffSinceSpec,
		ResolvedRevision: res.FromRevision,
		FromRevision:     res.FromRevision,
		ToRevision:       res.ToRevision,
		FromDataHash:     fromDataHash,
		ToDataHash:       ctx.DataHash,
		Diff:             &diffCopy,
	}
	return json.Marshal(payload)
}

func buildExportSprintsPayload(ctx RobotContext, workDir string, exportIssues []model.Issue, stats *analysis.GraphStats, now time.Time) ([]byte, int, error) {
	sprints, err := loadSprintsForContext(ctx, workDir)
	if err != nil || len(sprints) == 0 {
		return nil, 0, err
	}
	atRiskThresholds := analysis.DefaultAtRiskThresholds()
	if driftCfg, cfgErr := drift.LoadConfig(workDir); cfgErr == nil && driftCfg != nil {
		atRiskThresholds = driftCfg.AtRiskThresholds()
	}

	issueByID := make(map[string]model.Issue, len(exportIssues))
	for _, iss := range exportIssues {
		issueByID[iss.ID] = iss
	}
	graphIssues := ctx.GraphIssues()
	if len(graphIssues) == 0 {
		graphIssues = exportIssues
	}
	graphIssueMap := make(map[string]model.Issue, len(graphIssues))
	for _, iss := range graphIssues {
		graphIssueMap[iss.ID] = iss
	}
	velocityIssues := ctx.VelocityIssues()
	if len(velocityIssues) == 0 {
		velocityIssues = graphIssues
	}
	scopeFiltered := ctx.CandidateIDs != nil || len(exportIssues) < len(graphIssues)
	readiness := ctx.Readiness
	if readiness == nil {
		readiness = model.NewReadinessIndex(graphIssues)
	}
	// Preserve identical-units velocity invariant (pkg/analysis/eta.go): when exportIssues
	// is a strict subset of velocityIssues/graphIssues (e.g., --pages-include-closed=false or
	// --recipe), pair velocityIssues with full-graph stats rather than exportIssues-only stats.
	// Reuse caller-supplied stats when already computed over the full graph.
	capStats := stats
	capStatsResolved := stats != nil && (!(scopeFiltered || len(exportIssues) < len(velocityIssues)) ||
		stats.NodeCount >= countUniqueIssueIDs(graphIssues))

	entries := make([]exportSprintEntry, 0, len(sprints))
	activeSprintID := ""
	var sprintETACtx *analysis.ETAContext
	var sprintRiskMap map[string]analysis.RiskSignals
	telemetryComputed := false
	for i := range sprints {
		sp := sprints[i]
		var sprintIssues []model.Issue
		var openSprintIssues []model.Issue
		scopedBeadIDs := make([]string, 0, len(sp.BeadIDs))
		beads := make([]exportSprintBead, 0, len(sp.BeadIDs))
		seenID := make(map[string]bool, len(sp.BeadIDs))
		for _, id := range sp.BeadIDs {
			if seenID[id] {
				continue
			}
			iss, ok := issueByID[id]
			if !ok {
				continue
			}
			seenID[id] = true
			scopedBeadIDs = append(scopedBeadIDs, id)
			sprintIssues = append(sprintIssues, iss)
			isClosed := iss.Status.IsClosed() || iss.Status.IsTombstone()
			if !isClosed && !iss.IsTemplate && !iss.Pinned && iss.Status != model.StatusPinned && !iss.Ephemeral {
				openSprintIssues = append(openSprintIssues, iss)
			}
			isBlocked := !isClosed && (iss.Status == model.StatusBlocked || len(readiness.Blockers(iss.ID)) > 0)
			isClaimable, isNotReady, beadActions := annotateIssueReadinessAndActions(iss, readiness, ctx, now)
			beads = append(beads, exportSprintBead{
				ID:               iss.ID,
				Title:            iss.Title,
				Status:           string(iss.Status),
				Priority:         iss.Priority,
				IssueType:        string(iss.IssueType),
				Assignee:         iss.Assignee,
				EstimatedMinutes: iss.EstimatedMinutes,
				IsBlocked:        isBlocked,
				Claimable:        isClaimable,
				NotReady:         isNotReady,
				Actions:          beadActions,
			})
		}
		if len(sprintIssues) == 0 && (len(sp.BeadIDs) > 0 || scopeFiltered) {
			continue
		}
		scopedSprint := sp
		scopedSprint.BeadIDs = scopedBeadIDs
		burndown := analysis.ComputeSprintBurndown(&scopedSprint, sprintIssues, now)
		// W38-3: Detect mid-sprint scope changes from git history and re-linearize IdealLine
		// so data/sprints.json & agent-brief/sprints.json match --robot-burndown day-for-day.
		var scopeChanges []ScopeChangeEvent
		if changes, scErr := computeSprintScopeChangesForContext(ctx, workDir, &sp, graphIssueMap, now); scErr == nil && len(changes) > 0 {
			filteredChanges := make([]ScopeChangeEvent, 0, len(changes))
			for _, ev := range changes {
				if ctx.CandidateIDs != nil && !ctx.CandidateIDs[ev.IssueID] {
					continue
				}
				if scopeFiltered {
					if _, visible := issueByID[ev.IssueID]; !visible {
						continue
					}
				}
				filteredChanges = append(filteredChanges, ev)
			}
			if len(filteredChanges) > 0 {
				scopeChanges = filteredChanges
				burndown.IdealLine = generateIdealLineScoped(&scopedSprint, burndown.TotalIssues, scopeChanges)
			}
		}
		atRisk := analysis.DetectAtRiskWithReadiness(graphIssues, &scopedSprint, readiness, now, atRiskThresholds)
		if atRisk == nil {
			atRisk = []analysis.AtRiskItem{}
		}
		for j := range atRisk {
			if iss, ok := issueByID[atRisk[j].ID]; ok {
				atRisk[j].Claimable, atRisk[j].NotReady, atRisk[j].Actions = annotateIssueReadinessAndActions(iss, readiness, ctx, now)
			}
		}
		var capInfo *exportSprintCapacity
		if len(openSprintIssues) > 0 {
			if !capStatsResolved {
				if capAnalyzer := ctx.GraphAnalyzer(); capAnalyzer != nil {
					if ctx.ForceFullAnalysis {
						fullCfg := analysis.FullAnalysisConfig()
						capAnalyzer.SetConfig(&fullCfg)
					}
					s := capAnalyzer.Analyze()
					capStats = &s
				}
				capStatsResolved = true
			}
			g1 := analysis.ComputeGrahamBounds(openSprintIssues, velocityIssues, capStats, 1, now)
			if g1.TotalMinutes > 0 {
				g2 := analysis.ComputeGrahamBounds(openSprintIssues, velocityIssues, capStats, 2, now)
				g4 := analysis.ComputeGrahamBounds(openSprintIssues, velocityIssues, capStats, 4, now)
				capInfo = &exportSprintCapacity{
					TotalMinutes:        g1.TotalMinutes,
					CriticalPathMinutes: g1.CriticalPathMinutes,
					Days1Agent:          g1.GrahamMinDays,
					Days2AgentsMin:      g2.GrahamMinDays,
					Days2AgentsMax:      g2.GrahamMaxDays,
					Days4AgentsMin:      g4.GrahamMinDays,
					Days4AgentsMax:      g4.GrahamMaxDays,
				}
			}
			if capStats != nil {
				if !telemetryComputed {
					sprintETACtx = analysis.NewETAContext(velocityIssues, capStats, now)
					sprintRiskMap = analysis.ComputeAllRiskSignalsWithReadiness(graphIssueMap, capStats, readiness, now)
					telemetryComputed = true
				}
				for j := range beads {
					iss, ok := issueByID[beads[j].ID]
					if !ok || iss.Status.IsClosed() || iss.Status.IsTombstone() || iss.IsTemplate || iss.Pinned || iss.Status == model.StatusPinned || iss.Ephemeral {
						continue
					}
					if est := sprintETACtx.EstimateForIssue(iss, 1); !est.ETADate.IsZero() && est.EstimatedDays > 0 {
						d := math.Round(est.EstimatedDays*10) / 10
						beads[j].ETADays = &d
					}
					if sig, ok := sprintRiskMap[iss.ID]; ok && sig.CompositeRisk > 0 {
						beads[j].RiskScore = math.Round(sig.CompositeRisk*1000) / 1000
					}
				}
			}
		}
		isActive := sp.IsActiveAt(now)
		if activeSprintID == "" && isActive {
			activeSprintID = sp.ID
		}
		status := "active"
		if sp.StartDate.IsZero() || sp.EndDate.IsZero() {
			status = "unscheduled"
		} else if now.Before(sp.StartDate) {
			status = "upcoming"
		} else if now.After(sp.EndDate) {
			status = "completed"
		}
		entries = append(entries, exportSprintEntry{
			ID:           sp.ID,
			Name:         sp.Name,
			StartDate:    sp.StartDate,
			EndDate:      sp.EndDate,
			Status:       status,
			IsActive:     isActive,
			Burndown:     burndown,
			ScopeChanges: scopeChanges,
			AtRisk:       atRisk,
			Capacity:     capInfo,
			Beads:        beads,
		})
	}
	if len(entries) == 0 {
		return nil, 0, nil
	}
	if activeSprintID == "" {
		activeSprintID = entries[0].ID
	}

	doc := exportSprintsDocument{
		GeneratedAt:    now.UTC(),
		ActiveSprintID: activeSprintID,
		SprintCount:    len(entries),
		Sprints:        entries,
	}
	envCtx := ctx
	envCtx.Command = "robot-burndown"
	wrapped, err := withEnvelope(envCtx.Envelope(), doc)
	if err != nil {
		return nil, 0, err
	}
	raw, err := json.Marshal(wrapped)
	if err != nil {
		return nil, 0, err
	}
	return raw, len(entries), nil
}

func buildExportSuggestionsPayload(ctx RobotContext, exportIssues []model.Issue, dataHash string, now time.Time) ([]byte, int, error) {
	graphIssues := ctx.GraphIssues()
	if len(graphIssues) == 0 {
		graphIssues = exportIssues
	}
	if len(graphIssues) == 0 || len(exportIssues) == 0 {
		return nil, 0, nil
	}
	cfg := analysis.DefaultSuggestAllConfig()
	if ctx.CandidateIDs != nil || len(exportIssues) < len(graphIssues) {
		visibleIDs := make(map[string]bool, len(exportIssues))
		for _, iss := range exportIssues {
			visibleIDs[iss.ID] = true
		}
		cfg.CandidateIDs = visibleIDs
	}
	if dataHash == "" {
		dataHash = analysis.ComputeDataHash(exportIssues)
	}
	set := analysis.GenerateAllSuggestionsAt(graphIssues, cfg, dataHash, now.UTC())
	if len(set.Suggestions) == 0 {
		return nil, 0, nil
	}
	if !ctx.claimsProven() || ctx.AsOf != "" || ctx.AsOfCommit != "" {
		reason := "source authority is incomplete or unknown"
		if ctx.AsOf != "" || ctx.AsOfCommit != "" {
			reason = "historical snapshots cannot authorize tracker mutations"
		}
		for i, suggestion := range set.Suggestions {
			set.Suggestions[i] = suggestion.WithAction(nil).WithMetadata("action_unavailable_reason", reason)
		}
		set = analysis.NewSuggestionSetAt(set.Suggestions, set.DataHash, set.GeneratedAt)
	}
	envCtx := ctx
	envCtx.Command = "robot-suggest"
	wrapped, err := withEnvelope(envCtx.EnvelopeWithHash(dataHash), set)
	if err != nil {
		return nil, 0, err
	}
	raw, err := json.Marshal(wrapped)
	if err != nil {
		return nil, 0, err
	}
	return raw, len(set.Suggestions), nil
}

type exportLabelCooccurrence struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

type exportLabelUnblock struct {
	IssueID       string              `json:"issue_id"`
	IssueTitle    string              `json:"issue_title,omitempty"`
	Label         string              `json:"label"`
	UnblocksCount int                 `json:"unblocks_count"`
	CascadeDepth  int                 `json:"cascade_depth"`
	Reason        string              `json:"reason,omitempty"`
	Claimable     bool                `json:"claimable"`
	NotReady      bool                `json:"not_ready,omitempty"`
	Actions       *model.IssueActions `json:"actions,omitempty"`
}

type exportLabelIntelEntry struct {
	Label             string                      `json:"label"`
	IssueCount        int                         `json:"issue_count"`
	OpenCount         int                         `json:"open_count"`
	ClosedCount       int                         `json:"closed_count"`
	BlockedCount      int                         `json:"blocked_count"`
	Health            int                         `json:"health"`
	HealthLevel       string                      `json:"health_level"`
	AttentionScore    float64                     `json:"attention_score"`
	NormalizedScore   float64                     `json:"normalized_score"`
	AttentionRank     int                         `json:"attention_rank"`
	ClosedLast7Days   int                         `json:"closed_last_7_days"`
	ClosedLast30Days  int                         `json:"closed_last_30_days"`
	TrendDirection    string                      `json:"trend_direction"`
	WeeklyClosed      []int                       `json:"weekly_closed,omitempty"`
	StaleCount        int                         `json:"stale_count"`
	IncomingDeps      int                         `json:"incoming_deps"`
	OutgoingDeps      int                         `json:"outgoing_deps"`
	IncomingLabels    []string                    `json:"incoming_labels,omitempty"`
	OutgoingLabels    []string                    `json:"outgoing_labels,omitempty"`
	CooccurringLabels []exportLabelCooccurrence   `json:"cooccurring_labels,omitempty"`
	TopCoreIssueID    string                      `json:"top_core_issue_id,omitempty"`
	CriticalPathCount int                         `json:"critical_path_count"`
	Velocity          analysis.VelocityMetrics    `json:"velocity"`
	Freshness         analysis.FreshnessMetrics   `json:"freshness"`
	Flow              analysis.FlowMetrics        `json:"flow"`
	Criticality       analysis.CriticalityMetrics `json:"criticality"`
}

type exportLabelCascade struct {
	SourceLabel     string               `json:"source_label"`
	BlockedCount    int                  `json:"blocked_count"`
	TotalImpact     int                  `json:"total_impact"`
	MaxDepth        int                  `json:"max_depth"`
	AffectedLabels  []string             `json:"affected_labels,omitempty"`
	Recommendations []exportLabelUnblock `json:"recommendations,omitempty"`
}

type exportLabelsDocument struct {
	GeneratedAt   time.Time               `json:"generated_at"`
	TotalLabels   int                     `json:"total_labels"`
	HealthyCount  int                     `json:"healthy_count"`
	WarningCount  int                     `json:"warning_count"`
	CriticalCount int                     `json:"critical_count"`
	Labels        []exportLabelIntelEntry `json:"labels"`
	Flow          analysis.CrossLabelFlow `json:"flow"`
	Cascades      []exportLabelCascade    `json:"cascades,omitempty"`
	TopUnblocks   []exportLabelUnblock    `json:"top_unblocks,omitempty"`
}

func countUniqueIssueIDs(issues []model.Issue) int {
	seen := make(map[string]struct{}, len(issues))
	for _, iss := range issues {
		seen[iss.ID] = struct{}{}
	}
	return len(seen)
}

// buildReportActiveSprintSummary builds a scoped executive summary for the active sprint
// (if sprints.jsonl exists and an active sprint contains >=1 scoped issue) for Markdown/HTML
// reports and priority/agent briefs (W33-4). Returns nil when no active sprint applies.
func buildReportActiveSprintSummary(ctx RobotContext, workDir string, exportIssues []model.Issue, now time.Time) *export.ReportSprintSummary {
	if len(exportIssues) == 0 {
		return nil
	}
	sprints, err := loadSprintsForContext(ctx, workDir)
	if err != nil || len(sprints) == 0 {
		return nil
	}
	atRiskThresholds := analysis.DefaultAtRiskThresholds()
	if driftCfg, cfgErr := drift.LoadConfig(workDir); cfgErr == nil && driftCfg != nil {
		atRiskThresholds = driftCfg.AtRiskThresholds()
	}
	issueByID := make(map[string]model.Issue, len(exportIssues))
	for _, iss := range exportIssues {
		issueByID[iss.ID] = iss
	}
	graphIssues := ctx.GraphIssues()
	if len(graphIssues) == 0 {
		graphIssues = exportIssues
	}
	readiness := ctx.Readiness
	if readiness == nil {
		readiness = model.NewReadinessIndex(graphIssues)
	}
	for i := range sprints {
		sp := sprints[i]
		if !sp.IsActiveAt(now) {
			continue
		}
		sprintIssues := make([]model.Issue, 0, len(sp.BeadIDs))
		scopedBeadIDs := make([]string, 0, len(sp.BeadIDs))
		seenID := make(map[string]bool, len(sp.BeadIDs))
		for _, id := range sp.BeadIDs {
			if seenID[id] {
				continue
			}
			iss, ok := issueByID[id]
			if !ok {
				continue
			}
			seenID[id] = true
			scopedBeadIDs = append(scopedBeadIDs, id)
			sprintIssues = append(sprintIssues, iss)
		}
		if len(sprintIssues) == 0 {
			continue
		}
		scopedSprint := sp
		scopedSprint.BeadIDs = scopedBeadIDs
		burndown := analysis.ComputeSprintBurndown(&scopedSprint, sprintIssues, now)
		if burndown.TotalIssues == 0 {
			continue
		}
		atRisk := analysis.DetectAtRiskWithReadiness(graphIssues, &scopedSprint, readiness, now, atRiskThresholds)
		atRiskIDs := make([]string, 0, len(atRisk))
		for _, ar := range atRisk {
			if _, ok := issueByID[ar.ID]; ok {
				atRiskIDs = append(atRiskIDs, ar.ID)
			}
		}
		startStr := ""
		if !sp.StartDate.IsZero() {
			startStr = sp.StartDate.UTC().Format("2006-01-02")
		}
		endStr := ""
		if !sp.EndDate.IsZero() {
			endStr = sp.EndDate.UTC().Format("2006-01-02")
		}
		projStr := ""
		if burndown.ProjectedComplete != nil && !burndown.ProjectedComplete.IsZero() {
			projStr = burndown.ProjectedComplete.UTC().Format("2006-01-02")
		}
		pctComplete := 0.0
		if burndown.TotalIssues > 0 {
			pctComplete = float64(burndown.CompletedIssues) / float64(burndown.TotalIssues) * 100.0
		}
		name := strings.TrimSpace(sp.Name)
		if name == "" {
			name = sp.ID
		}
		return &export.ReportSprintSummary{
			SprintID:        sp.ID,
			Name:            name,
			StartDate:       startStr,
			EndDate:         endStr,
			TotalIssues:     burndown.TotalIssues,
			CompletedIssues: burndown.CompletedIssues,
			RemainingIssues: burndown.RemainingIssues,
			PercentComplete: pctComplete,
			DaysRemaining:   burndown.RemainingDays,
			OnTrack:         burndown.OnTrack,
			ProjectedDate:   projStr,
			AtRiskCount:     len(atRiskIDs),
			AtRiskIssueIDs:  atRiskIDs,
		}
	}
	return nil
}

// buildReportBaselineDriftSummary builds a saved-baseline drift summary (or a
// proactive-alerts summary when allowProactiveWithoutBaseline is true and active
// scoped alerts exist without a saved baseline) for Markdown/HTML/JSON reports
// and priority/agent briefs (W33-4, W41-4).
func buildReportBaselineDriftSummary(ctx RobotContext, res *drift.Result, visibleIDs map[string]bool, allowProactiveWithoutBaseline bool) *export.ReportDriftSummary {
	if res == nil {
		return nil
	}
	var bl *baseline.Baseline
	if baselinePath, err := ctx.BaselinePathOrDefault(); err == nil && baselinePath != "" && baseline.Exists(baselinePath) {
		if loaded, loadErr := baseline.Load(baselinePath); loadErr == nil && loaded != nil {
			bl = loaded
		}
	}
	if bl == nil && !allowProactiveWithoutBaseline {
		return nil
	}
	sevRank := func(s drift.Severity) int {
		switch s {
		case drift.SeverityCritical:
			return 0
		case drift.SeverityWarning:
			return 1
		default:
			return 2
		}
	}
	filtered := make([]drift.Alert, 0, len(res.Alerts))
	for _, al := range res.Alerts {
		if visibleIDs != nil {
			if (al.IssueID != "" && !visibleIDs[al.IssueID]) ||
				(al.RelatedIssueID != "" && !visibleIDs[al.RelatedIssueID]) {
				continue
			}
		}
		filtered = append(filtered, al)
	}
	if bl == nil && len(filtered) == 0 {
		return nil
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		return sevRank(filtered[i].Severity) < sevRank(filtered[j].Severity)
	})
	crit, warn, info := 0, 0, 0
	topAlerts := make([]export.ReportDriftAlert, 0, min(len(filtered), 5))
	for _, al := range filtered {
		switch al.Severity {
		case drift.SeverityCritical:
			crit++
		case drift.SeverityWarning:
			warn++
		default:
			info++
		}
		if len(topAlerts) < 5 {
			topAlerts = append(topAlerts, export.ReportDriftAlert{
				Severity:       string(al.Severity),
				Type:           string(al.Type),
				IssueID:        al.IssueID,
				RelatedIssueID: al.RelatedIssueID,
				Message:        al.Message,
				ActionCommand:  al.ActionCommand,
			})
		}
	}
	if bl == nil {
		return &export.ReportDriftSummary{
			ProactiveOnly: true,
			HasDrift:      len(filtered) > 0,
			CriticalCount: crit,
			WarningCount:  warn,
			InfoCount:     info,
			TopAlerts:     topAlerts,
		}
	}
	createdAt := ""
	if !bl.CreatedAt.IsZero() {
		createdAt = bl.CreatedAt.UTC().Format("2006-01-02")
	}
	skippedReasons := make([]string, 0, len(res.SkippedChecks))
	seenSkip := make(map[string]bool, len(res.SkippedChecks))
	for _, sc := range res.SkippedChecks {
		reason := strings.TrimSpace(sc.Reason)
		if reason == "" {
			reason = string(sc.Type)
		}
		if reason != "" && !seenSkip[reason] {
			seenSkip[reason] = true
			skippedReasons = append(skippedReasons, reason)
		}
	}
	return &export.ReportDriftSummary{
		BaselineCommit:      bl.CommitSHA,
		BaselineCreatedAt:   createdAt,
		HasDrift:            res.HasDrift && len(filtered) > 0,
		CriticalCount:       crit,
		WarningCount:        warn,
		InfoCount:           info,
		SkippedChecksCount:  len(res.SkippedChecks),
		SkippedCheckReasons: skippedReasons,
		TopAlerts:           topAlerts,
	}
}

func computeScopedLabelCascades(graphIssues []model.Issue, readiness *model.ReadinessIndex, candidateIDs, visibleIDs map[string]bool, now time.Time, limit int) []analysis.BlockageCascadeResult {
	if len(graphIssues) == 0 || limit <= 0 {
		return nil
	}
	// P24A-1: Restrict cross-label flow inputs strictly to visible/candidate issues so
	// hidden-repo or out-of-scope labels never leak into AffectedLabels or TotalImpact,
	// while retaining the full-graph readiness index for authoritative blocker checks.
	flowIssues := graphIssues
	if visibleIDs != nil || candidateIDs != nil {
		scoped := make([]model.Issue, 0, len(graphIssues))
		for _, iss := range graphIssues {
			if visibleIDs != nil && !visibleIDs[iss.ID] {
				continue
			}
			if candidateIDs != nil && !candidateIDs[iss.ID] {
				continue
			}
			scoped = append(scoped, iss)
		}
		flowIssues = scoped
	}
	if len(flowIssues) == 0 {
		return nil
	}
	flowCfg := analysis.DefaultLabelHealthConfig()
	crossFlow := analysis.ComputeCrossLabelFlowWithScope(flowIssues, flowCfg, nil)
	cascadeRes := analysis.ComputeBlockageCascadeAtWithScope(flowIssues, crossFlow, flowCfg, now.UTC(), readiness, nil)
	cascades := make([]analysis.BlockageCascadeResult, 0, len(cascadeRes.Cascades))
	for _, cas := range cascadeRes.Cascades {
		if cas.TotalImpact <= 0 || len(cas.AffectedLabels) == 0 {
			continue
		}
		if len(cas.Recommendations) > 0 && visibleIDs != nil {
			filtered := make([]analysis.UnblockRecommendation, 0, len(cas.Recommendations))
			for _, u := range cas.Recommendations {
				if visibleIDs[u.IssueID] {
					filtered = append(filtered, u)
				}
			}
			cas.Recommendations = filtered
		}
		cascades = append(cascades, cas)
	}
	sort.Slice(cascades, func(i, j int) bool {
		if cascades[i].TotalImpact != cascades[j].TotalImpact {
			return cascades[i].TotalImpact > cascades[j].TotalImpact
		}
		if cascades[i].BlockedCount != cascades[j].BlockedCount {
			return cascades[i].BlockedCount > cascades[j].BlockedCount
		}
		return cascades[i].SourceLabel < cascades[j].SourceLabel
	})
	if len(cascades) > limit {
		cascades = cascades[:limit]
	}
	return cascades
}

// populatePriorityBriefExecutiveData attaches scoped Global Backlog Capacity (Graham bounds),
// Priority Misalignment Alerts, Cycle Break Suggestions, Hygiene Suggestions, Cross-Label Cascades,
// Active Sprint Progress, Baseline Drift, and Cross-Repo Flow to priority/agent brief configs.
func populatePriorityBriefExecutiveData(config *export.PriorityBriefConfig, ctx RobotContext, workDir string, driftResult *drift.Result, feedbackWeights *analysis.Weights, includeInactive, forceFullAnalysis bool, maxResults int, now time.Time) {
	if config == nil {
		return
	}
	graphIssues := ctx.GraphIssues()
	if len(graphIssues) == 0 {
		return
	}
	velocityIssues := ctx.VelocityIssues()
	if len(velocityIssues) == 0 {
		velocityIssues = graphIssues
	}
	analyzer := ctx.GraphAnalyzer()
	if analyzer == nil {
		return
	}
	analyzer.SetNow(now)
	if feedbackWeights != nil {
		analyzer.SetWeights(*feedbackWeights)
	}
	if forceFullAnalysis {
		fullCfg := analysis.FullAnalysisConfig()
		analyzer.SetConfig(&fullCfg)
	}
	stats := analyzer.Analyze()

	visibleIDs := make(map[string]bool, len(graphIssues))
	openIssues := make([]model.Issue, 0, len(graphIssues))
	for _, iss := range graphIssues {
		if ctx.CandidateIDs != nil && !ctx.CandidateIDs[iss.ID] {
			continue
		}
		visibleIDs[iss.ID] = true
		if !iss.Status.IsClosed() && !iss.Status.IsTombstone() && !iss.IsTemplate && !iss.Pinned && iss.Status != model.StatusPinned && !iss.Ephemeral {
			openIssues = append(openIssues, iss)
		}
	}

	if len(openIssues) > 0 {
		g1 := analysis.ComputeGrahamBounds(openIssues, velocityIssues, &stats, 1, now.UTC())
		if g1.TotalMinutes > 0 {
			g2 := analysis.ComputeGrahamBounds(openIssues, velocityIssues, &stats, 2, now.UTC())
			g4 := analysis.ComputeGrahamBounds(openIssues, velocityIssues, &stats, 4, now.UTC())
			parPct := float64(max(0, g1.TotalMinutes-g1.CriticalPathMinutes)) / float64(g1.TotalMinutes) * 100.0
			var critIDs []string
			for _, id := range g1.CriticalPathIDs {
				if visibleIDs[id] {
					critIDs = append(critIDs, id)
				}
			}
			config.GlobalCapacity = &export.PriorityBriefCapacity{
				OpenCount:           len(openIssues),
				TotalMinutes:        g1.TotalMinutes,
				CriticalPathMinutes: g1.CriticalPathMinutes,
				ParallelizablePct:   parPct,
				Days1Agent:          g1.GrahamMinDays,
				Days2AgentsMin:      g2.GrahamMinDays,
				Days2AgentsMax:      g2.GrahamMaxDays,
				Days4AgentsMin:      g4.GrahamMinDays,
				Days4AgentsMax:      g4.GrahamMaxDays,
				CriticalPathIDs:     critIDs,
			}
		}
	}

	limit := 5
	if maxResults > 0 {
		limit = maxResults
	}
	config.MaxPriorityAlerts = limit
	config.MaxCycleBreaks = limit
	config.MaxSuggestions = limit
	config.MaxLabelCascades = limit

	selectionMode := analysis.SelectionReadyLeaf
	if includeInactive {
		selectionMode = analysis.SelectionAllScopedCandidates
	}
	eligiblePriorityIDs := analyzer.CandidateIssueSet(selectionMode)
	issueByIDForPrio := make(map[string]model.Issue, len(graphIssues))
	for _, iss := range graphIssues {
		issueByIDForPrio[iss.ID] = iss
	}
	recs := analyzer.GenerateRecommendationsFromStats(&stats, analysis.DefaultThresholds())
	for _, rec := range recs {
		if visibleIDs[rec.IssueID] && eligiblePriorityIDs[rec.IssueID] {
			iss, ok := issueByIDForPrio[rec.IssueID]
			attachPriorityRecommendationAction(&rec, iss, ok, ctx)
			config.PriorityRecommendations = append(config.PriorityRecommendations, rec)
			if len(config.PriorityRecommendations) >= limit {
				break
			}
		}
	}

	advCfg := analysis.DefaultAdvancedInsightsConfig()
	advCfg.TopKSetLimit = limit
	advCfg.ParallelCutLimit = limit
	advCfg.KPathsLimit = limit
	advCfg.CycleBreakLimit = limit
	if cycles := stats.Cycles(); len(cycles) > 0 && ctx.CandidateIDs != nil {
		totalEdges := 0
		for _, c := range cycles {
			totalEdges += len(c)
		}
		advCfg.CycleBreakLimit = max(limit, totalEdges)
	}
	if adv := analyzer.GenerateAdvancedInsightsFromStats(&stats, advCfg); adv != nil {
		gateCycleBreakActions(adv.CycleBreak, ctx)
		if adv.CycleBreak != nil {
			for _, cb := range adv.CycleBreak.Suggestions {
				if visibleIDs[cb.EdgeFrom] && visibleIDs[cb.EdgeTo] {
					config.CycleBreaks = append(config.CycleBreaks, cb)
					if len(config.CycleBreaks) >= limit {
						break
					}
				}
			}
		}
		if adv.TopKSet != nil && len(adv.TopKSet.Items) > 0 {
			for _, item := range adv.TopKSet.Items {
				if !visibleIDs[item.ID] {
					continue
				}
				cloned := item
				if len(item.Unblocks) > 0 {
					kept := make([]string, 0, len(item.Unblocks))
					for _, uid := range item.Unblocks {
						if visibleIDs[uid] {
							kept = append(kept, uid)
						}
					}
					cloned.Unblocks = kept
					if len(kept) != len(item.Unblocks) || ctx.CandidateIDs != nil {
						cloned.MarginalGain = len(kept)
					}
				}
				if cloned.MarginalGain <= 0 && len(cloned.Unblocks) == 0 {
					continue
				}
				config.TopKItems = append(config.TopKItems, cloned)
				config.TopKTotalGain += cloned.MarginalGain
				if len(config.TopKItems) >= limit {
					break
				}
			}
		}
		if adv.ParallelCut != nil && len(adv.ParallelCut.Suggestions) > 0 {
			for _, pc := range adv.ParallelCut.Suggestions {
				if !visibleIDs[pc.ID] {
					continue
				}
				clonedPC := pc
				if len(pc.EnabledTracks) > 0 {
					keptTracks := make([]string, 0, len(pc.EnabledTracks))
					for _, tid := range pc.EnabledTracks {
						if visibleIDs[tid] {
							keptTracks = append(keptTracks, tid)
						}
					}
					clonedPC.EnabledTracks = keptTracks
					if len(keptTracks) != len(pc.EnabledTracks) || ctx.CandidateIDs != nil {
						clonedPC.ParallelGain = len(keptTracks) - 1
					}
				}
				if clonedPC.ParallelGain <= 0 {
					continue
				}
				config.ParallelCut = append(config.ParallelCut, clonedPC)
				if len(config.ParallelCut) >= limit {
					break
				}
			}
		}
		if adv.KPaths != nil && len(adv.KPaths.Paths) > 0 {
			for _, p := range adv.KPaths.Paths {
				if len(p.IssueIDs) < 2 {
					continue
				}
				allVis := true
				for _, id := range p.IssueIDs {
					if !visibleIDs[id] {
						allVis = false
						break
					}
				}
				if allVis {
					config.KPaths = append(config.KPaths, p)
					if len(config.KPaths) >= limit {
						break
					}
				}
			}
		}
	}

	// W32-5: Scoped Hygiene Suggestions & Cross-Label Blockage Cascades for Priority/Agent Briefs.
	scopedIssues := make([]model.Issue, 0, len(visibleIDs))
	for _, iss := range graphIssues {
		if visibleIDs[iss.ID] {
			scopedIssues = append(scopedIssues, iss)
		}
	}
	if len(scopedIssues) > 0 {
		sugCfg := analysis.DefaultSuggestAllConfig()
		sugCfg.MinConfidence = 0.6
		sugCfg.MaxSuggestions = max(limit*3, 15)
		sugCfg.CandidateIDs = visibleIDs
		if sugSet := analysis.GenerateAllSuggestionsAt(graphIssues, sugCfg, ctx.DataHash, now.UTC()); len(sugSet.Suggestions) > 0 {
			stripSugActions := !ctx.claimsProven() || ctx.AsOf != "" || ctx.AsOfCommit != ""
			for _, sug := range sugSet.Suggestions {
				if visibleIDs[sug.TargetBead] && (sug.RelatedBead == "" || visibleIDs[sug.RelatedBead]) {
					if stripSugActions {
						sug = sug.WithAction(nil)
					}
					config.Suggestions = append(config.Suggestions, sug)
					if len(config.Suggestions) >= limit {
						break
					}
				}
			}
		}
		config.LabelCascades = computeScopedLabelCascades(graphIssues, analyzer.Readiness(), ctx.CandidateIDs, visibleIDs, now.UTC(), limit)
		config.CrossRepoFlow = analysis.ComputeCrossRepoFlow(scopedIssues, visibleIDs)
		config.ActiveSprint = buildReportActiveSprintSummary(ctx, workDir, scopedIssues, now.UTC())
		config.BaselineDrift = buildReportBaselineDriftSummary(ctx, driftResult, visibleIDs, false)
	}
}

// resolveExportFullGraphStats computes a full-graph Analyzer + GraphStats ONCE
// when exportIssues is a strict subset of ctx.GraphIssues() or ctx.VelocityIssues()
// (e.g., --pages-include-closed=false, --recipe, --label), eliminating duplicate
// full-graph analyses across drift alerts, sprints, labels, and forecast builders.
func resolveExportFullGraphStats(ctx RobotContext, exportIssues []model.Issue, exportAnalyzer *analysis.Analyzer, exportStats *analysis.GraphStats, forceFullAnalysis bool) (*analysis.Analyzer, *analysis.GraphStats) {
	graphIssues := ctx.GraphIssues()
	velocityIssues := ctx.VelocityIssues()
	needsFull := ctx.CandidateIDs != nil || len(exportIssues) < len(graphIssues) || len(exportIssues) < len(velocityIssues)
	if !needsFull && exportStats != nil {
		return exportAnalyzer, exportStats
	}
	fullAnalyzer := ctx.GraphAnalyzer()
	if fullAnalyzer == nil {
		return exportAnalyzer, exportStats
	}
	if forceFullAnalysis {
		fullCfg := analysis.FullAnalysisConfig()
		fullAnalyzer.SetConfig(&fullCfg)
	}
	s := fullAnalyzer.Analyze()
	return fullAnalyzer, &s
}

func buildExportLabelsPayload(ctx RobotContext, exportIssues []model.Issue, stats *analysis.GraphStats, dataHash string, now time.Time) ([]byte, int, error) {
	if len(exportIssues) == 0 {
		return nil, 0, nil
	}
	visibleIDs := make(map[string]bool, len(exportIssues))
	exportedLabels := make(map[string]bool)
	for _, iss := range exportIssues {
		visibleIDs[iss.ID] = true
		for _, lbl := range iss.Labels {
			if lbl != "" {
				exportedLabels[lbl] = true
			}
		}
	}
	if len(exportedLabels) == 0 {
		return nil, 0, nil
	}
	graphIssues := ctx.GraphIssues()
	if len(graphIssues) == 0 {
		graphIssues = exportIssues
	}
	velocityIssues := ctx.VelocityIssues()
	if len(velocityIssues) == 0 {
		velocityIssues = graphIssues
	}
	readiness := ctx.Readiness
	if readiness == nil {
		readiness = model.NewReadinessIndex(graphIssues)
	}
	labelStats := stats
	if labelStats == nil || (len(exportIssues) < len(graphIssues) && labelStats.NodeCount < countUniqueIssueIDs(graphIssues)) {
		if fullAnalyzer := ctx.GraphAnalyzer(); fullAnalyzer != nil {
			if ctx.ForceFullAnalysis {
				fullCfg := analysis.FullAnalysisConfig()
				fullAnalyzer.SetConfig(&fullCfg)
			}
			s := fullAnalyzer.Analyze()
			labelStats = &s
		}
	}

	cfg := analysis.DefaultLabelHealthConfig()
	healthRes := analysis.ComputeAllLabelHealthWithScope(graphIssues, cfg, now.UTC(), labelStats, readiness, ctx.CandidateIDs)
	flowRes := analysis.ComputeCrossLabelFlowWithScope(graphIssues, cfg, ctx.CandidateIDs)
	attentionRes := analysis.ComputeLabelAttentionScoresWithScope(graphIssues, cfg, now.UTC(), readiness, ctx.CandidateIDs)
	histVelocity := analysis.ComputeAllHistoricalVelocity(velocityIssues, 4, now.UTC())

	attByLabel := make(map[string]analysis.LabelAttentionScore, len(attentionRes.Labels))
	for _, att := range attentionRes.Labels {
		attByLabel[att.Label] = att
	}

	// Filter cross-label flow edges strictly to exported labels AND exported issue IDs so
	// no excluded issue ID leaks into data/labels.json and every Flow/Health metric stays
	// internally consistent with the exported flow edges.
	filteredDeps := make([]analysis.LabelDependency, 0, len(flowRes.Dependencies))
	totalCross := 0
	outgoingByLabel := make(map[string]int)
	incomingByLabel := make(map[string]int)
	outgoingTargets := make(map[string]map[string]bool)
	incomingSources := make(map[string]map[string]bool)
	blockedExtIssues := make(map[string]map[string]bool)
	blockingExtIssues := make(map[string]map[string]bool)
	for _, dep := range flowRes.Dependencies {
		if !exportedLabels[dep.FromLabel] || !exportedLabels[dep.ToLabel] {
			continue
		}
		var keptPairs []analysis.BlockingPair
		keptBlockedSet := make(map[string]bool)
		if len(dep.BlockingPairs) > 0 {
			for _, pair := range dep.BlockingPairs {
				if !visibleIDs[pair.BlockerID] || !visibleIDs[pair.BlockedID] {
					continue
				}
				keptPairs = append(keptPairs, pair)
				keptBlockedSet[pair.BlockedID] = true
				if blockedExtIssues[dep.ToLabel] == nil {
					blockedExtIssues[dep.ToLabel] = make(map[string]bool)
				}
				blockedExtIssues[dep.ToLabel][pair.BlockedID] = true
				if blockingExtIssues[dep.FromLabel] == nil {
					blockingExtIssues[dep.FromLabel] = make(map[string]bool)
				}
				// Match pkg/analysis/label_health.go: BlockingExternal counts distinct external blocked issues.
				blockingExtIssues[dep.FromLabel][pair.BlockedID] = true
			}
		} else {
			for _, id := range dep.IssueIDs {
				if visibleIDs[id] {
					keptBlockedSet[id] = true
					if blockedExtIssues[dep.ToLabel] == nil {
						blockedExtIssues[dep.ToLabel] = make(map[string]bool)
					}
					blockedExtIssues[dep.ToLabel][id] = true
					if blockingExtIssues[dep.FromLabel] == nil {
						blockingExtIssues[dep.FromLabel] = make(map[string]bool)
					}
					blockingExtIssues[dep.FromLabel][id] = true
				}
			}
		}
		if len(keptBlockedSet) == 0 {
			continue
		}
		keptIDs := make([]string, 0, len(keptBlockedSet))
		for id := range keptBlockedSet {
			keptIDs = append(keptIDs, id)
		}
		sort.Strings(keptIDs)
		scopedDep := dep
		scopedDep.IssueIDs = keptIDs
		scopedDep.BlockingPairs = keptPairs
		if len(dep.BlockingPairs) > 0 {
			scopedDep.IssueCount = len(keptPairs)
		} else {
			scopedDep.IssueCount = len(keptIDs)
		}
		filteredDeps = append(filteredDeps, scopedDep)
		totalCross += scopedDep.IssueCount
		outgoingByLabel[scopedDep.FromLabel] += scopedDep.IssueCount
		incomingByLabel[scopedDep.ToLabel] += scopedDep.IssueCount
		if outgoingTargets[scopedDep.FromLabel] == nil {
			outgoingTargets[scopedDep.FromLabel] = make(map[string]bool)
		}
		outgoingTargets[scopedDep.FromLabel][scopedDep.ToLabel] = true
		if incomingSources[scopedDep.ToLabel] == nil {
			incomingSources[scopedDep.ToLabel] = make(map[string]bool)
		}
		incomingSources[scopedDep.ToLabel][scopedDep.FromLabel] = true
	}
	maxOut := 0
	for _, cnt := range outgoingByLabel {
		if cnt > maxOut {
			maxOut = cnt
		}
	}
	filteredBottlenecks := make([]string, 0)
	if maxOut > 0 {
		for lbl, cnt := range outgoingByLabel {
			if cnt == maxOut {
				filteredBottlenecks = append(filteredBottlenecks, lbl)
			}
		}
		sort.Strings(filteredBottlenecks)
	}
	filteredFlowLabels := make([]string, 0, len(flowRes.Labels))
	for _, l := range flowRes.Labels {
		if exportedLabels[l] {
			filteredFlowLabels = append(filteredFlowLabels, l)
		}
	}
	flowLabelIndex := make(map[string]int, len(filteredFlowLabels))
	for idx, l := range filteredFlowLabels {
		flowLabelIndex[l] = idx
	}
	flowMatrix := make([][]int, len(filteredFlowLabels))
	for i := range flowMatrix {
		flowMatrix[i] = make([]int, len(filteredFlowLabels))
	}
	for _, dep := range filteredDeps {
		fromIdx, okFrom := flowLabelIndex[dep.FromLabel]
		toIdx, okTo := flowLabelIndex[dep.ToLabel]
		if okFrom && okTo {
			flowMatrix[fromIdx][toIdx] = dep.IssueCount
		}
	}
	flowOut := analysis.CrossLabelFlow{
		Labels:              filteredFlowLabels,
		FlowMatrix:          flowMatrix,
		Dependencies:        filteredDeps,
		BottleneckLabels:    filteredBottlenecks,
		TotalCrossLabelDeps: totalCross,
	}

	exportedIDSet := make(map[string]bool, len(exportIssues))
	for _, iss := range exportIssues {
		exportedIDSet[iss.ID] = true
	}

	graphIssueByID := buildGraphIssueMap(graphIssues)
	cascadeRes := analysis.ComputeBlockageCascadeAtWithScope(graphIssues, flowOut, cfg, now.UTC(), readiness, ctx.CandidateIDs)
	var exportCascades []exportLabelCascade
	for _, c := range cascadeRes.Cascades {
		if !exportedLabels[c.SourceLabel] || c.TotalImpact <= 0 {
			continue
		}
		affectedSet := make(map[string]bool)
		for _, lvl := range c.CascadeLevels {
			for _, le := range lvl.Labels {
				if exportedLabels[le.Label] && le.Label != c.SourceLabel {
					affectedSet[le.Label] = true
				}
			}
		}
		if len(affectedSet) == 0 {
			continue
		}
		affected := make([]string, 0, len(affectedSet))
		for lbl := range affectedSet {
			affected = append(affected, lbl)
		}
		sort.Strings(affected)
		var recs []exportLabelUnblock
		for _, rec := range c.Recommendations {
			if !exportedIDSet[rec.IssueID] || (rec.Label != "" && !exportedLabels[rec.Label]) {
				continue
			}
			var claimable, notReady bool
			var acts *model.IssueActions
			if iss, ok := graphIssueByID[rec.IssueID]; ok {
				claimable, notReady, acts = annotateIssueReadinessAndActions(iss, readiness, ctx, now.UTC())
			}
			recs = append(recs, exportLabelUnblock{
				IssueID:       rec.IssueID,
				IssueTitle:    rec.IssueTitle,
				Label:         rec.Label,
				UnblocksCount: rec.UnblocksCount,
				CascadeDepth:  rec.CascadeDepth,
				Reason:        rec.Reason,
				Claimable:     claimable,
				NotReady:      notReady,
				Actions:       acts,
			})
			if len(recs) >= 3 {
				break
			}
		}
		exportCascades = append(exportCascades, exportLabelCascade{
			SourceLabel:     c.SourceLabel,
			BlockedCount:    c.BlockedCount,
			TotalImpact:     c.TotalImpact,
			MaxDepth:        len(c.CascadeLevels),
			AffectedLabels:  affected,
			Recommendations: recs,
		})
		if len(exportCascades) >= 6 {
			break
		}
	}
	var exportTopUnblocks []exportLabelUnblock
	seenTopUnblock := make(map[string]bool)
	for _, rec := range cascadeRes.TopUnblocks {
		if !exportedIDSet[rec.IssueID] || (rec.Label != "" && !exportedLabels[rec.Label]) || seenTopUnblock[rec.IssueID] {
			continue
		}
		seenTopUnblock[rec.IssueID] = true
		var claimable, notReady bool
		var acts *model.IssueActions
		if iss, ok := graphIssueByID[rec.IssueID]; ok {
			claimable, notReady, acts = annotateIssueReadinessAndActions(iss, readiness, ctx, now.UTC())
		}
		exportTopUnblocks = append(exportTopUnblocks, exportLabelUnblock{
			IssueID:       rec.IssueID,
			IssueTitle:    rec.IssueTitle,
			Label:         rec.Label,
			UnblocksCount: rec.UnblocksCount,
			CascadeDepth:  rec.CascadeDepth,
			Reason:        rec.Reason,
			Claimable:     claimable,
			NotReady:      notReady,
			Actions:       acts,
		})
		if len(exportTopUnblocks) >= 6 {
			break
		}
	}

	cooccurrence := analysis.GetLabelCooccurrence(exportIssues)

	sortedKeys := func(m map[string]bool) []string {
		if len(m) == 0 {
			return nil
		}
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}

	entries := make([]exportLabelIntelEntry, 0, len(healthRes.Labels))
	healthyCount, warningCount, criticalCount := 0, 0, 0
	for _, lh := range healthRes.Labels {
		if !exportedLabels[lh.Label] {
			continue
		}
		att := attByLabel[lh.Label]
		inLabels := sortedKeys(incomingSources[lh.Label])
		outLabels := sortedKeys(outgoingTargets[lh.Label])
		inDeps := incomingByLabel[lh.Label]
		outDeps := outgoingByLabel[lh.Label]
		scopedFlow := lh.Flow
		scopedFlow.IncomingDeps = inDeps
		scopedFlow.OutgoingDeps = outDeps
		scopedFlow.IncomingLabels = inLabels
		scopedFlow.OutgoingLabels = outLabels
		scopedFlow.BlockedByExternal = len(blockedExtIssues[lh.Label])
		scopedFlow.BlockingExternal = len(blockingExtIssues[lh.Label])
		flowScore := 100 - (inDeps * 5)
		if flowScore < 0 {
			flowScore = 0
		} else if flowScore > 100 {
			flowScore = 100
		}
		scopedFlow.FlowScore = flowScore
		healthScore := analysis.ComputeCompositeHealth(lh.Velocity.VelocityScore, lh.Freshness.FreshnessScore, scopedFlow.FlowScore, lh.Criticality.CriticalityScore, cfg)
		healthLevel := analysis.HealthLevelFromScore(healthScore)
		switch healthLevel {
		case analysis.HealthLevelHealthy:
			healthyCount++
		case analysis.HealthLevelWarning:
			warningCount++
		case analysis.HealthLevelCritical:
			criticalCount++
		}
		var weeklyClosed []int
		if hv, ok := histVelocity[lh.Label]; ok && len(hv.WeeklyVelocity) > 0 {
			// WeeklyVelocity is newest-first (index 0 = current week); reverse to chronological left-to-right.
			weeklyClosed = make([]int, len(hv.WeeklyVelocity))
			for idx := range hv.WeeklyVelocity {
				weeklyClosed[len(hv.WeeklyVelocity)-1-idx] = hv.WeeklyVelocity[idx].Closed
			}
		}
		var coocList []exportLabelCooccurrence
		if peers := cooccurrence[lh.Label]; len(peers) > 0 {
			for peerLbl, cnt := range peers {
				if peerLbl == lh.Label || cnt <= 0 || !exportedLabels[peerLbl] {
					continue
				}
				coocList = append(coocList, exportLabelCooccurrence{Label: peerLbl, Count: cnt})
			}
			sort.Slice(coocList, func(i, j int) bool {
				if coocList[i].Count != coocList[j].Count {
					return coocList[i].Count > coocList[j].Count
				}
				return coocList[i].Label < coocList[j].Label
			})
			if len(coocList) > 5 {
				coocList = coocList[:5]
			}
		}
		topCoreID := ""
		if sg := analysis.ComputeLabelSubgraph(exportIssues, lh.Label); !sg.IsEmpty() {
			pr := analysis.ComputeLabelPageRank(sg)
			for _, ri := range pr.TopIssues {
				if ri.IsCore && exportedIDSet[ri.ID] {
					topCoreID = ri.ID
					break
				}
			}
		}
		exportVel := lh.Velocity
		exportVel.Historical = nil
		entries = append(entries, exportLabelIntelEntry{
			Label:             lh.Label,
			IssueCount:        lh.IssueCount,
			OpenCount:         lh.OpenCount,
			ClosedCount:       lh.ClosedCount,
			BlockedCount:      lh.Blocked,
			Health:            healthScore,
			HealthLevel:       healthLevel,
			AttentionScore:    att.AttentionScore,
			NormalizedScore:   att.NormalizedScore,
			AttentionRank:     att.Rank,
			ClosedLast7Days:   lh.Velocity.ClosedLast7Days,
			ClosedLast30Days:  lh.Velocity.ClosedLast30Days,
			TrendDirection:    lh.Velocity.TrendDirection,
			WeeklyClosed:      weeklyClosed,
			StaleCount:        lh.Freshness.StaleCount,
			IncomingDeps:      inDeps,
			OutgoingDeps:      outDeps,
			IncomingLabels:    inLabels,
			OutgoingLabels:    outLabels,
			CooccurringLabels: coocList,
			TopCoreIssueID:    topCoreID,
			CriticalPathCount: lh.Criticality.CriticalPathCount,
			Velocity:          exportVel,
			Freshness:         lh.Freshness,
			Flow:              scopedFlow,
			Criticality:       lh.Criticality,
		})
	}
	if len(entries) == 0 {
		return nil, 0, nil
	}
	sort.Slice(entries, func(i, j int) bool {
		ri, rj := entries[i].AttentionRank, entries[j].AttentionRank
		if ri > 0 && rj > 0 && ri != rj {
			return ri < rj
		}
		if entries[i].Health != entries[j].Health {
			return entries[i].Health < entries[j].Health
		}
		return entries[i].Label < entries[j].Label
	})
	// Reassign contiguous 1..N attention ranks after filtering to exported labels.
	for i := range entries {
		entries[i].AttentionRank = i + 1
	}

	if dataHash == "" {
		dataHash = analysis.ComputeDataHash(exportIssues)
	}
	doc := exportLabelsDocument{
		GeneratedAt:   now.UTC(),
		TotalLabels:   len(entries),
		HealthyCount:  healthyCount,
		WarningCount:  warningCount,
		CriticalCount: criticalCount,
		Labels:        entries,
		Flow:          flowOut,
		Cascades:      exportCascades,
		TopUnblocks:   exportTopUnblocks,
	}
	envCtx := ctx
	envCtx.Command = "robot-label-health"
	wrapped, err := withEnvelope(envCtx.EnvelopeWithHash(dataHash), doc)
	if err != nil {
		return nil, 0, err
	}
	raw, err := json.Marshal(wrapped)
	if err != nil {
		return nil, 0, err
	}
	return raw, len(entries), nil
}

type exportGlobalCapacity struct {
	OpenCount             int      `json:"open_count"`
	TotalMinutes          int      `json:"total_minutes"`
	CriticalPathMinutes   int      `json:"critical_path_minutes"`
	ParallelizablePct     float64  `json:"parallelizable_pct"`
	VelocityMinutesPerDay float64  `json:"velocity_minutes_per_day"`
	Days1Agent            float64  `json:"days_1_agent"`
	Days2AgentsMin        float64  `json:"days_2_agents_min"`
	Days2AgentsMax        float64  `json:"days_2_agents_max"`
	Days4AgentsMin        float64  `json:"days_4_agents_min"`
	Days4AgentsMax        float64  `json:"days_4_agents_max"`
	CriticalPathIDs       []string `json:"critical_path_ids,omitempty"`
}

type exportForecastDocument struct {
	GeneratedAt             time.Time                         `json:"generated_at"`
	GlobalCapacity          *exportGlobalCapacity             `json:"global_capacity,omitempty"`
	PriorityRecommendations []analysis.PriorityRecommendation `json:"priority_recommendations,omitempty"`
}

func buildExportForecastPayload(ctx RobotContext, exportIssues []model.Issue, stats *analysis.GraphStats, dataHash string, includeInactive bool, now time.Time) ([]byte, *analysis.ETAContext, error) {
	if len(exportIssues) == 0 {
		return nil, nil, nil
	}
	graphIssues := ctx.GraphIssues()
	if len(graphIssues) == 0 {
		graphIssues = exportIssues
	}
	velocityIssues := ctx.VelocityIssues()
	if len(velocityIssues) == 0 {
		velocityIssues = graphIssues
	}
	readiness := ctx.Readiness
	if readiness == nil {
		readiness = model.NewReadinessIndex(graphIssues)
	}

	// Preserve identical-units velocity invariant when exportIssues omits closed or neighbor issues;
	// reuse caller-supplied fullStats when already computed over the full graph.
	capStats := stats
	if capStats == nil || ((len(exportIssues) < len(velocityIssues) || len(exportIssues) < len(graphIssues)) && capStats.NodeCount < countUniqueIssueIDs(graphIssues)) {
		if fullAnalyzer := ctx.GraphAnalyzer(); fullAnalyzer != nil {
			if ctx.ForceFullAnalysis {
				fullCfg := analysis.FullAnalysisConfig()
				fullAnalyzer.SetConfig(&fullCfg)
			}
			s := fullAnalyzer.Analyze()
			capStats = &s
		}
	}
	etaCtx := analysis.NewETAContext(velocityIssues, capStats, now.UTC())

	visibleIDs := make(map[string]bool, len(exportIssues))
	openIssues := make([]model.Issue, 0, len(exportIssues))
	for _, iss := range exportIssues {
		visibleIDs[iss.ID] = true
		if !iss.Status.IsClosed() && !iss.Status.IsTombstone() && !iss.IsTemplate && !iss.Pinned && iss.Status != model.StatusPinned && !iss.Ephemeral {
			openIssues = append(openIssues, iss)
		}
	}

	var globalCap *exportGlobalCapacity
	if len(openIssues) > 0 {
		g1 := analysis.ComputeGrahamBounds(openIssues, velocityIssues, capStats, 1, now.UTC())
		if g1.TotalMinutes > 0 {
			g2 := analysis.ComputeGrahamBounds(openIssues, velocityIssues, capStats, 2, now.UTC())
			g4 := analysis.ComputeGrahamBounds(openIssues, velocityIssues, capStats, 4, now.UTC())
			parPct := 0.0
			if g1.TotalMinutes > 0 {
				parMin := max(0, g1.TotalMinutes-g1.CriticalPathMinutes)
				parPct = float64(parMin) / float64(g1.TotalMinutes) * 100.0
			}
			critIDs := g1.CriticalPathIDs
			if len(critIDs) > 8 {
				critIDs = critIDs[:8]
			}
			globalCap = &exportGlobalCapacity{
				OpenCount:             len(openIssues),
				TotalMinutes:          g1.TotalMinutes,
				CriticalPathMinutes:   g1.CriticalPathMinutes,
				ParallelizablePct:     parPct,
				VelocityMinutesPerDay: g1.VelocityMinutesPerDay,
				Days1Agent:            g1.GrahamMinDays,
				Days2AgentsMin:        g2.GrahamMinDays,
				Days2AgentsMax:        g2.GrahamMaxDays,
				Days4AgentsMin:        g4.GrahamMinDays,
				Days4AgentsMax:        g4.GrahamMaxDays,
				CriticalPathIDs:       critIDs,
			}
		}
	}

	recAnalyzer := analysis.NewAnalyzer(graphIssues)
	recAnalyzer.SetNow(now.UTC())
	recAnalyzer.SetReadinessScope(readiness, visibleIDs)
	if ctx.RecipeUnblockIDs != nil {
		recAnalyzer.SetUnblockScope(ctx.RecipeUnblockIDs)
	}
	if _, fbWeights := loadRobotFeedbackForContext(ctx); fbWeights != nil {
		recAnalyzer.SetWeights(*fbWeights)
	}
	selectionMode := analysis.SelectionReadyLeaf
	if includeInactive {
		selectionMode = analysis.SelectionAllScopedCandidates
	}
	eligibleRecIDs := recAnalyzer.CandidateIssueSet(selectionMode)
	graphByID := make(map[string]model.Issue, len(graphIssues))
	for _, iss := range graphIssues {
		graphByID[iss.ID] = iss
	}
	recs := recAnalyzer.GenerateRecommendationsFromStats(capStats, analysis.DefaultThresholds())
	filteredRecs := make([]analysis.PriorityRecommendation, 0, min(len(recs), 20))
	for _, rec := range recs {
		if !visibleIDs[rec.IssueID] || !eligibleRecIDs[rec.IssueID] || rec.CurrentPriority == rec.SuggestedPriority {
			continue
		}
		iss, ok := graphByID[rec.IssueID]
		attachPriorityRecommendationAction(&rec, iss, ok, ctx)
		filteredRecs = append(filteredRecs, rec)
		if len(filteredRecs) >= 20 {
			break
		}
	}

	if globalCap == nil && len(filteredRecs) == 0 {
		return nil, etaCtx, nil
	}
	if dataHash == "" {
		dataHash = analysis.ComputeDataHash(exportIssues)
	}
	doc := exportForecastDocument{
		GeneratedAt:             now.UTC(),
		GlobalCapacity:          globalCap,
		PriorityRecommendations: filteredRecs,
	}
	envCtx := ctx
	envCtx.Command = "robot-forecast"
	wrapped, err := withEnvelope(envCtx.EnvelopeWithHash(dataHash), doc)
	if err != nil {
		return nil, etaCtx, err
	}
	raw, err := json.Marshal(wrapped)
	if err != nil {
		return nil, etaCtx, err
	}
	return raw, etaCtx, nil
}

package analysis

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Dicklesworthstone/beads_viewer/pkg/model"
)

// DependencySuggestionConfig configures dependency suggestion generation
type DependencySuggestionConfig struct {
	// MinKeywordOverlap is the minimum number of shared keywords to suggest
	// Default: 2
	MinKeywordOverlap int

	// ExactMatchBonus is the confidence bonus for exact keyword matches
	// Default: 0.15
	ExactMatchBonus float64

	// LabelOverlapBonus is the confidence bonus per shared label
	// Default: 0.1
	LabelOverlapBonus float64

	// MinConfidence is the minimum confidence to report
	// Default: 0.5
	MinConfidence float64

	// MaxSuggestions limits the number of suggestions
	// Default: 20
	MaxSuggestions int

	// IgnoreExistingDeps skips pairs that already have dependencies
	// Default: true
	IgnoreExistingDeps bool
}

// DefaultDependencySuggestionConfig returns sensible defaults
func DefaultDependencySuggestionConfig() DependencySuggestionConfig {
	return DependencySuggestionConfig{
		MinKeywordOverlap:  2,
		ExactMatchBonus:    0.15,
		LabelOverlapBonus:  0.1,
		MinConfidence:      0.5,
		MaxSuggestions:     20,
		IgnoreExistingDeps: true,
	}
}

// DependencyMatch represents a potential dependency relationship
type DependencyMatch struct {
	From           string   `json:"from"`
	To             string   `json:"to"`
	Confidence     float64  `json:"confidence"`
	SharedKeywords []string `json:"shared_keywords"`
	SharedLabels   []string `json:"shared_labels,omitempty"`
	Reason         string   `json:"reason"`
}

// DetectMissingDependencies analyzes issues for potential missing dependencies
// Optimized with inverted index to avoid O(N^2) comparisons.
func DetectMissingDependencies(issues []model.Issue, config DependencySuggestionConfig) []Suggestion {
	return detectMissingDependencies(issues, config, nil)
}

// detectMissingDependencies is DetectMissingDependencies with an optional
// admit check. Matches are offered to admit in final order, after the existing
// cycle check; only admitted matches become suggestions and count toward
// MaxSuggestions, so the scan stops as soon as enough are admitted.
func detectMissingDependencies(issues []model.Issue, config DependencySuggestionConfig, admit func(fromID, toID string) bool) []Suggestion {
	if len(issues) < 2 || config.MaxSuggestions <= 0 {
		return nil
	}

	// 1. Build Inverted Index and Precompute Data
	keywords := make([][]string, len(issues))
	// issueLabels maps to set for fast overlap check
	issueLabels := make(map[int]map[string]bool, len(issues))
	// existingDeps maps to set for fast check
	existingDeps := make(map[int]map[int]bool, len(issues))

	// index[keyword] -> list of issue indices
	index := make(map[string][]int)

	for i := range issues {
		// Keywords
		kws := extractKeywords(issues[i].Title, issues[i].Description)
		keywords[i] = kws

		// Only index if we have enough keywords to possibly match
		if len(kws) >= config.MinKeywordOverlap {
			for _, w := range kws {
				index[w] = append(index[w], i)
			}
		}

		// Labels
		lbls := make(map[string]bool, len(issues[i].Labels))
		for _, l := range issues[i].Labels {
			lbls[strings.ToLower(l)] = true
		}
		issueLabels[i] = lbls

		// Existing Deps (store indices for speed)
		// We need a way to map ID -> Index.
		// Since we iterate by index, let's build ID map first.
	}

	// Build ID -> Index map
	idToIndex := make(map[string]int, len(issues))
	for i, issue := range issues {
		idToIndex[issue.ID] = i
	}

	// Fill existingDeps and blockingAdj for O(V+E) boundary-aware cycle checks
	blockingAdj := make([][]int, len(issues))
	for i, issue := range issues {
		deps := make(map[int]bool)
		for _, dep := range issue.Dependencies {
			if dep != nil {
				if idx, ok := idToIndex[dep.DependsOnID]; ok {
					deps[idx] = true
					if dep.Type.IsBlocking() {
						blockingAdj[i] = append(blockingAdj[i], idx)
					}
				}
			}
		}
		existingDeps[i] = deps
	}

	var matches []DependencyMatch

	// 2. Iterate and Find Candidates
	for i := range issues {
		if len(keywords[i]) < config.MinKeywordOverlap {
			continue
		}

		// candidateIdx -> match count
		overlaps := make(map[int]int)
		for _, w := range keywords[i] {
			for _, matchIdx := range index[w] {
				if matchIdx > i { // Avoid duplicates and self
					overlaps[matchIdx]++
				}
			}
		}

		// 3. Evaluate Candidates
		for j, overlap := range overlaps {
			if overlap < config.MinKeywordOverlap {
				continue
			}

			// Check existing deps
			if config.IgnoreExistingDeps {
				if existingDeps[i][j] || existingDeps[j][i] {
					continue
				}
			}

			issue1 := &issues[i]
			issue2 := &issues[j]

			// Skip closed-like issues (no dependency suggestions for completed/tombstoned work)
			if isClosedLikeStatus(issue1.Status) || isClosedLikeStatus(issue2.Status) {
				continue
			}

			// Find shared keywords (we have count, need actual words for display)
			// Intersection of keywords[i] and keywords[j]
			sharedKW := intersectKeywords(keywords[i], keywords[j])

			// Find shared labels
			sharedLabels := findSharedKeys(issueLabels[i], issueLabels[j])

			// Calculate confidence
			baseConf := float64(len(sharedKW)) * 0.1
			if baseConf > 0.5 {
				baseConf = 0.5
			}

			// Check for exact title mentions / ID mentions
			title1Lower := strings.ToLower(issue1.Title)
			title2Lower := strings.ToLower(issue2.Title)
			id1Lower := strings.ToLower(issue1.ID)
			id2Lower := strings.ToLower(issue2.ID)
			desc1Lower := strings.ToLower(issue1.Description)
			desc2Lower := strings.ToLower(issue2.Description)

			// ID mentioned
			if containsExactIssueID(desc2Lower, id1Lower) || containsExactIssueID(desc1Lower, id2Lower) {
				baseConf += config.ExactMatchBonus * 2
			}

			// Treat title overlap symmetrically so confidence does not depend on
			// the input slice order.
			if titleContainsKeyword(title2Lower, keywords[i]) ||
				titleContainsKeyword(title1Lower, keywords[j]) {
				baseConf += config.ExactMatchBonus
			}

			// Label overlap bonus
			baseConf += float64(len(sharedLabels)) * config.LabelOverlapBonus

			if baseConf > 0.95 {
				baseConf = 0.95
			}

			if baseConf < config.MinConfidence {
				continue
			}

			// Determine direction with a total ordering. Older work is treated as
			// the prerequisite; creation-time ties prefer higher priority, then ID.
			// This makes contradictory age/priority signals deterministic instead
			// of allowing the caller's slice order to reverse the suggestion.
			var from, to *model.Issue
			if dependencyPrerequisiteLess(issue1, issue2) {
				from, to = issue2, issue1
			} else {
				from, to = issue1, issue2
			}

			reason := fmt.Sprintf("%d shared keywords", len(sharedKW))
			if len(sharedLabels) > 0 {
				reason += fmt.Sprintf(", %d shared labels", len(sharedLabels))
			}

			matches = append(matches, DependencyMatch{
				From:           from.ID,
				To:             to.ID,
				Confidence:     baseConf,
				SharedKeywords: sharedKW,
				SharedLabels:   sharedLabels,
				Reason:         reason,
			})
		}
	}

	// Sort by confidence and convert up to MaxSuggestions non-cycle-forming matches
	sortMatchesByConfidence(matches)

	capHint := len(matches)
	if capHint > config.MaxSuggestions {
		capHint = config.MaxSuggestions
	}
	suggestions := make([]Suggestion, 0, capHint)
	visitedGen := make([]int, len(issues))
	gen := 0
	for _, match := range matches {
		if len(suggestions) >= config.MaxSuggestions {
			break
		}
		fromIdx, okFrom := idToIndex[match.From]
		toIdx, okTo := idToIndex[match.To]
		if !okFrom || !okTo {
			continue
		}
		gen++
		if canReachBlockingIndex(blockingAdj, toIdx, fromIdx, visitedGen, gen) {
			continue
		}
		if admit != nil && !admit(match.From, match.To) {
			continue
		}
		sug := NewSuggestion(
			SuggestionMissingDependency,
			match.From,
			fmt.Sprintf("May depend on %s", match.To),
			match.Reason,
			match.Confidence,
		).WithRelatedBead(match.To).
			WithMetadata("shared_keywords", match.SharedKeywords).
			withMutationAction(issues[fromIdx], model.MutationAddDependency, &issues[toIdx], "")

		if len(match.SharedLabels) > 0 {
			sug = sug.WithMetadata("shared_labels", match.SharedLabels)
		}

		suggestions = append(suggestions, sug)
	}

	return suggestions
}

func canReachBlockingIndex(adj [][]int, startIdx, targetIdx int, visited []int, gen int) bool {
	if startIdx == targetIdx {
		return true
	}
	stack := []int{startIdx}
	visited[startIdx] = gen
	for len(stack) > 0 {
		curr := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, next := range adj[curr] {
			if next == targetIdx {
				return true
			}
			if visited[next] != gen {
				visited[next] = gen
				stack = append(stack, next)
			}
		}
	}
	return false
}

func titleContainsKeyword(titleLower string, keywords []string) bool {
	for _, word := range keywords {
		if len(word) >= 5 && strings.Contains(titleLower, word) {
			return true
		}
	}
	return false
}

// containsExactIssueID reports a case-normalized ID token, not a raw prefix.
// A substring check treats bv-42 as an exact mention inside bv-420 and can turn
// ordinary keyword overlap into a high-confidence dependency false positive.
func containsExactIssueID(text, id string) bool {
	if id == "" {
		return false
	}
	for searchFrom := 0; searchFrom <= len(text)-len(id); {
		relative := strings.Index(text[searchFrom:], id)
		if relative < 0 {
			return false
		}
		start := searchFrom + relative
		end := start + len(id)
		beforeIsID := false
		if start > 0 {
			r, _ := utf8.DecodeLastRuneInString(text[:start])
			beforeIsID = isIssueIDRune(r)
		}
		afterIsID := false
		if end < len(text) {
			r, _ := utf8.DecodeRuneInString(text[end:])
			afterIsID = isIssueIDRune(r)
		}
		if !beforeIsID && !afterIsID {
			return true
		}
		searchFrom = start + 1
	}
	return false
}

func dependencyPrerequisiteLess(a, b *model.Issue) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	if a.Priority != b.Priority {
		return a.Priority < b.Priority
	}
	return a.ID < b.ID
}

// isIssueIDRune reports whether r can be part of an issue ID token, which is
// what containsExactIssueID uses to decide that a match is a whole ID.
func isIssueIDRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '-' || r == '_' || r == '.'
}

// findSharedKeys returns keys present in both maps
func findSharedKeys(m1, m2 map[string]bool) []string {
	var shared []string
	for k := range m1 {
		if m2[k] {
			shared = append(shared, k)
		}
	}
	sort.Strings(shared)
	return shared
}

// sortMatchesByConfidence sorts matches by confidence (highest first)
// Uses sort.Slice for O(n log n) performance instead of bubble sort O(n²)
func sortMatchesByConfidence(matches []DependencyMatch) {
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Confidence != matches[j].Confidence {
			return matches[i].Confidence > matches[j].Confidence
		}
		if matches[i].From != matches[j].From {
			return matches[i].From < matches[j].From
		}
		return matches[i].To < matches[j].To
	})
}

// DependencySuggestionDetector provides stateful dependency suggestion detection
type DependencySuggestionDetector struct {
	config DependencySuggestionConfig
}

// NewDependencySuggestionDetector creates a new detector with the given config
func NewDependencySuggestionDetector(config DependencySuggestionConfig) *DependencySuggestionDetector {
	return &DependencySuggestionDetector{
		config: config,
	}
}

// Detect finds missing dependency suggestions
func (d *DependencySuggestionDetector) Detect(issues []model.Issue) []Suggestion {
	return DetectMissingDependencies(issues, d.config)
}

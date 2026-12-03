// Package export provides SQLite-based data export for static viewer deployment.
//
// This file implements the SQLiteExporter which exports bv's issue data to a SQLite
// database optimized for client-side querying with sql.js WASM.
package export

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	urlpath "path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Dicklesworthstone/beads_viewer/internal/env"
	"github.com/Dicklesworthstone/beads_viewer/pkg/analysis"
	"github.com/Dicklesworthstone/beads_viewer/pkg/model"

	_ "modernc.org/sqlite"
)

// SQLiteExporter exports bv data to a SQLite database for static deployment.
type SQLiteExporter struct {
	Issues        []*model.Issue
	Deps          []*model.Dependency
	Metrics       map[string]*model.IssueMetrics
	Stats         *analysis.GraphStats
	Triage        *analysis.TriageResult
	Config        SQLiteExportConfig
	gitHash       string
	readiness     *model.ReadinessIndex
	readinessAt   time.Time
	hasHybridWasm bool
}

// NewSQLiteExporter creates a new exporter with the given data.
// The third parameter may be either:
//   - map[string]*model.IssueMetrics (explicit metrics)
//   - *analysis.GraphStats (for computed metrics)
//
// This keeps backward compatibility with legacy call sites/tests.
func NewSQLiteExporter(issues []*model.Issue, deps []*model.Dependency, metricsOrStats interface{}, triage *analysis.TriageResult) *SQLiteExporter {
	exp := &SQLiteExporter{
		Issues: issues,
		Deps:   deps,
		Triage: triage,
		Config: DefaultSQLiteExportConfig(),
	}
	switch v := metricsOrStats.(type) {
	case map[string]*model.IssueMetrics:
		exp.Metrics = v
	case map[string]model.IssueMetrics:
		m := make(map[string]*model.IssueMetrics, len(v))
		for k, val := range v {
			valCopy := val
			m[k] = &valCopy
		}
		exp.Metrics = m
	case *analysis.GraphStats:
		exp.Stats = v
	case nil:
		// nothing
	default:
		// ignore unsupported type to avoid panics in callers
	}
	return exp
}

// SetGitHash sets the git commit hash for export metadata.
func (e *SQLiteExporter) SetGitHash(hash string) {
	e.gitHash = hash
}

// Export writes the SQLite database and supporting files to the output directory.
func (e *SQLiteExporter) Export(outputDir string) error {
	bundle, err := OpenBundle(outputDir)
	if err != nil {
		return err
	}
	defer bundle.Close()
	return e.ExportBundle(bundle)
}

// ExportBundle writes a complete database and its supporting files through an
// already opened bundle, preserving that directory boundary for the caller.
func (e *SQLiteExporter) ExportBundle(bundle *Bundle) error {
	e.readiness = e.Config.Readiness
	if e.readiness == nil {
		// Standalone callers may supply relationships on issues, separately in
		// Deps, or both. Copy slices before combining so export never mutates
		// caller-owned issues. Repeated edges do not change readiness.
		source := make([]model.Issue, 0, len(e.Issues))
		positions := make(map[string]int, len(e.Issues))
		for _, issue := range e.Issues {
			if issue == nil {
				continue
			}
			copyIssue := *issue
			copyIssue.Dependencies = append([]*model.Dependency(nil), issue.Dependencies...)
			positions[issue.ID] = len(source)
			source = append(source, copyIssue)
		}
		for _, dep := range e.Deps {
			if dep != nil {
				if pos, exists := positions[dep.IssueID]; exists {
					source[pos].Dependencies = append(source[pos].Dependencies, dep)
				}
			}
		}
		e.readiness = model.NewReadinessIndex(source)
	}
	e.readinessAt = e.Config.ReadinessAt
	if e.readinessAt.IsZero() {
		if ts, ok := sourceDateEpochTime(); ok {
			e.readinessAt = ts
		} else {
			e.readinessAt = time.Now().UTC()
		}
	} else {
		e.readinessAt = e.readinessAt.UTC()
	}

	// Create data subdirectory for JSON outputs
	dataDir := "data"
	if err := bundle.root.MkdirAll(dataDir, 0755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	e.hasHybridWasm = bundleHasHybridWasm(bundle)

	dbPath := "beads.sqlite3"

	// Build a separate snapshot so readers never lock an in-progress export or
	// observe a partial database. Construction or publication failures preserve
	// the previous snapshot. SQLite opens its database by pathname, so construct
	// it in a private OS temporary directory instead of reopening a path below
	// the project-controlled export tree. Publication streams through os.Root.
	temporaryDir, err := os.MkdirTemp("", "bv-export-db-*")
	if err != nil {
		return fmt.Errorf("create temporary database directory: %w", err)
	}
	defer os.RemoveAll(temporaryDir)
	// SQLite applies its normal creation mode and the caller's umask. The
	// private parent keeps the unfinished database and journal inaccessible.
	temporaryPath := filepath.Join(temporaryDir, "beads.sqlite3")

	// Open database
	db, err := sql.Open("sqlite", temporaryPath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	dbClosed := false
	defer func() {
		if !dbClosed {
			db.Close()
		}
	}()

	// Create schema
	if err := CreateSchema(db); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}

	// Insert issues
	if err := e.insertIssues(db); err != nil {
		return fmt.Errorf("insert issues: %w", err)
	}

	// Insert dependencies
	if err := e.insertDependencies(db); err != nil {
		return fmt.Errorf("insert dependencies: %w", err)
	}

	// Insert comments (bv-52)
	if err := e.insertComments(db); err != nil {
		return fmt.Errorf("insert comments: %w", err)
	}

	// Insert metrics
	if err := e.insertMetrics(db); err != nil {
		return fmt.Errorf("insert metrics: %w", err)
	}

	// Insert triage recommendations
	if err := e.insertTriageRecommendations(db); err != nil {
		return fmt.Errorf("insert triage: %w", err)
	}

	// Create FTS index (modernc.org/sqlite has FTS5 built-in)
	if err := CreateFTSIndex(db); err != nil {
		// Defensive: log to stderr (never stdout) and continue if FTS5 creation fails
		fmt.Fprintf(os.Stderr, "Warning: FTS5 not available: %v\n", err)
	}

	// Create materialized views
	if err := CreateMaterializedViews(db); err != nil {
		return fmt.Errorf("create materialized views: %w", err)
	}
	if err := e.populateOverviewReadiness(db); err != nil {
		return fmt.Errorf("populate overview readiness: %w", err)
	}

	// Populate additional overview metrics (cycle flags)
	if err := e.populateOverviewMetrics(db); err != nil {
		return fmt.Errorf("populate overview metrics: %w", err)
	}

	// Insert metadata
	if err := e.insertMeta(db); err != nil {
		return fmt.Errorf("insert meta: %w", err)
	}

	// Optimize database
	if err := OptimizeDatabase(db, e.Config.PageSize); err != nil {
		return fmt.Errorf("optimize database: %w", err)
	}

	// Close database before chunking (mark as closed so defer doesn't double-close)
	if err := db.Close(); err != nil {
		return fmt.Errorf("close database: %w", err)
	}
	dbClosed = true
	snapshot, err := os.Open(temporaryPath)
	if err != nil {
		return fmt.Errorf("open completed database: %w", err)
	}
	defer snapshot.Close()
	if err := bundle.writeFile(dbPath, 0o644, func(w io.Writer) error {
		_, err := io.Copy(w, snapshot)
		return err
	}); err != nil {
		return fmt.Errorf("publish database: %w", err)
	}

	// Write robot JSON outputs
	if e.Config.IncludeRobotOutputs {
		if err := e.writeRobotOutputs(bundle, dataDir); err != nil {
			return fmt.Errorf("write robot outputs: %w", err)
		}
	}

	// Write pre-computed graph layout for fast client-side rendering
	if err := e.writeGraphLayout(bundle, dataDir); err != nil {
		return fmt.Errorf("write graph layout: %w", err)
	}

	// Chunk if needed
	if err := e.chunkIfNeeded(bundle, dbPath); err != nil {
		return fmt.Errorf("chunk database: %w", err)
	}

	return nil
}

// insertIssues inserts all issues into the database.
func (e *SQLiteExporter) insertIssues(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT INTO issues (id, title, description, design, acceptance_criteria, notes, status, priority, issue_type, assignee, labels, created_at, updated_at, closed_at, due_date, defer_until, external_ref, estimated_minutes, created_by, close_reason, source_repo, is_template, pinned, ephemeral)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, issue := range e.Issues {
		labels := "[]"
		if len(issue.Labels) > 0 {
			labelsJSON, _ := json.Marshal(issue.Labels)
			labels = string(labelsJSON)
		}

		var closedAt *string
		if issue.ClosedAt != nil {
			s := issue.ClosedAt.Format(time.RFC3339)
			closedAt = &s
		}
		var dueDate *string
		if issue.DueDate != nil {
			s := issue.DueDate.UTC().Format(time.RFC3339)
			dueDate = &s
		}
		var deferUntil *string
		if issue.DeferUntil != nil {
			s := issue.DeferUntil.Format(time.RFC3339)
			deferUntil = &s
		}
		var externalRef *string
		if issue.ExternalRef != nil && *issue.ExternalRef != "" {
			s := *issue.ExternalRef
			externalRef = &s
		}
		var estimatedMinutes *int
		if issue.EstimatedMinutes != nil {
			v := *issue.EstimatedMinutes
			estimatedMinutes = &v
		}
		var createdBy *string
		if issue.CreatedBy != "" {
			s := issue.CreatedBy
			createdBy = &s
		}
		var closeReason *string
		if issue.CloseReason != "" {
			s := issue.CloseReason
			closeReason = &s
		}
		var sourceRepo *string
		if issue.SourceRepo != "" {
			s := issue.SourceRepo
			sourceRepo = &s
		}

		_, err := stmt.Exec(
			issue.ID,
			issue.Title,
			issue.Description,
			issue.Design,
			issue.AcceptanceCriteria,
			issue.Notes,
			string(issue.Status),
			issue.Priority,
			string(issue.IssueType),
			issue.Assignee,
			labels,
			issue.CreatedAt.Format(time.RFC3339),
			issue.UpdatedAt.Format(time.RFC3339),
			closedAt,
			dueDate,
			deferUntil,
			externalRef,
			estimatedMinutes,
			createdBy,
			closeReason,
			sourceRepo,
			boolToInt(issue.IsTemplate),
			boolToInt(issue.Pinned),
			boolToInt(issue.Ephemeral),
		)
		if err != nil {
			return fmt.Errorf("insert issue %s: %w", issue.ID, err)
		}
	}

	return tx.Commit()
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// insertDependencies inserts all dependencies into the database.
func (e *SQLiteExporter) insertDependencies(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT INTO dependencies (issue_id, depends_on_id, type)
		VALUES (?, ?, ?)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, dep := range e.Deps {
		if dep == nil {
			continue
		}
		_, err := stmt.Exec(dep.IssueID, dep.DependsOnID, string(dep.Type))
		if err != nil {
			return fmt.Errorf("insert dependency %s->%s: %w", dep.IssueID, dep.DependsOnID, err)
		}
	}

	return tx.Commit()
}

// insertComments inserts all comments for all issues (bv-52).
func (e *SQLiteExporter) insertComments(db *sql.DB) error {
	// Count total comments first
	totalComments := 0
	for _, issue := range e.Issues {
		totalComments += len(issue.Comments)
	}
	if totalComments == 0 {
		return nil // No comments to insert
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT INTO comments (id, issue_id, author, text, created_at)
		VALUES (?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, issue := range e.Issues {
		for _, comment := range issue.Comments {
			if comment == nil {
				continue
			}
			// Use composite ID (issue_id:comment_id) to avoid UNIQUE constraint
			// violations when exporting workspaces with multiple repos (bv-76).
			// Comment.ID is a string (UUIDv7 in beads v1.0+, integer-as-string
			// in legacy data), so format with %s.
			compositeID := fmt.Sprintf("%s:%s", issue.ID, comment.ID)
			_, err := stmt.Exec(
				compositeID,
				issue.ID,
				comment.Author,
				comment.Text,
				comment.CreatedAt.Format(time.RFC3339),
			)
			if err != nil {
				return fmt.Errorf("insert comment %s for issue %s: %w", comment.ID, issue.ID, err)
			}
		}
	}

	return tx.Commit()
}

// insertMetrics inserts computed graph metrics for all issues.
func (e *SQLiteExporter) activeBetweennessMap() map[string]float64 {
	if e.Stats == nil {
		return nil
	}
	hasClosed := false
	activeByID := make(map[string]model.Issue, len(e.Issues))
	modelIssues := make([]model.Issue, 0, len(e.Issues))
	for _, issue := range e.Issues {
		if issue == nil {
			continue
		}
		modelIssues = append(modelIssues, *issue)
		if issue.Status.IsClosed() || issue.Status.IsTombstone() {
			hasClosed = true
			continue
		}
		cloned := *issue
		cloned.Dependencies = nil
		activeByID[issue.ID] = cloned
	}
	if !hasClosed {
		return e.Stats.Betweenness()
	}
	if len(activeByID) == 0 {
		return nil
	}
	if canReusePrepopulatedActiveStats(e.Stats, modelIssues, e.Deps, true, false, false) {
		return e.Stats.ActiveBetweenness()
	}
	seenEdges := make(map[[2]string]bool)
	activeEdges := 0
	addDep := func(fromID, toID string, depType model.DependencyType) {
		if !depType.IsBlocking() {
			return
		}
		if _, okFrom := activeByID[fromID]; !okFrom {
			return
		}
		if _, okTo := activeByID[toID]; !okTo {
			return
		}
		key := [2]string{fromID, toID}
		if seenEdges[key] {
			return
		}
		seenEdges[key] = true
		iss := activeByID[fromID]
		iss.Dependencies = append(iss.Dependencies, &model.Dependency{
			IssueID:     fromID,
			DependsOnID: toID,
			Type:        depType,
		})
		activeByID[fromID] = iss
		activeEdges++
	}
	for _, dep := range e.Deps {
		if dep != nil {
			addDep(dep.IssueID, dep.DependsOnID, dep.Type)
		}
	}
	for _, issue := range e.Issues {
		if issue == nil || issue.Status.IsClosed() || issue.Status.IsTombstone() {
			continue
		}
		for _, dep := range issue.Dependencies {
			if dep != nil {
				fromID := dep.IssueID
				if fromID == "" {
					fromID = issue.ID
				}
				addDep(fromID, dep.DependsOnID, dep.Type)
			}
		}
	}
	ids := make([]string, 0, len(activeByID))
	for id := range activeByID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	activeIssues := make([]model.Issue, 0, len(ids))
	for _, id := range ids {
		activeIssues = append(activeIssues, activeByID[id])
	}
	cfg := analysis.ConfigForSize(len(activeIssues), activeEdges)
	cfg.ComputePageRank = false
	cfg.ComputeHITS = false
	cfg.ComputeEigenvector = false
	cfg.ComputeCriticalPath = false
	cfg.ComputeCycles = false
	cfg.ComputeKCore = false
	cfg.ComputeArticulation = false
	cfg.ComputeSlack = false
	stats := analysis.NewAnalyzer(activeIssues).AnalyzeWithConfig(cfg)
	return stats.Betweenness()
}

func (e *SQLiteExporter) insertMetrics(db *sql.DB) error {
	// Get triage scores if available (prefer AllScores so #11+ candidates retain scores)
	triageScores := e.buildTriageScoresMap()
	if e.Stats == nil && len(e.Metrics) == 0 && len(triageScores) == 0 && e.Config.ETAContext == nil {
		return nil // No stats, precomputed metrics, triage scores, or ETA context available
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT INTO issue_metrics (issue_id, pagerank, betweenness, eigenvector, critical_path_depth, triage_score, blocks_count, blocked_by_count, eta_days, eta_date, eta_confidence, risk_score, risk_explanation)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	// Resolve velocity-calibrated ETA context for active issues (preferring caller-supplied
	// full-graph ETAContext so scoped/open-only exports retain historical velocity calibration).
	etaCtx := e.resolveETAContext()
	etaColsFor := func(issue *model.Issue) (any, any, any) {
		if etaCtx == nil || issue == nil || issue.Status.IsClosed() || issue.Status.IsTombstone() ||
			issue.IsTemplate || issue.Pinned || issue.Status == model.StatusPinned || issue.Ephemeral {
			return nil, nil, nil
		}
		est := etaCtx.EstimateForIssue(*issue, 1)
		if est.ETADate.IsZero() || est.EstimatedDays <= 0 {
			return nil, nil, nil
		}
		return est.EstimatedDays, est.ETADate.UTC().Format(time.RFC3339), est.Confidence
	}

	// Build status lookup so dep counts can ignore satisfied (closed/
	// tombstoned) endpoints, and so dangling refs (an edge whose other
	// end isn't in this export's issue universe) are excluded — keeping
	// these counts consistent with the materialized view, which uses
	// `JOIN issues i2 ON ...` for the same lists and therefore drops
	// any edge whose endpoint isn't a known issue (bv-issue#143/#144).
	statusByID := make(map[string]model.Status, len(e.Issues))
	for _, issue := range e.Issues {
		if issue == nil {
			continue
		}
		statusByID[issue.ID] = issue.Status
	}
	// isActiveCounterpart returns true when `id` is a known issue that
	// is neither closed nor tombstoned. Unknown ids return false so a
	// dangling dep edge doesn't get counted on either side.
	isActiveCounterpart := func(id string) bool {
		s, ok := statusByID[id]
		if !ok {
			return false
		}
		return !s.IsClosed() && !s.IsTombstone()
	}

	// Build dependency lookup maps. Count an edge only when *both*
	// endpoints are active issues — closing a blocker drops its
	// dependents' blocked_by_count to zero (the user-visible bug),
	// and a dep whose other end fell out of the export at all
	// shouldn't pad the counts above what the materialized view
	// surfaces.
	blocksCount := make(map[string]int)
	blockedByCount := make(map[string]int)
	for _, dep := range e.Deps {
		if dep == nil || !dep.Type.IsBlocking() {
			continue
		}
		// dep.IssueID depends on dep.DependsOnID, so:
		// - DependsOnID blocks IssueID
		// - IssueID is blocked by DependsOnID
		if !isActiveCounterpart(dep.DependsOnID) || !isActiveCounterpart(dep.IssueID) {
			continue
		}
		blocksCount[dep.DependsOnID]++
		blockedByCount[dep.IssueID]++
	}

	if e.Stats != nil {
		// Compute operational risk signals for active non-template/non-pinned issues,
		// merging deduplicated edges from e.Deps so programmatic callers pass full graph edges (P16B-6).
		riskMap := e.buildRiskSignalsMap()

		// Get metrics maps from stats (using active-subgraph betweenness when closed/tombstone issues exist)
		pageRankMap := e.Stats.PageRank()
		betweennessMap := e.activeBetweennessMap()
		eigenvectorMap := e.Stats.Eigenvector()
		criticalPathMap := e.Stats.CriticalPathScore()

		for _, issue := range e.Issues {
			if issue == nil {
				continue
			}
			id := issue.ID
			pr := pageRankMap[id]
			bw := 0.0
			if isActiveCounterpart(id) {
				bw = betweennessMap[id]
			}
			ev := eigenvectorMap[id]
			cp := int(criticalPathMap[id])
			score := triageScores[id]
			blocks := blocksCount[id]
			blockedBy := blockedByCount[id]
			etaDays, etaDate, etaConf := etaColsFor(issue)
			riskScore := 0.0
			var riskExplanation any
			if isActiveCounterpart(id) && !issue.IsTemplate && !issue.Pinned && issue.Status != model.StatusPinned && !issue.Ephemeral {
				if sig, ok := riskMap[id]; ok {
					riskScore = sig.CompositeRisk
					if sig.Explanation != "" {
						riskExplanation = sig.Explanation
					}
				}
			}

			_, err := stmt.Exec(id, pr, bw, ev, cp, score, blocks, blockedBy, etaDays, etaDate, etaConf, riskScore, riskExplanation)
			if err != nil {
				return fmt.Errorf("insert metrics for %s: %w", id, err)
			}
		}
	} else {
		// Insert explicit e.Metrics rows when e.Stats == nil
		inserted := make(map[string]struct{}, len(e.Issues))
		for _, issue := range e.Issues {
			if issue == nil {
				continue
			}
			id := issue.ID
			inserted[id] = struct{}{}
			var pr, bw float64
			var cp int
			score := triageScores[id]
			blocks := blocksCount[id]
			blockedBy := blockedByCount[id]
			if m := e.Metrics[id]; m != nil {
				pr = m.PageRank
				bw = m.Betweenness
				cp = m.CriticalPathDepth
				if m.TriageScore != 0 {
					score = m.TriageScore
				}
				if m.BlocksCount != 0 {
					blocks = m.BlocksCount
				}
				if m.BlockedByCount != 0 {
					blockedBy = m.BlockedByCount
				}
			}
			etaDays, etaDate, etaConf := etaColsFor(issue)

			_, err := stmt.Exec(id, pr, bw, 0.0, cp, score, blocks, blockedBy, etaDays, etaDate, etaConf, 0.0, nil)
			if err != nil {
				return fmt.Errorf("insert metrics for %s: %w", id, err)
			}
		}

		if len(e.Issues) == 0 {
			ids := make([]string, 0, len(e.Metrics))
			for id := range e.Metrics {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			for _, id := range ids {
				if _, seen := inserted[id]; seen {
					continue
				}
				m := e.Metrics[id]
				if m == nil {
					continue
				}
				score := m.TriageScore
				if score == 0 {
					score = triageScores[id]
				}
				blocks := m.BlocksCount
				if blocks == 0 {
					blocks = blocksCount[id]
				}
				blockedBy := m.BlockedByCount
				if blockedBy == 0 {
					blockedBy = blockedByCount[id]
				}
				if _, err := stmt.Exec(id, m.PageRank, m.Betweenness, 0.0, m.CriticalPathDepth, score, blocks, blockedBy, nil, nil, nil, 0.0, nil); err != nil {
					return fmt.Errorf("insert metrics for %s: %w", id, err)
				}
			}
		}
	}

	return tx.Commit()
}

// insertTriageRecommendations inserts triage recommendations.
func (e *SQLiteExporter) insertTriageRecommendations(db *sql.DB) error {
	if e.Triage == nil || len(e.Triage.Recommendations) == 0 {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT INTO triage_recommendations (issue_id, score, action, reasons, unblocks_ids, blocked_by_ids, breakdown)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, rec := range e.Triage.Recommendations {
		reasonsJSON, _ := json.Marshal(rec.Reasons)
		unblocksJSON, _ := json.Marshal(rec.UnblocksIDs)
		blockedByJSON, _ := json.Marshal(rec.BlockedBy)
		breakdownJSON, _ := json.Marshal(rec.Breakdown)

		_, err := stmt.Exec(
			rec.ID,
			rec.Score,
			rec.Action,
			string(reasonsJSON),
			string(unblocksJSON),
			string(blockedByJSON),
			string(breakdownJSON),
		)
		if err != nil {
			return fmt.Errorf("insert triage for %s: %w", rec.ID, err)
		}
	}

	return tx.Commit()
}

type compactIssueCommand struct {
	Shell            string `json:"shell,omitempty"`
	WorkingDirectory string `json:"working_directory,omitempty"`
}

type compactIssueActions struct {
	Tracker          string               `json:"tracker,omitempty"`
	LocalID          string               `json:"local_id,omitempty"`
	WorkingDirectory string               `json:"working_directory,omitempty"`
	Claim            *compactIssueCommand `json:"claim,omitempty"`
	Show             *compactIssueCommand `json:"show,omitempty"`
}

// exportActionGates derives fail-closed historical & claim-authority gates from
// Config.RobotEnvelope, matching GenerateInteractiveGraphHTML (W41-1).
func (e *SQLiteExporter) exportActionGates() (historical, claimsProven bool) {
	claimsProven = true
	if e.Config.RobotEnvelope != nil {
		claimsProven = false
		var asOfStr, asOfCommitStr string
		if raw, ok := e.Config.RobotEnvelope["as_of"]; ok {
			_ = json.Unmarshal(raw, &asOfStr)
		}
		if raw, ok := e.Config.RobotEnvelope["as_of_commit"]; ok {
			_ = json.Unmarshal(raw, &asOfCommitStr)
		}
		if strings.TrimSpace(asOfStr) != "" || strings.TrimSpace(asOfCommitStr) != "" {
			historical = true
		}
		if raw, ok := e.Config.RobotEnvelope["source_authority"]; ok {
			var sa struct {
				ClaimSafe *bool `json:"claim_safe"`
			}
			if json.Unmarshal(raw, &sa) == nil && sa.ClaimSafe != nil && *sa.ClaimSafe {
				claimsProven = true
			}
		}
	}
	if e.envelopeClaimsUnproven(e.Triage) {
		claimsProven = false
	}
	return historical, claimsProven
}

func encodeCompactIssueActions(issue *model.Issue, claimable, claimsProven, historical bool) string {
	if historical || issue == nil || issue.Origin == nil || issue.Status.IsClosed() || issue.Status.IsTombstone() {
		return ""
	}
	acts := issue.Actions(claimable && claimsProven)
	if !claimsProven {
		acts.Claim = nil
	}
	if acts.Claim == nil && acts.Show == nil {
		return ""
	}
	compact := compactIssueActions{
		Tracker:          acts.Tracker,
		LocalID:          issue.Origin.LocalID,
		WorkingDirectory: issue.Origin.WorkingDirectory,
	}
	if acts.Claim != nil && strings.TrimSpace(acts.Claim.Shell) != "" {
		compact.Claim = &compactIssueCommand{
			Shell:            acts.Claim.Shell,
			WorkingDirectory: acts.Claim.WorkingDirectory,
		}
	}
	if acts.Show != nil && strings.TrimSpace(acts.Show.Shell) != "" {
		compact.Show = &compactIssueCommand{
			Shell:            acts.Show.Shell,
			WorkingDirectory: acts.Show.WorkingDirectory,
		}
	}
	if compact.Claim == nil && compact.Show == nil {
		return ""
	}
	raw, err := json.Marshal(compact)
	if err != nil {
		return ""
	}
	return string(raw)
}

// populateOverviewReadiness records planning eligibility, not-ready flags, and
// authority-gated verified tracker actions at the export clock (W41-1).
// Visible graph edges alone cannot establish readiness: missing references,
// omitted prerequisites, inherited parent gates and deferral also matter.
func (e *SQLiteExporter) populateOverviewReadiness(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin readiness: %w", err)
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`UPDATE issue_overview_mv SET dependency_state = ?, is_actionable = ?, is_not_ready = ?, is_claimable = ?, actions_json = ? WHERE id = ?`)
	if err != nil {
		return fmt.Errorf("prepare readiness: %w", err)
	}
	defer stmt.Close()
	historical, claimsProven := e.exportActionGates()
	for _, issue := range e.Issues {
		if issue == nil {
			continue
		}
		isClosed := issue.Status.IsClosed() || issue.Status.IsTombstone()
		isWithheld := issue.IsTemplate || issue.Pinned || issue.Status == model.StatusPinned || issue.Ephemeral
		isNotReady := !isClosed && !isWithheld && e.readiness.IsNotReady(issue.ID)
		isClaimable := !historical && claimsProven && !isClosed && !isWithheld && e.readiness.Claimable(issue.ID, e.readinessAt)
		actionsJSON := encodeCompactIssueActions(issue, isClaimable, claimsProven, historical)
		if _, err := stmt.Exec(
			e.readiness.DependencyState(issue.ID),
			e.readiness.Ready(issue.ID, e.readinessAt),
			isNotReady,
			isClaimable,
			actionsJSON,
			issue.ID,
		); err != nil {
			return fmt.Errorf("update readiness for %s: %w", issue.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit readiness: %w", err)
	}
	return nil
}

// populateOverviewMetrics updates issue_overview_mv with metrics derived from graph analysis.
func (e *SQLiteExporter) populateOverviewMetrics(db *sql.DB) error {
	if e.Stats == nil {
		return nil
	}

	cycles := e.Stats.Cycles()
	if len(cycles) == 0 {
		return nil
	}

	cycleNodes := make(map[string]struct{})
	for _, cycle := range cycles {
		for _, id := range cycle {
			cycleNodes[id] = struct{}{}
		}
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`UPDATE issue_overview_mv SET in_cycle = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	cycleNodeIDs := make([]string, 0, len(cycleNodes))
	for id := range cycleNodes {
		cycleNodeIDs = append(cycleNodeIDs, id)
	}
	sort.Strings(cycleNodeIDs)

	for _, id := range cycleNodeIDs {
		if _, err := stmt.Exec(1, id); err != nil {
			return fmt.Errorf("update in_cycle for %s: %w", id, err)
		}
	}

	return tx.Commit()
}

// bundleHasHybridWasm reports whether the optional bv_hybrid_scorer WASM bundle
// was staged into the output bundle directory.
func bundleHasHybridWasm(bundle *Bundle) bool {
	if bundle != nil && bundle.root != nil {
		if info, err := bundle.root.Stat("wasm/bv_hybrid_scorer.js"); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func sourceDateEpochTime() (time.Time, bool) {
	rawEpoch := strings.TrimSpace(env.SourceDateEpoch.Get())
	if rawEpoch == "" {
		return time.Time{}, false
	}
	epoch, err := strconv.ParseInt(rawEpoch, 10, 64)
	if err != nil || epoch < 0 {
		return time.Time{}, false
	}
	return time.Unix(epoch, 0).UTC(), true
}

func (e *SQLiteExporter) exportTimestamp() time.Time {
	if e != nil && !e.readinessAt.IsZero() {
		return e.readinessAt.UTC()
	}
	if e != nil && !e.Config.ReadinessAt.IsZero() {
		return e.Config.ReadinessAt.UTC()
	}
	if ts, ok := sourceDateEpochTime(); ok {
		return ts
	}
	return time.Now().UTC()
}

// insertMeta inserts export metadata.
func (e *SQLiteExporter) insertMeta(db *sql.DB) error {
	meta := map[string]string{
		"version":          "1.0.0",
		"generated_at":     e.exportTimestamp().Format(time.RFC3339),
		"issue_count":      fmt.Sprintf("%d", len(e.Issues)),
		"dependency_count": fmt.Sprintf("%d", len(e.Deps)),
		"schema_version":   fmt.Sprintf("%d", SchemaVersion),
		"readiness_at":     e.exportTimestamp().Format(time.RFC3339Nano),
		"has_hybrid_wasm":  strconv.FormatBool(e.hasHybridWasm),
		"has_sprints":      strconv.FormatBool(e.Config.HasSprints),
		"has_suggestions":  strconv.FormatBool(e.Config.HasSuggestions),
		"has_history":      strconv.FormatBool(e.Config.HasHistory),
		"has_labels":       strconv.FormatBool(e.Config.HasLabels),
		"has_forecast":     strconv.FormatBool(e.Config.HasForecast),
		"has_diff":         strconv.FormatBool(e.Config.HasDiff),
		"has_drift":        strconv.FormatBool(e.Config.HasDrift),
	}

	if e.gitHash != "" {
		meta["git_commit"] = e.gitHash
	}
	if e.Config.Title != "" {
		meta["title"] = e.Config.Title
	}
	if trackerCLI := resolveExportTrackerCLIPtrs(e.Issues); trackerCLI != "" {
		meta["tracker_cli"] = trackerCLI
	}
	// P20B-1: Persist RobotEnvelope source authority & scope metadata directly in export_meta
	// so viewer.js getMeta() holds authoritative values synchronously before triage.json loads.
	for _, key := range []string{"source_kind", "as_of", "as_of_commit"} {
		if raw, ok := e.Config.RobotEnvelope[key]; ok && len(raw) > 0 {
			var strVal string
			if err := json.Unmarshal(raw, &strVal); err == nil && strVal != "" {
				meta[key] = strVal
			}
		}
	}
	if raw, ok := e.Config.RobotEnvelope["source_authority"]; ok && len(raw) > 0 && string(raw) != "null" {
		meta["source_authority"] = string(raw)
	}
	if _, claimsProven := e.exportActionGates(); !claimsProven {
		meta["claims_proven"] = "false"
	}
	if resolvedIDs := e.readiness.ResolvedIDs(); len(resolvedIDs) > 0 {
		resolved, err := json.Marshal(resolvedIDs)
		if err != nil {
			return fmt.Errorf("encode resolved issue IDs: %w", err)
		}
		meta["resolved_issue_ids"] = string(resolved)
	}

	// Metadata belongs to one snapshot. Commit it together to avoid partial
	// updates on failure and a separate durable commit for every key.
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin metadata: %w", err)
	}
	defer tx.Rollback()

	metaKeys := make([]string, 0, len(meta))
	for key := range meta {
		metaKeys = append(metaKeys, key)
	}
	sort.Strings(metaKeys)

	for _, key := range metaKeys {
		value := meta[key]
		if _, err := tx.Exec(`INSERT OR REPLACE INTO export_meta (key, value) VALUES (?, ?)`, key, value); err != nil {
			return fmt.Errorf("insert meta %s: %w", key, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit metadata: %w", err)
	}
	return nil
}

// writeRobotOutputs writes JSON files for robot outputs.
func (e *SQLiteExporter) writeRobotOutputs(bundle *Bundle, dataDir string) error {
	// Write triage output
	if e.Triage != nil {
		triageOut := *e.Triage
		if triageOut.RecommendationsByTrack == nil &&
			triageOut.RecommendationsByLabel == nil &&
			len(triageOut.Recommendations) > 0 &&
			len(e.Issues) > 0 {
			valueIssues := make([]model.Issue, 0, len(e.Issues))
			for _, iss := range e.Issues {
				if iss != nil {
					valueIssues = append(valueIssues, *iss)
				}
			}
			grouped := analysis.ComputeTriageWithOptionsAndTime(valueIssues, analysis.TriageOptions{
				GroupByTrack:   true,
				GroupByLabel:   true,
				ActionableOnly: true,
				Readiness:      e.Config.Readiness,
				UseFastConfig:  true,
				WaitForPhase2:  true,
			}, e.exportTimestamp())
			triageOut.RecommendationsByTrack = grouped.RecommendationsByTrack
			triageOut.RecommendationsByLabel = grouped.RecommendationsByLabel
		}
		historical, claimsProven := e.exportActionGates()
		if historical || !claimsProven {
			scrubExportTriage(&triageOut, historical)
		}
		if _, reproducible := sourceDateEpochTime(); reproducible {
			// Strip non-deterministic wall-clock compute timings so data/triage.json,
			// data/graph_layout.json, and coi-serviceworker.js OFFLINE_ASSETS stay
			// bit-identical under SOURCE_DATE_EPOCH.
			triageOut.Meta.ComputeTimeMs = 0
			zeroMetricStatusElapsed(&triageOut.Status)
		}
		var triagePayload any = &triageOut
		if e.Config.Feedback != nil || !claimsProven {
			var claimsProvenPtr *bool
			if !claimsProven {
				f := false
				claimsProvenPtr = &f
			}
			triagePayload = struct {
				analysis.TriageResult
				Feedback     *analysis.FeedbackJSON `json:"feedback,omitempty"`
				ClaimsProven *bool                  `json:"claims_proven,omitempty"`
			}{
				TriageResult: triageOut,
				Feedback:     e.Config.Feedback,
				ClaimsProven: claimsProvenPtr,
			}
		}
		if err := e.writeRobotJSON(bundle, filepath.Join(dataDir, "triage.json"), triagePayload); err != nil {
			return fmt.Errorf("write triage.json: %w", err)
		}

		// Also emit a compact project_health.json for fast robot consumption (using scrubbed triageOut!)
		if err := e.writeRobotJSON(bundle, filepath.Join(dataDir, "project_health.json"), triageOut.ProjectHealth); err != nil {
			return fmt.Errorf("write project_health.json: %w", err)
		}
	}

	// Write export metadata
	_, metaClaimsProven := e.exportActionGates()
	var metaClaimsProvenPtr *bool
	if !metaClaimsProven {
		f := false
		metaClaimsProvenPtr = &f
	}
	meta := ExportMeta{
		Version:        "1.0.0",
		GeneratedAt:    e.exportTimestamp(),
		GitCommit:      e.gitHash,
		IssueCount:     len(e.Issues),
		DepCount:       len(e.Deps),
		Title:          e.Config.Title,
		HasHybridWasm:  e.hasHybridWasm || bundleHasHybridWasm(bundle),
		HasSprints:     e.Config.HasSprints,
		HasSuggestions: e.Config.HasSuggestions,
		HasHistory:     e.Config.HasHistory,
		HasLabels:      e.Config.HasLabels,
		HasForecast:    e.Config.HasForecast,
		HasDiff:        e.Config.HasDiff,
		HasDrift:       e.Config.HasDrift,
		TrackerCLI:     resolveExportTrackerCLIPtrs(e.Issues),
		ClaimsProven:   metaClaimsProvenPtr,
	}
	if err := e.writeRobotJSON(bundle, filepath.Join(dataDir, "meta.json"), meta); err != nil {
		return fmt.Errorf("write meta.json: %w", err)
	}

	return nil
}

func mergeExportTrackerCLI(found string, origin *model.IssueOrigin) (string, bool) {
	if origin == nil {
		return "", false
	}
	t := strings.ToLower(strings.TrimSpace(origin.Tracker))
	if t != "br" && t != "bd" {
		return "", false
	}
	if found == "" {
		return t, true
	}
	if found != t {
		return "", false
	}
	return found, true
}

// resolveExportTrackerCLI returns "bd" or "br" when every issue carries a
// verified Origin agreeing on a single tracker CLI, or "" when unknown/mixed (W39-1).
func resolveExportTrackerCLI(issues []model.Issue) string {
	found := ""
	for i := range issues {
		var ok bool
		found, ok = mergeExportTrackerCLI(found, issues[i].Origin)
		if !ok {
			return ""
		}
	}
	return found
}

// resolveExportTrackerCLIPtrs is the pointer-slice counterpart of resolveExportTrackerCLI.
func resolveExportTrackerCLIPtrs(issues []*model.Issue) string {
	found := ""
	for _, iss := range issues {
		if iss == nil {
			continue
		}
		var ok bool
		found, ok = mergeExportTrackerCLI(found, iss.Origin)
		if !ok {
			return ""
		}
	}
	return found
}

func (e *SQLiteExporter) buildTriageScoresMap() map[string]float64 {
	triageScores := make(map[string]float64)
	if e.Triage == nil {
		return triageScores
	}
	if len(e.Triage.AllScores) > 0 {
		for id, score := range e.Triage.AllScores {
			triageScores[id] = score
		}
		return triageScores
	}
	for _, rec := range e.Triage.Recommendations {
		triageScores[rec.ID] = rec.Score
	}
	return triageScores
}

func (e *SQLiteExporter) envelopeClaimsUnproven(triage *analysis.TriageResult) bool {
	if raw, ok := e.Config.RobotEnvelope["source_authority"]; ok && len(raw) > 0 {
		var sa struct {
			ClaimSafe *bool `json:"claim_safe"`
		}
		if err := json.Unmarshal(raw, &sa); err == nil && sa.ClaimSafe != nil {
			return !*sa.ClaimSafe
		}
	}
	if triage != nil && triage.Commands.ClaimTop == "" && len(triage.QuickRef.TopPicks) == 0 && len(triage.Recommendations) > 0 {
		if !triage.Recommendations[0].Claimable && triage.Recommendations[0].Actions.UnavailableReason == "source authority is incomplete or stale" {
			return true
		}
	}
	return false
}

func suppressExportGroupedClaims(triage *analysis.TriageResult) {
	if triage == nil {
		return
	}
	triage.Commands.ClaimTop = ""
	triage.QuickRef.TopPicks = []analysis.TopPick{}
	triage.QuickWins = []analysis.QuickWin{}

	suppress := func(recs []analysis.Recommendation) []analysis.Recommendation {
		if recs == nil {
			return nil
		}
		cloned := append([]analysis.Recommendation(nil), recs...)
		for i := range cloned {
			cloned[i].Claimable = false
			cloned[i].Actions.Claim = nil
			cloned[i].Actions.UnavailableReason = "source authority is incomplete or stale"
			cloned[i].Action = "Inspect source diagnostics before claiming work"
		}
		return cloned
	}

	triage.Recommendations = suppress(triage.Recommendations)
	if triage.BlockersToClear != nil {
		clonedBlockers := append([]analysis.BlockerItem(nil), triage.BlockersToClear...)
		for i := range clonedBlockers {
			clonedBlockers[i].Actionable = false
		}
		triage.BlockersToClear = clonedBlockers
	}
	if triage.ProjectHealth.CrossRepoFlow != nil && len(triage.ProjectHealth.CrossRepoFlow.TopHandoffBlockers) > 0 {
		flowCopy := *triage.ProjectHealth.CrossRepoFlow
		clonedHandoffs := append([]analysis.RepoHandoffBlocker(nil), flowCopy.TopHandoffBlockers...)
		for i := range clonedHandoffs {
			clonedHandoffs[i].Claimable = false
			if clonedHandoffs[i].Actions != nil {
				actCopy := *clonedHandoffs[i].Actions
				actCopy.Claim = nil
				actCopy.UnavailableReason = "source authority is incomplete or stale"
				clonedHandoffs[i].Actions = &actCopy
			}
		}
		flowCopy.TopHandoffBlockers = clonedHandoffs
		triage.ProjectHealth.CrossRepoFlow = &flowCopy
	}
	if triage.RecommendationsByTrack != nil {
		clonedTracks := append([]analysis.TrackRecommendationGroup(nil), triage.RecommendationsByTrack...)
		for i := range clonedTracks {
			group := &clonedTracks[i]
			group.TopPick, group.ClaimCommand = nil, ""
			group.Recommendations = suppress(group.Recommendations)
		}
		triage.RecommendationsByTrack = clonedTracks
	}
	if triage.RecommendationsByLabel != nil {
		clonedLabels := append([]analysis.LabelRecommendationGroup(nil), triage.RecommendationsByLabel...)
		for i := range clonedLabels {
			group := &clonedLabels[i]
			group.TopPick, group.ClaimCommand = nil, ""
			group.Recommendations = suppress(group.Recommendations)
		}
		triage.RecommendationsByLabel = clonedLabels
	}
}

// scrubExportTriage applies authority and historical scrubbing uniformly across
// data/triage.json, data/project_health.json, and standalone graph triage embeds (A38-P1-1).
func scrubExportTriage(triage *analysis.TriageResult, historical bool) {
	if triage == nil {
		return
	}
	suppressExportGroupedClaims(triage)
	if historical {
		triage.Commands.ShowTop = ""
		clearShow := func(recs []analysis.Recommendation) []analysis.Recommendation {
			if recs == nil {
				return nil
			}
			out := append([]analysis.Recommendation(nil), recs...)
			for i := range out {
				out[i].Action = "Historical snapshot is read-only"
				out[i].Actions = model.IssueActions{UnavailableReason: "historical snapshot is read-only"}
			}
			return out
		}
		triage.Recommendations = clearShow(triage.Recommendations)
		for i := range triage.RecommendationsByTrack {
			triage.RecommendationsByTrack[i].Recommendations = clearShow(triage.RecommendationsByTrack[i].Recommendations)
		}
		for i := range triage.RecommendationsByLabel {
			triage.RecommendationsByLabel[i].Recommendations = clearShow(triage.RecommendationsByLabel[i].Recommendations)
		}
		if triage.ProjectHealth.CrossRepoFlow != nil && len(triage.ProjectHealth.CrossRepoFlow.TopHandoffBlockers) > 0 {
			flowCopy := *triage.ProjectHealth.CrossRepoFlow
			clonedHandoffs := append([]analysis.RepoHandoffBlocker(nil), flowCopy.TopHandoffBlockers...)
			for i := range clonedHandoffs {
				clonedHandoffs[i].Claimable = false
				clonedHandoffs[i].Actions = nil
			}
			flowCopy.TopHandoffBlockers = clonedHandoffs
			triage.ProjectHealth.CrossRepoFlow = &flowCopy
		}
	}
	if len(triage.Alerts) > 0 {
		clonedAlerts := append([]analysis.Alert(nil), triage.Alerts...)
		for i := range clonedAlerts {
			if historical {
				clonedAlerts[i].Action = nil
				clonedAlerts[i].ActionCommand = ""
				clonedAlerts[i].ActionUnavailableReason = "historical snapshot is read-only"
			} else if clonedAlerts[i].Type != "stale_issue" && clonedAlerts[i].Type != "abandoned_claim" {
				clonedAlerts[i].Action = nil
				clonedAlerts[i].ActionCommand = ""
				clonedAlerts[i].ActionUnavailableReason = "source authority is incomplete or stale"
			}
		}
		triage.Alerts = clonedAlerts
	}
}

func (e *SQLiteExporter) writeRobotJSON(bundle *Bundle, path string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encoding export payload: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("reading export payload fields: %w", err)
	}
	for key, value := range e.Config.RobotEnvelope {
		// A payload may record its own generation instant with nanosecond
		// precision. Keep that value instead of replacing it with the shared
		// analysis timestamp; payloads without one still inherit the envelope.
		if key == "generated_at" {
			if _, present := fields[key]; present {
				continue
			}
		}
		fields[key] = value
	}
	return writeJSON(bundle, path, fields)
}

// chunkIfNeeded splits the database into chunks if it exceeds the threshold.
func (e *SQLiteExporter) chunkIfNeeded(bundle *Bundle, dbPath string) error {
	info, err := bundle.root.Stat(dbPath)
	if err != nil {
		return err
	}

	// Write chunk config regardless of whether we chunk
	config := ChunkConfig{
		TotalSize: info.Size(),
	}

	// Always compute hash for cache invalidation (bv-pages-cache-fix)
	// The hash is used by viewer.js OPFS caching to determine if cached data is stale.
	// Without this, all deployments use the same "default" cache key and old data persists.
	f, err := bundle.root.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open database for hashing: %w", err)
	}
	defer f.Close()

	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return fmt.Errorf("hash database: %w", err)
	}
	config.Hash = hex.EncodeToString(hasher.Sum(nil))

	if info.Size() < e.Config.ChunkThreshold {
		config.Chunked = false
		// A previous export of a larger DB may have left a chunks/ directory
		// behind. The config we are about to write says chunked=false, but the
		// stale chunk files would still be served (HTTP 200), so a client/cache
		// holding the prior chunked config would reassemble a malformed DB image
		// ("database disk image is malformed", #175). Remove the chunk artifacts
		// this exporter owns so the unchunked export leaves nothing behind.
		if err := removeChunkArtifacts(bundle, "chunks"); err != nil {
			return err
		}
		return writeJSON(bundle, "beads.sqlite3.config.json", config)
	}

	// Reset file position for chunking
	if _, err := f.Seek(0, 0); err != nil {
		return fmt.Errorf("seek database for chunking: %w", err)
	}

	// Chunk the database (file f is already open and seeked to start)

	chunksDir := "chunks"
	if err := bundle.root.MkdirAll(chunksDir, 0755); err != nil {
		return fmt.Errorf("create chunks dir: %w", err)
	}

	// Split into chunks
	chunkNum := 0
	buf := make([]byte, e.Config.ChunkSize)

	for {
		n, err := f.Read(buf)
		if n > 0 {
			chunkPath := filepath.Join(chunksDir, fmt.Sprintf("%05d.bin", chunkNum))
			if err := bundle.WriteFile(chunkPath, buf[:n], 0644); err != nil {
				return fmt.Errorf("write chunk %d: %w", chunkNum, err)
			}
			chunkNum++
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read for chunk: %w", err)
		}
	}

	// Remove any orphaned chunks from a previous, larger export so chunks/ holds
	// exactly the chunks this export produced. Without this, a DB that shrinks
	// across a chunk boundary (e.g. after a recovery/rebuild/VACUUM) leaves stale
	// higher-numbered chunk files behind; a client/cache still holding the prior
	// chunk config then splices new[0..N-1] + stale[N..M-1] into a malformed
	// SQLite image (#175). Pruning happens after the new chunks are written so a
	// reader is never left without the low-numbered chunks mid-export.
	if err := pruneStaleChunks(bundle, chunksDir, chunkNum); err != nil {
		return err
	}

	// Populate chunk metadata
	config.Chunked = true
	config.ChunkCount = chunkNum
	config.ChunkSize = e.Config.ChunkSize
	config.Chunks = make([]ChunkInfo, 0, chunkNum)

	// Re-read chunks to record paths and hashes
	for i := 0; i < chunkNum; i++ {
		name := fmt.Sprintf("%05d.bin", i)
		diskPath := filepath.Join("chunks", name)
		chunkURLPath := urlpath.Join("chunks", name)
		data, err := bundle.root.ReadFile(diskPath)
		if err != nil {
			return fmt.Errorf("hash chunk %d: %w", i, err)
		}
		h := sha256.Sum256(data)
		config.Chunks = append(config.Chunks, ChunkInfo{
			Path: chunkURLPath,
			Hash: hex.EncodeToString(h[:]),
			Size: int64(len(data)),
		})
	}

	return writeJSON(bundle, "beads.sqlite3.config.json", config)
}

// chunkFileIndex returns the chunk index encoded in a "NNNNN.bin" file name and
// whether the name matches the exact chunk-file pattern this exporter produces
// (five digits + ".bin"). This is deliberately strict so chunk cleanup only ever
// touches files the exporter itself created, never any other file a user may
// have placed under the export's chunks/ directory.
func chunkFileIndex(name string) (int, bool) {
	stem, ok := strings.CutSuffix(name, ".bin")
	if !ok || len(stem) != 5 {
		return 0, false
	}
	for _, r := range stem {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	idx, err := strconv.Atoi(stem)
	if err != nil {
		return 0, false
	}
	return idx, true
}

// pruneStaleChunks removes "NNNNN.bin" chunk files in chunksDir whose index is
// >= keep. It only removes files matching the exporter's own chunk naming
// (chunkFileIndex), so it never deletes unrelated content. A missing chunks
// directory is not an error.
func pruneStaleChunks(bundle *Bundle, chunksDir string, keep int) error {
	entries, err := fs.ReadDir(bundle.root.FS(), filepath.ToSlash(chunksDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("list chunks dir: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		idx, ok := chunkFileIndex(entry.Name())
		if !ok || idx < keep {
			continue
		}
		if err := bundle.root.Remove(filepath.Join(chunksDir, entry.Name())); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove stale chunk %s: %w", entry.Name(), err)
		}
	}
	return nil
}

// removeChunkArtifacts removes every chunk file this exporter owns from chunksDir
// and then removes the directory itself if it is left empty. Used when an export
// falls below the chunk threshold so a prior chunked export leaves nothing
// behind (#175). os.Remove on the directory only succeeds when it is empty, so
// any unrelated user file keeps both the file and the directory intact — this
// never does a recursive delete.
func removeChunkArtifacts(bundle *Bundle, chunksDir string) error {
	if err := pruneStaleChunks(bundle, chunksDir, 0); err != nil {
		return err
	}
	// Best-effort: drop the directory only if our chunks were the only contents.
	_ = bundle.root.Remove(chunksDir)
	return nil
}

// writeJSON writes data as compact deterministic JSON to a file.
func writeJSON(bundle *Bundle, path string, data interface{}) error {
	return bundle.writeFile(path, 0o666, func(w io.Writer) error {
		return json.NewEncoder(w).Encode(data)
	})
}

// resolveETAContext returns caller-supplied ETAContext or constructs one from e.Issues and e.Stats.
func (e *SQLiteExporter) resolveETAContext() *analysis.ETAContext {
	if e.Config.ETAContext != nil {
		return e.Config.ETAContext
	}
	if e.Stats == nil || len(e.Issues) == 0 {
		return nil
	}
	valIssues := make([]model.Issue, 0, len(e.Issues))
	for _, iss := range e.Issues {
		if iss != nil {
			valIssues = append(valIssues, *iss)
		}
	}
	if len(valIssues) == 0 {
		return nil
	}
	return analysis.NewETAContext(valIssues, e.Stats, e.exportTimestamp())
}

// buildRiskSignalsMap computes operational risk signals for e.Issues with deduplicated e.Deps merged
// onto cloned issue copies (without mutating caller-owned pointers).
func (e *SQLiteExporter) buildRiskSignalsMap() map[string]analysis.RiskSignals {
	if e.Stats == nil || len(e.Issues) == 0 {
		return nil
	}
	type depKey struct {
		from, to string
		depType  model.DependencyType
	}
	issueValMap := make(map[string]model.Issue, len(e.Issues))
	seenDeps := make(map[depKey]struct{}, len(e.Deps))
	for _, issue := range e.Issues {
		if issue == nil {
			continue
		}
		cloned := *issue
		if len(issue.Dependencies) > 0 {
			cloned.Dependencies = make([]*model.Dependency, 0, len(issue.Dependencies))
			for _, dep := range issue.Dependencies {
				if dep == nil {
					continue
				}
				depCopy := *dep
				if depCopy.IssueID == "" {
					depCopy.IssueID = issue.ID
				}
				k := depKey{from: depCopy.IssueID, to: depCopy.DependsOnID, depType: depCopy.Type}
				if _, dup := seenDeps[k]; dup {
					continue
				}
				seenDeps[k] = struct{}{}
				cloned.Dependencies = append(cloned.Dependencies, &depCopy)
			}
		}
		issueValMap[issue.ID] = cloned
	}
	for _, dep := range e.Deps {
		if dep == nil || dep.IssueID == "" {
			continue
		}
		iss, ok := issueValMap[dep.IssueID]
		if !ok {
			continue
		}
		k := depKey{from: dep.IssueID, to: dep.DependsOnID, depType: dep.Type}
		if _, dup := seenDeps[k]; dup {
			continue
		}
		seenDeps[k] = struct{}{}
		depCopy := *dep
		iss.Dependencies = append(iss.Dependencies, &depCopy)
		issueValMap[dep.IssueID] = iss
	}
	readiness := e.readiness
	if readiness == nil {
		readiness = e.Config.Readiness
	}
	return analysis.ComputeAllRiskSignalsWithReadiness(issueValMap, e.Stats, readiness, e.exportTimestamp())
}

// GetExportedIssues converts issues to ExportIssue format.
func (e *SQLiteExporter) GetExportedIssues() []ExportIssue {
	statusByID := make(map[string]model.Status, len(e.Issues))
	for _, issue := range e.Issues {
		if issue == nil {
			continue
		}
		statusByID[issue.ID] = issue.Status
	}
	isActiveCounterpart := func(id string) bool {
		s, ok := statusByID[id]
		if !ok {
			return false
		}
		return !s.IsClosed() && !s.IsTombstone()
	}

	// Build active blocking dependency lookup maps (matching issue_overview_mv)
	blocksIDs := make(map[string][]string)
	blockedByIDs := make(map[string][]string)
	for _, dep := range e.Deps {
		if dep == nil || !dep.Type.IsBlocking() {
			continue
		}
		if !isActiveCounterpart(dep.DependsOnID) || !isActiveCounterpart(dep.IssueID) {
			continue
		}
		// dep.IssueID depends on dep.DependsOnID, so:
		// - DependsOnID blocks IssueID
		// - IssueID is blocked by DependsOnID
		blocksIDs[dep.DependsOnID] = append(blocksIDs[dep.DependsOnID], dep.IssueID)
		blockedByIDs[dep.IssueID] = append(blockedByIDs[dep.IssueID], dep.DependsOnID)
	}
	for id := range blocksIDs {
		sort.Strings(blocksIDs[id])
	}
	for id := range blockedByIDs {
		sort.Strings(blockedByIDs[id])
	}

	// Get triage scores (prefer AllScores so #11+ candidates retain scores)
	triageScores := e.buildTriageScoresMap()

	var eigenvectorMap, betweennessMap map[string]float64
	var riskMap map[string]analysis.RiskSignals
	if e.Stats != nil {
		eigenvectorMap = e.Stats.Eigenvector()
		betweennessMap = e.activeBetweennessMap()
		riskMap = e.buildRiskSignalsMap()
	}
	etaCtx := e.resolveETAContext()
	readiness := e.readiness
	if readiness == nil {
		readiness = e.Config.Readiness
	}
	if readiness == nil && len(e.Issues) > 0 {
		source := make([]model.Issue, 0, len(e.Issues))
		positions := make(map[string]int, len(e.Issues))
		for _, iss := range e.Issues {
			if iss == nil {
				continue
			}
			copyIssue := *iss
			copyIssue.Dependencies = append([]*model.Dependency(nil), iss.Dependencies...)
			positions[iss.ID] = len(source)
			source = append(source, copyIssue)
		}
		for _, dep := range e.Deps {
			if dep != nil {
				if pos, exists := positions[dep.IssueID]; exists {
					source[pos].Dependencies = append(source[pos].Dependencies, dep)
				}
			}
		}
		readiness = model.NewReadinessIndex(source)
	}
	readinessAt := e.readinessAt
	if readinessAt.IsZero() {
		readinessAt = e.exportTimestamp()
	}
	historical, claimsProven := e.exportActionGates()

	result := make([]ExportIssue, 0, len(e.Issues))
	for _, issue := range e.Issues {
		if issue == nil {
			continue
		}
		extRef := ""
		if issue.ExternalRef != nil {
			extRef = *issue.ExternalRef
		}
		var estCopy *int
		if issue.EstimatedMinutes != nil {
			v := *issue.EstimatedMinutes
			estCopy = &v
		}
		exp := ExportIssue{
			ID:                 issue.ID,
			Title:              issue.Title,
			Description:        issue.Description,
			Design:             issue.Design,
			AcceptanceCriteria: issue.AcceptanceCriteria,
			Notes:              issue.Notes,
			Status:             issue.Status,
			Priority:           issue.Priority,
			IssueType:          issue.IssueType,
			Assignee:           issue.Assignee,
			Labels:             issue.Labels,
			CreatedAt:          issue.CreatedAt,
			UpdatedAt:          issue.UpdatedAt,
			ClosedAt:           issue.ClosedAt,
			DueDate:            issue.DueDate,
			DeferUntil:         issue.DeferUntil,
			ExternalRef:        extRef,
			EstimatedMinutes:   estCopy,
			CreatedBy:          issue.CreatedBy,
			CloseReason:        issue.CloseReason,
			SourceRepo:         issue.SourceRepo,
		}

		if m := e.Metrics; m != nil {
			if mm, ok := m[issue.ID]; ok && mm != nil {
				exp.PageRank = mm.PageRank
				exp.Betweenness = mm.Betweenness
				exp.CriticalPath = mm.CriticalPathDepth
				exp.TriageScore = mm.TriageScore
				exp.BlocksCount = mm.BlocksCount
				exp.BlockedByCount = mm.BlockedByCount
			}
		} else if e.Stats != nil {
			exp.PageRank = e.Stats.GetPageRankScore(issue.ID)
			if isActiveCounterpart(issue.ID) {
				exp.Betweenness = betweennessMap[issue.ID]
			}
			exp.Eigenvector = eigenvectorMap[issue.ID]
			exp.CriticalPath = int(e.Stats.GetCriticalPathScore(issue.ID))
		}
		if exp.Eigenvector == 0 && eigenvectorMap != nil {
			exp.Eigenvector = eigenvectorMap[issue.ID]
		}

		// Fallback triage score from recommendations map
		if exp.TriageScore == 0 {
			exp.TriageScore = triageScores[issue.ID]
		}
		// Fallback blocker counts
		if exp.BlocksCount == 0 {
			exp.BlocksIDs = blocksIDs[issue.ID]
			exp.BlocksCount = len(exp.BlocksIDs)
		}
		if exp.BlockedByCount == 0 {
			exp.BlockedByIDs = blockedByIDs[issue.ID]
			exp.BlockedByCount = len(exp.BlockedByIDs)
		}
		// Always set IDs for downstream UI
		if exp.BlocksIDs == nil {
			exp.BlocksIDs = blocksIDs[issue.ID]
		}
		if exp.BlockedByIDs == nil {
			exp.BlockedByIDs = blockedByIDs[issue.ID]
		}
		// Active non-template/non-pinned/non-ephemeral ETA, operational risk, readiness & actions parity (P16B-7, W41-1, A38-P2-10).
		isWithheld := issue.IsTemplate || issue.Pinned || issue.Status == model.StatusPinned || issue.Ephemeral
		if readiness != nil {
			exp.DependencyState = string(readiness.DependencyState(issue.ID))
			exp.IsActionable = readiness.Ready(issue.ID, readinessAt)
			exp.NotReady = isActiveCounterpart(issue.ID) && !isWithheld && readiness.IsNotReady(issue.ID)
			exp.IsClaimable = !historical && claimsProven && isActiveCounterpart(issue.ID) && !isWithheld && readiness.Claimable(issue.ID, readinessAt)
			if !historical && isActiveCounterpart(issue.ID) && issue.Origin != nil {
				acts := issue.Actions(exp.IsClaimable)
				if !claimsProven {
					acts.Claim = nil
				}
				if acts.Claim != nil || acts.Show != nil {
					exp.Actions = &acts
				}
			}
		}
		if isActiveCounterpart(issue.ID) && !isWithheld {
			if etaCtx != nil {
				est := etaCtx.EstimateForIssue(*issue, 1)
				if !est.ETADate.IsZero() && est.EstimatedDays > 0 {
					days := est.EstimatedDays
					conf := est.Confidence
					exp.ETADays = &days
					exp.ETADate = est.ETADate.UTC().Format(time.RFC3339)
					exp.ETAConfidence = &conf
				}
			}
			if sig, ok := riskMap[issue.ID]; ok {
				exp.RiskScore = sig.CompositeRisk
				exp.RiskExplanation = sig.Explanation
			}
		}

		result = append(result, exp)
	}

	return result
}

// ExportToJSON exports issues to a JSON file (alternative to SQLite).
func (e *SQLiteExporter) ExportToJSON(path string) error {
	issues := e.GetExportedIssues()

	// Use Config.Title or fallback to default
	title := e.Config.Title
	if title == "" {
		title = "Beads Export"
	}

	output := struct {
		Meta   ExportMeta    `json:"meta"`
		Issues []ExportIssue `json:"issues"`
	}{
		Meta: ExportMeta{
			Version:     "1.0.0",
			GeneratedAt: e.exportTimestamp(),
			GitCommit:   e.gitHash,
			IssueCount:  len(issues),
			DepCount:    len(e.Deps),
			Title:       title,
		},
		Issues: issues,
	}

	bundle, name, err := openFileBundle(path)
	if err != nil {
		return err
	}
	defer bundle.Close()
	return e.writeRobotJSON(bundle, name, output)
}

// stringSliceContains checks if a string slice contains a value.
func stringSliceContains(slice []string, val string) bool {
	for _, s := range slice {
		if strings.EqualFold(s, val) {
			return true
		}
	}
	return false
}

// GraphLayout is a compact representation of pre-computed graph layout data.
// This is much smaller than full node data (~30KB vs ~200KB) for fast initial load.
type GraphLayout struct {
	Centrality  *GraphCentrality      `json:"centrality,omitempty"`
	Positions   map[string][2]float64 `json:"positions"`
	Metrics     map[string][5]float64 `json:"metrics"`
	Links       [][2]string           `json:"links"`
	Cycles      [][]string            `json:"cycles,omitempty"`
	Version     string                `json:"version"`
	GeneratedAt string                `json:"generated_at"`
	NodeCount   int                   `json:"node_count"`
	EdgeCount   int                   `json:"edge_count"`
}

// GraphCentrality binds reusable centrality to the layout's complete topology.
// Other browser algorithms retain their own semantics and are not cached here.
type GraphCentrality struct {
	Version     int                   `json:"version"`
	PageRank    map[string]float64    `json:"pagerank,omitempty"`
	Betweenness map[string]float64    `json:"betweenness,omitempty"`
	Status      analysis.MetricStatus `json:"status"`
}

func zeroMetricStatusElapsed(status *analysis.MetricStatus) {
	if status == nil {
		return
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
}

func (e *SQLiteExporter) graphCentrality() *GraphCentrality {
	// Analyze the exported topology rather than borrowing possibly scoped or
	// incomplete caller stats. Include omitted endpoints just as WASM does.
	byID := make(map[string]*model.Issue, len(e.Issues))
	for _, issue := range e.Issues {
		byID[issue.ID] = &model.Issue{ID: issue.ID, Status: model.StatusOpen}
	}
	for _, dep := range e.Deps {
		if dep == nil || !dep.Type.IsBlocking() {
			continue
		}
		for _, id := range []string{dep.IssueID, dep.DependsOnID} {
			if byID[id] == nil {
				byID[id] = &model.Issue{ID: id, Status: model.StatusOpen}
			}
		}
		byID[dep.IssueID].Dependencies = append(byID[dep.IssueID].Dependencies, dep)
	}
	byIDKeys := make([]string, 0, len(byID))
	for id := range byID {
		byIDKeys = append(byIDKeys, id)
	}
	sort.Strings(byIDKeys)
	issues := make([]model.Issue, 0, len(byID))
	for _, id := range byIDKeys {
		issues = append(issues, *byID[id])
	}
	cfg := analysis.ConfigForSize(len(issues), len(e.Deps))
	// Browser sampling has different pivots and thresholds, so it cannot reuse
	// native approximations. Avoid spending export time producing unused scores.
	if cfg.BetweennessMode == analysis.BetweennessApproximate {
		cfg.ComputeBetweenness = false
	}
	cfg.ComputeHITS = false
	cfg.ComputeEigenvector = false
	cfg.ComputeCriticalPath = false
	cfg.ComputeCycles = false
	cfg.ComputeKCore = false
	cfg.ComputeArticulation = false
	cfg.ComputeSlack = false
	_, reproducible := sourceDateEpochTime()
	if reproducible {
		cfg.RunToCompletion = true
	}
	stats := analysis.NewAnalyzer(issues).AnalyzeWithConfig(cfg)
	status := stats.Status()
	if reproducible {
		zeroMetricStatusElapsed(&status)
	}
	result := &GraphCentrality{Version: 1, Status: status}
	if result.Status.PageRank.State == "computed" {
		result.PageRank = stats.PageRank()
	}
	if result.Status.Betweenness.State == "computed" {
		result.Betweenness = stats.Betweenness()
		// Exact Brandes stores only nonzero scores. A completed run makes its
		// omitted zero entries known, unlike a pending or timed-out calculation.
		for id := range byID {
			if _, exists := result.Betweenness[id]; !exists {
				result.Betweenness[id] = 0
			}
		}
	}
	return result
}

// writeGraphLayout generates compact pre-computed graph layout data.
func (e *SQLiteExporter) writeGraphLayout(bundle *Bundle, dataDir string) error {
	blockedBy := make(map[string][]string)
	blocks := make(map[string][]string)

	for _, dep := range e.Deps {
		if dep != nil && dep.Type.IsBlocking() {
			blockedBy[dep.IssueID] = append(blockedBy[dep.IssueID], dep.DependsOnID)
			blocks[dep.DependsOnID] = append(blocks[dep.DependsOnID], dep.IssueID)
		}
	}

	depth := make(map[string]int)
	if e.Stats != nil && len(e.Stats.TopologicalOrder) > 0 {
		// Use topological order (dependencies first) to compute longest depth deterministically.
		for _, id := range e.Stats.TopologicalOrder {
			if _, ok := depth[id]; !ok {
				depth[id] = 0
			}
			for _, child := range blocks[id] {
				if depth[child] < depth[id]+1 {
					depth[child] = depth[id] + 1
				}
			}
		}
	} else {
		// Without a topological order (for example, when cycles exist), use
		// shortest distance from any root. Revising visited depths makes the
		// result depend on edge order without propagating changes to descendants.
		var roots []string
		for _, issue := range e.Issues {
			if len(blockedBy[issue.ID]) == 0 {
				roots = append(roots, issue.ID)
				depth[issue.ID] = 0
			}
		}

		queue := roots
		for len(queue) > 0 {
			current := queue[0]
			queue = queue[1:]
			currentDepth := depth[current]
			for _, child := range blocks[current] {
				if _, visited := depth[child]; !visited {
					depth[child] = currentDepth + 1
					queue = append(queue, child)
				}
			}
		}
	}

	for _, issue := range e.Issues {
		if _, visited := depth[issue.ID]; !visited {
			depth[issue.ID] = 0
		}
	}

	depthGroups := make(map[int][]string)
	maxDepth := 0
	// Analysis and dependencies can include missing endpoints. Keep them as
	// graph context, but only real exported issues have drawable positions.
	for _, issue := range e.Issues {
		d := depth[issue.ID]
		depthGroups[d] = append(depthGroups[d], issue.ID)
		if d > maxDepth {
			maxDepth = d
		}
	}

	positions := make(map[string][2]float64)
	xSpacing := 200.0
	ySpacing := 80.0

	for d := 0; d <= maxDepth; d++ {
		nodesAtDepth := depthGroups[d]
		sort.Strings(nodesAtDepth)
		count := len(nodesAtDepth)
		startY := -float64(count-1) * ySpacing / 2
		for i, id := range nodesAtDepth {
			positions[id] = [2]float64{
				float64(d) * xSpacing,
				startY + float64(i)*ySpacing,
			}
		}
	}

	cycleNodes := make(map[string]bool)
	var cycles [][]string
	if e.Stats != nil {
		cycles = e.Stats.Cycles()
		for _, cycle := range cycles {
			for _, id := range cycle {
				cycleNodes[id] = true
			}
		}
	}

	activeBetweenness := e.activeBetweennessMap()
	metrics := make(map[string][5]float64)
	for _, issue := range e.Issues {
		var pr, bt float64
		if e.Stats != nil {
			pr = e.Stats.GetPageRankScore(issue.ID)
			if !issue.Status.IsClosed() && !issue.Status.IsTombstone() {
				bt = activeBetweenness[issue.ID]
			}
		}
		inCycle := 0.0
		if cycleNodes[issue.ID] {
			inCycle = 1.0
		}
		metrics[issue.ID] = [5]float64{
			pr, bt,
			float64(len(blockedBy[issue.ID])),
			float64(len(blocks[issue.ID])),
			inCycle,
		}
	}

	links := make([][2]string, 0)
	for _, dep := range e.Deps {
		if dep != nil && dep.Type.IsBlocking() {
			links = append(links, [2]string{dep.DependsOnID, dep.IssueID})
		}
	}

	layout := GraphLayout{
		Centrality:  e.graphCentrality(),
		Positions:   positions,
		Metrics:     metrics,
		Links:       links,
		Cycles:      cycles,
		Version:     "1.0.0",
		GeneratedAt: e.exportTimestamp().Format(time.RFC3339),
		NodeCount:   len(e.Issues),
		EdgeCount:   len(links),
	}

	return e.writeRobotJSON(bundle, filepath.Join(dataDir, "graph_layout.json"), layout)
}

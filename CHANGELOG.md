# Changelog

All notable changes to **Beads Viewer (`bv`)** are documented here. Versions are listed newest-first, with GitHub Releases distinguished from tag-only versions.

Scope window: this update covers `v0.29.1..v0.30.0` (macOS SQLite unchanged-CHMOD reload loop fix #220, toggleable Tree View inline details pane, Wave 39–42 robot/TUI/Pages/Standalone HTML readiness and action parity, universal TUI `Y` verified tracker copy, and Pass 35–40 audit hardening) on top of `v0.29.0..v0.29.1` (the flashing "Priority Hint" fix for #217, gate self-test artifacts kept under `TMPDIR`, and `rust-src` named as a graph-WASM rebuild prerequisite) on top of `v0.28.0..v0.29.0` (the 47th robot command `--robot-check-dep`, batch what-if, scoped plans and historical diffs, History causality and Risk/ETA sorts in the TUI, decision intel and diff summaries in Pages exports, two Pages viewer regressions fixed before release, and release-gate tooling preflight) on top of `v0.27.0..v0.28.0` (time-travel clusters, orphan-commit audit, one-pass export companions, operational risk and collateral-aware cycle cuts, Darwin/ARM64 parity, and `modernc.org/sqlite` v1.63.0) on top of `v0.26.0..v0.27.0` (Go 1.26.11 and `x/net`
v0.63.0 security toolchain, 11-stage source+binary `govulncheck` release gate,
Wave 18–21 reality-check fixes across analysis, correlation, TUI, WASM, and the
46-command robot CLI, and refreshed Go dependencies) on top of `v0.25.2..v0.26.0`
(live SQLite tracker reliability, source-bound correlation and exports, TUI
state preservation, and the October issue fixes), `v0.25.1..v0.25.2` (installer
and terminal-layout fixes), and `v0.25.0..v0.25.1` (September 14–16 graph,
timeline, duplicate-detection and history-cache work and September 17–29
source-selection, correlation, search, agent-file and layout fixes). The v0.26.0
release notes disclose one failed E2E stage and an ineligible receipt; that
historical exception does not authorize a future release to bypass its complete
clean-source gate.
Earlier entries are retained without a fresh historical audit. The recent entries
are checked against Git diffs, tags, live GitHub Release metadata, Beads records,
and release receipts; [research notes](CHANGELOG_RESEARCH.md) record coverage.
Release dates use UTC publication dates. `Unreleased` describes changes after
the latest tag, including installer changes usable with already released binaries.

## Release Timeline

| Version | Date | Publication | Orientation |
|---|---|---|---|
| [`v0.30.0`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.30.0) | 2026-12-14 | GitHub Release | macOS SQLite unchanged-CHMOD reload loop fix (#220), toggleable inline details pane in Tree View (`d`/`\`), Wave 39–42 robot/TUI/Pages/Standalone HTML readiness and verified tracker actions parity, universal TUI `Y` copy, and Pass 35–40 hardening. |
| [`v0.29.1`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.29.1) | 2026-11-28 | GitHub Release | The detail pane's "Priority Hint" line no longer flashes when the beads data is written (#217); gate self-tests keep their artifacts under `TMPDIR`. |
| [`v0.29.0`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.29.0) | 2026-11-25 | GitHub Release | `--robot-check-dep` (47th robot command), batch `--robot-whatif`, plans that respect not-ready labels, scoped historical diffs, History causality and Risk/ETA sorts, decision intel and diff summaries in Pages exports, and a release-gate preflight that names every missing tool. |
| [`v0.28.0`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.28.0) | 2026-11-23 | GitHub Release | Orphan-commit audit, time-travel clusters, one-pass export companions, operational risk & collateral-aware cycle cuts, Darwin kqueue/ARM64 parity, and `modernc.org/sqlite` v1.63.0. |
| [`v0.27.0`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.27.0) | 2026-11-21 | GitHub Release | Go 1.26.11 and `x/net` v0.63.0 security toolchain (#215), 11-stage source+binary `govulncheck` release gate, Wave 18–21 reality-check fixes across analysis/correlation/TUI/WASM/46-command robot CLI, and refreshed Go dependencies. |
| [`v0.26.0`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.26.0) | 2026-11-02 | GitHub Release | Live SQLite trackers load from one consistent snapshot and recover from lost notifications and transient failures; correlation and exports stay on the selected source; TUI state survives refreshes; native deadlines and external references everywhere; GH #210–#214 and a #197 export fix. |
| [`v0.25.2`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.25.2) | 2026-09-30 | GitHub Release | Every view and the footer stay inside the terminal; `install.sh` installs the release binary with only `jq`, and its Go `.pkg` fallback works and checks the download. |
| [`v0.25.1`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.25.1) | 2026-09-29 | GitHub Release | Views laid out beside the shortcuts sidebar, restored time-travel export, tracker-source selection and correlation fixes, and the September graph/timeline work. |
| [`v0.25.0`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.25.0) | 2026-09-12 | GitHub Release | Workflow readiness, source integrity and live dashboards, responsive Cass search, priority performance, and Go 1.26 dependency refresh. |
| [`v0.24.1`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.24.1) | 2026-09-08 | GitHub Release | Reuse loaded source hashes and avoid waiting for a busy analysis-cache writer. |
| [`v0.24.0`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.24.0) | 2026-09-07 | GitHub Release | Latency campaign across analysis, loader and TUI, graph-navigation and causality repairs, release-gate isolation, and the x/text GO-2026-5970 dependency fix. |
| [`v0.23.0`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.23.0) | 2026-09-04 | GitHub Release | Reality Check hardening sweep, 10-stage release gate, proactive drift alerts, typed env registry, docgen, and full tracker completion. |
| [`v0.22.0`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.22.0) | 2026-08-25 | GitHub Release | Makes snapshot delivery pointer-based and incrementally rebuilds safe list changes, with measured UI latency and allocation reductions. |
| [`v0.21.2`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.21.2) | 2026-08-24 | GitHub Release | Publishes the 50-pass performance campaign, verified binaries, checksums, SBOM, and corrected Nix guidance. |
| [`v0.21.1`](https://github.com/Dicklesworthstone/beads_viewer/tree/v0.21.1) | 2026-08-24 | Tag only | Staged the performance and license work; superseded before binary publication. |
| [`v0.21.0`](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.21.0) | 2026-08-23 | GitHub Release | Strict robot-count semantics, bounded history liveness, theme selection, and cache-path repairs. |

---

## Unreleased

- **`install.sh` no longer needs GitHub's API to find the newest release.** The API refuses an address after 60 anonymous requests an hour, and then the installer stopped with "Pre-built binary install failed". It now takes the release from github.com and its `checksums.txt`, and still checks the archive against that file. Installer change only, usable with released binaries.

---

## v0.30.0 — 2026-12-14

macOS SQLite watcher stability (#220), toggleable inline details pane inside Tree View, full Wave 39–42 readiness/action/cycle-cut parity across robot JSON, reports, Standalone HTML, Static Pages, and TUI views (including universal `Y` verified tracker copy and History Hotspots), and Pass 35–40 audit hardening.

### Bug Fixes & TUI Enhancements
- **Ignore unchanged `CHMOD` watcher events on macOS SQLite (#220):** skip pure `fsnotify.Chmod` events whose file metadata/content fingerprint did not change, preventing spurious reload loops when macOS tools or SQLite metadata probes touch `beads.db` (`4bd0957a`).
- **Toggleable inline details pane in Tree View:** press `d` or `\` in Tree View (`E`) to open or hide a scrollable inline detail pane (`ctrl+j`/`ctrl+k` to scroll) with responsive side-by-side split on wide terminals, vertical stack on narrower panes, and automatic hiding when space is too tight, synced across keybinding documentation and help overlays (`dbd242d5`).

### CLI, Robot Protocol, and Analysis
- **Pre-flight dependency validation (`--robot-check-dep`):** add the 47th registered robot command (`--robot-check-dep [remove:]fromID:toID[,...]`, intent alias `check-dep`) to validate proposed blocking edge additions and removals (`remove:fromID:toID`) against the full issue graph for cycles, readiness impact, cross-repo links, newly unblocked items, `cycles_truncated` cap disclosure, and writable same-origin command emission (`1b29841b`, `5bee30dc`, `eb4fab38`), and expose full removal `key_fields` plus `high_risk`/`cross_repo_flow` in `--robot-docs`/`--robot-capabilities`.
- **Cross-repo blocking handoffs & priority-decrease evidence polarity:** summarize active cross-repo blocking handoffs in `pkg/analysis` (`47d98f9a`) and surface them in `--robot-insights` (`cross_repo_flow`), TUI Insights Priority (`bc91ba87`), and Standalone HTML Triage; partition directional escalation vs. demotion signals in `pkg/analysis/priority.go` so critical-chain/blocking keystones and joint blockers (`openBlockerCount > 0`) are never misclassified as leaves or demoted, while active-only connectivity and `highPR` guards prevent closed-archive inflation (`bv-apal.92`/`bv-apal.93`).
- **Batch counterfactual simulation (`--robot-whatif <id1,id2>`):** add `ComputeWhatIfBatch` in `pkg/analysis` and batch support in `--robot-whatif` (emitting `batch_result` with `synergy_issue_ids` for jointly unblocked diamond dependents), while keeping single-ID `result` contracts intact and rejecting empty IDs (`86632206`, `518917b7`).
- **Scoped plans, enriched search/burndown/triage/forecast/sprint-list/sprint-show, centralized not-ready readiness, feedback parity, and historical diffs:** centralize `NotReadyLabels` on `model.ReadinessIndex.WithNotReadyLabels` / `IsNotReady` (preserving dependency `Ready()` topology while withholding `Claimable()`), wire `--robot-not-ready-labels` / `BV_ROBOT_NOT_READY_LABELS` into `--robot-blocker-chain` (emitting explicit `claimable` and `not_ready` with schema parity), `--robot-plan` (`GetExecutionPlanWithOptions`), and `--robot-search` (which now returns `status`, `priority`, `issue_type`, `labels`, `assignee`, `source_repo`, `is_actionable`, `claimable`, `not_ready`, and `actions`), enrich `--robot-plan` and `--agent-brief` `plan.json` with Graham `plan.capacity` bounds (1a/2a/4a) plus per-item `eta_days`/`eta_date`/`eta_confidence`/`risk_score`/`transitive_unblocks`/`estimated_days_saved`, switch `--robot-forecast all` to O(N) `NewETAContext` with velocity-calibrated Graham bounds in `summary` (honoring `--forecast-agents` and emitting `parallelizable_pct: 0` on serial chains), enrich `--robot-sprint-list` and `--robot-sprint-show` with active `CandidateIDs` scope (`--label`/`--recipe`/`--graph-root`) plus computed `status` (`active`/`upcoming`/`completed`/`unscheduled`), `is_active`, deduplicated `bead_ids`, burndown counts/completion, `on_track`, `at_risk` / `at_risk_count`, Graham `capacity`, mid-sprint `scope_changes`, per-bead breakdown, and aligned JSON schemas, deduplicate `sprint.BeadIDs` in `calculateBurndownAtWithThresholds` and attach Graham `capacity` bounds to `--robot-burndown`, wire learned `feedback.effective_weights` into `--robot-priority`, `--export-pages` / `--pages` `data/triage.json`, and `--agent-brief` `triage.json`, bind authority-verified `MutationSetPriority` `action`/`action_command` (withheld with `action_unavailable_reason` on `--as-of`/read-only/unproven sources) to `--robot-priority`, Static Pages `data/forecast.json`, and Executive `--priority-brief` (`| Command |` column when writable), wire baseline/proactive drift alerts into `--robot-triage` (omitted under `--brief`), cap items inside tracks under `--robot-max-results` rather than dropping whole trailing tracks, scope workspace `--diff-since` across member repositories, forward `BaselinePath` and `--robot-history-timeout-ms` in `--pages` wizard exports (including modifier-flag validation), hoist `--graph-root <id>` globally across CLI robot/export/brief/TUI surfaces (including `--bead-history`, `--robot-triage`, `--robot-next`, `--robot-graph` with recipe-before-BFS + depth-relaxing connectivity-preserving frontier capping, fail-closed out-of-scope `--robot-check-dep`, reload-safe `PreRecipeIssues` reset, closed/domain recipe preservation, authoritative full-source readiness, and `BaselineScope.GraphRoot` parity), wire `--force-full-analysis` into interactive TUI snapshots and workers, and keep history orphan detection (scoping probable beads before Top-3 truncation, skipping `ExcludedByScope` before generic-verb suspicion scoring across `DetectOrphans` and `AnalyzeCommit` with consistent `TotalCommits`/`OrphanRatio` adjustment and empty-scope enforcement, tagging `OrphanSignalHit.BeadID` across timing/file/author/message hits with the 35-pt message cap, re-sorting before `--robot-max-results`, and dropping out-of-scope-only candidates and untouched workspace repos) and label co-occurrence matrices strictly scoped (`5bee30dc`, `86632206`, `518917b7`).
- **Verified tracker commands across Drift Alerts, Cycle Breaks, Blocker Chains, What-If, Sprints, Capacity, Reports, Standalone HTML & universal TUI `Y`:** attach authority-verified `action` / `action_command` (gated on live `Origin`, `IsNotReady`, provisional `claim_safe`, and `--as-of` historical snapshots) to all 6 proactive `drift.Alert` / `analysis.Alert` types (`potential_duplicate`, `priority_mismatch`, `blocking_cascade`, `high_impact_unblock`, `stale_issue`, `abandoned_claim`) and `CycleBreakItem` (`MutationRemoveDependency`), wire verified `actions` / `claimable` / `not_ready` (plus ETA & risk on sprints, `claimable_count` with uncapped `actionable_count` invariant under `--robot-max-results` on `--robot-capacity`, and `--robot-not-ready-labels` / `BV_ROBOT_NOT_READY_LABELS` propagation across `--robot-alerts`, `--robot-drift`, `--robot-triage`, `--robot-whatif`, `--robot-sprint-show`, `--robot-capacity`, `--pages`, `--export-pages --watch-export`, and all TUI views & background reloads via `newTUIReadinessIndex`), render conditional `| Command |` columns in `--priority-brief` and Markdown/HTML reports (`--export-md`), add universal TUI `Y` verified tracker command copy across all 10 views (List, Detail, Actionable, Board, Tree, Graph, Sprint, Insights with `IsHeatmapActive()` guard, Flow Matrix drilldown, History) plus Alerts Panel Tab 0 `"Cmd (c to copy):"` display, surface `[not-ready]` badges consistently on active non-template/non-pinned/non-ephemeral issues across List, Detail, Board, Tree, Graph, Sprint, Standalone HTML (with ready-first Root Blockers sorting and DOM-safe `addMeta` preserving `📋 Fix Prio` click listeners), and Static Pages (`#/sprints` scope table, Modal root blockers, and Dashboard/Insights/Modal Triage & Drift alert copy buttons even without `.bv/baseline.json`), and add fail-closed `claimsProven` gating in `GenerateInteractiveGraphHTML` plus `env -u/--` argv / `top_picks` fallback hardening.
- **Robot protocol readiness/action parity, co-change hotspots, and Pass 39–40 hardening:** enrich `--robot-triage --brief` (`priority`, `type`, `claimable`, `not_ready`), `--robot-file-hotspots` (sorted `open_bead_ids` and `O(deg log deg)` `co_changed` peers via `TopRelatedFilePaths`), `--robot-graph` (`in_cycle`, `claimable`, `not_ready`, `actions`), `--robot-impact-network`, `--robot-causality`, `--robot-diff` (`issue_actions` and `modified_issues` readiness/actions), and `--robot-commit` (`reject_command`/`ignore_command` on linked beads only, removing invalid `reject_command` from unlinked orphans) with `--robot-not-ready-labels`, `--robot-docs`, and `--robot-schema` parity; enforce `--as-of` historical gating in `handleRobotNext` and `gateTriageForContext`, union `AddNotReadyLabels`, harden `computeBlockedCycleTime` for zero-timestamp/empty-status recovery, and complete `Ephemeral` exclusions across cross-repo flow, sprint, detail, insights, and capacity paths.
- **End-to-end readiness, actions, and correlation command parity across all robot surfaces, reports, and cycle-cut routing:** extend `claimable`, `not_ready`, and authority-gated `actions` / `confirm_command` / `reject_command` (respecting `--robot-not-ready-labels`, ephemeral exclusion, provisional `claim_safe=false`, `--as-of` historical snapshots, and `--workspace=<path>` routing) across `--robot-triage` (`Recommendation.NotReady` and `CrossRepoFlow.TopHandoffBlockers`), `--robot-forecast`, `--robot-insights`, `--robot-label-flow`, `--robot-burndown`, `--robot-orphans`, `--robot-commit`, `--robot-file-beads`, `--robot-impact`, and `--robot-related` (with JSON schema and `--robot-docs` parity), emit `Recommendation` `Command` + `[not-ready]` + Alert/Drift commands in `--priority-brief` and baseline-free `### Proactive Alerts` (gated by `--export-include-actions`) plus `[not-ready]` indicators in Markdown/HTML/JSON/CSV reports (using CommonMark §6.1 fenced code spans for embedded backticks), and compute explicit `blocked_hours` and `blocked_transitions` in `history.json` `cycle_time` while preserving git commit order under clock skew.
- **Recipe metrics & dependencies:** accept `risk`, `eta`, `slack`, and `kcore` (with aliases and missing-last ordering for `eta`/`slack`) in `recipe.SortConfig` and `recipe.ViewMetrics`, add `type`, `assignee` (including `"unassigned"`/`""`), and `repo` (authoritative `SourceRepo` before ID-prefix fallback) recipe filters wired across CLI and TUI (`302f1b85`), update `x/exp/slice` to `v0.1.0` with documented holds (`938540a8`), and report missing release-gate tools up front as skipped rather than failed (`390fb2a1`).

### TUI and Static Exports
- **Standalone HTML Hygiene & readiness filters, Static Pages offline export & Issues Batch What-If, and TUI dead-end closures:** add the 7th `Hygiene` tab, `#filter-status` readiness/structural filters (`claimable`, `not_ready`, `high_risk`, `articulation`, `in_cycle`), DOM-safe triage action controls, `#triage-cross-repo-summary` top-3 handoff blockers with two-way claim veto, and canonical `nodeById` cross-repo cycle protection in Standalone HTML (`graph_interactive.go` / `graph_render_beautiful.go`); add Static Pages offline readiness filters (`#filter-claimable-btn`/`#filter-not-ready-btn` with URL sync and fail-closed `claims_proven` persistence in `export_meta`/`meta.json`/`triage.json` and `getLoadedEnvelopes()`), client-side filtered CSV (CWE-1236 formula-neutralized), JSON, and Markdown export (`#issues-export-btn`), and Issues-View List/Board/Tree `W` Batch What-If with mobile-safe `#issues-batch-whatif-bar`; close TUI operator dead-ends with History Hotspots (`H`) `J`/`K` cursor + `o` open detail + `Y` copy command, Detail View `W` Batch What-If & `B` Root-Blocker Jump (auto-widening hidden status filters), and Alerts/Hygiene modal (`!`) `f` severity/type filter with cursor clamping and synced `docs/generated/keys.md` / `README.md`.
- **SQLite MV readiness/actions, workspace cycle-cut routing, TUI Insights/Flow/Alerts upgrades, and SPA lifecycle/hotspot polish:** persist `is_not_ready`, `is_claimable`, and active-only compact `actions_json` in `issue_overview_mv` (keeping live Pages bundles under the 23 MB MR-12 budget while unblocking `#11+` claim/show fallback across Table, Board, Tree, Modal, Execution Waves, Root Blockers, and the Graph Detail Drawer, and consistently scrubbing `data/triage.json`, `data/project_health.json`, and Standalone HTML embeds on unproven/historical exports), wire same-repo workspace-routed `dep remove` synthesis (fail-closed on cross-repo/control chars) into Insights `Suggested Fixes` (`Preflight Cut` / `📋 Copy Cut`) and Standalone HTML's cycle banner (`#btn-cycle-copy-cut`), add `[not-ready]` badges and guarded Claim copy buttons to Insights Cross-Repo Blockers and Label Top Unblocks, render `[data-cycle-blocked]` wait time in `#modal-lifecycle` and add client-side `#insights-hotspots-filter` for Code Hotspots, wire `W` Batch What-If (with `[W]`/`[not-ready]` badges, live sync, and first-`Esc` clear) into TUI Insights, `[not-ready]` + `u` top cascade unblocker selection into Flow Matrix (preserving active cascade detail across reloads while closing resolved endpoints), global `!` Alerts & Hygiene modal opening/focus-restore across all views, and stale/historical command gating plus verified alert command display in TUI Detail View.
- **Interactive graph, Main List, Board, Tree, History, Sprint, Detail & Insights upgrades:** add `D` (check add dependency), `X` (check remove dependency), and `c` (copy checked dep command) in Graph view, `X`/`c` cycle-cut removal preflight in Insights `PanelCycles` and authority-gated `c` priority/claim/show command copy in Insights `PanelPriority` (scoped to the Insights panel's visible set, honoring staleness/workspace/not-ready guards, O(deg) candidate filtering, rendered independently of `x` calc-proof toggle, cleared cleanly on jump/page/`Esc`/exit/recipe/label/time-travel, with 3-way `cyclesTruncated` cap disclosure), add compact `⚠XX%` Risk / `~X.Xd` ETA badges (across both default and recipe-configured rows with scoped `SortRisk` ordering and zero-alloc snapshot-swap cache handling) and `W` multi-issue Batch What-If in Main List (`[W]` badge + first-`Esc` clear), Board (`b`), and Tree (`E`) views (with `[W]` badges, viewport-budgeted banner, `ensureCursorVisible` clamping, first-`Esc` batch clear, `exitTreeView()` cleanup across all view exits, `whatIfBatchResult` invalidation on batch shrink, and `refreshTreeView` pruning), add `y`/`C`/`O`/`V`/`W` bead action parity (including `focusedIssueForSessions` + `[W]` badges) and compact `[P# · est · ⚠risk% · ~ETAd]` row badges to Sprint View, add `H` Code Hotspots & Co-Change leaderboard mode, candidate-scoped orphan filtering, and dependency-aware `SetIssues` cluster peers (including weight-1 `EdgeDependency` clustering in `pkg/correlation/network.go`) in History view (`h`), add High-Risk Watchlist to TUI Insights Priority and fix `width == 0` risk badge parity in Tree view, wire per-issue Alerts, lazy-cached Hygiene Suggestions, and full History context (event-only milestones, cycle time, related work) into the TUI Detail Pane and Static Pages Issue Detail Modal, surface `SkippedChecks` and origin-gated `c`/`y` copy of `SuggestedAction`/workspace-routed suggestions (with clamped cursor footer parity) plus Tab-1 auto-switch on dismissing the last alert in the TUI Alerts panel, and mark cut vertices only while active (`f2315d44`, `5abbc07e`, `bv-oonu.26`/`bv-oonu.27`).
- **History causality, risk/ETA list sorts, and scoped time travel:** add `W` causality/wait analysis in History view, per-repo qualified history orphans, `SortRisk` (`Risk ↓`) and `SortETA` (`ETA ↑`) list sort modes, and scoped workspace time travel while aligning `O` keybindings across views (`33a8cbfc`, `2f375ac9`, `9c0cceb1`).
- **Compact deduplicated Pages exports, tracker-aware CLI actions, safe bundle cleanup, filter registry, and real `first_render_ms`:** persist verified `tracker_cli` (`br`/`bd`) into `data/meta.json`, SQLite `export_meta`, and Standalone HTML `DATA` (with `actions.tracker` and `env`-aware `argv` fallback) so interactive Check Dep add/remove commands and HUD labels dynamically target `br` or `bd`, add authority- and history-guarded Claim / Show / Fix Prio copy buttons (`[data-modal-claim-cmd]`, `[data-modal-show-cmd]`, `[data-modal-priority-copy-btn]` with `z-[60]` toasts above modal, plus `[data-standalone-claim-cmd]` / `[data-standalone-show-cmd]` in Standalone HTML) and workspace-routed Hygiene Suggestion copy support (`getRoutedActionCommand`), record `has_drift` metadata (`6eb74b23`), confine bundle cleanup strictly to regular files inside the bundle and prune stale companions (`2c44321f`, `69c274e1`), report per-member growth when the Pages budget trips (`6bd8b659`), switch machine-consumed Pages and `--agent-brief` companion `history.json` to compact deterministic output with first-non-empty `commit_catalog`/`bead_catalog` deduplication plus compact per-bead `cycle_time` & canonical `milestones` (`created`/`claimed`/`closed`/`reopened`, staying under the MR-12 1.2 MB live budget) rendered in `#modal-lifecycle` (and `jq` hydration recipes in `helpers.md`), add mid-sprint `scope_changes` and re-linearized `ideal_line` to `data/sprints.json` / `--agent-brief` `sprints.json` and the `#sprint-scope-changes` strip in `#/sprints`, honor applied (`applied !== false`) feedback `effective_weights` across Insights weight bars, Adaptive badge, and reactive modal `score_breakdown_bars`, add authority-gated `[data-priority-copy-btn]` (`canEmitRoutedMutationCommand()`) to Priority Misalignment Alerts, strip wall-clock `.Elapsed` durations from `data/graph_layout.json` and enforce `RunToCompletion` in SQLite centrality under `SOURCE_DATE_EPOCH`, route `viewer_embed.go` workflow warnings to `os.Stderr`, wire real Chromium `first_render_ms` measurement into `TestExportPages_RecordsLoadSizes` (`bv-oonu.28`/`bv-oonu.29`), unify `viewer.js` filter defaults via `createDefaultFilters()` + `#filter-high-risk-btn` + removable high-risk/changed filter pills, harden `getHighRiskSummary()` reactive `dbVersion` & module-scope caching (bypassing Alpine Proxy), `DIFF_INDEX_CACHE` source+diff keying, and `ensureHistoryLoaded()` superseded-load awaiting, add Blocking Tree mode (`#issues-tree-mode-blocking`) with unblocks/risk/ETA pills alongside Parent-Child Hierarchy in Static Pages Tree view, deduplicate direct `/#/graph` `history.json` boot fetches, propagate `cyclesTruncated` + validated `(collateral: N)` re-sorting across Static Pages and Standalone HTML, add `risk` graph sizing/filter + Insights High-Risk Watchlist + Standalone HTML `High Risk` & `Structural` (Top-K / Parallel Cut / K-Paths) tabs & Cross-Repo summary, render `diff.json` cycle lists & metric delta chips and `drift.json` `baseline_description`/`skipped_checks`/`suggested_action`/clickable `issue_id` in Static Pages, compute exact `synergy_unblocks`/`synergy_issue_ids` + `parallel_gain` with pure-JS fallback in Static Pages Batch What-If (with 360px mobile HUD containment), and wire inline per-blocker removal preflight, Check Add Dep, and Batch What-If into Issue Detail Modal (`bv-oonu.26`/`bv-oonu.27`).
- **Decision intelligence, structural unlock plans, batch what-if, diff summaries, and check-dep HUD in exports:** surface `AdvancedInsights` (`TopKSet`, `ParallelCut`, `KPaths`), `global_capacity`, `suggestions`, `cross_repo_flow`, `active_sprint`, `baseline_drift`, and `label_cascades` in Markdown, HTML, and JSON reports (`--export-md --export-format json`), `--priority-brief`, `--agent-brief` `brief.md` (alongside Parallel Execution Tracks and Code Hotspots/Orphans), and Standalone HTML Graph (including `health_trend`, `removed_ids`, and git `history_stats` overlay badge); add decision-intel summaries, snapshot diff summaries, filtered what-if counts, computed requested metric columns, nil-issue guards in SQLite export, and interactive check-dep / batch what-if controls in HTML exports (`0177b16a`, `10ce5ebc`, `12851003`, `82b72c4a`, `f19e925a`, `7f955c6f`, `31ca0656`).

### Documentation and Verification
- **Registry-driven sort-mode docgen & post-`v0.28.0` docs parity:** derive `docgen.RenderSortModesTable()` from `ui.GetSortModeDocs()` covering all 9 `SortMode` values, update `README.md` (`nine distinct sort modes`, `risk`/`eta` recipe metrics, `--robot-check-dep` and batch `--robot-whatif` summary rows, `v0.28.0` archive examples), `SKILL.md`, and `docs/RELEASING.md` (`v0.27.0` and `v0.28.0` verification entries), add `c` to the Graph shortcuts sidebar, strip wall-clock compute durations from exported `data/triage.json` under `SOURCE_DATE_EPOCH` so `triage.json` and `coi-serviceworker.js` `OFFLINE_ASSETS` stay bit-identical under load, and isolate host `PATH` in `TestRobotAlertsSourceInconsistencyAndScopedLabelReadiness` so host-installed `bd` binaries do not affect synthetic Dolt workspace tests.

### Tests

- The CLI test for `--check-drift --robot-drift` source-inconsistency alerts no longer depends on the date it runs. It now pins the robot clock with `SOURCE_DATE_EPOCH` to six days after its fixtures. Its issues were last updated on 2026-11-14, so on the wall clock drift's stale rule added warnings from 2026-11-28, which also masked a downgraded source-inconsistency severity. From 2026-12-14 those warnings would have turned critical and changed the expected exit code from 2 to 1. Test-only; no product change.

---

## v0.29.1 — 2026-11-28

A patch release: the detail pane's "Priority Hint" line no longer flashes
each time the beads data is written, plus two release-gate follow-ups. No
command, flag or output format changes.

### TUI
- **Priority hints survive a reload (#217):** since v0.28.0, both reload paths (the default synchronous file reload and the background worker's snapshot) emptied the priority hints until the Phase 2 analysis of the new data finished. Every write to the beads data, for example an agent running `br`, made the "Priority Hint" line vanish and the lines below it jump. A reload now keeps each hint whose issue still exists, is still open, and still has the priority the hint was computed from; Phase 2 replaces the hints as before (`63287b74`). Stale hints are deleted in place, so the list badges and the insights panel, which share the same map, never show a hint for an issue that was just reprioritized, closed or removed (`9db3cf1c`). `TestReloadKeepsPriorityHintUntilPhase2` covers both reload paths.

### Release Gate, Tests and Documentation
- A History view regression test (A15-6, the blast-radius footer's "recent" closed count) stopped depending on the date it runs: it now evaluates the view at its fixture's own clock, so the closed bead no longer ages out of the 7-day window. It had started failing on 2026-11-27 with no code change. Test-only; no product change.
- The gate's self-tests (`tests/scripts/release_gate_test.sh` and `tests/scripts/graph_wasm_test.sh`) create their retained artifact directories under `${TMPDIR:-/tmp}` instead of a hard-coded `/tmp`. About 1.3 GB per run is kept on purpose, which could fill a small `/tmp` tmpfs even when the gate was given a private `TMPDIR` (`9f335e88`).
- `docs/RELEASING.md` and `bv-graph-wasm/README.md` name the pinned nightly's `rust-src` component as a graph-WASM rebuild prerequisite: without it the rebuilt module is 64 bytes shorter and stage 7 fails (`4adef7cb`).

---

## v0.29.0 — 2026-11-25

Pre-flight dependency checks and batch what-if in the robot CLI and the TUI,
plans and historical diffs that respect scope, History causality and Risk/ETA
sorts, decision intel and diff summaries in Pages exports, two Pages viewer
regressions found and fixed before release, and a release gate that names
every missing tool before it starts.

### CLI, Robot Protocol, and Analysis
- **Pre-flight dependency validation (`--robot-check-dep`):** add the 47th registered robot command (`--robot-check-dep fromID:toID[,from2:to2]`, intent alias `check-dep`) to validate proposed blocking edges against the full issue graph for cycles, readiness impact, cross-repo links, and writable same-origin command emission (`1b29841b`, `5bee30dc`, `eb4fab38`).
- **Batch counterfactual simulation (`--robot-whatif <id1,id2>`):** add `ComputeWhatIfBatch` in `pkg/analysis` and batch support in `--robot-whatif` (emitting `batch_result` with `synergy_issue_ids` for jointly unblocked diamond dependents), while keeping single-ID `result` contracts intact and rejecting empty IDs (`86632206`, `518917b7`).
- **Scoped plans and historical diffs:** honor `BV_ROBOT_NOT_READY_LABELS` / `--robot-not-ready-labels` in `--robot-plan` via `GetExecutionPlanWithOptions`, cap items inside tracks under `--robot-max-results` rather than dropping whole trailing tracks, scope workspace `--diff-since` across member repositories, and keep history orphan detection and label co-occurrence matrices strictly scoped (`5bee30dc`, `86632206`, `518917b7`).
- **Recipe metrics:** accept `risk` and `eta` in `recipe.ViewMetrics` (`302f1b85`).

### TUI and Static Exports
- **Interactive graph dependency preflight & cut-vertex accuracy:** add `D` (check add dependency) and `c` (copy checked dep command) in Graph view with automatic stale-verdict invalidation on reload/scope/time-travel changes, and mark cut vertices only while active (`f2315d44`, `5abbc07e`).
- **History causality, risk/ETA list sorts, and scoped time travel:** add `W` causality/wait analysis in History view, per-repo qualified history orphans, `SortRisk` (`Risk ↓`) and `SortETA` (`ETA ↑`) list sort modes, and scoped workspace time travel while aligning `O` keybindings across views (`33a8cbfc`, `2f375ac9`, `9c0cceb1`).
- **Decision intelligence, batch what-if, diff summaries, and check-dep HUD in exports:** add decision-intel summaries, snapshot diff summaries, filtered what-if counts, computed requested metric columns, nil-issue guards in SQLite export, and interactive check-dep / batch what-if controls in HTML exports (`0177b16a`, `10ce5ebc`, `12851003`, `82b72c4a`, `f19e925a`, `7f955c6f`, `31ca0656`).
- **Pages viewer fixes found before release:**
  - The "Changes Since" card added in `31ca0656` read `hasDiff` and `diffData`, which `viewer.js` never defined, so every dashboard load threw Alpine ReferenceErrors and the card never appeared. `viewer.js` now declares both next to the other optional companions and loads `data/diff.json` when `meta.has_diff` is set (`6a382568`).
  - In Tree mode, collapsing a node re-listed its descendants at the top level: the unvisited-row fallback added in `0177b16a` walked exactly the rows the collapsed walk skipped. The fallback now skips rows with a collapsed ancestor, and the browser journey's W30-6 check passes (`c21ef157`).

### Groundwork Not Yet Wired Into Commands
These land the library code and tests only; no command, view or export calls them in this release.
- `analysis.ComputeCrossRepoFlow` summarizes active blocking handoffs between repositories, and the insights model can render them in the priority panel through `SetCrossRepoFlow` (`47d98f9a`, `bc91ba87`).
- Export metadata gains an optional `has_drift` flag beside `has_diff`; it is omitted while false, so current bundles keep their meta shape (`6eb74b23`).
- `Bundle.RemoveManagedFile` removes a stale optional companion only when it is a regular file inside the bundle root, refusing escapes, absolute paths, directories and symlinks (`2c44321f`, `69c274e1`).

### Release Gate (#206)
- `scripts/release_gate.sh preflight` checks every external tool a complete gate needs without building or downloading anything: GoReleaser, PowerShell, Node, `jq`, `sha256sum`, the pinned graph-WASM nightly and its `wasm32` target, wasm-bindgen 0.2.128 and wasm-opt 132 (by version and executable hash), the Cargo registry cache, and any Rust build override the rebuild refuses. `run` lists the same gaps before stage 1, and a helper that exits 2 with an `INCOMPLETE:` line is recorded SKIPPED rather than FAILED; the receipt stays ineligible either way. `docs/RELEASING.md` gains a Required tooling table (`390fb2a1`, `538f399e`).
- The gate's own self-test no longer inherits the outer run's diagnostic settings (`RELEASE_GATE_SKIP`, `RELEASE_GATE_ALLOW_MISSING`, receipt and benchmark variables), which made a diagnostic run report stage 10 as FAILED (`501a58e7`).

### Tests, Dependencies, and Documentation
- When the Pages size budget fails, the test names each bundle member's recorded and current size, largest growth first (#204, `6bd8b659`). The gh-authenticated wizard prerequisite test uses its own temporary git identity instead of the developer's global one (`370f544f`).
- Take `golang.org/x/exp/slice` v0.1.0 (indirect; the module tree is identical to the pseudo-version it replaces) and record in `docs/planning/UPGRADE_LOG.md` why five other updates are held (`938540a8`, `6c3693c3`).
- `docs/RELEASING.md` describes earlier releases' gate hosts by role and no longer cites internal tracker IDs.
- **Registry-driven sort-mode docgen & post-`v0.28.0` docs parity (`09f6df4e`):** derive `docgen.RenderSortModesTable()` from `ui.GetSortModeDocs()` covering all 9 `SortMode` values, update `README.md` (`nine distinct sort modes`, `risk`/`eta` recipe metrics, `--robot-check-dep` and batch `--robot-whatif` summary rows, `v0.28.0` archive examples), `SKILL.md`, and `docs/RELEASING.md` (`v0.27.0` and `v0.28.0` verification entries), add `c` to the Graph shortcuts sidebar, strip wall-clock compute durations from exported `data/triage.json` under `SOURCE_DATE_EPOCH` so `triage.json` and `coi-serviceworker.js` `OFFLINE_ASSETS` stay bit-identical under load, and isolate host `PATH` in `TestRobotAlertsSourceInconsistencyAndScopedLabelReadiness` so host-installed `bd` binaries do not affect synthetic Dolt workspace tests.

---

## v0.28.0 — 2026-11-23

Time-travel clusters, orphan-commit audit, one-pass static export companions,
operational risk and collateral-aware cycle cuts, Darwin/ARM64 parity fixes,
and updated `modernc.org/sqlite` v1.63.0 with refreshed checked-in vendor
sources.

### TUI and Interactive Views

- Add an orphan-commit audit view beside bead and git history (`d27e18c3`).
- Add time-travel clusters and one-pass export companions (`9e58c163`).
- Surface priority hints, correlation feedback (accept/ignore triage
  recommendations), workspace badges, root blockers in the graph view, and
  capacity/what-if/file-hotspot panels without leaking hidden IDs (`50b26e1f`,
  `57fcf8b1`, `36d8bde9`, `afe77d21`).
- Step sprint burndown by calendar days, add sprint bead cursor bindings,
  forecast from cached snapshot ETAs, watch sibling beads externally, scope
  board/capacity/hygiene alerts, and avoid duplicate repo columns (`9767f654`,
  `2bb11fad`, `8e33fefe`, `2af3db8c`, `c3973d9d`, `95ec5965`, `adc83ab8`,
  `17bfe2ad`, `5b3e2973`, `dfbc7b08`).

### Static Pages Export and Viewer

- Publish operational risk (excluding null/non-numeric/negative scores from overview ranking) and collateral-ranked cycle cuts (`6c679b2b`), draw bridge and
  cycle-break overlays, sort real root blockers ahead of synthetic ones, keep
  what-if unlocks on active resolvable blockers, and collect SCC cycle IDs
  without repeated closers (`57f50143`, `102f88f9`, `41e24fa7`, `668e3d96`,
  `ddaf3044`, `39c9ff7e`, `09cde1e2`).
- Export label intelligence, forecast, sprint, and suggestion pages from a
  single full-graph analysis pass, attaching history, Graham capacity, label
  cascades, and per-bead commits to bundle metadata (`c5bdef92`, `9a1659e5`,
  `b935ee43`, `9529d445`, `cb5fe2cd`, `fe7640be`).
- Index and display `source_repo` across search, HTML tables, and the graph HUD
  with interactive source-repo filtering (`09cde1e2`, `91c0c50b`, `ca1669fb`).
- Render sprint dates in UTC, close the graph context menu when its node is
  filtered out, omit ETA rows for templates/pins/non-positive estimates, escape
  table code spans, and preserve distinct duplicate drift alerts (`b6e24247`,
  `1c38fbc2`, `a4fc5d29`, `01cebdac`, `81bf17fa`).

### Analysis, Correlation, and Cross-Platform Reliability

- Pass feedback weights into the priority-brief executive section (`e925dc78`).
- Cache snapshot ETAs with parity verification, count tombstones on calendar-day
  sprint burndowns, project sprint burndowns, canonicalize feedback SHAs
  (allowing a newer short confirm to replace an older reject), and contain bead
  paths (`81b08024`, `7019d3c0`, `ec64c6b6`, `f0bcc28b`, `5c1737d6`,
  `893c1e55`).
- Fix Darwin `kqueue` file watching, ARM64 FMADD rounding parity, macOS symlink
  parity, and Wave 22 metadata/cache/narrow-layout handling (`d14840ed`,
  `137b8731`, `c49f413f`).

### Dependencies and Documentation

- Update `modernc.org/sqlite` from `v1.58.0` to `v1.63.0` (with matching
  `modernc.org/libc` `v1.80.1`, `github.com/dustin/go-humanize` `v1.1.0`, and
  `github.com/ncruces/go-strftime` `v1.1.0`) and regenerate checked-in Go vendor
  sources (`go mod verify` clean, 0 `govulncheck` vulnerabilities across all 5
  release targets).
- Align sprint, board, and worker-log documentation with runtime behavior
  (`8fd27a77`, `6bbe32e4`).

---

## v0.27.0 — 2026-11-21

Security toolchain upgrade, 11-stage source+binary vulnerability release gate,
refreshed Go dependencies, and full Wave 18–21 reality-check hardening across
graph analysis, correlation, TUI, WASM, static Pages export, and the 46-command
robot CLI.

### Security build dependencies and release checks

- Address [#215](https://github.com/Dicklesworthstone/beads_viewer/issues/215)
  (`1774a69d`) and `GO-2026-6859` by requiring Go **1.26.11** (and `1.27.4` on
  the Go 1.27 branch) and upgrading `golang.org/x/net` from v0.59.0 to
  **v0.63.0**, alongside `golang.org/x/image` v0.48.0, `x/sync` v0.25.0,
  `x/sys` v0.50.0, `x/term` v0.48.0, `x/text` v0.44.0,
  `github.com/charmbracelet/x/ansi` v0.11.10, `github.com/mattn/go-runewidth`
  v0.0.31, `github.com/spf13/pflag` v1.1.0, `github.com/yuin/goldmark` v1.8.7,
  and `github.com/aymanbagabas/go-udiff` v0.4.2. Regenerate the affected Go
  vendor sources and checksums so offline builds use those versions.
- Fix `scripts/release_gate.sh preflight` to report an unpinned `govulncheck`
  binary earlier on `PATH` instead of aborting (`ValueError` /
  `subprocess.CalledProcessError` handling with regression coverage in
  `tests/scripts/release_gate_test.sh`).
- Select the compiler explicitly from `go.mod` in the retained DSR/`act`
  workflow inputs, disable automatic switching in release builds, and reject
  a compiler that differs from the approved pin. The Nix package and shell
  select Go 1.26.11 without changing the supported platform set.
- Require pinned source-mode `govulncheck` analysis for all five release
  targets (`518f1798`, `ec20e555`, `2e09b08e`, `ea614392`, `b522cfe4`). Bind
  the scanner and successful scan logs to the existing release receipt. Verify
  each packaged executable's compiler and linked dependency versions in
  addition to its revision, clean-source flag and checksums. Scan the
  executable extracted from each final archive before sealing it; failed scans
  or reseals invalidate earlier artifact approval. Reject ambient build flags
  that could supply external source or module inputs outside that receipt.
- Keep publication separate from packaging (`daabdc9f`). Archive names, target
  matrix, `CGO_ENABLED=0`, `checksums.txt`, and Homebrew/Scoop compatibility
  remain unchanged. Source installers verify the compiled toolchain before
  installation.

The fixes cover the reported certificate-trust, standard-library and HTML
parser/renderer advisories at their upstream fixed versions. The original
binary-mode report identifies linked symbols; it does not demonstrate that
every reported vulnerability has an exploitable execution path in bv.

### Changes already on main after v0.26.0

- **Hooks security and macOS process-group lifecycle** (`57efd344`, `c818b65e`,
  `17e24130`, `803db064`, `f2297dc3`): require explicit SHA-256 digest approval
  and user credential grants beyond the operational environment, support
  approved direct `argv` execution, enforce process lifetime and bounded output,
  and allow approved hooks to succeed on macOS once the leader process group
  exits.
- **Self-updater confinement and version-probe safety** (`db8e1c3c`, `7ab7f3d2`,
  `ad764169`): honor explicit credential denial and reject ambiguous consent,
  bind credentials strictly to HTTPS GitHub origins across redirects, and
  enforce `--version` probe output caps through `io.Copy`.
- **Export confinement, preview origin checks, bounded loader refreshes, and
  authority-bound UI saves** (`cd8b21c4`, `128fdda7`, `5b0701df`, `cc219bb3`,
  `4fba7a00`, `2f5b1d01`): require explicit user authorization for recipe
  template reads, bound `bd` refreshes while preserving validated snapshots,
  confine bundle writes and replace linked outputs safely, enforce local
  preview origins while holding the served directory, follow loaded workspace
  routes in watch mode, and bind editor saves to verified tracker authority.
- **Case-insensitive history reference matching and cache scoping**
  (`538a486d`): recognize lowercase bead references in commit messages and
  scope correlation caches to the active matcher policy.
- **Ready-by-default `--robot-triage` recommendations and non-null `labels`**
  (`964cb5ce`, `516e96aa`): emit `labels: []` arrays for unlabeled
  recommendations and filter `--robot-triage` to ready work by default with
  `--robot-include-inactive` opt-in.
- **Installer helper isolation and tracker housekeeping** (`78abab68`,
  `3b3625b7`): drain ready output in `install.ps1` tests, isolate tracker test
  helpers, and record root-cause follow-up on `bv-8k8m` after `bv-apal.20`.

### Wave 18–21 reality-check closure (2026-11-18..2026-11-21)

- **Analysis math, active-subgraph Slack/CriticalPath, and inherited Graham bounds**
  (`bv-apal.82`, `bv-apal.83`, `bv-xb1e`, `bv-9w8r`): unify `DepParentChild`
  unlock propagation, canonical label suggestions, and `ActiveBetweennessRank`;
  flip `ComputeLabelPageRank` edge direction to `dependent -> prerequisite`
  (verified by rapid `MR-6`); guard nil/uncomputed Slack against fabricating
  `"Zero slack on critical chain"` and compute memoized active-subgraph
  `ActiveCriticalPath`/`ActiveSlack` immune to closed historical chains
  (`MR-8`); honor explicit `--force-full-analysis` exact betweenness on `>=500`
  active nodes; align `ComputeProjectVelocity`, `eta.go`, and `abandoned_claim`
  closure/assignee semantics; report distinct downstream `BlockedCount` in
  `computeLabelAttention`; include inherited `DepParentChild` ancestor blockers
  in Graham makespan bounds (`MR-9`); and shield robot disk caches from
  non-`noms` Dolt subdir lock churn.
- **Correlation deletion parity, orphan-confirm loop, Drift & Cass**
  (`bv-rjas`, `bv-yl01`): unify full-file `.beads/issues.jsonl` deletion
  `EventDeleted` parity across `<64KB`/`>=64KB` blobs and causal history
  (`MR-7`); make `--robot-orphans` → `--robot-confirm-correlation SHA:BEAD`
  resolve unlinked repo commits end-to-end; align `defaultBeadsFiles` to prefer
  `.beads/issues.jsonl`; reject negative `source_drift_max_alerts`, honor
  unlimited `duplicate_max_alerts: 0` and explicit P0-only
  `high_impact_priority_max: 0`, populate `AlertPotentialDuplicate` `Labels`,
  and emit non-empty `SuggestedAction` across all 16 `AlertType`s; and harden
  `pkg/cass` pre-`rankAndLimit` `TotalFound` & PATH-present health status.
- **46-command CLI contract, Hooks `.git` isolation, Loader/Datasource/Recipe**
  (`bv-apal.88`, `bv-apal.89`, `bv-63za`, `bv-j1yw`): register `--robot-cass`
  (46th machine command); enforce exhaustive primary-flag exclusivity,
  `--db`/`--workspace` mutual exclusion, bare `--save-baseline`/
  `--robot-impact-network`/`--export-graph`, and `BV_BUILD_HYBRID_WASM=0`
  `.Bool()` parsing; lock all 46 commands and live `--help` flags via single-source
  `cliModifierFlagRules`/`cliPrimaryRobotCommandGroups` in
  `TestRobotRegistry_TotalContract`; stop hook discovery at `.git` boundaries;
  strip UTF-8 BOM before `TrimSpace`; follow `.beads/redirect` and
  `metadata.json` `"database"`; harden recipe symlink/size/natural-order
  handling; and unskip `TestLoadRealIssues`.
- **TUI auto-promotion, alt-screen silence, Time-Travel, width-60 MR-10 & 29/29 tests**
  (`bv-apal.84`, `bv-apal.85`, `bv-r7pf`, `bv-n3wp`): wire `SetSourceReload`
  background auto-promotion and default unset `BV_WORKER_LOG_LEVEL` to
  `LogLevelNone`; add Time-Travel `DiffStatusReopened`, `n`/`N` jumps, and
  Summary Panel; fix History Bead-mode filter isolation, Git unfiltered counts,
  and width-60 header clamping (`0` overflows across all 13 `--debug-render`
  views including `velocity`); fix Tutorial `G`→`k`/wheel, `U`-key check,
  `MarkdownRenderer` theme/override dark mode, `BoardModel` detail cache,
  `keybindings.go`-driven `?` Help Overlay; and upgrade all 29/29 formerly
  assertion-free `pkg/ui` & `pkg/watcher` tests (`0` zero-assertion tests).
- **Pages LiveReload/FD/Mermaid, WASM features/rebuild, 46/46 smoke & doc parity**
  (`bv-apal.86`, `bv-apal.87`, `bv-9xac`, `bv-itwl`, `bv-vjsx`, `bv-j9i7`):
  preserve semantic `issue_count` mismatch errors across near-deadline cloud
  deployment polls; switch LiveReload to trailing-edge debounce with recursive
  subdir watch; close `*safePreviewDir` in `Wizard.OfferPreview()` (verified
  across 40 live cycles with 0 leaked FDs); keep Mermaid `securityLevel: 'strict'`
  with DOM click delegation verified by real CDP pointer clicks in Chrome; wire
  real `bv-graph-wasm` Cargo feature gates + `opt-level = "z"` (`204 KiB` raw /
  `86 KiB` gz full, `82 KiB` gz core, bit-exact `verify_vendor.sh --source` and
  `graph_wasm_test.sh` wired in Stage 10); expand `scripts/robot_smoke.sh` to
  `46/46`; raise `pkg/workspace` coverage to `85.6%`; and reconcile all
  cross-document prose contradictions (`README.md`, `AGENTS.md`, `SKILL.md`
  `46/46`, `docs/*`, `bv-graph-wasm/README.md`, `pages_load.json`) under
  executable `TestDocsParity_*` guards.

### Post-516e96aa reality-check gap closure (2026-11-12)

- **Robot CLI contract, `--robot-drift`, and environment confinement**
  (`bv-apal.21`, `bv-apal.22`): derive primary robot flag sets and TTY query
  suppression directly from `RobotRegistry`; validate all 42 registered primary
  robot commands live against `--robot-schema` (fixing `null` slices in
  `CompareSnapshots` and `FindRelatedWorkAt`); register `--robot-drift` and
  wire live issue-level drift alerts; execute `--agents-add`/`--agents-update`/
  `--agents-remove` under `BV_ROBOT=1` with JSON receipts; route
  `--bead-history` with full `RobotEnvelope`; and enforce `internal/env`
  confinement via AST inspection.
- **Unified actionable-leaf readiness and `v8` `AGENTS.md` blurb**
  (`bv-apal.23`, `bv-apal.24`): filter umbrella container epics with open
  children and unify ready-leaf recommendation defaults across `--robot-triage`,
  `--emit-script`, `--agent-brief`, `--priority-brief`, and `--export-pages`
  (with `--robot-include-inactive` opt-in), backed by `v8` `AGENTS.md` blurb
  synchronization.
- **Git correlation engine overhaul** (`bv-pzpv`, `bv-apal.27`): replace
  per-commit regex scans with a single-pass Aho-Corasick dot-hierarchy matcher
  (`bv-oonu.21` never false-matches `bv-oonu`), synthesize `EventClaimed` and
  `EventClosed` lifecycle transitions for accurate `temporal_author` windows,
  admit mixed `.beads/` + code commits, emit non-null `commits: []` and
  deduplicated `BeadsClosed` slices, enforce `0700`/`0600` cache permissions,
  and repair `IncrementalCorrelator`.
- **Canonical subdirectory resolution, export/updater confinement, and watcher
  recovery** (`bv-apal.25`, `bv-apal.26`, `bv-02ez`, `bv-eput`, `bv-oonu.22`,
  `bv-oonu.23`): resolve `.beads/`, `.bv/`, `AGENTS.md`, `--as-of`, and
  `--workspace` from the canonical project root across nested subdirectories;
  decode `.bv/hooks.yaml` strictly with `yaml.Decoder.KnownFields(true)`;
  confine standalone HTML/DOT/SVG/Markdown exports via `SafeWriteOutput`
  (`os.OpenRoot`); track watcher replacement via `os.SameFile` with bounded
  0-byte truncate+rewrite settle retries and deterministic poll-clock tests;
  verify dry-run updater `checksums.txt` digests and stage binaries in
  `binaryDir`; and treat `EPERM` same-host PIDs as alive in `pkg/instance`.
- **Actionable centrality, unbiased ETA/Graham bounds, status conservation, and
  metamorphic proofs** (`bv-apal.28`, `bv-apal.29`, `bv-apal.32`,
  `bv-apal.33`): share `CandidateIssueSet` readiness across `--robot-priority`,
  `--robot-plan`, and `--robot-whatif`; compute active non-closed centrality
  normalization and `--robot-insights` bottlenecks/articulation/k-core; align
  `effectiveWorkMinutes` across ETA numerator and velocity denominator with
  Bühlmann–Straub empirical-Bayes label shrinkage and Graham (1969) parallel
  makespan bounds; conserve `StatusPartition` across triage
  (`readiness_blocked_count` + `deferred_or_parked_count`, preserving Issue
  `#165` `blocked_count`), plan, baseline, and drift; honor `.bv/drift.yaml`
  `sprint_blocked_days` and `sprint_inactive_days`; wire `pkg/metrics` timers;
  and enforce `rapid` metamorphic invariants (`MR-1`..`MR-5`) with a `6/6`
  mutation-kill matrix.
- **TUI state-machine polish, literal `docgen`, and `release_gate.sh preflight`**
  (`bv-apal.30`, `bv-apal.31`, `bv-jgz0`, `bv-8k8m`, `bv-oonu.24`,
  `bv-oonu.25`): preserve `$EDITOR` literals in `internal/docgen`; repair TUI
  focus/tutorial/shortcut transitions and `TreeModel.saveState` guards; honor
  `TMPDIR` in WASM/vendor scripts and clean up `install_ps1_test.sh` background
  jobs; add `scripts/release_gate.sh preflight` with cached-toolchain hints;
  stamp untagged VCS builds as `v0.26.1-dev+<rev>` (`flake.nix` pointing to
  `blob/main/LICENSE`); and synchronize `MANIFEST.json` and release docs.
- **Dense Brandes betweenness, `GO-2026-6859` `go1.26.11` verification, and
  high-leverage feature wirings** (`7f4f16c7`, `d8d6f2ba`, `bv-apal.34`,
  `bv-apal.35`): accelerate Phase 2 Brandes betweenness (`-89.4%` `FullAnalysis`
  latency) and memoize `GraphStats` copies (`0.0%` worst benchmark regression);
  upgrade local release gate verification to Go `1.26.11` (`0` Stage-11
  vulnerabilities); wire the one-time TUI `github.com` startup update-check
  footer disclosure (`StartupDisclosurePending` / `RecordStartupDisclosure`);
  support glob patterns in `--robot-file-beads` (`LookupByFileGlob`); expose
  dependency-aware transitive `blockage_cascade` in `--robot-label-flow` and the
  TUI Flow Matrix (`f`); align `--robot-capacity` global median ETA base under
  `--capacity-label`; remove the dead CSP-violating CDN fallback in `viewer.js`;
  and reconcile public formula, tutorial-key (`~` vs `` ` ``), and `SKILL.md`
  reference tables.
- **Wave 6 high-leverage runtime wirings across CLI, analysis, TUI, and static
  dashboard** (`bv-apal.36`..`bv-apal.41`): implement the documented
  `--robot-whatif <id>` command (`RobotRegistry`, `--robot-schema`, `--robot-docs`,
  TTY guard, and `ComputeWhatIf` candidate scoping); honor `--force-full-analysis`,
  persisted feedback weights (`.beads/feedback.json`), and `baseline.NewForDir`
  across robot/CLI commands; preserve `recommendations_by_track` and
  `recommendations_by_label` under `--brief` and `--robot-max-results`; enable
  cycle detection (`TriageConfig`), `ProjectHealth.Staleness` fallback without git
  history, and synthesized `Alerts` (`cycle`, `stale`, `abandoned_claim`,
  `velocity_drop`) in `--robot-triage` and `--priority-brief` (alongside What-If
  deltas, backed by single-pass $O(N + E)$ `ComputeLabelHealthScores` /
  `ComputeAllLabelHealth` indexing, slab-backed `model.CloneIssues`,
  integer-indexed `ReadinessIndex`, CSR-slab `NewAnalyzer`, and ungrouped
  `TopN`/`TopPicks` reason materialization); normalize active hybrid-search
  PageRank and
  open-only blocker counts with shared `analysis.GetGlobalCache()` and
  refresh-epoch singleflight coalescing across hash drift; add `--pages-subtitle`,
  `git_hash`
  stamping, and `ReplaceTitle`/`ReplaceSubtitle` + `SuggestRepoName` +
  `AttemptGHInstall` in `--pages`/`--export-pages`; wire TUI `ProjectDir` scoping,
  persisted feedback weights, in-memory `--as-of` semantic search, startup
  `AGENTS.md` blurb auto-upgrade modal, `;` shortcuts-sidebar `ctrl+j`/`ctrl+k`
  guard, and Cass relative-path resolution;
  and connect static-viewer Galaxy (`5`) preset, `T` time-travel, arrow-key detail
  sync, cycle-navigator buttons, error-modal actions, chart click-to-filter, label
  filtering, and multi-token search scoring.
- **Datasource fidelity, multi-repo/monorepo workspace parity, analysis/correlation
  hardening, TUI modal focus algebra, and static viewer Unicode/WASM parity
  (`bv-apal.42`..`bv-apal.49`):** unify SQLite (`beads.db`) and JSONL issue
  ingestion (`pinned`, `ephemeral`, `is_template`, `content_hash`, comment author
  normalization), single-repo custom `BEADS_DIR` correlation/orphan/export routing,
  multi-repo and Config-A/B shared-`.git` monorepo correlation (`--workspace`,
  `--repo` subtree scoping, `ExplicitIDAliases`, `AmbiguousUnprefixedIDs` subtree
  disambiguation, `TargetBeadAliases` for deleted/tombstoned beads, per-store
  `correlation_feedback.jsonl`, and aggregated sprint/burndown scoping), and universal
  `--limit` + pre/post export hook parity across `--export-graph` and
  `--priority-brief`; isolate persistent Layer-2 `head_artifact_cache` and
  `IncrementalCorrelator` keys by canonical bead-ID dictionary (`artifactOptionsHash`)
  while preserving metadata-edit reuse, exclude custom tracker paths (`storeDirRel` /
  `WithStoreDirs` / `WithSubtreeScope`), wire Phase 2–4 triage factors, parked/withheld
  quick-win guards, and `Snapshot.ComputeScopedCounts`; enforce 14-overlay 1:1 TUI
  modal Z-order, live `validateViewFocus` split-view resize/stacked-jump unwedging,
  Recipe Picker `ShowGraph`/secondary-view transitions, Time-Travel `Esc` cancel
  preservation, and History `Tab`/`o` file-tree + repo scoping; and add NFC + Unicode
  combining-mark FTS5/LIKE search with literal `_`/`%` wildcard escaping, monotonic
  Mermaid render sequencing, WASM cycle/metric fallbacks, non-blocking dependency
  views, and standalone HTML graph filters/Path Finder reset.
- **Wave 10 unwired-capability closure, `--robot-commit` & `--init-drift`, live
  SQLite/JSONL drift alerts, full-source readiness parity, TUI `TreeModeBlocking`,
  and static-dashboard/WASM bundle fidelity (`bv-apal.50`..`bv-apal.57`):** wire
  reverse commit-to-bead lookup (`--robot-commit <sha|ref>` / `bv commit <ref> --json`
  across `RobotRegistry`, `RobotSchemas`, single-repo & `--workspace`, and orphan
  candidate rescue), `.bv/drift.yaml` bootstrap (`--init-drift` with `--yes`
  overwrite guard), and live SQLite-vs-JSONL `source_inconsistency` drift alerts in
  `--robot-alerts`, `--robot-drift`, and `--check-drift` (`internal/datasource/diff.go`);
  filter cycle-creating missing-dependency suggestions via incremental
  `GetCycleFreeSuggestions` (`dep.Type.IsBlocking()`) before `MaxSuggestions` in
  `--robot-suggest`, suppress parked/deferred/template staleness, abandoned-claim,
  duplicate, and sprint `at_risk` false positives, and honor `BV_NO_SAVED_CONFIG`,
  `$XDG_CONFIG_HOME/bv/agent-prompts`, and `SOURCE_DATE_EPOCH` across preferences
  and baselines; preserve full-source `ReadinessIndex` (external cross-scope blockers
  and `TombstoneIDs`) across `--robot-label-health`, `--robot-label-flow`,
  `--robot-label-attention`, hybrid semantic search, `--diff-since` historical
  snapshots/commit timestamps, `--feedback-accept`/`--feedback-ignore`, and static
  SVG/PNG `#ffcdd2` blocked-node snapshots; wire TUI `TreeModeBlocking` (`m` in Tree
  View), active-filter Tree/Actionable/Board/Insights synchronization, multi-repo
  History correlation, Cass workspace/relative-path stripping, Flow Matrix/Attention/
  Sprint viewport scrolling & live refreshes, and `Recipe.Sort.Field = "updated"`;
  and complete static-dashboard WASM `criticalPathSlack`, `triage.alerts`,
  blocking-aware Blocked KPI/list/Kanban classification, offline `wasm/` service-worker
  manifest precaching, and `BV_BUILD_HYBRID_WASM=1` pre-manifest bundle staging.
- **Wave 12–13 historical/scoped robot purity, active-DAG critical-path recovery,
  TUI focus/advanced-insights/live-reload parity, and static-viewer/WASM/report
  completeness (`bv-apal.58`..`bv-apal.65`):** thread `--as-of` commit timestamps
  (`ReferenceNow()`) and pre-recipe velocity history (`VelocityIssues()`) across all
  Phase 2–3 robot handlers, `--emit-script`, `--priority-brief`, `--agent-brief`, and
  `--search`, isolate `--search` vector indexes per scope (`IndexPathForScope` +
  in-memory `memory://historical-...` on `--as-of`), honor `BEADS_DIR`/`.beads/redirect`/
  nested monorepo `.beads/` in `GitLoader` with fail-closed repo confinement, route
  `defaultStructuredRobotFlagForArgs` + 1:1 `tty_guard.go` structured-output boolean
  aliases, complete `DefaultFlagSections()` (`0` `"Other"` flags) + `RobotSchemas`
  (`source_authority`, `output_format`, `version`), wire `--agents-* --format json` +
  `RecordAccept`/`RecordDecline` + `--feedback-*` weights + `--robot-triage-by-{track,label} --brief`,
  and harden `install.sh` stdout purity, `--version`/`--from-source`, and `sha256sum` `*`
  binary-mode parsing; recover live critical-path heights/slack when closed/tombstoned
  issues form historical cycles, filter out-of-scope neighbor cycles from scoped
  `Insights`/`ProjectHealth`, populate 8-week `VelocityMetrics.Historical`, fail closed
  on `metadata.json`-bound corrupt sibling `beads.db` origins/authority across single-repo,
  `--db`, `--workspace`, and TUI reloads, and resolve symlinked SQLite + `-wal` freshness
  with trailing-edge `SourceWatcher` debouncing; isolate TUI secondary full-screen views
  from main-list key leaks, filter Insights calculation proofs to blocking edges, wire
  lazy Phase-2 `AdvancedInsights` (`CycleBreak`, `TopKSet`, `ParallelGain`, `ParallelCut`,
  `CoverageSet`), multi-repo/sibling-SQLite live reloads (`DisableInternalWatcher` +
  candidate-scoped background-promotion guard), scoped alerts/footer counts,
  `CapsLockTracker`, and multi-format `x` exports (`export.GenerateReport`); and wire
  `bv-graph-wasm` `kCriticalPaths(5)`, `whatIfCloseBatch`, `parallelCutDefault`, `bridges`,
  and `allWhatIf` into the static dashboard with active-only WASM `DiGraph` + mixed
  `recalculateMetrics` projection, enforce live-DOM XHTML allowlist sanitization
  (`renderSafeMarkdownFragment`) in standalone HTML graphs, register `bv_has_label`
  SQLite UDF (with `db.export` re-registration) for `!supportsJsonEach()` label filtering,
  sync Chart.js light/dark palettes, and add `--export-group-by`, `--export-format html`,
  recipe metrics, `.nojekyll`, SVG/PNG node `<clipPath>` clamping, Mermaid/DOT
  blocked/custom status classes, and pure-Go Pages/Cloudflare verification.
- **Wave 14–15 Pages data-leak confinement, `--robot-ignore-correlation` (`45`
  robot commands), scoped graph/capacity/search/drift invariants, TUI viewport &
  historical fidelity, and static/WASM/installer hardening (`bv-apal.66`..`bv-apal.73`):**
  eliminate cross-repo `bv --pages` data leakage (multi-repo `WizardConfig` keys,
  `BEADS_DB` directory support, zero `$HOME`/`/dp`/subtree crawling, and empty-project
  `isSuspiciousIssueCount(0, 0) == false`); register `--robot-ignore-correlation <sha:id>`
  (`45` total primary robot commands), add `orphans`/`drift`/`version` agent intents +
  `bv schema bead-history`, and complete `tty_guard.go` value-taking TUI flags; enforce
  candidate-scoped `NodeCount`/`EdgeCount`/`Density`, `0` 1-hop neighbor leakage across
  `--robot-insights`/correlation/orphan/related/network/causality/suggest/burndown
  (while preserving matching `--repo` deleted-bead correlation), Tarjan SCC-condensed
  `analysis.LongestWeightedChain` (`serial_minutes == critical_path_minutes`), isolated
  `historical-*` `.bvvi` `--as-of` CLI `--search` (with `--no-cache` and read-only
  memory fallback), symmetric `--diff-since` (`--workspace` + monorepo `beads_path` +
  `from_data_hash == to_data_hash`), and strict `BV_NO_SAVED_CONFIG`/`XDG_CONFIG_HOME`
  user-config isolation; harden `pkg/analysis` & `pkg/search` (`AllScores`/`UnblocksMap`
  beyond `TopN`, `ScopedGraphTotals`, candidate-scoped `generateParallelGain`,
  `DetectAtRiskWithReadiness` parent-epic exclusion, `AnalyzerMetricsLoader.WithNow`
  `StatusPinned: 0.2`, SQLite↔JSONL `dependencies`/`assignee`/`labels`/`defer_until`
  `source_inconsistency` diffs, workspace `cass` `Origin.WorkingDirectory`/`LocalID`,
  `KnownFields(true)` YAML validation, and `loader.SanitizedGitEnv()`); harden `pkg/ui`
  (full-corpus `TriageScores` + `UnblocksMap`, seamless `BackgroundWorker` promotion,
  `ReadinessScope.ReferenceNow`, `Model.SetSearchConfig` `HasPreset`/custom-weights
  fidelity, and modal/mouse/theme polish); and harden `pkg/export` + `bv-graph-wasm`
  (sink-ending `k_critical_paths`, self-loop/exact `cycles`, step-actionable `topk_set`,
  `coverageSetDefault`, `dependencyCone`, `HybridWasmCtor` `bv_hybrid_scorer` activation,
  COOP/COEP preview + `coi-serviceworker.js` `/__preview__/` safety, `SOURCE_DATE_EPOCH`
  determinism, tracked-only `ViewerAssetsFS` embed globs, `install.sh` stdin-`curl`
  auth/`vendor/modules.txt`/`FROM_SOURCE=0` hardening, and `flake.nix` `bvVersion`
  alignment).
- **Wave 16–17 active-subgraph metric isolation, multi-repo `--workspace --as-of`
  parity, dynamic parent-stopping What-If simulation, TUI `git:` historical/scoped
  correctness, and installer/updater environment hygiene (`bv-apal.74`..`bv-apal.81`):**
  eliminate closed/tombstoned hub dominance across priority recommendations,
  insights, baselines, static SQLite/JSON layouts, SVG/PNG snapshots, and standalone
  HTML/browser graphs (`ActiveBetweenness`, `ActiveCoreNumber`, `ActiveArticulation`);
  add single-pass zero-alloc Welford fan variance (`pkg/analysis/risk.go`),
  `NewReadinessIndexFromMap` `*extra` override, `StatusPinned`/self-loop guards in
  `generateCoverageSet`, `Baseline.Scope`/`MatchesScope` (skipping mismatched
  aggregate and baseline-cycle deltas without false `new_cycle` exit codes), bounded
  chronological `ExtractAllTemporalCorrelations` reopen windows + `GIT_NO_REPLACE_OBJECTS=1`
  `WaitDelay` git subprocess hygiene, and token-bounded `cass` FTS5 matching;
  complete `git:` historical TUI isolation (`Ctrl+R`/`F5` guard, `HEAD@{...}`-safe
  revision parsing, `guiEditorPath`, live->`git:` lock/sprint cleanup), candidate-scoped
  `FlowMatrixModel` cascades (`ComputeBlockageCascadeAtWithScope`), dynamic historical
  time-travel candidate evaluation (`LabelFilter`, `RepoFilter`, `WorkspaceInfo.Repos`),
  and test Phase-2 goroutine cleanup; land `bv-graph-wasm` `parallel_cut_filtered` +
  single-step `topk_set` chaining, dynamic `parent-child` open-ancestor stopping in
  arbitrary-target browser What-If (`whatIfClose`, `whatIfCloseBatch`, `allWhatIf`,
  `performWhatIf`), `ephemeral: 0.2` hybrid search parity across Go/JS/WASM, and
  `getReferenceNowMs()` timeline anchoring; and wire multi-repo `--workspace --as-of`
  & `--workspace --diff-since` (auto-discovery, `discovery.enabled`, `.beads/redirect`,
  cross-repo readiness under `--repo`, per-repo historical correlation SHAs), `--as-of`
  live correlation-feedback isolation, universal `exitCLI` `--cpu-profile` flushing,
  `--robot-max-results`/`--limit` list caps, `--export-include-actions`, and
  `BV_ROBOT`/`BV_OUTPUT_FORMAT`/`GOTOOLCHAIN=local` scrubbing across `pkg/updater`,
  `install.sh`, and `install.ps1`.
- **Wave 18–19 `--robot-cass` (`46` robot commands), `DepParentChild` What-If &
  unblock parity, TUI workspace/modal/board ergonomics, and static/WASM graph
  determinism (`bv-apal.82`..`bv-apal.89`):** register `--robot-cass <bead-id>`
  (`bv cass` / `bv sessions` intent aliases, `--as-of` pre-cutoff correlation,
  `--robot-max-results` session caps, and bounded `BV_CASS_SEARCH_TIMEOUT_MS`);
  enforce `--graph-root` subgraph `data_hash`/`scope_hash`/missing-ID exit `1`
  across `--robot-triage`, `--robot-next`, and `--robot-graph`, workspace
  `.bv/feedback.json` (`--feedback-*` + `--recipe` triage activation), monorepo &
  `BEADS_DIR`-isolated `--robot-burndown` `scope_changes`, `--db`/`BEADS_DB`/
  `BEADS_DIR` workspace isolation, bare `bv --export-graph`, `--export`/`--export-md`
  `--robot-not-ready-labels` claim gating, and strict primary/intra-group CLI flag
  exclusivity; traverse `DepParentChild` containers in `ComputeUnblocks`,
  `ComputeWhatIf`, and triage `buildUnblocksMap` (preserving future-deferred
  blockers), isolate robot disk cache freshness (`beadsTreeModTime`) to real issue
  stores (following symlinks, `metadata.json` targets, and `embeddeddolt` while
  ignoring sidecar/lock/`-shm` churn), enforce symmetric `SourceRepo` isolation in
  `SuggestLabels`, canonicalize `ComputeRiskSignals` 0-ULP dependency ordering, and
  fused single-pass JSONL validation; wire TUI workspace per-repo correlation/commit
  opening (`BeadRepoKeys`, `WorkspaceRepoTarget.Revision`), `RenderDebugView` for
  `flow`/`attention`/`labels`, unscoped->scoped `DataSnapshot.insights` guards,
  sliding-window `CassSessionModal`, dedicated `BoardModel` Markdown card rendering +
  viewport scroll preservation, and narrow-height modal layout bounds; and fix
  `bv-graph-wasm` `kcore` self-loops, deterministic `articulation` bridge ordering,
  and `betweennessApprox(0)` finite-zero guards (`verify_vendor.sh --source`),
  active-issue PageRank hybrid normalization, `!wasmReady` Tarjan SCC cycle fallback,
  active-only standalone HTML `DAG`/`#btn-top` ranking, `styles.css`/`graph_layout.json`
  cache busting, regular-file allowlisted `copyWasmAssets`, and `*int` `issue_count`
  Pages/Cloudflare deployment verification.

## v0.26.0 — 2026-11-02

### Fixes: live SQLite trackers

- **A load reads one consistent snapshot.** The issue cursor held one pooled
  connection while labels, dependencies and comments were read on another, so a
  `br` write landing mid-load could produce an open issue with no blocker:
  work shown as ready that was not. Every table is now read inside one
  read transaction, related records in one streaming pass per table, and the
  snapshot is released before validation
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/2b43691b),
  [related records](https://github.com/Dicklesworthstone/beads_viewer/commit/c604edc7)).
- **Native `br` deadlines and full issue details from SQLite.** When legacy
  columns were absent, the reader dropped metadata. It now preserves `due_at`,
  legacy `due_date`, estimates, design, acceptance criteria, notes and external
  references
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/3b8849ed)).
- **A partial read no longer yields a "complete" graph.** A skipped blocker, an
  invalid deferral or a failed related-table read used to become a successful
  but incomplete live graph. Live reloads now fail closed and keep the previous
  snapshot
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/d1ef8fbf)).
- **Live refresh keeps up and recovers.**
  - Continuous WAL writes could postpone a refresh indefinitely; each burst now
    has a maximum wait
    ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/90138b0f)).
  - After a notification overflow, a watcher error or loss of the watched
    directory, bv falls back to polling
    ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/78a0d368)).
  - A failed load is retried on a 5/10/20/30-second backoff without waiting for
    another file event
    ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/581700b7),
    [test](https://github.com/Dicklesworthstone/beads_viewer/commit/999bf792)).
  - A transient lock or WAL recovery is retried rather than cached as invalid
    ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/678a6e8e)).
  - A slow, superseded load can no longer overwrite a newer snapshot
    ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/a5acc7be)),
    and obsolete loads are cancelled with their worker
    ([cancellable reads](https://github.com/Dicklesworthstone/beads_viewer/commit/ac479059),
    [fix](https://github.com/Dicklesworthstone/beads_viewer/commit/ee81c286)).
- Opt-in regression tests against a real `br` binary (`BR_TEST_BIN`) cover the
  reader/`br` WAL-index interplay from beads_rust
  [#555](https://github.com/Dicklesworthstone/beads_rust/issues/555)
  ([tests](https://github.com/Dicklesworthstone/beads_viewer/commit/0ee3a2ad),
  [TUI sessions](https://github.com/Dicklesworthstone/beads_viewer/commit/f1354fca)).

### Fixes: correlation, exports and CLI

- **Correlation and exports stay on the selected source (`bv-apal.16`,
  `bv-apal.20`).** Several paths rediscovered the live JSONL file or walked
  current history after `--as-of` or a SQLite-only workspace had selected
  another source. History, triage, file relations, orphans, impact, causality,
  hotspots and graph export now use the selected source and revision, and
  SQLite-only workspaces count as valid live stores
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/0d624f9b)).
- **Visible output changes:** `--recipe` now applies to more non-TUI modes, and
  `--diff-since` scopes both snapshots the same way, so rows a recipe filters out
  of the historical side no longer show up as removals
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/0d624f9b)).
- **Native deadlines and external references everywhere (`bv-apal.17`).** JSONL
  loading decodes `br`'s `due_at` (authoritative over legacy `due_date`, as in
  SQLite). Due dates, deferral times and external references appear in the TUI
  details, Markdown export, the interactive graph export and search. The Pages
  SQLite export gains `due_date`, `defer_until` and `external_ref` columns
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/084f61e0)).
- **`--robot-by-label`, `--robot-by-assignee` and `--robot-min-confidence`
  help says they filter `--robot-priority` only** (GH #211), and the
  `--robot-by-assignee` rejection hint no longer suggests the label flag
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/719b8192)).
- **The exported page's label-legend close button works** (GH #197). It used an
  inline `onclick`, which the page's own CSP blocks; it now uses a listener, and
  a test keeps the viewer's scripts free of inline handlers
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/c6994875)).

### Fixes: TUI

- **A fuzzy filter can no longer crash the list** (GH #210). Jumps from other
  views, mouse wheel and clicks, `ctrl+d`/`ctrl+u`, `n`/`N` in time travel and
  the page-info line indexed all rows instead of the visible ones, which left
  the list on a page that does not exist and panicked on the next draw. They now
  select among visible rows, and the filter is cleared only when it hides the
  target
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/4dacc3ea),
  [follow-up](https://github.com/Dicklesworthstone/beads_viewer/commit/6c6efa15)).
- **View state survives refreshes; finished views are wired in (`bv-apal.18`,
  `bv-apal.19`, `bv-apal.20`).** Asynchronous updates no longer reset filters,
  sorts, recipes, selection or the sprint view. Also connected:
  - Insights heatmap navigation and drill-down;
  - context help (`~`), restoring the previous view;
  - the Label Dashboard velocity comparison, and the dashboard on wide terminals;
  - Actionable view paging and consistent clipboard keys;
  - `BV_SEARCH_*` hybrid-search settings, and the semantic index built in the
    selected workspace.

  Overlay shortcuts no longer eat characters typed into a text field
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/77df2300)).
- **The label picker accepts `j` and `k`** (GH #213). They were bound to
  movement ahead of the input, so "backend" became "bacend". Use up/down or
  `ctrl+p`/`ctrl+n` to move
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/4d8e32a0)).
- **The Insights detail panel has one width, and `<` / `>` resize it**
  (GH #214)
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/428e856e)).

### Added

- **`BV_CASS_SEARCH_TIMEOUT_MS`** (default `3000`) sets the time budget for the
  TUI's cass session lookup (`V`). A lookup that runs out of time now says it
  timed out (GH #212)
  ([feature](https://github.com/Dicklesworthstone/beads_viewer/commit/000226d2)).

### Other

- HTTP requests from the graph WASM build and the dashboard browser test name
  the project in their User-Agent
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/c8ed9a40)).
- Releases go through DSR; GitHub Actions is not used
  ([policy](https://github.com/Dicklesworthstone/beads_viewer/commit/efc1e251)).

---

## v0.25.2 — 2026-09-30

### Fixes

- **Views and the footer stay inside the terminal.** With the shortcuts
  sidebar off (the default), nothing stopped a view from drawing more rows or
  columns than the terminal has, so the footer could be pushed off screen and
  long lines wrapped. Insights drew about 67 rows in a 30-row terminal; board
  cards with long label or blocker lines grew taller than the space reserved
  for them; the tree view was one row too tall. Each view is now sized to fit,
  every view is clipped to the window as a last resort, and at 100 columns and
  below the footer drops whole hints (keeping `? help` to the last) instead of
  being cut mid-word
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/12ae9975)).
- **`install.sh` works with only `jq`.** The installer said "install python3 or
  jq", but picking the release archive only worked with Python, so a machine
  with just `jq` fell back to building from source. Both tools now work and
  are tested to give the same answer
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/409f0409)).
- **The macOS Go installer fallback runs and is checked.** When `install.sh`
  needs Go on macOS and offers the official `.pkg`, it never actually got a
  download URL, so that path silently did nothing. It now builds the URL from
  go.dev's file list and refuses to run the package unless its SHA-256 matches
  the one go.dev publishes
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/409f0409),
  [URL and checksum](https://github.com/Dicklesworthstone/beads_viewer/commit/a84e7081)).

## v0.25.1 — 2026-09-29

### Fixes since the September 16 entries

- **Shortcuts sidebar no longer breaks other views (GH #209).** With the
  sidebar open (`;`), only the list view made room for it. Board, graph,
  insights, actionable, history, tree, label dashboard, attention, flow matrix
  and the sprint dashboard were drawn at full width with the sidebar added on,
  so rows wrapped into each other and the footer was pushed off screen. Every
  view is now laid out in the space left beside the sidebar, overlays such as
  help and the pickers no longer get the sidebar next to them, and on a
  terminal too narrow for it the sidebar is hidden and the status line says why
  ([fix](https://github.com/Dicklesworthstone/beads_viewer/commit/d404af74),
  [row tests](https://github.com/Dicklesworthstone/beads_viewer/commit/1dd7282f),
  [live-reload speed](https://github.com/Dicklesworthstone/beads_viewer/commit/3924cdda)).
- **Dashboard time travel works again after merges.** `--export-pages` could
  skip `history.json` with the warning "timeline commit … missing from source
  history" once a branch that edited the tracker had been merged, so the
  exported dashboard had no time travel. The same happened when the tracker
  had been renamed (for example `beads.jsonl` to `issues.jsonl`) and an older
  branch that edited the old name was merged later. The timeline now orders
  its commits by their full Git ancestry
  ([merged branches](https://github.com/Dicklesworthstone/beads_viewer/commit/bbe40d02),
  [renamed tracker](https://github.com/Dicklesworthstone/beads_viewer/commit/d81990f4)).
- **The right tracker is loaded.** When `BEADS_DB`, `BEADS_DIR` or `--db` names
  a tracker directory, a newer export in an unrelated Git worktree can no
  longer win. A SQLite tracker whose recent writes are still in its WAL file is
  treated as fresh instead of losing to an older JSONL export, and when two
  files are equally fresh `issues.jsonl` is preferred over legacy names. The
  cached validation result is dropped whenever the source actually changes
  ([worktrees](https://github.com/Dicklesworthstone/beads_viewer/commit/9d829c05),
  [WAL freshness](https://github.com/Dicklesworthstone/beads_viewer/commit/b2ca798a),
  [name ties](https://github.com/Dicklesworthstone/beads_viewer/commit/c4d5afb6),
  [cache identity](https://github.com/Dicklesworthstone/beads_viewer/commit/76a55e12)).
- **Stable history and correlation output.** Several beads changed in one
  commit are reported in the same order on every run, commit references keep
  the full SHA, a commit seen through several bead histories is counted once,
  and a deleted bead's history now ends with its deletion
  ([ordering](https://github.com/Dicklesworthstone/beads_viewer/commit/61bbc9a4),
  [commit identity](https://github.com/Dicklesworthstone/beads_viewer/commit/04ea45c6),
  [deletion](https://github.com/Dicklesworthstone/beads_viewer/commit/d49d0e0f)).
- **Searching for an issue ID finds it.** Typing an exact issue ID now always
  shows that issue, even with hybrid ranking and more than 75 matches
  ([search](https://github.com/Dicklesworthstone/beads_viewer/commit/00225577)).
- **Agent-file reads are bounded.** Inspecting or updating `AGENTS.md` refuses
  files over 16 MiB, rejects a file that changes size while being read, and no
  longer follows a symlink to an unrelated file
  ([agent files](https://github.com/Dicklesworthstone/beads_viewer/commit/6faa297c)).
- **Source installs report the real compiler.** `install.sh` and `install.ps1`
  now print the Go version the build actually used (the module's pinned
  toolchain), not the version of the `go` command that launched it
  ([installer](https://github.com/Dicklesworthstone/beads_viewer/commit/be0e8beb)).
- Vendored dashboard libraries, the graph WASM glue and frozen test fixtures
  are byte-identical to their recorded hashes again; a formatting pass had
  rewritten them
  ([assets](https://github.com/Dicklesworthstone/beads_viewer/commit/d4e51d83),
  [fixtures](https://github.com/Dicklesworthstone/beads_viewer/commit/f9f0283f)).
- The exported dashboard of this repository now ships its database twice (as
  one file and as 1 MiB chunks) because the tracker passed the 5 MiB chunking
  threshold, so the recorded bundle size in `tests/artifacts/perf/pages_load.json`
  was re-measured (9.8 MB to 17.5 MB). The export code is unchanged; v0.25.0
  produces the same bundle for the same tracker.

### Dashboard graph and timeline

- The force graph now validates exported node positions and blocking edges
  against the loaded database, then paints matching positions without synchronous
  layout warmup. Completed PageRank and exact betweenness results can be reused;
  missing, invalid, or sampled results fall back to browser computation. Live
  physics and other browser algorithms remain enabled. Detail-pane resizing,
  cyclic fallback layouts, and graph-state resets are also repaired
  ([layout integration](https://github.com/Dicklesworthstone/beads_viewer/commit/2849f125),
  [rendering and metric reuse](https://github.com/Dicklesworthstone/beads_viewer/commit/04a0107b)).
- Timeline playback follows recorded Git lifecycle events, distinguishes removal
  from closure, preserves the observed baseline at the retained history boundary,
  and supports reverse scrubbing. Nodes fade, grow, pulse, and shrink; reduced
  motion skips transitions. Sprint buttons use current definitions. Playback
  resets on graph replacement and avoids repeated synchronous layout warmup
  ([recorded events](https://github.com/Dicklesworthstone/beads_viewer/commit/ae8bc598),
  [removal](https://github.com/Dicklesworthstone/beads_viewer/commit/53d97f69),
  [canvas animation](https://github.com/Dicklesworthstone/beads_viewer/commit/a689e4f6)).
  History remains bounded to 500 commits and the current export's issue universe.
- Real Chromium desktop/mobile-viewport journeys verify controls, drawing,
  fallbacks, detail interaction, and offline updates. A 1,000-node, 21-commit
  fixture measured playback p99 at 33.3 ms in both viewports. This is not a
  physical-phone result or the separate CLI/TUI performance qualification.
  Original workstreams `bv-643f` and `bv-z38b` are complete.

### Tree visibility, terminal integration, and history

- Tree view keeps rootless parent-child cycles visible and preserves repeated
  cycle/diamond occurrences when replacing analysis snapshots
  ([display roots](https://github.com/Dicklesworthstone/beads_viewer/commit/6a7252b1),
  [snapshot copying](https://github.com/Dicklesworthstone/beads_viewer/commit/6334631d)).
- Clipboard copy can fall back to OSC 52 over SSH when local helpers are absent
  or fail. tmux receives the raw sequence; GNU screen retains its passthrough
  wrapping ([clipboard repair](https://github.com/Dicklesworthstone/beads_viewer/commit/bc475f3c)).
- Windows automatic theme selection can query Windows Terminal's background;
  `BV_NO_BG_QUERY` disables the query. Parser and cross-build checks pass, but
  actual Windows Terminal console I/O remains unverified
  ([background query](https://github.com/Dicklesworthstone/beads_viewer/commit/240b0fa0)).
- Filtered history requests can reuse fresh full-history event caches when
  both Git blob identities match. Rebuildable event caches no longer require
  a durability flush; corruption still triggers reconstruction. Real Git
  regression tests cover freshness, identity, filtering, and interrupted writes
  ([cache and documentation checks](https://github.com/Dicklesworthstone/beads_viewer/commit/04a0107b)).
- Public guidance now describes actual search, history, routing, and forecasting
  behavior. Copied recipe and robot queries execute against real fixtures,
  including lifecycle duration units. Overall documentation qualification still
  depends on the open performance and native-platform work
  ([guidance corrections](https://github.com/Dicklesworthstone/beads_viewer/commit/c2093e57)).
- `--robot-docs` no longer tells agents that TOON "saves ~30-50% tokens" and no
  longer offers `bv robot-triage --toon` as the token-saving example. The
  measured artifact records TOON at 0.93x JSON for `--robot-graph` and 1.09x to
  1.15x for the nested payloads, and the guidance now says so and points at
  `--stats`. When no `tru` encoder is discoverable, `--format toon` also stops
  declaring `output_format: "toon"` over JSON bytes; the envelope now reports
  `json`, matching the fallback warning already printed on stderr. The
  `--robot-schema` entry for `Cores` and `Slack` is corrected from `object` to
  `array`, which is what `--robot-insights` emits.
- A full README and root `SKILL.md` audit against the current code corrected the
  fuzzy-filter field set, the HTML export's search fields and its 2-character /
  8-result limits, the board age band at exactly 30 days, the untyped dependency
  as a blocking type, the informational status of `related` and
  `discovered-from`, the correlation feedback stats fields and the unwritable
  `ignore` decision, the Cass session modal mock and its relative timestamps,
  the eight-hour workday used by `--robot-capacity` and `--robot-forecast`
  summary days, the hybrid-only candidate widening, the impossible `"ms": 0` on a
  skipped metric, the `--robot-diff` cycle field names, the `--robot-recipes`
  example descriptions, and `SKILL.md`'s claim that `.status` is top-level on
  `--robot-triage`. The in-app tutorial no longer advertises fuzzy search as
  typo-tolerant or the hashed-keyword embedder as meaning-based.

### Duplicate detection and rendering

- Duplicate detection now retains only the requested best candidates for
  unique issue IDs instead of storing and sorting every matching pair. It
  preserves score/ID ordering and source-specific keyword explanations;
  repeated IDs retain the existing full-sort behavior. Earlier changes defer
  explanations until selection, compact candidate storage, and reuse overlap
  counts. In the dense 500-issue benchmark requesting 20 suggestions, the
  final bounded-selection step reduced median allocated bytes from 42.8 MB
  to 2.18 MB and median time from 232 ms to 31 ms across five runs on the
  same Linux worker with Go 1.26.8 and
  GOMAXPROCS=4. Overlap enumeration can still be quadratic
  ([bounded selection](https://github.com/Dicklesworthstone/beads_viewer/commit/f4c7310f6a64ab8fe964cf3ba877874a020d9abb);
  [source-pair regression](https://github.com/Dicklesworthstone/beads_viewer/commit/2d57b6ae)).
- Reusable theme styles precompute ANSI palette conversions while retaining
  live light/dark and terminal-profile selection. Exact rendering comparisons
  cover all four profiles; out-of-range numeric colors preserve their original
  lazy behavior. The focused ANSI256 label benchmark uses nine allocations
  instead of ten; it does not establish an application-wide latency gain
  ([palette conversion](https://github.com/Dicklesworthstone/beads_viewer/commit/174b1d3aea10bc6e95b21cba35d1e0b2bc371cdd)).
- Panel borders now reuse that palette conversion instead of repeating it for
  each border character. Exact comparisons preserve output across profiles,
  light/dark settings, and narrow layouts. In five runs rendering two 65×40
  panels with ANSI256 dark colors, median time fell from 0.780 ms to 0.443 ms
  and allocations from 1,658 to 1,494 per iteration. This measures panel
  rendering, not complete UI latency
  ([panel borders](https://github.com/Dicklesworthstone/beads_viewer/commit/5614d89e55baefcbdfbdb72f4a27b0493bead01a)).
- A priority-confidence test now uses the calculator's fixed clock when
  selecting its fixture, preventing calendar-dependent staleness from
  invalidating the test. Its confidence thresholds and assertions are unchanged
  ([fixture clock](https://github.com/Dicklesworthstone/beads_viewer/commit/f513f0194383deceb938aa3656c27898c47d3047)).

These changes advance `bv-apal.1`; its full performance qualification remains
open. All 36 current-only UI cohorts passed the unchanged 50 ms limits on
hz4, with 36,000 samples and a worst p99 of 34.47 ms. This does not replace
the original paired UI and CLI matrix.

### Nix usage and verification

- The README now explains that another flake's `nixpkgs` configuration does
  not configure `bv`'s own import. Consumers of its exported package must keep
  the documented explicit unfree allowance
  ([corrected instructions](https://github.com/Dicklesworthstone/beads_viewer/commit/c938d4000fa9fe8c646f9ef8eae4f44205c23053)).
- Native Linux amd64 Nix build and executable checks were completed against
  the v0.25.0 source. The subsequent RCH source-verification timeout and the
  remaining native-platform gaps are recorded separately in
  [release verification](docs/RELEASING.md); this does not close `bv-oonu.9`.

## v0.25.0 — 2026-09-12

Published from `87cee258` after all ten release-gate stages passed through
RCH with no skips. Five platform archives, checksums, the sealed gate receipt
and a packaged-binary SBOM were uploaded with DSR; all 14 assets were downloaded
and verified before publication. Homebrew and Scoop manifests were updated.
Native Linux amd64, macOS arm64 and Windows amd64 installer/update checks passed,
as did the packaged binary's desktop/mobile/offline browser journeys. Native
source-build acceptance and the incomplete P1 performance matrix remain open.

### Priority recommendation performance

- Cascade simulations now reuse sorted dependency and hierarchy adjacency
  instead of rebuilding it at every step. Completion state and readiness checks
  remain specific to each query ([frontier reuse](https://github.com/Dicklesworthstone/beads_viewer/commit/01383eb6a3ab2f5bac5a95f7596aa3f89ecb510f)).
- Enhanced priority recommendations, used by `--robot-priority`, now reuse one
  completed analysis snapshot across the batch instead of rereading the analysis
  cache for every issue. Scoring, explanation fields, ordering, and output caps
  are preserved ([snapshot reuse](https://github.com/Dicklesworthstone/beads_viewer/commit/c3091424a5895e62e1aa8c59ca8ca41fa7f24ee0);
  [full-output regression](https://github.com/Dicklesworthstone/beads_viewer/commit/10666a6a74980ba4c39fa0f67081cab510b0e0cf)).

### Performance verification and documentation

- Failed CLI measurements now report sample identity, elapsed command time,
  and cancellation state captured before diagnostic files are written. Slow
  artifact writes cannot retroactively make a command failure look like a
  timeout ([diagnostics](https://github.com/Dicklesworthstone/beads_viewer/commit/3bc5c15c481b299a4fbec20ca9f1ab513dd1f096)).
  The original incomplete P1 matrix remains open.
- The September 11 source measurement passed all 144 current UI cohorts at
  the original 50 ms p99 and delivered-handler limits; the worst cohort p99
  was 46.472 ms. The overall matrix failed when a baseline process was killed
  in the last timed CLI cohort, leaving 70 of 72 records complete. The README
  and [performance guide](docs/performance.md#september-11-2026-measurement-attempt)
  distinguish those outcomes and keep the P1 work open. This adds measurement
  evidence, not a runtime optimization or release qualification.
- Documentation now distinguishes settled navigation from startup and
  background preparation, and makes dependent readiness conditional on
  remaining prerequisites and eligibility. The v0.22.0 entry names the
  50 ms interaction target while preserving its original measurements.

### Workflow data and static dashboards

- SQLite dashboard rebuilds construct a private database before publishing it.
  A failed construction preserves the last good database, and readers no
  longer lock a partially populated export. On Windows, an open reader may
  still prevent replacement; that failure preserves the prior database.
- FTS indexing, materialized-view creation and export metadata now each use
  one transaction. This reduces repeated disk syncs and rolls back the related
  writes if a later statement fails, without disabling SQLite durability.
- Source discovery now honors `issues.jsonl`, then `beads.jsonl`, then
  `beads.base.jsonl` before comparing the selected export with SQLite and
  worktree sources. A newer sync snapshot cannot replace current issue state,
  and an empty export stays empty. Sidecar-only directories no longer bypass
  the filename allowlist through the fallback loader; explicit file overrides
  remain available. Human commands now report ignored left/right merge
  artifacts while robot stderr stays clean (`bv-mvvu`, `bv-uoyj.1`).
- SQLite live refresh now detects committed WAL updates in event and polling
  modes. TUI and watched Pages exports update while the writer remains open;
  checkpoint removal of the WAL is handled without reporting the database
  itself as removed (`bv-oonu.21`;
  [WAL refresh](https://github.com/Dicklesworthstone/beads_viewer/commit/cd100c661a5bb7ce751b6e10a45c5af16af34ce5)).
- Live TUI refreshes and single-repository watched exports now use the source
  that successfully loaded at startup. A corrupt newer file can no longer
  redirect the watcher away from its valid fallback. Explicit JSONL and SQLite
  selection remains supported. Historical `--as-of` exports reject
  `--watch-export` before writing files (`bv-oonu.20`;
  [source repair](https://github.com/Dicklesworthstone/beads_viewer/commit/ccc166e9c43f200e3c8d5b26136a4c25a2c0ebe8)).
- SQLite and JSONL loading now retain nonblank custom workflow statuses and
  relationship types. `conditional-blocks` and `waits-for` affect blocking
  analysis; custom statuses do not automatically become claimable
  ([loader change](https://github.com/Dicklesworthstone/beads_viewer/commit/55ec82b8ceb099222de99e2fdbe23329c91e9bd1)).
- Recipe validation now rejects a blank `filters.status` entry with a message
  that says so, instead of calling it an unknown status. Since the loader change
  above the check has accepted custom workflow states such as `done`; only the
  error text and the `Validate` documentation still described a closed
  vocabulary.
- Static dashboards now include both blocking variants and legacy untyped
  dependencies in their relationship lists and browser graphs. Active ID lists
  agree with blocker counts, including after either endpoint closes, so blocked
  work no longer appears ready because its relationship type was omitted.
- In issue details, `h` now navigates to a prerequisite and `l` to a dependent,
  with stable ordering. The export and real Chromium regressions are tracked by
  `bv-oonu.12`
  ([dashboard repair](https://github.com/Dicklesworthstone/beads_viewer/commit/1c768eacdfcec4937c018b3c1e5febb7091cfc7c)).
- “Simulate Close” now follows dependencies in the correct direction and shows
  the engine's actual direct and downstream counts. Priority picks and cascade
  cards show their calculated gains. Deleted prerequisites and closed rows
  excluded from the dashboard remain resolved in both browser graph engines.
- Graph simulation and reset use the bundled renderer's redraw API; cancelling,
  reloading or cleaning up a simulation cancels its pending animation callbacks.
  The rebuilt graph WASM preserves unrelated graph metrics. Real Chromium
  regressions and source-rebuild evidence are tracked in `bv-oonu.13`
  ([simulation repair](https://github.com/Dicklesworthstone/beads_viewer/commit/40a7cd07d0dab2d8a2a7a8c0ee1874b120fe3d9a)).
- HITS hub and authority panels now display the bundled engine's scores and
  open their ranked issues. Their JavaScript consumer previously read field
  names that the engine does not return (`bv-oonu.14`).
- Dashboard ready counts, quick wins and Ready/Blocked filters now use the
  full-source readiness snapshot. Missing or filtered prerequisites, inherited
  parent gates and deferral no longer disappear from eligibility checks;
  resolved prerequisites still satisfy them when omitted from the display.
  Ready cards include eligible in-progress work. Active-node counts include
  each unresolved issue once and remain numeric when a status group is absent
  (`bv-oonu.15`;
  [rankings and readiness repair](https://github.com/Dicklesworthstone/beads_viewer/commit/51d25a80991e2488f85eb030ceb7d8d126d8f9ba)).
- Direct dashboard exports now apply recipes, including sorted `max_items`
  selection. Watched exports reapply repository, label and recipe filters to
  each reload instead of expanding to the full dataset. Hidden prerequisites
  still govern readiness, newly matching issues enter the selection, and an
  empty selection clears old rows (`bv-oonu.16`;
  [export scope repair](https://github.com/Dicklesworthstone/beads_viewer/commit/d10d341dfb46412cffdcee7641b3f67a3b53b015)).
- Missing or filtered dependency endpoints no longer crowd real issues out of
  WASM-backed ranking panels. HITS, k-core, slack and metric fallback lists
  apply their limits to exported issue rows while preserving full-graph scores
  (`bv-oonu.17`;
  [ranking limit repair](https://github.com/Dicklesworthstone/beads_viewer/commit/3a56b9224ab621f2b178caf2453c4c1685efa62c)).
- Interactive HTML and static SVG/PNG graph exports now honor recipes,
  including custom files, sorted limits and label/repository intersections.
  Actionable selection retains full-source prerequisite checks; an empty
  recipe selection reports an error without creating a graph (`bv-oonu.18`;
  [graph recipe repair](https://github.com/Dicklesworthstone/beads_viewer/commit/75be8362f67709e74266f709644b7b4465b706c7)).
- Dashboard Priority Picks now restrict candidates before optimizing gains.
  Missing issue IDs cannot be selected or implicitly completed to inflate
  another issue's gain. Cascade suggestions and actionable lookup use the
  exported full-source readiness snapshot. The rebuilt WASM preserves results
  for callers without candidate restrictions (`bv-oonu.19`;
  [candidate selection repair](https://github.com/Dicklesworthstone/beads_viewer/commit/5efb1daf3f3f61fe2122ba4c5033deb438b4db2f)).
- Label-scoped insights rank hypothetical completions only for selected issues;
  neighboring context can no longer take a result slot. Top-k candidate counts
  use the same selection, while graph metrics and unresolved prerequisites
  retain their context (`bv-xbvo.11`;
  [scoped ranking repair](https://github.com/Dicklesworthstone/beads_viewer/commit/f24e2df76c0af757f0a0322bccd78f1d62ed63c5)).
- Capacity reports now use full-source readiness and intersect global selection
  with `--capacity-label`. Missing prerequisites, inherited parent gates and
  parked/deferred work no longer produce false actionable counts. Direct
  bottlenecks exclude non-blocking relationships, resolved endpoints and
  duplicate pairs; result ordering is stable. The duration calculation remains
  a heuristic (`bv-xbvo.12`;
  [capacity repair](https://github.com/Dicklesworthstone/beads_viewer/commit/ab144521b77114c45341733d5179009962cfb193)).
- Capacity path calculation now shares suffix results on acyclic graphs,
  avoiding exponential enumeration of overlapping paths. It preserves the
  chosen path, ties and estimates; reachable cycles retain the original
  exhaustive search. A dense 26-issue fixture fell from a 3.55-second median
  to 64 ms across ten measured runs per binary (`bv-xbvo.14`;
  [capacity performance repair](https://github.com/Dicklesworthstone/beads_viewer/commit/06cc108f3dbb6df725e1616bfba1c079ad7b84b2)).
- Forecasts now honor global selection intersected with the forecast label
  and sprint. A single requested issue must also pass these filters; an
  excluded ID returns an error. Selected estimates retain their loaded
  dependency and closure context (`bv-xbvo.13`;
  [forecast scope repair](https://github.com/Dicklesworthstone/beads_viewer/commit/9de473f47d66ec36c2103af928915f9fef5204b2)).

### Build requirements

- Source builds now require Go 1.26 or newer, with Go 1.26.8 selected by
  `go.mod`. Both source installers enforce the same minimum. The Nix flake
  moves to the 26.05 package set, which supplies Go 1.26.7.
- Terminal rendering, Unicode normalization, HTML parsing and graph-image
  dependencies are updated. The four local dependency patches remain in place;
  [upgrade notes](UPGRADE_LOG.md) record the individual transitions and tests.
- The SQLite module moves from 1.52.0 to 1.58.0, updating the embedded engine
  from SQLite 3.53.2 to 3.53.4 with the module's required libc version.
- The bundled graph WASM and JavaScript glue are rebuilt with wasm-bindgen
  0.2.128 and refreshed Rust dependencies. Independent builds from two compiler
  locations produce identical assets; the graph fixtures, viewer HITS adapter
  and corruption controls pass in Node WebAssembly execution.

### Vendored dependency patches

- The four locally patched dependencies (`chroma`, `glamour`, `reflow`,
  `go-json`; see `docs/PROVENANCE.md`) now live under `third_party/` as
  complete Go modules reached through `replace` directives in `go.mod`, so
  `go mod vendor` copies the patched sources instead of silently reverting
  them. Previously the patches existed only as hand edits inside `vendor/`,
  and a routine `go mod vendor` reverted all four, including the go-json
  decoder-cache race repair that no `-race` test exercises. A new e2e
  check fails when `vendor/` and `third_party/` disagree, and
  `docs/RELEASING.md` documents editing, upgrading and retiring a patch.
  The vendored package sources remain byte-identical to the previously
  committed patched files.

### Dependency inspection and documentation

- Cass session lookups now run in the background, keeping navigation and
  resizing available while Cass responds. `V` or Esc cancels a pending lookup;
  results from an older selection or dataset cannot open a stale modal.
  Refreshed data receives a fresh correlation cache. `V` also works from the
  detail pane, and closing the modal restores its originating view (`bv-xiyd`;
  [responsiveness repair](https://github.com/Dicklesworthstone/beads_viewer/commit/4ffc37c6f162d3e5b9de6f35511744ca12a0a2eb)).
- Cass session lookup now reads the actual `hits` response and requests the
  title, preview, workspace and millisecond timestamp fields used by the UI.
  Pressing `V` can show sessions from a searchable stale or rebuilding index
  while retaining its health warning. Cached sessions keep their computed
  scores and match reasons; failed or partial lookups remain retryable instead
  of becoming cached empty results (`bv-8phk`;
  [search adapter](https://github.com/Dicklesworthstone/beads_viewer/commit/fe88cfb7),
  [cache repair and live verification](https://github.com/Dicklesworthstone/beads_viewer/commit/c008a9b7f955680e17baebcc0e35de83efe3804d)).
- README examples now place impact-network fields under `network`, show
  priority reasoning as an array and use the actual alert fields. Flow Matrix
  rows are documented as blockers and columns as dependents; saved-baseline
  drift checks are distinguished from Git-revision comparisons. Cass scoring
  and modal controls now describe the implemented behavior
  ([documentation corrections](https://github.com/Dicklesworthstone/beads_viewer/commit/b543d376)).
- Generated agent instructions now use `br update <id> --claim --json`,
  matching the README and assigning the current actor as work starts.
  Instruction version 6 makes existing version 5 blocks eligible for refresh
  through `--agents-add`; surrounding user instructions remain intact.
- Flow Matrix drilldowns now show the actual blocker and dependent for each
  relationship, exclude unrelated issues sharing a label, and deduplicate pairs
  spanning multiple labels. Enter inspects either endpoint without changing the
  active recipe or selected work; Escape returns to the relationship.
- Open relationships and endpoint details update after snapshots and file
  reloads, retain surviving selection by ID, and remove obsolete relationships.
  Unicode and long IDs fit narrow drilldown rows. The implementation and Linux
  terminal journey are tracked by `bv-apal.12`/`bv-apal.13`
  ([implementation and regression tests](https://github.com/Dicklesworthstone/beads_viewer/commit/b6e21d22f6098a78553aed2a365526bf98730fd6)).
- README now matches the recipe-picker key, cass health/count indicators and
  separate history modal, plan/history JSON fields and duration units, dependency
  direction, and binary versus source requirements. `BV_INSIGHTS_MAP_LIMIT`
  documentation now gives its existing default of 200; zero and invalid values
  use that default. A real CLI regression checks all five documented limit cases.
  These corrections are part of the still-open `bv-apal.3`/`bv-apal.4` workstream;
  they do not establish the remaining performance or native-platform claims.

### Windows installation

- Version-check failures now retain stdout and stderr, capped at 4,096
  characters per stream. The original ten-second execution deadline remains;
  pipe draining is bounded to one additional second, including when a child
  inherits the pipes. Truncated version output is rejected before installation
  (`bv-oonu.9`;
  [diagnostic repair](https://github.com/Dicklesworthstone/beads_viewer/commit/80450e345e6b2061fd1e17c6eee007bcb49d56c6)).
  Both README install commands now pin this reviewed script. Portable process
  regressions and native PowerShell 5.1 version/mismatch checks pass; the original
  native source first-start failure remains open.
- Suppress download progress locally inside `Install-FromRelease`, avoiding
  the redirected-download stalls observed with Windows PowerShell 5.1 without
  changing the caller's preference. The native harness now checks the existing
  `diagnostic_top_pick` and metadata-free claim refusal instead of an obsolete
  top-level ID ([`3ca2176f`](https://github.com/Dicklesworthstone/beads_viewer/commit/3ca2176f11cc6106be452815e03fc4164b581761)).
  This fixes installer behavior and its test; it does not change robot output.
- README's Windows commands initially pinned that installer revision
  ([`87756815`](https://github.com/Dicklesworthstone/beads_viewer/commit/87756815cb55e8450cc559a74b29677327f830b6)).
  The pinned source option uses a verified tagged checkout and vendored
  dependencies; the stale reference to its older `go install` path is corrected.
  The installer fix follows v0.24.1's immutable tag and is already usable with
  its published binaries.

### Verification and remaining limits

- With installer `3ca2176f`, the complete default native Windows suite
  passed against the public v0.24.0 and v0.24.1 archives: installation, readiness,
  update/no-update, and preservation of the installed executable and user PATH
  on failure. Readback covers 28 command logs, eight capability results, and
  five specific rejection cases; it does not count a transport timeout as a
  successful rejection.
- An initial native Windows source installation passed, but a later optional
  source run exceeded the unchanged 10-second first-start guard. Its retained
  executable succeeded on a second diagnostic invocation; the original failure
  remains unresolved. Native macOS amd64/arm64 and Linux arm64 execution,
  native Homebrew installation, and a supported Nix build remain unverified.
  The broader installation workstream
  [bv-oonu.10](https://github.com/Dicklesworthstone/beads_viewer/blob/7983ee3f9a4d5d2cf615dbb9a919256a3e74c2fc/.beads/issues.jsonl#L454)
  stays open. See the
  [retained release findings](https://github.com/Dicklesworthstone/beads_viewer/commit/7983ee3f9a4d5d2cf615dbb9a919256a3e74c2fc).

---

## [v0.24.1] -- 2026-09-08 (Release)

This patch removes avoidable hashing and cache-lock waiting from robot commands
while preserving their data-hash scope and computed analysis results.

### Fixed

- Optional analysis-cache publication no longer waits for another process's
  writer lock. A contended writer leaves the existing cache entry intact and
  returns the computed result; a later request can publish successfully
  ([`f719c41a`](https://github.com/Dicklesworthstone/beads_viewer/commit/f719c41a95d3565c736e4c20267d7568990b09ba)).
  Linux and native Windows regression tests exercise the real lock, preservation
  of the existing entry, and a successful later publication.

### Performance

- Robot commands reuse the hash computed while loading an unchanged single
  source, including historical snapshots, avoiding a second fingerprint pass.
  Workspace aggregates, tombstone-bearing sources, and `--repo` filtering still
  trigger recomputation. The envelope hash remains scoped after `--repo` and
  before `--label` or `--recipe`; 15 scenarios exercise both robot plan and
  triage ([`6c8a4474`](https://github.com/Dicklesworthstone/beads_viewer/commit/6c8a4474)).

### Distribution

- Published through DSR using locally packaged GoReleaser artifacts, without
  GitHub Actions or repository dispatch. Linux amd64/arm64, macOS amd64/arm64,
  and Windows amd64 archives identify the clean tagged revision
  [`3e4e61c9`](https://github.com/Dicklesworthstone/beads_viewer/commit/3e4e61c91a74dafe211d3f6a62f3c2919969657c),
  Go 1.25.5, and disabled CGO. The 14 assets include checksums, a
  [sealed gate receipt](https://github.com/Dicklesworthstone/beads_viewer/releases/download/v0.24.1/release-gate-receipt.json),
  and an SPDX SBOM for the Linux amd64 binary. No minisign signature was produced.
- [Homebrew](https://github.com/Dicklesworthstone/homebrew-tap/commit/cae0685b4c703d5e4ba22e7c093511ffdf72d9d6)
  and [Scoop](https://github.com/Dicklesworthstone/scoop-bucket/commit/4fddb86e07486cd1bf1d2ad9e76c7a120ac14779)
  were advanced from v0.22.0 to v0.24.1 using the verified archive hashes.
  Go module publication and the tagged Nix flake were checked against the same
  source revision. These publication checks do not establish native Homebrew
  installation or a supported Nix build.

### Verification

- All ten release-gate stages passed on the clean tagged commit; no gate stage
  was skipped. All 14 uploaded assets were downloaded and matched by size and
  SHA-256 before publication. Native Linux installation, readiness,
  update/no-update, and failed-install preservation checks passed. Windows
  installer results and remaining native-platform limits are recorded under
  Unreleased because the installer repair followed the tag.
- The separate pre-release performance campaign retained 288 UI records, 72 timed CLI
  records and 36 fixed-clock comparisons. Its original exact-output check
  failed because the baseline reports v0.23.0 and the candidate v0.24.0;
  readback of all 144 outputs found only those 72 version-field differences.
  This accounts for the failure without changing the original result or
  claiming the broader performance campaign complete. The latency workstream
  [bv-apal.1](https://github.com/Dicklesworthstone/beads_viewer/blob/7983ee3f9a4d5d2cf615dbb9a919256a3e74c2fc/.beads/issues.jsonl#L283)
  remains in progress; the distribution workstream
  [bv-l76l](https://github.com/Dicklesworthstone/beads_viewer/blob/7983ee3f9a4d5d2cf615dbb9a919256a3e74c2fc/.beads/issues.jsonl#L422)
  is complete. [Release verification details](docs/RELEASING.md#native-installation-and-package-stores)
  preserve the original failures and execution limits.

---

## [v0.24.0] -- 2026-09-07 (Release)

### Performance (latency campaign `bv-apal.1`)

- **Analysis:** canonical graph hashing streams through successors instead of boxing and sorting every edge, so allocations scale with nodes (`fbc41526`); `ComputeDataHash` / `ComputeIssueDiff` reuse one fingerprint writer per call, 1,289 -> 777 allocations per 256-issue aggregate (`c48bd53c`); the ready set is reused across parallel-gain candidates and marginal unlock IDs are selected without copying issues (`9a72543d`, `187f7525`); blocker IDs sort without reflection (`347134f1`); the regenerable analysis cache no longer forces durable flushes (`4b018e1b`); the drift `Calculator` gains `ReuseAnalyzer` to share precomputed readiness and topology across runs (`1713989c`); Phase 2 analysis is size-tiered with a deterministic betweenness approximation that reduces in sample order (`341a0005`).
- **TUI:** the visible critical chain is computed once, at snapshot construction, instead of on the event loop (`735f246a`, `30417526`); full list rows are initialised in place and incremental row copies are avoided (`934da756`, `e3dcc7ce`); owned readiness data is compacted (`84cf799b`); background Phase 2 preparation no longer mutates the active model (`1c5d55f9`); snapshot diffing and markdown element layout allocate less (`f2bad78d`).
- **Loader / search:** one default 10 MiB JSONL reader is retained between parses while caller-owned buffers keep their semantics (`7f708334`); streaming readers and concurrency pooling in `internal/datasource` and `pkg/loader` (`3b4df94d`); metrics vector-search caching layers (`19323918`).
- **Vendored renderers:** `strings.Builder` replaces quadratic concatenation in chroma `coalesce.go` and glamour `ansi/elements.go`, and reflow `padding.go` uses `runewidth.RuneWidth` (`5e16bff3`). These are hand patches under `vendor/`; a bare `go mod vendor` reverts them.

### Fixed

- Graph navigation and historical causality restored: pan, scroll and expansion follow bounded visible dependency paths with a deterministic highlighted chain; historical transition and dependency authority survive extraction and caching, observed waits carry explicit uncertainty, and causal history is bound to the selected revision and source path (`93b90959`).
- Decoder cache synchronised and pseudo-versions filtered (`40644bd9`); XFetch cache refresh keyed on the actual expiry (`8285b6f6`).
- SQLite export creates its schema atomically (`a4f8245b`).
- Robot parallel-gain output omits elapsed timing when the clock is pinned, keeping envelopes reproducible (`5814bed8`).
- Graph WASM build remaps compiler source paths (`8cd63299`); the frozen 1,000-issue benchmark input is tracked so a clean checkout can run the release gate (`09fed4e9`).

### Changed

- Robot registry outputs, `defer_until` flags and CLI fixtures harmonised (`54db481b`); the interactive HTML graph export embeds the robot envelope (`19323918`); readiness scopes modelled with projection and authority boundaries, richer triage recommendations, cycle detection and ETA prediction (`341a0005`); graph-analysis invariants, vector indexing and SQLite export schema validation hardened (`3db9dd04`); ingestion pipelines, `defer_until` parsing and workspace path resolution hardened (`3b4df94d`).
- Release engineering: goreleaser dist output isolated to `/tmp/bv-dist` with `CGO_ENABLED=0` and `GOWORK=off` (`a90029b8`, `0aca294f`); `install.sh` / `install.ps1` handle native packaging with checksum verification and isolated release verification; `scripts/release_gate.sh` writes logs and receipts outside the checkout; the `bv-graph-wasm` Rust toolchain is pinned; installer, gate, WASM and dashboard smoke tests live under `tests/scripts` (`0aca294f`); smoke and installer artifacts are retained as evidence (`8a6386e9`).
- Tests: end-to-end coverage for robot scoping, search relevance, recipe execution, export flows and board/swimlane interaction, plus benchmark workloads isolated from tree state and a frozen real correlation history (`087a847f`, `1a400830`, `257427df`, `f9d950a0`).

### Dependencies

- `golang.org/x/text` v0.38.0 -> v0.41.0 (fixes GO-2026-5970, reachable through `norm.Form.Properties`), `golang.org/x/image` v0.42.0 -> v0.45.0, `golang.org/x/net` -> v0.58.0; `vendor/` regenerated with the three hand-patched files above preserved (`1e8acace`, #200).

### Housekeeping

- Version metadata bumped to v0.24.0 (`flake.nix`, `pkg/version` fallback, README install examples, installer test defaults).

---

## [v0.23.0] -- 2026-09-04 (Release)

### Reality check 2026-09 (bridge plan `docs/planning/REALITY_CHECK_BRIDGE_PLAN_2026-09-01.md`)

- **Data sources:** discovery only reads issue-file names from the loader allowlist (no more `sync_base.jsonl` shadowing), probe warnings are buffered and only surface for the source actually used, and every robot payload names its `source_path` / `source_kind` plus `as_of` / `scope` in one shared envelope.
- **Robot registry:** five handlers that ignored `--label` / `--recipe` / `--repo` / `--as-of` now honour them; `--robot-file-hotspots` moved into the registry and roughly 1,400 lines of unreachable inline handler copies were deleted from `cmd/bv/main.go`, along with the never-imported `pkg/beadscli` package; `--robot-help` is generated from the registries.
- **Feedback loops:** `--feedback-*` weights change `--robot-triage` scoring (after three samples), and correlation confirm/reject changes `--robot-history`, the commit index, `--robot-explain-correlation`, and the History view.
- **Correlation:** explicit-ID and temporal strategies run alongside co-commit; the artifact cache is format-versioned; `--robot-orphans` reports the scanned window and beads-only commit count.
- **Sprints and alerts:** four-signal at-risk detection shared by the dashboard and `--robot-burndown` (`at_risk`), a scope-aware ideal line, `P` opens the dashboard; every declared alert type has an emitter (`velocity_drop`, `high_impact_unblock`, `abandoned_claim`, `potential_duplicate`) plus new `priority_mismatch` and `scope_creep`, each with a `suggested_action`, labels for `--alert-label`, a `proactive_max_issues` cap with `skipped_checks`, and every threshold documented from `.bv/drift.yaml`.
- **TUI:** attention view with cursor and drilldown, tutorial progress persisted, `Shift+Tab` / `n` `N` / `t` bindings, startup update check opt-out (`BV_NO_UPDATE_CHECK`).
- **Workspaces and recipes:** `.bv/workspace.yaml` is auto-discovered when no `.beads` is reachable; recipes load from `.beads/recipes/*.yaml` and `--recipe` accepts a file path.
- **Release gate:** `scripts/release_gate.sh` (gofmt, build+vet, `-race` unit and e2e, docs parity, action pins, vendor hashes, benchmark compare, robot smoke, and the gate's own script self-tests) with `scripts/check_action_pins.sh`, `scripts/robot_smoke.sh`, `scripts/verify_vendor.sh`, a vendored-asset `MANIFEST.json` and `docs/PROVENANCE.md`; `ci.yml` runs the gate; `scripts/verify_isomorphic.sh` builds the baseline in a detached worktree instead of stashing the caller's tree.
- **Release archives (#195):** `.goreleaser.yaml` now names archives `bv_<version>_<os>_<arch>.<ext>`; `bv --update` prefers the versioned name and still accepts the unversioned form older releases used; `install.sh` selects by platform so it handles both; README's direct-download section points at the release page and `checksums.txt` instead of moving `latest` links.
- **Dashboard CSP (#197 residue):** the exported dashboard's `script-src` no longer allows `'unsafe-inline'`: the four inline bootstrap scripts moved into `head_init.js` and the top of `viewer.js`, `'wasm-unsafe-eval'` is declared for sql.js and the graph WASM, and `bv --preview-pages` serves its live-reload script as `/__preview__/livereload.js` instead of injecting an inline block. `'unsafe-eval'` remains because the vendored Alpine build evaluates `x-*` expressions with `Function()`; switching to Alpine's CSP build is the remaining step. Guards: `TestEmbeddedIndex_CSPHasNoInlineScripts` (also checks every referenced asset is embedded) and the e2e export check. Verified in a headless Chromium with `scripts/dashboard_browser_smoke.sh`: no refusals, database, WASM graph engine, charts, and triage all boot, and a planted inline script is blocked while the app still runs.
- **Hardening sweep, `pkg/analysis` (from `wip/fresh-eyes-20260826`):** 37 files landed after a per-file rebase behind the gate: exact issue-ID matching in dependency suggestions (`bv-42` no longer matches inside `bv-420`), shell-quoted bead IDs in suggested `br` commands, cycle detection that reports truncation instead of silently capping, readiness-after-completions helpers shared by plan and priority, config caps normalised to defaults, and the cache refusing to serve incomplete Phase 2 results. Two tests on that branch were broken on the branch itself (a `DeferUntil` pointer aliased into the expected value; a cache-version literal not bumped) and are fixed here; the branch's asynchronous cache publish raced a synchronous second `Analyze`, which now stores before returning. The remaining packages of the branch are triaged in tracker item H4.
- **Benchmark gate (stage 8):** `scripts/benchmark.sh` now runs ten tracked benchmarks against the frozen `tests/testdata/benchmark/medium.jsonl` (never the live tracker), writes `benchmarks/baseline.txt` with a provenance header (date, Go, CPU, OS, commit, dataset hash), and compares the best observed `ns/op` per benchmark with a built-in comparator (benchstat optional); `tests/scripts/benchmark_compare_test.sh` proves it turns red on a doubled median and a missing benchmark. `compare` judges HEAD against a fresh run of the baseline commit built in a detached worktree minutes earlier on the same machine, so host drift on a shared VM no longer reads as a regression; the stored baseline is the fallback.
- **Key registry decision (tracker item B9):** the TUI `KeyRegistry` is the help index only; its never-called dispatch surface (`Dispatch`, `RegisterView`, `Handler`, `BindingsCount`, `Clear`) is gone. Keys that worked but were undocumented (`E`, `f`, `!`, `w`, `s`, `S` in the list; `H`, `L`, `s` on the board; `E` in the tree) are now in `GetKeyBindingDocs`, the sidebar, and the README, with tests driving each through `Update`.
- **Windows installer (#197 finding 3):** `install.ps1` now downloads the release zip and `checksums.txt`, verifies SHA-256 with `Get-FileHash`, and refuses a missing or mismatching checksum before anything reaches the install directory; Go is no longer required (`-FromSource` keeps a build pinned to the resolved tag). `tests/scripts/install_ps1_test.sh` runs it under pwsh against a local fake release: verified install, tampered checksum refused, missing checksums refused, `-Version` pin. README pins the piped form to the reviewed commit.
- **Hardening sweep, `pkg/loader` and `pkg/workspace` (from `wip/fresh-eyes-20260826`, pass 3):** `.beads/redirect` following exposed as `ResolveBeadsDir`/`ResolveBeadsDirWithTrace`, the issues file opened only after a same-file check, `bd export` refreshes run with an absolute `BEADS_DIR` and without an ambient `BEADS_DB`, and the workspace aggregate loader reports dropped records per repository, routes parse warnings safely in robot mode, and rejects cross-repository ID collisions; over-limit lines are counted before their warning fires so handlers see consistent stats.
- **Hardening sweep, `pkg/search` (from `wip/fresh-eyes-20260826`, pass 4):** a stored vector index whose dimension does not match the embedder is backed up and rebuilt instead of being served as a hit; `NewHybridScorerAt` pins the recency clock; normalizer and query-adjustment fixes land with their tests. Main's stricter vector-index validation is kept. The branch's `internal/datasource` slice is retired: the allowlist and silent-probing design already on main replaced it.
- **Graph WASM rebuild (#197 finding 8):** `scripts/build_graph_wasm.sh` pins the rebuild without `wasm-pack` (cargo for `wasm32-unknown-unknown`, a `wasm-bindgen` CLI that must match the crate version in `Cargo.lock`, `wasm-opt -Os`) and prints built and vendored hashes with tool versions; `docs/PROVENANCE.md` records that the comparison is still owed and why.
- **Agent blurb v5:** the ready-made AGENTS.md block now says that `--graph-format=dot|mermaid` returns the diagram text in the `graph` field of the JSON envelope. The version marker moved from v4 to v5 so `bv --agents-update` refreshes installed blocks (`--agents-add` compares versions, not content); this repository's AGENTS.md and the README copy were regenerated with the tool.
- **Decisions recorded:** no path-matching correlation strategy (README diagram and prose agree); downgrade priority recommendations are not alerts; `cycle_introduced` is documented as `new_cycle`.
- **Environment registry (`internal/env`):** Centralizes all 41 `BV_*` and `BEADS_*` environment variables in a single package with typed accessors (`BV_NO_COLOR`, `BV_TEST_MODE`, `BV_LOG_FORMAT`, `BV_SEARCH_MODE`, etc.) and an AST-walking vet test guaranteeing zero raw `os.Getenv` / `os.LookupEnv` calls in production code.
- **Documentation generator (`internal/docgen`):** Emits living reference documentation (`docs/generated/{flags,env,alerts,recipes,presets,keys,sort_modes}.md` and `constants.json`) and synchronizes tables into `README.md` via `go generate` / `bv --generate-docs`.
- **Milestone completion:** All 615 tracking beads and epics closed (100% completion across graph analysis, drift detection, TUI, search, correlation, and the 10-stage release gate).
- **Tracker recovery (2026-09-02):** `.beads/beads.db` was at schema 0 and rejected by br 0.5.7 (`SCHEMA_MISMATCH expected 17, found 0`); the JSONL was harmonized (empty-string fields dropped, dependency `metadata` / `thread_id` added), a fresh DB was rebuilt from it and promoted, and the old DB was renamed aside (`beads.db.bad_20260902T030027Z`) rather than deleted. With the maintainer's written approval later that day the renamed DB/WAL/SHM and the two rebuild `*.fsqlite-migration-state` markers were removed; the `recovery_20260902T023914Z/` snapshot (git-ignored) is the one leftover, kept for a recursive removal from the maintainer's own shell.

### Fixed

- SQLite-backed reloads (Ctrl-R / F5 and file-watch refreshes) failed on Windows with
  `cannot connect to database: SQL logic error: invalid uri authority: E:%5C...`. The read-only
  DSN was built with `net/url`, which turns a drive-letter path (or any relative path) into
  `file://E:%5C...`, putting the first path segment in the URI authority slot. The DSN path is
  now absolute and slash-normalized (`file:///E:/...`) on every platform (#198).

---

## [v0.22.0] -- 2026-08-25 (Release)

This release finishes the responsive-snapshot workstream: Bubble Tea now keeps the large UI model
behind a pointer, snapshot installation reuses model-owned buffers, and small content-only changes
rebuild only the affected list items. The fast path is guarded by deterministic fingerprints and
falls back to a full rebuild whenever graph topology, recipe membership, sort order, or more than
20% of issues changes.

### Delivered capability: Faster UI Updates

- **Stop copying the entire model on every message.** The TUI model and its hot navigation helpers
  now use pointer receivers, eliminating the roughly 198 KB interface-boxing copy that previously
  accompanied each `Update`. On the 1,000-issue snapshot-swap benchmark, the measured handler moved
  from **105-225 us** before this work to **4.076-4.284 us**, a **24.5x-55.2x latency reduction**;
  bytes per operation fell by about **99.8%**. See
  [`96029793`](https://github.com/Dicklesworthstone/beads_viewer/commit/96029793) and
  [`1a90b016`](https://github.com/Dicklesworthstone/beads_viewer/commit/1a90b016).
- **Measure interactive latency against the 50 ms target.** Five update-only keypress runs measured
  p99 at **148-160 us**. Three isolated update-plus-render runs measured p99 at
  **33.05-35.54 ms**, below the 50 ms interaction target. Isolated GC validation measured maximum
  pauses of **0.879-1.374 ms**. The benchmarks live with the code in
  [`5aac8532`](https://github.com/Dicklesworthstone/beads_viewer/commit/5aac8532) and the broader
  regression coverage in [`d5a1be08`](https://github.com/Dicklesworthstone/beads_viewer/commit/d5a1be08).
- **Precompute immutable view inputs off the UI loop.** Snapshots now carry list-model items,
  semantic-search documents, alert summaries, graph data, and stable ID/order indexes so delivery
  does not reconstruct these structures during rendering. See
  [`b24297fc`](https://github.com/Dicklesworthstone/beads_viewer/commit/b24297fc).

### Delivered capability: Correct Incremental List Rebuilds

- **Detect changes deterministically.** Issue fingerprints distinguish nil from present zero-value
  fields, ignore nil dependency entries, canonically order tied comments, and classify simultaneous
  content and dependency changes exactly once. See
  [`16ed4342`](https://github.com/Dicklesworthstone/beads_viewer/commit/16ed4342).
- **Reuse unchanged work only when it is safe.** A change at or below the 20% threshold uses the
  incremental list path only when recipe identity, membership, order, and dependency topology are
  unchanged. Additions, removals, dependency edits, recipe changes, reordered results, and larger
  diffs automatically take the full path. Incremental and full results are compared directly in
  tests, including recipe and topology fallbacks.
- **Measured result:** on an AMD EPYC-Milan worker, five paired 1,000-item runs reduced one-change
  list construction from **374.9-412.4 us** to **189.1-212.6 us** (**1.76x-2.18x faster**).
  Allocations fell from **1,001 to 2 per operation** (**99.8% fewer**). The remaining approximately
  516 KB/op is the immutable output slice itself and is not claimed as eliminated.

### Reliability, Integration, and Operator Improvements

- Make background-worker cancellation and recovery ownership thread-safe, with lifecycle and idle-GC
  coverage in [`2a2ec14e`](https://github.com/Dicklesworthstone/beads_viewer/commit/2a2ec14e) and
  [`3e6473bb`](https://github.com/Dicklesworthstone/beads_viewer/commit/3e6473bb).
- Copy interactive graph node descriptions without mutating Beads, including clipboard fallbacks
  for offline dashboards ([`f2e6c9da`](https://github.com/Dicklesworthstone/beads_viewer/commit/f2e6c9da)).
- Generate tracker-neutral v4 agent guidance with current `bd` and `br` command families, backed by
  integration coverage ([`b9ae1472`](https://github.com/Dicklesworthstone/beads_viewer/commit/b9ae1472)).
- Keep fallback and Nix version sources aligned through a release invariant test
  ([`70adf7f8`](https://github.com/Dicklesworthstone/beads_viewer/commit/70adf7f8)).

### Verification Boundary

- Passed `go build ./...`, `go vet ./...`, the complete analysis package, focused incremental race
  tests (three repetitions), and all non-environment-sensitive packages through RCH.
- The RCH environment runs as root, rewrites the working directory, and lacks usable VCS metadata;
  seven permission/cwd/timing tests were therefore excluded from the aggregate remote run after
  their failure modes were reproduced and classified. The E2E package passed separately with
  `GOFLAGS=-buildvcs=false` propagated into its nested build.

### Added

- **Copy graph node descriptions without mutating Beads.** The exported interactive graph's
  right-click menu can now copy either a node ID or its raw description. Both actions share a
  clipboard fallback for local/offline dashboards and report empty descriptions or copy failures
  instead of silently doing nothing.
- **Generate correct agent guidance for both Beads trackers.** `bv --agents-add` now installs a
  tracker-neutral v4 blurb with separate, current `bd` and `br` command families, rather than
  telling Go Beads workspaces to mutate their tracker with `br`.

---

## [v0.21.2] -- 2026-08-24 (Release)

Published release: [GitHub Release v0.21.2](https://github.com/Dicklesworthstone/beads_viewer/releases/tag/v0.21.2).
This release publishes the profile-driven work staged under the tag-only `v0.21.1`, plus the
final Nix packaging correction. The campaign completed all 50 requested iterations, but credits
only improvements that survived command-level measurement, output-equivalence checks, focused
causal tests, and the full Go verification suite.

### Delivered capability: Faster Cold Robot Triage

- **Profile the real bottleneck first.** On the pinned 540-issue / 19-open Git fixture, history
  correlation accounted for 62.26% of command CPU and snapshot extraction for 58.49%. Within that
  path, profiles attributed roughly 100 ms to large allocations, 70 ms to clearing memory, and
  70 ms to background garbage collection. This ruled out speculative graph and JSON tuning as the
  first lever.
- **Recycle a blob only after its last reader is gone.** Snapshot record sets contain slices that
  point directly into their Git blob buffer, so reusing a live buffer would silently corrupt
  history. The extractor already knew each blob's last use. Commit
  [`22305d12`](https://github.com/Dicklesworthstone/beads_viewer/commit/22305d1208d2d17671f34beb480b68489fcb4a1c)
  made that lifetime explicit: evict the record set first, then place its backing buffer in a
  one-slot, largest-capacity spare owned by the streaming `git cat-file --batch` reader. The next
  blob re-slices that storage when it fits instead of allocating and zeroing another large byte
  array. Only one spare is retained, so reuse stays bounded rather than becoming a memory cache.
- **Preserve the algorithm, remove allocation churn.** Git object order, the one-response-at-a-time
  protocol, line identity, event ordering, and the existing two-to-three-snapshot live window from
  [#182](https://github.com/Dicklesworthstone/beads_viewer/issues/182) did not change. Four-snapshot
  lifetime tests prove that two live blobs never alias and that only an
  explicitly recycled buffer is reused. A real-history differential reproduced all 1,776 legacy
  events, and 20 independently normalized robot outputs were identical at SHA-256
  `5992ff99901b1c5abf8ccf3b1a9e3d2490a6f0eda1742cad938e7b3ff9809918`.
- **Measured result:** ten independent low-load, interleaved cold-cache pairs reduced mean user CPU
  from **0.647 s to 0.573 s (11.44%)**, with 10/10 wins and exact sign `p=0.00098`. Five traced
  pairs reduced mean GC cycles from **25.8 to 13.0 (49.61%)**. Wall time improved 2.26% but missed
  significance (`p=0.0547`), while peak RSS increased 0.177%; therefore this release claims lower
  CPU and GC work, **not** lower wall latency or memory usage.

### Delivered capability: Reused Graph Analysis

- **What-if batches:** [`4b685960`](https://github.com/Dicklesworthstone/beads_viewer/commit/4b685960)
  added a stats-consuming path so `--robot-insights` can pass the completed `GraphStats` it already
  owns. Previously a planted 540-issue batch performed 540 redundant analysis-cache decodes through
  `TopWhatIfDeltas -> computeWhatIfDelta -> Analyze`. The focused same-worker benchmark moved from
  **4.4108 s / 1.648 GB / 8,530,586 allocations** to **3.203–16.564 ms / 1.444–4.931 MB /
  8,504–26,341 allocations**. This is a scoped batch benchmark, not a whole-command latency claim.
- **Cycle-break insights:** [`5b73a6b6`](https://github.com/Dicklesworthstone/beads_viewer/commit/5b73a6b6)
  routes the handler's completed statistics into advanced-insight generation instead of launching
  another analysis merely to recover the same cycle list. Sentinel-cycle tests prove the supplied
  statistics control the result, while nil callers retain the ordinary analyze-on-demand fallback.
- **Direct dependency decoding:** [`a83bf01c`](https://github.com/Dicklesworthstone/beads_viewer/commit/a83bf01c)
  reduced a direct-loader benchmark by 13.00% and allocations by 33.63% while replaying malformed
  and invalid-UTF-8 inputs through the standard library for exact behavior. It did not improve the
  dominant cold-correlation command path, so it is not included in the 11.44% release claim.

### Closed workstreams: Measurement and Negative Evidence

- Fixed registry-backed CPU-profile shutdown in
  [`854a8070`](https://github.com/Dicklesworthstone/beads_viewer/commit/854a8070) and
  [`0a0838ec`](https://github.com/Dicklesworthstone/beads_viewer/commit/0a0838ec), ensuring profiling
  completes before robot dispatch exits instead of leaving zero-byte or truncated profiles.
- Ran 50 bounded optimization passes. PGO, `GOAMD64=v3`, fixed GC pacing, smaller transport
  buffers, direct event fusion, prefetch windows, alternate record tables, and other promising
  candidates were rejected when end-to-end confidence intervals crossed zero, system CPU or tails
  regressed, memory worsened, or the active profile placed too little cost in the proposed seam.
  These results and retry conditions remain in the pinned
  [hotspot table](https://github.com/Dicklesworthstone/beads_viewer/blob/v0.21.2/tests/artifacts/perf/HOTSPOT_TABLE.md)
  and [negative-evidence ledger](https://github.com/Dicklesworthstone/beads_viewer/blob/v0.21.2/tests/artifacts/perf/HYPOTHESIS_LEDGER.md).
- Retained snapshot frontier/allocation refinements have differential coverage, but no additional
  release-wide percentage is assigned to them. The only accepted cold-triage result from this
  campaign is buffer reuse's 11.44% user-CPU and 49.61% GC-cycle reduction.

### Representative commits

- [`22305d12`](https://github.com/Dicklesworthstone/beads_viewer/commit/22305d1208d2d17671f34beb480b68489fcb4a1c)
  — recycle evicted Git blob buffers on the measured cold-correlation path.
- [`4b685960`](https://github.com/Dicklesworthstone/beads_viewer/commit/4b685960) — consume
  completed graph statistics across what-if batches.
- [`5b73a6b6`](https://github.com/Dicklesworthstone/beads_viewer/commit/5b73a6b6) — reuse
  completed cycle data in advanced insights.
- [`854a8070`](https://github.com/Dicklesworthstone/beads_viewer/commit/854a8070) and
  [`0a0838ec`](https://github.com/Dicklesworthstone/beads_viewer/commit/0a0838ec) — make robot
  CPU profiles complete and trustworthy.

### Fixed and Packaged

- Document the explicit Nix unfree-package opt-in required by the project's OpenAI/Anthropic
  license rider, keeping the published flake instructions consistent with its corrected nonfree
  metadata.
- Publish five platform archives with individual SHA-256 sidecars, aggregate checksums, an SPDX
  SBOM, and the DSR build manifest. Publicly downloaded macOS and Windows binaries reported
  `bv v0.21.2`; the Go module proxy resolved `v0.21.2` to the tagged source commit.

---

## [v0.21.1] -- 2026-08-24 (Tag only)

Staging tag only; no GitHub Release or binary assets were published for `v0.21.1`. Its performance,
profiling, differential-test, and license-metadata changes were published immediately afterward as
the `v0.21.2` release and are documented above. The version bump was necessary because the
`v0.21.1` tag was already immutable when the final Nix usage correction landed.

---

## [v0.21.0] -- 2026-08-23 (Release)

### Changed — **BREAKING (robot JSON semantics)**

- **Strict count semantics in triage output (#165).** `quick_ref.open_count` /
  `project_health.counts.open` now count ONLY issues whose status is exactly `open` (previously:
  every non-closed issue, i.e. `open`+`in_progress`+`blocked`+`deferred`), and
  `quick_ref.blocked_count` / `counts.blocked` now count ONLY issues whose status is exactly
  `blocked` (previously: every non-closed, non-actionable issue). Both now always equal the
  corresponding `counts.by_status` entries. The legacy aggregates are preserved under
  semantically accurate names: `not_closed_count` / `counts.not_closed` (old `open_count`) and
  `not_actionable_count` / `counts.dependency_blocked` (old `blocked_count`), with the partition
  invariant `not_closed == actionable + not_actionable`. Consumers that relied on
  `counts.open` meaning "non-closed" must switch to `not_closed`; consumers that relied on
  `counts.blocked` meaning "dependency-blocked" must switch to `dependency_blocked` /
  `not_actionable_count`. This also aligns the triage counts with the bundled viewer's strict
  status tiles.

### Changed

- **Better `.gitignore` handling (#179, revisiting #34/#151).** `bv` no longer unconditionally
  appends `.bv/` to the repo's committed `.gitignore`. It now prefers **`.git/info/exclude`**
  (no repo litter, invisible to collaborators, shared across linked worktrees — worktree
  `.git` pointer files and their `commondir` indirection are resolved), skips writing entirely
  when the project is not a git repository or when `.bv` is already covered by the repo
  `.gitignore`, `.git/info/exclude`, or the user's global gitignore (`core.excludesFile` from
  the global git config, or the `$XDG_CONFIG_HOME/git/ignore` default). A new
  `BV_NO_GITIGNORE` environment variable (any non-empty value) disables all ignore-file
  management. Everything remains pure file I/O — no `git` subprocess, no git-binary
  dependency — and `bv` still never deletes or rewrites existing ignore entries; appending to
  `.gitignore` survives only as a last-resort fallback when `.git` exists but the exclude file
  is unusable.

### Added

- **Reliable light/dark theme selection (bv-128, idea from PR #178).** New `--theme` flag
  (`light` | `dark` | `auto`) plus a top-level `theme:` key in `~/.config/bv/config.yaml`,
  resolved once at startup with the precedence `--theme` → `BV_THEME` → config → auto-detect.
  The resolved preference is now applied to the **global** lipgloss renderer
  (`lipgloss.SetHasDarkBackground`), fixing the pre-existing `BV_THEME` override, which only
  touched per-model renderers while the bulk of the UI (package-global styles, badges, glamour
  markdown) kept auto-detecting — and auto-detection falls back to *dark* whenever the terminal
  doesn't answer the background query (common over SSH and in `tmux`/`screen`), leaving light
  terminals with near-white, unreadable text and no working escape hatch. Invalid `--theme`
  values warn on stderr and resolve to auto-detect.

- **Bounded robot liveness for the triage history prologue (#166).** The git-history correlation
  step of `--robot-triage` / `--robot-next` now runs under a hard budget (default 10 s),
  overridable via `--robot-history-timeout-ms` or `BV_ROBOT_HISTORY_TIMEOUT_MS` (`0` =
  unbounded). On timeout the in-flight git subprocess is killed (the correlation package now
  threads a `context.Context` into every `git` invocation via `exec.CommandContext`) and triage
  proceeds without history. The outcome is surfaced as `meta.history_status`
  (`ok` | `error` | `timeout`; omitted when history generation was not attempted).

---

## [v0.17.0] -- 2026-06-08 (Release)

Performance release: a profile-driven overhaul of the agent-facing robot path makes repeat
`--robot-*` calls roughly **25× faster** (warm triage ~2.3 s → ~0.09 s) and cuts git
subprocesses from ~340 to 3 — all while keeping output byte-identical (verified by golden and
differential tests). Also bundles the correctness fixes and a fresh-eyes bug-review pass found
during the optimization work, plus a routine dependency refresh.

### Added

- **TUI:** left-click now focuses a panel and selects the row under the cursor, with precise
  geometry inversion for split and single-column list views (drags and out-of-range clicks are
  ignored) (bv-162).

### Performance — Robot Path (`--robot-triage` / `--robot-next` / `--robot-plan` / `--robot-insights`)

- **Correlation (the dominant former hotspot):** replaced ~2 `git show` per commit with 2 batched
  `git log` calls; extract bead lifecycle via deduped `--raw` blob snapshots instead of
  `git log -p`; added a persistent correlation result cache keyed on HEAD + beads-hash + opts so
  repeat calls skip git extraction entirely. Cold-path: split the cache so working-tree bead edits
  no longer bust the HEAD-only extraction, and added content-addressed per-commit **event** and
  **co-commit** caches keyed by immutable commit SHA, so advancing HEAD only processes the new
  commits (#160, #161).
- **Analysis disk cache:** no longer rewrites the whole cache file on a read-hit; switched to
  goccy/go-json streaming codec; adopted a columnar struct-of-arrays on-disk shape (v2, ~44 %
  smaller).
- **Loader / datasource:** parse `issues.jsonl` once on the robot path (fused load + validation
  via a typed probe), memoize the data hash per invocation, and added a size-gated
  (≥ 4 MiB) parallel JSONL parse for large stores.

### Fixed

- **triage:** exclude unblocked parent-child rollup edges from `blocked_by` (#158).
- **watch:** coalesce `--watch-export` with adaptive backoff and skip exports via the canonical
  content + dependency hash (#159).
- **Fresh-eyes review (output-preserving):** restored commit `BeadID`s dropped from the HEAD
  artifact cache; rejected a fresher empty/non-issue JSONL from shadowing the real `issues.jsonl`;
  fixed parallel-parser `ParseStats` merge and an off-by-one max-capacity line boundary; stopped a
  transient git failure from poisoning the co-commit cache; fixed a possible `readBlobs` deadlock
  on a `cat-file` parse error; fixed a negative-index panic and a per-commit cache self-wipe.

### Dependencies

- Updated 7 direct dependencies (`git.sr.ht/~sbinet/gg`, `mattn/go-runewidth`,
  `golang.org/x/{image,sync,sys,term}`, `modernc.org/sqlite`) and re-vendored canonically. See
  `UPGRADE_LOG.md`.

---

## [v0.16.2] -- 2026-05-16 (Release)

Patch release focused on updater correctness, release artifact reliability, and hardening fixes found during fresh-eyes review passes.

### Updater & Versioning
- Ignore update notices whose release tag is equal to or older than the running version, including tags with stray whitespace.
- Clear stale in-session update banners when a later update check resolves to the current version.
- Label the footer badge as `Update vX.Y.Z` so it is not confused with the running `bv --version` value.
- Avoid redundant update checks after a recent successful check.
- Accept stable release archive names in the updater.

### Build & Release
- Align GoReleaser archive names with README `latest/download` aliases, publish Windows as a zip archive, and update the GoReleaser config to v2 syntax.
- Keep direct download aliases reproducible and version-aliased.
- Keep GoReleaser snapshot builds from double-prefixing versions as `vvX.Y.Z-next`.

### Tests
- Harden background worker tests by waiting on worker state instead of fixed sleeps.

### Robustness
- Preserve completed history searches and coalesce queued background refreshes in the TUI.
- Resolve historical `--as-of` dates from commit history and filter stale data sources by true newest time.
- Harden correlation batch-stat locking, git stream progress callbacks, EOF handling, temporal author filters, and tombstone lifecycle classification.
- Safely pair agent blurb removal markers.
- Recover stale unreadable instance locks.

### Search, Hooks, Analysis & Export
- Score all bead statuses in hybrid search mode.
- Reject malformed hook timeout values.
- Normalize loaded feedback data for analysis.
- Escape interactive graph HTML, validate Cloudflare project names, keep Cloudflare suggestions nonempty, and fail stale or zero-issue deployment verification.
- Avoid shell browser launchers on Windows and strengthen GitHub deployment helper behavior before force-with-lease pushes.

---

## [v0.16.1] -- 2026-05-14 (Release)

Patch release focused on dependency freshness, vendored reproducibility, and release metadata cleanup.

### Dependencies
- Update Go module and vendored dependencies, including `modernc.org/sqlite` 1.50.1, `fsnotify` 1.10.1, `pgregory.net/rapid` 1.3.0, `golang.org/x/*` packages, `goldmark` 1.8.2, `chroma` 2.24.1, and terminal-width/runtime helpers.
- Verify the local `/dp/toon-go` dependency is already at the latest local commit used by `go.mod`.
- Update Rust/WASM lockfiles and move `bv-graph-wasm` to `getrandom` 0.4 with the `wasm_js` feature.

### Build & Release
- Refresh fallback, Nix, README latest-download aliases, and changelog release metadata for `v0.16.1`.
- Restrict ACFS notification workflow triggers to `main`.
- Keep transient `.beads/.write.lock` files ignored and out of release commits.

---

## [v0.16.0] -- 2026-04-24 (Release)

Release focused on robot registry hardening, scoped graph/search workflows, static export improvements, and broad robustness fixes.

### Features
- Phase-three robot registry with immutable snapshots and cache hardening.
- `--robot-triage` scoping via `--graph-root` subgraphs.
- Hybrid graph-aware ranking for static export search.
- Heatmap controls, dynamic force layout, improved graph navigation, and mobile help.
- JSONL reader and `IssueReader` interface for more flexible data loading.
- Smart terminal editor dispatch via `O` key for opening beads in `$EDITOR` ([550f3bd](https://github.com/Dicklesworthstone/beads_viewer/commit/550f3bd))

### Robustness
- Suppress spurious robot-mode success banners that polluted JSON consumers.
- Harden metrics cache singleflight behavior, worker snapshot publication, and concurrent status reads.
- Guard `truncate()` against negative/small max values and nil process handles ([816f9c3](https://github.com/Dicklesworthstone/beads_viewer/commit/816f9c3))
- Guard against negative `strings.Repeat` and normalize whitespace status ([a0a35ee](https://github.com/Dicklesworthstone/beads_viewer/commit/a0a35ee))
- Preserve issue deep-links during cold load filter sync ([81a1983](https://github.com/Dicklesworthstone/beads_viewer/commit/81a1983))

### Export & Graph
- Include downstream dependents in root-focused graph BFS.
- Pin graph node side panels reliably on click and add explicit open/close controls.
- Preserve explicit pages source files and safely confine preview file serving.
- Keep preview paths and status validation safe.

### Robot Mode
- Add agent capability manifest and executable/canonical command forms.
- Align robot schema/envelope contracts across search, history, alerts, label, graph, burndown, forecast, diff, and recipe outputs.
- Respect claimability in triage top picks and publish safer command examples.

### Data Source & Loader
- Load minimal SQLite schemas, honor explicit beads database files, and safely escape SQLite DSN paths.
- Accept legacy dependency field names and UUIDv7 comment IDs.
- Recognize SQLite database path extensions and handle canonical beads history paths.

### Correlation & Search
- Preserve explicit history paths in caches and aggregate directory file references.
- Stop streaming git output after parse errors.
- Harden hybrid weights, short-query boosts, and vector index access.

### UI & Workflow
- YAML frontmatter: single-pass unescape, escape all fields, fix body whitespace and labels handling ([7a481b0](https://github.com/Dicklesworthstone/beads_viewer/commit/7a481b0), [90aa46e](https://github.com/Dicklesworthstone/beads_viewer/commit/90aa46e), [c0f670b](https://github.com/Dicklesworthstone/beads_viewer/commit/c0f670b))

---

## [v0.15.2] -- 2026-03-09 (Release)

Patch release fixing Cloudflare Pages deployment on headless servers.

### Deployment Fixes
- Check all wrangler config paths and handle refresh tokens ([cf001ba](https://github.com/Dicklesworthstone/beads_viewer/commit/cf001ba))

---

## [v0.15.1] -- 2026-03-09 (Release)

Patch release for a wrangler auth hang discovered immediately after v0.15.0.

### Deployment Fixes
- Fix wrangler auth check hanging on headless servers ([4cc8635](https://github.com/Dicklesworthstone/beads_viewer/commit/4cc8635))

---

## [v0.15.0] -- 2026-03-08 (Release)

Major release focused on `br`/`beads-rs` compatibility, expanded status types, security hardening, and POSIX-compliant CLI flags.

### Compatibility & Data Source
- Read labels from separate `labels` table for `br`/`beads-rs` SQLite compatibility ([19437c4](https://github.com/Dicklesworthstone/beads_viewer/commit/19437c4))
- Add `--db` flag and `BEADS_DB` env var for configuring database path (#125) ([b56ddae](https://github.com/Dicklesworthstone/beads_viewer/commit/b56ddae))
- Migrate from Go `flag` to `pflag` for POSIX double-dash options ([064b3d0](https://github.com/Dicklesworthstone/beads_viewer/commit/064b3d0))
- Complete `bd`-to-`br` command migration across all source and tests ([f9ba482](https://github.com/Dicklesworthstone/beads_viewer/commit/f9ba482), [6bce598](https://github.com/Dicklesworthstone/beads_viewer/commit/6bce598))

### Status & Display
- Add color mappings for deferred, draft, pinned, hooked, review, and tombstone statuses ([42d69f7](https://github.com/Dicklesworthstone/beads_viewer/commit/42d69f7), [ce542b3](https://github.com/Dicklesworthstone/beads_viewer/commit/ce542b3))
- Improve footer text contrast across terminal themes (#128) ([271cb10](https://github.com/Dicklesworthstone/beads_viewer/commit/271cb10))
- Color-profile-aware styling for Solarized and 16-color terminals ([cbbcb1f](https://github.com/Dicklesworthstone/beads_viewer/commit/cbbcb1f))
- Use terminal default background to prevent ANSI color mismap (#101) ([2599cce](https://github.com/Dicklesworthstone/beads_viewer/commit/2599cce))

### Security
- Scope GitHub token to `github.com` domains to prevent credential leaking on redirects ([ccd23d0](https://github.com/Dicklesworthstone/beads_viewer/commit/ccd23d0))
- Trim whitespace from GitHub token env vars to prevent 401 errors ([a148823](https://github.com/Dicklesworthstone/beads_viewer/commit/a148823))
- Add `GITHUB_TOKEN` support for self-update (#116, #117) ([2ff6cab](https://github.com/Dicklesworthstone/beads_viewer/commit/2ff6cab))

### Board View
- Correct column width calculation to prevent line rendering glitch (#114) ([08eb523](https://github.com/Dicklesworthstone/beads_viewer/commit/08eb523))
- Allow board columns to shrink below 12 chars on very narrow terminals ([e50be8a](https://github.com/Dicklesworthstone/beads_viewer/commit/e50be8a))
- Correct detail panel box drawing ([2ff6cab](https://github.com/Dicklesworthstone/beads_viewer/commit/2ff6cab))

### Robot Mode & Agent Support
- Add `--agents-*` CLI flags for AGENTS.md blurb management ([8e9c656](https://github.com/Dicklesworthstone/beads_viewer/commit/8e9c656))
- Normalize robot output envelope across all commands ([23172a1](https://github.com/Dicklesworthstone/beads_viewer/commit/23172a1))
- Apply recipe filtering before robot modes ([dc6bfab](https://github.com/Dicklesworthstone/beads_viewer/commit/dc6bfab))
- Upgrade agent blurb to v2 ([ce542b3](https://github.com/Dicklesworthstone/beads_viewer/commit/ce542b3))

### Version Detection
- Multi-source version detection with graceful fallback; filter pseudo-versions and dirty builds ([ede65f2](https://github.com/Dicklesworthstone/beads_viewer/commit/ede65f2), [1bb3c27](https://github.com/Dicklesworthstone/beads_viewer/commit/1bb3c27))
- Validate ldflags injection to prevent empty version output (#126) ([087af33](https://github.com/Dicklesworthstone/beads_viewer/commit/087af33))

### Triage & Analysis
- Transitive parent-blocked check in `GetActionableIssues` ([b14e9c4](https://github.com/Dicklesworthstone/beads_viewer/commit/b14e9c4))
- Invalidate robot triage disk cache when `.beads/` directory changes (#127) ([9464db4](https://github.com/Dicklesworthstone/beads_viewer/commit/9464db4))
- Deep mtime scan via `WalkDir` for cache invalidation ([d1e8233](https://github.com/Dicklesworthstone/beads_viewer/commit/d1e8233))

### Deployment
- Add GitHub Pages and Cloudflare deployment support for static export ([e60384b](https://github.com/Dicklesworthstone/beads_viewer/commit/e60384b))
- Auto release notes CI workflow (#99) ([2599cce](https://github.com/Dicklesworthstone/beads_viewer/commit/2599cce))

### License
- Update license to MIT with OpenAI/Anthropic Rider ([81c2b94](https://github.com/Dicklesworthstone/beads_viewer/commit/81c2b94))

---

## [v0.14.4] -- 2026-02-03 (Release)

Expanded robot-mode CLI with additional machine-readable outputs.

### Robot Mode
- Expand robot-mode commands with enhanced outputs and wizard support ([ae2e2e7](https://github.com/Dicklesworthstone/beads_viewer/commit/ae2e2e7), [15e72df](https://github.com/Dicklesworthstone/beads_viewer/commit/15e72df), [65f2708](https://github.com/Dicklesworthstone/beads_viewer/commit/65f2708))

---

## [v0.14.3] -- 2026-02-03 (Release)

Security and reliability fixes for the static HTML export.

### Security & Export
- XSS-escape title in HTML export, wrap errors, improve OPFS cache cleanup ([005a220](https://github.com/Dicklesworthstone/beads_viewer/commit/005a220))
- Ensure SHA-256 hash is always computed for OPFS cache invalidation ([d263a78](https://github.com/Dicklesworthstone/beads_viewer/commit/d263a78))

---

## [v0.14.2] -- 2026-02-03 (Release)

Cache-busting fix for GitHub Pages deployments.

### Export
- Add cache-busting to HTML `<script>` tags for GitHub Pages ([fcf1b7f](https://github.com/Dicklesworthstone/beads_viewer/commit/fcf1b7f))

---

## [v0.14.1] -- 2026-02-03 (Release)

Prevent stale data on GitHub Pages updates.

### Export
- Add cache-busting query strings to prevent stale data after updates ([5cfd94a](https://github.com/Dicklesworthstone/beads_viewer/commit/5cfd94a))

---

## [v0.14.0] -- 2026-02-02 (Release)

Major release introducing smart multi-source data detection, TOON format, live-reload preview, resizable split panes, and the `--robot-docs` / `--robot-schema` commands.

### Data Sources
- Smart multi-source data detection: auto-detect JSONL, SQLite, and `.beads/` directories (#88) ([2016b25](https://github.com/Dicklesworthstone/beads_viewer/commit/2016b25), [af5499b](https://github.com/Dicklesworthstone/beads_viewer/commit/af5499b))
- Prefer `beads.jsonl` over `issues.jsonl` for backward compatibility ([87f36d7](https://github.com/Dicklesworthstone/beads_viewer/commit/87f36d7))
- Watch all repos in workspace mode (closes #79) ([ac11e35](https://github.com/Dicklesworthstone/beads_viewer/commit/ac11e35))

### TOON Output Format
- Add `--format json|toon` for token-optimized output in robot mode ([4f5f032](https://github.com/Dicklesworthstone/beads_viewer/commit/4f5f032))
- Add `--stats` for bv robot output ([ebfeb6f](https://github.com/Dicklesworthstone/beads_viewer/commit/ebfeb6f))

### Robot Mode
- Add `--robot-docs` for machine-readable documentation ([0c9f6a3](https://github.com/Dicklesworthstone/beads_viewer/commit/0c9f6a3))
- Add `--robot-schema` for JSON Schema output ([9213bc5](https://github.com/Dicklesworthstone/beads_viewer/commit/9213bc5))
- Consistent `RobotEnvelope` wrapper across all robot commands ([e6609dd](https://github.com/Dicklesworthstone/beads_viewer/commit/e6609dd))

### Live Preview
- Live-reload via SSE for instant browser refresh during `--preview` ([4b6a095](https://github.com/Dicklesworthstone/beads_viewer/commit/4b6a095))
- Fix Content-Length handling for SSE script injection ([9a72ba7](https://github.com/Dicklesworthstone/beads_viewer/commit/9a72ba7))
- Fix HTTP 408 timeout on large GitHub Pages pushes ([a9594bf](https://github.com/Dicklesworthstone/beads_viewer/commit/a9594bf))

### TUI
- Resizable split view panes ([acf7568](https://github.com/Dicklesworthstone/beads_viewer/commit/acf7568))
- Add `y` shortcut to copy bead ID in list view ([a9ff252](https://github.com/Dicklesworthstone/beads_viewer/commit/a9ff252))
- Reset list cursor before filter refresh to prevent panic ([3a1cde5](https://github.com/Dicklesworthstone/beads_viewer/commit/3a1cde5))
- Preserve triage data across reloads ([6aa9fbf](https://github.com/Dicklesworthstone/beads_viewer/commit/6aa9fbf))

### Analysis & Triage
- Priority scoring for bead analysis and task triage ([da11317](https://github.com/Dicklesworthstone/beads_viewer/commit/da11317))
- Compact adjacency graph for analysis performance ([e16ee9b](https://github.com/Dicklesworthstone/beads_viewer/commit/e16ee9b))
- Staleness analysis in `robot-triage` using git history ([157c3c7](https://github.com/Dicklesworthstone/beads_viewer/commit/157c3c7))
- Support for `review` status ([5fc1a70](https://github.com/Dicklesworthstone/beads_viewer/commit/5fc1a70))
- Group tracks by topological depth instead of connected components ([319b45e](https://github.com/Dicklesworthstone/beads_viewer/commit/319b45e))

### Installation
- Default install to `~/.local/bin` to avoid requiring root ([32785d4](https://github.com/Dicklesworthstone/beads_viewer/commit/32785d4))

---

## [v0.13.0] -- 2026-01-14 (Release)

Major release adding Homebrew/Scoop package distribution, SQLite comment export, watch mode, buffer pooling performance optimizations, and comprehensive agent-friendliness improvements.

### Distribution
- GoReleaser auto-publishing to Homebrew and Scoop ([09db3df](https://github.com/Dicklesworthstone/beads_viewer/commit/09db3df))
- Claude Code `SKILL.md` for automatic capability discovery ([3d393e0](https://github.com/Dicklesworthstone/beads_viewer/commit/3d393e0))

### Export & Data
- Add comments to SQLite export (#52) and watch mode for continuous export (#55) ([2324e61](https://github.com/Dicklesworthstone/beads_viewer/commit/2324e61))
- Support all 8 beads status types; filter blocked items from `robot-next` ([c1c5c40](https://github.com/Dicklesworthstone/beads_viewer/commit/c1c5c40))
- XSS prevention, JSON encoding, and preview validation ([a1e4ca3](https://github.com/Dicklesworthstone/beads_viewer/commit/a1e4ca3))
- Orphan detection, O(1) cycle lookup, and case-insensitive labels ([cba2f3f](https://github.com/Dicklesworthstone/beads_viewer/commit/cba2f3f))
- `IssueFilter` callback and status normalization in loader ([c0e3582](https://github.com/Dicklesworthstone/beads_viewer/commit/c0e3582))
- Unified tombstone/closed status handling ([a80a75c](https://github.com/Dicklesworthstone/beads_viewer/commit/a80a75c))
- Deterministic data hash computation for cache invalidation ([ea25629](https://github.com/Dicklesworthstone/beads_viewer/commit/ea25629))

### Performance
- Comprehensive Round 2 optimizations for `robot-triage` latency ([47adaeb](https://github.com/Dicklesworthstone/beads_viewer/commit/47adaeb))
- Buffer pooling for Brandes' algorithm ([44c10c2](https://github.com/Dicklesworthstone/beads_viewer/commit/44c10c2))
- Memoize `GetActionableIssues` via `TriageContext` ([127176b](https://github.com/Dicklesworthstone/beads_viewer/commit/127176b))
- `topk` utility package for performance-critical sorting ([1cbdb9c](https://github.com/Dicklesworthstone/beads_viewer/commit/1cbdb9c))
- Integrate `topk` into vector search ([8ec02df](https://github.com/Dicklesworthstone/beads_viewer/commit/8ec02df))

### Robot Mode
- Performance metrics package and `--robot-metrics` command ([af868af](https://github.com/Dicklesworthstone/beads_viewer/commit/af868af))
- TTY guard to prevent control sequence leakage in robot mode ([c7e2cfe](https://github.com/Dicklesworthstone/beads_viewer/commit/c7e2cfe))

### Platform Support
- Windows compatibility for atomic file operations ([fe79efa](https://github.com/Dicklesworthstone/beads_viewer/commit/fe79efa))

### Build
- Vendor all Go dependencies for reproducible builds ([fdd2f75](https://github.com/Dicklesworthstone/beads_viewer/commit/fdd2f75))

---

## [v0.12.1] -- 2026-01-07 (Release)

Reliability and concurrency improvements, introducing multi-instance coordination and background workers.

### Concurrency
- Multi-instance awareness and coordination to prevent conflicts ([8bf8118](https://github.com/Dicklesworthstone/beads_viewer/commit/8bf8118))
- Phase 1 background worker infrastructure with snapshot dedup ([cd31623](https://github.com/Dicklesworthstone/beads_viewer/commit/cd31623), [0b67acd](https://github.com/Dicklesworthstone/beads_viewer/commit/0b67acd))
- Async Phase 2 analysis notification ([bb5c4bc](https://github.com/Dicklesworthstone/beads_viewer/commit/bb5c4bc))
- Prevent race conditions and panics in `BackgroundWorker` lifecycle ([160ff93](https://github.com/Dicklesworthstone/beads_viewer/commit/160ff93), [2e47a0a](https://github.com/Dicklesworthstone/beads_viewer/commit/2e47a0a))
- Fix TOCTOU race condition in stale lock takeover ([b544a31](https://github.com/Dicklesworthstone/beads_viewer/commit/b544a31))

### Security
- Prevent shell injection in editor file path ([9cd383b](https://github.com/Dicklesworthstone/beads_viewer/commit/9cd383b))

### Compatibility
- AdaptiveColor for light terminal mode support ([761f4fb](https://github.com/Dicklesworthstone/beads_viewer/commit/761f4fb))
- Accept any non-empty `IssueType` for Gastown compatibility ([f3cba6e](https://github.com/Dicklesworthstone/beads_viewer/commit/f3cba6e))
- Windows installation support via PowerShell script ([3d48d7a](https://github.com/Dicklesworthstone/beads_viewer/commit/3d48d7a))

### Testing
- Comprehensive fuzz testing for JSONL parser ([3b0ed00](https://github.com/Dicklesworthstone/beads_viewer/commit/3b0ed00))

---

## [v0.12.0] -- 2026-01-06 (Release)

Major release introducing the Tree View, tutorial system, `cass` (coding agent session search) integration, three-pane history layout, and `AGENTS.md` auto-injection.

### Tree View
- Full file tree view with cursor-follows-viewport scrolling ([7cae563](https://github.com/Dicklesworthstone/beads_viewer/commit/7cae563), [f514f95](https://github.com/Dicklesworthstone/beads_viewer/commit/f514f95), [e3ad293](https://github.com/Dicklesworthstone/beads_viewer/commit/e3ad293))
- Tree state persistence on expand/collapse ([f54da8b](https://github.com/Dicklesworthstone/beads_viewer/commit/f54da8b), [8355e48](https://github.com/Dicklesworthstone/beads_viewer/commit/8355e48))
- Scroll position indicator and windowed viewport rendering ([a1b5e7c](https://github.com/Dicklesworthstone/beads_viewer/commit/a1b5e7c))
- Integrated with main app model ([33a8618](https://github.com/Dicklesworthstone/beads_viewer/commit/33a8618))

### Tutorial System
- Multi-page tutorial with Glamour markdown rendering ([187c022](https://github.com/Dicklesworthstone/beads_viewer/commit/187c022), [091a597](https://github.com/Dicklesworthstone/beads_viewer/commit/091a597))
- Beautiful UI layout and chrome ([e218e97](https://github.com/Dicklesworthstone/beads_viewer/commit/e218e97))
- Content: Introduction, Core Concepts, Views & Navigation, Advanced Features, Real-World Workflows ([d8a055d](https://github.com/Dicklesworthstone/beads_viewer/commit/d8a055d), [e3297fc](https://github.com/Dicklesworthstone/beads_viewer/commit/e3297fc), [3df90f1](https://github.com/Dicklesworthstone/beads_viewer/commit/3df90f1), [0a4d0de](https://github.com/Dicklesworthstone/beads_viewer/commit/0a4d0de), [9573362](https://github.com/Dicklesworthstone/beads_viewer/commit/9573362))
- Tutorial progress persistence ([9f5e51b](https://github.com/Dicklesworthstone/beads_viewer/commit/9f5e51b))
- Space key entry point and CapsLock trigger detection ([49fc7a9](https://github.com/Dicklesworthstone/beads_viewer/commit/49fc7a9), [689455b](https://github.com/Dicklesworthstone/beads_viewer/commit/689455b))

### Cass (Coding Agent Session Search) Integration
- Detection and health checking for local `cass` instances ([beca14b](https://github.com/Dicklesworthstone/beads_viewer/commit/beca14b))
- Search interface with safety wrappers and LRU result caching ([24b4594](https://github.com/Dicklesworthstone/beads_viewer/commit/24b4594), [5fddade](https://github.com/Dicklesworthstone/beads_viewer/commit/5fddade))
- Session Preview Modal via `V` key ([04c640a](https://github.com/Dicklesworthstone/beads_viewer/commit/04c640a))
- Status bar session indicator ([8c18b66](https://github.com/Dicklesworthstone/beads_viewer/commit/8c18b66))

### History View Enhancements
- Adaptive three-pane layout ([f374d48](https://github.com/Dicklesworthstone/beads_viewer/commit/f374d48))
- Git-centric view mode ([04dde17](https://github.com/Dicklesworthstone/beads_viewer/commit/04dde17))
- Timeline visualization panel ([b51608c](https://github.com/Dicklesworthstone/beads_viewer/commit/b51608c))
- File-centric drill-down ([f975c29](https://github.com/Dicklesworthstone/beads_viewer/commit/f975c29))
- Lifecycle events display in detail pane ([9ba1348](https://github.com/Dicklesworthstone/beads_viewer/commit/9ba1348))
- Search and filter infrastructure ([6d2f89d](https://github.com/Dicklesworthstone/beads_viewer/commit/6d2f89d))
- Statistics header bar with badges ([7c56a35](https://github.com/Dicklesworthstone/beads_viewer/commit/7c56a35))
- View mode toggle animation ([db435cf](https://github.com/Dicklesworthstone/beads_viewer/commit/db435cf))
- Keyboard navigation improvements ([37bf83e](https://github.com/Dicklesworthstone/beads_viewer/commit/37bf83e))
- Enhanced commit detail pane with rich display ([358280e](https://github.com/Dicklesworthstone/beads_viewer/commit/358280e))

### AGENTS.md Management
- Auto-detect and inject bv blurbs into project `AGENTS.md` files ([35e5298](https://github.com/Dicklesworthstone/beads_viewer/commit/35e5298), [4de28ca](https://github.com/Dicklesworthstone/beads_viewer/commit/4de28ca))
- Legacy blurb detection and migration support ([f68d307](https://github.com/Dicklesworthstone/beads_viewer/commit/f68d307))
- Prompt modal component and preference storage ([61e1068](https://github.com/Dicklesworthstone/beads_viewer/commit/61e1068), [e123584](https://github.com/Dicklesworthstone/beads_viewer/commit/e123584))
- Atomic file operations for safe updates ([738eebf](https://github.com/Dicklesworthstone/beads_viewer/commit/738eebf))

### Board View
- Detail panel with Tab toggle ([22e55ae](https://github.com/Dicklesworthstone/beads_viewer/commit/22e55ae))
- Rich card content with improved info density ([6753569](https://github.com/Dicklesworthstone/beads_viewer/commit/6753569))
- Visual dependency indicators with color-coded borders ([f9c754f](https://github.com/Dicklesworthstone/beads_viewer/commit/f9c754f))
- Swimlane grouping modes ([0c23321](https://github.com/Dicklesworthstone/beads_viewer/commit/0c23321))
- Filter keys (`o`/`c`/`r`) in board view ([60dabe2](https://github.com/Dicklesworthstone/beads_viewer/commit/60dabe2))
- Inline card expansion ([966f513](https://github.com/Dicklesworthstone/beads_viewer/commit/966f513))
- Column statistics in headers ([053999d](https://github.com/Dicklesworthstone/beads_viewer/commit/053999d))
- Smart empty column handling ([b827f64](https://github.com/Dicklesworthstone/beads_viewer/commit/b827f64))

### Correlation & Impact Analysis
- Impact network graph for bead correlation ([7729029](https://github.com/Dicklesworthstone/beads_viewer/commit/7729029))
- Related work discovery ([1c92d8f](https://github.com/Dicklesworthstone/beads_viewer/commit/1c92d8f))
- Temporal causality analysis ([a941fbd](https://github.com/Dicklesworthstone/beads_viewer/commit/a941fbd))
- File co-change pattern detection ([9b58387](https://github.com/Dicklesworthstone/beads_viewer/commit/9b58387))
- Orphan commit detection with smart heuristics ([8a01220](https://github.com/Dicklesworthstone/beads_viewer/commit/8a01220))
- Change impact analysis for agents ([25fe4e5](https://github.com/Dicklesworthstone/beads_viewer/commit/25fe4e5))
- Correlation confidence audit ([f279882](https://github.com/Dicklesworthstone/beads_viewer/commit/f279882))
- Blocker chain visualization and `--robot-blocker-chain` command ([b18a1cf](https://github.com/Dicklesworthstone/beads_viewer/commit/b18a1cf))
- File-bead reverse index for history view ([382a90f](https://github.com/Dicklesworthstone/beads_viewer/commit/382a90f))

### Context Help
- Context-specific help system ([c0e83e1](https://github.com/Dicklesworthstone/beads_viewer/commit/c0e83e1))
- Context detection system ([021e044](https://github.com/Dicklesworthstone/beads_viewer/commit/021e044))

### Export & Viewer
- Pure-Go SQLite with built-in FTS5 support (replaces CGO dependency) ([eda80f0](https://github.com/Dicklesworthstone/beads_viewer/commit/eda80f0))
- Vendor all CDN dependencies for offline use ([0fe11cd](https://github.com/Dicklesworthstone/beads_viewer/commit/0fe11cd))
- Auto-add `.bv` to `.gitignore` ([6921e11](https://github.com/Dicklesworthstone/beads_viewer/commit/6921e11))

### UI Polish
- Redesign flow matrix as interactive dashboard ([3381324](https://github.com/Dicklesworthstone/beads_viewer/commit/3381324))
- Scrollable detail panel with viewport in Insights ([b9bdc71](https://github.com/Dicklesworthstone/beads_viewer/commit/b9bdc71))
- Enhanced label picker with count-based sorting ([9983300](https://github.com/Dicklesworthstone/beads_viewer/commit/9983300))

---

## [v0.11.3] -- 2026-01-03 (Release)

Documentation and TUI corrections, plus Nix flake for reproducible builds.

### TUI
- Correct Board view context help -- `L` jumps to last column, not label picker ([122a08a](https://github.com/Dicklesworthstone/beads_viewer/commit/122a08a))
- Fix keyboard shortcut inconsistencies in help/tutorial ([c125906](https://github.com/Dicklesworthstone/beads_viewer/commit/c125906))
- Restore focus to label picker and time travel input after help ([1769970](https://github.com/Dicklesworthstone/beads_viewer/commit/1769970))
- Multiple TUI fixes for focus, detail view, and design field ([686fad4](https://github.com/Dicklesworthstone/beads_viewer/commit/686fad4))

### Self-Update
- TUI update modal with false-positive prevention for dev builds ([8b8bc01](https://github.com/Dicklesworthstone/beads_viewer/commit/8b8bc01), [da0abad](https://github.com/Dicklesworthstone/beads_viewer/commit/da0abad))
- Handle restore-from-backup error in update flow ([8f64e9c](https://github.com/Dicklesworthstone/beads_viewer/commit/8f64e9c))

### Build
- Add Nix flake for reproducible builds and development ([ceb993a](https://github.com/Dicklesworthstone/beads_viewer/commit/ceb993a))
- Change `Version` from `const` to `var` for ldflags support ([8b08c46](https://github.com/Dicklesworthstone/beads_viewer/commit/8b08c46))

---

## [v0.11.2] -- 2025-12-21 (Release)

Embed viewer assets in binary for self-contained `--pages` export.

### Export
- Embed viewer assets in binary so `--pages` export works without external files ([d537ba5](https://github.com/Dicklesworthstone/beads_viewer/commit/d537ba5))

### Analysis
- Use `normalizedFiles` length in correlation `ImpactAnalysis` ([1c4c0fb](https://github.com/Dicklesworthstone/beads_viewer/commit/1c4c0fb))

---

## [v0.11.1] -- 2025-12-19 (Release)

Enhanced static HTML viewer with mobile support.

### Static HTML Viewer
- Arrow key navigation, enhanced heatmap, and mobile help modal ([5a8c94c](https://github.com/Dicklesworthstone/beads_viewer/commit/5a8c94c))

---

## [v0.11.0] -- 2025-12-19 (Release)

Major release introducing hybrid search with graph-aware ranking across both the TUI and static export.

### Hybrid Search
- Core types with weighted scoring model ([7956d47](https://github.com/Dicklesworthstone/beads_viewer/commit/7956d47))
- Metrics cache and query-adaptive weight adjustment ([4cbd453](https://github.com/Dicklesworthstone/beads_viewer/commit/4cbd453))
- CLI hybrid search integration and search configuration ([87981a0](https://github.com/Dicklesworthstone/beads_viewer/commit/87981a0))
- Graph-aware ranking in static export with optional WASM scorer ([8ba75d8](https://github.com/Dicklesworthstone/beads_viewer/commit/8ba75d8), [61a93f7](https://github.com/Dicklesworthstone/beads_viewer/commit/61a93f7))

### TUI Fixes
- Escape key properly closes label picker before quit confirm ([bff5876](https://github.com/Dicklesworthstone/beads_viewer/commit/bff5876))
- Clear `isHistoryView` when switching to other views ([04299d6](https://github.com/Dicklesworthstone/beads_viewer/commit/04299d6))

---

## [v0.10.6] -- 2025-12-18 (Release)

Rapid patch release fixing E2E test compatibility on Linux.

### Testing
- Support Linux `script` command syntax for TUI E2E tests ([ebfdcf0](https://github.com/Dicklesworthstone/beads_viewer/commit/ebfdcf0))

---

## [v0.10.5] -- 2025-12-18 (Release)

Escape key fix in label picker.

### TUI
- Escape key now properly closes label picker before triggering quit confirm ([bff5876](https://github.com/Dicklesworthstone/beads_viewer/commit/bff5876))

---

## [v0.10.4] -- 2025-12-18 (Release)

Mobile-responsive static export and native lipgloss tutorial components.

### Static HTML Export
- Mobile-responsive UI and advanced graph metrics ([53da0ca](https://github.com/Dicklesworthstone/beads_viewer/commit/53da0ca))

### TUI
- Replace ASCII art tutorial with native lipgloss component system ([6fe88ed](https://github.com/Dicklesworthstone/beads_viewer/commit/6fe88ed))

---

## [v0.10.3] -- 2025-12-18 (Release)

Heatmap mode, dynamic force graph layout, and overhauled detail pane typography in the static export.

### Static HTML Export
- Heatmap mode with gold glow hover highlighting ([63d43dd](https://github.com/Dicklesworthstone/beads_viewer/commit/63d43dd))
- Integrate heatmap controls and switch to dynamic force layout ([5ea0df6](https://github.com/Dicklesworthstone/beads_viewer/commit/5ea0df6))
- Overhaul detail pane UI and add prose typography system ([d570f02](https://github.com/Dicklesworthstone/beads_viewer/commit/d570f02))
- Pre-computed graph layout and detail pane for pages export ([a0d7169](https://github.com/Dicklesworthstone/beads_viewer/commit/a0d7169))

### Robustness
- Add nil checks in `sqlite_export.go` to prevent panics ([bdc7527](https://github.com/Dicklesworthstone/beads_viewer/commit/bdc7527))
- Fix deadlock in `FeedbackData` weight retrieval methods ([13c3c6a](https://github.com/Dicklesworthstone/beads_viewer/commit/13c3c6a))
- Add 100ms ready timeout to prevent startup hang ([2b72b34](https://github.com/Dicklesworthstone/beads_viewer/commit/2b72b34))

---

## [v0.10.2] -- 2025-11-30 (Release)

Test hardening and coverage improvements; no user-facing feature changes.

### Testing & CI
- Coverage gates and Codecov wiring ([e9f795e](https://github.com/Dicklesworthstone/beads_viewer/commit/e9f795e))
- Broaden UI edge coverage, harden robot CLI flags, expand recipe filter/sort tests ([8e5efd4](https://github.com/Dicklesworthstone/beads_viewer/commit/8e5efd4), [70bd854](https://github.com/Dicklesworthstone/beads_viewer/commit/70bd854), [477825d](https://github.com/Dicklesworthstone/beads_viewer/commit/477825d))
- Extend analysis cache/graph and hooks loader coverage ([5783560](https://github.com/Dicklesworthstone/beads_viewer/commit/5783560))
- Add hook loader/executor edge cases (missing file, empty cmd, timeout) ([60b33bc](https://github.com/Dicklesworthstone/beads_viewer/commit/60b33bc))
- Deflake git loader cache expiry timing ([9fc5f9c](https://github.com/Dicklesworthstone/beads_viewer/commit/9fc5f9c))

### Analysis
- Support unbounded track IDs in execution plan ([443162e](https://github.com/Dicklesworthstone/beads_viewer/commit/443162e))
- Refresh insights panel when toggled ([f531f4e](https://github.com/Dicklesworthstone/beads_viewer/commit/f531f4e))

---

## [v0.10.1-build.2] -- 2025-11-30 (Release)

Build fix release; no functional changes beyond test coverage.

---

## [v0.10.1] -- 2025-11-30 (Tag only)

Module path correction after the v0.10.0 rename.

### Build
- Update module path and bump version to v0.10.1 ([ad84b1b](https://github.com/Dicklesworthstone/beads_viewer/commit/ad84b1b))
- Resolve syntax error in `diff.go` and correct README install URL ([eca1623](https://github.com/Dicklesworthstone/beads_viewer/commit/eca1623))

---

## [v0.10.0] -- 2025-11-30 (Release)

Major release adding drift detection, workspace mode, async graph engine, and a revamped install script.

### Drift Detection
- Full drift detection package with summary output, custom thresholds, and E2E tests ([b275251](https://github.com/Dicklesworthstone/beads_viewer/commit/b275251))

### Workspace & File Watching
- Workspace mode: view and watch multiple repos simultaneously ([6f6c069](https://github.com/Dicklesworthstone/beads_viewer/commit/6f6c069))

### Analysis Engine
- Async phase 2 graph engine with caching and configuration ([4757dde](https://github.com/Dicklesworthstone/beads_viewer/commit/4757dde))
- Handle UTF-8 BOM in JSONL files ([e985dff](https://github.com/Dicklesworthstone/beads_viewer/commit/e985dff))
- Robust error handling and validation in loader and updater packages ([9191c59](https://github.com/Dicklesworthstone/beads_viewer/commit/9191c59))

### Export
- Improved markdown reporting and expanded integration tests ([fd86957](https://github.com/Dicklesworthstone/beads_viewer/commit/fd86957))

### Installation
- Prefer release binaries and add mac-friendly fallbacks ([5426d73](https://github.com/Dicklesworthstone/beads_viewer/commit/5426d73))
- Guard `BASH_SOURCE` for piped bash installs ([c31f605](https://github.com/Dicklesworthstone/beads_viewer/commit/c31f605), [12a8c97](https://github.com/Dicklesworthstone/beads_viewer/commit/12a8c97), [62b971f](https://github.com/Dicklesworthstone/beads_viewer/commit/62b971f))

---

## [v0.9.3] -- 2025-11-30 (Release)

Checkpoint release preserving in-progress work; no major user-facing changes.

---

## [v0.9.2] -- 2025-11-27 (Release)

TUI interactivity additions and comprehensive unit tests.

### TUI Interactivity
- Time-travel input: jump to any date to see historical state ([c28d145](https://github.com/Dicklesworthstone/beads_viewer/commit/c28d145))
- Clipboard copy shortcut ([c28d145](https://github.com/Dicklesworthstone/beads_viewer/commit/c28d145))
- Launch external editor from TUI ([c28d145](https://github.com/Dicklesworthstone/beads_viewer/commit/c28d145))
- `E` keybinding to export Markdown report from TUI ([51f1b72](https://github.com/Dicklesworthstone/beads_viewer/commit/51f1b72))
- Allow Ctrl+C to quit during time-travel input ([21f4f38](https://github.com/Dicklesworthstone/beads_viewer/commit/21f4f38))

### Testing
- Comprehensive unit tests and markdown export bug fixes ([737632e](https://github.com/Dicklesworthstone/beads_viewer/commit/737632e))

### Stability
- Prevent graph analysis hang with HITS/cycle timeouts ([1e83209](https://github.com/Dicklesworthstone/beads_viewer/commit/1e83209))

---

## [v0.9.1] -- 2025-11-27 (Release)

Documentation fixes only; no code changes.

### Documentation
- Fix Mermaid diagram rendering in README ([3ac9d43](https://github.com/Dicklesworthstone/beads_viewer/commit/3ac9d43), [dfca05b](https://github.com/Dicklesworthstone/beads_viewer/commit/dfca05b))
- Updated screenshots with latest UI improvements ([1f575e3](https://github.com/Dicklesworthstone/beads_viewer/commit/1f575e3))
- Redesign TUI architecture diagram ([eddabb6](https://github.com/Dicklesworthstone/beads_viewer/commit/eddabb6))

---

## [v0.9.0] -- 2025-11-27 (Release)

Major UI overhaul with Stripe-level visual polish, redesigned footer, badge components, and a smart install script.

### UI Design System
- Comprehensive UI design system with badge components ([f821019](https://github.com/Dicklesworthstone/beads_viewer/commit/f821019))
- Stripe-level visual polish for all UI components ([4ebb573](https://github.com/Dicklesworthstone/beads_viewer/commit/4ebb573))
- Redesign footer with keyboard hints and status indicators ([aec03fd](https://github.com/Dicklesworthstone/beads_viewer/commit/aec03fd))

### Analysis
- Optimize graph analysis and fix edge direction semantics ([04e96e7](https://github.com/Dicklesworthstone/beads_viewer/commit/04e96e7))
- Improve analysis package with better typing and tests ([dc26170](https://github.com/Dicklesworthstone/beads_viewer/commit/dc26170))

### Data Loading
- Enhance git loader with date parsing and scanner error handling ([3037beb](https://github.com/Dicklesworthstone/beads_viewer/commit/3037beb))

### Installation
- Smart install script with binary-first strategy ([8c3ad56](https://github.com/Dicklesworthstone/beads_viewer/commit/8c3ad56))

### License
- Add MIT license ([1b0bc8d](https://github.com/Dicklesworthstone/beads_viewer/commit/1b0bc8d))

---

## [v0.8.2] -- 2025-11-27 (Release)

Critical bug fixes in graph visualization and ego-centric graph redesign.

### Graph View
- Redesign graph view with ego-centric neighborhood display ([100638c](https://github.com/Dicklesworthstone/beads_viewer/commit/100638c))
- Implement visual ASCII graph with comprehensive metrics ([0dc4c5d](https://github.com/Dicklesworthstone/beads_viewer/commit/0dc4c5d))
- Fix critical bugs in graph visualization ([ce1cc83](https://github.com/Dicklesworthstone/beads_viewer/commit/ce1cc83))

### TUI
- Resolve header cutoff bug and add mouse wheel scrolling support ([6f32017](https://github.com/Dicklesworthstone/beads_viewer/commit/6f32017))

### Build
- Use GoReleaser v1 compatible config format ([00fca20](https://github.com/Dicklesworthstone/beads_viewer/commit/00fca20), [18216b5](https://github.com/Dicklesworthstone/beads_viewer/commit/18216b5))

---

## v0.8.1 / v0.8.0 -- 2025-11-27 (Draft releases, never published)

These tags exist but were superseded by v0.8.2 before publication. No distinct user-facing content beyond what shipped in v0.8.2.

---

## [v0.7.0] -- 2025-11-27 (Tag only)

Major feature release adding time-travel, planning, recipes, the AI agent CLI interface, interactive insights with calculation proofs, and dependency graph visualization.

### Time-Travel & Planning
- Time-travel diff view: see how issues changed between any two dates ([9ee882e](https://github.com/Dicklesworthstone/beads_viewer/commit/9ee882e))
- Correctly handle time-travel diff status in filters and recipes ([c5fd196](https://github.com/Dicklesworthstone/beads_viewer/commit/c5fd196))

### Recipes
- Analysis, loader, and UI components for planning and recipe-based views ([9ee882e](https://github.com/Dicklesworthstone/beads_viewer/commit/9ee882e))

### AI Agent Interface
- CLI interface for programmatic graph analysis (`--robot-*` flags) ([fe6646a](https://github.com/Dicklesworthstone/beads_viewer/commit/fe6646a))

### Interactive Insights
- Insights dashboard with calculation proofs ([b8106a5](https://github.com/Dicklesworthstone/beads_viewer/commit/b8106a5))
- `InsightItem` struct with metric values for transparency ([d5eeb7f](https://github.com/Dicklesworthstone/beads_viewer/commit/d5eeb7f))

### Dependency Graph
- Interactive dependency graph visualization ([c6ea4f7](https://github.com/Dicklesworthstone/beads_viewer/commit/c6ea4f7))

### TUI Polish
- Paging, fixed header row, F1 help, quit confirmation ([8910c0c](https://github.com/Dicklesworthstone/beads_viewer/commit/8910c0c))
- Refactor board view with adaptive column navigation ([562beb7](https://github.com/Dicklesworthstone/beads_viewer/commit/562beb7))
- Simplify list delegate with cleaner row rendering ([249441b](https://github.com/Dicklesworthstone/beads_viewer/commit/249441b))
- UTF-8 safe string truncation and improved time formatting ([845731e](https://github.com/Dicklesworthstone/beads_viewer/commit/845731e))

### Export
- Improved Mermaid diagram generation and markdown output ([4f0ceef](https://github.com/Dicklesworthstone/beads_viewer/commit/4f0ceef))

### Data Loading
- Smart JSONL file discovery with fallback support ([aee943b](https://github.com/Dicklesworthstone/beads_viewer/commit/aee943b))

---

## [v0.6.2] -- 2025-11-26 (Tag only)

CI cleanup: remove legacy branch trigger after branch consolidation.

---

## [v0.6.1] -- 2025-11-26 (Tag only)

Finalize sync from the legacy branch to `main`.

---

## [v0.6.0] -- 2025-11-26 (Tag only)

Documentation update for main branch migration.

### Documentation
- Update README with main branch install URL and feature overview ([e67f99f](https://github.com/Dicklesworthstone/beads_viewer/commit/e67f99f))

### Analysis
- Optimize graph analysis and fix UBS findings ([55152e5](https://github.com/Dicklesworthstone/beads_viewer/commit/55152e5))

---

## [v0.5.3] -- 2025-11-26 (Tag only)

Analysis optimizations discovered by UBS (Ultimate Bug Scanner).

### Analysis
- Optimize graph analysis and fix findings from UBS scan ([55152e5](https://github.com/Dicklesworthstone/beads_viewer/commit/55152e5))

---

## [v0.5.2] -- 2025-11-26 (Tag only)

Install URL fix and code formatting.

---

## [v0.5.1] -- 2025-11-26 (Tag only)

README documentation update; no code changes.

---

## [v0.5.0] -- 2025-11-26 (Tag only)

Insights dashboard with sparklines and advanced analytics.

### Insights Dashboard
- Sparkline visualizations for trend data ([294dd8e](https://github.com/Dicklesworthstone/beads_viewer/commit/294dd8e))
- Advanced analytics computations surfaced in UI ([294dd8e](https://github.com/Dicklesworthstone/beads_viewer/commit/294dd8e))

### Bug Fix
- Correct impact score logic and UI integration ([5b8a8fc](https://github.com/Dicklesworthstone/beads_viewer/commit/5b8a8fc))

---

## [v0.4.1] -- 2025-11-26 (Tag only)

Fix impact score calculation and its UI wiring.

### Bug Fix
- Correct impact score logic and UI integration ([5b8a8fc](https://github.com/Dicklesworthstone/beads_viewer/commit/5b8a8fc))

---

## [v0.4.0] -- 2025-11-26 (Tag only)

Graph theory analytics engine and impact scoring.

### Graph Analytics
- PageRank, betweenness centrality, and impact scoring for beads ([a0de64b](https://github.com/Dicklesworthstone/beads_viewer/commit/a0de64b))

---

## [v0.3.0] -- 2025-11-26 (Tag only)

Critical board view bug fix and layout enhancements.

### Bug Fix
- Fix critical board filtering bug that dropped items ([5294241](https://github.com/Dicklesworthstone/beads_viewer/commit/5294241))

### TUI
- Enhanced layouts and additional test coverage ([5294241](https://github.com/Dicklesworthstone/beads_viewer/commit/5294241))

---

## [v0.2.0] -- 2025-11-26 (Tag only)

Kanban board view, Mermaid export, and visual polish.

### Kanban Board
- Full Kanban board view with status columns (`b` to toggle) ([d18b489](https://github.com/Dicklesworthstone/beads_viewer/commit/d18b489))

### Export
- Mermaid dependency diagram export ([d18b489](https://github.com/Dicklesworthstone/beads_viewer/commit/d18b489))

### Visual Polish
- Improved styling and color scheme ([d18b489](https://github.com/Dicklesworthstone/beads_viewer/commit/d18b489))

---

## [v0.1.1] -- 2025-11-26 (Tag only)

Markdown export and ultra-wide terminal support.

### Export
- Markdown report export ([bed7a9b](https://github.com/Dicklesworthstone/beads_viewer/commit/bed7a9b))

### TUI
- Ultra-wide terminal layout support ([bed7a9b](https://github.com/Dicklesworthstone/beads_viewer/commit/bed7a9b))
- Real-data test fixtures ([bed7a9b](https://github.com/Dicklesworthstone/beads_viewer/commit/bed7a9b))

---

## [v0.1.0] -- 2025-11-26 (Tag only)

Initial release of Beads Viewer -- a keyboard-driven terminal interface for the Beads issue tracker.

### Core Features
- Split view TUI with fast list and rich detail pane ([61ff39d](https://github.com/Dicklesworthstone/beads_viewer/commit/61ff39d))
- Statistics and summary panels ([61ff39d](https://github.com/Dicklesworthstone/beads_viewer/commit/61ff39d))
- Self-updater for in-place binary upgrades ([61ff39d](https://github.com/Dicklesworthstone/beads_viewer/commit/61ff39d))
- CI/CD pipeline with GoReleaser ([61ff39d](https://github.com/Dicklesworthstone/beads_viewer/commit/61ff39d))

---

[Unreleased]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.30.0...HEAD
[v0.30.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.29.1...v0.30.0
[v0.29.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.29.0...v0.29.1
[v0.29.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.28.0...v0.29.0
[v0.28.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.27.0...v0.28.0
[v0.27.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.26.0...v0.27.0
[v0.26.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.25.2...v0.26.0
[v0.25.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.25.1...v0.25.2
[v0.25.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.25.0...v0.25.1
[v0.25.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.24.1...v0.25.0
[v0.24.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.24.0...v0.24.1
[v0.24.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.23.0...v0.24.0
[v0.23.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.22.0...v0.23.0
[v0.22.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.21.2...v0.22.0
[v0.21.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.21.1...v0.21.2
[v0.21.1]: https://github.com/Dicklesworthstone/beads_viewer/tree/v0.21.1
[v0.21.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.20.0...v0.21.0
[v0.17.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.16.4...v0.17.0
[v0.16.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.16.1...v0.16.2
[v0.16.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.16.0...v0.16.1
[v0.16.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.15.2...v0.16.0
[v0.15.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.15.1...v0.15.2
[v0.15.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.15.0...v0.15.1
[v0.15.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.14.4...v0.15.0
[v0.14.4]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.14.3...v0.14.4
[v0.14.3]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.14.2...v0.14.3
[v0.14.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.14.1...v0.14.2
[v0.14.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.14.0...v0.14.1
[v0.14.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.13.0...v0.14.0
[v0.13.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.12.1...v0.13.0
[v0.12.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.12.0...v0.12.1
[v0.12.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.11.3...v0.12.0
[v0.11.3]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.11.2...v0.11.3
[v0.11.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.11.1...v0.11.2
[v0.11.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.11.0...v0.11.1
[v0.11.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.10.6...v0.11.0
[v0.10.6]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.10.5...v0.10.6
[v0.10.5]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.10.4...v0.10.5
[v0.10.4]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.10.3...v0.10.4
[v0.10.3]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.10.2...v0.10.3
[v0.10.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.10.1-build.2...v0.10.2
[v0.10.1-build.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.10.1...v0.10.1-build.2
[v0.10.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.10.0...v0.10.1
[v0.10.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.9.3...v0.10.0
[v0.9.3]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.9.2...v0.9.3
[v0.9.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.9.1...v0.9.2
[v0.9.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.9.0...v0.9.1
[v0.9.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.8.2...v0.9.0
[v0.8.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.7.0...v0.8.2
[v0.7.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.6.2...v0.7.0
[v0.6.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.6.1...v0.6.2
[v0.6.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.6.0...v0.6.1
[v0.6.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.5.3...v0.6.0
[v0.5.3]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.5.2...v0.5.3
[v0.5.2]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.5.1...v0.5.2
[v0.5.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.5.0...v0.5.1
[v0.5.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.4.1...v0.5.0
[v0.4.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.4.0...v0.4.1
[v0.4.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.3.0...v0.4.0
[v0.3.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.2.0...v0.3.0
[v0.2.0]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.1.1...v0.2.0
[v0.1.1]: https://github.com/Dicklesworthstone/beads_viewer/compare/v0.1.0...v0.1.1
[v0.1.0]: https://github.com/Dicklesworthstone/beads_viewer/commit/61ff39dd7ee57d0de4f3f8d56b728378e9ae6730

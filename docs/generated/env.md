# Environment Variables

| Variable | Description | Default |
|:---|:---|:---|
| `BEADS_DB` | Path to a beads database file or `.beads` directory. Overrides `BEADS_DIR`; overridden by `--db`. | (unset) |
| `BEADS_DIR` | Custom beads directory path. When set, overrides the default `.beads` directory lookup. | `.beads` in cwd |
| `BV_BACKGROUND_MODE` | Startup default for the background snapshot worker (`1` on, `0` off). At runtime the TUI promotes itself to the worker after any synchronous reload that takes 1 s or longer; `0` pins synchronous reload and disables that promotion. | sync at startup, auto-promote after a slow reload |
| `BV_BUILD_HYBRID_WASM` | Set to `1` to build the hybrid search WASM scorer during `--export-pages` (requires wasm-pack). | (skip) |
| `BV_CACHE_DIR` | Base directory for the disk caches (`analysis_cache/` and correlation caches live under it). | `<user cache dir>/bv` |
| `BV_CASS_SEARCH_TIMEOUT_MS` | Time budget in milliseconds for `--robot-cass` and the TUI's cass session lookup (`V`), shared by all of its searches. Raise it when cass searches are slow on a large archive or a loaded host. | `3000` |
| `BV_DEBOUNCE_MS` | Debounce window (milliseconds) for live reload events in background mode. | `200` |
| `BV_DEBUG` | Any value: write `[BV_DEBUG]` diagnostics to stderr. | (off) |
| `BV_FORCE_POLL` | Alias for `BV_FORCE_POLLING`. | (auto) |
| `BV_FORCE_POLLING` | Force polling-based live reload (useful on NFS/SMB/SSHFS/FUSE or any setup where filesystem events are unreliable) (`1`/`0`). | (auto) |
| `BV_FRESHNESS_STALE_S` | Snapshot staleness critical threshold (seconds). | `120` |
| `BV_FRESHNESS_WARN_S` | Snapshot staleness warning threshold (seconds). | `30` |
| `BV_HEARTBEAT_INTERVAL_S` | Background worker heartbeat interval (seconds). | `5` |
| `BV_HYBRID_WASM_DIR` | Directory containing pre-built `bv_hybrid_scorer` WASM artifacts (`bv_hybrid_scorer.js` and `bv_hybrid_scorer_bg.wasm`) to bundle during `--export-pages`. | `.bv/wasm/hybrid` |
| `BV_INSIGHTS_MAP_LIMIT` | Positive entry limit for each `--robot-insights` metric map; zero or invalid values use the default. | `200` |
| `BV_MAX_LINE_SIZE_MB` | Max JSONL line size in MB (lines larger than this are skipped with a warning). Applies to the TUI, the background worker, and robot loads. | `10` |
| `BV_METRICS` | Set to `0` to disable internal timing metrics collection (`--robot-metrics`). | (enabled) |
| `BV_NO_BG_QUERY` | Any non-empty value skips bv's Windows Terminal background-color query; the existing terminal-color fallback remains in use. No effect on other platforms. | (unset) |
| `BV_NO_BROWSER` | Any value: never open a browser after exports or deployments. | (unset) |
| `BV_NO_CACHE` | Set to `1` to bypass the robot analysis and correlation disk caches (`--no-cache` sets it). | (cache on) |
| `BV_NO_GITIGNORE` | Disable automatic ignore-file management for `.bv/` entirely (any non-empty value). See [Automatic `.bv/` ignore handling](#automatic-bv-ignore-handling). | (enabled) |
| `BV_NO_SAVED_CONFIG` | Any non-empty value disables saved deployment configuration (`--pages`), user-level saved preferences, and user recipe defaults unless explicitly specified. | (unset) |
| `BV_NO_UPDATE_CHECK` | Skip the TUI's startup release check with `1`/`true`/`yes`/`on`; `0`/`false`/`no`/`off` enables it. Nonempty values override `updates.check` in user config (case-insensitive, trimmed); invalid values skip the check, and empty values preserve config. Explicit `--check-update` / `--update` still work. | (check on) |
| `BV_OPENAI_API_KEY` | API key for `BV_SEMANTIC_EMBEDDER=openai` (overrides `OPENAI_API_KEY`; never read unless `openai` is selected). | (unset) |
| `BV_OPENAI_BASE_URL` | Base URL for `BV_SEMANTIC_EMBEDDER=openai` (OpenAI-compatible `/embeddings` endpoint). | `https://api.openai.com/v1` |
| `BV_OUTPUT_FORMAT` | Default robot output format: `json` or `toon` (overridden by `--format`). | `json` |
| `BV_PHASE2_TIMEOUT_S` | Override per-metric Phase 2 timeouts (seconds). | (size-based) |
| `BV_POLL_INTERVAL` | Polling interval for fallback/forced-polling file watching (Go duration like `500ms`/`2s` or integer milliseconds). | `2s` |
| `BV_PRETTY_JSON` | Set to `1` for indented JSON output. | (compact) |
| `BV_ROBOT` | Set to `1` to force robot mode (clean stdout, JSON logs, disk cache on). Every `--robot-*` flag sets it. | (unset) |
| `BV_ROBOT_HISTORY_TIMEOUT_MS` | Bound on the git-history prologue of `--robot-triage` in milliseconds; `0` = unbounded. | `10000` |
| `BV_ROBOT_NOT_READY_LABELS` | Comma-separated labels marking a bead not-ready; excluded from claimable `--robot-next`/`--robot-triage`/`--robot-plan`/TUI top picks (`--robot-not-ready-labels` overrides). | (none) |
| `BV_SEARCH_MODE` | Default search mode: `text` or `hybrid` (`--search-mode` overrides). | `text` |
| `BV_SEARCH_PRESET` | Default hybrid preset: `default`, `bug-hunting`, `sprint-planning`, `impact-first`, `text-only`; setting one implies hybrid mode. | `default` |
| `BV_SEARCH_WEIGHTS` | JSON weight map for hybrid search; overrides the preset. | (preset) |
| `BV_SEMANTIC_ALLOW_NETWORK` | Explicitly opt in (`1`/`true`) to outbound network requests for semantic search providers (`openai` API calls or non-cached `python-sentence-transformers` model downloads). | `0` (offline) |
| `BV_SEMANTIC_DIM` | Embedding dimension for semantic search (`384` default for `hash` and `python-sentence-transformers`; `1536` default for `openai` `text-embedding-3-small`). | `384` |
| `BV_SEMANTIC_EMBEDDER` | Embedding provider for `bv --search` and TUI search: `hash` (offline deterministic FNV-1a keyword feature hashing), `python-sentence-transformers` (local Python subprocess), or `openai` (opt-in HTTP API). | `hash` |
| `BV_SEMANTIC_MODEL` | Model identifier folded into the `hash` embedder's FNV-1a token seed and search index cache filename, or selecting the model for `python-sentence-transformers` (`all-MiniLM-L6-v2`) and `openai` (`text-embedding-3-small`). | (empty) |
| `BV_SEMANTIC_PYTHON` | Python interpreter path used by `BV_SEMANTIC_EMBEDDER=python-sentence-transformers`. | `python3` |
| `BV_SKIP_PHASE2` | Skip all Phase 2 graph metrics (centrality, cycles, critical path, k-core, articulation points, slack) (`1`/`0`). | (disabled) |
| `BV_TEST_MODE` | Any value: test harness mode; suppresses browser opening, terminal capability queries, and the background worker's idle GC tuning. | (unset) |
| `BV_THEME` | Pin the TUI palette: `light` or `dark` (overridden by `--theme`). | (auto-detect) |
| `BV_TUI_AUTOCLOSE_MS` | Quit the TUI automatically after this many milliseconds (for automated tests). | (unset) |
| `BV_UPDATE_USE_TOKEN` | Allow update checks and `--update` to send ambient `GITHUB_TOKEN` / `GH_TOKEN` only to the exact HTTPS origins api.github.com and github.com with `1`/`true`/`yes`/`on`; `0`/`false`/`no`/`off` denies it. Cross-origin redirects receive no token. Nonempty values override `updates.use_token` in user config (case-insensitive, trimmed); invalid values deny token use, and empty values preserve config. | (never sent) |
| `BV_WATCHDOG_INTERVAL_S` | Background worker watchdog interval (seconds). | `10` |
| `BV_WORKER_LOG_LEVEL` | Log level for the background snapshot worker (`none`, `error`, `warn`, `info`, `debug`, `trace`). | `none` |
| `BV_WORKER_METRICS` | Truthy value: the background worker records its own metrics. | (off) |
| `BV_WORKER_TRACE` | Path to a trace file the background worker appends to. | (off) |
| `OPENAI_API_KEY` | Fallback API key for `BV_SEMANTIC_EMBEDDER=openai` when `BV_OPENAI_API_KEY` is unset (never read unless `openai` is selected). | (unset) |
| `SOURCE_DATE_EPOCH` | Unix epoch timestamp (seconds) pinning robot report timestamps and running timeout-raced metrics to deterministic completion. | (unset) |
| `TOON_DEFAULT_FORMAT` | Fallback robot output format (`json` or `toon`) when `--format` and `BV_OUTPUT_FORMAT` are unset. | (unset) |
| `TOON_INDENT` | Indentation width (0–16) passed to TOON encoding. | (default) |
| `TOON_KEY_FOLDING` | Key folding mode passed to TOON encoding. | (default) |
| `TOON_STATS` | Set to `1` to write JSON vs TOON token estimates to stderr (`--stats` sets it). | (off) |

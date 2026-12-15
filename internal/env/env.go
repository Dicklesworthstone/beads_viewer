// Package env provides a centralized registry for all environment variables
// used by beads_viewer (BV_* and BEADS_*).
//
// Every call site in production code must read these variables through this
// package rather than calling raw os.Getenv directly.
package env

import (
	"os"
	"sort"
	"strconv"
	"strings"
)

// Var represents a registered environment variable with documentation and default values.
type Var struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Default     string `json:"default"`
}

// Get returns the value of the environment variable via os.Getenv.
func (v Var) Get() string {
	return os.Getenv(v.Name)
}

// Lookup retrieves the value of the environment variable via os.LookupEnv.
func (v Var) Lookup() (string, bool) {
	return os.LookupEnv(v.Name)
}

// IsSet reports whether the environment variable is present in the environment.
func (v Var) IsSet() bool {
	_, ok := os.LookupEnv(v.Name)
	return ok
}

// Bool reports whether the variable is set to a truthy value ("1", "true", "yes", "on").
func (v Var) Bool() bool {
	val := strings.TrimSpace(strings.ToLower(v.Get()))
	return val == "1" || val == "true" || val == "yes" || val == "on"
}

// Int parses the variable value as an integer. Returns defaultValue if unset or invalid.
func (v Var) Int(defaultValue int) int {
	val := strings.TrimSpace(v.Get())
	if val == "" {
		return defaultValue
	}
	n, err := strconv.Atoi(val)
	if err != nil {
		return defaultValue
	}
	return n
}

// Registered environment variables.
var (
	BeadsDB = register(Var{
		Name:        "BEADS_DB",
		Description: "Path to a beads database file or `.beads` directory. Overrides `BEADS_DIR`; overridden by `--db`.",
		Default:     "(unset)",
	})

	BeadsDir = register(Var{
		Name:        "BEADS_DIR",
		Description: "Custom beads directory path. When set, overrides the default `.beads` directory lookup.",
		Default:     "`.beads` in cwd",
	})

	BackgroundMode = register(Var{
		Name:        "BV_BACKGROUND_MODE",
		Description: "Startup default for the background snapshot worker (`1` on, `0` off). At runtime the TUI promotes itself to the worker after any synchronous reload that takes 1 s or longer; `0` pins synchronous reload and disables that promotion.",
		Default:     "sync at startup, auto-promote after a slow reload",
	})

	BuildHybridWasm = register(Var{
		Name:        "BV_BUILD_HYBRID_WASM",
		Description: "Set to `1` to build the hybrid search WASM scorer during `--export-pages` (requires wasm-pack).",
		Default:     "(skip)",
	})

	CassSearchTimeoutMS = register(Var{
		Name:        "BV_CASS_SEARCH_TIMEOUT_MS",
		Description: "Time budget in milliseconds for `--robot-cass` and the TUI's cass session lookup (`V`), shared by all of its searches. Raise it when cass searches are slow on a large archive or a loaded host.",
		Default:     "`3000`",
	})

	CacheDir = register(Var{
		Name:        "BV_CACHE_DIR",
		Description: "Base directory for the disk caches (`analysis_cache/` and correlation caches live under it).",
		Default:     "`<user cache dir>/bv`",
	})

	DebounceMS = register(Var{
		Name:        "BV_DEBOUNCE_MS",
		Description: "Debounce window (milliseconds) for live reload events in background mode.",
		Default:     "`200`",
	})

	Debug = register(Var{
		Name:        "BV_DEBUG",
		Description: "Any value: write `[BV_DEBUG]` diagnostics to stderr.",
		Default:     "(off)",
	})

	ForcePoll = register(Var{
		Name:        "BV_FORCE_POLL",
		Description: "Alias for `BV_FORCE_POLLING`.",
		Default:     "(auto)",
	})

	ForcePolling = register(Var{
		Name:        "BV_FORCE_POLLING",
		Description: "Force polling-based live reload (useful on NFS/SMB/SSHFS/FUSE or any setup where filesystem events are unreliable) (`1`/`0`).",
		Default:     "(auto)",
	})

	FreshnessStaleS = register(Var{
		Name:        "BV_FRESHNESS_STALE_S",
		Description: "Snapshot staleness critical threshold (seconds).",
		Default:     "`120`",
	})

	FreshnessWarnS = register(Var{
		Name:        "BV_FRESHNESS_WARN_S",
		Description: "Snapshot staleness warning threshold (seconds).",
		Default:     "`30`",
	})

	HeartbeatIntervalS = register(Var{
		Name:        "BV_HEARTBEAT_INTERVAL_S",
		Description: "Background worker heartbeat interval (seconds).",
		Default:     "`5`",
	})

	HybridWasmDir = register(Var{
		Name:        "BV_HYBRID_WASM_DIR",
		Description: "Directory containing pre-built `bv_hybrid_scorer` WASM artifacts (`bv_hybrid_scorer.js` and `bv_hybrid_scorer_bg.wasm`) to bundle during `--export-pages`.",
		Default:     "`.bv/wasm/hybrid`",
	})

	InsightsMapLimit = register(Var{
		Name:        "BV_INSIGHTS_MAP_LIMIT",
		Description: "Positive entry limit for each `--robot-insights` metric map; zero or invalid values use the default.",
		Default:     "`200`",
	})

	MaxLineSizeMB = register(Var{
		Name:        "BV_MAX_LINE_SIZE_MB",
		Description: "Max JSONL line size in MB (lines larger than this are skipped with a warning). Applies to the TUI, the background worker, and robot loads.",
		Default:     "`10`",
	})

	Metrics = register(Var{
		Name:        "BV_METRICS",
		Description: "Set to `0` to disable internal timing metrics collection (`--robot-metrics`).",
		Default:     "(enabled)",
	})

	NoBackgroundQuery = register(Var{
		Name:        "BV_NO_BG_QUERY",
		Description: "Any non-empty value skips bv's Windows Terminal background-color query; the existing terminal-color fallback remains in use. No effect on other platforms.",
		Default:     "(unset)",
	})

	NoBrowser = register(Var{
		Name:        "BV_NO_BROWSER",
		Description: "Any value: never open a browser after exports or deployments.",
		Default:     "(unset)",
	})

	NoCache = register(Var{
		Name:        "BV_NO_CACHE",
		Description: "Set to `1` to bypass the robot analysis and correlation disk caches (`--no-cache` sets it).",
		Default:     "(cache on)",
	})

	NoGitignore = register(Var{
		Name:        "BV_NO_GITIGNORE",
		Description: "Disable automatic ignore-file management for `.bv/` entirely (any non-empty value). See [Automatic `.bv/` ignore handling](#automatic-bv-ignore-handling).",
		Default:     "(enabled)",
	})

	NoSavedConfig = register(Var{
		Name:        "BV_NO_SAVED_CONFIG",
		Description: "Any non-empty value disables saved deployment configuration (`--pages`), user-level saved preferences, and user recipe defaults unless explicitly specified.",
		Default:     "(unset)",
	})

	NoUpdateCheck = register(Var{
		Name:        "BV_NO_UPDATE_CHECK",
		Description: "Skip the TUI's startup release check with `1`/`true`/`yes`/`on`; `0`/`false`/`no`/`off` enables it. Nonempty values override `updates.check` in user config (case-insensitive, trimmed); invalid values skip the check, and empty values preserve config. Explicit `--check-update` / `--update` still work.",
		Default:     "(check on)",
	})

	OutputFormat = register(Var{
		Name:        "BV_OUTPUT_FORMAT",
		Description: "Default robot output format: `json` or `toon` (overridden by `--format`).",
		Default:     "`json`",
	})

	OpenAIAPIKey = register(Var{
		Name:        "OPENAI_API_KEY",
		Description: "Fallback API key for `BV_SEMANTIC_EMBEDDER=openai` when `BV_OPENAI_API_KEY` is unset (never read unless `openai` is selected).",
		Default:     "(unset)",
	})

	Phase2TimeoutS = register(Var{
		Name:        "BV_PHASE2_TIMEOUT_S",
		Description: "Override per-metric Phase 2 timeouts (seconds).",
		Default:     "(size-based)",
	})

	PollInterval = register(Var{
		Name:        "BV_POLL_INTERVAL",
		Description: "Polling interval for fallback/forced-polling file watching (Go duration like `500ms`/`2s` or integer milliseconds).",
		Default:     "`2s`",
	})

	PrettyJSON = register(Var{
		Name:        "BV_PRETTY_JSON",
		Description: "Set to `1` for indented JSON output.",
		Default:     "(compact)",
	})

	Robot = register(Var{
		Name:        "BV_ROBOT",
		Description: "Set to `1` to force robot mode (clean stdout, JSON logs, disk cache on). Every `--robot-*` flag sets it.",
		Default:     "(unset)",
	})

	RobotHistoryTimeoutMS = register(Var{
		Name:        "BV_ROBOT_HISTORY_TIMEOUT_MS",
		Description: "Bound on the git-history prologue of `--robot-triage` in milliseconds; `0` = unbounded.",
		Default:     "`10000`",
	})

	RobotNotReadyLabels = register(Var{
		Name:        "BV_ROBOT_NOT_READY_LABELS",
		Description: "Comma-separated labels marking a bead not-ready; excluded from claimable `--robot-next`/`--robot-triage`/`--robot-plan`/TUI top picks (`--robot-not-ready-labels` overrides).",
		Default:     "(none)",
	})

	SearchMode = register(Var{
		Name:        "BV_SEARCH_MODE",
		Description: "Default search mode: `text` or `hybrid` (`--search-mode` overrides).",
		Default:     "`text`",
	})

	SearchPreset = register(Var{
		Name:        "BV_SEARCH_PRESET",
		Description: "Default hybrid preset: `default`, `bug-hunting`, `sprint-planning`, `impact-first`, `text-only`; setting one implies hybrid mode.",
		Default:     "`default`",
	})

	SearchWeights = register(Var{
		Name:        "BV_SEARCH_WEIGHTS",
		Description: "JSON weight map for hybrid search; overrides the preset.",
		Default:     "(preset)",
	})

	SemanticAllowNetwork = register(Var{
		Name:        "BV_SEMANTIC_ALLOW_NETWORK",
		Description: "Explicitly opt in (`1`/`true`) to outbound network requests for semantic search providers (`openai` API calls or non-cached `python-sentence-transformers` model downloads).",
		Default:     "`0` (offline)",
	})

	SemanticDim = register(Var{
		Name:        "BV_SEMANTIC_DIM",
		Description: "Embedding dimension for semantic search (`384` default for `hash` and `python-sentence-transformers`; `1536` default for `openai` `text-embedding-3-small`).",
		Default:     "`384`",
	})

	SemanticEmbedder = register(Var{
		Name:        "BV_SEMANTIC_EMBEDDER",
		Description: "Embedding provider for `bv --search` and TUI search: `hash` (offline deterministic FNV-1a keyword feature hashing), `python-sentence-transformers` (local Python subprocess), or `openai` (opt-in HTTP API).",
		Default:     "`hash`",
	})

	SemanticModel = register(Var{
		Name:        "BV_SEMANTIC_MODEL",
		Description: "Model identifier folded into the `hash` embedder's FNV-1a token seed and search index cache filename, or selecting the model for `python-sentence-transformers` (`all-MiniLM-L6-v2`) and `openai` (`text-embedding-3-small`).",
		Default:     "(empty)",
	})

	SemanticOpenAIAPIKey = register(Var{
		Name:        "BV_OPENAI_API_KEY",
		Description: "API key for `BV_SEMANTIC_EMBEDDER=openai` (overrides `OPENAI_API_KEY`; never read unless `openai` is selected).",
		Default:     "(unset)",
	})

	SemanticOpenAIBaseURL = register(Var{
		Name:        "BV_OPENAI_BASE_URL",
		Description: "Base URL for `BV_SEMANTIC_EMBEDDER=openai` (OpenAI-compatible `/embeddings` endpoint).",
		Default:     "`https://api.openai.com/v1`",
	})

	SemanticPython = register(Var{
		Name:        "BV_SEMANTIC_PYTHON",
		Description: "Python interpreter path used by `BV_SEMANTIC_EMBEDDER=python-sentence-transformers`.",
		Default:     "`python3`",
	})

	SkipPhase2 = register(Var{
		Name:        "BV_SKIP_PHASE2",
		Description: "Skip all Phase 2 graph metrics (centrality, cycles, critical path, k-core, articulation points, slack) (`1`/`0`).",
		Default:     "(disabled)",
	})

	SourceDateEpoch = register(Var{
		Name:        "SOURCE_DATE_EPOCH",
		Description: "Unix epoch timestamp (seconds) pinning robot report timestamps and running timeout-raced metrics to deterministic completion.",
		Default:     "(unset)",
	})

	TestMode = register(Var{
		Name:        "BV_TEST_MODE",
		Description: "Any value: test harness mode; suppresses browser opening, terminal capability queries, and the background worker's idle GC tuning.",
		Default:     "(unset)",
	})

	Theme = register(Var{
		Name:        "BV_THEME",
		Description: "Pin the TUI palette: `light` or `dark` (overridden by `--theme`).",
		Default:     "(auto-detect)",
	})

	ToonDefaultFormat = register(Var{
		Name:        "TOON_DEFAULT_FORMAT",
		Description: "Fallback robot output format (`json` or `toon`) when `--format` and `BV_OUTPUT_FORMAT` are unset.",
		Default:     "(unset)",
	})

	ToonIndent = register(Var{
		Name:        "TOON_INDENT",
		Description: "Indentation width (0–16) passed to TOON encoding.",
		Default:     "(default)",
	})

	ToonKeyFolding = register(Var{
		Name:        "TOON_KEY_FOLDING",
		Description: "Key folding mode passed to TOON encoding.",
		Default:     "(default)",
	})

	ToonStats = register(Var{
		Name:        "TOON_STATS",
		Description: "Set to `1` to write JSON vs TOON token estimates to stderr (`--stats` sets it).",
		Default:     "(off)",
	})

	TUIAutocloseMS = register(Var{
		Name:        "BV_TUI_AUTOCLOSE_MS",
		Description: "Quit the TUI automatically after this many milliseconds (for automated tests).",
		Default:     "(unset)",
	})

	UpdateUseToken = register(Var{
		Name:        "BV_UPDATE_USE_TOKEN",
		Description: "Allow update checks and `--update` to send ambient `GITHUB_TOKEN` / `GH_TOKEN` only to the exact HTTPS origins api.github.com and github.com with `1`/`true`/`yes`/`on`; `0`/`false`/`no`/`off` denies it. Cross-origin redirects receive no token. Nonempty values override `updates.use_token` in user config (case-insensitive, trimmed); invalid values deny token use, and empty values preserve config.",
		Default:     "(never sent)",
	})

	WatchdogIntervalS = register(Var{
		Name:        "BV_WATCHDOG_INTERVAL_S",
		Description: "Background worker watchdog interval (seconds).",
		Default:     "`10`",
	})

	WorkerLogLevel = register(Var{
		Name:        "BV_WORKER_LOG_LEVEL",
		Description: "Log level for the background snapshot worker (`none`, `error`, `warn`, `info`, `debug`, `trace`).",
		Default:     "`none`",
	})

	WorkerMetrics = register(Var{
		Name:        "BV_WORKER_METRICS",
		Description: "Truthy value: the background worker records its own metrics.",
		Default:     "(off)",
	})

	WorkerTrace = register(Var{
		Name:        "BV_WORKER_TRACE",
		Description: "Path to a trace file the background worker appends to.",
		Default:     "(off)",
	})
)

var (
	registry = make(map[string]Var)
	allVars  []Var
)

func register(v Var) Var {
	registry[v.Name] = v
	allVars = append(allVars, v)
	return v
}

// Get returns the environment variable value by name.
func Get(name string) string {
	if v, ok := registry[name]; ok {
		return v.Get()
	}
	return os.Getenv(name)
}

// Lookup retrieves the environment variable value and presence by name.
func Lookup(name string) (string, bool) {
	if v, ok := registry[name]; ok {
		return v.Lookup()
	}
	return os.LookupEnv(name)
}

// Find looks up a Var definition by name.
func Find(name string) (Var, bool) {
	v, ok := registry[name]
	return v, ok
}

// All returns all registered environment variables sorted by name.
func All() []Var {
	out := make([]Var, len(allVars))
	copy(out, allVars)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

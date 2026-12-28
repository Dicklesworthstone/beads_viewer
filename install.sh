#!/usr/bin/env bash
set -euo pipefail

REPO_OWNER="Dicklesworthstone"
REPO_NAME="beads_viewer"
BIN_NAME="bv"
MIN_GO_VERSION="1.26.11"

TMP_DIRS=()

cleanup_tmp_dirs() {
    local dir
    # Use ${array[@]+"${array[@]}"} pattern to avoid unbound variable error
    # when TMP_DIRS is empty with set -u enabled
    for dir in ${TMP_DIRS[@]+"${TMP_DIRS[@]}"}; do
        [ -n "$dir" ] && rm -rf "$dir"
    done
}

make_tmp_dir() {
    local dir
    dir=$(mktemp -d)
    TMP_DIRS+=("$dir")
    printf '%s\n' "$dir"
}

trap cleanup_tmp_dirs EXIT

default_install_dir() {
    if [ -n "${INSTALL_DIR:-}" ]; then
        echo "$INSTALL_DIR"
        return
    fi

    # Prefer user-local bin directory to avoid requiring root privileges
    local user_local_bin="${HOME}/.local/bin"
    if [ -d "$user_local_bin" ] && [ -w "$user_local_bin" ]; then
        echo "$user_local_bin"
        return
    fi

    # Try writable Homebrew/standard prefixes on macOS
    for dir in /usr/local/bin /opt/homebrew/bin /opt/local/bin; do
        if [ -d "$dir" ] && [ -w "$dir" ]; then
            echo "$dir"
            return
        fi
    done

    # Fall back to the first writable absolute entry in PATH
    IFS=: read -r -a path_entries <<<"${PATH:-}"
    for dir in "${path_entries[@]}"; do
        if [[ "$dir" == /* ]] && [ -d "$dir" ] && [ -w "$dir" ]; then
            echo "$dir"
            return
        fi
    done

    # Last resort: use ~/.local/bin (will be created if needed)
    # This avoids requiring root privileges by default
    echo "$user_local_bin"
}

is_dir_in_path() {
    local dir="$1"
    case ":${PATH}:" in
        *":${dir}:"*) return 0 ;;
        *) return 1 ;;
    esac
}

check_path_and_warn() {
    local dir="$1"
    if ! is_dir_in_path "$dir"; then
        print_warn "$dir is not in your PATH"
        echo ""
        echo "To add it, add this line to your shell profile (~/.bashrc, ~/.zshrc, etc.):"
        echo ""
        echo "  export PATH=\"$dir:\$PATH\""
        echo ""
    fi
}

INSTALL_DIR="$(default_install_dir)"
TARGET_VERSION="${BV_VERSION:-}"
FROM_SOURCE="${BV_FROM_SOURCE:-0}"

normalize_release_tag() {
    local raw="$1"
    if [ -z "$raw" ]; then
        return 1
    fi
    if [[ "$raw" =~ ^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]]; then
        raw="v${raw}"
    fi
    if [[ ! "$raw" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]]; then
        print_error "Invalid release version '$1' (expected tag like v0.26.1)" >&2
        return 1
    fi
    printf '%s\n' "$raw"
}

usage() {
    cat <<EOF
Usage: install.sh [options]

Options:
  --version <tag>   Install a specific release tag (e.g. v0.26.1)
  --from-source     Skip pre-built release binaries and build from source
  -h, --help        Show this help message

Environment:
  INSTALL_DIR       Target directory for installed binary (default: auto-detected)
  BV_VERSION        Same as --version <tag>
  BV_SOURCE_REF     Optional git commit/tag to pin when building --from-source
  BV_FROM_SOURCE    Set to 1 to force building from source
EOF
}

parse_args() {
    while [ "$#" -gt 0 ]; do
        case "$1" in
            --version)
                if [ "$#" -lt 2 ] || [ -z "${2:-}" ]; then
                    print_error "--version requires a release tag argument (e.g. --version v0.26.0)" >&2
                    return 2
                fi
                TARGET_VERSION=$(normalize_release_tag "$2") || return 2
                shift 2
                ;;
            --version=*)
                TARGET_VERSION=$(normalize_release_tag "${1#--version=}") || return 2
                shift
                ;;
            --from-source)
                FROM_SOURCE=1
                shift
                ;;
            -h|--help)
                usage
                exit 0
                ;;
            *)
                print_error "Unknown option: $1" >&2
                usage >&2
                return 2
                ;;
        esac
    done
    if [ -n "$TARGET_VERSION" ]; then
        TARGET_VERSION=$(normalize_release_tag "$TARGET_VERSION") || return 2
    fi
    return 0
}

print_info() { printf "\033[1;34m==>\033[0m %s\n" "$1"; }
print_success() { printf "\033[1;32m==>\033[0m %s\n" "$1"; }
print_error() { printf "\033[1;31m==>\033[0m %s\n" "$1"; }
print_warn() { printf "\033[1;33m==>\033[0m %s\n" "$1"; }

detect_platform() {
    local os arch

    os="$(uname -s | tr '[:upper:]' '[:lower:]')"
    arch="$(uname -m)"

    case "$os" in
        linux) os="linux" ;;
        darwin) os="darwin" ;;
        mingw*|msys*|cygwin*) os="windows" ;;
        *) print_error "Unsupported OS: $os"; return 1 ;;
    esac

    case "$arch" in
        x86_64|amd64) arch="amd64" ;;
        arm64|aarch64) arch="arm64" ;;
        *) print_error "Unsupported architecture: $arch"; return 1 ;;
    esac

    echo "${os}_${arch}"
}

github_api_get() {
    local url="$1"
    local auth_token="${GITHUB_TOKEN:-${GH_TOKEN:-}}"
    auth_token="$(printf '%s' "$auth_token" | tr -d '[:space:]')"

    if command -v curl >/dev/null 2>&1; then
        if [ -n "$auth_token" ]; then
            if printf 'header = "Authorization: Bearer %s"\n' "$auth_token" | curl -fsSL -K - "$url" 2>/dev/null; then
                return 0
            fi
        fi
        curl -fsSL "$url" 2>/dev/null || return 1
    elif command -v wget >/dev/null 2>&1; then
        if [ -n "$auth_token" ]; then
            if wget -qO- --header="Authorization: Bearer $auth_token" "$url" 2>/dev/null; then
                return 0
            fi
        fi
        wget -qO- "$url" 2>/dev/null || return 1
    else
        return 1
    fi
}

# latest_release_from_website prints the newest release in the API's format, but
# without the API, which refuses an address after 60 anonymous requests an hour.
# The website redirects to the release's tag, and the release's checksums.txt,
# which the install requires anyway, names its archives.
latest_release_from_website() {
    local repo_url="https://github.com/${REPO_OWNER}/${REPO_NAME}"
    local release_url tag checksums name assets=""

    command -v curl >/dev/null 2>&1 || return 1
    release_url=$(curl -fsSL -o /dev/null -w '%{url_effective}' "$repo_url/releases/latest" 2>/dev/null) || return 1
    tag="${release_url##*/releases/tag/}"
    [[ "$tag" =~ ^v[0-9][0-9A-Za-z.-]*$ ]] || return 1
    checksums=$(curl -fsSL "$repo_url/releases/download/$tag/checksums.txt" 2>/dev/null) || return 1
    while read -r _ name; do
        name="${name#\*}"
        [[ "$name" =~ ^[0-9A-Za-z._-]+$ ]] || continue
        assets+="${assets:+,}{\"name\":\"$name\",\"browser_download_url\":\"$repo_url/releases/download/$tag/$name\"}"
    done <<< "$checksums"
    [ -n "$assets" ] || return 1
    printf '{"tag_name":"%s","assets":[%s]}\n' "$tag" "$assets"
}

get_latest_release() {
    github_api_get "https://api.github.com/repos/${REPO_OWNER}/${REPO_NAME}/releases/latest" \
        || latest_release_from_website
}

get_release_by_tag() {
    local tag="$1"
    github_api_get "https://api.github.com/repos/${REPO_OWNER}/${REPO_NAME}/releases/tags/${tag}"
}

download_file() {
    local url="$1"
    local dest="$2"

    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$url" -o "$dest" || return 1
    elif command -v wget >/dev/null 2>&1; then
        wget -q "$url" -O "$dest" || return 1
    else
        return 1
    fi
}

ensure_install_dir() {
    local dir="$1"

    if [ -d "$dir" ]; then
        return 0
    fi

    if mkdir -p "$dir" 2>/dev/null; then
        return 0
    fi

    print_info "Creating $dir requires sudo..."
    sudo mkdir -p "$dir"
}

PYTHON_CMD=""
JSON_TOOL=""

# ensure_json_tool picks the parser for GitHub/go.dev release metadata:
# python3 (or a python that is Python 3) first, jq otherwise. Either one is
# enough; the jq paths below mirror the Python ones exactly.
ensure_json_tool() {
    if [ -n "$JSON_TOOL" ]; then
        return 0
    fi

    local candidate
    for candidate in python3 python; do
        if command -v "$candidate" >/dev/null 2>&1 \
            && "$candidate" -c 'import sys; sys.exit(0 if sys.version_info[0] >= 3 else 1)' >/dev/null 2>&1; then
            PYTHON_CMD="$(command -v "$candidate")"
            JSON_TOOL="python"
            return 0
        fi
    done

    if command -v jq >/dev/null 2>&1; then
        JSON_TOOL="jq"
        return 0
    fi

    print_error "python3 or jq is required to parse GitHub release metadata." >&2
    print_error "Install either one (e.g. 'brew install jq', 'sudo apt install jq', or 'xcode-select --install' for python3) and re-run." >&2
    return 1
}

# fetch_latest_go_pkg prints three lines for the latest stable Go release's
# macOS .pkg for this machine's architecture: version, download URL, SHA-256.
# go.dev's JSON has no URL field; files are served from https://go.dev/dl/<filename>.
fetch_latest_go_pkg() {
    ensure_json_tool || return 1

    local arch
    arch="$(uname -m)"
    case "$arch" in
        arm64|aarch64) arch="arm64" ;;
        x86_64|amd64) arch="amd64" ;;
        *) print_error "Unsupported macOS architecture for Go install: $arch" >&2; return 1 ;;
    esac

    local releases=""
    if command -v curl >/dev/null 2>&1; then
        releases=$(curl -fsSL "https://go.dev/dl/?mode=json") || releases=""
    elif command -v wget >/dev/null 2>&1; then
        releases=$(wget -qO- "https://go.dev/dl/?mode=json") || releases=""
    fi
    if [ -z "$releases" ]; then
        print_error "Failed to fetch Go releases from go.dev" >&2
        return 1
    fi

    if [ "$JSON_TOOL" = "jq" ]; then
        printf '%s' "$releases" | jq -re --arg arch "$arch" '
            (map(select(.stable == true)) | .[0]) as $rel
            | if $rel == null then empty else
                ([($rel.files // [])[]
                  | select(.os == "darwin" and .arch == $arch and ((.filename // "") | endswith(".pkg")))][0]) as $pkg
                | if $pkg == null or ($pkg.sha256 // "") == "" then empty
                  else ($rel.version // ""), ("https://go.dev/dl/" + $pkg.filename), $pkg.sha256 end
              end'
        return
    fi

    GO_RELEASES_JSON="$releases" "$PYTHON_CMD" - "$arch" <<'PY'
import json
import os
import sys


def main() -> int:
    arch = sys.argv[1]
    try:
        data = json.loads(os.environ.get("GO_RELEASES_JSON", ""))
    except Exception as exc:
        sys.stderr.write(f"Failed to parse Go releases: {exc}\n")
        return 1

    release = next((r for r in data if r.get("stable")), None)
    if not release:
        return 1

    version = release.get("version") or ""
    files = release.get("files") or []
    pkg = next(
        (f for f in files if f.get("os") == "darwin" and f.get("arch") == arch and (f.get("filename") or "").endswith(".pkg")),
        None,
    )

    if not pkg or not pkg.get("sha256"):
        return 1

    print(version)
    print("https://go.dev/dl/" + pkg["filename"])
    print(pkg["sha256"])
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
PY
}

install_go_from_pkg() {
    local version="" url="" expected_sha="" actual_sha="" tmpdir pkg_path

    # fetch_latest_go_pkg prints version, URL and SHA-256 on separate lines.
    { read -r version; read -r url; read -r expected_sha; } < <(fetch_latest_go_pkg) || true

    if [ -z "$version" ] || [ -z "$url" ] || [ -z "$expected_sha" ]; then
        return 1
    fi

    print_info "Downloading Go $version (.pkg)..."
    tmpdir=$(mktemp -d)
    pkg_path="$tmpdir/go.pkg"

    if ! download_file "$url" "$pkg_path"; then
        print_error "Failed to download Go installer from $url"
        rm -rf "$tmpdir"
        return 1
    fi

    # The .pkg is installed with sudo: refuse it unless it matches go.dev's checksum.
    if command -v shasum >/dev/null 2>&1; then
        actual_sha=$(shasum -a 256 "$pkg_path" | awk '{print $1}')
    elif command -v sha256sum >/dev/null 2>&1; then
        actual_sha=$(sha256sum "$pkg_path" | awk '{print $1}')
    fi
    if [ -z "$actual_sha" ] || [ "$actual_sha" != "$expected_sha" ]; then
        print_error "Go installer checksum mismatch (expected $expected_sha, got ${actual_sha:-none}); not installing"
        rm -rf "$tmpdir"
        return 1
    fi

    print_info "Installing Go $version (requires sudo)..."
    if sudo installer -pkg "$pkg_path" -target / >/dev/null; then
        print_success "Installed Go $version"
        rm -rf "$tmpdir"
        return 0
    fi

    print_error "Go installer failed"
    rm -rf "$tmpdir"
    return 1
}

version_ge() {
    local i ver1 ver2
    IFS=. read -r -a ver1 <<< "$1"
    IFS=. read -r -a ver2 <<< "$2"
    for ((i=0; i<${#ver1[@]} || i<${#ver2[@]}; i++)); do
        local v1=${ver1[i]:-0}
        local v2=${ver2[i]:-0}
        if ((10#$v1 > 10#$v2)); then return 0; fi
        if ((10#$v1 < 10#$v2)); then return 1; fi
    done
    return 0
}

# select_release_asset reads one release object on stdin and prints three
# lines: tag name, download URL, asset name. Fails when no asset matches.
select_release_asset() {
    local platform="$1"
    ensure_json_tool || return 1

    local release_json
    release_json=$(cat) || return 1

    if [ "$JSON_TOOL" = "jq" ]; then
        local ext=".tar.gz" parsed
        case "$platform" in
            windows_*) ext=".zip" ;;
        esac
        parsed=$(printf '%s' "$release_json" | jq -r --arg platform "$platform" --arg ext "$ext" '
            [(.assets // [])[]
             | {name: (.name // ""), url: (.browser_download_url // "")}
             | select(.url != "" and (.name | endswith($ext)))] as $candidates
            | ([$candidates[] | select(.name | contains($platform))][0]
               // [$candidates[] | select(.name | gsub("_"; "") | contains($platform | gsub("_"; "")))][0]
               // {name: "", url: ""}) as $pick
            | (.tag_name // ""), $pick.url, $pick.name') || {
            print_error "Failed to parse release JSON" >&2
            return 1
        }
        local tag="" url="" name=""
        { read -r tag; read -r url; read -r name; } <<< "$parsed" || true
        printf '%s\n%s\n%s\n' "$tag" "$url" "$name"
        [ -n "$url" ]
        return
    fi

    BV_RELEASE_JSON="$release_json" "$PYTHON_CMD" - "$platform" "$BIN_NAME" <<'PY'
import json
import os
import sys


def pick_asset(data, platform, bin_name):
    ext = ".zip" if platform.startswith("windows_") else ".tar.gz"
    assets = data.get("assets") or []

    # Prefer exact platform match with expected ext
    for asset in assets:
        name = asset.get("name") or ""
        if platform in name and name.endswith(ext):
            url = asset.get("browser_download_url") or ""
            if url:
                return name, url

    # Fallback: any asset that contains platform and correct ext
    for asset in assets:
        name = asset.get("name") or ""
        url = asset.get("browser_download_url") or ""
        if platform.replace("_", "") in name.replace("_", "") and name.endswith(ext) and url:
            return name, url

    return None, None


def main():
    if len(sys.argv) < 3:
        return 1
    platform = sys.argv[1]
    bin_name = sys.argv[2]
    release_json = os.environ.get("BV_RELEASE_JSON", "")
    if not release_json:
        sys.stderr.write("Missing release metadata\n")
        return 1
    try:
        data = json.loads(release_json)
    except Exception as exc:
        sys.stderr.write(f"Failed to parse release JSON: {exc}\n")
        return 1

    version = data.get("tag_name") or ""
    name, url = pick_asset(data, platform, bin_name)

    print(version)
    print(url or "")
    print(name or "")

    return 0 if url else 1


if __name__ == "__main__":
    raise SystemExit(main())
PY
}

is_tty() {
    [ -t 0 ] && [ -t 1 ]
}

has_controlling_tty() {
    [ -t 2 ] && ( : </dev/tty >/dev/tty ) 2>/dev/null
}

# Select the checkout's exact compiler, with a security floor for older tags.
# GOTOOLCHAIN is scoped to the build, so neither a user's `local` setting nor
# a newer but vulnerable launcher can silently substitute a different version.
source_toolchain() {
    local module_file="$1" toolchain version
    if ! toolchain=$(awk '$1 == "go" { version = "go" $2 } $1 == "toolchain" { toolchain = $2 } END { print toolchain ? toolchain : version }' "$module_file"); then
        print_error "Cannot read the source Go toolchain" >&2
        return 1
    fi
    if [[ ! "$toolchain" =~ ^go[0-9]+\.[0-9]+(\.[0-9]+)?$ ]]; then
        print_error "Source does not declare a stable Go version: $toolchain" >&2
        return 1
    fi
    version="${toolchain#go}"
    if [[ "$version" =~ ^[0-9]+\.[0-9]+$ ]]; then
        version="$version.0"
    fi
    if ! version_ge "$version" "$MIN_GO_VERSION"; then
        version="$MIN_GO_VERSION"
    elif [[ "$version" == 1.27.* ]] && ! version_ge "$version" "1.27.4"; then
        # GO-2026-6809 and GO-2026-6859 also affect Go 1.27.0 through 1.27.3.
        version="1.27.4"
    fi
    printf 'go%s\n' "$version"
}

resolve_go_bin() {
    local min_version="$MIN_GO_VERSION" candidate ver dir go_kind=""
    go_kind="$(type -t go 2>/dev/null || true)"
    if [ "$go_kind" = "function" ]; then
        ver=$(GOTOOLCHAIN=local go version 2>/dev/null | awk '{print $3}' | sed 's/^go//')
        if [ -n "$ver" ] && version_ge "$ver" "$min_version"; then
            printf 'go\n'
            return 0
        fi
        return 1
    fi
    local -a candidates=() path_dirs=() fallback_bins=()
    IFS=':' read -r -a path_dirs <<< "${PATH:-}"
    for dir in "${path_dirs[@]}"; do
        [ -n "$dir" ] && candidates+=("$dir/go")
    done
    local fallback_spec="${BV_GO_FALLBACK_BINS-/opt/homebrew/bin/go:/usr/local/bin/go:/usr/local/go/bin/go}"
    if [ -n "$fallback_spec" ]; then
        IFS=':' read -r -a fallback_bins <<< "$fallback_spec"
        for candidate in "${fallback_bins[@]}"; do
            [ -n "$candidate" ] && candidates+=("$candidate")
        done
    fi
    for candidate in "${candidates[@]}"; do
        if [ -x "$candidate" ] && [ ! -d "$candidate" ]; then
            ver=$(GOTOOLCHAIN=local "$candidate" version 2>/dev/null | awk '{print $3}' | sed 's/^go//')
            if [ -n "$ver" ] && version_ge "$ver" "$min_version"; then
                printf '%s\n' "$candidate"
                return 0
            fi
        fi
    done
    return 1
}

verify_source_toolchain() {
    local binary="$1" expected="$2" go_cmd="${3:-go}" built_go go_path="$PATH"
    case "$go_cmd" in
        */*) go_path="$(dirname "$go_cmd"):$PATH" ;;
    esac
    if ! built_go=$(PATH="$go_path" GOTOOLCHAIN=local go version -m "$binary" 2>/dev/null | awk 'NR == 1 { print $NF }'); then
        print_error "Cannot read the built executable's Go version; existing installation was not changed" >&2
        return 1
    fi
    if [ "$built_go" != "$expected" ]; then
        print_error "Built executable uses ${built_go:-an unknown Go version}, expected $expected; existing installation was not changed" >&2
        return 1
    fi
    print_info "Built with $built_go"
}

ensure_go() {
    local min_version="$MIN_GO_VERSION"
    local go_version="" resolved_go=""

    if resolved_go=$(resolve_go_bin); then
        go_version=$(GOTOOLCHAIN=local "$resolved_go" version 2>/dev/null | awk '{print $3}' | sed 's/^go//')
        if [ -n "$go_version" ] && version_ge "$go_version" "$min_version"; then
            printf '%s' "$go_version"
            return 0
        fi
    fi

    if command -v go >/dev/null 2>&1; then
        go_version=$(GOTOOLCHAIN=local go version 2>/dev/null | awk '{print $3}' | sed 's/^go//')
        if version_ge "$go_version" "$min_version"; then
            printf '%s' "$go_version"
            return 0
        fi
        print_warn "Go $min_version or later is required. Found: go$go_version" >&2
    else
        print_warn "Go is not installed." >&2
    fi

    # Try to install/upgrade via Homebrew on macOS. Note: ensure_go is invoked via
    # command substitution go_version=$(ensure_go), so all diagnostics, prompts,
    # and package-manager output must go to stderr (>&2) to keep stdout pure.
    if command -v brew >/dev/null 2>&1; then
        if has_controlling_tty; then
            printf "Install/upgrade Go via Homebrew now? [Y/n] " >&2
            if ! read -r reply < /dev/tty; then
                return 1
            fi
            if [[ "$reply" =~ ^[Nn] ]]; then
                return 1
            fi
        else
            print_info "Attempting non-interactive install of Go via Homebrew..." >&2
        fi

        if brew install go </dev/null >&2 || brew upgrade go </dev/null >&2; then
            if resolved_go=$(resolve_go_bin); then
                go_version=$("$resolved_go" version 2>/dev/null | awk '{print $3}' | sed 's/^go//')
            else
                go_version=$(go version 2>/dev/null | awk '{print $3}' | sed 's/^go//')
            fi
            if [ -n "$go_version" ] && version_ge "$go_version" "$min_version"; then
                print_success "Installed Go $go_version via Homebrew" >&2
                printf '%s' "$go_version"
                return 0
            fi
        else
            print_error "Homebrew installation of Go failed." >&2
        fi
    else
        print_warn "Homebrew not found." >&2
    fi

    # Fallback: download official macOS pkg directly
    if [ "$(uname -s)" = "Darwin" ]; then
        if has_controlling_tty; then
            printf "Download and install the latest Go from go.dev now? [Y/n] " >&2
            if ! read -r reply < /dev/tty; then
                return 1
            fi
            if [[ "$reply" =~ ^[Nn] ]]; then
                return 1
            fi
        else
            print_info "Attempting non-interactive Go install via official pkg..." >&2
        fi

        if install_go_from_pkg </dev/null >&2; then
            if resolved_go=$(resolve_go_bin); then
                go_version=$("$resolved_go" version 2>/dev/null | awk '{print $3}' | sed 's/^go//')
                if [ -n "$go_version" ] && version_ge "$go_version" "$min_version"; then
                    print_success "Detected Go $go_version after pkg install" >&2
                    printf '%s' "$go_version"
                    return 0
                fi
            fi
        fi
    fi

    return 1
}

try_binary_install() {
    local platform="$1"
    local tmp_dir

    print_info "Checking for pre-built binary..."

    # Release metadata is parsed with python3 or jq; without either we cannot
    # pick a release asset.
    if ! ensure_json_tool; then
        print_warn "Skipping the pre-built binary: neither python3 nor jq is installed."
        return 1
    fi

    # Get release info (pinned tag when --version/BV_VERSION is set, else latest)
    local release_json
    if [ -n "$TARGET_VERSION" ]; then
        if ! release_json=$(get_release_by_tag "$TARGET_VERSION"); then
            print_error "Could not fetch release metadata for $TARGET_VERSION from GitHub; pass --from-source to build tag from source"
            exit 1
        fi
    else
        release_json=$(get_latest_release) || return 1
    fi

    local parsed version download_url asset_name
    parsed=$(printf '%s' "$release_json" | select_release_asset "$platform") || true

    version=$(printf '%s' "$parsed" | sed -n '1p')
    download_url=$(printf '%s' "$parsed" | sed -n '2p')
    asset_name=$(printf '%s' "$parsed" | sed -n '3p')

    if [ -n "$TARGET_VERSION" ] && [ -n "$version" ] && [ "${version#v}" != "${TARGET_VERSION#v}" ]; then
        print_error "Release metadata reported tag $version, expected $TARGET_VERSION; refusing install"
        exit 1
    fi

    if [ -z "$download_url" ]; then
        print_warn "No pre-built binary found for $platform"
        return 1
    fi

    if [ -z "$version" ]; then
        version="unknown"
    fi

    print_info "Latest release: $version"
    if [ -n "$asset_name" ]; then
        print_info "Selected asset: $asset_name"
    fi

    print_info "Downloading $download_url..."

    tmp_dir=$(make_tmp_dir)

    local ext=".tar.gz"
    if [[ "$download_url" == *.zip ]]; then
        ext=".zip"
    fi

    local archive_path="$tmp_dir/archive${ext}"

    if ! download_file "$download_url" "$archive_path"; then
        print_warn "Download failed"
        return 1
    fi

    # Verify the archive against the release's published checksums.txt
    # (produced by goreleaser). Fail closed: no checksum, no install.
    if [ -z "$asset_name" ]; then
        asset_name="${download_url##*/}"
    fi
    local checksums_url="${download_url%/*}/checksums.txt"
    local checksums_path="$tmp_dir/checksums.txt"
    # Note: these paths exit (not return) so a verification failure can never
    # silently fall back to the unverified build-from-main path.
    if ! download_file "$checksums_url" "$checksums_path"; then
        print_error "Could not download checksums.txt from the release; refusing unverified install"
        exit 1
    fi
    local expected_sha actual_sha
    expected_sha=$(awk -v n="$asset_name" '$2 == n || $2 == ("*" n) {print $1; exit}' "$checksums_path")
    if [ -z "$expected_sha" ]; then
        print_error "checksums.txt does not list $asset_name; refusing to install"
        exit 1
    fi
    if command -v sha256sum >/dev/null 2>&1; then
        actual_sha=$(sha256sum "$archive_path" | awk '{print $1}')
    elif command -v shasum >/dev/null 2>&1; then
        actual_sha=$(shasum -a 256 "$archive_path" | awk '{print $1}')
    else
        print_error "No SHA-256 tool (sha256sum/shasum) available; refusing unverified install"
        exit 1
    fi
    if [ "$expected_sha" != "$actual_sha" ]; then
        print_error "SHA-256 mismatch for $asset_name: expected $expected_sha, got $actual_sha"
        exit 1
    fi
    print_info "SHA-256 verified against release checksums.txt"

    # Extract the binary
    print_info "Extracting..."

    if [[ "$ext" == ".zip" ]]; then
        if command -v unzip >/dev/null 2>&1; then
            if ! unzip -q "$archive_path" -d "$tmp_dir"; then
                print_error "Release archive could not be extracted; existing installation was not changed"
                exit 1
            fi
        else
            print_warn "unzip not found"
            return 1
        fi
    else
        if ! tar -xzf "$archive_path" -C "$tmp_dir"; then
            print_error "Release archive could not be extracted; existing installation was not changed"
            exit 1
        fi
    fi

    # Find the binary in extracted contents
    local binary_path
    binary_path=$(find "$tmp_dir" -type f -name "$BIN_NAME" -perm -111 2>/dev/null | head -1)

    if [ -z "$binary_path" ]; then
        # Try without executable check (for freshly extracted files)
        binary_path=$(find "$tmp_dir" -type f -name "$BIN_NAME" 2>/dev/null | head -1)
    fi

    if [ -z "$binary_path" ] && [[ "$platform" == windows_* ]]; then
        binary_path=$(find "$tmp_dir" -type f -name "${BIN_NAME}.exe" 2>/dev/null | head -1)
    fi

    if [ -z "$binary_path" ]; then
        print_error "Binary not found in release archive; existing installation was not changed"
        exit 1
    fi

    chmod +x "$binary_path"

    # A valid archive checksum does not prove it contains the requested release.
    # Verify before replacing a working installation, and never fall back to a
    # source build after an identity failure.
    local reported reported_version
    if ! reported=$(unset BV_ROBOT BV_OUTPUT_FORMAT TOON_DEFAULT_FORMAT; "$binary_path" --version 2>&1); then
        print_error "Downloaded binary could not report its version: $reported"
        exit 1
    fi
    if [[ "$reported" =~ ^bv[[:space:]]+(v?[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?)$ ]]; then
        reported_version="${BASH_REMATCH[1]}"
    else
        print_error "Unexpected --version output from downloaded binary: $reported"
        exit 1
    fi
    if [ "${reported_version#v}" != "${version#v}" ]; then
        print_error "Downloaded binary reports $reported_version, expected $version; existing installation was not changed"
        exit 1
    fi

    # Install to destination
    ensure_install_dir "$INSTALL_DIR"
    local dest_name="$BIN_NAME"
    if [[ "$platform" == windows_* ]]; then
        dest_name="${BIN_NAME}.exe"
    fi
    local dest_path="$INSTALL_DIR/$dest_name"

    if [ -w "$INSTALL_DIR" ]; then
        mv "$binary_path" "$dest_path"
    else
        print_info "Installing to $INSTALL_DIR requires sudo..."
        sudo mv "$binary_path" "$dest_path"
    fi

    print_success "Installed $BIN_NAME $version to $dest_path"
    return 0
}

try_go_install() {
    print_info "Attempting to build from source with go build..."

    local go_version go_bin go_dir
    if ! go_version=$(ensure_go); then
        print_error "Go $MIN_GO_VERSION or later is required for building from source."
        exit 1
    fi
    if ! go_bin=$(resolve_go_bin); then
        go_bin=$(command -v go || true)
    fi
    if [ -z "$go_bin" ]; then
        print_error "Go $MIN_GO_VERSION or later was not found on PATH after setup."
        exit 1
    fi
    case "$go_bin" in
        /*)
            go_dir=$(dirname "$go_bin")
            export PATH="$go_dir:$PATH"
            ;;
    esac

    print_info "Using Go $go_version to launch the source build"

    local tmp_dir src_dir repo_url tarball_url tarball_path build_output fetched=0 used_main_tarball=0
    tmp_dir=$(make_tmp_dir)
    src_dir="$tmp_dir/src"
    repo_url="https://github.com/${REPO_OWNER}/${REPO_NAME}.git"

    if [ -n "$TARGET_VERSION" ]; then
        print_info "Fetching source for $TARGET_VERSION..."
        if command -v git >/dev/null 2>&1; then
            if git clone --depth 1 --branch "$TARGET_VERSION" "$repo_url" "$src_dir" >/dev/null 2>&1; then
                fetched=1
            else
                print_warn "git clone for tag $TARGET_VERSION failed, attempting tag tarball download..."
            fi
        fi
        if [ "$fetched" -ne 1 ]; then
            tarball_url="https://codeload.github.com/${REPO_OWNER}/${REPO_NAME}/tar.gz/refs/tags/${TARGET_VERSION}"
            tarball_path="$tmp_dir/source.tar.gz"
            if ! download_file "$tarball_url" "$tarball_path"; then
                print_error "Failed to download source tarball for tag $TARGET_VERSION from GitHub."
                exit 1
            fi
            tar -xzf "$tarball_path" -C "$tmp_dir"
            src_dir=$(find "$tmp_dir" -maxdepth 1 -type d -name "${REPO_NAME}-*" | head -1)
            if [ -z "$src_dir" ]; then
                print_error "Could not locate extracted source directory."
                exit 1
            fi
        fi
    else
        local source_ref="${BV_SOURCE_REF:-}"
        if [ -n "$source_ref" ]; then
            print_info "Fetching pinned source ref ${source_ref}..."
            if command -v git >/dev/null 2>&1; then
                if git clone --depth 1 --branch "$source_ref" "$repo_url" "$src_dir" >/dev/null 2>&1; then
                    fetched=1
                elif git init "$src_dir" >/dev/null 2>&1 && git -C "$src_dir" fetch --depth 1 "$repo_url" "$source_ref" >/dev/null 2>&1 && git -C "$src_dir" checkout --detach FETCH_HEAD >/dev/null 2>&1; then
                    fetched=1
                else
                    print_warn "git clone/fetch for ref $source_ref failed, attempting pinned tarball download..."
                fi
            fi
            if [ "$fetched" -ne 1 ]; then
                tarball_url="https://codeload.github.com/${REPO_OWNER}/${REPO_NAME}/tar.gz/${source_ref}"
                tarball_path="$tmp_dir/source.tar.gz"
                if ! download_file "$tarball_url" "$tarball_path"; then
                    print_error "Failed to download source tarball for ref $source_ref from GitHub."
                    exit 1
                fi
                tar -xzf "$tarball_path" -C "$tmp_dir"
                src_dir=$(find "$tmp_dir" -maxdepth 1 -type d -name "${REPO_NAME}-*" | head -1)
                if [ -z "$src_dir" ]; then
                    print_error "Could not locate extracted source directory."
                    exit 1
                fi
            fi
        else
            print_warn "No --version or BV_SOURCE_REF specified; fetching floating main branch (pass --version v0.26.1 or BV_SOURCE_REF=<sha> for a pinned build)."
            print_info "Fetching source..."

            if command -v git >/dev/null 2>&1; then
                if git clone --depth 1 "$repo_url" "$src_dir" >/dev/null 2>&1; then
                    fetched=1
                else
                    print_warn "git clone failed, attempting tarball download..."
                fi
            fi

            if [ "$fetched" -ne 1 ]; then
                tarball_url="https://codeload.github.com/${REPO_OWNER}/${REPO_NAME}/tar.gz/refs/heads/main"
                tarball_path="$tmp_dir/source.tar.gz"
                if ! download_file "$tarball_url" "$tarball_path"; then
                    print_error "Failed to download source tarball from GitHub."
                    exit 1
                fi
                tar -xzf "$tarball_path" -C "$tmp_dir"
                src_dir=$(find "$tmp_dir" -maxdepth 1 -type d -name "${REPO_NAME}-*" | head -1)
                if [ -z "$src_dir" ]; then
                    print_error "Could not locate extracted source directory."
                    exit 1
                fi
                used_main_tarball=1
            fi
        fi
    fi

    local toolchain bin_ext=""
    case "$(uname -s | tr '[:upper:]' '[:lower:]')" in
        mingw*|msys*|cygwin*) bin_ext=".exe" ;;
    esac
    if ! toolchain=$(source_toolchain "$src_dir/go.mod"); then
        exit 1
    fi
    print_info "Building $BIN_NAME from source with $toolchain..."
    build_output="$tmp_dir/${BIN_NAME}${bin_ext}"

    local build_extra_args=()
    if [ -f "$src_dir/vendor/modules.txt" ]; then
        build_extra_args+=(-mod=vendor)
    fi
    if [ -n "$TARGET_VERSION" ]; then
        build_extra_args+=(-ldflags "-X github.com/${REPO_OWNER}/${REPO_NAME}/pkg/version.version=${TARGET_VERSION}")
    elif [ "$used_main_tarball" -eq 1 ]; then
        # A codeload main tarball lacks .git VCS metadata, so pkg/version.init()
        # cannot append -dev+<sha>. Stamp -source explicitly so an unverified
        # tarball build never impersonates a sealed release tag.
        local base_ver="v0.0.0"
        if [ -f "$src_dir/pkg/version/version.go" ]; then
            local parsed_ver
            parsed_ver=$(awk -F'"' '/^[[:space:]]*(const fallback|var Version)[[:space:]]*=/ {print $2; exit}' "$src_dir/pkg/version/version.go" 2>/dev/null || true)
            if [ -n "$parsed_ver" ]; then
                base_ver="${parsed_ver%%-*}"
            fi
        fi
        build_extra_args+=(-ldflags "-X github.com/${REPO_OWNER}/${REPO_NAME}/pkg/version.version=${base_ver}-source")
    fi

    if ! (cd "$src_dir" && GOFLAGS="" GOOS="" GOARCH="" GO111MODULE=on CGO_ENABLED=0 GOWORK=off GOTOOLCHAIN="$toolchain" "$go_bin" build -o "$build_output" ${build_extra_args[@]+"${build_extra_args[@]}"} "./cmd/$BIN_NAME"); then
        print_error "Go build failed."
        exit 1
    fi

    if ! verify_source_toolchain "$build_output" "$toolchain" "$go_bin"; then
        exit 1
    fi

    ensure_install_dir "$INSTALL_DIR"
    local dest_path="$INSTALL_DIR/${BIN_NAME}${bin_ext}"

    if [ -w "$INSTALL_DIR" ]; then
        mv "$build_output" "$dest_path"
    else
        print_info "Installing to $INSTALL_DIR requires sudo..."
        sudo mv "$build_output" "$dest_path"
    fi

    print_success "Built and installed $BIN_NAME from source to $dest_path"
    return 0
}

main() {
    parse_args "$@" || exit $?

    if [ -n "$TARGET_VERSION" ]; then
        print_info "Installing $BIN_NAME ($TARGET_VERSION)..."
    else
        print_info "Installing $BIN_NAME..."
    fi

    if [ "$FROM_SOURCE" = "1" ] || [ "$FROM_SOURCE" = "true" ]; then
        print_info "Building from source (--from-source requested)..."
        try_go_install
        check_path_and_warn "$INSTALL_DIR"
        print_info "Run '$BIN_NAME' in any beads project to view issues."
        echo ""
        echo "Tip: You can also install via Homebrew:"
        echo "  brew install dicklesworthstone/tap/bv"
        exit 0
    fi

    local platform
    platform=$(detect_platform) || {
        print_error "Unsupported platform and --from-source was not specified. Re-run with --from-source to build from source."
        exit 1
    }

    print_info "Detected platform: $platform"

    # Download and SHA-256 verify pre-built release binary; never fall back to an
    # unverified source build unless --from-source was explicitly requested.
    if try_binary_install "$platform"; then
        check_path_and_warn "$INSTALL_DIR"
        print_info "Run '$BIN_NAME' in any beads project to view issues."
        echo ""
        echo "Tip: You can also install via Homebrew:"
        echo "  brew install dicklesworthstone/tap/bv"
        exit 0
    fi

    print_error "Pre-built binary install failed. Re-run with --from-source to build from source."
    exit 1
}

if [[ ${BASH_SOURCE+x} != x ]]; then
    main "$@"
elif [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    main "$@"
fi

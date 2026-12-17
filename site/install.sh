#!/bin/sh
# Omnia Build installer for macOS and Linux.
#
# Hosted installer:
#   curl -fsSL https://kr12345ad.github.io/omnia-build/installv1.sh | sh
#
# Local/script use:
#   sh install.sh [install|upgrade|uninstall] [options]
set -eu

REPO="${OMNIA_REPO:-genai-io/san}"
INSTALL_DIR="${OMNIA_INSTALL_DIR:-$HOME/.local/bin}"
REQUESTED_VERSION="${OMNIA_VERSION:-}"
BINARY_PATH="${OMNIA_BINARY:-}"
DOWNLOAD_BASE="${OMNIA_DOWNLOAD_BASE:-}"
MODIFY_PATH=1
COMMAND="install"

if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-dumb}" != "dumb" ]; then
    C_RESET=$(printf '\033[0m')
    C_BOLD=$(printf '\033[1m')
    C_DIM=$(printf '\033[2m')
    C_GREEN=$(printf '\033[32m')
    C_CYAN=$(printf '\033[36m')
    C_YELLOW=$(printf '\033[33m')
    C_RED=$(printf '\033[31m')
else
    C_RESET=""
    C_BOLD=""
    C_DIM=""
    C_GREEN=""
    C_CYAN=""
    C_YELLOW=""
    C_RED=""
fi

banner() {
    printf '\n  %s%s◆%s %s%sOmnia Build%s %sinstaller%s\n\n' \
        "$C_BOLD" "$C_CYAN" "$C_RESET" "$C_BOLD" "$C_CYAN" "$C_RESET" "$C_DIM" "$C_RESET"
}

step() {
    printf '  %s▸%s %s\n' "$C_CYAN" "$C_RESET" "$*"
}

ok() {
    printf '  %s✓%s %s\n' "$C_GREEN" "$C_RESET" "$*"
}

warn() {
    printf '  %s!%s %s\n' "$C_YELLOW" "$C_RESET" "$*" >&2
}

die() {
    printf '  %s✗%s %s\n' "$C_RED" "$C_RESET" "$*" >&2
    exit 1
}

usage() {
    banner
    printf '%s\n' \
        "  Usage: install.sh [command] [options]" \
        "" \
        "  Commands:" \
        "    install      Install or upgrade Omnia Build (default)" \
        "    upgrade      Install or upgrade Omnia Build" \
        "    uninstall    Remove omnia" \
        "" \
        "  Options:" \
        "    -v, --version VERSION   Install a specific release (for example v1.25.10)" \
        "    -d, --dir PATH          Install directory (default: \$HOME/.local/bin)" \
        "        --repo OWNER/NAME   GitHub repository (default: genai-io/san)" \
        "    -b, --binary PATH       Install a local omnia binary instead of downloading" \
        "        --no-modify-path    Do not add the install directory to shell config" \
        "    -h, --help              Show this help" \
        "" \
        "  Environment:" \
        "    OMNIA_VERSION, OMNIA_INSTALL_DIR, OMNIA_REPO, OMNIA_BINARY, OMNIA_DOWNLOAD_BASE"
}

parse_args() {
    while [ $# -gt 0 ]; do
        case "$1" in
            install|upgrade)
                COMMAND="install"
                shift
                ;;
            uninstall|remove)
                COMMAND="uninstall"
                shift
                ;;
            -h|--help|help)
                usage
                exit 0
                ;;
            -v|--version)
                [ $# -ge 2 ] || die "--version requires a value"
                REQUESTED_VERSION="$2"
                shift 2
                ;;
            --version=*)
                REQUESTED_VERSION="${1#*=}"
                shift
                ;;
            -d|--dir)
                [ $# -ge 2 ] || die "--dir requires a value"
                INSTALL_DIR="$2"
                shift 2
                ;;
            --dir=*)
                INSTALL_DIR="${1#*=}"
                shift
                ;;
            --repo)
                [ $# -ge 2 ] || die "--repo requires a value"
                REPO="$2"
                shift 2
                ;;
            --repo=*)
                REPO="${1#*=}"
                shift
                ;;
            -b|--binary)
                [ $# -ge 2 ] || die "--binary requires a value"
                BINARY_PATH="$2"
                shift 2
                ;;
            --binary=*)
                BINARY_PATH="${1#*=}"
                shift
                ;;
            --no-modify-path)
                MODIFY_PATH=0
                shift
                ;;
            --)
                shift
                ;;
            *)
                die "unknown option: $1 (use --help for usage)"
                ;;
        esac
    done
    [ -n "$INSTALL_DIR" ] || die "install directory is empty"
}

detect_platform() {
    raw_os=$(uname -s 2>/dev/null || printf 'unknown')
    case "$raw_os" in
        Darwin) OS="darwin" ;;
        Linux) OS="linux" ;;
        *) die "unsupported operating system: $raw_os (macOS and Linux only; on Windows use install.ps1)" ;;
    esac

    raw_arch=$(uname -m 2>/dev/null || printf 'unknown')
    case "$raw_arch" in
        x86_64|amd64) ARCH="amd64" ;;
        arm64|aarch64) ARCH="arm64" ;;
        *) die "unsupported architecture: $raw_arch" ;;
    esac
}

require_tools() {
    command -v curl >/dev/null 2>&1 || die "curl is required"
    command -v tar >/dev/null 2>&1 || die "tar is required"
}

normalize_version() {
    printf '%s' "$1" | sed 's/^v//'
}

get_latest_version() {
    latest_url="https://github.com/${REPO}/releases/latest"
    location=$(curl -fsSI "$latest_url" 2>/dev/null | tr -d '\r' | awk 'tolower($1) == "location:" { print $2; exit }' || true)
    if [ -z "$location" ]; then
        location=$(curl -fsSL -o /dev/null -w '%{url_effective}' "$latest_url" 2>/dev/null || true)
    fi
    version=$(printf '%s' "$location" | sed -n 's#.*/tag/v\([^/]*\).*#\1#p')
    if [ -z "$version" ]; then
        die "could not determine the latest release from https://github.com/${REPO}/releases/latest"
    fi
    printf '%s' "$version"
}

download_url_for() {
    asset_name="$1"
    version="$2"
    if [ -n "$DOWNLOAD_BASE" ]; then
        printf '%s/%s' "${DOWNLOAD_BASE%/}" "$asset_name"
        return
    fi
    printf 'https://github.com/%s/releases/download/v%s/%s' "$REPO" "$version" "$asset_name"
}

download_asset() {
    version="$1"
    destination="$2"
    for prefix in omnia san; do
        asset_name="${prefix}_${OS}_${ARCH}.tar.gz"
        url=$(download_url_for "$asset_name" "$version")
        if curl -fsSL --retry 2 --connect-timeout 20 "$url" -o "$destination" 2>/dev/null; then
            ASSET_NAME="$asset_name"
            return 0
        fi
        rm -f "$destination"
    done
    return 1
}

fetch_checksum() {
    version="$1"
    asset_name="$2"
    destination="$3"
    sums_url=$(download_url_for "SHA256SUMS" "$version")
    if ! curl -fsSL --connect-timeout 20 "$sums_url" -o "$destination" 2>/dev/null; then
        return 1
    fi
    awk -v name="$asset_name" '$2 == name || $2 == ("*" name) { print $1; exit }' "$destination"
}

verify_checksum() {
    version="$1"
    asset_name="$2"
    archive="$3"
    tmp_dir="$4"
    expected=$(fetch_checksum "$version" "$asset_name" "$tmp_dir/SHA256SUMS" || true)
    if [ -z "$expected" ]; then
        warn "SHA256SUMS entry not available for ${asset_name}; skipping checksum verification"
        return 0
    fi
    if command -v sha256sum >/dev/null 2>&1; then
        actual=$(sha256sum "$archive" | awk '{ print $1 }')
    elif command -v shasum >/dev/null 2>&1; then
        actual=$(shasum -a 256 "$archive" | awk '{ print $1 }')
    else
        warn "neither sha256sum nor shasum is available; skipping checksum verification"
        return 0
    fi
    if [ "$actual" != "$expected" ]; then
        die "checksum mismatch for ${asset_name}"
    fi
    ok "Checksum verified"
}

extract_binary() {
    archive="$1"
    tmp_dir="$2"
    if ! tar -xzf "$archive" -C "$tmp_dir" 2>/dev/null; then
        die "failed to extract ${archive}"
    fi
    if [ -f "$tmp_dir/omnia" ]; then
        BIN_PATH="$tmp_dir/omnia"
    else
        BIN_PATH=$(find "$tmp_dir" -type f -name omnia 2>/dev/null | head -n 1 || true)
        if [ -z "$BIN_PATH" ]; then
            BIN_PATH=$(find "$tmp_dir" -type f -name san 2>/dev/null | head -n 1 || true)
        fi
        [ -n "$BIN_PATH" ] || die "archive did not contain an omnia binary"
    fi
    chmod 755 "$BIN_PATH"
}

install_local_binary() {
    src="$1"
    [ -f "$src" ] || die "binary not found: $src"
    [ -x "$src" ] || chmod 755 "$src" 2>/dev/null || true
    BIN_PATH="$src"
    VERSION="local"
}

install_binary() {
    src="$1"
    mkdir -p "$INSTALL_DIR" || die "failed to create ${INSTALL_DIR}"
    tmp_target="$INSTALL_DIR/.omnia.install.$$"
    cp "$src" "$tmp_target" || die "failed to copy binary to ${INSTALL_DIR}"
    chmod 755 "$tmp_target" || die "failed to chmod binary"
    mv -f "$tmp_target" "$INSTALL_DIR/omnia" || { rm -f "$tmp_target"; die "failed to install ${INSTALL_DIR}/omnia"; }
}

shell_rc_file() {
    shell_name=$(basename "${SHELL:-sh}")
    case "$shell_name" in
        zsh) printf '%s' "$HOME/.zshrc" ;;
        bash)
            if [ -f "$HOME/.bashrc" ]; then
                printf '%s' "$HOME/.bashrc"
            elif [ -f "$HOME/.bash_profile" ]; then
                printf '%s' "$HOME/.bash_profile"
            else
                printf '%s' "$HOME/.bashrc"
            fi
            ;;
        *)
            if [ -f "$HOME/.profile" ]; then
                printf '%s' "$HOME/.profile"
            else
                printf '%s' "$HOME/.bashrc"
            fi
            ;;
    esac
}

ensure_path() {
    case ":${PATH:-}:" in
        *":${INSTALL_DIR}:"*) return 0 ;;
    esac
    if [ "$MODIFY_PATH" -eq 0 ]; then
        warn "${INSTALL_DIR} is not on PATH"
        warn "Add it manually: export PATH=\"${INSTALL_DIR}:\$PATH\""
        return 0
    fi
    rc_file=$(shell_rc_file)
    line="export PATH=\"${INSTALL_DIR}:\$PATH\""
    if [ -f "$rc_file" ] && grep -F "$INSTALL_DIR" "$rc_file" >/dev/null 2>&1; then
        return 0
    fi
    mkdir -p "$(dirname "$rc_file")" 2>/dev/null || true
    printf '\n# Omnia Build\n%s\n' "$line" >> "$rc_file" 2>/dev/null || {
        warn "${INSTALL_DIR} is not on PATH"
        warn "Add it manually: export PATH=\"${INSTALL_DIR}:\$PATH\""
        return 0
    }
    ok "Added ${INSTALL_DIR} to PATH in ${rc_file}"
    printf '    %sOpen a new terminal to use omnia.%s\n' "$C_DIM" "$C_RESET"
}

do_install() {
    banner
    if [ -n "$BINARY_PATH" ]; then
        local_path="$BINARY_PATH"
        install_local_binary "$local_path" || exit 1
        step "Installing local binary"
    else
        require_tools
        detect_platform
        step "Platform: ${OS}/${ARCH}"
        if [ -n "$REQUESTED_VERSION" ]; then
            VERSION=$(normalize_version "$REQUESTED_VERSION")
            step "Installing Omnia Build v${VERSION}"
        else
            step "Resolving latest release"
            VERSION=$(get_latest_version)
            printf '    %sv%s%s\n' "$C_DIM" "$VERSION" "$C_RESET"
        fi
        [ -n "$VERSION" ] || die "could not determine release version"

        TMP_DIR=$(mktemp -d 2>/dev/null || mktemp -d -t omnia-install)
        trap 'rm -rf "$TMP_DIR"' 0 1 2 15

        archive="$TMP_DIR/omnia.tar.gz"
        step "Downloading release archive"
        if ! download_asset "$VERSION" "$archive"; then
            die "no release archive found for ${OS}/${ARCH} in ${REPO} v${VERSION}"
        fi
        ok "Downloaded ${ASSET_NAME}"
        verify_checksum "$VERSION" "$ASSET_NAME" "$archive" "$TMP_DIR"
        extract_binary "$archive" "$TMP_DIR"
    fi

    install_binary "$BIN_PATH"
    ok "Installed ${INSTALL_DIR}/omnia"
    ensure_path
    printf '\n  %s%sDone!%s Run %somnia%s to get started.\n\n' \
        "$C_BOLD" "$C_GREEN" "$C_RESET" "$C_BOLD" "$C_RESET"
}

do_uninstall() {
    banner
    target="$INSTALL_DIR/omnia"
    if [ -e "$target" ] || [ -L "$target" ]; then
        rm -f "$target"
        ok "Removed ${target}"
        printf '\n  %sUninstall complete. Configuration in ~/.san was left untouched.%s\n\n' "$C_DIM" "$C_RESET"
    else
        warn "no Omnia Build binary found at ${target}"
    fi
}

parse_args "$@"
case "$COMMAND" in
    install) do_install ;;
    uninstall) do_uninstall ;;
    *) die "unknown command: $COMMAND" ;;
esac

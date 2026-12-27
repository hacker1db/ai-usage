#!/usr/bin/env bash
set -euo pipefail

if (($# < 2)); then
    echo "usage: install-linters.sh BIN_DIR TOOL..." >&2
    exit 2
fi
manifest="$(dirname "${BASH_SOURCE[0]}")/../.github/linters/tools.txt"
bin="$1"
shift
mkdir -p "$bin"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

install_tool() {
    local tool="$1" dir="$work/$1" sha name url binary
    read -r sha name url < <(awk -v tool="$tool" '$2 == tool' "$manifest") || {
        echo "unknown tool: $tool" >&2
        return 1
    }
    mkdir -p "$dir/unpacked"
    curl -fsSL --retry 3 --retry-all-errors -o "$dir/download" "$url"
    echo "$sha  $dir/download" | shasum -a 256 --check --quiet
    binary="$dir/download"
    if [[ "$url" == *.tar.gz ]]; then
        tar -xzf "$dir/download" -C "$dir/unpacked"
        binary="$(find "$dir/unpacked" -type f -name "$name")"
    fi
    if [[ ! -f "$binary" ]]; then
        echo "$url does not contain exactly one file named $name" >&2
        return 1
    fi
    install -m 0755 "$binary" "$bin/$name"
    echo "installed $name from $url"
}

pids=()
for tool in "$@"; do
    install_tool "$tool" &
    pids+=("$!")
done
failed=0
for pid in "${pids[@]}"; do
    wait "$pid" || failed=1
done
exit "$failed"

#!/usr/bin/env bash
set -euo pipefail

manifest="$(dirname "${BASH_SOURCE[0]}")/../.github/linters/tools.txt"
bin="${1:?usage: install-linters.sh BIN_DIR TOOL...}"
shift
mkdir -p "$bin"

install_tool() {
    local tool="$1" sha name url work
    read -r sha name url < <(awk -v tool="$tool" '$2 == tool' "$manifest") || {
        echo "unknown tool: $tool" >&2
        return 1
    }
    work="$(mktemp -d)"
    curl -fsSL --retry 3 --retry-all-errors -o "$work/download" "$url"
    echo "$sha  $work/download" | sha256sum --check --quiet
    if [[ "$url" == *.tar.gz ]]; then
        mkdir "$work/unpacked"
        tar -xzf "$work/download" -C "$work/unpacked"
        install -m 0755 "$(find "$work/unpacked" -type f -name "$name*" -perm -u+x | head -n 1)" "$bin/$name"
    else
        install -m 0755 "$work/download" "$bin/$name"
    fi
    rm -rf "$work"
    echo "installed $name from $url"
}

pids=()
for tool in "$@"; do
    install_tool "$tool" &
    pids+=("$!")
done
for pid in "${pids[@]}"; do
    wait "$pid"
done

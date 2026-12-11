#!/usr/bin/env bash
# Reproduce the pinned build-only editor assets. Normal Crude builds use Go.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
scratch=${CRUDE_TEMP_DIR:-${RUNNER_TEMP:-${TMPDIR:-/tmp}}}
if command -v cygpath >/dev/null; then scratch=$(cygpath -u "$scratch"); fi
work=$(mktemp -d "$scratch/crude-editor-bundle.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
cp tools/editorbundle/package{,-lock}.json "$work/"
npm ci --ignore-scripts --no-audit --no-fund --prefix "$work"
export CRUDE_EDITOR_BUNDLE_DEPS="$work"
node tools/editorbundle/build.mjs --check
fetch_pin() {
    local package=$1 destination=$2
    local url digest
    url=$(node -p 'require("./tools/editorbundle/sources.json")[process.argv[1]].url' "$package")
    digest=$(node -p 'require("./tools/editorbundle/sources.json")[process.argv[1]].sha256' "$package")
    curl -fsSL --retry 2 --max-time 240 "$url" -o "$destination"
    printf '%s  %s\n' "$digest" "$destination" | sha256sum -c -
}
fetch_pin templates "$work/templates.tgz"
fetch_pin format "$work/format.tgz"
node tools/editorbundle/templates.test.mjs "$work/format.tgz"
node tools/editorbundle/templates.mjs "$work/templates.tgz" "$work/format.tgz" --check
# A single pinned archive avoids dozens of cache/rate-limit-sensitive raw reads.
fetch_pin pairs "$work/pairs.tgz"
mkdir "$work/configs"
tar -xzf "$work/pairs.tgz" --strip-components=1 -C "$work/configs" --wildcards '*/extensions/*/*language-configuration.json' '*/LICENSE.txt'
export CRUDE_VSCODE_EDITOR_CONFIG_ROOT="$work/configs"
node tools/editorbundle/pairs.mjs --check
fetch_pin tags "$work/tags.tgz"
tar -xOzf "$work/tags.tgz" --wildcards '*/LICENSE' > "$work/tag-license.txt"
tr -d '\r' < "$work/configs/LICENSE.txt" | cmp - insight/catalog/LICENSE-VSCode
cmp "$work/tag-license.txt" insight/syntax/LICENSE-TagRules

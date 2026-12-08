#!/usr/bin/env bash
set -euo pipefail
mode=$1
source_root=$PWD
revision=$(git rev-parse --verify HEAD)
if [[ -n $(git status --porcelain --untracked-files=normal) ]]; then
    echo "Offline packages require a clean source commit." >&2
    exit 1
fi

# Some Docker kernels expose disabled tunnel devices even with --network none.
for flags in /sys/class/net/*/flags; do
    if [[ $flags != */lo/flags ]] && (( $(<"$flags") & 1 )); then
        echo "Unexpected active interface in offline build: $flags" >&2
        exit 1
    fi
done
cmp deploy/go-image /inputs/go-image || { echo "Archived Go base differs from deploy/go-image" >&2; exit 1; }
work=$(mktemp -d)
# Docker removes this container, including Go's read-only module directories.
export HOME="$work/home" GOPATH="$work/gopath" GOCACHE="$work/gocache" GOMODCACHE="$work/modules"
export GOPROXY=file:///inputs/go GOSUMDB=off GOVCS='*:off' GOTELEMETRY=off
export PYTHONDONTWRITEBYTECODE=1
mkdir -p "$HOME"
printf 'Source %s; archive %s; network=none (lo only); new empty module and compiler caches.\n' \
    "$revision" "$THINGS_INPUT_REF"

initial_schema=
if [[ -n ${THINGS_API_BASE_REF:-} ]]; then
    base=$(git rev-parse --verify "$THINGS_API_BASE_REF^{commit}")
else
    if [[ -n ${THINGS_CI_BASE:-} ]]; then
        base=$(git rev-parse --verify "$THINGS_CI_BASE^{commit}")
    else
        base=$(git merge-base "$revision" origin/main)
        if [[ $base == "$revision" ]]; then base=$(git rev-parse "$revision^"); fi
    fi
    # Only destinations at or before T1.1.1 can bootstrap. Pin the descriptor
    # accepted in fccda31 so a squash checkout needn't retain the feature branch.
    pre_contract=1ed091c579bf36d41399046b4bece0e6c69dcad0
    if ! git cat-file -e "$base:api/gen/schema.binpb" 2>/dev/null &&
        git merge-base --is-ancestor "$base" "$pre_contract"; then
        initial_schema=sha256:cc5d64c8e326786d1d82968d94810f0efdf7b87b89f9a6e350655a78e00891be
    fi
fi
if [[ -z $initial_schema ]]; then
    git cat-file -e "$base:api/gen/schema.binpb" || { echo "Missing contract baseline $base" >&2; exit 1; }
fi
export THINGS_API_BASE_REF=${initial_schema:-$base}
git clone --quiet --no-local --no-checkout "$source_root" "$work/source"
cd "$work/source"
git fetch --quiet --no-tags "$source_root" "$revision" "$base"
git switch --quiet --detach "$revision"

tools="$work/tools"
bash deploy/contract-tools/install.sh "$PWD/deploy/contract-tools" "$tools"
export THINGS_JS_TOOLS="$tools/js" PYTHONPATH="$tools/python"
export PATH="$tools/bin:$THINGS_JS_TOOLS/node_modules/.bin:$PATH"
bash deploy/dev.sh ci
if [[ $mode == nightly ]]; then bash deploy/acceptance.sh; fi
bash deploy/offline/package.sh /out

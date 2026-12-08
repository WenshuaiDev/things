#!/usr/bin/env bash
set -euo pipefail

# Run inside the pinned builder. All edits below belong to the disposable clone.
revision=$(git rev-parse --verify 'HEAD^{commit}')
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
git clone --quiet --no-local . "$scratch/checkout"
cd "$scratch/checkout"
git switch --quiet --detach "$revision"
bash deploy/dev.sh verify

binary="$PWD/.bin/platform"
expected=$(printf 'platform %s\ncommit %s' "$(<VERSION)" "$revision")
actual=$(cd "$scratch" && "$binary" version)
if [[ "$actual" != "$expected" ]]; then
    printf 'Clean checkout version mismatch:\n%s\n' "$actual" >&2
    exit 1
fi

expect_failure() {
    local command=$1 diagnostic=$2
    if bash deploy/dev.sh "$command" >"$scratch/result" 2>&1; then
        echo "Expected $command to fail for $diagnostic." >&2
        exit 1
    fi
    cat "$scratch/result"
    grep -Fq -- "$diagnostic" "$scratch/result"
}

printf 'package main\n\nvar    formatProbe = 1\n' >cmd/platform/format_probe.go
expect_failure check cmd/platform/format_probe.go
bash deploy/dev.sh fmt
bash deploy/dev.sh check
rm cmd/platform/format_probe.go

module=$(go list -m)
printf 'package service\n\nimport _ "%s/internal/modules/example/data"\n' "$module" \
    >internal/modules/example/service/layer_probe.go
expect_failure check 'Invalid layer import:'
rm internal/modules/example/service/layer_probe.go

mkdir internal/cgoprobe
printf 'package cgoprobe\n\nimport "C"\n' >internal/cgoprobe/probe.go
printf 'package main\n\nimport _ "%s/internal/cgoprobe"\n' "$module" >cmd/platform/cgo_probe.go
expect_failure build 'build constraints exclude all Go files'
rm cmd/platform/cgo_probe.go internal/cgoprobe/probe.go
rmdir internal/cgoprobe

bash deploy/dev.sh verify
printf 'Clean checkout and negative checks passed for %s.\n' "$revision"

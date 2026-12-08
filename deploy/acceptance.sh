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
    else
        printf 'Expected rejection by %s (exit %s):\n' "$command" "$?"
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

# Exercise the public generation and check commands against the clean commit.
bash deploy/dev.sh generate
if [[ -n $(git status --porcelain --untracked-files=all -- api/gen) ]]; then
    echo "Regeneration changed the committed output." >&2
    exit 1
fi
proto=api/proto/things/platform/v1/version.proto
client=api/gen/typescript/things/platform/v1/index.ts
printf '\n// generated file drift probe\n' >>"$client"
expect_failure check-api "$client"
git restore -- "$client"

export THINGS_API_BASE_REF="$revision"
sed -i 's/string version = 1;/int32 version = 1;/' "$proto"
expect_failure check-api 'changed type from "string" to "int32"'
git restore -- "$proto"
sed -i '/option (things.contract.v1.operation_category)/d' "$proto"
expect_failure check-api 'things.platform.v1.VersionService.GetVersion: missing or invalid operation_category'
git restore -- "$proto"
sed -i 's|/v1/platform/version|/v1/platform/revision|' "$proto"
expect_failure check-api 'changed method option google.api.http'
git restore -- "$proto"
sed -i 's/OPERATION_CATEGORY_READ_ONLY/OPERATION_CATEGORY_CONFIGURATION_CHANGE/' "$proto"
expect_failure check-api 'changed method option things.contract.v1.operation_category'
git restore -- "$proto"
bash deploy/dev.sh check-api

# Keep the original clients, then build and call a service that sets a new field.
old="$scratch/old-clients"
mkdir "$old"
git archive HEAD api/gen/python api/gen/typescript runner/examples web/examples | tar -x -C "$old"
service=internal/kernel/platform/service/version.go
sed -i '/string commit = 2;/a\  optional string acceptance_note = 50000;' "$proto"
sed -i '/info := buildinfo.Current()/a\	note := "compatibility-probe"' "$service"
sed -i '/Commit: *info.Commit,/a\		AcceptanceNote: &note,' "$service"
bash deploy/dev.sh generate
bash deploy/dev.sh check-api
bash deploy/dev.sh build
python3 deploy/interop.py --clients "$old" --expect-extra '{"acceptanceNote":"compatibility-probe"}'
git restore -- "$proto" "$service" api/gen

if [[ ${GOPROXY:-} == file:///inputs/go ]]; then
    # Known published checksums distinguish an archive miss from an incomplete go.sum.
    go mod edit -require=rsc.io/quote@v1.5.2
    cat >> go.sum <<'SUMS'
rsc.io/quote v1.5.2 h1:w5fcysjrx7yqtD/aO+QwRjYZOKnaM9Uh2b40tElTs3Y=
rsc.io/quote v1.5.2/go.mod h1:LzX7hefJvL54yjefDEDHNONDjII0t9xZLPXsUe+TKr0=
SUMS
    printf 'package main\n\nimport _ "rsc.io/quote"\n' > cmd/platform/missing_input.go
    # Withhold this package even if a future version of the platform adopts it.
    proxy="$scratch/partial-proxy"
    mkdir -p "$proxy/rsc.io"
    for path in /inputs/go/*; do
        if [[ ${path##*/} != rsc.io ]]; then ln -s "$path" "$proxy/"; fi
    done
    for path in /inputs/go/rsc.io/*; do
        if [[ -e $path && ${path##*/} != quote ]]; then ln -s "$path" "$proxy/rsc.io/"; fi
    done
    (
        export GOPROXY="file://$proxy" GOMODCACHE="$scratch/probe-modules" GOFLAGS=-modcacherw
        expect_failure build 'rsc.io/quote@v1.5.2'
    )
    git restore -- go.mod go.sum
    rm cmd/platform/missing_input.go
fi

unset THINGS_API_BASE_REF
bash deploy/dev.sh verify
printf 'Clean checkout and negative checks passed for %s.\n' "$revision"

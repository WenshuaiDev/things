#!/usr/bin/env bash
set -euo pipefail

binary="$PWD/.bin/platform"
module=$(go list -m)

build_binary() {
    version=$(<VERSION)
    local number='(0|[1-9][0-9]*)' suffix='[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*'
    local pattern="^$number\.$number\.$number(-$suffix)?(\+$suffix)?$"
    if [[ ! $version =~ $pattern ]]; then
        echo 'Invalid platform version in VERSION.' >&2
        return 1
    fi
    revision=$(git rev-parse --verify 'HEAD^{commit}')
    changes=$(git status --porcelain --untracked-files=normal)
    if [[ -n "$changes" ]]; then
        revision="$revision-dirty"
    fi
    local pkg="$module/internal/kernel/buildinfo"
    go build -mod=readonly -buildvcs=false -trimpath \
        -ldflags="-X $pkg.version=$version -X $pkg.commit=$revision" \
        -o "$1" ./cmd/platform
}

build() {
    mkdir -p .bin
    build_binary "$binary"
    python3 deploy/offline/sbom.py "$binary" "$version" "$revision" .bin/sbom.cdx.json
    printf 'Built .bin/platform and its SBOM (%s, %s)\n' "$version" "$revision"
}

format_go() {
    git ls-files --cached --others --exclude-standard -z -- '*.go' |
        while IFS= read -r -d '' path; do
            if [[ -f "$path" && ! -L "$path" ]]; then printf './%s\0' "$path"; fi
        done | xargs -0 -r gofmt "$1"
}

check_code() {
    local unformatted
    unformatted=$(format_go -l)
    if [[ -n "$unformatted" ]]; then
        printf 'Run ./dev fmt to format:\n%s\n' "$unformatted" >&2
        return 1
    fi
    go vet ./...
}

check_layers() {
    go list -f '{{range .Imports}}{{$.ImportPath}} {{.}}{{"\n"}}{{end}}' ./... |
        awk -v prefix="$module/internal/" -f deploy/check-layers.awk
    local release_packages
    release_packages=$(go list -deps ./cmd/platform)
    if awk -v example="$module/internal/modules/example" '$0 == example || index($0, example "/") == 1 { found=1 } END { exit !found }' <<<"$release_packages"; then
        echo "The release executable links the test example module." >&2
        return 1
    fi
}

check() {
    python3 deploy/contract.py check
    check_code
    check_layers
}

verify_binary() {
    local headers dynamic actual expected
    headers=$(readelf -lW "$binary")
    dynamic=$(readelf -dW "$binary")
    if [[ "$headers" == *" INTERP "* || "$dynamic" == *"(NEEDED)"* ]]; then
        echo 'Expected a static ELF with no interpreter or shared libraries.' >&2
        return 1
    fi
    actual=$(cd / && "$binary" version)
    expected=$(printf 'platform %s\ncommit %s' "$version" "$revision")
    if [[ "$actual" != "$expected" ]]; then
        printf 'Expected:\n%s\nActual:\n%s\n' "$expected" "$actual" >&2
        return 1
    fi
    printf '%s\nVerified static ELF and build identity.\n' "$actual"
}

# The middleware test compiler supplies its own writable output directory.
if [[ $# -eq 2 && $1 == build-binary ]]; then
    build_binary "$2"
    exit
fi

if [[ $# -eq 1 ]]; then
    case "$1" in
        ci)
            : "${THINGS_INPUT_REF:?Run ./dev offline with the pinned input image}"
            echo '[1/7] Regenerate API products and check them against the receiving contract'
            python3 deploy/contract.py check
            echo '[2/7] Check Go formatting and vet'
            check_code
            echo '[3/7] Run unit tests'
            go test -count=1 ./...
            echo '[4/7] Test TypeScript HTTP, Python gRPC, CLI and OpenAPI together'
            build
            python3 deploy/interop.py
            previous=$(sha256sum "$binary")
            echo '[5/7] Rebuild offline from empty Go module and compiler caches'
            export GOCACHE="$(mktemp -d)" GOMODCACHE="$(mktemp -d)"
            build
            printf '%s\n' "$previous" | sha256sum -c -
            echo '[6/7] Check module boundaries, static ELF and commit identity'
            check_layers
            verify_binary
            exit ;;
        build)   build; exit ;;
        version) cd /; exec "$binary" version ;;
        serve)   exec "$binary" server --http-addr 0.0.0.0:8000 --grpc-addr 0.0.0.0:9000 ;;
        generate) exec python3 deploy/contract.py generate ;;
        check-api) exec python3 deploy/contract.py check ;;
        interop) build; exec python3 deploy/interop.py ;;
        test)    exec go test ./... ;;
        check)   check; exit ;;
        fmt)     format_go -w; exit ;;
        acceptance) exec bash deploy/acceptance.sh ;;
        verify)
            check
            go test ./...
            build
            verify_binary
            python3 deploy/interop.py
            exit
            ;;
    esac
fi
echo 'usage: ./dev {build|version|serve|generate|check-api|interop|test|check|fmt|verify|acceptance}' >&2
exit 2

#!/usr/bin/env bash
set -euo pipefail
out=$1
commit=$(git rev-parse HEAD)
arch=$(go env GOARCH)
name="platform-$commit-linux-$arch.tar.gz"
stage=$(mktemp -d)
temporary=$(mktemp "$out/.$name.XXXXXXXX")
trap 'rm -rf "$stage"; rm -f "$temporary"' EXIT
cp .bin/platform .bin/sbom.cdx.json "$stage/"
. ./deploy/middleware-images.sh
load_middleware_images
middleware_manifest > "$stage/middleware-images.lock"
cd "$stage"
{
    printf 'commit=%s\nplatform=linux/%s\ninput_image=%s\nnetwork=none\n' "$commit" "$arch" "$THINGS_INPUT_REF"
    printf 'contract_base=%s\n' "$THINGS_API_BASE_REF"
    if [[ -n ${GITHUB_RUN_ID:-} ]]; then
        printf 'log=%s/%s/actions/runs/%s\n' "$GITHUB_SERVER_URL" "$GITHUB_REPOSITORY" "$GITHUB_RUN_ID"
    fi
} > build.txt
sha256sum platform sbom.cdx.json build.txt middleware-images.lock > SHA256SUMS
sha256sum -c SHA256SUMS
echo '[7/7] Package verified binary, CycloneDX SBOM, build information and SHA-256 checksums'
tar -czf "$temporary" platform sbom.cdx.json build.txt middleware-images.lock SHA256SUMS
chmod 644 "$temporary"
mv "$temporary" "$out/$name"
sha256sum "$out/$name"

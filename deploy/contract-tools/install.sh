#!/usr/bin/env bash
# Install exclusively from the immutable input image into a fresh destination.
set -euo pipefail
spec=$1
dest=$2
mkdir -p "$dest/bin" "$dest/js"
export GOBIN="$dest/bin" CGO_ENABLED=0 GOTOOLCHAIN=local
export GOPROXY=file:///inputs/go GOSUMDB=off GOVCS='*:off'
while read -r generator; do
    printf 'Installing %s\n' "$generator"
    go install "$generator"
done < "$spec/generators.txt"

cp "$spec"/{package.json,pnpm-lock.yaml} "$dest/js/"
expected=$(node -p "require(process.argv[1]).packageManager" "$dest/js/package.json")
actual="pnpm@$(node /inputs/pnpm/bin/pnpm.cjs --version)"
test "$expected" = "$actual" || { echo "Missing archived $expected (found $actual)" >&2; exit 1; }
# pnpm updates store bookkeeping. Leave the archived store read-only.
cp -R /inputs/store "$dest/store"
chmod -R u+w "$dest/store"
node /inputs/pnpm/bin/pnpm.cjs --dir "$dest/js" install --offline --frozen-lockfile \
    --store-dir="$dest/store" --ignore-scripts
# Use the locked platform package directly, without Buf's downloader.
case "$(go env GOARCH)" in
    amd64) buf_arch=x64 ;;
    arm64) buf_arch=aarch64 ;;
    *) echo "Unsupported Buf architecture: $(go env GOARCH)" >&2; exit 1 ;;
esac
buf=$(find "$dest/js/node_modules/.pnpm" -path "*/@bufbuild/buf-linux-$buf_arch/bin/buf" -print -quit)
test -x "$buf" || { echo "Missing archived @bufbuild/buf-linux-$buf_arch binary" >&2; exit 1; }
ln -s "$buf" "$dest/bin/buf"
PYTHONPATH=/inputs/python python3 -m pip install --no-index --find-links=/inputs/wheels \
    --no-cache-dir --no-compile --disable-pip-version-check --require-hashes \
    --target="$dest/python" -r "$spec/requirements.txt"

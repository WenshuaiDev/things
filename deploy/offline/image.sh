# Sourced by the host-side POSIX shell entry point.
select_inputs() {
    platform=${THINGS_PLATFORM:-linux/$(docker version --format '{{.Server.Arch}}')}
    while read -r target ref config; do
        if [ "$target" = "$platform" ]; then
            local_tag="things-offline-inputs:${ref##*@sha256:}"
            return
        fi
    done < deploy/offline/images.lock
    echo "No build inputs registered for $platform" >&2
    return 1
}

verify_inputs() {
    image=$(docker image inspect --format '{{.Id}}' "$local_tag") || {
        echo "Missing $ref. Stage it with ./dev fetch-inputs or supply its exported tar." >&2
        return 1
    }
    actual_platform=$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$image")
    [ "$actual_platform" = "$platform" ] || { echo "Expected $platform, found $actual_platform" >&2; return 1; }
    # Classic Docker reports the config ID. Containerd normally reports the manifest digest.
    case "$image" in "$config"|"${ref##*@}") return ;; esac
    # A cross-engine docker load can re-encode the manifest. Docker's own single-image
    # export still names the config by its digest, which covers all uncompressed layers.
    entry=$(docker image save "$image" | tar -xOf - manifest.json | sed -n 's/.*"Config" *: *"\([^"]*\)".*/\1/p')
    case "$entry" in
        "blobs/sha256/${config#sha256:}"|"${config#sha256:}.json") return ;;
    esac
    echo "Input image digest mismatch for $platform: expected $ref ($config), found $image" >&2
    return 1
}

fetch_inputs() {
    docker pull --platform "$platform" "$ref"
    docker tag "$ref" "$local_tag"
    verify_inputs
    if [ -n "$1" ]; then
        temporary=$(mktemp "$1.partial.XXXXXXXX")
        trap 'rm -f "$temporary"' EXIT
        docker image save -o "$temporary" "$local_tag"
        mv -f "$temporary" "$1"
        trap - EXIT
    fi
    printf 'Staged %s for %s\n' "$ref" "$platform"
}

# Run a build at the checkout's real path, including a linked worktree's Git metadata.
# Callers that need to continue on the host run this function in a subshell.
run_in_checkout() {
    if [ -f .git ]; then
        IFS= read -r pointer < .git
        git_dir=$(cd "${pointer#gitdir: }" && pwd -P)
        set -- -v "$git_dir:$git_dir:ro" "$@"
        if [ -f "$git_dir/commondir" ]; then
            IFS= read -r relative_common < "$git_dir/commondir"
            common_dir=$(cd "$git_dir" && cd "$relative_common" && pwd -P)
            if [ "$common_dir" != "$git_dir" ]; then
                set -- -v "$common_dir:$common_dir:ro" "$@"
            fi
        fi
    fi
    exec docker run --rm --user "$(id -u):$(id -g)" -w "$PWD" \
        -e CGO_ENABLED=0 -e GOTOOLCHAIN=local -e GIT_OPTIONAL_LOCKS=0 "$@"
}

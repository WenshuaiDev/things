#!/bin/sh
set -u

ENV=${ENV:-local}
pids=""

cleanup() {
  trap - INT TERM EXIT
  if test -n "$pids"; then
    kill $pids 2>/dev/null
    wait $pids 2>/dev/null
  fi
  exit 0
}
trap cleanup INT TERM EXIT

.runtime/bin/apiserver -conf ".runtime/config/$ENV/apiserver.yaml" &
pids="$pids $!"
.runtime/bin/worker -conf ".runtime/config/$ENV/worker.yaml" &
pids="$pids $!"
(cd web && exec npm run dev) &
pids="$pids $!"

wait $pids

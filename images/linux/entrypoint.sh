#!/bin/sh
set -eu
umask 077
if ! IFS= read -r jit || [ -z "$jit" ]; then
    echo "Missing runner configuration on standard input" >&2
    exit 2
fi
export ACTIONS_RUNNER_INPUT_JITCONFIG="$jit"
unset jit
exec ./bin/Runner.Listener run </dev/null

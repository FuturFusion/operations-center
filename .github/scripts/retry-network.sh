#!/bin/bash
# Run a command that needs the network. Retry it with an increasing delay.
#
# Usage: retry-network.sh [--transient-exit-code <code>] <command> [<argument>...]
#
# Without --transient-exit-code, the script retries every failure.
# With --transient-exit-code, it retries only this exit code. It returns any
# other exit code at once, without a retry.
#
# After the last attempt, the script returns the exit code of the command.
# There is one exception. If NETWORK_FAILURE_FATAL is "false" and the failure
# is a network error, the script writes NETWORK_FAILURE=true to GITHUB_ENV
# and exits with 0. Later steps of the job check this variable and skip.
# A network error is the transient exit code. Without --transient-exit-code,
# it is output of the last attempt that matches network_error.

set -u

# Messages of apt, snap, pip, curl, git and go for problems of the network or of a remote server.
network_error='temporary failure|could not resolve|could not connect|failed to connect|unable to connect'
network_error+='|connection (refused|reset|aborted)|timed out|i/o timeout|handshake timeout'
network_error+='|network is unreachable|no route to host|remotedisconnected|early eof|rpc failed'
network_error+='|remote end hung up|bad gateway|service unavailable|gateway time-?out'
network_error+='|returned error: 5[0-9]{2}|curl: \((6|7|28|35|52|56)\)'

max_attempts=5
delay=10
transient_exit_code=""

if [ "${1:-}" = "--transient-exit-code" ]; then
    transient_exit_code="$2"
    shift 2
fi

log="$(mktemp)"
trap 'rm -f "${log}"' EXIT

for attempt in $(seq 1 "${max_attempts}"); do
    "$@" 2>&1 | tee "${log}"
    exit_code="${PIPESTATUS[0]}"

    if [ "${exit_code}" -eq 0 ]; then
        exit 0
    fi

    if [ -n "${transient_exit_code}" ] && [ "${exit_code}" -ne "${transient_exit_code}" ]; then
        exit "${exit_code}"
    fi

    if [ "${attempt}" -lt "${max_attempts}" ]; then
        echo "::warning::Attempt ${attempt} of ${max_attempts} failed with exit code ${exit_code}. Retry in ${delay} seconds: $*"
        sleep "${delay}"
        delay=$((delay * 2))
    fi
done

if [ "${NETWORK_FAILURE_FATAL:-true}" = "true" ]; then
    echo "::error::All ${max_attempts} attempts failed. The last exit code is ${exit_code}: $*"
    exit "${exit_code}"
fi

if [ -z "${transient_exit_code}" ] && ! grep -qiE "${network_error}" "${log}"; then
    echo "::error::All ${max_attempts} attempts failed with exit code ${exit_code}. The output shows no network error: $*"
    exit "${exit_code}"
fi

echo "::warning::All ${max_attempts} attempts failed with a network error: $*. The remaining steps of the job are skipped."
if [ -n "${GITHUB_ENV:-}" ]; then
    echo "NETWORK_FAILURE=true" >> "${GITHUB_ENV}"
fi

exit 0

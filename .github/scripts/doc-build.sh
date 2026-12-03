#!/bin/bash
# Build the documentation and fail on warnings.
#
# Exit with 75 (EX_TEMPFAIL) if the only warning is that Sphinx could not
# load an intersphinx inventory. CI retries only this exit code.

set -eu

warnings=doc/.sphinx/warnings.txt

# Start from a clean state. The link check and earlier attempts leave doctrees behind.
# Sphinx then skips the sources and does not repeat their warnings.
rm -rf doc/html doc/.sphinx/.doctrees "${warnings}"

make doc-incremental

if [ ! -s "${warnings}" ]; then
    exit 0
fi

cat "${warnings}"

# The intersphinx warning continues on lines without a level. So count only the lines with a level.
all="$(grep -cE '(WARNING|ERROR|CRITICAL):' "${warnings}" || true)"
inventory="$(grep -c "failed to reach any of the inventories" "${warnings}" || true)"

if [ "${inventory}" -gt 0 ] && [ "${inventory}" -eq "${all}" ]; then
    echo "Sphinx could not load an intersphinx inventory."
    exit 75
fi

exit 1

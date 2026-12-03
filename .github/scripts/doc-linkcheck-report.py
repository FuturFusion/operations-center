#!/usr/bin/env python3
"""Sort the failed links of the Sphinx link check into errors and warnings.

Usage: doc-linkcheck-report.py <path to output.json>

Errors fail the check. These are problems of the link itself:
  - HTTP client errors like 404 or 410
  - a missing anchor
  - a domain that does not resolve
  - an invalid TLS certificate

Warnings do not fail the check. These are most likely temporary:
  - connection errors and timeouts
  - HTTP server errors (5xx), 403, 408 and 429 (bot protection, timeouts and rate limits)

If connection errors, timeouts or DNS errors affect many different hosts, the
problem is most likely on the side of the CI runner. In this case a domain
that does not resolve is only a warning.

The script runs only after the link check failed. So it fails if the file
contains no failed link.
"""

import json
import re
import sys
from urllib.parse import urlsplit

# This many hosts without a response point to a network problem of the CI runner.
RUNNER_PROBLEM_MIN_HOSTS = 3

ERROR = "error"
# The server sent a response, so the network of the runner works.
HTTP_WARNING = "http_warning"
# No response from the server.
NETWORK = "network"
DNS = "dns"

# EAI_NONAME (-2) and EAI_NODATA (-5): the domain does not exist.
# EAI_AGAIN (-3) "Temporary failure in name resolution" is a network problem.
DNS_ERROR = re.compile(r"Name or service not known|No address associated with hostname|\[Errno -[25]\]")
HTTP_ERROR = re.compile(r"^(\d{3}) (?:Client|Server) Error")
TLS_ERROR = re.compile(r"CERTIFICATE_VERIFY_FAILED|certificate has expired|hostname mismatch")
# Other connection errors, like "Connection refused" or a TLS protocol error, are problems of the server.
NETWORK_ERROR = re.compile(
    r"ConnectTimeoutError|ReadTimeoutError|timed out|RemoteDisconnected|Connection reset|Connection aborted"
    r"|Network is unreachable|No route to host|Temporary failure in name resolution|\[Errno -3\]"
    r"|EOF occurred|UNEXPECTED_EOF"
)
TEMPORARY_HTTP_CODES = {403, 408, 429}


def classify(entry):
    if entry["status"] == "timeout":
        return NETWORK

    info = entry["info"]

    match = HTTP_ERROR.match(info)
    if match:
        code = int(match.group(1))
        if code in TEMPORARY_HTTP_CODES or code >= 500:
            return HTTP_WARNING

        return ERROR

    # The anchor name can contain words like "Connection" or "Timeout".
    if info.startswith("Anchor "):
        return ERROR

    if DNS_ERROR.search(info):
        return DNS

    if TLS_ERROR.search(info):
        return ERROR

    if NETWORK_ERROR.search(info):
        return NETWORK

    # For example a missing anchor or an unauthorized request.
    return ERROR


def annotate(level, entry):
    # Sphinx writes the file name relative to the doc/ directory.
    print(f"::{level} file=doc/{entry['filename']},line={entry['lineno']}::{entry['uri']}: {entry['info']}")


def main():
    failed = []
    with open(sys.argv[1], encoding="utf-8") as fd:
        for line in fd:
            entry = json.loads(line)
            if entry["status"] in ("broken", "timeout"):
                failed.append((classify(entry), entry))

    if not failed:
        print("::error::The link check failed, but no link failed. Check the output of Sphinx.")
        sys.exit(1)

    hosts = {urlsplit(entry["uri"]).hostname for kind, entry in failed if kind in (NETWORK, DNS)}
    runner_problem = len(hosts) >= RUNNER_PROBLEM_MIN_HOSTS

    errors = 0
    for kind, entry in failed:
        if kind == ERROR or (kind == DNS and not runner_problem):
            errors += 1
            annotate("error", entry)
        else:
            annotate("warning", entry)

    if runner_problem:
        print(
            f"::warning::Links to {len(hosts)} different hosts failed without a response from the server. "
            "This is most likely a network problem of the CI runner."
        )

    print(f"{len(failed)} links failed: {errors} errors, {len(failed) - errors} warnings.")
    if errors:
        sys.exit(1)


if __name__ == "__main__":
    main()

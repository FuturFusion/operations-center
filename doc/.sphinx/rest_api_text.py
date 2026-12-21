"""Extract the text of the REST API spec for the spellcheck.

Writes the titles, summaries and descriptions of doc/rest-api.yaml to a text
file. Models from other projects, for example Incus, are skipped.
"""

import sys

import yaml

OWN_PACKAGE = "github.com/FuturFusion/operations-center/"
TEXT_KEYS = ("title", "summary", "description")


def collect(node, out):
    if isinstance(node, dict):
        for key, value in node.items():
            if key in TEXT_KEYS and isinstance(value, str):
                out.append(value)
            else:
                collect(value, out)
    elif isinstance(node, list):
        for item in node:
            collect(item, out)


def main(source, target):
    with open(source, encoding="utf-8") as f:
        spec = yaml.safe_load(f)

    out = []
    collect(spec.get("info", {}), out)
    collect(spec.get("paths", {}), out)
    collect(spec.get("responses", {}), out)
    for definition in spec.get("definitions", {}).values():
        if definition.get("x-go-package", "").startswith(OWN_PACKAGE):
            collect(definition, out)

    with open(target, "w", encoding="utf-8") as f:
        f.write("\n\n".join(out) + "\n")


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2])

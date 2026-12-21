# Writing style

These rules apply to all user-facing text: the documentation in `doc/`, the
CLI help, the labels and hints in the web UI and the REST API descriptions.
They also apply to code comments.

## Terms

The {doc}`glossary </reference/glossary>` is the source of truth for terms.

* Use the term from the glossary. Do not switch to a synonym for variety.
* If a new concept needs a name, add it to the glossary in the same change.
* Do not rename an identifier (a CLI command, a flag, an API path or a JSON
  field) only to match a term. Mention the identifier in the glossary entry
  instead.
* Keep the glossary readable for users. Put rules for writers on this page,
  not in the glossary entries.

Rules for specific terms:

* Write "Operations Center" with capital letters and without an article.
* Write "Hypervisor OS server" on the first use of "server" in a page. Do not
  use "node", "machine", "system" or "instance" for a server.
* Write "IncusOS" only for the upstream project, for example its image
  downloader. Link to the
  [Hypervisor OS documentation](https://docs.futurfusion.io/hypervisor-os/main/),
  not to the IncusOS documentation.
* Write "Incus cluster" where the text also talks about the Operations Center
  cluster. Do not write "OC cluster".
* Write status values and other literal values in lowercase and in backticks,
  for example `ready`.
* Use the vendor spelling of product names: GitHub, macOS, NVMe, LINSTOR,
  Secure Boot, OpenTofu.
* Use these verbs: power off, pre-register, clean up, back up, log in, log
  out. The nouns are cleanup, backup and login.

## Language

* Use simple English. Assume the reader is not a native speaker.
* Use American English, for example "canceled", "behavior" and "recognize".
* Write short sentences. One idea per sentence.
* Avoid nested clauses, long chains of "which", "that" or "whereby" and
  indirect phrasing.
* Prefer the active voice. Write "The function returns an error", not "An
  error is returned by the function".
* Avoid idioms, slang and metaphors. Write "This fails if the file is
  missing", not "This blows up when the file is gone".
* Expand an abbreviation on its first use on each page. Avoid jargon.
* Do not use dashes as punctuation. This includes " - ", "–" and "—". Use a
  period, a comma or a colon instead.
* Put the most important information first.
* Explain why, not only what.

```text
Bad:  Whereby the connection, once established, is subsequently utilized for polling.
Good: Open the connection once. Reuse it for polling.
```

## Documentation

* A page title matches its label in the table of contents.
* Use sentence case for headings, for example "Deploy a cluster".
* Write literal values, commands, flags and fields in backticks.
* Link to other pages with relative Markdown links, for example
  `[token](token.md)`.
* The documentation must pass `make doc-lint` and `make doc-spellcheck`.
  Add new technical words to `doc/.wordlist.txt`.

## Web UI

* Use sentence case for all labels, buttons, headings, column headers and
  dialog titles, for example "Delete cluster?". Product and feature names keep
  their capital letters, for example "Operations Center" and "Secure Boot".
* A label names the field. Put explanations into a hint below the field, not
  into the label.
* Add a hint to every field whose meaning or format is not obvious. If the REST
  API description of the field explains it, reuse that text.
* Use the same label for the same field on all pages.
* The confirm button of a dialog names the action, for example "Cancel
  operation", not "OK" or "Cancel".

## CLI help

* `Short` is a verb phrase. It starts with a capital letter and has no period,
  for example "Add a provisioning token".
* `Long` starts with the `Short` text as a sentence. It then explains what the
  command does, which preconditions apply and what the side effects are. Do
  not only repeat `Short`.
* A command that takes a file or arguments with a special format has an
  `Example`.
* A flag description starts with a capital letter and has no period. It lists
  the allowed values, for example `Type of the image (iso|raw)`.
* A `--force` flag says which checks it skips.
* Argument placeholders are lowercase kebab case, for example
  `<token-uuid>` or `<cluster-name>`.
* Name other commands with their full path, for example
  `operations-center provisioning cluster resync`.

## REST API descriptions

The REST API reference is generated from the `swagger:` comments in
`internal/api` and the doc comments of the types in `shared/api`. Run
`make update-api` after a change.

* Refer to fields by their JSON name, not by their Go name.
* Do not mention Go types or Go packages.
* List the allowed values of every enumeration.
* Describe the default value and the effect of an empty value.

## Behavior changes

A change that affects users updates the documentation, the CLI help and the
web UI text in the same commit.

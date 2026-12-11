---
name: adr
description: Create or update an Architecture Decision Record in docs/architecture/decisions following this repository's format. Use for CP-04, or whenever a design decision is made, changed or superseded.
---

# ADR

## Steps

1. List `docs/architecture/decisions/`; the next number is the highest `NNNN` plus one
   (currently `0012`).
2. Read two recent ADRs (for example `0010-…` and `0011-timeout-design.md`) and mirror
   their tone and depth.
3. Create `docs/architecture/decisions/NNNN-short-kebab-slug.md` with the template below.
4. Add a row to the table in `docs/architecture/decisions/index.md`:
   `| [NNNN](NNNN-short-kebab-slug.md) | Title | Status |`.
5. Commit the ADR and the index row together.

## Template

Keep the two blank lines before each `##` heading and wrap prose at about 100 columns.

```markdown
# N. Title: chosen option over alternative

Date: YYYY-MM-DD


## Status

Accepted


## Context

The problem, the forces at play, and the options considered (bullet list with bold names).
State facts about Terraform and the existing code that constrain the choice.


## Decision

What was decided, in the present tense. Cover each rule precisely enough to implement and
test it. Use tables or short code blocks for formats and naming rules.


## Consequences

What becomes easier, harder or impossible. Compatibility impact, limitations, follow-ups.
```

Status values used here: `Accepted`, `Undecided`, or `Superseded by [NNNN](file.md)`.
The title number `N` is unpadded and matches the file number.

## Content checklist for the multi-spec ADR (issue #5, CP-04)

- Manifest: `OPENAPI_MANIFEST`, version field and validation, YAML/JSON, local paths
  resolved relative to the manifest file, HTTP(S) specs.
- Naming: deterministic type names, prefix rules, collision detection and error text.
- Service ownership registry and its interfaces.
- Alias configuration (`service`, URL, credentials) and resource routing.
- Fail-closed diagnostics before any HTTP request.
- Legacy `OPENAPI_SPEC` mode unchanged; behaviour when both variables are set.
- Explicit statement that aliases share one schema.
- Deviations from the illustrative YAML/HCL in issue #5, each with its reason.

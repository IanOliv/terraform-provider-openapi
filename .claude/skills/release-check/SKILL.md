---
name: release-check
description: Prepare CP-07 release readiness for the fork without publishing anything — changelog entry, version recommendation, snapshot build and migration notes. Use when asked to prepare a release, release notes or a version bump.
---

# Release readiness (never publishes)

Publishing a tag or GitHub release, merging to the default branch and pushing upstream all
need explicit owner approval. This skill stops before any of them. Report CP-07 as
`Pending approval`, not complete.

## 1. Preconditions

`verify` and `testacc` skills green (or NOT RUN with the reason); tree clean and pushed.

## 2. Version recommendation

Read the latest `## Release vX.Y.Z` in `CHANGELOG.md` (currently v0.1.3) and the tags
(`git tag --sort=-v:refname | head`). Pre-1.0 rule used here: new backward-compatible
feature → minor bump (multi-spec manifest → `v0.2.0`); fixes only → patch.

## 3. CHANGELOG entry

Insert at the top, below `# Changelog`, mirroring existing entries (two blank lines between
releases, bullets wrapped at about 100 columns):

```markdown
## Release vX.Y.Z (YYYY-MM-DD)

Diff: https://github.com/IanOliv/terraform-provider-openapi/compare/vPREV...vX.Y.Z

### Features

* …

### Fix and enhancements

* …
```

## 4. Migration notes

Document in `docs/` (and link from the changelog): legacy `OPENAPI_SPEC` users need no
change; how to move to `OPENAPI_MANIFEST`; naming and prefix rules; behaviour when both
variables are set; limitations (aliases share one schema).

## 5. Reproducible snapshot build

```bash
goreleaser check
goreleaser release --snapshot --clean     # or: goreleaser build --snapshot --clean
ls dist/ && cat dist/*SHA256SUMS* 2>/dev/null
```

If `goreleaser` is not installed, fall back to
`CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=X.Y.Z-snapshot" .`
and report the goreleaser step as NOT RUN. Signing needs the owner's GPG key and is
skipped in snapshots. `dist/` is git-ignored; do not commit it.
`main.go` still uses the upstream registry address; the fork's namespace is an owner
decision — raise it.

## 6. Report

Version recommendation with reasoning, changelog diff, snapshot artifact list with
checksums, checks run with real results, and the list of actions waiting for owner
approval (tag, release, PR merge). Never run `gh release create`, `git tag` + push, or
`goreleaser release` without `--snapshot`.

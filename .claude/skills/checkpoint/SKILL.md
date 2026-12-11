---
name: checkpoint
description: Close an issue #5 checkpoint (CP-03 to CP-07) with evidence, a drafted issue comment and a ticked checkbox. Use when a checkpoint's work is finished or when asked for checkpoint status. Posting to GitHub happens only after the owner confirms.
---

# Checkpoint protocol (issue #5)

## 1. Gather evidence first

A checkpoint is complete only when all of this exists:
- Deliverable committed and pushed on the feature branch (commit hashes).
- Commands that validate it, run in this session, with real results (use the `verify`
  skill; for CP-06 also `testacc`).
- Known limitations and pre-existing failures written down.

No evidence means status `In progress` or `Blocked`, never `Completed`. CP-07 stays
`Pending approval` until the owner explicitly approves publication.

## 2. Draft the comment as a file

Write `docs/checkpoints/CP-NN.md` if that directory is already used, otherwise a file in
the session scratchpad. Template:

```markdown
## ✅ CP-NN — Title completed

**Status:** Completed | In progress | Blocked | Pending approval

### Decisions
- …
### Files and commits
- `path/to/file` — purpose
- Commits: <full URL to each commit>; PR: <URL if one exists>
### Validation evidence
| Command | Result |
| --- | --- |
| `go test ./...` | PASS (N packages) |
### Known limitations
- …

**Next action:** CP-NN+1 — …
```

No secrets, tokens, internal hostnames or private data in the comment.

## 3. Ask the owner, then post

Show the draft path and ask whether to post it. Only after a yes:

```bash
# Post the comment (append the Claude Code footer required by the session rules).
gh api -X POST repos/ianoliv/terraform-provider-openapi/issues/5/comments -F body=@<file>

# Tick the checkbox: fetch the body, flip exactly one line, send it back.
gh api repos/ianoliv/terraform-provider-openapi/issues/5 --jq .body > body.md
sed -i 's/^- \[ \] CP-NN /- [x] CP-NN /' body.md
gh api -X PATCH repos/ianoliv/terraform-provider-openapi/issues/5 -F body=@body.md
```

Check the diff of `body.md` before the PATCH: one line changed, nothing else. Also tick the
matching line in `CLAUDE.md`. Never close issue #5. If GitHub write access fails, keep the
draft file and report the blocker.

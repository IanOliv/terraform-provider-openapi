---
name: verify
description: Run the full pre-commit quality gate for this Go Terraform provider. Use before every commit, before reporting work as done, and when the user says "verify", "run the checks" or "is it green".
---

# Verify (pre-commit gate)

Run in this order from the repository root. Stop at the first failure, fix, then restart
from step 1.

```bash
# 1. Formatting — must print nothing.
gofmt -s -l .

# 2. Static checks.
go vet ./...

# 3. Build.
go build ./...

# 4. Unit tests (acceptance tests skip themselves when TF_ACC is unset).
go test ./...

# 5. Lint — CI runs golangci-lint v2 with .golangci.yml; zero issues allowed.
golangci-lint run --timeout 10m ./...

# 6. Generated files — CI fails if this leaves a diff.
go generate ./... && git diff --compact-summary --exit-code
```

Notes:
- `make fmt`, `make lint` and `make test` wrap steps 1, 5 and 4.
- If `golangci-lint` is missing, `make lint` installs it; if that fails (network), report
  lint as NOT RUN.
- Frequent lint hits here: `godot` (comment must end with a period), `errcheck`,
  `forcetypeassert`, `usetesting` (use `t.Context()`, `t.TempDir()`, `t.Setenv()`),
  `unparam`.
- Acceptance tests are a separate gate: use the `testacc` skill.

## Reporting

Report a table with one row per step: command, PASS / FAIL / NOT RUN, and for failures the
first error with `file:line`.

- Only write PASS for a command that ran in this session and exited 0.
- A step that could not run is NOT RUN with the reason, never PASS.
- Failures that also exist on the untouched baseline are labelled pre-existing, with the
  evidence (for example the same test failing on `git stash` or on `origin/main`).
- Never skip, disable or delete a test to get a green result.

---
name: testacc
description: Run the Terraform acceptance tests (TestAcc*) locally against the Django mock API. Use when asked to run acceptance tests, validate plan/apply/refresh/destroy/import behaviour, or produce CP-06 evidence.
---

# Acceptance tests

## Requirements

- `terraform` CLI on `PATH` (CI matrix: 1.13, 1.14, 1.15). Check with `terraform version`.
  In cloud sessions `.claude/hooks/session-start.sh` installs it into `~/.local/bin`.
- `python3` 3.12+ with `venv` (the mock server is Django + DRF + drf-spectacular).
- Port 8000 free.

If either tool is missing, report acceptance tests as NOT RUN. Do not claim coverage.

## Run everything

```bash
make testacc
```

What it does (see `GNUmakefile`): creates `testacc/server/.venv`, installs
`testacc/server/requirements.txt`, wipes `testacc/server/db.sqlite3`, migrates, starts
`runserver 0.0.0.0:8000`, waits on `http://localhost:8000/health/`, then runs

```bash
OPENAPI_SPEC=$url/api/schema/ OPENAPI_URL=$url TF_ACC=1 go test ./... -v $(TESTARGS) -timeout 120m
```

and on exit stops the server and removes the database.

## Run one test

```bash
make testacc TESTARGS='-run TestAccWidget_basic'
```

Existing tests live in `internal/provider/provider_acc_test.go` (`TestAccWidget_basic`,
`_update`, `_disappears`, `_importState`, `_nullSize`). `TestMain` loads the spec from
`OPENAPI_SPEC` before the framework starts.

## Against an already running server

```bash
make server                                   # terminal 1: foreground server on :8000
OPENAPI_URL=http://localhost:8000 make testacc # terminal 2: skips server start/stop
```

Setting `OPENAPI_URL` makes the target skip the local server lifecycle.

## Multi-spec work (issue #5)

- New multi-service tests must use local mock APIs only (extra Django apps or Go
  `httptest` servers), never real endpoints.
- A resource/service mismatch test must assert that zero requests reached the mock.
- Keep the legacy `OPENAPI_SPEC` widget tests passing unchanged.

## Cleanup and troubleshooting

- Leftovers: `rm -f testacc/server/db.sqlite3`; the venv is kept on purpose.
- "Waiting for server....." forever: port 8000 is busy or pip install failed; run
  `make server` to see the error. Stop only a server you started.
- Report exact commands and real results (pass/fail counts, duration).

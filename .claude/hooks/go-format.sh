#!/usr/bin/env bash
# PostToolUse(Edit|Write|MultiEdit): gofmt the edited Go file, then vet its package.
command -v jq >/dev/null 2>&1 || exit 0
f=$(jq -r '.tool_input.file_path // empty' 2>/dev/null) || exit 0
case "$f" in *.go) ;; *) exit 0 ;; esac
[ -f "$f" ] || exit 0
command -v gofmt >/dev/null 2>&1 || exit 0

if ! out=$(gofmt -s -w "$f" 2>&1); then
  printf 'gofmt failed for %s:\n%s\n' "$f" "$out" >&2
  exit 2
fi

command -v go >/dev/null 2>&1 || exit 0
dir=$(dirname "$f")
# Only vet files that belong to a Go module.
( cd "$dir" && [ -n "$(go env GOMOD 2>/dev/null)" ] && [ "$(go env GOMOD)" != "/dev/null" ] ) || exit 0
if ! out=$(cd "$dir" && timeout 50 go vet . 2>&1); then
  rc=$?
  [ "$rc" -eq 124 ] && exit 0  # Timeout: do not block.
  printf 'go vet failed for package %s:\n%s\n' "$dir" "$(printf '%s' "$out" | tail -n 30)" >&2
  exit 2
fi
exit 0

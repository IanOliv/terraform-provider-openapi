#!/usr/bin/env bash
# Stop: if Go files changed, build and test the changed packages. Never loops.
command -v jq >/dev/null 2>&1 || exit 0
input=$(cat)
active=$(printf '%s' "$input" | jq -r '.stop_hook_active // false' 2>/dev/null) || exit 0
[ "$active" = "true" ] && exit 0
command -v go >/dev/null 2>&1 || exit 0
cd "${CLAUDE_PROJECT_DIR:-.}" 2>/dev/null || exit 0
git rev-parse --is-inside-work-tree >/dev/null 2>&1 || exit 0

changed=$( { git diff --name-only HEAD 2>/dev/null; git ls-files --others --exclude-standard 2>/dev/null; } \
  | grep -E '\.go$' | sort -u)
[ -n "$changed" ] || exit 0

pkgs=$(printf '%s\n' "$changed" | while IFS= read -r f; do
  d=$(dirname "$f"); [ -d "$d" ] && echo "./$d"
done | sort -u | tr '\n' ' ')
[ -n "$pkgs" ] || exit 0

fail() {
  printf 'verify-on-stop: %s failed. Fix it or report the failure honestly before finishing.\n%s\n' \
    "$1" "$(printf '%s' "$2" | tail -n 40)" >&2
  exit 2
}

out=$(timeout 60 go build ./... 2>&1); rc=$?
[ "$rc" -eq 124 ] && exit 0
[ "$rc" -ne 0 ] && fail "go build ./..." "$out"

# TF_ACC is unset so acceptance tests are skipped here.
# shellcheck disable=SC2086
out=$(env -u TF_ACC timeout 90 go test $pkgs 2>&1); rc=$?
[ "$rc" -eq 124 ] && exit 0
[ "$rc" -ne 0 ] && fail "go test $pkgs" "$out"
exit 0

#!/usr/bin/env bash
# PreToolUse(Edit|Write|MultiEdit): protect files that must not be hand-edited.
command -v jq >/dev/null 2>&1 || exit 0
f=$(jq -r '.tool_input.file_path // empty' 2>/dev/null) || exit 0
[ -n "$f" ] || exit 0
root="${CLAUDE_PROJECT_DIR:-$(pwd)}"
rel="${f#"$root"/}"
case "$rel" in
  LICENSE)
    echo "Blocked: LICENSE (MPL-2.0) must not be modified." >&2; exit 2 ;;
  go.sum)
    echo "Blocked: do not edit go.sum by hand; run 'go mod tidy'." >&2; exit 2 ;;
  .github/workflows/release.yml)
    echo "Blocked: the release workflow needs explicit owner approval to change." >&2; exit 2 ;;
esac
exit 0

#!/usr/bin/env bash
# PreToolUse(Bash): block destructive or publishing commands. Fail-open on bad input.
command -v jq >/dev/null 2>&1 || exit 0
cmd=$(jq -r '.tool_input.command // empty' 2>/dev/null) || exit 0
[ -n "$cmd" ] || exit 0

block() { echo "Blocked by .claude/hooks/guard-bash.sh: $1" >&2; exit 2; }

# Drop quoted strings (commit messages, grep patterns), then split on command separators
# so each rule only sees one simple command.
while IFS= read -r seg; do
  case "$seg" in
    *git*push*)
      if echo "$seg" | grep -Eq '(^|[[:space:]])git([[:space:]]+-[^[:space:]]+([[:space:]]+[^-][^[:space:]]*)?)*[[:space:]]+push([[:space:]]|$)'; then
        echo "$seg" | grep -Eq '[[:space:]](--force(-with-lease|-if-includes)?(=[^[:space:]]*)?|-[a-zA-Z]*f[a-zA-Z]*)([[:space:]]|$)' \
          && block "force push is not allowed (no history rewrites)."
        echo "$seg" | grep -Eq '[[:space:]]\+[^[:space:]]+' \
          && block "force push via +refspec is not allowed."
        echo "$seg" | grep -Eq '[[:space:]]upstream([[:space:]]|$)' \
          && block "pushing to the upstream remote is not allowed."
        echo "$seg" | grep -Eq 'republique-et-canton-de-geneve' \
          && block "pushing to the upstream repository is not allowed."
        echo "$seg" | grep -Eq '[[:space:]]([^[:space:]]*:)?(refs/heads/)?(main|master)([[:space:]]|$)' \
          && block "pushing to main/master needs explicit owner approval."
      fi
      ;;
  esac
  echo "$seg" | grep -Eq '(^|[[:space:]])gh[[:space:]]+release[[:space:]]+create([[:space:]]|$)' \
    && block "publishing a GitHub release needs explicit owner approval."
  if echo "$seg" | grep -Eq '^[[:space:]]*([^[:space:]]*/)?goreleaser([[:space:]]+release)?([[:space:]]|$)' \
     && ! echo "$seg" | grep -Eq '^[[:space:]]*([^[:space:]]*/)?goreleaser[[:space:]]+(build|check|healthcheck|--version|-v|--help|completion)([[:space:]]|$)'; then
    echo "$seg" | grep -Eq '[[:space:]]--snapshot([[:space:]]|$)' \
      || block "goreleaser release is only allowed with --snapshot."
  fi
  echo "$seg" | grep -Eq '(^|[[:space:]])git[[:space:]]+reset[[:space:]]+(.*[[:space:]])?--hard([[:space:]]|$)' \
    && block "git reset --hard discards work; ask the owner first."
  echo "$seg" | grep -Eq '(^|[[:space:]])git[[:space:]]+clean[[:space:]]+(.*[[:space:]])?(-[a-zA-Z]*f[a-zA-Z]*|--force)([[:space:]]|$)' \
    && block "git clean -f deletes untracked work; ask the owner first."
  echo "$seg" | grep -Eq '(^|[[:space:]])git[[:space:]]+(checkout|restore)[[:space:]]+(--[[:space:]]+)?\.([[:space:]]|$)' \
    && block "discarding the whole working tree; ask the owner first."
  echo "$seg" | grep -Eq '(^|[[:space:]])git[[:space:]]+(filter-branch|filter-repo)([[:space:]]|$)' \
    && block "history rewriting is not allowed."
  echo "$seg" | grep -Eq '(^|[[:space:]])git[[:space:]]+branch[[:space:]]+(.*[[:space:]])?-D[[:space:]]+(main|master)([[:space:]]|$)' \
    && block "deleting the default branch is not allowed."
done < <(printf '%s\n' "$cmd" | sed -E "s/'[^']*'/ Q /g; s/\"[^\"]*\"/ Q /g" | sed -E 's/(&&|\|\||;|\|)/\n/g')
exit 0

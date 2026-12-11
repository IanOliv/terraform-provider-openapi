#!/usr/bin/env bash
# SessionStart: warm the module cache, ensure terraform in cloud sessions, print status.
# Always exits 0.
cd "${CLAUDE_PROJECT_DIR:-.}" 2>/dev/null || exit 0
TF_VERSION="1.14.3"
BIN="$HOME/.local/bin"
export PATH="$BIN:$PATH"

# Warm the Go module cache without blocking the session.
if command -v go >/dev/null 2>&1; then
  (nohup go mod download >/dev/null 2>&1 &) 2>/dev/null
fi

# Install the terraform CLI only in Claude Code cloud sessions.
if [ "${CLAUDE_CODE_REMOTE:-}" = "true" ] && ! command -v terraform >/dev/null 2>&1; then
  if command -v curl >/dev/null 2>&1 && command -v unzip >/dev/null 2>&1; then
    arch=$(uname -m); case "$arch" in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; esac
    tmp=$(mktemp -d 2>/dev/null) && {
      url="https://releases.hashicorp.com/terraform/${TF_VERSION}/terraform_${TF_VERSION}_linux_${arch}.zip"
      if curl -fsSL --max-time 90 -o "$tmp/tf.zip" "$url" 2>/dev/null \
         && unzip -oq "$tmp/tf.zip" terraform -d "$tmp" 2>/dev/null; then
        mkdir -p "$BIN" && mv "$tmp/terraform" "$BIN/terraform" && chmod +x "$BIN/terraform"
      fi
      rm -rf "$tmp"
    }
  fi
fi

# Persist PATH for later Bash calls in this session.
if [ -n "${CLAUDE_ENV_FILE:-}" ] && [ -x "$BIN/terraform" ]; then
  grep -qs "$BIN" "$CLAUDE_ENV_FILE" || echo "export PATH=\"$BIN:\$PATH\"" >> "$CLAUDE_ENV_FILE" 2>/dev/null
fi

gov=$(go version 2>/dev/null | awk '{print $3}'); tfv=$(terraform version 2>/dev/null | head -n1)
lint=$(golangci-lint version 2>/dev/null | grep -Eo 'version [^ ]+' | head -n1)
branch=$(git branch --show-current 2>/dev/null)
cp=$(grep -m1 -E '^- \[ \] CP-' CLAUDE.md 2>/dev/null | sed 's/^- \[ \] //')
echo "go: ${gov:-missing}"
echo "terraform: ${tfv:-missing (acceptance tests cannot run)}"
echo "golangci-lint: ${lint:-missing (make lint installs it)}"
echo "branch: ${branch:-unknown}"
echo "issue #5 next checkpoint: ${cp:-none open}"
exit 0

#!/bin/bash
# Stop hook: formats uncommitted Go files, then checks lint, go.mod and the order of new migrations.
# Runs only on unpushed work (local commits and working tree). Sends the agent back once.
set -uo pipefail

INPUT=$(cat)
# cwd follows Claude into a worktree, CLAUDE_PROJECT_DIR does not.
ROOT=$(git -C "$(printf '%s' "$INPUT" | jq -r '.cwd // "."')" rev-parse --show-toplevel 2>/dev/null)
grep -qs '^module github.com/checkmarble/marble-backend$' "$ROOT/go.mod" || ROOT=${CLAUDE_PROJECT_DIR:-.}
cd "$ROOT" || exit 0
[ "$(printf '%s' "$INPUT" | jq -r '.stop_hook_active // false')" = true ] && exit 0

OLDEST=$(git rev-list --reverse HEAD --not --remotes 2>/dev/null | head -1)
BASE=$(git rev-parse --verify --quiet "${OLDEST:-HEAD}${OLDEST:+^}") || exit 0
UNTRACKED=$(git ls-files --others --exclude-standard)
CHANGED=$({ git diff --name-only --no-renames "$BASE"; printf '%s\n' "$UNTRACKED"; } | sort -u)

ERRORS=""
fail() {
  ERRORS="$ERRORS

## $1
$(printf '%s\n' "$2" | head -50)"
}

check_go() {
  # The inherited PATH may hold another checkout's tool versions, or none (desktop app, IDE).
  MISE=$(command -v mise || ls /opt/homebrew/bin/mise "$HOME/.local/bin/mise" 2>/dev/null | head -1)
  [ -n "$MISE" ] && PATH="$("$MISE" bin-paths 2>/dev/null | tr '\n' ':')$PATH"
  PATH="$PATH:/usr/local/go/bin:/opt/homebrew/bin"
  command -v go >/dev/null || { echo "stop-check: go not found, Go checks skipped" >&2; return; }

  # Without a file argument, fmt rewrites the whole repo.
  { git diff --name-only --diff-filter=d HEAD; printf '%s\n' "$UNTRACKED"; } | grep '\.go$' | sort -u |
    tr '\n' '\0' | xargs -0 -r golangci-lint fmt -E gofumpt >/dev/null 2>&1

  OUT=$(golangci-lint run --allow-parallel-runners --timeout=3m --show-stats=false --output.text.colors=false ./... 2>&1)
  RC=$?
  # 1 means findings. Anything above, or unreadable export data, means golangci-lint is missing, too old or timed out.
  if [ $RC -gt 1 ] || printf '%s' "$OUT" | grep -q 'could not load export data'; then
    OUT=$(go vet ./... 2>&1)
    RC=$?
  fi
  [ $RC -ne 0 ] && fail "lint" "$OUT"

  # Also exits 1 when offline: only a diff is a finding.
  OUT=$(go mod tidy -diff 2>/dev/null)
  [ -n "$OUT" ] && fail "go.mod is not tidy, run: go mod tidy" "$OUT"
}
printf '%s\n' "$CHANGED" | grep -qE '(\.go|^go\.(mod|sum))$' && check_go

DIR=repositories/migrations
LATEST=$(git ls-tree --name-only origin/main "$DIR/" 2>/dev/null | sed -n 's#.*/\([0-9]*\)_.*\.sql$#\1#p' | sort -n | tail -1)
for f in $(printf '%s\n' "$CHANGED" | grep "^$DIR/.*\.sql$"); do
  [ -f "$f" ] || continue
  git cat-file -e "origin/main:$f" 2>/dev/null && continue
  v=$(basename "$f")
  v=${v%%_*}
  if ! printf '%s' "$v" | grep -qE '^[0-9]{14}$'; then
    fail "migration name" "$f: the version must be 14 digits (YYYYMMDDHHMMSS)"
  elif [ -z "$LATEST" ]; then
    fail "migration order" "$f: this clone has no origin/main to compare with, run: git fetch origin main:refs/remotes/origin/main"
  elif [ "$v" -le "$LATEST" ]; then
    fail "migration order" "$f: rename it to a version after $LATEST, the latest on origin/main (if you applied it locally, roll it back before renaming)"
  fi
done

[ -z "$ERRORS" ] && exit 0
jq -n --arg r "Checks failed. Fix these before finishing:$ERRORS" '{decision: "block", reason: $r}'

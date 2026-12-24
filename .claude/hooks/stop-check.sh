#!/bin/bash
# UserPromptSubmit hook ("start"): records the working tree.
# Stop hook: formats the Go files changed since, then checks lint, go.mod and migrations. Sends the agent back once.
set -uo pipefail

command -v jq >/dev/null || { echo "stop-check: jq not found, nothing is checked" >&2; exit 1; }
INPUT=$(cat)
field() { printf '%s' "$INPUT" | jq -r "$1"; }

# cwd follows Claude into a worktree, CLAUDE_PROJECT_DIR does not.
ROOT=$(git -C "$(field '.cwd // "."')" rev-parse --show-toplevel 2>/dev/null)
grep -qs '^module github.com/checkmarble/marble-backend$' "$ROOT/go.mod" || ROOT=${CLAUDE_PROJECT_DIR:-.}
cd "$ROOT" || exit 0
START="$(git rev-parse --path-format=absolute --git-common-dir)/claude-turn-$(field '.session_id // "none"')"

# Prints a tree object of the working tree, untracked files included, without touching the real index.
# Only the checked paths: git keeps a copy of what it adds, which an untracked dump or secret must not get.
snapshot() {
  local index
  index=$(mktemp)
  cp "$(git rev-parse --git-path index)" "$index"
  GIT_INDEX_FILE=$index git add -A -- '*.go' go.mod go.sum repositories/migrations 2>/dev/null
  GIT_INDEX_FILE=$index git write-tree
  rm -f "$index"
}

if [ "${1:-}" = start ]; then
  # An interrupted turn never reached Stop: keep its snapshot.
  [ -s "$START" ] || snapshot >"$START"
  exit 0
fi

[ "$(field '.stop_hook_active // false')" = true ] && exit 0
# The files of a running subagent are not finished: check when it is done.
[ "$(field 'any(.background_tasks[]?; .type | IN("subagent", "workflow", "teammate"))')" = true ] && exit 0

BEFORE=HEAD
[ -s "$START" ] && BEFORE=$(cat "$START")
rm -f "$START"
CHANGED=$(git diff --name-only --no-renames "$BEFORE" "$(snapshot)")

ERRORS=""
fail() {
  ERRORS="$ERRORS

## $1
$(printf '%s\n' "$2" | head -50)"
  [ "$(printf '%s\n' "$2" | wc -l)" -gt 50 ] && ERRORS="$ERRORS
(cut at 50 lines)"
}

check_go() {
  # The inherited PATH may hold another checkout's tool versions, or none (desktop app, IDE), and GOROOT another Go.
  unset GOROOT
  MISE=$(command -v mise || ls /opt/homebrew/bin/mise "$HOME/.local/bin/mise" 2>/dev/null | head -1)
  [ -n "$MISE" ] && PATH="$("$MISE" bin-paths 2>/dev/null | tr '\n' ':')$PATH"
  PATH="$PATH:/usr/local/go/bin:/opt/homebrew/bin"
  command -v go >/dev/null || { echo "stop-check: go not found, Go checks skipped" >&2; return; }

  # Without a file argument, fmt rewrites the whole repo.
  { git diff --name-only --diff-filter=d HEAD; git ls-files --others --exclude-standard; } | grep '\.go$' |
    grep -Fxf <(printf '%s\n' "$CHANGED") | tr '\n' '\0' | xargs -0 -r golangci-lint fmt -E gofumpt >/dev/null 2>&1

  OUT=$(golangci-lint run --allow-parallel-runners --timeout=3m --max-same-issues=0 --max-issues-per-linter=0 \
    --show-stats=false --output.text.colors=false ./... 2>&1)
  RC=$?
  # Above 1, or unreadable export data: golangci-lint is missing, too old or timed out. On code that does not
  # compile, it reports only part of the errors.
  if [ $RC -gt 1 ] || printf '%s' "$OUT" | grep -qE 'could not load export data|\(typecheck\)'; then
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
  v=$(basename "$f")
  v=${v%%_*}
  if [ ! -f "$f" ]; then
    # Not in the history of HEAD: the branch is only behind main.
    git cat-file -e "origin/main:$f" 2>/dev/null && [ -n "$(git rev-list -1 HEAD -- "$f")" ] &&
      fail "merged migration" "$f was removed or renamed, but it is on main and databases already ran it: restore it"
  elif git cat-file -e "origin/main:$f" 2>/dev/null; then
    git diff --quiet origin/main -- "$f" ||
      fail "merged migration" "$f differs from main, and databases that ran it never run it again: restore it and write a new migration"
  elif ! printf '%s' "$v" | grep -qE '^[0-9]{14}$'; then
    fail "migration name" "$f: the version must be 14 digits (YYYYMMDDHHMMSS)"
  elif [ -z "$LATEST" ]; then
    fail "migration order" "$f: this clone has no origin/main to compare with, run: git fetch origin main:refs/remotes/origin/main"
  elif [ "$v" -le "$LATEST" ]; then
    fail "migration order" "$f: rename it to a version after $LATEST, the latest on origin/main (if you applied it locally, roll it back before renaming)"
  fi
done

[ -z "$ERRORS" ] && exit 0
jq -n --arg r "Checks failed. Fix what your changes broke. If a finding comes from the user's own work in progress, report it and leave the code alone. This check does not run again, and a compile error can hide others: run the failing command yourself until it passes.$ERRORS" '{decision: "block", reason: $r}'

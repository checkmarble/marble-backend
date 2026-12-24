#!/bin/bash
# PreToolUse hook: block edits to a migration that is already on main
set -euo pipefail

FILE=$(jq -r '.tool_input.file_path // empty')
case "$FILE" in
  */repositories/migrations/*.sql) ;;
  *) exit 0 ;;
esac

NAME=$(basename "$FILE")
DIR=$(dirname "$FILE")
if ! git -C "$DIR" rev-parse --verify --quiet origin/main >/dev/null 2>&1; then
  git -C "$DIR" cat-file -e "HEAD:repositories/migrations/$NAME" 2>/dev/null || exit 0
  echo "Blocked: this clone has no origin/main, so $NAME may already be on main. Run: git fetch origin main:refs/remotes/origin/main" >&2
  exit 2
fi
git -C "$DIR" cat-file -e "origin/main:repositories/migrations/$NAME" 2>/dev/null || exit 0

echo "Blocked: $NAME is on main, so databases that ran it will never run it again, and CI stays green. Write a new migration. Only a fix for fresh installs belongs in this file: ask the user to make it." >&2
exit 2

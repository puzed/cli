#!/bin/sh
# Prints a version's section of CHANGELOG.md; fails when it has none.
#   scripts/release-notes.sh v1.2.3
set -eu
notes=$(awk -v want="## ${1#v}" '
	/^## / { on = ($0 == want || index($0, want " ") == 1); next }
	on { print }
' CHANGELOG.md | sed -e '/./,$!d')
[ -n "$notes" ] || { echo "CHANGELOG.md has no section for $1" >&2; exit 1; }
printf '%s\n' "$notes"

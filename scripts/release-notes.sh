#!/bin/sh
# Prints the CHANGELOG.md section of a release, for GoReleaser's
# --release-notes. It fails when the section is missing or empty.
#
# Usage: scripts/release-notes.sh <tag> [changelog]    (for example v0.2.0)
set -eu

tag=${1:?usage: release-notes.sh <tag> [changelog]}
changelog=${2:-CHANGELOG.md}
version=${tag#v}

notes=$(awk -v head="## [$version] - " '
	/^## \[/ { if (on) exit; on = (index($0, head) == 1); next }
	/^\[[^]]*\]: / { if (on) exit }
	on { print }
' "$changelog")

# Drop the blank lines around the notes, and fail if nothing is left.
notes=$(printf '%s\n' "$notes" | sed -e '/./,$!d')
if [ -z "$notes" ]; then
	echo "release-notes: $changelog has no non-empty section '## [$version] - <date>'" >&2
	exit 1
fi
printf '%s\n' "$notes"

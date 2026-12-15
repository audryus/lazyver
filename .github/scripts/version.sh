#!/bin/sh
# Prints the version in .lazyver.yaml, or fails when it is missing or is not
# vMAJOR.MINOR.PATCH. Every workflow reads the version through this script.
#
# Usage: version.sh [git ref]   (default: the checked out file)
set -eu

file=.lazyver.yaml
if [ -n "${1:-}" ]; then
	content=$(git show "$1:$file") || { echo "::error::Could not read $file from $1." >&2; exit 1; }
else
	content=$(cat "$file") || { echo "::error::Could not read $file." >&2; exit 1; }
fi

version=$(echo "$content" | sed -n 's/^version: *//p' | tr -d "\"' \r")
if ! echo "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || [ "$(echo "$version" | wc -l)" -ne 1 ]; then
	echo "::error file=$file::Invalid version in ${1:-$file}: '$version'." >&2
	exit 1
fi
echo "$version"

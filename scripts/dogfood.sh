#!/usr/bin/env bash
# Runs Bunpō's own tests through Bunpō, one machine's share at a time. Each
# Go package with tests is one unit to Bunpō, named by its import path.
#
#   scripts/dogfood.sh packages     print every package import path with tests
#   BUNPO_INDEX=0 BUNPO_TOTAL=2 scripts/dogfood.sh
#                                   split, run this machine's share, record
set -euo pipefail

packages() {
	go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./...
}

if [ "${1:-}" = packages ]; then
	packages
	exit 0
fi

packages | bunpo split >mine.txt

mine=()
while IFS= read -r pkg; do mine+=("$pkg"); done <mine.txt

# Given no packages, go test would test the current directory instead.
if [ "${#mine[@]}" -eq 0 ]; then
	bunpo record
	exit 0
fi

# -count=1, because a cached result reports ~0 ms.
rm -f times.txt
status=0
go test -race -count=1 -json "${mine[@]}" | go run scripts/bunpo_times.go times.txt || status=$?

bunpo record --format lines times.txt
exit "$status"

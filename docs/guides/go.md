# Bunpō with Go

Bunpō splits your Go packages across parallel GitHub Actions machines by how
long each took last time, and checks that every package was assigned exactly
once. This guide sets it up for `go test` in one workflow file.

The first run has no timings yet, so packages are dealt out evenly. From the
second run on, each machine gets a balanced share.

## What you need

- Go 1.23 or later (for `maps.Keys` and `slices.Sorted` in the helper script).
- Full Go import paths from
  `go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./...`,
  so the root package, `internal/` packages, and packages with only external
  `_test` files pass straight to `go test` with no path translation.
- `-count=1` on `go test`, because cached results report ~0 ms and would
  flatten future splits (`go test -json` reports each package's test-binary
  `Elapsed` time, excluding shared parallel compilation).
- The `//go:build ignore` helper below, which needs no `jq` and stays
  invisible to `go list ./...`, `go vet ./...`, and `go test ./...`.

Save this helper as `tool/bunpo_times.go`:

```go
//go:build ignore

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
)

func main() {
	started, done := map[string]bool{}, map[string]string{}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var ev struct {
			Action, Package, Test, Output string
			Elapsed                       float64
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.Action == "output" || ev.Action == "build-output" {
			_, _ = os.Stdout.WriteString(ev.Output)
		}
		if ev.Package == "" || ev.Test != "" {
			continue
		}
		switch ev.Action {
		case "start":
			started[ev.Package] = true
		case "pass":
			done[ev.Package] = fmt.Sprintf("%d", max(0, int64(math.Round(ev.Elapsed*1000))))
		case "fail":
			done[ev.Package] = "-"
		}
	}
	for pkg := range started {
		if _, ok := done[pkg]; !ok {
			os.Exit(1)
		}
	}
	if sc.Err() != nil || len(done) == 0 || len(os.Args) != 2 {
		os.Exit(1)
	}
	var b strings.Builder
	for _, pkg := range slices.Sorted(maps.Keys(done)) {
		fmt.Fprintf(&b, "%s %s\n", pkg, done[pkg])
	}
	tmp := os.Args[1] + ".tmp"
	if os.WriteFile(tmp, []byte(b.String()), 0o644) != nil || os.Rename(tmp, os.Args[1]) != nil {
		os.Exit(1)
	}
}
```

## The workflow

Save this as `.github/workflows/tests.yml`:

```yaml
name: Tests

on:
  push:
    branches: [main]
  pull_request:

# "shell: bash" turns on pipefail, so a failing go list or go test in a
# pipeline fails the step instead of passing silently.
defaults:
  run:
    shell: bash

jobs:
  test:
    strategy:
      fail-fast: false
      matrix:
        machine: [0, 1, 2, 3]
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version-file: go.mod
      - uses: nuggocto/bunpo@v0
      - uses: actions/cache/restore@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.sha }}
          restore-keys: bunpo-timings-
      - name: Run this machine's tests
        env:
          INDEX: ${{ strategy.job-index }}
          TOTAL: ${{ strategy.job-total }}
        run: |
          go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./... | bunpo split --index "$INDEX" --total "$TOTAL" > mine.txt
          mine=()
          while IFS= read -r pkg; do mine+=("$pkg"); done < mine.txt

          # Given no packages, go test would test the current directory.
          if [ "${#mine[@]}" -eq 0 ]; then
            bunpo record --index "$INDEX"
            exit 0
          fi

          rm -f bunpo-times.txt
          status=0
          go test -count=1 -json "${mine[@]}" | go run tool/bunpo_times.go bunpo-times.txt || status=$?
          bunpo record --index "$INDEX" --format lines bunpo-times.txt
          exit "$status"
      - if: ${{ !cancelled() }}
        uses: actions/upload-artifact@v7
        with:
          name: bunpo-${{ strategy.job-index }}
          path: |
            .bunpo/manifest-*.json
            .bunpo/report-*.json
          include-hidden-files: true

  bunpo:
    needs: test
    if: ${{ !cancelled() }}
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version-file: go.mod
          cache: false
      - uses: nuggocto/bunpo@v0
      - uses: actions/cache/restore@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.sha }}
          restore-keys: bunpo-timings-
      - uses: actions/download-artifact@v8
        with:
          pattern: bunpo-*
          path: .bunpo
          merge-multiple: true
      - name: Verify the assignment
        run: go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./... | bunpo verify
      - name: Merge timings
        run: bunpo merge
      - if: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.test.result == 'success' }}
        uses: actions/cache/save@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.run_id }}-${{ github.run_attempt }}
```

## How it works

- **Each `test` machine** restores the timing file, lists every package with
  tests using `go list`, and runs `bunpo split` to get its share in `mine.txt`.
  It pipes `go test -count=1 -json "${mine[@]}"` into `tool/bunpo_times.go`,
  which prints normal test output while writing `bunpo-times.txt`, and passes
  that file to `bunpo record --format lines`. Because `shell: bash` turns on
  `pipefail`, a failing test or build still sets `status` non-zero and fails
  the job after timings are recorded.
- **A machine with no packages** skips `go test`, which would otherwise test
  the current directory, and records an empty report.
- **The `bunpo` job** collects every machine's files. `bunpo verify` checks
  that all machines split the same package list and that each package was
  assigned exactly once. `bunpo merge` folds the times into the timing file
  and fails if a machine's report is missing.
- **Only passing `main` runs save timings.** Pull requests read them and never
  overwrite them, and failed `main` runs leave the previous cache intact so
  re-running a failed shard does not hit timings saved by the same run. Each
  save uses a new cache key, and `restore-keys` picks the newest.

Change `machine: [0, 1, 2, 3]` to use more or fewer machines. The actions are
shown by tag; if you pin `nuggocto/bunpo` to a commit SHA, also pass
`with: version: v0.3.1` (matching that commit's tag) so the installed binary is
pinned too.

## Common setups

- **Race detector (`-race`).** Add `-race` to `go test` (needs cgo on Linux;
  not on macOS). The race runtime sleeps for about 1 s at exit
  (`GORACE=atexit_sleep_ms`, default `1000`) so late race reports can print,
  and `Elapsed` includes it automatically.
- **Build tags (`-tags`).** Pass the exact same `-tags=...` flag to `go list`
  (in both `test` and `bunpo` jobs) and to `go test`, so discovery and
  execution see the same packages.
- **Multiple modules and `go.work`.** In a workspace with a `go.work` file and
  no root `go.mod`, `./...` fails at the workspace root; replace `./...` in
  `go list` with each module's pattern (such as `./moda/... ./modb/...`).
  Because identifiers are full import paths, packages across modules stay
  distinct and `go test` runs them directly. For independent modules without
  `go.work`, run one split workflow per module with `working-directory`,
  prefix every `.bunpo/` path in `uses:` steps with that directory, and use
  distinct cache and artifact prefixes.
- **Running a subset with `-run`.** Pass `-run=...` to `go test`. Packages
  with no matching tests still report `pass` with ~2 ms `Elapsed`, so use a
  separate timing cache prefix (such as `bunpo-unit-timings-`) so subset runs
  do not overwrite full-suite timings.
- **Coverage.** Pass `-coverprofile=coverage-$INDEX.out` to `go test` on each
  machine, upload each file as an artifact, and concatenate them in the final
  job while keeping only the first `mode:` line (`head -n 1` of one file, then
  `tail -n +2` of each) rather than checking per-machine thresholds. This
  works because the machines test disjoint packages.
- **Busy queues, re-runs, and concurrent pushes (`bunpo plan`).** If another
  `main` run saves newer timings while a shard is queued or before you click
  "Re-run failed jobs", the late shard restores a different cache and `verify`
  fails. To freeze one split for the whole workflow, add an upfront `plan` job
  that restores `.bunpo/timings.json`, runs `bunpo plan --total M`, and uploads
  `.bunpo/plan.json` and `.bunpo/timings.json` with `include-hidden-files: true`;
  download that artifact into `.bunpo` on each `test` machine and run
  `bunpo split --index "$INDEX" --plan`, and download the same snapshot in the
  final job before `bunpo merge`.

## Live queue

Requires **Bunpō 0.1.0 or later**. If your machines drift unpredictably in speed, start
at different times, or can be preempted, run Bunpō in live-queue mode against
`bunpo-server` or the Cloudflare Worker instead of static splitting. Prefer
static splitting when machines are equal and start together, in repositories
that accept fork pull requests, or when your suite has very slow per-batch
startup.

GitHub Actions withholds secrets from fork pull requests, so this workflow
fails on forks with a missing-token error, which is the safe outcome. Use the
static workflow above if your repository accepts fork pull requests, and never
add an `if:` condition that can skip the required `bunpo` job, because GitHub
counts a skipped required check as passed.

If a machine is killed mid-run, its own `test` matrix job stays red in GitHub
Actions even when the remaining machines finish the build cleanly. Make the
`bunpo` job your required branch-protection check rather than the `test` matrix
jobs, and keep `if: ${{ !cancelled() }}` on `bunpo` so a lost machine never
skips it.

Each leased batch runs a fresh `go test` invocation, reusing `GOCACHE` across
batches on the same machine.

Save this helper as `run-batch.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

mine=()
while IFS= read -r pkg; do
  [ -n "$pkg" ] && mine+=("$pkg")
done < "$BUNPO_TESTS_FILE"

# Given no packages, go test would test the current directory.
if [ "${#mine[@]}" -eq 0 ]; then
  exit 0
fi

rm -f bunpo-times.txt
go test -count=1 -json "${mine[@]}" | go run tool/bunpo_times.go bunpo-times.txt
```

Then point the workflow at your queue server (`BUNPO_QUEUE_URL` repository
variable, plus `BUNPO_QUEUE_TOKEN` and `BUNPO_QUEUE_READ_TOKEN` secrets):

```yaml
name: Tests

on:
  push:
    branches: [main]
  pull_request:

defaults:
  run:
    shell: bash

jobs:
  test:
    strategy:
      fail-fast: false
      matrix:
        machine: [0, 1, 2, 3]
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version-file: go.mod
      - uses: nuggocto/bunpo@v0
      - uses: actions/cache/restore@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.sha }}
          restore-keys: bunpo-timings-
      - name: Run tests from the live queue
        env:
          INDEX: ${{ strategy.job-index }}
          TOTAL: ${{ strategy.job-total }}
          BUNPO_QUEUE_URL: ${{ vars.BUNPO_QUEUE_URL }}
          BUNPO_QUEUE_TOKEN: ${{ secrets.BUNPO_QUEUE_TOKEN }}
        run: |
          go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./... |
            bunpo --queue "$BUNPO_QUEUE_URL" --build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
              --index "$INDEX" --total "$TOTAL" --format lines --report bunpo-times.txt -- bash run-batch.sh

  bunpo:
    needs: test
    if: ${{ !cancelled() }}
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: nuggocto/bunpo@v0
      - uses: actions/cache/restore@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.sha }}
          restore-keys: bunpo-timings-
      - name: Check build status
        env:
          BUNPO_QUEUE_URL: ${{ vars.BUNPO_QUEUE_URL }}
          BUNPO_QUEUE_READ_TOKEN: ${{ secrets.BUNPO_QUEUE_READ_TOKEN }}
        run: bunpo --queue "$BUNPO_QUEUE_URL" --build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" --status
      - name: Merge timings
        run: bunpo merge
      - if: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.test.result == 'success' }}
        uses: actions/cache/save@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.run_id }}-${{ github.run_attempt }}
```

## If something fails

- **`record` says `bunpo-times.txt` does not exist.** Either `go test` stopped
  mid-run before every started package finished (so `tool/bunpo_times.go`
  exited non-zero without writing a partial report), or `go test -json` failed
  before starting any package.
- **`record` says packages were not assigned to this machine.** Check that
  `"${mine[@]}"` is passed to `go test` without `/...` (which would also run
  subpackages).
- **`merge` says a machine's report is missing.** A `test` job stopped before
  uploading its files. Its own log says why.
- **`verify` says machines used different inputs or timings.** The machines
  listed different packages (for example different `-tags` flags) or restored
  different timing files. The message names the machines that differed.

# Bunpō with Cypress

Bunpō splits your spec files across parallel GitHub Actions machines by how
long each took last time, and checks that every file was assigned exactly
once. This guide sets it up for Cypress in one workflow file.

The first run has no timings yet, so files are dealt out evenly. From the
second run on, each machine gets a balanced share.

## What you need

- Cypress with E2E specs matching `*.cy.{js,jsx,ts,tsx}` under `cypress/e2e/`.
  If yours live elsewhere or use a different suffix, change the `find` command
  in both jobs.
- Cypress's `--spec` flag takes a comma-separated list of globs, which expands
  glob characters in filenames (so `cypress/e2e/[ab].cy.js` matches
  `cypress/e2e/a.cy.js` instead of itself) and breaks on long lists. Instead,
  Bunpō passes the share through `BUNPO_TESTS_FILE` and `cypress.config.js`
  sets an escaped `specPattern`.
- Cypress does not ship a single-file JUnit reporter with per-spec paths. The
  `after:spec` hook below needs no extra package and writes each passing spec's
  duration in milliseconds for `bunpo record --format lines` (writing `-` for
  failed specs so they stay seen without recording a time).

Add this to `cypress.config.js`:

```js
const fs = require("node:fs");
const { defineConfig } = require("cypress");

// Set by the CI workflow to the file listing this machine's share.
// specPattern takes glob patterns, so each path is escaped to match only itself.
const bunpo = process.env.BUNPO_TESTS_FILE
  ? fs
      .readFileSync(process.env.BUNPO_TESTS_FILE, "utf8")
      .split(/\r?\n/)
      .filter(Boolean)
      .map((file) => file.replace(/[*?[\]{}()!+@\\]/g, "\\$&"))
  : undefined;

// Writes each passing spec's duration in milliseconds, and "-" for failed
// specs so they stay seen without recording a time.
const bunpoTimes = [];

module.exports = defineConfig({
  e2e: {
    // ...your existing options
    ...(bunpo && { specPattern: bunpo }),
    setupNodeEvents(on) {
      // ...your existing plugins and tasks
      if (!bunpo) return;
      on("before:run", () => {
        bunpoTimes.length = 0;
        fs.rmSync("bunpo-times.txt", { force: true });
      });
      on("after:spec", (spec, results) => {
        const failed =
          !results || results.error || results.stats?.failures > 0;
        const ms = Math.max(0, Math.round(results?.stats?.duration ?? 0));
        bunpoTimes.push(`${spec.relative} ${failed ? "-" : ms}`);
      });
      on("after:run", () => {
        fs.writeFileSync(
          "bunpo-times.txt",
          bunpoTimes.length ? bunpoTimes.join("\n") + "\n" : "",
        );
      });
    },
  },
});
```

When `BUNPO_TESTS_FILE` is not set, as on your own machine, Cypress behaves
exactly as before.

## The workflow

Save this as `.github/workflows/tests.yml`:

```yaml
name: Tests

on:
  push:
    branches: [main]
  pull_request:

# "shell: bash" turns on pipefail, so a failing command that lists the test
# files fails the step instead of passing an empty list to bunpo.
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
      - uses: actions/setup-node@v7
        with:
          node-version: 24
      - run: npm ci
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
          find cypress/e2e -type f \( -name '*.cy.[jt]s' -o -name '*.cy.[jt]sx' \) | bunpo split --index "$INDEX" --total "$TOTAL" > mine.txt
          mine=()
          while IFS= read -r path; do mine+=("$path"); done < mine.txt

          # Given no files, Cypress would run the whole suite.
          if [ "${#mine[@]}" -eq 0 ]; then
            bunpo record --index "$INDEX"
            exit 0
          fi

          status=0
          BUNPO_TESTS_FILE=mine.txt npx cypress run --browser chrome || status=$?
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
        run: find cypress/e2e -type f \( -name '*.cy.[jt]s' -o -name '*.cy.[jt]sx' \) | bunpo verify
      - name: Merge timings
        run: bunpo merge
      - if: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.test.result == 'success' }}
        uses: actions/cache/save@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.run_id }}-${{ github.run_attempt }}
```

## How it works

- **Each `test` machine** restores the timing file, lists every spec file,
  and runs `bunpo split` to get its share in `mine.txt`. It points Cypress at
  `mine.txt` via `BUNPO_TESTS_FILE`, runs Chrome headless, and passes
  `bunpo-times.txt` to `bunpo record --format lines`. The test exit status is
  kept and returned last, so a failing spec still fails the job after its times
  are recorded.
- **A machine with no files** skips Cypress, which would otherwise run the
  whole suite, and records an empty report.
- **The `bunpo` job** collects every machine's files. `bunpo verify` checks
  that all machines split the same input and that each file was assigned
  exactly once. `bunpo merge` folds the times into the timing file and fails
  if a machine's report is missing.
- **Only passing `main` runs save timings.** Pull requests read them and never
  overwrite them, and failed `main` runs leave the previous cache intact so
  re-running a failed shard does not hit timings saved by the same run. Each
  save uses a new cache key, and `restore-keys` picks the newest.

Change `machine: [0, 1, 2, 3]` to use more or fewer machines. The actions are
shown by tag; if you pin `nuggocto/bunpo` to a commit SHA, also pass
`with: version: v0.2.2` (matching that commit's tag) so the installed binary is
pinned too.

## Common setups

- **Running against a local app server.** Start your app server in a step
  before running tests (or in the background before `npx cypress run` and wait
  until it responds) so Cypress can reach `baseUrl`. In live-queue mode, start
  the server once before `bunpo --queue` rather than inside `run-batch.sh`.
- **TypeScript config (`cypress.config.ts`).** Use the same `BUNPO_TESTS_FILE`
  read and `setupNodeEvents` hooks with `import fs from "node:fs"` and
  `export default defineConfig(...)`.
- **Tests in a subdirectory (monorepo).** GitHub's `defaults.run.working-directory`
  does not apply to `uses:` steps (`actions/cache`, `upload-artifact`,
  `download-artifact`). If your app lives in `web/`, keep
  `working-directory: web` on `run` steps, prefix every `.bunpo/` path in
  `uses:` steps with `web/.bunpo/`, and use suite-specific cache and artifact
  prefixes (such as `bunpo-web-timings-` and `bunpo-web-`).
- **Remove any existing sharding.** Remove Cypress Cloud `--parallel` or any
  existing spec splitter before enabling Bunpō so specs are not filtered twice.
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

Live-queue mode uses the same `cypress.config.js` from above because
`bunpo --queue` sets `BUNPO_TESTS_FILE` before each batch and reads
`bunpo-times.txt` via `--format lines`. Each leased batch starts a fresh
Cypress process and browser, so start any local app server once before
`bunpo --queue` rather than inside `run-batch.sh`.

Save this helper as `run-batch.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

mine=()
while IFS= read -r path; do
  [ -n "$path" ] && mine+=("$path")
done < "$BUNPO_TESTS_FILE"

# Given no files, Cypress would run the whole suite.
if [ "${#mine[@]}" -eq 0 ]; then
  exit 0
fi

exec npx cypress run --browser chrome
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
      - uses: actions/setup-node@v7
        with:
          node-version: 24
      - run: npm ci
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
          find cypress/e2e -type f \( -name '*.cy.[jt]s' -o -name '*.cy.[jt]sx' \) |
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

- **`record` says files were not assigned to this machine.** The runner ran
  more specs than it was given, so some ran twice. Check that `specPattern`
  comes from `BUNPO_TESTS_FILE` with glob characters escaped and that no
  `--spec` flag overrides it.
- **`record` says `bunpo-times.txt` does not exist.** Make sure
  `setupNodeEvents` registers the `after:spec` and `after:run` hooks when
  `BUNPO_TESTS_FILE` is set.
- **`merge` says a machine's report is missing.** A `test` job stopped before
  uploading its files. Its own log says why.
- **`verify` says machines used different inputs or timings.** The machines
  listed different spec files or restored different timing files. The message
  names the machines that differed.

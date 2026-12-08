# Bunpō with Minitest

Bunpō splits your test files across parallel GitHub Actions machines by how
long each took last time, and checks that every file was assigned exactly
once. This guide sets it up for Minitest in one workflow file.

The first run has no timings yet, so files are dealt out evenly. From the
second run on, each machine gets a balanced share.

## What you need

- [`minitest-reporters`](https://github.com/minitest-reporters/minitest-reporters)
  in your Gemfile's test group. Its `JUnitReporter` writes repository-relative
  `file` attributes on every test case, so `bunpo record` needs no extra flags.
- Test files named `*_test.rb` under `test/`. If yours live elsewhere or use
  `test_*.rb` names, change the `find` command in both jobs.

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
      - uses: ruby/setup-ruby@v1
        with:
          bundler-cache: true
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
          find test -type f -name '*_test.rb' | bunpo split --index "$INDEX" --total "$TOTAL" > mine.txt
          mine=()
          while IFS= read -r path; do mine+=("$path"); done < mine.txt

          if [ "${#mine[@]}" -eq 0 ]; then
            bunpo record --index "$INDEX"
            exit 0
          fi

          status=0
          bundle exec ruby -Ilib:test -rminitest/autorun -rminitest/reporters \
            -e 'Minitest::Reporters.use! [Minitest::Reporters::DefaultReporter.new, Minitest::Reporters::JUnitReporter.new("junit", true, single_file: true)]; ARGV.each { |f| require File.expand_path(f) }; ARGV.clear' \
            -- "${mine[@]}" || status=$?
          bunpo record --index "$INDEX" junit/TEST-minitest.xml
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
        run: find test -type f -name '*_test.rb' | bunpo verify
      - name: Merge timings
        run: bunpo merge
      - if: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.test.result == 'success' }}
        uses: actions/cache/save@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.run_id }}-${{ github.run_attempt }}
```

## How it works

- **Each `test` machine** restores the timing file, lists every test file,
  and runs `bunpo split` to get its share in `mine.txt`. It requires only those
  exact files through `ruby` (with `ARGV.clear` so Minitest does not parse the
  file paths as options), writes a single JUnit file to
  `junit/TEST-minitest.xml`, and runs `bunpo record` to turn it into timings.
  The test exit status is kept and returned last, so a failing test still fails
  the job after its times are recorded.
- **A machine with no files** skips Ruby and records an empty report.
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
`with: version: v0.3.0` (matching that commit's tag) so the installed binary is
pinned too.

## Common setups

- **`test_helper.rb` already configures `Minitest::Reporters`.** Requiring
  `test_helper.rb` inside a test file runs after the `-e` block and overwrites
  the reporters set there. Add
  `Minitest::Reporters::JUnitReporter.new("junit", true, single_file: true)` to
  the `Minitest::Reporters.use!` call in `test_helper.rb` instead, and drop
  `-rminitest/reporters` and `Minitest::Reporters.use!` from the command.
- **Shared test modules, base classes, and reopened test classes.**
  `JUnitReporter` groups results by test class and sets every `<testcase>`'s
  `file` attribute from the `source_location` of whichever test method in that
  class happened to run first (Minitest runs methods in random order):
  - If a `*_test.rb` class includes a module or subclasses a base class that
    defines `test_*` methods in another file (such as
    `test/support/shared.rb`), runs where a shared method executes first report
    the helper file's path instead of the `*_test.rb` file, and `bunpo record`
    rejects it as unassigned. A base class inheriting from `Minitest::Test`
    with `test_*` methods also runs on its own and reports the base file on
    every run. Define `test_*` methods in `*_test.rb` files and keep shared
    code in plain helper methods.
  - If two `*_test.rb` files reopen the same test class and land on the same
    machine, all methods report whichever file's method ran first, so the other
    file is warned as missing from the report and its time is added to the
    first. Give each `*_test.rb` file its own test class name.
- **Tests in a subdirectory (monorepo).** GitHub's `defaults.run.working-directory`
  does not apply to `uses:` steps (`actions/cache`, `upload-artifact`,
  `download-artifact`). If your project lives in `api/`, keep
  `working-directory: api` on `run` steps, prefix every `.bunpo/` path in
  `uses:` steps with `api/.bunpo/`, and use suite-specific cache and artifact
  prefixes (such as `bunpo-api-timings-` and `bunpo-api-`).
- **Coverage thresholds.** SimpleCov minimum coverage checks fail when one
  machine runs only a fraction of the suite. Disable minimum coverage on the
  `test` machines and collate results in the final job.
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

Each leased batch starts a fresh Ruby process, so `test_helper.rb` and any
suite-wide setup run once per batch rather than once per machine.

Save this helper as `run-batch.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

mine=()
while IFS= read -r path; do
  [ -n "$path" ] && mine+=("$path")
done < "$BUNPO_TESTS_FILE"

if [ "${#mine[@]}" -eq 0 ]; then
  exit 0
fi

exec bundle exec ruby -Ilib:test -rminitest/autorun -rminitest/reporters \
  -e 'Minitest::Reporters.use! [Minitest::Reporters::DefaultReporter.new, Minitest::Reporters::JUnitReporter.new("junit", true, single_file: true)]; ARGV.each { |f| require File.expand_path(f) }; ARGV.clear' \
  -- "${mine[@]}"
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
      - uses: ruby/setup-ruby@v1
        with:
          bundler-cache: true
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
          find test -type f -name '*_test.rb' |
            bunpo --queue "$BUNPO_QUEUE_URL" --build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
              --index "$INDEX" --total "$TOTAL" --report junit/TEST-minitest.xml -- bash run-batch.sh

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

- **`record` says files were not assigned to this machine.** Either a test file
  required another `*_test.rb` directly, or a `test_*` method defined in a
  shared module or base class outside the assigned files ran first in its class
  (or ran on the base class itself) and gave the report that helper file's path.
- **`record` says `junit/TEST-minitest.xml` does not exist.** Check that
  `minitest-reporters` is in your Gemfile, `single_file: true` is passed to
  `JUnitReporter.new`, and `test_helper.rb` does not replace the reporter list
  after startup.
- **`merge` says a machine's report is missing.** A `test` job stopped before
  uploading its files. Its own log says why.
- **`verify` says machines used different inputs or timings.** The machines
  listed different test files or restored different timing files. The message
  names the machines that differed.

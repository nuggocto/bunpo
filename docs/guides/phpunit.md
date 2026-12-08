# Bunpō with PHPUnit

Bunpō splits your test files across parallel GitHub Actions machines by how
long each took last time, and checks that every file was assigned exactly
once. This guide sets it up for PHPUnit in one workflow file.

The first run has no timings yet, so files are dealt out evenly. From the
second run on, each machine gets a balanced share.

## What you need

- PHPUnit 10.4 or later installed via Composer (`vendor/bin/phpunit`), so
  multiple test files can be passed directly on the command line.
- Test files named `*Test.php` under `tests/`. If yours live elsewhere or use
  a different suffix, change the `find` command in both jobs.
- PHPUnit's `--log-junit` writes absolute file paths on `<testsuite>` and
  `<testcase>`. Before `bunpo record` runs, the workflow strips the working
  directory prefix into a temporary file and moves it into `junit.xml` so the
  paths match the relative paths from `find`.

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
      - uses: shivammathur/setup-php@v2
        with:
          php-version: "8.4"
      - run: composer install --no-interaction --no-progress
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
          find tests -type f -name '*Test.php' | bunpo split --index "$INDEX" --total "$TOTAL" > mine.txt
          mine=()
          while IFS= read -r path; do mine+=("$path"); done < mine.txt

          # Given no files, PHPUnit would run the whole suite from phpunit.xml.
          if [ "${#mine[@]}" -eq 0 ]; then
            bunpo record --index "$INDEX"
            exit 0
          fi

          rm -f junit.xml junit.rel.xml
          status=0
          vendor/bin/phpunit --log-junit junit.xml -- "${mine[@]}" || status=$?
          if [ -f junit.xml ]; then
            php -r 'file_put_contents("junit.rel.xml", str_replace("file=\"" . htmlspecialchars(getcwd() . DIRECTORY_SEPARATOR, ENT_XML1 | ENT_COMPAT, "UTF-8"), "file=\"", file_get_contents("junit.xml")));'
            mv junit.rel.xml junit.xml
          fi
          bunpo record --index "$INDEX" junit.xml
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
        run: find tests -type f -name '*Test.php' | bunpo verify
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
  and runs `bunpo split` to get its share in `mine.txt`. It runs PHPUnit on
  only those files, strips the working directory prefix from `file="..."` in
  `junit.xml` through a temporary file, and runs `bunpo record` to turn the
  report into timings. The test exit status is kept and returned last, so a
  failing test still fails the job after its times are recorded.
- **A machine with no files** skips PHPUnit, which would otherwise run the
  whole suite from `phpunit.xml`, and records an empty report.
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

- **Traits and abstract base classes with `test*` methods.** PHPUnit writes
  each `<testcase file="...">` from the file where the `test*` method is
  declared. If a `*Test.php` class inherits a `test*` method from a trait or
  abstract base class in another file (such as `tests/Support/SharedTrait.php`),
  PHPUnit reports that helper file's path on those cases and `bunpo record`
  rejects it as unassigned. Define `test*` methods in `*Test.php` files and
  keep shared code in plain helper methods. Name abstract base classes
  `*TestCase.php` (not `*Test.php`) so `find` does not assign files that hold
  no runnable tests.
- **Tests in a subdirectory (monorepo).** GitHub's `defaults.run.working-directory`
  does not apply to `uses:` steps (`actions/cache`, `upload-artifact`,
  `download-artifact`). If your app lives in `api/`, keep
  `working-directory: api` on `run` steps, prefix every `.bunpo/` path in
  `uses:` steps with `api/.bunpo/`, and use suite-specific cache and artifact
  prefixes (such as `bunpo-api-timings-` and `bunpo-api-`).
- **Coverage reports.** Write each machine's coverage to a `.cov` file with
  `--coverage-php`, upload them as artifacts, and merge them with `phpcov` in
  the final job rather than enforcing per-machine thresholds.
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

Each leased batch starts a fresh PHPUnit process, so your `phpunit.xml`
bootstrap script runs once per batch rather than once per machine.

Save this helper as `run-batch.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

mine=()
while IFS= read -r path; do
  [ -n "$path" ] && mine+=("$path")
done < "$BUNPO_TESTS_FILE"

# Given no files, PHPUnit would run the whole suite from phpunit.xml.
if [ "${#mine[@]}" -eq 0 ]; then
  exit 0
fi

rm -f junit.xml junit.raw.xml junit.rel.xml
status=0
vendor/bin/phpunit --log-junit junit.raw.xml -- "${mine[@]}" || status=$?
if [ -f junit.raw.xml ]; then
  php -r 'file_put_contents("junit.rel.xml", str_replace("file=\"" . htmlspecialchars(getcwd() . DIRECTORY_SEPARATOR, ENT_XML1 | ENT_COMPAT, "UTF-8"), "file=\"", file_get_contents("junit.raw.xml")));'
  mv junit.rel.xml junit.xml
  rm -f junit.raw.xml
fi
exit "$status"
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
      - uses: shivammathur/setup-php@v2
        with:
          php-version: "8.4"
      - run: composer install --no-interaction --no-progress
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
          find tests -type f -name '*Test.php' |
            bunpo --queue "$BUNPO_QUEUE_URL" --build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
              --index "$INDEX" --total "$TOTAL" --report junit.xml -- bash run-batch.sh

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

- **`record` says a path is absolute.** The working-directory prefix strip did
  not run or ran from a different directory than PHPUnit. Check that `php -r`
  runs in the same directory as `vendor/bin/phpunit` before `bunpo record`.
- **`record` says files were not assigned to this machine.** A `test*` method
  was declared in a trait or base class outside the assigned `*Test.php` files,
  or PHPUnit ran a suite from `phpunit.xml` because no file arguments were
  passed.
- **`merge` says a machine's report is missing.** A `test` job stopped before
  uploading its files. Its own log says why.
- **`verify` says machines used different inputs or timings.** The machines
  listed different test files or restored different timing files. The message
  names the machines that differed.

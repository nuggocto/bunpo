# Bunpō with Flutter and Dart

Bunpō splits your test files across parallel GitHub Actions machines by how
long each took last time, and checks that every file was assigned exactly
once. This guide sets it up for `dart test` in one workflow file, and shows
the `flutter test --machine` equivalent under [Common setups](#common-setups)
(`guidecheck` runs the `dart test` workflow).

The first run has no timings yet, so files are dealt out evenly. From the
second run on, each machine gets a balanced share.

## What you need

- Dart 3 (or Flutter) with `package:test`.
- Test files named `*_test.dart` under `test/`. If yours live elsewhere,
  change the `find` command in both jobs.
- Rather than adding the third-party `junitreport` package (whose `tojunit`
  output does not emit standard per-testcase `file` attributes), this guide
  reads `package:test`'s built-in JSON reporter and converts it to
  `bunpo-times.txt` for `bunpo record --format lines`.
- `package:test`'s `testDone` events carry no file path, only a `testID`, so
  the helper joins each `testDone` through `testStart.suiteID` to `suite.path`,
  excludes passing `loadSuite` pseudo-tests from timing (because `dart test`
  charges a large one-time compiler startup cost to whichever files happen to
  load in the first concurrent wave, skewing later splits), still marks the
  file failed (`-`) on load, `setUpAll`, or test failures, keeps skipped files
  passing, and refuses to write `bunpo-times.txt` if the stream ends without a
  `done` event.

Save this helper as `tool/bunpo_times.dart`:

```dart
import 'dart:convert';
import 'dart:io';

void main(List<String> args) {
  final suites = <int, String>{};
  final tests = <int, (int, int, bool)>{};
  final totals = <String, int>{};
  final failed = <String>{};
  var sawDone = false;

  for (final raw in File(args[0]).readAsLinesSync()) {
    final line = raw.trim();
    if (!line.startsWith('{')) continue;
    final ev = jsonDecode(line) as Map<String, dynamic>;
    final t = (ev['time'] as num?)?.toInt() ?? 0;
    switch (ev['type']) {
      case 'suite':
        final s = ev['suite'] as Map<String, dynamic>;
        if (s['path'] is String) suites[(s['id'] as num).toInt()] = s['path'];
      case 'testStart':
        final m = ev['test'] as Map<String, dynamic>;
        tests[(m['id'] as num).toInt()] = ((m['suiteID'] as num).toInt(), t, (m['groupIDs'] as List).isEmpty);
      case 'testDone':
        final info = tests[(ev['testID'] as num).toInt()];
        if (info == null) continue;
        final path = suites[info.$1];
        if (path == null) continue;
        totals.putIfAbsent(path, () => 0);
        if (ev['result'] != 'success') {
          failed.add(path);
        } else if (!info.$3 && ev['skipped'] != true && t > info.$2) {
          totals[path] = totals[path]! + (t - info.$2);
        }
      case 'done':
        sawDone = true;
    }
  }
  if (!sawDone) exit(1);
  final paths = totals.keys.toList()..sort();
  File(args[1]).writeAsStringSync(paths.map((p) => '$p ${failed.contains(p) ? '-' : totals[p]}\n').join());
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
      - uses: dart-lang/setup-dart@v1
      - run: dart pub get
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
          find test -type f -name '*_test.dart' | bunpo split --index "$INDEX" --total "$TOTAL" > mine.txt
          mine=()
          while IFS= read -r path; do mine+=("$path"); done < mine.txt

          # Given no files, dart test would run the whole suite.
          if [ "${#mine[@]}" -eq 0 ]; then
            bunpo record --index "$INDEX"
            exit 0
          fi

          rm -f dart-report.json bunpo-times.txt
          status=0
          dart test --file-reporter=json:dart-report.json -- "${mine[@]}" || status=$?
          if [ -f dart-report.json ]; then
            dart tool/bunpo_times.dart dart-report.json bunpo-times.txt
          fi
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
        run: find test -type f -name '*_test.dart' | bunpo verify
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
  and runs `bunpo split` to get its share in `mine.txt`. It runs `dart test`
  with `--file-reporter=json:dart-report.json` (keeping normal console output
  on standard output), converts the NDJSON with `tool/bunpo_times.dart`, and
  passes `bunpo-times.txt` to `bunpo record --format lines`. The test exit
  status is kept and returned last, so a failing test still fails the job
  after its times are recorded.
- **A machine with no files** skips `dart test`, which would otherwise run the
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
`with: version: v0.3.0` (matching that commit's tag) so the installed binary is
pinned too.

## Common setups

- **Flutter (`flutter test --machine`).** Replace `dart-lang/setup-dart@v1`
  and `dart pub get` with `subosito/flutter-action@v2` and `flutter pub get`,
  then run `flutter test --machine` into the same `tool/bunpo_times.dart`
  helper (`guidecheck` verifies the `dart test` workflow above, not Flutter):

  ```bash
  rm -f dart-report.json bunpo-times.txt
  status=0
  flutter test --machine -- "${mine[@]}" > dart-report.json || status=$?
  if [ -f dart-report.json ]; then
    dart tool/bunpo_times.dart dart-report.json bunpo-times.txt
  fi
  bunpo record --index "$INDEX" --format lines bunpo-times.txt
  exit "$status"
  ```

  `tool/bunpo_times.dart` skips non-JSON build lines that `flutter test --machine`
  may print. You can also use `flutter test --file-reporter=json:dart-report.json`
  to keep normal test output in the job log.
- **Tests in a subdirectory (monorepo).** GitHub's
  `defaults.run.working-directory` does not apply to `uses:` steps
  (`actions/cache`, `upload-artifact`, `download-artifact`). If your package
  lives in `app/`, keep `working-directory: app` on `run` steps, prefix every
  `.bunpo/` path in `uses:` steps with `app/.bunpo/`, and use suite-specific
  cache and artifact prefixes (such as `bunpo-app-timings-` and `bunpo-app-`).
- **Coverage reports.** Pass `--coverage=coverage` to `dart test` (or
  `flutter test --coverage`), upload each machine's coverage files as
  artifacts, and merge them in the final job rather than checking per-machine
  thresholds.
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

Each leased batch starts a fresh `dart test` (or `flutter test`) process, so
test compilation runs per batch rather than once per machine.

Save this helper as `run-batch.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

mine=()
while IFS= read -r path; do
  [ -n "$path" ] && mine+=("$path")
done < "$BUNPO_TESTS_FILE"

# Given no files, dart test would run the whole suite.
if [ "${#mine[@]}" -eq 0 ]; then
  exit 0
fi

rm -f dart-report.json bunpo-times.txt
status=0
dart test --file-reporter=json:dart-report.json -- "${mine[@]}" || status=$?
if [ -f dart-report.json ]; then
  dart tool/bunpo_times.dart dart-report.json bunpo-times.txt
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
      - uses: dart-lang/setup-dart@v1
      - run: dart pub get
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
          find test -type f -name '*_test.dart' |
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

- **`record` says `bunpo-times.txt` does not exist.** Either `dart test`
  stopped before writing a `done` event (so `tool/bunpo_times.dart` refused to
  write a partial report), or `--file-reporter=json:dart-report.json` was
  omitted.
- **`record` says files were not assigned to this machine.** Check that
  `-- "${mine[@]}"` is passed to `dart test` (or `flutter test`). Without file
  arguments, the runner executes the whole `test/` directory.
- **`merge` says a machine's report is missing.** A `test` job stopped before
  uploading its files. Its own log says why.
- **`verify` says machines used different inputs or timings.** The machines
  listed different test files or restored different timing files. The message
  names the machines that differed.

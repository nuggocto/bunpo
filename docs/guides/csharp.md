# Bunpō with C#

Bunpō splits your test classes across parallel GitHub Actions machines by how
long each took last time, and checks that every class was assigned exactly
once. This guide sets it up for .NET (`dotnet test` with VSTest and
`JunitXml.TestLogger`) in one workflow file. The discovery and filter commands
were verified against xUnit (including custom `DisplayName` and `[Theory]`),
NUnit, and MSTest; `guidecheck` runs the xUnit sample suite.

The first run has no timings yet, so classes are dealt out evenly. From the
second run on, each machine gets a balanced share.

## What you need

- [`JunitXml.TestLogger`](https://github.com/spekt/junit.testlogger) referenced
  in each test `.csproj` alongside `Microsoft.NET.Test.Sdk` and your VSTest
  adapter (`xunit.runner.visualstudio`, `NUnit3TestAdapter`, or
  `MSTest.TestAdapter`).
- Every test class declared inside a `namespace` (classes in the global
  namespace are reported by `JunitXml.TestLogger` as
  `UnknownNamespace.UnknownType`).
- Because C# namespaces do not have to match directory paths and a single `.cs`
  file can hold multiple test and helper classes, discovery builds the test
  assemblies and queries `dotnet vstest --ListFullyQualifiedTests` (unlike
  `dotnet test --list-tests`, which prints display names that omit the class
  for NUnit, MSTest, and xUnit custom `DisplayName`). The final `bunpo` job
  therefore also installs the .NET SDK so `bunpo verify` runs the same
  discovery command (unless you freeze the split with `bunpo plan`).
- VSTest's `FullyQualifiedName~Ns.Class` filter is a substring match, so it
  also runs `Ns.ClassExtra`, `Ns.Class+Nested`, and `Other.Ns.Class`. The
  workflow builds `(FullyQualifiedName~Ns.Class.&FullyQualifiedName!~.Ns.Class.)`
  joined with `|`, which matches all test methods on `Ns.Class` only.

Save this helper as `list-tests.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

# Build and discover test assemblies. dotnet test --list-tests prints display
# names (which omit the class for NUnit, MSTest, and xUnit custom DisplayName),
# so we query dotnet vstest --ListFullyQualifiedTests for Namespace.Class.Method.
dotnet test --list-tests -v q > list-out.txt

dlls=()
while IFS= read -r dll; do
  dlls+=("$dll")
done < <(sed -n 's/^Test run for \(.*\) (.*/\1/p' list-out.txt)

if [ "${#dlls[@]}" -eq 0 ]; then
  echo "list-tests.sh: no test assemblies found" >&2
  exit 1
fi

rm -f fq-tests.txt
dotnet vstest "${dlls[@]}" --ListFullyQualifiedTests --ListTestsTargetPath:fq-tests.txt >/dev/null
tr -d '\r' < fq-tests.txt | sed 's/(.*//; s/\.[^.]*$//' | sort -u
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
# classes fails the step instead of passing an empty list to bunpo.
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
      - uses: actions/setup-dotnet@v4
        with:
          dotnet-version: "10.0.x"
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
          bash list-tests.sh | bunpo split --index "$INDEX" --total "$TOTAL" > mine.txt
          mine=()
          while IFS= read -r cls; do mine+=("$cls"); done < mine.txt

          # Given no filter, dotnet test would run the whole suite.
          if [ "${#mine[@]}" -eq 0 ]; then
            bunpo record --index "$INDEX"
            exit 0
          fi

          filter=""
          for cls in "${mine[@]}"; do
            term="(FullyQualifiedName~${cls}.&FullyQualifiedName!~.${cls}.)"
            filter="${filter:+${filter}|}${term}"
          done

          rm -rf TestResults junit.xml junit.tmp.xml
          status=0
          dotnet test --no-build --filter "$filter" --logger "junit;LogFilePath=$PWD/TestResults/{assembly}.junit.xml" || status=$?
          shopt -s nullglob
          xmls=(TestResults/*.junit.xml)
          if [ "${#xmls[@]}" -gt 0 ]; then
            {
              printf '<testsuites>\n'
              for f in "${xmls[@]}"; do
                sed -e 's/^<?xml[^?]*?>//' -e 's|<testsuites[^>]*/>||g' -e 's|<testsuites[^>]*>||g' -e 's|</testsuites>||g' "$f"
              done
              printf '</testsuites>\n'
            } > junit.tmp.xml
            mv junit.tmp.xml junit.xml
          fi
          bunpo record --index "$INDEX" --file-from classname junit.xml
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
      - uses: actions/setup-dotnet@v4
        with:
          dotnet-version: "10.0.x"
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
        run: bash list-tests.sh | bunpo verify
      - name: Merge timings
        run: bunpo merge
      - if: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.test.result == 'success' }}
        uses: actions/cache/save@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.run_id }}-${{ github.run_attempt }}
```

## How it works

- **Each `test` machine** restores the timing file, runs `list-tests.sh` to
  build the test assemblies and query `dotnet vstest --ListFullyQualifiedTests`
  for display-independent `Namespace.Class.Method` names, and runs `bunpo split`
  to get its share in `mine.txt`. It joins one anchored per-class filter term
  per class, runs `dotnet test --no-build` with `JunitXml.TestLogger`, combines
  the assembly reports under `TestResults/*.junit.xml` into `junit.xml`, and
  runs `bunpo record --file-from classname`. The test exit status is kept and
  returned last, so a failing test still fails the job after its times are
  recorded.
- **A machine with no classes** skips `dotnet test`, which would otherwise run
  the whole suite, and records an empty report.
- **The `bunpo` job** collects every machine's files. `bunpo verify` checks
  that all machines split the same class list and that each class was assigned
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

- **Filter command-line size limit.** Each assigned class adds
  `2 * len(class) + 46` bytes (roughly 100–140 bytes) to the `--filter`
  argument. Linux limits a single `argv` element (`MAX_ARG_STRLEN`) to 128 KiB
  (about 900–1,200 classes per machine), and Windows `CreateProcess` limits the
  entire command line to 32 KiB (about 200–300 classes per machine). If a
  single machine's share approaches that bound, increase the machine count,
  run `mine` in smaller chunks, or cap batch size with `--max-batch` in
  live-queue mode.
- **Multi-project solutions (`.sln`).** The workflow above handles solutions
  with multiple test projects directly: `--list-tests` lists every test
  project, `{assembly}.junit.xml` writes one file per test assembly into
  `TestResults/`, and projects with zero matching classes exit 0 with an empty
  `<testsuites />`. If two test projects define the same fully qualified test
  class name, `--file-from classname` cannot tell them apart and `bunpo split`
  collapses them into one identifier; use distinct namespaces per test project
  to split them independently.
- **Global namespace test classes.** `JunitXml.TestLogger` writes
  `classname="UnknownNamespace.UnknownType"` for classes declared outside a
  `namespace`, which will not match `--list-tests`. Declare every test class
  inside a `namespace`.
- **.NET 10 `Microsoft.Testing.Platform` (MTP).** This guide targets the
  default VSTest runner (`dotnet test` with `Microsoft.NET.Test.Sdk` and
  `JunitXml.TestLogger`). If your `global.json` opts into
  `"runner": "Microsoft.Testing.Platform"`, VSTest `--filter` and
  `JunitXml.TestLogger` do not apply.
- **Tests in a subdirectory (monorepo).** GitHub's
  `defaults.run.working-directory` does not apply to `uses:` steps
  (`actions/cache`, `upload-artifact`, `download-artifact`). If your solution
  lives in `backend/`, keep `working-directory: backend` on `run` steps, prefix
  every `.bunpo/` path in `uses:` steps with `backend/.bunpo/`, and use
  suite-specific cache and artifact prefixes (such as `bunpo-backend-timings-`
  and `bunpo-backend-`).
- **Busy queues, re-runs, and concurrent pushes (`bunpo plan`).** If another
  `main` run saves newer timings while a shard is queued or before you click
  "Re-run failed jobs", the late shard restores a different cache and `verify`
  fails. Adding an upfront `plan` job that restores `.bunpo/timings.json`,
  runs `bash list-tests.sh | bunpo plan --total M`, and uploads
  `.bunpo/plan.json` and `.bunpo/timings.json` with `include-hidden-files: true`
  also avoids running `dotnet` in the final `bunpo` job (`test` machines run
  `bunpo split --index "$INDEX" --plan`).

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

Because `list-tests.sh` builds the solution before leasing the
first batch, `run-batch.sh` runs `dotnet test --no-build` for each batch. Each
batch starts a fresh test host process, so assembly fixtures run once per batch
rather than once per machine.

Save this helper as `run-batch.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

mine=()
while IFS= read -r cls; do
  [ -n "$cls" ] && mine+=("$cls")
done < "$BUNPO_TESTS_FILE"

# Given no filter, dotnet test would run the whole suite.
if [ "${#mine[@]}" -eq 0 ]; then
  exit 0
fi

filter=""
for cls in "${mine[@]}"; do
  term="(FullyQualifiedName~${cls}.&FullyQualifiedName!~.${cls}.)"
  filter="${filter:+${filter}|}${term}"
done

rm -rf TestResults junit.xml junit.tmp.xml
status=0
dotnet test --no-build --filter "$filter" --logger "junit;LogFilePath=$PWD/TestResults/{assembly}.junit.xml" || status=$?
shopt -s nullglob
xmls=(TestResults/*.junit.xml)
if [ "${#xmls[@]}" -gt 0 ]; then
  {
    printf '<testsuites>\n'
    for f in "${xmls[@]}"; do
      sed -e 's/^<?xml[^?]*?>//' -e 's|<testsuites[^>]*/>||g' -e 's|<testsuites[^>]*>||g' -e 's|</testsuites>||g' "$f"
    done
    printf '</testsuites>\n'
  } > junit.tmp.xml
  mv junit.tmp.xml junit.xml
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
      - uses: actions/setup-dotnet@v4
        with:
          dotnet-version: "10.0.x"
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
          bash list-tests.sh |
            bunpo --queue "$BUNPO_QUEUE_URL" --build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
              --index "$INDEX" --total "$TOTAL" --file-from classname --report junit.xml -- bash run-batch.sh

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

- **`record` says `UnknownNamespace.UnknownType` was not assigned to this
  machine.** A test class was declared outside a `namespace`; `JunitXml.TestLogger`
  cannot emit its real class name. Move it into a `namespace`.
- **`record` says files were not assigned to this machine.** Check that the
  `--filter` expression uses both `FullyQualifiedName~${cls}.` and
  `FullyQualifiedName!~.${cls}.` for every class.
- **`record` says `junit.xml` does not exist.** Check that
  `JunitXml.TestLogger` is referenced in every test `.csproj` and that
  `--logger "junit;LogFilePath=$PWD/TestResults/{assembly}.junit.xml"` is on
  the `dotnet test` command.
- **`merge` says a machine's report is missing.** A `test` job stopped before
  uploading its files. Its own log says why.
- **`verify` says machines used different inputs or timings.** The machines
  listed different test classes or restored different timing files. The message
  names the machines that differed.

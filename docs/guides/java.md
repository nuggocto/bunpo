# Bunpō with Java and Kotlin

Bunpō splits your test classes across parallel GitHub Actions machines by how
long each took last time, and checks that every class was assigned exactly
once. This guide sets it up for Maven (Surefire with JUnit 5) in one workflow
file, and shows the Gradle equivalent under [Common setups](#common-setups).

The first run has no timings yet, so classes are dealt out evenly. From the
second run on, each machine gets a balanced share.

## What you need

- Maven with `maven-surefire-plugin` (JUnit 5 / JUnit Platform).
- Test classes under `src/test/java/` matching Surefire's default includes
  (`Test*.java`, `*Test.java`, `*Tests.java`, `*TestCase.java`), where each
  file's package and filename match its top-level class name. If yours live in
  `src/test/kotlin/` or use custom `<includes>`, see
  [Common setups](#common-setups).
- Plain `-Dtest=com.example.FastTest` and plain paths in `includesFile` are
  matched by Surefire as `**/com/example/FastTest.class`, which also runs
  `other.com.example.FastTest`. The workflow writes anchored
  `%regex[^com/example/FastTest\.class$]` lines to `surefire-includes.txt` and
  passes an absolute `-Dsurefire.includesFile="$PWD/surefire-includes.txt"`,
  which runs only each assigned class (plus its JUnit 5 `@Nested` inner
  classes), works across multi-module Maven reactors, and avoids OS
  command-line length limits.
- Surefire writes one XML file per test class (including separate
  `TEST-...$Inner.xml` files for `@Nested` classes) with `classname` instead of
  `file`. Before `bunpo record --file-from classname` runs, the workflow merges
  every `target/surefire-reports/TEST-*.xml` into `junit.xml` and folds
  `Outer$Inner` class names back to `Outer`.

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
      - uses: actions/setup-java@v4
        with:
          distribution: temurin
          java-version: "21"
          cache: maven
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
          find . -type f -path '*/src/test/java/*' -not -path '*/target/*' \( -name 'Test*.java' -o -name '*Test.java' -o -name '*Tests.java' -o -name '*TestCase.java' \) | sed 's|.*/src/test/java/||; s|\.java$||; s|/|.|g' | bunpo split --index "$INDEX" --total "$TOTAL" > mine.txt
          mine=()
          while IFS= read -r cls; do mine+=("$cls"); done < mine.txt

          # Given no classes, Maven Surefire would run the whole suite.
          if [ "${#mine[@]}" -eq 0 ]; then
            bunpo record --index "$INDEX"
            exit 0
          fi

          sed 's|\.|/|g; s|\$|\\$|g; s|.*|%regex[^&\\.class$]|' mine.txt > surefire-includes.txt
          find . -type d -path '*/target/surefire-reports' -prune -exec rm -rf {} +
          rm -f junit.xml junit.tmp.xml
          status=0
          mvn -B -fae test -DfailIfNoTests=false -Dsurefire.includesFile="$PWD/surefire-includes.txt" || status=$?
          xmls=()
          while IFS= read -r f; do xmls+=("$f"); done < <(find . -type f -path '*/target/surefire-reports/TEST-*.xml' | sort)
          if [ "${#xmls[@]}" -gt 0 ]; then
            {
              printf '<testsuites>\n'
              for f in "${xmls[@]}"; do
                sed -e 's/^<?xml[^?]*?>//' -e 's/classname="\([^"$]*\)\$[^"]*"/classname="\1"/g' "$f"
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
        run: find . -type f -path '*/src/test/java/*' -not -path '*/target/*' \( -name 'Test*.java' -o -name '*Test.java' -o -name '*Tests.java' -o -name '*TestCase.java' \) | sed 's|.*/src/test/java/||; s|\.java$||; s|/|.|g' | bunpo verify
      - name: Merge timings
        run: bunpo merge
      - if: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.test.result == 'success' }}
        uses: actions/cache/save@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.run_id }}-${{ github.run_attempt }}
```

## How it works

- **Each `test` machine** restores the timing file, lists every test class
  under `src/test/java` matching Surefire's default includes, and runs
  `bunpo split` to get its share in `mine.txt`. It converts each class name to
  an anchored Surefire `%regex[...]` entry in `surefire-includes.txt`, runs
  Maven on only those classes, merges `target/surefire-reports/TEST-*.xml` into
  `junit.xml` while folding `$Nested` class names onto their outer class, and
  runs `bunpo record --file-from classname`. The Maven exit status is kept and
  returned last, so a failing test still fails the job after its times are
  recorded.
- **A machine with no classes** skips Maven, which would otherwise run the
  whole suite, and records an empty report.
- **The `bunpo` job** collects every machine's files. `bunpo verify` checks
  that all machines split the same class list and that each class was assigned
  exactly once, without needing Java or Maven installed in the final job.
  `bunpo merge` folds the times into the timing file and fails if a machine's
  report is missing.
- **Only passing `main` runs save timings.** Pull requests read them and never
  overwrite them, and failed `main` runs leave the previous cache intact so
  re-running a failed shard does not hit timings saved by the same run. Each
  save uses a new cache key, and `restore-keys` picks the newest.

Change `machine: [0, 1, 2, 3]` to use more or fewer machines. The actions are
shown by tag; if you pin `nuggocto/bunpo` to a commit SHA, also pass
`with: version: v0.2.1` (matching that commit's tag) so the installed binary is
pinned too.

## Common setups

- **Abstract test base classes.** Discovery reads source filenames under
  `src/test/java` so the final `bunpo` job does not need to compile the
  project. If an abstract base class matches Surefire's default includes (such
  as `AbstractFooTest.java`), Surefire skips it with exit 0 and writes no XML
  report for it. `bunpo record` warns that the class is missing from the report
  (or fails if an entire shard contains only abstract classes and writes no
  `TEST-*.xml` files at all). Name abstract base classes `*TestBase.java` or
  `*TestSupport.java`, or exclude them from `find`.
- **Kotlin tests (`src/test/kotlin`).** List `src/test/kotlin` alongside (or
  instead of) `src/test/java` and match `Test*.kt`, `*Test.kt`, `*Tests.kt`,
  and `*TestCase.kt`, stripping `src/test/kotlin/` and `.kt` in `sed`. Keep one
  top-level test class per file with the same name as the file so the class
  name from `find` matches `classname` in the JUnit XML.
- **Gradle.** `guidecheck` tests the Maven workflow above; Gradle `--tests`
  and `@Nested` behavior was verified against Gradle 9.9.3 (`useJUnitPlatform()`).
  Replace the Maven run with repeated `--tests` flags and read Gradle's report
  directory (`build/test-results/test/TEST-*.xml`):

  ```bash
  rm -rf build/test-results/test junit.xml junit.tmp.xml
  args=()
  for cls in "${mine[@]}"; do args+=(--tests "$cls"); done
  status=0
  ./gradlew --no-daemon test "${args[@]}" || status=$?
  shopt -s nullglob
  xmls=(build/test-results/test/TEST-*.xml)
  if [ "${#xmls[@]}" -gt 0 ]; then
    {
      printf '<testsuites>\n'
      for f in "${xmls[@]}"; do
        sed -e 's/^<?xml[^?]*?>//' -e 's/classname="\([^"$]*\)\$[^"]*"/classname="\1"/g' "$f"
      done
      printf '</testsuites>\n'
    } > junit.tmp.xml
    mv junit.tmp.xml junit.xml
  fi
  bunpo record --index "$INDEX" --file-from classname junit.xml
  exit "$status"
  ```

  Gradle `--tests com.example.FastTest` matches only `com.example.FastTest` and
  its `@Nested` inner classes (not `other.com.example.FastTest` or
  `com.example.FastTestExtra`). On very large suites where repeating `--tests`
  per class approaches the OS command-line limit (`ARG_MAX`), configure a
  Gradle `Test` task `filter` from `mine.txt` in `build.gradle` instead.
- **Multi-module builds.** The workflow above works for both single-module
  projects and multi-module Maven reactors: `find` discovers every module's
  `src/test/java` and `target/surefire-reports/TEST-*.xml`,
  `-Dsurefire.includesFile="$PWD/surefire-includes.txt"` passes an absolute
  path so each module finds the root file instead of looking under its own
  `basedir`, and `-fae` finishes every module even if an earlier module has a
  failing test. By default, Surefire exits 0 on a module with zero assigned
  classes (passing `-DfailIfNoTests=false` also overrides a
  `<failIfNoTests>true</failIfNoTests>` property; if your `pom.xml` hardcodes
  `<failIfNoTests>true</failIfNoTests>` inside Surefire's `<configuration>`
  block, Maven ignores `-D` and you must remove it there). Because
  `--file-from classname` identifies tests by fully qualified class name, two
  modules that define the same fully qualified test class name cannot be told
  apart and `bunpo split` treats them as one identifier (running both copies on
  the same machine); give each module distinct test packages if you want them
  split independently.
- **Tests in a subdirectory (monorepo).** GitHub's
  `defaults.run.working-directory` does not apply to `uses:` steps
  (`actions/cache`, `upload-artifact`, `download-artifact`). If your Maven
  project lives in `service/`, keep `working-directory: service` on `run`
  steps, prefix every `.bunpo/` path in `uses:` steps with `service/.bunpo/`,
  and use suite-specific cache and artifact prefixes (such as
  `bunpo-service-timings-` and `bunpo-service-`).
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

Each leased batch starts a fresh Maven and Surefire JVM process. On large
projects, compile once before `bunpo --queue` (`mvn -B test-compile`) and run
`mvn -B surefire:test` inside `run-batch.sh` to skip repeated build lifecycle
checks.

Save this helper as `run-batch.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

mine=()
while IFS= read -r cls; do
  [ -n "$cls" ] && mine+=("$cls")
done < "$BUNPO_TESTS_FILE"

# Given no classes, Maven Surefire would run the whole suite.
if [ "${#mine[@]}" -eq 0 ]; then
  exit 0
fi

sed 's|\.|/|g; s|\$|\\$|g; s|.*|%regex[^&\\.class$]|' "$BUNPO_TESTS_FILE" > surefire-includes.txt
find . -type d -path '*/target/surefire-reports' -prune -exec rm -rf {} +
rm -f junit.xml junit.tmp.xml
status=0
mvn -B -fae test -DfailIfNoTests=false -Dsurefire.includesFile="$PWD/surefire-includes.txt" || status=$?
xmls=()
while IFS= read -r f; do xmls+=("$f"); done < <(find . -type f -path '*/target/surefire-reports/TEST-*.xml' | sort)
if [ "${#xmls[@]}" -gt 0 ]; then
  {
    printf '<testsuites>\n'
    for f in "${xmls[@]}"; do
      sed -e 's/^<?xml[^?]*?>//' -e 's/classname="\([^"$]*\)\$[^"]*"/classname="\1"/g' "$f"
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
      - uses: actions/setup-java@v4
        with:
          distribution: temurin
          java-version: "21"
          cache: maven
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
          find . -type f -path '*/src/test/java/*' -not -path '*/target/*' \( -name 'Test*.java' -o -name '*Test.java' -o -name '*Tests.java' -o -name '*TestCase.java' \) | sed 's|.*/src/test/java/||; s|\.java$||; s|/|.|g' |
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

- **`record` says files were not assigned to this machine.** Check that
  `surefire-includes.txt` uses anchored `%regex[^...\.class$]` lines (plain
  class names or paths match same-named classes in subpackages), that the
  `$Nested` `sed` fold ran on `target/surefire-reports/TEST-*.xml`, and that
  every file's package and filename match its top-level class name.
- **`record` warns that an assigned class is missing from the report (or
  `junit.xml` does not exist).** Check for abstract classes whose filenames
  match Surefire's default includes (`Test*`, `*Test`, `*Tests`, `*TestCase`),
  or a compilation failure before Surefire ran.
- **`merge` says a machine's report is missing.** A `test` job stopped before
  uploading its files. Its own log says why.
- **`verify` says machines used different inputs or timings.** The machines
  listed different test classes or restored different timing files. The message
  names the machines that differed.

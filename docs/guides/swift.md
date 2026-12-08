# Bunpō with Swift and iOS

Bunpō splits your Swift test suites across parallel GitHub Actions machines by
how long each took last time, and checks that every suite was assigned exactly
once. This guide sets up Swift packages (`swift test`) in one workflow file,
and covers Xcode iOS and macOS apps (`xcodebuild build-for-testing` and
`test-without-building`) below.

The first run has no timings yet, so suites are dealt out evenly. From the
second run on, each machine gets a balanced share.

## What you need

- Swift 6 (works with Swift Testing `@Suite` / `@Test`, `XCTestCase`, or both
  in the same package).
- Every Swift Testing test placed inside a `@Suite` (or an `XCTestCase` class).
  Top-level `@Test` functions declared outside a `@Suite` report
  `classname="TargetName"` and cannot split independently of the target, so
  `list-tests.sh` fails loudly if it finds one.
- `swift test --parallel --xunit-output xunit.xml`: SwiftPM writes the XCTest
  xUnit file only when `--parallel` is passed, and writes Swift Testing results
  to a sibling `xunit-swift-testing.xml`. Merging whichever files exist into
  `junit.xml` and folding nested `@Suite` names (`Target.Outer.Inner`) onto
  their outer suite (`Target.Outer`) keeps both frameworks working under
  `bunpo record --file-from classname`.
- `swift test --filter` takes a regular expression, so
  `SampleTests.FastTests` would also match `SampleTests.FastTestsExtra`. The
  workflow anchors and escapes each suite (`^(SampleTests\.FastTests|...)/`) so
  each machine runs only its assigned suites.

Save this helper as `list-tests.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

raw=$(swift test list)
if [ -z "$raw" ]; then
  echo "list-tests.sh: no tests found" >&2
  exit 1
fi

while IFS= read -r line; do
  [ -z "$line" ] && continue
  if [[ "$line" != */* ]]; then
    echo "list-tests.sh: top-level @Test outside a @Suite ($line); wrap it in a @Suite to split by suite" >&2
    exit 1
  fi
done <<< "$raw"

printf '%s\n' "$raw" | sed 's|/.*||' | sort -u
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
# suites fails the step instead of passing an empty list to bunpo.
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
      - uses: swift-actions/setup-swift@v2
        with:
          swift-version: "6.4"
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
          escaped=()
          while IFS= read -r suite; do
            [ -n "$suite" ] && escaped+=("$suite")
          done < <(sed 's/[][\.*^$+?(){}|/]/\\&/g' mine.txt)

          # Given no filter, swift test would run the whole suite.
          if [ "${#escaped[@]}" -eq 0 ]; then
            bunpo record --index "$INDEX"
            exit 0
          fi

          IFS='|'
          filter="^(${escaped[*]})/"
          unset IFS

          rm -f xunit.xml xunit-swift-testing.xml junit.xml junit.tmp.xml
          status=0
          swift test --skip-build --parallel --filter "$filter" --xunit-output xunit.xml || status=$?
          xmls=()
          for f in xunit.xml xunit-swift-testing.xml; do
            [ -f "$f" ] && xmls+=("$f")
          done
          if [ "${#xmls[@]}" -gt 0 ]; then
            {
              printf '<testsuites>\n'
              for f in "${xmls[@]}"; do
                sed -E \
                  -e 's/^<\?xml[^?]*\?>//' \
                  -e 's|<testsuites[^>]*/>||g' \
                  -e 's|<testsuites[^>]*>||g' \
                  -e 's|</testsuites>||g' \
                  -e 's/classname="([^".]+\.[^".]+)\.[^"]*"/classname="\1"/g' "$f"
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
      - uses: swift-actions/setup-swift@v2
        with:
          swift-version: "6.4"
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

- **Each `test` machine** restores the timing file, runs `list-tests.sh` (which
  builds the test targets once via `swift test list` and prints sorted
  `Target.Suite` names), and runs `bunpo split` to get its share in `mine.txt`.
  It builds one anchored regular expression (`^(Target\.Suite|...)/`), runs
  `swift test --skip-build --parallel --xunit-output xunit.xml`, merges
  `xunit.xml` and `xunit-swift-testing.xml` into `junit.xml` while folding
  nested `@Suite` names onto their outer suite, and runs
  `bunpo record --file-from classname`. The test exit status is kept and
  returned last, so a failing test still fails the job after its times are
  recorded.
- **A machine with no suites** skips `swift test`, which would otherwise run
  the whole package, and records an empty report.
- **The `bunpo` job** collects every machine's files. `bunpo verify` checks
  that all machines split the same suite list and that each suite was assigned
  exactly once. `bunpo merge` folds the times into the timing file and fails if
  a machine's report is missing.
- **Only passing `main` runs save timings.** Pull requests read them and never
  overwrite them, and failed `main` runs leave the previous cache intact so
  re-running a failed shard does not hit timings saved by the same run. Each
  save uses a new cache key, and `restore-keys` picks the newest.

Change `machine: [0, 1, 2, 3]` to use more or fewer machines. The actions are
shown by tag; if you pin `nuggocto/bunpo` to a commit SHA, also pass
`with: version: v0.2.2` (matching that commit's tag) so the installed binary is
pinned too.

## Common setups

- **Build once and share `.build/` (`bunpo plan`).** On larger Swift packages
  (especially on macOS runners), compiling on every matrix machine wastes build
  time. Run `swift build --build-tests` and `bash list-tests.sh | bunpo plan --total 4`
  in an upfront `build` job, upload `.build/`, `.bunpo/plan.json`,
  `.bunpo/timings.json`, and `tests.txt` (`include-hidden-files: true`), and
  have each `test` machine download them and run `bunpo split --index "$INDEX" --plan`
  with `swift test --skip-build`. Because `.build/` embeds absolute source paths,
  keep the same checkout path across jobs (GitHub Actions uses the same
  `$GITHUB_WORKSPACE` path across identical runners). The final `bunpo` job
  then needs neither Swift nor a build: `bunpo verify < tests.txt` and
  `bunpo merge` run on `ubuntu-latest`.
- **Skipped tests in XCTest vs. Swift Testing.** Swift Testing writes
  `<skipped>` elements into `xunit-swift-testing.xml`, so a suite whose every
  test is `.disabled(...)` stays untimed. SwiftPM's `--parallel --xunit-output`
  for `XCTestCase` currently omits `<skipped>` tags on `XCTSkip`, recording a
  skipped XCTest method's short execution time as a normal case.
- **Multiple test targets.** `swift test list` prefixes every suite with its
  target name (`TargetA.FastTests`, `TargetB.FastTests`), so packages with
  multiple `.testTarget` entries split cleanly without colliding.
- **Tests in a subdirectory (monorepo).** GitHub's
  `defaults.run.working-directory` does not apply to `uses:` steps
  (`actions/cache`, `upload-artifact`, `download-artifact`). If your package
  lives in `ios-core/`, keep `working-directory: ios-core` on `run` steps,
  prefix every `.bunpo/` path in `uses:` steps with `ios-core/.bunpo/`, and use
  suite-specific cache and artifact prefixes (such as
  `bunpo-ios-core-timings-` and `bunpo-ios-core-`).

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

Because `list-tests.sh` compiles the test targets before leasing the first
batch, `run-batch.sh` passes `--skip-build` so every batch skips compilation.

Save this helper as `run-batch.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

escaped=()
while IFS= read -r suite; do
  [ -n "$suite" ] && escaped+=("$suite")
done < <(sed 's/[][\.*^$+?(){}|/]/\\&/g' "$BUNPO_TESTS_FILE")

# Given no filter, swift test would run the whole suite.
if [ "${#escaped[@]}" -eq 0 ]; then
  exit 0
fi

IFS='|'
filter="^(${escaped[*]})/"
unset IFS

rm -f xunit.xml xunit-swift-testing.xml junit.xml junit.tmp.xml
status=0
swift test --skip-build --parallel --filter "$filter" --xunit-output xunit.xml || status=$?
xmls=()
for f in xunit.xml xunit-swift-testing.xml; do
  [ -f "$f" ] && xmls+=("$f")
done
if [ "${#xmls[@]}" -gt 0 ]; then
  {
    printf '<testsuites>\n'
    for f in "${xmls[@]}"; do
      sed -E \
        -e 's/^<\?xml[^?]*\?>//' \
        -e 's|<testsuites[^>]*/>||g' \
        -e 's|<testsuites[^>]*>||g' \
        -e 's|</testsuites>||g' \
        -e 's/classname="([^".]+\.[^".]+)\.[^"]*"/classname="\1"/g' "$f"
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
      - uses: swift-actions/setup-swift@v2
        with:
          swift-version: "6.4"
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

## iOS and macOS apps (Xcode)

macOS runners cost far more than Linux ones, and compiling an iOS app on every
matrix shard wastes most of the parallel speedup. Instead, compile once with
`xcodebuild build-for-testing` in a `build` job, pack
`DerivedData/Build/Products` with `tar` (preserving executable bits and
symlinks inside `.app` and `.xctest` bundles that `actions/upload-artifact`
otherwise strips), plan the split once with `bunpo plan`, run parallel
`xcodebuild test-without-building -only-testing:` shards on `macos-latest`,
and run `bunpo verify` and `bunpo merge` on `ubuntu-latest`.

This workflow was verified on GitHub Actions `macos-latest` (Xcode 26.6) with
both `XCTestCase` and Swift Testing `@Suite` targets (including nested
`@Suite`, prefix decoys, partial skips, and all-skipped classes; see
[docs/trials/2026-12-08-ios-xcode-github-actions-trial.md](../trials/2026-12-08-ios-xcode-github-actions-trial.md)).
It uses Xcode 16+'s built-in `-enumerate-tests` and
`xcrun xcresulttool get test-results tests` (no third-party converter required)
and emits Bunpō's `--format lines` format (`-` for failed suites, `skip` for
all-skipped suites, milliseconds otherwise).

Save this as `.github/workflows/ios-tests.yml` (replace `SampleApp.xcodeproj`
with `-workspace YourApp.xcworkspace` if you use a workspace, and `SampleApp`
with your scheme):

```yaml
name: iOS Tests

on:
  push:
    branches: [main]
  pull_request:

defaults:
  run:
    shell: bash

jobs:
  build:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v7
      - uses: nuggocto/bunpo@v0
      - uses: actions/cache/restore@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-ios-timings-${{ github.sha }}
          restore-keys: bunpo-ios-timings-
      - name: Build once for testing and plan split
        run: |
          SIM_ID=$(xcrun simctl list devices available -j | python3 -c '
          import json, re, sys
          data = json.load(sys.stdin)
          def ver(rt):
              return tuple(int(n) for n in re.findall(r"\d+", rt))
          for runtime, devs in sorted(data["devices"].items(), key=lambda kv: ver(kv[0]), reverse=True):
              if "iOS" not in runtime:
                  continue
              for d in devs:
                  if d.get("isAvailable") and "iPhone" in d.get("name", ""):
                      print(d["udid"])
                      sys.exit(0)
          sys.exit("no available iPhone simulator found")
          ')

          xcodebuild build-for-testing \
            -project SampleApp.xcodeproj \
            -scheme SampleApp \
            -destination "generic/platform=iOS Simulator" \
            -derivedDataPath DerivedData \
            CODE_SIGNING_ALLOWED=NO

          shopt -s nullglob
          xctestruns=(DerivedData/Build/Products/*.xctestrun)
          if [ "${#xctestruns[@]}" -ne 1 ]; then
            echo "expected 1 .xctestrun under DerivedData/Build/Products, found ${#xctestruns[@]}" >&2
            exit 1
          fi
          xctestrun="${xctestruns[0]}"

          xcodebuild test-without-building \
            -xctestrun "$xctestrun" \
            -destination "id=$SIM_ID" \
            -enumerate-tests \
            -test-enumeration-format json \
            -test-enumeration-output-path enumerated.json

          python3 - enumerated.json > tests.txt <<'PY'
          import json, sys
          data = json.load(open(sys.argv[1], encoding="utf-8"))
          if data.get("errors"):
              sys.exit(f"enumerate-tests reported errors: {data['errors']}")
          classes = set()
          for entry in data.get("values", []):
              for target in entry.get("children", []):
                  tname = target.get("name", "").removesuffix(".xctest")
                  for child in target.get("children", []):
                      if child.get("kind") == "test":
                          sys.exit(f"top-level @Test outside a @Suite: {tname}/{child.get('name', '')}")
                      cname = child.get("name", "")
                      if tname and cname:
                          classes.add(f"{tname}/{cname}")
          if not classes:
              sys.exit("no test classes found in enumerated.json")
          for c in sorted(classes):
              print(c)
          PY

          bunpo plan --total 4 < tests.txt
          tar -cf build-products.tar -C DerivedData/Build Products
      - uses: actions/upload-artifact@v7
        with:
          name: ios-build
          path: build-products.tar
          retention-days: 1
      - uses: actions/upload-artifact@v7
        with:
          name: ios-plan
          path: |
            tests.txt
            .bunpo/
          include-hidden-files: true
          retention-days: 1

  test:
    needs: build
    strategy:
      fail-fast: false
      matrix:
        machine: [0, 1, 2, 3]
    runs-on: macos-latest
    steps:
      - uses: nuggocto/bunpo@v0
      - uses: actions/download-artifact@v8
        with:
          name: ios-build
      - uses: actions/download-artifact@v8
        with:
          name: ios-plan
      - name: Run this machine's tests without rebuilding
        env:
          INDEX: ${{ strategy.job-index }}
          TOTAL: ${{ strategy.job-total }}
        run: |
          mkdir -p DerivedData/Build
          tar -xf build-products.tar -C DerivedData/Build

          bunpo split --index "$INDEX" --plan > mine.txt
          only=()
          while IFS= read -r id; do
            [ -n "$id" ] && only+=("-only-testing:$id")
          done < mine.txt

          # Given no -only-testing flags, xcodebuild runs the whole suite.
          if [ "${#only[@]}" -eq 0 ]; then
            bunpo record --index "$INDEX"
            exit 0
          fi

          SIM_ID=$(xcrun simctl list devices available -j | python3 -c '
          import json, re, sys
          data = json.load(sys.stdin)
          def ver(rt):
              return tuple(int(n) for n in re.findall(r"\d+", rt))
          for runtime, devs in sorted(data["devices"].items(), key=lambda kv: ver(kv[0]), reverse=True):
              if "iOS" not in runtime:
                  continue
              for d in devs:
                  if d.get("isAvailable") and "iPhone" in d.get("name", ""):
                      print(d["udid"])
                      sys.exit(0)
          sys.exit("no available iPhone simulator found")
          ')

          shopt -s nullglob
          xctestruns=(DerivedData/Build/Products/*.xctestrun)
          if [ "${#xctestruns[@]}" -ne 1 ]; then
            echo "expected 1 .xctestrun under DerivedData/Build/Products, found ${#xctestruns[@]}" >&2
            exit 1
          fi
          xctestrun="${xctestruns[0]}"
          rm -rf TestResults.xcresult test-results.json bunpo-times.txt
          status=0
          xcodebuild test-without-building \
            -xctestrun "$xctestrun" \
            -destination "id=$SIM_ID" \
            -resultBundlePath TestResults.xcresult \
            "${only[@]}" || status=$?

          if [ ! -d TestResults.xcresult ]; then
            if [ "$status" -eq 0 ]; then
              echo "xcodebuild wrote no TestResults.xcresult" >&2
              exit 1
            fi
            exit "$status"
          fi

          xcrun xcresulttool get test-results tests --path TestResults.xcresult > test-results.json
          python3 - test-results.json bunpo-times.txt <<'PY'
          import json, os, sys

          data = json.load(open(sys.argv[1], encoding="utf-8"))
          agg = {}  # "Target/Class" -> [dur_sec, failed, passed]

          def walk(node, target=None, suite=None):
              ntype = node.get("nodeType")
              name = node.get("name", "")
              if ntype in ("Unit test bundle", "UI test bundle"):
                  target = name.removesuffix(".xctest")
              elif ntype == "Test Suite":
                  if suite is None and target:
                      suite = name
              elif ntype == "Test Case":
                  if target and suite:
                      key = f"{target}/{suite}"
                      cur = agg.setdefault(key, [0.0, False, False])
                      dur = node.get("durationInSeconds")
                      if dur is not None:
                          cur[0] += max(0.0, float(dur))
                      res = node.get("result", "")
                      if res == "Passed":
                          cur[2] = True
                      elif res not in ("Skipped", "Expected Failure"):
                          cur[1] = True
              for child in node.get("children", []):
                  walk(child, target, suite)

          for root in data.get("testNodes", []):
              walk(root)

          lines = []
          for key, (dur, failed, passed) in sorted(agg.items()):
              if failed:
                  lines.append(f"{key} -")
              elif not passed:
                  lines.append(f"{key} skip")
              else:
                  lines.append(f"{key} {round(dur * 1000)}")
          tmp = f"{sys.argv[2]}.tmp"
          with open(tmp, "w", encoding="utf-8") as f:
              if lines:
                  f.write("\n".join(lines) + "\n")
          os.replace(tmp, sys.argv[2])
          PY
          bunpo record --format lines --index "$INDEX" bunpo-times.txt
          exit "$status"
      - if: ${{ !cancelled() }}
        uses: actions/upload-artifact@v7
        with:
          name: bunpo-ios-${{ strategy.job-index }}
          path: |
            .bunpo/manifest-*.json
            .bunpo/report-*.json
          include-hidden-files: true

  bunpo:
    needs: test
    if: ${{ !cancelled() }}
    runs-on: ubuntu-latest
    steps:
      - uses: nuggocto/bunpo@v0
      - uses: actions/download-artifact@v8
        with:
          name: ios-plan
      - uses: actions/download-artifact@v8
        with:
          pattern: bunpo-ios-*
          path: .bunpo
          merge-multiple: true
      - name: Verify the assignment
        run: bunpo verify < tests.txt
      - name: Merge timings
        run: bunpo merge
      - if: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.test.result == 'success' }}
        uses: actions/cache/save@v6
        with:
          path: .bunpo/timings.json
          key: bunpo-ios-timings-${{ github.run_id }}-${{ github.run_attempt }}
```

Notes for Xcode suites:

- **Workspaces and test plans.** Pass `-workspace YourApp.xcworkspace` instead
  of `-project SampleApp.xcodeproj` if you use an Xcode workspace. When a
  scheme has a single `.xctestplan`, `xcodebuild build-for-testing` writes one
  `.xctestrun` file. If a scheme configures multiple test plans and produces
  more than one `.xctestrun`, select the plan's `.xctestrun` file by name
  instead of matching `*.xctestrun`.
- **macOS app targets.** Replace the simulator lookup and `-destination` flags
  with `-destination "platform=macOS"` in both `build` and `test`; the rest of
  the workflow (`build-for-testing`, `-enumerate-tests`, `-only-testing:`, and
  `xcresulttool`) is identical.
- **Older Xcode (before Xcode 16).** Both
  `-enumerate-tests -test-enumeration-format json` and
  `xcrun xcresulttool get test-results tests` require Xcode 16 or later. On
  Xcode 15 or older, list your test classes from source or your test plan and
  pipe `xcodebuild` through a JUnit converter such as `xcbeautify --report junit`
  (with `NSUnbufferedIO=YES` and `set -o pipefail`) using
  `bunpo record --file-from classname`.
- **Keep `machine:` count and `bunpo plan --total` equal.** Change both when
  scaling the macOS matrix up or down.

## If something fails

- **`list-tests.sh` complains about a top-level `@Test` outside a `@Suite`.**
  Wrap free `@Test` functions in a `@Suite` struct so Bunpō can assign and
  record them independently of other suites in the target.
- **`record` says `junit.xml` does not exist.** Check that `--parallel` is
  present on `swift test`: SwiftPM omits the XCTest xUnit file without
  `--parallel`.
- **`record` says files were not assigned to this machine.** Check that the
  `--filter` expression anchors each suite with `^(` and `)/` and escapes dots.
- **`merge` says a machine's report is missing.** A `test` job stopped before
  uploading its files. Its own log says why.
- **`verify` says machines used different inputs or timings.** The machines
  listed different test suites or restored different timing files. The message
  names the machines that differed.

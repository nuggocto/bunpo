# Live GitHub Actions trial on an iOS Xcode app

Date: 2026-12-08. Bunpō `v0.2.2`, installed through `nuggocto/bunpo@v0`.

To verify the Xcode build-once recipe in the [Swift and iOS guide](../guides/swift.md#ios-and-macos-apps-xcode)
against real `xcodebuild` and `xcresulttool` (which cannot run in Linux
containers), we ran a temporary verification workflow on GitHub Actions
`macos-latest` (Xcode 26.6) and `ubuntu-latest`
([run 47955244800](https://github.com/nuggocto/bunpo/actions/runs/47955244800)).

## Setup

- Runner images: `macos-latest` (Apple Silicon, Xcode 26.6) for `build` and
  the two parallel `test` shards; `ubuntu-latest` for the final `bunpo`
  verify/merge job.
- Minimal SwiftUI iOS 17 app (`SampleApp`) with unit-test bundle
  `SampleAppTests` containing six suites exercising both `XCTestCase` and
  Swift Testing (`@Suite`):
  - `FastTests` (2 passing `XCTestCase` methods)
  - `FastTestsExtra` (prefix decoy to verify `-only-testing:SampleAppTests/FastTests` does not leak)
  - `SlowTests` (`XCTestCase` sleeping 150 ms)
  - `SkipsTests` (1 passing + 1 `XCTSkip`)
  - `AllSkippedTests` (1 `XCTSkip`, no passing cases)
  - `ModernTests` (Swift Testing `@Suite` with 1 passing test, 1 `.disabled("example")`, and a nested `@Suite struct Inner`)

## What ran and results

- **`build` (`macos-latest`, 5m 41s including `xcodegen` install and simulator boot):**
  compiled once with `xcodebuild build-for-testing -destination "generic/platform=iOS Simulator" -derivedDataPath DerivedData CODE_SIGNING_ALLOWED=NO`,
  enumerated all six suites via `xcodebuild test-without-building -xctestrun ... -enumerate-tests -test-enumeration-format json`,
  planned a 2-machine split with `bunpo plan --total 2`, and archived
  `DerivedData/Build/Products` with `tar`.
- **`test (0)` and `test (1)` (`macos-latest`, 4m 08s and 3m 08s including runner queue time):**
  extracted `build-products.tar` without recompiling, ran
  `bunpo split --index "$INDEX" --plan`, executed only their assigned 3 suites
  via `xcodebuild test-without-building -only-testing:...`, extracted timings
  from `TestResults.xcresult` via `xcrun xcresulttool get test-results tests`,
  and recorded them with `bunpo record --format lines`:
  - Machine 0 ran `AllSkippedTests`, `FastTestsExtra`, `SkipsTests` (no decoy leakage).
  - Machine 1 ran `FastTests`, `ModernTests` (including nested `Inner`), `SlowTests` (no decoy leakage).
- **`bunpo` (`ubuntu-latest`, 7s):** verified all 6 suites across 2 machines
  (`assignment verified: 6 tests across 2 machines, each assigned exactly once`)
  and merged into `.bunpo/timings.json`:

```json
{"version":2,"run":1,"merged_runs":["47955244800"],"tests":{"SampleAppTests/AllSkippedTests":{"samples":[],"last_seen":1},"SampleAppTests/FastTests":{"samples":[1],"last_seen":1},"SampleAppTests/FastTestsExtra":{"samples":[3],"last_seen":1},"SampleAppTests/ModernTests":{"samples":[133],"last_seen":1},"SampleAppTests/SkipsTests":{"samples":[3],"last_seen":1},"SampleAppTests/SlowTests":{"samples":[152],"last_seen":1}}}
```

`SampleAppTests/AllSkippedTests` emitted `skip` and stayed seen with empty
`samples` (`[]`), while `SampleAppTests/SkipsTests` (1 pass, 1 skip) and
`SampleAppTests/ModernTests` (nested `@Suite` folded onto the outer suite)
recorded timed samples.

## Follow-up refinements folded into the guide

After the trial, the guide workflow was refined to:

1. Upload `tests.txt` and `.bunpo/` as a separate `ios-plan` artifact so the
   final `ubuntu-latest` `bunpo` job never downloads `build-products.tar`.
2. Fail loudly if `DerivedData/Build/Products/*.xctestrun` matches zero or
   more than one file (for schemes with multiple test plans).
3. Fail loudly in `enumerated.json` if `errors` is non-empty or a top-level
   `@Test` function sits outside a `@Suite`.

# Changelog

All notable changes to Bunpō are recorded here. Release binaries and checksums
start at `v0.0.3` on [GitHub Releases](https://github.com/nuggocto/bunpo/releases).

## [v0.3.1] - 2026-12-08

### Upgrading from v0.3.0

- No CLI flag, `timings.json`, manifest, plan, run report, or queue protocol format changes.

### Fixed

- Escape control characters in `--queue --status` problem paths and init-conflict warnings using the same `safePath` formatting as static mode.
- Update the `bunpo record` missing-file JUnit hint for Vitest to point to the Vitest guide's inline reporter with `--format lines`, keeping `addFileAttribute: true` as the JUnit fallback.

### Changed

- Move test-only `EncodeEvent` and `DecodeEvent` helpers out of `internal/queue`'s exported API into `internal/queue` test helpers.
- Drop the unused `version` field from private `worker/package.json`.
- Build `Dockerfile` in CI's `build` job so Docker packaging stays verified.
- Remove `PROJECT.md` and clean up references across documentation and tests.

## [v0.3.0] - 2026-12-08

### Upgrading from v0.2.2

- No CLI, `timings.json`, manifest, plan, run report, or queue protocol format changes. Together with `v0.2.1` (per-machine speed factors) and `v0.2.2` (sub-file `file::selector` splitting), this release completes the `0.3.0` milestone.

### Added

- [Swift and iOS guide](docs/guides/swift.md) covering both Swift packages (`swift test --parallel --xunit-output` in static and live-queue modes, supporting Swift Testing `@Suite`, `XCTestCase`, and nested suites) and Xcode iOS/macOS apps (build-once `xcodebuild build-for-testing` with `tar`-archived build products, `-enumerate-tests`, `bunpo plan`, parallel `macos-latest` `xcodebuild test-without-building -only-testing:` shards, `xcrun xcresulttool get test-results tests`, and `ubuntu-latest` `bunpo verify` / `bunpo merge`).
- Swift 6 golden test fixture (`internal/junit/testdata/swift/`) generated from `swift:6.4.3-noble` and verified by `TestGolden/swift`, `TestRecordRealReports/swift`, and all 11 static and live-queue `guidecheck` scenarios (including prefix decoys, nested `@Suite` folding, mixed `XCTestCase` + Swift Testing, killed machines, and `SIGKILL` tests), plus `TestSwiftXcodeWorkflowSyntax` for the Xcode workflow blocks.
- Live GitHub Actions trial record for the Xcode iOS build-once workflow on `macos-latest` (Xcode 26.6) in [docs/trials/2026-12-08-ios-xcode-github-actions-trial.md](docs/trials/2026-12-08-ios-xcode-github-actions-trial.md).

## [v0.2.2] - 2026-12-07

### Upgrading from v0.2.1

- No `timings.json`, manifest, plan, run report, or queue protocol version bump is required; existing timing caches and file-only runs work unchanged.
- **Filenames containing `::`:** identifiers containing `::` (such as `Foo::Bar`) were previously treated as one filename and are now parsed as `file::selector` (`Foo` + `Bar`).
- **Recording split files:** splitting a dominant file into `file::selector` entries requires either the guide's `--format lines` helper (recommended for class, example-ID, or `line:column` selectors) or `--case-from name` with `--format junit` for top-level test functions.

### Added

- Sub-file splitting via `file::selector` identifiers across static mode (`split`, `plan`, `record`, `verify`, `merge`) and the live queue (`--queue`, `bunpo-server`, and Cloudflare Worker). Bunpō splits on the first `::`, canonicalizes the file path, preserves the selector verbatim (including `/`, `\`, spaces, and `..` inside parametrized names), and rejects mixing `<file>` and `<file>::<selector>` in one run while letting historical `<file>` and new `<file>::<selector>` entries coexist in `timings.json`.
- Opt-in `--case-from name` flag (with `--format junit`, on `bunpo record` and `bunpo --queue`) that keys `<testcase>` elements from split files as `file::name` while keeping unsplit files aggregated by file.
- Backwards-compatible `skip` marker in `--format lines` (`path<ws>skip`) so fully skipped files or cases stay seen and untimed in `timings.json` and report `skipped` in live-queue mode without pulling medians down to `0 ms`.
- Real-runner verified `## Splitting a dominant file` sections in the [pytest](docs/guides/pytest.md), [RSpec](docs/guides/rspec.md) (including `it_behaves_like` shared examples), and [Playwright](docs/guides/playwright.md) guides, tested in both static and live-queue modes by `guidecheck`.
- Architectural decision record for sub-file splitting ([docs/decisions/0004-sub-file-splitting.md](docs/decisions/0004-sub-file-splitting.md)).

## [v0.2.1] - 2026-12-07

### Upgrading from v0.2.0

- `plan.json`, `manifest-<index>.json` and `report-<index>.json` move to version 3 to carry per-machine speed factors (`speed` / `speeds`). Every job in one run (`plan`, `split`, `record`, `verify`, `merge` and `--queue --status`) must use the same Bunpō version; a `v0.2.0` job fails on a version 3 file with `manifest version 3; this build reads version 2` (or `plan`, `run report`).
- `timings.json` stays at version 2, so existing timing caches work without migration. If an existing cache already holds raw timings collected from mixed-speed machines, pick one machine class as speed `1` (for example `--speeds 1.6,1`) and keep that baseline; old mixed samples age out after five runs as the median window refills.

### Added

- Per-machine speed factors via `--speeds` and `BUNPO_SPEEDS` on `bunpo plan` and `bunpo split` (comma-separated positive decimals relative to a speed-`1` reference, such as `--speeds 1.6,1`, with optional spaces around commas). Dealing minimizes `(load + duration) / speed` in exact 128-bit integer arithmetic with no floats, and hashes canonical speeds into the split digest whenever any speed differs from `1` so `verify` catches mismatched scales. Default speed-`1` splits keep their exact previous digests.
- Record-time speed normalization in `bunpo record`: timed files are multiplied by the machine's `speed` from `manifest-<index>.json` back to speed-`1` baseline units (rounded half-up once per file), so repeated mixed-speed runs stay balanced instead of dividing fast-machine durations twice.
- Speed-aware summary output showing predicted finish times per machine and checking whether the longest file exceeds the fastest machine's proportional share (`largest / max(speeds) > total / sum(speeds)`).

### Fixed

- Remove an already-expired build from `BuildIndex`'s in-memory map as well as SQLite in the Cloudflare Worker when its final update arrives after retention, and cap `decideStatus` problem-list collection at 50 while scanning to match the Go server.

## [v0.2.0] - 2026-12-07

### Upgrading from v0.1.x

- `timings.json` moves to version 2, which adds `merged_runs`: the IDs of the last 30 merged runs. This release reads version 1 and writes version 2 on the next `merge`. A `v0.1.x` binary reads only version 1, so a branch still pinned to `v0.1.x` that restores a cache written by this release fails with `timing file version 2; this build reads version 1`. Upgrade every branch that shares the cache, or change the cache key prefix (for example from `bunpo-timings-` to `bunpo-timings-v2-`).
- `plan.json`, `manifest-<index>.json` and `report-<index>.json` move to version 2 and carry the run ID. Every job in one run (`plan`, `split`, `record`, `verify`, `merge` and `--queue --status`) must use the same Bunpō version; a `v0.1.x` job fails on a version 2 file with `manifest version 2; this build reads version 1` (or `plan`, `run report`).
- On GitHub Actions, `merge` and `--queue --status` now append a Markdown summary to the job page, because GitHub always sets `GITHUB_STEP_SUMMARY`. A failed write only warns and never changes the exit code.
- One CI run now has one run ID. A workflow that runs two `bunpo merge` steps into the same `timings.json` in one run would see the second skipped as already merged; give each step its own `--run-id`, such as `"$GITHUB_RUN_ID-unit"` and `"$GITHUB_RUN_ID-e2e"`.
- A file whose every case was skipped no longer records a time (see Changed). Files that are always skipped on some runners keep the times recorded where they run.

### Added

- Read the machine index and total from `BUNPO_INDEX` and `BUNPO_TOTAL`, or from GitLab CI (`CI_NODE_INDEX`, converted from 1-based, and `CI_NODE_TOTAL`), Buildkite (`BUILDKITE_PARALLEL_JOB` and `BUILDKITE_PARALLEL_JOB_COUNT`) and CircleCI (`CIRCLE_NODE_INDEX` and `CIRCLE_NODE_TOTAL`), so `--index` and `--total` can be left out. A flag wins over `BUNPO_*`, which wins over the CI provider, and Bunpō prints where each value came from on standard error. `plan` reads only `--total` or `BUNPO_TOTAL`, since a plan job is not one of the parallel jobs. See [CI provider detection](docs/cli.md#ci-provider-detection-index-total-and-run-id).
- Give each CI run an ID, from `--run-id`, `BUNPO_RUN_ID`, or the provider (`GITHUB_RUN_ID`, `FORGEJO_RUN_ID`, `CI_PIPELINE_ID` on GitLab, `BUILDKITE_BUILD_ID`, `CIRCLE_WORKFLOW_ID`, `CI_PIPELINE_NUMBER` on Woodpecker, `BUILD_TAG` on Jenkins; Gitea Actions uses `GITHUB_RUN_ID` with `GITEA_ACTIONS=true`). `split`, `plan` and `--queue --status` write it into their files and `record` copies it from the manifest. `verify` and `merge` fail with status 1 when files come from different runs, and `split --plan` rejects a plan from another run. `merge` skips a run already in `merged_runs` and removes its reports, so re-running the final job cannot count a run twice. An empty run ID, as in local use, is never recorded.
- Tested workflow guides for GitLab CI, Buildkite, CircleCI, Forgejo and Gitea Actions, Woodpecker CI, and Jenkins in [docs/ci/](docs/ci/), covering static splitting and live-queue mode.
- `bunpo summary` prints the slowest timed files from `timings.json` as text or Markdown (`--top`, 1 to 100, default 10).
- `merge` prints a `slowest:` line with the three slowest files the merged run saw, and appends a Markdown summary of the ten slowest to `GITHUB_STEP_SUMMARY` when it is set.
- `--queue --status` prints a `flaky (passed on retry):` line for tests that failed or errored and then passed in the same build, and appends a Markdown summary (verdict, counts, flaky, failed and unresolved tests, slowest files) to `GITHUB_STEP_SUMMARY` when it is set. Summaries are capped at 64 KiB.
- Guides for bun test, Minitest, Cypress, PHPUnit, Java and Kotlin (Maven and Gradle), C# (`dotnet test`), Flutter and Dart, and Go (split by package import path). `guidecheck` runs each guide's static and live-queue steps against the real runner, in a container for Cypress, PHPUnit, Java, C# and Dart.

### Changed

- `bunpo record` records no time for a file whose every case was skipped, and says how many such files it saw. The file stays seen and keeps its earlier times, as a failed file does. Before, it recorded the skipped cases' few milliseconds as a full run, which pulled the file's median down; `bunpo --queue --status` already wrote such files untimed.
- `docs/queue-protocol.md` now matches the servers on storage errors: a clean failed write returns `503 storage_error`, and an uncertain write on `bunpo-server --data` marks the build broken and returns `500 internal_error`. The paging and lease examples, and the exit codes in the docs, also match the code.

### Fixed

- Delete a command's earlier output before checking its flags. `split`, `plan`, `record` and `bunpo --queue --status` already deleted their own leftover file from an earlier attempt, but only after their flag checks passed. A call that failed on a bad flag (such as `record --format bogus`, or `--status` with no token) left the old file in place, and a later `merge` in the same directory could take a report from an earlier attempt as this one's.
- List only files the merged run saw in `merge`'s slowest summary. A renamed or deleted file keeps its samples until it is pruned after 30 unseen merges, and was listed as slow on every run in between.
- Reject a JUnit report with a `<testcase>` nested inside another, and accept a report or lines file that starts with a UTF-8 byte order mark, as Windows tools often write.
- Bound each `bunpo --queue` heartbeat to one heartbeat interval, so a stalled connection retries instead of waiting out the 30 s client timeout past the lease TTL. Cap a server's `retry_after_ms` at 60 s, and stop with an error when the server leases a test that is not in this runner's list.
- Send plain error messages from the Cloudflare Worker, without the code and status repeated in front, and keep the failed and unresolved counts in the build list current while a build runs. Build list updates now run one at a time, so a late `running` entry can no longer overwrite the final one.
- Save a Worker lease extension from the same clamped clock the lease used, so a backward clock step can never store a deadline earlier than the one promised to the runner.
- Serve the dashboard at `/index.html` from `bunpo-server`, as the Worker does, and clear the build heading, build count and live status on sign-out.
- Retry a dashboard build's first load after a network error, `429` or `5xx`, with the same backoff as auto-refresh. Before, a temporary error on opening a build stopped auto-refresh until someone pressed Refresh.
- Size the `bunpo --queue --status` report from the server's test total only up to the protocol's 20,000-test limit, so a wrong total can no longer ask for a huge allocation before paging starts.
- Fail `scripts/smoke-server.sh` when another process already holds its port, instead of checking that process, and remove the benchmark's temporary directory when a run fails.
- Fail `bunpo --queue` worker mode immediately when the test command cannot start (for example, a missing binary), instead of reporting batch errors and burning `max_attempts` on every leased test. Stop retrying `429 too_many_runners`, reject query strings and fragments in queue URLs, and add jitter to transient heartbeat retries.
- Reject an empty `--format lines` report on a non-empty shard in `bunpo record`, cap distinct files per report at 200,000, enforce `samples` and `merged_runs` length limits during JSON streaming in `timings.json`, and cap `predictions_ms` at 20,000 entries during `/init` decoding.
- Quote paths that contain control characters in CLI text and stderr output, neutralize line breaks in Markdown summaries and GitHub Actions info lines, validate test and attempt status enums returned by a queue server, and escape `version` in `scripts/install.sh` error lines.
- Fix Cloudflare Worker alarm and `BuildIndex` edge cases: re-check the expected alarm after awaiting a build-index sync so a concurrent finish cannot lose its retention alarm, reset the index retry counter when a build becomes terminal, abort the Durable Object if in-memory event application fails after SQLite commit, and skip writing expired or capped-out builds to `BuildIndex` SQLite.
- Strip CI and `BUNPO_*` environment variables in `benchmark` so running it inside CI does not tag simulated runs with the host run ID.

## [v0.1.4] - 2026-11-28

### Fixed

- Apply the documented exit status rule on Windows too: `bunpo --queue` now counts a test command exit status above `128` as signaled on every platform. Before, Windows only counted negative statuses, so a crash or Ctrl-C (a large NTSTATUS code such as `0xC0000005`) could let a JUnit batch with a failed file accept a passing sibling from a partial run instead of retrying it.
- Keep embedded credentials in a queue URL out of `bunpo --queue` error messages. The URL is now checked for credentials before any other rule, and errors name only the host, not the URL.
- Return the storage error from `GET /api/v1/builds` on `bunpo-server` when the journal rejects finalizing an overdue build, as `GET /api/v1/builds/{build}` does, instead of `200` with the build still `running`.
- Install the highest stable `vN.x.y` release for a major tag such as `uses: nuggocto/bunpo@v0`, instead of the first one in GitHub's listing order, so a backport published after a newer release in the same major is never picked.
- Clear the previous build's verdict and details in the dashboard when opening another build, so a build that fails to load no longer shows the earlier build's results under its name.
- Ignore a second click on a dashboard pager ("Load next page" or "Load next 200 tests into timeline") while its page is loading, which appended the same page twice.
- Remove the runner's `queue-<runner-id>.txt` batch file when `bunpo --queue` exits, so a reused workspace no longer keeps one file per run.

## [v0.1.3] - 2026-11-28

### Fixed

- Both live-queue servers now read the `cursor` and `limit` parameters of `GET /api/v1/builds/{build}/tests` the same way: plain decimal digits, with `cursor` from 0 to 20,000. Before, `bunpo-server` accepted spellings such as `007` or `+5` that the Cloudflare Worker rejected, and the Worker answered an empty page for a cursor too large for `bunpo-server`, which rejected it.
- Bound transient heartbeat retries in `bunpo --queue` to the same 2-minute retry budget used for foreground requests: if heartbeats keep failing transiently past the budget while a batch runs, the runner stops the test command (`SIGTERM`, then `SIGKILL` after 5 s), sends no report for that batch, and exits 1 once the command exits. A successful heartbeat resets the budget.
- Re-check `GET /api/v1/builds/{build}` once after the last `/tests` page in `bunpo --queue --status` before writing `report-0.json`, so a late `init` conflict on a finished `failed` build suppresses the report even though the verdict stays `failed`.
- Serialize release promotion in `.github/workflows/release.yml`. A release becomes `latest` only if no newer stable release exists, and moves its major tag (`v0`) only if it is the newest in that major, so concurrent or re-run workflows cannot move `latest` or `v0` backwards.
- Replace the placeholder tokens in the systemd example in `docs/self-hosting.md` with commands that create `/etc/bunpo/env` at mode `0640` (`root:bunpo`) first and fill it from the step-1 tokens. If you copied the old systemd example verbatim, rotate both tokens using [Token rotation](docs/self-hosting.md#token-rotation).
- Verify ownership, non-symlink status, and non-group/world-writable permissions (`0700` when created) for `/tmp/bunpo-fixtures` in `internal/junit/testdata/generate.sh` and `guidecheck`.

### Changed

- Remove the unused `go mod download` step from `Dockerfile` and build with `GOPROXY=off GOFLAGS=-mod=readonly`, keeping `bunpo-server` container builds offline and standard-library-only.
- Document in `docs/queue-protocol.md` and `docs/book.md` that test command exit statuses above `128` count as signaled (matching how shells report a child killed by signal `n` as `128 + n`), so sibling files are retried rather than trusted as clean passes.

## [v0.1.2] - 2026-11-26

### Fixed

- Keep retrying live-queue dashboard details after a failed page request (such as HTTP 503) even when the build status is already terminal, stopping polling only once timeline and test details catch up to the latest status or retries run out.
- Keep the timeline's "Load next 200 tests into timeline" pager visible when the loaded tests have no lease attempts yet, instead of hiding the pager behind an empty state.
- Show an error message instead of failing silently when signing into the dashboard with `sessionStorage` blocked, keeping the token field intact.
- Correct the LaTabdhir PostgreSQL prose summary in `docs/trials/2026-11-21-souhib-local-trial.md` to match its measured table (`369.0–379.3 s`, 2.8–5.7% above the 359 s prediction).

## [v0.1.1] - 2026-11-26

### Fixed

- Reload all currently loaded timeline and test pages from cursor 0 along the `next_cursor` chain on live-queue dashboard refresh (stopping early when `next_cursor` is null), so multi-page views keep loaded pages without holding stale test states or missing tests that newly match a filter.
- Retry failed `BuildIndex` updates in the Cloudflare Worker (`BuildDO`) by alarm with exponential backoff (60 s up to 1 h, capped at 8 retries, never past the 7-day deletion alarm) so finished builds converge in the build list without a client request.
- Name `bunpo --queue` batch files by runner ID (`queue-<runner-id>.txt`) instead of `--index` so two runners sharing `--index` and `--dir` do not overwrite each other's test list.
- Fail the `bunpo-server` release smoke check explicitly when its checksum is missing from `SHA256SUMS` or does not match.

## [v0.1.0] - 2026-11-26

### Added

- Live-queue mode (`bunpo --queue` and `--status`) for pulling test batches as machines finish, reassigning work from killed or slow runners, and writing `report-0.json` for `bunpo merge`.
- Cloudflare Worker queue server (`worker/`) backed by SQLite Durable Objects with 7-day automatic cleanup.
- Standalone Go queue server (`bunpo-server`) with optional `--data DIR` persistence, cross-compiled release binaries, and a `scratch` `Dockerfile`.
- Read-only web dashboard served by both `bunpo-server` and the Cloudflare Worker, showing recent builds, a per-machine lease timeline, slowest files, and failed, unresolved, or retried tests.
- CLI reference (`docs/cli.md`), self-hosting guide (`docs/self-hosting.md`), live-queue protocol specification (`docs/queue-protocol.md`), live-queue workflows in all five runner guides, and Cloudflare Free-plan trial record (`docs/trials/2026-11-25-cloudflare-free-trial.md`).

### Changed

- **For existing `@v0` static-mode users:** static commands (`split`, `plan`, `record`, `merge`, `verify`, `version`), `.bunpo/` file formats, and exit codes are unchanged.
- The `bunpo` CLI binary grew from 3.2 MiB (3,338,400 bytes on `linux/amd64` in `v0.0.7`) to 7.0 MiB (7,336,096 bytes on `linux/amd64`; 6.4 to 7.2 MiB across targets) because it now includes Go's standard library HTTP/TLS client for `--queue`. `bunpo-server` binaries are 6.4 to 7.1 MiB across targets.

## [v0.0.7] - 2026-11-23

### Changed

- Rename the GitHub Action display name in `action.yml` to `Setup Bunpo` for GitHub Marketplace.

### Fixed

- Publish releases as prereleases in `.github/workflows/release.yml` until cross-OS `check` jobs pass, then promote stable tags (`--prerelease=false --latest`) and move `v0`.
- Forward `github.token` from `action.yml` only on `https://github.com`, and restrict `@v0` major-tag API matching in `scripts/install.sh` to stable `vX.Y.Z` tags.
- Delete any leftover `report-<index>.json` at the start of `bunpo record` so a failed retry leaves no stale report behind for `merge`.
- Format large durations in `formatMS` with integer millisecond math to avoid `time.Duration` nanosecond overflow above ~292 years.
- Gate `actions/cache/save` on passing test jobs in CI and all five runner guides, widen `find` patterns in the pytest and Playwright guides to match runner defaults (including symlinks), and document the complete `bunpo plan` flow for concurrent pushes and re-runs.
- Verify that each shard's `report-<index>.json` covers its assigned files in `guidecheck`, and switch the Playwright guide from `--test-list` to case-sensitive anchored regex arguments (`/^\/abs\/path$/`) so filenames starting with `[` (such as Next.js dynamic routes) work without failing Playwright's test-list parser.

## [v0.0.6] - 2026-11-22

### Added

- Accept `-version` and `--version` flags alongside `bunpo version`.
- Live GitHub Actions trial report on LaTabdhir (`docs/trials/2026-11-22-souhib-github-actions-trial.md`).

### Changed

- Corrected Playwright JUnit retry timing behavior in `docs/guides/playwright.md` (Playwright sums attempt durations by default and records only the final passing attempt when `includeRetries: true`) and documented heterogeneous self-hosted runners and queue delays.
- Updated `README.md`, `docs/book.md`, and guides to reflect two-column timing files, current benchmark timings, and the live GitHub Actions trial.

## [v0.0.5] - 2026-11-22

### Added

- Support `-` as the second column in `--format lines` reports to mark a failed file as seen without recording a timing, matching JUnit report semantics.
- Full-cost inline Vitest reporter in `docs/guides/vitest.md` (recording environment setup, imports, collection, setup, and test duration via `mod.diagnostic()`, and `-` for failed modules) and monorepo, coverage-threshold, sidecar, and filtered-suite guidance across all five runner guides.
- Terminal recording (`docs/demo.gif`, `docs/demo.tape`) in `README.md` and local trial results on LaTabdhir and Majlisna (`docs/trials/2026-11-21-souhib-local-trial.md`).

### Fixed

- Reject `null` elements inside `timings.json` `samples` arrays instead of decoding them as `0 ms`.
- Clamp `junit` report `limitReader` reads at the byte limit so bytes past the cap cannot mask size-limit errors with syntax or line-count errors.
- Avoid creating a missing `--dir` directory when `bunpo split --plan` fails, and pluralize missing-machine messages in `bunpo merge`.
- Paginate the GitHub Releases API (up to 10 pages) and validate matched tags against the release-tag pattern during major-tag (`@v0`) installs in `scripts/install.sh`.
- Emit `-` for failed packages in `scripts/dogfood.sh` so failed packages stay seen without warnings.

### Changed

- Parse versioned JSON in a single pass on the happy path in `internal/jsonfile`, falling back to a header check only on error.
- Add a zero-allocation canonicalization fast path in `internal/split`, reuse the SHA-256 digest buffer, preallocate shards, remove duplicate key sorting in `timing.Decode`, and use stack buffers in `timing.Median` (cutting `BenchmarkSplit` on 50,000 tests from 252k to 403 allocations and ~49 ms to ~31 ms).

## [v0.0.4] - 2026-11-21

### Fixed

- Require nested JSON members in `timings.json` (`samples`, `last_seen`) and run reports (`timed`, `ms`), reject `null` shards in `plan.json`, and return zero values on decode validation errors.
- Reject non-canonical test identifiers in `timings.json` and `merge` reports.
- Flag out-of-range manifest indexes and sort missing test lists deterministically in `manifest.Verify`.
- Validate `--path-prefix` upfront in `bunpo record` (including on empty shards) and sort report map keys so errors are deterministic.
- Delete any leftover `plan.json` at the start of `bunpo plan` so a failed run never leaves a stale plan behind.
- Fix singular grammar (`1 of N tests has ... and counts`) and avoid printing `0ms` predictions when `timings.json` has no matching tests.
- Validate the Action's `version` input and `releases/latest` redirect against a release-tag pattern, and retry the `releases/latest` lookup.
- Check the `v0` major tag using GitHub's exact-match ref endpoint in the release workflow.
- Record passing packages and upload `.bunpo/` artifacts in dogfood CI even when a Go test fails.

### Changed

- Vitest guide now passes the test list through `BUNPO_TESTS_FILE=mine.txt` instead of an environment variable containing every path, avoiding Linux's 128 KiB per-variable limit on large suites.
- Renamed the GitHub Action from `Bunpō` to `Bunpo` in `action.yml` for ASCII searchability, and documented passing `with: version` when pinning the Action to a commit SHA.
- Updated project documentation with a verified comparison against `split_tests` and `split-test`, and updated `docs/book.md` to match current behavior.

### Added

- Direct unit tests for `internal/jsonfile`, size and line-limit tests for two-column report reading, and regression tests for nested JSON validation.

## [v0.0.3] - 2026-11-21

First release with cross-compiled binaries, checksums, GitHub Action, runner guides, and benchmarks.

### Added

- Cross-compiled static binaries (`CGO_ENABLED=0`, `-trimpath`) with `SHA256SUMS` for Linux, macOS, and Windows on x86-64 and ARM64 (`scripts/build-release.sh` and `.github/workflows/release.yml`).
- Installing GitHub Action (`action.yml` and `scripts/install.sh`) that resolves exact tags, major tags (`@v0`), or `latest`, verifies `SHA256SUMS`, and puts `bunpo` on `PATH`.
- Complete GitHub Actions guides for pytest, Jest, Vitest, RSpec, and Playwright (`docs/guides/`), verified against real runners with `guidecheck`.
- Terminal label colors (`NO_COLOR`-aware, truecolor and 256-color) and GitHub Actions workflow annotations (`::warning::`, `::error::`, `::notice::`).
- Synthetic pytest benchmark suite (`benchmark/`) and published results (`docs/benchmark.md`), meeting the 1.10 predicted-load target (1.021 on the 40-file suite) alongside tight and indivisible-file cases.
- Dogfood CI (`scripts/dogfood.sh`) splitting Bunpō's own Go test packages across parallel runners and testing `action.yml` across Linux, macOS, and Windows.
- Architectural decision record for releases and the installing Action (`docs/decisions/0002-release-and-action.md`).

### Fixed

- Clear a machine's old `manifest-<index>.json` and `report-<index>.json` at the start of `bunpo split`, and reject empty or malformed test lists.
- Hash the downloaded binary from standard input in `scripts/install.sh` so checksum verification works on Windows paths.
- Test each published release through `action.yml` on Linux, macOS, and Windows before moving the `v0` major tag.

## [v0.0.2] - 2026-11-20

### Added

- Full command-line tool (`cmd/bunpo`): `split`, `plan`, `record`, `merge`, `verify`, and `version` with distinct exit codes (0 success, 1 failed check, 2 bad usage or input).
- Bounded JUnit XML and two-column (`--format lines`) report readers (`internal/junit`) using exact rational sums rounded half up once per file, with golden reports generated from real pytest, Jest, Vitest, RSpec, and Playwright suites plus fuzz testing.
- Versioned manifest, plan, and run report formats and the `manifest.Verify` checker (`internal/manifest`), plus a shared strict JSON helper (`internal/jsonfile`).
- Atomic file writes (temp file, `fsync`, rename) and directory confinement through `os.Root`.
- Multi-process end-to-end tests covering 8 parallel machines, stale timing caches, skipped runners, dominant files, empty shards, and timing carryover.
- Architectural decision record for file paths in test reports (`docs/decisions/0001-file-paths-in-test-reports.md`).

## [v0.0.1] - 2026-11-20

### Added

- Core split engine (`internal/split`): canonical repository-relative identifiers with POSIX/Windows path rules and collision detection, deterministic longest-first integer-only dealing with test-count tie-breaking, and SHA-256 split digests.
- Timing file engine (`internal/timing`): strict versioned JSON (`encoding/json/v2`), integer half-up median over the last 5 samples, order-independent `Merge` that keeps failed files seen without recording their time, and pruning after 30 unseen runs.
- Table-driven tests, 2,000-seed property tests, a brute-force optimal solver oracle verifying the 4/3 makespan bound, fuzzing for timing decoding, and a 50,000-test benchmark.
- Go 1.27 module with pinned `staticcheck` and `govulncheck` tools, GitHub Actions CI, and developer guide (`docs/book.md`).

[v0.3.0]: https://github.com/nuggocto/bunpo/compare/v0.2.2...v0.3.0
[v0.2.2]: https://github.com/nuggocto/bunpo/compare/v0.2.1...v0.2.2
[v0.2.1]: https://github.com/nuggocto/bunpo/compare/v0.2.0...v0.2.1
[v0.2.0]: https://github.com/nuggocto/bunpo/compare/v0.1.4...v0.2.0
[v0.1.4]: https://github.com/nuggocto/bunpo/compare/v0.1.3...v0.1.4
[v0.1.3]: https://github.com/nuggocto/bunpo/compare/v0.1.2...v0.1.3
[v0.1.2]: https://github.com/nuggocto/bunpo/compare/v0.1.1...v0.1.2
[v0.1.1]: https://github.com/nuggocto/bunpo/compare/v0.1.0...v0.1.1
[v0.1.0]: https://github.com/nuggocto/bunpo/compare/v0.0.7...v0.1.0
[v0.0.7]: https://github.com/nuggocto/bunpo/compare/v0.0.6...v0.0.7
[v0.0.6]: https://github.com/nuggocto/bunpo/compare/v0.0.5...v0.0.6
[v0.0.5]: https://github.com/nuggocto/bunpo/compare/v0.0.4...v0.0.5
[v0.0.4]: https://github.com/nuggocto/bunpo/compare/v0.0.3...v0.0.4
[v0.0.3]: https://github.com/nuggocto/bunpo/compare/v0.0.2...v0.0.3
[v0.0.2]: https://github.com/nuggocto/bunpo/compare/v0.0.1...v0.0.2
[v0.0.1]: https://github.com/nuggocto/bunpo/releases/tag/v0.0.1

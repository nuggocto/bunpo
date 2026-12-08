# The Bunpō book

This book describes the code as it is today. [PROJECT.md](../PROJECT.md) holds
the plan and the specification. Update the book whenever a change alters
behavior, architecture, setup or operation.

## Status

Both static mode (`split`, `plan`, `record`, `merge`, `verify`) and the
self-hosted live queue (`--queue`, `--status`, `bunpo-server`, the Cloudflare
Worker in `worker/`, and the shared dashboard) are implemented. A tag builds
release binaries for `bunpo` and `bunpo-server`, `action.yml` installs `bunpo`
in GitHub Actions, [runner guides](guides/) cover fourteen test runners, and
[CI guides](ci/) cover six CI platforms beyond GitHub Actions. Bunpō's own CI splits its tests through all of it, and an external
GitHub Actions trial ran from the Playwright guide alone
([docs/trials/2026-11-22-souhib-github-actions-trial.md](trials/2026-11-22-souhib-github-actions-trial.md)),
and the Xcode iOS build-once workflow was verified on GitHub Actions `macos-latest`
([docs/trials/2026-12-08-ios-xcode-github-actions-trial.md](trials/2026-12-08-ios-xcode-github-actions-trial.md)).
The website is live at [bunpo.org](https://bunpo.org).

## How it fits in CI

```mermaid
flowchart LR
    subgraph machine[each machine]
        split["bunpo split"] --> run[run its tests] --> record["bunpo record"]
    end
    list[test file list] --> split
    cache[(timings.json<br/>in the CI cache)] --> split
    record -- report-N.json --> merge["bunpo merge"]
    split -- manifest-N.json --> verify["bunpo verify"]
    merge -- new timings.json --> cache
```

The [guides](guides/) give a complete GitHub Actions workflow per runner. The
core of one run, on eight machines, looks like this:

```bash
# On machine N, with timings.json restored into .bunpo/
set -euo pipefail
find tests \( -name 'test_*.py' -o -name '*_test.py' \) | bunpo split --index "$N" --total 8 > mine.txt

# One path per array item, so spaces and glob characters stay literal.
mine=()
while IFS= read -r path; do mine+=("$path"); done < mine.txt

# Given no files, most runners run the whole suite, so an empty share must
# skip the test command.
if [ "${#mine[@]}" -gt 0 ]; then
  pytest --rootdir=. -o junit_family=xunit1 --junitxml=junit.xml -- "${mine[@]}"
  bunpo record --index "$N" junit.xml
else
  bunpo record --index "$N"
fi
# Upload .bunpo/ as an artifact.

# In a final job, with every machine's .bunpo/ downloaded into one empty folder
find tests \( -name 'test_*.py' -o -name '*_test.py' \) | bunpo verify
bunpo merge   # on the main branch only; then save .bunpo/timings.json
```

The loop works in the bash 3.2 that macOS ships, which has no `mapfile`.

## Development setup

Install Go 1.21 or later. The `toolchain` line in `go.mod` (currently
`go1.27.4`) makes Go download the exact version on first use. Staticcheck and
`govulncheck` are `tool` directives in `go.mod`, so there is nothing else to
install.

```sh
gofmt -l .                     # must print nothing
go mod tidy -diff              # must print nothing
go vet ./...
go tool staticcheck ./...
go test -race ./...
go tool govulncheck ./...
go build -o bin/bunpo ./cmd/bunpo
go build -o bin/bunpo-server ./cmd/bunpo-server
```

For the Cloudflare Worker (`worker/`), install pinned dev dependencies with
lifecycle scripts disabled and run typecheck, pure core tests, Durable Object
lifecycle/eviction tests, and the local `workerd` black-box suite:

```sh
(cd worker && npm ci --ignore-scripts && npm run typecheck && npm run test:core && npm run test:do)
./worker/scripts/test-blackbox.sh
```

Fuzzing and the benchmark run only when you ask for them:

```sh
go test -run '^$' -fuzz FuzzDecode -fuzztime 30s ./internal/timing
go test -run '^$' -fuzz FuzzRead -fuzztime 30s ./internal/junit
go test -run '^$' -fuzz FuzzEventReplay -fuzztime 30s ./internal/queue
go test -run '^$' -bench BenchmarkSplit ./internal/split
```

The golden JUnit reports in `internal/junit/testdata/` come from the real
runners. To regenerate them after changing a sample suite or a pinned version,
run the script, refresh the expected totals, and review the diff:

```sh
internal/junit/testdata/generate.sh   # needs python3, node and ruby
go test ./internal/junit -update
```

The script runs every suite from `/tmp/bunpo-fixtures`, so absolute paths in
the reports never contain a home directory, and it scrubs host names and
time zones. `.gitattributes` forces LF line endings, because golden files are
compared byte for byte.

Two separate programs check the parts unit tests cannot. Both need the
runners `generate.sh` installs:

```sh
go build -o bin/bunpo ./cmd/bunpo
go run ./benchmark -bunpo bin/bunpo -out docs/benchmark.md
go run ./guidecheck -bunpo bin/bunpo
```

`guidecheck` runs the shell steps of every guide against the real runners,
with `bash -eo pipefail` as a GitHub `shell: bash` step does, in both static
and live-queue modes: two machines, decoy files (a path that contains an
assigned path, and a name with glob characters), a failed discovery command,
empty shards, and — for pytest, RSpec, and Playwright — splitting a dominant
file into mixed `file` and `file::selector` entries. It checks each machine's exit status, that `record` reported exactly
the assigned files (with none missing or added), and that `verify` and `merge`
pass or fail as they should. It
also refuses a guide whose workflow does not set `shell: bash`. Run it after
changing a guide or a runner version.

To regenerate the README terminal recording (`docs/demo.gif`) after CLI output
changes, build `bin/bunpo` and run Charm's [VHS](https://github.com/charmbracelet/vhs):

```sh
go build -o bin/bunpo ./cmd/bunpo
PATH="$PWD/bin:$PATH" vhs docs/demo.tape
```

## Continuous integration

CI (`.github/workflows/ci.yml`) runs on every push to `shrek` and on every
pull request:

```mermaid
flowchart LR
    lint
    test["test<br/>macOS, Windows"]
    worker["worker<br/>core, DO DST, black-box"]
    build["build<br/>12 release binaries"] --> action["action<br/>install & server smoke on 3 OSes"]
    build --> dogfood["dogfood<br/>2 machines"] --> check["dogfood-check<br/>verify, merge"]
```

- **lint** runs `gofmt`, `go mod tidy -diff`, vet, Staticcheck and
  `govulncheck`.
- **test** runs the tests on macOS and Windows. Windows skips the race
  detector because its runner has no cgo.
- **worker** installs `worker/` dev dependencies with `--ignore-scripts` and
  runs TypeScript typecheck, shared vector and dashboard tests (`test:core`),
  500-seed plus hostile Go-to-Worker differential replay, Durable Object
  lifecycle and 200-seed eviction tests (`test:do`), and
  `worker/scripts/test-blackbox.sh` against local `workerd`.
- **build** runs `scripts/build-release.sh`, the same 12-binary build a tag runs.
- **action** installs `bunpo` through `action.yml` on Linux, macOS and
  Windows (checking `bunpo-server` is not installed by the Action) and runs
  `scripts/smoke-server.sh` against `bunpo-server` on all three OSes.
  `BUNPO_RELEASE_DIR` points the installer at the build instead of a release.
- **dogfood** is how Linux tests run: Bunpō splits its own test packages
  across two machines with `scripts/dogfood.sh`. Each Go package with tests
  is one file to Bunpō, named by its directory, and `go test -json` gives
  the times in the two-column format. `-count=1` keeps cached results, which
  report 0 ms, out of the timings. When a test fails, the script keeps the
  exit status, still records passing packages (and writes `-` for failed ones
  so they stay seen), and CI still uploads `.bunpo/`
  so `dogfood-check` can verify the split.
- **dogfood-check** verifies the assignment and merges the timings. Only
  passing pushes to `shrek` save them, so pull requests never change them and
  re-running a failed shard restores the same timings.

`.github/actions/go` sets up Go for the jobs that build: the toolchain from
`go.mod`, and Go build and module caches saved per commit and restored newest
first, so a run only rebuilds what changed. The lint job also caches
Staticcheck's results, which live outside the Go build cache. Actions are
pinned to commit SHAs, with the release named in a comment; bump the SHA and
the comment together.

## Releases

Pushing a tag such as `v0.0.3` runs `.github/workflows/release.yml`:

1. It runs the tests, then `scripts/build-release.sh` with `GOTOOLCHAIN` set to
   the exact toolchain in `go.mod`.
2. The script cross-compiles both `bunpo` and `bunpo-server` for Linux, macOS
   and Windows on x86-64 and ARM64 (12 binaries total) with cgo off and
   `-trimpath`, and writes `SHA256SUMS`. Two builds of one commit give the same
   bytes. Go stamps the version from the tag, and the script fails if any
   binary reports a different one, which catches a dirty or wrong checkout. It
   builds in a temporary directory first, because a new file in the checkout
   would mark every later binary dirty, and it refuses an output directory that
   is not empty rather than delete anything.
3. It publishes the binaries and `SHA256SUMS` as a prerelease first, so `@v0`
   and `releases/latest` never serve an unchecked binary.
4. It installs the published release through `action.yml` on Linux, macOS
   and Windows, checks that `bunpo version` reports the tag and that
   `bunpo-server` is not on `PATH`, then downloads `bunpo-server-<os>-<arch>`,
   verifies it against `SHA256SUMS`, and runs `scripts/smoke-server.sh`.
5. Only then does it promote a stable tag out of prerelease and move the major
   tag, `v0`, to the release, so `uses: nuggocto/bunpo@v0` follows the newest
   `v0.x.y` that installs everywhere. A prerelease such as `v0.0.3-rc.1` stays
   a prerelease and leaves `v0` where it is.

The workflow does not touch the website. After a stable release, update
`src/data/releases.ts` in the `bunpo-site` repository with the new version and
the six `bunpo` hashes from its `SHA256SUMS`, because
`bunpo.org/install.sh` and `bunpo.org/install.ps1` pin them. The site's tests
fail if any of the six is missing.

## The GitHub Action

`action.yml` only installs `bunpo`; workflows then call it in `run` steps,
because `split` and `verify` read the test list from standard input, which a
step input cannot carry. [Decision 2](decisions/0002-release-and-action.md)
explains the choice. `scripts/install.sh`:

- picks `bunpo-<os>-<arch>` for the runner, and fails with an annotation on
  an unsupported one;
- installs the release the action's ref names: `@v0.0.3` or `@v0.0.3-rc.1`
  installs exactly that release, and a major tag such as `@v0` the highest
  stable `v0.x.y` from the releases API (paginating up to 10 pages of 100
  releases and comparing version numbers, not listing order), so a v1 never
  arrives under `@v0` and a later backport never replaces a newer release.
  Any other ref, such as a branch or commit SHA, installs the latest release
  unless the `version` input pins a release tag;
- validates `version` and `releases/latest` redirects against a release-tag
  pattern (`vX.Y.Z`, with optional prerelease suffix) and major-tag API matches
  against a stable `vX.Y.Z` pattern before downloading; forwards `github.token`
  only when `github.server_url` is `https://github.com`;
- checks the binary against `SHA256SUMS` before putting it on `PATH`.

## Architecture

```text
action.yml               the GitHub Action: installs a release
Dockerfile               scratch container image for bunpo-server
benchmark/               the benchmark program behind docs/benchmark.md
guidecheck/              runs every guide's shell steps against the real runners
scripts/                 release build, Action installer, server smoke test, dogfooding
worker/                  Cloudflare Worker + SQLite Durable Objects queue server
cmd/bunpo/               the CLI: flags, files, messages, exit codes, --queue wrapper
cmd/bunpo-server/        standalone live-queue HTTP server (in memory or --data DIR) + dashboard
internal/ci/             pure CI provider and BUNPO_INDEX/BUNPO_TOTAL detection
internal/dashboard/      embedded shared static live-queue dashboard (also served by worker/)
internal/split/          canonical identifiers, dealing, plan, digest
internal/timing/         timing file, median, merging, pruning
internal/junit/          reading JUnit XML and the two-column format
internal/manifest/       manifest, plan and run report files; the verify check
internal/jsonfile/       the strict versioned-JSON reader every file uses
internal/queue/          pure live-queue state machine (Decide/Apply) and shared vectors
internal/queueapi/       HTTP wire types, strict JSON handler, single-shot client, black-box suite
internal/queuerunner/    sans-I/O worker and status machines, thin OS driver, process-group signaling
internal/sim/            deterministic single-goroutine live-queue simulator and independent oracle
```

Only `cmd/bunpo`, `cmd/bunpo-server`, `internal/queueapi` (HTTP), and
`internal/queuerunner`'s thin driver (`driver.go`, `proc_unix.go`) touch I/O or
the operating system. The core packages (`ci`, `split`, `timing`, `junit`,
`manifest`, `jsonfile`, `queue`) and `queuerunner`'s `Machine`/`StatusMachine`
are plain deterministic computations on bytes and values, so every platform gets
the same answer and the simulator drives the real code directly.

Imports flow one way:

```text
cmd/bunpo        ──▶ ci, junit, manifest, queue, queueapi, queuerunner, split, timing
cmd/bunpo-server ──▶ dashboard, queue, queueapi
dashboard        ──▶ queue
queuerunner      ──▶ junit, manifest, queue, queueapi, timing
queueapi         ──▶ queue
manifest         ──▶ split, timing, jsonfile
queue            ──▶ split, timing
junit            ──▶ timing
split            ──▶ timing
timing           ──▶ jsonfile
```

## The commands

Every file lives in one directory, `.bunpo/` unless `--dir` says otherwise.
Commands open it as an `os.Root`, so no name inside it can escape through
`..` or a symlink.

| File | Written by | Read by |
| --- | --- | --- |
| `timings.json` | `merge` | `split`, `plan`, `merge`, `--queue` |
| `manifest-<index>.json` | `split` | `record`, `verify` |
| `report-<index>.json` | `record`, `--queue --status` (`report-0.json`) | `merge` |
| `plan.json` | `plan` | `split --plan` |
| `queue-<runner-id>.txt` | `--queue` | child test command (`BUNPO_TESTS_FILE`) |

Standard output carries only test lists. Messages go to standard error. Exit
status is 0 on success, 1 when a check fails, and 2 for bad usage or input.

Messages go through one `console` (`cmd/bunpo/console.go`):

- **In GitHub Actions** (`GITHUB_ACTIONS=true`), warnings, errors and the
  verify result become `::warning::`, `::error::` and `::notice::` workflow
  commands, so GitHub shows them on the run summary and the pull request.
  Newlines and percent signs are escaped so a multi-line message stays whole.
- **In a terminal**, the `warning:`, `error:` and `assignment verified:`
  labels are bold honey, rose and mint. Only the label is colored, so the
  message keeps the terminal's own text color. Each color has at least 3:1
  contrast on white and 4.5:1 on a dark background. Truecolor is used when
  `COLORTERM` says so, and a 256-color fallback otherwise.
- **Anywhere else** the output is plain: when `NO_COLOR` is set, when
  `TERM=dumb`, when standard error is a file or a pipe, and on the old
  Windows console, which prints escape codes as text.

Every file is written to a temporary name and renamed into place, so a
failed write leaves the previous file intact. Every member of every format,
nested entries included, is required: a missing `index` would otherwise read
as machine 0, and a missing `ms` in a run report would record 0 ms.

- **`split --index N --total M [--speeds S,...]`** reads the test list from standard input,
  one path per line, LF or CRLF. On Windows it reads `\` as a separator. It
  splits with `timings.json` when there is one (scaling target loads by
  `--speeds` or `BUNPO_SPEEDS` when given) and prints machine N's share.
  As soon as it knows N, before checking any other flag, it deletes machine
  N's `manifest-N.json` and `report-N.json` from any earlier attempt, and it
  writes the new manifest only once the whole list is written. A failure
  anywhere therefore leaves no manifest for `verify` to accept. An empty test list is an error: a
  discovery command that found nothing would otherwise pass with no tests
  run. A carriage return counts only as part of CRLF; a lone one stays in the
  identifier, which then fails the identifier rules.
  The summary gives the predicted load range and average (or predicted finish
  range across speeds when `--speeds` is set) plus the longest file, and warns
  about a dominant file and empty shards.
- **`plan --total M [--speeds S,...]`** removes any leftover `plan.json` before checking its
  flags, splits once for every machine (applying `--speeds` or `BUNPO_SPEEDS` when given), and writes the new `plan.json`.
  **`split --index N --plan`** then takes machine N's share from the plan
  instead of standard input (passing `--speeds` explicitly with `--plan` exits 2; an inherited `BUNPO_SPEEDS` from a shared workflow `env:` is ignored). Every manifest carries the plan's digest, so
  `verify` works the same either way.
- **`record --index N REPORT...`** removes any leftover `report-N.json` as
  soon as it knows N, before any other check. It then reads machine N's test
  reports (see below), scales timed files by the machine's `speed` from
  `manifest-N.json` back to speed-1 baseline units (rounding half-up once per
  file), and writes the new `report-N.json`.
  It needs this machine's manifest and validates `--path-prefix` upfront. With
  no reports it writes an empty run report, but only when the share was empty.
- **`merge`** reads every `report-*.json` in a fresh directory holding only the
  current run's reports and folds them into `timings.json`, then deletes those
  reports, so merging again in the same directory cannot count a run twice. A
  missing report fails with status 1 and leaves the timing file as it was,
  because a run with a machine missing has incomplete timings. So does a file
  that appears in two reports.
- **`verify`** reads the full test list from standard input and every
  `manifest-*.json`, and runs the verify check described below. On success it
  prints "assignment verified", and says that this covers what each machine
  was asked to run, not what ran.
- **`--queue URL --build ID [--index N] --total M --report PATH... [flags] < tests.txt -- command args...`**
  runs in live-queue worker mode. It reads `BUNPO_QUEUE_TOKEN` from the
  environment (never flags) and initializes or joins the build. It leases
  batches longest-first via guided self-scheduling and writes each batch to
  `.bunpo/queue-<runner-id>.txt` (exposed in `BUNPO_TESTS_FILE`). Before each batch
  it deletes old `--report` files, then runs the test command in its own Unix
  process group with queue tokens stripped from the environment. While the
  command runs it sends heartbeats at `TTL / 3` and reports outcomes until the
  build finishes. It exits 0 only on `passed`, 1 otherwise, and 2 on bad usage.
  Use `--allow-insecure-http` for plain `http://` on private networks outside
  loopback.
- **`--queue URL --build ID --status [--dir DIR]`** deletes any leftover
  `report-0.json` before checking its flags, then reads
  `BUNPO_QUEUE_READ_TOKEN` (falling back to `BUNPO_QUEUE_TOKEN`). It prints the
  verdict, counts, failed and unresolved tests, and any `init` conflicts. When
  the build finished with zero unresolved tests and zero conflicts, it writes
  `report-0.json` (`machines: 1`) so `bunpo merge` can update `timings.json`.
- **`bunpo-server [--addr 127.0.0.1:8080] [--data DIR]`** runs the standalone
  live-queue HTTP server. It requires distinct `BUNPO_QUEUE_TOKEN` and
  `BUNPO_QUEUE_READ_TOKEN` environment variables (each at least 16 bytes), logs
  structured JSON via `log/slog` without tokens, headers, or bodies, and shuts
  down cleanly on `SIGINT`/`SIGTERM`. Terminate TLS at your reverse proxy.
  Without `--data`, startup logs that builds live in memory only: a restart
  loses running builds, runners get `404` and exit `1`, and nothing passes
  across a restart. With `--data DIR`, `bunpo-server` binds `--addr` first,
  opens `DIR` (`0700`) through `os.Root`, loads existing build logs, and only
  then serves HTTP. Run at most one server per `--data` directory. Each build
  is stored in one `0600` file named by the lowercase hex SHA-256 of its build
  ID (`bunpo-queue-log 1\n`, then one `<crc32c> <json-array>\n` line per
  `Append`, bounded at `8 MiB`). Every `Append` checks the expected file size,
  writes, and `fsync`s before replying (`O_EXCL` plus directory `fsync` on
  create). On load, files with no complete record are removed, and an invalid
  last record at EOF is logged, truncated, and `fsync`ed as a torn write. Any
  read error, bad header, mid-file corruption, build-ID mismatch, or `Apply`
  failure leaves the file untouched and answers `500` for that build without
  affecting others. Accepted files and the directory are `fsync`ed once before
  serving. Restored running builds reset active lease deadlines to
  `now + lease_ttl_ms`, and retention or capacity eviction deletes non-broken
  files before allowing reuse of the build ID.
- **Cloudflare Worker (`worker/`)** serves the same HTTP JSON protocol on
  SQLite-backed Durable Objects (`BuildDO` per build, `BuildIndex` for the
  200-build list). Secrets (`BUNPO_QUEUE_TOKEN`, `BUNPO_QUEUE_READ_TOKEN`) are
  never stored in `worker/wrangler.jsonc` (use `.dev.vars` locally or
  `wrangler secret`). Idle Durable Objects hibernate after ~10 s. To keep dead
  runners from staying alive across repeated wakes, `BuildDO` persists active
  leases' ungraced deadlines into one `meta` row when a heartbeat crosses half
  a TTL and wakes them with `floor(lease_ttl_ms / 2)` grace. While a build is
  running, `BuildDO` also syncs changed `failed` and `unresolved` counts to
  `BuildIndex` at most once every 5 s per build; verdict changes, init
  conflicts, and final terminal states always sync immediately without
  throttling. If a `BuildIndex`
  update fails, `BuildDO` retries by alarm with exponential backoff (60 s up to
  1 h, capped at 8 retries, never past `build_deadline` or the 7-day deletion
  alarm) so idle builds converge without a client request. `MAX_TESTS`
  defaults to 5,000 and goes up to 20,000, which worked on a real Cloudflare
  Free-plan account (replaying existing builds always uses the 20,000 protocol
  limit; see
  [docs/trials/2026-11-25-cloudflare-free-trial.md](trials/2026-11-25-cloudflare-free-trial.md)).
  On 64-machine builds, heartbeats at `lease_ttl_ms / 3` are roughly half of
  all requests; passing a longer `--lease-ttl` reduces them.
- **Live-queue dashboard (`internal/dashboard/static/`)** is a plain HTML, CSS,
  and ES-module UI (no framework, build step, or external requests) served
  identically by `bunpo-server` (`//go:embed`, at `/`, `/index.html`,
  `/builds/<build>`, and `/dashboard/*` with the same headers) and `worker/`
  (Cloudflare
  Workers Static Assets with `run_worker_first: ["/api/*", "/healthz"]` so
  static assets cost 0 Worker requests and 0 DO wakes). It renders recent
  builds, build verdicts and conflicts, a keyboard-accessible per-machine SVG
  lease timeline covering the tests loaded so far (starting with the first 200
  tests, not the whole build), slowest files, and paged (`/tests?limit=200`)
  failed, unresolved, and retried attempts. Refresh reloads the same number of
  loaded pages from cursor 0 along each list's `next_cursor` chain (stopping
  early when `next_cursor` is null), tracks the last status timestamp for which
  both lists succeeded, and keeps retrying with backoff until details catch up
  even if the build already reached a terminal verdict. A first load that
  fails with a network error, `429` or `5xx` retries with the same backoff
  (stopping after 5 failures in a row) instead of waiting for a manual Refresh. It accepts only
  `BUNPO_QUEUE_READ_TOKEN` stored in `sessionStorage` (reporting an error if
  storage is blocked), sets a strict CSP (`default-src 'none'`), and polls a
  running build at most every 10 s while the tab is visible (360 requests/hour
  idle; `360 * (1 + timeline pages + test pages)` requests/hour while state
  changes, or up to 1,080/hour with one page each; 0 once finished and caught
  up, or hidden). See
  [docs/cli.md](cli.md) for every command and flag and
  [docs/self-hosting.md](self-hosting.md) for deployment.
- **`summary`** reads `timings.json` and writes the slowest timed files
  (median, min–max range, sample count) to standard output as aligned plain
  text (`--format text`, default) or Markdown (`--format markdown`), capped by
  `--top` (`1..100`, default `10`).
- **`version`** (or **`-version`**, **`--version`**) prints the module version
  from the build information.

Dynamic batching starts the test runner once per leased batch instead of once
per machine. Use static splitting for identical machines starting together (or
fork pull requests without secrets) and the live queue for unequal, delayed, or
preemptible runners.

### Detecting CI environment variables and run IDs

`internal/ci` reads `BUNPO_INDEX`, `BUNPO_TOTAL`, `BUNPO_RUN_ID`, and CI
provider variables through an injected `getenv` function with no dependency on
`internal/split` or `internal/queue` (callers pass `MaxMachines`). It recognizes
GitLab CI (`GITLAB_CI=true`), Buildkite (`BUILDKITE=true`), and CircleCI
(`CIRCLECI=true`) for shard indexes and totals, plus Forgejo Actions
(`FORGEJO_ACTIONS=true`), Gitea Actions (`GITEA_ACTIONS=true` when
`FORGEJO_ACTIONS != true`), GitHub Actions (`GITHUB_ACTIONS=true` when neither
Forgejo nor Gitea is set), Woodpecker CI (`CI=woodpecker`), and Jenkins
(`JENKINS_URL` non-empty). All eight providers supply a run ID automatically;
Forgejo and Gitea exclude GitHub because their runners export `GITHUB_*`
compatibility variables alongside their own marker, and Forgejo falls back from
`FORGEJO_RUN_ID` to `GITHUB_RUN_ID`.

Each command resolves flags using `flag.FlagSet.Visit` so an explicit flag
(including invalid values such as `--total 0`, `--index -1`, or `--run-id ""`)
never falls back to an environment variable. Precedence per value is explicit
flag > `BUNPO_*` > CI provider. Numeric values are validated as strict plain
decimals; run IDs must be 1 to 256 bytes of valid UTF-8 with no Unicode control
characters and not only whitespace (internal spaces are allowed for Jenkins
`BUILD_TAG`). Empty environment variables count as unset, and when no run ID is
found (typical local use) the run ID stays `""` without deduplication. Any
value from the environment is folded into stderr info lines so stdout stays a
clean file list; long run IDs past 48 runes are middle-elided (`head…tail`) in
info and success lines so trailing build numbers remain visible, while mismatch
errors always print full quoted run IDs (and `(no run ID)` for `""`).

Command-specific tradeoffs keep detection predictable:

- **`plan` ignores CI provider totals, but resolves run IDs.** Upfront
  `bunpo plan` runs once outside the parallel jobs, so any provider total
  describes the wrong job; `plan` takes `--total` or `BUNPO_TOTAL` only. By
  contrast, every provider's run ID is workflow- or pipeline-scoped, so `plan`
  stamps `run_id` into `plan.json` and `split --plan` rejects a stale plan from
  another run with exit 1.
- **GitLab CI without `parallel:` is treated as not detected for shards.**
  GitLab always sets `CI_NODE_TOTAL=1` even on non-parallel jobs and only sets
  `CI_NODE_INDEX` (1-based) when `parallel:` is configured. Requiring
  `CI_NODE_INDEX` avoids turning a forgotten `parallel:` into a silent
  single-machine run and lets Bunpō print a GitLab-specific hint; raw
  `CI_NODE_INDEX` is validated in `1..CI_NODE_TOTAL` before subtracting 1.
- **`--queue` lets an explicit `--total` win over a differing provider total.**
  Mixed fleets (such as separate x64 and ARM64 parallel jobs sharing one build)
  pass a combined `--total` larger than either job's local parallelism. Rather
  than failing like `split` does, worker mode accepts the combined total and
  drops the provider's local machine index (printing one info line on stderr)
  so two sub-fleets do not collide on display indices. `--run-id` is valid only
  with `--status`, which stamps the resolved run ID into `report-0.json` and
  never falls back to `--build` (so re-running a workflow with
  `--build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT"` still deduplicates by
  `GITHUB_RUN_ID`, and local dev loops reusing `--build dev` against an
  in-memory server are not silently skipped).
- **`record` reads `run_id` from the manifest, not the environment.** `record`
  copies `manifest-<index>.json`'s `run_id` straight into `report-<index>.json`
  so an explicit `--run-id` on `split` never has to be repeated. It still
  cross-checks a detected total only when the index itself came from the
  environment.
- **Why provider run IDs exclude attempt numbers.** On GitHub Actions,
  `GITHUB_RUN_ID` stays the same across "Re-run failed jobs" while
  `GITHUB_RUN_ATTEMPT` increments. Excluding the attempt lets re-run shards
  verify and merge alongside passing shards from attempt 1, and lets "Re-run
  all jobs" or a re-run final job deduplicate against the already-merged run.
- **Why `verify` and `merge` do not read CI environment variables.** Both
  commands legitimately run outside the originating workflow—for example in a
  GitHub `workflow_run` job downloading artifacts, a downstream pipeline, or a
  local developer inspecting CI files. Comparing files against each other
  handles those workflows without extra flags, leaving two narrow reused-directory
  windows: a complete stale set from an earlier unmerged run when *every* shard
  failed before `split`, and single-machine runs where `split`/`--status` did
  not run. If a single CI workflow runs two sequential `merge` steps into the
  *same* `timings.json`, pass distinct `--run-id` values (such as
  `"$GITHUB_RUN_ID-e2e"`) so the second merge is not skipped as already merged.
- **Why already-merged runs exit 0 and recover mid-cleanup crashes.** `merge`
  decodes all present `report-*.json` files, checks that they share one run ID,
  and checks `timings.json`'s `merged_runs` *before* checking for missing
  machines. If an earlier merge crashed after atomically writing `timings.json`
  and deleting `report-0.json`, retrying sees the remaining reports all belong
  to the already-merged run, deletes them by their actual file indexes, leaves
  `timings.json` untouched, and exits 0. Re-running a final CI job behaves the
  same way—staying green without double-counting timings.

### Summaries and `$GITHUB_STEP_SUMMARY`

`cmd/bunpo/summary.go` shares one slowest-file builder (`buildTimingSummary`,
sorted by median descending then path ascending) between `bunpo summary`
(`text` and `markdown` formats on stdout) and `bunpo merge`.

- **No extra schema in `timings.json` for flaky tests.** Under Bunpō's
  recommended workflows, static mode saves `timings.json` only when every test
  job passes, so failure outcomes would rarely persist there. Flaky reporting
  therefore comes from the live queue's per-build `AttemptRecord` history
  collected during `StatusMachine` pagination: a test is flaky only if at least
  one `failed` or `error` attempt was followed by a `passed` attempt in the
  same build. An `expired` lease followed by a pass reflects runner loss or a
  timeout, not necessarily a flaky test, so it is excluded.
- **Output sink, not CI input.** `merge` and `--queue --status` append Markdown
  to `GITHUB_STEP_SUMMARY` when it is non-empty, using plain `os.OpenFile` with
  `O_WRONLY|O_APPEND|O_CREATE` (the runner owns that path). Like `NO_COLOR` and
  `GITHUB_ACTIONS`, `GITHUB_STEP_SUMMARY` is strictly an output sink—it never
  changes `timings.json` or command exit codes, and any write failure or
  rendered summary over 64 KiB warns on stderr without failing the command or
  truncating mid-table. Worker mode and `verify` never write a step summary.
- **Compact stderr for non-GitHub CI.** `merge` prints one plain `slowest:`
  line (top 3 files) and `--queue --status` prints one `flaky (passed on
  retry):` line (up to 5 files plus `and N more`) when any exist, keeping raw
  Markdown tables out of terminal logs.
- **Merge lists only files the run saw.** A renamed or deleted file keeps its
  samples in `timings.json` until it goes unseen for 30 merges. The merge
  summaries skip it from the first run that leaves it out, so the slowest
  list describes the suite that just ran. `bunpo summary` still shows the
  whole file.
- **GFM table escaping.** File paths inside Markdown table cells escape `|` as
  `\|` (GFM splits columns before parsing inline code spans) and use a backtick
  fence longer than any contiguous backtick run in the path, with single-space
  padding when the path begins or ends with a backtick.

## Reading test reports

`record` reads JUnit XML (`--format junit`, the default) or the two-column
format (`--format lines`): a path, whitespace, then whole milliseconds, `-`
for a failed file or case, or `skip` for a skipped file or case. The path is
everything before the last run of whitespace, so paths and selectors with
internal spaces work (selectors ending in spaces or tabs cannot round-trip
through `lines`). A `-` line marks the entry seen with a failure and a `skip`
line marks it seen as skipped; both keep earlier timings without recording a
new one, and `--queue` reports `skip` as `skipped`.

Runners keep a test case's file in different places, so `--file-from` says
where to look. Bunpō never guesses a file from a class name on its own.
[Decision 1](decisions/0001-file-paths-in-test-reports.md) explains why.

| Runner | Report setting | Running exactly the assigned files | `record` flags |
| --- | --- | --- | --- |
| pytest | `-o junit_family=xunit1` (xunit2 has no file), `--rootdir=.` (paths from the repository root) | file arguments | none |
| Jest | `jest-junit` with `JEST_JUNIT_ADD_FILE_ATTRIBUTE=true` | each path as an anchored, escaped expression, `^/abs/path$` | none |
| Vitest | inline reporter writing full file cost (environment, imports, setup, and tests) | `include` read from `BUNPO_TESTS_FILE` | `--format lines` |
| RSpec | `rspec_junit_formatter`, which writes the file by default | file arguments | none |
| Playwright | junit reporter; paths relative to `testDir` | each path as a case-sensitive anchored, escaped expression, `/^\/abs\/path$/` | `--file-from classname --path-prefix <testDir>` |
| bun test | `--reporter=junit --reporter-outfile=junit.xml` (writes repo-relative `file`) | `./`-prefixed file arguments (`./path`) | none |
| Minitest | `minitest-reporters` `JUnitReporter.new("junit", true, single_file: true)` (writes repo-relative `file` from `source_location`) | `ruby` `require File.expand_path(f)` for each path | none |
| Cypress | `after:spec` / `after:run` hooks in `cypress.config.js` writing `bunpo-times.txt` | escaped `specPattern` read from `BUNPO_TESTS_FILE` | `--format lines` |
| PHPUnit | `--log-junit junit.xml` with working-directory prefix stripped via temp file | file arguments (PHPUnit 10.4+) | none |
| Java and Kotlin | Surefire `TEST-*.xml` merged into `junit.xml` with `$Nested` folded to the outer class | `-Dsurefire.includesFile` with anchored `%regex[^pkg/Class\.class$]` (Gradle: `--tests`) | `--file-from classname` |
| C# | `JunitXml.TestLogger` (`LogFilePath=.../{assembly}.junit.xml`) merged into `junit.xml` | `--filter "(FullyQualifiedName~Ns.Class.&FullyQualifiedName!~.Ns.Class.)"` joined with `\|` | `--file-from classname` |
| Flutter and Dart | `package:test` JSON reporter (`--file-reporter=json:...` / `flutter test --machine`) converted by `tool/bunpo_times.dart` (excludes passing `loadSuite` times so one-time compiler startup in the first concurrent wave does not skew per-file weights; still fails the file on load error) | file arguments | `--format lines` |
| Go | `go test -count=1 -json` piped to `tool/bunpo_times.go` (package-level `Elapsed`; `-count=1` avoids ~0 ms cached results) | full import paths (`{{.ImportPath}}`) | `--format lines` |
| Swift and iOS | `swift test --parallel --xunit-output xunit.xml` merged with `xunit-swift-testing.xml` (folding nested `Target.Outer.Inner` to `Target.Outer`); Xcode apps extract `.xcresult` via `xcresulttool` | anchored `--filter "^(Target\.Suite\|...)/"` (`xcodebuild -only-testing:Target/Class` for apps) | `--file-from classname` (`--format lines` for Xcode) |

Vitest's guide uses an inline reporter and `--format lines` instead of JUnit
because Vitest's JUnit report counts only test bodies and leaves out
environment startup, module imports, and setup files, which are often most of
the wall time. For Go, by contrast, parallel compilation is shared across the
dependency graph and cached in `GOCACHE`, so package-level `Elapsed` is the
right weight: on Bunpō's 14 test packages, cold `-race` wall time is 27.3 s
versus 12.4 s warm, while `Elapsed` keeps the same 1 s–17 s per-package order.

Jest, Vitest, Playwright, and `bun test` treat bare relative file arguments as
patterns or substring filters, so `tests/a.test.js` also runs
`other/tests/a.test.js`. Prefixing `./` makes `bun test` match the exact file
(even with glob characters like `[ab]`). Jest's `--runTestsByPath`
is no way out: it expands glob characters, so `tests/[ab].test.js` runs
`tests/a.test.js`. Vitest's `include` takes globs too, so the guide escapes each path and reads
the list from `BUNPO_TESTS_FILE` rather than packing every path into one
environment variable (which hits Linux's 128 KiB per-variable limit on large
suites). Each guide uses the approach in the third column, and `guidecheck`,
described under Development setup, proves it against decoy files.

`--file-from file` reads each case's `file` attribute, or the nearest
enclosing suite's. `classname` and `suite` read those instead.
Every path goes through the same canonical rules as the inventory, so
`./spec/a_spec.rb` becomes `spec/a_spec.rb` and an absolute path is rejected.
`--path-prefix` goes in front only after that check (and must not contain
`::`), so `/a` cannot become `tests/a`. When a run splits one or more
dominant files into `file::selector` entries, passing `--case-from name`
(with `--format junit`, on `record` or `--queue`) keys `<testcase>` elements
whose file is split in the manifest/inventory as `file::name` while keeping
unsplit files aggregated by `file`, rejecting empty `<testcase name>`
attributes on split files and `::` inside raw file paths. Runners whose case
selectors include class names or source locations (such as pytest classes,
RSpec `[1:1]` IDs, or Playwright `line:column` locations) use `--format lines`
helpers instead ([Decision 4](decisions/0004-sub-file-splitting.md)). `record` opens each report through an `os.Root` of its directory,
so a symlinked report cannot point the read elsewhere.

A report must be one JUnit document: exactly one root element and no text
outside it. An empty file, plain text, two concatenated reports, or a
`<testcase>` nested inside an open `<testcase>` all fail, so a runner that
crashed before writing cannot pass for an empty suite and an inner case (and
its failure) cannot be dropped silently. Both JUnit XML and two-column `lines`
readers strip one leading UTF-8 BOM (`EF BB BF`) before decoding.

For each file, `record` adds up the case times as exact fractions of a second,
without floats, and rounds the total to milliseconds once. Rounding each case
first would turn a thousand 0.4 ms cases into 0 ms, and rounding through
nanoseconds would turn 0.4999996 ms into 1 ms.

A case with a `<failure>` or `<error>` child marks the file failed, and a
failed file records no time. Skipped cases (direct `<skipped>` children of
`<testcase>`) are counted on `junit.File.Skipped` and do not fail a file. A
file whose every case was skipped records no time either, but stays seen. A
run that skips a whole file, for a missing service or a platform marker, would
otherwise add a sample near 0 ms and pull down its median for the runs where
it does run. The cost is that a file skipped on every run is predicted at
the median of the known times, like a file with no time yet, instead of 0 ms. `--queue --status` already wrote such
files untimed, so both modes now agree.

A time can use an exponent, because JavaScript writes very small numbers as
`1e-7`, and a missing time counts as 0, because Playwright omits it on skipped
cases.

`record` then compares the report with the manifest:

- **A reported file that was not assigned to this machine** fails with status
  1. It probably ran on two machines, for instance because a runner matched
  plain file arguments as patterns. If no reported file matches the manifest
  at all, the cause is more likely a wrong `--index`, `--file-from` or
  `--path-prefix`, and `record` says so with status 2. On a machine assigned
  no tests, any reported file means the test command ran without file
  arguments, which most runners take as "run everything", and `record` says
  that instead.
- **An assigned file missing from the report** is a warning. A file with no
  test cases, or one pytest never reached after a collection error, has no
  time to record.
- **A test case that names no file** fails `record` with status 2 and prints
  the setting that turns file paths on for each runner. Leaving the case out
  would also leave out its failure, and the file would record an incomplete
  time.

`internal/junit` bounds every report: 64 MiB, 32 levels of nesting, 2,000,000
test cases. `record` also stops after 1 GiB across all reports. Go's XML
decoder expands no external entities, so a report cannot reach other files.

## Canonical test lists

`split.NewInventory(raw, style)` turns raw identifiers into an `Inventory`.
`Split` accepts only an `Inventory`, so it never sees unchecked input.

For each raw identifier, in order:

1. Reject it if it is empty, is not valid UTF-8, or contains a NUL, a
   carriage return or a newline.
2. If it contains `::`, split on the first `::` into `<file>` and
   `<selector>`. Reject an empty `<selector>`. Canonicalize `<file>` with
   steps 3–6 below and keep `<selector>` verbatim (so `/`, `\`, spaces, and
   `..` inside parametrized test names survive unchanged on POSIX and
   Windows).
3. With `POSIX`, reject any backslash in `<file>`. A backslash is a legal
   character in a POSIX file name, and reading it as a separator could merge
   two different files. With `Windows`, turn every `\` in `<file>` into `/`.
4. Reject a `<file>` that starts with `/`.
5. Split `<file>` on `/`, drop empty and `.` components, and reject `..`.
6. Reject a first component that is a drive such as `C:`, in both styles, so
   Linux and Windows machines in one fleet agree on every list. This check
   comes after step 5 because `./C:/a.py` only shows its drive once the `.`
   is gone.
7. If an earlier spelling produced the same identifier, fail and name both.
   Skip an exact repeat of the same spelling.
8. Reject mixing a whole file `<file>` and a sub-file case
   `<file>::<selector>` in the same inventory (enforced across `split`,
   `plan`, `manifest`, `merge`, `bunpo-server`, and the Cloudflare Worker so
   the same file can never run twice). `timings.json` still allows historical
   `<file>` and new `<file>::<selector>` entries to coexist so repositories
   can switch a dominant file to sub-file splitting without dropping cached
   timings.

`NewInventory` then sorts the identifiers by bytes, which gives the same order
on every platform and in every locale. More than 200,000 distinct identifiers
(`MaxTests`) is an error.

It does not fold case or normalize Unicode, so `Tests/a.py` and `tests/a.py`
stay two identifiers.

## The split

`split.Split(inv, durations, machines)` calls `split.SplitWeighted(inv, durations, machines, nil)` and returns a `Plan`:

```text
split(inventory, durations, machines, speeds)
  canonicalize each speed as an exact positive decimal (default: "1")
  derive GCD-reduced integer weights for exact ratio comparisons
  for each test
    effective = its recorded duration, zero included
                or FillMS when it has none
  sort tests by effective duration, longest first
    equal durations keep byte order of path
  for each test in that order
    target = the machine minimizing (load + effective) / speed
             on a tie, smallest (count + 1) / speed
             on a tie, fewest tests, then lower index
    give the test to target
  list each machine's tests in byte order
  digest = SHA-256 of the version, the machine count,
           optional canonical speeds when any speed differs from 1,
           and every path with its effective duration
```

Speed factors (`--speeds` or `BUNPO_SPEEDS`, parsed by `split.ParseSpeeds`) are
comma-separated positive decimals relative to a speed-1 reference machine (up
to 6 decimal places, `<= 1,000,000`, optional spaces around commas). All ratio
comparisons use exact 128-bit unsigned multiplication (`math/bits.Mul64`) in a
single unified loop, so no floating-point arithmetic takes part in the split
and uniform speed-1 splits reduce algebraically to least load, then fewest
tests, then lower index. Because `record` multiplies observed durations by each
machine's speed from `manifest-<index>.json` back to speed-1 baseline units,
timings recorded on a faster machine are never divided by speed twice on
subsequent runs.

`FillMS` is the median of the known durations of tests in the inventory.
`Split` ignores durations for tests outside it. With no known durations at
all, `FillMS` is 0, and the fewer-tests rule deals the tests out evenly.

The test count also protects suites with very fast files. Without it, every
file recorded at 0 ms would land on machine 0, because that machine's load
never rises above the others.

PROJECT.md's worked example has files of 9, 7, 6, 5, 4 and 3 minutes on two
machines. The split gives 9 + 5 + 3 to one and 7 + 6 + 4 to the other, 17
minutes each.

Schedulers call this method longest processing time first. On identical
machines its largest load is at most four thirds of the best possible split of
the same durations; on machines with different speeds its weighted makespan is
at most five thirds of the optimum (Friesen 1987; Kovács 2010 tightened the
bound to about 1.58).

| Field or method | Meaning |
| --- | --- |
| `Tests`, `Durations` | The canonical list and each test's effective duration, by index |
| `Shards`, `Loads`, `Speeds` | Each machine's tests, baseline duration total, and canonical speed factor |
| `Unknown`, `FillMS` | How many tests had no recorded duration, and the value they got |
| `Digest` | See below |
| `TotalMS()`, `LargestMS()` | Sum of all loads; the longest single test |
| `DefaultSpeeds()` | Whether every machine has the default speed factor of `1` |
| `Dominant()` | One test exceeds the fastest machine's proportional share (`largest / max(speeds) > total / sum(speeds)`) |
| `EmptyShards()` | Machines with no tests |

### The digest

The digest is SHA-256 over these bytes:

```text
bunpo split <AlgorithmVersion>\n
machines <machine count>\n
speeds <s0>,<s1>,...\n          only when any speed differs from 1
<path>\x00<effective ms>\n        one line per test, in byte order
```

Because every test line contains a NUL byte and the `speeds` line does not, the
encoding stays unambiguous while keeping default speed-1 splits byte-for-byte
identical to unweighted digests. Including the canonical decimal speeds (for
example `1.6,1`) ensures machines agree on both the split and the speed-1
recording baseline. Equal digests mean equal splits. Two timing files that differ but give the
same effective durations produce the same digest, and that is right, because
the split is the same. `AlgorithmVersion` is 1. Raise it with any change that
could alter a split, so machines on different versions disagree loudly
instead of silently.

## The timing file

`timing.Encode` writes version 2 JSON and `timing.Decode` reads version 1 or
version 2:

```json
{"version":2,"run":2,"merged_runs":["101","102"],"tests":{"a.py":{"samples":[5,7],"last_seen":2},"b.py":{"samples":[],"last_seen":1}}}
```

- `run` counts merges.
- `merged_runs` holds up to 30 recent non-empty run IDs, oldest first, written
  in the same atomic rename as the timings so an interrupted merge is safe to
  retry. Version 1 caches (which forbid `merged_runs`) decode cleanly as having
  no merged runs and upgrade to version 2 on the next `merge`. Because `v0.1.x`
  binaries read only version 1, any branch still pinned to `v0.1.x` that
  restores a cache written by `v0.2.0` fails with `timing file version 2`;
  upgrade every branch sharing the cache or bump the cache key prefix.
- `samples` holds up to five recent durations in milliseconds, oldest first.
  It stays empty for a test that has been seen but has never fully passed.
- `last_seen` is the `run` of the last merge that saw the test.

`Encode` writes map keys in sorted order, so one file always gives the same
bytes. `Decode` parses valid files in one pass and checks the version first on
error, so a file from a newer release fails with its version number
(`this build reads version 1 or 2`). It then rejects:

- unknown members, missing members (`merged_runs` is forbidden in v1 and
  required in v2), null values (including `null` entries in `samples` or
  `merged_runs`), duplicate keys and invalid UTF-8
- invalid, duplicate, or more than 30 `merged_runs` entries, or more
  `merged_runs` than `run`
- non-canonical test identifiers
- more than five samples, or a sample outside 0 to 30 days
- a negative `run`, or a `last_seen` outside 0 to `run`
- input over 64 MiB

`Encode` runs the same checks before writing.

`File.Durations()` returns each test's median. It leaves out tests without
samples, so the split treats them as unknown.

### The median

`timing.Median` returns the middle value. For an even count it averages the
two middle values and rounds half up, with integers only: `[10, 21]` gives 16.
That is the median a spreadsheet gives, so a user can check a prediction by
hand.

### Merging

`timing.Merge(base, runID, reports)` folds one CI run into the timing file.
Each `Report` holds one machine's observations, keyed by identifier. An
`Observation` says whether every case in the file passed (`Timed`) and how
long it took (`MS`).

A test moves through these states:

```mermaid
stateDiagram-v2
    direction LR
    state "seen, no samples" as NoSamples
    state "has samples" as HasSamples
    [*] --> NoSamples: first report has a failure
    [*] --> HasSamples: first report passes
    NoSamples --> HasSamples: a later run passes
    HasSamples --> HasSamples: a pass adds a sample, a failure keeps them
    NoSamples --> [*]: unseen for more than 30 merges
    HasSamples --> [*]: unseen for more than 30 merges
```

The `merge` command adds one more check before calling `Merge`: every machine
from 0 to the machine count must have a run report.

`Merge` refuses to run when:

- the base file is invalid
- `runID` is non-empty and invalid (`ErrInvalidReport`) or already present in
  `base.MergedRuns` (`ErrAlreadyMerged`, which the `merge` command turns into
  an idempotent exit-0 skip after removing the remaining reports)
- there are no reports, because merging nothing would age every test without
  seeing any
- a test identifier is not canonical
- a test appears in two reports. It ran on two machines, so the split
  overlapped, and keeping either time would make the result depend on report
  order.
- a timed duration falls outside 0 to 30 days

Otherwise it adds one to `run`, appends a non-empty `runID` to `merged_runs`
(dropping the oldest entry past 30), marks every reported test as seen, appends
the timed samples and drops tests left behind. It never modifies `base`, and
the order of the reports does not change the result.

## Verifying assignments

`manifest.Verify` takes every manifest and the canonical input list and
returns every problem it finds, in a fixed order:

1. Run IDs differ across machines (grouped by full quoted run ID, naming the
   machines outside the majority group when one exists, and `(no run ID)` for
   `""`).
2. A machine index is out of range.
3. Machines disagree on the machine count.
4. A machine has no manifest or more than one.
5. Digests differ. When one digest is shared by more machines than any other,
   the message names the machines outside that group: "machine 5 split a
   different input or used different timings than the other machines". That
   is the stale-cache case.
6. A test is assigned to more than one machine.
7. A test in the input is assigned to no machine.
8. A test is assigned but not in the input.

Each list names at most ten tests and counts the rest. No problems means the
assignment is verified.

## The live queue

Static splitting deals all files before tests start. The live queue
(`internal/queue`, `internal/queueapi`, `internal/queuerunner`,
`cmd/bunpo-server`, and `worker/`) deals files on demand through an HTTP JSON
protocol ([docs/queue-protocol.md](queue-protocol.md)) so uneven speeds, late
starts, and killed runners stay balanced automatically.

```mermaid
flowchart LR
    runner["bunpo --queue<br/>(each machine)"] -- init / lease / heartbeat / report --> server["bunpo-server or<br/>Cloudflare Worker"]
    server -- queue-<runner-id>.txt --> runner
    runner -- runs batch --> tests[test runner]
    status["bunpo --queue --status"] -- GET build & tests --> server
    status -- report-0.json --> merge["bunpo merge"]
    browser[dashboard] -- read token --> server
```

### Event-sourced state machine

`internal/queue` (and its TypeScript counterpart in `worker/src/core/`) splits
deciding from applying:

- `Decide(state, nowMS, command) -> (events, response)` is pure and never
  mutates state. It clamps `now = max(nowMS, state.last_seen_ms)` and runs lazy
  expiry over active leases before deciding.
- `Apply(state, event)` is pure and never reads a clock, so replaying persisted
  events after a restart or Durable Object wake produces the exact same state.
- Six event types cover every transition: `initialized`, `conflicted`,
  `leased`, `reported`, `expired`, and `finalized`. Heartbeats are not stored
  as events.
- Every server runs the same strict order under the build lock: `Decide`,
  persist events (`fsync` in `bunpo-server --data` or `transactionSync` in
  `BuildDO`), `Apply`, reply. A clean persistence failure returns
  `503 storage_error` without mutating memory (`BuildDO` calls `ctx.abort()` so
  isolate memory cannot diverge from SQLite). On `bunpo-server --data`, an
  append that fails with uncertain write state (or an `Apply` failure after
  append) marks the build broken and returns `500 internal_error` for that and
  every later request on the build.

### Init digest, batching, and retries

- **Init digest:** SHA-256 over protocol version, config (`machines`,
  `lease_ttl_ms`, `build_timeout_ms`, `max_attempts`, `max_batch`), and sorted
  canonical test paths. `predictions_ms` is excluded so runners with different
  caches agree. A differing `init` returns `409 init_conflict` and records a
  `conflicted` event even after the build passed (flipping `passed` to
  `unresolved`).
- **Deal order and batching:** First attempts (`generation == 0`) come before
  retries (`generation > 0`), longest predicted duration first, then byte
  order. Each first-attempt lease packs tests until reaching
  `ceil(remaining_ms / (2 * machines))` (or `ceil(remaining_pending / (2 * machines))`
  when predictions are 0), clamped to `[1, max_batch]`. Retried tests
  (`generation > 0`) are always leased alone so a test that kills its runner
  cannot take healthy siblings down with it.
- **Wait backoff:** When no tests are pending while leases remain active,
  `lease` returns `status: "wait"` with `retry_after_ms` aiming for the active
  leases' predicted completion, backing off as `(now - latest) / 4` up to 15 s
  once overdue, and always capped by the earliest lease deadline.
- **Verdict precedence:** `running` while any test is pending or leased; else
  `failed` if any test failed; else `unresolved` if any test is unresolved or
  any `init` conflict was recorded; else `passed`.

### Client outcomes, process control, and `--status`

`internal/queuerunner` isolates pure sans-I/O state machines (`Machine` and
`StatusMachine`) from a thin OS driver (`driver.go`, `proc_unix.go`):

- Each process generates a random 32-hex `runner_id` and writes its batch list
  to `.bunpo/queue-<runner-id>.txt` (`BUNPO_TESTS_FILE`), so two runners
  sharing `--index` and `--dir` never overwrite each other. The file is
  removed when the runner exits.
- Queue tokens (`BUNPO_QUEUE_TOKEN`, `BUNPO_QUEUE_READ_TOKEN`) are stripped
  from the child environment. Old `--report` files are deleted before each
  batch.
- Heartbeats fire every `lease_ttl / 3`, and each heartbeat request has a
  per-request context timeout of one heartbeat interval so a stalled connection
  is abandoned and retried rather than waiting out the 30 s HTTP client timeout
  (which other requests keep). On `SIGINT`/`SIGTERM` or a lost lease
  (`held: false`), Unix runners signal the child process group (`SIGTERM`, then
  `SIGKILL` after 5 s). The same 2-minute transient retry budget used for
  foreground requests covers heartbeats while a batch runs: if heartbeats keep
  failing transiently past the budget, the runner stops the child the same way,
  sends no report for that batch, and exits 1 once the child exits. Each
  granted lease is checked against the runner's own test list before running
  the command, and `wait` `retry_after_ms` values are capped at 60 s before
  adding jitter.
- On exit 0, files with passing cases report `passed` (timed), all-skipped
  files report `skipped`, and missing files report `error`. On a normal
  non-zero exit with a JUnit report that includes a failed sibling in the same
  lease, clean files with zero skipped cases report `passed` (untimed) while
  everything else reports `error`. Exit statuses above 128 count as signaled
  on every platform: a shell reports a child killed by signal `n` as
  `128 + n`, a Windows crash or Ctrl-C exits with a large NTSTATUS code, and
  retrying sibling files is the safe direction. Any unassigned file in the
  report marks the whole batch `error` and exits 1.
- `--status` prints the verdict, counts, problem tests, and conflicts. When the
  build finished with zero unresolved tests and zero conflicts, it paginates
  `/tests`, re-checks `/status` once after the last page to confirm the verdict,
  counts, and zero-conflict state still hold, and only then writes
  `report-0.json` (`machines: 1`) so `bunpo merge` can update `timings.json`.

## Limits

| Constant | Value | Applies to |
| --- | --- | --- |
| `split.MaxTests` | 200,000 distinct tests | the inventory |
| `split.MaxMachines` | 256 | the split |
| `timing.MaxDurationMS` | 30 days | split durations, samples, reports |
| `timing.MaxSamples` | 5 per test | the timing file |
| `timing.PruneAfterRuns` | 30 merges | merging |
| `timing.MaxFileBytes` | 64 MiB | the timing file |
| `manifest.MaxFileBytes` | 64 MiB | each manifest, plan and run report |
| `junit.MaxReportBytes` | 64 MiB | one test report |
| `junit.MaxDepth` | 32 levels | one test report |
| `junit.MaxCases` | 2,000,000 | test cases in one report |
| all reports | 1 GiB | one `record` call |
| test list | 64 MiB | standard input of `split`, `plan`, `verify` |
| `queue.MaxTests` | 20,000 distinct tests (Worker `MAX_TESTS` default: 5,000) | one live-queue build |
| `queue.MaxTestIDBytes` | 4,096 bytes | one canonical test ID in the live queue |
| `queue.MaxMachines` | 256 | live-queue `--total` |
| `queue.MaxRunners` | 1,024 distinct runners | one live-queue build |
| `queue.MinLeaseTTLMS`..`MaxLeaseTTLMS` | 10 s to 10 min (default 60 s) | live-queue lease TTL |
| `queue.MaxBuildTimeoutMS` | 24 h (default 6 h) | live-queue build deadline |
| `queue.MaxAttemptsLimit` | 10 (default 3) | live-queue attempts per test |
| `queue.MaxBatchLimit` | 200 (default 200) | live-queue tests per lease |
| `queue.MaxInitConflicts` / `MaxTestHistory` | 8 each (with `truncated` flag) | bounded live-queue conflict/stale logs |
| `queueapi.MaxLogRecordBytes` | 8 MiB | one CRC-32C-framed record in `bunpo-server --data` |

200,000 durations at the 30-day cap still sum to less than the `int64` limit,
so load totals cannot overflow.

## Tests

Table tests cover the inventory rules, the split cases (the worked example,
ties, an empty list, one test, more machines than tests, missing timings,
zero durations), the median, strict JSON decoding (`internal/jsonfile`,
timing files, manifests, plans and run reports), merging, report bounds (for
both XML and two-column files) and the digest.

A property test generates 2,000 random suites with repeats, ties, zeros and
missing timings. It checks that every input test lands on exactly one machine,
that recorded durations reach the plan unchanged, that loads add up, and that
shuffling the input changes nothing.

An exhaustive search finds the best split for 500 small random cases on
identical machines (asserting `3 * LPT <= 4 * optimum`) and another 500 small
random cases with heterogeneous speeds (asserting `3 * LPT <= 5 * optimum`). A
closed-loop CLI test runs eight consecutive `plan`, `split --plan`, simulated
mixed-speed execution, `record`, `verify`, and `merge` rounds on a `2,1` fleet
to verify that record-time speed scaling prevents drift.

Two tests pin exact bytes: the timing file's JSON and the digest input. If
either fails, the format changed, and the change needs a new version number.

`FuzzDecode` feeds `timing.Decode` random input, `FuzzRead` does the same for
the JUnit reader, and `FuzzEventReplay` fuzzes the live-queue event applier.
`BenchmarkSplit` benchmarks the in-memory split of 50,000 tests across 256
machines well under the one-second budget (~31–80 ms depending on CPU, 403
allocations); full CLI wall time for 50,000 tests is 0.16 to 0.26 s on `v0.1.0`
(see [docs/benchmark.md](benchmark.md)).

`worker/test/` verifies the Cloudflare Worker and dashboard in TypeScript:
dashboard pure logic (`dashboard-core.test.ts`), the 19 shared JSON vectors
(`vectors.test.ts`), Go-to-Worker differential traces (`differential.test.ts`),
`LeaseDeadlineTracker` wake-grace properties (`deadlines.test.ts`), Durable
Object auth, bounds, alarm backoff retry, and eviction lifecycle
(`worker.test.ts`), and 200-seed eviction DST (`do-dst.test.ts`).
`worker/scripts/test-blackbox.sh` runs the Go black-box protocol suite and
`bunpo --queue` E2E tests against local `workerd` with real 10 s hibernation.

`internal/queue` has table tests for every limit, boundary, and error path,
plus shared JSON scenario vectors in `internal/queue/testdata/vectors/` run by
both Go and the TypeScript Worker core. `internal/queueapi` includes a
black-box HTTP protocol test suite (runnable against any server via
`BUNPO_TEST_SERVER_URL`), lock and concurrency checks, pure eviction boundary
tables, disk-log damage and every-byte-cut tests, and client hardening tests.
`internal/queuerunner` tests every row of the outcome table, token stripping,
Unix process-group cleanup, and goroutine leaks on cancellation. `cmd/bunpo`
runs real-process end-to-end tests covering `SIGKILL` before and after test
execution. It also kills a real `bunpo-server --data` process mid-build,
restarts it on the same directory, verifies the build passes with every file
accepted once, and checks clean `SIGTERM` exit 0.

`internal/sim` runs deterministic simulation tests in a single goroutine on a
virtual clock with seeded randomness. It drives the real `queueapi.Handler`,
`queueapi.DiskLog`, wire encoders and parsers, `queuerunner.Machine`, and
`queuerunner.StatusMachine` through a faulted network and simulated filesystem.
The simulated filesystem separates page cache from durable disk, injecting
process kills, power-loss crashes mid-syscall and mid-`Load`, torn tails, read
`EIO`, `ENOSPC`, and uncertain `fsync` errors. Named scenarios run as `t.Run`
subtests (replayed with `go test -v -run '^TestSim/<name>$' ./internal/sim`).
Random seeds combine swarm fault profiles and heal faults to verify liveness.
An independent oracle checks every response and command outcome against ground
truth. It verifies that every `200` answer survives crashes without
double-acceptance, replays stored events incrementally and from disk on restart
and completion, and fails if any required fault counter stays zero. Any
random-seed failure prints the exact replay command:

```sh
BUNPO_SIM_SEED=42 go test -v -run '^TestSim$' ./internal/sim
```

Run larger sweeps with `BUNPO_SIM_COUNT=5000 go test -count=1 -run '^TestSim$' ./internal/sim`.
[Decision 3](decisions/0003-live-queue.md) and
[docs/queue-protocol.md](queue-protocol.md) specify the design and wire
protocol.

Golden tests read the real pytest, Jest, Vitest, Playwright, RSpec, `bun test`, Minitest, Cypress, PHPUnit, Java/Maven, C#/xUnit, Dart, Go, and Swift reports (JUnit XML via `TestGolden`, two-column `bunpo-times.txt` via `TestGoldenLines`).
They check the reviewed totals exactly, and also facts that survive
regeneration: four files, the failing one marked failed, the slow one at
least 150 ms. The command tests run `record` on the same reports and check
the canonical paths.

The end-to-end tests build the binary and run it as separate processes:

- Eight machines split at the same time, then `verify` passes. With a stale
  timing file on machine 5 it fails and names machine 5.
- Every machine splits, one runner skips its tests and uploads no report.
  `verify` passes and `merge` fails on the missing report. The suite has a
  dominant file and empty shards, and the test checks the warnings, not the
  balance.
- A run without history records and merges timings, and the next split uses
  them.

Command tests also cover the failure paths, each with the case that once
slipped through: a test list that cannot be written, a reused directory where
an old report could count twice, a destination that cannot be replaced, empty
or malformed reports, a failing case that names no file, a symlinked report,
and files with a member missing.

[docs/benchmark.md](benchmark.md) holds the latest benchmark: predicted and
measured loads over three runs for a suite of many files, a tight suite that
shows where longest-first dealing falls short, and an indivisible file.

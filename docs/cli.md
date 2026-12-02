# Bunpō CLI reference

Reference for `bunpo` and `bunpo-server`. `bunpo split` writes test file paths to standard output; every command writes status and error messages to standard error. For the live-queue HTTP contract, see [docs/queue-protocol.md](queue-protocol.md). For deploying `bunpo-server` or the Cloudflare Worker, see [docs/self-hosting.md](self-hosting.md).

## Exit codes

| Binary | `0` | `1` | `2` |
| --- | --- | --- | --- |
| `bunpo` | Success, `version`, or `-h` | Check or build failed (`verify`, `merge`, partial `record` overlap or tests run on an empty shard, `--queue` non-`passed` verdict or runtime error) | Bad usage, invalid flags, missing env vars, invalid input, or `record` report matching none of the manifest |
| `bunpo-server` | Clean shutdown (`SIGINT`/`SIGTERM`) or `-h` | Listen failure, `--data` load/runtime error, or shutdown error | Bad flags, unexpected arguments, or invalid/missing tokens |

## Commands

### `bunpo split`

Reads test file paths from standard input (cleaned to canonical POSIX form, so `./a.py` is accepted as `a.py`) or `plan.json` with `--plan`, prints this machine's share to standard output, and writes `manifest-<index>.json` into `--dir`.

```sh
find tests -name 'test_*.py' | bunpo split --index 0 --total 4
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory for Bunpō's files |
| `--index` | `BUNPO_INDEX` or CI env | This machine's 0-based index (`0` to `total-1`) |
| `--total` | `BUNPO_TOTAL` or CI env | Number of parallel machines (`1` to `256`; optional with `--plan`, still cross-checked if set) |
| `--plan` | `false` | Take this machine's share from `plan.json` instead of stdin |

### `bunpo plan`

Reads the full test list from standard input, splits once for all machines, and writes `plan.json` into `--dir` so every machine running `bunpo split --plan` uses the exact same split.

```sh
find tests -name 'test_*.py' | bunpo plan --total 4
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory for Bunpō's files |
| `--total` | `BUNPO_TOTAL` | Number of parallel machines (`1` to `256`; ignores CI provider totals) |

### `bunpo record`

Reads one or more JUnit XML or two-column timing reports, checks reported files against `manifest-<index>.json`, and writes `report-<index>.json` into `--dir`. Fails with exit `1` if some reported files were not assigned to this machine (or if the machine was assigned no tests but reports name files), and with exit `2` if none of the reported files match the manifest (likely wrong `--index`, `--file-from`, or `--path-prefix`).

```sh
bunpo record --index 0 junit.xml
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory for Bunpō's files |
| `--index` | `BUNPO_INDEX` or CI env | This machine's 0-based index, matching `split` |
| `--format` | `junit` | Report format: `junit` (JUnit XML) or `lines` (`path<ws>ms` or `path<ws>-`) |
| `--file-from` | `file` | Where JUnit XML keeps each test's file path: `file`, `classname`, or `suite` |
| `--path-prefix` | `""` | Relative directory prepended to every path in the reports |

### `bunpo merge`

Folds every machine's `report-<index>.json` in `--dir` into `timings.json` (keeping up to 5 timed samples per file and pruning files unseen for 30 merges), then removes the consumed report files. Fails with exit `1` if any machine's report is missing or if two reports overlap.

```sh
bunpo merge --dir .bunpo
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory holding `timings.json` and every machine's `report-<index>.json` |

### `bunpo verify`

Reads the full test list from standard input and verifies every `manifest-<index>.json` in `--dir`: matching machine counts, matching input/timings digests, no duplicates, no missing files, and no extra files.

```sh
find tests -name 'test_*.py' | bunpo verify --dir .bunpo
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory holding every machine's `manifest-<index>.json` |

### `bunpo --queue`

Runs in live-queue worker mode (pulling dynamically sized test batches from a queue server until the build finishes) or queries a build's status with `--status`. Plain `http://` is refused outside loopback unless `--allow-insecure-http` is set.

```sh
# Worker mode (each machine)
find tests -name 'test_*.py' | \
  bunpo --queue "$BUNPO_QUEUE_URL" --build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
    --index 0 --total 4 --report junit.xml -- bash run-batch.sh

# Final status job (writes report-0.json when resolved so bunpo merge can run)
bunpo --queue "$BUNPO_QUEUE_URL" --build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" --status
```

| Flag | Default | Description |
| --- | --- | --- |
| `--allow-insecure-http` | `false` | Allow plain `http://` outside loopback (for private networks) |
| `--build` | *(required)* | Build identifier (`[A-Za-z0-9][A-Za-z0-9._-]{0,127}`, no `..`) |
| `--build-timeout` | `6h0m0s` | Build deadline (`lease-ttl` to `24h`) |
| `--dir` | `.bunpo` | Directory for `timings.json`, batch files, and `report-0.json` |
| `--file-from` | `file` | Where JUnit XML keeps each test's file path: `file`, `classname`, or `suite` |
| `--format` | `junit` | Report format: `junit` or `lines` |
| `--index` | `BUNPO_INDEX` or CI env (optional) | Optional machine index metadata (`0` to `255`) |
| `--lease-ttl` | `1m0s` | Lease TTL duration (`10s` to `10m`, enforced by server) |
| `--max-attempts` | `3` | Maximum attempts per test file (`1` to `10`) |
| `--max-batch` | `200` | Maximum test files per lease (`1` to `200`) |
| `--path-prefix` | `""` | Relative directory prepended to every path in the reports |
| `--report` | *(required in worker mode)* | Report file path written by the command (repeatable) |
| `--status` | `false` | Print verdict and write `report-0.json` when build finished with no unresolved tests or conflicts |
| `--total` | `BUNPO_TOTAL` or CI env | Number of parallel machines in worker mode (`1` to `256`) |

### `bunpo version` and `bunpo help`

- `bunpo version` (aliases: `-version`, `--version`): prints `bunpo <version>` and exits `0`.
- `bunpo help` (aliases: `-h`, `-help`, `--help`): prints usage summary and exits `0`.
- `bunpo <command> -h` or `bunpo --queue -h`: prints command flags and exits `0`.

### `bunpo-server`

Standalone HTTP server for the live queue and embedded web dashboard. Terminate TLS at a reverse proxy. Tokens are read only from environment variables, never flags. Run at most one process per `--data` directory.

```sh
bunpo-server --addr 127.0.0.1:8080 --data /var/lib/bunpo
```

| Flag | Default | Description |
| --- | --- | --- |
| `--addr` | `127.0.0.1:8080` | TCP address to listen on |
| `--data` | `""` | Directory for persistent CRC-32C build logs (omit for in-memory only) |

## Environment variables

| Variable | Used by | Purpose |
| --- | --- | --- |
| `BUNPO_INDEX` | `split`, `record`, `--queue` | Portable 0-based machine index (`0` to `255`). Overrides CI provider variables; overridden by `--index`. |
| `BUNPO_TOTAL` | `split`, `plan`, `record` (cross-check), `--queue` | Portable machine count (`1` to `256`). Overrides CI provider variables; overridden by `--total`. |
| `BUNPO_QUEUE_TOKEN` | `bunpo --queue`, `bunpo-server` | Write bearer token (`>= 16` bytes, distinct from read token). Fallback for `--status`. Stripped from child test command environments. |
| `BUNPO_QUEUE_READ_TOKEN` | `bunpo --queue --status`, `bunpo-server` | Read-only bearer token (`>= 16` bytes, distinct from write token). Preferred by `--status` and used in the browser dashboard. Stripped from child test command environments. |
| `BUNPO_TESTS_FILE` | Child command of `bunpo --queue` | Absolute path to the newline-delimited list of test files in the current lease (e.g. `.bunpo/queue-<runner-id>.txt`). |
| `GITHUB_ACTIONS` | `bunpo` | When `true`, formats warnings, errors, and notices as GitHub Actions workflow commands (`::warning::`, `::error::`, `::notice::`) and tailors missing-flag hints. |
| `NO_COLOR`, `COLORTERM`, `TERM`, `WT_SESSION` | `bunpo` | Control ANSI label colors on terminal stderr (`NO_COLOR` non-empty or `TERM=dumb` disables color; `COLORTERM=truecolor` or `24bit` enables truecolor). |

### Machine index and total detection

For each value, precedence is: **explicit flag > `BUNPO_INDEX` / `BUNPO_TOTAL` > CI provider**. An empty string is treated as unset. Every environment value must be a plain decimal integer with no sign, leading zero, or whitespace; invalid values, half-set provider pairs, or two conflicting providers with no override exit `2` naming the variables involved. Whenever a value comes from the environment, Bunpō prints the source on standard error (never standard output).

| CI provider | Marker | Index variable | Total variable | Notes |
| --- | --- | --- | --- | --- |
| GitLab CI | `GITLAB_CI=true` | `CI_NODE_INDEX` | `CI_NODE_TOTAL` | `CI_NODE_INDEX` is 1-based (`1..CI_NODE_TOTAL`) and converted to 0-based. Ignored when `CI_NODE_INDEX` is unset (non-parallel jobs always set `CI_NODE_TOTAL=1`). |
| Buildkite | `BUILDKITE=true` | `BUILDKITE_PARALLEL_JOB` | `BUILDKITE_PARALLEL_JOB_COUNT` | 0-based; both must be set on parallel steps. |
| CircleCI | `CIRCLECI=true` | `CIRCLE_NODE_INDEX` | `CIRCLE_NODE_TOTAL` | 0-based; both must be set. |

Command rules:

- `bunpo split`: resolves index and total from flags, `BUNPO_*`, or CI provider. Fails with exit `2` if index came from a CI provider whose total differs from an explicit `--total` or `BUNPO_TOTAL`. With `--plan`, total still resolves from env and is checked against `plan.json`.
- `bunpo plan`: reads `--total` or `BUNPO_TOTAL` only and ignores CI provider totals (upfront plan jobs are not parallel).
- `bunpo record`: resolves index only. Cross-checks the manifest's machine count against a detected total only when the index itself came from the environment.
- `bunpo --queue`: in worker mode, an explicit `--total` or `BUNPO_TOTAL` wins over a differing CI provider total (allowing mixed fleets to share one build) and drops the provider index with an info line on stderr. `--status`, `verify`, and `merge` never read or validate these variables.

On CI systems without built-in parallel index environment variables, set `BUNPO_INDEX` and `BUNPO_TOTAL` in the job environment (or set `BUNPO_TOTAL` at the workflow's top-level `env:` so an upfront `bunpo plan` job and the matrix jobs share it):

- **GitHub Actions:**
  ```yaml
  env:
    BUNPO_INDEX: ${{ strategy.job-index }}
    BUNPO_TOTAL: ${{ strategy.job-total }}
  ```
- **Forgejo Actions:**
  ```yaml
  env:
    BUNPO_INDEX: ${{ matrix.shard }}
    BUNPO_TOTAL: "4"
  ```
- **Woodpecker CI** (with a `matrix.SHARD` list):
  ```yaml
  environment:
    BUNPO_INDEX: ${SHARD}
    BUNPO_TOTAL: "4"
  ```
- **Jenkins** (inside a declarative `matrix` with an `axis { name 'SHARD' ... }`, whose values are exposed as environment variables):
  ```groovy
  environment {
    BUNPO_INDEX = "${env.SHARD}"
    BUNPO_TOTAL = "4"
  }
  ```

## Files in `.bunpo/`

Every command opens `--dir` (default `.bunpo`) via `os.Root`, preventing path traversal or symlink escape.

| File | Written by | Read by | Purpose |
| --- | --- | --- | --- |
| `timings.json` | `merge` | `split`, `plan`, `merge`, `--queue` | Versioned per-file timing history (up to 5 samples/file; pruned after 30 merges unseen). |
| `plan.json` | `plan` | `split --plan` | Precomputed shards and input/timings digest shared across machines. |
| `manifest-<index>.json` | `split` | `record`, `verify` | Machine's assigned files, machine count, and input/timings digest. |
| `report-<index>.json` | `record`, `--queue --status` (`report-0.json`) | `merge` | Per-file observed durations (and untimed failure markers); removed by `merge` after folding. |
| `queue-<runner-id>.txt` | `--queue` | Child test command (`BUNPO_TESTS_FILE`) | Current leased batch's file paths, one per line; removed when `bunpo --queue` exits. |

## Static mode vs. live queue

Static mode needs no server, starts each test runner only once per machine, and works on fork pull requests without secrets. Live queue mode runs a self-hosted queue server (`bunpo-server` or the Cloudflare Worker) and hands out batches as machines finish, reassigning work when a machine is slower, starts late, or gets killed.

| Condition | Recommended mode |
| --- | --- |
| Identical CI machines starting together | Static (`split`, `record`, `verify`, `merge`) |
| Fork pull requests without repository secrets | Static |
| Mixed-speed runners (x64 + ARM64, noisy hosts) | Live queue (`--queue`) |
| Runners starting minutes apart behind CI queues | Live queue (`--queue`) |
| Spot or preemptible runners that can be killed mid-build | Live queue (`--queue`) |

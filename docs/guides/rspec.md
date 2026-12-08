# Bunpō with RSpec

Bunpō splits your test files across parallel GitHub Actions machines by how
long each took last time, and checks that every file was assigned exactly
once. This guide sets it up for RSpec in one workflow file.

The first run has no timings yet, so files are dealt out evenly. From the
second run on, each machine gets a balanced share.

## What you need

- [`rspec_junit_formatter`](https://github.com/sj26/rspec_junit_formatter) in
  your Gemfile's test group. It writes each test's file by default.
- Spec files named `*_spec.rb` under `spec/`. If yours live elsewhere,
  change the `find` command in both jobs.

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
          find spec -name '*_spec.rb' | bunpo split --index "$INDEX" --total "$TOTAL" > mine.txt
          mine=()
          while IFS= read -r path; do mine+=("$path"); done < mine.txt

          # Given no files, RSpec would run the whole suite.
          if [ "${#mine[@]}" -eq 0 ]; then
            bunpo record --index "$INDEX"
            exit 0
          fi

          status=0
          bundle exec rspec --format progress --format RspecJunitFormatter --out junit.xml -- "${mine[@]}" || status=$?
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
        run: find spec -name '*_spec.rb' | bunpo verify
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
  and runs `bunpo split` to get its share in `mine.txt`. It runs RSpec on
  exactly those files, then `bunpo record` turns the report into timings.
  The test exit status is kept and returned last, so a failing test still
  fails the job after its times are recorded.
- **A machine with no files** skips RSpec, which would otherwise run the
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
`with: version: v0.3.1` (matching that commit's tag) so the installed binary is
pinned too.

## Common setups

- **Tests in a subdirectory (monorepo).** GitHub's `defaults.run.working-directory`
  does not apply to `uses:` steps (`actions/cache`, `upload-artifact`,
  `download-artifact`). If your app lives in `api/`, keep
  `working-directory: api` on `run` steps, prefix every `.bunpo/` path in
  `uses:` steps with `api/.bunpo/`, and use suite-specific cache and artifact
  prefixes (such as `bunpo-api-timings-` and `bunpo-api-`).
- **Coverage thresholds.** SimpleCov minimum coverage checks fail when one
  machine runs only a fraction of the suite. Disable minimum coverage on the
  `test` machines and collate results in the final job.
- **Remove any existing sharding.** Disable any existing test splitter before
  enabling Bunpō so specs are not filtered twice.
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

Each leased batch starts a fresh RSpec process, so `spec_helper.rb`,
`rails_helper.rb`, `spec/support/**`, and `before(:suite)` / `after(:suite)`
hooks run once per batch rather than once per machine. For large Rails suites
with slow boot time, static splitting is often faster unless uneven machines
outweigh per-batch boot overhead.

Save this helper as `run-batch.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

mine=()
while IFS= read -r path; do
  [ -n "$path" ] && mine+=("$path")
done < "$BUNPO_TESTS_FILE"

# Given no files, RSpec would run the whole suite.
if [ "${#mine[@]}" -eq 0 ]; then
  exit 0
fi

exec bundle exec rspec --format progress --format RspecJunitFormatter --out junit.xml -- "${mine[@]}"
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
          find spec -name '*_spec.rb' |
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

## Splitting a dominant file

Requires **Bunpō 0.2.2 or later**. When Bunpō warns that one spec file takes longer than `total / machines`,
you can split that file into individual RSpec example IDs (`file::[1:1]`)
while keeping every other spec file whole. Bunpō rejects mixing a whole file
and an example from the same file in one run, so discovery drops the dominant
file from the file list and appends its examples instead. Both static
splitting and `--queue` accept the mixed list. RSpec example IDs are
positional (`[1:2:4]`), so adding or removing examples earlier in a split file
shifts later IDs until the five-sample median refills.

Edit `split_files` in the discovery helper below to name your slow spec files.

Save this helper as `list-tests.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

split_files=("spec/slow_spec.rb")

all_files=$(find spec -name '*_spec.rb')
while IFS= read -r f; do
  [ -z "$f" ] && continue
  f="${f#./}"
  skip=0
  for s in "${split_files[@]}"; do
    if [ "$f" = "$s" ]; then
      skip=1
      break
    fi
  done
  if [ "$skip" -eq 0 ]; then
    printf '%s\n' "$f"
  fi
done <<< "$all_files"

tmp_json=$(mktemp)
trap 'rm -f "$tmp_json"' EXIT
bundle exec rspec --dry-run --format json --out "$tmp_json" -- "${split_files[@]}" >/dev/null
ruby -rjson -e '
  JSON.parse(File.read(ARGV[0])).fetch("examples").each do |ex|
    raw_id = ex.fetch("id").delete_prefix("./")
    m = raw_id.match(/\A(.+)(\[\d+(?::\d+)*\])\z/)
    raise "unexpected RSpec example id: #{ex.fetch("id")}" unless m
    puts "#{m[1]}::#{m[2]}"
  end
' "$tmp_json"
```

RSpec's built-in JSON formatter writes each example's exact ID and duration
without extra gems. Both helpers parse `id` rather than `file_path` so
examples included via `it_behaves_like` stay keyed to the spec file that
includes them. The helper below turns `rspec.json` into per-example times for
split files and file totals for unsplit files.

Save this helper as `bunpo_rspec_times.rb`:

```ruby
#!/usr/bin/env ruby
require "json"

assigned_path, json_path, out_path = ARGV
split_files = {}
File.readlines(assigned_path, chomp: true).each do |line|
  file, sel = line.split("::", 2)
  split_files[file] = true if sel
end

data = JSON.parse(File.read(json_path))
agg = {}
data.fetch("examples").each do |ex|
  raw_id = ex.fetch("id").delete_prefix("./")
  m = raw_id.match(/\A(.+)(\[\d+(?::\d+)*\])\z/)
  raise "unexpected RSpec example id: #{ex.fetch("id")}" unless m
  file, sel = m[1], m[2]
  key = split_files[file] ? "#{file}::#{sel}" : file

  cur = (agg[key] ||= [0.0, false, false])
  cur[0] += [ex.fetch("run_time").to_f, 0.0].max
  case ex.fetch("status")
  when "passed"
    cur[2] = true
  when "pending"
    # Pending/skipped examples stay untimed unless another example in the same key passed.
  else
    cur[1] = true
  end
end

tmp = "#{out_path}.tmp"
File.open(tmp, "w") do |f|
  agg.keys.sort.each do |key|
    dur, failed, passed = agg[key]
    if failed
      f.puts "#{key} -"
    elsif !passed
      f.puts "#{key} skip"
    else
      f.puts "#{key} #{(dur * 1000).round}"
    end
  end
end
File.rename(tmp, out_path)
```

Replace the `Run this machine's tests` script with:

```bash
bash list-tests.sh | bunpo split --index "$INDEX" --total "$TOTAL" > mine.txt
args=()
while IFS= read -r id; do
  [ -n "$id" ] && args+=("${id/::/}")
done < mine.txt

# Given no files, RSpec would run the whole suite.
if [ "${#args[@]}" -eq 0 ]; then
  bunpo record --index "$INDEX"
  exit 0
fi

status=0
rm -f rspec.json bunpo-times.txt
bundle exec rspec --format progress --format json --out rspec.json -- "${args[@]}" || status=$?
if [ -f rspec.json ]; then
  ruby bunpo_rspec_times.rb mine.txt rspec.json bunpo-times.txt
  bunpo record --format lines --index "$INDEX" bunpo-times.txt
elif [ "$status" -eq 0 ]; then
  echo "rspec wrote no rspec.json" >&2
  exit 1
fi
exit "$status"
```

Update `Verify the assignment` to pipe the same list:

```bash
bash list-tests.sh | bunpo verify
```

For live-queue mode, replace `run-batch.sh` with:

```bash
#!/usr/bin/env bash
set -euo pipefail

args=()
while IFS= read -r id; do
  [ -n "$id" ] && args+=("${id/::/}")
done < "$BUNPO_TESTS_FILE"

# Given no files, RSpec would run the whole suite.
if [ "${#args[@]}" -eq 0 ]; then
  exit 0
fi

status=0
rm -f rspec.json bunpo-times.txt
bundle exec rspec --format progress --format json --out rspec.json -- "${args[@]}" || status=$?
if [ -f rspec.json ]; then
  ruby bunpo_rspec_times.rb "$BUNPO_TESTS_FILE" rspec.json bunpo-times.txt
fi
exit "$status"
```

And update `Run tests from the live queue` to pipe `list-tests.sh` with `--format lines`:

```bash
bash list-tests.sh |
  bunpo --queue "$BUNPO_QUEUE_URL" --build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
    --index "$INDEX" --total "$TOTAL" --format lines --report bunpo-times.txt -- bash run-batch.sh
```

## If something fails

- **`record` says files were not assigned to this machine.** The runner ran
  more files than it was given, so some ran twice. Check that the run
  command is exactly the one above.
- **`merge` says a machine's report is missing.** A `test` job stopped before
  uploading its files. Its own log says why.
- **`verify` says machines used different inputs or timings.** The machines
  listed different test files or restored different timing files. The
  message names the machines that differed.

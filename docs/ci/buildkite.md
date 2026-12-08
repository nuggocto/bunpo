# Bunpō on Buildkite

Buildkite sets `BUILDKITE=true`, `BUILDKITE_PARALLEL_JOB` (0-based),
`BUILDKITE_PARALLEL_JOB_COUNT`, and `BUILDKITE_BUILD_ID` on parallel steps.
Bunpō reads all three automatically, so you do not need `--index`, `--total`,
or `--run-id` flags.

This guide uses pytest as the example runner. For another test runner, swap
the `find`, test command, and `bunpo record` lines from its guide in
[docs/guides/](../guides/).

## What you need

- Buildkite agents with `bash`, `curl`, `sha256sum`, and `buildkite-agent`.
- A cache store for `.bunpo/timings.json` (for example, Buildkite's cache
  plugin or an S3 bucket). The workflow below uses a small shell hook
  (`BUNPO_TIMINGS_URL`, such as an `s3://` path) so you can plug in whichever
  store your agents use.

## Static workflow

Save this as `.buildkite/pipeline.yml`:

```yaml
env:
  BUNPO_VERSION: "v0.3.1"

steps:
  - label: "Test %n"
    key: "test"
    parallelism: 4
    artifact_paths:
      - ".bunpo/manifest-*.json"
      - ".bunpo/report-*.json"
    command: |
      set -euo pipefail

      # Install bunpo into a step-local bin directory.
      arch=$(uname -m)
      case "$arch" in
        x86_64|amd64) arch=amd64 ;;
        aarch64|arm64) arch=arm64 ;;
        *) echo "unsupported arch: $arch" >&2; exit 1 ;;
      esac
      os=$(uname -s | tr '[:upper:]' '[:lower:]')
      asset="bunpo-${os}-${arch}"
      base="https://github.com/nuggocto/bunpo/releases/download/${BUNPO_VERSION}"
      mkdir -p .bunpo-bin .bunpo
      curl -fsSL "$base/$asset" -o ".bunpo-bin/$asset"
      curl -fsSL "$base/SHA256SUMS" -o .bunpo-bin/SHA256SUMS
      (cd .bunpo-bin && grep "  ${asset}\$" SHA256SUMS | sha256sum -c -)
      chmod +x ".bunpo-bin/$asset"
      export PATH="$PWD/.bunpo-bin:$PATH"
      ln -sf "$asset" .bunpo-bin/bunpo

      # Restore previous timings if present (replace with your cache plugin or S3 bucket).
      if [ -n "${BUNPO_TIMINGS_URL:-}" ]; then
        aws s3 cp "$BUNPO_TIMINGS_URL" .bunpo/timings.json || true
      fi

      pip install -r requirements.txt
      find tests \( -name 'test_*.py' -o -name '*_test.py' \) | bunpo split > mine.txt
      mine=()
      while IFS= read -r path; do mine+=("$path"); done < mine.txt

      # Given no files, pytest would run the whole suite.
      if [ "${#mine[@]}" -eq 0 ]; then
        bunpo record
        exit 0
      fi

      status=0
      pytest --rootdir=. -o junit_family=xunit1 --junitxml=junit.xml -- "${mine[@]}" || status=$?
      bunpo record junit.xml
      exit "$status"

  - wait: ~
    continue_on_failure: true

  - label: "Verify and merge"
    key: "bunpo"
    command: |
      set -euo pipefail

      arch=$(uname -m)
      case "$arch" in
        x86_64|amd64) arch=amd64 ;;
        aarch64|arm64) arch=arm64 ;;
        *) echo "unsupported arch: $arch" >&2; exit 1 ;;
      esac
      os=$(uname -s | tr '[:upper:]' '[:lower:]')
      asset="bunpo-${os}-${arch}"
      base="https://github.com/nuggocto/bunpo/releases/download/${BUNPO_VERSION}"
      mkdir -p .bunpo-bin .bunpo
      curl -fsSL "$base/$asset" -o ".bunpo-bin/$asset"
      curl -fsSL "$base/SHA256SUMS" -o .bunpo-bin/SHA256SUMS
      (cd .bunpo-bin && grep "  ${asset}\$" SHA256SUMS | sha256sum -c -)
      chmod +x ".bunpo-bin/$asset"
      export PATH="$PWD/.bunpo-bin:$PATH"
      ln -sf "$asset" .bunpo-bin/bunpo

      if [ -n "${BUNPO_TIMINGS_URL:-}" ]; then
        aws s3 cp "$BUNPO_TIMINGS_URL" .bunpo/timings.json || true
      fi

      buildkite-agent artifact download ".bunpo/manifest-*.json" .
      buildkite-agent artifact download ".bunpo/report-*.json" .

      find tests \( -name 'test_*.py' -o -name '*_test.py' \) | bunpo verify
      bunpo merge

      outcome=$(buildkite-agent step get outcome --step test)
      if [ "$BUILDKITE_BRANCH" = "$BUILDKITE_PIPELINE_DEFAULT_BRANCH" ] && [ "$outcome" = "passed" ] && [ -n "${BUNPO_TIMINGS_URL:-}" ]; then
        aws s3 cp .bunpo/timings.json "$BUNPO_TIMINGS_URL"
      fi
```

## How it works

- **`parallelism: 4`** exports `BUILDKITE_PARALLEL_JOB=0..3` and
  `BUILDKITE_PARALLEL_JOB_COUNT=4`. `bunpo split` and `bunpo record` detect
  both values plus `BUILDKITE_BUILD_ID` automatically.
- **`artifact_paths`** uploads `.bunpo/manifest-*.json` and
  `.bunpo/report-*.json` even when the test step exits non-zero, and
  `wait: ~` with `continue_on_failure: true` ensures `bunpo verify` still runs.
- **Only passing default-branch builds save timings.** The final step checks
  both `$BUILDKITE_BRANCH = $BUILDKITE_PIPELINE_DEFAULT_BRANCH` and
  `buildkite-agent step get outcome --step test` before uploading
  `.bunpo/timings.json`.
- **macOS agents.** On macOS, replace `sha256sum -c -` with `shasum -a 256 -c -`.
- **Upfront `bunpo plan`.** Add a `plan` step before `test` that restores
  `.bunpo/timings.json`, runs `bunpo plan --total 4`, and uploads
  `.bunpo/plan.json` and `.bunpo/timings.json` as build artifacts; each `test`
  job downloads them and runs `bunpo split --plan`.

## Live queue

Set `BUNPO_QUEUE_URL`, `BUNPO_QUEUE_TOKEN`, and `BUNPO_QUEUE_READ_TOKEN` in
your Buildkite agent environment or secrets plugin. Keep both tokens off
untrusted fork builds.

Save `run-batch.sh` in the repository:

```bash
#!/usr/bin/env bash
set -euo pipefail

mine=()
while IFS= read -r path; do
  [ -n "$path" ] && mine+=("$path")
done < "$BUNPO_TESTS_FILE"

if [ "${#mine[@]}" -eq 0 ]; then
  exit 0
fi

exec pytest --rootdir=. -o junit_family=xunit1 --junitxml=junit.xml -- "${mine[@]}"
```

Then run the parallel workers and status step in `.buildkite/pipeline.yml`:

```yaml
env:
  BUNPO_VERSION: "v0.3.1"

steps:
  - label: "Queue worker %n"
    key: "test"
    parallelism: 4
    command: |
      set -euo pipefail
      if [ -n "${BUNPO_TIMINGS_URL:-}" ]; then
        mkdir -p .bunpo
        aws s3 cp "$BUNPO_TIMINGS_URL" .bunpo/timings.json || true
      fi
      pip install -r requirements.txt
      find tests \( -name 'test_*.py' -o -name '*_test.py' \) | \
        bunpo --queue "$BUNPO_QUEUE_URL" --build "bk-${BUILDKITE_BUILD_ID}" \
          --report junit.xml -- bash run-batch.sh

  - wait: ~
    continue_on_failure: true

  - label: "Queue status and merge"
    key: "bunpo"
    command: |
      set -euo pipefail
      if [ -n "${BUNPO_TIMINGS_URL:-}" ]; then
        mkdir -p .bunpo
        aws s3 cp "$BUNPO_TIMINGS_URL" .bunpo/timings.json || true
      fi

      bunpo --queue "$BUNPO_QUEUE_URL" --build "bk-${BUILDKITE_BUILD_ID}" --status
      bunpo merge

      if [ "$BUILDKITE_BRANCH" = "$BUILDKITE_PIPELINE_DEFAULT_BRANCH" ] && [ -n "${BUNPO_TIMINGS_URL:-}" ]; then
        aws s3 cp .bunpo/timings.json "$BUNPO_TIMINGS_URL"
      fi
```

Make sure `bunpo` is installed in the agent image (or keep the install block
from the static workflow above). In live-queue mode, `bunpo --status` exits 0
only when the whole build passed, so a killed worker does not block saving
updated timings on the default branch.

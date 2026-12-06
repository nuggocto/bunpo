# Bunpō on Woodpecker CI

Woodpecker CI sets `CI=woodpecker` and `CI_PIPELINE_NUMBER`, which Bunpō
detects automatically as the run ID. Woodpecker has no built-in shard index
variable, so pass `BUNPO_INDEX` and `BUNPO_TOTAL` from a `matrix` axis.

This guide uses pytest as the example runner. For another test runner, swap
the `find`, test command, and `bunpo record` lines from its guide in
[docs/guides/](../guides/).

## What you need

- A Woodpecker CI runner using a Debian-based container image with `bash`,
  `curl`, and `sha256sum` (such as `python:3.13`).
- An external store (such as S3 or MinIO) to share `.bunpo/timings.json` and,
  in static mode, pass `.bunpo/manifest-*.json` and `.bunpo/report-*.json`
  from the matrix workflows to a final verification workflow. Woodpecker runs
  each matrix entry as an independent workflow container with its own
  workspace, so there is no built-in cross-workflow artifact store.

## Static workflow

Put the parallel test matrix in `.woodpecker/test.yml` and the final
verify-and-merge workflow in `.woodpecker/bunpo.yml` (Woodpecker supports
multi-workflow directories with `depends_on`).

Save `.woodpecker/test.yml`:

```yaml
when:
  - event: [push, pull_request]

matrix:
  SHARD:
    - "0"
    - "1"
    - "2"
    - "3"

steps:
  - name: test
    image: python:3.13
    environment:
      BUNPO_VERSION: "v0.1.4"
      BUNPO_INDEX: "${SHARD}"
      BUNPO_TOTAL: "4"
      BUNPO_STORE_PREFIX:
        from_secret: bunpo_store_prefix
    commands:
      - |
        set -euo pipefail
        arch=$(uname -m)
        case "$arch" in
          x86_64|amd64) arch=amd64 ;;
          aarch64|arm64) arch=arm64 ;;
          *) echo "unsupported arch: $arch" >&2; exit 1 ;;
        esac
        asset="bunpo-linux-${arch}"
        base="https://github.com/nuggocto/bunpo/releases/download/${BUNPO_VERSION}"
        curl -fsSL "$base/$asset" -o "$asset"
        curl -fsSL "$base/SHA256SUMS" -o SHA256SUMS
        grep "  ${asset}\$" SHA256SUMS | sha256sum -c -
        install -m 0755 "$asset" /usr/local/bin/bunpo
        rm -f "$asset" SHA256SUMS

        mkdir -p .bunpo
        if [ -n "${BUNPO_STORE_PREFIX:-}" ]; then
          aws s3 cp "${BUNPO_STORE_PREFIX}/timings.json" .bunpo/timings.json || true
        fi

        pip install -r requirements.txt
        find tests \( -name 'test_*.py' -o -name '*_test.py' \) | bunpo split > mine.txt
        mine=()
        while IFS= read -r path; do mine+=("$path"); done < mine.txt

        # Given no files, pytest would run the whole suite.
        if [ "${#mine[@]}" -eq 0 ]; then
          bunpo record
          status=0
        else
          status=0
          pytest --rootdir=. -o junit_family=xunit1 --junitxml=junit.xml -- "${mine[@]}" || status=$?
          bunpo record junit.xml
        fi

        if [ -n "${BUNPO_STORE_PREFIX:-}" ]; then
          aws s3 cp ".bunpo/manifest-${BUNPO_INDEX}.json" "${BUNPO_STORE_PREFIX}/runs/${CI_PIPELINE_NUMBER}/manifest-${BUNPO_INDEX}.json"
          aws s3 cp ".bunpo/report-${BUNPO_INDEX}.json" "${BUNPO_STORE_PREFIX}/runs/${CI_PIPELINE_NUMBER}/report-${BUNPO_INDEX}.json"
        fi
        exit "$status"
```

Then save `.woodpecker/bunpo.yml`:

```yaml
depends_on:
  - test

when:
  - event: [push, pull_request]
    status: [success, failure]

steps:
  - name: verify-and-merge
    image: python:3.13
    environment:
      BUNPO_VERSION: "v0.1.4"
      BUNPO_STORE_PREFIX:
        from_secret: bunpo_store_prefix
    commands:
      - |
        set -euo pipefail
        arch=$(uname -m)
        case "$arch" in
          x86_64|amd64) arch=amd64 ;;
          aarch64|arm64) arch=arm64 ;;
          *) echo "unsupported arch: $arch" >&2; exit 1 ;;
        esac
        asset="bunpo-linux-${arch}"
        base="https://github.com/nuggocto/bunpo/releases/download/${BUNPO_VERSION}"
        curl -fsSL "$base/$asset" -o "$asset"
        curl -fsSL "$base/SHA256SUMS" -o SHA256SUMS
        grep "  ${asset}\$" SHA256SUMS | sha256sum -c -
        install -m 0755 "$asset" /usr/local/bin/bunpo
        rm -f "$asset" SHA256SUMS

        mkdir -p .bunpo
        if [ -n "${BUNPO_STORE_PREFIX:-}" ]; then
          aws s3 cp "${BUNPO_STORE_PREFIX}/timings.json" .bunpo/timings.json || true
          aws s3 cp --recursive "${BUNPO_STORE_PREFIX}/runs/${CI_PIPELINE_NUMBER}/" .bunpo/
        fi

        find tests \( -name 'test_*.py' -o -name '*_test.py' \) | bunpo verify
        bunpo merge

        if [ "$CI_PIPELINE_EVENT" = "push" ] && [ "$CI_COMMIT_BRANCH" = "$CI_REPO_DEFAULT_BRANCH" ] && [ "$CI_PIPELINE_STATUS" = "success" ] && [ -n "${BUNPO_STORE_PREFIX:-}" ]; then
          aws s3 cp .bunpo/timings.json "${BUNPO_STORE_PREFIX}/timings.json"
        fi
```

## How it works

- **`matrix.SHARD`** spawns four parallel workflows. Passing `BUNPO_INDEX:
  "${SHARD}"` and `BUNPO_TOTAL: "4"` lets `bunpo split` and `bunpo record` run
  without `--index` or `--total` flags, and Bunpō stamps `CI_PIPELINE_NUMBER`
  as the run ID automatically.
- **`.woodpecker/bunpo.yml` uses `depends_on: [test]`** and `status:
  [success, failure]` so `bunpo verify` still runs after a test failure. The
  final step uploads `.bunpo/timings.json` only on passing pushes to the
  default branch.
- **Skipping per-shard uploads.** In live-queue mode below, workers report
  straight to the queue server, so you need no per-shard artifact store.

## Live queue

Store `bunpo_queue_url`, `bunpo_queue_token`, and `bunpo_queue_read_token` as
Woodpecker secrets (configured for trusted events only if you accept fork pull
requests).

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

Save `.woodpecker/test.yml`:

```yaml
when:
  - event: [push, pull_request]

matrix:
  SHARD:
    - "0"
    - "1"
    - "2"
    - "3"

steps:
  - name: test
    image: python:3.13
    environment:
      BUNPO_INDEX: "${SHARD}"
      BUNPO_TOTAL: "4"
      BUNPO_QUEUE_URL:
        from_secret: bunpo_queue_url
      BUNPO_QUEUE_TOKEN:
        from_secret: bunpo_queue_token
    commands:
      - |
        set -euo pipefail
        pip install -r requirements.txt
        find tests \( -name 'test_*.py' -o -name '*_test.py' \) | \
          bunpo --queue "$BUNPO_QUEUE_URL" --build "wp-${CI_PIPELINE_NUMBER}" \
            --report junit.xml -- bash run-batch.sh
```

And `.woodpecker/bunpo.yml`:

```yaml
depends_on:
  - test

when:
  - event: [push, pull_request]
    status: [success, failure]

steps:
  - name: status-and-merge
    image: python:3.13
    environment:
      BUNPO_QUEUE_URL:
        from_secret: bunpo_queue_url
      BUNPO_QUEUE_READ_TOKEN:
        from_secret: bunpo_queue_read_token
      BUNPO_STORE_PREFIX:
        from_secret: bunpo_store_prefix
    commands:
      - |
        set -euo pipefail
        mkdir -p .bunpo
        if [ -n "${BUNPO_STORE_PREFIX:-}" ]; then
          aws s3 cp "${BUNPO_STORE_PREFIX}/timings.json" .bunpo/timings.json || true
        fi

        bunpo --queue "$BUNPO_QUEUE_URL" --build "wp-${CI_PIPELINE_NUMBER}" --status
        bunpo merge

        if [ "$CI_PIPELINE_EVENT" = "push" ] && [ "$CI_COMMIT_BRANCH" = "$CI_REPO_DEFAULT_BRANCH" ] && [ -n "${BUNPO_STORE_PREFIX:-}" ]; then
          aws s3 cp .bunpo/timings.json "${BUNPO_STORE_PREFIX}/timings.json"
        fi
```

Install `bunpo` in your CI image or include the download-and-verify lines from
the static workflow above.

# Bunpō on Forgejo Actions and Gitea Actions

Forgejo Actions (`FORGEJO_ACTIONS=true`) and Gitea Actions
(`GITEA_ACTIONS=true`) do not export a built-in parallel shard index variable.
Set `BUNPO_INDEX` and `BUNPO_TOTAL` from a `matrix` axis, and Bunpō reads the
run ID automatically from `FORGEJO_RUN_ID` (falling back to `GITHUB_RUN_ID` on
Forgejo and reading `GITHUB_RUN_ID` on Gitea).

This guide uses pytest as the example runner. For another test runner, swap
the `find`, test command, and `bunpo record` lines from its guide in
[docs/guides/](../guides/).

## What you need

- A Forgejo Actions or Gitea Actions runner with `bash`, `curl`, and
  `sha256sum`.
- Artifact and cache actions enabled on your instance (standard on Forgejo and
  Gitea runners). If your instance allows external GitHub Actions URLs, you
  can also replace the install step with
  `uses: https://github.com/nuggocto/bunpo@v0`.

## Static workflow

Save this as `.forgejo/workflows/tests.yml` (or `.gitea/workflows/tests.yml`):

```yaml
name: Tests

on:
  push:
    branches: [main]
  pull_request:

env:
  BUNPO_VERSION: "v0.1.4"
  BUNPO_TOTAL: "4"

defaults:
  run:
    shell: bash

jobs:
  test:
    strategy:
      fail-fast: false
      matrix:
        shard: [0, 1, 2, 3]
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install bunpo
        run: |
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
      - uses: actions/cache/restore@v4
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.sha }}
          restore-keys: bunpo-timings-
      - run: pip install -r requirements.txt
      - name: Run this machine's tests
        env:
          BUNPO_INDEX: ${{ matrix.shard }}
        run: |
          set -euo pipefail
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
      - if: ${{ !cancelled() }}
        uses: actions/upload-artifact@v3
        with:
          name: bunpo-${{ matrix.shard }}
          path: |
            .bunpo/manifest-*.json
            .bunpo/report-*.json
          include-hidden-files: true

  bunpo:
    needs: test
    if: ${{ !cancelled() }}
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install bunpo
        run: |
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
      - uses: actions/cache/restore@v4
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.sha }}
          restore-keys: bunpo-timings-
      - name: Download shard artifacts
        uses: actions/download-artifact@v3
        with:
          path: .bunpo-artifacts
      - name: Verify assignment and merge timings
        run: |
          set -euo pipefail
          mkdir -p .bunpo
          find .bunpo-artifacts -name 'manifest-*.json' -o -name 'report-*.json' | \
            while IFS= read -r f; do mv "$f" .bunpo/; done
          find tests \( -name 'test_*.py' -o -name '*_test.py' \) | bunpo verify
          bunpo merge
      - if: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.test.result == 'success' }}
        uses: actions/cache/save@v4
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.run_id }}-${{ github.run_attempt }}
```

## How it works

- **`BUNPO_TOTAL` at workflow level and `BUNPO_INDEX` per shard** mean `bunpo
  split` and `bunpo record` need no `--index` or `--total` flags. If you add
  an upfront `bunpo plan` job, it picks up the same top-level `BUNPO_TOTAL`.
- **Run IDs are automatic.** Forgejo runners export `FORGEJO_ACTIONS=true`
  alongside `GITHUB_ACTIONS=true`; Bunpō prefers `FORGEJO_RUN_ID` and falls
  back to `GITHUB_RUN_ID`. Gitea runners export `GITEA_ACTIONS=true` and
  `GITHUB_RUN_ID`.
- **Artifact layout.** `actions/download-artifact@v3` on Forgejo and Gitea
  extracts each `bunpo-<shard>` artifact into its own subdirectory, so the
  final step moves every `manifest-*.json` and `report-*.json` into `.bunpo/`
  before running `bunpo verify` and `bunpo merge`.
- **Only passing `main` pushes save timings.** Pull requests read the cache
  without overwriting it.

## Live queue

Add `BUNPO_QUEUE_URL` as a repository variable, and `BUNPO_QUEUE_TOKEN` and
`BUNPO_QUEUE_READ_TOKEN` as repository secrets. Like GitHub Actions, Forgejo
and Gitea withhold secrets from fork pull requests; keep static splitting if
your repository accepts fork PRs.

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

Then run the queue workers and final status job in
`.forgejo/workflows/tests.yml` (or `.gitea/workflows/tests.yml`):

```yaml
name: Tests

on:
  push:
    branches: [main]
  pull_request:

env:
  BUNPO_VERSION: "v0.1.4"
  BUNPO_TOTAL: "4"

defaults:
  run:
    shell: bash

jobs:
  test:
    strategy:
      fail-fast: false
      matrix:
        shard: [0, 1, 2, 3]
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install bunpo
        run: |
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
      - uses: actions/cache/restore@v4
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.sha }}
          restore-keys: bunpo-timings-
      - run: pip install -r requirements.txt
      - name: Run tests from the live queue
        env:
          BUNPO_INDEX: ${{ matrix.shard }}
          BUNPO_QUEUE_URL: ${{ vars.BUNPO_QUEUE_URL }}
          BUNPO_QUEUE_TOKEN: ${{ secrets.BUNPO_QUEUE_TOKEN }}
        run: |
          set -euo pipefail
          build_id="fg-${FORGEJO_RUN_ID:-$GITHUB_RUN_ID}-${GITHUB_RUN_ATTEMPT:-1}"
          find tests \( -name 'test_*.py' -o -name '*_test.py' \) | \
            bunpo --queue "$BUNPO_QUEUE_URL" --build "$build_id" \
              --report junit.xml -- bash run-batch.sh

  bunpo:
    needs: test
    if: ${{ !cancelled() }}
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Install bunpo
        run: |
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
      - uses: actions/cache/restore@v4
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.sha }}
          restore-keys: bunpo-timings-
      - name: Check build status and merge timings
        env:
          BUNPO_QUEUE_URL: ${{ vars.BUNPO_QUEUE_URL }}
          BUNPO_QUEUE_READ_TOKEN: ${{ secrets.BUNPO_QUEUE_READ_TOKEN }}
        run: |
          set -euo pipefail
          build_id="fg-${FORGEJO_RUN_ID:-$GITHUB_RUN_ID}-${GITHUB_RUN_ATTEMPT:-1}"
          bunpo --queue "$BUNPO_QUEUE_URL" --build "$build_id" --status
          bunpo merge
      - if: ${{ github.event_name == 'push' && github.ref == 'refs/heads/main' }}
        uses: actions/cache/save@v4
        with:
          path: .bunpo/timings.json
          key: bunpo-timings-${{ github.run_id }}-${{ github.run_attempt }}
```

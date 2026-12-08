# Bunpō on CircleCI

CircleCI sets `CIRCLECI=true`, `CIRCLE_NODE_INDEX` (0-based),
`CIRCLE_NODE_TOTAL`, and `CIRCLE_WORKFLOW_ID` on parallel jobs. Bunpō reads
all three automatically, so you do not need `--index`, `--total`, or
`--run-id` flags.

This guide uses pytest as the example runner. For another test runner, swap
the `find`, test command, and `bunpo record` lines from its guide in
[docs/guides/](../guides/).

## What you need

- A CircleCI Docker or machine executor with `bash`, `curl`, and `sha256sum`
  (CircleCI's `cimg/python` images include all three).
- Workflow workspaces (`persist_to_workspace` / `attach_workspace`) and cache
  steps (`restore_cache` / `save_cache`).

## Static workflow

Save this as `.circleci/config.yml`:

```yaml
version: 2.1

commands:
  install_bunpo:
    parameters:
      version:
        type: string
        default: "v0.3.1"
    steps:
      - run:
          name: Install bunpo
          command: |
            set -euo pipefail
            arch=$(uname -m)
            case "$arch" in
              x86_64|amd64) arch=amd64 ;;
              aarch64|arm64) arch=arm64 ;;
              *) echo "unsupported arch: $arch" >&2; exit 1 ;;
            esac
            asset="bunpo-linux-${arch}"
            base="https://github.com/nuggocto/bunpo/releases/download/<< parameters.version >>"
            curl -fsSL "$base/$asset" -o "$asset"
            curl -fsSL "$base/SHA256SUMS" -o SHA256SUMS
            grep "  ${asset}\$" SHA256SUMS | sha256sum -c -
            sudo install -m 0755 "$asset" /usr/local/bin/bunpo
            rm -f "$asset" SHA256SUMS

jobs:
  test:
    docker:
      - image: cimg/python:3.13
    parallelism: 4
    steps:
      - checkout
      - install_bunpo
      - restore_cache:
          keys:
            - bunpo-timings-{{ .Branch }}-{{ .Revision }}
            - bunpo-timings-main-
      - run:
          name: Install dependencies
          command: pip install -r requirements.txt
      - run:
          name: Run this machine's tests
          command: |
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
      - persist_to_workspace:
          root: .
          paths:
            - .bunpo/manifest-*.json
            - .bunpo/report-*.json

  bunpo:
    docker:
      - image: cimg/python:3.13
    steps:
      - checkout
      - install_bunpo
      - restore_cache:
          keys:
            - bunpo-timings-{{ .Branch }}-{{ .Revision }}
            - bunpo-timings-main-
      - attach_workspace:
          at: .
      - run:
          name: Verify assignment and merge timings
          command: |
            set -euo pipefail
            find tests \( -name 'test_*.py' -o -name '*_test.py' \) | bunpo verify
            bunpo merge
      - when:
          condition:
            equal: [main, << pipeline.git.branch >>]
          steps:
            - save_cache:
                key: bunpo-timings-main-{{ .Environment.CIRCLE_WORKFLOW_ID }}
                paths:
                  - .bunpo/timings.json

workflows:
  tests:
    jobs:
      - test
      - bunpo:
          requires:
            - test
```

## How it works

- **`parallelism: 4`** runs four containers with `CIRCLE_NODE_INDEX=0..3` and
  `CIRCLE_NODE_TOTAL=4`. `bunpo split` and `bunpo record` detect both values
  plus `CIRCLE_WORKFLOW_ID` automatically.
- **`persist_to_workspace`** merges every container's `.bunpo/manifest-*.json`
  and `.bunpo/report-*.json` into the workspace, which `bunpo` attaches before
  running `bunpo verify` and `bunpo merge`.
- **Only passing `main` workflows save timings.** CircleCI runs `bunpo` only
  when every `test` container passes (`requires: [test]`), and the `when:`
  condition limits `save_cache` to `main`. Each save uses `CIRCLE_WORKFLOW_ID`
  so caches stay immutable and `restore_cache` picks the newest `bunpo-timings-main-`
  key.
- **Upfront `bunpo plan`.** Add a single-container `plan` job before `test`
  that restores `.bunpo/timings.json`, runs `bunpo plan --total 4`, and
  persists `.bunpo/plan.json` and `.bunpo/timings.json` to the workspace.
  Then `test` attaches the workspace and runs `bunpo split --plan`.

## Live queue

Store `BUNPO_QUEUE_URL`, `BUNPO_QUEUE_TOKEN`, and `BUNPO_QUEUE_READ_TOKEN` in
a CircleCI Context (restricted from untrusted fork PRs).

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

Then run the queue workers and status job in `.circleci/config.yml`:

```yaml
version: 2.1

commands:
  install_bunpo:
    parameters:
      version:
        type: string
        default: "v0.3.1"
    steps:
      - run:
          name: Install bunpo
          command: |
            set -euo pipefail
            arch=$(uname -m)
            case "$arch" in
              x86_64|amd64) arch=amd64 ;;
              aarch64|arm64) arch=arm64 ;;
              *) echo "unsupported arch: $arch" >&2; exit 1 ;;
            esac
            asset="bunpo-linux-${arch}"
            base="https://github.com/nuggocto/bunpo/releases/download/<< parameters.version >>"
            curl -fsSL "$base/$asset" -o "$asset"
            curl -fsSL "$base/SHA256SUMS" -o SHA256SUMS
            grep "  ${asset}\$" SHA256SUMS | sha256sum -c -
            sudo install -m 0755 "$asset" /usr/local/bin/bunpo
            rm -f "$asset" SHA256SUMS

jobs:
  test:
    docker:
      - image: cimg/python:3.13
    parallelism: 4
    steps:
      - checkout
      - install_bunpo
      - restore_cache:
          keys:
            - bunpo-timings-{{ .Branch }}-{{ .Revision }}
            - bunpo-timings-main-
      - run:
          name: Install dependencies
          command: pip install -r requirements.txt
      - run:
          name: Run tests from the live queue
          command: |
            set -euo pipefail
            find tests \( -name 'test_*.py' -o -name '*_test.py' \) | \
              bunpo --queue "$BUNPO_QUEUE_URL" --build "cc-${CIRCLE_WORKFLOW_ID}" \
                --report junit.xml -- bash run-batch.sh

  bunpo:
    docker:
      - image: cimg/python:3.13
    steps:
      - checkout
      - install_bunpo
      - restore_cache:
          keys:
            - bunpo-timings-{{ .Branch }}-{{ .Revision }}
            - bunpo-timings-main-
      - run:
          name: Check build status and merge timings
          command: |
            set -euo pipefail
            bunpo --queue "$BUNPO_QUEUE_URL" --build "cc-${CIRCLE_WORKFLOW_ID}" --status
            bunpo merge
      - when:
          condition:
            equal: [main, << pipeline.git.branch >>]
          steps:
            - save_cache:
                key: bunpo-timings-main-{{ .Environment.CIRCLE_WORKFLOW_ID }}
                paths:
                  - .bunpo/timings.json

workflows:
  tests:
    jobs:
      - test:
          context: bunpo-queue
      - bunpo:
          context: bunpo-queue
          requires:
            - test
```

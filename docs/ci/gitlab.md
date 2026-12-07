# Bunpō on GitLab CI

GitLab CI sets `GITLAB_CI=true`, `CI_NODE_INDEX` (1-based), `CI_NODE_TOTAL`,
and `CI_PIPELINE_ID` on parallel jobs. Bunpō reads all three automatically and
converts `CI_NODE_INDEX` to 0-based, so you do not need `--index`, `--total`,
or `--run-id` flags.

This guide uses pytest as the example runner. For another test runner, swap
the `find`, test command, and `bunpo record` lines from its guide in
[docs/guides/](../guides/).

## What you need

- A GitLab CI runner image with `bash`, `curl`, and `sha256sum` (Debian-based
  images such as `python:3.13` include all three).
- A runner that supports job caches (to persist `.bunpo/timings.json`) and
  artifacts (to pass `.bunpo/manifest-*.json` and `.bunpo/report-*.json` to
  the final stage).

## Static workflow

Save this as `.gitlab-ci.yml` (adjust the pinned `BUNPO_VERSION` to the
release you want):

```yaml
stages:
  - test
  - bunpo

variables:
  BUNPO_VERSION: "v0.2.1"

.install_bunpo: &install_bunpo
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

test:
  stage: test
  image: python:3.13
  parallel: 4
  cache:
    key: bunpo-timings
    paths:
      - .bunpo/timings.json
    policy: pull
  before_script:
    - *install_bunpo
    - pip install -r requirements.txt
  script:
    - |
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
  artifacts:
    when: always
    expire_in: 1 day
    paths:
      - .bunpo/manifest-*.json
      - .bunpo/report-*.json

bunpo:verify:
  stage: bunpo
  image: python:3.13
  needs:
    - job: test
      artifacts: true
  when: always
  before_script:
    - *install_bunpo
  script:
    - |
      set -euo pipefail
      find tests \( -name 'test_*.py' -o -name '*_test.py' \) | bunpo verify

bunpo:merge:
  stage: bunpo
  image: python:3.13
  needs:
    - job: test
      artifacts: true
    - job: bunpo:verify
      artifacts: false
  rules:
    - if: '$CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH'
  cache:
    key: bunpo-timings
    paths:
      - .bunpo/timings.json
    policy: pull-push
  before_script:
    - *install_bunpo
  script:
    - |
      set -euo pipefail
      bunpo merge
```

## How it works

- **`parallel: 4`** runs four copies of `test` with `CI_NODE_INDEX=1..4` and
  `CI_NODE_TOTAL=4`. `bunpo split` and `bunpo record` detect both values plus
  `CI_PIPELINE_ID` automatically.
- **No `parallel:` is never mistaken for 1 machine.** GitLab sets
  `CI_NODE_TOTAL=1` on non-parallel jobs without `CI_NODE_INDEX`. Bunpō treats
  that as unset and asks you to add `parallel: N` or pass `--index`/`--total`.
- **`bunpo:verify` runs with `when: always`** so GitLab still catches an
  assignment mismatch if a shard fails a test. `artifacts: when: always` on
  `test` keeps the manifests and reports available.
- **Only passing default-branch pipelines push the cache.** `test` uses
  `policy: pull`, and `bunpo:merge` runs only on `$CI_DEFAULT_BRANCH` after
  both `test` and `bunpo:verify` pass. Re-running `bunpo:merge` in the same
  pipeline skips cleanly because `CI_PIPELINE_ID` is already in `merged_runs`.
- **Upfront `bunpo plan`.** If concurrent pipelines on the default branch race
  on the `bunpo-timings` cache, add an earlier `plan` job that restores
  `.bunpo/timings.json`, runs `bunpo plan --total 4`, and passes
  `.bunpo/plan.json` and `.bunpo/timings.json` as artifacts to `test`
  (`bunpo split --plan`) and `bunpo:merge`. (`bunpo plan` ignores
  `CI_NODE_TOTAL`, so pass `--total` or `BUNPO_TOTAL` explicitly.)

## Live queue

Point your GitLab CI/CD variables at a self-hosted queue server
(`BUNPO_QUEUE_URL`, plus masked variables `BUNPO_QUEUE_TOKEN` and
`BUNPO_QUEUE_READ_TOKEN`). Mark both token variables as **Protected** if you
accept merge requests from untrusted forks, or keep static splitting for fork
merge requests.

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

Then run the queue workers and final status job in `.gitlab-ci.yml`:

```yaml
stages:
  - test
  - bunpo

variables:
  BUNPO_VERSION: "v0.2.1"

.install_bunpo: &install_bunpo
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

test:
  stage: test
  image: python:3.13
  parallel: 4
  cache:
    key: bunpo-timings
    paths:
      - .bunpo/timings.json
    policy: pull
  before_script:
    - *install_bunpo
    - pip install -r requirements.txt
  script:
    - |
      set -euo pipefail
      find tests \( -name 'test_*.py' -o -name '*_test.py' \) | \
        bunpo --queue "$BUNPO_QUEUE_URL" --build "gl-${CI_PIPELINE_ID}" \
          --report junit.xml -- bash run-batch.sh

bunpo:status:
  stage: bunpo
  image: python:3.13
  needs:
    - job: test
      artifacts: false
  when: always
  cache:
    key: bunpo-timings
    paths:
      - .bunpo/timings.json
    policy: pull
  before_script:
    - *install_bunpo
  script:
    - |
      set -euo pipefail
      bunpo --queue "$BUNPO_QUEUE_URL" --build "gl-${CI_PIPELINE_ID}" --status
  artifacts:
    when: on_success
    expire_in: 1 day
    paths:
      - .bunpo/report-0.json

bunpo:merge:
  stage: bunpo
  image: python:3.13
  needs:
    - job: bunpo:status
      artifacts: true
  rules:
    - if: '$CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH'
  cache:
    key: bunpo-timings
    paths:
      - .bunpo/timings.json
    policy: pull-push
  before_script:
    - *install_bunpo
  script:
    - |
      set -euo pipefail
      bunpo merge
```

`bunpo:status` runs `when: always` so a preempted `test` machine does not skip
the verdict check. `bunpo:merge` runs only when `bunpo:status` passes on the
default branch.

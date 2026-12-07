# Bunpō on Jenkins

Jenkins sets `JENKINS_URL` and `BUILD_TAG`, which Bunpō detects automatically
as the run ID (spaces inside `BUILD_TAG` are allowed). Jenkins has no built-in
parallel shard index variable, so pass `BUNPO_INDEX` and `BUNPO_TOTAL` from a
declarative `matrix` axis (or explicit `--index` and `--total` flags).

This guide uses pytest as the example runner. For another test runner, swap
the `find`, test command, and `bunpo record` lines from its guide in
[docs/guides/](../guides/).

## What you need

- Jenkins Pipeline with Linux agents that have `bash`, `curl`, and `sha256sum`
  (or `bunpo` preinstalled on your agent image).
- A persistent path or object store for `.bunpo/timings.json` (for example,
  an S3 bucket or a mounted cache directory on the agent). Do not rely on the
  Jenkins workspace alone, because parallel branches and cleaned workspaces
  start empty.

## Static workflow

Save this as `Jenkinsfile`:

```groovy
pipeline {
  agent any

  environment {
    BUNPO_VERSION = 'v0.2.2'
    BUNPO_TOTAL = '4'
    // Optional: path or URL where your Jenkins agents keep timings.json.
    BUNPO_TIMINGS_CACHE = '/var/cache/bunpo/my-repo-timings.json'
  }

  stages {
    stage('Test') {
      matrix {
        axes {
          axis {
            name 'SHARD'
            values '0', '1', '2', '3'
          }
        }
        stages {
          stage('Run shard') {
            environment {
              BUNPO_INDEX = "${env.SHARD}"
            }
            steps {
              sh '''#!/usr/bin/env bash
                set -euo pipefail

                arch=$(uname -m)
                case "$arch" in
                  x86_64|amd64) arch=amd64 ;;
                  aarch64|arm64) arch=arm64 ;;
                  *) echo "unsupported arch: $arch" >&2; exit 1 ;;
                esac
                asset="bunpo-linux-${arch}"
                base="https://github.com/nuggocto/bunpo/releases/download/${BUNPO_VERSION}"
                mkdir -p .bunpo-bin .bunpo
                curl -fsSL "$base/$asset" -o ".bunpo-bin/$asset"
                curl -fsSL "$base/SHA256SUMS" -o .bunpo-bin/SHA256SUMS
                (cd .bunpo-bin && grep "  ${asset}\\$" SHA256SUMS | sha256sum -c -)
                chmod +x ".bunpo-bin/$asset"
                ln -sf "$asset" .bunpo-bin/bunpo
                export PATH="$PWD/.bunpo-bin:$PATH"

                if [ -f "$BUNPO_TIMINGS_CACHE" ]; then
                  cp "$BUNPO_TIMINGS_CACHE" .bunpo/timings.json
                fi

                pip install -r requirements.txt
                find tests \\( -name 'test_*.py' -o -name '*_test.py' \\) | bunpo split > mine.txt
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
              '''
            }
            post {
              always {
                stash name: "bunpo-${env.SHARD}", includes: '.bunpo/manifest-*.json,.bunpo/report-*.json'
              }
            }
          }
        }
      }
    }

    stage('Verify and merge') {
      steps {
        unstash 'bunpo-0'
        unstash 'bunpo-1'
        unstash 'bunpo-2'
        unstash 'bunpo-3'
        sh '''#!/usr/bin/env bash
          set -euo pipefail

          arch=$(uname -m)
          case "$arch" in
            x86_64|amd64) arch=amd64 ;;
            aarch64|arm64) arch=arm64 ;;
            *) echo "unsupported arch: $arch" >&2; exit 1 ;;
          esac
          asset="bunpo-linux-${arch}"
          base="https://github.com/nuggocto/bunpo/releases/download/${BUNPO_VERSION}"
          mkdir -p .bunpo-bin .bunpo
          curl -fsSL "$base/$asset" -o ".bunpo-bin/$asset"
          curl -fsSL "$base/SHA256SUMS" -o .bunpo-bin/SHA256SUMS
          (cd .bunpo-bin && grep "  ${asset}\\$" SHA256SUMS | sha256sum -c -)
          chmod +x ".bunpo-bin/$asset"
          ln -sf "$asset" .bunpo-bin/bunpo
          export PATH="$PWD/.bunpo-bin:$PATH"

          if [ -f "$BUNPO_TIMINGS_CACHE" ]; then
            cp "$BUNPO_TIMINGS_CACHE" .bunpo/timings.json
          fi

          find tests \\( -name 'test_*.py' -o -name '*_test.py' \\) | bunpo verify
          bunpo merge

          if [ "${BRANCH_NAME:-}" = "main" ]; then
            mkdir -p "$(dirname "$BUNPO_TIMINGS_CACHE")"
            tmp="${BUNPO_TIMINGS_CACHE}.tmp.$$"
            cp .bunpo/timings.json "$tmp"
            mv -f "$tmp" "$BUNPO_TIMINGS_CACHE"
          fi
        '''
      }
    }
  }
}
```

## How it works

- **`matrix` with `axis { name 'SHARD' }`** sets `BUNPO_INDEX` per branch
  while the top-level `BUNPO_TOTAL` is shared across every stage. `bunpo
  split` and `bunpo record` also pick up `BUILD_TAG` as the run ID
  automatically.
- **`stash` / `unstash`** moves each shard's `.bunpo/manifest-*.json` and
  `.bunpo/report-*.json` into the final `Verify and merge` stage without
  sharing a mutable workspace across parallel agents.
- **Only passing `main` builds update the timings cache.** The `Verify and
  merge` stage runs only after every matrix shard succeeds, and writes to
  `BUNPO_TIMINGS_CACHE` via a temporary file rename on `main`. On multi-agent
  controllers without a shared filesystem, swap the `cp` lines for `aws s3 cp`
  or your artifact store.
- **Clean reused workspaces.** If your agents reuse workspaces across builds,
  run `rm -rf .bunpo` at the start of the `Verify and merge` stage before
  `unstash` so leftover files from an interrupted run cannot linger.

## Live queue

Store `BUNPO_QUEUE_URL`, `BUNPO_QUEUE_TOKEN`, and `BUNPO_QUEUE_READ_TOKEN` as
Jenkins credentials. Keep write and read tokens out of untrusted pull-request
builds.

Jenkins' `BUILD_TAG` can include spaces or slashes. Those characters work in
`run_id`, so Bunpō still reads `BUILD_TAG` automatically for `bunpo merge`,
but `--build` accepts only `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`. Pass a clean
build ID such as `jenkins-${BUILD_NUMBER}` to `--build`.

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

Then run the queue workers and final status stage in `Jenkinsfile`:

```groovy
pipeline {
  agent any

  environment {
    BUNPO_TOTAL = '4'
    BUNPO_QUEUE_URL = credentials('bunpo-queue-url')
    BUNPO_TIMINGS_CACHE = '/var/cache/bunpo/my-repo-timings.json'
  }

  stages {
    stage('Test') {
      matrix {
        axes {
          axis {
            name 'SHARD'
            values '0', '1', '2', '3'
          }
        }
        stages {
          stage('Run queue worker') {
            environment {
              BUNPO_INDEX = "${env.SHARD}"
              BUNPO_QUEUE_TOKEN = credentials('bunpo-queue-token')
            }
            steps {
              sh '''#!/usr/bin/env bash
                set -euo pipefail
                mkdir -p .bunpo
                if [ -f "$BUNPO_TIMINGS_CACHE" ]; then
                  cp "$BUNPO_TIMINGS_CACHE" .bunpo/timings.json
                fi
                pip install -r requirements.txt
                find tests \\( -name 'test_*.py' -o -name '*_test.py' \\) | \
                  bunpo --queue "$BUNPO_QUEUE_URL" --build "jenkins-${BUILD_NUMBER}" \
                    --report junit.xml -- bash run-batch.sh
              '''
            }
          }
        }
      }
    }

    stage('Queue status and merge') {
      environment {
        BUNPO_QUEUE_READ_TOKEN = credentials('bunpo-queue-read-token')
      }
      steps {
        sh '''#!/usr/bin/env bash
          set -euo pipefail
          rm -rf .bunpo
          mkdir -p .bunpo
          if [ -f "$BUNPO_TIMINGS_CACHE" ]; then
            cp "$BUNPO_TIMINGS_CACHE" .bunpo/timings.json
          fi

          bunpo --queue "$BUNPO_QUEUE_URL" --build "jenkins-${BUILD_NUMBER}" --status
          bunpo merge

          if [ "${BRANCH_NAME:-}" = "main" ]; then
            mkdir -p "$(dirname "$BUNPO_TIMINGS_CACHE")"
            tmp="${BUNPO_TIMINGS_CACHE}.tmp.$$"
            cp .bunpo/timings.json "$tmp"
            mv -f "$tmp" "$BUNPO_TIMINGS_CACHE"
          fi
        '''
      }
    }
  }
}
```

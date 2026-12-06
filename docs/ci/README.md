# Bunpō on CI platforms

Bunpō is a standalone binary with no GitHub Actions dependency. Every runner
guide in [docs/guides/](../guides/) shows a complete GitHub Actions workflow.
The guides here show how to wire up parallel jobs, `.bunpo/` artifacts,
`timings.json` caching, and the live queue on other CI systems:

| CI system | Index and total detection | Run ID detection | Guide |
| --- | --- | --- | --- |
| GitHub Actions | `BUNPO_INDEX` / `BUNPO_TOTAL` or flags | `GITHUB_RUN_ID` | [docs/guides/](../guides/) |
| GitLab CI | Automatic (`CI_NODE_INDEX`, `CI_NODE_TOTAL`) | `CI_PIPELINE_ID` | [gitlab.md](gitlab.md) |
| Buildkite | Automatic (`BUILDKITE_PARALLEL_JOB`, `BUILDKITE_PARALLEL_JOB_COUNT`) | `BUILDKITE_BUILD_ID` | [buildkite.md](buildkite.md) |
| CircleCI | Automatic (`CIRCLE_NODE_INDEX`, `CIRCLE_NODE_TOTAL`) | `CIRCLE_WORKFLOW_ID` | [circleci.md](circleci.md) |
| Forgejo and Gitea Actions | `BUNPO_INDEX` / `BUNPO_TOTAL` or flags | `FORGEJO_RUN_ID` or `GITHUB_RUN_ID` | [forgejo.md](forgejo.md) |
| Woodpecker CI | `BUNPO_INDEX` / `BUNPO_TOTAL` or flags | `CI_PIPELINE_NUMBER` | [woodpecker.md](woodpecker.md) |
| Jenkins | `BUNPO_INDEX` / `BUNPO_TOTAL` or flags | `BUILD_TAG` | [jenkins.md](jenkins.md) |

Each guide uses pytest as the example test runner so the CI wiring stays easy
to compare. To use Jest, Vitest, RSpec, Playwright, Go, or any other runner,
swap the file-discovery, test-run, and `bunpo record` lines from that runner's
guide in [docs/guides/](../guides/).

See [docs/cli.md](../cli.md#ci-provider-detection-index-total-and-run-id) for
the full environment variable precedence rules and edge cases.

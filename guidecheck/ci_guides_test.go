//go:build unix

package main

import (
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nuggocto/bunpo/internal/queue"
	"github.com/nuggocto/bunpo/internal/queueapi"
	"github.com/nuggocto/bunpo/internal/timing"
)

type ciGuideScripts struct {
	allRaw            []string
	machineScript     string
	verifyScript      string
	mergeScript       string
	batchScript       string
	queueWorkerScript string
	queueStatusScript string
	queueMergeScript  string
}

func extractFencedBlocks(md, lang string) []string {
	var blocks []string
	fence := "```" + lang + "\n"
	rest := md
	for {
		idx := strings.Index(rest, fence)
		if idx < 0 {
			break
		}

		rest = rest[idx+len(fence):]
		end := strings.Index(rest, "\n```")
		if end < 0 {
			break
		}

		blocks = append(blocks, rest[:end])
		rest = rest[end+4:]
	}

	return blocks
}

// extractYAMLScripts returns all literal block scripts starting with
// "set -euo pipefail" from a YAML workflow document, dedented cleanly.
func extractYAMLScripts(yamlText string) []string {
	lines := strings.Split(yamlText, "\n")
	var scripts []string
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimLeft(lines[i], " ")
		if trimmed != "set -euo pipefail" {
			continue
		}

		indent := len(lines[i]) - len(trimmed)
		var buf []string
		for i < len(lines) {
			line := lines[i]
			if strings.TrimSpace(line) == "" {
				buf = append(buf, "")
				i++
				continue
			}

			curIndent := len(line) - len(strings.TrimLeft(line, " "))
			if curIndent < indent {
				i--
				break
			}

			buf = append(buf, line[indent:])
			i++
		}

		scripts = append(scripts, strings.TrimSpace(strings.Join(buf, "\n"))+"\n")
	}

	return scripts
}

// extractGroovyScripts extracts sh ”'#!/usr/bin/env bash ... ”' blocks from a
// Jenkinsfile and applies Groovy triple-single-quoted string unescaping.
func extractGroovyScripts(groovyText string) []string {
	var scripts []string
	const marker = "sh '''"
	rest := groovyText
	for {
		idx := strings.Index(rest, marker)
		if idx < 0 {
			break
		}

		rest = rest[idx+len(marker):]
		end := strings.Index(rest, "'''")
		if end < 0 {
			break
		}

		raw := rest[:end]
		rest = rest[end+3:]
		// Groovy '''...''' unescapes \<newline> (line continuation) and \\ -> \.
		raw = strings.ReplaceAll(raw, "\\\n", "")
		raw = strings.ReplaceAll(raw, `\\`, `\`)
		scripts = append(scripts, strings.TrimSpace(raw)+"\n")
	}

	return scripts
}

func readCIGuide(path string, isGroovy bool) (ciGuideScripts, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ciGuideScripts{}, err
	}

	staticPart, queuePart, ok := strings.Cut(string(data), "\n## Live queue\n")
	if !ok {
		return ciGuideScripts{}, fmt.Errorf("%s missing '## Live queue' section", path)
	}

	extract := func(section string) []string {
		if isGroovy {
			var out []string
			for _, b := range extractFencedBlocks(section, "groovy") {
				out = append(out, extractGroovyScripts(b)...)
			}

			return out
		}

		var out []string
		for _, b := range extractFencedBlocks(section, "yaml") {
			out = append(out, extractYAMLScripts(b)...)
		}

		return out
	}

	var out ciGuideScripts
	staticScripts := extract(staticPart)
	out.allRaw = append(out.allRaw, staticScripts...)
	for _, s := range staticScripts {
		if strings.Contains(s, "bunpo split") && strings.Contains(s, "bunpo record") {
			out.machineScript = s
		}

		if strings.Contains(s, "bunpo verify") {
			out.verifyScript = s
		}

		if strings.Contains(s, "bunpo merge") {
			out.mergeScript = s
		}
	}

	bashBlocks := extractFencedBlocks(queuePart, "bash")
	if len(bashBlocks) > 0 {
		out.batchScript = bashBlocks[0] + "\n"
		out.allRaw = append(out.allRaw, out.batchScript)
	}

	queueScripts := extract(queuePart)
	out.allRaw = append(out.allRaw, queueScripts...)
	for _, s := range queueScripts {
		if strings.Contains(s, "bunpo --queue") && strings.Contains(s, "--report") {
			out.queueWorkerScript = s
		}

		if strings.Contains(s, "bunpo --queue") && strings.Contains(s, "--status") {
			out.queueStatusScript = s
		}

		if strings.Contains(s, "bunpo merge") {
			out.queueMergeScript = s
		}
	}

	return out, nil
}

// stripInstallBlock removes the inline GitHub Release download/checksum block
// when a CI script bundles installation with test commands, so tests run the
// freshly built local bunpo binary without network access.
func stripInstallBlock(script string) string {
	lines := strings.Split(script, "\n")
	var out []string
	skipping := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if !skipping && strings.HasPrefix(trim, "arch=$(uname -m)") {
			skipping = true
			continue
		}

		if skipping {
			if trim == "" {
				skipping = false
			}

			continue
		}

		// Also skip any "rm -rf .bunpo" that assumes a fresh unstash step in Jenkins.
		if trim == "rm -rf .bunpo" {
			continue
		}

		out = append(out, line)
	}

	return strings.Join(out, "\n")
}

// TestCIGuidesEndToEnd parses every CI workflow guide in docs/ci/, checks bash
// syntax on every embedded script, and runs both the static workflow and the
// live-queue workflow end to end against the real bunpo binary using each CI
// provider's real environment variables.
func TestCIGuidesEndToEnd(t *testing.T) {
	binDir := t.TempDir()
	bunpoBin := filepath.Join(binDir, "bunpo")
	build := exec.Command("go", "build", "-o", bunpoBin, "../cmd/bunpo")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build bunpo: %v\n%s", err, out)
	}

	// Fake pytest that writes valid xunit1 JUnit XML for every test file passed after "--".
	fakePytest := `#!/usr/bin/env bash
set -euo pipefail
xml=""
files=()
after=0
for arg in "$@"; do
  if [ "$after" -eq 1 ]; then
    files+=("$arg")
  elif [ "$arg" = "--" ]; then
    after=1
  elif [[ "$arg" == --junitxml=* ]]; then
    xml="${arg#--junitxml=}"
  fi
done
{
  echo '<testsuite name="pytest">'
  for f in "${files[@]}"; do
    printf '  <testcase classname="suite" name="test_ok" file="%s" time="0.125"/>\n' "$f"
  done
  echo '</testsuite>'
} > "$xml"
`
	writeExec := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExec("pytest", fakePytest)
	writeExec("pip", "#!/usr/bin/env bash\nexit 0\n")
	writeExec("aws", "#!/usr/bin/env bash\nexit 0\n")
	writeExec("buildkite-agent", "#!/usr/bin/env bash\nif [ \"${1:-}\" = \"step\" ]; then echo passed; fi\nexit 0\n")

	type ciCase struct {
		name      string
		file      string
		isGroovy  bool
		wantRunID string
		shardEnv  func(idx, total int) map[string]string
		finalEnv  func() map[string]string
	}

	cases := []ciCase{
		{
			name:      "gitlab",
			file:      "gitlab.md",
			wantRunID: "gl-4201",
			shardEnv: func(idx, total int) map[string]string {
				return map[string]string{
					"GITLAB_CI":         "true",
					"CI_NODE_INDEX":     fmt.Sprint(idx + 1), // 1-based on GitLab
					"CI_NODE_TOTAL":     fmt.Sprint(total),
					"CI_PIPELINE_ID":    "gl-4201",
					"CI_COMMIT_BRANCH":  "main",
					"CI_DEFAULT_BRANCH": "main",
				}
			},
			finalEnv: func() map[string]string {
				return map[string]string{
					"GITLAB_CI":         "true",
					"CI_NODE_TOTAL":     "1",
					"CI_PIPELINE_ID":    "gl-4201",
					"CI_COMMIT_BRANCH":  "main",
					"CI_DEFAULT_BRANCH": "main",
				}
			},
		},
		{
			name:      "buildkite",
			file:      "buildkite.md",
			wantRunID: "bk-9001",
			shardEnv: func(idx, total int) map[string]string {
				return map[string]string{
					"BUILDKITE":                         "true",
					"BUILDKITE_PARALLEL_JOB":            fmt.Sprint(idx),
					"BUILDKITE_PARALLEL_JOB_COUNT":      fmt.Sprint(total),
					"BUILDKITE_BUILD_ID":                "bk-9001",
					"BUILDKITE_BRANCH":                  "main",
					"BUILDKITE_PIPELINE_DEFAULT_BRANCH": "main",
				}
			},
			finalEnv: func() map[string]string {
				return map[string]string{
					"BUILDKITE":                         "true",
					"BUILDKITE_BUILD_ID":                "bk-9001",
					"BUILDKITE_BRANCH":                  "main",
					"BUILDKITE_PIPELINE_DEFAULT_BRANCH": "main",
				}
			},
		},
		{
			name:      "circleci",
			file:      "circleci.md",
			wantRunID: "cc-777",
			shardEnv: func(idx, total int) map[string]string {
				return map[string]string{
					"CIRCLECI":           "true",
					"CIRCLE_NODE_INDEX":  fmt.Sprint(idx),
					"CIRCLE_NODE_TOTAL":  fmt.Sprint(total),
					"CIRCLE_WORKFLOW_ID": "cc-777",
				}
			},
			finalEnv: func() map[string]string {
				return map[string]string{
					"CIRCLECI":           "true",
					"CIRCLE_WORKFLOW_ID": "cc-777",
				}
			},
		},
		{
			name:      "forgejo",
			file:      "forgejo.md",
			wantRunID: "fg-303",
			shardEnv: func(idx, total int) map[string]string {
				return map[string]string{
					"FORGEJO_ACTIONS":    "true",
					"GITHUB_ACTIONS":     "true",
					"FORGEJO_RUN_ID":     "fg-303",
					"GITHUB_RUN_ID":      "gh-compat-303",
					"GITHUB_RUN_ATTEMPT": "1",
					"BUNPO_INDEX":        fmt.Sprint(idx),
					"BUNPO_TOTAL":        fmt.Sprint(total),
				}
			},
			finalEnv: func() map[string]string {
				return map[string]string{
					"FORGEJO_ACTIONS":    "true",
					"GITHUB_ACTIONS":     "true",
					"FORGEJO_RUN_ID":     "fg-303",
					"GITHUB_RUN_ID":      "gh-compat-303",
					"GITHUB_RUN_ATTEMPT": "1",
				}
			},
		},
		{
			name:      "gitea",
			file:      "forgejo.md",
			wantRunID: "gt-404",
			shardEnv: func(idx, total int) map[string]string {
				return map[string]string{
					"GITEA_ACTIONS":      "true",
					"GITHUB_ACTIONS":     "true",
					"GITHUB_RUN_ID":      "gt-404",
					"GITHUB_RUN_ATTEMPT": "1",
					"BUNPO_INDEX":        fmt.Sprint(idx),
					"BUNPO_TOTAL":        fmt.Sprint(total),
				}
			},
			finalEnv: func() map[string]string {
				return map[string]string{
					"GITEA_ACTIONS":      "true",
					"GITHUB_ACTIONS":     "true",
					"GITHUB_RUN_ID":      "gt-404",
					"GITHUB_RUN_ATTEMPT": "1",
				}
			},
		},
		{
			name:      "woodpecker",
			file:      "woodpecker.md",
			wantRunID: "58",
			shardEnv: func(idx, total int) map[string]string {
				return map[string]string{
					"CI":                     "woodpecker",
					"CI_PIPELINE_NUMBER":     "58",
					"CI_PIPELINE_EVENT":      "push",
					"CI_COMMIT_BRANCH":       "main",
					"CI_REPO_DEFAULT_BRANCH": "main",
					"CI_PIPELINE_STATUS":     "success",
					"BUNPO_INDEX":            fmt.Sprint(idx),
					"BUNPO_TOTAL":            fmt.Sprint(total),
				}
			},
			finalEnv: func() map[string]string {
				return map[string]string{
					"CI":                     "woodpecker",
					"CI_PIPELINE_NUMBER":     "58",
					"CI_PIPELINE_EVENT":      "push",
					"CI_COMMIT_BRANCH":       "main",
					"CI_REPO_DEFAULT_BRANCH": "main",
					"CI_PIPELINE_STATUS":     "success",
					"BUNPO_STORE_PREFIX":     "s3://example-bucket/bunpo",
				}
			},
		},
		{
			name:      "jenkins",
			file:      "jenkins.md",
			isGroovy:  true,
			wantRunID: "jenkins-my app-main-19",
			shardEnv: func(idx, total int) map[string]string {
				return map[string]string{
					"JENKINS_URL":         "https://ci.example.com/",
					"BUILD_TAG":           "jenkins-my app-main-19",
					"BUILD_NUMBER":        "19",
					"BRANCH_NAME":         "main",
					"BUNPO_INDEX":         fmt.Sprint(idx),
					"BUNPO_TOTAL":         fmt.Sprint(total),
					"BUNPO_TIMINGS_CACHE": filepath.Join(t.TempDir(), "timings.json"),
				}
			},
			finalEnv: func() map[string]string {
				return map[string]string{
					"JENKINS_URL":         "https://ci.example.com/",
					"BUILD_TAG":           "jenkins-my app-main-19",
					"BUILD_NUMBER":        "19",
					"BRANCH_NAME":         "main",
					"BUNPO_TIMINGS_CACHE": filepath.Join(t.TempDir(), "timings.json"),
				}
			},
		},
	}

	makeRepo := func(t *testing.T, batchScript string) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "tests"), 0o755); err != nil {
			t.Fatal(err)
		}

		for _, f := range []string{"test_a.py", "test_b.py", "test_c.py", "test_d.py"} {
			if err := os.WriteFile(filepath.Join(dir, "tests", f), []byte("def test_ok(): pass\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		if batchScript != "" {
			if err := os.WriteFile(filepath.Join(dir, "run-batch.sh"), []byte(batchScript), 0o755); err != nil {
				t.Fatal(err)
			}
		}

		return dir
	}

	runBash := func(dir, script string, envMap map[string]string) (string, error) {
		cmd := exec.Command("bash")
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(script)
		// Clean environment: keep only PATH (with fake tools + local bunpo) and HOME/TMPDIR.
		env := []string{
			"PATH=" + binDir + ":" + os.Getenv("PATH"),
			"HOME=" + dir,
			"TMPDIR=" + os.TempDir(),
		}
		for k, v := range envMap {
			env = append(env, k+"="+v)
		}

		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join("..", "docs", "ci", tc.file)
			g, err := readCIGuide(path, tc.isGroovy)
			if err != nil {
				t.Fatalf("readCIGuide: %v", err)
			}

			if g.machineScript == "" || g.verifyScript == "" || g.mergeScript == "" {
				t.Fatalf("missing static scripts: machine=%t verify=%t merge=%t",
					g.machineScript != "", g.verifyScript != "", g.mergeScript != "")
			}

			if g.batchScript == "" || g.queueWorkerScript == "" || g.queueStatusScript == "" || g.queueMergeScript == "" {
				t.Fatalf("missing queue scripts: batch=%t worker=%t status=%t merge=%t",
					g.batchScript != "", g.queueWorkerScript != "", g.queueStatusScript != "", g.queueMergeScript != "")
			}

			// 1. Check bash syntax on every raw embedded script (including install blocks).
			for i, raw := range g.allRaw {
				cmd := exec.Command("bash", "-n")
				cmd.Stdin = strings.NewReader(raw)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("script %d bash -n failed: %v\n%s\n---\n%s", i, err, out, raw)
				}
			}

			// 2. End-to-end static workflow across 2 shards + verify + merge.
			finalRepo := makeRepo(t, "")
			if err := os.MkdirAll(filepath.Join(finalRepo, ".bunpo"), 0o755); err != nil {
				t.Fatal(err)
			}

			if tc.name == "forgejo" || tc.name == "gitea" {
				if err := os.MkdirAll(filepath.Join(finalRepo, ".bunpo-artifacts"), 0o755); err != nil {
					t.Fatal(err)
				}
			}

			for idx := range 2 {
				shardDir := makeRepo(t, "")
				out, err := runBash(shardDir, stripInstallBlock(g.machineScript), tc.shardEnv(idx, 2))
				if err != nil {
					t.Fatalf("static shard %d failed: %v\n%s", idx, err, out)
				}

				for _, name := range []string{fmt.Sprintf("manifest-%d.json", idx), fmt.Sprintf("report-%d.json", idx)} {
					data, err := os.ReadFile(filepath.Join(shardDir, ".bunpo", name))
					if err != nil {
						t.Fatalf("shard %d missing .bunpo/%s: %v", idx, name, err)
					}

					dst := filepath.Join(finalRepo, ".bunpo", name)
					if tc.name == "forgejo" || tc.name == "gitea" {
						// Forgejo/Gitea download-artifact extracts each shard into a subdirectory.
						sub := filepath.Join(finalRepo, ".bunpo-artifacts", fmt.Sprintf("bunpo-%d", idx))
						if err := os.MkdirAll(sub, 0o755); err != nil {
							t.Fatal(err)
						}

						dst = filepath.Join(sub, name)
					}

					if err := os.WriteFile(dst, data, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}

			if out, err := runBash(finalRepo, stripInstallBlock(g.verifyScript), tc.finalEnv()); err != nil {
				t.Fatalf("static verify failed: %v\n%s", err, out)
			}

			if g.mergeScript != g.verifyScript {
				if out, err := runBash(finalRepo, stripInstallBlock(g.mergeScript), tc.finalEnv()); err != nil {
					t.Fatalf("static merge failed: %v\n%s", err, out)
				}
			}

			timingsData, err := os.ReadFile(filepath.Join(finalRepo, ".bunpo", "timings.json"))
			if err != nil {
				t.Fatalf("missing merged timings.json: %v", err)
			}

			tf, err := timing.Decode(timingsData)
			if err != nil {
				t.Fatalf("decode timings.json: %v", err)
			}

			if tf.Run != 1 || len(tf.Tests) != 4 || !slices.Equal(tf.MergedRuns, []string{tc.wantRunID}) {
				t.Fatalf("static timings = (run=%d, tests=%d, merged_runs=%v); want run=1, tests=4, merged_runs=[%q]",
					tf.Run, len(tf.Tests), tf.MergedRuns, tc.wantRunID)
			}

			// 3. End-to-end live-queue workflow across 2 concurrent workers + status + merge.
			const (
				writeTok = "ci-guide-write-token-0123456789abcdef"
				readTok  = "ci-guide-read-token-fedcba9876543210"
			)
			lim := queue.DefaultLimits()
			lim.MinLeaseTTLMS = 100
			h, err := queueapi.NewHandler(queueapi.HandlerConfig{
				WriteToken: writeTok,
				ReadToken:  readTok,
				Limits:     lim,
			})
			if err != nil {
				t.Fatal(err)
			}

			srv := httptest.NewServer(h)
			defer srv.Close()

			var wg sync.WaitGroup
			workerErrs := make([]error, 2)
			workerOuts := make([]string, 2)
			for idx := range 2 {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					wDir := makeRepo(t, g.batchScript)
					env := tc.shardEnv(idx, 2)
					env["BUNPO_QUEUE_URL"] = srv.URL
					env["BUNPO_QUEUE_TOKEN"] = writeTok
					workerOuts[idx], workerErrs[idx] = runBash(wDir, stripInstallBlock(g.queueWorkerScript), env)
				}(idx)
			}
			wg.Wait()

			for idx := range 2 {
				if workerErrs[idx] != nil {
					t.Fatalf("queue worker %d failed: %v\n%s", idx, workerErrs[idx], workerOuts[idx])
				}
			}

			statusRepo := makeRepo(t, "")
			stEnv := tc.finalEnv()
			stEnv["BUNPO_QUEUE_URL"] = srv.URL
			stEnv["BUNPO_QUEUE_READ_TOKEN"] = readTok
			if out, err := runBash(statusRepo, stripInstallBlock(g.queueStatusScript), stEnv); err != nil {
				t.Fatalf("queue status failed: %v\n%s", err, out)
			}

			if g.queueMergeScript != g.queueStatusScript {
				if out, err := runBash(statusRepo, stripInstallBlock(g.queueMergeScript), stEnv); err != nil {
					t.Fatalf("queue merge failed: %v\n%s", err, out)
				}
			}

			qTimingsData, err := os.ReadFile(filepath.Join(statusRepo, ".bunpo", "timings.json"))
			if err != nil {
				t.Fatalf("missing queue merged timings.json: %v", err)
			}

			qtf, err := timing.Decode(qTimingsData)
			if err != nil {
				t.Fatalf("decode queue timings.json: %v", err)
			}

			if qtf.Run != 1 || len(qtf.Tests) != 4 || !slices.Equal(qtf.MergedRuns, []string{tc.wantRunID}) {
				t.Fatalf("queue timings = (run=%d, tests=%d, merged_runs=%v); want run=1, tests=4, merged_runs=[%q]",
					qtf.Run, len(qtf.Tests), qtf.MergedRuns, tc.wantRunID)
			}
		})
	}
}

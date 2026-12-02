package main

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nuggocto/bunpo/internal/queue"
	"github.com/nuggocto/bunpo/internal/queueapi"
)

func mapEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func bunpoEnv(t *testing.T, env map[string]string, stdin string, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer
	code := run(args, strings.NewReader(stdin), &stdout, &stderr, mapEnv(env))
	return code, stdout.String(), stderr.String()
}

func TestCISplitPrecedenceAndStdout(t *testing.T) {
	// Compare stdout byte-for-byte with explicit flags so CI detection never touches stdout.
	refDir := t.TempDir()
	refStdout, _ := mustBunpo(t, suite, "split", "--dir", refDir, "--index", "1", "--total", "3")

	tests := []struct {
		name         string
		env          map[string]string
		args         []string
		wantStdout   string
		wantStderrIn []string
	}{
		{
			name: "GitLab CI converts 1-based index and folds source into stderr",
			env: map[string]string{
				"GITLAB_CI":     "true",
				"CI_NODE_INDEX": "2",
				"CI_NODE_TOTAL": "3",
			},
			wantStdout:   refStdout,
			wantStderrIn: []string{"machine 1 of 3 (from GitLab CI, CI_NODE_INDEX=2) gets"},
		},
		{
			name: "Buildkite parallel step",
			env: map[string]string{
				"BUILDKITE":                    "true",
				"BUILDKITE_PARALLEL_JOB":       "1",
				"BUILDKITE_PARALLEL_JOB_COUNT": "3",
			},
			wantStdout:   refStdout,
			wantStderrIn: []string{"machine 1 of 3 (from Buildkite) gets"},
		},
		{
			name: "CircleCI parallel job",
			env: map[string]string{
				"CIRCLECI":          "true",
				"CIRCLE_NODE_INDEX": "1",
				"CIRCLE_NODE_TOTAL": "3",
			},
			wantStdout:   refStdout,
			wantStderrIn: []string{"machine 1 of 3 (from CircleCI) gets"},
		},
		{
			name: "BUNPO_INDEX and BUNPO_TOTAL override provider",
			env: map[string]string{
				"GITLAB_CI":     "true",
				"CI_NODE_INDEX": "1",
				"CI_NODE_TOTAL": "4",
				"BUNPO_INDEX":   "1",
				"BUNPO_TOTAL":   "3",
			},
			wantStdout:   refStdout,
			wantStderrIn: []string{"machine 1 of 3 (from BUNPO_INDEX, BUNPO_TOTAL) gets"},
		},
		{
			name: "explicit flags override BUNPO_* and two conflicting providers",
			env: map[string]string{
				"GITLAB_CI":         "true",
				"CI_NODE_INDEX":     "1",
				"CI_NODE_TOTAL":     "4",
				"CIRCLECI":          "true",
				"CIRCLE_NODE_INDEX": "0",
				"CIRCLE_NODE_TOTAL": "2",
				"BUNPO_INDEX":       "0",
				"BUNPO_TOTAL":       "4",
			},
			args:       []string{"--index", "1", "--total", "3"},
			wantStdout: refStdout,
		},
		{
			name: "BUNPO_INDEX with provider total",
			env: map[string]string{
				"GITLAB_CI":     "true",
				"CI_NODE_INDEX": "1",
				"CI_NODE_TOTAL": "3",
				"BUNPO_INDEX":   "1",
			},
			wantStdout:   refStdout,
			wantStderrIn: []string{"machine 1 of 3 (index from BUNPO_INDEX, total from GitLab CI) gets"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			args := append([]string{"split", "--dir", dir}, tc.args...)
			code, stdout, stderr := bunpoEnv(t, tc.env, suite, args...)
			if code != 0 {
				t.Fatalf("code = %d; want 0\nstderr:\n%s", code, stderr)
			}
			if stdout != tc.wantStdout {
				t.Fatalf("stdout = %q; want %q", stdout, tc.wantStdout)
			}
			for _, sub := range tc.wantStderrIn {
				if !strings.Contains(stderr, sub) {
					t.Fatalf("stderr missing %q:\n%s", sub, stderr)
				}
			}
			if len(tc.wantStderrIn) == 0 && strings.Contains(stderr, "(from ") {
				t.Fatalf("flag-only run unexpectedly printed env source:\n%s", stderr)
			}
		})
	}
}

func TestCISplitErrorsAndPlanCheck(t *testing.T) {
	t.Run("explicit bad flag does not fall back to env", func(t *testing.T) {
		env := map[string]string{"BUNPO_INDEX": "0", "BUNPO_TOTAL": "2"}
		for _, bad := range [][]string{
			{"split", "--dir", t.TempDir(), "--index", "-1"},
			{"split", "--dir", t.TempDir(), "--total", "0"},
		} {
			code, _, stderr := bunpoEnv(t, env, suite, bad...)
			if code != 2 {
				t.Fatalf("%v: code = %d; want 2\n%s", bad, code, stderr)
			}
		}
	})

	t.Run("provider total vs explicit flag total mismatch", func(t *testing.T) {
		env := map[string]string{
			"GITLAB_CI":     "true",
			"CI_NODE_INDEX": "1",
			"CI_NODE_TOTAL": "4",
		}
		code, _, stderr := bunpoEnv(t, env, suite, "split", "--dir", t.TempDir(), "--total", "3")
		if code != 2 {
			t.Fatalf("code = %d; want 2\n%s", code, stderr)
		}
		for _, sub := range []string{"GitLab CI", "CI_NODE_TOTAL=4", "--total is 3"} {
			if !strings.Contains(stderr, sub) {
				t.Fatalf("stderr missing %q:\n%s", sub, stderr)
			}
		}
	})

	t.Run("provider total vs BUNPO_TOTAL mismatch", func(t *testing.T) {
		env := map[string]string{
			"GITLAB_CI":     "true",
			"CI_NODE_INDEX": "1",
			"CI_NODE_TOTAL": "4",
			"BUNPO_TOTAL":   "3",
		}
		code, _, stderr := bunpoEnv(t, env, suite, "split", "--dir", t.TempDir())
		if code != 2 {
			t.Fatalf("code = %d; want 2\n%s", code, stderr)
		}
		for _, sub := range []string{"GitLab CI", "CI_NODE_TOTAL=4", "BUNPO_TOTAL=3"} {
			if !strings.Contains(stderr, sub) {
				t.Fatalf("stderr missing %q:\n%s", sub, stderr)
			}
		}
	})

	t.Run("split --plan checks env total against plan.json and names source", func(t *testing.T) {
		dir := t.TempDir()
		mustBunpo(t, suite, "plan", "--dir", dir, "--total", "4")

		// Matching GitLab total succeeds.
		code, stdout, stderr := bunpoEnv(t, map[string]string{
			"GITLAB_CI":     "true",
			"CI_NODE_INDEX": "2",
			"CI_NODE_TOTAL": "4",
		}, "", "split", "--dir", dir, "--plan")
		if code != 0 || stdout == "" || !strings.Contains(stderr, "machine 1 of 4 (from GitLab CI, CI_NODE_INDEX=2) gets") {
			t.Fatalf("matching split --plan: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}

		// Mismatched GitLab total fails naming CI_NODE_TOTAL=6 from GitLab CI.
		code, _, stderr = bunpoEnv(t, map[string]string{
			"GITLAB_CI":     "true",
			"CI_NODE_INDEX": "1",
			"CI_NODE_TOTAL": "6",
		}, "", "split", "--dir", dir, "--plan")
		if code != 2 {
			t.Fatalf("code = %d; want 2\n%s", code, stderr)
		}
		for _, sub := range []string{"CI_NODE_TOTAL=6", "GitLab CI", "plan.json splits for 4 machines"} {
			if !strings.Contains(stderr, sub) {
				t.Fatalf("stderr missing %q:\n%s", sub, stderr)
			}
		}

		// Mismatched BUNPO_TOTAL names BUNPO_TOTAL=5.
		code, _, stderr = bunpoEnv(t, map[string]string{
			"BUNPO_INDEX": "0",
			"BUNPO_TOTAL": "5",
		}, "", "split", "--dir", dir, "--plan")
		if code != 2 || !strings.Contains(stderr, "BUNPO_TOTAL=5") || !strings.Contains(stderr, "plan.json splits for 4 machines") {
			t.Fatalf("BUNPO_TOTAL plan mismatch: code=%d stderr=%q", code, stderr)
		}

		// Out-of-range BUNPO_INDEX without BUNPO_TOTAL names BUNPO_INDEX=4.
		code, _, stderr = bunpoEnv(t, map[string]string{
			"BUNPO_INDEX": "4",
		}, "", "split", "--dir", dir, "--plan")
		if code != 2 || !strings.Contains(stderr, "BUNPO_INDEX=4") || !strings.Contains(stderr, "plan.json has machines 0 to 3") {
			t.Fatalf("BUNPO_INDEX out-of-range plan mismatch: code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("two value-providing providers without override fail naming both", func(t *testing.T) {
		code, _, stderr := bunpoEnv(t, map[string]string{
			"GITLAB_CI":         "true",
			"CI_NODE_INDEX":     "1",
			"CI_NODE_TOTAL":     "4",
			"CIRCLECI":          "true",
			"CIRCLE_NODE_INDEX": "0",
			"CIRCLE_NODE_TOTAL": "4",
		}, suite, "split", "--dir", t.TempDir())
		if code != 2 || !strings.Contains(stderr, "GitLab CI") || !strings.Contains(stderr, "CircleCI") {
			t.Fatalf("two providers: code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("bad BUNPO_* values fail exit 2 naming variable and raw value", func(t *testing.T) {
		code, _, stderr := bunpoEnv(t, map[string]string{
			"BUNPO_INDEX": "01",
			"BUNPO_TOTAL": "3",
		}, suite, "split", "--dir", t.TempDir())
		if code != 2 || !strings.Contains(stderr, `BUNPO_INDEX="01"`) {
			t.Fatalf("bad BUNPO_INDEX: code=%d stderr=%q", code, stderr)
		}
	})
}

func TestCIPlanIgnoresProviderTotal(t *testing.T) {
	// plan runs once outside the parallel jobs, so provider totals are ignored.
	dir := t.TempDir()
	code, _, stderr := bunpoEnv(t, map[string]string{
		"CIRCLECI":          "true",
		"CIRCLE_NODE_INDEX": "0",
		"CIRCLE_NODE_TOTAL": "4",
	}, suite, "plan", "--dir", dir)
	if code != 2 {
		t.Fatalf("plan on CircleCI with no flags: code = %d; want 2\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "--total is required") {
		t.Fatalf("stderr missing --total is required:\n%s", stderr)
	}

	// BUNPO_TOTAL works on plan and folds source into stderr.
	code, _, stderr = bunpoEnv(t, map[string]string{
		"CIRCLECI":          "true",
		"CIRCLE_NODE_INDEX": "0",
		"CIRCLE_NODE_TOTAL": "1",
		"BUNPO_TOTAL":       "3",
	}, suite, "plan", "--dir", dir)
	if code != 0 || !strings.Contains(stderr, "across 3 machines (from BUNPO_TOTAL)") {
		t.Fatalf("plan with BUNPO_TOTAL: code=%d stderr=%q", code, stderr)
	}
}

func TestCIRecordCrossCheck(t *testing.T) {
	dir := t.TempDir()
	mustBunpo(t, suite, "split", "--dir", dir, "--index", "1", "--total", "3")

	// Prepare a lines report matching machine 1's assigned files.
	m1Raw, err := os.ReadFile(filepath.Join(dir, "manifest-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var linesReport strings.Builder
	for _, id := range []string{"tests/a.py", "tests/b.py", "tests/c.py", "tests/d.py"} {
		if strings.Contains(string(m1Raw), `"`+id+`"`) {
			linesReport.WriteString(id + " 50\n")
		}
	}
	repPath := filepath.Join(dir, "times.lines")
	put(t, repPath, []byte(linesReport.String()))

	// 1. Index from GitLab CI with matching CI_NODE_TOTAL=3 succeeds and logs source.
	code, _, stderr := bunpoEnv(t, map[string]string{
		"GITLAB_CI":     "true",
		"CI_NODE_INDEX": "2",
		"CI_NODE_TOTAL": "3",
	}, "", "record", "--dir", dir, "--format", "lines", repPath)
	if code != 0 || !strings.Contains(stderr, "for machine 1 (from GitLab CI, CI_NODE_INDEX=2)") {
		t.Fatalf("record with GitLab env: code=%d stderr=%q", code, stderr)
	}

	// 2. Index from GitLab CI with mismatching CI_NODE_TOTAL=4 fails exit 2.
	code, _, stderr = bunpoEnv(t, map[string]string{
		"GITLAB_CI":     "true",
		"CI_NODE_INDEX": "2",
		"CI_NODE_TOTAL": "4",
	}, "", "record", "--dir", dir, "--format", "lines", repPath)
	if code != 2 || !strings.Contains(stderr, "CI_NODE_TOTAL=4") || !strings.Contains(stderr, "manifest-1.json") {
		t.Fatalf("record mismatch with GitLab index: code=%d stderr=%q", code, stderr)
	}

	// 3. Explicit --index 1 does NOT fail even if CI_NODE_TOTAL or BUNPO_TOTAL differs.
	code, _, stderr = bunpoEnv(t, map[string]string{
		"GITLAB_CI":     "true",
		"CI_NODE_INDEX": "2",
		"CI_NODE_TOTAL": "4",
		"BUNPO_TOTAL":   "5",
	}, "", "record", "--dir", dir, "--index", "1", "--format", "lines", repPath)
	if code != 0 {
		t.Fatalf("record with explicit --index: code=%d stderr=%q", code, stderr)
	}

	// 4. BUNPO_INDEX alone (without BUNPO_TOTAL) succeeds.
	code, _, stderr = bunpoEnv(t, map[string]string{
		"BUNPO_INDEX": "1",
	}, "", "record", "--dir", dir, "--format", "lines", repPath)
	if code != 0 || !strings.Contains(stderr, "for machine 1 (from BUNPO_INDEX)") {
		t.Fatalf("record with BUNPO_INDEX alone: code=%d stderr=%q", code, stderr)
	}

	// 5. BUNPO_INDEX with mismatching BUNPO_TOTAL fails exit 2.
	code, _, stderr = bunpoEnv(t, map[string]string{
		"BUNPO_INDEX": "1",
		"BUNPO_TOTAL": "4",
	}, "", "record", "--dir", dir, "--format", "lines", repPath)
	if code != 2 || !strings.Contains(stderr, "BUNPO_TOTAL=4") || !strings.Contains(stderr, "manifest-1.json") {
		t.Fatalf("record with mismatching BUNPO_TOTAL: code=%d stderr=%q", code, stderr)
	}
}

func TestCIQueueMixedFleetAndStatusIgnoresBadEnv(t *testing.T) {
	const writeTok = "test-write-token-0123456789abcdef"
	const readTok = "test-read-token-fedcba9876543210"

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

	// Mixed fleet: GitLab runs parallel: 2 (CI_NODE_TOTAL=2) but --total 4 is explicit.
	// Must succeed without error, drop the GitLab machine index, and log why.
	dir := t.TempDir()
	repPath := filepath.Join(dir, "rep.lines")
	script := filepath.Join(dir, "run.sh")
	put(t, script, []byte("#!/bin/sh\nawk '{print $0 \" 10\"}' \"$BUNPO_TESTS_FILE\" > "+repPath+"\n"))
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := bunpoEnv(t, map[string]string{
		"BUNPO_QUEUE_TOKEN": writeTok,
		"GITLAB_CI":         "true",
		"CI_NODE_INDEX":     "2",
		"CI_NODE_TOTAL":     "2",
	}, "tests/a.py\n",
		"--queue", srv.URL,
		"--build", "ci-mixed-fleet",
		"--dir", dir,
		"--total", "4",
		"--lease-ttl", "1s",
		"--report", repPath,
		"--format", "lines",
		"--", script,
	)
	if code != 0 {
		t.Fatalf("queue mixed fleet: code=%d\nstderr:\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "ignoring GitLab CI machine index") || !strings.Contains(stderr, "CI_NODE_TOTAL=2") {
		t.Fatalf("expected info line explaining dropped provider index:\n%s", stderr)
	}

	// Verify the server recorded machine_index == null (provider index was not used) and machines == 4.
	client, err := queueapi.NewClient(queueapi.ClientConfig{BaseURL: srv.URL, Token: readTok, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	st, err := client.Status(t.Context(), "ci-mixed-fleet")
	if err != nil {
		t.Fatal(err)
	}
	if st.Config.Machines != 4 {
		t.Fatalf("Config.Machines = %d; want 4", st.Config.Machines)
	}
	if len(st.Runners) != 1 || st.Runners[0].MachineIndex != nil {
		t.Fatalf("Runners = %+v; want 1 runner with nil MachineIndex", st.Runners)
	}

	// --status must ignore bogus BUNPO_INDEX / BUNPO_TOTAL and broken provider vars.
	statusDir := t.TempDir()
	code, _, stderr = bunpoEnv(t, map[string]string{
		"BUNPO_QUEUE_READ_TOKEN": readTok,
		"BUNPO_INDEX":            "not-a-number",
		"BUNPO_TOTAL":            "0",
		"GITLAB_CI":              "true",
		"CI_NODE_INDEX":          "0",
	}, "", "--queue", srv.URL, "--build", "ci-mixed-fleet", "--dir", statusDir, "--status")
	if code != 0 {
		t.Fatalf("queue --status failed on bad BUNPO_* env: code=%d\nstderr:\n%s", code, stderr)
	}

	// Worker mode with GitLab CI env and no --index/--total flags uses both and logs source.
	glDir := t.TempDir()
	glRep := filepath.Join(glDir, "rep.lines")
	glScript := filepath.Join(glDir, "run.sh")
	put(t, glScript, []byte("#!/bin/sh\nawk '{print $0 \" 10\"}' \"$BUNPO_TESTS_FILE\" > "+glRep+"\n"))
	if err := os.Chmod(glScript, 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = bunpoEnv(t, map[string]string{
		"BUNPO_QUEUE_TOKEN": writeTok,
		"GITLAB_CI":         "true",
		"CI_NODE_INDEX":     "2",
		"CI_NODE_TOTAL":     "3",
	}, "tests/a.py\n",
		"--queue", srv.URL,
		"--build", "ci-gitlab-auto",
		"--dir", glDir,
		"--lease-ttl", "1s",
		"--report", glRep,
		"--format", "lines",
		"--", glScript,
	)
	if code != 0 {
		t.Fatalf("queue GitLab auto: code=%d\nstderr:\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "using machine 1 of 3 (from GitLab CI, CI_NODE_INDEX=2)") {
		t.Fatalf("expected source info line on stderr:\n%s", stderr)
	}
	stGL, err := client.Status(t.Context(), "ci-gitlab-auto")
	if err != nil {
		t.Fatal(err)
	}
	if stGL.Config.Machines != 3 || len(stGL.Runners) != 1 || stGL.Runners[0].MachineIndex == nil || *stGL.Runners[0].MachineIndex != 1 {
		t.Fatalf("GitLab auto status = machines:%d runners:%+v; want machines=3 index=1", stGL.Config.Machines, stGL.Runners)
	}
}

func TestCIVerifyAndMergeIgnoreBadEnv(t *testing.T) {
	dir := t.TempDir()
	mustBunpo(t, suite, "split", "--dir", dir, "--index", "0", "--total", "1")
	repPath := filepath.Join(dir, "times.lines")
	put(t, repPath, []byte("tests/a.py 10\ntests/b.py 20\ntests/c.py 30\ntests/d.py 40\n"))
	mustBunpo(t, "", "record", "--dir", dir, "--index", "0", "--format", "lines", repPath)

	badEnv := map[string]string{
		"BUNPO_INDEX":   "bad",
		"BUNPO_TOTAL":   "0",
		"GITLAB_CI":     "true",
		"CI_NODE_INDEX": "0",
	}

	if code, _, stderr := bunpoEnv(t, badEnv, suite, "verify", "--dir", dir); code != 0 {
		t.Fatalf("verify failed on bad env: code=%d\n%s", code, stderr)
	}
	if code, _, stderr := bunpoEnv(t, badEnv, "", "merge", "--dir", dir); code != 0 {
		t.Fatalf("merge failed on bad env: code=%d\n%s", code, stderr)
	}
}

func TestCITailoredHints(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		args     []string
		wantSubs []string
	}{
		{
			name:     "GitHub Actions split hint",
			env:      map[string]string{"GITHUB_ACTIONS": "true"},
			args:     []string{"split", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "BUNPO_INDEX", "strategy.job-index", "BUNPO_TOTAL", "strategy.job-total"},
		},
		{
			name:     "Forgejo Actions split hint",
			env:      map[string]string{"FORGEJO_ACTIONS": "true"},
			args:     []string{"split", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "BUNPO_INDEX", "BUNPO_TOTAL"},
		},
		{
			name:     "GitLab without parallel hint",
			env:      map[string]string{"GITLAB_CI": "true", "CI_NODE_TOTAL": "1"},
			args:     []string{"split", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "parallel:"},
		},
		{
			name:     "Buildkite without parallelism hint",
			env:      map[string]string{"BUILDKITE": "true"},
			args:     []string{"split", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "parallelism:"},
		},
		{
			name:     "GitHub Actions plan hint recommends workflow-level env",
			env:      map[string]string{"GITHUB_ACTIONS": "true"},
			args:     []string{"plan", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "top-level env:", "BUNPO_TOTAL"},
		},
		{
			name:     "Forgejo Actions plan hint recommends workflow-level env",
			env:      map[string]string{"FORGEJO_ACTIONS": "true"},
			args:     []string{"plan", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "top-level env:", "BUNPO_TOTAL"},
		},
		{
			name:     "generic missing index hint",
			env:      nil,
			args:     []string{"record", "--dir", t.TempDir()},
			wantSubs: []string{"--index is required", "BUNPO_INDEX"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := bunpoEnv(t, tc.env, suite, tc.args...)
			if code != 2 {
				t.Fatalf("code = %d; want 2\n%s", code, stderr)
			}
			for _, sub := range tc.wantSubs {
				if !strings.Contains(stderr, sub) {
					t.Fatalf("stderr missing %q:\n%s", sub, stderr)
				}
			}
		})
	}
}

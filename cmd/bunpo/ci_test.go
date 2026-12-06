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

func assertContains(t *testing.T, got string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(got, sub) {
			t.Fatalf("output missing %q:\n%s", sub, got)
		}
	}
}

func assertNotContains(t *testing.T, got string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if strings.Contains(got, sub) {
			t.Fatalf("output unexpectedly contains %q:\n%s", sub, got)
		}
	}
}

func assertOrder(t *testing.T, got string, items ...string) {
	t.Helper()
	pos := 0
	for _, item := range items {
		i := strings.Index(got[pos:], item)
		if i < 0 {
			t.Fatalf("output missing %q after offset %d:\n%s", item, pos, got)
		}
		pos += i + len(item)
	}
}

func readBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func newTestQueueServer(t *testing.T, clock func() int64, minLeaseTTLMS int64) (*httptest.Server, *queueapi.Client, *queueapi.Client) {
	t.Helper()

	lim := queue.DefaultLimits()
	if minLeaseTTLMS > 0 {
		lim.MinLeaseTTLMS = minLeaseTTLMS
	}
	h, err := queueapi.NewHandler(queueapi.HandlerConfig{
		WriteToken: e2eWriteTok,
		ReadToken:  e2eReadTok,
		Clock:      clock,
		Limits:     lim,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	wc, err := queueapi.NewClient(queueapi.ClientConfig{BaseURL: srv.URL, Token: e2eWriteTok, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	rc, err := queueapi.NewClient(queueapi.ClientConfig{BaseURL: srv.URL, Token: e2eReadTok, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return srv, wc, rc
}

func TestCISplitPrecedenceAndStdout(t *testing.T) {
	// Compare stdout byte-for-byte with explicit flags so CI detection never touches stdout.
	refStdout, _ := mustBunpo(t, suite, "split", "--dir", t.TempDir(), "--index", "1", "--total", "3")

	tests := []struct {
		name         string
		env          map[string]string
		args         []string
		wantStderrIn []string
	}{
		{
			name:         "GitLab 1-based index folds raw value into stderr",
			env:          map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "2", "CI_NODE_TOTAL": "3"},
			wantStderrIn: []string{"machine 1 of 3 (from GitLab CI, CI_NODE_INDEX=2) gets"},
		},
		{
			name:         "Buildkite 0-based provider wiring",
			env:          map[string]string{"BUILDKITE": "true", "BUILDKITE_PARALLEL_JOB": "1", "BUILDKITE_PARALLEL_JOB_COUNT": "3"},
			wantStderrIn: []string{"machine 1 of 3 (from Buildkite) gets"},
		},
		{
			name: "BUNPO_INDEX and BUNPO_TOTAL override provider",
			env: map[string]string{
				"GITLAB_CI": "true", "CI_NODE_INDEX": "1", "CI_NODE_TOTAL": "4",
				"BUNPO_INDEX": "1", "BUNPO_TOTAL": "3",
			},
			wantStderrIn: []string{"machine 1 of 3 (from BUNPO_INDEX, BUNPO_TOTAL) gets"},
		},
		{
			name: "explicit flags override BUNPO_* and conflicting providers",
			env: map[string]string{
				"GITLAB_CI": "true", "CI_NODE_INDEX": "1", "CI_NODE_TOTAL": "4",
				"CIRCLECI": "true", "CIRCLE_NODE_INDEX": "0", "CIRCLE_NODE_TOTAL": "2",
				"BUNPO_INDEX": "0", "BUNPO_TOTAL": "4",
			},
			args: []string{"--index", "1", "--total", "3"},
		},
		{
			name:         "BUNPO_INDEX with provider total",
			env:          map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "1", "CI_NODE_TOTAL": "3", "BUNPO_INDEX": "1"},
			wantStderrIn: []string{"machine 1 of 3 (index from BUNPO_INDEX, total from GitLab CI) gets"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"split", "--dir", t.TempDir()}, tc.args...)
			code, stdout, stderr := bunpoEnv(t, tc.env, suite, args...)
			if code != 0 {
				t.Fatalf("code = %d; want 0\nstderr:\n%s", code, stderr)
			}
			if stdout != refStdout {
				t.Fatalf("stdout = %q; want %q", stdout, refStdout)
			}
			assertContains(t, stderr, tc.wantStderrIn...)
			if len(tc.wantStderrIn) == 0 {
				assertNotContains(t, stderr, "(from ")
			}
		})
	}
}

func TestCISplitErrorsAndPlanCheck(t *testing.T) {
	errCases := []struct {
		name     string
		env      map[string]string
		args     []string
		wantSubs []string
	}{
		{
			name: "explicit bad --index does not fall back to env",
			env:  map[string]string{"BUNPO_INDEX": "0", "BUNPO_TOTAL": "2"},
			args: []string{"--index", "-1"},
		},
		{
			name: "explicit bad --total does not fall back to env",
			env:  map[string]string{"BUNPO_INDEX": "0", "BUNPO_TOTAL": "2"},
			args: []string{"--total", "0"},
		},
		{
			name:     "provider total vs explicit --total mismatch",
			env:      map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "1", "CI_NODE_TOTAL": "4"},
			args:     []string{"--total", "3"},
			wantSubs: []string{"GitLab CI", "CI_NODE_TOTAL=4", "--total is 3"},
		},
		{
			name:     "provider total vs BUNPO_TOTAL mismatch",
			env:      map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "1", "CI_NODE_TOTAL": "4", "BUNPO_TOTAL": "3"},
			wantSubs: []string{"GitLab CI", "CI_NODE_TOTAL=4", "BUNPO_TOTAL=3"},
		},
		{
			name: "conflicting providers without override fail exit 2",
			env: map[string]string{
				"GITLAB_CI": "true", "CI_NODE_INDEX": "1", "CI_NODE_TOTAL": "4",
				"CIRCLECI": "true", "CIRCLE_NODE_INDEX": "0", "CIRCLE_NODE_TOTAL": "4",
			},
			wantSubs: []string{"GitLab CI", "CircleCI"},
		},
		{
			name:     "bad BUNPO_INDEX fails exit 2 naming variable",
			env:      map[string]string{"BUNPO_INDEX": "01", "BUNPO_TOTAL": "3"},
			wantSubs: []string{`BUNPO_INDEX="01"`},
		},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"split", "--dir", t.TempDir()}, tc.args...)
			code, _, stderr := bunpoEnv(t, tc.env, suite, args...)
			if code != 2 {
				t.Fatalf("code = %d; want 2\n%s", code, stderr)
			}
			assertContains(t, stderr, tc.wantSubs...)
		})
	}

	t.Run("split --plan checks env total against plan.json and names source", func(t *testing.T) {
		dir := t.TempDir()
		mustBunpo(t, suite, "plan", "--dir", dir, "--total", "4")

		code, stdout, stderr := bunpoEnv(t, map[string]string{
			"GITLAB_CI": "true", "CI_NODE_INDEX": "2", "CI_NODE_TOTAL": "4",
		}, "", "split", "--dir", dir, "--plan")
		if code != 0 || stdout == "" {
			t.Fatalf("matching split --plan: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		assertContains(t, stderr, "machine 1 of 4 (from GitLab CI, CI_NODE_INDEX=2) gets")

		for _, tc := range []struct {
			env      map[string]string
			wantSubs []string
		}{
			{
				env:      map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "1", "CI_NODE_TOTAL": "6"},
				wantSubs: []string{"CI_NODE_TOTAL=6", "GitLab CI", "plan.json splits for 4 machines"},
			},
			{
				env:      map[string]string{"BUNPO_INDEX": "0", "BUNPO_TOTAL": "5"},
				wantSubs: []string{"BUNPO_TOTAL=5", "plan.json splits for 4 machines"},
			},
			{
				env:      map[string]string{"BUNPO_INDEX": "4"},
				wantSubs: []string{"BUNPO_INDEX=4", "plan.json has machines 0 to 3"},
			},
		} {
			code, _, stderr := bunpoEnv(t, tc.env, "", "split", "--dir", dir, "--plan")
			if code != 2 {
				t.Fatalf("env=%v: code=%d; want 2\n%s", tc.env, code, stderr)
			}
			assertContains(t, stderr, tc.wantSubs...)
		}
	})
}

func TestCIPlanIgnoresProviderTotal(t *testing.T) {
	// plan runs once outside the parallel jobs, so provider totals are ignored.
	dir := t.TempDir()
	code, _, stderr := bunpoEnv(t, map[string]string{
		"CIRCLECI": "true", "CIRCLE_NODE_INDEX": "0", "CIRCLE_NODE_TOTAL": "4",
	}, suite, "plan", "--dir", dir)
	if code != 2 {
		t.Fatalf("plan on CircleCI with no flags: code = %d; want 2\n%s", code, stderr)
	}
	assertContains(t, stderr, "--total is required")

	code, _, stderr = bunpoEnv(t, map[string]string{
		"CIRCLECI": "true", "CIRCLE_NODE_INDEX": "0", "CIRCLE_NODE_TOTAL": "1", "BUNPO_TOTAL": "3",
	}, suite, "plan", "--dir", dir)
	if code != 0 {
		t.Fatalf("plan with BUNPO_TOTAL: code=%d stderr=%q", code, stderr)
	}
	assertContains(t, stderr, "across 3 machines (from BUNPO_TOTAL)")
}

func TestCIRecordCrossCheck(t *testing.T) {
	dir := t.TempDir()
	mustBunpo(t, suite, "split", "--dir", dir, "--index", "1", "--total", "3")

	m1Raw := string(readBytes(t, filepath.Join(dir, "manifest-1.json")))
	var linesReport strings.Builder
	for _, id := range []string{"tests/a.py", "tests/b.py", "tests/c.py", "tests/d.py"} {
		if strings.Contains(m1Raw, `"`+id+`"`) {
			linesReport.WriteString(id + " 50\n")
		}
	}
	repPath := filepath.Join(dir, "times.lines")
	put(t, repPath, []byte(linesReport.String()))

	tests := []struct {
		name     string
		env      map[string]string
		extra    []string
		wantCode int
		wantSubs []string
	}{
		{
			name:     "GitLab matching total succeeds",
			env:      map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "2", "CI_NODE_TOTAL": "3"},
			wantSubs: []string{"for machine 1 (from GitLab CI, CI_NODE_INDEX=2)"},
		},
		{
			name:     "GitLab mismatching total fails exit 2",
			env:      map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "2", "CI_NODE_TOTAL": "4"},
			wantCode: 2,
			wantSubs: []string{"CI_NODE_TOTAL=4", "manifest-1.json"},
		},
		{
			name:  "explicit --index ignores mismatching env totals",
			env:   map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "2", "CI_NODE_TOTAL": "4", "BUNPO_TOTAL": "5"},
			extra: []string{"--index", "1"},
		},
		{
			name:     "BUNPO_INDEX alone succeeds",
			env:      map[string]string{"BUNPO_INDEX": "1"},
			wantSubs: []string{"for machine 1 (from BUNPO_INDEX)"},
		},
		{
			name:     "BUNPO_INDEX with mismatching BUNPO_TOTAL fails exit 2",
			env:      map[string]string{"BUNPO_INDEX": "1", "BUNPO_TOTAL": "4"},
			wantCode: 2,
			wantSubs: []string{"BUNPO_TOTAL=4", "manifest-1.json"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"record", "--dir", dir}, tc.extra...)
			args = append(args, "--format", "lines", repPath)
			code, _, stderr := bunpoEnv(t, tc.env, "", args...)
			if code != tc.wantCode {
				t.Fatalf("code=%d; want %d\n%s", code, tc.wantCode, stderr)
			}
			assertContains(t, stderr, tc.wantSubs...)
		})
	}
}

func TestCIQueueMixedFleetAndStatusIgnoresBadEnv(t *testing.T) {
	srv, _, rc := newTestQueueServer(t, nil, 100)

	// The batch command is this test binary's helper process, which works on
	// every platform (a shell script would not run on Windows).
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUNPO_E2E_HELPER", "pass")

	// Mixed fleet: GitLab runs parallel: 2 but --total 4 is explicit.
	// Must drop the provider machine index and log why.
	dir := t.TempDir()
	repPath := filepath.Join(dir, "rep.xml")
	t.Setenv("BUNPO_E2E_REPORT", repPath)

	code, _, stderr := bunpoEnv(t, map[string]string{
		"BUNPO_QUEUE_TOKEN": e2eWriteTok,
		"GITLAB_CI":         "true",
		"CI_NODE_INDEX":     "2",
		"CI_NODE_TOTAL":     "2",
	}, "tests/a.py\n",
		"--queue", srv.URL, "--build", "ci-mixed-fleet", "--dir", dir,
		"--total", "4", "--lease-ttl", "1s", "--report", repPath,
		"--", self, "-test.run=^TestQueueHelperProcess$",
	)
	if code != 0 {
		t.Fatalf("queue mixed fleet: code=%d\nstderr:\n%s", code, stderr)
	}
	assertContains(t, stderr, "ignoring GitLab CI machine index", "CI_NODE_TOTAL=2")

	st, err := rc.Status(t.Context(), "ci-mixed-fleet")
	if err != nil {
		t.Fatal(err)
	}
	if st.Config.Machines != 4 || len(st.Runners) != 1 || st.Runners[0].MachineIndex != nil {
		t.Fatalf("mixed fleet status = machines:%d runners:%+v; want machines=4 nil MachineIndex", st.Config.Machines, st.Runners)
	}

	// --status must ignore bogus BUNPO_INDEX / BUNPO_TOTAL and broken provider vars.
	code, _, stderr = bunpoEnv(t, map[string]string{
		"BUNPO_QUEUE_READ_TOKEN": e2eReadTok,
		"BUNPO_INDEX":            "not-a-number",
		"BUNPO_TOTAL":            "0",
		"GITLAB_CI":              "true",
		"CI_NODE_INDEX":          "0",
	}, "", "--queue", srv.URL, "--build", "ci-mixed-fleet", "--dir", t.TempDir(), "--status")
	if code != 0 {
		t.Fatalf("queue --status failed on bad BUNPO_* env: code=%d\nstderr:\n%s", code, stderr)
	}

	// Worker mode with GitLab CI env and no --index/--total flags uses both and logs source.
	glDir := t.TempDir()
	glRep := filepath.Join(glDir, "rep.xml")
	t.Setenv("BUNPO_E2E_REPORT", glRep)
	code, _, stderr = bunpoEnv(t, map[string]string{
		"BUNPO_QUEUE_TOKEN": e2eWriteTok,
		"GITLAB_CI":         "true",
		"CI_NODE_INDEX":     "2",
		"CI_NODE_TOTAL":     "3",
	}, "tests/a.py\n",
		"--queue", srv.URL, "--build", "ci-gitlab-auto", "--dir", glDir,
		"--lease-ttl", "1s", "--report", glRep,
		"--", self, "-test.run=^TestQueueHelperProcess$",
	)
	if code != 0 {
		t.Fatalf("queue GitLab auto: code=%d\nstderr:\n%s", code, stderr)
	}
	assertContains(t, stderr, "using machine 1 of 3 (from GitLab CI, CI_NODE_INDEX=2)")

	stGL, err := rc.Status(t.Context(), "ci-gitlab-auto")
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

	badEnv := map[string]string{"BUNPO_INDEX": "bad", "BUNPO_TOTAL": "0", "GITLAB_CI": "true", "CI_NODE_INDEX": "0"}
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
			name:     "Forgejo Actions split hint beats GitHub compat var",
			env:      map[string]string{"FORGEJO_ACTIONS": "true", "GITHUB_ACTIONS": "true"},
			args:     []string{"split", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "Forgejo Actions", "BUNPO_INDEX", "BUNPO_TOTAL"},
		},
		{
			name:     "Gitea Actions split hint beats GitHub compat var",
			env:      map[string]string{"GITEA_ACTIONS": "true", "GITHUB_ACTIONS": "true"},
			args:     []string{"split", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "Gitea Actions", "BUNPO_INDEX", "BUNPO_TOTAL"},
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
			name:     "GitHub Actions plan hint",
			env:      map[string]string{"GITHUB_ACTIONS": "true"},
			args:     []string{"plan", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "GitHub Actions", "top-level env:", "BUNPO_TOTAL"},
		},
		{
			name:     "Forgejo Actions plan hint",
			env:      map[string]string{"FORGEJO_ACTIONS": "true"},
			args:     []string{"plan", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "Forgejo Actions", "top-level env:", "BUNPO_TOTAL"},
		},
		{
			name:     "Gitea Actions plan hint",
			env:      map[string]string{"GITEA_ACTIONS": "true", "GITHUB_ACTIONS": "true"},
			args:     []string{"plan", "--dir", t.TempDir()},
			wantSubs: []string{"--total is required", "Gitea Actions", "top-level env:", "BUNPO_TOTAL"},
		},
		{
			name:     "generic missing index hint",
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
			assertContains(t, stderr, tc.wantSubs...)
		})
	}
}

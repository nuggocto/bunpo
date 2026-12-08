package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nuggocto/bunpo/internal/manifest"
	"github.com/nuggocto/bunpo/internal/queue"
	"github.com/nuggocto/bunpo/internal/timing"
)

func lineFor(t *testing.T, text, needle string) string {
	t.Helper()
	for line := range strings.SplitSeq(text, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	t.Fatalf("no line containing %q in:\n%s", needle, text)
	return ""
}

func TestSummaryCommand(t *testing.T) {
	t.Run("ordering, untimed exclusion, single-sample em dash, and --top", func(t *testing.T) {
		dir := t.TempDir()
		writeTimings(t, dir, timing.File{
			Run: 14,
			Tests: map[string]timing.Entry{
				"tests/z_tie.py":   {Samples: []int64{5000, 5000}, LastSeen: 14},
				"tests/a_tie.py":   {Samples: []int64{4000, 6000}, LastSeen: 14},
				"tests/slowest.py": {Samples: []int64{96000, 102000, 111000}, LastSeen: 14},
				"tests/one.py":     {Samples: []int64{14000}, LastSeen: 14},
				"tests/untimed.py": {Samples: nil, LastSeen: 14},
				"tests/fastest.py": {Samples: []int64{800, 900}, LastSeen: 14},
			},
		})

		code, stdout, stderr := bunpoEnv(t, nil, "", "summary", "--dir", dir)
		if code != 0 || stderr != "" {
			t.Fatalf("summary text: code=%d stderr=%q", code, stderr)
		}
		assertContains(t, stdout, "6 files (5 timed)")
		assertOrder(t, stdout, "tests/slowest.py", "tests/one.py", "tests/a_tie.py", "tests/z_tie.py", "tests/fastest.py")
		assertNotContains(t, stdout, "tests/untimed.py")
		assertContains(t, lineFor(t, stdout, "tests/one.py"), "14s", "—")
		assertNotContains(t, lineFor(t, stdout, "tests/z_tie.py"), "5s–5s")

		code, stdout, stderr = bunpoEnv(t, nil, "", "summary", "--dir", dir, "--format", "markdown", "--top", "3")
		if code != 0 || stderr != "" {
			t.Fatalf("summary markdown: code=%d stderr=%q", code, stderr)
		}
		assertOrder(t, stdout, "`tests/slowest.py`", "`tests/one.py`", "`tests/a_tie.py`")
		assertNotContains(t, stdout, "tests/z_tie.py", "tests/fastest.py", "tests/untimed.py")
		assertContains(t, lineFor(t, stdout, "tests/one.py"), "| `tests/one.py` |", "—")
	})

	t.Run("adversarial paths with pipe, backticks, and HTML tags are safely escaped in markdown", func(t *testing.T) {
		dir := t.TempDir()
		writeTimings(t, dir, timing.File{
			Run: 2,
			Tests: map[string]timing.Entry{
				"tests/a|b.py":                       {Samples: []int64{4000}, LastSeen: 2},
				"tests/a`b.py":                       {Samples: []int64{3000}, LastSeen: 2},
				"`lead|tick``.py":                    {Samples: []int64{2000}, LastSeen: 2},
				"tests/<script>alert(1)</script>.py": {Samples: []int64{1000}, LastSeen: 2},
			},
		})

		code, stdout, stderr := bunpoEnv(t, nil, "", "summary", "--dir", dir, "--format", "markdown")
		if code != 0 || stderr != "" {
			t.Fatalf("summary markdown adversarial: code=%d stderr=%q", code, stderr)
		}
		assertContains(t, stdout,
			"| `tests/a\\|b.py` |",
			"| ``tests/a`b.py`` |",
			"| ``` `lead\\|tick``.py ``` |",
			"| `tests/<script>alert(1)</script>.py` |",
		)
		assertNotContains(t, stdout, "a|b.py", "lead|tick")
	})

	t.Run("control characters in paths are escaped in text output and neutralized in markdown", func(t *testing.T) {
		dir := t.TempDir()
		writeTimings(t, dir, timing.File{
			Run: 1,
			Tests: map[string]timing.Entry{
				"tests/\x1b[31mevil.py": {Samples: []int64{2000}, LastSeen: 1},
			},
		})

		code, stdout, stderr := bunpoEnv(t, nil, "", "summary", "--dir", dir)
		if code != 0 || stderr != "" {
			t.Fatalf("summary text: code=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("raw ANSI escape leaked into summary stdout: %q", stdout)
		}
		assertContains(t, stdout, `"\x1b[31mevil.py"`[1:])

		if got := mdCode("a\nb\rc"); strings.ContainsAny(got, "\r\n") {
			t.Fatalf("mdCode retained line break: %q", got)
		}
	})

	t.Run("flag validation and missing timings.json", func(t *testing.T) {
		emptyDir := t.TempDir()
		for _, tc := range []struct {
			name    string
			args    []string
			wantSub string
		}{
			{"top zero", []string{"summary", "--dir", emptyDir, "--top", "0"}, "--top must be from 1 to 100"},
			{"top over max", []string{"summary", "--dir", emptyDir, "--top", "101"}, "--top must be from 1 to 100"},
			{"bad format", []string{"summary", "--dir", emptyDir, "--format", "html"}, `--format must be "text" or "markdown"`},
			{"extra arg", []string{"summary", "--dir", emptyDir, "extra"}, "unexpected argument"},
			{"missing timings.json", []string{"summary", "--dir", emptyDir}, "no timings.json"},
			{"missing dir", []string{"summary", "--dir", filepath.Join(emptyDir, "missing")}, "does not exist"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				code, _, stderr := bunpoEnv(t, nil, "", tc.args...)
				if code != 2 {
					t.Fatalf("code=%d; want 2\n%s", code, stderr)
				}
				assertContains(t, stderr, tc.wantSub)
			})
		}
	})
}

func TestMergeStepSummaryAndStderr(t *testing.T) {
	writeReport := func(t *testing.T, dir string, r manifest.RunReport) {
		t.Helper()
		data, err := manifest.EncodeRunReport(r)
		if err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(dir, reportName(r.Index)), data)
	}

	t.Run("merge appends markdown without clobbering existing content, excludes unseen files, and prints slowest line on stderr", func(t *testing.T) {
		dir := t.TempDir()
		writeTimings(t, dir, timing.File{
			Run: 1,
			Tests: map[string]timing.Entry{
				"tests/slow.py": {Samples: []int64{40000}, LastSeen: 1},
				"tests/mid.py":  {Samples: []int64{12000}, LastSeen: 1},
				// Renamed away: this run does not report it, so it must not
				// be listed as slow even though its old samples remain.
				"tests/renamed.py": {Samples: []int64{90000}, LastSeen: 1},
			},
		})

		writeReport(t, dir, manifest.RunReport{
			Index: 0, Machines: 2, RunID: "run-42",
			Tests: timing.Report{"tests/slow.py": {Timed: true, MS: 50000}, "tests/one.py": {Timed: true, MS: 8000}},
		})
		writeReport(t, dir, manifest.RunReport{
			Index: 1, Machines: 2, RunID: "run-42",
			Tests: timing.Report{"tests/mid.py": {Timed: true, MS: 14000}, "tests/fail.py": {Timed: false}},
		})

		earlier := "## Earlier step\n\nAll lint checks passed.\n"
		summaryPath := filepath.Join(t.TempDir(), "step-summary.md")
		put(t, summaryPath, []byte(earlier))

		code, stdout, stderr := bunpoEnv(t, map[string]string{"GITHUB_STEP_SUMMARY": summaryPath}, "", "merge", "--dir", dir)
		if code != 0 || stdout != "" {
			t.Fatalf("merge: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		assertContains(t, stderr, "slowest: tests/slow.py 45s, tests/mid.py 13s, tests/one.py 8s")
		assertNotContains(t, stderr, "| File |", "tests/renamed.py")

		got := string(readBytes(t, summaryPath))
		if !strings.HasPrefix(got, earlier) {
			t.Fatalf("earlier step summary was clobbered:\n%s", got)
		}
		assertContains(t, got, "### Bunpō timings", "`run-42`")
		assertOrder(t, got, "## Earlier step", "### Bunpō timings", "`tests/slow.py`", "`tests/mid.py`", "`tests/one.py`")
		assertContains(t, lineFor(t, got, "tests/one.py"), "8s", "—")
		assertNotContains(t, got, "tests/renamed.py", "tests/fail.py")
	})

	t.Run("unwritable step summary warns, exits 0, updates timings.json, and removes reports", func(t *testing.T) {
		dir := t.TempDir()
		writeReport(t, dir, manifest.RunReport{
			Index: 0, Machines: 1, RunID: "run-99",
			Tests: timing.Report{"a.py": {Timed: true, MS: 500}},
		})

		// Point GITHUB_STEP_SUMMARY at a directory so OpenFile fails.
		code, _, stderr := bunpoEnv(t, map[string]string{"GITHUB_STEP_SUMMARY": t.TempDir()}, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("merge with unwritable summary: code=%d; want 0\n%s", code, stderr)
		}
		assertContains(t, stderr, "warning:", "GITHUB_STEP_SUMMARY")

		if got := readTimingFile(t, dir); got.Run != 1 || !got.HasMergedRun("run-99") {
			t.Fatalf("timings.json not updated: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(dir, "report-0.json")); !os.IsNotExist(err) {
			t.Fatal("report-0.json was not removed after merge")
		}
	})

	t.Run("already-merged retry writes single line to step summary", func(t *testing.T) {
		dir := t.TempDir()
		writeTimings(t, dir, timing.File{
			Run: 1, MergedRuns: []string{"run-123"},
			Tests: map[string]timing.Entry{"a.py": {Samples: []int64{100}, LastSeen: 1}},
		})
		writeReport(t, dir, manifest.RunReport{
			Index: 0, Machines: 1, RunID: "run-123",
			Tests: timing.Report{"a.py": {Timed: true, MS: 100}},
		})

		summaryPath := filepath.Join(t.TempDir(), "summary.md")
		if code, _, stderr := bunpoEnv(t, map[string]string{"GITHUB_STEP_SUMMARY": summaryPath}, "", "merge", "--dir", dir); code != 0 {
			t.Fatalf("already-merged retry: code=%d stderr=%q", code, stderr)
		}
		got := string(readBytes(t, summaryPath))
		assertContains(t, got, "`run-123`", "already merged")
		if strings.Count(got, "\n") != 1 {
			t.Fatalf("expected single line in step summary, got:\n%s", got)
		}
	})

	t.Run("oversized step summary over 64 KiB is skipped with a warning", func(t *testing.T) {
		dir := t.TempDir()
		tests := make(timing.Report, 10)
		// 10 paths of ~7 KiB each make the 10-row Markdown table exceed 64 KiB.
		seg := strings.Repeat("a", 7000)
		for i := range 10 {
			tests[fmt.Sprintf("p%d/%s.py", i, seg)] = timing.Observation{Timed: true, MS: int64(1000 + i)}
		}
		writeReport(t, dir, manifest.RunReport{Index: 0, Machines: 1, Tests: tests})

		summaryPath := filepath.Join(t.TempDir(), "oversized.md")
		code, _, stderr := bunpoEnv(t, map[string]string{"GITHUB_STEP_SUMMARY": summaryPath}, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("oversized summary merge: code=%d stderr=%q", code, stderr)
		}
		assertContains(t, stderr, "65536 byte limit")
		if _, err := os.Stat(summaryPath); !os.IsNotExist(err) {
			t.Fatal("oversized summary file should not have been created")
		}
	})
}

func TestQueueStatusStepSummaryAndFlaky(t *testing.T) {
	t.Run("real queue server: error then passed is flaky; expired then passed is not", func(t *testing.T) {
		// A fake clock makes lease expiry deterministic: the test advances it
		// instead of sleeping, so slow CI machines cannot expire a lease early.
		var nowMS atomic.Int64
		nowMS.Store(1_000_000)
		srv, wc, _ := newTestQueueServer(t, nowMS.Load, 50)

		ctx := context.Background()
		tests := []string{"tests/clean.py", "tests/err_flake.py", "tests/expired_only.py"}
		if _, err := wc.Init(ctx, queue.InitCommand{
			BuildID: "b-flaky-1", RunnerID: "r0",
			Config:        queue.Config{Machines: 2, LeaseTTLMS: 60, BuildTimeoutMS: 600000, MaxAttempts: 3, MaxBatch: 1},
			Tests:         tests,
			PredictionsMS: make([]*int64, len(tests)),
		}); err != nil {
			t.Fatal(err)
		}

		passMS := map[string]int64{
			"tests/clean.py":        500,
			"tests/err_flake.py":    2000,
			"tests/expired_only.py": 1200,
		}

		expiredOnce := false
		for i := range 20 {
			lease, err := wc.Lease(ctx, "b-flaky-1", queue.LeaseCommand{RunnerID: "r0", RequestID: fmt.Sprintf("req-%d", i)})
			if err != nil {
				t.Fatal(err)
			}
			if lease.Status == queue.LeaseDone {
				break
			}
			if lease.Status == queue.LeaseWait {
				nowMS.Add(80)
				continue
			}

			att := lease.Attempts[0]
			if att.Test == "tests/expired_only.py" && !expiredOnce {
				expiredOnce = true
				nowMS.Add(90)
				continue
			}

			res := queue.ReportResult{
				AttemptID: att.AttemptID, TestIndex: att.TestIndex, Generation: att.Generation,
				Outcome: queue.OutcomePassed, Timed: true, DurationMS: passMS[att.Test],
			}
			if att.Generation == 1 && att.Test == "tests/err_flake.py" {
				res = queue.ReportResult{
					AttemptID: att.AttemptID, TestIndex: att.TestIndex, Generation: att.Generation,
					Outcome: queue.OutcomeError,
				}
			}
			if _, err := wc.Report(ctx, "b-flaky-1", queue.ReportCommand{
				RunnerID: "r0", LeaseID: lease.LeaseID, Results: []queue.ReportResult{res},
			}); err != nil {
				t.Fatal(err)
			}
		}

		summaryPath := filepath.Join(t.TempDir(), "queue-summary.md")
		code, _, stderr := bunpoEnv(t, map[string]string{
			"BUNPO_QUEUE_READ_TOKEN": e2eReadTok,
			"GITHUB_STEP_SUMMARY":    summaryPath,
		}, "", "--queue", srv.URL, "--build", "b-flaky-1", "--status", "--dir", t.TempDir())
		if code != 0 {
			t.Fatalf("--status: code=%d stderr=%s", code, stderr)
		}
		assertContains(t, stderr, "flaky (passed on retry): tests/err_flake.py")
		assertNotContains(t, stderr, "expired_only.py")

		got := string(readBytes(t, summaryPath))
		flakySection, slowestSection, ok := strings.Cut(got, "#### Slowest files")
		if !ok {
			t.Fatalf("summary missing Slowest files section:\n%s", got)
		}
		assertContains(t, flakySection, "`b-flaky-1`", "`tests/err_flake.py`", "error → passed")
		assertNotContains(t, flakySection, "expired_only.py", "clean.py")
		assertOrder(t, slowestSection, "`tests/err_flake.py`", "`tests/expired_only.py`", "`tests/clean.py`")
	})

	t.Run("failed then passed attempts are flaky and stderr caps flaky list at 5", func(t *testing.T) {
		var testItems []string
		for i := range 7 {
			name, firstStatus, dur := fmt.Sprintf("tests/f%d.py", i), "failed", 1000
			if i == 0 {
				dur = 3000
			} else if i == 6 {
				name, firstStatus = "tests/exp.py", "expired"
			}
			testItems = append(testItems, fmt.Sprintf(
				`{"test_index":%d,"test":%q,"state":"passed","generation":2,"predicted_ms":0,"timed":true,"duration_ms":%d,`+
					`"attempts":[{"attempt_id":"%d.1","generation":1,"lease_id":1,"runner_id":"r0","status":%q,"timed":false,"duration_ms":0,"leased_at_ms":1,"finished_at_ms":2},`+
					`{"attempt_id":"%d.2","generation":2,"lease_id":2,"runner_id":"r1","status":"passed","timed":true,"duration_ms":%d,"leased_at_ms":3,"finished_at_ms":4}],`+
					`"history":[],"history_truncated":false}`,
				i, name, dur, i, firstStatus, i, dur,
			))
		}
		testsJSON := `{"version":1,"build_id":"b-fp-1","verdict":"passed","next_cursor":null,"tests":[` + strings.Join(testItems, ",") + `]}`

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/builds/b-fp-1":
				_, _ = w.Write([]byte(`{"version":1,"build_id":"b-fp-1","digest":"` + strings.Repeat("a", 64) + `","verdict":"passed",` +
					`"created_at_ms":1,"deadline_ms":100000,"finished_at_ms":5000,"last_seen_ms":5000,` +
					`"config":{"machines":2,"lease_ttl_ms":60000,"build_timeout_ms":600000,"max_attempts":3,"max_batch":10},` +
					`"counts":{"total":7,"pending":0,"leased":0,"passed":7,"failed":0,"skipped":0,"unresolved":0},` +
					`"conflicts_truncated":false,"conflicts":[],"runner_count":2,"runners":[],` +
					`"slowest":[{"test_index":0,"test":"tests/f0.py","duration_ms":3000}],"problem_count":0,"problems":[]}`))
			case "/api/v1/builds/b-fp-1/tests":
				_, _ = w.Write([]byte(testsJSON))
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		summaryPath := filepath.Join(t.TempDir(), "fp-summary.md")
		code, _, stderr := bunpoEnv(t, map[string]string{
			"BUNPO_QUEUE_READ_TOKEN": e2eReadTok,
			"GITHUB_STEP_SUMMARY":    summaryPath,
		}, "", "--queue", srv.URL, "--build", "b-fp-1", "--status", "--dir", t.TempDir())
		if code != 0 {
			t.Fatalf("--status: code=%d stderr=%s", code, stderr)
		}
		assertContains(t, stderr, "flaky (passed on retry): tests/f0.py, tests/f1.py, tests/f2.py, tests/f3.py, tests/f4.py, and 1 more")

		got := string(readBytes(t, summaryPath))
		assertContains(t, got, "| `tests/f0.py` | 2 | failed → passed (3s) |")
		assertNotContains(t, got, "tests/exp.py")
	})

	t.Run("failed build writes problems and slowest to step summary and exits 1", func(t *testing.T) {
		srv, wc, _ := newTestQueueServer(t, nil, 0)
		ctx := context.Background()
		if _, err := wc.Init(ctx, queue.InitCommand{
			BuildID: "b-fail-1", RunnerID: "r0",
			Config:        queue.Config{Machines: 1, LeaseTTLMS: 60000, BuildTimeoutMS: 600000, MaxAttempts: 1, MaxBatch: 2},
			Tests:         []string{"tests/broken|file.py", "tests/ok.py"},
			PredictionsMS: []*int64{nil, nil},
		}); err != nil {
			t.Fatal(err)
		}

		for step := range 10 {
			lease, err := wc.Lease(ctx, "b-fail-1", queue.LeaseCommand{RunnerID: "r0", RequestID: fmt.Sprintf("req-%d", step)})
			if err != nil {
				t.Fatal(err)
			}
			if lease.Status == queue.LeaseDone {
				break
			}
			results := make([]queue.ReportResult, len(lease.Attempts))
			for i, att := range lease.Attempts {
				results[i] = queue.ReportResult{
					AttemptID: att.AttemptID, TestIndex: att.TestIndex, Generation: att.Generation,
					Outcome: queue.OutcomeFailed,
				}
				if att.Test == "tests/ok.py" {
					results[i].Outcome = queue.OutcomePassed
					results[i].Timed = true
					results[i].DurationMS = 4200
				}
			}
			if _, err := wc.Report(ctx, "b-fail-1", queue.ReportCommand{
				RunnerID: "r0", LeaseID: lease.LeaseID, Results: results,
			}); err != nil {
				t.Fatal(err)
			}
		}

		summaryPath := filepath.Join(t.TempDir(), "failed-summary.md")
		code, _, stderr := bunpoEnv(t, map[string]string{
			"BUNPO_QUEUE_READ_TOKEN": e2eReadTok,
			"GITHUB_STEP_SUMMARY":    summaryPath,
		}, "", "--queue", srv.URL, "--build", "b-fail-1", "--status", "--dir", t.TempDir())
		if code != 1 {
			t.Fatalf("failed build --status: code=%d; want 1\n%s", code, stderr)
		}

		got := string(readBytes(t, summaryPath))
		assertContains(t, got, "`b-fail-1` (failed)", "| `tests/broken\\|file.py` | failed |", "| `tests/ok.py` | 4s |")
		assertOrder(t, got, "#### Failed or unresolved", "`tests/broken\\|file.py`", "#### Slowest files", "`tests/ok.py`")
	})

	t.Run("status rejects leftover report-N.json in --dir", func(t *testing.T) {
		srv, wc, _ := newTestQueueServer(t, nil, 0)
		ctx := context.Background()
		if _, err := wc.Init(ctx, queue.InitCommand{
			BuildID:       "b-stale-rep",
			RunnerID:      "r0",
			Config:        queue.Config{Machines: 1, LeaseTTLMS: 10_000, BuildTimeoutMS: 60_000, MaxAttempts: 1, MaxBatch: 5},
			Tests:         []string{"tests/ok.py"},
			PredictionsMS: []*int64{nil},
		}); err != nil {
			t.Fatal(err)
		}
		lease, err := wc.Lease(ctx, "b-stale-rep", queue.LeaseCommand{RunnerID: "r0", RequestID: "req-0"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := wc.Report(ctx, "b-stale-rep", queue.ReportCommand{
			RunnerID: "r0", LeaseID: lease.LeaseID,
			Results: []queue.ReportResult{{
				AttemptID: lease.Attempts[0].AttemptID, TestIndex: 0, Generation: 1,
				Outcome: queue.OutcomePassed, Timed: true, DurationMS: 100,
			}},
		}); err != nil {
			t.Fatal(err)
		}

		dir := t.TempDir()
		put(t, filepath.Join(dir, "report-1.json"), []byte(`{}`))
		code, _, stderr := bunpoEnv(t, map[string]string{
			"BUNPO_QUEUE_READ_TOKEN": e2eReadTok,
		}, "", "--queue", srv.URL, "--build", "b-stale-rep", "--status", "--dir", dir)
		if code != 1 {
			t.Fatalf("status with stale report-1.json: code=%d; want 1\n%s", code, stderr)
		}
		assertContains(t, stderr, "report-1.json")
	})

	t.Run("status escapes control characters in problem paths", func(t *testing.T) {
		srv, wc, _ := newTestQueueServer(t, nil, 0)
		ctx := context.Background()
		escPath := "tests/esc\x1b[31m.py"
		if _, err := wc.Init(ctx, queue.InitCommand{
			BuildID:       "b-esc-1",
			RunnerID:      "r0",
			Config:        queue.Config{Machines: 1, LeaseTTLMS: 10_000, BuildTimeoutMS: 60_000, MaxAttempts: 1, MaxBatch: 5},
			Tests:         []string{escPath},
			PredictionsMS: []*int64{nil},
		}); err != nil {
			t.Fatal(err)
		}
		lease, err := wc.Lease(ctx, "b-esc-1", queue.LeaseCommand{RunnerID: "r0", RequestID: "req-0"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := wc.Report(ctx, "b-esc-1", queue.ReportCommand{
			RunnerID: "r0", LeaseID: lease.LeaseID,
			Results: []queue.ReportResult{{
				AttemptID: lease.Attempts[0].AttemptID, TestIndex: 0, Generation: 1,
				Outcome: queue.OutcomeFailed,
			}},
		}); err != nil {
			t.Fatal(err)
		}

		code, _, stderr := bunpoEnv(t, map[string]string{
			"BUNPO_QUEUE_READ_TOKEN": e2eReadTok,
		}, "", "--queue", srv.URL, "--build", "b-esc-1", "--status", "--dir", t.TempDir())
		if code != 1 {
			t.Fatalf("esc status: code=%d; want 1\n%s", code, stderr)
		}
		if strings.ContainsRune(stderr, '\x1b') {
			t.Fatalf("stderr contains raw ESC byte:\n%q", stderr)
		}
		assertContains(t, stderr, `failed: "tests/esc\x1b[31m.py"`)
	})
}

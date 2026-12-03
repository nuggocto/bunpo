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
	"github.com/nuggocto/bunpo/internal/queueapi"
	"github.com/nuggocto/bunpo/internal/timing"
)

func TestSummaryCommand(t *testing.T) {
	t.Run("text and markdown goldens with median desc, path asc, single-sample em dash", func(t *testing.T) {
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

		wantText := strings.Join([]string{
			"Bunpō timings (merge 14): 6 files (5 timed)",
			"",
			"Slowest files (5):",
			"  FILE              MEDIAN  RANGE        SAMPLES",
			"  tests/slowest.py  1m42s   1m36s–1m51s  3",
			"  tests/one.py      14s     —            1",
			"  tests/a_tie.py    5s      4s–6s        2",
			"  tests/z_tie.py    5s      5s           2",
			"  tests/fastest.py  850ms   800ms–900ms  2",
			"",
		}, "\n")
		if stdout != wantText {
			t.Fatalf("summary text mismatch:\ngot:\n%s\nwant:\n%s", stdout, wantText)
		}

		code, stdout, stderr = bunpoEnv(t, nil, "", "summary", "--dir", dir, "--format", "markdown", "--top", "3")
		if code != 0 || stderr != "" {
			t.Fatalf("summary markdown: code=%d stderr=%q", code, stderr)
		}

		wantMD := strings.Join([]string{
			"### Bunpō timings",
			"",
			"Merge 14: 6 files (5 timed).",
			"",
			"#### Slowest files (top 3 of 5)",
			"",
			"| File | Median | Range | Samples |",
			"| --- | ---: | ---: | ---: |",
			"| `tests/slowest.py` | 1m42s | 1m36s–1m51s | 3 |",
			"| `tests/one.py` | 14s | — | 1 |",
			"| `tests/a_tie.py` | 5s | 4s–6s | 2 |",
			"",
		}, "\n")
		if stdout != wantMD {
			t.Fatalf("summary markdown mismatch:\ngot:\n%s\nwant:\n%s", stdout, wantMD)
		}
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

		wantMD := strings.Join([]string{
			"### Bunpō timings",
			"",
			"Merge 2: 4 files (4 timed).",
			"",
			"#### Slowest files (4)",
			"",
			"| File | Median | Range | Samples |",
			"| --- | ---: | ---: | ---: |",
			"| `tests/a\\|b.py` | 4s | — | 1 |",
			"| ``tests/a`b.py`` | 3s | — | 1 |",
			"| ``` `lead\\|tick``.py ``` | 2s | — | 1 |",
			"| `tests/<script>alert(1)</script>.py` | 1s | — | 1 |",
			"",
		}, "\n")
		if stdout != wantMD {
			t.Fatalf("adversarial markdown mismatch:\ngot:\n%s\nwant:\n%s", stdout, wantMD)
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
				if code != 2 || !strings.Contains(stderr, tc.wantSub) {
					t.Fatalf("code=%d stderr=%q; want exit 2 mentioning %q", code, stderr, tc.wantSub)
				}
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

	t.Run("merge appends markdown without clobbering existing content and prints plain slowest line on stderr", func(t *testing.T) {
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
			Index:    0,
			Machines: 2,
			RunID:    "run-42",
			Tests: timing.Report{
				"tests/slow.py": {Timed: true, MS: 50000},
				"tests/one.py":  {Timed: true, MS: 8000},
			},
		})
		writeReport(t, dir, manifest.RunReport{
			Index:    1,
			Machines: 2,
			RunID:    "run-42",
			Tests: timing.Report{
				"tests/mid.py":  {Timed: true, MS: 14000},
				"tests/fail.py": {Timed: false},
			},
		})

		summaryPath := filepath.Join(t.TempDir(), "step-summary.md")
		put(t, summaryPath, []byte("## Earlier step\n\nAll lint checks passed.\n"))

		code, stdout, stderr := bunpoEnv(t, map[string]string{
			"GITHUB_STEP_SUMMARY": summaryPath,
		}, "", "merge", "--dir", dir)
		if code != 0 || stdout != "" {
			t.Fatalf("merge: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}

		// stderr has compact slowest line and no Markdown tables.
		if !strings.Contains(stderr, "slowest: tests/slow.py 45s, tests/mid.py 13s, tests/one.py 8s") {
			t.Fatalf("stderr missing compact slowest line:\n%s", stderr)
		}
		if strings.Contains(stderr, "| File |") {
			t.Fatalf("stderr must not contain Markdown tables:\n%s", stderr)
		}

		gotBytes, err := os.ReadFile(summaryPath)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.Join([]string{
			"## Earlier step",
			"",
			"All lint checks passed.",
			"",
			"### Bunpō timings",
			"",
			"Merge 2 (run ID `run-42`): merged 2 reports (4 files seen, 3 timed).",
			"",
			"#### Slowest files (3)",
			"",
			"| File | Median | Range | Samples |",
			"| --- | ---: | ---: | ---: |",
			"| `tests/slow.py` | 45s | 40s–50s | 2 |",
			"| `tests/mid.py` | 13s | 12s–14s | 2 |",
			"| `tests/one.py` | 8s | — | 1 |",
			"",
		}, "\n")
		if string(gotBytes) != want {
			t.Fatalf("step summary mismatch:\ngot:\n%s\nwant:\n%s", string(gotBytes), want)
		}
	})

	t.Run("unwritable step summary warns, exits 0, updates timings.json, and removes reports", func(t *testing.T) {
		dir := t.TempDir()
		writeReport(t, dir, manifest.RunReport{
			Index:    0,
			Machines: 1,
			RunID:    "run-99",
			Tests:    timing.Report{"a.py": {Timed: true, MS: 500}},
		})

		// Point GITHUB_STEP_SUMMARY at a directory so OpenFile fails.
		unwritable := t.TempDir()
		code, _, stderr := bunpoEnv(t, map[string]string{
			"GITHUB_STEP_SUMMARY": unwritable,
		}, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("merge with unwritable summary: code=%d; want 0\n%s", code, stderr)
		}
		if !strings.Contains(stderr, "warning:") || !strings.Contains(stderr, "GITHUB_STEP_SUMMARY") {
			t.Fatalf("expected warning mentioning GITHUB_STEP_SUMMARY:\n%s", stderr)
		}

		got := readTimingFile(t, dir)
		if got.Run != 1 || !got.HasMergedRun("run-99") {
			t.Fatalf("timings.json not updated: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(dir, "report-0.json")); !os.IsNotExist(err) {
			t.Fatal("report-0.json was not removed after merge")
		}
	})

	t.Run("already-merged retry writes single line to step summary", func(t *testing.T) {
		dir := t.TempDir()
		writeTimings(t, dir, timing.File{
			Run:        1,
			MergedRuns: []string{"run-123"},
			Tests:      map[string]timing.Entry{"a.py": {Samples: []int64{100}, LastSeen: 1}},
		})
		writeReport(t, dir, manifest.RunReport{
			Index:    0,
			Machines: 1,
			RunID:    "run-123",
			Tests:    timing.Report{"a.py": {Timed: true, MS: 100}},
		})

		summaryPath := filepath.Join(t.TempDir(), "summary.md")
		code, _, stderr := bunpoEnv(t, map[string]string{
			"GITHUB_STEP_SUMMARY": summaryPath,
		}, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("already-merged retry: code=%d stderr=%q", code, stderr)
		}

		got, err := os.ReadFile(summaryPath)
		if err != nil {
			t.Fatal(err)
		}
		want := "Bunpō: run `run-123` was already merged into `timings.json`; skipped.\n"
		if string(got) != want {
			t.Fatalf("already-merged summary = %q; want %q", string(got), want)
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
		writeReport(t, dir, manifest.RunReport{
			Index:    0,
			Machines: 1,
			Tests:    tests,
		})

		summaryPath := filepath.Join(t.TempDir(), "oversized.md")
		code, _, stderr := bunpoEnv(t, map[string]string{
			"GITHUB_STEP_SUMMARY": summaryPath,
		}, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("oversized summary merge: code=%d stderr=%q", code, stderr)
		}
		if !strings.Contains(stderr, "65536 byte limit") {
			t.Fatalf("expected size-limit warning on stderr:\n%s", stderr)
		}
		if _, err := os.Stat(summaryPath); !os.IsNotExist(err) {
			t.Fatal("oversized summary file should not have been created")
		}
	})
}

func TestQueueStatusStepSummaryAndFlaky(t *testing.T) {
	t.Run("real queue server: error then passed is flaky; expired then passed is not", func(t *testing.T) {
		lim := queue.DefaultLimits()
		lim.MinLeaseTTLMS = 50
		// A fake clock makes lease expiry deterministic: the test advances it
		// instead of sleeping, so slow CI machines cannot expire a lease early.
		var nowMS atomic.Int64
		nowMS.Store(1_000_000)
		h, err := queueapi.NewHandler(queueapi.HandlerConfig{
			WriteToken: e2eWriteTok,
			ReadToken:  e2eReadTok,
			Clock:      nowMS.Load,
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

		ctx := context.Background()
		tests := []string{"tests/clean.py", "tests/err_flake.py", "tests/expired_only.py"}
		preds := make([]*int64, len(tests))
		if _, err := wc.Init(ctx, queue.InitCommand{
			BuildID:       "b-flaky-1",
			RunnerID:      "r0",
			Config:        queue.Config{Machines: 2, LeaseTTLMS: 60, BuildTimeoutMS: 600000, MaxAttempts: 3, MaxBatch: 1},
			Tests:         tests,
			PredictionsMS: preds,
		}); err != nil {
			t.Fatal(err)
		}

		// clean.py: passed (500ms)
		// err_flake.py: error -> passed (2000ms)
		// expired_only.py: expired -> passed (1500ms)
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

			var res queue.ReportResult
			if att.Generation == 1 && att.Test == "tests/err_flake.py" {
				res = queue.ReportResult{
					AttemptID:  att.AttemptID,
					TestIndex:  att.TestIndex,
					Generation: att.Generation,
					Outcome:    queue.OutcomeError,
				}
			} else {
				res = queue.ReportResult{
					AttemptID:  att.AttemptID,
					TestIndex:  att.TestIndex,
					Generation: att.Generation,
					Outcome:    queue.OutcomePassed,
					Timed:      true,
					DurationMS: passMS[att.Test],
				}
			}
			if _, err := wc.Report(ctx, "b-flaky-1", queue.ReportCommand{
				RunnerID: "r0",
				LeaseID:  lease.LeaseID,
				Results:  []queue.ReportResult{res},
			}); err != nil {
				t.Fatal(err)
			}
		}

		summaryPath := filepath.Join(t.TempDir(), "queue-summary.md")
		dir := t.TempDir()
		code, _, stderr := bunpoEnv(t, map[string]string{
			"BUNPO_QUEUE_READ_TOKEN": e2eReadTok,
			"GITHUB_STEP_SUMMARY":    summaryPath,
		}, "", "--queue", srv.URL, "--build", "b-flaky-1", "--status", "--dir", dir)
		if code != 0 {
			t.Fatalf("--status: code=%d stderr=%s", code, stderr)
		}

		if !strings.Contains(stderr, "flaky (passed on retry): tests/err_flake.py") {
			t.Fatalf("stderr missing flaky line:\n%s", stderr)
		}
		if strings.Contains(stderr, "expired_only.py") {
			t.Fatalf("expired_only.py must not be reported as flaky on stderr:\n%s", stderr)
		}

		got, err := os.ReadFile(summaryPath)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.Join([]string{
			"### Bunpō queue — build `b-flaky-1` (passed)",
			"",
			"3 tests across 1 runner: 3 passed, 0 skipped, 0 failed, 0 unresolved (1 flaky, passed on retry).",
			"",
			"#### Flaky tests (passed on retry, 1)",
			"",
			"| File | Attempts | History |",
			"| --- | ---: | --- |",
			"| `tests/err_flake.py` | 2 | error → passed (2s) |",
			"",
			"#### Slowest files (3)",
			"",
			"| File | Duration |",
			"| --- | ---: |",
			"| `tests/err_flake.py` | 2s |",
			"| `tests/expired_only.py` | 1s |",
			"| `tests/clean.py` | 500ms |",
			"",
		}, "\n")
		if string(got) != want {
			t.Fatalf("queue step summary mismatch:\ngot:\n%s\nwant:\n%s", string(got), want)
		}
	})

	t.Run("failed then passed attempts are flaky and stderr caps flaky list at 5", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/builds/b-fp-1":
				_, _ = w.Write([]byte(`{
					"version":1,"build_id":"b-fp-1","digest":"` + strings.Repeat("a", 64) + `","verdict":"passed",
					"created_at_ms":1,"deadline_ms":100000,"finished_at_ms":5000,"last_seen_ms":5000,
					"config":{"machines":2,"lease_ttl_ms":60000,"build_timeout_ms":600000,"max_attempts":3,"max_batch":10},
					"counts":{"total":7,"pending":0,"leased":0,"passed":7,"failed":0,"skipped":0,"unresolved":0},
					"conflicts_truncated":false,"conflicts":[],"runner_count":2,"runners":[],
					"slowest":[{"test_index":0,"test":"tests/f0.py","duration_ms":3000}],
					"problem_count":0,"problems":[]
				}`))
			case "/api/v1/builds/b-fp-1/tests":
				_, _ = w.Write([]byte(`{
					"version":1,"build_id":"b-fp-1","verdict":"passed","next_cursor":null,
					"tests":[
						{"test_index":0,"test":"tests/f0.py","state":"passed","generation":2,"predicted_ms":0,"timed":true,"duration_ms":3000,"attempts":[{"attempt_id":"0.1","generation":1,"lease_id":1,"runner_id":"r0","status":"failed","timed":false,"duration_ms":0,"leased_at_ms":1,"finished_at_ms":2},{"attempt_id":"0.2","generation":2,"lease_id":2,"runner_id":"r1","status":"passed","timed":true,"duration_ms":3000,"leased_at_ms":3,"finished_at_ms":4}],"history":[],"history_truncated":false},
						{"test_index":1,"test":"tests/f1.py","state":"passed","generation":2,"predicted_ms":0,"timed":true,"duration_ms":1000,"attempts":[{"attempt_id":"1.1","generation":1,"lease_id":1,"runner_id":"r0","status":"failed","timed":false,"duration_ms":0,"leased_at_ms":1,"finished_at_ms":2},{"attempt_id":"1.2","generation":2,"lease_id":2,"runner_id":"r1","status":"passed","timed":true,"duration_ms":1000,"leased_at_ms":3,"finished_at_ms":4}],"history":[],"history_truncated":false},
						{"test_index":2,"test":"tests/f2.py","state":"passed","generation":2,"predicted_ms":0,"timed":true,"duration_ms":1000,"attempts":[{"attempt_id":"2.1","generation":1,"lease_id":1,"runner_id":"r0","status":"failed","timed":false,"duration_ms":0,"leased_at_ms":1,"finished_at_ms":2},{"attempt_id":"2.2","generation":2,"lease_id":2,"runner_id":"r1","status":"passed","timed":true,"duration_ms":1000,"leased_at_ms":3,"finished_at_ms":4}],"history":[],"history_truncated":false},
						{"test_index":3,"test":"tests/f3.py","state":"passed","generation":2,"predicted_ms":0,"timed":true,"duration_ms":1000,"attempts":[{"attempt_id":"3.1","generation":1,"lease_id":1,"runner_id":"r0","status":"failed","timed":false,"duration_ms":0,"leased_at_ms":1,"finished_at_ms":2},{"attempt_id":"3.2","generation":2,"lease_id":2,"runner_id":"r1","status":"passed","timed":true,"duration_ms":1000,"leased_at_ms":3,"finished_at_ms":4}],"history":[],"history_truncated":false},
						{"test_index":4,"test":"tests/f4.py","state":"passed","generation":2,"predicted_ms":0,"timed":true,"duration_ms":1000,"attempts":[{"attempt_id":"4.1","generation":1,"lease_id":1,"runner_id":"r0","status":"failed","timed":false,"duration_ms":0,"leased_at_ms":1,"finished_at_ms":2},{"attempt_id":"4.2","generation":2,"lease_id":2,"runner_id":"r1","status":"passed","timed":true,"duration_ms":1000,"leased_at_ms":3,"finished_at_ms":4}],"history":[],"history_truncated":false},
						{"test_index":5,"test":"tests/f5.py","state":"passed","generation":2,"predicted_ms":0,"timed":true,"duration_ms":1000,"attempts":[{"attempt_id":"5.1","generation":1,"lease_id":1,"runner_id":"r0","status":"failed","timed":false,"duration_ms":0,"leased_at_ms":1,"finished_at_ms":2},{"attempt_id":"5.2","generation":2,"lease_id":2,"runner_id":"r1","status":"passed","timed":true,"duration_ms":1000,"leased_at_ms":3,"finished_at_ms":4}],"history":[],"history_truncated":false},
						{"test_index":6,"test":"tests/exp.py","state":"passed","generation":2,"predicted_ms":0,"timed":true,"duration_ms":1000,"attempts":[{"attempt_id":"6.1","generation":1,"lease_id":1,"runner_id":"r0","status":"expired","timed":false,"duration_ms":0,"leased_at_ms":1,"finished_at_ms":2},{"attempt_id":"6.2","generation":2,"lease_id":2,"runner_id":"r1","status":"passed","timed":true,"duration_ms":1000,"leased_at_ms":3,"finished_at_ms":4}],"history":[],"history_truncated":false}
					]
				}`))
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

		wantFlakyLine := "flaky (passed on retry): tests/f0.py, tests/f1.py, tests/f2.py, tests/f3.py, tests/f4.py, and 1 more"
		if !strings.Contains(stderr, wantFlakyLine) {
			t.Fatalf("stderr missing capped flaky line %q:\n%s", wantFlakyLine, stderr)
		}

		got, err := os.ReadFile(summaryPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), "| `tests/f0.py` | 2 | failed → passed (3s) |") {
			t.Fatalf("summary missing failed→passed row:\n%s", string(got))
		}
		if strings.Contains(string(got), "tests/exp.py") {
			t.Fatalf("expired-only test should not appear in flaky table:\n%s", string(got))
		}
	})

	t.Run("failed build writes problems and slowest to step summary and exits 1", func(t *testing.T) {
		h, err := queueapi.NewHandler(queueapi.HandlerConfig{
			WriteToken: e2eWriteTok,
			ReadToken:  e2eReadTok,
			Limits:     queue.DefaultLimits(),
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

		ctx := context.Background()
		if _, err := wc.Init(ctx, queue.InitCommand{
			BuildID:       "b-fail-1",
			RunnerID:      "r0",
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
				if att.Test == "tests/ok.py" {
					results[i] = queue.ReportResult{
						AttemptID: att.AttemptID, TestIndex: att.TestIndex, Generation: att.Generation,
						Outcome: queue.OutcomePassed, Timed: true, DurationMS: 4200,
					}
				} else {
					results[i] = queue.ReportResult{
						AttemptID: att.AttemptID, TestIndex: att.TestIndex, Generation: att.Generation,
						Outcome: queue.OutcomeFailed,
					}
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

		got, err := os.ReadFile(summaryPath)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.Join([]string{
			"### Bunpō queue — build `b-fail-1` (failed)",
			"",
			"2 tests across 1 runner: 1 passed, 0 skipped, 1 failed, 0 unresolved.",
			"",
			"#### Failed or unresolved (1)",
			"",
			"| File | State | Attempts |",
			"| --- | --- | ---: |",
			"| `tests/broken\\|file.py` | failed | 1 |",
			"",
			"#### Slowest files (1)",
			"",
			"| File | Duration |",
			"| --- | ---: |",
			"| `tests/ok.py` | 4s |",
			"",
		}, "\n")
		if string(got) != want {
			t.Fatalf("failed queue summary mismatch:\ngot:\n%s\nwant:\n%s", string(got), want)
		}
	})
}

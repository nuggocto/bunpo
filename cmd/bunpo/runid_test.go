package main

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nuggocto/bunpo/internal/queue"
	"github.com/nuggocto/bunpo/internal/queueapi"
)

func TestRunIDGoalScenarios(t *testing.T) {
	suite := "a.py\nb.py\nc.py\nd.py\n"

	// Helper that runs split + record for one shard under env.
	runShard := func(t *testing.T, dir string, env map[string]string, index, total string) {
		t.Helper()
		code, stdout, stderr := bunpoEnv(t, env, suite, "split", "--dir", dir, "--index", index, "--total", total)
		if code != 0 {
			t.Fatalf("split index=%s: code=%d stderr=%s", index, code, stderr)
		}

		var lines strings.Builder
		for _, f := range strings.Fields(stdout) {
			lines.WriteString(f + " 100\n")
		}

		repPath := filepath.Join(t.TempDir(), "times.txt")
		put(t, repPath, []byte(lines.String()))

		code, _, stderr = bunpoEnv(t, env, "", "record", "--dir", dir, "--index", index, "--format", "lines", repPath)
		if code != 0 {
			t.Fatalf("record index=%s: code=%d stderr=%s", index, code, stderr)
		}
	}

	t.Run("scenario (a): merge interrupted after saving timings and deleting some reports retries cleanly", func(t *testing.T) {
		dir := t.TempDir()
		env := map[string]string{
			"GITHUB_ACTIONS": "true",
			"GITHUB_RUN_ID":  "run-100",
		}
		runShard(t, dir, env, "0", "3")
		runShard(t, dir, env, "1", "3")
		runShard(t, dir, env, "2", "3")

		// Save copies of report-1 and report-2 before merge deletes them,
		// simulating a crash after timings.json was written and report-0 was deleted.
		rep1, err := os.ReadFile(filepath.Join(dir, "report-1.json"))
		if err != nil {
			t.Fatal(err)
		}
		rep2, err := os.ReadFile(filepath.Join(dir, "report-2.json"))
		if err != nil {
			t.Fatal(err)
		}

		code, _, stderr := bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("first merge: code=%d stderr=%s", code, stderr)
		}

		before := readTimingFile(t, dir)
		if before.Run != 1 || len(before.Tests["a.py"].Samples) != 1 {
			t.Fatalf("after first merge: run=%d a.py=%+v", before.Run, before.Tests["a.py"])
		}

		// Restore report-1 and report-2 only (report-0 already deleted).
		put(t, filepath.Join(dir, "report-1.json"), rep1)
		put(t, filepath.Join(dir, "report-2.json"), rep2)

		code, _, stderr = bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("retry merge: code=%d; want 0\n%s", code, stderr)
		}
		if !strings.Contains(stderr, "already merged") || !strings.Contains(stderr, `"run-100"`) {
			t.Fatalf("retry merge stderr = %q; want already-merged note naming run-100", stderr)
		}

		after := readTimingFile(t, dir)
		if after.Run != 1 || len(after.Tests["a.py"].Samples) != 1 {
			t.Fatalf("retry merge double-counted: run=%d a.py=%+v", after.Run, after.Tests["a.py"])
		}

		for _, name := range []string{"report-1.json", "report-2.json"} {
			if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				t.Fatalf("%s still exists after already-merged cleanup", name)
			}
		}
	})

	t.Run("scenario (b): leftover manifest and report from another run fail verify and merge with exit 1", func(t *testing.T) {
		dir := t.TempDir()
		run100 := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "100"}
		run101 := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "101"}

		runShard(t, dir, run100, "0", "3")
		runShard(t, dir, run100, "1", "3")
		runShard(t, dir, run100, "2", "3")
		// Run 101 overwrites machines 0 and 2; machine 1 is left over from run 100.
		runShard(t, dir, run101, "0", "3")
		runShard(t, dir, run101, "2", "3")

		code, _, stderr := bunpoEnv(t, nil, suite, "verify", "--dir", dir)
		if code != 1 {
			t.Fatalf("verify code = %d; want 1\n%s", code, stderr)
		}
		for _, sub := range []string{"machine 1", `"101"`, `"100"`, "machines 0, 2"} {
			if !strings.Contains(stderr, sub) {
				t.Fatalf("verify stderr missing %q:\n%s", sub, stderr)
			}
		}

		code, _, stderr = bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 1 {
			t.Fatalf("merge code = %d; want 1\n%s", code, stderr)
		}
		for _, sub := range []string{"machine 1", `"101"`, `"100"`, "machines 0, 2"} {
			if !strings.Contains(stderr, sub) {
				t.Fatalf("merge stderr missing %q:\n%s", sub, stderr)
			}
		}
	})

	t.Run("scenario (b) mixed empty and non-empty run IDs show (no run ID)", func(t *testing.T) {
		dir := t.TempDir()
		runShard(t, dir, map[string]string{"BUNPO_RUN_ID": "run-7"}, "0", "2")
		runShard(t, dir, nil, "1", "2")

		code, _, stderr := bunpoEnv(t, nil, suite, "verify", "--dir", dir)
		if code != 1 || !strings.Contains(stderr, "(no run ID)") || !strings.Contains(stderr, `"run-7"`) {
			t.Fatalf("verify mixed empty/non-empty: code=%d stderr=%q", code, stderr)
		}

		code, _, stderr = bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 1 || !strings.Contains(stderr, "(no run ID)") || !strings.Contains(stderr, `"run-7"`) {
			t.Fatalf("merge mixed empty/non-empty: code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("scenario (c): re-running merge for an already-merged run exits 0 with timings unchanged", func(t *testing.T) {
		dir := t.TempDir()
		env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "123"}

		runShard(t, dir, env, "0", "2")
		runShard(t, dir, env, "1", "2")

		rep0, _ := os.ReadFile(filepath.Join(dir, "report-0.json"))
		rep1, _ := os.ReadFile(filepath.Join(dir, "report-1.json"))

		code, _, stderr := bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("first merge: code=%d stderr=%s", code, stderr)
		}
		if !strings.Contains(stderr, `run ID "123"`) {
			t.Fatalf("first merge stderr = %q; want run ID \"123\"", stderr)
		}

		timings1, err := os.ReadFile(filepath.Join(dir, "timings.json"))
		if err != nil {
			t.Fatal(err)
		}

		put(t, filepath.Join(dir, "report-0.json"), rep0)
		put(t, filepath.Join(dir, "report-1.json"), rep1)

		code, _, stderr = bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("second merge: code=%d; want 0\n%s", code, stderr)
		}
		if !strings.Contains(stderr, "already merged") || !strings.Contains(stderr, `"123"`) {
			t.Fatalf("second merge stderr = %q", stderr)
		}

		timings2, err := os.ReadFile(filepath.Join(dir, "timings.json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(timings1) != string(timings2) {
			t.Fatalf("timings.json changed on re-run:\nbefore: %s\nafter:  %s", timings1, timings2)
		}
	})

	t.Run("v1 timings.json upgrades to v2 on merge and deduplicates retries", func(t *testing.T) {
		dir := t.TempDir()
		put(t, filepath.Join(dir, "timings.json"), []byte(`{"version":1,"run":1,"tests":{"a.py":{"samples":[50],"last_seen":1}}}`))

		env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "200"}
		runShard(t, dir, env, "0", "1")
		rep0, _ := os.ReadFile(filepath.Join(dir, "report-0.json"))

		code, _, stderr := bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("merge on v1 timings: code=%d stderr=%s", code, stderr)
		}

		got := readTimingFile(t, dir)
		if got.Run != 2 || !got.HasMergedRun("200") {
			t.Fatalf("upgraded timings = %+v; want Run=2 and MergedRuns containing 200", got)
		}

		put(t, filepath.Join(dir, "report-0.json"), rep0)
		code, _, stderr = bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 0 || !strings.Contains(stderr, "already merged") {
			t.Fatalf("retry after v1 upgrade: code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("plan and split --plan carry and verify run ID", func(t *testing.T) {
		dir := t.TempDir()
		code, _, stderr := bunpoEnv(t, map[string]string{"BUNPO_RUN_ID": "run-old"}, suite,
			"plan", "--dir", dir, "--total", "2")
		if code != 0 || !strings.Contains(stderr, `"run-old"`) {
			t.Fatalf("plan: code=%d stderr=%q", code, stderr)
		}

		// Matching run ID succeeds and stamps the manifest.
		code, stdout, stderr := bunpoEnv(t, map[string]string{"BUNPO_RUN_ID": "run-old"}, "",
			"split", "--dir", dir, "--plan", "--index", "0")
		if code != 0 || stdout == "" || !strings.Contains(stderr, `"run-old"`) {
			t.Fatalf("matching split --plan: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}

		// Mismatched run ID fails with exit 1 naming both.
		code, _, stderr = bunpoEnv(t, map[string]string{"BUNPO_RUN_ID": "run-new"}, "",
			"split", "--dir", dir, "--plan", "--index", "1")
		if code != 1 {
			t.Fatalf("stale plan split: code=%d; want 1\n%s", code, stderr)
		}
		for _, sub := range []string{`"run-old"`, `"run-new"`} {
			if !strings.Contains(stderr, sub) {
				t.Fatalf("stale plan stderr missing %q:\n%s", sub, stderr)
			}
		}

		// Empty run ID vs non-empty plan run ID also fails with exit 1 naming (no run ID).
		code, _, stderr = bunpoEnv(t, nil, "",
			"split", "--dir", dir, "--plan", "--index", "1")
		if code != 1 || !strings.Contains(stderr, `"run-old"`) || !strings.Contains(stderr, "(no run ID)") {
			t.Fatalf("empty vs non-empty plan split: code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("precedence: --run-id > BUNPO_RUN_ID > CI provider; record reads manifest only", func(t *testing.T) {
		dir := t.TempDir()
		env := map[string]string{
			"GITHUB_ACTIONS": "true",
			"GITHUB_RUN_ID":  "gh-1",
			"BUNPO_RUN_ID":   "env-2",
		}

		code, stdout, stderr := bunpoEnv(t, env, suite,
			"split", "--dir", dir, "--index", "0", "--total", "1", "--run-id", "flag-3")
		if code != 0 || !strings.Contains(stderr, `run "flag-3"`) {
			t.Fatalf("split with --run-id: code=%d stderr=%q", code, stderr)
		}

		var lines strings.Builder
		for _, f := range strings.Fields(stdout) {
			lines.WriteString(f + " 100\n")
		}
		repPath := filepath.Join(t.TempDir(), "times.txt")
		put(t, repPath, []byte(lines.String()))

		// record ignores BUNPO_RUN_ID (even an invalid one) and copies the manifest's run_id.
		code, _, stderr = bunpoEnv(t, map[string]string{"BUNPO_RUN_ID": "bad\nid"}, "",
			"record", "--dir", dir, "--index", "0", "--format", "lines", repPath)
		if code != 0 {
			t.Fatalf("record should ignore BUNPO_RUN_ID: code=%d stderr=%q", code, stderr)
		}

		rep := readRunReport(t, dir, 0)
		if rep.RunID != "flag-3" {
			t.Fatalf("report RunID = %q; want %q", rep.RunID, "flag-3")
		}
	})

	t.Run("Forgejo env with GITHUB_* compat vars uses Forgejo hint and FORGEJO_RUN_ID", func(t *testing.T) {
		env := map[string]string{
			"FORGEJO_ACTIONS": "true",
			"GITHUB_ACTIONS":  "true",
			"FORGEJO_RUN_ID":  "fg-77",
			"GITHUB_RUN_ID":   "gh-77",
		}

		// Missing index/total shows Forgejo hint (not GitHub Actions).
		code, _, stderr := bunpoEnv(t, env, suite, "split", "--dir", t.TempDir())
		if code != 2 || !strings.Contains(stderr, "Forgejo Actions") {
			t.Fatalf("Forgejo missing-flag hint: code=%d stderr=%q", code, stderr)
		}

		// Valid split uses FORGEJO_RUN_ID and names Forgejo Actions.
		dir := t.TempDir()
		code, _, stderr = bunpoEnv(t, env, suite, "split", "--dir", dir, "--index", "0", "--total", "1")
		if code != 0 || !strings.Contains(stderr, `run "fg-77" (from Forgejo Actions)`) {
			t.Fatalf("Forgejo split: code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("long multi-byte UTF-8 run ID elides middle in info/success but stays full in errors", func(t *testing.T) {
		dir := t.TempDir()
		longID := "jenkins-長いプロジェクト名-organization-repository-main-build-9999"
		env := map[string]string{
			"JENKINS_URL": "https://ci.example.com/",
			"BUILD_TAG":   longID,
		}

		code, stdout, stderr := bunpoEnv(t, env, suite, "split", "--dir", dir, "--index", "0", "--total", "1")
		if code != 0 {
			t.Fatalf("split long run ID: code=%d stderr=%q", code, stderr)
		}
		if !utf8.ValidString(stderr) || !strings.Contains(stderr, "…") || !strings.Contains(stderr, "build-9999") {
			t.Fatalf("split stderr should middle-elide safely and preserve suffix: %q", stderr)
		}

		code, _, stderr = bunpoEnv(t, nil, suite, "verify", "--dir", dir)
		if code != 0 || !utf8.ValidString(stderr) || !strings.Contains(stderr, "…") || !strings.Contains(stderr, "build-9999") {
			t.Fatalf("verify stderr should middle-elide safely and preserve suffix: code=%d stderr=%q", code, stderr)
		}

		_ = stdout
	})

	t.Run("explicit empty --run-id rejected with exit 2", func(t *testing.T) {
		code, _, stderr := bunpoEnv(t, nil, suite, "split", "--dir", t.TempDir(), "--index", "0", "--total", "2", "--run-id", "")
		if code != 2 || !strings.Contains(stderr, "--run-id") {
			t.Fatalf("empty --run-id: code=%d stderr=%q", code, stderr)
		}

		code, _, stderr = bunpoEnv(t, nil, suite, "plan", "--dir", t.TempDir(), "--total", "2", "--run-id", "")
		if code != 2 || !strings.Contains(stderr, "--run-id") {
			t.Fatalf("plan empty --run-id: code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("--run-id without --status on --queue rejected with exit 2", func(t *testing.T) {
		code, _, stderr := bunpoEnv(t, map[string]string{"BUNPO_QUEUE_TOKEN": "0123456789abcdef"}, suite,
			"--queue", "http://127.0.0.1:1", "--build", "b1", "--total", "2", "--report", "r.xml", "--run-id", "r1", "--", "true")
		if code != 2 || !strings.Contains(stderr, "--run-id is only valid with --status") {
			t.Fatalf("worker --run-id: code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("--queue --status stamps resolved run ID into report-0.json and does not fall back to --build", func(t *testing.T) {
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
			BuildID:       "build-42-1",
			RunnerID:      "r0",
			Config:        queue.Config{Machines: 1, LeaseTTLMS: 60000, BuildTimeoutMS: 600000, MaxAttempts: 1, MaxBatch: 10},
			Tests:         []string{"a.py"},
			PredictionsMS: []*int64{nil},
		}); err != nil {
			t.Fatal(err)
		}
		leaseRes, err := wc.Lease(ctx, "build-42-1", queue.LeaseCommand{RunnerID: "r0", RequestID: "req-1"})
		if err != nil || len(leaseRes.Attempts) != 1 {
			t.Fatalf("lease: %+v %v", leaseRes, err)
		}
		att := leaseRes.Attempts[0]
		if _, err := wc.Report(ctx, "build-42-1", queue.ReportCommand{
			RunnerID: "r0",
			LeaseID:  leaseRes.LeaseID,
			Results: []queue.ReportResult{{
				AttemptID:  att.AttemptID,
				TestIndex:  att.TestIndex,
				Generation: att.Generation,
				Outcome:    queue.OutcomePassed,
				Timed:      true,
				DurationMS: 250,
			}},
		}); err != nil {
			t.Fatal(err)
		}

		// With GitHub Actions env: report-0.json carries GITHUB_RUN_ID (not --build).
		dir := t.TempDir()
		env := map[string]string{
			"BUNPO_QUEUE_READ_TOKEN": e2eReadTok,
			"GITHUB_ACTIONS":         "true",
			"GITHUB_RUN_ID":          "gh-42",
		}
		code, _, stderr := bunpoEnv(t, env, "", "--queue", srv.URL, "--build", "build-42-1", "--status", "--dir", dir)
		if code != 0 {
			t.Fatalf("--status with env: code=%d stderr=%s", code, stderr)
		}
		if !strings.Contains(stderr, `run "gh-42" (from GitHub Actions)`) {
			t.Fatalf("--status stderr = %q; want run \"gh-42\"", stderr)
		}

		rep := readRunReport(t, dir, 0)
		if rep.RunID != "gh-42" {
			t.Fatalf("report-0.json RunID = %q; want %q", rep.RunID, "gh-42")
		}

		// Merging once then re-running --status + merge deduplicates cleanly.
		code, _, stderr = bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("first queue merge: code=%d stderr=%s", code, stderr)
		}
		code, _, stderr = bunpoEnv(t, env, "", "--queue", srv.URL, "--build", "build-42-1", "--status", "--dir", dir)
		if code != 0 {
			t.Fatalf("second --status: code=%d stderr=%s", code, stderr)
		}
		code, _, stderr = bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 0 || !strings.Contains(stderr, "already merged") {
			t.Fatalf("second queue merge: code=%d stderr=%q", code, stderr)
		}

		// Without any run ID env or flag: report-0.json has empty RunID (never falls back to --build).
		dirLocal := t.TempDir()
		code, _, stderr = bunpoEnv(t, map[string]string{"BUNPO_QUEUE_READ_TOKEN": e2eReadTok}, "",
			"--queue", srv.URL, "--build", "build-42-1", "--status", "--dir", dirLocal)
		if code != 0 {
			t.Fatalf("local --status: code=%d stderr=%s", code, stderr)
		}
		if rep := readRunReport(t, dirLocal, 0); rep.RunID != "" {
			t.Fatalf("local --status RunID = %q; want empty (must not fall back to --build)", rep.RunID)
		}
	})

	t.Run("empty run ID behaves as before (local use, no deduplication)", func(t *testing.T) {
		dir := t.TempDir()
		runShard(t, dir, nil, "0", "2")
		runShard(t, dir, nil, "1", "2")

		code, _, stderr := bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("first local merge: code=%d stderr=%s", code, stderr)
		}

		runShard(t, dir, nil, "0", "2")
		runShard(t, dir, nil, "1", "2")
		code, _, stderr = bunpoEnv(t, nil, "", "merge", "--dir", dir)
		if code != 0 {
			t.Fatalf("second local merge: code=%d stderr=%s", code, stderr)
		}

		got := readTimingFile(t, dir)
		if got.Run != 2 || len(got.Tests["a.py"].Samples) != 2 {
			t.Fatalf("local merges should not deduplicate: run=%d samples=%v", got.Run, got.Tests["a.py"].Samples)
		}
	})
}

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nuggocto/bunpo/internal/timing"
)

func seedTimings(t *testing.T, dir string, durations map[string]int64) {
	t.Helper()

	f := timing.File{Run: 1, Tests: make(map[string]timing.Entry, len(durations))}
	for id, ms := range durations {
		f.Tests[id] = timing.Entry{Samples: []int64{ms}, LastSeen: 1}
	}
	writeTimings(t, dir, f)
}

func TestPlanAndSplitWithSpeeds(t *testing.T) {
	dir := t.TempDir()
	durs := map[string]int64{
		"a.py": 10_000, "b.py": 10_000, "c.py": 10_000,
		"d.py": 10_000, "e.py": 10_000, "f.py": 10_000,
	}
	seedTimings(t, dir, durs)
	list := "a.py\nb.py\nc.py\nd.py\ne.py\nf.py\n"

	// Plan with --speeds 2,1 and consume through split --plan.
	_, stderr := mustBunpo(t, list, "plan", "--total", "2", "--speeds", "2,1", "--dir", dir)
	if !strings.Contains(stderr, "predicted finish from 20s to 20s (speeds 2,1)") {
		t.Fatalf("plan stderr missing predicted finish summary: %s", stderr)
	}

	out0, err0 := mustBunpo(t, "", "split", "--index", "0", "--plan", "--dir", dir)
	out1, _ := mustBunpo(t, "", "split", "--index", "1", "--plan", "--dir", dir)
	if !strings.Contains(err0, "speed 2") {
		t.Fatalf("split 0 stderr missing speed note: %s", err0)
	}

	lines0 := strings.Fields(out0)
	lines1 := strings.Fields(out1)
	if len(lines0) != 4 || len(lines1) != 2 {
		t.Fatalf("shard counts = %d, %d; want 4, 2", len(lines0), len(lines1))
	}

	mustBunpo(t, list, "verify", "--dir", dir)
}

// TestMixedSpeedClosedLoopNoDrift runs 8 consecutive plan -> split --plan ->
// simulated execution at true speeds -> record -> verify -> merge rounds on a
// 2:1 fleet with one 100 s file and 40 five-second files. Without record-time
// speed normalization, fast-machine timings get divided twice and actual wall
// times drift ~24% apart by run 2; with normalization, every round stays balanced.
func TestMixedSpeedClosedLoopNoDrift(t *testing.T) {
	dir := t.TempDir()

	// True speed-1 baseline durations: one 100 s file plus 40 files around 5 s.
	trueMS := map[string]int64{"test_big.py": 100_000}
	var listBuf strings.Builder
	listBuf.WriteString("test_big.py\n")
	for i := range 40 {
		name := fmt.Sprintf("test_%02d.py", i)
		trueMS[name] = int64(4_500 + (i%5)*250) // 4.5 s to 5.5 s
		listBuf.WriteString(name + "\n")
	}
	list := listBuf.String()

	// Seed run 0 from a slow (speed-1) baseline.
	seedTimings(t, dir, trueMS)

	for run := 1; run <= 8; run++ {
		runID := fmt.Sprintf("run-%d", run)
		mustBunpo(t, list, "plan", "--total", "2", "--speeds", "2,1", "--run-id", runID, "--dir", dir)

		out0, _ := mustBunpo(t, "", "split", "--index", "0", "--plan", "--run-id", runID, "--dir", dir)
		out1, _ := mustBunpo(t, "", "split", "--index", "1", "--plan", "--run-id", runID, "--dir", dir)

		// Machine 0 runs at 2x speed (actual ms = trueMS / 2); machine 1 runs at 1x speed.
		var wall0, wall1 int64
		var rep0, rep1 strings.Builder
		for _, f := range strings.Fields(out0) {
			obs := trueMS[f] / 2
			wall0 += obs
			fmt.Fprintf(&rep0, "%s %d\n", f, obs)
		}
		for _, f := range strings.Fields(out1) {
			obs := trueMS[f]
			wall1 += obs
			fmt.Fprintf(&rep1, "%s %d\n", f, obs)
		}

		// Ideal balanced finish is ~100 s per machine; actual wall times must stay
		// within 3 s on every single round (zero feedback-loop drift).
		diff := wall0 - wall1
		if diff < 0 {
			diff = -diff
		}
		if diff > 3_000 {
			t.Fatalf("run %d drifted: machine 0 wall = %d ms, machine 1 wall = %d ms (diff %d ms)", run, wall0, wall1, diff)
		}

		rep0Path := filepath.Join(dir, "lines0.txt")
		rep1Path := filepath.Join(dir, "lines1.txt")
		put(t, rep0Path, []byte(rep0.String()))
		put(t, rep1Path, []byte(rep1.String()))

		_, recErr0 := mustBunpo(t, "", "record", "--index", "0", "--format", "lines", "--dir", dir, rep0Path)
		if !strings.Contains(recErr0, "scaled by speed 2") {
			t.Fatalf("run %d: record 0 stderr missing scaling note: %s", run, recErr0)
		}
		mustBunpo(t, "", "record", "--index", "1", "--format", "lines", "--dir", dir, rep1Path)
		mustBunpo(t, list, "verify", "--dir", dir)
		mustBunpo(t, "", "merge", "--dir", dir)
	}

	// Confirm the big file stayed at its true 100 s speed-1 baseline in timings.json.
	data, err := os.ReadFile(filepath.Join(dir, timingsName))
	if err != nil {
		t.Fatal(err)
	}
	tf, err := timing.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	gotBig := tf.Durations()["test_big.py"]
	if gotBig != 100_000 {
		t.Fatalf("test_big.py baseline duration after 8 runs = %d ms; want 100000", gotBig)
	}
}

func TestSplitSpeedsEnvAndVerifyMismatch(t *testing.T) {
	list := "a.py\nb.py\nc.py\nd.py\ne.py\nf.py\n"
	durs := map[string]int64{
		"a.py": 10_000, "b.py": 10_000, "c.py": 10_000,
		"d.py": 10_000, "e.py": 10_000, "f.py": 10_000,
	}

	t.Run("BUNPO_SPEEDS works in plan (with spaces) and is ignored by split --plan even if invalid", func(t *testing.T) {
		dir := t.TempDir()
		seedTimings(t, dir, durs)
		env := map[string]string{"BUNPO_TOTAL": "2", "BUNPO_SPEEDS": "1.5, 1"}

		code, _, stderr := bunpoEnv(t, env, list, "plan", "--dir", dir)
		if code != 0 {
			t.Fatalf("plan exit %d: %s", code, stderr)
		}
		if !strings.Contains(stderr, "speeds 1.5,1 (from BUNPO_SPEEDS)") {
			t.Fatalf("plan stderr missing BUNPO_SPEEDS source: %s", stderr)
		}

		// Matrix job inherits BUNPO_SPEEDS from top-level workflow env without failing,
		// even if BUNPO_SPEEDS is malformed (split --plan does not use it).
		badEnv := map[string]string{"BUNPO_SPEEDS": "not-valid"}
		code, out0, stderr := bunpoEnv(t, badEnv, "", "split", "--index", "0", "--plan", "--dir", dir)
		if code != 0 {
			t.Fatalf("split --plan exit %d: %s", code, stderr)
		}
		code, out1, stderr := bunpoEnv(t, badEnv, "", "split", "--index", "1", "--plan", "--dir", dir)
		if code != 0 {
			t.Fatalf("split --plan exit %d: %s", code, stderr)
		}
		if len(strings.Fields(out0))+len(strings.Fields(out1)) != 6 {
			t.Fatalf("unexpected total lines: %q / %q", out0, out1)
		}
	})

	t.Run("explicit --speeds with --plan exits 2", func(t *testing.T) {
		dir := t.TempDir()
		code, _, stderr := bunpo(t, "", "split", "--index", "0", "--plan", "--speeds", "2,1", "--dir", dir)
		if code != 2 {
			t.Fatalf("exit %d; want 2 (stderr: %s)", code, stderr)
		}
	})

	t.Run("canonical equivalent --speeds pass verify", func(t *testing.T) {
		dir := t.TempDir()
		seedTimings(t, dir, durs)

		mustBunpo(t, list, "split", "--index", "0", "--total", "2", "--speeds", "1.50, 1.0", "--dir", dir)
		mustBunpo(t, list, "split", "--index", "1", "--total", "2", "--speeds", "1.5,1", "--dir", dir)
		mustBunpo(t, list, "verify", "--dir", dir)
	})

	t.Run("different absolute baselines (1.5,1 vs 3,2) fail verify", func(t *testing.T) {
		dir := t.TempDir()
		seedTimings(t, dir, durs)

		mustBunpo(t, list, "split", "--index", "0", "--total", "2", "--speeds", "1.5,1", "--dir", dir)
		mustBunpo(t, list, "split", "--index", "1", "--total", "2", "--speeds", "3,2", "--dir", dir)
		if code, _, stderr := bunpo(t, list, "verify", "--dir", dir); code != 1 {
			t.Fatalf("verify exit %d; want 1 (stderr: %s)", code, stderr)
		}
	})

	t.Run("unit --speeds 1,1 matches unweighted digest in verify", func(t *testing.T) {
		dir := t.TempDir()
		seedTimings(t, dir, durs)

		mustBunpo(t, list, "split", "--index", "0", "--total", "2", "--speeds", "1.0,1", "--dir", dir)
		mustBunpo(t, list, "split", "--index", "1", "--total", "2", "--dir", dir)
		mustBunpo(t, list, "verify", "--dir", dir)
	})

	t.Run("flag --speeds overrides BUNPO_SPEEDS", func(t *testing.T) {
		dir := t.TempDir()
		seedTimings(t, dir, durs)
		env := map[string]string{"BUNPO_SPEEDS": "bad-value"}

		code, out0, stderr := bunpoEnv(t, env, list, "split", "--index", "0", "--total", "2", "--speeds", "2,1", "--dir", dir)
		if code != 0 {
			t.Fatalf("split exit %d: %s", code, stderr)
		}
		if len(strings.Fields(out0)) != 4 {
			t.Fatalf("machine 0 got %d tests; want 4", len(strings.Fields(out0)))
		}
	})

	t.Run("speed count mismatching CI provider total exits 2 naming provider", func(t *testing.T) {
		dir := t.TempDir()
		env := map[string]string{
			"GITLAB_CI":     "true",
			"CI_NODE_INDEX": "1",
			"CI_NODE_TOTAL": "3",
		}
		code, _, stderr := bunpoEnv(t, env, list, "split", "--speeds", "2,1", "--dir", dir)
		if code != 2 {
			t.Fatalf("exit %d; want 2 (%s)", code, stderr)
		}
		if !strings.Contains(stderr, "CI_NODE_TOTAL=3") {
			t.Fatalf("stderr should name provider total: %s", stderr)
		}
	})

	t.Run("record rejects scaled duration exceeding MaxDurationMS", func(t *testing.T) {
		dir := t.TempDir()
		mustBunpo(t, "a.py\n", "split", "--index", "0", "--total", "1", "--speeds", "1000", "--dir", dir)
		repPath := filepath.Join(dir, "lines.txt")
		// 5,000,000 ms * 1000 = 5,000,000,000 ms > MaxDurationMS (2,592,000,000 ms)
		put(t, repPath, []byte("a.py 5000000\n"))
		code, _, stderr := bunpo(t, "", "record", "--index", "0", "--format", "lines", "--dir", dir, repPath)
		if code != 2 {
			t.Fatalf("record exit %d; want 2 (%s)", code, stderr)
		}
		if !strings.Contains(stderr, "exceeds") {
			t.Fatalf("unexpected stderr: %s", stderr)
		}
	})

	t.Run("dominant warning reflects fastest machine speed", func(t *testing.T) {
		dir := t.TempDir()
		seedTimings(t, dir, map[string]int64{"big.py": 25_000, "a.py": 5_000, "b.py": 5_000, "c.py": 5_000})
		_, stderr := mustBunpo(t, "big.py\na.py\nb.py\nc.py\n", "plan", "--total", "2", "--speeds", "3,1", "--dir", dir)
		if strings.Contains(stderr, "warning:") {
			t.Fatalf("unexpected dominant warning for 25s on 3:1: %s", stderr)
		}

		seedTimings(t, dir, map[string]int64{"big.py": 31_000, "a.py": 3_000, "b.py": 3_000, "c.py": 3_000})
		_, stderr = mustBunpo(t, "big.py\na.py\nb.py\nc.py\n", "plan", "--total", "2", "--speeds", "3,1", "--dir", dir)
		if !strings.Contains(stderr, "exceeds the fastest machine's share") {
			t.Fatalf("missing weighted dominant warning: %s", stderr)
		}
	})

	t.Run("invalid --speeds exits 2 and clears stale manifest and plan", func(t *testing.T) {
		dir := t.TempDir()
		mustBunpo(t, list, "plan", "--total", "2", "--dir", dir)
		mustBunpo(t, list, "split", "--index", "0", "--total", "2", "--dir", dir)

		if code, _, stderr := bunpo(t, list, "split", "--index", "0", "--total", "2", "--speeds", "1,2,3", "--dir", dir); code != 2 {
			t.Fatalf("bad split exit %d; want 2 (%s)", code, stderr)
		}
		if _, err := os.Stat(filepath.Join(dir, "manifest-0.json")); !os.IsNotExist(err) {
			t.Fatalf("stale manifest-0.json was not removed: %v", err)
		}

		if code, _, stderr := bunpo(t, list, "plan", "--total", "2", "--speeds", "", "--dir", dir); code != 2 {
			t.Fatalf("empty plan --speeds exit %d; want 2 (%s)", code, stderr)
		}
		if _, err := os.Stat(filepath.Join(dir, "plan.json")); !os.IsNotExist(err) {
			t.Fatalf("stale plan.json was not removed: %v", err)
		}
	})
}

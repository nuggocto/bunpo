package main

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nuggocto/bunpo/internal/queueapi"
	"github.com/nuggocto/bunpo/internal/timing"
)

func TestSubFileStaticLinesAndJUnitCaseFrom(t *testing.T) {
	t.Run("mixed file and case IDs round-trip with --format lines", func(t *testing.T) {
		dir := t.TempDir()
		seedTimings(t, dir, map[string]int64{
			"tests/fast.py": 1_000,
			"tests/slow.py::TestAPI::test_route[a/b]":    5_000,
			"tests/slow.py::TestAPI::test_escape[a\\b]":  4_000,
			"tests/slow.py::TestAPI::test_spaces[x y z]": 2_000,
		})
		list := strings.Join([]string{
			"tests/fast.py",
			"tests/slow.py::TestAPI::test_route[a/b]",
			`tests/slow.py::TestAPI::test_escape[a\b]`,
			"tests/slow.py::TestAPI::test_spaces[x y z]",
		}, "\n") + "\n"

		out0, _ := mustBunpo(t, list, "split", "--index", "0", "--total", "2", "--dir", dir)
		out1, _ := mustBunpo(t, list, "split", "--index", "1", "--total", "2", "--dir", dir)

		var rep0, rep1 strings.Builder
		for _, id := range strings.Split(strings.TrimSpace(out0), "\n") {
			if id == "tests/slow.py::TestAPI::test_spaces[x y z]" {
				fmt.Fprintf(&rep0, "%s skip\n", id)
			} else {
				fmt.Fprintf(&rep0, "%s 1234\n", id)
			}
		}
		for _, id := range strings.Split(strings.TrimSpace(out1), "\n") {
			if id == "tests/slow.py::TestAPI::test_spaces[x y z]" {
				fmt.Fprintf(&rep1, "%s skip\n", id)
			} else {
				fmt.Fprintf(&rep1, "%s 567\n", id)
			}
		}

		p0 := filepath.Join(dir, "r0.txt")
		p1 := filepath.Join(dir, "r1.txt")
		put(t, p0, []byte(rep0.String()))
		put(t, p1, []byte(rep1.String()))

		mustBunpo(t, "", "record", "--index", "0", "--format", "lines", "--dir", dir, p0)
		mustBunpo(t, "", "record", "--index", "1", "--format", "lines", "--dir", dir, p1)
		mustBunpo(t, list, "verify", "--dir", dir)
		mustBunpo(t, "", "merge", "--dir", dir)

		data, err := os.ReadFile(filepath.Join(dir, timingsName))
		if err != nil {
			t.Fatal(err)
		}
		tf, err := timing.Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		if len(tf.Tests) != 4 {
			t.Fatalf("merged timings has %d entries; want 4", len(tf.Tests))
		}
		// Skipped case stays seen (last_seen updated) without adding a 0 ms sample.
		skipped := tf.Tests["tests/slow.py::TestAPI::test_spaces[x y z]"]
		if len(skipped.Samples) != 1 || skipped.Samples[0] != 2_000 {
			t.Fatalf("skipped case samples = %v; want [2000] unchanged", skipped.Samples)
		}
	})

	t.Run("mixed file and case IDs with JUnit --case-from name and --path-prefix", func(t *testing.T) {
		dir := t.TempDir()
		list := "tests/fast.spec.js\ntests/slow.spec.js::case_one\ntests/slow.spec.js::case_two\n"

		mustBunpo(t, list, "split", "--index", "0", "--total", "1", "--dir", dir)

		xml := `<?xml version="1.0" encoding="UTF-8"?>
<testsuites>
  <testsuite name="fast.spec.js" tests="2">
    <testcase classname="fast.spec.js" name="a" time="0.200"/>
    <testcase classname="fast.spec.js" name="b" time="0.300"/>
  </testsuite>
  <testsuite name="slow.spec.js" tests="2">
    <testcase classname="slow.spec.js" name="case_one" time="1.500"/>
    <testcase classname="slow.spec.js" name="case_two" time="2.000"><failure message="boom"/></testcase>
  </testsuite>
</testsuites>`
		xmlPath := filepath.Join(dir, "junit.xml")
		put(t, xmlPath, []byte(xml))

		// Without --case-from name, record rejects the whole-file entry and hints.
		code, _, stderr := bunpo(t, "", "record", "--index", "0", "--file-from", "classname", "--path-prefix", "tests", "--dir", dir, xmlPath)
		if code != 1 {
			t.Fatalf("record without --case-from exit %d; want 1 (%s)", code, stderr)
		}
		if !strings.Contains(stderr, "--case-from name") {
			t.Fatalf("missing sub-file hint in stderr: %s", stderr)
		}

		// With --case-from name, unsplit file aggregates (500 ms), passing case records 1500 ms, failing case stays untimed.
		mustBunpo(t, "", "record", "--index", "0", "--file-from", "classname", "--case-from", "name", "--path-prefix", "tests", "--dir", dir, xmlPath)
		mustBunpo(t, "", "merge", "--dir", dir)

		data, err := os.ReadFile(filepath.Join(dir, timingsName))
		if err != nil {
			t.Fatal(err)
		}
		tf, err := timing.Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		durs := tf.Durations()
		if durs["tests/fast.spec.js"] != 500 || durs["tests/slow.spec.js::case_one"] != 1500 {
			t.Fatalf("unexpected durations: %v", durs)
		}
		if _, hasFailedTime := durs["tests/slow.spec.js::case_two"]; hasFailedTime {
			t.Fatalf("failing case should not record a time: %v", durs)
		}
		if _, seen := tf.Tests["tests/slow.spec.js::case_two"]; !seen {
			t.Fatal("failing case should stay seen in timings.json")
		}
	})

	t.Run("flag validation rejects bad --case-from and :: in --path-prefix", func(t *testing.T) {
		dir := t.TempDir()
		if code, _, _ := bunpo(t, "", "record", "--index", "0", "--format", "lines", "--case-from", "name", "--dir", dir); code != 2 {
			t.Fatalf("--case-from with --format lines exit %d; want 2", code)
		}
		if code, _, _ := bunpo(t, "", "record", "--index", "0", "--case-from", "classname", "--dir", dir); code != 2 {
			t.Fatalf("invalid --case-from exit %d; want 2", code)
		}
		if code, _, _ := bunpo(t, "", "record", "--index", "0", "--path-prefix", "a::b", "--dir", dir); code != 2 {
			t.Fatalf(":: in --path-prefix exit %d; want 2", code)
		}
	})

	t.Run("live queue handles mixed file and file::selector with --case-from name", func(t *testing.T) {
		const (
			writeTok = "write-token-for-subfile-queue-test"
			readTok  = "read-token-for-subfile-queue-test"
		)
		h, err := queueapi.NewHandler(queueapi.HandlerConfig{
			WriteToken: writeTok,
			ReadToken:  readTok,
		})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(h)
		defer srv.Close()

		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}

		dir := t.TempDir()
		reportPath := filepath.Join(dir, "junit.xml")
		t.Setenv("BUNPO_SUBFILE_HELPER_REPORT", reportPath)

		list := "tests/fast.py\ntests/slow.py::test_alpha\ntests/slow.py::test_beta\n"
		env := map[string]string{
			"BUNPO_QUEUE_TOKEN":      writeTok,
			"BUNPO_QUEUE_READ_TOKEN": readTok,
		}

		code, _, stderr := bunpoEnv(t, env, list,
			"--queue", srv.URL,
			"--build", "subfile-1",
			"--total", "1",
			"--dir", dir,
			"--report", reportPath,
			"--case-from", "name",
			"--", exe, "-test.run=^TestSubFileQueueHelperProcess$",
		)
		if code != 0 {
			t.Fatalf("--queue exit %d: %s", code, stderr)
		}

		code, _, stderr = bunpoEnv(t, env, "", "--queue", srv.URL, "--build", "subfile-1", "--status", "--dir", dir)
		if code != 0 {
			t.Fatalf("--status exit %d: %s", code, stderr)
		}

		mustBunpo(t, "", "merge", "--dir", dir)
		data, err := os.ReadFile(filepath.Join(dir, timingsName))
		if err != nil {
			t.Fatal(err)
		}
		tf, err := timing.Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		durs := tf.Durations()
		if durs["tests/fast.py"] != 100 || durs["tests/slow.py::test_alpha"] != 250 || durs["tests/slow.py::test_beta"] != 250 {
			t.Fatalf("queue merged durations = %v; want fast=100, alpha=250, beta=250", durs)
		}
	})
}

func TestSubFileQueueHelperProcess(t *testing.T) {
	reportPath := os.Getenv("BUNPO_SUBFILE_HELPER_REPORT")
	if reportPath == "" {
		return
	}

	raw, err := os.ReadFile(os.Getenv("BUNPO_TESTS_FILE"))
	if err != nil {
		os.Exit(98)
	}

	var b strings.Builder
	b.WriteString(`<testsuite name="s">`)
	for line := range strings.Lines(string(raw)) {
		id := strings.TrimSpace(line)
		if id == "" {
			continue
		}

		if file, name, ok := strings.Cut(id, "::"); ok {
			fmt.Fprintf(&b, `<testcase file="%s" name="%s" time="0.250"/>`, file, name)
		} else {
			fmt.Fprintf(&b, `<testcase file="%s" name="only" time="0.100"/>`, id)
		}
	}
	b.WriteString(`</testsuite>`)

	if err := os.WriteFile(reportPath, []byte(b.String()), 0o644); err != nil {
		os.Exit(97)
	}

	os.Exit(0)
}

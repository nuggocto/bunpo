//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGuidesParseAndShellSyntax verifies every runner guide's static and
// live-queue workflows parse cleanly and contain valid bash syntax.
func TestGuidesParseAndShellSyntax(t *testing.T) {
	for _, r := range runners {
		t.Run(r.name, func(t *testing.T) {
			path := filepath.Join("..", "docs", "guides", r.name+".md")
			g, err := readGuide(path)
			if err != nil {
				t.Fatalf("readGuide(%s): %v", path, err)
			}

			scripts := []struct {
				name string
				body string
			}{
				{"static machine", g.machineScript},
				{"queue run-batch.sh", g.queueBatchScript},
				{"queue machine", g.queueMachineScript},
				{"queue status", g.queueStatusScript},
				{"queue merge", g.queueMergeScript},
			}
			for _, h := range g.helpers {
				if strings.TrimSpace(h.body) == "" {
					t.Fatalf("%s guide helper %s is empty", r.name, h.path)
				}

				if h.lang == "bash" || h.lang == "sh" {
					scripts = append(scripts, struct{ name, body string }{h.path, h.body})
				}
			}

			if r.subfile != nil {
				if g.subfile == nil {
					t.Fatalf("%s guide missing Splitting a dominant file section", r.name)
				}

				scripts = append(scripts,
					struct{ name, body string }{"subfile static machine", g.subfile.machineScript},
					struct{ name, body string }{"subfile verify", g.subfile.verifyScript},
					struct{ name, body string }{"subfile queue run-batch.sh", g.subfile.queueBatchScript},
					struct{ name, body string }{"subfile queue machine", g.subfile.queueMachineScript},
				)
				for _, h := range g.subfile.helpers {
					if strings.TrimSpace(h.body) == "" {
						t.Fatalf("%s guide sub-file helper %s is empty", r.name, h.path)
					}

					if h.lang == "bash" || h.lang == "sh" {
						scripts = append(scripts, struct{ name, body string }{"subfile " + h.path, h.body})
					}
				}
			}
			for _, sc := range scripts {
				if strings.TrimSpace(sc.body) == "" {
					t.Fatalf("%s guide missing %s script", r.name, sc.name)
				}

				cmd := exec.Command("bash", "-n")
				cmd.Stdin = strings.NewReader(sc.body)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s (%s) bash syntax error: %v\n%s", r.name, sc.name, err, out)
				}
			}
		})
	}
}

func TestFixturesDirCheck(t *testing.T) {
	base := t.TempDir()
	dummyBunpo := filepath.Join(base, "bunpo")
	if err := os.WriteFile(dummyBunpo, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	okDir := filepath.Join(base, "ok-0700")
	if err := os.Mkdir(okDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(okDir, 0o700); err != nil {
		t.Fatal(err)
	}

	worldWritable := filepath.Join(base, "bad-0777")
	if err := os.Mkdir(worldWritable, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(worldWritable, 0o777); err != nil {
		t.Fatal(err)
	}

	symDir := filepath.Join(base, "bad-symlink")
	if err := os.Symlink(okDir, symDir); err != nil {
		t.Fatal(err)
	}

	t.Run("owned 0700 accepted", func(t *testing.T) {
		if _, err := toolPath(t.TempDir(), dummyBunpo, okDir); err != nil {
			t.Fatalf("toolPath(0700) unexpected error: %v", err)
		}
	})

	t.Run("0777 rejected", func(t *testing.T) {
		if _, err := toolPath(t.TempDir(), dummyBunpo, worldWritable); err == nil {
			t.Fatalf("toolPath(0777) succeeded; want error rejecting group/world-writable directory")
		}
	})

	t.Run("symlink rejected", func(t *testing.T) {
		if _, err := toolPath(t.TempDir(), dummyBunpo, symDir); err == nil {
			t.Fatalf("toolPath(symlink) succeeded; want error rejecting symlink")
		}
	})
}

func TestSelectRunnersDockerAvailability(t *testing.T) {
	t.Run("default skips container runners without docker", func(t *testing.T) {
		selected, skipped, err := selectRunners("", false)
		if err != nil {
			t.Fatalf("selectRunners(\"\", false): %v", err)
		}

		if len(skipped) == 0 {
			t.Fatal("expected at least one skipped container runner when docker is missing")
		}

		for _, r := range selected {
			if r.image != "" {
				t.Fatalf("selected container runner %q without docker", r.name)
			}
		}
	})

	t.Run("explicit container runner fails without docker", func(t *testing.T) {
		if _, _, err := selectRunners("cypress", false); err == nil {
			t.Fatal("selectRunners(\"cypress\", false) succeeded; want error")
		}
	})

	t.Run("explicit container runner succeeds with docker", func(t *testing.T) {
		selected, skipped, err := selectRunners("cypress", true)
		if err != nil {
			t.Fatalf("selectRunners(\"cypress\", true): %v", err)
		}

		if len(selected) != 1 || selected[0].name != "cypress" || len(skipped) != 0 {
			t.Fatalf("got selected=%v skipped=%v; want [cypress], []", selected, skipped)
		}
	})
}

func TestGoHelperMatchesDogfood(t *testing.T) {
	g, err := readGuide(filepath.Join("..", "docs", "guides", "go.md"))
	if err != nil {
		t.Fatalf("readGuide(go.md): %v", err)
	}

	var guideHelper string
	for _, h := range g.helpers {
		if h.path == "tool/bunpo_times.go" {
			guideHelper = h.body
			break
		}
	}

	if guideHelper == "" {
		t.Fatal("docs/guides/go.md missing tool/bunpo_times.go helper")
	}

	dogfood, err := os.ReadFile(filepath.Join("..", "scripts", "bunpo_times.go"))
	if err != nil {
		t.Fatalf("read scripts/bunpo_times.go: %v", err)
	}

	if guideHelper != string(dogfood) {
		t.Fatal("docs/guides/go.md tool/bunpo_times.go differs from scripts/bunpo_times.go")
	}
}

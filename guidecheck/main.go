//go:build unix

// Command guidecheck runs the static and live-queue shell steps of every guide
// in docs/guides against the real test runners, the way a GitHub Actions
// "shell: bash" step runs them, and checks that each guide selects exactly the
// assigned files and fails when it should. It needs the runners that
// internal/junit/testdata/generate.sh installs.
//
// Container runners need Docker on Linux, because --network=host behaves
// differently on Docker Desktop. When docker is missing and -runners is unset,
// guidecheck skips container runners and still checks the host runners.
//
//	internal/junit/testdata/generate.sh
//	go build -o bin/bunpo ./cmd/bunpo
//	go run ./guidecheck -bunpo bin/bunpo
package main

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// runner describes one guide and the sample suite it runs on.
type runner struct {
	name       string
	image      string // optional Docker image; empty runs on the host
	testDir    string // removed to make discovery fail
	failing    string // the sample file with a failing test
	reportFile string // report written by run-batch.sh
	holdPath   string // sorts first; sleeps when BUNPO_KILL_MARKER is set
	holdBody   string
	killPath   string // kills its runner process group mid-batch
	killBody   string
	// pathToID maps a suite file path to the identifier bunpo splits when they
	// differ (for example Java class names). Nil means the path itself.
	pathToID func(string) string
	// decoys are extra test files. One path contains an assigned path and
	// one name holds glob characters, so a runner that reads arguments as
	// patterns runs a file it was not given.
	decoys map[string]string
	// subfile configures the dominant-file sub-file splitting scenario when
	// the guide documents "## Splitting a dominant file".
	subfile *subfileFixture
}

type subfileFixture struct {
	dominantPath     string            // file split into file::selector cases
	dominantBody     string            // multi-case file including one failing and one skipped case (static mode)
	dominantPassBody string            // multi-case file without failing cases (queue mode)
	failingID        string            // failing file::selector inside dominantBody
	skippedID        string            // skipped file::selector inside dominantBody and dominantPassBody
	extraFiles       map[string]string // optional support/spec files written for sub-file scenarios (e.g. RSpec shared examples)
}

func (r runner) testID(path string) string {
	if r.pathToID != nil {
		return r.pathToID(path)
	}

	return path
}

var runners = []runner{
	{
		name: "pytest", testDir: "tests", failing: "tests/sub/test_fails.py", reportFile: "junit.xml",
		holdPath: "tests/test_00_hold.py",
		holdBody: "import os, pathlib, time\n\ndef test_hold():\n    m = os.environ.get('BUNPO_KILL_MARKER')\n    if m:\n        pathlib.Path(m).write_text('started')\n        time.sleep(20)\n",
		killPath: "tests/test_zz_kill.py",
		killBody: "import os, signal\n\ndef test_kill():\n    os.kill(0, signal.SIGKILL)\n",
		subfile: &subfileFixture{
			dominantPath: "tests/test_slow.py",
			failingID:    "tests/test_slow.py::TestBox::test_fail",
			skippedID:    "tests/test_slow.py::TestBox::test_skip",
			dominantBody: `import pytest

def test_top():
    assert True

class TestBox:
    @pytest.mark.parametrize("x", ["a/b", "a b", r"a\b"])
    def test_param(self, x):
        assert x

    def test_fail(self):
        assert False

    @pytest.mark.skip(reason="example")
    def test_skip(self):
        pass
`,
			dominantPassBody: `import pytest

def test_top():
    assert True

class TestBox:
    @pytest.mark.parametrize("x", ["a/b", "a b", r"a\b"])
    def test_param(self, x):
        assert x

    @pytest.mark.skip(reason="example")
    def test_skip(self):
        pass
`,
		},
	},

	{
		name: "jest", testDir: "tests", failing: "tests/sub/fails.test.js", reportFile: "junit.xml",
		holdPath: "tests/00_hold.test.js",
		holdBody: jsHold(""),
		killPath: "tests/zz_kill.test.js",
		killBody: jsKill(""),
		decoys: map[string]string{
			"other/tests/fast.test.js": jsTest(""),
			"tests/[ab].test.js":       jsTest(""),
			"tests/a.test.js":          jsTest(""),
		},
	},

	{
		name: "vitest", testDir: "tests", failing: "tests/sub/fails.test.js", reportFile: "bunpo-times.txt",
		holdPath: "tests/00_hold.test.js",
		holdBody: jsHold(`import { test } from "vitest";`),
		killPath: "tests/zz_kill.test.js",
		killBody: jsKill(`import { test } from "vitest";`),
		decoys: map[string]string{
			"other/tests/fast.test.js": jsTest(`import { test } from "vitest";`),
			"tests/[ab].test.js":       jsTest(`import { test } from "vitest";`),
			"tests/a.test.js":          jsTest(`import { test } from "vitest";`),
		},
	},

	{
		name: "rspec", testDir: "spec", failing: "spec/sub/fails_spec.rb", reportFile: "junit.xml",
		holdPath: "spec/00_hold_spec.rb",
		holdBody: "RSpec.describe('hold') do\n  it('waits when marked') do\n    if (m = ENV['BUNPO_KILL_MARKER'])\n      File.write(m, 'started')\n      sleep 20\n    end\n  end\nend\n",
		killPath: "spec/zz_kill_spec.rb",
		killBody: "RSpec.describe('kill') { it('kills runner') { Process.kill('KILL', 0) } }\n",
		decoys: map[string]string{
			"spec/x/spec/fast_spec.rb": rubyTest(),
			"spec/[ab]_spec.rb":        rubyTest(),
			"spec/a_spec.rb":           rubyTest(),
		},
		subfile: &subfileFixture{
			dominantPath: "spec/slow_spec.rb",
			failingID:    "spec/slow_spec.rb::[1:3:4]",
			skippedID:    "spec/slow_spec.rb::[1:3:3]",
			extraFiles: map[string]string{
				"spec/support/shared.rb": "RSpec.shared_examples \"shared check\" do\n  it(\"passes from shared file\") { expect(true).to be(true) }\nend\n",
				"spec/fast_spec.rb":      "require_relative \"support/shared\"\n\nRSpec.describe \"fast\" do\n  it(\"adds\") { expect(1 + 1).to eq(2) }\n  it_behaves_like \"shared check\"\nend\n",
			},
			dominantBody: `require_relative "support/shared"

RSpec.describe "slow" do
  it("one") { expect(1).to eq(1) }
  it_behaves_like "shared check"
  context "nested" do
    it("two") { expect(2).to eq(2) }
    it("three") { expect(3).to eq(3) }
    it("skips") { skip "example" }
    it("fails") { expect(1).to eq(2) }
  end
end
`,
			dominantPassBody: `require_relative "support/shared"

RSpec.describe "slow" do
  it("one") { expect(1).to eq(1) }
  it_behaves_like "shared check"
  context "nested" do
    it("two") { expect(2).to eq(2) }
    it("three") { expect(3).to eq(3) }
    it("skips") { skip "example" }
  end
end
`,
		},
	},

	{
		name: "playwright", testDir: "tests", failing: "tests/sub/fails.spec.js", reportFile: "junit.xml",
		holdPath: "tests/00_hold.spec.js",
		holdBody: pwHold(),
		killPath: "tests/zz_kill.spec.js",
		killBody: pwKill(),
		decoys: map[string]string{
			"tests/x/tests/sub/fails.spec.js": jsTest(`const { test } = require("@playwright/test");`),
			"tests/[ab].spec.js":              jsTest(`const { test } = require("@playwright/test");`),
			"tests/a.spec.js":                 jsTest(`const { test } = require("@playwright/test");`),
		},
		subfile: &subfileFixture{
			dominantPath: "tests/slow.spec.js",
			failingID:    "tests/slow.spec.js::7:3",
			skippedID:    "tests/slow.spec.js::6:8",
			dominantBody: `const { test, expect } = require("@playwright/test");
test("one", () => { expect(1).toBe(1); });
test.describe("nested", () => {
  test("two", () => { expect(2).toBe(2); });
  test("three", () => { expect(3).toBe(3); });
  test.skip("skips", () => {});
  test("fails", () => { expect(1).toBe(2); });
});
`,
			dominantPassBody: `const { test, expect } = require("@playwright/test");
test("one", () => { expect(1).toBe(1); });
test.describe("nested", () => {
  test("two", () => { expect(2).toBe(2); });
  test("three", () => { expect(3).toBe(3); });
  test.skip("skips", () => {});
});
`,
		},
	},

	{
		name: "bun", testDir: "tests", failing: "tests/sub/fails.test.js", reportFile: "junit.xml",
		holdPath: "tests/00_hold.test.js",
		holdBody: jsHold(`import { test } from "bun:test";`),
		killPath: "tests/zz_kill.test.js",
		killBody: jsKill(`import { test } from "bun:test";`),
		decoys: map[string]string{
			"other/tests/fast.test.js": jsTest(`import { test } from "bun:test";`),
			"tests/[ab].test.js":       jsTest(`import { test } from "bun:test";`),
			"tests/a.test.js":          jsTest(`import { test } from "bun:test";`),
		},
	},

	{
		name: "minitest", testDir: "test", failing: "test/sub/fails_test.rb", reportFile: "junit/TEST-minitest.xml",
		holdPath: "test/00_hold_test.rb",
		holdBody: "require \"minitest/autorun\"\nclass HoldTest < Minitest::Test\n  def test_hold\n    if (m = ENV['BUNPO_KILL_MARKER'])\n      File.write(m, 'started')\n      sleep 20\n    end\n  end\nend\n",
		killPath: "test/zz_kill_test.rb",
		killBody: "require \"minitest/autorun\"\nclass KillTest < Minitest::Test\n  def test_kill\n    Process.kill('KILL', 0)\n  end\nend\n",
		decoys: map[string]string{
			"test/x/test/fast_test.rb": minitestTest("DecoyNestedTest"),
			"test/[ab]_test.rb":        minitestTest("DecoyGlobTest"),
			"test/a_test.rb":           minitestTest("DecoyATest"),
		},
	},

	{
		name: "cypress", image: "cypress/included:16.5.0",
		testDir: "cypress/e2e", failing: "cypress/e2e/sub/fails.cy.js", reportFile: "bunpo-times.txt",
		holdPath: "cypress/e2e/00_hold.cy.js",
		holdBody: "describe(\"hold\", () => {\n  it(\"waits when marked\", () => {\n    cy.task(\"hold\", null, { timeout: 25000 });\n  });\n});\n",
		killPath: "cypress/e2e/zz_kill.cy.js",
		killBody: "describe(\"kill\", () => {\n  it(\"kills runner\", () => {\n    cy.task(\"kill\");\n  });\n});\n",
		decoys: map[string]string{
			"other/cypress/e2e/fast.cy.js": cypressTest(),
			"cypress/e2e/[ab].cy.js":       cypressTest(),
			"cypress/e2e/a.cy.js":          cypressTest(),
		},
	},

	{
		name: "phpunit", image: "php:8.4.28-cli-trixie",
		testDir: "tests", failing: "tests/Sub/FailsTest.php", reportFile: "junit.xml",
		holdPath: "tests/A00HoldTest.php",
		holdBody: "<?php\ndeclare(strict_types=1);\nuse PHPUnit\\Framework\\TestCase;\nfinal class A00HoldTest extends TestCase {\n    public function testHold(): void {\n        $m = getenv('BUNPO_KILL_MARKER');\n        if ($m !== false && $m !== '') {\n            file_put_contents($m, 'started');\n            sleep(20);\n        }\n        $this->assertTrue(true);\n    }\n}\n",
		killPath: "tests/ZzKillTest.php",
		killBody: "<?php\ndeclare(strict_types=1);\nuse PHPUnit\\Framework\\TestCase;\nfinal class ZzKillTest extends TestCase {\n    public function testKill(): void {\n        posix_kill(0, 9);\n    }\n}\n",
		decoys: map[string]string{
			"tests/X/tests/FastTest.php": phpunitTest("X", "FastTest"),
			"tests/ATest.php":            phpunitTest("", "ATest"),
		},
	},

	{
		name: "java", image: "maven:3.9.16-eclipse-temurin-21-noble",
		testDir: "src/test/java", failing: "src/test/java/com/example/sub/FailsTest.java", reportFile: "junit.xml",
		holdPath: "src/test/java/com/example/A00HoldTest.java",
		holdBody: "package com.example;\nimport java.nio.file.Files;\nimport java.nio.file.Path;\nimport org.junit.jupiter.api.Test;\nclass A00HoldTest {\n  @Test void hold() throws Exception {\n    String m = System.getenv(\"BUNPO_KILL_MARKER\");\n    if (m != null && !m.isEmpty()) {\n      Files.writeString(Path.of(m), \"started\");\n      Thread.sleep(20000);\n    }\n  }\n}\n",
		killPath: "src/test/java/com/example/ZzKillTest.java",
		killBody: "package com.example;\nimport org.junit.jupiter.api.Test;\nclass ZzKillTest {\n  @Test void kill() throws Exception {\n    new ProcessBuilder(\"sh\", \"-c\", \"kill -9 0\").start().waitFor();\n  }\n}\n",
		pathToID: javaPathToClass,
		decoys: map[string]string{
			"src/test/java/other/com/example/FastTest.java": javaTest("other.com.example", "FastTest"),
			"src/test/java/com/example/FastTestExtra.java":  javaTest("com.example", "FastTestExtra"),
		},
	},

	{
		name: "csharp", image: "mcr.microsoft.com/dotnet/sdk:10.0.404-noble",
		testDir: "Tests", failing: "Tests/Sub/FailsTests.cs", reportFile: "junit.xml",
		holdPath: "Tests/A00HoldTests.cs",
		holdBody: "using Xunit;\nnamespace Sample;\npublic class A00HoldTests {\n    [Fact]\n    public void Hold() {\n        var m = Environment.GetEnvironmentVariable(\"BUNPO_KILL_MARKER\");\n        if (!string.IsNullOrEmpty(m)) {\n            File.WriteAllText(m, \"started\");\n            Thread.Sleep(20000);\n        }\n        Assert.True(true);\n    }\n}\n",
		killPath: "Tests/ZzKillTests.cs",
		killBody: "using System.Diagnostics;\nusing Xunit;\nnamespace Sample;\npublic class ZzKillTests {\n    [Fact]\n    public void Kill() {\n        Process.Start(\"sh\", \"-c \\\"kill -9 0\\\"\")!.WaitForExit();\n    }\n}\n",
		pathToID: csharpPathToClass,
		decoys: map[string]string{
			"Tests/Other/FastTests.cs": csharpTest("Other.Sample", "FastTests"),
			"Tests/FastTestsExtra.cs":  csharpTest("Sample", "FastTestsExtra"),
			"Tests/OuterTests.cs":      "using Xunit;\nnamespace Sample;\npublic class OuterTests {\n    [Fact] public void Outer() => Assert.True(true);\n    public class Nested {\n        [Fact] public void Inner() => Assert.True(true);\n    }\n}\n",
		},
	},

	{
		name: "dart", image: "dart:3.14.2-sdk",
		testDir: "test", failing: "test/sub/fails_test.dart", reportFile: "bunpo-times.txt",
		holdPath: "test/00_hold_test.dart",
		holdBody: "import 'dart:io';\nimport 'package:test/test.dart';\nvoid main() {\n  test('hold', () {\n    final m = Platform.environment['BUNPO_KILL_MARKER'];\n    if (m != null && m.isNotEmpty) {\n      File(m).writeAsStringSync('started');\n      sleep(const Duration(seconds: 20));\n    }\n    expect(true, isTrue);\n  });\n}\n",
		killPath: "test/zz_kill_test.dart",
		killBody: "import 'dart:io';\nimport 'package:test/test.dart';\nvoid main() {\n  test('kill', () {\n    Process.runSync('sh', ['-c', 'kill -9 0']);\n  });\n}\n",
		decoys: map[string]string{
			"other/test/fast_test.dart": dartTest(),
			"test/[ab]_test.dart":       dartTest(),
			"test/a_test.dart":          dartTest(),
		},
	},

	{
		name:    "go",
		testDir: "pkg", failing: "pkg/sub/fails/fails_test.go", reportFile: "bunpo-times.txt",
		holdPath: "pkg/a00hold/hold_test.go",
		holdBody: "package a00hold\n\nimport (\n\t\"os\"\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestHold(t *testing.T) {\n\tif m := os.Getenv(\"BUNPO_KILL_MARKER\"); m != \"\" {\n\t\t_ = os.WriteFile(m, []byte(\"started\"), 0o644)\n\t\ttime.Sleep(20 * time.Second)\n\t}\n}\n",
		killPath: "pkg/zzkill/kill_test.go",
		killBody: "package zzkill\n\nimport (\n\t\"syscall\"\n\t\"testing\"\n)\n\nfunc TestKill(t *testing.T) {\n\t_ = syscall.Kill(0, syscall.SIGKILL)\n}\n",
		pathToID: goPathToPkg,
		decoys: map[string]string{
			"root_test.go":                   goTest("sample"),
			"pkg/internal/priv/priv_test.go": goTest("priv"),
			"pkg/slow/nested/decoy_test.go":  goTest("nested"),
			"pkg/slowextra/decoy_test.go":    goTest("slowextra"),
		},
	},

	{
		name: "swift", image: "swift:6.4.3-noble",
		testDir: "Tests", failing: "Tests/SampleTests/Sub/FailsTests.swift", reportFile: "junit.xml",
		holdPath: "Tests/SampleTests/A00HoldTests.swift",
		holdBody: "import Foundation\nimport Testing\n\n@Suite struct A00HoldTests {\n    @Test func hold() {\n        if let m = ProcessInfo.processInfo.environment[\"BUNPO_KILL_MARKER\"], !m.isEmpty {\n            try? \"started\".write(toFile: m, atomically: true, encoding: .utf8)\n            Thread.sleep(forTimeInterval: 20)\n        }\n    }\n}\n",
		killPath: "Tests/SampleTests/ZzKillTests.swift",
		killBody: "#if canImport(Glibc)\nimport Glibc\n#elseif canImport(Darwin)\nimport Darwin\n#endif\nimport Testing\n\n@Suite struct ZzKillTests {\n    @Test func killRunner() {\n        kill(0, SIGKILL)\n    }\n}\n",
		pathToID: swiftPathToSuite,
		decoys: map[string]string{
			"Tests/SampleTests/FastTestsExtra.swift": "import Testing\n\n@Suite struct FastTestsExtra {\n    @Test func decoy() { #expect(true) }\n}\n",
			"Tests/SampleTests/OuterTests.swift":     "import Testing\n\n@Suite struct OuterTests {\n    @Test func outer() { #expect(true) }\n    @Suite struct Inner {\n        @Test func inner() { #expect(true) }\n    }\n}\n",
			"Tests/SampleTests/LegacyXCTests.swift":  "import XCTest\n\nfinal class LegacyXCTests: XCTestCase {\n    func testLegacy() { XCTAssertTrue(true) }\n}\n",
		},
	},
}

func jsTest(imports string) string {
	return imports + "\n\ntest(\"decoy\", () => {});\n"
}

func jsHold(imports string) string {
	if imports != "" {
		return imports + `
import fs from "node:fs";
test("hold", async () => {
  const m = process.env.BUNPO_KILL_MARKER;
  if (m) {
    fs.writeFileSync(m, "started");
    await new Promise((r) => setTimeout(r, 20000));
  }
}, 25000);
`
	}

	return `const fs = require("node:fs");
test("hold", async () => {
  const m = process.env.BUNPO_KILL_MARKER;
  if (m) {
    fs.writeFileSync(m, "started");
    await new Promise((r) => setTimeout(r, 20000));
  }
}, 25000);
`
}

func jsKill(imports string) string {
	return imports + "\ntest(\"kill\", () => { process.kill(0, \"SIGKILL\"); });\n"
}

func pwHold() string {
	return `const fs = require("node:fs");
const { test } = require("@playwright/test");
test("hold", async () => {
  const m = process.env.BUNPO_KILL_MARKER;
  if (m) {
    fs.writeFileSync(m, "started");
    await new Promise((r) => setTimeout(r, 20000));
  }
});
`
}

func pwKill() string {
	return `const { test } = require("@playwright/test");
test("kill", async () => {
  process.kill(0, "SIGKILL");
});
`
}

func rubyTest() string {
	return "RSpec.describe(\"decoy\") { it(\"passes\") {} }\n"
}

func minitestTest(className string) string {
	return "require \"minitest/autorun\"\nclass " + className + " < Minitest::Test\n  def test_decoy\n    assert true\n  end\nend\n"
}

func cypressTest() string {
	return "describe(\"decoy\", () => {\n  it(\"passes\", () => {});\n});\n"
}

func phpunitTest(namespace, className string) string {
	ns := ""
	if namespace != "" {
		ns = "namespace " + namespace + ";\n"
	}

	return "<?php\ndeclare(strict_types=1);\n" + ns + "use PHPUnit\\Framework\\TestCase;\nfinal class " + className + " extends TestCase {\n    public function testDecoy(): void { $this->assertTrue(true); }\n}\n"
}

func javaPathToClass(path string) string {
	s := strings.TrimPrefix(path, "src/test/java/")
	s = strings.TrimSuffix(s, ".java")
	return strings.ReplaceAll(s, "/", ".")
}

func javaTest(pkg, className string) string {
	return "package " + pkg + ";\nimport org.junit.jupiter.api.Test;\nclass " + className + " {\n  @Test void decoy() {}\n}\n"
}

func csharpPathToClass(path string) string {
	s := strings.TrimPrefix(path, "Tests/")
	s = strings.TrimSuffix(s, ".cs")
	return "Sample." + strings.ReplaceAll(s, "/", ".")
}

func csharpTest(ns, className string) string {
	return "using Xunit;\nnamespace " + ns + ";\npublic class " + className + " {\n    [Fact] public void Decoy() => Assert.True(true);\n}\n"
}

func dartTest() string {
	return "import 'package:test/test.dart';\nvoid main() { test('decoy', () => expect(true, isTrue)); }\n"
}

func goPathToPkg(path string) string {
	dir := filepath.ToSlash(filepath.Dir(path))
	if dir == "." {
		return "example.com/sample"
	}

	return "example.com/sample/" + dir
}

func goTest(pkg string) string {
	return "package " + pkg + "\n\nimport \"testing\"\n\nfunc TestDecoy(t *testing.T) {}\n"
}

func swiftPathToSuite(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".swift")
	return "SampleTests." + base
}

// helperScript is a named helper file extracted from a guide's
// "Save this helper as `<path>`:" fenced code block.
type helperScript struct {
	path string
	lang string
	body string
}

// subfileGuide holds the helpers and scripts from "## Splitting a dominant file".
type subfileGuide struct {
	helpers            []helperScript
	machineScript      string
	verifyScript       string
	queueBatchScript   string
	queueMachineScript string
}

// guide holds the parts of a guide's static and live-queue workflows that guidecheck runs.
type guide struct {
	machineScript      string
	machineEnv         map[string]string
	listCommand        string
	vitestConfig       string
	cypressConfig      string
	helpers            []helperScript
	queueBatchScript   string
	queueMachineScript string
	queueStatusScript  string
	queueMergeScript   string
	subfile            *subfileGuide
}

type scenario struct {
	name     string
	machines int
	decoys   bool
	noTests  bool // remove the test directory, so discovery fails
	subfile  bool // run the guide's "## Splitting a dominant file" recipe
}

var scenarios = []scenario{
	{name: "two machines", machines: 2},
	{name: "decoy files", machines: 2, decoys: true},
	{name: "failed discovery", machines: 2, noTests: true},
	{name: "empty shards", machines: 6},
	{name: "sub-file split", machines: 2, decoys: true, subfile: true},
}

func main() {
	os.Exit(run())
}

func run() int {
	bunpo := flag.String("bunpo", "bin/bunpo", "path to the bunpo binary")
	server := flag.String("server", "", "path to bunpo-server binary (built automatically if empty)")
	fixtures := flag.String("fixtures", "/tmp/bunpo-fixtures", "where generate.sh installed the runners")
	mode := flag.String("mode", "all", `which sections to check: "all", "static", or "queue"`)
	runnerFilter := flag.String("runners", "", "comma-separated runner names to check (default: all)")
	flag.Parse()

	if *mode != "all" && *mode != "static" && *mode != "queue" {
		fmt.Fprintf(os.Stderr, "guidecheck: invalid -mode %q: want all, static, or queue\n", *mode)
		return 1
	}

	selected, skipped, err := selectRunners(*runnerFilter, dockerInPath())
	if err != nil {
		fmt.Fprintln(os.Stderr, "guidecheck:", err)
		return 1
	}

	if len(skipped) > 0 {
		fmt.Fprintf(os.Stderr, "guidecheck: docker not found; skipping container runners: %s\n", strings.Join(skipped, ", "))
	}

	if err := checkFixturesDir(*fixtures); err != nil {
		fmt.Fprintln(os.Stderr, "guidecheck:", err)
		return 1
	}

	work, err := os.MkdirTemp("", "bunpo-guidecheck")
	if err != nil {
		fmt.Fprintln(os.Stderr, "guidecheck:", err)
		return 1
	}
	defer os.RemoveAll(work)

	path, err := toolPath(work, *bunpo, *fixtures)
	if err != nil {
		fmt.Fprintln(os.Stderr, "guidecheck:", err)
		return 1
	}

	containers := newContainerTracker()
	baseEnv := execEnv{
		work:       work,
		fixtures:   *fixtures,
		path:       path,
		containers: containers,
	}

	var srvMu sync.Mutex
	var activeSrv *queueServer
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-sigCh
		containers.killAll()
		srvMu.Lock()
		s := activeSrv
		srvMu.Unlock()
		s.stop()
		os.RemoveAll(work)
		os.Exit(130)
	}()
	defer func() {
		signal.Stop(sigCh)
		containers.killAll()
	}()

	guides := make([]guide, len(selected))
	for i, r := range selected {
		g, err := readGuide(filepath.Join("docs", "guides", r.name+".md"))
		if err != nil {
			fmt.Fprintln(os.Stderr, "guidecheck:", err)
			return 1
		}

		guides[i] = g
	}

	failed := false
	if *mode == "all" || *mode == "static" {
		t0 := time.Now()

		for i, r := range selected {
			renv := baseEnv.forRunner(r)
			for _, s := range scenarios {
				if s.subfile && (r.subfile == nil || guides[i].subfile == nil) {
					continue
				}

				if s.decoys && r.decoys == nil && !s.subfile {
					continue
				}

				dir := filepath.Join(work, "static", r.name, strings.ReplaceAll(s.name, " ", "-"))
				problem := check(dir, r, guides[i], s, renv)

				result := "ok"
				if problem != nil {
					result, failed = "FAIL: "+problem.Error(), true
				}

				fmt.Printf("%-11s %-26s %s\n", r.name, s.name, result)
			}
		}

		fmt.Printf("static checks finished in %s\n", time.Since(t0).Round(time.Millisecond))
	}

	if *mode == "all" || *mode == "queue" {
		t0 := time.Now()
		srv, err := startQueueServer(work, *server)
		if err != nil {
			fmt.Fprintln(os.Stderr, "guidecheck:", err)
			return 1
		}

		srvMu.Lock()
		activeSrv = srv
		srvMu.Unlock()
		defer srv.stop()

		type row struct {
			runner, scenario, result string
			failed                   bool
		}
		results := make([][]row, len(selected))
		var wg sync.WaitGroup
		// Run each runner's queue scenarios in its own goroutine so the 10 s
		// killed-machine lease expiries overlap across runners.
		for i, r := range selected {
			wg.Add(1)

			go func(idx int, r runner, g guide) {
				defer wg.Done()
				renv := baseEnv.forRunner(r)
				var rows []row
				for _, qs := range queueScenarios {
					if qs.subfile && (r.subfile == nil || g.subfile == nil) {
						continue
					}

					if qs.decoys && r.decoys == nil && !qs.subfile {
						continue
					}

					if qs.playwrightSetup && r.name != "playwright" {
						continue
					}

					dir := filepath.Join(work, "queue", r.name, strings.ReplaceAll(qs.name, " ", "-"))
					problem := checkQueue(dir, r, g, qs, renv, srv.url)
					res := "ok"
					bad := false
					if problem != nil {
						res, bad = "FAIL: "+problem.Error(), true
					}

					rows = append(rows, row{runner: r.name, scenario: qs.name, result: res, failed: bad})
				}

				results[idx] = rows
			}(i, r, guides[i])
		}

		wg.Wait()

		for _, rows := range results {
			for _, row := range rows {
				if row.failed {
					failed = true
				}

				fmt.Printf("%-11s %-26s %s\n", row.runner, row.scenario, row.result)
			}
		}

		fmt.Printf("queue checks finished in %s\n", time.Since(t0).Round(time.Millisecond))
	}

	if failed {
		return 1
	}

	return 0
}

func dockerInPath() bool {
	_, err := exec.LookPath("docker")
	return err == nil
}

func selectRunners(filter string, hasDocker bool) ([]runner, []string, error) {
	if strings.TrimSpace(filter) == "" {
		var out []runner
		var skipped []string
		for _, r := range runners {
			if r.image != "" && !hasDocker {
				skipped = append(skipped, r.name)
				continue
			}

			out = append(out, r)
		}

		return out, skipped, nil
	}

	byName := make(map[string]runner, len(runners))
	for _, r := range runners {
		byName[r.name] = r
	}

	var out []runner
	seen := make(map[string]bool)
	for raw := range strings.SplitSeq(filter, ",") {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}

		r, ok := byName[name]
		if !ok {
			return nil, nil, fmt.Errorf("unknown runner %q", name)
		}

		if r.image != "" && !hasDocker {
			return nil, nil, fmt.Errorf("runner %q requires docker, which is not in PATH", r.name)
		}

		if !seen[name] {
			seen[name] = true
			out = append(out, r)
		}
	}

	if len(out) == 0 {
		return nil, nil, errors.New("-runners must name at least one runner")
	}

	return out, nil, nil
}

// check runs one static scenario and returns what went wrong, if anything.
func check(dir string, r runner, g guide, s scenario, renv execEnv) error {
	var reports []string
	var machinesWithCases int
	machineScript := g.machineScript
	verifyScript := g.listCommand + " | bunpo verify"
	if s.subfile {
		machineScript = g.subfile.machineScript
		verifyScript = g.subfile.verifyScript
	}

	for i := range s.machines {
		m := filepath.Join(dir, fmt.Sprintf("machine-%d", i))
		if err := prepareSuite(m, r, g, s, renv.fixtures); err != nil {
			return err
		}

		env := map[string]string{"INDEX": fmt.Sprint(i), "TOTAL": fmt.Sprint(s.machines), "PATH": renv.path}
		for k, v := range g.machineEnv {
			env[k] = v
		}

		code, output := renv.shell(m, machineScript, "", env)

		if s.noTests {
			if code == 0 {
				return fmt.Errorf("machine %d passed with no test files to find", i)
			}

			continue
		}

		share, err := readShare(filepath.Join(m, ".bunpo", fmt.Sprintf("manifest-%d.json", i)))
		if err != nil {
			return fmt.Errorf("machine %d: %v\n%s", i, err, output)
		}

		if s.subfile {
			prefix := r.subfile.dominantPath + "::"
			hasCase := false
			for _, id := range share {
				if id == r.subfile.dominantPath {
					return fmt.Errorf("machine %d assigned bare dominant file %q alongside sub-file split", i, id)
				}

				if strings.HasPrefix(id, prefix) {
					hasCase = true
				}
			}

			if hasCase {
				machinesWithCases++
			}
		}

		want := 0
		if slices.Contains(share, r.testID(r.failing)) || (s.subfile && slices.Contains(share, r.subfile.failingID)) {
			want = 1 // the sample suite fails on purpose
		}

		if code != want {
			return fmt.Errorf("machine %d exited %d, want %d\n%s", i, code, want, output)
		}

		report := filepath.Join(m, ".bunpo", fmt.Sprintf("report-%d.json", i))
		reported, err := readReported(report)
		if err != nil {
			return fmt.Errorf("machine %d: %v\n%s", i, err, output)
		}

		if !slices.Equal(reported, share) {
			return fmt.Errorf("machine %d reported %q, want %q\n%s", i, reported, share, output)
		}

		reports = append(reports, report, filepath.Join(m, ".bunpo", fmt.Sprintf("manifest-%d.json", i)))
	}

	if s.subfile && machinesWithCases < 2 {
		return fmt.Errorf("dominant file %s cases landed on %d machine(s); want split across >= 2 machines", r.subfile.dominantPath, machinesWithCases)
	}

	final := filepath.Join(dir, "final")
	if err := prepareSuite(final, r, g, s, renv.fixtures); err != nil {
		return err
	}

	for _, f := range reports {
		if err := copyFile(f, filepath.Join(final, ".bunpo", filepath.Base(f))); err != nil {
			return err
		}
	}

	verifyCode, output := renv.shell(final, verifyScript, "", map[string]string{"PATH": renv.path})
	switch {
	case s.noTests && verifyCode == 0:
		return errors.New("verify passed with no test files to find")

	case !s.noTests && verifyCode != 0:
		return fmt.Errorf("verify exited %d\n%s", verifyCode, output)
	}

	if s.noTests {
		return nil
	}

	if code, output := renv.host().shell(final, "bunpo merge", "", map[string]string{"PATH": renv.path}); code != 0 {
		return fmt.Errorf("merge exited %d\n%s", code, output)
	}

	if s.subfile {
		if err := verifySubfileTimings(filepath.Join(final, ".bunpo", "timings.json"), r.subfile.dominantPath, []string{r.subfile.failingID, r.subfile.skippedID}); err != nil {
			return err
		}
	}

	return nil
}

// prepareSuite copies the runner's sample suite into dir, with the guide's
// config and the scenario's decoys, and links the installed node modules.
func prepareSuite(dir string, r runner, g guide, s scenario, fixtures string) error {
	src := filepath.Join("internal", "junit", "testdata", r.name, "suite")
	if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Join(dir, ".bunpo"), 0o755); err != nil {
		return err
	}

	modules := filepath.Join(fixtures, r.name, "node_modules")
	if _, err := os.Stat(modules); err == nil {
		if err := os.Symlink(modules, filepath.Join(dir, "node_modules")); err != nil {
			return err
		}
	}

	if g.vitestConfig != "" {
		// Remove the fixture's .js config so Vitest loads the guide's .ts config.
		_ = os.Remove(filepath.Join(dir, "vitest.config.js"))

		if err := os.WriteFile(filepath.Join(dir, "vitest.config.ts"), []byte(g.vitestConfig), 0o644); err != nil {
			return err
		}
	}

	if r.name == "cypress" && g.cypressConfig != "" {
		if err := os.WriteFile(filepath.Join(dir, "cypress.config.js"), []byte(g.cypressConfig), 0o644); err != nil {
			return err
		}
	}

	for _, h := range g.helpers {
		dst := filepath.Join(dir, filepath.FromSlash(h.path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}

		mode := os.FileMode(0o644)
		if h.lang == "bash" || h.lang == "sh" {
			mode = 0o755
		}

		if err := os.WriteFile(dst, []byte(h.body), mode); err != nil {
			return err
		}
	}

	if r.name == "phpunit" {
		phar := filepath.Join(fixtures, ".phpunit", "phpunit-12.5.45.phar")
		if _, err := os.Stat(phar); err != nil {
			return fmt.Errorf("phpunit fixture missing (%s): run internal/junit/testdata/generate.sh phpunit", phar)
		}

		vendorBin := filepath.Join(dir, "vendor", "bin")
		if err := os.MkdirAll(vendorBin, 0o755); err != nil {
			return err
		}

		if err := os.Symlink(phar, filepath.Join(vendorBin, "phpunit")); err != nil {
			return err
		}
	}

	if r.name == "java" {
		m2 := filepath.Join(fixtures, ".m2")
		if _, err := os.Stat(m2); err != nil {
			return fmt.Errorf("maven repository missing (%s): run internal/junit/testdata/generate.sh java", m2)
		}
	}

	if r.name == "csharp" {
		nuget := filepath.Join(fixtures, ".nuget")
		if _, err := os.Stat(nuget); err != nil {
			return fmt.Errorf("nuget cache missing (%s): run internal/junit/testdata/generate.sh csharp", nuget)
		}
	}

	if r.name == "dart" {
		pkgCfg := filepath.Join(fixtures, "dart", ".dart_tool", "package_config.json")
		if _, err := os.Stat(pkgCfg); err != nil {
			return fmt.Errorf("dart package_config.json missing (%s): run internal/junit/testdata/generate.sh dart", pkgCfg)
		}

		if err := copyFile(pkgCfg, filepath.Join(dir, ".dart_tool", "package_config.json")); err != nil {
			return err
		}
	}

	if s.decoys {
		for name, body := range r.decoys {
			path := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}

			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				return err
			}
		}
	}

	if s.subfile && g.subfile != nil {
		for _, h := range g.subfile.helpers {
			dst := filepath.Join(dir, filepath.FromSlash(h.path))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}

			mode := os.FileMode(0o644)
			if h.lang == "bash" || h.lang == "sh" {
				mode = 0o755
			}

			if err := os.WriteFile(dst, []byte(h.body), mode); err != nil {
				return err
			}
		}

		if r.subfile != nil {
			for name, body := range r.subfile.extraFiles {
				ep := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(ep), 0o755); err != nil {
					return err
				}

				if err := os.WriteFile(ep, []byte(body), 0o644); err != nil {
					return err
				}
			}

			p := filepath.Join(dir, filepath.FromSlash(r.subfile.dominantPath))
			if err := os.WriteFile(p, []byte(r.subfile.dominantBody), 0o644); err != nil {
				return err
			}
		}
	}

	if s.noTests {
		return os.RemoveAll(filepath.Join(dir, r.testDir))
	}

	return nil
}

var (
	yamlBlock                = regexp.MustCompile("(?s)```yaml\n(.*?)```")
	bashBlock                = regexp.MustCompile("(?s)```bash\n(.*?)```")
	helperBlock              = regexp.MustCompile("(?s)Save this helper as `([^`]+)`:\n\n```([a-zA-Z0-9_-]+)\n(.*?)```")
	tsBlock                  = regexp.MustCompile("(?s)```ts\n(.*?)```")
	jsBlock                  = regexp.MustCompile("(?s)```js\n(.*?)```")
	machineStep              = regexp.MustCompile(`(?s)- name: Run this machine's tests\n        env:\n(.*?)        run: \|\n(.*?)\n      - `)
	verifyStep               = regexp.MustCompile(`- name: Verify the assignment\n        run: (.*) \| bunpo verify\n`)
	liveQueueSection         = regexp.MustCompile(`(?s)\n## Live queue\n(.*?)(?:\n## |\z)`)
	subfileSection           = regexp.MustCompile(`(?s)\n## Splitting a dominant file\n(.*?)(?:\n## |\z)`)
	subfileMachineBlock      = regexp.MustCompile("(?s)Replace the `Run this machine's tests` script with:\n\n```bash\n(.*?)```")
	subfileVerifyBlock       = regexp.MustCompile("(?s)Update `Verify the assignment` to pipe the same list:\n\n```bash\n(.*?)```")
	subfileQueueBatchBlock   = regexp.MustCompile("(?s)For live-queue mode, replace `run-batch\\.sh` with:\n\n```bash\n(.*?)```")
	subfileQueueMachineBlock = regexp.MustCompile("(?s)And update `Run tests from the live queue` to pipe `list-tests\\.sh` with `--format lines`:\n\n```bash\n(.*?)```")
	queueMachineStep         = regexp.MustCompile(`(?s)- name: Run tests from the live queue\n        env:\n(.*?)        run: \|\n(.*?)\n\n  bunpo:`)
	queueStatusStep          = regexp.MustCompile(`(?s)- name: Check build status\n        env:\n.*?        run: ([^\n]+)\n`)
	queueMergeStep           = regexp.MustCompile(`- name: Merge timings\n        run: ([^\n]+)\n`)
	bashDefault              = regexp.MustCompile(`\ndefaults:\n  run:\n    shell: bash\n`)
	envAssignRow             = regexp.MustCompile(`^\s+(\w+): "?([^"$]*)"?$`)
)

func readGuide(path string) (guide, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return guide{}, err
	}

	yaml := yamlBlock.FindSubmatch(data)
	if yaml == nil {
		return guide{}, fmt.Errorf("%s has no workflow", path)
	}

	// guidecheck runs every step with pipefail, so the guide must ask GitHub
	// for the same; without it, a failed discovery command passes.
	if !bashDefault.Match(yaml[1]) {
		return guide{}, fmt.Errorf("%s: the workflow does not set defaults.run.shell to bash", path)
	}

	step := machineStep.FindSubmatch(yaml[1])
	verify := verifyStep.FindSubmatch(yaml[1])
	if step == nil || verify == nil {
		return guide{}, fmt.Errorf("%s: cannot find the machine or verify step", path)
	}

	g := guide{machineEnv: map[string]string{}, listCommand: string(verify[1])}

	// GitHub expressions are left out; guidecheck sets INDEX and TOTAL itself.
	for line := range strings.Lines(string(step[1])) {
		if m := envAssignRow.FindStringSubmatch(strings.TrimRight(line, "\n")); m != nil && !strings.Contains(line, "${{") {
			g.machineEnv[m[1]] = m[2]
		}
	}

	g.machineScript = dedentBlock(string(step[2]), "          ")

	// Strip the optional sub-file section before scanning top-level configs
	// and helpers so file-level suites do not receive sub-file helpers.
	baseData := stripSubfileSection(data)

	if ts := tsBlock.FindSubmatch(baseData); ts != nil {
		g.vitestConfig = strings.Replace(string(ts[1]), "    // ...your existing options\n", "", 1)
	}

	if js := jsBlock.FindSubmatch(baseData); js != nil {
		g.cypressConfig = strings.Replace(string(js[1]), "    // ...your existing options\n", "", 1)
	}

	for _, m := range helperBlock.FindAllSubmatch(baseData, -1) {
		name := string(m[1])
		if name == "run-batch.sh" {
			continue
		}

		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return guide{}, fmt.Errorf("%s: helper path %q must be relative to the repository root", path, name)
		}

		g.helpers = append(g.helpers, helperScript{
			path: name,
			lang: string(m[2]),
			body: string(m[3]),
		})
	}

	if sf := subfileSection.FindSubmatch(data); sf != nil {
		parsed, err := parseSubfileSection(path, sf[1])
		if err != nil {
			return guide{}, err
		}

		g.subfile = parsed
	}

	lq := liveQueueSection.FindSubmatch(data)
	if lq == nil {
		return guide{}, fmt.Errorf("%s has no Live queue section", path)
	}

	batch := bashBlock.FindSubmatch(lq[1])
	qYAML := yamlBlock.FindSubmatch(lq[1])
	if batch == nil || qYAML == nil {
		return guide{}, fmt.Errorf("%s: Live queue section must include run-batch.sh and workflow YAML", path)
	}

	if !bashDefault.Match(qYAML[1]) {
		return guide{}, fmt.Errorf("%s: Live queue workflow does not set defaults.run.shell to bash", path)
	}

	qMachine := queueMachineStep.FindSubmatch(qYAML[1])
	qStatus := queueStatusStep.FindSubmatch(qYAML[1])
	qMerge := queueMergeStep.FindSubmatch(qYAML[1])
	if qMachine == nil || qStatus == nil || qMerge == nil {
		return guide{}, fmt.Errorf("%s: cannot find Live queue machine, status, or merge step", path)
	}

	g.queueBatchScript = string(batch[1])
	g.queueMachineScript = dedentBlock(string(qMachine[2]), "          ")
	g.queueStatusScript = string(qStatus[1])
	g.queueMergeScript = string(qMerge[1])
	return g, nil
}

func dedentBlock(block, prefix string) string {
	var b strings.Builder
	for line := range strings.Lines(block) {
		b.WriteString(strings.TrimPrefix(line, prefix))
	}

	return b.String()
}

// checkFixturesDir verifies dir is a real directory (not a symlink) owned by
// the current user and not writable by group or others.
func checkFixturesDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("fixtures directory %q: %w", dir, err)
	}

	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to use fixtures directory %q: must not be a symlink", dir)
	}

	if !fi.IsDir() {
		return fmt.Errorf("refusing to use fixtures directory %q: not a directory", dir)
	}

	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("refusing to use fixtures directory %q: cannot determine owner", dir)
	}

	if int(st.Uid) != os.Getuid() {
		return fmt.Errorf("refusing to use fixtures directory %q: owned by uid %d, want %d", dir, st.Uid, os.Getuid())
	}

	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("refusing to use fixtures directory %q: mode %04o is writable by group or others", dir, fi.Mode().Perm())
	}

	return nil
}

// toolPath builds a PATH with bunpo, pytest, and a "bundle" that runs the
// Ruby gems installed by generate.sh, ahead of the system PATH.
func toolPath(work, bunpo, fixtures string) (string, error) {
	if err := checkFixturesDir(fixtures); err != nil {
		return "", err
	}

	bin := filepath.Join(work, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return "", err
	}

	if err := copyFile(bunpo, filepath.Join(bin, "bunpo")); err != nil {
		return "", err
	}

	if err := os.Chmod(filepath.Join(bin, "bunpo"), 0o755); err != nil {
		return "", err
	}

	gems := filepath.Join(fixtures, ".gems")
	bundle := fmt.Sprintf("#!/usr/bin/env bash\n# Stands in for \"bundle exec\" with the gems generate.sh installed.\nshift\nPATH=\"%[1]s/bin:$PATH\" GEM_HOME=\"%[1]s\" GEM_PATH=\"%[1]s:$(gem env gempath)\" exec \"$@\"\n", gems)
	if err := os.WriteFile(filepath.Join(bin, "bundle"), []byte(bundle), 0o755); err != nil {
		return "", err
	}

	return strings.Join([]string{bin, filepath.Join(fixtures, ".venv", "bin"), os.Getenv("PATH")}, string(os.PathListSeparator)), nil
}

// execEnv describes where guidecheck runs shell commands: on the host when
// image is empty, or inside a Linux Docker container with same-path mounts.
type execEnv struct {
	work       string
	fixtures   string
	path       string
	image      string
	containers *containerTracker
}

func (e execEnv) forRunner(r runner) execEnv {
	e.image = r.image
	return e
}

func (e execEnv) host() execEnv {
	e.image = ""
	return e
}

// containerTracker records live Docker container names so SIGINT/SIGTERM can
// stop them before guidecheck exits.
type containerTracker struct {
	seq    atomic.Int64
	mu     sync.Mutex
	active map[string]struct{}
}

func newContainerTracker() *containerTracker {
	return &containerTracker{active: make(map[string]struct{})}
}

func (c *containerTracker) next() (name string, displayNum int) {
	n := int(c.seq.Add(1))
	// With --network=host, parallel Xvfb containers share the host's abstract
	// X11 socket namespace and collide on :99 unless each gets its own display.
	return fmt.Sprintf("bunpo-gc-%d-%d", os.Getpid(), n), 200 + (os.Getpid()%100)*100 + n
}

func (c *containerTracker) add(name string) {
	c.mu.Lock()
	c.active[name] = struct{}{}
	c.mu.Unlock()
}

func (c *containerTracker) remove(name string) {
	c.mu.Lock()
	delete(c.active, name)
	c.mu.Unlock()
}

func (c *containerTracker) killAll() {
	c.mu.Lock()
	names := slices.Collect(maps.Keys(c.active))
	c.mu.Unlock()

	for _, name := range names {
		_ = exec.Command("docker", "kill", name).Run()
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (e execEnv) dockerCmd(dir, homeDir, name string, displayNum int, script, stdin string, env map[string]string) *exec.Cmd {
	args := []string{
		"run", "--rm", "--init",
		"--entrypoint", "",
		"--name", name,
		"-u", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"--network=host",
		"-v", e.work + ":" + e.work,
		"-v", e.fixtures + ":" + e.fixtures,
		"-w", dir,
		"-e", "HOME=" + homeDir,
		"-e", fmt.Sprintf("XVFB_DISPLAY_NUM=%d", displayNum),
	}
	if stdin != "" {
		args = append(args, "-i")
	}

	if strings.HasPrefix(e.image, "maven:") {
		settings := filepath.Join(homeDir, "settings.xml")
		body := fmt.Sprintf("<settings><localRepository>%s</localRepository><offline>true</offline></settings>\n", filepath.Join(e.fixtures, ".m2"))
		if err := os.WriteFile(settings, []byte(body), 0o644); err == nil {
			args = append(args, "-e", "MAVEN_ARGS=-s "+settings)
		}
	}

	if strings.HasPrefix(e.image, "mcr.microsoft.com/dotnet/") {
		args = append(args,
			"-e", "DOTNET_CLI_HOME="+homeDir,
			"-e", "NUGET_PACKAGES="+filepath.Join(e.fixtures, ".nuget"),
			"-e", "DOTNET_SKIP_FIRST_TIME_EXPERIENCE=1",
			"-e", "DOTNET_CLI_TELEMETRY_OPTOUT=1",
			"-e", "DOTNET_NOLOGO=1",
		)
	}

	if strings.HasPrefix(e.image, "dart:") {
		args = append(args, "-e", "PUB_CACHE="+filepath.Join(e.fixtures, ".pub-cache"))
	}

	for _, k := range slices.Sorted(maps.Keys(env)) {
		if k == "PATH" {
			// Keep the image's PATH intact; prepend work/bin inside bash below.
			continue
		}

		args = append(args, "-e", k+"="+env[k])
	}

	fullScript := "export PATH=" + shellQuote(filepath.Join(e.work, "bin")) + ":\"$PATH\"\n" + script
	args = append(args, e.image, "bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", fullScript)

	cmd := exec.Command("docker", args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}

	return cmd
}

// shell runs script the way a GitHub Actions "shell: bash" step does, combining
// stdout and stderr for diagnostics.
func (e execEnv) shell(dir, script, stdin string, env map[string]string) (int, string) {
	code, stdout, stderr := e.runShell(dir, script, stdin, env)
	return code, stdout + stderr
}

func (e execEnv) runShell(dir, script, stdin string, env map[string]string) (int, string, string) {
	var cmd *exec.Cmd
	if e.image == "" {
		cmd = exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script)
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(stdin)
		cmd.Env = mergeEnv(env)
	} else {
		name, displayNum := e.containers.next()
		homeDir := filepath.Join(e.work, "home", name)
		if err := os.MkdirAll(homeDir, 0o755); err != nil {
			return -1, "", err.Error()
		}

		cmd = e.dockerCmd(dir, homeDir, name, displayNum, script, stdin, env)
		e.containers.add(name)
		defer e.containers.remove(name)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, stdout.String(), stderr.String()

	case errors.As(err, &exit):
		return exit.ExitCode(), stdout.String(), stderr.String()

	default:
		return -1, stdout.String(), err.Error()
	}
}

func readShare(manifest string) ([]string, error) {
	data, err := os.ReadFile(manifest)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("no manifest")
	}

	if err != nil {
		return nil, err
	}

	var m struct {
		Tests []string `json:"tests"`
	}
	err = json.Unmarshal(data, &m)
	return m.Tests, err
}

func readReported(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("wrote no run report")
	}

	if err != nil {
		return nil, err
	}

	var r struct {
		Tests map[string]any `json:"tests"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}

	return slices.Sorted(maps.Keys(r.Tests)), nil
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	return os.WriteFile(dst, data, 0o644)
}

func parseSubfileSection(path string, body []byte) (*subfileGuide, error) {
	sf := &subfileGuide{}
	for _, m := range helperBlock.FindAllSubmatch(body, -1) {
		name := string(m[1])
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return nil, fmt.Errorf("%s: sub-file helper path %q must be relative to the repository root", path, name)
		}

		sf.helpers = append(sf.helpers, helperScript{
			path: name,
			lang: string(m[2]),
			body: string(m[3]),
		})
	}

	mach := subfileMachineBlock.FindSubmatch(body)
	ver := subfileVerifyBlock.FindSubmatch(body)
	qBatch := subfileQueueBatchBlock.FindSubmatch(body)
	qMach := subfileQueueMachineBlock.FindSubmatch(body)
	if len(sf.helpers) == 0 || mach == nil || ver == nil || qBatch == nil || qMach == nil {
		return nil, fmt.Errorf("%s: Splitting a dominant file section is missing required helpers or bash blocks", path)
	}

	sf.machineScript = string(mach[1])
	sf.verifyScript = strings.TrimSpace(string(ver[1]))
	sf.queueBatchScript = string(qBatch[1])
	sf.queueMachineScript = string(qMach[1])
	return sf, nil
}

// stripSubfileSection removes "## Splitting a dominant file" while preserving
// any trailing "\n## " heading delimiter that starts the next section.
func stripSubfileSection(data []byte) []byte {
	loc := subfileSection.FindSubmatchIndex(data)
	if loc == nil {
		return data
	}

	end := loc[1]
	if bytes.HasSuffix(data[loc[0]:loc[1]], []byte("\n## ")) {
		end -= len("\n## ")
	}

	out := make([]byte, 0, len(data)-(end-loc[0]))
	out = append(out, data[:loc[0]]...)
	out = append(out, data[end:]...)
	return out
}

func verifySubfileTimings(timingsPath, dominantPath string, untimedIDs []string) error {
	data, err := os.ReadFile(timingsPath)
	if err != nil {
		return fmt.Errorf("read timings.json: %w", err)
	}

	var tf struct {
		Tests map[string]struct {
			Samples []int64 `json:"samples"`
		} `json:"tests"`
	}
	if err := json.Unmarshal(data, &tf); err != nil {
		return fmt.Errorf("decode timings.json: %w", err)
	}

	wantUntimed := make(map[string]bool, len(untimedIDs))
	for _, id := range untimedIDs {
		if id != "" {
			wantUntimed[id] = false
		}
	}

	prefix := dominantPath + "::"
	wholeCount, caseCount := 0, 0
	for id, entry := range tf.Tests {
		if id == dominantPath {
			return fmt.Errorf("timings.json contains bare dominant file %q", id)
		}

		if _, expectedUntimed := wantUntimed[id]; expectedUntimed {
			wantUntimed[id] = true
			if len(entry.Samples) != 0 {
				return fmt.Errorf("timings.json recorded %d sample(s) for untimed case %q; want 0", len(entry.Samples), id)
			}
			continue
		}

		if len(entry.Samples) == 0 {
			continue
		}

		if strings.HasPrefix(id, prefix) {
			caseCount++
		} else {
			wholeCount++
		}
	}

	for id, seen := range wantUntimed {
		if !seen {
			return fmt.Errorf("timings.json missing seen entry for untimed case %q", id)
		}
	}

	if wholeCount == 0 || caseCount == 0 {
		return fmt.Errorf("timings.json has %d timed whole files and %d timed cases for %s; want both > 0", wholeCount, caseCount, dominantPath)
	}

	return nil
}

# Decision 4: Sub-file splitting with `file::selector` identifiers

Date: 2026-12-07

## Context

File-level splitting hits an unbreakable floor whenever one dominant test file
takes longer than the average machine load (or longer than the fastest
machine's share when `--speeds` is set). Real suites routinely have hundreds of
fast files alongside one or two giant integration or E2E specs.

A team facing one dominant file wants to split only that file into individual
test cases without converting the entire repository into a huge case-level
inventory or maintaining a second scheduler.

## Decision

1. **Extend canonical test identifiers with `file::selector`.**
   An identifier may be either a canonical repository-relative file path
   (`tests/test_fast.py`) or a file path followed by `::` and a runner-specific
   test selector (`tests/test_slow.py::TestAPI::test_route[a/b]`). Splitting on
   the first `::` runs the existing path canonicalization rules on `<file>`
   (POSIX `/` separators, no `..`, no Windows drives, collision checks) while
   preserving `<selector>` verbatim (non-empty valid UTF-8, no NUL/CR/LF).
   This lets parametrized names containing `/`, `..`, spaces, or `\` survive
   unchanged on both POSIX and Windows.

2. **Support mixed inventories and forbid file/case overlap in a single run.**
   One test list may mix whole files with cases from split files. `NewInventory`,
   `manifest` validation, `timing.Merge`, and queue `/init` validation (in both
   Go and the Cloudflare Worker) reject any single run that includes both
   `<file>` and `<file>::<selector>`, preventing accidental double execution.
   `timings.json` allows both keys to coexist as historical entries so a team
   can start splitting a dominant file without discarding or migrating its
   timing cache; the old file-level entry ages out after 30 merges.

3. **Record sub-file timings without guessing.**
   - `--format lines` accepts mixed `file` and `file::selector` lines natively,
     letting any runner emit its exact runnable selector IDs (such as pytest
     `item.nodeid`, RSpec `spec/slow_spec.rb::[1:2]`, or Playwright
     `tests/slow.spec.ts::14:1`). It also accepts `skip` alongside `-` and
     millisecond integers so fully skipped cases or files stay seen and untimed
     (and report `skipped` in `--queue` mode) without polluting medians with
     `0 ms`.
   - `--format junit` gains opt-in `--case-from name` (on both `bunpo record`
     and `bunpo --queue`). When enabled, `<testcase>` elements from files split
     in the manifest or build inventory key by `<file>::<name>`, while unsplit
     files still aggregate by `<file>`. Bunpō never guesses class or line
     selectors from JUnit `classname`.

4. **One identifier rule across static mode and `--queue`.**
   The Go queue server and Cloudflare Worker enforce the exact same
   `file::selector` canonicalization and file/case overlap check (verified by
   shared JSON test vectors and differential replay), keeping `timings.json`
   and test lists interchangeable between static mode and the live queue with
   no wire or timing-file version bump.

## Consequences

- Teams can split only their dominant file(s) while keeping the rest of the
  suite at file granularity.
- Existing file-only inventories, digests, manifests, and timing caches behave
  identically.
- **Breaking change for literal `::` filenames:** an identifier containing `::`
  (such as `Foo::Bar`) was previously treated as one filename and is now split
  into file `Foo` and selector `Bar` (already illegal on Windows and rare on
  POSIX).
- **Nested selectors are not detected:** because Bunpō treats `<selector>` as
  opaque text, it rejects `<file>` mixed with `<file>::<selector>` but cannot
  detect nested selectors such as `a.py::TestC` alongside
  `a.py::TestC::test_m`. The runner discovery scripts emit leaf case IDs only.
- **Positional selector drift:** runners whose selectors are positional
  (RSpec `[1:2:4]`, Playwright `line:column`) shift IDs when tests or lines
  above them are edited, so stored times may briefly map to a neighboring test
  until the five-sample median refills.
- **Trailing whitespace in `--format lines`:** because `lines` splits on the
  last run of spaces or tabs, selectors ending in whitespace cannot round-trip
  through `--format lines`.
- Sub-file guides for pytest, RSpec, and Playwright stay honest: each uses
  exact runner selectors verified against decoy files (and RSpec shared
  examples) in `guidecheck`.

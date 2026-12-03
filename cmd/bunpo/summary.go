package main

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/nuggocto/bunpo/internal/queue"
	"github.com/nuggocto/bunpo/internal/queuerunner"
	"github.com/nuggocto/bunpo/internal/timing"
)

const (
	defaultSummaryTop  = 10
	maxSummaryTop      = 100
	maxStepSummaryRows = 10
	maxStderrSlowest   = 3
	maxStderrFlaky     = 5
	maxSummaryBytes    = 64 << 10
	envStepSummary     = "GITHUB_STEP_SUMMARY"
)

type slowestFile struct {
	Path     string
	MedianMS int64
	MinMS    int64
	MaxMS    int64
	Samples  int
}

type timingSummaryData struct {
	Run        int64
	TotalTests int
	TimedTests int
	Slowest    []slowestFile
}

type queueFlakyRow struct {
	Path     string
	Attempts int
	History  string
}

type queueProblemRow struct {
	Path       string
	State      queue.TestStatus
	Generation int
}

type queueSlowestRow struct {
	Path       string
	DurationMS int64
}

type queueSummaryData struct {
	BuildID       string
	Verdict       queue.Verdict
	RunnerCount   int
	Counts        queue.Counts
	TotalFlaky    int
	Flaky         []queueFlakyRow
	TotalProblems int
	Problems      []queueProblemRow
	SlowestCapped bool
	Slowest       []queueSlowestRow
}

func cmdSummary(args []string, _ io.Reader, stdout io.Writer, con *console, _ func(string) string) error {
	fs := newFlags("summary", "summary [--dir DIR] [--format text|markdown] [--top N]", con)
	dir := fs.String("dir", defaultDir, "directory holding timings.json")
	format := fs.String("format", "text", `output format: "text" or "markdown"`)
	top := fs.Int("top", defaultSummaryTop, fmt.Sprintf("maximum slowest files to list (1 to %d)", maxSummaryTop))

	if err := fs.parse(args); err != nil {
		return err
	}

	if fs.NArg() > 0 {
		return fs.fail("unexpected argument %q", fs.Arg(0))
	}

	switch {
	case *format != "text" && *format != "markdown":
		return fs.fail(`--format must be "text" or "markdown"`)
	case *top < 1 || *top > maxSummaryTop:
		return fs.fail("--top must be from 1 to %d", maxSummaryTop)
	}

	root, err := openDir(*dir, false)
	if err != nil {
		return fmt.Errorf("%w; run bunpo split, record, and merge first", err)
	}
	defer root.Close()

	f, found, err := readTimings(root)
	if err != nil {
		return err
	}

	if !found {
		return fmt.Errorf("no %s in %s; run bunpo split, record, and merge first", timingsName, *dir)
	}

	data := buildTimingSummary(f, *top)

	var out string
	if *format == "markdown" {
		out = renderTimingSummaryMarkdown(data)
	} else {
		out = renderTimingSummaryText(data)
	}

	if _, err := io.WriteString(stdout, out); err != nil {
		return fmt.Errorf("writing summary: %w", err)
	}

	return nil
}

// buildTimingSummary computes the top slowest timed files in f, ordered by
// median duration descending then path ascending.
func buildTimingSummary(f timing.File, top int) timingSummaryData {
	all := make([]slowestFile, 0, len(f.Tests))
	for path, e := range f.Tests {
		med, ok := timing.Median(e.Samples)
		if !ok {
			continue
		}

		all = append(all, slowestFile{
			Path:     path,
			MedianMS: med,
			MinMS:    slices.Min(e.Samples),
			MaxMS:    slices.Max(e.Samples),
			Samples:  len(e.Samples),
		})
	}

	slices.SortFunc(all, func(a, b slowestFile) int {
		return cmp.Or(cmp.Compare(b.MedianMS, a.MedianMS), cmp.Compare(a.Path, b.Path))
	})

	timed := len(all)
	if len(all) > top {
		all = all[:top]
	}

	return timingSummaryData{
		Run:        f.Run,
		TotalTests: len(f.Tests),
		TimedTests: timed,
		Slowest:    all,
	}
}

// seenInLastMerge keeps only the tests the latest merge saw. A renamed or
// deleted file keeps its old samples until it is pruned, and would otherwise
// head the slowest list of runs that never ran it.
func seenInLastMerge(f timing.File) timing.File {
	tests := make(map[string]timing.Entry, len(f.Tests))
	for id, e := range f.Tests {
		if e.LastSeen == f.Run {
			tests[id] = e
		}
	}

	f.Tests = tests
	return f
}

func buildQueueSummary(res queuerunner.StatusResult, top int) queueSummaryData {
	st := res.Status
	out := queueSummaryData{
		BuildID:       st.BuildID,
		Verdict:       st.Verdict,
		RunnerCount:   st.RunnerCount,
		Counts:        st.Counts,
		TotalFlaky:    len(res.Flaky),
		TotalProblems: st.ProblemCount,
	}

	flakyCount := min(len(res.Flaky), top)
	if flakyCount > 0 {
		out.Flaky = make([]queueFlakyRow, flakyCount)
		for i := range flakyCount {
			ft := res.Flaky[i]
			out.Flaky[i] = queueFlakyRow{
				Path:     ft.Test,
				Attempts: len(ft.Attempts),
				History:  formatAttemptHistory(ft.Attempts),
			}
		}
	}

	probCount := min(len(st.Problems), top)
	if probCount > 0 {
		out.Problems = make([]queueProblemRow, probCount)
		for i := range probCount {
			p := st.Problems[i]
			out.Problems[i] = queueProblemRow{
				Path:       p.Test,
				State:      p.State,
				Generation: p.Generation,
			}
		}
	}

	slowCount := min(len(st.Slowest), top)
	out.SlowestCapped = len(st.Slowest) > top
	if slowCount > 0 {
		out.Slowest = make([]queueSlowestRow, slowCount)
		for i := range slowCount {
			s := st.Slowest[i]
			out.Slowest[i] = queueSlowestRow{
				Path:       s.Test,
				DurationMS: s.DurationMS,
			}
		}
	}

	return out
}

func formatAttemptHistory(attempts []queue.AttemptRecord) string {
	parts := make([]string, len(attempts))
	for i, att := range attempts {
		part := string(att.Status)
		if att.Status == queue.AttemptPassed && att.Timed {
			part += " (" + formatMS(att.DurationMS) + ")"
		}

		parts[i] = part
	}

	return strings.Join(parts, " → ")
}

func formatRange(s slowestFile) string {
	if s.Samples <= 1 {
		return "—"
	}

	lo, hi := formatMS(s.MinMS), formatMS(s.MaxMS)
	if lo == hi {
		// "5s–5s" carries no information at display precision.
		return lo
	}

	return lo + "–" + hi
}

func slowestHeadingSuffix(shown, total int) string {
	if shown < total {
		return fmt.Sprintf("top %d of %d", shown, total)
	}

	return fmt.Sprintf("%d", total)
}

func renderTimingSummaryText(data timingSummaryData) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Bunpō timings (merge %d): %d %s (%d timed)\n",
		data.Run, data.TotalTests, plural(data.TotalTests, "file", "files"), data.TimedTests)

	if len(data.Slowest) == 0 {
		b.WriteString("\nNo timed files yet.\n")
		return b.String()
	}

	fmt.Fprintf(&b, "\nSlowest files (%s):\n", slowestHeadingSuffix(len(data.Slowest), data.TimedTests))
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  FILE\tMEDIAN\tRANGE\tSAMPLES")
	for _, s := range data.Slowest {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%d\n", s.Path, formatMS(s.MedianMS), formatRange(s), s.Samples)
	}
	_ = tw.Flush()

	return b.String()
}

func renderTimingSummaryMarkdown(data timingSummaryData) string {
	var b strings.Builder
	b.WriteString("### Bunpō timings\n\n")
	fmt.Fprintf(&b, "Merge %d: %d %s (%d timed).\n",
		data.Run, data.TotalTests, plural(data.TotalTests, "file", "files"), data.TimedTests)
	writeSlowestMarkdownTable(&b, data)
	return b.String()
}

func renderMergeStepSummary(merged timing.File, runID string, reportCount, seen, timed, dropped int) string {
	data := buildTimingSummary(merged, maxStepSummaryRows)

	var b strings.Builder
	b.WriteString("### Bunpō timings\n\n")

	if runID != "" {
		fmt.Fprintf(&b, "Merge %d (run ID %s): ", merged.Run, mdCode(shortRunID(runID)))
	} else {
		fmt.Fprintf(&b, "Merge %d: ", merged.Run)
	}

	fmt.Fprintf(&b, "merged %d %s (%d %s seen, %d timed",
		reportCount, plural(reportCount, "report", "reports"),
		seen, plural(seen, "file", "files"), timed)
	if dropped > 0 {
		fmt.Fprintf(&b, ", %d dropped after %d unseen runs", dropped, timing.PruneAfterRuns)
	}
	b.WriteString(").\n")

	writeSlowestMarkdownTable(&b, data)
	return b.String()
}

func renderAlreadyMergedStepSummary(runID string) string {
	return fmt.Sprintf("Bunpō: run %s was already merged into %s; skipped.\n",
		mdCode(shortRunID(runID)), mdCode(timingsName))
}

func writeSlowestMarkdownTable(b *strings.Builder, data timingSummaryData) {
	if len(data.Slowest) == 0 {
		return
	}

	fmt.Fprintf(b, "\n#### Slowest files (%s)\n\n", slowestHeadingSuffix(len(data.Slowest), data.TimedTests))
	b.WriteString("| File | Median | Range | Samples |\n")
	b.WriteString("| --- | ---: | ---: | ---: |\n")
	for _, s := range data.Slowest {
		fmt.Fprintf(b, "| %s | %s | %s | %d |\n",
			mdCodeCell(s.Path), formatMS(s.MedianMS), formatRange(s), s.Samples)
	}
}

func renderQueueStepSummary(data queueSummaryData) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### Bunpō queue — build %s (%s)\n\n", mdCode(data.BuildID), data.Verdict)

	fmt.Fprintf(&b, "%d %s across %d %s: %d passed, %d skipped, %d failed, %d unresolved",
		data.Counts.Total, plural(data.Counts.Total, "test", "tests"),
		data.RunnerCount, plural(data.RunnerCount, "runner", "runners"),
		data.Counts.Passed, data.Counts.Skipped, data.Counts.Failed, data.Counts.Unresolved)
	if data.TotalFlaky > 0 {
		fmt.Fprintf(&b, " (%d flaky, passed on retry)", data.TotalFlaky)
	}
	b.WriteString(".\n")

	if len(data.Flaky) > 0 {
		fmt.Fprintf(&b, "\n#### Flaky tests (passed on retry, %d)\n\n", data.TotalFlaky)
		b.WriteString("| File | Attempts | History |\n")
		b.WriteString("| --- | ---: | --- |\n")
		for _, f := range data.Flaky {
			fmt.Fprintf(&b, "| %s | %d | %s |\n", mdCodeCell(f.Path), f.Attempts, f.History)
		}
		if rem := data.TotalFlaky - len(data.Flaky); rem > 0 {
			fmt.Fprintf(&b, "\n_and %d more_\n", rem)
		}
	}

	if len(data.Problems) > 0 {
		fmt.Fprintf(&b, "\n#### Failed or unresolved (%d)\n\n", data.TotalProblems)
		b.WriteString("| File | State | Attempts |\n")
		b.WriteString("| --- | --- | ---: |\n")
		for _, p := range data.Problems {
			fmt.Fprintf(&b, "| %s | %s | %d |\n", mdCodeCell(p.Path), p.State, p.Generation)
		}
		if rem := data.TotalProblems - len(data.Problems); rem > 0 {
			fmt.Fprintf(&b, "\n_and %d more_\n", rem)
		}
	}

	if len(data.Slowest) > 0 {
		suffix := fmt.Sprintf("%d", len(data.Slowest))
		if data.SlowestCapped {
			suffix = fmt.Sprintf("top %d", len(data.Slowest))
		}
		fmt.Fprintf(&b, "\n#### Slowest files (%s)\n\n", suffix)
		b.WriteString("| File | Duration |\n")
		b.WriteString("| --- | ---: |\n")
		for _, s := range data.Slowest {
			fmt.Fprintf(&b, "| %s | %s |\n", mdCodeCell(s.Path), formatMS(s.DurationMS))
		}
	}

	return b.String()
}

func stderrSlowestLine(f timing.File) string {
	data := buildTimingSummary(f, maxStderrSlowest)
	if len(data.Slowest) == 0 {
		return ""
	}

	parts := make([]string, len(data.Slowest))
	for i, s := range data.Slowest {
		parts[i] = s.Path + " " + formatMS(s.MedianMS)
	}

	return "slowest: " + strings.Join(parts, ", ")
}

func stderrFlakyLine(flaky []queuerunner.FlakyTest) string {
	if len(flaky) == 0 {
		return ""
	}

	names := make([]string, len(flaky))
	for i, ft := range flaky {
		names[i] = ft.Test
	}

	return "flaky (passed on retry): " + sample(names, maxStderrFlaky)
}

// mdCodeCell formats s as an inline code span safe inside a GFM table cell.
// GFM splits table columns on "|" before parsing code spans, so pipes must be
// escaped even inside backticks.
func mdCodeCell(s string) string {
	return mdCode(strings.ReplaceAll(s, "|", `\|`))
}

// mdCode wraps s in a CommonMark code span using a fence longer than any
// contiguous backtick run inside s.
func mdCode(s string) string {
	maxTicks, cur := 0, 0
	for i := range len(s) {
		if s[i] == '`' {
			cur++
			if cur > maxTicks {
				maxTicks = cur
			}
		} else {
			cur = 0
		}
	}

	fence := strings.Repeat("`", maxTicks+1)
	needsPad := len(s) > 0 && (s[0] == '`' || s[len(s)-1] == '`' || (s[0] == ' ' && s[len(s)-1] == ' ' && strings.Trim(s, " ") != ""))
	if needsPad {
		return fence + " " + s + " " + fence
	}

	return fence + s + fence
}

// writeStepSummary appends Markdown to $GITHUB_STEP_SUMMARY when set.
// GITHUB_STEP_SUMMARY is purely an output sink (like NO_COLOR or
// GITHUB_ACTIONS), never an input identity: reading it cannot change
// timings.json or command exit codes, and a write failure only warns.
func writeStepSummary(getenv func(string) string, content string, con *console) {
	if getenv == nil || content == "" {
		return
	}

	path := getenv(envStepSummary)
	if path == "" {
		return
	}

	// Check before opening so an oversized summary never creates the file. The
	// extra byte covers the newline that separates it from earlier content.
	if len(content)+1 > maxSummaryBytes {
		con.warn("step summary is %d bytes, over the %d byte limit; skipped writing %s", len(content), maxSummaryBytes, envStepSummary)
		return
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		con.warn("could not write %s: %v", envStepSummary, err)
		return
	}

	prefix := ""
	if info, statErr := f.Stat(); statErr == nil && info.Size() > 0 {
		prefix = "\n"
	}

	_, writeErr := io.WriteString(f, prefix+content)
	closeErr := f.Close()
	if writeErr != nil {
		con.warn("could not write %s: %v", envStepSummary, writeErr)
		return
	}

	if closeErr != nil {
		con.warn("could not write %s: %v", envStepSummary, closeErr)
	}
}

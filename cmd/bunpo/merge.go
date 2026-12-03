package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/nuggocto/bunpo/internal/manifest"
	"github.com/nuggocto/bunpo/internal/timing"
)

func cmdMerge(args []string, _ io.Reader, _ io.Writer, con *console, getenv func(string) string) error {
	fs := newFlags("merge", "merge [--dir DIR]", con)
	dir := fs.String("dir", defaultDir, "directory holding every machine's run report and the timing file")

	if err := fs.parse(args); err != nil {
		return err
	}

	if fs.NArg() > 0 {
		return fs.fail("unexpected argument %q", fs.Arg(0))
	}

	root, err := openDir(*dir, false)
	if err != nil {
		return err
	}
	defer root.Close()

	base, _, err := readTimings(root)
	if err != nil {
		return err
	}

	decoded, err := decodeRunReports(root, *dir)
	if err != nil {
		return err
	}

	if err := checkRunReportRunIDs(decoded); err != nil {
		return err
	}

	runID := decoded[0].RunID

	// Check already-merged before verifying that every machine's report is
	// present: if an earlier merge crashed after writing timings.json and
	// deleting some reports, retrying must clean up the remaining reports and
	// succeed rather than failing on the already-deleted machines.
	if runID != "" && base.HasMergedRun(runID) {
		return finishAlreadyMerged(root, runID, decoded, con, getenv)
	}

	if err := checkRunReportMachines(decoded); err != nil {
		return err
	}

	reports := make([]timing.Report, len(decoded))
	for i, r := range decoded {
		reports[i] = r.Tests
	}

	merged, err := timing.Merge(base, runID, reports)
	if errors.Is(err, timing.ErrAlreadyMerged) {
		return finishAlreadyMerged(root, runID, decoded, con, getenv)
	}

	if errors.Is(err, timing.ErrInvalidReport) {
		return checkFailed("%v", err)
	}

	if err != nil {
		return fmt.Errorf("%s: %w", timingsName, err)
	}

	data, err := timing.Encode(merged)
	if err != nil {
		return err
	}

	if err := writeFile(root, timingsName, data); err != nil {
		return err
	}

	// Merged reports are consumed, so merging again in a reused directory
	// cannot count the same run twice.
	for _, r := range decoded {
		if err := removeFile(root, reportName(r.Index)); err != nil {
			if runID != "" {
				return fmt.Errorf("%s is updated (run %s recorded), but removing %s failed; retrying merge is safe: %w",
					timingsName, formatRunIDInfo(runID), reportName(r.Index), err)
			}

			return fmt.Errorf("%s is updated, but removing %s failed, and merging again would count it twice: %w",
				timingsName, reportName(r.Index), err)
		}
	}

	seen, timed, dropped := printMergeSummary(con, base, merged, runID, reports)
	current := seenInLastMerge(merged)
	if line := stderrSlowestLine(current); line != "" {
		con.info("%s", line)
	}

	// GITHUB_STEP_SUMMARY is purely an output sink; merge still never reads CI
	// index, total, or run-ID environment variables.
	writeStepSummary(getenv, renderMergeStepSummary(current, runID, len(reports), seen, timed, dropped), con)
	return nil
}

func finishAlreadyMerged(root *os.Root, runID string, decoded []manifest.RunReport, con *console, getenv func(string) string) error {
	for _, r := range decoded {
		if err := removeFile(root, reportName(r.Index)); err != nil {
			return fmt.Errorf("run %s was already merged into %s, but removing %s failed: %w",
				formatRunIDInfo(runID), timingsName, reportName(r.Index), err)
		}
	}

	con.info("run %s was already merged into %s; skipped and removed %d %s",
		formatRunIDInfo(runID), timingsName, len(decoded), plural(len(decoded), "report", "reports"))
	writeStepSummary(getenv, renderAlreadyMergedStepSummary(runID), con)
	return nil
}

// decodeRunReports strictly decodes every report-<index>.json present in root,
// in index order.
func decodeRunReports(root *os.Root, dir string) ([]manifest.RunReport, error) {
	indexes, err := indexedFiles(root, "report-")
	if err != nil {
		return nil, err
	}

	if len(indexes) == 0 {
		return nil, checkFailed("no run reports in %s; each machine must run bunpo record and upload its files", dir)
	}

	decoded := make([]manifest.RunReport, 0, len(indexes))
	for _, i := range indexes {
		data, _, err := readFile(root, reportName(i), manifest.MaxFileBytes)
		if err != nil {
			return nil, err
		}

		r, err := manifest.DecodeRunReport(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", reportName(i), err)
		}

		if r.Index != i {
			return nil, fmt.Errorf("%s is for machine %d", reportName(i), r.Index)
		}

		decoded = append(decoded, r)
	}

	return decoded, nil
}

func checkRunReportRunIDs(decoded []manifest.RunReport) error {
	byRun := make(map[string][]int)
	for _, r := range decoded {
		byRun[r.RunID] = append(byRun[r.RunID], r.Index)
	}

	if len(byRun) > 1 {
		return checkFailed("%s; %s left unchanged", manifest.RunIDProblem(byRun), timingsName)
	}

	return nil
}

// checkRunReportMachines verifies that all reports agree on the machine count
// and every machine from 0 to count-1 is present.
func checkRunReportMachines(decoded []manifest.RunReport) error {
	byCount := make(map[int][]int)
	have := make(map[int]bool, len(decoded))
	for _, r := range decoded {
		byCount[r.Machines] = append(byCount[r.Machines], r.Index)
		have[r.Index] = true
	}

	if len(byCount) > 1 {
		var parts []string
		for _, n := range slices.Sorted(maps.Keys(byCount)) {
			parts = append(parts, fmt.Sprintf("%d on %s", n, mergeMachineList(byCount[n])))
		}

		return checkFailed("run reports disagree on the machine count: %s; %s left unchanged",
			strings.Join(parts, "; "), timingsName)
	}

	machines := decoded[0].Machines
	var missing []string
	for i := range machines {
		if !have[i] {
			missing = append(missing, strconv.Itoa(i))
		}
	}

	if len(missing) > 0 {
		return checkFailed("no run report from %s %s of %d; %s left unchanged",
			plural(len(missing), "machine", "machines"), strings.Join(missing, ", "), machines, timingsName)
	}

	return nil
}

func mergeMachineList(indexes []int) string {
	sorted := slices.Sorted(slices.Values(indexes))
	names := make([]string, len(sorted))
	for i, n := range sorted {
		names[i] = strconv.Itoa(n)
	}

	return plural(len(sorted), "machine ", "machines ") + strings.Join(names, ", ")
}

func printMergeSummary(con *console, base, merged timing.File, runID string, reports []timing.Report) (seen, timed, dropped int) {
	for _, r := range reports {
		for _, o := range r {
			seen++

			if o.Timed {
				timed++
			}
		}
	}

	for id := range base.Tests {
		if _, ok := merged.Tests[id]; !ok {
			dropped++
		}
	}

	runDesc := fmt.Sprintf("run %d", merged.Run)
	if runID != "" {
		runDesc += fmt.Sprintf(", run ID %s", formatRunIDInfo(runID))
	}

	summary := fmt.Sprintf("merged %d run %s into %s (%s): %d files seen, %d timed",
		len(reports), plural(len(reports), "report", "reports"), timingsName, runDesc, seen, timed)
	if dropped > 0 {
		summary += fmt.Sprintf(", %d dropped after %d unseen runs", dropped, timing.PruneAfterRuns)
	}

	con.info("%s", summary)
	return seen, timed, dropped
}

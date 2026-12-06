package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/nuggocto/bunpo/internal/ci"
	"github.com/nuggocto/bunpo/internal/manifest"
	"github.com/nuggocto/bunpo/internal/split"
)

func cmdSplit(args []string, stdin io.Reader, stdout io.Writer, con *console, getenv func(string) string) error {
	fs := newFlags("split", "split [--index N] [--total M] [--dir DIR] [--plan] [--run-id ID] < tests.txt", con)
	dir := fs.String("dir", defaultDir, "directory for Bunpō's files")
	indexFlag := fs.Int("index", 0, "this machine's index, from 0 to total-1 (from BUNPO_INDEX or CI env if unset)")
	totalFlag := fs.Int("total", 0, "number of machines (from BUNPO_TOTAL or CI env if unset; optional with --plan)")
	fromPlan := fs.Bool("plan", false, "take this machine's share from plan.json instead of stdin")
	runIDFlag := fs.String("run-id", "", "identifier for this CI run (from BUNPO_RUN_ID or CI env if unset)")

	if err := fs.parse(args); err != nil {
		return err
	}

	visited := visitedFlags(fs.FlagSet)
	env := ci.Detect(getenv, split.MaxMachines)

	// The index names this machine's files. Files from an earlier attempt go
	// before any check below can fail, so a failure leaves nothing that verify
	// or merge could mistake for this attempt's files.
	idx, idxErr := resolveIndex(visited["index"], *indexFlag, env, true, split.MaxMachines)
	if idxErr == nil && idx.set {
		if err := removeStale(*dir, manifestName(idx.value), reportName(idx.value)); err != nil {
			return err
		}
	}

	if fs.NArg() > 0 {
		return fs.fail("unexpected argument %q; the test list comes on stdin", fs.Arg(0))
	}

	tot, err := resolveTotal(visited["total"], *totalFlag, env, true, split.MaxMachines)
	if err != nil {
		return fs.fail("%v", err)
	}

	if idxErr != nil {
		return fs.fail("%v", idxErr)
	}

	runID, err := resolveRunID(visited["run-id"], *runIDFlag, env)
	if err != nil {
		return fs.fail("%v", err)
	}

	switch {
	case !tot.set && !*fromPlan:
		return fs.fail("--total is required; %s", missingFlagHint("split", env.Recognized))

	case !idx.set:
		return fs.fail("--index is required; %s", missingFlagHint("split", env.Recognized))
	}

	if err := checkProviderTotalMismatch(idx, tot, env); err != nil {
		return fs.fail("%v", err)
	}

	if tot.set && idx.value >= tot.value {
		if idx.source == sourceFlag && tot.source == sourceFlag {
			return fs.fail("--index must be from 0 to %d", tot.value-1)
		}

		return fs.fail("%s must be from 0 to %d (%s)", idx.indexLabel(), tot.value-1, tot.label())
	}

	root, err := openDir(*dir, !*fromPlan)
	if err != nil {
		return err
	}
	defer root.Close()

	var m manifest.Manifest
	if *fromPlan {
		m, err = shareFromPlan(root, *dir, idx, tot, runID, con)
	} else {
		m, err = shareFromList(root, *dir, stdin, idx, tot, runID, con)
	}

	if err != nil {
		return err
	}

	// The list goes out before the manifest, so a list that never arrived
	// leaves no manifest for verify to accept.
	if err := printTests(stdout, m.Tests); err != nil {
		return fmt.Errorf("writing the test list: %w", err)
	}

	data, err := manifest.EncodeManifest(m)
	if err != nil {
		return err
	}

	if err := writeFile(root, manifestName(m.Index), data); err != nil {
		return err
	}

	if len(m.Tests) == 0 {
		con.info("machine %d has no tests: skip the test command, then run bunpo record with no reports", m.Index)
	}

	return nil
}

func printTests(stdout io.Writer, ids []string) error {
	w := bufio.NewWriter(stdout)

	for _, id := range ids {
		if _, err := w.WriteString(id); err != nil {
			return err
		}

		if err := w.WriteByte('\n'); err != nil {
			return err
		}
	}

	return w.Flush()
}

func shareFromList(root *os.Root, dir string, stdin io.Reader, idx, tot resolvedInt, runID resolvedString, con *console) (manifest.Manifest, error) {
	p, found, err := splitList(root, dir, stdin, tot.value, con)
	if err != nil {
		return manifest.Manifest{}, err
	}

	shard := p.Shards[idx.value]
	predicted := ""
	if found && p.Unknown < len(p.Tests) {
		predicted = ", predicted " + formatMS(p.Loads[idx.value])
	}

	con.info("machine %d of %d%s gets %d of %d tests%s%s", idx.value, tot.value, sourceNote(idx, tot), len(shard), len(p.Tests), predicted, runIDNote(runID))

	return manifest.Manifest{
		Index:    idx.value,
		Machines: tot.value,
		RunID:    runID.value,
		Digest:   manifest.HexDigest(p.Digest),
		Tests:    shard,
	}, nil
}

func shareFromPlan(root *os.Root, dir string, idx, tot resolvedInt, runID resolvedString, con *console) (manifest.Manifest, error) {
	data, ok, err := readFile(root, planName, manifest.MaxFileBytes)
	if err != nil {
		return manifest.Manifest{}, err
	}

	if !ok {
		return manifest.Manifest{}, fmt.Errorf("no %s in %s; run bunpo plan first", planName, dir)
	}

	p, err := manifest.DecodePlan(data)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("%s: %w", planName, err)
	}

	switch {
	case tot.set && tot.value != p.Machines:
		return manifest.Manifest{}, fmt.Errorf("%s but %s splits for %d machines", tot.label(), planName, p.Machines)

	case idx.value >= p.Machines:
		return manifest.Manifest{}, fmt.Errorf("%s but %s has machines 0 to %d", idx.indexLabel(), planName, p.Machines-1)

	case p.RunID != runID.value:
		return manifest.Manifest{}, checkFailed("%s has run ID %s, but this split has run ID %s",
			planName, formatRunIDError(p.RunID), formatRunIDError(runID.value))
	}

	shard := p.Shards[idx.value]
	con.info("machine %d of %d%s gets %d tests from %s%s", idx.value, p.Machines, sourceNote(idx, tot), len(shard), planName, runIDNote(runID))

	return manifest.Manifest{Index: idx.value, Machines: p.Machines, RunID: runID.value, Digest: p.Digest, Tests: shard}, nil
}

func cmdPlan(args []string, stdin io.Reader, _ io.Writer, con *console, getenv func(string) string) error {
	fs := newFlags("plan", "plan [--total M] [--dir DIR] [--run-id ID] < tests.txt", con)
	dir := fs.String("dir", defaultDir, "directory for Bunpō's files")
	totalFlag := fs.Int("total", 0, "number of machines (from BUNPO_TOTAL if unset)")
	runIDFlag := fs.String("run-id", "", "identifier for this CI run (from BUNPO_RUN_ID or CI env if unset)")

	if err := fs.parse(args); err != nil {
		return err
	}

	// Remove any leftover plan before the checks below, so a failed plan
	// never leaves an older run's plan behind in a reused directory.
	if err := removeStale(*dir, planName); err != nil {
		return err
	}

	if fs.NArg() > 0 {
		return fs.fail("unexpected argument %q; the test list comes on stdin", fs.Arg(0))
	}

	visited := visitedFlags(fs.FlagSet)
	env := ci.Detect(getenv, split.MaxMachines)

	// plan runs once outside the parallel jobs, so any CI provider total it
	// sees describes the wrong job; take --total or BUNPO_TOTAL only.
	tot, err := resolveTotal(visited["total"], *totalFlag, env, false, split.MaxMachines)
	if err != nil {
		return fs.fail("%v", err)
	}

	runID, err := resolveRunID(visited["run-id"], *runIDFlag, env)
	if err != nil {
		return fs.fail("%v", err)
	}

	if !tot.set {
		return fs.fail("--total is required; %s", missingFlagHint("plan", env.Recognized))
	}

	root, err := openDir(*dir, true)
	if err != nil {
		return err
	}
	defer root.Close()

	p, _, err := splitList(root, *dir, stdin, tot.value, con)
	if err != nil {
		return err
	}

	plan := manifest.Plan{Machines: tot.value, RunID: runID.value, Digest: manifest.HexDigest(p.Digest), Shards: p.Shards}
	data, err := manifest.EncodePlan(plan)
	if err != nil {
		return err
	}

	if err := writeFile(root, planName, data); err != nil {
		return err
	}

	con.info("planned %d tests across %d machines%s in %s%s", len(p.Tests), tot.value, sourceNote(resolvedInt{}, tot), planName, runIDNote(runID))
	return nil
}

// splitList reads the test list and the timing file, splits, and prints a
// summary. It reports whether a timing file existed.
func splitList(root *os.Root, dir string, stdin io.Reader, total int, con *console) (split.Plan, bool, error) {
	inv, err := readInventory(stdin)
	if err != nil {
		return split.Plan{}, false, err
	}

	timings, found, err := readTimings(root)
	if err != nil {
		return split.Plan{}, false, err
	}

	p, err := split.Split(inv, timings.Durations(), total)
	if err != nil {
		return split.Plan{}, false, err
	}

	printSummary(con, p, found, dir)
	return p, found, nil
}

func printSummary(con *console, p split.Plan, found bool, dir string) {
	hasKnown := found && p.Unknown < len(p.Tests)

	switch {
	case !found:
		con.info("no %s in %s yet, so every test counts the same", timingsName, dir)

	case !hasKnown:
		con.info("none of the %d tests have a recorded time yet, so every test counts the same", len(p.Tests))

	case p.Unknown > 0:
		con.info("%d of %d tests %s no recorded time and %s as the median, %s",
			p.Unknown, len(p.Tests), plural(p.Unknown, "has", "have"), plural(p.Unknown, "counts", "count"), formatMS(p.FillMS))
	}

	if hasKnown && len(p.Tests) > 0 {
		longest := safePath(p.Tests[slices.Index(p.Durations, p.LargestMS())])
		average := formatMS(p.TotalMS() / int64(p.Machines))

		con.info("predicted machine loads from %s to %s, average %s; longest file %s at %s",
			formatMS(slices.Min(p.Loads)), formatMS(slices.Max(p.Loads)), average, longest, formatMS(p.LargestMS()))

		if p.Dominant() {
			con.warn("%s alone takes longer than the average machine load; splitting by file cannot balance this suite", longest)
		}
	}

	if n := p.EmptyShards(); n > 0 {
		con.warn("%d of %d machines %s no tests", n, p.Machines, plural(n, "gets", "get"))
	}
}

// Package manifest holds the files machines exchange (manifests, the plan,
// run reports) and the verify check.
package manifest

import (
	"encoding/hex"
	"fmt"

	"github.com/nuggocto/bunpo/internal/jsonfile"
	"github.com/nuggocto/bunpo/internal/split"
	"github.com/nuggocto/bunpo/internal/timing"
)

const (
	FormatVersion = 3
	MaxFileBytes  = 64 << 20
)

var ErrInvalidFile = jsonfile.ErrInvalid

// Manifest records what one machine was asked to run.
type Manifest struct {
	Index    int
	Machines int
	RunID    string
	Speed    string   // canonical decimal speed factor ("1" by default)
	Digest   string   // lowercase hex
	Tests    []string // byte order
}

// Plan is a split for every machine, made once and shared.
type Plan struct {
	Machines int
	RunID    string
	Speeds   []string // canonical decimal speed factor per machine
	Digest   string
	Shards   [][]string
}

// RunReport records what one machine's test report said.
type RunReport struct {
	Index    int
	Machines int
	RunID    string
	Tests    timing.Report
}

func HexDigest(d [32]byte) string {
	return hex.EncodeToString(d[:])
}

// Pointer fields tell an absent member from a zero one.
type manifestJSON struct {
	Version  int64    `json:"version"`
	Index    *int     `json:"index"`
	Machines *int     `json:"machines"`
	RunID    *string  `json:"run_id"`
	Speed    *string  `json:"speed"`
	Digest   *string  `json:"digest"`
	Tests    []string `json:"tests"`
}

type planJSON struct {
	Version  int64      `json:"version"`
	Machines *int       `json:"machines"`
	RunID    *string    `json:"run_id"`
	Speeds   []string   `json:"speeds"`
	Digest   *string    `json:"digest"`
	Shards   [][]string `json:"shards"`
}

type observationJSON struct {
	Timed *bool  `json:"timed"`
	MS    *int64 `json:"ms"`
}

type reportJSON struct {
	Version  int64                      `json:"version"`
	Index    *int                       `json:"index"`
	Machines *int                       `json:"machines"`
	RunID    *string                    `json:"run_id"`
	Tests    map[string]observationJSON `json:"tests"`
}

func (m *manifestJSON) FileVersion() int64 { return m.Version }
func (p *planJSON) FileVersion() int64     { return p.Version }
func (r *reportJSON) FileVersion() int64   { return r.Version }

func EncodeManifest(m Manifest) ([]byte, error) {
	if m.Speed == "" {
		m.Speed = split.UnitSpeed.Text
	}
	if err := m.validate(); err != nil {
		return nil, err
	}

	return jsonfile.Encode("manifest", manifestJSON{FormatVersion, &m.Index, &m.Machines, &m.RunID, &m.Speed, &m.Digest, nonNil(m.Tests)}, MaxFileBytes)
}

func DecodeManifest(data []byte) (Manifest, error) {
	var raw manifestJSON
	if err := jsonfile.Decode("manifest", data, MaxFileBytes, FormatVersion, &raw); err != nil {
		return Manifest{}, err
	}

	err := jsonfile.Require("manifest",
		jsonfile.Member{Name: "index", Present: raw.Index != nil},
		jsonfile.Member{Name: "machines", Present: raw.Machines != nil},
		jsonfile.Member{Name: "run_id", Present: raw.RunID != nil},
		jsonfile.Member{Name: "speed", Present: raw.Speed != nil},
		jsonfile.Member{Name: "digest", Present: raw.Digest != nil},
		jsonfile.Member{Name: "tests", Present: raw.Tests != nil})
	if err != nil {
		return Manifest{}, err
	}

	m := Manifest{Index: *raw.Index, Machines: *raw.Machines, RunID: *raw.RunID, Speed: *raw.Speed, Digest: *raw.Digest, Tests: raw.Tests}
	if err := m.validate(); err != nil {
		return Manifest{}, err
	}

	return m, nil
}

func EncodePlan(p Plan) ([]byte, error) {
	if p.Speeds == nil && p.Machines >= 1 && p.Machines <= split.MaxMachines {
		p.Speeds = make([]string, p.Machines)
		for i := range p.Speeds {
			p.Speeds[i] = split.UnitSpeed.Text
		}
	}
	if err := p.validate(); err != nil {
		return nil, err
	}

	shards := make([][]string, len(p.Shards))
	for i, s := range p.Shards {
		shards[i] = nonNil(s)
	}

	return jsonfile.Encode("plan", planJSON{FormatVersion, &p.Machines, &p.RunID, p.Speeds, &p.Digest, shards}, MaxFileBytes)
}

func DecodePlan(data []byte) (Plan, error) {
	var raw planJSON
	if err := jsonfile.Decode("plan", data, MaxFileBytes, FormatVersion, &raw); err != nil {
		return Plan{}, err
	}

	err := jsonfile.Require("plan",
		jsonfile.Member{Name: "machines", Present: raw.Machines != nil},
		jsonfile.Member{Name: "run_id", Present: raw.RunID != nil},
		jsonfile.Member{Name: "speeds", Present: raw.Speeds != nil},
		jsonfile.Member{Name: "digest", Present: raw.Digest != nil},
		jsonfile.Member{Name: "shards", Present: raw.Shards != nil})
	if err != nil {
		return Plan{}, err
	}

	for i, s := range raw.Shards {
		if s == nil {
			return Plan{}, fmt.Errorf("%w: plan shard %d is null", ErrInvalidFile, i)
		}
	}

	p := Plan{Machines: *raw.Machines, RunID: *raw.RunID, Speeds: raw.Speeds, Digest: *raw.Digest, Shards: raw.Shards}
	if err := p.validate(); err != nil {
		return Plan{}, err
	}

	return p, nil
}

func EncodeRunReport(r RunReport) ([]byte, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}

	tests := make(map[string]observationJSON, len(r.Tests))
	for id, o := range r.Tests {
		tests[id] = observationJSON{Timed: &o.Timed, MS: &o.MS}
	}

	return jsonfile.Encode("run report", reportJSON{FormatVersion, &r.Index, &r.Machines, &r.RunID, tests}, MaxFileBytes)
}

func DecodeRunReport(data []byte) (RunReport, error) {
	var raw reportJSON
	if err := jsonfile.Decode("run report", data, MaxFileBytes, FormatVersion, &raw); err != nil {
		return RunReport{}, err
	}

	err := jsonfile.Require("run report",
		jsonfile.Member{Name: "index", Present: raw.Index != nil},
		jsonfile.Member{Name: "machines", Present: raw.Machines != nil},
		jsonfile.Member{Name: "run_id", Present: raw.RunID != nil},
		jsonfile.Member{Name: "tests", Present: raw.Tests != nil})
	if err != nil {
		return RunReport{}, err
	}

	r := RunReport{Index: *raw.Index, Machines: *raw.Machines, RunID: *raw.RunID, Tests: make(timing.Report, len(raw.Tests))}
	var firstBadID string
	var firstErr error
	for id, o := range raw.Tests {
		if err := jsonfile.Require(fmt.Sprintf("run report test %q", id),
			jsonfile.Member{Name: "timed", Present: o.Timed != nil},
			jsonfile.Member{Name: "ms", Present: o.MS != nil}); err != nil {
			if firstErr == nil || id < firstBadID {
				firstBadID, firstErr = id, err
			}

			continue
		}

		r.Tests[id] = timing.Observation{Timed: *o.Timed, MS: *o.MS}
	}

	if firstErr != nil {
		return RunReport{}, firstErr
	}

	if err := r.validate(); err != nil {
		return RunReport{}, err
	}

	return r, nil
}

func (m Manifest) validate() error {
	if err := checkMachine("manifest", m.Index, m.Machines); err != nil {
		return err
	}

	if err := checkRunID("manifest", m.RunID); err != nil {
		return err
	}

	if err := checkSpeed("manifest", m.Speed); err != nil {
		return err
	}

	if err := checkDigest("manifest", m.Digest); err != nil {
		return err
	}

	return checkSorted("manifest", m.Tests)
}

func (p Plan) validate() error {
	if err := checkMachine("plan", 0, p.Machines); err != nil {
		return err
	}

	if err := checkRunID("plan", p.RunID); err != nil {
		return err
	}

	if len(p.Speeds) != p.Machines {
		return fmt.Errorf("%w: plan has %d speeds for %d machines", ErrInvalidFile, len(p.Speeds), p.Machines)
	}

	for i, s := range p.Speeds {
		if err := checkSpeed(fmt.Sprintf("plan speed %d", i), s); err != nil {
			return err
		}
	}

	if err := checkDigest("plan", p.Digest); err != nil {
		return err
	}

	if len(p.Shards) != p.Machines {
		return fmt.Errorf("%w: plan has %d shards for %d machines", ErrInvalidFile, len(p.Shards), p.Machines)
	}

	seen := make(map[string]int)
	for i, shard := range p.Shards {
		if err := checkSorted("plan", shard); err != nil {
			return err
		}

		for _, id := range shard {
			if j, dup := seen[id]; dup {
				return fmt.Errorf("%w: plan assigns %q to machines %d and %d", ErrInvalidFile, id, j, i)
			}

			seen[id] = i
		}
	}

	if len(seen) > split.MaxTests {
		return fmt.Errorf("%w: plan has more than %d tests", ErrInvalidFile, split.MaxTests)
	}

	for i, shard := range p.Shards {
		for _, id := range shard {
			if file, _, isCase := split.SplitCaseID(id); isCase {
				if j, overlap := seen[file]; overlap {
					return fmt.Errorf("%w: plan assigns file %q (machine %d) and case %q (machine %d)", ErrInvalidFile, file, j, id, i)
				}
			}
		}
	}

	return nil
}

func (r RunReport) validate() error {
	if err := checkMachine("run report", r.Index, r.Machines); err != nil {
		return err
	}

	if err := checkRunID("run report", r.RunID); err != nil {
		return err
	}

	if len(r.Tests) > split.MaxTests {
		return fmt.Errorf("%w: run report has more than %d tests", ErrInvalidFile, split.MaxTests)
	}

	var firstBadID string
	var firstErr error
	for id, o := range r.Tests {
		err := checkID("run report", id)
		if err == nil && (o.MS < 0 || o.MS > timing.MaxDurationMS || (!o.Timed && o.MS != 0)) {
			err = fmt.Errorf("%w: run report gives %q %d ms (timed %t)", ErrInvalidFile, id, o.MS, o.Timed)
		}
		if err == nil {
			if file, _, isCase := split.SplitCaseID(id); isCase {
				if _, overlap := r.Tests[file]; overlap {
					err = fmt.Errorf("%w: run report mixes file %q with case %q", ErrInvalidFile, file, id)
				}
			}
		}

		if err != nil && (firstErr == nil || id < firstBadID) {
			firstBadID, firstErr = id, err
		}
	}

	return firstErr
}

func checkMachine(kind string, index, machines int) error {
	if machines < 1 || machines > split.MaxMachines {
		return fmt.Errorf("%w: %s has %d machines, want 1 to %d", ErrInvalidFile, kind, machines, split.MaxMachines)
	}

	if index < 0 || index >= machines {
		return fmt.Errorf("%w: %s has machine index %d, want 0 to %d", ErrInvalidFile, kind, index, machines-1)
	}

	return nil
}

func checkRunID(kind, id string) error {
	if id == "" {
		return nil
	}

	if err := timing.ValidateRunID(id); err != nil {
		return fmt.Errorf("%w: %s has invalid run ID %q: %v", ErrInvalidFile, kind, id, err)
	}

	return nil
}

func checkSpeed(kind, s string) error {
	parsed, err := split.ParseSpeed(s)
	if err != nil || parsed.Text != s {
		return fmt.Errorf("%w: %s has invalid speed %q", ErrInvalidFile, kind, s)
	}

	return nil
}

func checkDigest(kind, d string) error {
	if len(d) != 64 {
		return fmt.Errorf("%w: %s digest %q is not 64 hex digits", ErrInvalidFile, kind, d)
	}

	for _, c := range d {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return fmt.Errorf("%w: %s digest %q is not lowercase hex", ErrInvalidFile, kind, d)
		}
	}

	return nil
}

// checkSorted requires canonical, unique identifiers in byte order, as the
// split writes them, with no whole file mixed with cases inside that file.
func checkSorted(kind string, ids []string) error {
	if len(ids) > split.MaxTests {
		return fmt.Errorf("%w: %s has more than %d tests", ErrInvalidFile, kind, split.MaxTests)
	}

	var wholeFiles map[string]struct{}
	for i, id := range ids {
		if err := checkID(kind, id); err != nil {
			return err
		}

		if i > 0 && ids[i-1] >= id {
			return fmt.Errorf("%w: %s lists %q after %q; tests must be unique and in byte order", ErrInvalidFile, kind, id, ids[i-1])
		}

		if file, _, isCase := split.SplitCaseID(id); isCase {
			// Because ids is sorted in byte order and file < file+"::...",
			// any overlapping whole file was already seen earlier in the slice.
			if _, overlap := wholeFiles[file]; overlap {
				return fmt.Errorf("%w: %s mixes file %q with case %q", ErrInvalidFile, kind, file, id)
			}
		} else {
			if wholeFiles == nil {
				wholeFiles = make(map[string]struct{}, len(ids))
			}
			wholeFiles[id] = struct{}{}
		}
	}

	return nil
}

// checkID requires canonical form. Canonical identifiers hold no backslash,
// so the POSIX rules work on every platform.
func checkID(kind, id string) error {
	c, err := split.Canonical(id, split.POSIX)
	if err != nil || c != id {
		return fmt.Errorf("%w: %s has non-canonical test identifier %q", ErrInvalidFile, kind, id)
	}

	return nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}

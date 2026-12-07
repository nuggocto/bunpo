// Package timing holds the timing file: recent durations per test, merging
// runs into it, and pruning tests that stopped appearing.
package timing

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nuggocto/bunpo/internal/jsonfile"
)

const (
	FormatVersion    = 2
	MinFormatVersion = 1
	MaxSamples       = 5
	PruneAfterRuns   = 30
	MaxMergedRuns    = 30
	MaxRunIDBytes    = 256
	MaxFileBytes     = 64 << 20

	// MaxDurationMS is 30 days. It keeps a total of split.MaxTests durations
	// inside int64.
	MaxDurationMS int64 = 30 * 24 * 60 * 60 * 1000
)

var (
	ErrUnsupportedVersion = jsonfile.ErrUnsupportedVersion
	ErrInvalidFile        = jsonfile.ErrInvalid
)

const kind = "timing file"

// File is a decoded timing file. Run counts merges, and MergedRuns holds up to
// MaxMergedRuns recent non-empty run IDs, oldest first.
type File struct {
	Run        int64
	MergedRuns []string
	Tests      map[string]Entry
}

// HasMergedRun reports whether non-empty runID is recorded in f.MergedRuns.
func (f File) HasMergedRun(runID string) bool {
	if runID == "" {
		return false
	}

	return slices.Contains(f.MergedRuns, runID)
}

// ValidateRunID checks whether id is a valid non-empty run identifier: 1 to
// MaxRunIDBytes bytes, valid UTF-8, no Unicode control characters, and not only
// whitespace.
func ValidateRunID(id string) error {
	if id == "" {
		return errors.New("must not be empty")
	}

	if len(id) > MaxRunIDBytes {
		return fmt.Errorf("is %d bytes, over the %d byte limit", len(id), MaxRunIDBytes)
	}

	if !utf8.ValidString(id) {
		return errors.New("is not valid UTF-8")
	}

	for _, r := range id {
		if unicode.IsControl(r) {
			return errors.New("contains a control character")
		}
	}

	if strings.TrimSpace(id) == "" {
		return errors.New("must not be only whitespace")
	}

	return nil
}

// Entry is one test's history.
type Entry struct {
	// Samples holds recent durations in milliseconds, oldest first. It is
	// empty for a test that has never fully passed.
	Samples []int64

	// LastSeen is the Run of the last merge that saw the test.
	LastSeen int64
}

// sampleSlice decodes a JSON array of non-null integers into []int64.
type sampleSlice []int64

func (s *sampleSlice) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	values, err := decodeNonNullArray[int64](dec, MaxSamples, "sample")
	if err != nil {
		return err
	}

	*s = values
	return nil
}

// mergedRunsSlice decodes a JSON array of non-null strings while remembering
// whether the member appeared in the JSON object (even as null), so version 1
// files can reject "merged_runs" and version 2 files can require a non-null array.
type mergedRunsSlice struct {
	present bool
	values  []string
}

func (s *mergedRunsSlice) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	s.present = true

	values, err := decodeNonNullArray[string](dec, MaxMergedRuns, "merged run ID")
	if err != nil {
		return err
	}

	s.values = values
	return nil
}

// decodeNonNullArray decodes a JSON array whose elements may not be null,
// which encoding/json/v2 would otherwise decode as zero values. A null array
// decodes as nil, for the caller to reject or accept. what names an element
// in errors, and maxLen bounds the decoded length during streaming.
func decodeNonNullArray[T any](dec *jsontext.Decoder, maxLen int, what string) ([]T, error) {
	if dec.PeekKind() == 'n' {
		_, err := dec.ReadToken()
		return nil, err
	}

	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}

	if tok.Kind() != '[' {
		return nil, fmt.Errorf("expected array, got %s", tok.Kind())
	}

	out := make([]T, 0, maxLen)
	for dec.PeekKind() != ']' {
		if len(out) >= maxLen {
			return nil, fmt.Errorf("too many %ss; the limit is %d", what, maxLen)
		}

		if dec.PeekKind() == 'n' {
			return nil, fmt.Errorf("%s cannot be null", what)
		}

		var v T
		if err := json.UnmarshalDecode(dec, &v); err != nil {
			return nil, err
		}

		out = append(out, v)
	}

	if _, err := dec.ReadToken(); err != nil {
		return nil, err
	}

	return out, nil
}

type entryDecodeJSON struct {
	Samples  sampleSlice `json:"samples"`
	LastSeen *int64      `json:"last_seen"`
}

type fileDecodeJSON struct {
	Version    int64                      `json:"version"`
	Run        *int64                     `json:"run"` // a pointer tells absent from 0
	MergedRuns mergedRunsSlice            `json:"merged_runs"`
	Tests      map[string]entryDecodeJSON `json:"tests"`
}

func (f *fileDecodeJSON) FileVersion() int64 { return f.Version }

type entryEncodeJSON struct {
	Samples  []int64 `json:"samples"`
	LastSeen int64   `json:"last_seen"`
}

type fileEncodeJSON struct {
	Version    int64                      `json:"version"`
	Run        int64                      `json:"run"`
	MergedRuns []string                   `json:"merged_runs"`
	Tests      map[string]entryEncodeJSON `json:"tests"`
}

func Decode(data []byte) (File, error) {
	var raw fileDecodeJSON
	if err := jsonfile.DecodeRange(kind, data, MaxFileBytes, MinFormatVersion, FormatVersion, &raw); err != nil {
		return File{}, err
	}

	if raw.Version == 1 && raw.MergedRuns.present {
		return File{}, fmt.Errorf("%w: %s version 1 does not allow %q", ErrInvalidFile, kind, "merged_runs")
	}

	required := []jsonfile.Member{
		{Name: "run", Present: raw.Run != nil},
		{Name: "tests", Present: raw.Tests != nil},
	}
	if raw.Version == 2 {
		required = append(required, jsonfile.Member{Name: "merged_runs", Present: raw.MergedRuns.present && raw.MergedRuns.values != nil})
	}

	if err := jsonfile.Require(kind, required...); err != nil {
		return File{}, err
	}

	run := *raw.Run
	if run < 0 {
		return File{}, fmt.Errorf("%w: %s: run %d is negative", ErrInvalidFile, kind, run)
	}

	var mergedRuns []string
	if raw.Version == 2 {
		mergedRuns = raw.MergedRuns.values
	}

	if err := validateMergedRuns(mergedRuns, run); err != nil {
		return File{}, err
	}

	tests := make(map[string]Entry, len(raw.Tests))
	var firstBadID string
	var firstErr error
	for id, e := range raw.Tests {
		err := jsonfile.Require(fmt.Sprintf("%s test %q", kind, id),
			jsonfile.Member{Name: "samples", Present: e.Samples != nil},
			jsonfile.Member{Name: "last_seen", Present: e.LastSeen != nil})
		if err != nil {
			if firstErr == nil || id < firstBadID {
				firstBadID, firstErr = id, err
			}

			continue
		}

		entry := Entry{Samples: []int64(e.Samples), LastSeen: *e.LastSeen}
		if err := validateEntry(id, entry, run); err != nil {
			if firstErr == nil || id < firstBadID {
				firstBadID, firstErr = id, err
			}

			continue
		}

		tests[id] = entry
	}

	if firstErr != nil {
		return File{}, firstErr
	}

	return File{Run: run, MergedRuns: mergedRuns, Tests: tests}, nil
}

// Encode returns the same bytes for the same file, so caches and diffs stay
// stable.
func Encode(f File) ([]byte, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}

	mergedRuns := f.MergedRuns
	if mergedRuns == nil {
		mergedRuns = []string{}
	}

	tests := make(map[string]entryEncodeJSON, len(f.Tests))
	for id, e := range f.Tests {
		samples := e.Samples
		if samples == nil {
			samples = []int64{}
		}

		tests[id] = entryEncodeJSON{Samples: samples, LastSeen: e.LastSeen}
	}

	return jsonfile.Encode(kind, fileEncodeJSON{
		Version:    FormatVersion,
		Run:        f.Run,
		MergedRuns: mergedRuns,
		Tests:      tests,
	}, MaxFileBytes)
}

// Durations returns each test's median. Tests without samples are left out,
// so a split treats them as unknown.
func (f File) Durations() map[string]int64 {
	out := make(map[string]int64, len(f.Tests))

	for id, e := range f.Tests {
		if ms, ok := Median(e.Samples); ok {
			out[id] = ms
		}
	}

	return out
}

func (f File) validate() error {
	if f.Run < 0 {
		return fmt.Errorf("%w: %s: run %d is negative", ErrInvalidFile, kind, f.Run)
	}

	if err := validateMergedRuns(f.MergedRuns, f.Run); err != nil {
		return err
	}

	var firstBadID string
	var firstErr error
	for id, e := range f.Tests {
		if err := validateEntry(id, e, f.Run); err != nil {
			if firstErr == nil || id < firstBadID {
				firstBadID, firstErr = id, err
			}
		}
	}

	return firstErr
}

func validateMergedRuns(runs []string, run int64) error {
	if len(runs) > MaxMergedRuns {
		return fmt.Errorf("%w: %s has %d merged runs; the limit is %d", ErrInvalidFile, kind, len(runs), MaxMergedRuns)
	}

	if int64(len(runs)) > run {
		return fmt.Errorf("%w: %s has %d merged runs, exceeding run count %d", ErrInvalidFile, kind, len(runs), run)
	}

	seen := make(map[string]bool, len(runs))
	for _, id := range runs {
		if err := ValidateRunID(id); err != nil {
			return fmt.Errorf("%w: %s has invalid merged run ID %q: %v", ErrInvalidFile, kind, id, err)
		}

		if seen[id] {
			return fmt.Errorf("%w: %s lists merged run ID %q more than once", ErrInvalidFile, kind, id)
		}

		seen[id] = true
	}

	return nil
}

func validateEntry(id string, e Entry, run int64) error {
	if !validID(id) {
		return fmt.Errorf("%w: %s has non-canonical test identifier %q", ErrInvalidFile, kind, id)
	}

	if len(e.Samples) > MaxSamples {
		return fmt.Errorf("%w: %s: test %q has %d samples; the limit is %d", ErrInvalidFile, kind, id, len(e.Samples), MaxSamples)
	}

	for _, ms := range e.Samples {
		if ms < 0 || ms > MaxDurationMS {
			return fmt.Errorf("%w: %s: test %q has duration %d ms outside 0 to %d", ErrInvalidFile, kind, id, ms, MaxDurationMS)
		}
	}

	if e.LastSeen < 0 || e.LastSeen > run {
		return fmt.Errorf("%w: %s: test %q was last seen at run %d, outside 0 to %d", ErrInvalidFile, kind, id, e.LastSeen, run)
	}

	return nil
}

// validID reports whether id is already in canonical POSIX form (either a
// file path or file::selector): non-empty, valid UTF-8, no NUL/CR/LF; the file
// part is slash-separated with no empty, "." or ".." components, no
// backslashes, and no leading Windows drive, while any selector after the
// first "::" is non-empty and preserved verbatim. Kept here to preserve the
// one-way dependency from split to timing.
func validID(id string) bool {
	if id == "" || !utf8.ValidString(id) || strings.ContainsAny(id, "\x00\r\n") {
		return false
	}

	if file, sel, isCase := strings.Cut(id, "::"); isCase {
		return sel != "" && validFilePath(file)
	}

	return validFilePath(id)
}

func validFilePath(p string) bool {
	if p == "" || strings.Contains(p, `\`) {
		return false
	}

	first := true
	for part := range strings.SplitSeq(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}

		if first && len(part) >= 2 && part[1] == ':' &&
			(('a' <= part[0] && part[0] <= 'z') || ('A' <= part[0] && part[0] <= 'Z')) {
			return false
		}

		first = false
	}

	return true
}

// Median averages the two middle values for an even count, rounding half up,
// like a spreadsheet. It reports false for no values. Values must not be
// negative.
func Median(values []int64) (int64, bool) {
	if len(values) == 0 {
		return 0, false
	}

	var sorted []int64
	var buf [MaxSamples]int64
	if len(values) <= len(buf) {
		sorted = buf[:len(values)]
		copy(sorted, values)
	} else {
		sorted = slices.Clone(values)
	}

	slices.Sort(sorted)

	if sorted[0] < 0 {
		panic(fmt.Sprintf("timing.Median: negative value %d", sorted[0]))
	}

	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid], true
	}

	// lo + d/2 + d%2 cannot overflow, unlike (lo+hi+1)/2.
	lo, hi := sorted[mid-1], sorted[mid]
	d := hi - lo
	return lo + d/2 + d%2, true
}

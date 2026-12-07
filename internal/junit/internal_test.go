package junit

import (
	"errors"
	"io"
	"math/big"
	"strings"
	"testing"
)

func TestParseSeconds(t *testing.T) {
	// want is the exact value as a fraction of seconds.
	tests := []struct {
		in   string
		want string
	}{
		{"", "0"},
		{"0", "0"},
		{"0.000", "0"},
		{"1", "1"},
		{"1.5", "3/2"},
		{".5", "1/2"},
		{"1.", "1"},
		{" 0.25 ", "1/4"},
		{"0.000340", "17/50000"},
		{"0.0004999996", "1249999/2500000000"},
		// JavaScript writes tiny numbers with an exponent.
		{"1e-7", "1/10000000"},
		{"2.5E-3", "1/400"},
		{"1.2e+1", "12"},
		{"2592000", "2592000"},
	}

	for _, tc := range tests {
		got, err := parseSeconds(tc.in)
		if err != nil || got.RatString() != tc.want {
			t.Errorf("parseSeconds(%q) = %v, %v; want %s", tc.in, got, err, tc.want)
		}
	}
}

func TestParseSecondsRejects(t *testing.T) {
	for _, in := range []string{
		"-1", "+1", "abc", "1.2.3", "0x10", "NaN", "Inf", "1e", "1e999", ".", "1 2",
		"2592000.000000001", "12345678901234567890123456789012345678901",
	} {
		if got, err := parseSeconds(in); err == nil {
			t.Errorf("parseSeconds(%q) = %v; want an error", in, got)
		}
	}
}

func TestFileMS(t *testing.T) {
	tests := []struct {
		seconds *big.Rat
		want    int64
	}{
		{nil, 0},
		{big.NewRat(0, 1), 0},
		{big.NewRat(1, 2000), 1},              // 0.5 ms rounds up
		{big.NewRat(4999999, 10000000000), 0}, // 0.4999999 ms rounds down
		{big.NewRat(3, 2), 1500},
	}

	for _, tc := range tests {
		if got := (File{Seconds: tc.seconds}).MS(); got != tc.want {
			t.Errorf("MS of %v s = %d; want %d", tc.seconds, got, tc.want)
		}
	}
}

// endless reaches the size limit without holding the input in memory.
type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}

	return len(p), nil
}

func TestReadStopsAtSizeLimit(t *testing.T) {
	r := io.MultiReader(strings.NewReader("<testsuite>"), endless{})
	_, err := read(r, FileAttribute, nil, 1<<16, MaxFiles)
	if !errors.Is(err, ErrInvalidReport) || !strings.Contains(err.Error(), "over the size limit of 65536 bytes") {
		t.Fatalf("error = %v; want the size limit", err)
	}
}

func TestReadStopsAtFileLimit(t *testing.T) {
	xmlInput := `<testsuite><testcase file="a.py" time="1"/><testcase file="a.py" time="2"/><testcase file="b.py" time="1"/><testcase file="c.py" time="1"/></testsuite>`
	_, err := read(strings.NewReader(xmlInput), FileAttribute, nil, MaxReportBytes, 2)
	if !errors.Is(err, ErrInvalidReport) || !strings.Contains(err.Error(), "more than 2 files") {
		t.Fatalf("error = %v; want the file limit", err)
	}
}

func TestReadLinesBounds(t *testing.T) {
	t.Run("size limit", func(t *testing.T) {
		r := strings.NewReader(strings.Repeat("a.py 1\n", 100))
		_, err := readLines(r, 64, 1000, MaxFiles)
		if !errors.Is(err, ErrInvalidReport) || !strings.Contains(err.Error(), "over the size limit of 64 bytes") {
			t.Fatalf("error = %v; want the size limit", err)
		}
	})

	t.Run("size limit beats bad data past the limit", func(t *testing.T) {
		// Bytes past maxBytes must not be parsed and mask the size-limit error.
		r := strings.NewReader(strings.Repeat("a.py 1\n", 10) + "not-a-valid-line\n")
		_, err := readLines(r, 64, 10, MaxFiles)
		if !errors.Is(err, ErrInvalidReport) || !strings.Contains(err.Error(), "over the size limit of 64 bytes") {
			t.Fatalf("error = %v; want the size limit", err)
		}
	})

	t.Run("line limit", func(t *testing.T) {
		r := strings.NewReader("a.py 1\nb.py 2\nc.py 3\n")
		_, err := readLines(r, 1024, 2, MaxFiles)
		if !errors.Is(err, ErrInvalidReport) || !strings.Contains(err.Error(), "more than 2 lines") {
			t.Fatalf("error = %v; want the line limit", err)
		}
	})

	t.Run("file limit", func(t *testing.T) {
		r := strings.NewReader("a.py 1\na.py 2\nb.py 1\nc.py 1\n")
		_, err := readLines(r, 1024, 10, 2)
		if !errors.Is(err, ErrInvalidReport) || !strings.Contains(err.Error(), "more than 2 files") {
			t.Fatalf("error = %v; want the file limit", err)
		}
	})
}

func TestReadLinesSkipMarker(t *testing.T) {
	in := strings.Join([]string{
		"tests/slow.py::test_skip skip",
		"tests/slow.py::test_mixed skip",
		"tests/slow.py::test_mixed 120",
		"tests/slow.py::test_fail skip",
		"tests/slow.py::test_fail -",
	}, "\n") + "\n"

	rep, err := ReadLines(strings.NewReader(in))
	if err != nil {
		t.Fatalf("ReadLines: %v", err)
	}

	gotSkip := rep.Files["tests/slow.py::test_skip"]
	if gotSkip.Failed || gotSkip.Cases != 1 || gotSkip.Skipped != 1 {
		t.Fatalf("skipped entry = %+v; want Cases=1 Skipped=1 Failed=false", gotSkip)
	}

	gotMixed := rep.Files["tests/slow.py::test_mixed"]
	if gotMixed.Failed || gotMixed.Cases != 2 || gotMixed.Skipped != 1 || gotMixed.MS() != 120 {
		t.Fatalf("mixed entry = %+v; want Cases=2 Skipped=1 Failed=false MS=120", gotMixed)
	}

	gotFail := rep.Files["tests/slow.py::test_fail"]
	if !gotFail.Failed || gotFail.Cases != 2 || gotFail.Skipped != 1 {
		t.Fatalf("fail entry = %+v; want Cases=2 Skipped=1 Failed=true", gotFail)
	}
}

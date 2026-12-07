package split

import (
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"strings"
)

const (
	// MaxSpeedValue bounds each machine's decimal speed factor (0 < speed <= 1,000,000).
	// Combined with maxSpeedFracDigits = 6, every scaled integer speed is at most
	// 10^12, sum(speeds) for 256 machines is at most 2.56e14, and every product with
	// total durations (<= 5.184e14 ms) fits in 128-bit unsigned arithmetic.
	MaxSpeedValue = 1_000_000

	speedScale         = 1_000_000 // 10^maxSpeedFracDigits
	maxSpeedFracDigits = 6
	maxSpeedTokenBytes = 32
)

var ErrInvalidSpeeds = errors.New("invalid machine speeds")

// Speed is one machine's exact positive decimal speed factor relative to a
// speed-1 reference machine (for example, "1.6" means 1.6x as fast as speed 1).
// Num/Den is its reduced rational value and Text is its canonical decimal form.
type Speed struct {
	Num  int64
	Den  int64
	Text string
}

// UnitSpeed is the default speed factor of 1.
var UnitSpeed = Speed{Num: 1, Den: 1, Text: "1"}

// IsUnit reports whether s is the default speed factor of 1.
func (s Speed) IsUnit() bool {
	return s.Num == 1 && s.Den == 1 && s.Text == "1"
}

// ParseSpeed parses one positive decimal speed factor (such as "1.6" or "2")
// into its exact reduced rational and canonical decimal spelling, with no
// floating-point arithmetic.
func ParseSpeed(raw string) (Speed, error) {
	if raw == "" {
		return Speed{}, fmt.Errorf("%w: empty value", ErrInvalidSpeeds)
	}

	if len(raw) > maxSpeedTokenBytes {
		return Speed{}, fmt.Errorf("%w: %q is longer than %d characters", ErrInvalidSpeeds, raw, maxSpeedTokenBytes)
	}

	dot := -1
	for i := range len(raw) {
		c := raw[i]
		if c == '.' {
			if dot >= 0 {
				return Speed{}, fmt.Errorf("%w: %q must be a positive decimal number such as 1.5 or 2", ErrInvalidSpeeds, raw)
			}
			dot = i
			continue
		}

		if c < '0' || c > '9' {
			return Speed{}, fmt.Errorf("%w: %q must be a positive decimal number such as 1.5 or 2", ErrInvalidSpeeds, raw)
		}
	}

	whole, frac := raw, ""
	if dot >= 0 {
		if dot == 0 || dot == len(raw)-1 {
			return Speed{}, fmt.Errorf("%w: %q must be a positive decimal number such as 1.5 or 2", ErrInvalidSpeeds, raw)
		}
		whole, frac = raw[:dot], raw[dot+1:]
		if len(frac) > maxSpeedFracDigits {
			return Speed{}, fmt.Errorf("%w: %q has %d decimal places, want at most %d", ErrInvalidSpeeds, raw, len(frac), maxSpeedFracDigits)
		}
	}

	// Canonicalize decimal text: trim leading zeros on whole and trailing zeros on frac.
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	frac = strings.TrimRight(frac, "0")

	if whole == "0" && frac == "" {
		return Speed{}, fmt.Errorf("%w: %q must be greater than zero", ErrInvalidSpeeds, raw)
	}

	// Bound whole <= MaxSpeedValue before integer parsing so arithmetic cannot overflow.
	if len(whole) > 7 {
		return Speed{}, fmt.Errorf("%w: %q exceeds maximum speed %d", ErrInvalidSpeeds, raw, MaxSpeedValue)
	}

	var wholeVal int64
	for i := range len(whole) {
		wholeVal = wholeVal*10 + int64(whole[i]-'0')
	}

	var fracVal int64
	var den int64 = 1
	for i := range len(frac) {
		fracVal = fracVal*10 + int64(frac[i]-'0')
		den *= 10
	}

	if wholeVal > MaxSpeedValue || (wholeVal == MaxSpeedValue && fracVal > 0) {
		return Speed{}, fmt.Errorf("%w: %q exceeds maximum speed %d", ErrInvalidSpeeds, raw, MaxSpeedValue)
	}

	num := wholeVal*den + fracVal
	g := gcdInt64(num, den)

	text := whole
	if frac != "" {
		text = whole + "." + frac
	}

	return Speed{Num: num / g, Den: den / g, Text: text}, nil
}

// ParseSpeeds parses a comma-separated list of positive decimal speed factors
// (such as "1.6,1" or "1.6, 1"). Optional ASCII spaces around commas are
// allowed; tabs, newlines, signs, exponents, and zero values are rejected.
func ParseSpeeds(raw string) ([]Speed, error) {
	if raw == "" {
		return nil, fmt.Errorf("%w: must not be empty", ErrInvalidSpeeds)
	}

	parts := strings.Split(raw, ",")
	if len(parts) > MaxMachines {
		return nil, fmt.Errorf("%w: %d values, want at most %d", ErrInvalidSpeeds, len(parts), MaxMachines)
	}

	out := make([]Speed, len(parts))
	for i, part := range parts {
		trimmed := strings.Trim(part, " ")
		s, err := ParseSpeed(trimmed)
		if err != nil {
			return nil, fmt.Errorf("speed %d: %w", i, err)
		}
		out[i] = s
	}

	return out, nil
}

// normalizeSpeeds validates speeds for machines, returning both the canonical
// Speed slice (defaulting to all UnitSpeed when speeds is nil) and the
// GCD-reduced integer weights for exact dealing and dominance checks.
func normalizeSpeeds(machines int, speeds []Speed) (canonical []Speed, rel []int64, err error) {
	canonical = make([]Speed, machines)
	rel = make([]int64, machines)

	if speeds == nil {
		for i := range machines {
			canonical[i] = UnitSpeed
			rel[i] = 1
		}
		return canonical, rel, nil
	}

	if len(speeds) != machines {
		return nil, nil, fmt.Errorf("%w: got %d speeds for %d machines", ErrInvalidSpeeds, len(speeds), machines)
	}

	var g int64
	for i, s := range speeds {
		parsed, err := ParseSpeed(s.Text)
		if err != nil {
			return nil, nil, fmt.Errorf("machine %d: %w", i, err)
		}
		if s.Num != 0 || s.Den != 0 {
			if s.Num != parsed.Num || s.Den != parsed.Den {
				return nil, nil, fmt.Errorf("%w: machine %d has inconsistent speed %+v", ErrInvalidSpeeds, i, s)
			}
		}

		canonical[i] = parsed
		scaled := parsed.Num * (speedScale / parsed.Den)
		rel[i] = scaled
		if g == 0 {
			g = scaled
		} else {
			g = gcdInt64(g, scaled)
		}
	}

	for i := range rel {
		rel[i] /= g
	}

	return canonical, rel, nil
}

func gcdInt64(a, b int64) int64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// allUnitSpeeds reports whether every speed equals 1.
func allUnitSpeeds(speeds []Speed) bool {
	for _, s := range speeds {
		if !s.IsUnit() {
			return false
		}
	}
	return true
}

// FormatSpeeds formats canonical speed factors as a comma-separated list (e.g. "1.6,1").
func FormatSpeeds(speeds []Speed) string {
	var b strings.Builder
	for i, s := range speeds {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s.Text)
	}
	return b.String()
}

// SpeedTexts returns each speed's canonical decimal string.
func SpeedTexts(speeds []Speed) []string {
	out := make([]string, len(speeds))
	for i, s := range speeds {
		out[i] = s.Text
	}
	return out
}

// PredictedFinishMS returns loadMS / speed rounded half-up to whole milliseconds.
// It reports false only if the result would overflow int64.
func PredictedFinishMS(loadMS int64, s Speed) (int64, bool) {
	if loadMS == 0 || s.IsUnit() {
		return loadMS, true
	}

	num := new(big.Int).Mul(big.NewInt(loadMS), big.NewInt(s.Den))
	den := big.NewInt(s.Num)
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	if r.Lsh(r, 1).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if !q.IsInt64() {
		return 0, false
	}
	return q.Int64(), true
}

// cmpRatio compares non-negative a/b against c/d (with b > 0, d > 0) using
// exact 128-bit unsigned multiplication so no intermediate value can overflow.
func cmpRatio(a, b, c, d int64) int {
	hi1, lo1 := bits.Mul64(uint64(a), uint64(d))
	hi2, lo2 := bits.Mul64(uint64(c), uint64(b))
	if hi1 != hi2 {
		if hi1 < hi2 {
			return -1
		}
		return 1
	}
	if lo1 != lo2 {
		if lo1 < lo2 {
			return -1
		}
		return 1
	}
	return 0
}

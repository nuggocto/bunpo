// Package split deals test files out to machines by predicted duration and
// computes the digest that shows two machines made the same split.
package split

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/nuggocto/bunpo/internal/timing"
)

const (
	MaxMachines = 256

	// AlgorithmVersion is part of every digest. Raise it with any change that
	// could alter a split.
	AlgorithmVersion = 1
)

var (
	ErrMachines        = errors.New("invalid machine count")
	ErrInvalidDuration = errors.New("invalid duration")
)

// Plan is the split of one inventory across machines.
type Plan struct {
	Machines int

	// Tests is the input in byte order; Durations[i] is the effective
	// duration of Tests[i].
	Tests     []string
	Durations []int64

	// Shards holds each machine's tests in byte order; Loads their baseline
	// duration totals. Speeds holds the canonical speed factor per machine
	// (all UnitSpeed when unset).
	Shards [][]string
	Loads  []int64
	Speeds []Speed
	rel    []int64

	// Unknown tests had no recorded duration and were given FillMS.
	Unknown int
	FillMS  int64

	// Equal digests mean equal splits.
	Digest [sha256.Size]byte
}

// Split assigns every test in inv to one machine assuming identical machine
// speeds. Durations for tests outside inv are ignored. The same inputs always
// give the same plan.
func Split(inv Inventory, durations map[string]int64, machines int) (Plan, error) {
	return SplitWeighted(inv, durations, machines, nil)
}

// SplitWeighted assigns every test in inv to one machine using per-machine
// positive speed factors relative to a speed-1 reference machine (higher means
// a faster machine). A nil speeds slice behaves identically to Split. Speeds
// are canonicalized as exact decimals; when any speed differs from 1, all
// canonical speeds enter the digest so every machine agrees on both the split
// and the record-time normalization baseline.
func SplitWeighted(inv Inventory, durations map[string]int64, machines int, speeds []Speed) (Plan, error) {
	if machines < 1 || machines > MaxMachines {
		return Plan{}, fmt.Errorf("%w: %d, want 1 to %d", ErrMachines, machines, MaxMachines)
	}

	canonSpeeds, relSpeeds, err := normalizeSpeeds(machines, speeds)
	if err != nil {
		return Plan{}, err
	}

	effective, fill, unknown, err := effectiveDurations(inv.ids, durations)
	if err != nil {
		return Plan{}, err
	}

	owner, loads, counts := deal(effective, machines, relSpeeds)

	shards := make([][]string, machines)
	for m := range shards {
		shards[m] = make([]string, 0, counts[m])
	}

	// The inventory is in byte order, so every shard is too.
	for i, id := range inv.ids {
		shards[owner[i]] = append(shards[owner[i]], id)
	}

	return Plan{
		Machines:  machines,
		Tests:     slices.Clone(inv.ids),
		Durations: effective,
		Shards:    shards,
		Loads:     loads,
		Speeds:    canonSpeeds,
		rel:       relSpeeds,
		Unknown:   unknown,
		FillMS:    fill,
		Digest:    digest(machines, canonSpeeds, inv.ids, effective),
	}, nil
}

// effectiveDurations uses each recorded duration as it is and gives tests
// without one the median of the others, or 0 with no history.
func effectiveDurations(ids []string, durations map[string]int64) ([]int64, int64, int, error) {
	effective := make([]int64, len(ids))
	recorded := make([]bool, len(ids))
	known := make([]int64, 0, min(len(ids), len(durations)))

	for i, id := range ids {
		ms, ok := durations[id]
		if !ok {
			continue
		}

		if ms < 0 || ms > timing.MaxDurationMS {
			return nil, 0, 0, fmt.Errorf("%w: test %q has %d ms, want 0 to %d", ErrInvalidDuration, id, ms, timing.MaxDurationMS)
		}

		effective[i], recorded[i] = ms, true
		known = append(known, ms)
	}

	fill, _ := timing.Median(known)

	unknown := 0
	for i := range effective {
		if !recorded[i] {
			effective[i] = fill
			unknown++
		}
	}

	return effective, fill, unknown, nil
}

// deal gives tests out longest first, each to the machine that finishes
// earliest after taking the test: smallest (load + duration) / speed, then
// smallest (count + 1) / speed (so zero-ms tests spread proportionally to
// speed), then fewest tests, then lowest index. When all speeds are 1 this
// reduces algebraically to least load, then fewest tests, then lowest index.
func deal(effective []int64, machines int, relSpeeds []int64) (owner []int, loads []int64, counts []int) {
	// The inputs are in byte order and the sort is stable, so equal
	// durations go in path order.
	order := make([]int, len(effective))
	for i := range order {
		order[i] = i
	}

	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Compare(effective[b], effective[a])
	})

	owner = make([]int, len(effective))
	loads = make([]int64, machines)
	counts = make([]int, machines)

	for _, t := range order {
		d := effective[t]
		target := 0
		for m := 1; m < machines; m++ {
			if betterWeightedTarget(loads[m]+d, int64(counts[m]), relSpeeds[m], loads[target]+d, int64(counts[target]), relSpeeds[target]) {
				target = m
			}
		}

		owner[t] = target
		loads[target] += d
		counts[target]++
	}

	return owner, loads, counts
}

func betterWeightedTarget(candLoad, candCount, candSpeed, bestLoad, bestCount, bestSpeed int64) bool {
	if c := cmpRatio(candLoad, candSpeed, bestLoad, bestSpeed); c != 0 {
		return c < 0
	}
	if c := cmpRatio(candCount+1, candSpeed, bestCount+1, bestSpeed); c != 0 {
		return c < 0
	}
	return candCount < bestCount
}

// digest hashes "bunpo split <version>\nmachines <n>\n", an optional
// "speeds <s0>,<s1>,...\n" line when any speed differs from 1, then
// "<path>\x00<ms>\n" per test in byte order. Paths hold no NUL or newline,
// so the encoding is unambiguous and default speed-1 splits keep their exact digest.
func digest(machines int, speeds []Speed, ids []string, effective []int64) [sha256.Size]byte {
	h := sha256.New()

	// Writes to a hash never fail.
	_, _ = fmt.Fprintf(h, "bunpo split %d\nmachines %d\n", AlgorithmVersion, machines)
	if !allUnitSpeeds(speeds) {
		_, _ = fmt.Fprintf(h, "speeds %s\n", FormatSpeeds(speeds))
	}

	buf := make([]byte, 0, 128)
	for i, id := range ids {
		buf = append(buf[:0], id...)
		buf = append(buf, 0)
		buf = strconv.AppendInt(buf, effective[i], 10)
		buf = append(buf, '\n')

		_, _ = h.Write(buf)
	}

	return [sha256.Size]byte(h.Sum(nil))
}

func (p Plan) TotalMS() int64 {
	var total int64
	for _, l := range p.Loads {
		total += l
	}

	return total
}

// LargestMS returns the longest single test, or 0 for an empty plan.
func (p Plan) LargestMS() int64 {
	if len(p.Durations) == 0 {
		return 0
	}

	return slices.Max(p.Durations)
}

// DefaultSpeeds reports whether every machine has the default speed factor of 1.
func (p Plan) DefaultSpeeds() bool {
	return allUnitSpeeds(p.Speeds)
}

// Dominant reports whether one test exceeds the fastest machine's proportional
// share of the suite (largest / max(speeds) > total / sum(speeds)), which no
// file-level split can balance.
func (p Plan) Dominant() bool {
	if len(p.rel) == 0 {
		return p.LargestMS()*int64(p.Machines) > p.TotalMS()
	}

	var maxSpeed, sumSpeeds int64
	for _, s := range p.rel {
		if s > maxSpeed {
			maxSpeed = s
		}
		sumSpeeds += s
	}

	return cmpRatio(p.LargestMS(), maxSpeed, p.TotalMS(), sumSpeeds) > 0
}

func (p Plan) EmptyShards() int {
	empty := 0
	for _, s := range p.Shards {
		if len(s) == 0 {
			empty++
		}
	}

	return empty
}

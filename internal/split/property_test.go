package split_test

import (
	"fmt"
	"math/bits"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/nuggocto/bunpo/internal/split"
)

// randomCase builds a small suite with repeated names, missing timings, zeros
// and ties: the inputs most likely to expose an order dependence.
func randomCase(r *rand.Rand) (raw []string, durations map[string]int64, machines int) {
	durations = make(map[string]int64)

	for range r.IntN(60) {
		id := fmt.Sprintf("dir%d/test_%d.py", r.IntN(4), r.IntN(40))
		raw = append(raw, id)

		switch r.IntN(4) {
		case 0:
			// no recorded time

		case 1:
			durations[id] = int64(r.IntN(3))

		default:
			durations[id] = int64(r.IntN(100_000))
		}
	}

	return raw, durations, 1 + r.IntN(12)
}

func splitSeed(t *testing.T, seed uint64, raw []string, durations map[string]int64, machines int) split.Plan {
	t.Helper()

	inv, err := split.NewInventory(raw, split.POSIX)
	if err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}

	p, err := split.Split(inv, durations, machines)
	if err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}

	return p
}

func TestSplitProperties(t *testing.T) {
	for seed := range uint64(2000) {
		r := rand.New(rand.NewPCG(seed, 0))
		raw, durations, machines := randomCase(r)
		p := splitSeed(t, seed, raw, durations, machines)

		// The generator emits canonical names, so the expected set comes from
		// raw and not from the plan.
		want := make(map[string]bool, len(raw))
		for _, id := range raw {
			want[id] = true
		}

		duration := make(map[string]int64, len(p.Tests))
		for i, id := range p.Tests {
			duration[id] = p.Durations[i]

			if recorded, ok := durations[id]; ok && p.Durations[i] != recorded {
				t.Fatalf("seed %d: %q predicted at %d ms; its recorded duration is %d", seed, id, p.Durations[i], recorded)
			}
		}

		assigned := make(map[string]int)
		for m, shard := range p.Shards {
			if !slices.IsSorted(shard) {
				t.Fatalf("seed %d: shard %d is not sorted: %q", seed, m, shard)
			}

			var load int64
			for _, id := range shard {
				assigned[id]++
				load += duration[id]
			}

			if load != p.Loads[m] {
				t.Fatalf("seed %d: shard %d sums to %d but Loads says %d", seed, m, load, p.Loads[m])
			}
		}

		for id := range want {
			if assigned[id] != 1 {
				t.Fatalf("seed %d: %q assigned %d times; want exactly once", seed, id, assigned[id])
			}
		}

		if len(assigned) != len(want) {
			t.Fatalf("seed %d: shards hold %d distinct tests; the input has %d", seed, len(assigned), len(want))
		}

		if wantEmpty := max(0, machines-len(want)); p.EmptyShards() != wantEmpty {
			t.Fatalf("seed %d: %d empty shards for %d tests on %d machines; want %d",
				seed, p.EmptyShards(), len(want), machines, wantEmpty)
		}

		shuffled := slices.Clone(raw)
		r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })

		if again := splitSeed(t, seed, shuffled, durations, machines); !reflect.DeepEqual(p, again) {
			t.Fatalf("seed %d: shuffling the input changed the plan", seed)
		}
	}
}

// TestSplitWithinFourThirdsOfOptimum checks longest-first dealing against an
// exhaustive search for the best split.
func TestSplitWithinFourThirdsOfOptimum(t *testing.T) {
	const (
		maxJobs     = 7
		maxMachines = 4
		maxDuration = 50 // keeps 4 * maxJobs * maxDuration far from overflow
	)

	for seed := range uint64(500) {
		r := rand.New(rand.NewPCG(seed, 1))
		machines := 1 + r.IntN(maxMachines)

		ids := make([]string, 1+r.IntN(maxJobs))
		durations := make(map[string]int64, len(ids))
		for i := range ids {
			ids[i] = fmt.Sprintf("t%d.py", i)
			durations[ids[i]] = int64(r.IntN(maxDuration + 1))
		}

		p := splitSeed(t, seed, ids, durations, machines)
		lpt := slices.Max(p.Loads)
		best := optimalMakespan(p.Durations, machines)

		if best > lpt {
			t.Fatalf("seed %d: exhaustive search found %d, worse than LPT's %d", seed, best, lpt)
		}

		if 3*lpt > 4*best {
			t.Fatalf("seed %d: LPT makespan %d exceeds 4/3 of the optimum %d (durations %v, %d machines)",
				seed, lpt, best, p.Durations, machines)
		}
	}
}

func TestOptimalMakespanRegression(t *testing.T) {
	// The optimum is 6, not the lower bound 4.
	if got := optimalMakespan([]int64{3, 3, 3, 3}, 3); got != 6 {
		t.Fatalf("optimalMakespan = %d; want 6", got)
	}
}

// optimalMakespan tries every assignment. It shares no code with the split,
// so it can judge it.
func optimalMakespan(jobs []int64, machines int) int64 {
	loads := make([]int64, machines)
	best := int64(-1)

	var assign func(i int)
	assign = func(i int) {
		if i == len(jobs) {
			if m := slices.Max(loads); best < 0 || m < best {
				best = m
			}

			return
		}

		for m := range loads {
			loads[m] += jobs[i]
			assign(i + 1)
			loads[m] -= jobs[i]
		}
	}

	assign(0)
	return best
}

func TestSplitWeightedProperties(t *testing.T) {
	for seed := range uint64(1000) {
		r := rand.New(rand.NewPCG(seed, 2))
		raw, durations, machines := randomCase(r)

		speeds := make([]split.Speed, machines)
		for m := range speeds {
			s, err := split.ParseSpeed(fmt.Sprintf("%d", 1+r.IntN(20)))
			if err != nil {
				t.Fatal(err)
			}
			speeds[m] = s
		}

		inv, err := split.NewInventory(raw, split.POSIX)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}

		p, err := split.SplitWeighted(inv, durations, machines, speeds)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}

		want := make(map[string]bool, len(raw))
		for _, id := range raw {
			want[id] = true
		}

		duration := make(map[string]int64, len(p.Tests))
		for i, id := range p.Tests {
			duration[id] = p.Durations[i]
		}

		assigned := make(map[string]int)
		for m, shard := range p.Shards {
			if !slices.IsSorted(shard) {
				t.Fatalf("seed %d: shard %d is not sorted", seed, m)
			}

			var load int64
			for _, id := range shard {
				assigned[id]++
				load += duration[id]
			}
			if load != p.Loads[m] {
				t.Fatalf("seed %d: shard %d sums to %d but Loads says %d", seed, m, load, p.Loads[m])
			}
		}

		if len(assigned) != len(want) {
			t.Fatalf("seed %d: shards hold %d tests; want %d", seed, len(assigned), len(want))
		}
		for id := range want {
			if assigned[id] != 1 {
				t.Fatalf("seed %d: %q assigned %d times; want 1", seed, id, assigned[id])
			}
		}

		// Scaling every speed by a positive factor k preserves shard assignment and loads.
		k := int64(2 + r.IntN(7))
		scaled := make([]split.Speed, machines)
		for m, s := range speeds {
			sc, err := split.ParseSpeed(fmt.Sprintf("%d", s.Num*k))
			if err != nil {
				t.Fatal(err)
			}
			scaled[m] = sc
		}
		pScaled, err := split.SplitWeighted(inv, durations, machines, scaled)
		if err != nil {
			t.Fatalf("seed %d: scaled split failed: %v", seed, err)
		}
		if !slices.EqualFunc(p.Shards, pScaled.Shards, slices.Equal) || !slices.Equal(p.Loads, pScaled.Loads) {
			t.Fatalf("seed %d: scaling speeds by %d changed shards or loads", seed, k)
		}

		// Shuffling input order must not change the plan.
		shuffled := slices.Clone(raw)
		r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		invShuf, err := split.NewInventory(shuffled, split.POSIX)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		pShuf, err := split.SplitWeighted(invShuf, durations, machines, speeds)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if !reflect.DeepEqual(p, pShuf) {
			t.Fatalf("seed %d: shuffling the input changed the weighted plan", seed)
		}
	}
}

// TestSplitWeightedAgainstOptimalOracle checks heterogeneous LPT against an
// independent exhaustive solver minimizing max_m(load[m] / speed[m]).
// For uniform parallel machines (Q || Cmax), LPT's makespan is bounded by 5/3
// of the exact optimum (Friesen 1987; Kovács 2010 tightened it to ~1.58).
func TestSplitWeightedAgainstOptimalOracle(t *testing.T) {
	const (
		maxJobs     = 7
		maxMachines = 4
		maxDuration = 50
		maxSpeed    = 10
	)

	for seed := range uint64(500) {
		r := rand.New(rand.NewPCG(seed, 3))
		machines := 1 + r.IntN(maxMachines)
		speeds := make([]split.Speed, machines)
		rawSpeeds := make([]int64, machines)
		for m := range speeds {
			v := int64(1 + r.IntN(maxSpeed))
			s, err := split.ParseSpeed(fmt.Sprintf("%d", v))
			if err != nil {
				t.Fatal(err)
			}
			speeds[m] = s
			rawSpeeds[m] = v
		}

		ids := make([]string, 1+r.IntN(maxJobs))
		durations := make(map[string]int64, len(ids))
		for i := range ids {
			ids[i] = fmt.Sprintf("t%d.py", i)
			durations[ids[i]] = int64(r.IntN(maxDuration + 1))
		}

		inv, err := split.NewInventory(ids, split.POSIX)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		p, err := split.SplitWeighted(inv, durations, machines, speeds)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}

		lptNum, lptDen := weightedMakespan(p.Loads, rawSpeeds)
		optNum, optDen := optimalWeightedMakespan(p.Durations, rawSpeeds)

		if cmpFrac(optNum, optDen, lptNum, lptDen) > 0 {
			t.Fatalf("seed %d: exhaustive search found %d/%d, worse than LPT %d/%d", seed, optNum, optDen, lptNum, lptDen)
		}

		// 3 * (lptNum/lptDen) <= 5 * (optNum/optDen)
		if cmpFrac(3*lptNum, lptDen, 5*optNum, optDen) > 0 {
			t.Fatalf("seed %d: weighted LPT %d/%d exceeds 5/3 of optimum %d/%d (durations %v, speeds %v)",
				seed, lptNum, lptDen, optNum, optDen, p.Durations, rawSpeeds)
		}
	}
}

func weightedMakespan(loads, speeds []int64) (num, den int64) {
	num, den = loads[0], speeds[0]
	for m := 1; m < len(loads); m++ {
		if cmpFrac(loads[m], speeds[m], num, den) > 0 {
			num, den = loads[m], speeds[m]
		}
	}
	return num, den
}

// optimalWeightedMakespan tries every assignment to find the exact minimum
// max_m(load[m] / speed[m]). It shares no code with split.SplitWeighted.
func optimalWeightedMakespan(jobs, speeds []int64) (bestNum, bestDen int64) {
	loads := make([]int64, len(speeds))
	bestNum = -1

	var assign func(i int)
	assign = func(i int) {
		if i == len(jobs) {
			num, den := weightedMakespan(loads, speeds)
			if bestNum < 0 || cmpFrac(num, den, bestNum, bestDen) < 0 {
				bestNum, bestDen = num, den
			}
			return
		}

		for m := range loads {
			loads[m] += jobs[i]
			assign(i + 1)
			loads[m] -= jobs[i]
		}
	}

	assign(0)
	return bestNum, bestDen
}

func cmpFrac(a, b, c, d int64) int {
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

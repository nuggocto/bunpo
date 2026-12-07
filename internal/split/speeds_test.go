package split_test

import (
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nuggocto/bunpo/internal/split"
	"github.com/nuggocto/bunpo/internal/timing"
)

func mustParseSpeeds(t *testing.T, raw string) []split.Speed {
	t.Helper()

	s, err := split.ParseSpeeds(raw)
	if err != nil {
		t.Fatalf("ParseSpeeds(%q): %v", raw, err)
	}
	return s
}

func mustSplitWeighted(t *testing.T, inv split.Inventory, durations map[string]int64, machines int, speeds []split.Speed) split.Plan {
	t.Helper()

	p, err := split.SplitWeighted(inv, durations, machines, speeds)
	if err != nil {
		t.Fatal(err)
	}

	return p
}

func TestParseSpeeds(t *testing.T) {
	valid := []struct {
		raw  string
		want []split.Speed
	}{
		{"1", []split.Speed{{Num: 1, Den: 1, Text: "1"}}},
		{"1.0, 1.00", []split.Speed{{Num: 1, Den: 1, Text: "1"}, {Num: 1, Den: 1, Text: "1"}}},
		{"1.6,1", []split.Speed{{Num: 8, Den: 5, Text: "1.6"}, {Num: 1, Den: 1, Text: "1"}}},
		{"1.6, 1", []split.Speed{{Num: 8, Den: 5, Text: "1.6"}, {Num: 1, Den: 1, Text: "1"}}},
		{"00.750, 01.50", []split.Speed{{Num: 3, Den: 4, Text: "0.75"}, {Num: 3, Den: 2, Text: "1.5"}}},
		{"375,230", []split.Speed{{Num: 375, Den: 1, Text: "375"}, {Num: 230, Den: 1, Text: "230"}}},
		{"0.000001,1000000", []split.Speed{{Num: 1, Den: 1_000_000, Text: "0.000001"}, {Num: 1_000_000, Den: 1, Text: "1000000"}}},
	}

	for _, tc := range valid {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := split.ParseSpeeds(tc.raw)
			if err != nil {
				t.Fatalf("ParseSpeeds(%q) error = %v", tc.raw, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("ParseSpeeds(%q) = %+v; want %+v", tc.raw, got, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"spaces only", "   "},
		{"leading comma", ",1"},
		{"trailing comma", "1,"},
		{"empty middle", "1,,2"},
		{"zero", "0"},
		{"zero decimal", "0.0,1"},
		{"negative", "-1,1"},
		{"plus sign", "+1,1"},
		{"exponent", "1e2,1"},
		{"bare dot", ".,1"},
		{"leading dot", ".5,1"},
		{"trailing dot", "1.,1"},
		{"two dots", "1.2.3,1"},
		{"internal space", "1 2,1"},
		{"tab", "1,\t2"},
		{"newline", "1,\n2"},
		{"non-digit", "fast,slow"},
		{"too many fractional digits", "1.0000001,1"},
		{"token too long", strings.Repeat("1", 33) + ",1"},
		{"exceeds MaxSpeedValue", "1000001,1"},
		{"exceeds MaxSpeedValue with fraction", "1000000.000001,1"},
		{"too many machines", strings.TrimSuffix(strings.Repeat("1,", split.MaxMachines+1), ",")},
	}

	for _, tc := range invalid {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			got, err := split.ParseSpeeds(tc.raw)
			if !errors.Is(err, split.ErrInvalidSpeeds) {
				t.Fatalf("ParseSpeeds(%q) = (%v, %v); want ErrInvalidSpeeds", tc.raw, got, err)
			}
		})
	}
}

func TestSplitWeighted(t *testing.T) {
	t.Run("2:1 ratio balances equal tests 4 to 2", func(t *testing.T) {
		ids := []string{"a.py", "b.py", "c.py", "d.py", "e.py", "f.py"}
		durs := map[string]int64{"a.py": 10, "b.py": 10, "c.py": 10, "d.py": 10, "e.py": 10, "f.py": 10}
		p := mustSplitWeighted(t, inventory(t, ids...), durs, 2, mustParseSpeeds(t, "2,1"))

		if !slices.Equal(p.Loads, []int64{40, 20}) {
			t.Fatalf("Loads = %v; want [40 20]", p.Loads)
		}
		if len(p.Shards[0]) != 4 || len(p.Shards[1]) != 2 {
			t.Fatalf("shard sizes = %d, %d; want 4, 2", len(p.Shards[0]), len(p.Shards[1]))
		}
		if p.DefaultSpeeds() {
			t.Fatal("DefaultSpeeds() = true; want false")
		}
	})

	t.Run("x64 and ARM64 ratio 1.6:1", func(t *testing.T) {
		ids := make([]string, 13)
		durs := make(map[string]int64, 13)
		for i := range ids {
			ids[i] = string(rune('a'+i)) + ".spec.ts"
			durs[ids[i]] = 10_000
		}
		p := mustSplitWeighted(t, inventory(t, ids...), durs, 2, mustParseSpeeds(t, "1.6,1"))
		if !slices.Equal(p.Loads, []int64{80_000, 50_000}) {
			t.Fatalf("Loads = %v; want [80000 50000]", p.Loads)
		}
		fin0, ok0 := split.PredictedFinishMS(p.Loads[0], p.Speeds[0])
		fin1, ok1 := split.PredictedFinishMS(p.Loads[1], p.Speeds[1])
		if !ok0 || !ok1 || fin0 != 50_000 || fin1 != 50_000 {
			t.Fatalf("PredictedFinishMS = (%d,%t), (%d,%t); want 50000, 50000", fin0, ok0, fin1, ok1)
		}
	})

	t.Run("cold run zero-ms tests follow speed ratio", func(t *testing.T) {
		inv6 := inventory(t, "a.py", "b.py", "c.py", "d.py", "e.py", "f.py")
		p6 := mustSplitWeighted(t, inv6, nil, 2, mustParseSpeeds(t, "2,1"))
		if len(p6.Shards[0]) != 4 || len(p6.Shards[1]) != 2 {
			t.Fatalf("6 tests on 2:1 -> sizes %d, %d; want 4, 2", len(p6.Shards[0]), len(p6.Shards[1]))
		}

		// Two zero-ms tests on 2:1 tie on (count+1)/speed (2/2 == 1/1), so the
		// idle machine takes the second test instead of sitting empty.
		inv2 := inventory(t, "a.py", "b.py")
		p2 := mustSplitWeighted(t, inv2, nil, 2, mustParseSpeeds(t, "2,1"))
		if len(p2.Shards[0]) != 1 || len(p2.Shards[1]) != 1 {
			t.Fatalf("2 tests on 2:1 -> sizes %d, %d; want 1, 1", len(p2.Shards[0]), len(p2.Shards[1]))
		}

		// Two zero-ms tests on 3:1 finish faster both on machine 0 (2/3 < 1/1).
		p3 := mustSplitWeighted(t, inv2, nil, 2, mustParseSpeeds(t, "3,1"))
		if len(p3.Shards[0]) != 2 || len(p3.Shards[1]) != 0 {
			t.Fatalf("2 tests on 3:1 -> sizes %d, %d; want 2, 0", len(p3.Shards[0]), len(p3.Shards[1]))
		}
	})

	t.Run("unit speeds match unweighted Split and digest", func(t *testing.T) {
		inv := inventory(t, "a.py", "b.py", "c.py", "d.py")
		durs := map[string]int64{"a.py": 9, "b.py": 7, "c.py": 6, "d.py": 5}
		base := mustSplit(t, inv, durs, 2)
		unit := mustSplitWeighted(t, inv, durs, 2, mustParseSpeeds(t, "1.0,1"))

		if !slices.EqualFunc(unit.Shards, base.Shards, slices.Equal) {
			t.Fatalf("Shards = %v; want %v", unit.Shards, base.Shards)
		}
		if unit.Digest != base.Digest {
			t.Fatalf("unit speeds changed digest: %x != %x", unit.Digest, base.Digest)
		}
		if !unit.DefaultSpeeds() {
			t.Fatal("DefaultSpeeds() = false; want true")
		}
	})

	t.Run("scaled speeds keep same shards but distinct digest for record baseline", func(t *testing.T) {
		inv := inventory(t, "a.py", "b.py", "c.py", "d.py", "e.py")
		durs := map[string]int64{"a.py": 90, "b.py": 70, "c.py": 60, "d.py": 50, "e.py": 40}
		p1 := mustSplitWeighted(t, inv, durs, 2, mustParseSpeeds(t, "1.5,1"))
		p2 := mustSplitWeighted(t, inv, durs, 2, mustParseSpeeds(t, "3,2"))

		if !slices.EqualFunc(p1.Shards, p2.Shards, slices.Equal) {
			t.Fatalf("proportional ratios gave different shards:\n  p1=%v\n  p2=%v", p1.Shards, p2.Shards)
		}
		if p1.Digest == p2.Digest {
			t.Fatal("different absolute baselines (1.5,1 vs 3,2) produced identical digest")
		}
	})

	t.Run("dominant accounts for fastest machine speed", func(t *testing.T) {
		inv := inventory(t, "big.py", "a.py", "b.py", "c.py")
		notDom := mustSplitWeighted(t, inv, map[string]int64{"big.py": 25, "a.py": 5, "b.py": 5, "c.py": 5}, 2, mustParseSpeeds(t, "3,1"))
		if notDom.Dominant() {
			t.Fatal("Dominant() = true for 25/3 <= 40/4; want false")
		}

		dom := mustSplitWeighted(t, inv, map[string]int64{"big.py": 31, "a.py": 3, "b.py": 3, "c.py": 3}, 2, mustParseSpeeds(t, "3,1"))
		if !dom.Dominant() {
			t.Fatal("Dominant() = false for 31/3 > 40/4; want true")
		}
	})

	t.Run("no overflow at MaxDurationMS and extreme speed ratio", func(t *testing.T) {
		inv := inventory(t, "a.py", "b.py", "c.py", "d.py")
		durs := map[string]int64{
			"a.py": timing.MaxDurationMS,
			"b.py": timing.MaxDurationMS,
			"c.py": timing.MaxDurationMS,
			"d.py": timing.MaxDurationMS,
		}
		p := mustSplitWeighted(t, inv, durs, 2, mustParseSpeeds(t, "1000000,0.000001"))
		if len(p.Shards[0]) != 4 || len(p.Shards[1]) != 0 {
			t.Fatalf("extreme ratio -> shards %v; want all 4 on machine 0", p.Shards)
		}
		if p.Dominant() {
			t.Fatal("Dominant() = true for 4 equal max-duration tests; want false")
		}
	})
}

func TestSplitWeightedRejects(t *testing.T) {
	inv := inventory(t, "a.py")

	cases := []struct {
		name     string
		machines int
		speeds   []split.Speed
	}{
		{"wrong length", 2, []split.Speed{split.UnitSpeed}},
		{"empty non-nil slice", 1, []split.Speed{}},
		{"invalid text", 1, []split.Speed{{Text: "0"}}},
		{"inconsistent rational", 1, []split.Speed{{Num: 2, Den: 1, Text: "1"}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := split.SplitWeighted(inv, nil, tc.machines, tc.speeds); !errors.Is(err, split.ErrInvalidSpeeds) {
				t.Fatalf("error = %v; want ErrInvalidSpeeds", err)
			}
		})
	}
}

func TestWeightedDigestEncoding(t *testing.T) {
	inv := inventory(t, "b.py", "a.py")
	durs := map[string]int64{"a.py": 10, "b.py": 0}

	p := mustSplitWeighted(t, inv, durs, 2, mustParseSpeeds(t, "1.50, 1.0"))
	want := sha256.Sum256([]byte("bunpo split 1\nmachines 2\nspeeds 1.5,1\na.py\x0010\nb.py\x000\n"))
	if p.Digest != want {
		t.Fatalf("Digest = %x; want %x", p.Digest, want)
	}

	reversed := mustSplitWeighted(t, inv, durs, 2, mustParseSpeeds(t, "1,1.5"))
	if reversed.Digest == p.Digest {
		t.Fatal("reversed speeds produced the same digest")
	}

	unit := mustSplitWeighted(t, inv, durs, 2, mustParseSpeeds(t, "1.0,1"))
	wantUnit := sha256.Sum256([]byte("bunpo split 1\nmachines 2\na.py\x0010\nb.py\x000\n"))
	if unit.Digest != wantUnit {
		t.Fatalf("unit Digest = %x; want %x", unit.Digest, wantUnit)
	}

	uniformTwo := mustSplitWeighted(t, inv, durs, 2, mustParseSpeeds(t, "2,2"))
	wantTwo := sha256.Sum256([]byte("bunpo split 1\nmachines 2\nspeeds 2,2\na.py\x0010\nb.py\x000\n"))
	if uniformTwo.Digest != wantTwo {
		t.Fatalf("2,2 Digest = %x; want %x", uniformTwo.Digest, wantTwo)
	}
}

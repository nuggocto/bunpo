package ci_test

import (
	"strings"
	"testing"

	"github.com/nuggocto/bunpo/internal/ci"
)

const testMaxMachines = 256

func mapEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDetectProviders(t *testing.T) {
	tests := []struct {
		name           string
		vars           map[string]string
		wantRecognized ci.Provider
		wantShard      bool
		wantProvider   ci.Provider
		wantIndex      int
		wantIndexRaw   string
		wantIndexVar   string
		wantTotal      int
		wantTotalVar   string
	}{
		{
			name: "empty environment",
			vars: nil,
		},
		{
			name: "GitLab CI parallel job converts 1-based index to 0-based",
			vars: map[string]string{
				"GITLAB_CI":     "true",
				"CI_NODE_INDEX": "2",
				"CI_NODE_TOTAL": "3",
			},
			wantRecognized: ci.ProviderGitLab,
			wantShard:      true,
			wantProvider:   ci.ProviderGitLab,
			wantIndex:      1,
			wantIndexRaw:   "2",
			wantIndexVar:   "CI_NODE_INDEX",
			wantTotal:      3,
			wantTotalVar:   "CI_NODE_TOTAL",
		},
		{
			name: "GitLab CI without parallel is recognized but has no shard",
			vars: map[string]string{
				"GITLAB_CI":     "true",
				"CI_NODE_TOTAL": "1",
			},
			wantRecognized: ci.ProviderGitLab,
			wantShard:      false,
		},
		{
			name: "GitLab vars ignored without GITLAB_CI=true marker",
			vars: map[string]string{
				"CI_NODE_INDEX": "1",
				"CI_NODE_TOTAL": "4",
			},
			wantRecognized: ci.ProviderNone,
			wantShard:      false,
		},
		{
			name: "Buildkite parallel step",
			vars: map[string]string{
				"BUILDKITE":                    "true",
				"BUILDKITE_PARALLEL_JOB":       "0",
				"BUILDKITE_PARALLEL_JOB_COUNT": "4",
			},
			wantRecognized: ci.ProviderBuildkite,
			wantShard:      true,
			wantProvider:   ci.ProviderBuildkite,
			wantIndex:      0,
			wantIndexRaw:   "0",
			wantIndexVar:   "BUILDKITE_PARALLEL_JOB",
			wantTotal:      4,
			wantTotalVar:   "BUILDKITE_PARALLEL_JOB_COUNT",
		},
		{
			name: "Buildkite without parallelism is recognized with no shard",
			vars: map[string]string{
				"BUILDKITE": "true",
			},
			wantRecognized: ci.ProviderBuildkite,
			wantShard:      false,
		},
		{
			name: "CircleCI parallel job",
			vars: map[string]string{
				"CIRCLECI":          "true",
				"CIRCLE_NODE_INDEX": "3",
				"CIRCLE_NODE_TOTAL": "4",
			},
			wantRecognized: ci.ProviderCircleCI,
			wantShard:      true,
			wantProvider:   ci.ProviderCircleCI,
			wantIndex:      3,
			wantIndexRaw:   "3",
			wantIndexVar:   "CIRCLE_NODE_INDEX",
			wantTotal:      4,
			wantTotalVar:   "CIRCLE_NODE_TOTAL",
		},
		{
			name:           "GitHub Actions recognition-only",
			vars:           map[string]string{"GITHUB_ACTIONS": "true"},
			wantRecognized: ci.ProviderGitHub,
		},
		{
			name:           "Forgejo Actions recognition-only",
			vars:           map[string]string{"FORGEJO_ACTIONS": "true"},
			wantRecognized: ci.ProviderForgejo,
		},
		{
			name:           "Woodpecker CI recognition-only",
			vars:           map[string]string{"CI": "woodpecker"},
			wantRecognized: ci.ProviderWoodpecker,
		},
		{
			name:           "Jenkins recognition-only",
			vars:           map[string]string{"JENKINS_URL": "https://ci.example.com/"},
			wantRecognized: ci.ProviderJenkins,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := ci.Detect(mapEnv(tc.vars), testMaxMachines)
			if env.Recognized != tc.wantRecognized {
				t.Fatalf("Recognized = %q; want %q", env.Recognized, tc.wantRecognized)
			}

			shard, ok, err := env.ProviderShard()
			if err != nil {
				t.Fatalf("ProviderShard() err = %v", err)
			}
			if ok != tc.wantShard {
				t.Fatalf("ProviderShard() ok = %t; want %t", ok, tc.wantShard)
			}
			if !ok {
				return
			}

			if shard.Provider != tc.wantProvider ||
				shard.Index.Value != tc.wantIndex ||
				shard.Index.Raw != tc.wantIndexRaw ||
				shard.Index.Name != tc.wantIndexVar ||
				shard.Total.Value != tc.wantTotal ||
				shard.Total.Name != tc.wantTotalVar {
				t.Fatalf("shard = %+v; want provider=%q idx=%d(%q via %s) tot=%d(via %s)",
					shard, tc.wantProvider, tc.wantIndex, tc.wantIndexRaw, tc.wantIndexVar, tc.wantTotal, tc.wantTotalVar)
			}
		})
	}
}

func TestDetectProviderErrors(t *testing.T) {
	tests := []struct {
		name     string
		vars     map[string]string
		wantSubs []string
	}{
		{
			name: "GitLab CI_NODE_INDEX=0 reports raw value out of range",
			vars: map[string]string{
				"GITLAB_CI":     "true",
				"CI_NODE_INDEX": "0",
				"CI_NODE_TOTAL": "3",
			},
			wantSubs: []string{"GitLab CI", "CI_NODE_INDEX=0 must be from 1 to 3"},
		},
		{
			name: "GitLab CI_NODE_INDEX past total reports raw value out of range",
			vars: map[string]string{
				"GITLAB_CI":     "true",
				"CI_NODE_INDEX": "4",
				"CI_NODE_TOTAL": "3",
			},
			wantSubs: []string{"GitLab CI", "CI_NODE_INDEX=4 must be from 1 to 3"},
		},
		{
			name: "GitLab CI_NODE_INDEX without CI_NODE_TOTAL",
			vars: map[string]string{
				"GITLAB_CI":     "true",
				"CI_NODE_INDEX": "1",
			},
			wantSubs: []string{"GitLab CI", `CI_NODE_INDEX="1"`, "CI_NODE_TOTAL"},
		},
		{
			name: "Buildkite half-set index only",
			vars: map[string]string{
				"BUILDKITE":              "true",
				"BUILDKITE_PARALLEL_JOB": "0",
			},
			wantSubs: []string{"Buildkite", "BUILDKITE_PARALLEL_JOB", "BUILDKITE_PARALLEL_JOB_COUNT"},
		},
		{
			name: "Buildkite half-set total only",
			vars: map[string]string{
				"BUILDKITE":                    "true",
				"BUILDKITE_PARALLEL_JOB_COUNT": "4",
			},
			wantSubs: []string{"Buildkite", "BUILDKITE_PARALLEL_JOB_COUNT", "BUILDKITE_PARALLEL_JOB"},
		},
		{
			name: "CircleCI half-set index only",
			vars: map[string]string{
				"CIRCLECI":          "true",
				"CIRCLE_NODE_INDEX": "0",
			},
			wantSubs: []string{"CircleCI", "CIRCLE_NODE_INDEX", "CIRCLE_NODE_TOTAL"},
		},
		{
			name: "CircleCI half-set total only",
			vars: map[string]string{
				"CIRCLECI":          "true",
				"CIRCLE_NODE_TOTAL": "4",
			},
			wantSubs: []string{"CircleCI", "CIRCLE_NODE_TOTAL", "CIRCLE_NODE_INDEX"},
		},
		{
			name: "CircleCI index equals total",
			vars: map[string]string{
				"CIRCLECI":          "true",
				"CIRCLE_NODE_INDEX": "4",
				"CIRCLE_NODE_TOTAL": "4",
			},
			wantSubs: []string{"CircleCI", "CIRCLE_NODE_INDEX=4 must be from 0 to 3"},
		},
		{
			name: "Buildkite total over maxMachines",
			vars: map[string]string{
				"BUILDKITE":                    "true",
				"BUILDKITE_PARALLEL_JOB":       "0",
				"BUILDKITE_PARALLEL_JOB_COUNT": "257",
			},
			wantSubs: []string{"Buildkite", "BUILDKITE_PARALLEL_JOB_COUNT=257 must be from 1 to 256"},
		},
		{
			name: "leading zero rejected as bad syntax",
			vars: map[string]string{
				"CIRCLECI":          "true",
				"CIRCLE_NODE_INDEX": "01",
				"CIRCLE_NODE_TOTAL": "4",
			},
			wantSubs: []string{"CircleCI", `CIRCLE_NODE_INDEX="01" is not a whole number`},
		},
		{
			name: "plus sign rejected as bad syntax",
			vars: map[string]string{
				"CIRCLECI":          "true",
				"CIRCLE_NODE_INDEX": "+1",
				"CIRCLE_NODE_TOTAL": "4",
			},
			wantSubs: []string{"CircleCI", `CIRCLE_NODE_INDEX="+1" is not a whole number`},
		},
		{
			name: "whitespace rejected as bad syntax",
			vars: map[string]string{
				"GITLAB_CI":     "true",
				"CI_NODE_INDEX": " 1",
				"CI_NODE_TOTAL": "4",
			},
			wantSubs: []string{"GitLab CI", `CI_NODE_INDEX=" 1" is not a whole number`},
		},
		{
			name: "two value-providing providers at once",
			vars: map[string]string{
				"GITLAB_CI":         "true",
				"CI_NODE_INDEX":     "1",
				"CI_NODE_TOTAL":     "4",
				"CIRCLECI":          "true",
				"CIRCLE_NODE_INDEX": "0",
				"CIRCLE_NODE_TOTAL": "4",
			},
			wantSubs: []string{"GitLab CI", "CircleCI"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := ci.Detect(mapEnv(tc.vars), testMaxMachines)
			_, _, err := env.ProviderShard()
			if err == nil {
				t.Fatalf("ProviderShard() = nil; want error mentioning %v", tc.wantSubs)
			}

			for _, sub := range tc.wantSubs {
				if !strings.Contains(err.Error(), sub) {
					t.Fatalf("error %q missing %q", err.Error(), sub)
				}
			}
		})
	}
}

func TestDetectBunpoVars(t *testing.T) {
	t.Run("valid values and empty treated as unset", func(t *testing.T) {
		env := ci.Detect(mapEnv(map[string]string{
			"BUNPO_INDEX": "0",
			"BUNPO_TOTAL": "",
		}), testMaxMachines)
		if !env.BunpoIndex.Set || env.BunpoIndex.Err != nil || env.BunpoIndex.Value != 0 {
			t.Fatalf("BunpoIndex = %+v; want Set=true Value=0", env.BunpoIndex)
		}
		if env.BunpoTotal.Set || env.BunpoTotal.Err != nil {
			t.Fatalf("BunpoTotal = %+v; want unset", env.BunpoTotal)
		}
	})

	badSyntax := []string{"-1", "+1", "01", " 2", "2 ", "abc"}
	for _, raw := range badSyntax {
		t.Run("bad syntax BUNPO_INDEX="+raw, func(t *testing.T) {
			env := ci.Detect(mapEnv(map[string]string{"BUNPO_INDEX": raw}), testMaxMachines)
			if !env.BunpoIndex.Set || env.BunpoIndex.Err == nil {
				t.Fatalf("BunpoIndex(%q) = %+v; want error", raw, env.BunpoIndex)
			}
			want := `BUNPO_INDEX="` + raw + `" is not a whole number`
			if env.BunpoIndex.Err.Error() != want {
				t.Fatalf("error = %q; want %q", env.BunpoIndex.Err, want)
			}
		})

		t.Run("bad syntax BUNPO_TOTAL="+raw, func(t *testing.T) {
			env := ci.Detect(mapEnv(map[string]string{"BUNPO_TOTAL": raw}), testMaxMachines)
			if !env.BunpoTotal.Set || env.BunpoTotal.Err == nil {
				t.Fatalf("BunpoTotal(%q) = %+v; want error", raw, env.BunpoTotal)
			}
			want := `BUNPO_TOTAL="` + raw + `" is not a whole number`
			if env.BunpoTotal.Err.Error() != want {
				t.Fatalf("error = %q; want %q", env.BunpoTotal.Err, want)
			}
		})
	}

	for _, raw := range []string{"256", "99999999999999999999999"} {
		t.Run("out of range BUNPO_INDEX="+raw, func(t *testing.T) {
			env := ci.Detect(mapEnv(map[string]string{"BUNPO_INDEX": raw}), testMaxMachines)
			if !env.BunpoIndex.Set || env.BunpoIndex.Err == nil {
				t.Fatalf("BunpoIndex(%q) = %+v; want error", raw, env.BunpoIndex)
			}
			want := "BUNPO_INDEX=" + raw + " must be from 0 to 255"
			if env.BunpoIndex.Err.Error() != want {
				t.Fatalf("error = %q; want %q", env.BunpoIndex.Err, want)
			}
		})
	}

	for _, raw := range []string{"0", "257", "99999999999999999999999"} {
		t.Run("out of range BUNPO_TOTAL="+raw, func(t *testing.T) {
			env := ci.Detect(mapEnv(map[string]string{"BUNPO_TOTAL": raw}), testMaxMachines)
			if !env.BunpoTotal.Set || env.BunpoTotal.Err == nil {
				t.Fatalf("BunpoTotal(%q) = %+v; want error", raw, env.BunpoTotal)
			}
			want := "BUNPO_TOTAL=" + raw + " must be from 1 to 256"
			if env.BunpoTotal.Err.Error() != want {
				t.Fatalf("error = %q; want %q", env.BunpoTotal.Err, want)
			}
		})
	}
}

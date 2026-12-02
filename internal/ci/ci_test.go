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
			name:           "Forgejo Actions with GitHub compat vars recognizes Forgejo",
			vars:           map[string]string{"FORGEJO_ACTIONS": "true", "GITHUB_ACTIONS": "true"},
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

func TestDetectRunIDProviders(t *testing.T) {
	tests := []struct {
		name         string
		vars         map[string]string
		wantOK       bool
		wantProvider ci.Provider
		wantVar      string
		wantRaw      string
	}{
		{
			name:   "empty environment",
			vars:   nil,
			wantOK: false,
		},
		{
			name:         "GitHub Actions uses GITHUB_RUN_ID",
			vars:         map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "987654321"},
			wantOK:       true,
			wantProvider: ci.ProviderGitHub,
			wantVar:      "GITHUB_RUN_ID",
			wantRaw:      "987654321",
		},
		{
			name:         "Forgejo Actions uses FORGEJO_RUN_ID even when GITHUB_* are also set",
			vars:         map[string]string{"FORGEJO_ACTIONS": "true", "GITHUB_ACTIONS": "true", "FORGEJO_RUN_ID": "fg-42", "GITHUB_RUN_ID": "gh-42"},
			wantOK:       true,
			wantProvider: ci.ProviderForgejo,
			wantVar:      "FORGEJO_RUN_ID",
			wantRaw:      "fg-42",
		},
		{
			name:         "Forgejo Actions falls back to GITHUB_RUN_ID when FORGEJO_RUN_ID is unset",
			vars:         map[string]string{"FORGEJO_ACTIONS": "true", "GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "gh-99"},
			wantOK:       true,
			wantProvider: ci.ProviderForgejo,
			wantVar:      "GITHUB_RUN_ID",
			wantRaw:      "gh-99",
		},
		{
			name:         "GitLab CI uses CI_PIPELINE_ID",
			vars:         map[string]string{"GITLAB_CI": "true", "CI_PIPELINE_ID": "55512"},
			wantOK:       true,
			wantProvider: ci.ProviderGitLab,
			wantVar:      "CI_PIPELINE_ID",
			wantRaw:      "55512",
		},
		{
			name:         "Buildkite uses BUILDKITE_BUILD_ID",
			vars:         map[string]string{"BUILDKITE": "true", "BUILDKITE_BUILD_ID": "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"},
			wantOK:       true,
			wantProvider: ci.ProviderBuildkite,
			wantVar:      "BUILDKITE_BUILD_ID",
			wantRaw:      "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b",
		},
		{
			name:         "CircleCI uses CIRCLE_WORKFLOW_ID",
			vars:         map[string]string{"CIRCLECI": "true", "CIRCLE_WORKFLOW_ID": "f47ac10b-58cc-4372-a567-0e02b2c3d479"},
			wantOK:       true,
			wantProvider: ci.ProviderCircleCI,
			wantVar:      "CIRCLE_WORKFLOW_ID",
			wantRaw:      "f47ac10b-58cc-4372-a567-0e02b2c3d479",
		},
		{
			name:         "Woodpecker CI uses CI_PIPELINE_NUMBER",
			vars:         map[string]string{"CI": "woodpecker", "CI_PIPELINE_NUMBER": "17"},
			wantOK:       true,
			wantProvider: ci.ProviderWoodpecker,
			wantVar:      "CI_PIPELINE_NUMBER",
			wantRaw:      "17",
		},
		{
			name:         "Jenkins uses BUILD_TAG and allows spaces",
			vars:         map[string]string{"JENKINS_URL": "https://ci.example.com/", "BUILD_TAG": "jenkins-my team app-main-42"},
			wantOK:       true,
			wantProvider: ci.ProviderJenkins,
			wantVar:      "BUILD_TAG",
			wantRaw:      "jenkins-my team app-main-42",
		},
		{
			name:   "provider marker without run ID var returns unset",
			vars:   map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": ""},
			wantOK: false,
		},
		{
			name:   "run ID var ignored without provider marker",
			vars:   map[string]string{"GITHUB_RUN_ID": "123"},
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := ci.Detect(mapEnv(tc.vars), testMaxMachines)
			got, ok, err := env.ProviderRunID()
			if err != nil {
				t.Fatalf("ProviderRunID() err = %v", err)
			}
			if ok != tc.wantOK {
				t.Fatalf("ProviderRunID() ok = %t; want %t (%+v)", ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if got.Provider != tc.wantProvider || got.Var.Name != tc.wantVar || got.Var.Raw != tc.wantRaw {
				t.Fatalf("ProviderRunID() = %+v; want provider=%q var=%q raw=%q", got, tc.wantProvider, tc.wantVar, tc.wantRaw)
			}
		})
	}
}

func TestDetectRunIDErrorsAndValidation(t *testing.T) {
	t.Run("BUNPO_RUN_ID empty is unset", func(t *testing.T) {
		env := ci.Detect(mapEnv(map[string]string{"BUNPO_RUN_ID": ""}), testMaxMachines)
		if env.BunpoRunID.Set || env.BunpoRunID.Err != nil {
			t.Fatalf("BunpoRunID = %+v; want unset", env.BunpoRunID)
		}
	})

	t.Run("multiple providers supplying run IDs fail naming both", func(t *testing.T) {
		env := ci.Detect(mapEnv(map[string]string{
			"GITHUB_ACTIONS": "true",
			"GITHUB_RUN_ID":  "123",
			"GITLAB_CI":      "true",
			"CI_PIPELINE_ID": "456",
		}), testMaxMachines)
		_, _, err := env.ProviderRunID()
		if err == nil {
			t.Fatal("ProviderRunID() = nil; want conflict error")
		}
		for _, sub := range []string{"GitLab CI", "GitHub Actions", "BUNPO_RUN_ID"} {
			if !strings.Contains(err.Error(), sub) {
				t.Fatalf("error %q missing %q", err, sub)
			}
		}
	})

	t.Run("invalid provider run ID names provider and variable", func(t *testing.T) {
		env := ci.Detect(mapEnv(map[string]string{
			"JENKINS_URL": "https://ci.example.com/",
			"BUILD_TAG":   "bad\ntag",
		}), testMaxMachines)
		_, _, err := env.ProviderRunID()
		if err == nil {
			t.Fatal("ProviderRunID() = nil; want error")
		}
		for _, sub := range []string{"Jenkins", "BUILD_TAG", "control"} {
			if !strings.Contains(err.Error(), sub) {
				t.Fatalf("error %q missing %q", err, sub)
			}
		}
	})

	bad := []struct {
		name    string
		raw     string
		wantSub string
	}{
		{"empty", "", "empty"},
		{"whitespace only", "   \t", "control"},
		{"spaces only", "   ", "whitespace"},
		{"over 256 bytes", strings.Repeat("a", ci.MaxRunIDBytes+1), "256 byte limit"},
		{"invalid UTF-8", "bad\xffid", "UTF-8"},
		{"ASCII NUL", "a\x00b", "control"},
		{"ASCII newline", "a\nb", "control"},
		{"ASCII DEL", "a\x7fb", "control"},
		{"C1 CSI control", "a\u009bb", "control"},
	}

	for _, tc := range bad {
		t.Run("ValidateRunID/"+tc.name, func(t *testing.T) {
			err := ci.ValidateRunID(tc.raw)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("ValidateRunID(%q) = %v; want error mentioning %q", tc.raw, err, tc.wantSub)
			}
		})
	}

	// Exactly 256 bytes and multi-byte UTF-8 with spaces are valid.
	for _, good := range []string{
		strings.Repeat("x", ci.MaxRunIDBytes),
		"jenkins-日本語 build-42",
	} {
		if err := ci.ValidateRunID(good); err != nil {
			t.Fatalf("ValidateRunID(%q) = %v; want nil", good, err)
		}
	}
}

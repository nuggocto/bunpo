package ci_test

import (
	"strings"
	"testing"

	"github.com/nuggocto/bunpo/internal/ci"
	"github.com/nuggocto/bunpo/internal/timing"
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
		{name: "empty environment"},
		{
			name:           "GitLab CI parallel job converts 1-based index to 0-based",
			vars:           map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "2", "CI_NODE_TOTAL": "3"},
			wantRecognized: ci.ProviderGitLab, wantShard: true, wantProvider: ci.ProviderGitLab,
			wantIndex: 1, wantIndexRaw: "2", wantIndexVar: "CI_NODE_INDEX", wantTotal: 3, wantTotalVar: "CI_NODE_TOTAL",
		},
		{
			name:           "GitLab CI without parallel is recognized with no shard",
			vars:           map[string]string{"GITLAB_CI": "true", "CI_NODE_TOTAL": "1"},
			wantRecognized: ci.ProviderGitLab,
		},
		{
			name: "GitLab vars ignored without GITLAB_CI=true marker",
			vars: map[string]string{"CI_NODE_INDEX": "1", "CI_NODE_TOTAL": "4"},
		},
		{
			name:           "Buildkite parallel step",
			vars:           map[string]string{"BUILDKITE": "true", "BUILDKITE_PARALLEL_JOB": "0", "BUILDKITE_PARALLEL_JOB_COUNT": "4"},
			wantRecognized: ci.ProviderBuildkite, wantShard: true, wantProvider: ci.ProviderBuildkite,
			wantIndex: 0, wantIndexRaw: "0", wantIndexVar: "BUILDKITE_PARALLEL_JOB", wantTotal: 4, wantTotalVar: "BUILDKITE_PARALLEL_JOB_COUNT",
		},
		{
			name:           "Buildkite without parallelism is recognized with no shard",
			vars:           map[string]string{"BUILDKITE": "true"},
			wantRecognized: ci.ProviderBuildkite,
		},
		{
			name:           "CircleCI parallel job",
			vars:           map[string]string{"CIRCLECI": "true", "CIRCLE_NODE_INDEX": "3", "CIRCLE_NODE_TOTAL": "4"},
			wantRecognized: ci.ProviderCircleCI, wantShard: true, wantProvider: ci.ProviderCircleCI,
			wantIndex: 3, wantIndexRaw: "3", wantIndexVar: "CIRCLE_NODE_INDEX", wantTotal: 4, wantTotalVar: "CIRCLE_NODE_TOTAL",
		},
		{name: "GitHub Actions", vars: map[string]string{"GITHUB_ACTIONS": "true"}, wantRecognized: ci.ProviderGitHub},
		{name: "Forgejo Actions", vars: map[string]string{"FORGEJO_ACTIONS": "true"}, wantRecognized: ci.ProviderForgejo},
		{name: "Forgejo Actions with GitHub compat vars", vars: map[string]string{"FORGEJO_ACTIONS": "true", "GITHUB_ACTIONS": "true"}, wantRecognized: ci.ProviderForgejo},
		{name: "Gitea Actions", vars: map[string]string{"GITEA_ACTIONS": "true"}, wantRecognized: ci.ProviderGitea},
		{name: "Gitea Actions with GitHub compat vars", vars: map[string]string{"GITEA_ACTIONS": "true", "GITHUB_ACTIONS": "true"}, wantRecognized: ci.ProviderGitea},
		{name: "Woodpecker CI", vars: map[string]string{"CI": "woodpecker"}, wantRecognized: ci.ProviderWoodpecker},
		{name: "Jenkins", vars: map[string]string{"JENKINS_URL": "https://ci.example.com/"}, wantRecognized: ci.ProviderJenkins},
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
			name:     "GitLab 1-based index below 1",
			vars:     map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "0", "CI_NODE_TOTAL": "3"},
			wantSubs: []string{"GitLab CI", "CI_NODE_INDEX=0 must be from 1 to 3"},
		},
		{
			name:     "GitLab 1-based index past total",
			vars:     map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "4", "CI_NODE_TOTAL": "3"},
			wantSubs: []string{"GitLab CI", "CI_NODE_INDEX=4 must be from 1 to 3"},
		},
		{
			name:     "half-set index without total",
			vars:     map[string]string{"GITLAB_CI": "true", "CI_NODE_INDEX": "1"},
			wantSubs: []string{"GitLab CI", `CI_NODE_INDEX="1"`, "CI_NODE_TOTAL"},
		},
		{
			name:     "half-set total without index",
			vars:     map[string]string{"BUILDKITE": "true", "BUILDKITE_PARALLEL_JOB_COUNT": "4"},
			wantSubs: []string{"Buildkite", "BUILDKITE_PARALLEL_JOB_COUNT", "BUILDKITE_PARALLEL_JOB"},
		},
		{
			name:     "0-based index equals total",
			vars:     map[string]string{"CIRCLECI": "true", "CIRCLE_NODE_INDEX": "4", "CIRCLE_NODE_TOTAL": "4"},
			wantSubs: []string{"CircleCI", "CIRCLE_NODE_INDEX=4 must be from 0 to 3"},
		},
		{
			name:     "provider total over maxMachines",
			vars:     map[string]string{"BUILDKITE": "true", "BUILDKITE_PARALLEL_JOB": "0", "BUILDKITE_PARALLEL_JOB_COUNT": "257"},
			wantSubs: []string{"Buildkite", "BUILDKITE_PARALLEL_JOB_COUNT=257 must be from 1 to 256"},
		},
		{
			name:     "provider bad syntax wraps parser error",
			vars:     map[string]string{"CIRCLECI": "true", "CIRCLE_NODE_INDEX": "01", "CIRCLE_NODE_TOTAL": "4"},
			wantSubs: []string{"CircleCI", `CIRCLE_NODE_INDEX="01" is not a whole number`},
		},
		{
			name: "two value-providing providers at once",
			vars: map[string]string{
				"GITLAB_CI": "true", "CI_NODE_INDEX": "1", "CI_NODE_TOTAL": "4",
				"CIRCLECI": "true", "CIRCLE_NODE_INDEX": "0", "CIRCLE_NODE_TOTAL": "4",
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
	t.Run("valid value and empty treated as unset", func(t *testing.T) {
		env := ci.Detect(mapEnv(map[string]string{"BUNPO_INDEX": "0", "BUNPO_TOTAL": ""}), testMaxMachines)
		if !env.BunpoIndex.Set || env.BunpoIndex.Err != nil || env.BunpoIndex.Value != 0 {
			t.Fatalf("BunpoIndex = %+v; want Set=true Value=0", env.BunpoIndex)
		}
		if env.BunpoTotal.Set || env.BunpoTotal.Err != nil {
			t.Fatalf("BunpoTotal = %+v; want unset", env.BunpoTotal)
		}
	})

	tests := []struct {
		key  string
		raw  string
		want string
	}{
		{"BUNPO_INDEX", "-1", `BUNPO_INDEX="-1" is not a whole number`},
		{"BUNPO_INDEX", "01", `BUNPO_INDEX="01" is not a whole number`},
		{"BUNPO_INDEX", " 2", `BUNPO_INDEX=" 2" is not a whole number`},
		{"BUNPO_INDEX", "abc", `BUNPO_INDEX="abc" is not a whole number`},
		{"BUNPO_TOTAL", "01", `BUNPO_TOTAL="01" is not a whole number`},
		{"BUNPO_INDEX", "256", "BUNPO_INDEX=256 must be from 0 to 255"},
		{"BUNPO_INDEX", "99999999999999999999999", "BUNPO_INDEX=99999999999999999999999 must be from 0 to 255"},
		{"BUNPO_TOTAL", "0", "BUNPO_TOTAL=0 must be from 1 to 256"},
		{"BUNPO_TOTAL", "257", "BUNPO_TOTAL=257 must be from 1 to 256"},
		{"BUNPO_TOTAL", "99999999999999999999999", "BUNPO_TOTAL=99999999999999999999999 must be from 1 to 256"},
	}

	for _, tc := range tests {
		t.Run(tc.key+"="+tc.raw, func(t *testing.T) {
			env := ci.Detect(mapEnv(map[string]string{tc.key: tc.raw}), testMaxMachines)
			got := env.BunpoIndex
			if tc.key == "BUNPO_TOTAL" {
				got = env.BunpoTotal
			}
			if !got.Set || got.Err == nil || got.Err.Error() != tc.want {
				t.Fatalf("%s(%q) = %+v; want error %q", tc.key, tc.raw, got, tc.want)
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
		{name: "empty environment"},
		{name: "GitHub Actions", vars: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "987654321"}, wantOK: true, wantProvider: ci.ProviderGitHub, wantVar: "GITHUB_RUN_ID", wantRaw: "987654321"},
		{name: "Forgejo prefers FORGEJO_RUN_ID over GITHUB_RUN_ID", vars: map[string]string{"FORGEJO_ACTIONS": "true", "GITHUB_ACTIONS": "true", "FORGEJO_RUN_ID": "fg-42", "GITHUB_RUN_ID": "gh-42"}, wantOK: true, wantProvider: ci.ProviderForgejo, wantVar: "FORGEJO_RUN_ID", wantRaw: "fg-42"},
		{name: "Forgejo falls back to GITHUB_RUN_ID", vars: map[string]string{"FORGEJO_ACTIONS": "true", "GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "gh-99"}, wantOK: true, wantProvider: ci.ProviderForgejo, wantVar: "GITHUB_RUN_ID", wantRaw: "gh-99"},
		{name: "Gitea Actions uses GITHUB_RUN_ID", vars: map[string]string{"GITEA_ACTIONS": "true", "GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "gt-77"}, wantOK: true, wantProvider: ci.ProviderGitea, wantVar: "GITHUB_RUN_ID", wantRaw: "gt-77"},
		{name: "GitLab CI", vars: map[string]string{"GITLAB_CI": "true", "CI_PIPELINE_ID": "55512"}, wantOK: true, wantProvider: ci.ProviderGitLab, wantVar: "CI_PIPELINE_ID", wantRaw: "55512"},
		{name: "Buildkite", vars: map[string]string{"BUILDKITE": "true", "BUILDKITE_BUILD_ID": "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"}, wantOK: true, wantProvider: ci.ProviderBuildkite, wantVar: "BUILDKITE_BUILD_ID", wantRaw: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"},
		{name: "CircleCI", vars: map[string]string{"CIRCLECI": "true", "CIRCLE_WORKFLOW_ID": "f47ac10b-58cc-4372-a567-0e02b2c3d479"}, wantOK: true, wantProvider: ci.ProviderCircleCI, wantVar: "CIRCLE_WORKFLOW_ID", wantRaw: "f47ac10b-58cc-4372-a567-0e02b2c3d479"},
		{name: "Woodpecker CI", vars: map[string]string{"CI": "woodpecker", "CI_PIPELINE_NUMBER": "17"}, wantOK: true, wantProvider: ci.ProviderWoodpecker, wantVar: "CI_PIPELINE_NUMBER", wantRaw: "17"},
		{name: "Jenkins allows spaces", vars: map[string]string{"JENKINS_URL": "https://ci.example.com/", "BUILD_TAG": "jenkins-my team app-main-42"}, wantOK: true, wantProvider: ci.ProviderJenkins, wantVar: "BUILD_TAG", wantRaw: "jenkins-my team app-main-42"},
		{name: "provider marker without run ID var", vars: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": ""}},
		{name: "run ID var ignored without provider marker", vars: map[string]string{"GITHUB_RUN_ID": "123"}},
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
			"GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "123",
			"GITLAB_CI": "true", "CI_PIPELINE_ID": "456",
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
		name, raw, wantSub string
	}{
		{"empty", "", "empty"},
		{"spaces only", "   ", "whitespace"},
		{"over 256 bytes", strings.Repeat("a", timing.MaxRunIDBytes+1), "256 byte limit"},
		{"invalid UTF-8", "bad\xffid", "UTF-8"},
		{"ASCII control", "a\nb", "control"},
		{"C1 control", "a\u009bb", "control"},
	}

	for _, tc := range bad {
		t.Run("ValidateRunID/"+tc.name, func(t *testing.T) {
			err := ci.ValidateRunID(tc.raw)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("ValidateRunID(%q) = %v; want error mentioning %q", tc.raw, err, tc.wantSub)
			}
		})
	}

	for _, good := range []string{strings.Repeat("x", timing.MaxRunIDBytes), "jenkins-日本語 build-42"} {
		if err := ci.ValidateRunID(good); err != nil {
			t.Fatalf("ValidateRunID(%q) = %v; want nil", good, err)
		}
	}
}

func TestDetectSpeeds(t *testing.T) {
	unset := ci.Detect(mapEnv(map[string]string{"BUNPO_SPEEDS": ""}), testMaxMachines)
	if unset.BunpoSpeeds.Set {
		t.Fatalf("empty BUNPO_SPEEDS marked Set: %+v", unset.BunpoSpeeds)
	}

	set := ci.Detect(mapEnv(map[string]string{"BUNPO_SPEEDS": "1.6,1"}), testMaxMachines)
	if !set.BunpoSpeeds.Set || set.BunpoSpeeds.Name != ci.EnvSpeeds || set.BunpoSpeeds.Raw != "1.6,1" {
		t.Fatalf("BunpoSpeeds = %+v; want Set=true Raw=1.6,1", set.BunpoSpeeds)
	}
}

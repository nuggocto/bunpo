// Package ci reads Bunpō and CI-provider machine environment variables through
// an injected getenv function, keeping CI detection pure and testable without
// touching process state. It depends only on internal/timing, which owns the
// run ID rules.
package ci

import (
	"fmt"
	"strings"

	"github.com/nuggocto/bunpo/internal/timing"
)

const (
	EnvIndex  = "BUNPO_INDEX"
	EnvTotal  = "BUNPO_TOTAL"
	EnvRunID  = "BUNPO_RUN_ID"
	EnvSpeeds = "BUNPO_SPEEDS"
)

// Provider identifies a recognized CI system.
type Provider string

const (
	ProviderNone       Provider = ""
	ProviderGitLab     Provider = "GitLab CI"
	ProviderBuildkite  Provider = "Buildkite"
	ProviderCircleCI   Provider = "CircleCI"
	ProviderGitHub     Provider = "GitHub Actions"
	ProviderForgejo    Provider = "Forgejo Actions"
	ProviderGitea      Provider = "Gitea Actions"
	ProviderWoodpecker Provider = "Woodpecker CI"
	ProviderJenkins    Provider = "Jenkins"
)

// EnvVar holds one environment variable's raw text, parsed value, and any
// validation error. Empty values are treated as unset (Set == false).
type EnvVar struct {
	Name  string
	Raw   string
	Value int
	Set   bool
	Err   error
}

// ProviderShard holds a value-providing CI system's parallel job variables.
// Index is always converted to 0-based; Raw retains the variable's original
// text (for example 1-based CI_NODE_INDEX on GitLab CI).
type ProviderShard struct {
	Provider Provider
	Index    EnvVar
	Total    EnvVar
	Err      error
}

// EnvString holds one string environment variable's raw text and any
// validation error. Empty values are treated as unset (Set == false).
type EnvString struct {
	Name string
	Raw  string
	Set  bool
	Err  error
}

// ProviderRunID holds a CI provider's run identifier variable.
type ProviderRunID struct {
	Provider Provider
	Var      EnvString
}

// Env summarizes what the environment says about Bunpō and CI providers.
// Errors on individual variables or providers are stored rather than returned
// immediately so explicit flags or BUNPO_* overrides still work when an
// unrelated or ambiguous variable is present.
type Env struct {
	BunpoIndex  EnvVar
	BunpoTotal  EnvVar
	BunpoRunID  EnvString
	BunpoSpeeds EnvString
	Recognized  Provider
	Shards      []ProviderShard
	RunIDs      []ProviderRunID
}

// ProviderRunID returns the single active CI provider run ID, if any. It fails
// if that provider's run ID is invalid, or if more than one CI provider supplies
// a run ID at the same time.
func (e Env) ProviderRunID() (ProviderRunID, bool, error) {
	switch len(e.RunIDs) {
	case 0:
		return ProviderRunID{}, false, nil
	case 1:
		r := e.RunIDs[0]
		if r.Var.Err != nil {
			return ProviderRunID{}, true, r.Var.Err
		}

		return r, true, nil
	default:
		names := make([]string, len(e.RunIDs))
		for i, r := range e.RunIDs {
			names[i] = string(r.Provider)
		}

		return ProviderRunID{}, true, fmt.Errorf(
			"multiple CI environments detected (%s); pass --run-id or set %s",
			strings.Join(names, ", "), EnvRunID,
		)
	}
}

// ValidateRunID checks a run identifier with the same rules the timing file
// applies to merged run IDs, so a run ID accepted here is always storable.
func ValidateRunID(raw string) error {
	return timing.ValidateRunID(raw)
}

// ProviderShard returns the single active value-providing CI shard, if any.
// It fails if that provider's variables are invalid/half-set, or if more than
// one value-providing CI system is active at the same time.
func (e Env) ProviderShard() (ProviderShard, bool, error) {
	switch len(e.Shards) {
	case 0:
		return ProviderShard{}, false, nil
	case 1:
		s := e.Shards[0]
		if s.Err != nil {
			return ProviderShard{}, true, s.Err
		}

		return s, true, nil
	default:
		names := make([]string, len(e.Shards))
		for i, s := range e.Shards {
			names[i] = string(s.Provider)
		}

		return ProviderShard{}, true, fmt.Errorf(
			"multiple CI environments detected (%s); pass --index/--total or set %s/%s",
			strings.Join(names, ", "), EnvIndex, EnvTotal,
		)
	}
}

type providerSpec struct {
	provider    Provider
	match       func(getenv func(string) string) bool
	indexVar    string
	totalVar    string
	runIDVars   []string // checked in order; first non-empty wins
	oneBased    bool
	totalAlways bool // GitLab always sets CI_NODE_TOTAL=1 even without parallel:
}

var providers = []providerSpec{
	{
		provider:    ProviderGitLab,
		match:       func(g func(string) string) bool { return g("GITLAB_CI") == "true" },
		indexVar:    "CI_NODE_INDEX",
		totalVar:    "CI_NODE_TOTAL",
		runIDVars:   []string{"CI_PIPELINE_ID"},
		oneBased:    true,
		totalAlways: true,
	},
	{
		provider:  ProviderBuildkite,
		match:     func(g func(string) string) bool { return g("BUILDKITE") == "true" },
		indexVar:  "BUILDKITE_PARALLEL_JOB",
		totalVar:  "BUILDKITE_PARALLEL_JOB_COUNT",
		runIDVars: []string{"BUILDKITE_BUILD_ID"},
	},
	{
		provider:  ProviderCircleCI,
		match:     func(g func(string) string) bool { return g("CIRCLECI") == "true" },
		indexVar:  "CIRCLE_NODE_INDEX",
		totalVar:  "CIRCLE_NODE_TOTAL",
		runIDVars: []string{"CIRCLE_WORKFLOW_ID"},
	},
	{
		provider:  ProviderForgejo,
		match:     func(g func(string) string) bool { return g("FORGEJO_ACTIONS") == "true" },
		runIDVars: []string{"FORGEJO_RUN_ID", "GITHUB_RUN_ID"},
	},
	{
		// Gitea runners also export GITHUB_ACTIONS=true for compatibility;
		// exclude Forgejo so Forgejo takes precedence if both are set.
		provider: ProviderGitea,
		match: func(g func(string) string) bool {
			return g("GITEA_ACTIONS") == "true" && g("FORGEJO_ACTIONS") != "true"
		},
		runIDVars: []string{"GITHUB_RUN_ID"},
	},
	{
		// Forgejo and Gitea runners also export GITHUB_ACTIONS=true for
		// compatibility; exclude them so providers never collide.
		provider: ProviderGitHub,
		match: func(g func(string) string) bool {
			return g("GITHUB_ACTIONS") == "true" && g("FORGEJO_ACTIONS") != "true" && g("GITEA_ACTIONS") != "true"
		},
		runIDVars: []string{"GITHUB_RUN_ID"},
	},
	{
		provider:  ProviderWoodpecker,
		match:     func(g func(string) string) bool { return g("CI") == "woodpecker" },
		runIDVars: []string{"CI_PIPELINE_NUMBER"},
	},
	{
		provider:  ProviderJenkins,
		match:     func(g func(string) string) bool { return g("JENKINS_URL") != "" },
		runIDVars: []string{"BUILD_TAG"},
	},
}

// IsGitHubActions reports whether getenv indicates a GitHub Actions runner.
func IsGitHubActions(getenv func(string) string) bool {
	return getenv != nil && getenv("GITHUB_ACTIONS") == "true"
}

// Detect inspects BUNPO_INDEX, BUNPO_TOTAL, BUNPO_RUN_ID, and recognized CI
// provider variables using getenv. maxMachines bounds valid totals
// (1..maxMachines) and indexes (0..maxMachines-1).
func Detect(getenv func(string) string, maxMachines int) Env {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}

	var env Env
	env.BunpoIndex = readEnvInt(EnvIndex, getenv(EnvIndex), 0, maxMachines-1)
	env.BunpoTotal = readEnvInt(EnvTotal, getenv(EnvTotal), 1, maxMachines)
	env.BunpoRunID = readEnvRunID(EnvRunID, getenv(EnvRunID))
	if raw := getenv(EnvSpeeds); raw != "" {
		env.BunpoSpeeds = EnvString{Name: EnvSpeeds, Raw: raw, Set: true}
	}

	for _, p := range providers {
		if !p.match(getenv) {
			continue
		}

		if env.Recognized == ProviderNone {
			env.Recognized = p.provider
		}

		if p.indexVar != "" {
			if shard, ok := detectProviderShard(p, getenv, maxMachines); ok {
				env.Shards = append(env.Shards, shard)
			}
		}

		if runID, ok := detectProviderRunID(p, getenv); ok {
			env.RunIDs = append(env.RunIDs, runID)
		}
	}

	return env
}

func detectProviderRunID(p providerSpec, getenv func(string) string) (ProviderRunID, bool) {
	for _, name := range p.runIDVars {
		raw := getenv(name)
		if raw == "" {
			continue
		}

		v := readEnvRunID(name, raw)
		if v.Err != nil {
			v.Err = fmt.Errorf("%s: %w", p.provider, v.Err)
		}

		return ProviderRunID{Provider: p.provider, Var: v}, true
	}

	return ProviderRunID{}, false
}

func readEnvRunID(name, raw string) EnvString {
	if raw == "" {
		return EnvString{Name: name}
	}

	if err := ValidateRunID(raw); err != nil {
		return EnvString{
			Name: name,
			Raw:  raw,
			Set:  true,
			Err:  fmt.Errorf("%s=%q %w", name, raw, err),
		}
	}

	return EnvString{
		Name: name,
		Raw:  raw,
		Set:  true,
	}
}

func detectProviderShard(p providerSpec, getenv func(string) string, maxMachines int) (ProviderShard, bool) {
	rawIdx := getenv(p.indexVar)
	rawTot := getenv(p.totalVar)

	if rawIdx == "" && rawTot == "" {
		return ProviderShard{}, false
	}

	// GitLab always sets CI_NODE_TOTAL=1 on non-parallel jobs without
	// CI_NODE_INDEX; treat that as "not detected" rather than machine 0 of 1.
	if p.totalAlways && rawIdx == "" {
		return ProviderShard{}, false
	}

	if rawIdx != "" && rawTot == "" {
		return ProviderShard{
			Provider: p.provider,
			Err:      fmt.Errorf("%s: %s=%q is set without %s", p.provider, p.indexVar, rawIdx, p.totalVar),
		}, true
	}

	if rawIdx == "" && rawTot != "" {
		return ProviderShard{
			Provider: p.provider,
			Err:      fmt.Errorf("%s: %s=%q is set without %s", p.provider, p.totalVar, rawTot, p.indexVar),
		}, true
	}

	tot := readEnvInt(p.totalVar, rawTot, 1, maxMachines)
	if tot.Err != nil {
		return ProviderShard{
			Provider: p.provider,
			Err:      fmt.Errorf("%s: %w", p.provider, tot.Err),
		}, true
	}

	var idx EnvVar
	if p.oneBased {
		idx = readEnvInt(p.indexVar, rawIdx, 1, tot.Value)
		if idx.Err != nil {
			return ProviderShard{
				Provider: p.provider,
				Err:      fmt.Errorf("%s: %w", p.provider, idx.Err),
			}, true
		}

		idx.Value--
	} else {
		idx = readEnvInt(p.indexVar, rawIdx, 0, tot.Value-1)
		if idx.Err != nil {
			return ProviderShard{
				Provider: p.provider,
				Err:      fmt.Errorf("%s: %w", p.provider, idx.Err),
			}, true
		}
	}

	return ProviderShard{
		Provider: p.provider,
		Index:    idx,
		Total:    tot,
	}, true
}

func readEnvInt(name, raw string, lo, hi int) EnvVar {
	if raw == "" {
		return EnvVar{Name: name}
	}

	if !isPlainDecimal(raw) {
		return EnvVar{
			Name: name,
			Raw:  raw,
			Set:  true,
			Err:  fmt.Errorf("%s=%q is not a whole number", name, raw),
		}
	}

	v, ok := parseBoundedDecimal(raw, lo, hi)
	if !ok {
		return EnvVar{
			Name: name,
			Raw:  raw,
			Set:  true,
			Err:  fmt.Errorf("%s=%s must be from %d to %d", name, raw, lo, hi),
		}
	}

	return EnvVar{
		Name:  name,
		Raw:   raw,
		Value: v,
		Set:   true,
	}
}

// isPlainDecimal reports whether raw consists solely of decimal digits with no
// sign, whitespace, or leading zero ("0" itself is valid).
func isPlainDecimal(raw string) bool {
	if raw == "" || (len(raw) > 1 && raw[0] == '0') {
		return false
	}

	for i := range len(raw) {
		if raw[i] < '0' || raw[i] > '9' {
			return false
		}
	}

	return true
}

// parseBoundedDecimal parses a verified plain decimal string and reports
// whether lo <= value <= hi, stopping early past hi to avoid overflow.
func parseBoundedDecimal(raw string, lo, hi int) (int, bool) {
	n := 0
	for i := range len(raw) {
		n = n*10 + int(raw[i]-'0')
		if n > hi {
			return 0, false
		}
	}

	return n, n >= lo
}

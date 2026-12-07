package main

import (
	"flag"
	"fmt"
	"strconv"

	"github.com/nuggocto/bunpo/internal/ci"
	"github.com/nuggocto/bunpo/internal/split"
)

type sourceKind int

const (
	sourceNone sourceKind = iota
	sourceFlag
	sourceBunpoEnv
	sourceProvider
)

type resolvedInt struct {
	value    int
	set      bool
	source   sourceKind
	flagName string
	envVar   ci.EnvVar
	provider ci.Provider
}

func (r resolvedInt) fromEnv() bool {
	return r.source == sourceBunpoEnv || r.source == sourceProvider
}

func (r resolvedInt) label() string {
	switch r.source {
	case sourceFlag:
		return fmt.Sprintf("%s is %d", r.flagName, r.value)
	case sourceBunpoEnv:
		return fmt.Sprintf("%s=%s", r.envVar.Name, r.envVar.Raw)
	case sourceProvider:
		return fmt.Sprintf("%s=%s from %s", r.envVar.Name, r.envVar.Raw, r.provider)
	default:
		return ""
	}
}

func (r resolvedInt) indexLabel() string {
	if r.source == sourceProvider && r.envVar.Raw != strconv.Itoa(r.value) {
		return fmt.Sprintf("%s=%s from %s (machine %d)", r.envVar.Name, r.envVar.Raw, r.provider, r.value)
	}

	return r.label()
}

type resolvedString struct {
	value    string
	set      bool
	source   sourceKind
	flagName string
	envVar   ci.EnvString
	provider ci.Provider
}

func resolveRunID(flagSet bool, flagVal string, env ci.Env) (resolvedString, error) {
	if flagSet {
		if flagVal == "" {
			return resolvedString{}, fmt.Errorf("--run-id must not be empty")
		}

		if err := ci.ValidateRunID(flagVal); err != nil {
			return resolvedString{}, fmt.Errorf("--run-id=%q %v", flagVal, err)
		}

		return resolvedString{
			value:    flagVal,
			set:      true,
			source:   sourceFlag,
			flagName: "--run-id",
		}, nil
	}

	if env.BunpoRunID.Set {
		if env.BunpoRunID.Err != nil {
			return resolvedString{}, env.BunpoRunID.Err
		}

		return resolvedString{
			value:  env.BunpoRunID.Raw,
			set:    true,
			source: sourceBunpoEnv,
			envVar: env.BunpoRunID,
		}, nil
	}

	pr, ok, err := env.ProviderRunID()
	if err != nil {
		return resolvedString{}, err
	}

	if ok {
		return resolvedString{
			value:    pr.Var.Raw,
			set:      true,
			source:   sourceProvider,
			envVar:   pr.Var,
			provider: pr.Provider,
		}, nil
	}

	return resolvedString{}, nil
}

const maxDisplayRunIDRunes = 48

// shortRunID elides the middle of long run IDs past maxDisplayRunIDRunes runes
// so both prefixes and trailing build numbers (such as Jenkins BUILD_TAG) stay
// visible in info and success lines. Error messages do not shorten run IDs.
func shortRunID(id string) string {
	runes := []rune(id)
	if len(runes) <= maxDisplayRunIDRunes {
		return id
	}

	head := (maxDisplayRunIDRunes - 1) / 2
	tail := maxDisplayRunIDRunes - 1 - head
	return string(runes[:head]) + "…" + string(runes[len(runes)-tail:])
}

func formatRunIDInfo(id string) string {
	return strconv.Quote(shortRunID(id))
}

func formatRunIDError(id string) string {
	if id == "" {
		return "(no run ID)"
	}

	return strconv.Quote(id)
}

func runIDNote(r resolvedString) string {
	if !r.set || r.value == "" {
		return ""
	}

	switch r.source {
	case sourceFlag:
		return fmt.Sprintf(", run %s", formatRunIDInfo(r.value))
	case sourceBunpoEnv:
		return fmt.Sprintf(", run %s (from %s)", formatRunIDInfo(r.value), r.envVar.Name)
	case sourceProvider:
		return fmt.Sprintf(", run %s (from %s)", formatRunIDInfo(r.value), r.provider)
	default:
		return ""
	}
}

type resolvedSpeeds struct {
	values []split.Speed
	raw    string
	set    bool
	source sourceKind
}

func resolveSpeeds(flagSet bool, flagVal string, env ci.Env, tot resolvedInt) (resolvedSpeeds, error) {
	var raw string
	var src sourceKind
	var label string

	switch {
	case flagSet:
		if flagVal == "" {
			return resolvedSpeeds{}, fmt.Errorf("--speeds must not be empty")
		}
		raw, src, label = flagVal, sourceFlag, "--speeds"

	case env.BunpoSpeeds.Set:
		raw, src, label = env.BunpoSpeeds.Raw, sourceBunpoEnv, ci.EnvSpeeds

	default:
		return resolvedSpeeds{}, nil
	}

	vals, err := split.ParseSpeeds(raw)
	if err != nil {
		return resolvedSpeeds{}, fmt.Errorf("%s: %w", label, err)
	}

	if len(vals) != tot.value {
		return resolvedSpeeds{}, fmt.Errorf("%s has %d %s, but %s",
			label, len(vals), plural(len(vals), "value", "values"), tot.label())
	}

	return resolvedSpeeds{
		values: vals,
		raw:    raw,
		set:    true,
		source: src,
	}, nil
}

func speedsNote(r resolvedSpeeds, speeds []split.Speed) string {
	if !r.set || len(speeds) == 0 {
		return ""
	}

	formatted := split.FormatSpeeds(speeds)
	if r.source == sourceBunpoEnv {
		return fmt.Sprintf(", speeds %s (from %s)", formatted, ci.EnvSpeeds)
	}

	return fmt.Sprintf(", speeds %s", formatted)
}

func visitedFlags(fs *flag.FlagSet) map[string]bool {
	seen := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		seen[f.Name] = true
	})

	return seen
}

func resolveTotal(flagSet bool, flagVal int, env ci.Env, allowProvider bool, maxMachines int) (resolvedInt, error) {
	if flagSet {
		if flagVal < 1 || flagVal > maxMachines {
			return resolvedInt{}, fmt.Errorf("--total must be from 1 to %d", maxMachines)
		}

		return resolvedInt{
			value:    flagVal,
			set:      true,
			source:   sourceFlag,
			flagName: "--total",
		}, nil
	}

	if env.BunpoTotal.Set {
		if env.BunpoTotal.Err != nil {
			return resolvedInt{}, env.BunpoTotal.Err
		}

		return resolvedInt{
			value:  env.BunpoTotal.Value,
			set:    true,
			source: sourceBunpoEnv,
			envVar: env.BunpoTotal,
		}, nil
	}

	if allowProvider {
		shard, ok, err := env.ProviderShard()
		if err != nil {
			return resolvedInt{}, err
		}

		if ok {
			return resolvedInt{
				value:    shard.Total.Value,
				set:      true,
				source:   sourceProvider,
				envVar:   shard.Total,
				provider: shard.Provider,
			}, nil
		}
	}

	return resolvedInt{}, nil
}

func resolveIndex(flagSet bool, flagVal int, env ci.Env, allowProvider bool, maxMachines int) (resolvedInt, error) {
	if flagSet {
		if flagVal < 0 || flagVal >= maxMachines {
			return resolvedInt{}, fmt.Errorf("--index must be from 0 to %d", maxMachines-1)
		}

		return resolvedInt{
			value:    flagVal,
			set:      true,
			source:   sourceFlag,
			flagName: "--index",
		}, nil
	}

	if env.BunpoIndex.Set {
		if env.BunpoIndex.Err != nil {
			return resolvedInt{}, env.BunpoIndex.Err
		}

		return resolvedInt{
			value:  env.BunpoIndex.Value,
			set:    true,
			source: sourceBunpoEnv,
			envVar: env.BunpoIndex,
		}, nil
	}

	if allowProvider {
		shard, ok, err := env.ProviderShard()
		if err != nil {
			return resolvedInt{}, err
		}

		if ok {
			return resolvedInt{
				value:    shard.Index.Value,
				set:      true,
				source:   sourceProvider,
				envVar:   shard.Index,
				provider: shard.Provider,
			}, nil
		}
	}

	return resolvedInt{}, nil
}

func checkProviderTotalMismatch(idx, tot resolvedInt, env ci.Env) error {
	if idx.source != sourceProvider || !tot.set || tot.source == sourceProvider {
		return nil
	}

	shard, ok, err := env.ProviderShard()
	if err != nil || !ok || shard.Total.Value == tot.value {
		return nil
	}

	return fmt.Errorf("%s runs %d parallel jobs (%s=%s) but %s",
		shard.Provider, shard.Total.Value, shard.Total.Name, shard.Total.Raw, tot.label())
}

func indexOrigin(idx resolvedInt) string {
	if idx.source == sourceBunpoEnv {
		return idx.envVar.Name
	}

	if idx.envVar.Raw != strconv.Itoa(idx.value) {
		return fmt.Sprintf("%s, %s=%s", idx.provider, idx.envVar.Name, idx.envVar.Raw)
	}

	return string(idx.provider)
}

func totalOrigin(tot resolvedInt) string {
	if tot.source == sourceBunpoEnv {
		return tot.envVar.Name
	}

	return string(tot.provider)
}

// sourceNote returns a parenthetical stderr note when either value came from
// the environment, or "" when all values came from flags.
func sourceNote(idx, tot resolvedInt) string {
	idxEnv := idx.fromEnv()
	totEnv := tot.fromEnv()

	switch {
	case !idxEnv && !totEnv:
		return ""

	case idxEnv && totEnv:
		if idx.source == sourceProvider && tot.source == sourceProvider && idx.provider == tot.provider {
			return fmt.Sprintf(" (from %s)", indexOrigin(idx))
		}

		if idx.source == sourceBunpoEnv && tot.source == sourceBunpoEnv {
			return fmt.Sprintf(" (from %s, %s)", ci.EnvIndex, ci.EnvTotal)
		}

		return fmt.Sprintf(" (index from %s, total from %s)", indexOrigin(idx), totalOrigin(tot))

	case idxEnv:
		if tot.set {
			return fmt.Sprintf(" (index from %s)", indexOrigin(idx))
		}

		return fmt.Sprintf(" (from %s)", indexOrigin(idx))

	default:
		if idx.set {
			return fmt.Sprintf(" (total from %s)", totalOrigin(tot))
		}

		return fmt.Sprintf(" (from %s)", totalOrigin(tot))
	}
}

func missingFlagHint(cmd string, p ci.Provider) string {
	if cmd == "plan" {
		switch p {
		case ci.ProviderGitHub:
			return "on GitHub Actions, set BUNPO_TOTAL in the workflow's top-level env: so the plan and matrix jobs share it, or pass --total"
		case ci.ProviderForgejo, ci.ProviderGitea:
			return fmt.Sprintf("on %s, set BUNPO_TOTAL in the workflow's top-level env: so the plan and matrix jobs share it, or pass --total", p)
		case ci.ProviderGitLab, ci.ProviderBuildkite, ci.ProviderCircleCI:
			return fmt.Sprintf("pass --total or set BUNPO_TOTAL (bunpo plan ignores %s parallel job totals)", p)
		default:
			return "pass --total or set BUNPO_TOTAL"
		}
	}

	if cmd == "record" {
		switch p {
		case ci.ProviderGitHub:
			return "on GitHub Actions, set BUNPO_INDEX: ${{ strategy.job-index }} in the job env, or pass --index"
		case ci.ProviderForgejo, ci.ProviderGitea:
			return fmt.Sprintf("on %s, set BUNPO_INDEX in the job env, or pass --index", p)
		case ci.ProviderGitLab:
			return `on GitLab CI, add "parallel: N" to the job, set BUNPO_INDEX, or pass --index`
		case ci.ProviderBuildkite:
			return `on Buildkite, add "parallelism: N" to the step, set BUNPO_INDEX, or pass --index`
		default:
			return "pass --index or set BUNPO_INDEX"
		}
	}

	if cmd == "queue" {
		switch p {
		case ci.ProviderGitHub:
			return "on GitHub Actions, set BUNPO_TOTAL: ${{ strategy.job-total }} in the job env, or pass --total"
		case ci.ProviderForgejo, ci.ProviderGitea:
			return fmt.Sprintf("on %s, set BUNPO_TOTAL in the job env, or pass --total", p)
		case ci.ProviderGitLab:
			return `on GitLab CI, add "parallel: N" to the job, set BUNPO_TOTAL, or pass --total`
		case ci.ProviderBuildkite:
			return `on Buildkite, add "parallelism: N" to the step, set BUNPO_TOTAL, or pass --total`
		default:
			return "pass --total or set BUNPO_TOTAL"
		}
	}

	// split (with or without --plan)
	switch p {
	case ci.ProviderGitHub:
		return "on GitHub Actions, set BUNPO_INDEX: ${{ strategy.job-index }} and BUNPO_TOTAL: ${{ strategy.job-total }} in the job env, or pass --index/--total"
	case ci.ProviderForgejo, ci.ProviderGitea:
		return fmt.Sprintf("on %s, set BUNPO_INDEX and BUNPO_TOTAL in the job env, or pass --index/--total", p)
	case ci.ProviderGitLab:
		return `on GitLab CI, add "parallel: N" to the job, set BUNPO_INDEX/BUNPO_TOTAL, or pass --index/--total`
	case ci.ProviderBuildkite:
		return `on Buildkite, add "parallelism: N" to the step, set BUNPO_INDEX/BUNPO_TOTAL, or pass --index/--total`
	default:
		return "pass --index/--total or set BUNPO_INDEX/BUNPO_TOTAL"
	}
}

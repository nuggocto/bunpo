package main

import (
	"flag"
	"fmt"
	"strconv"

	"github.com/nuggocto/bunpo/internal/ci"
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
		case ci.ProviderForgejo:
			return "on Forgejo Actions, set BUNPO_TOTAL in the workflow's top-level env: so the plan and matrix jobs share it, or pass --total"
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
		case ci.ProviderForgejo:
			return "on Forgejo Actions, set BUNPO_INDEX in the job env, or pass --index"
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
		case ci.ProviderForgejo:
			return "on Forgejo Actions, set BUNPO_TOTAL in the job env, or pass --total"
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
	case ci.ProviderForgejo:
		return "on Forgejo Actions, set BUNPO_INDEX and BUNPO_TOTAL in the job env, or pass --index/--total"
	case ci.ProviderGitLab:
		return `on GitLab CI, add "parallel: N" to the job, set BUNPO_INDEX/BUNPO_TOTAL, or pass --index/--total`
	case ci.ProviderBuildkite:
		return `on Buildkite, add "parallelism: N" to the step, set BUNPO_INDEX/BUNPO_TOTAL, or pass --index/--total`
	default:
		return "pass --index/--total or set BUNPO_INDEX/BUNPO_TOTAL"
	}
}

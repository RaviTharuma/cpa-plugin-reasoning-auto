package main

import (
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	pluginName         = "reasoning-auto"
	defaultTimeout     = 2 * time.Second
	minTimeout         = 100 * time.Millisecond
	maxTimeout         = 10 * time.Second
	defaultDecisionURL = ""
)

var effortRank = map[string]int{
	"none":    0,
	"minimal": 1,
	"low":     2,
	"medium":  3,
	"high":    4,
	"xhigh":   5,
}

type pluginConfig struct {
	Enabled         bool                `yaml:"enabled"`
	DecisionModels  []string            `yaml:"decision_models"`
	DecisionURL     string              `yaml:"decision_url"`
	DecisionAPIKey  string              `yaml:"decision_api_key"`
	Timeout         string              `yaml:"timeout"`
	DefaultEffort   string              `yaml:"default_effort"`
	ModelEffortCaps map[string][]string `yaml:"model_effort_caps"`

	timeoutDuration time.Duration
}

func parseConfig(raw []byte) (pluginConfig, error) {
	cfg := pluginConfig{
		Enabled:       true,
		DefaultEffort: "medium",
		Timeout:       defaultTimeout.String(),
		DecisionURL:   defaultDecisionURL,
		DecisionModels: []string{
			"jev-latest",
			"vllm-sr/d3-mini",
			"subq-snap-1.3",
			"gemini-decision-flash",
			"gpt-6-luna",
		},
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if errUnmarshal := yaml.Unmarshal(raw, &cfg); errUnmarshal != nil {
			return pluginConfig{}, fmt.Errorf("parse reasoning-auto config: %w", errUnmarshal)
		}
	}
	if cfg.Timeout == "" {
		cfg.timeoutDuration = defaultTimeout
	} else {
		d, errParse := time.ParseDuration(cfg.Timeout)
		if errParse != nil {
			return pluginConfig{}, fmt.Errorf("invalid timeout %q: %w", cfg.Timeout, errParse)
		}
		if d < minTimeout || d > maxTimeout {
			return pluginConfig{}, fmt.Errorf("timeout %s must be between %s and %s", d, minTimeout, maxTimeout)
		}
		cfg.timeoutDuration = d
	}
	def := normalizeEffort(cfg.DefaultEffort)
	if def == "" {
		def = "medium"
	}
	cfg.DefaultEffort = def
	return cfg, nil
}

func normalizeEffort(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "none", "minimal", "low", "medium", "high", "xhigh":
		return s
	case "max":
		return "xhigh"
	default:
		return ""
	}
}

// clampEffort caps requested effort against the configured allowed levels for model.
// If no cap entry exists, requested effort is returned unchanged.
func clampEffort(model, effort string, caps map[string][]string) string {
	effort = normalizeEffort(effort)
	if effort == "" || len(caps) == 0 {
		return effort
	}
	allowed := findModelCap(model, caps)
	if len(allowed) == 0 {
		return effort
	}
	targetRank := effortRank[effort]
	best := ""
	bestRank := -1
	lowest := ""
	lowestRank := 999
	for _, a := range allowed {
		na := normalizeEffort(a)
		if na == "" {
			continue
		}
		r := effortRank[na]
		if na == effort {
			return effort
		}
		if r < lowestRank {
			lowestRank = r
			lowest = na
		}
		if r <= targetRank && r > bestRank {
			bestRank = r
			best = na
		}
	}
	if best != "" {
		return best
	}
	return lowest
}

func findModelCap(model string, caps map[string][]string) []string {
	m := strings.ToLower(strings.TrimSpace(model))
	if v, ok := caps[m]; ok {
		return v
	}
	var bestPrefix string
	var bestVals []string
	for k, v := range caps {
		lk := strings.ToLower(strings.TrimSpace(k))
		if strings.HasSuffix(lk, "*") {
			prefix := strings.TrimSuffix(lk, "*")
			if strings.HasPrefix(m, prefix) && len(prefix) > len(bestPrefix) {
				bestPrefix = prefix
				bestVals = v
			}
		} else if lk == m {
			return v
		}
	}
	return bestVals
}

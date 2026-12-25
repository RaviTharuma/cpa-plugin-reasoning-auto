package main

import (
	"context"
	"errors"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestParseConfigBounds(t *testing.T) {
	cfg, err := parseConfig([]byte(`timeout: 250ms
default_effort: high`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.DefaultEffort != "high" {
		t.Fatalf("got default_effort=%q, want high", cfg.DefaultEffort)
	}
	if _, err := parseConfig([]byte(`timeout: 50ms`)); err == nil {
		t.Fatal("expected error for timeout below 100ms")
	}
	if _, err := parseConfig([]byte(`timeout: 15s`)); err == nil {
		t.Fatal("expected error for timeout above 10s")
	}
}

func TestInterceptRespectsExplicitSuffixAndField(t *testing.T) {
	p := &reasoningAutoPlugin{cfg: pluginConfig{Enabled: true, DefaultEffort: "high", DecisionModels: []string{"m1"}}}
	called := false
	modelExec := func(_ context.Context, _ pluginapi.HostModelExecutionRequest) (pluginapi.HostModelExecutionResponse, error) {
		called = true
		return pluginapi.HostModelExecutionResponse{}, nil
	}
	resp, err := p.intercept(context.Background(), pluginapi.RequestInterceptRequest{
		RequestedModel: "claude-sonnet-4-5(low)",
		SourceFormat:   "claude",
		Body:           []byte(`{"messages":[{"role":"user","content":"solve this"}]}`),
	}, nil, modelExec)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called || len(resp.Body) != 0 {
		t.Fatalf("expected explicit suffix to skip decision call")
	}
	resp, err = p.intercept(context.Background(), pluginapi.RequestInterceptRequest{
		RequestedModel: "gpt-5",
		SourceFormat:   "openai",
		Body:           []byte(`{"reasoning_effort":"low","messages":[{"role":"user","content":"hi"}]}`),
	}, nil, modelExec)
	if err != nil || called || len(resp.Body) != 0 {
		t.Fatalf("expected explicit reasoning_effort to skip decision call")
	}
}

func TestDecisionFailoverAndClamp(t *testing.T) {
	p := &reasoningAutoPlugin{cfg: pluginConfig{
		Enabled:        true,
		DefaultEffort:  "low",
		DecisionModels: []string{"bad-model", "good-model"},
		ModelEffortCaps: map[string][]string{
			"claude-*": {"low", "medium", "high"},
		},
	}}
	var attempts []string
	modelExec := func(_ context.Context, req pluginapi.HostModelExecutionRequest) (pluginapi.HostModelExecutionResponse, error) {
		attempts = append(attempts, req.Model)
		if req.Model == "bad-model" {
			return pluginapi.HostModelExecutionResponse{}, errors.New("timeout")
		}
		return pluginapi.HostModelExecutionResponse{
			Body: []byte(`{"choices":[{"message":{"content":"{\"effort\":\"xhigh\"}"}}]}`),
		}, nil
	}
	resp, err := p.intercept(context.Background(), pluginapi.RequestInterceptRequest{
		RequestedModel: "claude-sonnet-4-5",
		SourceFormat:   "claude",
		Body:           []byte(`{"messages":[{"role":"user","content":"prove this theorem"}]}`),
	}, nil, modelExec)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(attempts) != 2 || attempts[0] != "bad-model" || attempts[1] != "good-model" {
		t.Fatalf("unexpected failover attempts: %v", attempts)
	}
	if got := ojson.GetBytesNoCopy(resp.Body, "output_config.effort").String(); got != "high" {
		t.Fatalf("got clamped effort=%q, want high", got)
	}
}

func TestApplyEffortProtocols(t *testing.T) {
	gem, changed, err := applyEffort([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`), "gemini", "medium")
	if err != nil || !changed {
		t.Fatalf("gemini apply failed: changed=%v err=%v", changed, err)
	}
	if got := ojson.GetBytesNoCopy(gem, "generationConfig.thinkingConfig.thinkingLevel").String(); got != "medium" {
		t.Fatalf("got gemini thinkingLevel=%q, want medium", got)
	}

	codex, changed, err := applyEffort([]byte(`{"input":"hi"}`), "openai", "high")
	if err != nil || !changed {
		t.Fatalf("codex apply failed: changed=%v err=%v", changed, err)
	}
	if got := ojson.GetBytesNoCopy(codex, "reasoning.effort").String(); got != "high" {
		t.Fatalf("got codex reasoning.effort=%q, want high", got)
	}
}

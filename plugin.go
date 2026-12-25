package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type httpDoFunc func(ctx context.Context, req pluginapi.HTTPRequest) (pluginapi.HTTPResponse, error)
type modelExecFunc func(ctx context.Context, req pluginapi.HostModelExecutionRequest) (pluginapi.HostModelExecutionResponse, error)

type reasoningAutoPlugin struct {
	cfg pluginConfig
}

// hasExplicitThinkingSuffix detects explicit user model suffixes such as "(high)", "-thinking-low", etc.
func hasExplicitThinkingSuffix(requestedModel string) bool {
	m := strings.ToLower(strings.TrimSpace(requestedModel))
	if strings.Contains(m, "(") && strings.HasSuffix(m, ")") {
		inner := m[strings.LastIndexByte(m, '(')+1 : len(m)-1]
		if normalizeEffort(inner) != "" || inner == "auto" {
			return true
		}
	}
	for _, suf := range []string{"-none", "-minimal", "-low", "-medium", "-high", "-xhigh"} {
		if strings.HasSuffix(m, suf) {
			return true
		}
	}
	return false
}

// hasExplicitThinkingField reports whether the request already carries an explicit thinking/effort setting.
func hasExplicitThinkingField(body []byte) bool {
	if len(body) == 0 || !ojson.ValidBytes(body) {
		return false
	}
	for _, p := range []string{
		"reasoning.effort",
		"reasoning_effort",
		"output_config.effort",
		"thinking.budget_tokens",
		"generationConfig.thinkingConfig.thinkingLevel",
		"generationConfig.thinkingConfig.thinkingBudget",
	} {
		if ojson.GetBytesNoCopy(body, p).Exists() {
			return true
		}
	}
	return false
}

func (p *reasoningAutoPlugin) decideEffort(
	ctx context.Context,
	prompt string,
	httpDo httpDoFunc,
	modelExec modelExecFunc,
) string {
	timeout := p.cfg.timeoutDuration
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	dCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Ordered failover across configured decision models.
	for _, decisionModel := range p.cfg.DecisionModels {
		if dCtx.Err() != nil {
			break
		}
		decisionModel = strings.TrimSpace(decisionModel)
		if decisionModel == "" {
			continue
		}
		if effort := p.queryDecisionModel(dCtx, decisionModel, prompt, httpDo, modelExec); effort != "" {
			return effort
		}
	}
	return p.cfg.DefaultEffort
}

func (p *reasoningAutoPlugin) queryDecisionModel(
	ctx context.Context,
	decisionModel string,
	prompt string,
	httpDo httpDoFunc,
	modelExec modelExecFunc,
) string {
	sysPrompt := "Classify required reasoning depth for the following prompt. Respond with exactly one JSON object: {\"effort\":\"none|minimal|low|medium|high|xhigh\"}."
	if len(prompt) > 2000 {
		prompt = prompt[:2000]
	}

	reqBody, errMarshal := json.Marshal(map[string]any{
		"model": decisionModel,
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": prompt},
		},
		"temperature": 0,
		"max_tokens":  32,
	})
	if errMarshal != nil {
		return ""
	}

	var rawResp []byte
	if p.cfg.DecisionURL != "" && httpDo != nil {
		headers := make(http.Header)
		headers.Set("Content-Type", "application/json")
		if p.cfg.DecisionAPIKey != "" {
			headers.Set("Authorization", "Bearer "+p.cfg.DecisionAPIKey)
		}
		resp, errDo := httpDo(ctx, pluginapi.HTTPRequest{
			Method:  http.MethodPost,
			URL:     p.cfg.DecisionURL,
			Headers: headers,
			Body:    reqBody,
		})
		if errDo == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			rawResp = resp.Body
		}
	} else if modelExec != nil {
		resp, errExec := modelExec(ctx, pluginapi.HostModelExecutionRequest{
			Model:         decisionModel,
			EntryProtocol: "openai",
			ExitProtocol:  "openai",
			Body:          reqBody,
		})
		if errExec == nil {
			rawResp = resp.Body
		}
	}
	return parseDecisionEffort(rawResp)
}

func parseDecisionEffort(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	// Check direct JSON {"effort":"high"}
	if ojson.ValidBytes(raw) {
		if e := normalizeEffort(ojson.GetBytesNoCopy(raw, "effort").String()); e != "" {
			return e
		}
		// Check OpenAI chat completion shape
		content := strings.TrimSpace(ojson.GetBytesNoCopy(raw, "choices.0.message.content").String())
		if content != "" {
			if ojson.ValidBytes([]byte(content)) {
				if e := normalizeEffort(ojson.GetBytesNoCopy([]byte(content), "effort").String()); e != "" {
					return e
				}
			}
			if e := normalizeEffort(content); e != "" {
				return e
			}
		}
	}
	return ""
}

func extractLastUserPrompt(body []byte) string {
	if len(body) == 0 || !ojson.ValidBytes(body) {
		return ""
	}
	// Responses API input string
	if inp := ojson.GetBytesNoCopy(body, "input"); inp.Type == ojson.String {
		return inp.String()
	}
	var last string
	messages := ojson.GetBytesNoCopy(body, "messages")
	if !messages.IsArray() {
		messages = ojson.GetBytesNoCopy(body, "contents")
	}
	if messages.IsArray() {
		messages.ForEach(func(_, m ojson.Result) bool {
			role := strings.ToLower(strings.TrimSpace(m.Get("role").String()))
			if role != "user" {
				return true
			}
			c := m.Get("content")
			if c.Type == ojson.String {
				last = c.String()
			} else if c.IsArray() {
				var parts []string
				c.ForEach(func(_, part ojson.Result) bool {
					if t := part.Get("text").String(); t != "" {
						parts = append(parts, t)
					}
					return true
				})
				if len(parts) > 0 {
					last = strings.Join(parts, "\n")
				}
			} else if parts := m.Get("parts"); parts.IsArray() {
				var texts []string
				parts.ForEach(func(_, part ojson.Result) bool {
					if t := part.Get("text").String(); t != "" {
						texts = append(texts, t)
					}
					return true
				})
				if len(texts) > 0 {
					last = strings.Join(texts, "\n")
				}
			}
			return true
		})
	}
	return last
}

// applyEffort writes effort into the native protocol field using *ojson.Doc.
func applyEffort(body []byte, sourceFormat, effort string) ([]byte, bool, error) {
	if len(body) == 0 || !ojson.ValidBytes(body) || effort == "" {
		return body, false, nil
	}
	doc := ojson.NewDoc(body)
	format := strings.ToLower(strings.TrimSpace(sourceFormat))
	switch {
	case strings.Contains(format, "claude") || strings.Contains(format, "anthropic"):
		if effort == "none" {
			if err := doc.Set("thinking.type", "disabled"); err != nil {
				return body, false, err
			}
		} else {
			if err := doc.Set("thinking.type", "adaptive"); err != nil {
				return body, false, err
			}
			if err := doc.Set("output_config.effort", effort); err != nil {
				return body, false, err
			}
		}
	case strings.Contains(format, "gemini") || strings.Contains(format, "antigravity"):
		if err := doc.Set("generationConfig.thinkingConfig.thinkingLevel", effort); err != nil {
			return body, false, err
		}
	default:
		// OpenAI Chat / Responses / Codex
		if ojson.GetBytesNoCopy(body, "input").Exists() {
			if err := doc.Set("reasoning.effort", effort); err != nil {
				return body, false, err
			}
		} else {
			if err := doc.Set("reasoning_effort", effort); err != nil {
				return body, false, err
			}
		}
	}
	out := doc.Bytes()
	if bytes.Equal(out, body) {
		return body, false, nil
	}
	return out, true, nil
}

func (p *reasoningAutoPlugin) intercept(
	ctx context.Context,
	req pluginapi.RequestInterceptRequest,
	httpDo httpDoFunc,
	modelExec modelExecFunc,
) (pluginapi.RequestInterceptResponse, error) {
	if !p.cfg.Enabled {
		return pluginapi.RequestInterceptResponse{}, nil
	}
	if hasExplicitThinkingSuffix(req.RequestedModel) || hasExplicitThinkingField(req.Body) {
		return pluginapi.RequestInterceptResponse{}, nil
	}
	prompt := extractLastUserPrompt(req.Body)
	if strings.TrimSpace(prompt) == "" {
		return pluginapi.RequestInterceptResponse{}, nil
	}
	chosen := p.decideEffort(ctx, prompt, httpDo, modelExec)
	chosen = clampEffort(req.RequestedModel, chosen, p.cfg.ModelEffortCaps)
	if chosen == "" {
		return pluginapi.RequestInterceptResponse{}, nil
	}
	updated, changed, errApply := applyEffort(req.Body, req.SourceFormat, chosen)
	if errApply != nil {
		return pluginapi.RequestInterceptResponse{}, fmt.Errorf("apply effort %q: %w", chosen, errApply)
	}
	if !changed {
		return pluginapi.RequestInterceptResponse{}, nil
	}
	return pluginapi.RequestInterceptResponse{Body: updated}, nil
}

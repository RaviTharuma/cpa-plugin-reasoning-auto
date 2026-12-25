package main

/*
#include <stdint.h>

extern int32_t cliproxy_plugin_init_v2(void*, void*);
*/
import "C"

import (
	"context"
	"fmt"
	"sync"
	"unsafe"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2/native"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

var pluginVersion = "0.1.0"

func main() {}

type abiLifecycleRequest struct {
	ConfigYAML []byte `json:"config_yaml"`
	PluginDir  string `json:"plugin_dir,omitempty"`
}

type abiRequestInterceptRequest struct {
	pluginapi.RequestInterceptRequest
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

type abiRegistration struct {
	SchemaVersion uint32             `json:"schema_version"`
	Metadata      pluginapi.Metadata `json:"metadata"`
	Capabilities  abiCapabilities    `json:"capabilities"`
}

type abiCapabilities struct {
	RequestInterceptor bool `json:"request_interceptor"`
}

type v2Instance struct {
	mu           sync.RWMutex
	plugin       *reasoningAutoPlugin
	shuttingDown bool
	inFlight     sync.WaitGroup
}

//export cliproxy_plugin_init_v2
func cliproxy_plugin_init_v2(host, plugin unsafe.Pointer) C.int32_t {
	inst := &v2Instance{}
	return C.int32_t(native.Init(host, plugin, inst.handleCall, inst.shutdown))
}

func (inst *v2Instance) shutdown() {
	inst.mu.Lock()
	inst.shuttingDown = true
	inst.plugin = nil
	inst.mu.Unlock()
	inst.inFlight.Wait()
}

func (inst *v2Instance) beginCall() (*reasoningAutoPlugin, func(), error) {
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	if inst.shuttingDown {
		return nil, nil, fmt.Errorf("%s plugin is shutting down", pluginName)
	}
	if inst.plugin == nil {
		return nil, nil, fmt.Errorf("%s plugin is not registered", pluginName)
	}
	inst.inFlight.Add(1)
	return inst.plugin, inst.inFlight.Done, nil
}

func (inst *v2Instance) handleCall(call *wire.Call) (*wire.Result, error) {
	switch call.Method() {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		var req abiLifecycleRequest
		if errDecode := call.Borrow(&req); errDecode != nil {
			return nil, errDecode
		}
		cfg, errCfg := parseConfig(req.ConfigYAML)
		if errCfg != nil {
			return nil, errCfg
		}
		p := &reasoningAutoPlugin{cfg: cfg}
		inst.mu.Lock()
		if inst.shuttingDown {
			inst.mu.Unlock()
			return nil, fmt.Errorf("%s plugin is shutting down", pluginName)
		}
		inst.plugin = p
		inst.mu.Unlock()
		return &wire.Result{Data: abiRegistration{
			SchemaVersion: pluginabi.SchemaVersion,
			Metadata: pluginapi.Metadata{
				Name:             pluginName,
				Version:          pluginVersion,
				Author:           "RaviTharuma",
				GitHubRepository: "https://github.com/RaviTharuma/cpa-plugin-reasoning-auto",
				ConfigFields: []pluginapi.ConfigField{
					{Name: "enabled", Type: pluginapi.ConfigFieldTypeBoolean, Description: "Enable dynamic reasoning effort routing."},
					{Name: "decision_models", Type: pluginapi.ConfigFieldTypeArray, Description: "Ordered list of fast decision models with failover."},
					{Name: "decision_url", Type: pluginapi.ConfigFieldTypeString, Description: "Optional OpenAI-compatible HTTP endpoint for decision calls."},
					{Name: "decision_api_key", Type: pluginapi.ConfigFieldTypeString, Description: "Optional Bearer token for decision_url."},
					{Name: "timeout", Type: pluginapi.ConfigFieldTypeString, Description: "Decision timeout between 100ms and 10s (default 2s)."},
					{Name: "default_effort", Type: pluginapi.ConfigFieldTypeString, Description: "Fallback effort level when all decision calls fail."},
				},
			},
			Capabilities: abiCapabilities{RequestInterceptor: true},
		}}, nil
	case pluginabi.MethodPluginQuiesce:
		return nil, nil
	case pluginabi.MethodRequestInterceptBefore:
		p, done, errBegin := inst.beginCall()
		if errBegin != nil {
			return nil, errBegin
		}
		defer done()
		var req abiRequestInterceptRequest
		if errDecode := call.Borrow(&req); errDecode != nil {
			return nil, errDecode
		}
		hc := call.HostClient()
		httpDo := func(_ context.Context, r pluginapi.HTTPRequest) (pluginapi.HTTPResponse, error) {
			var out pluginapi.HTTPResponse
			errDo := hc.Do(pluginabi.MethodHostHTTPDo, wire.HTTPRequest{
				HostCallbackID: req.HostCallbackID,
				Method:         r.Method,
				URL:            r.URL,
				Headers:        r.Headers,
				Body:           r.Body,
			}, &out, false)
			return out, errDo
		}
		modelExec := func(_ context.Context, r pluginapi.HostModelExecutionRequest) (pluginapi.HostModelExecutionResponse, error) {
			var out pluginapi.HostModelExecutionResponse
			errDo := hc.Do(pluginabi.MethodHostModelExecute, r, &out, false)
			return out, errDo
		}
		resp, errCall := p.intercept(context.Background(), req.RequestInterceptRequest, httpDo, modelExec)
		if errCall != nil {
			return nil, errCall
		}
		reuse := len(resp.Body) == 0
		return &wire.Result{Data: resp, ReuseBody: reuse}, nil
	case pluginabi.MethodRequestInterceptAfter:
		return &wire.Result{Data: pluginapi.RequestInterceptResponse{}, ReuseBody: true}, nil
	default:
		return nil, pluginabi.NewError("unknown_method", "unknown method: "+call.Method())
	}
}

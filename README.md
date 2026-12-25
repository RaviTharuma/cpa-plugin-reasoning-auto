# Reasoning Auto (`reasoning-auto`)

Dynamic per-turn reasoning effort router using fast decision models with failover, capability capping, and native Anthropic/OpenAI/Gemini output.

Built on CLIProxyAPI Plugin ABI v2 (`cliproxy_plugin_init_v2`, schema v16).

## Build

```bash
CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -o dist/reasoning-auto.$(go env GOOS | sed 's/darwin/dylib/;s/linux/so/;s/windows/dll/') .
```

## Test

```bash
go test -race ./...
go vet ./...
```

## License

MIT

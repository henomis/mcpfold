# mcpfold

[![CI](https://github.com/henomis/mcpfold/actions/workflows/checks.yml/badge.svg)](https://github.com/henomis/mcpfold/actions/workflows/checks.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/henomis/mcpfold.svg)](https://pkg.go.dev/github.com/henomis/mcpfold)

Code mode for MCP in Go. mcpfold serves a whole tool API to an LLM through two MCP tools:

- `search` finds tools by keyword and returns their TypeScript declarations.
- `execute` runs JavaScript that calls the tools as `tools.<name>(input)` in a sandbox. Only the return value and the logs go back to the model.

The model reads short types instead of long JSON schemas, and the data between tool calls never passes through its context.

Full guide: https://simonevellei.com/mcpfold/docs.html

## Install

```sh
go get github.com/henomis/mcpfold
```

Go 1.26 or later.

## Server mode

Serve typed Go functions. Schemas come from the types; descriptions from `jsonschema` struct tags.

```go
type addInput struct {
	A float64 `json:"a" jsonschema:"first number"`
	B float64 `json:"b" jsonschema:"second number"`
}

s := mcpfold.New(&mcp.Implementation{Name: "demo", Version: "0.1.0"}, quickjs.New())
s.Add(mcpfold.NewTool("add", "Add two numbers.",
	func(_ context.Context, in addInput) (float64, error) { return in.A + in.B, nil }))
s.Run(ctx, &mcp.StdioTransport{})
```

## Proxy mode

Put code mode in front of an MCP server you already have:

```go
cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: exec.Command("my-server")}, nil)
// ...
s := mcpfold.New(impl, quickjs.New())
s.AddUpstream(ctx, cs, "prefix_")
s.Run(ctx, &mcp.StdioTransport{})
```

Try it: `go run ./examples/proxy npx -y @modelcontextprotocol/server-everything`

## Sandbox backends

| Package | Runtime | Memory limit | Use it for |
|---|---|---|---|
| `sandbox/quickjs` | QuickJS on WebAssembly (wazero), no cgo | yes | code you do not trust (the default choice) |
| `sandbox/goja` | goja, pure Go | no | code you trust, lighter runtime |

Scripts get only `tools` and `console`: no filesystem, network, environment or processes. Every run is limited in time, tool calls, output size and (quickjs) memory; set the limits with `mcpfold.WithLimits`. Pass `mcp.ServerOptions` (instructions, logger, keepalive) with `mcpfold.WithServerOptions`. With a `Logger`, mcpfold logs each search and execute run (duration, tool calls, error, limit hit), failing tool calls and upstream setup; script code and successful tool calls go to Debug. Over stdio, log to stderr: stdout carries the protocol.

## Develop

```sh
make check   # formatting, vet, tests with -race
make lint    # golangci-lint, as the CI does
make site    # serve web/ on http://localhost:8000
```

The website in `web/` is deployed to GitHub Pages on each push to `main`.

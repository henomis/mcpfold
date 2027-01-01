<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/mcpocus-logo-dark.svg">
    <img src="web/mcpocus-logo.svg" alt="mcpocus" width="336">
  </picture>
</h1>

[![CI](https://github.com/henomis/mcpocus/actions/workflows/checks.yml/badge.svg)](https://github.com/henomis/mcpocus/actions/workflows/checks.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/henomis/mcpocus.svg)](https://pkg.go.dev/github.com/henomis/mcpocus)

Code mode for MCP in Go. mcpocus serves a whole tool API to an LLM through two MCP tools:

- `search` finds tools by keyword and returns their TypeScript declarations.
- `execute` runs JavaScript that calls the tools as `tools.<name>(input)` in a sandbox. Only the return value and the logs go back to the model.

The model reads short types instead of long JSON schemas, and the data between tool calls never passes through its context.

The name is hocus-pocus, for MCP, with "mcp" in the first three letters. Your tools stay up one sleeve until the model searches for them, and its script does the trick inside a locked box: the sandbox.

Full guide: https://simonevellei.com/mcpocus/docs.html

## Install

```sh
go get github.com/henomis/mcpocus
```

Go 1.26 or later.

## Server mode

Serve typed Go functions. Schemas come from the types; descriptions from `jsonschema` struct tags.

```go
type addInput struct {
	A float64 `json:"a" jsonschema:"first number"`
	B float64 `json:"b" jsonschema:"second number"`
}

s := mcpocus.New(&mcp.Implementation{Name: "demo", Version: "0.1.0"}, quickjs.New())
s.Add(mcpocus.NewTool("add", "Add two numbers.",
	func(_ context.Context, in addInput) (float64, error) { return in.A + in.B, nil }))
s.Run(ctx, &mcp.StdioTransport{})
```

## Proxy mode

Put code mode in front of an MCP server you already have:

```go
cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: exec.Command("my-server")}, nil)
// ...
s := mcpocus.New(impl, quickjs.New())
s.AddUpstream(ctx, cs, "prefix_")
s.Run(ctx, &mcp.StdioTransport{})
```

The same in a small program: `go run ./examples/proxy npx -y @modelcontextprotocol/server-everything`.

## The mcpocus command

The `mcpocus` command does proxy mode with no Go code. Download it from the [releases](https://github.com/henomis/mcpocus/releases) (Linux, macOS and Windows; x86_64 and arm64), or install it with Go:

```sh
go install github.com/henomis/mcpocus/cmd/mcpocus@latest
```

```sh
mcpocus npx -y @modelcontextprotocol/server-everything            # one stdio upstream, served over stdio
mcpocus -upstream 'fs_=npx -y @modelcontextprotocol/server-filesystem /tmp' \
        -upstream 'gh_=https://example.com/mcp' -header 'Authorization: Bearer TOKEN' \
        -transport http -addr :8080                                # several upstreams, served over HTTP
```

An `-upstream` is `[prefix=]target`: a command (stdio), an `http(s)://` URL (streamable HTTP) or an `sse+http(s)://` URL (SSE). Other flags pick the sandbox, the limits, the log level and the instructions: `mcpocus -h` lists them. The instructions mcpocus sends to clients list each upstream with its server name and tool prefix, after the `-instructions` text, so the model can tell the upstreams apart. `-upstream-instructions` also copies each upstream's own instructions into the list; it is off by default, as they name the tools without the prefix and can be long.

To try it, add `mcpocus npx -y @modelcontextprotocol/server-everything` to your MCP client as a stdio server and ask the prompt below. server-everything needs Node.js 24 or later.

```text
Echo back "hello from code mode", then add up the numbers
from 1 to 10 using only the tool that sums two numbers, one pair at a time.
Tell me the echo and the total.
```

The model should find the tools on its own and do the nine additions in one script, so the partial sums never pass through its context. The answer is the echoed message and a total of 55.

With Docker:

```sh
docker build -t mcpocus .
docker run -i --rm mcpocus -upstream https://example.com/mcp                 # served over stdio
docker run --rm -p 8080:8080 mcpocus -transport http -addr :8080 -upstream https://example.com/mcp
```

The image has only `mcpocus`. For a stdio upstream, build an image `FROM` it that also has the upstream's command.

## Sandbox backends

| Package | Runtime | Memory limit | Use it for |
|---|---|---|---|
| `sandbox/quickjs` | QuickJS on WebAssembly (wazero), no cgo | yes | code you do not trust (the default choice) |
| `sandbox/goja` | goja, pure Go | no | code you trust, lighter runtime |

Scripts get only `tools` and `console`: no filesystem, network, environment or processes. Every run is limited in time, tool calls, output size and (quickjs) memory; set the limits with `mcpocus.WithLimits`. Pass `mcp.ServerOptions` (instructions, logger, keepalive) with `mcpocus.WithServerOptions`. With a `Logger`, mcpocus logs each search and execute run (duration, tool calls, error, limit hit), failing tool calls and upstream setup; script code and successful tool calls go to Debug. Over stdio, log to stderr: stdout carries the protocol.

## Develop

```sh
make check   # formatting, vet, tests with -race
make lint    # golangci-lint, as the CI does
make build   # the mcpocus command, into ./mcpocus
make docker  # the mcpocus Docker image
make snapshot  # dry-run a release into dist/ with GoReleaser (in Docker), nothing published
make site    # serve web/ on http://localhost:8000
```

The website in `web/` is deployed to GitHub Pages on each push to `main`. Pushing a tag such as `v0.1.0` releases the `mcpocus` command with GoReleaser (`.goreleaser.yaml`); a tag such as `v0.1.0-rc.1` is a pre-release.

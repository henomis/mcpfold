// Command proxy wraps an upstream stdio MCP server in code mode.
//
//	proxy <command> [args...]
//
// For example: go run ./examples/proxy npx -y @modelcontextprotocol/server-everything
package main

import (
	"context"
	"log"
	"os"
	"os/exec"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/henomis/mcpfold"
	"github.com/henomis/mcpfold/sandbox/quickjs"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: proxy <command> [args...]")
	}
	ctx := context.Background()

	client := mcp.NewClient(&mcp.Implementation{Name: "mcpfold-proxy", Version: "0.1.0"}, nil)
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: exec.Command(os.Args[1], os.Args[2:]...)}, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = cs.Close() }()

	s := mcpfold.New(&mcp.Implementation{Name: "proxy", Version: "0.1.0"}, quickjs.New())
	if err := s.AddUpstream(ctx, cs, ""); err != nil {
		log.Fatal(err)
	}
	if err := s.Run(ctx, &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

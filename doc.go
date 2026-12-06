// Package mcpfold serves Go tools to an LLM through "code mode": instead of one
// MCP tool per function, the server exposes two tools.
//
//   - search: find tools by keyword; returns compact TypeScript declarations.
//   - execute: run model-written JavaScript in a sandbox; the code calls the
//     tools as tools.<name>(input). Only the return value and logs go back.
//
// Scripts run in a sandbox backend: sandbox/quickjs (QuickJS on wazero, memory
// limit, use it for untrusted code) or sandbox/goja (pure Go, lighter, no memory limit).
//
// Usage:
//
//	s := mcpfold.New(&mcp.Implementation{Name: "demo", Version: "0.1.0"}, quickjs.New())
//	s.Add(mcpfold.NewTool("add", "Add two numbers.", add))
//	s.Run(ctx, &mcp.StdioTransport{})
package mcpfold

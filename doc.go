// Copyright 2026 Simone Vellei
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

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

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

package mcpfold_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/henomis/mcpfold"
	"github.com/henomis/mcpfold/sandbox"
)

type weatherOut struct {
	City  string  `json:"city"`
	TempC float64 `json:"tempC"`
}

// upstream starts a plain MCP server with three tools and returns a client session to it.
func upstream(t *testing.T) *mcp.ClientSession {
	t.Helper()

	ctx := context.Background()
	up := mcp.NewServer(&mcp.Implementation{Name: "up", Version: "0"}, nil)
	mcp.AddTool(up, &mcp.Tool{Name: "get-weather", Description: "Weather for a city."},
		func(_ context.Context, _ *mcp.CallToolRequest, in struct {
			City string `json:"city"`
		},
		) (*mcp.CallToolResult, weatherOut, error) {
			return nil, weatherOut{in.City, 21}, nil
		})
	mcp.AddTool(up, &mcp.Tool{Name: "fail", Description: "Always fails."},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return nil, nil, errors.New("upstream boom")
		})
	up.AddTool(&mcp.Tool{Name: "json_text", Description: "Returns JSON as text.", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"n":1}`}}}, nil
		})

	st, ct := mcp.NewInMemoryTransports()

	ss, err := up.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ss.Close() })

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "proxy", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = cs.Close() })

	return cs
}

func TestProxy(t *testing.T) {
	for name, sb := range backends {
		t.Run(name, func(t *testing.T) { testProxy(t, sb) })
	}
}

func testProxy(t *testing.T, sb sandbox.Sandbox) {
	ctx := context.Background()

	s := mcpfold.New(&mcp.Implementation{Name: "p", Version: "0"}, sb)
	if err := s.AddUpstream(ctx, upstream(t), "up_"); err != nil {
		t.Fatal(err)
	}

	cs := connectServer(t, s)

	out, _ := call(t, cs, "search", map[string]any{"query": "weather"})

	want := "declare const tools: {\n  /** Weather for a city. */\n  \"up_get-weather\"(input: { city: string }): { city: string; tempC: number };\n};"
	if out != want {
		t.Errorf("search:\n%s\nwant\n%s", out, want)
	}

	out, isErr := call(t, cs, "execute", map[string]any{"code": `
		const w = tools["up_get-weather"]({city: "Rome"});
		let msg = "";
		try { tools.up_fail({}) } catch (e) { msg = e.message }
		return [w.tempC, tools.up_json_text().n, msg];`})
	if isErr || !strings.HasPrefix(out, `{"result":[21,1,"tools.up_fail: `) || !strings.Contains(out, "upstream boom") {
		t.Errorf("execute: %s (isErr=%v)", out, isErr)
	}
}

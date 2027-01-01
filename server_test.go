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

package mcpocus_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/henomis/mcpocus"
	"github.com/henomis/mcpocus/sandbox"
	"github.com/henomis/mcpocus/sandbox/goja"
	"github.com/henomis/mcpocus/sandbox/quickjs"
)

// backends runs the MCP-level tests against every sandbox, not only the conformance suite.
var backends = map[string]sandbox.Sandbox{"goja": goja.New(), "quickjs": quickjs.New()}

type addIn struct {
	A float64 `json:"a"`
	B float64 `json:"b"`
}

func connect(t *testing.T, sb sandbox.Sandbox) *mcp.ClientSession {
	t.Helper()

	s := mcpocus.New(&mcp.Implementation{Name: "test", Version: "0"}, sb)
	s.Add(
		mcpocus.NewTool("add", "Add two numbers.", func(_ context.Context, in addIn) (float64, error) { return in.A + in.B, nil }),
		mcpocus.NewTool("weather", "Weather for a city.", func(_ context.Context, in struct {
			City string `json:"city"`
		},
		) (string, error) {
			return "sunny in " + in.City, nil
		}),
	)

	return connectServer(t, s)
}

func connectServer(t *testing.T, s *mcpocus.Server) *mcp.ClientSession {
	t.Helper()

	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()

	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ss.Close() })

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = cs.Close() })

	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}

	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func TestServerEndToEnd(t *testing.T) {
	for name, sb := range backends {
		t.Run(name, func(t *testing.T) { testServerEndToEnd(t, sb) })
	}
}

func testServerEndToEnd(t *testing.T, sb sandbox.Sandbox) {
	cs := connect(t, sb)

	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(list.Tools) != 2 {
		t.Fatalf("want only search and execute, got %d tools", len(list.Tools))
	}

	out, _ := call(t, cs, "search", map[string]any{"query": "weather"})

	want := "declare const tools: {\n  /** Weather for a city. */\n  weather(input: { city: string }): string;\n};"
	if out != want {
		t.Errorf("search:\n%s\nwant\n%s", out, want)
	}

	out, isErr := call(t, cs, "execute", map[string]any{"code": `
		const s = tools.add({a: 2, b: 3});
		console.log("sum", s);
		return [s, tools.weather({city: "Rome"})];`})
	if isErr || out != `{"result":[5,"sunny in Rome"],"logs":["sum 5"]}` {
		t.Errorf("execute: %s (isErr=%v)", out, isErr)
	}

	out, isErr = call(t, cs, "execute", map[string]any{"code": `console.log("hi"); tools.nope()`})
	if !isErr || !strings.Contains(out, "Error:") || !strings.Contains(out, "Logs:\nhi") {
		t.Errorf("execute error: %s (isErr=%v)", out, isErr)
	}
}

func TestSearchEmptyQuerySaysMore(t *testing.T) {
	s := mcpocus.New(&mcp.Implementation{Name: "test", Version: "0"}, goja.New())
	for i := range 12 {
		s.Add(mcpocus.NewTool(fmt.Sprintf("t%d", i), "", func(context.Context, struct{}) (int, error) { return i, nil }))
	}

	cs := connectServer(t, s)

	out, _ := call(t, cs, "search", map[string]any{"query": ""})
	if !strings.HasSuffix(out, "\n// 2 more matching tools: use detail \"names\" to list them all.") {
		t.Errorf("search: %s", out)
	}

	out, isErr := call(t, cs, "search", map[string]any{"query": "", "detail": "names"})
	if isErr || strings.Count(out, "\n") != 11 || !strings.HasSuffix(out, "\nt11") {
		t.Errorf("search names: %s (isErr=%v)", out, isErr)
	}

	// A keyword matching all 12 tools: full still caps at 10, names lists them all.
	if out, _ = call(t, cs, "search", map[string]any{"query": "t"}); !strings.HasSuffix(out, "\n// 2 more matching tools: use detail \"names\" to list them all.") {
		t.Errorf("search keyword: %s", out)
	}

	if out, _ = call(t, cs, "search", map[string]any{"query": "t", "detail": "names"}); strings.Count(out, "\n") != 11 || !strings.HasSuffix(out, "\nt11") {
		t.Errorf("search keyword names: %s", out)
	}

	if out, isErr = call(t, cs, "search", map[string]any{"query": "", "detail": "bogus"}); !isErr {
		t.Errorf("search bogus detail: %s", out)
	}
}

func TestSearchNamesSummary(t *testing.T) {
	s := mcpocus.New(&mcp.Implementation{Name: "test", Version: "0"}, goja.New())
	noop := func(context.Context, struct{}) (int, error) { return 0, nil }
	s.Add(
		mcpocus.NewTool("a_line", "Current weather.\r\nMore text.", noop),
		mcpocus.NewTool("b_sentence", "Current weather. Uses the city name.", noop),
		mcpocus.NewTool("c_long", strings.Repeat("é", 150), noop),
		mcpocus.NewTool("d_exact", strings.Repeat("a", 100), noop),
		mcpocus.NewTool("e_abbrev", "Weather, e.g. rain or wind. Uses the city name.", noop),
		mcpocus.NewTool("f_lower", "Rome vs. Lima climate. status: soc and more.", noop),
	)
	out, _ := call(t, connectServer(t, s), "search", map[string]any{"query": "", "detail": "names"})

	want := "a_line: Current weather.\nb_sentence: Current weather.\nc_long: " + strings.Repeat("é", 99) + "…\nd_exact: " + strings.Repeat("a", 100) +
		"\ne_abbrev: Weather, e.g. rain or wind.\nf_lower: Rome vs. Lima climate."
	if out != want {
		t.Errorf("search names:\n got %q\nwant %q", out, want)
	}
}

func TestExecuteErrorText(t *testing.T) {
	for name, sb := range backends {
		t.Run(name, func(t *testing.T) {
			cs := connect(t, sb)

			out, isErr := call(t, cs, "execute", map[string]any{"code": `tools.add({a: 1, b: 2}); throw new Error("x")`})
			if !isErr || !strings.HasPrefix(out, "Error: x") || !strings.Contains(out, "are not undone") {
				t.Errorf("after a call: %q", out)
			}

			out, _ = call(t, cs, "execute", map[string]any{"code": `throw new Error("x")`})
			if strings.Contains(out, "are not undone") {
				t.Errorf("without calls: %q", out)
			}
		})
	}
}

func TestWithServerOptions(t *testing.T) {
	s := mcpocus.New(&mcp.Implementation{Name: "test", Version: "0"}, goja.New(),
		mcpocus.WithServerOptions(&mcp.ServerOptions{Instructions: "search first"}))
	if got := connectServer(t, s).InitializeResult().Instructions; got != "search first" {
		t.Errorf("instructions: %q", got)
	}
}

func TestLogging(t *testing.T) {
	var buf bytes.Buffer

	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{
		Level: slog.LevelDebug,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey || a.Key == "duration" {
				return slog.Attr{} // not deterministic
			}

			return a
		},
	}))

	s := mcpocus.New(&mcp.Implementation{Name: "test", Version: "0"}, goja.New(),
		mcpocus.WithServerOptions(&mcp.ServerOptions{Logger: logger}),
		mcpocus.WithLimits(sandbox.Limits{MaxToolCalls: 1}))
	if err := s.AddUpstream(context.Background(), upstream(t), "up_"); err != nil {
		t.Fatal(err)
	}

	cs := connectServer(t, s)
	call(t, cs, "search", map[string]any{"query": "weather"})
	call(t, cs, "execute", map[string]any{"code": `return tools["up_get-weather"]({city: "Rome"})`})
	call(t, cs, "execute", map[string]any{"code": `try { tools.up_fail({}) } catch {} tools.up_fail({})`})

	for _, want := range []string{
		`level=INFO msg="upstream added" upstream=up prefix=up_ tools=3`,
		`level=INFO msg=search query=weather detail=full matches=1`,
		`level=DEBUG msg="execute code" run=1 code="return tools[\"up_get-weather\"]({city: \"Rome\"})"`,
		`level=DEBUG msg="tool call" run=1 call=1 tool=up_get-weather args="{\"city\":\"Rome\"}"`,
		"level=INFO msg=execute run=1 calls=1\n", // the successful run: no error attribute
		`level=WARN msg="tool call" run=2 call=1 tool=up_fail args={} error="upstream boom"`,
		`level=INFO msg=execute run=2 calls=1 error=`,
		`limit=true`,
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, buf.String())
		}
	}
}

func TestToolAnnotations(t *testing.T) {
	list, err := connect(t, goja.New()).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, tool := range list.Tools {
		a := tool.Annotations
		if a == nil || a.DestructiveHint == nil || a.OpenWorldHint == nil {
			t.Fatalf("%s: missing hints: %+v", tool.Name, a)
		}

		safe := tool.Name == mcpocus.SearchToolName
		if a.ReadOnlyHint != safe || a.IdempotentHint != safe || *a.DestructiveHint == safe || *a.OpenWorldHint == safe {
			t.Errorf("%s: wrong hints: %+v", tool.Name, a)
		}
	}
}

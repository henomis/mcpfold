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

package main

import (
	"context"
	"reflect"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// connectTo returns a client session to an in-memory server with the given name and instructions.
func connectTo(t *testing.T, name, instructions string) *mcp.ClientSession {
	t.Helper()

	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	srv := mcp.NewServer(&mcp.Implementation{Name: name, Version: "0"}, &mcp.ServerOptions{Instructions: instructions})

	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ss.Close() })

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = cs.Close() })

	return cs
}

func TestBuildInstructions(t *testing.T) {
	ups := []upstream{
		{prefix: "gh_", kind: "http", target: "https://h/mcp"},
		{kind: "stdio", argv: []string{"fs-server"}},
		{prefix: "x_", kind: "http", target: "https://h/mcp?key=SECRET"},
		{prefix: "m_", kind: "stdio", argv: []string{"m"}},
	}
	sessions := []*mcp.ClientSession{
		connectTo(t, "github", "Issues and PRs.\nUse owner/repo."),
		connectTo(t, "files", ""),
		connectTo(t, "", "Unnamed."),             // no server name: must not fall back to the URL
		connectTo(t, "multi\n- fake:  line", ""), // a name cannot add a line of its own
	}

	const list = "\n\nThe tools of these MCP servers are reached through search and execute:"
	for _, tc := range []struct {
		withUpstream bool
		want         string
	}{
		{false, "Be brief." + list + `
- github: tools named gh_*
- files: tools with no prefix
- upstream 3: tools named x_*
- multi - fake: line: tools named m_*`},
		{true, "Be brief." + list + `
- github: tools named gh_*. Its instructions:
  Issues and PRs.
  Use owner/repo.
- files: tools with no prefix
- upstream 3: tools named x_*. Its instructions:
  Unnamed.
- multi - fake: line: tools named m_*`},
	} {
		if got := buildInstructions("  Be brief. ", ups, sessions, tc.withUpstream); got != tc.want {
			t.Errorf("withUpstream=%v got:\n%s\nwant:\n%s", tc.withUpstream, got, tc.want)
		}
	}
}

func TestParseUpstream(t *testing.T) {
	for spec, want := range map[string]upstream{
		"npx -y server":                 {kind: "stdio", argv: []string{"npx", "-y", "server"}},
		"fs_=npx -y server /tmp":        {prefix: "fs_", kind: "stdio", argv: []string{"npx", "-y", "server", "/tmp"}},
		"https://h/mcp?a=b":             {kind: "http", target: "https://h/mcp?a=b"},
		"gh_=https://h/mcp?a=b":         {prefix: "gh_", kind: "http", target: "https://h/mcp?a=b"},
		"old.=sse+http://localhost/sse": {prefix: "old.", kind: "sse", target: "http://localhost/sse"},
	} {
		got, err := parseUpstream(spec)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("parseUpstream(%q) = %+v, %v; want %+v", spec, got, err, want)
		}
	}

	for _, spec := range []string{"", "  ", "p_="} {
		if _, err := parseUpstream(spec); err == nil {
			t.Errorf("parseUpstream(%q): want error", spec)
		}
	}
}

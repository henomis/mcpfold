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

// Package sandboxtest is the conformance suite every sandbox backend must pass.
package sandboxtest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/henomis/mcpfold/sandbox"
)

var bindings = map[string]sandbox.Func{
	"echo": func(_ context.Context, a json.RawMessage) (json.RawMessage, error) { return a, nil },
	"fail": func(context.Context, json.RawMessage) (json.RawMessage, error) { return nil, errors.New("boom") },
	"wait": func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	},
	"panic": func(context.Context, json.RawMessage) (json.RawMessage, error) { panic("oops") },
}

// Limits small enough for the limit tests to hit them fast.
const (
	shortTimeout = 100 * time.Millisecond
	cancelAfter  = 50 * time.Millisecond
	fewToolCalls = 3
	fewBytes     = 100
)

// hostNames are globals of a host runtime that a script must not see.
var hostNames = []string{"require", "process", "std", "os"}

// runFunc runs code in the sandbox under test with the test bindings.
type runFunc func(t *testing.T, code string, l sandbox.Limits) (sandbox.Result, error)

// Run checks sb: results, logs, tool errors, every limit, cancellation,
// and no host access.
func Run(t *testing.T, sb sandbox.Sandbox) {
	run := func(t *testing.T, code string, l sandbox.Limits) (sandbox.Result, error) {
		t.Helper()
		return sb.Run(context.Background(), code, bindings, l)
	}

	testResults(t, run)
	testErrors(t, run)
	testErrorLine(t, run)
	testLimits(t, run)
	testCancel(t, sb)
	testIsolation(t, run)
}

func testResults(t *testing.T, run runFunc) {
	t.Run("return logs and tools", func(t *testing.T) {
		res, err := run(t, `
			const r = tools.echo({n: 2, s: "héllo ✓"});
			console.log("got", r);
			return {double: r.n * 2, s: r.s};`, sandbox.Limits{})
		if err != nil {
			t.Fatal(err)
		}

		if string(res.Value) != `{"double":4,"s":"héllo ✓"}` {
			t.Errorf("value = %s", res.Value)
		}

		if len(res.Logs) != 1 || res.Logs[0] != `got {"n":2,"s":"héllo ✓"}` {
			t.Errorf("logs = %q", res.Logs)
		}
	})

	t.Run("no return gives no value", func(t *testing.T) {
		res, err := run(t, `tools.echo(1)`, sandbox.Limits{})
		if err != nil || res.Value != nil {
			t.Errorf("value = %s, err = %v", res.Value, err)
		}
	})

	t.Run("async return is awaited", func(t *testing.T) {
		res, err := run(t, `return (async () => tools.echo(1) + 1)()`, sandbox.Limits{})
		if err != nil || string(res.Value) != "2" {
			t.Errorf("value = %s, err = %v", res.Value, err)
		}

		_, err = run(t, `return (async () => { throw new Error("late") })()`, sandbox.Limits{})
		if err == nil || !strings.Contains(err.Error(), "late") {
			t.Errorf("rejected promise: err = %v", err)
		}
	})

	t.Run("return value follows JSON.stringify", func(t *testing.T) {
		res, err := run(t, `return {avg: 0/0, f: () => 1}`, sandbox.Limits{})
		if err != nil || string(res.Value) != `{"avg":null}` {
			t.Errorf("value = %s, err = %v", res.Value, err)
		}
	})
}

func testErrors(t *testing.T, run runFunc) {
	t.Run("tool error is catchable", func(t *testing.T) {
		res, err := run(t, `try { tools.fail({}) } catch (e) { return e.message }`, sandbox.Limits{})
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(res.Value), "tools.fail: boom") {
			t.Errorf("value = %s", res.Value)
		}
	})

	t.Run("tool panic becomes error", func(t *testing.T) {
		_, err := run(t, `tools.panic({})`, sandbox.Limits{})
		if err == nil || !strings.Contains(err.Error(), "tool panicked: oops") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("script error keeps logs", func(t *testing.T) {
		res, err := run(t, `console.log("before"); nope();`, sandbox.Limits{})
		if err == nil || !strings.Contains(err.Error(), "nope") {
			t.Errorf("err = %v", err)
		}

		if len(res.Logs) != 1 {
			t.Errorf("logs = %q", res.Logs)
		}
	})

	t.Run("syntax error", func(t *testing.T) {
		if _, err := run(t, `return (`, sandbox.Limits{}); err == nil {
			t.Error("want error")
		}
	})

	t.Run("deep recursion is an error, not a crash", func(t *testing.T) {
		if _, err := run(t, `function f(){ return f() } f()`, sandbox.Limits{}); err == nil {
			t.Fatal("want error")
		}

		if _, err := run(t, `return 1`, sandbox.Limits{}); err != nil {
			t.Fatalf("next run broken: %v", err)
		}
	})
}

func testErrorLine(t *testing.T, run runFunc) {
	t.Run("uncaught error has the script line", func(t *testing.T) {
		for code, line := range map[string]string{
			"tools.fail({})": "script.js:1:",
			"tools.echo(1);\n\ntools.fail({}); // last": "script.js:3:",
		} {
			_, err := run(t, code, sandbox.Limits{})
			if err == nil || !strings.HasPrefix(err.Error(), "Error: tools.fail: boom") ||
				!strings.Contains(err.Error(), line) {
				t.Errorf("%q: want %s, err = %v", code, line, err)
			}
		}
	})
}

func testLimits(t *testing.T, run runFunc) {
	limits := []struct {
		name, code string
		limits     sandbox.Limits
	}{
		{"timeout loop", `while(true){}`, sandbox.Limits{Timeout: shortTimeout}},
		{
			"timeout catch cannot swallow", `while(true){ try { for(;;){} } catch(e) {} }`,
			sandbox.Limits{Timeout: shortTimeout},
		},
		{"timeout in tool", `tools.wait({})`, sandbox.Limits{Timeout: shortTimeout}},
		{
			"tool calls", `for (let i=0;i<10;i++) { try { tools.echo(i) } catch(e) {} }`,
			sandbox.Limits{MaxToolCalls: fewToolCalls},
		},
		{
			"log bytes", `for(;;) { try { console.log("xxxxxxxxxx") } catch(e) {} }`,
			sandbox.Limits{MaxOutputBytes: fewBytes},
		},
		{"value bytes", `return "x".repeat(1000)`, sandbox.Limits{MaxOutputBytes: fewBytes}},
	}
	for _, tt := range limits {
		t.Run("limit "+tt.name, func(t *testing.T) {
			_, err := run(t, tt.code, tt.limits)
			if !errors.Is(err, sandbox.ErrLimit) {
				t.Errorf("err = %v, want ErrLimit", err)
			}
		})
	}
}

func testCancel(t *testing.T, sb sandbox.Sandbox) {
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())

		go func() { time.Sleep(cancelAfter); cancel() }()

		_, err := sb.Run(ctx, `while(true){}`, nil, sandbox.Limits{})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
	})
}

func testIsolation(t *testing.T, run runFunc) {
	t.Run("no host access", func(t *testing.T) {
		for _, name := range slices.Concat(hostNames, []string{
			"fetch", "XMLHttpRequest", "setTimeout", "setInterval", "Deno", "Bun", "module", "__dirname", "print",
		}) {
			res, err := run(t, "return typeof "+name, sandbox.Limits{})
			if err != nil {
				t.Fatal(err)
			}

			if string(res.Value) != `"undefined"` {
				t.Errorf("typeof %s = %s", name, res.Value)
			}
		}

		res, err := run(t, `return Object.getOwnPropertyNames(tools.echo.constructor("return this")())`, sandbox.Limits{})
		if err != nil {
			t.Fatal(err)
		}

		for _, bad := range slices.Concat(hostNames, []string{"exec", "__mcpfold_call"}) {
			if strings.Contains(string(res.Value), `"`+bad+`"`) {
				t.Errorf("global exposes %s: %s", bad, res.Value)
			}
		}
	})
}

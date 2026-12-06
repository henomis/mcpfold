// Package sandboxtest is the conformance suite every sandbox backend must pass.
package sandboxtest

import (
	"context"
	"encoding/json"
	"errors"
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

// Run checks sb against the rules in plan.md: results, logs, tool errors,
// every limit, cancellation, and no host access.
func Run(t *testing.T, sb sandbox.Sandbox) {
	run := func(t *testing.T, code string, l sandbox.Limits) (sandbox.Result, error) {
		t.Helper()
		return sb.Run(context.Background(), code, bindings, l)
	}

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
		if _, err := run(t, `return (async () => { throw new Error("late") })()`, sandbox.Limits{}); err == nil || !strings.Contains(err.Error(), "late") {
			t.Errorf("rejected promise: err = %v", err)
		}
	})

	t.Run("return value follows JSON.stringify", func(t *testing.T) {
		res, err := run(t, `return {avg: 0/0, f: () => 1}`, sandbox.Limits{})
		if err != nil || string(res.Value) != `{"avg":null}` {
			t.Errorf("value = %s, err = %v", res.Value, err)
		}
	})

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

	limits := []struct {
		name, code string
		limits     sandbox.Limits
	}{
		{"timeout loop", `while(true){}`, sandbox.Limits{Timeout: 100 * time.Millisecond}},
		{"timeout catch cannot swallow", `while(true){ try { for(;;){} } catch(e) {} }`, sandbox.Limits{Timeout: 100 * time.Millisecond}},
		{"timeout in tool", `tools.wait({})`, sandbox.Limits{Timeout: 100 * time.Millisecond}},
		{"tool calls", `for (let i=0;i<10;i++) { try { tools.echo(i) } catch(e) {} }`, sandbox.Limits{MaxToolCalls: 3}},
		{"log bytes", `for(;;) { try { console.log("xxxxxxxxxx") } catch(e) {} }`, sandbox.Limits{MaxOutputBytes: 100}},
		{"value bytes", `return "x".repeat(1000)`, sandbox.Limits{MaxOutputBytes: 100}},
	}
	for _, tt := range limits {
		t.Run("limit "+tt.name, func(t *testing.T) {
			_, err := run(t, tt.code, tt.limits)
			if !errors.Is(err, sandbox.ErrLimit) {
				t.Errorf("err = %v, want ErrLimit", err)
			}
		})
	}

	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		go func() { time.Sleep(50 * time.Millisecond); cancel() }()
		_, err := sb.Run(ctx, `while(true){}`, nil, sandbox.Limits{})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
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

	t.Run("no host access", func(t *testing.T) {
		for _, name := range []string{
			"require", "process", "fetch", "XMLHttpRequest", "setTimeout", "setInterval",
			"Deno", "Bun", "module", "__dirname", "std", "os", "print",
		} {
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
		for _, bad := range []string{"require", "process", "std", "os", "exec", "__mcpfold_call"} {
			if strings.Contains(string(res.Value), `"`+bad+`"`) {
				t.Errorf("global exposes %s: %s", bad, res.Value)
			}
		}
	})
}

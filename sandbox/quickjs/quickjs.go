// Package quickjs is a hardened JavaScript sandbox backend: QuickJS compiled to
// WebAssembly (github.com/fastschema/qjs) running on wazero. No cgo.
//
// Each run gets a fresh wasm instance with:
//   - a hard memory cap (Limits.MaxMemoryBytes) enforced on wasm linear memory;
//   - no env, no sockets, stdout/stderr discarded;
//   - as its filesystem only an empty, read-only temp dir (qjs always mounts one);
//   - the QuickJS std/os/bjson globals, print and timers removed;
//   - sleeps and timers (still reachable via import("qjs:os")) abort the run.
//
// Scripts get `tools` (one sync function per binding) and `console`.
package quickjs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/fastschema/qjs"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"

	"github.com/henomis/mcpfold/sandbox"
)

// Sandbox runs JavaScript in a fresh QuickJS wasm instance per call.
type Sandbox struct{}

// New returns a QuickJS sandbox.
func New() *Sandbox { return &Sandbox{} }

// qjs compiles its module into package globals on first use, without guarding reads.
// shortcut: this also means the first qjs.New in the process fixes CloseOnContextDone;
// any other qjs user in the same process must set it too, or timeouts stop working.
var newMu sync.Mutex

const prelude = `(() => {
	const call = globalThis.__mcpfold_call, log = globalThis.__mcpfold_log;
	for (const k of ["__mcpfold_call", "__mcpfold_log", "std", "os", "bjson", "print", "scriptArgs",
		"setTimeout", "clearTimeout", "setInterval", "clearInterval"]) delete globalThis[k];
	const fmt = a => {
		if (typeof a === "string") return a;
		try { const s = JSON.stringify(a); return s === undefined ? String(a) : s } catch (e) { return String(a) }
	};
	const c = (...a) => { log(a.map(fmt).join(" ")) };
	globalThis.console = Object.freeze({ log: c, info: c, warn: c, error: c, debug: c });
	const tools = {};
	for (const name of NAMES) tools[name] = input => {
		const r = JSON.parse(call(name, JSON.stringify(input === undefined ? null : input)));
		if ("error" in r) throw new Error(r.error);
		return r.ok;
	};
	globalThis.tools = Object.freeze(tools);
})();`

// Run executes code as the body of a function: `return` gives the result.
func (*Sandbox) Run(ctx context.Context, code string, bindings map[string]sandbox.Func, limits sandbox.Limits) (res sandbox.Result, err error) {
	limits = limits.WithDefaults()
	ctx, cancelTimeout := context.WithTimeoutCause(ctx, limits.Timeout,
		fmt.Errorf("%w: script stopped after %s", sandbox.ErrLimit, limits.Timeout))
	defer cancelTimeout()
	// stop ends the run in a way the script cannot catch: wazero closes the module.
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)

	dir, err := emptyDir()
	if err != nil {
		return res, err
	}
	defer removeDir(dir)

	mem := &cappedMemory{limit: uint64(limits.MaxMemoryBytes)}
	wasmCtx := experimental.WithMemoryAllocator(ctx, experimental.MemoryAllocatorFunc(
		func(cp, _ uint64) experimental.LinearMemory {
			mem.buf = make([]byte, 0, cp)
			return mem
		}))
	// qjs:os sleep and timers reach WASI poll_oneoff, whose sleep ignores the context.
	// A dynamic import still loads qjs:os, so abort the call itself.
	wasmCtx = experimental.WithFunctionListenerFactory(wasmCtx, noSleep{})

	// qjs panics instead of returning errors once its module is closed, and
	// sometimes when out of memory. Report the real reason when we know it.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("script crashed (often: recursion too deep): %s", firstLine(fmt.Sprint(r)))
		}
		if err != nil {
			// wazero wraps the listener's panic, so match on the text.
			if strings.Contains(err.Error(), errNoSleep.Error()) {
				err = errNoSleep
			} else if cause := context.Cause(ctx); cause != nil {
				err = cause
			} else if mem.refused || strings.Contains(err.Error(), "out of memory") {
				err = fmt.Errorf("%w: script used more than %d bytes of memory", sandbox.ErrLimit, limits.MaxMemoryBytes)
			}
		}
	}()

	newMu.Lock()
	rt, err := qjs.New(qjs.Option{
		CWD:                dir,
		Context:            wasmCtx,
		CloseOnContextDone: true,
		MemoryLimit:        limits.MaxMemoryBytes,
		Stdout:             io.Discard,
		Stderr:             io.Discard,
	})
	newMu.Unlock()
	if err != nil {
		return res, fmt.Errorf("start quickjs: %w", err)
	}
	defer func() {
		defer func() { _ = recover() }() // Close panics too if the module was closed
		rt.Close()
	}()
	jsCtx := rt.Context()

	outBytes, calls := 0, 0
	jsCtx.SetFunc("__mcpfold_log", func(t *qjs.This) (*qjs.Value, error) {
		line := t.Args()[0].String()
		outBytes += len(line)
		if outBytes > limits.MaxOutputBytes {
			stop(fmt.Errorf("%w: output over %d bytes", sandbox.ErrLimit, limits.MaxOutputBytes))
		} else {
			res.Logs = append(res.Logs, line)
		}
		return t.Context().NewUndefined(), nil
	})
	jsCtx.SetFunc("__mcpfold_call", func(t *qjs.This) (*qjs.Value, error) {
		args := t.Args()
		name := args[0].String()
		reply := func(v any) (*qjs.Value, error) {
			b, _ := json.Marshal(v)
			return t.Context().NewString(string(b)), nil
		}
		fail := func(err error) (*qjs.Value, error) {
			return reply(map[string]string{"error": fmt.Sprintf("tools.%s: %v", name, err)})
		}
		calls++
		if calls > limits.MaxToolCalls {
			err := fmt.Errorf("%w: more than %d tool calls", sandbox.ErrLimit, limits.MaxToolCalls)
			stop(err)
			return fail(err)
		}
		f, ok := bindings[name]
		if !ok {
			return fail(errors.New("no such tool"))
		}
		in := json.RawMessage(args[1].String())
		if !json.Valid(in) {
			return fail(errors.New("arguments are not JSON"))
		}
		out, err := f.Call(ctx, in)
		if err != nil {
			return fail(err)
		}
		if len(out) == 0 {
			return reply(map[string]any{})
		}
		if !json.Valid(out) {
			return fail(errors.New("result is not JSON"))
		}
		return reply(map[string]json.RawMessage{"ok": out})
	})

	namesJSON, _ := json.Marshal(append([]string{}, slices.Sorted(maps.Keys(bindings))...))
	p, err := jsCtx.Eval("prelude.js", qjs.Code(strings.Replace(prelude, "NAMES", string(namesJSON), 1)))
	if err != nil {
		return res, fmt.Errorf("quickjs prelude: %w", err)
	}
	p.Free()

	// Eval waits for a returned Promise, so `return (async () => ...)()` works too.
	v, err := jsCtx.Eval("script.js", qjs.Code("Promise.resolve((function(){\n"+code+"\n})()).then(v => JSON.stringify(v))"))
	if err != nil {
		return res, err
	}
	defer v.Free()
	if !v.IsUndefined() {
		res.Value = json.RawMessage(v.String())
		// The script can replace JSON.stringify, so check what it produced.
		if !json.Valid(res.Value) {
			res.Value = nil
			return res, errors.New("script result is not JSON (was JSON.stringify replaced?)")
		}
		if outBytes+len(res.Value) > limits.MaxOutputBytes {
			res.Value = nil
			return res, fmt.Errorf("%w: return value over %d bytes", sandbox.ErrLimit, limits.MaxOutputBytes)
		}
	}
	return res, nil
}

// emptyDir makes the read-only, empty directory qjs mounts as the guest's "/".
// shortcut: file permissions do not stop root; do not run the host as root.
func emptyDir() (string, error) {
	dir, err := os.MkdirTemp("", "mcpfold-quickjs-")
	if err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		removeDir(dir)
		return "", err
	}
	return dir, nil
}

func removeDir(dir string) {
	_ = os.Chmod(dir, 0o700)
	_ = os.RemoveAll(dir)
}

// cappedMemory backs wasm linear memory and refuses to grow past limit, so
// malloc fails inside QuickJS and the script gets "out of memory".
// QuickJS's own MemoryLimit is not enough: some allocations bypass its accounting.
type cappedMemory struct {
	limit   uint64
	buf     []byte
	refused bool
}

func (m *cappedMemory) Reallocate(size uint64) []byte {
	if size > m.limit {
		m.refused = true
		return nil
	}
	if size > uint64(cap(m.buf)) {
		nb := make([]byte, size, min(2*size, m.limit))
		copy(nb, m.buf)
		m.buf = nb
	}
	m.buf = m.buf[:size]
	return m.buf
}

func (m *cappedMemory) Free() { m.buf = nil }

var errNoSleep = errors.New("sleep and timers are not available in the sandbox")

// noSleep aborts every WASI poll_oneoff call (only sleeps and timers use it).
type noSleep struct{}

func (noSleep) NewFunctionListener(def api.FunctionDefinition) experimental.FunctionListener {
	if def.Name() != "poll_oneoff" {
		return nil
	}
	return noSleep{}
}

func (noSleep) Before(context.Context, api.Module, api.FunctionDefinition, []uint64, experimental.StackIterator) {
	panic(errNoSleep)
}
func (noSleep) After(context.Context, api.Module, api.FunctionDefinition, []uint64) {}
func (noSleep) Abort(context.Context, api.Module, api.FunctionDefinition, error)    {}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

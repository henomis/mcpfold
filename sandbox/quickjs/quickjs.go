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
func (*Sandbox) Run(
	ctx context.Context, code string, bindings map[string]sandbox.Func, limits sandbox.Limits,
) (res sandbox.Result, err error) {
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

	mem := &cappedMemory{limit: uint64(limits.MaxMemoryBytes)} //nolint:gosec // G115: WithDefaults made it positive
	wasmCtx := wasmContext(ctx, mem)

	// qjs panics instead of returning errors once its module is closed, and
	// sometimes when out of memory. Report the real reason when we know it.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("script crashed (often: recursion too deep): %s", firstLine(fmt.Sprint(r)))
		}

		err = explain(ctx, err, mem, limits.MaxMemoryBytes)
	}()

	rt, err := newRuntime(wasmCtx, dir, limits.MaxMemoryBytes)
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
	jsCtx.SetFunc("__mcpfold_call", toolCall(ctx, bindings, func() error {
		calls++
		if calls > limits.MaxToolCalls {
			limitErr := fmt.Errorf("%w: more than %d tool calls", sandbox.ErrLimit, limits.MaxToolCalls)
			stop(limitErr)

			return limitErr
		}

		return nil
	}))

	p, err := jsCtx.Eval("prelude.js", qjs.Code(preludeCode(bindings)))
	if err != nil {
		return res, fmt.Errorf("quickjs prelude: %w", err)
	}

	p.Free()

	// Eval waits for a returned Promise, so `return (async () => ...)()` works too.
	v, err := jsCtx.Eval("script.js",
		// No newline before code, so error line numbers match the script's.
		qjs.Code("Promise.resolve((function(){"+code+"\n})()).then(v => JSON.stringify(v))"))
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

// newRuntime starts a QuickJS runtime in wasmCtx, with dir as its only filesystem.
func newRuntime(wasmCtx context.Context, dir string, maxMemory int) (*qjs.Runtime, error) {
	newMu.Lock()
	defer newMu.Unlock()

	return qjs.New(qjs.Option{
		CWD:                dir,
		Context:            wasmCtx,
		CloseOnContextDone: true,
		MemoryLimit:        maxMemory,
		Stdout:             io.Discard,
		Stderr:             io.Discard,
	})
}

// wasmContext returns ctx with the wasm settings of a run: linear memory backed by mem,
// and every sleep aborted.
func wasmContext(ctx context.Context, mem *cappedMemory) context.Context {
	ctx = experimental.WithMemoryAllocator(ctx, experimental.MemoryAllocatorFunc(
		func(cp, _ uint64) experimental.LinearMemory {
			mem.buf = make([]byte, 0, cp)
			return mem
		}))
	// qjs:os sleep and timers reach WASI poll_oneoff, whose sleep ignores the context.
	// A dynamic import still loads qjs:os, so abort the call itself.
	return experimental.WithFunctionListenerFactory(ctx, noSleep{})
}

// preludeCode returns the prelude with the sorted names of the bindings in place of NAMES.
func preludeCode(bindings map[string]sandbox.Func) string {
	names, err := json.Marshal(append([]string{}, slices.Sorted(maps.Keys(bindings))...))
	if err != nil { // cannot happen: a []string always encodes
		names = []byte("[]")
	}

	return strings.Replace(prelude, "NAMES", string(names), 1)
}

// explain replaces err with the real reason a run failed, when it is known.
func explain(ctx context.Context, err error, mem *cappedMemory, maxMemory int) error {
	switch {
	case err == nil:
		return nil
	// wazero wraps the listener's panic, so match on the text.
	case strings.Contains(err.Error(), errNoSleep.Error()):
		return errNoSleep
	case context.Cause(ctx) != nil:
		return context.Cause(ctx)
	case mem.refused || strings.Contains(err.Error(), "out of memory"):
		return fmt.Errorf("%w: script used more than %d bytes of memory", sandbox.ErrLimit, maxMemory)
	default:
		return err
	}
}

// toolCall returns __mcpfold_call(name, argsJSON), which runs a binding and answers
// {"ok": result}, {} for no result, or {"error": message}. It calls count first:
// an error from count fails the call.
func toolCall(
	ctx context.Context, bindings map[string]sandbox.Func, count func() error,
) func(*qjs.This) (*qjs.Value, error) {
	return func(t *qjs.This) (*qjs.Value, error) {
		args := t.Args()
		name := args[0].String()
		reply := func(v any) *qjs.Value {
			b, err := json.Marshal(v)
			if err != nil { // cannot happen: every reply is built from valid JSON
				b = []byte(`{"error":"tools: reply is not JSON"}`)
			}

			return t.Context().NewString(string(b))
		}
		fail := func(err error) *qjs.Value {
			return reply(map[string]string{"error": fmt.Sprintf("tools.%s: %v", name, err)})
		}

		if err := count(); err != nil {
			return fail(err), nil
		}

		f, ok := bindings[name]
		if !ok {
			return fail(errors.New("no such tool")), nil
		}

		in := json.RawMessage(args[1].String())
		if !json.Valid(in) {
			return fail(errors.New("arguments are not JSON")), nil
		}

		out, err := f.Call(ctx, in)
		if err != nil {
			return fail(err), nil
		}

		if len(out) == 0 {
			return reply(map[string]any{}), nil
		}

		if !json.Valid(out) {
			return fail(errors.New("result is not JSON")), nil
		}

		return reply(map[string]json.RawMessage{"ok": out}), nil
	}
}

// emptyDir makes the read-only, empty directory qjs mounts as the guest's "/".
// shortcut: file permissions do not stop root; do not run the host as root.
func emptyDir() (string, error) {
	dir, err := os.MkdirTemp("", "mcpfold-quickjs-")
	if err != nil {
		return "", err
	}

	// A directory needs its execute bit to be opened: 0500 is the least that works.
	if err = os.Chmod(dir, 0o500); err != nil { //nolint:gosec // G302: read-only directory, see above
		removeDir(dir)
		return "", err
	}

	return dir, nil
}

func removeDir(dir string) {
	_ = os.Chmod(dir, 0o700) //nolint:gosec // G302: owner-only, writable again so RemoveAll can empty it
	_ = os.RemoveAll(dir)
}

// cappedMemory backs wasm linear memory and refuses to grow past limit, so
// malloc fails inside QuickJS and the script gets "out of memory".
// QuickJS's own MemoryLimit is not enough: some allocations bypass its accounting.
// growFactor is how much cappedMemory over-allocates when it grows, so growing is amortized.
const growFactor = 2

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
		nb := make([]byte, size, min(growFactor*size, m.limit))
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

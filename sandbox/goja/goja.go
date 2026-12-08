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

// Package goja is a pure-Go JavaScript sandbox backend built on github.com/dop251/goja.
//
// The runtime has no filesystem, network, env or process access: scripts get only
// `tools` (one sync function per binding) and `console`. goja has no memory limit
// (Limits.MaxMemoryBytes is ignored): for untrusted code use sandbox/quickjs.
package goja

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dop251/goja"

	"github.com/henomis/mcpfold/sandbox"
)

// scriptName is the file name of the script in error messages, as in quickjs.
const scriptName = "script.js"

// maxCallStack stops runaway recursion before it eats the Go stack.
const maxCallStack = 1024

// Sandbox runs JavaScript in a fresh goja runtime per call.
type Sandbox struct{}

// New returns a goja sandbox.
func New() *Sandbox { return &Sandbox{} }

// Run executes code as the body of a function: `return` gives the result.
func (*Sandbox) Run(
	ctx context.Context, code string, bindings map[string]sandbox.Func, limits sandbox.Limits,
) (sandbox.Result, error) {
	limits = limits.WithDefaults()

	ctx, cancel := context.WithTimeoutCause(ctx, limits.Timeout,
		fmt.Errorf("%w: script stopped after %s", sandbox.ErrLimit, limits.Timeout))
	defer cancel()

	vm := goja.New()
	vm.SetMaxCallStackSize(maxCallStack)

	var res sandbox.Result

	outBytes, calls := 0, 0
	// stop is not catchable by the script, unlike a thrown error.
	stop := func(err error) goja.Value {
		vm.Interrupt(err)
		return goja.Undefined()
	}

	logFn := func(call goja.FunctionCall) goja.Value {
		parts := make([]string, len(call.Arguments))
		for i, a := range call.Arguments {
			parts[i] = format(a)
		}

		line := strings.Join(parts, " ")

		outBytes += len(line)
		if outBytes > limits.MaxOutputBytes {
			return stop(fmt.Errorf("%w: output over %d bytes", sandbox.ErrLimit, limits.MaxOutputBytes))
		}

		res.Logs = append(res.Logs, line)

		return goja.Undefined()
	}

	console := vm.NewObject()
	for _, k := range []string{"log", "info", "warn", "error", "debug"} {
		_ = console.Set(k, logFn)
	}

	_ = vm.Set("console", console)

	count := func() goja.Value {
		calls++
		if calls > limits.MaxToolCalls {
			return stop(fmt.Errorf("%w: more than %d tool calls", sandbox.ErrLimit, limits.MaxToolCalls))
		}

		return nil
	}

	tools := vm.NewObject()
	for name, f := range bindings {
		_ = tools.Set(name, toolFunc(ctx, vm, name, f, count))
	}

	_ = vm.Set("tools", tools)
	// Taken before the script runs, so the script cannot replace it.
	stringify, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("stringify"))

	defer context.AfterFunc(ctx, func() { vm.Interrupt(context.Cause(ctx)) })()

	// No newline before code, so error line numbers match the script's.
	v, err := vm.RunScript(scriptName, "(function(){"+code+"\n})()")
	if cause := context.Cause(ctx); cause != nil {
		err = cause // the AfterFunc interrupt can land after the script already ended
	}

	if err != nil {
		return res, scriptError(interruptCause(err))
	}

	res.Value, err = exportResult(v, stringify)
	if err != nil {
		return res, err
	}

	if outBytes+len(res.Value) > limits.MaxOutputBytes {
		res.Value = nil
		return res, fmt.Errorf("%w: return value over %d bytes", sandbox.ErrLimit, limits.MaxOutputBytes)
	}

	return res, nil
}

// toolFunc wraps binding f as the JavaScript function tools.<name>. It calls count
// first: a non-nil value from count ends the call with that value.
func toolFunc(
	ctx context.Context, vm *goja.Runtime, name string, f sandbox.Func, count func() goja.Value,
) func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if v := count(); v != nil {
			return v
		}

		args, err := json.Marshal(call.Argument(0).Export())
		if err != nil {
			panic(vm.NewGoError(fmt.Errorf("tools.%s: arguments are not JSON: %w", name, err)))
		}

		out, err := f.Call(ctx, args)
		if ctx.Err() != nil {
			return goja.Undefined() // the interrupt from AfterFunc ends the run
		}

		if err != nil {
			panic(vm.NewGoError(fmt.Errorf("tools.%s: %w", name, err)))
		}

		if len(out) == 0 {
			return goja.Undefined()
		}

		var v any
		if err = json.Unmarshal(out, &v); err != nil {
			panic(vm.NewGoError(fmt.Errorf("tools.%s: result is not JSON: %w", name, err)))
		}

		return vm.ToValue(v)
	}
}

// interruptCause returns the error a run was interrupted with, or err itself.
func interruptCause(err error) error {
	if ie, ok := errors.AsType[*goja.InterruptedError](err); ok {
		if e, isErr := ie.Value().(error); isErr {
			return e
		}
	}

	return err
}

// scriptError replaces the Go function names in an uncaught exception with the script position.
func scriptError(err error) error {
	ex, ok := errors.AsType[*goja.Exception](err)
	if !ok {
		return err
	}

	msg := jsMessage(ex.Value())

	for _, f := range ex.Stack() {
		if f.SrcName() == scriptName {
			p := f.Position()
			msg += fmt.Sprintf("\n    at %s:%d:%d", scriptName, p.Line, p.Column)

			break
		}
	}

	return &positionedError{msg: msg, err: err}
}

// jsMessage is the text of a thrown value. goja names a tool error GoError.
func jsMessage(v goja.Value) string {
	s := v.String()
	if rest, ok := strings.CutPrefix(s, "GoError: "); ok {
		return "Error: " + rest
	}

	return s
}

type positionedError struct {
	msg string
	err error
}

func (e *positionedError) Error() string { return e.msg }
func (e *positionedError) Unwrap() error { return e.err }

// exportResult returns the JSON of the script's return value, nil for undefined.
func exportResult(v goja.Value, stringify goja.Callable) (json.RawMessage, error) {
	// Tools are sync, so a returned Promise has settled when RunString ends.
	if p, ok := v.Export().(*goja.Promise); ok {
		switch p.State() {
		case goja.PromiseStateFulfilled:
			v = p.Result()
		case goja.PromiseStateRejected:
			return nil, errors.New(jsMessage(p.Result()))
		case goja.PromiseStatePending:
			return nil, errors.New("script returned a Promise that never settled")
		}
	}
	// JSON.stringify, not json.Marshal: same rules as JavaScript (NaN -> null), like quickjs.
	s, err := stringify(goja.Undefined(), v)
	if err != nil {
		return nil, fmt.Errorf("return value is not JSON: %w", err)
	}

	if goja.IsUndefined(s) {
		return nil, nil
	}

	return json.RawMessage(s.String()), nil
}

// format renders a console argument: strings as-is, everything else as JSON.
func format(v goja.Value) string {
	if s, ok := v.Export().(string); ok {
		return s
	}

	if b, err := json.Marshal(v.Export()); err == nil {
		return string(b)
	}

	return v.String()
}

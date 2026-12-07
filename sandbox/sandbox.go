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

// Package sandbox defines the interface a code-mode script runtime implements.
// Each backend lives in its own sub-package so users import only the one they use.
package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Func is a tool exposed to a script. Arguments and result are JSON.
type Func func(ctx context.Context, args json.RawMessage) (json.RawMessage, error)

// Call runs f and turns a panic into an error, so a broken tool cannot crash the host.
func (f Func) Call(ctx context.Context, args json.RawMessage) (out json.RawMessage, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("tool panicked: %v", r)
		}
	}()

	return f(ctx, args)
}

// Limits bound one script run. A zero field means "use the default".
type Limits struct {
	Timeout        time.Duration // wall time for the whole run
	MaxToolCalls   int           // tool calls per run
	MaxOutputBytes int           // bytes of logs plus return value
	MaxMemoryBytes int           // script heap; backends without a memory limit ignore it
}

// Defaults used for zero fields of Limits.
const (
	DefaultTimeout        = 30 * time.Second
	DefaultMaxToolCalls   = 100
	DefaultMaxOutputBytes = 64 << 10
	DefaultMaxMemoryBytes = 64 << 20
)

// WithDefaults returns l with zero fields set to the defaults.
func (l Limits) WithDefaults() Limits {
	if l.Timeout <= 0 {
		l.Timeout = DefaultTimeout
	}

	if l.MaxToolCalls <= 0 {
		l.MaxToolCalls = DefaultMaxToolCalls
	}

	if l.MaxOutputBytes <= 0 {
		l.MaxOutputBytes = DefaultMaxOutputBytes
	}

	if l.MaxMemoryBytes <= 0 {
		l.MaxMemoryBytes = DefaultMaxMemoryBytes
	}

	return l
}

// Result is what a script run gives back to the model.
type Result struct {
	Value json.RawMessage `json:"result"`         // JSON of the script's return value
	Logs  []string        `json:"logs,omitempty"` // console output, in order
}

// ErrLimit marks errors caused by a run limit (timeout, tool calls, output size, memory).
var ErrLimit = errors.New("sandbox limit exceeded")

// Sandbox runs model-written code. The code reaches the outside only through bindings.
// On error, Result still holds the logs written before the failure.
type Sandbox interface {
	Run(ctx context.Context, code string, bindings map[string]Func, limits Limits) (Result, error)
}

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

package quickjs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/henomis/mcpfold/sandbox"
	"github.com/henomis/mcpfold/sandbox/sandboxtest"
)

func TestConformance(t *testing.T) { sandboxtest.Run(t, New()) }

func run(t *testing.T, code string, l sandbox.Limits) (sandbox.Result, error) {
	t.Helper()
	return New().Run(context.Background(), code, nil, l)
}

func TestMemoryCap(t *testing.T) {
	l := sandbox.Limits{MaxMemoryBytes: 16 << 20}
	for _, code := range []string{
		`let a=[]; for(;;) a.push(new Array(10000).fill(1))`, // bypasses QuickJS's own limit
		`return "x".repeat(1e8).length`,
		`return new ArrayBuffer(64<<20).byteLength`,
		`let a=[]; for(;;) a.push({s: "y" + a.length})`,
	} {
		_, err := run(t, code, l)
		if !errors.Is(err, sandbox.ErrLimit) || !strings.Contains(err.Error(), "memory") {
			t.Errorf("%s: err = %v, want memory limit", code, err)
		}
	}
	// Under the cap, normal work still runs.
	res, err := run(t, `let a=[]; for(let i=0;i<50;i++) a.push(new Array(10000).fill(i)); return a.length`, l)
	if err != nil || string(res.Value) != "50" {
		t.Errorf("value = %s, err = %v", res.Value, err)
	}
}

// Escape attempts through QuickJS's own modules, which a dynamic import can still load.
func TestQuickJSModulesSeeNothing(t *testing.T) {
	res, err := run(t, `return (async () => {
		const os = await import("qjs:os"), std = await import("qjs:std");
		const w = std.open("/pwned", "w");
		return {
			root: os.readdir("/")[0].filter(n => n !== "." && n !== ".."),
			up: os.readdir("/..")[0].filter(n => n !== "." && n !== ".."),
			passwd: std.loadFile("/etc/passwd"),
			env: std.getenv("HOME") ?? null,
			exec: typeof os.exec,
			write: w === null ? null : "opened",
			create: os.open("/x", os.O_CREAT | os.O_WRONLY) < 0,
		};
	})()`, sandbox.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	want := `{"root":[],"up":[],"passwd":null,"env":null,"exec":"undefined","write":null,"create":true}`
	if string(res.Value) != want {
		t.Errorf("got  %s\nwant %s", res.Value, want)
	}
}

func TestParallelRuns(t *testing.T) {
	sb := New()
	errs := make(chan error, 8)

	for i := range 8 {
		go func() {
			res, err := sb.Run(context.Background(), `return 6 * 7`, nil, sandbox.Limits{})
			if err == nil && string(res.Value) != "42" {
				err = errors.New("run " + string(rune('0'+i)) + ": got " + string(res.Value))
			}

			errs <- err
		}()
	}

	for range 8 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

// qjs:os sleep and timers block in host code that ignores the context; they must not outlive the limit.
func TestSleepRespectsTimeout(t *testing.T) {
	for _, code := range []string{
		`return (async () => { const os = await import("qjs:os"); os.sleep(10000) })()`,
		`return (async () => { const os = await import("qjs:os"); await new Promise(r => os.setTimeout(r, 10000)) })()`,
	} {
		start := time.Now()

		_, err := run(t, code, sandbox.Limits{Timeout: 200 * time.Millisecond})
		if err == nil || !strings.Contains(err.Error(), "sleep") || time.Since(start) > 2*time.Second {
			t.Errorf("%s: err = %v after %s", code, err, time.Since(start))
		}
	}
}

// A script that replaces JSON.stringify must get a clear error, not hand non-JSON to the caller.
func TestReplacedStringify(t *testing.T) {
	res, err := run(t, `JSON.stringify = () => "bad{"; return 1`, sandbox.Limits{})
	if err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Errorf("value = %s, err = %v, want a not-JSON error", res.Value, err)
	}
}

# Review backlog

- [x] 2026-12-06 `sandbox/quickjs/quickjs.go` — the result wrapper looks up `JSON.stringify`
      and `Promise.prototype.then` after the script runs, so a script that overrides them can
      return non-JSON (`JSON.stringify = () => "bad{"; return 1`). `json.Marshal` in
      `server.go` then fails and the handler returns a Go error instead of a clear message.
      goja captures `stringify` up front. Only harms the script that does it.
- [x] 2026-12-06 `typegen.go:59` — a schema with `oneOf`/`anyOf` plus its own `properties`
      keeps only the union; the shared properties are dropped. No test covers it.

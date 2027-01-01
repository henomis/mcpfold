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

package mcpocus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/henomis/mcpocus/sandbox"
)

// Names of the two MCP tools a Server exposes.
const (
	SearchToolName  = "search"
	ExecuteToolName = "execute"
)

const notUndone = "Tool calls made before an error are not undone."

const executeDescription = "Run JavaScript that calls tools. The code is the body of a function: " +
	"use `return` to send back a value (it must be JSON-serializable).\n" +
	"Call tools synchronously as tools.<name>(input), or tools[\"name\"](input) " +
	"when the name is not a valid identifier; a failing tool throws an Error you can catch.\n" +
	"console.log output is returned as logs. No filesystem, network or timers.\n" +
	notUndone + "\n" +
	"Call search first to learn the tool names and types."

const searchDescription = "Find tools by keywords. Returns TypeScript declarations of the matching methods " +
	"of the `tools` object, for use with execute, at most 10. An empty query matches all tools.\n" +
	"With detail \"names\" it returns one line per matching tool " +
	"(name and first sentence of its description), with no limit: " +
	"use it to see every tool, then search the names you need."

// Server is an MCP server that exposes registered tools through two tools:
// search (find tools, get TS declarations) and execute (run JS that calls them).
// The embedded mcp.Server runs it, for example with Run(ctx, &mcp.StdioTransport{}).
type Server struct {
	*mcp.Server

	sandbox    sandbox.Sandbox
	limits     sandbox.Limits
	serverOpts *mcp.ServerOptions
	log        *slog.Logger
	runs       atomic.Int64 // numbers execute runs in the log

	mu    sync.RWMutex
	tools []Tool // registration order
}

// Option configures a Server.
type Option func(*Server)

// WithLimits sets the limits for every execute run. Zero fields use sandbox defaults.
func WithLimits(l sandbox.Limits) Option { return func(s *Server) { s.limits = l } }

// WithServerOptions sets the options of the embedded mcp.Server, for example
// Instructions, Logger or KeepAlive. Nil, or no option, uses the SDK defaults.
// The Server also writes its own records to Logger: search and execute
// summaries (with the error, if any) and upstream setup at Info, failing
// tool calls at Warn, script code and successful tool calls at Debug.
// A nil Logger logs nothing.
func WithServerOptions(o *mcp.ServerOptions) Option {
	return func(s *Server) { s.serverOpts = o }
}

// New returns a code-mode server that runs scripts in sb.
func New(impl *mcp.Implementation, sb sandbox.Sandbox, opts ...Option) *Server {
	s := &Server{sandbox: sb}
	for _, o := range opts {
		o(s)
	}

	s.log = slog.New(slog.DiscardHandler)
	if s.serverOpts != nil && s.serverOpts.Logger != nil {
		s.log = s.serverOpts.Logger
	}

	s.Server = mcp.NewServer(impl, s.serverOpts)
	mcp.AddTool(s.Server, &mcp.Tool{
		Name: SearchToolName, Description: searchDescription, Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint: true, DestructiveHint: new(false), IdempotentHint: true, OpenWorldHint: new(false),
		},
	}, s.handleSearch)
	// execute can call any registered tool, so it declares the worst case.
	mcp.AddTool(s.Server, &mcp.Tool{
		Name: ExecuteToolName, Description: executeDescription, Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint: false, DestructiveHint: new(true), IdempotentHint: false, OpenWorldHint: new(true),
		},
	}, s.handleExecute)

	return s
}

// Add registers tools. A tool with the same name as an existing one replaces it.
func (s *Server) Add(tools ...Tool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, t := range tools {
		if t.Handler == nil {
			panic(fmt.Sprintf("Add: tool %q has no handler", t.Name))
		}

		if i := s.index(t.Name); i >= 0 {
			s.tools[i] = t
		} else {
			s.tools = append(s.tools, t)
		}
	}
}

func (s *Server) index(name string) int {
	for i, t := range s.tools {
		if t.Name == name {
			return i
		}
	}

	return -1
}

func (s *Server) snapshot() []Tool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return append([]Tool(nil), s.tools...)
}

// Values of the search detail parameter.
const (
	detailFull  = "full"
	detailNames = "names"
)

type searchInput struct {
	Query string `json:"query" jsonschema:"keywords; empty matches all tools"`
	//nolint:lll // a struct tag cannot be split; its text is what the model reads.
	Detail string `json:"detail,omitempty" jsonschema:"full (default): TypeScript declarations, at most 10; names: one line per tool, no limit"`
}

func (s *Server) handleSearch(
	ctx context.Context, _ *mcp.CallToolRequest, in searchInput,
) (*mcp.CallToolResult, any, error) {
	if in.Detail == "" {
		in.Detail = detailFull
	}

	if in.Detail != detailFull && in.Detail != detailNames {
		return text(fmt.Sprintf("Unknown detail %q: use \"names\" or \"full\".", in.Detail), true), nil, nil
	}

	found := search(s.snapshot(), in.Query)
	s.log.InfoContext(ctx, "search", "query", in.Query, "detail", in.Detail, "matches", len(found))

	if len(found) == 0 {
		return text("No tools match. Try other keywords or an empty query.", false), nil, nil
	}

	if in.Detail == detailNames {
		lines := make([]string, len(found))
		for i, t := range found {
			lines[i] = t.Name
			if desc := summary(t.Description); desc != "" {
				lines[i] += ": " + desc
			}
		}

		return text(strings.Join(lines, "\n"), false), nil, nil
	}

	shown := found[:min(len(found), maxSearchResults)]

	decls := make([]string, len(shown))
	for i, t := range shown {
		decls[i] = "  " + strings.ReplaceAll(Declaration(t), "\n", "\n  ")
	}

	out := "declare const tools: {\n" + strings.Join(decls, "\n") + "\n};"
	if more := len(found) - len(shown); more > 0 {
		out += fmt.Sprintf("\n// %d more matching tools: use detail \"names\" to list them all.", more)
	}

	return text(out, false), nil, nil
}

// summaryMaxRunes caps a description in a names listing, so long one-line descriptions stay cheap.
const summaryMaxRunes = 100

// sentenceEnd ends a sentence in summary, unless the word before it is an abbreviation:
// it has a dot of its own, or is at most abbrevMaxLen lowercase letters.
const (
	sentenceEnd  = ". "
	abbrevMaxLen = 2
)

// summary returns the first sentence of the first line of desc, at most summaryMaxRunes runes.
// A sentence ends at ". " unless the word before looks like an abbreviation: "e.g. rain", "vs. Lima".
func summary(desc string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(desc), "\n")
	for off := 0; ; {
		i := strings.Index(line[off:], sentenceEnd)
		if i < 0 {
			break
		}

		dot := off + i

		word := line[strings.LastIndexByte(line[:dot], ' ')+1 : dot]
		if !strings.Contains(word, ".") && (len(word) > abbrevMaxLen || strings.ToLower(word) != word) {
			line = line[:dot+1]
			break
		}

		off = dot + len(sentenceEnd)
	}

	line = strings.TrimSpace(line) // drops a \r left by \r\n line endings
	if r := []rune(line); len(r) > summaryMaxRunes {
		line = string(r[:summaryMaxRunes-1]) + "…"
	}

	return line
}

type executeInput struct {
	Code string `json:"code" jsonschema:"JavaScript function body; use return for the result"`
}

func (s *Server) handleExecute(
	ctx context.Context, _ *mcp.CallToolRequest, in executeInput,
) (*mcp.CallToolResult, any, error) {
	tools := s.snapshot()
	bindings := make(map[string]sandbox.Func, len(tools))

	var calls atomic.Int64

	log := s.log.With("run", s.runs.Add(1))

	for _, t := range tools {
		bindings[t.Name] = func(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
			attrs := []any{"call", calls.Add(1), "tool", t.Name}
			if log.Enabled(ctx, slog.LevelDebug) { // arguments can hold personal data
				attrs = append(attrs, "args", clip(string(args)))
			}

			start := time.Now()
			// Call recovers a panic here, so the panic is logged like any other failure.
			out, err := sandbox.Func(func(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
				v, err := t.Handler(ctx, args)
				if err != nil {
					return nil, err
				}

				return json.Marshal(v)
			}).Call(ctx, args)
			if err != nil {
				log.WarnContext(ctx, "tool call", append(attrs, "duration", time.Since(start), "error", err)...)
				return nil, err
			}

			log.DebugContext(ctx, "tool call", append(attrs, "duration", time.Since(start))...)

			return out, nil
		}
	}

	log.DebugContext(ctx, "execute code", "code", in.Code)

	start := time.Now()
	res, err := s.sandbox.Run(ctx, in.Code, bindings, s.limits)

	attrs := []any{"duration", time.Since(start), "calls", calls.Load()}
	if err != nil {
		log.InfoContext(ctx, "execute", append(attrs, "error", err, "limit", errors.Is(err, sandbox.ErrLimit))...)

		// A thrown JavaScript Error already starts with the prefix.
		msg := "Error: " + strings.TrimPrefix(err.Error(), "Error: ")
		if calls.Load() > 0 {
			msg += "\n" + notUndone
		}

		if len(res.Logs) > 0 {
			msg += "\nLogs:\n" + strings.Join(res.Logs, "\n")
		}

		return text(msg, true), nil, nil
	}

	log.InfoContext(ctx, "execute", attrs...)

	if res.Value == nil {
		res.Value = json.RawMessage(jsonNull)
	}

	b, err := json.Marshal(res)
	if err != nil {
		return nil, nil, err
	}

	return text(string(b), false), nil, nil
}

// maxLoggedArgs caps the arguments of one tool call in the log, in bytes.
const maxLoggedArgs = 200

func clip(s string) string {
	if len(s) <= maxLoggedArgs {
		return s
	}

	return strings.ToValidUTF8(s[:maxLoggedArgs], "") + "…"
}

func text(s string, isErr bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}, IsError: isErr}
}

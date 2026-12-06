package mcpfold

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/henomis/mcpfold/sandbox"
)

// Names of the two MCP tools a Server exposes.
const (
	SearchToolName  = "search"
	ExecuteToolName = "execute"
)

const executeDescription = `Run JavaScript that calls tools. The code is the body of a function: use ` + "`return`" + ` to send back a value (it must be JSON-serializable).
Call tools synchronously as tools.<name>(input), or tools["name"](input) when the name is not a valid identifier; a failing tool throws an Error you can catch.
console.log output is returned as logs. No filesystem, network or timers.
Call search first to learn the tool names and types.`

const searchDescription = `Find tools by keywords. Returns TypeScript declarations of the matching methods of the ` + "`tools`" + ` object, for use with execute. An empty query lists tools.`

// Server is an MCP server that exposes registered tools through two tools:
// search (find tools, get TS declarations) and execute (run JS that calls them).
// The embedded mcp.Server runs it, for example with Run(ctx, &mcp.StdioTransport{}).
type Server struct {
	*mcp.Server
	sandbox    sandbox.Sandbox
	limits     sandbox.Limits
	serverOpts *mcp.ServerOptions

	mu    sync.RWMutex
	tools []Tool // registration order
}

// Option configures a Server.
type Option func(*Server)

// WithLimits sets the limits for every execute run. Zero fields use sandbox defaults.
func WithLimits(l sandbox.Limits) Option { return func(s *Server) { s.limits = l } }

// WithServerOptions sets the options of the embedded mcp.Server, for example
// Instructions, Logger or KeepAlive. Nil, or no option, uses the SDK defaults.
func WithServerOptions(o *mcp.ServerOptions) Option {
	return func(s *Server) { s.serverOpts = o }
}

// New returns a code-mode server that runs scripts in sb.
func New(impl *mcp.Implementation, sb sandbox.Sandbox, opts ...Option) *Server {
	s := &Server{sandbox: sb}
	for _, o := range opts {
		o(s)
	}
	s.Server = mcp.NewServer(impl, s.serverOpts)
	mcp.AddTool(s.Server, &mcp.Tool{Name: SearchToolName, Description: searchDescription}, s.handleSearch)
	mcp.AddTool(s.Server, &mcp.Tool{Name: ExecuteToolName, Description: executeDescription}, s.handleExecute)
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

type searchInput struct {
	Query string `json:"query" jsonschema:"keywords; empty lists tools"`
}

func (s *Server) handleSearch(_ context.Context, _ *mcp.CallToolRequest, in searchInput) (*mcp.CallToolResult, any, error) {
	tools := s.snapshot()
	found := search(tools, in.Query)
	if len(found) == 0 {
		return text("No tools match. Try other keywords or an empty query.", false), nil, nil
	}
	decls := make([]string, len(found))
	for i, t := range found {
		decls[i] = "  " + strings.ReplaceAll(Declaration(t), "\n", "\n  ")
	}
	out := "declare const tools: {\n" + strings.Join(decls, "\n") + "\n};"
	if strings.TrimSpace(in.Query) == "" && len(tools) > len(found) {
		out += fmt.Sprintf("\n// %d more tools: search by keyword to see them.", len(tools)-len(found))
	}
	return text(out, false), nil, nil
}

type executeInput struct {
	Code string `json:"code" jsonschema:"JavaScript function body; use return for the result"`
}

func (s *Server) handleExecute(ctx context.Context, _ *mcp.CallToolRequest, in executeInput) (*mcp.CallToolResult, any, error) {
	tools := s.snapshot()
	bindings := make(map[string]sandbox.Func, len(tools))
	for _, t := range tools {
		bindings[t.Name] = func(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
			out, err := t.Handler(ctx, args)
			if err != nil {
				return nil, err
			}
			return json.Marshal(out)
		}
	}

	res, err := s.sandbox.Run(ctx, in.Code, bindings, s.limits)
	if err != nil {
		msg := "Error: " + err.Error()
		if len(res.Logs) > 0 {
			msg += "\nLogs:\n" + strings.Join(res.Logs, "\n")
		}
		return text(msg, true), nil, nil
	}
	if res.Value == nil {
		res.Value = json.RawMessage("null")
	}
	b, err := json.Marshal(res)
	if err != nil {
		return nil, nil, err
	}
	return text(string(b), false), nil, nil
}

func text(s string, isErr bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}, IsError: isErr}
}

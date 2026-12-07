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

// Command mcpfold puts code mode in front of one or more MCP servers.
//
//	mcpfold [flags] [command [args...]]
//
// The positional command is a stdio upstream with no prefix. Add more with -upstream.
// For example:
//
//	mcpfold npx -y @modelcontextprotocol/server-everything
//	mcpfold -upstream 'fs_=npx -y @modelcontextprotocol/server-filesystem /tmp' \
//	        -upstream 'gh_=https://api.githubcopilot.com/mcp/' -header 'Authorization: Bearer TOKEN' \
//	        -transport http -addr :8080
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/henomis/mcpfold"
	"github.com/henomis/mcpfold/sandbox"
	"github.com/henomis/mcpfold/sandbox/goja"
	"github.com/henomis/mcpfold/sandbox/quickjs"
)

// released is the version of a released binary, set when it is built.
var released string

// version returns the tag of a release, or what the Go toolchain recorded:
// a tag when installed with "go install" and a commit otherwise.
func version() string {
	if released != "" {
		return released
	}

	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}

	return "(unknown)"
}

// listFlag collects a repeatable string flag.
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ", ") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// Kinds of upstream, and of -transport.
const (
	kindStdio = "stdio"
	kindHTTP  = "http" // streamable HTTP
	kindSSE   = "sse"
)

// Timeouts of the HTTP server for -transport http and sse.
const (
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 5 * time.Second
)

type upstream struct {
	prefix string
	kind   string   // kindStdio, kindHTTP or kindSSE
	target string   // URL, for http and sse
	argv   []string // command and arguments, for stdio
}

var prefixRe = regexp.MustCompile(`^([A-Za-z0-9_.-]*)=(.*)$`)

// parseUpstream reads "[prefix=]target". A target that starts with http:// or https://
// is a streamable HTTP server, sse+http:// or sse+https:// an SSE server, anything else
// a command run over stdio.
// shortcut: the command is split on spaces, no quoting; use the positional command for arguments with spaces.
func parseUpstream(spec string) (upstream, error) {
	var u upstream
	if m := prefixRe.FindStringSubmatch(spec); m != nil {
		u.prefix, spec = m[1], m[2]
	}

	spec = strings.TrimSpace(spec)
	switch {
	case strings.HasPrefix(spec, "http://"), strings.HasPrefix(spec, "https://"):
		u.kind, u.target = kindHTTP, spec
	case strings.HasPrefix(spec, "sse+http://"), strings.HasPrefix(spec, "sse+https://"):
		u.kind, u.target = kindSSE, strings.TrimPrefix(spec, "sse+")
	default:
		u.kind, u.argv = kindStdio, strings.Fields(spec)
		if len(u.argv) == 0 {
			return u, errors.New("empty upstream")
		}
	}

	return u, nil
}

// headerTransport adds fixed headers to every request to an HTTP upstream.
type headerTransport struct{ h http.Header }

func (t headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range t.h {
		r.Header[k] = v
	}

	return http.DefaultTransport.RoundTrip(r)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mcpfold:", err)
		os.Exit(1)
	}
}

// options holds the command-line flags.
type options struct {
	upstreams, headers                                   listFlag
	prefix, transport, addr, sandboxName, name, logLevel string
	instructions                                         string
	limits                                               sandbox.Limits
	keepAlive                                            time.Duration
	upstreamInstructions, version                        bool
}

func parseFlags() *options {
	o := &options{}
	flag.Var(&o.upstreams, "upstream", "upstream server `[prefix=]target`, repeatable: a command (stdio), "+
		"an http(s):// URL (streamable HTTP) or an sse+http(s):// URL (SSE)")
	flag.Var(&o.headers, "header", "`Name: value` header sent to every HTTP and SSE upstream, repeatable")
	flag.StringVar(&o.prefix, "prefix", "", "tool name prefix for the positional command")
	flag.StringVar(&o.transport, "transport", kindStdio, "how clients reach mcpfold: stdio, http (streamable HTTP) or sse")
	flag.StringVar(&o.addr, "addr", "localhost:8080", "listen address for -transport http or sse")
	flag.StringVar(&o.sandboxName, "sandbox", "quickjs",
		"script runtime: quickjs (memory limit, for untrusted code) or goja (no memory limit)")
	flag.DurationVar(&o.limits.Timeout, "timeout", sandbox.DefaultTimeout, "wall time per execute run")
	flag.IntVar(&o.limits.MaxToolCalls, "max-tool-calls", sandbox.DefaultMaxToolCalls, "tool calls per execute run")
	flag.IntVar(&o.limits.MaxOutputBytes, "max-output", sandbox.DefaultMaxOutputBytes,
		"bytes of logs plus return value per execute run")
	flag.IntVar(&o.limits.MaxMemoryBytes, "max-memory", sandbox.DefaultMaxMemoryBytes,
		"script heap bytes per execute run (quickjs only)")
	flag.StringVar(&o.name, "name", "mcpfold", "server name shown to clients")
	flag.StringVar(&o.instructions, "instructions", "",
		"instructions sent to clients at initialization, before the generated list of upstreams "+
			"(server name and tool prefix)")
	flag.BoolVar(&o.upstreamInstructions, "upstream-instructions", false,
		"also copy each upstream's own instructions into the list; they name tools without the prefix and can be long")
	flag.DurationVar(&o.keepAlive, "keepalive", 0, "ping clients and upstreams at this interval; 0 disables")
	flag.StringVar(&o.logLevel, "log-level", "info", "debug, info, warn or error; logs go to stderr")
	flag.BoolVar(&o.version, "version", false, "print the version and exit")

	flag.Usage = func() {
		_, _ = fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [flags] [command [args...]]\n\nFlags:\n", os.Args[0])

		flag.PrintDefaults()
	}

	flag.Parse()

	return o
}

// upstreamList returns the positional command, if any, then the -upstream values.
func upstreamList(o *options, args []string) ([]upstream, error) {
	var ups []upstream
	if len(args) > 0 {
		ups = append(ups, upstream{prefix: o.prefix, kind: kindStdio, argv: args})
	}

	for _, spec := range o.upstreams {
		u, err := parseUpstream(spec)
		if err != nil {
			return nil, fmt.Errorf("-upstream %q: %w", spec, err)
		}

		ups = append(ups, u)
	}

	if len(ups) == 0 {
		flag.Usage()
		return nil, errors.New("no upstream: give a command or -upstream")
	}

	return ups, nil
}

func run() error {
	o := parseFlags()
	if o.version {
		fmt.Println("mcpfold", version())
		return nil
	}

	var level slog.Level
	if err := level.UnmarshalText([]byte(o.logLevel)); err != nil {
		return fmt.Errorf("-log-level: %w", err)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	ups, err := upstreamList(o, flag.Args())
	if err != nil {
		return err
	}

	httpClient, err := headerClient(o.headers)
	if err != nil {
		return err
	}

	box, err := newSandbox(o.sandboxName)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	impl := &mcp.Implementation{Name: o.name, Version: version()}
	client := mcp.NewClient(impl, &mcp.ClientOptions{KeepAlive: o.keepAlive})

	sessions := make([]*mcp.ClientSession, len(ups))
	for i, u := range ups {
		sessions[i], err = client.Connect(ctx, clientTransport(ctx, u, httpClient), nil)
		if err != nil {
			// By position, not command line or URL: stderr may be saved to a log file, and they can hold a token.
			return fmt.Errorf("connect upstream %d: %w", i+1, err)
		}

		defer func() { _ = sessions[i].Close() }()
	}

	// The instructions are sent at initialization, so they are built from the upstreams before New.
	s := mcpfold.New(impl, box,
		mcpfold.WithLimits(o.limits),
		mcpfold.WithServerOptions(&mcp.ServerOptions{
			Logger:       logger,
			Instructions: buildInstructions(o.instructions, ups, sessions, o.upstreamInstructions),
			KeepAlive:    o.keepAlive,
		}))

	for i, u := range ups {
		if err = s.AddUpstream(ctx, sessions[i], u.prefix); err != nil {
			return fmt.Errorf("upstream %d: %w", i+1, err)
		}
	}

	getServer := func(*http.Request) *mcp.Server { return s.Server }

	switch o.transport {
	case kindStdio:
		err = s.Run(ctx, &mcp.StdioTransport{})
		if ctx.Err() != nil {
			return nil // stopped by a signal
		}

		return err
	case kindHTTP:
		return serve(ctx, o.addr, mcp.NewStreamableHTTPHandler(getServer, nil), logger)
	case kindSSE:
		return serve(ctx, o.addr, mcp.NewSSEHandler(getServer, nil), logger)
	default:
		return fmt.Errorf("-transport %q: want stdio, http or sse", o.transport)
	}
}

// headerClient returns the HTTP client for HTTP and SSE upstreams: one that adds
// the "Name: value" headers, or the default client when there are none.
func headerClient(headers []string) (*http.Client, error) {
	if len(headers) == 0 {
		return http.DefaultClient, nil
	}

	h := http.Header{}

	for _, kv := range headers {
		k, v, ok := strings.Cut(kv, ":")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("-header %q: want \"Name: value\"", kv)
		}

		h.Add(strings.TrimSpace(k), strings.TrimSpace(v))
	}

	return &http.Client{Transport: headerTransport{h}}, nil
}

func newSandbox(name string) (sandbox.Sandbox, error) {
	switch name {
	case "quickjs":
		return quickjs.New(), nil
	case "goja":
		return goja.New(), nil
	default:
		return nil, fmt.Errorf("-sandbox %q: want quickjs or goja", name)
	}
}

// clientTransport returns the transport that reaches upstream u.
func clientTransport(ctx context.Context, u upstream, httpClient *http.Client) mcp.Transport {
	switch u.kind {
	case kindHTTP:
		return &mcp.StreamableClientTransport{Endpoint: u.target, HTTPClient: httpClient}
	case kindSSE:
		return &mcp.SSEClientTransport{Endpoint: u.target, HTTPClient: httpClient}
	default:
		// Running the command the user gave is the point of a stdio upstream.
		cmd := exec.CommandContext(ctx, u.argv[0], u.argv[1:]...) //nolint:gosec // G204: the command comes from the user
		cmd.Stderr = os.Stderr                                    // upstream logs; stdout carries its protocol

		return &mcp.CommandTransport{Command: cmd}
	}
}

// buildInstructions returns the -instructions text followed by one entry per upstream:
// its tool prefix, its server name and the instructions it sent, so the model can tell
// the upstreams apart.
// The command line or URL is never used: it can carry a token. The upstream's own
// instructions are copied only with withUpstream, as they name unprefixed tools and
// features the proxy does not forward.
// shortcut: CLI only, the library cannot change instructions after New;
// library users pass their own with WithServerOptions.
func buildInstructions(user string, ups []upstream, sessions []*mcp.ClientSession, withUpstream bool) string {
	var b strings.Builder
	if user = strings.TrimSpace(user); user != "" {
		b.WriteString(user + "\n\n")
	}

	b.WriteString("The tools of these MCP servers are reached through search and execute:")

	for i, u := range ups {
		name, instr := fmt.Sprintf("upstream %d", i+1), ""
		if r := sessions[i].InitializeResult(); r != nil {
			if r.ServerInfo != nil && r.ServerInfo.Name != "" {
				name = strings.Join(strings.Fields(r.ServerInfo.Name), " ") // one line: a name cannot add lines of its own
			}

			if withUpstream {
				instr = strings.TrimSpace(r.Instructions)
			}
		}

		if u.prefix != "" {
			fmt.Fprintf(&b, "\n- %s: tools named %s*", name, u.prefix)
		} else {
			fmt.Fprintf(&b, "\n- %s: tools with no prefix", name)
		}

		if instr != "" {
			b.WriteString(". Its instructions:\n  " + strings.ReplaceAll(instr, "\n", "\n  "))
		}
	}

	return b.String()
}

func serve(ctx context.Context, addr string, h http.Handler, logger *slog.Logger) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: readHeaderTimeout}

	go func() {
		<-ctx.Done()

		// ctx is already cancelled here: give the shutdown its own deadline.
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()

		_ = srv.Shutdown(shutdown)
	}()

	logger.Info("listening", "addr", addr)

	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}

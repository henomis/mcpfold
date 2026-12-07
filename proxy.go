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

package mcpfold

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// jsonNull is the JSON encoding of null.
const jsonNull = "null"

// AddUpstream registers every tool of an upstream MCP server, reached through cs,
// as prefix+name. Calls are forwarded to cs. The caller owns cs and closes it.
//
// shortcut: tools are listed once; upstream list-changed notifications are ignored,
// call AddUpstream again to refresh.
func (s *Server) AddUpstream(ctx context.Context, cs *mcp.ClientSession, prefix string) error {
	var tools []Tool

	for t, listErr := range cs.Tools(ctx, nil) {
		if listErr != nil {
			return fmt.Errorf("list upstream tools: %w", listErr)
		}

		in, err := toSchema(t.InputSchema)
		if err != nil {
			return fmt.Errorf("upstream tool %q: input schema: %w", t.Name, err)
		}

		out, err := toSchema(t.OutputSchema)
		if err != nil {
			return fmt.Errorf("upstream tool %q: output schema: %w", t.Name, err)
		}

		name := t.Name
		tools = append(tools, Tool{
			Name:         prefix + name,
			Description:  t.Description,
			InputSchema:  in,
			OutputSchema: out,
			Handler: func(ctx context.Context, args json.RawMessage) (any, error) {
				return forward(ctx, cs, name, args)
			},
		})
	}

	s.Add(tools...)

	upName := ""
	if r := cs.InitializeResult(); r != nil && r.ServerInfo != nil {
		upName = r.ServerInfo.Name
	}

	s.log.InfoContext(ctx, "upstream added", "upstream", upName, "prefix", prefix, "tools", len(tools))

	return nil
}

func forward(ctx context.Context, cs *mcp.ClientSession, name string, args json.RawMessage) (any, error) {
	if len(args) == 0 || string(args) == jsonNull {
		args = json.RawMessage("{}")
	}

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, err
	}
	// shortcut: only text and structured content are kept; images, audio and resources are dropped,
	// keep them when a user needs them.
	var texts []string

	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			texts = append(texts, t.Text)
		}
	}

	text := strings.Join(texts, "\n")
	if res.IsError {
		if text == "" {
			text = "upstream tool failed"
		}

		return nil, errors.New(text)
	}

	if res.StructuredContent != nil {
		return res.StructuredContent, nil
	}
	// Many servers send JSON as text: give the script a value, not a string.
	if len(texts) == 1 && json.Valid([]byte(text)) {
		return json.RawMessage(text), nil
	}

	return text, nil
}

// toSchema converts a client-side schema (a map from JSON) to a jsonschema.Schema.
func toSchema(v any) (*jsonschema.Schema, error) {
	if v == nil {
		return nil, nil
	}

	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}

	s := new(jsonschema.Schema)
	if err = json.Unmarshal(b, s); err != nil {
		return nil, err
	}

	return s, nil
}

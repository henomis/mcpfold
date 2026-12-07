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
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
)

// Tool is a function scripts can call as tools.<Name>(input).
type Tool struct {
	Name         string
	Description  string
	InputSchema  *jsonschema.Schema // nil means any input
	OutputSchema *jsonschema.Schema // nil means any output
	Handler      func(ctx context.Context, input json.RawMessage) (any, error)
}

// NewTool builds a Tool from a typed Go function. Schemas are inferred from In and
// Out, with descriptions from `jsonschema:"..."` struct tags. It panics if a type
// has no JSON schema (for example a func or chan field), like mcp.AddTool does.
func NewTool[In, Out any](name, description string, fn func(ctx context.Context, input In) (Out, error)) Tool {
	in, err := jsonschema.For[In](nil)
	if err != nil {
		panic(fmt.Sprintf("NewTool %q: input: %v", name, err))
	}

	out, err := jsonschema.For[Out](nil)
	if err != nil {
		panic(fmt.Sprintf("NewTool %q: output: %v", name, err))
	}

	return Tool{
		Name:         name,
		Description:  description,
		InputSchema:  in,
		OutputSchema: out,
		Handler: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var input In
			if len(raw) > 0 {
				// Its own variable: assigning NewTool's err from concurrent calls would race.
				if decodeErr := json.Unmarshal(raw, &input); decodeErr != nil {
					return nil, fmt.Errorf("invalid input: %w", decodeErr)
				}
			}

			return fn(ctx, input)
		},
	}
}

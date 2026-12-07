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

// Command server exposes two Go tools through code mode over stdio.
package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/henomis/mcpfold"
	"github.com/henomis/mcpfold/sandbox/quickjs"
)

type addInput struct {
	A float64 `json:"a" jsonschema:"first number"`
	B float64 `json:"b" jsonschema:"second number"`
}

type weatherInput struct {
	City string `json:"city" jsonschema:"city name"`
}

type weather struct {
	City  string  `json:"city"`
	TempC float64 `json:"tempC"`
}

func main() {
	// Stdout carries the MCP protocol: log to stderr. LOG_LEVEL=debug also logs script code.
	var level slog.Level

	_ = level.UnmarshalText([]byte(os.Getenv("LOG_LEVEL"))) // empty or unknown: info
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	s := mcpfold.New(&mcp.Implementation{Name: "example", Version: "0.1.0"}, quickjs.New(),
		mcpfold.WithServerOptions(&mcp.ServerOptions{Logger: logger}))
	s.Add(
		mcpfold.NewTool("add", "Add two numbers.", func(_ context.Context, in addInput) (float64, error) {
			return in.A + in.B, nil
		}),
		mcpfold.NewTool("get_weather", "Current weather for a city (fake data).", func(_ context.Context, in weatherInput) (weather, error) {
			if in.City == "" {
				return weather{}, fmt.Errorf("city is required")
			}

			return weather{City: in.City, TempC: float64(len(in.City)) * 3}, nil
		}),
		mcpfold.NewTool("upper", "Uppercase a string.", func(_ context.Context, in struct {
			Text string `json:"text"`
		},
		) (string, error) {
			return strings.ToUpper(in.Text), nil
		}),
	)

	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

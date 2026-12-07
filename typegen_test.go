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
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

func TestTSType(t *testing.T) {
	tests := []struct {
		name, schema, want string
	}{
		{"nil", ``, "any"},
		{"string", `{"type":"string"}`, "string"},
		{"integer", `{"type":"integer"}`, "number"},
		{"nullable", `{"type":["string","null"]}`, "string | null"},
		{"enum", `{"enum":["a","b",1]}`, `"a" | "b" | 1`},
		{"const", `{"const":"x"}`, `"x"`},
		{"array", `{"type":"array","items":{"type":"number"}}`, "number[]"},
		{"array of union", `{"type":"array","items":{"type":["string","null"]}}`, "(string | null)[]"},
		{"array no items", `{"type":"array"}`, "any[]"},
		{"map", `{"type":"object","additionalProperties":{"type":"boolean"}}`, "Record<string, boolean>"},
		{"empty object", `{"type":"object"}`, "Record<string, any>"},
		{
			"object optional + desc + quoted key",
			`{"type":"object","properties":{"b":{"type":"number","description":"the b"},"a-1":{"type":"string"}},"required":["b"]}`,
			`{ "a-1"?: string; /** the b */ b: number }`,
		},
		{"oneOf", `{"oneOf":[{"type":"string"},{"type":"number"},{"type":"string"}]}`, "string | number"},
		{"anyOf", `{"anyOf":[{"type":"boolean"},{"type":"null"}]}`, "boolean | null"},
		{
			"oneOf with shared properties",
			`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"oneOf":[{"properties":{"a":{"type":"number"}}},{"properties":{"b":{"type":"boolean"}}}]}`,
			`{ id: string } & ({ a?: number } | { b?: boolean })`,
		},
		{
			"ref",
			`{"type":"object","properties":{"p":{"$ref":"#/$defs/P"}},"required":["p"],"$defs":{"P":{"type":"object","properties":{"x":{"type":"number"}},"required":["x"]}}}`,
			`{ p: { x: number } }`,
		},
		{
			"recursive ref",
			`{"$ref":"#/$defs/N","$defs":{"N":{"type":"object","properties":{"next":{"$ref":"#/$defs/N"}}}}}`,
			`{ next?: any }`,
		},
		{"definitions ref", `{"$ref":"#/definitions/S","definitions":{"S":{"type":"string"}}}`, "string"},
		{"unknown ref", `{"$ref":"#/$defs/Missing"}`, "any"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s *jsonschema.Schema
			if tt.schema != "" {
				s = new(jsonschema.Schema)
				if err := json.Unmarshal([]byte(tt.schema), s); err != nil {
					t.Fatal(err)
				}
			}

			if got := TSType(s); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

type declIn struct {
	City  string `json:"city" jsonschema:"city name"`
	Units string `json:"units,omitempty"`
}

type declOut struct {
	Temp float64 `json:"temp"`
}

func TestDeclarationFromGoTypes(t *testing.T) {
	tool := NewTool("get-weather", "Get the\nweather.", func(context.Context, declIn) (declOut, error) { return declOut{}, nil })

	want := "/** Get the weather. */\n\"get-weather\"(input: { /** city name */ city: string; units?: string }): { temp: number };"
	if got := Declaration(tool); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

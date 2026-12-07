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
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// Declaration renders a tool as one TypeScript method signature of `tools`:
//
//	/** description */
//	name(input: { a: string; b?: number }): { ok: boolean };
func Declaration(t Tool) string {
	var b strings.Builder
	if t.Description != "" {
		b.WriteString("/** " + oneLine(t.Description) + " */\n")
	}

	b.WriteString(propName(t.Name) + "(input: " + TSType(t.InputSchema) + "): " + TSType(t.OutputSchema) + ";")

	return b.String()
}

// TSType converts a JSON Schema to a compact TypeScript type expression.
// Local $refs (#/$defs/X, #/definitions/X) are inlined; a recursive ref becomes any.
func TSType(s *jsonschema.Schema) string {
	if s == nil {
		return tsAny
	}

	defs := map[string]*jsonschema.Schema{}
	for k, v := range s.Definitions {
		defs["#/definitions/"+k] = v
	}

	for k, v := range s.Defs {
		defs["#/$defs/"+k] = v
	}

	g := gen{defs: defs, seen: map[string]bool{}}

	return g.ts(s)
}

// JSON Schema type names and TypeScript types used more than once.
const (
	tsAny       = "any"
	typeString  = "string"
	typeNumber  = "number"
	typeNull    = "null"
	typeInteger = "integer"
	typeArray   = "array"
)

type gen struct {
	defs map[string]*jsonschema.Schema
	seen map[string]bool
}

func (g gen) ts(s *jsonschema.Schema) string {
	if s == nil {
		return tsAny
	}

	if s.Ref != "" {
		d, ok := g.defs[s.Ref]
		if !ok || g.seen[s.Ref] {
			return tsAny
		}

		g.seen[s.Ref] = true
		defer delete(g.seen, s.Ref)

		return g.ts(d)
	}

	if s.Const != nil {
		return literal(*s.Const)
	}

	if len(s.Enum) > 0 {
		parts := make([]string, len(s.Enum))
		for i, v := range s.Enum {
			parts[i] = literal(v)
		}

		return strings.Join(parts, " | ")
	}

	if alts := slices.Concat(s.OneOf, s.AnyOf); len(alts) > 0 {
		u := g.union(alts)
		if len(s.Properties) == 0 {
			return u
		}
		// Properties next to the union apply to every alternative.
		if strings.Contains(u, " | ") {
			u = "(" + u + ")"
		}

		return g.object(s) + " & " + u
	}

	if len(s.Types) > 0 {
		parts := make([]string, len(s.Types))
		for i, t := range s.Types {
			parts[i] = g.typ(t, s)
		}

		return strings.Join(slices.Compact(parts), " | ")
	}

	if s.Type != "" {
		return g.typ(s.Type, s)
	}

	if s.Properties != nil {
		return g.typ("object", s)
	}

	return tsAny
}

func (g gen) union(alts []*jsonschema.Schema) string {
	parts := make([]string, 0, len(alts))
	for _, a := range alts {
		if t := g.ts(a); !slices.Contains(parts, t) {
			parts = append(parts, t)
		}
	}

	return strings.Join(parts, " | ")
}

func (g gen) typ(t string, s *jsonschema.Schema) string {
	switch t {
	case typeString, "boolean", typeNull:
		return t
	case typeInteger, typeNumber:
		return typeNumber
	case typeArray:
		e := tsAny
		if s.Items != nil {
			e = g.ts(s.Items)
		}

		if strings.Contains(e, " | ") {
			e = "(" + e + ")"
		}

		return e + "[]"
	case "object":
		return g.object(s)
	}

	return tsAny
}

func (g gen) object(s *jsonschema.Schema) string {
	if len(s.Properties) == 0 {
		v := tsAny
		if s.AdditionalProperties != nil {
			v = g.ts(s.AdditionalProperties)
		}

		return "Record<string, " + v + ">"
	}
	// PropertyOrder first (set by jsonschema.For), then the rest sorted.
	keys := slices.Clone(s.PropertyOrder)
	keys = slices.DeleteFunc(keys, func(k string) bool { return s.Properties[k] == nil })
	rest := []string{}

	for k := range s.Properties {
		if !slices.Contains(keys, k) {
			rest = append(rest, k)
		}
	}

	slices.Sort(rest)
	keys = append(keys, rest...)

	fields := make([]string, len(keys))
	for i, k := range keys {
		p := s.Properties[k]

		f := ""
		if p.Description != "" {
			f = "/** " + oneLine(p.Description) + " */ "
		}

		f += propName(k)
		if !slices.Contains(s.Required, k) {
			f += "?"
		}

		fields[i] = f + ": " + g.ts(p)
	}

	return "{ " + strings.Join(fields, "; ") + " }"
}

var identRe = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

func propName(k string) string {
	if identRe.MatchString(k) {
		return k
	}

	return literal(k)
}

func literal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return tsAny
	}

	return string(b)
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.ReplaceAll(s, "*/", "* /")
}

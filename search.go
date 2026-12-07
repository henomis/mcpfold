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
	"cmp"
	"slices"
	"strings"
)

// maxSearchResults caps how many declarations one full search returns.
const maxSearchResults = 10

// search ranks tools by keyword hits in name (weight 2) and description (weight 1).
// An empty query returns all tools in registration order. The caller applies any cap.
// shortcut: plain substring match, upgrade to BM25 when tool counts reach the hundreds.
func search(tools []Tool, query string) []Tool {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return tools
	}

	type hit struct {
		t     Tool
		score int
	}

	var hits []hit

	for _, t := range tools {
		name, desc := strings.ToLower(t.Name), strings.ToLower(t.Description)
		score := 0

		for _, q := range terms {
			if strings.Contains(name, q) {
				score += 2
			}

			if strings.Contains(desc, q) {
				score++
			}
		}

		if score > 0 {
			hits = append(hits, hit{t, score})
		}
	}

	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(b.score, a.score) })

	out := make([]Tool, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.t)
	}

	return out
}

package mcpfold

import (
	"cmp"
	"slices"
	"strings"
)

// maxSearchResults caps how many declarations one search returns.
const maxSearchResults = 10

// search ranks tools by keyword hits in name (weight 2) and description (weight 1).
// An empty query returns the first tools in registration order.
// shortcut: plain substring match, upgrade to BM25 when tool counts reach the hundreds.
func search(tools []Tool, query string) []Tool {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return tools[:min(len(tools), maxSearchResults)]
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
	out := make([]Tool, 0, min(len(hits), maxSearchResults))
	for _, h := range hits[:min(len(hits), maxSearchResults)] {
		out = append(out, h.t)
	}
	return out
}

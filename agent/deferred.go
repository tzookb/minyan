package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/zendev-sh/goai/provider"
)

// ToolSearchName is the tool the loop offers when some tools are Deferred and the model has no
// native tool search. Its calls run through the same hooks and events as any other tool.
const ToolSearchName = "tool_search"

const (
	// maxSearchResults caps how many tools one built-in search loads.
	maxSearchResults = 5
	// maxNameListBytes caps the list of deferred tool names in the search tool's description.
	maxNameListBytes = 8 << 10
)

// SearchToolsFunc finds deferred tools for a query and returns their names, best first. It may
// be called concurrently. Every returned name is loaded; names that are not deferred are ignored.
type SearchToolsFunc func(ctx context.Context, query string, deferred []Tool) ([]string, error)

// ToolSearchDetails is the Details of a ToolSearchName result. The loop reads it back from the
// transcript to know which tools are loaded.
type ToolSearchDetails struct {
	Query  string   `json:"query"`
	Loaded []string `json:"loaded"`
}

var errToolSearchReserved = errors.New("a tool named " + ToolSearchName + " cannot be combined with deferred tools: the name is used to search them")

// planTools decides which tool definitions a request carries, and adapts replayed vendor search
// results to them. msgs is what the model is about to see, so a search that was pruned from it
// no longer keeps its tools loaded.
func planTools(tools []Tool, msgs []Message, cfg LoopConfig) ([]Tool, *provider.ToolDefinition, []Message, error) {
	deferred := deferredTools(tools)
	var native *provider.ToolDefinition
	if len(deferred) > 0 && cfg.NativeToolSearch != nil {
		native = cfg.NativeToolSearch(cfg.Model)
	}
	if len(deferred) > 0 && native == nil {
		if _, ok := findTool(tools, ToolSearchName); ok {
			return nil, nil, nil, errToolSearchReserved
		}
	}

	loaded := loadedTools(msgs, deferred, native == nil)
	out := make([]Tool, 0, len(tools)+1)
	if native != nil {
		for _, t := range tools {
			// Tools an earlier fallback search loaded have no vendor search result to load them.
			t.Deferred = t.Deferred && !slices.Contains(loaded, t.Name)
			out = append(out, t)
		}
		return out, native, adaptServerCalls(msgs, tools, true), nil
	}

	for _, t := range tools {
		if !t.Deferred {
			out = append(out, t)
		}
	}
	if len(deferred) > 0 {
		out = append(out, newToolSearch(deferred, cfg.SearchTools))
	}
	// Loaded tools go last, in the order they were loaded, so earlier definitions never move.
	for _, name := range loaded {
		if t, ok := findTool(deferred, name); ok {
			t.Deferred = false
			out = append(out, t)
		}
	}
	return out, nil, adaptServerCalls(msgs, tools, false), nil
}

func deferredTools(tools []Tool) []Tool {
	var out []Tool
	for _, t := range tools {
		if t.Deferred {
			out = append(out, t)
		}
	}
	return out
}

// loadedTools lists the deferred tools that msgs loaded, in first-use order. With all unset only
// ToolSearchName results count. With all set, so do vendor search results and direct calls: the
// model needs the definition of a tool it already used, or called with bad arguments.
func loadedTools(msgs []Message, deferred []Tool, all bool) []string {
	if len(deferred) == 0 {
		return nil
	}
	known := make(map[string]bool, len(deferred))
	for _, t := range deferred {
		known[t.Name] = true
	}
	var out []string
	add := func(name string) {
		if known[name] {
			known[name] = false
			out = append(out, name)
		}
	}
	for _, m := range msgs {
		if m.Role == RoleToolResult && m.ToolName == ToolSearchName && !m.IsError {
			for _, name := range searchDetails(m.Details).Loaded {
				add(name)
			}
		}
		if m.Role != RoleAssistant || !all {
			continue
		}
		for _, p := range m.Content {
			if p.Type != provider.PartToolCall {
				continue
			}
			if !isServerCall(p) {
				add(p.ToolName)
				continue
			}
			for _, name := range referencedTools(p) {
				add(name)
			}
		}
	}
	return out
}

// searchDetails also accepts the map that Details becomes after a JSON round trip.
func searchDetails(v any) ToolSearchDetails {
	if d, ok := v.(ToolSearchDetails); ok {
		return d
	}
	var d ToolSearchDetails
	if b, err := json.Marshal(v); err == nil {
		_ = json.Unmarshal(b, &d)
	}
	return d
}

func newToolSearch(deferred []Tool, search SearchToolsFunc) Tool {
	if search == nil {
		search = rankTools
	}
	return Tool{
		Name:        ToolSearchName,
		Description: searchDescription(deferred),
		Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Tool names, or keywords for what you need to do"}},"required":["query"],"additionalProperties":false}`),
		Execute: func(ctx context.Context, _ string, args json.RawMessage, _ func(ToolResult)) (ToolResult, error) {
			var in struct {
				Query string `json:"query"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return ToolResult{}, err
			}
			names, err := search(ctx, in.Query, slices.Clone(deferred))
			if err != nil {
				return ToolResult{}, fmt.Errorf("tool search failed: %w", err)
			}
			d := ToolSearchDetails{Query: in.Query, Loaded: []string{}}
			var b strings.Builder
			for _, name := range names {
				t, ok := findTool(deferred, name)
				if !ok || slices.Contains(d.Loaded, name) {
					continue
				}
				d.Loaded = append(d.Loaded, name)
				fmt.Fprintf(&b, "\n- %s: %s", t.Name, t.Description)
			}
			if len(d.Loaded) == 0 {
				return TextResult("No tools matched. Try other keywords or an exact tool name.", d), nil
			}
			return TextResult("These tools are now available to call:"+b.String(), d), nil
		},
	}
}

func searchDescription(deferred []Tool) string {
	var b strings.Builder
	b.WriteString("Search for more tools and load them. The tools below exist but cannot be called until a search loads them; found tools are available from your next step.\n")
	for i, t := range deferred {
		if b.Len()+len(t.Name) > maxNameListBytes {
			fmt.Fprintf(&b, "\n(and %d more)", len(deferred)-i)
			break
		}
		b.WriteString("\n" + t.Name)
	}
	return b.String()
}

// rankTools is the built-in search: keyword matching over tool names, descriptions, argument
// names and argument descriptions, where words that few tools share count for more.
func rankTools(_ context.Context, query string, deferred []Tool) ([]string, error) {
	terms := words(query)
	slices.Sort(terms)
	terms = slices.Compact(terms)

	scores := make([]float64, len(deferred))
	name, desc, args := make([][]string, len(deferred)), make([][]string, len(deferred)), make([][]string, len(deferred))
	for i, t := range deferred {
		name[i], desc[i], args[i] = words(t.Name), words(t.Description), words(schemaText(t.Parameters))
		if t.Name != "" && slices.Contains(strings.FieldsFunc(query, func(r rune) bool { return unicode.IsSpace(r) || r == ',' }), t.Name) {
			scores[i] += 1000
		}
	}
	for _, term := range terms {
		weights := make([]float64, len(deferred))
		matches := 0
		for i := range deferred {
			weights[i] = max(6*match(name[i], term), 3*match(desc[i], term), match(args[i], term))
			if weights[i] > 0 {
				matches++
			}
		}
		if matches == 0 {
			continue
		}
		rarity := math.Log(1 + float64(len(deferred))/float64(matches))
		for i := range scores {
			scores[i] += weights[i] * rarity
		}
	}

	var order []int
	for i, s := range scores {
		if s > 0 {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(scores[b], scores[a]) })
	var out []string
	for _, i := range order[:min(len(order), maxSearchResults)] {
		out = append(out, deferred[i].Name)
	}
	return out, nil
}

// match is 1 for a whole-word match, 0.5 when a word contains the term, else 0.
func match(ws []string, term string) float64 {
	best := 0.0
	for _, w := range ws {
		if w == term {
			return 1
		}
		if len(term) >= 3 && strings.Contains(w, term) {
			best = 0.5
		}
	}
	return best
}

// words lowercases s and splits it on punctuation and camelCase, dropping a plural "s".
func words(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			w := strings.ToLower(string(cur))
			if len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
				w = w[:len(w)-1]
			}
			out = append(out, w)
			cur = cur[:0]
		}
	}
	prevLower := false
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			prevLower = false
			continue
		}
		if unicode.IsUpper(r) && prevLower {
			flush()
		}
		cur = append(cur, r)
		prevLower = unicode.IsLower(r)
	}
	flush()
	return out
}

// schemaText collects argument names and descriptions from a JSON Schema, nested ones included.
func schemaText(schema json.RawMessage) string {
	var root any
	if json.Unmarshal(schema, &root) != nil {
		return ""
	}
	var b strings.Builder
	var walk func(v any)
	walk = func(v any) {
		s, ok := v.(map[string]any)
		if !ok {
			return
		}
		if d, ok := s["description"].(string); ok {
			b.WriteString(d + " ")
		}
		if props, ok := s["properties"].(map[string]any); ok {
			for _, k := range slices.Sorted(maps.Keys(props)) {
				b.WriteString(k + " ")
				walk(props[k])
			}
		}
		walk(s["items"])
	}
	walk(root)
	return b.String()
}

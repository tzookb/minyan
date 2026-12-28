package agent

import (
	"maps"
	"slices"
	"strings"

	"github.com/zendev-sh/goai/provider"
)

// anthropicSearchResult is the block type of Claude's native tool search result.
const anthropicSearchResult = "tool_search_tool_result"

// isServerCall reports whether the vendor ran this tool call itself (web search, native tool
// search, ...). Such a call carries its own result and must never get a tool result message.
func isServerCall(p provider.Part) bool {
	if done, _ := p.ProviderOptions["providerExecuted"].(bool); done {
		return true
	}
	return hasServerResult(p) || strings.HasPrefix(p.ToolCallID, "srvtoolu_")
}

func hasServerResult(p provider.Part) bool {
	return p.ProviderOptions["resultBlock"] != nil || p.ProviderOptions["rawItem"] != nil
}

// searchResultBlock returns the native tool search result a call carries, or nil.
func searchResultBlock(p provider.Part) map[string]any {
	block, _ := p.ProviderOptions["resultBlock"].(map[string]any)
	if block["type"] != anthropicSearchResult {
		return nil
	}
	return block
}

// referencedTools lists the tools a native tool search result loaded.
func referencedTools(p provider.Part) []string {
	content, _ := searchResultBlock(p)["content"].(map[string]any)
	refs, _ := content["tool_references"].([]any)
	var out []string
	for _, r := range refs {
		if name := referenceName(r); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func referenceName(ref any) string {
	m, _ := ref.(map[string]any)
	name, _ := m["tool_name"].(string)
	return name
}

// adaptServerCalls returns msgs with the server calls the next request cannot replay taken out:
// calls that never got a result, native tool searches when the request has no native search, and
// references to tools that are gone. The vendor would reject all three. msgs is not modified.
func adaptServerCalls(msgs []Message, tools []Tool, native bool) []Message {
	out := msgs
	for i, m := range msgs {
		if m.Role != RoleAssistant || !slices.ContainsFunc(m.Content, func(p provider.Part) bool {
			return p.Type == provider.PartToolCall && isServerCall(p)
		}) {
			continue
		}
		parts := make(Parts, 0, len(m.Content))
		for _, p := range m.Content {
			if p.Type == provider.PartToolCall && isServerCall(p) {
				if !hasServerResult(p) || (!native && searchResultBlock(p) != nil) {
					continue
				}
				p = dropMissingReferences(p, tools)
			}
			parts = append(parts, p)
		}
		if &out[0] == &msgs[0] {
			out = slices.Clone(msgs)
		}
		out[i].Content = parts
	}
	return out
}

func dropMissingReferences(p provider.Part, tools []Tool) provider.Part {
	missing := func(name string) bool { _, ok := findTool(tools, name); return !ok }
	if !slices.ContainsFunc(referencedTools(p), missing) {
		return p
	}
	block := maps.Clone(searchResultBlock(p))
	content := maps.Clone(block["content"].(map[string]any))
	content["tool_references"] = slices.DeleteFunc(slices.Clone(content["tool_references"].([]any)), func(r any) bool {
		return missing(referenceName(r))
	})
	block["content"] = content
	p.ProviderOptions = maps.Clone(p.ProviderOptions)
	p.ProviderOptions["resultBlock"] = block
	return p
}

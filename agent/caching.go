package agent

import (
	"maps"
	"slices"

	"github.com/zendev-sh/goai/provider"
)

// maxCacheBreakpoints is Anthropic's limit of cache_control markers per request. The system
// prompt takes one.
const maxCacheBreakpoints = 4

// CacheBreakpoints returns msgs with cache markers on the conversation, for providers that cache
// by explicit breakpoints (Anthropic). goai only marks the system prompt, which leaves the history
// uncached: every tool step and follow-up would pay for all of it again.
//
// It marks two places. The end of the request, so the next request can read everything up to here.
// And the end of the previous request (the message before the latest assistant reply), whose
// cache entry the previous request wrote. That second marker matters when a turn adds more than
// the 20 blocks Anthropic looks back from one marker, such as many parallel tool calls.
//
// Markers already set on parts are kept and count toward the limit. msgs is not modified.
func CacheBreakpoints(msgs []provider.Message, ttl string) []provider.Message {
	budget := maxCacheBreakpoints - 1 // the system prompt
	for _, m := range msgs {
		for _, p := range m.Content {
			if p.CacheControl != "" {
				budget--
			}
		}
	}
	var targets []int
	if n := len(msgs); n > 0 {
		targets = append(targets, n-1)
		for i := n - 2; i >= 0; i-- {
			if msgs[i].Role == provider.RoleAssistant {
				if i > 0 && msgs[i-1].Role != provider.RoleAssistant {
					targets = append(targets, i-1)
				}
				break
			}
		}
	}

	out := msgs
	for _, i := range targets {
		if budget <= 0 {
			break
		}
		j := cacheablePart(msgs[i].Content)
		if j < 0 || msgs[i].Content[j].CacheControl != "" {
			continue
		}
		if &out[0] == &msgs[0] {
			out = slices.Clone(msgs)
		}
		content := slices.Clone(msgs[i].Content)
		p := &content[j]
		p.CacheControl, p.CacheControlTTL = "ephemeral", ttl
		if rb, ok := p.ProviderOptions["resultBlock"].(map[string]any); ok {
			// goai writes the marker into the result block itself: keep the stored one clean.
			p.ProviderOptions = maps.Clone(p.ProviderOptions)
			p.ProviderOptions["resultBlock"] = maps.Clone(rb)
		}
		out[i].Content = content
		budget--
	}
	return out
}

// cacheablePart is the index of the last part that can carry a marker and is sent, or -1.
// Thinking blocks cannot be marked, and goai drops empty text.
func cacheablePart(parts []provider.Part) int {
	for j := len(parts) - 1; j >= 0; j-- {
		p := parts[j]
		switch {
		case p.Type == provider.PartReasoning:
		case p.Type == provider.PartText && p.Text == "":
		default:
			return j
		}
	}
	return -1
}

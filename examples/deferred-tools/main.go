// Command deferred-tools gives an agent a tool catalog without putting every definition in the
// model's context. Deferred tools are loaded when the model searches for them.
//
//	ANTHROPIC_API_KEY=... go run ./examples/deferred-tools             # minyan's search, tools run through call_tool
//	ANTHROPIC_API_KEY=... go run ./examples/deferred-tools -tool-list  # minyan's search, found tools join the tool list
//	ANTHROPIC_API_KEY=... go run ./examples/deferred-tools -native     # Claude's tool search
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"strings"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
)

type cityArgs struct {
	City string `json:"city"`
}

// cityTool stands in for a real integration.
func cityTool(name, description, answer string, deferred bool) minyan.Tool {
	t := minyan.NewTool(name, description, func(_ context.Context, a cityArgs) (string, error) {
		return a.City + ": " + answer, nil
	})
	t.Deferred = deferred
	return t
}

// claudeToolSearch returns Claude's own search tool, and nil for any other model so the agent
// falls back to minyan's search. Only use the name check with models from the anthropic provider.
func claudeToolSearch(m provider.LanguageModel) *provider.ToolDefinition {
	if !strings.HasPrefix(m.ModelID(), "claude-") {
		return nil
	}
	d := anthropic.Tools.ToolSearchToolBM25()
	return &d
}

// printServerSearches prints the searches Claude ran on its own servers. They never reach
// EventToolStart, which only covers tools this process runs.
func printServerSearches(m *minyan.Message) {
	if m == nil || m.Role != minyan.RoleAssistant {
		return
	}
	for _, p := range m.Content {
		if p.Type != provider.PartToolCall || !strings.HasPrefix(p.ToolCallID, "srvtoolu_") {
			continue
		}
		var found []string
		result, _ := p.ProviderOptions["resultBlock"].(map[string]any)
		content, _ := result["content"].(map[string]any)
		refs, _ := content["tool_references"].([]any)
		for _, r := range refs {
			if ref, ok := r.(map[string]any); ok {
				found = append(found, fmt.Sprint(ref["tool_name"]))
			}
		}
		fmt.Printf("[server tool] %s %s -> %s\n", p.ToolName, p.ToolInput, strings.Join(found, ", "))
	}
}

func main() {
	native := flag.Bool("native", false, "use Claude's own tool search")
	toolList := flag.Bool("tool-list", false, "add found tools to the tool list instead of running them through call_tool")
	flag.Parse()

	var loop minyan.LoopConfig
	// Claude only caches prompts over a minimum length, so this small example reports no cache
	// hits; a real system prompt and tool set will.
	loop.StreamOptions.PromptCaching = true
	if *toolList {
		loop.DeferredLoading = minyan.LoadInToolList
	}
	if *native {
		loop.NativeToolSearch = claudeToolSearch
	}
	a := minyan.New(minyan.Options{
		Model: anthropic.Chat("claude-opus-5-5"),
		Tools: []minyan.Tool{
			cityTool("get_time", "Current local time in a city", "14:05", false), // always loaded
			cityTool("get_weather", "Current weather in a city", "sunny, 22°C", true),
			cityTool("get_air_quality", "Air quality index in a city", "AQI 31", true),
			cityTool("list_museums", "Museums in a city with opening hours", "City Museum, 9-17", true),
		},
		Loop: loop,
	})
	a.Subscribe(func(e minyan.Event) {
		switch e.Type {
		case minyan.EventToolStart:
			fmt.Printf("[tool] %s %s\n", e.ToolName, e.Args)
		case minyan.EventMessageEnd:
			printServerSearches(e.Message)
		}
	})

	reply, err := a.Prompt(context.Background(), "Do I need an umbrella in Lisbon right now?")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(reply.Text())
}

// Command deferred-tools gives an agent a tool catalog without putting every definition in the
// model's context. Deferred tools are loaded when the model searches for them.
//
//	ANTHROPIC_API_KEY=... go run ./examples/deferred-tools             # pi-go's search, tools run through call_tool
//	ANTHROPIC_API_KEY=... go run ./examples/deferred-tools -tool-list  # pi-go's search, found tools join the tool list
//	ANTHROPIC_API_KEY=... go run ./examples/deferred-tools -native     # Claude's tool search
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"strings"

	"github.com/tzookb/pi-go/agent"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// cityTool stands in for a real integration.
func cityTool(name, description, answer string, deferred bool) agent.Tool {
	return agent.Tool{
		Name:        name,
		Description: description,
		Deferred:    deferred,
		Parameters:  json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}},"required":["city"],"additionalProperties":false}`),
		Execute: func(_ context.Context, _ string, args json.RawMessage, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			var in struct {
				City string `json:"city"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return agent.ToolResult{}, err
			}
			return agent.TextResult(in.City+": "+answer, nil), nil
		},
	}
}

// claudeToolSearch returns Claude's own search tool, and nil for any other model so the agent
// falls back to pi-go's search. Only use the name check with models from the anthropic provider.
func claudeToolSearch(m provider.LanguageModel) *provider.ToolDefinition {
	if !strings.HasPrefix(m.ModelID(), "claude-") {
		return nil
	}
	d := anthropic.Tools.ToolSearchToolBM25()
	return &d
}

// printServerSearches prints the searches Claude ran on its own servers. They never reach
// EventToolExecutionStart, which only covers tools this process runs.
func printServerSearches(m *agent.Message) {
	if m == nil || m.Role != agent.RoleAssistant {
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

	var loop agent.LoopConfig
	// Claude only caches prompts over a minimum length, so this small example reports no cache
	// hits; a real system prompt and tool set will.
	loop.StreamOptions.PromptCaching = true
	if *toolList {
		loop.DeferredLoading = agent.LoadInToolList
	}
	if *native {
		loop.NativeToolSearch = claudeToolSearch
	}
	a := agent.New(agent.Options{
		Model: anthropic.Chat("claude-opus-5-5"),
		Tools: []agent.Tool{
			cityTool("get_time", "Current local time in a city", "14:05", false), // always loaded
			cityTool("get_weather", "Current weather in a city", "sunny, 22°C", true),
			cityTool("get_air_quality", "Air quality index in a city", "AQI 31", true),
			cityTool("list_museums", "Museums in a city with opening hours", "City Museum, 9-17", true),
		},
		Loop: loop,
	})
	a.Subscribe(func(e agent.Event) {
		switch e.Type {
		case agent.EventToolExecutionStart:
			fmt.Printf("[tool] %s %s\n", e.ToolName, e.Args)
		case agent.EventMessageEnd:
			printServerSearches(e.Message)
		}
	})

	if err := a.Prompt(context.Background(), agent.UserText("Do I need an umbrella in Lisbon right now?")); err != nil {
		log.Fatal(err)
	}
	if msg := a.LastError(); msg != "" {
		log.Fatal(msg)
	}
	msgs := a.Messages()
	fmt.Println(msgs[len(msgs)-1].Text())
}

package minyan_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

type WeatherArgs struct {
	City string `json:"city" desc:"City name, e.g. Lisbon"`
}

// script stands in for the model, so the examples run without an API key: it calls get_weather, then
// repeats what the tool said. Leave Loop.Stream out to talk to the real one.
func script(_ context.Context, _ minyan.Model, req minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
	last := req.Messages[len(req.Messages)-1].Content[0]
	if last.ToolOutput == "" {
		return minyan.Assistant("", minyan.Part{Type: "tool-call", ToolCallID: "1", ToolName: "get_weather",
			ToolInput: json.RawMessage(`{"city":"Lisbon"}`)})
	}
	reply := minyan.Assistant("")
	on(minyan.StreamEvent{Type: "start", Partial: &reply})
	for _, word := range strings.SplitAfter(last.ToolOutput, " ") {
		on(minyan.StreamEvent{Type: "text_delta", Delta: word, Partial: &reply})
	}
	return minyan.Assistant(last.ToolOutput)
}

func Example() {
	weather := minyan.NewTool("get_weather", "Current weather for a city",
		func(_ context.Context, a WeatherArgs) (string, error) {
			return "Light rain in " + a.City, nil
		})

	a := minyan.New(minyan.Options{
		Model: anthropic.Chat("claude-opus-5-5"),
		Tools: []minyan.Tool{weather},
		Loop:  minyan.LoopConfig{Stream: script},
	})

	reply, err := a.Prompt(context.Background(), "Do I need an umbrella in Lisbon?")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(reply.Text())
	// Output: Light rain in Lisbon
}

func ExampleAgent_Subscribe() {
	weather := minyan.NewTool("get_weather", "Current weather for a city",
		func(_ context.Context, a WeatherArgs) (string, error) { return "Sunny in " + a.City, nil })
	a := minyan.New(minyan.Options{Model: anthropic.Chat("claude-opus-5-5"), Tools: []minyan.Tool{weather}, Loop: minyan.LoopConfig{Stream: script}})

	a.Subscribe(func(e minyan.Event) {
		if e.Type == minyan.EventToolStart {
			fmt.Printf("[%s %s]\n", e.ToolName, e.Args)
		}
		fmt.Print(e.TextDelta())
	})

	_, _ = a.Prompt(context.Background(), "Do I need an umbrella in Lisbon?")
	// Output:
	// [get_weather {"city":"Lisbon"}]
	// Sunny in Lisbon
}

func ExampleAgent_Stream() {
	weather := minyan.NewTool("get_weather", "Current weather for a city",
		func(_ context.Context, a WeatherArgs) (string, error) { return "Sunny in " + a.City, nil })
	a := minyan.New(minyan.Options{Model: anthropic.Chat("claude-opus-5-5"), Tools: []minyan.Tool{weather}, Loop: minyan.LoopConfig{Stream: script}})

	for e, err := range a.Stream(context.Background(), "Do I need an umbrella in Lisbon?") {
		if err != nil {
			fmt.Println(err)
			return
		}
		fmt.Print(e.TextDelta())
	}
	// Output: Sunny in Lisbon
}

func ExamplePromptAs() {
	type Trip struct {
		City string `json:"city" desc:"Where to, e.g. Lisbon"`
		Days int    `json:"days"`
	}
	// Stands in for the model. Leave Loop.Stream out to talk to the real one.
	reply := func(context.Context, minyan.Model, minyan.StreamRequest, func(minyan.StreamEvent)) minyan.Message {
		return minyan.Assistant(`{"city":"Lisbon","days":3}`)
	}
	a := minyan.New(minyan.Options{Model: anthropic.Chat("claude-opus-5-6"), Loop: minyan.LoopConfig{Stream: reply}})

	trip, err := minyan.PromptAs[Trip](context.Background(), a, "Plan me a weekend by the sea")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(trip.City, trip.Days)
	// Output: Lisbon 3
}

func ExampleLoadRecent() {
	// What a database holds, oldest first. The compaction replaced messages 1 and 2 with a summary.
	saved := []minyan.Message{
		{ID: "1", Role: minyan.RoleUser, Content: minyan.Parts{minyan.Text("Plan me a trip")}},
		{ID: "2", Role: minyan.RoleAssistant, Content: minyan.Parts{minyan.Text("Where to?")}},
		{ID: "3", Role: minyan.RoleUser, Content: minyan.Parts{minyan.Text("Lisbon")}},
		{ID: "4", Role: minyan.RoleCustom, CustomType: minyan.CompactionType,
			Data: minyan.CompactionData{Summary: "The user wants to plan a trip.", FirstKeptID: "3"}},
		{ID: "5", Role: minyan.RoleAssistant, Content: minyan.Parts{minyan.Text("How many days?")}},
	}
	// Stands in for a query with ORDER BY position DESC.
	newestFirst := func(yield func(minyan.Message, error) bool) {
		for _, m := range slices.Backward(saved) {
			if !yield(m, nil) {
				return
			}
		}
	}

	msgs, err := minyan.LoadRecent(newestFirst)
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, m := range msgs {
		fmt.Println(m.ID, m.Role)
	}
	// Output:
	// 3 user
	// 4 custom
	// 5 assistant
}

func ExampleBlock() {
	noDeletes := func(_ context.Context, c minyan.ToolCallContext) *minyan.BeforeToolCallResult {
		if strings.HasPrefix(c.ToolCall.Name, "delete_") {
			return minyan.Block("Deleting needs approval.")
		}
		return nil // let it run
	}
	_ = minyan.LoopConfig{BeforeToolCall: []minyan.BeforeToolCallHook{noDeletes}}
}

// A plugin that gives every tool a deadline.
func ExamplePlugin_wrapToolCall() {
	deadline := minyan.Plugin{
		Name: "deadline",
		WrapToolCall: func(next minyan.ToolCallFn) minyan.ToolCallFn {
			return func(ctx context.Context, call minyan.ToolCall, onUpdate func(minyan.ToolResult)) (minyan.ToolResult, error) {
				ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				return next(ctx, call, onUpdate)
			}
		},
	}
	minyan.New(minyan.Options{Plugins: []minyan.Plugin{deadline}})
}

// Cap the model calls of one prompt, and let the caller decide whether to go on.
func ExampleErrMaxTurns() {
	ask := func(ctx context.Context, model minyan.Model, tools []minyan.Tool, question string) (minyan.Message, error) {
		a := minyan.New(minyan.Options{Model: model, Tools: tools, Loop: minyan.LoopConfig{MaxTurns: 20}})
		reply, err := a.Prompt(ctx, question)
		if errors.Is(err, minyan.ErrMaxTurns) {
			return a.Continue(ctx) // 20 more turns, then give up
		}
		return reply, err
	}
	_ = ask
}

func ExampleDefine() {
	weather := minyan.NewTool("get_weather", "Current weather for a city",
		func(_ context.Context, a WeatherArgs) (string, error) { return "Sunny in " + a.City, nil })

	assistant := minyan.Define(anthropic.Chat("claude-opus-5-6")).
		System("Be brief.").
		Tools(weather).
		MaxTurns(10).
		With(func(o *minyan.Options) { o.Loop.Stream = script }) // stands in for the model

	reply, err := assistant.Prompt(context.Background(), "Do I need an umbrella in Lisbon?")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(reply.Text())
	// Output: Sunny in Lisbon
}

// The run stops for a person, and goes on with their decision.
func ExampleAgent_Resume() {
	weather := minyan.NewTool("get_weather", "Current weather for a city",
		func(_ context.Context, a WeatherArgs) (string, error) { return "Sunny in " + a.City, nil })
	assistant := minyan.Define(anthropic.Chat("claude-opus-5-6")).
		Tools(weather.RequireApproval()).
		With(func(o *minyan.Options) { o.Loop.Stream = script })

	a := assistant.New()
	_, err := a.Prompt(context.Background(), "Do I need an umbrella in Lisbon?")
	if !errors.Is(err, minyan.ErrNeedsApproval) {
		fmt.Println(err)
		return
	}
	saved := a.Messages() // the decision can take days

	a = assistant.New(saved...)
	call := a.PendingApprovals()[0]
	fmt.Println(call.Name, string(call.Arguments))
	reply, err := a.Resume(context.Background(), minyan.Approve(call.ID))
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(reply.Text())
	// Output:
	// get_weather {"city":"Lisbon"}
	// Sunny in Lisbon
}

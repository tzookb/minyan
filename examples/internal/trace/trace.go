// Package trace prints everything an agent does, so the examples show what happens on each run.
// It is example code, not part of the framework.
//
//	a.Subscribe(trace.Print)                          // every event
//	minyan.LoopConfig{ConvertToLLM: trace.Requests}    // every request sent to the model
package trace

import (
	"fmt"
	"strings"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
)

// MaxResult caps how many bytes of a tool result are printed.
var MaxResult = 500

// Print is an agent subscriber that prints every event: run and turn boundaries, user and model
// messages, streamed text and thinking, tool calls and their results.
func Print(e minyan.Event) {
	switch e.Type {
	case minyan.EventAgentStart:
		fmt.Println("────── run start ──────")
	case minyan.EventAgentEnd:
		fmt.Println("\n────── run end ──────")
	case minyan.EventTurnStart:
		fmt.Println("\n[turn]")

	case minyan.EventMessageUpdate:
		fmt.Print(e.TextDelta(), e.ThinkingDelta())

	case minyan.EventMessageEnd:
		m := e.Message
		switch m.Role {
		case minyan.RoleUser:
			fmt.Printf("\n[user] %s\n", m.Text())
		case minyan.RoleAssistant:
			fmt.Printf("\n[llm] stop=%s in=%d out=%d\n", m.StopReason, m.Usage.InputTokens, m.Usage.OutputTokens)
			if m.ErrorMessage != "" {
				fmt.Printf("[llm] error: %s\n", m.ErrorMessage)
			}
		case minyan.RoleToolResult:
			fmt.Printf("[tool-result] %s error=%v\n%s\n", m.ToolName, m.IsError, indent(Truncate(m.Text(), MaxResult)))
		case minyan.RoleCustom:
			fmt.Printf("\n[custom:%s] %s\n", m.CustomType, m.Text())
		}

	case minyan.EventToolStart:
		fmt.Printf("\n[tool-start] %s %s\n", e.ToolName, e.Args)
	case minyan.EventToolUpdate:
		if e.PartialResult != nil {
			fmt.Printf("[tool-update] %s %s\n", e.ToolName, oneLine(Truncate(minyan.Message{Content: e.PartialResult.Content}.Text(), 80)))
		}
	case minyan.EventToolEnd:
		var ms int64
		if e.DurationMs != nil {
			ms = *e.DurationMs
		}
		fmt.Printf("[tool-end] %s %dms error=%v\n", e.ToolName, ms, e.IsError)
	}
}

// Requests wraps minyan.DefaultConvertToLLM and prints the messages of every model request, to
// show exactly what context the model receives. The system prompt is sent too but not printed.
func Requests(msgs []minyan.Message) []provider.Message {
	out := minyan.DefaultConvertToLLM(msgs)
	fmt.Printf("\n┌─ request: %d messages\n", len(out))
	for i, m := range out {
		for _, p := range m.Content {
			var body string
			switch {
			case p.Text != "":
				body = p.Text
			case p.ToolOutput != "":
				body = "result: " + p.ToolOutput
			case len(p.ToolInput) > 0:
				body = "call " + p.ToolName + " " + string(p.ToolInput)
			}
			fmt.Printf("│ #%d %-9s %-11s %s\n", i, m.Role, p.Type, oneLine(Truncate(body, 80)))
		}
	}
	fmt.Println("└─")
	return out
}

// Truncate cuts s to n bytes and notes how much was dropped.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("... (%d more bytes)", len(s)-n)
}

func oneLine(s string) string { return strings.ReplaceAll(s, "\n", `\n`) }

func indent(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n  ")
}

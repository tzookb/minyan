package prompt

import (
	"testing"

	"github.com/tzookb/pi-go/agent"
)

func TestBuildEmpty(t *testing.T) {
	if got := Build(Options{}); got != "" {
		t.Fatalf("empty options should give empty prompt, got %q", got)
	}
}

func TestBuildParts(t *testing.T) {
	got := Build(Options{
		Instructions: "You are a support assistant.",
		Tools: []agent.Tool{
			{Name: "lookup", PromptSnippet: "Find an order", PromptGuidelines: []string{"Confirm the order id"}},
			{Name: "silent"},
		},
		Guidelines: []string{"Be polite", "Confirm the order id", " "},
		Sections:   []Section{{"policy", "Refunds within 30 days"}, {"empty", ""}},
	})
	want := "You are a support assistant.\n\n" +
		"<tools>\n- lookup: Find an order\n</tools>\n\n" +
		"<guidelines>\n- Confirm the order id\n- Be polite\n</guidelines>\n\n" +
		"<policy>\nRefunds within 30 days\n</policy>"
	if got != want {
		t.Fatalf("got:\n%s\n\nwant:\n%s", got, want)
	}
}

func TestBuildSkipsDeferredTools(t *testing.T) {
	got := Build(Options{Tools: []agent.Tool{
		{Name: "a", PromptSnippet: "does a"},
		{Name: "b", PromptSnippet: "does b", PromptGuidelines: []string{"use b well"}, Deferred: true},
	}})
	if want := "<tools>\n- a: does a\n</tools>"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

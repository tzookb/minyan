// Package prompt is an optional helper for composing a system prompt from parts you supply.
// It adds no text of its own: Build(Options{}) returns "". You can always skip it and pass a
// plain string as agent.Options.SystemPrompt.
package prompt

import (
	"fmt"
	"strings"

	"github.com/tzookb/pi-go/agent"
)

// Section is a named block rendered as <name>\nbody\n</name>.
type Section struct {
	Name string
	Body string
}

// Options are the parts of a system prompt. Every field is optional.
type Options struct {
	// Instructions is untagged text placed first.
	Instructions string
	// Tools, when set, adds a <tools> section listing each tool's PromptSnippet, and adds each
	// tool's PromptGuidelines to Guidelines. Tools without a snippet are not listed, and Deferred
	// tools are skipped: the model cannot call them until it has searched for them.
	Tools []agent.Tool
	// Guidelines are rendered as a bullet list in a <guidelines> section. Duplicates and blank
	// entries are dropped.
	Guidelines []string
	// Sections are appended last, in order. Sections with an empty body are skipped.
	Sections []Section
}

// Build renders the prompt: Instructions, then <tools>, <guidelines> and Sections, separated by
// blank lines. Empty parts are left out.
func Build(o Options) string {
	var out []string
	if s := strings.TrimSpace(o.Instructions); s != "" {
		out = append(out, s)
	}
	block := func(name, body string) {
		if strings.TrimSpace(body) != "" {
			out = append(out, fmt.Sprintf("<%s>\n%s\n</%s>", name, body, name))
		}
	}

	var snippets, guidelines []string
	seen := map[string]bool{}
	addGuideline := func(g string) {
		if g = strings.TrimSpace(g); g != "" && !seen[g] {
			seen[g] = true
			guidelines = append(guidelines, "- "+g)
		}
	}
	for _, t := range o.Tools {
		if t.Deferred {
			continue
		}
		if t.PromptSnippet != "" {
			snippets = append(snippets, fmt.Sprintf("- %s: %s", t.Name, t.PromptSnippet))
		}
		for _, g := range t.PromptGuidelines {
			addGuideline(g)
		}
	}
	for _, g := range o.Guidelines {
		addGuideline(g)
	}

	block("tools", strings.Join(snippets, "\n"))
	block("guidelines", strings.Join(guidelines, "\n"))
	for _, s := range o.Sections {
		block(s.Name, s.Body)
	}
	return strings.Join(out, "\n\n")
}

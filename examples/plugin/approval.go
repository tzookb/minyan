package main

import (
	"context"
	"slices"

	"github.com/tzookb/minyan"
)

// Approval calls ask before any of the named tools runs, and blocks the call when it returns false.
// The run waits for the answer. Calls are asked about one at a time, also when the tools then run
// in parallel.
//
// List it after plugins that rewrite arguments, so that what is approved is what runs.
func Approval(ask func(context.Context, minyan.ToolCall) bool, tools ...string) minyan.Plugin {
	return minyan.Plugin{
		Name: "approval",
		BeforeToolCall: []minyan.BeforeToolCallHook{
			func(ctx context.Context, c minyan.ToolCallContext) *minyan.BeforeToolCallResult {
				call := c.ToolCall
				call.Arguments = c.Args // as the hooks before this one left them
				if !slices.Contains(tools, call.Name) || ask(ctx, call) {
					return nil
				}
				return minyan.Block("The user did not allow this. Do not try it again; ask what to do instead.")
			},
		},
	}
}

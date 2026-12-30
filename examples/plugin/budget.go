package main

import (
	"context"
	"fmt"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
)

// Budget ends a run that has used maxTokens, input and output together: the next model call is not
// made and Prompt returns an error. The call that crosses the limit still finishes, so a run can
// go over it by one call. Each run starts from zero.
func Budget(maxTokens int) minyan.Plugin {
	used := 0
	return minyan.Plugin{
		Name: "budget",
		OnEvent: func(e minyan.Event) {
			if e.Type == minyan.EventAgentStart {
				used = 0
			}
		},
		WrapStream: func(next minyan.StreamFn) minyan.StreamFn {
			return func(ctx context.Context, m provider.LanguageModel, req minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
				if used >= maxTokens {
					return minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopError,
						ErrorMessage: fmt.Sprintf("stopped: this run used %d tokens and its budget is %d", used, maxTokens)}
				}
				reply := next(ctx, m, req, on)
				u := reply.Usage
				used += u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens + u.OutputTokens
				return reply
			}
		},
	}
}

// Package faketools is a small catalog of made-up tools for the examples: each one takes a city
// and returns a canned answer. It is example code, not part of the framework.
package faketools

import (
	"context"
	"encoding/json"

	"github.com/tzookb/pi-go/agent"
)

// Deferred returns the catalog with every tool deferred: no definition is sent to the model
// until it searches for one. See the "Deferred tools" section of the README.
func Deferred() []agent.Tool {
	return []agent.Tool{
		city("get_weather", "Current weather in a city", "sunny, 22°C"),
		city("get_time", "Current local time in a city", "14:05"),
		city("get_air_quality", "Air quality index in a city", "AQI 31"),
		city("get_exchange_rate", "Exchange rate of a city's local currency against the US dollar", "1 USD = 0.92 local"),
		city("list_museums", "Museums in a city with opening hours", "City Museum, 9-17"),
		city("list_restaurants", "Well rated restaurants in a city", "Casa Verde (4.7), Noodle Bar (4.5)"),
	}
}

// city builds a deferred tool that stands in for a real integration.
func city(name, description, answer string) agent.Tool {
	return agent.Tool{
		Name:        name,
		Description: description,
		Deferred:    true,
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

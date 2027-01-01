// Command telemetry traces an agent with OpenTelemetry and prints the spans.
//
//	ANTHROPIC_API_KEY=... go run ./examples/telemetry
//
// To send them to a collector or a vendor instead, replace stdouttrace with an OTLP exporter, such as
// go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp.
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/plugins/telemetry"
	"github.com/zendev-sh/goai/provider/anthropic"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type weatherArgs struct {
	City string `json:"city"`
}

func main() {
	ctx := context.Background()
	exporter, err := stdouttrace.New(stdouttrace.WithPrettyPrint())
	if err != nil {
		log.Fatal(err)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter))

	weather := minyan.NewTool("get_weather", "Current weather for a city",
		func(_ context.Context, a weatherArgs) (string, error) { return "Sunny in " + a.City, nil })
	// The model reads ANTHROPIC_API_KEY.
	a := minyan.Define(anthropic.Chat("claude-opus-5-6")).
		Tools(weather).
		Plugin(func() minyan.Plugin {
			return telemetry.New(telemetry.Options{
				TracerProvider: tp, // leave it out if your app calls otel.SetTracerProvider
				AgentName:      "weather",
				Provider:       "anthropic",
			})
		}).
		New()
	reply, err := a.Prompt(ctx, "Do I need an umbrella in Lisbon?")
	fmt.Println(reply.Text())

	// Spans are sent in batches: this sends the last one.
	if err := tp.Shutdown(ctx); err != nil {
		log.Print(err)
	}
	if err != nil {
		log.Fatal(err)
	}
}

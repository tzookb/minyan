package minyan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"

	"github.com/zendev-sh/goai/provider"
)

// PromptAs is Agent.Prompt for an answer in the shape of a Go struct:
//
//	type Trip struct {
//		City string `json:"city" desc:"Where to, e.g. Lisbon"`
//		Days int    `json:"days"`
//		Mood string `json:"mood,omitempty" enum:"calm,busy"`
//	}
//
//	trip, err := minyan.PromptAs[Trip](ctx, a, "Plan me a weekend by the sea")
//
// It is a function because Go methods can't have type parameters. The run is a normal one: the agent
// uses its tools first, and the reply joins the transcript, as JSON.
//
// The vendor gets the schema of T, see SchemaFor for the struct tags, and the reply is checked
// against it. Make a field optional when the prompt may not say: for a required one the model can
// make something up.
//
// The error is an *OutputError when the reply is not a T, which happens when the model declines in
// words, runs out of tokens or, rarely, breaks the schema. Any other error is one that Prompt returns,
// such as ErrContentFilter when the vendor blocked the reply.
//
// It panics when SchemaFor does, and when T has a map, an any or a json.RawMessage in it: vendors
// can't promise their shape, and Claude would leave a map empty. Use a slice of structs.
func PromptAs[T any](ctx context.Context, a *Agent, text string, attachments ...Part) (T, error) {
	return runAs[T](ctx, a, prompt(User(text, attachments...)))
}

// runAs does run with the schema of T for the replies, and decodes the last one.
func runAs[T any](ctx context.Context, a *Agent, run runFn) (T, error) {
	var out T
	rejectOpenTypes(reflect.TypeFor[T](), reflect.TypeFor[T]().String())
	schema := SchemaFor[T]()
	reply, err := a.exclusive(ctx, func(runCtx context.Context, c *Context, cfg LoopConfig, emit EventSink) error {
		cfg.outputSchema = schema
		return run(runCtx, c, cfg, emit)
	})
	if err != nil {
		return out, err
	}
	if err := decodeOutput(reply, schema, &out); err != nil {
		var zero T // not one that is half filled in
		return zero, &OutputError{Reply: reply, cause: err}
	}
	return out, nil
}

// OutputError is returned by PromptAs when the run went fine but its reply is not the struct asked
// for. The reply is in the transcript, so a next prompt can ask the model to correct it.
type OutputError struct {
	Reply Message // what the model said instead
	cause error
}

func (e *OutputError) Error() string {
	return "the reply does not match the output struct: " + e.cause.Error()
}

func (e *OutputError) Unwrap() error { return e.cause }

func decodeOutput(reply Message, schema json.RawMessage, out any) error {
	if reply.StopReason == StopLength {
		return errors.New("it was cut off at the output token limit")
	}
	// Claude can leave unfinished JSON in an earlier text part. The last one counts.
	var text string
	for _, p := range reply.Content {
		if p.Type == provider.PartText && strings.TrimSpace(p.Text) != "" {
			text = p.Text
		}
	}
	if text == "" {
		return errors.New("it has no text")
	}
	if !json.Valid([]byte(text)) {
		return fmt.Errorf("it is not JSON: %s", cutText(text, 200))
	}
	if err := ValidateArgs(schema, json.RawMessage(text)); err != nil {
		return err
	}
	return json.Unmarshal([]byte(text), out)
}

// rejectOpenTypes panics for the types that SchemaFor allows but structured output can't promise.
// Recursive types are left to SchemaFor, which panics for them.
func rejectOpenTypes(t reflect.Type, path string) {
	seen := map[reflect.Type]bool{}
	var walk func(t reflect.Type, path string)
	walk = func(t reflect.Type, path string) {
		if t == rawMessageType || t.Kind() == reflect.Interface && t.NumMethod() == 0 {
			panic(fmt.Sprintf("minyan: %s: structured output needs a definite type, not %s", path, t))
		}
		p := reflect.PointerTo(t)
		if seen[t] || t == timeType || p.Implements(jsonUnmarshalerType) || p.Implements(textUnmarshalerType) {
			return
		}
		seen[t] = true
		switch t.Kind() {
		case reflect.Map:
			panic(fmt.Sprintf("minyan: %s: structured output can't have a map; use a slice of structs", path))
		case reflect.Pointer, reflect.Slice, reflect.Array:
			walk(t.Elem(), path)
		case reflect.Struct:
			for i := range t.NumField() {
				f := t.Field(i)
				if (f.IsExported() || f.Anonymous) && f.Tag.Get("json") != "-" {
					walk(f.Type, path+"."+f.Name)
				}
			}
		}
	}
	walk(t, path)
}

// withOutput returns model with schema as the format of its replies. goai has that setting on every
// request but no option for it in StreamText.
func withOutput(model Model, schema json.RawMessage, hasTools bool) (Model, error) {
	vendor := vendorOf(model)
	if hasTools && (vendor == "bedrock" || vendor == "minimax") {
		// goai gets the JSON by forcing the model to call a made-up tool, so it could never call a
		// real one and would answer without the data.
		hint := ""
		if vendor == "bedrock" {
			hint = "; for Claude, use bedrock.AnthropicChat"
		}
		return nil, fmt.Errorf("%s models can't combine structured output with tools%s", vendor, hint)
	}
	return outputModel{model, schema, vendor == "anthropic"}, nil
}

type outputModel struct {
	provider.LanguageModel
	schema json.RawMessage
	claude bool
}

func (m outputModel) DoStream(ctx context.Context, params provider.GenerateParams) (*provider.StreamResult, error) {
	params.ResponseFormat = &provider.ResponseFormat{Name: "response", Schema: m.schema}
	if _, set := params.ProviderOptions[claudeOutputMode]; m.claude && !set {
		// By default goai forces a made-up tool here too, which Claude 5.5 and later reject. Its
		// "auto" does the same for models newer than its own list.
		params.ProviderOptions = maps.Clone(params.ProviderOptions)
		if params.ProviderOptions == nil {
			params.ProviderOptions = map[string]any{}
		}
		params.ProviderOptions[claudeOutputMode] = "outputFormat"
	}
	return m.LanguageModel.DoStream(ctx, params)
}

const claudeOutputMode = "structuredOutputMode"

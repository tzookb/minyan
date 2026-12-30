package minyan

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

type schemaBase struct {
	Tenant string `json:"tenant"`
}

type schemaArgs struct {
	schemaBase
	Title  string            `json:"title" desc:"Short summary, e.g. login broken"`
	Level  string            `json:"level,omitempty" enum:"low, high"`
	Size   int               `json:"size,omitempty" enum:"1,2"`
	Tags   []string          `json:"tags,omitempty" enum:"a,b"`
	Days   *int              `json:"days"`
	Score  float64           `json:"score,omitzero"`
	When   time.Time         `json:"when,omitzero"`
	Labels map[string]string `json:"labels,omitempty"`
	Items  []struct {
		SKU string `json:"sku"`
	} `json:"items,omitempty"`
	Extra  any    `json:"extra,omitempty"`
	Data   []byte `json:"data,omitempty"`
	Hidden string `json:"-"`
	NoTag  bool
	secret string
}

func TestSchemaFor(t *testing.T) {
	_ = schemaArgs{}.secret
	want := `{
		"type": "object",
		"additionalProperties": false,
		"required": ["tenant", "title", "NoTag"],
		"properties": {
			"tenant": {"type": "string"},
			"title":  {"type": "string", "description": "Short summary, e.g. login broken"},
			"level":  {"type": "string", "enum": ["low", "high"]},
			"size":   {"type": "integer", "enum": [1, 2]},
			"tags":   {"type": "array", "items": {"type": "string", "enum": ["a", "b"]}},
			"days":   {"type": "integer"},
			"score":  {"type": "number"},
			"when":   {"type": "string", "format": "date-time"},
			"labels": {"type": "object", "additionalProperties": {"type": "string"}},
			"items":  {"type": "array", "items": {"type": "object", "additionalProperties": false,
				"required": ["sku"], "properties": {"sku": {"type": "string"}}}},
			"extra":  {},
			"data":   {"type": "string", "description": "Base64-encoded data"},
			"NoTag":  {"type": "boolean"}
		}
	}`
	got := SchemaFor[schemaArgs]()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("schema = %s", got)
	}
	if again := SchemaFor[schemaArgs](); string(again) != string(got) {
		t.Error("schema differs between calls, which would break prompt caching")
	}
}

type recursiveArgs struct {
	Children []recursiveArgs `json:"children"`
}

type recursiveSlice []recursiveSlice

func TestSchemaForPanics(t *testing.T) {
	tests := []struct {
		name string
		fn   func()
		want string
	}{
		{"not a struct", func() { SchemaFor[string]() }, "must be a struct"},
		{"func field", func() { SchemaFor[struct{ F func() }]() }, ".F: no JSON Schema"},
		{"recursive struct", func() { SchemaFor[recursiveArgs]() }, "recursive"},
		{"recursive slice", func() { SchemaFor[struct{ S recursiveSlice }]() }, "recursive"},
		{"bad enum value", func() {
			SchemaFor[struct {
				N int `enum:"one"`
			}]()
		}, `enum value "one"`},
		{"duplicate name", func() {
			SchemaFor[struct {
				schemaBase
				T string `json:"tenant"`
			}]()
		}, "duplicate property"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				msg, _ := recover().(string)
				if !strings.Contains(msg, tt.want) {
					t.Errorf("panic %q does not contain %q", msg, tt.want)
				}
			}()
			tt.fn()
		})
	}
}

func TestNewTool(t *testing.T) {
	type args struct {
		City string `json:"city"`
		N    int8   `json:"n,omitempty"`
	}
	tool := NewTool("weather", "Weather for a city", func(_ context.Context, a args) (ToolResult, error) {
		return TextResult("Sunny in "+a.City, nil), nil
	})
	if tool.Name != "weather" || tool.Description != "Weather for a city" {
		t.Errorf("tool = %q, %q", tool.Name, tool.Description)
	}
	raw := json.RawMessage(`{"city":"Lisbon"}`)
	if err := ValidateArgs(tool.Parameters, raw); err != nil {
		t.Fatal(err)
	}
	if err := ValidateArgs(tool.Parameters, json.RawMessage(`{}`)); err == nil {
		t.Error("missing city passed validation")
	}
	res, err := tool.Execute(context.Background(), "id", raw, nil)
	if err != nil || (Message{Content: res.Content}).Text() != "Sunny in Lisbon" {
		t.Errorf("result = %+v, %v", res, err)
	}
	// Valid for the schema, but it does not fit the Go type.
	if _, err := tool.Execute(context.Background(), "id", json.RawMessage(`{"city":"x","n":300}`), nil); err == nil {
		t.Error("overflow was not reported")
	}

	empty := NewTool("ping", "Ping", func(context.Context, struct{}) (ToolResult, error) { return TextResult("pong", nil), nil })
	if err := ValidateArgs(empty.Parameters, json.RawMessage(`{}`)); err != nil {
		t.Error(err)
	}
}

func TestNullArguments(t *testing.T) {
	type args struct {
		City string  `json:"city"`
		Unit *string `json:"unit"`
	}
	schema := SchemaFor[args]()
	if err := ValidateArgs(schema, []byte(`{"city":"Lisbon","unit":null}`)); err != nil {
		t.Errorf("null for an optional argument: %v", err)
	}
	if err := ValidateArgs(schema, []byte(`{"city":null}`)); err == nil {
		t.Error("null for a required argument was accepted")
	}
}

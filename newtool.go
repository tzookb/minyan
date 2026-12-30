package minyan

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// ToolOutput is what a NewTool function can return: the text for the model, or a ToolResult to add
// Details, images or files.
type ToolOutput interface{ string | ToolResult }

// NewTool builds a tool from a function that takes its arguments as a struct. The JSON Schema
// comes from Args, see SchemaFor. Use struct{} for a tool without arguments. The model sees an
// error the function returns, and can try again.
//
//	type WeatherArgs struct {
//		City string `json:"city" desc:"City name, e.g. Lisbon"`
//		Unit string `json:"unit,omitempty" enum:"c,f"`
//	}
//
//	weather := minyan.NewTool("get_weather", "Current weather for a city",
//		func(ctx context.Context, a WeatherArgs) (string, error) {
//			return "Sunny in " + a.City, nil
//		})
//
// Set the other Tool fields, such as Deferred, on the returned value. A tool that streams progress
// or needs its call ID sets Execute itself, with SchemaFor for Parameters.
//
// It panics when Args can't be described by a schema, so a mistake shows up at startup.
func NewTool[Args any, Out ToolOutput](name, description string, run func(ctx context.Context, args Args) (Out, error)) Tool {
	return Tool{
		Name:        name,
		Description: description,
		Parameters:  SchemaFor[Args](),
		Execute: func(ctx context.Context, _ string, raw json.RawMessage, _ func(ToolResult)) (ToolResult, error) {
			var args Args
			if err := json.Unmarshal(raw, &args); err != nil {
				return ToolResult{}, fmt.Errorf("invalid arguments: %w", err)
			}
			out, err := run(ctx, args)
			if err != nil {
				return ToolResult{}, err
			}
			if text, ok := any(out).(string); ok {
				return TextResult(text, nil), nil
			}
			return any(out).(ToolResult), nil
		},
	}
}

// SchemaFor returns the JSON Schema of the struct T, for Tool.Parameters. Struct tags describe
// the fields:
//
//   - json:"name" names the field, and json:"-" leaves it out.
//   - desc:"..." tells the model what the field is for.
//   - enum:"a,b,c" lists the allowed values; on a slice, those of its items.
//
// A field is required unless it is a pointer or its json tag has omitempty or omitzero. Use a
// pointer when you need to tell a missing value from a zero one. Unknown properties are rejected.
//
// It panics when T is not a struct or a field's type has no schema: interfaces other than any,
// recursive types, funcs, channels and types with their own UnmarshalJSON (except time.Time and
// json.RawMessage).
func SchemaFor[T any]() json.RawMessage {
	t := reflect.TypeFor[T]()
	if t.Kind() != reflect.Struct || t == timeType {
		panic(fmt.Sprintf("minyan: tool arguments must be a struct, got %s", t))
	}
	b, err := json.Marshal(schemaOf(t, t.String(), nil))
	if err != nil {
		panic(fmt.Sprintf("minyan: schema for %s: %v", t, err))
	}
	return b
}

var (
	timeType            = reflect.TypeFor[time.Time]()
	rawMessageType      = reflect.TypeFor[json.RawMessage]()
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[interface{ UnmarshalText([]byte) error }]()
)

// schemaOf describes t. path names the field for panics, and parents are the types around it.
func schemaOf(t reflect.Type, path string, parents []reflect.Type) map[string]any {
	switch {
	case t.Kind() == reflect.Pointer:
		return schemaOf(t.Elem(), path, parents)
	case t == timeType:
		return map[string]any{"type": "string", "format": "date-time"}
	case t == rawMessageType:
		return map[string]any{}
	case reflect.PointerTo(t).Implements(jsonUnmarshalerType):
		panic(fmt.Sprintf("minyan: %s: %s has its own UnmarshalJSON; write Tool.Parameters by hand", path, t))
	case reflect.PointerTo(t).Implements(textUnmarshalerType):
		return map[string]any{"type": "string"}
	}

	for _, p := range parents {
		if p == t {
			panic(fmt.Sprintf("minyan: %s: %s is recursive; write Tool.Parameters by hand", path, t))
		}
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": "string", "description": "Base64-encoded data"}
		}
		return map[string]any{"type": "array", "items": schemaOf(t.Elem(), path, append(parents, t))}
	case reflect.Map:
		if t.Key().Kind() == reflect.String {
			return map[string]any{"type": "object", "additionalProperties": schemaOf(t.Elem(), path, append(parents, t))}
		}
	case reflect.Interface:
		if t.NumMethod() == 0 {
			return map[string]any{}
		}
	case reflect.Struct:
		props, required := map[string]any{}, []string{}
		addFields(t, path, append(parents, t), props, &required)
		s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	panic(fmt.Sprintf("minyan: %s: no JSON Schema for type %s", path, t))
}

func addFields(t reflect.Type, path string, parents []reflect.Type, props map[string]any, required *[]string) {
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct && f.Type != timeType {
			addFields(f.Type, path, append(parents, f.Type), props, required)
			continue
		}
		if !f.IsExported() {
			continue
		}
		at := path + "." + f.Name
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Pointer {
			panic(fmt.Sprintf("minyan: %s: embed the struct itself, not a pointer to it", at))
		}
		if name == "" {
			name = f.Name
		}
		if _, dup := props[name]; dup {
			panic(fmt.Sprintf("minyan: %s: duplicate property %q", at, name))
		}

		optional := f.Type.Kind() == reflect.Pointer
		for _, o := range strings.Split(opts, ",") {
			switch o {
			case "omitempty", "omitzero":
				optional = true
			case "string":
				panic(fmt.Sprintf("minyan: %s: the json \"string\" option is not supported", at))
			}
		}

		s := schemaOf(f.Type, at, parents)
		if d := f.Tag.Get("desc"); d != "" {
			s["description"] = d
		}
		if e, ok := f.Tag.Lookup("enum"); ok {
			target := s
			if items, ok := s["items"].(map[string]any); ok {
				target = items
			}
			target["enum"] = enumValues(e, target["type"], at)
		}
		props[name] = s
		if !optional {
			*required = append(*required, name)
		}
	}
}

// enumValues parses an enum tag into values of the schema type typ.
func enumValues(tag string, typ any, path string) []any {
	var out []any
	for _, v := range strings.Split(tag, ",") {
		v = strings.TrimSpace(v)
		var parsed any = v
		var err error
		switch typ {
		case "string":
		case "integer":
			parsed, err = strconv.ParseInt(v, 10, 64)
		case "number":
			parsed, err = strconv.ParseFloat(v, 64)
		default:
			panic(fmt.Sprintf("minyan: %s: enum works on strings and numbers only", path))
		}
		if err != nil {
			panic(fmt.Sprintf("minyan: %s: enum value %q is not a valid %s", path, v, typ))
		}
		out = append(out, parsed)
	}
	return out
}

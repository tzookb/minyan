package minyan

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path"
	"reflect"
	"strings"

	"github.com/zendev-sh/goai/provider"
)

// Parts is the content of a message: a []Part with a stable JSON form.
//
//	{"type":"text","text":"..."}
//	{"type":"tool-call","toolCallId":"...","toolName":"...","toolInput":{...}}
type Parts []Part

type wirePart struct {
	Type            provider.PartType       `json:"type"`
	Text            string                  `json:"text,omitempty"`
	URL             string                  `json:"url,omitempty"`
	ToolCallID      string                  `json:"toolCallId,omitempty"`
	ToolName        string                  `json:"toolName,omitempty"`
	ToolInput       json.RawMessage         `json:"toolInput,omitempty"`
	ToolOutput      string                  `json:"toolOutput,omitempty"`
	CacheControl    string                  `json:"cacheControl,omitempty"`
	CacheControlTTL string                  `json:"cacheControlTtl,omitempty"`
	Detail          string                  `json:"detail,omitempty"`
	MediaType       string                  `json:"mediaType,omitempty"`
	Filename        string                  `json:"filename,omitempty"`
	RemoteRef       *provider.RemoteFileRef `json:"remoteRef,omitempty"`
	ProviderOptions map[string]any          `json:"providerOptions,omitempty"`
}

// MarshalJSON implements json.Marshaler.
func (ps Parts) MarshalJSON() ([]byte, error) {
	out := make([]wirePart, len(ps))
	for i, p := range ps {
		out[i] = wirePart{p.Type, p.Text, p.URL, p.ToolCallID, p.ToolName, p.ToolInput, p.ToolOutput,
			p.CacheControl, p.CacheControlTTL, p.Detail, p.MediaType, p.Filename, p.RemoteRef, p.ProviderOptions}
	}
	return json.Marshal(out)
}

// UnmarshalJSON implements json.Unmarshaler.
func (ps *Parts) UnmarshalJSON(b []byte) error {
	var in []wirePart
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	out := make(Parts, len(in))
	for i, w := range in {
		out[i] = Part{Type: w.Type, Text: w.Text, URL: w.URL, ToolCallID: w.ToolCallID, ToolName: w.ToolName,
			ToolInput: w.ToolInput, ToolOutput: w.ToolOutput, CacheControl: w.CacheControl, CacheControlTTL: w.CacheControlTTL,
			Detail: w.Detail, MediaType: w.MediaType, Filename: w.Filename, RemoteRef: w.RemoteRef, ProviderOptions: w.ProviderOptions}
	}
	*ps = out
	return nil
}

// Text is a text part.
func Text(text string) Part {
	return Part{Type: provider.PartText, Text: text}
}

// Image is an image part. mediaType is for example "image/png".
func Image(mediaType string, data []byte) Part {
	return Part{Type: provider.PartImage, MediaType: mediaType, URL: dataURL(mediaType, data)}
}

// File is a document part, such as a PDF. mediaType is for example "application/pdf". Which types
// work depends on the model.
func File(name, mediaType string, data []byte) Part {
	return Part{Type: provider.PartFile, Filename: name, MediaType: mediaType, URL: dataURL(mediaType, data)}
}

func dataURL(mediaType string, data []byte) string {
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// checkAttachments fails for images and files that goai would leave out of the request without a
// word. OpenAI-style providers fetch web addresses themselves, the ones below only take the data.
func checkAttachments(model Model, msgs []provider.Message) error {
	vendor := vendorOf(model)
	switch vendor {
	case "anthropic", "google", "bedrock", "vertex", "minimax":
	default:
		return nil
	}
	for _, m := range msgs {
		for _, p := range m.Content {
			if p.Type != provider.PartImage && p.Type != provider.PartFile || p.RemoteRef != nil {
				continue
			}
			head, data, ok := strings.Cut(p.URL, ";base64,")
			if !ok || data == "" || !strings.HasPrefix(head, "data:") || head == "data:" {
				return fmt.Errorf("%s cannot read the %s part without its data (URL %q): build the part with minyan.Image or minyan.File from the bytes",
					vendor, p.Type, cutText(p.URL, 100))
			}
		}
	}
	return nil
}

// vendorOf returns the name of the goai provider package that model comes from, or "" for a model
// from elsewhere. Claude is "anthropic" on every cloud, except through Bedrock's Converse API.
// OpenRouter, Groq and many more share "openaicompat".
func vendorOf(model Model) string {
	t := reflect.TypeOf(model)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if _, pkg, ok := strings.Cut(t.PkgPath(), "/goai/"); ok {
		return path.Base(pkg)
	}
	return ""
}

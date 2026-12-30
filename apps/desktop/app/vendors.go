package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/apps/chat"
	"github.com/tzookb/minyan/bedrockauth"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/azure"
	"github.com/zendev-sh/goai/provider/bedrock"
	"github.com/zendev-sh/goai/provider/cerebras"
	"github.com/zendev-sh/goai/provider/cheaperinference"
	"github.com/zendev-sh/goai/provider/cloudflare"
	"github.com/zendev-sh/goai/provider/cohere"
	"github.com/zendev-sh/goai/provider/compat"
	"github.com/zendev-sh/goai/provider/deepinfra"
	"github.com/zendev-sh/goai/provider/deepseek"
	"github.com/zendev-sh/goai/provider/fireworks"
	"github.com/zendev-sh/goai/provider/fptcloud"
	"github.com/zendev-sh/goai/provider/google"
	"github.com/zendev-sh/goai/provider/groq"
	"github.com/zendev-sh/goai/provider/heabsy"
	"github.com/zendev-sh/goai/provider/minimax"
	"github.com/zendev-sh/goai/provider/mistral"
	"github.com/zendev-sh/goai/provider/nvidia"
	"github.com/zendev-sh/goai/provider/openai"
	"github.com/zendev-sh/goai/provider/openrouter"
	"github.com/zendev-sh/goai/provider/opper"
	"github.com/zendev-sh/goai/provider/perplexity"
	"github.com/zendev-sh/goai/provider/requesty"
	"github.com/zendev-sh/goai/provider/runcrate"
	"github.com/zendev-sh/goai/provider/runpod"
	"github.com/zendev-sh/goai/provider/together"
	"github.com/zendev-sh/goai/provider/vertex"
	"github.com/zendev-sh/goai/provider/xai"
)

// localKind is the vendor for any server of the OpenAI API: on this machine, or one of your own.
const localKind = "local"

// vendor is a kind of connection the user can add.
type vendor struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Fields []field `json:"fields"`
	// Lists tells whether the vendor can be asked for its models. Else the user types their IDs.
	Lists bool `json:"lists"`

	model func(id string, v values) minyan.Model
	// list returns the request for the models. Most vendors answer it like OpenAI.
	list func(v values) (url string, header http.Header)
}

// field is something the user has to fill in.
type field struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Hint     string `json:"hint,omitempty"`
	Secret   bool   `json:"secret,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

type values map[string]string

var keyField = field{ID: "key", Label: "API key", Secret: true}

// keyed is a vendor that only needs a key. base is where its models are listed, or empty.
func keyed(id, name, base string, model func(id, key string) minyan.Model) vendor {
	v := vendor{ID: id, Name: name, Fields: []field{keyField},
		model: func(id string, v values) minyan.Model { return model(id, v["key"]) }}
	if base != "" {
		v.list = func(v values) (string, http.Header) { return base + "/models", bearer(v["key"]) }
	}
	return v
}

func bearer(key string) http.Header {
	h := http.Header{}
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
	return h
}

// vendors is every vendor goai has. Ollama, LM Studio, llama.cpp and vLLM are the local kind.
var vendors = func() []vendor {
	all := []vendor{
		{ID: "anthropic", Name: "Anthropic", Fields: []field{keyField},
			model: func(id string, v values) minyan.Model {
				return anthropic.Chat(id, anthropic.WithAPIKey(v["key"]), anthropic.WithSkipEnvResolve())
			},
			list: func(v values) (string, http.Header) {
				return "https://api.anthropic.com/v1/models?limit=1000", http.Header{"X-Api-Key": {v["key"]}, "Anthropic-Version": {"2023-06-01"}}
			}},
		keyed("openai", "OpenAI", "https://api.openai.com/v1", func(id, key string) minyan.Model { return openai.Chat(id, openai.WithAPIKey(key)) }),
		{ID: "google", Name: "Google Gemini", Fields: []field{keyField},
			model: func(id string, v values) minyan.Model { return google.Chat(id, google.WithAPIKey(v["key"])) },
			list: func(v values) (string, http.Header) {
				return "https://generativelanguage.googleapis.com/v1beta/models?pageSize=1000", http.Header{"X-Goog-Api-Key": {v["key"]}}
			}},
		{ID: localKind, Name: "Local or custom server", Fields: []field{
			{ID: "url", Label: "Address", Hint: "http://localhost:11434 for Ollama, http://localhost:1234 for LM Studio, http://localhost:8080 for llama.cpp"},
			{ID: "window", Label: "Context window", Hint: "In tokens, as the server is set up. Longer chats are summarized. 8192 if empty.", Optional: true},
			{ID: "key", Label: "API key", Hint: "Most local servers need none.", Secret: true, Optional: true}},
			model: func(id string, v values) minyan.Model {
				o := []compat.Option{compat.WithBaseURL(localBase(v["url"])), compat.WithProviderID("local"),
					compat.WithHTTPClient(&http.Client{Transport: chat.LocalTransport(nil)})}
				if v["key"] != "" {
					o = append(o, compat.WithAPIKey(v["key"]))
				}
				return compat.Chat(id, o...)
			},
			list: func(v values) (string, http.Header) { return localBase(v["url"]) + "/models", bearer(v["key"]) }},
		keyed("openrouter", "OpenRouter", "https://openrouter.ai/api/v1", func(id, key string) minyan.Model { return openrouter.Chat(id, openrouter.WithAPIKey(key)) }),
		{ID: "bedrock", Name: "Amazon Bedrock", Fields: []field{
			{ID: "region", Label: "Region", Hint: "us-east-1"},
			{ID: "key", Label: "Bedrock API key", Hint: "Or an access key below.", Secret: true, Optional: true},
			{ID: "access", Label: "Access key ID", Secret: true, Optional: true},
			{ID: "secret", Label: "Secret access key", Secret: true, Optional: true},
			{ID: "session", Label: "Session token", Hint: "For temporary credentials.", Secret: true, Optional: true}},
			model: bedrockModel},
		{ID: "vertex", Name: "Google Vertex AI", Fields: []field{
			{ID: "project", Label: "Project", Hint: "Sign in first with: gcloud auth application-default login"},
			{ID: "location", Label: "Location", Hint: "global"}},
			model: func(id string, v values) minyan.Model {
				o := []vertex.Option{vertex.WithProject(v["project"]), vertex.WithLocation(v["location"])}
				if strings.HasPrefix(id, "claude") {
					return vertex.AnthropicChat(id, o...)
				}
				return vertex.Chat(id, o...)
			}},
		{ID: "azure", Name: "Azure OpenAI", Fields: []field{
			{ID: "endpoint", Label: "Endpoint", Hint: "https://your-resource.openai.azure.com"}, keyField},
			model: func(id string, v values) minyan.Model {
				return azure.Chat(id, azure.WithEndpoint(v["endpoint"]), azure.WithAPIKey(v["key"]))
			}},
		{ID: "cohere", Name: "Cohere", Fields: []field{keyField},
			model: func(id string, v values) minyan.Model { return cohere.Chat(id, cohere.WithAPIKey(v["key"])) },
			list: func(v values) (string, http.Header) {
				return "https://api.cohere.com/v1/models?endpoint=chat&page_size=1000", bearer(v["key"])
			}},
		{ID: "cloudflare", Name: "Cloudflare Workers AI", Fields: []field{
			{ID: "account", Label: "Account ID"}, {ID: "key", Label: "API token", Secret: true}},
			model: func(id string, v values) minyan.Model {
				return cloudflare.Chat(id, cloudflare.WithAccountID(v["account"]), cloudflare.WithAPIKey(v["key"]))
			}},
		{ID: "runpod", Name: "RunPod", Fields: []field{{ID: "endpoint", Label: "Endpoint ID"}, keyField},
			model: func(id string, v values) minyan.Model {
				return runpod.Chat(v["endpoint"], id, runpod.WithAPIKey(v["key"]))
			},
			list: func(v values) (string, http.Header) {
				return "https://api.runpod.ai/v2/" + url.PathEscape(v["endpoint"]) + "/openai/v1/models", bearer(v["key"])
			}},
		{ID: "fptcloud", Name: "FPT Cloud", Fields: []field{{ID: "region", Label: "Region", Hint: "global or jp", Optional: true}, keyField},
			model: func(id string, v values) minyan.Model {
				return fptcloud.Chat(id, fptcloud.WithRegion(cmp.Or(v["region"], "global")), fptcloud.WithAPIKey(v["key"]))
			}},
		keyed("minimax", "MiniMax", "", func(id, key string) minyan.Model { return minimax.Chat(id, minimax.WithAPIKey(key)) }),
		keyed("perplexity", "Perplexity", "", func(id, key string) minyan.Model { return perplexity.Chat(id, perplexity.WithAPIKey(key)) }),
		keyed("mistral", "Mistral", "https://api.mistral.ai/v1", func(id, key string) minyan.Model { return mistral.Chat(id, mistral.WithAPIKey(key)) }),
		keyed("groq", "Groq", "https://api.groq.com/openai/v1", func(id, key string) minyan.Model { return groq.Chat(id, groq.WithAPIKey(key)) }),
		keyed("xai", "xAI", "https://api.x.ai/v1", func(id, key string) minyan.Model { return xai.Chat(id, xai.WithAPIKey(key)) }),
		keyed("deepseek", "DeepSeek", "https://api.deepseek.com", func(id, key string) minyan.Model { return deepseek.Chat(id, deepseek.WithAPIKey(key)) }),
		keyed("together", "Together AI", "https://api.together.ai/v1", func(id, key string) minyan.Model { return together.Chat(id, together.WithAPIKey(key)) }),
		keyed("fireworks", "Fireworks AI", "https://api.fireworks.ai/inference/v1", func(id, key string) minyan.Model { return fireworks.Chat(id, fireworks.WithAPIKey(key)) }),
		keyed("cerebras", "Cerebras", "https://api.cerebras.ai/v1", func(id, key string) minyan.Model { return cerebras.Chat(id, cerebras.WithAPIKey(key)) }),
		keyed("deepinfra", "DeepInfra", "https://api.deepinfra.com/v1/openai", func(id, key string) minyan.Model { return deepinfra.Chat(id, deepinfra.WithAPIKey(key)) }),
		keyed("nvidia", "NVIDIA", "https://integrate.api.nvidia.com/v1", func(id, key string) minyan.Model { return nvidia.Chat(id, nvidia.WithAPIKey(key)) }),
		keyed("requesty", "Requesty", "https://router.requesty.ai/v1", func(id, key string) minyan.Model { return requesty.Chat(id, requesty.WithAPIKey(key)) }),
		keyed("opper", "Opper", "https://api.opper.ai/v3/compat", func(id, key string) minyan.Model { return opper.Chat(id, opper.WithAPIKey(key)) }),
		keyed("cheaperinference", "Cheaper Inference", "https://api.cheaperinference.com/v1", func(id, key string) minyan.Model { return cheaperinference.Chat(id, cheaperinference.WithAPIKey(key)) }),
		keyed("heabsy", "Heabsy", "https://api.heabsy.com/v1", func(id, key string) minyan.Model { return heabsy.Chat(id, heabsy.WithAPIKey(key)) }),
		keyed("runcrate", "Runcrate", "https://api.runcrate.ai/v1", func(id, key string) minyan.Model { return runcrate.Chat(id, runcrate.WithAPIKey(key)) }),
	}
	for i := range all {
		all[i].Lists = all[i].list != nil
	}
	return all
}()

func findVendor(id string) (vendor, bool) {
	i := slices.IndexFunc(vendors, func(v vendor) bool { return v.ID == id })
	if i < 0 {
		return vendor{}, false
	}
	return vendors[i], true
}

func bedrockModel(id string, v values) minyan.Model {
	o := []bedrock.Option{bedrock.WithRegion(v["region"]), bedrock.WithBearerToken(v["key"])}
	if v["key"] == "" {
		o = bedrockauth.Options(aws.Config{Region: v["region"], Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			if v["access"] == "" || v["secret"] == "" {
				return aws.Credentials{}, errors.New("add a Bedrock API key, or an access key with its secret, in Settings")
			}
			return aws.Credentials{AccessKeyID: v["access"], SecretAccessKey: v["secret"], SessionToken: v["session"]}, nil
		})})
	}
	if strings.Contains(id, "anthropic.") {
		return bedrock.AnthropicChat(id, o...)
	}
	return bedrock.Chat(id, o...)
}

// localBase completes the address the user gave: "localhost:11434" means http://localhost:11434/v1.
func localBase(address string) string {
	address = strings.TrimRight(strings.TrimSpace(address), "/")
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	address = strings.TrimSuffix(address, "/chat/completions")
	if u, err := url.Parse(address); err == nil && u.Path == "" {
		address += "/v1"
	}
	return address
}

// listed is a model that a vendor offers.
type listed struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Window int    `json:"window,omitempty"` // 0: not known
}

// listModels asks a vendor for its models.
func listModels(ctx context.Context, vd vendor, v values) ([]listed, error) {
	if vd.list == nil {
		return nil, fmt.Errorf("%s has no list of models: type the ID of the one you want", vd.Name)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	address, header := vd.list(v)
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, fmt.Errorf("%s is not an address", address)
	}
	req.Header = header
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("nothing answers at %s://%s", req.URL.Scheme, req.URL.Host)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("%s did not accept the key", vd.Name)
	case res.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%s answered %s", vd.Name, res.Status)
	}
	return parseModels(body)
}

// parseModels reads the lists of all vendors: {"data": [...]}, {"models": [...]} or just [...], with the
// context window under one of several names.
func parseModels(body []byte) ([]listed, error) {
	type entry struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		DisplayName string `json:"display_name"`
		GoogleName  string `json:"displayName"`

		Methods []string `json:"supportedGenerationMethods"` // Google

		ContextLength    float64 `json:"context_length"`
		ContextWindow    float64 `json:"context_window"`
		MaxContextLength float64 `json:"max_context_length"`
		MaxModelLen      float64 `json:"max_model_len"`
		MaxInputTokens   float64 `json:"max_input_tokens"`
		InputTokenLimit  float64 `json:"inputTokenLimit"`
	}
	var list struct{ Data, Models []entry }
	var entries []entry
	if err := json.Unmarshal(body, &entries); err != nil {
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, errors.New("the answer is not a list of models; check the address")
		}
		if entries = list.Data; len(entries) == 0 {
			entries = list.Models
		}
	}
	out := []listed{}
	for _, e := range entries {
		if len(e.Methods) > 0 && !slices.Contains(e.Methods, "generateContent") {
			continue
		}
		id := strings.TrimPrefix(cmp.Or(e.ID, e.Name), "models/")
		if id == "" || slices.ContainsFunc(out, func(m listed) bool { return m.ID == id }) {
			continue
		}
		name := cmp.Or(e.DisplayName, e.GoogleName, e.Name, id)
		window := cmp.Or(e.ContextLength, e.ContextWindow, e.MaxContextLength, e.MaxModelLen, e.MaxInputTokens, e.InputTokenLimit)
		out = append(out, listed{ID: id, Name: strings.TrimPrefix(name, "models/"), Window: int(window)})
	}
	slices.SortFunc(out, func(a, b listed) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

// window is the context window of a model: what the user or the vendor says, or else a careful guess.
func window(vendorID string, m listed, v values) int {
	if n, err := strconv.Atoi(strings.TrimSpace(v["window"])); err == nil && n > 0 {
		return n
	}
	if m.Window > 0 {
		return m.Window
	}
	if vendorID == localKind {
		return 8192
	}
	return 128_000
}

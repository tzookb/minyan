// Command auth gives the model its credentials explicitly, from the app's own config instead of
// the provider's environment variables. The config here is a JSON file; use your secret store.
//
//	go run ./examples/auth -config model.json
//
// where model.json is one of:
//
//	{"provider": "anthropic", "model": "claude-opus-5-6", "apiKey": "sk-ant-..."}
//	{"provider": "vertex", "model": "claude-opus-5-6", "project": "my-project", "location": "global", "serviceAccount": {...}}
//	{"provider": "bedrock", "model": "global.anthropic.claude-opus-5-6", "region": "us-east-1", "accessKeyId": "...", "secretAccessKey": "..."}
//
// serviceAccount is the content of a Google Cloud service account key file.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/bedrockauth"
	"github.com/tzookb/minyan/examples/internal/trace"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/bedrock"
	"github.com/zendev-sh/goai/provider/vertex"
	"golang.org/x/oauth2/google"
)

// Config is this app's own; only the fields of its Provider are used.
type Config struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`

	APIKey string `json:"apiKey"` // anthropic

	Project        string          `json:"project"` // vertex
	Location       string          `json:"location"`
	ServiceAccount json.RawMessage `json:"serviceAccount"`

	Region          string `json:"region"` // bedrock
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken"`
}

func newModel(c Config) (provider.LanguageModel, error) {
	// goai fills in what is missing from the environment, so check first.
	if c.Model == "" {
		return nil, errors.New("model is required")
	}
	switch c.Provider {
	case "anthropic":
		if c.APIKey == "" {
			return nil, errors.New("anthropic needs apiKey")
		}
		// WithSkipEnvResolve also ignores ANTHROPIC_BASE_URL, which would send the key elsewhere.
		return anthropic.Chat(c.Model, anthropic.WithAPIKey(c.APIKey), anthropic.WithSkipEnvResolve()), nil

	case "vertex":
		if c.Project == "" || c.Location == "" || len(c.ServiceAccount) == 0 {
			return nil, errors.New("vertex needs project, location and serviceAccount")
		}
		ts, err := serviceAccountToken(c.ServiceAccount)
		if err != nil {
			return nil, err
		}
		return vertex.AnthropicChat(c.Model, vertex.WithProject(c.Project), vertex.WithLocation(c.Location), vertex.WithTokenSource(ts)), nil

	case "bedrock":
		if c.Region == "" || c.AccessKeyID == "" || c.SecretAccessKey == "" {
			return nil, errors.New("bedrock needs region, accessKeyId and secretAccessKey")
		}
		// For IAM roles, SSO or profiles, use the aws.Config of config.LoadDefaultConfig instead.
		cfg := aws.Config{Region: c.Region, Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, SessionToken: c.SessionToken}, nil
		})}
		return bedrock.AnthropicChat(c.Model, bedrockauth.Options(cfg)...), nil
	}
	return nil, fmt.Errorf("unknown provider %q", c.Provider)
}

// serviceAccountToken gets access tokens for a service account and renews them when they expire.
func serviceAccountToken(key []byte) (provider.TokenSource, error) {
	jwt, err := google.JWTConfigFromJSON(key, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return nil, fmt.Errorf("service account: %w", err)
	}
	source := jwt.TokenSource(context.Background())
	return provider.CachedTokenSource(func(context.Context) (*provider.Token, error) {
		t, err := source.Token()
		if err != nil {
			return nil, err
		}
		return &provider.Token{Value: t.AccessToken, ExpiresAt: t.Expiry.Add(-30 * time.Second)}, nil
	}), nil
}

func main() {
	path := flag.String("config", "model.json", "file with the provider, model and credentials")
	flag.Parse()

	b, err := os.ReadFile(*path)
	if err != nil {
		log.Fatal(err)
	}
	var cfg Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		log.Fatal(err)
	}
	model, err := newModel(cfg)
	if err != nil {
		log.Fatal(err)
	}

	a := minyan.New(minyan.Options{Model: model})
	a.Subscribe(trace.Print)
	if _, err := a.Prompt(context.Background(), "Say hello in five words."); err != nil {
		log.Fatal(err)
	}
}

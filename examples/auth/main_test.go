package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// capture answers every HTTP request of the test itself and returns the ones to a model.
func capture(t *testing.T) *[]*http.Request {
	var reqs []*http.Request
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		status, body := 400, `{"error":{"type":"invalid_request_error","message":"fake"}}`
		if r.URL.Host == "oauth2.test" {
			status, body = 200, `{"access_token":"google-token","token_type":"Bearer","expires_in":3600}`
		} else {
			reqs = append(reqs, r)
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	return &reqs
}

func serviceAccount(t *testing.T) json.RawMessage {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "a@test", "token_uri": "https://oauth2.test/token",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	return b
}

func TestConfigWinsOverEnvironment(t *testing.T) {
	for k, v := range map[string]string{
		"ANTHROPIC_API_KEY": "env", "ANTHROPIC_BASE_URL": "https://env.test",
		"GOOGLE_CLOUD_PROJECT": "env", "GOOGLE_CLOUD_LOCATION": "env", "GOOGLE_VERTEX_BASE_URL": "",
		"AWS_BEARER_TOKEN_BEDROCK": "env", "AWS_SESSION_TOKEN": "env", "AWS_BEDROCK_BASE_URL": "",
	} {
		t.Setenv(k, v)
	}
	for _, tc := range []struct {
		cfg                Config
		url, header, value string
	}{
		{Config{Provider: "anthropic", APIKey: "my-key"}, "https://api.anthropic.com/", "X-Api-Key", "my-key"},
		{Config{Provider: "vertex", Project: "mine", Location: "global", ServiceAccount: serviceAccount(t)},
			"https://aiplatform.googleapis.com/v1/projects/mine/locations/global/", "Authorization", "Bearer google-token"},
		{Config{Provider: "bedrock", Region: "us-west-2", AccessKeyID: "MYKEY", SecretAccessKey: "s"},
			"https://bedrock-runtime.us-west-2.amazonaws.com/", "Authorization", "AWS4-HMAC-SHA256 Credential=MYKEY/"},
	} {
		t.Run(tc.cfg.Provider, func(t *testing.T) {
			reqs := capture(t)
			tc.cfg.Model = "claude-x"
			m, err := newModel(tc.cfg)
			if err != nil {
				t.Fatal(err)
			}
			_, err = minyan.New(minyan.Options{Model: m}).Prompt(context.Background(), "hi")
			if len(*reqs) != 1 {
				t.Fatalf("got %d requests: %v", len(*reqs), err)
			}
			r := (*reqs)[0]
			if !strings.HasPrefix(r.URL.String(), tc.url) || !strings.HasPrefix(r.Header.Get(tc.header), tc.value) {
				t.Errorf("%s with %s %q", r.URL, tc.header, r.Header.Get(tc.header))
			}
			if s := r.Header.Get("X-Amz-Security-Token"); s != "" {
				t.Errorf("session token %q from the environment", s)
			}
		})
	}
}

func TestMissingCredentials(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "env")
	for _, p := range []string{"anthropic", "vertex", "bedrock", "other"} {
		if _, err := newModel(Config{Provider: p, Model: "claude-x"}); err == nil {
			t.Errorf("%s: want an error", p)
		}
	}
}

type customerKey struct{}

type customerKeys map[string]string

func (k customerKeys) Token(ctx context.Context) (string, error) {
	return k[ctx.Value(customerKey{}).(string)], nil
}

// The README promises that a TokenSource sees the ctx of Prompt.
func TestKeyPerCustomer(t *testing.T) {
	reqs := capture(t)
	m := anthropic.Chat("claude-x", anthropic.WithTokenSource(customerKeys{"a": "key-a", "b": "key-b"}), anthropic.WithSkipEnvResolve())
	for _, c := range []string{"a", "b"} {
		_, _ = minyan.New(minyan.Options{Model: m}).Prompt(context.WithValue(context.Background(), customerKey{}, c), "hi")
	}
	if len(*reqs) != 2 || (*reqs)[0].Header.Get("X-Api-Key") != "key-a" || (*reqs)[1].Header.Get("X-Api-Key") != "key-b" {
		t.Errorf("wrong keys in %d requests", len(*reqs))
	}
}
